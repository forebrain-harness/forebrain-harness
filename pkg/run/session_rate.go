package run

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// mainAgentRate returns the main agent's (the conversation's own) output rate
// projection: the session's top-level runs, without the subagent runs they
// dispatched. ok is false when the runner has no store, the session has no
// measured rate, or the read fails.
func mainAgentRate(r *Runner, sessionID string) (state.SessionRate, bool) {
	if r == nil || r.Deps == nil || r.RunRT == nil {
		return state.SessionRate{}, false
	}
	return r.RunRT.MainAgentRate(context.Background(), sessionID)
}

// subagentRate returns one subagent run tree's output rate projection. ok is
// false when the runner has no store, the run has no measured rate, or the
// read fails.
func subagentRate(r *Runner, runID string) (state.SessionRate, bool) {
	if r == nil || r.Deps == nil || r.RunRT == nil {
		return state.SessionRate{}, false
	}
	return r.RunRT.SubagentRate(context.Background(), runID)
}

// PublishSessionRate computes the main agent's output rate and publishes a
// durable session_rate_updated event when the rounded rate differs from the
// last one published for this session. An empty sessionID is resolved from
// the run. Returns true only when an event was published.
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
	rate, ok := mainAgentRate(r, sid)
	if !ok {
		return false
	}
	if !r.markRatePublished(ratePublishKey(sid, ""), rate.OutputTokensPerSecond) {
		return false
	}
	publishEvent(context.Background(), r.Events, runID, sid, event.RunEventSessionRate, event.SessionRatePayload{
		CompletionTokens:      rate.CompletionTokens,
		LLMMs:                 rate.LLMMs,
		OutputTokensPerSecond: rate.OutputTokensPerSecond,
	})
	return true
}

// publishSessionRateForRun is the attempt-ledger hook: one model attempt
// settled on runID. A top-level run belongs to the main agent, so it
// republishes the conversation's own rate; a child run belongs to the subagent
// that made it, so it publishes that subagent's own rate, tagged with the
// roster key the agent's calls carry on ctx.
func (r *Runner) publishSessionRateForRun(ctx context.Context, runID string) {
	runID = strings.TrimSpace(runID)
	if r == nil || r.Deps == nil || r.RunRT == nil || r.Events == nil || runID == "" {
		return
	}
	rec, err := r.RunRT.GetRun(context.Background(), runID)
	if err != nil || rec == nil {
		return
	}
	sid := strings.TrimSpace(rec.SessionID)
	if sid == "" {
		return
	}
	if strings.TrimSpace(rec.ParentRunID) == "" {
		PublishSessionRate(r, runID, sid)
		return
	}
	agentID := strings.TrimSpace(tool.HookAgentIDFromContext(ctx))
	if agentID == "" {
		return
	}
	rate, ok := subagentRate(r, runID)
	if !ok {
		return
	}
	if !r.markRatePublished(ratePublishKey(sid, agentID), rate.OutputTokensPerSecond) {
		return
	}
	publishEvent(context.Background(), r.Events, runID, sid, event.RunEventSubagentRate, event.SubagentRatePayload{
		AgentID:               agentID,
		CompletionTokens:      rate.CompletionTokens,
		LLMMs:                 rate.LLMMs,
		OutputTokensPerSecond: rate.OutputTokensPerSecond,
	})
}

// ratePublishKey names one publication scope: the conversation's own rate when
// agentID is empty, a subagent's own rate otherwise.
func ratePublishKey(sessionID, agentID string) string {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return sessionID
	}
	return sessionID + "\x00" + agentID
}

// markRatePublished records rate as the last published value for key and
// reports whether it changed. The zero value of the map is usable.
func (r *Runner) markRatePublished(key string, rate float64) bool {
	r.sessionRateMu.Lock()
	defer r.sessionRateMu.Unlock()
	if r.lastPublishedRate == nil {
		r.lastPublishedRate = map[string]float64{}
	}
	if prev, seen := r.lastPublishedRate[key]; seen && prev == rate {
		return false
	}
	r.lastPublishedRate[key] = rate
	return true
}
