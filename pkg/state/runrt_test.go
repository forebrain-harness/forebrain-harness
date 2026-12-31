package state

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// insertActionIgnoreSQL seeds an fb_actions row a wait references, leaving an
// existing row alone.
var insertActionIgnoreSQL = dbx.SQL{
	SQLite: `INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(id) DO NOTHING`,
	MySQL: `INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE id=id`,
	Postgres: `INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
		VALUES($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT(id) DO NOTHING`,
}

// --- Wait-resume lease semantics -------------------------------------------
//
// The table-driven cases below pin every branch of the durable continuation
// lease. They are written against the observable API only, so the storage
// behind them (a JSON blob, typed columns, ...) can change without the
// contract moving.

func newLeaseTestStore(t *testing.T) (*RunStore, string) {
	t.Helper()
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := NewSessionStore(db, "main")
	if err := store.Ensure(ctx, "s", "s"); err != nil {
		t.Fatal(err)
	}
	rt := &RunStore{DB: db}
	run, err := rt.CreateRun(ctx, "s", "input")
	if err != nil {
		t.Fatal(err)
	}
	return rt, run.ID
}

func seedWait(t *testing.T, rt *RunStore, sessionID, runID string, w Wait) {
	t.Helper()
	ctx := context.Background()
	if _, err := dbx.Exec(ctx, rt.DB, insertActionIgnoreSQL.For(dbx.DialectOf(rt.DB)),
		w.ActionID, sessionID, "tool_approval", string(ActionPending), "{}", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := rt.SetWaitingAction(ctx, runID, w); err != nil {
		t.Fatal(err)
	}
}

// mustWaitAction creates the fb_actions row a wait references; the foreign
// key enforces that every parked run waits on a real action.
func mustWaitAction(t *testing.T, db *sql.DB, sessionID, actionID string) {
	t.Helper()
	if _, err := dbx.Exec(context.Background(), db, insertActionIgnoreSQL.For(dbx.DialectOf(db)),
		actionID, sessionID, "tool_approval", string(ActionPending), "{}", 1, 1); err != nil {
		t.Fatal(err)
	}
}

func TestClaimWaitResumeBranches(t *testing.T) {
	cases := []struct {
		name    string
		seed    func(nowMs, staleMs int64) *Wait
		owner   string
		refresh bool
		want    bool // ClaimWaitResume result
	}{
		{name: "no continuation row", seed: nil, owner: "p1", want: false},
		{name: "unowned wait is claimable", seed: func(int64, int64) *Wait { return &Wait{} }, owner: "p1", want: true},
		{name: "legacy owner without timestamp is stale", seed: func(int64, int64) *Wait { return &Wait{ResumeOwner: "p0"} }, owner: "p1", want: true},
		{name: "another live owner blocks the claim", seed: func(nowMs, _ int64) *Wait {
			return &Wait{ResumeOwner: "p0", ResumeClaimedAt: nowMs}
		}, owner: "p1", want: false},
		{name: "own live lease is not re-claimed", seed: func(nowMs, _ int64) *Wait {
			return &Wait{ResumeOwner: "p1", ResumeClaimedAt: nowMs}
		}, owner: "p1", want: false},
		{name: "another owner with a stale lease is taken over", seed: func(_, staleMs int64) *Wait {
			return &Wait{ResumeOwner: "p0", ResumeClaimedAt: staleMs}
		}, owner: "p1", want: true},
		{name: "own stale lease is re-claimed", seed: func(_, staleMs int64) *Wait {
			return &Wait{ResumeOwner: "p1", ResumeClaimedAt: staleMs}
		}, owner: "p1", want: true},
		{name: "execution fence blocks any other owner", seed: func(nowMs, _ int64) *Wait {
			return &Wait{ResumeOwner: "p0", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseExecutionStarted}
		}, owner: "p1", want: false},
		{name: "execution fence blocks even its own owner without refresh", seed: func(nowMs, _ int64) *Wait {
			return &Wait{ResumeOwner: "p1", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseExecutionStarted}
		}, owner: "p1", want: false},
		{name: "uncertain outcome blocks the claim", seed: func(nowMs, _ int64) *Wait {
			return &Wait{ResumeOwner: "p0", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseUncertain}
		}, owner: "p1", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The lease window is read at the subtest's start, not the parent's:
			// a slow engine runs the later subtests past a parent-wide stamp.
			nowMs := time.Now().UTC().UnixMilli()
			staleMs := nowMs - int64(WaitResumeLease.Milliseconds()) - 1000
			rt, runID := newLeaseTestStore(t)
			if tc.seed != nil {
				w := *tc.seed(nowMs, staleMs)
				w.ActionID = "act-" + tc.name
				w.ToolName = "shell"
				seedWait(t, rt, "s", runID, w)
			}
			var (
				got bool
				err error
			)
			if tc.refresh {
				err = rt.MarkWaitResumeOwner(context.Background(), runID, "act-"+tc.name, tc.owner)
			} else {
				got, err = rt.ClaimWaitResume(context.Background(), runID, "act-"+tc.name, tc.owner)
			}
			if err != nil {
				t.Fatalf("claim branch error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("claim = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMarkWaitResumeOwnerBranches(t *testing.T) {
	cases := []struct {
		name         string
		seed         func(nowMs int64) Wait
		wantErr      string // "" means nil
		wantNotFound bool
	}{
		{name: "own live lease refreshes", seed: func(nowMs int64) Wait {
			return Wait{ResumeOwner: "p1", ResumeClaimedAt: nowMs}
		}},
		{name: "own fenced lease still refreshes", seed: func(nowMs int64) Wait {
			return Wait{ResumeOwner: "p1", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseExecutionStarted}
		}},
		{name: "another live owner is refused", seed: func(nowMs int64) Wait {
			return Wait{ResumeOwner: "p0", ResumeClaimedAt: nowMs}
		}, wantErr: "owned by another live process"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The lease window is read at the subtest's start, not the parent's:
			// a slow engine runs the later subtests past a parent-wide stamp.
			nowMs := time.Now().UTC().UnixMilli()
			rt, runID := newLeaseTestStore(t)
			w := tc.seed(nowMs)
			w.ActionID, w.ToolName = "act", "shell"
			seedWait(t, rt, "s", runID, w)
			err := rt.MarkWaitResumeOwner(context.Background(), runID, "act", "p1")
			switch {
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("error = %v, want it to mention %q", err, tc.wantErr)
			case tc.wantErr == "" && err != nil:
				t.Fatalf("error = %v, want nil", err)
			}
		})
	}
	t.Run("missing continuation", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		if err := rt.MarkWaitResumeOwner(context.Background(), runID, "missing", "p1"); !errors.Is(err, ErrNoWaitContinuation) {
			t.Fatalf("error = %v, want ErrNoWaitContinuation", err)
		}
	})
}

func TestReleaseWaitResumeOwnerBranches(t *testing.T) {
	nowMs := time.Now().UTC().UnixMilli()
	ctx := context.Background()
	t.Run("missing row is a no-op", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		if err := rt.ReleaseWaitResumeOwner(ctx, runID, "missing", "p1"); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
	})
	t.Run("another owner's lease is left alone", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p0", ResumeClaimedAt: nowMs})
		if err := rt.ReleaseWaitResumeOwner(ctx, runID, "act", "p1"); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		owned, err := rt.WaitResumeOwnedBy(ctx, runID, "act", "p0")
		if err != nil || !owned {
			t.Fatalf("p0 still owns = %v, %v; release must not clear another owner's fence", owned, err)
		}
	})
	t.Run("crossed execution fence refuses release", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p1", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseExecutionStarted})
		err := rt.ReleaseWaitResumeOwner(ctx, runID, "act", "p1")
		if err == nil || !strings.Contains(err.Error(), "execution fence") {
			t.Fatalf("error = %v, want the fence refusal", err)
		}
	})
	t.Run("own claim is released", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p1", ResumeClaimedAt: nowMs})
		if err := rt.ReleaseWaitResumeOwner(ctx, runID, "act", "p1"); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
		w, err := rt.GetWaitForRun(ctx, runID)
		if err != nil || w == nil {
			t.Fatalf("wait after release = %v, %v", w, err)
		}
		if w.ResumeOwner != "" || w.ResumePhase != "" || w.ResumeClaimedAt != 0 {
			t.Fatalf("released lease = %+v, want it cleared", w)
		}
	})
}

