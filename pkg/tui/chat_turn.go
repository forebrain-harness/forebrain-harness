// Turn supervision on the chat session: approvals, resume, and auto-compaction.
package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

type chatApprovalResume struct {
	ActionID string
	RunID    string
	// SubagentRunID is the run ID of the subagent whose own tool call raised
	// the approval gate, when the gate originated inside one; empty when the
	// gate was raised by the top-level agent's own tool call, in which case
	// it would just duplicate RunID. resumeAgentContext uses it to look up
	// the subagent's live registry entry and continue under its own
	// WorkerSessionID instead of the top-level chat session.
	SubagentRunID   string
	SessionID       string
	Channel         string
	Input           string
	ToolStepID      string
	ToolName        string
	AgentID         string
	SubagentType    string
	SessionSnapshot []llm.Message
	TurnStartedAt   time.Time
	// ClearedContext is set when the user approved exit_plan_mode option 1
	// ("clear context and proceed"). On resume the pre-clear snapshot
	// must be trimmed to a minimal anchor so the old history is not replayed
	// back into the model — mirroring the store-side context reset.
	ClearedContext bool
	// OwnsDurableFence is true when this process holds the wait row's resume
	// lease, whether it claimed one from a persisted wait or fenced the wait
	// backing its own in-memory pending record. If the in-memory controller
	// claim then fails, that lease is relinquished so a later recovery pass —
	// or the user's next attempt — is not stranded behind this owner for the
	// rest of the lease window.
	OwnsDurableFence bool
	// parkedSeq is the order this record was parked in. The slot is per
	// conversation, and the plan review it answers is process-wide, so the
	// review's owner is the gate parked last — the same gate the single
	// process-wide slot used to hold (plan 469).
	parkedSeq uint64
}

// pendingApprovalToolCall and pendingApprovalToolStepID moved to
// pkg/turn.PendingApprovalToolCall / pkg/turn.PendingApprovalToolStepID: the
// wait row's session snapshot is the durable source for the parked call, and
// every surface holding a gate resolves it the same way. No local copy is kept
// here so the two cannot drift.

// setPendingApproval parks the approval the user still owes an answer to, on
// the conversation that raised it.
//
// The slot is per conversation: a background conversation's gate stays on its
// own key, so a gate raised while another conversation is on screen never
// displaces that conversation's own pending approval, and switching back
// finds it again (plan 469).
func (s *ChatSession) setPendingApproval(p *chatApprovalResume) {
	if s == nil || p == nil {
		return
	}
	key := s.pendingApprovalKey(p.SessionID)
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	if s.approvalPending == nil {
		s.approvalPending = map[string]*chatApprovalResume{}
	}
	s.approvalSeq++
	p.parkedSeq = s.approvalSeq
	s.approvalPending[key] = p
}

// newestPendingApproval is the approval parked last, whichever conversation
// raised it. It answers for the process-wide plan review: the review runs
// between two approval prompts of one conversation, and that conversation's
// gate is the one still parked.
func (s *ChatSession) newestPendingApproval() *chatApprovalResume {
	if s == nil {
		return nil
	}
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	var newest *chatApprovalResume
	for _, p := range s.approvalPending {
		if p == nil {
			continue
		}
		if newest == nil || p.parkedSeq > newest.parkedSeq {
			newest = p
		}
	}
	if newest == nil {
		return nil
	}
	cp := *newest
	return &cp
}

// pendingApprovalKey names the slot a conversation's approval lives in. A
// record with no conversation of its own belongs to the one on screen.
func (s *ChatSession) pendingApprovalKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = s.currentSessionID()
	}
	return sid
}

// pendingApprovalFor returns the approval parked on one conversation, or nil
// when it owes no answer.
func (s *ChatSession) pendingApprovalFor(sessionID string) *chatApprovalResume {
	if s == nil {
		return nil
	}
	key := s.pendingApprovalKey(sessionID)
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	p := s.approvalPending[key]
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// pendingApprovalForAction returns the approval parked on an action, whichever
// conversation raised it: an action id names one gate.
func (s *ChatSession) pendingApprovalForAction(actionID string) *chatApprovalResume {
	if s == nil {
		return nil
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return nil
	}
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	for _, p := range s.approvalPending {
		if p == nil || p.ActionID != actionID {
			continue
		}
		cp := *p
		return &cp
	}
	return nil
}

// markPendingApprovalClearedContext flags the pending approval (matched by
// actionID) so its resume trims the pre-clear snapshot. Called when the user
// picks exit_plan_mode option 1 (clear context) before resumeAfterApproval
// consumes the pending state.
func (s *ChatSession) markPendingApprovalClearedContext(actionID string) {
	if s == nil {
		return
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return
	}
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	for _, p := range s.approvalPending {
		if p != nil && p.ActionID == actionID {
			p.ClearedContext = true
		}
	}
}

// clearPendingApproval drops the approval parked on one conversation. The
// conversation is named at every call: an approval belongs to the
// conversation that raised it, and clearing one conversation's gate must not
// clear another's (plan 469).
func (s *ChatSession) clearPendingApproval(sessionID string) {
	if s == nil {
		return
	}
	key := s.pendingApprovalKey(sessionID)
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	delete(s.approvalPending, key)
}

// restorePendingApproval puts a taken record back on the slot it came from,
// so a transient store failure does not turn an otherwise recoverable
// approval into a lost continuation. A slot that already holds a record keeps
// it: the newer gate is the one the user owes an answer to.
func (s *ChatSession) restorePendingApproval(p *chatApprovalResume) {
	if s == nil || p == nil {
		return
	}
	key := s.pendingApprovalKey(p.SessionID)
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	if s.approvalPending == nil {
		s.approvalPending = map[string]*chatApprovalResume{}
	}
	if _, taken := s.approvalPending[key]; !taken {
		s.approvalPending[key] = p
	}
}

// takePendingApprovalIfMatch takes the approval parked on an action, from
// the conversation that raised it.
func (s *ChatSession) takePendingApprovalIfMatch(actionID string) *chatApprovalResume {
	if s == nil {
		return nil
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return nil
	}
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	for key, p := range s.approvalPending {
		if p == nil || p.ActionID != actionID {
			continue
		}
		cp := *p
		delete(s.approvalPending, key)
		return &cp
	}
	return nil
}

func (s *ChatSession) takePendingApprovalForAction(actionID string) *chatApprovalResume {
	if s == nil {
		return nil
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return nil
	}
	if p := s.takePendingApprovalIfMatch(actionID); p != nil {
		if runs := s.runSvc(); runs != nil {
			// The exact in-memory continuation predates any later durable wait for
			// the same run. Fence it only when its own wait row still exists; a
			// replacement wait must not make us discard the captured snapshot.
			wait, waitErr := runs.GetWaitForRun(context.Background(), p.RunID)
			if waitErr != nil {
				s.restorePendingApproval(p)
				return nil
			}
			if wait == nil {
				// The wait row is gone. If the run itself already reached a
				// terminal status, the gate was closed elsewhere (a peer stop, a
				// cancel) and this in-memory record is stale: resuming it would
				// restore a controller entry for a cancelled run and execute the
				// parked call after the fact.
				if run, runErr := runs.GetRun(context.Background(), p.RunID); runErr == nil && run != nil && terminalRunStatus(run.Status) {
					return nil
				}
			}
			if wait != nil && strings.TrimSpace(wait.ActionID) == p.ActionID {
				if err := runs.MarkWaitResumeOwner(context.Background(), p.RunID, p.ActionID, s.approvalResumeOwner()); err != nil {
					// The durable fence rejected this process. Put the in-memory
					// resume record back so a transient store failure does not turn
					// an otherwise recoverable approval into a lost continuation.
					s.restorePendingApproval(p)
					return nil
				}
				p.OwnsDurableFence = true
			}
		}
		return p
	}
	if s.runSvc() == nil {
		return nil
	}
	bg := context.Background()
	runID, wait, ferr := s.runSvc().FindRunByAction(bg, actionID)
	if ferr != nil || strings.TrimSpace(runID) == "" || wait == nil {
		return nil
	}
	claimed, claimErr := s.runSvc().ClaimWaitResume(bg, runID, actionID, s.approvalResumeOwner())
	if claimErr != nil || !claimed {
		return nil
	}
	rn, rerr := s.runSvc().GetRun(bg, runID)
	if rerr != nil || rn == nil {
		_ = s.runSvc().ReleaseWaitResumeOwner(bg, runID, actionID, s.approvalResumeOwner())
		return nil
	}
	cleared := false
	if s.actionSvc() != nil {
		if act, err := s.actionSvc().Get(bg, actionID); err == nil && act != nil {
			cleared = turn.ActionClearedContext(act)
		}
	}
	return &chatApprovalResume{
		ActionID:         actionID,
		RunID:            runID,
		SubagentRunID:    strings.TrimSpace(wait.SubagentRunID),
		SessionID:        rn.SessionID,
		Channel:          "tui",
		Input:            rn.InputText,
		ToolStepID:       turn.PendingApprovalToolStepID(wait.SessionSnapshot, wait.ToolName),
		ToolName:         wait.ToolName,
		AgentID:          wait.AgentID,
		SubagentType:     wait.SubagentType,
		SessionSnapshot:  append([]llm.Message(nil), wait.SessionSnapshot...),
		ClearedContext:   cleared,
		OwnsDurableFence: true,
	}
}

// terminalRunStatus reports whether a run has reached a state it never leaves.
// A wait row and a run row disagreeing about the run's fate means the gate was
// closed elsewhere, so an approval record left over from before that closing
// must not be resumed.
//
// waiting_action and running are not terminal: they are the two alive states,
// and the legitimate race where the in-memory record predates the durable wait
// row leaves the run in one of them.
func terminalRunStatus(status state.RunStatus) bool {
	switch status {
	case state.RunStatusDone, state.RunStatusFailed, state.RunStatusCancelled:
		return true
	}
	return false
}

// hasPendingToolApproval reports whether the conversation on screen owes an
// approval answer. It is one conversation's slot, not the process's: another
// conversation's parked gate is that conversation's business, and this
// surface must not answer it on the user's behalf (plan 469).
func (s *ChatSession) hasPendingToolApproval() bool {
	if s == nil {
		return false
	}
	key := s.pendingApprovalKey(s.currentSessionID())
	s.approvalMu.Lock()
	defer s.approvalMu.Unlock()
	return s.approvalPending[key] != nil
}

// peekPendingApproval is the approval the conversation on screen owes an
// answer to.
func (s *ChatSession) peekPendingApproval() *chatApprovalResume {
	return s.pendingApprovalFor("")
}

func (s *ChatSession) ResetTUIPendingState() {
	if s == nil {
		return
	}
	s.CancelActiveRun()
	s.clearPendingApproval(s.currentSessionID())
}

// runAuditStepHook builds the hook that publishes one session's tool steps as
// canonical events and UI messages. prev — resolved after the load below, the
// hook already installed where this one will run — runs first, so a
// process-level observer keeps seeing every step. The same hook serves two
// mounts: installed process-wide for a foreground turn by
// installRunAuditStepHook, and carried on the run context of a plan review,
// which executes outside any turn. It returns nil when the session cannot
// publish (no runner, no run store, a failed load), and a nil hook means
// "nothing to add" to every consumer.
func (s *ChatSession) runAuditStepHook(sessionID string, prev func() tool.StepHook) tool.StepHook {
	if s == nil || s.runSvc() == nil || s.runner() == nil {
		return nil
	}
	if err := s.runner().Load(); err != nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		sid = "default"
	}
	// The tool registry exists only after a load, which is why prev arrives
	// as a resolver rather than a value.
	chained := prev()
	return func(stepCtx context.Context, evt tool.StepEvent) {
		if chained != nil {
			chained(stepCtx, evt)
		}
		rid := strings.TrimSpace(tool.RunIDFromContext(stepCtx))
		if rid == "" {
			return
		}
		// Publish main-agent tool steps from the hook that observes their
		// original execution: the card is drawn here, and the canonical event
		// laid down alongside it is what a later resume replays.
		//
		// Output deltas are transient UI updates. Persisting every process-pipe
		// chunk would bloat the event log; the completed event already carries
		// the governed full stdout/stderr result.
		if agentID := strings.TrimSpace(tool.HookAgentIDFromContext(stepCtx)); agentID == "" {
			switch evt.Kind {
			case tool.StepKindToolParallelStarted, tool.StepKindToolParallelCompleted:
				s.notifyToolStepHooks(stepCtx, sid, rid, "tui", evt)
			case event.RunEventPlanUpdated:
				// The main agent's plan card is the only record of the update
				// — no transcript row carries it — so the canonical event is
				// persisted first and the card drawn from it.
				if evt.PlanUpdate == nil {
					break
				}
				for _, canonical := range turn.CanonicalEventsFromStep(stepCtx, sid, rid, "tui", evt) {
					s.persistRunEvent(stepCtx, canonical)
				}
				s.notifyUIForSession(sid, PlanUpdatedMsg{Payload: *evt.PlanUpdate})
			case event.RunEventToolStarted, event.RunEventToolOutputDelta, event.RunEventToolCompleted:
				if evt.Kind == event.RunEventToolCompleted {
					if note, ok := skillDraftSavedFromStep(evt.Output); ok {
						s.noteSkillDraftSaved(strings.TrimSpace(sessionID), note)
					}
				}
				if strings.TrimSpace(evt.ToolName) == "" || !shouldNotifyToolStep(evt) || tool.ToolStepRendersAsPlan(evt) {
					break
				}
				// The step's canonical events, and its turn-diff companion when
				// the call changed a file. Both are filed here from the one
				// shared computation, so the conversation shows the same diff
				// card on resume that the gateway files for its own sessions.
				canonicals := turn.CanonicalEventsFromStep(stepCtx, sid, rid, "tui", evt)
				// An explicit skill step has no transcript tool row — the model
				// never issued a call — so it reaches the surfaces through the
				// canonical event, which persists it and draws it; the hook's
				// ordinary path would show the card live and lose it on resume.
				if strings.EqualFold(strings.TrimSpace(evt.Category), "skill") && len(canonicals) > 0 && s.runner().Events != nil {
					_ = s.runner().Events.Publish(stepCtx, canonicals[0])
					return
				}
				for _, canonical := range canonicals {
					if !event.IsPushOnlyStreamEvent(canonical.Type) {
						s.persistRunEvent(stepCtx, canonical)
					}
				}
				// The terminal drew this refusal when the user answered it
				// (notifyToolApprovalDenied), in words only it knows - a nested
				// gate reads as canceled. The runtime's account of the refusal is
				// recorded for the other surfaces and for resume, and drawn by
				// nothing here.
				if evt.Denied {
					return
				}
				s.notifyToolStepHooks(stepCtx, sid, rid, "tui", evt)
			}
		} else {
			switch evt.Kind {
			case tool.StepKindToolParallelStarted, tool.StepKindToolParallelCompleted:
				// A subagent's parallel batch draws no card in this product; a
				// memory-evidence batch still reaches the footer's recall count
				// through a private signal the loop consumes (plan 651).
				if evt.Kind == tool.StepKindToolParallelCompleted && memoryRecallEvidenceTool(evt.ToolName) {
					s.notifyUIForSession(sid, subagentMemoryEvidenceMsg{ToolName: evt.ToolName})
				}
			case event.RunEventPlanUpdated:
				// The parent's plan update reaches the conversation through the
				// main-agent branch above. A child's step is recorded on the child
				// run, so its plan card has to be published here or the subagent's
				// view never receives one — and the raw session_todo result was
				// shown in its place.
				if evt.PlanUpdate == nil {
					return
				}
				if canonical, ok := tool.RunEventFromStep(stepCtx, sid, rid, "tui", evt); ok && s.runner().Events != nil {
					_ = s.runner().Events.Publish(stepCtx, canonical)
					return
				}
				plan := *evt.PlanUpdate
				if strings.TrimSpace(plan.AgentID) == "" {
					plan.AgentID = agentID
				}
				s.notifyUIForSession(sid, PlanUpdatedMsg{Payload: plan})
				return
			case event.RunEventToolStarted, event.RunEventToolOutputDelta, event.RunEventToolCompleted:
				if !shouldNotifyToolStep(evt) || tool.ToolStepRendersAsPlan(evt) {
					break
				}
				if canonical, ok := tool.RunEventFromStep(stepCtx, sid, rid, "tui", evt); ok && s.runner().Events != nil {
					_ = s.runner().Events.Publish(stepCtx, canonical)
					return
				}
				// Populate Content on the completed phase so the subagent's per-agent
				// view shows the tool's actual output. The started phase stays empty:
				// the renderer shows no body for a running/pending tool.
				factsJSON := tool.CardFactsJSON(evt)
				body := ""
				if evt.Kind == event.RunEventToolOutputDelta {
					body, _ = evt.Output["chunk"].(string)
				} else if evt.Kind == event.RunEventToolCompleted {
					body = s.renderToolStepBody(factsJSON, evt)
				}
				meta := tool.BuildToolMeta(evt)
				summary := factsSummaryFromJSON(factsJSON)
				if summary == "" {
					summary = strings.TrimSpace(tool.SummarizeToolStep(evt))
				}
				s.notifyUIForSession(sid, NewMessageMsg{Msg: Message{
					Kind:            MsgKindTool,
					StepID:          evt.StepID,
					ToolName:        evt.ToolName,
					Content:         body,
					Summary:         summary,
					Facts:           factsJSON,
					ToolMeta:        meta,
					ToolPhase:       evt.Kind,
					ToolOutputDelta: evt.Kind == event.RunEventToolOutputDelta,
					RetainAsHistory: evt.RetainAsHistory,
					AgentID:         agentID,
					RunID:           rid,
					Duration:        evt.Duration,
					Timestamp:       time.Now(),
				}})
			}
		}
	}
}

