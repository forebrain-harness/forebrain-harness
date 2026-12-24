# Plan 566: Show TUI startup progress during blocking state schema migration

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the existing 566 bullet in
> `plans/README.md`'s `最新审核信息` section — unless a reviewer dispatched you
> and told you they maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 1693708b -- cmd/forebrain/interactive.go cmd/forebrain/interactive_test.go pkg/process/open.go pkg/process/dotenv_migrate.go pkg/process/llm_models.go pkg/process/dotenv_migrate_test.go pkg/state/db.go pkg/state/schema_migrations.go pkg/state/schema_dialect.go pkg/tui/notify.go pkg/tui/run.go pkg/tui/render.go pkg/tui/setup.go pkg/process/runtime.go pkg/process/config_db.go pkg/process/setup.go pkg/home/seed.go pkg/home/data.go pkg/config/file_keys.go pkg/state/schema_migrations_test.go pkg/state/schema.sql pkg/architecture/testdata/graph.json`
> and
> `git status --porcelain -- cmd/forebrain/interactive.go cmd/forebrain/interactive_test.go pkg/process/open.go pkg/process/dotenv_migrate.go pkg/process/llm_models.go pkg/process/dotenv_migrate_test.go pkg/state/db.go pkg/state/schema_migrations.go pkg/state/schema_dialect.go pkg/tui/notify.go pkg/tui/run.go pkg/tui/render.go pkg/tui/setup.go pkg/process/runtime.go pkg/process/config_db.go pkg/process/setup.go pkg/home/seed.go pkg/home/data.go pkg/config/file_keys.go pkg/state/schema_migrations_test.go pkg/state/schema.sql pkg/architecture/testdata/graph.json`.
> If any in-scope existing file has changed since this plan was written —
> committed or not — compare the "Current state" excerpts against the live
> code before proceeding; on a mismatch, treat it as a STOP condition.
> New files named in Scope must not exist at the baseline.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: dx
- **Planned at**: commit `1693708b`, 2026-12-24
- **Design reference**: `plans/566-tui-startup-migration-prototype.html` (self-contained HTML prototype reviewed with this plan; copy and geometry are normative)
- **Issue**: not published

## Why this matters

After a Forebrain upgrade, the first TUI start opens the state database and
runs schema migrations synchronously inside `state.Open`. The terminal is
still in cooked mode, the caret is hidden, and logging is redirected to the
event log, so the user sees a blank command line with no name, no phase, no
elapsed time, and no explanation. A real migration can take minutes (the
prior v10→v11 incident took over an hour; see `plans/README.md` history), and
the only feedback is "nothing happened". Users cannot tell a slow migration
from a dead process and are afraid to cancel because they do not know whether
their data is safe.

This plan adds an honest TUI startup progress screen that appears only when
startup actually blocks: it names the stage, shows schema versions and step
counts, an indeterminate activity line, elapsed time, and a safe Ctrl+C path.
It reports progress from the state package without changing migration SQL or
transaction semantics, handles SQLite rollback versus MySQL/PostgreSQL partial
DDL truthfully, and adds no success dwell: when the session is ready the main
TUI paints immediately.

The same silent block sits in front of first-time setup on a home whose
configuration file is gone but whose database remains (an interrupted or
deleted setup, a home restored from its `state` directory): the legacy
preflight skips such a home, the first-setup gate seeds a fresh configuration
file, and onboarding then opens the old database writable after it has
already taken the terminal. Revision 2 closes that gap with a schema
preflight that runs before the first-setup gate, under the same screen.

## Current state

### Startup path and the blocking points

- `cmd/forebrain/interactive.go:74-163` — `runStreamingTerminalWithInitialSessionID`
  calls `interactiveMigrateLegacyHome` at line 106 **before**
  `interactiveStartupConfigError` (line 124) and before
  `interactiveOpenChatSession` (line 128). Only after the session exists does
  it hand off to `tui.Run` at line 150.
- `cmd/forebrain/interactive.go:40-54` — `interactiveMigrateLegacyHome` calls
  `process.MigrateLegacyHome(ctx, root, cfgPath)`, then `process.ResetResolve()`.
- `pkg/process/dotenv_migrate.go:109-131` — `MigrateLegacyHome` stats the config
  file; when it exists it calls `StateDB(Context{Home: home, ConfigPath: cfgPath})`
  at line 119, then runs model/`.env` migrations.
- `pkg/process/llm_models.go:41-63` and `:484` — `StateDB` delegates to
  `openStateForWrite`, which calls
  `state.OpenStateFromHome(context.Background(), rt.Home, databaseURL)` at line
  58 with nil options. That is a **writable** open and runs schema migrations.
  It also discards the caller's cancellation context. This early path fires on
  every launch whose config file exists, so it is the first place an upgraded
  database actually migrates, before any startup screen can be drawn.
- `pkg/tui/setup.go:43-77`, `:652-660`, `:1423-1436`, `:2911-2935` — first-time
  setup (onboarding) has already taken the terminal with its raw selector
  before `llmSetup.run`; `startUsagePrefetch` (`:1426`) walks the
  subscriptions and `probeSubscription` (`:1176-1181`) evaluates
  `s.signInEnv()` for each, which reaches `stateDB()` (`:2931-2935`) and opens
  the state DB through `process.StateDB` (`openStateForWrite`, background
  context, nil options) on the UI goroutine before the first page paints.
  `pkg/process/setup.go:123` (`process.Execute`) is another background
  writable open during setup execution.
- **The onboarding gap (reproduced 2026-12-24 on the baseline binary; closed
  by revision 2 of this plan).** The legacy preflight opens the database only
  when the configuration file exists: `cmd/forebrain/interactive.go:45-48`
  returns nil when `home.ResolveConfigPath(root)` fails, and
  `pkg/process/dotenv_migrate.go:113-118` returns nil when the file is absent.
  The file is seeded later, by the first-setup gate's own `process.Resolve()`
  (`pkg/tui/setup.go:4566` → `pkg/process/runtime.go:69-104`, `homepkg.Ensure`
  at `:79` → `pkg/home/seed.go:30-45`). So a home whose configuration file is
  gone but whose database remains reaches onboarding with an outdated
  database: `ComposedStartupConfig` cannot read it read-only
  (`pkg/process/config_db.go:691-737`; `ErrStateSchemaOutdated` falls back to
  the file era), `NeedsFirstSetup` is true, and the first writable open is
  the onboarding one above. Reproduction: `build/bin/forebrain` (baseline
  launch path), a home holding only `state/forebrain.state.sqlite` at an
  older `user_version` and no `forebrain.yaml`, a second connection holding
  `BEGIN IMMEDIATE` for 8 seconds, launch in tmux 120×32. The pane held
  **0 non-blank lines** at t+3s while the lock was held; the onboarding's
  first page ("Welcome to Forebrain Harness", "Step 1 of 9") appeared only
  at t+12s after the lock released, and by then the launch had seeded
  `forebrain.yaml`. No screen, no phase, no elapsed time, and no context to
  cancel. The stale comment at `pkg/tui/setup.go:4556-4564` still credits
  "the project-MCP consent" with that seeding; the consent moved into the
  TUI (`pkg/tui/chat_session.go:1260`), and it is the gate's own resolve.
- `cmd/forebrain/interactive.go:55-63` — `interactiveOpenChatSession` wraps
  `tui.OpenChatSessionForProjectCards(ctx, cwd, cardview.StepCards{})`. That
  path is still relevant for first-run or databases not opened by the legacy
  migration step.
- `pkg/tui/notify.go:1753-1755` and `:1775-1791` — `OpenChatSessionForProjectCards`
  delegates to `openProcessChatSession`, which calls `process.Open` with
  `LaunchDir`, `ExactLaunchRoot`, `ReplicaKind`, and `StepCards`.
  `openProcessChatSession` also has callers in `pkg/tui/chat_session.go:690-701`
  and `pkg/tui/chat_session_test.go:1733`, so its existing 4-argument signature
  must stay intact.
- `pkg/process/open.go:508` — `process.Open` calls
  `state.OpenStateFromHome(ctx, root, databaseURL)`. Everything before and
  after this call is synchronous too.
- `pkg/state/db.go:60-96` — `state.Open` opens SQLite and calls
  `migrateStateSchema(ctx, db)` at line 91 before returning the handle.
- `pkg/state/schema_migrations.go:196-310` — SQLite migration:
  `PRAGMA busy_timeout = 600000` at line 209, `BEGIN IMMEDIATE` at line 229,
  reads `PRAGMA user_version`, runs each pending migration from
  `stateSchemaMigrations`, runs `requireNoForeignKeyViolations`, sets the
  version, commits at line 291, then optionally runs `VACUUM` at line 305 when
  `freelist_count > 0`. The transaction rolls back if commit did not happen;
  `VACUUM` is after commit. go-sqlite3's busy wait does not observe
  `sqlite3_interrupt`, so a plain `BEGIN IMMEDIATE` against another writer can
  ignore context cancellation until the 600s timeout unless the wait is sliced.
- `pkg/state/schema_dialect.go:71-120` — MySQL/PostgreSQL migration acquires a
  migration lock, creates a fresh schema or applies each pending migration,
  then writes `fb_schema_version`. MySQL DDL commits as it goes; a failure
  mid-migration is not a rollback guarantee.
- `pkg/state/schema_migrations.go:32` and `:64-83` — current schema baseline is
  v3, with migrations v1 (ZCode GLM-5.4 data repair), v2 (attempt cache
  columns), and v3 (savepoint ledger columns/table).
- `pkg/state/db.go:264-268` and `:369-374` — `OpenStateFromHome` takes no
  options; `OpenOptions` currently only has `ReadOnly`.
- `pkg/state/schema_dialect.go:102-120` — dialect migrations run through a
  `*sql.Conn`; the same loop shape exists in SQLite, so progress can be
  reported from one place without touching migration SQL.

### Terminal lifecycle and the Ctrl+C hazard

- `pkg/tui/run.go:34-88` — `tui.Run` installs its own SIGINT signal handling
  only after the session exists. Before that, the launch is still in cooked
  mode.
- `cmd/forebrain/interactive.go:223-233` — `hideLaunchCaret` installs a
  goroutine that catches `os.Interrupt` and calls `os.Exit(130)` immediately.
  If a progress screen is put in an alternate screen before `tui.Run`, that
  handler must be handed off first or Ctrl+C would exit without restoring the
  terminal.
- `pkg/tui/run.go:752-789` — the main TUI enters the alternate screen via
  `renderer.EnableViewportMode()` and leaves it via `defer renderer.DisableViewportMode()`.
  The startup screen must leave the alternate screen before `tui.Run` enters
  it, and must not read stdin or leave a reader goroutine behind.
- `pkg/tui/render.go:211-216` — existing spinner glyphs
  `spinnerGlyphs = []string{"⠋", ...}`; `pkg/tui/setup.go:4628-4664` — the
  approved 10×6 mascot grid; `pkg/tui/setup.go:4690-4730` and `:4743-4749` — adaptive banner
  colors and dashed frame constants; `pkg/tui/render.go:6746-6785` — the
  existing `━` activity/bar palette. Reuse these; do not introduce a second
  terminal visual system.
- `cmd/forebrain/interactive_test.go:45`, `:104`, `:139`, `:179` — the
  interactive launch tests stub `interactiveOpenChatSession` with
  `func(context.Context, string) (*tui.ChatSession, error)` and assert caret
  behavior and TUI handoff. Those stubs must be updated with the new callback
  parameter (file is 242 lines total).

### Copy and design contract

The HTML prototype at `plans/566-tui-startup-migration-prototype.html` is the
visual contract. Its copy and states are repeated in the "Copy contract"
section below. Important project rules that apply:

- TUI UI copy is English, sentence case, with lowercase key hints. Do not use
  middle-dot (`·`) separators (owner ruling recorded in `plans/README.md`) or
  em dashes in the TUI copy.
- Terminal colors must follow the existing adaptive banner roles and xterm
  color indices; no new brand palette.
- Honest progress only: no fabricated percentage or ETA inside one migration
  transaction. Phase labels, step counts, a moving indeterminate activity
  line, and elapsed time are the feedback.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| State migration/progress tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestSchemaMigrationProgress' -count=1 -v` | `ok`; each named `TestSchemaMigrationProgress*` test appears |
| TUI startup tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestStartup' -count=1 -v` | `ok`; each named `TestStartup*` test appears |
| Process legacy-open test | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -run 'TestMigrateLegacyHomeWithOptionsForwardsSchemaObserver' -count=1 -v` | `ok`; named test appears |
| Process schema-preflight tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -run 'TestUpgradeStateSchema|TestOpenForwardsSchemaObserver' -count=1 -v` | `ok`; each named `TestUpgradeStateSchema*` test and `TestOpenForwardsSchemaObserver` appear |
| Cmd launch tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./cmd/forebrain -run 'TestRunStreamingTerminal' -count=1 -v` | `ok`; `TestRunStreamingTerminalPassesSchemaObserver` appears |
| Architecture layering | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| Focused package suites | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/process ./pkg/tui ./cmd/forebrain ./pkg/architecture -count=1` | all `ok` |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| Format | `gofmt -l pkg/state pkg/process pkg/tui cmd/forebrain` | no output |
| Package graph | `scripts/package-graph.sh` then (after committing the regenerated file) `git diff --exit-code -- pkg/architecture/testdata/graph.json` | regenerated graph committed; final diff exit 0 |
| Prototype check | Open `plans/566-tui-startup-migration-prototype.html` in a browser at 120×32, 80×24, and 68×24; switch the modeled scenes and dark/light; compare the remaining states against the copy table | no console errors, no clipped rows, no page overflow |

