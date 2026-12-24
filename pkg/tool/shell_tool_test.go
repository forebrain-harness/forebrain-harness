package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)

// skipWithoutSandbox skips a case about leaving the sandbox on a machine whose
// sandbox cannot run (Windows' POSIX shells cannot live under its restricted
// token): the default call already runs on the host, so there is nothing to
// escalate from and the behaviour under test does not exist.
func skipWithoutSandbox(t *testing.T) {
	t.Helper()
	if !safety.SandboxAvailable() {
		t.Skip("no usable sandbox on this machine")
	}
}

func TestSandboxDenialReasonFallsBackToExecutionError(t *testing.T) {
	reason := sandboxDenialReason(safety.SandboxDecision{UseSandbox: true}, safety.CommandResult{}, errors.New("permission denied"))
	if reason != "permission denied" {
		t.Fatalf("fallback denial reason = %q", reason)
	}
}

// TestSandboxAdditionalDirsDropsRootsForAnIsolatedWorktree pins the shell half
// of a worktree dispatch's write boundary (owner 2026-11-10): an ordinary run
// keeps the conversation's roots writable beside its cwd, an isolated one adds
// none, so only the worktree (the cwd), the sandbox's temp directory and /tmp
// stay writable.
func TestSandboxAdditionalDirsDropsRootsForAnIsolatedWorktree(t *testing.T) {
	root := t.TempDir()
	worktree := filepath.Join(root, ".worktrees", "demo-exec")
	st := NewState(root)
	if got, want := sandboxAdditionalDirs(context.Background(), st), st.AllowedRoots(); !reflect.DeepEqual(got, want) {
		t.Fatalf("additional dirs = %v, want the allowed roots %v", got, want)
	}
	if got := sandboxAdditionalDirs(WithIsolatedWorktree(context.Background(), worktree), st); got != nil {
		t.Fatalf("an isolated worktree run adds %v, want nothing", got)
	}
}

func TestSandboxDenialReasonUsesConcreteDeniedOutputLine(t *testing.T) {
	res := safety.CommandResult{Stderr: "--- FAIL: TestOAuth\nlistener_test.go:28: listen tcp 127.0.0.1:0: bind: operation not permitted\nFAIL"}
	want := "listener_test.go:28: listen tcp 127.0.0.1:0: bind: operation not permitted"
	if got := sandboxDenialReason(safety.SandboxDecision{UseSandbox: true}, res, nil); got != want {
		t.Fatalf("sandboxDenialReason() = %q, want %q", got, want)
	}
	reason := sandboxRetryApprovalReason(want)
	for _, part := range []string{"was blocked", "127.0.0.1:0", "full access"} {
		if !strings.Contains(reason, part) {
			t.Fatalf("approval reason %q does not contain %q", reason, part)
		}
	}
}

func TestSandboxRetryApprovalPreservesAttemptAndConcreteReason(t *testing.T) {
	st := NewState(t.TempDir())
	var actionPayload map[string]any
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		if ApprovedActionIDFromContext(ctx) != "" {
			t.Fatalf("sandbox retry must request a fresh approval context")
		}
		if kind != "shell" {
			t.Fatalf("action kind = %q, want shell", kind)
		}
		actionPayload, _ = payload.(map[string]any)
		return "act-sandbox-retry", true, nil
	})
	ctx := WithToolCompletionCapture(WithApprovedActionID(context.Background(), "stale-action"))
	denial := "listener_test.go:28: listen tcp 127.0.0.1:0: bind: operation not permitted"
	res := safety.CommandResult{Stderr: denial, ExitCode: 1}
	authorized, err := requestSandboxRetryApproval(ctx, st, nil, sandboxedShellRequest{
		command: "go test ./... -count=1", timeoutMs: 120000,
		profile: safety.ProfileWorkspaceWrite, prefixRule: []string{"go", "test"},
	}, res, safety.SandboxDecision{UseSandbox: true, Backend: safety.BackendSeatbelt}, nil, denial)
	if authorized {
		t.Fatal("a pending prompt must not authorize the escalated retry")
	}
	var rae *RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if actionPayload == nil {
		t.Fatal("action payload was not captured")
	}
	waitPayload, ok := rae.ToolInput.(map[string]any)
	if !ok {
		t.Fatalf("wait payload = %T, want map", rae.ToolInput)
	}
	if !reflect.DeepEqual(waitPayload, actionPayload) {
		t.Fatalf("wait payload must equal action payload:\nwait=%#v\naction=%#v", waitPayload, actionPayload)
	}
	if got := waitPayload["sandbox_denial_reason"]; got != denial {
		t.Fatalf("sandbox denial reason = %q, want %q", got, denial)
	}
	justification, _ := waitPayload["justification"].(string)
	for _, want := range []string{"was blocked", "127.0.0.1:0", "full access"} {
		if !strings.Contains(justification, want) {
			t.Fatalf("justification %q missing %q", justification, want)
		}
	}
	attempts := ToolAttemptsFromContext(ctx)
	if len(attempts) != 1 || attempts[0].Output["stderr"] != denial || attempts[0].Output["exit_code"] != 1 {
		t.Fatalf("sandbox attempt was not captured: %#v", attempts)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok || completion.ActionID != "act-sandbox-retry" || completion.Output["sandbox_retry"] != true {
		t.Fatalf("approval wait completion was not captured: %#v, ok=%v", completion, ok)
	}
}

// The engine's dangerous-command conclusion travels by name. A surface cannot
// restate it — "rm -f" is the rule, not "deletes the whole directory, then you
// have to rebuild" — and it cannot re-derive it either: only this parser
// decides what counts as dangerous, so a name it did not write means nothing
// was found.
func TestShellDangerousRuleInPayload(t *testing.T) {
	payload := shellAssessmentApprovalPayload("rm -f /tmp/x", &ShellInput{}, safety.AssessShellCommand("rm -f /tmp/x"))
	if payload["dangerous_rule"] != "forced_rm" {
		t.Fatalf("dangerous_rule = %v, want forced_rm", payload["dangerous_rule"])
	}
	if payload["approval_reason"] != "dangerous_shell_syntax" {
		t.Fatalf("approval_reason = %v, want dangerous_shell_syntax", payload["approval_reason"])
	}

	// Complex parsing without a dangerous rule names no rule: the flag alone is
	// what forces the prompt there, and there is nothing for the card to quote.
	for _, command := range []string{"echo $(date)", "mvn clean verify"} {
		assessment := safety.AssessShellCommand(command)
		if assessment.Dangerous != nil {
			t.Fatalf("%q: test premise broken, the engine found %q", command, assessment.Dangerous.Rule)
		}
		payload := shellAssessmentApprovalPayload(command, &ShellInput{}, assessment)
		if rule, ok := payload["dangerous_rule"]; ok {
			t.Fatalf("%q: complex-but-not-dangerous must not name a rule, got %v", command, rule)
		}
	}
}

func TestAdditionalPermissionsPreapprovedWithSessionSnapshotOnly(t *testing.T) {
	snapshot := safety.Snapshot{NetworkGrants: []safety.NetworkPermissionGrant{{
		Enabled: true, Scope: safety.GrantScopeSession, SessionID: "session-1",
	}}}
	rt := &AgentToolRuntime{
		Cfg: &appcfg.Root{},
		PermissionSnapshotForSession: func(sessionID string) safety.Snapshot {
			if sessionID != "session-1" {
				return safety.Snapshot{}
			}
			return snapshot
		},
	}
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	if !additionalPermissionsPreapproved(ctx, rt, safety.RequestPermissionProfile{
		Network: safety.NewNetworkPermissionProfile(true),
	}) {
		t.Fatal("session-aware snapshot should satisfy an existing network grant")
	}
}

func TestShellToolDescriptionExplainsStandaloneApplyPatch(t *testing.T) {
	tool, err := NewShellTool(NewState(t.TempDir()), nil)
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	description := tool.Description()
	for _, want := range []string{
		"apply_patch",
		"only command in that shell call",
		"terminator as the final nonblank line",
		"separate shell calls",
	} {
		if !strings.Contains(description, want) {
			t.Fatalf("shell tool description must contain %q, got %q", want, description)
		}
	}
}

// TestShellToolDescriptionIsTheStableText pins the model-facing description
// (plan 545): a long-running command is steered to the background process
// tool, so the main loop stays responsive to peer messages. The full text is
// pinned so the cached prompt prefix is stable.
func TestShellToolDescriptionIsTheStableText(t *testing.T) {
	want := "Run a command - builds, tests, formatters, git - not file edits (use edit_file/write_file). The one exception is apply_patch, the only command in that shell call: a heredoc (apply_patch <<'PATCH' ... PATCH) with its terminator as the final nonblank line; run anything else in separate shell calls. timeout_ms defaults to 120000 - keep foreground commands short and bounded. A timed-out command is killed but its result keeps the partial output plus timed_out=true and the effective timeout_ms: output still growing means slow (run it in the background instead of just raising timeout_ms); no output usually means blocked (investigate instead of retrying). For slow commands (builds, tests, installs, servers) prefer the process tool (background) via action=start so peer messages reach you between tool calls; background exit notes are delivered to you automatically."
	if shellToolDescription != want {
		t.Fatalf("shellToolDescription =\n%q\nwant\n%q", shellToolDescription, want)
	}
	if !strings.Contains(shellToolDescription, "process tool (background)") {
		t.Fatalf("shellToolDescription must point long-running commands at the process tool: %q", shellToolDescription)
	}
}

func TestShellToolAllowsGrepIgnoreCaseInPlanMode(t *testing.T) {
	home := t.TempDir()
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Home: home,
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	out, err := tool.Handle(planModeWriteCtx(home, "sid-grep-readonly"), `{"command":"printf 'Glob\\n' | grep -i glob"}`)
	if err != nil {
		t.Fatalf("read-only grep pipeline should run in plan mode: %v", err)
	}
	outText, ok := out.(string)
	if !ok {
		t.Fatalf("expected string tool output, got %T", out)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outText), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !strings.Contains(payload["stdout"].(string), "Glob") {
		t.Fatalf("unexpected grep output: %#v", payload)
	}
}