// installRunAuditStepHook installs the session's tool step hook as the
// process-wide hook for the duration of one turn, restoring whatever was
// installed before. Runs dispatched inside that turn inherit it through the
// context prepareTUIAgentBase freezes; anything running outside a turn must
// carry the hook itself (the plan reviewer's does, as a field on the shared
// reviewer pkg/process builds this surface's wiring into).
func (s *ChatSession) installRunAuditStepHook(sessionID string) func() {
	if s == nil || s.runSvc() == nil || s.runner() == nil {
		return func() {}
	}
	hook := s.runAuditStepHook(sessionID, s.currentStepHook)
	if hook == nil {
		return func() {}
	}
	tools := s.Env.Tools()
	if tools == nil {
		return func() {}
	}
	prev := tools.StepHook()
	tools.SetStepHook(hook)
	return func() { tools.SetStepHook(prev) }
}

// currentStepHook reads the process-wide step hook, wherever it is installed
// at the moment. Nil when there is no tool registry yet.
func (s *ChatSession) currentStepHook() tool.StepHook {
	if s == nil || s.Env == nil {
		return nil
	}
	if tools := s.Env.Tools(); tools != nil {
		return tools.StepHook()
	}
	return nil
}

func shouldNotifyToolStep(evt tool.StepEvent) bool {
	return tool.ToolStepUserVisible(evt)
}

func stringValueFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if raw, ok := m[key].(string); ok {
		return strings.TrimSpace(raw)
	}
	return ""
}

func boolValueFromMap(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	switch v := m[key].(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "true")
	}
	return false
}

