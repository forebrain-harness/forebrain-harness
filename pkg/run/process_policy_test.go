package run

import (
	"context"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	toolpkg "github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// A background process's two write actions are commands by another name and
// answer to the shell's rules; its read-only actions read back what a start
// already did and are asked about by no preset (owner 2026-12-05).

func processPolicyRunner(t *testing.T, policy safety.AskForApproval, sandbox bool) (*Runner, *llm.Tool) {
	t.Helper()
	r := &Runner{Deps: &Deps{}}
	r.tools = toolpkg.NewState(t.TempDir())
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
	start := func(args string) string { return `{"action":"start","command":` + `"` + args + `"}` }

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
