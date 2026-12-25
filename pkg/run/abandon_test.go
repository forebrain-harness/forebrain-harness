package run

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// abandonParkedFixture is a store with one conversation row and one parked run:
// the run the controller holds behind its approval gate.
type abandonParkedFixture struct {
	ctl  *Controller
	runs *state.RunStore
	park *state.Run
}

func newAbandonParkedFixture(t *testing.T) abandonParkedFixture {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// fb_runs.session_id references fb_sessions(id), so the conversation row has
	// to exist before a run can name it.
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "conv-x", "conv-x"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	runs := &state.RunStore{DB: db}
	parked, err := runs.CreateRun(ctx, "conv-x", "hi")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	ctl := NewController()
	if _, err := ctl.Begin(ctx, parked.ID, "conv-x"); err != nil {
		t.Fatalf("begin run: %v", err)
	}
	if !ctl.WaitApproval(parked.ID) {
		t.Fatalf("run %s did not park on its gate", parked.ID)
	}
	// The wait row references the action row it waits on.
	act, err := (&state.ActionService{DB: db}).CreatePending(ctx, "conv-x", "tool_approval", map[string]any{})
	if err != nil {
		t.Fatalf("create action: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, parked.ID, state.Wait{RunID: parked.ID, ActionID: act.ID}); err != nil {
		t.Fatalf("set waiting action: %v", err)
	}
	return abandonParkedFixture{ctl: ctl, runs: runs, park: parked}
}

func TestAbandonParkedRunFinishesAParkedRun(t *testing.T) {
	ctx := context.Background()
	f := newAbandonParkedFixture(t)

	if !AbandonParkedRun(ctx, f.ctl, f.runs, f.park.ID) {
		t.Fatalf("abandon parked run %s: want the run settled", f.park.ID)
	}
	if _, ok := f.ctl.Get(f.park.ID); ok {
		t.Fatalf("controller still holds the parked run %s", f.park.ID)
	}
	wait, err := f.runs.GetWaitForRun(ctx, f.park.ID)
	if err != nil {
		t.Fatalf("get wait: %v", err)
	}
	if wait != nil {
		t.Fatalf("wait row survived the abandon: %+v", wait)
	}
	got, err := f.runs.GetRun(ctx, f.park.ID)
	if err != nil {
		t.Fatalf("get run: %v", err)
	}
	if got.Status != state.RunStatusCancelled {
		t.Fatalf("run status = %q; want %q", got.Status, state.RunStatusCancelled)
	}
	// The session slot is free again: a second run of the same conversation
	// takes it, which only a finished first run allows.
	slotCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := f.ctl.Begin(slotCtx, "another", "conv-x"); err != nil {
		t.Fatalf("session slot still held: %v", err)
	}
}

func TestAbandonParkedRunLeavesARunningRun(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "conv-x", "conv-x"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	runs := &state.RunStore{DB: db}
	live, err := runs.CreateRun(ctx, "conv-x", "hi")
	if err != nil {
		t.Fatalf("create run: %v", err)
	}
	ctl := NewController()
	if _, err := ctl.Begin(ctx, live.ID, "conv-x"); err != nil {
		t.Fatalf("begin run: %v", err)
	}

	if AbandonParkedRun(ctx, ctl, runs, live.ID) {
		t.Fatalf("abandon settled a running run %s; its executor must settle it", live.ID)
	}
	if _, ok := ctl.Get(live.ID); !ok {
		t.Fatalf("controller dropped the running run %s", live.ID)
	}
}

func TestAbandonParkedRunRefusesAnUnknownRun(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runs := &state.RunStore{DB: db}

	if AbandonParkedRun(ctx, NewController(), runs, "no-such-run") {
		t.Fatalf("abandon settled a run the controller does not hold")
	}
}

func TestAbandonParkedRunCancelsItsDescendants(t *testing.T) {
	ctx := context.Background()
	f := newAbandonParkedFixture(t)
	child, err := f.runs.CreateSubagentRun(ctx, f.park.ID, "conv-x", "child")
	if err != nil {
		t.Fatalf("create child run: %v", err)
	}

	if !AbandonParkedRun(ctx, f.ctl, f.runs, f.park.ID) {
		t.Fatalf("abandon parked run %s: want the run settled", f.park.ID)
	}
	got, err := f.runs.GetRun(ctx, child.ID)
	if err != nil {
		t.Fatalf("get child run: %v", err)
	}
	if got.Status != state.RunStatusCancelled {
		t.Fatalf("child status = %q; want %q", got.Status, state.RunStatusCancelled)
	}
}

// TestAbandonParkedRunReportsASettleItCouldNotPersist pins the failure path. A
// run whose durable settle failed is still finished in memory — its executor is
// gone, so nothing else would release the session slot — but the abandon must
// not claim it settled: a wait row that survived it re-parks the conversation's
// next Submit on an approval nobody will answer.
func TestAbandonParkedRunReportsASettleItCouldNotPersist(t *testing.T) {
	ctx := context.Background()
	f := newAbandonParkedFixture(t)

	// Closing the store is the failure a real settle reports; the fixture
	// holds the production RunStore rather than a stub.
	if err := f.runs.DB.Close(); err != nil {
		t.Fatalf("close state: %v", err)
	}

	if AbandonParkedRun(ctx, f.ctl, f.runs, f.park.ID) {
		t.Fatalf("abandon of %s claimed the run settled although the settle could not be persisted", f.park.ID)
	}
	if _, ok := f.ctl.Get(f.park.ID); ok {
		t.Fatalf("controller still holds %s; the run must be finished in memory on both paths", f.park.ID)
	}
}
