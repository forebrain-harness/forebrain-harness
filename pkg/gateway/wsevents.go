package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// newTurnErrorDetail classifies a failed turn for the surfaces that write their
// own wording. It returns nil when the provider layer cannot classify the
// failure, which is exactly when the runtime's English sentence is all there is
// to show.
func newTurnErrorDetail(err error) *event.TurnErrorDetail {
	explanation, ok := llm.Explain(err)
	if !ok {
		return nil
	}
	detail := &event.TurnErrorDetail{
		Code:            string(explanation.Code),
		Status:          explanation.Status,
		Plan:            explanation.Plan,
		ProviderMessage: explanation.ProviderMessage,
	}
	if !explanation.ResetAt.IsZero() {
		detail.ResetAt = explanation.ResetAt.UTC().Format(time.RFC3339)
	}
	if explanation.RetryAfter > 0 {
		detail.RetryAfterSeconds = int(explanation.RetryAfter.Round(time.Second) / time.Second)
	}
	return detail
}

// turnErrorDetail recovers the detail a run_error message carries in its data
// field, so the canonical event stream says the same thing the legacy message
// does. Only newTurnErrorDetail puts anything there.
func turnErrorDetail(data any) *event.TurnErrorDetail {
	detail, _ := data.(*event.TurnErrorDetail)
	return detail
}

func canonicalRunEventsFromWS(m wsServerMsg) []event.RunEvent {
	op := strings.TrimSpace(strings.ToLower(m.Op))
	if op == "" || op == "run_event" {
		return nil
	}
	// A live-state op is answered by the socket, never written to the session's
	// log: it describes a startup that is happening right now, and a resumed
	// session must not replay a "connecting" line that finished hours ago. This
	// check is an explicit statement of a guarantee the whitelist below already
	// provides, so a future op added to both places is a deliberate decision
	// rather than an accident.
	if _, live := wsOutboundOps[op]; live {
		return nil
	}

	typeName := ""
	var payload any
	switch op {
	case "run_started":
		typeName = event.RunEventTurnStarted
		payload = event.TurnStartedPayload{}
	case "run_completed":
		// The answer is not carried: the run's words live in the transcript,
		// written as each block ends, so the durable completion record says only
		// that the turn ended. The legacy op the socket itself receives keeps
		// its own Text — that frame is not stored.
		typeName = event.RunEventTurnCompleted
		payload = event.TurnCompletedPayload{
			ElapsedMS:    int64Field(m.Data, "elapsed_ms"),
			RunPlanFacts: m.RunPlanFacts,
			RunArtifacts: m.RunArtifacts,
		}
	case "run_cancelled":
		typeName = event.RunEventTurnCancelled
		payload = event.TurnCancelledPayload{Message: strings.TrimSpace(m.Message), RunPlanFacts: m.RunPlanFacts, RunArtifacts: m.RunArtifacts}
	case "run_error":
		typeName = event.RunEventTurnError
		payload = event.TurnErrorPayload{
			Error:        strings.TrimSpace(m.Error),
			Message:      strings.TrimSpace(m.Message),
			Detail:       turnErrorDetail(m.Data),
			RunPlanFacts: m.RunPlanFacts,
			RunArtifacts: m.RunArtifacts,
		}
	case "requires_action":
		typeName = event.RunEventApprovalReq
		approvalData := anyMap(m.Data)
		payload = event.ApprovalRequestedPayload{
			ActionID:             firstNonEmptyString(stringOr(approvalData["action_id"]), stringOr(approvalData["id"])),
			ActionKind:           firstNonEmptyString(stringOr(approvalData["action_kind"]), stringOr(approvalData["kind"])),
			AgentID:              stringOr(approvalData["agent_id"]),
			SubagentType:         stringOr(approvalData["subagent_type"]),
			ToolStepID:           stringOr(approvalData["tool_step_id"]),
			RequiresAction:       approvalRequiresActionPayload(m.Data),
			Message:              strings.TrimSpace(m.Message),
			PermissionSuggestion: approvalPermissionSuggestionPayload(m.Data),
		}
	case "mode_changed":
		typeName = event.RunEventModeChanged
		if modePayload, ok := modeChangedPayload(m.Data); ok {
			payload = modePayload
		} else {
			payload = m.Data
		}
	case "pending_input_updated":
		typeName = event.RunEventPendingInputUpdated
		if pendingPayload, ok := pendingInputUpdatedPayload(m.Data); ok {
			payload = pendingPayload
		} else {
			payload = m.Data
		}
	case "step":
		if eventType, stepPayload, ok := stepRunEventPayload(m.Data); ok {
			typeName = eventType
			payload = stepPayload
		}
	}
	if typeName == "" {
		return nil
	}

	runID := strings.TrimSpace(m.RunID)
	sessionID := strings.TrimSpace(m.SessionID)
	now := time.Now().UTC()
	baseID := "evt-" + strconvNowNano()
	events := []event.RunEvent{
		event.NewRunEvent(baseID, runID, sessionID, typeName, payload, now),
	}
	if diffPayload, ok := turn.ExtractTurnDiffPayload(payload); ok {
		events = append(events, event.NewRunEvent(baseID+"-diff", runID, sessionID, event.DiffEventTurnUpdated, diffPayload, now))
	}
	return events
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

func stringOr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	default:
		return ""
	}
}

