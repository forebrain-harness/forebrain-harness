package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestCompleteSurfaceToolApprovalDecisionAppliesPermissionUpdate(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}

	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		Runner:    runner,
	}.session()
	decision := turn.ToolApprovalDecision{
		Approved: true,
		Update: &safety.PermissionUpdate{
			Type:        safety.UpdateAddRules,
			Destination: safety.DestinationLocalSettings,
			Behavior:    safety.BehaviorAllow,
			Rules: []safety.PermissionRuleValue{{
				ToolName:      "Bash",
				CommandPrefix: []string{"go", "test"},
				BypassSandbox: true,
			}},
		},
	}
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, decision); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision error: %v", err)
	}

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionApproved {
		t.Fatalf("expected approved action, got %s", got.Status)
	}
	if d := runner.EvaluatePermission("Bash", "go test ./..."); d.Behavior != safety.BehaviorAllow || d.Matched == nil || d.BypassSandbox {
		t.Fatalf("expected current runner to trust the approved command without widening it, got %+v", d)
	}
	if d := runner.EvaluatePermission("Bash", "npm run test"); d.Matched != nil || d.BypassSandbox {
		t.Fatalf("approval widened to a different command: %+v", d)
	}
	if d := runner.EvaluatePermission("Bash", "git status"); d.Matched != nil {
		t.Fatalf("unrelated command unexpectedly matched the persisted rule: %+v", d)
	}

	// Persisted approvals live under the active agent's workspace root, so one
	// primary agent's grants are never evaluated for another.
	if _, err := os.Stat(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")); err != nil {
		t.Fatalf("expected persisted local settings file: %v", err)
	}
}

func TestAttachRunWaitForRequiresActionPersistsWait(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "sid", "sid"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "sid", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	snapshot := []llm.Message{
		llm.UserMessage(llm.Text("review request")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")},
			llm.ToolCall{
				ID:       "call-1",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
			},
			llm.ToolCall{
				ID:       "call-2",
				Type:     llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git diff --stat"}`},
			},
		),
	}
	rae := &tool.RequiresActionError{
		ActionID:              "act-1",
		ToolName:              "shell",
		ToolInput:             map[string]any{"command": "git status --porcelain=v1 -b"},
		OriginatingToolCallID: "call-1",
		SessionSnapshot:       snapshot,
	}

	// The wait references a real action row, as the foreign key requires.
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','sid','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	cs.attachRunWaitForRequiresAction(run.ID, "sid", "tui", "review request", rae, time.Now())
	// The slot is per conversation now, so the approval is asked of the
	// conversation that raised it (plan 469).
	p := cs.pendingApprovalFor("sid")
	if p == nil {
		t.Fatal("expected pending approval")
	}
	if p.ToolStepID != "call-1" {
		t.Fatalf("pending tool step ID = %q, want explicit originating call-1", p.ToolStepID)
	}
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w == nil || w.ActionID != "act-1" || w.ToolName != "shell" {
		t.Fatalf("wait = %+v, want act-1/shell", w)
	}
	if len(w.SessionSnapshot) != len(snapshot) || w.SessionSnapshot[1].TextContent() != "checking status" {
		t.Fatalf("expected wait snapshot persisted, got %+v", w.SessionSnapshot)
	}
}

// TestRequiresActionErrorFromOutcomeCarriesApprovalFields guards a regression
// where the approval overlay showed "Command: null" and offered only the
// cancel option for every gate reached through Core.Submit (originally
// reported from a subagent's own alt-screen view, but the bug was not
// subagent-specific: the reconstruction below runs for every approval gate
// the interactive TUI hits). Submit reports a gate as a TurnOutcome with two
// separate pieces - Resume (bare execution state) and Approval (the
// surface-facing request, carrying the real tool input JSON, AgentID and
// SubagentType) - and rebuilding the error from Resume alone drops the
// latter. json.Marshal(nil) succeeds and returns the literal text "null"
// rather than erroring, so the dropped ToolInput silently became the string
// "null" instead of failing loudly.
func TestRequiresActionErrorFromOutcomeCarriesApprovalFields(t *testing.T) {
	outcome := turn.TurnOutcome{
		RunID:  "run-1",
		Status: turn.TurnWaitingApproval,
		Resume: &turn.ApprovalResumeState{
			ActionID: "act-1",
			ToolName: "shell",
		},
		Approval: &turn.ToolApprovalRequest{
			ActionKind:    "shell",
			ToolInputJSON: `{"command":"echo hi"}`,
			AgentID:       "agent-42",
			SubagentType:  "reviewer",
		},
	}
	rae := requiresActionErrorFromOutcome(outcome)
	if rae == nil {
		t.Fatal("expected a non-nil RequiresActionError")
	}
	if rae.AgentID != "agent-42" || rae.SubagentType != "reviewer" || rae.ActionKind != "shell" {
		t.Fatalf("rae = %+v, want AgentID/SubagentType/ActionKind carried from outcome.Approval", rae)
	}
	if rae.RunID != "run-1" {
		t.Fatalf("rae.RunID = %q, want the top-level outcome.RunID when Approval carries no RunID of its own", rae.RunID)
	}
	b, err := json.Marshal(rae.ToolInput)
	if err != nil {
		t.Fatalf("json.Marshal(rae.ToolInput) error: %v", err)
	}
	if got := string(b); got != `{"command":"echo hi"}` {
		t.Fatalf("marshaled tool input = %q, want the original command JSON (not \"null\")", got)
	}
}

