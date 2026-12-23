package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// sqliteMasterRows reads the schema objects a comparison must cover, in a
// stable order, with the SQL text that says how each was created.
func sqliteMasterRows(ctx context.Context, t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(ctx, `SELECT type, name, tbl_name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var objects []string
	for rows.Next() {
		var typ, name, tbl, ddl string
		if err := rows.Scan(&typ, &name, &tbl, &ddl); err != nil {
			t.Fatal(err)
		}
		objects = append(objects, typ+" "+name+" "+tbl+" "+ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return objects
}

func requireSchemaVersion(ctx context.Context, t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var version int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != want {
		t.Fatalf("user_version = %d, want %d", version, want)
	}
}

func requireForeignKeysClean(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("PRAGMA foreign_key_check reported violations after migration")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// stampSchemaVersion writes user_version into a state file through the plain
// driver, the way an older binary left a database stamped at its own version.
func stampSchemaVersion(t *testing.T, path string, version int) {
	t.Helper()
	db, err := sql.Open(sqliteDriverName(), sqliteDataSourceForStateFile(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		t.Fatal(err)
	}
}

// TestStateOpenIsIdempotentAtCurrentVersion pins §4.5 check 5: opening a
// database already at the current version runs no DDL at all.
func TestStateOpenIsIdempotentAtCurrentVersion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	first, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := sqliteMasterRows(ctx, t, first)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := sqliteMasterRows(ctx, t, reopened)
	requireSchemaVersion(ctx, t, reopened, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, reopened)
	if len(before) != len(after) {
		t.Fatalf("reopen changed the schema: %d objects before, %d after", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("reopen changed schema object %d:\nbefore: %s\nafter:  %s", i, before[i], after[i])
		}
	}
}

// TestOpenLeavesThePoolAtTheOrdinaryBusyTimeout pins that the long lock wait
// the schema open takes for itself does not leak: the connection it used goes
// back to the pool, and the next ordinary statement must fail after the DSN's
// five seconds, not wait ten minutes behind another writer.
func TestOpenLeavesThePoolAtTheOrdinaryBusyTimeout(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "state.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var timeout int
	if err := db.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout != stateBusyTimeoutMs {
		t.Fatalf("busy_timeout after migration = %d, want %d", timeout, stateBusyTimeoutMs)
	}
}

// TestOpenRejectsStateDatabaseFromANewerBinary pins the guard on the other
// side: a file a newer binary wrote is an error, not a downgrade.
func TestOpenRejectsStateDatabaseFromANewerBinary(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "newer.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = ` + "999"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = Open(ctx, path, nil)
	if !errors.Is(err, ErrStateSchemaNewer) {
		t.Fatalf("open error = %v, want ErrStateSchemaNewer", err)
	}
}

// TestOpenRejectsStateDatabaseFromAnOlderBaseline pins the owner ruling of
// 2026-12-16: the schema baseline is v0, so a database stamped above it was
// written by an older binary and is refused rather than carried forward. The
// one-time way back to v0 is scripts/reset-state-baseline.go.
func TestOpenRejectsStateDatabaseFromAnOlderBaseline(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "older.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stampSchemaVersion(t, path, 40)

	_, err = Open(ctx, path, nil)
	if !errors.Is(err, ErrStateSchemaNewer) {
		t.Fatalf("open error = %v, want ErrStateSchemaNewer", err)
	}
}

// TestReadOnlyOpenRejectsOutdatedSchema pins the read-only gate: without the
// write lock a migration needs, a database at another version is refused
// rather than read partially.
func TestReadOnlyOpenRejectsOutdatedSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stampSchemaVersion(t, path, 40)

	_, err = Open(ctx, path, &OpenOptions{ReadOnly: true})
	if !errors.Is(err, ErrStateSchemaOutdated) {
		t.Fatalf("read-only open error = %v, want ErrStateSchemaOutdated", err)
	}
}

