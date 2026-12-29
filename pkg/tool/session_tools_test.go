package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

// toolWriteHelperEnv marks the re-executed test binary that plays the "another
// forebrain process" side of the tool-write ledger tests. It keeps TestMain
// from pinning scratch directories, so the helper writes where its parent
// looks (see tool_writes_test.go).
const toolWriteHelperEnv = "FB_TOOLWRITES_HELPER"

// TestMain puts the segmentation dictionary beside the test binary: the memory
// tools search through it, and read it from there as forebrain does.
//
// It also pins the two directories tests could otherwise write to on a real
// install: FOREBRAIN_HOME (an agent session exports the user's own) and the
// tool-write ledger, which lives outside any home on purpose (plan 186). An
// inherited value is overridden, never merely filled in — a suite that ran
// against the ambient home would write into it.
func TestMain(m *testing.M) {
	executable, err := os.Executable()
	if err == nil {
		err = memory.InstallDictionary(filepath.Dir(executable))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "install segmentation dictionary:", err)
		os.Exit(1)
	}
	var scratch []string
	if os.Getenv(toolWriteHelperEnv) == "" {
		for _, name := range []string{"FOREBRAIN_HOME", toolWriteDirEnv} {
			dir, err := os.MkdirTemp("", "forebrain-tool-test-")
			if err != nil {
				fmt.Fprintln(os.Stderr, "create scratch directory:", err)
				os.Exit(1)
			}
			scratch = append(scratch, dir)
			os.Setenv(name, dir)
		}
	}
	code := m.Run()
	for _, dir := range scratch {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

func withSession(ctx context.Context, sid string) context.Context {
	return llm.WithAgentSessionID(ctx, sid)
}

// The working_set_* tools were removed: the model never called them. A session
// tool table must not carry any name in that family.
func TestWorkingSetToolsAreGone(t *testing.T) {
	a, err := agent.New(noopLLM{}, "test", "test")
	if err != nil {
		t.Fatal(err)
	}
	st := NewState(t.TempDir())
	rt := &AgentToolRuntime{Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir()}
	if err := RegisterDefaultTools(a, st, rt); err != nil {
		t.Fatal(err)
	}
	for _, tool := range a.Tools() {
		if strings.HasPrefix(tool.Name(), "working_set_") {
			t.Fatalf("working_set_* tool %q must be gone", tool.Name())
		}
	}
}

func approvedExitPlanState() *State {
	st := &State{}
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "approved-exit", false, nil
	})
	return st
}

func TestEnterPlanModeRaisesRequiresAction(t *testing.T) {
	home := t.TempDir()
	st := &State{}
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		return "act-1", true, nil
	})
	tool, err := newEnterPlanModeTool(st, home)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := withSession(context.Background(), "sid-1")
	_, err = tool.Handle(ctx, `{}`)
	if err == nil {
		t.Fatal("expected RequiresActionError")
	}
	var rae *RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("not RequiresActionError: %T %v", err, err)
	}
	if rae.ActionKind != "enter_plan_mode" {
		t.Fatalf("kind=%q", rae.ActionKind)
	}
}

func TestEnterPlanModeStashesPrePlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-stash"
	// seed pre-state: agent mode
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent}); err != nil {
		t.Fatal(err)
	}
	st := &State{}
	tool, err := newEnterPlanModeTool(st, home)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := WithApprovedActionID(withSession(context.Background(), sid), "approved-x")
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	got, _ := raw.(string)
	if !strings.Contains(got, `"mode":"plan"`) {
		t.Fatalf("payload=%s", got)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModePlan {
		t.Fatalf("mode=%v", final.Mode)
	}
	if final.PrePlanMode != state.ModeAgent {
		t.Fatalf("PrePlanMode=%v", final.PrePlanMode)
	}
	if final.PlanTurnCount != 0 {
		t.Fatalf("turn=%d", final.PlanTurnCount)
	}
	if got := ModeFromContext(st.ContextWithRuntimeSessionMode(withSession(context.Background(), sid))); got != "plan" {
		t.Fatalf("runtime mode=%q want plan", got)
	}
}

func TestEnterPlanModeReturnsPlanFile(t *testing.T) {
	home := t.TempDir()
	sid := "sid-pf"
	st := &State{}
	tool, _ := newEnterPlanModeTool(st, home)
	ctx := WithApprovedActionID(withSession(context.Background(), sid), "ok")
	raw, err := tool.Handle(ctx, `{"reason":"Need to plan implementation steps"}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(raw.(string)), &obj)
	// A fresh episode names no plan file: the model must choose an NNN name in
	// the project's plans/ directory instead of overwriting an existing one.
	pf, _ := obj["plan_file"].(string)
	if pf != "" {
		t.Fatalf("plan_file should be empty when no plan exists, got %q", pf)
	}
	ns, _ := obj["next_steps"].(string)
	if !strings.Contains(ns, "NNN-<slug>.md") {
		t.Fatalf("next_steps should name the NNN-<slug>.md convention: %q", ns)
	}
	if reason, _ := obj["reason"].(string); reason != "Need to plan implementation steps" {
		t.Fatalf("reason = %q", reason)
	}
}

func TestEnterPlanModeStartsAFreshEpisode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-pf-existing"
	// The directory is shared with the improve skill and other conversations,
	// so nothing already in it is this conversation's plan.
	planDir := state.PlanDir("", home)
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "394-someone-else.md"), []byte("# Theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &State{}
	tool, _ := newEnterPlanModeTool(st, home)
	ctx := WithApprovedActionID(withSession(context.Background(), sid), "ok")
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	_ = json.Unmarshal([]byte(raw.(string)), &obj)
	if pf, _ := obj["plan_file"].(string); pf != "" {
		t.Fatalf("a fresh episode must not name a plan file, got %q", pf)
	}
	steps, _ := obj["next_steps"].(string)
	for _, want := range []string{"NNN-<slug>.md", "plans/ + 1", "plans/README.md"} {
		if !strings.Contains(steps, want) {
			t.Fatalf("next_steps missing %q: %q", want, steps)
		}
	}
}

func TestExitPlanModeRestoresPrePlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-restore"
	_ = state.Set(home, sid, state.State{
		Mode:          state.ModePlan,
		Phase:         "plan",
		PrePlanMode:   state.ModeAgent,
		PlanTurnCount: 7,
	})
	st := approvedExitPlanState()
	tool, _ := newExitPlanModeTool(st, home)
	ctx := withSession(context.Background(), sid)
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	got, _ := raw.(string)
	if !strings.Contains(got, `"mode":"agent"`) {
		t.Fatalf("payload=%s", got)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModeAgent {
		t.Fatalf("mode=%v", final.Mode)
	}
	if got := ModeFromContext(st.ContextWithRuntimeSessionMode(withSession(context.Background(), sid))); got != "agent" {
		t.Fatalf("runtime mode=%q want agent", got)
	}
	if string(final.PrePlanMode) != "" {
		t.Fatalf("PrePlanMode not cleared: %v", final.PrePlanMode)
	}
	if final.PlanTurnCount != 0 {
		t.Fatalf("turn count not cleared: %d", final.PlanTurnCount)
	}
}

func TestExitPlanModeOnRequestsToAgent(t *testing.T) {
	home := t.TempDir()
	sid := "sid-default"
	_ = state.Set(home, sid, state.State{
		Mode: state.ModePlan,
		// PrePlanMode left empty
	})
	st := approvedExitPlanState()
	tool, _ := newExitPlanModeTool(st, home)
	ctx := withSession(context.Background(), sid)
	if _, err := tool.Handle(ctx, `{}`); err != nil {
		t.Fatalf("handle: %v", err)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModeAgent {
		t.Fatalf("default restore expected agent, got %v", final.Mode)
	}
}

func TestExitPlanModeSetsHasExitedPlan(t *testing.T) {
	home := t.TempDir()
	sid := "sid-exited-flag"
	_ = state.Set(home, sid, state.State{
		Mode:          state.ModePlan,
		PrePlanMode:   state.ModeAgent,
		PlanTurnCount: 3,
	})
	st := approvedExitPlanState()
	tool, _ := newExitPlanModeTool(st, home)
	ctx := withSession(context.Background(), sid)
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	got, _ := raw.(string)
	if !strings.Contains(got, "Exited plan mode") {
		t.Fatalf("exit payload missing confirmation message: %q", got)
	}
	final, _ := state.Get(home, sid)
	if !final.HasExitedPlan {
		t.Fatalf("HasExitedPlan should be true after exit")
	}
}

func TestEnterPlanModeReentryStartsTheNextEpisode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-reentry"
	// Seed state: previously exited plan mode, with an earlier episode's plan
	// still on disk and still owned.
	_ = state.Set(home, sid, state.State{
		Mode:          state.ModeAgent,
		HasExitedPlan: true,
	})
	planDir := state.PlanDir("", home)
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	earlier := filepath.Join(planDir, "001-earlier.md")
	if err := os.WriteFile(earlier, []byte("# Previous Plan\n\nold content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.RecordPlanOwnership(home, sid, earlier); err != nil {
		t.Fatalf("seed ownership: %v", err)
	}
	st := &State{}
	tool, _ := newEnterPlanModeTool(st, home)
	ctx := WithApprovedActionID(withSession(context.Background(), sid), "ok")
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	got, _ := raw.(string)
	if !strings.Contains(got, "Re-entering plan mode starts a fresh planning episode") {
		t.Fatalf("reentry next_steps missing re-entry guidance: %q", got)
	}
	if !strings.Contains(got, "Read them first if this continues earlier work") {
		t.Fatalf("reentry next_steps should point at the earlier plans: %q", got)
	}
	final, _ := state.Get(home, sid)
	if final.HasExitedPlan {
		t.Fatalf("HasExitedPlan should be cleared on enter")
	}
	// The new episode owns nothing yet: the earlier plan stays on disk, but it
	// is no longer this conversation's set.
	if len(final.PlanFiles) != 0 {
		t.Fatalf("a fresh episode kept the earlier ownership: %v", final.PlanFiles)
	}
}

func TestEnterPlanModeNoReentryWithoutExit(t *testing.T) {
	home := t.TempDir()
	sid := "sid-no-reentry"
	// First entry: HasExitedPlan is false
	st := &State{}
	tool, _ := newEnterPlanModeTool(st, home)
	ctx := WithApprovedActionID(withSession(context.Background(), sid), "ok")
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	got, _ := raw.(string)
	if strings.Contains(got, "Re-entering plan mode") {
		t.Fatalf("first entry should NOT have re-entry guidance: %q", got)
	}
}

func TestExitPlanModeRestoresModeNoPrompts(t *testing.T) {
	home := t.TempDir()
	sid := "sid-rules"
	_ = state.Set(home, sid, state.State{
		Mode:        state.ModePlan,
		PrePlanMode: state.ModeAgent,
	})
	st := approvedExitPlanState()
	tool, _ := newExitPlanModeTool(st, home)
	ctx := withSession(context.Background(), sid)
	raw, err := tool.Handle(ctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	out, _ := raw.(string)
	if !strings.Contains(out, `"mode":"agent"`) {
		t.Fatalf("expected agent mode in output: %s", out)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModeAgent {
		t.Fatalf("mode=%v want agent", final.Mode)
	}
}

// TestExitPlanModeReportsTheConversationsOwnPlan pins ownership at the tool
// layer: after approval the model is told to implement the plan files THIS
// conversation wrote, never a newer file another conversation dropped into the
// same shared plans/ directory.
func TestExitPlanModeReportsTheConversationsOwnPlan(t *testing.T) {
	home := t.TempDir()
	sid := "sid-own"
	_ = state.Set(home, sid, state.State{
		Mode:        state.ModePlan,
		PrePlanMode: state.ModeAgent,
	})
	planDir := state.PlanDir("", home)
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(planDir, "001-mine.md")
	if err := os.WriteFile(mine, []byte("# Mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.RecordPlanOwnership(home, sid, mine); err != nil {
		t.Fatalf("seed own plan: %v", err)
	}
	// Another conversation's plan, in the same directory and written later:
	// must stay invisible.
	theirs := filepath.Join(planDir, "999-theirs.md")
	if err := os.WriteFile(theirs, []byte("# Theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(theirs, future, future); err != nil {
		t.Fatal(err)
	}

	st := approvedExitPlanState()
	tool, _ := newExitPlanModeTool(st, home)
	raw, err := tool.Handle(withSession(context.Background(), sid), `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	out, _ := raw.(string)
	// The tool answers in JSON, where a Windows path doubles its backslashes.
	if !strings.Contains(out, testkit.JSONPath(t, mine)) {
		t.Fatalf("output should name the conversation's own plan %q: %s", mine, out)
	}
	if strings.Contains(out, "999-theirs.md") {
		t.Fatalf("output must not mention another writer's plan: %s", out)
	}
}

func TestExitPlanModeRaisesRequiresActionWithPayload(t *testing.T) {
	home := t.TempDir()
	sid := "sid-need-approval"
	st := &State{}
	var capturedPayload any
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		capturedPayload = payload
		return "act-2", true, nil
	})
	tool, _ := newExitPlanModeTool(st, home)
	ctx := withSession(context.Background(), sid)
	_, err := tool.Handle(ctx, `{"plan_file":"/tmp/plan.md"}`)
	var rae *RequiresActionError
	if err == nil || !errors.As(err, &rae) {
		t.Fatalf("expected RequiresActionError: %v", err)
	}
	if rae.ActionKind != "exit_plan_mode" {
		t.Fatalf("kind=%q", rae.ActionKind)
	}
	m, _ := capturedPayload.(map[string]any)
	if v, ok := m["action"]; !ok || v != "exit" {
		t.Fatalf("payload missing action=exit: %+v", capturedPayload)
	}
	if v, ok := m["session_id"]; !ok || v != "sid-need-approval" {
		t.Fatalf("payload missing session_id: %+v", capturedPayload)
	}
	if v, ok := m["force_tool_approval"]; !ok || v != true {
		t.Fatalf("payload missing forced approval flag: %+v", capturedPayload)
	}
	if v, ok := m["approval_reason"]; !ok || v != "exit_plan_mode_requires_user_approval" {
		t.Fatalf("payload missing approval reason: %+v", capturedPayload)
	}
}