func (s *ChatSession) prepareTUIAgentBase(sessionID string, agBase context.Context) (wrapped context.Context, streamFlag *bool, cleanup func()) {
	if s == nil {
		cleanup = func() {}
		streamed := false
		streamFlag = &streamed
		return agBase, streamFlag, cleanup
	}
	cleanup = func() {}
	streamed := false
	streamFlag = &streamed
	// Accumulate streamed assistant text + reasoning so a cancelled turn can
	// persist what was already displayed to the user. Reset per turn; the
	// scope is this conversation's own (plan 522 A3).
	accum := &turn.StreamPartial{}
	capture := run.NewPartialSessionCapture()
	s.setTUITurnStreamScope(sessionID, capture, accum)
	foreground := foregroundTurnFrom(agBase)
	agBase = run.WithPartialSessionCapture(agBase, capture)
	if rt := s.ensureTUITurnInputRuntime(sessionID); rt != nil {
		agBase = run.WithTurnInputRuntime(agBase, rt)
	}
	agBase = llm.WithStreamSink(agBase, &llm.StreamSink{
		Streamed:          &streamed,
		OnResponseStarted: func() { foreground.acknowledgeResponse() },
		OnDelta: func(text string) {
			if text == "" || !foreground.acknowledgeResponse() {
				return
			}
			accum.AppendContent(text)
			s.notifyUIForSession(sessionID, NewMessageMsg{turn: foreground, Msg: Message{
				Kind:      MsgKindAssistant,
				Content:   text,
				Timestamp: time.Now(),
			}})
		},
		OnReasoningDelta: func(text string) {
			if text == "" || !foreground.acknowledgeResponse() {
				return
			}
			accum.AppendReasoning(text)
			s.notifyUIForSession(sessionID, NewMessageMsg{turn: foreground, Msg: Message{
				Kind:      MsgKindReasoning,
				Content:   text,
				Timestamp: time.Now(),
			}})
		},
		OnReasoningDone: func() {
			// The block ended and was written to the transcript as its own row;
			// drop it from the cancel buffer so a later cancel keeps only what
			// is still in flight.
			accum.ResponseReasoningDone()
			s.notifyUIForSession(sessionID, ReasoningDoneMsg{turn: foreground})
		},
		// The reply's reasoning as far as it is complete: a cancel stores it
		// with the half answer, so the reply the person watched being cut is
		// replayed to its model with the thinking it was written from.
		OnReasoningCarry: func(carry, model string) {
			accum.SetReasoningCarry(carry, model)
		},
		// An answer-text block ended inside the response: seal the streamed
		// assistant block; later text opens a new one.
		OnTextBlockDone: func() {
			s.notifyUIForSession(sessionID, AssistantDoneMsg{turn: foreground})
		},
		OnResponseCompleted: func() {
			foreground.acknowledgeResponse()
			accum.ResponseCompleted()
		},
		// A tool call is model output as much as a word is — the non-streaming
		// replay already counts it as such — but the providers' streams
		// acknowledge only text and reasoning, and a call that starts inside
		// the stream holds the response open until it ends. A response made
		// of nothing but tool calls therefore never left the withdraw window:
		// Esc during its running command took the message back, and with a
		// steer waiting withdrew the turn instead of sending the steer.
		OnToolCallReady: func(llm.ToolCall) { foreground.acknowledgeResponse() },
		// A transport failure killed the whole attempt: drop the cancelled-
		// turn buffer's streamed text (the retry re-streams from the first
		// token) and let the reducer move the retry onto the Working line.
		// It must NOT acknowledge the response — a zero-output death leaves
		// the withdraw window open, and Esc still takes the message back.
		// Cleared withdraws too: at exhaustion it is the only notice the
		// final dead attempt ever gets, and on success it fires before the
		// retried stream's first token, when the buffer is already empty —
		// a no-op.
		OnTransportRetry: func(tr llm.TransportRetry) {
			accum.Reset()
			s.notifyUIForSession(sessionID, TransportRetryMsg{turn: foreground, Retry: tr.Retry, Total: tr.Total, Wait: tr.Wait, Err: tr.Err, Status: tr.Status, Cleared: tr.Cleared, DropFinishedThinking: tr.DropFinishedThinking, DropAttemptOutput: tr.DropAttemptOutput})
		},
		// A line about the response itself — the answer the run finished from
		// what completed, a stream retried without streaming — is a fact of
		// the conversation: it is drawn as its own frame and filed into the
		// run's events the way a delivered steer is, so a reload draws it
		// where it happened.
		OnResponseNotice: func(n llm.ResponseNotice) {
			if strings.TrimSpace(n.Text) == "" {
				return
			}
			s.notifyUIForSession(sessionID, ResponseNoticeMsg{turn: foreground, Kind: string(n.Kind), Text: n.Text})
			s.persistRunEvent(context.Background(), event.NewRunEvent("", s.currentTUIRunID(sessionID), strings.TrimSpace(sessionID),
				event.RunEventResponseNotice, event.ResponseNoticePayload{Kind: string(n.Kind), Text: n.Text}, time.Now()))
		},
		OnWebSearch: func(id, detail string, completed bool) {
			if !foreground.acknowledgeResponse() {
				return
			}
			phase := event.RunEventToolStarted
			if completed {
				phase = event.RunEventToolCompleted
			}
			// Same step id, wording and meta a subagent's search is published
			// with, so the two read identically wherever they are shown.
			s.notifyUIForSession(sessionID, NewMessageMsg{turn: foreground, Msg: Message{
				Kind:      MsgKindTool,
				StepID:    tool.ProviderWebSearchStepID(id),
				ToolName:  tool.ProviderWebSearchToolName,
				Summary:   tool.ProviderWebSearchSummary(detail, completed),
				ToolMeta:  tool.ProviderWebSearchMeta(detail, completed, ""),
				ToolPhase: phase,
				Timestamp: time.Now(),
			}})
		},
		OnUsage: func(inputTokens int, outputTokens int) {
			if inputTokens <= 0 && outputTokens <= 0 {
				return
			}
			s.notifyUIForSession(sessionID, TokenUsageDeltaMsg{
				RunID:        strings.TrimSpace(tool.RunIDFromContext(agBase)),
				InputTokens:  inputTokens,
				OutputTokens: outputTokens,
			})
		},
		OnUsageSnapshot: func(inputTokens int, outputTokens int) {
			if inputTokens <= 0 && outputTokens <= 0 {
				return
			}
			// Surface the context budget live (per LLM response) so the
			// composer footer shows "N%" during long
			// agentic turns, not only after the turn persists its usage. This
			// callback is an absolute snapshot: usage deltas are unsuitable
			// here because Anthropic emits input at message_start and the
			// remaining output at message_delta.
			// The footer message is in-process only: a provider may fire this
			// callback once per chunk, so nothing is filed here. The durable
			// budget is one measured record at turn end, filed by the engine
			// (run.PublishContextBudget) — the same one row per turn every
			// surface reads — and the footer's final refresh follows that event
			// back in; a reload recomputes the footer from persisted usage rows.
			if payload, ok := s.tokenBudgetPayloadFromUsage(sessionID, inputTokens+outputTokens); ok {
				s.notifyUIForSession(sessionID, tokenBudgetMsgFromPayload(payload))
			}
		},
	})
	restoreAudit := s.installRunAuditStepHook(sessionID)
	// Freeze the audit hook onto this run's context before restoring the
	// process-wide TUI fallback. Detached/async subagents inherit this context
	// and may emit tool events after the foreground turn has returned; relying
	// on State.StepHook at that point either drops those events or routes them
	// through a later session's hook.
	if s.Env != nil && s.Env.Tools() != nil {
		if audit := s.Env.Tools().StepHook(); audit != nil {
			agBase = tool.WithStepHook(agBase, audit)
		}
	}
	// The approval hooks ride on the run's context too. A conversation's turn
	// runs on its project's runner, whose tool state is not the one
	// syncToolApprovalHooks installs on, so a hook left only on that state
	// never reaches the turn: a subagent's approval stopped the whole turn
	// instead of pausing that subagent — which also kept the subagents of one
	// answer from starting together.
	if s.toolApprovalSinkGet() != nil {
		agBase = tool.WithSubagentApprovalHook(agBase, s.resolveSubagentApproval)
		agBase = tool.WithInlineApprovalHook(agBase, s.resolveInlineApproval)
	}
	cleanup = restoreAudit
	return agBase, streamFlag, cleanup
}

func (s *ChatSession) appendAssistantOutcome(sessionID string, runID string, channel string, userInput string, completion turnCompletion, res *agent.Result, streamAssistantViaTUI bool, out io.Writer) {
	// reasoningText is still needed below for the TUI-only rendering.
	outText, reasoningText := turn.AssistantOutcomeText(res)
	turn.PersistAssistantTurn(context.Background(), s.sessStore(), turn.AssistantTurn{
		SessionID: sessionID,
		RunID:     runID,
		Result:    res,
		Model:     cliResultModel(s, sessionID),
		End:       completion.runEnd(),
		OnSequenceError: func(err error) {
			telemetry.Emit(context.Background(), slog.LevelError, "log", "append assistant outcome failed",
				slog.String("session", sessionID), slog.String("run", runID), slog.Any("err", err))
		},
	})
	// The run's end, as the gateway records its own: the clock the worked line
	// reports and the checklist facts. The answer itself is the transcript's,
	// recorded above; the event does not carry a second copy of it. No run means
	// no end to record.
	if strings.TrimSpace(runID) != "" {
		s.persistRunEvent(context.Background(), s.turnCompletedEvent(sessionID, runID, completion.Duration))
	}
	hideFromForeground := false
	if strings.TrimSpace(outText) != "" && !streamAssistantViaTUI && !hideFromForeground {
		if reasoningText != "" {
			s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
				Kind:      MsgKindReasoning,
				Content:   reasoningText,
				Timestamp: time.Now(),
			}})
			s.notifyUIForSession(sessionID, ReasoningDoneMsg{})
		}
		s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
			Kind:      MsgKindAssistant,
			Content:   outText,
			Timestamp: time.Now(),
		}})
	} else if reasoningText != "" && !streamAssistantViaTUI {
		s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
			Kind:      MsgKindReasoning,
			Content:   reasoningText,
			Timestamp: time.Now(),
		}})
		s.notifyUIForSession(sessionID, ReasoningDoneMsg{})
	}
	if out != nil && strings.TrimSpace(outText) != "" && !hideFromForeground {
		_, _ = fmt.Fprintln(out, outText)
	}
}

// cliResultModel names the model a row written for sessionID is recorded
// against: the model that conversation's requests go to, which is what the
// row's model column has always meant.
func cliResultModel(s *ChatSession, sessionID string) string {
	if s == nil || s.runner() == nil {
		return ""
	}
	return s.sessionModelState(sessionID).Model
}

func (s *ChatSession) emitPartialAssistantFromRAE(rae *tool.RequiresActionError, alreadyStreamed bool) {
	if s == nil || rae == nil {
		return
	}
	// Streaming providers already sent this assistant text through the TUI
	// sink before the approval-gated tool returned RequiresActionError. Sending
	// the snapshot text again leaves a duplicate in the reducer buffer, which
	// is flushed when the approval is resolved (most visibly after denying
	// exit_plan_mode). Keep this as a fallback only for non-streaming providers.
	if alreadyStreamed {
		return
	}
	if len(rae.SessionSnapshot) == 0 {
		return
	}
	last, ok := turn.LastToolCallMessage(rae.SessionSnapshot)
	if !ok {
		return
	}
	text := strings.TrimSpace(last.TextContent())
	if text == "" {
		return
	}
	// A gate raised inside a subagent's own tool call carries that subagent's
	// snapshot, so this text is the subagent speaking. It belongs to its view
	// like the rest of its output; untagged it would be attributed to the
	// primary agent and retained in the conversation instead.
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindAssistant,
		Content:   text,
		AgentID:   strings.TrimSpace(rae.AgentID),
		Timestamp: time.Now(),
	}})
}

// resumeKind names the three continuation paths a decided approval takes:
// approve, deny (a refusal with words), and the refusal without words (plan
// 129). They share one resume order (plan 522 A2).
type resumeKind int

const (
	resumeKindApproved resumeKind = iota
	resumeKindDenied
	resumeKindRejectedStop
)

func (k resumeKind) skipLabel() string {
	switch k {
	case resumeKindDenied:
		return "resume after denial skipped"
	case resumeKindRejectedStop:
		return "resume after rejected stop skipped"
	default:
		return "resume after approval skipped"
	}
}

// resumeTarget is what a read-only lookup names about an approval action's
// continuation: the conversation whose Foreground slot it must hold and the
// run it continues. Nothing is taken or claimed to build it (plan 522 A2).
type resumeTarget struct {
	sessionID   string
	runID       string
	hasSnapshot bool
}

