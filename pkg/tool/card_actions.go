// A card's header facts: how a CardFacts gets its action, target and suffix,
// and the label vocabulary those fields can name. The derivation is the same
// one every surface runs today — DisplayHeaderParts over a DisplayFrame — so
// facts, the live card and a replayed row all say the same words about the same
// call (plan 521A; the surfaces keep rendering from their own paths until
// stages B/C switch them).
package tool

import (
	"sort"
	"strings"
	"time"
)

// CardReason* are the reasons a card can carry for a status a surface words
// specially or drops. They are stable keys, not sentences: each surface says
// them in its reader's language (testdata/card_labels.json is the golden copy
// both sides pin).
const (
	// CardReasonSteerPreempted: the call never started because a queued user
	// message took the turn first.
	CardReasonSteerPreempted = "steer_preempted"
	// CardReasonCancelledBeforeStart: the call never started because the turn
	// was cancelled first.
	CardReasonCancelledBeforeStart = "cancelled_before_start"
	// CardReasonRejectionStopped: the run never started the call because a
	// refusal without words stopped the turn.
	CardReasonRejectionStopped = "rejection_stopped"
	// CardReasonPlanReviewDelivered: the plan gate closed because review
	// delivery arrived, never by the user's hand.
	CardReasonPlanReviewDelivered = "plan_review_delivered"
)

// cardFactsHeader derives a step's header facts from the shared derivation.
// The frame's Content is the turn-diff section built straight from the output
// map — the same bytes the card body opens with — because a write's head reads
// its "Wrote"/"Created" choice from the diff; no stored display body is
// consulted. Paths are shown the way every surface shows them today, relative
// to the process's working directory.
func cardFactsHeader(evt StepEvent, meta ToolMeta) (action, target, suffix string) {
	// The citation card's head names what was used, from the valid entries
	// the tool recorded — never the raw arguments, and always the same fixed
	// action word on every surface.
	if IsMemoryCitationTool(meta.ToolName) {
		target, suffix := memoryCitationCardHeader(evt)
		return MemoryCitationCardAction, target, suffix
	}
	summary := SummarizeToolStep(evt)
	return cardHeaderParts(cardFactsFrame(meta, summary, cardFactsStatusIsFinal(meta.Status), evt.Duration, turnDiffSection(evt.Output)))
}

// cardFactsHeaderFromMeta is cardFactsHeader for a call that has no step
// event: a cancelled call's synthetic answer, a migrated row, a provider web
// search. With no step there is no summary and no output to read a diff from.
func cardFactsHeaderFromMeta(meta ToolMeta, final bool) (action, target, suffix string) {
	return cardHeaderParts(cardFactsFrame(meta, "", final, 0, ""))
}

func cardFactsFrame(meta ToolMeta, summary string, final bool, duration time.Duration, content string) DisplayFrame {
	return DisplayFrame{
		Title:    meta.ToolName,
		Summary:  summary,
		Meta:     meta,
		Final:    final,
		Content:  content,
		Duration: duration,
	}
}

// cardFactsStatusIsFinal reports whether a status settles a card: only a call
// still executing — or parked at an approval — is still moving.
func cardFactsStatusIsFinal(status string) bool {
	switch strings.TrimSpace(status) {
	case "running", "awaiting approval", "":
		return false
	default:
		return true
	}
}

func cardHeaderParts(f DisplayFrame) (action, target, suffix string) {
	parts := DisplayHeaderParts(f, "")
	return parts.Action, parts.Target, parts.Suffix
}

// The status words CardFacts.Status can carry: the same vocabulary
// ToolMeta.Status already speaks, restated here so the facts' label table is
// closed over its own fields.
var cardFactsStatuses = []string{
	"running", "completed", "failed", "denied", "canceled", "awaiting approval", "not_run",
}

// CardFactsLabels is every label a CardFacts can put in a card head: the
// action vocabulary, the status words and the reason keys. The golden copy in
// testdata/card_labels.json is what the web's locale tables read, so a new
// label here fails that side's test until it has the words (the same contract
// header_actions.json holds for the header's actions alone).
func CardFactsLabels() []string {
	labels := append([]string{}, HeaderActions()...)
	labels = append(labels, cardFactsStatuses...)
	labels = append(labels,
		CardReasonSteerPreempted,
		CardReasonCancelledBeforeStart,
		CardReasonRejectionStopped,
		CardReasonPlanReviewDelivered,
	)
	sort.Strings(labels)
	out := labels[:0]
	for i, label := range labels {
		if i > 0 && labels[i-1] == label {
			continue
		}
		out = append(out, label)
	}
	return out
}
