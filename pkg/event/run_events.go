package event

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	RunEventTurnStarted            = "turn_started"
	RunEventTurnCompleted          = "turn_completed"
	RunEventTurnCancelled          = "turn_cancelled"
	RunEventTurnError              = "turn_error"
	RunEventTurnFailed             = "turn_failed"
	RunEventAssistantDelta         = "assistant_delta"
	RunEventAssistantDone          = "assistant_done"
	RunEventReasoningDelta         = "reasoning_delta"
	RunEventReasoningDone          = "reasoning_done"
	RunEventUsageDelta             = "usage_delta"
	RunEventToolStarted            = "tool_call_started"
	RunEventToolOutputDelta        = "tool_output_delta"
	RunEventToolCompleted          = "tool_call_completed"
	RunEventTurnDiffUpdated        = DiffEventTurnUpdated
	RunEventApprovalReq            = "approval_requested"
	RunEventApprovalResolved       = ApprovalEventResolved
	RunEventContextCompacting      = "context_compacting"
	RunEventContextCompactProgress = "context_compact_progress"
	RunEventContextCompacted       = CompactEventContextCompacted
	RunEventContextCompactError    = "context_compact_failed"
	RunEventConfigReloaded         = "config_reloaded"
	RunEventModeChanged            = "mode_changed"
	RunEventPlanUpdated            = "plan_updated"
	RunEventForkAgentCompleted     = "fork_agent_completed"
	RunEventGoalStarted            = "goal_started"
	RunEventGoalRoundStarted       = "goal_round_started"
	RunEventGoalCompleted          = "goal_completed"
	RunEventPendingInputUpdated    = "pending_input_updated"
	RunEventQueuedInputReleased    = "queued_input_released"
	// RunEventInputDelivered reports a steer the run handed its model at a
	// tool boundary: the user's own message, which a surface draws into the
	// conversation where the model received it — between what the run said
	// before it and what it says in answer — the way the terminal draws it
	// and where the transcript keeps it.
	RunEventInputDelivered  = "input_delivered"
	RunEventSessionSwitched = "session_switched"
	RunEventSubagentSpawned = "subagent_spawned"
	RunEventSubagentEnded   = "subagent_ended"
	// RunEventSubagentInputDelivered reports a message the user sent a running
	// subagent, delivered to the model at a tool boundary. The surface draws it
	// as a user message in that subagent's own view; it persists, so a replay
	// draws it too.
	RunEventSubagentInputDelivered = "subagent_input_delivered"
	// RunEventSubagentPaused reports a subagent the user interrupted from its
	// own view: the attempt in flight stopped, and the execution waits for the
	// user's next message instead of ending. The message that resumes it is the
	// subagent_input_delivered that follows; it persists, so a replay draws the
	// interruption where it happened.
	RunEventSubagentPaused = "subagent_paused"
	// RunEventPlanReviewStarted is a second opinion being asked for an
	// exit-plan approval. ReviewID is the dispatch id of the review run: the
	// reviewer's subagent_spawned names it as its ParentToolCallID, the way a
	// subagent names the tool call that dispatched it.
	RunEventPlanReviewStarted = "plan_review_started"
	// RunEventPlanReviewed ends one: Outcome is "done", "stopped",
	// "timed_out" or "failed", Error the raw error of a failed review.
	RunEventPlanReviewed = "plan_reviewed"
	// The auto-continue lifecycle: a turn stopped by a spent usage allowance is
	// resumed by the runtime itself once the allowance returns. Scheduled when
	// the wait starts, then exactly one of started (the wait ran out and the
	// continuation turn is being submitted) or cancelled (someone stopped it, a
	// new turn took its place, or the surface could not start one).
	RunEventAutoContinueScheduled = "auto_continue_scheduled"
	RunEventAutoContinueStarted   = "auto_continue_started"
	RunEventAutoContinueCancelled = "auto_continue_cancelled"
	// The prompt-suggestion lifecycle: after a turn ends the engine predicts the
	// user's next message and offers it as ghost text in an idle, empty composer.
	// Suggested carries the prediction. It is push-only by design: the ghost is
	// live state about an idle composer, so a page opened later must not replay a
	// stale suggestion. The unused-offer backoff throttles generation silently —
	// it announces nothing.
	RunEventPromptSuggested = "prompt_suggested"
	// RunEventPaidTierOffered announces a choice where the other two announce a
	// wait: a request the provider refused because a free tier's allowance is
	// spent, on a product that sells a paid twin of the same model row. The
	// surface offers the switch; answering it records the choice and resends the
	// turn through the same continuation port. One event per offer, durable so a
	// page opened after it draws the same choice.
	RunEventPaidTierOffered = "paid_tier_offered"
	// RunEventHeartbeatFired announces a heartbeat starting a turn in its
	// own conversation, so a page watching the run can draw its prompt.
	RunEventHeartbeatFired = "heartbeat_fired"
	// RunEventProcessExitFired announces a background process's exit note
	// starting a turn of its own in a conversation (plan 518): a page watching
	// the run it did not start draws the process-exit card from the fields the
	// engine read out of the note.
	RunEventProcessExitFired = "process_exit_fired"
	// RunEventImageRejected reports that the provider refused an image this run
	// carried: the request was retried with the image degraded to a text note
	// and the turn continued. It is a run event and not a transcript row because
	// the conversation keeps its images — after /model the same pictures are
	// sent to a model that can see them. The refusal names no image: the
	// provider's own sentence never does.
	RunEventImageRejected = "image_rejected"
	// RunEventTransportRetry announces that a transport failure killed the
	// current LLM attempt and the request is about to be re-sent (Cleared
	// unset), or that the retry is over (Cleared set: the retried request
	// started producing output, or the retry loop returned). A non-Cleared
	// event implies discard: every holder of the dead attempt's in-flight
	// streamed text drops it, and both surfaces draw the error/retry cards.
	// Push-only by design — the retried answer lands in the transcript whole.
	RunEventTransportRetry = "transport_retry"
	// RunEventResponseNotice is a line about the response itself — an answer
	// finished from what completed, a stream retried without streaming — that
	// belongs in the conversation, so the event is stored with it rather than
	// pushed only.
	RunEventResponseNotice = "response_notice"
	// RunEventBatchExecution is one move of a task execution's own state, told
	// by the engine that made it: the execution a turn admitted is running, or
	// it ended in the status the engine recorded. A surface that shows a
	// running task reads its state from these frames rather than asking the
	// task over and over — the state is the engine's fact, not a fact the
	// page can infer. Durable by design: the snapshot a page receives when it
	// binds carries the execution's last state, so a page opened mid-run draws
	// it without a read of its own.
	RunEventBatchExecution = "batch_execution"
	// RunEventFirstToken reports how long the model took to start answering —
	// one subagent execution's wait; AgentID names whose. Push-only by design:
	// the wait is live state about a run in flight, and the durable copy for a
	// subagent is on its subagent_ended payload, so the event is pushed to
	// whoever is watching and never stored.
	RunEventFirstToken = "first_token"
	// RunEventPeerMessageHeld reports a peer message this session is holding
	// for the person's decision rather than delivering: the sender's permission
	// mode differs from this session's, or this session bypasses approvals and
	// the sender asserted no mode at all. The message is delivered only after
	// the person releases it; the surface asks (plans 196, 199).
	RunEventPeerMessageHeld = "peer_message_held"
	// RunEventPeerMessageSettled closes one held peer message with what became
	// of it: released, denied, or expired without an answer.
	RunEventPeerMessageSettled = "peer_message_settled"
	// RunEventSessionRate reports the main agent's (the conversation's own)
	// current output rate: completion tokens per second of model-call time,
	// one decimal, over the session's top-level runs — the subagent runs
	// they dispatched are not part of it. Durable by design: a reload, replay
	// or reattach restores the last readout from the event log.
	RunEventSessionRate = "session_rate_updated"
	// RunEventSubagentRate reports one subagent's own current output rate
	// (completion tokens per second of model-call time, one decimal, over
	// that subagent's run tree). Its payload carries the subagent's roster
	// key so the subagent view's footer follows the agent it shows; the main
	// view never reads it. Durable by design, like RunEventSessionRate.
	RunEventSubagentRate = "subagent_rate_updated"
)

