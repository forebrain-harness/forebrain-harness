package state

import (
	"context"
	"math"
	"strings"
)

// OutputTokensPerSecond is completion tokens per second of model-call time,
// rounded to one decimal. The one implementation every surface's rate reads.
// Zero when no run recorded a duration or the rounded value is zero.
func OutputTokensPerSecond(completionTokens int, llmMs int64) float64 {
	if llmMs <= 0 || completionTokens <= 0 {
		return 0
	}
	return math.Round(float64(completionTokens)*1000/float64(llmMs)*10) / 10
}

// SessionRate is a session run tree's current output rate: completion tokens
// and model-call time summed over the runs that recorded a duration, and the
// rounded one-decimal rate those totals yield.
type SessionRate struct {
	CompletionTokens      int     `json:"completion_tokens"`
	LLMMs                 int64   `json:"llm_ms"`
	OutputTokensPerSecond float64 `json:"output_tokens_per_second"`
}

func sessionRateTotals(rows []SessionUsage) (completionTokens int, llmMs int64) {
	for _, u := range rows {
		if u.LLMMs > 0 {
			completionTokens += u.CompletionTokens
			llmMs += int64(u.LLMMs)
		}
	}
	return completionTokens, llmMs
}

// SessionRate reads the current session's output rate from the same per-run
// merge SessionOutputRate uses. ok is false when there is no reading: empty
// session, store error, no run with model-call time, no completion tokens, or
// a rate that rounds to zero.
func (s *RunStore) SessionRate(ctx context.Context, sessionID string) (SessionRate, bool) {
	if s == nil || s.DB == nil {
		return SessionRate{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionRate{}, false
	}
	rows, err := s.sessionUsageByRun(ctx, sid)
	if err != nil {
		return SessionRate{}, false
	}
	completionTokens, llmMs := sessionRateTotals(rows)
	if completionTokens <= 0 || llmMs <= 0 {
		return SessionRate{}, false
	}
	rate := OutputTokensPerSecond(completionTokens, llmMs)
	if rate <= 0 {
		return SessionRate{}, false
	}
	return SessionRate{CompletionTokens: completionTokens, LLMMs: llmMs, OutputTokensPerSecond: rate}, true
}