func int64Field(v any, key string) int64 {
	asMap, ok := v.(map[string]any)
	if !ok {
		return 0
	}
	switch raw := asMap[key].(type) {
	case int:
		return int64(raw)
	case int32:
		return int64(raw)
	case int64:
		return raw
	case float32:
		return int64(raw)
	case float64:
		return int64(raw)
	default:
		return 0
	}
}

func approvalRequiresActionPayload(v any) any {
	asMap, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := make(map[string]any, len(asMap))
	for k, val := range asMap {
		if strings.EqualFold(strings.TrimSpace(k), "permission_suggestion") {
			continue
		}
		out[k] = val
	}
	return out
}

func approvalPermissionSuggestionPayload(v any) *event.PermissionSuggestionPayload {
	asMap, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	raw, ok := asMap["permission_suggestion"]
	if !ok {
		return nil
	}
	suggMap, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := &event.PermissionSuggestionPayload{
		PermissionToolName:   strings.TrimSpace(stringOr(suggMap["permission_tool_name"])),
		PermissionInput:      strings.TrimSpace(stringOr(suggMap["permission_input"])),
		ExactRuleContent:     strings.TrimSpace(stringOr(suggMap["exact_rule_content"])),
		PrefixRuleContent:    strings.TrimSpace(stringOr(suggMap["prefix_rule_content"])),
		SuggestedDestination: safety.PermissionDestination(strings.TrimSpace(stringOr(suggMap["suggested_destination"]))),
		PermissionMode:       safety.PermissionMode(strings.TrimSpace(stringOr(suggMap["permission_mode"]))),
		PermissionReason:     strings.TrimSpace(stringOr(suggMap["permission_reason"])),
		BypassSandbox:        boolField(suggMap, "bypass_sandbox"),
		OneShotOnly:          boolField(suggMap, "one_shot_only"),
	}
	if decisions, ok := suggMap["available_decisions"].([]any); ok {
		out.AvailableDecisions = append([]any(nil), decisions...)
	}
	if rawAmendment, ok := suggMap["proposed_execpolicy_amendment"]; ok {
		if encoded, err := json.Marshal(rawAmendment); err == nil {
			_ = json.Unmarshal(encoded, &out.ProposedExecPolicyAmendment)
		}
	}
	switch rawOpts := suggMap["destination_options"].(type) {
	case []any:
		out.DestinationOptions = make([]safety.PermissionDestination, 0, len(rawOpts))
		for _, it := range rawOpts {
			if s := strings.TrimSpace(stringOr(it)); s != "" {
				out.DestinationOptions = append(out.DestinationOptions, safety.PermissionDestination(s))
			}
		}
	case []safety.PermissionDestination:
		out.DestinationOptions = append([]safety.PermissionDestination(nil), rawOpts...)
	}
	if out.PermissionToolName == "" &&
		out.PermissionInput == "" &&
		out.ExactRuleContent == "" &&
		out.PrefixRuleContent == "" &&
		len(out.DestinationOptions) == 0 &&
		out.SuggestedDestination == "" &&
		out.PermissionMode == "" &&
		out.PermissionReason == "" {
		return nil
	}
	return out
}

func float64OrZero(v any) float64 {
	switch raw := v.(type) {
	case float32:
		return float64(raw)
	case float64:
		return raw
	case int:
		return float64(raw)
	case int32:
		return float64(raw)
	case int64:
		return float64(raw)
	default:
		return 0
	}
}

func modeChangedPayload(v any) (event.ModeChangedPayload, bool) {
	asMap, ok := v.(map[string]any)
	if !ok {
		return event.ModeChangedPayload{}, false
	}
	return event.ModeChangedPayload{
		Mode:  strings.TrimSpace(stringOr(asMap["mode"])),
		Phase: strings.TrimSpace(stringOr(asMap["phase"])),
	}, true
}

func pendingInputUpdatedPayload(v any) (event.PendingInputUpdatedPayload, bool) {
	asMap, ok := v.(map[string]any)
	if !ok {
		return event.PendingInputUpdatedPayload{}, false
	}
	return event.PendingInputUpdatedPayload{
		PendingSteers:  stringSliceField(asMap, "pending_steers"),
		RejectedSteers: stringSliceField(asMap, "rejected_steers"),
		QueuedMessages: stringSliceField(asMap, "queued_messages"),
	}, true
}

