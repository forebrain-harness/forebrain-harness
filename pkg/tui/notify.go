// UI notifications and the session wiring that publishes them.
package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

type MsgKind string

const (
	MsgKindUser      MsgKind = "user"
	MsgKindAssistant MsgKind = "assistant"
	MsgKindReasoning MsgKind = "reasoning"
	MsgKindSystem    MsgKind = "system"
	MsgKindTool      MsgKind = "tool"
	MsgKindError     MsgKind = "error"
	MsgKindPlan      MsgKind = "plan"
)

type Message struct {
	Kind     MsgKind
	Content  string
	StepID   string // Stable tool-call step id shared by started/completed messages.
	ToolName string
	FilePath string // Phase 2 redesign: file path from tool Input; used by Tracker for unique-file dedup (2A).
	Summary  string // Phase 1 redesign: pre-rendered one-line summary for terse block rendering.
	// Facts is the call's versioned structured card facts (tool.CardFacts JSON,
	// plan 521C), when the step carried them. A frame built from this message
	// renders its head from the facts first and falls back to the legacy
	// derivation only for a message written without them.
	Facts json.RawMessage
	// Title overrides the frame heading a kind would otherwise use. A failure
	// that belongs to a named subsystem says which one here, so the reader knows
	// where it came from before reading the error itself.
	Title    string
	ToolMeta tool.ToolMeta
	AgentID  string
	RunID    string // Non-empty for subagent frames so reducer keys on child run, not primary.
	// EventID is the stable identity of the run event this message was built
	// from, when the event has one. It travels into the frame so a card painted
	// live and the same card drawn again by a replay are one card on one screen
	// (see Renderer.retainCardOnceLocked).
	EventID   string
	ToolPhase string // event.RunEventToolStarted ("tool_call_started") or RunEventToolCompleted ("tool_call_completed")
	// ToolOutputDelta marks Content as an incremental stdout/stderr chunk. The
	// TUI accumulates it into the existing running tool frame.
	ToolOutputDelta bool
	// RetainAsHistory prevents a completed execution attempt from being
	// overwritten by a later lifecycle event with the same StepID.
	RetainAsHistory bool
	// MarkdownBody marks Content as Markdown a card draws with the assistant's
	// own renderer instead of wrapping it as text. Only a peer message and its
	// delivery note set it: their content is somebody else's Markdown, while a
	// status card's "*" is part of what it says (plan 246 §3.3).
	MarkdownBody bool
	Duration     time.Duration
	Timestamp    time.Time

	// Marker replaces the one glyph a card's kind draws in front of its title
	// ("●" for a system card). Only a peer message sets it, with the arrow that
	// says which way the words travelled; empty leaves the kind's own mark. It
	// says what the card is, never what state it is in — state stays the
	// spinner, the ✗ and the ○.
	Marker string
}

type ApprovalSubmit struct {
	ActionID      string
	Approved      bool
	Cancelled     bool
	Reason        string
	KeyChord      string
	PolicyKind    string
	DetailPreview string
	AskAnswerJSON string
	// InPlace marks a decision for a gate answered where its call waits
	// (plan 127): the turn never stopped on it, so the answer completes the
	// action only — no abort, no resume dispatch.
	InPlace bool
}

type NewMessageMsg struct {
	Msg  Message
	turn *foregroundTurn
}
type ReasoningDoneMsg struct {
	turn      *foregroundTurn
	AgentID   string // optional: for subagent-specific reasoning finalization
	Timestamp time.Time
}

// AssistantDoneMsg seals the streamed assistant block of the agent it names:
// an answer-text block ended inside the response. Text that arrives after it
// opens a new block.
type AssistantDoneMsg struct {
	turn    *foregroundTurn
	AgentID string
}
type StreamResetMsg struct{ turn *foregroundTurn }

// TransportRetryMsg reports one transport failure of a run's LLM stream and
// the retry about to run — or, with Cleared set, that the retry is over: the
// retried request started producing output, or the retry loop returned. A
// non-Cleared message implies discard: the reducer drops the dead attempt's
// buffered text, the renderer withdraws its live blocks, and the Working
// line switches to the retry status until Cleared arrives. The foreground
// path fills turn; the subagent event path carries only AgentID.
type TransportRetryMsg struct {
	turn    *foregroundTurn
	AgentID string
	Retry   int
	Total   int
	Wait    time.Duration
	Err     error
	// Status is the HTTP status of the failure, 0 for transport errors; it
	// picks the status line's generic reason.
	Status  int
	Cleared bool
	// DropFinishedThinking: the resend also withdraws the thinking blocks the
	// dead attempt finished, not only the block still being streamed.
	DropFinishedThinking bool
	// DropAttemptOutput: the resend or give-up also withdraws finished
	// answer-text blocks of the dead attempt.
	DropAttemptOutput bool
}

// ResponseNoticeMsg is one line about the response itself — an answer the run
// finished from what completed, a stream retried without streaming — that
// belongs in the conversation. It is a message, not a status: the notice is
// recorded with the run's events and replays with it. The foreground path
// fills turn; the event path carries only AgentID.
type ResponseNoticeMsg struct {
	turn    *foregroundTurn
	AgentID string
	Kind    string
	Text    string
}
type RunStartedMsg struct {
	RunID string
	turn  *foregroundTurn
}

// FirstTokenMsg reports how long the run waited for the model's first output,
// the one wait the engine measured once for that run. The reducer holds it on
// the run so the live "Working" line can show it before the turn is over; the
// run's own "Worked for" line carries it too, read from the same value, once
// the turn ends. AgentID names the subagent execution the wait belongs to —
// held on that agent's own tally instead — and is empty for the
// conversation's run.
type FirstTokenMsg struct {
	RunID   string
	AgentID string
	Wait    time.Duration
	// SessionID is the conversation the run belongs to, resolved from the run
	// id — never from the screen. A run whose first token arrives while another
	// conversation is on display belongs to its own conversation's turn, and
	// the main loop checks this stamp at consume time (plan 522 B2).
	SessionID string
}

// sessionScopedUIMsg carries a UI message together with the conversation it was
// produced for. The main loop compares the stamp against the conversation on
// screen when it consumes the message, so a message queued while its own
// conversation was being looked at cannot land in another one the reader moved
// to in between (plan 522 B2). Producers cannot make that call: the queue they
// hand the message to is drained later, by a screen that may have changed.
type sessionScopedUIMsg struct {
	SessionID string
	Msg       any
}

// CopyOnSelectMsg tells the surface where features.copy_on_select stands after
// a turn boundary adopted the composed configuration. It is emitted
// unconditionally at every boundary — even when the sync found nothing new —
// because a /config write moves the renderer flag directly, and the boundary
// is where the adopted value gets the last word.
type CopyOnSelectMsg struct {
	Enabled bool
}
type RunEndedMsg struct {
	turn           *foregroundTurn
	RunID          string
	Error          string
	WorkedDuration time.Duration
	InputTokens    int // Phase 2 redesign: provider-reported prompt token count; 0 when provider doesn't expose it.
	OutputTokens   int // Phase 2 redesign: provider-reported completion token count; 0 when provider doesn't expose it.
	// RunArtifacts is every file the run delivered, read from the same rows
	// the run's end event carries. The turn's deliverables group unions them
	// with what the present_files steps showed live, so a file only the
	// engine's turn-end top-up registered still appears — replayed from the
	// same rows the web reads.
	RunArtifacts event.RunArtifacts
	// ClosesTurn marks the one run-end that also ends its whole turn: the
	// dispatch that ran it, the approval resume that continued it, or the
	// cancellation of the gate it was parked on. A turn's deliverables group is
	// drawn exactly at that close, so a turn that ran twice (an approval
	// resumed it) still shows one group. A replayed turn synthesizes its own
	// run-ends and leaves this false: replay draws the group from the stored
	// rows at the turn's end instead.
	ClosesTurn bool
	// EndedNormally says the run finished its work. The deliverables group is
	// what a finished turn hands over, so a turn the user stopped or a request
	// that failed draws none (owner 2026-11-23): its files are still on disk
	// and still recorded, but the turn says nothing about them.
	EndedNormally bool
}

// InputQueueChangedMsg is emitted when the conversation's input queue changes
// while a turn runs — a steer enqueued, refused, recalled or delivered, or a
// boundary consuming entries. The surface re-reads the queue: steers the model
// has received (InputQueue.TakeDelivered) move into the transcript so they do
// not silently disappear from the pending preview, and the composer's queue
// preview repaints.
type InputQueueChangedMsg struct {
	SessionID string
	Channel   string
}

// TokenUsageDeltaMsg is an internal UI event emitted when one LLM call
// returns provider usage during an active run. Reducers may fold it into
// transient counters without rendering a visible frame.
type TokenUsageDeltaMsg struct {
	RunID        string
	AgentID      string // non-empty for subagent usage; routes the delta to the owning fanout task
	InputTokens  int
	OutputTokens int
}

// A compaction reaches the reducer as its lifecycle events, one message each.
// CompactionID keys the one card all of them draw; AgentID routes that card to
// the subagent whose history was compacted, and is empty for the
// conversation's own.

type ContextCompactingMsg struct {
	CompactionID string
	AgentID      string
	Trigger      string
	TokensBefore int
}

type ContextCompactProgressMsg struct {
	CompactionID string
	AgentID      string
	Percent      int
	Phase        string
}

type ContextCompactedMsg struct {
	Payload event.ContextCompactedPayload
}

type ContextCompactFailedMsg struct {
	CompactionID string
	AgentID      string
	Error        string
	Cancelled    bool
}

// A /goal reaches the reducer as its lifecycle events: it opens with the
// objective, each continuation round opens with the check's reason for it, and
// it closes with how it ended.

type GoalStartedMsg struct {
	RunID     string
	Objective string
}

type GoalRoundStartedMsg struct {
	RunID        string
	Round        int
	Why          string
	CheckAgentID string
}

type GoalCompletedMsg struct {
	RunID   string
	Payload event.GoalCompletedPayload
}

// goalEventMessage is the message a goal's event reaches the reducer as, live
// and on replay alike, so a resumed session draws a goal's lines through the
// same reduction that drew them live.
func goalEventMessage(evt event.RunEvent) (any, bool) {
	switch evt.Type {
	case event.RunEventGoalStarted:
		var p event.GoalStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil, false
		}
		return GoalStartedMsg{RunID: evt.RunID, Objective: p.Objective}, true
	case event.RunEventGoalRoundStarted:
		var p event.GoalRoundStartedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil, false
		}
		return GoalRoundStartedMsg{RunID: evt.RunID, Round: p.Round, Why: p.Why, CheckAgentID: p.CheckAgentID}, true
	case event.RunEventGoalCompleted:
		var p event.GoalCompletedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil, false
		}
		return GoalCompletedMsg{RunID: evt.RunID, Payload: p}, true
	default:
		return nil, false
	}
}

// imageRejectedMessage is the one system line a provider's image refusal draws,
// live and on replay alike: one function so both surfaces say the same words.
// It names no image, because the provider's own sentence never does; it says
// what was done with the picture and where to go if the sight of it matters.
func imageRejectedMessage(evt event.RunEvent) (any, bool) {
	if evt.Type != event.RunEventImageRejected {
		// The type check is the gate, not the decode: every event payload is a
		// JSON object, so an unguarded decode would answer for all of them.
		return nil, false
	}
	var p event.ImageRejectedPayload
	if json.Unmarshal(evt.Payload, &p) != nil {
		return nil, false
	}
	return NewMessageMsg{Msg: Message{
		Kind:      MsgKindSystem,
		Content:   imageRejectedLine(p),
		RunID:     evt.RunID,
		Timestamp: evt.CreatedAt,
	}}, true
}

// imageRejectedLine is that sentence: what happened to the picture, and the one
// move that brings it back. Kept beside the message above so live and replay
// cannot drift.
func imageRejectedLine(p event.ImageRejectedPayload) string {
	model := strings.TrimSpace(p.Model)
	label := ""
	if model != "" {
		label = llm.FormatRowModelDisplay(strings.TrimSpace(p.Provider), model, p.CatalogProvider)
	}
	sentence := "an image in this turn was rejected by the provider; it was sent as a text note instead"
	if label != "" {
		sentence = "an image in this turn was rejected by " + label + "; it was sent as a text note instead"
	}
	sentence += " — switch model with /model to send pictures again"
	if reason := strings.TrimSpace(p.Reason); reason != "" {
		sentence += " (provider said: " + reason + ")"
	}
	return sentence
}

type QuitRequestedMsg struct {
	Reason string
}

// MigrationProgressMsg is one throttled checkpoint of a running import. It
// paints the migration progress card above the composer — never as ordinary
// transcript history — carrying the whole-run percent the bar fills to.
type MigrationProgressMsg struct {
	Stage   string
	Done    int
	Total   int
	Detail  string
	Percent int
}

// MigrationPreviewMsg carries a finished dry run. The surface shows the plan
// and asks for confirmation before anything is written; Run starts the real
// import when the user accepts.
type MigrationPreviewMsg struct {
	Plan   string
	Report string
	Run    func()
}

// MigrationDoneMsg carries a finished import's report. The report was
// persisted as a session event before this message is emitted, so what the
// user sees is what a resume replays.
type MigrationDoneMsg struct {
	Title  string
	Report string
	Err    error
}

// LSPRecommendationMsg asks the user whether to enable (or install and
// enable) a language server. It is shown as a modal; the answer goes back
// through ChatSession.DecideLSPRecommendation.
type LSPRecommendationMsg struct {
	Rec event.LSPRecommendation
}

// LSPInstallProgressMsg is one output line of an install the user started
// from a recommendation. It renders as the transient status line.
type LSPInstallProgressMsg struct {
	ServerID string
	Line     string
}

// LSPInstallDoneMsg ends that install.
type LSPInstallDoneMsg struct {
	ServerID string
	Text     string // the transcript line on success
	Err      string // the failure text, including the output tail
}

// SkillInstallProgressMsg is one checkpoint of a background skill install.
// It renders as a live card in the transcript, replaced in place by the next
// checkpoint and finally by SkillInstallDoneMsg carrying the same ID.
type SkillInstallProgressMsg struct {
	ID        string
	SourceRef string
	// Phase is the shared human phrase for what the install is doing now.
	Phase   string
	Elapsed time.Duration
}

// SkillInstallDoneMsg carries a finished install. Report is the body of the
// completed card; Err replaces it when the install failed.
type SkillInstallDoneMsg struct {
	ID        string
	SourceRef string
	Summary   string
	Report    string
	Elapsed   time.Duration
	Err       error
}

type SessionSwitchedMsg struct {
	SessionID string
	Title     string
	Reason    string
	Select    bool
}

// SlashPickerRequestedMsg asks the main loop to show the picker a slash
// command offered from a path that cannot show it itself.
type SlashPickerRequestedMsg struct{ Picker *turn.Picker }
type SessionSelectionRequestedMsg struct{}
type PermissionManagementRequestedMsg struct{}
type SkillSelectionRequestedMsg struct{}

type TokenBudgetUpdatedMsg struct {
	// AgentID is the roster key of the agent whose context the budget
	// measures; empty is the primary agent's, the one the main footer shows.
	AgentID              string
	Model                string
	TokenUsage           int
	PercentLeft          int
	ContextWindow        int
	EffectiveWindow      int
	AutoCompactThreshold int
}

// SessionRateUpdatedMsg carries the engine's current-session output-rate
// reading (already rounded to one decimal) for the conversation footer.
type SessionRateUpdatedMsg struct {
	RunID string
	Rate  float64
}

// SubagentRateUpdatedMsg carries one subagent's own output-rate reading
// (already rounded to one decimal) for that subagent's view footer.
type SubagentRateUpdatedMsg struct {
	AgentID string
	RunID   string
	Rate    float64
}

type PlanUpdatedMsg struct {
	Payload event.PlanUpdatedPayload
}

// SubagentSpawnedMsg is emitted when a subagent run is dispatched. The reducer
// converts it into a FrameStatus carrying AgentID so renderer can open a
// subagent block and tag downstream frames produced by that run.
type SubagentSpawnedMsg struct {
	AgentID   string
	AgentType string
	TaskID    string
	// Title is the short name the dispatching agent gave this task, and is what
	// a roster row and a task card show. Task is the whole prompt it sent.
	Title string
	// Task is the prompt the dispatching agent sent this subagent. It opens the
	// subagent's own view, where it is the first message: without it that view
	// starts mid-conversation, showing answers to a question the reader cannot
	// see.
	Task             string
	ParentToolCallID string
	TaskIndex        int
	ExecutionID      string
	// The model this execution runs on, as the engine resolved it once at
	// dispatch: an override the user picked, a type's own chain, or nothing —
	// which means the conversation's model, and is left for the footer to
	// name only when the spawn actually said one.
	ModelProvider string
	Model         string
	// CatalogProvider is the provider whose data describes the model's row,
	// for a custom row: the footer names the row by it (owner 2026-12-14).
	CatalogProvider string
	ReasoningEffort string
	Timestamp       time.Time
}

// SubagentEndedMsg is emitted when a subagent run reaches a terminal state
// (completed / failed / cancelled). Reducer closes the subagent block, folds
// counters back into the parent context, and emits a FrameStatus with the
// final Status.
type SubagentEndedMsg struct {
	AgentID          string
	AgentType        string
	TaskID           string
	Status           string
	Error            string
	Output           string
	ParentToolCallID string
	TaskIndex        int
	ExecutionID      string
	// FirstToken is the wait this execution's own model cost before its first
	// output, as the ended event persists it — the durable record of a wait
	// whose first_token event is push-only and never reaches a reload. A
	// replay reads the wait back from here; live carries the same value the
	// FirstTokenMsg already fed, and the tracker keeps the first write.
	FirstToken time.Duration
	// FinishedAt is when this execution actually stopped — the ended event's
	// payload when it carries one, the event's own timestamp otherwise. A
	// task row's final elapsed time is measured to here, so a reaped
	// execution reports the moment it was last seen, not the moment the
	// reaper said so.
	FinishedAt time.Time
	Timestamp  time.Time
}

