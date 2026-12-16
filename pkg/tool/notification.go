// Tool notifications: the hook, its contract, and the notifier.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
)

// eventDeliverables mirrors a call's delivered rows across the event boundary,
// whose shape is declared separately: pkg/event carries only the standard
// library, and pkg/tool already imports it, so it cannot own the tool type.
// Every ToolMeta rebuild point (RunEventFromStep, a subagent's mirror, a
// replay) goes through this pair, or a row list the live card had would be
// missing from the replayed one.
func eventDeliverables(rows []Deliverable) []event.Deliverable {
	if len(rows) == 0 {
		return nil
	}
	out := make([]event.Deliverable, 0, len(rows))
	for _, row := range rows {
		out = append(out, event.Deliverable{
			Title: row.Title, Name: row.Name, Kind: row.Kind,
			RelPath: row.RelPath, Size: row.Size,
		})
	}
	return out
}

// DeliverablesFromEvent is eventDeliverables' other direction: the rows a
// surface reconstructs into a ToolMeta from a canonical event.
func DeliverablesFromEvent(rows []event.Deliverable) []Deliverable {
	if len(rows) == 0 {
		return nil
	}
	out := make([]Deliverable, 0, len(rows))
	for _, row := range rows {
		out = append(out, Deliverable{
			Title: row.Title, Name: row.Name, Kind: row.Kind,
			RelPath: row.RelPath, Size: row.Size,
		})
	}
	return out
}