// IsPushOnlyStreamEvent reports a fragment of a run as it happens — answer and
// reasoning text, the end of a reasoning block, a chunk of a tool's output.
// Each is kept once elsewhere: the words in the transcript (written as each
// block ends), the tool's output on its completed step. These events are
// pushed to whoever is watching and never stored.
func IsPushOnlyStreamEvent(eventType string) bool {
	switch eventType {
	case RunEventAssistantDelta, RunEventAssistantDone, RunEventReasoningDelta, RunEventReasoningDone, RunEventToolOutputDelta, RunEventTransportRetry, RunEventFirstToken, RunEventPromptSuggested:
		return true
	}
	return false
}

type RunEvent struct {
	ID string `json:"id"`
	// Sequence is the durable, conversation-wide cursor. Run-local step
	// sequence numbers cannot order concurrent children or close the gap
	// between a history snapshot and a live subscription.
	Sequence int64 `json:"sequence,omitempty"`
	// SchemaVersion lets old clients reject or resync an event shape they do
	// not understand instead of silently projecting incomplete history.
	SchemaVersion int             `json:"schema_version,omitempty"`
	RunID         string          `json:"run_id,omitempty"`
	SessionID     string          `json:"session_id,omitempty"`
	Type          string          `json:"type"`
	Payload       json.RawMessage `json:"payload,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

const RunEventSchemaVersion = 1

func NewRunEvent(id, runID, sessionID, eventType string, payload any, createdAt time.Time) RunEvent {
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return RunEvent{
		ID:            id,
		SchemaVersion: RunEventSchemaVersion,
		RunID:         runID,
		SessionID:     sessionID,
		Type:          eventType,
		Payload:       EncodePayload(SanitizeForPublic(payload)),
		CreatedAt:     createdAt.UTC(),
	}
}

func EncodePayload(v any) json.RawMessage {
	if v == nil {
		return nil
	}
	switch raw := v.(type) {
	case json.RawMessage:
		if raw == nil {
			return nil
		}
		return SanitizeRawJSON(raw)
	case []byte:
		if raw == nil {
			return nil
		}
		return SanitizeRawJSON(json.RawMessage(raw))
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return SanitizeRawJSON(json.RawMessage(b))
	}
}

type TurnStartedPayload struct{}

// BatchExecutionPayload is one task execution's state as the engine recorded
// it: the execution a turn admitted is running (StartedAt set), or it ended in
// Status — completed, stopped or failed — with FinishedAt and, for a failure,
// the stable ErrorCode and the provider's own ErrorText. TaskID and Seq name
// the task and which execution of it this is, so a page showing one execution
// can tell its own frames from a newer execution's.
type BatchExecutionPayload struct {
	TaskID     string `json:"task_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
	Seq        int    `json:"seq,omitempty"`
	Status     string `json:"status"`
	ErrorCode  string `json:"error_code,omitempty"`
	ErrorText  string `json:"error_text,omitempty"`
	StartedAt  int64  `json:"started_at,omitempty"`
	FinishedAt int64  `json:"finished_at,omitempty"`
}