Use `-count=1`; do not rely on the test cache. Run commands from the project
root. Direct `go` commands that compile `pkg/pdf` (notably `pkg/process`,
`pkg/tui`, and `cmd/forebrain`) need the native pkg-config path that the
Makefile sets only inside make (see `FOREBRAIN.md`); keep this export in every
shell that runs a Go command below:

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

In a fresh worktree, follow `FOREBRAIN.md` and make sure `pkg/gateway/dist`
and `third_party/*` are present before running package tests that need the
embedded web build or CGO libraries.

## Suggested executor toolkit

- Read `FOREBRAIN.md` for build/CGO conventions and layer rules.
- Use the existing terminal helpers in `pkg/tui/setup.go`, `pkg/tui/render.go`,
  and `pkg/tui/run.go` rather than creating new terminal primitives.
- For the real TTY smoke, use `.forebrain/skills/run-forebrain/driver.sh`
  (`serve` + tmux) as described in the Test plan.
- If available, use `tui-render-ab-verify` for SGR-level proof of colors and
  glyph widths after the change; never write it into the user's checkout.

## Scope

**In scope** (the only production/test files to modify or create):

- `pkg/state/schema_progress.go` (create)
- `pkg/state/schema_progress_test.go` (create)
- `pkg/state/db.go`
- `pkg/state/schema_migrations.go`
- `pkg/state/schema_dialect.go`
- `pkg/process/open.go`
- `pkg/process/dotenv_migrate.go`
- `pkg/process/schema_upgrade.go` (create)
- `pkg/process/schema_upgrade_test.go` (create)
- `pkg/process/llm_models.go`
- `pkg/process/dotenv_migrate_test.go`
- `pkg/tui/startup.go` (create)
- `pkg/tui/startup_test.go` (create)
- `pkg/tui/notify.go`
- `pkg/tui/setup.go` (the `NeedsFirstSetup` doc comment at `:4556-4564` only; no code)
- `cmd/forebrain/interactive.go`
- `cmd/forebrain/interactive_test.go`
- `pkg/architecture/testdata/graph.json` (regenerate via `scripts/package-graph.sh`)
- `plans/README.md` (the existing 566 bullet only)

**Out of scope** (do NOT touch, even if related):

- `pkg/state/schema_migrations.go` migration SQL, migration order,
  `stateSchemaVersion`, backup/VACUUM policy, or the total 10-minute lock-wait
  budget. The one allowed behavior change is slicing SQLite's pre-transaction
  `BEGIN IMMEDIATE` wait into 250ms attempts that check `ctx` between attempts,
  so Ctrl+C can cancel a busy wait without waiting out the 10-minute budget.
- `pkg/state/dbx/*` lock and transaction behavior. Do not change MySQL or
  PostgreSQL migration-lock timeouts.
- `pkg/gateway`, `pkg/appserver`, `editors/vscode`, `frontend`, and web
  surfaces. Only the interactive TUI gets the startup progress screen.
- `pkg/tui/run.go`, `pkg/tui/render.go`, and `pkg/tui/setup.go` renderer,
  wizard, and viewport behavior. Reuse helpers; do not refactor the main TUI
  loop or thread an observer into the wizard. The only edit in
  `pkg/tui/setup.go` is the comment correction named in Scope.
- `cmd/forebrain/root.go`, `Execute()`, or global error printing. Error text
  travels through the existing returned-error path.
- New flags, env vars, config fields, dependencies, or
  `pkg/architecture/testdata/sqlite_sql_snapshot.json`.
- Creating a backup before migration, changing how long migrations take, or
  adding per-row progress inside SQL statements.
- Onboarding's own writable opens (`pkg/tui/setup.go:2935`,
  `pkg/process/setup.go:123`). They are not modified: Step 3b brings the
  schema current before the first-setup gate runs, so by the time either
  opens the database there is nothing left to migrate.

## Git workflow

- Work on a branch named `advisor/566-tui-startup-migration` in a fresh
  worktree from `1693708b` (the dispatch owns the worktree path; use
  `.worktrees/<short-kebab-name>` under the main worktree).
- Commit per logical step with `-s` (DCO). Match recent commit style; final
  footer line must be `Executed-by: <provider>/<ModelName>@<effort>` copied
  from the session UI footer (check `scripts/check-commit-message.sh` before
  committing; do not invent a model value).
- Never push or merge into `dev` unless the operator asks. Leave
  `plans/566-*.md` and `plans/566-*.html` untouched unless asked to update
  the plan records; update only the existing 566 bullet in `plans/README.md`.
- Do not include the HTML prototype in the implementation commits unless the
  dispatch explicitly says to commit plan files.

## Steps

### Step 1: Add schema migration observation types and Open options

Create `pkg/state/schema_progress.go` with the following public shape
(names and field names are load-bearing; `process` and `tui` will use them):

```go
package state

// SchemaMigrationPhase names a stage reported while opening a writable state
// database. An observer must return quickly; it runs on the goroutine doing
// the database work.
type SchemaMigrationPhase string

const (
	SchemaPhaseChecking   SchemaMigrationPhase = "checking"
	SchemaPhaseCreating   SchemaMigrationPhase = "creating"
	SchemaPhaseUpgrading  SchemaMigrationPhase = "upgrading"
	SchemaPhaseVerifying  SchemaMigrationPhase = "verifying"
	SchemaPhaseCommitted  SchemaMigrationPhase = "committed"
	SchemaPhaseCompacting SchemaMigrationPhase = "compacting"
	SchemaPhaseReady      SchemaMigrationPhase = "ready"
)

// SchemaMigrationEvent is one progress observation from a writable open.
// Dialect is "sqlite", "mysql", or "postgres". Step is 1-based within Steps;
// StepVersion is the version the active migration produces. Committed is true
// only after the schema version is durably written; compaction runs after that.
// Fresh is true when the database was created from empty rather than upgraded,
// so the surface does not describe first-time setup as an upgrade. Ready is
// emitted after the schema open finishes successfully, resetting the surface
// to a neutral opening state while the rest of process.Open completes.
type SchemaMigrationEvent struct {
	Phase       SchemaMigrationPhase
	Dialect     string
	FromVersion int
	ToVersion   int
	Step        int
	Steps       int
	StepVersion int
	Committed   bool
	Fresh       bool
}

// SchemaMigrationError wraps a failure that happened after an upgrade started
// (or after it committed), carrying the last event so the surface can describe
// the database state without guessing from process-level errors.
type SchemaMigrationError struct {
	Event SchemaMigrationEvent
	Err   error
}

func (e *SchemaMigrationError) Error() string { return e.Err.Error() }
func (e *SchemaMigrationError) Unwrap() error { return e.Err }
```

Add a nil-safe helper in the same file:

```go
func reportSchemaMigration(opts *OpenOptions, ev SchemaMigrationEvent) {
	if opts == nil || opts.OnSchemaMigration == nil {
		return
	}
	opts.OnSchemaMigration(ev)
}
```

In `pkg/state/db.go`, extend `OpenOptions`:

```go
type OpenOptions struct {
	// ReadOnly opens the database in read-only mode, skipping schema migrations
	// and DDL operations.
	ReadOnly bool
	// OnSchemaMigration is called synchronously while a writable open inspects
	// or upgrades the schema. It must not block. Nil is a no-op.
	OnSchemaMigration func(SchemaMigrationEvent)
}
```

Add a new entrypoint next to `OpenStateFromHome`:

```go
// OpenStateFromHomeWithOptions is OpenStateFromHome with writable-open options
// such as schema migration observations.
func OpenStateFromHomeWithOptions(ctx context.Context, home string, databaseURL string, opts *OpenOptions) (*sql.DB, error) {
	return OpenFromConfig(ctx, home, databaseURL, opts)
}
```

Keep `OpenStateFromHome` as the existing wrapper calling
`OpenFromConfig(ctx, home, databaseURL, nil)`; do not break existing callers.

Pass `opts` from both writable open paths to `migrateStateSchema`:
`Open` (`pkg/state/db.go:91`) and `finishOpen` (`pkg/state/db.go:177`).
Do not report events for read-only opens.

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run '^$'` → compiles
and exits 0. `gofmt -l pkg/state` → empty.

### Step 2: Report truthful events from SQLite and dialect migrations

Change signatures (and only these callers; grep confirms two call sites):

```go
func migrateStateSchema(ctx context.Context, db *sql.DB, opts *OpenOptions) (err error)
func migrateDialectSchema(ctx context.Context, db *sql.DB, dialect dbx.Dialect, opts *OpenOptions) error
```

Use `dialect := dbx.DialectOf(db).String()` for `Dialect`.

#### SQLite lock wait and event sequence in `migrateStateSchema`

In `pkg/state/schema_migrations.go`:

1. Replace the single 600000ms busy timeout and `BEGIN IMMEDIATE` with a
   cancellable acquisition helper before emitting progress. The total wait
   budget stays 10 minutes; only the pre-transaction wait is sliced:

```go
const (
	stateMigrationLockWait  = 10 * time.Minute
	stateMigrationLockSlice = 250 * time.Millisecond
)

func beginImmediate(ctx context.Context, conn *sql.Conn) error {
	// Dynamic PRAGMA text: pkg/architecture snapshots literal SQL passed to
	// ExecContext, and the existing snapshot contains the 600000 literal only.
	// fmt.Sprintf keeps this slice out of the literal snapshot.
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA busy_timeout = %d`, stateMigrationLockSlice/time.Millisecond)); err != nil {
		return err
	}
	deadline := time.Now().Add(stateMigrationLockWait)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`)
		if err == nil {
			// Existing behavior: once the write lock is held, migration
			// statements keep the 10-minute busy timeout. If raising the
			// timeout fails, roll back here because the caller's rollback defer
			// is registered only after beginImmediate returns nil.
			if _, pragmaErr := conn.ExecContext(ctx, `PRAGMA busy_timeout = 600000`); pragmaErr != nil {
				_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
				return pragmaErr
			}
			return nil
		}
		if !isSQLiteBusy(err) {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if time.Now().After(deadline) {
			return err
		}
		// The 250ms busy wait itself is the retry delay; loop and re-check ctx.
	}
}

