// Command reset-state-baseline is the one-time ops script of plan 521E's v0
// schema baseline reset (owner ruling 2026-12-16). It is deliberately not a
// production migration: pkg/state carries no code for this, and once the
// baseline is v0 the binary itself refuses a database stamped above 0 with
// ErrStateSchemaNewer until this script has run once.
//
// It opens a state database and empties the session, run, history and derived
// tables — history written before the structured card facts is not migrated,
// the install starts clean on the new schema — drops the withdrawn 521D
// backfill marker table when one is left behind, and stamps the schema
// version back to 0. The configuration tables (fb_projects,
// fb_project_channels, fb_config, fb_llm_models, fb_env_vars, fb_mcp_oauth,
// fb_cron_jobs) keep every row.
//
// Usage, run from the repository root with the same build tags as the binary
// so SQLite has FTS5 (back the database up first; stop forebrain while it
// runs):
//
//	CGO_ENABLED=1 go run -tags fts5 ./scripts/reset-state-baseline.go <state-db-path>
//	CGO_ENABLED=1 go run -tags fts5 ./scripts/reset-state-baseline.go mysql://user:pass@host:3306/dbname
//	CGO_ENABLED=1 go run -tags fts5 ./scripts/reset-state-baseline.go postgres://user:pass@host:5432/dbname
//
// A SQLite state database lives at <forebrain home>/state/forebrain.state.sqlite
// (usually ~/.forebrain/state/forebrain.state.sqlite). The script prints what
// it deleted, dropped, stamped and kept, and exits non-zero if any wiped table
// still holds rows afterwards.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

// baselineVersion is pkg/state's stateSchemaVersion: the facts-only schema.
const baselineVersion = 0

// wipedTables are the session, run, history and derived tables the reset
// empties, children before parents so a server enforcing foreign keys deletes
// cleanly. The configuration tables — fb_projects, fb_project_channels,
// fb_config, fb_llm_models, fb_env_vars, fb_mcp_oauth, fb_cron_jobs — are not
// touched.
var wipedTables = []string{
	"fb_run_waits",
	"fb_session_events",
	"fb_llm_attempts",
	"fb_task_executions",
	"fb_tasks",
	"fb_artifacts",
	"fb_memory_stage1_outputs",
	"fb_file_read_states",
	"fb_files",
	"fb_file_changes",
	"fb_rewinds",
	"fb_session_ui_state",
	"fb_session_model_state",
	"fb_session_permission_state",
	"fb_session_image_refusals",
	"fb_session_prompt_state",
	"fb_actions",
	"fb_messages",
	"fb_runs",
	"fb_sessions",
	"fb_run_owners",
	"fb_leases",
	"fb_memory_jobs",
	"fb_memory_index_files",
	"fb_memory_fts",
	"fb_cron_runs",
	"fb_heartbeats",
	"fb_migration_units",
	"output_records",
}

// droppedTables are tables the v0 schema no longer declares; the reset drops
// them when an older database still carries one.
var droppedTables = []string{"fb_state_backfills"}

// keptTables are the configuration tables the reset must leave whole; they are
// only read, to report the rows preserved.
var keptTables = []string{
	"fb_projects",
	"fb_project_channels",
	"fb_config",
	"fb_llm_models",
	"fb_env_vars",
	"fb_mcp_oauth",
	"fb_cron_jobs",
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: reset-state-baseline <state-db-path | mysql://... | postgres://...>")
		os.Exit(2)
	}
	ctx := context.Background()
	db, dialect, err := openTarget(strings.TrimSpace(os.Args[1]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "connect to %s state database: %v\n", dialect, err)
		os.Exit(1)
	}
	if err := reset(ctx, db, dialect); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// openTarget opens the state database the argument names: a SQLite file path,
// or a mysql:// or postgres:// URL with the same shape database.url takes.
func openTarget(target string) (*sql.DB, string, error) {
	switch {
	case strings.HasPrefix(target, "mysql://"):
		cfg, err := mysqlConfigFromURL(target)
		if err != nil {
			return nil, "", err
		}
		connector, err := mysql.NewConnector(cfg)
		if err != nil {
			return nil, "", fmt.Errorf("open mysql: %w", err)
		}
		return sql.OpenDB(connector), "mysql", nil
	case strings.HasPrefix(target, "postgres://"), strings.HasPrefix(target, "postgresql://"):
		db, err := sql.Open("pgx", target)
		return db, "postgres", err
	default:
		abs, err := filepath.Abs(target)
		if err != nil {
			return nil, "", err
		}
		if _, err := os.Stat(abs); err != nil {
			return nil, "", fmt.Errorf("state database %s: %w", abs, err)
		}
		p := filepath.ToSlash(abs)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		u := url.URL{Scheme: "file", Path: p, RawQuery: "_busy_timeout=5000&_foreign_keys=1"}
		db, err := sql.Open("sqlite3", u.String())
		return db, "sqlite", err
	}
}