// SubagentInputDeliveredMsg is a message handed to a running subagent at a
// tool boundary (the engine's subagent_input_delivered event). The reducer
// draws it in that subagent's own view, the way a delivered steer is drawn in
// the conversation, so a message queued and then delivered does not silently
// vanish from the preview. Origin decides which card: the person's own words
// when it is empty, a peer's letter when another agent wrote it.
type SubagentInputDeliveredMsg struct {
	AgentID string
	RunID   string
	Text    string
	Origin  string
}

// SubagentPausedMsg is a subagent the user interrupted from its own view (the
// engine's subagent_paused event): its attempt stopped and the execution waits
// for the user's next message. The reducer closes what the attempt was saying
// and marks the pause in that subagent's view.
type SubagentPausedMsg struct {
	AgentID string
	RunID   string
}

// SubagentInputReturnedMsg carries what an execution of a subagent ended
// without taking: every message the user sent it that it never read, in the
// order they were written. The subagent is idle then and takes no messages, so
// the surface gives them back to the user — in the conversation's composer,
// where the user decides whether to tell the dispatching agent about them.
type SubagentInputReturnedMsg struct {
	AgentKey string
	Returned []ComposerSubmission
}

// SubagentQueueChangedMsg reports that a subagent's input queue changed on the
// engine's side — a steer handed to its model at a tool boundary, or the queue
// settled when an execution ended. The subagent's view reads that queue on
// every paint of its composer, but these changes happen off the event loop, so
// without this message nothing repaints and the preview keeps a message the
// model already has.
type SubagentQueueChangedMsg struct {
	SessionID string
	AgentKey  string
}

// PlanReviewStartedMsg opens a plan review's card. The review request itself is
// the review run's dispatch: the reviewer's subagent_spawned names the ReviewID
// as its parent tool call, so the card binds its task exactly the way a
// subagent_run card does.
type PlanReviewStartedMsg struct {
	ReviewID string
	Provider string
	Model    string
	// CatalogProvider is the provider whose data describes the reviewer's
	// row: the review card names a custom reviewer by it (owner 2026-12-14).
	CatalogProvider string
}

// PlanReviewReviewedMsg closes the card PlanReviewStartedMsg opened, with the
// review's outcome: "done", "stopped", "timed_out" or "failed". A failure whose
// reviewer never started (the model is not configured, there is no plan) reads
// "Failed to start"; the reviewer's own failures arrive as its ended event.
type PlanReviewReviewedMsg struct {
	ReviewID string
	Provider string
	Model    string
	// CatalogProvider, as on PlanReviewStartedMsg.
	CatalogProvider string
	Outcome         string
	Error           string
}

type ApproveFn func(ApprovalSubmit)

type toolDisplayMode int

const (
	toolDisplayModeOnRequest toolDisplayMode = iota
	toolDisplayModeCompactInput
)

func (s *ChatSession) notifyToolStepHooks(ctx context.Context, sessionID, runID, channel string, evt tool.StepEvent) {
	if s == nil {
		return
	}
	if !tool.ToolStepUserVisible(evt) {
		return
	}
	evt = tool.NormalizeToolStepForDisplay(evt)
	if evt.Kind == tool.StepKindToolOutputDelta {
		chunk, _ := evt.Output["chunk"].(string)
		if chunk == "" {
			return
		}
		meta := tool.EnrichToolMeta(ctx, tool.BuildToolMeta(evt))
		s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
			Kind:            MsgKindTool,
			StepID:          strings.TrimSpace(evt.StepID),
			ToolName:        strings.TrimSpace(evt.ToolName),
			Content:         chunk,
			Summary:         toolStepSummary(evt),
			Facts:           tool.CardFactsJSON(evt),
			ToolMeta:        meta,
			AgentID:         strings.TrimSpace(meta.AgentID),
			RunID:           strings.TrimSpace(runID),
			ToolPhase:       evt.Kind,
			ToolOutputDelta: true,
			RetainAsHistory: evt.RetainAsHistory,
			Timestamp:       time.Now(),
		}})
		return
	}
	if evt.Kind == tool.StepKindToolParallelStarted || evt.Kind == tool.StepKindToolParallelCompleted {
		s.notifyToolBatchSummary(ctx, sessionID, evt)
		return
	}
	rendered, ok := s.renderToolStepNotification(sessionID, runID, channel, evt)
	meta := tool.EnrichToolMeta(ctx, tool.BuildToolMeta(evt))
	summary := toolStepSummary(evt)
	mode := toolDisplayModeOnRequest
	if strings.HasPrefix(strings.TrimSpace(evt.ToolName), "mcp__") && (evt.Kind == tool.StepKindToolStarted || stepRequiresApprovalStepEvent(evt)) {
		mode = toolDisplayModeCompactInput
	}
	if !ok {
		if strings.TrimSpace(summary) == "" {
			return
		}
		body := ""
		if body == "" && mode == toolDisplayModeCompactInput {
			body = compactToolInputBody(meta)
		}
		// The ChatSession dispatcher enqueues in FIFO order without invoking the
		// surface callback from this StepHook, so tool boundaries stay ordered
		// without allowing a blocked UI sink to stall tool execution.
		s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
			Kind:            MsgKindTool,
			StepID:          strings.TrimSpace(evt.StepID),
			ToolName:        strings.TrimSpace(evt.ToolName),
			FilePath:        extractFilePathFromEvent(evt),
			Content:         body,
			Summary:         summary,
			Facts:           tool.CardFactsJSON(evt),
			ToolMeta:        meta,
			AgentID:         strings.TrimSpace(meta.AgentID),
			ToolPhase:       evt.Kind,
			Duration:        evt.Duration,
			RetainAsHistory: evt.RetainAsHistory,
			Timestamp:       time.Now(),
		}})
		return
	}
	rendered.ToolMeta = meta
	body := strings.TrimSpace(rendered.DisplayBody)
	if body == "" && mode == toolDisplayModeCompactInput {
		body = compactToolInputBody(meta)
	}
	if body == "" && strings.TrimSpace(summary) == "" {
		return
	}
	// See the fallback branch above: keep the producer ordering without making
	// tool execution wait for the TUI consumer.
	s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
		Kind:            MsgKindTool,
		StepID:          strings.TrimSpace(evt.StepID),
		ToolName:        strings.TrimSpace(rendered.Input.ToolName),
		FilePath:        extractFilePathFromEvent(evt),
		Content:         body,
		Summary:         summary,
		Facts:           rendered.Facts,
		ToolMeta:        meta,
		AgentID:         strings.TrimSpace(meta.AgentID),
		ToolPhase:       evt.Kind,
		Duration:        evt.Duration,
		RetainAsHistory: evt.RetainAsHistory,
		Timestamp:       time.Now(),
	}})
}

// renderToolStepNotification renders one tool step's notification, facts first
// (plan 521C): a session whose process composes the card renderer reads it
// here, and a session assembled without one keeps the legacy producer. Both
// apply the same visibility gates and wording — the renderer's contract pins
// its output to the legacy one — and both carry the step's facts.
func (s *ChatSession) renderToolStepNotification(sessionID, runID, channel string, evt tool.StepEvent) (tool.RenderedNotification, bool) {
	if cards := s.stepCards(); cards != nil {
		return cards.ToolStepNotification(sessionID, runID, channel, evt)
	}
	rendered, ok := tool.BuildToolStepNotification(sessionID, runID, channel, evt)
	if !ok {
		return tool.RenderedNotification{}, false
	}
	body := s.renderToolStepBody(rendered.Facts, evt)
	if strings.TrimSpace(body) == "" {
		if strings.EqualFold(strings.TrimSpace(evt.ToolName), "skill") && strings.TrimSpace(evt.Error) == "" {
			return tool.RenderedNotification{}, false
		}
		body = strings.TrimSpace(evt.Error)
	}
	rendered.DisplayBody = body
	rendered.Input.Message = body
	return rendered, true
}

// factsStepBody renders a settled step's display body from its facts through
// the session's injected card renderer (plan 521E): what the facts vouch for,
// and nothing for a session with no renderer.
func (s *ChatSession) factsStepBody(factsJSON json.RawMessage, toolName string, input, output map[string]any) string {
	evt := tool.StepEvent{
		Kind:     event.RunEventToolCompleted,
		ToolName: strings.TrimSpace(toolName),
		Input:    input,
		Output:   output,
	}
	return s.renderToolStepBody(factsJSON, evt)
}

func stepRequiresApprovalStepEvent(evt tool.StepEvent) bool {
	if strings.TrimSpace(evt.ActionID) != "" || strings.TrimSpace(evt.ActionKind) != "" {
		return true
	}
	return boolValueFromMap(evt.Output, "requires_action")
}

func compactToolInputBody(meta tool.ToolMeta) string {
	if len(meta.Input) == 0 {
		return ""
	}
	b, err := json.MarshalIndent(meta.Input, "", "  ")
	if err != nil {
		return ""
	}
	return "input:\n\n```json\n" + string(b) + "\n```"
}

func (s *ChatSession) notifyToolBatchSummary(ctx context.Context, sessionID string, evt tool.StepEvent) {
	summary := strings.TrimSpace(stringValueFromMap(evt.Output, "summary"))
	if summary == "" {
		summary = toolStepSummary(evt)
	}
	summary = normalizeToolBatchSummary(evt, summary)
	if summary == "" {
		return
	}
	meta := tool.EnrichToolMeta(ctx, tool.BuildToolMeta(evt))
	// Preserve producer order through ChatSession's nonblocking dispatcher; in
	// particular the parallel batch summary must precede its child tool cards.
	s.notifyUIForSession(sessionID, NewMessageMsg{Msg: Message{
		Kind:      MsgKindTool,
		StepID:    strings.TrimSpace(evt.StepID),
		ToolName:  strings.TrimSpace(evt.ToolName),
		Summary:   summary,
		ToolMeta:  meta,
		AgentID:   strings.TrimSpace(meta.AgentID),
		RunID:     strings.TrimSpace(tool.RunIDFromContext(ctx)),
		ToolPhase: strings.TrimSpace(evt.Kind),
		Duration:  evt.Duration,
		Timestamp: time.Now(),
	}})
}

func normalizeToolBatchSummary(evt tool.StepEvent, summary string) string {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return ""
	}
	if strings.TrimSpace(evt.Kind) != tool.StepKindToolParallelStarted && strings.TrimSpace(evt.Kind) != tool.StepKindToolParallelCompleted {
		return summary
	}
	if strings.TrimSpace(evt.ToolName) != "read_file" {
		return summary
	}
	if rest, ok := strings.CutPrefix(summary, "Read "); ok {
		return "running read " + strings.TrimSpace(rest)
	}
	return summary
}

func toolStepSummary(evt tool.StepEvent) string {
	if summary := tool.SummarizeToolStep(evt); strings.TrimSpace(summary) != "" {
		return strings.TrimSpace(summary)
	}
	tool := strings.TrimSpace(evt.ToolName)
	if errText := strings.TrimSpace(evt.Error); errText != "" {
		return "failed: " + truncateSummary(errText)
	}
	switch tool {
	case "skill":
		if name := stringValueFromMap(evt.Input, "command"); name != "" {
			return name + " loaded"
		}
	case "read_file":
		if path := extractFilePathFromInput(evt.Input); path != "" {
			return pathBaseOrPath(path)
		}
	case "shell":
		if cmd := stringValueFromMap(evt.Input, "command"); cmd != "" {
			return truncateSummary(cmd)
		}
	}
	if summary := stringValueFromMap(evt.Output, "summary"); summary != "" {
		return truncateSummary(summary)
	}
	if path := extractFilePathFromInput(evt.Input); path != "" {
		return pathBaseOrPath(path)
	}
	for _, key := range []string{"stdout_bytes", "stderr_bytes", "omitted_bytes", "bytes"} {
		if n := intValueFromMap(evt.Output, key); n > 0 {
			return formatByteCount(n)
		}
	}
	for _, key := range []string{"result_lines", "stdout_lines"} {
		if n := intValueFromMap(evt.Output, key); n > 0 {
			if n == 1 {
				return "1 line"
			}
			return strconv.Itoa(n) + " lines"
		}
	}
	if text := stringValueFromMap(evt.Output, "preview_text"); text != "" {
		return summarizeLineCount(text)
	}
	if len(evt.Output) > 0 {
		return "done"
	}
	return "ok"
}

func pathBaseOrPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return path
	}
	last := strings.TrimSpace(parts[len(parts)-1])
	if last == "" {
		return path
	}
	return last
}

