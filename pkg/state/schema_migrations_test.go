package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// buildLegacyV0State creates a state file in the v0 shape — the schema.sql
// released binaries declared, plus the rows the fixture pins — and returns its
// path. It writes through a plain driver connection so nothing about the
// current Open runs against it.
func buildLegacyV0State(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "legacy_v0.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, name := range []string{"legacy_v0_schema.sql", "legacy_v0_fixture.sql"} {
		script, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(script)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	return path
}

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

// TestStateMigrationMatchesFreshSchema pins the owner's rule that a migrated
// database and a freshly created one are the same database: the same schema
// objects, byte for byte, with the residual tables older binaries left behind
// gone. §4.5 checks 1 and 2.
func TestStateMigrationMatchesFreshSchema(t *testing.T) {
	ctx := context.Background()
	migrated, err := Open(ctx, buildLegacyV0State(t, t.TempDir()), nil)
	if err != nil {
		t.Fatalf("open a v0 state file: %v", err)
	}
	defer migrated.Close()

	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()

	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	got := sqliteMasterRows(ctx, t, migrated)
	want := sqliteMasterRows(ctx, t, fresh)
	if len(got) != len(want) {
		t.Fatalf("migrated database holds %d objects, fresh one holds %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("schema object %d differs:\nmigrated: %s\nfresh:    %s", i, got[i], want[i])
		}
	}

	for _, residual := range []string{"fb_jobs", "fb_work_items", "fb_todos", "fb_intel_audit"} {
		var count int
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM sqlite_master WHERE name=?`), residual).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("residual table %s survived the migration", residual)
		}
	}

	// T4: the run-level window moved off the rows and onto the run they name;
	// a turn the eta rows describe (no run id) got a run created for it, and
	// its tool row was bound to that run; the `!cmd` row keeps its own
	// execution window in exec_*.
	var rs, rf, rw int64
	if err := migrated.QueryRowContext(ctx, `SELECT started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE session_id='zeta' AND parent_run_id IS NULL AND worked_ms=120000`).Scan(&rs, &rf, &rw); err != nil {
		t.Fatalf("zeta run timing: %v", err)
	}
	if rs == 0 || rf == 0 || rw != 120000 {
		t.Fatalf("zeta run timing = %d/%d/%d, want the 120000ms window", rs, rf, rw)
	}
	var etaRunID string
	if err := migrated.QueryRowContext(ctx, `SELECT id FROM fb_runs WHERE session_id='eta' AND worked_ms=90000`).Scan(&etaRunID); err != nil {
		t.Fatalf("eta run timing: %v", err)
	}
	if !strings.HasPrefix(etaRunID, "legacy-run-eta-") {
		t.Fatalf("eta run id = %q, want the created legacy run", etaRunID)
	}
	var bound, execTool, execCmd int
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM fb_messages WHERE session_id='eta' AND run_id=?`), etaRunID).Scan(&bound); err != nil {
		t.Fatal(err)
	}
	// The assistant rows bracket the turn; the tool row between them is part
	// of it. The `!cmd` row is its own thing — a command the user ran, with no
	// run — so it stays unbound.
	if bound != 3 {
		t.Fatalf("eta rows bound to the created run = %d, want the two assistant rows and the tool row between them", bound)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages WHERE message_id='m-eta-2' AND exec_started_at_ms IS NOT NULL AND exec_duration_ms=5000`).Scan(&execTool); err != nil {
		t.Fatal(err)
	}
	if execTool != 1 {
		t.Fatal("tool row lost its exec timing")
	}
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages WHERE message_id='m-eta-3' AND exec_duration_ms=2000`).Scan(&execCmd); err != nil {
		t.Fatal(err)
	}
	if execCmd != 1 {
		t.Fatal("!cmd user row lost its exec timing")
	}
	// An ordinary user message that carried the run's window keeps none of it:
	// the window is the run's, and a user row with exec timing reads as a
	// shell command.
	var plainUserExec sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT exec_started_at_ms FROM fb_messages WHERE message_id='m-eta-5'`).Scan(&plainUserExec); err != nil {
		t.Fatal(err)
	}
	if plainUserExec.Valid {
		t.Fatal("an ordinary user message must not take the run's window as its own exec timing")
	}
	// A call that finished inside a millisecond keeps its window with a zero
	// duration instead of failing the triple's all-or-nothing CHECK.
	var fastStart, fastFinish, fastDuration sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT exec_started_at_ms, exec_finished_at_ms, exec_duration_ms FROM fb_messages WHERE message_id='m-eta-6'`).Scan(&fastStart, &fastFinish, &fastDuration); err != nil {
		t.Fatal(err)
	}
	if !fastStart.Valid || fastStart.Int64 != 1790503230123 || fastFinish.Int64 != fastStart.Int64 || !fastDuration.Valid || fastDuration.Int64 != 0 {
		t.Fatalf("instant tool window = %v/%v/%v, want 1790503230123/1790503230123/0", fastStart, fastFinish, fastDuration)
	}
	// The assistant row of a timed run carries no exec timing of its own.
	var assistantExec sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT exec_started_at_ms FROM fb_messages WHERE message_id='m-eta-1'`).Scan(&assistantExec); err != nil {
		t.Fatal(err)
	}
	if assistantExec.Valid {
		t.Fatal("assistant row must not carry row-level exec timing")
	}

	// T3: one wait per run (the long-run switch beats the newer shell wait),
	// its source blob split into typed columns; the orphan run's wait and the
	// unresolvable actions are gone; actions carry the session their payload
	// recorded or their wait's run resolved to.
	var waitAction, waitTool, waitOwner string
	var waitClaimed sql.NullInt64
	var elevation int
	if err := migrated.QueryRowContext(ctx, `SELECT action_id, tool_name, resume_owner, resume_claimed_at_ms, profile_elevation FROM fb_run_waits WHERE run_id='rz-top'`).Scan(&waitAction, &waitTool, &waitOwner, &waitClaimed, &elevation); err != nil {
		t.Fatal(err)
	}
	if waitAction != "a-z1" || waitTool != "long_run_async_switch" || waitOwner != "proc-1" || !waitClaimed.Valid || waitClaimed.Int64 != 1690000000123 || elevation != 1 {
		t.Fatalf("picked wait = (%s,%s,%s,%v,%d), want a-z1's typed columns", waitAction, waitTool, waitOwner, waitClaimed, elevation)
	}
	var subagentRun sql.NullString
	if err := migrated.QueryRowContext(ctx, `SELECT subagent_run_id FROM fb_run_waits WHERE run_id='rz-top'`).Scan(&subagentRun); err != nil {
		t.Fatal(err)
	}
	if !subagentRun.Valid || subagentRun.String != "rz-sub" {
		t.Fatalf("subagent_run_id = %v, want rz-sub", subagentRun)
	}
	var waitCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_run_waits`).Scan(&waitCount); err != nil {
		t.Fatal(err)
	}
	if waitCount != 2 { // rz-top's pick + rz-sub's wait; the orphan run's wait dropped
		t.Fatalf("waits after migration = %d, want 2", waitCount)
	}
	for _, action := range []struct{ id, session string }{
		{"a-z1", "zeta"}, {"a-z2", "zeta"}, {"a-z3", "zeta"},
	} {
		var session string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT session_id FROM fb_actions WHERE id=?`), action.id).Scan(&session); err != nil {
			t.Fatalf("action %s: %v", action.id, err)
		}
		if session != action.session {
			t.Fatalf("action %s session = %q, want %q", action.id, session, action.session)
		}
	}
	for _, dropped := range []string{"a-lost", "a-ghost"} {
		var n int
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM fb_actions WHERE id=?`), dropped).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("action %s survived but belongs to no conversation", dropped)
		}
	}
	var orphanRun int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_runs WHERE id='rz-orphan'`).Scan(&orphanRun); err != nil {
		t.Fatal(err)
	}
	if orphanRun != 0 {
		t.Fatal("run of a session that does not exist survived")
	}

	// Rows the fixture pinned survive the rebuild byte for byte, with the
	// sentinel shapes normalized: a NULL/blank title names the session by its
	// id, and the legacy 'tui' source never had a reader, so its rows are
	// dropped rather than carried as unreachable ones.
	var alphaTitle string
	if err := migrated.QueryRowContext(ctx, `SELECT title FROM fb_sessions WHERE id='alpha'`).Scan(&alphaTitle); err != nil {
		t.Fatal(err)
	}
	if alphaTitle != "alpha" {
		t.Fatalf("alpha title = %q, want the id the NULL v0 title normalizes to", alphaTitle)
	}
	var tuiRows int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages WHERE content='beta tui echo' OR content='delta tui row'`).Scan(&tuiRows); err != nil {
		t.Fatal(err)
	}
	if tuiRows != 0 {
		t.Fatalf("legacy 'tui' rows after migration = %d, want them dropped (no reader ever saw them)", tuiRows)
	}
	var maxID int
	if err := migrated.QueryRowContext(ctx, `SELECT MAX(id) FROM fb_messages`).Scan(&maxID); err != nil {
		t.Fatal(err)
	}
	// The fixture's last message id is 18 (T2 added ids 9-11, T3 added 12-13,
	// T4 added 14-18); the dropped tui/out-of-enum/orphan rows do not shift
	// the survivors, which keep their ids verbatim.
	if maxID != 18 {
		t.Fatalf("max message id after migration = %d, want the ids the v0 rows carried", maxID)
	}

	// T5: the run-step ledger is folded into the one event log. The events keep
	// the order their cursor gave them, and the migrated steps land where the
	// conversation drew them: seq 1 before the turn's start, seq 2 after it,
	// the main plan update after the twin tool completion. Everything else the
	// ledger held is gone — a step an event already stood for, and every step
	// kind that has a canonical event or no reader. The fixture's two stored
	// stream deltas (evt-child-delta, evt-norun) are removed by the v11
	// migration: they carry no agent_id, so they are the main agent's own
	// fragments, which nothing reads.
	type storedEvent struct{ id, runID, typ string }
	var merged []storedEvent
	eventRows, err := migrated.QueryContext(ctx, `
SELECT event_id, IFNULL(run_id,''), event_type FROM fb_session_events ORDER BY sequence`)
	if err != nil {
		t.Fatal(err)
	}
	for eventRows.Next() {
		var evt storedEvent
		if err := eventRows.Scan(&evt.id, &evt.runID, &evt.typ); err != nil {
			eventRows.Close()
			t.Fatal(err)
		}
		merged = append(merged, evt)
	}
	eventRows.Close()
	if err := eventRows.Err(); err != nil {
		t.Fatal(err)
	}
	wantOrder := []storedEvent{
		{"evt-rz-top-1", "rz-top", event.RunEventToolStarted},
		{"evt-turn-start", "rz-top", event.RunEventTurnStarted},
		{"evt-rz-top-2", "rz-top", event.RunEventToolCompleted},
		{"evt-twin", "rz-top", event.RunEventToolCompleted},
		{"evt-rz-top-7", "rz-top", event.RunEventPlanUpdated},
		{"evt-main-done", "rz-top", event.RunEventTurnCompleted},
	}
	if len(merged) != len(wantOrder) {
		t.Fatalf("merged events = %+v, want %d rows", merged, len(wantOrder))
	}
	for i, want := range wantOrder {
		if merged[i] != want {
			t.Fatalf("merged event %d = %+v, want %+v (all: %+v)", i, merged[i], want, merged)
		}
	}

	// The migrated tool steps carry the canonical payload shape, not the
	// ledger's, and the plan update is the plan itself rather than the step
	// envelope that held it.
	var stepID, toolName, filePath string
	if err := migrated.QueryRowContext(ctx, `
SELECT payload_json->>'$.step_id', payload_json->>'$.tool_name', payload_json->>'$.tool_meta.input.file_path'
FROM fb_session_events WHERE event_id='evt-rz-top-1'`).Scan(&stepID, &toolName, &filePath); err != nil {
		t.Fatal(err)
	}
	if stepID != "call-migrate" || toolName != "read_file" || filePath != "/repo/a.go" {
		t.Fatalf("migrated started payload = (%q,%q,%q), want the canonical tool shape", stepID, toolName, filePath)
	}
	var duration float64
	var body string
	if err := migrated.QueryRowContext(ctx, `
SELECT payload_json->>'$.duration_seconds', payload_json->>'$.output.content'
FROM fb_session_events WHERE event_id='evt-rz-top-2'`).Scan(&duration, &body); err != nil {
		t.Fatal(err)
	}
	if duration != 2.5 || body != "body" {
		t.Fatalf("migrated completed payload = (%v,%q), want the 2.5s window and its output", duration, body)
	}
	var planTitle string
	var nested sql.NullString
	if err := migrated.QueryRowContext(ctx, `
SELECT payload_json->>'$.title', payload_json->'$.plan_update'
FROM fb_session_events WHERE event_id='evt-rz-top-7'`).Scan(&planTitle, &nested); err != nil {
		t.Fatal(err)
	}
	if planTitle != "Main plan" || nested.Valid {
		t.Fatalf("migrated plan update = (%q,%v), want the plan itself with no step envelope", planTitle, nested)
	}

	// T6: a file's two location columns flatten into one storage_key — the
	// local one from storage_relpath, the s3 one from oss_key, with its bucket
	// and parse error carried to their current names. The workspace_file row
	// (a shape no writer produced) and the row whose session never existed are
	// gone.
	var localKey, localBucket, localParsed, localErr string
	if err := migrated.QueryRowContext(ctx, `
SELECT storage_key, storage_bucket, parsed_text_path, parse_error FROM fb_files WHERE id='f-local'`).
		Scan(&localKey, &localBucket, &localParsed, &localErr); err != nil {
		t.Fatal(err)
	}
	if localKey != "ab/f-local.txt" || localBucket != "" || localParsed != "f-local.txt" || localErr != "" {
		t.Fatalf("local file = (%q,%q,%q,%q), want storage_key from storage_relpath", localKey, localBucket, localParsed, localErr)
	}
	var s3Key, s3Bucket, s3Err string
	if err := migrated.QueryRowContext(ctx, `
SELECT storage_key, storage_bucket, parse_error FROM fb_files WHERE id='f-s3'`).
		Scan(&s3Key, &s3Bucket, &s3Err); err != nil {
		t.Fatal(err)
	}
	if s3Key != "ab/f-s3.pdf" || s3Bucket != "bucket-1" || s3Err != "parse boom" {
		t.Fatalf("s3 file = (%q,%q,%q), want storage_key from oss_key and its bucket", s3Key, s3Bucket, s3Err)
	}
	var fileCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_files`).Scan(&fileCount); err != nil {
		t.Fatal(err)
	}
	if fileCount != 2 {
		t.Fatalf("files after migration = %d, want the two attachment rows", fileCount)
	}

	// T7: a job keeps its project link only when the project survived, and a
	// last run of 0 becomes NULL; a fire's tenant falls back to its job's and a
	// fire resolvable neither way is dropped; a paused heartbeat is a NULL next
	// fire, and a beat of a missing session is gone.
	var liveProject sql.NullString
	var liveLastRun sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT project_id, last_run_at FROM fb_cron_jobs WHERE id='job-live'`).Scan(&liveProject, &liveLastRun); err != nil {
		t.Fatal(err)
	}
	if !liveProject.Valid || liveProject.String != "prj-live" || !liveLastRun.Valid || liveLastRun.Int64 != 7100 {
		t.Fatalf("live job = (%v,%v), want its project and last run", liveProject, liveLastRun)
	}
	// A cron job with no project does not survive: every cron job belongs to a
	// project after v9.
	var danglingCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_cron_jobs WHERE id='job-dangling'`).Scan(&danglingCount); err != nil {
		t.Fatal(err)
	}
	if danglingCount != 0 {
		t.Fatalf("a projectless cron job survived the migration")
	}
	var runCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_cron_runs`).Scan(&runCount); err != nil {
		t.Fatal(err)
	}
	if runCount != 2 {
		t.Fatalf("cron runs after migration = %d, want the resolvable pair", runCount)
	}
	var fallbackAgent string
	if err := migrated.QueryRowContext(ctx, `SELECT agent_id FROM fb_cron_runs WHERE session_id='cron-s2'`).Scan(&fallbackAgent); err != nil {
		t.Fatal(err)
	}
	if fallbackAgent != "main" {
		t.Fatalf("fire agent = %q, want its job's tenant", fallbackAgent)
	}
	var runningFinished sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT finished_at FROM fb_cron_runs WHERE session_id='cron-s3'`).Scan(&runningFinished); err != sql.ErrNoRows {
		t.Fatalf("a fire with no resolvable tenant survived: %v", err)
	}
	var beatCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_heartbeats`).Scan(&beatCount); err != nil {
		t.Fatal(err)
	}
	if beatCount != 2 {
		t.Fatalf("heartbeats after migration = %d, want the two live sessions", beatCount)
	}
	var activeNext, pausedNext sql.NullInt64
	if err := migrated.QueryRowContext(ctx, `SELECT next_run_at FROM fb_heartbeats WHERE session_id='alpha'`).Scan(&activeNext); err != nil {
		t.Fatal(err)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT next_run_at FROM fb_heartbeats WHERE session_id='beta'`).Scan(&pausedNext); err != nil {
		t.Fatal(err)
	}
	if !activeNext.Valid || activeNext.Int64 != 7400 || pausedNext.Valid {
		t.Fatalf("heartbeat schedule = (active=%v, paused=%v), want the paused one NULL", activeNext, pausedNext)
	}

	// T8: a stage-one output survives only when its thread and tenant both
	// match a live session; a NULL usage_count becomes 0 and a non-zero
	// phase-2 flag collapses to 1. The search index is derived, so the
	// migration clears it and the next search rebuilds it.
	var stage1Count int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs`).Scan(&stage1Count); err != nil {
		t.Fatal(err)
	}
	if stage1Count != 2 {
		t.Fatalf("stage-one rows after migration = %d, want the two matching threads", stage1Count)
	}
	var alphaUsage, alphaSelected int
	if err := migrated.QueryRowContext(ctx, `SELECT usage_count, selected_for_phase2 FROM fb_memory_stage1_outputs WHERE thread_id='alpha'`).Scan(&alphaUsage, &alphaSelected); err != nil {
		t.Fatal(err)
	}
	if alphaUsage != 0 || alphaSelected != 1 {
		t.Fatalf("alpha stage-one = (usage=%d, selected=%d), want 0 and 1", alphaUsage, alphaSelected)
	}
	var jobCount, indexCount, ftsCount int
	for _, q := range []struct {
		sql string
		out *int
	}{
		{"SELECT COUNT(*) FROM fb_memory_jobs", &jobCount},
		{"SELECT COUNT(*) FROM fb_memory_index_files", &indexCount},
		{"SELECT COUNT(*) FROM fb_memory_fts", &ftsCount},
	} {
		if err := migrated.QueryRowContext(ctx, q.sql).Scan(q.out); err != nil {
			t.Fatal(err)
		}
	}
	if jobCount != 2 {
		t.Fatalf("memory jobs after migration = %d, want the two ledger rows", jobCount)
	}
	if indexCount != 0 || ftsCount != 0 {
		t.Fatalf("search index after migration = (files=%d, fts=%d), want it cleared", indexCount, ftsCount)
	}
}