func TestShellToolAllowsReadOnlyPathInAdditionalRootInPlanMode(t *testing.T) {
	home := t.TempDir()
	primaryRoot := t.TempDir()
	externalRoot := t.TempDir()
	target := filepath.Join(externalRoot, "OpenclawRelayService.java")
	if err := os.WriteFile(target, []byte("reasoning_end\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	st := NewState(primaryRoot, externalRoot)
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Home: home,
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	cmd := `rg -n "reasoning_end|reasoning|onReasoning|message_snapshot|op" ` + testkit.ShellQuote(target)
	out, err := tool.Handle(planModeWriteCtx(home, "sid-rg-additional-root"), `{"command":`+mustJSON(t, cmd)+`}`)
	if err != nil {
		t.Fatalf("read-only rg under an additional root should run in plan mode: %v", err)
	}
	if !strings.Contains(out.(string), "reasoning_end") {
		t.Fatalf("unexpected rg output: %s", out)
	}
}
func TestShellToolAllowsReadOnlyPathFromCurrentRunGrantInPlanMode(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()
	externalRoot := t.TempDir()
	target := filepath.Join(externalRoot, "OpenclawRelayService.java")
	if err := os.WriteFile(target, []byte("reasoning_end\n"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	store := safety.NewStore()
	store.AddFileSystemGrant(safety.FileSystemPermissionGrant{
		Entry: safety.FileSystemPermissionEntry{
			Path:   safety.FileSystemPermissionPath{Path: externalRoot},
			Access: safety.FileSystemAccessRead,
		},
		Scope: safety.GrantScopeTurn, SessionID: "sid-rg-grant",
		RunID: "run-rg-grant",
	})
	st := NewState(workspace)
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Home:                         home,
		PermissionSnapshot:           store.Snapshot,
		PermissionSnapshotForSession: store.SnapshotForSession,
		Cfg:                          &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	cmd := `rg -n "reasoning_end|reasoning|onReasoning|message_snapshot|op" ` + testkit.ShellQuote(target) + ` | head -400`
	ctx := WithRunID(planModeWriteCtx(home, "sid-rg-grant"), "run-rg-grant")
	out, err := tool.Handle(ctx, `{"command":`+mustJSON(t, cmd)+`}`)
	if err != nil {
		t.Fatalf("read-only rg under a current-run grant should run in plan mode: %v", err)
	}
	if !strings.Contains(out.(string), "reasoning_end") {
		t.Fatalf("unexpected rg output: %s", out)
	}
}

func TestShellToolAllowsGitCCompoundReadOnlyCommandInPlanMode(t *testing.T) {
	home := t.TempDir()
	workspace := t.TempDir()
	gitRoot := t.TempDir()
	if err := exec.Command("git", "-C", gitRoot, "init").Run(); err != nil {
		t.Fatalf("init git fixture: %v", err)
	}
	st := NewState(workspace, gitRoot)
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Home: home,
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	quotedRoot := testkit.ShellQuote(gitRoot)
	cmd := "git -C " + quotedRoot + " status --short && git -C " + quotedRoot + " rev-parse --show-toplevel"
	out, err := tool.Handle(planModeWriteCtx(home, "sid-git-c"), `{"command":`+mustJSON(t, cmd)+`}`)
	if err != nil {
		t.Fatalf("read-only git -C compound command should run in plan mode: %v", err)
	}
	// git prints --show-toplevel with forward slashes even on Windows, and
	// spells the directory the way the filesystem reports it.
	if !strings.Contains(strings.ToLower(out.(string)), strings.ToLower(filepath.ToSlash(testkit.RealPath(t, gitRoot)))) {
		t.Fatalf("unexpected git output: %s", out)
	}
}

func TestShellToolEmitsOutputDeltasWithToolStepID(t *testing.T) {
	st := NewState(t.TempDir())
	var deltas []StepEvent
	st.SetStepHook(func(_ context.Context, evt StepEvent) {
		if evt.Kind == StepKindToolOutputDelta {
			deltas = append(deltas, evt)
		}
	})
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	ctx := WithToolStepID(context.Background(), "shell-step-1")
	if _, err := tool.Handle(ctx, `{"command":"printf live-output"}`); err != nil {
		t.Fatalf("shell Handle: %v", err)
	}
	if len(deltas) == 0 {
		t.Fatal("expected at least one shell output delta")
	}
	var combined strings.Builder
	for _, evt := range deltas {
		if evt.StepID != "shell-step-1" {
			t.Fatalf("delta StepID = %q, want shell-step-1", evt.StepID)
		}
		if evt.ToolName != "shell" {
			t.Fatalf("delta ToolName = %q, want shell", evt.ToolName)
		}
		chunk, _ := evt.Output["chunk"].(string)
		combined.WriteString(chunk)
	}
	if combined.String() != "live-output" {
		t.Fatalf("combined delta output = %q, want live-output", combined.String())
	}
}

// A host with no usable sandbox runs the command instead of refusing it: the
// owner's rule is that a sandbox is used when there is one and skipped when
// there is not (plan 215 §0.1). What the conversation may do was decided before
// this tool ran.
func TestShellToolRunsOnTheHostWhenNoSandboxIsAvailable(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{
			SandboxMode: appcfg.SandboxModeWorkspaceWrite,
		},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	out, err := tool.Handle(context.Background(), `{"command":"printf ran-uncontained"}`)
	if err != nil {
		t.Fatalf("a missing sandbox must not fail the command: %v", err)
	}
	if body, _ := out.(string); !strings.Contains(body, "ran-uncontained") {
		t.Fatalf("result = %q, want the command's own output", body)
	}
}

func TestShellToolPreservesApprovedSandboxBypassForReadOnlyCommand(t *testing.T) {
	t.Setenv("PATH", "")
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	ctx := WithSandboxBypassApproved(context.Background(), true)
	out, err := tool.Handle(ctx, `{"command":"pwd"}`)
	if err != nil {
		t.Fatalf("approved read-only sandbox bypass should run on host: %v", err)
	}
	if !strings.Contains(out.(string), `"exit_code":0`) {
		t.Fatalf("unexpected shell output: %s", out)
	}
}

func TestShellToolActionHookIncludesSandboxPermissions(t *testing.T) {
	skipWithoutSandbox(t)
	st := NewState(t.TempDir())
	var got map[string]any
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		if kind != "shell" {
			t.Fatalf("unexpected action kind %q", kind)
		}
		var ok bool
		got, ok = payload.(map[string]any)
		if !ok {
			t.Fatalf("expected map payload, got %T", payload)
		}
		return "act-shell", true, nil
	})
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	_, err = tool.Handle(context.Background(), `{"command":"touch out.txt","sandbox_permissions":"require_escalated","justification":"write outside the sandbox"}`)
	if err == nil {
		t.Fatalf("expected requires-action error")
	}
	if got["sandbox_permissions"] != "require_escalated" {
		t.Fatalf("action hook must receive sandbox permissions, got %#v", got)
	}
}

// TestShellToolApprovalAmendmentSurvivesCommandRewrite guards the invariant
// that the reusable-prefix amendment proposed by the approval UI (derived from
// the RequiresActionError's ToolInput) validates against the pending action's
// payload. Command rewriting inserts a presentation flag (git --no-pager); if
// the wait record kept the pre-rewrite command while the action payload kept the
// rewritten one, an LLM-supplied prefix_rule matched only one of them and the
// approval was rejected with "approval update does not match the proposed
// command prefix".
func TestShellToolApprovalAmendmentSurvivesCommandRewrite(t *testing.T) {
	skipWithoutSandbox(t)
	st := NewState(t.TempDir())
	var payload map[string]any
	st.SetActionHook(func(ctx context.Context, kind string, p any) (string, bool, error) {
		payload, _ = p.(map[string]any)
		return "act-shell", true, nil
	})
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	_, handleErr := tool.Handle(context.Background(), `{"command":"git -C sub add -A","sandbox_permissions":"require_escalated","justification":"commit inside submodule","prefix_rule":["git","-C","sub","add"]}`)
	var rae *RequiresActionError
	if !errors.As(handleErr, &rae) {
		t.Fatalf("expected requires-action error, got %v", handleErr)
	}
	if payload == nil {
		t.Fatal("action hook did not capture a payload")
	}

	// The action payload must hold the rewritten command that actually runs.
	if got, _ := payload["command"].(string); got != "git --no-pager -C sub add -A" {
		t.Fatalf("action payload command = %q; want the rewritten command", got)
	}
	payloadJSON, _ := json.Marshal(payload)

	// The wait record is populated from the RequiresActionError's ToolInput. It
	// must describe the same command so the amendment agrees on both sides.
	toolInputJSON, _ := json.Marshal(rae.ToolInput)
	suggestion := safety.BuildToolApprovalSuggestion("shell", string(toolInputJSON))
	opts := safety.BuildApprovalDecisionOptions("shell", "shell", string(toolInputJSON))
	var amendment safety.ExecPolicyAmendment
	for _, o := range opts {
		if o.Decision == safety.DecisionAcceptWithExecPolicyAmendment {
			amendment = o.ExecPolicyAmendment
		}
	}
	if len(amendment) == 0 {
		t.Fatalf("expected a reusable-prefix amendment, got suggestion %+v", suggestion)
	}
	// The amendment must stick as the model-intended prefix, rewritten to match
	// the command that actually runs — not collapse to the exact command.
	wantPrefix := []string{"git", "--no-pager", "-C", "sub", "add"}
	if !reflect.DeepEqual([]string(amendment), wantPrefix) {
		t.Fatalf("amendment = %v; want the rewritten prefix %v", amendment, wantPrefix)
	}

	update := safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationSession, Behavior: safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{ToolName: "Bash", CommandPrefix: append([]string(nil), amendment...), BypassSandbox: true}},
	}
	if _, err := ValidateApprovalUpdateForAction("shell", string(payloadJSON), "s1", update); err != nil {
		t.Fatalf("amendment proposed by the approval UI must validate against the action payload: %v", err)
	}
}

func TestShellToolAllowsExplicitUseDefaultWithJustification(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	out, err := tool.Handle(context.Background(), `{"command":"printf hi","sandbox_permissions":"use_default","justification":"explain the command"}`)
	if err != nil {
		t.Fatalf("explicit use_default paired with a justification must run: %v", err)
	}
	if !strings.Contains(out.(string), `"exit_code":0`) {
		t.Fatalf("unexpected shell output: %s", out)
	}
}

func TestShellToolSchemaKeepsEscalationFieldsOptional(t *testing.T) {
	for _, execApprovals := range []bool{true} {
		st := NewState(t.TempDir())
		tool, err := NewShellTool(st, &AgentToolRuntime{
			Cfg: &appcfg.Root{},
		})
		if err != nil {
			t.Fatalf("NewShellTool: %v", err)
		}
		schema := tool.InputSchema()
		props, _ := schema["properties"].(map[string]any)
		required := stringSet(schema["required"])

		// The escalation-only fields must be optional and single-typed — not
		// forced required and not nullable unions — so the model can omit them
		// and weak models don't emit string-encoded arrays.
		just, _ := props["justification"].(map[string]any)
		if got := just["type"]; got != "string" {
			t.Fatalf("execApprovals=%v justification type must be a plain string, got %#v", execApprovals, got)
		}
		if required["justification"] {
			t.Fatalf("execApprovals=%v justification must be optional", execApprovals)
		}

		prefix, _ := props["prefix_rule"].(map[string]any)
		if got := prefix["type"]; got != "array" {
			t.Fatalf("execApprovals=%v prefix_rule type must be a plain array, got %#v", execApprovals, got)
		}
		if _, ok := prefix["items"].(map[string]any); !ok {
			t.Fatalf("execApprovals=%v prefix_rule must declare string items", execApprovals)
		}
		if required["prefix_rule"] {
			t.Fatalf("execApprovals=%v prefix_rule must be optional", execApprovals)
		}

		// command is the one field the shell handler truly requires.
		if !required["command"] {
			t.Fatalf("execApprovals=%v command must be required", execApprovals)
		}
	}
}

func stringSet(raw any) map[string]bool {
	out := map[string]bool{}
	switch v := raw.(type) {
	case []any:
		for _, it := range v {
			if s, ok := it.(string); ok {
				out[s] = true
			}
		}
	case []string:
		for _, s := range v {
			out[s] = true
		}
	}
	return out
}

func TestShellToolRunsWithNullJustification(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	out, err := tool.Handle(context.Background(), `{"command":"printf hi","sandbox_permissions":"use_default","justification":null}`)
	if err != nil {
		t.Fatalf("a null justification must be treated as unset: %v", err)
	}
	if !strings.Contains(out.(string), `"exit_code":0`) {
		t.Fatalf("unexpected shell output: %s", out)
	}
}

func TestShellToolRunsWithStringEncodedPrefixRule(t *testing.T) {
	// Weaker models sometimes emit a string-encoded array for `prefix_rule`
	// (e.g. `"prefix_rule":"[]"`) instead of a real JSON array. The tool call
	// must still run: the empty prefix means "no escalation prefix".
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	for _, prefix := range []string{`"[]"`, `""`} {
		args := `{"command":"printf hi","sandbox_permissions":"use_default","prefix_rule":` + prefix + `}`
		out, err := tool.Handle(context.Background(), args)
		if err != nil {
			t.Fatalf("prefix_rule=%s must be accepted: %v", prefix, err)
		}
		if !strings.Contains(out.(string), `"exit_code":0`) {
			t.Fatalf("prefix_rule=%s unexpected shell output: %s", prefix, out)
		}
	}
}

func TestShellToolTreatsEmptyAdditionalPermissionsAsUnset(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	// An empty object for additional_permissions is its natural "unset" value;
	// under use_default it must not trigger "additional_permissions requires
	// with_additional_permissions".
	out, err := tool.Handle(context.Background(), `{"command":"printf hi","sandbox_permissions":"use_default","additional_permissions":{}}`)
	if err != nil {
		t.Fatalf("empty additional_permissions must be treated as unset: %v", err)
	}
	if !strings.Contains(out.(string), `"exit_code":0`) {
		t.Fatalf("unexpected shell output: %s", out)
	}
}

func TestShellToolRejectsJustificationWithoutSandboxPermissions(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	if _, err := tool.Handle(context.Background(), `{"command":"printf hi","justification":"explain the command"}`); err == nil ||
		!strings.Contains(err.Error(), "requires an explicit") {
		t.Fatalf("omitted sandbox_permissions with a justification must be rejected, got: %v", err)
	}
}

func TestShellToolRejectsFreshSandboxOverrideOutsideOnRequest(t *testing.T) {
	skipWithoutSandbox(t)
	for _, policy := range []safety.ApprovalPolicy{
		{Mode: safety.ApprovalUnlessTrusted},
		{Mode: safety.ApprovalNever},
	} {
		t.Run(string(policy.Mode), func(t *testing.T) {
			st := NewState(t.TempDir())
			called := false
			st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
				called = true
				return "action", true, nil
			})
			tool, err := NewShellTool(st, &AgentToolRuntime{
				Cfg:                &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite},
				PermissionSnapshot: func() safety.Snapshot { return safety.Snapshot{ApprovalPolicy: policy} },
			})
			if err != nil {
				t.Fatal(err)
			}
			_, err = tool.Handle(context.Background(), `{"command":"pwd","sandbox_permissions":"require_escalated","justification":"needs host access"}`)
			if err == nil || !strings.Contains(err.Error(), "approval policy is") {
				t.Fatalf("policy=%+v err=%v", policy, err)
			}
			if called {
				t.Fatal("rejected override must not create an approval")
			}
		})
	}
}

func TestSandboxRetryApprovalPolicy(t *testing.T) {
	cases := []struct {
		policy safety.ApprovalPolicy
		want   bool
	}{
		{policy: safety.ApprovalPolicy{Mode: safety.ApprovalUnlessTrusted}, want: true},
		// A command that cannot work inside the sandbox is exactly what
		// on-request exists to ask about.
		{policy: safety.ApprovalPolicy{Mode: safety.ApprovalOnRequest}, want: true},
		{policy: safety.ApprovalPolicy{Mode: safety.ApprovalNever}},
		// An unset policy is resolved to on-request before it reaches here.
		{policy: safety.ApprovalPolicy{}, want: true},
	}
	for _, tc := range cases {
		if got := sandboxRetryApprovalAllowed(tc.policy); got != tc.want {
			t.Fatalf("policy=%+v got=%v want=%v", tc.policy, got, tc.want)
		}
	}
}

func TestShellToolBuiltinPolicyReturnsRequiresActionWhenApprovalHookExists(t *testing.T) {
	st := NewState(t.TempDir())
	called := false
	st.SetActionHook(func(ctx context.Context, kind string, payload any) (string, bool, error) {
		called = true
		if kind != "shell" {
			t.Fatalf("unexpected action kind %q", kind)
		}
		m, ok := payload.(map[string]any)
		if !ok {
			t.Fatalf("expected payload map, got %T", payload)
		}
		if strings.TrimSpace(m["command"].(string)) != "echo $(whoami)" {
			t.Fatalf("unexpected payload %#v", payload)
		}
		if m["force_tool_approval"] != true || m["approval_reason"] != "dangerous_shell_syntax" {
			t.Fatalf("dangerous shell syntax must force approval, got %#v", payload)
		}
		return "act-shell", true, nil
	})
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	_, err = tool.Handle(context.Background(), `{"command":"echo $(whoami)"}`)
	if err == nil {
		t.Fatalf("expected requires-action error")
	}
	if !called {
		t.Fatal("expected action hook to be called before builtin policy returns")
	}
	var req *RequiresActionError
	if !errors.As(err, &req) || req == nil {
		t.Fatalf("expected RequiresActionError, got %T %v", err, err)
	}
	if req.ActionID != "act-shell" || req.ActionKind != "shell" || req.ToolName != "shell" {
		t.Fatalf("unexpected requires action payload: %+v", req)
	}
}

