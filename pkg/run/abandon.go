package run

import (
	"context"
	"errors"
	"log/slog"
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
// It also reports false when the durable settle failed, because a wait row
// that survived it re-parks the conversation's next Submit; the run is
// finished in memory either way, releasing its session slot.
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
		err := errors.Join(
			runs.ClearWait(ctx, runID),
			runs.SetStatus(ctx, runID, state.RunStatusCancelled),
			runs.CancelRunningDescendants(ctx, runID),
		)
		if err != nil {
			ctl.Finish(runID)
			slog.ErrorContext(ctx, "parked run abandon could not be persisted", "run_id", runID, "err", err)
			return false
		}
	}
	ctl.Finish(runID)
	return true
}