// TestConcurrentSequenceAppendsDoNotDuplicateRows pins R2/D6: two writers
// reconciling the same run's message list against the same session must not
// both append the computed suffix. The read-plan-write reconciliation runs in
// one IMMEDIATE transaction, so the second writer plans against what the first
// committed and appends nothing.
func TestConcurrentSequenceAppendsDoNotDuplicateRows(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSessionStore(db, "main")
	if _, err := store.Append(ctx, "s", "user", "seed question"); err != nil {
		t.Fatal(err)
	}
	run, err := (&RunStore{DB: db}).CreateRun(ctx, "s", "seed question")
	if err != nil {
		t.Fatal(err)
	}
	sequence := []llm.Message{
		llm.UserMessage(llm.Text("seed question")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")}),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("more")}),
	}

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.AppendMessageSequenceForRun(ctx, "s", run.ID, sequence, "m", ""); err != nil {
				t.Errorf("concurrent append: %v", err)
			}
		}()
	}
	wg.Wait()

	var visible int
	if err := db.QueryRow(`SELECT COUNT(*) FROM fb_messages WHERE session_id='s' AND visibility='visible'`).Scan(&visible); err != nil {
		t.Fatal(err)
	}
	// The seed user row plus the two assistant rows the sequence added; the
	// reconciler recognizes its own user message as already stored. A racing
	// second writer that re-appended the suffix would leave 5.
	if visible != 3 {
		t.Fatalf("visible rows after two racing reconcilers = %d, want 3 (no duplicated suffix)", visible)
	}
}

// TestConcurrentFirstMessagesNameTheSessionOnce pins R3/D7: two first user
// messages racing must leave the session named after one of them, never stuck
// on its id. The naming is a conditional update that only fires while the title
// still equals the id, so exactly one writer flips it.
func TestConcurrentFirstMessagesNameTheSessionOnce(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewSessionStore(db, "main")

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		content := fmt.Sprintf("first message %d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Append(ctx, "s", "user", content); err != nil {
				t.Errorf("concurrent first message: %v", err)
			}
		}()
	}
	wg.Wait()

	var title string
	if err := db.QueryRow(`SELECT title FROM fb_sessions WHERE id='s'`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title == "s" || title == "" {
		t.Fatalf("session title after two racing first messages = %q, want one of their derived names", title)
	}
	if want := SessionTitleFromContent("first message 0"); title != want && title != SessionTitleFromContent("first message 1") {
		t.Fatalf("session title = %q, want one of the first messages' derived names", title)
	}
}

// A v1 database (no cache columns on fb_llm_attempts) carries forward to v2
// without losing existing attempt rows, and the migrated table accepts and
// returns the new cache columns.
func TestAttemptCacheColumnsMigrationFromV1(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE fb_llm_attempts DROP COLUMN cache_read_tokens`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE fb_llm_attempts DROP COLUMN cache_creation_tokens`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stampSchemaVersion(t, path, 1)

	reopened, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("reopen at v1: %v", err)
	}
	defer reopened.Close()
	requireSchemaVersion(ctx, t, reopened, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, reopened)

	rt := &RunStore{DB: reopened}
	if err := NewSessionStore(reopened, "main").Ensure(ctx, "s-mig", "s-mig"); err != nil {
		t.Fatal(err)
	}
	run, err := rt.CreateRun(ctx, "s-mig", "after migration")
	if err != nil {
		t.Fatal(err)
	}
	in, out, cr, cw := int64(10), int64(2), int64(90), int64(5)
	if err := rt.InsertLLMAttempt(ctx, LLMAttempt{
		RunID: run.ID, Call: 1, Attempt: 1, InputTokens: &in, OutputTokens: &out,
		CacheReadTokens: &cr, CacheCreationTokens: &cw, Outcome: LLMAttemptSuccess,
	}); err != nil {
		t.Fatalf("insert attempt after v2 migration: %v", err)
	}
	rows, err := rt.ListLLMAttempts(ctx, run.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].CacheReadTokens == nil || *rows[0].CacheReadTokens != 90 ||
		rows[0].CacheCreationTokens == nil || *rows[0].CacheCreationTokens != 5 {
		t.Fatalf("migrated attempt rows = %+v, want cache 90/5", rows)
	}
}