// A gate raised inside a subagent's own tool call is tagged by run.Run with
// that subagent's own run ID (tagRAEWithRunID only fills an empty field, and
// the subagent's inner run.Run call fills it first), which
// process.run_executor's waitingError carries into Approval.RunID. The
// reconstructed error must prefer that over the top-level outcome.RunID, or
// resumeAgentContext has no way to find its way back to the subagent's live
// registry entry and its WorkerSessionID (see
// TestResumeContextForSubagentApprovalUsesTheSubagentsWorkerSession).
func TestRequiresActionErrorFromOutcomePrefersTheSubagentsOwnRunID(t *testing.T) {
	outcome := turn.TurnOutcome{
		RunID:  "top-level-run",
		Status: turn.TurnWaitingApproval,
		Resume: &turn.ApprovalResumeState{
			ActionID: "act-1",
			ToolName: "write_file",
		},
		Approval: &turn.ToolApprovalRequest{
			RunID:        "subagent-run-1",
			ActionKind:   "write_file",
			AgentID:      "agent-42",
			SubagentType: "general-purpose",
		},
	}
	rae := requiresActionErrorFromOutcome(outcome)
	if rae == nil {
		t.Fatal("expected a non-nil RequiresActionError")
	}
	if rae.RunID != "subagent-run-1" {
		t.Fatalf("rae.RunID = %q, want the subagent's own run ID from outcome.Approval.RunID, not the top-level run", rae.RunID)
	}
}

