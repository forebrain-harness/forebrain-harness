// Tests for the schema preflight plan 566 adds to the process layer: a home
// without a configuration file but with a state database has its schema
// brought current before the first-setup gate, under the caller's context and
// observer, and a fresh home is left exactly as it was.
package process

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	homepkg "github.com/forebrain-harness/forebrain-harness/pkg/home"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// staleV2HomeForTest lays out a home holding only an outdated state database:
// the shape the onboarding gap reproduced on the baseline binary. No
// configuration file exists.
func staleV2HomeForTest(t *testing.T) (home, dbPath string) {
	t.Helper()
	home = t.TempDir()
	dbPath = state.StateDBPath(home)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}
	ctx := context.Background()
	db, err := state.Open(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("open current schema: %v", err)
	}
	for _, ddl := range []string{
		`ALTER TABLE fb_file_changes DROP COLUMN before_mode`,
		`ALTER TABLE fb_file_changes DROP COLUMN origin`,
		`ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json`,
		`DROP TABLE fb_savepoint_gaps`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("rewind %q: %v", ddl, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return home, dbPath
}

// readOnlyVersion reads the database's schema version the way the gates do:
// a read-only open refuses an outdated schema, which is how a version is
// learned without migrating the file.
func readOnlyVersion(t *testing.T, home string) int {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateFromHomeWithOptions(ctx, home, "", &state.OpenOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("read-only open: %v", err)
	}
	defer db.Close()
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

// TestUpgradeStateSchemaUpgradesDatabaseWithoutConfig closes the onboarding
// gap: the preflight upgrades the outdated database before the first-setup
// gate runs, reports the whole migration, and seeds nothing.
func TestUpgradeStateSchemaUpgradesDatabaseWithoutConfig(t *testing.T) {
	ctx := context.Background()
	home, _ := staleV2HomeForTest(t)

	var events []state.SchemaMigrationEvent
	if err := UpgradeStateSchema(ctx, Context{Home: home}, func(ev state.SchemaMigrationEvent) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("UpgradeStateSchema: %v", err)
	}

	phases := make([]state.SchemaMigrationPhase, 0, len(events))
	for _, ev := range events {
		phases = append(phases, ev.Phase)
	}
	want := []state.SchemaMigrationPhase{
		state.SchemaPhaseChecking, state.SchemaPhaseUpgrading, state.SchemaPhaseVerifying,
		state.SchemaPhaseCommitted, state.SchemaPhaseReady,
	}
	if len(phases) != len(want) {
		t.Fatalf("event phases = %v, want %v", phases, want)
	}
	for i := range want {
		if phases[i] != want[i] {
			t.Fatalf("event phases = %v, want %v", phases, want)
		}
	}
	upgrading := events[1]
	if upgrading.Dialect != "sqlite" || upgrading.FromVersion != 2 || upgrading.ToVersion != 3 ||
		upgrading.Step != 1 || upgrading.Steps != 1 || upgrading.StepVersion != 3 || upgrading.Committed {
		t.Fatalf("upgrading event = %+v, want v2→v3 step 1 of 1 uncommitted", upgrading)
	}
	ready := events[4]
	// "Same base fields" per the plan: the ready event is a copy of the
	// migration's base event (dialect, from/to versions, step count) with
	// Committed true. Its own Step field stays the base event's — only the
	// verifying event pins the step.
	if !ready.Committed || ready.FromVersion != 2 || ready.ToVersion != 3 || ready.Steps != 1 {
		t.Fatalf("ready event = %+v, want the same base fields, committed", ready)
	}

	if got := readOnlyVersion(t, home); got != 3 {
		t.Fatalf("user_version after the preflight = %d, want 3", got)
	}
	if _, err := os.Stat(homepkg.ConfigPath(home)); !os.IsNotExist(err) {
		t.Fatalf("the preflight seeded a configuration file: err=%v", err)
	}
}

// TestUpgradeStateSchemaLeavesFreshHomeAlone pins the complement: a home
// without a database and without a configuration is not touched at all.
func TestUpgradeStateSchemaLeavesFreshHomeAlone(t *testing.T) {
	home := t.TempDir()
	var events []state.SchemaMigrationEvent
	if err := UpgradeStateSchema(context.Background(), Context{Home: home}, func(ev state.SchemaMigrationEvent) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("UpgradeStateSchema on a fresh home: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("a fresh home reported events: %+v", events)
	}
	if _, err := os.Stat(state.StateDBPath(home)); !os.IsNotExist(err) {
		t.Fatalf("the preflight created a database: err=%v", err)
	}
	if _, err := os.Stat(homepkg.ConfigPath(home)); !os.IsNotExist(err) {
		t.Fatalf("the preflight seeded a configuration file: err=%v", err)
	}
}

// TestUpgradeStateSchemaCurrentDatabaseIsReadyWithoutUpgrade pins the quiet
// path: a current database reports exactly checking then ready, with no
// upgrade stages between.
func TestUpgradeStateSchemaCurrentDatabaseIsReadyWithoutUpgrade(t *testing.T) {
	home := t.TempDir()
	dbPath := state.StateDBPath(home)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(context.Background(), dbPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	var events []state.SchemaMigrationEvent
	if err := UpgradeStateSchema(context.Background(), Context{Home: home}, func(ev state.SchemaMigrationEvent) {
		events = append(events, ev)
	}); err != nil {
		t.Fatalf("UpgradeStateSchema: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %+v, want exactly checking then ready", events)
	}
	checking, ready := events[0], events[1]
	if checking.Phase != state.SchemaPhaseChecking {
		t.Fatalf("first event = %+v, want checking", checking)
	}
	// The checking event runs before the version is read, so it carries no
	// from-version yet.
	if checking.FromVersion != 0 {
		t.Fatalf("checking event = %+v, want FromVersion 0", checking)
	}
	if ready.Phase != state.SchemaPhaseReady || ready.FromVersion != 3 || ready.ToVersion != 3 || ready.Committed {
		t.Fatalf("ready event = %+v, want v3→v3 uncommitted", ready)
	}
}

// TestUpgradeStateSchemaHonoursContext pins the cancellation path: an
// already-canceled context fails the open, reports nothing, and leaves the
// outdated schema in place for the next launch.
func TestUpgradeStateSchemaHonoursContext(t *testing.T) {
	home, _ := staleV2HomeForTest(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var events []state.SchemaMigrationEvent
	err := UpgradeStateSchema(ctx, Context{Home: home}, func(ev state.SchemaMigrationEvent) {
		events = append(events, ev)
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("UpgradeStateSchema = %v, want context.Canceled in the chain", err)
	}
	if len(events) != 0 {
		t.Fatalf("a canceled preflight reported events: %+v", events)
	}
	ctxBg := context.Background()
	if _, err := state.OpenStateFromHomeWithOptions(ctxBg, home, "", &state.OpenOptions{ReadOnly: true}); !errors.Is(err, state.ErrStateSchemaOutdated) {
		t.Fatalf("read-only open after the canceled preflight = %v, want ErrStateSchemaOutdated (v2 is still in place)", err)
	}
}

// TestOpenForwardsSchemaObserver pins the forwarding line in process.Open
// (plan 566 step 3): the session open's observer rides state.Open, so the
// later startup phase reports the same stages the early ones do.
func TestOpenForwardsSchemaObserver(t *testing.T) {
	home, _ := staleV2HomeForTest(t)
	project := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "test-key")
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	var events []state.SchemaMigrationEvent
	env, err := Open(context.Background(), OpenOptions{
		Home:              home,
		ConfigPath:        cfgPath,
		LaunchDir:         project,
		SessionSource:     memory.SessionSourceTUI,
		OnSchemaMigration: func(ev state.SchemaMigrationEvent) { events = append(events, ev) },
	})
	if err != nil {
		t.Fatalf("Open at v2: %v", err)
	}
	defer env.Close()

	upgradingAt, readyAt := -1, -1
	for i, ev := range events {
		switch ev.Phase {
		case state.SchemaPhaseUpgrading:
			if upgradingAt < 0 {
				upgradingAt = i
				if ev.FromVersion != 2 || ev.ToVersion != 3 || ev.Step != 1 || ev.Steps != 1 {
					t.Fatalf("upgrading event = %+v, want v2→v3 step 1 of 1", ev)
				}
			}
		case state.SchemaPhaseReady:
			readyAt = i
		}
	}
	if upgradingAt < 0 || readyAt < 0 || readyAt < upgradingAt {
		t.Fatalf("events = %+v, want upgrading before ready", events)
	}
}
