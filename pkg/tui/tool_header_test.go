package tui

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// builtInToolNames is the registry's own list: the default set plus the tools
// pkg/run registers on top of it (the same list the approval-title gate reads).
func builtInToolNames(t *testing.T) []string {
	t.Helper()
	adder := &nameAdder{}
	if err := tool.RegisterDefaultTools(adder, tool.NewState(t.TempDir()), &tool.AgentToolRuntime{
		Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding,
	}); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}
	return append(slices.Clone(adder.names), runRegisteredTools...)
}

// TestCaptureCardHeadReadsAsWhatHappened pins the terminal's capture card:
// its head names the screen/page it captured instead of the tool's name.
func TestCaptureCardHeadReadsAsWhatHappened(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.renderCompactFrame(Frame{
		Kind: FrameTool, Title: "capture", StepID: "cap-1", Final: true,
		Summary: "screenshot",
		ToolMeta: tool.ToolMeta{ToolName: "capture", Status: "completed",
			Input: map[string]any{"mode": "browser", "url": "http://localhost:3000"}},
	}, "tool", "39")
	plain := stripANSI(out.String())
	if !strings.Contains(plain, "Captured page http://localhost:3000") {
		t.Fatalf("capture card head = %q, want the semantic page capture words", plain)
	}
	if strings.Contains(plain, "Called capture") {
		t.Fatalf("capture card still shows the generic tool name: %q", plain)
	}
}

// TestEveryBuiltInToolCardHeadHasItsOwnWords: every built-in tool must word its
// header from its own case — never the generic "Called <tool>" / "Calling
// <tool>" / "Failed to call <tool>" fallback that is only for migrated or
// external tools.
func TestEveryBuiltInToolCardHeadHasItsOwnWords(t *testing.T) {
	fallbackActions := map[string]bool{"Called": true, "Calling": true, "Failed to call": true}
	statuses := []string{"running", "awaiting approval", "completed", "failed", "denied", "canceled"}
	for _, name := range builtInToolNames(t) {
		for _, status := range statuses {
			parts := tool.DisplayHeaderParts(tool.DisplayFrame{
				Title: name, Final: true,
				Meta: tool.ToolMeta{ToolName: name, Status: status},
			}, "/work/proj")
			if fallbackActions[parts.Action] {
				t.Errorf("built-in tool %q (status %q) fell back to header action %q", name, status, parts.Action)
			}
		}
	}
}