// TestStateV11UpgradesToV12AddsProjectFileColumns pins the two columns this
// version adds. A database that predates them — modelled by dropping them from
// the current schema and lowering the version — gains them with their default
// when it is opened again, and its version moves forward.
// TestStateV15UpgradesToV16AddsImageRefusals pins the table this version adds.
// A database that predates it — modelled by dropping it from the current schema
// and lowering the version — gains it when it is opened again, with the five
// columns the record needs. Nothing else is rewritten: the sessions and their
// model state survive, because the addition carries no rewrite.
// A v16 database gains fb_session_permission_state on open, nothing existing
// is rewritten, and the new table starts empty — legacy YOLO sessions are
// inferred at read time, never by a migration scan.
func TestStateV16UpgradesToV17AddsPermissionState(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_session_model_state(session_id, provider, model, effort, updated_at) VALUES('s','deepseek','deepseek-v4-pro','',10)`,
		`DROP TABLE fb_session_permission_state`,
		`PRAGMA user_version = 16`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v16 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	want := map[string]bool{"session_id": true, "preset": true, "source": true, "updated_at": true}
	rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('fb_session_permission_state')`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("fb_session_permission_state columns = %v, want %v", got, want)
	}
	for name := range want {
		if !got[name] {
			t.Fatalf("fb_session_permission_state is missing column %q", name)
		}
	}

	// Old data survives untouched. The v16→v17 step adds the table empty and
	// infers nothing from history — a legacy --yolo session is recognised at
	// read time, never by a scan — but the schema does not stop there: plan
	// 203's backfill gives the session the default row a new one is born with.
	// What this test still pins is that the row is that default, not an
	// inferred full-access one.
	var model string
	if err := migrated.QueryRowContext(ctx, `SELECT model FROM fb_session_model_state WHERE session_id='s'`).Scan(&model); err != nil || model != "deepseek-v4-pro" {
		t.Fatalf("v16 model row after upgrade = %q err=%v, want deepseek-v4-pro", model, err)
	}
	var rows17 int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_session_permission_state`).Scan(&rows17); err != nil || rows17 != 1 {
		t.Fatalf("fb_session_permission_state after migration has %d rows err=%v, want 1 (the default row for the session that had none)", rows17, err)
	}
	var preset, source string
	if err := migrated.QueryRowContext(ctx, `SELECT preset, source FROM fb_session_permission_state WHERE session_id='s'`).Scan(&preset, &source); err != nil {
		t.Fatal(err)
	}
	if preset != "workspace_write" || source != "default" {
		t.Fatalf("backfilled row = %q/%q, want workspace_write/default (never an inferred yolo row)", preset, source)
	}
}

// TestStateV17UpgradesToV18AddsLLMAttempts pins the table this version adds:
// the attempt ledger. A database that predates it — modelled by dropping the
// table from the current schema and lowering the version — gains it on the
// next open, with the row shape the ledger writes. Nothing existing is
// rewritten, and no backfill runs: runs that predate the ledger have no
// attempt rows, which is the truth.
func TestStateV17UpgradesToV18AddsLLMAttempts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s')`,
		`DROP TABLE fb_llm_attempts`,
		`PRAGMA user_version = 17`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v17 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	want := map[string]bool{"id": true, "run_id": true, "call": true, "attempt": true, "streaming": true,
		"status": true, "error": true, "wait_ms": true, "elapsed_ms": true,
		"input_tokens": true, "output_tokens": true, "outcome": true, "created_at_ms": true}
	rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('fb_llm_attempts')`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("fb_llm_attempts columns = %v, want %v", got, want)
	}
	for name := range want {
		if !got[name] {
			t.Fatalf("fb_llm_attempts is missing column %q", name)
		}
	}
	// The index reads a run's rows in the order they happened.
	var idx int
	if err := migrated.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fb_llm_attempts_run'`).Scan(&idx); err != nil || idx != 1 {
		t.Fatalf("idx_fb_llm_attempts_run present = %d err=%v, want 1", idx, err)
	}

	// Old data survives untouched; the new table starts empty and writes.
	var sessions int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE id='s'`).Scan(&sessions); err != nil || sessions != 1 {
		t.Fatalf("sessions after upgrade = %d err=%v, want 1", sessions, err)
	}
	runs := &RunStore{DB: migrated}
	if err := runs.InsertLLMAttempt(ctx, LLMAttempt{RunID: "no-such-run", Call: 1, Attempt: 1, Outcome: LLMAttemptFailed}); err == nil {
		t.Fatal("insert with an unknown run id = accepted, want the foreign key to refuse it")
	}
	var rows18 int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_llm_attempts`).Scan(&rows18); err != nil || rows18 != 0 {
		t.Fatalf("fb_llm_attempts after migration has %d rows err=%v, want 0 (no backfill)", rows18, err)
	}
}

func TestStateV18UpgradesToV19AddsRunLLMTime(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_runs(id, session_id, input_text, status, usage_completion_tokens, created_at, updated_at)
		 VALUES('r','s','turn','done',500,10,10)`,
		`ALTER TABLE fb_runs DROP COLUMN usage_llm_ms`,
		`PRAGMA user_version = 18`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v18 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	// The column is back with its declared shape, and the run that predates
	// it reads as 0 — no duration recorded, so no rate from its tokens.
	var declared int
	if err := migrated.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_runs') WHERE name='usage_llm_ms' AND dflt_value='0' AND "notnull"=1`).Scan(&declared); err != nil || declared != 1 {
		t.Fatalf("usage_llm_ms declared DEFAULT 0 NOT NULL = %d err=%v, want 1", declared, err)
	}
	runs := &RunStore{DB: migrated}
	var legacy int
	if err := migrated.QueryRowContext(ctx, `SELECT usage_llm_ms FROM fb_runs WHERE id='r'`).Scan(&legacy); err != nil {
		t.Fatalf("read usage_llm_ms of a pre-v19 run: %v", err)
	}
	if legacy != 0 {
		t.Fatalf("usage_llm_ms of a pre-v19 run = %d, want 0 (no backfill)", legacy)
	}
	if tokens, ms, err := runs.SessionOutputRate(ctx, "s"); err != nil || tokens != 0 || ms != 0 {
		t.Fatalf("SessionOutputRate of a pre-v19 run = %d / %d err=%v, want 0 / 0", tokens, ms, err)
	}
	if err := runs.SetRunUsage(ctx, "r", LastRunUsage{CompletionTokens: 500, LLMMs: 2_500}); err != nil {
		t.Fatalf("set usage on a v19 store: %v", err)
	}
	if tokens, ms, err := runs.SessionOutputRate(ctx, "s"); err != nil || tokens != 500 || ms != 2_500 {
		t.Fatalf("SessionOutputRate after a write = %d / %d err=%v, want 500 / 2500", tokens, ms, err)
	}
}

func TestStateV15UpgradesToV16AddsImageRefusals(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_session_model_state(session_id, provider, model, effort, updated_at) VALUES('s','deepseek','deepseek-v4-pro','',10)`,
		`DROP TABLE fb_session_image_refusals`,
		`PRAGMA user_version = 15`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v15 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	want := map[string]bool{"session_id": true, "provider": true, "model": true, "media": true, "reason": true, "observed_at": true}
	rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('fb_session_image_refusals')`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if len(got) != len(want) {
		t.Fatalf("fb_session_image_refusals has %d columns %v, want %d %v", len(got), got, len(want), want)
	}
	for name := range want {
		if !got[name] {
			t.Fatalf("fb_session_image_refusals is missing column %q (has %v)", name, got)
		}
	}
	// The rows that were already there are untouched.
	var model string
	if err := migrated.QueryRowContext(ctx, `SELECT model FROM fb_session_model_state WHERE session_id='s'`).Scan(&model); err != nil {
		t.Fatalf("model state did not survive the addition: %v", err)
	}
	if model != "deepseek-v4-pro" {
		t.Fatalf("model state = %q, want the row that was there", model)
	}
}

func TestStateV11UpgradesToV12AddsProjectFileColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`ALTER TABLE fb_files DROP COLUMN project_path`,
		`ALTER TABLE fb_projects DROP COLUMN last_attach_dir`,
		`PRAGMA user_version = 11`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v11 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)

	for _, col := range []struct{ table, name string }{
		{"fb_files", "project_path"},
		{"fb_projects", "last_attach_dir"},
	} {
		var n int
		if err := migrated.QueryRowContext(ctx,
			dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`), col.table, col.name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s.%s must exist after the migration (found %d)", col.table, col.name, n)
		}
	}
}

// TestStateV19UpgradesToV20AddsProjectTypeColumns pins the columns this
// version adds to both tables. A database that predates them — modelled by
// dropping them from the current schema and lowering the version — gains them
// when it is opened again, its version moves forward, and the rows written
// before the columns existed read as coding: the kind every project and every
// conversation was before project types existed (owner 2026-10-26).
func TestStateV19UpgradesToV20AddsProjectTypeColumns(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	projects := NewProjectStore(db, "main")
	sessions := NewSessionStore(db, "main")
	p, err := projects.Create(ctx, CreateProjectInput{Name: "old", Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.EnsureAt(ctx, "old-session", "old-session", SessionBirth{ProjectID: p.ID}); err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`ALTER TABLE fb_sessions DROP COLUMN project_type`,
		`ALTER TABLE fb_projects DROP COLUMN project_type`,
		`PRAGMA user_version = 19`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v19 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)

	for _, col := range []struct{ table, name string }{
		{"fb_projects", "project_type"},
		{"fb_sessions", "project_type"},
	} {
		var n int
		if err := migrated.QueryRowContext(ctx,
			dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`), col.table, col.name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("%s.%s must exist after the migration (found %d)", col.table, col.name, n)
		}
	}
	var projectType, sessionType string
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT project_type FROM fb_projects WHERE id=?`), p.ID).Scan(&projectType); err != nil {
		t.Fatal(err)
	}
	if projectType != ProjectTypeCoding {
		t.Fatalf("a pre-existing project must read as coding, got %q", projectType)
	}
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT project_type FROM fb_sessions WHERE id=?`), "old-session").Scan(&sessionType); err != nil {
		t.Fatal(err)
	}
	if sessionType != ProjectTypeCoding {
		t.Fatalf("a pre-existing session must read as coding, got %q", sessionType)
	}
}

// TestStateV12UpgradesToV13AddsFirstTokenColumn pins the column this version
// adds. A database that predates it — modelled by dropping it from the current
// schema and lowering the version — gains it when it is opened again, its
// version moves forward, and the run references stay intact. The column is
// nullable with no default: a run that never measured the wait reads NULL
// rather than a guessed zero.
func TestStateV12UpgradesToV13AddsFirstTokenColumn(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`ALTER TABLE fb_runs DROP COLUMN first_token_ms`,
		`PRAGMA user_version = 12`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v12 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	var n int
	if err := migrated.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pragma_table_info('fb_runs') WHERE name='first_token_ms'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("fb_runs.first_token_ms must exist after the migration (found %d)", n)
	}
	var notNull int
	var dflt sql.NullString
	if err := migrated.QueryRowContext(ctx,
		`SELECT "notnull", dflt_value FROM pragma_table_info('fb_runs') WHERE name='first_token_ms'`).Scan(&notNull, &dflt); err != nil {
		t.Fatal(err)
	}
	if notNull != 0 || dflt.Valid {
		t.Fatalf("first_token_ms = notnull %d default %q, want a nullable column with no default", notNull, dflt.String)
	}
}

// TestStateOpenIsIdempotentAtCurrentVersion pins §4.5 check 5: opening a
// database already at the current version runs no DDL at all.
func TestStateOpenIsIdempotentAtCurrentVersion(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0State(t, t.TempDir())
	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := sqliteMasterRows(ctx, t, migrated)
	if err := migrated.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := sqliteMasterRows(ctx, t, reopened)
	requireSchemaVersion(ctx, t, reopened, stateSchemaVersion)
	if len(before) != len(after) {
		t.Fatalf("reopen changed the schema: %d objects before, %d after", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("reopen changed schema object %d:\nbefore: %s\nafter:  %s", i, before[i], after[i])
		}
	}
}

// TestStateMigrationRepairsPrematureV1Version reproduces databases opened by
// an intermediate migration build: user_version said v1 while the tables were
// still in the legacy shape. Open must rebuild that schema instead of trusting
// the stale version and later failing on compact_boundary_message_id.
func TestStateMigrationRepairsPrematureV1Version(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0StateWith(t, `
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, compact_boundary_id, cwd)
VALUES('s','main','session',10,10,'','/repo/s');
INSERT INTO fb_messages(session_id, role, content, created_at)
VALUES('s','user','before upgrade',10);`)
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 1`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open prematurely versioned state file: %v", err)
	}
	defer db.Close()
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)

	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	columns, err := connTableColumnNames(ctx, conn, "fb_sessions")
	if closeErr := conn.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	if !columns["compact_boundary_message_id"] || columns["compact_boundary_id"] {
		t.Fatalf("session columns after repair = %v", columns)
	}
	var content string
	if err := db.QueryRowContext(ctx, `SELECT content FROM fb_messages WHERE session_id='s'`).Scan(&content); err != nil {
		t.Fatal(err)
	}
	if content != "before upgrade" {
		t.Fatalf("message after repair = %q", content)
	}
	store := NewSessionStore(db, "main")
	boundaryID, err := store.compactBoundaryRowID(ctx, db, "s")
	if err != nil {
		t.Fatalf("read compact boundary after repair: %v", err)
	}
	if boundaryID != 0 {
		t.Fatalf("compact boundary after repair = %d, want none", boundaryID)
	}
	if _, err := store.Append(ctx, "s", "user", "after upgrade"); err != nil {
		t.Fatalf("append after repair: %v", err)
	}
}

// buildLegacyV0StateWith creates a v0 state file holding only the rows script
// inserts, then applies alter, so a test can pin one migration rule — or a
// still older shape — without the whole fixture.
func buildLegacyV0StateWith(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "legacy_v0.sqlite")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	schema, err := os.ReadFile(filepath.Join("testdata", "legacy_v0_schema.sql"))
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{string(schema), script} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("build legacy state: %v", err)
		}
	}
	return path
}

// TestMigrationLeavesThePoolAtTheOrdinaryBusyTimeout pins that the long lock
// wait a migration takes for itself does not leak: the connection it used goes
// back to the pool, and the next ordinary statement must fail after the DSN's
// five seconds, not wait ten minutes behind another writer.
func TestMigrationLeavesThePoolAtTheOrdinaryBusyTimeout(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, buildLegacyV0State(t, t.TempDir()), nil)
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

// TestStateMigrationKeepsTheMessageIDHighWater pins AUTOINCREMENT across the
// rebuild: an id the v0 table already handed out — to a row deleted since — is
// never issued again.
func TestStateMigrationKeepsTheMessageIDHighWater(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0StateWith(t, `
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at) VALUES('s','main','s',10,10);
INSERT INTO fb_messages(session_id, role, content, created_at) VALUES('s','user','kept',10),('s','user','deleted later',11);
DELETE FROM fb_messages WHERE content='deleted later';
INSERT INTO fb_cron_jobs(id, agent_id, schedule, created_at, updated_at) VALUES('job','main','every 1h',10,10);
INSERT INTO fb_cron_runs(job_id, agent_id, started_at) VALUES('job','main',10),('job','main',11);
DELETE FROM fb_cron_runs WHERE started_at=11;`)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := NewSessionStore(db, "main").Append(ctx, "s", "user", "after the upgrade")
	if err != nil {
		t.Fatal(err)
	}
	if id != 3 {
		t.Fatalf("first message id after migration = %d, want 3 (id 2 was issued before)", id)
	}
	runID, err := (&CronStore{DB: db}).StartRun(ctx, CronRun{JobID: "job", AgentID: "main", Trigger: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if runID != 3 {
		t.Fatalf("first cron run id after migration = %d, want 3 (id 2 was issued before)", runID)
	}
}

// TestStateMigrationDropsRunsWhoseParentIsGone pins that a child run hanging
// off a parent the v0 file no longer holds goes with it — subtree and all —
// the way the parent link's ON DELETE CASCADE would have taken it, instead of
// failing the foreign-key check and leaving the database unopenable.
func TestStateMigrationDropsRunsWhoseParentIsGone(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0StateWith(t, `
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd) VALUES('s','main','s',10,10,'/repo/s');
INSERT INTO fb_runs(id, session_id, input_text, status, parent_run_id, created_at, updated_at) VALUES
 ('top','s','hi','done','',10,10),
 ('child','s','sub','done','top',11,11),
 ('stray','s','sub','done','gone',12,12),
 ('stray-grandchild','s','sub','done','stray',13,13);
INSERT INTO fb_messages(session_id, run_id, role, content, created_at) VALUES('s','stray','assistant','stray answer',12);
INSERT INTO fb_session_events(session_id, event_id, run_id, event_type, payload_json, occurred_at_ms) VALUES('s','evt-stray','stray-grandchild','assistant_delta','{}',13000);`)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v0 file with a dangling parent run: %v", err)
	}
	defer db.Close()
	requireForeignKeysClean(ctx, t, db)
	rows, err := db.QueryContext(ctx, `SELECT id FROM fb_runs ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if strings.Join(ids, ",") != "child,top" {
		t.Fatalf("runs after migration = %v, want the orphaned subtree gone", ids)
	}
	var runID sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT run_id FROM fb_messages WHERE content='stray answer'`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if runID.Valid {
		t.Fatalf("message of a dropped run still names it: %v", runID)
	}
}

// TestStateMigrationToleratesMessagesOlderThanRunTiming pins the "any older
// shape" promise for the timing move: a file whose fb_messages predates the
// run id and the per-row timing columns has no timing to move, and migrates.
func TestStateMigrationToleratesMessagesOlderThanRunTiming(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0StateWith(t, `
DROP INDEX idx_fb_messages_session_run;
ALTER TABLE fb_messages DROP COLUMN run_id;
ALTER TABLE fb_messages DROP COLUMN run_started_at;
ALTER TABLE fb_messages DROP COLUMN run_finished_at;
ALTER TABLE fb_messages DROP COLUMN worked_duration_ms;
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd) VALUES('s','main','s',10,10,'/repo/s');
INSERT INTO fb_messages(session_id, role, content, created_at) VALUES('s','user','hello',10),('s','assistant','hi',11);`)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v0 file older than run timing: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages WHERE session_id='s' AND run_id IS NULL AND exec_started_at_ms IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("untimed rows after migration = %d, want both", n)
	}
}

// TestStateMigrationDedupesStepsWithinTheirOwnConversation pins that a step is
// recognised as already recorded only by an event of its own conversation: a
// provider's call id is unique within a conversation, and another
// conversation that reused it must not swallow this one's tool call.
func TestStateMigrationDedupesStepsWithinTheirOwnConversation(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0StateWith(t, `
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd) VALUES('a','main','a',10,10,'/repo/a'),('b','main','b',10,10,'/repo/b');
INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at) VALUES('run-a','a','hi','done',10,10),('run-b','b','hi','done',10,10);
INSERT INTO fb_session_events(session_id, event_id, run_id, event_type, payload_json, occurred_at_ms) VALUES
 ('b','evt-b','run-b','tool_call_completed','{"kind":"tool_call_completed","step_id":"call_0","tool_name":"shell"}',10000);