func TestBeginWaitResumeExecutionBranches(t *testing.T) {
	nowMs := time.Now().UTC().UnixMilli()
	ctx := context.Background()
	t.Run("missing run", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		if err := rt.BeginWaitResumeExecution(ctx, runID, "missing", "p1"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("error = %v, want ErrRunNotFound", err)
		}
	})
	t.Run("another owner cannot cross the fence", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p0", ResumeClaimedAt: nowMs})
		err := rt.BeginWaitResumeExecution(ctx, runID, "act", "p1")
		if err == nil || !strings.Contains(err.Error(), "not owned") {
			t.Fatalf("error = %v, want the ownership refusal", err)
		}
	})
	t.Run("own claim crosses and second crossing refuses", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p1", ResumeClaimedAt: nowMs})
		if err := rt.BeginWaitResumeExecution(ctx, runID, "act", "p1"); err != nil {
			t.Fatalf("first crossing: %v", err)
		}
		err := rt.BeginWaitResumeExecution(ctx, runID, "act", "p1")
		if err == nil || !strings.Contains(err.Error(), "already started") {
			t.Fatalf("second crossing error = %v, want the idempotence refusal", err)
		}
	})
}

func TestMarkWaitResumeUncertainBranches(t *testing.T) {
	nowMs := time.Now().UTC().UnixMilli()
	ctx := context.Background()
	t.Run("missing row is a no-op", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		if err := rt.MarkWaitResumeUncertain(ctx, runID, "missing"); err != nil {
			t.Fatalf("error = %v, want nil", err)
		}
	})
	t.Run("unstarted execution refuses", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p1", ResumeClaimedAt: nowMs})
		err := rt.MarkWaitResumeUncertain(ctx, runID, "act")
		if err == nil || !strings.Contains(err.Error(), "not started") {
			t.Fatalf("error = %v, want the not-started refusal", err)
		}
	})
	t.Run("started execution becomes uncertain, idempotently", func(t *testing.T) {
		rt, runID := newLeaseTestStore(t)
		seedWait(t, rt, "s", runID, Wait{ActionID: "act", ToolName: "shell", ResumeOwner: "p1", ResumeClaimedAt: nowMs, ResumePhase: WaitResumePhaseExecutionStarted})
		if err := rt.MarkWaitResumeUncertain(ctx, runID, "act"); err != nil {
			t.Fatalf("first marking: %v", err)
		}
		if err := rt.MarkWaitResumeUncertain(ctx, runID, "act"); err != nil {
			t.Fatalf("second marking must be a no-op: %v", err)
		}
		w, err := rt.GetWaitForRun(ctx, runID)
		if err != nil || w == nil || w.ResumePhase != WaitResumePhaseUncertain {
			t.Fatalf("phase after marking = %+v, %v", w, err)
		}
	})
}

// ensureSessionsForRuns creates the session rows a test's runs reference; the
// runs table's foreign key enforces that every run belongs to one.
func ensureSessionsForRuns(t *testing.T, db *sql.DB, sessionIDs ...string) {
	t.Helper()
	store := NewSessionStore(db, "main")
	for _, sid := range sessionIDs {
		if err := store.Ensure(context.Background(), sid, sid); err != nil {
			t.Fatal(err)
		}
	}
}

// --- Session exclusivity, owner leases, and abandonment ---------------------
//
// Two RunStores on one database file are two processes: the exclusivity rule
// must hold across them, not just inside one store.

// newTwoOwnerStores opens one database with two owned stores, the sessions
// named in sids already created.
func newTwoOwnerStores(t *testing.T, sids ...string) (*RunStore, *RunStore, *sql.DB) {
	t.Helper()
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureSessionsForRuns(t, db, sids...)
	return &RunStore{DB: db, Owner: "owner-a"}, &RunStore{DB: db, Owner: "owner-b"}, db
}

