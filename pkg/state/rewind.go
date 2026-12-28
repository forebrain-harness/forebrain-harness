package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// SHA256Hex is the hex sha256 of content — the digest a file change records
// for what a tool wrote and a rewind compares a file against.
func SHA256Hex(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// This file is the state layer behind "rewind to before a message" and the
// workbench's changed-files list: the ledger of every file a file tool wrote
// (fb_file_changes), the record of each rewind and how to undo it
// (fb_rewinds), and the message-visibility and event filtering a rewind needs.
// The orchestration that reads and writes them — what "both", "chat" and
// "code" mean — lives in pkg/turn, shared by the gateway and the terminal.

// The ledger's statements. Each SQLite arm is the text this file carried before
// multi-database support; PostgreSQL numbers its parameters and takes COALESCE
// where the others take IFNULL.
var (
	fileChangeInsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_file_changes(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, before_mode, origin, created_at_ms)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		MySQL: `
INSERT INTO fb_file_changes(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, before_mode, origin, created_at_ms)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		Postgres: `
INSERT INTO fb_file_changes(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, before_mode, origin, created_at_ms)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
	}
	deleteFileChangePathSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_file_changes WHERE session_id=? AND path=?`,
		MySQL:    `DELETE FROM fb_file_changes WHERE session_id=? AND path=?`,
		Postgres: `DELETE FROM fb_file_changes WHERE session_id=$1 AND path=$2`,
	}
	// No LIMIT: meta rows are told apart in Go, so a row limit would count
	// them too, and a long run of injected rows would hide the person's own
	// message behind it. The reader stops at the first message it keeps.
	latestUserMessageRowSelectSQL = dbx.SQL{
		SQLite:   `SELECT id, parts FROM fb_messages WHERE session_id=? AND role='user' AND visibility=? ORDER BY id DESC`,
		MySQL:    `SELECT id, parts FROM fb_messages WHERE session_id=? AND role='user' AND visibility=? ORDER BY id DESC`,
		Postgres: `SELECT id, parts FROM fb_messages WHERE session_id=$1 AND role='user' AND visibility=$2 ORDER BY id DESC`,
	}
	userMessageContentSQL = dbx.SQL{
		SQLite:   `SELECT content FROM fb_messages WHERE id=? AND session_id=? AND role='user'`,
		MySQL:    `SELECT content FROM fb_messages WHERE id=? AND session_id=? AND role='user'`,
		Postgres: `SELECT content FROM fb_messages WHERE id=$1 AND session_id=$2 AND role='user'`,
	}
	// No LIMIT, for the reason latestUserMessageRowSelectSQL gives: the
	// reader counts the messages it keeps and stops there.
	visibleUserMessagesSQL = dbx.SQL{
		SQLite: `
SELECT id, content, parts, created_at FROM fb_messages
WHERE session_id=? AND role='user' AND visibility=?
ORDER BY id DESC`,
		MySQL: `
SELECT id, content, parts, created_at FROM fb_messages
WHERE session_id=? AND role='user' AND visibility=?
ORDER BY id DESC`,
		Postgres: `
SELECT id, content, parts, created_at FROM fb_messages
WHERE session_id=$1 AND role='user' AND visibility=$2
ORDER BY id DESC`,
	}
	insertRewindSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_rewinds(id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json)
VALUES(?,?,?,?,?,?,?,?,?)`,
		MySQL: `
INSERT INTO fb_rewinds(id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json)
VALUES(?,?,?,?,?,?,?,?,?)`,
		Postgres: `
INSERT INTO fb_rewinds(id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
	}
	pendingRewindSQL = dbx.SQL{
		SQLite: `
SELECT id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json
FROM fb_rewinds WHERE session_id=? AND state='pending' ORDER BY created_at_ms DESC, id DESC LIMIT 1`,
		MySQL: `
SELECT id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json
FROM fb_rewinds WHERE session_id=? AND state='pending' ORDER BY created_at_ms DESC, id DESC LIMIT 1`,
		Postgres: `
SELECT id, session_id, anchor_message_id, mode, hidden_event_seq_from, files_json, state, created_at_ms, keep_paths_json
FROM fb_rewinds WHERE session_id=$1 AND state='pending' ORDER BY created_at_ms DESC, id DESC LIMIT 1`,
	}
	fixPendingRewindsSQL = dbx.SQL{
		SQLite:   `UPDATE fb_rewinds SET state='fixed' WHERE session_id=? AND state='pending'`,
		MySQL:    `UPDATE fb_rewinds SET state='fixed' WHERE session_id=? AND state='pending'`,
		Postgres: `UPDATE fb_rewinds SET state='fixed' WHERE session_id=$1 AND state='pending'`,
	}
	deleteRewindSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_rewinds WHERE id=?`,
		MySQL:    `DELETE FROM fb_rewinds WHERE id=?`,
		Postgres: `DELETE FROM fb_rewinds WHERE id=$1`,
	}
	// One statement serves both directions of a rewind: it moves the anchor and
	// everything after it between two visibility values.
	setMessageVisibilitySQL = dbx.SQL{
		SQLite:   `UPDATE fb_messages SET visibility=? WHERE session_id=? AND id>=? AND visibility=?`,
		MySQL:    `UPDATE fb_messages SET visibility=? WHERE session_id=? AND id>=? AND visibility=?`,
		Postgres: `UPDATE fb_messages SET visibility=$1 WHERE session_id=$2 AND id>=$3 AND visibility=$4`,
	}
	rewindEventStartSQL = dbx.SQL{
		SQLite: `
SELECT IFNULL(MIN(e.sequence), 0)
FROM fb_session_events e
WHERE e.session_id=? AND TRIM(IFNULL(e.run_id,'')) <> ''
  AND e.run_id = (SELECT TRIM(IFNULL(m.run_id,'')) FROM fb_messages m WHERE m.id=? AND m.session_id=?)`,
		MySQL: `
SELECT IFNULL(MIN(e.sequence), 0)
FROM fb_session_events e
WHERE e.session_id=? AND TRIM(IFNULL(e.run_id,'')) <> ''
  AND e.run_id = (SELECT TRIM(IFNULL(m.run_id,'')) FROM fb_messages m WHERE m.id=? AND m.session_id=?)`,
		Postgres: `
SELECT COALESCE(MIN(e.sequence), 0)
FROM fb_session_events e
WHERE e.session_id=$1 AND TRIM(COALESCE(e.run_id,'')) <> ''
  AND e.run_id = (SELECT TRIM(COALESCE(m.run_id,'')) FROM fb_messages m WHERE m.id=$2 AND m.session_id=$3)`,
	}
	// The statements below follow one placeholder rule: every arm is written
	// with '?' and execution goes through dbx.Rebind(d, ...), which numbers
	// the parameters for PostgreSQL and leaves the other two engines alone.
	// The keep-path chunks appended to deleteAbandonedFileChangesBaseSQL are
	// assembled at run time, so their placeholders are always '?' too and the
	// whole statement is rebound once.
	allPendingRewindsForFixSQL = dbx.SQL{
		SQLite:   `SELECT mode, anchor_message_id, keep_paths_json FROM fb_rewinds WHERE session_id=? AND state='pending'`,
		MySQL:    `SELECT mode, anchor_message_id, keep_paths_json FROM fb_rewinds WHERE session_id=? AND state='pending'`,
		Postgres: `SELECT mode, anchor_message_id, keep_paths_json FROM fb_rewinds WHERE session_id=? AND state='pending'`,
	}
	deleteAbandonedFileChangesBaseSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_file_changes WHERE session_id=? AND anchor_message_id>=?`,
		MySQL:    `DELETE FROM fb_file_changes WHERE session_id=? AND anchor_message_id>=?`,
		Postgres: `DELETE FROM fb_file_changes WHERE session_id=? AND anchor_message_id>=?`,
	}
	deleteAbandonedGapsSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND anchor_message_id>=? AND anchor_message_id>0`,
		MySQL:    `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND anchor_message_id>=? AND anchor_message_id>0`,
		Postgres: `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND anchor_message_id>=? AND anchor_message_id>0`,
	}
	deleteSavepointGapPathSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND path=?`,
		MySQL:    `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND path=?`,
		Postgres: `DELETE FROM fb_savepoint_gaps WHERE session_id=? AND path=?`,
	}
	insertSavepointGapSQL = dbx.SQL{
		SQLite:   `INSERT INTO fb_savepoint_gaps(session_id, anchor_message_id, path, reason, created_at_ms) VALUES(?,?,?,?,?)`,
		MySQL:    `INSERT INTO fb_savepoint_gaps(session_id, anchor_message_id, path, reason, created_at_ms) VALUES(?,?,?,?,?)`,
		Postgres: `INSERT INTO fb_savepoint_gaps(session_id, anchor_message_id, path, reason, created_at_ms) VALUES(?,?,?,?,?)`,
	}
	savepointGapsForSessionSQL = dbx.SQL{
		SQLite:   `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? ORDER BY created_at_ms ASC, id ASC`,
		Postgres: `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? ORDER BY created_at_ms ASC, id ASC`,
	}
	// anchor_message_id=0 rows are always shown: they carry no anchor to
	// branch-prune against, so a preview keeps them whatever it rewinds to.
	savepointGapsSinceSQL = dbx.SQL{
		SQLite:   `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? AND (anchor_message_id>=? OR anchor_message_id=0) ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? AND (anchor_message_id>=? OR anchor_message_id=0) ORDER BY created_at_ms ASC, id ASC`,
		Postgres: `SELECT path, reason, anchor_message_id, created_at_ms FROM fb_savepoint_gaps WHERE session_id=? AND (anchor_message_id>=? OR anchor_message_id=0) ORDER BY created_at_ms ASC, id ASC`,
	}
)

// The two changed-files reads share their column list and their FROM clause;
// only the tail differs. The FROM clause carries the indentation the statement
// has always had, spelled with escapes so it survives as that text: MySQL
// matches SQLite, and PostgreSQL numbers its session parameter.
const (
	changedFileColumns      = `SELECT id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, before_mode, origin, created_at_ms`
	changedFileFromSQLite   = "\n\t\t FROM fb_file_changes WHERE session_id=?"
	changedFileFromPostgres = "\n\t\t FROM fb_file_changes WHERE session_id=$1"
)

// SavepointScopeSupported reports whether a conversation's project gives its
// rewinds a file half: any project type with a root directory works (coding
// and office, git or not) — only batch conversations, which run unattended
// behind their sandbox, rewind the conversation alone.
func SavepointScopeSupported(projectType, projectRoot string) bool {
	return strings.TrimSpace(projectRoot) != "" && NormalizeProjectType(projectType) != ProjectTypeBatch
}

// FileChange is one file write a file tool or shell command recorded. It is
// the value the tool layer hands the store's recorder; the store never
// inspects the file itself.
type FileChange struct {
	SessionID       string
	RunID           string
	StepID          string
	AnchorMessageID int64
	Path            string
	ExistedBefore   bool
	// BeforeSnapshot is the snapshot path written before an overwrite; empty
	// when the file did not exist.
	BeforeSnapshot string
	// AfterSHA256 is the hex sha256 of the bytes written; empty when the write
	// deleted the file.
	AfterSHA256 string
	Deleted     bool
	// BeforeMode is the git-style file mode the file had before the write:
	// 0100644 (33188) for a plain file, 0100755 (33261) for an executable,
	// 0120000 (33206) for a symlink whose snapshot holds the link target.
	// Zero reads as 33188.
	BeforeMode int
	// Origin says what wrote the row: "file_tool" or "shell", or
	// ShellContestedOrigin once the deliverable top-up abstained from a shell
	// row. Empty reads as "file_tool".
	Origin string
	// CreatedAtMs is when the write happened, in Unix milliseconds; zero
	// reads as now.
	CreatedAtMs int64
}

// FileChangeRow is a recorded file change read back, with its ledger id.
type FileChangeRow struct {
	ID              int64
	RunID           string
	StepID          string
	AnchorMessageID int64
	Path            string
	ExistedBefore   bool
	BeforeSnapshot  string
	AfterSHA256     string
	Deleted         bool
	// BeforeMode and Origin read back the columns FileChange stores; a row
	// written before v3 carries the defaults 33188 and "file_tool".
	BeforeMode  int
	Origin      string
	CreatedAtMs int64
}

// RecordFileChange appends one file write to the ledger. It is the
// implementation of tool.FileChangeRecorder; a session with no id is refused
// so a write can never land in the ledger without a conversation to belong to.
func (s *SessionStore) RecordFileChange(ctx context.Context, c FileChange) error {
	return s.RecordFileChanges(ctx, []FileChange{c})
}

// RecordFileChanges appends a batch of file writes to the ledger in one
// transaction. Every row is validated before the transaction opens, so an
// invalid input can never leave a partial batch behind; the per-row error
// messages are the ones RecordFileChange has always returned.
func (s *SessionStore) RecordFileChanges(ctx context.Context, changes []FileChange) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("record file change: session store unavailable")
	}
	if len(changes) == 0 {
		return nil
	}
	type normalizedChange struct {
		sessionID   string
		runID       string
		stepID      string
		anchor      int64
		path        string
		existed     int
		snapshot    string
		afterSHA    string
		deleted     int
		beforeMode  int
		origin      string
		createdAtMs int64
	}
	norm := make([]normalizedChange, 0, len(changes))
	for _, c := range changes {
		sessionID := strings.TrimSpace(c.SessionID)
		if sessionID == "" {
			return fmt.Errorf("record file change: empty session id")
		}
		path := strings.TrimSpace(c.Path)
		if path == "" {
			return fmt.Errorf("record file change: empty path")
		}
		origin := strings.TrimSpace(c.Origin)
		if origin == "" {
			origin = "file_tool"
		}
		beforeMode := c.BeforeMode
		if beforeMode <= 0 {
			beforeMode = 33188
		}
		createdAtMs := c.CreatedAtMs
		if createdAtMs <= 0 {
			createdAtMs = time.Now().UnixMilli()
		}
		norm = append(norm, normalizedChange{
			sessionID: sessionID, runID: strings.TrimSpace(c.RunID), stepID: strings.TrimSpace(c.StepID),
			anchor: c.AnchorMessageID, path: path,
			existed: boolToInt(c.ExistedBefore), snapshot: strings.TrimSpace(c.BeforeSnapshot),
			afterSHA: strings.TrimSpace(c.AfterSHA256), deleted: boolToInt(c.Deleted),
			beforeMode: beforeMode, origin: origin, createdAtMs: createdAtMs,
		})
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return fmt.Errorf("record file change: %w", err)
	}
	defer tx.Rollback()
	for _, n := range norm {
		if _, err := tx.ExecContext(ctx, fileChangeInsertSQL.For(dbx.DialectOf(tx)),
			n.sessionID, n.runID, n.stepID, n.anchor, n.path,
			n.existed, n.snapshot, n.afterSHA, n.deleted, n.beforeMode, n.origin, n.createdAtMs); err != nil {
			return fmt.Errorf("record file change: %w", err)
		}
	}
	return tx.Commit()
}

// FileChangesSince returns the recorded changes whose turn is at or after
// anchorMessageID, oldest first: rewinding to before that message restores
// everything it returns.
func (s *SessionStore) FileChangesSince(ctx context.Context, sessionID string, anchorMessageID int64) ([]FileChangeRow, error) {
	return s.queryFileChanges(ctx, dbx.SQL{
		SQLite:   changedFileColumns + changedFileFromSQLite + ` AND anchor_message_id>=? ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    changedFileColumns + changedFileFromSQLite + ` AND anchor_message_id>=? ORDER BY created_at_ms ASC, id ASC`,
		Postgres: changedFileColumns + changedFileFromPostgres + ` AND anchor_message_id>=$2 ORDER BY created_at_ms ASC, id ASC`,
	}, strings.TrimSpace(sessionID), anchorMessageID)
}