func isSQLiteBusy(err error) bool {
	var sqliteErr sqlite3.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code == sqlite3.ErrBusy
}
```

   `stmt.exec` in go-sqlite3 ignores `sqlite3_interrupt` during SQLite's busy
   callback, so `BEGIN IMMEDIATE` must return every 250ms for the loop to see
   `ctx.Err()`. Keep the existing deferred restore to
   `stateBusyTimeoutMs` (5000) after the migration. This is the only allowed
   change to timeout behavior: the 10-minute budget and all post-acquisition
   SQL semantics stay the same.

2. After the connection is acquired and the foreign-key PRAGMA is set, emit
   the checking event and call the helper:

```go
baseEvent := SchemaMigrationEvent{Dialect: "sqlite", ToVersion: stateSchemaVersion}
reportSchemaMigration(opts, SchemaMigrationEvent{
	Phase:     SchemaPhaseChecking,
	Dialect:   baseEvent.Dialect,
	ToVersion: baseEvent.ToVersion,
})
```

   Call `beginImmediate(ctx, conn)` right after that event. If it returns
   `ctx.Err()`, return that error (the pre-upgrade cancellation path). Then
   keep the transaction and SQL exactly as they are.

3. Track `lastEvent` and a small helper local to `migrateStateSchema`:

```go
var lastEvent SchemaMigrationEvent
upgradeStarted := false
report := func(ev SchemaMigrationEvent) {
	lastEvent = ev
	if ev.Phase == SchemaPhaseUpgrading {
		upgradeStarted = true
	}
	reportSchemaMigration(opts, ev)
}
wrapMigrationErr := func(err error) error {
	if err == nil || !upgradeStarted {
		return err
	}
	return &SchemaMigrationError{Event: lastEvent, Err: err}
}
```

   Turn on error wrapping only after the first `Upgrading` event is emitted,
   using the explicit `upgradeStarted` flag (not merely a non-empty
   `lastEvent`, which could be `creating` on a fresh database). Errors from
   `m.apply`, `requireNoForeignKeyViolations`, `setSchemaVersion`, `COMMIT`,
   the post-commit `freelist_count` query, and `VACUUM` then return
   `wrapMigrationErr(err)`; preserve the existing formatted message inside
   `Err` so `Error()` text does not change. Do not wrap lock-acquisition errors
   before an upgrade started, and do not wrap fresh-schema creation errors, so
   the UI never claims an upgrade rolled back when none began.

4. Inside the existing transaction after reading `version`, build one
   `baseEvent` carrying `Dialect`, `FromVersion`, `ToVersion`, `Step`, and
   `Steps`; every event in this block is a copy of it with `Phase`,
   `StepVersion`, `Committed`, and `Fresh` set explicitly (never leave the
   version/step/dialect fields zero on later phases):

   - If `fbTables == 0` (fresh database): set `baseEvent.Fresh = true` and
     `baseEvent.FromVersion = 0`; emit `SchemaPhaseCreating` before executing
     `schemaSQL`; after commit emit `SchemaPhaseCommitted` with
     `Committed: true, Fresh: true`, then emit `SchemaPhaseReady` with
     `Fresh: true`, `Committed: true`; return as today.
   - If `version == stateSchemaVersion`: commit, emit `SchemaPhaseReady` with
     `FromVersion: version`, `ToVersion: stateSchemaVersion`, `Fresh: false`,
     `Committed: false` (nothing was upgraded or written beyond the version
     check), and return.
   - Build the pending migration list once:
     `pending := make([]schemaMigration, 0, len(stateSchemaMigrations))` and
     append entries with `m.version > version`.
   - Set `baseEvent.FromVersion = from`, `baseEvent.ToVersion = stateSchemaVersion`,
     `baseEvent.Steps = len(pending)`.
   - For each pending migration at index `i`, emit before `m.apply`:

```go
ev := baseEvent
ev.Phase = SchemaPhaseUpgrading
ev.Step = i + 1
ev.StepVersion = m.version
ev.Committed = false
ev.Fresh = false
report(ev)
```

   - After the loop and before `requireNoForeignKeyViolations`, emit
     `SchemaPhaseVerifying` from `baseEvent` with `Step = len(pending)`,
     `Committed = false`.
   - After `setSchemaVersion` and `COMMIT` both succeed (and `committed = true`),
     emit `SchemaPhaseCommitted` from `baseEvent` with `Committed: true`.
   - After the commit, keep the existing `PRAGMA freelist_count` query. If
     `freePages > 0`, emit `SchemaPhaseCompacting` from `baseEvent` with
     `Committed: true` before `VACUUM`.
   - After `VACUUM` completes (or when it is skipped), emit `SchemaPhaseReady`
     from `baseEvent` with `Committed: true` before returning. If the freelist
     query or `VACUUM` fails after commit, the last emitted event remains
     `SchemaPhaseCommitted`/`SchemaPhaseCompacting` with `Committed: true` and
     the same base fields.

Do not emit a `Compacting` event when no `VACUUM` will run. Do not emit
`Committed` if `COMMIT` fails. Do not change rollback/commit behavior.
`SchemaPhaseReady` is emitted on every successful schema-open path, including a
current-version database, so post-open work never leaves the surface stuck on
"Waiting for database access" or "Compacting database file".

#### Dialect event sequence in `migrateDialectSchema`

In `pkg/state/schema_dialect.go`:

1. Build `baseEvent := SchemaMigrationEvent{Dialect: dialect.String(), ToVersion: stateSchemaVersion}`.
   Before `dbx.AcquireMigrationLock`, emit `SchemaPhaseChecking` from it.
   This covers waiting behind another process's migration lock.
2. For a fresh database (`tables == 0`): set `baseEvent.Fresh = true`,
   `baseEvent.FromVersion = 0`; split the schema script with the existing
   `splitSQLStatements`, and for each statement index `i` emit
   `SchemaPhaseCreating` from `baseEvent` with `Step: i + 1`,
   `Steps: len(statements)`. After `writeDialectSchemaVersion` succeeds, emit
   `SchemaPhaseCommitted` with `Committed: true, Fresh: true`, then
   `SchemaPhaseReady` with `Committed: true, Fresh: true`. If statement
   execution fails, do not emit `Committed` (MySQL DDL may already be partially
   applied).
3. For an existing database: read version. If `version == stateSchemaVersion`,
   emit `SchemaPhaseReady` with `FromVersion: version`,
   `ToVersion: stateSchemaVersion`, `Committed: false`, `Fresh: false` and
   return. Otherwise set `baseEvent.FromVersion = version` and
   `baseEvent.Steps = len(pending)`; for each pending migration emit
   `SchemaPhaseUpgrading` from `baseEvent` with `Step: i + 1`,
   `StepVersion: m.version`, before calling `apply`. After all apply and
   `writeDialectSchemaVersion` succeeds, emit `SchemaPhaseCommitted` with
   `Committed: true` from `baseEvent`, then `SchemaPhaseReady` with
   `Committed: true`. There is no `VACUUM` phase on MySQL/PostgreSQL; do not
   emit `Compacting` or `Verifying` for them.
4. Preserve the existing `requireDialectMigrations` check and all SQL text.
   After the first `Upgrading` event, wrap errors from `apply` and
   `writeDialectSchemaVersion` in `&SchemaMigrationError{Event: lastEvent, Err: err}`
   (keep the existing formatted message inside `Err`). Do not wrap fresh-schema
   creation errors.
5. MySQL/PostgreSQL DDL is not transactional and the version row is written
   last. If a migration fails mid-way, `lastEvent` must remain the failed
   `Upgrading` event with `Committed: false`; the surface must not claim a
   rollback or that a retry is guaranteed to continue.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestSchemaMigrationProgress|TestSavepointLedgerMigrationFromV2' -count=1 -v`
→ `ok`; `TestSavepointLedgerMigrationFromV2` and the named
`TestSchemaMigrationProgress*` tests appear.

### Step 3: Thread the observer through the early legacy migration and process.Open

#### `pkg/process/llm_models.go`: context + options for the writable open helper

Keep `openStateForWrite` and `StateDB` exactly as exported callers know them,
but route them through a context-aware helper:

```go
func openStateForWrite(rt Context) (*sql.DB, error) {
	return openStateForWriteContext(context.Background(), rt, nil)
}

func openStateForWriteContext(ctx context.Context, rt Context, opts *state.OpenOptions) (*sql.DB, error) {
	// The existing checks (ConfigPath, Home, ensureStartupConfigFile, home.Ensure,
	// FileDatabaseURL) stay unchanged.
	db, err := state.OpenStateFromHomeWithOptions(ctx, rt.Home, databaseURL, opts)
	if err != nil {
		return nil, fmt.Errorf("open state database: %w", err)
	}
	return db, nil
}
```

This replaces the old `state.OpenStateFromHome(context.Background(), ...)` at
`pkg/process/llm_models.go:58`. Existing `StateDB(rt)` callers keep the
background context and nil options, so their behavior is unchanged.

#### `pkg/process/dotenv_migrate.go`: observer-aware legacy migration entrypoint

Add a public options type and wrapper while keeping `MigrateLegacyHome`:

```go
type MigrateLegacyHomeOptions struct {
	// OnSchemaMigration observes the writable state open that MigrateLegacyHome
	// performs. It must not block. Nil is a no-op.
	OnSchemaMigration func(state.SchemaMigrationEvent)
}

func MigrateLegacyHome(ctx context.Context, home, cfgPath string) error {
	return MigrateLegacyHomeWithOptions(ctx, home, cfgPath, MigrateLegacyHomeOptions{})
}

func MigrateLegacyHomeWithOptions(ctx context.Context, home, cfgPath string, opts MigrateLegacyHomeOptions) error {
	// same config-file guard and model/.env migration body as today
	db, err := openStateForWriteContext(ctx, Context{Home: home, ConfigPath: cfgPath}, &state.OpenOptions{
		OnSchemaMigration: opts.OnSchemaMigration,
	})
	if err != nil {
		return err
	}
	defer db.Close()
	// migrateLegacyLLMModels / migrateLegacyDotEnv unchanged
}
```

Do not change the `.env` migration order, files, or error wrapping. The only
new behavior is that the writable open receives the caller context and the
observer, so the legacy-home path no longer discards cancellation or runs
silently.

#### `pkg/process/schema_upgrade.go`: schema preflight for a home without configuration

Create `pkg/process/schema_upgrade.go` with exactly this shape (the function
name is load-bearing; `cmd/forebrain/interactive.go` calls it in Step 5):

```go
package process

// UpgradeStateSchema brings the state database's schema to this binary's
// version before an interactive surface opens it (plan 566). The legacy-home
// preflight opens the database only when the configuration file exists; a
// home without one may still hold a database an earlier install left behind,
// and first-time setup opens that database writable after it has taken the
// terminal, before its first page paints. Running this first moves that open
// in front of every screen, under the caller's context and observer.
//
// Unlike openStateForWrite this creates nothing: no configuration file is
// seeded, and a home whose SQLite file does not exist is left alone. A
// configured server database cannot be recognised by stat, so it is opened.
func UpgradeStateSchema(ctx context.Context, rt Context, onSchemaMigration func(state.SchemaMigrationEvent)) error {
	if strings.TrimSpace(rt.Home) == "" {
		return fmt.Errorf("empty home")
	}
	var databaseURL string
	if strings.TrimSpace(rt.ConfigPath) != "" {
		configured, err := appcfg.FileDatabaseURL(rt.ConfigPath)
		if err != nil {
			return fmt.Errorf("read database.url from %s: %w", rt.ConfigPath, err)
		}
		databaseURL = configured
	}
	if strings.TrimSpace(databaseURL) == "" {
		if _, err := os.Stat(state.StateDBPath(rt.Home)); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("look for the state database: %w", err)
		}
	}
	db, err := state.OpenStateFromHomeWithOptions(ctx, rt.Home, databaseURL, &state.OpenOptions{
		OnSchemaMigration: onSchemaMigration,
	})
	if err != nil {
		return fmt.Errorf("open state database: %w", err)
	}
	defer db.Close()
	return nil
}
```

Rules for this file:

- Do not call `openStateForWrite`/`openStateForWriteContext` from here: they
  run `ensureStartupConfigFile`, which would seed a configuration file and
  change what the first-setup gate and onboarding see.
- Keep the error wrapping as written: `state.Open` already wraps a
  `*state.SchemaMigrationError` in `fmt.Errorf("migrate state schema: %w", …)`,
  and the `open state database: %w` prefix here keeps that chain intact so
  `RunStartupTask` can still `errors.As` it and the printed text matches the
  legacy path's.
- The existence check is by `os.Stat` on `state.StateDBPath(rt.Home)`, the
  same decision `ComposedStartupConfig` makes (`pkg/process/config_db.go:707-716`),
  so a genuinely fresh home stays byte-for-byte on its current path: no
  database created, no configuration seeded, no events.
- Close the handle the way the legacy path closes its own
  (`pkg/process/dotenv_migrate.go:123`: `defer db.Close()`, close errors
  discarded) and return nil: a close failure after a committed upgrade must
  not turn the successful upgrade into a bare driver error. Nothing is cached
  and `process.ResetResolve` is not needed (nothing has resolved yet at this
  point of the launch).

#### `pkg/tui/setup.go`: correct the stale `NeedsFirstSetup` comment

Replace only the doc comment at `pkg/tui/setup.go:4556-4564` with:

```go
// NeedsFirstSetup reports whether this home still has to be set up.
//
// The criterion is the main agent's LLM configuration, not the config file's
// existence: home.Ensure seeds an incomplete forebrain.yaml (empty provider
// and model) the first time anything resolves the runtime — in a terminal
// launch, the resolve below is what does it, before this gate judges
// anything. File existence therefore cannot tell a fresh home from a
// configured one; the LLM fields can, and they are the same fields onboarding
// itself and StartupConfigError judge by.
```

No code in that file changes. The current text credits "the project-MCP
consent" with seeding the file before this gate; that consent now runs inside
the TUI (`pkg/tui/chat_session.go:1260`), and the comment is what made the
onboarding open look unreachable.

#### `pkg/process/open.go`: pass the observer to the later session open

Add a field to `OpenOptions`:

```go
	// OnSchemaMigration observes writable state schema migration stages. It is
	// called synchronously and must return promptly. Nil is a no-op.
	OnSchemaMigration func(state.SchemaMigrationEvent)
```

At `pkg/process/open.go:508`, replace `state.OpenStateFromHome` with:

```go
sqlDB, err := state.OpenStateFromHomeWithOptions(ctx, root, databaseURL, &state.OpenOptions{
	OnSchemaMigration: opts.OnSchemaMigration,
})
```

Keep all surrounding error wrapping and cleanup unchanged.

#### `pkg/tui/notify.go`: preserve the existing opener signature

`openProcessChatSession` has callers in `pkg/tui/chat_session.go:690-701` and
`pkg/tui/chat_session_test.go:1733`; do not change its signature. Add an
observed variant:

```go
func OpenChatSessionForProjectCards(ctx context.Context, cwd string, cards tool.StepCardViews, onSchemaMigration func(state.SchemaMigrationEvent)) (*ChatSession, error) {
	return openProcessChatSessionObserved(ctx, nil, cwd, cards, onSchemaMigration)
}

func openProcessChatSession(ctx context.Context, cfg *config.Root, cwd string, cards tool.StepCardViews) (*ChatSession, error) {
	return openProcessChatSessionObserved(ctx, cfg, cwd, cards, nil)
}

func openProcessChatSessionObserved(ctx context.Context, cfg *config.Root, cwd string, cards tool.StepCardViews, onSchemaMigration func(state.SchemaMigrationEvent)) (*ChatSession, error) {
	// existing body; add OnSchemaMigration: onSchemaMigration to process.OpenOptions
}
```

Move the existing body of `openProcessChatSession` into
`openProcessChatSessionObserved` and add only the `OnSchemaMigration` field to
its `process.OpenOptions` literal. Preserve the existing comments about
`LaunchDir`, `ExactLaunchRoot`, `ReplicaKind`, and `StepCards`. Do not touch
`pkg/tui/chat_session.go` or its test.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/process ./pkg/tui -run 'TestUpgradeStateSchema|^$' -count=1`
→ compile, exit 0; the preflight tests appear after Step 6 adds them.
Update `cmd/forebrain/interactive.go`'s call in Step 5 before running the cmd
package.

### Step 4: Implement the startup screen and its view model

Create `pkg/tui/startup.go`. Do not change `tui.Run`. Reuse existing
terminal helpers from the same package: `spinnerGlyphs`, the mascot grid
helpers (`forebrainMascotRows`, `forebrainMascotWidth`), the banner adaptive
styles (`bannerTitleColor`, `bannerBorderColor`, `bannerMutedColor`,
`bannerPathColor`, `bannerFrameH`, `bannerFrameV`), `displayLineWidth`
(`pkg/tui/render.go`), `bannerVersion`, and
`startupWorkingDirectoryDisplay` / `abbreviateHomePath`.

#### Public model and API

```go
type StartupPhase string

const (
	StartupPhaseOpening    StartupPhase = "opening"
	StartupPhasePreparing  StartupPhase = "preparing"
	StartupPhaseChecking   StartupPhase = "checking"
	StartupPhaseUpgrading  StartupPhase = "upgrading"
	StartupPhaseVerifying  StartupPhase = "verifying"
	StartupPhaseCommitted  StartupPhase = "committed"
	StartupPhaseCompacting StartupPhase = "compacting"
	StartupPhaseCanceling  StartupPhase = "canceling"
)