// ageOwnerLease moves an owner's heartbeat far enough back that its runs read
// as abandoned.
func ageOwnerLease(t *testing.T, db *sql.DB, owner string) {
	t.Helper()
	_, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_run_owners SET heartbeat_at_ms=? WHERE owner=?`),
		time.Now().UnixMilli()-RunOwnerLease.Milliseconds()-5000, owner)
	if err != nil {
		t.Fatal(err)
	}
}

func TestCreateRunRefusesASessionWithALiveRun(t *testing.T) {
	ctx := context.Background()
	a, b, _ := newTwoOwnerStores(t, "s1", "s2")
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if _, err := a.CreateRun(ctx, "s1", "hello"); err != nil {
		t.Fatal(err)
	}
	_, err = b.CreateRun(ctx, "s1", "again")
	if !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("second owner's run refused with %v, want the session-busy family", err)
	}
	// b is a different process from the one driving the run, so the refusal
	// names the other surface rather than the plain "already running".
	if !errors.Is(err, ErrSessionRunningElsewhere) {
		t.Fatalf("refusal = %v, want ErrSessionRunningElsewhere", err)
	}
	const want = "This conversation is running on another surface (the terminal or the web); send again when it finishes there."
	if err.Error() != want {
		t.Fatalf("refusal text = %q, want %q", err.Error(), want)
	}
	if code := SessionBusyCode(err); code != "session_running_elsewhere" {
		t.Fatalf("SessionBusyCode = %q, want session_running_elsewhere", code)
	}
	// Another session is untouched: the rule is per conversation.
	if _, err := b.CreateRun(ctx, "s2", "fresh conversation"); err != nil {
		t.Fatalf("run in another session: %v", err)
	}
	live, err := b.SessionHasLiveRun(ctx, "s1")
	if err != nil {
		t.Fatal(err)
	}
	if !live {
		t.Fatal("SessionHasLiveRun must see the run that blocks s1")
	}
}

func TestCreateRunRefusesASessionParkedOnApproval(t *testing.T) {
	ctx := context.Background()
	a, b, _ := newTwoOwnerStores(t, "s1")
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	run, err := a.CreateRun(ctx, "s1", "parked")
	if err != nil {
		t.Fatal(err)
	}
	mustWaitAction(t, a.DB, "s1", "act-park")
	if err := a.SetWaitingAction(ctx, run.ID, Wait{ActionID: "act-park", ToolName: "shell", ToolInputJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	_, err = b.CreateRun(ctx, "s1", "while parked")
	// b is a different process from the one that parked the run, so it is
	// told the approval is on the other surface.
	if !errors.Is(err, ErrSessionBusy) || !errors.Is(err, ErrSessionAwaitingApprovalElsewhere) {
		t.Fatalf("refusal = %v, want ErrSessionAwaitingApprovalElsewhere", err)
	}
	const want = "This conversation is waiting for an approval on another surface (the terminal or the web); answer it there before sending another message."
	if err.Error() != want {
		t.Fatalf("refusal text = %q, want %q", err.Error(), want)
	}
	if code := SessionBusyCode(err); code != "session_awaiting_approval_elsewhere" {
		t.Fatalf("SessionBusyCode = %q, want session_awaiting_approval_elsewhere", code)
	}
}

// TestCreateRunNamesTheSurfaceHoldingTheSession pins who the refusal blames:
// the run's own process hears the plain sentence, another live process is told
// the conversation is on another surface, and a store with no owner — which
// cannot tell two surfaces apart — keeps the old, unqualified sentence.
func TestCreateRunNamesTheSurfaceHoldingTheSession(t *testing.T) {
	ctx := context.Background()
	const (
		runningText          = "This conversation is already running a turn; send again when it finishes."
		runningElsewhereText = "This conversation is running on another surface (the terminal or the web); send again when it finishes there."
		parkedText           = "This conversation is waiting for an approval; answer it before sending another message."
		parkedElsewhereText  = "This conversation is waiting for an approval on another surface (the terminal or the web); answer it there before sending another message."
	)
	for _, parked := range []bool{false, true} {
		name := "a running run"
		if parked {
			name = "a run parked on an approval"
		}
		t.Run(name, func(t *testing.T) {
			a, b, db := newTwoOwnerStores(t, "s1")
			// Both processes are live, so the run's owner is a real surface.
			for _, s := range []*RunStore{a, b} {
				stop, err := s.HoldOwnerLease(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer stop()
			}
			run, err := a.CreateRun(ctx, "s1", "occupied by a")
			if err != nil {
				t.Fatal(err)
			}
			if parked {
				mustWaitAction(t, db, "s1", "act-named")
				if err := a.SetWaitingAction(ctx, run.ID, Wait{ActionID: "act-named", ToolName: "shell", ToolInputJSON: "{}"}); err != nil {
					t.Fatal(err)
				}
			}
			wantOwn, wantOther := ErrSessionRunning, ErrSessionRunningElsewhere
			textOwn, textOther, codeOther := runningText, runningElsewhereText, "session_running_elsewhere"
			if parked {
				wantOwn, wantOther = ErrSessionAwaitingApproval, ErrSessionAwaitingApprovalElsewhere
				textOwn, textOther, codeOther = parkedText, parkedElsewhereText, "session_awaiting_approval_elsewhere"
			}

			// The process driving the run hears the plain sentence.
			_, err = a.CreateRun(ctx, "s1", "again")
			if !errors.Is(err, ErrSessionBusy) || !errors.Is(err, wantOwn) {
				t.Fatalf("holder refused with %v, want %v", err, wantOwn)
			}
			if err.Error() != textOwn {
				t.Fatalf("holder refusal text = %q, want %q", err.Error(), textOwn)
			}
			if code := SessionBusyCode(err); code != SessionBusyCode(wantOwn) {
				t.Fatalf("holder code = %q, want %q", code, SessionBusyCode(wantOwn))
			}

			// Another live process is told the conversation is on another surface.
			_, err = b.CreateRun(ctx, "s1", "from the other surface")
			if !errors.Is(err, ErrSessionBusy) || !errors.Is(err, wantOther) {
				t.Fatalf("other process refused with %v, want %v", err, wantOther)
			}
			if err.Error() != textOther {
				t.Fatalf("other refusal text = %q, want %q", err.Error(), textOther)
			}
			if code := SessionBusyCode(err); code != codeOther {
				t.Fatalf("other code = %q, want %q", code, codeOther)
			}

			// A store with no owner cannot tell one surface from another, so it
			// keeps the old, unqualified sentence.
			ownerless := &RunStore{DB: db}
			_, err = ownerless.CreateRun(ctx, "s1", "from a store without an owner")
			if !errors.Is(err, ErrSessionBusy) || !errors.Is(err, wantOwn) {
				t.Fatalf("ownerless refusal = %v, want %v", err, wantOwn)
			}
			if err.Error() != textOwn {
				t.Fatalf("ownerless refusal text = %q, want %q", err.Error(), textOwn)
			}
		})
	}
}

// TestCreateRunDoesNotBlameASurfaceThatIsGone covers a parked run whose owner
// stopped renewing its lease: a parked run blocks whatever its owner's lease
// says, but a refusal must not send the reader to a surface that is no longer
// there.
func TestCreateRunDoesNotBlameASurfaceThatIsGone(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s1")
	// a parks a run, then a's lease lapses: its heartbeat row is stale.
	run, err := a.CreateRun(ctx, "s1", "parked by a process that went quiet")
	if err != nil {
		t.Fatal(err)
	}
	mustWaitAction(t, db, "s1", "act-stale")
	if err := a.SetWaitingAction(ctx, run.ID, Wait{ActionID: "act-stale", ToolName: "shell", ToolInputJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_run_owners(owner, heartbeat_at_ms) VALUES(?, ?)`),
		"owner-a", time.Now().UnixMilli()-RunOwnerLease.Milliseconds()-5000); err != nil {
		t.Fatal(err)
	}
	_, err = b.CreateRun(ctx, "s1", "while parked by a gone process")
	if !errors.Is(err, ErrSessionBusy) || !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatalf("refusal = %v, want the plain ErrSessionAwaitingApproval", err)
	}
	if errors.Is(err, ErrSessionAwaitingApprovalElsewhere) {
		t.Fatalf("refusal blamed a surface that is gone: %v", err)
	}
	if code := SessionBusyCode(err); code != "session_awaiting_approval" {
		t.Fatalf("SessionBusyCode = %q, want session_awaiting_approval", code)
	}
}

func TestCreateRunIgnoresARunWhoseOwnerIsGone(t *testing.T) {
	ctx := context.Background()
	a, b, _ := newTwoOwnerStores(t, "s1")
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	stale, err := a.CreateRun(ctx, "s1", "from a process that died")
	if err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, a.DB, "owner-a")
	if _, err := b.CreateRun(ctx, "s1", "after the crash"); err != nil {
		t.Fatalf("a run whose owner's lease lapsed must not block: %v", err)
	}
	// The dead run stays running until a reaper ends it.
	r, err := b.GetRun(ctx, stale.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != RunStatusRunning {
		t.Fatalf("stale run status = %q, want running until reaped", r.Status)
	}
}