// AllFileChanges returns every change recorded for a conversation, oldest
// first: the source of the workbench's changed-files list.
func (s *SessionStore) AllFileChanges(ctx context.Context, sessionID string) ([]FileChangeRow, error) {
	return s.queryFileChanges(ctx, dbx.SQL{
		SQLite:   changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		MySQL:    changedFileColumns + changedFileFromSQLite + ` ORDER BY created_at_ms ASC, id ASC`,
		Postgres: changedFileColumns + changedFileFromPostgres + ` ORDER BY created_at_ms ASC, id ASC`,
	}, strings.TrimSpace(sessionID))
}

// ShellContestedOrigin is the origin of a shell ledger row the turn-end
// deliverable top-up abstained from: when the row would have been auto-claimed,
// another session's run overlapped the turn in the same project root, and a
// whole-tree snapshot cannot say whose write it was. The row stays exactly as
// recorded for rewind; only deliverables stop treating it as this
// conversation's work. A file_tool row for the same path is exact authorship
// evidence and makes the path deliverable again.
const ShellContestedOrigin = "shell_contested"

var markShellContestedSQL = dbx.SQL{
	SQLite:   `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=? AND path=? AND origin='shell'`,
	MySQL:    `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=? AND path=? AND origin='shell'`,
	Postgres: `UPDATE fb_file_changes SET origin='shell_contested' WHERE session_id=$1 AND path=$2 AND origin='shell'`,
}

