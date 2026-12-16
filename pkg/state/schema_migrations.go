package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// stateSchemaVersion is the shape schema.sql declares. A database at a lower
// version is carried forward by the migrations below; one at a higher version
// was written by a newer binary.
const stateSchemaVersion = 40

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
// apply is SQLite's implementation, the only one the migrations up to
// stateSchemaVersion have: SQLite databases can be decades of versions old,
// while a MySQL or PostgreSQL database is created at the current shape and
// only ever runs migrations written after it (design §0.4, §2.4). From here on
// a new migration fills in all three, and Open fails when it does not.
type schemaMigration struct {
	version       int
	apply         func(ctx context.Context, conn *sql.Conn) error
	applyMySQL    func(ctx context.Context, conn *sql.Conn) error
	applyPostgres func(ctx context.Context, conn *sql.Conn) error
}

var stateSchemaMigrations = []schemaMigration{
	{version: 1, apply: migrateStateV0ToV1},
	{version: 2, apply: migrateStateV1ToV2},
	{version: 3, apply: migrateStateV2ToV3},
	{version: 4, apply: migrateStateV3ToV4},
	{version: 5, apply: migrateStateV4ToV5},
	{version: 6, apply: migrateStateV5ToV6},
	{version: 7, apply: migrateStateV6ToV7},
	{version: 8, apply: migrateStateV7ToV8},
	{version: 9, apply: migrateStateV8ToV9},
	{version: 10, apply: migrateStateV9ToV10},
	{version: 11, apply: migrateStateV10ToV11},
	{version: 12, apply: migrateStateV11ToV12},
	{version: 13, apply: migrateStateV12ToV13},
	{version: 14, apply: migrateStateV13ToV14},
	{version: 15, apply: migrateStateV14ToV15},
	{version: 16, apply: migrateStateV15ToV16},
	{version: 17, apply: migrateStateV16ToV17},
	{version: 18, apply: migrateStateV17ToV18},
	{version: 19, apply: migrateStateV18ToV19},
	{version: 20, apply: migrateStateV19ToV20},
	{version: 21, apply: migrateStateV20ToV21},
	{version: 22, apply: migrateStateV21ToV22},
	{version: 23, apply: migrateStateV22ToV23},
	{version: 24, apply: migrateStateV23ToV24},
	{version: 25, apply: migrateStateV24ToV25},
	{version: 26, apply: migrateStateV25ToV26},
	{version: 27, apply: migrateStateV26ToV27},
	{version: 28, apply: migrateStateV27ToV28},
	{version: 29, apply: migrateStateV28ToV29},
	{
		version:       30,
		apply:         migrateStateV29ToV30,
		applyMySQL:    migrateStateV29ToV30MySQL,
		applyPostgres: migrateStateV29ToV30Postgres,
	},
	{
		version:       31,
		apply:         migrateStateV30ToV31,
		applyMySQL:    migrateStateV30ToV31MySQL,
		applyPostgres: migrateStateV30ToV31Postgres,
	},
	{
		version:       32,
		apply:         migrateStateV31ToV32,
		applyMySQL:    migrateStateV31ToV32MySQL,
		applyPostgres: migrateStateV31ToV32Postgres,
	},
	{
		version:       33,
		apply:         migrateStateV32ToV33,
		applyMySQL:    migrateStateV32ToV33MySQL,
		applyPostgres: migrateStateV32ToV33Postgres,
	},
	{
		version:       34,
		apply:         migrateStateV33ToV34,
		applyMySQL:    migrateStateV33ToV34MySQL,
		applyPostgres: migrateStateV33ToV34Postgres,
	},
	{
		version:       35,
		apply:         migrateStateV34ToV35,
		applyMySQL:    migrateStateV34ToV35MySQL,
		applyPostgres: migrateStateV34ToV35Postgres,
	},
	{
		version:       36,
		apply:         migrateStateV35ToV36,
		applyMySQL:    migrateStateV35ToV36MySQL,
		applyPostgres: migrateStateV35ToV36Postgres,
	},
	{
		version:       37,
		apply:         migrateStateV36ToV37,
		applyMySQL:    migrateStateV36ToV37MySQL,
		applyPostgres: migrateStateV36ToV37Postgres,
	},
	{
		version:       38,
		apply:         migrateStateV37ToV38,
		applyMySQL:    migrateStateV37ToV38MySQL,
		applyPostgres: migrateStateV37ToV38Postgres,
	},
	{
		version:       39,
		apply:         migrateStateV38ToV39,
		applyMySQL:    migrateStateV38ToV39MySQL,
		applyPostgres: migrateStateV38ToV39Postgres,
	},
	{
		version:       40,
		apply:         migrateStateV39ToV40,
		applyMySQL:    migrateStateV39ToV40MySQL,
		applyPostgres: migrateStateV39ToV40Postgres,
	},
}

// migrateStateV3ToV4 adds the session-purpose column. SQLite allows ADD
// COLUMN with a non-NULL default, so it is a single statement in the
// migration's own transaction; every existing row reads as an ordinary
// conversation. A database whose table already carries the column (a fixture
// built from the current schema.sql with a lowered user_version) skips the
// statement instead of failing on a duplicate.
func migrateStateV3ToV4(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_sessions') WHERE name='source'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_sessions ADD COLUMN source TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_sessions.source: %w", err)
	}
	return nil
}

// migrateStateV4ToV5 adds run ownership: the owner column on fb_runs, the
// fb_run_owners lease table, and the index behind the session-exclusivity
// check. Every statement tolerates the object already existing — a fixture
// built from the current schema.sql with a lowered user_version skips it
// instead of failing on a duplicate. Existing running rows migrate with
// owner = ” (two ASCII apostrophes): the process that drove them is long
// gone, so the first reaper to run ends them as abandoned.
func migrateStateV4ToV5(ctx context.Context, conn *sql.Conn) error {
	var ownerCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_runs') WHERE name='owner'`).Scan(&ownerCol); err != nil {
		return err
	}
	if ownerCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_runs ADD COLUMN owner TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_runs.owner: %w", err)
		}
	}
	var ownersTable int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='fb_run_owners'`).Scan(&ownersTable); err != nil {
		return err
	}
	if ownersTable == 0 {
		// The same text schema.sql declares, so an upgraded file and a fresh
		// one hold the same object byte for byte.
		if _, err := conn.ExecContext(ctx, `
CREATE TABLE fb_run_owners (
  owner TEXT PRIMARY KEY CHECK (TRIM(owner) <> ''),
  heartbeat_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
			return fmt.Errorf("create fb_run_owners: %w", err)
		}
	}
	var liveIdx int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fb_runs_session_live'`).Scan(&liveIdx); err != nil {
		return err
	}
	if liveIdx == 0 {
		if _, err := conn.ExecContext(ctx, `
CREATE INDEX idx_fb_runs_session_live ON fb_runs(session_id)
  WHERE parent_run_id IS NULL AND status IN ('running', 'waiting_action')`); err != nil {
			return fmt.Errorf("create idx_fb_runs_session_live: %w", err)
		}
	}
	return nil
}

// migrateStateV5ToV6 indexes fire records by the session they ran in — a
// run's end finds its fire by that session — and marks the sessions of
// fires recorded before this version as what they are, so they leave the
// conversation lists the way every later fire's session is born out of them.
// The two new columns are added the way v4 added its column: a fixture built
// from the current schema.sql with a lowered user_version already carries
// them and skips the ALTER instead of failing on a duplicate.
func migrateStateV5ToV6(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_fb_cron_runs_session ON fb_cron_runs(session_id)`); err != nil {
		return fmt.Errorf("create idx_fb_cron_runs_session: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE fb_sessions SET source = 'cron' WHERE source = '' AND id IN (SELECT session_id FROM fb_cron_runs)`); err != nil {
		return fmt.Errorf("mark the sessions of recorded fires: %w", err)
	}
	var runCodeCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_cron_runs') WHERE name='error_code'`).Scan(&runCodeCol); err != nil {
		return err
	}
	if runCodeCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_cron_runs ADD COLUMN error_code TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_cron_runs.error_code: %w", err)
		}
	}
	var jobCodeCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_cron_jobs') WHERE name='last_error_code'`).Scan(&jobCodeCol); err != nil {
		return err
	}
	if jobCodeCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_cron_jobs ADD COLUMN last_error_code TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_cron_jobs.last_error_code: %w", err)
		}
	}
	return nil
}

// migrateStateV6ToV7 gives the tool rows a denied approval wrote before this
// version their display half. Those rows carry only the message written for
// the model — the instruction text, the user's feedback, and for a denied
// exit_plan_mode the full text of every plan review the refusal wrapped
// around it — so a replay printed that text as the card body. The display
// part states what the live card stated: the rule pkg/tool's
// DeniedToolDisplayBody names, frozen here the way a migration freezes every
// rule of its time. Rows that already carry a tool_display part keep theirs.
func migrateStateV6ToV7(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `
SELECT id, content, parts FROM fb_messages
WHERE role='tool' AND content LIKE 'Tool approval denied by user: the user rejected this %'`)
	if err != nil {
		return fmt.Errorf("select denied tool rows: %w", err)
	}
	type deniedRow struct {
		id      int64
		content string
		parts   string
	}
	var found []deniedRow
	for rows.Next() {
		var r deniedRow
		if err := rows.Scan(&r.id, &r.content, &r.parts); err != nil {
			rows.Close()
			return fmt.Errorf("scan denied tool row: %w", err)
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read denied tool rows: %w", err)
	}
	rows.Close()
	for _, r := range found {
		var parts []map[string]any
		if raw := strings.TrimSpace(r.parts); raw != "" && raw != "[]" {
			if err := json.Unmarshal([]byte(raw), &parts); err != nil {
				return fmt.Errorf("parse parts of denied tool row %d: %w", r.id, err)
			}
		}
		if part, ok := deniedToolDisplayPartV7(r.content); ok && !partsHaveToolDisplayV7(parts) {
			encoded, err := json.Marshal(append(parts, part))
			if err != nil {
				return fmt.Errorf("encode parts of denied tool row %d: %w", r.id, err)
			}
			if _, err := conn.ExecContext(ctx, `UPDATE fb_messages SET parts=? WHERE id=?`, string(encoded), r.id); err != nil {
				return fmt.Errorf("append denied display part to row %d: %w", r.id, err)
			}
		}
	}
	return nil
}

func partsHaveToolDisplayV7(parts []map[string]any) bool {
	for _, part := range parts {
		if v, _ := part["type"].(string); v == PartTypeToolDisplay {
			return true
		}
	}
	return false
}

// deniedToolDisplayPartV7 derives the display part one pre-v7 denial row
// carries, from the text the row holds. The tool name is the one the stored
// sentence names; the user's words are the text after the "User feedback:"
// marker, but only when what follows carries no review — a denial after a
// plan review wrapped the reviews around the user's own words, and the
// display half never shows those (decision D15, option B).
func deniedToolDisplayPartV7(content string) (map[string]any, bool) {
	const prefix = "Tool approval denied by user: the user rejected this "
	rest := strings.TrimPrefix(content, prefix)
	name := rest
	if idx := strings.Index(name, " tool call."); idx >= 0 {
		name = name[:idx]
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	body := ""
	switch name {
	case "exit_plan_mode":
		body = deniedRowUserFeedbackV7(content)
		if strings.TrimSpace(body) == "" {
			body = "(no output)"
		}
	case "request_permissions":
		body = "The user did not approve the requested permissions"
	}
	return map[string]any{
		"type":           PartTypeToolDisplay,
		"body":           body,
		"tool_meta_json": fmt.Sprintf(`{"tool_name":%s,"status":"denied"}`, strconv.Quote(name)),
	}, true
}

func deniedRowUserFeedbackV7(content string) string {
	const marker = "\n\nUser feedback: "
	idx := strings.Index(content, marker)
	if idx < 0 {
		return ""
	}
	feedback := strings.TrimSpace(content[idx+len(marker):])
	if strings.Contains(feedback, "<review model=") {
		return ""
	}
	return feedback
}

// sendCallOfSubagentEventV8 is the one correlation that names the
// subagent_send call a legacy lifecycle event belongs to: the call's result
// run_id is the execution id of the subagent it started, so an event whose
// execution_id names that run answers that call. Used as a scalar it yields
// the call's step_id; its EXISTS form says whether there is one at all.
// Executions no send call answers — a goal evaluator, a plan reviewer, a
// subagent the user started directly — match nothing and keep their empty
// parent_tool_call_id.
const sendCallOfSubagentEventV8 = `SELECT json_extract(s.payload_json, '$.step_id') FROM fb_session_events s
WHERE s.session_id = fb_session_events.session_id
  AND s.event_type = 'tool_call_completed'
  AND json_valid(s.payload_json)
  AND json_extract(s.payload_json, '$.tool_name') = 'subagent_send'
  AND json_valid(json_extract(s.payload_json, '$.output.output'))
  AND json_extract(json_extract(s.payload_json, '$.output.output'), '$.run_id')
      = json_extract(fb_session_events.payload_json, '$.execution_id')
LIMIT 1`

// migrateStateV7ToV8 backfills the dispatching call of the subagent
// lifecycle events subagent_send wrote before the dispatcher started
// carrying the call id over to the async execution (plan 012's A8, decision
// D10, option A). It changes data only — no table, no column — and leaves
// every other field of every touched row byte for byte as it was: only the
// empty parent_tool_call_id gains the step_id of the send call whose result
// named this execution. Events that already name a call keep theirs.
func migrateStateV7ToV8(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_session_events
SET payload_json = json_set(payload_json, '$.parent_tool_call_id', (`+sendCallOfSubagentEventV8+`))
WHERE event_type IN ('subagent_spawned', 'subagent_ended')
  AND json_valid(payload_json)
  AND IFNULL(json_extract(payload_json, '$.parent_tool_call_id'), '') = ''
  AND EXISTS (`+sendCallOfSubagentEventV8+`)`); err != nil {
		return fmt.Errorf("backfill the send call of legacy subagent events: %w", err)
	}
	return nil
}

// migrateStateV8ToV9 gives every ordinary session a project, makes a project
// root unique per agent, and removes project archiving (owner 2026-10-11).
//
// Old databases hold projectless conversations: this is the migration that
// binds them. Each remaining ordinary session joins the project of its
// working directory — the directory itself, canonical, never a git ancestor,
// so a subdirectory is its own project. A projectless session with no working
// directory at all cannot be placed and is deleted, together with everything
// hanging beneath it (its sub-sessions and their transcripts, runs, waits,
// actions, files and memory jobs). Skill-workshop sessions are left as they
// are: a primary-agent-level workshop task has no project by design.
//
// The migration runs with foreign keys off, so nothing cascades: every child
// table of a doomed session is emptied by hand, and the final
// requireNoForeignKeyViolations proves none was missed. Every step tolerates
// the object already being in its final shape, so a fixture built from the
// current schema.sql with a lowered user_version — and a second run against
// the same database — both pass through without changes.
func migrateStateV8ToV9(ctx context.Context, conn *sql.Conn) error {
	if err := dropProjectArchiveColumnV9(ctx, conn); err != nil {
		return err
	}
	if err := mergeDuplicateProjectRootsV9(ctx, conn); err != nil {
		return err
	}
	doomed, err := collectDoomedSessionsV9(ctx, conn)
	if err != nil {
		return err
	}
	deleted, err := deleteDoomedSessionsV9(ctx, conn)
	if err != nil {
		return err
	}
	created, adopted, err := adoptProjectlessSessionsV9(ctx, conn)
	if err != nil {
		return err
	}
	cronJobs, err := deleteOrphanCronJobsV9(ctx, conn)
	if err != nil {
		return err
	}
	slog.Info("state v8→v9 gave every session a project",
		"doomed_sessions", doomed,
		"deleted_sessions", deleted,
		"created_projects", created,
		"adopted_sessions", adopted,
		"deleted_cron_jobs", cronJobs)
	return nil
}

// fbMessagesDDLV10 is fb_messages exactly as schema.sql declares it, with the
// 'rewound' visibility the v10 rebuild adds. The rebuild recreates it from
// this text rather than parsing schema.sql, matching how every migration in
// this file freezes the shape of its own version.
const fbMessagesDDLV10 = `
CREATE TABLE fb_messages (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT REFERENCES fb_runs(id) ON DELETE SET NULL,
  role TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'tool', 'reasoning', 'system')),
  visibility TEXT NOT NULL DEFAULT 'visible' CHECK (visibility IN ('visible', 'repaired', 'withdrawn', 'rewound')),
  content TEXT NOT NULL,
  parts TEXT NOT NULL DEFAULT '[]',
  message_id TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  usage_json TEXT NOT NULL DEFAULT '',
  tool_step_id TEXT NOT NULL DEFAULT '',
  tool_meta_json TEXT NOT NULL DEFAULT '',
  exec_started_at_ms INTEGER,
  exec_finished_at_ms INTEGER,
  exec_duration_ms INTEGER,
  created_at INTEGER NOT NULL,
  -- Execution timing belongs to the row's own work: a tool call, or a shell
  -- command the user ran. A run's timing lives on fb_runs.
  CHECK (exec_started_at_ms IS NULL OR role IN ('tool', 'user')),
  CHECK ((exec_started_at_ms IS NULL) = (exec_finished_at_ms IS NULL)
     AND (exec_finished_at_ms IS NULL) = (exec_duration_ms IS NULL))
) STRICT`

// migrateStateV9ToV10 adds the file-change ledger behind "rewind to before a
// message" and the workbench's changed-files list, and gives fb_messages a
// fourth visibility, 'rewound', for the rows a rewind moves aside.
//
// The visibility CHECK is a table constraint, so SQLite can only change it by
// rebuilding fb_messages. The rebuild renames the table aside with
// legacy_alter_table on — so the two foreign keys fb_sessions holds into it
// are NOT rewritten to the renamed copy — then creates the final table, copies
// every row, drops the renamed original and recreates the two indexes by hand.
// Foreign keys run off, so nothing cascades; requireNoForeignKeyViolations
// proves fb_sessions still points at rows the new table holds. Every step
// tolerates the object already being final, so a fixture built from the
// current schema.sql with a lowered user_version passes through unchanged.
func migrateStateV9ToV10(ctx context.Context, conn *sql.Conn) error {
	final, err := tableSQLContains(ctx, conn, "fb_messages", "'rewound'")
	if err != nil {
		return err
	}
	if !final {
		if err := rebuildMessagesForRewoundV10(ctx, conn); err != nil {
			return err
		}
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_file_changes (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL DEFAULT '',
  step_id TEXT NOT NULL DEFAULT '',
  anchor_message_id INTEGER NOT NULL DEFAULT 0,
  path TEXT NOT NULL,
  existed_before INTEGER NOT NULL DEFAULT 0 CHECK (existed_before IN (0, 1)),
  before_snapshot TEXT NOT NULL DEFAULT '',
  after_sha256 TEXT NOT NULL DEFAULT '',
  deleted INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
  created_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create fb_file_changes: %w", err)
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_fb_file_changes_session_anchor ON fb_file_changes(session_id, anchor_message_id)`,
		`CREATE INDEX IF NOT EXISTS idx_fb_file_changes_session_path ON fb_file_changes(session_id, path)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create fb_file_changes index: %w", err)
		}
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_rewinds (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  anchor_message_id INTEGER NOT NULL,
  mode TEXT NOT NULL CHECK (mode IN ('both', 'chat', 'code')),
  hidden_event_seq_from INTEGER NOT NULL DEFAULT 0,
  files_json TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL CHECK (state IN ('pending', 'fixed')),
  created_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create fb_rewinds: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_fb_rewinds_session_state ON fb_rewinds(session_id, state)`); err != nil {
		return fmt.Errorf("create idx_fb_rewinds_session_state: %w", err)
	}
	return nil
}