// lookupResumeTarget reads which conversation and run an approval action's
// continuation belongs to without taking the pending record or claiming the
// durable wait (plan 522 A2 step 1).
func (s *ChatSession) lookupResumeTarget(actionID string) (resumeTarget, bool) {
	actionID = strings.TrimSpace(actionID)
	if s == nil || actionID == "" {
		return resumeTarget{}, false
	}
	if p := s.pendingApprovalForAction(actionID); p != nil {
		sid := strings.TrimSpace(p.SessionID)
		if sid == "" {
			sid = s.pendingApprovalKey("")
		}
		return resumeTarget{
			sessionID:   sid,
			runID:       strings.TrimSpace(p.RunID),
			hasSnapshot: len(p.SessionSnapshot) > 0,
		}, true
	}
	if s.runSvc() == nil {
		return resumeTarget{}, false
	}
	bg := context.Background()
	runID, wait, err := s.runSvc().FindRunByAction(bg, actionID)
	if err != nil || strings.TrimSpace(runID) == "" || wait == nil {
		return resumeTarget{}, false
	}
	sid := ""
	if rn, rerr := s.runSvc().GetRun(bg, runID); rerr == nil && rn != nil {
		sid = strings.TrimSpace(rn.SessionID)
	}
	if sid == "" && s.actionSvc() != nil {
		if act, aerr := s.actionSvc().Get(bg, actionID); aerr == nil && act != nil {
			sid = strings.TrimSpace(act.SessionID)
		}
	}
	return resumeTarget{
		sessionID:   sid,
		runID:       strings.TrimSpace(runID),
		hasSnapshot: len(wait.SessionSnapshot) > 0,
	}, true
}

func (s *ChatSession) resumeAfterApproval(ctx context.Context, actionID string) bool {
	return s.resumeApprovalContinuation(ctx, actionID, resumeKindApproved)
}

func (s *ChatSession) resumeAfterDenial(ctx context.Context, actionID string) bool {
	return s.resumeApprovalContinuation(ctx, actionID, resumeKindDenied)
}

// resumeAfterRejectedStop runs the refusal-without-words continuation a
// cancelled primary-agent gate now takes: the refusal is recorded on the
// parked call and the turn ends there — one resume, written like a denial,
// finished like a cancel (plan 129). Structured after resumeAfterDenial.
func (s *ChatSession) resumeAfterRejectedStop(ctx context.Context, actionID string) bool {
	return s.resumeApprovalContinuation(ctx, actionID, resumeKindRejectedStop)
}

// resumeApprovalContinuation drives one approval's continuation in the order
// plan 522 A2 fixes:
//
//  1. a read-only lookup names the target conversation and run; nothing is
//     taken;
//  2. when the call is already inside the surface's synchronous execution
//     context for that conversation the held-lock path runs the locked body;
//     otherwise a lifecycle-bound goroutine first acquires the conversation's
//     Foreground slot;
//  3. after the lock the pending record is re-read (it may have settled while
//     waiting), then take -> ClaimResume -> SetStatusRunning -> clearPending ->
//     locked resume body run;
//  4. any failure restores/releases per the existing fence rules; a cancelled
//     lock wait produces no side effects at all.
func (s *ChatSession) resumeApprovalContinuation(ctx context.Context, actionID string, kind resumeKind) bool {
	if s == nil {
		return false
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return false
	}
	target, ok := s.lookupResumeTarget(actionID)
	if !ok {
		telemetry.Emit(context.Background(), slog.LevelDebug, "log", kind.skipLabel(),
			slog.String("action_id", actionID))
		return false
	}
	if sid, marked := foregroundExecutionSession(ctx); marked && sid == target.sessionID {
		// The dispatch that produced this decision already holds the
		// conversation's Foreground slot; the locker is not reentrant, so the
		// locked body runs directly on it.
		return s.resumeUnderHeldLock(ctx, actionID, kind)
	}
	if kind == resumeKindRejectedStop && !target.hasSnapshot {
		// Nothing to record the refusal on: report false so the caller falls
		// back to the direct cancel, as it always did.
		telemetry.Emit(context.Background(), slog.LevelDebug, "log", kind.skipLabel(),
			slog.String("action_id", actionID))
		return false
	}
	s.startAsyncResume(actionID, kind, target.sessionID)
	return true
}

// startAsyncResume launches one resume on a goroutine bound to the session's
// lifecycle context. The goroutine waits for the target conversation's
// Foreground slot before any side effect: a cancelled wait leaves no take,
// claim or status change behind (plan 522 A1/A2).
func (s *ChatSession) startAsyncResume(actionID string, kind resumeKind, sessionID string) {
	lifecycle := s.sessionLifecycleContext()
	s.tuiAsyncResumeWG.Add(1)
	s.beginAsyncResume(sessionID)
	go func() {
		defer s.tuiAsyncResumeWG.Done()
		defer s.endAsyncResume(sessionID)
		target, ok := s.lookupResumeTarget(actionID)
		if !ok {
			return
		}
		unlock, err := s.lockForeground(lifecycle, target.sessionID)
		if err != nil {
			// The session closed while this waited: nothing has been taken,
			// claimed or marked running.
			return
		}
		defer unlock()
		// Re-read the gate under the lock: another path may have settled it
		// while this waited for the slot.
		if _, still := s.lookupResumeTarget(actionID); !still {
			return
		}
		ctx := context.WithValue(lifecycle, foregroundExecutionKey{}, &foregroundExecution{sessionID: target.sessionID})
		s.resumeUnderHeldLock(ctx, actionID, kind)
		// The final resume of an offscreen turn parked at a gate retires the
		// dispatch-scoped state it kept alive; a resume that parked on a new
		// gate keeps it for the next resume or cancel (plan 522 A3).
		if !s.sessionAwaitingApproval(target.sessionID) {
			s.discardTUITurnInput(target.sessionID, nil)
		}
	}()
}

// beginAsyncResume records one lifecycle-bound resume working for sessionID
// and opens the settle channel waiters block on when it is the first one.
func (s *ChatSession) beginAsyncResume(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	s.asyncResumeMu.Lock()
	defer s.asyncResumeMu.Unlock()
	if s.asyncResumeInFlight == nil {
		s.asyncResumeInFlight = map[string]int{}
		s.asyncResumeSettled = map[string]chan struct{}{}
	}
	if s.asyncResumeInFlight[sid] == 0 {
		s.asyncResumeSettled[sid] = make(chan struct{})
	}
	s.asyncResumeInFlight[sid]++
}

// endAsyncResume records one lifecycle-bound resume finished and closes the
// conversation's settle channel once it has none left.
func (s *ChatSession) endAsyncResume(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	s.asyncResumeMu.Lock()
	defer s.asyncResumeMu.Unlock()
	if s.asyncResumeInFlight[sid] <= 1 {
		delete(s.asyncResumeInFlight, sid)
		if ch := s.asyncResumeSettled[sid]; ch != nil {
			close(ch)
			delete(s.asyncResumeSettled, sid)
		}
		return
	}
	s.asyncResumeInFlight[sid]--
}

// awaitAsyncResumes blocks until sessionID has no lifecycle-bound approval
// resume in flight, or ctx ends. An approval loop calls it after submitting a
// decision that ran asynchronously: reading the gate straight away would find
// the gate the decision just settled still pending (the claim, status change
// and pending clear happen on the resume goroutine, plan 522 A2) and ask the
// same question a second time — a stale overlay that blocks the composer once
// the resumed turn has already finished.
func (s *ChatSession) awaitAsyncResumes(ctx context.Context, sessionID string) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sid := strings.TrimSpace(sessionID)
	for {
		s.asyncResumeMu.Lock()
		live := s.asyncResumeInFlight[sid]
		ch := s.asyncResumeSettled[sid]
		s.asyncResumeMu.Unlock()
		if live == 0 || ch == nil {
			return
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return
		}
	}
}

// resumeUnderHeldLock performs the continuation's side effects with the target
// conversation's Foreground slot already held: take the pending record, claim
// the resume, mark the run running, clear the pending approval, then run the
// locked resume body. Every failure follows the existing fence rules.
func (s *ChatSession) resumeUnderHeldLock(ctx context.Context, actionID string, kind resumeKind) bool {
	actionID = strings.TrimSpace(actionID)
	if s == nil || actionID == "" {
		return false
	}
	p := s.takePendingApprovalForAction(actionID)
	if p == nil {
		telemetry.Emit(context.Background(), slog.LevelDebug, "log", kind.skipLabel(),
			slog.String("action_id", actionID))
		return false
	}
	// No pending state, or a wait row old enough to carry no snapshot, has
	// nothing to record the refusal on: report false so the dispatch falls
	// back to the direct cancel those rows always had.
	if kind == resumeKindRejectedStop && len(p.SessionSnapshot) == 0 {
		telemetry.Emit(context.Background(), slog.LevelDebug, "log", kind.skipLabel(),
			slog.String("action_id", actionID))
		return false
	}
	if !s.tuiController().ClaimResume(p.RunID, p.SessionID) {
		if p.OwnsDurableFence && s.runSvc() != nil {
			_ = s.runSvc().ReleaseWaitResumeOwner(context.Background(), p.RunID, p.ActionID, s.approvalResumeOwner())
		}
		return false
	}
	if kind != resumeKindApproved {
		s.notifyToolApprovalDenied(p, actionID)
	}
	if s.runSvc() != nil && strings.TrimSpace(p.RunID) != "" {
		bg := context.Background()
		_ = s.runSvc().SetStatus(bg, p.RunID, state.RunStatusRunning)
	}
	s.clearPendingApproval(p.SessionID)
	if s.runner() == nil || s.pipe() == nil {
		return true
	}
	switch kind {
	case resumeKindDenied:
		s.runResumeDeniedTurn(ctx, p, actionID)
	case resumeKindRejectedStop:
		s.runResumeRejectedStopTurn(ctx, p, actionID)
	default:
		s.runResumeApprovedTurn(ctx, p, actionID)
	}
	return true
}

// resumeVariant describes what differs between resuming after the user
// approved the pending tool call and resuming after they rejected it.
// Everything else about a resume — the run bookkeeping, the agent context, the
// supervisor options, and the requires-action, cancel and error handling — is
// the same either way, so it lives once in runResumeTurn.
type resumeVariant struct {
	// logLabel names the flow in this resume's log lines.
	logLabel string
	// denied carries the user's rejection back to the model instead of
	// replaying the call. It also switches off the three pieces of work only an
	// approval produces: applying a permission update the approval granted,
	// trimming the snapshot when the approval cleared context, and capturing
	// the replayed tool results.
	denied bool
	// stopped is a refusal without words (plan 129): the refusal is recorded
	// on the parked call, the calls behind it are answered not-run, and the
	// turn ends without a model request — the run finishes cancelled.
	stopped bool
}