// mysqlConfigFromURL turns a mysql:// URL into the driver's configuration with
// the store's session settings: byte-exact text comparison, no time parsing,
// one statement per round trip, READ COMMITTED.
func mysqlConfigFromURL(target string) (*mysql.Config, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, fmt.Errorf("parse mysql URL: %w", err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if name == "" {
		return nil, fmt.Errorf("mysql URL names no database")
	}
	cfg := mysql.NewConfig()
	cfg.Net = "tcp"
	cfg.Addr = u.Host
	if u.Port() == "" {
		cfg.Addr = u.Host + ":3306"
	}
	if u.User != nil {
		cfg.User = u.User.Username()
		cfg.Passwd, _ = u.User.Password()
	}
	cfg.DBName = name
	cfg.ParseTime = false
	cfg.InterpolateParams = true
	cfg.MultiStatements = false
	if err := cfg.Apply(mysql.Charset("utf8mb4", "utf8mb4_bin")); err != nil {
		return nil, fmt.Errorf("open mysql: %w", err)
	}
	return cfg, nil
}

// reset empties the wiped tables, drops the stale marker tables, stamps the
// baseline version and reports what each step did.
func reset(ctx context.Context, db *sql.DB, dialect string) error {
	before, err := readSchemaVersion(ctx, db, dialect)
	if err != nil {
		return err
	}
	existing, err := existingTables(ctx, db, dialect)
	if err != nil {
		return err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, table := range wipedTables {
		if !existing[strings.ToLower(table)] {
			continue
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM `+table)
		if err != nil {
			if strings.Contains(err.Error(), "no such module: fts5") {
				return fmt.Errorf("empty %s: %w — rerun with -tags fts5 so the linked SQLite has FTS5", table, err)
			}
			return fmt.Errorf("empty %s: %w", table, err)
		}
		deleted, _ := result.RowsAffected()
		fmt.Printf("deleted %d rows from %s\n", deleted, table)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit the emptied tables: %w", err)
	}

	for _, table := range droppedTables {
		if !existing[strings.ToLower(table)] {
			continue
		}
		if _, err := db.ExecContext(ctx, `DROP TABLE IF EXISTS `+table); err != nil {
			return fmt.Errorf("drop %s: %w", table, err)
		}
		fmt.Printf("dropped table %s\n", table)
	}

	if err := writeSchemaVersion(ctx, db, dialect, baselineVersion); err != nil {
		return err
	}
	after, err := readSchemaVersion(ctx, db, dialect)
	if err != nil {
		return err
	}
	fmt.Printf("schema version %d -> %d\n", before, after)

	for _, table := range wipedTables {
		if !existing[strings.ToLower(table)] {
			continue
		}
		var rows int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&rows); err != nil {
			return fmt.Errorf("count %s: %w", table, err)
		}
		if rows != 0 {
			return fmt.Errorf("%s still holds %d rows after the reset", table, rows)
		}
	}
	fmt.Printf("every wiped table holds 0 rows\n")

	for _, table := range keptTables {
		if !existing[strings.ToLower(table)] {
			continue
		}
		var rows int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&rows); err != nil {
			return fmt.Errorf("count %s: %w", table, err)
		}
		fmt.Printf("kept %d rows in %s\n", rows, table)
	}
	return nil
}

// existingTables reads the tables the connected database holds. Table names
// are keyed lower-cased so a server's case folding cannot hide one.
func existingTables(ctx context.Context, db *sql.DB, dialect string) (map[string]bool, error) {
	var query string
	switch dialect {
	case "sqlite":
		query = `SELECT name FROM sqlite_master WHERE type='table'`
	case "mysql":
		query = `SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE()`
	case "postgres":
		query = `SELECT tablename FROM pg_catalog.pg_tables WHERE schemaname = current_schema()`
	default:
		return nil, fmt.Errorf("unsupported dialect %q", dialect)
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list %s tables: %w", dialect, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[strings.ToLower(name)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// readSchemaVersion reads the version stamp: SQLite's PRAGMA user_version, or
// the fb_schema_version row on the two servers.
func readSchemaVersion(ctx context.Context, db *sql.DB, dialect string) (int, error) {
	if dialect == "sqlite" {
		var version int
		if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return 0, fmt.Errorf("read schema version: %w", err)
		}
		return version, nil
	}
	var version int64
	if err := db.QueryRowContext(ctx, `SELECT version FROM fb_schema_version LIMIT 1`).Scan(&version); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return int(version), nil
}

// writeSchemaVersion stamps version into the database: SQLite's PRAGMA
// user_version, or the single fb_schema_version row on the two servers.
func writeSchemaVersion(ctx context.Context, db *sql.DB, dialect string, version int) error {
	if dialect == "sqlite" {
		if _, err := db.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
			return fmt.Errorf("stamp schema version: %w", err)
		}
		return nil
	}
	placeholder := "?"
	if dialect == "postgres" {
		placeholder = "$1"
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM fb_schema_version`); err != nil {
		return fmt.Errorf("clear schema version: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO fb_schema_version (version) VALUES (`+placeholder+`)`, version); err != nil {
		return fmt.Errorf("stamp schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema version: %w", err)
	}
	return nil
}