func stringSliceField(v map[string]any, key string) []string {
	raw, ok := v[key]
	if !ok {
		return nil
	}
	switch list := raw.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s := strings.TrimSpace(stringOr(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func boolField(v map[string]any, key string) bool {
	raw, ok := v[key]
	if !ok {
		return false
	}
	switch b := raw.(type) {
	case bool:
		return b
	case string:
		return strings.EqualFold(strings.TrimSpace(b), "true")
	default:
		return false
	}
}

// cardFactsField reads a card facts document off a wire payload (plan 521A's
// CardFacts) and returns the JSON object the gateway sends under card_facts —
// the parsed object, never the string a double-encoded field would carry. A
// document that is missing, malformed or of an unknown version is no facts at
// all (nil): every caller keeps the legacy fields exactly as they were, which
// is how a surface renders a row written before facts existed.
func cardFactsField(v any) any {
	raw := cardFactsRaw(v)
	if raw == nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if dec.Decode(&out) != nil || out == nil {
		return nil
	}
	return out
}

// cardFactsRaw is cardFactsField's validated JSON text, for the places that
// carry the document verbatim (the event payload's display_facts field): a
// value that is already raw JSON, or an in-memory object re-marshaled. A
// string is a double-encoded document and never facts.
func cardFactsRaw(v any) json.RawMessage {
	var raw []byte
	switch x := v.(type) {
	case nil:
		return nil
	case json.RawMessage:
		raw = x
	case []byte:
		raw = x
	case string:
		return nil
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return nil
		}
		raw = b
	}
	raw = bytes.TrimSpace(raw)
	if _, ok := tool.ParseCardFacts(raw); !ok {
		return nil
	}
	return json.RawMessage(raw)
}

// cardFactsFromStepPayload reads the facts a live step's own data map carries
// under card_facts, one level nested too, as the raw JSON the canonical event
// payload carries under display_facts.
func cardFactsFromStepPayload(top, nested map[string]any) json.RawMessage {
	if facts := cardFactsRaw(top["card_facts"]); facts != nil {
		return facts
	}
	if nested != nil {
		return cardFactsRaw(nested["card_facts"])
	}
	return nil
}

// withCardFacts attaches a call's card facts to a live step payload — the JSON
// object a surface reads under card_facts (plan 521B). A payload the engine
// built no usable facts for is returned as it came, so its legacy fields
// remain the whole card.
func withCardFacts(data map[string]any, facts json.RawMessage) map[string]any {
	if data == nil {
		return nil
	}
	if object := cardFactsField(facts); object != nil {
		data["card_facts"] = object
	}
	return data
}

func stepRunEventPayload(v any) (string, any, bool) {
	asMap, ok := v.(map[string]any)
	if !ok {
		return "", nil, false
	}
	kind := strings.TrimSpace(strings.ToLower(stringOr(asMap["kind"])))
	switch kind {
	case event.RunEventToolStarted:
		nested := parseNestedStepData(stringOr(asMap["data"]))
		return event.RunEventToolStarted, event.ToolCallStartedPayload{
			Kind:         kind,
			StepID:       strings.TrimSpace(stringOr(asMap["step_id"])),
			Description:  strings.TrimSpace(stringOr(asMap["description"])),
			ToolName:     strings.TrimSpace(stringOr(asMap["tool_name"])),
			CurrentQuery: stringOr(asMap["current_query"]),
			Input:        mapFieldWS(asMap, "input"),
			Summary:      strings.TrimSpace(stringOr(asMap["summary"])),
			DisplayFacts: cardFactsFromStepPayload(asMap, nested),
			ToolMeta:     toolCallMetaFromWS(asMap, nested),
		}, true
	case event.RunEventToolOutputDelta:
		nested := parseNestedStepData(stringOr(asMap["data"]))
		text := stringOr(asMap["content"])
		if strings.TrimSpace(text) == "" {
			text = stringOr(asMap["data"])
		}
		meta := toolCallMetaFromWS(asMap, nested)
		return event.RunEventToolOutputDelta, event.ToolCallOutputDeltaPayload{
			StepID:       strings.TrimSpace(stringOr(asMap["step_id"])),
			ToolName:     strings.TrimSpace(stringOr(asMap["tool_name"])),
			Text:         text,
			AgentID:      meta.AgentID,
			Summary:      strings.TrimSpace(stringOr(asMap["summary"])),
			DisplayFacts: cardFactsFromStepPayload(asMap, nested),
			ToolMeta:     meta,
		}, true
	case event.RunEventToolCompleted:
		nested := parseNestedStepData(stringOr(asMap["data"]))
		output := mapFieldWS(asMap, "output")
		if output == nil {
			output = mapFieldWS(nested, "output")
		}
		errorText := strings.TrimSpace(stringOr(asMap["error"]))
		if errorText == "" {
			errorText = strings.TrimSpace(stringOr(nested["error"]))
		}
		errorType := strings.TrimSpace(stringOr(asMap["error_type"]))
		if errorType == "" {
			errorType = strings.TrimSpace(stringOr(nested["error_type"]))
		}
		displayBody := stringOr(asMap["display_body"])
		if strings.TrimSpace(displayBody) == "" {
			displayBody = stringOr(nested["display_body"])
		}
		actionID := strings.TrimSpace(stringOr(asMap["action_id"]))
		if actionID == "" {
			actionID = strings.TrimSpace(stringOr(nested["action_id"]))
		}
		actionKind := strings.TrimSpace(stringOr(asMap["action_kind"]))
		if actionKind == "" {
			actionKind = strings.TrimSpace(stringOr(nested["action_kind"]))
		}
		return event.RunEventToolCompleted, event.ToolCallCompletedPayload{
			Kind:            kind,
			StepID:          strings.TrimSpace(stringOr(asMap["step_id"])),
			Description:     strings.TrimSpace(stringOr(asMap["description"])),
			DurationSeconds: float64OrZero(asMap["duration_seconds"]),
			Data:            stringOr(asMap["data"]),
			ToolName:        strings.TrimSpace(stringOr(asMap["tool_name"])),
			Output:          output,
			Error:           errorText,
			ErrorType:       errorType,
			DisplayBody:     displayBody,
			ActionID:        actionID,
			ActionKind:      actionKind,
			Summary:         strings.TrimSpace(stringOr(asMap["summary"])),
			DisplayFacts:    cardFactsFromStepPayload(asMap, nested),
			ToolMeta:        toolCallMetaFromWS(asMap, nested),
		}, true
	default:
		return "", nil, false
	}
}

func parseNestedStepData(raw string) map[string]any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func toolCallMetaFromWS(top map[string]any, nested map[string]any) event.ToolCallMeta {
	metaMap := mapFieldWS(top, "tool_meta")
	if metaMap == nil {
		metaMap = mapFieldWS(nested, "tool_meta")
	}
	meta := event.ToolCallMeta{}
	if metaMap != nil {
		meta.ToolName = strings.TrimSpace(stringOr(metaMap["tool_name"]))
		meta.Status = strings.TrimSpace(stringOr(metaMap["status"]))
		meta.DenyFeedback = strings.TrimSpace(stringOr(metaMap["deny_feedback"]))
		meta.Purpose = strings.TrimSpace(stringOr(metaMap["purpose"]))
		meta.Invocation = strings.TrimSpace(stringOr(metaMap["invocation"]))
		meta.Input = mapFieldWS(metaMap, "input")
		meta.AgentID = strings.TrimSpace(stringOr(metaMap["agent_id"]))
		meta.AgentType = strings.TrimSpace(stringOr(metaMap["agent_type"]))
		meta.AgentKind = strings.TrimSpace(stringOr(metaMap["agent_kind"]))
		meta.ResultLines = int(float64OrZero(metaMap["result_lines"]))
		meta.ResultOffset = int(float64OrZero(metaMap["result_offset"]))
		// A publish's version reaches the reloaded head through this decode; a
		// missing copy compiles and silently drops the suffix on reload only.
		meta.SkillVersion = int(float64OrZero(metaMap["skill_version"]))
		meta.PreviewKind = strings.TrimSpace(stringOr(metaMap["preview_kind"]))
		meta.PreviewPath = strings.TrimSpace(stringOr(metaMap["preview_path"]))
		meta.PreviewMIME = strings.TrimSpace(stringOr(metaMap["preview_mime"]))
		meta.PreviewWidth = int(float64OrZero(metaMap["preview_width"]))
		meta.PreviewHeight = int(float64OrZero(metaMap["preview_height"]))
		meta.PreviewBytes = int(float64OrZero(metaMap["preview_bytes"]))
		meta.PreviewScaled = boolField(metaMap, "preview_scaled")
		meta.StartedAtMs = int64(float64OrZero(metaMap["started_at_ms"]))
		meta.PlanOnly = boolField(metaMap, "plan_only")
		// The subagent_* card facts (plan 012) ride the same tool_meta; the
		// conversion rebuilds the meta field by field, so they are decoded
		// here rather than dropped — a lost copy leaves the web rendering the
		// call as a generic tool card instead of the subagent card.
		if raw := metaMap["subagent_call"]; raw != nil {
			if encoded, err := json.Marshal(raw); err == nil {
				var call event.SubagentCall
				if json.Unmarshal(encoded, &call) == nil && (call.Verb != "" || len(call.Tasks) > 0) {
					meta.SubagentCall = &call
				}
			}
		}
	}
	if meta.ToolName == "" {
		meta.ToolName = strings.TrimSpace(stringOr(top["tool_name"]))
	}
	if meta.ToolName == "" {
		meta.ToolName = strings.TrimSpace(stringOr(nested["tool_name"]))
	}
	return meta
}

func normalizeWSMap(v any) map[string]any {
	if v == nil {
		return nil
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil
	}
	return out
}

func mapFieldWS(v any, key string) map[string]any {
	base := normalizeWSMap(v)
	if base == nil {
		return nil
	}
	raw, ok := base[key]
	if !ok {
		return nil
	}
	return normalizeWSMap(raw)
}

func strconvNowNano() string {
	return strconv.FormatInt(time.Now().UnixNano(), 10)
}

// runEventBus carries the shared engine's run-event stream to the websocket
// connections watching the session it belongs to.
//
// This is the gateway's half of the wiring the terminal does in one line
// (`runner.Events = <its own surface>`): the terminal serves exactly one
// session, so it can point the runner straight at its renderer, while the
// gateway serves many connections at once and has to route by session. What
// flows through here is everything a subagent produces that no other channel
// carries — the spawn/end lifecycle, and the assistant text, reasoning, token
// usage and provider-executed web search of the agent itself — which is what
// lets the web surface show a subagent's work under that subagent instead of
// dissolving it into the primary conversation.
type runEventBus struct {
	mu    sync.RWMutex
	next  int64
	subs  map[int64]*runEventSubscription
	store *state.RunStore
	// onRunEnded is told about a run's ending the moment it is persisted and
	// before any page is delivered it. The scheduler uses it to settle a
	// fire's record now rather than on its next tick; the hook carries
	// nothing but the event, and the scheduler reads the ending back from
	// the store, so removing the hook changes only how soon settling runs.
	onRunEnded func(event.RunEvent)
	// streams is the gateway's in-memory record of what the runs on this
	// process are producing right now, so a page that arrives mid-turn can be
	// shown the in-flight text and tool output the push-only deltas carried
	// and no log keeps. Nil when the composition root did not build one.
	streams *streamParts
}

func newRunEventBus(stores ...*state.RunStore) *runEventBus {
	var store *state.RunStore
	if len(stores) > 0 {
		store = stores[0]
	}
	return &runEventBus{subs: map[int64]*runEventSubscription{}, store: store}
}

// Publish implements event.Sink. It never blocks on a subscriber: delivery is
// a bounded enqueue, and a slow client reconnects from the durable cursor
// rather than stalling the producer or growing memory without bound.
func (b *runEventBus) Publish(ctx context.Context, evt event.RunEvent) error {
	if b == nil {
		return nil
	}
	session := strings.TrimSpace(evt.SessionID)
	if session == "" {
		// Unattributable to a session, so it cannot be routed to a connection
		// without being shown to every other session's user.
		return nil
	}
	// The in-flight registry is fed every event, push-only or not, so a running
	// tool is forgotten the moment its completion arrives. It is in memory and
	// independent of the store, so it is updated before durability is tried.
	if b.streams != nil {
		b.streams.observe(evt)
	}
	// A stream fragment — the words of an answer or reasoning block, a chunk of
	// a tool's output — is pushed and stored nowhere: the words live in the
	// transcript (written as each block ends) and the tool's output on its
	// completed step. Storing the fragment too would duplicate the durable
	// record and grow the log without bound, so it is delivered as it stands,
	// with no sequence and no event id. onRunEnded is not told either: nothing
	// ended.
	if event.IsPushOnlyStreamEvent(evt.Type) {
		b.deliver(session, evt)
		return nil
	}
	if b.store != nil {
		persisted, err := b.store.AppendSessionEvent(ctx, sessionEventRecord(evt))
		switch {
		case errors.Is(err, state.ErrSessionNotStarted):
			// The conversation has not started: the event is delivered and
			// belongs to no session's history.
		case err != nil:
			return err
		default:
			evt = turn.RunEventFromRecord(persisted)
		}
	}
	if b.onRunEnded != nil {
		b.onRunEnded(evt)
	}
	b.deliver(session, evt)
	return nil
}

// deliver hands one event to every connection watching its session. It never
// blocks on a subscriber: delivery is a bounded enqueue.
func (b *runEventBus) deliver(session string, evt event.RunEvent) {
	if b == nil {
		return
	}
	b.mu.RLock()
	subs := make([]*runEventSubscription, 0, len(b.subs))
	for _, sub := range b.subs {
		subs = append(subs, sub)
	}
	b.mu.RUnlock()
	for _, sub := range subs {
		sub.deliver(session, evt)
	}
}

func sessionEventRecord(evt event.RunEvent) state.SessionEvent {
	return state.SessionEvent{
		ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
		Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
	}
}

// Subscribe registers a connection. The subscription starts bound to no
// session and therefore receives nothing until Bind names one.
func (b *runEventBus) Subscribe(deliver func(event.RunEvent)) *runEventSubscription {
	if b == nil || deliver == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.next++
	sub := &runEventSubscription{bus: b, id: b.next, send: deliver}
	b.subs[sub.id] = sub
	return sub
}

// boundSessions lists the sessions live subscriptions are bound to, the most
// recently bound first. It is how a process that serves one page per window
// answers "which conversation is on screen" without being told (plan 464).
// The subscriptions are snapshotted under the bus lock and read outside it,
// the way deliver does, so no path holds both locks at once.
func (b *runEventBus) boundSessions() []string {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	subs := make([]*runEventSubscription, 0, len(b.subs))
	for _, sub := range b.subs {
		subs = append(subs, sub)
	}
	b.mu.RUnlock()
	type bound struct {
		session string
		at      time.Time
	}
	live := make([]bound, 0, len(subs))
	for _, sub := range subs {
		sub.mu.RLock()
		if sub.sessionID != "" {
			live = append(live, bound{session: sub.sessionID, at: sub.boundAt})
		}
		sub.mu.RUnlock()
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].at.After(live[j].at) })
	out := make([]string, 0, len(live))
	for _, entry := range live {
		if len(out) == 0 || out[len(out)-1] != entry.session {
			out = append(out, entry.session)
		}
	}
	return out
}