func (s *ChatSession) runResumeApprovedTurn(ctx context.Context, p *chatApprovalResume, actionID string) {
	s.runResumeTurn(ctx, p, actionID, resumeVariant{logLabel: "resume"})
}

func (s *ChatSession) runResumeDeniedTurn(ctx context.Context, p *chatApprovalResume, actionID string) {
	s.runResumeTurn(ctx, p, actionID, resumeVariant{logLabel: "resume-denied", denied: true})
}

func (s *ChatSession) runResumeRejectedStopTurn(ctx context.Context, p *chatApprovalResume, actionID string) {
	s.runResumeTurn(ctx, p, actionID, resumeVariant{logLabel: "resume-rejected-stop", stopped: true})
}

// resumeSessionID returns the AgentSessionID the resumed tool call should run
// under. When the approval gate was raised inside a subagent (p.SubagentRunID
// set), that subagent's tool calls — including session-scoped ones like
// intermediate_tool and session_todo — were keyed by its own WorkerSessionID,
// not the top-level chat session. Without recovering it here, replaying the
// approved call under p.SessionID silently moves it to the top-level chat
// session's state files, orphaning everything the subagent wrote (notes,
// todos, mode) before the gate fired: append succeeds under the subagent's
// session, and a later read - now running post-resume under the wrong
// session - finds nothing.
//
// agent.GetMerged reads both the in-memory registry (the common same-process
// approve/deny flow) and the durable subagent-history ledger startSubagent
// writes at spawn time — before the subagent can reach an approval gate, let
// alone finish — so the paused subagent's WorkerSessionID is recoverable by
// its RunID even after a process restart wiped the in-memory registry, as
// long as p.SubagentRunID itself survived the restart. It does: chat_turn.go
// and chat_session.go persist it into state.Wait's source metadata alongside
// AgentID/SubagentType, and takePendingApprovalForAction's fallback carries
// it into p when reconstructing a resume from that persisted wait.
func (s *ChatSession) resumeSessionID(p *chatApprovalResume) string {
	if p == nil {
		return ""
	}
	runID := strings.TrimSpace(p.SubagentRunID)
	if runID == "" {
		return p.SessionID
	}
	entry, ok, err := agent.GetMerged(s.stateRoot(), agent.Query{RunID: runID})
	if err != nil || !ok {
		return p.SessionID
	}
	if wsid := strings.TrimSpace(entry.WorkerSessionID); wsid != "" {
		return wsid
	}
	return p.SessionID
}

// resumeAgentContext assembles the agent context one resume runs under and, for
// an approval, the capture that collects the results of the replayed tool call.
// It is where the two flows differ, so it is also where they are tested from.
//
// parent is the execution context the resume runs under: only its
// foreground-execution marker travels (the resume deliberately keeps its own
// cancellation-free base context), so an in-place approval raised inside the
// resumed run knows it is already inside this session's Foreground execution.
func (s *ChatSession) resumeAgentContext(
	parent context.Context, p *chatApprovalResume, actionID string, v resumeVariant, t0 time.Time,
) (context.Context, *tool.ReplayResultCapture) {
	resumeSession := s.resumeSessionID(p)
	agBase := process.AgentContextForProject(withForegroundMark(context.Background(), parent), s.stateRoot(), resumeSession, runnerProjectKey(s.conversationRunner(resumeSession)), s.planProjectRoot(resumeSession))
	agBase = tool.WithConversationSessionID(agBase, p.SessionID)
	if subtype := strings.TrimSpace(p.SubagentType); subtype != "" {
		agBase = tool.WithSubagentType(agBase, subtype)
	}
	if agentID := strings.TrimSpace(p.AgentID); agentID != "" {
		agBase = tool.WithHookAgentID(agBase, agentID)
	}
	agBase = tool.WithRunID(agBase, p.RunID)
	if !v.denied && !v.stopped {
		agBase = tool.WithApprovedActionID(agBase, actionID)
	}
	resumeSnapshot := p.SessionSnapshot
	denyReason := ""
	var action *state.Action
	if s.actionSvc() != nil {
		action, _ = s.actionSvc().Get(context.Background(), actionID)
	}
	resume := turn.BuildApprovalResumeWithPlanReviews(context.Background(), s.runSvc(), action, p.SessionSnapshot, p.ToolName, p.ClearedContext)
	if v.denied {
		// The user's feedback lives in the action's Error field, where
		// ActionSvc.Deny stores it. For a denied plan the reviews the
		// approval collected are composed onto it at the resume — read from
		// the conversation's plan_reviewed events, where every surface and a
		// restart read them from — so the stored row and every card printed
		// from it say only what the user said, while the model still gets
		// the full guidance.
		denyReason = resume.Reason
	} else if resume.Cleared {
		// The user cleared context: do not replay the pre-clear history back
		// into the model. Trim to a minimal anchor that still lets the approved
		// tool (exit_plan_mode) replay. The store-side reset cursor already
		// excludes the old rows from the next turn's projection.
		resumeSnapshot = resume.Session
		// Persist the post-reset anchor before replaying the tool. The resume
		// flow persists replayed tool results separately before appending the
		// final assistant outcome; without this anchor that first tool-result
		// row would be orphaned because the pre-clear assistant tool_call is
		// behind the reset cursor. AppendMessageSequence is idempotent, so an
		// idempotent approval retry does not duplicate the anchor.
		if s.sessStore() != nil && len(resumeSnapshot) > 0 {
			_ = s.sessStore().AppendMessageSequence(
				context.Background(),
				p.SessionID,
				resumeSnapshot,
				cliResultModel(s, p.SessionID),
				"",
			)
		}
	}
	if len(resumeSnapshot) > 0 {
		var resumeState *tool.ToolApprovalResumeState
		if v.stopped {
			// A refusal without words: the refusal is recorded on the parked
			// call and the turn ends there, with no model request behind it
			// (plan 129).
			resumeState = turn.ResumeRejectedStop(resumeSnapshot)
		} else {
			resumeState = &tool.ToolApprovalResumeState{
				Session:      resumeSnapshot,
				Denied:       v.denied,
				DenyReason:   denyReason,
				DenyFeedback: resume.Feedback,
				// A delivered review has no user words: the persisted denial's
				// display half says the handoff line instead.
				DeliveredReview: resume.DeliveredReview,
			}
		}
		// The fence travels with the resume state rather than being crossed
		// here, so it opens when the replay starts and closes when the replay
		// ends. OwnsDurableFence is the same test the eager version made: a
		// wait row for this action exists and this process holds its lease.
		if p.OwnsDurableFence {
			turn.BindApprovalContinuationFence(resumeState, s.runSvc(), p.RunID, actionID, s.approvalResumeOwner())
		}
		agBase = tool.WithToolApprovalResume(agBase, resumeState)
	}
	// Capture replayed tool results so they can be persisted to the session
	// store after the run. Without this, the tool result lives only inside
	// the orchestration LLM's internal session and is discarded, leaving a
	// dangling tool_calls row that RepairDanglingToolResults later strips.
	// The LLM then loses knowledge that the tool was called and approved
	// (e.g. exit_plan_mode), and may re-invoke it on subsequent turns.
	// A denial replays nothing, so it has no results to capture.
	// A denial replays nothing, so it has no results to capture — and a
	// stopped resume executes nothing either.
	var replayCapture *tool.ReplayResultCapture
	if !v.denied && !v.stopped {
		replayCapture = tool.NewReplayResultCapture()
		agBase = tool.WithReplayResultCapture(agBase, replayCapture)
	}
	return agBase, replayCapture
}