func TestTakePendingApprovalForActionRestoresRunWaitFallback(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	wantSnapshot := []llm.Message{
		llm.UserMessage(llm.Text("review request")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("checking status")}, llm.ToolCall{
			ID:       "call-1",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"git status --porcelain=v1 -b"}`},
		}),
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:           run.ID,
		ActionID:        "act-1",
		ToolName:        "shell",
		ToolInputJSON:   `{"command":"git status --porcelain=v1 -b"}`,
		SessionSnapshot: wantSnapshot,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected fallback pending approval")
	}
	if p.ActionID != "act-1" || p.RunID != run.ID || p.SessionID != "s1" {
		t.Fatalf("unexpected pending approval: %+v", p)
	}
	if len(p.SessionSnapshot) != len(wantSnapshot) || p.SessionSnapshot[1].TextContent() != "checking status" {
		t.Fatalf("expected fallback snapshot, got %+v", p.SessionSnapshot)
	}
}

// A gate raised inside a subagent must resume under that subagent's own
// WorkerSessionID even when the process restarted between the gate firing
// and the user approving it: the in-memory agent.Registry is gone, so this
// exercises the durable path — SubagentRunID persisted into state.Wait's
// source metadata, and agent.GetMerged recovering the WorkerSessionID from
// the on-disk subagent-history ledger startSubagent writes at spawn time
// (long before the subagent could reach an approval gate).
func TestTakePendingApprovalForActionRestoresSubagentSessionAcrossRestart(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "investigate model selector")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	subagentRun, err := runs.CreateSubagentRun(ctx, run.ID, "s1", "investigate")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-1",
		ToolName:      "write_file",
		ToolInputJSON: `{}`,
		AgentID:       "agent-42",
		SubagentType:  "general-purpose",
		SubagentRunID: subagentRun.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	// Simulates what startSubagent already wrote to the durable ledger when
	// this subagent spawned, well before it could reach an approval gate.
	// Deliberately NOT registered in agent.RegistryFor's in-memory index,
	// standing in for a process restart wiping it.
	if err := agent.AppendHistory(cs.stateRoot(), agent.HistoryEntry{
		RunID:           subagentRun.ID,
		WorkerSessionID: "main:s1:agent-1:worker-1",
		Status:          agent.StatusRunning,
	}); err != nil {
		t.Fatalf("AppendHistory error: %v", err)
	}

	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected fallback pending approval")
	}
	if p.SubagentRunID != subagentRun.ID {
		t.Fatalf("p.SubagentRunID = %q, want it restored from the persisted wait", p.SubagentRunID)
	}
	if got := cs.resumeSessionID(p); got != "main:s1:agent-1:worker-1" {
		t.Fatalf("resumeSessionID = %q, want the subagent's own worker session recovered from the durable ledger", got)
	}
}

func TestTakePendingApprovalRestoresClearedContext(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	actions := newTestActions(t, db)
	// The action has to name the conversation whose plan file the fixture
	// wrote, and that conversation needs a session row for the action's
	// foreign key.
	if err := state.NewSessionStore(actions.DB, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	act, err := actions.CreatePending(ctx, "session-1", "exit_plan_mode", map[string]any{"session_id": "session-1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = actions.ApproveWithAnswer(ctx, act.ID, "", `{"clear_context":true}`); err != nil {
		t.Fatal(err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	rn, err := runs.CreateRun(ctx, "s1", "exit plan")
	if err != nil {
		t.Fatal(err)
	}
	if err = runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "exit_plan_mode"}); err != nil {
		t.Fatal(err)
	}
	p := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).takePendingApprovalForAction(act.ID)
	if p == nil || !p.ClearedContext {
		t.Fatalf("pending approval=%+v", p)
	}
}

func TestTakePendingApprovalForActionPrefersExactPendingSnapshotOverLaterRunWait(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "s1", "review request")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-1','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-1",
		ToolName:      "shell",
		ToolInputJSON: `{"command":"git status --short"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction act-1 error: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO fb_actions(id,session_id,kind,status,payload_json,created_at,updated_at) VALUES('act-2','s1','shell','pending','{}',1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      "act-2",
		ToolName:      "shell",
		ToolInputJSON: `{"command":"git diff --stat"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction act-2 error: %v", err)
	}

	wantSnapshot := []llm.Message{llm.AssistantMessage([]llm.ContentPart{llm.Text("snapshot for act-1")})}
	cs := sessionEnv{Home: home, RunSvc: runs}.session()
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        "act-1",
		RunID:           run.ID,
		SessionID:       "s1",
		Channel:         "tui",
		Input:           "review request",
		SessionSnapshot: wantSnapshot,
	})

	p := cs.takePendingApprovalForAction("act-1")
	if p == nil {
		t.Fatal("expected pending approval")
	}
	if p.ActionID != "act-1" || p.RunID != run.ID || p.SessionID != "s1" {
		t.Fatalf("unexpected pending approval identity: %+v", p)
	}
	if len(p.SessionSnapshot) != len(wantSnapshot) || p.SessionSnapshot[0].TextContent() != "snapshot for act-1" {
		t.Fatalf("expected exact pending snapshot to survive, got %+v", p.SessionSnapshot)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesSandboxDenialReason(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "sandbox retry")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "go test ./...", "justification": "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?",
		"sandbox_denial_reason": "listen tcp 127.0.0.1:0: bind: operation not permitted",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"go test ./...","justification":"This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?","sandbox_denial_reason":"listen tcp 127.0.0.1:0: bind: operation not permitted"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	req, err := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	want := "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?"
	if req == nil || req.Reason != want {
		t.Fatalf("approval reason = %#v, want %q", req, want)
	}
	if req.Description != "" {
		t.Fatalf("sandbox retry must not masquerade as a command description: %#v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesShellSuggestions(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "npm run build"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"npm run build"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "Bash" {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.PermissionInput != "npm run build" {
		t.Fatalf("unexpected permission input: %+v", req)
	}
	if req.ExactRuleContent != "npm run build" {
		t.Fatalf("unexpected exact rule: %+v", req)
	}
	if req.PrefixRuleContent != "npm run build:*" {
		t.Fatalf("unexpected prefix rule: %+v", req)
	}
	if len(req.DestinationOptions) == 0 || req.SuggestedDestination != safety.DestinationLocalSettings {
		t.Fatalf("unexpected destination metadata: %+v", req)
	}
}

// The command shape the model emits most often — two clauses that each need
// approval — derives no prefix. Its prompt still has to offer a way to remember
// it, or the same approval is asked for on every call.
func TestBuildSurfaceToolApprovalRequestOffersExactCommandForCompoundCommands(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	command := "gofmt -w internal/a.go && go mod tidy"
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": command})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: act.ID, ToolName: "shell",
		ToolInputJSON: `{"command":"gofmt -w internal/a.go && go mod tidy"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	req, err := (sessionEnv{ActionSvc: actions, RunSvc: runs}.session()).buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil || req == nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v (req %v)", err, req)
	}
	if req.PrefixRuleContent != "" || req.ExactRuleContent != command {
		t.Fatalf("unexpected rule suggestions: %+v", req)
	}
	if len(req.AvailableDecisions) != 3 ||
		req.AvailableDecisions[1].Decision != safety.DecisionAcceptAndRemember {
		t.Fatalf("available decisions = %#v", req.AvailableDecisions)
	}
	if req.SuggestedDestination != safety.DestinationLocalSettings || len(req.DestinationOptions) != 1 {
		t.Fatalf("unexpected destination metadata: %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestUsesFullPrivilegedCommandSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "sudo ls"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"sudo ls"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PrefixRuleContent != "sudo ls:*" {
		t.Fatalf("expected full privileged command amendment, got %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesMCPSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	toolName := "mcp__code_review_graph__get_minimal_context_tool"
	act, err := actions.CreatePending(ctx, "s1", toolName, map[string]any{"repo_root": "/tmp/repo"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      toolName,
		ToolInputJSON: `{"repo_root":"/tmp/repo"}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != toolName {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.ExactRuleContent != "*" || req.PrefixRuleContent != "" {
		t.Fatalf("unexpected mcp rule suggestion: %+v", req)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesRequestPermissionsSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	// The requested path is absolute in the host's own spelling: the
	// normalization keeps what it is given and a volume-less "/tmp/external"
	// is not absolute on Windows.
	external := "/tmp/external"
	if runtime.GOOS == "windows" {
		external = `C:\external`
	}
	payload := map[string]any{"request_permissions": true, "permissions": map[string]any{"file_system": map[string]any{"read": []string{external}}}}
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", payload)
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "request_permissions",
		ToolInputJSON: fmt.Sprintf(`{"request_permissions":true,"permissions":{"file_system":{"read":[%q]}}}`, external),
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "request_permissions" || req.PermissionInput != "request_permissions" {
		t.Fatalf("unexpected permission suggestion: %+v", req)
	}
	if req.RequestedPermissions == nil || req.RequestedPermissions.Scope != safety.GrantScopeTurn || len(req.RequestedPermissions.Permissions.FileSystem.Entries) != 1 {
		t.Fatalf("missing normalized request permissions: %+v", req.RequestedPermissions)
	}
	if req.RequestedPermissions.Permissions.FileSystem.Entries[0].Path.Path != external {
		t.Fatalf("unexpected requested path: %+v", req.RequestedPermissions)
	}
}

func TestBuildSurfaceToolApprovalRequestIncludesGenericToolExactSuggestion(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "custom_tool", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "custom_tool",
		ToolInputJSON: `{}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{ActionSvc: actions, RunSvc: runs}.session()
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if req.PermissionToolName != "custom_tool" {
		t.Fatalf("unexpected permission tool name: %+v", req)
	}
	if req.PermissionInput != "custom_tool" {
		t.Fatalf("unexpected permission input: %+v", req)
	}
	if req.ExactRuleContent != "custom_tool" {
		t.Fatalf("unexpected exact rule: %+v", req)
	}
	if req.PrefixRuleContent != "" {
		t.Fatalf("generic tool should not suggest wildcard prefix: %+v", req)
	}
}

func TestSurfaceApprovalSinkAllowPrefixBuildsUpdateAndAppliesIt(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	runRow, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, runRow.ID, state.Wait{
		RunID:         runRow.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	runner := &run.Runner{Deps: &run.Deps{Home: home}}
	cs := sessionEnv{
		Home:      home,
		ActionSvc: actions,
		RunSvc:    runs,
		Runner:    runner,
	}.session()
	settleAsyncResumesOnCleanup(t, cs)
	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}
	if len(req.AvailableDecisions) != 3 || req.AvailableDecisions[1].Decision != safety.DecisionAcceptWithExecPolicyAmendment ||
		!slices.Equal(req.AvailableDecisions[1].ExecPolicyAmendment, []string{"go", "test"}) {
		t.Fatalf("surface did not receive the service-proposed decisions: %#v", req.AvailableDecisions)
	}

	// The surface builds the persistent-rule decision itself; go through that
	// production path rather than a parallel one, so this test fails if the
	// approval a user grants stops producing the rule it promises.
	decision, err := buildRuleDecisionToDestination(*req, safety.DestinationLocalSettings)
	if err != nil {
		t.Fatalf("buildRuleDecisionToDestination error: %v", err)
	}
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected structured approval with update, got %+v", decision)
	}
	if decision.Update.Type != safety.UpdateAddRules ||
		decision.Update.Destination != safety.DestinationLocalSettings ||
		decision.Update.Behavior != safety.BehaviorAllow {
		t.Fatalf("unexpected permission update: %+v", decision.Update)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].ToolName != "Bash" ||
		decision.Update.Rules[0].RuleContent != "" ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test"}) {
		t.Fatalf("unexpected update rules: %+v", decision.Update.Rules)
	}
	if err := cs.completeSurfaceToolApprovalDecision(ctx, req.ActionID, turn.ToolApprovalDecision{
		Approved: decision.Approved,
		Update:   decision.Update,
	}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision error: %v", err)
	}
	if d := runner.EvaluatePermission("Bash", "go test ./..."); d.Behavior != safety.BehaviorAllow || d.Matched == nil || d.BypassSandbox {
		t.Fatalf("expected approved command to be trusted without widening, got %+v", d)
	}
	if d := runner.EvaluatePermission("Bash", "npm run test"); d.Matched != nil || d.BypassSandbox {
		t.Fatalf("approval widened to a different command: %+v", d)
	}
}

func TestCompleteSurfaceToolApprovalDecisionDeniedContinuesRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{Denied: true}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision deny error: %v", err)
	}
	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionDenied {
		t.Fatalf("expected denied after deny, got %s", got.Status)
	}
	if got.Error != "" {
		t.Fatalf("deny should not record cancel reason: %+v", got)
	}
	requireRunStatus(t, runs, run.ID, state.RunStatusRunning)
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w == nil || w.ActionID != act.ID {
		t.Fatalf("deny must retain the durable wait until continuation reaches a terminal state: %+v", w)
	}
}

func TestCompleteSurfaceToolApprovalDecisionCancelAbortsRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	var controllerCancelled atomic.Bool
	cs.tuiTrack(run.ID, "s1", func() { controllerCancelled.Store(true) })
	if !cs.tuiController().WaitApproval(run.ID) {
		t.Fatal("expected primary controller state to enter approval wait")
	}
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: run.ID, SessionID: "s1"})
	if err := cs.completeSurfaceToolApprovalDecision(ctx, act.ID, turn.ToolApprovalDecision{Cancelled: true}); err != nil {
		t.Fatalf("completeSurfaceToolApprovalDecision cancel error: %v", err)
	}
	if !controllerCancelled.Load() {
		t.Fatal("expected primary controller cancellation callback")
	}
	if _, ok := cs.tuiController().Get(run.ID); ok {
		t.Fatal("primary approval cancellation must remove the controller entry")
	}
	if cs.tuiTurnInputRuntimeFor("s1") != nil {
		t.Fatal("primary approval cancellation must retire the turn input runtime")
	}
	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionCancelled {
		t.Fatalf("expected cancelled after cancel, got %s", got.Status)
	}
	if got.Error != "cancelled" {
		t.Fatalf("expected cancel reason, got %+v", got)
	}
	rn, err := runs.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.Status != state.RunStatusCancelled {
		t.Fatalf("cancel should abort the run, got status %s", rn.Status)
	}
	w, err := runs.GetWaitForRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetWaitForRun error: %v", err)
	}
	if w != nil {
		t.Fatalf("cancel should clear waiting action: %+v", w)
	}
	eventPage, err := runs.ListSessionEvents(ctx, "s1", 0, 0, 20)
	if err != nil {
		t.Fatalf("ListSessionEvents error: %v", err)
	}
	foundCanonicalCancelled := false
	for _, evt := range eventPage.Events {
		if evt.RunID == run.ID && evt.Type == event.RunEventTurnCancelled {
			foundCanonicalCancelled = true
		}
	}
	if !foundCanonicalCancelled {
		t.Fatalf("cancel should publish a canonical turn_cancelled event, got %+v", eventPage.Events)
	}
}