func intValueFromMap(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	switch v := m[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func formatByteCount(n int) string {
	if n < 1024 {
		return strconv.Itoa(n) + " bytes"
	}
	if n < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

func summarizeLineCount(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return "ok"
	}
	lines := strings.Count(text, "\n") + 1
	if lines == 1 {
		return truncateSummary(text)
	}
	return strconv.Itoa(lines) + " lines"
}

func truncateSummary(s string) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	const maxRunes = 72
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func extractFilePathFromInput(input map[string]any) string {
	if input == nil {
		return ""
	}
	for _, key := range []string{"file_path", "path", "full_path", "abs_path"} {
		if fp, ok := input[key].(string); ok {
			if fp = strings.TrimSpace(fp); fp != "" {
				return fp
			}
		}
	}
	return ""
}

// extractFilePathFromEvent resolves the display file path for a tool step.
// It checks the input first (read_file/write_file/edit_file carry file_path
// in their arguments).
func extractFilePathFromEvent(evt tool.StepEvent) string {
	// A read_file whose path was repaired into the skill catalog read a
	// different file than the arguments name; the card has to name the file
	// that was actually read.
	if fp := tool.RepairedReadPath(evt); fp != "" {
		return fp
	}
	return extractFilePathFromInput(evt.Input)
}

// isSkillTool was the natural-language prefix check that recognized an
// explicit skill step from its ToolDescription. Skill steps now carry their
// identity in structured StepEvent fields (Category/SkillName/SkillPath), so
// the surface never inspects descriptions.

func (s *ChatSession) publishRunEvent(ctx context.Context, evt event.RunEvent) error {
	if s == nil {
		return nil
	}
	// A stream fragment — the words of an answer or reasoning block, a chunk of
	// a tool's output — is painted but never stored. The words live once, in the
	// transcript (written as each block ends), and a tool's output on its
	// completed step; storing the fragment too would duplicate the durable
	// record and grow the log without bound. It passes markEventShownOnce
	// because it has no derived identity, which is exactly right: there is
	// nothing to dedupe a fragment against.
	if s.runSvc() != nil && strings.TrimSpace(evt.SessionID) != "" && !event.IsPushOnlyStreamEvent(evt.Type) {
		persisted, inserted, err := s.runSvc().AppendSessionEventOnce(ctx, state.SessionEvent{
			ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
			Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
		})
		switch {
		case errors.Is(err, state.ErrSessionNotStarted):
			// The conversation has not started: the event is shown and belongs
			// to no session's history. A resume re-observes whatever still
			// holds, against the session that exists by then.
		case err != nil:
			return err
		case !inserted:
			// The event is already in the session's log, so it has already been
			// shown: this is a producer observing the same fact a second time —
			// a surface that resubscribed and replayed its state, a reconnected
			// client — and not a second occurrence. The store is what makes that
			// decidable; a surface's own memory of what it has sent would not
			// survive a restart, and the duplicate it let through would be a
			// second error block for one failure.
			return nil
		default:
			evt = turn.RunEventFromRecord(persisted)
		}
	}
	// The store has said its piece (or had no session row to say it against):
	// recording and painting are two decisions, and a fact this surface has
	// already painted once in this conversation is not painted again. This is
	// the publishing half's counterpart of the store's dedupe for the window
	// where no session row exists yet — see markEventShownOnce.
	if !s.markEventShownOnce(evt.SessionID, evt.ID) {
		return nil
	}
	switch evt.Type {
	case event.RunEventAssistantDelta:
		var p event.AssistantDeltaPayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.Text != "" {
			s.notifyUIForSession(evt.SessionID, NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: p.Text, AgentID: p.AgentID, RunID: evt.RunID, Timestamp: evt.CreatedAt}})
		}
	case event.RunEventReasoningDelta:
		var p event.ReasoningDeltaPayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.Text != "" {
			s.notifyUIForSession(evt.SessionID, NewMessageMsg{Msg: Message{Kind: MsgKindReasoning, Content: p.Text, AgentID: p.AgentID, RunID: evt.RunID, Timestamp: evt.CreatedAt}})
		}
	case event.RunEventReasoningDone:
		var p event.ReasoningDonePayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, ReasoningDoneMsg{AgentID: p.AgentID, Timestamp: evt.CreatedAt})
		}
	case event.RunEventAssistantDone:
		var p event.AssistantDonePayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, AssistantDoneMsg{AgentID: p.AgentID})
		}
	case event.RunEventTransportRetry:
		var p event.TransportRetryPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			var err error
			if p.Error != "" {
				err = errors.New(p.Error)
			}
			s.notifyUIForSession(evt.SessionID, TransportRetryMsg{
				AgentID:              p.AgentID,
				Retry:                p.Retry,
				Total:                p.Total,
				Wait:                 time.Duration(p.WaitMs) * time.Millisecond,
				Err:                  err,
				Status:               p.Status,
				Cleared:              p.Cleared,
				DropFinishedThinking: p.DropFinishedThinking,
				DropAttemptOutput:    p.DropAttemptOutput,
			})
		}
	case event.RunEventResponseNotice:
		var p event.ResponseNoticePayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, ResponseNoticeMsg{AgentID: p.AgentID, Kind: p.Kind, Text: p.Text})
		}
	case event.RunEventUsageDelta:
		var p event.UsageDeltaPayload
		if json.Unmarshal(evt.Payload, &p) == nil && (p.InputTokens != 0 || p.OutputTokens != 0) {
			s.notifyUIForSession(evt.SessionID, TokenUsageDeltaMsg{RunID: evt.RunID, AgentID: p.AgentID, InputTokens: p.InputTokens, OutputTokens: p.OutputTokens})
		}
	case event.RunEventPeerMessageHeld:
		// A held peer message is a question for the person, and the loop is
		// the only place that may ask it (plan 199 §3.3).
		var p event.PeerMessageHeldPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.MsgID) != "" {
			s.notifyUIForSession(evt.SessionID, PeerHeldMsg{SessionID: evt.SessionID, Held: p})
		}
	case event.RunEventPeerMessageSettled:
		// The same event settles the prompt that is still on screen — an
		// expiry nobody answered, or a release answered through /peers.
		var p event.PeerMessageSettledPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.MsgID) != "" {
			s.notifyUIForSession(evt.SessionID, PeerSettledMsg{SessionID: evt.SessionID, MsgID: p.MsgID, Outcome: p.Outcome})
		}
	case event.RunEventToolStarted:
		var p event.ToolCallStartedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			summary := firstNonEmpty(factsSummaryFromJSON(p.DisplayFacts), p.Description)
			msg := subagentToolStepMsg(evt, p.StepID, p.ToolName, summary, p.ToolMeta, evt.Type)
			msg.Msg.Facts = p.DisplayFacts
			s.notifyUIForSession(evt.SessionID, msg)
		}
	case event.RunEventToolCompleted:
		var p event.ToolCallCompletedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			summary := firstNonEmpty(factsSummaryFromJSON(p.DisplayFacts), p.Description)
			msg := subagentToolStepMsg(evt, p.StepID, p.ToolName, summary, p.ToolMeta, evt.Type)
			msg.Msg.Facts = p.DisplayFacts
			msg.Msg.Content = s.factsStepBody(p.DisplayFacts, p.ToolName, p.ToolMeta.Input, p.Output)
			msg.Msg.Duration = time.Duration(p.DurationSeconds * float64(time.Second))
			msg.Msg.RetainAsHistory = p.RetainAsHistory
			s.notifyUIForSession(evt.SessionID, msg)
		}
	case event.RunEventToolOutputDelta:
		var p event.ToolCallOutputDeltaPayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.Text != "" {
			msg := subagentToolStepMsg(evt, p.StepID, p.ToolName, factsSummaryFromJSON(p.DisplayFacts), p.ToolMeta, evt.Type)
			msg.Msg.Content = p.Text
			msg.Msg.Facts = p.DisplayFacts
			msg.Msg.ToolOutputDelta = true
			s.notifyUIForSession(evt.SessionID, msg)
		}
	case event.RunEventPlanUpdated:
		var p event.PlanUpdatedPayload
		if json.Unmarshal(evt.Payload, &p) == nil && (len(p.Items) > 0 || strings.TrimSpace(p.Title) != "" || p.Total > 0) {
			s.notifyUIForSession(evt.SessionID, PlanUpdatedMsg{Payload: p})
		}
	case event.RunEventSubagentSpawned:
		var p event.SubagentSpawnedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, SubagentSpawnedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Title: p.Title, Task: p.Task, ParentToolCallID: p.ParentToolCallID, TaskIndex: p.TaskIndex, ExecutionID: p.ExecutionID, ModelProvider: p.ModelProvider, Model: p.Model, CatalogProvider: p.CatalogProvider, ReasoningEffort: p.ReasoningEffort, Timestamp: evt.CreatedAt})
		}
	case event.RunEventSubagentEnded:
		var p event.SubagentEndedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, SubagentEndedMsg{AgentID: p.AgentID, AgentType: p.AgentType, TaskID: p.TaskID, Status: p.Status, Error: p.Error, Output: p.Output, ParentToolCallID: p.ParentToolCallID, TaskIndex: p.TaskIndex, ExecutionID: p.ExecutionID, FirstToken: time.Duration(p.FirstTokenMs) * time.Millisecond, FinishedAt: time.UnixMilli(p.FinishedAtMs), Timestamp: evt.CreatedAt})
		}
	case event.RunEventSubagentInputDelivered:
		// A message reached a running subagent's model at a tool boundary: it
		// is drawn in that subagent's own view, exactly as a delivered steer is
		// drawn in the conversation — the person's own words as theirs, a peer
		// letter as the card its sender's name belongs on.
		var p event.SubagentInputDeliveredPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.AgentID) != "" && strings.TrimSpace(p.Text) != "" {
			s.notifyUIForSession(evt.SessionID, SubagentInputDeliveredMsg{AgentID: strings.TrimSpace(p.AgentID), RunID: evt.RunID, Text: strings.TrimSpace(p.Text), Origin: strings.TrimSpace(p.Origin)})
		}
	case event.RunEventSubagentPaused:
		var p event.SubagentPausedPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.AgentID) != "" {
			s.notifyUIForSession(evt.SessionID, SubagentPausedMsg{AgentID: strings.TrimSpace(p.AgentID), RunID: evt.RunID})
		}
	case event.RunEventFirstToken:
		// One subagent execution's wait for its model's first output, measured
		// once by the engine the same way the conversation's own wait is. The
		// agent id routes it to that subagent's tally, so its Working line and
		// Worked-for line show the wait the conversation's lines already do.
		var p event.FirstTokenPayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.FirstTokenMs > 0 {
			s.notifyUIForSession(evt.SessionID, FirstTokenMsg{RunID: evt.RunID, AgentID: strings.TrimSpace(p.AgentID), Wait: time.Duration(p.FirstTokenMs) * time.Millisecond})
		}
	case event.CompactEventBudgetUpdated:
		// A per-agent context budget (it carries the roster key) routes to
		// that subagent's own footer. The engine's turn-end primary record
		// (no agent id) refreshes the conversation's.
		var p event.TokenBudgetUpdatedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, tokenBudgetMsgFromPayload(p))
		}
	case event.RunEventSessionRate:
		var p event.SessionRatePayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.OutputTokensPerSecond > 0 {
			s.notifyUIForSession(evt.SessionID, SessionRateUpdatedMsg{RunID: evt.RunID, Rate: p.OutputTokensPerSecond})
		}
	case event.RunEventSubagentRate:
		var p event.SubagentRatePayload
		if json.Unmarshal(evt.Payload, &p) == nil && p.OutputTokensPerSecond > 0 && strings.TrimSpace(p.AgentID) != "" {
			s.notifyUIForSession(evt.SessionID, SubagentRateUpdatedMsg{AgentID: strings.TrimSpace(p.AgentID), RunID: evt.RunID, Rate: p.OutputTokensPerSecond})
		}
	// Both approval branches below are replay-and-subagent only: their guard
	// stays. A conversation approval never reaches them, because the live
	// surface already shows its gate as a tool card and its answer as the
	// confirmation line, so notifying here as well would stack a second card and
	// a second line on top of the ones on screen. What the conversation's own
	// approval needs from the event log is on the replay side (pkg/tui/commands.go):
	// the gate is the tool call itself, and the confirmation line is a frame.
	case event.RunEventApprovalReq:
		var p event.ApprovalRequestedPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.AgentID) != "" {
			s.notifyUIForSession(evt.SessionID, replayApprovalMessage(evt, p.AgentID, p.ActionID, p.ActionKind, "waiting approval", p.Message))
		}
	case event.RunEventApprovalResolved:
		var p event.ApprovalResolvedPayload
		if json.Unmarshal(evt.Payload, &p) == nil && strings.TrimSpace(p.AgentID) != "" {
			s.notifyUIForSession(evt.SessionID, replayApprovalMessage(evt, p.AgentID, p.ActionID, p.ActionKind, firstNonEmpty(p.Decision, "resolved"), p.Reason))
		}
	case event.RunEventGoalStarted, event.RunEventGoalRoundStarted, event.RunEventGoalCompleted:
		if msg, ok := goalEventMessage(evt); ok {
			s.notifyUIForSession(evt.SessionID, msg)
		}
	// The provider refused an image this turn carried, and the request went on
	// with a text note in its place: one system line says so, because the answer
	// that follows cannot see the picture and nothing else would explain that.
	// The same sentence is what a resumed session replays
	// (pkg/tui/commands.go replayImageRejectedMessage).
	case event.RunEventImageRejected:
		if msg, ok := imageRejectedMessage(evt); ok {
			s.notifyUIForSession(evt.SessionID, msg)
		}
	// A plan review's two events are its card: the request opens it, the
	// outcome closes it, and the reviewer's own spawned event binds to it
	// through the ReviewID the way any subagent binds to its dispatching call.
	case event.RunEventPlanReviewStarted:
		var p event.PlanReviewStartedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, PlanReviewStartedMsg{ReviewID: p.ReviewID, Provider: p.Provider, Model: p.Model, CatalogProvider: p.CatalogProvider})
		}
	case event.RunEventPlanReviewed:
		var p event.PlanReviewedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, PlanReviewReviewedMsg{ReviewID: p.ReviewID, Provider: p.Provider, Model: p.Model, CatalogProvider: p.CatalogProvider, Outcome: p.Outcome, Error: p.Error})
		}
	case event.RunEventContextCompacting:
		var p event.ContextCompactingPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, ContextCompactingMsg{CompactionID: p.CompactionID, AgentID: p.AgentID, Trigger: p.Trigger, TokensBefore: p.TokensBefore})
		}
	case event.RunEventContextCompactProgress:
		var p event.ContextCompactProgressPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, ContextCompactProgressMsg{CompactionID: p.CompactionID, AgentID: p.AgentID, Percent: p.Percent, Phase: p.Phase})
		}
	case event.RunEventContextCompactError:
		var p event.ContextCompactFailedPayload
		if json.Unmarshal(evt.Payload, &p) == nil {
			s.notifyUIForSession(evt.SessionID, ContextCompactFailedMsg{CompactionID: p.CompactionID, AgentID: p.AgentID, Error: p.Error, Cancelled: p.Cancelled})
		}
	case event.RunEventContextCompacted:
		var p event.ContextCompactedPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil
		}
		s.notifyUIForSession(evt.SessionID, ContextCompactedMsg{Payload: p})
		// The footer reads the last response's prompt, which described the
		// history that was just replaced. Until the next response reports
		// again, the checkpoint's own size is what the context holds. A
		// subagent's compaction leaves the conversation's context as it was;
		// its own gauge is recomputed the same instant, from its worker
		// session, and stays in its view.
		if agentID := strings.TrimSpace(p.AgentID); agentID == "" {
			if budget, ok := s.tokenBudgetMessageFromUsage(evt.SessionID, p.TokensAfter); ok {
				s.notifyUIForSession(evt.SessionID, budget)
			}
		} else if payload, ok := run.SubagentContextBudget(context.Background(), s.conversationRunner(evt.SessionID), evt.SessionID, agentID); ok {
			s.notifyUIForSession(evt.SessionID, tokenBudgetMsgFromPayload(payload))
		}
	// A turn error is durable and it is the surface's own conversation, so the
	// live path renders it here rather than only on replay. Without this branch
	// the event was written to the session log and nothing ever showed it: the
	// live error block came from the run's return value and the log had no
	// reader, so a failure that only ever existed as an event — an MCP startup
	// failure, which has no run of its own to return from — reached the user's
	// transcript only after a resume.
	case event.RunEventTurnError:
		s.notifyTurnError(evt)
	// The engine's auto-continue lifecycle: the wait is drawn from these, so a
	// continuation armed, cancelled or fired by any path reads the same.
	case event.RunEventAutoContinueScheduled, event.RunEventAutoContinueCancelled:
		if msg, ok := autoContinueUIMessage(evt); ok {
			s.notifyUIForSession(evt.SessionID, msg)
		}
	// The idle composer's next-step offer: a live-only fact, drawn by the
	// composer rather than replayed. The unused-offer backoff is silent.
	case event.RunEventPromptSuggested:
		if msg, ok := promptSuggestionUIMessage(evt); ok {
			s.notifyUIForSession(evt.SessionID, msg)
		}
	// The paid-tier choice is the sibling of that wait: it is drawn from the
	// engine's own offer, so answering it on either surface answers the same one.
	case event.RunEventPaidTierOffered:
		if msg, ok := paidTierUIMessage(evt); ok {
			s.notifyUIForSession(evt.SessionID, msg)
		}
	// A language-server recommendation is the user's to answer, not the
	// model's: the event is persisted above (so a reconnect does not ask
	// twice) and only the live surface opens the modal. Replay reads the
	// answer's transcript line, never this.
	case event.RunEventLSPRecommendation:
		var p event.LSPRecommendation
		if json.Unmarshal(evt.Payload, &p) == nil && p.ID != "" {
			s.notifyUIForSession(evt.SessionID, LSPRecommendationMsg{Rec: p})
		}
	}
	return nil
}

// markEventShownOnce claims the right to paint one event carrying a derived
// (stable) identity in one conversation: the first delivery returns true,
// every later delivery of the same (session, event id) returns false.
//
// The store is and stays the arbiter once a session row exists — its
// UNIQUE(session_id,event_id) is what keeps a resubscribing surface quiet, not
// this memory. What the store cannot arbitrate is the window where the
// conversation has not started yet (state.ErrSessionNotStarted): the event is
// shown and stored nowhere, so a subscription that replays its snapshot — a
// registry transition, the generation settling, every later Load — would
// redeliver the same fact with no one to say it was already painted. This
// memory is that someone, and only that: it is per process and per surface,
// keyed per conversation, and deliberately unpersisted. A restart re-observes
// what still holds, which is the same rule the store's own absence follows.
//
// Events with no derived identity (empty session or event id) always pass:
// they are one-shot occurrences with nothing to dedupe on.
func (s *ChatSession) markEventShownOnce(sessionID, eventID string) bool {
	if s == nil {
		return true
	}
	sessionID = strings.TrimSpace(sessionID)
	eventID = strings.TrimSpace(eventID)
	if sessionID == "" || eventID == "" {
		return true
	}
	key := sessionID + "\x00" + eventID
	s.shownEventsMu.Lock()
	defer s.shownEventsMu.Unlock()
	if s.shownEvents == nil {
		s.shownEvents = make(map[string]struct{})
	}
	if _, seen := s.shownEvents[key]; seen {
		return false
	}
	s.shownEvents[key] = struct{}{}
	return true
}

// notifyTurnError draws one turn-error event the way the live path does. A
// producer whose event has no session to be persisted against — a startup
// failure that happened before the conversation existed — draws it through here
// so the user still sees it.
func (s *ChatSession) notifyTurnError(evt event.RunEvent) {
	var p event.TurnErrorPayload
	if json.Unmarshal(evt.Payload, &p) != nil {
		return
	}
	text := turnErrorDisplayText(p)
	if text == "" {
		return
	}
	s.notifyUIForSession(evt.SessionID, NewMessageMsg{Msg: Message{
		Kind: MsgKindError, Content: text, Title: p.Title, Timestamp: evt.CreatedAt,
		EventID: strings.TrimSpace(evt.ID),
	}})
}

// turnErrorDisplayText is the body a turn-error event shows: the runtime's
// sentence when it has one, else the message, else the detail's provider text.
// Both the live path and the replay path read it, so a failure reads the same
// whether it just happened or was replayed from the log.
func turnErrorDisplayText(p event.TurnErrorPayload) string {
	if text := strings.TrimSpace(p.Error); text != "" {
		return text
	}
	if text := strings.TrimSpace(p.Message); text != "" {
		return text
	}
	if p.Detail != nil {
		return strings.TrimSpace(p.Detail.ProviderMessage)
	}
	return ""
}

// runPlanFacts is the run's final checklist state, the facts every way a run
// ends carries — the same lookup the gateway closes its runs with.
func (s *ChatSession) runPlanFacts(ctx context.Context, runID string) event.RunPlanFacts {
	if s == nil || s.runSvc() == nil {
		return event.RunPlanFacts{}
	}
	return turn.LastPlanProgressOfRun(ctx, s.runSvc(), runID).Facts()
}

// runArtifacts is every file the run delivered, as its end carries it — the
// same lookup the gateway closes its runs with. A session without its store
// passes a nil lister, which reads as no deliverables.
func (s *ChatSession) runArtifacts(ctx context.Context, runID string) event.RunArtifacts {
	var lister turn.RunArtifactLister
	if s != nil {
		if store := s.sessStore(); store != nil {
			lister = store
		}
	}
	return turn.RunArtifactsOf(ctx, lister, runID)
}

// runEndedNormally reports whether the run finished its work, read from the
// terminal status the engine settled before the run-end notification goes out
// (pkg/run/supervisor.go): done is the one ending that hands its files over.
// A run the user stopped, a request that failed, and a run whose status cannot
// be read all answer no — the deliverables group is the result of work that
// finished, not of work that was interrupted (owner 2026-11-23).
func (s *ChatSession) runEndedNormally(ctx context.Context, runID string) bool {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(runID) == "" {
		return false
	}
	run, err := s.runSvc().GetRun(ctx, runID)
	return err == nil && run != nil && run.Status == state.RunStatusDone
}

// publishTUIRunEvent records one lifecycle transition the terminal surface
// itself produced (approval recovery and cancellation in particular) on the
// conversation's event log. Runtime tool hooks perform the same write at their
// own event boundary; these surface-only paths do not pass through those hooks.
func (s *ChatSession) publishTUIRunEvent(ctx context.Context, sessionID, runID, eventType string, payload any) error {
	if s == nil || s.runSvc() == nil {
		return nil
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("publish TUI run event: run id is required")
	}
	// Every way a run ends carries its checklist facts and its delivered
	// files: the worked line closes every run and names the checklist however
	// the run ended, and the files it delivered are the run's structured
	// result.
	switch ending := payload.(type) {
	case event.TurnCancelledPayload:
		ending.RunPlanFacts = s.runPlanFacts(ctx, runID)
		ending.RunArtifacts = s.runArtifacts(ctx, runID)
		payload = ending
	case event.TurnErrorPayload:
		ending.RunPlanFacts = s.runPlanFacts(ctx, runID)
		ending.RunArtifacts = s.runArtifacts(ctx, runID)
		payload = ending
	}
	return s.publishRunEvent(ctx, event.NewRunEvent("", runID, strings.TrimSpace(sessionID), eventType, payload, time.Now()))
}