// TestSessionBusyMatchesCreateRunWithoutCreating pins the query-only form of
// the busy rule: a surface that keeps a message without starting a run (a
// refused image turn) must hear exactly what CreateRun would tell it, and must
// not leave a run row behind just to find out.
func TestSessionBusyMatchesCreateRunWithoutCreating(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s1", "s2", "s3")
	for _, s := range []*RunStore{a, b} {
		stop, err := s.HoldOwnerLease(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}

	countRuns := func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM fb_runs`).Scan(&n); err != nil {
			t.Fatalf("count fb_runs: %v", err)
		}
		return n
	}
	if err := b.SessionBusy(ctx, "s1"); err != nil {
		t.Fatalf("a free session must report not busy, got %v", err)
	}

	// Another live surface is running the conversation.
	if _, err := a.CreateRun(ctx, "s2", "occupied by a"); err != nil {
		t.Fatal(err)
	}
	before := countRuns()
	if err := b.SessionBusy(ctx, "s2"); !errors.Is(err, ErrSessionRunningElsewhere) {
		t.Fatalf("SessionBusy = %v, want ErrSessionRunningElsewhere", err)
	}
	if after := countRuns(); after != before {
		t.Fatalf("fb_runs went from %d to %d rows: SessionBusy must not create one", before, after)
	}

	// This process parked its own run on an approval.
	parked, err := b.CreateRun(ctx, "s1", "parked by b")
	if err != nil {
		t.Fatal(err)
	}
	mustWaitAction(t, db, "s1", "act-busy")
	if err := b.SetWaitingAction(ctx, parked.ID, Wait{ActionID: "act-busy", ToolName: "shell", ToolInputJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SessionBusy(ctx, "s1"); !errors.Is(err, ErrSessionAwaitingApproval) {
		t.Fatalf("SessionBusy = %v, want ErrSessionAwaitingApproval", err)
	}

	// A running row whose owner's lease lapsed blocks nothing: the reaper is on
	// its way to end it.
	if _, err := a.CreateRun(ctx, "s3", "running under a lease that lapses"); err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")
	if err := b.SessionBusy(ctx, "s3"); err != nil {
		t.Fatalf("a run whose owner's lease lapsed must not report busy, got %v", err)
	}
}

func TestCreateRunIsAtomicAcrossStores(t *testing.T) {
	ctx := context.Background()
	const attempts = 50
	a, b, _ := newTwoOwnerStores(t, "race")
	for _, s := range []*RunStore{a, b} {
		stop, err := s.HoldOwnerLease(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
	}
	var mu sync.Mutex
	maxLive := 0
	countLive := func() int {
		var n int
		if err := a.DB.QueryRow(`SELECT COUNT(*) FROM fb_runs WHERE session_id='race' AND parent_run_id IS NULL AND status='running'`).Scan(&n); err != nil {
			// Runs on the worker goroutines: fail the test without the
			// goroutine-unsafe runtime.Goexit of t.Fatal.
			t.Errorf("count live runs: %v", err)
			return 0
		}
		return n
	}
	successes := map[string]int{}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for name, store := range map[string]*RunStore{"a": a, "b": b} {
		wg.Add(1)
		go func(name string, store *RunStore) {
			defer wg.Done()
			<-start
			for range attempts {
				r, err := store.CreateRun(ctx, "race", "concurrent turn")
				if err != nil {
					if !errors.Is(err, ErrSessionBusy) {
						t.Errorf("unexpected create error: %v", err)
					}
					// A tight retry can starve the holder's SetStatus out of
					// the sqlite write lock; yield so it can finish.
					time.Sleep(time.Millisecond)
					continue
				}
				mu.Lock()
				if n := countLive(); n > maxLive {
					maxLive = n
				}
				successes[name]++
				mu.Unlock()
				if err := store.SetStatus(ctx, r.ID, RunStatusDone); err != nil {
					t.Errorf("set done: %v", err)
				}
				// The fairness premise ("both owners must win sometimes")
				// needs the winner to leave a window for the other owner's
				// next CreateRun instead of re-taking the slot immediately.
				time.Sleep(time.Millisecond)
			}
		}(name, store)
	}
	close(start)
	wg.Wait()
	if maxLive != 1 {
		t.Fatalf("session held %d live primary runs at once, want 1", maxLive)
	}
	if successes["a"] == 0 || successes["b"] == 0 {
		t.Fatalf("both owners must win sometimes, got %v", successes)
	}
}

func TestReapAbandonedRunsEndsOnlyTheDead(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s-alive", "s-stale", "s-stopped", "s-fenced")
	// A third owner keeps the "alive" run's lease independent of owner-a's,
	// which the test ages on purpose.
	c := &RunStore{DB: db, Owner: "owner-c"}
	aliveStop, err := c.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer aliveStop()
	if _, err := c.CreateRun(ctx, "s-alive", "still driving"); err != nil {
		t.Fatal(err)
	}
	stale, err := a.CreateRun(ctx, "s-stale", "owner vanished")
	if err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")
	stoppedStop, err := b.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stopped, err := b.CreateRun(ctx, "s-stopped", "owner deregistered")
	if err != nil {
		t.Fatal(err)
	}
	stoppedStop()
	fenced, err := a.CreateRun(ctx, "s-fenced", "mid continuation")
	if err != nil {
		t.Fatal(err)
	}
	mustWaitAction(t, db, "s-fenced", "act-fence")
	if err := a.SetWaitingAction(ctx, fenced.ID, Wait{ActionID: "act-fence", ToolName: "shell", ToolInputJSON: "{}", ResumeOwner: "owner-a", ResumeClaimedAt: time.Now().UnixMilli(), ResumePhase: WaitResumePhaseExecutionStarted}); err != nil {
		t.Fatal(err)
	}
	// The continuation crossed its fence and the driver died: the run reads
	// running again while its wait row survives.
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_runs SET status='running' WHERE id=?`), fenced.ID); err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")

	reaped, err := b.ReapAbandonedRuns(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 2 {
		t.Fatalf("reaped %d runs, want exactly the stale and the deregistered one: %+v", len(reaped), reaped)
	}
	got := map[string]bool{}
	for _, r := range reaped {
		got[r.ID] = true
	}
	if !got[stale.ID] || !got[stopped.ID] || got[fenced.ID] {
		t.Fatalf("reaped the wrong runs: %+v", reaped)
	}
	for _, id := range []string{stale.ID, stopped.ID} {
		var status string
		var started, finished, worked int64
		if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status, started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE id=?`), id).
			Scan(&status, &started, &finished, &worked); err != nil {
			t.Fatal(err)
		}
		if status != string(RunStatusFailed) {
			t.Fatalf("reaped run %s status = %q, want failed", id, status)
		}
		if started <= 0 || finished < started || worked != finished-started {
			t.Fatalf("reaped run %s clock = started %d finished %d worked %d", id, started, finished, worked)
		}
	}
	for _, id := range []string{fenced.ID} {
		var status string
		if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status FROM fb_runs WHERE id=?`), id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != string(RunStatusRunning) {
			t.Fatalf("fenced run %s was reaped; the continuation recovery owns it", id)
		}
	}
	// The fenced run itself is untouched, but it no longer vouches for the
	// session either: its owner's lease lapsed, so a fresh turn may start
	// while the continuation recovery decides the fence's outcome.
	if live, err := b.SessionHasLiveRun(ctx, "s-fenced"); err != nil || live {
		t.Fatalf("fenced session with a lapsed owner must not read live: %v %v", live, err)
	}
	// The reap is a compare-and-swap: a second pass finds nothing.
	if again, err := b.ReapAbandonedRuns(ctx, time.Now()); err != nil || len(again) != 0 {
		t.Fatalf("second reap = %+v, %v; want nothing", again, err)
	}
}