// rebuildMessagesForRewoundV10 rebuilds fb_messages to accept the 'rewound'
// visibility, recreating its two declared indexes. legacy_alter_table is
// turned on around the rename so fb_sessions' foreign keys keep naming
// fb_messages, and off again — it is a connection setting, not written to the
// file.
func rebuildMessagesForRewoundV10(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `PRAGMA legacy_alter_table = ON`); err != nil {
		return fmt.Errorf("enable legacy_alter_table: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA legacy_alter_table = OFF`)
	}()
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_messages RENAME TO legacy_fb_messages`); err != nil {
		return fmt.Errorf("rename fb_messages aside: %w", err)
	}
	if _, err := conn.ExecContext(ctx, fbMessagesDDLV10); err != nil {
		return fmt.Errorf("create new fb_messages: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO fb_messages SELECT * FROM legacy_fb_messages`); err != nil {
		return fmt.Errorf("copy fb_messages rows: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TABLE legacy_fb_messages`); err != nil {
		return fmt.Errorf("drop legacy_fb_messages: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX idx_fb_messages_session_visibility ON fb_messages(session_id, visibility)`); err != nil {
		return fmt.Errorf("recreate idx_fb_messages_session_visibility: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX idx_fb_messages_run ON fb_messages(run_id) WHERE run_id IS NOT NULL`); err != nil {
		return fmt.Errorf("recreate idx_fb_messages_run: %w", err)
	}
	return nil
}

// streamDeltaTypesV11 are the push-only events an older forebrain wrote to
// fb_session_events: a fragment of a run as it happened. From this version on
// they are pushed to whoever is watching and never stored — the words live in
// the transcript, a tool's output on its completed step — so a database that
// still holds them is carried forward by migrateStateV10ToV11. The list is the
// migration's own frozen copy of event.IsPushOnlyStreamEvent's set, kept here
// so the state layer keeps its distance from pkg/event.
var streamDeltaTypesV11 = []string{"assistant_delta", "reasoning_delta", "reasoning_done", "tool_output_delta"}

// streamDeltaTextTypesV11 are the stored fragments of a run's answer and
// reasoning text. reasoning_done is a block boundary, not text, but it is a
// stored delta all the same and leaves with them.
var streamDeltaTextTypesV11 = []string{"assistant_delta", "reasoning_delta", "reasoning_done"}

// streamDeltaAnswerTypesV11 are the two whose text decides whether a worker
// transcript covers an execution and whose text the merge carries. A
// reasoning_done holds no text.
var streamDeltaAnswerTypesV11 = []string{"assistant_delta", "reasoning_delta"}

// streamDeltaToolOutputV11 is the stored fragment of a tool's output.
const streamDeltaToolOutputV11 = "tool_output_delta"

// migrateStateV10ToV11 removes the stream deltas an older forebrain stored —
// a multi-million-row tax on every user's library, almost all of it a
// subagent's reasoning and answer fragments. The words are kept where they now
// live: in the transcript for an execution whose worker session survived, and,
// for one with no transcript to fall back on, merged into a single row per
// contiguous block so plan 017's event replay still draws it unchanged. The
// main agent's own deltas are simply removed (a surface reloads it from the
// transcript) and a tool's output fragments are removed where the completed
// step already carries the whole output, merged where it does not.
//
// It changes data only — no table, no column — and runs, like every migration
// here, in the framework's single transaction. It tolerates a database already
// in its final shape: a database with no deltas passes through, and a second
// run over an already-uncovered execution merges a one-row block into itself
// (a no-op). The backup migrateStateSchema takes before this step, and the
// VACUUM it takes after, are the framework's own, unchanged.
func migrateStateV10ToV11(ctx context.Context, conn *sql.Conn) error {
	mainDeleted, err := deleteMainAgentStreamDeltasV11(ctx, conn)
	if err != nil {
		return err
	}
	subagent, err := pruneSubagentStreamDeltasV11(ctx, conn)
	if err != nil {
		return err
	}
	tool, err := pruneToolOutputDeltasV11(ctx, conn)
	if err != nil {
		return err
	}
	slog.Info("state v10→v11 removed the stored stream deltas",
		"main_agent_rows_deleted", mainDeleted,
		"subagent_rows_deleted", subagent.deleted,
		"subagent_executions_merged", subagent.mergedExecutions,
		"subagent_rows_merged_away", subagent.mergedRows,
		"subagent_executions_without_spawn", subagent.withoutSpawn,
		"tool_output_rows_deleted", tool.deleted,
		"tool_steps_merged", tool.mergedSteps,
		"tool_output_rows_merged_away", tool.mergedRows,
		"tool_output_rows_without_step_id", tool.withoutStepID)
	return nil
}

// migrateStateV11ToV12 gives uploaded files a project-relative home and each
// project a remembered attach directory. Two plain ADD COLUMNs, so a database
// that already carries them (a fixture built from the current schema.sql with
// a lowered user_version) skips the ALTER instead of failing on a duplicate.
// Every existing row reads as it did before: a file with no project_path is
// where storage_key says, and a project with no last_attach_dir defaults to
// its root.
func migrateStateV11ToV12(ctx context.Context, conn *sql.Conn) error {
	var fileCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_files') WHERE name='project_path'`).Scan(&fileCol); err != nil {
		return err
	}
	if fileCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_files ADD COLUMN project_path TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_files.project_path: %w", err)
		}
	}
	var projectCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='last_attach_dir'`).Scan(&projectCol); err != nil {
		return err
	}
	if projectCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_projects ADD COLUMN last_attach_dir TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_projects.last_attach_dir: %w", err)
		}
	}
	return nil
}

// migrateStateV12ToV13 adds the one first-token wait a run keeps: how long the
// turn waited for the model's first output, measured once by the surface that
// ran it. It is a plain ADD COLUMN, so a database that already carries it (a
// fixture built from the current schema.sql with a lowered user_version) skips
// the ALTER instead of failing on a duplicate. A run stored before this version
// never measured the wait, so it reads as NULL rather than a guess.
func migrateStateV12ToV13(ctx context.Context, conn *sql.Conn) error {
	var firstTokenCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_runs') WHERE name='first_token_ms'`).Scan(&firstTokenCol); err != nil {
		return err
	}
	if firstTokenCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_runs ADD COLUMN first_token_ms INTEGER`); err != nil {
			return fmt.Errorf("add fb_runs.first_token_ms: %w", err)
		}
	}
	return nil
}

// fbCronJobsDDLV14 is fb_cron_jobs exactly as schema.sql declares it after
// v14: project_id is NOT NULL, since a job always belongs to a project.
const fbCronJobsDDLV14 = `
CREATE TABLE fb_cron_jobs (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  project_id TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  schedule TEXT NOT NULL,
  prompt TEXT NOT NULL DEFAULT '',
  deliver TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
  repeat_limit INTEGER NOT NULL DEFAULT 0,
  run_count INTEGER NOT NULL DEFAULT 0,
  next_run_at INTEGER,
  last_run_at INTEGER,
  last_status TEXT NOT NULL DEFAULT '' CHECK (last_status IN ('', 'ok', 'failed', 'running', 'delivery_failed')),
  last_error TEXT NOT NULL DEFAULT '',
  last_error_code TEXT NOT NULL DEFAULT '',
  last_output TEXT NOT NULL DEFAULT '',
  failure_streak INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT`

// migrateStateV13ToV14 makes channels belong to a project and every scheduled
// task carry the project it fires in (plan 035).
//
// It adds fb_project_channels — the per-project channel table, with the
// account uniqueness that keeps one bot out of two projects — and rebuilds
// fb_cron_jobs so project_id is NOT NULL. A job with no project could never
// run, so those rows are deleted first; migration v8→v9 already removed them,
// so this is a guard rather than a purge. fb_cron_runs names its job by id
// without a foreign key, so nothing detaches when the table is rebuilt. Every
// step tolerates the object already being in its final shape, so a fixture
// built from the current schema.sql with a lowered user_version passes through
// unchanged.
func migrateStateV13ToV14(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_project_channels (
  project_id TEXT NOT NULL REFERENCES fb_projects(id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (TRIM(kind) <> ''),
  enabled INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0, 1)),
  config_json TEXT NOT NULL DEFAULT '{}',
  account_key TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (project_id, kind)
) STRICT`); err != nil {
		return fmt.Errorf("create fb_project_channels: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_fb_project_channels_account ON fb_project_channels(account_key) WHERE account_key <> ''`); err != nil {
		return fmt.Errorf("create idx_fb_project_channels_account: %w", err)
	}
	var projectNotNull int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_cron_jobs') WHERE name='project_id' AND "notnull"=1`).Scan(&projectNotNull); err != nil {
		return err
	}
	if projectNotNull > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM fb_cron_jobs WHERE project_id IS NULL OR TRIM(project_id) = ''`); err != nil {
		return fmt.Errorf("delete projectless cron jobs: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DROP INDEX IF EXISTS idx_fb_cron_jobs_agent`); err != nil {
		return fmt.Errorf("drop idx_fb_cron_jobs_agent: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_cron_jobs RENAME TO fb_cron_jobs_v13`); err != nil {
		return fmt.Errorf("rename fb_cron_jobs: %w", err)
	}
	if _, err := conn.ExecContext(ctx, fbCronJobsDDLV14); err != nil {
		return fmt.Errorf("create fb_cron_jobs v14: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_cron_jobs (id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_error_code, last_output, failure_streak, created_at, updated_at)
SELECT id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_error_code, last_output, failure_streak, created_at, updated_at
FROM fb_cron_jobs_v13`); err != nil {
		return fmt.Errorf("copy fb_cron_jobs: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TABLE fb_cron_jobs_v13`); err != nil {
		return fmt.Errorf("drop fb_cron_jobs_v13: %w", err)
	}
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_fb_cron_jobs_agent_project ON fb_cron_jobs(agent_id, project_id, created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_fb_cron_jobs_due ON fb_cron_jobs(agent_id, next_run_at) WHERE next_run_at IS NOT NULL`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("create fb_cron_jobs index: %w", err)
		}
	}
	return nil
}

// migrateStateV14ToV15 adds the migration ledger (fb_migration_units), the
// fingerprint table /migrate consults to skip re-parsing unchanged source
// transcripts on incremental runs. It is a single CREATE TABLE IF NOT EXISTS —
// purely additive, no existing row is read or rewritten — so an empty database
// and a v14 database both land in the same shape.
func migrateStateV14ToV15(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_migration_units (
  agent_id TEXT NOT NULL,
  source TEXT NOT NULL,
  target_id TEXT NOT NULL,
  source_path TEXT NOT NULL,
  source_bytes INTEGER NOT NULL,
  source_mtime_ms INTEGER NOT NULL,
  message_count INTEGER NOT NULL DEFAULT 0,
  plans_json TEXT,
  imported_at_ms INTEGER NOT NULL,
  PRIMARY KEY(agent_id, target_id)
) STRICT`); err != nil {
		return fmt.Errorf("create fb_migration_units: %w", err)
	}
	return nil
}

// migrateStateV15ToV16 adds fb_session_image_refusals: the per-session memory of
// a provider refusing an image, which is what stops a conversation carrying one
// from paying for the same refusal on every later turn. Pure addition, so a
// database already at v16 or a fixture built from the current schema.sql is
// untouched (CREATE TABLE IF NOT EXISTS), and nothing existing is rewritten.
func migrateStateV15ToV16(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_session_image_refusals (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  observed_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, provider, model)
) STRICT, WITHOUT ROWID`); err != nil {
		return fmt.Errorf("create fb_session_image_refusals: %w", err)
	}
	return nil
}

// migrateStateV16ToV17 adds fb_session_permission_state: the per-session
// approval-preset row (preset + source), the persistence half of a preset
// choice that used to live only in the process's permission store. Pure
// addition — a database already at v17 or a fixture built from the current
// schema.sql is untouched (CREATE TABLE IF NOT EXISTS), nothing existing is
// rewritten, and no backfill scan runs: legacy YOLO sessions are recognised
// lazily at read time from their tool results, not by a migration.
func migrateStateV16ToV17(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_session_permission_state (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  preset TEXT NOT NULL,
  source TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (session_id)
) STRICT, WITHOUT ROWID`); err != nil {
		return fmt.Errorf("create fb_session_permission_state: %w", err)
	}
	return nil
}

// migrateStateV17ToV18 adds fb_llm_attempts, the attempt ledger: one row per
// physical model request a run made. Pure addition — a database already at
// v18 or a fixture built from the current schema.sql is untouched (CREATE
// TABLE/INDEX IF NOT EXISTS), nothing existing is rewritten, and no backfill
// runs: runs that predate the ledger have no attempt rows, which is the truth.
func migrateStateV17ToV18(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_llm_attempts (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id TEXT NOT NULL REFERENCES fb_runs(id) ON DELETE CASCADE,
  call INTEGER NOT NULL,
  attempt INTEGER NOT NULL,
  streaming INTEGER,
  status INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  wait_ms INTEGER NOT NULL DEFAULT 0,
  elapsed_ms INTEGER NOT NULL DEFAULT 0,
  input_tokens INTEGER,
  output_tokens INTEGER,
  outcome TEXT NOT NULL CHECK (outcome IN ('success', 'failed', 'kept-partial', 'cancelled')),
  created_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create fb_llm_attempts: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_fb_llm_attempts_run ON fb_llm_attempts(run_id, id)`); err != nil {
		return fmt.Errorf("create idx_fb_llm_attempts_run: %w", err)
	}
	return nil
}

// migrateStateV18ToV19 adds fb_runs.usage_llm_ms, the wall-clock time a run
// spent waiting on model requests: the denominator of the output rate. It is
// a plain ADD COLUMN, so a database that already carries it (a fixture built
// from the current schema.sql with a lowered user_version) skips the ALTER
// instead of failing on a duplicate. A run stored before this version never
// measured the time, so it reads as 0 — no duration, no rate — which is the
// truth rather than a guess.
func migrateStateV18ToV19(ctx context.Context, conn *sql.Conn) error {
	var llmMsCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_runs') WHERE name='usage_llm_ms'`).Scan(&llmMsCol); err != nil {
		return err
	}
	if llmMsCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_runs ADD COLUMN usage_llm_ms INTEGER NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add fb_runs.usage_llm_ms: %w", err)
		}
	}
	return nil
}

// migrateStateV19ToV20 adds the project-type column to fb_projects and
// fb_sessions (plan 145). Two plain ADD COLUMNs, so a database that already
// carries them (a fixture built from the current schema.sql with a lowered
// user_version) skips the ALTER instead of failing on a duplicate. Every
// existing project and conversation reads as 'coding' — the kind everything
// was before project types existed (owner 2026-10-26: already-registered
// projects migrate to coding).
func migrateStateV19ToV20(ctx context.Context, conn *sql.Conn) error {
	var projectCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='project_type'`).Scan(&projectCol); err != nil {
		return err
	}
	if projectCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_projects ADD COLUMN project_type TEXT NOT NULL DEFAULT 'coding' CHECK (project_type IN ('office', 'coding', 'batch'))`); err != nil {
			return fmt.Errorf("add fb_projects.project_type: %w", err)
		}
	}
	var sessionCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_sessions') WHERE name='project_type'`).Scan(&sessionCol); err != nil {
		return err
	}
	if sessionCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_sessions ADD COLUMN project_type TEXT NOT NULL DEFAULT 'coding' CHECK (project_type IN ('office', 'coding', 'batch'))`); err != nil {
			return fmt.Errorf("add fb_sessions.project_type: %w", err)
		}
	}
	return nil
}

// migrateStateV20ToV21 adds fb_artifacts: the files a conversation delivered
// (plan 146). The table text matches schema.sql byte for byte — the
// migration-vs-fresh-schema test compares sqlite_master — and uses IF NOT
// EXISTS so a fixture built from the current schema.sql with a lowered
// user_version skips the statements instead of failing on a duplicate. Rows
// are only ever inserted going forward; nothing backfills.
func migrateStateV20ToV21(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_artifacts (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL DEFAULT '',
  tool_call_id TEXT NOT NULL DEFAULT '',
  path TEXT NOT NULL,
  rel_path TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  mime TEXT NOT NULL,
  kind TEXT NOT NULL,
  preview TEXT NOT NULL DEFAULT '',
  size INTEGER NOT NULL,
  mtime_ns INTEGER NOT NULL DEFAULT 0,
  sha256 TEXT NOT NULL DEFAULT '',
  origin TEXT NOT NULL DEFAULT 'model' CHECK (origin IN ('model', 'fallback', 'plan')),
  created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS idx_fb_artifacts_session ON fb_artifacts(session_id, created_at);
CREATE INDEX IF NOT EXISTS idx_fb_artifacts_run ON fb_artifacts(run_id);`); err != nil {
		return fmt.Errorf("create fb_artifacts: %w", err)
	}
	return nil
}

// migrateStateV21ToV22 adds fb_tasks and fb_task_executions: a batch project's
// business task and each of its executions (plan 149). One execution is one
// conversation and one task workspace, so the execution row is keyed by the
// conversation id and records where that conversation runs. The table text
// matches schema.sql byte for byte — the migration-vs-fresh-schema test
// compares sqlite_master — and uses IF NOT EXISTS so a fixture built from the
// current schema.sql with a lowered user_version skips the statements instead
// of failing on a duplicate. Rows are only ever inserted going forward;
// nothing backfills, because no conversation ran as a task before this.
func migrateStateV21ToV22(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_tasks (
  id TEXT PRIMARY KEY,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  project_id TEXT NOT NULL REFERENCES fb_projects(id) ON DELETE CASCADE,
  title TEXT NOT NULL DEFAULT '',
  input_text TEXT NOT NULL DEFAULT '',
  input_set INTEGER NOT NULL DEFAULT 0 CHECK (input_set IN (0, 1)),
  external_ref TEXT NOT NULL DEFAULT '',
  origin TEXT NOT NULL DEFAULT 'api' CHECK (origin IN ('api', 'web', 'cron', 'channel')),
  origin_ref TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;
CREATE INDEX IF NOT EXISTS idx_fb_tasks_project_updated ON fb_tasks(project_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS idx_fb_tasks_external_ref ON fb_tasks(project_id, external_ref) WHERE external_ref <> '';
CREATE TABLE IF NOT EXISTS fb_task_executions (
  session_id TEXT PRIMARY KEY REFERENCES fb_sessions(id) ON DELETE CASCADE,
  task_id TEXT NOT NULL REFERENCES fb_tasks(id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK (seq > 0),
  workspace TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'stopped', 'completed', 'failed')),
  error_code TEXT NOT NULL DEFAULT '',
  error_text TEXT NOT NULL DEFAULT '',
  started_at INTEGER,
  finished_at INTEGER,
  created_at INTEGER NOT NULL,
  UNIQUE (task_id, seq)
) STRICT;`); err != nil {
		return fmt.Errorf("create fb_tasks and fb_task_executions: %w", err)
	}
	return nil
}

// migrateStateV22ToV23 adds the two columns plan 151's notifications need:
// the targets a batch project's end-of-execution notification goes to, and the
// reason a notification that was due never arrived. Two plain ADD COLUMNs, so
// a database that already carries them (a fixture built from the current
// schema.sql with a lowered user_version) skips the ALTER instead of failing on
// a duplicate. Every existing project notifies nobody — an empty target list is
// exactly what "'[]'" means — and no execution has a delivery failure to
// report.
func migrateStateV22ToV23(ctx context.Context, conn *sql.Conn) error {
	var notifyCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='task_notify_json'`).Scan(&notifyCol); err != nil {
		return err
	}
	if notifyCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_projects ADD COLUMN task_notify_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return fmt.Errorf("add fb_projects.task_notify_json: %w", err)
		}
	}
	var notifyErrCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_task_executions') WHERE name='notify_error'`).Scan(&notifyErrCol); err != nil {
		return err
	}
	if notifyErrCol == 0 {
		if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_task_executions ADD COLUMN notify_error TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_task_executions.notify_error: %w", err)
		}
	}
	return nil
}

// migrateStateV23ToV24 adds the configuration tables plan 187 needs: fb_config
// holds the runtime sections of forebrain.yaml one row per section, and
// fb_mcp_oauth holds the MCP OAuth overlay the file tree kept under
// state/mcp-oauth. Both start empty — the legacy import at startup, not the
// migration, fills them — so this is DDL only. The table text matches
// schema.sql byte for byte (the migration-vs-fresh-schema test compares
// sqlite_master) and uses IF NOT EXISTS so a fixture built from the current
// schema.sql with a lowered user_version skips the statements instead of
// failing on a duplicate.
func migrateStateV23ToV24(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_config (
  section TEXT PRIMARY KEY,
  value_json TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
) STRICT;
CREATE TABLE IF NOT EXISTS fb_mcp_oauth (
  project_key TEXT NOT NULL,
  server_name TEXT NOT NULL,
  value_json TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL,
  PRIMARY KEY (project_key, server_name)
) STRICT;`); err != nil {
		return fmt.Errorf("create fb_config and fb_mcp_oauth: %w", err)
	}
	return nil
}

// migrateStateV24ToV25 adds fb_file_read_states (plan 183): the read baseline a
// conversation keeps across processes, so a session resumed in a new one is
// checked against the version the model actually read instead of being told to
// read a file it read minutes ago in the previous process. Only version facts
// are stored — mtime, size and the whole file's SHA-256, never the bytes — and
// the table is a pure addition: it starts empty, nothing existing is rewritten,
// and a fixture built from the current schema.sql with a lowered user_version
// skips the statement instead of failing on a duplicate. The table text matches
// schema.sql byte for byte, which is what the migration-vs-fresh-schema test
// compares in sqlite_master.
func migrateStateV24ToV25(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_file_read_states (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  agent_id TEXT NOT NULL CHECK (TRIM(agent_id) <> ''),
  path TEXT NOT NULL,
  mod_time_ns INTEGER NOT NULL,
  size INTEGER NOT NULL,
  sha256 TEXT NOT NULL,
  read_at_ns INTEGER NOT NULL,
  touch_kind TEXT NOT NULL DEFAULT 'read' CHECK (touch_kind = 'read'),
  PRIMARY KEY (session_id, path)
) STRICT, WITHOUT ROWID`); err != nil {
		return fmt.Errorf("create fb_file_read_states: %w", err)
	}
	return nil
}

// migrateStateV25ToV26 gives every existing session the approval-preset row a
// new one is now born with, then rewrites the preset ids to the two the presets
// use now (plan 203).
//
// The backfill is the second half of §0.2b: from this version on, a session's
// posture lives in its own row — the global preset is only the value a session
// is created from — so a session that predates the rule and has no row would
// otherwise keep following a global setting the surfaces no longer show it as
// following. Batch sessions are skipped: their posture comes from the project
// type, and a row would describe a session that never runs that way. A session
// that does have a row keeps it untouched, whatever wrote it. The timestamp is
// one fixed value rather than "now", because a migration states a fact about
// rows that already existed and must produce the same file twice.
//
// The rewrite covers the sessions that were here before: the read-only preset is
// gone, and its sessions become workspace_write rather than losing their row — a
// deleted row would make the session follow the global preset, which widens it
// whenever the global one is full access. "auto" is the old spelling of the same
// preset, and "full-access" only gained the underscore the configuration constant
// uses. A preset outside that set is left alone: the value was written by a
// binary this migration does not know about, and guessing at it would be worse
// than keeping the string, which the runtime already treats as "not full access".
func migrateStateV25ToV26(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
SELECT s.id, 'workspace_write', 'default', 1700000000000
FROM fb_sessions s
WHERE s.project_type <> 'batch'
  AND NOT EXISTS (SELECT 1 FROM fb_session_permission_state p WHERE p.session_id = s.id)`); err != nil {
		return fmt.Errorf("backfill session approval presets: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_session_permission_state SET preset = CASE preset
  WHEN 'read-only' THEN 'workspace_write'
  WHEN 'auto' THEN 'workspace_write'
  WHEN 'full-access' THEN 'full_access'
  ELSE preset
END`); err != nil {
		return fmt.Errorf("rewrite stored approval presets: %w", err)
	}
	return nil
}