// runResumeTurn continues a parked run past its approval gate. It is a locked
// body: the caller must already hold the conversation's Foreground slot (the
// synchronous dispatch holds it across the approval loop; an asynchronous
// resume acquired it first). Turns of one conversation are therefore serial
// without a second process-wide lock (plan 522 A1).
func (s *ChatSession) runResumeTurn(ctx context.Context, p *chatApprovalResume, actionID string, v resumeVariant) {
	// Turn-scoped state of this conversation is retired at the end of the
	// locked body, before the foreground lock is released (plan 522 A3).
	defer s.clearTUITurnScope(p.SessionID)
	t0 := time.Now()
	if !p.TurnStartedAt.IsZero() {
		t0 = p.TurnStartedAt
	}
	var runUsage runUsageCarrier
	var completion turnCompletion
	emitRunEnded := true
	defer func() {
		if !emitRunEnded {
			return
		}
		// The run ends here, so its clock is owed to the transcript too. An
		// ending that wrote its own output stamped it already, with the same
		// window; one that wrote nothing — the approval's effect failed — is
		// stamped here, so replay closes it the way this line closes it live.
		end := completion
		if end.StartedAt.IsZero() {
			end = completeTurn(t0)
		}
		runID := strings.TrimSpace(runUsage.runID)
		if runID == "" {
			runID = strings.TrimSpace(p.RunID)
		}
		_ = s.sessStore().StampRunTiming(context.Background(), runID, state.RunTiming{StartedAt: end.StartedAt, FinishedAt: end.FinishedAt, Worked: end.Duration})
		s.emitSkillDraftNotes(p.SessionID)
		s.notifyUIScoped(p.SessionID, RunEndedMsg{
			RunID:          runUsage.runID,
			WorkedDuration: completion.Duration,
			InputTokens:    runUsage.in,
			OutputTokens:   runUsage.out,
			// The resumed run's delivered rows close the turn's group the way
			// the dispatch that started it would have — when the resume
			// finished its work; a stopped or failed one delivers nothing.
			RunArtifacts:  s.runArtifacts(context.Background(), runUsage.runID),
			ClosesTurn:    true,
			EndedNormally: s.runEndedNormally(context.Background(), runID),
		})
	}()
	// Kept here rather than sunk into the engine (plan 307): "resumed" is the
	// terminal's own UI state — re-attaching this surface to a run that is
	// already going — and the engine has no corresponding fact to record.
	telemetry.Emit(context.Background(), slog.LevelDebug, "turn", "turn resumed",
		slog.String("label", v.logLabel), slog.String("session", p.SessionID),
		slog.String("run", p.RunID), slog.String("action_id", actionID))
	if !v.denied && !v.stopped && s.actionSvc() != nil && s.runner() != nil {
		if act, aerr := s.actionSvc().Get(context.Background(), actionID); aerr == nil && act != nil && act.Status == state.ActionApproved {
			service := turn.ApprovalService{Actions: s.actionSvc(), Policy: s.runner()}
			if effectErr := service.ApplyResolvedEffect(act, p.RunID); effectErr != nil {
				explained := llm.ExplainError(effectErr)
				if s.runSvc() != nil {
					bg := context.Background()
					_ = s.runSvc().ClearWait(bg, p.RunID)
					_ = s.runSvc().SetStatus(bg, p.RunID, state.RunStatusFailed)
					// Publishing the turn error is what draws it, live as on
					// replay, in the words the error block always uses.
					_ = s.publishTUIRunEvent(bg, p.SessionID, p.RunID, "turn_error", event.TurnErrorPayload{Error: explained, Message: explained})
				} else {
					s.notifyUIScoped(p.SessionID, NewMessageMsg{Msg: Message{Kind: MsgKindError, Content: explained, RunID: p.RunID, Timestamp: time.Now()}})
				}
				s.tuiFinish(p.RunID)
				return
			}
			s.refreshSandboxRuntime()
		}
	}
	agBase, replayCapture := s.resumeAgentContext(ctx, p, actionID, v, t0)
	agWrapped, streamFlag, cleanup := s.prepareTUIAgentBase(p.SessionID, agBase)
	defer cleanup()
	var runIDOut string
	// Continuing past an approval gate is a turn like any other, so it goes
	// through Submit as well: reusing the gated run's ID as ExistingRunID is
	// what keeps it one run rather than a second one, and Trigger tells hooks
	// this is a resume rather than a fresh user turn.
	s.setTUITurnBeforeAgent(p.SessionID, func(agentCtx context.Context, runID string) error {
		// See the identical call in dispatchUserTurnContent: this must run
		// before any tool/usage event for the run reaches the reducer, so
		// per-run counters key off the real run ID instead of "".
		//
		// A continuation past an approval reuses the gated run's id, so the
		// surface's own records for this turn keep naming that one run.
		s.noteTUIRunID(p.SessionID, runID)
		// The run's start, in the log both surfaces read: the gateway records
		// its own turns the same way. The fixed id keeps a continuation past an
		// approval — the same run — from recording a second start.
		s.persistRunEvent(agentCtx, event.NewRunEvent("turn-started:"+runID, runID, p.SessionID, event.RunEventTurnStarted, event.TurnStartedPayload{}, time.Now()))
		s.notifyUIScoped(p.SessionID, RunStartedMsg{RunID: runID})
		return nil
	})
	outcome, err := s.Core.Submit(agWrapped, turn.TurnRequest{
		SessionID:     p.SessionID,
		Origin:        turn.Origin{Surface: turn.SurfaceTUI, ChannelID: p.Channel},
		Trigger:       "resume",
		UserText:      p.Input,
		ExistingRunID: p.RunID,
	}, nil)
	res := outcome.Result
	runIDOut = outcome.RunID
	var rae *tool.RequiresActionError
	if r := requiresActionErrorFromOutcome(outcome); r != nil {
		rae = r
		err = rae
	}
	if errors.As(err, &rae) {
		runID := strings.TrimSpace(runIDOut)
		if runID == "" && rae != nil {
			runID = strings.TrimSpace(rae.RunID)
		}
		s.tuiWait(runID)
	} else {
		if s.runSvc() != nil {
			_ = s.runSvc().ClearWait(context.Background(), p.RunID)
		}
		// This turn supplied its own run id (it resumes the gated run), so the
		// executor leaves the finished-transition to the caller.
		s.tuiFinish(runIDOut)
	}
	completion = completeTurn(t0)
	runUsage.runID = strings.TrimSpace(runIDOut)
	if runUsage.runID == "" {
		runUsage.runID = strings.TrimSpace(p.RunID)
	}
	if res != nil && res.Summary != nil {
		runUsage.in = res.Summary.Usage.InputTokens
		runUsage.out = res.Summary.Usage.OutputTokens
	}
	s.hydrateRunUsage(&runUsage)
	streamAssistantViaTUI := streamFlag != nil && *streamFlag
	if err != nil {
		var rae *tool.RequiresActionError
		if errors.As(err, &rae) && rae != nil && s.runSvc() != nil {
			rid := strings.TrimSpace(runIDOut)
			if rid == "" {
				rid = strings.TrimSpace(rae.RunID)
			}
			if rid != "" {
				s.persistRequiresActionSnapshot(p.SessionID, rid, rae.SessionSnapshot)
				s.attachRunWaitForRequiresAction(rid, p.SessionID, p.Channel, p.Input, rae, t0)
				s.emitPartialAssistantFromRAE(rae, streamAssistantViaTUI)
				emitRunEnded = shouldEmitRunEndedOnRequiresAction(true)
				return
			}
		}
		// A refusal without words ends the turn exactly where the user
		// stopped it: the refusal results are already written, so this is a
		// cancel's finish — no error card, the run ends cancelled (plan 129).
		if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {
			// Persist any tool result replayed during this resume (e.g. an
			// approved exit_plan_mode) before discarding the cancelled run.
			// persistRequiresActionSnapshot left a dangling tool_calls row in
			// the store; the replay produced the matching result, but it lives
			// only in the orchestration LLM's in-memory session and would be
			// dropped on cancel. Without persisting it here, the next turn's
			// RepairDanglingToolResults strips the row and the LLM loses the
			// knowledge that the tool was called and approved - so it re-invokes
			// exit_plan_mode even though the mode already transitioned to agent.
			s.persistReplayResults(p.SessionID, runUsage.runID, replayCapture)
			// Also persist any additional partial content produced after the
			// replay (completed tool calls/results + streamed partial text).
			s.persistCancelledTurnOutcome(p.SessionID, runUsage.runID, completion)
			s.notifyUIScoped(p.SessionID, StreamResetMsg{})
			return
		}
		// Persist replay results and partial session before returning the
		// error, so a transient LLM error (429, network, etc.) does not
		// lose the work already completed (approved tool replay + any
		// additional tool calls/results produced after the replay).
		s.persistReplayResults(p.SessionID, runUsage.runID, replayCapture)
		s.persistCancelledTurnOutcome(p.SessionID, runUsage.runID, completion)
		explained := llm.ExplainError(err)
		s.notifyUIScoped(p.SessionID, NewMessageMsg{Msg: Message{
			Kind:      MsgKindError,
			Content:   explained,
			Timestamp: time.Now(),
		}})
		s.persistRunTurnError(p.SessionID, runUsage.runID, explained)
		return
	}
	s.persistReplayResults(p.SessionID, runUsage.runID, replayCapture)
	s.appendAssistantOutcome(p.SessionID, p.RunID, p.Channel, p.Input, completion, res, streamAssistantViaTUI, io.Discard)
}

// isAskTool names the user_interaction call: the one gate whose cancelled
// card is not wordless, because what it asked is the card's body.
func isAskTool(toolName string) bool {
	return strings.EqualFold(strings.TrimSpace(toolName), "user_interaction")
}

// notifyToolApprovalDenied replaces the pending approval card before the
// asynchronous denied resume calls back into the model. The orchestration run
// continues with a denial tool result, but the original UI tool step is done.
func (s *ChatSession) notifyToolApprovalDenied(p *chatApprovalResume, actionID string) {
	if s == nil || p == nil {
		return
	}
	// The card names the call the refusal lands on — the first still-missing
	// call of the parked message, the engine's own judgment — rather than the
	// wait row's step ID, which a batch of same-tool calls resolves to its
	// last member (plan 129).
	call, ok := turn.FirstPendingApprovalToolCall(p.SessionSnapshot)
	if !ok {
		return
	}
	stepID := strings.TrimSpace(call.ID)
	toolName := strings.TrimSpace(call.Function.Name)
	if stepID == "" || toolName == "" {
		return
	}

	input := map[string]any{}
	if raw := strings.TrimSpace(call.Function.Arguments); raw != "" {
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			input = map[string]any{"raw": raw}
		}
	}
	meta := tool.BuildToolMeta(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		StepID:   stepID,
		ToolName: toolName,
		Input:    input,
	})

	// The verdict belongs to the tool the user was actually asked about. A gate
	// raised by a nested request_permissions under another tool replaces that
	// outer tool's card: it never ran and was never itself refused, so it reads
	// as canceled. Every other card here is the card of the refused call, and
	// calling that one "canceled" claimed the turn had been torn down when the
	// run is in fact carrying on with a refusal result.
	status := "denied"
	if !strings.EqualFold(strings.TrimSpace(p.ToolName), toolName) {
		status = "canceled"
	}
	// The card says what the user said — the one sentence the denial's
	// display half carries, from the same place the persisted tool result's
	// tool_display body comes — never the guidance composed for the model.
	//
	// The action's own verdict outranks the shape of the parked call: a gate
	// the user cancelled ended as a cancel, and the reason a cancel records
	// ("cancelled") is the engine's fallback word, not something the user
	// said. Reading it as a denial made the card repeat the confirmation line
	// that had already been printed — and, because that word made the refusal
	// look like it carried feedback, kept a "Kept planning / cancelled" card
	// beside a line that said the same thing.
	//
	// A read that fails leaves the verdict unknown, so the card keeps the shape
	// it always had: a denial with no words on it. That draws nothing under the
	// gate rule, which loses nothing — this card never held anything but
	// "(no output)" — and the confirmation line is drawn from its own record,
	// not from this read.
	//
	// A cancelled question is the exception: it keeps the refusal card the
	// runtime records for the call — DeniedToolStep with no words, its body
	// what it asked — the card the replay draws. The question overlay prints
	// no confirmation line, and its Esc never reaches the run's own stop line,
	// so a wordless canceled card, which the reducer drops, left the live
	// transcript saying nothing about the cancelled ask.
	feedback := ""
	deliveredReview := false
	if status == "denied" && s.actionSvc() != nil {
		if act, err := s.actionSvc().Get(context.Background(), actionID); err == nil && act != nil {
			if act.Status == state.ActionCancelled && !isAskTool(toolName) {
				status = "canceled"
			} else if act.Status != state.ActionCancelled {
				feedback = act.Error
				deliveredReview = turn.ActionIsReviewDelivered(act)
			}
		}
	}
	// A delivered review closed this gate, not the user: the handoff is
	// internal plumbing and prints nothing — the planner revises against the
	// review and submits a fresh exit_plan_mode on its own.
	if status == "denied" && deliveredReview {
		return
	}
	// The refused call's card comes from the same constructor the runtime's
	// own denied step and the in-place answer's card use, so the live card,
	// a reload and the web all carry the user's words on the meta (plan 154).
	refused := tool.DeniedToolStep(stepID, toolName, input, feedback)
	if status == "canceled" {
		// A cancelled call never ran; its card carries the canceled status and
		// no words.
		refused = tool.StepEvent{
			Kind:     tool.StepKindToolCompleted,
			StepID:   stepID,
			ToolName: toolName,
			Input:    input,
			Canceled: true,
		}
	}
	meta = tool.BuildToolMeta(refused)
	if strings.TrimSpace(meta.Status) == "" {
		meta.Status = status
	}
	factsJSON := tool.CardFactsJSON(refused)
	content := s.renderToolStepBody(factsJSON, refused)
	s.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    stepID,
		ToolName:  toolName,
		FilePath:  extractFilePathFromInput(input),
		Content:   content,
		Facts:     factsJSON,
		ToolMeta:  meta,
		ToolPhase: event.RunEventToolCompleted,
		RunID:     p.RunID,
		Timestamp: time.Now(),
	}})
}