// TestReapAbandonedRunsTakesARunWhoseClockWasStampedBeforeTheStatus pins
// the crash window between StampRunTiming and the terminal status write: a
// running row whose clock a surface already stamped is reaped like any
// other dead one, keeping the clock it measured, while an unstamped row
// keeps the lease-fallback clock exactly as before. Both endings flow out
// the one branch the reaper's event publication reads.
func TestReapAbandonedRunsTakesARunWhoseClockWasStampedBeforeTheStatus(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s-stamped", "s-unstamped")
	stamped, err := a.CreateRun(ctx, "s-stamped", "clock stamped, then the process died")
	if err != nil {
		t.Fatal(err)
	}
	unstamped, err := a.CreateRun(ctx, "s-unstamped", "no clock at all")
	if err != nil {
		t.Fatal(err)
	}
	// The stamp is written when the run ends; the process died between it
	// and the status write, so the row sits there running and timed.
	startedAt := time.Now().Add(-2 * time.Minute).Round(time.Millisecond)
	finishedAt := time.Now().Add(-1 * time.Minute).Round(time.Millisecond)
	if err := NewSessionStore(db, "main").StampRunTiming(ctx, stamped.ID, RunTiming{
		StartedAt: startedAt, FinishedAt: finishedAt, Worked: time.Minute,
	}); err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")

	reaped, err := b.ReapAbandonedRuns(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	reapedIDs := map[string]bool{}
	for _, r := range reaped {
		reapedIDs[r.ID] = true
	}
	if !reapedIDs[stamped.ID] || !reapedIDs[unstamped.ID] {
		t.Fatalf("reaped = %+v, want both the stamped and the unstamped run", reaped)
	}

	var status string
	var started, finished, worked int64
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status, started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE id=?`), stamped.ID).
		Scan(&status, &started, &finished, &worked); err != nil {
		t.Fatal(err)
	}
	if status != string(RunStatusFailed) {
		t.Fatalf("stamped run status = %q, want failed", status)
	}
	if started != startedAt.UnixMilli() || finished != finishedAt.UnixMilli() || worked != int64(time.Minute/time.Millisecond) {
		t.Fatalf("stamped run clock = started %d finished %d worked %d, want the surface's own %d %d %d",
			started, finished, worked, startedAt.UnixMilli(), finishedAt.UnixMilli(), int64(time.Minute/time.Millisecond))
	}

	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status, started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE id=?`), unstamped.ID).
		Scan(&status, &started, &finished, &worked); err != nil {
		t.Fatal(err)
	}
	if status != string(RunStatusFailed) {
		t.Fatalf("unstamped run status = %q, want failed", status)
	}
	if started != unstamped.CreatedAt*1000 || finished < started || worked != finished-started {
		t.Fatalf("unstamped run clock = started %d finished %d worked %d, want the lease fallback from created_at %d",
			started, finished, worked, unstamped.CreatedAt*1000)
	}

	// The ending the reaper publishes for the reaped run reads back through
	// the same listing a fire's settlement reads.
	if _, err := b.AppendSessionEvent(ctx, SessionEvent{
		ID: "evt-reap-stamped", RunID: stamped.ID, SessionID: "s-stamped",
		Type: event.RunEventTurnError,
		Payload: event.EncodePayload(event.TurnErrorPayload{
			Error: "stopped", Message: "stopped", Detail: &event.TurnErrorDetail{Code: "run_abandoned"},
		}),
	}); err != nil {
		t.Fatal(err)
	}
	evts, err := b.ListRunEventsOfTypes(ctx, stamped.ID, event.RunEventTurnError, event.RunEventTurnCancelled)
	if err != nil {
		t.Fatal(err)
	}
	if len(evts) != 1 {
		t.Fatalf("ending events of the reaped run = %d, want the one published ending", len(evts))
	}
}

// TestReapedRunEndsWhenItStoppedNotWhenItWasReaped pins which clock a reap
// stamps on a run nobody is watching any more: the row's own last write — the
// last moment its process was known to be alive — never the moment the reap
// happened to notice. A run left behind by a process that exited cleanly has
// no lease row left to fall back to, so its updated_at is the only clock there
// is, and the run's worked time is measured from it. The statement is the same
// on every engine and must mean the same thing on every engine (plan 233).
func TestReapedRunEndsWhenItStoppedNotWhenItWasReaped(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s-exited")
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	run, err := a.CreateRun(ctx, "s-exited", "the process exited cleanly, leaving the row behind")
	if err != nil {
		t.Fatal(err)
	}
	// A clean exit deregisters its lease on the way out, and the run it was
	// driving is left behind still reading running. Its last write is an hour
	// ago; the reap runs now.
	stop()
	var leases int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), "owner-a").Scan(&leases); err != nil {
		t.Fatal(err)
	}
	if leases != 0 {
		t.Fatalf("the exited process left %d lease rows behind; the clock this test pins is the fallback one", leases)
	}
	stopped := time.Now().Add(-time.Hour).Truncate(time.Second)
	started := stopped.Add(-2 * time.Minute)
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_runs SET created_at=?, updated_at=? WHERE id=?`),
		started.Unix(), stopped.Unix(), run.ID); err != nil {
		t.Fatal(err)
	}

	reaped, err := b.ReapAbandonedRuns(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// A reap whose compare-and-swap matches no row skips it silently
	// (RowsAffected()==0), so an empty result is a no-op passing as a reap.
	if len(reaped) != 1 || reaped[0].ID != run.ID {
		t.Fatalf("reaped = %+v, want exactly the abandoned run: the update matched no row", reaped)
	}
	var status string
	var startedMs, finishedMs, workedMs int64
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status, started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE id=?`), run.ID).
		Scan(&status, &startedMs, &finishedMs, &workedMs); err != nil {
		t.Fatal(err)
	}
	if status != string(RunStatusFailed) {
		t.Fatalf("reaped run status = %q, want failed", status)
	}
	if finishedMs != reaped[0].FinishedAtMs {
		t.Fatalf("reaper reported the run ending at %d, the row says %d", reaped[0].FinishedAtMs, finishedMs)
	}
	if want := stopped.UnixMilli(); finishedMs < want-5000 || finishedMs > want+5000 {
		t.Fatalf("reaped run ended at %d, want its last write %d: %d ms of reap latency stamped as the run's own end",
			finishedMs, want, finishedMs-want)
	}
	if startedMs != started.UnixMilli() {
		t.Fatalf("reaped run started at %d, want its created_at %d", startedMs, started.UnixMilli())
	}
	if want := stopped.Sub(started).Milliseconds(); workedMs < want-5000 || workedMs > want+5000 {
		t.Fatalf("reaped run worked %d ms, want the %d ms it ran: the reap's own clock inflated it", workedMs, want)
	}
}