// persistRunTurnError keeps a failed run's error in the conversation's log.
// The error block was the last thing the run said before its "Worked for"
// line; this record is what lets a resume draw it there again.
func (s *ChatSession) persistRunTurnError(sessionID, runID, text string) {
	if strings.TrimSpace(runID) == "" || strings.TrimSpace(text) == "" {
		return
	}
	s.persistRunEvent(context.Background(), event.NewRunEvent("", runID, sessionID, event.RunEventTurnError,
		event.TurnErrorPayload{Error: text, Message: text, RunPlanFacts: s.runPlanFacts(context.Background(), runID),
			RunArtifacts: s.runArtifacts(context.Background(), runID)}, time.Now()))
}

// persistRunEvent stores one canonical event in the conversation's log without
// drawing it: the surface already painted the card from the step hook that
// observed the call, and this row is what a later resume replays.
func (s *ChatSession) persistRunEvent(ctx context.Context, evt event.RunEvent) {
	if s == nil || s.runSvc() == nil || strings.TrimSpace(evt.SessionID) == "" {
		return
	}
	_, _, _ = s.runSvc().AppendSessionEventOnce(ctx, state.SessionEvent{
		ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
		Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
	})
}

// mcpStartupErrorEvent builds the durable record of one MCP server's startup
// failure.
//
// The event ID is derived from the failure rather than generated per attempt, so
// the store can refuse a repeat: a surface that resubscribes replays the current
// snapshot, and every resubscription would otherwise append the same failure
// again. RunID stays empty because no run is what failed — the server did, before
// any turn existed — and inventing one would file the failure against work that
// never happened.
func mcpStartupErrorEvent(sessionID string, generation string, rec mcp.ServerRecord, now time.Time) event.RunEvent {
	payload := event.TurnErrorPayload{
		Error:      rec.Error,
		Message:    rec.Error,
		Title:      mcpFailureTitle(rec.Name),
		Source:     event.MCPStartupErrorSource,
		Server:     rec.Name,
		Generation: generation,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		body = json.RawMessage(`{}`)
	}
	return event.RunEvent{
		ID:        mcpFailureEventID(rec.Name, rec.Error),
		SessionID: sessionID,
		Type:      event.RunEventTurnError,
		Payload:   body,
		CreatedAt: now,
	}
}

// mcpFailureEventID is the stable identity of one server's failure in one
// conversation: the server and what it said. The generation is deliberately not
// part of it — a session switch and a model switch both reuse the running
// segment instead of starting MCP again (see
// run.Runner.startOrReplayMCPSegmentLocked), so a generation is not a fact about
// the conversation. A server that keeps failing the same way therefore owns one
// record, and the live card and the replayed one are recognized as the same
// card. A server that fails differently is a different fact and gets its own
// record.
func mcpFailureEventID(server, text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return "mcp:" + strings.TrimSpace(server) + ":" + hex.EncodeToString(sum[:6]) + ":error"
}

// mcpFailureTitle names the failure in the heading the reader sees first.
func mcpFailureTitle(server string) string {
	if name := strings.TrimSpace(server); name != "" {
		return "mcp " + name
	}
	return "mcp"
}

// MCPStatusMsg carries one MCP startup snapshot to the main loop. It is a UI
// message rather than a transcript frame: it describes work in progress, not
// something the conversation said, and it must never be persisted as history.
type MCPStatusMsg struct {
	Snapshot run.MCPSnapshot
	Progress run.MCPStartupProgress
}