type runEventSubscription struct {
	bus  *runEventBus
	id   int64
	send func(event.RunEvent)

	mu        sync.RWMutex
	sessionID string
	// boundAt is when sessionID last changed, which is what orders the
	// bindings: the latest one is the conversation the window is showing
	// (plan 464).
	boundAt  time.Time
	paused   bool
	buffer   []event.RunEvent
	overflow bool
}

const runEventBufferedTailLimit = 4096

// Bind points the subscription at a session. A connection calls it whenever it
// binds or switches sessions, so events for the session the user is no longer
// looking at stop arriving.
func (sub *runEventSubscription) Bind(sessionID string) {
	if sub == nil {
		return
	}
	sub.mu.Lock()
	sub.sessionID = strings.TrimSpace(sessionID)
	sub.boundAt = time.Now()
	sub.mu.Unlock()
}

// Unbind discards an incomplete snapshot tail and stops observation. A failed
// durable snapshot must not fall through into live delivery: doing so would
// present the suffix as if the missing prefix had been restored successfully.
func (sub *runEventSubscription) Unbind() {
	if sub == nil {
		return
	}
	sub.mu.Lock()
	sub.sessionID = ""
	sub.boundAt = time.Time{}
	sub.paused = false
	sub.buffer = nil
	sub.overflow = false
	sub.mu.Unlock()
}

