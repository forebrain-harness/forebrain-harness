package run

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// SessionRate returns the session's current output rate projection. ok is
// false when the runner has no store, the session has no measured rate, or
// the read fails.
func SessionRate(r *Runner, sessionID string) (state.SessionRate, bool) {
	if r == nil || r.Deps == nil || r.RunRT == nil {
		return state.SessionRate{}, false
	}
	return r.RunRT.SessionRate(context.Background(), sessionID)
}

// PublishSessionRate computes the session's output rate and publishes a durable
// session_rate_updated event when the rounded rate differs from the last one
// published for this session. An empty sessionID is resolved from the run.
// Returns true only when an event was published.
func PublishSessionRate(r *Runner, runID, sessionID string) bool {
	if r == nil || r.Deps == nil || r.RunRT == nil || r.Events == nil {
		return false
	}
	runID = strings.TrimSpace(runID)
	sid := strings.TrimSpace(sessionID)
	if sid == "" && runID != "" {
		rec, err := r.RunRT.GetRun(context.Background(), runID)
		if err != nil || rec == nil {
			return false
		}
		sid = strings.TrimSpace(rec.SessionID)
	}
	if sid == "" {
		return false
	}
	rate, ok := SessionRate(r, sid)
	if !ok {
		return false
	}
	if !r.markSessionRatePublished(sid, rate.OutputTokensPerSecond) {
		return false
	}
	publishEvent(context.Background(), r.Events, runID, sid, event.RunEventSessionRate, event.SessionRatePayload{
		CompletionTokens:      rate.CompletionTokens,
		LLMMs:                 rate.LLMMs,
		OutputTokensPerSecond: rate.OutputTokensPerSecond,
	})
	return true
}

// publishSessionRateForRun is the attempt-ledger hook: the run id is enough to
// resolve the session.
func (r *Runner) publishSessionRateForRun(runID string) {
	PublishSessionRate(r, runID, "")
}

// markSessionRatePublished records rate as the last published value for sid
// and reports whether it changed. The zero value of the map is usable.
func (r *Runner) markSessionRatePublished(sid string, rate float64) bool {
	r.sessionRateMu.Lock()
	defer r.sessionRateMu.Unlock()
	if r.lastSessionRate == nil {
		r.lastSessionRate = map[string]float64{}
	}
	if prev, seen := r.lastSessionRate[sid]; seen && prev == rate {
		return false
	}
	r.lastSessionRate[sid] = rate
	return true
}
