package tool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/stretchr/testify/require"
)

// TestCardFactsLabelsGolden pins the label vocabulary a CardFacts can name:
// every action word the shared header derivation produces, every status word
// the facts carry, every reason key. testdata/card_labels.json is the copy the
// surfaces' locale tables pin against, so a new label here fails that side
// until it has the words.
func TestCardFactsLabelsGolden(t *testing.T) {
	got := CardFactsLabels()
	golden := filepath.Join("testdata", "card_labels.json")
	if os.Getenv("UPDATE_CARD_LABELS") == "1" {
		b, err := json.MarshalIndent(got, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(golden, append(b, '\n'), 0o644))
	}
	raw, err := os.ReadFile(golden)
	require.NoError(t, err, "run with UPDATE_CARD_LABELS=1 to write the labels")
	var want []string
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Equal(t, want, got,
		"card labels drifted from testdata/card_labels.json — 更新（UPDATE_CARD_LABELS=1）并同步下游 locale 表")
	// A label table is a set: no duplicates, sorted for a stable diff.
	for i := 1; i < len(got); i++ {
		require.Less(t, got[i-1], got[i], "labels must be sorted and unique")
	}
	// Every action the header derivation can produce must be in the table —
	// the same rule TestHeaderActionsGolden enforces for the words alone.
	for _, action := range HeaderActions() {
		require.Contains(t, got, action)
	}
	for _, status := range []string{"running", "completed", "failed", "denied", "canceled", "awaiting approval", "not_run"} {
		require.Contains(t, got, status)
	}
	for _, reason := range []string{CardReasonSteerPreempted, CardReasonCancelledBeforeStart, CardReasonRejectionStopped, CardReasonPlanReviewDelivered} {
		require.Contains(t, got, reason)
	}
}

// TestCardFactsHeaderFollowsTheCall walks a call through its lifecycle and
// asserts the header facts move the way the shared derivation moves: running
// now, settled past, refused under the user's words.
func TestCardFactsHeaderFollowsTheCall(t *testing.T) {
	t.Parallel()
	started := StepEvent{
		Kind:      event.RunEventToolStarted,
		StepID:    "step-1",
		ToolName:  "read_file",
		Input:     map[string]any{"file_path": "/repo/main.go"},
		StartedAt: time.UnixMilli(1_000),
	}
	facts, ok := ParseCardFacts(CardFactsJSON(started))
	require.True(t, ok)
	require.Equal(t, "running", facts.Status)
	require.Equal(t, "Reading", facts.Action)
	require.Equal(t, "/repo/main.go", facts.Target)
	require.NotZero(t, facts.StartedAtMs, "a running call carries its start")
	require.Nil(t, facts.Result, "a start carries no result facts")

	completed := started
	completed.Kind = event.RunEventToolCompleted
	completed.Output = map[string]any{"preview_text": "1|package main\n", "result_lines": 1, "offset": 0}
	completed.Duration = 1500 * time.Millisecond
	facts, ok = ParseCardFacts(CardFactsJSON(completed))
	require.True(t, ok)
	require.Equal(t, "completed", facts.Status)
	require.Equal(t, "Read", facts.Action)
	require.Equal(t, "lines 1-1", facts.Suffix)
	require.Zero(t, facts.StartedAtMs, "a settled call's start stops being a clock")
	require.Equal(t, int64(1500), facts.DurationMs)
	require.NotNil(t, facts.Result.File, "a read carries its file facts")
	require.Equal(t, "/repo/main.go", facts.Result.File.Path)

	denied := DeniedToolStep("step-2", "shell", map[string]any{"command": "rm -rf vendor"}, "use git clean instead")
	facts, ok = ParseCardFacts(CardFactsJSON(denied))
	require.True(t, ok)
	require.Equal(t, "denied", facts.Status)
	require.Equal(t, "Denied", facts.Action)
	require.Equal(t, "use git clean instead", facts.DenyFeedback)
}

// TestCardFactsHeaderFromMetaCoversTheSteplessCalls pins the meta-only
// constructor the three stepless writers use: a cancelled answer says canceled,
// a migrated row's unknown status still reads as a settled call, and a call
// whose meta names no tool produces no facts at all.
func TestCardFactsHeaderFromMetaCoversTheSteplessCalls(t *testing.T) {
	t.Parallel()
	canceled := ToolMeta{ToolName: "shell", Status: "canceled", Input: map[string]any{"command": "sleep 30"}}
	facts, ok := ParseCardFacts(CardFactsJSONFromMeta(canceled, true))
	require.True(t, ok)
	require.Equal(t, "canceled", facts.Status)
	require.Equal(t, "Canceled", facts.Action)
	require.NotNil(t, facts.Result.Meta, "the meta rides the shared meta")

	migrated := ToolMeta{ToolName: "SendMessage"}
	facts, ok = ParseCardFacts(CardFactsJSONFromMeta(migrated, true))
	require.True(t, ok)
	require.Equal(t, "Called", facts.Action)
	require.Equal(t, "SendMessage", facts.Target)

	require.Nil(t, CardFactsJSONFromMeta(ToolMeta{}, true), "a tool-less meta produces no facts")
}