// TestReapAbandonedRunsCleansLapsedLeaseRows pins the reap's second duty:
// a lease that reads as dead is removed for real, so the table collects no
// one row per process that ever crashed mid-run. A fresh lease — the
// reaper's own — stays, and a voluntarily deregistered lease stays gone.
func TestReapAbandonedRunsCleansLapsedLeaseRows(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s-lease")

	// Voluntary deregistration keeps removing its row on the spot.
	ghost := &RunStore{DB: db, Owner: "owner-ghost"}
	stopGhost, err := ghost.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stopGhost()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fb_run_owners WHERE owner='owner-ghost'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("a voluntarily deregistered lease left its row behind")
	}

	// A lapsed lease no run points at any more: the leftover this reaping is
	// for. Written without a renewal loop so it stays lapsed.
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_run_owners(owner, heartbeat_at_ms) VALUES('owner-lapsed', ?)`),
		time.Now().UnixMilli()-RunOwnerLease.Milliseconds()-5000); err != nil {
		t.Fatal(err)
	}
	run, err := a.CreateRun(ctx, "s-lease", "died mid-run")
	if err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")
	stopFresh, err := b.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stopFresh()

	reaped, err := b.ReapAbandonedRuns(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 1 || reaped[0].ID != run.ID {
		t.Fatalf("reaped = %+v, want exactly the lapsed owner's run", reaped)
	}
	for owner, want := range map[string]int{"owner-a": 0, "owner-lapsed": 0, "owner-b": 1} {
		if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), owner).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Fatalf("lease rows of %s = %d, want %d", owner, n, want)
		}
	}
}

func TestRunStatusEndsOnce(t *testing.T) {
	ctx := context.Background()
	a, b, _ := newTwoOwnerStores(t, "s1")
	done, err := a.CreateRun(ctx, "s1", "finished")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetStatus(ctx, done.ID, RunStatusDone); err != nil {
		t.Fatal(err)
	}
	if err := a.SetStatus(ctx, done.ID, RunStatusRunning); err != nil {
		t.Fatal(err)
	}
	if err := a.SetStatus(ctx, done.ID, RunStatusFailed); err != nil {
		t.Fatal(err)
	}
	if r, _ := a.GetRun(ctx, done.ID); r.Status != RunStatusDone {
		t.Fatalf("done run moved to %q", r.Status)
	}
	failed, err := a.CreateRun(ctx, "s1", "failed turn")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.SetStatus(ctx, failed.ID, RunStatusFailed); err != nil {
		t.Fatal(err)
	}
	if err := a.SetStatus(ctx, failed.ID, RunStatusDone); err != nil {
		t.Fatal(err)
	}
	if r, _ := a.GetRun(ctx, failed.ID); r.Status != RunStatusFailed {
		t.Fatalf("failed run moved to %q", r.Status)
	}
	parked, err := a.CreateRun(ctx, "s1", "parked turn")
	if err != nil {
		t.Fatal(err)
	}
	mustWaitAction(t, a.DB, "s1", "act-once")
	if err := a.SetWaitingAction(ctx, parked.ID, Wait{ActionID: "act-once", ToolName: "shell", ToolInputJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetStatus(ctx, parked.ID, RunStatusRunning); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := a.DB.QueryRow(dbx.Rebind(dbx.DialectOf(a.DB), `SELECT owner FROM fb_runs WHERE id=?`), parked.ID).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != "owner-b" {
		t.Fatalf("resumed run owner = %q, want the resumer's", owner)
	}
}

func TestOwnerLeaseRegistersAndLeaves(t *testing.T) {
	ctx := context.Background()
	a, _, db := newTwoOwnerStores(t)
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), "owner-a").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("owner rows after HoldOwnerLease = %d, want 1", n)
	}
	stop()
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), "owner-a").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("owner rows after stop = %d, want 0", n)
	}
	stop() // idempotent
	bare := &RunStore{DB: db}
	if _, err := bare.HoldOwnerLease(ctx); err == nil {
		t.Fatal("a store without an owner must refuse to hold a lease")
	}
}

// TestRegisterReplicaRecordsTheReplicaColumns pins the registration a
// multi-replica deployment reads (plan 213 §3.1): what this process is, which
// machine it runs on, and — for a gateway — where the other replicas reach it.
// The heartbeat renewal writes only the clock, so the registration has to
// survive it, and a store without an owner refuses.
func TestRegisterReplicaRecordsTheReplicaColumns(t *testing.T) {
	ctx := context.Background()
	a, _, db := newTwoOwnerStores(t)
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := a.RegisterReplica(ctx, RunOwnerKindGateway, "http://10.0.3.17:8787", "node-a"); err != nil {
		t.Fatal(err)
	}
	read := func() (string, string, string) {
		t.Helper()
		var kind, host, addr string
		if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db),
			`SELECT kind, host, internal_addr FROM fb_run_owners WHERE owner=?`), "owner-a").Scan(&kind, &host, &addr); err != nil {
			t.Fatal(err)
		}
		return kind, host, addr
	}
	if kind, host, addr := read(); kind != RunOwnerKindGateway || host != "node-a" || addr != "http://10.0.3.17:8787" {
		t.Fatalf("registered replica = %q/%q/%q, want gateway/node-a/http://10.0.3.17:8787", kind, host, addr)
	}
	// Renewing the lease is what a live replica does every few seconds; it must
	// not disturb what the replica said about itself.
	ageOwnerLease(t, db, "owner-a")
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_run_owners SET heartbeat_at_ms=? WHERE owner=?`),
		time.Now().UnixMilli(), "owner-a"); err != nil {
		t.Fatal(err)
	}
	if kind, host, addr := read(); kind != RunOwnerKindGateway || host != "node-a" || addr != "http://10.0.3.17:8787" {
		t.Fatalf("replica after a renewal = %q/%q/%q, want the registration unchanged", kind, host, addr)
	}

	bare := &RunStore{DB: db}
	if err := bare.RegisterReplica(ctx, RunOwnerKindGateway, "", ""); err == nil {
		t.Fatal("a store without an owner must refuse to register a replica")
	}
}