// RunEventFromStep converts a user-visible tool boundary to the canonical
// event consumed by both live surfaces and resume replay. Keeping this next to
// the display normalizer prevents TUI and gateway from serializing different
// facts for the same tool call.
func RunEventFromStep(ctx context.Context, sessionID, runID, channel string, evt StepEvent) (event.RunEvent, bool) {
	evt = NormalizeToolStepForDisplay(evt)
	if !ToolStepUserVisible(evt) || strings.TrimSpace(evt.ToolName) == "" {
		return event.RunEvent{}, false
	}
	// A plan-emitting tool speaks through its plan update, which is projected
	// just below. Building a tool event for the same call as well would put the
	// raw result next to the card that already renders it.
	if ToolStepRendersAsPlan(evt) {
		return event.RunEvent{}, false
	}
	meta := EnrichToolMeta(ctx, BuildToolMeta(evt))
	// The facts are built once per event and carried verbatim on every
	// boundary: the live payload, the replayed row and (through the persisted
	// display part) a reloaded session all marshal the same document.
	facts := CardFactsJSON(evt)
	eventMeta := event.ToolCallMeta{
		ToolName: meta.ToolName, Status: meta.Status,
		DenyFeedback: meta.DenyFeedback,
		Purpose:      meta.Purpose,
		Invocation:   meta.Invocation, Input: meta.Input, AgentID: meta.AgentID,
		AgentType: meta.AgentType, AgentKind: meta.AgentKind, Category: meta.Category,
		SkillName: meta.SkillName, SkillPath: meta.SkillPath,
		SkillVersion: meta.SkillVersion,
		ResultLines:  meta.ResultLines, ResultOffset: meta.ResultOffset,
		PreviewKind: meta.PreviewKind, PreviewPath: meta.PreviewPath, PreviewMIME: meta.PreviewMIME,
		PreviewWidth: meta.PreviewWidth, PreviewHeight: meta.PreviewHeight,
		PreviewBytes: meta.PreviewBytes, PreviewScaled: meta.PreviewScaled,
		StartedAtMs: meta.StartedAtMs,
		PlanOnly:    meta.PlanOnly,
		// Origin is audit metadata; it rides on the canonical payload but never
		// on ToolMeta, so no renderer can branch on it.
		Origin:       strings.TrimSpace(evt.Origin),
		SubagentCall: meta.SubagentCall,
		Deliverables: eventDeliverables(meta.Deliverables),
	}
	stepID := strings.TrimSpace(evt.StepID)
	id := ""
	if stepID != "" && evt.Kind != event.RunEventToolOutputDelta {
		id = fmt.Sprintf("tool:%s:%s:%s%s", strings.TrimSpace(runID), stepID, strings.TrimSpace(evt.Kind), toolStepBoundary(ctx, evt))
	}
	var payload any
	switch evt.Kind {
	case event.RunEventPlanUpdated:
		// The plan update is the user-facing form of a session_todo call, and
		// the only one. Projecting it here is what carries a subagent's todo
		// list to the surfaces, which reach a child run's steps through the
		// canonical event stream and not through the parent's step ledger.
		if evt.PlanUpdate == nil {
			return event.RunEvent{}, false
		}
		plan := *evt.PlanUpdate
		if strings.TrimSpace(plan.AgentID) == "" {
			plan.AgentID = meta.AgentID
		}
		payload = plan
	case event.RunEventToolStarted:
		payload = event.ToolCallStartedPayload{
			Kind: evt.Kind, StepID: stepID, Description: "tool " + evt.ToolName,
			ToolName: evt.ToolName, Input: evt.Input,
			Summary: strings.TrimSpace(SummarizeToolStep(evt)), DisplayFacts: facts, ToolMeta: eventMeta,
		}
	case event.RunEventToolOutputDelta:
		chunk, _ := evt.Output["chunk"].(string)
		if chunk == "" {
			return event.RunEvent{}, false
		}
		payload = event.ToolCallOutputDeltaPayload{
			StepID: stepID, ToolName: evt.ToolName, Text: chunk, AgentID: meta.AgentID,
			Summary: strings.TrimSpace(SummarizeToolStep(evt)), DisplayFacts: facts, ToolMeta: eventMeta,
		}
	case event.RunEventToolCompleted:
		rendered, _ := BuildRenderedToolStepNotification(sessionID, runID, channel, evt)
		rendered.ToolMeta = meta
		body := strings.TrimSpace(rendered.DisplayBody)
		if body == "" {
			body, _ = FormatToolStepResult(evt, DefaultMaxFormattedBody)
			body = strings.TrimSpace(body)
		}
		data := ""
		if raw, err := json.Marshal(evt.Output); err == nil {
			data = string(raw)
		}
		payload = event.ToolCallCompletedPayload{
			Kind: evt.Kind, StepID: stepID, Description: "tool " + evt.ToolName,
			DurationSeconds: evt.Duration.Seconds(), Data: data, ToolName: evt.ToolName,
			Output: evt.Output, Error: evt.Error, ErrorType: event.ClassifyToolError(evt.Error),
			DisplayBody: body, ActionID: evt.ActionID, ActionKind: evt.ActionKind,
			RetainAsHistory: evt.RetainAsHistory,
			Summary:         strings.TrimSpace(SummarizeToolStep(evt)), DisplayFacts: facts, ToolMeta: eventMeta,
		}
	default:
		return event.RunEvent{}, false
	}
	return event.NewRunEvent(id, strings.TrimSpace(runID), strings.TrimSpace(sessionID), strings.TrimSpace(evt.Kind), payload, time.Now().UTC()), true
}

// toolStepBoundary names which of a tool call's boundaries an event reports,
// so each of them gets an identity of its own.
//
// One logical call emits several events under a single step id whenever an
// approval stands between it and its result: the execution that ran before the
// gate is preserved as a historical attempt, the gate itself is a completion of
// its own, and the replay a granted approval starts produces a second
// started/completed pair. While all of them were "tool:<run>:<step>:<kind>",
// the session event log — which is idempotent by id so a reconnect may safely
// re-publish — kept the first and handed the first one's payload back for every
// later one. The call's real result was therefore never recorded, and each
// surface repainted the superseded attempt in its place, once per swallowed
// event.
//
// The name is built from what actually makes a boundary distinct: which
// execution it belongs to — unnamed for the call's first, named by the approval
// that authorized a replay — and, within that execution, the ordinal of an
// attempt that finished before the call itself did.
func toolStepBoundary(ctx context.Context, evt StepEvent) string {
	boundary := ""
	if approved := strings.TrimSpace(ApprovedActionIDFromContext(ctx)); approved != "" {
		boundary += ":approved-" + approved
	}
	if evt.Attempt > 0 {
		boundary += ":attempt-" + strconv.Itoa(evt.Attempt)
	}
	// A refused call's answer is a completion of its own. Without its own
	// boundary it would share the id of the completion that reported the
	// call waiting for approval, and the idempotent event log would keep
	// that one and drop the refusal.
	if evt.Denied {
		boundary += ":denied"
	}
	return boundary
}