// MarkShellContested rewrites every shell row of path in the conversation to
// ShellContestedOrigin. Rows of another origin are left alone.
func (s *SessionStore) MarkShellContested(ctx context.Context, sessionID, path string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("mark shell contested: session store unavailable")
	}
	_, err := s.db.ExecContext(ctx, markShellContestedSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID), strings.TrimSpace(path))
	return err
}

// runTreeCTE is the recursive descent from one run to every run it spawned
// (subagent runs share the conversation and hang off the primary's tree). The
// seed carries the session so a stale id from another conversation can never
// grow a tree here. Both spellings number their parameters the same way: the
// session and the run id, ahead of whatever the statement wrapped around the
// CTE asks.
//
// runSince* is the turn's other half. A subagent a turn continues
// (subagent_continue) runs under the run id and the parent of the turn that
// dispatched it, so the tree of the turn that continued it never reaches what
// it wrote for that turn; the clocks do — the run row's created_at is when the
// turn began, and what the conversation recorded after that is the turn's
// whatever run it was recorded under. The predicate carries the session the
// way the seed does, and an unknown or foreign run reads as NULL, which no
// comparison satisfies: such a run grows no tree and no turn either.
const (
	runTreeCTE = `WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=? AND id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
`
	runTreeCTEPostgres = `WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=$1 AND id=$2
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
`
	// runSince is the turn's start in seconds, as the two spellings of the
	// tree number their parameters: SQLite and MySQL repeat the session and
	// the run id as the third and fourth '?', PostgreSQL as $4 and $5.
	runSinceSQLite   = `(SELECT created_at FROM fb_runs WHERE session_id=? AND id=?)`
	runSincePostgres = `(SELECT created_at FROM fb_runs WHERE session_id=$4 AND id=$5)`
)

