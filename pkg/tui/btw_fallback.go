// The terminal's text fallback for /btw (plan 540): the engine's side-question
// port on this surface. The terminal's own panel is plan 541; this is the
// answer a /btw line gets when no panel can open, and the one a client of the
// terminal's channel gets from the gateway's slash path.
package tui

import (
	"context"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// AskSideQuestion is the side-question port the engine's /btw calls on this
// surface (turn.SideQuestionHandler). It blocks until the answer lands, as the
// engine's command path expects (see /compact).
func (s *ChatSession) AskSideQuestion(ctx context.Context, sessionID, question string) turn.SideQuestionOutcome {
	if s == nil || s.Core == nil {
		return turn.SideQuestionOutcome{Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService}
	}
	return s.Core.AskSideQuestion(ctx, sessionID, question)
}
