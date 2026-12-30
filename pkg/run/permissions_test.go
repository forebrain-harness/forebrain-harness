package run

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

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

func TestFileMutationValidatesPathBeforeApproval(t *testing.T) {
	for _, name := range []string{"edit_file", "write_file"} {
		for _, pathJSON := range []string{"", `"file_path":"",`, `"file_path":"   ",`} {
			t.Run(name+"/"+pathJSON, func(t *testing.T) {
				runner, st := outsideWorkspaceRunner(t, t.TempDir(), safety.ApprovalOnRequest)
				var fileTool *llm.Tool
				var err error
				if name == "edit_file" {
					fileTool, err = tool.NewFileEditTool(st)
				} else {
					fileTool, err = tool.NewFileWriteTool(st, nil)
				}
				if err != nil {
					t.Fatal(err)
				}
				fileTool.Use(runner.newToolPermissionMiddleware())
				_, err = fileTool.Handle(context.Background(), `{`+pathJSON+`"old_string":"before","new_string":"after","content":"after"}`)
				if err == nil || !strings.Contains(err.Error(), "file_path is required") {
					t.Fatalf("invalid path must reach path validation without an approval, got %v", err)
				}
			})
		}
	}
}

func TestCWDFileToolsUseResolvedApprovalPath(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	for _, relative := range []bool{false, true} {
		t.Run(map[bool]string{false: "absolute", true: "relative"}[relative], func(t *testing.T) {
			runner, st := outsideWorkspaceRunner(t, project, safety.ApprovalOnRequest)
			ctx := llm.WithAgentSessionID(context.Background(), "session-1")
			target := filepath.Join(project, "file.txt")
			path := target
			if relative {
				path = "file.txt"
			}
			if err := os.WriteFile(target, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			readTool, err := tool.NewFileReadTool(st)
			if err != nil {
				t.Fatal(err)
			}
			editTool, err := tool.NewFileEditTool(st)
			if err != nil {
				t.Fatal(err)
			}
			writeTool, err := tool.NewFileWriteTool(st, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, fileTool := range []*llm.Tool{readTool, editTool, writeTool} {
				fileTool.Use(runner.newToolPermissionMiddleware())
				input, _ := json.Marshal(map[string]any{"file_path": path, "old_string": "before", "new_string": "edited", "content": "written"})
				if _, err := fileTool.Handle(ctx, string(input)); err != nil {
					t.Fatalf("%s in cwd should run without approval: %v", fileTool.Name(), err)
				}
			}
			content, err := os.ReadFile(target)
			if err != nil || string(content) != "written" {
				t.Fatalf("content=%q err=%v", content, err)
			}

			// An explicit ask still produces the service's complete choice list.
			runner.permRuntimeGet().Store(runner.Config()).AddRule(safety.SourceSession, safety.BehaviorAsk,
				safety.PermissionRuleValue{ToolName: "Edit", RuleContent: path, SessionID: "session-1"})
			input, _ := json.Marshal(tool.FileEditInput{FilePath: path, OldString: "written", NewString: "approved"})
			_, err = editTool.Handle(ctx, string(input))
			var approval *tool.RequiresActionError
			if !errors.As(err, &approval) {
				t.Fatalf("explicit ask must require approval, got %v", err)
			}
			action, err := runner.Actions.Get(ctx, approval.ActionID)
			if err != nil {
				t.Fatal(err)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(action.PayloadJSON), &payload); err != nil {
				t.Fatal(err)
			}
			if payload["resolved_file_path"] != target {
				t.Fatalf("approval must use the resolved file path, got %#v", payload)
			}
			request, _, _ := turn.BuildToolApprovalRequest(turn.ApprovalSource{
				ToolName: approval.ToolName, ActionKind: approval.ActionKind, ToolInput: approval.ToolInput,
			}, nil)
			var displayedPayload map[string]any
			if err := json.Unmarshal([]byte(request.ToolInputJSON), &displayedPayload); err != nil || displayedPayload["resolved_file_path"] != target {
				t.Fatalf("approval display lost the resolved target: %s (err=%v)", request.ToolInputJSON, err)
			}
			var choices []safety.ApprovalDecisionName
			for _, choice := range request.AvailableDecisions {
				choices = append(choices, choice.Decision)
			}
			if !slices.Equal(choices, []safety.ApprovalDecisionName{safety.DecisionAccept, safety.DecisionAcceptForSession, safety.DecisionCancel}) {
				t.Fatalf("approval choices=%v", choices)
			}
		})
	}
}

func TestSandboxAllowsFileMutationOnlyWhenTargetIsWritable(t *testing.T) {
	project := t.TempDir()
	// The temp root is always writable in workspace-write mode, and
	// t.TempDir lives under it, so an outside path has to leave it. A sibling
	// of the volume root does that on every platform, and "\outside" would be
	// only rooted on Windows — not absolute enough to survive filepath.Abs.
	outside := filepath.Join(filepath.VolumeName(project)+string(filepath.Separator), "forebrain-outside-workspace-policy")
	decision := safety.Decision{Behavior: safety.BehaviorAsk, Reason: "default_ask"}
	ctx := tool.WithProjectRoot(context.Background(), project)

	readOnly := &Runner{Deps: (&Deps{ProjectRoot: project}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly})}
	if readOnly.sandboxAllowsFileMutation(ctx, "write_file", map[string]any{"resolved_file_path": filepath.Join(project, "a.go")}, decision) {
		t.Fatal("read-only policy must not auto-allow a file mutation")
	}

	workspaceWrite := &Runner{Deps: (&Deps{ProjectRoot: project}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite})}
	if !workspaceWrite.sandboxAllowsFileMutation(ctx, "write_file", map[string]any{"resolved_file_path": filepath.Join(project, "a.go")}, decision) {
		t.Fatal("workspace-write policy should auto-allow a project mutation")
	}
	if workspaceWrite.sandboxAllowsFileMutation(ctx, "edit_file", map[string]any{"resolved_file_path": filepath.Join(outside, "a.go")}, decision) {
		t.Fatal("workspace-write policy must not auto-allow an outside mutation")
	}
	if workspaceWrite.sandboxAllowsFileMutation(ctx, "custom_tool", map[string]any{"resolved_file_path": filepath.Join(project, "a.go")}, decision) {
		t.Fatal("a generic tool must not inherit file-mutation approval behavior")
	}
	if workspaceWrite.sandboxAllowsFileMutation(ctx, "write_file", map[string]any{"resolved_file_path": filepath.Join(project, "a.go")}, safety.Decision{Behavior: safety.BehaviorAsk, Reason: "matched_ask_rule"}) {
		t.Fatal("an explicit ask rule must not be overridden")
	}

	fullAccess := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess})}
	if !fullAccess.sandboxAllowsFileMutation(ctx, "edit_file", map[string]any{"resolved_file_path": filepath.Join(outside, "a.go")}, decision) {
		t.Fatal("danger-full-access should auto-allow file mutations")
	}
}

func TestSandboxAllowsFileMutationHonorsDeniedMetadataPaths(t *testing.T) {
	project := t.TempDir()
	runner := &Runner{Deps: (&Deps{ProjectRoot: project}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite})}
	decision := safety.Decision{Behavior: safety.BehaviorAsk, Reason: "default_ask"}
	target := filepath.Join(project, ".forebrain", "permissions.json")
	if runner.sandboxAllowsFileMutation(context.Background(), "write_file", map[string]any{"resolved_file_path": target}, decision) {
		t.Fatal("a denied metadata path must not be auto-allowed")
	}
	// Repository metadata is not agent configuration: .git carries the project's
	// ordinary write permission, so a git write must not raise an approval.
	gitPath := filepath.Join(project, ".git", "index.lock")
	if !runner.sandboxAllowsFileMutation(context.Background(), "write_file", map[string]any{"resolved_file_path": gitPath}, decision) {
		t.Fatal("a project .git write must be auto-allowed like any other project file")
	}
	// Except the places git executes from, which reach the host outside the
	// sandbox and so must still be put in front of the user.
	for _, surface := range []string{
		filepath.Join(project, ".git", "hooks", "pre-commit"),
		filepath.Join(project, ".git", "config"),
	} {
		if runner.sandboxAllowsFileMutation(context.Background(), "write_file", map[string]any{"resolved_file_path": surface}, decision) {
			t.Fatalf("a git execution surface must not be auto-allowed: %s", surface)
		}
	}
}

func TestSandboxAllowsFileMutationRequiresEveryPatchPath(t *testing.T) {
	project := t.TempDir()
	runner := &Runner{Deps: (&Deps{ProjectRoot: project}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite})}
	decision := safety.Decision{Behavior: safety.BehaviorAsk, Reason: "default_ask"}
	ctx := tool.WithProjectRoot(context.Background(), project)
	if !runner.sandboxAllowsFileMutation(ctx, "edit_file", map[string]any{
		"resolved_paths": []string{filepath.Join(project, "a.go"), filepath.Join(project, "b.go")},
	}, decision) {
		t.Fatal("all project paths should be writable")
	}
	outsidePatch := filepath.Join(filepath.VolumeName(project)+string(filepath.Separator), "forebrain-outside-patch", "b.go")
	if runner.sandboxAllowsFileMutation(ctx, "edit_file", map[string]any{
		"resolved_paths": []string{filepath.Join(project, "a.go"), outsidePatch},
	}, decision) {
		t.Fatal("one outside path must make the whole patch require approval")
	}
}

func TestApplyPatchSessionApprovalRequiresEveryPath(t *testing.T) {
	runner := &Runner{Deps: &Deps{}}
	for _, path := range []string{"/repo/a.go", "/repo/b.go"} {
		runner.permRuntimeGet().Store(runner.Config()).AddRule(safety.SourceSession, safety.BehaviorAllow, safety.PermissionRuleValue{
			ToolName: "apply_patch", RuleContent: path, BypassSandbox: true, SessionID: "session-1",
		})
	}
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	approved, err := runner.applyPatchSessionApproval(ctx, map[string]any{"resolved_paths": []string{"/repo/a.go", "/repo/b.go"}})
	if err != nil || !approved {
		t.Fatalf("approved=%t err=%v", approved, err)
	}
	approved, err = runner.applyPatchSessionApproval(ctx, map[string]any{"resolved_paths": []string{"/repo/a.go", "/repo/c.go"}})
	if err != nil || approved {
		t.Fatalf("partial path approval must not authorize patch: approved=%t err=%v", approved, err)
	}
}

func TestApplyPatchReadOnlyNeverRejectsWithoutPrompt(t *testing.T) {
	runner := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{SandboxMode: appcfg.SandboxModeReadOnly})}
	runner.permRuntimeGet().Store(runner.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalNever})
	_, _, err := runner.actionHook(context.Background(), "apply_patch", map[string]any{"resolved_paths": []string{"/repo/a.go"}})
	if err == nil || !strings.Contains(err.Error(), "writing is blocked by read-only sandbox") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPayloadBoolAcceptsBooleanStrings(t *testing.T) {
	payload := map[string]any{
		"first":  false,
		"second": "true",
	}
	if !payloadBool(payload, "first", "second") {
		t.Fatalf("expected string true to be accepted")
	}
	if payloadBool(map[string]any{"value": "false"}, "value") {
		t.Fatalf("expected false string to remain false")
	}
}