// TestFreshStateSchemaIsAtCurrentVersion pins the baseline: a fresh state
// schema is at stateSchemaVersion whichever engine serves it — SQLite says so
// in its own PRAGMA, MySQL and PostgreSQL in the version row they are created
// with.
func TestFreshStateSchemaIsAtCurrentVersion(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	if dialect := dbx.DialectOf(db); dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	} else {
		version, err := readDialectSchemaVersion(ctx, db, dialect)
		if err != nil {
			t.Fatalf("read %s schema version: %v", dialect, err)
		}
		if version != stateSchemaVersion {
			t.Fatalf("%s schema version = %d, want %d", dialect, version, stateSchemaVersion)
		}
	}
	var rows int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_session_model_state`).Scan(&rows); err != nil {
		t.Fatalf("fresh schema has no fb_session_model_state: %v", err)
	}
}

// TestZCodeGLM54WindowCorrectionMigration repairs rows the ZCode subscription
// wrote with the vendor listing's 500K window (owner 2026-12-20: GLM-5.4's
// context window is 1M). Only subscription-written rows still carrying the old
// cap move; a hand row or another value stays unchanged.
func TestZCodeGLM54WindowCorrectionMigration(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := &LLMModelStore{DB: db}
	mk := func(provider, model, baseURL, source string, window int64) string {
		t.Helper()
		created, err := store.Create(ctx, LLMModel{
			Provider: provider, Model: model, BaseURL: baseURL, APIPath: "/v1/messages",
			Source: source, CapContextWindow: &window,
		})
		if err != nil {
			t.Fatalf("create %s/%s: %v", provider, model, err)
		}
		return created.ID
	}
	bigModel := mk("zcode-start-plan", "GLM-5.4", "https://zcode.test/plan", "zcode-start-plan", 500000)
	global := mk("zcode-start-plan-global", "GLM-5.4", "https://zcode.test/global", "zcode-start-plan-global", 500000)
	coding := mk("zcode", "GLM-5.4", "https://zcode.test/coding", "zcode", 500000)
	otherModel := mk("zcode-start-plan", "GLM-5.3", "https://zcode.test/plan", "zcode-start-plan", 500000)
	handRow := mk("zhipuai", "glm-5.4", "https://open.bigmodel.test", "", 500000)
	customWindow := mk("zcode-start-plan", "GLM-5.4", "https://zcode.test/custom", "zcode-start-plan", 250000)
	if _, err := db.Exec(`ALTER TABLE fb_llm_attempts DROP COLUMN cache_read_tokens`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`ALTER TABLE fb_llm_attempts DROP COLUMN cache_creation_tokens`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stampSchemaVersion(t, path, 0)

	reopened, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("reopen at v0: %v", err)
	}
	defer reopened.Close()
	requireSchemaVersion(ctx, t, reopened, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, reopened)
	got := &LLMModelStore{DB: reopened}
	for _, id := range []string{bigModel, global, coding} {
		row, err := got.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.CapContextWindow == nil || *row.CapContextWindow != 1000000 {
			t.Fatalf("%s/%s window = %v, want 1000000", row.Provider, row.Model, row.CapContextWindow)
		}
	}
	for id, want := range map[string]int64{otherModel: 500000, handRow: 500000, customWindow: 250000} {
		row, err := got.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if row.CapContextWindow == nil || *row.CapContextWindow != want {
			t.Fatalf("%s/%s window = %v, want unchanged %d", row.Provider, row.Model, row.CapContextWindow, want)
		}
	}
}

// TestCreateProjectCopiesTheGlobalBatchSandbox pins the copy the owner ruled on
// (plans/216 §3.6): a project takes the install's batch.sandbox_default when it
// is created, and a project that already exists keeps its own value afterwards.
func TestCreateProjectCopiesTheGlobalBatchSandbox(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "state.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewProjectStore(db, "main")
	on, off := true, false

	// The caller that knows the global value passes it in; unset takes the
	// default, which is on.
	defaulted, err := store.Create(ctx, CreateProjectInput{Name: "default", Root: t.TempDir(), ProjectType: ProjectTypeBatch})
	if err != nil {
		t.Fatalf("create with no explicit switch: %v", err)
	}
	if !defaulted.BatchSandbox {
		t.Fatal("a new batch project must start with the sandbox on")
	}
	explicit, err := store.Create(ctx, CreateProjectInput{Name: "explicit", Root: t.TempDir(), ProjectType: ProjectTypeBatch, BatchSandbox: &off})
	if err != nil {
		t.Fatalf("create with the switch off: %v", err)
	}
	if explicit.BatchSandbox {
		t.Fatal("a new batch project did not take the value it was created with")
	}
	// A second project created with the global value on changes nothing about
	// the first: the global value is a starting point, never a live override.
	if _, err := store.Create(ctx, CreateProjectInput{Name: "later", Root: t.TempDir(), ProjectType: ProjectTypeBatch, BatchSandbox: &on}); err != nil {
		t.Fatalf("create a second project: %v", err)
	}
	kept, err := store.Get(ctx, explicit.ID)
	if err != nil {
		t.Fatalf("read the existing project: %v", err)
	}
	if kept.BatchSandbox {
		t.Fatal("an existing project changed its switch")
	}
}

// TestDialectMigrationsMustImplementEveryDialect is the guard behind design
// §0.4: from the multi-database plans on, every schema migration is written
// three times. A migration a MySQL or PostgreSQL database still needs but that
// has no implementation for its engine stops the open — migrateDialectSchema
// asks this before it applies anything — instead of being skipped and leaving
// that database at the old shape while it claims the new version.
//
// stateSchemaMigrations holds real migrations now; the synthetic-table check
// below holds every future entry to the rule.
func TestDialectMigrationsMustImplementEveryDialect(t *testing.T) {
	noop := func(context.Context, *sql.Conn) error { return nil }
	migrations := []schemaMigration{
		{version: 1, apply: noop, applyMySQL: noop, applyPostgres: noop},
		{version: 2, apply: noop, applyMySQL: noop},
		{version: 3, apply: noop, applyPostgres: noop},
		{version: 4, apply: noop, applyMySQL: noop, applyPostgres: noop},
	}

	// A database at version 2 still needs 3 and 4: 3 has no MySQL half.
	if err := requireDialectMigrations(migrations, 2); err == nil {
		t.Fatal("a migration with no MySQL implementation was accepted")
	} else if !strings.Contains(err.Error(), "v3") || !strings.Contains(err.Error(), "MySQL") {
		t.Fatalf("error %q does not name the migration and the missing dialect", err)
	}
	// A database at version 1 still needs 2: no PostgreSQL half.
	if err := requireDialectMigrations(migrations, 1); err == nil {
		t.Fatal("a migration with no PostgreSQL implementation was accepted")
	} else if !strings.Contains(err.Error(), "v2") || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("error %q does not name the migration and the missing dialect", err)
	}
	// Nothing above the version is consulted: the migrations already applied
	// are history, and history stays SQLite's.
	if err := requireDialectMigrations(migrations, 4); err != nil {
		t.Fatalf("a database at the newest version was refused: %v", err)
	}
	// The real table has to satisfy this for a database at the current version.
	if err := requireDialectMigrations(stateSchemaMigrations, stateSchemaVersion); err != nil {
		t.Fatalf("the current version needs a migration without a dialect implementation: %v", err)
	}
}