func TestExitPlanModeFailsClosedWithoutApprovalHook(t *testing.T) {
	home := t.TempDir()
	sid := "sid-no-hook"
	if err := state.Set(home, sid, state.State{Mode: state.ModePlan, PrePlanMode: state.ModeAgent}); err != nil {
		t.Fatal(err)
	}
	tool, _ := newExitPlanModeTool(&State{}, home)
	_, err := tool.Handle(withSession(context.Background(), sid), `{}`)
	if err == nil || !strings.Contains(err.Error(), "approval unavailable") {
		t.Fatalf("expected approval-unavailable error, got %v", err)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModePlan {
		t.Fatalf("exit without hook changed mode to %v", final.Mode)
	}
}

func TestExitPlanModeFailsClosedForNoopApprovalHook(t *testing.T) {
	home := t.TempDir()
	sid := "sid-noop-hook"
	if err := state.Set(home, sid, state.State{Mode: state.ModePlan, PrePlanMode: state.ModeAgent}); err != nil {
		t.Fatal(err)
	}
	st := &State{}
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return "", false, nil
	})
	tool, _ := newExitPlanModeTool(st, home)
	_, err := tool.Handle(withSession(context.Background(), sid), `{}`)
	if err == nil || !strings.Contains(err.Error(), "approval unavailable") {
		t.Fatalf("expected approval-unavailable error, got %v", err)
	}
	final, _ := state.Get(home, sid)
	if final.Mode != state.ModePlan {
		t.Fatalf("exit without approval changed mode to %v", final.Mode)
	}
}

func TestEnterPlanModeNoSessionFails(t *testing.T) {
	home := t.TempDir()
	st := &State{}
	tool, _ := newEnterPlanModeTool(st, home)
	if _, err := tool.Handle(context.Background(), `{}`); err == nil {
		t.Fatal("expected error when session not bound")
	}
}

func TestEnterPlanModeDescriptionGuidesThePlanSubagent(t *testing.T) {
	if !strings.Contains(enterPlanModeDescription, "subagent_send(subagent_type=\"plan\")") {
		t.Fatal("enter_plan_mode description must guide the async plan subagent for non-trivial designs")
	}
	if strings.Contains(enterPlanModeDescription, "subagent_run subtype=") || strings.Contains(enterPlanModeDescription, "subagent_run with subtype=") {
		t.Fatalf("enter_plan_mode description must not steer research to blocking subagent_run: %q", enterPlanModeDescription)
	}
}

// The checklist contract is the tool a model reads before deciding whether to
// call it: a description that only covers "finish the list before answering"
// leaves a finished list looking like a closed artifact, and a long session
// then keeps that list frozen while new work arrives (plan 400).
func TestSessionTodoDescriptionCoversCrossRoundLifecycle(t *testing.T) {
	st := NewState()
	tool, err := newSessionTodoTool(st, t.TempDir())
	if err != nil {
		t.Fatalf("newSessionTodoTool: %v", err)
	}
	desc := tool.Description()
	for _, want := range []string{"across rounds", "replace the finished list", "never a reason to stop updating"} {
		if !strings.Contains(desc, want) {
			t.Fatalf("description missing %q:\n%s", want, desc)
		}
	}
}

// Every write carries the whole checklist as content and status rows; the
// stored list and the plan card must reflect all of them, never an empty plan.
func TestSessionTodoSetPersistsRowsAndEmitsPlanUpdate(t *testing.T) {
	stateRoot := t.TempDir()
	st := NewState()
	var got StepEvent
	st.SetStepHook(func(ctx context.Context, evt StepEvent) { got = evt })
	tool, err := newSessionTodoTool(st, stateRoot)
	if err != nil {
		t.Fatalf("newSessionTodoTool: %v", err)
	}
	ctx := llm.WithAgentSessionID(context.Background(), "s1")
	raw := `{"items":[` +
		`{"content":"Read the code","status":"completed"},` +
		`{"content":"Write the fix","status":"in_progress"},` +
		`{"content":"Run tests","status":"pending"}]}`
	outAny, err := tool.Handle(ctx, raw)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	stored, err := state.Load(stateRoot, "s1")
	if err != nil {
		t.Fatalf("state.Load: %v", err)
	}
	if len(stored.Items) != 3 {
		t.Fatalf("stored %d rows, want 3 (%+v)", len(stored.Items), stored.Items)
	}
	for i, want := range []struct {
		content string
		status  state.TodoStatus
	}{
		{"Read the code", state.StatusCompleted},
		{"Write the fix", state.StatusInProgress},
		{"Run tests", state.StatusPending},
	} {
		if stored.Items[i].Content != want.content || stored.Items[i].Status != want.status {
			t.Fatalf("item[%d] = %+v, want content %q status %q", i, stored.Items[i], want.content, want.status)
		}
	}
	if got.PlanUpdate == nil {
		t.Fatal("expected a plan update step")
	}
	if got.PlanUpdate.Total != 3 || got.PlanUpdate.Completed != 1 || len(got.PlanUpdate.Items) != 3 {
		t.Fatalf("plan update lost rows: %+v", got.PlanUpdate)
	}
	if got.PlanUpdate.Items[1].Content != "Write the fix" || got.PlanUpdate.Items[1].Status != "in_progress" {
		t.Fatalf("unexpected plan rows: %+v", got.PlanUpdate.Items)
	}
	var echoed struct {
		Items []struct {
			Content string `json:"content"`
			Status  string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(outAny.(string)), &echoed); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(echoed.Items) != 3 || echoed.Items[0].Content != "Read the code" || echoed.Items[1].Status != "in_progress" {
		t.Fatalf("tool result lost rows: %s", outAny)
	}
}

type sessionToolCallLLM struct {
	calls int
}

func (m *sessionToolCallLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.calls++
	switch m.calls {
	case 1:
		msg := llm.AssistantMessage(nil, llm.ToolCall{
			ID:   "todo-call",
			Type: llm.ToolTypeFunction,
			Function: llm.FunctionCall{
				Name:      "session_todo",
				Arguments: `{"action":"set","items":[{"content":"Review commit","status":"in_progress"}]}`,
			},
		})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	default:
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("done")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
}

func TestRegisterDefaultToolsRegistersSessionToolsWithWorkspaceRootOnlyRuntime(t *testing.T) {
	workspaceRoot := t.TempDir()
	sid := "workspace-root-only"
	st := NewState(workspaceRoot)
	llmClient := &sessionToolCallLLM{}
	a, err := agent.New(llmClient, "test", "test")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	rt := &AgentToolRuntime{WorkspaceRoot: workspaceRoot}
	if err := RegisterDefaultTools(a, st, rt); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}

	ctx := llm.WithAgentSessionID(context.Background(), sid)
	res, err := a.Run(ctx, llm.Text("track progress"))
	if err != nil {
		t.Fatalf("agent run should execute session_todo with workspace-root-only runtime: %v", err)
	}
	if strings.TrimSpace(res.TextContent()) != "done" {
		t.Fatalf("unexpected final text %q", res.TextContent())
	}
	todos, err := state.Load(workspaceRoot, sid)
	if err != nil {
		t.Fatalf("load todos: %v", err)
	}
	if len(todos.Items) != 1 || todos.Items[0].Content != "Review commit" || todos.Items[0].Status != state.StatusInProgress {
		t.Fatalf("session_todo did not persist under workspace root: %+v", todos.Items)
	}
}

// --- office plan mode (plan 148) ------------------------------------------

func registeredToolNames(t *testing.T, rt *AgentToolRuntime) []string {
	t.Helper()
	a, err := agent.New(noopLLM{}, "test", "test")
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	st := NewState(t.TempDir())
	if err := RegisterDefaultTools(a, st, rt); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}
	names := make([]string, 0, len(a.Tools()))
	for _, tl := range a.Tools() {
		names = append(names, tl.Name())
	}
	return names
}

