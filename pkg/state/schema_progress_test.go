// Tests for the schema migration observation plan 566 adds: the events a
// writable open reports, the typed error after an upgrade began, and the
// sliced SQLite write-lock wait a Ctrl+C can cancel.
package state

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// v2FixtureForTest shapes a current-schema file like a v2 binary left it: the
// v3 columns and gaps table gone, stamped at 2, with rows the old binary
// could have written. It returns with the file closed.
func v2FixtureForTest(t *testing.T, path string) {
	t.Helper()
	ctx := context.Background()
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewSessionStore(db, "main").Ensure(ctx, "s-progress", "s-progress"); err != nil {
		t.Fatal(err)
	}
	dropV3ColumnsForTest(t, db)
	if _, err := db.Exec(`INSERT INTO fb_file_changes(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, created_at_ms) VALUES('s-progress','r','',1,'/repo/a.txt',1,'/snap','abc',0,123)`); err != nil {
		t.Fatal(err)
	}
	stampSchemaVersion(t, path, 2)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// v2FixtureWithFreePagesForTest is v2FixtureForTest plus a dropped table that
// leaves real free pages behind, so the post-commit VACUUM step runs.
func v2FixtureWithFreePagesForTest(t *testing.T, path string) {
	t.Helper()
	v2FixtureForTest(t, path)
	db, err := sql.Open(sqliteDriverName(), sqliteDataSourceForStateFile(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE _progress_free_pages (b BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO _progress_free_pages VALUES (zeroblob(1048576))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE _progress_free_pages`); err != nil {
		t.Fatal(err)
	}
}

// assertProgressSequence checks the event list a migration reported: the
// checking through committed prefix in order, then an optional compacting
// step (free pages are a property of the file, not of the contract) before
// ready.
func assertProgressSequence(t *testing.T, events []SchemaMigrationEvent) {
	t.Helper()
	phases := make([]SchemaMigrationPhase, 0, len(events))
	for _, ev := range events {
		phases = append(phases, ev.Phase)
	}
	want := []SchemaMigrationPhase{
		SchemaPhaseChecking, SchemaPhaseUpgrading, SchemaPhaseVerifying, SchemaPhaseCommitted,
	}
	if len(phases) < len(want) || len(phases) > len(want)+2 {
		t.Fatalf("event phases = %v, want %v [+compacting] + ready", phases, want)
	}
	for i, phase := range want {
		if phases[i] != phase {
			t.Fatalf("event phases = %v, want %v at position %d", phases, phase, i)
		}
	}
	tail := phases[len(want):]
	switch {
	case len(tail) == 1 && tail[0] == SchemaPhaseReady:
	case len(tail) == 2 && tail[0] == SchemaPhaseCompacting && tail[1] == SchemaPhaseReady:
	default:
		t.Fatalf("event phases = %v, want committed to be followed by [compacting] ready", phases)
	}
}

// TestSchemaMigrationProgressSQLite reports the v2→v3 upgrade's stages in
// order, with the versions and step counts the startup screen copies.
func TestSchemaMigrationProgressSQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	v2FixtureForTest(t, path)

	var events []SchemaMigrationEvent
	db, err := Open(ctx, path, &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		events = append(events, ev)
	}})
	if err != nil {
		t.Fatalf("open at v2: %v", err)
	}
	defer db.Close()

	assertProgressSequence(t, events)
	checking, upgrading, verifying := events[0], events[1], events[2]
	if checking.Dialect != "sqlite" || checking.ToVersion != stateSchemaVersion {
		t.Fatalf("checking event = %+v, want sqlite dialect and ToVersion %d", checking, stateSchemaVersion)
	}
	if upgrading.FromVersion != 2 || upgrading.ToVersion != stateSchemaVersion ||
		upgrading.Step != 1 || upgrading.Steps != 1 || upgrading.StepVersion != stateSchemaVersion || upgrading.Committed {
		t.Fatalf("upgrading event = %+v, want v2→v3 step 1 of 1 uncommitted", upgrading)
	}
	if verifying.Phase != SchemaPhaseVerifying {
		t.Fatalf("third event = %+v, want verifying", verifying)
	}
	var committed SchemaMigrationEvent
	for _, ev := range events {
		if ev.Phase == SchemaPhaseCommitted {
			committed = ev
		}
	}
	if !committed.Committed {
		t.Fatalf("committed event = %+v, want Committed true", committed)
	}
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, db)
}

// TestSchemaMigrationProgressSQLiteFreePages reports the compaction phase
// when the migrated file carries free pages: committed comes first, so the
// screen can say the upgrade is already saved while VACUUM runs.
func TestSchemaMigrationProgressSQLiteFreePages(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	v2FixtureWithFreePagesForTest(t, path)

	var events []SchemaMigrationEvent
	db, err := Open(ctx, path, &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		events = append(events, ev)
	}})
	if err != nil {
		t.Fatalf("open at v2: %v", err)
	}
	defer db.Close()

	assertProgressSequence(t, events)
	committedAt, compactingAt := -1, -1
	for i, ev := range events {
		switch ev.Phase {
		case SchemaPhaseCommitted:
			committedAt = i
		case SchemaPhaseCompacting:
			compactingAt = i
		}
	}
	if committedAt < 0 || compactingAt < 0 || compactingAt < committedAt {
		t.Fatalf("events = %+v, want committed before compacting", events)
	}
	if !events[compactingAt].Committed {
		t.Fatalf("compacting event = %+v, want Committed true", events[compactingAt])
	}
}

// TestSchemaMigrationProgressCancelRollback cancels from the observer once an
// upgrade step is reported: the open fails with context.Canceled wrapped in
// the typed migration error carrying the failed step, no committed event is
// reported, and the transaction rolled the file back to v2.
func TestSchemaMigrationProgressCancelRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	v2FixtureForTest(t, path)

	cancel := func() {}
	var events []SchemaMigrationEvent
	opts := &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		events = append(events, ev)
		if ev.Phase == SchemaPhaseUpgrading {
			cancel()
		}
	}}
	cctx, ccancel := context.WithCancel(ctx)
	cancel = ccancel
	defer ccancel()

	_, err := Open(cctx, path, opts)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("open error = %v, want context.Canceled in the chain", err)
	}
	var migErr *SchemaMigrationError
	if !errors.As(err, &migErr) {
		t.Fatalf("open error = %v, want *SchemaMigrationError in the chain", err)
	}
	// The canceled context is honored at the first operation that observes
	// it. go-sqlite3's exec path races the interrupt (sqlite3.go: "still racy
	// and can be no-op"), so the fast ALTER TABLE steps of the upgrade
	// complete and the failure lands at the next rows-returning query — the
	// foreign-key check — whose driver path checks ctx.Err() directly. The
	// carried event is therefore the failed step (upgrading) when an apply
	// statement loses that race and verifying when they all win; both say an
	// upgrade was in flight and not committed, which is what the failure copy
	// may report.
	if migErr.Event.Phase != SchemaPhaseUpgrading && migErr.Event.Phase != SchemaPhaseVerifying {
		t.Fatalf("carried event = %+v, want the in-flight upgrade step the failure landed on", migErr.Event)
	}
	if migErr.Event.FromVersion != 2 || migErr.Event.StepVersion != stateSchemaVersion || migErr.Event.Committed {
		t.Fatalf("carried event = %+v, want the uncommitted v2→v3 step", migErr.Event)
	}
	for _, ev := range events {
		if ev.Phase == SchemaPhaseCommitted {
			t.Fatalf("a committed event was reported before the rollback: %+v", ev)
		}
	}

	raw, err := sql.Open(sqliteDriverName(), sqliteDataSourceForStateFile(path))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	var version int
	if err := raw.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("user_version after canceled migration = %d, want 2 (the rollback must hold)", version)
	}
}

// TestSchemaMigrationProgressLockWaitCancel proves the 250ms sliced write-lock
// wait: with another connection holding BEGIN IMMEDIATE, a canceled open
// returns within seconds instead of waiting out the 10-minute budget.
func TestSchemaMigrationProgressLockWaitCancel(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// A second connection holds the write lock for the whole attempt.
	locker, err := sql.Open(sqliteDriverName(), sqliteDataSourceForStateFile(path))
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	if _, err := locker.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("hold the write lock: %v", err)
	}
	defer locker.Exec(`ROLLBACK`)

	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	checked := false
	opts := &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		if ev.Phase == SchemaPhaseChecking && !checked {
			checked = true
			// Cancel while the first BEGIN IMMEDIATE attempt is inside its
			// 250ms busy wait, not before it starts.
			time.AfterFunc(300*time.Millisecond, cancel)
		}
	}}

	done := make(chan error, 1)
	go func() {
		opened, openErr := Open(cctx, path, opts)
		if opened != nil {
			_ = opened.Close()
		}
		done <- openErr
	}()
	var openErr error
	select {
	case openErr = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Open did not return within 5s: the lock wait is not sliced")
	}
	if !errors.Is(openErr, context.Canceled) {
		t.Fatalf("open error = %v, want context.Canceled", openErr)
	}
	if !checked {
		t.Fatal("the checking event was never reported")
	}

	var version int
	if err := locker.QueryRowContext(context.Background(), `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != stateSchemaVersion {
		t.Fatalf("user_version after canceled wait = %d, want %d", version, stateSchemaVersion)
	}
}

// TestSchemaMigrationProgressCommitted pins the ordering the failure copy
// depends on: the committed event is reported before the post-commit
// freelist/VACUUM work, with Committed true.
func TestSchemaMigrationProgressCommitted(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	v2FixtureForTest(t, path)

	var events []SchemaMigrationEvent
	db, err := Open(ctx, path, &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		events = append(events, ev)
	}})
	if err != nil {
		t.Fatalf("open at v2: %v", err)
	}
	defer db.Close()

	committedAt, readyAt := -1, -1
	for i, ev := range events {
		switch ev.Phase {
		case SchemaPhaseCommitted:
			if ev.Committed {
				committedAt = i
			}
		case SchemaPhaseReady:
			readyAt = i
		}
	}
	if committedAt < 0 {
		t.Fatalf("no committed event with Committed true in %+v", events)
	}
	if readyAt < 0 || readyAt < committedAt {
		t.Fatalf("events = %+v, want committed before ready", events)
	}
}

// TestSchemaMigrationProgressFresh reports a first-time database as creation,
// never as an upgrade, so no surface calls first-time setup an upgrade.
func TestSchemaMigrationProgressFresh(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")

	var events []SchemaMigrationEvent
	db, err := Open(ctx, path, &OpenOptions{OnSchemaMigration: func(ev SchemaMigrationEvent) {
		events = append(events, ev)
	}})
	if err != nil {
		t.Fatalf("fresh open: %v", err)
	}
	defer db.Close()

	phases := make([]SchemaMigrationPhase, 0, len(events))
	for _, ev := range events {
		phases = append(phases, ev.Phase)
		if ev.Phase == SchemaPhaseUpgrading {
			t.Fatalf("a fresh database reported an upgrade event: %+v", ev)
		}
	}
	want := []SchemaMigrationPhase{SchemaPhaseChecking, SchemaPhaseCreating, SchemaPhaseCommitted, SchemaPhaseReady}
	if len(phases) != len(want) {
		t.Fatalf("event phases = %v, want %v", phases, want)
	}
	for i := range want {
		if phases[i] != want[i] {
			t.Fatalf("event phases = %v, want %v", phases, want)
		}
	}
	creating := events[1]
	if !creating.Fresh || creating.FromVersion != 0 {
		t.Fatalf("creating event = %+v, want Fresh true and FromVersion 0", creating)
	}
	for _, ev := range events[2:] {
		if !ev.Fresh {
			t.Fatalf("event after creation lost the fresh flag: %+v", ev)
		}
	}
	if !events[2].Committed || !events[3].Committed {
		t.Fatalf("committed/ready events = %+v, want Committed true", events[2:])
	}
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
}

// TestSchemaMigrationProgressNilOptions pins the no-observer opens: nil
// options and read-only opens behave exactly as before, with no panic.
func TestSchemaMigrationProgressNilOptions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")

	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("nil-options open: %v", err)
	}
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	readOnly, err := Open(ctx, path, &OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("read-only open at the current version: %v", err)
	}
	if err := readOnly.Close(); err != nil {
		t.Fatal(err)
	}

	// An outdated file must still be refused read-only, never migrated.
	v2Path := filepath.Join(t.TempDir(), "v2.sqlite")
	v2FixtureForTest(t, v2Path)
	if _, err := Open(ctx, v2Path, &OpenOptions{ReadOnly: true}); !errors.Is(err, ErrStateSchemaOutdated) {
		t.Fatalf("read-only open at v2 = %v, want ErrStateSchemaOutdated", err)
	}
}