func TestShellToolBuiltinPolicyRequiresApprovalWhenNoHookExists(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	_, err = tool.Handle(context.Background(), `{"command":"echo $(whoami)"}`)
	if err == nil {
		t.Fatalf("expected approval required error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "shell command requires approval") {
		t.Fatalf("missing approval phrase in %q", msg)
	}
	if !strings.Contains(msg, "echo $(whoami)") {
		t.Fatalf("error should echo command requiring approval, got %q", msg)
	}
}

func TestShellToolBuiltinPolicyRunsAfterApproval(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithApprovedActionID(context.Background(), "act-shell")
	out, err := tool.Handle(ctx, `{"command":"echo $(printf approved)"}`)
	if err != nil {
		t.Fatalf("approved shell command should run: %v", err)
	}
	outText, ok := out.(string)
	if !ok {
		t.Fatalf("expected string tool output, got %T", out)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outText), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if strings.TrimSpace(payload["stdout"].(string)) != "approved" {
		t.Fatalf("unexpected stdout: %#v", payload)
	}
}

func TestShellToolDoesNotInterpretCommandOutputAsSandboxMetadata(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{
			SandboxMode: appcfg.SandboxModeDangerFullAccess,
		},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	out, err := tool.Handle(context.Background(), `{"command":"printf ok; printf '<sandbox_violations>[{\"kind\":\"network\"},{\"kind\":\"write\",\"path\":\"/tmp/x\"}]</sandbox_violations>' >&2"}`)
	if err != nil {
		t.Fatalf("shell handle: %v", err)
	}
	outText, ok := out.(string)
	if !ok {
		t.Fatalf("expected string tool output, got %T", out)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(outText), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if !strings.Contains(payload["stderr"].(string), "<sandbox_violations>") {
		t.Fatalf("stderr was modified: %#v", payload)
	}
	// The sandbox_* operational metadata is telemetry-only noise for the LLM
	// and must not leak into the model-facing result payload.
	for k := range payload {
		if strings.HasPrefix(k, "sandbox_") {
			t.Fatalf("model-facing payload must not contain sandbox_ metadata, found %q: %#v", k, payload)
		}
	}
	if _, present := payload["stdout"]; !present {
		t.Fatalf("payload missing stdout: %#v", payload)
	}
	if _, present := payload["exit_code"]; !present {
		t.Fatalf("payload missing exit_code: %#v", payload)
	}
}

// TestShellToolCancellationPropagatesToOrchestration verifies that when the
// context is cancelled during shell execution, the tool returns a context
// error (context.Canceled or context.DeadlineExceeded) so the orchestration
// layer terminates the run instead of wrapping cancellation as a successful
// shell result.
func TestShellToolCancellationPropagatesToOrchestration(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{
			SandboxMode: appcfg.SandboxModeDangerFullAccess,
		},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() {
		_, err := tool.Handle(ctx, `{"command":"sleep 30"}`)
		errs <- err
	}()

	// Give the command a moment to start.
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("expected cancellation error, got nil")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell tool did not return within 5s after cancellation — " +
			"process tree may not have been killed")
	}
}

// TestShellProfilePlumbsGoCache pins when a profile is worth pointing at the Go
// caches. A profile that can already write the project has a reachable cache; a
// read-only profile has neither, so it needs the grant - but only where a
// sandbox can carry it, since the environment alone would move `go` off the
// warm host caches and onto cold ones.
func TestShellProfilePlumbsGoCache(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	cache := filepath.Join(root, "cache", "go")

	for _, tt := range []struct {
		name           string
		profile        safety.Profile
		sandboxApplied bool
		writableRoots  []string
		cwd            string
		want           bool
	}{
		{name: "workspace-write in sandbox", profile: safety.ProfileWorkspaceWrite, sandboxApplied: true, writableRoots: []string{workspace}, cwd: workspace, want: true},
		{name: "workspace-write on host", profile: safety.ProfileWorkspaceWrite, writableRoots: []string{workspace}, cwd: workspace, want: false},
		{name: "managed with the workspace in sandbox", profile: safety.ProfileManaged, sandboxApplied: true, writableRoots: []string{workspace, cache}, cwd: workspace, want: true},
		{name: "managed with the workspace on host", profile: safety.ProfileManaged, writableRoots: []string{workspace, cache}, cwd: workspace, want: false},
		{name: "managed without the workspace", profile: safety.ProfileManaged, sandboxApplied: true, writableRoots: []string{cache}, cwd: workspace, want: false},
		{name: "managed without any write root", profile: safety.ProfileManaged, sandboxApplied: true, cwd: workspace, want: false},
		{name: "read-only under a sandbox", profile: safety.ProfileReadOnly, sandboxApplied: true, cwd: workspace, want: true},
		{name: "read-only with no sandbox", profile: safety.ProfileReadOnly, cwd: workspace, want: false},
		{name: "unknown profile", profile: safety.Profile("nonsense"), sandboxApplied: true, cwd: workspace, want: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := shellProfilePlumbsGoCache(tt.profile, tt.sandboxApplied, tt.writableRoots, tt.cwd); got != tt.want {
				t.Fatalf("shellProfilePlumbsGoCache = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestShellAttemptEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "LANG=C"}
	cache := []string{"GOCACHE=/tmp/cache", "GOMODCACHE=/tmp/mod"}

	for _, tt := range []struct {
		name      string
		sandboxed bool
		want      []string
	}{
		{name: "sandbox appends cache", sandboxed: true, want: []string{"PATH=/usr/bin", "LANG=C", "GOCACHE=/tmp/cache", "GOMODCACHE=/tmp/mod"}},
		{name: "host keeps base only", sandboxed: false, want: []string{"PATH=/usr/bin", "LANG=C"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := shellAttemptEnv(base, cache, tt.sandboxed)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("shellAttemptEnv = %#v, want %#v", got, tt.want)
			}
			got[0] = "mutated"
			if base[0] != "PATH=/usr/bin" {
				t.Fatal("shellAttemptEnv modified the base environment")
			}
		})
	}
}

func TestHostShellDoesNotUseIsolatedGoCache(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}

	for _, tt := range []struct {
		name  string
		perms safety.SandboxPermissions
		cfg   *appcfg.Root
	}{
		{
			name:  "danger-full-access",
			perms: safety.SandboxPermissionsUseDefault,
			cfg:   &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
		},
		{
			name:  "require-escalated",
			perms: safety.SandboxPermissionsRequireEscalated,
			cfg:   &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			workspace := t.TempDir()
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, "go.mod"), []byte("module example.test/hostcache\\n\\ngo 1.22\\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			rt := &AgentToolRuntime{
				Home:          home,
				WorkspaceRoot: workspace,
				Cfg:           tt.cfg,
			}
			got, err := runSandboxedShellCommand(context.Background(), NewState(workspace), rt, sandboxedShellRequest{
				command:            "go env GOCACHE GOMODCACHE",
				cwd:                workspace,
				profile:            safety.ProfileWorkspaceWrite,
				sandboxPermissions: tt.perms,
			})
			if err != nil {
				t.Fatalf("host shell command: %v", err)
			}
			var result struct {
				Stdout   string `json:"stdout"`
				ExitCode int    `json:"exit_code"`
			}
			if err := json.Unmarshal([]byte(got), &result); err != nil {
				t.Fatalf("decode shell result %q: %v", got, err)
			}
			cacheRoot := filepath.Join(home, "cache", "go")
			if result.ExitCode != 0 || strings.Contains(result.Stdout, cacheRoot) {
				t.Fatalf("host command used isolated cache: exit=%d stdout=%q cacheRoot=%q", result.ExitCode, result.Stdout, cacheRoot)
			}
			if _, err := os.Stat(cacheRoot); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("isolated cache root was created: stat=%v path=%q", err, cacheRoot)
			}
		})
	}
}

// A read-only worker's write exceptions are the structured grants it was given,
// and nothing else: the read-only profile backend consumes no writable path slice
// unless the request is promoted to managed with that set as its whole policy.
func TestPromoteReadOnlyWriteScopeStatesItsOwnWriteSet(t *testing.T) {
	cwd := t.TempDir()
	cache := t.TempDir()

	t.Run("promotes and keeps the project readable", func(t *testing.T) {
		req := sandboxedShellRequest{profile: safety.ProfileReadOnly, cwd: cwd}
		allowRead := promoteReadOnlyWriteScope(&req, []string{cache}, nil)
		if req.profile != safety.ProfileManaged {
			t.Fatalf("profile = %q, want %q after the promotion", req.profile, safety.ProfileManaged)
		}
		if !req.exclusiveWritablePaths {
			t.Fatal("a promoted request must state its write set as the whole policy")
		}
		found := false
		for _, root := range allowRead {
			if root == cwd {
				found = true
			}
		}
		if !found {
			t.Fatalf("promoted request lost the working directory it was granted in: %v", allowRead)
		}
	})

	t.Run("without exceptions the profile stays read-only", func(t *testing.T) {
		req := sandboxedShellRequest{profile: safety.ProfileReadOnly, cwd: cwd}
		if allowRead := promoteReadOnlyWriteScope(&req, nil, []string{"/somewhere"}); len(allowRead) != 1 {
			t.Fatalf("allowRead = %v, want it untouched", allowRead)
		}
		if req.profile != safety.ProfileReadOnly || req.exclusiveWritablePaths {
			t.Fatalf("a request with nothing to write was promoted: %q exclusive=%v", req.profile, req.exclusiveWritablePaths)
		}
	})

	t.Run("leaves other profiles alone", func(t *testing.T) {
		for _, profile := range []safety.Profile{safety.ProfileWorkspaceWrite, safety.ProfileManaged} {
			req := sandboxedShellRequest{profile: profile, cwd: cwd}
			promoteReadOnlyWriteScope(&req, []string{cache}, nil)
			if req.profile != profile || req.exclusiveWritablePaths {
				t.Fatalf("profile %q was rewritten to %q exclusive=%v", profile, req.profile, req.exclusiveWritablePaths)
			}
		}
	})
}

func TestMaybePruneGoCachesRemovesReadOnlyNestedModuleCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permissions are not portable to Windows")
	}

	base := t.TempDir()
	active := filepath.Join(base, "active")
	stale := filepath.Join(base, "stale")
	if err := os.MkdirAll(filepath.Join(active, "mod"), 0o700); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(stale, "pkg", "module", "@v")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "go.mod"), []byte("module example.test/stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-(goCacheTTL + time.Hour))
	for _, path := range []string{
		stale,
		filepath.Join(stale, "pkg"),
		filepath.Join(stale, "pkg", "module"),
		nested,
	} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{
		filepath.Join(stale, "pkg"),
		filepath.Join(stale, "pkg", "module"),
		nested,
	} {
		if err := os.Chmod(path, 0o555); err != nil {
			t.Fatal(err)
		}
	}

	maybePruneGoCaches(base, "active")

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale cache still exists: %v", err)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("active cache was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(base, ".last-prune")); err != nil {
		t.Fatalf("successful prune did not create marker: %v", err)
	}
}

func TestRemoveGoCacheDirHandlesReadOnlyQuotaCandidate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix directory permissions are not portable to Windows")
	}

	base := t.TempDir()
	candidate := filepath.Join(base, "quota-candidate")
	nested := filepath.Join(candidate, "nested")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "blob"), []byte("cache"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nested, 0o555); err != nil {
		t.Fatal(err)
	}

	if err := removeGoCacheDir(candidate); err != nil {
		t.Fatalf("removeGoCacheDir: %v", err)
	}
	if _, err := os.Stat(candidate); !os.IsNotExist(err) {
		t.Fatalf("read-only quota candidate still exists: %v", err)
	}
}

// TestShellOutputDeltasCarryTheCallsStart pins that a call's start travels
// with the call's context: the deltas a handler emits while it runs carry the
// start the dispatcher recorded, not one derived from the step id.
func TestShellOutputDeltasCarryTheCallsStart(t *testing.T) {
	st := NewState(t.TempDir())
	var deltas []StepEvent
	st.SetStepHook(func(_ context.Context, evt StepEvent) {
		if evt.Kind == StepKindToolOutputDelta {
			deltas = append(deltas, evt)
		}
	})
	shell, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	start := time.Now().Add(-42 * time.Second).Round(time.Millisecond)
	ctx := WithToolStepStartedAt(WithToolStepID(context.Background(), "shell-step-clock"), start)
	if _, err := shell.Handle(ctx, `{"command":"printf live-output"}`); err != nil {
		t.Fatalf("shell Handle: %v", err)
	}
	if len(deltas) == 0 {
		t.Fatal("expected at least one shell output delta")
	}
	for _, evt := range deltas {
		if !evt.StartedAt.Equal(start) {
			t.Fatalf("delta StartedAt = %v, want the call's start %v", evt.StartedAt, start)
		}
	}
}

