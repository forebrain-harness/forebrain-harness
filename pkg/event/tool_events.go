package event

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	ToolEventStarted     = RunEventToolStarted
	ToolEventOutputDelta = RunEventToolOutputDelta
	ToolEventCompleted   = RunEventToolCompleted
)

const (
	ToolErrorNone              = ""
	ToolErrorValidation        = "validation"
	ToolErrorPermissionDenied  = "permission_denied"
	ToolErrorPolicyBlocked     = "policy_blocked"
	ToolErrorMCPAuth           = "mcp_auth"
	ToolErrorMCPSessionExpired = "mcp_session_expired"
	ToolErrorExecution         = "execution"
)

type ToolEvent struct {
	RunID     string          `json:"run_id,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

type ToolCallStartedPayload struct {
	Kind         string         `json:"kind,omitempty"`
	StepID       string         `json:"step_id,omitempty"`
	Description  string         `json:"description,omitempty"`
	ToolName     string         `json:"tool_name,omitempty"`
	CurrentQuery string         `json:"current_query,omitempty"`
	Input        map[string]any `json:"input,omitempty"`
	// Summary is the single line a surface labels the call with ("running git
	// diff"). The runtime computes it so every surface says the same thing
	// about the same call.
	Summary string `json:"summary,omitempty"`
	// DisplayFacts is the versioned structured card facts (pkg/tool's
	// CardFacts), marshaled once by the engine and carried verbatim. A reader
	// that does not know the version — or finds the field missing or
	// malformed — reads no facts and renders from the legacy fields as before.
	// Raw JSON, not a re-encoded copy, so the object a surface sends on stays
	// the object the engine built.
	DisplayFacts json.RawMessage `json:"display_facts,omitempty"`
	ToolMeta     ToolCallMeta    `json:"tool_meta,omitempty"`
}

// ToolCallOutputDeltaPayload carries an incremental tool result.
//
// A delta is a boundary of a call that is still executing, so it carries the
// same summary and meta its start did: a surface that joins the call mid-stream
// — or repaints its card from this event — must be able to say what is running
// and that it is still running, without inferring either.
type ToolCallOutputDeltaPayload struct {
	StepID   string `json:"step_id,omitempty"`
	ToolName string `json:"tool_name,omitempty"`
	Text     string `json:"text,omitempty"`
	AgentID  string `json:"agent_id,omitempty"`
	Summary  string `json:"summary,omitempty"`
	// DisplayFacts is the running call's facts: its identity and header, never
	// a result — the chunk itself rides Text.
	DisplayFacts json.RawMessage `json:"display_facts,omitempty"`
	ToolMeta     ToolCallMeta    `json:"tool_meta,omitempty"`
}

type ToolCallMeta struct {
	ToolName string `json:"tool_name,omitempty"`
	Status   string `json:"status,omitempty"`
	// DenyFeedback is the user's own words when they refused this call, for
	// the card that shows the refusal (plan 154). Empty on every call the user
	// did not refuse with words.
	DenyFeedback string         `json:"deny_feedback,omitempty"`
	Purpose      string         `json:"purpose,omitempty"`
	Invocation   string         `json:"invocation,omitempty"`
	Input        map[string]any `json:"input,omitempty"`
	AgentID      string         `json:"agent_id,omitempty"`
	AgentType    string         `json:"agent_type,omitempty"`
	AgentKind    string         `json:"agent_kind,omitempty"`
	Category     string         `json:"category,omitempty"`
	SkillName    string         `json:"skill_name,omitempty"`
	SkillPath    string         `json:"skill_path,omitempty"`
	// SkillVersion is the version a completed skill_publish produced, projected
	// so the card's head names it from the same fact live and after a reload.
	// Absent on every other call.
	SkillVersion int `json:"skill_version,omitempty"`
	// ResultLines and ResultOffset are the engine-observed extent of a paging
	// read: how many content lines the engine returned and the 0-based line it
	// started at. A surface labels the card with the returned page (lines
	// 1-200) — never the requested window, and never a count re-derived from
	// rendered rows. Absent on non-paging tools.
	ResultLines  int `json:"result_lines,omitempty"`
	ResultOffset int `json:"result_offset,omitempty"`
	// PreviewKind marks a step whose result is a previewable artifact rather
	// than text (currently only "image"); PreviewPath is the absolute path a
	// surface fetches the pixels from. All Preview* fields are facts, never
	// base64, and mirror tool.ToolMeta so the live web path and a replayed row
	// draw the same thumbnail.
	PreviewKind   string `json:"preview_kind,omitempty"`
	PreviewPath   string `json:"preview_path,omitempty"`
	PreviewMIME   string `json:"preview_mime,omitempty"`
	PreviewWidth  int    `json:"preview_width,omitempty"`
	PreviewHeight int    `json:"preview_height,omitempty"`
	PreviewBytes  int    `json:"preview_bytes,omitempty"`
	PreviewScaled bool   `json:"preview_scaled,omitempty"`
	// StartedAtMs is when a still-executing call began (Unix milliseconds);
	// surfaces show "running for N s" from it. Absent once the call settles.
	StartedAtMs int64 `json:"started_at_ms,omitempty"`
	// Origin distinguishes an explicit skill invocation from an LLM-initiated
	// skill read for audit only. Surfaces must not branch on it.
	Origin string `json:"origin,omitempty"`
	// SubagentCall is the structured card facts of a subagent_* call, derived
	// once by the runtime so every surface draws the same card.
	SubagentCall *SubagentCall `json:"subagent_call,omitempty"`
	// PlanOnly marks an exit_plan_mode approved as "keep the plan only": the
	// plan is the deliverable and must not be carried out.
	PlanOnly bool `json:"plan_only,omitempty"`
	// Deliverables is what a present_files call registered — one row per file
	// the user receives. It mirrors tool.ToolMeta.Deliverables so a card
	// painted live and the same card repainted by a replay draw the same list;
	// absent on every other call and on steps recorded before the tool
	// reported its rows.
	Deliverables []Deliverable `json:"deliverables,omitempty"`
}

// Deliverable is one file a present_files call registered. pkg/tool owns the
// derivation and pkg/event declares the same shape for the event boundary;
// pkg/event imports only the standard library, and pkg/tool already imports
// pkg/event, so the conversion lives in pkg/tool (DeliverablesFromEvent).
type Deliverable struct {
	Title   string `json:"title,omitempty"`
	Name    string `json:"name,omitempty"`
	Kind    string `json:"kind,omitempty"`
	RelPath string `json:"rel_path,omitempty"`
	Size    int64  `json:"size,omitempty"`
}

// SubagentCall is what one subagent_* tool call is about — the tasks it
// dispatched, checked, waited for, stopped or listed — decoded once from the
// call's input and from the result the model received, so the terminal and
// the web draw the same card from the same facts. It never carries a prompt or
// a subagent's answer: those belong in the subagent's own view.
type SubagentCall struct {
	// Verb is what the call does to its tasks: "run" (subagent_run and
	// subagent_fanout), "send", "continue", "status", "wait", "close", "list".
	Verb  string             `json:"verb"`
	Tasks []SubagentCallTask `json:"tasks"`
}

// SubagentCallTask is one task a subagent_* call is about.
type SubagentCallTask struct {
	// Index is the task's position in the call: tasks[i] of a fanout, the
	// i-th record of a list, 0 otherwise. A dispatch's lifecycle events carry
	// the same index, which is how a surface binds the task to its agent.
	Index int `json:"index"`
	// Key is the roster key of the agent the task runs as (agent.RosterKey),
	// when the input or result names it; empty for a task that has not
	// started or never will.
	Key       string `json:"key,omitempty"`
	Title     string `json:"title,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	// Status is one of "waiting", "running", "done", "failed", "cancelled",
	// "skipped", or "" when the call has not said yet.
	Status string `json:"status,omitempty"`
	// Error is why a task failed or was skipped, as the engine described it.
	Error string `json:"error,omitempty"`
	// TimedOut is set when subagent_wait returned while the task was still
	// running.
	TimedOut bool `json:"timed_out,omitempty"`
	// StopRequested is set when subagent_close asked the task to stop.
	StopRequested bool `json:"stop_requested,omitempty"`
	// ExecutionID names the execution the result describes (one agent runs
	// once per dispatch and once per continue). A surface uses it to keep a
	// row's clock on the same execution the lifecycle events report.
	ExecutionID string `json:"execution_id,omitempty"`
	// StartedAt and FinishedAt are that execution's clock as the result
	// reported it, unix seconds; every task row shows its elapsed time from
	// them (running: live from StartedAt; ended: FinishedAt - StartedAt).
	StartedAt  int64 `json:"started_at,omitempty"`
	FinishedAt int64 `json:"finished_at,omitempty"`
}

