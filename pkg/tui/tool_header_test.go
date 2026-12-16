package tui

import (
	"bytes"
	"slices"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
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

// TestFactsHeadMatchesLegacyDerivation pins the facts-first head (plan 521C,
// R2): for the same call, the head rendered from the card facts is the head
// the legacy derivation draws — byte for byte, in every lifecycle state — and
// it stays that head even when the frame's legacy fields are gone, which is
// what makes the facts the source the card reads.
func TestFactsHeadMatchesLegacyDerivation(t *testing.T) {
	completed := func(stepID, toolName string, input, output map[string]any) tool.StepEvent {
		return tool.StepEvent{
			Kind: event.RunEventToolCompleted, StepID: stepID, ToolName: toolName,
			Input: input, Output: output, Duration: 1500 * time.Millisecond,
		}
	}
	cases := []tool.StepEvent{
		completed("step-read", "read_file",
			map[string]any{"file_path": "/tmp/facts-head/repo/main.go"},
			map[string]any{"preview_text": "1|package main\n2|", "preview_kind": "file", "result_lines": 2}),
		completed("step-write", "write_file",
			map[string]any{"file_path": "/tmp/facts-head/repo/new.go"},
			map[string]any{"turn_diff": map[string]any{"path": "/tmp/facts-head/repo/new.go", "added": 2, "deleted": 0, "unified_diff": "@@ -0,0 +1,2 @@\n+a\n+b\n"}}),
		func() tool.StepEvent {
			evt := completed("step-shell", "shell",
				map[string]any{"command": "make"}, map[string]any{"stdout": "ok", "exit_code": 0})
			return evt
		}(),
		func() tool.StepEvent {
			evt := completed("step-denied", "user_interaction",
				map[string]any{"questions": []map[string]any{{"header": "Mode", "question": "How thorough?", "options": []map[string]any{{"label": "Thorough"}}}}},
				map[string]any{})
			evt.Denied = true
			evt.DenyFeedback = "later, please"
			return evt
		}(),
		func() tool.StepEvent {
			evt := completed("step-canceled", "shell",
				map[string]any{"command": "make"}, map[string]any{"stdout": "half"})
			evt.Canceled = true
			return evt
		}(),
		func() tool.StepEvent {
			evt := completed("step-running", "shell", map[string]any{"command": "make"}, nil)
			evt.Kind = event.RunEventToolStarted
			evt.Output = nil
			return evt
		}(),
	}
	for i, evt := range cases {
		factsJSON := tool.CardFactsJSON(evt)
		require.NotEmpty(t, factsJSON, "case %d must carry facts", i)
		facts, ok := tool.ParseCardFacts(factsJSON)
		require.True(t, ok, "case %d facts must parse", i)
		meta := tool.BuildToolMeta(evt)
		summary := strings.TrimSpace(tool.SummarizeToolStep(evt))
		frame := Frame{
			Kind: FrameTool, Title: strings.TrimSpace(evt.ToolName), Summary: summary,
			ToolMeta: meta, Final: facts.Status != "running" && facts.Status != "awaiting approval",
			Duration: evt.Duration,
		}
		wantAction, wantTarget, wantSuffix := toolDisplayParts(frame, summary, "")
		fromFacts := frame
		fromFacts.Facts = &facts
		gotAction, gotTarget, gotSuffix := toolDisplayParts(fromFacts, summary, "")
		require.Equal(t, wantAction, gotAction, "case %d action parity", i)
		require.Equal(t, wantTarget, gotTarget, "case %d target parity", i)
		require.Equal(t, wantSuffix, gotSuffix, "case %d suffix parity", i)
		// The load-bearing half: with the legacy fields gone, the facts head is
		// still the head the full legacy derivation drew — the card is reading
		// the facts, not its old fields.
		bare := fromFacts
		bare.ToolMeta = tool.ToolMeta{ToolName: meta.ToolName}
		gotAction, gotTarget, gotSuffix = toolDisplayParts(bare, "", "")
		require.Equal(t, wantAction, gotAction, "case %d action from bare facts", i)
		require.Equal(t, wantTarget, gotTarget, "case %d target from bare facts", i)
		require.Equal(t, wantSuffix, gotSuffix, "case %d suffix from bare facts", i)
	}
	// A frame written without facts keeps the legacy derivation.
	evt := cases[0]
	meta := tool.BuildToolMeta(evt)
	frame := Frame{Kind: FrameTool, Title: meta.ToolName, ToolMeta: meta, Final: true, Duration: evt.Duration}
	action, _, _ := toolDisplayParts(frame, "", "")
	require.Equal(t, "Read", action, "legacy derivation untouched for a facts-less frame")
}