// migrateStateV26ToV27 carries two halves of plan 205, in one version because
// they are one release of one decision.
//
// The first half is owner ruling §0.2: a batch project's conversations never
// use memory. Every existing batch conversation becomes memory-disabled, and
// the stage-1 outputs extracted from them are deleted — those rows are exactly
// the memories a batch project must not have contributed. Where such a row had
// already been selected as a phase-2 input, the scope is enqueued for another
// pass: deleting the row only takes the contribution out of the consolidated
// memory once phase 2 runs over the workspace again, and a migration cannot
// call the Go pipeline that would otherwise do the enqueueing.
//
// That enqueue is the statement pkg/memory's EnqueueGlobalPhase2 writes
// (enqueueGlobalPhase2On), reproduced here with its literal values because a
// migration may not import pkg/memory: kind 'memory_consolidate_global', key
// <agent_id>|<scope>, pending with the 3-retry budget and a zero watermark that
// the conflict clause bumps by one, which is what makes an unchanged watermark
// still force a pass. The stage-1 job rows of the deleted outputs are left in
// place: their sessions are disabled now, so the claim query can never pick
// them up again, and a migration that rewrote them would be inventing
// bookkeeping no reader consults.
//
// The second half is §3.4: fb_memory_stage1_outputs records how far into the
// transcript its extraction read, so the next extraction of the same thread
// reads only what came after. Old rows keep NULL, which means "no row id yet"
// and costs those threads one more full extraction.
func migrateStateV26ToV27(ctx context.Context, conn *sql.Conn) error {
	var column int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_memory_stage1_outputs') WHERE name='last_message_row_id'`).Scan(&column); err != nil {
		return err
	}
	if column == 0 {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE fb_memory_stage1_outputs ADD COLUMN last_message_row_id INTEGER`); err != nil {
			return fmt.Errorf("add fb_memory_stage1_outputs.last_message_row_id: %w", err)
		}
	}

	scopes, err := batchMemoryRetractionScopesV27(ctx, conn)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `
DELETE FROM fb_memory_stage1_outputs WHERE thread_id IN (
  SELECT s.id FROM fb_sessions s WHERE s.project_type = 'batch')`); err != nil {
		return fmt.Errorf("delete batch stage-one outputs: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_sessions SET memory_mode = 'disabled'
WHERE project_type = 'batch' AND memory_mode <> 'disabled'`); err != nil {
		return fmt.Errorf("disable memory on batch sessions: %w", err)
	}
	for _, scope := range scopes {
		if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_memory_jobs(kind,job_key,agent_id,status,retry_remaining,input_watermark,last_success_watermark)
VALUES('memory_consolidate_global',?,?,'pending',3,0,0) ON CONFLICT(kind,job_key) DO UPDATE SET
  status=CASE WHEN fb_memory_jobs.status='running' THEN 'running' ELSE 'pending' END,
  retry_at=CASE WHEN fb_memory_jobs.status='running' THEN fb_memory_jobs.retry_at ELSE NULL END,
  retry_remaining=MAX(fb_memory_jobs.retry_remaining,excluded.retry_remaining),
  input_watermark=CASE WHEN excluded.input_watermark>COALESCE(fb_memory_jobs.input_watermark,0)
    THEN excluded.input_watermark ELSE COALESCE(fb_memory_jobs.input_watermark,0)+1 END
WHERE fb_memory_jobs.agent_id=excluded.agent_id`,
			scope.agentID+"|project:"+scope.projectKey, scope.agentID); err != nil {
			return fmt.Errorf("enqueue phase two for %s: %w", scope.projectKey, err)
		}
	}
	return nil
}

// memoryRetractionScopeV27 is one project scope that has to be consolidated
// again: the agent whose workspace holds it and the project key naming it.
type memoryRetractionScopeV27 struct {
	agentID    string
	projectKey string
}

// batchMemoryRetractionScopesV27 lists the scopes whose phase-2 selection
// included a stage-1 output extracted from a batch project's conversation —
// exactly the contributions this migration deletes and phase 2 must therefore
// consolidate away.
func batchMemoryRetractionScopesV27(ctx context.Context, conn *sql.Conn) ([]memoryRetractionScopeV27, error) {
	rows, err := conn.QueryContext(ctx, `
SELECT DISTINCT o.agent_id, o.project_key
FROM fb_memory_stage1_outputs o
JOIN fb_sessions s ON s.id = o.thread_id AND s.agent_id = o.agent_id
WHERE s.project_type = 'batch' AND o.selected_for_phase2 <> 0
ORDER BY o.agent_id, o.project_key`)
	if err != nil {
		return nil, fmt.Errorf("list scopes to re-consolidate: %w", err)
	}
	defer rows.Close()
	var scopes []memoryRetractionScopeV27
	for rows.Next() {
		var scope memoryRetractionScopeV27
		if err := rows.Scan(&scope.agentID, &scope.projectKey); err != nil {
			return nil, err
		}
		scopes = append(scopes, scope)
	}
	return scopes, rows.Err()
}

// The configuration cleanup plan 207 §3.4 makes, in one version: the rows of
// the sections 203–206 deleted, the settings those plans removed from the
// sections that stayed, and the explicit representation of the four string
// settings whose empty value used to mean "the runtime default".
//
// Every list is written out here rather than derived from config.Root: a
// migration describes the database it upgrades, not the structures whatever
// binary is running happens to have. The settings plan 207 introduced —
// auto_compact_percent, warn_remaining_percent, approval_preset — are not
// written here either; the startup top-up stores them for every install, fresh
// or migrated, through one path.
var (
	// retireSectionsV28 are the section rows that no longer name a setting:
	// 203 folded approval_policy, sandbox_mode, the permission profiles,
	// approvals_reviewer, auto_review and tools into approval_preset, and 206
	// removed the windows section.
	retireSectionsV28 = []string{
		"approval_policy",
		"approvals_reviewer",
		"auto_review",
		"default_permissions",
		"permissions",
		"sandbox_mode",
		"tools",
		"windows",
	}
	// retireFieldsV28 are the settings removed from a section that stays, by
	// the path they hold inside that section's own JSON.
	retireFieldsV28 = map[string][]string{
		"compact": {
			"model_auto_compact_token_limit",
			"model_auto_compact_token_limit_scope",
			"remote_compaction",
			"remote_compaction_v2",
		},
		"memories": {
			"use_memories",
			"generate_memories",
			"dedicated_tools",
			"disable_on_external_context",
			"min_rate_limit_remaining_percent",
		},
		"features": {
			"exec_permission_approvals",
			"request_permissions_tool",
			"network_proxy",
		},
		"sandbox_workspace_write": {
			"go_cache_mode",
			"exclude_tmpdir_env_var",
			"exclude_slash_tmp",
		},
		// Only agents.defaults carries these: a primary agent's definition has
		// no context_inject or guardrails block to override, so the same paths
		// cannot exist under agents.definitions.
		"agents": {
			"defaults.context_inject.warn_remaining_tokens",
			"defaults.context_inject.block_remaining_tokens",
			"defaults.guardrails.output",
			"defaults.guardrails.retrieval",
		},
	}
	// explicitRepresentationV28 replaces an empty string whose meaning was the
	// runtime default with the value that carries it (plan 207 §3.3), so a
	// migrated database reads the way a fresh one does. A key that is absent
	// from a stored section is left to the startup top-up: it owns "a section
	// is missing a setting", this migration owns "a stored setting is retired".
	explicitRepresentationV28 = map[string]map[string]string{
		"agents": {
			"defaults.web_search.provider": "none",
			"defaults.web_fetch.provider":  "builtin",
		},
		"memories": {
			"extract_model":       "current",
			"consolidation_model": "current",
		},
	}
)

func migrateStateV27ToV28(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM fb_config WHERE section IN (`+sqlInListV11(retireSectionsV28)+`)`); err != nil {
		return fmt.Errorf("delete retired config sections: %w", err)
	}
	for _, section := range sortedKeys(retireFieldsV28) {
		if err := rewriteStoredConfigV28(ctx, conn, section, retireFieldsV28[section], nil); err != nil {
			return err
		}
	}
	for _, section := range sortedKeys(explicitRepresentationV28) {
		if err := rewriteStoredConfigV28(ctx, conn, section, nil, explicitRepresentationV28[section]); err != nil {
			return err
		}
	}
	return nil
}

// migrateStateV28ToV29 adds the batch project's own sandbox switch (plans/216).
// One plain ADD COLUMN, so a database that already carries it (a fixture built
// from the current schema.sql with a lowered user_version) skips the ALTER
// instead of failing on a duplicate. Every existing project reads as "sandbox
// on" — the value a new batch project starts at, and the only safe reading for
// a task nobody watches — and only batch projects consult it.
func migrateStateV28ToV29(ctx context.Context, conn *sql.Conn) error {
	var sandboxCol int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='batch_sandbox'`).Scan(&sandboxCol); err != nil {
		return err
	}
	if sandboxCol > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_projects ADD COLUMN batch_sandbox INTEGER NOT NULL DEFAULT 1 CHECK (batch_sandbox IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_projects.batch_sandbox: %w", err)
	}
	return nil
}

// migrateStateV29ToV30 creates output_records — the tool-output history — in
// the state database (plan 212 §3, owner ruling 2026-11-01: one main database,
// and SQLite mode migrates its other databases into it too). The table used to
// be the whole of a second SQLite file under state/outfilter; pkg/tool imports
// an existing one and renames it aside, so an upgraded install keeps its
// retrieval ids. A fresh database gets the table from schema.sql, and a fixture
// built from it with a lowered user_version already has it: the create is
// skipped rather than failing on a duplicate.
func migrateStateV29ToV30(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='output_records'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE output_records (
  id INTEGER PRIMARY KEY,
  kind TEXT NOT NULL CHECK (kind IN ('shell', 'mcp')),
  command TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '',
  original_output TEXT NOT NULL,
  filtered_output TEXT NOT NULL,
  original_output_bytes INTEGER NOT NULL,
  filtered_output_bytes INTEGER NOT NULL,
  saved_tokens INTEGER NOT NULL,
  capability_id TEXT NOT NULL DEFAULT '',
  capability_version TEXT NOT NULL DEFAULT '',
  retrieve_count INTEGER NOT NULL DEFAULT 0,
  retrieve_reason TEXT NOT NULL DEFAULT '',
  spool_path TEXT NOT NULL DEFAULT '',
  spool_omitted_bytes INTEGER NOT NULL DEFAULT 0,
  created_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create output_records: %w", err)
	}
	return nil
}

// migrateStateV29ToV30MySQL is the same table in MySQL's types. Only a
// database 209 created before this migration reaches it: a new one is built
// from schema_mysql.sql whole, at the current version.
func migrateStateV29ToV30MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS output_records (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  kind VARCHAR(16) NOT NULL CHECK (kind IN ('shell', 'mcp')),
  command LONGTEXT NOT NULL,
  session_id VARCHAR(191) NOT NULL DEFAULT '',
  original_output LONGTEXT NOT NULL,
  filtered_output LONGTEXT NOT NULL,
  original_output_bytes BIGINT NOT NULL,
  filtered_output_bytes BIGINT NOT NULL,
  saved_tokens BIGINT NOT NULL,
  capability_id VARCHAR(191) NOT NULL DEFAULT '',
  capability_version VARCHAR(64) NOT NULL DEFAULT '',
  retrieve_count BIGINT NOT NULL DEFAULT 0,
  retrieve_reason LONGTEXT NOT NULL DEFAULT (''),
  spool_path LONGTEXT NOT NULL DEFAULT (''),
  spool_omitted_bytes BIGINT NOT NULL DEFAULT 0,
  created_at_ms BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`); err != nil {
		return fmt.Errorf("create output_records: %w", err)
	}
	return nil
}

// migrateStateV29ToV30Postgres is the same table in PostgreSQL's types.
func migrateStateV29ToV30Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS output_records (
  id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
  kind TEXT NOT NULL,
  command TEXT NOT NULL,
  session_id TEXT NOT NULL DEFAULT '',
  original_output TEXT NOT NULL,
  filtered_output TEXT NOT NULL,
  original_output_bytes BIGINT NOT NULL,
  filtered_output_bytes BIGINT NOT NULL,
  saved_tokens BIGINT NOT NULL,
  capability_id TEXT NOT NULL DEFAULT '',
  capability_version TEXT NOT NULL DEFAULT '',
  retrieve_count BIGINT NOT NULL DEFAULT 0,
  retrieve_reason TEXT NOT NULL DEFAULT '',
  spool_path TEXT NOT NULL DEFAULT '',
  spool_omitted_bytes BIGINT NOT NULL DEFAULT 0,
  created_at_ms BIGINT NOT NULL,
  CHECK (kind IN ('shell', 'mcp'))
)`); err != nil {
		return fmt.Errorf("create output_records: %w", err)
	}
	return nil
}

// migrateStateV30ToV31 gives every owner row the replica registration a
// multi-replica deployment reads (plan 213 §3.1, design §2.7.1): the address
// the other replicas reach this one at, the machine it runs on, and whether it
// is a gateway or a terminal. All three default to the empty string, which is
// what a database written before replicas existed should read as — nothing to
// forward to, no host to compare, no kind to act on.
//
// A fixture built from the current schema.sql with a lowered user_version
// already carries the columns, so the ALTERs are skipped rather than failing on
// a duplicate.
func migrateStateV30ToV31(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_run_owners') WHERE name='internal_addr'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_run_owners ADD COLUMN internal_addr TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_run_owners.internal_addr: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_run_owners ADD COLUMN host TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_run_owners.host: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_run_owners ADD COLUMN kind TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_run_owners.kind: %w", err)
	}
	return nil
}

// migrateStateV30ToV31MySQL is the same three columns in MySQL's types. Only a
// database 209 created before this migration reaches it: a new one is built
// from schema_mysql.sql whole, at the current version.
func migrateStateV30ToV31MySQL(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_run_owners' AND column_name = 'internal_addr'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `
ALTER TABLE fb_run_owners
  ADD COLUMN internal_addr VARCHAR(1024) NOT NULL DEFAULT (''),
  ADD COLUMN host VARCHAR(255) NOT NULL DEFAULT (''),
  ADD COLUMN kind VARCHAR(32) NOT NULL DEFAULT ('')`); err != nil {
		return fmt.Errorf("add fb_run_owners replica columns: %w", err)
	}
	return nil
}

// migrateStateV30ToV31Postgres is the same three columns in PostgreSQL's types.
func migrateStateV30ToV31Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
ALTER TABLE fb_run_owners
  ADD COLUMN IF NOT EXISTS internal_addr TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS host TEXT NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_run_owners replica columns: %w", err)
	}
	return nil
}

// migrateStateV31ToV32 creates fb_leases, the compare-and-swap row that keeps a
// background singleton on one replica of a shared database (plan 213 §3.4,
// design §2.7.5). A fresh database gets the table from schema.sql, and a
// fixture built from it with a lowered user_version already has it: the create
// is skipped rather than failing on a duplicate.
func migrateStateV31ToV32(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='fb_leases'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE fb_leases (
  name TEXT PRIMARY KEY CHECK (TRIM(name) <> ''),
  holder TEXT NOT NULL,
  expires_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create fb_leases: %w", err)
	}
	return nil
}

// migrateStateV31ToV32MySQL is the same table in MySQL's types. Only a database
// 209 created before this migration reaches it: a new one is built from
// schema_mysql.sql whole, at the current version.
func migrateStateV31ToV32MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_leases (
  name VARCHAR(191) NOT NULL PRIMARY KEY,
  holder VARCHAR(191) NOT NULL,
  expires_at_ms BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`); err != nil {
		return fmt.Errorf("create fb_leases: %w", err)
	}
	return nil
}

// migrateStateV31ToV32Postgres is the same table in PostgreSQL's types.
func migrateStateV31ToV32Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_leases (
  name TEXT NOT NULL PRIMARY KEY,
  holder TEXT NOT NULL,
  expires_at_ms BIGINT NOT NULL
)`); err != nil {
		return fmt.Errorf("create fb_leases: %w", err)
	}
	return nil
}

// migrateStateV32ToV33 adds the install's model table and the operator's
// variable table (owner 2026-11-07), and gives every session's model choice a
// row id: two configurations may share provider+model, so the string alone no
// longer names one. Every object is skipped when the database already carries
// it, so a fixture built from the current schema with a lowered version
// migrates instead of failing on a duplicate.
func migrateStateV32ToV33(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='fb_llm_models'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := conn.ExecContext(ctx, `
CREATE TABLE fb_llm_models (
  id TEXT PRIMARY KEY CHECK (TRIM(id) <> ''),
  provider TEXT NOT NULL CHECK (TRIM(provider) <> ''),
  model TEXT NOT NULL CHECK (TRIM(model) <> ''),
  base_url TEXT NOT NULL DEFAULT '',
  api_path TEXT NOT NULL DEFAULT '',
  api_key TEXT NOT NULL DEFAULT '',
  params_json TEXT NOT NULL DEFAULT '',
  cap_images INTEGER CHECK (cap_images IN (0, 1)),
  cap_pdf INTEGER CHECK (cap_pdf IN (0, 1)),
  cap_video INTEGER CHECK (cap_video IN (0, 1)),
  cap_audio INTEGER CHECK (cap_audio IN (0, 1)),
  cap_reasoning INTEGER CHECK (cap_reasoning IN (0, 1)),
  cap_reasoning_off INTEGER CHECK (cap_reasoning_off IN (0, 1)),
  cap_efforts_json TEXT NOT NULL DEFAULT '',
  cap_default_effort TEXT NOT NULL DEFAULT '',
  cap_context_window INTEGER,
  cap_max_output INTEGER,
  source TEXT NOT NULL DEFAULT '',
  source_plan TEXT NOT NULL DEFAULT '',
  url_verbatim INTEGER NOT NULL DEFAULT 0 CHECK (url_verbatim IN (0, 1)),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT`); err != nil {
			return fmt.Errorf("create fb_llm_models: %w", err)
		}
		if _, err := conn.ExecContext(ctx,
			`CREATE UNIQUE INDEX idx_fb_llm_models_identity ON fb_llm_models(provider, model, base_url, api_path)`); err != nil {
			return fmt.Errorf("index fb_llm_models identity: %w", err)
		}
		if _, err := conn.ExecContext(ctx,
			`CREATE INDEX idx_fb_llm_models_created ON fb_llm_models(created_at, id)`); err != nil {
			return fmt.Errorf("index fb_llm_models created: %w", err)
		}
	}
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='fb_env_vars'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := conn.ExecContext(ctx, `
CREATE TABLE fb_env_vars (
  name TEXT PRIMARY KEY CHECK (TRIM(name) <> ''),
  value TEXT NOT NULL,
  updated_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
			return fmt.Errorf("create fb_env_vars: %w", err)
		}
	}
	var column int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_session_model_state') WHERE name='model_id'`).Scan(&column); err != nil {
		return err
	}
	if column == 0 {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE fb_session_model_state ADD COLUMN model_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("add fb_session_model_state.model_id: %w", err)
		}
	}
	return nil
}

// migrateStateV32ToV33MySQL is the same objects in MySQL's types. A database
// that already carries the table skips the creation with its keys; the column
// is checked in information_schema, then added.
func migrateStateV32ToV33MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_llm_models (
  id VARCHAR(191) NOT NULL PRIMARY KEY,
  provider VARCHAR(191) NOT NULL CHECK (TRIM(provider) <> ''),
  model VARCHAR(191) NOT NULL CHECK (TRIM(model) <> ''),
  base_url TEXT NOT NULL DEFAULT (''),
  api_path VARCHAR(191) NOT NULL DEFAULT '',
  api_key TEXT NOT NULL DEFAULT (''),
  params_json LONGTEXT NOT NULL DEFAULT (''),
  cap_images BIGINT CHECK (cap_images IN (0, 1)),
  cap_pdf BIGINT CHECK (cap_pdf IN (0, 1)),
  cap_video BIGINT CHECK (cap_video IN (0, 1)),
  cap_audio BIGINT CHECK (cap_audio IN (0, 1)),
  cap_reasoning BIGINT CHECK (cap_reasoning IN (0, 1)),
  cap_reasoning_off BIGINT CHECK (cap_reasoning_off IN (0, 1)),
  cap_efforts_json TEXT NOT NULL DEFAULT (''),
  cap_default_effort VARCHAR(32) NOT NULL DEFAULT '',
  cap_context_window BIGINT,
  cap_max_output BIGINT,
  source VARCHAR(64) NOT NULL DEFAULT '',
  source_plan VARCHAR(64) NOT NULL DEFAULT '',
  url_verbatim BIGINT NOT NULL DEFAULT 0 CHECK (url_verbatim IN (0, 1)),
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  UNIQUE KEY idx_fb_llm_models_identity (provider, model, (SHA2(base_url, 256)), api_path),
  KEY idx_fb_llm_models_created (created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`); err != nil {
		return fmt.Errorf("create fb_llm_models: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_env_vars (
  name VARCHAR(191) NOT NULL PRIMARY KEY,
  value LONGTEXT NOT NULL,
  updated_at_ms BIGINT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin`); err != nil {
		return fmt.Errorf("create fb_env_vars: %w", err)
	}
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_session_model_state' AND column_name = 'model_id'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_model_state ADD COLUMN model_id VARCHAR(191) NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_session_model_state.model_id: %w", err)
	}
	return nil
}

// migrateStateV32ToV33Postgres is the same objects in PostgreSQL's types.
func migrateStateV32ToV33Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_llm_models (
  id TEXT NOT NULL PRIMARY KEY,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  base_url TEXT NOT NULL DEFAULT '',
  api_path TEXT NOT NULL DEFAULT '',
  api_key TEXT NOT NULL DEFAULT '',
  params_json TEXT NOT NULL DEFAULT '',
  cap_images BIGINT CHECK (cap_images IN (0, 1)),
  cap_pdf BIGINT CHECK (cap_pdf IN (0, 1)),
  cap_video BIGINT CHECK (cap_video IN (0, 1)),
  cap_audio BIGINT CHECK (cap_audio IN (0, 1)),
  cap_reasoning BIGINT CHECK (cap_reasoning IN (0, 1)),
  cap_reasoning_off BIGINT CHECK (cap_reasoning_off IN (0, 1)),
  cap_efforts_json TEXT NOT NULL DEFAULT '',
  cap_default_effort TEXT NOT NULL DEFAULT '',
  cap_context_window BIGINT,
  cap_max_output BIGINT,
  source TEXT NOT NULL DEFAULT '',
  source_plan TEXT NOT NULL DEFAULT '',
  url_verbatim BIGINT NOT NULL DEFAULT 0,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  CHECK (TRIM(id) <> ''),
  CHECK (TRIM(provider) <> ''),
  CHECK (TRIM(model) <> ''),
  CHECK (url_verbatim IN (0, 1))
)`); err != nil {
		return fmt.Errorf("create fb_llm_models: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_fb_llm_models_identity ON fb_llm_models (provider, model, base_url, api_path)`); err != nil {
		return fmt.Errorf("index fb_llm_models identity: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_fb_llm_models_created ON fb_llm_models (created_at, id)`); err != nil {
		return fmt.Errorf("index fb_llm_models created: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_env_vars (
  name TEXT NOT NULL PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at_ms BIGINT NOT NULL,
  CHECK (TRIM(name) <> '')
)`); err != nil {
		return fmt.Errorf("create fb_env_vars: %w", err)
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_model_state ADD COLUMN IF NOT EXISTS model_id TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_session_model_state.model_id: %w", err)
	}
	return nil
}

// migrateStateV33ToV34 adds the subagent authorization switch to every model
// row (owner 2026-11-10): 1 = the agent may pick this row for a subagent on
// its own through the model argument, 0 (the default, which every existing
// row keeps) = only the user's own choices use it. SQLite allows ADD COLUMN
// with a non-NULL default, so it is a single statement; a database whose
// table already carries the column (a fixture built from the current
// schema.sql with a lowered user_version) skips it instead of failing on a
// duplicate.
func migrateStateV33ToV34(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_llm_models') WHERE name='subagent_allowed'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD COLUMN subagent_allowed INTEGER NOT NULL DEFAULT 0 CHECK (subagent_allowed IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_llm_models.subagent_allowed: %w", err)
	}
	return nil
}

// migrateStateV33ToV34MySQL is the same column in MySQL's types; the column
// is checked in information_schema, then added.
func migrateStateV33ToV34MySQL(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_llm_models' AND column_name = 'subagent_allowed'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD COLUMN subagent_allowed BIGINT NOT NULL DEFAULT 0 CHECK (subagent_allowed IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_llm_models.subagent_allowed: %w", err)
	}
	return nil
}

// migrateStateV33ToV34Postgres is the same column in PostgreSQL's types. The
// constraint carries the name schema.sql's inline CHECK would get, so an
// upgraded database and a fresh one hold the same objects.
//
// The two ALTERs are separate statements and the migration loop runs without a
// transaction, so a crash between them leaves the column without the check and
// the version still one behind. Each object therefore gets its own existence
// test: a retry adds the check instead of skipping on the column.
func migrateStateV33ToV34Postgres(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = CURRENT_SCHEMA() AND table_name = 'fb_llm_models' AND column_name = 'subagent_allowed'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE fb_llm_models ADD COLUMN subagent_allowed BIGINT NOT NULL DEFAULT 0`); err != nil {
			return fmt.Errorf("add fb_llm_models.subagent_allowed: %w", err)
		}
	}
	var checked int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pg_constraint WHERE conname = 'fb_llm_models_subagent_allowed_check' AND conrelid = 'fb_llm_models'::regclass`).Scan(&checked); err != nil {
		return err
	}
	if checked > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD CONSTRAINT fb_llm_models_subagent_allowed_check CHECK (subagent_allowed IN (0, 1))`); err != nil {
		return fmt.Errorf("add fb_llm_models.subagent_allowed check: %w", err)
	}
	return nil
}

