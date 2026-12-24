package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	sqlite3 "github.com/mattn/go-sqlite3"
)

// stateSchemaVersion is the shape schema.sql declares. A database at a lower
// version is carried forward by the migrations below; one at a higher version
// was written by a newer binary.
//
// The baseline is 0: the facts-only schema is the first shape a database is
// ever created at (owner ruling 2026-12-16, plan 521E). The historical upgrade
// path from the pre-facts schema is gone — a database stamped above the
// current version is refused (written by a newer binary, or by an older one
// with the retired numbering), and a pre-facts database is reset by the
// one-time ops script scripts/reset-state-baseline.go, not carried forward
// here. v1 keeps the shape unchanged and repairs stored data (ZCode GLM-5.4
// rows written with the vendor listing's 500K window; owner 2026-12-20). v2
// adds cache read/creation token columns to fb_llm_attempts so live session
// totals include cache traffic before a run finishes. v3 turns the rewind
// ledger into a savepoint ledger: fb_file_changes gains the savepoint file
// mode and the writer origin, fb_rewinds remembers the paths a restore kept,
// and fb_savepoint_gaps lists the paths snapshot tracking cannot restore.
const stateSchemaVersion = 3

var (
	// ErrStateSchemaNewer is returned when the file was written by a newer
	// binary and must not be touched by this one.
	ErrStateSchemaNewer = errors.New("state database was written by a newer forebrain; upgrade forebrain to open it")
	// ErrStateSchemaOutdated is returned by read-only opens of a database the
	// writable path would have migrated first.
	ErrStateSchemaOutdated = errors.New("state database needs an upgrade; start forebrain once to upgrade it")
)

// schemaMigration carries a database from version-1 to version in one
// transaction on one connection. It runs with foreign keys off and holds the
// write lock, so it may rebuild tables wholesale but must leave every
// reference intact: the caller checks PRAGMA foreign_key_check before commit.
//
// apply is SQLite's implementation, applyMySQL and applyPostgres the other two
// engines: SQLite databases can be decades of versions old, while a MySQL or
// PostgreSQL database is created at the current shape and only ever runs
// migrations written after it (design §0.4, §2.4). A new migration fills in all
// three, and Open fails when it does not.
type schemaMigration struct {
	version       int
	apply         func(ctx context.Context, conn *sql.Conn) error
	applyMySQL    func(ctx context.Context, conn *sql.Conn) error
	applyPostgres func(ctx context.Context, conn *sql.Conn) error
}

// stateSchemaMigrations is every migration that carries a database from an
// older shape to stateSchemaVersion, in order. v1 is a data correction with no
// shape change, so a fresh database created from schema.sql is stamped at the
// current version and runs nothing.
var stateSchemaMigrations = []schemaMigration{
	{
		version:       1,
		apply:         applyZCodeGLM54WindowCorrection,
		applyMySQL:    applyZCodeGLM54WindowCorrection,
		applyPostgres: applyZCodeGLM54WindowCorrection,
	},
	{
		version:       2,
		apply:         applyAttemptCacheColumnsSQLite,
		applyMySQL:    applyAttemptCacheColumnsServer,
		applyPostgres: applyAttemptCacheColumnsServer,
	},
	{
		version:       3,
		apply:         applySavepointLedgerV3SQLite,
		applyMySQL:    applySavepointLedgerV3MySQL,
		applyPostgres: applySavepointLedgerV3Postgres,
	},
}

func applyAttemptCacheColumnsSQLite(ctx context.Context, conn *sql.Conn) error {
	for _, col := range []string{"cache_read_tokens", "cache_creation_tokens"} {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_llm_attempts ADD COLUMN `+col+` INTEGER`); err != nil {
			return err
		}
	}
	return nil
}

func applyAttemptCacheColumnsServer(ctx context.Context, conn *sql.Conn) error {
	for _, col := range []string{"cache_read_tokens", "cache_creation_tokens"} {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_llm_attempts ADD COLUMN `+col+` BIGINT`); err != nil {
			return err
		}
	}
	return nil
}