// A cancelled approval gate is where the parked run ends, so it owes the
// closing "Worked for …" line: the dispatch that parked the run suppressed its
// own RunEnded for the resume that now never happens, which left the cancelled
// card as the transcript's last word and the run open in the usage tracker.
func TestApprovalCancelEndsTheParkedRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	rn, err := runs.CreateRun(ctx, "s1", "pending question")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", map[string]any{"session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "user_interaction"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	ended := make(chan RunEndedMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})
	cs.tuiTrack(rn.ID, "s1", func() {})
	if !cs.tuiController().WaitApproval(rn.ID) {
		t.Fatal("expected the controller to enter approval wait")
	}
	startedAt := time.Now().Add(-4 * time.Second)
	cs.setPendingApproval(&chatApprovalResume{ActionID: act.ID, RunID: rn.ID, SessionID: "s1", TurnStartedAt: startedAt})

	if !cs.abortPendingApproval("s1", act.ID) {
		t.Fatal("expected the cancellation to be handled")
	}
	msg := requireUIMessage(t, ended)
	if msg.RunID != rn.ID {
		t.Fatalf("run ended for the wrong run: %q want %q", msg.RunID, rn.ID)
	}
	if msg.WorkedDuration < 4*time.Second {
		t.Fatalf("worked duration should span the parked turn, got %s", msg.WorkedDuration)
	}
}

// Approval recovery replays a decision an earlier process committed: there is
// no pending state and no controller entry, so no turn of this session is being
// closed and no closing line is owed.
func TestApprovalCancelRecoveryEndsNoRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	rn, err := runs.CreateRun(ctx, "s1", "pending question")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "user_interaction", map[string]any{"session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, rn.ID, state.Wait{RunID: rn.ID, ActionID: act.ID, ToolName: "user_interaction"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	ended := make(chan RunEndedMsg, 4)
	cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})

	cs.abortPendingApproval("s1", act.ID)
	select {
	case msg := <-ended:
		t.Fatalf("recovery must not close a run of this session: %+v", msg)
	case <-time.After(250 * time.Millisecond):
	}
}