type ToolCallCompletedPayload struct {
	Kind            string         `json:"kind,omitempty"`
	StepID          string         `json:"step_id,omitempty"`
	Description     string         `json:"description,omitempty"`
	DurationSeconds float64        `json:"duration_seconds,omitempty"`
	Data            string         `json:"data,omitempty"`
	ToolName        string         `json:"tool_name,omitempty"`
	Output          map[string]any `json:"output,omitempty"`
	Error           string         `json:"error,omitempty"`
	ErrorType       string         `json:"error_type,omitempty"`
	DisplayBody     string         `json:"display_body,omitempty"`
	ActionID        string         `json:"action_id,omitempty"`
	ActionKind      string         `json:"action_kind,omitempty"`
	RetainAsHistory bool           `json:"retain_as_history,omitempty"`
	// Summary is the single line a surface labels the call with ("ran read_file
	// 42 bytes"), computed by the runtime so every surface agrees.
	Summary string `json:"summary,omitempty"`
	// DisplayFacts is the versioned structured card facts (pkg/tool's
	// CardFacts), marshaled once by the engine and carried verbatim. A reader
	// that does not know the version — or finds the field missing or
	// malformed — reads no facts and renders from the legacy fields as before.
	DisplayFacts json.RawMessage `json:"display_facts,omitempty"`
	ToolMeta     ToolCallMeta    `json:"tool_meta,omitempty"`
}

func ClassifyToolError(msg string) string {
	s := strings.ToLower(strings.TrimSpace(msg))
	if s == "" {
		return ToolErrorNone
	}
	switch {
	case strings.Contains(s, "previously denied") ||
		strings.Contains(s, "permission denied") ||
		strings.Contains(s, "denied by permission") ||
		strings.Contains(s, "user denied"):
		return ToolErrorPermissionDenied
	case strings.Contains(s, "classifier blocked") ||
		strings.Contains(s, "policy blocked") ||
		strings.Contains(s, "blocked by policy"):
		return ToolErrorPolicyBlocked
	case strings.Contains(s, "insufficient_scope") ||
		strings.Contains(s, "needs-auth") ||
		strings.Contains(s, "unauthorized") ||
		strings.Contains(s, "oauth"):
		return ToolErrorMCPAuth
	case strings.Contains(s, "-32001") ||
		strings.Contains(s, "session expired") ||
		strings.Contains(s, "session not found"):
		return ToolErrorMCPSessionExpired
	case strings.Contains(s, "invalid tool arguments") ||
		strings.Contains(s, "invalid argument") ||
		strings.Contains(s, "unmarshal") ||
		strings.Contains(s, "parse"):
		return ToolErrorValidation
	default:
		return ToolErrorExecution
	}
}