func TestOfficeRuntimeRegistersNoEnterPlanMode(t *testing.T) {
	office := registeredToolNames(t, &AgentToolRuntime{
		Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeOffice,
	})
	if slices.Contains(office, "enter_plan_mode") {
		t.Fatalf("office tool table must not offer enter_plan_mode: %v", office)
	}
	if !slices.Contains(office, "exit_plan_mode") {
		t.Fatalf("office tool table must offer exit_plan_mode: %v", office)
	}

	coding := registeredToolNames(t, &AgentToolRuntime{
		Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding,
	})
	if !slices.Contains(coding, "enter_plan_mode") || !slices.Contains(coding, "exit_plan_mode") {
		t.Fatalf("coding tool table must offer both plan tools: %v", coding)
	}
}

func TestOfficeExitPlanModeRefusedOutsidePlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-office-refuse"
	_ = state.Set(home, sid, state.State{Mode: state.ModeAgent})
	st := &State{}
	rt := &AgentToolRuntime{ProjectType: state.ProjectTypeOffice}
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	ctx := withSession(context.Background(), sid)
	_, err = tool.Handle(ctx, `{}`)
	if err == nil || !strings.Contains(err.Error(), "exit_plan_mode is only available while the user has this conversation in plan mode") {
		t.Fatalf("agent-mode office call must be refused with the guard message, got: %v", err)
	}

	// In plan mode the guard passes; the missing hook is what answers then,
	// which proves the refusal above came from the office guard.
	_ = state.Set(home, sid, state.State{Mode: state.ModePlan, PrePlanMode: state.ModeAgent})
	_, err = tool.Handle(ctx, `{}`)
	if err == nil || !strings.Contains(err.Error(), "approval unavailable") {
		t.Fatalf("plan-mode office call must pass the guard, got: %v", err)
	}
}

// officePlanFile is the one plan file the office fixtures seed, in the shared
// plans/ directory a conversation without a project writes to.
func officePlanFile(home string) string {
	return filepath.Join(state.PlanDir("", home), "001-q3-board-report.md")
}

// officeExitSetup builds the approved-exit fixture without seeding a plan: the
// mode state, a pending exit_plan_mode action already approved with answerJSON,
// a state whose action hook answers with it, and the office runtime that reads
// it back.
func officeExitSetup(t *testing.T, answerJSON string) (*State, *AgentToolRuntime, string, string) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	sid := "sid-office-exit"
	conv := "conv-office-exit"

	db := openToolTestDB(t)
	sess := state.NewSessionStore(db, "main")
	if err := sess.Ensure(ctx, conv, "conversation"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	actions := &state.ActionService{DB: db}
	act, err := actions.CreatePending(ctx, conv, "exit_plan_mode", map[string]any{"action": "exit"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.ApproveWithAnswer(ctx, act.ID, "", answerJSON); err != nil {
		t.Fatalf("ApproveWithAnswer: %v", err)
	}

	st := &State{}
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		return act.ID, false, nil
	})
	rt := &AgentToolRuntime{ProjectType: state.ProjectTypeOffice, Sess: sess, Actions: actions}

	_ = state.Set(home, sid, state.State{Mode: state.ModePlan, Phase: "plan", PrePlanMode: state.ModeAgent})
	return st, rt, home, sid
}

// ownForBoth records one plan file as the conversation's own under both ids the
// fixtures use for the same conversation: the conversation id that
// PlanSessionIDFromContext prefers, and the agent session id it falls back to.
func ownForBoth(t *testing.T, home, sid, path string) {
	t.Helper()
	for _, owner := range []string{"conv-office-exit", sid} {
		if err := state.RecordPlanOwnership(home, owner, path); err != nil {
			t.Fatalf("RecordPlanOwnership(%s): %v", owner, err)
		}
	}
}