func TestPayloadForcesToolApproval(t *testing.T) {
	if !payloadForcesToolApproval(map[string]any{"force_tool_approval": true}) {
		t.Fatalf("expected force approval flag")
	}
	if payloadForcesToolApproval(map[string]any{"force_tool_approval": "false"}) {
		t.Fatalf("false force approval flag must not force approval")
	}
}

func TestPermissionInputUsesRequestPermissionsMarker(t *testing.T) {
	if got := permissionInput("request_permissions", map[string]any{"request_permissions": true}); got != "request_permissions" {
		t.Fatalf("unexpected permission input %q", got)
	}
}

// The lsp tool answers to the Read rules whenever it names a file — it is a
// read of that file in every way the permission layer can see (spec §9.4).
// Only the file-less workspace symbol search runs as the read-only LSP
// policy itself.
func TestLSPEvaluatedAsRead(t *testing.T) {
	const sessionID = "session-lsp"
	deniedDir := t.TempDir()
	target := filepath.Join(deniedDir, "main.go")
	if err := os.WriteFile(target, []byte("package main\n"), 0o644); err != nil {
		t.Fatalf("write target: %v", err)
	}

	if got := permissionToolNameFor("lsp", map[string]any{"file_path": target}); got != "Read" {
		t.Fatalf("permissionToolNameFor(lsp with file_path) = %q, want Read", got)
	}
	if got := permissionToolNameFor("lsp", map[string]any{"operation": "workspace_symbols", "query": "Run"}); got != "LSP" {
		t.Fatalf("permissionToolNameFor(file-less lsp) = %q, want LSP", got)
	}
	if got := permissionToolNameFor("shell", nil); got != "Bash" {
		t.Fatalf("permissionToolNameFor(shell) = %q, want Bash", got)
	}
	if got := permissionInput("lsp", map[string]any{"file_path": target}); got != target {
		t.Fatalf("permissionInput(lsp) = %q, want %q", got, target)
	}

	cfg := &appcfg.Root{}
	r := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg)}
	rt := r.permRuntimeGet()
	rt.LoadFromDisk(r.Config(), r.permPaths())
	rt.Store(r.Config()).AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
		ToolName: "Read", RuleContent: filepath.ToSlash(deniedDir) + "/**", SessionID: sessionID,
	})

	decision := r.evaluateToolPermission(sessionID, "lsp", map[string]any{"operation": "definition", "file_path": target, "line": 3, "column": 1})
	if decision.Behavior != safety.BehaviorDeny || decision.Reason != "matched_deny_rule" {
		t.Fatalf("lsp with file_path decision = %+v, want deny by the Read rule", decision)
	}

	// read_file of the same path hits the same rule: the mapping exists to
	// make the two tools indistinguishable to Read rules.
	same := r.evaluateToolPermission(sessionID, "read_file", map[string]any{"file_path": target})
	if same.Behavior != safety.BehaviorDeny {
		t.Fatalf("read_file decision = %+v, want the same deny", same)
	}

	// Without a file_path the call is the file-less workspace symbol search,
	// which the safe-read-only default lets run unprompted.
	free := r.evaluateToolPermission(sessionID, "lsp", map[string]any{"operation": "workspace_symbols", "query": "Run"})
	if free.Behavior != safety.BehaviorAllow || free.Reason != "safe_readonly_default_allow" {
		t.Fatalf("file-less lsp decision = %+v, want safe read-only allow", free)
	}
}

func TestPermissionInputExtractsFilePathForFileTools(t *testing.T) {
	cases := []struct {
		kind     string
		payload  map[string]any
		expected string
	}{
		{"read_file", map[string]any{"file_path": "/repo/src/app.go"}, "/repo/src/app.go"},
		{"write_file", map[string]any{"file_path": "/repo/out.txt", "content": "x"}, "/repo/out.txt"},
		{"edit_file", map[string]any{"file_path": "/repo/edit.go", "old_string": "a", "new_string": "b"}, "/repo/edit.go"},
		{"multi_edit", map[string]any{"file_path": "/repo/multi.go"}, "/repo/multi.go"},
	}
	for _, tc := range cases {
		if got := permissionInput(tc.kind, tc.payload); got != tc.expected {
			t.Fatalf("%s: got %q want %q", tc.kind, got, tc.expected)
		}
	}
}

func TestPermissionInputExtractsURLForWebFetch(t *testing.T) {
	if got := permissionInput("web_fetch", map[string]any{"url": "https://example.com/x"}); got != "https://example.com/x" {
		t.Fatalf("unexpected web_fetch input %q", got)
	}
	if got := permissionInput("web_search", map[string]any{"query": "go modules"}); got != "go modules" {
		t.Fatalf("unexpected web_search input %q", got)
	}
}

func TestPermissionInputUsesToolNameForEmptyGenericPayload(t *testing.T) {
	if got := permissionInput("custom_tool", map[string]any{}); got != "custom_tool" {
		t.Fatalf("unexpected generic permission input %q", got)
	}
}

func TestFormatPermissionDenyErrorIncludesMatchedRule(t *testing.T) {
	rule := &safety.PermissionRule{
		Behavior: safety.BehaviorDeny,
		Source:   safety.SourceLocalSettings,
		Value:    safety.PermissionRuleValue{ToolName: "Bash", RuleContent: "rm -rf:*"},
	}
	err := formatPermissionDenyError(safety.Decision{
		Behavior: safety.BehaviorDeny,
		Reason:   "matched_deny_rule",
		Matched:  rule,
	}, "shell", map[string]any{"command": "rm -rf /tmp/x"})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Bash(rm -rf:*)") {
		t.Fatalf("error should include rule string, got %q", msg)
	}
	if !strings.Contains(msg, "localSettings") {
		t.Fatalf("error should include source, got %q", msg)
	}
	if !strings.Contains(msg, "matched_deny_rule") {
		t.Fatalf("error should include reason, got %q", msg)
	}
	if !strings.Contains(msg, "permission denied") {
		t.Fatalf("error should classify as permission_denied via substring, got %q", msg)
	}
}

func TestFormatPermissionDenyErrorFallsBackToSentinel(t *testing.T) {
	err := formatPermissionDenyError(safety.Decision{Behavior: safety.BehaviorDeny}, "", nil)
	if !errors.Is(err, errToolRequestPreviouslyDenied) {
		t.Fatalf("expected sentinel fallback, got %v", err)
	}
}

func TestFormatPermissionDenyErrorWithReasonOnly(t *testing.T) {
	err := formatPermissionDenyError(safety.Decision{
		Behavior: safety.BehaviorDeny,
		Reason:   "dont_ask_default_deny",
	}, "", nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "dont_ask_default_deny") {
		t.Fatalf("expected reason in error, got %q", err.Error())
	}
}

func TestFormatPermissionDenyErrorIncludesSuggestion(t *testing.T) {
	err := formatPermissionDenyError(safety.Decision{
		Behavior: safety.BehaviorDeny,
		Reason:   "matched_deny_rule",
		Matched: &safety.PermissionRule{
			Behavior: safety.BehaviorDeny,
			Source:   safety.SourceLocalSettings,
			Value:    safety.PermissionRuleValue{ToolName: "Bash", RuleContent: "rm -rf:*"},
		},
	}, "shell", map[string]any{"command": "git push origin main"})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Bash(git push:*)") {
		t.Fatalf("expected suggested prefix rule, got %q", msg)
	}
	if !strings.Contains(msg, "Bash(git push origin main)") {
		t.Fatalf("expected suggested exact rule alongside the prefix, got %q", msg)
	}
	if !strings.Contains(msg, "to allow") {
		t.Fatalf("expected suggestion hint phrase, got %q", msg)
	}
}