func (s *ChatSession) abortPendingApproval(sessionID, actionID string) bool {
	if s == nil {
		return false
	}
	actionID = strings.TrimSpace(actionID)
	if actionID == "" {
		return false
	}
	p := s.takePendingApprovalForAction(actionID)
	runID := ""
	if p != nil {
		runID = strings.TrimSpace(p.RunID)
	}
	if runID == "" && s.runSvc() != nil {
		if rid, _, err := s.runSvc().FindRunByAction(context.Background(), actionID); err == nil {
			runID = strings.TrimSpace(rid)
		}
	}
	// A subagent approval is nested inside the still-running parent turn. Its
	// cancel button targets that child only; CancelActiveRun chooses the
	// surface's foreground run and could otherwise tear down the parent (or a
	// sibling) and reset the primary assistant buffer.
	scopedToSubagent := p != nil && (strings.TrimSpace(p.AgentID) != "" || strings.TrimSpace(p.SubagentType) != "")
	// A parked primary run will never reach a turn end: its Submit returned at
	// the gate. The engine therefore never tops its deliverables up, so this
	// surface settles them now: the rows are the durable record of what the
	// run wrote, which the next turn's version comparison reads. The cancel
	// itself draws no group — a cancelled turn delivers nothing (owner
	// 2026-11-23).
	//
	// A subagent's gate belongs to that child inside the still-running parent
	// turn: settling here would register a mid-write snapshot of the parent's
	// run and duplicate the rows at its own turn end. Only a parked primary
	// run has no later turn end to settle it.
	if !scopedToSubagent && runID != "" && s.Core != nil {
		s.Core.CollectRunDeliverables(context.Background(), sessionID, runID)
	}
	cancelledActive := false
	controllerRunID := runID
	if scopedToSubagent {
		if childRunID := strings.TrimSpace(p.SubagentRunID); childRunID != "" {
			controllerRunID = childRunID
		}
	}
	if controllerRunID != "" {
		controller := s.tuiController()
		cancelledActive = controller.Cancel(controllerRunID, context.Canceled)
		if scopedToSubagent {
			// The child shares the primary turn's input runtime. Remove only its
			// controller entry so the still-running parent keeps queued input.
			controller.Finish(controllerRunID)
		} else {
			// The gated primary run owns the surface turn. Retire that exact run
			// through the established finish path so queued input and deferred
			// config reload receive their normal end-of-turn cleanup.
			s.tuiFinish(controllerRunID)
		}
	}
	if s.runSvc() != nil && runID != "" {
		bg := context.Background()
		_ = s.runSvc().ClearWait(bg, runID)
		_ = s.runSvc().SetStatus(bg, runID, state.RunStatusCancelled)
		_ = s.publishTUIRunEvent(bg, sessionID, runID, "turn_cancelled", event.TurnCancelledPayload{Message: "cancelled"})
		_ = s.runSvc().CancelRunningDescendants(bg, runID)
	}
	// The gated call is now known never to have run, so the transcript says so
	// here rather than being left to the next turn's repair - which made the
	// transcript legal by deleting the call, taking the canceled card the user
	// is looking at out of their history with it.
	//
	// Only the conversation's own gate: a subagent's parked call lives in that
	// child's transcript, not in the session this record names.
	if p != nil && !scopedToSubagent && s.sessStore() != nil {
		turn.AnswerAbandonedToolCalls(context.Background(), s.sessStore(), p.SessionID, cliResultModel(s, p.SessionID))
	}
	s.clearPendingApproval(sessionID)
	if !scopedToSubagent {
		// Cancelling the gate ends the turn the parked dispatch was waiting to
		// resume: the dispatch-scoped input runtime that the RAE kept alive is
		// retired now (plan 522 A3). A subagent's gate leaves the parent turn's
		// runtime untouched.
		s.discardTUITurnInput(sessionID, nil)
		s.notifyUIScoped(sessionID, StreamResetMsg{})
		// The dispatch that parked this run suppressed its own RunEnded so the
		// resume could close the turn instead. Cancelling the gate means that
		// resume never happens, so this is where the run ends and where its
		// closing "Worked for …" line is owed: every run ends with one,
		// whatever ended it. Without this the transcript kept the cancelled
		// card as its last word, with no turn boundary, no duration and no
		// spend, and the usage tracker held the run open for the rest of the
		// session.
		//
		// Only a run this process is actually retiring. cancelledActive is that
		// test: the controller entry exists and was still live, which is true
		// exactly when this process parked the turn. Recovery replays a decision
		// an earlier process committed and rebuilds its continuation from the
		// durable wait, so it holds no controller entry and closes no turn of
		// this session's.
		if runID != "" && cancelledActive {
			runUsage := runUsageCarrier{runID: runID}
			s.hydrateRunUsage(&runUsage)
			// A zero duration is left to the reducer, which still holds the
			// parked run's start; a guessed "0s" would read as a turn that
			// never ran.
			var worked time.Duration
			if p != nil && !p.TurnStartedAt.IsZero() {
				end := completeTurn(p.TurnStartedAt)
				worked = end.Duration
				// The run ends here; replay closes it with this same line.
				_ = s.sessStore().StampRunTiming(context.Background(), runID, state.RunTiming{StartedAt: end.StartedAt, FinishedAt: end.FinishedAt, Worked: end.Duration})
			}
			s.notifyUIScoped(sessionID, RunEndedMsg{
				RunID:          runID,
				WorkedDuration: worked,
				InputTokens:    runUsage.in,
				OutputTokens:   runUsage.out,
				// Cancelling the gate ends the turn the parked dispatch
				// suppressed its own run-end for. A cancelled turn delivers
				// nothing, so this ending carries no artifact rows.
				ClosesTurn: true,
			})
		}
	}
	telemetry.Emit(context.Background(), slog.LevelDebug, "log", "tool approval aborted",
		slog.String("action_id", actionID), slog.String("run", runID),
		slog.Bool("cancel_active", cancelledActive))
	return p != nil || runID != "" || cancelledActive
}