// migrateStateV34ToV35 gives fb_session_image_refusals the media kind it always
// meant (owner 2026-11-12): a provider that refuses a PDF says nothing about the
// pictures in the same conversation, so the refusal is recorded per kind and the
// kind joins the primary key. Every existing row is a picture refusal — that is
// the only thing the table could record — so it migrates reading as 'image'.
//
// SQLite cannot change a primary key, so the table is rebuilt the way v11
// rebuilt fb_messages: the old table is renamed aside, the new shape takes the
// name, every row is copied into it reading as the kind it meant, and the
// renamed-aside table is dropped. This runs inside the caller's transaction with
// foreign keys off, and migrateStateSchema runs PRAGMA foreign_key_check before
// committing, so an interruption leaves the database at v34 instead of half
// renamed. A database whose table already carries the column (a fixture built
// from the current schema.sql with a lowered user_version) skips the rebuild
// instead of failing on a duplicate table.
func migrateStateV34ToV35(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_session_image_refusals') WHERE name='media'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_image_refusals RENAME TO legacy_fb_session_image_refusals`); err != nil {
		return fmt.Errorf("rename fb_session_image_refusals: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE fb_session_image_refusals (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  media TEXT NOT NULL DEFAULT 'image',
  reason TEXT NOT NULL DEFAULT '',
  observed_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, provider, model, media)
) STRICT, WITHOUT ROWID`); err != nil {
		return fmt.Errorf("create fb_session_image_refusals v35: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_session_image_refusals (session_id, provider, model, media, reason, observed_at)
SELECT session_id, provider, model, 'image', reason, observed_at FROM legacy_fb_session_image_refusals`); err != nil {
		return fmt.Errorf("copy fb_session_image_refusals: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TABLE legacy_fb_session_image_refusals`); err != nil {
		return fmt.Errorf("drop legacy_fb_session_image_refusals: %w", err)
	}
	return nil
}

// migrateStateV34ToV35MySQL adds the column and swaps the primary key. The two
// statements are separate and the dialect migration loop runs without a
// transaction (MySQL commits DDL as it goes), so each object gets its own
// existence test: a crash between them leaves the column without the key and
// the version row still at 34, and the retry adds the key instead of skipping
// because the column is there.
func migrateStateV34ToV35MySQL(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_session_image_refusals' AND column_name = 'media'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE fb_session_image_refusals ADD COLUMN media VARCHAR(32) NOT NULL DEFAULT 'image'`); err != nil {
			return fmt.Errorf("add fb_session_image_refusals.media: %w", err)
		}
	}
	var keyed int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'fb_session_image_refusals' AND index_name = 'PRIMARY' AND column_name = 'media'`).Scan(&keyed); err != nil {
		return err
	}
	if keyed > 0 {
		return nil
	}
	// One statement: dropping the primary key on its own would leave the
	// foreign key on session_id without an index to lean on.
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_image_refusals DROP PRIMARY KEY, ADD PRIMARY KEY (session_id, provider, model, media)`); err != nil {
		return fmt.Errorf("key fb_session_image_refusals by media: %w", err)
	}
	return nil
}

// migrateStateV34ToV35Postgres is the same change in PostgreSQL's types, with
// the same pair of existence tests for the same reason. The primary key is the
// name PostgreSQL gave the inline one schema_postgres.sql declares; a database
// is created from that script at v30 or later and only migrated after it, so
// there is no older spelling to look up.
func migrateStateV34ToV35Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_image_refusals ADD COLUMN IF NOT EXISTS media TEXT NOT NULL DEFAULT 'image'`); err != nil {
		return fmt.Errorf("add fb_session_image_refusals.media: %w", err)
	}
	var keyed int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pg_constraint c
			JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey)
			WHERE c.conrelid = 'fb_session_image_refusals'::regclass AND c.contype = 'p' AND a.attname = 'media'`).Scan(&keyed); err != nil {
		return err
	}
	if keyed > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_session_image_refusals DROP CONSTRAINT fb_session_image_refusals_pkey, ADD PRIMARY KEY (session_id, provider, model, media)`); err != nil {
		return fmt.Errorf("key fb_session_image_refusals by media: %w", err)
	}
	return nil
}

// migrateStateV35ToV36 clears the image switches older builds fabricated for
// Volcengine Ark's plan models (owner report 2026-11-13). The plan listing
// carries model ids only, so provisioning asked the shipped table
// (pkg/config/provider_registry) what each model accepts; a model the table does
// not name came back as "no images" and landed on the row as cap_images = 0,
// which the image gate reads as the vendor refusing pictures. The gate then
// turned away a legal multimodal model — kimi-k3.1-pro among them — for a fact
// nobody had stated.
//
// The fabrication has a signature: the same table answered both capability
// columns, so a model it did not name got no window either. cap_images = 0 with
// cap_context_window NULL on a Volcengine row a provisioning path wrote can only
// be that fabrication. Rows keep their answer in every other case:
//   - only 0 is cleared. 1 is a value the table really held.
//   - only subscription-written rows (a non-empty source) are touched. An empty
//     source is a row the user added or edited, and its columns are the user
//     speaking.
//   - a named model keeps its "no images" (glm-5.3, deepseek-v4-pro), because
//     provisioning also wrote the window the table holds for it.
//
// Clearing is not losing the answer: installBuiltinModelTables already puts the
// shipped table into the catalog's builtin layer, so a named model still answers
// false there and stays refused. A model the table does not name becomes
// uncharacterized, which is exactly the fail-open the image gate documents
// (pkg/run/image_input.go: refusing an endpoint that does accept pictures is
// worse than sending one request it rejects, which NewImageHeal then downgrades).
func migrateStateV35ToV36(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE lower(provider) = 'volcengine' AND trim(source) <> ''
   AND cap_images = 0 AND cap_context_window IS NULL`); err != nil {
		return fmt.Errorf("clear fabricated volcengine image caps: %w", err)
	}
	return nil
}

// migrateStateV35ToV36MySQL is the same statement in MySQL's dialect. It is a
// plain UPDATE, so it needs no existence test and re-running it changes nothing.
func migrateStateV35ToV36MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE LOWER(provider) = 'volcengine' AND TRIM(source) <> ''
   AND cap_images = 0 AND cap_context_window IS NULL`); err != nil {
		return fmt.Errorf("clear fabricated volcengine image caps: %w", err)
	}
	return nil
}

// migrateStateV35ToV36Postgres is the same statement in PostgreSQL's dialect,
// with the same reason for needing no existence test.
func migrateStateV35ToV36Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE lower(provider) = 'volcengine' AND btrim(source) <> ''
   AND cap_images = 0 AND cap_context_window IS NULL`); err != nil {
		return fmt.Errorf("clear fabricated volcengine image caps: %w", err)
	}
	return nil
}

// migrateStateV36ToV37 adds the catalog provider a model row may name (owner
// 2026-11-16): the provider whose model data describes this row's model, so a
// custom model whose official data is filed under another provider reads that
// entry's window, output limit and levels. An empty value — what every existing
// row keeps — means the row's own provider/model pair, so an upgrade changes no
// answer. Only a custom row may name one and it is never sent with a request,
// so SQLite's ADD COLUMN with a non-NULL default is the whole migration; a
// database whose table already carries the column (a fixture built from the
// current schema.sql with a lowered user_version) skips it instead of failing
// on a duplicate.
func migrateStateV36ToV37(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_llm_models') WHERE name='catalog_provider'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD COLUMN catalog_provider TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_llm_models.catalog_provider: %w", err)
	}
	return nil
}

// migrateStateV36ToV37MySQL is the same column in MySQL's types; the column is
// checked in information_schema, then added.
func migrateStateV36ToV37MySQL(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'fb_llm_models' AND column_name = 'catalog_provider'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD COLUMN catalog_provider VARCHAR(191) NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_llm_models.catalog_provider: %w", err)
	}
	return nil
}

// migrateStateV36ToV37Postgres is the same column in PostgreSQL's types. One
// statement, no constraint to name, so the column's existence test is enough.
func migrateStateV36ToV37Postgres(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = CURRENT_SCHEMA() AND table_name = 'fb_llm_models' AND column_name = 'catalog_provider'`).Scan(&present); err != nil {
		return err
	}
	if present > 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models ADD COLUMN catalog_provider TEXT NOT NULL DEFAULT ''`); err != nil {
		return fmt.Errorf("add fb_llm_models.catalog_provider: %w", err)
	}
	return nil
}

// migrateStateV37ToV38 clears the image switches older builds fabricated for
// the MiniMax sign-in rows (owner report 2026-12-11). The plan listing carries
// model ids and display names only, so the offer it built characterized no
// input modality — and an offer that says nothing is read as "the listing says
// no images" unless it is marked undeclared. Provisioning therefore stored
// cap_images = 0, which the image gate reads as the vendor refusing pictures:
// a multimodal model was turned away on every turn, and no models.json could
// help because a row's own answer outranks the catalog.
//
// The fabrication has a signature: the buggy writer stored no other
// capability, so cap_images = 0 beside every other capability column empty is
// the whole of what it wrote. Rows keep their answer in every other case:
//   - only 0 is cleared. 1 is an answer some listing really gave.
//   - only the four MiniMax sign-in providers are touched, and only rows a
//     provisioning path wrote (a non-empty source).
//   - a row that carries any other capability — a window, a PDF switch, request
//     parameters — was written or edited by something else, so its columns are
//     somebody speaking.
//
// Clearing is not losing the answer: every MiniMax row names the catalog
// provider its official data lives under, so the shipped catalog answers for
// the model — true for the multimodal ones, false for the text-only ones.
func migrateStateV37ToV38(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE lower(provider) IN ('minimax-mcode', 'minimax-mcode-cn', 'minimax-mplan', 'minimax-mplan-cn')
   AND trim(source) <> ''
   AND cap_images = 0
   AND cap_pdf IS NULL AND cap_video IS NULL AND cap_audio IS NULL
   AND cap_reasoning IS NULL AND cap_reasoning_off IS NULL
   AND cap_efforts_json = '' AND cap_context_window IS NULL AND cap_max_output IS NULL
   AND params_json = ''`); err != nil {
		return fmt.Errorf("clear fabricated minimax image caps: %w", err)
	}
	return nil
}

// migrateStateV37ToV38MySQL is the same statement in MySQL's dialect. It is a
// plain UPDATE, so it needs no existence test and re-running it changes nothing.
func migrateStateV37ToV38MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE LOWER(provider) IN ('minimax-mcode', 'minimax-mcode-cn', 'minimax-mplan', 'minimax-mplan-cn')
   AND TRIM(source) <> ''
   AND cap_images = 0
   AND cap_pdf IS NULL AND cap_video IS NULL AND cap_audio IS NULL
   AND cap_reasoning IS NULL AND cap_reasoning_off IS NULL
   AND cap_efforts_json = '' AND cap_context_window IS NULL AND cap_max_output IS NULL
   AND params_json = ''`); err != nil {
		return fmt.Errorf("clear fabricated minimax image caps: %w", err)
	}
	return nil
}

// migrateStateV37ToV38Postgres is the same statement in PostgreSQL's dialect,
// with the same reason for needing no existence test.
func migrateStateV37ToV38Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_llm_models SET cap_images = NULL
 WHERE lower(provider) IN ('minimax-mcode', 'minimax-mcode-cn', 'minimax-mplan', 'minimax-mplan-cn')
   AND btrim(source) <> ''
   AND cap_images = 0
   AND cap_pdf IS NULL AND cap_video IS NULL AND cap_audio IS NULL
   AND cap_reasoning IS NULL AND cap_reasoning_off IS NULL
   AND cap_efforts_json = '' AND cap_context_window IS NULL AND cap_max_output IS NULL
   AND params_json = ''`); err != nil {
		return fmt.Errorf("clear fabricated minimax image caps: %w", err)
	}
	return nil
}

// migrateStateV38ToV39 adds the completion marker of the one-shot tool-display
// facts backfill (plan 521D). The migration itself only creates the table: the
// walk that rewrites the stored tool rows runs after Open, one short keyset
// batch at a time, because a full scan inside a migration would hold the
// migration lock that MySQL and PostgreSQL block every other Open on. A fresh
// database gets the table from schema.sql and stamps 39 without running this.
// IF NOT EXISTS keeps a database whose table already exists (a fixture built
// from the current schema.sql with a lowered user_version) from failing.
func migrateStateV38ToV39(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_state_backfills (
  key TEXT PRIMARY KEY CHECK (TRIM(key) <> ''),
  completed_at_ms INTEGER NOT NULL
) STRICT`); err != nil {
		return fmt.Errorf("create fb_state_backfills: %w", err)
	}
	return nil
}

// migrateStateV38ToV39MySQL is the same table in MySQL's types. `key` is a
// reserved word there, so the column is backticked.
func migrateStateV38ToV39MySQL(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS fb_state_backfills (\n  `key` VARCHAR(191) NOT NULL PRIMARY KEY,\n  completed_at_ms BIGINT NOT NULL\n) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"); err != nil {
		return fmt.Errorf("create fb_state_backfills: %w", err)
	}
	return nil
}

// migrateStateV38ToV39Postgres is the same table in PostgreSQL's types.
func migrateStateV38ToV39Postgres(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS fb_state_backfills (
  key TEXT NOT NULL PRIMARY KEY,
  completed_at_ms BIGINT NOT NULL
)`); err != nil {
		return fmt.Errorf("create fb_state_backfills: %w", err)
	}
	return nil
}

// stateTablesEmptiedV40 are the session, run, history and derived tables the
// v39→v40 migration empties (owner ruling 2026-12-16, plan 521E): history is
// not migrated, and the rows that predate the structured card facts are
// dropped whole. The order is children before parents so a MySQL or
// PostgreSQL server with foreign keys enforced deletes cleanly. The
// configuration tables — fb_projects, fb_project_channels, fb_config,
// fb_llm_models, fb_env_vars, fb_mcp_oauth, fb_cron_jobs — are untouched.
var stateTablesEmptiedV40 = []string{
	`DELETE FROM fb_run_waits`,
	`DELETE FROM fb_session_events`,
	`DELETE FROM fb_llm_attempts`,
	`DELETE FROM fb_task_executions`,
	`DELETE FROM fb_tasks`,
	`DELETE FROM fb_artifacts`,
	`DELETE FROM fb_memory_stage1_outputs`,
	`DELETE FROM fb_file_read_states`,
	`DELETE FROM fb_files`,
	`DELETE FROM fb_file_changes`,
	`DELETE FROM fb_rewinds`,
	`DELETE FROM fb_session_ui_state`,
	`DELETE FROM fb_session_model_state`,
	`DELETE FROM fb_session_permission_state`,
	`DELETE FROM fb_session_image_refusals`,
	`DELETE FROM fb_session_prompt_state`,
	`DELETE FROM fb_actions`,
	`DELETE FROM fb_messages`,
	`DELETE FROM fb_runs`,
	`DELETE FROM fb_sessions`,
	`DELETE FROM fb_run_owners`,
	`DELETE FROM fb_leases`,
	`DELETE FROM fb_memory_jobs`,
	`DELETE FROM fb_memory_index_files`,
	`DELETE FROM fb_memory_fts`,
	`DELETE FROM fb_cron_runs`,
	`DELETE FROM fb_heartbeats`,
	`DELETE FROM fb_migration_units`,
	`DELETE FROM output_records`,
	`DROP TABLE IF EXISTS fb_state_backfills`,
}

// migrateStateV39ToV40 empties the session, run, history and derived tables and
// drops the one-shot backfill marker table (plan 521D's fb_state_backfills,
// withdrawn by the owner ruling). The fresh schema no longer declares that
// table. Every statement tolerates a database already in its final shape, so
// a fixture built from the current schema.sql with a lowered user_version
// passes through.
func migrateStateV39ToV40(ctx context.Context, conn *sql.Conn) error {
	return execStateCleanupV40(ctx, conn)
}

// migrateStateV39ToV40MySQL is the same cleanup in MySQL's dialect; the
// statements are plain DELETE and DROP TABLE IF EXISTS, valid there unchanged.
func migrateStateV39ToV40MySQL(ctx context.Context, conn *sql.Conn) error {
	return execStateCleanupV40(ctx, conn)
}

// migrateStateV39ToV40Postgres is the same cleanup in PostgreSQL's dialect.
func migrateStateV39ToV40Postgres(ctx context.Context, conn *sql.Conn) error {
	return execStateCleanupV40(ctx, conn)
}

func execStateCleanupV40(ctx context.Context, conn *sql.Conn) error {
	for _, stmt := range stateTablesEmptiedV40 {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("v40 cleanup: %w", err)
		}
	}
	return nil
}

// rewriteStoredConfigV28 removes the paths from one stored section and writes
// the explicit representation over an empty string, in one read-modify-write of
// that row. A section the database does not hold is nothing to rewrite.
func rewriteStoredConfigV28(ctx context.Context, conn *sql.Conn, section string, remove []string, represent map[string]string) error {
	var stored string
	switch err := conn.QueryRowContext(ctx,
		`SELECT value_json FROM fb_config WHERE section = ?`, section).Scan(&stored); {
	case err == sql.ErrNoRows:
		return nil
	case err != nil:
		return fmt.Errorf("read config section %s: %w", section, err)
	}
	var doc any
	if err := json.Unmarshal([]byte(stored), &doc); err != nil {
		return fmt.Errorf("read config section %s: %w", section, err)
	}
	changed := false
	for _, path := range remove {
		if deleteConfigPathV28(doc, path) {
			changed = true
		}
	}
	for _, path := range sortedKeys(represent) {
		if writeEmptyRepresentationV28(doc, path, represent[path]) {
			changed = true
		}
	}
	if !changed {
		return nil
	}
	next, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("render config section %s: %w", section, err)
	}
	if _, err := conn.ExecContext(ctx,
		`UPDATE fb_config SET value_json = ? WHERE section = ?`, string(next), section); err != nil {
		return fmt.Errorf("rewrite config section %s: %w", section, err)
	}
	return nil
}

// deleteConfigPathV28 removes a dot-separated path from a decoded section and
// reports whether it was there. An object left empty by the removal is dropped
// from its parent: a stored `context_inject: {}` documents nothing, and the
// settings pages would show an empty block instead of an absent one.
func deleteConfigPathV28(doc any, path string) bool {
	object, ok := doc.(map[string]any)
	if !ok {
		return false
	}
	keys := strings.Split(path, ".")
	for _, key := range keys[:len(keys)-1] {
		next, ok := object[key].(map[string]any)
		if !ok {
			return false
		}
		object = next
	}
	last := keys[len(keys)-1]
	if _, present := object[last]; !present {
		return false
	}
	delete(object, last)
	if len(keys) > 1 && len(object) == 0 {
		// The parent object carried only this setting; drop it whole.
		dropEmptyParentV28(doc, keys[:len(keys)-1])
	}
	return true
}

func dropEmptyParentV28(doc any, keys []string) {
	object, ok := doc.(map[string]any)
	if !ok {
		return
	}
	for _, key := range keys[:len(keys)-1] {
		next, ok := object[key].(map[string]any)
		if !ok {
			return
		}
		object = next
	}
	delete(object, keys[len(keys)-1])
}

// writeEmptyRepresentationV28 writes representation over the empty string at
// path and reports whether it did. A key that is absent, holds a value, or has
// no parent object (the section itself is not an object) is left alone.
func writeEmptyRepresentationV28(doc any, path, representation string) bool {
	object, ok := doc.(map[string]any)
	if !ok {
		return false
	}
	keys := strings.Split(path, ".")
	for _, key := range keys[:len(keys)-1] {
		next, ok := object[key].(map[string]any)
		if !ok {
			return false
		}
		object = next
	}
	last := keys[len(keys)-1]
	if value, ok := object[last].(string); ok && value == "" {
		object[last] = representation
		return true
	}
	return false
}

func sqlInListV11(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + v + "'"
	}
	return strings.Join(quoted, ",")
}

// sortedKeys returns a map's keys in a stable order, so a migration that walks
// a table of sections rewrites them the same way every run.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// deleteMainAgentStreamDeltasV11 removes the main agent's own stream deltas —
// the text fragments that carry no agent_id. A surface reloads the main agent
// from the transcript, so nothing reads them. The deletes run in bounded
// batches by sequence so a multi-million-row purge never grows one statement
// past what a single transaction can hold.
func deleteMainAgentStreamDeltasV11(ctx context.Context, conn *sql.Conn) (int64, error) {
	inList := sqlInListV11(streamDeltaTextTypesV11)
	var total int64
	for {
		res, err := conn.ExecContext(ctx, `
DELETE FROM fb_session_events WHERE sequence IN (
  SELECT sequence FROM fb_session_events
  WHERE event_type IN (`+inList+`)
    AND COALESCE(json_extract(payload_json, '$.agent_id'), '') = ''
  ORDER BY sequence LIMIT 50000)`)
		if err != nil {
			return total, fmt.Errorf("delete the main agent's stream deltas: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, err
		}
		total += n
		if n == 0 {
			return total, nil
		}
	}
}

// subagentDeltaPruneV11 is what pruneSubagentStreamDeltasV11 reports, for the
// migration log and the executor's dry run.
type subagentDeltaPruneV11 struct {
	deleted          int64
	mergedExecutions int64
	mergedRows       int64
	withoutSpawn     int64
}

// deltaRunV11 names one subagent execution that still holds stream deltas: the
// run id is the execution id, the session the parent conversation the deltas
// and the spawn were written under.
type deltaRunV11 struct {
	runID     string
	sessionID string
}

// pruneSubagentStreamDeltasV11 handles the deltas an execution produced, run by
// run: it removes them when the worker session's transcript covers them, and
// merges each contiguous block into one row when it does not, so an execution
// that survives only in its deltas keeps its words for plan 017's replay.
func pruneSubagentStreamDeltasV11(ctx context.Context, conn *sql.Conn) (subagentDeltaPruneV11, error) {
	var out subagentDeltaPruneV11
	runs, err := selectSubagentDeltaRunsV11(ctx, conn)
	if err != nil {
		return out, err
	}
	for _, run := range runs {
		worker, found, err := subagentWorkerSessionV11(ctx, conn, run)
		if err != nil {
			return out, err
		}
		if !found {
			// No spawn names this execution, so no worker session can be
			// checked against it. Removing the deltas would be a guess that
			// destroys words with nowhere else to live; merging keeps them at
			// a fraction of the size. The count is reported so the executor
			// can look at every such execution.
			out.withoutSpawn++
		} else {
			covered, err := workerTranscriptCoversV11(ctx, conn, run.runID, worker)
			if err != nil {
				return out, err
			}
			if covered {
				n, err := deleteRunStreamDeltasV11(ctx, conn, run.runID)
				if err != nil {
					return out, err
				}
				out.deleted += n
				continue
			}
		}
		merged, err := mergeRunStreamDeltasV11(ctx, conn, run.runID)
		if err != nil {
			return out, err
		}
		out.mergedExecutions++
		out.mergedRows += merged
	}
	return out, nil
}

// selectSubagentDeltaRunsV11 lists the executions whose text deltas survived
// the main-agent purge, one row per execution, with the parent session the
// deltas were written under.
func selectSubagentDeltaRunsV11(ctx context.Context, conn *sql.Conn) ([]deltaRunV11, error) {
	rows, err := conn.QueryContext(ctx, `
SELECT run_id, MIN(session_id) FROM fb_session_events
WHERE event_type IN (`+sqlInListV11(streamDeltaTextTypesV11)+`)
  AND run_id IS NOT NULL
GROUP BY run_id`)
	if err != nil {
		return nil, fmt.Errorf("list the executions with stream deltas: %w", err)
	}
	defer rows.Close()
	var runs []deltaRunV11
	for rows.Next() {
		var run deltaRunV11
		if err := rows.Scan(&run.runID, &run.sessionID); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// subagentWorkerSessionV11 resolves the worker session of an execution from
// the subagent_spawned event of the same conversation. It reports whether such
// a spawn exists at all: without one the execution's coverage cannot be judged.
func subagentWorkerSessionV11(ctx context.Context, conn *sql.Conn, run deltaRunV11) (string, bool, error) {
	var worker string
	err := conn.QueryRowContext(ctx, `
SELECT COALESCE(json_extract(payload_json, '$.worker_session_id'), '')
FROM fb_session_events
WHERE event_type = 'subagent_spawned' AND session_id = ?
  AND json_extract(payload_json, '$.execution_id') = ?
ORDER BY sequence LIMIT 1`, run.sessionID, run.runID).Scan(&worker)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("find the spawn of execution %q: %w", run.runID, err)
	}
	return strings.TrimSpace(worker), true, nil
}

// workerTranscriptCoversV11 reports whether the worker session's transcript
// covers an execution's deltas. It requires the session to exist and its
// assistant and reasoning rows to hold at least 90% of the text the execution's
// answer and reasoning deltas carry — a threshold that clears the transcript's
// small formatting differences from the raw token stream while still failing on
// a session that holds only a sliver.
func workerTranscriptCoversV11(ctx context.Context, conn *sql.Conn, runID, workerSessionID string) (bool, error) {
	if workerSessionID == "" {
		return false, nil
	}
	var exists int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE id = ?`, workerSessionID).Scan(&exists); err != nil {
		return false, err
	}
	if exists == 0 {
		return false, nil
	}
	var deltaLen, workerLen sql.NullInt64
	if err := conn.QueryRowContext(ctx, `
SELECT SUM(LENGTH(COALESCE(json_extract(payload_json, '$.text'), '')))
FROM fb_session_events
WHERE run_id = ? AND event_type IN (`+sqlInListV11(streamDeltaAnswerTypesV11)+`)`, runID).Scan(&deltaLen); err != nil {
		return false, fmt.Errorf("measure execution %q's delta text: %w", runID, err)
	}
	if err := conn.QueryRowContext(ctx, `
SELECT SUM(LENGTH(content)) FROM fb_messages
WHERE session_id = ? AND role IN ('assistant', 'reasoning')`, workerSessionID).Scan(&workerLen); err != nil {
		return false, fmt.Errorf("measure worker session %q's transcript: %w", workerSessionID, err)
	}
	if deltaLen.Int64 <= 0 {
		// No answer or reasoning text to lose; the deltas are boundary marks
		// alone and removing them costs nothing.
		return true, nil
	}
	return workerLen.Int64*100 >= deltaLen.Int64*90, nil
}