// WatchMCPStartup follows the runner's MCP startup for one session: it records
// each server's failure against that session and reports progress to the UI.
//
// It is per session because both halves are: a failure is appended to the
// conversation the user has open, and the progress line belongs to the screen
// showing it. Switching sessions re-arms the watch for the new one, and the
// subscription replays the registry's current state — which is how the *status
// line* survives a switch. The failures in that replay are not the new
// conversation's news: a generation belongs to the Runner, so only the
// conversation that saw it start records them (see claimMCPGenerationOwner).
//
// Idempotent per session id and runner, so a caller that cannot tell whether
// it is first (a resume, a switch) can simply call it.
func (s *ChatSession) WatchMCPStartup(sessionID string) {
	if s == nil {
		return
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	// The watch follows the conversation's runner: when a session's binding
	// changed runners (first bind, an agent switch), the watch must move to
	// the runner this conversation now waits on.
	runner := s.conversationRunner(sid)
	s.mcpWatchMu.Lock()
	if s.mcpWatchSession == sid && s.mcpWatchRunner == runner && s.mcpWatchCancel != nil {
		s.mcpWatchMu.Unlock()
		return
	}
	previous := s.mcpWatchCancel
	s.mcpWatchSession = sid
	s.mcpWatchMu.Unlock()
	if previous != nil {
		previous()
	}

	if runner == nil {
		return
	}
	cancel := runner.MCPStartup().Subscribe(func(snapshot run.MCPSnapshot) {
		// The first conversation to see a generation owns its failures. This runs
		// before the failure pass on purpose: a generation that is already failing
		// when the subscription replays it must still be attributed to the
		// conversation that saw it start, not to the one that just opened.
		s.claimMCPGenerationOwner(sid, snapshot.Generation)
		s.recordMCPStartupFailures(sid, snapshot)
		// An empty snapshot is delivered too: it is how a generation says its
		// servers are gone (the registry closed with the Runner), and dropping it
		// would leave a startup line on screen for a startup that can no longer
		// finish. The progress it carries is zero, which is what ends the line.
		//
		// The progress travels with the snapshot rather than being asked of the
		// Runner here: this callback runs inside a registry's delivery lock, and
		// the Runner's answer would need the load lock — which the generation
		// that is currently writing to that registry holds.
		s.notifyUI(MCPStatusMsg{Snapshot: snapshot, Progress: snapshot.Progress})
	})

	s.mcpWatchMu.Lock()
	if s.mcpWatchSession != sid {
		// A newer session took over while this one subscribed; that watch owns
		// the subscription now.
		s.mcpWatchMu.Unlock()
		cancel()
		return
	}
	if s.mcpWatchCancel != nil {
		s.mcpWatchCancel()
	}
	s.mcpWatchCancel = cancel
	s.mcpWatchRunner = runner
	s.mcpWatchMu.Unlock()
}

// claimMCPGenerationOwner names the conversation that owns one MCP startup
// generation — the first one to see it — and returns that owner. An empty
// generation cannot be attributed and owns nothing; claiming one that is already
// owned changes nothing, which is what keeps a standing failure from following
// the user from conversation to conversation. It is called from the watch, so
// ownership is decided the moment a generation is seen, and again from the
// failure pass, so no entry point has to know whether it is the first one.
func (s *ChatSession) claimMCPGenerationOwner(sessionID, generation string) string {
	if s == nil {
		return ""
	}
	gen := strings.TrimSpace(generation)
	sid := strings.TrimSpace(sessionID)
	if gen == "" {
		return ""
	}
	s.mcpOwnerMu.Lock()
	defer s.mcpOwnerMu.Unlock()
	switch gen {
	case s.mcpOwnerGeneration:
		if s.mcpOwnerSession == "" {
			s.mcpOwnerSession = sid
		}
		return s.mcpOwnerSession
	case s.mcpPrevGeneration:
		// A delivery from the generation that was current just before the latest
		// one: still that generation's fact, not a new generation to claim.
		if s.mcpPrevSession == "" {
			s.mcpPrevSession = sid
		}
		return s.mcpPrevSession
	}
	// New generation: the one it replaces keeps its owner in the spare slot, so
	// an in-flight delivery from it is still recognized.
	s.mcpPrevGeneration, s.mcpPrevSession = s.mcpOwnerGeneration, s.mcpOwnerSession
	s.mcpOwnerGeneration, s.mcpOwnerSession = gen, sid
	return sid
}

// recordMCPStartupFailures writes one durable event per failed server of this
// snapshot, off the delivery path.
//
// It runs on its own goroutine because the caller is a registry subscription
// callback: that runs inside the registry's delivery lock — and, for the replay
// a subscription starts with, inside the Runner's load lock as well — so a
// database write here would hold up every other server's status transition, and
// the settling generation behind them.
//
// Only the conversation that owns the generation records its failures: a
// subscription replays whatever the Runner's current generation looks like, and
// that generation outlives every session switch (see
// run.Runner.startOrReplayMCPSegmentLocked), so recording it here for whoever is
// open would file a standing failure under a conversation whose startup never
// produced it. A snapshot with no generation cannot be attributed and keeps the
// pre-attribution behaviour: it is recorded against the session that is open.
//
// Repeats are harmless by construction: the event id is derived from the server
// and its failure text (see mcpFailureEventID), so the store keeps the first one
// and reports the rest as already present. That is also why the goroutines need
// no ordering between them.
func (s *ChatSession) recordMCPStartupFailures(sessionID string, snapshot run.MCPSnapshot) {
	// Claiming here as well as in the watch means no caller has to know whether
	// it is the first to see the generation: whoever arrives first owns it, and
	// every later observer of the same generation is a non-owner.
	if owner := s.claimMCPGenerationOwner(sessionID, snapshot.Generation); owner != "" && owner != strings.TrimSpace(sessionID) {
		return
	}
	var failures []mcp.ServerRecord
	for _, rec := range snapshot.Servers {
		// A failure with no text is still a failure, but the event exists to
		// carry the text the reader needs, so a record without one has nothing
		// to record. cancelled is deliberately not a failure — a server the
		// operator skipped must not appear as an error.
		if rec.ConnStatus != mcp.ConnStatusError || strings.TrimSpace(rec.Error) == "" {
			continue
		}
		failures = append(failures, rec)
	}
	if len(failures) == 0 {
		return
	}
	generation := snapshot.Generation
	now := time.Now().UTC()
	go func() {
		bg := context.Background()
		for _, rec := range failures {
			// Persist first, then let the store decide whether this is new: the
			// transcript shows a failure that is already in the log, and a
			// resubscription replays the same snapshot without appending it
			// twice. A failure observed before the conversation exists is shown
			// and not stored (state.ErrSessionNotStarted): no session's history
			// may claim work that happened before the session did. A session
			// switch restarts nothing — the generation is reused — so no
			// failure is ever recorded against a conversation that merely
			// opened later.
			_ = s.publishRunEvent(bg, mcpStartupErrorEvent(sessionID, generation, rec, now))
		}
	}()
}

// SkipOptionalMCPStartup cancels the MCP servers the run can do without and
// reports whether it cancelled anything.
//
// It is the interactive half of the ready barrier, and it is deliberately
// all-or-nothing: false means nothing was skipped — no startup is in flight, or
// only required servers are left — and the caller must fall through to its own
// behaviour rather than claim a skip that did not happen.
func (s *ChatSession) SkipOptionalMCPStartup() bool {
	if s == nil {
		return false
	}
	runner := s.sessionRunner()
	if runner == nil {
		return false
	}
	return runner.MCPStartup().CancelOptional()
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// subagentToolStepMsg renders a tool step that reached the surface as a run
// event rather than through the StepHook. Provider-executed web search is the
// case that needs it: it has no client-side call, so a subagent's search is
// published by that subagent's own stream sink, and the AgentID on the meta is
// what routes the card into the subagent's view instead of the conversation.
func subagentToolStepMsg(evt event.RunEvent, stepID, toolName, summary string, meta event.ToolCallMeta, phase string) NewMessageMsg {
	return NewMessageMsg{Msg: Message{
		Kind:     MsgKindTool,
		StepID:   strings.TrimSpace(stepID),
		ToolName: strings.TrimSpace(toolName),
		Summary:  strings.TrimSpace(summary),
		ToolMeta: tool.ToolMeta{
			ToolName:     strings.TrimSpace(meta.ToolName),
			Status:       strings.TrimSpace(meta.Status),
			Purpose:      strings.TrimSpace(meta.Purpose),
			Invocation:   strings.TrimSpace(meta.Invocation),
			Input:        meta.Input,
			AgentID:      strings.TrimSpace(meta.AgentID),
			AgentType:    strings.TrimSpace(meta.AgentType),
			AgentKind:    strings.TrimSpace(meta.AgentKind),
			Category:     strings.TrimSpace(meta.Category),
			SkillName:    strings.TrimSpace(meta.SkillName),
			SkillPath:    strings.TrimSpace(meta.SkillPath),
			ResultLines:  meta.ResultLines,
			ResultOffset: meta.ResultOffset,
			SkillVersion: meta.SkillVersion,
			PlanOnly:     meta.PlanOnly,
			// The preview facts are what make this card the same card the
			// conversation draws. Dropping them left a child agent's image
			// step below the renderer's preview gate (render.go), so it
			// painted the preformatted "path: … image W×H bytes" body
			// instead of the ▤ marker line — and, with no preview path on the
			// meta, the marker row stopped being a click target
			// (imageMarkerAtScreenRow). Every other mirror of these facts
			// (RunEventFromStep, the web surface's decoder) carries them.
			PreviewKind:   strings.TrimSpace(meta.PreviewKind),
			PreviewPath:   strings.TrimSpace(meta.PreviewPath),
			PreviewMIME:   strings.TrimSpace(meta.PreviewMIME),
			PreviewWidth:  meta.PreviewWidth,
			PreviewHeight: meta.PreviewHeight,
			PreviewBytes:  meta.PreviewBytes,
			PreviewScaled: meta.PreviewScaled,
			StartedAtMs:   meta.StartedAtMs,
			// A subagent's own subagent_* call reaches the surface through
			// this mirror; without its card facts the nested dispatch would
			// fall back to a generic tool card instead of its own card.
			SubagentCall: meta.SubagentCall,
			// present_files is primary-agent only (tool.PrimaryOnlyToolName), so
			// this path never carries rows; the mirror is kept complete so any
			// future event-borne card fact reaches the same ToolMeta shape.
			Deliverables: tool.DeliverablesFromEvent(meta.Deliverables),
		},
		ToolPhase: phase,
		AgentID:   strings.TrimSpace(meta.AgentID),
		RunID:     strings.TrimSpace(evt.RunID),
		Timestamp: evt.CreatedAt,
	}}
}

// OpenChatSessionForProjectCards opens the session a terminal serves, with
// the facts-first card renderer (plan 521C) the composition edge injects. The
// renderer travels as the tool.StepCardViews interface this package consumes,
// so the terminal itself never imports its implementation. onSchemaMigration
// observes the writable state schema stages the open performs (plan 566); nil
// is a no-op.
func OpenChatSessionForProjectCards(ctx context.Context, cwd string, cards tool.StepCardViews, onSchemaMigration func(state.SchemaMigrationEvent)) (*ChatSession, error) {
	return openProcessChatSessionObserved(ctx, nil, cwd, cards, onSchemaMigration)
}

// tuiFirstTokenStore records each run's one first-token wait through the state
// store and shows it live. The engine calls it once per run, at the model's
// first output, with the wait measured from the turn's start; forwarding that
// same value to the UI keeps the live "Working" line and the stored "Worked
// for" line in agreement — no surface measures the wait a second time.
type tuiFirstTokenStore struct {
	store  turn.FirstTokenStore
	notify func(runID string, wait time.Duration)
}

func (s tuiFirstTokenStore) StampRunFirstToken(ctx context.Context, runID string, wait time.Duration) error {
	err := s.store.StampRunFirstToken(ctx, runID, wait)
	if s.notify != nil {
		s.notify(runID, wait)
	}
	return err
}

func openProcessChatSession(ctx context.Context, cfg *config.Root, cwd string, cards tool.StepCardViews) (*ChatSession, error) {
	return openProcessChatSessionObserved(ctx, cfg, cwd, cards, nil)
}

// openProcessChatSessionObserved is openProcessChatSession with a schema
// observer riding process.Open (plan 566). cfg, cwd and cards keep the
// meanings the callers above give them.
func openProcessChatSessionObserved(ctx context.Context, cfg *config.Root, cwd string, cards tool.StepCardViews, onSchemaMigration func(state.SchemaMigrationEvent)) (*ChatSession, error) {
	env, err := process.Open(ctx, process.OpenOptions{
		Config: cfg,
		// The TUI's launch directory IS its project root (R2): resolve it as
		// an exact root so a TUI started in a checkout subdirectory runs as
		// that subdirectory's project, never the enclosing repository.
		LaunchDir:       cwd,
		ExactLaunchRoot: true,
		SessionSource:   memory.SessionSourceTUI,
		// A terminal serves no internal endpoint, so no other replica ever
		// forwards to it; the kind says so and its address stays empty
		// (plan 213 §3.1).
		ReplicaKind: state.RunOwnerKindTerminal,
		// The facts-first card renderer (plan 521C) the composition edge
		// injects; nil keeps every card on its legacy renderer.
		StepCards: cards,
		// The startup surface's schema observer (plan 566); nil keeps the
		// open's migrations unobserved.
		OnSchemaMigration: onSchemaMigration,
	})
	if err != nil {
		return nil, err
	}
	runner := env.Runner
	if runner == nil || env.Deps.SessionStore == nil || env.Hooks == nil {
		env.Close()
		return nil, fmt.Errorf("process environment is incomplete")
	}
	s := &ChatSession{
		Env:        env,
		tuiControl: env.Control,
		// Core is replaced below, once s exists: the executor's per-surface hooks
		// close over the session itself.
		Core: turn.New(turn.WithSessionStore(env.Deps.SessionStore), turn.WithSessionSource(memory.SessionSourceTUI)),
		// The launch cwd is captured canonical, the spelling the project
		// registry stores a root by (EvalSymlinks, 8.3 expanded on Windows):
		// a later resume compares the two as strings, and a launch directory
		// that no longer exists cannot be canonicalised then.
		WorkingDir:    normalizeProjectContextPath(cwd),
		LaunchProject: env.LaunchProject,
	}
	s.Core = turn.New(
		turn.WithSessionStore(env.Deps.SessionStore),
		// Every turn adopts the current composed configuration before it
		// starts (plan 187): a change written through the web or the TUI
		// becomes effective on this surface's next turn, and a running turn
		// never sees its configuration move. The session's own wrapper adds
		// the copy-on-select flag's boundary report on top of the adoption.
		turn.WithConfigSync(s.syncConfigAtBoundary),
		// The run-event store backs the run facts this session serves
		// (deliverables, run events); without the store those reads silently
		// come back empty.
		turn.WithRunEventStore(env.Deps.RunRT),
		// No ForegroundLocker: unlike the gateway, the TUI's serialization
		// boundary is DispatchSurfaceTurn, which holds the foreground lock
		// across the dispatch AND the interactive approval loop that follows it.
		// That loop sits above Submit and cannot be covered by it, so the surface
		// owns the wider boundary. session.Locker is a capacity-1 channel
		// semaphore, not a reentrant mutex, so configuring one here too would
		// deadlock the second acquisition against the first.
		turn.WithSessionSource(memory.SessionSourceTUI),
		// The engine measures the run's one first-token wait; the store keeps
		// it and, through the wrapper, the surface shows it live. Every turn
		// this session submits — a fresh one and a continuation past an
		// approval alike — goes through Submit and so reports here.
		turn.WithFirstTokenStore(tuiFirstTokenStore{
			store: env.Deps.SessionStore,
			notify: func(runID string, wait time.Duration) {
				sid := s.runSessionIDForRun(runID)
				s.notifyUIScoped(sid, FirstTokenMsg{RunID: runID, SessionID: sid, Wait: wait})
			},
		}),
		// A turn stopped by a spent usage allowance continues by itself once
		// the allowance returns. The engine keeps the wait and the terminal
		// shows it: the lifecycle arrives through the same event path as every
		// other run event, and the continuation is handed to the event loop.
		turn.WithAutoContinue(turn.AutoContinueConfig{
			Continue: s.continueAfterUsageLimit,
			Events:   event.SinkFunc(s.publishRunEvent),
			Surfaces: []turn.Surface{turn.SurfaceTUI},
		}),
		// The idle composer's next-step ghost: after a turn ends the engine
		// predicts the reader's next message and this surface draws it while the
		// draft is empty (plan 344). Tab/Right take it into the draft; Enter on
		// the empty composer sends it.
		turn.WithPromptSuggestions(s.promptSuggestionConfig(cfg.EffectiveFeatures().PromptSuggestions)),
		// /btw asks a quick side question beside the conversation (plan 540).
		// The engine keeps the exchanges and the composition root builds the
		// request on the conversation's own runner.
		turn.WithSideQuestions(turn.SideQuestionConfig{Ask: env.SideQuestionAsker()}),
		turn.WithRunExecutor(env.NewRunExecutor(memory.SessionSourceTUI, process.RunExecutorOptions{
			PreviewMax: 4096,
			Finish:     s.tuiFinish,
			BeforeAgent: func(agentCtx context.Context, runID, sessionID, _ string) error {
				if hook := s.tuiTurnBeforeAgent(sessionID); hook != nil {
					return hook(agentCtx, runID)
				}
				return nil
			},
		})),
		// A batch task's execution is admitted and settled by the engine, so
		// a task a person opened in the terminal behaves exactly like one a
		// business system opened over the websocket. The notification sink is
		// the gateway's (plan 151); the terminal needs none.
		turn.WithBatchTasks(
			state.NewProjectStore(env.SQL, env.Deps.AgentName),
			env.Deps.SessionStore,
			nil,
		),
	)
	// This process reaps the runs whose owners stopped renewing — a gateway
	// that crashed, another terminal that was killed mid-turn — and reports
	// each ending through this session's own run-event funnel, so replay and
	// every page see it the way they see any other ending. The reap itself is
	// a compare-and-swap, so whichever process gets there first settles the
	// run and reports it exactly once.
	s.stopAbandonedRunReaper = turn.AbandonedRunReaper{
		Runs:    env.Deps.RunRT,
		Publish: s.publishTUIRunEvent,
		Recover: func(context.Context) { s.recoverResolvedApprovalWaitsOnce(s.preferredSessionID()) },
		Settle: func(ctx context.Context, sid, rid string) {
			if s.Core != nil {
				s.Core.CollectRunDeliverables(ctx, sid, rid)
			}
		},
	}.Start(ctx)
	// This process registers itself as a local peer (plan 195): one socket,
	// one rendezvous record kept current with this surface's session and
	// status. Close stops it alongside the reaper above; the environment's
	// own Close is the second, idempotent stop.
	s.stopPeers = env.StartPeers(ctx, process.PeerSurface{
		Kind:           "tui",
		CurrentSession: s.currentSessionID,
		Publish:        s.publishPeerRunEvent,
		Wake:           s.wakeForPeer,
	})
	// The browser bridge (plan 547): this process's socket and record, which
	// the native-messaging host Chrome starts dials. Close stops it alongside
	// the peer registration; the environment's own Close is the second stop.
	s.stopBrowser = env.StartBrowser(ctx, "tui")
	// SetViewingSession asks this environment for the record to be written now:
	// the conversation on screen is part of what peers see (plan 466).
	s.peerEnv = env
	env.OnConfigReload = func(next *config.Root) {
		if next == nil {
			return
		}
		// The environment has already published next to Deps, so the session
		// reads it through s.cfg() without being told. What it does own are the
		// pointers it handed out itself. This runs whenever a configuration
		// snapshot is applied at a turn boundary, which is the only way a
		// changed configuration reaches a running process (plan 189).
		s.adoptConfig(next)
		// The features gate moves with the composed configuration; re-enabling
		// lifts the unused-offer backoff (the engine keeps the streak otherwise).
		s.Core.SetPromptSuggestionsEnabled(next.EffectiveFeatures().PromptSuggestions)
	}
	// Every subagent execution reports its start and end here, so the engine
	// arms that subagent's own auto-continue the same way it arms the
	// conversation's. The surface is declared at registration because the
	// execution's context carries no reliable surface of its own.
	env.OnSubagentExecution = &process.SubagentExecutionHooks{
		Starting: func(workerSessionID string) {
			s.Core.SubagentExecutionStarting(context.Background(), workerSessionID)
		},
		Ended: func(end run.SubagentExecutionEnd) {
			s.Core.SubagentExecutionEnded(context.Background(), turn.SubagentExecutionEnd{
				ConversationSessionID: end.ConversationSessionID,
				WorkerSessionID:       end.WorkerSessionID,
				AgentKey:              end.AgentKey,
				RunID:                 end.RunID,
				Origin:                turn.Origin{Surface: turn.SurfaceTUI},
				Err:                   end.Err,
				AwaitedByDispatcher:   end.AwaitedByDispatcher,
			})
		},
	}
	s.pipe().Add("00-project-context", s.projectContextPreHook)
	runner.Events = event.SinkFunc(s.publishRunEvent)
	s.userHooks = newUserHooks(s, env)
	return s, nil
}

// promptSuggestionConfig builds the engine's next-step offer port for this
// surface: generation is the assembly service's cached-prefix fork of the
// conversation, reached through the same per-session runner compaction uses.
// The model and thinking level come from agents.prompt_suggestion; an
// unconfigured row follows the conversation (plan 453).
func (s *ChatSession) promptSuggestionConfig(enabled bool) turn.PromptSuggestionConfig {
	return turn.PromptSuggestionConfig{
		Generate: func(ctx context.Context, sessionID, _ string) (string, error) {
			return run.SuggestNextStep(ctx, s.conversationRunner(sessionID), s.sessStore(), sessionID)
		},
		Events:   event.SinkFunc(s.publishRunEvent),
		Surfaces: []turn.Surface{turn.SurfaceTUI},
		Enabled:  enabled,
		Backoff:  s.Env.SuggestionBackoff(),
	}
}

func newUserHooks(s *ChatSession, env *process.Environment) *hook.Runtime {
	runner := env.Runner
	return &hook.Runtime{
		Home:          env.Root,
		WorkspaceRoot: runner.StateRoot(),
		Cfg:           s.cfg(),
		Sess:          env.Deps.SessionStore,
		Actions:       env.Deps.Actions,
		NewPromptRunner: func(label string) (hook.PromptRun, error) {
			fac := run.Factory{
				Home:          env.Root,
				WorkspaceRoot: runner.StateRoot(),
				ProjectKey:    runner.ProjectKey,
				ProjectRoot:   runner.ProjectRoot,
				MemoryStore:   env.Deps.MemoryStore,
				AppCfg:        s.cfg(),
			}
			rr := fac.NewIsolatedRunner(label)
			if rr == nil {
				return nil, fmt.Errorf("nil isolated runner")
			}
			if err := rr.Load(); err != nil {
				return nil, err
			}
			return func(ctx context.Context, input string) (string, error) {
				return run.RunText(rr, ctx, input)
			}, nil
		},
		RunAgentHook: runner.RunAgentHook,
		SessionID:    llm.AgentSessionIDFromContext,
		ToolUseID:    tool.ToolUseIDFromContext,
	}
}

type Session interface {
	DispatchSurfaceTurn(ctx context.Context, submission turn.TurnSubmission) error
	RunSurfaceShellCommand(ctx context.Context, sessionID string, channel string, rawInput string) error
	SurfaceTranscript(ctx context.Context, sessionID string, limit int) (string, error)
	// Structured transcript for reducer replay on --resume. Returns the entire
	// user-visible session transcript; model-only runtime messages are omitted.
	SurfaceTranscriptMessages(ctx context.Context, sessionID string) ([]state.Message, error)
	// Active model-context turns for budget accounting on resume. Unlike
	// SurfaceTranscriptMessages this honors compaction and context-reset floors, so
	// visually replaying full history never restores cleared token usage.
	SurfaceActiveContextMessages(ctx context.Context, sessionID string) ([]state.Message, error)
	// SurfaceContextOccupancy is how much of its context window the conversation
	// fills right now: the whole prompt of its last API response, the reading
	// every gauge is computed from. A context nothing has measured yet — a new
	// conversation, or one just cleared — reads zero.
	SurfaceContextOccupancy(sessionID string) (int, bool)
	// SurfaceComposerTokenStats is the footer's budget for a context holding
	// usage tokens, computed the way every live budget update computes it.
	SurfaceComposerTokenStats(sessionID string, usage int) ComposerTokenStats
	ResumeSession(ctx context.Context, sessionID string) (id string, title string, warning string, err error)
	// ActivateSessionModel puts the runner on sessionID's own stored model
	// selection (or the config default when it has none), returning a
	// non-fatal warning when a stored choice fell back. It is idempotent for
	// a session whose selection already matches the live runner, because
	// startup resume and a switch to the same session can both reach it.
	ActivateSessionModel(ctx context.Context, sessionID string) (warning string, err error)
	// SelectModel applies a model choice as sessionID's live runtime model
	// and persists it as that session's own selection. Partial outcomes
	// travel as turn.ModelSelectionError (applied-not-durable,
	// runtime-uncertain), never as bare message text.
	SelectModel(ctx context.Context, sessionID string, choice turn.ModelChoice, effort *string) error
	PreferredSurfaceTranscriptSessionID(ctx context.Context) string
	NewSessionID(prefix string) string
	ListSessionsRecent(ctx context.Context, limit int) ([]SessionSummary, error)
	// SessionTitle returns the session's own title, "" when it has none. It
	// reads by id, so a conversation older than any recent list still has
	// its name.
	SessionTitle(ctx context.Context, id string) (string, error)
	ModelSummaryString() string
	SkillListString() string
	AvailableSkillToggleOptions() []skill.Entry
	// SyncConfig adopts the configuration a surface has just written, through
	// the same path a turn boundary uses, so a provider written by /connect
	// governs this session without a restart. It belongs in the interface
	// rather than behind a runtime type assertion: a surface that cannot do
	// this reduces /connect to a command that saves a setting and changes
	// nothing, which is worth catching at compile time.
	SyncConfig(ctx context.Context) error
	CurrentModelOption() string
	CurrentModelReasoningEffort() string
	// CurrentModelRowID names the configured row the conversation's model
	// runs on ("" when no row is known). Two rows of one provider/model pair
	// are two models — often with two context windows — so the footer's gauge
	// follows the row, not the name.
	CurrentModelRowID() string
	ApplySkillSelection(label string) (string, error)
	ApplySkillEnabledSelection(enabledPaths []string) (string, error)
	// The skill draft-and-version lifecycle (plan 037) the /skills panel
	// drives: a skill's version state, and publishing, discarding, restoring
	// and pulling upstream into its draft. The TUI reaches the same store the
	// gateway serves over HTTP, in process.
	SkillVersionState(entry skill.Entry) (skill.SkillVersionState, bool)
	PublishSkill(entry skill.Entry, note string) (int, error)
	DiscardSkillDraft(entry skill.Entry) error
	RestoreSkillVersion(entry skill.Entry, version int, replaceDraft bool) error
	PullSkillUpdate(entry skill.Entry, replaceDraft bool) error
	SkillDiff(entry skill.Entry, from, to string) ([]SkillFileDiff, error)
	// DraftOnlySkills lists the skills that exist only as a draft — never
	// published, so invisible to discovery — as entries ready to merge into
	// the panel's list.
	DraftOnlySkills() []skill.Entry
	// MemorySkillOptions lists the skills the memory consolidation agent wrote.
	// They are proposals: nothing there reaches the model until the user
	// promotes it, which is what PromoteMemorySkills does.
	MemorySkillOptions() []MemorySkillOption
	PromoteMemorySkills(names []string) (string, error)
	// InstallSkillPackageAsync starts an install and returns immediately. A
	// package is fetched over the network, so the surface reports it through
	// notifications rather than holding the event loop for its duration.
	InstallSkillPackageAsync(ctx context.Context, sourceRef string, destScope string)
	// SkillSelectionByName resolves a /skills picker entry to the trusted
	// explicit-skill selection (name and SKILL.md path) the runner preload
	// loads. Authoring and installing skills is the skill workshop's job,
	// reached this way — the surface does not write SKILL.md files behind the
	// model's back.
	SkillSelectionByName(name string) (skillName string, skillPath string, err error)
	HandleStatusSlash(sessionID, channel string, side bool) (string, bool)
	HandlePermissionsSlash(sessionID, channel string, args []string) (string, bool)
	// PermissionPresets lists the built-in approval presets as they apply to
	// this session's settings, and names the one it is running under — ""
	// when its approval mode and sandbox do not add up to one, which a
	// settings file is free to arrange.
	PermissionPresets(sessionID string) (presets []safety.ApprovalPreset, current string)
	ApplyPermissionPreset(sessionID, presetID string) (string, error)
	HandleMCPSlash(sessionID, channel string) (string, bool)
	// HandleLSPSlash answers /lsp for the text fallback (non-viewport mode).
	HandleLSPSlash(sessionID, channel string) (string, bool)
	// HandleSandboxSlash returns the sandbox report. It reports only — the
	// sandbox is chosen with /permissions, which moves it together with the
	// approval policy.
	HandleSandboxSlash(sessionID, channel string, args []string) (string, bool)
	ExecuteSurfaceSlash(ctx context.Context, sessionID string, line string) (SlashOutcome, bool)
	// ChooseSurfaceSlash applies a choice made in the picker a slash command
	// offered.
	ChooseSurfaceSlash(ctx context.Context, sessionID string, choice turn.SlashChoice) SlashOutcome
	PrependUINotify(fn func(any))
	// SetViewingSession records the conversation this surface is attached
	// to. The event funnel consults it to keep other sessions' events off
	// this screen (they still land in their own session's log).
	SetViewingSession(sessionID string)
	// StartApprovalRecovery drains the approval decisions of one conversation
	// that were committed while no process was driving it. The surface calls it
	// with the session it has opened, so an interrupted approval is reported to
	// the conversation it belongs to and nowhere else.
	StartApprovalRecovery(sessionID string)
	SetToolApprovalSink(sink turn.ToolApprovalDecisionSink)
	CancelActiveRun() bool
	// InterruptToSend stops the conversation's in-flight model call so the
	// steers queued behind it are sent now, inside the same turn — Esc's
	// "interrupt and send immediately". False means nothing was waiting, so
	// the surface keeps its other meaning for Esc: stop the run.
	InterruptToSend(sessionID string) bool
	// SurfaceInputQueue returns the conversation's input queue — the one
	// place queue semantics are decided. The surface enqueues, recalls,
	// previews and drains through it; the queue belongs to the conversation,
	// so it outlives any one turn.
	SurfaceInputQueue(sessionID string) *run.InputQueue
	// SendToSubagent hands what the user typed in a subagent's own view to that
	// subagent as a steer: it reaches the running execution at its next tool
	// boundary. An idle subagent refuses it with run.ErrSubagentNotRunning —
	// its view only exists while it works.
	SendToSubagent(sessionID, agentKey string, submission ComposerSubmission) (run.SubagentDelivery, error)
	// SubagentRunning reports whether this subagent has an execution in flight,
	// the one definition of "running" for a subagent. A subagent's view asks it
	// on every paint: an idle subagent has no composer.
	SubagentRunning(sessionID, agentKey string) bool
	// SubagentInputPreview is the subagent's queued input as its own view shows it.
	SubagentInputPreview(sessionID, agentKey string) ComposerPendingInputPreview
	// RecallSubagentInput pulls the subagent's newest queued message back out
	// for editing.
	RecallSubagentInput(sessionID, agentKey string) (ComposerSubmission, bool)
	// InterruptSubagentToSend stops the subagent's running execution to send the
	// steers queued behind it (Esc's second meaning in its view); false when
	// there is nothing to flush.
	InterruptSubagentToSend(sessionID, agentKey string) bool
	// PauseSubagent stops the subagent's running attempt and holds its
	// execution open for the user's next message (Ctrl+C in its view); the
	// agent that dispatched it keeps waiting. False when nothing is running or
	// the execution already waits.
	PauseSubagent(sessionID, agentKey string) bool
	// SubagentPaused reports whether the subagent's execution waits for the
	// user after a pause.
	SubagentPaused(sessionID, agentKey string) bool
	// DiscardSubagentInput empties the subagent's queued input and returns how
	// many messages were dropped, the way the conversation's own queue is
	// discarded when its conversation is left.
	DiscardSubagentInput(sessionID, agentKey string) int
	// SubagentContextReport answers /context for the subagent whose view it is
	// run from.
	SubagentContextReport(sessionID, agentKey string) (string, bool)
	// SubagentComposerTokenStats is the subagent's own footer gauge — how much
	// of that subagent's context window is left.
	SubagentComposerTokenStats(sessionID, agentKey string) ComposerTokenStats
	AgentRosterSnapshot(sessionID string) AgentRosterSnapshot
	CancelSubagent(query SubagentControlQuery) bool
	CancelAllAgents() AgentCancelSummary
	// ApprovalDisplayRecorder is embedded rather than left to a type
	// assertion: a surface that cannot persist what it drew is exactly the
	// defect this contract exists to prevent, so it belongs in the interface
	// every session implementation has to satisfy.
	ApprovalDisplayRecorder
}

type SessionSummary = state.SessionSummary

type SlashOutcome = turn.SlashOutcome

type InputAttachment = turn.InputAttachment

type PendingPaste = turn.PendingPaste

type AgentRosterRow struct {
	ID       string
	Kind     string
	ParentID string
	Label    string
	Status   string
	// Title is the short name of what this agent was dispatched to do; Task is
	// the full prompt. The row shows the title — the prompt belongs to the
	// agent's own view, not to a one-line roster entry.
	Title          string
	Task           string
	SessionID      string
	RunID          string
	ElapsedSeconds int
	ToolCount      int
	FileCount      int
	// fromReducer marks a row the live reducer supplied for a subagent this
	// process dispatched. The merged roster is carried from one refresh to the
	// next, so without the mark a row the reducer stopped listing (its
	// execution ended or failed) cannot be told apart from a conversation row
	// and would sit on the roster reading "running" forever.
	fromReducer bool
}

type AgentRosterSnapshot struct {
	Rows []AgentRosterRow
}

// MemorySkillOption is one skill the memory consolidation agent proposed, with
// everything the picker must show before a person approves promoting it: what
// it is, how it compares to any copy already promoted, what promoting it would
// newly expose, and why it cannot be promoted when that is the case.
type MemorySkillOption struct {
	Name        string
	Description string
	// Status compares the proposal to the promoted copy: new, up-to-date,
	// outdated (consolidation rewrote the source), or diverged (the promoted
	// copy was edited, and promoting again would overwrite those edits).
	Status string
	// SlashCommand is the command promotion would add.
	SlashCommand string
	// Shadows is the path of a same-named skill from a lower-priority root that
	// a promoted copy would take precedence over, empty when there is none.
	Shadows string
	// Blocked explains why this proposal cannot be promoted, empty when it can.
	Blocked string
	// Promoted reports whether a promoted copy exists on disk.
	Promoted bool
	// LoadedInSession reports whether that copy is in this session's tool table.
	// Promotion never rebuilds it, so a freshly promoted skill stays false until
	// the next session — promoted but not yet active.
	LoadedInSession bool
}

type SubagentControlQuery struct {
	AgentID string
	TaskID  string
	RunID   string
}

type AgentCancelSummary struct {
	Main      int
	Subagents int
}

type ComposerState struct {
	Text          string
	DraftText     string
	Cursor        int
	Attachments   []InputAttachment
	PendingPastes []PendingPaste
	// SlashOverlay is non-nil when the non-modal slash-command picker is
	// active or has locked a HintCommand. Owned by run.go's event loop;
	// see slash_overlay.go.
	SlashOverlay *SlashOverlay
	// MentionOverlay is non-nil while the @ file-mention typeahead is open.
	MentionOverlay *MentionOverlay
	// MentionDismissedDraft remembers the draft at the moment the user
	// pressed Esc on the mention overlay, suppressing re-open until the
	// draft changes.
	MentionDismissedDraft string
	// SubagentView is true while this composer belongs to a subagent's own
	// view. It is kept in step with the active view by syncComposerToView and
	// makes the slash picker list only the commands available there (D4).
	SubagentView bool
	// HistoryBrowsing is true while the draft is an arrow-key recall of an
	// earlier message, from the first Up until the user edits it or Down returns
	// to their own draft. A recalled "/model" or "see @file" is not something
	// the user is typing, so no picker opens over it: an open picker would claim
	// Up and Down for its own rows and strand the user on the one history entry.
	HistoryBrowsing bool
}

// HandleDraftUpdate is the single entry point for applying a new DraftText
// value coming out of input_events. It owns the SlashOverlay invariants: the
// overlay opens, updates and closes on SlashOverlay.UpdateFromDraft's reading
// of the draft at the caret — a leading command, or a skill reference under
// the caret — and is cleared once the draft holds neither. While the draft is a
// history recall (HistoryBrowsing) neither picker opens.
//
// The leading command is read through composerDisplayText, the same view the
// composer card is drawn from, so the picker opens exactly when the user can
// see a leading slash. The mention overlay is deliberately left on the raw
// draft: it addresses a token by byte offsets that are spliced back into that
// buffer.
func (c *ComposerState) HandleDraftUpdate(draft string, session Session) {
	if c == nil {
		return
	}
	c.DraftText = draft
	c.Cursor = composerCursorClamp(draft, c.Cursor)
	if c.HistoryBrowsing {
		c.SlashOverlay = nil
		c.MentionOverlay = nil
		return
	}
	if c.SlashOverlay == nil {
		// A draft the composer shows as a slash command opens the full command
		// list (built-in commands and skills); a "/" anywhere else is a skill
		// reference, and the inline picker lists skills only. UpdateFromDraft
		// tells the two apart, the same reading every later keystroke gets.
		overlay := newSlashOverlay()
		overlay.SubagentView = c.SubagentView
		if overlay.UpdateFromDraft(draft, c.Cursor, session) {
			c.SlashOverlay = overlay
		}
	} else if !c.SlashOverlay.UpdateFromDraft(draft, c.Cursor, session) {
		c.SlashOverlay = nil
	}
	c.updateMentionOverlay(draft)
}

type ClipboardImageReader interface {
	ReadClipboardImage(ctx context.Context) (InputAttachment, error)
}

type ClipboardImageFunc func(ctx context.Context) (InputAttachment, error)

type ToolApprovalRequest = turn.ToolApprovalRequest
type ToolApprovalDecision = turn.ToolApprovalDecision
type PermissionDestination = safety.PermissionDestination
type PermissionMode = safety.PermissionMode
type PermissionUpdate = safety.PermissionUpdate
type PermissionRuleValue = safety.PermissionRuleValue

type Options struct {
	In               io.Reader
	Out              io.Writer
	Err              io.Writer
	Session          Session
	InitialSessionID string
	Banner           string
	Version          string
	Clipboard        ClipboardImageReader
	InputHistoryPath string
	WorkingDirectory string
	Home             string
	// WorkspaceRoot is the active primary agent's workspace root, onto which
	// the mode store joins "state". The TUI plan-mode hotkey reads/writes mode
	// here, so it must match the root the agent runtime uses or the toggle and
	// the agent will disagree on plan state. Falls back to <home>/workspace.
	WorkspaceRoot string
}

func (f ClipboardImageFunc) ReadClipboardImage(ctx context.Context) (InputAttachment, error) {
	if f == nil {
		return InputAttachment{}, nil
	}
	return f(ctx)
}

// PanelCloseMsg asks the main loop to close the interactive slash panel: an
// approval or question needs the composer area. The loop closes Done once the
// panel is down, and the approval paints only after that — closing the panel
// clears the overlay area, which would otherwise erase the approval.
type PanelCloseMsg struct {
	Reason string
	Done   chan struct{}
}

// MCPStatusTickMsg tells the main loop an MCP server changed state while the
// /mcp panel is open, so the panel repaints in place.
type MCPStatusTickMsg struct{}

// LSPStatusTickMsg tells the main loop a language server's snapshot changed
// while the /lsp panel is open, so the panel repaints in place.
type LSPStatusTickMsg struct{}

// SideQuestionMsg tells the main loop a side question (/btw) landed: how the
// engine settled it (plan 541). The panel showing that question takes the
// answer; a closed panel reopens on it when the composer is free.
type SideQuestionMsg struct {
	// RequestID is this ChatSession's identity for the request. It is not the
	// question text: two successive questions may be identical.
	RequestID string
	Outcome   turn.SideQuestionOutcome
}

// SideQuestionTickMsg tells the main loop a side question is still being
// answered, so an open /btw panel repaints its spinner.
type SideQuestionTickMsg struct {
	RequestID string
}

// MCPAuthMsg reports a panel-started OAuth flow to the main loop: first the
// URL to open, then the outcome sentence once the flow ends.
type MCPAuthMsg struct {
	Server string
	URL    string
	Result string
}

// MCPResourcesMsg delivers a server's resource list, fetched off the main
// loop for the /mcp panel; Err is the underlying error verbatim.
type MCPResourcesMsg struct {
	Server string
	Items  []mcp.ResourceInfo
	Err    string
}

// Auto-continue in the terminal: the transcript line while a conversation
// stopped by a usage limit waits, Esc or typing to cancel it, and the
// continuation turn when the wait ends. The waiting itself is the turn
// engine's; this section only shows it and hands the engine's continuation to
// the event loop.

// AutoContinueScheduledMsg reports a continuation armed by the engine: the view
// it belongs to will resume by itself at ContinueAt. AgentID is the roster key
// of the subagent whose continuation it is, empty for the conversation's own.
type AutoContinueScheduledMsg struct {
	SessionID  string
	RunID      string
	AgentID    string
	ContinueAt time.Time
	Code       string
	Attempt    int
}

// AutoContinueCancelledMsg reports a continuation that ended without firing,
// for the view named by AgentID ("" for the conversation's own).
type AutoContinueCancelledMsg struct {
	SessionID string
	AgentID   string
	Reason    string
	Error     string
}

// AutoContinueDueMsg carries the engine's continuation to the event loop. The
// conversation's own is submitted as its next turn; a subagent's (AgentKey set)
// is delivered to that subagent instead.
type AutoContinueDueMsg struct {
	SessionID string
	AgentKey  string
	Prompt    string
}

// PeerWakeMsg carries a peer message to the event loop, which owns the
// transcript and cancellation: the message runs as a turn of the conversation on
// screen (plan 196 §3.5). The engine only asks when that conversation is idle, so
// the loop's own decision is whether it is still the conversation on screen.
type PeerWakeMsg struct {
	SessionID string
	Prompt    process.PeerPrompt
}

// PeerHeldMsg carries one peer message the engine is holding for the person's
// decision into the event loop (plan 199 §3.3). Nothing is drawn from it until
// the loop is idle and nothing else owns the keys, so a tool approval inside a
// turn is always answered first.
type PeerHeldMsg struct {
	SessionID string
	Held      event.PeerMessageHeldPayload
}

// PeerSettledMsg carries what became of a held peer message: released,
// denied, or expired without an answer.
type PeerSettledMsg struct {
	SessionID string
	MsgID     string
	Outcome   string
}

// PeerTreeCountMsg tells the event loop which other agents are working in
// this conversation's directory tree — the footer's ⇄ count is its length,
// and the panel the count opens is its rows (plan 463). It arrives once at
// start and again whenever the rendezvous directory changes (plan 466).
type PeerTreeCountMsg struct {
	Peers []tool.WorkTreePeer
}

// ProcessCountMsg tells the event loop which background processes this harness
// process has running — the footer's ⚙ count is this conversation's share of
// them, and the /processes panel keeps the whole list (plan 654). It arrives
// once at start and again whenever a process starts or exits.
type ProcessCountMsg struct {
	Infos []tool.ProcessInfo
}

// wakeForPeer is the engine's port into this surface for a peer message that
// needs a turn of its own. The turn is not run here: it is handed to the event
// loop, exactly as a continuation after a usage limit is. A terminal with no
// attached UI cannot run it, and says so instead of keeping the message.
func (s *ChatSession) wakeForPeer(_ context.Context, p process.PeerPrompt) error {
	if s == nil {
		return process.ErrPeerWakeUnavailable
	}
	s.tuiMu.Lock()
	attached := s.uiNotify != nil
	s.tuiMu.Unlock()
	if !attached {
		return process.ErrPeerWakeUnavailable
	}
	s.notifyUI(PeerWakeMsg{SessionID: strings.TrimSpace(p.SessionID), Prompt: p})
	return nil
}

// peerHoldDecider is the optional half of Session that answers a held peer
// message on the person's behalf, and lists what is still waiting. A surface
// with no engine behind it (tests, replay) simply does not have it.
type peerHoldDecider interface {
	HeldPeerMessages(sessionID string) []process.HeldPeerMessage
	ReleasePeerMessage(msgID string) error
	DenyPeerMessage(msgID string) error
}

// backgroundConversationSource is the optional half of Session that lists the
// conversations this process is still working on after the user left them
// (plan 469). A surface with no engine behind it (tests, replay) simply does
// not have it, and its /peers shows no background conversation.
//
// It is optional rather than part of Session because a test double that
// embeds a nil Session would answer it with a panic on every /peers open.
type backgroundConversationSource interface {
	// BackgroundConversations lists the conversations still running in this
	// process, other than the one on screen.
	BackgroundConversations(sessionID string) []BackgroundConversation
}

// sessionRunCanceler is the optional half of Session that stops one
// conversation's work — its run, its plan review and its user shells — and
// leaves every other conversation alone (plan 469).
type sessionRunCanceler interface {
	CancelSessionRun(sessionID string) bool
}

// HeldPeerMessages lists the peer messages waiting for this conversation's
// person, oldest first: what /peers shows, and the set the engine accepts an
// answer for.
func (s *ChatSession) HeldPeerMessages(sessionID string) []process.HeldPeerMessage {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.HeldPeerMessages(sessionID)
}

// ReleasePeerMessage delivers one held peer message: the person allowed it.
func (s *ChatSession) ReleasePeerMessage(msgID string) error {
	if s == nil || s.Env == nil {
		return errors.New("peer: no peer service is running")
	}
	return s.Env.ReleasePeerMessage(msgID)
}

// DenyPeerMessage refuses one held peer message: the person declined it.
func (s *ChatSession) DenyPeerMessage(msgID string) error {
	if s == nil || s.Env == nil {
		return errors.New("peer: no peer service is running")
	}
	return s.Env.DenyPeerMessage(msgID)
}

// askHeldPeerMessage puts one held message's question to the person and hands
// the answer to the engine. It runs on the idle loop, which is what makes a
// tool approval come first: no turn is in flight when the question is asked.
func askHeldPeerMessage(ctx context.Context, out io.Writer, rs *rawSelector, session Session, state *streamState, renderer *Renderer, held process.HeldPeerMessage) {
	if state == nil {
		return
	}
	choice, err := newHeldPeerOverlay(ctx, out, rs, held).Run()
	if err != nil && renderer != nil {
		renderer.PrintError(err)
	}
	// The question is not put again on its own, whatever came back: an answer
	// is on its way out of the list, and Esc leaves the message held for
	// /peers to answer whenever the person wants to.
	state.noteHeldPeerAsked(held.MsgID)
	if choice == heldPeerLeft {
		return
	}
	decider, ok := session.(peerHoldDecider)
	if !ok {
		if renderer != nil {
			renderer.RenderFrame(Frame{
				Kind: FrameSystem, Title: "peer",
				Content: "this surface cannot answer held peer messages", Final: true,
			})
		}
		return
	}
	if choice == heldPeerRelease {
		err = decider.ReleasePeerMessage(held.MsgID)
	} else {
		err = decider.DenyPeerMessage(held.MsgID)
	}
	if err != nil && renderer != nil {
		renderer.PrintError(err)
	}
}

// publishPeerRunEvent records a peer message's fate on the conversation's log.
// The fact belongs to no run — the message is waiting, or was answered, before
// any turn exists — so it is written the way a run-less event is: on the
// conversation's own log, which is what a replay reads.
func (s *ChatSession) publishPeerRunEvent(ctx context.Context, sessionID, runID, eventType string, payload any) error {
	if s == nil {
		return nil
	}
	if strings.TrimSpace(runID) == "" {
		return s.publishRunEvent(ctx, event.NewRunEvent("", "", strings.TrimSpace(sessionID), eventType, payload, time.Now()))
	}
	return s.publishTUIRunEvent(ctx, sessionID, runID, eventType, payload)
}

// autoContinueView is what the event loop knows about one pending continuation.
type autoContinueView struct {
	sessionID string
	// agentKey is the view this continuation belongs to, "" for the
	// conversation's own.
	agentKey   string
	continueAt time.Time
	code       string
	// announced is whether the transcript line has been drawn. A limit that
	// ends a turn is announced after that turn's own error, so the line reads
	// as the answer to it rather than appearing above it.
	announced bool
}

// autoContinueCanceller is the optional half of Session that can stop a
// pending continuation of the conversation itself. It is optional so surfaces
// without an engine behind them (tests, replay) need not grow a method they
// would stub.
type autoContinueCanceller interface {
	CancelAutoContinue(sessionID string) bool
}

// subagentAutoContinueCanceller is the optional half of Session that can stop
// one subagent's pending continuation, named by its roster key.
type subagentAutoContinueCanceller interface {
	CancelSubagentAutoContinue(sessionID, agentKey string) bool
}

// subagentAutoContinuer is the optional half of Session that runs one
// subagent's due continuation: it delivers the prompt to that subagent rather
// than starting a conversation turn.
type subagentAutoContinuer interface {
	ContinueSubagentAuto(plan turn.AutoContinuePlan, prompt string) error
}

// CancelAutoContinue stops the session's pending continuation on the reader's
// behalf, and reports whether there was one.
func (s *ChatSession) CancelAutoContinue(sessionID string) bool {
	if s == nil || s.Core == nil {
		return false
	}
	return s.Core.CancelAutoContinue(context.Background(), sessionID, turn.AutoContinueCancelledByUser)
}

// CancelSubagentAutoContinue stops one subagent's pending continuation, named
// by its roster key, on the reader's behalf.
func (s *ChatSession) CancelSubagentAutoContinue(sessionID, agentKey string) bool {
	if s == nil || s.Core == nil {
		return false
	}
	return s.Core.CancelAutoContinueForAgent(context.Background(), sessionID, agentKey, turn.AutoContinueCancelledByUser)
}

// ContinueSubagentAuto delivers a subagent's due continuation to that subagent
// through the shared process helper, so the terminal and the web write the same
// delivery.
func (s *ChatSession) ContinueSubagentAuto(plan turn.AutoContinuePlan, prompt string) error {
	if s == nil || s.Env == nil {
		return turn.ErrAutoContinueUnavailable
	}
	return s.Env.ContinueSubagent(s.runner(), s.subagentSurface(plan.SessionID), plan, prompt)
}

// continueAfterUsageLimit is the engine's port into this surface. The turn is
// not run here: it is handed to the event loop, which owns the composer, the
// transcript and cancellation, and runs it the way it runs anything the reader
// submits. A subagent's continuation is delivered to that subagent's view the
// same way.
func (s *ChatSession) continueAfterUsageLimit(_ context.Context, plan turn.AutoContinuePlan, prompt string) error {
	if s == nil {
		return turn.ErrAutoContinueUnavailable
	}
	s.tuiMu.Lock()
	attached := s.uiNotify != nil
	s.tuiMu.Unlock()
	if !attached {
		return turn.ErrAutoContinueUnavailable
	}
	s.notifyUI(AutoContinueDueMsg{SessionID: plan.SessionID, AgentKey: strings.TrimSpace(plan.AgentKey), Prompt: prompt})
	return nil
}

// autoContinueUIMessage turns an auto-continue lifecycle event into the
// message the event loop acts on. started has no message of its own: the due
// message that follows it is what the loop acts on.
func autoContinueUIMessage(evt event.RunEvent) (any, bool) {
	switch evt.Type {
	case event.RunEventAutoContinueScheduled:
		var p event.AutoContinueScheduledPayload
		if json.Unmarshal(evt.Payload, &p) != nil {
			return nil, false
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(p.ContinueAt))
		if err != nil {
			return nil, false
		}
		return AutoContinueScheduledMsg{SessionID: evt.SessionID, RunID: evt.RunID, AgentID: strings.TrimSpace(p.AgentID), ContinueAt: at, Code: p.Code, Attempt: p.Attempt}, true
	case event.RunEventAutoContinueCancelled:
		var p event.AutoContinueCancelledPayload
		_ = json.Unmarshal(evt.Payload, &p)
		return AutoContinueCancelledMsg{SessionID: evt.SessionID, AgentID: strings.TrimSpace(p.AgentID), Reason: p.Reason, Error: p.Error}, true
	}
	return nil, false
}

// backgroundPeerTurnStarter is the optional half of Session that runs a
// detached wake in a conversation this terminal is not showing (plan 522 B1). A
// surface with no attached UI, or one that cannot run a turn at all (tests,
// replay), answers false and the wake is dropped and logged as before.
type backgroundPeerTurnStarter interface {
	StartBackgroundPeerTurn(prompt process.PeerPrompt) bool
}

// backgroundConversationChecker is the optional half of Session that says
// whether a conversation is still work this process is doing — its own run, a
// subagent it dispatched, or a background process it started (plan 522 B1).
type backgroundConversationChecker interface {
	IsBackgroundConversation(sessionID string) bool
}

// backgroundPeerWakeWanted reports whether an off-screen wake is work this
// process owes the conversation rather than a letter for a conversation nobody
// is looking at: the prompt says so (a finished subagent's report, a process
// exit note), or the conversation is one this process is still working on.
func backgroundPeerWakeWanted(state *streamState, msg PeerWakeMsg) bool {
	if msg.Prompt.BackgroundWork {
		return true
	}
	if state == nil || state.session == nil {
		return false
	}
	checker, ok := state.session.(backgroundConversationChecker)
	if !ok {
		return false
	}
	sid := firstNonEmpty(msg.SessionID, msg.Prompt.SessionID)
	if sid == "" {
		return false
	}
	return checker.IsBackgroundConversation(sid)
}

// handlePeerWakeNotification hands one peer wake to the event loop's state,
// reporting false for any other message. The turn itself runs from the idle
// loop, which is the only place a turn may start.
func handlePeerWakeNotification(state *streamState, m any) bool {
	msg, ok := m.(PeerWakeMsg)
	if !ok {
		return false
	}
	if state == nil {
		return true
	}
	// A message for a conversation this terminal is not showing has nowhere to
	// land on its screen — but it may still be work this process owes that
	// conversation (plan 522 B1): a finished child's report, an exited
	// process's note, or a wake for a conversation whose run, subagent or
	// background process is still going. That one runs off screen, in its own
	// conversation, through the same dispatch the on-screen peer turn uses; its
	// UI messages carry the conversation and the main loop filters them at
	// consume time. Everything else is dropped here: the engine has no way to
	// take the message back — Wake returning nil already counted it as delivered
	// — so the log line is the only account of it.
	if !sameSessionID(msg.SessionID, state.sessionID) {
		if backgroundPeerWakeWanted(state, msg) {
			if starter, ok := state.session.(backgroundPeerTurnStarter); ok && starter.StartBackgroundPeerTurn(msg.Prompt) {
				return true
			}
		}
		slog.Warn("peer message dropped: it belongs to another conversation",
			"msg_id", msg.Prompt.MsgID, "session_id", msg.SessionID, "showing_session_id", state.sessionID,
			"background_work", msg.Prompt.BackgroundWork)
		return true
	}
	state.setPeerDue(msg.Prompt)
	return true
}

// handleAutoContinueNotification applies one auto-continue message to the
// event loop's state, reporting false for any other message.
func handleAutoContinueNotification(renderer *Renderer, state *streamState, m any) bool {
	switch msg := m.(type) {
	case AutoContinueScheduledMsg:
		view := strings.TrimSpace(msg.AgentID)
		if state == nil || !sameSessionID(msg.SessionID, state.sessionID) {
			return true
		}
		state.setAutoContinue(view, &autoContinueView{sessionID: msg.SessionID, agentKey: view, continueAt: msg.ContinueAt, code: msg.Code})
		if state.activeForeground == nil {
			state.announceAutoContinue(renderer)
		}
		renderComposerWithState(renderer, state)
		return true
	case AutoContinueCancelledMsg:
		if state == nil {
			return true
		}
		view := strings.TrimSpace(msg.AgentID)
		entry := state.autoContinueFor(view)
		if entry == nil || !sameSessionID(msg.SessionID, entry.sessionID) {
			return true
		}
		state.clearAutoContinue(view)
		// A turn the reader sent is its own explanation; anything else ending
		// the wait is said, so the notice already in scrollback is not left
		// promising a continuation that will never come.
		switch {
		case msg.Reason == turn.AutoContinueSuperseded:
		case msg.Reason == turn.AutoContinueUnavailable && entry.announced:
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: autoContinueUnavailableText(msg.Error), AgentID: view, Final: true})
		case entry.announced:
			renderer.RenderFrame(Frame{Kind: FrameStatus, Title: "Auto-continue cancelled", AgentID: view, Final: true})
		}
		renderComposerWithState(renderer, state)
		return true
	case AutoContinueDueMsg:
		if state == nil {
			return true
		}
		view := strings.TrimSpace(msg.AgentKey)
		entry := state.autoContinueFor(view)
		// Only a wait this loop is still showing is continued. A reader who
		// pressed Esc as the timer fired has cleared it, and the continuation
		// that raced the key is dropped rather than run against their wish.
		waiting := entry != nil && sameSessionID(msg.SessionID, entry.sessionID)
		// The paid-tier switch resends through this same port with no wait behind
		// it: the offer its answer was for is what this loop checks instead.
		offer := state.paidTierFor()
		switched := view == "" && offer != nil && sameSessionID(msg.SessionID, offer.sessionID)
		if !waiting && !switched {
			return true
		}
		state.clearAutoContinue(view)
		state.clearPaidTierOffer()
		prompt := strings.TrimSpace(msg.Prompt)
		if prompt == "" {
			return true
		}
		if view == "" {
			state.autoContinueDue = &ComposerSubmission{
				Text:        prompt,
				Parts:       []llm.ContentPart{llm.Text(prompt)},
				DisplayText: prompt,
			}
			renderComposerWithState(renderer, state)
			return true
		}
		// A subagent's continuation is delivered to that subagent, not
		// submitted as a conversation turn.
		if cont, ok := state.session.(subagentAutoContinuer); ok {
			plan := turn.AutoContinuePlan{SessionID: msg.SessionID, AgentKey: view}
			if err := cont.ContinueSubagentAuto(plan, prompt); err != nil {
				renderer.RenderFrame(Frame{Kind: FrameStatus, Title: autoContinueUnavailableText(err.Error()), AgentID: view, Final: true})
			}
		}
		renderComposerWithState(renderer, state)
		return true
	}
	return false
}

