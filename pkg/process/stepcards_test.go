package process_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

// The injection contract (plan 521C): Open installs the card renderer the
// composition edge handed it, and an environment opened without one reads as
// nil — its surfaces then render through the legacy producers.
func TestOpenInstallsTheInjectedStepCards(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))

	env, err := process.Open(ctx, process.OpenOptions{
		Home: home, NoLaunchProject: true, SessionSource: "webchat",
		StepCards: cardview.StepCards{},
	})
	require.NoError(t, err)
	defer env.Close()
	// Open installs three process-wide handles over this home, and they
	// outlive the environment; clearing them keeps a later test in this
	// binary from resolving anything out of a home that is already gone.
	t.Cleanup(func() {
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})
	require.NotNil(t, env.StepCards(), "the injected renderer must be readable from the environment")

	// The injected renderer keeps the legacy contract it replaces: the same
	// delivery decision and the same message for a step the engine renders,
	// with the step's facts added.
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-1", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/tmp/cards/a.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	got, ok := env.StepCards().ToolStepNotification("s1", "r1", "webchat", evt)
	require.True(t, ok)
	legacy, ok := tool.BuildRenderedToolStepNotification("s1", "r1", "webchat", evt)
	require.True(t, ok)
	require.Equal(t, legacy.DisplayBody, got.DisplayBody)
	require.Equal(t, legacy.Input.Title, got.Input.Title)
	require.NotEmpty(t, got.Input.Facts)

	// A call the user refused words its own body — and the injected renderer
	// words it from the facts, so a step whose payload kept no body still
	// says the refusal.
	denied := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-2", ToolName: "user_interaction",
		Input: map[string]any{"questions": []map[string]any{
			{"header": "Mode", "question": "How thorough?", "options": []map[string]any{{"label": "Thorough"}}},
		}},
	}
	denied.Denied = true
	denied.DenyFeedback = "later, please"
	refused, ok := env.StepCards().ToolStepNotification("s1", "r1", "webchat", denied)
	require.True(t, ok)
	legacyDenied, ok := tool.BuildRenderedToolStepNotification("s1", "r1", "webchat", denied)
	require.True(t, ok)
	require.Equal(t, legacyDenied.DisplayBody, refused.DisplayBody)
}

func TestOpenWithoutStepCardsReadsNil(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))

	env, err := process.Open(ctx, process.OpenOptions{Home: home, NoLaunchProject: true, SessionSource: "webchat"})
	require.NoError(t, err)
	defer env.Close()
	t.Cleanup(func() {
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
		mcp.SetOAuthOverlayStore(nil)
	})
	require.Nil(t, env.StepCards(), "no injection, no renderer")
}