// deleteRunStreamDeltasV11 removes every stored text delta an execution
// produced.
func deleteRunStreamDeltasV11(ctx context.Context, conn *sql.Conn, runID string) (int64, error) {
	res, err := conn.ExecContext(ctx, `
DELETE FROM fb_session_events
WHERE run_id = ? AND event_type IN (`+sqlInListV11(streamDeltaTextTypesV11)+`)`, runID)
	if err != nil {
		return 0, fmt.Errorf("delete the stream deltas of execution %q: %w", runID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}

// streamDeltaRowV11 is one stored event of an execution, as the merge needs it.
type streamDeltaRowV11 struct {
	sequence  int64
	eventType string
	agentID   string
	text      string
}

// mergeRunStreamDeltasV11 folds each contiguous block of an execution's answer
// and reasoning deltas into a single row: the same event_type and agent_id,
// with no other event of the execution between them (a reasoning_done, a tool
// delta, a tool step — anything but the two text types — breaks a block). The
// first row of a block keeps its sequence, event id and timestamp and takes the
// whole block's text; the rest are dropped. A reasoning_done is a block
// boundary and is left as it is. It returns how many rows were folded away.
func mergeRunStreamDeltasV11(ctx context.Context, conn *sql.Conn, runID string) (int64, error) {
	rows, err := conn.QueryContext(ctx, `
SELECT sequence, event_type,
       COALESCE(json_extract(payload_json, '$.agent_id'), ''),
       COALESCE(json_extract(payload_json, '$.text'), '')
FROM fb_session_events
WHERE run_id = ?
ORDER BY sequence`, runID)
	if err != nil {
		return 0, fmt.Errorf("read execution %q's events: %w", runID, err)
	}
	var all []streamDeltaRowV11
	for rows.Next() {
		var r streamDeltaRowV11
		if err := rows.Scan(&r.sequence, &r.eventType, &r.agentID, &r.text); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	var merged int64
	var block []streamDeltaRowV11
	flush := func() error {
		defer func() { block = nil }()
		if len(block) <= 1 {
			return nil
		}
		var text strings.Builder
		for _, r := range block {
			text.WriteString(r.text)
		}
		if _, err := conn.ExecContext(ctx,
			`UPDATE fb_session_events SET payload_json = json_set(payload_json, '$.text', ?) WHERE sequence = ?`,
			text.String(), block[0].sequence); err != nil {
			return fmt.Errorf("merge execution %q's stream text: %w", runID, err)
		}
		seqs := make([]string, 0, len(block)-1)
		for _, r := range block[1:] {
			seqs = append(seqs, strconv.FormatInt(r.sequence, 10))
		}
		if _, err := conn.ExecContext(ctx,
			`DELETE FROM fb_session_events WHERE sequence IN (`+strings.Join(seqs, ",")+`)`); err != nil {
			return fmt.Errorf("drop execution %q's merged rows: %w", runID, err)
		}
		merged += int64(len(block) - 1)
		return nil
	}
	for _, r := range all {
		if r.eventType == "assistant_delta" || r.eventType == "reasoning_delta" {
			if len(block) > 0 && block[0].eventType == r.eventType && block[0].agentID == r.agentID {
				block = append(block, r)
				continue
			}
			if err := flush(); err != nil {
				return merged, err
			}
			block = []streamDeltaRowV11{r}
			continue
		}
		if err := flush(); err != nil {
			return merged, err
		}
	}
	if err := flush(); err != nil {
		return merged, err
	}
	return merged, nil
}

// toolOutputPruneV11 is what pruneToolOutputDeltasV11 reports.
type toolOutputPruneV11 struct {
	deleted       int64
	mergedSteps   int64
	mergedRows    int64
	withoutStepID int64
}

// pruneToolOutputDeltasV11 handles the stored chunks of a tool's output, step
// by step, the main agent's and a subagent's alike. A step whose
// tool_call_completed carries the whole output has its chunks removed; a step
// with none has its chunks merged into one, so nothing that exists only in the
// chunks is lost. A chunk with no step_id (a shape no writer produced) is
// counted and left alone rather than guessed at.
func pruneToolOutputDeltasV11(ctx context.Context, conn *sql.Conn) (toolOutputPruneV11, error) {
	var out toolOutputPruneV11
	rows, err := conn.QueryContext(ctx, `
SELECT COALESCE(run_id, ''), COALESCE(json_extract(payload_json, '$.step_id'), ''), COUNT(*)
FROM fb_session_events
WHERE event_type = ?
GROUP BY COALESCE(run_id, ''), COALESCE(json_extract(payload_json, '$.step_id'), '')`, streamDeltaToolOutputV11)
	if err != nil {
		return out, fmt.Errorf("list the tool-output steps: %w", err)
	}
	type toolStepV11 struct{ runID, stepID string }
	var steps []toolStepV11
	for rows.Next() {
		var runID, stepID string
		var count int
		if err := rows.Scan(&runID, &stepID, &count); err != nil {
			rows.Close()
			return out, err
		}
		if stepID == "" {
			out.withoutStepID += int64(count)
			continue
		}
		steps = append(steps, toolStepV11{runID: runID, stepID: stepID})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()

	for _, step := range steps {
		var completed int
		if err := conn.QueryRowContext(ctx, `
SELECT COUNT(*) FROM fb_session_events
WHERE COALESCE(run_id, '') = ? AND event_type = 'tool_call_completed'
  AND COALESCE(json_extract(payload_json, '$.step_id'), '') = ?`, step.runID, step.stepID).Scan(&completed); err != nil {
			return out, err
		}
		if completed > 0 {
			res, err := conn.ExecContext(ctx, `
DELETE FROM fb_session_events
WHERE COALESCE(run_id, '') = ? AND event_type = ?
  AND COALESCE(json_extract(payload_json, '$.step_id'), '') = ?`, step.runID, streamDeltaToolOutputV11, step.stepID)
			if err != nil {
				return out, fmt.Errorf("delete step %q's tool-output chunks: %w", step.stepID, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return out, err
			}
			out.deleted += n
			continue
		}
		merged, err := mergeStepToolOutputV11(ctx, conn, step.runID, step.stepID)
		if err != nil {
			return out, err
		}
		out.mergedSteps++
		out.mergedRows += merged
	}
	return out, nil
}

// mergeStepToolOutputV11 folds every chunk of one tool step into a single row,
// in sequence order: the first keeps its sequence, event id and timestamp and
// takes the concatenated text, the rest are dropped. It returns how many rows
// were folded away.
func mergeStepToolOutputV11(ctx context.Context, conn *sql.Conn, runID, stepID string) (int64, error) {
	rows, err := conn.QueryContext(ctx, `
SELECT sequence, COALESCE(json_extract(payload_json, '$.text'), '')
FROM fb_session_events
WHERE COALESCE(run_id, '') = ? AND event_type = ?
  AND COALESCE(json_extract(payload_json, '$.step_id'), '') = ?
ORDER BY sequence`, runID, streamDeltaToolOutputV11, stepID)
	if err != nil {
		return 0, fmt.Errorf("read step %q's tool-output chunks: %w", stepID, err)
	}
	var seqs []int64
	var text strings.Builder
	for rows.Next() {
		var seq int64
		var chunk string
		if err := rows.Scan(&seq, &chunk); err != nil {
			rows.Close()
			return 0, err
		}
		seqs = append(seqs, seq)
		text.WriteString(chunk)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(seqs) <= 1 {
		return 0, nil
	}
	if _, err := conn.ExecContext(ctx,
		`UPDATE fb_session_events SET payload_json = json_set(payload_json, '$.text', ?) WHERE sequence = ?`,
		text.String(), seqs[0]); err != nil {
		return 0, fmt.Errorf("merge step %q's tool output: %w", stepID, err)
	}
	rest := make([]string, 0, len(seqs)-1)
	for _, seq := range seqs[1:] {
		rest = append(rest, strconv.FormatInt(seq, 10))
	}
	if _, err := conn.ExecContext(ctx,
		`DELETE FROM fb_session_events WHERE sequence IN (`+strings.Join(rest, ",")+`)`); err != nil {
		return 0, fmt.Errorf("drop step %q's merged tool-output rows: %w", stepID, err)
	}
	return int64(len(seqs) - 1), nil
}

// tableSQLContains reports whether the named table's declared SQL contains
// needle. A missing table reads as false.
func tableSQLContains(ctx context.Context, conn *sql.Conn, name, needle string) (bool, error) {
	var ddl sql.NullString
	err := conn.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&ddl)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.Contains(ddl.String, needle), nil
}

// dropProjectArchiveColumnV9 removes fb_projects.archived_at when a database
// still carries it. Archiving is gone; a formerly archived project is an
// ordinary live project. A table built from the current schema.sql lacks the
// column and skips the DROP.
func dropProjectArchiveColumnV9(ctx context.Context, conn *sql.Conn) error {
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='archived_at'`).Scan(&present); err != nil {
		return err
	}
	if present == 0 {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `ALTER TABLE fb_projects DROP COLUMN archived_at`); err != nil {
		return fmt.Errorf("drop fb_projects.archived_at: %w", err)
	}
	return nil
}

// mergeDuplicateProjectRootsV9 folds projects that share (agent_id, root) into
// one — the earliest created, ties broken by id — moving their sessions and
// cron jobs onto the survivor, then installs the unique root index.
func mergeDuplicateProjectRootsV9(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.fb025_dup`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE fb025_dup(drop_id TEXT PRIMARY KEY, keep_id TEXT NOT NULL)`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `
INSERT INTO fb025_dup(drop_id, keep_id)
SELECT p.id,
       (SELECT q.id FROM fb_projects q
        WHERE q.agent_id = p.agent_id AND q.root = p.root
        ORDER BY q.created_at ASC, q.id ASC
        LIMIT 1)
FROM fb_projects p`); err != nil {
		return fmt.Errorf("group duplicate project roots: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_sessions
SET project_id = (SELECT d.keep_id FROM fb025_dup d WHERE d.drop_id = fb_sessions.project_id)
WHERE project_id IN (SELECT drop_id FROM fb025_dup WHERE drop_id <> keep_id)`); err != nil {
		return fmt.Errorf("rebind sessions onto the kept project: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `
UPDATE fb_cron_jobs
SET project_id = (SELECT d.keep_id FROM fb025_dup d WHERE d.drop_id = fb_cron_jobs.project_id)
WHERE project_id IN (SELECT drop_id FROM fb025_dup WHERE drop_id <> keep_id)`); err != nil {
		return fmt.Errorf("rebind cron jobs onto the kept project: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DELETE FROM fb_projects WHERE id IN (SELECT drop_id FROM fb025_dup WHERE drop_id <> keep_id)`); err != nil {
		return fmt.Errorf("drop duplicate project rows: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.fb025_dup`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `DROP INDEX IF EXISTS idx_fb_projects_agent_root`); err != nil {
		return fmt.Errorf("drop the non-unique project root index: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_fb_projects_agent_root_unique ON fb_projects(agent_id, root)`); err != nil {
		return fmt.Errorf("create the unique project root index: %w", err)
	}
	return nil
}

// collectDoomedSessionsV9 fills temp.fb025_doomed with the sessions to remove:
// projectless ordinary conversations with no working directory, then every
// session beneath them, then sessions whose parent row is already gone (and
// their descendants). It returns the count collected.
func collectDoomedSessionsV9(ctx context.Context, conn *sql.Conn) (int64, error) {
	if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS temp.fb025_doomed`); err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, `CREATE TEMP TABLE fb025_doomed(id TEXT PRIMARY KEY)`); err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, `
INSERT OR IGNORE INTO fb025_doomed(id)
SELECT id FROM fb_sessions
WHERE project_id IS NULL AND source <> 'workshop' AND TRIM(cwd) = ''`); err != nil {
		return 0, fmt.Errorf("select projectless sessions with no directory: %w", err)
	}
	if err := growDoomedDescendantsV9(ctx, conn); err != nil {
		return 0, err
	}
	if _, err := conn.ExecContext(ctx, `
INSERT OR IGNORE INTO fb025_doomed(id)
SELECT s.id FROM fb_sessions s
WHERE s.parent_session_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM fb_sessions p WHERE p.id = s.parent_session_id)`); err != nil {
		return 0, fmt.Errorf("select sessions whose parent is gone: %w", err)
	}
	if err := growDoomedDescendantsV9(ctx, conn); err != nil {
		return 0, err
	}
	var n int64
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb025_doomed`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// growDoomedDescendantsV9 keeps adding the children of doomed sessions until
// the set stops growing, so a whole sub-tree follows its root.
func growDoomedDescendantsV9(ctx context.Context, conn *sql.Conn) error {
	for {
		res, err := conn.ExecContext(ctx, `
INSERT OR IGNORE INTO fb025_doomed(id)
SELECT s.id FROM fb_sessions s
JOIN fb025_doomed d ON s.parent_session_id = d.id`)
		if err != nil {
			return fmt.Errorf("collect descendants of doomed sessions: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
	}
}

// deleteDoomedSessionsV9 empties every child table of the doomed sessions in
// dependency order and then the sessions themselves. The migration runs with
// foreign keys off, so the explicit order stands in for the cascades the
// runtime would apply; the caller's foreign_key_check catches an omission.
func deleteDoomedSessionsV9(ctx context.Context, conn *sql.Conn) (int64, error) {
	const doomed = `(SELECT id FROM fb025_doomed)`
	statements := []string{
		// A wait that outlives its doomed run but names it as its subagent run
		// loses the pointer (the runtime applies SET NULL; here it is manual).
		`UPDATE fb_run_waits SET subagent_run_id = NULL WHERE subagent_run_id IN (SELECT id FROM fb_runs WHERE session_id IN ` + doomed + `)`,
		`DELETE FROM fb_run_waits WHERE run_id IN (SELECT id FROM fb_runs WHERE session_id IN ` + doomed + `) OR action_id IN (SELECT id FROM fb_actions WHERE session_id IN ` + doomed + `)`,
		`DELETE FROM fb_session_events WHERE session_id IN ` + doomed,
		`DELETE FROM fb_runs WHERE session_id IN ` + doomed,
		`DELETE FROM fb_actions WHERE session_id IN ` + doomed,
		`DELETE FROM fb_files WHERE session_id IN ` + doomed,
		`DELETE FROM fb_messages WHERE session_id IN ` + doomed,
		`DELETE FROM fb_session_ui_state WHERE session_id IN ` + doomed,
		`DELETE FROM fb_session_model_state WHERE session_id IN ` + doomed,
		`DELETE FROM fb_session_prompt_state WHERE session_id IN ` + doomed,
		`DELETE FROM fb_heartbeats WHERE session_id IN ` + doomed,
		`DELETE FROM fb_memory_stage1_outputs WHERE thread_id IN ` + doomed,
		`DELETE FROM fb_memory_jobs WHERE kind = 'memory_stage1' AND job_key IN ` + doomed,
		`DELETE FROM fb_cron_runs WHERE session_id IN ` + doomed,
	}
	for _, stmt := range statements {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return 0, fmt.Errorf("delete doomed session data: %w", err)
		}
	}
	res, err := conn.ExecContext(ctx, `DELETE FROM fb_sessions WHERE id IN `+doomed)
	if err != nil {
		return 0, fmt.Errorf("delete doomed sessions: %w", err)
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// adoptProjectlessSessionsV9 binds each remaining projectless ordinary session
// to a project. Top-level sessions group by (agent, canonical cwd); a group
// with no matching project gets one, named for the root's last segment, clocked
// to its earliest session. Sub-sessions then take their parent's project and
// directory, chains included, so a whole tree lands in one project. It returns
// the projects created and the sessions bound.
func adoptProjectlessSessionsV9(ctx context.Context, conn *sql.Conn) (created int, adopted int, err error) {
	type topSession struct {
		id        string
		agentID   string
		root      string
		createdAt int64
	}
	rows, err := conn.QueryContext(ctx, `
SELECT id, agent_id, cwd, created_at FROM fb_sessions
WHERE project_id IS NULL AND source <> 'workshop' AND parent_session_id IS NULL
ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return 0, 0, err
	}
	var tops []topSession
	for rows.Next() {
		var t topSession
		if err := rows.Scan(&t.id, &t.agentID, &t.root, &t.createdAt); err != nil {
			rows.Close()
			return 0, 0, err
		}
		t.root = canonicalRootForMigrationV9(t.root)
		tops = append(tops, t)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, 0, err
	}
	rows.Close()

	// One project per (agent, root): the earliest session in a group clocks the
	// project it creates.
	type rootGroup struct {
		agentID   string
		root      string
		createdAt int64
	}
	groups := map[string]rootGroup{}
	var order []string
	for _, t := range tops {
		if strings.TrimSpace(t.root) == "" {
			continue
		}
		key := t.agentID + "\x00" + t.root
		if _, ok := groups[key]; !ok {
			groups[key] = rootGroup{agentID: t.agentID, root: t.root, createdAt: t.createdAt}
			order = append(order, key)
		}
	}
	projectByKey := map[string]string{}
	for _, key := range order {
		g := groups[key]
		projectID, isNew, err := findOrInsertProjectV9(ctx, conn, g.agentID, g.root, g.createdAt)
		if err != nil {
			return created, adopted, err
		}
		if isNew {
			created++
		}
		projectByKey[key] = projectID
	}
	for _, t := range tops {
		if strings.TrimSpace(t.root) == "" {
			continue
		}
		projectID := projectByKey[t.agentID+"\x00"+t.root]
		res, err := conn.ExecContext(ctx, `UPDATE fb_sessions SET project_id=?, cwd=? WHERE id=?`, projectID, t.root, t.id)
		if err != nil {
			return created, adopted, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			adopted++
		}
	}
	for {
		res, err := conn.ExecContext(ctx, `
UPDATE fb_sessions
SET project_id = (SELECT p.project_id FROM fb_sessions p WHERE p.id = fb_sessions.parent_session_id),
    cwd        = (SELECT p.cwd        FROM fb_sessions p WHERE p.id = fb_sessions.parent_session_id)
WHERE project_id IS NULL AND source <> 'workshop' AND parent_session_id IS NOT NULL
  AND EXISTS (SELECT 1 FROM fb_sessions p WHERE p.id = fb_sessions.parent_session_id AND p.project_id IS NOT NULL)`)
		if err != nil {
			return created, adopted, err
		}
		n, _ := res.RowsAffected()
		adopted += int(n)
		if n == 0 {
			break
		}
	}
	return created, adopted, nil
}

// findOrInsertProjectV9 returns the project bound to (agent, root), inserting
// one when none exists. It reports whether it created the row.
func findOrInsertProjectV9(ctx context.Context, conn *sql.Conn, agentID, root string, createdAt int64) (string, bool, error) {
	var existing string
	err := conn.QueryRowContext(ctx, `SELECT id FROM fb_projects WHERE agent_id=? AND root=? LIMIT 1`, agentID, root).Scan(&existing)
	if err == nil {
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}
	id := "prj_" + NewID("project")
	if _, err := conn.ExecContext(ctx, `INSERT INTO fb_projects(
  id, agent_id, name, icon, description, instructions, root, project_key,
  memory_scope, resource_access, pinned, created_at, updated_at)
VALUES(?,?,?,'','','',?,?,'shared',1,0,?,?)`,
		id, agentID, projectNameForRoot(root), root, ProjectKeyForRoot(root), createdAt, createdAt); err != nil {
		return "", false, fmt.Errorf("create the project for root %q: %w", root, err)
	}
	return id, true, nil
}

// deleteOrphanCronJobsV9 removes the cron jobs with no project and their fire
// history: every cron job belongs to a project after this migration (plan 035
// delivers the picker that creates them that way).
func deleteOrphanCronJobsV9(ctx context.Context, conn *sql.Conn) (int64, error) {
	if _, err := conn.ExecContext(ctx, `DELETE FROM fb_cron_runs WHERE job_id IN (SELECT id FROM fb_cron_jobs WHERE project_id IS NULL OR TRIM(project_id) = '')`); err != nil {
		return 0, err
	}
	res, err := conn.ExecContext(ctx, `DELETE FROM fb_cron_jobs WHERE project_id IS NULL OR TRIM(project_id) = ''`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

// canonicalRootForMigrationV9 resolves a session's stored cwd to the root a
// project is keyed by. A path that will not resolve keeps its cleaned form;
// the directory need not exist — a project is registered for it regardless.
func canonicalRootForMigrationV9(root string) string {
	root = strings.TrimSpace(root)
	if root == "" {
		return ""
	}
	if canonical, err := canonicalStatePath(root); err == nil && strings.TrimSpace(canonical) != "" {
		return canonical
	}
	return filepath.Clean(root)
}

// migrationFreeSpace reports the bytes available for a write in the
// filesystem that holds path. It is a variable so a test can force the
// not-enough-room branch of the pre-migration backup without filling a disk.
var migrationFreeSpace = diskFreeSpace

// backupBeforeStreamDeltaMigrationV11 copies the database aside — VACUUM INTO
// a timestamped file under a "backups" directory beside it — before the v11
// stream-delta migration rewrites it. It runs only when that migration will
// actually run (the file is older than v11) and the database still holds a
// push-only stream delta to touch, so a migration that would change nothing
// takes no copy and a second launch takes none either.
//
// The copy is the owner's insurance against a bulk delete over their own
// library: VACUUM INTO writes a fresh, self-contained database that a plain
// restore is (point a fresh forebrain at the copy). Because the copy is a
// second full database on the same filesystem, the backup refuses to start
// when there is not a little more free space than the file's own size, and it
// fails the migration rather than modify the database when either the space
// check or the copy fails.
//
// This runs on the migration's own connection but before its transaction:
// VACUUM cannot run inside one, and the framework's write lock is only held by
// that transaction.
func backupBeforeStreamDeltaMigrationV11(ctx context.Context, conn *sql.Conn, dbPath string) error {
	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version >= stateSchemaVersion {
		return nil
	}
	present, err := stateTableExists(ctx, conn, "fb_session_events")
	if err != nil {
		return err
	}
	if !present {
		return nil
	}
	var pending int
	if err := conn.QueryRowContext(ctx, `
SELECT COUNT(*) FROM (
  SELECT 1 FROM fb_session_events
  WHERE event_type IN (`+sqlInListV11(streamDeltaTypesV11)+`) LIMIT 1)`,
	).Scan(&pending); err != nil {
		return fmt.Errorf("check for stream deltas before backup: %w", err)
	}
	if pending == 0 {
		return nil
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		return fmt.Errorf("stat the state database for backup: %w", err)
	}
	need := int64(float64(info.Size()) * 1.1)
	stateDir := filepath.Dir(dbPath)
	free, err := migrationFreeSpace(stateDir)
	if err != nil {
		return fmt.Errorf("measure free space for the state backup: %w", err)
	}
	if free < need {
		return fmt.Errorf("state backup before migration v%d needs %s free; free some space and start again",
			stateSchemaVersion, formatBytesV11(need))
	}
	backupDir := filepath.Join(stateDir, "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return fmt.Errorf("create the state backup directory: %w", err)
	}
	backupPath := filepath.Join(backupDir, fmt.Sprintf("forebrain.state.v%d.%s.sqlite",
		version, time.Now().UTC().Format("20060102T150405.000000000Z")))
	if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, backupPath); err != nil {
		return fmt.Errorf("copy the state database to %s: %w", backupPath, err)
	}
	// One copy is the insurance; a second one beside it is only disk spent.
	// The copy just written retires the backups earlier upgrades left behind.
	removed := pruneOldStateBackups(backupDir, backupPath)
	slog.Info("backed up the state database before migrating",
		"from_version", version, "to_version", stateSchemaVersion, "path", backupPath,
		"kept", backupPath, "removed", removed)
	return nil
}

// pruneOldStateBackups removes the pre-migration backups older than the one
// keepPath names: the owner keeps exactly one, so a fresh copy retires those
// earlier upgrade runs left behind. Only files named like this feature's
// backups are touched — anything else sharing the directory (say the owner's
// own restore copy) stays. Cleanup is best-effort: the backup itself already
// succeeded, so a file that refuses removal is warned about and skipped
// instead of failing the migration.
func pruneOldStateBackups(backupDir, keepPath string) int {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		slog.Warn("could not list the state backup directory to prune it",
			"dir", backupDir, "err", err)
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "forebrain.state.v") || !strings.HasSuffix(name, ".sqlite") {
			continue
		}
		path := filepath.Join(backupDir, name)
		if path == keepPath {
			continue
		}
		if err := os.Remove(path); err != nil {
			slog.Warn("could not remove an old state backup", "path", path, "err", err)
			continue
		}
		removed++
	}
	return removed
}

// stateTableExists reports whether the database declares a table of the given
// name. The pre-migration backup asks it so a database too old to have
// fb_session_events is not queried for a table it lacks.
func stateTableExists(ctx context.Context, conn *sql.Conn, name string) (bool, error) {
	var n int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

// formatBytesV11 renders a byte count in the largest binary unit that keeps
// one decimal, for the disk-space half of the backup's error.
func formatBytesV11(n int64) string {
	const unit = int64(1024)
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := unit, 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// migrateStateSchema brings the database behind db to stateSchemaVersion. The
// whole decision runs inside one IMMEDIATE transaction: taking the write lock
// before reading user_version means a second process that starts while an
// 800MB migration is in flight waits (its connection raised busy_timeout for
// exactly that) and then sees the version the first process committed, instead
// of racing it or failing after the pool's five seconds.
func migrateStateSchema(ctx context.Context, db *sql.DB, dbPath string) (err error) {
	if dialect := dbx.DialectOf(db); dialect != dbx.SQLite {
		return migrateDialectSchema(ctx, db, dialect)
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
	if _, err := conn.ExecContext(ctx, `PRAGMA busy_timeout = 600000`); err != nil {
		return err
	}
	// The pool hands this connection to ordinary callers next; they wait as
	// long as the DSN promises, not as long as a migration may.
	defer func() {
		if _, pragmaErr := conn.ExecContext(context.Background(), fmt.Sprintf(`PRAGMA busy_timeout = %d`, stateBusyTimeoutMs)); err == nil && pragmaErr != nil {
			err = pragmaErr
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
	// The v11 stream-delta migration removes user data in bulk, so copy the
	// database aside first — while no transaction is open, since VACUUM INTO
	// cannot run inside one and the migration's write lock belongs to the
	// transaction below.
	if err := backupBeforeStreamDeltaMigrationV11(ctx, conn, dbPath); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	var version int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version == stateSchemaVersion {
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return err
		}
		committed = true
		return nil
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
		// An empty file is a fresh database, not a migration.
		if _, err := conn.ExecContext(ctx, schemaSQL); err != nil {
			return fmt.Errorf("create state schema: %w", err)
		}
		if err := setSchemaVersion(ctx, conn, stateSchemaVersion); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
			return err
		}
		committed = true
		return nil
	}

	from := version
	for _, m := range stateSchemaMigrations {
		if m.version <= version {
			continue
		}
		if err := m.apply(ctx, conn); err != nil {
			return fmt.Errorf("migrate state database to v%d: %w", m.version, err)
		}
	}
	if err := requireNoForeignKeyViolations(ctx, conn); err != nil {
		return err
	}
	if err := setSchemaVersion(ctx, conn, stateSchemaVersion); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return err
	}
	committed = true

	// The rename-aside/copy/drop rebuild leaves the file full of free pages;
	// hand them back once nothing holds a transaction on this database. A step
	// that only added something freed nothing, and rewriting an 800MB file
	// for it would hold every other process off the database for no gain.
	var freePages int64
	if err := conn.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freePages); err != nil {
		return err
	}
	if freePages > 0 {
		if _, err := conn.ExecContext(ctx, `VACUUM`); err != nil {
			return fmt.Errorf("vacuum migrated state database: %w", err)
		}
	}
	slog.Info("migrated state database", "from_version", from, "to_version", stateSchemaVersion, "freed_pages", freePages)
	return nil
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

// stateV1Copies carries each kept table forward, parents before the children
// that reference them. Each entry decides what its table keeps, rewrites and
// discards; a table the final schema declares but no entry names starts empty
// (fb_memory_index_files, see migrateStateV0ToV1).
var stateV1Copies = []struct {
	table string
	copy  func(ctx context.Context, conn *sql.Conn) (int64, error)
}{
	{"fb_projects", migrateV1Projects},
	{"fb_sessions", migrateV1Sessions},
	{"fb_runs", migrateV1Runs},
	{"fb_messages", migrateV1Messages},
	{"fb_session_ui_state", migrateV1SessionUIState},
	{"fb_session_prompt_state", migrateV1SessionPromptState},
	{"fb_session_events", migrateV1SessionEvents},
	{"fb_actions", migrateV1Actions},
	{"fb_run_waits", migrateV1RunWaits},
	{"fb_files", migrateV1Files},
	{"fb_cron_jobs", migrateV1CronJobs},
	{"fb_cron_runs", migrateV1CronRuns},
	{"fb_heartbeats", migrateV1Heartbeats},
	{"fb_memory_stage1_outputs", migrateV1MemoryStage1Outputs},
	{"fb_memory_jobs", migrateV1MemoryJobs},
	{"fb_session_model_state", migrateV1SessionModelState},
}

// migrateStateV0ToV1 carries the pre-versioning shape — schema.sql as released
// binaries declared it, plus whatever older tables a longer history left
// behind — to the versioned v1 shape. A v0 database is rebuilt rather than
// altered: every table is renamed aside, the final schema is created exactly
// as on an empty database, rows are copied table by table, and the renamed
// originals and any residual table are dropped. What a table's copy keeps,
// rewrites, or discards is decided by one function per table, so the
// database's contents and its declared shape move together.
func migrateStateV0ToV1(ctx context.Context, conn *sql.Conn) error {
	if err := dropAllTriggers(ctx, conn); err != nil {
		return err
	}
	if err := dropAllDeclaredIndexes(ctx, conn); err != nil {
		return err
	}
	if err := renameTablesToLegacy(ctx, conn); err != nil {
		return err
	}
	// The FTS index is derived from files on disk and is rebuilt by the next
	// search; its bookkeeping in fb_memory_index_files travels with it, which
	// is why that table is not on the copy list.
	if _, err := conn.ExecContext(ctx, `DROP TABLE IF EXISTS "fb_memory_fts"`); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("create v1 schema: %w", err)
	}
	counts := map[string]string{}
	for _, c := range stateV1Copies {
		n, err := c.copy(ctx, conn)
		if err != nil {
			return fmt.Errorf("copy %s: %w", c.table, err)
		}
		counts[c.table] = fmt.Sprintf("copied=%d", n)
	}
	// Runs are timed once, after the rows that carry them exist.
	if err := migrateV1RunTiming(ctx, conn); err != nil {
		return err
	}
	if err := fixDanglingReferences(ctx, conn); err != nil {
		return err
	}
	dropped, err := dropTablesNotInFinalSchema(ctx, conn)
	if err != nil {
		return err
	}
	// The renamed originals of copied tables are cleanup, not data loss; only
	// tables no copy claimed are reported with the rows they take with them.
	copied := map[string]bool{}
	for _, c := range stateV1Copies {
		copied[c.table] = true
	}
	for _, residual := range dropped {
		if copied[residual.name] {
			continue
		}
		counts[residual.name] = fmt.Sprintf("dropped_rows=%d", residual.rows)
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	described := make([]string, len(keys))
	for i, k := range keys {
		described[i] = k + " " + counts[k]
	}
	slog.Info("state database migration tables", "counts", strings.Join(described, "; "))
	return nil
}

// migrateStateV1ToV2 repairs databases opened by an intermediate development
// build of the v1 migration. Those builds could stamp any intermediate schema
// as v1, causing later binaries to skip the rebuild even though some tables
// still had old columns. A database that matches the finished v1 shape — the
// declared schema without what later versions add — only needs its version
// advanced; every other v1 shape goes through the rebuild, whose copies read
// each table in whichever shape it is in.
func migrateStateV1ToV2(ctx context.Context, conn *sql.Conn) error {
	matches, err := stateSchemaMatchesDeclared(ctx, conn, stateObjectsAddedAfterV2)
	if err != nil {
		return err
	}
	if matches {
		return nil
	}
	return migrateStateV0ToV1(ctx, conn)
}

// migrateStateV2ToV3 adds the tables v3 declares. Each is created from the
// text schema.sql declares for it, so an upgraded file and a fresh one hold
// the same object byte for byte; a file the v0 or intermediate-v1 rebuild
// just produced already has them, having been built from schema.sql itself.
func migrateStateV2ToV3(ctx context.Context, conn *sql.Conn) error {
	declared, err := declaredSchemaObjects(ctx)
	if err != nil {
		return err
	}
	present, err := readSchemaObjects(ctx, conn)
	if err != nil {
		return err
	}
	have := make(map[string]bool, len(present))
	for _, object := range present {
		have[object.name] = true
	}
	// Tables first, then the indexes on them.
	for _, typ := range []string{"table", "index"} {
		for _, object := range declared {
			if object.typ != typ || !stateObjectsAddedAfterV2[object.table] || have[object.name] {
				continue
			}
			if _, err := conn.ExecContext(ctx, object.ddl); err != nil {
				return fmt.Errorf("create %s: %w", object.name, err)
			}
		}
	}
	return nil
}

func dropAllTriggers(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='trigger'`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, name := range names {
		if _, err := conn.ExecContext(ctx, `DROP TRIGGER IF EXISTS `+quoteIdent(name)); err != nil {
			return err
		}
	}
	return nil
}

func dropAllDeclaredIndexes(ctx context.Context, conn *sql.Conn) error {
	// Automatic indexes (sql IS NULL) belong to their table's constraints and
	// disappear with it; declared ones must go before the final schema
	// re-creates same-named indexes over the new tables.
	rows, err := conn.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, name := range names {
		if _, err := conn.ExecContext(ctx, `DROP INDEX IF EXISTS `+quoteIdent(name)); err != nil {
			return err
		}
	}
	return nil
}

// renameTablesToLegacy moves every ordinary fb_ table aside. The FTS virtual
// table cannot be renamed and its shadow tables belong to its module, so both
// are left for the explicit drop that follows.
func renameTablesToLegacy(ctx context.Context, conn *sql.Conn) error {
	tables, err := connOrdinaryTables(ctx, conn)
	if err != nil {
		return err
	}
	for _, name := range tables {
		if !strings.HasPrefix(name, "fb_") {
			continue
		}
		if _, err := conn.ExecContext(ctx,
			`ALTER TABLE `+quoteIdent(name)+` RENAME TO `+quoteIdent("legacy_"+name)); err != nil {
			return err
		}
	}
	return nil
}

// residualTable is one table the rebuild dropped and the rows it held.
type residualTable struct {
	name string
	rows int64
}

// dropTablesNotInFinalSchema removes the renamed originals and any residual
// table no declared schema claims anymore (fb_jobs on real machines), leaving
// the database holding exactly the objects a fresh one has. Each drop reports
// the rows it discarded.
func dropTablesNotInFinalSchema(ctx context.Context, conn *sql.Conn) ([]residualTable, error) {
	final, err := declaredSchemaObjectNames(ctx)
	if err != nil {
		return nil, err
	}
	tables, err := connOrdinaryTables(ctx, conn)
	if err != nil {
		return nil, err
	}
	var dropped []residualTable
	for _, name := range tables {
		if final[name] {
			continue
		}
		var rows int64
		if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+quoteIdent(name)).Scan(&rows); err != nil {
			return nil, fmt.Errorf("count residual table %s: %w", name, err)
		}
		if _, err := conn.ExecContext(ctx, `DROP TABLE `+quoteIdent(name)); err != nil {
			return nil, fmt.Errorf("drop residual table %s: %w", name, err)
		}
		dropped = append(dropped, residualTable{name: strings.TrimPrefix(name, "legacy_"), rows: rows})
	}
	return dropped, nil
}

// legacyTableExists reports whether the renamed original of a table is present
// at all; a database older than the table copies nothing for it.
func legacyTableExists(ctx context.Context, conn *sql.Conn, table string) (bool, error) {
	var n int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func execCopy(ctx context.Context, conn *sql.Conn, query string) (int64, error) {
	if _, err := conn.ExecContext(ctx, query); err != nil {
		return 0, err
	}
	var copied int64
	if err := conn.QueryRowContext(ctx, `SELECT changes()`).Scan(&copied); err != nil {
		return 0, err
	}
	return copied, nil
}

// v1Expr resolves a legacy column expression against one legacy table.
type v1Expr struct {
	conn *sql.Conn
	err  error
}

func (e *v1Expr) get(table, column, fallback string) string {
	if e.err != nil {
		return ""
	}
	expr, err := legacyColumnExpr(context.Background(), e.conn, table, column, fallback)
	if err != nil {
		e.err = err
	}
	return expr
}

// pick reads a column of the final shape: the column itself when the legacy
// table already has it — an intermediate v1 build converted that table before
// stamping the file — and otherwise v0, the expression deriving it from the
// v0 shape. The rebuild meets both, table by table, and must carry each.
func (e *v1Expr) pick(table, column, v0 string) string {
	if e.err != nil {
		return ""
	}
	columns, err := connTableColumnNames(context.Background(), e.conn, table)
	if err != nil {
		e.err = err
		return ""
	}
	if columns[strings.ToLower(column)] {
		return quoteIdent(column)
	}
	return "(" + v0 + ")"
}

// migrateV1Projects maps a project row onto the final project shape. A
// database old enough to have archived its projects still carries the
// archived_at column: those rows are copied as ordinary live projects —
// archiving is gone as of v9 — and the column itself is dropped afterwards by
// migrateStateV8ToV9. Columns a still older database lacks take the defaults
// the fresh schema declares.
func migrateV1Projects(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_projects"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_projects(
  id, agent_id, name, icon, description, instructions, root, project_key,
  memory_scope, resource_access, pinned, created_at, updated_at)
SELECT
  id, agent_id, name,
  IFNULL(%s,''), IFNULL(%s,''), IFNULL(%s,''), root, IFNULL(%s,''),
  IFNULL(%s,'shared'), IFNULL(%s,1), IFNULL(%s,0), created_at, updated_at
FROM legacy_fb_projects`,
		e.get("legacy_fb_projects", "icon", "NULL"),
		e.get("legacy_fb_projects", "description", "NULL"),
		e.get("legacy_fb_projects", "instructions", "NULL"),
		e.get("legacy_fb_projects", "project_key", "NULL"),
		e.get("legacy_fb_projects", "memory_scope", "NULL"),
		e.get("legacy_fb_projects", "resource_access", "NULL"),
		e.get("legacy_fb_projects", "pinned", "NULL")))
}

// migrateV1Runs drops the runs of conversations that did not survive and maps
// the parent link onto NULL-for-none. Usage columns a still older database
// lacks take their zero defaults.
//
// A child run whose parent did not survive goes with it, and so does its own
// subtree: that is what the parent link's ON DELETE CASCADE means once the
// database enforces it, and the rows that hung off such a run — its messages,
// events and waits — are resolved against the surviving runs by the copies
// that follow.
func migrateV1Runs(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_runs"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_runs", column, fallback) }
	parent := expr("parent_run_id", "''")
	cacheRead, cacheWrite, llmCalls := expr("usage_cache_read_tokens", "0"), expr("usage_cache_creation_tokens", "0"), expr("usage_llm_calls", "0")
	prompt, completion := expr("usage_prompt_tokens", "0"), expr("usage_completion_tokens", "0")
	// A run an intermediate build already timed keeps its clock; a v0 run has
	// none yet and is timed from its rows afterwards (migrateV1RunTiming).
	started, finished, worked := expr("started_at_ms", "NULL"), expr("finished_at_ms", "NULL"), expr("worked_ms", "NULL")
	if e.err != nil {
		return 0, e.err
	}
	copied, err := execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_runs(
  id, session_id, parent_run_id, input_text, status,
  usage_prompt_tokens, usage_completion_tokens, usage_cache_read_tokens,
  usage_cache_creation_tokens, usage_llm_calls, started_at_ms, finished_at_ms, worked_ms,
  created_at, updated_at)
SELECT id, session_id, NULLIF(%s,''), input_text, status,
  IFNULL(%s,0), IFNULL(%s,0), IFNULL(%s,0),
  IFNULL(%s,0), IFNULL(%s,0), %s, %s, %s, created_at, updated_at
FROM legacy_fb_runs
WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=legacy_fb_runs.session_id)`,
		parent, prompt, completion, cacheRead, cacheWrite, llmCalls, started, finished, worked))
	if err != nil {
		return 0, err
	}
	orphaned, err := execCopy(ctx, conn, `
DELETE FROM fb_runs WHERE id IN (
  WITH RECURSIVE orphaned(id) AS (
    SELECT c.id FROM fb_runs c
    WHERE c.parent_run_id IS NOT NULL
      AND NOT EXISTS(SELECT 1 FROM fb_runs p WHERE p.id=c.parent_run_id)
    UNION
    SELECT c.id FROM fb_runs c JOIN orphaned o ON c.parent_run_id=o.id
  )
  SELECT id FROM orphaned)`)
	if err != nil {
		return 0, err
	}
	if orphaned > 0 {
		slog.Info("state migration dropped runs whose parent run did not survive", "runs", orphaned)
	}
	return copied - orphaned, nil
}

// v1PlanCardTool reports the plan-card tool the event projection suppresses,
// copied here rather than imported: pkg/state must not depend on pkg/event,
// and the migration has to make the same call the projection does.
func v1PlanCardTool(toolName string) bool {
	return strings.TrimSpace(toolName) == "session_todo"
}

// v1JSONTrue reads a JSON flag lifted out of a payload by ->>: a JSON boolean
// arrives as "1", a value some writer stored as the string "true" keeps that
// spelling, and both mean the flag was set.
func v1JSONTrue(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "true", "1":
		return true
	default:
		return false
	}
}

// v1StepRendersAsPlan mirrors event.ToolStepRendersAsPlan: a session_todo
// call is represented by its plan card, so its tool steps carry no card.
func v1StepRendersAsPlan(toolName, kind, errText string) bool {
	if !v1PlanCardTool(toolName) {
		return false
	}
	switch kind {
	case "tool_call_started":
		return true
	case "tool_call_output_delta", "tool_call_completed":
		return strings.TrimSpace(errText) == ""
	}
	return false
}

// v1MigratedStepPayload is the SQL that reshapes one persisted run step into
// the canonical tool-event payload. `started` events carry no output, error or
// duration: nothing has run yet.
func v1MigratedStepPayload(eventType string) string {
	if eventType == "tool_call_started" {
		return `json_object(
  'kind', p->>'$.kind',
  'step_id', p->>'$.step_id',
  'tool_name', p->>'$.tool_name',
  'description', IFNULL(p->>'$.tool_description', ''),
  'action_id', IFNULL(p->>'$.action_id', ''),
  'action_kind', IFNULL(p->>'$.action_kind', ''),
  'tool_meta', json_object('tool_name', p->>'$.tool_name', 'input', json(IFNULL(p->'$.input', '{}')))
)`
	}
	return `json_object(
  'kind', p->>'$.kind',
  'step_id', p->>'$.step_id',
  'tool_name', p->>'$.tool_name',
  'description', IFNULL(p->>'$.tool_description', ''),
  'error', IFNULL(p->>'$.error', ''),
  'action_id', IFNULL(p->>'$.action_id', ''),
  'action_kind', IFNULL(p->>'$.action_kind', ''),
  'duration_seconds', IFNULL(p->>'$.duration', 0) / 1e9,
  'output', json(IFNULL(p->'$.output', '{}')),
  'tool_meta', json_object('tool_name', p->>'$.tool_name', 'input', json(IFNULL(p->'$.input', '{}')))
)`
}

// migrateV1SessionEvents carries the conversation event log forward and folds
// the run-step ledger into it: the two tables become one ordered record where
// every fact is written once.
//
// Every event v0 recorded is kept, its run link resolved onto NULL-for-none.
// Of the steps, only the ones no event already stands for are migrated: a main
// agent's tool call (never a suppressed, plan-card or permission-request one)
// and a main agent's plan update. Everything else a step held — subagent
// lifecycle, goal, turn bounds — already has its canonical event, or had no
// reader. The two streams are merged by time so the migrated steps land where
// the conversation actually drew them, and the events' own order is preserved
// because sequence is the cursor surfaces page by and may not be re-sorted.
func migrateV1SessionEvents(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_session_events"); err != nil || !ok {
		return 0, err
	}

	// Cursor A: the events v0 already recorded, in their authoritative order.
	type queued struct {
		sessionID string
		runID     any
		eventID   string
		eventType string
		payload   string
		occurred  int64
	}
	var a []queued
	// seen keys each tool event by its conversation, type and step id: a step
	// id is the provider's call id, which is only unique within the
	// conversation that made the call.
	seen := map[string]bool{}
	seenKey := func(sessionID, eventType, stepID string) string {
		return sessionID + "\x00" + eventType + "\x00" + stepID
	}
	rows, err := conn.QueryContext(ctx, `
SELECT e.session_id,
  CASE WHEN EXISTS(SELECT 1 FROM fb_runs r WHERE r.id=NULLIF(e.run_id,'')) THEN NULLIF(e.run_id,'') END,
  e.event_id, e.event_type, e.payload_json, e.occurred_at_ms,
  IFNULL(e.payload_json->>'$.step_id','')
FROM legacy_fb_session_events e
WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=e.session_id)
ORDER BY e.sequence`)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var q queued
		var stepID string
		if err := rows.Scan(&q.sessionID, &q.runID, &q.eventID, &q.eventType, &q.payload, &q.occurred, &stepID); err != nil {
			rows.Close()
			return 0, err
		}
		a = append(a, q)
		if id := strings.TrimSpace(stepID); id != "" {
			seen[seenKey(q.sessionID, q.eventType, id)] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	// Cursor B: the steps that still need an event, in the order they happened.
	// id is the table's rowid alias: the payload projection later in this
	// function looks each row up by it, and the migration has already dropped
	// every declared index, so (run_id, seq) is a full scan while id is a
	// rowid seek.
	type step struct {
		id        int64
		runID     string
		sessionID string
		seq       int64
		eventType string
		toolName  string
		errText   string
		planAgent string
		occurred  int64
	}
	var b []step
	// An intermediate build that already folded the ledger in has no step
	// table left; only its events are carried.
	hasSteps, err := legacyTableExists(ctx, conn, "legacy_fb_run_steps")
	if err != nil {
		return 0, err
	}
	if !hasSteps {
		for _, q := range a {
			if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms)
VALUES(?,?,?,?,?,?)`, q.sessionID, q.runID, q.eventID, q.eventType, q.payload, q.occurred); err != nil {
				return 0, err
			}
		}
		slog.Info("state migration session events", "events_kept", len(a), "steps_migrated", 0)
		return int64(len(a)), nil
	}
	stepRows, err := conn.QueryContext(ctx, `
SELECT s.id, s.run_id, r.session_id, s.seq, s.event_type, s.created_at,
  IFNULL(s.payload_json->>'$.tool_name',''),
  IFNULL(s.payload_json->>'$.error',''),
  IFNULL(s.payload_json->>'$.agent_id',''),
  IFNULL(s.payload_json->>'$.suppress_ui',''),
  IFNULL(s.payload_json->>'$.plan_update.agent_id',''),
  CASE WHEN json_type(s.payload_json, '$.plan_update') IS NULL THEN 0 ELSE 1 END,
  IFNULL(s.payload_json->>'$.step_id','')
FROM legacy_fb_run_steps s
JOIN fb_runs r ON r.id = s.run_id
WHERE s.event_type IN ('tool_call_started','tool_call_completed','plan_updated')
  AND r.parent_run_id IS NULL
ORDER BY s.created_at ASC, s.run_id ASC, s.seq ASC`)
	if err != nil {
		return 0, err
	}
	for stepRows.Next() {
		var st step
		var createdAt int64
		var agentID, suppressUI, stepID string
		var hasPlan int
		if err := stepRows.Scan(&st.id, &st.runID, &st.sessionID, &st.seq, &st.eventType, &createdAt,
			&st.toolName, &st.errText, &agentID, &suppressUI, &st.planAgent, &hasPlan, &stepID); err != nil {
			stepRows.Close()
			return 0, err
		}
		st.occurred = createdAt * 1000
		switch st.eventType {
		case "plan_updated":
			// A plan update only reaches the conversation when it belongs to
			// the primary agent; a subagent's is published as its own event.
			if hasPlan == 0 || strings.TrimSpace(st.planAgent) != "" {
				continue
			}
		default:
			// A tool step is migrated only when the primary agent raised it,
			// the UI showed it, and no event already stands for it.
			if strings.TrimSpace(agentID) != "" || v1JSONTrue(suppressUI) {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(st.toolName), "request_permissions") {
				continue
			}
			if v1StepRendersAsPlan(st.toolName, st.eventType, st.errText) {
				continue
			}
		}
		if id := strings.TrimSpace(stepID); id != "" && seen[seenKey(st.sessionID, st.eventType, id)] {
			continue
		}
		b = append(b, st)
	}
	stepRows.Close()
	if err := stepRows.Err(); err != nil {
		return 0, err
	}

	// Merge: A's order is authoritative; a step goes first only when it
	// happened strictly before A's next event.
	migrated, kept := 0, 0
	insertOld := func(q queued) error {
		_, err := conn.ExecContext(ctx, `
INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms)
VALUES(?,?,?,?,?,?)`, q.sessionID, q.runID, q.eventID, q.eventType, q.payload, q.occurred)
		return err
	}
	insertStep := func(st step) error {
		payloadExpr := v1MigratedStepPayload(st.eventType)
		if st.eventType == "plan_updated" {
			payloadExpr = `p->'$.plan_update'`
		}
		// `p` is the step's old payload_json, the name the payload templates
		// above are written against, so the row is projected to that name. The
		// lookup is by rowid: the index the v0 table had on (run_id, seq) is
		// gone by now, and a rowid seek stays O(log n) without it.
		if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms)
SELECT ?, ?, ?, ?, `+payloadExpr+`, ?
FROM (SELECT payload_json AS p FROM legacy_fb_run_steps WHERE id=?)`,
			st.sessionID, st.runID, fmt.Sprintf("evt-%s-%d", st.runID, st.seq), st.eventType, st.occurred, st.id); err != nil {
			return err
		}
		return nil
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		if j < len(b) && (i >= len(a) || b[j].occurred < a[i].occurred) {
			if err := insertStep(b[j]); err != nil {
				return 0, err
			}
			migrated++
			j++
			continue
		}
		if err := insertOld(a[i]); err != nil {
			return 0, err
		}
		kept++
		i++
	}
	slog.Info("state migration session events", "events_kept", kept, "steps_migrated", migrated)
	return int64(kept + migrated), nil
}

// migrateV1Actions derives each action's owning conversation — the session_id
// its payload recorded, or the run a wait row ties it to — and drops the
// actions neither can place: they belong to no conversation any surface could
// list them under.
func migrateV1Actions(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_actions"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	answer, errCol := e.get("legacy_fb_actions", "answer_json", "NULL"), e.get("legacy_fb_actions", "error", "NULL")
	// An intermediate build already recorded the owning session as a column
	// (and stopped copying it into the payload); a v0 action carries it in its
	// payload, or reaches it through the wait that blocks on it.
	column := e.get("legacy_fb_actions", "session_id", "NULL")
	if e.err != nil {
		return 0, e.err
	}
	session := fmt.Sprintf(`COALESCE(NULLIF(%s,''), NULLIF(payload_json->>'$.session_id',''),
    (SELECT NULLIF(r.session_id,'') FROM legacy_fb_run_waits w
      JOIN legacy_fb_runs r ON r.id=w.run_id
      WHERE w.action_id=legacy_fb_actions.id AND NULLIF(r.session_id,'') IS NOT NULL
        AND EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=r.session_id)))`, column)
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_actions(
  id, session_id, kind, status, payload_json, answer_json, error, created_at, updated_at)
SELECT id, %s,
  kind, status, payload_json, IFNULL(%s,''), IFNULL(%s,''), created_at, updated_at
FROM legacy_fb_actions
WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id = %s)`,
		session, answer, errCol, session))
}

// migrateV1RunWaits keeps one wait per run — the row GetWaitForRun would have
// picked (the long-run async switch first, otherwise the newest) — and splits
// the source JSON blob into its typed columns. Waits whose run or action did
// not survive are dropped with it.
func migrateV1RunWaits(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_run_waits"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	snapshot := e.get("legacy_fb_run_waits", "session_snapshot_json", "NULL")
	// A v0 source blob could be '' (never set); the JSON operators error on
	// that, so it reads as the empty object it always meant.
	source := `COALESCE(NULLIF(` + e.get("legacy_fb_run_waits", "source_json", "NULL") + `,''),'{}')`
	// A wait an intermediate build already split keeps its typed columns — the
	// resume fence above all, which must never be forgotten on a continuation
	// that crossed it; a v0 wait reads them from its blob.
	field := func(column, v0 string) string { return e.pick("legacy_fb_run_waits", column, v0) }
	agent := field("agent_id", source+`->>'$.agent_id'`)
	subtype := field("subagent_type", source+`->>'$.subagent_type'`)
	subRun := field("subagent_run_id", source+`->>'$.subagent_run_id'`)
	sandbox := field("sandbox_profile", source+`->>'$.sandbox_profile'`)
	requested := field("requested_profile", source+`->>'$.requested_profile'`)
	elevation := field("profile_elevation", `CAST(`+source+`->>'$.profile_elevation' AS INTEGER)`)
	owner := field("resume_owner", source+`->>'$.resume_owner'`)
	claimed := field("resume_claimed_at_ms", `CAST(`+source+`->>'$.resume_claimed_at' AS INTEGER)`)
	phase := field("resume_phase", source+`->>'$.resume_phase'`)
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_run_waits(
  run_id, action_id, tool_name, tool_input_json, session_snapshot_json,
  agent_id, subagent_type, subagent_run_id, sandbox_profile, requested_profile,
  profile_elevation, resume_owner, resume_claimed_at_ms, resume_phase,
  created_at, updated_at)
SELECT run_id, action_id, tool_name, tool_input_json, IFNULL(%s,''),
  IFNULL(%s,''),
  IFNULL(%s,''),
  CASE WHEN IFNULL(%s,'')='' THEN NULL
       WHEN EXISTS(SELECT 1 FROM fb_runs r WHERE r.id=%s)
       THEN %s ELSE NULL END,
  IFNULL(%s,''),
  IFNULL(%s,''),
  IFNULL(%s,0),
  IFNULL(%s,''),
  NULLIF(%s,0),
  IFNULL(%s,''),
  created_at, updated_at
FROM (
  SELECT *, ROW_NUMBER() OVER (
    PARTITION BY run_id
    ORDER BY CASE WHEN tool_name='long_run_async_switch' THEN 0 ELSE 1 END, updated_at DESC
  ) AS pick
  FROM legacy_fb_run_waits
  WHERE EXISTS(SELECT 1 FROM fb_runs r WHERE r.id=legacy_fb_run_waits.run_id)
    AND EXISTS(SELECT 1 FROM fb_actions a WHERE a.id=legacy_fb_run_waits.action_id)
)
WHERE pick=1`,
		snapshot, agent, subtype, subRun, subRun, subRun, sandbox, requested, elevation, owner, claimed, phase))
}

// migrateV1Files flattens the two mutually-exclusive location columns
// (storage_relpath for local, oss_key for s3) into one storage_key, renames the
// rest to their current names, and drops the rows no reader can reach: files
// whose session did not survive, and the workspace_file rows the schema
// reserved for a writer that never existed.
func migrateV1Files(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_files"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_files", column, fallback) }
	source, relpath := expr("source", "'attachment'"), expr("storage_relpath", "''")
	ossBucket, ossKey := expr("oss_bucket", "''"), expr("oss_key", "''")
	parsedPath, parseError := expr("parsed_text_relpath", "''"), expr("error", "''")
	// A table an intermediate build already flattened keeps its own columns.
	bucket := e.pick("legacy_fb_files", "storage_bucket", ossBucket)
	key := e.pick("legacy_fb_files", "storage_key", fmt.Sprintf(`CASE storage_backend WHEN 's3' THEN %s ELSE %s END`, ossKey, relpath))
	textPath := e.pick("legacy_fb_files", "parsed_text_path", parsedPath)
	failure := e.pick("legacy_fb_files", "parse_error", parseError)
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_files(
  id, session_id, original_name, media_type, size_bytes, sha256,
  storage_backend, storage_bucket, storage_key,
  parse_status, parsed_text_path, parse_error, created_at, updated_at)
SELECT id, session_id, original_name, media_type, size_bytes, sha256,
  storage_backend, IFNULL(%s,''), %s,
  parse_status, IFNULL(%s,''), IFNULL(%s,''), created_at, updated_at
FROM legacy_fb_files
WHERE IFNULL(%s,'attachment')='attachment'
  AND EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=legacy_fb_files.session_id)`,
		bucket, key, textPath, failure, source))
}

// migrateV1CronJobs carries a job forward only when its project survives: a
// job now always belongs to a project (project_id is NOT NULL), so one that
// names no project, or one whose project is not in the rebuilt table, is
// dropped rather than resurrected without one. last_run_at maps NULL onto "no
// last run".
func migrateV1CronJobs(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_cron_jobs"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_cron_jobs", column, fallback) }
	project, lastRun := expr("project_id", "''"), expr("last_run_at", "0")
	name, prompt := expr("name", "NULL"), expr("prompt", "NULL")
	deliver, lastStatus := expr("deliver", "NULL"), expr("last_status", "NULL")
	lastError, lastOutput := expr("last_error", "NULL"), expr("last_output", "NULL")
	enabled, repeat, runCount := expr("enabled", "1"), expr("repeat_limit", "0"), expr("run_count", "0")
	streak := expr("failure_streak", "0")
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_cron_jobs(
  id, agent_id, project_id, name, schedule, prompt, deliver, enabled, repeat_limit,
  run_count, next_run_at, last_run_at, last_status, last_error, last_output, failure_streak,
  created_at, updated_at)
SELECT id, agent_id, %s,
  IFNULL(%s,''), schedule, IFNULL(%s,''), IFNULL(%s,''), IFNULL(%s,1), IFNULL(%s,0),
  IFNULL(%s,0), next_run_at, NULLIF(%s,0), IFNULL(%s,''), IFNULL(%s,''), IFNULL(%s,''), IFNULL(%s,0),
  created_at, updated_at
FROM legacy_fb_cron_jobs
WHERE NULLIF(%s,'') IS NOT NULL
  AND EXISTS(SELECT 1 FROM fb_projects p WHERE p.id=legacy_fb_cron_jobs.project_id)`,
		project, name, prompt, deliver, enabled, repeat, runCount,
		lastRun, lastStatus, lastError, lastOutput, streak, project))
}