INSERT INTO fb_run_steps(run_id, seq, event_type, payload_json, created_at) VALUES
 ('run-a',1,'tool_call_completed','{"kind":"tool_call_completed","step_id":"call_0","tool_name":"read_file","output":{}}',11),
 ('run-b',1,'tool_call_completed','{"kind":"tool_call_completed","step_id":"call_0","tool_name":"shell","output":{}}',11);`)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	counts := map[string]int{}
	rows, err := db.QueryContext(ctx, `SELECT session_id, COUNT(*) FROM fb_session_events WHERE event_type='tool_call_completed' GROUP BY session_id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sid string
		var n int
		if err := rows.Scan(&sid, &n); err != nil {
			t.Fatal(err)
		}
		counts[sid] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	if counts["a"] != 1 || counts["b"] != 1 {
		t.Fatalf("tool completions per conversation = %v, want a's step migrated and b's twin kept once", counts)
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

// TestReadOnlyOpenRejectsOutdatedSchema pins the read-only gate: without the
// write lock a migration needs, a v0 database is refused rather than read
// partially.
func TestReadOnlyOpenRejectsOutdatedSchema(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0State(t, t.TempDir())
	_, err := Open(ctx, path, &OpenOptions{ReadOnly: true})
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

// TestStateMigrationPreservesModelContextBytes pins the plan's top rule
// (§4.5.4): the v0→v1 migration must not change one byte of what a session
// rebuilds its model context from — every visible transcript row and every
// frozen prompt-state value.
func TestStateMigrationPreservesModelContextBytes(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV0State(t, t.TempDir())

	// The bytes as the v0 database holds them, read through the plain driver
	// so no state.Open machinery touches the file first.
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	// Rows of a session that does not exist are unreachable in v0 and dropped
	// by the migration; the comparison covers what a real session can rebuild.
	rows, err := raw.QueryContext(ctx, `
		SELECT m.session_id, m.id, m.role, m.content, IFNULL(m.parts,'[]')
		FROM fb_messages m
		WHERE IFNULL(m.source,'transcript')='transcript'
		  AND EXISTS(SELECT 1 FROM fb_sessions s WHERE s.id=m.session_id)
		  AND m.role IN ('user','assistant','tool','reasoning','system')
		ORDER BY m.session_id, m.id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sid string
		var id int64
		var role, content, parts string
		if err := rows.Scan(&sid, &id, &role, &content, &parts); err != nil {
			t.Fatal(err)
		}
		before[sid] += fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00", id, role, content, parts)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	promptRows, err := raw.QueryContext(ctx, `SELECT session_id, key, value FROM fb_session_prompt_state ORDER BY session_id, key`)
	if err != nil {
		t.Fatal(err)
	}
	for promptRows.Next() {
		var sid, key, value string
		if err := promptRows.Scan(&sid, &key, &value); err != nil {
			t.Fatal(err)
		}
		before["prompt:"+sid] += key + "\x00" + value + "\x00"
	}
	if err := promptRows.Err(); err != nil {
		t.Fatal(err)
	}
	promptRows.Close()
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if before["alpha"] == "" {
		t.Fatal("fixture precondition: alpha must have visible rows before migration")
	}

	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// After migration the same rows are present, visible, id-for-id and
	// byte-for-byte, and the prompt state kept its exact value.
	afterRows, err := db.QueryContext(ctx, `
		SELECT session_id, id, role, content, parts
		FROM fb_messages
		WHERE visibility='visible'
		ORDER BY session_id, id`)
	if err != nil {
		t.Fatal(err)
	}
	after := map[string]string{}
	for afterRows.Next() {
		var sid string
		var id int64
		var role, content, parts string
		if err := afterRows.Scan(&sid, &id, &role, &content, &parts); err != nil {
			t.Fatal(err)
		}
		after[sid] += fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00", id, role, content, parts)
	}
	if err := afterRows.Err(); err != nil {
		t.Fatal(err)
	}
	afterRows.Close()
	sessionsBefore := 0
	for k := range before {
		if !strings.HasPrefix(k, "prompt:") {
			sessionsBefore++
		}
	}
	if len(after) != sessionsBefore {
		t.Fatalf("sessions with visible rows: before=%d after=%d", sessionsBefore, len(after))
	}
	for sid, want := range before {
		if strings.HasPrefix(sid, "prompt:") {
			continue
		}
		if after[sid] != want {
			t.Fatalf("session %s transcript bytes changed:\nbefore %q\nafter  %q", sid, want, after[sid])
		}
	}
	var promptValue string
	if err := db.QueryRowContext(ctx, `SELECT value FROM fb_session_prompt_state WHERE session_id='alpha' AND key='skills'`).Scan(&promptValue); err != nil {
		t.Fatal(err)
	}
	if promptValue != `["exact-bytes"]` || !strings.HasSuffix(before["prompt:alpha"], "\x00"+`["exact-bytes"]`+"\x00") {
		t.Fatalf("prompt state bytes changed: before %q after %q", before["prompt:alpha"], promptValue)
	}
}

func TestFreshStateSchemaIsAtV3(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	// A fresh state schema is at this binary's version whichever engine serves
	// it: SQLite says so in its own PRAGMA, MySQL and PostgreSQL in the version
	// row they are created with.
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

// buildLegacyV2State creates the exact pre-v3 shape: the current schema minus
// fb_session_model_state, stamped user_version=2, with live rows to carry
// forward.

func TestStateV2UpgradesToV3WithDataIntact(t *testing.T) {
	ctx := context.Background()
	path := buildLegacyV2State(t)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v2 state file: %v", err)
	}
	defer db.Close()
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, db)

	var title, promptValue string
	if err := db.QueryRowContext(ctx, `SELECT title FROM fb_sessions WHERE id='s'`).Scan(&title); err != nil {
		t.Fatalf("session row after upgrade: %v", err)
	}
	if title != "session" {
		t.Fatalf("session title after upgrade = %q", title)
	}
	if err := db.QueryRowContext(ctx, `SELECT value FROM fb_session_prompt_state WHERE session_id='s' AND key='k'`).Scan(&promptValue); err != nil {
		t.Fatalf("prompt state after upgrade: %v", err)
	}
	if promptValue != "v" {
		t.Fatalf("prompt value after upgrade = %q", promptValue)
	}

	// The upgraded table works, and reopening a v3 file runs no DDL.
	store := NewSessionStore(db, "main")
	stored, err := store.SaveSessionModelSelection(ctx, "s", SessionModelSelection{Provider: "openai", Model: "gpt-a", Effort: "high"})
	if err != nil || !stored {
		t.Fatalf("save on upgraded table: stored=%v err=%v", stored, err)
	}
	before := sqliteMasterRows(ctx, t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	after := sqliteMasterRows(ctx, t, reopened)
	if len(before) != len(after) {
		t.Fatalf("reopen changed the schema: %d objects before, %d after", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("reopen changed schema object %d:\nbefore: %s\nafter:  %s", i, before[i], after[i])
		}
	}
	got, ok, err := NewSessionStore(reopened, "main").SessionModelSelection(ctx, "s")
	if err != nil || !ok || got.Model != "gpt-a" {
		t.Fatalf("selection after reopen = %+v ok=%v err=%v", got, ok, err)
	}
}

func TestStateV0AndPrematureV1UpgradeThroughV3(t *testing.T) {
	ctx := context.Background()
	v0Path := buildLegacyV0State(t, t.TempDir())
	db, err := Open(ctx, v0Path, nil)
	if err != nil {
		t.Fatalf("open a v0 state file: %v", err)
	}
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	got, want := sqliteMasterRows(ctx, t, db), sqliteMasterRows(ctx, t, fresh)
	if len(got) != len(want) {
		t.Fatalf("v0-migrated database holds %d objects, fresh one holds %d", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("v0-migrated schema object %d differs:\nmigrated: %s\nfresh:    %s", i, got[i], want[i])
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	prematurePath := buildLegacyV0StateWith(t, `
INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, compact_boundary_id, cwd)
VALUES('s','main','session',10,10,'','/repo/s');`)
	raw, err := sql.Open("sqlite3", prematurePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 1`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	premature, err := Open(ctx, prematurePath, nil)
	if err != nil {
		t.Fatalf("open a premature-v1 state file: %v", err)
	}
	defer premature.Close()
	requireSchemaVersion(ctx, t, premature, stateSchemaVersion)
	var tables int
	if err := premature.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='fb_session_model_state'`).Scan(&tables); err != nil || tables != 1 {
		t.Fatalf("fb_session_model_state after premature-v1 repair: count=%d err=%v", tables, err)
	}
}

func buildLegacyV2State(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy_v2.sqlite")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM fb_sessions`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`DROP TABLE fb_session_model_state`,
		`INSERT INTO fb_sessions(id, agent_id, title, updated_at, created_at, cwd) VALUES('s','main','session',20,10,'/repo/s')`,
		`INSERT INTO fb_session_prompt_state(session_id, key, value, updated_at) VALUES('s','k','v',20)`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("build legacy v2 state (%s): %v", stmt, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// buildV1ShapedState writes a file in the finished v1 shape — schema.sql
// without what later versions add — stamped v1 and holding the given rows,
// then applies alter (an intermediate build's leftovers, when a test wants
// one).
func buildV1ShapedState(t *testing.T, rows, alter string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v1.sqlite")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	declared, err := declaredSchemaObjects(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"table", "index"} {
		for _, object := range declared {
			// The FTS table creates its own shadow tables.
			if object.typ != typ || stateObjectsAddedAfterV2[object.table] || strings.HasPrefix(object.name, "fb_memory_fts_") {
				continue
			}
			if _, err := raw.Exec(object.ddl); err != nil {
				t.Fatalf("build v1 %s: %v", object.name, err)
			}
		}
	}
	for _, stmt := range []string{`PRAGMA user_version = 1`, rows, alter} {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("build v1: %v", err)
		}
	}
	return path
}

// v1Rows are rows only a v1-shaped table can hold: a withdrawn message, a
// compaction pointer, a tool row's own window, a timed run, a flattened file
// key, an action whose session is a column (its payload no longer carries it)
// and a wait whose continuation crossed its execution fence.
const v1Rows = `
INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s');
INSERT INTO fb_runs(id, session_id, input_text, status, started_at_ms, finished_at_ms, worked_ms, created_at, updated_at)
  VALUES('r','s','hi','waiting_action',1000,2000,1000,10,10);
INSERT INTO fb_messages(id, session_id, run_id, role, visibility, content, created_at) VALUES
  (1,'s','r','user','visible','kept',10),(2,'s',NULL,'user','withdrawn','taken back',11),(3,'s',NULL,'system','visible','checkpoint',12);
INSERT INTO fb_messages(id, session_id, run_id, role, visibility, content, tool_step_id, exec_started_at_ms, exec_finished_at_ms, exec_duration_ms, created_at)
  VALUES(4,'s','r','tool','visible','ok','call-1',1500,1500,0,13);
UPDATE fb_sessions SET compact_boundary_message_id=3 WHERE id='s';
INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
  ('s','r','evt-1','turn_started','{}',1000),('s','r','evt-2','tool_call_completed','{"tool_name":"shell"}',1500);
INSERT INTO fb_files(id, session_id, original_name, media_type, size_bytes, sha256, storage_backend, storage_key, parse_status, created_at, updated_at)
  VALUES('f','s','a.txt','text/plain',1,'x','local','ab/cd.txt','done',10,10);
INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at) VALUES('a','s','shell','approved','{}',10,10);
INSERT INTO fb_run_waits(run_id, action_id, tool_name, tool_input_json, resume_owner, resume_claimed_at_ms, resume_phase, created_at, updated_at)
  VALUES('r','a','shell','{}','proc-1',1700,'execution_started',10,10);`

// requireV1RowsCarried asserts every fact in v1Rows survived.
func requireV1RowsCarried(ctx context.Context, t *testing.T, db *sql.DB) {
	t.Helper()
	var visibility, key, phase, actionSession string
	var boundary, execDuration, worked sql.NullInt64
	for _, q := range []struct {
		query string
		dest  []any
	}{
		{`SELECT visibility FROM fb_messages WHERE id=2`, []any{&visibility}},
		{`SELECT compact_boundary_message_id FROM fb_sessions WHERE id='s'`, []any{&boundary}},
		{`SELECT exec_duration_ms FROM fb_messages WHERE id=4`, []any{&execDuration}},
		{`SELECT worked_ms FROM fb_runs WHERE id='r'`, []any{&worked}},
		{`SELECT storage_key FROM fb_files WHERE id='f'`, []any{&key}},
		{`SELECT session_id FROM fb_actions WHERE id='a'`, []any{&actionSession}},
		{`SELECT resume_phase FROM fb_run_waits WHERE run_id='r'`, []any{&phase}},
	} {
		if err := db.QueryRowContext(ctx, q.query).Scan(q.dest...); err != nil {
			t.Fatalf("%s: %v", q.query, err)
		}
	}
	if visibility != "withdrawn" || boundary.Int64 != 3 || !execDuration.Valid || execDuration.Int64 != 0 ||
		worked.Int64 != 1000 || key != "ab/cd.txt" || actionSession != "s" || phase != WaitResumePhaseExecutionStarted {
		t.Fatalf("v1 rows after upgrade: visibility=%q boundary=%v exec=%v worked=%v key=%q action=%q phase=%q",
			visibility, boundary, execDuration, worked, key, actionSession, phase)
	}
}

// TestFinishedV1FileUpgradesWithoutARebuild pins that a file in the finished
// v1 shape is recognised as one: it lacks only what later versions add, so the
// intermediate-v1 repair leaves it alone (its event cursor keeps its numbers,
// which a rebuild would renumber) and v3 adds its table from the declared
// text.
func TestFinishedV1FileUpgradesWithoutARebuild(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, buildV1ShapedState(t, v1Rows, ""), nil)
	if err != nil {
		t.Fatalf("open a finished v1 file: %v", err)
	}
	defer db.Close()
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, db)
	requireV1RowsCarried(ctx, t, db)
	var firstSequence int64
	if err := db.QueryRowContext(ctx, `SELECT sequence FROM fb_session_events WHERE event_id='evt-2'`).Scan(&firstSequence); err != nil || firstSequence != 2 {
		t.Fatalf("event cursor after upgrade = %d, %v; want it untouched", firstSequence, err)
	}
	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	got, want := sqliteMasterRows(ctx, t, db), sqliteMasterRows(ctx, t, fresh)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("upgraded v1 schema differs from fresh:\n%s\n---\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestIntermediateV1FileRebuildKeepsConvertedTables pins the repair of a file
// an intermediate build stamped v1 while some leftover was still in v0 shape:
// the rebuild reads every table in whichever shape it is in, so a table the
// build had already converted keeps its data instead of being read through
// the v0 column names it no longer has.
func TestIntermediateV1FileRebuildKeepsConvertedTables(t *testing.T) {
	ctx := context.Background()
	path := buildV1ShapedState(t, v1Rows, `ALTER TABLE fb_sessions ADD COLUMN todos TEXT NOT NULL DEFAULT ''`)
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open an intermediate v1 file: %v", err)
	}
	defer db.Close()
	requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, db)
	requireV1RowsCarried(ctx, t, db)
	fresh, err := Open(ctx, filepath.Join(t.TempDir(), "fresh.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	got, want := sqliteMasterRows(ctx, t, db), sqliteMasterRows(ctx, t, fresh)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatal("rebuilt intermediate v1 schema differs from fresh")
	}
}

// TestStateV3UpgradesToV4WithSessionsIntact builds a database that is really
// at v3 — the sessions table has no source column — with live session rows,
// and pins that opening it adds the column with every row preserved.
func TestStateV3UpgradesToV4WithSessionsIntact(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	// Drop back to the v3 shape: no source column, version 3.
	if _, err := db.Exec(`ALTER TABLE fb_sessions DROP COLUMN source`); err != nil {
		t.Fatalf("drop source: %v", err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 3`); err != nil {
		t.Fatal(err)
	}
	const sid = "s-v3"
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES(?,?,?,?,?,?)`),
		sid, "main", sid, 1, 1, "/repo/"+sid); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v3 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	var source string
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT source FROM fb_sessions WHERE id=?`), sid).Scan(&source); err != nil {
		t.Fatalf("read migrated row: %v", err)
	}
	if source != "" {
		t.Fatalf("migrated session source = %q, want the ordinary-conversation default", source)
	}
	// The column reads as writable through the store's own setter.
	store := NewSessionStore(migrated, "main")
	// The migrated session holds a message, so the list below returns it: a
	// row with no message is not a conversation.
	if _, err := store.Append(ctx, sid, "user", "hello"); err != nil {
		t.Fatalf("append message: %v", err)
	}
	if err := store.SetSessionSource(ctx, sid, "workshop"); err != nil {
		t.Fatalf("set source: %v", err)
	}
	summaries, err := store.ListSessionsRecent(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].Source != "workshop" {
		t.Fatalf("summaries after set = %#v", summaries)
	}
}

// TestStateV4UpgradesToV5WithRunsIntact builds a database that is really at
// v4 — fb_runs has no owner column, the owner lease table and the
// session-live index do not exist — with a running row in it, and pins that
// opening it adds all three with the row preserved: the legacy running row
// reads owner = ” (nobody vouches for it) and the first reap ends it as
// abandoned.
func TestStateV4UpgradesToV5WithRunsIntact(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	// Drop back to the v4 shape: no owner column, no lease table, no live
	// index, version 4.
	for _, stmt := range []string{
		`DROP INDEX idx_fb_runs_session_live`,
		`DROP TABLE fb_run_owners`,
		`ALTER TABLE fb_runs DROP COLUMN owner`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 4`); err != nil {
		t.Fatal(err)
	}
	const sid = "s-v4"
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES(?,?,?,?,?,?)`),
		sid, "main", sid, 1, 1, "/repo/"+sid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at) VALUES(?,?,?,?,?,?)`),
		"r-v4", sid, "orphaned running turn", "running", 1, 1); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v4 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	var owner string
	if err := migrated.QueryRowContext(ctx, `SELECT owner FROM fb_runs WHERE id='r-v4'`).Scan(&owner); err != nil {
		t.Fatalf("read migrated run: %v", err)
	}
	if owner != "" {
		t.Fatalf("migrated run owner = %q, want the no-owner default", owner)
	}
	// The store's own reap immediately settles the legacy row: no live
	// process vouches for it.
	rt := &RunStore{DB: migrated}
	reaped, err := rt.ReapAbandonedRuns(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(reaped) != 1 || reaped[0].ID != "r-v4" {
		t.Fatalf("reap after migration = %+v, want the legacy running row", reaped)
	}
	var status string
	var started, finished, worked int64
	if err := migrated.QueryRowContext(ctx,
		`SELECT status, started_at_ms, finished_at_ms, worked_ms FROM fb_runs WHERE id='r-v4'`).
		Scan(&status, &started, &finished, &worked); err != nil {
		t.Fatal(err)
	}
	if status != string(RunStatusFailed) || started != 1000 || finished < started || worked != finished-started {
		t.Fatalf("reaped legacy row: status=%q clock=%d/%d/%d", status, started, finished, worked)
	}
}