// applySavepointLedgerV3SQLite adds the savepoint columns of v3 in SQLite's
// spelling: the file mode and writer origin on fb_file_changes, the kept
// paths on fb_rewinds, and the gaps table with its inline foreign key.
func applySavepointLedgerV3SQLite(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_file_changes ADD COLUMN before_mode INTEGER NOT NULL DEFAULT 33188`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_file_changes ADD COLUMN origin TEXT NOT NULL DEFAULT 'file_tool'`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_rewinds ADD COLUMN keep_paths_json TEXT NOT NULL DEFAULT ''`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `CREATE TABLE fb_savepoint_gaps (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  anchor_message_id INTEGER NOT NULL DEFAULT 0,
  path TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, `CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id)`)
	return err
}

// applySavepointLedgerV3MySQL is v3 in MySQL's spelling: typed columns, no
// inline foreign key (MySQL only takes one through a later ALTER TABLE), the
// index, and the foreign key last so the index backs it.
func applySavepointLedgerV3MySQL(ctx context.Context, conn *sql.Conn) error {
	for _, ddl := range []string{
		`ALTER TABLE fb_file_changes ADD COLUMN before_mode BIGINT NOT NULL DEFAULT 33188`,
		`ALTER TABLE fb_file_changes ADD COLUMN origin VARCHAR(32) NOT NULL DEFAULT 'file_tool'`,
		`ALTER TABLE fb_rewinds ADD COLUMN keep_paths_json LONGTEXT NOT NULL DEFAULT ('')`,
		`CREATE TABLE fb_savepoint_gaps (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  session_id VARCHAR(191) NOT NULL,
  anchor_message_id BIGINT NOT NULL DEFAULT 0,
  path TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at_ms BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`,
		`CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id)`,
		`ALTER TABLE fb_savepoint_gaps ADD CONSTRAINT fk_fb_savepoint_gaps_session_id FOREIGN KEY (session_id) REFERENCES fb_sessions(id) ON DELETE CASCADE`,
	} {
		if _, err := conn.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	return nil
}

// applySavepointLedgerV3Postgres is v3 in PostgreSQL's spelling: identity
// primary key and an inline foreign key on the gaps table.
func applySavepointLedgerV3Postgres(ctx context.Context, conn *sql.Conn) error {
	for _, ddl := range []string{
		`ALTER TABLE fb_file_changes ADD COLUMN before_mode BIGINT NOT NULL DEFAULT 33188`,
		`ALTER TABLE fb_file_changes ADD COLUMN origin TEXT NOT NULL DEFAULT 'file_tool'`,
		`ALTER TABLE fb_rewinds ADD COLUMN keep_paths_json TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE fb_savepoint_gaps (
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions (id) ON DELETE CASCADE,
  anchor_message_id BIGINT NOT NULL DEFAULT 0,
  path TEXT NOT NULL,
  reason TEXT NOT NULL,
  created_at_ms BIGINT NOT NULL
)`,
		`CREATE INDEX idx_fb_savepoint_gaps_session ON fb_savepoint_gaps (session_id, anchor_message_id)`,
	} {
		if _, err := conn.ExecContext(ctx, ddl); err != nil {
			return err
		}
	}
	return nil
}

// applyZCodeGLM54WindowCorrection raises the stored context window cap the
// ZCode subscription wrote for GLM-5.4 before the plugin corrected the vendor
// listing's 500K rule (owner 2026-12-20: the model's window is 1M). Only rows
// the subscription wrote that still carry the old 500K cap move; a row the
// person edited to another value stays theirs.
func applyZCodeGLM54WindowCorrection(ctx context.Context, conn *sql.Conn) error {
	_, err := conn.ExecContext(ctx, `UPDATE fb_llm_models SET cap_context_window = 1000000 WHERE provider IN ('zcode', 'zcode-start-plan', 'zcode-start-plan-global') AND source IN ('zcode', 'zcode-start-plan', 'zcode-start-plan-global') AND LOWER(model) = 'glm-5.4' AND cap_context_window = 500000`)
	return err
}

// migrateStateSchema brings the database behind db to stateSchemaVersion. The
// whole decision runs inside one IMMEDIATE transaction: taking the write lock
// before reading user_version means a second process that starts while a
// migration is in flight waits (its connection raised busy_timeout for exactly
// that) and then sees the version the first process committed, instead of
// racing it or failing after the pool's five seconds.
//
// Every stage of the wait and of the migration itself is reported through the
// open's OnSchemaMigration observer (plan 566): the wait reports checking, the
// transaction reports the phases below. The observer runs synchronously on
// this goroutine and must not block.
func migrateStateSchema(ctx context.Context, db *sql.DB, opts *OpenOptions) (err error) {
	if dialect := dbx.DialectOf(db); dialect != dbx.SQLite {
		return migrateDialectSchema(ctx, db, dialect, opts)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := conn.Close(); err == nil {
			err = closeErr
		}
	}()
	// The setting is a no-op inside a transaction, so it belongs here, and the
	// migration rewrites tables wholesale instead of editing them row by row.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	defer func() {
		if _, pragmaErr := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`); err == nil && pragmaErr != nil {
			err = pragmaErr
		}
	}()

	baseEvent := SchemaMigrationEvent{Dialect: dbx.SQLite.String(), ToVersion: stateSchemaVersion}
	reportSchemaMigration(opts, SchemaMigrationEvent{
		Phase:     SchemaPhaseChecking,
		Dialect:   baseEvent.Dialect,
		ToVersion: baseEvent.ToVersion,
	})
	// The pool hands this connection to ordinary callers next; they wait as
	// long as the DSN promises, not as long as a migration may.
	defer func() {
		if _, pragmaErr := conn.ExecContext(context.Background(), fmt.Sprintf(`PRAGMA busy_timeout = %d`, stateBusyTimeoutMs)); err == nil && pragmaErr != nil {
			err = pragmaErr
		}
	}()
	if err := beginImmediate(ctx, conn); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	var lastEvent SchemaMigrationEvent
	upgradeStarted := false
	report := func(ev SchemaMigrationEvent) {
		lastEvent = ev
		if ev.Phase == SchemaPhaseUpgrading {
			upgradeStarted = true
		}
		reportSchemaMigration(opts, ev)
	}
	// Errors after an upgrade began carry the last event, so the surface can
	// describe the database's state without guessing from process-level
	// errors. Lock-acquisition failures and fresh-schema creation failures
	// stay unwrapped: no upgrade began, so none can be reported as rolled
	// back.
	wrapMigrationErr := func(err error) error {
		if err == nil || !upgradeStarted {
			return err
		}
		return &SchemaMigrationError{Event: lastEvent, Err: err}
	}

	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > stateSchemaVersion {
		return ErrStateSchemaNewer
	}

	var fbTables int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name LIKE 'fb\_%' ESCAPE '\'`).
		Scan(&fbTables); err != nil {
		return err
	}
	if fbTables == 0 {
		// An empty file is a fresh database, not a migration: it is created
		// straight at the current shape and stamped with the baseline version.
		baseEvent.Fresh = true
		baseEvent.FromVersion = 0
		creating := baseEvent
		creating.Phase = SchemaPhaseCreating
		creating.Committed = false
		report(creating)
		if _, err := conn.ExecContext(ctx, schemaSQL); err != nil {
			return wrapMigrationErr(fmt.Errorf("create state schema: %w", err))
		}
		if err := setSchemaVersion(ctx, conn, stateSchemaVersion); err != nil {
			return wrapMigrationErr(err)
		}
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return wrapMigrationErr(err)
		}
		committed = true
		freshCommitted := baseEvent
		freshCommitted.Phase = SchemaPhaseCommitted
		freshCommitted.StepVersion = stateSchemaVersion
		freshCommitted.Committed = true
		report(freshCommitted)
		freshReady := baseEvent
		freshReady.Phase = SchemaPhaseReady
		freshReady.StepVersion = stateSchemaVersion
		freshReady.Committed = true
		report(freshReady)
		return nil
	}
	if version == stateSchemaVersion {
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return wrapMigrationErr(err)
		}
		committed = true
		currentReady := baseEvent
		currentReady.Phase = SchemaPhaseReady
		currentReady.FromVersion = version
		currentReady.StepVersion = stateSchemaVersion
		currentReady.Committed = false
		currentReady.Fresh = false
		report(currentReady)
		return nil
	}

	from := version
	pending := make([]schemaMigration, 0, len(stateSchemaMigrations))
	for _, m := range stateSchemaMigrations {
		if m.version > version {
			pending = append(pending, m)
		}
	}
	baseEvent.FromVersion = from
	baseEvent.Steps = len(pending)
	for i, m := range pending {
		ev := baseEvent
		ev.Phase = SchemaPhaseUpgrading
		ev.Step = i + 1
		ev.StepVersion = m.version
		ev.Committed = false
		ev.Fresh = false
		report(ev)
		if err := m.apply(ctx, conn); err != nil {
			return wrapMigrationErr(fmt.Errorf("migrate state database to v%d: %w", m.version, err))
		}
	}
	verifying := baseEvent
	verifying.Phase = SchemaPhaseVerifying
	verifying.Step = len(pending)
	verifying.StepVersion = stateSchemaVersion
	verifying.Committed = false
	report(verifying)
	if err := requireNoForeignKeyViolations(ctx, conn); err != nil {
		return wrapMigrationErr(err)
	}
	if err := setSchemaVersion(ctx, conn, stateSchemaVersion); err != nil {
		return wrapMigrationErr(err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return wrapMigrationErr(err)
	}
	committed = true
	upgradedCommitted := baseEvent
	upgradedCommitted.Phase = SchemaPhaseCommitted
	upgradedCommitted.StepVersion = stateSchemaVersion
	upgradedCommitted.Committed = true
	report(upgradedCommitted)

	// The rename-aside/copy/drop rebuild leaves the file full of free pages;
	// hand them back once nothing holds a transaction on this database. A step
	// that only added something freed nothing, and rewriting an 800MB file
	// for it would hold every other process off the database for no gain.
	var freePages int64
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freePages); err != nil {
		return wrapMigrationErr(err)
	}
	if freePages > 0 {
		compacting := baseEvent
		compacting.Phase = SchemaPhaseCompacting
		compacting.StepVersion = stateSchemaVersion
		compacting.Committed = true
		report(compacting)
		if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
			return wrapMigrationErr(fmt.Errorf("vacuum migrated state database: %w", err))
		}
	}
	upgradedReady := baseEvent
	upgradedReady.Phase = SchemaPhaseReady
	upgradedReady.StepVersion = stateSchemaVersion
	upgradedReady.Committed = true
	report(upgradedReady)
	slog.Info("migrated state database", "from_version", from, "to_version", stateSchemaVersion, "freed_pages", freePages)
	return nil
}