// migrateV1CronRuns drops the always-empty run_id, maps finished_at onto
// NULL-for-incomplete, and fills an agent id the fire never recorded from the
// job it belongs to. A fire whose tenant cannot be resolved is dropped: no
// surface could show it to anyone. A fire keeps its id — the history API names
// fires by it — and the table keeps its AUTOINCREMENT high-water mark.
func migrateV1CronRuns(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_cron_runs"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_cron_runs", column, fallback) }
	agent, sessionID := expr("agent_id", "''"), expr("session_id", "''")
	trigger, status := expr("trigger", "'schedule'"), expr("status", "'running'")
	output, errCol := expr("output", "NULL"), expr("error", "NULL")
	delivered, finished := expr("delivered_to", "NULL"), expr("finished_at", "0")
	if e.err != nil {
		return 0, e.err
	}
	resolved := `COALESCE(NULLIF(TRIM(` + agent + `),''),
    (SELECT NULLIF(TRIM(j.agent_id),'') FROM legacy_fb_cron_jobs j WHERE j.id=legacy_fb_cron_runs.job_id))`
	copied, err := execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_cron_runs(
  id, job_id, agent_id, session_id, trigger, status, output, error, delivered_to, started_at, finished_at)
SELECT id, job_id, %s,
  IFNULL(%s,''), IFNULL(%s,'schedule'), IFNULL(%s,'running'),
  IFNULL(%s,''), IFNULL(%s,''), IFNULL(%s,''), started_at, NULLIF(%s,0)