// TestStateV5UpgradesToV6MarksFireSessions builds a database that is really at
// v5 — fb_cron_runs carries no error_code, fb_cron_jobs no last_error_code,
// the session index is gone — with an ordinary conversation and a session a
// fire recorded, and pins that opening it marks the fire's session as what it
// is while the ordinary one stays an ordinary conversation, and brings the
// three objects v6 declares.
func TestStateV5UpgradesToV6MarksFireSessions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	// Drop back to the v5 shape: no error-code columns, no session index,
	// version 5.
	for _, stmt := range []string{
		`DROP INDEX idx_fb_cron_runs_session`,
		`ALTER TABLE fb_cron_runs DROP COLUMN error_code`,
		`ALTER TABLE fb_cron_jobs DROP COLUMN last_error_code`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 5`); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"s-plain", "cron-job-1-1790000000"} {
		if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES(?,?,?,?,?,?)`),
			sid, "main", sid, 1, 1, "/repo/"+sid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO fb_cron_runs(job_id, agent_id, session_id, trigger, status, started_at)
VALUES('job-1', 'main', 'cron-job-1-1790000000', 'schedule', 'running', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v5 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	var fireSource, plainSource string
	if err := migrated.QueryRowContext(ctx, `SELECT source FROM fb_sessions WHERE id='cron-job-1-1790000000'`).Scan(&fireSource); err != nil {
		t.Fatal(err)
	}
	if fireSource != SessionSourceCron {
		t.Fatalf("fire session source = %q, want %q", fireSource, SessionSourceCron)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT source FROM fb_sessions WHERE id='s-plain'`).Scan(&plainSource); err != nil {
		t.Fatal(err)
	}
	if plainSource != "" {
		t.Fatalf("an ordinary conversation's source = %q, want the default", plainSource)
	}
	var idx int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fb_cron_runs_session'`).Scan(&idx); err != nil {
		t.Fatal(err)
	}
	if idx != 1 {
		t.Fatal("idx_fb_cron_runs_session must exist after the migration")
	}
	// The two error-code columns are writable through the store's own setters.
	store := &CronStore{DB: migrated}
	var id int64
	if err := migrated.QueryRowContext(ctx, `SELECT id FROM fb_cron_runs WHERE session_id='cron-job-1-1790000000'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if won, err := store.FinishRun(ctx, id, CronStatusOK, "the answer", "", ""); err != nil || !won {
		t.Fatalf("close the migrated fire = %v (%v)", won, err)
	}
	if err := store.MarkFireDeliveryFailed(ctx, id, "delivery_failed", "channel unreachable"); err != nil {
		t.Fatal(err)
	}
	runs, err := store.ListRuns(ctx, "job-1", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %v (%v)", runs, err)
	}
	if runs[0].ErrorCode != "delivery_failed" {
		t.Fatalf("error_code after the migration = %q", runs[0].ErrorCode)
	}
}

// TestStateV6UpgradesToV7GivesDeniedToolRowsTheirDisplay builds a database
// that is really at v6 and holds the four shapes a denied approval could
// leave: an exit_plan_mode refusal whose reason wrapped plan reviews, one
// with the user's plain words, a refused request_permissions, a refused
// ordinary tool, and one row that already carries a display part. Opening it
// appends the display half to the first four and leaves the fifth alone, so
// a replay of any of them draws what the live refusal card drew rather than
// the text written for the model (D15, option B).
func TestStateV6UpgradesToV7GivesDeniedToolRowsTheirDisplay(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
	const sid = "s-v6"
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES(?,?,?,?,?,?)`),
		sid, "main", sid, 1, 1, "/repo/"+sid); err != nil {
		t.Fatal(err)
	}
	insert := func(content, parts string) {
		t.Helper()
		if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_messages(session_id, role, content, parts, created_at) VALUES(?,?,?,?,1)`),
			sid, "tool", content, parts); err != nil {
			t.Fatal(err)
		}
	}
	withReview := "Tool approval denied by user: the user rejected this exit_plan_mode tool call. Try a different approach or ask the user for guidance.\n\n" +
		"User feedback: The user asked openai / gpt-5.1 to review this plan before approving it.\n" +
		"<review model=\"openai / gpt-5.1\">\nVerdict: rework.\n</review>\n" +
		"The user's own feedback, which outranks the reviews:\n改成先写测试"
	insert(withReview, "[]")
	plainWords := "Tool approval denied by user: the user rejected this exit_plan_mode tool call. Try a different approach or ask the user for guidance.\n\nUser feedback: 改成先写测试"
	insert(plainWords, `[{"type":"tool_result_meta","tool_call_id":"c2"}]`)
	insert("Tool approval denied by user: the user rejected this request_permissions tool call. Try a different approach or ask the user for guidance.", "[]")
	insert("Tool approval denied by user: the user rejected this shell tool call.", "[]")
	alreadyCarried := `[{"type":"tool_display","body":"kept"}]`
	insert("Tool approval denied by user: the user rejected this shell tool call.", alreadyCarried)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v6 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)

	display := func(nth int) (string, string) {
		t.Helper()
		var partsJSON string
		if err := migrated.QueryRowContext(ctx,
			dbx.Rebind(dbx.DialectOf(migrated), `SELECT parts FROM fb_messages WHERE session_id=? AND role='tool' ORDER BY id LIMIT 1 OFFSET ?`), sid, nth).
			Scan(&partsJSON); err != nil {
			t.Fatal(err)
		}
		var parts []map[string]any
		if err := json.Unmarshal([]byte(partsJSON), &parts); err != nil {
			t.Fatalf("parts of row %d: %v", nth, err)
		}
		for _, part := range parts {
			if v, _ := part["type"].(string); v == PartTypeToolDisplay {
				body, _ := part["body"].(string)
				meta, _ := part["tool_meta_json"].(string)
				return body, meta
			}
		}
		return "", ""
	}
	if body, meta := display(0); body != "(no output)" || !strings.Contains(meta, `"tool_name":"exit_plan_mode"`) || !strings.Contains(meta, `"status":"denied"`) {
		t.Fatalf("review-carrying refusal display = %q / %q, want (no output) and denied exit_plan_mode", body, meta)
	}
	if body, meta := display(1); body != "改成先写测试" || !strings.Contains(meta, `"tool_name":"exit_plan_mode"`) {
		t.Fatalf("plain refusal display = %q / %q, want the user's words", body, meta)
	}
	if body, _ := display(2); body != "The user did not approve the requested permissions" {
		t.Fatalf("request_permissions refusal display = %q", body)
	}
	if body, meta := display(3); body != "" || !strings.Contains(meta, `"tool_name":"shell"`) {
		t.Fatalf("ordinary refusal display = %q / %q, want an empty body on a denied shell", body, meta)
	}
	if body, _ := display(4); body != "kept" {
		t.Fatalf("a row that already carried a display part must keep it, got %q", body)
	}
	// The stored model-facing text is untouched: the model's history reads
	// exactly what it read before the migration.
	var withReviewAfter string
	if err := migrated.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(migrated), `SELECT content FROM fb_messages WHERE session_id=? AND role='tool' ORDER BY id LIMIT 1`), sid).Scan(&withReviewAfter); err != nil {
		t.Fatal(err)
	}
	if withReviewAfter != withReview {
		t.Fatal("the migration must not rewrite the denial text the model reads")
	}
}

// TestStateV7UpgradesToV8BackfillsTheSendCallOfLegacySubagentEvents builds a
// database that is really at v7 and holds the shapes the backfill has to
// tell apart: a subagent_send call whose result named the execution it
// started, that execution's spawned/ended pair, a goal evaluator's pair no send
// call answers, and an event that already names its call. Opening it links
// the first pair to the send call and touches nothing else — not the goal
// check's empty link, not the already-named one, and not a single other byte
// of any touched payload (decision D10, option A).
func TestStateV7UpgradesToV8BackfillsTheSendCallOfLegacySubagentEvents(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 7`); err != nil {
		t.Fatal(err)
	}
	const sid = "s-v7"
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES(?,?,?,?,?,?)`),
		sid, "main", sid, 1, 1, "/repo/"+sid); err != nil {
		t.Fatal(err)
	}
	payloads := map[string]string{}
	insertEvent := func(eventID, typ, payload string) {
		t.Helper()
		payloads[eventID] = payload
		if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_session_events(session_id, event_id, event_type, payload_json, occurred_at_ms) VALUES(?,?,?,?,1)`),
			sid, eventID, typ, payload); err != nil {
			t.Fatal(err)
		}
	}
	// The send call's result carries the run_id of the execution it started.
	sendResult := `{"agent_id":"agent-1","task_id":"task-1","run_id":"exec-1","status":"running"}`
	insertEvent("evt-send", "tool_call_completed", fmt.Sprintf(
		`{"kind":"tool_call_completed","step_id":"call-send-1","tool_name":"subagent_send","output":{"output":%s}}`,
		strconv.Quote(sendResult)))
	insertEvent("evt-spawn", "subagent_spawned", `{"agent_id":"task-1","agent_type":"general-purpose","task_id":"task-1","title":"Legacy send","task_index":0,"execution_id":"exec-1"}`)
	insertEvent("evt-end", "subagent_ended", `{"agent_id":"task-1","agent_type":"general-purpose","task_id":"task-1","status":"ok","task_index":0,"execution_id":"exec-1"}`)
	// A goal evaluator's execution: no send call ever answered it.
	insertEvent("evt-goal-spawn", "subagent_spawned", `{"agent_id":"goal-1","task_id":"goal-1","task_index":0,"execution_id":"exec-goal"}`)
	insertEvent("evt-goal-end", "subagent_ended", `{"agent_id":"goal-1","task_id":"goal-1","status":"ok","task_index":0,"execution_id":"exec-goal"}`)
	// An event that already names its call keeps it.
	insertEvent("evt-kept", "subagent_spawned", `{"agent_id":"task-2","task_id":"task-2","task_index":0,"execution_id":"exec-2","parent_tool_call_id":"call-kept"}`)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v7 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)

	payloadAfter := func(eventID string) string {
		t.Helper()
		var payload string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT payload_json FROM fb_session_events WHERE event_id=?`), eventID).Scan(&payload); err != nil {
			t.Fatalf("read %s: %v", eventID, err)
		}
		return payload
	}
	parentOf := func(payload string) string {
		t.Helper()
		var parent any
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT json_extract(?, '$.parent_tool_call_id')`), payload).Scan(&parent); err != nil {
			t.Fatal(err)
		}
		if parent == nil {
			return ""
		}
		s, _ := parent.(string)
		return s
	}
	for _, eventID := range []string{"evt-spawn", "evt-end"} {
		after := payloadAfter(eventID)
		if got := parentOf(after); got != "call-send-1" {
			t.Fatalf("%s parent_tool_call_id = %q, want call-send-1", eventID, got)
		}
		var stripped string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT json_remove(?, '$.parent_tool_call_id')`), after).Scan(&stripped); err != nil {
			t.Fatal(err)
		}
		if stripped != payloads[eventID] {
			t.Fatalf("%s payload changed beyond the backfilled key:\n got %s\nwant %s", eventID, stripped, payloads[eventID])
		}
	}
	for _, eventID := range []string{"evt-goal-spawn", "evt-goal-end"} {
		after := payloadAfter(eventID)
		if got := parentOf(after); got != "" {
			t.Fatalf("%s parent_tool_call_id = %q, want still empty: no send call answers a goal evaluator", eventID, got)
		}
		if after != payloads[eventID] {
			t.Fatalf("%s payload must be byte-identical, got %s want %s", eventID, after, payloads[eventID])
		}
	}
	if after := payloadAfter("evt-kept"); after != payloads["evt-kept"] || parentOf(after) != "call-kept" {
		t.Fatalf("an event that already named its call must be untouched, got %s", after)
	}
}

// TestStateV8UpgradesToV9GivesEverySessionAProject builds a database that is
// really at v8 — fb_projects still carries archived_at and its root index is
// not unique — holding the shapes the migration must tell apart. Opening it
// gives every surviving ordinary session a project, merges projects that share
// a root, drops the archive column and the empty-directory sessions with all
// their rows, and leaves a foreign-key-clean database at v9.
func TestStateV8UpgradesToV9GivesEverySessionAProject(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	// Rebuild the v8 shape: the archive column back, the root index non-unique.
	for _, stmt := range []string{
		`ALTER TABLE fb_projects ADD COLUMN archived_at INTEGER`,
		`DROP INDEX idx_fb_projects_agent_root_unique`,
		`CREATE INDEX idx_fb_projects_agent_root ON fb_projects(agent_id, root)`,
		`PRAGMA user_version = 8`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	work := t.TempDir()
	rootAB := filepath.Join(work, "ab")
	rootC := filepath.Join(work, "c-missing")
	rootE := filepath.Join(work, "e-child")
	dupRoot := filepath.Join(work, "dup")
	archRoot := filepath.Join(work, "archived")
	workshopRoot := filepath.Join(work, "workshop-skill")

	script := fmt.Sprintf(`
INSERT INTO fb_sessions(id, agent_id, title, parent_session_id, source, cwd, created_at, updated_at) VALUES
 ('A','main','A',NULL,'','%[1]s',100,100),
 ('B','main','B',NULL,'','%[1]s/',200,200),
 ('C','main','C',NULL,'','%[2]s',300,300),
 ('D','main','D',NULL,'','',400,400),
 ('E','main','E','D','','%[3]s',500,500),
 ('W','main','W',NULL,'workshop','%[6]s',600,600),
 ('F','main','F','A','subagent','%[1]s',700,700),
 ('G','main','G','A','','%[1]s',800,800);
INSERT INTO fb_messages(session_id, role, content, created_at) VALUES('D','user','doomed',410);
INSERT INTO fb_session_events(session_id, event_id, event_type, payload_json, occurred_at_ms) VALUES('D','evt-d','turn_started','{}',410);
INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at) VALUES('run-d','D','hi','done',410,410);
INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at) VALUES('act-d','D','shell','approved','{}',410,410);
INSERT INTO fb_run_waits(run_id, action_id, tool_name, tool_input_json, created_at, updated_at) VALUES('run-d','act-d','shell','{}',410,410);
INSERT INTO fb_files(id, session_id, original_name, media_type, size_bytes, sha256, storage_backend, storage_key, parse_status, created_at, updated_at)
 VALUES('file-d','D','a.txt','text/plain',1,'x','local','ab/cd.txt','done',410,410);
INSERT INTO fb_session_ui_state(session_id, surface, state_json, updated_at) VALUES('D','tui','{}',410);
INSERT INTO fb_session_model_state(session_id, provider, model, updated_at) VALUES('D','p','m',410);
INSERT INTO fb_session_prompt_state(session_id, key, value, updated_at) VALUES('D','k','v',410);
INSERT INTO fb_heartbeats(session_id, interval_seconds, prompt, created_at, updated_at) VALUES('D',300,'beat',410,410);
INSERT INTO fb_memory_stage1_outputs(thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, generated_at)
 VALUES('D','main','dead',410,'r','s',410);
INSERT INTO fb_memory_jobs(kind, job_key, agent_id, status, retry_remaining) VALUES('memory_stage1','D','main','pending',3);
INSERT INTO fb_cron_runs(job_id, agent_id, session_id, trigger, status, started_at) VALUES('job-x','main','D','schedule','ok',410);
INSERT INTO fb_projects(id, agent_id, name, root, project_key, created_at, updated_at) VALUES
 ('prj-p1','main','dup1','%[4]s','kdup',50,50),
 ('prj-p2','main','dup2','%[4]s','kdup',60,60);
INSERT INTO fb_sessions(id, agent_id, title, project_id, cwd, created_at, updated_at) VALUES('P2S','main','P2S','prj-p2','%[4]s',60,60);
INSERT INTO fb_cron_jobs(id, agent_id, project_id, schedule, created_at, updated_at) VALUES('job-p2','main','prj-p2','every 1h',60,60);
INSERT INTO fb_cron_runs(job_id, agent_id, session_id, trigger, status, started_at) VALUES('job-p2','main','P2S','schedule','ok',60);
INSERT INTO fb_projects(id, agent_id, name, root, project_key, archived_at, created_at, updated_at)
 VALUES('prj-arch','main','arch','%[5]s','karch',1700000000,70,70);