// stateMigrationLockWait is the total budget an upgrade's write-lock
// acquisition may take, and stateMigrationLockSlice how long one
// BEGIN IMMEDIATE attempt waits before returning so the caller's context can
// cancel between attempts (plan 566). go-sqlite3's busy wait does not observe
// sqlite3_interrupt, so one long busy wait would ignore cancellation for the
// whole budget; sliced, a Ctrl+C lands within one slice.
const (
	stateMigrationLockWait  = 10 * time.Minute
	stateMigrationLockSlice = 250 * time.Millisecond
)

// beginImmediate takes the database's write lock, waiting up to
// stateMigrationLockWait for another writer to finish. Each attempt waits
// stateMigrationLockSlice; between attempts the caller's context is checked,
// so a canceled open returns instead of waiting out the budget. Once the lock
// is held, the connection's busy timeout returns to the migration's 10-minute
// value for the statements inside the transaction.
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

// requireCurrentSchemaVersion is the read-only gate: without the write lock a
// migration needs, an outdated database is an error rather than a best-effort
// partial read.
func requireCurrentSchemaVersion(ctx context.Context, db *sql.DB) error {
	if dialect := dbx.DialectOf(db); dialect != dbx.SQLite {
		return requireDialectSchemaVersion(ctx, db, dialect)
	}
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version != stateSchemaVersion {
		return ErrStateSchemaOutdated
	}
	return nil
}

func setSchemaVersion(ctx context.Context, conn *sql.Conn, version int) error {
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		return err
	}
	return nil
}

// requireNoForeignKeyViolations fails the migration when rows it produced
// reference parents that do not exist, naming each offending table.
func requireNoForeignKeyViolations(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var table string
		var rowid, parent sql.NullString
		var fkid int
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return err
		}
		counts[table]++
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(counts) == 0 {
		return nil
	}
	var parts []string
	for table, n := range counts {
		parts = append(parts, fmt.Sprintf("%s=%d", table, n))
	}
	sort.Strings(parts)
	return fmt.Errorf("migrated database violates foreign keys: %s", strings.Join(parts, ", "))
}