// TestCheckSQLiteSingleHost pins the refusal behind owner ruling 2026-11-03
// (plan 213 §3.5): a gateway does not share a SQLite state database with a
// gateway on another host, because SQLite on shared storage is not safe for
// two writers. A gateway on the same host — the ordinary single-machine
// terminal-plus-gateway setup — is allowed, a terminal on another host is
// allowed, and a replica whose heartbeat has lapsed is allowed because it is
// no longer driving anything.
func TestCheckSQLiteSingleHost(t *testing.T) {
	ctx := context.Background()
	a, _, db := newTwoOwnerStores(t)
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := a.RegisterReplica(ctx, RunOwnerKindGateway, "http://10.0.3.17:8787", "node-a"); err != nil {
		t.Fatal(err)
	}
	seed := func(owner, host, kind string, heartbeatAgo time.Duration) {
		t.Helper()
		_, err := db.Exec(dbx.Rebind(dbx.DialectOf(db),
			`INSERT INTO fb_run_owners(owner, heartbeat_at_ms, internal_addr, host, kind) VALUES(?,?,?,?,?)`),
			owner, time.Now().UnixMilli()-heartbeatAgo.Milliseconds(), "http://10.0.3.99:8787", host, kind)
		if err != nil {
			t.Fatal(err)
		}
	}

	// This process's own row, and a replica that names no host, are not
	// another machine.
	if err := a.CheckSQLiteSingleHost(ctx, "node-a"); err != nil {
		t.Fatalf("the same host must be allowed: %v", err)
	}
	seed("webchat-anonymous", "", RunOwnerKindGateway, 0)
	if err := a.CheckSQLiteSingleHost(ctx, "node-a"); err != nil {
		t.Fatalf("a replica that names no host must be allowed: %v", err)
	}
	// A terminal on another host shares SQLite with its own machine's gateway
	// and drives no runs of its own here, so it is not a second writer.
	seed("tui-elsewhere", "node-b", RunOwnerKindTerminal, 0)
	if err := a.CheckSQLiteSingleHost(ctx, "node-a"); err != nil {
		t.Fatalf("a terminal on another host must be allowed: %v", err)
	}
	// A lapsed gateway is already being reaped, not a live second writer.
	seed("webchat-stale", "node-b", RunOwnerKindGateway, RunOwnerLease+time.Minute)
	if err := a.CheckSQLiteSingleHost(ctx, "node-a"); err != nil {
		t.Fatalf("a lapsed gateway must be allowed: %v", err)
	}

	if dbx.DialectOf(db) != dbx.SQLite {
		t.Skip("the servers are the supported multi-replica engines; the refusal is SQLite's alone")
	}
	seed("webchat-live", "node-b", RunOwnerKindGateway, 0)
	err = a.CheckSQLiteSingleHost(ctx, "node-a")
	if !errors.Is(err, ErrSQLiteMultiHost) {
		t.Fatalf("a live gateway on another host = %v, want ErrSQLiteMultiHost", err)
	}
}

// TestFirstPrimaryRunIDReturnsTheEarliestPrimaryRun pins the read settling a
// fire rests on: the first primary run of a fire's session is the fire's run,
// however many runs the conversation later holds and however many subagent
// runs branched off it.
func TestFirstPrimaryRunIDReturnsTheEarliestPrimaryRun(t *testing.T) {
	ctx := context.Background()
	rt, _, _ := newTwoOwnerStores(t, "s-fire")
	stop, err := rt.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	first, err := rt.CreateRun(ctx, "s-fire", "the fire's prompt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.CreateSubagentRun(ctx, first.ID, "s-fire", "a child's task"); err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	if err := rt.SetStatus(ctx, first.ID, RunStatusDone); err != nil {
		t.Fatal(err)
	}
	second, err := rt.CreateRun(ctx, "s-fire", "the person keeps chatting")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("the second run must be a different run")
	}

	got, err := rt.FirstPrimaryRunID(ctx, "s-fire")
	if err != nil {
		t.Fatal(err)
	}
	if got != first.ID {
		t.Fatalf("first primary run = %q, want the fire's run %q", got, first.ID)
	}
	if got, err := rt.FirstPrimaryRunID(ctx, "s-no-runs"); err != nil || got != "" {
		t.Fatalf("a session with no primary run = %q (%v), want empty", got, err)
	}
}