// BindBuffered starts a gap-free snapshot+tail handoff. Publishers retain
// matching events until the caller has written a durable snapshot.
func (sub *runEventSubscription) BindBuffered(sessionID string) {
	if sub == nil {
		return
	}
	sub.mu.Lock()
	sub.sessionID = strings.TrimSpace(sessionID)
	sub.boundAt = time.Now()
	sub.paused = true
	sub.buffer = nil
	sub.overflow = false
	sub.mu.Unlock()
}

// ResumeAfter emits the buffered tail strictly after highWater, then resumes
// direct delivery. Holding the lock through enqueue prevents a concurrent
// publisher from overtaking the tail.
func (sub *runEventSubscription) ResumeAfter(highWater int64) bool {
	if sub == nil {
		return false
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.overflow {
		sub.buffer = nil
		sub.paused = false
		sub.overflow = false
		return false
	}
	sort.SliceStable(sub.buffer, func(i, j int) bool {
		return sub.buffer[i].Sequence < sub.buffer[j].Sequence
	})
	for _, evt := range sub.buffer {
		if evt.Sequence > highWater {
			sub.send(evt)
		}
	}
	sub.buffer = nil
	sub.paused = false
	return true
}

func (sub *runEventSubscription) deliver(sessionID string, evt event.RunEvent) {
	if sub == nil {
		return
	}
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.sessionID == "" || sub.sessionID != strings.TrimSpace(sessionID) {
		return
	}
	if sub.paused {
		if len(sub.buffer) >= runEventBufferedTailLimit {
			sub.overflow = true
			return
		}
		sub.buffer = append(sub.buffer, evt)
		return
	}
	sub.send(evt)
}

func (sub *runEventSubscription) Close() {
	if sub == nil || sub.bus == nil {
		return
	}
	sub.bus.mu.Lock()
	delete(sub.bus.subs, sub.id)
	sub.bus.mu.Unlock()
}

// wsRunEndOps are the operations that end a run; each carries the run's
// checklist facts.
var wsRunEndOps = map[string]bool{
	"run_completed": true,
	"run_cancelled": true,
	"run_error":     true,
}

// runPlanFacts is a run's final checklist state as its end carries it.
func (s *Server) runPlanFacts(ctx context.Context, runID string) event.RunPlanFacts {
	return lastPlanProgressOfRun(ctx, s.RunRT, runID).Facts()
}

// runPlanEventLister is the slice of the run store the plan lookup needs. The
// lookup itself lives in the engine (turn.LastPlanProgressOfRun) so both
// surfaces close a run with the same facts.
type runPlanEventLister = turn.RunPlanEventLister

// lastPlanProgressOfRun folds the run's final checklist update into the
// worked line's two facts. It is the engine's lookup, kept here as the
// gateway's own name for it.
func lastPlanProgressOfRun(ctx context.Context, runs runPlanEventLister, runID string) event.PlanProgress {
	return turn.LastPlanProgressOfRun(ctx, runs, runID)
}

// A tool card's header is worded by the engine (tool.DisplayHeader) — the
// terminal's words, "Read types.go lines 2-101", "Ran ls", "Saved notes" — so the
// web draws the same line the terminal does for the same call. The gateway
// only supplies what the wording needs that a page cannot: the conversation's
// own directory, which is what a path is shown relative to (a file inside the
// project reads relative, one outside it keeps its absolute path).

// sessionDisplayRoot is the directory a session's paths are shown relative to:
// its project root, whether or not the directory still exists (a missing one
// is the page's own notice to give, not a reason to print every path in full).
// A session with no project falls back to the filesystem root, which
// relativises nothing; the empty string would instead mean "this process's
// working directory", which is the gateway's launch directory and means
// nothing here.
func (s *Server) sessionDisplayRoot(ctx context.Context, sessionID string) string {
	root := string(filepath.Separator)
	if s == nil {
		return root
	}
	store := s.Projects
	if store == nil && s.Runner != nil {
		store = s.projectStore()
	}
	if store == nil {
		return root
	}
	project, ok, err := store.ProjectForSession(ctx, strings.TrimSpace(sessionID))
	if err != nil || !ok || strings.TrimSpace(project.Root) == "" {
		return root
	}
	return strings.TrimSpace(project.Root)
}

// toolHeaderFor is one card's header: the tool, what it is doing or did, and
// how long it took when that is known.
func toolHeaderFor(root, toolName, summary, body string, meta tool.ToolMeta, final bool, took time.Duration) string {
	if strings.TrimSpace(meta.ToolName) == "" {
		meta.ToolName = toolName
	}
	title := strings.TrimSpace(toolName)
	if title == "" {
		title = strings.TrimSpace(meta.ToolName)
	}
	return tool.DisplayHeader(tool.DisplayFrame{
		Title:    title,
		Summary:  summary,
		Meta:     meta,
		Final:    final,
		Content:  body,
		Duration: took,
	}, root)
}

// toolHeaderPartsFor is the same header in its four parts, for a surface that
// lays the header out itself (the web draws the duration in its own column and
// words the action in the reader's language).
func toolHeaderPartsFor(root, toolName, summary, body string, meta tool.ToolMeta, final bool, took time.Duration) tool.HeaderParts {
	if strings.TrimSpace(meta.ToolName) == "" {
		meta.ToolName = toolName
	}
	title := strings.TrimSpace(toolName)
	if title == "" {
		title = strings.TrimSpace(meta.ToolName)
	}
	return tool.DisplayHeaderParts(tool.DisplayFrame{
		Title:    title,
		Summary:  summary,
		Meta:     meta,
		Final:    final,
		Content:  body,
		Duration: took,
	}, root)
}

// withStepHeader adds the card's header to a live step's data, in one piece
// and in the four parts a surface that lays the header out itself reads.
func withStepHeader(data map[string]any, header string, parts tool.HeaderParts) map[string]any {
	if data == nil {
		return nil
	}
	if h := strings.TrimSpace(header); h != "" {
		data["header"] = h
	}
	if parts.Action != "" {
		data["header_parts"] = parts
	}
	return data
}

// storedToolRowHeaderParts is the header of one stored tool row, rebuilt from
// what the row kept — its display part and tool meta — so a reloaded card
// reads exactly as the live one did, however old the row is: the joined
// header, its four parts, and the facts the row kept that a card's structured
// data is read back from (the display body and the tool name).
func storedToolRowHeaderParts(root, partsJSON, toolMetaJSON string, took time.Duration) (string, tool.HeaderParts, string, string) {
	display, _ := state.ParseToolDisplayPart(partsJSON)
	meta := storedToolRowMeta(partsJSON, toolMetaJSON)
	if strings.TrimSpace(meta.ToolName) == "" {
		return "", tool.HeaderParts{}, "", ""
	}
	return toolHeaderFor(root, meta.ToolName, display.Summary, display.Body, meta, true, took),
		toolHeaderPartsFor(root, meta.ToolName, display.Summary, display.Body, meta, true, took),
		display.Body, meta.ToolName
}

// storedToolRowMeta is a stored tool row's own meta: the display part's copy
// when it carries one, the row's tool_meta_json otherwise. Its input is what a
// card needs besides its body — the message a peer_send call carried, say.
func storedToolRowMeta(partsJSON, toolMetaJSON string) tool.ToolMeta {
	display, _ := state.ParseToolDisplayPart(partsJSON)
	var meta tool.ToolMeta
	for _, raw := range []string{display.ToolMetaJSON, toolMetaJSON} {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if json.Unmarshal([]byte(raw), &meta) == nil {
			break
		}
	}
	return meta
}

// storedToolRowHeader is storedToolRowHeaderParts' joined header alone.
func storedToolRowHeader(root, partsJSON, toolMetaJSON string, took time.Duration) string {
	header, _, _, _ := storedToolRowHeaderParts(root, partsJSON, toolMetaJSON, took)
	return header
}

// callHeaderEntry is one call's header on an assistant row, as a list entry
// rather than a map key: the web camel-cases response keys deeply, which
// rewrites a call id used as a key ("call_abc" → "callAbc").
type callHeaderEntry struct {
	CallID string           `json:"call_id"`
	Header string           `json:"header"`
	Parts  tool.HeaderParts `json:"parts"`
}

// canceledCallHeaderList is, for an assistant row that issued tool calls, the
// header each call would carry if it never ran ("Canceled go test ./...") —
// what the card of a call with no result of its own reads — as that list,
// keeping the calls in the order the parts name them. The page uses one only
// for a call the transcript never answered.
func canceledCallHeaderList(root func() string, partsJSON string) []callHeaderEntry {
	raw := strings.TrimSpace(partsJSON)
	if raw == "" || !strings.Contains(raw, state.PartTypeToolCalls) {
		return nil
	}
	var parts []struct {
		Type      string `json:"type"`
		ToolCalls []struct {
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if json.Unmarshal([]byte(raw), &parts) != nil {
		return nil
	}
	var out []callHeaderEntry
	for _, part := range parts {
		if part.Type != state.PartTypeToolCalls {
			continue
		}
		for _, call := range part.ToolCalls {
			name := strings.TrimSpace(call.Function.Name)
			if call.ID == "" || name == "" {
				continue
			}
			var input map[string]any
			if args := strings.TrimSpace(call.Function.Arguments); args != "" {
				_ = json.Unmarshal([]byte(args), &input)
			}
			meta := tool.ToolMeta{ToolName: name, Status: "canceled", Input: input}
			out = append(out, callHeaderEntry{
				CallID: call.ID,
				Header: toolHeaderFor(root(), name, "", "", meta, true, 0),
				Parts:  toolHeaderPartsFor(root(), name, "", "", meta, true, 0),
			})
		}
	}
	return out
}

// shellCardFor is a shell card's facts, read back from the very body the card
// shows (the rendered display body, never a re-derivation from the step's
// output — live and reloaded must come from the same text). nil for anything
// that is not a shell card.
func shellCardFor(toolName, body string) *tool.ShellCard {
	if !strings.EqualFold(strings.TrimSpace(toolName), "shell") {
		return nil
	}
	card, ok := tool.ParseShellCard(body)
	if !ok {
		return nil
	}
	return &card
}

// readableAnswerFor is a card's answer for a reader, read back from the body
// the card shows when that body is the tool's answer rather than text a
// renderer shaped (tool.ReadableToolAnswer) — so the page lists the answer's
// fields, or its text, where it would otherwise print the JSON or the
// generic formatter's envelope it arrived in. nil when there is nothing to
// read.
func readableAnswerFor(toolName, body string, input map[string]any) *tool.ReadableAnswer {
	answer, ok := tool.ReadableToolAnswer(toolName, body, input)
	// A roster with nobody in it is still the card: its note is the answer.
	if !ok || (len(answer.Rows) == 0 && len(answer.Peers) == 0 && len(answer.Models) == 0 && answer.Send == nil &&
		strings.TrimSpace(answer.Text) == "" && strings.TrimSpace(answer.Note) == "") {
		return nil
	}
	// The identity block's two characters and tone are this process's own
	// derivation (process.PeerMark), the same one the drawer and the letters
	// use, so one agent wears one block everywhere. A surface never derives
	// them; a roster row and a send's recipient get theirs here.
	for i := range answer.Peers {
		answer.Peers[i].Mark, answer.Peers[i].Tone = process.PeerMark(answer.Peers[i].Name, "")
	}
	if send := answer.Send; send != nil && send.To != "" {
		send.Mark, send.Tone = process.PeerMark(send.To, "")
	}
	return &answer
}

// fileDiffFor is a file tool card's turn diff, read back from the body the
// card shows — nil for anything that is not an edit_file or write_file card.
func fileDiffFor(toolName, body string) *tool.FileDiff {
	name := strings.ToLower(strings.TrimSpace(toolName))
	if name != "edit_file" && name != "write_file" {
		return nil
	}
	diff, ok := tool.ParseFileDiff(body)
	if !ok {
		return nil
	}
	return &diff
}

// toolEventPayloadWithHeader adds the card header to a tool call's event
// payload, so a subagent's cards — read from the event log, live or replayed —
// say what the terminal says, and hands the payload's card facts on as the
// JSON object the surfaces read under card_facts (plan 521B). An event whose
// payload carries no facts — one written before 521A — keeps its legacy
// fields alone. Anything that is not a tool event, or whose payload does not
// parse, is returned as it came.
func toolEventPayloadWithHeader(root, eventType string, payload json.RawMessage) json.RawMessage {
	final := eventType == event.RunEventToolCompleted
	delta := eventType == event.RunEventToolOutputDelta
	if (!final && eventType != event.RunEventToolStarted && !delta) || len(payload) == 0 {
		return payload
	}
	var fields map[string]any
	if json.Unmarshal(payload, &fields) != nil {
		return payload
	}
	// The facts ride the event as display_facts; the gateway's payloads name
	// the same document card_facts, as the one JSON object the engine built.
	// Moved rather than copied: a card's facts can be as large as its whole
	// budget, and two copies on one payload would pay for it twice.
	movedFacts := false
	if facts := cardFactsField(fields["display_facts"]); facts != nil {
		delete(fields, "display_facts")
		fields["card_facts"] = facts
		movedFacts = true
	}
	if delta {
		// A delta draws no header of its own: its text still rides Text and
		// its facts are the running call's identity alone.
		if !movedFacts {
			return payload
		}
		out, err := json.Marshal(fields)
		if err != nil {
			return payload
		}
		return out
	}
	var meta tool.ToolMeta
	if raw, err := json.Marshal(fields["tool_meta"]); err == nil {
		_ = json.Unmarshal(raw, &meta)
	}
	name, _ := fields["tool_name"].(string)
	summary, _ := fields["summary"].(string)
	body, _ := fields["display_body"].(string)
	var took time.Duration
	if seconds, ok := fields["duration_seconds"].(float64); ok && seconds > 0 {
		took = time.Duration(seconds * float64(time.Second))
	}
	header := toolHeaderFor(root, name, summary, body, meta, final, took)
	if strings.TrimSpace(header) == "" && !movedFacts {
		return payload
	}
	if strings.TrimSpace(header) != "" {
		fields["header"] = header
		fields["header_parts"] = toolHeaderPartsFor(root, name, summary, body, meta, final, took)
	}
	if final {
		if card := shellCardFor(name, body); card != nil {
			fields["shell_card"] = card
		}
		if diff := fileDiffFor(name, body); diff != nil {
			fields["file_diff"] = diff
		}
		if answer := readableAnswerFor(name, body, meta.Input); answer != nil {
			fields["readable_answer"] = answer
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return payload
	}
	return out
}

// storedToolCardFacts reads a stored tool row's card facts off its display
// part: the same document the live step carried under card_facts (plan 521B).
// A row written before facts existed — or whose document is malformed or of
// an unknown version — carries none, and the page reads the legacy fields.
func storedToolCardFacts(partsJSON string) json.RawMessage {
	display, _ := state.ParseToolDisplayPart(partsJSON)
	raw := strings.TrimSpace(display.FactsJSON)
	if raw == "" {
		return nil
	}
	if _, ok := tool.ParseCardFacts([]byte(raw)); !ok {
		return nil
	}
	return json.RawMessage(raw)
}