INSERT INTO fb_cron_jobs(id, agent_id, project_id, schedule, created_at, updated_at) VALUES('job-orphan','main','','every 1h',80,80);
INSERT INTO fb_cron_runs(job_id, agent_id, session_id, trigger, status, started_at) VALUES('job-orphan','main','','schedule','ok',80);
`, rootAB, rootC, rootE, dupRoot, archRoot, workshopRoot)
	if _, err := db.Exec(script); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open v8 database: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	// The archive column is gone and the root index is unique.
	var archivedCol, uniqueIdx int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM pragma_table_info('fb_projects') WHERE name='archived_at'`).Scan(&archivedCol); err != nil {
		t.Fatal(err)
	}
	if archivedCol != 0 {
		t.Fatalf("archived_at column still present")
	}
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_fb_projects_agent_root_unique'`).Scan(&uniqueIdx); err != nil {
		t.Fatal(err)
	}
	if uniqueIdx != 1 {
		t.Fatalf("unique project root index missing")
	}

	projectOf := func(sid string) (project string, cwd string, hasProject bool) {
		t.Helper()
		var pid sql.NullString
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT project_id, cwd FROM fb_sessions WHERE id=?`), sid).Scan(&pid, &cwd); err != nil {
			t.Fatalf("session %s: %v", sid, err)
		}
		return pid.String, cwd, pid.Valid
	}
	aProj, aCwd, aOK := projectOf("A")
	bProj, bCwd, _ := projectOf("B")
	if !aOK || aProj == "" || aProj != bProj {
		t.Fatalf("A and B must share one project: A=%q B=%q", aProj, bProj)
	}
	var aRoot string
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT root FROM fb_projects WHERE id=?`), aProj).Scan(&aRoot); err != nil {
		t.Fatal(err)
	}
	if aCwd == "" || aCwd != aRoot || bCwd != aCwd || strings.HasSuffix(aCwd, "/") {
		t.Fatalf("A/B cwd not normalized to the project root: A=%q B=%q root=%q", aCwd, bCwd, aRoot)
	}
	if cProj, _, cOK := projectOf("C"); !cOK || cProj == "" {
		t.Fatalf("a session of a nonexistent directory still gets a project")
	}
	fProj, fCwd, fOK := projectOf("F")
	gProj, gCwd, gOK := projectOf("G")
	if !fOK || !gOK || fProj != aProj || gProj != aProj || fCwd != aCwd || gCwd != aCwd {
		t.Fatalf("F/G must join A's project: F=(%q,%q) G=(%q,%q) A=%q", fProj, fCwd, gProj, gCwd, aProj)
	}
	if wProj, _, wOK := projectOf("W"); wOK || wProj != "" {
		t.Fatalf("a skill-workshop session must stay projectless: %q", wProj)
	}

	// D and its child are gone, every child table with them.
	var dCount int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE id IN ('D','E')`).Scan(&dCount); err != nil {
		t.Fatal(err)
	}
	if dCount != 0 {
		t.Fatalf("empty-directory session tree survived")
	}
	for _, q := range []struct{ name, sql string }{
		{"messages", `SELECT COUNT(*) FROM fb_messages WHERE session_id='D'`},
		{"events", `SELECT COUNT(*) FROM fb_session_events WHERE session_id='D'`},
		{"runs", `SELECT COUNT(*) FROM fb_runs WHERE session_id='D'`},
		{"actions", `SELECT COUNT(*) FROM fb_actions WHERE session_id='D'`},
		{"waits", `SELECT COUNT(*) FROM fb_run_waits WHERE run_id='run-d'`},
		{"files", `SELECT COUNT(*) FROM fb_files WHERE session_id='D'`},
		{"ui state", `SELECT COUNT(*) FROM fb_session_ui_state WHERE session_id='D'`},
		{"model state", `SELECT COUNT(*) FROM fb_session_model_state WHERE session_id='D'`},
		{"prompt state", `SELECT COUNT(*) FROM fb_session_prompt_state WHERE session_id='D'`},
		{"heartbeats", `SELECT COUNT(*) FROM fb_heartbeats WHERE session_id='D'`},
		{"stage1", `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='D'`},
		{"memory jobs", `SELECT COUNT(*) FROM fb_memory_jobs WHERE job_key='D'`},
		{"cron runs", `SELECT COUNT(*) FROM fb_cron_runs WHERE session_id='D'`},
	} {
		var n int
		if err := migrated.QueryRowContext(ctx, q.sql).Scan(&n); err != nil {
			t.Fatalf("%s count: %v", q.name, err)
		}
		if n != 0 {
			t.Fatalf("doomed session's %s survived: %d", q.name, n)
		}
	}

	// Duplicate roots merged onto the earlier project.
	var prjCount int
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM fb_projects WHERE root=?`), dupRoot).Scan(&prjCount); err != nil {
		t.Fatal(err)
	}
	if prjCount != 1 {
		t.Fatalf("duplicate roots did not merge: %d projects on one root", prjCount)
	}
	var keptID, p2sProject, jobProject string
	if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT id FROM fb_projects WHERE root=?`), dupRoot).Scan(&keptID); err != nil {
		t.Fatal(err)
	}
	if keptID != "prj-p1" {
		t.Fatalf("merge kept %q, want the earliest project prj-p1", keptID)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT project_id FROM fb_sessions WHERE id='P2S'`).Scan(&p2sProject); err != nil {
		t.Fatal(err)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT project_id FROM fb_cron_jobs WHERE id='job-p2'`).Scan(&jobProject); err != nil {
		t.Fatal(err)
	}
	if p2sProject != "prj-p1" || jobProject != "prj-p1" {
		t.Fatalf("merge rebind = session %q job %q, want prj-p1", p2sProject, jobProject)
	}

	// The archived project survives as an ordinary one.
	if err := migrated.QueryRowContext(ctx, `SELECT name FROM fb_projects WHERE id='prj-arch'`).Scan(new(string)); err != nil {
		t.Fatalf("archived project did not survive: %v", err)
	}
	// The projectless cron job and its fire are gone.
	var orphanJobs, orphanRuns int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_cron_jobs WHERE id='job-orphan'`).Scan(&orphanJobs); err != nil {
		t.Fatal(err)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_cron_runs WHERE job_id='job-orphan'`).Scan(&orphanRuns); err != nil {
		t.Fatal(err)
	}
	if orphanJobs != 0 || orphanRuns != 0 {
		t.Fatalf("projectless cron job survived: jobs=%d runs=%d", orphanJobs, orphanRuns)
	}

	// Re-running the migration is a no-op.
	counts := func() []int {
		t.Helper()
		out := make([]int, 0, 4)
		for _, q := range []string{
			`SELECT COUNT(*) FROM fb_sessions`,
			`SELECT COUNT(*) FROM fb_projects`,
			`SELECT COUNT(*) FROM fb_cron_jobs`,
			`SELECT COUNT(*) FROM fb_cron_runs`,
		} {
			var n int
			if err := migrated.QueryRowContext(ctx, q).Scan(&n); err != nil {
				t.Fatal(err)
			}
			out = append(out, n)
		}
		return out
	}
	before := counts()
	conn, err := migrated.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateStateV8ToV9(ctx, conn); err != nil {
		conn.Close()
		t.Fatalf("re-running the migration: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	after := counts()
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("re-running the migration changed the data: %v before, %v after", before, after)
		}
	}
	requireForeignKeysClean(ctx, t, migrated)
}

// streamDeltaFixtureV11 is a database at the given user_version holding every
// shape the v10→v11 stream-delta migration must tell apart: a main agent's own
// fragments, an execution whose worker transcript covers it, one whose worker
// session is gone, one with no spawn at all, and tool-output chunks both with
// and without their completed step.
func streamDeltaFixtureV11(t *testing.T, userVersion int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.sqlite")
	db, err := sql.Open(sqliteDriverName(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schemaSQL); err != nil {
		t.Fatal(err)
	}
	rows := []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES
		   ('P','main','P',10,10,'/repo/P'),
		   ('W1','main','W1',10,10,'/repo/W1')`,
		`INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, created_at, updated_at) VALUES
		   ('R-main','P',NULL,'hi','done',10,10),
		   ('E1','P','R-main','sub','done',11,11),
		   ('E2','P','R-main','sub','done',12,12),
		   ('E3','P','R-main','sub','done',13,13)`,
		// W1's transcript covers E1's deltas: 9 characters against their 9.
		`INSERT INTO fb_messages(session_id, run_id, role, content, created_at) VALUES
		   ('W1',NULL,'assistant','123456789',10)`,
		// The main agent's own fragments (no agent_id) — five rows.
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','R-main','m1','assistant_delta','{"text":"aa"}',100),
		   ('P','R-main','m2','assistant_delta','{"text":"bb"}',101),
		   ('P','R-main','m3','reasoning_delta','{"text":"cc"}',102),
		   ('P','R-main','m4','reasoning_delta','{"text":"dd"}',103),
		   ('P','R-main','m5','reasoning_done','{}',104)`,
		// E1: covered by W1 → deleted.
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','E1','e1spawn','subagent_spawned','{"agent_id":"subagent-1","execution_id":"E1","worker_session_id":"W1"}',109),
		   ('P','E1','e1a','assistant_delta','{"agent_id":"subagent-1","text":"aaaaaa"}',110),
		   ('P','E1','e1b','reasoning_delta','{"agent_id":"subagent-1","text":"bbb"}',111)`,
		// E2: worker session gone → merge each contiguous block.
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','E2','e2spawn','subagent_spawned','{"agent_id":"subagent-2","execution_id":"E2","worker_session_id":"W-gone"}',119),
		   ('P','E2','e2-1','reasoning_delta','{"agent_id":"subagent-2","text":"R1"}',120),
		   ('P','E2','e2-2','reasoning_delta','{"agent_id":"subagent-2","text":"R2"}',121),
		   ('P','E2','e2-3','reasoning_delta','{"agent_id":"subagent-2","text":"R3"}',122),
		   ('P','E2','e2-4','reasoning_done','{"agent_id":"subagent-2"}',123),
		   ('P','E2','e2-5','assistant_delta','{"agent_id":"subagent-2","text":"A1"}',124),
		   ('P','E2','e2-6','assistant_delta','{"agent_id":"subagent-2","text":"A2"}',125),
		   ('P','E2','e2-7','tool_call_started','{"agent_id":"subagent-2","step_id":"E2S"}',126),
		   ('P','E2','e2-8','assistant_delta','{"agent_id":"subagent-2","text":"A3"}',127),
		   ('P','E2','e2-9','assistant_delta','{"agent_id":"subagent-2","text":"A4"}',128)`,
		// E3: no spawn at all → merge (never delete an execution with nowhere
		// else to keep its words).
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','E3','e3-1','assistant_delta','{"agent_id":"subagent-3","text":"X"}',130),
		   ('P','E3','e3-2','assistant_delta','{"agent_id":"subagent-3","text":"Y"}',131)`,
		// Tool output: the main agent's step with and without its completion.
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','R-main','t1a','tool_output_delta','{"step_id":"MS1","text":"p"}',200),
		   ('P','R-main','t1b','tool_output_delta','{"step_id":"MS1","text":"q"}',201),
		   ('P','R-main','t1c','tool_output_delta','{"step_id":"MS1","text":"r"}',202),
		   ('P','R-main','t1done','tool_call_completed','{"step_id":"MS1","tool_name":"shell"}',203),
		   ('P','R-main','t2a','tool_output_delta','{"step_id":"MS2","text":"s"}',210),
		   ('P','R-main','t2b','tool_output_delta','{"step_id":"MS2","text":"t"}',211),
		   ('P','R-main','t2c','tool_output_delta','{"step_id":"MS2","text":"u"}',212)`,
		// Tool output: a subagent's step with and without its completion.
		`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES
		   ('P','E2','ts1a','tool_output_delta','{"step_id":"SS1","agent_id":"subagent-2","text":"h"}',220),
		   ('P','E2','ts1b','tool_output_delta','{"step_id":"SS1","agent_id":"subagent-2","text":"i"}',221),
		   ('P','E2','ts1c','tool_output_delta','{"step_id":"SS1","agent_id":"subagent-2","text":"j"}',222),
		   ('P','E2','ts1done','tool_call_completed','{"step_id":"SS1","tool_name":"shell"}',223),
		   ('P','E2','ts2a','tool_output_delta','{"step_id":"SS2","agent_id":"subagent-2","text":"k"}',230),
		   ('P','E2','ts2b','tool_output_delta','{"step_id":"SS2","agent_id":"subagent-2","text":"l"}',231),
		   ('P','E2','ts2c','tool_output_delta','{"step_id":"SS2","agent_id":"subagent-2","text":"m"}',232)`,
		fmt.Sprintf(`PRAGMA user_version = %d`, userVersion),
	}
	// A bulk of the main agent's own fragments, big enough that deleting them
	// frees whole pages: the test then proves the framework's trailing VACUUM
	// (not merely "nothing was ever freed") leaves freelist_count at zero.
	var bulk strings.Builder
	bulk.WriteString(`INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms) VALUES `)
	pad := strings.Repeat("x", 400)
	for i := 0; i < streamDeltaBulkV11; i++ {
		if i > 0 {
			bulk.WriteString(",")
		}
		fmt.Fprintf(&bulk, "('P','R-main','bulk-%d','assistant_delta','{\"text\":\"%s\"}',%d)", i, pad, 1000+i)
	}
	rows = append(rows, bulk.String())
	for _, stmt := range rows {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("build stream-delta fixture: %v", err)
		}
	}
	return path
}

// streamDeltaBulkV11 is how many extra main-agent fragments the fixture adds,
// so the migration frees whole pages.
const streamDeltaBulkV11 = 400

// countStreamDeltas counts the push-only stream events in a database: the
// fragments an older forebrain stored and this one does not.
func countStreamDeltas(ctx context.Context, t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM fb_session_events
WHERE event_type IN ('assistant_delta','reasoning_delta','reasoning_done','tool_output_delta')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMigrateAwayStoredStreamDeltas pins the v10→v11 migration that removes
// the stream deltas an older forebrain stored: the main agent's own fragments
// are deleted outright, a covered execution's are deleted, an uncovered one's
// contiguous blocks are merged into single rows (keeping every other field),
// tool-output chunks are deleted where the completed step carries the whole
// output and merged where it does not, the framework's trailing VACUUM leaves
// no free pages, and a backup of the whole database is taken first.
func TestMigrateAwayStoredStreamDeltas(t *testing.T) {
	ctx := context.Background()

	t.Run("covered executions are deleted, uncovered ones merged", func(t *testing.T) {
		path := streamDeltaFixtureV11(t, 10)
		raw, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		before := countStreamDeltas(ctx, t, raw)
		if before != 29+streamDeltaBulkV11 {
			t.Fatalf("fixture holds %d stream deltas, want %d", before, 29+streamDeltaBulkV11)
		}
		raw.Close()

		migrated, err := Open(ctx, path, nil)
		if err != nil {
			t.Fatalf("open the v10 fixture: %v", err)
		}
		defer migrated.Close()
		requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
		requireForeignKeysClean(ctx, t, migrated)

		count := func(query string, args ...any) int {
			t.Helper()
			var n int
			if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), query), args...).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		textTypes := `event_type IN ('assistant_delta','reasoning_delta','reasoning_done')`

		// 1. The main agent's own deltas (no agent_id) are gone.
		if n := count(`SELECT COUNT(*) FROM fb_session_events
			WHERE ` + textTypes + ` AND COALESCE(json_extract(payload_json,'$.agent_id'),'')=''`); n != 0 {
			t.Fatalf("main agent deltas after migration = %d, want 0", n)
		}
		// 2a. E1 is covered by W1's transcript → its deltas are gone.
		if n := count(`SELECT COUNT(*) FROM fb_session_events WHERE run_id='E1' AND ` + textTypes); n != 0 {
			t.Fatalf("covered execution E1 deltas = %d, want 0", n)
		}
		// 2b. E2 is not covered → each contiguous block is one row, in order,
		// with the block's text joined and the other fields kept.
		type ev struct{ typ, text, agent string }
		var got []ev
		rows, err := migrated.QueryContext(ctx, `
SELECT event_type, COALESCE(json_extract(payload_json,'$.text'),''),
       COALESCE(json_extract(payload_json,'$.agent_id'),'')
FROM fb_session_events
WHERE run_id='E2' AND event_type IN ('reasoning_delta','reasoning_done','assistant_delta','tool_call_started')
ORDER BY sequence`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var e ev
			if err := rows.Scan(&e.typ, &e.text, &e.agent); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			got = append(got, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		want := []ev{
			{"reasoning_delta", "R1R2R3", "subagent-2"},
			{"reasoning_done", "", "subagent-2"},
			{"assistant_delta", "A1A2", "subagent-2"},
			{"tool_call_started", "", "subagent-2"},
			{"assistant_delta", "A3A4", "subagent-2"},
		}
		if len(got) != len(want) {
			t.Fatalf("E2 rows after migration = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("E2 row %d = %+v, want %+v", i, got[i], want[i])
			}
		}
		// 2c. E3 has no spawn → merged, not dropped.
		var e3Count int
		var e3Text string
		if err := migrated.QueryRowContext(ctx, `
SELECT COUNT(*), COALESCE(MAX(json_extract(payload_json,'$.text')),'')
FROM fb_session_events WHERE run_id='E3'`).Scan(&e3Count, &e3Text); err != nil {
			t.Fatal(err)
		}
		if e3Count != 1 || e3Text != "XY" {
			t.Fatalf("execution with no spawn = (%d,%q), want one row of %q", e3Count, e3Text, "XY")
		}

		// 3. Tool output: deleted where the completed step carries it, merged
		// where it does not, for the main agent and a subagent alike.
		step := func(runID, stepID string) (deltas int, text string) {
			t.Helper()
			if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `
SELECT COUNT(*), COALESCE(MAX(json_extract(payload_json,'$.text')),'')
FROM fb_session_events
WHERE COALESCE(run_id,'')=? AND event_type='tool_output_delta'
  AND COALESCE(json_extract(payload_json,'$.step_id'),'')=?`), runID, stepID).Scan(&deltas, &text); err != nil {
				t.Fatal(err)
			}
			return deltas, text
		}
		if n, _ := step("R-main", "MS1"); n != 0 {
			t.Fatalf("MS1 tool deltas = %d, want 0", n)
		}
		if n, _ := step("R-main", "MS2"); n != 1 {
			t.Fatalf("MS2 tool deltas = %d, want 1", n)
		} else if _, text := step("R-main", "MS2"); text != "stu" {
			t.Fatalf("MS2 merged text = %q, want %q", text, "stu")
		}
		if n, _ := step("E2", "SS1"); n != 0 {
			t.Fatalf("SS1 tool deltas = %d, want 0", n)
		}
		if n, _ := step("E2", "SS2"); n != 1 {
			t.Fatalf("SS2 tool deltas = %d, want 1", n)
		} else if _, text := step("E2", "SS2"); text != "klm" {
			t.Fatalf("SS2 merged text = %q, want %q", text, "klm")
		}
		// The completed steps survive.
		for _, c := range []struct{ runID, stepID string }{{"R-main", "MS1"}, {"E2", "SS1"}} {
			if n := count(`SELECT COUNT(*) FROM fb_session_events
				WHERE COALESCE(run_id,'')=? AND event_type='tool_call_completed'
				  AND COALESCE(json_extract(payload_json,'$.step_id'),'')=?`, c.runID, c.stepID); n != 1 {
				t.Fatalf("completed step %s/%s = %d, want 1", c.runID, c.stepID, n)
			}
		}

		// After: 4 text deltas of E2 (e2spawn is not one) + 1 of E3 + 2 tool
		// chunks.
		if n := countStreamDeltas(ctx, t, migrated); n != 7 {
			t.Fatalf("stream deltas after migration = %d, want 7", n)
		}

		// The framework's trailing VACUUM reclaimed every freed page.
		var freelist int
		if err := migrated.QueryRowContext(ctx, `PRAGMA freelist_count`).Scan(&freelist); err != nil {
			t.Fatal(err)
		}
		if freelist != 0 {
			t.Fatalf("freelist_count after migration = %d, want 0 (the VACUUM ran)", freelist)
		}

		// The backup exists, is openable, and holds every delta the database
		// had before the migration.
		backupsDir := filepath.Join(filepath.Dir(path), "backups")
		entries, err := os.ReadDir(backupsDir)
		if err != nil {
			t.Fatalf("read the backup directory: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("backup directory holds %d files, want 1", len(entries))
		}
		backup, err := sql.Open("sqlite3", filepath.Join(backupsDir, entries[0].Name()))
		if err != nil {
			t.Fatal(err)
		}
		defer backup.Close()
		if got := countStreamDeltas(ctx, t, backup); got != before {
			t.Fatalf("backup holds %d stream deltas, want the %d the database had before", got, before)
		}
	})

	// The owner keeps one backup, not one per upgrade: the copy this
	// migration writes retires the ones earlier runs left behind, and touches
	// nothing else in the directory.
	t.Run("only the newest backup is kept", func(t *testing.T) {
		path := streamDeltaFixtureV11(t, 10)
		backupsDir := filepath.Join(filepath.Dir(path), "backups")
		if err := os.MkdirAll(backupsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		old := []string{
			"forebrain.state.v10.20200101T000000.000000000Z.sqlite",
			"forebrain.state.v9.19990101T000000.000000000Z.sqlite",
		}
		for _, name := range old {
			if err := os.WriteFile(filepath.Join(backupsDir, name), []byte("old backup"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		migrated, err := Open(ctx, path, nil)
		if err != nil {
			t.Fatalf("open the v10 fixture: %v", err)
		}
		defer migrated.Close()

		entries, err := os.ReadDir(backupsDir)
		if err != nil {
			t.Fatalf("read the backup directory: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("backup directory holds %d files, want 1 (the fresh copy)", len(entries))
		}
		if name := entries[0].Name(); !strings.HasPrefix(name, "forebrain.state.v10.") || !strings.HasSuffix(name, ".sqlite") {
			t.Fatalf("kept backup is %q, want the one this migration wrote", name)
		}
		for _, name := range old {
			if _, err := os.Stat(filepath.Join(backupsDir, name)); !os.IsNotExist(err) {
				t.Fatalf("an older backup survived the migration: %q (stat err %v)", name, err)
			}
		}
	})

	t.Run("files that are not state backups are left alone", func(t *testing.T) {
		path := streamDeltaFixtureV11(t, 10)
		backupsDir := filepath.Join(filepath.Dir(path), "backups")
		if err := os.MkdirAll(backupsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		old := []string{
			"forebrain.state.v10.20200101T000000.000000000Z.sqlite",
			"forebrain.state.v9.19990101T000000.000000000Z.sqlite",
		}
		for _, name := range old {
			if err := os.WriteFile(filepath.Join(backupsDir, name), []byte("old backup"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		unrelated := []string{"notes.txt", "my-restore.sqlite"}
		for _, name := range unrelated {
			if err := os.WriteFile(filepath.Join(backupsDir, name), []byte("the owner's own file"), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		migrated, err := Open(ctx, path, nil)
		if err != nil {
			t.Fatalf("open the v10 fixture: %v", err)
		}
		defer migrated.Close()

		for _, name := range unrelated {
			if _, err := os.Stat(filepath.Join(backupsDir, name)); err != nil {
				t.Fatalf("the migration touched %q: %v", name, err)
			}
		}
		for _, name := range old {
			if _, err := os.Stat(filepath.Join(backupsDir, name)); !os.IsNotExist(err) {
				t.Fatalf("an older backup survived the migration: %q (stat err %v)", name, err)
			}
		}
		entries, err := os.ReadDir(backupsDir)
		if err != nil {
			t.Fatalf("read the backup directory: %v", err)
		}
		if len(entries) != 3 {
			t.Fatalf("backup directory holds %d files, want 3 (the fresh copy plus both unrelated files)", len(entries))
		}
	})

	t.Run("the space check refuses before touching the database", func(t *testing.T) {
		path := streamDeltaFixtureV11(t, 10)
		old := migrationFreeSpace
		migrationFreeSpace = func(string) (int64, error) { return 1, nil }
		defer func() { migrationFreeSpace = old }()

		if _, err := Open(ctx, path, nil); err == nil || !strings.Contains(err.Error(), "free some space and start again") {
			t.Fatalf("open with no room = %v, want the free-space refusal", err)
		}
		raw, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		defer raw.Close()
		var version int
		if err := raw.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version != 10 {
			t.Fatalf("user_version after a refused backup = %d, want the fixture's 10 (the database was not touched)", version)
		}
		if n := countStreamDeltas(ctx, t, raw); n != 29+streamDeltaBulkV11 {
			t.Fatalf("stream deltas after a refused backup = %d, want all %d", n, 29+streamDeltaBulkV11)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "backups")); !os.IsNotExist(err) {
			t.Fatalf("a refused backup left a backups directory behind: %v", err)
		}
	})

	t.Run("an already-current database is left alone", func(t *testing.T) {
		path := streamDeltaFixtureV11(t, stateSchemaVersion)
		migrated, err := Open(ctx, path, nil)
		if err != nil {
			t.Fatalf("open an already-current database: %v", err)
		}
		defer migrated.Close()
		requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
		if n := countStreamDeltas(ctx, t, migrated); n != 29+streamDeltaBulkV11 {
			t.Fatalf("an already-current database's deltas changed: %d, want the kept %d", n, 29+streamDeltaBulkV11)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(path), "backups")); !os.IsNotExist(err) {
			t.Fatalf("an already-current database was backed up: %v", err)
		}
	})
}

func TestStateV20UpgradesToV21AddsArtifacts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/s')`,
		`DROP TABLE fb_artifacts`,
		`PRAGMA user_version = 20`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v20 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	want := map[string]bool{"id": true, "agent_id": true, "session_id": true, "run_id": true,
		"tool_call_id": true, "path": true, "rel_path": true, "name": true, "title": true,
		"description": true, "mime": true, "kind": true, "preview": true, "size": true,
		"mtime_ns": true, "sha256": true, "origin": true, "created_at": true}
	rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('fb_artifacts')`)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("fb_artifacts columns = %v, want %v", got, want)
	}
	for name := range want {
		if !got[name] {
			t.Fatalf("fb_artifacts lost column %s", name)
		}
	}
	// The run-end frames join on run_id; the session list orders on
	// created_at — both indexes must come with the table.
	for _, idx := range []string{"idx_fb_artifacts_session", "idx_fb_artifacts_run"} {
		var count int
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`), idx).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("index %s count = %d, want 1", idx, count)
		}
	}
}