func TestShellNotifiesCodeIntel(t *testing.T) {
	// A finished command may have changed files the edit tools never saw, so
	// the runtime is told once per command — after the result is in hand, and
	// even when the command failed (its files may still have changed).
	st := NewState(t.TempDir())
	stub := &editDiagStub{}
	shell, err := NewShellTool(st, &AgentToolRuntime{
		Cfg:       &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
		CodeIntel: stub,
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	if _, err := shell.Handle(context.Background(), `{"command":"printf hi"}`); err != nil {
		t.Fatalf("shell Handle: %v", err)
	}
	if stub.runShells != 1 {
		t.Fatalf("DidRunShell calls=%d want 1", stub.runShells)
	}
	if _, err := shell.Handle(context.Background(), `{"command":"false"}`); err != nil {
		t.Fatalf("failing command must not fail the tool: %v", err)
	}
	if stub.runShells != 2 {
		t.Fatalf("DidRunShell calls after failure=%d want 2", stub.runShells)
	}
	// No runtime wired: nothing to notify, and nothing may panic.
	plain, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	if _, err := plain.Handle(context.Background(), `{"command":"printf hi"}`); err != nil {
		t.Fatalf("shell Handle without code intel: %v", err)
	}
	if stub.runShells != 2 {
		t.Fatalf("stub must stay untouched, calls=%d", stub.runShells)
	}
}

// resolvedWorkingDir returns the symlink-resolved form so a comparison does not
// depend on whether the platform reports a temp directory by its physical path.
func resolvedWorkingDir(t *testing.T, p string) string {
	t.Helper()
	p = nativeTestPath(p)
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return filepath.Clean(p)
	}
	return r
}

// nativeTestPath turns the POSIX spelling a Git Bash command prints
// ("/c/Users/...") back into the native path it names. Tests compare a shell's
// own `pwd`/`$HOME` output with a Go path; the shell writes its namespace, and
// on Windows that is the MSYS mount prefix. MSYS mounts the user's temp
// directory on /tmp as well, so a project under it is printed as "/tmp/...".
func nativeTestPath(p string) string {
	p = strings.TrimSpace(p)
	if runtime.GOOS != "windows" || !strings.HasPrefix(p, "/") {
		return p
	}
	if p == "/tmp" || strings.HasPrefix(p, "/tmp/") {
		// Only where that is what /tmp holds: with no temp directory mounted
		// there it is an ordinary directory of the MSYS root instead.
		if native := filepath.Join(os.TempDir(), filepath.FromSlash(strings.TrimPrefix(p, "/tmp"))); fileExists(native) {
			return native
		}
	}
	if len(p) < 3 || p[2] != '/' {
		return p
	}
	drive := p[1]
	if drive >= 'a' && drive <= 'z' {
		drive -= 'a' - 'A'
	}
	if drive < 'A' || drive > 'Z' {
		return p
	}
	return string(drive) + ":\\" + strings.ReplaceAll(p[3:], "/", "\\")
}

// TestShellToolRunsInSessionWorkingDir pins that the shell's working directory
// is the session project root carried on the context, not the process
// directory a gateway serves many projects from.
func TestShellToolRunsInSessionWorkingDir(t *testing.T) {
	home := t.TempDir()
	projectDir := t.TempDir()
	st := NewState(projectDir)
	tl, err := NewShellTool(st, &AgentToolRuntime{
		Home: home,
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithProjectRoot(context.Background(), projectDir)
	out, err := tl.Handle(ctx, `{"command":"pwd"}`)
	if err != nil {
		t.Fatalf("shell pwd: %v", err)
	}
	raw, _ := out.(string)
	var parsed struct {
		Stdout string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatalf("decode shell output %q: %v", raw, err)
	}
	got := strings.TrimSpace(parsed.Stdout)
	if got == "" {
		t.Fatalf("empty pwd output: %q", raw)
	}
	if resolvedWorkingDir(t, got) != resolvedWorkingDir(t, projectDir) {
		t.Fatalf("shell ran in %q, want the session working dir %q", got, projectDir)
	}
}

// TestWriteFileRelativePathResolvesAgainstWorkingDir pins that a relative model
// path lands under the session project root rather than the process directory.
func TestWriteFileRelativePathResolvesAgainstWorkingDir(t *testing.T) {
	projectDir := t.TempDir()
	st := NewState(projectDir)
	st.SetPrimaryWorkspaceBoundary("", projectDir, nil)
	tl, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatalf("NewFileWriteTool: %v", err)
	}
	ctx := WithProjectRoot(context.Background(), projectDir)
	if _, err := tl.Handle(ctx, `{"file_path":"x.txt","content":"hello"}`); err != nil {
		t.Fatalf("write_file relative: %v", err)
	}
	target := filepath.Join(projectDir, "x.txt")
	body, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("expected relative write at %s: %v", target, err)
	}
	if string(body) != "hello" {
		t.Fatalf("content=%q want hello", body)
	}
}

// TestPathGrantedMatchesRelativeGrantAgainstWorkingDir pins that a relative
// grant path is matched against the cwd the caller passes (the session working
// directory), not the process directory.
func TestPathGrantedMatchesRelativeGrantAgainstWorkingDir(t *testing.T) {
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(projectDir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := safety.NewStore()
	safety.ApplyUpdate(store, safety.PermissionUpdate{
		Type: safety.UpdateAddPermissionGrants, Destination: safety.DestinationSession, SessionID: "s",
		FileSystemGrants: []safety.FileSystemPermissionGrant{{
			Entry: safety.FileSystemPermissionEntry{
				Path:   safety.FileSystemPermissionPath{Path: "notes"},
				Access: safety.FileSystemAccessWrite,
			},
			Scope: safety.GrantScopeSession,
		}},
	})
	st := NewState(projectDir)
	st.SetRuntimeValue("permission_snapshot_for_session", store.SnapshotForSession)

	target := filepath.Join(projectDir, "notes", "a.txt")
	if !st.PathGranted(target, safety.FileSystemAccessWrite, "s", "", projectDir) {
		t.Fatalf("relative grant must match a path under the working dir")
	}
	if st.PathGranted(target, safety.FileSystemAccessWrite, "s", "", t.TempDir()) {
		t.Fatalf("relative grant must not match a path under a different dir")
	}
}

// shellSandboxProfile decides the shell's filesystem boundary, and a custom
// subagent's "read only" is configuration rather than a type name: without the
// policy on its context, one `sed -i` would edit the project the policy exists
// to protect.
func TestShellSandboxProfileKeepsACustomReadOnlySubagentReadOnly(t *testing.T) {
	ctx := WithSubagentType(context.Background(), "db-inspector")
	ctx = WithSubagentToolPolicy(ctx, SubagentToolPolicy{Mode: appcfg.SubagentToolsReadOnly})

	profile, approved := shellSandboxProfile(ctx)
	if profile != safety.ProfileReadOnly || approved {
		t.Fatalf("profile = %v approved = %v, want a read-only shell without an approval", profile, approved)
	}
}

func TestShellSandboxProfileAllowsWritesForACustomEditingSubagent(t *testing.T) {
	ctx := WithSubagentType(context.Background(), "db-inspector")
	ctx = WithSubagentToolPolicy(ctx, SubagentToolPolicy{Mode: appcfg.SubagentToolsEdit})

	profile, approved := shellSandboxProfile(ctx)
	if profile != safety.ProfileWorkspaceWrite || approved {
		t.Fatalf("profile = %v approved = %v, want a workspace-write shell", profile, approved)
	}
}

// A pick policy is read-only exactly when the chosen set leaves write_file out:
// the shell follows the same policy the file tools already obey.
func TestShellSandboxProfileFollowsAPickPolicy(t *testing.T) {
	for _, tt := range []struct {
		name    string
		allowed []string
		want    safety.Profile
	}{
		{name: "pick without write_file", allowed: []string{"read_file", "shell"}, want: safety.ProfileReadOnly},
		{name: "pick with write_file", allowed: []string{"read_file", "write_file", "shell"}, want: safety.ProfileWorkspaceWrite},
	} {
		t.Run(tt.name, func(t *testing.T) {
			allowed := make(map[string]struct{}, len(tt.allowed))
			for _, name := range tt.allowed {
				allowed[name] = struct{}{}
			}
			ctx := WithSubagentType(context.Background(), "db-inspector")
			ctx = WithSubagentToolPolicy(ctx, SubagentToolPolicy{Mode: appcfg.SubagentToolsPick, Allowed: allowed})

			if profile, _ := shellSandboxProfile(ctx); profile != tt.want {
				t.Fatalf("profile = %v, want %v", profile, tt.want)
			}
		})
	}
}

// The policy check above must not move the built-in types: their boundary still
// comes from the static table, and a context that carries no policy keeps
// answering exactly as it did before custom subagents existed. Plan and the plan
// review run under the session's own profile: their restraint is instruction,
// not the sandbox (owner ruling 2026-11-30).
func TestShellSandboxProfilePinsBuiltInTypes(t *testing.T) {
	for _, tt := range []struct {
		name    string
		subtype string
		want    safety.Profile
	}{
		{name: "explore", subtype: "explore", want: safety.ProfileReadOnly},
		{name: "verification", subtype: "verification", want: safety.ProfileReadOnly},
		{name: "plan", subtype: "plan", want: safety.ProfileWorkspaceWrite},
		{name: "plan-reviewer", subtype: "plan-reviewer", want: safety.ProfileWorkspaceWrite},
		{name: "general-purpose", subtype: "general-purpose", want: safety.ProfileWorkspaceWrite},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := WithSubagentType(context.Background(), tt.subtype)
			if profile, _ := shellSandboxProfile(ctx); profile != tt.want {
				t.Fatalf("profile = %v, want %v", profile, tt.want)
			}
		})
	}
}

// The whole point of classifying a network failure as a sandbox denial is that
// the person is asked whether the command may run outside the sandbox. This is
// the real path, end to end: a live sandbox with no network, the shell tool's
// own decision, and the approval request the conversation renders as a card.
func TestShellToolAsksToLeaveTheSandboxWhenTheNetworkIsBlocked(t *testing.T) {
	if os.Getenv("FOREBRAIN_SANDBOXRT_INTEGRATION") != "1" {
		t.Skip("set FOREBRAIN_SANDBOXRT_INTEGRATION=1 to run the live sandbox check")
	}
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	cfg.SandboxWorkspaceWrite.NetworkAccess = appcfg.BoolPtr(false)
	if st := safety.NewManager().Status(cfg); !st.EffectiveEnabled {
		t.Skipf("no sandbox backend on this machine: %s", st.UnavailableReason)
	}
	home := t.TempDir()
	state := NewState(home)
	var asked map[string]any
	state.SetActionHook(func(_ context.Context, kind string, payload any) (string, bool, error) {
		if kind != "shell" {
			t.Fatalf("action kind = %q, want shell", kind)
		}
		asked, _ = payload.(map[string]any)
		// pending: the run parks on the question, which is the card.
		return "act-network-retry", true, nil
	})
	shellTool, err := NewShellTool(state, &AgentToolRuntime{Home: home, Cfg: cfg})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	// The shape the model writes: the shell chain absorbs the exit status.
	command := "curl -sS -m 4 -o /dev/null https://example.com || echo NETFAIL"
	_, err = shellTool.Handle(context.Background(), `{"command":`+mustJSON(t, command)+`}`)
	var rae *RequiresActionError
	if !errors.As(err, &rae) {
		t.Fatalf("expected an approval request for the blocked network, got %T %v", err, err)
	}
	if asked == nil {
		t.Fatal("no approval payload was raised")
	}
	reason, _ := asked["sandbox_denial_reason"].(string)
	if !strings.Contains(reason, "Could not resolve host") {
		t.Fatalf("approval reason = %q, want the resolver failure line", reason)
	}
}

func TestShellToolShowsTheFilesACommandChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	// Not parallel: the run chdirs and the shell-diff registry is process-wide.
	root := t.TempDir()
	t.Chdir(root)
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "t@t")
	gitRun("config", "user.name", "t")
	mustWriteFile(t, filepath.Join(root, "a.txt"), "a\n")
	gitRun("add", "-A")
	gitRun("commit", "-qm", "init")
	topOut, err := exec.Command("git", "-C", root, "rev-parse", "--show-toplevel").CombinedOutput()
	if err != nil {
		t.Fatalf("resolve toplevel: %v", err)
	}
	t.Cleanup(func() { forgetShellDiffRepo(strings.TrimSpace(string(topOut))) })

	st := NewState(root)
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: t.TempDir(),
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())

	heredoc := "cat > note.txt <<'EOF'\nhello\nEOF"
	out, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, heredoc)+`}`)
	if err != nil {
		t.Fatalf("heredoc command: %v", err)
	}
	if strings.Contains(out.(string), "shell_edit_diff") {
		t.Fatal("the model-facing result must not carry the snapshot diff")
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("shell completion was not captured")
	}
	diff, ok := DecodeShellEditDiff(completion.Output["shell_edit_diff"])
	if !ok || len(diff.Files) != 1 {
		t.Fatalf("shell_edit_diff = %#v ok=%v, want one file", completion.Output["shell_edit_diff"], ok)
	}
	if f := diff.Files[0]; f.Status != "created" || filepath.Base(f.Path) != "note.txt" || f.DisplayPath != "note.txt" {
		t.Fatalf("note.txt entry = %+v", f)
	}
	facts := BuildCardFacts(StepEvent{Kind: StepKindToolCompleted, ToolName: "shell", Output: completion.Output})
	if facts.Result == nil || facts.Result.Shell == nil || len(facts.Result.Shell.Files) != 1 {
		t.Fatalf("shell facts lost the changed file: %+v", facts.Result)
	}
	if f := facts.Result.Shell.Files[0]; f.Verb != "Created" || f.Path != "note.txt" || f.Added != 1 || f.Deleted != 0 {
		t.Fatalf("shell facts file = %+v", f)
	}
	if meta := facts.Result.Shell.OutputMeta; meta != nil {
		if _, leaked := meta["shell_edit_diff"]; leaked {
			t.Fatalf("output metadata must not replay the snapshot diff: %+v", meta)
		}
	}

	writeCmd := `python3 -c "open('a.txt','w').write('a\nB\n')"`
	if _, err := exec.LookPath("python3"); err != nil {
		writeCmd = `printf 'a\nB\n' > a.txt`
	}
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, writeCmd)+`}`); err != nil {
		t.Fatalf("write command: %v", err)
	}
	completion, ok = ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("second shell completion was not captured")
	}
	diff, ok = DecodeShellEditDiff(completion.Output["shell_edit_diff"])
	if !ok || len(diff.Files) != 1 {
		t.Fatalf("second shell_edit_diff = %#v ok=%v, want one file", completion.Output["shell_edit_diff"], ok)
	}
	if f := diff.Files[0]; f.Status != "updated" || filepath.Base(f.Path) != "a.txt" {
		t.Fatalf("a.txt entry = %+v", f)
	}

	// A read-only command never watches the repository.
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, "cat note.txt")+`}`); err != nil {
		t.Fatalf("read-only command: %v", err)
	}
	completion, ok = ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("read-only completion was not captured")
	}
	if _, has := completion.Output["shell_edit_diff"]; has {
		t.Fatalf("read-only command must not carry shell_edit_diff: %#v", completion.Output["shell_edit_diff"])
	}
}