// RunPlanFacts is a run's final checklist state, carried by every way a run
// ends — completed, cancelled or failed — because every run closes with its
// worked line and the terminal's names the checklist whichever way it ended.
// Empty when the run had no checklist.
type RunPlanFacts struct {
	PlanDone  int `json:"plan_done,omitempty"`
	PlanTotal int `json:"plan_total,omitempty"`
}

// Artifact is one delivered file as integrators and surfaces receive it.
// Paths are the server's; a client downloads through the gateway's
// /api/chat/sessions/{session_id}/artifacts/{id}/content route.
type Artifact struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	RunID       string `json:"run_id,omitempty"`
	ToolCallID  string `json:"tool_call_id,omitempty"`
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	RelPath     string `json:"rel_path,omitempty"`
	MIME        string `json:"mime"`
	Kind        string `json:"kind"`
	Preview     string `json:"preview,omitempty"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256,omitempty"`
	Origin      string `json:"origin"`
	CreatedAt   int64  `json:"created_at"`
}

// RunArtifacts is every file a run delivered, carried by every way a run
// ends — the structured result an integrating system reads.
type RunArtifacts struct {
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

type TurnCompletedPayload struct {
	Text      string `json:"text,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
	RunPlanFacts
	RunArtifacts
}

type TurnCancelledPayload struct {
	Message string `json:"message,omitempty"`
	RunPlanFacts
	RunArtifacts
}

type TurnErrorPayload struct {
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
	RunPlanFacts
	RunArtifacts
	// Title is the heading a surface shows above the error. A turn error that
	// belongs to a named subsystem — an MCP server that did not start, say —
	// says so here rather than in prose, so the surface can render the heading
	// it uses for that subsystem and the reader can tell where the failure came
	// from before reading a word of it.
	Title string `json:"title,omitempty"`
	// Source names the subsystem the failure belongs to, "" for the turn itself
	// and "mcp" for the MCP startup below. It is machine-readable on purpose:
	// a surface picks its heading and its routing from this, not by parsing the
	// error text, which is the server's own sentence and may be in any language.
	Source string `json:"source,omitempty"`
	// Server and Generation identify the MCP server a startup failure belongs
	// to. Together they are also the failure's identity: a server fails once per
	// generation, and the pair is what makes the durable record idempotent.
	Server     string `json:"server,omitempty"`
	Generation string `json:"generation,omitempty"`
	// Detail is the machine-readable half of the failure. Error carries the
	// runtime's English sentence; Detail lets a surface with its own locale
	// phrase the same failure itself, and re-phrase it when the viewer switches
	// language. Nil when the failure was not a provider refusal.
	Detail *TurnErrorDetail `json:"detail,omitempty"`
}

// MCPStartupErrorSource is TurnErrorPayload.Source for an MCP startup failure.
const MCPStartupErrorSource = "mcp"

// TurnErrorDetail is a classified provider failure on the wire: a stable code
// plus the facts a surface needs to write its own sentence. It mirrors
// llm.ErrorExplanation, converted at the gateway so the event vocabulary does
// not depend on the provider layer.
type TurnErrorDetail struct {
	// Code names the failure, e.g. "rate_limit_quota" or "credentials".
	Code string `json:"code"`
	// Status is the HTTP status the provider answered with, 0 when none.
	Status int `json:"status,omitempty"`
	// Plan names the subscription tier a spent allowance belongs to.
	Plan string `json:"plan,omitempty"`
	// ProviderMessage is the provider's own sentence, unwrapped and capped.
	ProviderMessage string `json:"provider_message,omitempty"`
	// ResetAt is when a spent allowance returns, RFC 3339, empty when unknown.
	// It is absolute so a surface renders it in the viewer's own time zone and
	// recomputes the remaining wait at the moment it draws.
	ResetAt string `json:"reset_at,omitempty"`
	// RetryAfterSeconds is how long that wait was when the response arrived.
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
}

// AutoContinueScheduledPayload says when a session stopped by a usage limit will
// continue by itself. The times are absolute RFC 3339 stamps so every surface
// renders them on its viewer's own clock, and a surface that draws the notice
// long after the event recomputes the remaining wait instead of repeating it.
type AutoContinueScheduledPayload struct {
	// ContinueAt is when the continuation turn is submitted.
	ContinueAt string `json:"continue_at"`
	// ResetAt is when the provider said the allowance returns; ContinueAt is a
	// moment after it, so a clock slightly ahead of the provider's does not
	// spend the continuation on a request that is refused again.
	ResetAt string `json:"reset_at,omitempty"`
	// Code is the classified failure that stopped the turn: "rate_limit_quota"
	// for a spent plan allowance, "rate_limit_throttle" for a request-rate
	// limit that named its own wait.
	Code string `json:"code,omitempty"`
	// Plan names the subscription tier the allowance belongs to, when known.
	Plan string `json:"plan,omitempty"`
	// Attempt counts the continuations in a row this one would be, from 1.
	Attempt int `json:"attempt,omitempty"`
	// AgentID is the roster key of the subagent this continuation belongs to,
	// empty for the conversation's own. It is what routes the notice to that
	// subagent's view rather than the primary one.
	AgentID string `json:"agent_id,omitempty"`
}

// PromptSuggestedPayload carries the engine's prediction of the user's next
// message, offered as ghost text in an idle, empty composer. Suggestion is the
// sanitized, filter-passing text; empty means nothing is offered.
type PromptSuggestedPayload struct {
	Suggestion string `json:"suggestion"`
}

// AutoContinueStartedPayload marks the wait running out: the continuation turn
// is being submitted to the session. Prompt is the user turn it submits, so a
// surface watching a run it did not start can show the message that began it.
type AutoContinueStartedPayload struct {
	Attempt int    `json:"attempt,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	// AgentID is the roster key of the subagent whose continuation this is,
	// empty for the conversation's own.
	AgentID string `json:"agent_id,omitempty"`
}

// AutoContinueCancelledPayload ends a wait that never fired. Reason is one of
// the turn package's AutoContinue* reasons; Error carries the surface's own
// failure text when it could not start the turn.
type AutoContinueCancelledPayload struct {
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// AgentID is the roster key of the subagent whose continuation this is,
	// empty for the conversation's own.
	AgentID string `json:"agent_id,omitempty"`
}

// PaidTierOfferedPayload says which pair of models a refusal put in front of the
// reader: the free tier that ran out, the paid twin the same row is sent as once
// they agree, and when the free tier returns.
//
// ResetAt is absolute and may be empty: the products that sell a paid twin do not
// all state when the free allowance comes back, and a choice with no reset to
// expire with cannot be written down (the runtime keeps it for this process).
type PaidTierOfferedPayload struct {
	// Provider is the model row's provider.
	Provider string `json:"provider"`
	// FreeModel is the row's own model — the tier that ran out.
	FreeModel string `json:"free_model"`
	// PaidModel is the twin the row is sent as after the switch.
	PaidModel string `json:"paid_model"`
	// DisplayName is the product's name for the pair, what a surface shows.
	DisplayName string `json:"display_name,omitempty"`
	// ResetAt is when the free tier returns, RFC 3339, empty when unknown.
	ResetAt string `json:"reset_at,omitempty"`
}

// HeartbeatFiredPayload marks a heartbeat starting a turn in its// conversation. Prompt is the message it sent, so a page watching a run it
// did not start can draw that message as the turn's first row.
type HeartbeatFiredPayload struct {
	Prompt string `json:"prompt,omitempty"`
}

// ProcessExitFiredPayload marks a background process's exit note starting a
// turn of its own in a conversation (plan 518). The body and the exit facts
// are the note read once by the engine, so a page watching the run draws the
// same card a reload reads from the transcript.
type ProcessExitFiredPayload struct {
	ProcessExitBody   string `json:"process_exit_body,omitempty"`
	ProcessExitFailed bool   `json:"process_exit_failed,omitempty"`
	ProcessExitCode   int    `json:"process_exit_code,omitempty"`
	ProcessExitSignal int    `json:"process_exit_signal,omitempty"`
}

// TurnFailedPayload distinguishes a terminal failure from a streamed error.
type TurnFailedPayload struct {
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// PeerMessageHeldPayload announces a peer message this session is holding for
// the person to release or deny. Preview is the message's opening, already
// cut, so a surface can say what arrived without carrying the whole thing;
// Cause is why it was held — one of PeerHoldCause*.
type PeerMessageHeldPayload struct {
	MsgID    string `json:"msg_id"`
	From     string `json:"from,omitempty"`
	FromName string `json:"from_name,omitempty"`
	Preview  string `json:"preview,omitempty"`
	// PeerBody is the message itself, the envelope's markup taken off it, for
	// a surface that quotes the words rather than the wrapper (plan 200 §3).
	PeerBody string `json:"peer_body,omitempty"`
	Cause    string `json:"cause"`
	HeldAtMs int64  `json:"held_at_ms"`
}

// PeerMessageSettledPayload closes a held peer message: Outcome is
// released (delivered after the person allowed it), denied (the person
// declined it) or expired (nothing decided it in time, or the registration
// mode changed under it).
type PeerMessageSettledPayload struct {
	MsgID   string `json:"msg_id"`
	Outcome string `json:"outcome"`
}

// The reasons a peer message is held, carried by PeerMessageHeldPayload.Cause.
const (
	// PeerHoldCauseModeMismatch: the sender's permission mode and this
	// session's differ.
	PeerHoldCauseModeMismatch = "mode-mismatch"
	// PeerHoldCauseNoModeAsserted: this session bypasses approval prompts and
	// the message asserts no mode, so what it assumes cannot be checked.
	PeerHoldCauseNoModeAsserted = "no-mode-asserted"
	// PeerHoldCauseHoldAll: this session holds every peer message.
	PeerHoldCauseHoldAll = "hold-all"
)

// The outcomes a held peer message can settle with.
const (
	PeerOutcomeReleased = "released"
	PeerOutcomeDenied   = "denied"
	PeerOutcomeExpired  = "expired"
)

// ConfigReloadedPayload describes a successful live configuration swap.
type ConfigReloadedPayload struct {
	Path string `json:"path,omitempty"`
}

// A compaction reaches every surface as one lifecycle keyed by CompactionID:
// context_compacting when it starts, context_compact_progress while it runs,
// and exactly one of context_compacted or context_compact_failed when it ends.
// AgentID names the subagent whose history was compacted and is empty for the
// conversation's own; it routes the whole lifecycle to that subagent's view.

// ContextCompactingPayload marks a compaction that has started. TokensBefore is
// the size of the history being compacted.
type ContextCompactingPayload struct {
	CompactionID string `json:"compaction_id"`
	Trigger      string `json:"trigger,omitempty"`
	TokensBefore int    `json:"tokens_before,omitempty"`
	AgentID      string `json:"agent_id,omitempty"`
}

// ContextCompactProgressPayload reports how far a running compaction has come.
// Percent only rises and stays below 100: the terminal event completes it.
type ContextCompactProgressPayload struct {
	CompactionID string `json:"compaction_id"`
	Percent      int    `json:"percent"`
	Phase        string `json:"phase,omitempty"`
	AgentID      string `json:"agent_id,omitempty"`
}

// ContextCompactFailedPayload ends a compaction that replaced nothing. A
// cancelled compaction is reported as Cancelled rather than as an error the
// user did not cause.
type ContextCompactFailedPayload struct {
	CompactionID string `json:"compaction_id"`
	Trigger      string `json:"trigger,omitempty"`
	Error        string `json:"error,omitempty"`
	Cancelled    bool   `json:"cancelled,omitempty"`
	AgentID      string `json:"agent_id,omitempty"`
}

// CompactionPhase values name what a running compaction is doing, in the
// order it does them: the model takes in the history, writes the summary, and
// the checkpoint is saved.
const (
	CompactPhaseReading     = "reading"
	CompactPhaseSummarizing = "summarizing"
	CompactPhaseSaving      = "saving"
)

type AssistantDeltaPayload struct {
	Text         string `json:"text,omitempty"`
	AgentID      string `json:"agent_id,omitempty"`
	FirstDeltaMS int64  `json:"first_delta_ms,omitempty"`
}

// AssistantDonePayload reports that an answer-text block ended inside the
// response: the surface seals the streamed assistant block it holds.
type AssistantDonePayload struct {
	AgentID string `json:"agent_id,omitempty"`
}

type ReasoningDeltaPayload struct {
	Text    string `json:"text,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
}

type ReasoningDonePayload struct {
	AgentID string `json:"agent_id,omitempty"`
}

type UsageDeltaPayload struct {
	AgentID      string `json:"agent_id,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
}

type SubagentSpawnedPayload struct {
	AgentID   string `json:"agent_id,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	// Title is the short name for the task, Task the full dispatch prompt. A
	// roster row and a card show the title; only the subagent's own view opens
	// with the prompt.
	Title            string `json:"title,omitempty"`
	Task             string `json:"task,omitempty"`
	WorkerSessionID  string `json:"worker_session_id,omitempty"`
	ParentRunID      string `json:"parent_run_id,omitempty"`
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	TaskIndex        int    `json:"task_index"`
	ExecutionID      string `json:"execution_id,omitempty"`
	// The model this execution runs on, resolved once when it starts;
	// surfaces show it rather than re-deriving it from the agent's type.
	ModelProvider string `json:"model_provider,omitempty"`
	Model         string `json:"model,omitempty"`
	// ModelName is the vendor listing's readable name for Model (model_name),
	// empty when the listing named none. Display only: a surface shows
	// ModelName when set, Model otherwise; identity keeps Model.
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the row the model
	// is, for a custom row: a surface names the row by it instead of the
	// custom placeholder (owner 2026-12-14). Empty for any other row and for
	// an event recorded before it was carried; display only, identity keeps
	// ModelProvider/Model.
	CatalogProvider string `json:"catalog_provider,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Origin is who started this execution: "user" when a message the user
	// sent the subagent began it, empty when the dispatching agent did.
	Origin string `json:"origin,omitempty"`
}

// SubagentInputDeliveredPayload reports a message handed to a running
// subagent at a tool boundary. A surface renders it in that subagent's own
// view: as a user message when the person sent it, as a peer's card when
// Origin says another agent wrote it.
type SubagentInputDeliveredPayload struct {
	AgentID     string `json:"agent_id,omitempty"`
	ExecutionID string `json:"execution_id,omitempty"`
	Text        string `json:"text,omitempty"`
	// Origin is the delivered message's own origin, when it had one: a peer
	// message handed to a running subagent is another agent's letter, and the
	// surface has to draw it as such rather than as the person's own words.
	// Empty for everything the person typed.
	Origin string `json:"origin,omitempty"`
	// FromName, PeerMark and PeerTone identify the peer who wrote it, derived
	// by the engine so no surface hashes a name itself. They travel only for a
	// peer origin, and only when the message was one envelope — the same
	// contract InputDeliveredPayload carries for the conversation's own view.
	FromName string `json:"from_name,omitempty"`
	PeerMark string `json:"peer_mark,omitempty"`
	PeerTone int    `json:"peer_tone,omitempty"`
	// PeerBody is the words inside a peer envelope: what the letter shows.
	// Text keeps the envelope the model read, so a page that drew Text would
	// paint the transport's own markup at the reader. It is empty when the
	// content was not one envelope, and the page then shows Text.
	PeerBody string `json:"peer_body,omitempty"`
	// ProcessExitBody, ProcessExitFailed, ProcessExitCode and
	// ProcessExitSignal are a background process's exit note read for the
	// subagent's view (plan 518): derived once by the engine, they travel
	// only for a process origin.
	ProcessExitBody   string `json:"process_exit_body,omitempty"`
	ProcessExitFailed bool   `json:"process_exit_failed,omitempty"`
	ProcessExitCode   int    `json:"process_exit_code,omitempty"`
	ProcessExitSignal int    `json:"process_exit_signal,omitempty"`
}

// SubagentPausedPayload names the subagent whose execution the user
// interrupted from its view and that now waits for their next message.
type SubagentPausedPayload struct {
	AgentID     string `json:"agent_id,omitempty"`
	ExecutionID string `json:"execution_id,omitempty"`
}

// InputDeliveredPayload is a steer the run handed its model: the message as
// its sender wrote it, with what it attached.
type InputDeliveredPayload struct {
	Text          string   `json:"text"`
	Attachments   []string `json:"attachments,omitempty"`
	MentionImages []string `json:"mention_images,omitempty"`
	// Origin is the delivered message's own origin, when it had one: a peer
	// message handed to a running turn is another session's letter, and the
	// surface has to draw it as such rather than as the person's own words
	// (plan 200 §3). Empty for everything the person typed or attached.
	Origin string `json:"origin,omitempty"`
	// FromName, PeerMark and PeerTone identify the peer who wrote it, derived
	// by the engine so no surface hashes a name itself. They travel only for a
	// peer origin, and only when the message was one envelope.
	FromName string `json:"from_name,omitempty"`
	PeerMark string `json:"peer_mark,omitempty"`
	PeerTone int    `json:"peer_tone,omitempty"`
	// PeerBody is the words inside a peer envelope: what the letter shows.
	// Text keeps the envelope the model read, so a page that drew Text would
	// paint the transport's own markup at the reader (plan 246 §3.4). It is
	// empty when the content was not one envelope, and the page then shows
	// Text, which is the whole of what arrived.
	PeerBody string `json:"peer_body,omitempty"`
	// PeerReceipts are a delivery note's rows, one per recipient: what became
	// of each message this conversation sent (plan 420). They travel so a
	// running page draws the note as the card a reloaded one draws from the
	// transcript, instead of leaving the card empty until the page reloads.
	PeerReceipts []InputDeliveredReceipt `json:"peer_receipts,omitempty"`
	// ProcessExitBody, ProcessExitFailed, ProcessExitCode and
	// ProcessExitSignal are a background process's exit note read for the
	// card (plan 518): derived once by the engine from the note the model
	// read, they travel only for a process origin.
	ProcessExitBody   string `json:"process_exit_body,omitempty"`
	ProcessExitFailed bool   `json:"process_exit_failed,omitempty"`
	ProcessExitCode   int    `json:"process_exit_code,omitempty"`
	ProcessExitSignal int    `json:"process_exit_signal,omitempty"`
}

// InputDeliveredReceipt is one recipient's answer to a message this
// conversation sent, as the delivery card draws it. The engine read it out of
// its own receipt summary; a surface never parses the note (plan 420).
type InputDeliveredReceipt struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
	Mark   string `json:"mark"`
	Tone   int    `json:"tone"`
}

// FirstTokenPayload reports how long one run waited for the model's first
// output, as the engine measured it once. AgentID names the subagent
// execution the wait belongs to; empty is the conversation's own run.
type FirstTokenPayload struct {
	AgentID      string `json:"agent_id,omitempty"`
	FirstTokenMs int64  `json:"first_token_ms"`
}

type SubagentEndedPayload struct {
	AgentID          string `json:"agent_id,omitempty"`
	AgentType        string `json:"agent_type,omitempty"`
	TaskID           string `json:"task_id,omitempty"`
	Status           string `json:"status,omitempty"`
	Error            string `json:"error,omitempty"`
	Output           string `json:"output,omitempty"`
	WorkerSessionID  string `json:"worker_session_id,omitempty"`
	ParentRunID      string `json:"parent_run_id,omitempty"`
	ParentToolCallID string `json:"parent_tool_call_id,omitempty"`
	TaskIndex        int    `json:"task_index"`
	ExecutionID      string `json:"execution_id,omitempty"`
	// FinishedAtMs is the moment this execution actually stopped, so a
	// surface stops its task clock there; a reaped execution's is when its
	// process was last seen, not when it was reaped.
	FinishedAtMs int64 `json:"finished_at_ms,omitempty"`
	// FirstTokenMs is how long this execution waited for the model's first
	// output; 0 when it never produced one. The subagent views draw it on the
	// "Worked for" line, and a reload reads it from here.
	FirstTokenMs int64 `json:"first_token_ms,omitempty"`
}

// PlanReviewStartedPayload opens one plan review: the user asked a model of
// their choosing for a second opinion on the plan an exit-plan approval is
// holding.
type PlanReviewStartedPayload struct {
	ActionID string `json:"action_id"`
	ReviewID string `json:"review_id"`
	// ModelID is the configured row (fb_llm_models id) the review runs on —
	// the user picked that row, so two rows of one provider/model are two
	// reviewers. Empty for a review recorded before ids were carried.
	ModelID  string `json:"model_id,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
	// ModelName is the vendor listing's readable name for Model (model_name),
	// empty when the listing named none; display only, identity keeps Model.
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's row
	// (see SubagentSpawnedPayload); display only.
	CatalogProvider string `json:"catalog_provider,omitempty"`
	// ContinuesReviewID names the review whose subagent conversation this one
	// continues: the user asked the same reviewer to look again, so the review
	// runs on in that reviewer's own session. Empty = a fresh review.
	ContinuesReviewID string `json:"continues_review_id,omitempty"`
}

// PlanReviewedPayload closes the review PlanReviewStartedPayload opened: its
// outcome, and the review itself when there is one.
type PlanReviewedPayload struct {
	ActionID  string `json:"action_id"`
	ReviewID  string `json:"review_id"`
	ModelID   string `json:"model_id,omitempty"`
	Provider  string `json:"provider,omitempty"`
	Model     string `json:"model"`
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the reviewer's row
	// (see SubagentSpawnedPayload); display only.
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Text            string `json:"text,omitempty"`
	DurationMs      int64  `json:"duration_ms,omitempty"`
	Outcome         string `json:"outcome"`
	Error           string `json:"error,omitempty"`
	// Code classifies a failure a surface says in the viewer's own language
	// (run.ImageInputRefusedCode, run.ImageRejectedCode); Error stays the
	// engine's sentence for everything else.
	Code string `json:"code,omitempty"`
}

type ModeChangedPayload struct {
	Mode  string `json:"mode,omitempty"`
	Phase string `json:"phase,omitempty"`
}

type PendingInputUpdatedPayload struct {
	// AgentID names the subagent whose channel preview changed; empty means
	// the primary conversation's queue.
	AgentID        string   `json:"agent_id,omitempty"`
	PendingSteers  []string `json:"pending_steers"`
	RejectedSteers []string `json:"rejected_steers"`
	QueuedMessages []string `json:"queued_messages"`
}

// QueuedInputReleasedPayload hands back, as a run ends, every message the
// user sent it that it never took: the client that sent them sends them next
// or takes them back, so they are never dropped with the run. Next lists the
// messages to merge into one and send as the next turn, in the engine's
// order; Inputs lists the messages that go back to the composer instead. The
// engine decides which is which — the client only obeys.
type QueuedInputReleasedPayload struct {
	// AgentID names the subagent whose channel released input; empty means
	// the primary conversation's queue.
	AgentID string          `json:"agent_id,omitempty"`
	Inputs  []ReleasedInput `json:"inputs"`
	Next    []ReleasedInput `json:"next,omitempty"`
}

// ReleasedInput is one released message, whole.
type ReleasedInput struct {
	Text          string   `json:"text"`
	Attachments   []string `json:"attachments,omitempty"`
	MentionImages []string `json:"mention_images,omitempty"`
}

// SessionSwitchedPayload records a surface moving to another session.
type SessionSwitchedPayload struct {
	PreviousID string `json:"previous_id,omitempty"`
	SessionID  string `json:"session_id,omitempty"`
}

type PlanUpdateItem struct {
	ID      string `json:"id,omitempty"`
	Content string `json:"content,omitempty"`
	Status  string `json:"status,omitempty"`
}

type PlanUpdatedPayload struct {
	Title     string           `json:"title,omitempty"`
	Completed int              `json:"completed,omitempty"`
	Total     int              `json:"total,omitempty"`
	Items     []PlanUpdateItem `json:"items,omitempty"`
	// AgentID is the roster key of the subagent whose todo list this is, empty
	// for the primary agent. A plan update is the rendering of a session_todo
	// call, so it belongs to the same view that call's card would have, and a
	// surface with per-agent views needs the attribution to place it. It is
	// persisted with the step so a replayed subagent view rebuilds the same
	// card the live run showed.
	AgentID string `json:"agent_id,omitempty"`
}

// PlanEmittingTool reports whether a tool is rendered by the plan card it
// emits rather than by an ordinary tool card. Its raw result is a todo list
// serialized as JSON, which is what the plan card already shows in readable
// form, so showing both puts the same information on screen twice — once
// unreadably.
func PlanEmittingTool(toolName string) bool {
	switch strings.TrimSpace(toolName) {
	case "session_todo":
		return true
	}
	return false
}

// ToolStepRendersAsPlan reports whether one lifecycle step of such a tool is
// already represented by that plan card, so no tool card belongs to it.
//
// This is the single answer every path has to give: the live terminal hook, the
// live gateway hook, and the projection that rebuilds a run from its persisted
// steps. When each decided separately, the primary agent's conversation showed
// the plan card while a subagent's own view showed the raw JSON result, and a
// replayed transcript showed both.
func ToolStepRendersAsPlan(toolName, kind, errText string) bool {
	if !PlanEmittingTool(toolName) {
		return false
	}
	switch strings.TrimSpace(kind) {
	case RunEventToolStarted:
		return true
	case RunEventToolOutputDelta, RunEventToolCompleted:
		// A failure has no plan card to be represented by, so it keeps its own.
		return strings.TrimSpace(errText) == ""
	}
	return false
}

// GoalStartedPayload opens a /goal: the objective the turn works toward, in
// rounds, until a check of the workspace finds it met.
type GoalStartedPayload struct {
	Objective string `json:"objective"`
	MaxRounds int    `json:"max_rounds"`
	// AfterRowID is the transcript row the line is drawn after: the message
	// that asked for the goal.
	AfterRowID int64 `json:"after_row_id,omitempty"`
}

// GoalRoundStartedPayload opens a continuation round. Why is the check's
// reason for carrying on.
type GoalRoundStartedPayload struct {
	Round int    `json:"round"`
	Why   string `json:"why,omitempty"`
	// CheckAgentID is the roster key of the check that sent the goal on.
	CheckAgentID string `json:"check_agent_id,omitempty"`
	// AfterRowID is the transcript row the line is drawn after: the last one
	// the previous rounds wrote.
	AfterRowID int64 `json:"after_row_id,omitempty"`
}

// The ways a goal ends.
const (
	GoalStatusDone        = "done"        // the check found the objective met
	GoalStatusStuck       = "stuck"       // the check found no progress
	GoalStatusCapped      = "capped"      // the round limit was reached
	GoalStatusInterrupted = "interrupted" // the user stopped the turn
	GoalStatusFailed      = "failed"      // a round or the check failed; Why is the error
)

// GoalCompletedPayload closes a /goal.
type GoalCompletedPayload struct {
	Objective  string `json:"objective,omitempty"`
	Rounds     int    `json:"rounds,omitempty"`
	Status     string `json:"status,omitempty"`
	Why        string `json:"why,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// CheckAgentID is the roster key of the last check, when one ran.
	CheckAgentID string `json:"check_agent_id,omitempty"`
}

// ImageRejectedPayload is one provider refusal of an image this run carried.
// Code is the stable wire code (see run.ImageRejectedCode for the turn refusal
// that follows such a record); Reason is the provider's own sentence, already
// flattened to one line and bounded by pkg/llm, so a surface may quote it.
type ImageRejectedPayload struct {
	Code     string `json:"code,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// ModelName is the vendor listing's readable name for Model (model_name),
	// empty when the listing named none; display only, identity keeps Model.
	ModelName string `json:"model_name,omitempty"`
	// CatalogProvider is the provider whose data describes the row the model
	// is (see SubagentSpawnedPayload); display only.
	CatalogProvider string `json:"catalog_provider,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// TransportRetryPayload mirrors llm.TransportRetry on the wire. Retry/Total
// is the n/total progress the cards show (the denominator is the configured
// cap, not a constant); WaitMs drives the live countdown; Status is the HTTP
// status behind Error (0 for transport failures); Cleared marks the retry's
// end; AgentID routes the event to the subagent whose stream died, empty
// meaning the conversation's own.
type TransportRetryPayload struct {
	Retry   int    `json:"retry"`
	Total   int    `json:"total"`
	WaitMs  int64  `json:"wait_ms"`
	Error   string `json:"error"`
	Status  int    `json:"status,omitempty"`
	AgentID string `json:"agent_id,omitempty"`
	Cleared bool   `json:"cleared,omitempty"`
	// DropFinishedThinking: the resend also withdraws the thinking blocks the
	// dead attempt finished.
	DropFinishedThinking bool `json:"drop_finished_thinking,omitempty"`
	// DropAttemptOutput: the resend or give-up also withdraws the dead attempt's
	// finished answer-text blocks (sent before any tool call is ready).
	DropAttemptOutput bool `json:"drop_attempt_output,omitempty"`
}

// ResponseNoticePayload mirrors llm.ResponseNotice on the wire. Kind is the
// stable wire code ("incomplete", "streaming_fallback"); Text is the exact
// sentence the conversation shows; AgentID routes the event to the subagent
// whose response it describes, empty meaning the conversation's own.
type ResponseNoticePayload struct {
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	AgentID string `json:"agent_id,omitempty"`
}