type StartupStatus struct {
	Phase       StartupPhase
	Dialect     string
	FromVersion int
	ToVersion   int
	Step        int
	Steps       int
	StepVersion int
	Committed   bool
	Fresh       bool
}

type StartupOptions struct {
	Out              io.Writer
	Version          string
	WorkingDirectory string
	Home             string
	LogsDir          string
}

func StartupStatusForSchema(ev state.SchemaMigrationEvent) StartupStatus

// RunStartupTask runs a startup step that has no session result (the legacy
// home migration preflight). RunStartup wraps it for session opening.
func RunStartupTask(ctx context.Context, opts StartupOptions, work func(context.Context, func(StartupStatus)) error) error
func RunStartup(ctx context.Context, opts StartupOptions, open func(context.Context, func(StartupStatus)) (*ChatSession, error)) (*ChatSession, error)
```

`StartupStatusForSchema` maps the state phases directly:
`checking→StartupPhaseChecking`, `creating→StartupPhasePreparing`,
`upgrading→StartupPhaseUpgrading`, `verifying→StartupPhaseVerifying`,
`committed→StartupPhaseCommitted`, `compacting→StartupPhaseCompacting`,
`ready→StartupPhaseOpening`. Copy all fields, including `Committed` and
`Fresh`. The `ready` event resets the display to the neutral Opening copy once
the schema open is done, so slow config/session work after `state.Open` cannot
leave a stale Waiting/Compacting state on screen. `RunStartup` delegates to
`RunStartupTask`, captures the returned session, and closes that session if
cancellation arrived after the opener produced it.

Package seams and the pure renderer (all overridable in tests in the same
package):

```go
var (
	startupScreenDelay      = 250 * time.Millisecond
	startupTickInterval     = 120 * time.Millisecond
	startupNow              = time.Now
	startupOutputIsTerminal = func(out io.Writer) bool { /* *os.File + term.IsTerminal */ }
	startupTerminalSize     = func(out io.Writer) (cols, rows int, ok bool) { /* term.GetSize, fallback 80x24 */ }
)

type startupView struct {
	Status            StartupStatus
	SawUpgrade        bool
	PhaseBeforeCancel StartupPhase
	Version           string
	Directory         string
}