// abandonParkedConversation finalizes a parked run when the gate's own abort
// path is not the one to use: a background conversation (the surface's single
// turn runtime and the view it paints belong to the conversation on screen,
// not to it) or a gate rebuilt without an in-memory record. It settles the
// durable run the same way, but draws no stream reset or run-end into whatever
// conversation the surface shows.
func (s *ChatSession) abandonParkedConversation(sessionID, runID string, p *chatApprovalResume, viewed bool) bool {
	ctl := s.tuiController()
	if !run.AbandonParkedRun(context.Background(), ctl, s.runSvc(), runID) {
		return false
	}
	ctx := context.Background()
	if s.Core != nil {
		s.Core.CollectRunDeliverables(ctx, sessionID, runID)
	}
	if store := s.sessStore(); store != nil {
		turn.AnswerAbandonedToolCalls(ctx, store, sessionID, cliResultModel(s, sessionID))
		if p != nil && !p.TurnStartedAt.IsZero() {
			end := completeTurn(p.TurnStartedAt)
			_ = store.StampRunTiming(ctx, runID, state.RunTiming{StartedAt: end.StartedAt, FinishedAt: end.FinishedAt, Worked: end.Duration})
		}
	}
	_ = s.publishTUIRunEvent(ctx, sessionID, runID, event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"})
	s.clearPendingApproval(sessionID)
	// An offscreen parked turn kept its dispatch-scoped input runtime until
	// this cancel retired it (plan 522 A3).
	s.discardTUITurnInput(sessionID, nil)
	if viewed {
		// Nothing else ends this turn: the parked dispatch suppressed its own
		// run-end so the resume could close it, and the resume never comes.
		s.notifyUIScoped(sessionID, StreamResetMsg{})
		s.notifyUIScoped(sessionID, RunEndedMsg{RunID: runID, ClosesTurn: true})
	}
	return true
}

// maybeAutoCompactBeforeAppend compacts the conversation before a turn when it
// no longer leaves room for one. The compaction publishes its own lifecycle,
// which is what draws its card.
func (s *ChatSession) maybeAutoCompactBeforeAppend(ctx context.Context, sessionID string, channel string, input string, rawInput string) error {
	if s == nil || s.sessStore() == nil {
		return nil
	}
	svc := run.CompactionService(s.conversationRunner(sessionID), s.sessStore())
	_, err := assembly.RunPreflight(ctx, assembly.PreflightConfig{
		HookContext: hook.HookContext{
			SessionID: sessionID,
			Channel:   channel,
			Trigger:   "user",
			RawInput:  rawInput,
		},
		Input: input,
		Now:   time.Now,
		Assemble: func(ctx context.Context, hc hook.HookContext, input string) (assembly.AssemblyResult, bool, error) {
			if s.ctxHook() == nil {
				return assembly.AssemblyResult{}, false, nil
			}
			return s.ctxHook().Assemble(ctx, hc, input)
		},
		AutoCompact: svc.AutoCompactSession,
	})
	if err != nil {
		return fmt.Errorf("auto-compact preflight: %w", err)
	}
	return nil
}

// noteTUIRunID records the run id the engine assigned to the turn in flight of
// one conversation. It is called from turnBeforeAgent, before any tool or
// usage event for that run can reach the surface, so every canonical record
// this surface files for the turn can name it.
func (s *ChatSession) noteTUIRunID(sessionID, runID string) {
	if s == nil {
		return
	}
	st := s.tuiTurnStateFor(sessionID)
	st.mu.Lock()
	st.turnRunID = strings.TrimSpace(runID)
	st.mu.Unlock()
}

// currentTUIRunID is the run one conversation is currently filing events
// under: its latest turn's run id, or "" before any turn ran.
func (s *ChatSession) currentTUIRunID(sessionID string) string {
	if s == nil {
		return ""
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.turnRunID
}

// releaseTUIRunID compare-and-deletes a conversation's run id once the turn's
// final delivered-steer drain has finished reading it (plan 522 A3). Only the
// exact (session, run) pair is cleared: a stale value from an earlier turn
// never wipes a newer turn's id.
func (s *ChatSession) releaseTUIRunID(sessionID, runID string) {
	if s == nil {
		return
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return
	}
	st.mu.Lock()
	if strings.TrimSpace(st.turnRunID) == runID {
		st.turnRunID = ""
	}
	st.mu.Unlock()
}

// setTUITurnBeforeAgent installs one turn's before-agent hook on this
// conversation's state and returns the handle that clears it.
func (s *ChatSession) setTUITurnBeforeAgent(sessionID string, fn func(ctx context.Context, runID string) error) *tuiTurnHook {
	if s == nil {
		return nil
	}
	h := &tuiTurnHook{fn: fn}
	st := s.tuiTurnStateFor(sessionID)
	st.mu.Lock()
	st.turnBeforeAgent = h
	st.mu.Unlock()
	return h
}

// tuiTurnBeforeAgent returns the before-agent hook installed for one
// conversation, nil when it has none.
func (s *ChatSession) tuiTurnBeforeAgent(sessionID string) func(ctx context.Context, runID string) error {
	if s == nil {
		return nil
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.turnBeforeAgent == nil {
		return nil
	}
	return st.turnBeforeAgent.fn
}

// setTUITurnStreamScope installs one turn's partial-session capture and
// streamed partial accumulator on this conversation's state.
func (s *ChatSession) setTUITurnStreamScope(sessionID string, capture *run.PartialSessionCapture, accum *turn.StreamPartial) {
	if s == nil {
		return
	}
	st := s.tuiTurnStateFor(sessionID)
	st.mu.Lock()
	st.tuiPartialCapture = capture
	st.tuiStreamAccum = accum
	st.mu.Unlock()
}

// tuiTurnScope is the partial-session capture and streamed partial accumulator
// installed for one conversation's in-flight turn.
func (s *ChatSession) tuiTurnScope(sessionID string) (*run.PartialSessionCapture, *turn.StreamPartial) {
	if s == nil {
		return nil, nil
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil, nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.tuiPartialCapture, st.tuiStreamAccum
}

// clearTUITurnScope retires one conversation's turn-scoped state at the end of
// that turn's locked body, before its foreground lock is released (plan 522
// A3). Only this conversation's state is touched.
func (s *ChatSession) clearTUITurnScope(sessionID string) {
	if s == nil {
		return
	}
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return
	}
	st.mu.Lock()
	st.turnBeforeAgent = nil
	st.tuiPartialCapture = nil
	st.tuiStreamAccum = nil
	st.skillDraftNotes = nil
	st.mu.Unlock()
}

// persistPendingInput files the conversation queue's current preview in the
// event log. The terminal already draws the preview from its own message; this
// row is what a reload reads, so both surfaces show the same pending, refused
// and queued messages.
func (s *ChatSession) persistPendingInput(sessionID string, q *run.InputQueue) {
	if s == nil || q == nil {
		return
	}
	preview := q.Preview()
	s.persistRunEvent(context.Background(), event.NewRunEvent("", s.currentTUIRunID(sessionID), strings.TrimSpace(sessionID),
		event.RunEventPendingInputUpdated, event.PendingInputUpdatedPayload{
			PendingSteers:  preview.Steers,
			RejectedSteers: preview.Rejected,
			QueuedMessages: preview.FollowUp,
		}, time.Now()))
}

// recordDeliveredSteers files every steer the run handed its model into the
// event log as an input_delivered event. The UI loop drains the queue's
// delivered list to render those messages into the transcript; this records
// what it drained, so a reload draws the steer where the model received it.
func (s *ChatSession) recordDeliveredSteers(sessionID string, delivered []ComposerSubmission) {
	if s == nil || len(delivered) == 0 {
		return
	}
	runID := s.currentTUIRunID(sessionID)
	for _, submission := range delivered {
		s.persistRunEvent(context.Background(), event.NewRunEvent("", runID, strings.TrimSpace(sessionID),
			event.RunEventInputDelivered, deliveredSteerPayload(submission), time.Now()))
	}
}

// deliveredSteerPayload is a delivered steer as its sender wrote it, with what
// they attached — the same shape the gateway files, so a reload reads the
// message and its attachments identically whichever surface delivered it.
func deliveredSteerPayload(submission ComposerSubmission) event.InputDeliveredPayload {
	payload := event.InputDeliveredPayload{Text: composerSubmissionPreview(submission)}
	for _, attachment := range submission.Attachments {
		label := strings.TrimSpace(attachment.Label)
		if label == "" {
			label = strings.TrimSpace(attachment.Path)
		}
		if label != "" {
			payload.Attachments = append(payload.Attachments, label)
		}
		if path := strings.TrimSpace(attachment.Path); path != "" && strings.HasPrefix(strings.ToLower(strings.TrimSpace(attachment.MIMEType)), "image/") {
			payload.MentionImages = append(payload.MentionImages, path)
		}
	}
	return payload
}

// recordModeChanged files a mode switch in the event log, the way the gateway
// records its own. The switch carries no run: the mode the conversation is in
// is a fact of the conversation, and a switch made from the keyboard happens
// with no run in flight at all.
func (s *ChatSession) recordModeChanged(sessionID, mode, phase string) {
	if s == nil || strings.TrimSpace(mode) == "" {
		return
	}
	s.persistRunEvent(context.Background(), event.NewRunEvent("", "", strings.TrimSpace(sessionID),
		event.RunEventModeChanged, event.ModeChangedPayload{Mode: strings.TrimSpace(mode), Phase: strings.TrimSpace(phase)}, time.Now()))
}

// tokenBudgetPayloadFromUsage is the engine's one budget computation for a raw
// context-occupancy token count of sessionID's conversation: the payload the
// live footer message is built from. The durable turn-end record is the
// engine's own, not built here.
func (s *ChatSession) tokenBudgetPayloadFromUsage(sessionID string, usage int) (event.TokenBudgetUpdatedPayload, bool) {
	if s == nil || usage <= 0 {
		return event.TokenBudgetUpdatedPayload{}, false
	}
	return run.ContextBudget(s.conversationRunner(sessionID), sessionID, nil, usage)
}

// tokenBudgetMessageFromUsage builds the composer-footer budget message from a
// raw context-occupancy token count of sessionID's conversation. Splitting it
// out lets the live streaming path (OnUsage, fired per LLM response mid-turn)
// surface the budget without waiting for the turn to finish and persist its
// usage to the session state. The computation itself is the engine's one copy,
// which sizes it by the model the conversation's session runs on.
func (s *ChatSession) tokenBudgetMessageFromUsage(sessionID string, usage int) (TokenBudgetUpdatedMsg, bool) {
	payload, ok := s.tokenBudgetPayloadFromUsage(sessionID, usage)
	if !ok {
		return TokenBudgetUpdatedMsg{}, false
	}
	return tokenBudgetMsgFromPayload(payload), true
}

// tokenBudgetResetMessage builds the composer-footer budget message for a freshly
// cleared context (zero usage → "100%"). Unlike
// tokenBudgetMessageFromUsage, it does not early-return on usage 0: a clear must
// actively push the footer back to full. It returns false only when the model is
// unknown to the catalog (no context window to render).
func (s *ChatSession) tokenBudgetResetMessage(sessionID string) (TokenBudgetUpdatedMsg, bool) {
	if s == nil {
		return TokenBudgetUpdatedMsg{}, false
	}
	payload, ok := run.ContextBudget(s.conversationRunner(sessionID), sessionID, nil, 0)
	if !ok {
		return TokenBudgetUpdatedMsg{}, false
	}
	return tokenBudgetMsgFromPayload(payload), true
}

// tokenBudgetMsgFromPayload is the terminal's message form of the engine's
// budget payload — the same numbers, tagged with the agent whose context they
// measure so the reducer never confuses a subagent's gauge with the primary
// agent's.
func tokenBudgetMsgFromPayload(payload event.TokenBudgetUpdatedPayload) TokenBudgetUpdatedMsg {
	return TokenBudgetUpdatedMsg{
		AgentID:              payload.AgentID,
		Model:                payload.Model,
		TokenUsage:           payload.TokenUsage,
		PercentLeft:          payload.PercentLeft,
		ContextWindow:        payload.ContextWindow,
		EffectiveWindow:      payload.EffectiveWindow,
		AutoCompactThreshold: payload.AutoCompactThreshold,
	}
}

// SurfaceContextOccupancy is how much of its context window the conversation
// fills right now: the whole prompt of its last API response — the engine's one
// reading, so the footer cannot disagree with /status, /context or the web. The
// read carries no caller context on purpose: a footer repaint outlives the turn
// that triggered it, and an interrupted turn must not blank a gauge the store
// can still answer.
func (s *ChatSession) SurfaceContextOccupancy(sessionID string) (int, bool) {
	if s == nil {
		return 0, false
	}
	sessionModel := s.sessionModelState(sessionID)
	return run.ContextOccupancy(context.Background(), s.sessStore(), sessionID, llm.EstimatorFor(sessionModel.Provider, sessionModel.Model))
}

// SurfaceComposerTokenStats is the footer's budget for a context holding
// usage tokens — the configured auto-compact limit included — so the footer
// reads the same at startup, on resume and after every response.
func (s *ChatSession) SurfaceComposerTokenStats(sessionID string, usage int) ComposerTokenStats {
	msg, ok := s.tokenBudgetResetMessage(sessionID)
	if usage > 0 {
		msg, ok = s.tokenBudgetMessageFromUsage(sessionID, usage)
	}
	if !ok {
		return ComposerTokenStats{}
	}
	return composerTokenStatsFromBudget(msg)
}

// SurfaceSessionOutputRate reads the conversation's (main agent's) current
// output rate from the engine's projection — the same reading the live
// session_rate_updated event carries. ok is false when the session has no
// measured rate.
func (s *ChatSession) SurfaceSessionOutputRate(sessionID string) (float64, bool) {
	if s == nil {
		return 0, false
	}
	svc := s.runSvc()
	if svc == nil {
		return 0, false
	}
	rate, ok := svc.MainAgentRate(context.Background(), sessionID)
	if !ok {
		return 0, false
	}
	return rate.OutputTokensPerSecond, true
}

func (s *ChatSession) compactBudgetOptions() state.TokenBudgetOptions {
	if s == nil || s.runner() == nil {
		return state.TokenBudgetOptions{}
	}
	return run.CompactBudgetOptions(s.runner().Config())
}

// turnCompletion is the single authoritative completion snapshot for a turn.
// Both persistence and the terminal notification must reuse this value so the
// displayed and stored durations cannot drift while post-turn work runs.
type turnCompletion struct {
	StartedAt  time.Time
	FinishedAt time.Time
	Duration   time.Duration
}

func completeTurn(startedAt time.Time) turnCompletion {
	if startedAt.IsZero() {
		return turnCompletion{}
	}
	finishedAt := time.Now()
	duration := finishedAt.Sub(startedAt)
	if duration < 0 {
		duration = 0
	}
	return turnCompletion{
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		Duration:   duration,
	}
}

// runEnd is the completion as the run's clock the transcript stamps.
func (c turnCompletion) runEnd() turn.RunEnd {
	return turn.RunEnd{StartedAt: c.StartedAt, FinishedAt: c.FinishedAt, Worked: c.Duration}
}