// PromptSuggestedMsg carries the engine's next-step offer for the idle
// composer: the ghost text drawn while the draft is empty, until the reader
// accepts it, types over it, or starts another turn.
type PromptSuggestedMsg struct {
	SessionID  string
	RunID      string
	Suggestion string
}

// promptSuggestionUIMessage turns a suggestion lifecycle event into the message
// the event loop acts on.
func promptSuggestionUIMessage(evt event.RunEvent) (any, bool) {
	switch evt.Type {
	case event.RunEventPromptSuggested:
		var p event.PromptSuggestedPayload
		if json.Unmarshal(evt.Payload, &p) != nil || strings.TrimSpace(p.Suggestion) == "" {
			return nil, false
		}
		return PromptSuggestedMsg{SessionID: evt.SessionID, RunID: evt.RunID, Suggestion: p.Suggestion}, true
	}
	return nil, false
}

// handlePromptSuggestionNotification applies one suggestion message to the
// event loop's state, reporting false for any other message.
func handlePromptSuggestionNotification(renderer *Renderer, state *streamState, m any) bool {
	switch msg := m.(type) {
	case PromptSuggestedMsg:
		if state == nil || !sameSessionID(msg.SessionID, state.sessionID) {
			return true
		}
		state.suggestion = msg.Suggestion
		state.suggestionDismissed = false
		renderComposerWithState(renderer, state)
		return true
	}
	return false
}