// FileChangesForRunTree returns the tracked write set of the turn that runID
// names, oldest first: the changes recorded under that run and every run it
// spawned, plus every change recorded in the conversation since the run began
// (runSince). It is what the turn-end deliverable top-up delivers
// (pkg/turn/deliverables.go). The outer predicate carries the session id —
// fb_file_changes is indexed by session, not by run.
func (s *SessionStore) FileChangesForRunTree(ctx context.Context, sessionID, runID string) ([]FileChangeRow, error) {
	sid := strings.TrimSpace(sessionID)
	run := strings.TrimSpace(runID)
	return s.queryFileChanges(ctx, dbx.SQL{
		SQLite:   runTreeCTE + changedFileColumns + changedFileFromSQLite + ` AND (run_id IN (SELECT id FROM run_tree) OR created_at_ms>=` + runSinceSQLite + `*1000) ORDER BY id ASC`,
		MySQL:    runTreeCTE + changedFileColumns + changedFileFromSQLite + ` AND (run_id IN (SELECT id FROM run_tree) OR created_at_ms>=` + runSinceSQLite + `*1000) ORDER BY id ASC`,
		Postgres: runTreeCTEPostgres + changedFileColumns + ` FROM fb_file_changes WHERE session_id=$3 AND (run_id IN (SELECT id FROM run_tree) OR created_at_ms>=` + runSincePostgres + `*1000) ORDER BY id ASC`,
	}, sid, run, sid, sid, run)
}

// RunTreeIDs returns the ids of the given run and every run it spawned, plus
// every run of the conversation updated since the given run began (runSince):
// the runs whose shell steps the turn-end deliverable top-up reads for changes
// the file-change ledger never sees. The seed is scoped to the session the
// same way FileChangesForRunTree's is, and so is the second half — a run of
// another conversation is never read here.
func (s *SessionStore) RunTreeIDs(ctx context.Context, sessionID, runID string) ([]string, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("run tree: session store unavailable")
	}
	sid := strings.TrimSpace(sessionID)
	runID = strings.TrimSpace(runID)
	if sid == "" || runID == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, runTreeIDsSQL.For(dbx.DialectOf(s.db)), sid, runID, sid, sid, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

