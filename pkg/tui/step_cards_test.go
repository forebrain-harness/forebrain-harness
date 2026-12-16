package tui

import (
	"encoding/json"

	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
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