func BuildToolStepHookInput(sessionID, runID, channel string, evt StepEvent) (NotificationHookInput, bool) {
	rendered, ok := BuildRenderedToolStepNotification(sessionID, runID, channel, evt)
	if !ok {
		return NotificationHookInput{}, false
	}
	return rendered.Input, true
}

func BuildRenderedToolStepNotification(sessionID, runID, channel string, evt StepEvent) (RenderedNotification, bool) {
	evt = NormalizeToolStepForDisplay(evt)
	if strings.TrimSpace(evt.ToolName) == "" {
		return RenderedNotification{}, false
	}
	if !ToolStepUserVisible(evt) {
		return RenderedNotification{}, false
	}
	if strings.TrimSpace(evt.Kind) == StepKindToolStarted {
		return RenderedNotification{}, false
	}
	if stepRequiresApproval(evt) {
		return RenderedNotification{}, false
	}
	displayBody, _ := FormatToolStepResult(evt, DefaultMaxFormattedBody)
	displayBody = strings.TrimSpace(displayBody)
	if displayBody == "" {
		if strings.EqualFold(strings.TrimSpace(evt.ToolName), "skill") && strings.TrimSpace(evt.Error) == "" {
			return RenderedNotification{}, false
		}
		displayBody = strings.TrimSpace(evt.Error)
	}
	typ := "tool_result"
	if strings.TrimSpace(evt.Error) != "" {
		typ = "tool_error"
	} else if strings.TrimSpace(evt.Kind) == StepKindToolStarted {
		typ = "tool_started"
	}
	input := NotificationHookInput{
		HookEventName:    "Notification",
		SessionID:        strings.TrimSpace(sessionID),
		RunID:            strings.TrimSpace(runID),
		Channel:          strings.TrimSpace(channel),
		Message:          displayBody,
		Title:            "Tool " + strings.TrimSpace(evt.ToolName),
		NotificationType: typ,
		ToolName:         strings.TrimSpace(evt.ToolName),
		ToolUseID:        strings.TrimSpace(evt.StepID),
		// The step's own facts ride every tool-step notification from 521A's
		// double write on: a hook reads the card as data beside the prose, and
		// a facts-first renderer (StepCardViews) rebuilds the body from them.
		Facts: CardFactsJSON(evt),
	}
	// typ only ever carries tool_result/tool_error/tool_started, so this
	// notification is always transcript-role "tool".
	return RenderedNotification{
		Input:          input,
		DisplayBody:    displayBody,
		ToolMeta:       EnrichToolMeta(nil, BuildToolMeta(evt)),
		TranscriptRole: "tool",
		Facts:          input.Facts,
	}, true
}

// ToolStepUserVisible is the shared user-delivery policy for ordinary tool
// lifecycle events. request_permissions is always user-visible: transcripts
// must show the permission request whether it needed an approval prompt or
// was auto-approved (the rendered body explains the exemption reason).
func ToolStepUserVisible(evt StepEvent) bool {
	if !evt.SuppressUI {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(evt.ToolName), "request_permissions") {
		return true
	}
	if strings.TrimSpace(evt.Error) != "" || strings.TrimSpace(evt.ActionID) != "" || strings.TrimSpace(evt.ActionKind) != "" {
		return true
	}
	requiresAction, _ := evt.Output["requires_action"].(bool)
	return requiresAction
}

type NotificationRequest struct {
	Key       string
	Message   string
	Title     string
	SessionID string
	RunID     string
	Channel   string
}

type notificationContract struct {
	Title string
	Type  string
}