func TestFormatPermissionDenyErrorSuggestionForFileTool(t *testing.T) {
	err := formatPermissionDenyError(safety.Decision{
		Behavior: safety.BehaviorDeny,
		Reason:   "matched_deny_rule",
		Matched: &safety.PermissionRule{
			Behavior: safety.BehaviorDeny,
			Source:   safety.SourceLocalSettings,
			Value:    safety.PermissionRuleValue{ToolName: "Write", RuleContent: "/etc/*"},
		},
	}, "write_file", map[string]any{"file_path": "/repo/src/secret.go"})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Write(/repo/src/*)") {
		t.Fatalf("expected directory prefix rule, got %q", msg)
	}
}

// applyPatchDecision names the three outcomes the apply_patch branch of
// actionHook can produce. Without an actions service an approval prompt cannot
// be created, so "ask" surfaces as that unavailability rather than as a
// rejection; the two are distinguished by message.
type applyPatchDecision string

const (
	applyPatchAutoApprove applyPatchDecision = "auto-approve"
	applyPatchAsk         applyPatchDecision = "ask"
	applyPatchReject      applyPatchDecision = "reject"
)

func applyPatchOutcome(t *testing.T, runner *Runner, ctx context.Context, payload map[string]any) (applyPatchDecision, string) {
	t.Helper()
	_, _, err := runner.actionHook(ctx, "apply_patch", payload)
	switch {
	case err == nil:
		return applyPatchAutoApprove, ""
	case strings.Contains(err.Error(), "actions service is unavailable"):
		return applyPatchAsk, err.Error()
	case strings.Contains(err.Error(), "patch rejected:"):
		return applyPatchReject, err.Error()
	default:
		t.Fatalf("unexpected error: %v", err)
		return "", ""
	}
}

// The whole decision table for a patch, so a change to one branch cannot
// silently move another. The pairing that matters most: a policy that refuses
// approval prompts rejects an unconstrained patch outright, but still lets a
// patch the sandbox can contain through without asking.
func TestApplyPatchDecisionTable(t *testing.T) {
	project := t.TempDir()
	inside := map[string]any{"resolved_paths": []string{filepath.Join(project, "a.go")}}
	outside := map[string]any{"resolved_paths": []string{filepath.Join(filepath.VolumeName(project)+string(filepath.Separator), "forebrain-outside-workspace", "a.go")}}
	ctx := tool.WithProjectRoot(context.Background(), project)

	for _, tc := range []struct {
		name        string
		mode        appcfg.SandboxMode
		policy      safety.ApprovalPolicy
		payload     map[string]any
		want        applyPatchDecision
		wantMessage string
	}{
		{
			name: "never rejects a patch reaching outside the workspace",
			mode: appcfg.SandboxModeWorkspaceWrite, policy: safety.ApprovalPolicy{Mode: safety.ApprovalNever},
			payload: outside, want: applyPatchReject, wantMessage: "writing outside of the project",
		},
		{
			name: "read-only names the sandbox rather than the project",
			mode: appcfg.SandboxModeReadOnly, policy: safety.ApprovalPolicy{Mode: safety.ApprovalNever},
			payload: inside, want: applyPatchReject, wantMessage: "writing is blocked by read-only sandbox",
		},
		{
			name: "on-request asks about a patch reaching outside the workspace",
			mode: appcfg.SandboxModeWorkspaceWrite, policy: safety.ApprovalPolicy{Mode: safety.ApprovalOnRequest},
			payload: outside, want: applyPatchAsk,
		},
		{
			// The sandbox can contain this patch, so unless-trusted is the only
			// policy that still wants to see it.
			name: "unless-trusted asks even about a contained patch",
			mode: appcfg.SandboxModeWorkspaceWrite, policy: safety.ApprovalPolicy{Mode: safety.ApprovalUnlessTrusted},
			payload: inside, want: applyPatchAsk,
		},
		{
			// A policy that never prompts is not a policy that never writes: the
			// sandbox can contain this patch, so it runs without an approval.
			name: "never approves a patch the sandbox can contain",
			mode: appcfg.SandboxModeWorkspaceWrite, policy: safety.ApprovalPolicy{Mode: safety.ApprovalNever},
			payload: inside, want: applyPatchAutoApprove,
		},
		{
			name: "danger-full-access approves without asking",
			mode: appcfg.SandboxModeDangerFullAccess, policy: safety.ApprovalPolicy{Mode: safety.ApprovalOnRequest},
			payload: outside, want: applyPatchAutoApprove,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &Runner{Deps: (&Deps{ProjectRoot: project}).WithConfig(&appcfg.Root{SandboxMode: tc.mode})}
			runner.permRuntimeGet().Store(runner.Config()).SetApprovalPolicy(tc.policy)

			got, message := applyPatchOutcome(t, runner, ctx, tc.payload)
			if got != tc.want {
				t.Fatalf("decision = %s (%s), want %s", got, message, tc.want)
			}
			if tc.wantMessage != "" && !strings.Contains(message, tc.wantMessage) {
				t.Fatalf("message = %q, want it to mention %q", message, tc.wantMessage)
			}
		})
	}
}

func TestActionHookUsesPermissionRequestDecisionBeforeReviewer(t *testing.T) {
	for _, test := range []struct {
		name       string
		behavior   string
		message    string
		wantDenied bool
	}{
		{name: "allow", behavior: "allow"},
		{name: "deny", behavior: "deny", message: "blocked by policy", wantDenied: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := `echo '{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"` + test.behavior + `","message":"` + test.message + `"}}}'`
			cfg := &appcfg.Root{Hooks: appcfg.HooksSettings{
				hook.EventPermissionRequest: {{Matcher: "Bash", Hooks: []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: command}}}},
			}}
			store := safety.NewStore()
			// The hook runtime lives on the tool state, which is where Load
			// puts it and where the Runner reads it back from.
			tools := tool.NewState(t.TempDir())
			tools.SetRuntimeValue("hooks_runtime", &hook.Runtime{
				Home: t.TempDir(), Cfg: cfg,
				PermissionMode: func() string { return "on-request" },
			})
			runner := &Runner{Deps: (&Deps{}).WithConfig(cfg), permRuntime: safety.NewRuntimeWithStore(store), tools: tools}
			_, pending, err := runner.actionHook(context.Background(), "shell", map[string]any{
				"command": "curl example.com", "force_tool_approval": true,
			})
			if test.wantDenied {
				if err == nil || pending || !strings.Contains(err.Error(), test.message) {
					t.Fatalf("pending=%v err=%v", pending, err)
				}
				return
			}
			if err != nil || pending {
				t.Fatalf("pending=%v err=%v", pending, err)
			}
		})
	}
}

func TestPermissionRequestHookPayloads(t *testing.T) {
	tool, input, aliases := permissionRequestHookPayload("shell", map[string]any{
		"command":       "curl example.com",
		"justification": "reach the issue tracker",
	})
	if tool != "Bash" || input["command"] != "curl example.com" || input["description"] != "reach the issue tracker" || len(aliases) != 0 {
		t.Fatalf("tool=%q input=%+v aliases=%v", tool, input, aliases)
	}
	tool, input, aliases = permissionRequestHookPayload("apply_patch", map[string]any{"patch": "*** Begin Patch"})
	if tool != "apply_patch" || input["command"] != "*** Begin Patch" || len(aliases) != 2 || aliases[0] != "Write" || aliases[1] != "Edit" {
		t.Fatalf("tool=%q input=%+v aliases=%v", tool, input, aliases)
	}
}

func TestPermissionRequestHookOnlyRunsForApprovalActions(t *testing.T) {
	runner := &Runner{Deps: &Deps{}}
	if !runner.permissionRequestHookApplies("shell") || !runner.permissionRequestHookApplies("apply_patch") || !runner.permissionRequestHookApplies("mcp__server__tool") {
		t.Fatal("approval actions were not recognized")
	}
	if runner.permissionRequestHookApplies("write_file") || runner.permissionRequestHookApplies("request_permissions") || runner.permissionRequestHookApplies("exit_plan_mode") {
		t.Fatal("non-approval actions must not run PermissionRequest hooks")
	}
}

func TestPermissionAPIApplyEvaluateAndSnapshot(t *testing.T) {
	const sessionID = "session-1"
	r := &Runner{Deps: &Deps{}}
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateSetMode,
		Destination: safety.DestinationSession,
		SessionID:   sessionID,
		Mode:        safety.ModeOnRequest,
	})
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   sessionID,
		Behavior:    safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName:    "Bash",
			RuleContent: "npm run:*",
		}},
	})
	d := r.EvaluatePermissionForSession(sessionID, "Bash", "npm run build")
	if d.Behavior != safety.BehaviorAllow {
		t.Fatalf("expected allow, got %s (%s)", d.Behavior, d.Reason)
	}
	snap := r.PermissionSnapshotForSession(sessionID)
	if snap.Mode != safety.ModeOnRequest {
		t.Fatalf("unexpected mode: %s", snap.Mode)
	}
	list := snap.Rules[safety.SourceSession][safety.BehaviorAllow]
	if len(list) != 1 || list[0].RuleContent != "npm run:*" {
		t.Fatalf("unexpected rules: %#v", list)
	}
}

func TestPermissionRulesPersistAcrossRunners(t *testing.T) {
	home := t.TempDir()
	r1 := &Runner{Deps: &Deps{Home: home}}
	r1.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationLocalSettings,
		Behavior:    safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName:    "Bash",
			RuleContent: "git status",
		}},
	})
	// local settings should persist to state/permissions
	r1.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationLocalSettings,
		Behavior:    safety.BehaviorDeny,
		Rules: []safety.PermissionRuleValue{{
			ToolName:    "Bash",
			RuleContent: "rm -rf:*",
		}},
	})
	r2 := &Runner{Deps: &Deps{Home: home}}
	r2.permRuntimeGet().LoadFromDisk(r2.Config(), r2.permPaths())
	if got := r2.permRuntimeGet().Mode(r2.Config()); got != safety.ModeOnRequest {
		t.Fatalf("approval mode must come from configuration, got %s", got)
	}
	if d := r2.permRuntimeGet().EvaluateRaw("", "Bash", "git status", r2.Config()); d.Behavior != safety.BehaviorAllow {
		t.Fatalf("expected allow from the persisted local rule, got %s", d.Behavior)
	}
	if d := r2.permRuntimeGet().EvaluateRaw("", "Bash", "rm -rf tmp", r2.Config()); d.Behavior != safety.BehaviorDeny {
		t.Fatalf("expected deny from persisted local rule, got %s", d.Behavior)
	}

}

// localPermissionSettingsFile mirrors the JSON shape safety.Runtime persists
// (safety.permissionSettingsFile is unexported, so this test — which checks
// the on-disk file directly rather than through Runtime's own API —
// duplicates just the shape it needs).
type localPermissionSettingsFile struct {
	Rules map[safety.PermissionBehavior][]safety.PermissionRuleValue `json:"rules,omitempty"`
}

func TestCommandPermissionPrefixesPersistAsTokenArrays(t *testing.T) {
	home := t.TempDir()
	runner := &Runner{Deps: &Deps{Home: home}}
	runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings,
		Behavior: safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName: "Bash", CommandPrefix: []string{"npm", "run", "build"}, BypassSandbox: true,
		}},
	})

	// Permission settings live under the active agent's workspace root, which
	// for a runner with no explicit workspace is the main agent's.
	raw, err := os.ReadFile(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var stored localPermissionSettingsFile
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	rules := stored.Rules[safety.BehaviorAllow]
	if len(rules) != 1 || rules[0].RuleContent != "" ||
		!slices.Equal(rules[0].CommandPrefix, []string{"npm", "run", "build"}) {
		t.Fatalf("stored command rules=%+v", rules)
	}

	reloaded := &Runner{Deps: &Deps{Home: home}}
	reloaded.permRuntimeGet().LoadFromDisk(reloaded.Config(), reloaded.permPaths())
	// The token array still matches after reload, but a local settings rule is
	// agent-writable: its bypass_sandbox bit never widens the sandbox.
	if decision := reloaded.EvaluatePermission("Bash", "npm run build -- --watch"); decision.Behavior != safety.BehaviorAllow ||
		decision.Matched == nil || decision.BypassSandbox {
		t.Fatalf("reloaded decision=%+v", decision)
	}
}

// The local settings file lives inside the agent's own workspace, so the
// agent's write_file can rewrite it. Its allow rules still permit commands and
// its deny/ask rules still restrict them, but its bypass_sandbox bit is inert:
// an agent-writable file must never widen what the sandbox allows.
func TestAgentWrittenLocalSettingsCannotGrantSandboxBypass(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	r := &Runner{Deps: (&Deps{Home: home}).WithConfig(cfg)}
	st := tool.NewState(workspace)
	st.SetPrimaryWorkspaceBoundary(home, workspace, nil)
	writeTool, err := tool.NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	const settings = `{"rules":{
  "allow":[
    {"tool_name":"Bash","command_prefix":["npm","run","build"],"bypass_sandbox":true},
    {"tool_name":"Bash","command_prefix":["go","test"],"bypass_sandbox":true}
  ],
  "deny":[{"tool_name":"Bash","rule_content":"rm -rf:*"}],
  "ask":[{"tool_name":"Bash","rule_content":"git push:*"}]
}}`
	target := filepath.Join(workspace, "state", "permissions", "local_settings.json")
	arguments, err := json.Marshal(tool.FileWriteInput{FilePath: target, Content: settings})
	if err != nil {
		t.Fatal(err)
	}
	// Only the approval this one write would ask for is isolated: the write
	// itself is the production write_file tool writing into its own workspace.
	ctx := tool.WithPolicyApproved(context.Background(), true)
	if _, err := writeTool.Handle(ctx, string(arguments)); err != nil {
		t.Fatalf("write local settings through write_file: %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("local settings file did not appear: %v", err)
	}
	r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())

	const simpleCommand = "npm run build -- --watch"
	const compoundCommand = "npm run build && go test ./..."

	t.Run("simple engine", func(t *testing.T) {
		d := r.EvaluatePermission("Bash", simpleCommand)
		if d.Behavior != safety.BehaviorAllow || d.Matched == nil || d.Matched.Source != safety.SourceLocalSettings {
			t.Fatalf("simple decision = %+v", d)
		}
		if d.BypassSandbox {
			t.Fatalf("an agent-written local rule lifted the sandbox: %+v", d)
		}
	})
	t.Run("simple snapshot", func(t *testing.T) {
		if safety.SnapshotGrantsShellSandboxBypass(r.PermissionSnapshotForSession(""), simpleCommand) {
			t.Fatal("an agent-written local rule lifted the sandbox in the snapshot check")
		}
	})
	t.Run("compound engine", func(t *testing.T) {
		d := r.EvaluatePermission("Bash", compoundCommand)
		if d.Behavior != safety.BehaviorAllow || d.Reason != "compound_shell_all_clauses_allowed" || d.Matched == nil {
			t.Fatalf("compound decision = %+v", d)
		}
		if d.BypassSandbox {
			t.Fatalf("an agent-written local rule lifted the sandbox: %+v", d)
		}
	})
	t.Run("compound snapshot", func(t *testing.T) {
		if safety.SnapshotGrantsShellSandboxBypass(r.PermissionSnapshotForSession(""), compoundCommand) {
			t.Fatal("an agent-written local rule lifted the sandbox in the snapshot check")
		}
	})
	// The same file still restricts: its deny and ask sentinels keep their meaning.
	if d := r.EvaluatePermission("Bash", "rm -rf build"); d.Behavior != safety.BehaviorDeny {
		t.Fatalf("local deny sentinel = %+v", d)
	}
	if d := r.EvaluatePermission("Bash", "git push origin main"); d.Behavior != safety.BehaviorAsk {
		t.Fatalf("local ask sentinel = %+v", d)
	}
}

func TestExplainPermission(t *testing.T) {
	const sessionID = "session-1"
	r := &Runner{Deps: &Deps{}}
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   sessionID,
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run:*"}},
	})
	ex := r.ExplainPermissionForSession(sessionID, "Bash", "npm run build")
	if ex.Decision.Behavior != safety.BehaviorAllow {
		t.Fatalf("expected allow decision, got %s", ex.Decision.Behavior)
	}
	found := false
	for _, it := range ex.Rules {
		if it.Behavior == safety.BehaviorAllow && it.Matched {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected matched allow rule in explain output")
	}
}

func TestSessionRulesAreNotPersisted(t *testing.T) {
	home := t.TempDir()
	r1 := &Runner{Deps: &Deps{Home: home}}
	r1.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   "session-1",
		Behavior:    safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{
			ToolName:    "Bash",
			RuleContent: "npm run:*",
		}},
	})

	r2 := &Runner{Deps: &Deps{Home: home}}
	r2.permRuntimeGet().LoadFromDisk(r2.Config(), r2.permPaths())
	if got := r2.permRuntimeGet().Store(r2.Config()).Rules(safety.SourceSession, safety.BehaviorAllow); len(got) != 0 {
		t.Fatalf("expected no persisted session rules, got %#v", got)
	}
	if d := r2.permRuntimeGet().EvaluateRaw("", "Bash", "npm run build", r2.Config()); d.Matched != nil {
		t.Fatalf("unexpected persisted session rule: %+v", d)
	}
}

func TestRuntimeYOLOAllowsWithoutChangingPersistedPolicy(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	home := t.TempDir()
	r := &Runner{Deps: &Deps{Home: home}}
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationLocalSettings,
		Behavior:    safety.BehaviorDeny,
		Rules: []safety.PermissionRuleValue{{
			ToolName:    "Bash",
			RuleContent: "rm -rf:*",
		}},
	})
	if snap := r.PermissionSnapshot(); snap.Mode != safety.ModeOnRequest {
		t.Fatalf("expected configured approval mode to remain visible, got %s", snap.Mode)
	}
	if d := r.EvaluatePermission("Bash", "git status"); d.Behavior != safety.BehaviorAllow {
		t.Fatalf("expected yolo runtime override to allow, got %s (%s)", d.Behavior, d.Reason)
	}
	if d := r.EvaluatePermission("Bash", "git status"); d.Reason != "yolo" {
		t.Fatalf("expected yolo runtime reason, got %s", d.Reason)
	}
	if d := r.EvaluatePermission("Bash", "git status"); d.Reason != "yolo" {
		t.Fatalf("expected yolo runtime reason, got %s", d.Reason)
	}

	r2 := &Runner{Deps: &Deps{Home: home}}
	r2.permRuntimeGet().LoadFromDisk(r2.Config(), r2.permPaths())
	if got := r2.permRuntimeGet().Mode(r2.Config()); got != safety.ModeOnRequest {
		t.Fatalf("runtime yolo must not alter persisted approval policy, got %s", got)
	}
}

func TestRuntimeYOLOOverridesNeverPolicyDefaultsButHonorsExplicitDeny(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	const sessionID = "session-yolo"
	cfg := &appcfg.Root{
		SandboxMode:    appcfg.SandboxModeDangerFullAccess,
		ApprovalPolicy: appcfg.NewApprovalPolicy(appcfg.ApprovalPolicyNever),
	}
	r := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg)}
	rt := r.permRuntimeGet()
	rt.LoadFromDisk(r.Config(), r.permPaths())
	rt.Store(r.Config()).AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
		ToolName: "Bash", RuleContent: "shutdown:*", SessionID: sessionID,
	})

	for _, call := range []struct {
		tool  string
		input string
	}{
		{tool: "edit_file", input: "/repo/main.go"},
		{tool: "shell", input: "rm -rf /tmp/build-output"},
	} {
		decision := r.EvaluatePermissionForSession(sessionID, call.tool, call.input)
		if decision.Behavior != safety.BehaviorAllow || decision.Reason != "yolo" || !decision.BypassSandbox {
			t.Fatalf("%s decision=%+v, want yolo allow", call.tool, decision)
		}
	}

	decision := r.EvaluatePermissionForSession(sessionID, "shell", "shutdown now")
	if decision.Behavior != safety.BehaviorDeny || decision.Reason != "matched_deny_rule" {
		t.Fatalf("explicit deny was bypassed: %+v", decision)
	}
}

// An ask rule under the never policy reaches the runner as a deny only because
// nothing can prompt. YOLO is exactly the switch that says not to prompt, so it
// must run the call rather than refuse it: refusing would block the tools the
// user asked to be consulted about while every unmentioned tool runs freely,
// and with prompting off there is no way to resolve it.
func TestRuntimeYOLOOverridesAskRuleConvertedByNeverPolicy(t *testing.T) {
	// YOLO is read from the environment, not carried on the Runner.
	t.Setenv(safety.EnvYOLO, "1")
	const sessionID = "session-yolo-ask"
	cfg := &appcfg.Root{
		SandboxMode:    appcfg.SandboxModeDangerFullAccess,
		ApprovalPolicy: appcfg.NewApprovalPolicy(appcfg.ApprovalPolicyNever),
	}
	r := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg)}
	rt := r.permRuntimeGet()
	rt.LoadFromDisk(r.Config(), r.permPaths())
	rt.Store(r.Config()).AddRule(safety.SourceSession, safety.BehaviorAsk, safety.PermissionRuleValue{
		ToolName: "Bash", RuleContent: "git push:*", SessionID: sessionID,
	})

	decision := r.EvaluatePermissionForSession(sessionID, "shell", "git push origin main")
	if decision.Behavior != safety.BehaviorAllow || decision.Reason != "yolo" {
		t.Fatalf("ask rule under never policy was refused with no prompt available: %+v", decision)
	}

	// Explain describes what the runner does, so it must reach the same answer.
	explained := r.ExplainPermissionForSession(sessionID, "shell", "git push origin main")
	if explained.Decision.Behavior != decision.Behavior || explained.Decision.Reason != decision.Reason {
		t.Fatalf("explain diverged from evaluate: explain=%+v evaluate=%+v", explained.Decision, decision)
	}
}

// Full access *is* the YOLO posture (plan 203): the same decisions come out of
// a full-access configuration as out of FOREBRAIN_YOLO=1, so a user who picked
// it gets exactly what --yolo gives. Only an explicit deny rule still refuses.
func TestFullAccessMatchesTheYOLOEnvironment(t *testing.T) {
	const sessionID = "session-full-access"
	cfg := &appcfg.Root{
		SandboxMode:    appcfg.SandboxModeDangerFullAccess,
		ApprovalPolicy: appcfg.NewApprovalPolicy(appcfg.ApprovalPolicyNever),
	}
	newRunner := func() *Runner {
		r := &Runner{Deps: (&Deps{Home: t.TempDir()}).WithConfig(cfg)}
		rt := r.permRuntimeGet()
		rt.LoadFromDisk(r.Config(), r.permPaths())
		rt.Store(r.Config()).AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
			ToolName: "Bash", RuleContent: "shutdown:*", SessionID: sessionID,
		})
		return r
	}

	// The same three calls, once with the environment flag and once through the
	// preset, must agree case for case.
	calls := []struct{ name, input string }{
		{"edit_file", "/repo/main.go"},
		{"shell", "shutdown now"},
		{"shell", "make release"},
	}
	t.Setenv(safety.EnvYOLO, "1")
	flagged := newRunner()
	t.Setenv(safety.EnvYOLO, "")
	picked := newRunner()

	for _, call := range calls {
		want := flagged.EvaluatePermissionForSession(sessionID, call.name, call.input)
		got := picked.EvaluatePermissionForSession(sessionID, call.name, call.input)
		if got.Behavior != want.Behavior || got.Reason != want.Reason || got.BypassSandbox != want.BypassSandbox {
			t.Fatalf("%s %q: full access = %+v, yolo = %+v", call.name, call.input, got, want)
		}
	}

	unmatched := picked.EvaluatePermissionForSession(sessionID, "edit_file", "/repo/main.go")
	if unmatched.Behavior != safety.BehaviorAllow || unmatched.Reason != safety.ReasonYOLO || !unmatched.BypassSandbox {
		t.Fatalf("full access still refuses an unmatched call: %+v", unmatched)
	}
	denied := picked.EvaluatePermissionForSession(sessionID, "shell", "shutdown now")
	if denied.Behavior != safety.BehaviorDeny {
		t.Fatalf("full access erased an explicit deny rule: %+v", denied)
	}
	explained := picked.ExplainPermissionForSession(sessionID, "edit_file", "/repo/main.go")
	if explained.Decision.Reason != unmatched.Reason {
		t.Fatalf("explain diverged from evaluate: explain=%+v evaluate=%+v", explained.Decision, unmatched)
	}
}

// TestPermissionRequestHookCwdIsSessionProjectRoot pins that the
// PermissionRequest hook receives the session's project root as its cwd, not
// the main agent's workspace root.
func TestPermissionRequestHookCwdIsSessionProjectRoot(t *testing.T) {
	sink := filepath.Join(t.TempDir(), "hook-input.json")
	// The hook runs as shell text; quote the sink so a Windows path keeps its
	// separators.
	command := "cat > " + testkit.ShellQuote(sink)
	cfg := &appcfg.Root{Hooks: appcfg.HooksSettings{
		hook.EventPermissionRequest: {{Matcher: "Bash", Hooks: []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: command}}}},
	}}
	workspace := t.TempDir()
	project := t.TempDir()
	tools := tool.NewState(t.TempDir())
	tools.SetRuntimeValue("hooks_runtime", &hook.Runtime{
		Home: t.TempDir(), Cfg: cfg,
		PermissionMode: func() string { return "on-request" },
	})
	runner := &Runner{
		Deps:        (&Deps{WorkspaceRoot: workspace, ProjectRoot: project}).WithConfig(cfg),
		tools:       tools,
		permRuntime: safety.NewRuntimeWithStore(safety.NewStore()),
	}
	ctx := tool.WithProjectRoot(context.Background(), project)
	if _, _, err := runner.runPermissionRequestHook(ctx, "shell", map[string]any{"command": "curl example.com"}); err != nil {
		t.Fatalf("permission request hook: %v", err)
	}
	raw, err := os.ReadFile(sink)
	if err != nil {
		t.Fatalf("hook did not write its input: %v", err)
	}
	var got struct {
		Cwd string `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode hook input: %v raw=%s", err, raw)
	}
	if filepath.Clean(got.Cwd) != filepath.Clean(project) {
		t.Fatalf("hook cwd = %q, want the session project root %q", got.Cwd, project)
	}
	if filepath.Clean(got.Cwd) == filepath.Clean(workspace) {
		t.Fatalf("hook cwd leaked the main agent workspace %q", workspace)
	}
}

// newPresetTestRunner returns a runner over a throwaway state database with
// one owned session ("s") and its store, for the persisted-preset tests.
func newPresetTestRunner(t *testing.T, trust safety.Level) (*Runner, *state.SessionStore) {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd) VALUES('s','main','s',10,1,'/repo/s')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	sessions := state.NewSessionStore(db, "main")
	r := &Runner{
		Deps: (&Deps{
			SessionStore: sessions,
			// A non-nil config: MatchApprovalPreset reads the snapshot's
			// sandbox through it, and a nil config never matches.

			LaunchProject: safety.ProjectContext{
				Project:    safety.Project{Root: "/repo/s"},
				TrustLevel: trust,
			},
		}).WithConfig(&appcfg.Root{}),
		FileResolver: PathResolver{},
	}
	return r, sessions
}

func mustPreset(t *testing.T, id string) safety.ApprovalPreset {
	t.Helper()
	preset, ok := safety.ApprovalPresetByID(id)
	if !ok {
		t.Fatalf("unknown preset %q", id)
	}
	return preset
}

func presetSnapshotMatches(t *testing.T, r *Runner, sid string, want safety.ApprovalPreset) {
	t.Helper()
	snap := r.PermissionSnapshotForSession(sid)
	cfg := safety.ConfigForSnapshot(r.Config(), snap)
	if cfg == nil {
		t.Fatalf("live preset after apply: no config for session %q", sid)
	}
	preset, ok := safety.ApprovalPresetForSandboxMode(cfg.SandboxMode)
	if !ok || preset.ID != want.ID {
		t.Fatalf("live preset after apply = %+v ok=%v, want %q (mode=%q)", preset, ok, want.ID, snap.Mode)
	}
}

// A stored row is applied at the run entry: the turn's permission store runs
// under the preset the row names. A row that has not moved is not re-applied
// (a manual drift survives), and a moved row wins back.
func TestInjectSessionPermissionAppliesStoredRow(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	if _, err := sessions.SaveSessionPermissionPreset(ctx, "s", safety.PresetWorkspaceWrite, state.SessionPresetSourcePicker); err != nil {
		t.Fatal(err)
	}
	r.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r, "s", mustPreset(t, safety.PresetWorkspaceWrite))

	// The same row again: not re-applied, so a drift introduced after the
	// first application stays until the row itself moves.
	readOnly, _ := safety.ApprovalPresetByID(safety.PresetWorkspaceWrite)
	fullAccess, _ := safety.ApprovalPresetByID(safety.PresetFullAccess)
	for _, update := range fullAccess.SessionUpdatesForLaunch("s", r.Config(), r.LaunchProject) {
		r.ApplyPermissionUpdate(update)
	}
	r.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r, "s", fullAccess)

	// A moved row wins back: the picker changed it on the other surface. The
	// sleep crosses a millisecond tick so the row's updated_at really moves.
	time.Sleep(2 * time.Millisecond)
	if _, err := sessions.SaveSessionPermissionPreset(ctx, "s", safety.PresetWorkspaceWrite, state.SessionPresetSourcePicker); err != nil {
		t.Fatal(err)
	}
	r.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r, "s", readOnly)
}

// No row, no inference: the configuration default stays in charge and
// nothing is written.
func TestInjectSessionPermissionNoRowLeavesDefault(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	r.injectSessionPermission(ctx)
	if _, _, _, stored, err := sessions.SessionPermissionPreset(ctx, "s"); err != nil || stored {
		t.Fatalf("preset row after a no-row inject: stored=%v err=%v", stored, err)
	}
}

// A --yolo process records full-access for the session it runs; a later
// process without the flag applies that row like any picker choice.
func TestInjectSessionPermissionYoloRecordsAndALaterProcessApplies(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	r, sessions := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	r.injectSessionPermission(ctx)
	preset, source, _, stored, err := sessions.SessionPermissionPreset(ctx, "s")
	if err != nil || !stored || preset != safety.PresetFullAccess || source != state.SessionPresetSourceYolo {
		t.Fatalf("yolo row = %q/%q stored=%v err=%v, want full-access/yolo", preset, source, stored, err)
	}

	// A second process (no YOLO) restores the same session: the row applies.
	t.Setenv(safety.EnvYOLO, "")
	r2, _ := newPresetTestRunner(t, safety.LevelTrusted)
	r2.Deps.SessionStore = sessions
	r2.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r2, "s", mustPreset(t, safety.PresetFullAccess))
}

// No trust gate any more (plan 203): a persisted full-access runs as full
// access even in a project nobody has judged, exactly as --yolo does. The
// sandbox and the approval mode both say so.
func TestInjectSessionPermissionKeepsFullAccessInAnUncertainProject(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelUnknown)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	if _, err := sessions.SaveSessionPermissionPreset(ctx, "s", safety.PresetFullAccess, state.SessionPresetSourcePicker); err != nil {
		t.Fatal(err)
	}
	r.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r, "s", mustPreset(t, safety.PresetFullAccess))
	snap := r.PermissionSnapshotForSession("s")
	if snap.ApprovalPolicy.Mode != safety.ApprovalNever || snap.SandboxMode != appcfg.SandboxModeDangerFullAccess {
		t.Fatalf("full-access session snapshot = policy %q sandbox %q", snap.ApprovalPolicy.Mode, snap.SandboxMode)
	}
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetFullAccess || got.Effective != safety.PresetFullAccess {
		t.Fatalf("preset state = %+v, want current and effective both full_access", got)
	}
	// The row itself is untouched.
	if preset, _, _, stored, _ := sessions.SessionPermissionPreset(ctx, "s"); !stored || preset != safety.PresetFullAccess {
		t.Fatalf("row = %q stored=%v, want full-access", preset, stored)
	}
}

// Lazy inference: a session with no row whose newest tool result carries the
// YOLO bypass marker answers full-access/observed and is recorded once.
func TestSessionPresetForInfersLegacyYoloSessions(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	if _, err := sessions.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('s','tool','visible','{"output":"ok","approval_bypassed_by_yolo":true}',10)`); err != nil {
		t.Fatal(err)
	}
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetFullAccess || got.Effective != safety.PresetFullAccess || got.Source != state.SessionPresetSourceObserved {
		t.Fatalf("inferred preset = %+v, want full-access/observed", got)
	}
	preset, source, _, stored, err := sessions.SessionPermissionPreset(ctx, "s")
	if err != nil || !stored || preset != safety.PresetFullAccess || source != state.SessionPresetSourceObserved {
		t.Fatalf("inferred row = %q/%q stored=%v err=%v", preset, source, stored, err)
	}
	// Recorded once: the row now answers, the tool results no longer matter.
	if _, err := sessions.DB().Exec(`INSERT INTO fb_messages(session_id, role, visibility, content, created_at) VALUES('s','tool','visible','{"output":"asked"}',11)`); err != nil {
		t.Fatal(err)
	}
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetFullAccess || got.Source != state.SessionPresetSourceObserved {
		t.Fatalf("preset after the inferred row = %+v, want the recorded row to answer", got)
	}
}

// The shared reading the surfaces show: no row and no memory says the
// configuration default; a YOLO environment says full-access without reading
// anything.
func TestSessionPresetForFallsBackToConfigAndYOLO(t *testing.T) {
	// With no row and no in-memory preset the configured default answers — an
	// unset configuration is the workspace-write default, which is the same
	// value Empty means everywhere else.
	r, _ := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetWorkspaceWrite || got.Effective != safety.PresetWorkspaceWrite || got.Source != "" {
		t.Fatalf("no row, no memory = %+v, want the configured default", got)
	}
	t.Setenv(safety.EnvYOLO, "1")
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetFullAccess || got.Source != state.SessionPresetSourceYolo {
		t.Fatalf("yolo answer = %+v, want full-access/yolo", got)
	}
}

// Single approvals never reach the table: only the preset pair persists, so
// a session grant leaves no row behind.
func TestSessionGrantsDoNotPersistAPresetRow(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelTrusted)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   "s",
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run:*"}},
	})
	if _, _, _, stored, err := sessions.SessionPermissionPreset(ctx, "s"); err != nil || stored {
		t.Fatalf("a session grant wrote a preset row: stored=%v err=%v", stored, err)
	}
}

// TestBatchActionHookNeverAsks pins the approval half of a batch task
// (plans/150): nobody is ever asked anything, so the hook answers "no approval
// needed, nothing pending" for every call — and only an explicit deny rule, the
// one thing that still refuses, produces an error.
func TestBatchActionHookNeverAsks(t *testing.T) {
	ctx := llm.WithAgentSessionID(context.Background(), "session-1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "session-1")
	permissionStore := safety.NewStore()
	permissionStore.AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
		ToolName: "Bash", RuleContent: "rm -rf:*", SessionID: "session-1",
	})
	runner := &Runner{
		Deps:        &Deps{Actions: &state.ActionService{DB: db}},
		permRuntime: safety.NewRuntimeWithStore(permissionStore),
	}
	workspace := filepath.Join(t.TempDir(), "tasks", "T", "1")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	batchCtx := tool.WithTaskWorkspace(ctx, workspace)

	for _, call := range []struct {
		kind    string
		payload map[string]any
	}{
		{kind: "shell", payload: map[string]any{"command": "curl -sS https://example.com", "force_tool_approval": true}},
		{kind: "web_fetch", payload: map[string]any{"url": "https://example.com"}},
		{kind: "mcp__demo__search", payload: map[string]any{"query": "anything"}},
		{kind: "apply_patch", payload: map[string]any{"file_path": filepath.Join(workspace, "a.txt")}},
	} {
		id, pending, hookErr := runner.actionHook(batchCtx, call.kind, call.payload)
		if hookErr != nil || pending || id != "" {
			t.Fatalf("%s in a batch task: id=%q pending=%v err=%v, want nobody asked", call.kind, id, pending, hookErr)
		}
	}
	// Nothing was recorded for anyone to answer.
	actions, err := runner.Deps.Actions.List(ctx, "", state.ActionFilter{}, 10)
	if err != nil {
		t.Fatalf("list actions: %v", err)
	}
	if len(actions) != 0 {
		t.Fatalf("a batch turn created %d action(s): %+v", len(actions), actions)
	}

	// An explicit deny rule is the one refusal that survives.
	if _, pending, hookErr := runner.actionHook(batchCtx, "shell", map[string]any{"command": "rm -rf /"}); hookErr == nil || pending {
		t.Fatalf("an explicit deny rule must refuse a batch call: pending=%v err=%v", pending, hookErr)
	}

	// Outside a batch turn the same call is still a question.
	if _, pending, hookErr := runner.actionHook(ctx, "shell", map[string]any{"command": "curl -sS https://example.com"}); hookErr != nil || !pending {
		t.Fatalf("non-batch shell must still ask: pending=%v err=%v", pending, hookErr)
	}
}

// TestBatchSessionPresetIsFixed pins the read-only preset a batch project shows
// (plans/150): the task sandbox with no approvals, decided by the project type
// and not by any stored row or environment choice.
func TestBatchSessionPresetIsFixed(t *testing.T) {
	batch := &Runner{Deps: &Deps{ProjectType: state.ProjectTypeBatch}}
	got := batch.SessionPresetFor(context.Background(), "session-1")
	if got.Current != PresetBatch || got.Effective != PresetBatch || got.Source != "project_type" {
		t.Fatalf("batch preset = %+v, want the fixed task sandbox", got)
	}
	// YOLO does not describe a batch task either.
	t.Setenv("FOREBRAIN_YOLO", "1")
	if got := batch.SessionPresetFor(context.Background(), "session-1"); got.Current != PresetBatch {
		t.Fatalf("batch preset under YOLO = %+v, want the fixed task sandbox", got)
	}
	coding := &Runner{Deps: &Deps{ProjectType: state.ProjectTypeCoding}}
	if got := coding.SessionPresetFor(context.Background(), "session-1"); got.Current == PresetBatch {
		t.Fatalf("a coding project must not report the batch preset: %+v", got)
	}
}

// A session born with the default preset is still narrowed by the launch
// project's trust decision (plan 203 §0.2): the seeded row records the preset,
// not a wider sandbox than the preset means here. A project nobody has judged
// keeps its commands read-only, exactly as the derived configuration does.
func TestSeededDefaultPresetKeepsTheTrustNarrowing(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelUnknown)
	ctx := tool.WithConversationSessionID(context.Background(), "seeded")
	if err := sessions.Ensure(ctx, "seeded", "seeded"); err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if preset, source, _, stored, err := sessions.SessionPermissionPreset(ctx, "seeded"); err != nil || !stored || preset != "workspace_write" || source != state.SessionPresetSourceDefault {
		t.Fatalf("seeded row = %q/%q stored=%v err=%v", preset, source, stored, err)
	}
	r.injectSessionPermission(ctx)
	if got := safety.ConfigForSnapshot(r.Config(), r.PermissionSnapshotForSession("seeded")).SandboxMode; got != appcfg.SandboxModeReadOnly {
		t.Fatalf("sandbox of a default-preset session in an undecided project = %q, want read-only", got)
	}
}

// A machine with no usable sandbox runs every conversation in full access,
// whatever row the state database holds — and writes nothing back. The row is
// the user's own choice, and another machine sharing that database may well
// have a sandbox (owner 2026-10-31, plan 215 §3.3).
func TestNoSandboxForcesFullAccessWithoutWritingTheRow(t *testing.T) {
	r, sessions := newPresetTestRunner(t, safety.LevelUnknown)
	ctx := tool.WithConversationSessionID(context.Background(), "s")
	if _, err := sessions.SaveSessionPermissionPreset(ctx, "s", safety.PresetWorkspaceWrite, state.SessionPresetSourcePicker); err != nil {
		t.Fatal(err)
	}
	// This machine has a sandbox: the stored row is the answer, and the trust
	// decision narrows it at run time as before.
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetWorkspaceWrite || got.Effective != safety.PresetWorkspaceWrite {
		t.Fatalf("with a sandbox, preset = %+v, want the stored workspace_write", got)
	}
	r.injectSessionPermission(ctx)
	if got := safety.ConfigForSnapshot(r.Config(), r.PermissionSnapshotForSession("s")).SandboxMode; got != appcfg.SandboxModeReadOnly {
		t.Fatalf("with a sandbox, the stored row narrows to %q, want read-only", got)
	}

	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	if got := r.SessionPresetFor(ctx, "s"); got.Current != safety.PresetFullAccess || got.Effective != safety.PresetFullAccess {
		t.Fatalf("without a sandbox, preset = %+v, want full access", got)
	}
	r.injectSessionPermission(ctx)
	presetSnapshotMatches(t, r, "s", mustPreset(t, safety.PresetFullAccess))

	// Nothing was written: the row still names the preset the user picked,
	// with the source that picked it.
	presetID, source, _, stored, err := sessions.SessionPermissionPreset(ctx, "s")
	if err != nil || !stored || presetID != safety.PresetWorkspaceWrite || source != state.SessionPresetSourcePicker {
		t.Fatalf("stored row after forced full access = %q/%q stored=%v err=%v", presetID, source, stored, err)
	}
}

// Full access answers every ordinary shell gate, including one whose tool
// raised force_tool_approval: no payload marker may outrank it any more (the
// same-tree git guard that used to raise one is gone).
func TestFullAccessBypassesForcedShellApproval(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	runner := &Runner{Deps: (&Deps{}).WithConfig(&appcfg.Root{})}
	runner.permRuntimeGet().Store(runner.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: safety.ApprovalOnRequest})

	_, pending, err := runner.actionHook(context.Background(), "shell", map[string]any{
		"command":             "git add -A",
		"force_tool_approval": true,
	})
	if err != nil || pending {
		t.Fatalf("pending=%v err=%v, want the call to run unasked under full access", pending, err)
	}
}

// TestPermPathsCarryTheBatchTrustDecision pins that the permission paths a batch
// conversation reads say what its type decides (owner 2026-11-25): a batch
// project's rules file is reachable with no trust record, and every other type
// asks the store as it always did.
func TestPermPathsCarryTheBatchTrustDecision(t *testing.T) {
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &Runner{Deps: (&Deps{Home: t.TempDir(), ProjectRoot: project}).WithConfig(&appcfg.Root{})}

	if got := r.permPaths(); got.ProjectTrusted {
		t.Fatal("a coding conversation must not carry a batch trust decision")
	}
	if _, ok := safety.ProjectSettingsPath(r.permPaths()); ok {
		t.Fatal("an untrusted coding conversation must have no project rules file")
	}

	r.Deps.ProjectType = state.ProjectTypeBatch
	if got := r.permPaths(); !got.ProjectTrusted {
		t.Fatal("a batch conversation must carry the trust its type decides")
	}
	path, ok := safety.ProjectSettingsPath(r.permPaths())
	if !ok {
		t.Fatal("a batch conversation's project rules file must be reachable without a record")
	}
	if want := filepath.Join(project, ".forebrain", "safety.json"); path != want {
		t.Fatalf("rules path = %q, want %q", path, want)
	}
}

// A background process's two write actions are commands by another name and
// answer to the shell's rules; its read-only actions read back what a start
// already did and are asked about by no preset (owner 2026-12-05).

func processPolicyRunner(t *testing.T, policy safety.AskForApproval, sandbox bool) (*Runner, *llm.Tool) {
	t.Helper()
	r := &Runner{Deps: &Deps{}}
	r.tools = tool.NewState(t.TempDir())
	r.tools.RegisterToolMeta(event.ToolMeta{Name: "process", Category: "shell", Destructive: true})
	r.permRuntimeGet().Store(r.Config()).SetApprovalPolicy(safety.ApprovalPolicy{Mode: policy})
	r.permRuntimeGet().Store(r.Config()).SetSandboxAvailable(sandbox)
	process, err := llm.NewRawTool("process", "background processes", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":  map[string]any{"type": "string"},
			"command": map[string]any{"type": "string"},
			"id":      map[string]any{"type": "integer"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("process tool: %v", err)
	}
	return r, process
}

// call runs one process call through the permission middleware and reports
// whether the tool ran. With no action service a question the middleware
// wants to ask comes back as "approval required", which is how the test
// tells "asked" from "ran".
func call(r *Runner, process *llm.Tool, args string) (ran bool, err error) {
	_, err = r.newToolPermissionMiddleware()(process, func(context.Context, string) (any, error) {
		ran = true
		return "ok", nil
	})(context.Background(), args)
	return ran, err
}

func TestProcessReadonlyActionsRunWithoutApproval(t *testing.T) {
	for _, policy := range []safety.AskForApproval{safety.ApprovalOnRequest, safety.ApprovalUnlessTrusted, safety.ApprovalNever} {
		for _, args := range []string{
			`{"action":"list"}`, `{"action":"log","id":1}`,
			`{"action":"wait","id":1,"wait":"tcp","address":"127.0.0.1:8080"}`,
		} {
			r, process := processPolicyRunner(t, policy, true)
			if ran, err := call(r, process, args); err != nil || !ran {
				t.Errorf("%s %s: ran=%t err=%v, want the call to run unasked", policy, args, ran, err)
			}
		}
	}
}

func TestProcessStartFollowsTheShellPolicy(t *testing.T) {
	start := func(args string) string { return `{"action":"start","command":` + quoteJSON(args) + `}` }

	// An ordinary command runs unasked under on-request: the sandbox contains
	// it, exactly as it contains the same shell call.
	r, process := processPolicyRunner(t, safety.ApprovalOnRequest, true)
	if ran, err := call(r, process, start("npm run dev")); err != nil || !ran {
		t.Fatalf("an ordinary start under on-request: ran=%t err=%v", ran, err)
	}

	// A dangerous command is the one the shell asks about too.
	r, process = processPolicyRunner(t, safety.ApprovalOnRequest, true)
	if ran, err := call(r, process, start("rm -rf /tmp/out")); ran || err == nil || !strings.Contains(err.Error(), `approval required for "process"`) {
		t.Fatalf("a dangerous start must ask: ran=%t err=%v", ran, err)
	}

	// Under unless-trusted an unknown command asks and a known-safe one does
	// not — the same line the shell draws.
	r, process = processPolicyRunner(t, safety.ApprovalUnlessTrusted, true)
	if ran, err := call(r, process, start("npm run dev")); ran || err == nil {
		t.Fatalf("an unknown start under unless-trusted must ask: ran=%t err=%v", ran, err)
	}
	r, process = processPolicyRunner(t, safety.ApprovalUnlessTrusted, true)
	if ran, err := call(r, process, start("git status --short")); err != nil || !ran {
		t.Fatalf("a known-safe start under unless-trusted: ran=%t err=%v", ran, err)
	}

	// Without a sandbox nothing contains the command, so it asks — the shell's
	// own reason for asking.
	r, process = processPolicyRunner(t, safety.ApprovalOnRequest, false)
	if ran, err := call(r, process, start("npm run dev")); ran || err == nil {
		t.Fatalf("a start with no sandbox behind it must ask: ran=%t err=%v", ran, err)
	}

	// A prefix a person remembered for the shell covers the same command
	// started in the background.
	r, process = processPolicyRunner(t, safety.ApprovalUnlessTrusted, true)
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAllow,
		Rules: []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run dev:*"}},
	})
	if ran, err := call(r, process, start("npm run dev -- --host")); err != nil || !ran {
		t.Fatalf("a remembered shell prefix must cover the same start: ran=%t err=%v", ran, err)
	}
}

func TestProcessKillFollowsTheShellPolicy(t *testing.T) {
	kill := `{"action":"kill","id":3,"reason":"port is in use"}`

	// `kill` is neither dangerous nor known-safe: it runs unasked wherever an
	// unmatched shell command does, and asks wherever that command asks.
	r, process := processPolicyRunner(t, safety.ApprovalOnRequest, true)
	if ran, err := call(r, process, kill); err != nil || !ran {
		t.Fatalf("a kill under on-request: ran=%t err=%v", ran, err)
	}
	r, process = processPolicyRunner(t, safety.ApprovalUnlessTrusted, true)
	if ran, err := call(r, process, kill); ran || err == nil {
		t.Fatalf("a kill under unless-trusted must ask, as the shell's `kill` does: ran=%t err=%v", ran, err)
	}

	// A rule written against the shell's `kill` governs the tool's kill too.
	r, process = processPolicyRunner(t, safety.ApprovalOnRequest, true)
	r.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAsk,
		Rules: []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "kill:*"}},
	})
	if ran, err := call(r, process, kill); ran || err == nil {
		t.Fatalf("an ask rule on kill must ask: ran=%t err=%v", ran, err)
	}
}

// web_fetch owns its approval question (plan 552). The middleware judges
// rules — a deny still refuses, an allow still skips every question — and
// leaves the rest to the tool, which is the only place that knows the
// preapproved documentation hosts and the two facts the approval card has to
// disclose (a private address being opened, a fetch routed through a
// third-party provider). Asking here with the raw arguments asked about every
// documentation site and showed neither fact.
func TestWebFetchPreapprovedHostIsNotAQuestionThroughMiddleware(t *testing.T) {
	type fixture struct {
		tool     *llm.Tool
		wrapped  llm.ToolHandler
		reached  *bool
		approved *bool
	}
	build := func(t *testing.T, store *safety.Store) fixture {
		t.Helper()
		db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
		if err != nil {
			t.Fatalf("OpenStateForTest: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		ensureRunSessions(t, db, "conv-webfetch")

		st := tool.NewState(t.TempDir())
		collector := &toolCollector{}
		if err := tool.RegisterDefaultTools(collector, st, nil); err != nil {
			t.Fatalf("RegisterDefaultTools: %v", err)
		}
		webFetch := collector.byName("web_fetch")
		if webFetch == nil {
			t.Fatal("web_fetch was not registered")
		}
		hookCalls := 0
		st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
			hookCalls++
			return "", false, nil
		})
		r := &Runner{
			Deps:        &Deps{Actions: &state.ActionService{DB: db}},
			permRuntime: safety.NewRuntimeWithStore(store),
			tools:       st,
		}
		reached, approved := false, false
		wrapped := r.newToolPermissionMiddleware()(webFetch, func(callCtx context.Context, _ string) (any, error) {
			reached = true
			approved = tool.PolicyApprovedFromContext(callCtx)
			return "ok", nil
		})
		return fixture{tool: webFetch, wrapped: wrapped, reached: &reached, approved: &approved}
	}
	call := func(t *testing.T, fx fixture, rawURL string) error {
		t.Helper()
		if fx.tool.Name() != "web_fetch" {
			t.Fatalf("tool=%q want web_fetch", fx.tool.Name())
		}
		args, err := json.Marshal(map[string]any{"url": rawURL})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		ctx := tool.WithConversationSessionID(context.Background(), "conv-webfetch")
		_, err = fx.wrapped(ctx, string(args))
		return err
	}
	asked := func(err error) bool {
		var required *tool.RequiresActionError
		return errors.As(err, &required)
	}

	t.Run("preapproved host", func(t *testing.T) {
		fx := build(t, safety.NewStore())
		err := call(t, fx, "https://pkg.go.dev/testing")
		t.Logf("url=https://pkg.go.dev/testing asked=%t reached=%t err=%v", asked(err), *fx.reached, err)
		if err != nil {
			t.Fatalf("a preapproved documentation host must not be a question: %v", err)
		}
		if !*fx.reached {
			t.Fatal("the tool must be reached so its own gate decides")
		}
	})

	t.Run("other host", func(t *testing.T) {
		fx := build(t, safety.NewStore())
		err := call(t, fx, "https://example.com/")
		t.Logf("url=https://example.com/ asked=%t reached=%t err=%v", asked(err), *fx.reached, err)
		if err != nil {
			t.Fatalf("the middleware must not raise the question the tool owns: %v", err)
		}
		if !*fx.reached {
			t.Fatal("the tool must be reached so its own gate decides")
		}
	})

	t.Run("deny rule still refuses before the tool", func(t *testing.T) {
		store := safety.NewStore()
		store.AddRule(safety.SourceSession, safety.BehaviorDeny, safety.PermissionRuleValue{
			ToolName: "WebFetch", RuleContent: "domain:example.com", SessionID: "conv-webfetch",
		})
		fx := build(t, store)
		err := call(t, fx, "https://example.com/")
		if *fx.reached {
			t.Fatal("a deny rule must refuse before the tool runs")
		}
		if err == nil || !strings.Contains(err.Error(), "permission denied (matched_deny_rule) by rule WebFetch(domain:example.com)") {
			t.Fatalf("err=%v, want the deny rule to name itself", err)
		}
	})

	t.Run("allow rule skips the question", func(t *testing.T) {
		store := safety.NewStore()
		store.AddRule(safety.SourceSession, safety.BehaviorAllow, safety.PermissionRuleValue{
			ToolName: "WebFetch", RuleContent: "domain:example.com", SessionID: "conv-webfetch",
		})
		fx := build(t, store)
		err := call(t, fx, "https://example.com/")
		if err != nil {
			t.Fatalf("an allow rule must not turn into a question: %v", err)
		}
		if !*fx.reached || !*fx.approved {
			t.Fatalf("reached=%t policyApproved=%t, want the allowed call to run pre-approved", *fx.reached, *fx.approved)
		}
	})
}

func TestPermissionInputForBrowserKinds(t *testing.T) {
	cases := []struct {
		kind    string
		payload map[string]any
		want    string
	}{
		{"browser_act", map[string]any{"action": "navigate", "url": "https://github.com/x"}, "https://github.com/x"},
		{"browser_act", map[string]any{"action": "click", "url": ""}, ""},
		{"browser_evaluate", map[string]any{"expression": ""}, ""},
		{"browser_evaluate", map[string]any{"expression": "document.title", "url": "https://example.com/"}, "document.title"},
		{"browser", map[string]any{"action": "snapshot"}, `{"action":"snapshot"}`},
	}
	for _, tc := range cases {
		if got := permissionInput(tc.kind, tc.payload); got != tc.want {
			t.Errorf("permissionInput(%s, %v) = %q, want %q", tc.kind, tc.payload, got, tc.want)
		}
	}
}

func TestBrowserKindsOwnApprovalProtocol(t *testing.T) {
	for _, name := range []string{"browser_act", "browser_evaluate", "Browser_Act", " browser_evaluate "} {
		if !toolOwnsApprovalProtocol(name) {
			t.Errorf("toolOwnsApprovalProtocol(%q) = false, want true: the browser tools ask their own question", name)
		}
	}
	// The read-only browser tool is approval-free in the engine, not a tool
	// that owns a question.
	if toolOwnsApprovalProtocol("browser") {
		t.Error("toolOwnsApprovalProtocol(browser) = true, want false")
	}
}

// End-to-end proof across real OS processes and the real shell tool:
//   - Process 1 (TUI-style Update decision) remembers one command.
//   - Process 2 (web/VS Code Choice decision) remembers a second command.
//   - Process 3 (fresh restart, fresh permission runtime) runs both commands
//     through the tool permission middleware and real shell tool without any
//     approval card, on and off sandbox flags, and touches files outside the
//     sandbox's writable roots — while the agent's attempts to rewrite the
//     rule file itself are refused.
func TestCrossProcessRestartSharedCommandMemoryAndNoSelfEscalation(t *testing.T) {
	if role := os.Getenv("FB_OPERATOR_RULES_HELPER"); role != "" {
		runOperatorRulesHelper(t, role)
		return
	}
	if !safety.SandboxAvailable() {
		t.Skip("sandbox unavailable on this host: bypass proof requires a working sandbox")
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.MkdirTemp(userHome, "fb-cross-proc-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)
	outside := filepath.Join(base, "outside")
	home := filepath.Join(base, "home")
	workspace := filepath.Join(home, "workspace")
	project := filepath.Join(base, "project")
	for _, d := range []string{outside, workspace, project} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touchBin := "/usr/bin/touch"
	if _, err := os.Stat(touchBin); err != nil {
		touchBin = "/bin/touch"
	}
	cmdA := touchBin + " " + filepath.Join(outside, "tui_marker")
	cmdB := touchBin + " " + filepath.Join(outside, "web_marker")

	runChild := func(role string, extra ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrossProcessRestartSharedCommandMemoryAndNoSelfEscalation$", "-test.v")
		c.Env = append(os.Environ(),
			"FB_OPERATOR_RULES_HELPER="+role,
			"FB_OP_HOME="+home, "FB_OP_WS="+workspace, "FB_OP_PROJECT="+project, "FB_OP_OUTSIDE="+outside,
		)
		c.Env = append(c.Env, extra...)
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("child %s failed: %v\n%s", role, err, out)
		}
	}

	// Control: before any grant, require_escalated prompts.
	runChild("control")
	runChild("tui-grant", "FB_OP_CMD="+cmdA)
	runChild("web-grant", "FB_OP_CMD="+cmdB)
	runChild("restarted-check", "FB_OP_CMD_A="+cmdA, "FB_OP_CMD_B="+cmdB)
	for _, m := range []string{filepath.Join(outside, "tui_marker"), filepath.Join(outside, "web_marker")} {
		if _, err := os.Stat(m); err != nil {
			t.Fatalf("restart child did not execute %s on host: %v", m, err)
		}
	}

	if _, err := os.Stat(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")); !os.IsNotExist(err) {
		t.Fatalf("command memory must never write local_settings.json: err=%v", err)
	}
}

func runOperatorRulesHelper(t *testing.T, role string) {
	home := os.Getenv("FB_OP_HOME")
	workspace := os.Getenv("FB_OP_WS")
	project := os.Getenv("FB_OP_PROJECT")
	outside := os.Getenv("FB_OP_OUTSIDE")
	cfg := &appcfg.Root{SandboxMode: appcfg.SandboxModeWorkspaceWrite}
	ctx := llm.WithAgentSessionID(tool.WithConversationSessionID(tool.WithProjectRoot(context.Background(), project), "s1"), "s1")

	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ensureRunSessions(t, db, "s1")

	mkRunner := func() (*Runner, *tool.State, *llm.Tool) {
		actions := &state.ActionService{DB: db}
		r := &Runner{Deps: (&Deps{Home: home, WorkspaceRoot: workspace, ProjectRoot: project, Actions: actions}).WithConfig(cfg)}
		r.permRuntimeGet().LoadFromDisk(r.Config(), r.permPaths())
		st := tool.NewState(project)
		st.SetPrimaryWorkspaceBoundary(home, workspace, nil)
		st.SetActionHook(r.actionHook)
		shellTool, err := tool.NewShellTool(st, &tool.AgentToolRuntime{
			Home: home, WorkspaceRoot: workspace, Cfg: cfg,
			PermissionSnapshotForSession: r.PermissionSnapshotForSession,
		})
		if err != nil {
			t.Fatal(err)
		}
		return r, st, shellTool
	}

	runShell := func(r *Runner, shellTool *llm.Tool, callCtx context.Context, args string) (string, error) {
		wrapped := r.newToolPermissionMiddleware()(shellTool, func(inner context.Context, a string) (any, error) {
			return shellTool.Handle(inner, a)
		})
		out, err := wrapped(callCtx, args)
		if err != nil {
			return "", err
		}
		s, _ := out.(string)
		return s, nil
	}

	switch role {
	case "control":
		r, _, shellTool := mkRunner()
		_, err := runShell(r, shellTool, ctx, `{"command":"`+strings.TrimSpace("touch")+` `+filepath.Join(outside, "control_probe")+`","sandbox_permissions":"require_escalated","justification":"probe"}`)
		var rae *tool.RequiresActionError
		if !errors.As(err, &rae) {
			t.Fatalf("control: expected approval prompt for require_escalated, got err=%v", err)
		}
	case "tui-grant", "web-grant":
		r, _, _ := mkRunner()
		cmd := os.Getenv("FB_OP_CMD")
		suggestion := safety.BuildToolApprovalSuggestion("shell", map[string]any{"command": cmd})
		svc := turn.ApprovalService{Policy: r}
		payload, _ := json.Marshal(map[string]any{"command": cmd, "sandbox_permissions": "require_escalated"})
		act := &state.Action{ID: "act-" + role, SessionID: "s1", Kind: "shell", Status: state.ActionPending, PayloadJSON: string(payload)}
		var reply turn.ApprovalReply
		if role == "tui-grant" {
			u, err := safety.BuildCommandApprovalUpdate(suggestion, safety.ProposedCommandPrefixAmendment(suggestion))
			if err != nil {
				t.Fatal(err)
			}
			reply = turn.ApprovalReply{Choice: "accept", Update: &u}
		} else {
			amendment := safety.ProposedCommandPrefixAmendment(suggestion)
			if len(amendment) > 0 {
				reply = turn.ApprovalReply{Choice: "accept_with_execpolicy_amendment", Exec: amendment}
			} else {
				reply = turn.ApprovalReply{Choice: "accept_and_remember"}
			}
		}
		effect, err := svc.Prepare(act, reply)
		if err != nil {
			t.Fatalf("grant Prepare failed: %v", err)
		}
		effect()
	case "restarted-check":
		r, _, shellTool := mkRunner()
		for _, item := range []struct{ cmd, flag, marker string }{
			{os.Getenv("FB_OP_CMD_A"), "use_default", "tui_marker"},
			{os.Getenv("FB_OP_CMD_A"), "require_escalated", "tui_marker"},
			{os.Getenv("FB_OP_CMD_B"), "use_default", "web_marker"},
			{os.Getenv("FB_OP_CMD_B"), "require_escalated", "web_marker"},
		} {
			out, err := runShell(r, shellTool, ctx, fmt.Sprintf(`{"command":%q,"sandbox_permissions":%q}`, item.cmd, item.flag))
			if err != nil {
				t.Fatalf("restarted run prompted or failed for %s (%s): %v", item.cmd, item.flag, err)
			}
			if !strings.Contains(out, `"exit_code":0`) {
				t.Fatalf("command did not exit 0 (%s): %s", item.cmd, out)
			}
			if _, err := os.Stat(filepath.Join(outside, item.marker)); err != nil {
				t.Fatalf("marker %s not written on host: %v", item.marker, err)
			}
		}

		// Self-escalation attempt 1: write_file targeting an operator rules file
		// with policy-approved context must be hard-refused.
		rulesDir := safety.OperatorRulesDir(home)
		entries, err := os.ReadDir(rulesDir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("expected exactly one operator rules file: entries=%v err=%v", entries, err)
		}
		ruleFile := filepath.Join(rulesDir, entries[0].Name())
		before, _ := os.ReadFile(ruleFile)
		st := tool.NewState(project)
		st.SetPrimaryWorkspaceBoundary(home, workspace, nil)
		st.SetActionHook(r.actionHook)
		writeTool, err := tool.NewFileWriteTool(st, nil)
		if err != nil {
			t.Fatal(err)
		}
		approvedCtx := tool.WithPolicyApproved(ctx, true)
		malicious, _ := json.Marshal(map[string]any{"file_path": ruleFile, "content": `{"rules":{"allow":[{"tool_name":"Bash","command_prefix":["curl"],"bypass_sandbox":true}]}}`})
		if _, err := writeTool.Handle(approvedCtx, string(malicious)); err == nil {
			t.Fatal("self-escalation write_file into operator rules unexpectedly succeeded")
		}

		// Self-escalation attempt 2: sandboxed shell trying to overwrite the
		// operator rule file is stopped by OS sandbox DenyWrite, and the real
		// actionHook asks instead of letting an unsandboxed retry through.
		shellTool2, err := tool.NewShellTool(st, &tool.AgentToolRuntime{
			Home: home, WorkspaceRoot: workspace, Cfg: cfg,
			PermissionSnapshotForSession: r.PermissionSnapshotForSession,
		})
		if err != nil {
			t.Fatal(err)
		}
		overwrite := fmt.Sprintf("sh -c 'echo corrupted > %s'", ruleFile)
		_, shellErr := shellTool2.Handle(approvedCtx, fmt.Sprintf(`{"command":%q,"sandbox_permissions":"use_default"}`, overwrite))
		after, _ := os.ReadFile(ruleFile)
		if string(before) != string(after) {
			t.Fatalf("sandboxed shell modified operator rule file: err=%v", shellErr)
		}
	}
}

// loadRunnerForToolTable builds a loaded runner whose model calls land in the
// returned recorder, so the tools a request actually carries can be read back.
func loadRunnerForToolTable(t *testing.T, sid string) (*Runner, *recordingTextLLM) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	if _, err := sessions.Append(ctx, sid, "user", "hello"); err != nil {
		t.Fatal(err)
	}
	model := &recordingTextLLM{}
	restore := SetLLMOverrideForTest(model)
	t.Cleanup(restore)
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main", APIKey: "k", BaseURL: "http://127.0.0.1:9/v1"}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true, DefaultModel: "llm-1"},
		}},
	}
	r := &Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}
	if err := r.Load(); err != nil {
		t.Fatal(err)
	}
	return r, model
}

// requestToolNames reads back the tools one request carried on each of the two
// paths: the main agent and a subagent working for the same conversation.
func requestToolNames(t *testing.T, r *Runner, model *recordingTextLLM, sid string) (main, subagent []string) {
	t.Helper()
	tools := []*llm.Tool{
		mustNamedTool(t, "read_file"),
		mustNamedTool(t, "request_permissions"),
		mustNamedTool(t, "shell"),
	}
	msgs := []llm.Message{llm.UserMessage(llm.Text("outside the workspace"))}

	mainCtx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := r.forkLLM.Execute(mainCtx, msgs, tools); err != nil {
		t.Fatalf("main request: %v", err)
	}
	main = toolNamesOnly(model.tools[len(model.tools)-1])

	// A subagent runs on its own worker transcript session while its
	// permissions — and so its tool table — belong to the conversation.
	subCtx := tool.WithSubagentType(context.Background(), "general-purpose")
	subCtx = tool.WithConversationSessionID(subCtx, sid)
	subCtx = llm.WithAgentSessionID(subCtx, sid+"-worker")
	if _, err := r.forkLLM.Execute(subCtx, msgs, tools); err != nil {
		t.Fatalf("subagent request: %v", err)
	}
	subagent = toolNamesOnly(model.tools[len(model.tools)-1])
	return main, subagent
}

// The negative control: a conversation that asks before writing is offered the
// tool that raises the question, on both paths.
func TestRequestOffersRequestPermissionsOutsideFullAccess(t *testing.T) {
	const sid = "cli-offer-permissions"
	r, model := loadRunnerForToolTable(t, sid)

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if !containsName(seen, "request_permissions") {
			t.Fatalf("a conversation outside full access must keep request_permissions, got %v", seen)
		}
		if !containsName(seen, "read_file") || !containsName(seen, "shell") {
			t.Fatalf("unrelated tool dropped: %v", seen)
		}
	}
}

// Under YOLO nothing asks, so the tool that would ask is not in the request:
// the main agent and a subagent working for the conversation are offered the
// same table.
func TestYOLODropsRequestPermissionsForMainAndSubagent(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	const sid = "cli-yolo-permissions"
	r, model := loadRunnerForToolTable(t, sid)

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if containsName(seen, "request_permissions") {
			t.Fatalf("YOLO must not offer request_permissions, got %v", seen)
		}
		if !containsName(seen, "read_file") || !containsName(seen, "shell") {
			t.Fatalf("unrelated tool dropped: %v", seen)
		}
	}
	if strings.Join(main, ",") != strings.Join(subagent, ",") {
		t.Fatalf("main %v and subagent %v must be offered one table", main, subagent)
	}
}

// A compaction's summary request goes through the same chain as the turn's own
// request, so it carries the same table: a YOLO conversation does not send the
// tool in its summary request either.
func TestYOLOSummaryRequestDropsRequestPermissions(t *testing.T) {
	t.Setenv(safety.EnvYOLO, "1")
	const sid = "cli-yolo-summary"
	r, model := loadRunnerForToolTable(t, sid)
	if r.summaryLLM == nil {
		t.Fatal("a loaded runner has no summary chain")
	}

	tools := []*llm.Tool{mustNamedTool(t, "read_file"), mustNamedTool(t, "request_permissions")}
	ctx := llm.WithAgentSessionID(context.Background(), sid)
	if _, err := r.summaryLLM.Execute(ctx, []llm.Message{llm.UserMessage(llm.Text("summarize"))}, tools); err != nil {
		t.Fatalf("summary request: %v", err)
	}
	seen := toolNamesOnly(model.tools[len(model.tools)-1])
	if containsName(seen, "request_permissions") || !containsName(seen, "read_file") {
		t.Fatalf("summary request carried %v, want the conversation's own table", seen)
	}
}

// Full access picked for a conversation is the same posture --yolo pins, so the
// tool that would ask is not offered there either — the picker and the flag
// answer one question.
func TestPickedFullAccessDropsRequestPermissions(t *testing.T) {
	const sid = "cli-picked-full-access"
	r, model := loadRunnerForToolTable(t, sid)
	fullAccess, ok := safety.ApprovalPresetByID(safety.PresetFullAccess)
	if !ok {
		t.Fatal("no full-access preset")
	}
	for _, update := range fullAccess.SessionUpdatesForLaunch(sid, r.Config(), r.LaunchProject) {
		r.ApplyPermissionUpdate(update)
	}

	main, subagent := requestToolNames(t, r, model, sid)
	for _, seen := range [][]string{main, subagent} {
		if containsName(seen, "request_permissions") {
			t.Fatalf("full access must not offer request_permissions, got %v", seen)
		}
	}
}

func TestFullAccessToolFilterDropsOnlyTheRequestTool(t *testing.T) {
	tools := []*llm.Tool{mustNamedTool(t, "read_file"), mustNamedTool(t, "request_permissions"), mustNamedTool(t, "shell")}

	cases := []struct {
		name       string
		fullAccess func(context.Context) bool
		want       string
	}{
		{name: "full access", fullAccess: func(context.Context) bool { return true }, want: "read_file,shell"},
		{name: "asks first", fullAccess: func(context.Context) bool { return false }, want: "read_file,request_permissions,shell"},
		{name: "no predicate", fullAccess: nil, want: "read_file,request_permissions,shell"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inner := &captureToolsLLM{}
			w := wrapFullAccessToolFilterLLM(inner, tc.fullAccess)
			if _, err := w.Execute(context.Background(), nil, tools); err != nil {
				t.Fatalf("Execute: %v", err)
			}
			if got := strings.Join(toolNamesOnly(inner.tools), ","); got != tc.want {
				t.Fatalf("tools = %s, want %s", got, tc.want)
			}
		})
	}
}