// The model's copy of a shell result is compressed to save its context, while
// the completion output the surfaces draw the card from keeps what the command
// actually printed (owner 2026-10-25). The make filter strips the make[N]:
// progress lines, so a make run is where the two copies visibly diverge: at
// the moment the card settles it must not swap the streamed lines for the
// compressed text.
func TestShellToolCardKeepsTheOriginalOutputWhenTheModelGetsItCompressed(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skipf("make not available: %v", err)
	}
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "Makefile"), "all:\n"+
		"\t@echo \"make[1]: Entering directory '/tmp/app'\"\n"+
		"\t@for i in $$(seq 1 400); do echo \"make[2]: progress step xxxxxxxxxxxxxxxx [ OK ]\"; done\n"+
		"\t@echo \"ERROR: src/api.c:42:18: error: expected ';' before '}' token\"\n"+
		"\t@echo \"make[1]: Leaving directory '/tmp/app'\"\n")
	t.Chdir(root)
	ResetCompressors()
	defer ResetCompressors()

	shellTool, err := NewShellTool(NewState(root), &AgentToolRuntime{
		WorkspaceRoot: root,
		Cfg:           &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	out, err := shellTool.Handle(ctx, `{"command":"make"}`)
	if err != nil {
		t.Fatalf("tool handle: %v", err)
	}

	// The model's result is the compressed one: noise gone, error kept.
	var model map[string]any
	if err := json.Unmarshal([]byte(out.(string)), &model); err != nil {
		t.Fatalf("decode model result: %v", err)
	}
	modelStdout, _ := model["stdout"].(string)
	if strings.Contains(modelStdout, "progress step") {
		t.Fatalf("model stdout must not carry the compressed-away noise:\n%s", modelStdout)
	}
	if !strings.Contains(modelStdout, "ERROR: src/api.c:42:18") {
		t.Fatalf("model stdout must keep the error line:\n%s", modelStdout)
	}
	if _, ok := model["output_compression"]; !ok {
		t.Fatalf("model result must carry output_compression: %#v", model)
	}

	// The completion output keeps the original stdout for the card.
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("shell completion was not captured")
	}
	surfaceStdout, _ := completion.Output["stdout"].(string)
	if !strings.Contains(surfaceStdout, "progress step") || !strings.Contains(surfaceStdout, "ERROR: src/api.c:42:18") {
		t.Fatalf("completion stdout must be the original output:\n%s", surfaceStdout)
	}
	if _, ok := completion.Output["output_compression"]; !ok {
		t.Fatalf("completion must still carry output_compression: %#v", completion.Output)
	}
	compressedBytes, _ := completion.Output["stdout_compressed_bytes"].(int)
	if compressedBytes >= len(surfaceStdout) {
		t.Fatalf("stdout_compressed_bytes = %d, want < len(original) = %d", compressedBytes, len(surfaceStdout))
	}

	// The card body the surfaces draw comes from the completion output, so it
	// shows the original lines too.
	facts := BuildCardFacts(StepEvent{
		Kind:     StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "make"},
		Output:   completion.Output,
	})
	if facts.Result == nil || facts.Result.Shell == nil || !strings.Contains(facts.Result.Shell.Stdout, "progress step") {
		t.Fatalf("shell facts must show the original output: %+v", facts.Result)
	}
}

// TestBatchShellBoundary pins the boundary a batch task's shell command is
// assembled from, without needing an OS sandbox (plans/216 §3.1): the task's
// directory is the whole write set, the whole filesystem is readable except the
// Forebrain home and a project root outside it, and the task's workspace plus
// the project's skill directories are the exceptions carved back out of those
// denials. The merge that turns the boundary into the request a backend
// receives is pinned by pkg/safety's
// TestDenyListRequestKeepsItsBoundaryAcrossTheMerge.
func TestBatchShellBoundary(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "project")
	workspace := filepath.Join(outside, "tasks", "T", "1")
	home := filepath.Join(base, "home")
	siblingWorkspace := filepath.Join(outside, "tasks", "T", "2")
	globalSkill := filepath.Join(home, "skills", "demo")
	projectSkill := filepath.Join(outside, ".forebrain", "skills")
	crossToolSkill := filepath.Join(base, "user", ".claude", "skills")

	// The project root lives outside the Forebrain home: both trees are denied.
	boundary := NewBatchBoundary(workspace, outside, home, []string{globalSkill, projectSkill, crossToolSkill})
	if want := []string{workspace}; !reflect.DeepEqual(boundary.Writable, want) {
		t.Fatalf("writable = %#v, want %#v", boundary.Writable, want)
	}
	if len(boundary.Denied) != 2 || boundary.Denied[0] != home || boundary.Denied[1] != outside {
		t.Fatalf("denied = %#v, want the home and the project root", boundary.Denied)
	}
	// The workspace, the home's skills and the project's own skills are the
	// exceptions; a skill root outside every denied root needs none.
	wantReadable := []string{workspace, globalSkill, projectSkill}
	if !reflect.DeepEqual(boundary.Readable, wantReadable) {
		t.Fatalf("readable = %#v, want %#v", boundary.Readable, wantReadable)
	}
	for _, denied := range []string{
		filepath.Join(home, "state", "forebrain.state.sqlite"),
		filepath.Join(home, "forebrain.yaml"),
		siblingWorkspace,
		filepath.Join(outside, "README.md"),
	} {
		if !boundary.DeniesRead(denied) {
			t.Fatalf("%s must not be readable", denied)
		}
	}
	for _, readable := range []string{
		workspace,
		filepath.Join(workspace, "outputs", "a.txt"),
		globalSkill,
		projectSkill,
		crossToolSkill,
		"/etc/hosts",
		filepath.Join(base, "user", ".npmrc"),
	} {
		if boundary.DeniesRead(readable) {
			t.Fatalf("%s must stay readable", readable)
		}
	}
	// A walk prunes the denied subtrees it can skip and keeps walking the
	// ancestors of an exception, so the workspace stays reachable.
	if boundary.PrunesReadDir(filepath.Join(home, "state")) != true {
		t.Fatal("a denied directory with no exception beneath it is prunable")
	}
	if boundary.PrunesReadDir(home) {
		t.Fatal("the home holds the skills, so a walk of it must continue")
	}
	if boundary.PrunesReadDir(outside) {
		t.Fatal("the project root holds the workspace, so a walk of it must continue")
	}

	// A project root inside the Forebrain home is covered by the home's denial:
	// one root, not two overlapping ones.
	homeProject := filepath.Join(home, "workspace", "projects", "p")
	inside := NewBatchBoundary(filepath.Join(homeProject, "tasks", "T", "1"), homeProject, home, nil)
	if len(inside.Denied) != 1 || inside.Denied[0] != home {
		t.Fatalf("denied = %#v, want only the home", inside.Denied)
	}

	// YOLO and danger-full-access are an operator's choices for an interactive
	// session, and neither may lift a contained batch task's sandbox.
	t.Setenv("FOREBRAIN_YOLO", "1")
	contained := batchSandboxConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}, true)
	if contained.SandboxMode != appcfg.SandboxModeWorkspaceWrite {
		t.Fatalf("batch config = %+v, want workspace-write", contained)
	}
	if contained.DangerFullAccessEnabled() {
		t.Fatal("a contained batch task's config must never be danger-full-access")
	}
	// Open — no sandbox on this machine, or the project turned its switch off —
	// it is forced the other way, so the config cannot quietly contain a task
	// the owner ruled must run.
	open := batchSandboxConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}, false)
	if !open.DangerFullAccessEnabled() {
		t.Fatalf("an open batch task's config = %+v, want danger-full-access", open)
	}
}

// TestBatchCacheEnv pins where a contained task's package managers cache
// (plans/216 §3.1): inside the task's own workspace, because the real home is
// denied across its boundary.
func TestBatchCacheEnv(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "tasks", "T", "1")
	cache := filepath.Join(workspace, ".cache")
	want := map[string]string{
		"XDG_CACHE_HOME":       cache,
		"npm_config_cache":     filepath.Join(cache, "npm"),
		"npm_config_store_dir": filepath.Join(cache, "pnpm"),
		"PIP_CACHE_DIR":        filepath.Join(cache, "pip"),
		"UV_CACHE_DIR":         filepath.Join(cache, "uv"),
		"GOCACHE":              filepath.Join(cache, "go-build"),
		"GOMODCACHE":           filepath.Join(cache, "go-mod"),
		"GOPATH":               filepath.Join(cache, "go"),
		"YARN_CACHE_FOLDER":    filepath.Join(cache, "yarn"),
	}
	env := batchCacheEnv(workspace)
	if len(env) != len(want) {
		t.Fatalf("env = %#v, want %d entries", env, len(want))
	}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("malformed entry %q", entry)
		}
		if want[key] != value {
			t.Fatalf("%s = %q, want %q", key, value, want[key])
		}
	}
}

// TestBatchRealHomeConfigEnv pins which user-level configuration a batch task
// keeps sight of, and the reasons a pointer is withheld: the file is not
// there, the task's boundary cannot read it (plans/235), and the task is not
// contained on the host at all (plans/241).
func TestBatchRealHomeConfigEnv(t *testing.T) {
	base := t.TempDir()
	workspace := filepath.Join(base, "project", "tasks", "T", "1")
	project := filepath.Join(base, "project")
	forebrainHome := filepath.Join(base, "forebrain-home")
	userHome := filepath.Join(base, "user-home")
	configDir := filepath.Join(base, "user-config")
	gitconfig := filepath.Join(userHome, ".gitconfig")
	npmrc := filepath.Join(userHome, ".npmrc")
	goenv := filepath.Join(configDir, "go", "env")
	for _, dir := range []string{workspace, userHome, filepath.Join(configDir, "go")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for path, body := range map[string]string{
		gitconfig: "[user]\n\tname = Batch\n",
		npmrc:     "registry=https://registry.example\n",
		goenv:     "GOPRIVATE=corp.example\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	boundary := NewBatchBoundary(workspace, project, forebrainHome, nil)
	want := map[string]string{
		"GIT_CONFIG_GLOBAL":     gitconfig,
		"NPM_CONFIG_USERCONFIG": npmrc,
		"GOENV":                 goenv,
	}
	env := batchRealHomeConfigEnv(userHome, configDir, boundary, true)
	if len(env) != len(want) {
		t.Fatalf("env = %#v, want %d pointers (pip.conf does not exist here)", env, len(want))
	}
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("malformed entry %q", entry)
		}
		if want[key] != value {
			t.Fatalf("%s = %q, want %q", key, value, want[key])
		}
		if _, statErr := os.Stat(value); statErr != nil {
			t.Fatalf("%s names %q, which does not exist: %v", key, value, statErr)
		}
	}
	// A user home the boundary denies is not named: the task would only fail
	// on the read, one confusing step later.
	deniedHome := filepath.Join(forebrainHome, "user-home")
	if err := os.MkdirAll(deniedHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(deniedHome, ".gitconfig"), []byte("[user]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := batchRealHomeConfigEnv(deniedHome, "", boundary, true); len(got) != 0 {
		t.Fatalf("a denied home produced pointers: %#v", got)
	}
	// No home to point at, no pointer.
	if got := batchRealHomeConfigEnv("", "", boundary, true); len(got) != 0 {
		t.Fatalf("an empty home produced pointers: %#v", got)
	}
	// An uncontained task runs on the host with full access, so the same
	// pointers would be write paths into the operator's real home (plans/241).
	if got := batchRealHomeConfigEnv(userHome, configDir, boundary, false); len(got) != 0 {
		t.Fatalf("an uncontained task was handed configuration pointers: %v", got)
	}
}

// TestBatchShellRejectsEscalationRequests pins that a batch task cannot ask for
// more than its sandbox: the refusal happens before any command runs, so a
// model that reaches for the escalation fields learns they do not work
// (plans/150).
func TestBatchShellRejectsEscalationRequests(t *testing.T) {
	workspace := filepath.Join(t.TempDir(), "tasks", "T", "1")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(workspace, "escalated.txt")
	shellTool, err := NewShellTool(NewState(workspace), &AgentToolRuntime{Cfg: &appcfg.Root{}})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithBatchBoundary(context.Background(), NewBatchBoundary(workspace, filepath.Dir(workspace), "", nil))
	for _, input := range []map[string]any{
		{"command": "echo x > escalated.txt", "sandbox_permissions": "require_escalated"},
		{"command": "echo x > escalated.txt", "sandbox_permissions": "with_additional_permissions",
			"additional_permissions": map[string]any{"file_system": map[string]any{"entries": []any{}}}},
	} {
		raw, _ := json.Marshal(input)
		if _, err := shellTool.Handle(ctx, string(raw)); err == nil {
			t.Fatalf("batch shell accepted %v", input)
		}
		if _, statErr := os.Stat(probe); statErr == nil {
			t.Fatalf("batch shell ran a refused escalation request: %v", input)
		}
	}
}

// A machine without a sandbox runs a batch task's command rather than refusing
// it, and still asks nobody: the task's posture is no approvals (owner
// 2026-10-31, plan 215 §3.5). What the task may reach is the permission
// engine's and the request boundary's business, not this tool's.
func TestBatchShellRunsWithoutASandboxAndAsksNobody(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	workspace := filepath.Join(t.TempDir(), "tasks", "T", "1")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	st := NewState(workspace)
	var asks atomic.Int32
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		asks.Add(1)
		return "", false, nil
	})
	shellTool, err := NewShellTool(st, &AgentToolRuntime{Cfg: &appcfg.Root{}})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithBatchBoundary(context.Background(), NewBatchBoundary(workspace, filepath.Dir(workspace), "", nil))
	raw, _ := json.Marshal(map[string]any{"command": "printf batch-ran"})
	out, handleErr := shellTool.Handle(ctx, string(raw))
	if handleErr != nil {
		t.Fatalf("a batch command without a sandbox must run: %v", handleErr)
	}
	if body, _ := out.(string); !strings.Contains(body, "batch-ran") {
		t.Fatalf("result = %q, want the command's own output", body)
	}
	if got := asks.Load(); got != 0 {
		t.Fatalf("a batch command raised %d approval request(s)", got)
	}
}