// TestStateV21UpgradesToV22AddsTasks carries a v21 state file forward: the
// batch task tables arrive, the conversations and projects already in the file
// keep their rows, and the new tables hold nothing.
func TestStateV21UpgradesToV22AddsTasks(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_projects(id, agent_id, name, icon, description, instructions, root, project_key, memory_scope, resource_access, pinned, last_attach_dir, project_type, created_at, updated_at)
		 VALUES('prj','main','batch','','','','/repo/batch','-repo-batch','shared',1,0,'','batch',10,10)`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/batch')`,
		`DROP TABLE fb_task_executions`,
		`DROP TABLE fb_tasks`,
		`PRAGMA user_version = 21`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v21 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	for table, want := range map[string]map[string]bool{
		"fb_tasks": {"id": true, "agent_id": true, "project_id": true, "title": true, "input_text": true,
			"input_set": true, "external_ref": true, "origin": true, "origin_ref": true,
			"created_at": true, "updated_at": true},
		"fb_task_executions": {"session_id": true, "task_id": true, "seq": true, "workspace": true,
			"status": true, "error_code": true, "error_text": true, "started_at": true,
			"finished_at": true, "created_at": true, "notify_error": true},
	} {
		rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('`+table+`')`)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			got[name] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s columns = %v, want %v", table, got, want)
		}
		for name := range want {
			if !got[name] {
				t.Fatalf("%s lost column %s", table, name)
			}
		}
		var count int
		if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("%s holds %d rows after the upgrade, want none", table, count)
		}
	}

	for _, idx := range []string{"idx_fb_tasks_project_updated", "idx_fb_tasks_external_ref"} {
		var count int
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name=?`), idx).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 1 {
			t.Fatalf("index %s count = %d, want 1", idx, count)
		}
	}

	// The rows the file already held are untouched, and the new tables are
	// usable through the store the migration's schema describes.
	var sessions, projects int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions`).Scan(&sessions); err != nil {
		t.Fatal(err)
	}
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_projects`).Scan(&projects); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || projects != 1 {
		t.Fatalf("after the upgrade: %d sessions, %d projects; want the row each", sessions, projects)
	}
	task, err := NewProjectStore(migrated, "main").CreateTask(ctx, Task{ProjectID: "prj", Title: "first"})
	if err != nil {
		t.Fatalf("create a task on the migrated database: %v", err)
	}
	if _, err := NewProjectStore(migrated, "main").AddTaskExecution(ctx, task.ID, "s", "/repo/batch"); err != nil {
		t.Fatalf("open an execution on the migrated database: %v", err)
	}
}

// TestStateV22UpgradesToV23AddsTaskNotify carries a v22 state file forward: the
// notification target column and the delivery-failure column arrive, the rows
// already in the file keep their values, and the new columns read as "notify
// nobody" and "nothing failed to arrive".
func TestStateV22UpgradesToV23AddsTaskNotify(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_projects(id, agent_id, name, icon, description, instructions, root, project_key, memory_scope, resource_access, pinned, last_attach_dir, project_type, created_at, updated_at)
		 VALUES('prj','main','batch','','','','/repo/batch','-repo-batch','shared',1,0,'','batch',10,10)`,
		`INSERT INTO fb_tasks(id, agent_id, project_id, title, created_at, updated_at) VALUES('tsk','main','prj','first',10,10)`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','s',10,10,'/repo/batch')`,
		`INSERT INTO fb_task_executions(session_id, task_id, seq, workspace, status, created_at) VALUES('s','tsk',1,'/repo/batch/tasks/tsk/1','completed',10)`,
		`ALTER TABLE fb_task_executions DROP COLUMN notify_error`,
		`ALTER TABLE fb_projects DROP COLUMN task_notify_json`,
		`PRAGMA user_version = 22`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v22 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	var projectNotify string
	if err := migrated.QueryRowContext(ctx, `SELECT task_notify_json FROM fb_projects WHERE id='prj'`).Scan(&projectNotify); err != nil {
		t.Fatalf("fb_projects.task_notify_json after the upgrade: %v", err)
	}
	if projectNotify != "[]" {
		t.Fatalf("an existing project's targets = %q, want the empty list", projectNotify)
	}
	var notifyErr string
	if err := migrated.QueryRowContext(ctx, `SELECT notify_error FROM fb_task_executions WHERE session_id='s'`).Scan(&notifyErr); err != nil {
		t.Fatalf("fb_task_executions.notify_error after the upgrade: %v", err)
	}
	if notifyErr != "" {
		t.Fatalf("an existing execution's delivery failure = %q, want none", notifyErr)
	}

	// The upgraded file is usable through the store the new shape describes.
	store := NewProjectStore(migrated, "main")
	p, err := store.Get(ctx, "prj")
	if err != nil {
		t.Fatal(err)
	}
	targets := []TaskNotifyTarget{{Channel: "feishu", Target: "oc_1"}}
	if _, err := store.Update(ctx, p.ID, UpdateProjectInput{TaskNotify: &targets}); err != nil {
		t.Fatalf("write targets on the migrated database: %v", err)
	}
	if err := store.SetExecutionNotifyError(ctx, "s", "channel unreachable"); err != nil {
		t.Fatalf("record a delivery failure on the migrated database: %v", err)
	}
	if got, err := store.ExecutionNotifyError(ctx, "s"); err != nil || got != "channel unreachable" {
		t.Fatalf("delivery failure after writing it = %q err=%v", got, err)
	}
}

// TestStateV28UpgradesToV29AddsBatchSandbox carries a v28 state file forward
// (plans/216): the batch project's sandbox column arrives, every existing
// project reads as "sandbox on" — the value a new batch project starts with
// and the only safe reading for a task nobody watches — and a project's own
// switch is readable and writable through the store afterwards.
func TestStateV28UpgradesToV29AddsBatchSandbox(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_projects(id, agent_id, name, icon, description, instructions, root, project_key, memory_scope, resource_access, pinned, last_attach_dir, project_type, created_at, updated_at)
		 VALUES('prj','main','batch','','','','/repo/batch','-repo-batch','shared',1,0,'','batch',10,10)`,
		`ALTER TABLE fb_projects DROP COLUMN batch_sandbox`,
		`PRAGMA user_version = 28`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v28 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	store := NewProjectStore(migrated, "main")
	p, err := store.Get(ctx, "prj")
	if err != nil {
		t.Fatalf("read the migrated project: %v", err)
	}
	if !p.BatchSandbox {
		t.Fatal("an existing project must read as sandbox on")
	}
	off := false
	updated, err := store.Update(ctx, p.ID, UpdateProjectInput{BatchSandbox: &off})
	if err != nil {
		t.Fatalf("turn the switch off: %v", err)
	}
	if updated.BatchSandbox {
		t.Fatal("the project's own switch did not take the stored value")
	}
	reloaded, err := store.Get(ctx, p.ID)
	if err != nil {
		t.Fatalf("read the project back: %v", err)
	}
	if reloaded.BatchSandbox {
		t.Fatal("the switch did not survive the round trip")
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

// TestFileReadStateMigrationFromV24AddsTheTable carries a v24 state file
// forward: the read-baseline table arrives with the columns the store reads and
// writes, an existing conversation keeps everything it had, and the table
// starts empty (a baseline is a fact of a read, never something a migration can
// invent).
func TestFileReadStateMigrationFromV24AddsTheTable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s','main','kept',10,10,'/repo/app')`,
		`INSERT INTO fb_messages(session_id, role, content, created_at, message_id) VALUES('s','user','hello',11,'m-1')`,
		`DROP TABLE fb_file_read_states`,
		`PRAGMA user_version = 24`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v24 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	var columns []string
	rows, err := migrated.QueryContext(ctx, `SELECT name FROM pragma_table_info('fb_file_read_states')`)
	if err != nil {
		t.Fatalf("a v24 file did not gain fb_file_read_states: %v", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		t.Fatal(err)
	}
	_ = rows.Close()
	want := []string{"session_id", "agent_id", "path", "mod_time_ns", "size", "sha256", "read_at_ns", "touch_kind"}
	if strings.Join(columns, ",") != strings.Join(want, ",") {
		t.Fatalf("fb_file_read_states columns = %v, want %v", columns, want)
	}

	// The conversation kept its rows, and the new table is empty: a migration
	// never manufactures a read nobody performed.
	var messages int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_messages WHERE session_id='s'`).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if messages != 1 {
		t.Fatalf("messages after the upgrade = %d, want the one already there", messages)
	}
	var states int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_file_read_states`).Scan(&states); err != nil {
		t.Fatal(err)
	}
	if states != 0 {
		t.Fatalf("read baselines after the upgrade = %d, want none", states)
	}

	// The upgraded file is usable through the store the new shape describes.
	store := NewSessionStore(migrated, "main")
	if err := store.SaveFileReadState(ctx, FileReadState{
		SessionID: "s",
		Path:      testAbsPath("app", "notes.txt"),
		ModTimeNS: 1700000000000000000,
		Size:      12,
		SHA256:    strings.Repeat("a", 64),
		ReadAtNS:  1700000000000000001,
	}); err != nil {
		t.Fatalf("write a baseline on the migrated database: %v", err)
	}
	if got, ok, err := store.FileReadStateForSession(ctx, "s", testAbsPath("app", "notes.txt")); err != nil || !ok || got.Size != 12 {
		t.Fatalf("baseline after writing it = %+v ok=%v err=%v", got, ok, err)
	}
}

// TestStateV25UpgradesToV26RewritesStoredPresets pins both halves of the preset
// migration (plan 203).
//
// The rewrite: the three ids the old presets stored become the two that exist
// now. A read-only session becomes the default rather than losing its row — a
// deleted row would make the session follow the global preset, which widens it
// exactly when the global one is full access — and a value this binary does not
// know is left alone instead of being guessed at.
//
// The backfill: a session that predates §0.2b and has no row is given the
// workspace_write/default row a new session is now born with, so its posture
// lives in its own row like every other session's. A batch task is skipped (its
// posture is the project type's), and a session that already has a row keeps it
// untouched.
func TestStateV25UpgradesToV26RewritesStoredPresets(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('read-only','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('auto','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('full-access','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('unknown','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('unseeded','main','s',10,10,'/repo/s')`,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd, project_type) VALUES('batch-run','main','s',10,10,'/repo/s','batch')`,
		`INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at) VALUES('read-only','read-only','picker',10)`,
		`INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at) VALUES('auto','auto','picker',11)`,
		`INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at) VALUES('full-access','full-access','yolo',12)`,
		`INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at) VALUES('unknown','something-else','picker',13)`,
		`PRAGMA user_version = 25`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v25 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	want := map[string]string{
		"read-only":   "workspace_write",
		"auto":        "workspace_write",
		"full-access": "full_access",
		"unknown":     "something-else",
	}
	for sessionID, preset := range want {
		var got string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT preset FROM fb_session_permission_state WHERE session_id=?`), sessionID).Scan(&got); err != nil {
			t.Fatalf("%s: %v", sessionID, err)
		}
		if got != preset {
			t.Fatalf("%s preset after the upgrade = %q, want %q", sessionID, got, preset)
		}
	}

	// The session that had no row is born with the default one, and a batch
	// task is left without: a row for it would describe a posture it never runs
	// under.
	var preset, source string
	var updatedAt int64
	if err := migrated.QueryRowContext(ctx,
		`SELECT preset, source, updated_at FROM fb_session_permission_state WHERE session_id='unseeded'`,
	).Scan(&preset, &source, &updatedAt); err != nil {
		t.Fatalf("backfilled row: %v", err)
	}
	if preset != "workspace_write" || source != "default" || updatedAt != 1700000000000 {
		t.Fatalf("backfilled row = %q/%q@%d, want workspace_write/default@1700000000000", preset, source, updatedAt)
	}
	if _, _, _, stored, err := NewSessionStore(migrated, "main").SessionPermissionPreset(ctx, "batch-run"); err != nil || stored {
		t.Fatalf("batch session row after the upgrade: stored=%v err=%v, want none", stored, err)
	}
	// The sessions that already had a row kept the row they had — the backfill
	// is guarded by NOT EXISTS, so a picker's choice is not re-labelled as the
	// default.
	for _, sessionID := range []string{"read-only", "auto", "full-access", "unknown"} {
		var gotSource string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT source FROM fb_session_permission_state WHERE session_id=?`), sessionID).Scan(&gotSource); err != nil {
			t.Fatalf("%s source: %v", sessionID, err)
		}
		want := "picker"
		if sessionID == "full-access" {
			want = "yolo"
		}
		if gotSource != want {
			t.Fatalf("%s source after the backfill = %q, want the original %q", sessionID, gotSource, want)
		}
	}
}

// TestStateV26UpgradesToV27RetractsBatchMemories pins both halves of plan 205's
// migration.
//
// The retraction: an existing batch conversation becomes memory-disabled and
// the stage-1 outputs extracted from it are deleted — those rows are the
// memories a batch project must not have contributed. Where such a row had
// already been selected as phase-2 input, its scope is enqueued for another
// consolidation pass, because deleting the row only reaches the consolidated
// memory when phase 2 runs again. An ordinary conversation keeps its output and
// its mode.
//
// The cursor: fb_memory_stage1_outputs gains last_message_row_id, and every row
// that predates it reads NULL — one more full extraction, then incremental.
func TestStateV26UpgradesToV27RetractsBatchMemories(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		// Two batch task conversations in one project, one ordinary
		// conversation in that same project: the retraction must reach only
		// the batch threads.
		`INSERT INTO fb_projects(id, agent_id, name, root, project_key, project_type, created_at, updated_at) VALUES('p','main','batch','/repo/batch','-repo-batch','batch',10,10)`,
		`INSERT INTO fb_sessions(id, agent_id, title, project_type, memory_mode, created_at, updated_at, cwd, project_id) VALUES('batch-selected','main','s','batch','enabled',10,10,'/repo/batch','p')`,
		`INSERT INTO fb_sessions(id, agent_id, title, project_type, memory_mode, created_at, updated_at, cwd, project_id) VALUES('batch-plain','main','s','batch','enabled',10,10,'/repo/batch','p')`,
		`INSERT INTO fb_sessions(id, agent_id, title, project_type, memory_mode, created_at, updated_at, cwd, project_id) VALUES('coding','main','s','coding','enabled',10,10,'/repo/batch','p')`,
		`INSERT INTO fb_memory_stage1_outputs(thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, generated_at, selected_for_phase2)
			VALUES('batch-selected','main','-repo-batch',100,'batch learned this','batch summary',100,1)`,
		`INSERT INTO fb_memory_stage1_outputs(thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, generated_at, selected_for_phase2)
			VALUES('batch-plain','main','-repo-batch',100,'batch learned that','batch summary',100,0)`,
		`INSERT INTO fb_memory_stage1_outputs(thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, generated_at, selected_for_phase2)
			VALUES('coding','main','-repo-batch',100,'the user wants root-cause fixes','coding summary',100,0)`,
		// A consolidation pass that already ran for the scope: retracting the
		// batch contribution has to re-open it, which is what the watermark
		// bump of the copied statement does.
		`INSERT INTO fb_memory_jobs(kind, job_key, agent_id, status, finished_at, retry_remaining, input_watermark, last_success_watermark)
			VALUES('memory_consolidate_global','main|project:-repo-batch','main','done',90,3,5,5)`,
		`PRAGMA user_version = 26`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			_ = raw.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	_ = raw.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v26 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	for _, sessionID := range []string{"batch-selected", "batch-plain"} {
		var mode string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT memory_mode FROM fb_sessions WHERE id=?`), sessionID).Scan(&mode); err != nil {
			t.Fatalf("%s: %v", sessionID, err)
		}
		if mode != "disabled" {
			t.Fatalf("%s memory_mode after the upgrade = %q, want disabled", sessionID, mode)
		}
	}
	var codingMode string
	if err := migrated.QueryRowContext(ctx, `SELECT memory_mode FROM fb_sessions WHERE id='coding'`).Scan(&codingMode); err != nil {
		t.Fatal(err)
	}
	if codingMode != "enabled" {
		t.Fatalf("an ordinary conversation's memory_mode = %q, want it untouched", codingMode)
	}

	var batchRows int
	if err := migrated.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id IN ('batch-selected','batch-plain')`).Scan(&batchRows); err != nil {
		t.Fatal(err)
	}
	if batchRows != 0 {
		t.Fatalf("%d batch stage-one outputs survived the retraction", batchRows)
	}
	var rawMemory string
	var lastRowID sql.NullInt64
	if err := migrated.QueryRowContext(ctx,
		`SELECT raw_memory, last_message_row_id FROM fb_memory_stage1_outputs WHERE thread_id='coding'`).Scan(&rawMemory, &lastRowID); err != nil {
		t.Fatalf("the ordinary conversation's output after the upgrade: %v", err)
	}
	if rawMemory != "the user wants root-cause fixes" {
		t.Fatalf("the ordinary conversation's output was rewritten: %q", rawMemory)
	}
	if lastRowID.Valid {
		t.Fatalf("a pre-existing row's cursor = %v, want NULL for one more full extraction", lastRowID)
	}

	// The selected batch output's scope owes a consolidation pass, which the
	// pipeline would otherwise be the only thing able to enqueue. The job is
	// re-opened (pending, finished_at cleared) and its watermark moves past the
	// pass that consumed the now-deleted row, so the retraction is not skipped
	// as already-consolidated input.
	var status string
	var watermark int64
	if err := migrated.QueryRowContext(ctx,
		`SELECT status, input_watermark FROM fb_memory_jobs WHERE kind='memory_consolidate_global' AND agent_id='main' AND job_key='main|project:-repo-batch'`,
	).Scan(&status, &watermark); err != nil {
		t.Fatalf("phase-two job after the retraction: %v", err)
	}
	if status != "pending" || watermark != 6 {
		t.Fatalf("phase-two job = %s@%d, want pending@6", status, watermark)
	}
}