// setAutoContinue records one view's pending continuation.
func (s *streamState) setAutoContinue(view string, entry *autoContinueView) {
	if s == nil {
		return
	}
	if s.autoContinue == nil {
		s.autoContinue = map[string]*autoContinueView{}
	}
	s.autoContinue[strings.TrimSpace(view)] = entry
}

// autoContinueFor returns one view's pending continuation, nil when none.
func (s *streamState) autoContinueFor(view string) *autoContinueView {
	if s == nil {
		return nil
	}
	return s.autoContinue[strings.TrimSpace(view)]
}

// announceAutoContinue draws the transcript line for each pending continuation
// that has none, into the view it belongs to, once.
func (s *streamState) announceAutoContinue(renderer *Renderer) {
	if s == nil {
		return
	}
	for view, entry := range s.autoContinue {
		if entry == nil || entry.announced {
			continue
		}
		entry.announced = true
		renderer.RenderFrame(Frame{
			Kind: FrameStatus,
			// Only the conversation's own view can be cancelled by typing.
			Title:   autoContinueTranscriptText(entry.code, entry.continueAt, time.Now(), strings.TrimSpace(view) == ""),
			AgentID: strings.TrimSpace(view),
			Final:   true,
		})
	}
}

// cancelAutoContinue is Esc or typing while the view on screen waits. It
// reports whether there was one, so Esc is consumed only when it did something.
func (s *streamState) cancelAutoContinue(renderer *Renderer) bool {
	if s == nil {
		return false
	}
	view := ""
	if renderer != nil {
		view = strings.TrimSpace(renderer.ActiveView())
	}
	entry := s.autoContinueFor(view)
	if entry == nil {
		return false
	}
	if view == "" {
		if canceller, ok := s.session.(autoContinueCanceller); ok && canceller.CancelAutoContinue(entry.sessionID) {
			// The engine's cancellation event ends the wait and says so in the
			// transcript, the same way a cancel from any other surface does.
			return true
		}
	} else if canceller, ok := s.session.(subagentAutoContinueCanceller); ok && canceller.CancelSubagentAutoContinue(entry.sessionID, view) {
		return true
	}
	// Nothing left to cancel in the engine: the timer fired as the key was
	// pressed. Clearing here is what makes the racing continuation drop.
	announced := entry.announced
	s.clearAutoContinue(view)
	if announced {
		renderer.RenderFrame(Frame{Kind: FrameStatus, Title: "Auto-continue cancelled", AgentID: view, Final: true})
	}
	return true
}

// leaveAutoContinue drops the pending or due continuations of the conversation
// being switched away from, each in its own view.
func (s *streamState) leaveAutoContinue() {
	if s == nil {
		return
	}
	s.autoContinueDue = nil
	// The offer belongs to the conversation being left: its allowance is that
	// conversation's, and the engine keeps holding it for whoever comes back.
	s.paidTier = nil
	for view, entry := range s.autoContinue {
		if entry == nil {
			continue
		}
		key := strings.TrimSpace(view)
		if key == "" {
			if canceller, ok := s.session.(autoContinueCanceller); ok {
				canceller.CancelAutoContinue(entry.sessionID)
			}
		} else if canceller, ok := s.session.(subagentAutoContinueCanceller); ok {
			canceller.CancelSubagentAutoContinue(entry.sessionID, key)
		}
	}
	s.autoContinue = nil
}

// clearAutoContinue drops one view's pending continuation.
func (s *streamState) clearAutoContinue(view string) {
	if s == nil {
		return
	}
	delete(s.autoContinue, strings.TrimSpace(view))
}

// takeAutoContinueDue hands the loop a continuation that is due, once.
func (s *streamState) takeAutoContinueDue() (ComposerSubmission, bool) {
	if s == nil || s.autoContinueDue == nil {
		return ComposerSubmission{}, false
	}
	sub := *s.autoContinueDue
	s.autoContinueDue = nil
	return sub, true
}

// maxPeerWakeQueue bounds the peer messages parked for this conversation's idle
// loop. The engine accepts at most peer.DefaultLimits.MaxQueuedPeerMessages (50)
// per conversation, so a surface is never legitimately asked to hold more; the
// number is repeated here because pkg/tui does not import pkg/peer — the process
// layer exposes the peer package to the surfaces instead (see
// process.ClaudeCodeDetected) — and the limit is a field of a struct rather than
// a package constant anyway.
const maxPeerWakeQueue = 50

// setPeerDue records a peer message waiting for the loop to run it. Each wake is
// a message of its own, so the parked messages are a queue drained oldest-first.
// A message that cannot be parked is dropped rather than allowed to displace one
// already promised a turn — the newest goes, so the order the senders were
// answered in is kept — and the drop is logged: the engine answered the sender
// as if the message were delivered, so the log line is the only account of it.
func (s *streamState) setPeerDue(prompt process.PeerPrompt) {
	if s == nil {
		return
	}
	if len(s.peerDue) >= maxPeerWakeQueue {
		slog.Warn("peer message dropped: the wake queue is full",
			"msg_id", prompt.MsgID, "session_id", prompt.SessionID, "queue_limit", maxPeerWakeQueue)
		return
	}
	s.peerDue = append(s.peerDue, prompt)
}

// takePeerDue hands the loop the oldest peer message waiting for a turn, once.
func (s *streamState) takePeerDue() (process.PeerPrompt, bool) {
	if s == nil || len(s.peerDue) == 0 {
		return process.PeerPrompt{}, false
	}
	prompt := s.peerDue[0]
	s.peerDue = s.peerDue[1:]
	if len(s.peerDue) == 0 {
		s.peerDue = nil
	}
	return prompt, true
}

// discardPeerDue drops the peer messages parked for this conversation, returning
// how many went, each logged with the id its sender was answered under. It is
// what a conversation switch does to the queue: the messages are turns for the
// conversation being left, so carrying them along would run them in a
// conversation their senders never wrote to, and leaving them for the next idle
// pass would run them there anyway.
//
// A wake that is work the conversation is owed — a finished child's report, an
// exited process's note (BackgroundWork) — is not dropped: it is handed to that
// conversation's background queue, so leaving the conversation does not abandon
// work already in flight for it (plan 522 B1). Everything else is dropped, and
// the log line is the only account of it.
func (s *streamState) discardPeerDue() int {
	if s == nil || len(s.peerDue) == 0 {
		return 0
	}
	dropped := s.peerDue
	s.peerDue = nil
	droppedCount := 0
	for _, prompt := range dropped {
		if prompt.BackgroundWork && s.handOffBackgroundPeerTurn(prompt) {
			continue
		}
		droppedCount++
		slog.Warn("peer message dropped: the conversation changed",
			"msg_id", prompt.MsgID, "session_id", prompt.SessionID)
	}
	return droppedCount
}

// handOffBackgroundPeerTurn moves one parked wake to its own conversation's
// background queue, reporting false when this surface cannot run it off screen.
func (s *streamState) handOffBackgroundPeerTurn(prompt process.PeerPrompt) bool {
	if s == nil || s.session == nil {
		return false
	}
	starter, ok := s.session.(backgroundPeerTurnStarter)
	if !ok {
		return false
	}
	if strings.TrimSpace(prompt.SessionID) == "" {
		prompt.SessionID = s.sessionID
	}
	return starter.StartBackgroundPeerTurn(prompt)
}

// autoContinueWake tells the idle loop's wait to return so it can run a due
// continuation.
func (s *streamState) autoContinueWake() bool {
	return s != nil && s.autoContinueDue != nil
}

// heldPeerMark is what the loop remembers about one held peer message beyond
// the message itself.
type heldPeerMark struct {
	// asked is set once the question was put to the person: only then is the
	// message's outcome worth a line, because only then did they see it.
	asked bool
	// left is set when the prompt ended without an answer — Esc, or an answer
	// that never reached the engine. The message stays held and the question
	// does not reopen on its own: /peers is where it is answered later.
	left bool
}