FROM legacy_fb_cron_runs
WHERE NULLIF(%s,'') IS NOT NULL`,
		resolved, sessionID, trigger, status, output, errCol, delivered, finished, resolved))
	if err != nil {
		return 0, err
	}
	if err := carryAutoincrement(ctx, conn, "fb_cron_runs"); err != nil {
		return 0, err
	}
	return copied, nil
}

// migrateV1Heartbeats collapses the paused flag into a NULL next_run_at — the
// one representation the scheduler reads — maps a zero fired-at onto NULL for
// "never fired", and drops the redundant agent column (the session names the
// tenant). A heartbeat of a session that did not survive is dropped.
func migrateV1Heartbeats(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_heartbeats"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_heartbeats", column, fallback) }
	paused, nextRun := expr("paused", "0"), expr("next_run_at", "0")
	lastFired := expr("last_fired_at", "0")
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_heartbeats(
  session_id, interval_seconds, prompt, next_run_at, last_fired_at, created_at, updated_at)
SELECT session_id, interval_seconds, prompt,
  CASE WHEN IFNULL(%s,0)<>0 OR IFNULL(%s,0)<=0 THEN NULL ELSE %s END,
  NULLIF(%s,0), created_at, updated_at
FROM legacy_fb_heartbeats
WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=legacy_fb_heartbeats.session_id)`,
		paused, nextRun, nextRun, lastFired))
}

// migrateV1MemoryStage1Outputs drops the outputs of threads that did not
// survive — the composite key they hang off requires both the thread and its
// agent to match — fills the now-NOT NULL usage_count with its zero, and
// collapses the phase-2 flag to 0/1.
func migrateV1MemoryStage1Outputs(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_memory_stage1_outputs"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string {
		return e.get("legacy_fb_memory_stage1_outputs", column, fallback)
	}
	usage, selected := expr("usage_count", "0"), expr("selected_for_phase2", "0")
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_memory_stage1_outputs(
  thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug,
  generated_at, usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at)
SELECT thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug,
  generated_at, IFNULL(%s,0), last_usage,
  CASE WHEN IFNULL(%s,0)<>0 THEN 1 ELSE 0 END, selected_for_phase2_source_updated_at
FROM legacy_fb_memory_stage1_outputs
WHERE EXISTS(SELECT 1 FROM fb_sessions s
  WHERE s.id=legacy_fb_memory_stage1_outputs.thread_id
    AND s.agent_id=legacy_fb_memory_stage1_outputs.agent_id)`,
		usage, selected))
}

// migrateV1MemoryJobs copies the job ledger minus the worker id it no longer
// stores; the fencing it once claimed is the ownership_token's job.
func migrateV1MemoryJobs(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_memory_jobs"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_memory_jobs", column, fallback) }
	ownership, status := expr("ownership_token", "NULL"), expr("status", "NULL")
	started, finished := expr("started_at", "NULL"), expr("finished_at", "NULL")
	lease, retryAt := expr("lease_until", "NULL"), expr("retry_at", "NULL")
	retryRemaining, lastError := expr("retry_remaining", "0"), expr("last_error", "NULL")
	inputWatermark, lastSuccess := expr("input_watermark", "NULL"), expr("last_success_watermark", "NULL")
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_memory_jobs(
  kind, job_key, agent_id, status, ownership_token, started_at, finished_at, lease_until,
  retry_at, retry_remaining, last_error, input_watermark, last_success_watermark)
SELECT kind, job_key, agent_id, IFNULL(%s,''), %s, %s, %s, %s, %s, IFNULL(%s,0), %s, %s, %s
FROM legacy_fb_memory_jobs`,
		status, ownership, started, finished, lease, retryAt, retryRemaining, lastError, inputWatermark, lastSuccess))
}

// migrateV1Sessions rewrites the session row set: title becomes NOT NULL (an
// empty or NULL title names the session by its id), ”/0 sentinels become
// NULL, origin collapses to native/migrated, and the row-id pointers become
// integers. created_at has a CHECK to uphold, so a legacy zero is rederived
// from the session's oldest message and, failing that, from updated_at.
func migrateV1Sessions(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_sessions"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_sessions", column, fallback) }
	title, parent, project := expr("title", "NULL"), expr("parent_session_id", "''"), expr("project_id", "''")
	origin, cwd, branch := expr("origin", "''"), expr("cwd", "''"), expr("git_branch", "''")
	mode, source, window := expr("memory_mode", "'disabled'"), expr("memory_source", "''"), expr("initial_window_id", "''")
	// The row pointers: an intermediate build already stored them as integer
	// ids with NULL for none; v0 kept a TEXT id and a 0.
	compact := e.pick("legacy_fb_sessions", "compact_boundary_message_id",
		`CAST(NULLIF(`+expr("compact_boundary_id", "''")+`,'') AS INTEGER)`)
	reset := e.pick("legacy_fb_sessions", "context_reset_message_id",
		`NULLIF(`+expr("context_reset_row_id", "0")+`,0)`)
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_sessions(
  id, agent_id, title, parent_session_id, project_id, origin, cwd, git_branch,
  memory_mode, memory_source, initial_window_id, compact_boundary_message_id,
  context_reset_message_id, created_at, updated_at)
