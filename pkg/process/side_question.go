// Side questions (/btw): the composition root's wiring between the engine's
// side-question board (turn.Service) and the conversation's own request chain
// (run.AskSideQuestion).
package process

import (
	"context"
	"errors"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// SideQuestionAsker is the side-question request a surface installs on its
// turn.Service (turn.SideQuestionConfig.Ask). The question rides the
// conversation's own runner — the pooled project runner when the conversation
// has one — so it starts with the same prefix that conversation's turns do.
//
// A conversation that has not run yet may sit on a runner nobody loaded — a
// fresh chat in the web or the panel, whose first turn would load it. The
// question loads it once, the way that turn would; a runner that stays
// unloaded is reported, never swapped for another.
func (env *Environment) SideQuestionAsker() turn.SideQuestionAskFunc {
	return func(ctx context.Context, sessionID, question string, prior []turn.SideExchange) (turn.SideQuestionReply, error) {
		if env == nil || env.Runner == nil {
			return turn.SideQuestionReply{}, errors.New("side question: no runner is loaded")
		}
		sessionID = strings.TrimSpace(sessionID)
		if sessionID == "" {
			return turn.SideQuestionReply{}, run.ErrSideQuestionNotLoaded
		}
		r, err := env.RunnerForTurn(ctx, sessionID)
		if err != nil {
			// A project runner that cannot be resolved is the same refusal a
			// normal turn gets. Never paper over it with the base runner.
			return turn.SideQuestionReply{}, err
		}
		res, err := run.AskSideQuestion(ctx, r, sessionID, question, sideExchangesForRun(prior))
		if errors.Is(err, run.ErrSideQuestionNotLoaded) && r != nil {
			if loadErr := r.Load(); loadErr != nil {
				return turn.SideQuestionReply{}, loadErr
			}
			res, err = run.AskSideQuestion(ctx, r, sessionID, question, sideExchangesForRun(prior))
		}
		if err != nil {
			return turn.SideQuestionReply{}, err
		}
		return turn.SideQuestionReply{Answer: res.Answer, ToolCalled: res.ToolCalled, CutOff: res.CutOff}, nil
	}
}

// sideExchangesForRun carries the board's exchanges into the request's own
// shape: the two packages are siblings and share no type.
func sideExchangesForRun(prior []turn.SideExchange) []run.SideExchange {
	out := make([]run.SideExchange, 0, len(prior))
	for _, ex := range prior {
		out = append(out, run.SideExchange{Question: ex.Question, Answer: ex.Answer})
	}
	return out
}
