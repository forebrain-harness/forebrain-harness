package tui

import (
	"encoding/json"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// stepCards returns the facts-first card renderer this session renders tool
// bodies with: the process environment's injected renderer when there is one,
// and the session's own for a bare session.
func (s *ChatSession) stepCards() tool.StepCardViews {
	if s == nil {
		return nil
	}
	if s.Env != nil {
		if cards := s.Env.StepCards(); cards != nil {
			return cards
		}
	}
	return s.cards
}

// StepCards exposes the session's card renderer through the Session interface's
// optional surface, so replay paths that hold only a Session can render cards.
func (s *ChatSession) StepCards() tool.StepCardViews { return s.stepCards() }

// renderToolStepBody renders one step event's card body from its facts through
// the session's injected renderer. A session without a renderer draws no body:
// history is not decoded through a legacy formatter (plan 521E).
func (s *ChatSession) renderToolStepBody(factsJSON json.RawMessage, evt tool.StepEvent) string {
	if cards := s.stepCards(); cards != nil {
		return strings.TrimSpace(cards.StepBody(factsJSON, evt, tool.DefaultMaxFormattedBody))
	}
	return ""
}

// renderStepBodyWithCards renders one step event's card body through the given
// renderer; nil draws nothing.
func renderStepBodyWithCards(cards tool.StepCardViews, factsJSON json.RawMessage, evt tool.StepEvent) string {
	if cards == nil {
		return ""
	}
	return strings.TrimSpace(cards.StepBody(factsJSON, evt, tool.DefaultMaxFormattedBody))
}

// factsSummary joins a card's header facts into the one-line summary the
// terminal's Message carries beside the body.
func factsSummary(facts tool.CardFacts) string {
	parts := make([]string, 0, 3)
	for _, part := range []string{facts.Action, facts.Target, facts.Suffix} {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " ")
}

// factsSummaryFromJSON parses a facts document and joins its header facts, ""
// when the document is not usable.
func factsSummaryFromJSON(raw json.RawMessage) string {
	if facts, ok := tool.ParseCardFacts(raw); ok {
		return factsSummary(facts)
	}
	return ""
}

// factsHidden reports whether a facts document names a row no surface draws:
// a delivered review's handoff, or a call the run never started — a queued
// message took the turn from it, a refusal stopped the turn before it, or the
// turn was cancelled first.
func factsHidden(facts tool.CardFacts) bool {
	switch strings.TrimSpace(facts.Reason) {
	case tool.CardReasonPlanReviewDelivered, tool.CardReasonSteerPreempted,
		tool.CardReasonRejectionStopped, tool.CardReasonCancelledBeforeStart:
		return true
	}
	return false
}

// cardsOfSession returns the card renderer a Session value exposes, if any.
func cardsOfSession(session Session) tool.StepCardViews {
	if provider, ok := session.(interface{ StepCards() tool.StepCardViews }); ok {
		return provider.StepCards()
	}
	return nil
}