var runTreeIDsSQL = dbx.SQL{
	SQLite:   runTreeCTE + `SELECT id FROM fb_runs WHERE id IN (SELECT id FROM run_tree) UNION SELECT id FROM fb_runs WHERE session_id=? AND updated_at>=` + runSinceSQLite,
	MySQL:    runTreeCTE + `SELECT id FROM fb_runs WHERE id IN (SELECT id FROM run_tree) UNION SELECT id FROM fb_runs WHERE session_id=? AND updated_at>=` + runSinceSQLite,
	Postgres: runTreeCTEPostgres + `SELECT id FROM fb_runs WHERE id IN (SELECT id FROM run_tree) UNION SELECT id FROM fb_runs WHERE session_id=$3 AND updated_at>=` + runSincePostgres,
}

func (s *SessionStore) queryFileChanges(ctx context.Context, q dbx.SQL, args ...any) ([]FileChangeRow, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("file changes: session store unavailable")
	}
	rows, err := s.db.QueryContext(ctx, q.For(dbx.DialectOf(s.db)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []FileChangeRow
	for rows.Next() {
		var r FileChangeRow
		var existed, deleted int
		if err := rows.Scan(&r.ID, &r.RunID, &r.StepID, &r.AnchorMessageID, &r.Path, &existed, &r.BeforeSnapshot, &r.AfterSHA256, &deleted, &r.BeforeMode, &r.Origin, &r.CreatedAtMs); err != nil {
			return nil, err
		}
		r.ExistedBefore = existed != 0
		r.Deleted = deleted != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteFileChangePath removes the ledger rows for one path, so a
// single-file revert drops it from the changed-files list.
func (s *SessionStore) DeleteFileChangePath(ctx context.Context, sessionID, path string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("delete file change: session store unavailable")
	}
	_, err := dbx.Exec(ctx, s.db, deleteFileChangePathSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID), strings.TrimSpace(path))
	return err
}

// SavepointGap is one path a savepoint's snapshot tracking cannot restore,
// with the reason it fell outside: a file too large or unreadable to
// snapshot, a snapshot that failed to save or read back, a path under a
// symlinked directory, or a command that touched more paths than one ledger
// batch may carry.
type SavepointGap struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// AnchorMessageID and CreatedAtMs are the row's bookkeeping; they are not
	// part of the JSON a preview serializes.
	AnchorMessageID int64 `json:"-"`
	CreatedAtMs     int64 `json:"-"`
}

// recordSavepointGapsMax is the most gaps one call may write; a longer list
// is truncated rather than half-written.
const recordSavepointGapsMax = 2000

// RecordSavepointGaps replaces the stored gap of every path in gaps with the
// given row, in one transaction. An empty call writes nothing.
func (s *SessionStore) RecordSavepointGaps(ctx context.Context, sessionID string, gaps []SavepointGap) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("record savepoint gaps: session store unavailable")
	}
	if len(gaps) == 0 {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	deduped := make([]SavepointGap, 0, len(gaps))
	seen := map[string]bool{}
	for _, g := range gaps {
		path := strings.TrimSpace(g.Path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		createdAt := g.CreatedAtMs
		if createdAt <= 0 {
			createdAt = time.Now().UnixMilli()
		}
		deduped = append(deduped, SavepointGap{Path: path, Reason: g.Reason, AnchorMessageID: g.AnchorMessageID, CreatedAtMs: createdAt})
		if len(deduped) == recordSavepointGapsMax {
			break
		}
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return fmt.Errorf("record savepoint gaps: %w", err)
	}
	defer tx.Rollback()
	d := dbx.DialectOf(tx)
	for _, g := range deduped {
		if _, err := tx.ExecContext(ctx, dbx.Rebind(d, deleteSavepointGapPathSQL.For(d)), sid, g.Path); err != nil {
			return fmt.Errorf("record savepoint gaps: %w", err)
		}
		if _, err := tx.ExecContext(ctx, dbx.Rebind(d, insertSavepointGapSQL.For(d)),
			sid, g.AnchorMessageID, g.Path, g.Reason, g.CreatedAtMs); err != nil {
			return fmt.Errorf("record savepoint gaps: %w", err)
		}
	}
	return tx.Commit()
}

func (s *SessionStore) querySavepointGaps(ctx context.Context, q dbx.SQL, args ...any) ([]SavepointGap, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("savepoint gaps: session store unavailable")
	}
	rows, err := s.db.QueryContext(ctx, dbx.Rebind(dbx.DialectOf(s.db), q.For(dbx.DialectOf(s.db))), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SavepointGap, 0)
	for rows.Next() {
		var g SavepointGap
		if err := rows.Scan(&g.Path, &g.Reason, &g.AnchorMessageID, &g.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// SavepointGapsForSession returns every gap recorded for a conversation,
// oldest first: the workbench's changed-files tab lists them beside the
// ledger.
func (s *SessionStore) SavepointGapsForSession(ctx context.Context, sessionID string) ([]SavepointGap, error) {
	return s.querySavepointGaps(ctx, savepointGapsForSessionSQL, strings.TrimSpace(sessionID))
}

// SavepointGapsSince returns the gaps a rewind to before anchorMessageID
// would show: those recorded at or after that anchor, plus every gap with no
// anchor, which no rewind owns. Oldest first.
func (s *SessionStore) SavepointGapsSince(ctx context.Context, sessionID string, anchorMessageID int64) ([]SavepointGap, error) {
	return s.querySavepointGaps(ctx, savepointGapsSinceSQL, strings.TrimSpace(sessionID), anchorMessageID)
}

// DeleteSavepointGap drops the gap recorded for one path, as a single-file
// revert does once it has restored the path itself.
func (s *SessionStore) DeleteSavepointGap(ctx context.Context, sessionID, path string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("delete savepoint gap: session store unavailable")
	}
	_, err := dbx.Exec(ctx, s.db, dbx.Rebind(dbx.DialectOf(s.db), deleteSavepointGapPathSQL.For(dbx.DialectOf(s.db))),
		strings.TrimSpace(sessionID), strings.TrimSpace(path))
	return err
}

// LatestUserMessageRowID returns the newest user message's row id for a
// conversation: the anchor a turn's file changes are recorded against. A
// runtime-injected user row — the environment-context block the model request
// carries — is meta, not something the person sent, so it is skipped.
func (s *SessionStore) LatestUserMessageRowID(ctx context.Context, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("latest user message: session store unavailable")
	}
	rows, err := s.db.QueryContext(ctx, latestUserMessageRowSelectSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID), messageVisible)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var parts string
		if err := rows.Scan(&id, &parts); err != nil {
			return 0, err
		}
		if _, _, _, isMeta := ParseMessageParts(parts, ""); isMeta {
			continue
		}
		return id, nil
	}
	return 0, rows.Err()
}

