package run

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// AbandonParkedRun ends a run parked on its approval gate. A parked run has no
// executor: the turn that raised the gate returned at it, so a Cancel is the
// last thing that ever touches the controller entry. Cancel alone would leave
// the run in Finishing forever - LiveRuns would keep naming it, the peer
// record would keep calling the conversation busy, and the next Submit would
// park again on the wait row that was never cleared.
//
// It reports false when runID is unknown or not parked: a running turn keeps
// its ordinary Cancel path, because its executor is still there to settle it.
// The run is finished before returning, releasing its session slot.
func AbandonParkedRun(ctx context.Context, ctl *Controller, runs *state.RunStore, runID string) bool {
	if ctl == nil {
		return false
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	phase := Finished
	found := false
	for _, live := range ctl.LiveRuns() {
		if live.RunID != runID {
			continue
		}
		phase, found = live.Phase, true
		break
	}
	if !found || phase != Waiting {
		return false
	}
	if !ctl.Cancel(runID, context.Canceled) {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if runs != nil {
		_ = runs.ClearWait(ctx, runID)
		_ = runs.SetStatus(ctx, runID, state.RunStatusCancelled)
		_ = runs.CancelRunningDescendants(ctx, runID)
	}
	ctl.Finish(runID)
	return true
}