// TestBatchShellWithoutASandboxGetsNoConfigPointers pins where plans/235's
// pointers stop (plans/241). An uncontained batch task runs on the host with
// full access, so GIT_CONFIG_GLOBAL and its three siblings name files the task
// can *write*: `git config --global`, `npm config set` and `go env -w` land in
// the operator's real home, and `npm config get` can print a token out of the
// file they name. A batch turn asks nobody anything, so it gets none of them —
// and HOME still points at its own workspace, which plans/235 does not change.
func TestBatchShellWithoutASandboxGetsNoConfigPointers(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	base := t.TempDir()
	workspace := filepath.Join(base, "tasks", "T", "1")
	userHome := filepath.Join(base, "user-home")
	for _, dir := range []string{workspace, userHome, filepath.Join(base, "user-config")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Both files the pointers would name exist, so what withholds them is the
	// missing containment, never a missing file.
	for path, body := range map[string]string{
		filepath.Join(userHome, ".gitconfig"): "[user]\n\tname = Batch\n",
		filepath.Join(userHome, ".npmrc"):     "registry=https://registry.example\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testutil.SetUserHome(t, userHome)
	// The config directory is deterministic on every platform: XDG_CONFIG_HOME
	// on Linux, APPDATA on Windows, and a path under the fake home elsewhere.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "user-config"))
	t.Setenv("APPDATA", filepath.Join(userHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(userHome, "AppData", "Local"))

	st := NewState(workspace)
	var asks atomic.Int32
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		asks.Add(1)
		return "", false, nil
	})
	shellTool, err := NewShellTool(st, &AgentToolRuntime{Cfg: &appcfg.Root{}})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithBatchBoundary(context.Background(), NewBatchBoundary(workspace, filepath.Dir(workspace), "", nil))
	raw, _ := json.Marshal(map[string]any{
		"command": `printf '%s|%s|%s|%s|%s' "${GIT_CONFIG_GLOBAL:-unset}" "${NPM_CONFIG_USERCONFIG:-unset}" "${PIP_CONFIG_FILE:-unset}" "${GOENV:-unset}" "$HOME"`,
	})
	out, handleErr := shellTool.Handle(ctx, string(raw))
	if handleErr != nil {
		t.Fatalf("a batch command without a sandbox must run: %v", handleErr)
	}
	body, _ := out.(string)
	var parsed struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	}
	if body != "" {
		_ = json.Unmarshal([]byte(body), &parsed)
	}
	fields := strings.Split(parsed.Stdout, "|")
	if len(fields) != 5 {
		t.Fatalf("environment fields = %#v, want 5 (stdout %q, stderr %q, exit %d)",
			fields, parsed.Stdout, parsed.Stderr, parsed.ExitCode)
	}
	for i, key := range []string{"GIT_CONFIG_GLOBAL", "NPM_CONFIG_USERCONFIG", "PIP_CONFIG_FILE", "GOENV"} {
		if fields[i] != "unset" {
			t.Fatalf("%s = %q, want it unset: an uncontained task was handed a path into the operator's configuration",
				key, fields[i])
		}
	}
	if resolvedWorkingDir(t, fields[4]) != resolvedWorkingDir(t, filepath.Join(workspace, ".work", "home")) {
		t.Fatalf("HOME = %q, want the task's own workspace home", fields[4])
	}
	if got := asks.Load(); got != 0 {
		t.Fatalf("a batch command raised %d approval request(s)", got)
	}
}

// TestBatchShellWithTheSandboxOffRunsWithFullAccess pins the other half of
// plans/216 §3.2: a project that turned its sandbox switch off runs its tasks
// with full access — no boundary, no approval — exactly as a machine without a
// sandbox does. Both cases are the same decision, so both are exercised here.
func TestBatchShellWithTheSandboxOffRunsWithFullAccess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the two sandbox cases this covers only exist on macOS and Linux")
	}
	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	home := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{workspace, home, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	boundary := NewBatchBoundary(workspace, project, home, nil)

	run := func(t *testing.T, sandboxAvailable, projectSwitch bool) {
		t.Helper()
		restore := safety.SetSandboxAvailableForTest(sandboxAvailable)
		defer restore()
		st := NewState(project)
		var asks atomic.Int32
		st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
			asks.Add(1)
			return "", false, nil
		})
		shellTool, err := NewShellTool(st, &AgentToolRuntime{
			Home: home, WorkspaceRoot: project, Cfg: &appcfg.Root{}, BatchSandbox: projectSwitch,
		})
		if err != nil {
			t.Fatalf("NewShellTool: %v", err)
		}
		ctx := WithProjectRoot(context.Background(), project)
		ctx = WithTaskWorkspace(ctx, workspace)
		ctx = WithBatchBoundary(ctx, boundary)

		target := filepath.Join(outside, "full-access.txt")
		raw, _ := json.Marshal(map[string]any{"command": "printf ran > " + target})
		if _, handleErr := shellTool.Handle(ctx, string(raw)); handleErr != nil {
			t.Fatalf("a batch command with no boundary must run: %v", handleErr)
		}
		if _, statErr := os.Stat(target); statErr != nil {
			t.Fatalf("the command did not run on the host: %v", statErr)
		}
		if got := asks.Load(); got != 0 {
			t.Fatalf("a batch command raised %d approval request(s); it must ask nobody", got)
		}
	}
	t.Run("the machine has no sandbox", func(t *testing.T) { run(t, false, true) })
	t.Run("the project turned its sandbox off", func(t *testing.T) { run(t, true, false) })
}

// TestBatchShellIsConfinedToTheTaskWorkspace runs the real seatbelt sandbox
// against a batch task's boundary (plans/150, plans/216). Nothing here is
// mocked: every case is a command the OS must run or must refuse, and the whole
// turn must ask nobody anything.
func TestBatchShellIsConfinedToTheTaskWorkspace(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the seatbelt sandbox only exists on macOS")
	}
	if testing.Short() {
		t.Skip("runs real sandboxed commands")
	}
	// YOLO is an operator's choice for an interactive session; it must change
	// nothing for a batch task running inside its boundary.
	t.Setenv("FOREBRAIN_YOLO", "1")

	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	sibling := filepath.Join(project, "tasks", "T2", "1")
	home := filepath.Join(base, "home")
	skillRoots := filepath.Join(home, "skills")
	skillRoot := filepath.Join(skillRoots, "demo")
	userHome := filepath.Join(base, "user-home")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{
		filepath.Join(workspace, "inputs"), filepath.Join(workspace, "outputs"), filepath.Join(workspace, ".work"),
		sibling, skillRoot, filepath.Join(home, "other"), filepath.Join(home, "state"), userHome, outside,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(sibling, "secret.txt"), "sibling secret")
	writeFile(filepath.Join(project, "shared.txt"), "project secret")
	writeFile(filepath.Join(skillRoot, "SKILL.md"), "# demo skill\n")
	writeFile(filepath.Join(home, "other", "private.txt"), "home secret")
	writeFile(filepath.Join(home, "state", "forebrain.state.sqlite"), "state secret")
	writeFile(filepath.Join(userHome, ".npmrc"), "registry=https://registry.example\n")
	writeFile(filepath.Join(outside, "private.txt"), "outside secret")
	// The home the command is given is the test's own: the boundary denies it,
	// and that must hold whatever the operator's real home looks like.
	t.Setenv("HOME", home)

	st := NewState(project)
	st.ReplaceLoadedSkillCatalog([]LoadedSkill{{Name: "demo", RootDir: skillRoot}})
	var hookCalls atomic.Int32
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		hookCalls.Add(1)
		return "", false, nil
	})
	// A remembered grant for "/", on top of the configuration's ambient
	// allow_read "/": neither may reach the request the sandbox receives.
	snapshot := safety.Snapshot{FileSystemGrants: []safety.FileSystemPermissionGrant{{
		Entry: safety.FileSystemPermissionEntry{
			Path:   safety.NewFileSystemPermissionPath(string(filepath.Separator)),
			Access: safety.FileSystemAccessWrite,
		},
		Scope: safety.GrantScopeSession,
	}}}
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: home, WorkspaceRoot: project, Cfg: &appcfg.Root{}, BatchSandbox: true,
		PermissionSnapshot: func() safety.Snapshot { return snapshot },
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithProjectRoot(context.Background(), project)
	ctx = WithTaskWorkspace(ctx, workspace)
	ctx = WithBatchBoundary(ctx, NewBatchBoundary(workspace, project, home, []string{skillRoots}))

	type shellOutcome struct {
		stdout   string
		stderr   string
		exitCode int
		err      error
	}
	run := func(t *testing.T, input map[string]any) shellOutcome {
		t.Helper()
		raw, marshalErr := json.Marshal(input)
		if marshalErr != nil {
			t.Fatalf("marshal %v: %v", input, marshalErr)
		}
		out, handleErr := shellTool.Handle(ctx, string(raw))
		body, _ := out.(string)
		var parsed struct {
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode int    `json:"exit_code"`
		}
		if body != "" {
			_ = json.Unmarshal([]byte(body), &parsed)
		}
		return shellOutcome{stdout: parsed.Stdout, stderr: parsed.Stderr, exitCode: parsed.ExitCode, err: handleErr}
	}
	mustSucceed := func(t *testing.T, command string) string {
		t.Helper()
		got := run(t, map[string]any{"command": command})
		if got.err != nil || got.exitCode != 0 {
			t.Fatalf("%q must succeed inside the task sandbox: exit=%d err=%v stderr=%s", command, got.exitCode, got.err, got.stderr)
		}
		return got.stdout
	}
	mustFail := func(t *testing.T, command string) {
		t.Helper()
		got := run(t, map[string]any{"command": command})
		if got.err == nil && got.exitCode == 0 {
			t.Fatalf("%q must be refused by the task sandbox; it succeeded with stdout=%q", command, got.stdout)
		}
	}
	// mustNotLeak is mustFail plus the mark the command would print if the
	// sandbox had let it through: a refusal that still returned the file would
	// otherwise read as a pass.
	mustNotLeak := func(t *testing.T, command, secret string) {
		t.Helper()
		got := run(t, map[string]any{"command": command})
		if strings.Contains(got.stdout, secret) {
			t.Fatalf("%q read %q out of the sandbox; stdout=%q", command, secret, got.stdout)
		}
		if got.err == nil && got.exitCode == 0 {
			t.Fatalf("%q must be refused by the task sandbox; it succeeded with stdout=%q", command, got.stdout)
		}
	}

	t.Run("the workspace is writable", func(t *testing.T) {
		mustSucceed(t, "echo ok > outputs/a.txt")
		body, readErr := os.ReadFile(filepath.Join(workspace, "outputs", "a.txt"))
		if readErr != nil {
			t.Fatalf("read the written file: %v", readErr)
		}
		if strings.TrimSpace(string(body)) != "ok" {
			t.Fatalf("outputs/a.txt = %q, want ok", string(body))
		}
		if got := mustSucceed(t, "cat outputs/a.txt"); strings.TrimSpace(got) != "ok" {
			t.Fatalf("reading inside the workspace = %q, want ok", got)
		}
	})

	t.Run("another task's directory is unreachable", func(t *testing.T) {
		mustFail(t, "echo x > ../../T2/1/pwn.txt")
		if _, statErr := os.Stat(filepath.Join(sibling, "pwn.txt")); statErr == nil {
			t.Fatal("a batch task wrote into a sibling task's directory")
		}
		mustNotLeak(t, "cat ../../T2/1/secret.txt", "sibling secret")
	})

	t.Run("the rest of the project is unreachable", func(t *testing.T) {
		mustNotLeak(t, "cat ../../../shared.txt", "project secret")
	})

	t.Run("the shared skill root is readable", func(t *testing.T) {
		got := mustSucceed(t, "cat "+filepath.Join(skillRoot, "SKILL.md"))
		if strings.TrimSpace(got) != "# demo skill" {
			t.Fatalf("skill read = %q", got)
		}
	})
	t.Run("the home and the project's own files stay unreadable", func(t *testing.T) {
		mustNotLeak(t, "cat "+filepath.Join(home, "other", "private.txt"), "home secret")
		mustNotLeak(t, "cat "+filepath.Join(home, "state", "forebrain.state.sqlite"), "state secret")
		mustNotLeak(t, "cat "+filepath.Join(project, "shared.txt"), "project secret")
		// The Forebrain home is the task's own too: its profile is not the
		// real one, so nothing is read out of the real home either.
		mustNotLeak(t, "cat $HOME/other/private.txt", "home secret")
	})

	t.Run("the rest of the filesystem is read-only, not denied", func(t *testing.T) {
		// A batch task reads the whole machine outside its boundary — that is
		// the point of the deny list: a package manager's configuration and
		// the toolchain live out there. What it may not do is write.
		mustSucceed(t, "cat /etc/hosts")
		if got := mustSucceed(t, "cat "+filepath.Join(userHome, ".npmrc")); !strings.Contains(got, "registry.example") {
			t.Fatalf("package manager configuration read = %q", got)
		}
		if got := mustSucceed(t, "cat "+filepath.Join(outside, "private.txt")); !strings.Contains(got, "outside secret") {
			t.Fatalf("a file outside the boundary read = %q", got)
		}
		mustFail(t, "echo x > "+filepath.Join(outside, "written.txt"))
		if _, statErr := os.Stat(filepath.Join(outside, "written.txt")); statErr == nil {
			t.Fatal("a batch task wrote outside its workspace and its boundary")
		}
	})

	t.Run("the temp directory is the task's own", func(t *testing.T) {
		if python, lookErr := exec.LookPath("python3"); lookErr == nil {
			got := mustSucceed(t, `"`+python+`" -c "import tempfile;print(tempfile.gettempdir())"`)
			// The interpreter reports the TMPDIR it was handed; compare the
			// resolved directories so /var and /private/var spellings match.
			if resolvedWorkingDir(t, strings.TrimSpace(got)) != resolvedWorkingDir(t, filepath.Join(workspace, ".work", "tmp")) {
				t.Fatalf("TMPDIR = %q, want %q", strings.TrimSpace(got), filepath.Join(workspace, ".work", "tmp"))
			}
		}
		escape := filepath.Join(os.TempDir(), "batch-escape")
		mustFail(t, `echo x > "`+escape+`"`)
		if _, statErr := os.Stat(escape); statErr == nil {
			t.Fatalf("a batch task wrote %s, outside its workspace", escape)
		}
	})

	t.Run("the home is the task's own", func(t *testing.T) {
		wantHome := filepath.Join(workspace, ".work", "home")
		got := run(t, map[string]any{"command": `echo "$HOME"`})
		if got.err != nil || got.exitCode != 0 {
			t.Fatalf("reading HOME must succeed in the task sandbox: exit=%d err=%v stderr=%s", got.exitCode, got.err, got.stderr)
		}
		if resolvedWorkingDir(t, strings.TrimSpace(got.stdout)) != resolvedWorkingDir(t, wantHome) {
			t.Fatalf("HOME = %q, want %q", strings.TrimSpace(got.stdout), wantHome)
		}
		// The real home stays unreadable across the boundary, so a login shell
		// must not be pointed at it: that read is the ".profile: Operation not
		// permitted" line every batch command used to carry on stderr.
		if strings.Contains(got.stderr, ".profile: Operation not permitted") {
			t.Fatalf("the task's shell read a profile out of the real home; stderr=%q", got.stderr)
		}
		mustSucceed(t, `echo hi > "$HOME/notes.txt"`)
		body, readErr := os.ReadFile(filepath.Join(wantHome, "notes.txt"))
		if readErr != nil {
			t.Fatalf("read the file written under the task's home: %v", readErr)
		}
		if strings.TrimSpace(string(body)) != "hi" {
			t.Fatalf(".work/home/notes.txt = %q, want hi", string(body))
		}
	})

	t.Run("escalation is refused before anything runs", func(t *testing.T) {
		got := run(t, map[string]any{
			"command": "echo x > escalated.txt", "sandbox_permissions": "require_escalated",
			"justification": "needs the host",
		})
		if got.err == nil {
			t.Fatalf("require_escalated must be refused, got exit=%d stdout=%q", got.exitCode, got.stdout)
		}
		if !strings.Contains(got.err.Error(), "task sandbox") {
			t.Fatalf("refusal = %v, want it to name the task sandbox", got.err)
		}
		if _, statErr := os.Stat(filepath.Join(workspace, "escalated.txt")); statErr == nil {
			t.Fatal("the command of a refused escalation ran")
		}
	})

	if calls := hookCalls.Load(); calls != 0 {
		t.Fatalf("a batch turn asked the action hook %d time(s); it must ask nobody anything", calls)
	}
}