// renderStartupScreen is pure: same inputs produce the same ANSI rows.
func renderStartupScreen(view startupView, cols, rows, tick int, elapsed time.Duration) []string
```

`RunStartupTask` must:

1. Require a non-nil `work` callback. If `ctx.Err() != nil` before starting,
   return `ErrCancelled` without starting work or drawing. Otherwise start the
   work in a goroutine with `workCtx, cancelWork := context.WithCancel(ctx)`.
   Recover a panic inside the goroutine and send it back as an error with the
   stack (`debug.Stack`), so the main loop still runs its deferred terminal
   restore.
2. Initialize the tracker with `last = StartupStatus{Phase: StartupPhaseOpening}`.
   A mutex-protected tracker holds `last`, `sawUpgrade` (set when phase is
   `upgrading` or later, never for `checking`, `preparing`, or `opening`),
   `committed` (set when `ev.Committed` is true), and `phaseBeforeCancel`.
   The callback passed to `work` updates the tracker and signals a size-1 wake
   channel without blocking. Never call terminal writers from the `work`
   goroutine.
3. Wait up to `startupScreenDelay` (250ms) for `work`. If it returns before the
   trigger, write no alternate-screen sequence and return the result
   immediately. This preserves normal startup latency and prevents flashes.
4. If `startupOutputIsTerminal(out)` is false, run `work` synchronously with a
   status-reporting wrapper and return its result without writing terminal
   bytes; still map `*state.SchemaMigrationError` through `StartupError` and a
   `context.Canceled` result to `ErrCancelled`. Terminal detection must not
   rely only on `cmd`'s earlier check.
5. Once the trigger fires and the work is still running, write
   `\x1b[?1049h\x1b[2J\x1b[H` and mark the screen visible. Make the restore an
   idempotent helper `restoreScreen` that stops the ticker and writes
   `\x1b[2J\x1b[H\x1b[?1049l`; register one `defer restoreScreen()` before
   entry so every normal, error, cancellation, and panic path closes the
   alternate screen exactly once. Do not enable raw mode, read stdin, emit
   caret visibility sequences, or log to the screen.
6. Paint with `renderStartupScreen` using the current `startupTerminalSize`,
   `startupNow`, and a tick counter advanced on `startupTickInterval` (120ms).
   Refresh elapsed time once per second (derived from `startupNow`) and re-read
   terminal size on each paint so resize reflows. Use ANSI `\x1b[H`, clear each
   line with `\x1b[K`, end with `\x1b[J`; do not create a second viewport
   model.
7. On completion success: return nil (or the session) without painting a
   success frame, without sleep, and **without canceling `workCtx`**. The
   opener context must stay alive for session-lifetime services such as
   `StartPeers` and `StartBrowser`; the caller cancels the parent startup
   context only after the TUI returns. The deferred close leaves the alternate
   screen before `tui.Run` enters it.
8. On parent `ctx` cancellation: set `phaseBeforeCancel` to the last phase,
   set the display phase to `StartupPhaseCanceling` (preserve committed,
   dialect, and version fields), nil out the selected `ctx.Done()` channel so
   the select loop does not spin, call `cancelWork()`, and keep painting until
   the `work` goroutine returns. Never return early or call `os.Exit` while the
   database operation is running. Check the result channel before handling a
   ready cancellation so an already-completed result wins. Once cancellation
   was observed, treat a nil result as cancellation, and treat an error
   wrapping `context.Canceled` as cancellation: call `restoreScreen()`
   explicitly (so the deferred call becomes a no-op), then write one summary
   line to `opts.Out` if the screen was visible, and return `ErrCancelled`.
   The summary must land on the normal screen after `\x1b[?1049l`, never on
   the alternate screen. A non-context error follows the failure path.
9. On failure: leave the alternate screen via defer. If the error unwraps to a
   `*state.SchemaMigrationError`, return `&StartupError{Status: StartupStatusForSchema(migErr.Event), LogsDir: opts.LogsDir, Home: opts.Home, Err: err}`;
   otherwise return the original error unchanged. Do this even when the screen
   was never visible, so a fast failed migration still gets the truthful
   message. Do not infer a migration failure from sticky process-level flags:
   an unrelated error after a successful migration must keep its original text.
10. Every exit path stops tickers and avoids goroutine or signal leaks.
    `cancelWork` runs on failure and cancellation, never on success; the caller
    owns the long-lived parent context. `RunStartup*` does not install OS
    signal handlers.

#### `StartupError` and cancellation copy

Define:

```go
type StartupError struct {
	Status  StartupStatus
	LogsDir string
	Home    string
	Err     error
}

func (e *StartupError) Unwrap() error { return e.Err }
func (e *StartupError) Error() string { /* exact copy below */ }
```

The error string is printed by the existing root command after the alternate
screen is left, so it persists in terminal scrollback exactly once. It must
never include a database URL or password; use only `e.Err.Error()` and the
logs directory path (`abbreviateHomePath(LogsDir, Home)`).

Use these exact blocks (blank lines as shown):

If `Status.Committed` is true:

```text
Forebrain could not finish the database cleanup.

  v<from> → v<to>   upgrade saved
  <original error>

Your database is already upgraded to v<to>.
Run forebrain again to open it.

Logs: <logs path>
```

If `!Committed` and `Dialect == "sqlite"`:

```text
Forebrain could not finish the database upgrade.

  v<from> → v<to>   step <step> of <steps>
  <original error>

The upgrade was rolled back. Your database is still at v<from>.
Close other Forebrain windows, then run forebrain again.

Logs: <logs path>
```

If `!Committed` and `Dialect` is `mysql` or `postgres`:

```text
Forebrain could not finish the database upgrade.

  v<from> → v<to>   step <step> of <steps>
  <original error>

The upgrade stopped before it finished. Some changes may already be applied.
Run forebrain again to retry; if it fails again, check the log.

Logs: <logs path>
```

If `Steps == 0`, omit the `, step ...` fragment; if `LogsDir` is empty, omit
the `Logs:` block and its preceding blank line. Keep the raw error line; do
not classify it or hide it.

Cancellation summary written to `opts.Out` after restoring the normal screen
(only when the screen was visible):

- committed, upgraded: `Upgrade saved to v<to>. Startup was canceled. Run forebrain again to open it.`
- committed, fresh database: `Database ready at v<to>. Startup was canceled. Run forebrain again to open it.`
- SQLite before commit (an upgrade started): `Upgrade canceled. Your database is still at v<from>.`
- MySQL/PostgreSQL before commit (an upgrade started): `Upgrade canceled. Some changes may already be applied. Run forebrain again to retry.`
- no upgrade started (opening, preparing, or checking): `Startup canceled.`

#### Copy contract for the card

Use these exact strings. `vA → vB` means `fmt.Sprintf("v%d → v%d", FromVersion, ToVersion)`;
step text is `fmt.Sprintf("step %d of %d", Step, Steps)` only when `Steps > 0`.

| Phase | Title | Detail | Note | Footer |
|---|---|---|---|---|
| Opening | `Starting Forebrain` | `Loading your workspace` | `This usually takes only a moment.` | `ctrl+c  cancel` |
| Preparing | `Preparing database` | `First-time setup` | `Keep this window open.` | `ctrl+c  cancel` |
| Checking (screen visible) | `Waiting for database access` | `Another Forebrain window or the gateway may be using it` | `Forebrain continues automatically when the database is free.` | `ctrl+c  cancel` |
| Upgrading | `Upgrading database schema` | `<vA → vB>   <step N of M>` | `Large databases can take a few minutes. Keep this window open.` | `ctrl+c  cancel upgrade` |
| Verifying | `Verifying database upgrade` | `<vA → vB>   <step N of M>` | `Checking that the upgraded database is consistent.` | `ctrl+c  cancel upgrade` |
| Committed (upgrade) | `Opening Forebrain` | `Database upgraded to v<to>` | `Your database is ready. Loading your session.` | `ctrl+c  cancel` |
| Committed (fresh) | `Opening Forebrain` | `Database ready at v<to>` | `Your database is ready. Loading your session.` | `ctrl+c  cancel` |
| Compacting | `Compacting database file` | `<vA → vB>   upgrade saved` | `The upgrade is saved. Reclaiming space can take a while.` | `ctrl+c  cancel cleanup` |
| Canceling (opening/preparing/checking) | `Canceling startup` | `Waiting for the database to stop` | `Keep this window open. Forebrain exits as soon as the current operation stops.` | none |
| Canceling (SQLite upgrade, not committed) | `Canceling database upgrade` | `Waiting for the rollback to finish` | `Keep this window open. Forebrain exits after the database rolls back safely.` | none |
| Canceling (MySQL/PostgreSQL upgrade, not committed) | `Canceling database upgrade` | `Waiting for the current step to stop` | `Keep this window open. Some changes may already be applied.` | none |
| Canceling (committed) | `Canceling database upgrade` | `Stopping cleanup` | `The upgrade is already saved. Keep this window open until cleanup stops.` | none |

Phase rail labels are always `Check`, `Upgrade`, `Verify`, with states driven
by the phase:

- Checking: Check active, others pending.
- Preparing: no rail.
- Upgrading: Check done, Upgrade active, Verify pending.
- Verifying: Check done, Upgrade done, Verify active.
- Committed: all three done.
- Compacting: all three done.
- Canceling: keep the rail from the phase before cancellation; if no prior
  phase, all pending.
- Opening: no rail.

Active marker uses `spinnerGlyphs` (advance on each tick), done uses `✓`
in the existing success green (xterm `70`), pending uses `○` in the existing
muted/dim role (xterm `250` or `bannerMutedStyle`). The `StartupPhaseChecking`
copy is only rendered after the 250ms threshold, so the normal "checking a
current database" path never flashes this text; once visible, a checking phase
means the open is still blocked and the Waiting copy is accurate without a
second 2-second gate. The initial tracked phase is `StartupPhaseOpening` until
the first schema event arrives.

#### Geometry and painting

Implement a pure line builder usable by tests, returning plain/ANSI rows:

- If terminal width `< 58`, fall back to bare wrapped lines (no box).
- Otherwise card width is `clamp(cols-4, 54, 96)`, centered horizontally (for
  `cols >= 58` this is never wider than `cols-2`).
  `innerWidth = cardWidth - 6` (2 border columns + 2 padding columns on each
  side).
- Vertical layout: one blank inner row after the top border, header, one
  blank inner row, status lines, one blank inner row before the bottom border.
  Center the card vertically when it fits; if it does not fit, top-align and
  drop optional blank rows before dropping any state copy (never clip the
  title, edit hint, or error). The 80×24 and 68×24 layouts from the prototype
  must fit.
- Header when card width ≥ 68: mascot (6 rows) on the left, 3-column gutter,
  then a text column with `Forebrain Harness` + right-aligned version, a
  dashed rule, and the abbreviated workspace path (wrapped at path separators,
  never clipped). Below card width 68, hide the mascot and use the same three
  text rows at full inner width.
- Use `bannerBorderStyle` for the `┄`/`┆` dashed frame and rules,
  `forebrainLogoStyle` for the product name, `bannerMutedStyle` for versions,
  notes, and elapsed time, `bannerPathStyle` for the workspace path,
  `bannerKeyStyle` for the key hint (`ctrl+c`), and the existing animated
  accent/xterm colors (`75`/`117`/`45` family) for the active marker and
  activity line; done uses the success `70` role and pending uses the
  `250`/muted role. Do not use truecolor-only values; use adaptive
  `lipgloss.CompleteAdaptiveColor` styles already present.
- Activity line: a quiet track of `─` with a moving `━` segment of 5 cells
  (position advances on the 120ms tick). No percentage, no ETA, no
  `progress` label.
- The `Elapsed` line uses `Elapsed 12s` / `Elapsed 1m 02s` format.
- Show footer only when the key hint is non-empty; active states except
  `Canceling` have one. Use lowercase key and two spaces before the label.
- Preserve all copy at narrow widths by wrapping notes at word boundaries;
  truncate nothing silently.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestStartup' -count=1`
→ `ok` after Step 6 tests are added.

### Step 5: Wire both startup phases and replace the exit-on-SIGINT gap

The database can migrate in **three** places before the TUI opens: the legacy
home preflight (`interactiveMigrateLegacyHome`, which runs first and is the
normal path on an existing config), the schema preflight for a home without a
configuration file (the same launch step, through
`interactiveUpgradeStateSchema`, which must run before the first-setup gate
because onboarding takes the terminal), and the later session open
(`interactiveOpenChatSession`). All three must run under the same startup
context and progress screen, with no interactive prompt inside any progress
window.
The opener context must stay alive after success: `openProcessChatSession`
passes it to `env.StartPeers` and `env.StartBrowser` (`pkg/tui/notify.go:1902`,
`:1911`), and `pkg/browser/service.go:189` stops the browser bridge when that
context is canceled. Canceling the startup context on success would kill those
services for the whole TUI session.

In `cmd/forebrain/interactive.go`:

1. Simplify `hideLaunchCaret` so it only hides/shows the caret. Remove its
   `signal.Notify` goroutine and `os.Exit(130)` path; startup Ctrl+C is owned
   by one context from before the caret is hidden. Keep `hide()`, `show()`,
   and `restore()` returning the caret on every exit.

2. Add a helper that owns SIGINT until the TUI takes over, with a stop that
   detaches the signal listener **without canceling** the context:

```go
func startupInterruptContext(parent context.Context) (ctx context.Context, stopListening func(), cancel func()) {
	ctx, cancel = context.WithCancel(parent)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	done := make(chan struct{})
	go func() {
		select {
		case <-sig:
			cancel()
		case <-done:
		}
	}()
	var once sync.Once
	stopListening = func() {
		once.Do(func() {
			signal.Stop(sig)
			close(done)
		})
	}
	return ctx, stopListening, cancel
}
```

   `cancel` is deferred for the lifetime of `runStreamingTerminalWithInitialSessionID`
   so it runs only after the TUI exits; `stopListening` runs just before the
   TUI so a Ctrl+C during the session reaches the TUI's own handler and does
   not cancel the browser/peer contexts.

3. Change the two package variables and add the preflight one:

```go
// interactiveMigrateLegacyHome runs the pre-plan-268 migrations before the
// startup gate judges the configuration: a home that kept its model key in
// .env reads as keyless until they have run (plan 268). A home with no
// configuration file has nothing to move but may still hold a state database
// an earlier install left behind: its schema is upgraded here instead, because
// first-time setup would otherwise open it writable after taking the terminal
// (plan 566).
var interactiveMigrateLegacyHome = func(ctx context.Context, onSchemaMigration func(state.SchemaMigrationEvent)) error {
	root, err := home.Root()
	if err != nil {
		return err
	}
	cfgPath, err := home.ResolveConfigPath(root)
	if err != nil {
		return interactiveUpgradeStateSchema(ctx, root, onSchemaMigration)
	}
	if err := process.MigrateLegacyHomeWithOptions(ctx, root, cfgPath, process.MigrateLegacyHomeOptions{
		OnSchemaMigration: onSchemaMigration,
	}); err != nil {
		return err
	}
	process.ResetResolve()
	return nil
}

var interactiveUpgradeStateSchema = func(ctx context.Context, root string, onSchemaMigration func(state.SchemaMigrationEvent)) error {
	return process.UpgradeStateSchema(ctx, process.Context{Home: root, ConfigPath: home.ConfigPath(root)}, onSchemaMigration)
}

var interactiveOpenChatSession = func(ctx context.Context, cwd string, onSchemaMigration func(state.SchemaMigrationEvent)) (*tui.ChatSession, error) {
	return tui.OpenChatSessionForProjectCards(ctx, cwd, cardview.StepCards{}, onSchemaMigration)
}
```

   The no-configuration branch is the gap closure: `home.ResolveConfigPath`
   failing is exactly the condition under which `process.MigrateLegacyHome`
   returns without opening the database (`pkg/process/dotenv_migrate.go:113-118`),
   so the complement of the legacy open runs under the same startup task
   instead. `home.ConfigPath(root)` is only used to read `database.url` (the
   file is absent, so it is empty); it never creates the file. Keep the
   comment on `interactiveMigrateLegacyHome` in `cmd/forebrain/interactive.go`
   as it is today's (`:37-39`) plus the two new sentences shown, so the file
   documents why the preflight lives there.

4. Normalize the base context first: a bare `cobra.Command{}` has a nil
   `Context()` (the existing tests use one), and `signal.NotifyContext(nil, ...)`
   panics. After `launchRoot` validates and logging is redirected, create the
   startup context **before** hiding the caret and keep `cancel` deferred until
   the whole launch returns:

```go
baseCtx := cmd.Context()
if baseCtx == nil {
	baseCtx = context.Background()
}
startupCtx, stopStartupSignals, cancelStartup := startupInterruptContext(baseCtx)
defer cancelStartup()
defer stopStartupSignals()
caret := hideLaunchCaret(cmd.OutOrStdout())
defer caret.restore()

startupOpts := tui.StartupOptions{
	Out:              cmd.OutOrStdout(),
	Version:          home.Version,
	WorkingDirectory: launchRoot,
	Home:             root,
	LogsDir:          filepath.Join(root, home.LogsDir),
}

if err := tui.RunStartupTask(startupCtx, startupOpts, func(runCtx context.Context, report func(tui.StartupStatus)) error {
	return interactiveMigrateLegacyHome(runCtx, func(ev state.SchemaMigrationEvent) {
		report(tui.StartupStatusForSchema(ev))
	})
}); err != nil {
	return err
}
```

   This first phase covers `pkg/process/dotenv_migrate.go`'s writable open and,
   on a home without a configuration file, `process.UpgradeStateSchema`. On a
   normal existing home it is the phase that actually runs schema migration;
   on a first-run home without a database it returns immediately before any
   screen threshold; on a home without a configuration file but with an old
   database it upgrades the schema here, in front of the first-setup gate and
   onboarding, instead of leaving that open to the wizard.

5. Keep the first-setup decision and onboarding after that phase, passing
   `startupCtx` to the onboarding runner so Ctrl+C during the launch window
   uses the same cancellation path:

```go
if needs, err := interactiveNeedsFirstSetup(); err != nil {
	return err
} else if needs {
	if err := interactiveRunOnboard(startupCtx, cmd.InOrStdin(), cmd.OutOrStdout()); err != nil {
		return err
	}
	caret.hide()
	process.ResetResolve()
}
if err := interactiveStartupConfigError(); err != nil {
	return err
}
```

6. Run the session open in the second startup phase:

```go
sess, err := tui.RunStartup(startupCtx, startupOpts, func(openCtx context.Context, report func(tui.StartupStatus)) (*tui.ChatSession, error) {
	return interactiveOpenChatSession(openCtx, launchRoot, func(ev state.SchemaMigrationEvent) {
		report(tui.StartupStatusForSchema(ev))
	})
})
if err != nil {
	return err
}
defer sess.Close()
```

7. Keep `ResumeOnLaunchProject`, workspace-root calculation, and TUI options
   as they are, but use `baseCtx` for `ResumeOnLaunchProject` and
   `interactiveTUIRun` instead of `cmd.Context()`. Before the TUI, check
   `if err := startupCtx.Err(); err != nil { return tui.ErrCancelled }`, then
   call `stopStartupSignals()` (detaches SIGINT without canceling `startupCtx`)
   and call `interactiveTUIRun(baseCtx, ...)`. Do not call `cancelStartup()`
   here; its deferred call runs after the TUI returns. This keeps the opener
   context alive for `StartPeers`/`StartBrowser` throughout the session.
8. Preserve `cmd`'s existing error propagation. `RunStartupTask`/`RunStartup`
   return `*tui.StartupError` only when the error unwraps to a
   `*state.SchemaMigrationError`, and return `tui.ErrCancelled` for
   cancellation; `Execute()` already treats `ErrCancelled` silently and prints
   the returned error once for failures.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./cmd/forebrain -run 'TestRunStreamingTerminal' -count=1 -v`
→ `ok` after updating the test stubs in the Test plan.

### Step 6: Tests

Add `pkg/state/schema_progress_test.go` following the v2 fixture pattern in
`pkg/state/schema_migrations_test.go:536-615` (it uses
`dropV3ColumnsForTest` and `stampSchemaVersion`).
Pin these test function names:

1. `TestSchemaMigrationProgressSQLite`: open a v2 fixture with
   `OpenOptions{OnSchemaMigration: collect}`; assert events in order:
   `checking` (Dialect `sqlite`, ToVersion 3), `upgrading` (FromVersion 2,
   ToVersion 3, Step 1, Steps 1, StepVersion 3, Committed false),
   `verifying`, `committed` (Committed true), and `compacting` in a subtest
   whose fixture has free pages. Create free pages with a temporary table plus
   a large `zeroblob` insert then `DROP TABLE` before stamping v2.
2. `TestSchemaMigrationProgressCancelRollback`: from the observer callback,
   cancel the context when the `upgrading` event arrives; assert Open returns an
   error wrapping `context.Canceled` and a `*SchemaMigrationError` whose Event
   is the failed `upgrading` event, no `committed` event is emitted, and
   `PRAGMA user_version` is still 2 after closing the handle. This proves the
   SQLite rollback claim and the typed error path.
3. `TestSchemaMigrationProgressLockWaitCancel`: hold a write lock on a SQLite
   fixture with a second connection (`BEGIN IMMEDIATE`), start `Open`, and
   cancel its context only **after** `checking` was observed plus a short
   asynchronous delay long enough for the first `BEGIN IMMEDIATE` attempt to be
   in the 250ms busy wait. Assert `Open` returns within 5 seconds with
   `context.Canceled` (not after the 10-minute budget), with the database
   version unchanged. Use a bounded `select`/timeout assertion; do not let the
   test hang for the migration budget. This proves the 250ms sliced wait
   rather than cancellation before the first attempt.
4. `TestSchemaMigrationProgressCommitted`: assert the `committed` event with
   `Committed: true` exists before the freelist/`VACUUM` step; do not force a
   real `VACUUM` failure.
5. `TestSchemaMigrationProgressFresh`: opening a new path emits `checking` and
   `creating` (and never `upgrading`) with `Fresh: true`, then `committed`
   (`Committed: true, Fresh: true`) and `ready`; the version is current after
   open. Assert the fresh flag stays set on those events so copy does not say
   "upgraded".
6. `TestSchemaMigrationProgressNilOptions`: existing `Open(ctx, path, nil)` and
   `OpenOptions{ReadOnly:true}` behavior is unchanged; no panic. Keep the
   dialect loop shape identical to SQLite; do not add a SQLite-only test that
   claims MySQL/PostgreSQL DDL ran. If a configured MySQL/PostgreSQL test
   server is available via `FOREBRAIN_TEST_DATABASE_URL`, run the existing
   dialect tests; otherwise record that only SQLite ran.

Add `TestMigrateLegacyHomeWithOptionsForwardsSchemaObserver` to
`pkg/process/dotenv_migrate_test.go`: create an isolated home/config, call
`MigrateLegacyHomeWithOptions` with an observer, and assert the observer sees a
writable-open schema event (`checking`, and on a fresh DB `creating`/`committed`)
with no error. This pins the early-path fix from Step 3.

Add `pkg/process/schema_upgrade_test.go` for Step 3b's preflight. Build the
stale fixture without raw driver names: `os.MkdirAll(filepath.Join(home,
"state"), 0o700)`, open the current schema with
`state.Open(ctx, state.StateDBPath(home), nil)`, run through that handle the
four rewinding statements of `dropV3ColumnsForTest`
(`pkg/state/schema_migrations_test.go:85-97`) plus `PRAGMA user_version = 2`,
then close it. A read-only `state.OpenStateFromHomeWithOptions(ctx, home, "",
&state.OpenOptions{ReadOnly: true})` (the entrypoint Step 1 adds; the
three-argument `OpenStateFromHome` stays as it is) refuses an outdated schema
(`state.ErrStateSchemaOutdated`), which is how these tests read the version
without migrating it. Pin these test function names:

9. `TestUpgradeStateSchemaUpgradesDatabaseWithoutConfig`: no configuration
   file; `UpgradeStateSchema` returns nil and the observer sees, in order,
   `checking` (Dialect `sqlite`, ToVersion 3), `upgrading` (FromVersion 2,
   ToVersion 3, Step 1, Steps 1, StepVersion 3, Committed false), `verifying`,
   `committed` (Committed true), `ready` (Committed true, same base fields).
   Afterwards the read-only open succeeds and `PRAGMA user_version` reads 3
   through it, and no file exists at `homepkg.ConfigPath(home)`.
10. `TestUpgradeStateSchemaLeavesFreshHomeAlone`: an empty home (no `state/`
    directory, no configuration) returns nil, emits no events, and leaves
    `state.StateDBPath(home)` and the configuration path absent.
11. `TestUpgradeStateSchemaCurrentDatabaseIsReadyWithoutUpgrade`: a database
    at the current version emits exactly `checking` then `ready`; the
    `ready` event has `FromVersion == ToVersion == 3` and `Committed false`
    (`checking` is emitted before the version is read, so it carries
    `FromVersion` 0 — do not assert 3 on it); no `upgrading`, `verifying`,
    or `committed` event.
12. `TestUpgradeStateSchemaHonoursContext`: the stale fixture with an already
    canceled context returns an error wrapping `context.Canceled`, emits no
    events, and the read-only open still fails with
    `state.ErrStateSchemaOutdated` (version 2 is still in place).
13. `TestOpenForwardsSchemaObserver`: the stale v2 fixture under a home
    configured the way `TestOpenSucceedsWithoutASandbox` configures one
    (`pkg/process/open_test.go:553-573`: the same `forebrain.yaml` text,
    `t.Setenv("OPENAI_API_KEY", "test-key")`, `project := t.TempDir()`), then
    `Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, LaunchDir: project,
    SessionSource: memory.SessionSourceTUI, OnSchemaMigration: collect})`.
    `Open` succeeds, the collector saw `upgrading` (FromVersion 2, ToVersion 3,
    Step 1, Steps 1) before `ready`, and `env.Close()` returns. This is the
    only named test that pins the forwarding line in `pkg/process/open.go`
    (Step 3): deleting `OnSchemaMigration: opts.OnSchemaMigration` there must
    fail it.

Add `pkg/tui/startup_test.go` with these test function names:

1. `TestStartupRenderContract`: call `renderStartupScreen` directly for every
   copy variant at `120×32`, `80×24`, `68×24`, `80×12`, `50×24`, and `40×24`;
   assert every line fits the width (including the `<58` bare fallback),
   80×24 and 68×24 cards fit the height without clipping copy,
   the 68-column layout hides the mascot, the initial tracker phase is Opening,
   all copy strings match the contract above, no `%` appears in activity/progress
   output, and no `·` or `—` appears in rendered text. Assert the phase rail
   changes for checking/upgrading/verifying/committed/compacting, the active
   marker changes with tick, and the key hint uses the key color role.
2. `TestStartupFastPathNoFlash`: set `startupScreenDelay` to a short duration
   and `startupOutputIsTerminal` true; use an opener that returns immediately
   and assert the output contains neither `\x1b[?1049h` nor `\x1b[?1049l`; the
   session and nil error return immediately.
3. `TestStartupSlowMigrationPaint`: set the delay/tick/now/terminal-size seams
   (`startupScreenDelay`, `startupTickInterval`, `startupNow`,
   `startupTerminalSize`); open blocks without an event first, so the first
   visible frame must be the initial Opening copy (`Starting Forebrain`); then
   report an `upgrading` event and assert the output contains the exact
   title/detail/note and `Elapsed`, repaints after a tick with a different
   spinner/activity position, and leaves alt screen before returning. Use a
   thread-safe writer and a channel/synchronization hook; do not sleep on real
   120ms/1s timers.
4. `TestStartupCancellation`: subtests for SQLite upgrade cancellation,
   cancellation before any upgrade (`Canceling startup` copy and
   `Startup canceled.`), MySQL upgrade cancellation (no rollback wording), and
   committed fresh/upgraded cancellation summaries (`Database ready at v<to>`
   versus `Upgrade saved to v<to>`).
   Report an `upgrading` event for the upgrade cases, cancel the parent context
   while the opener waits on its context, assert the Canceling copy appears,
   then let the opener return a wrapped `context.Canceled`. Assert
   `RunStartup` returns `ErrCancelled`, leaves alt screen, and prints the
   correct summary line; assert the summary bytes appear after the
   `\x1b[?1049l` restore sequence in the captured output.
5. `TestStartupErrorCopy`: construct `StartupError` and opener failures
   using `*state.SchemaMigrationError`; assert SQLite pre-commit says
   `rolled back`, MySQL/PostgreSQL says `stopped before it finished` and
   `Some changes may already be applied` with no rollback claim, and committed
   failure says `already upgraded`. Assert an unrelated error returned after a
   successful schema migration is returned raw (not wrapped as cleanup
   failure), the raw error text and logs path appear, and a fake
   secret-looking URL is never added by the formatter.
6. `TestStartupNonTerminal`: when the terminal seam is false, `RunStartup` runs
   the opener synchronously and writes nothing.
7. `TestStartupPanicRestoresScreen`: a panicking opener is recovered inside
   the goroutine, returned as an error, and the alternate screen is closed by
   the deferred restore (`\x1b[?1049l` appears after entry).
8. `TestStartupSuccessKeepsOpenerContextAlive`: capture the context passed to
   `open`; after `RunStartup` returns success, assert `ctx.Err() == nil` (do
   not cancel the opener context on success), then cancel the parent and assert
   the captured context cancels. This pins the browser/peer lifetime contract.

Update `cmd/forebrain/interactive_test.go`:

- Update every `interactiveOpenChatSession` stub to the new three-argument
  signature (existing tests at lines 45, 104, 139, and 179).
- Update/override `interactiveMigrateLegacyHome` in tests where needed so the
  first phase can be stubbed without touching the real home.
- Add `TestRunStreamingTerminalPassesSchemaObserver`: stub both startup phases,
  assert each callback is non-nil and forwards a synthetic
  `state.SchemaMigrationEvent` through `tui.StartupStatusForSchema` without
  panicking; `interactiveTUIRun` still runs and receives the session.
- Keep at least one existing test using a bare `&cobra.Command{}` (nil
  `Context()`) and assert the launch does not panic; the new startup context
  must normalize nil `cmd.Context()` to `context.Background()`.
- Keep the existing caret-hidden and onboarding-cancel tests passing; the
  caret must still be hidden until the TUI starts and restored on every return.
- Add `TestRunStreamingTerminalUpgradesDatabaseBeforeOnboard`: start from
  `stubInteractiveLaunch(t)` (`cmd/forebrain/interactive_test.go:158-183`,
  which pins `FOREBRAIN_HOME` to a temp dir and stubs every stage), read
  that home back with `root := os.Getenv("FOREBRAIN_HOME")`, and build the
  stale v2 fixture there (import `pkg/state`; rewind through the
  `state.Open` handle as in the process tests above). Override only
  `interactiveNeedsFirstSetup`: it records whether a read-only
  `state.OpenStateFromHomeWithOptions(ctx, root, "", &state.OpenOptions{ReadOnly: true})`
  succeeds at the moment the gate runs, then returns `true`. Run
  `cmd := &cobra.Command{}; cmd.SetOut(&out); runStreamingTerminal(cmd)`
  with `out` a `bytes.Buffer` (a bare command writes to `os.Stdout`): no
  error, the gate saw the current schema (the preflight ran before the
  gate), and `out` holds neither `\x1b[?1049h` nor `\x1b[?1049l`
  (non-terminal output writes nothing). Do not stub
  `interactiveMigrateLegacyHome` or `interactiveUpgradeStateSchema` here;
  the real ones are what is under test.
- Add `TestRunStreamingTerminalSkipsPreflightOnConfiguredHome`: start from
  `stubInteractiveLaunch(t)`, write a `forebrain.yaml` containing `{}` into
  `os.Getenv("FOREBRAIN_HOME")`, and override only
  `interactiveUpgradeStateSchema` (own save/restore in `t.Cleanup`) with a
  function that sets a flag and returns nil. Run the launch the same way
  with a `bytes.Buffer`: no error, the flag is false, and
  `state.StateDBPath(root)` exists afterwards — the legacy path opened the
  database, so the preflight must not open it a second time.
  `interactiveNeedsFirstSetup`, `interactiveRunOnboard` and the rest stay
  at the helper's stubs; the real `tui.RunOnboarding` reads `os.Stdin` and
  probes vendors, so it must never run inside a test.

**Verify**: run the state, TUI, cmd, and architecture commands in "Commands
you will need" with `-v`; each exits 0 and the named tests appear in the
output. Do not use escaped `\|` in `-run`; Go treats it as a literal pipe.

### Step 7: Real TTY smoke and final checks

1. Make sure the fresh worktree has the native assets (`third_party/libtokenizers`,
   `third_party/pdfium`, fonts) and `pkg/gateway/dist` per `FOREBRAIN.md`;
   `driver.sh build` fetches `libtokenizers` if absent and may need network.
   Use a fresh home directory and an isolated provider port/session name so a
   rerun cannot hit stale files or the default 8731 port:

```bash
D=.forebrain/skills/run-forebrain/driver.sh
WORK="$(mktemp -d)"
SESSION="fb566-$$"
PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
export FOREBRAIN_RUN_WORK="$WORK" FOREBRAIN_RUN_SESSION="$SESSION" FOREBRAIN_RUN_PORT="$PORT"
"$D" build
"$D" serve reply
```

2. Downgrade the scratch state DB to the v2 shape (the same rewinding steps as
   `dropV3ColumnsForTest` in `pkg/state/schema_migrations_test.go`). The
   rewind needs a sqlite3 that can `DROP COLUMN` on this schema: macOS's
   `/usr/bin/sqlite3` (3.43.2, also the library behind python3) stops at
   `fb_rewinds` with `incomplete input` (the schema DDL carries `--`
   comments) and leaves a half-rewound database that still says
   `user_version=3` (`before_mode`/`origin` gone, `keep_paths_json` and the
   gaps table still there, so the file is not even a valid v2); homebrew's
   keg-only 3.53.0 completes it. Pick one by a probe that replays the real
   `fb_rewinds` DDL (verified: `/usr/bin/sqlite3` fails it with exit 1,
   homebrew passes), then hard-verify the result before launching anything:

```bash
SQLITE3=""
PROBE_DIR="$(mktemp -d)"
for c in /opt/homebrew/opt/sqlite/bin/sqlite3 /opt/homebrew/bin/sqlite3 /usr/local/opt/sqlite/bin/sqlite3 /usr/local/bin/sqlite3 sqlite3; do
  command -v "$c" >/dev/null 2>&1 || continue
  P="$PROBE_DIR/probe.sqlite"
  # The real fb_rewinds DDL (pkg/state/schema.sql:171): its -- comments are
  # what sqlite 3.43.2 chokes on when the column after them is dropped.
  "$c" "$P" "CREATE TABLE fb_sessions (id TEXT PRIMARY KEY) STRICT;
CREATE TABLE fb_rewinds (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  anchor_message_id INTEGER NOT NULL,
  mode TEXT NOT NULL CHECK (mode IN ('both', 'chat', 'code')),
  -- The sequence of the first fb_session_events row the rewind hides; 0 when
  -- no events are hidden (a code-only rewind).
  hidden_event_seq_from INTEGER NOT NULL DEFAULT 0,
  -- JSON: the files the rewind restored, each with the snapshot of the bytes
  -- as they were just before the rewind (for undo) and whether it existed then.
  files_json TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL CHECK (state IN ('pending', 'fixed')),
  created_at_ms INTEGER NOT NULL,
  -- The paths the person excluded from the restore, so fixing the rewind in
  -- place keeps the ledger rows of exactly those paths.
  keep_paths_json TEXT NOT NULL DEFAULT ''
) STRICT;" >/dev/null 2>&1 || continue
  "$c" "$P" "ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json; SELECT count(*) FROM pragma_table_info('fb_rewinds');" >/dev/null 2>&1 && { SQLITE3="$c"; break; }
done
rm -rf "$PROBE_DIR"
[ -n "$SQLITE3" ] || echo "STOP: no sqlite3 here can DROP COLUMN on fb_rewinds (macOS /usr/bin/sqlite3 3.43.2 reports 'incomplete input'); record the blocker"
rewound() {  # prints ok only when the database is a complete v2 shape
  "$SQLITE3" "$1" "SELECT CASE WHEN user_version=2
    AND NOT EXISTS (SELECT 1 FROM pragma_table_info('fb_file_changes') WHERE name IN ('before_mode','origin'))
    AND NOT EXISTS (SELECT 1 FROM pragma_table_info('fb_rewinds') WHERE name='keep_paths_json')
    AND NOT EXISTS (SELECT 1 FROM sqlite_master WHERE name='fb_savepoint_gaps')
    THEN 'ok' ELSE 'BAD' END FROM pragma_user_version;" | tail -1
}
DB="$WORK/home/state/forebrain.state.sqlite"
"$SQLITE3" "$DB" "ALTER TABLE fb_file_changes DROP COLUMN before_mode; ALTER TABLE fb_file_changes DROP COLUMN origin; ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json; DROP TABLE fb_savepoint_gaps; PRAGMA user_version=2;"
echo "rewind: $(rewound "$DB") journal=$("$SQLITE3" "$DB" 'PRAGMA journal_mode;') sqlite=$("$SQLITE3" --version)"
```

   `rewound` must print `ok` and `journal` must be `wal` before the launch.
   An empty `$SQLITE3` (the `STOP:` line printed) or a `BAD` result is a
   STOP condition: report the sqlite3 path, its version and the CLI error,
   and do not launch on a half-rewound database — a file whose
   `user_version` stayed 3 makes both captures below pass visually without
   any migration having run. The database the gateway created is already
   WAL (the binary's DSN forces it, `pkg/state/db.go:453`); a rollback-journal
   file cannot be switched to WAL while another connection holds the write
   lock, and such an open fails at once with `database is locked` instead of
   waiting — so any fixture copied out with `VACUUM INTO` (which produces
   `journal_mode=delete`) must be set back to WAL before it is used.

3. Hold the SQLite write lock for 6 seconds, then launch the built binary in
   tmux with the same isolated env. Capture the pane after 2 seconds (expect
   the waiting screen) and again after the lock releases (expect the main TUI
   trust prompt or banner), then clean up:

```bash
python3 - "$WORK/home/state/forebrain.state.sqlite" <<'PY' &
import sqlite3, sys, time
db = sqlite3.connect(sys.argv[1], timeout=0, isolation_level=None)
db.execute("BEGIN IMMEDIATE")
print("locked", flush=True)
time.sleep(6)
db.execute("ROLLBACK")
PY
sleep 1
tmux new-session -d -s "$SESSION" -x 120 -y 32 -c "$WORK/proj" \
  "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$WORK/home FOREBRAIN_PEERS_DIR=$WORK/peers FOREBRAIN_PEER_SOCKET_DIR=$WORK/socks FOREBRAIN_PEERS_CC_DIR=$WORK/cc-peers FOREBRAIN_PEER_CC_SOCKET_DIR=$WORK/cc-socks $WORK/forebrain 2>$WORK/tui.err; echo EXIT=\$?; exec bash"
sleep 2
tmux capture-pane -t "$SESSION" -p
sleep 5
tmux capture-pane -t "$SESSION" -p
"$D" stop
```

   The first capture must show the startup screen with `Waiting for database
   access`, the card frame, spinner, phase rail, activity line, elapsed time,
   and `ctrl+c  cancel`. The second capture must show the main TUI (trust
   prompt or banner), proving the first startup phase migrated and handed off.
   If tmux, sqlite3, or python3 is unavailable, record the exact blocker and
   leave this smoke as a manual check; do not mark it passed. Before reading
   the captures, confirm `user_version` moved from 2 to 3
   (`"$SQLITE3" "$DB" "PRAGMA user_version;"`) — that is what proves a
   migration ran, not the picture.

3b. **Onboarding gap smoke (revision 2).** Build the no-configuration home the
   reproduction used, from the database scenario A already created, and prove
   the startup screen now stands in front of onboarding instead of a blank
   pane. Scenario A's database carries the configuration the gateway imported
   (`fb_config`, 11 rows) and a model row; left in place, the first-setup
   gate reads a configured home after the upgrade and skips onboarding: on
   the baseline binary a current-version copy with those rows goes straight
   to the main TUI's trust prompt, and an outdated copy reaches onboarding
   only because the read-only open refuses the outdated schema and the gate
   falls back to the freshly seeded file — which the preflight removes by
   upgrading first. The gap is the first-run shape, so empty both first:

```bash
H2="$WORK/home2"
mkdir -p "$H2/state"
DB2="$H2/state/forebrain.state.sqlite"
"$SQLITE3" "$DB" "VACUUM INTO '$DB2'"
"$SQLITE3" "$DB2" "DELETE FROM fb_config; DELETE FROM fb_llm_models; PRAGMA journal_mode=WAL;"
"$SQLITE3" "$DB2" "ALTER TABLE fb_file_changes DROP COLUMN before_mode; ALTER TABLE fb_file_changes DROP COLUMN origin; ALTER TABLE fb_rewinds DROP COLUMN keep_paths_json; DROP TABLE fb_savepoint_gaps; PRAGMA user_version=2;"
echo "rewind: $(rewound "$DB2") journal=$("$SQLITE3" "$DB2" 'PRAGMA journal_mode;') sections=$("$SQLITE3" "$DB2" 'SELECT count(*) FROM fb_config;')"
ls "$H2"   # only state/: no forebrain.yaml
```

   Precondition: `rewind: ok`, `journal=wal`, `sections=0`. Then hold
   `$DB2` under `BEGIN IMMEDIATE` for 6 seconds with the same python3 snippet
   (pass `"$DB2"`), and launch in a second tmux session with the same
   isolated env except `FOREBRAIN_HOME=$H2`:

```bash
tmux new-session -d -s "$SESSION-b" -x 120 -y 32 -c "$WORK/proj" \
  "FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$H2 FOREBRAIN_PEERS_DIR=$WORK/peers FOREBRAIN_PEER_SOCKET_DIR=$WORK/socks FOREBRAIN_PEERS_CC_DIR=$WORK/cc-peers FOREBRAIN_PEER_CC_SOCKET_DIR=$WORK/cc-socks $WORK/forebrain 2>$WORK/tui-b.err; echo EXIT=\$?; exec bash"
sleep 2
tmux capture-pane -t "$SESSION-b" -p | tee "$WORK/gap-locked.txt"
"$SQLITE3" "$DB2" "PRAGMA user_version;"
sleep 5
tmux capture-pane -t "$SESSION-b" -p | tee "$WORK/gap-released.txt"
"$SQLITE3" "$DB2" "PRAGMA user_version;"
ls "$H2"
tmux kill-session -t "$SESSION-b"
rm -rf "$WORK"   # the ~160 MB binary and the scratch homes; nothing in it is a deliverable
```

   Pass: the locked capture shows the startup screen with `Waiting for
   database access` and more than zero non-blank lines (`grep -vc '^\s*$'
   "$WORK/gap-locked.txt"`); the first `user_version` read is still `2`
   (the lock is held); the released capture shows onboarding's first page
   (`Welcome to Forebrain Harness`); the second `user_version` read is `3`;
   and `ls "$H2"` then lists `forebrain.yaml`, seeded by the first-setup gate
   *after* the preflight — the order that made the gap. A released capture
   that shows the main TUI's trust prompt instead means the fixture still
   held configuration sections: rebuild it with the `DELETE` step; that is a
   fixture failure, not a pass. Record both captures and both version reads
   in the report.

4. Regenerate the package graph after all production edits:
   `scripts/package-graph.sh`; include
   `pkg/architecture/testdata/graph.json` in the commit. After committing,
   `git diff --exit-code -- pkg/architecture/testdata/graph.json` must exit 0.
   This is required by CI (`scripts/package-graph.sh` counts package LOC) and
   is why `graph.json` is in Scope.
5. Run `CGO_ENABLED=1 go vet -tags fts5 ./...`, `gofmt -l pkg/state pkg/process pkg/tui cmd/forebrain`,
   and the focused package suites from "Commands you will need".
6. Check `git status --porcelain` and confirm only Scope files changed.
   Update the existing 566 bullet in `plans/README.md`'s `最新审核信息`
   section to DONE (or the status your dispatcher requires) only when all
   checks pass; this repo has no per-plan table row.

**Verify**: the tmux captures show the startup copy before release and the
main TUI after release; all commands above exit 0, including the package-graph
clean-diff check.

## Test plan

New tests are listed in Step 6. Structural patterns:

- `pkg/state/schema_migrations_test.go:536-615` for the v2 fixture and
  `dropV3ColumnsForTest` / `stampSchemaVersion` helpers.
- `pkg/tui/render_test.go` and `pkg/tui/chat_surface_test.go` for ANSI
  stripping, `displayLineWidth`, and terminal-size-aware assertions.
- `cmd/forebrain/interactive_test.go` for launch stubs and caret assertions.

Failure and edge paths to cover: fast open no flash; delayed open showing
each phase; narrow terminal no clipping; Ctrl+C cancellation waiting for open
and printing rollback; SQLite vs MySQL/PostgreSQL failure copy; committed
VACUUM failure copy; no-observer calls unchanged; no terminal no output;
no-configuration home with an old database upgraded before the first-setup
gate; fresh home without a database untouched; current database ready with
no upgrade event; preflight skipped when the configuration file exists.

Verification: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/process ./pkg/tui ./cmd/forebrain ./pkg/architecture -count=1`
→ all `ok`.

## Done criteria

ALL must hold:

- [ ] `pkg/state` reports checking/creating/upgrading/verifying/committed/compacting/ready phases through `OpenOptions.OnSchemaMigration` for SQLite and the corresponding phases for MySQL/PostgreSQL, with Dialect/version/step fields and Fresh carried on every post-version event; migration SQL, schema version, VACUUM policy, and the 10-minute total lock-wait budget are unchanged. The only timeout change is the 250ms sliced SQLite `BEGIN IMMEDIATE` wait that makes Ctrl+C effective.
- [ ] All three startup opens (`process.MigrateLegacyHomeWithOptions`, the no-configuration preflight `process.UpgradeStateSchema`, and `process.Open`) pass the observer through with the caller context; `tui.OpenChatSessionForProjectCards` and the unchanged `openProcessChatSession` callers all compile; `TestMigrateLegacyHomeWithOptionsForwardsSchemaObserver`, `TestUpgradeStateSchemaUpgradesDatabaseWithoutConfig` and `TestOpenForwardsSchemaObserver` each pin one of the three forwarding lines.
- [ ] The onboarding gap is closed: a home with no configuration file but an existing state database is upgraded by the preflight before the first-setup gate runs, under the startup screen and the caller's context (`TestUpgradeStateSchema*` and `TestRunStreamingTerminalUpgradesDatabaseBeforeOnboard` pass; real TTY smoke 3b shows the waiting screen under the lock and onboarding after release, with `user_version` 3 before onboarding paints). A fresh home without a database is left exactly as today: no database created, no configuration seeded, no events; a configured home never opens the database twice (`TestRunStreamingTerminalSkipsPreflightOnConfiguredHome`). The `NeedsFirstSetup` comment names the resolve that seeds the file.
- [ ] `tui.RunStartupTask`/`tui.RunStartup` render the prototype's states with the exact copy, 250ms no-flash threshold, 120ms spinner/activity tick, elapsed time, narrow-width layout (including `<58` bare fallback), deferred alternate-screen restore on every path including panic, no stdin reading, no success dwell, and an opener context that stays alive after success.
- [ ] Ctrl+C during startup cancels the context, shows the dialect/phase-truthful Canceling copy, waits for the work call to return, prints the truthful cancellation summary, and returns `tui.ErrCancelled`; it never calls `os.Exit` while the screen is active, and a SQLite lock wait returns `context.Canceled` within the sliced retry window.
- [ ] `StartupError.Error()` is produced only from `*state.SchemaMigrationError`, distinguishes SQLite rollback, MySQL/PostgreSQL partial failure (no rollback/continuation guarantee), and post-commit cleanup failure, includes the raw error and logs directory, and never adds credentials.
- [ ] All named state/TUI/process/cmd tests appear in `-v` output and pass; `go vet` exits 0; gofmt output is empty; `graph.json` is regenerated and clean against the committed file.
- [ ] Real TTY smoke shows the waiting screen under a held write lock and enters the main TUI after release with `user_version` moved 2→3 (scenario A), and smoke 3b shows the waiting screen in front of onboarding on the no-configuration home with `user_version` 2→3 before onboarding paints; or the report names the exact missing tool/blocker.
- [ ] `git status --porcelain` shows no files outside Scope; the existing 566 bullet in `plans/README.md` is updated.
- [ ] The HTML prototype path and this plan remain the design reference; no production copy drift between them.

## STOP conditions

Stop and report back (do not improvise) if:

- Any drift check path differs from the excerpts or symbols above, especially
  `migrateStateSchema`'s transaction/commit order or `migrateDialectSchema`'s
  lock/DDL order.
- The implementation would require changing migration SQL, schema versions,
  VACUUM timing, the total lock-wait budget, or database connection semantics
  to show progress. The only allowed timeout adaptation is the 250ms sliced
  SQLite `BEGIN IMMEDIATE` loop that preserves the 10-minute total wait and
  lets `ctx` cancel between attempts.
- The state observer cannot be called without blocking migration or without
  racing the UI; do not add sleeps or unbounded waits to make it appear.
- The startup screen cannot restore the terminal on a path (cancellation,
  error, panic, resize, or handoff) without changing `tui.Run`'s main loop
  contract; report the conflict instead of rewriting the main TUI.
- The existing `launchCaret` interrupt handler still calls `os.Exit` while
  the startup screen is in the alternate screen; fix the handoff in
  `cmd/forebrain/interactive.go`, and stop if the fix needs an out-of-scope
  file.
- SQLite cancellation/rollback behavior differs from the existing transaction
  contract, or MySQL/PostgreSQL failure/cancellation copy would claim a
  rollback or guaranteed continuation that the code cannot guarantee.
- The no-configuration preflight would have to create the configuration file
  or the database, call `openStateForWrite`, or change what the first-setup
  gate or onboarding judge, to bring the schema current; report the conflict
  instead of seeding anything.
- A verification command fails twice after a reasonable, in-scope fix
  attempt, or the real TTY smoke cannot be run and no honest blocker can be
  recorded.

## Maintenance notes

- Future migrations added to `stateSchemaMigrations` automatically get the
  Upgrading step event; no per-migration label is needed. If future work needs
  per-migration human labels, add them to the migration struct and update the
  copy contract rather than guessing labels in the UI.
- The 250ms threshold and 120ms tick are tuning constants; keep the threshold
  low enough that a real migration shows quickly but high enough that a
  normal current-version startup never flashes the alternate screen.
- The legacy-home preflight (`MigrateLegacyHomeWithOptions`, or
  `UpgradeStateSchema` when the home has no configuration file) and the later
  session open are two separate startup phases because onboarding may sit
  between them. Do not merge them into one long-lived alternate screen unless
  onboarding stops being interactive. Onboarding has taken the terminal before
  its usage-prefetch `process.StateDB` call, which is why the schema is brought
  current before the first-setup gate instead of observed inside the wizard
  (revision 2 closed that gap; it is no longer an accepted one). Any new
  writable open that can run before `tui.Run` must be placed after that
  preflight or get its own observed phase; do not add one to onboarding.
- `UpgradeStateSchema` recognises "a database exists" by `os.Stat` on the
  home's SQLite file, the same decision `ComposedStartupConfig` makes. A
  `database.url` only comes from a configuration file, and a configuration
  file is exactly what makes the legacy path open the database instead, so in
  the launch the preflight only ever meets the home's own SQLite file; the
  URL branch stays so the function remains correct if a caller hands it a
  configured home.
- If `tui.Run` ever starts owning the alternate screen before session open,
  revisit `RunStartup`'s separate alt-screen entry/exit rather than letting two
  owners race it.
- Do not add fake percentages or ETA to the activity line. The single
  migration transaction does not expose row-level progress; the phase rail,
  step count, and elapsed time are the honest contract.
- The SQLite lock-acquisition helper must keep the total wait budget at 10
  minutes and must not change post-acquisition `VACUUM` or rollback semantics;
  if SQLite busy handling changes upstream, re-test
  `TestSchemaMigrationProgressLockWaitCancel` and the real TTY lock smoke.
- Reviewers should scrutinize the startup interrupt-context lifetime (never
  canceled on success), the caret hide/restore ordering, all alternate-screen
  exit paths and summary byte order, the SQLite/materialized `VACUUM`
  post-commit flag, and the no-blocking invariant of the state observer.

## Review record

- **Gate state (read this first)**: the two header lines above ("Review
  rounds" / "Last review conclusion") are stamped by the engine from its own
  native review events and always read `0` / `none` for reviews dispatched as
  plain subagents; this record is the authority. Revision 2 (onboarding gap
  closure): cold read APPROVE with G1–G5 closed; final verification gate
  **PASS** with H1–H5 (all low) folded in below. **Cleared for `execute`.**

- **Baseline / drift**: planned at `1693708b`; source drift check over every
  in-scope existing path was empty; only `plans/README.md` and the two new
  `plans/566-*` files are present.
- **Independent cold read (round 1, `plan`, DeepSeek-Flash)**: `VERDICT:
  REVISE`, findings F1–F12. All were vetted against the sources and fixed. The
  substantive fixes were: cover the earlier `interactiveMigrateLegacyHome →
  MigrateLegacyHome → StateDB/openStateForWrite` writable open with context
  and observer; slice SQLite's `BEGIN IMMEDIATE` busy wait into 250ms
  cancellable attempts while preserving the 10-minute budget; keep the
  existing `openProcessChatSession` signature and add an observed variant;
  remove the escaped `-run` regex; add `graph.json` to Scope; align the 250ms
  Opening/Checking state machine, seams, copy, and prototype; make
  MySQL/PostgreSQL cancellation/failure copy non-rollback; introduce
  `state.SchemaMigrationError`; correct line citations, color roles, and
  deferred panic-safe terminal restore.
- **Same-reviewer finding closure**: F1–F12 all `CLOSED`; direct regressions
  R1–R4 (prototype timeout note, drift-check file list, raw-output truncation,
  `upgradeStarted` guard) were fixed and rechecked: R1–R4 all `CLOSED`,
  `VERDICT: APPROVE`.
- **Final verification gate round 1 (new `verification` reviewer,
  DeepSeek-Flash)**: `VERDICT: FAIL`, findings F1–F13. All were fixed:
  dynamic 250ms pragma via `fmt.Sprintf` keeps the SQLite snapshot literal
  unchanged; startup context is no longer canceled on success and
  `stopStartupSignals` detaches SIGINT without canceling so
  `StartPeers`/`StartBrowser` survive; nil `cmd.Context()` is normalized;
  `SchemaPhaseReady` resets the display after schema open; onboarding writable
  opens are recorded as an explicit accepted gap; the lock-wait test cancels
  asynchronously; every post-version event carries base fields; `<58` columns
  fall back to bare lines with 40/50-column tests; `hideLaunchCaret` no longer
  owns SIGINT; cancellation summary is written after `restoreScreen`; `Fresh`
  distinguishes database creation from upgrade; the TTY smoke uses
  `mktemp`/isolated port/session; README instructions target the existing 566
  bullet.
- **Final verification gate round 2 (new `verification` reviewer,
  DeepSeek-Flash)**: `VERDICT: PASS`, `FINDINGS: NONE`. Checked baseline drift,
  snapshot compatibility, context lifetime, nil-context handling, Ready/Fresh
  state, copy table 12/12 against the prototype, JS syntax/DOM geometry at
  120×32, 80×24, and 68×24, command syntax, and smoke recipe against
  `.forebrain/skills/run-forebrain/driver.sh`.
- **Checks run**: prototype inline JS `node --check` and Node DOM harness at
  120×32, 80×24, and 68×24; local Playwright state/size/dark-light traversal
  with no page errors or overflow; baseline `pkg/architecture` test and
  `TestSavepointLedgerMigrationFromV2` pass. Implementation tests were not run
  because this is a plan-only change and no source was edited; the executor
  must run all commands in "Commands you will need".
- **Revision 2 (2026-12-24, owner ruling: the onboarding gap must be closed,
  and any other gap or adjacent defect found goes into this cycle)**. The
  revision-1 "accepted gap" was reproduced on the baseline binary (home
  with only an outdated `state/forebrain.state.sqlite`, write lock held:
  **0 non-blank lines** at t+3s; the onboarding page only after release) and
  closed in-plan: the no-configuration schema preflight (`UpgradeStateSchema`,
  Step 3b) runs inside the first startup phase before the first-setup gate
  (Step 5 item 3), with its tests (Step 6, 9–12 and two cmd tests) and smoke
  3b; the stale `NeedsFirstSetup` comment is corrected in the same step.
  - Independent cold read (round 1, `plan`, glm-5.4): `VERDICT: REVISE`,
    findings G1–G5, all evidence-backed and all fixed: G1 macOS
    `/usr/bin/sqlite3` 3.43.2 cannot rewind this schema (`incomplete input`
    on `fb_rewinds`) and `VACUUM INTO` yields a rollback-journal file that
    cannot turn WAL under a held lock → sqlite3 picker by real-DDL probe,
    `rewound` hard verification, `journal=wal` precondition, `BAD`/empty
    picker is STOP; G2 the 3b fixture carried the gateway's configuration
    sections so onboarding would never appear → `DELETE FROM fb_config;
    DELETE FROM fb_llm_models`, `sections=0` precondition, trust prompt is
    a fixture failure; G3 two test descriptions used a four-argument
    `OpenStateFromHome` → `OpenStateFromHomeWithOptions`; G4 `return
    db.Close()` could surface a close error after a committed upgrade →
    `defer db.Close()` like the legacy path; G5 the cmd tests must start
    from `stubInteractiveLaunch(t)` and set a buffer output.
  - Same-reviewer closure (glm-5.4): G1–G5 all `CLOSED`, `VERDICT:
    APPROVE`, no new findings. Re-verified on this machine: the picker
    block runs in plain bash and selects homebrew 3.53.0; `rewound` prints
    `ok` for a complete v2 and `BAD` for v3, half-rewound and re-stamped
    files on both sqlite versions; the 3b build block yields `rewind: ok
    journal=wal sections=0`; the baseline binary blocks on that fixture
    under the lock (0 lines at t+3/6s, `user_version` 2) and shows
    `Welcome to Forebrain Harness` with `user_version` 3 after release.
  - Final verification gate (new `verification` reviewer, glm-5.4):
    `VERDICT: PASS`, findings H1–H5, all low and all folded in: H1 four
    load-bearing sources were missing from the drift list
    (`pkg/state/schema_migrations_test.go`, `pkg/home/data.go`,
    `pkg/config/file_keys.go`, `pkg/state/schema.sql`) → added to both
    commands; H2 test 11 must not assert `FromVersion 3` on `checking`
    (emitted before the version is read) → wording fixed; H3 the
    `process.Open` forwarding line had no named test → test 13
    `TestOpenForwardsSchemaObserver` added and named in Done criteria; H4
    the gateway seeds 11 `fb_config` rows (not 12) and an outdated copy with
    rows reaches onboarding on the baseline only via the read-only refusal →
    3b text corrected; H5 the smoke left `$WORK` (~160 MB) and the probe
    directory behind → both removed. The gate also compiled Step 1 +
    Step 3b over the real packages with `go build -overlay` (`go vet` exit 0;
    probe tests: no configuration file or database created, `%w` chain
    intact, canceled context honored, server URL and bad YAML paths
    truthful) and ran both smoke fixtures on the baseline binary.

## Implementation record

- **Verdict**: APPROVE after one revision round (advisor review, 2026-12-24).
- **Executor**: `zhipuai/glm-5.3-flash@max`, isolated worktree
  `.worktrees/execute-566`, branch `execute-566` from `1693708b`; 7 commits
  `e741cc41` (state) · `a05bf2e6` (process) · `0581597f` (tui) · `e505c426`
  (cmd) · `15ad527d` (graph) · `b938b93f` (fix: wrapped path kept its
  leading separator) · `09fe6dfd` (graph regenerated after that fix — the
  revision round). 18 files, +3170/−139, all in Scope. Landed on `dev` by
  `git merge --ff-only` (`1693708b..09fe6dfd`); worktree and branch removed;
  not pushed.
- **Revision round**: the committed `graph.json` was stale against HEAD
  (regenerated in `15ad527d`, then `b938b93f` changed `pkg/tui` by +7 LOC);
  a fresh `scripts/package-graph.sh` showed one hunk, which CI's
  regenerate-and-diff rejects. Fixed in `09fe6dfd`; after it, regeneration
  is byte-identical.
- **Documented deviations, accepted**: Steps 1+2 share one commit (Step 1
  does not compile without Step 2's signature); the pre-existing
  single-caller `createDialectSchema` was folded into `migrateDialectSchema`
  so per-statement `creating` events can be emitted (its "not transactional
  / migration lock" comment moved with it); `TestSchemaMigrationProgressCancelRollback`
  asserts the carried event is `upgrading` or `verifying` — go-sqlite3's
  exec path races `sqlite3_interrupt`, so the fast `ALTER TABLE` steps
  complete and the canceled context is honored at the foreign-key check
  (30/30 runs deterministic); the free-pages case is its own named test
  (`TestSchemaMigrationProgressSQLiteFreePages`); the `ready` event carries
  `Step` 0 (only `verifying` pins the step); `graph.json` also carries the
  baseline's own staleness (`pkg/browser` missing from the committed graph,
  stale LOC elsewhere) because CI only accepts the script's output.
- **Advisor's own verification, in the worktree**: `gofmt -l cmd pkg
  third_party plugins` empty; `CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0;
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state
  ./pkg/process ./pkg/tui ./cmd/forebrain ./pkg/architecture -count=1` →
  all five `ok`; every named test green in `-v` (tests that launch with a
  bare `cobra.Command` print their `--- PASS` after the caret bytes on the
  same line — pre-existing, grep with `PASS: Test` not `^--- `);
  `scripts/package-graph.sh` then `git diff --exit-code -- pkg/architecture/testdata/graph.json`
  → exit 0; `git status --porcelain` empty; every commit footer
  `Executed-by: zhipuai/glm-5.3-flash@max`, titles pass
  `scripts/check-commit-message.sh`.
- **Real TTY, built from the worktree with `driver.sh build`/`serve reply`
  (120×32, isolated home/port)**: scenario A — seeded home rewound to v2
  (`rewind: ok journal=wal`, picker chose homebrew sqlite3 3.53.0), lock
  held: t+2s the startup card with `Waiting for database access`, rail
  `⠼ Check ○ Upgrade ○ Verify`, activity line, `Elapsed 1s`, `ctrl+c
  cancel`, 15 non-blank lines, `user_version` 2; released: t+7s the main
  TUI's `Trust this folder?`, `user_version` 3, `tui.err` empty. Scenario
  3b — no-configuration `home2` (`sections=0`, only `state/`): locked t+2s
  the same Waiting card (the baseline showed 0 lines here), `user_version`
  2 and no `forebrain.yaml` yet; released t+7s onboarding's `Welcome to
  Forebrain Harness` / `Step 1 of 9`, `user_version` 3, `forebrain.yaml`
  seeded afterwards. Ctrl+C — with the Waiting card visible and the lock
  held, `tmux send-keys C-c`: the process left within ~0.3s, the normal
  screen shows `Startup canceled.` and `EXIT=0`, the wrapper shell's prompt
  follows (terminal restored), `user_version` still 2, `tui.err` empty.
  SGR on the locked frame: active marker `38;5;117` (×3), track `38;5;238`
  (×2); every other color is the existing adaptive banner palette (truecolor
  under this tmux).
- **Behavior notes**: a Ctrl+C before the TUI now ends the launch with
  `tui.ErrCancelled` (exit status 0, silent) instead of `os.Exit(130)`; inside
  raw-mode onboarding Ctrl+C was already a key path. MySQL/PostgreSQL event
  sequences compile and are shaped by the code, but no
  `FOREBRAIN_TEST_DATABASE_URL` server was available: only SQLite ran.
- **Main tree after the merge** (`go clean -cache`, cold): `gofmt` empty,
  `go vet` exit 0, full `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test
  -tags fts5 ./... -count=1` → every package `ok` except one failure in an
  unrelated pre-existing test, `pkg/process` `TestLSPRecommendationPublishedToSurface`
  (`Mode: install`, want `enable`): `pkg/lsp/detect.go`'s `gopls version`
  probe has a 3-second timeout and a timeout counts as "not installed"; under
  the cold-cache parallel load it expired. It passes 5/5 idle and the package
  is `ok` alone; 566 touched no `pkg/lsp` code. Per the owner's
  no-loose-ends rule the test was then made deterministic in
  `76b47a2d` (`test(process): keep the gopls recommendation test off the
  version probe`, test-only, landed on `dev` by ff-only after review): the
  test primes `<agent workspace>/state/lsp/detect.json` through the
  production `lsp.Detect` with no `VersionArgs` — the same PATH walk, so the
  entry is keyed by the path the manager's detection resolves — and the
  manager's detection answers from that cache instead of exec'ing the
  (fake) `gopls version`. Reviewer's own run: idle ×20 `ok`, ×20 under one
  `yes` hog per CPU `ok`, `pkg/process` and `pkg/lsp` suites `ok`, gofmt
  empty, vet 0. It was the only test whose pass/fail depended on that probe
  (`pkg/lsp/control_test.go` asserts enable-mode against a fake server).
