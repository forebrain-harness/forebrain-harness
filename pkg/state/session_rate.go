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

// SessionRate is one agent's current output rate: completion tokens and
// model-call time summed over the runs that agent made, and the rounded
// one-decimal rate those totals yield.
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

func sessionRateFromUsage(rows []SessionUsage) (SessionRate, bool) {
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

// MainAgentRate reads the main agent's (the conversation's own) output rate:
// the session's top-level runs, leaving out the subagent runs they dispatched.
// Same per-run merge and rounding as every other rate. ok is false when there
// is no reading: empty session, store error, no run with model-call time, no
// completion tokens, or a rate that rounds to zero.
func (s *RunStore) MainAgentRate(ctx context.Context, sessionID string) (SessionRate, bool) {
	if s == nil || s.DB == nil {
		return SessionRate{}, false
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return SessionRate{}, false
	}
	rows, err := s.usageByRun(ctx, mainAgentAttemptUsageRowsSQL, mainAgentRunUsageRowsSQL, sid)
	if err != nil {
		return SessionRate{}, false
	}
	return sessionRateFromUsage(rows)
}

// SubagentRate reads one subagent's own output rate: the run tree of the
// subagent that runID belongs to — the top-most run below the dispatching
// top-level run, plus all of its descendants — with the same per-run merge and
// rounding. Any run of the subagent resolves to the same tree. ok is false for
// a top-level (main agent) run and under the same no-reading conditions.
func (s *RunStore) SubagentRate(ctx context.Context, runID string) (SessionRate, bool) {
	if s == nil || s.DB == nil {
		return SessionRate{}, false
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return SessionRate{}, false
	}
	root, ok := s.subagentRootRun(ctx, rid)
	if !ok {
		return SessionRate{}, false
	}
	rows, err := s.usageByRun(ctx, runTreeAttemptUsageRowsSQL, runTreeRunUsageRowsSQL, root)
	if err != nil {
		return SessionRate{}, false
	}
	return sessionRateFromUsage(rows)
}

// subagentRootRun walks a run up to the top of its subagent tree: the run
// whose parent is the dispatching top-level run. ok is false when runID is
// itself a top-level run (no subagent owns it) or cannot be read.
func (s *RunStore) subagentRootRun(ctx context.Context, runID string) (string, bool) {
	cur, err := s.GetRun(ctx, runID)
	if err != nil || cur == nil || strings.TrimSpace(cur.ParentRunID) == "" {
		return "", false
	}
	for {
		parent, err := s.GetRun(ctx, strings.TrimSpace(cur.ParentRunID))
		if err != nil || parent == nil || strings.TrimSpace(parent.ParentRunID) == "" {
			return cur.ID, true
		}
		cur = parent
	}
}