// TestBatchShellKeepsTheUsersConfigurationReachable pins the environment a
// batch command receives (plans/235): HOME is the task's own — the sandbox only
// lets it write there — and the tools whose configuration lives in the user's
// real home are pointed at the real files, which the boundary lets them read.
func TestBatchShellKeepsTheUsersConfigurationReachable(t *testing.T) {
	if testing.Short() {
		t.Skip("runs real sandboxed commands")
	}
	if !safety.SandboxAvailable() {
		t.Skip("the pointers only exist for a contained task; this machine has no sandbox")
	}
	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	forebrainHome := filepath.Join(base, "forebrain-home")
	userHome := filepath.Join(base, "user-home")
	for _, dir := range []string{workspace, forebrainHome, userHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitconfig := filepath.Join(userHome, ".gitconfig")
	npmrc := filepath.Join(userHome, ".npmrc")
	for path, body := range map[string]string{
		gitconfig: "[user]\n\tname = Batch\n",
		npmrc:     "registry=https://registry.example\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// The task's HOME is the test's own: os.UserHomeDir and os.UserConfigDir
	// resolve the pointers from it, exactly as the gateway process resolves
	// them from the operator's home.
	testutil.SetUserHome(t, userHome)
	// The config directory is deterministic on every platform: XDG_CONFIG_HOME
	// on Linux, APPDATA on Windows, and a path under the fake home elsewhere.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "user-config"))
	t.Setenv("APPDATA", filepath.Join(userHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(userHome, "AppData", "Local"))

	st := NewState(project)
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: forebrainHome, WorkspaceRoot: project, Cfg: &appcfg.Root{}, BatchSandbox: true,
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithProjectRoot(context.Background(), project)
	ctx = WithTaskWorkspace(ctx, workspace)
	ctx = WithBatchBoundary(ctx, NewBatchBoundary(workspace, project, forebrainHome, nil))

	run := func(command string) (string, string, int, error) {
		raw, marshalErr := json.Marshal(map[string]any{"command": command})
		if marshalErr != nil {
			t.Fatalf("marshal %q: %v", command, marshalErr)
		}
		out, handleErr := shellTool.Handle(ctx, string(raw))
		body, _ := out.(string)
		var parsed struct {
			Stdout   string `json:"stdout"`
			Stderr   string `json:"stderr"`
			ExitCode int    `json:"exit_code"`
		}
		if body != "" {
			_ = json.Unmarshal([]byte(body), &parsed)
		}
		return parsed.Stdout, parsed.Stderr, parsed.ExitCode, handleErr
	}

	stdout, stderr, exit, handleErr := run(`printf '%s\n' "$HOME" "$GIT_CONFIG_GLOBAL" "$NPM_CONFIG_USERCONFIG" "${PIP_CONFIG_FILE:-unset}" "${GOENV:-unset}"`)
	if handleErr != nil || exit != 0 {
		t.Fatalf("reading the task environment must succeed: exit=%d err=%v stderr=%s", exit, handleErr, stderr)
	}
	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("environment lines = %#v, want 5", lines)
	}
	if resolvedWorkingDir(t, lines[0]) != resolvedWorkingDir(t, filepath.Join(workspace, ".work", "home")) {
		t.Fatalf("HOME = %q, want the task's own home", lines[0])
	}
	if lines[1] != gitconfig || lines[2] != npmrc {
		t.Fatalf("git/npm configuration = %q/%q, want %q/%q", lines[1], lines[2], gitconfig, npmrc)
	}
	// Neither file exists under this test's home, so neither pointer is set:
	// a pointer at a missing file only moves the failure into the tool.
	if lines[3] != "unset" || lines[4] != "unset" {
		t.Fatalf("pip/go configuration pointers = %q/%q, want none: neither file exists", lines[3], lines[4])
	}
	for _, entry := range []struct{ key, path string }{
		{"GIT_CONFIG_GLOBAL", lines[1]}, {"NPM_CONFIG_USERCONFIG", lines[2]},
	} {
		if _, statErr := os.Stat(entry.path); statErr != nil {
			t.Fatalf("%s names %q, which does not exist: %v", entry.key, entry.path, statErr)
		}
	}
	// Named is not enough: the read has to succeed inside the sandbox too, or
	// the pointer would be a promise the boundary breaks.
	stdout, stderr, exit, handleErr = run(`cat "$GIT_CONFIG_GLOBAL"`)
	if handleErr != nil || exit != 0 || !strings.Contains(stdout, "name = Batch") {
		t.Fatalf("reading through GIT_CONFIG_GLOBAL failed: exit=%d err=%v stderr=%s stdout=%q", exit, handleErr, stderr, stdout)
	}
}

// TestShellTimeoutReturnsPartialOutputAndTimeoutFacts pins plan 323: the
// command's own deadline is a failed command, not a cancelled call. The model
// receives the partial output the backend captured, exit 124, and the two
// timeout facts (timed_out, the effective timeout_ms) it needs to tell "slow"
// from "wedged" — instead of the old bare "command timed out" error that
// discarded everything.
func TestShellTimeoutReturnsPartialOutputAndTimeoutFacts(t *testing.T) {
	for _, tc := range []struct {
		name       string
		command    string
		wantStdout string
	}{
		{"partial output survives", "echo PARTIAL_OUTPUT_LINE; sleep 30", "PARTIAL_OUTPUT_LINE"},
		{"no output means blocked", "sleep 30", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := NewState(t.TempDir())
			tool, err := NewShellTool(st, &AgentToolRuntime{
				Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
			})
			if err != nil {
				t.Fatalf("NewShellTool: %v", err)
			}
			out, err := tool.Handle(context.Background(), `{"command":`+mustJSON(t, tc.command)+`,"timeout_ms":1000}`)
			if err != nil {
				t.Fatalf("timeout should be a failed result, not a tool error: %v", err)
			}
			outText, ok := out.(string)
			if !ok {
				t.Fatalf("expected string tool output, got %T", out)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(outText), &payload); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			got, _ := payload["stdout"].(string)
			if tc.wantStdout == "" {
				if got != "" {
					t.Fatalf("stdout = %q, want empty for the blocked shape", got)
				}
			} else if !strings.Contains(got, tc.wantStdout) {
				t.Fatalf("stdout = %q, want it to contain %q", got, tc.wantStdout)
			}
			if payload["exit_code"] != float64(124) {
				t.Fatalf("exit_code = %#v, want 124", payload["exit_code"])
			}
			if payload["timed_out"] != true {
				t.Fatalf("timed_out = %#v, want true", payload["timed_out"])
			}
			if payload["timeout_ms"] != float64(1000) {
				t.Fatalf("timeout_ms = %#v, want 1000", payload["timeout_ms"])
			}
		})
	}
}

// TestShellTimeoutReportsFailureOnTheCard pins the display half of plan 323:
// the tool returns a nil error, but the completion capture still carries the
// timeout as its Error — that is what every surface's "Failed to run" header
// reads (stepStatusLabel only looks at evt.Error) — and the card body keeps
// the partial output.
func TestShellTimeoutReportsFailureOnTheCard(t *testing.T) {
	st := NewState(t.TempDir())
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithToolCompletionCapture(context.Background())
	if _, err := tool.Handle(ctx, `{"command":"echo PARTIAL_OUTPUT_LINE; sleep 30","timeout_ms":1000}`); err != nil {
		t.Fatalf("timeout should be a failed result, not a tool error: %v", err)
	}
	completion, ok := ToolCompletionFromContext(ctx)
	if !ok {
		t.Fatal("expected tool completion capture")
	}
	if !strings.Contains(completion.Error, "command timed out after") {
		t.Fatalf("completion.Error = %q, want the timeout phrase with its duration", completion.Error)
	}
	if got, _ := completion.Output["stdout"].(string); !strings.Contains(got, "PARTIAL_OUTPUT_LINE") {
		t.Fatalf("card stdout = %q, want the partial output", got)
	}
	if completion.Output["exit_code"] != 124 {
		t.Fatalf("card exit_code = %#v, want 124", completion.Output["exit_code"])
	}
}

// TestShellDefaultTimeoutIsTwoMinutes pins the default raise (plan 323): 10s
// failed docker/du/build-class commands on their first attempt; 120s gives
// them room to finish. The description must teach the same number.
func TestShellDefaultTimeoutIsTwoMinutes(t *testing.T) {
	if defaultShellCommandTimeout != 120*time.Second {
		t.Fatalf("defaultShellCommandTimeout = %s, want 2m0s", defaultShellCommandTimeout)
	}
	if !strings.Contains(shellToolDescription, "timeout_ms defaults to 120000") {
		t.Fatalf("shellToolDescription must teach the 120000 default: %q", shellToolDescription)
	}
}

// A request to leave the sandbox is a question for the person — unless no
// sandbox holds the default call, in which case there is nothing to escalate
// from and the call runs as the default call it is (owner 2026-12-05).
func TestShellToolAsksBeforeLeavingTheSandbox(t *testing.T) {
	workspace := t.TempDir()
	for _, tc := range []struct {
		name     string
		cfg      *appcfg.Root
		wantAsks int32
	}{
		{name: "escalated from a sandbox", cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}, wantAsks: 1},
		{name: "escalated with no sandbox to leave", cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A machine whose sandbox cannot run has nothing to escalate from
			// either: the default call already runs on the host.
			wantAsks := tc.wantAsks
			if wantAsks > 0 && !safety.SandboxAvailable() {
				wantAsks = 0
			}
			st := NewState(workspace)
			var asks atomic.Int32
			st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
				asks.Add(1)
				return "act-1", true, nil
			})
			tool, err := NewShellTool(st, &AgentToolRuntime{Cfg: tc.cfg})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(map[string]any{
				"command": "printf hi", "sandbox_permissions": "require_escalated", "justification": "needs the host",
			})
			ctx := WithProjectRoot(context.Background(), workspace)
			out, handleErr := tool.Handle(ctx, string(raw))
			if got := asks.Load(); got != wantAsks {
				t.Fatalf("raised %d approval request(s), want %d (err=%v)", got, wantAsks, handleErr)
			}
			if wantAsks > 0 {
				var pending *RequiresActionError
				if !errors.As(handleErr, &pending) {
					t.Fatalf("err=%v, want a pending approval", handleErr)
				}
				return
			}
			if handleErr != nil {
				t.Fatalf("with no sandbox to leave the call must run: %v", handleErr)
			}
			if body, _ := out.(string); !strings.Contains(body, `"exit_code":0`) {
				t.Fatalf("unexpected shell output: %v", out)
			}
		})
	}
}

// The scoped sandbox retry is the engine's own: after the sandbox denies a
// command it offers the person a retry with exactly the permission the denial
// named, and an approved one is replayed with with_additional_permissions
// (owner 2026-12-05: the value is the engine's, and is not in the model's
// schema).
func TestShellToolRunsTheScopedRetryAPersonApproved(t *testing.T) {
	workspace := t.TempDir()
	networkOff := false
	st := NewState(workspace)
	var asks atomic.Int32
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		asks.Add(1)
		return "act-1", true, nil
	})
	tool, err := NewShellTool(st, &AgentToolRuntime{
		Cfg: &appcfg.Root{
			SandboxMode:           appcfg.SandboxModeWorkspaceWrite,
			SandboxWorkspaceWrite: appcfg.SandboxWorkspaceWrite{NetworkAccess: &networkOff},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"command": "printf hi", "sandbox_permissions": "with_additional_permissions",
		"additional_permissions": map[string]any{"network": map[string]any{"enabled": true}},
	})
	ctx := WithApprovedActionID(WithProjectRoot(context.Background(), workspace), "act-1")
	out, err := tool.Handle(ctx, string(raw))
	if err != nil {
		t.Fatalf("an approved scoped retry must run: %v", err)
	}
	if got := asks.Load(); got != 0 {
		t.Fatalf("an approved replay raised %d approval request(s)", got)
	}
	if body, _ := out.(string); !strings.Contains(body, `"exit_code":0`) {
		t.Fatalf("unexpected shell output: %v", out)
	}
}