// addHeldPeer records one message the engine is holding for this conversation,
// oldest first. A message announced twice is kept once.
func (s *streamState) addHeldPeer(held process.HeldPeerMessage) {
	if s == nil || strings.TrimSpace(held.MsgID) == "" {
		return
	}
	for _, waiting := range s.heldPeers {
		if waiting.MsgID == held.MsgID {
			return
		}
	}
	s.heldPeers = append(s.heldPeers, held)
}

// nextHeldPeer is the oldest held message the person has not left for later,
// which is the one the idle loop asks about.
func (s *streamState) nextHeldPeer() (process.HeldPeerMessage, bool) {
	if s == nil {
		return process.HeldPeerMessage{}, false
	}
	for _, waiting := range s.heldPeers {
		if !s.heldMarks[waiting.MsgID].left {
			return waiting, true
		}
	}
	return process.HeldPeerMessage{}, false
}

// noteHeldPeerAsked records that the question was put to the person, and that
// it is not to be put again on its own.
func (s *streamState) noteHeldPeerAsked(msgID string) {
	msgID = strings.TrimSpace(msgID)
	if s == nil || msgID == "" {
		return
	}
	if s.heldMarks == nil {
		s.heldMarks = map[string]heldPeerMark{}
	}
	s.heldMarks[msgID] = heldPeerMark{asked: true, left: true}
}

// takeSettledHeldPeer drops one settled message from the list, reporting it and
// whether the person had been asked about it — the one case its outcome is
// worth a line of its own.
func (s *streamState) takeSettledHeldPeer(msgID string) (process.HeldPeerMessage, bool) {
	msgID = strings.TrimSpace(msgID)
	if s == nil || msgID == "" {
		return process.HeldPeerMessage{}, false
	}
	asked := s.heldMarks[msgID].asked
	delete(s.heldMarks, msgID)
	for i, waiting := range s.heldPeers {
		if waiting.MsgID != msgID {
			continue
		}
		s.heldPeers = append(s.heldPeers[:i], s.heldPeers[i+1:]...)
		return waiting, asked
	}
	return process.HeldPeerMessage{}, asked
}

// heldPeersHeld reports whether any held message still needs the person's
// answer, which is one reason the idle loop's wait returns.
func (s *streamState) heldPeersHeld() bool {
	_, waiting := s.nextHeldPeer()
	return waiting
}

// idleWake tells the idle loop's wait to return so it can do what a
// notification asked for: run a due continuation, run a peer message waiting
// for a turn of its own, or put a held peer message's question to the person.
func (s *streamState) idleWake() bool {
	return s.autoContinueWake() || s.heldPeersHeld() || len(s.peerDue) > 0
}

// handlePeerTreeCountNotification applies the footer's ⇄ roster to the
// renderer, reporting false for any other message. The roster is read off the
// loop because the directory walk is a directory read, not a render.
func handlePeerTreeCountNotification(renderer *Renderer, state *streamState, m any) bool {
	msg, ok := m.(PeerTreeCountMsg)
	if !ok {
		return false
	}
	if renderer == nil {
		return true
	}
	renderer.SetPeerCount(len(msg.Peers))
	if state != nil {
		state.peerTree = msg.Peers
		if state.panel != nil && state.panel.kind == "peers" {
			// The list emptied: the footer's segment is gone with it, and a
			// panel for a count that no longer exists closes rather than shows
			// an empty page.
			if len(msg.Peers) == 0 {
				closeUIPanel(renderer, state)
				return true
			}
			state.panel.peers = msg.Peers
		}
	}
	if state != nil && state.panel != nil {
		drawUIPanel(renderer, state)
		return true
	}
	renderComposerWithState(renderer, state)
	return true
}

// peerTreeChangeSource is the optional half of Session that says when the
// set of agents in this conversation's directory tree may have changed: a
// neighbour arrived, left, or rewrote its record. The read still happens off
// the main loop; only its result is applied there.
type peerTreeChangeSource interface {
	SubscribePeerTree(ctx context.Context) (<-chan struct{}, func())
}

// watchPeerTreeCount keeps the footer's ⇄ count and its panel's roster current
// until ctx ends: the roster is read once, then again whenever the rendezvous
// directory changes (plan 199 §3.5's poll, made immediate by plan 466). There
// is no clock here: a process killed outright has its record removed by
// whichever process notices first, and that removal is itself a change.
func watchPeerTreeCount(ctx context.Context, session Session, queue *event.Queue[any]) {
	src, ok := session.(peerWorkTreeSource)
	if !ok || queue == nil {
		return
	}
	push := func() { queue.Push(PeerTreeCountMsg{Peers: src.PeerWorkTreePeers(ctx)}) }
	// The change source is taken before the first read: a neighbour that
	// arrives between the read and the subscription would otherwise be missed
	// until it changed again, which for a record that is only rewritten on
	// change may be never (plan 466).
	changes, live := session.(peerTreeChangeSource)
	var notify <-chan struct{}
	var cancel func()
	if live {
		notify, cancel = changes.SubscribePeerTree(ctx)
		defer cancel()
	}
	push()
	if !live {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
			push()
		}
	}
}

// sessionRunningProcessCount is the footer's ⚙ figure: the running processes
// that belong to this conversation. A subagent's processes carry the parent
// conversation's session id, so they count here too; another conversation's
// processes never do.
func sessionRunningProcessCount(infos []tool.ProcessInfo, sessionID string) int {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return 0
	}
	n := 0
	for _, info := range infos {
		if info.Running && info.SessionID == sid {
			n++
		}
	}
	return n
}

// handleProcessCountNotification applies the engine's process snapshot to the
// footer's session-scoped count, reporting false for any other message. The
// /processes panel lists the whole environment, not this conversation's share:
// a change re-reads its rows in place and never closes it (plan 654).
func handleProcessCountNotification(renderer *Renderer, state *streamState, m any) bool {
	msg, ok := m.(ProcessCountMsg)
	if !ok {
		return false
	}
	if renderer == nil {
		return true
	}
	if state != nil {
		state.processInfos = msg.Infos
		renderer.SetProcessCount(sessionRunningProcessCount(msg.Infos, state.sessionID))
		if state.panel != nil && state.panel.kind == "processes" {
			state.panel.refreshProcesses()
		}
	} else {
		renderer.SetProcessCount(0)
	}
	if state != nil && state.panel != nil {
		drawUIPanel(renderer, state)
		return true
	}
	renderComposerWithState(renderer, state)
	return true
}

// processChangeSource is the optional half of Session that says when a
// background process of this harness process started or exited. The snapshot
// is read off the main loop; only its result is applied there.
type processChangeSource interface {
	SubscribeProcessChanges(ctx context.Context) (<-chan struct{}, func())
}

// watchProcessCount keeps the footer's ⚙ count current until ctx ends: the
// engine's snapshot is read once, then again whenever a process starts or
// exits (plan 654, mirroring watchPeerTreeCount). The change source is taken
// before the first read so a start landing between the two is not missed.
func watchProcessCount(ctx context.Context, session Session, queue *event.Queue[any]) {
	ps, ok := session.(processPanelSession)
	if !ok || queue == nil {
		return
	}
	push := func() {
		infos, err := ps.PanelProcesses()
		if err != nil {
			return
		}
		queue.Push(ProcessCountMsg{Infos: infos})
	}
	changes, live := session.(processChangeSource)
	var notify <-chan struct{}
	var cancel func()
	if live {
		notify, cancel = changes.SubscribeProcessChanges(ctx)
		defer cancel()
	}
	push()
	if !live {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
			push()
		}
	}
}

// handlePeerHoldNotification applies one held or settled peer message to the
// event loop's state, reporting false for any other message. It never asks
// anything: the question belongs to the idle loop, which is the one place a
// tool approval cannot be waiting for the input (plan 199 §3.3).
func handlePeerHoldNotification(renderer *Renderer, state *streamState, m any) bool {
	switch msg := m.(type) {
	case PeerHeldMsg:
		if state == nil || !sameSessionID(msg.SessionID, state.sessionID) {
			return true
		}
		state.addHeldPeer(process.HeldPeerMessage{
			MsgID:    strings.TrimSpace(msg.Held.MsgID),
			From:     msg.Held.From,
			FromName: msg.Held.FromName,
			Preview:  msg.Held.Preview,
			Cause:    msg.Held.Cause,
			HeldAtMs: msg.Held.HeldAtMs,
		})
		return true
	case PeerSettledMsg:
		if state == nil || !sameSessionID(msg.SessionID, state.sessionID) {
			return true
		}
		held, asked := state.takeSettledHeldPeer(msg.MsgID)
		// A message that was never put to the person needs no account of
		// itself here; one they answered, or left, does.
		if asked && renderer != nil {
			outcome := strings.TrimSpace(msg.Outcome)
			if outcome == "" {
				outcome = "settled"
			}
			renderer.RenderFrame(Frame{
				Kind:  FrameSystem,
				Title: "Held message from " + heldPeerName(held) + " " + outcome,
				Final: true,
			})
		}
		return true
	}
	return false
}

func sameSessionID(a, b string) bool {
	return strings.TrimSpace(a) == strings.TrimSpace(b)
}

// PaidTierOfferedMsg reports a choice the engine is holding: a request refused
// because a free tier's allowance is spent, on a model row the product also sells
// as a paid twin. Ctrl-P takes the paid rate and resends the turn; Esc drops the
// offer. Typing does not drop it — the offer is a price, and reading the
// conversation is not an answer.
type PaidTierOfferedMsg struct {
	SessionID   string
	RunID       string
	Provider    string
	FreeModel   string
	PaidModel   string
	DisplayName string
	ResetAt     time.Time
}

// paidTierUIMessage turns the engine's offer event into the message the event
// loop acts on.
func paidTierUIMessage(evt event.RunEvent) (any, bool) {
	var p event.PaidTierOfferedPayload
	if json.Unmarshal(evt.Payload, &p) != nil {
		return nil, false
	}
	if strings.TrimSpace(p.FreeModel) == "" || strings.TrimSpace(p.PaidModel) == "" {
		return nil, false
	}
	var resetAt time.Time
	if raw := strings.TrimSpace(p.ResetAt); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, false
		}
		resetAt = parsed
	}
	return PaidTierOfferedMsg{
		SessionID:   evt.SessionID,
		RunID:       evt.RunID,
		Provider:    strings.TrimSpace(p.Provider),
		FreeModel:   strings.TrimSpace(p.FreeModel),
		PaidModel:   strings.TrimSpace(p.PaidModel),
		DisplayName: strings.TrimSpace(p.DisplayName),
		ResetAt:     resetAt,
	}, true
}

// paidTierView is what the event loop knows about one offer on the table.
type paidTierView struct {
	sessionID   string
	displayName string
	paidModel   string
	resetAt     time.Time
}

// paidTierUser is the optional half of Session that answers the offer: it records
// the choice and lets the engine resend the turn.
type paidTierUser interface {
	UsePaidTier(sessionID string) error
}

// paidTierDismisser is the optional half of Session that drops the offer.
type paidTierDismisser interface {
	DismissPaidTierOffer(sessionID string) bool
}

// UsePaidTier records the reader's choice of the paid twin for the offer the
// conversation is waiting on.
func (s *ChatSession) UsePaidTier(sessionID string) error {
	if s == nil || s.Core == nil {
		return turn.ErrPaidTierNoOffer
	}
	return s.Core.UsePaidTier(context.Background(), sessionID)
}

// DismissPaidTierOffer drops the conversation's offer without spending the paid
// rate.
func (s *ChatSession) DismissPaidTierOffer(sessionID string) bool {
	if s == nil || s.Core == nil {
		return false
	}
	return s.Core.DismissPaidTierOffer(sessionID)
}

// suggestionController is the optional half of Session that moves the idle
// composer's next-step offer: taking it into the draft, or typing over it.
type suggestionController interface {
	AcceptSuggestion(sessionID string)
	DismissSuggestion(sessionID string)
}

// AcceptSuggestion records the reader taking the ghost into the draft, clearing
// the engine's unused-offer backoff so generation resumes every turn.
func (s *ChatSession) AcceptSuggestion(sessionID string) {
	if s == nil || s.Core == nil {
		return
	}
	s.Core.AcceptSuggestion(sessionID)
}

// DismissSuggestion hides the ghost because the reader is typing their own next
// message; the engine stops generating until the next turn.
func (s *ChatSession) DismissSuggestion(sessionID string) {
	if s == nil || s.Core == nil {
		return
	}
	s.Core.DismissSuggestion(sessionID)
}

// setPaidTierOffer records the offer on the table.
func (s *streamState) setPaidTierOffer(offer *paidTierView) {
	if s == nil {
		return
	}
	s.paidTier = offer
}

// paidTierFor answers the offer on the table, nil when none.
func (s *streamState) paidTierFor() *paidTierView {
	if s == nil {
		return nil
	}
	return s.paidTier
}

// clearPaidTierOffer drops the local offer.
func (s *streamState) clearPaidTierOffer() {
	if s == nil {
		return
	}
	s.paidTier = nil
}

// usePaidTierOffer answers the offer with the paid rate. It reports whether there
// was an offer, so Ctrl-P is consumed only when it did something.
func (s *streamState) usePaidTierOffer(renderer *Renderer) bool {
	offer := s.paidTierFor()
	if offer == nil {
		return false
	}
	user, ok := s.session.(paidTierUser)
	if !ok {
		return false
	}
	// The engine starts the resend through the continuation port; the offer is
	// cleared here because the engine has already taken it.
	s.clearPaidTierOffer()
	if err := user.UsePaidTier(offer.sessionID); err != nil {
		renderer.RenderFrame(Frame{Kind: FrameStatus, Title: paidTierUnavailableText(err.Error()), Final: true})
	}
	return true
}

// dismissPaidTierOffer drops the offer on Esc, and reports whether there was one.
func (s *streamState) dismissPaidTierOffer(renderer *Renderer) bool {
	offer := s.paidTierFor()
	if offer == nil {
		return false
	}
	if dismisser, ok := s.session.(paidTierDismisser); ok {
		dismisser.DismissPaidTierOffer(offer.sessionID)
	}
	s.clearPaidTierOffer()
	return true
}

// handlePaidTierNotification applies one offer message to the event loop's state,
// reporting false for any other message. It draws the line once, under the
// refusal that produced it.
//
// The line is a transcript FrameStatus row, not a strip above the composer: that
// is the paradigm this terminal already uses for live notices about a finished
// turn (auto-continue draws its wait the same way, notify.go's
// AutoContinueScheduledMsg path and announceAutoContinue), and it keeps the
// notice in scrollback where the failed turn's error is. The plan's "one line
// above the composer" is realised by that sibling, deliberately, so the two
// choices a spent allowance can offer read the same.
func handlePaidTierNotification(renderer *Renderer, state *streamState, m any) bool {
	msg, ok := m.(PaidTierOfferedMsg)
	if !ok {
		return false
	}
	if state == nil || !sameSessionID(msg.SessionID, state.sessionID) {
		return true
	}
	view := &paidTierView{sessionID: msg.SessionID, displayName: msg.DisplayName, paidModel: msg.PaidModel, resetAt: msg.ResetAt}
	state.setPaidTierOffer(view)
	// One line, in the conversation's own view: a subagent's failure is reported
	// in that subagent's view and its allowance is the conversation's.
	if renderer != nil && renderer.ActiveView() == "" {
		renderer.RenderFrame(Frame{Kind: FrameStatus, Title: paidTierNoticeText(view), Final: true})
	}
	renderComposerWithState(renderer, state)
	return true
}

// paidTierClockZone is the zone the product writes its reset stamps in; the
// notice spells the reset in it and says so, so a reader in another zone is not
// misled.
var paidTierClockZone = time.FixedZone("UTC+8", 8*60*60)

// paidTierNoticeText is the line the transcript keeps while the choice stands.
func paidTierNoticeText(view *paidTierView) string {
	paid := strings.TrimSpace(view.displayName)
	if paid == "" {
		paid = view.paidModel
	}
	head := "Free tier spent"
	if !view.resetAt.IsZero() {
		head += " until " + view.resetAt.In(paidTierClockZone).Format("2006-01-02 15:04:05") + " (UTC+8)"
	}
	return head + ". Ctrl-P use paid (" + paid + ") Esc dismiss"
}

func paidTierUnavailableText(detail string) string {
	text := "Could not switch to the paid model"
	if detail = strings.TrimSpace(detail); detail != "" {
		text += ": " + detail
	}
	return text
}

// autoContinueHeadline names what stopped the conversation.
func autoContinueHeadline(code string) string {
	if code == string(llm.ExplainRateLimitThrottle) {
		return "Rate limited"
	}
	return "Usage limit reached"
}

// autoContinueTranscriptText is the line the transcript keeps. typingCancels
// says whether typing would cancel the wait, which is true only where there is
// an input box to type into: a subagent's view has one only while that subagent
// is running, and an execution waiting out a usage limit is not running.
func autoContinueTranscriptText(code string, at, now time.Time, typingCancels bool) string {
	hint := " esc to cancel"
	if typingCancels {
		hint = " esc or type to cancel"
	}
	return autoContinueHeadline(code) + " continuing automatically at " + autoContinueClock(at, now) + hint
}

func autoContinueUnavailableText(detail string) string {
	text := "Auto-continue could not start"
	if detail = strings.TrimSpace(detail); detail != "" {
		text += ": " + detail
	}
	return text
}

// autoContinueClock renders the continuation time on the reader's clock, as
// coarsely as it can while staying unambiguous: the time alone today, the
// weekday within the week, the date beyond it.
func autoContinueClock(at, now time.Time) string {
	at = at.In(now.Location())
	clock := at.Format("3:04pm")
	ay, am, ad := at.Date()
	ny, nm, nd := now.Date()
	switch {
	case ay == ny && am == nm && ad == nd:
		return clock
	case at.After(now) && at.Sub(now) < 6*24*time.Hour:
		return at.Format("Mon") + " " + clock
	case ay == ny:
		return at.Format("Jan 2") + ", " + clock
	default:
		return at.Format("Jan 2 2006") + ", " + clock
	}
}
