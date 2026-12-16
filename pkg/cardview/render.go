// The facts-first card renderer the surfaces consume through their process
// environment (plan 521C): the tool.StepCardViews implementation the
// composition root wires onto pkg/process's Environment.
package cardview

import (
	"encoding/json"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// StepCards renders tool cards from facts. It holds no state: every call
// derives its pieces from the arguments, so one value serves every session,
// run and surface a process hosts, and the composition edge injects it as a
// plain literal.
type StepCards struct{}

// StepBody is the interface's name for StepBody. The method form is what a
// consumer holding the tool.StepCardViews port calls; the function form is
// what a surface with the package-local facts document calls directly.
func (StepCards) StepBody(factsJSON json.RawMessage, evt tool.StepEvent, maxBytes int) string {
	return StepBody(factsJSON, evt, maxBytes)
}

// ToolStepNotification renders one tool step's user notification. The
// visibility gates, the title, the type and the transcript role are the
// engine's own policy — tool.BuildRenderedToolStepNotification, the same
// producer the legacy paths read — so a facts-first notification and a legacy
// one are delivered or dropped by the same rules. The body renders from the
// step's facts (StepBody), and the facts ride beside the prose on both the
// input and the result.
func (StepCards) ToolStepNotification(sessionID, runID, channel string, evt tool.StepEvent) (tool.RenderedNotification, bool) {
	rendered, ok := tool.BuildRenderedToolStepNotification(sessionID, runID, channel, evt)
	if !ok {
		return tool.RenderedNotification{}, false
	}
	if body := StepBody(rendered.Facts, evt, tool.DefaultMaxFormattedBody); strings.TrimSpace(body) != "" {
		rendered.DisplayBody = body
		rendered.Input.Message = body
	}
	return rendered, true
}

// StepBody renders a settled step's display body, facts first. What the facts
// document vouches for — a stopped call's sentence, a refusal's own words —
// renders from the facts alone, so a step whose raw output was never kept (a
// replayed row with no display part, a payload facts reached first) still
// draws the card it carried instead of its raw model-facing output. What the
// facts' bounded contract deliberately does not carry — a raw error's bytes,
// an arbitrary MCP payload's JSON dump, a read's syntax highlighting — renders
// from the step event's own formatter, the legacy source that stays until
// 521E moves its production here. A step without usable facts is a legacy
// step and renders entirely that way.
func StepBody(factsJSON json.RawMessage, evt tool.StepEvent, maxBytes int) string {
	if maxBytes <= 0 {
		maxBytes = tool.DefaultMaxFormattedBody
	}
	if facts, ok := tool.ParseCardFacts(factsJSON); ok {
		if body, ok := stepBodyFromFacts(facts, evt); ok {
			return body
		}
	}
	body, _ := tool.FormatToolStepResult(evt, maxBytes)
	return strings.TrimSpace(body)
}

// stepBodyFromFacts renders the bodies the facts fully carry and reports
// whether it did. A refusal whose tool words its own decline (a permissions
// request a policy refused completes, not refuses, and its real body is the
// scope listing) stays with the event formatter, which is the only writer of
// those bytes. The user's own words and the call's input are read from the
// event first — the facts' copies are the bounded ones — and fall back to the
// facts' copies when the event is a rebuild that carries neither.
func stepBodyFromFacts(facts tool.CardFacts, evt tool.StepEvent) (string, bool) {
	switch facts.Status {
	case "canceled":
		// A stopped call ended early: it says that, not the executor's
		// error, which rides on the event for the audit alone — the same
		// sentinel the engine's formatter writes.
		return tool.StoppedCallDisplayBody, true
	case "denied":
		name := strings.ToLower(strings.TrimSpace(facts.Tool))
		if name == "" || name == "request_permissions" {
			return "", false
		}
		input := evt.Input
		if input == nil && facts.Result != nil && facts.Result.Meta != nil {
			input = facts.Result.Meta.Input
		}
		feedback := strings.TrimSpace(facts.DenyFeedback)
		if feedback == "" {
			feedback = strings.TrimSpace(evt.DenyFeedback)
		}
		return tool.DeniedToolDisplayBody(strings.TrimSpace(facts.Tool), input, feedback), true
	}
	return "", false
}