// TestReapAbandonedRunsLeavesTheReapersOwnRuns pins the sleeping-laptop case:
// the process doing the reap is alive by definition, so a run it owns is not
// abandoned even when its own heartbeat lapsed (the renewal ticker stalls while
// the machine sleeps and the reap can tick first on waking). A process that
// really died is still reaped by another one.
func TestReapAbandonedRunsLeavesTheReapersOwnRuns(t *testing.T) {
	ctx := context.Background()
	a, b, db := newTwoOwnerStores(t, "s-own")
	stop, err := a.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	run, err := a.CreateRun(ctx, "s-own", "slept through the lease")
	if err != nil {
		t.Fatal(err)
	}
	ageOwnerLease(t, db, "owner-a")

	if reaped, err := a.ReapAbandonedRuns(ctx, time.Now()); err != nil || len(reaped) != 0 {
		t.Fatalf("a process reaped its own live run: %+v, %v", reaped, err)
	}
	var status string
	if err := db.QueryRow(dbx.Rebind(dbx.DialectOf(db), `SELECT status FROM fb_runs WHERE id=?`), run.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != string(RunStatusRunning) {
		t.Fatalf("own run status = %q, want running", status)
	}
	if reaped, err := b.ReapAbandonedRuns(ctx, time.Now()); err != nil || len(reaped) != 1 || reaped[0].ID != run.ID {
		t.Fatalf("another process must still reap the lapsed owner's run: %+v, %v", reaped, err)
	}
}

// --- Plan 127: the in-place approval wait row's snapshot refresh -------------

// SetWaitSessionSnapshot replaces only the snapshot of the wait it names: the
// row keeps its lease fields, and a missing wait reports no continuation.
func TestSetWaitSessionSnapshotReplacesOnlyTheSnapshot(t *testing.T) {
	ctx := context.Background()
	rt, runID := newLeaseTestStore(t)
	seedWait(t, rt, "s", runID, Wait{ActionID: "act-snap", ToolName: "shell", ToolInputJSON: "{}"})
	if err := rt.MarkWaitResumeOwner(ctx, runID, "act-snap", "owner-live"); err != nil {
		t.Fatalf("mark owner: %v", err)
	}

	fresh := []llm.Message{
		llm.UserMessage(llm.Text("hello")),
		llm.AssistantMessage(nil, llm.ToolCall{ID: "c1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: "{}"}}),
	}
	if err := rt.SetWaitSessionSnapshot(ctx, runID, "act-snap", fresh); err != nil {
		t.Fatalf("SetWaitSessionSnapshot: %v", err)
	}
	w, err := rt.GetWaitForRun(ctx, runID)
	if err != nil || w == nil {
		t.Fatalf("GetWaitForRun: %v, %v", w, err)
	}
	if len(w.SessionSnapshot) != len(fresh) {
		t.Fatalf("snapshot messages = %d, want %d", len(w.SessionSnapshot), len(fresh))
	}
	if got := w.SessionSnapshot[0].TextContent(); got != "hello" {
		t.Fatalf("snapshot[0] text = %q, want the replaced snapshot", got)
	}
	if w.ResumeOwner != "owner-live" {
		t.Fatalf("resume owner = %q, want the untouched lease", w.ResumeOwner)
	}

	if err := rt.SetWaitSessionSnapshot(ctx, runID, "act-other", fresh); !errors.Is(err, ErrNoWaitContinuation) {
		t.Fatalf("unknown action err = %v, want ErrNoWaitContinuation", err)
	}
}

// TestLivePrimaryInputTruncatesAndTracksLiveness pins the peer record's task
// line (plan 195 §3.3): the input of the session's live primary run, cut at
// 120 runes, still named while the run waits on an approval, and empty again
// once the run has ended.
func TestLivePrimaryInputTruncatesAndTracksLiveness(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	ensureSessionsForRuns(t, db, "s")
	rt := &RunStore{DB: db}

	if got, err := rt.LivePrimaryInput(ctx, "s"); err != nil || got != "" {
		t.Fatalf("idle session: LivePrimaryInput = %q, %v; want empty", got, err)
	}

	run, err := rt.CreateRun(ctx, "s", strings.Repeat("字", 200))
	if err != nil {
		t.Fatal(err)
	}
	got, err := rt.LivePrimaryInput(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	if runeCount := len([]rune(got)); runeCount != 120 {
		t.Fatalf("LivePrimaryInput holds %d runes, want the cut at 120", runeCount)
	}

	seedWait(t, rt, "s", run.ID, Wait{ActionID: "act-live", ToolName: "shell", ToolInputJSON: "{}"})
	if got, err := rt.LivePrimaryInput(ctx, "s"); err != nil || len([]rune(got)) != 120 {
		t.Fatalf("waiting run: LivePrimaryInput = %d runes, %v; want the live input", len([]rune(got)), err)
	}

	if err := rt.SetStatus(ctx, run.ID, RunStatusDone); err != nil {
		t.Fatal(err)
	}
	if got, err := rt.LivePrimaryInput(ctx, "s"); err != nil || got != "" {
		t.Fatalf("ended run: LivePrimaryInput = %q, %v; want empty", got, err)
	}
}

// TestRecoveryScanRunsOnEveryDialect pins the recovery scans against the three
// engines. It goes through OpenStateForTest so PostgreSQL and MySQL run it too:
// the scan orders by a column the wait row does not select, and PostgreSQL
// refuses that under SELECT DISTINCT (SQLSTATE 42P10) — a shape only the matrix
// can catch, because every other caller of this scan opens SQLite directly.
func TestRecoveryScanRunsOnEveryDialect(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureSessionsForRuns(t, db, "conversation")
	runs := &RunStore{DB: db}
	actions := &ActionService{DB: db}

	run, err := runs.CreateRun(ctx, "conversation", "task")
	if err != nil {
		t.Fatal(err)
	}
	action, err := actions.CreatePending(ctx, "conversation", "shell", map[string]any{"session_id": "conversation"})
	if err != nil {
		t.Fatal(err)
	}
	if err := runs.SetWaitingAction(ctx, run.ID, Wait{
		RunID: run.ID, ActionID: action.ID, ToolName: "shell", ToolInputJSON: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := actions.Approve(ctx, action.ID, "approved"); err != nil {
		t.Fatal(err)
	}

	// Both scans must answer on every engine: the session-scoped one (the CTE
	// form) and the whole-server one (no CTE).
	for _, sessionID := range []string{"", "conversation"} {
		resolved, err := runs.ListResolvedWaitActionIDs(ctx, sessionID, 0)
		if err != nil {
			t.Fatalf("ListResolvedWaitActionIDs(%q): %v", sessionID, err)
		}
		if len(resolved) != 1 || resolved[0] != action.ID {
			t.Fatalf("ListResolvedWaitActionIDs(%q) = %v, want [%s]", sessionID, resolved, action.ID)
		}
		if _, err := runs.ListUncertainResolvedWaits(ctx, sessionID, 0); err != nil {
			t.Fatalf("ListUncertainResolvedWaits(%q): %v", sessionID, err)
		}
	}
}

func TestCheckSQLiteSingleHostSingleProcessSemantics(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "sp-guard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	selfHost := "host-local"
	// Self process store (holds its own lease row).
	self := &RunStore{DB: db, Owner: "self-owner"}
	stopSelf, err := self.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stopSelf()

	// 1. single_process=true with ONLY self live row -> passes (no false positive on self).
	if err := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: true}).CheckSQLiteSingleHost(ctx, selfHost); err != nil {
		t.Fatalf("self row triggered single_process guard: %v", err)
	}

	// Add another live gateway owner on the SAME host.
	peer := &RunStore{DB: db, Owner: "peer-gw"}
	stopPeer, err := peer.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stopPeer()
	if err := peer.RegisterReplica(ctx, RunOwnerKindGateway, "http://127.0.0.1:16061", selfHost); err != nil {
		t.Fatal(err)
	}

	// single_process=false baseline: same-host second gateway is ALLOWED (nil error).
	if err := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: false}).CheckSQLiteSingleHost(ctx, selfHost); err != nil {
		t.Fatalf("single_process=false baseline changed (rejected same-host owner): %v", err)
	}

	// single_process=true: same-host other live gateway owner REJECTED.
	errSP := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: true}).CheckSQLiteSingleHost(ctx, selfHost)
	if errSP == nil || !errors.Is(errSP, ErrSQLiteMultiHost) || !strings.Contains(errSP.Error(), "single_process") {
		t.Fatalf("same-host other owner not refused under single_process: %v", errSP)
	}

	// Stop peer gateway so only a TERMINAL-kind other owner remains.
	stopPeer()

	term := &RunStore{DB: db, Owner: "term-owner"}
	stopTerm, err := term.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stopTerm()
	if err := term.RegisterReplica(ctx, RunOwnerKindTerminal, "", selfHost); err != nil {
		t.Fatal(err)
	}
	// single_process=false ignores terminal rows on same host (baseline).
	if err := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: false}).CheckSQLiteSingleHost(ctx, selfHost); err != nil {
		t.Fatalf("single_process=false rejected terminal on same host: %v", err)
	}
	// single_process=true refuses terminal kind too ("含同主机、含终端 kind").
	errTerm := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: true}).CheckSQLiteSingleHost(ctx, selfHost)
	if errTerm == nil || !errors.Is(errTerm, ErrSQLiteMultiHost) {
		t.Fatalf("single_process=true did not refuse terminal owner: %v", errTerm)
	}

	// Baseline false still refuses DIFFERENT host gateway (unchanged baseline behavior).
	otherHost := &RunStore{DB: db, Owner: "other-host-gw"}
	stopOther, err := otherHost.HoldOwnerLease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stopOther()
	// Update other-host row heartbeat fresh (already fresh from HoldOwnerLease).
	if err := otherHost.RegisterReplica(ctx, RunOwnerKindGateway, "http://10.0.0.9:6060", "other-host"); err != nil {
		t.Fatal(err)
	}
	if err := (&RunStore{DB: db, Owner: "self-owner", SingleProcess: false}).CheckSQLiteSingleHost(ctx, selfHost); err == nil || !errors.Is(err, ErrSQLiteMultiHost) {
		t.Fatalf("baseline other-host guard broken: %v", err)
	}
}