var notificationContracts = map[string]notificationContract{
	"auto-mode-unavailable": {Title: "Auto Mode", Type: "auto_mode_unavailable"},
	"subscription-switch":   {Title: "Subscription", Type: "subscription_switch"},
	"deprecation":           {Title: "Deprecation", Type: "deprecation"},
	"ide-status":            {Title: "IDE Status", Type: "ide_status"},
	"install-message":       {Title: "Installation", Type: "install_message"},
	"mcp-connectivity":      {Title: "MCP Connectivity", Type: "mcp_connectivity"},
	"model-migration":       {Title: "Model Migration", Type: "model_migration"},
	"plugin-autoupdate":     {Title: "Plugin Update", Type: "plugin_autoupdate"},
	"plugin-installation":   {Title: "Plugin Installation", Type: "plugin_installation"},
	"rate-limit-warning":    {Title: "Rate Limit", Type: "rate_limit_warning"},
	"settings-errors":       {Title: "Settings", Type: "settings_errors"},
	"startup":               {Title: "Startup", Type: "startup"},
	"task-created":          {Title: "Task Created", Type: "task_created"},
	"task-output":           {Title: "Task Output", Type: "task_output"},
	"task-stopped":          {Title: "Task Stopped", Type: "task_stopped"},
	"task-updated":          {Title: "Task Updated", Type: "task_updated"},
	"teammate-shutdown":     {Title: "Teammate", Type: "teammate_shutdown"},
	"update":                {Title: "Update", Type: "update"},
}

func BuildNotificationHookInput(req NotificationRequest) (NotificationHookInput, bool) {
	key := strings.ToLower(strings.TrimSpace(req.Key))
	contract, ok := notificationContracts[key]
	if !ok {
		return NotificationHookInput{}, false
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		return NotificationHookInput{}, false
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = contract.Title
	}
	return NotificationHookInput{
		HookEventName:    "Notification",
		SessionID:        strings.TrimSpace(req.SessionID),
		RunID:            strings.TrimSpace(req.RunID),
		Channel:          strings.TrimSpace(req.Channel),
		Message:          msg,
		Title:            title,
		NotificationType: contract.Type,
	}, true
}

func NotifyHook(ctx context.Context, hook NotificationHook, req NotificationRequest) error {
	if hook == nil {
		return nil
	}
	in, ok := BuildNotificationHookInput(req)
	if !ok {
		return nil
	}
	return hook.Notify(ctx, in)
}

type ToolMeta struct {
	ToolName   string         `json:"tool_name,omitempty"`
	Status     string         `json:"status,omitempty"`
	Purpose    string         `json:"purpose,omitempty"`
	Invocation string         `json:"invocation,omitempty"`
	Input      map[string]any `json:"input,omitempty"`
	AgentID    string         `json:"agent_id,omitempty"`
	AgentType  string         `json:"agent_type,omitempty"`
	AgentKind  string         `json:"agent_kind,omitempty"`
	Category   string         `json:"category,omitempty"`
	SkillName  string         `json:"skill_name,omitempty"`
	SkillPath  string         `json:"skill_path,omitempty"`
	// SkillVersion is the version a completed skill_publish produced, so the
	// card's head can name it ("Published skill deploy v3") from the same fact
	// live and after a reload. Zero for every other call and for a publish that
	// did not complete.
	SkillVersion int `json:"skill_version,omitempty"`
	// ResultLines and ResultOffset are the engine-observed extent of a
	// completed paging read (read_file): how many logical content lines the
	// result actually holds and the 0-based file line it starts at. Input
	// records what the caller asked for, whose limit may exceed the page the
	// engine returned (the 200-line ceiling); every surface that shows a line
	// count or a line range derives it from these facts, never from
	// re-counting display rows, so the terminal's line wrapping can never
	// inflate them.
	ResultLines  int `json:"result_lines,omitempty"`
	ResultOffset int `json:"result_offset,omitempty"`
	// PreviewKind marks a step whose result is a previewable artifact rather
	// than text — currently only an image read ("image"), from read_file or an
	// MCP tool. A surface that can show it draws a thumbnail whose pixels it
	// fetches by PreviewPath; a surface that cannot still shows the text body.
	// The facts ride ToolMeta (which is persisted and replayed) so live and
	// replay agree, and they are never base64: PreviewPath is a path under the
	// same root resolution as every file view.
	PreviewKind   string `json:"preview_kind,omitempty"`
	PreviewPath   string `json:"preview_path,omitempty"`
	PreviewMIME   string `json:"preview_mime,omitempty"`
	PreviewWidth  int    `json:"preview_width,omitempty"`
	PreviewHeight int    `json:"preview_height,omitempty"`
	PreviewBytes  int    `json:"preview_bytes,omitempty"`
	PreviewScaled bool   `json:"preview_scaled,omitempty"`
	// StartedAtMs is when a still-executing call began, in Unix milliseconds;
	// zero once the call has settled or when the engine did not observe the
	// start. Every surface derives "running for N seconds" from it.
	StartedAtMs int64 `json:"started_at_ms,omitempty"`
	// SubagentCall is the structured card facts of a subagent_* call, derived
	// once from the call's input and result so the terminal and the web draw
	// the same card from the same facts.
	SubagentCall *event.SubagentCall `json:"subagent_call,omitempty"`
	// DenyFeedback is the user's own words when they refused this call, for
	// the card that shows the refusal; empty for every other call.
	DenyFeedback string `json:"deny_feedback,omitempty"`
	// PlanOnly marks an exit_plan_mode approved as "keep the plan only": the
	// plan is the deliverable and must not be carried out.
	PlanOnly bool `json:"plan_only,omitempty"`
	// Deliverables is what a present_files call registered: the files the user
	// receives from this conversation. The turn's "deliverables" group reads
	// these rows (the call's own card is its head alone and lists nothing),
	// and the row list is the only criterion — a step recorded before the
	// tool reported them carries none, so an old session keeps the card it
	// always had. Absent on every other call.
	Deliverables []Deliverable `json:"deliverables,omitempty"`
}