func TestSubagentApprovalCancelDoesNotCancelForegroundParent(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	parent, err := runs.CreateRun(ctx, "s1", "parent work")
	if err != nil {
		t.Fatalf("CreateRun parent error: %v", err)
	}
	child, err := runs.CreateSubagentRun(ctx, parent.ID, "s1", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	action, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "dangerous", "session_id": "s1", "agent_id": "agent-child", "subagent_type": "explore",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parent.ID, state.Wait{
		RunID: parent.ID, ActionID: action.ID, ToolName: "shell", AgentID: "agent-child", SubagentType: "explore", SubagentRunID: child.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	var parentCancelled, childCancelled atomic.Bool
	ctl := cs.tuiController()
	parentRT := cs.ensureTUITurnInputRuntime("s1")
	parentRT.Enqueue(run.TurnInputModeFollowUp, []llm.ContentPart{llm.Text("keep parent input")})
	ctl.TrackRuntime(parent.ID, "s1", func() { parentCancelled.Store(true) }, parentRT)
	ctl.Track(child.ID, "s1", func() { childCancelled.Store(true) })
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("expected child controller state to enter approval wait")
	}
	cs.setPendingApproval(&chatApprovalResume{
		ActionID: action.ID, RunID: parent.ID, SubagentRunID: child.ID, SessionID: "s1", AgentID: "agent-child", SubagentType: "explore",
	})

	if !cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected subagent approval cancellation to be handled")
	}
	if !childCancelled.Load() {
		t.Fatal("expected the child run to be cancelled")
	}
	if parentCancelled.Load() {
		t.Fatal("subagent approval cancellation must not cancel the foreground parent")
	}
	if parentState, ok := ctl.Get(parent.ID); !ok || parentState.Phase() != run.Running {
		t.Fatalf("foreground parent should remain running, state=%+v ok=%t", parentState, ok)
	}
	if _, ok := ctl.Get(child.ID); ok {
		t.Fatal("subagent approval cancellation must remove the child controller entry")
	}
	if cs.tuiTurnInputRuntimeFor("s1") != parentRT {
		t.Fatal("subagent approval cancellation must preserve the parent turn input runtime")
	}
	queued := parentRT.Snapshot()
	if len(queued) != 1 || queued[0].Mode != run.TurnInputModeFollowUp || llm.TextContent(queued[0].Parts...) != "keep parent input" {
		t.Fatalf("parent queued input changed after child cancellation: %#v", queued)
	}
}

// codingDeliverableSession is one coding project's conversation with the
// deliverable engine wired the way the process wires it: the turn service reads
// its scope, its write ledger and its artifacts from the same stores.
type codingDeliverableSession struct {
	cs       *ChatSession
	sessions *state.SessionStore
	runs     *state.RunStore
	actions  *state.ActionService
	root     string
}

func newCodingDeliverableSession(t *testing.T) *codingDeliverableSession {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	root := t.TempDir()
	projects := state.NewProjectStore(db, "main")
	project, err := projects.Create(ctx, state.CreateProjectInput{
		Name: "demo", Root: root, ProjectType: state.ProjectTypeCoding,
	})
	if err != nil {
		t.Fatalf("Create project error: %v", err)
	}
	sessions := state.NewSessionStore(db, "main")
	if err := sessions.EnsureAt(ctx, "s1", "s1", state.SessionBirth{ProjectID: project.ID}); err != nil {
		t.Fatalf("EnsureAt error: %v", err)
	}
	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs, SessStore: sessions}.session()
	cs.Core = turn.New(
		turn.WithSessionStore(sessions),
		turn.WithRunEventStore(runs),
		turn.WithBatchTasks(nil, sessions, nil),
		turn.WithSessionSource("tui-test"),
	)
	return &codingDeliverableSession{cs: cs, sessions: sessions, runs: runs, actions: actions, root: root}
}

// writeTracked writes one file into the project and records the write in the
// conversation's ledger, the way a file tool does.
func (e *codingDeliverableSession) writeTracked(t *testing.T, runID, rel string) string {
	t.Helper()
	path := filepath.Join(e.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("written by the turn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.sessions.RecordFileChange(context.Background(), state.FileChange{
		SessionID: "s1", RunID: runID, Path: path,
	}); err != nil {
		t.Fatal(err)
	}
	return path
}

// turnCancelledArtifacts reads back the delivered files the run's
// turn_cancelled frame carries.
func (e *codingDeliverableSession) turnCancelledArtifacts(t *testing.T, runID string) event.RunArtifacts {
	t.Helper()
	return e.frameArtifacts(t, runID, event.RunEventTurnCancelled)
}

func (e *codingDeliverableSession) frameArtifacts(t *testing.T, runID, eventType string) event.RunArtifacts {
	t.Helper()
	records, err := e.runs.ListRunEventsOfTypes(context.Background(), runID, eventType)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatalf("run %s has no %s frame", runID, eventType)
	}
	// The terminal payloads embed RunArtifacts, so the files ride the frame at
	// the top level.
	var payload struct {
		Artifacts []event.Artifact `json:"artifacts"`
	}
	if err := json.Unmarshal(records[len(records)-1].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return event.RunArtifacts{Artifacts: payload.Artifacts}
}