// TestStateV27UpgradesToV28PrunesRetiredConfig pins plan 207's configuration
// cleanup: the section rows 203–206 deleted are gone, the settings those plans
// removed from the sections that stayed are gone, the four string settings
// whose empty value meant the runtime default carry their explicit
// representation, every other stored value is untouched, and the non-Root rows
// (the credential sections and the observed gateway address) are left exactly
// as they were.
func TestStateV27UpgradesToV28PrunesRetiredConfig(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{
		// The sections 203 and 206 retired.
		"approval_policy":     `{"mode":"on-request","granular":{"enabled":true}}`,
		"approvals_reviewer":  `"user"`,
		"auto_review":         `{"policy":"strict"}`,
		"default_permissions": `{"profile":"read-only"}`,
		"permissions":         `{"profiles":[{"name":"p"}]}`,
		"sandbox_mode":        `"workspace-write"`,
		"tools":               `{"command_rewrite":{"enabled":true}}`,
		"windows":             `{"sandbox":"elevated","sandbox_private_desktop":true}`,
		// Sections that stay, each carrying the settings 203–206 removed next
		// to the ones that are still settings.
		"compact":                 `{"model_auto_compact_token_limit":100000,"model_auto_compact_token_limit_scope":"total","remote_compaction":true,"remote_compaction_v2":{"enabled":true},"auto_compact_percent":70,"prompt":"keep me"}`,
		"memories":                `{"use_memories":true,"generate_memories":true,"dedicated_tools":false,"disable_on_external_context":true,"min_rate_limit_remaining_percent":25,"extract_model":"","consolidation_model":"gpt-kept","search_top_k":7}`,
		"features":                `{"exec_permission_approvals":true,"request_permissions_tool":true,"network_proxy":{"dangerously_allow_non_loopback_proxy":true},"memories":false}`,
		"sandbox_workspace_write": `{"go_cache_mode":"shared","exclude_tmpdir_env_var":true,"exclude_slash_tmp":true,"network_access":false,"writable_roots":["/kept"]}`,
		"agents":                  `{"defaults":{"context_inject":{"warn_remaining_tokens":20000,"block_remaining_tokens":5000,"warn_remaining_percent":12},"guardrails":{"output":{"enabled":true},"retrieval":{"enabled":true},"input":{"max_runes":200000}},"network_retry_max":4,"web_search":{"provider":""},"web_fetch":{"provider":""}},"definitions":{"main":{"primary":true,"llm_providers":[{"provider":"openai","model":"gpt-kept","api_key":"sk-kept"}]}}}`,
		// Non-Root rows: the credential sections and plan 206's observed
		// address. A configuration cleanup must not touch them.
		"auth.chatgpt":            `{"auth_mode":"chatgpt","tokens":{"access_token":"at","refresh_token":"rt"}}`,
		"auth.opencode":           `{"access_token":"oat"}`,
		"gateway.observed_origin": `{"origin":"https://work.example"}`, //nolint:gofmt
	}
	for section, value := range rows {
		stmt := dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_config(section, value_json, updated_at_ms) VALUES(?,?,10)`)
		if _, err := conn.ExecContext(ctx, stmt, section, value); err != nil {
			_ = conn.Close()
			t.Fatalf("insert %s: %v", section, err)
		}
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA user_version = 27`); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	_ = conn.Close()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	migrated, err := Open(ctx, path, nil)
	if err != nil {
		t.Fatalf("open a v27 state file: %v", err)
	}
	defer migrated.Close()
	requireSchemaVersion(ctx, t, migrated, stateSchemaVersion)
	requireForeignKeysClean(ctx, t, migrated)

	stored := map[string]map[string]any{}
	query, err := migrated.QueryContext(ctx, `SELECT section, value_json FROM fb_config`)
	if err != nil {
		t.Fatal(err)
	}
	for query.Next() {
		var section, value string
		if err := query.Scan(&section, &value); err != nil {
			query.Close()
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(value), &doc); err != nil {
			query.Close()
			t.Fatalf("section %s is not an object: %v", section, err)
		}
		stored[section] = doc
	}
	query.Close()
	if err := query.Err(); err != nil {
		t.Fatal(err)
	}

	for _, section := range []string{
		"approval_policy", "approvals_reviewer", "auto_review", "default_permissions",
		"permissions", "sandbox_mode", "tools", "windows",
	} {
		if _, ok := stored[section]; ok {
			t.Errorf("retired section %s survived the migration", section)
		}
	}

	// The retired settings are gone and the ones that are still settings are
	// exactly what they were.
	requireStoredPaths(t, stored, "compact", map[string]any{
		"auto_compact_percent": float64(70),
		"prompt":               "keep me",
	}, "model_auto_compact_token_limit", "model_auto_compact_token_limit_scope",
		"remote_compaction", "remote_compaction_v2")
	requireStoredPaths(t, stored, "memories", map[string]any{
		"consolidation_model": "gpt-kept",
		"extract_model":       "current",
		"search_top_k":        float64(7),
	}, "use_memories", "generate_memories", "dedicated_tools",
		"disable_on_external_context", "min_rate_limit_remaining_percent")
	requireStoredPaths(t, stored, "features", map[string]any{
		"memories": false,
	}, "exec_permission_approvals", "request_permissions_tool", "network_proxy")
	requireStoredPaths(t, stored, "sandbox_workspace_write", map[string]any{
		"network_access": false,
		"writable_roots": []any{"/kept"},
	}, "go_cache_mode", "exclude_tmpdir_env_var", "exclude_slash_tmp")

	agents := stored["agents"]
	defaults, _ := agents["defaults"].(map[string]any)
	if defaults == nil {
		t.Fatalf("agents.defaults disappeared: %v", agents)
	}
	contextInject, _ := defaults["context_inject"].(map[string]any)
	if _, ok := contextInject["warn_remaining_tokens"]; ok {
		t.Errorf("agents.defaults.context_inject.warn_remaining_tokens survived: %v", contextInject)
	}
	if _, ok := contextInject["block_remaining_tokens"]; ok {
		t.Errorf("agents.defaults.context_inject.block_remaining_tokens survived: %v", contextInject)
	}
	if got := contextInject["warn_remaining_percent"]; got != float64(12) {
		t.Errorf("agents.defaults.context_inject.warn_remaining_percent = %v, want 12", got)
	}
	guardrails, _ := defaults["guardrails"].(map[string]any)
	if _, ok := guardrails["output"]; ok {
		t.Errorf("agents.defaults.guardrails.output survived: %v", guardrails)
	}
	if _, ok := guardrails["retrieval"]; ok {
		t.Errorf("agents.defaults.guardrails.retrieval survived: %v", guardrails)
	}
	if input, _ := guardrails["input"].(map[string]any); input["max_runes"] != float64(200000) {
		t.Errorf("agents.defaults.guardrails.input = %v, want it untouched", guardrails["input"])
	}
	webSearch, _ := defaults["web_search"].(map[string]any)
	if got := webSearch["provider"]; got != "none" {
		t.Errorf("agents.defaults.web_search.provider = %v, want the explicit none", got)
	}
	webFetch, _ := defaults["web_fetch"].(map[string]any)
	if got := webFetch["provider"]; got != "builtin" {
		t.Errorf("agents.defaults.web_fetch.provider = %v, want the explicit builtin", got)
	}
	if got := defaults["network_retry_max"]; got != float64(4) {
		t.Errorf("agents.defaults.network_retry_max = %v, want 4", got)
	}
	definitions, _ := agents["definitions"].(map[string]any)
	mainDef, _ := definitions["main"].(map[string]any)
	providers, _ := mainDef["llm_providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("agents.definitions.main.llm_providers = %v, want the stored entry", mainDef)
	}
	if entry, _ := providers[0].(map[string]any); entry["api_key"] != "sk-kept" {
		t.Errorf("the stored provider entry was rewritten: %v", providers[0])
	}

	// Non-Root rows are byte-for-byte what they were.
	for section, want := range map[string]string{
		"auth.chatgpt":            `{"auth_mode":"chatgpt","tokens":{"access_token":"at","refresh_token":"rt"}}`,
		"auth.opencode":           `{"access_token":"oat"}`,
		"gateway.observed_origin": `{"origin":"https://work.example"}`,
	} {
		var got string
		if err := migrated.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(migrated), `SELECT value_json FROM fb_config WHERE section=?`), section).Scan(&got); err != nil {
			t.Fatalf("%s: %v", section, err)
		}
		if got != want {
			t.Errorf("%s = %s, want it left alone as %s", section, got, want)
		}
	}
}

// requireStoredPaths asserts one migrated section no longer holds the retired
// paths (dotted, nested) and still holds the values the caller names.
func requireStoredPaths(t *testing.T, stored map[string]map[string]any, section string, keep map[string]any, gone ...string) {
	t.Helper()
	doc, ok := stored[section]
	if !ok {
		t.Fatalf("section %s disappeared", section)
	}
	for _, path := range gone {
		if _, present := configPathValue(doc, path); present {
			t.Errorf("%s.%s survived the migration", section, path)
		}
	}
	for path, want := range keep {
		got, present := configPathValue(doc, path)
		if !present {
			t.Errorf("%s.%s is missing after the migration", section, path)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s.%s = %v, want %v", section, path, got, want)
		}
	}
}