// RunningFor reports how long an executing call has been running as of now,
// and false when the meta carries no start time.
func (m ToolMeta) RunningFor(now time.Time) (time.Duration, bool) {
	if m.Status != "running" || m.StartedAtMs <= 0 {
		return 0, false
	}
	d := now.Sub(time.UnixMilli(m.StartedAtMs))
	if d < 0 {
		d = 0
	}
	return d, true
}

type NotificationHookInput struct {
	HookEventName    string `json:"hook_event_name"`
	SessionID        string `json:"session_id,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	Channel          string `json:"channel,omitempty"`
	Message          string `json:"message"`
	Title            string `json:"title,omitempty"`
	NotificationType string `json:"notification_type"`
	ToolName         string `json:"tool_name,omitempty"`
	ToolUseID        string `json:"tool_use_id,omitempty"`
	// Facts is the call's versioned structured card facts (CardFacts JSON),
	// riding beside the prose Message (plan 521C). A hook that wants the card
	// as data reads this; every older consumer keeps reading the message. The
	// keyed notifications (BuildNotificationHookInput) never set it, so their
	// JSON — an external contract — stays byte-for-byte what it was.
	Facts json.RawMessage `json:"facts,omitempty"`
}

type RenderedNotification struct {
	Input          NotificationHookInput
	DisplayBody    string
	ToolMeta       ToolMeta
	TranscriptRole string
	// Facts is the same facts document the input carries, for a surface that
	// renders the card body itself from the rendered notification.
	Facts json.RawMessage
}

// StepCardViews is the facts-first card renderer a surface consumes through
// its process environment (plan 521C, R7): the interface the surfaces here
// define, an implementation the cardview package provides, and the
// composition root injects. A surface without one — a test, or a wiring that
// predates the injection — renders through the legacy producers below and
// reads no facts.
type StepCardViews interface {
	// ToolStepNotification renders one tool step's user notification: the
	// same visibility gates, title, type and transcript role
	// BuildRenderedToolStepNotification applies, with the call's facts carried
	// on the result and its input.
	ToolStepNotification(sessionID, runID, channel string, evt StepEvent) (RenderedNotification, bool)
	// StepBody renders a settled step's display body from the facts document
	// it names. It is the facts-first form of FormatToolStepResult: what the
	// facts vouch for renders from the facts, and what their bounded contract
	// cannot carry renders from the step event's own formatter, so a step
	// whose display part was never stored still draws its card instead of its
	// raw model-facing output.
	StepBody(factsJSON json.RawMessage, evt StepEvent, maxBytes int) string
}

type NotificationHook interface {
	Notify(ctx context.Context, in NotificationHookInput) error
}

type FuncNotificationHook func(ctx context.Context, in NotificationHookInput) error

func (f FuncNotificationHook) Notify(ctx context.Context, in NotificationHookInput) error {
	if f == nil {
		return nil
	}
	return f(ctx, in)
}