SELECT id, agent_id, title, parent, project, origin, cwd, branch, mode, source, window, compact, reset, created,
  MAX(updated_at, created)
FROM (
  SELECT l.id AS id, l.agent_id AS agent_id,
    CASE WHEN TRIM(IFNULL(%s,''))='' THEN l.id ELSE %s END AS title,
    NULLIF(%s,'') AS parent,
    NULLIF(%s,'') AS project,
    CASE WHEN %s='migrated' THEN 'migrated' ELSE 'native' END AS origin,
    %s AS cwd, %s AS branch, %s AS mode, %s AS source, %s AS window,
    %s AS compact,
    %s AS reset,
    CASE WHEN l.created_at>0 THEN l.created_at
      ELSE COALESCE((SELECT MIN(m.created_at) FROM legacy_fb_messages m WHERE m.session_id=l.id), l.updated_at) END AS created,
    l.updated_at AS updated_at
  FROM legacy_fb_sessions l
  WHERE TRIM(IFNULL(l.agent_id,''))<>''
)`,
		title, title, parent, project, origin, cwd, branch, mode, source, window, compact, reset))
}

// legacyMessageTiming is the per-row timing a v0 fb_messages row carried: the
// run it named and the window a surface stamped on it. Each expression is the
// legacy column when the table has it and "none" when a still older database
// predates it, so a file without timing simply has none to move.
type legacyMessageTiming struct {
	runID       string
	startedRaw  string
	finishedRaw string
	worked      string
	// startedMs and finishedMs are the TEXT timestamps as milliseconds since
	// the epoch, NULL for an empty value. SQLite parses a timestamp to whole
	// milliseconds; ROUND recovers exactly that value from the floating-point
	// Julian day, where CAST would truncate a hair under it to the one before.
	startedMs  string
	finishedMs string
	// timed says the table has the window columns at all; a file older than
	// them has no timing to move.
	timed bool
}

func resolveLegacyMessageTiming(ctx context.Context, conn *sql.Conn) (legacyMessageTiming, error) {
	columns, err := connTableColumnNames(ctx, conn, "legacy_fb_messages")
	if err != nil {
		return legacyMessageTiming{}, err
	}
	e := &v1Expr{conn: conn}
	t := legacyMessageTiming{
		runID:       e.get("legacy_fb_messages", "run_id", "''"),
		startedRaw:  e.get("legacy_fb_messages", "run_started_at", "''"),
		finishedRaw: e.get("legacy_fb_messages", "run_finished_at", "''"),
		worked:      e.get("legacy_fb_messages", "worked_duration_ms", "0"),
	}
	if e.err != nil {
		return legacyMessageTiming{}, e.err
	}
	ms := func(column string) string {
		return fmt.Sprintf(`CASE WHEN IFNULL(%s,'')='' THEN NULL ELSE CAST(ROUND((julianday(%s) - 2440587.5) * 86400000) AS INTEGER) END`, column, column)
	}
	t.startedMs, t.finishedMs = ms(t.startedRaw), ms(t.finishedRaw)
	t.timed = columns["run_started_at"] && columns["run_finished_at"]
	return t, nil
}

// windowed is the predicate of a row that carries a complete window.
func (t legacyMessageTiming) windowed() string {
	return fmt.Sprintf(`(IFNULL(%s,'')<>'' AND IFNULL(%s,'')<>'')`, t.startedRaw, t.finishedRaw)
}

// migrateV1Messages renames source to visibility with its value set mapped,
// drops rows no reader could ever reach (a session that does not exist, a role
// outside the enum, a legacy 'tui' source), and moves the legacy per-row
// timing to where it belongs.
//
// The same three legacy columns held two different facts. On a tool row, and
// on the user row of a shell command the user ran (the one user row a writer
// gives tool metadata), they were that row's own execution window; those
// become exec_* milliseconds. On every other row they were a copy of the run's
// window, stamped on each row of the turn; the run keeps it (see
// migrateV1RunTiming) and the row keeps nothing, so an ordinary user message
// never reads as a command with its own duration.
//
// Message ids are copied verbatim, and the table's AUTOINCREMENT high-water
// mark with them: they are the cursor every surface's scroll position and the
// compact/reset pointers are expressed in.
func migrateV1Messages(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_messages"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	expr := func(column, fallback string) string { return e.get("legacy_fb_messages", column, fallback) }
	source, model := expr("source", "'transcript'"), expr("model", "NULL")
	parts, messageID := expr("parts", "NULL"), expr("message_id", "NULL")
	usage, toolStep := expr("usage_json", "NULL"), expr("tool_step_id", "NULL")
	toolMeta := expr("tool_meta_json", "NULL")
	if e.err != nil {
		return 0, e.err
	}
	timing, err := resolveLegacyMessageTiming(ctx, conn)
	if err != nil {
		return 0, err
	}
	// A non-empty timestamp that converts to NULL is a format this migration
	// does not understand; carrying on would read it as "never timed".
	var badCount int
	if err := conn.QueryRowContext(ctx, fmt.Sprintf(`
SELECT COUNT(*) FROM legacy_fb_messages m
WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=m.session_id)
  AND ((IFNULL(%s,'')<>'' AND %s IS NULL) OR (IFNULL(%s,'')<>'' AND %s IS NULL))`,
		timing.startedRaw, timing.startedMs, timing.finishedRaw, timing.finishedMs)).Scan(&badCount); err != nil {
		return 0, err
	}
	if badCount > 0 {
		return 0, fmt.Errorf("%d legacy message rows carry a run timestamp this migration cannot parse", badCount)
	}
	execTimed := fmt.Sprintf(`(m.role='tool' OR (m.role='user' AND IFNULL(%s,'')<>'')) AND %s`, toolMeta, timing.windowed())
	// A table an intermediate build already converted keeps its own
	// visibility and execution window; a v0 table derives them from its source
	// label and the per-row timing.
	visibility := e.pick("legacy_fb_messages", "visibility",
		fmt.Sprintf(`CASE %s WHEN 'transcript' THEN 'visible' WHEN 'transcript_repaired' THEN 'repaired' WHEN 'transcript_withdrawn' THEN 'withdrawn' END`, source))
	execStart := e.pick("legacy_fb_messages", "exec_started_at_ms", fmt.Sprintf(`CASE WHEN %s THEN %s END`, execTimed, timing.startedMs))
	execFinish := e.pick("legacy_fb_messages", "exec_finished_at_ms", fmt.Sprintf(`CASE WHEN %s THEN %s END`, execTimed, timing.finishedMs))
	execDuration := e.pick("legacy_fb_messages", "exec_duration_ms", fmt.Sprintf(`CASE WHEN %s THEN IFNULL(%s,0) END`, execTimed, timing.worked))
	if e.err != nil {
		return 0, e.err
	}
	rows, err := execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_messages(
  id, session_id, run_id, role, visibility, content, parts, message_id, model,
  usage_json, tool_step_id, tool_meta_json, exec_started_at_ms,
  exec_finished_at_ms, exec_duration_ms, created_at)
SELECT id, session_id, NULLIF(run_id,''), role, visibility, content, parts, message_id, model,
  usage, tool_step, tool_meta, exec_start, exec_finish, exec_duration, created_at
FROM (
  SELECT m.id AS id, m.session_id AS session_id, %s AS run_id, m.role AS role,
    CASE %s WHEN 'visible' THEN 'visible' WHEN 'repaired' THEN 'repaired' WHEN 'withdrawn' THEN 'withdrawn' END AS visibility,
    m.content AS content, IFNULL(%s,'[]') AS parts, IFNULL(%s,'') AS message_id, IFNULL(%s,'') AS model,
    IFNULL(%s,'') AS usage, IFNULL(%s,'') AS tool_step, IFNULL(%s,'') AS tool_meta,
    %s AS exec_start,
    %s AS exec_finish,
    %s AS exec_duration,
    m.created_at AS created_at
  FROM legacy_fb_messages m
  WHERE EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=m.session_id)
)
WHERE visibility IS NOT NULL AND role IN ('user','assistant','tool','reasoning','system')`,
		timing.runID, visibility, parts, messageID, model, usage, toolStep, toolMeta,
		execStart, execFinish, execDuration))
	if err != nil {
		return 0, err
	}
	if err := carryAutoincrement(ctx, conn, "fb_messages"); err != nil {
		return 0, err
	}
	return rows, nil
}

// migrateV1RunTiming moves the run-level timing off the message rows and onto
// the run they belong to, and binds old assistant turns to a run:
//
//   - A turn that already names a run has its window and worked time written
//     to that run, read from the newest timed assistant row of the run.
//   - A turn with no run id (rows written before run binding existed) is
//     matched by its own window to a still-untimed run of the same session
//     that no other rows belong to; when nothing matches, a run row is created
//     for the turn — the turn did happen, it was simply never recorded — so
//     replay can show its "Worked for" line like any other.
//
// Timing lives on the rows only for these two cases now, so it is read from
// legacy_fb_messages, not fb_messages.
func migrateV1RunTiming(ctx context.Context, conn *sql.Conn) error {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_messages"); err != nil || !ok {
		return err
	}
	timing, err := resolveLegacyMessageTiming(ctx, conn)
	if err != nil || !timing.timed {
		return err
	}
	// a. Rows that already name a run: the newest timed assistant row wins.
	timed, err := execCopy(ctx, conn, fmt.Sprintf(`
UPDATE fb_runs SET started_at_ms=t.start_ms, finished_at_ms=t.finish_ms, worked_ms=t.worked
FROM (
  SELECT run_id, start_ms, finish_ms, worked FROM (
    SELECT %s AS run_id, %s AS start_ms, %s AS finish_ms, IFNULL(%s,0) AS worked,
      ROW_NUMBER() OVER (PARTITION BY %s ORDER BY id DESC) AS pick
    FROM legacy_fb_messages
    WHERE role='assistant' AND IFNULL(%s,'')<>'' AND %s)
  WHERE pick=1
) AS t
WHERE fb_runs.id=t.run_id`,
		timing.runID, timing.startedMs, timing.finishedMs, timing.worked, timing.runID, timing.runID, timing.windowed()))
	if err != nil {
		return err
	}

	// b. Turns with no run id: the exact timing triple is one turn's close-out
	// write, so its rows group by it; each group is matched to a run or given one.
	type legacyTurn struct {
		sessionID string
		startMs   int64
		finishMs  int64
		worked    int64
		minID     int64
		maxID     int64
	}
	groupRows, err := conn.QueryContext(ctx, fmt.Sprintf(`
SELECT session_id, MIN(%s), MIN(%s), IFNULL(%s,0), MIN(id), MAX(id)
FROM legacy_fb_messages
WHERE IFNULL(%s,'')='' AND role IN ('assistant','reasoning') AND %s
  AND EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=legacy_fb_messages.session_id)
GROUP BY session_id, %s, %s, IFNULL(%s,0)
ORDER BY MIN(id) ASC`,
		timing.startedMs, timing.finishedMs, timing.worked, timing.runID, timing.windowed(),
		timing.startedRaw, timing.finishedRaw, timing.worked))
	if err != nil {
		return err
	}
	var turns []legacyTurn
	for groupRows.Next() {
		var t legacyTurn
		if err := groupRows.Scan(&t.sessionID, &t.startMs, &t.finishMs, &t.worked, &t.minID, &t.maxID); err != nil {
			groupRows.Close()
			return err
		}
		turns = append(turns, t)
	}
	groupRows.Close()
	if err := groupRows.Err(); err != nil {
		return err
	}

	created := 0
	for _, t := range turns {
		startSec, finishSec := t.startMs/1000, t.finishMs/1000
		var matched string
		// A candidate is a top-level run of the same session, still untimed and
		// owning no rows of its own, whose creation falls in the turn's window;
		// the closest to the turn's start wins.
		err := conn.QueryRowContext(ctx, `
SELECT id FROM fb_runs
WHERE session_id=? AND parent_run_id IS NULL AND started_at_ms IS NULL
  AND created_at BETWEEN ? AND ?
  AND NOT EXISTS(SELECT 1 FROM fb_messages m WHERE m.run_id=fb_runs.id)
ORDER BY ABS(created_at - ?), created_at, id
LIMIT 1`, t.sessionID, startSec-2, finishSec+1, startSec).Scan(&matched)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if errors.Is(err, sql.ErrNoRows) {
			// No run recorded this turn; create one so its clock has a home.
			matched = fmt.Sprintf("legacy-run-%s-%d", t.sessionID, t.minID)
			if _, err := conn.ExecContext(ctx, `
INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at)
VALUES(?,?,?,?,?,?)`, matched, t.sessionID, "", string(RunStatusDone), startSec, finishSec); err != nil {
				return err
			}
			created++
		}
		if _, err := conn.ExecContext(ctx, `UPDATE fb_runs SET started_at_ms=?, finished_at_ms=?, worked_ms=? WHERE id=?`,
			t.startMs, t.finishMs, t.worked, matched); err != nil {
			return err
		}
		// Bind the whole turn — its tool rows too — to the run, so replay's
		// "Worked for" line lands after the turn it closed.
		if _, err := conn.ExecContext(ctx, `
UPDATE fb_messages SET run_id=? WHERE session_id=? AND id BETWEEN ? AND ? AND run_id IS NULL`,
			matched, t.sessionID, t.minID, t.maxID); err != nil {
			return err
		}
	}
	slog.Info("state migration run timing", "runs_timed", timed, "turns", len(turns), "turns_matched", len(turns)-created, "runs_created", created)
	return nil
}

// migrateV1SessionUIState copies each session's browsing state, dropping the
// rows whose session did not survive.
func migrateV1SessionUIState(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_session_ui_state"); err != nil || !ok {
		return 0, err
	}
	e := &v1Expr{conn: conn}
	stateJSON := e.get("legacy_fb_session_ui_state", "state_json", "NULL")
	if e.err != nil {
		return 0, e.err
	}
	return execCopy(ctx, conn, fmt.Sprintf(`INSERT INTO fb_session_ui_state(session_id, surface, state_json, updated_at)
SELECT session_id, surface, IFNULL(%s,'{}'), updated_at
FROM legacy_fb_session_ui_state
WHERE session_id IN (SELECT id FROM fb_sessions)`, stateJSON))
}

// migrateV1SessionModelState copies each session's pinned model choice, for a
// file a build that already had the table stamped at an intermediate version;
// no v0 file has one.
func migrateV1SessionModelState(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_session_model_state"); err != nil || !ok {
		return 0, err
	}
	return execCopy(ctx, conn, `INSERT INTO fb_session_model_state(session_id, provider, model, effort, updated_at)
SELECT session_id, provider, model, effort, updated_at
FROM legacy_fb_session_model_state
WHERE session_id IN (SELECT id FROM fb_sessions)`)
}

// migrateV1SessionPromptState copies the frozen prompt state byte for byte —
// it is the cached prompt prefix — dropping the rows whose session did not
// survive. Columns are named, not taken positionally, so a legacy table whose
// columns were reconciled in a different order still lands value on value.
func migrateV1SessionPromptState(ctx context.Context, conn *sql.Conn) (int64, error) {
	if ok, err := legacyTableExists(ctx, conn, "legacy_fb_session_prompt_state"); err != nil || !ok {
		return 0, err
	}
	return execCopy(ctx, conn, `INSERT INTO fb_session_prompt_state(session_id, key, value, updated_at)
SELECT session_id, key, value, updated_at
FROM legacy_fb_session_prompt_state
WHERE session_id IN (SELECT id FROM fb_sessions)`)
}

// carryAutoincrement keeps an AUTOINCREMENT table's high-water mark across the
// rebuild. The rename carried the legacy counter to legacy_<table>; copying the
// rows only advances the new counter to the largest id still present, so ids
// the legacy table handed out to rows since deleted would be issued again.
// AUTOINCREMENT exists to rule that out, and the migration keeps the promise.
func carryAutoincrement(ctx context.Context, conn *sql.Conn, table string) error {
	var legacySeq sql.NullInt64
	err := conn.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name=?`, "legacy_"+table).Scan(&legacySeq)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `UPDATE sqlite_sequence SET seq=MAX(seq, ?) WHERE name=?`, legacySeq.Int64, table); err != nil {
		return err
	}
	_, err = conn.ExecContext(ctx, `
INSERT INTO sqlite_sequence(name, seq)
SELECT ?, ? WHERE NOT EXISTS(SELECT 1 FROM sqlite_sequence WHERE name=?)`, table, legacySeq.Int64, table)
	return err
}

// fixDanglingReferences NULLs the reference columns whose target did not
// survive the migration; with foreign keys off, these are the rows
// PRAGMA foreign_key_check would otherwise reject at the end.
func fixDanglingReferences(ctx context.Context, conn *sql.Conn) error {
	for _, stmt := range []string{
		`UPDATE fb_sessions SET parent_session_id=NULL
		  WHERE parent_session_id IS NOT NULL
		    AND NOT EXISTS(SELECT 1 FROM fb_sessions p WHERE p.id=fb_sessions.parent_session_id)`,
		`UPDATE fb_sessions SET project_id=NULL
		  WHERE project_id IS NOT NULL
		    AND NOT EXISTS(SELECT 1 FROM fb_projects t WHERE t.id=fb_sessions.project_id)`,
		`UPDATE fb_sessions SET compact_boundary_message_id=NULL
		  WHERE compact_boundary_message_id IS NOT NULL
		    AND NOT EXISTS(SELECT 1 FROM fb_messages m WHERE m.id=fb_sessions.compact_boundary_message_id)`,
		`UPDATE fb_sessions SET context_reset_message_id=NULL
		  WHERE context_reset_message_id IS NOT NULL
		    AND NOT EXISTS(SELECT 1 FROM fb_messages m WHERE m.id=fb_sessions.context_reset_message_id)`,
		`UPDATE fb_messages SET run_id=NULL
		  WHERE run_id IS NOT NULL
		    AND NOT EXISTS(SELECT 1 FROM fb_runs r WHERE r.id=fb_messages.run_id)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// legacyColumnExpr is the building block of a dedicated copy: the column
// itself when the legacy table has it, the given SQL expression when a still
// older database predates the column.
func legacyColumnExpr(ctx context.Context, conn *sql.Conn, legacyTable, column, fallback string) (string, error) {
	columns, err := connTableColumnNames(ctx, conn, legacyTable)
	if err != nil {
		return "", err
	}
	if columns[strings.ToLower(column)] {
		return quoteIdent(column), nil
	}
	return "(" + fallback + ")", nil
}

// connOrdinaryTables lists user tables, excluding the sqlite_* bookkeeping,
// virtual tables, and a virtual table's shadow tables.
func connOrdinaryTables(ctx context.Context, conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(ctx,
		`SELECT name, sql FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`)
	if err != nil {
		return nil, err
	}
	type object struct{ name, ddl string }
	var all, virtual []object
	for rows.Next() {
		var o object
		if err := rows.Scan(&o.name, &o.ddl); err != nil {
			rows.Close()
			return nil, err
		}
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(o.ddl)), "CREATE VIRTUAL TABLE") {
			virtual = append(virtual, o)
			continue
		}
		all = append(all, o)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	var tables []string
	for _, o := range all {
		shadow := false
		for _, v := range virtual {
			if strings.HasPrefix(o.name, v.name+"_") {
				shadow = true
				break
			}
		}
		if !shadow {
			tables = append(tables, o.name)
		}
	}
	return tables, nil
}

// declaredSchemaObjects reads the objects schema.sql produces, by running it
// on a throwaway database — the same path a fresh state file takes, so the set
// and each object's stored text are by definition the ones the script means.
func declaredSchemaObjects(ctx context.Context) ([]schemaObject, error) {
	target, err := sql.Open(sqliteDriverName(), ":memory:")
	if err != nil {
		return nil, err
	}
	defer func() { _ = target.Close() }()
	// An unnamed in-memory database belongs to the connection that created it,
	// so a pool free to open a second one would read the shape back from a
	// database where the script never ran.
	target.SetMaxOpenConns(1)
	if _, err := target.ExecContext(ctx, schemaSQL); err != nil {
		return nil, fmt.Errorf("build declared schema: %w", err)
	}
	return readSchemaObjects(ctx, target)
}

// declaredSchemaObjectNames is the set of object names schema.sql declares.
func declaredSchemaObjectNames(ctx context.Context) (map[string]bool, error) {
	objects, err := declaredSchemaObjects(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(objects))
	for _, object := range objects {
		names[object.name] = true
	}
	return names, nil
}

type schemaObject struct {
	typ, name, table, ddl string
}

type schemaQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// stateObjectsAddedAfterV2 are the tables later versions add to schema.sql, and
// with them every index on them. A database at v2 or below lacks them by
// definition, so the v1→v2 check that tells a finished v1 file from an
// intermediate one compares everything else, and v3 creates them from their
// declared text.
var stateObjectsAddedAfterV2 = map[string]bool{
	"fb_session_model_state": true,
	// The tool-output history joined the state schema at v30 (plan 212 §3), long
	// after v2, so a v1 or v2 fixture is built without it.
	"output_records": true,
}

// stateSchemaMatchesDeclared reports whether the database holds exactly the
// objects schema.sql declares, leaving out the tables in omit (and their
// indexes) on both sides. Comparing every object catches an intermediate
// build whose sessions table happened to be final while a later task had not
// updated another table or index yet.
func stateSchemaMatchesDeclared(ctx context.Context, conn *sql.Conn, omit map[string]bool) (bool, error) {
	want, err := declaredSchemaObjects(ctx)
	if err != nil {
		return false, err
	}
	got, err := readSchemaObjects(ctx, conn)
	if err != nil {
		return false, err
	}
	keep := func(objects []schemaObject) []schemaObject {
		out := objects[:0:0]
		for _, object := range objects {
			if !omit[object.table] {
				out = append(out, object)
			}
		}
		return out
	}
	want, got = keep(want), keep(got)
	if len(got) != len(want) {
		return false, nil
	}
	for i := range want {
		if got[i] != want[i] {
			return false, nil
		}
	}
	return true, nil
}

func readSchemaObjects(ctx context.Context, q schemaQueryer) ([]schemaObject, error) {
	rows, err := q.QueryContext(ctx, `
SELECT type, name, tbl_name, sql
FROM sqlite_master
WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql IS NOT NULL
ORDER BY type, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []schemaObject
	for rows.Next() {
		var object schemaObject
		if err := rows.Scan(&object.typ, &object.name, &object.table, &object.ddl); err != nil {
			return nil, err
		}
		objects = append(objects, object)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return objects, nil
}

// connTableColumnNames reads the lower-cased names of a table's columns.
func connTableColumnNames(ctx context.Context, conn *sql.Conn, table string) (map[string]bool, error) {
	rows, err := conn.QueryContext(ctx, `SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names[strings.ToLower(name)] = true
	}
	return names, rows.Err()
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