func configPathValue(doc map[string]any, path string) (any, bool) {
	var current any = doc
	for _, key := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[key]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// TestDialectMigrationsMustImplementEveryDialect is the guard behind design
// §0.4: from the multi-database plans on, every schema migration is written
// three times. A migration a MySQL or PostgreSQL database still needs but that
// has no implementation for its engine stops the open — migrateDialectSchema
// asks this before it applies anything — instead of being skipped and leaving
// that database at the old shape while it claims the new version.
//
// The migrations up to stateSchemaVersion keep an empty MySQL and PostgreSQL
// implementation on purpose: those databases are created at the current shape
// and never replay the history SQLite needs (design §2.4).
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

// TestOutputRecordsMigrationReachesAnOlderDatabase pins the v30 migration on
// every engine. A fresh database gets output_records from the schema script and
// never runs a migration, so without this the MySQL and PostgreSQL arms of that
// migration would be proven only by never having been asked for — which is
// exactly what a database 209 created before the table joined the schema is.
func TestOutputRecordsMigrationReachesAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	// Take the object and the version row away, whatever the engine keeps them
	// in: the database now looks like one from before v30.
	if _, err := db.ExecContext(ctx, `DROP TABLE output_records`); err != nil {
		t.Fatalf("drop output_records: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 29`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 29); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	// The same entry point Open uses, so the migration runs through the
	// dispatch that picks this engine's arm.
	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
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

	// The table the migration created is the one the store writes: a row goes
	// in, its id is generated, and it reads back.
	insert := dbx.Rebind(dialect, `INSERT INTO output_records
		(kind, command, original_output, filtered_output, original_output_bytes,
		 filtered_output_bytes, saved_tokens, created_at_ms)
		VALUES (?,?,?,?,?,?,?,?)`)
	if _, err := db.ExecContext(ctx, insert, "shell", "make", "orig", "filt", 4, 4, 0, 1); err != nil {
		t.Fatalf("insert on the migrated table: %v", err)
	}
	var id int64
	var kind string
	read := dbx.Rebind(dialect, `SELECT id, kind FROM output_records WHERE command = ?`)
	if err := db.QueryRowContext(ctx, read, "make").Scan(&id, &kind); err != nil {
		t.Fatalf("read the migrated table: %v", err)
	}
	if id <= 0 || kind != "shell" {
		t.Fatalf("migrated row = id %d kind %q", id, kind)
	}
}

// TestReplicaColumnsMigrationReachesAnOlderDatabase pins the v31 migration on
// every engine, the way TestOutputRecordsMigrationReachesAnOlderDatabase pins
// v30: a fresh database gets the replica columns from its schema script and
// never runs a migration, so without this the three arms would be proven only
// by never having been asked for — which is exactly what a database 209
// created before the columns joined the schema is.
func TestReplicaColumnsMigrationReachesAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	// Take the columns and the version row away, whatever the engine keeps
	// them in: the database now looks like one from before v31.
	for _, column := range []string{"kind", "host", "internal_addr"} {
		if _, err := db.ExecContext(ctx, `ALTER TABLE fb_run_owners DROP COLUMN `+column); err != nil {
			t.Fatalf("drop fb_run_owners.%s: %v", column, err)
		}
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 30`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 30); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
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

	// The columns the migration added are the ones the store writes: a
	// registration goes in and reads back, on every engine alike.
	insert := dbx.Rebind(dialect, `INSERT INTO fb_run_owners
		(owner, heartbeat_at_ms, internal_addr, host, kind)
		VALUES (?,?,?,?,?)`)
	if _, err := db.ExecContext(ctx, insert, "owner-replica", 1, "http://10.0.3.17:8787", "node-a", "gateway"); err != nil {
		t.Fatalf("insert on the migrated table: %v", err)
	}
	var addr, host, kind string
	read := dbx.Rebind(dialect, `SELECT internal_addr, host, kind FROM fb_run_owners WHERE owner = ?`)
	if err := db.QueryRowContext(ctx, read, "owner-replica").Scan(&addr, &host, &kind); err != nil {
		t.Fatalf("read the migrated table: %v", err)
	}
	if addr != "http://10.0.3.17:8787" || host != "node-a" || kind != "gateway" {
		t.Fatalf("migrated row = %q/%q/%q, want the registration that was written", addr, host, kind)
	}
}

// TestLeasesMigrationReachesAnOlderDatabase pins the v32 migration on every
// engine: a fresh database gets fb_leases from its schema script and never runs
// a migration, so without this the three arms would be proven only by never
// having been asked for.
func TestLeasesMigrationReachesAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	if _, err := db.ExecContext(ctx, `DROP TABLE fb_leases`); err != nil {
		t.Fatalf("drop fb_leases: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 31`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 31); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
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

	// The table the migration created is the one the lease store writes: a
	// holder goes in, and a second holder over an expired lease takes over.
	insert := dbx.Rebind(dialect, `INSERT INTO fb_leases(name, holder, expires_at_ms) VALUES(?,?,?)`)
	if _, err := db.ExecContext(ctx, insert, "channel:acct", "webchat-a", 1); err != nil {
		t.Fatalf("insert on the migrated table: %v", err)
	}
	update := dbx.Rebind(dialect, `UPDATE fb_leases SET holder=? WHERE name=? AND expires_at_ms < ?`)
	if _, err := db.ExecContext(ctx, update, "webchat-b", "channel:acct", time.Now().UnixMilli()); err != nil {
		t.Fatalf("take over the migrated lease: %v", err)
	}
	var holder string
	read := dbx.Rebind(dialect, `SELECT holder FROM fb_leases WHERE name = ?`)
	if err := db.QueryRowContext(ctx, read, "channel:acct").Scan(&holder); err != nil {
		t.Fatalf("read the migrated table: %v", err)
	}
	if holder != "webchat-b" {
		t.Fatalf("migrated lease holder = %q, want the replica that took it over", holder)
	}
}

// TestLLMModelTablesMigrationReachesAnOlderDatabase pins the v33 migration on
// every engine: the current schema script already carries both tables and the
// model_id column, so the migration's own path is exercised only by taking a
// fresh database back to v32's shape first.
func TestLLMModelTablesMigrationReachesAnOlderDatabase(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	for _, table := range []string{"fb_llm_models", "fb_env_vars"} {
		if _, err := db.ExecContext(ctx, `DROP TABLE `+table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE fb_session_model_state DROP COLUMN model_id`); err != nil {
		t.Fatalf("drop fb_session_model_state.model_id: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 32`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 32); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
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

	// The tables the migration created are the ones the stores write.
	models := &LLMModelStore{DB: db}
	if _, err := models.Create(ctx, LLMModel{Provider: "migrated", Model: "m"}); err != nil {
		t.Fatalf("insert on the migrated model table: %v", err)
	}
	env := &EnvVarStore{DB: db}
	if err := env.Set(ctx, "MIGRATED_VAR", "v"); err != nil {
		t.Fatalf("insert on the migrated variable table: %v", err)
	}

	// The added column exists and defaults to '' for a row written without it.
	sessions := NewSessionStore(db, "main")
	if err := sessions.EnsureAt(ctx, "v33-session", "v33-session", SessionBirth{}); err != nil {
		t.Fatalf("create the session: %v", err)
	}
	if _, err := sessions.SaveSessionModelSelection(ctx, "v33-session", SessionModelSelection{Provider: "migrated", Model: "m"}); err != nil {
		t.Fatalf("write the model row without an id: %v", err)
	}
	sel, ok, err := sessions.SessionModelSelection(ctx, "v33-session")
	if err != nil || !ok {
		t.Fatalf("read the model row: %v (ok=%v)", err, ok)
	}
	if sel.ModelID != "" {
		t.Fatalf("model_id = %q for a row written without one, want ''", sel.ModelID)
	}
}

// TestStateV33UpgradesToV34AddsSubagentAllowed pins the authorization switch's
// migration (owner 2026-11-10): a v33 database's model rows all read as not
// authorized — the column lands with default 0 and no backfill — and running
// the migration against a table that already carries the column (a fixture
// built from the current schema with a lowered version) skips instead of
// failing on a duplicate.
func TestStateV33UpgradesToV34AddsSubagentAllowed(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	if _, err := db.ExecContext(ctx, `ALTER TABLE fb_llm_models DROP COLUMN subagent_allowed`); err != nil {
		t.Fatalf("drop fb_llm_models.subagent_allowed: %v", err)
	}
	// A row the v33 table already holds: it must migrate as off without a
	// backfill statement touching it.
	if _, err := db.ExecContext(ctx,
		`INSERT INTO fb_llm_models (id, provider, model, created_at, updated_at) VALUES ('llm_v33_row', 'v33p', 'm', 1, 1)`); err != nil {
		t.Fatalf("insert the pre-migration row: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 33`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 33); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
	}

	models := &LLMModelStore{DB: db}
	row, err := models.Get(ctx, "llm_v33_row")
	if err != nil {
		t.Fatalf("read the migrated row: %v", err)
	}
	if row.SubagentAllowed {
		t.Fatal("a row the migration did not touch must read subagent_allowed=false")
	}
	// The store writes the column now: flipping it survives a re-read.
	if err := models.SetSubagentAllowed(ctx, "llm_v33_row", true); err != nil {
		t.Fatalf("flip the switch on the migrated row: %v", err)
	}
	row, err = models.Get(ctx, "llm_v33_row")
	if err != nil || !row.SubagentAllowed {
		t.Fatalf("re-read after flip: %+v (%v)", row, err)
	}

	// A fixture whose table already carries the column skips the ALTER rather
	// than failing on a duplicate.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	switch dialect {
	case dbx.SQLite:
		if err := migrateStateV33ToV34(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	case dbx.MySQL:
		if err := migrateStateV33ToV34MySQL(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	case dbx.Postgres:
		if err := migrateStateV33ToV34Postgres(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	}
}

// TestStateV34PostgresMigrationRepairsAMissingCheck covers the half-migrated
// state the two separate ALTERs can leave behind: the column landed, the named
// CHECK never did, and the version row still says 33. A retry must add the
// check rather than skip on "the column exists", or the constraint is missing
// for good and an upgraded database differs from a fresh one.
func TestStateV34PostgresMigrationRepairsAMissingCheck(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	if dbx.DialectOf(db) != dbx.Postgres {
		t.Skipf("requires %s pointing at PostgreSQL", testDatabaseURLVar)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx,
		`ALTER TABLE fb_llm_models DROP CONSTRAINT IF EXISTS fb_llm_models_subagent_allowed_check`); err != nil {
		t.Fatalf("drop the check: %v", err)
	}
	if err := migrateStateV33ToV34Postgres(ctx, conn); err != nil {
		t.Fatalf("retry the v34 migration: %v", err)
	}
	var present int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM pg_constraint WHERE conname = 'fb_llm_models_subagent_allowed_check' AND conrelid = 'fb_llm_models'::regclass`).Scan(&present); err != nil {
		t.Fatal(err)
	}
	if present != 1 {
		t.Fatalf("named check constraints = %d, want 1", present)
	}
	// Re-running stays a no-op rather than failing on a duplicate constraint.
	if err := migrateStateV33ToV34Postgres(ctx, conn); err != nil {
		t.Fatalf("re-run the v34 migration: %v", err)
	}
}

// downgradeImageRefusalsToV34 puts fb_session_image_refusals back in the shape
// v34 declares, so the v35 migration can be run against a database that really
// carries the old table — rows and foreign key included. SQLite cannot drop a
// column that belongs to its primary key, so it rebuilds; the two servers swap
// the key in one statement, which keeps the foreign key on session_id indexed
// throughout.
func downgradeImageRefusalsToV34(ctx context.Context, t *testing.T, db *sql.DB, dialect dbx.Dialect) {
	t.Helper()
	switch dialect {
	case dbx.SQLite:
		for _, stmt := range []string{
			`CREATE TABLE fb_session_image_refusals_v34 (
  session_id TEXT NOT NULL REFERENCES fb_sessions(id) ON DELETE CASCADE,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  observed_at INTEGER NOT NULL,
  PRIMARY KEY (session_id, provider, model)
) STRICT, WITHOUT ROWID`,
			`DROP TABLE fb_session_image_refusals`,
			`ALTER TABLE fb_session_image_refusals_v34 RENAME TO fb_session_image_refusals`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("downgrade fb_session_image_refusals: %v (%s)", err, stmt)
			}
		}
	case dbx.MySQL:
		if _, err := db.ExecContext(ctx,
			`ALTER TABLE fb_session_image_refusals DROP PRIMARY KEY, DROP COLUMN media, ADD PRIMARY KEY (session_id, provider, model)`); err != nil {
			t.Fatalf("downgrade fb_session_image_refusals: %v", err)
		}
	case dbx.Postgres:
		if _, err := db.ExecContext(ctx,
			`ALTER TABLE fb_session_image_refusals DROP CONSTRAINT fb_session_image_refusals_pkey, DROP COLUMN media, ADD PRIMARY KEY (session_id, provider, model)`); err != nil {
			t.Fatalf("downgrade fb_session_image_refusals: %v", err)
		}
	}
}

// imageRefusalPrimaryKey reads the primary key's columns in key order, in the
// catalog each engine keeps it in.
func imageRefusalPrimaryKey(ctx context.Context, t *testing.T, db *sql.DB, dialect dbx.Dialect) []string {
	t.Helper()
	var query string
	switch dialect {
	case dbx.SQLite:
		query = `SELECT name FROM pragma_table_info('fb_session_image_refusals') WHERE pk > 0 ORDER BY pk`
	case dbx.MySQL:
		query = `SELECT column_name FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = 'fb_session_image_refusals' AND index_name = 'PRIMARY' ORDER BY seq_in_index`
	case dbx.Postgres:
		query = `SELECT a.attname FROM pg_constraint c
			JOIN LATERAL unnest(c.conkey) WITH ORDINALITY AS k(attnum, ord) ON true
			JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = k.attnum
			WHERE c.conrelid = 'fb_session_image_refusals'::regclass AND c.contype = 'p'
			ORDER BY k.ord`
	}
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		t.Fatalf("read the primary key: %v", err)
	}
	defer rows.Close()
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan the primary key: %v", err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the primary key: %v", err)
	}
	return columns
}

// TestStateSchemaV34UpgradesToV35RemembersTheMediaKind pins the migration the
// per-kind record needs (owner 2026-11-12): a v34 database's rows are all
// picture refusals, so they come through reading as media='image', unchanged in
// number and reason; the kind joins the primary key, so the same session,
// provider and model can then hold a PDF refusal beside its picture refusal;
// and running the migration against a table that already carries the column (a
// fixture built from the current schema with a lowered version) skips instead of
// failing on a duplicate table.
func TestStateSchemaV34UpgradesToV35RemembersTheMediaKind(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	if _, err := db.ExecContext(ctx,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s35a','main','s35a',10,10,'/repo/s35a')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO fb_sessions(id, agent_id, title, created_at, updated_at, cwd) VALUES('s35b','main','s35b',10,10,'/repo/s35b')`); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	downgradeImageRefusalsToV34(ctx, t, db, dialect)
	for _, row := range [][4]any{
		{"s35a", "deepseek", "m", "unsupported image"},
		{"s35b", "acme", "vision", "invalid image format"},
	} {
		if _, err := db.ExecContext(ctx, dbx.Rebind(dialect,
			`INSERT INTO fb_session_image_refusals (session_id, provider, model, reason, observed_at) VALUES (?, ?, ?, ?, 10)`),
			row[0], row[1], row[2], row[3]); err != nil {
			t.Fatalf("seed a v34 refusal (%v): %v", row, err)
		}
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 34`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 34); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
		requireForeignKeysClean(ctx, t, db)
	}

	// The kind is a column of the key, in key order.
	if got, want := imageRefusalPrimaryKey(ctx, t, db, dialect), []string{"session_id", "provider", "model", "media"}; !stringSlicesEqual(got, want) {
		t.Fatalf("primary key = %v, want %v", got, want)
	}

	// Both rows are still there, and each reads as the kind every v34 row
	// meant.
	store := NewSessionStore(db, "main")
	for _, row := range [][4]string{
		{"s35a", "deepseek", "m", "unsupported image"},
		{"s35b", "acme", "vision", "invalid image format"},
	} {
		reason, ok, err := store.MediaRefusal(ctx, row[0], row[1], row[2], "image")
		if err != nil || !ok || reason != row[3] {
			t.Fatalf("%v after migration: ok=%v reason=%q err=%v, want the row that was there", row[:3], ok, reason, err)
		}
		if _, ok, err := store.MediaRefusal(ctx, row[0], row[1], row[2], "pdf"); err != nil || ok {
			t.Fatalf("%v must not read as a PDF refusal: ok=%v err=%v", row[:3], ok, err)
		}
	}

	// The same (session, provider, model) now holds a second kind beside the
	// picture refusal — the fact the v34 key could not express.
	if err := store.RecordMediaRefusal(ctx, "s35a", "deepseek", "m", "pdf", "unsupported content type"); err != nil {
		t.Fatalf("record a PDF refusal beside the picture refusal: %v", err)
	}
	refused, err := store.MediaRefusals(ctx, "s35a", "deepseek", "m")
	if err != nil {
		t.Fatalf("read every kind: %v", err)
	}
	if len(refused) != 2 || refused["image"] != "unsupported image" || refused["pdf"] != "unsupported content type" {
		t.Fatalf("refused = %v, want the picture and the PDF side by side", refused)
	}

	// A fixture whose table already carries the column skips the rebuild.
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	switch dialect {
	case dbx.SQLite:
		if err := migrateStateV34ToV35(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	case dbx.MySQL:
		if err := migrateStateV34ToV35MySQL(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	case dbx.Postgres:
		if err := migrateStateV34ToV35Postgres(ctx, conn); err != nil {
			t.Fatalf("re-run over the existing column: %v", err)
		}
	}
	if reason, ok, err := store.MediaRefusal(ctx, "s35a", "deepseek", "m", "pdf"); err != nil || !ok || reason != "unsupported content type" {
		t.Fatalf("the re-run must change nothing: ok=%v reason=%q err=%v", ok, reason, err)
	}
}

// TestStateSchemaV35UpgradesToV36ClearsFabricatedVolcengineImages pins the
// repair of the image switches older builds invented for Volcengine Ark's plan
// models (owner report 2026-11-13): the shipped table answered both capability
// columns, so a model it did not name landed with cap_images = 0 and no window,
// and the image gate then refused pictures for a legal multimodal model. The
// migration clears exactly that signature and leaves every real answer alone —
// a 1 the table held, a 0 on a model that also carries the window the table
// named (the user's explicit off switch), and every hand-added row, whose
// source is empty.
func TestStateSchemaV35UpgradesToV36ClearsFabricatedVolcengineImages(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	// id, model, source, cap_images, cap_context_window
	rows := []struct {
		id, model, source string
		images            int
		window            any
	}{
		{"llm_v36_fabricated", "kimi-k3.1-pro", "volcengine", 0, nil},
		{"llm_v36_true_value", "kimi-k3", "volcengine", 1, nil},
		{"llm_v36_user_off", "glm-5.3", "volcengine", 0, 1024000},
		{"llm_v36_by_hand", "kimi-latest", "", 0, nil},
	}
	for _, row := range rows {
		if _, err := db.ExecContext(ctx, dbx.Rebind(dialect, `
INSERT INTO fb_llm_models (id, provider, model, base_url, api_path, source, cap_images, cap_context_window, created_at, updated_at)
VALUES (?, 'volcengine', ?, 'https://ark.test', '/api/plan', ?, ?, ?, 10, 10)`),
			row.id, row.model, row.source, row.images, row.window); err != nil {
			t.Fatalf("seed %s: %v", row.id, err)
		}
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 35`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 35); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
		requireForeignKeysClean(ctx, t, db)
	} else if version, err := readDialectSchemaVersion(ctx, db, dialect); err != nil || version != stateSchemaVersion {
		t.Fatalf("%s schema version = %d (%v), want %d", dialect, version, err, stateSchemaVersion)
	}

	for _, want := range []struct {
		id     string
		images sql.NullInt64
	}{
		{"llm_v36_fabricated", sql.NullInt64{}},
		{"llm_v36_true_value", sql.NullInt64{Int64: 1, Valid: true}},
		{"llm_v36_user_off", sql.NullInt64{Int64: 0, Valid: true}},
		{"llm_v36_by_hand", sql.NullInt64{Int64: 0, Valid: true}},
	} {
		var got sql.NullInt64
		if err := db.QueryRowContext(ctx,
			dbx.Rebind(dialect, `SELECT cap_images FROM fb_llm_models WHERE id = ?`), want.id).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", want.id, err)
		}
		if got != want.images {
			t.Fatalf("%s cap_images = %+v, want %+v", want.id, got, want.images)
		}
	}
}

// The MiniMax sign-in rows older builds wrote carry an image switch nobody
// declared: the plan listing names model ids and display names only, and an
// offer that says nothing about input modalities is read as "the listing says
// no images", so provisioning stored cap_images = 0. The image gate then
// turned away a multimodal model for a fact nobody had stated (owner report
// 2026-12-11). The migration clears exactly the fabrication's signature and
// leaves every real answer alone: a 1 some listing gave, a row that carries
// any other capability (somebody's own editing), a hand-added row whose source
// is empty, and every other provider.
func TestStateSchemaV37UpgradesToV38ClearsFabricatedMiniMaxImages(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	// id, provider, model, source, cap_images, cap_context_window, cap_pdf, params_json
	rows := []struct {
		id, provider, model, source string
		images                      int
		window, pdf                 any
		params                      string
	}{
		{"llm_v38_fabricated", "minimax-mcode", "MiniMax-M3.1-Flash", "minimax-mcode", 0, nil, nil, ""},
		{"llm_v38_fabricated_plan", "minimax-mplan-cn", "MiniMax-M3", "minimax-mplan-cn", 0, nil, nil, ""},
		{"llm_v38_true_value", "minimax-mcode", "MiniMax-M3", "minimax-mcode", 1, nil, nil, ""},
		{"llm_v38_user_window", "minimax-mcode", "MiniMax-M3.1-Flash-Preview", "minimax-mcode", 0, 1024000, nil, ""},
		{"llm_v38_user_pdf", "minimax-mcode", "MiniMax-M4", "minimax-mcode", 0, nil, 1, ""},
		{"llm_v38_user_params", "minimax-mcode", "MiniMax-M2.7", "minimax-mcode", 0, nil, nil, `{"temperature":0.5}`},
		{"llm_v38_by_hand", "minimax-mcode", "MiniMax-M2.5", "", 0, nil, nil, ""},
		{"llm_v38_other_provider", "opencode-go", "minimax-m3.1-flash", "opencode-go", 0, nil, nil, ""},
	}
	for _, row := range rows {
		if _, err := db.ExecContext(ctx, dbx.Rebind(dialect, `
INSERT INTO fb_llm_models (id, provider, model, base_url, api_path, source, cap_images, cap_context_window, cap_pdf, params_json, catalog_provider, cap_default_effort, subagent_allowed, created_at, updated_at)
VALUES (?, ?, ?, 'https://agent.minimax.io/mavis/api/v1/llm', '/v1/messages', ?, ?, ?, ?, ?, 'minimax', 'max', 1, 10, 10)`),
			row.id, row.provider, row.model, row.source, row.images, row.window, row.pdf, row.params); err != nil {
			t.Fatalf("seed %s: %v", row.id, err)
		}
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 37`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 37); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
		requireForeignKeysClean(ctx, t, db)
	} else if version, err := readDialectSchemaVersion(ctx, db, dialect); err != nil || version != stateSchemaVersion {
		t.Fatalf("%s schema version = %d (%v), want %d", dialect, version, err, stateSchemaVersion)
	}

	for _, want := range []struct {
		id     string
		images sql.NullInt64
	}{
		{"llm_v38_fabricated", sql.NullInt64{}},
		{"llm_v38_fabricated_plan", sql.NullInt64{}},
		{"llm_v38_true_value", sql.NullInt64{Int64: 1, Valid: true}},
		{"llm_v38_user_window", sql.NullInt64{Int64: 0, Valid: true}},
		{"llm_v38_user_pdf", sql.NullInt64{Int64: 0, Valid: true}},
		{"llm_v38_user_params", sql.NullInt64{Int64: 0, Valid: true}},
		{"llm_v38_by_hand", sql.NullInt64{Int64: 0, Valid: true}},
		{"llm_v38_other_provider", sql.NullInt64{Int64: 0, Valid: true}},
	} {
		var got sql.NullInt64
		if err := db.QueryRowContext(ctx,
			dbx.Rebind(dialect, `SELECT cap_images FROM fb_llm_models WHERE id = ?`), want.id).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", want.id, err)
		}
		if got != want.images {
			t.Fatalf("%s cap_images = %+v, want %+v", want.id, got, want.images)
		}
	}
}

// The v39 migration adds the completion marker of the one-shot tool-display
// facts backfill (plan 521D) on every engine. A fresh database gets the table
// from its schema script and never runs the migration, so without this the
// three arms would be proven only by never having been asked for. The
// migration creates the table and nothing else: the walk that rewrites the
// stored rows runs after Open, never inside a migration's lock.
func TestStateSchemaV38UpgradesToV39AddsTheBackfillMarker(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	dialect := dbx.DialectOf(db)

	if _, err := db.ExecContext(ctx, `DROP TABLE fb_state_backfills`); err != nil {
		t.Fatalf("drop the marker table: %v", err)
	}
	if dialect == dbx.SQLite {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version = 38`); err != nil {
			t.Fatalf("lower user_version: %v", err)
		}
	} else if err := writeDialectSchemaVersion(ctx, db, dialect, 38); err != nil {
		t.Fatalf("lower the version row: %v", err)
	}

	if err := migrateStateSchema(ctx, db, ""); err != nil {
		t.Fatalf("%s migrate to v%d: %v", dialect, stateSchemaVersion, err)
	}
	if dialect == dbx.SQLite {
		requireSchemaVersion(ctx, t, db, stateSchemaVersion)
		requireForeignKeysClean(ctx, t, db)
	} else if version, err := readDialectSchemaVersion(ctx, db, dialect); err != nil || version != stateSchemaVersion {
		t.Fatalf("%s schema version = %d (%v), want %d", dialect, version, err, stateSchemaVersion)
	}

	// The table the migration created is the one the backfill writes: the
	// marker reads absent, goes in, reads present, and a second write of the
	// same key changes nothing.
	done, err := ToolDisplayBackfillDone(ctx, db, ToolDisplayBackfillKey)
	if err != nil || done {
		t.Fatalf("%s marker after migration = %v (%v), want absent", dialect, done, err)
	}
	if err := MarkToolDisplayBackfillDone(ctx, db, ToolDisplayBackfillKey, time.UnixMilli(1_700_000_000_000)); err != nil {
		t.Fatalf("%s write marker: %v", dialect, err)
	}
	done, err = ToolDisplayBackfillDone(ctx, db, ToolDisplayBackfillKey)
	if err != nil || !done {
		t.Fatalf("%s marker after write = %v (%v), want present", dialect, done, err)
	}
}

// stringSlicesEqual compares two ordered name lists.
func stringSlicesEqual(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
