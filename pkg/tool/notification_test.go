package tool

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
)

func TestBuildNotificationHookInputUsesStableContract(t *testing.T) {
	in, ok := BuildNotificationHookInput(NotificationRequest{
		Key:       "mcp-connectivity",
		Message:   "server disconnected",
		SessionID: "sess",
		RunID:     "run",
		Channel:   "gateway",
	})
	if !ok {
		t.Fatalf("expected notification")
	}
	if in.HookEventName != "Notification" {
		t.Fatalf("hook event=%q want Notification", in.HookEventName)
	}
	if in.NotificationType != "mcp_connectivity" {
		t.Fatalf("type=%q want mcp_connectivity", in.NotificationType)
	}
	if in.Title == "" || in.Message != "server disconnected" {
		t.Fatalf("unexpected input: %+v", in)
	}
}

func TestBuildNotificationHookInputDropsUnknownOrEmptyNotifications(t *testing.T) {
	if _, ok := BuildNotificationHookInput(NotificationRequest{Key: "unknown", Message: "x"}); ok {
		t.Fatalf("unknown key should be dropped")
	}
	if _, ok := BuildNotificationHookInput(NotificationRequest{Key: "startup"}); ok {
		t.Fatalf("empty message should be dropped")
	}
}

// The keyed notifications are an external contract (plan 521C): their JSON
// must stay byte-for-byte what it was when the facts field joined the input —
// the keyed builder never sets facts, and omitempty keeps it out of the wire
// form.
func TestKeyedNotificationJSONStaysVerbatim(t *testing.T) {
	in, ok := BuildNotificationHookInput(NotificationRequest{
		Key:       "rate-limit-warning",
		Message:   "approaching the usage limit",
		SessionID: "sess-1",
		RunID:     "run-1",
		Channel:   "webchat",
	})
	if !ok {
		t.Fatalf("expected notification")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"hook_event_name":"Notification","session_id":"sess-1","run_id":"run-1","channel":"webchat",` +
		`"message":"approaching the usage limit","title":"Rate Limit","notification_type":"rate_limit_warning"}`
	if string(raw) != want {
		t.Fatalf("keyed notification JSON changed:\n got %s\nwant %s", raw, want)
	}
	if in.Facts != nil {
		t.Fatalf("keyed notification must carry no facts, got %s", in.Facts)
	}
}

// A tool step's notification carries its facts beside the prose message, from
// 521A's double write on; a keyed notification carries none.
func TestToolStepNotificationCarriesFacts(t *testing.T) {
	in, ok := BuildToolStepHookInput("s1", "r1", "webchat", StepEvent{
		Kind:     StepKindToolCompleted,
		StepID:   "tool-9",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main", "preview_kind": "file"},
	})
	if !ok {
		t.Fatalf("expected tool step input")
	}
	if len(in.Facts) == 0 {
		t.Fatalf("tool step input must carry facts")
	}
	facts, ok := ParseCardFacts(in.Facts)
	if !ok {
		t.Fatalf("facts do not parse: %s", in.Facts)
	}
	if facts.Tool != "read_file" || facts.Status != "completed" {
		t.Fatalf("unexpected facts identity: %+v", facts)
	}
	rendered, ok := BuildToolStepNotification("s1", "r1", "webchat", StepEvent{
		Kind:     StepKindToolCompleted,
		StepID:   "tool-9",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "/tmp/a.go"},
		Output:   map[string]any{"preview_text": "package main", "preview_kind": "file"},
	})
	if !ok {
		t.Fatalf("expected rendered notification")
	}
	if string(rendered.Facts) != string(rendered.Input.Facts) {
		t.Fatalf("rendered facts and input facts must be the same document")
	}
}

func TestNotifyToolStepHookBuildsNotificationPayload(t *testing.T) {
	var got NotificationHookInput
	hook := FuncNotificationHook(func(ctx context.Context, in NotificationHookInput) error {
		got = in
		return nil
	})
	in, ok := BuildToolStepHookInput("s1", "r1", "webchat", StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Output:   map[string]any{"lines": 2},
	})
	if !ok {
		t.Fatal("expected tool step input")
	}
	if err := hook.Notify(context.Background(), in); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if got.HookEventName != "Notification" || got.NotificationType != "tool_result" {
		t.Fatalf("unexpected hook identity: %+v", got)
	}
	if got.SessionID != "s1" || got.RunID != "r1" || got.Channel != "webchat" {
		t.Fatalf("missing runtime identity: %+v", got)
	}
	if got.ToolName != "read_file" || got.ToolUseID != "tool-1" || len(got.Facts) == 0 {
		t.Fatalf("missing tool payload: %+v", got)
	}
}

func TestNotifyToolStepHookClassifiesErrors(t *testing.T) {
	var got NotificationHookInput
	hook := FuncNotificationHook(func(ctx context.Context, in NotificationHookInput) error {
		got = in
		return nil
	})
	in, ok := BuildToolStepHookInput("", "", "", StepEvent{ToolName: "shell", Error: "permission denied"})
	if !ok {
		t.Fatal("expected tool error input")
	}
	if err := hook.Notify(context.Background(), in); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if got.NotificationType != "tool_error" {
		t.Fatalf("notification_type=%q want tool_error", got.NotificationType)
	}
}

func TestBuildToolStepHookInputRejectsMissingToolName(t *testing.T) {
	if _, ok := BuildToolStepHookInput("s1", "r1", "tui", StepEvent{}); ok {
		t.Fatal("expected empty tool name to be rejected")
	}
}

func TestBuildToolStepHookInputSurfacesRequestPermissions(t *testing.T) {
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "request_permissions",
		Input:    map[string]any{"reason": "inspect external files"},
		Output: map[string]any{
			"scope":           "session",
			"permissions":     map[string]any{"file_system": map[string]any{"entries": []map[string]any{{"path": map[string]any{"type": "path", "path": "/tmp/external"}, "access": "read"}}}},
			"approval_status": "auto_approved",
			"approval_reason": "matched allow rule `request_permissions` (user settings)",
		},
	}
	if !ToolStepUserVisible(evt) {
		t.Fatal("request_permissions lifecycle must be user-visible")
	}
	in, ok := BuildToolStepHookInput("s1", "r1", "tui", evt)
	if !ok {
		t.Fatal("request_permissions must reach notification hooks")
	}
	facts, ok := ParseCardFacts(in.Facts)
	if !ok || facts.Result == nil || facts.Result.Permissions == nil {
		t.Fatalf("hook facts must carry the permission facts: %s", in.Facts)
	}
	if facts.Result.Permissions.Status != "auto_approved" || !strings.Contains(facts.Result.Permissions.Reason, "matched allow rule") {
		t.Fatalf("hook facts lost the approval outcome: %+v", facts.Result.Permissions)
	}
}

func TestBuildToolStepNotificationRequestPermissionsSuppressUIStillVisible(t *testing.T) {
	evt := StepEvent{
		Kind:       StepKindToolCompleted,
		ToolName:   "request_permissions",
		SuppressUI: true,
		Output:     map[string]any{"approval_status": "approved", "approval_reason": "the user approved this request in an approval prompt"},
	}
	if !ToolStepUserVisible(evt) {
		t.Fatal("request_permissions must stay user-visible even when SuppressUI is set")
	}
}

func TestBuildToolStepNotificationCarriesFactsAndRole(t *testing.T) {
	rendered, ok := BuildToolStepNotification("s1", "r1", "webchat", StepEvent{
		Kind:     event.RunEventToolCompleted,
		StepID:   "tool-1",
		ToolName: "read_file",
		Input:    map[string]any{"file_path": "a.go"},
		Output:   map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	})
	if !ok {
		t.Fatal("expected notification")
	}
	if rendered.TranscriptRole != "tool" {
		t.Fatalf("transcript role=%q want tool", rendered.TranscriptRole)
	}
	if len(rendered.Facts) == 0 || rendered.Input.Facts == nil {
		t.Fatal("expected facts on the notification and its input")
	}
	// The prose body is the card renderer's; the policy builder leaves it empty.
	if rendered.DisplayBody != "" || rendered.Input.Message != "" {
		t.Fatalf("the policy builder must not write a body: %#v", rendered)
	}
}

func TestBuildToolStepNotificationSuppressesStartedAndAwaitingApprovalBodies(t *testing.T) {
	if _, ok := BuildToolStepNotification("s1", "r1", "tui", StepEvent{
		Kind:     StepKindToolStarted,
		ToolName: "shell",
		Input:    map[string]any{"command": "git status --porcelain=v1 -b"},
	}); ok {
		t.Fatal("expected started notification body to be suppressed")
	}
	if _, ok := BuildToolStepNotification("s1", "r1", "tui", StepEvent{
		Kind:       StepKindToolCompleted,
		ToolName:   "shell",
		ActionID:   "act-1",
		ActionKind: "shell",
		Input:      map[string]any{"command": "git status --porcelain=v1 -b"},
		Output:     map[string]any{"requires_action": true},
	}); ok {
		t.Fatal("expected awaiting-approval notification body to be suppressed")
	}
	if _, ok := BuildToolStepNotification("s1", "r1", "tui", StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "review",
		Input:    map[string]any{},
		Output: map[string]any{
			"output": "# Review\nbody",
		},
	}); !ok {
		t.Fatal("expected review skill completion notification body to be rendered without suppression override")
	}
}

// A paging read's extent is an engine fact, and the canonical event is the
// only carrier a replaying surface has. Losing it there left a subagent's
// read_file card with no lines range — the call carried no offset/limit to
// derive one from, so the header could not describe the page it returned.
func TestCompletedRunEventCarriesReadFilePagingFacts(t *testing.T) {
	ctx := WithHookAgentID(context.Background(), "subagent-1")
	evt, ok := RunEventFromStep(ctx, "s1", "run-child", "tui", StepEvent{
		Kind: StepKindToolCompleted, StepID: "call-1", ToolName: "read_file",
		Input: map[string]any{"file_path": "pkg/tui/render.go"},
		Output: map[string]any{
			"result_lines": 200,
			"offset":       0,
			"preview_kind": "file",
		},
	})
	if !ok {
		t.Fatal("a completed boundary must project into a run event")
	}
	var payload event.ToolCallCompletedPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("unmarshal completed payload: %v", err)
	}
	if payload.ToolMeta.ResultLines != 200 || payload.ToolMeta.ResultOffset != 0 {
		t.Fatalf("paging facts = (%d, %d), want (200, 0)", payload.ToolMeta.ResultLines, payload.ToolMeta.ResultOffset)
	}
}

func TestShellNotificationUsesShellIdentity(t *testing.T) {
	evt := StepEvent{
		Kind: StepKindToolCompleted, StepID: "step-1", ToolName: "shell",
		Input:  map[string]any{"command": "git status --short"},
		Output: map[string]any{"stdout": "ok\n", "exit_code": 0},
	}
	rendered, ok := BuildToolStepNotification("s", "r", "tui", evt)
	if !ok {
		t.Fatal("expected rendered notification")
	}
	if rendered.Input.ToolName != "shell" || rendered.ToolMeta.ToolName != "shell" {
		t.Fatalf("shell identity changed in notification: %+v", rendered)
	}
}

// A streaming chunk is a boundary of a call that has not finished, and the
// canonical event is the only thing a surface reading this stream has to go on.
// Serializing the chunk alone left the surface to invent the rest, so the
// subagent view painted a finished, nameless card over live output.
func TestOutputDeltaEventReportsTheCallStillRunning(t *testing.T) {
	ctx := WithHookAgentID(context.Background(), "subagent-1")
	evt, ok := RunEventFromStep(ctx, "s1", "run-child", "tui", StepEvent{
		Kind: event.RunEventToolOutputDelta, StepID: "call-1", ToolName: "shell",
		Input:  map[string]any{"command": "node scripts/build-all.mjs"},
		Output: map[string]any{"chunk": "[build-all] tsdown\n"},
	})
	if !ok {
		t.Fatal("a streaming boundary must project into a run event")
	}
	var payload event.ToolCallOutputDeltaPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("unmarshal delta payload: %v", err)
	}
	if payload.ToolMeta.Status != "running" {
		t.Fatalf("delta status = %q, want running", payload.ToolMeta.Status)
	}
	if got := stringFromAny(payload.ToolMeta.Input["command"]); got != "node scripts/build-all.mjs" {
		t.Fatalf("delta lost the command it is running: %q", got)
	}
	if payload.ToolMeta.AgentID != "subagent-1" || payload.AgentID != "subagent-1" {
		t.Fatalf("delta lost its agent: %+v", payload)
	}
}

func TestBuildToolMetaCarriesStartOnlyWhileRunning(t *testing.T) {
	start := time.Now().Add(-90 * time.Second)
	run := BuildToolMeta(StepEvent{Kind: StepKindToolOutputDelta, StepID: "s2", ToolName: "shell", StartedAt: start})
	d, ok := run.RunningFor(time.Now())
	if !ok || d < 89*time.Second {
		t.Fatalf("running meta lacks elapsed: %v %v", d, ok)
	}
	done := BuildToolMeta(StepEvent{Kind: StepKindToolCompleted, StepID: "s2", ToolName: "shell", StartedAt: start})
	if done.StartedAtMs != 0 {
		t.Fatalf("settled meta still carries a start: %d", done.StartedAtMs)
	}
}

// TestRunEventFromStepCarriesTheRunningStart pins that the canonical event —
// what the web, a subagent's view and a reload read — carries the start as
// well, not only the TUI's direct step hook.
func TestRunEventFromStepCarriesTheRunningStart(t *testing.T) {
	start := time.Now().Add(-30 * time.Second)
	evt, ok := RunEventFromStep(context.Background(), "sess", "run", "tui", StepEvent{
		Kind: StepKindToolStarted, StepID: "s3", ToolName: "shell",
		Input: map[string]any{"command": "sleep 60"}, StartedAt: start,
	})
	if !ok {
		t.Fatal("started step produced no run event")
	}
	var payload event.ToolCallStartedPayload
	if err := json.Unmarshal(evt.Payload, &payload); err != nil {
		t.Fatalf("decode started payload: %v", err)
	}
	if payload.ToolMeta.StartedAtMs != start.UnixMilli() {
		t.Fatalf("canonical started_at_ms = %d, want %d", payload.ToolMeta.StartedAtMs, start.UnixMilli())
	}
}

// TestRunEventFromStepCarriesTheSubagentCall pins that the canonical event's
// tool meta carries the same card facts BuildToolMeta derived, so the web and
// a subagent's view draw from the identical derivation the TUI reads.
func TestRunEventFromStepCarriesTheSubagentCall(t *testing.T) {
	result, err := json.Marshal(map[string]any{
		"agent_id": "agent-8", "task_id": "task-8", "run_id": "run-8", "parent_run_id": "parent-1",
		"session_id": "session-1", "worker_session_id": "worker-8", "query_source": "q",
		"status": "running", "started_at": 1700000000, "agent_kind": "typed",
		"agent_type": "general-purpose", "runtime_kind": "typed_subagent",
	})
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	evt := StepEvent{
		Kind:     StepKindToolCompleted,
		StepID:   "call-send-9",
		ToolName: "subagent_send",
		Input:    map[string]any{"title": "Async fix", "task": "the whole prompt", "subagent_type": "general-purpose"},
		Output:   map[string]any{"output": string(result)},
	}
	evtRun, ok := RunEventFromStep(context.Background(), "sess", "run", "tui", evt)
	if !ok {
		t.Fatal("completed subagent_send step produced no run event")
	}
	var payload event.ToolCallCompletedPayload
	if err := json.Unmarshal(evtRun.Payload, &payload); err != nil {
		t.Fatalf("decode completed payload: %v", err)
	}
	want := BuildToolMeta(evt).SubagentCall
	if want == nil {
		t.Fatal("BuildToolMeta derived no subagent call")
	}
	if payload.ToolMeta.SubagentCall == nil {
		t.Fatal("canonical tool meta lost the subagent call")
	}
	if !reflect.DeepEqual(payload.ToolMeta.SubagentCall, want) {
		t.Fatalf("canonical subagent call =\n%+v\nwant the meta's own\n%+v", payload.ToolMeta.SubagentCall, want)
	}
}

// TestSubagentWaitFactsCarryItsLookupTargetAndLimit pins what a wait card's
// facts say while the call is still blocking: the execution a run_id names —
// the card finds the task through it — and the budget the wait answers at, so
// the header can count down to the moment the tool itself enforces.
func TestSubagentWaitFactsCarryItsLookupTargetAndLimit(t *testing.T) {
	cases := []struct {
		name      string
		input     map[string]any
		key       string
		execution string
		limit     int
	}{
		{"task id and its own limit", map[string]any{"task_id": "subagent-1", "timeout_ms": 300000}, "subagent-1", "", 300000},
		{"run id only", map[string]any{"run_id": "exec-1", "timeout_ms": 1000}, "", "exec-1", 1000},
		{"no limit named", map[string]any{"task_id": "subagent-1"}, "subagent-1", "", SubagentWaitDefaultTimeoutMS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			call, ok := SubagentCallFromStep(StepEvent{ToolName: "subagent_wait", Input: tc.input})
			if !ok || call == nil {
				t.Fatal("subagent_wait derived no card facts")
			}
			if call.Verb != "wait" || len(call.Tasks) != 1 {
				t.Fatalf("wait facts = %+v", call)
			}
			task := call.Tasks[0]
			if task.Key != tc.key || task.ExecutionID != tc.execution {
				t.Fatalf("task lookup = key %q execution %q, want %q / %q", task.Key, task.ExecutionID, tc.key, tc.execution)
			}
			if call.WaitTimeoutMS != tc.limit {
				t.Fatalf("wait limit = %d, want %d", call.WaitTimeoutMS, tc.limit)
			}
		})
	}
}

// TestRunEventFromStepCarriesTheDenyFeedback pins that the canonical event —
// what the web, a subagent's view and a reload read — carries the refusal's
// own words. ToolMeta already derives them (plan 135); the projection below
// is the only hop between the two field tables, and dropping the field there
// left every surface reading events drawing the refusal without the sentence
// the user wrote (plan 154).
func TestRunEventFromStepCarriesTheDenyFeedback(t *testing.T) {
	evtRun, ok := RunEventFromStep(context.Background(), "sess", "run", "webchat",
		DeniedToolStep("call-1", "shell", map[string]any{"command": "rm -rf x"}, "改成移到 trash/"))
	if !ok {
		t.Fatal("denied step produced no run event")
	}
	var payload event.ToolCallCompletedPayload
	if err := json.Unmarshal(evtRun.Payload, &payload); err != nil {
		t.Fatalf("decode completed payload: %v", err)
	}
	if payload.ToolMeta.DenyFeedback != "改成移到 trash/" {
		t.Fatalf("canonical deny_feedback = %q, want the refusal's own words", payload.ToolMeta.DenyFeedback)
	}
}