// UserMessageContent returns the display text of one owned user message row.
func (s *SessionStore) UserMessageContent(ctx context.Context, sessionID string, rowID int64) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, fmt.Errorf("user message content: session store unavailable")
	}
	var content string
	err := s.db.QueryRowContext(ctx, userMessageContentSQL.For(dbx.DialectOf(s.db)),
		rowID, strings.TrimSpace(sessionID)).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return content, true, nil
}

// UserMessageRef is one visible message the person sent.
type UserMessageRef struct {
	RowID   int64
	Content string
	// PartsJSON is the row's stored parts: the images and files the message
	// attached, read back through run.UserInputParts the way history is.
	PartsJSON string
	// CreatedAt is when the row was stored, in Unix seconds.
	CreatedAt int64
}

// ListVisibleUserMessages returns up to limit of a conversation's visible
// user messages, newest first — every one when limit is not positive. These
// are the rows a "rewind to before a message" picker lists and the request a
// plan reviewer is handed.
//
// The limit counts the person's messages, not user rows: the runtime injects
// meta user rows too (the environment block, reminders, other agents'
// messages), and a turn can inject dozens of them in a row.
func (s *SessionStore) ListVisibleUserMessages(ctx context.Context, sessionID string, limit int) ([]UserMessageRef, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("list user messages: session store unavailable")
	}
	rows, err := s.db.QueryContext(ctx, visibleUserMessagesSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(sessionID), messageVisible)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserMessageRef{}
	for rows.Next() {
		var r UserMessageRef
		if err := rows.Scan(&r.RowID, &r.Content, &r.PartsJSON, &r.CreatedAt); err != nil {
			return nil, err
		}
		if _, _, _, isMeta := ParseMessageParts(r.PartsJSON, ""); isMeta {
			continue
		}
		out = append(out, r)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, rows.Err()
}

// ListVisibleUserMessagesPage returns one LIMIT/OFFSET page of a conversation's
// non-meta visible user messages, newest first by row id, optionally narrowed
// to rows whose full stored content matches query (case-insensitive on ASCII,
// LIKE metacharacters escaped through titleLikeFor/escapeLikeArg). The meta
// exclusion runs in SQL before LIMIT/OFFSET so injected reminder rows never
// shift page offsets or crowd a person's messages out of a page, and searching
// full content reaches text past a picker's display truncation. It backs the
// /rewind picker's query-backed filter.
func (s *SessionStore) ListVisibleUserMessagesPage(ctx context.Context, sessionID, query string, limit, offset int) ([]UserMessageRef, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("list user messages: session store unavailable")
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	sessionID = strings.TrimSpace(sessionID)
	d := dbx.DialectOf(s.db)
	// The is_meta marker is marshaled on its own with one key ("type"), so the
	// compact object below appears verbatim only as a structural marker part;
	// inside a text part's value its quotes would be JSON-escaped.
	where := `session_id = ` + dbx.Placeholder(d, 1) + ` AND role = 'user' AND visibility = ` + dbx.Placeholder(d, 2) + ` AND parts NOT LIKE '%{"type":"is_meta"}%'`
	args := []any{sessionID, messageVisible}
	if q := strings.TrimSpace(query); q != "" {
		where += ` AND ` + titleLikeFor(d, "content", dbx.Placeholder(d, len(args)+1))
		args = append(args, "%"+escapeLikeArg(q)+"%")
	}
	querySQL := `SELECT id, content, parts, created_at FROM fb_messages WHERE ` + where +
		` ORDER BY id DESC LIMIT ` + dbx.Placeholder(d, len(args)+1) + ` OFFSET ` + dbx.Placeholder(d, len(args)+2)
	rows, err := s.db.QueryContext(ctx, querySQL, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]UserMessageRef, 0, limit)
	for rows.Next() {
		var r UserMessageRef
		if err := rows.Scan(&r.RowID, &r.Content, &r.PartsJSON, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RewindRecord is one "rewind to before a message" as stored.
type RewindRecord struct {
	ID                 string
	SessionID          string
	AnchorMessageID    int64
	Mode               string
	HiddenEventSeqFrom int64
	FilesJSON          string
	State              string
	CreatedAtMs        int64
	// KeepPathsJSON is the JSON array of paths the person excluded from the
	// restore; fixing the rewind in place keeps their ledger rows.
	KeepPathsJSON string
}

// InsertRewind records a rewind.
func (s *SessionStore) InsertRewind(ctx context.Context, rec RewindRecord) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("insert rewind: session store unavailable")
	}
	_, err := dbx.Exec(ctx, s.db, insertRewindSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(rec.ID), strings.TrimSpace(rec.SessionID), rec.AnchorMessageID,
		strings.TrimSpace(rec.Mode), rec.HiddenEventSeqFrom, rec.FilesJSON, strings.TrimSpace(rec.State), rec.CreatedAtMs,
		strings.TrimSpace(rec.KeepPathsJSON))
	if err != nil {
		return fmt.Errorf("insert rewind: %w", err)
	}
	return nil
}