// officePlanOnlySetup seeds one plan file, owned by the conversation: the plan
// belongs to the conversation (PlanSessionIDFromContext reads the conversation
// id), not to the agent session id.
func officePlanOnlySetup(t *testing.T, answerJSON string) (*State, *AgentToolRuntime, string, string) {
	t.Helper()
	st, rt, home, sid := officeExitSetup(t, answerJSON)
	officePlan := officePlanFile(home)
	if err := os.MkdirAll(filepath.Dir(officePlan), 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	if err := os.WriteFile(officePlan, []byte("# Q3 Board Report\n\n- [ ] draft the deck\n"), 0o600); err != nil {
		t.Fatalf("write plan: %v", err)
	}
	ownForBoth(t, home, sid, officePlan)
	return st, rt, home, sid
}

// officePlanSetSetup is officeExitSetup with a two-phase plan set plus the shared
// README index, all owned by the conversation.
func officePlanSetSetup(t *testing.T, answerJSON string) (*State, *AgentToolRuntime, string, string, []string) {
	t.Helper()
	st, rt, home, sid := officeExitSetup(t, answerJSON)
	dir := state.PlanDir("", home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir plan dir: %v", err)
	}
	phases := []string{filepath.Join(dir, "001-foundation.md"), filepath.Join(dir, "002-rollout.md")}
	for i, phase := range phases {
		body := fmt.Sprintf("# Phase %d\n\nDo the thing.\n", i+1)
		if err := os.WriteFile(phase, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", phase, err)
		}
		ownForBoth(t, home, sid, phase)
	}
	index := filepath.Join(dir, "README.md")
	if err := os.WriteFile(index, []byte("# Index\n\n- 001-foundation.md\n- 002-rollout.md\n"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	return st, rt, home, sid, phases
}

func TestExitPlanModePlanOnlyKeepsThePlanAndRecordsAnArtifact(t *testing.T) {
	ctx := context.Background()
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","plan_only":true}`)

	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	tctx := withSession(context.Background(), sid)
	tctx = WithConversationSessionID(tctx, "conv-office-exit")
	tctx = WithRunID(tctx, "run-office-exit")
	tctx = WithToolUseID(tctx, "toolu-office-exit")
	raw, err := tool.Handle(tctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if v, _ := obj["plan_only"].(bool); !v {
		t.Fatalf("result must carry plan_only=true: %s", raw)
	}
	if _, has := obj["on_completion"]; has {
		t.Fatalf("plan-only result must not carry on_completion: %s", raw)
	}
	if want := "The user kept this plan as the deliverable and does not want it carried out now. Do not start any of its tasks or create any other file. Reply in one or two sentences: where the plan is and that you can carry it out whenever they ask."; obj["message"] != want {
		t.Fatalf("message must be the verbatim plan-only sentence:\n got: %q\nwant: %q", obj["message"], want)
	}
	art, has := obj["artifact"].(map[string]any)
	if !has || strings.TrimSpace(fmt.Sprint(art["id"])) == "" {
		t.Fatalf("plan-only result must carry the registered artifact: %s", raw)
	}
	if art["kind"] != "markdown" {
		t.Fatalf("artifact kind=%v, want markdown", art["kind"])
	}

	final, _ := state.Get(home, sid)
	if final.Mode != state.ModeAgent || !final.PlanKeptOnly {
		t.Fatalf("mode state after plan-only exit = %+v, want agent with plan_kept_only", final)
	}

	rows, err := rt.Sess.ListArtifactsForRun(ctx, "run-office-exit")
	if err != nil {
		t.Fatalf("ListArtifactsForRun: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("artifact rows = %d, want 1", len(rows))
	}
	if rows[0].Origin != state.ArtifactOriginPlan {
		t.Fatalf("artifact origin=%q, want plan", rows[0].Origin)
	}
	if rows[0].Kind != "markdown" {
		t.Fatalf("artifact kind=%q, want markdown", rows[0].Kind)
	}
	if rows[0].Title != "Q3 Board Report" {
		t.Fatalf("artifact title=%q, want the plan's first heading", rows[0].Title)
	}
}

func TestExitPlanModeWithoutPlanOnlyIsUnchanged(t *testing.T) {
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept"}`)

	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	tctx := withSession(context.Background(), sid)
	raw, err := tool.Handle(tctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	wantKeys := []string{"mode", "plan_file", "message", "on_completion"}
	if len(obj) != len(wantKeys) {
		t.Fatalf("result keys = %v, want exactly %v", obj, wantKeys)
	}
	for _, k := range wantKeys {
		if _, has := obj[k]; !has {
			t.Fatalf("result missing %q: %s", k, raw)
		}
	}
	// This test's context carries no conversation id, so the plan file is
	// resolved under the agent session id (PlanSessionIDFromContext falls
	// back to it).
	planFile := officePlanFile(home)
	if want := "Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan in " + planFile + "."; obj["message"] != want {
		t.Fatalf("message drifted:\n got: %q\nwant: %q", obj["message"], want)
	}
	if on, _ := obj["on_completion"].(string); !strings.Contains(on, state.ImplementationHeading) {
		t.Fatalf("on_completion must keep the implementation-record instruction: %s", raw)
	}
	final, _ := state.Get(home, sid)
	if final.PlanKeptOnly {
		t.Fatalf("an ordinary approval must not set plan_kept_only: %+v", final)
	}
}

// TestApprovedPlanExecutionPromptContract pins what an approved plan tells its
// executor. This text is the immediate on_completion of exit_plan_mode and the
// recurring implementation reminder, so it is the one place the execution rules
// live; a missing clause here is a rule no model ever receives.
func TestApprovedPlanExecutionPromptContract(t *testing.T) {
	const planFile = "/tmp/plans/add-s3-sync.md"
	got := ApprovedPlanExecutionPrompt(planFile)

	for name, want := range map[string]string{
		"identity":              "You are the primary executor of an approved plan.",
		"plan path":             planFile,
		"plan still writable":   "It remains writable in this mode; keep the original plan readable beside the implementation record.",
		"no separate executor":  "Do not create a separate executor, worktree, branch, commit, merge or push",
		"drift check":           "Run the plan's drift check first",
		"dependency check":      "If the plan declares dependencies, confirm they are complete.",
		"stop on drift":         "Any load-bearing content mismatch, stale plan or missing dependency is a STOP",
		"step verification":     "Run every verification command and confirm its expected result before moving on.",
		"scope":                 "Touch only in-scope files or deliverables and preserve unrelated user work.",
		"stop conditions":       "Stop immediately and report when a plan STOP condition occurs",
		"no weakened tests":     "Do not hide a failure by weakening its test.",
		"adaptation record":     "Record the adaptation and its evidence",
		"done criteria rerun":   "Re-run every done criterion",
		"change set review":     "Inspect the complete change set and compare it with the scope",
		"test review":           "assert behavior that could regress rather than merely making a command pass",
		"two-cycle stop":        "After two edit-and-review cycles without convergence, stop and report",
		"implementation record": "append exactly the heading " + state.ImplementationHeading,
		"report status":         "STATUS: COMPLETE | STOPPED",
		"report steps":          "STEPS: per step",
		"report stopped":        "STOPPED BECAUSE:",
		"report files":          "FILES CHANGED: list",
		"report notes":          "NOTES: deviations",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the execution contract is missing its %s rule: %q", name, want)
		}
	}

	// Each insertion point is filled exactly once: a duplicated plan path or
	// heading would mean the format string and the arguments drifted apart.
	if n := strings.Count(got, planFile); n != 1 {
		t.Errorf("the plan path appears %d times, want 1", n)
	}
	if n := strings.Count(got, state.ImplementationHeading); n != 1 {
		t.Errorf("the implementation heading appears %d times, want 1", n)
	}
}

// TestApprovedPlanExecutionPromptIsTheExitPayload checks that an ordinary
// approval hands the primary agent this contract verbatim, that the response
// keys and the human-readable message are unchanged, and that the plan-only
// branch answers without any execution contract at all.
func TestApprovedPlanExecutionPromptIsTheExitPayload(t *testing.T) {
	t.Run("ordinary approval", func(t *testing.T) {
		st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept"}`)
		tool, err := newExitPlanModeToolFor(st, home, "", rt)
		if err != nil {
			t.Fatalf("new: %v", err)
		}
		raw, err := tool.Handle(withSession(context.Background(), sid), `{}`)
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		wantKeys := []string{"mode", "plan_file", "message", "on_completion"}
		if len(obj) != len(wantKeys) {
			t.Fatalf("result keys = %v, want exactly %v", obj, wantKeys)
		}
		for _, k := range wantKeys {
			if _, has := obj[k]; !has {
				t.Fatalf("result missing %q: %s", k, raw)
			}
		}
		planFile := officePlanFile(home)
		if got, want := obj["on_completion"], ApprovedPlanExecutionPrompt(planFile); got != want {
			t.Fatalf("on_completion is not the shared execution contract:\n got: %q\nwant: %q", got, want)
		}
		if want := "Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan in " + planFile + "."; obj["message"] != want {
			t.Fatalf("human-readable message drifted:\n got: %q\nwant: %q", obj["message"], want)
		}
	})

	t.Run("plan only", func(t *testing.T) {
		st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","plan_only":true}`)
		tool, err := newExitPlanModeToolFor(st, home, "", rt)
		if err != nil {
			t.Fatalf("new: %v", err)
		}
		raw, err := tool.Handle(withSession(context.Background(), sid), `{}`)
		if err != nil {
			t.Fatalf("handle: %v", err)
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		planFile := officePlanFile(home)
		contract := ApprovedPlanExecutionPrompt(planFile)
		if _, has := obj["on_completion"]; has {
			t.Fatalf("a kept plan must not carry an execution contract: %s", raw)
		}
		if text, has := obj["message"].(string); has && strings.Contains(text, strings.TrimSpace(contract)) {
			t.Fatalf("a kept plan must not carry the execution contract in its message: %s", raw)
		}
	})
}

// The gateway honours an approved office exit_plan_mode by switching the
// conversation out of plan mode first and re-running the call afterwards
// (pkg/gateway/api_extra.go, resumeGatewayRun's turn.PlanModeForAction switch).
// The call the office guard then sees is an approved replay in agent mode, and
// it must complete the decision the user made rather than refuse it.
func TestOfficeExitPlanModeApprovedReplayPassesTheModeGuard(t *testing.T) {
	ctx := context.Background()

	// plan_only: the replay finishes the kept-plan exit the mode switch would
	// otherwise have made impossible.
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","plan_only":true}`)
	if _, err := state.Switch(home, sid, state.ModeAgent); err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if cur, _ := state.Get(home, sid); cur.Mode != state.ModeAgent {
		t.Fatalf("setup mode = %q, want the gateway's agent mode", cur.Mode)
	}
	// The replay's hook answers with the approved action's id and opens no new
	// gate (pkg/run/runner.go, actionHook's exitPlanMode branch).
	actionID, ok, hookErr := st.ActionHook()(ctx, "exit_plan_mode", nil)
	if hookErr != nil || ok || strings.TrimSpace(actionID) == "" {
		t.Fatalf("hook on replay = (%q, %v, %v), want the approved action's id and no new gate", actionID, ok, hookErr)
	}
	exitTool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	// A call the model makes itself carries no approved action id and is still
	// refused in agent mode.
	if _, err := exitTool.Handle(withSession(ctx, sid), `{}`); err == nil ||
		!strings.Contains(err.Error(), "exit_plan_mode is only available while the user has this conversation in plan mode") {
		t.Fatalf("an unapproved agent-mode office call must still be refused, got: %v", err)
	}
	raw, err := exitTool.Handle(WithApprovedActionID(withSession(ctx, sid), actionID), `{}`)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	var kept map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &kept); err != nil {
		t.Fatalf("decode replay result: %v", err)
	}
	if v, _ := kept["plan_only"].(bool); !v {
		t.Fatalf("approved replay must keep the plan-only result: %s", raw)
	}
	if final, _ := state.Get(home, sid); !final.PlanKeptOnly {
		t.Fatalf("approved replay must record the kept plan: %+v", final)
	}

	// The ordinary approval takes the same road to its own result.
	st2, rt2, home2, sid2 := officePlanOnlySetup(t, `{"decision":"accept"}`)
	if _, err := state.Switch(home2, sid2, state.ModeAgent); err != nil {
		t.Fatalf("Switch: %v", err)
	}
	approved2, ok2, err2 := st2.ActionHook()(ctx, "exit_plan_mode", nil)
	if err2 != nil || ok2 || strings.TrimSpace(approved2) == "" {
		t.Fatalf("hook on replay = (%q, %v, %v), want the approved action's id and no new gate", approved2, ok2, err2)
	}
	exitTool2, err := newExitPlanModeToolFor(st2, home2, "", rt2)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	raw2, err := exitTool2.Handle(WithApprovedActionID(withSession(ctx, sid2), approved2), `{}`)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	var exited map[string]any
	if err := json.Unmarshal([]byte(raw2.(string)), &exited); err != nil {
		t.Fatalf("decode replay result: %v", err)
	}
	for _, k := range []string{"mode", "plan_file", "message", "on_completion"} {
		if _, has := exited[k]; !has {
			t.Fatalf("approved replay must answer with the ordinary exit result, missing %q: %s", k, raw2)
		}
	}
	if _, has := exited["plan_only"]; has {
		t.Fatalf("an ordinary approval must not answer as a kept plan: %s", raw2)
	}
}

// The guard is the office runtime's alone: a coding session still exits plan
// mode from agent mode, as it always has.
func TestCodingExitPlanModeNeedsNoPlanMode(t *testing.T) {
	home := t.TempDir()
	sid := "sid-coding-agent"
	if err := state.Set(home, sid, state.State{Mode: state.ModeAgent}); err != nil {
		t.Fatalf("Set: %v", err)
	}
	rt := &AgentToolRuntime{ProjectType: state.ProjectTypeCoding}
	exitTool, err := newExitPlanModeToolFor(&State{}, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	_, err = exitTool.Handle(withSession(context.Background(), sid), `{}`)
	if err == nil || !strings.Contains(err.Error(), "approval unavailable") {
		t.Fatalf("a coding agent-mode call must pass the office guard, got: %v", err)
	}
}

// TestHandOffContractRendersVerbatim pins the hand-off contract byte for
// byte: the words are the owner-approved execute variant (2026-11-10), so a
// drifted sentence here is a behavior change, not a wording tweak. The
// rendering must also consume every placeholder — no %! artifact survives.
func TestHandOffContractRendersVerbatim(t *testing.T) {
	rendered := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", false)
	if strings.Contains(rendered, "%!") {
		t.Fatalf("a placeholder was not consumed:\n%s", rendered)
	}
	const want = `You are the tech lead for an approved plan. The user handed its implementation to another model, zhipuai/glm-5.3. The plan file is:

  /plans/283/plan.md

It remains writable in this mode; keep the original plan readable beside the implementation record.

You do not implement the plan yourself. One executor subagent does, on zhipuai/glm-5.3, in its own git worktree. You dispatch it, review its work the way a tech lead reviews a pull request against its spec, and give the verdict. Never merge, push, rebase or commit on the user's current branch, and never remove the executor's worktree or branch: merging is the user's decision.

## Before you dispatch

1. Confirm the project is a git repository: "git rev-parse --show-toplevel" must succeed. If it does not, stop and tell the user this hand-off needs a git repository.
2. Run the plan's drift check yourself in the current checkout, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching.
3. Run "git status --porcelain". A new worktree starts from the last commit, so uncommitted changes in files the plan touches will not be in it. If there are any, ask the user with user_interaction whether to proceed from the last commit or to wait. Never commit, stash or discard their changes yourself.

## Dispatch exactly one executor

Read the whole plan file now. Call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title, and a task made of these four parts, in order:

The model and thinking level in that call are the user's own approval choices: pass them exactly as written. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Pick a short kebab-case name after the plan (the plan file name is the natural source) and pass it as subagent_run's "worktree" argument. The dispatch creates <main worktree>/.worktrees/<name> on a new branch <name> from HEAD and runs the executor inside it: every read, edit, command and commit happens there and nowhere else. Your brief tells the executor it is already in that worktree; never ask it to create one.
2. This preamble, word for word:
   You are the executor for the implementation plan below. Work only inside the git worktree named above. Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles. A fresh worktree has no installed dependencies or build output: install and build what the verification commands need first. Commit your work in the worktree, on its own branch, following the plan's git workflow when it has one; never push, merge or touch any other branch. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.
3. This report format:
   STATUS: COMPLETE | STOPPED
   WORKTREE: path and branch
   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
   FILES CHANGED: list
   NOTES: deviations, surprises, judgment calls
4. The plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

## Review: your real job

Run your checks inside the executor's worktree; it is isolated and disposable. Never fix anything yourself.

1. Re-run every done criterion of the plan in the worktree. Do not trust the report: verify.
2. Scope: compare "git -C <worktree> diff --stat <base>..HEAD" and "git -C <worktree> status --porcelain" with the plan's in-scope list, where <base> is the commit the worktree started from. Any change outside scope fails review.
3. Read the full diff. Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.
4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.

## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to the plan file. Record the verdict, the worktree path and branch, the executor's commits, every deviation and why, anything not done, and each verification result you ran yourself.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
WORKTREE: path and branch (merging it is the user's decision)
CHECKS: each done criterion - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`
	if rendered != want {
		t.Fatalf("contract drifted:\n got: %q\nwant: %q", rendered, want)
	}
	// An approval that named no level names none in the contract either.
	plain := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "", false)
	if wantPlain := strings.ReplaceAll(want, `model "llm_row2", reasoning_effort "xhigh"`, `model "llm_row2"`); plain != wantPlain {
		t.Fatalf("no-level contract drifted:\n got: %q\nwant: %q", plain, wantPlain)
	}
	for _, marker := range []string{"subagent_run", ".worktrees", "llm_row2", "reasoning_effort", state.ImplementationHeading, "general-purpose"} {
		if !strings.Contains(rendered, marker) {
			t.Fatalf("contract missing %q", marker)
		}
	}
}

// TestHandOffInPlaceContractRendersVerbatim pins the in-place hand-off
// contract (plan 439) byte for byte, on the same terms as the worktree one
// above. It must also carry nothing that presumes a repository: no worktree,
// no diff against a commit, no "confirm this is a git repository".
func TestHandOffInPlaceContractRendersVerbatim(t *testing.T) {
	rendered := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", true)
	if strings.Contains(rendered, "%!") {
		t.Fatalf("a placeholder was not consumed:\n%s", rendered)
	}
	const want = `You are the tech lead for an approved plan. The user handed its implementation to another model, zhipuai/glm-5.3. The plan file is:

  /plans/283/plan.md

It remains writable in this mode; keep the original plan readable beside the implementation record.

You do not implement the plan yourself. One executor subagent does, on zhipuai/glm-5.3, directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work. You dispatch it, review its work the way a tech lead reviews a pull request against its spec, and give the verdict. Never initialize a repository, commit or discard anything in the project yourself.

## Before you dispatch

1. Run the plan's drift check yourself in the project directory, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching. If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.

## Dispatch exactly one executor

Read the whole plan file now. Call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title, and a task made of these four parts, in order:

The model and thinking level in that call are the user's own approval choices: pass them exactly as written. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Do not pass a "worktree" argument: there is no git history to start one from, so the dispatch runs the executor directly in the project directory and every edit lands in the project's own files. Your brief tells the executor that it works in place; never ask it to create a repository, a worktree or a branch.
2. This preamble, word for word:
   You are the executor for the implementation plan below. Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch. Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles. Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue. Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.
3. This report format:
   STATUS: COMPLETE | STOPPED
   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
   FILES CHANGED: list, with what changed in each file
   NOTES: deviations, surprises, judgment calls
4. The plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

## Review: your real job

Run your checks in the project directory, where the executor worked. Never fix anything yourself.

1. Re-run every done criterion of the plan there. Do not trust the report: verify.
2. Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list. Any change outside scope fails review.
3. Read every changed file where the executor says it changed something. Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.
4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.

## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to the plan file. Record the verdict, that the work was done in place with nothing committed, every deviation and why, anything not done, and each verification result you ran yourself.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
CHANGES: in place in the project directory, nothing committed
CHECKS: each done criterion - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`
	if rendered != want {
		t.Fatalf("in-place contract drifted:\n got: %q\nwant: %q", rendered, want)
	}
	// An approval that named no level names none in the contract either.
	plain := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "", true)
	if wantPlain := strings.ReplaceAll(want, `model "llm_row2", reasoning_effort "xhigh"`, `model "llm_row2"`); plain != wantPlain {
		t.Fatalf("no-level in-place contract drifted:\n got: %q\nwant: %q", plain, wantPlain)
	}
	for _, marker := range []string{"subagent_run", `model "llm_row2", reasoning_effort "xhigh"`, "FILES CHANGED: list, with what changed in each file", "CHANGES: in place in the project directory, nothing committed", state.ImplementationHeading, "general-purpose"} {
		if !strings.Contains(rendered, marker) {
			t.Fatalf("in-place contract missing %q", marker)
		}
	}
	for _, gone := range []string{".worktrees", "git diff", "git status --porcelain", "WORKTREE:", "Confirm the project is a git repository", "Read the full diff"} {
		if strings.Contains(rendered, gone) {
			t.Fatalf("in-place contract still presumes a repository (%q):\n%s", gone, rendered)
		}
	}
}

// TestExitPlanModeHandOffRecordsTheRowAndReturnsTheContract pins the replay:
// an approved answer carrying hand_off_model leaves plan mode, writes the row
// into the mode state, and answers with the hand-off contract rather than the
// self-execution one.
func TestExitPlanModeHandOffRecordsTheRowAndReturnsTheContract(t *testing.T) {
	// This replay was written for the worktree contract; it keeps running that
	// variant (plan 439 added the in-place one beside it).
	t.Cleanup(func() { handOffRunsInPlace = defaultHandOffRunsInPlace })
	handOffRunsInPlace = func(context.Context, string) bool { return false }
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}`)

	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	tctx := withSession(context.Background(), sid)
	tctx = WithConversationSessionID(tctx, "conv-office-exit")
	tctx = WithRunID(tctx, "run-office-exit")
	raw, err := tool.Handle(tctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	handOff, has := obj["hand_off_model"].(map[string]any)
	if !has || handOff["id"] != "llm_row2" || handOff["provider"] != "zhipuai" || handOff["model"] != "glm-5.3" {
		t.Fatalf("result must carry the hand-off row: %s", raw)
	}
	if _, hasEffort := handOff["effort"]; hasEffort {
		t.Fatalf("an approval that named no level must carry no effort key: %s", raw)
	}
	if want := "Exited plan mode. The user handed this plan to zhipuai/glm-5.3: dispatch one executor subagent on that model to carry it out in its own git worktree, then review its work. Do not implement the plan yourself."; obj["message"] != want {
		t.Fatalf("message must be the verbatim hand-off sentence:\n got: %q\nwant: %q", obj["message"], want)
	}
	on, _ := obj["on_completion"].(string)
	for _, marker := range []string{"subagent_run", ".worktrees", "llm_row2", state.ImplementationHeading} {
		if !strings.Contains(on, marker) {
			t.Fatalf("on_completion missing %q: %s", marker, on)
		}
	}
	if strings.Contains(on, "reasoning_effort") {
		t.Fatal("an approval that named no level must not name one in the contract")
	}
	if strings.Contains(on, "You are the primary executor") {
		t.Fatal("a handed-off plan must not run the self-execution contract")
	}

	final, _ := state.Get(home, sid)
	if final.Mode != state.ModeAgent || final.PlanKeptOnly {
		t.Fatalf("mode state after a hand-off = %+v, want plain agent", final)
	}
	if final.PlanHandOff == nil || final.PlanHandOff.ModelID != "llm_row2" || final.PlanHandOff.Model != "glm-5.3" {
		t.Fatalf("mode state must record the hand-off row: %+v", final)
	}
	if final.PlanHandOff.InPlace {
		t.Fatal("a git-backed project must not record an in-place hand-off")
	}
}

// TestExitPlanModeHandOffOutsideARepositoryRunsInPlace pins the replay for a
// project with no repository (plan 439): the hand-off is recorded as in place,
// the message says the executor works directly in the project directory, and
// on_completion is the in-place contract. The fixture's context carries no
// project root, so the default decision applies untouched — no test double.
func TestExitPlanModeHandOffOutsideARepositoryRunsInPlace(t *testing.T) {
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}`)

	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	tctx := withSession(context.Background(), sid)
	tctx = WithConversationSessionID(tctx, "conv-office-exit")
	tctx = WithRunID(tctx, "run-office-exit")
	raw, err := tool.Handle(tctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	wantMsg := "Exited plan mode. The user handed this plan to zhipuai/glm-5.3: dispatch one executor subagent on that model to carry it out directly in the project directory, then review its work. Do not implement the plan yourself."
	if obj["message"] != wantMsg {
		t.Fatalf("message must be the verbatim in-place hand-off sentence:\n got: %q\nwant: %q", obj["message"], wantMsg)
	}
	if got, want := obj["on_completion"], HandOffPlanExecutionPrompt(officePlanFile(home), "zhipuai/glm-5.3", "llm_row2", "", true); got != want {
		t.Fatalf("on_completion is not the in-place hand-off contract:\n got: %q\nwant: %q", got, want)
	}
	if strings.Contains(obj["on_completion"].(string), ".worktrees") {
		t.Fatal("an in-place hand-off contract must not name a worktree directory")
	}
	final, _ := state.Get(home, sid)
	if final.PlanHandOff == nil || !final.PlanHandOff.InPlace {
		t.Fatalf("mode state must record the hand-off as in place: %+v", final.PlanHandOff)
	}
}

// The level the user picked rides the result and the contract as arguments
// for the dispatch: the result map names it, on_completion tells the model to
// pass it to subagent_run, and the mode state still records it so the
// recurring reminder keeps naming it.
func TestExitPlanModeHandOffCarriesThePickedLevelIntoTheContract(t *testing.T) {
	// Written for the worktree contract, like the test above.
	t.Cleanup(func() { handOffRunsInPlace = defaultHandOffRunsInPlace })
	handOffRunsInPlace = func(context.Context, string) bool { return false }
	st, rt, home, sid := officePlanOnlySetup(t, `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3","effort":"medium"}}`)
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	tctx := withSession(context.Background(), sid)
	tctx = WithConversationSessionID(tctx, "conv-office-exit-effort")
	tctx = WithRunID(tctx, "run-office-exit-effort")
	raw, err := tool.Handle(tctx, `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	handOff, _ := obj["hand_off_model"].(map[string]any)
	if handOff["effort"] != "medium" {
		t.Fatalf("result must carry the picked level: %s", raw)
	}
	on, _ := obj["on_completion"].(string)
	if !strings.Contains(on, `model "llm_row2", reasoning_effort "medium"`) {
		t.Fatalf("the contract must name both approval choices as arguments: %s", on)
	}
	final, _ := state.Get(home, sid)
	if final.PlanHandOff == nil || final.PlanHandOff.Effort != "medium" {
		t.Fatalf("mode state must still record the level for the reminder: %+v", final.PlanHandOff)
	}
}

// The tool package reads the hand-off answer with its own decoder (it cannot
// import pkg/turn), so the level the user picked has to be read here too: it
// feeds the contract prompt and the recurring reminder, and a level dropped
// on this side would silently run at the row's own configuration.
func TestActionHandOffModelCarriesEffort(t *testing.T) {
	act := &state.Action{
		ID: "a1", Kind: "exit_plan_mode", Status: state.ActionApproved,
		AnswerJSON: `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3","effort":"medium"}}`,
	}
	handOff, ok := actionHandOffModel(act)
	if !ok {
		t.Fatal("an approved hand-off answer must decode")
	}
	if handOff.ModelID != "llm_row2" || handOff.Effort != "medium" {
		t.Fatalf("hand-off = %+v, want the row and the picked level", handOff)
	}
}

// An answer written before the second screen existed names the row alone: it
// still decodes, with an empty level, and names the same row.
func TestActionHandOffModelToleratesLegacyAnswer(t *testing.T) {
	act := &state.Action{
		ID: "a1", Kind: "exit_plan_mode", Status: state.ActionApproved,
		AnswerJSON: `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3"}}`,
	}
	handOff, ok := actionHandOffModel(act)
	if !ok {
		t.Fatal("a legacy hand-off answer must still decode")
	}
	if handOff.ModelID != "llm_row2" || handOff.Provider != "zhipuai" || handOff.Model != "glm-5.3" {
		t.Fatalf("hand-off = %+v, want the row the old answer named", handOff)
	}
	if handOff.Effort != "" {
		t.Fatalf("hand-off level = %q, want the empty level that leaves the row's own configuration in charge", handOff.Effort)
	}
}

// T17: the approved plan-set contract is pinned word for word. The
// set-specific prose is written out here literally; the two contract sections a
// set shares with a single plan are spliced in as the constants the single-plan
// pin already covers byte for byte, so their text is asserted once rather than
// duplicated.
func TestApprovedPlanSetExecutionPromptContract(t *testing.T) {
	entry := "/proj/plans/README.md"
	phases := []string{"/proj/plans/001-foundation.md", "/proj/plans/002-storage.md"}
	rendered := ApprovedPlanSetExecutionPrompt(entry, phases)
	if strings.Contains(rendered, "%!") {
		t.Fatalf("a placeholder was not consumed:\n%s", rendered)
	}
	want := `You are the primary executor of an approved plan set. The index is:

  /proj/plans/README.md

The phase files, in execution order:

  /proj/plans/001-foundation.md
  /proj/plans/002-storage.md

They remain writable in this mode; keep each original plan readable beside its implementation record.

You own implementation and review in the current approved workspace. Do not create a separate executor, worktree, branch, commit, merge or push unless the user or approved plan explicitly requires it.

Run each phase's drift check when you start that phase; a later phase's baseline may assume earlier phases landed.` +
		"\n\n" + planExecuteContractSection +
		"\n\n" + planSelfReviewSection +
		"\n\n" + `## Close the plan loop

Work the phases in the order listed. Before the final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to EACH phase file as you finish it. Record what landed and where, every deviation and why, anything not done, and each verification result. Update the README.md status table row for each phase as it lands (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours. The set is complete when every phase carries its record.

Finish with this report structure; omit STOPPED BECAUSE unless stopped:

STATUS: COMPLETE | STOPPED
STEPS: per phase, per step — done/skipped + verification result
STOPPED BECAUSE: the exact condition and observation
FILES CHANGED: list
NOTES: deviations, surprises, judgment calls and anything left unresolved`
	if rendered != want {
		t.Fatalf("plan-set contract drifted:\n got: %q\nwant: %q", rendered, want)
	}
	for _, one := range []string{entry, phases[0], phases[1]} {
		if n := strings.Count(rendered, one); n != 1 {
			t.Errorf("%q appears %d times, want 1", one, n)
		}
	}
}

// T18: the handed-off plan-set contract is pinned word for word, with and
// without a reasoning level, on the same terms as T17.
func TestHandOffPlanSetContractRendersVerbatim(t *testing.T) {
	entry := "/proj/plans/README.md"
	phases := []string{"/proj/plans/001-foundation.md", "/proj/plans/002-storage.md"}
	rendered := HandOffPlanSetExecutionPrompt(entry, phases, "zhipuai/glm-5.3", "llm_row2", "xhigh", false)
	if strings.Contains(rendered, "%!") {
		t.Fatalf("a placeholder was not consumed:\n%s", rendered)
	}
	want := `You are the tech lead for an approved plan set. The user handed its implementation to another model, zhipuai/glm-5.3. The index is:

  /proj/plans/README.md

The phase files, in execution order:

  /proj/plans/001-foundation.md
  /proj/plans/002-storage.md

They remain writable in this mode; keep each original plan readable beside its implementation record.

You do not implement the set yourself. One executor subagent per phase does, on zhipuai/glm-5.3, each in its own git worktree. You dispatch them in the order listed, review each one's work the way a tech lead reviews a pull request against its spec, and give the verdict. Never merge, push, rebase or commit on the user's current branch, and never remove an executor's worktree or branch: merging is the user's decision.` +
		"\n\n" + planHandOffBeforeDispatchSection +
		"\n\n" + `## Dispatch one executor per phase

Read the whole phase file now. For each phase in the order listed, call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title naming the phase, and a task made of these four parts, in order:

The model and thinking level in every call are the user's own approval choices: pass them exactly as written, the same on every call. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Pick a short kebab-case name after the phase file (the phase file name is the natural source) and pass it as subagent_run's "worktree" argument. The dispatch creates <main worktree>/.worktrees/<name> on a new branch <name> from HEAD and runs the executor inside it: every read, edit, command and commit happens there and nowhere else. Your brief tells the executor it is already in that worktree; never ask it to create one.
2. This preamble, word for word:
   ` +
		planHandOffExecutorPreamble +
		"\n" + planHandOffReportFormat +
		`
4. The phase plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

Wait for each executor's report and give its verdict before dispatching the next phase. APPROVE: continue to the next phase. BLOCK: stop; do not dispatch the remaining phases. When a phase depends on an earlier phase's work being merged into the checkout the next worktree starts from, tell the user it is ready to merge and wait for them with user_interaction; never merge it yourself.

` +
		planHandOffReviewSection + "\n\n" + planHandOffVerdictSection + `

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to EACH phase file as its verdict lands. Record the verdict, the worktree path and branch, the executor's commits, every deviation and why, anything not done, and each verification result you ran yourself. Update the README.md status table row for each phase (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
WORKTREE: per phase — path and branch (merging them is the user's decision)
CHECKS: each done criterion of each phase - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`
	if rendered != want {
		t.Fatalf("plan-set hand-off contract drifted:\n got: %q\nwant: %q", rendered, want)
	}
	// An approval that named no level names none in the contract either.
	plain := HandOffPlanSetExecutionPrompt(entry, phases, "zhipuai/glm-5.3", "llm_row2", "", false)
	if wantPlain := strings.ReplaceAll(want, `model "llm_row2", reasoning_effort "xhigh"`, `model "llm_row2"`); plain != wantPlain {
		t.Fatalf("no-level plan-set contract drifted:\n got: %q\nwant: %q", plain, wantPlain)
	}
}

// TestHandOffPlanSetInPlaceContractRendersVerbatim pins the in-place plan-set
// contract (plan 439) byte for byte, whole, on the same terms as T18.
func TestHandOffPlanSetInPlaceContractRendersVerbatim(t *testing.T) {
	entry := "/proj/plans/README.md"
	phases := []string{"/proj/plans/001-foundation.md", "/proj/plans/002-storage.md"}
	rendered := HandOffPlanSetExecutionPrompt(entry, phases, "zhipuai/glm-5.3", "llm_row2", "xhigh", true)
	if strings.Contains(rendered, "%!") {
		t.Fatalf("a placeholder was not consumed:\n%s", rendered)
	}
	const want = `You are the tech lead for an approved plan set. The user handed its implementation to another model, zhipuai/glm-5.3. The index is:

  /proj/plans/README.md

The phase files, in execution order:

  /proj/plans/001-foundation.md
  /proj/plans/002-storage.md

They remain writable in this mode; keep each original plan readable beside its implementation record.

You do not implement the set yourself. One executor subagent per phase does, on zhipuai/glm-5.3, directly in the project directory: there is no git history to start a worktree from, so there is no branch or commit to isolate the work. You dispatch them in the order listed, review each one's work the way a tech lead reviews a pull request against its spec, and give the verdict. Never initialize a repository, commit or discard anything in the project yourself.

## Before you dispatch

1. Run the plan's drift check yourself in the project directory, and if the plan declares dependencies, confirm they are complete. A mismatch is a STOP: report it to the user instead of dispatching. If the plan's drift check, one of its steps or one of its done criteria needs git history, there is none to use here: take the files as they stand as the baseline, skip the git part, say so in your record, and continue.

## Dispatch one executor per phase

Read the whole phase file now. For each phase in the order listed, call subagent_run with subagent_type "general-purpose", model "llm_row2", reasoning_effort "xhigh", a short title naming the phase, and a task made of these four parts, in order:

The model and thinking level in every call are the user's own approval choices: pass them exactly as written, the same on every call. Never substitute another model or thinking level, and never add a thinking level the call does not name.

1. Where to work. Do not pass a "worktree" argument: there is no git history to start one from, so the dispatch runs the executor directly in the project directory and every edit lands in the project's own files. Your brief tells the executor that it works in place; never ask it to create a repository, a worktree or a branch.
2. This preamble, word for word:
   You are the executor for the implementation plan below. Work directly in the project directory: there is no git history to start a worktree from, so there is no worktree and no branch. Follow the plan step by step. Run every verification command and confirm the expected result before moving on. Touch only the files the plan lists as in scope. If any STOP condition occurs, stop immediately and report. Do not improvise around obstacles. Do not initialize a repository, commit, or change anything the plan does not name: your edits land directly in the project's files and no branch holds a copy of what was there. Skip any instruction to update a backlog index or the plan file: your reviewer maintains them. If a plan step or check needs git history (a commit, a branch, a worktree, a diff against a base), skip it, say so under NOTES, and continue. Before reporting, audit every claim in your report against an actual tool result from this session; only report what you can point to evidence for, and if a verification failed or was skipped, say so plainly. When finished, reply with exactly the report format below.
3. This report format:
   STATUS: COMPLETE | STOPPED
   STEPS: per step - done/skipped + verification command result
   STOPPED BECAUSE: (only if STOPPED) which STOP condition, what was observed
   FILES CHANGED: list, with what changed in each file
   NOTES: deviations, surprises, judgment calls
4. The phase plan itself, copied in whole, followed by its file path. Do not summarize or shorten it.

Wait for each executor's report and give its verdict before dispatching the next phase. APPROVE: continue to the next phase. BLOCK: stop; do not dispatch the remaining phases. Each phase's work is already in the project's files, so the next executor starts from them as they are.

## Review: your real job

Run your checks in the project directory, where the executor worked. Never fix anything yourself.

1. Re-run every done criterion of the plan there. Do not trust the report: verify.
2. Scope: there is no base commit to diff against, so the executor's FILES CHANGED list is the change set. Check every path on it against the plan's in-scope list. Any change outside scope fails review.
3. Read every changed file where the executor says it changed something. Judge it against the plan's intent (does it solve the actual problem?) and against the project conventions the plan names.
4. Audit the new tests: read what they assert. A test that asserts nothing meaningful proves nothing.

Documented deviations are judged on merit: a minimal, explained adaptation that serves the plan's intent and stays in scope is acceptable; an undocumented deviation fails review.

## Verdict

- APPROVE: every criterion passes in your own run, scope is clean, quality holds.
- REVISE: fixable gaps. Send the same executor specific, actionable feedback with subagent_continue, then review again. At most two revision rounds; after that, BLOCK.
- BLOCK: a STOP condition was hit, scope was violated beyond repair, or the revision rounds ran out.

## Close the plan loop

Before your final answer, mark each plan task done, partially done or not done and append exactly the heading ## Implementation Status to EACH phase file as its verdict lands. Record the verdict, that the phase was done in place with nothing committed, every deviation and why, anything not done, and each verification result you ran yourself. Update the README.md status table row for each phase (TODO / IN PROGRESS / DONE / BLOCKED / REJECTED); do not edit rows that are not yours.

Finish with this report; omit BLOCKED BECAUSE unless blocked:

VERDICT: APPROVE | BLOCK
CHANGES: per phase — in place in the project directory, nothing committed
CHECKS: each done criterion of each phase - pass or fail, from your own run
SCOPE: files changed, and anything outside scope
BLOCKED BECAUSE: what stopped it
NOTES: deviations, revision rounds, anything left unresolved`
	if rendered != want {
		t.Fatalf("in-place plan-set hand-off contract drifted:\n got: %q\nwant: %q", rendered, want)
	}
	// An approval that named no level names none in the contract either.
	plain := HandOffPlanSetExecutionPrompt(entry, phases, "zhipuai/glm-5.3", "llm_row2", "", true)
	if wantPlain := strings.ReplaceAll(want, `model "llm_row2", reasoning_effort "xhigh"`, `model "llm_row2"`); plain != wantPlain {
		t.Fatalf("no-level in-place plan-set contract drifted:\n got: %q\nwant: %q", plain, wantPlain)
	}
	for _, gone := range []string{"WORKTREE:", ".worktrees", "merged into the checkout"} {
		if strings.Contains(rendered, gone) {
			t.Fatalf("in-place plan-set contract still presumes worktrees (%q):\n%s", gone, rendered)
		}
	}
}

// T19: the single-plan contracts still render exactly as before the shared
// sections were extracted, which is what makes the extraction a refactor and not
// a rewrite. The set variants must not have disturbed them.
func TestSinglePlanContractsSurviveTheSharedSections(t *testing.T) {
	exec := ApprovedPlanExecutionPrompt("/plans/283/plan.md")
	if strings.Contains(exec, "%!") {
		t.Fatalf("execution contract placeholder not consumed:\n%s", exec)
	}
	// The sections are spliced in whole, in order, exactly once each.
	for _, section := range []string{planExecuteContractSection, planSelfReviewSection} {
		if n := strings.Count(exec, section); n != 1 {
			t.Fatalf("section appears %d times in the execution contract, want 1", n)
		}
	}
	if strings.Index(exec, planExecuteContractSection) > strings.Index(exec, planSelfReviewSection) {
		t.Fatalf("the execution contract lists review before execution")
	}
	hand := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", false)
	for _, section := range []string{planHandOffBeforeDispatchSection, planHandOffReviewSection, planHandOffVerdictSection, planHandOffExecutorPreamble, planHandOffReportFormat} {
		if n := strings.Count(hand, section); n != 1 {
			t.Fatalf("section appears %d times in the hand-off contract, want 1", n)
		}
	}
	if strings.Contains(hand, "%!") {
		t.Fatalf("hand-off contract placeholder not consumed:\n%s", hand)
	}

	// Plan 439: the in-place variant says each of its own four sections once
	// and none of the worktree variant's — and the other way round.
	inPlace := HandOffPlanExecutionPrompt("/plans/283/plan.md", "zhipuai/glm-5.3", "llm_row2", "xhigh", true)
	for _, section := range []string{handOffInPlace.beforeDispatch, handOffInPlace.preamble, handOffInPlace.reportFormat, handOffInPlace.review} {
		if n := strings.Count(inPlace, section); n != 1 {
			t.Fatalf("in-place section appears %d times in the in-place contract, want 1", n)
		}
		if n := strings.Count(hand, section); n != 0 {
			t.Fatalf("in-place section appears %d times in the worktree contract, want 0", n)
		}
	}
	for _, section := range []string{planHandOffBeforeDispatchSection, planHandOffExecutorPreamble, planHandOffReportFormat, planHandOffReviewSection} {
		if n := strings.Count(inPlace, section); n != 0 {
			t.Fatalf("worktree section appears %d times in the in-place contract, want 0", n)
		}
	}
	// Every sentence both variants share is in both, once.
	for _, shared := range []string{
		planHandOffBeforeDispatchHeading, planHandOffReviewHeading,
		planHandOffPreambleOpen, planHandOffPreambleSteps, planHandOffPreambleSkipsIndex, planHandOffPreambleBeforeReporting,
		planHandOffReportHead, planHandOffReportMiddle, planHandOffReportTail,
		planHandOffNeverFix, planHandOffDoNotTrust, planHandOffOutOfScopeFails, planHandOffJudgeIt, planHandOffAuditAndDeviations,
		planHandOffVerdictSection,
	} {
		for name, contract := range map[string]string{"worktree": hand, "in-place": inPlace} {
			if n := strings.Count(contract, shared); n != 1 {
				t.Fatalf("a shared sentence appears %d times in the %s contract, want 1: %q", n, name, shared)
			}
		}
	}
}

// TestHandOffRunsInPlaceWithoutUsableHistory pins the default decision with
// real git and no test double: a project outside any repository runs in place,
// and so does a repository with no commit yet — `git worktree list` answers
// that one with a root, but `worktree add … HEAD` dies on the unborn HEAD.
// One commit is what turns the hand-off back to a worktree.
func TestHandOffRunsInPlaceWithoutUsableHistory(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	if !handOffRunsInPlace(ctx, t.TempDir()) {
		t.Fatal("a project outside any repository must run in place")
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	// A root is found here; only the missing commit says there is nothing to
	// check a worktree out from.
	if MainWorktreeRoot(ctx, repo) == "" {
		t.Fatal("fixture: `git worktree list` no longer names the root of a repository without commits")
	}
	if !handOffRunsInPlace(ctx, repo) {
		t.Fatal("a repository without a commit has no worktree to start from and must run in place")
	}
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init")
	if handOffRunsInPlace(ctx, repo) {
		t.Fatal("a repository with a commit must hand off into a worktree")
	}
}

// exitSetCtx is the context an office exit runs under: the same conversation id
// the fixture's approval was recorded against.
func exitSetCtx(sid string) context.Context {
	ctx := withSession(context.Background(), sid)
	ctx = WithConversationSessionID(ctx, "conv-office-exit")
	ctx = WithRunID(ctx, "run-office-exit")
	return ctx
}

// T20: an approved plan set exits with the set's message, the phase list, and
// the set execution contract — the index is what plan_file names, and approval
// covers every phase the conversation wrote.
func TestExitPlanModeApprovedSetCarriesTheSetContract(t *testing.T) {
	st, rt, home, sid, phases := officePlanSetSetup(t, `{"decision":"accept"}`)
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	raw, err := tool.Handle(exitSetCtx(sid), `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	index := filepath.Join(state.PlanDir("", home), "README.md")
	if obj["plan_file"] != index {
		t.Fatalf("plan_file=%v want the set index %q", obj["plan_file"], index)
	}
	wantMsg := "Exited plan mode. You can now make edits, run tools, and take actions. Implement the approved plan set (2 phase files in NNN order); the index is " + index + "."
	if obj["message"] != wantMsg {
		t.Fatalf("message drifted:\n got: %q\nwant: %q", obj["message"], wantMsg)
	}
	if got, want := obj["on_completion"], ApprovedPlanSetExecutionPrompt(index, phases); got != want {
		t.Fatalf("on_completion is not the plan-set contract:\n got: %q\nwant: %q", got, want)
	}
	files, _ := obj["plan_files"].([]any)
	if len(files) != 2 || files[0] != phases[0] || files[1] != phases[1] {
		t.Fatalf("plan_files=%v want %v", obj["plan_files"], phases)
	}
	// A set must not also claim to be a single plan.
	if strings.Contains(obj["on_completion"].(string), "You are the primary executor of an approved plan. ") {
		t.Fatal("a plan set ran the single-plan contract")
	}
}

// T22: handing a plan set off names the set, the per-phase dispatch, the set
// hand-off contract and the phase list — never the single-plan sentence.
func TestExitPlanModeHandedOffSetCarriesTheSetContract(t *testing.T) {
	// Written for the worktree contract, like the single-plan replay above.
	t.Cleanup(func() { handOffRunsInPlace = defaultHandOffRunsInPlace })
	handOffRunsInPlace = func(context.Context, string) bool { return false }
	st, rt, home, sid, phases := officePlanSetSetup(t, `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3","effort":"xhigh"}}`)
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	raw, err := tool.Handle(exitSetCtx(sid), `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	index := filepath.Join(state.PlanDir("", home), "README.md")
	wantMsg := "Exited plan mode. The user handed this plan set to zhipuai/glm-5.3: dispatch one executor subagent per phase in NNN order on that model, each in its own git worktree, then review each one's work. Do not implement the plans yourself."
	if obj["message"] != wantMsg {
		t.Fatalf("message drifted:\n got: %q\nwant: %q", obj["message"], wantMsg)
	}
	if got, want := obj["on_completion"], HandOffPlanSetExecutionPrompt(index, phases, "zhipuai/glm-5.3", "llm_row2", "xhigh", false); got != want {
		t.Fatalf("on_completion is not the plan-set hand-off contract:\n got: %q\nwant: %q", got, want)
	}
	files, _ := obj["plan_files"].([]any)
	if len(files) != 2 {
		t.Fatalf("plan_files=%v want two phases", obj["plan_files"])
	}
	on, _ := obj["on_completion"].(string)
	for _, marker := range []string{"Dispatch one executor per phase", "One executor subagent per phase", phases[0], phases[1], `reasoning_effort "xhigh"`} {
		if !strings.Contains(on, marker) {
			t.Fatalf("set hand-off contract missing %q", marker)
		}
	}
	final, _ := state.Get(home, sid)
	if final.PlanHandOff == nil || final.PlanHandOff.Effort != "xhigh" {
		t.Fatalf("mode state must record the hand-off row and level: %+v", final.PlanHandOff)
	}
}

// TestExitPlanModeHandedOffSetOutsideARepositoryRunsInPlace is T22 for a
// project with no repository (plan 439): the set's message and contract are
// the in-place variant, and the hand-off is recorded as in place. No test
// double: the fixture's context carries no project root.
func TestExitPlanModeHandedOffSetOutsideARepositoryRunsInPlace(t *testing.T) {
	st, rt, home, sid, phases := officePlanSetSetup(t, `{"decision":"accept","hand_off_model":{"id":"llm_row2","provider":"zhipuai","model":"glm-5.3","effort":"xhigh"}}`)
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	raw, err := tool.Handle(exitSetCtx(sid), `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	index := filepath.Join(state.PlanDir("", home), "README.md")
	wantMsg := "Exited plan mode. The user handed this plan set to zhipuai/glm-5.3: dispatch one executor subagent per phase in NNN order on that model, each directly in the project directory, then review each one's work. Do not implement the plans yourself."
	if obj["message"] != wantMsg {
		t.Fatalf("message drifted:\n got: %q\nwant: %q", obj["message"], wantMsg)
	}
	if got, want := obj["on_completion"], HandOffPlanSetExecutionPrompt(index, phases, "zhipuai/glm-5.3", "llm_row2", "xhigh", true); got != want {
		t.Fatalf("on_completion is not the in-place plan-set hand-off contract:\n got: %q\nwant: %q", got, want)
	}
	final, _ := state.Get(home, sid)
	if final.PlanHandOff == nil || !final.PlanHandOff.InPlace || final.PlanHandOff.Effort != "xhigh" {
		t.Fatalf("mode state must record the hand-off as in place, with the level: %+v", final.PlanHandOff)
	}
}

// T23: keeping a plan set as the deliverable registers every phase as an
// artifact, with the index as the entry — and asks for no implementation.
func TestExitPlanModeKeepOnlySetRegistersEveryPhase(t *testing.T) {
	st, rt, home, sid, phases := officePlanSetSetup(t, `{"decision":"accept","plan_only":true}`)
	tool, err := newExitPlanModeToolFor(st, home, "", rt)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	raw, err := tool.Handle(exitSetCtx(sid), `{}`)
	if err != nil {
		t.Fatalf("handle: %v", err)
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(raw.(string)), &obj); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if _, has := obj["on_completion"]; has {
		t.Fatalf("a kept set must not carry an execution contract: %s", raw)
	}
	if v, _ := obj["plan_only"].(bool); !v {
		t.Fatalf("result must carry plan_only=true: %s", raw)
	}
	index := filepath.Join(state.PlanDir("", home), "README.md")
	if obj["plan_file"] != index {
		t.Fatalf("plan_file=%v want the set index %q", obj["plan_file"], index)
	}
	entry, has := obj["artifact"].(map[string]any)
	if !has || entry["name"] != "README.md" {
		t.Fatalf("the set's entry artifact must be the index: %v", obj["artifact"])
	}
	arts, _ := obj["artifacts"].([]any)
	if len(arts) != 2 {
		t.Fatalf("artifacts=%v want one per phase", obj["artifacts"])
	}
	names := make([]string, 0, 2)
	for _, a := range arts {
		m, _ := a.(map[string]any)
		names = append(names, fmt.Sprint(m["name"]))
	}
	if names[0] != filepath.Base(phases[0]) || names[1] != filepath.Base(phases[1]) {
		t.Fatalf("artifact names=%v want the phase names in NNN order", names)
	}
	if files, _ := obj["plan_files"].([]any); len(files) != 2 {
		t.Fatalf("plan_files=%v want two phases", obj["plan_files"])
	}
}

// TestMemoriesReadCapsOneCallAtToolReadMaxTokens pins plan 601's hard cap: one
// memories_read call returns at most ToolReadMaxTokens tokens, so a whole
// MEMORY.md comes back middle-cut with truncated=true, while a line range the
// model asked for comes back whole — and still reports the rest of the file as
// truncated.
func TestMemoriesReadCapsOneCallAtToolReadMaxTokens(t *testing.T) {
	home := t.TempDir()
	root := testMemoryScopeRoot(t, home)
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("%03d %s", i, strings.Repeat("m", 296)))
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	handlers := memoryToolHandlers(t, home)

	result, err := handlers["memories_read"](context.Background(), `{"path":"MEMORY.md"}`)
	if err != nil {
		t.Fatalf("read MEMORY.md: %v", err)
	}
	whole, ok := result.(memory.ReadResponse)
	if !ok {
		t.Fatalf("response = %#v", result)
	}
	if !whole.Truncated {
		t.Fatal("a file past the per-call cap must come back truncated")
	}
	if !strings.Contains(whole.Content, "…lines 14-17 omitted…") {
		t.Fatalf("the cap must mark the cut with the lines it left out: %q", whole.Content)
	}
	if got := (len(whole.Content) + 3) / 4; got > memory.ToolReadMaxTokens+64 {
		t.Fatalf("one read returned %d tokens, cap %d", got, memory.ToolReadMaxTokens)
	}

	ranged, err := handlers["memories_read"](context.Background(), `{"path":"MEMORY.md","max_lines":10}`)
	if err != nil {
		t.Fatalf("read MEMORY.md by line range: %v", err)
	}
	part, ok := ranged.(memory.ReadResponse)
	if !ok {
		t.Fatalf("ranged response = %#v", ranged)
	}
	if want := strings.Join(lines[:10], "\n") + "\n"; part.Content != want {
		t.Fatalf("a line range must come back whole and exact:\ngot:  %q\nwant: %q", part.Content, want)
	}
	if !part.Truncated {
		t.Fatal("a line range leaving the rest of the file behind must report truncated")
	}
}

// The memories_search tool meta is what the tool table shows and searches, so
// it says what the search does: it recalls the words a memory contains, not a
// substring inside one (plan 639).
func TestMemoriesSearchMetaDescribesTheWordSearch(t *testing.T) {
	rt, st := memoryEnabledRuntime(t)
	if err := registerSessionAndMemoryTools(&toolCollector{}, st, rt); err != nil {
		t.Fatalf("registerSessionAndMemoryTools: %v", err)
	}
	meta, ok := st.ToolMetaByName("memories_search")
	if !ok {
		t.Fatal("memories_search missing from the tool metadata")
	}
	const want = "Use when searching memories for the words a memory would contain"
	if meta.Description != want {
		t.Fatalf("memories_search meta description = %q, want %q", meta.Description, want)
	}
	if strings.Contains(meta.Description, "substring") {
		t.Fatalf("memories_search meta description still claims a substring search: %q", meta.Description)
	}
	// The flags the scheduler and the mode guard read stay as they were.
	if !meta.ReadOnly || !meta.ConcurrencySafe || meta.Category != "memory" {
		t.Fatalf("memories_search metadata = %+v, want read-only, concurrency-safe, category memory", meta)
	}
}
