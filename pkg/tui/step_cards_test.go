package tui

import (
	"encoding/json"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// testStepCards is the facts-first card renderer a test session wires in.
var testStepCards = cardview.StepCards{}

// cardBodyForTest renders a step's card body from its facts through the
// injected facts-first renderer.
func cardBodyForTest(evt tool.StepEvent, _ ...int) (string, bool) {
	return cardview.StepBody(tool.CardFactsJSON(evt), evt, tool.DefaultMaxFormattedBody), false
}

// renderedNotificationForTest is the facts-first notification producer the
// composition edge injects in production.
func renderedNotificationForTest(sessionID, runID, channel string, evt tool.StepEvent) (tool.RenderedNotification, bool) {
	return cardview.StepCards{}.ToolStepNotification(sessionID, runID, channel, evt)
}

// displayFactsOf parses the card facts a persisted display state carries.
func displayFactsOf(display *llm.ToolDisplayState) tool.CardFacts {
	if display == nil {
		return tool.CardFacts{}
	}
	facts, _ := tool.ParseCardFacts([]byte(display.FactsJSON))
	return facts
}

// testStoppedCallBody is the sentence every stopped call's card carries.
const testStoppedCallBody = "You stopped this call before it finished."

// testReasonFacts is a facts document with the given not-run verdict, for a
// row no surface draws.
func testReasonFacts(toolName, status, reason string) string {
	return string(tool.NotRunCardFactsJSON(toolName, status, reason))
}

// jsonRaw is a small convenience for tests building facts documents.
func jsonRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// The hidden-row drop keys the legacy display body once carried; tests use the
// same sentences on rows whose facts name the matching reason.
const (
	testPlanReviewDeliveredKey  = "Plan review delivered — the planner is revising the plan."
	testSteerPreemptedKey       = "Not run — a queued user message took the turn first."
	testRejectionStoppedKey     = "Not run — the user refused a call in this response and stopped the turn."
	testCancelledBeforeStartKey = "Not run — the turn was cancelled before this call started."
)

// factsToolParts builds a stored tool row's parts with a facts-only display
// part from a step event, the shape every new writer persists.
func factsToolParts(callID, content, metaJSON string, evt tool.StepEvent) string {
	msg := llm.ToolResultMessage(callID, llm.Text(content))
	msg.ToolDisplay = &llm.ToolDisplayState{ToolMetaJSON: metaJSON, FactsJSON: string(tool.CardFactsJSON(evt))}
	return state.MessagePartsJSON(msg, content)
}

// factsToolRow builds a stored tool row in the shape every new writer
// persists: the display part carries the facts and the tool meta derived from
// the same step event.
func factsToolRow(rowID int64, callID string, evt tool.StepEvent, content string) state.Message {
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		panic(err)
	}
	return state.Message{
		RowID: rowID, Role: "tool", ToolStepID: callID, Content: content,
		PartsJSON: factsToolParts(callID, content, string(metaJSON), evt),
		CreatedAt: 101,
	}
}

// jsonMap decodes a JSON object fixture into the output map a step event
// carries.
func jsonMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode fixture %q: %v", raw, err)
	}
	return out
}

// parseJSONMap is jsonMap for fixture helpers that have no *testing.T.
func parseJSONMap(raw string) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		panic(err)
	}
	return out
}

// factsPtr parses a facts document into the Frame's pointer shape.
func factsPtr(raw json.RawMessage) *tool.CardFacts {
	facts, ok := tool.ParseCardFacts(raw)
	if !ok {
		return nil
	}
	return &facts
}

// factsOfEvent builds and parses one step event's card facts.
func factsOfEvent(t *testing.T, evt tool.StepEvent) *tool.CardFacts {
	t.Helper()
	facts, ok := tool.ParseCardFacts(tool.CardFactsJSON(evt))
	if !ok {
		t.Fatalf("step event produced no usable facts: %+v", evt)
	}
	return &facts
}

// sampleTurnDiffSummary is the turn-diff fixture the diff-card tests share.
func sampleTurnDiffSummary() event.Summary {
	return event.Summary{
		Path:    "/repo/internal/foo/bar.go",
		Added:   2,
		Deleted: 1,
		UnifiedDiff: "--- /repo/internal/foo/bar.go:before\n" +
			"+++ /repo/internal/foo/bar.go:after\n" +
			"@@ -10,3 +10,4 @@\n" +
			" func main() {\n" +
			"-\tx := oldValue\n" +
			"+\tx := newValue\n" +
			"+\ty := 42\n" +
			" }\n",
	}
}

// sampleTurnDiffFacts is a completed edit_file card's facts for the shared
// turn-diff fixture, optionally carrying an lsp_diagnostics summary.
func sampleTurnDiffFacts(t *testing.T, diagnostics any) *tool.CardFacts {
	t.Helper()
	out := map[string]any{"turn_diff": sampleTurnDiffSummary()}
	if diagnostics != nil {
		out["lsp_diagnostics"] = diagnostics
	}
	return factsOfEvent(t, tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "edit_file",
		Input:  map[string]any{"file_path": "/repo/internal/foo/bar.go"},
		Output: out,
	})
}