func (e *codingDeliverableSession) runArtifacts(t *testing.T, runID string) []state.Artifact {
	t.Helper()
	rows, err := e.sessions.ListArtifactsForRun(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// deliveredRelPaths names the files a frame lists.
func deliveredRelPaths(artifacts event.RunArtifacts) []string {
	out := make([]string, 0, len(artifacts.Artifacts))
	for _, a := range artifacts.Artifacts {
		out = append(out, a.RelPath)
	}
	return out
}

// TestAbortPendingApprovalSettlesWrittenFilesButDeliversNothing pins the
// parked-cancel close: the gated run will never reach a turn end, so the
// surface settles its deliverables into the record — the artifact rows and the
// turn_cancelled event still carry the file the turn wrote. The cancel itself
// delivers nothing (owner 2026-11-23): the run-end that closes the turn says
// the run did not finish its work and carries no rows to draw.
func TestAbortPendingApprovalSettlesWrittenFilesButDeliversNothing(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	run, err := env.runs.CreateRun(ctx, "s1", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	env.writeTracked(t, run.ID, ".worktrees/demo/src/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test", "session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, run.ID, state.Wait{RunID: run.ID, ActionID: action.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	ended := make(chan RunEndedMsg, 4)
	env.cs.PrependUINotify(func(msg any) {
		if m, ok := msg.(RunEndedMsg); ok {
			ended <- m
		}
	})
	env.cs.tuiTrack(run.ID, "s1", func() {})
	if !env.cs.tuiController().WaitApproval(run.ID) {
		t.Fatal("expected the controller to enter approval wait")
	}
	env.cs.setPendingApproval(&chatApprovalResume{ActionID: action.ID, RunID: run.ID, SessionID: "s1"})

	if !env.cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected the cancellation to be handled")
	}
	rows := env.runArtifacts(t, run.ID)
	if len(rows) != 1 || rows[0].Origin != state.ArtifactOriginFallback || rows[0].RelPath != ".worktrees/demo/src/a.go" {
		t.Fatalf("artifacts = %+v, want the parked turn's write as a fallback row", rows)
	}
	if got := deliveredRelPaths(env.turnCancelledArtifacts(t, run.ID)); len(got) != 1 || got[0] != ".worktrees/demo/src/a.go" {
		t.Fatalf("turn_cancelled frame lists %v, want the parked turn's write", got)
	}
	msg := requireUIMessage(t, ended)
	if msg.EndedNormally {
		t.Fatal("a cancelled gate ended the run normally")
	}
	if got := deliveredRelPaths(msg.RunArtifacts); len(got) != 0 {
		t.Fatalf("run-ended frame lists %v, want no delivery from a cancelled turn", got)
	}
}

// TestSubagentApprovalCancelRegistersNoDeliverables pins the guard: a
// subagent's gate belongs to a child inside the still-running parent turn, so
// cancelling it settles nothing. The parent's own turn end still delivers the
// writes — a mid-write snapshot registered here would duplicate them.
func TestSubagentApprovalCancelRegistersNoDeliverables(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	parent, err := env.runs.CreateRun(ctx, "s1", "parent work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	child, err := env.runs.CreateSubagentRun(ctx, parent.ID, "s1", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun error: %v", err)
	}
	env.writeTracked(t, parent.ID, "src/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{
		"command": "dangerous", "session_id": "s1", "agent_id": "agent-child", "subagent_type": "explore",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, parent.ID, state.Wait{
		RunID: parent.ID, ActionID: action.ID, ToolName: "shell",
		AgentID: "agent-child", SubagentType: "explore", SubagentRunID: child.ID,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	env.cs.tuiTrack(parent.ID, "s1", func() {})
	ctl := env.cs.tuiController()
	ctl.Track(child.ID, "s1", func() {})
	if !ctl.WaitApproval(child.ID) {
		t.Fatal("expected child controller state to enter approval wait")
	}
	env.cs.setPendingApproval(&chatApprovalResume{
		ActionID: action.ID, RunID: parent.ID, SubagentRunID: child.ID, SessionID: "s1",
		AgentID: "agent-child", SubagentType: "explore",
	})

	if !env.cs.abortPendingApproval("s1", action.ID) {
		t.Fatal("expected subagent approval cancellation to be handled")
	}
	if rows := env.runArtifacts(t, parent.ID); len(rows) != 0 {
		t.Fatalf("parent run holds %+v, want no settled rows from a child's gate", rows)
	}
	// The parent's own turn end still delivers the write, once, under its run.
	env.cs.Core.CollectRunDeliverables(ctx, "s1", parent.ID)
	rows := env.runArtifacts(t, parent.ID)
	if len(rows) != 1 || rows[0].RelPath != "src/a.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("parent run artifacts = %+v, want the write settled by the parent", rows)
	}
}

// TestRecoveredExpiredApprovalDeliversWrittenFiles pins the fenced-run path: a
// process died holding an approval, the action expired, and the recovery ends
// the run itself — so it settles the deliverables before the error frame that
// lists them.
func TestRecoveredExpiredApprovalDeliversWrittenFiles(t *testing.T) {
	ctx := context.Background()
	env := newCodingDeliverableSession(t)
	run, err := env.runs.CreateRun(ctx, "s1", "work")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	env.writeTracked(t, run.ID, ".worktrees/demo/pkg/a.go")
	action, err := env.actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go build", "session_id": "s1"})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := env.runs.SetWaitingAction(ctx, run.ID, state.Wait{RunID: run.ID, ActionID: action.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}
	if _, err := env.actions.ExpireIfPending(ctx, action.ID, "approval ttl expired"); err != nil {
		t.Fatalf("ExpireIfPending error: %v", err)
	}

	env.cs.recoverResolvedApprovalWaitsOnce("s1")

	rows := env.runArtifacts(t, run.ID)
	if len(rows) != 1 || rows[0].RelPath != ".worktrees/demo/pkg/a.go" || rows[0].Origin != state.ArtifactOriginFallback {
		t.Fatalf("artifacts = %+v, want the fenced run's write as a fallback row", rows)
	}
	if got := deliveredRelPaths(env.frameArtifacts(t, run.ID, event.RunEventTurnError)); len(got) != 1 || got[0] != ".worktrees/demo/pkg/a.go" {
		t.Fatalf("turn_error frame lists %v, want the fenced run's write", got)
	}
}

func TestCancelActiveRunReturnsFalseForAlreadyFinishingController(t *testing.T) {
	cs := sessionEnv{}.session()
	ctl := cs.tuiController()
	ctl.Track("run-1", "s1", func() {})
	if !ctl.Cancel("run-1", context.Canceled) {
		t.Fatal("expected initial controller cancellation")
	}
	if cs.CancelActiveRun() {
		t.Fatal("already-finishing controller entry must not report new cancellation work")
	}
}

func TestApproveCallbackDeniedContinuesRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cb := cs.ApproveCallback()
	if cb == nil {
		t.Fatal("expected approve callback")
	}
	cb(ApprovalSubmit{ActionID: act.ID, Approved: false})

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionDenied {
		t.Fatalf("expected denied after deny, got %s", got.Status)
	}
	requireRunStatus(t, runs, run.ID, state.RunStatusRunning)
}

func TestApproveCallbackCancelAbortsRun(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "shell", map[string]any{"command": "go test ./..."})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "shell",
		ToolInputJSON: `{"command":"go test ./..."}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	cb := cs.ApproveCallback()
	if cb == nil {
		t.Fatal("expected approve callback")
	}
	cb(ApprovalSubmit{ActionID: act.ID, Cancelled: true})

	got, err := actions.Get(ctx, act.ID)
	if err != nil {
		t.Fatalf("Get action error: %v", err)
	}
	if got.Status != state.ActionCancelled {
		t.Fatalf("expected cancelled after cancel, got %s", got.Status)
	}
	rn, err := runs.GetRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("GetRun error: %v", err)
	}
	if rn.Status != state.RunStatusCancelled {
		t.Fatalf("cancel should abort the run, got status %s", rn.Status)
	}
}

// TestBuildSurfaceToolApprovalRequestExitPlanModePlanPath verifies that the
// exit_plan_mode approval request resolves the plan file path from the per-agent
// state root (workspace root), NOT from s.home(). A conversation with no project
// writes its plans to state.PlanDir("", stateRoot) - <stateRoot>/plans - and the
// ownership record there is what the approval request resolves; if it used
// s.home() the overlay would look at a different directory and show "No plan
// found" even though the plan exists.
// seedOwnedPlan writes a plan file where plan mode now writes it — the plans/
// directory of the project the runner belongs to — and records it as the
// conversation's own, which is what approval, review and display resolve.
func seedOwnedPlan(t *testing.T, cs *ChatSession, sid, content string) string {
	t.Helper()
	dir := state.PlanDir(runnerProjectRoot(cs.runner()), cs.stateRoot())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	path := filepath.Join(dir, "001-plan.md")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write plan: %v", err)
	}
	if err := state.RecordPlanOwnership(cs.stateRoot(), sid, path); err != nil {
		t.Fatalf("RecordPlanOwnership: %v", err)
	}
	return path
}

func TestBuildSurfaceToolApprovalRequestExitPlanModePlanPath(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest error: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	runs := &state.RunStore{DB: db}
	run, err := runs.CreateRun(ctx, "s1", "pending tool approval")
	if err != nil {
		t.Fatalf("CreateRun error: %v", err)
	}
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{
		"session_id": "s1",
		"action":     "exit",
	})
	if err != nil {
		t.Fatalf("CreatePending error: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID:         run.ID,
		ActionID:      act.ID,
		ToolName:      "exit_plan_mode",
		ToolInputJSON: `{}`,
	}); err != nil {
		t.Fatalf("SetWaitingAction error: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()

	// The per-agent state root is the active agent's workspace root (<home>/workspace
	// for the main agent), which is DIFFERENT from home itself.
	stateRoot := cs.stateRoot()
	if stateRoot == "" {
		t.Fatalf("expected non-empty state root")
	}
	if stateRoot == home {
		t.Fatalf("state root should differ from home for this test to be meaningful: stateRoot=%q home=%q", stateRoot, home)
	}

	// Write the plan at the location the plan-mode tools actually use, and
	// record it as this conversation's own: ownership, not the newest file in
	// the shared directory, is what approval resolves.
	wantPlan := "# Plan\n1. Do the thing\n2. Verify"
	wantPath := filepath.Join(state.PlanDir("", stateRoot), "001-do-the-thing.md")
	if err := os.MkdirAll(filepath.Dir(wantPath), 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	if err := os.WriteFile(wantPath, []byte(wantPlan+"\n"), 0o600); err != nil {
		t.Fatalf("write plan file: %v", err)
	}
	if err := state.RecordPlanOwnership(stateRoot, "s1", wantPath); err != nil {
		t.Fatalf("RecordPlanOwnership error: %v", err)
	}

	req, err := cs.buildSurfaceToolApprovalRequest(ctx, "s1")
	if err != nil {
		t.Fatalf("buildSurfaceToolApprovalRequest error: %v", err)
	}
	if req == nil {
		t.Fatalf("expected approval request")
	}

	// PlanFilePath must point at the state-root-based path, not the home-based one.
	if req.PlanFilePath != wantPath {
		t.Fatalf("PlanFilePath=%q want %q (stateRoot-based)", req.PlanFilePath, wantPath)
	}
	homePath := filepath.Join(state.PlanDir("", home), filepath.Base(wantPath))
	if req.PlanFilePath == homePath {
		t.Fatalf("PlanFilePath should NOT be the home-based path %q (this is the bug: plan written under stateRoot but read under home)", homePath)
	}

	// The plan file at the resolved path must actually be readable - this is what
	// the approval overlay does to render "Here is the plan".
	got, rerr := os.ReadFile(req.PlanFilePath)
	if rerr != nil {
		t.Fatalf("plan file not readable at resolved PlanFilePath %q: %v", req.PlanFilePath, rerr)
	}
	if strings.TrimSpace(string(got)) != strings.TrimSpace(wantPlan) {
		t.Fatalf("plan content mismatch: got %q want %q", got, wantPlan)
	}
}

func TestComposerBudgetUsesNinetyPercentThreshold(t *testing.T) {
	b := state.CalculateTokenBudget(90_000, "model", llm.Hit{ContextWindow: 100_000, DefaultMaxTokens: 20_000})
	if b.AutoCompactThreshold != 90_000 || !b.ShouldAutoCompact {
		t.Fatalf("budget=%+v", b)
	}
}

func TestResetMemoriesRequiresStoreBeforeClearingFiles(t *testing.T) {
	home := t.TempDir()
	marker := filepath.Join(home, memory.MemoryDirName, "MEMORY.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, []byte("keep"), 0o600))
	session := sessionEnv{Home: home}.session()
	err := session.ResetMemories(context.Background(), true)
	require.ErrorContains(t, err, "memory reset unavailable")
	body, readErr := os.ReadFile(marker)
	require.NoError(t, readErr)
	require.Equal(t, "keep", string(body))
}

// The rule-editing and mode subcommands were removed in favour of the preset
// picker, so anything but explain has to fall through to usage rather than
// quietly doing nothing.
func TestHandlePermissionsSlashRejectsRemovedSubcommands(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home:    home,
		Config:  appcfg.Root{},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	for _, args := range [][]string{
		{"mode", "never", "localSettings"},
		{"allow", "Bash", "go test ./...", "session"},
		{"deny", "Bash", "terraform apply", "projectSettings"},
		{"remove", "deny", "Bash", "terraform apply", "projectSettings"},
		{"audit"},
	} {
		reply, handled := s.HandlePermissionsSlash("s1", "cli", args)
		require.True(t, handled, args)
		require.Contains(t, reply, "/permissions explain <tool> [input]", args)
	}

	snap := s.runner().PermissionSnapshotForSession("s1")
	require.Equal(t, safety.ModeOnRequest, snap.Mode)
	require.Empty(t, snap.Rules[safety.SourceProjectSettings][safety.BehaviorDeny])
	require.Empty(t, snap.Rules[safety.SourceSession][safety.BehaviorAllow])
}

func mustPreset(t *testing.T, id string) safety.ApprovalPreset {
	t.Helper()
	preset, ok := safety.ApprovalPresetByID(id)
	require.True(t, ok, id)
	return preset
}

func TestApplyPermissionPresetSetsSandboxAndApproval(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home: home,
		Config: appcfg.Root{
			SandboxMode: appcfg.SandboxModeWorkspaceWrite,
			LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
				Provider: "openai", Model: "gpt-old",
				APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
			}),
		},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	reply, err := s.ApplyPermissionPreset("s1", safety.PresetFullAccess)
	require.NoError(t, err)
	require.Equal(t, "Full Access for this session: "+mustPreset(t, safety.PresetFullAccess).Description, reply)

	// Both halves belong to s1 alone: the live config every other
	// conversation runs under keeps the configured sandbox.
	require.Equal(t, appcfg.SandboxModeWorkspaceWrite, s.cfg().SandboxMode)
	snap := s.runner().PermissionSnapshotForSession("s1")
	require.Equal(t, safety.ModeNever, snap.Mode)
	require.Equal(t, safety.ModeNever, snap.ApprovalPolicy.Mode)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, safety.ConfigForSnapshot(s.cfg(), snap).SandboxMode)
	_, current := s.PermissionPresets("s1")
	require.Equal(t, safety.PresetFullAccess, current)
	for _, call := range []struct {
		tool  string
		input string
	}{
		{tool: "edit_file", input: "/outside/project.go"},
		{tool: "shell", input: "rm -rf /tmp/build-output"},
	} {
		decision := s.runner().EvaluatePermissionForSession("s1", call.tool, call.input)
		require.Equal(t, safety.BehaviorAllow, decision.Behavior, call)
		require.Equal(t, safety.ReasonYOLO, decision.Reason, call)
		require.True(t, decision.BypassSandbox, call)
	}

	// Another session keeps asking and keeps its sandbox: neither half is
	// applied process-wide.
	other := s.runner().PermissionSnapshotForSession("s2")
	require.Equal(t, safety.ModeOnRequest, other.Mode)
	require.Empty(t, other.SandboxMode)
	_, otherCurrent := s.PermissionPresets("s2")
	require.Equal(t, safety.PresetWorkspaceWrite, otherCurrent)
	decision := s.runner().EvaluatePermissionForSession("s2", "shell", "rm -rf /tmp/build-output")
	require.NotEqual(t, safety.ReasonYOLO, decision.Reason)
	require.False(t, decision.BypassSandbox)

	// Nothing was written to forebrain.yaml.
	_, statErr := os.Stat(filepath.Join(home, "forebrain.yaml"))
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestApplyPermissionPresetRejectsUnknownID(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	_, err := s.ApplyPermissionPreset("s1", "yolo")
	require.ErrorContains(t, err, "unknown preset")
}

// --yolo outranks every session's row, so a pick would be reported as made
// while nothing changed: it is refused, and nothing reaches the permission
// store.
func TestApplyPermissionPresetRefusedUnderYOLO(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	home := t.TempDir()
	s := sessionEnv{Home: home, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	_, err := s.ApplyPermissionPreset("s1", safety.PresetWorkspaceWrite)
	require.ErrorIs(t, err, errYOLOPresetFixed)
	require.Empty(t, s.runner().PermissionSnapshotForSession("s1").SandboxMode)
}

// A preset is never written to forebrain.yaml, so a reload of that file must not
// be able to hand the session's sandbox back to whatever the file still says —
// nor may the preset leak into the config the file is reloaded as.
func TestApplyPermissionPresetSurvivesConfigApply(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"sandbox_mode: workspace-write\n", // the model table is state, not a file section
	), 0o600))

	s := sessionEnv{
		Home: home,
		Config: appcfg.Root{
			SandboxMode: appcfg.SandboxModeWorkspaceWrite,
			LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
				Provider: "openai", Model: "gpt-old",
				APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
			}),
		},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()

	sessionSandbox := func() appcfg.SandboxMode {
		return safety.ConfigForSnapshot(s.cfg(), s.runner().PermissionSnapshotForSession("s1")).SandboxMode
	}
	// The session picks the default preset. This launch project is undecided, so
	// the preset means read-only here — the trust narrowing applies to the
	// session's own pick exactly as it does to the configuration — which is
	// what makes the survival assertions below mean something: the file is
	// about to say full access instead.
	_, err := s.ApplyPermissionPreset("s1", safety.PresetWorkspaceWrite)
	require.NoError(t, err)
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.SandboxModeReadOnly, s.cfg().SandboxMode)
	require.Equal(t, appcfg.SandboxModeReadOnly, sessionSandbox())

	// The file changing under the session does not undo the choice either: an
	// edit made elsewhere reaches the session through the same reload.
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"approval_preset: full_access\n",
	), 0o600))
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.ApprovalPresetFullAccess, s.cfg().ApprovalPreset)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, s.cfg().SandboxMode)
	require.Equal(t, appcfg.SandboxModeReadOnly, sessionSandbox(), "the session's own pick outranks the file's full access")
	decision := s.runner().EvaluatePermissionForSession("s1", "shell", "rm -rf /tmp/build-output")
	require.NotEqual(t, safety.ReasonYOLO, decision.Reason, "the session's own preset outranks the file's full access")

	// Picking another preset is how the choice moves, and it moves both halves.
	_, err = s.ApplyPermissionPreset("s1", safety.PresetFullAccess)
	require.NoError(t, err)
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())
	require.NoError(t, seedConfigFromFile(s))
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())
	_, current := s.PermissionPresets("s1")
	require.Equal(t, safety.PresetFullAccess, current)
}