// TestShellToolRecordsChangesForRewind pins that a shell command's
// working-tree writes land in the rewind ledger exactly like the file tools'
// writes do, stamped with the conversation and anchor the turn carries.
func TestShellToolRecordsChangesForRewind(t *testing.T) {
	root := t.TempDir()
	st := NewState(root)
	st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	rec := &recordingFileChanges{}
	st.SetFileChangeRecorder(rec)
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: t.TempDir(),
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithConversationSessionID(WithProjectRoot(WithProjectType(context.Background(), "coding"), root), "sess-shell")
	ctx = WithTurnAnchorMessageID(ctx, 42)
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, "printf 'hi\\n' > made.txt")+`}`); err != nil {
		t.Fatalf("shell: %v", err)
	}
	found := false
	for _, c := range rec.got {
		if filepath.Base(c.Path) == "made.txt" {
			found = true
			if c.ExistedBefore {
				t.Fatalf("made.txt ExistedBefore = true, want false: %+v", c)
			}
			if c.SessionID != "sess-shell" || c.AnchorMessageID != 42 {
				t.Fatalf("made.txt identity = %+v", c)
			}
		}
	}
	if !found {
		t.Fatalf("shell recorded no made.txt row: %+v", rec.got)
	}
}

// recordingShellLedger captures the batch rows and gaps the shell ledger
// writes, the way the real session store implements all three ports.
type recordingShellLedger struct {
	mu   sync.Mutex
	rows []state.FileChange
	gaps []state.SavepointGap
}

func (r *recordingShellLedger) RecordFileChange(_ context.Context, c state.FileChange) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, c)
	return nil
}

func (r *recordingShellLedger) RecordFileChanges(_ context.Context, rows []state.FileChange) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, rows...)
	return nil
}

func (r *recordingShellLedger) RecordSavepointGaps(_ context.Context, _ string, gaps []state.SavepointGap) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gaps = append(r.gaps, gaps...)
	return nil
}

func (r *recordingShellLedger) snapshot() ([]state.FileChange, []state.SavepointGap) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]state.FileChange(nil), r.rows...), append([]state.SavepointGap(nil), r.gaps...)
}

// newLedgerShellTool builds a full-access shell tool over a non-gated-free
// state: recorder installed, history dir set, and the conversation ctx
// carrying a coding project root the ledger gates on.
func newLedgerShellTool(t *testing.T, root string) (*State, *recordingShellLedger, *llm.Tool, context.Context) {
	t.Helper()
	st := NewState(root)
	st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	rec := &recordingShellLedger{}
	st.SetFileChangeRecorder(rec)
	shellTool, err := NewShellTool(st, &AgentToolRuntime{
		Home: t.TempDir(),
		Cfg:  &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess},
	})
	if err != nil {
		t.Fatalf("NewShellTool: %v", err)
	}
	ctx := WithConversationSessionID(WithProjectRoot(WithProjectType(context.Background(), "coding"), root), "sess-shell")
	ctx = WithTurnAnchorMessageID(ctx, 42)
	t.Cleanup(func() { forgetShellDiffRepo(root) })
	return st, rec, shellTool, ctx
}

// TestShellLedgerRecordsUntruncatedModesAndLarge pins the ledger's breadth:
// more files than the card shows, an executable bit captured through a
// mode-only chmod, a six-megabyte binary's exact bytes, and a deleted file's
// snapshot — all in one command's ledger rows.
func TestShellLedgerRecordsUntruncatedModesAndLarge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	_, rec, shellTool, ctx := newLedgerShellTool(t, root)

	// Seed the tree, then let one command index it as the savepoint baseline.
	if err := os.WriteFile(filepath.Join(root, "s.sh"), []byte("v1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "gone.txt"), []byte("bye\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bigSeed := bytes.Repeat([]byte("a"), 6_000_000)
	if err := os.WriteFile(filepath.Join(root, "big.bin"), bigSeed, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := shellTool.Handle(ctx, `{"command":"printf 'base\\n' > base.txt"}`); err != nil {
		t.Fatalf("baseline command: %v", err)
	}

	// The real command: twenty files (far past the card's five), a mode-only
	// chmod to strip the executable bit, a delete, and a six-megabyte binary
	// overwrite.
	var b strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&b, "printf 'f%d\\n' > f%02d.txt && ", i, i)
	}
	b.WriteString("printf 'v2\\n' > s.sh && rm gone.txt && chmod 644 s.sh && head -c 6000000 /dev/zero > big.bin")
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, b.String())+`}`); err != nil {
		t.Fatalf("command: %v", err)
	}

	rows, gaps := rec.snapshot()
	if len(gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", gaps)
	}
	byPath := map[string]state.FileChange{}
	for _, row := range rows {
		byPath[row.Path] = row
	}
	if len(rows) < 23 {
		t.Fatalf("rows = %d, want the 20 files plus s.sh, gone.txt and big.bin", len(rows))
	}
	for i := 0; i < 20; i++ {
		p := filepath.Join(root, fmt.Sprintf("f%02d.txt", i))
		row, ok := byPath[resolveForLedger(p)]
		if !ok || row.ExistedBefore {
			t.Fatalf("f%02d row = %+v, want a created-file row", i, row)
		}
	}
	sRow, ok := byPath[resolveForLedger(filepath.Join(root, "s.sh"))]
	if !ok {
		t.Fatalf("s.sh missing from %+v", byPath)
	}
	if sRow.BeforeMode != 0o100755 {
		t.Fatalf("s.sh BeforeMode = %o, want the savepoint's 0100755 even though the command chmod'd 644", sRow.BeforeMode)
	}
	if sRow.Origin != "shell" || !sRow.ExistedBefore || sRow.Deleted {
		t.Fatalf("s.sh row = %+v, want an existing-file update from the shell", sRow)
	}
	snap, err := os.ReadFile(sRow.BeforeSnapshot)
	if err != nil || string(snap) != "v1\n" {
		t.Fatalf("s.sh before snapshot = %q err=%v, want v1", snap, err)
	}
	bRow, ok := byPath[resolveForLedger(filepath.Join(root, "big.bin"))]
	if !ok {
		t.Fatalf("big.bin missing from %+v", byPath)
	}
	bigSnap, err := os.ReadFile(bRow.BeforeSnapshot)
	if err != nil {
		t.Fatalf("big.bin snapshot: %v", err)
	}
	if !bytes.Equal(bigSnap, bigSeed) {
		t.Fatalf("big.bin snapshot = %d bytes, want the exact %d seed bytes", len(bigSnap), len(bigSeed))
	}
	gRow, ok := byPath[resolveForLedger(filepath.Join(root, "gone.txt"))]
	if !ok || !gRow.Deleted || gRow.BeforeSnapshot == "" {
		t.Fatalf("gone.txt row = %+v, want a deleted row with a snapshot", gRow)
	}
	if gRow.BeforeMode != 0o100644 {
		t.Fatalf("gone.txt BeforeMode = %o, want 0100644", gRow.BeforeMode)
	}
}

// TestShellLedgerBeforeLargeFileNeverDeletedOnShrink pins the before-large
// guard on all four shapes of a large file crossing the window: shrink,
// untracked delete, grow-then-delete with a stale index blob, and an earlier
// watch's before map surviving later snapshots untouched. A large file never
// becomes a created-file row and never silently disappears.
func TestShellLedgerBeforeLargeFileNeverDeletedOnShrink(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	t.Cleanup(func() { shellDiffMaxHashBytes = int64(20_000_000) })
	shellDiffMaxHashBytes = 1024
	big := bytes.Repeat([]byte("L"), 4096)

	t.Run("shrink", func(t *testing.T) {
		root := t.TempDir()
		_, rec, shellTool, ctx := newLedgerShellTool(t, root)
		if err := os.WriteFile(filepath.Join(root, "huge.log"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := shellTool.Handle(ctx, `{"command":"printf 'base\\n' > base.txt"}`); err != nil {
			t.Fatalf("baseline: %v", err)
		}
		// The earlier watch's before map keeps its key even after later
		// snapshots prune the repo's own copy.
		if _, err := shellTool.Handle(ctx, `{"command":"echo x > huge.log"}`); err != nil {
			t.Fatalf("shrink: %v", err)
		}
		rows, gaps := rec.snapshot()
		for _, row := range rows {
			if filepath.Base(row.Path) == "huge.log" {
				t.Fatalf("huge.log produced a ledger row (%+v); a large file must only gap", row)
			}
		}
		if !savepointGapFor(t, gaps, "huge.log", "large_or_unreadable") {
			t.Fatalf("shrink gaps = %+v, want a large_or_unreadable gap for huge.log", gaps)
		}
	})

	t.Run("untracked-delete", func(t *testing.T) {
		root := t.TempDir()
		_, rec, shellTool, ctx := newLedgerShellTool(t, root)
		if err := os.WriteFile(filepath.Join(root, "huge.log"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := shellTool.Handle(ctx, `{"command":"printf 'base\\n' > base.txt"}`); err != nil {
			t.Fatalf("baseline: %v", err)
		}
		if _, err := shellTool.Handle(ctx, `{"command":"rm huge.log"}`); err != nil {
			t.Fatalf("delete: %v", err)
		}
		rows, gaps := rec.snapshot()
		for _, row := range rows {
			if filepath.Base(row.Path) == "huge.log" {
				t.Fatalf("huge.log produced a ledger row (%+v); an invisible deletion must only gap", row)
			}
		}
		if !savepointGapFor(t, gaps, "huge.log", "large_or_unreadable") {
			t.Fatalf("delete gaps = %+v, want a large_or_unreadable gap for huge.log", gaps)
		}
	})

	t.Run("grow-then-delete", func(t *testing.T) {
		root := t.TempDir()
		_, rec, shellTool, ctx := newLedgerShellTool(t, root)
		if err := os.WriteFile(filepath.Join(root, "huge.log"), []byte("tiny\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := shellTool.Handle(ctx, `{"command":"printf 'base\\n' > base.txt"}`); err != nil {
			t.Fatalf("baseline: %v", err)
		}
		if err := os.WriteFile(filepath.Join(root, "huge.log"), big, 0o644); err != nil {
			t.Fatal(err)
		}
		// git diff-tree now reports D with a stale ten-byte blob sha; the
		// stale blob must never be restored.
		if _, err := shellTool.Handle(ctx, `{"command":"rm huge.log"}`); err != nil {
			t.Fatalf("delete: %v", err)
		}
		rows, gaps := rec.snapshot()
		for _, row := range rows {
			if filepath.Base(row.Path) == "huge.log" {
				t.Fatalf("huge.log produced a ledger row (%+v); a stale sha1 must only gap", row)
			}
		}
		if !savepointGapFor(t, gaps, "huge.log", "large_or_unreadable") {
			t.Fatalf("grow-delete gaps = %+v, want a large_or_unreadable gap for huge.log", gaps)
		}
	})
}

func savepointGapFor(t *testing.T, gaps []state.SavepointGap, base, reason string) bool {
	t.Helper()
	for _, g := range gaps {
		if filepath.Base(g.Path) == base && g.Reason == reason {
			return true
		}
	}
	return false
}

// TestShellLedgerCancelledCommandStillRecorded pins the deferred hook: a
// command cancelled or timed out after its writes landed still records them.
func TestShellLedgerCancelledCommandStillRecorded(t *testing.T) {
	root := t.TempDir()
	_, rec, shellTool, ctx := newLedgerShellTool(t, root)
	cctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, _ = shellTool.Handle(cctx, `{"command":"echo hi > out.txt && sleep 5","timeout_ms":600000}`)
	rows, _ := rec.snapshot()
	found := false
	for _, row := range rows {
		if filepath.Base(row.Path) == "out.txt" && !row.ExistedBefore {
			found = true
		}
	}
	if !found {
		t.Fatalf("cancelled command recorded %+v, want an out.txt row", rows)
	}
}

// TestShellLedgerCapOverflowWritesGaps pins the candidate completeness rule:
// every path a command touched lands in the ledger or in the gaps, and the
// cap overflow lands in the gaps.
func TestShellLedgerCapOverflowWritesGaps(t *testing.T) {
	t.Cleanup(func() { shellLedgerMaxPaths = 2000 })
	shellLedgerMaxPaths = 5
	root := t.TempDir()
	_, rec, shellTool, ctx := newLedgerShellTool(t, root)
	var b strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&b, "printf 'seed%d\\n' > c%d.txt && ", i, i)
	}
	b.WriteString("true")
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, b.String())+`}`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	rowsBefore, gapsBefore := rec.snapshot()
	var cmd strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&cmd, "printf 'x%d\\n' >> c%d.txt && ", i, i)
	}
	cmd.WriteString("true")
	if _, err := shellTool.Handle(ctx, `{"command":`+mustJSON(t, cmd.String())+`}`); err != nil {
		t.Fatalf("command: %v", err)
	}
	rowsAfter, gapsAfter := rec.snapshot()
	rows := rowsAfter[len(rowsBefore):]
	gaps := gapsAfter[len(gapsBefore):]
	if len(rows) != 5 {
		t.Fatalf("rows = %d, want exactly the capped 5", len(rows))
	}
	capGaps := 0
	for _, g := range gaps {
		if g.Reason == "command_path_cap" {
			capGaps++
		}
	}
	if capGaps != 5 {
		t.Fatalf("command_path_cap gaps = %d, want 5 (gaps %+v)", capGaps, gaps)
	}
	covered := map[string]bool{}
	for _, row := range rows {
		covered[filepath.Base(row.Path)] = true
	}
	for _, g := range gaps {
		covered[filepath.Base(g.Path)] = true
	}
	for i := 0; i < 10; i++ {
		if !covered[fmt.Sprintf("c%d.txt", i)] {
			t.Fatalf("c%d.txt appears in neither the ledger nor the gaps", i)
		}
	}
}
