package tui

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// nameAdder is the ToolAdder the registry hands its tools to; here it only
// keeps the names, which is what the completeness gate reads.
type nameAdder struct{ names []string }

func (n *nameAdder) AddTool(t *llm.Tool) error {
	n.names = append(n.names, t.Name())
	return nil
}

// runRegisteredTools are the built-in tools registered on top of the default
// set (pkg/run: RegisterCaptureTool, RegisterSkillTool,
// RegisterSkillPublishTool, RegisterSubagentTool, registerPeerTools), plus
// the one default tool that needs a language-server runtime to register.
var runRegisteredTools = []string{
	"lsp", "capture", "skill", "skill_publish",
	"list_usable_models", "peer_list", "peer_send",
	"subagent_run", "subagent_fanout", "subagent_send", "subagent_continue",
	"subagent_close", "subagent_wait", "subagent_status", "subagent_list",
	"apply_patch",
}

// Every tool the engine registers can park a call on an approval — by
// design, or because a rule or the default ask (pkg/safety/engine.go) makes
// it ask — so each one has a title of its own and none reads as the generic
// "Allow this call?" (owner 2026-12-05: a built-in tool is never an unknown
// tool). The names come from the registry itself for the default set. The
// web card and the VS Code notification word the same tools in their own
// languages, so each name must also appear in their tables.
func TestEveryBuiltInToolHasAnApprovalTitle(t *testing.T) {
	adder := &nameAdder{}
	if err := tool.RegisterDefaultTools(adder, tool.NewState(t.TempDir()), &tool.AgentToolRuntime{
		Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding,
	}); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}
	names := append(slices.Clone(adder.names), runRegisteredTools...)
	for _, name := range names {
		// A question is not an approval: the ask card asks it.
		if name == "user_interaction" {
			continue
		}
		req := turn.ToolApprovalRequest{
			ToolName: name, PermissionToolName: name, ToolInputJSON: `{}`,
			RequestedPermissions: &safety.RequestPermissionsResponse{},
		}
		if got := approvalTitle(req); got == approvalFallbackTitle {
			t.Errorf("built-in tool %q has no approval title: its panel would read %q", name, got)
		}
	}

	_, thisFile, _, _ := runtime.Caller(0)
	for _, surface := range []string{
		filepath.Join(thisFile, "..", "..", "..", "frontend", "src", "lib", "approvalGates.ts"),
		filepath.Join(thisFile, "..", "..", "..", "editors", "vscode", "src", "approvalText.ts"),
	} {
		source, err := os.ReadFile(surface)
		if err != nil {
			t.Fatalf("read %s: %v", surface, err)
		}
		for _, name := range names {
			if name == "user_interaction" {
				continue
			}
			// A table key or a case label: quoted or bare, at the head of a
			// line and followed by a colon. A mention in prose does not count.
			entry := regexp.MustCompile(`(?m)^\s*(?:case\s+)?['"]?` + regexp.QuoteMeta(name) + `['"]?\s*:`)
			if !entry.Match(source) {
				t.Errorf("%s words no approval for the built-in tool %q: add it to its table", filepath.Base(surface), name)
			}
		}
	}
}