// PendingRewind returns the conversation's undoable rewind, if any. At most one
// rewind is ever pending: a second rewind fixes the first before it runs.
func (s *SessionStore) PendingRewind(ctx context.Context, sessionID string) (RewindRecord, bool, error) {
	if s == nil || s.db == nil {
		return RewindRecord{}, false, fmt.Errorf("pending rewind: session store unavailable")
	}
	var rec RewindRecord
	err := s.db.QueryRowContext(ctx, pendingRewindSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID)).
		Scan(&rec.ID, &rec.SessionID, &rec.AnchorMessageID, &rec.Mode, &rec.HiddenEventSeqFrom, &rec.FilesJSON, &rec.State, &rec.CreatedAtMs, &rec.KeepPathsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return RewindRecord{}, false, nil
	}
	if err != nil {
		return RewindRecord{}, false, err
	}
	return rec, true, nil
}

// fixPendingRewindsKeepChunk is the largest keep-path set one NOT IN carries.
// A larger list is split into several NOT IN chunks joined by AND in the same
// DELETE, which keeps every engine's placeholder and packet limits safe; a
// path is deleted only when it is absent from every chunk.
const fixPendingRewindsKeepChunk = 400

// fixPendingRewindsInTx fixes every pending rewind of a conversation in place
// inside the caller's transaction, and prunes what the rewind made stale: the
// ledger rows and savepoint gaps of the branch the rewind abandoned. A
// rewind's undoable window closed the moment a new user message arrived, so
// the file states it saved for that branch are dead weight — except for the
// paths the person told the rewind to keep, whose rows survive so the
// workbench's changed-files list stays truthful about them.
//
// The prunes run for every pending row's anchor before the rows are marked
// fixed, and the gaps prune skips anchor 0: a gap with no anchor belongs to
// no branch, so only RevertFile may clear it.
func (s *SessionStore) fixPendingRewindsInTx(ctx context.Context, q dbtx, sessionID string) error {
	d := dbx.DialectOf(q)
	rows, err := q.QueryContext(ctx, dbx.Rebind(d, allPendingRewindsForFixSQL.For(d)), sessionID)
	if err != nil {
		return err
	}
	type pendingRewind struct {
		mode     string
		anchor   int64
		keepJSON string
	}
	var pending []pendingRewind
	for rows.Next() {
		var r pendingRewind
		if err := rows.Scan(&r.mode, &r.anchor, &r.keepJSON); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range pending {
		// The gaps of the abandoned branch go first: they carry the anchor
		// themselves, whatever mode the rewind ran in.
		if _, err := q.ExecContext(ctx, dbx.Rebind(d, deleteAbandonedGapsSQL.For(d)), sessionID, r.anchor); err != nil {
			return err
		}
		if r.mode != "both" && r.mode != "code" {
			// A chat-only rewind never touched the ledger; its rows belong to
			// the live conversation.
			continue
		}
		var keepRaw []string
		if strings.TrimSpace(r.keepJSON) != "" {
			if err := json.Unmarshal([]byte(r.keepJSON), &keepRaw); err != nil {
				keepRaw = nil
			}
		}
		keep := make([]string, 0, len(keepRaw))
		seen := map[string]bool{}
		for _, p := range keepRaw {
			k := strings.TrimSpace(p)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			keep = append(keep, k)
		}
		query := strings.TrimSpace(deleteAbandonedFileChangesBaseSQL.For(d))
		args := make([]any, 0, 2+len(keep))
		args = append(args, sessionID, r.anchor)
		for start := 0; start < len(keep); start += fixPendingRewindsKeepChunk {
			end := start + fixPendingRewindsKeepChunk
			if end > len(keep) {
				end = len(keep)
			}
			chunk := keep[start:end]
			query += " AND path NOT IN (" + strings.TrimRight(strings.Repeat("?,", len(chunk)), ",") + ")"
			for _, k := range chunk {
				args = append(args, k)
			}
		}
		if _, err := q.ExecContext(ctx, dbx.Rebind(d, query), args...); err != nil {
			return err
		}
	}
	_, err = q.ExecContext(ctx, fixPendingRewindsSQL.For(d), sessionID)
	return err
}

// FixPendingRewinds fixes every pending rewind of a conversation in place: a
// new user message has been sent, so the rewind can no longer be undone.
func (s *SessionStore) FixPendingRewinds(ctx context.Context, sessionID string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("fix pending rewinds: session store unavailable")
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return fmt.Errorf("fix pending rewinds: %w", err)
	}
	defer tx.Rollback()
	if err := s.fixPendingRewindsInTx(ctx, tx, strings.TrimSpace(sessionID)); err != nil {
		return fmt.Errorf("fix pending rewinds: %w", err)
	}
	return tx.Commit()
}

