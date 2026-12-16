package cardview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

// TestLabelsGolden pins this package's label vocabulary to the same golden
// copy the web's locale tables read, so the Go surfaces and the TS surfaces
// cannot drift apart on a card head's words.
func TestLabelsGolden(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "tool", "testdata", "card_labels.json"))
	require.NoError(t, err)
	var want []string
	require.NoError(t, json.Unmarshal(raw, &want))
	require.Equal(t, want, Labels())
}

// corpusFacts reads the corpus documents of one status, so the facts branch
// renders from the very documents the golden file froze.
func corpusFacts(t *testing.T, status string) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "tool", "testdata", "card_facts_corpus.json"))
	require.NoError(t, err)
	var docs map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &docs))
	out := map[string]json.RawMessage{}
	for name, doc := range docs {
		var probe struct {
			Status string `json:"status"`
			Tool   string `json:"tool"`
		}
		require.NoError(t, json.Unmarshal(doc, &probe), "%s must decode", name)
		if probe.Status == status {
			out[name] = doc
		}
	}
	require.NotEmpty(t, out, "corpus must carry %s cases", status)
	return out
}

// The facts branch is load-bearing: a refusal's and a stopped call's bodies
// render from the facts document alone — the same bytes the engine's
// formatter writes for the event the facts were built from — and they render
// those bytes even when the event carries no output at all, which is exactly
// the shape of a replayed row that kept facts but no display part (plan 521C,
// "不把 raw JSON 误当 display body").
func TestStepBodyRendersDeniedAndCanceledFromFacts(t *testing.T) {
	t.Parallel()
	completed := func(toolName string, input, output map[string]any) tool.StepEvent {
		return tool.StepEvent{
			Kind: event.RunEventToolCompleted, ToolName: toolName,
			Input: input, Output: output, Duration: 1500 * time.Millisecond,
		}
	}
	// A refusal a tool words its own way carries a real sentence: a declined
	// ask plays its questions back. That sentence renders from the facts
	// document alone — the same bytes the engine's formatter writes for the
	// event the facts were built from — and it renders them even when the
	// event carries no output at all, which is exactly the shape of a
	// replayed row that kept facts but no display part (plan 521C, "不把 raw
	// JSON 误当 display body").
	denied := completed("user_interaction",
		map[string]any{"questions": []map[string]any{
			{"header": "Mode", "question": "How thorough?", "options": []map[string]any{{"label": "Thorough"}}},
		}}, map[string]any{})
	denied.Denied = true
	denied.DenyFeedback = "use git clean instead"
	factsJSON := tool.CardFactsJSON(denied)
	require.NotNil(t, factsJSON)

	legacy, _ := tool.FormatToolStepResult(denied, tool.DefaultMaxFormattedBody)
	require.NotEmpty(t, strings.TrimSpace(legacy), "a declined ask words its own body")
	require.Equal(t, strings.TrimSpace(legacy), StepBody(factsJSON, denied, 0),
		"facts body must equal the legacy body for the same step")
	// The load-bearing half: the sentence survives an event that has lost its
	// payload and its arguments — the shape of a rebuild that has only the
	// facts. A legacy body for that event would say nothing.
	stripped := denied
	stripped.Output = nil
	stripped.Input = nil
	require.Equal(t, strings.TrimSpace(legacy), StepBody(factsJSON, stripped, 0))
	require.NotEqual(t, StepBody(factsJSON, stripped, 0), StepBody(nil, stripped, 0),
		"without facts the stripped step renders the legacy way — the branch must be facts-driven")

	canceled := completed("shell",
		map[string]any{"command": "make"}, map[string]any{"stdout": "half-written output"})
	canceled.Canceled = true
	canceledJSON := tool.CardFactsJSON(canceled)
	require.Equal(t, tool.StoppedCallDisplayBody, StepBody(canceledJSON, canceled, 0))
	stoppedStrip := canceled
	stoppedStrip.Output = nil
	require.Equal(t, tool.StoppedCallDisplayBody, StepBody(canceledJSON, stoppedStrip, 0))
}

// Every corpus document with a facts-covered status renders the same body the
// engine's formatter writes for the equivalent event: parity holds over the
// golden documents themselves, not only over this file's synthetic events.
func TestStepBodyMatchesLegacyOverCorpusDocuments(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"denied", "canceled"} {
		for name, doc := range corpusFacts(t, status) {
			var probe struct {
				Tool   string `json:"tool"`
				Status string `json:"status"`
				Result struct {
					Meta *struct {
						Input map[string]any `json:"input"`
					} `json:"meta"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal(doc, &probe), "%s must decode", name)
			evt := tool.StepEvent{Kind: event.RunEventToolCompleted, ToolName: probe.Tool}
			if probe.Result.Meta != nil {
				evt.Input = probe.Result.Meta.Input
			}
			switch status {
			case "denied":
				evt.Denied = true
			case "canceled":
				evt.Canceled = true
			}
			legacy, _ := tool.FormatToolStepResult(evt, tool.DefaultMaxFormattedBody)
			require.Equal(t, strings.TrimSpace(legacy), StepBody(doc, evt, 0),
				"%s: facts body must equal the legacy body", name)
		}
	}
}

// The rendered notification keeps the engine's delivery policy and wording:
// for a step whose facts carry no covered body, the rendered notification is
// the legacy one byte for byte, with the facts added; for a covered step the
// body is the same sentence from the facts.
func TestToolStepNotificationKeepsLegacyContract(t *testing.T) {
	t.Parallel()
	cards := StepCards{}
	read := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "step-read", ToolName: "read_file",
		Input:  map[string]any{"file_path": "/repo/main.go"},
		Output: map[string]any{"preview_text": "1|package main", "preview_kind": "file"},
	}
	got, ok := cards.ToolStepNotification("s1", "r1", "webchat", read)
	require.True(t, ok)
	legacy, ok := tool.BuildRenderedToolStepNotification("s1", "r1", "webchat", read)
	require.True(t, ok)
	require.Equal(t, legacy.DisplayBody, got.DisplayBody, "uncovered family keeps the legacy body")
	require.Equal(t, legacy.Input.Message, got.Input.Message)
	require.Equal(t, legacy.Input.Title, got.Input.Title)
	require.Equal(t, legacy.Input.NotificationType, got.Input.NotificationType)
	require.Equal(t, legacy.TranscriptRole, got.TranscriptRole)
	require.NotEmpty(t, got.Facts, "facts ride the rendered notification")
	require.NotEmpty(t, got.Input.Facts, "facts ride the hook input")

	started := tool.StepEvent{Kind: event.RunEventToolStarted, StepID: "step-sh", ToolName: "shell"}
	if _, ok := cards.ToolStepNotification("s1", "r1", "tui", started); ok {
		t.Fatalf("a started step draws no notification, facts or not")
	}
}