// DeleteRewind removes a rewind record, as undo does once its files and rows
// are back.
func (s *SessionStore) DeleteRewind(ctx context.Context, id string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("delete rewind: session store unavailable")
	}
	_, err := dbx.Exec(ctx, s.db, deleteRewindSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(id))
	return err
}

// RewindMessagesFrom hides the anchor user message and everything after it
// from the display transcript and the model history, keeping the rows on disk.
// It returns how many rows it moved.
func (s *SessionStore) RewindMessagesFrom(ctx context.Context, sessionID string, anchorMessageID int64) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("rewind messages: session store unavailable")
	}
	res, err := dbx.Exec(ctx, s.db, setMessageVisibilitySQL.For(dbx.DialectOf(s.db)),
		messageRewound, strings.TrimSpace(sessionID), anchorMessageID, messageVisible)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// RestoreRewoundMessages puts the rows a rewind hid back into the transcript.
func (s *SessionStore) RestoreRewoundMessages(ctx context.Context, sessionID string, anchorMessageID int64) (int, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("restore rewound messages: session store unavailable")
	}
	res, err := dbx.Exec(ctx, s.db, setMessageVisibilitySQL.For(dbx.DialectOf(s.db)),
		messageVisible, strings.TrimSpace(sessionID), anchorMessageID, messageRewound)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// RewindEventStart returns the sequence of the first event of the turn the
// anchor user message started, which is where a rewind's hidden event range
// begins. It returns 0 when the anchor's run recorded no events, in which case
// no events are hidden.
func (s *SessionStore) RewindEventStart(ctx context.Context, sessionID string, anchorMessageID int64) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("rewind event start: session store unavailable")
	}
	var seq int64
	err := s.db.QueryRowContext(ctx, rewindEventStartSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(sessionID), anchorMessageID, strings.TrimSpace(sessionID)).Scan(&seq)
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// rewindVisibleEventsPredicate excludes the events a conversation's rewinds
// hide. Every reader of fb_session_events composes it against that table
// unaliased, and the session term carries the table name for a reason: inside
// the NOT EXISTS subquery the FROM list is fb_rewinds, which has a session_id
// of its own, and SQLite resolves an unqualified name in the innermost scope
// first. A bare `session_id` would compare the rewinds row with itself — every
// rewind would then hide events of every conversation, and
// idx_fb_rewinds_session_state could not answer the subquery. A constant, not
// a function of caller-supplied expressions, so there is nothing left to pass
// wrong; a caller that needs an alias has to revisit this.
const rewindVisibleEventsPredicate = `NOT EXISTS (
  SELECT 1 FROM fb_rewinds rw
  WHERE rw.session_id = fb_session_events.session_id
    AND rw.hidden_event_seq_from > 0
    AND fb_session_events.sequence >= rw.hidden_event_seq_from
    AND (rw.state = 'pending' OR fb_session_events.sequence < IFNULL((
          SELECT MIN(e2.sequence)
          FROM fb_session_events e2
          JOIN fb_messages m2 ON m2.run_id = e2.run_id AND m2.session_id = e2.session_id
          WHERE m2.session_id = rw.session_id
            AND m2.role = 'user'
            AND m2.id > rw.anchor_message_id
            AND m2.visibility = 'visible'
            AND TRIM(IFNULL(m2.run_id,'')) <> ''
        ), 9223372036854775807))
)`

// rewindVisibleEventsPredicatePostgres is the same predicate for PostgreSQL:
// COALESCE in place of IFNULL, and a MIN over an empty set falling back to the
// largest BIGINT. The correlation is unchanged — PostgreSQL resolves an
// unqualified name in the innermost scope first too, so the session term keeps
// carrying the table name.
const rewindVisibleEventsPredicatePostgres = `NOT EXISTS (
  SELECT 1 FROM fb_rewinds rw
  WHERE rw.session_id = fb_session_events.session_id
    AND rw.hidden_event_seq_from > 0
    AND fb_session_events.sequence >= rw.hidden_event_seq_from
    AND (rw.state = 'pending' OR fb_session_events.sequence < COALESCE((
          SELECT MIN(e2.sequence)
          FROM fb_session_events e2
          JOIN fb_messages m2 ON m2.run_id = e2.run_id AND m2.session_id = e2.session_id
          WHERE m2.session_id = rw.session_id
            AND m2.role = 'user'
            AND m2.id > rw.anchor_message_id
            AND m2.visibility = 'visible'
            AND TRIM(COALESCE(m2.run_id,'')) <> ''
        ), 9223372036854775807))
)`

// rewindVisibleEventsPredicateFor picks the predicate for d. MySQL takes the
// SQLite text unchanged: IFNULL is MySQL's own function.
func rewindVisibleEventsPredicateFor(d dbx.Dialect) string {
	if d == dbx.Postgres {
		return rewindVisibleEventsPredicatePostgres
	}
	return rewindVisibleEventsPredicate
}
