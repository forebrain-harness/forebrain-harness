package state

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// The session store's statements. Each SQLite arm is the text this file carried
// before multi-database support; PostgreSQL numbers its parameters and takes
// COALESCE where the others take IFNULL. MySQL has no RETURNING, so the one
// statement that reports the row it wrote (insertMessage) reads the new id back
// through LastInsertId there, and the upserts become ON DUPLICATE KEY UPDATE.
var (
	setSessionSourceSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET source=?, updated_at=updated_at WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET source=?, updated_at=updated_at WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET source=$1, updated_at=updated_at WHERE id=$2 AND agent_id=$3`,
	}
	// ensureSessionUpsertSQL keys on fb_sessions.id, the primary key. The
	// conflict clause's owner test is what makes touching another agent's
	// conversation fail; MySQL carries it in the updated value because its
	// ON DUPLICATE KEY UPDATE has no WHERE.
	ensureSessionUpsertSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_sessions(id, title, updated_at, created_at, memory_mode, memory_source, cwd, git_branch, agent_id, source, parent_session_id, project_id, project_type)
		VALUES(?, ?, ?, ?,
			CASE WHEN COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=? AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF(?, ''), NULLIF(?, ''))),
				'coding') = 'batch' THEN 'disabled' ELSE ? END, ?,
			COALESCE(NULLIF((SELECT cwd FROM fb_sessions WHERE id=? AND project_id IS NOT NULL), ''), ?),
			?, ?, ?, NULLIF(?, ''),
			COALESCE((SELECT project_id FROM fb_sessions WHERE id=?), NULLIF(?, ''), NULLIF(?, '')),
			COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=? AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF(?, ''), NULLIF(?, ''))),
				'coding'))
		ON CONFLICT(id) DO UPDATE SET updated_at=excluded.updated_at
		WHERE fb_sessions.agent_id=excluded.agent_id`,
		MySQL: `INSERT INTO fb_sessions(id, title, updated_at, created_at, memory_mode, memory_source, cwd, git_branch, agent_id, source, parent_session_id, project_id, project_type)
		SELECT ?, ?, ?, ?,
			CASE WHEN COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=? AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF(?, ''), NULLIF(?, ''))),
				'coding') = 'batch' THEN 'disabled' ELSE ? END, ?,
			COALESCE(NULLIF((SELECT cwd FROM fb_sessions WHERE id=? AND project_id IS NOT NULL), ''), ?),
			?, ?, ?, NULLIF(?, ''),
			COALESCE((SELECT project_id FROM fb_sessions WHERE id=?), NULLIF(?, ''), NULLIF(?, '')),
			COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=? AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF(?, ''), NULLIF(?, ''))),
				'coding')
		ON DUPLICATE KEY UPDATE updated_at=IF(fb_sessions.agent_id=VALUES(agent_id), VALUES(updated_at), updated_at)`,
		Postgres: `INSERT INTO fb_sessions(id, title, updated_at, created_at, memory_mode, memory_source, cwd, git_branch, agent_id, source, parent_session_id, project_id, project_type)
		VALUES($1, $2, $3, $4,
			CASE WHEN COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=$5 AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF($6, ''), NULLIF($7, ''))),
				'coding') = 'batch' THEN 'disabled' ELSE $8 END, $9,
			COALESCE(NULLIF((SELECT cwd FROM fb_sessions WHERE id=$10 AND project_id IS NOT NULL), ''), $11),
			$12, $13, $14, NULLIF($15, ''),
			COALESCE((SELECT project_id FROM fb_sessions WHERE id=$16), NULLIF($17, ''), NULLIF($18, '')),
			COALESCE(
				(SELECT project_type FROM fb_sessions WHERE id=$19 AND project_id IS NOT NULL),
				(SELECT project_type FROM fb_projects WHERE id = COALESCE(NULLIF($20, ''), NULLIF($21, ''))),
				'coding'))
		ON CONFLICT(id) DO UPDATE SET updated_at=excluded.updated_at
		WHERE fb_sessions.agent_id=excluded.agent_id`,
	}
	ensureSessionPresetSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT id, ?, ?, ? FROM fb_sessions
		WHERE id=? AND agent_id=? AND project_type <> 'batch'
			AND NOT EXISTS (SELECT 1 FROM fb_session_permission_state p WHERE p.session_id=?)
		ON CONFLICT(session_id) DO NOTHING`,
		MySQL: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT id, ?, ?, ? FROM fb_sessions
		WHERE id=? AND agent_id=? AND project_type <> 'batch'
			AND NOT EXISTS (SELECT 1 FROM fb_session_permission_state p WHERE p.session_id=?)
		ON DUPLICATE KEY UPDATE session_id=session_id`,
		Postgres: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT id, $1, $2, $3 FROM fb_sessions
		WHERE id=$4 AND agent_id=$5 AND project_type <> 'batch'
			AND NOT EXISTS (SELECT 1 FROM fb_session_permission_state p WHERE p.session_id=$6)
		ON CONFLICT(session_id) DO NOTHING`,
	}
	sessionOwnerSelectSQL = dbx.SQL{
		SQLite:   `SELECT agent_id FROM fb_sessions WHERE id=?`,
		MySQL:    `SELECT agent_id FROM fb_sessions WHERE id=?`,
		Postgres: `SELECT agent_id FROM fb_sessions WHERE id=$1`,
	}
	sessionExistsSQL = dbx.SQL{
		SQLite: `
SELECT CASE WHEN EXISTS(
	SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?
) THEN 1 ELSE 0 END`,
		MySQL: `
SELECT CASE WHEN EXISTS(
	SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?
) THEN 1 ELSE 0 END`,
		Postgres: `
SELECT CASE WHEN EXISTS(
	SELECT 1 FROM fb_sessions WHERE id=$1 AND agent_id=$2
) THEN 1 ELSE 0 END`,
	}
	setSessionTitleSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET title=?, updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET title=?, updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET title=$1, updated_at=$2 WHERE id=$3 AND agent_id=$4`,
	}
	sessionTitleSelectSQL = dbx.SQL{
		SQLite:   `SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT title FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	setParentSessionIDSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET parent_session_id=NULLIF(?,''), updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET parent_session_id=NULLIF(?,''), updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET parent_session_id=NULLIF($1,''), updated_at=$2 WHERE id=$3 AND agent_id=$4`,
	}
	childSessionsRecentSQL = dbx.SQL{
		SQLite: `SELECT id, title, updated_at, source
		 FROM fb_sessions
		 WHERE parent_session_id = ? AND agent_id = ? AND source <> ?
		 ORDER BY updated_at DESC
		 LIMIT ?`,
		MySQL: `SELECT id, title, updated_at, source
		 FROM fb_sessions
		 WHERE parent_session_id = ? AND agent_id = ? AND source <> ?
		 ORDER BY updated_at DESC
		 LIMIT ?`,
		Postgres: `SELECT id, title, updated_at, source
		 FROM fb_sessions
		 WHERE parent_session_id = $1 AND agent_id = $2 AND source <> $3
		 ORDER BY updated_at DESC
		 LIMIT $4`,
	}
	listSessionsRecentSQL = dbx.SQL{
		SQLite: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
	 FROM fb_sessions
	 WHERE agent_id = ? AND source NOT IN (?, ?)
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC
	 LIMIT ?`,
		MySQL: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
	 FROM fb_sessions
	 WHERE agent_id = ? AND source NOT IN (?, ?)
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC
	 LIMIT ?`,
		Postgres: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
	 FROM fb_sessions
	 WHERE agent_id = $1 AND source NOT IN ($2, $3)
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC
	 LIMIT $4`,
	}
	listSessionsOfSourceSQL = dbx.SQL{
		SQLite: `SELECT id, title, updated_at, source
	 FROM fb_sessions
	 WHERE agent_id = ? AND project_id IS NULL AND source = ?
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC, id ASC
	 LIMIT ?`,
		MySQL: `SELECT id, title, updated_at, source
	 FROM fb_sessions
	 WHERE agent_id = ? AND project_id IS NULL AND source = ?
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC, id ASC
	 LIMIT ?`,
		Postgres: `SELECT id, title, updated_at, source
	 FROM fb_sessions
	 WHERE agent_id = $1 AND project_id IS NULL AND source = $2
	   AND ` + conversationHoldsAMessage + `
	 ORDER BY updated_at DESC, id ASC
	 LIMIT $3`,
	}
	sessionIDWithLatestMessageSQL = dbx.SQL{
		SQLite: `SELECT s.id FROM fb_sessions s
		 WHERE s.agent_id = ?
		   AND EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.visibility = 'visible')
		 ORDER BY s.updated_at DESC, s.id DESC
		 LIMIT 1`,
		MySQL: `SELECT s.id FROM fb_sessions s
		 WHERE s.agent_id = ?
		   AND EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.visibility = 'visible')
		 ORDER BY s.updated_at DESC, s.id DESC
		 LIMIT 1`,
		Postgres: `SELECT s.id FROM fb_sessions s
		 WHERE s.agent_id = $1
		   AND EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.visibility = 'visible')
		 ORDER BY s.updated_at DESC, s.id DESC
		 LIMIT 1`,
	}
	lastAssistantTextSQL = dbx.SQL{
		SQLite: `SELECT content FROM fb_messages
		WHERE run_id = ? AND role = 'assistant' AND visibility = 'visible'
		ORDER BY id DESC LIMIT 1`,
		MySQL: `SELECT content FROM fb_messages
		WHERE run_id = ? AND role = 'assistant' AND visibility = 'visible'
		ORDER BY id DESC LIMIT 1`,
		Postgres: `SELECT content FROM fb_messages
		WHERE run_id = $1 AND role = 'assistant' AND visibility = 'visible'
		ORDER BY id DESC LIMIT 1`,
	}
	lastTranscriptRowIDSQL = dbx.SQL{
		SQLite: `
		SELECT MAX(id) FROM fb_messages
		WHERE session_id = ? AND visibility = 'visible'`,
		MySQL: `
		SELECT MAX(id) FROM fb_messages
		WHERE session_id = ? AND visibility = 'visible'`,
		Postgres: `
		SELECT MAX(id) FROM fb_messages
		WHERE session_id = $1 AND visibility = 'visible'`,
	}
	messagePartsSelectSQL = dbx.SQL{
		SQLite:   `SELECT parts FROM fb_messages WHERE id=?`,
		MySQL:    `SELECT parts FROM fb_messages WHERE id=?`,
		Postgres: `SELECT parts FROM fb_messages WHERE id=$1`,
	}
	initialWindowUpdateSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET initial_window_id=? WHERE id=? AND agent_id=? AND initial_window_id=''`,
		MySQL:    `UPDATE fb_sessions SET initial_window_id=? WHERE id=? AND agent_id=? AND initial_window_id=''`,
		Postgres: `UPDATE fb_sessions SET initial_window_id=$1 WHERE id=$2 AND agent_id=$3 AND initial_window_id=''`,
	}
	initialWindowSelectSQL = dbx.SQL{
		SQLite:   `SELECT initial_window_id FROM fb_sessions WHERE id=?`,
		MySQL:    `SELECT initial_window_id FROM fb_sessions WHERE id=?`,
		Postgres: `SELECT initial_window_id FROM fb_sessions WHERE id=$1`,
	}
	stampRunTimingSQL = dbx.SQL{
		SQLite:   `UPDATE fb_runs SET started_at_ms=?, finished_at_ms=?, worked_ms=?, updated_at=? WHERE id=? AND finished_at_ms IS NULL`,
		MySQL:    `UPDATE fb_runs SET started_at_ms=?, finished_at_ms=?, worked_ms=?, updated_at=? WHERE id=? AND finished_at_ms IS NULL`,
		Postgres: `UPDATE fb_runs SET started_at_ms=$1, finished_at_ms=$2, worked_ms=$3, updated_at=$4 WHERE id=$5 AND finished_at_ms IS NULL`,
	}
	stampRunFirstTokenSQL = dbx.SQL{
		SQLite:   `UPDATE fb_runs SET first_token_ms=?, updated_at=? WHERE id=? AND first_token_ms IS NULL`,
		MySQL:    `UPDATE fb_runs SET first_token_ms=?, updated_at=? WHERE id=? AND first_token_ms IS NULL`,
		Postgres: `UPDATE fb_runs SET first_token_ms=$1, updated_at=$2 WHERE id=$3 AND first_token_ms IS NULL`,
	}
	bindMessageToRunSQL = dbx.SQL{
		SQLite:   `UPDATE fb_messages SET run_id=? WHERE id=? AND session_id=? AND run_id IS NULL`,
		MySQL:    `UPDATE fb_messages SET run_id=? WHERE id=? AND session_id=? AND run_id IS NULL`,
		Postgres: `UPDATE fb_messages SET run_id=$1 WHERE id=$2 AND session_id=$3 AND run_id IS NULL`,
	}
	// insertMessageSQL's PostgreSQL arm returns the new row's id: pgx's
	// database/sql result carries no LastInsertId.
	insertMessageSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_messages(session_id, run_id, role, visibility, content, parts, message_id, model, usage_json, tool_step_id, tool_meta_json, exec_started_at_ms, exec_finished_at_ms, exec_duration_ms, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		MySQL: `INSERT INTO fb_messages(session_id, run_id, role, visibility, content, parts, message_id, model, usage_json, tool_step_id, tool_meta_json, exec_started_at_ms, exec_finished_at_ms, exec_duration_ms, created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		Postgres: `INSERT INTO fb_messages(session_id, run_id, role, visibility, content, parts, message_id, model, usage_json, tool_step_id, tool_meta_json, exec_started_at_ms, exec_finished_at_ms, exec_duration_ms, created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`,
	}
	nameSessionFromTurnSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET title=?, updated_at=? WHERE id=? AND agent_id=? AND title=id`,
		MySQL:    `UPDATE fb_sessions SET title=?, updated_at=? WHERE id=? AND agent_id=? AND title=id`,
		Postgres: `UPDATE fb_sessions SET title=$1, updated_at=$2 WHERE id=$3 AND agent_id=$4 AND title=id`,
	}
	withdrawUserTurnSelectSQL = dbx.SQL{
		SQLite:   `SELECT content FROM fb_messages WHERE id=? AND session_id=? AND role='user'`,
		MySQL:    `SELECT content FROM fb_messages WHERE id=? AND session_id=? AND role='user'`,
		Postgres: `SELECT content FROM fb_messages WHERE id=$1 AND session_id=$2 AND role='user'`,
	}
	sessionTitleForReleaseSQL = dbx.SQL{
		SQLite:   `SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT title FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT title FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	firstVisibleUserContentSQL = dbx.SQL{
		SQLite: `SELECT content FROM fb_messages
		  WHERE session_id=? AND role='user' AND visibility=?
		  ORDER BY id LIMIT 1`,
		MySQL: `SELECT content FROM fb_messages
		  WHERE session_id=? AND role='user' AND visibility=?
		  ORDER BY id LIMIT 1`,
		Postgres: `SELECT content FROM fb_messages
		  WHERE session_id=$1 AND role='user' AND visibility=$2
		  ORDER BY id LIMIT 1`,
	}
	updateMessagePartsSQL = dbx.SQL{
		SQLite: `UPDATE fb_messages SET parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL: `UPDATE fb_messages SET parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `UPDATE fb_messages SET parts=$1
		WHERE id=$2 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$3)`,
	}
	// updateMessagePartsIfUnchangedSQL is the conditional form of
	// updateMessagePartsSQL: the row is written only while its parts still hold
	// the bytes the caller read, so a writer that committed in between keeps
	// its update. parts is NOT NULL DEFAULT '[]' in all three schemas, so the
	// old-value test needs no COALESCE.
	updateMessagePartsIfUnchangedSQL = dbx.SQL{
		SQLite: `UPDATE fb_messages SET parts=?
		WHERE id=? AND parts=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL: `UPDATE fb_messages SET parts=?
		WHERE id=? AND parts=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `UPDATE fb_messages SET parts=$1
		WHERE id=$2 AND parts=$3 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$4)`,
	}
	updateMessageContentAndPartsSQL = dbx.SQL{
		SQLite: `UPDATE fb_messages SET content=?, parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL: `UPDATE fb_messages SET content=?, parts=?
		WHERE id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `UPDATE fb_messages SET content=$1, parts=$2
		WHERE id=$3 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$4)`,
	}
	messageRowOwnerSelectSQL = dbx.SQL{
		SQLite:   `SELECT session_id FROM fb_messages WHERE id=?`,
		MySQL:    `SELECT session_id FROM fb_messages WHERE id=?`,
		Postgres: `SELECT session_id FROM fb_messages WHERE id=$1`,
	}
	setCompactBoundarySQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET compact_boundary_message_id=?, updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET compact_boundary_message_id=?, updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET compact_boundary_message_id=$1, updated_at=$2 WHERE id=$3 AND agent_id=$4`,
	}
	forkSessionSelectSQL = dbx.SQL{
		SQLite:   `SELECT compact_boundary_message_id, context_reset_message_id, initial_window_id, memory_mode, memory_source, cwd, git_branch, project_id FROM fb_sessions WHERE id=?`,
		MySQL:    `SELECT compact_boundary_message_id, context_reset_message_id, initial_window_id, memory_mode, memory_source, cwd, git_branch, project_id FROM fb_sessions WHERE id=?`,
		Postgres: `SELECT compact_boundary_message_id, context_reset_message_id, initial_window_id, memory_mode, memory_source, cwd, git_branch, project_id FROM fb_sessions WHERE id=$1`,
	}
	forkSessionUpdateSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET compact_boundary_message_id=?, context_reset_message_id=?, initial_window_id=?, memory_mode=?, memory_source=?, cwd=?, git_branch=?, project_id=NULLIF(?,''), updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET compact_boundary_message_id=?, context_reset_message_id=?, initial_window_id=?, memory_mode=?, memory_source=?, cwd=?, git_branch=?, project_id=NULLIF(?,''), updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET compact_boundary_message_id=$1, context_reset_message_id=$2, initial_window_id=$3, memory_mode=$4, memory_source=$5, cwd=$6, git_branch=$7, project_id=NULLIF($8,''), updated_at=$9 WHERE id=$10 AND agent_id=$11`,
	}
	// forkPromptStateSQL copies the source's frozen prompt rows. SQLite's
	// INSERT OR REPLACE and MySQL's ON DUPLICATE KEY UPDATE both replace a row
	// the target already holds; PostgreSQL says so with excluded.
	forkPromptStateSQL = dbx.SQL{
		SQLite:   `INSERT OR REPLACE INTO fb_session_prompt_state(session_id, key, value, updated_at) SELECT ?, key, value, updated_at FROM fb_session_prompt_state WHERE session_id=?`,
		MySQL:    `INSERT INTO fb_session_prompt_state(session_id, ` + "`key`" + `, value, updated_at) SELECT ?, ` + "`key`" + `, value, updated_at FROM fb_session_prompt_state WHERE session_id=? ON DUPLICATE KEY UPDATE ` + "`key`" + `=VALUES(` + "`key`" + `), value=VALUES(value), updated_at=VALUES(updated_at)`,
		Postgres: `INSERT INTO fb_session_prompt_state(session_id, key, value, updated_at) SELECT $1, key, value, updated_at FROM fb_session_prompt_state WHERE session_id=$2 ON CONFLICT (session_id, key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
	}
	// forkEventsSQL copies the source's event history, ignoring rows whose
	// (session_id, event_id) the target already holds.
	forkEventsSQL = dbx.SQL{
		SQLite:   `INSERT OR IGNORE INTO fb_session_events(session_id, event_id, run_id, event_type, payload_json, occurred_at_ms) SELECT ?, event_id, run_id, event_type, payload_json, occurred_at_ms FROM fb_session_events WHERE session_id=? ORDER BY sequence`,
		MySQL:    `INSERT INTO fb_session_events(session_id, event_id, run_id, event_type, payload_json, occurred_at_ms) SELECT ?, event_id, run_id, event_type, payload_json, occurred_at_ms FROM fb_session_events AS src WHERE src.session_id=? ORDER BY src.sequence ON DUPLICATE KEY UPDATE fb_session_events.sequence=fb_session_events.sequence`,
		Postgres: `INSERT INTO fb_session_events(session_id, event_id, run_id, event_type, payload_json, occurred_at_ms) SELECT $1, event_id, run_id, event_type, payload_json, occurred_at_ms FROM fb_session_events WHERE session_id=$2 ORDER BY sequence ON CONFLICT DO NOTHING`,
	}
	deleteSessionMessagesSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_messages WHERE session_id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		MySQL:    `DELETE FROM fb_messages WHERE session_id=? AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=?)`,
		Postgres: `DELETE FROM fb_messages WHERE session_id=$1 AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=$2)`,
	}
	deleteRunMessageRowSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_messages WHERE id=? AND session_id=? AND run_id=?`,
		MySQL:    `DELETE FROM fb_messages WHERE id=? AND session_id=? AND run_id=?`,
		Postgres: `DELETE FROM fb_messages WHERE id=$1 AND session_id=$2 AND run_id=$3`,
	}
	setContextResetSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET context_reset_message_id=NULLIF(?,0), updated_at=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET context_reset_message_id=NULLIF(?,0), updated_at=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET context_reset_message_id=NULLIF($1,0), updated_at=$2 WHERE id=$3 AND agent_id=$4`,
	}
	contextResetSelectSQL = dbx.SQL{
		SQLite:   `SELECT context_reset_message_id FROM fb_sessions WHERE id=?`,
		MySQL:    `SELECT context_reset_message_id FROM fb_sessions WHERE id=?`,
		Postgres: `SELECT context_reset_message_id FROM fb_sessions WHERE id=$1`,
	}
	compactBoundarySelectSQL = dbx.SQL{
		SQLite:   `SELECT compact_boundary_message_id FROM fb_sessions WHERE id=?`,
		MySQL:    `SELECT compact_boundary_message_id FROM fb_sessions WHERE id=?`,
		Postgres: `SELECT compact_boundary_message_id FROM fb_sessions WHERE id=$1`,
	}
	sessionPromptStateSelectSQL = dbx.SQL{
		SQLite:   `SELECT value FROM fb_session_prompt_state WHERE session_id=? AND key=?`,
		MySQL:    `SELECT value FROM fb_session_prompt_state WHERE session_id=? AND ` + "`key`" + `=?`,
		Postgres: `SELECT value FROM fb_session_prompt_state WHERE session_id=$1 AND key=$2`,
	}
	// sessionPromptStatePrefixSQL lists the prompt-state rows whose key starts
	// with a prefix (the memory instruction and its manifest rows are read as a
	// family, never one at a time). The prefix is a literal: LIKE wildcards in
	// it are escaped, and `_` — which the memory_instruction prefix itself
	// carries — must not become a wildcard.
	sessionPromptStatePrefixSQL = dbx.SQL{
		SQLite:   `SELECT key, value, updated_at FROM fb_session_prompt_state WHERE session_id=? AND key LIKE ? ESCAPE '\' ORDER BY key`,
		MySQL:    `SELECT key, value, updated_at FROM fb_session_prompt_state WHERE session_id=? AND ` + "`key`" + ` LIKE ? ESCAPE '\\' ORDER BY ` + "`key`",
		Postgres: `SELECT key, value, updated_at FROM fb_session_prompt_state WHERE session_id=$1 AND key LIKE $2 ESCAPE '\' ORDER BY key`,
	}
	childSessionsSelectSQL = dbx.SQL{
		SQLite:   `SELECT id, title FROM fb_sessions WHERE parent_session_id=? AND agent_id=? ORDER BY id LIMIT 500`,
		MySQL:    `SELECT id, title FROM fb_sessions WHERE parent_session_id=? AND agent_id=? ORDER BY id LIMIT 500`,
		Postgres: `SELECT id, title FROM fb_sessions WHERE parent_session_id=$1 AND agent_id=$2 ORDER BY id LIMIT 500`,
	}
	sessionWorkingDirSelectSQL = dbx.SQL{
		SQLite:   `SELECT cwd, title FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT cwd, title FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT cwd, title FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	freezeSessionPromptStateSQL = dbx.SQL{
		SQLite: `INSERT OR IGNORE INTO fb_session_prompt_state (session_id, key, value, updated_at)
		 SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)`,
		MySQL: `INSERT INTO fb_session_prompt_state (session_id, ` + "`key`" + `, value, updated_at)
		 SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		 ON DUPLICATE KEY UPDATE session_id=session_id`,
		Postgres: `INSERT INTO fb_session_prompt_state (session_id, key, value, updated_at)
		 SELECT $1, $2, $3, $4 WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=$5 AND agent_id=$6)
		 ON CONFLICT DO NOTHING`,
	}
	sessionModelSelectionSelectSQL = dbx.SQL{
		SQLite: `SELECT m.provider, m.model, m.effort, m.model_id
		FROM fb_session_model_state m
		JOIN fb_sessions s ON s.id=m.session_id AND s.agent_id=?
		WHERE m.session_id=?`,
		MySQL: `SELECT m.provider, m.model, m.effort, m.model_id
		FROM fb_session_model_state m
		JOIN fb_sessions s ON s.id=m.session_id AND s.agent_id=?
		WHERE m.session_id=?`,
		Postgres: `SELECT m.provider, m.model, m.effort, m.model_id
		FROM fb_session_model_state m
		JOIN fb_sessions s ON s.id=m.session_id AND s.agent_id=$1
		WHERE m.session_id=$2`,
	}
	mediaRefusalSelectSQL = dbx.SQL{
		SQLite: `SELECT r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=?
		WHERE r.session_id=? AND r.provider=? AND r.model=? AND r.media=?`,
		MySQL: `SELECT r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=?
		WHERE r.session_id=? AND r.provider=? AND r.model=? AND r.media=?`,
		Postgres: `SELECT r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=$1
		WHERE r.session_id=$2 AND r.provider=$3 AND r.model=$4 AND r.media=$5`,
	}
	mediaRefusalsSelectSQL = dbx.SQL{
		SQLite: `SELECT r.media, r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=?
		WHERE r.session_id=? AND r.provider=? AND r.model=?`,
		MySQL: `SELECT r.media, r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=?
		WHERE r.session_id=? AND r.provider=? AND r.model=?`,
		Postgres: `SELECT r.media, r.reason
		FROM fb_session_image_refusals r
		JOIN fb_sessions s ON s.id=r.session_id AND s.agent_id=$1
		WHERE r.session_id=$2 AND r.provider=$3 AND r.model=$4`,
	}
	sessionExistsForCopySQL = dbx.SQL{
		SQLite: `SELECT CASE WHEN EXISTS(
			SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?
		) THEN 1 ELSE 0 END`,
		MySQL: `SELECT CASE WHEN EXISTS(
			SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?
		) THEN 1 ELSE 0 END`,
		Postgres: `SELECT CASE WHEN EXISTS(
			SELECT 1 FROM fb_sessions WHERE id=$1 AND agent_id=$2
		) THEN 1 ELSE 0 END`,
	}
	latestSessionModelSelectionSQL = dbx.SQL{
		SQLite: `SELECT p.provider, p.model, p.effort, p.model_id
		FROM fb_session_model_state p JOIN fb_sessions s ON s.id = p.session_id
		WHERE s.agent_id = ? AND s.source IN (?, ?)
		ORDER BY p.updated_at DESC, p.session_id DESC LIMIT 1`,
		MySQL: `SELECT p.provider, p.model, p.effort, p.model_id
		FROM fb_session_model_state p JOIN fb_sessions s ON s.id = p.session_id
		WHERE s.agent_id = ? AND s.source IN (?, ?)
		ORDER BY p.updated_at DESC, p.session_id DESC LIMIT 1`,
		Postgres: `SELECT p.provider, p.model, p.effort, p.model_id
		FROM fb_session_model_state p JOIN fb_sessions s ON s.id = p.session_id
		WHERE s.agent_id = $1 AND s.source IN ($2, $3)
		ORDER BY p.updated_at DESC, p.session_id DESC LIMIT 1`,
	}
	sessionFactsForModelDefaultSQL = dbx.SQL{
		SQLite: `SELECT s.source,
			EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.role != 'user')
		FROM fb_sessions s WHERE s.id = ?`,
		MySQL: `SELECT s.source,
			EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.role != 'user')
		FROM fb_sessions s WHERE s.id = ?`,
		Postgres: `SELECT s.source,
			EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = s.id AND m.role != 'user')
		FROM fb_sessions s WHERE s.id = $1`,
	}
	sessionPermissionPresetSelectSQL = dbx.SQL{
		SQLite: `SELECT p.preset, p.source, p.updated_at
		FROM fb_session_permission_state p
		JOIN fb_sessions s ON s.id=p.session_id AND s.agent_id=?
		WHERE p.session_id=?`,
		MySQL: `SELECT p.preset, p.source, p.updated_at
		FROM fb_session_permission_state p
		JOIN fb_sessions s ON s.id=p.session_id AND s.agent_id=?
		WHERE p.session_id=?`,
		Postgres: `SELECT p.preset, p.source, p.updated_at
		FROM fb_session_permission_state p
		JOIN fb_sessions s ON s.id=p.session_id AND s.agent_id=$1
		WHERE p.session_id=$2`,
	}
	lastToolResultContentSQL = dbx.SQL{
		SQLite: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		MySQL: `SELECT content FROM fb_messages
		WHERE session_id=? AND role='tool'
		ORDER BY id DESC LIMIT 1`,
		Postgres: `SELECT content FROM fb_messages
		WHERE session_id=$1 AND role='tool'
		ORDER BY id DESC LIMIT 1`,
	}
	// recallMessagesSelectSQL is the narrowed transcript read the memory-recall
	// collector makes: only the rows that can carry recall evidence (an
	// assistant row's tool calls and memory citation, a tool row's result) and
	// only the four columns it reads. Every other role — the user's words, the
	// system prompt, a reasoning row — and every other column, including the
	// run join, is left in the database. The role filter is safe because
	// fb_messages.role is a CHECK-constrained vocabulary of lower-case words,
	// and it matches what the collector does with a row: the other roles
	// contribute nothing to it.
	recallMessagesSelectSQL = dbx.SQL{
		SQLite: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=? AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
		MySQL: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=? AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
		Postgres: `SELECT role, content, parts, created_at FROM fb_messages
		WHERE session_id=$1 AND visibility='visible' AND role IN ('assistant','tool')
		ORDER BY id`,
	}
)

// sessionModelStampFor is sessionModelStampSQL with the dialect's placeholder
// and its two-argument scalar max: SQLite spells that max(X,Y), the other two
// engines GREATEST. n is the ordinal of the stamp's parameter.
func sessionModelStampFor(d dbx.Dialect, n int) string {
	if d == dbx.SQLite {
		return sessionModelStampSQL
	}
	ph := dbx.Placeholder(d, n)
	if d == dbx.MySQL {
		// MySQL refuses to read the table it is updating in a subquery; the
		// derived table materialises the maximum first.
		return `GREATEST(` + ph + `, COALESCE((SELECT MAX(updated_at) FROM (SELECT updated_at FROM fb_session_model_state) AS fb_session_model_state_max), 0) + 1)`
	}
	return `GREATEST(` + ph + `, COALESCE((SELECT MAX(updated_at) FROM fb_session_model_state), 0) + 1)`
}

// saveSessionModelSelectionSQL is the upsert SaveSessionModelSelection runs,
// with the stamp expression's placeholder numbered as the statement's n-th.
func saveSessionModelSelectionSQL(d dbx.Dialect) string {
	switch d {
	case dbx.Postgres:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT $1, $2, $3, $4, $5, ` + sessionModelStampFor(dbx.Postgres, 6) + `
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=$7 AND agent_id=$8)
		ON CONFLICT(session_id) DO UPDATE SET
			provider=excluded.provider, model=excluded.model, effort=excluded.effort, model_id=excluded.model_id, updated_at=excluded.updated_at`
	case dbx.MySQL:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT ?, ?, ?, ?, ?, ` + sessionModelStampFor(dbx.MySQL, 6) + `
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON DUPLICATE KEY UPDATE
			provider=VALUES(provider), model=VALUES(model), effort=VALUES(effort), model_id=VALUES(model_id), updated_at=VALUES(updated_at)`
	default:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT ?, ?, ?, ?, ?, ` + sessionModelStampFor(dbx.SQLite, 6) + `
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON CONFLICT(session_id) DO UPDATE SET
			provider=excluded.provider, model=excluded.model, effort=excluded.effort, model_id=excluded.model_id, updated_at=excluded.updated_at`
	}
}

// copySessionModelSelectionSQL is the upsert CopySessionModelSelection runs.
func copySessionModelSelectionSQL(d dbx.Dialect) string {
	switch d {
	case dbx.Postgres:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT $1, src.provider, src.model, src.effort, src.model_id, ` + sessionModelStampFor(dbx.Postgres, 2) + `
		FROM fb_session_model_state src
		WHERE src.session_id=$3 AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=$4
		)
		ON CONFLICT(session_id) DO UPDATE SET
			provider=excluded.provider, model=excluded.model, effort=excluded.effort, model_id=excluded.model_id, updated_at=excluded.updated_at`
	case dbx.MySQL:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT ?, src.provider, src.model, src.effort, src.model_id, ` + sessionModelStampFor(dbx.MySQL, 2) + `
		FROM fb_session_model_state src
		WHERE src.session_id=? AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=?
		)
		ON DUPLICATE KEY UPDATE
			provider=VALUES(provider), model=VALUES(model), effort=VALUES(effort), model_id=VALUES(model_id), updated_at=VALUES(updated_at)`
	default:
		return `INSERT INTO fb_session_model_state(session_id, provider, model, effort, model_id, updated_at)
		SELECT ?, src.provider, src.model, src.effort, src.model_id, ` + sessionModelStampFor(dbx.SQLite, 2) + `
		FROM fb_session_model_state src
		WHERE src.session_id=? AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=?
		)
		ON CONFLICT(session_id) DO UPDATE SET
			provider=excluded.provider, model=excluded.model, effort=excluded.effort, model_id=excluded.model_id, updated_at=excluded.updated_at`
	}
}

// recordMediaRefusalSQL is the upsert RecordMediaRefusal runs. The media kind
// is part of the key: one model can refuse a PDF and still take pictures.
var recordMediaRefusalSQL = dbx.SQL{
	SQLite: `INSERT INTO fb_session_image_refusals(session_id, provider, model, media, reason, observed_at)
		SELECT ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON CONFLICT(session_id, provider, model, media) DO UPDATE SET
			reason=excluded.reason, observed_at=excluded.observed_at`,
	MySQL: `INSERT INTO fb_session_image_refusals(session_id, provider, model, media, reason, observed_at)
		SELECT ?, ?, ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON DUPLICATE KEY UPDATE
			reason=VALUES(reason), observed_at=VALUES(observed_at)`,
	Postgres: `INSERT INTO fb_session_image_refusals(session_id, provider, model, media, reason, observed_at)
		SELECT $1, $2, $3, $4, $5, $6
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=$7 AND agent_id=$8)
		ON CONFLICT(session_id, provider, model, media) DO UPDATE SET
			reason=excluded.reason, observed_at=excluded.observed_at`,
}

// saveSessionPermissionPresetSQL is the upsert SaveSessionPermissionPreset runs.
var saveSessionPermissionPresetSQL = dbx.SQL{
	SQLite: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON CONFLICT(session_id) DO UPDATE SET
			preset=excluded.preset, source=excluded.source, updated_at=excluded.updated_at`,
	MySQL: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT ?, ?, ?, ?
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=? AND agent_id=?)
		ON DUPLICATE KEY UPDATE
			preset=VALUES(preset), source=VALUES(source), updated_at=VALUES(updated_at)`,
	Postgres: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT $1, $2, $3, $4
		WHERE EXISTS (SELECT 1 FROM fb_sessions WHERE id=$5 AND agent_id=$6)
		ON CONFLICT(session_id) DO UPDATE SET
			preset=excluded.preset, source=excluded.source, updated_at=excluded.updated_at`,
}

// copySessionPermissionPresetSQL is the upsert CopySessionPermissionPreset runs.
var copySessionPermissionPresetSQL = dbx.SQL{
	SQLite: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT ?, src.preset, src.source, ?
		FROM fb_session_permission_state src
		WHERE src.session_id=? AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=?
		)
		ON CONFLICT(session_id) DO UPDATE SET
			preset=excluded.preset, source=excluded.source, updated_at=excluded.updated_at`,
	MySQL: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT ?, src.preset, src.source, ?
		FROM fb_session_permission_state src
		WHERE src.session_id=? AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=?
		)
		ON DUPLICATE KEY UPDATE
			preset=VALUES(preset), source=VALUES(source), updated_at=VALUES(updated_at)`,
	Postgres: `INSERT INTO fb_session_permission_state(session_id, preset, source, updated_at)
		SELECT $1, src.preset, src.source, $2
		FROM fb_session_permission_state src
		WHERE src.session_id=$3 AND EXISTS (
			SELECT 1 FROM fb_sessions s WHERE s.id=src.session_id AND s.agent_id=$4
		)
		ON CONFLICT(session_id) DO UPDATE SET
			preset=excluded.preset, source=excluded.source, updated_at=excluded.updated_at`,
}

// projectChannelSessionsSQL reads a project channel's stamped session ids. The
// LIKE is the channel prefix pattern; MySQL lowercases both sides and
// PostgreSQL writes ILIKE, matching SQLite's ASCII-case-insensitive LIKE.
var projectChannelSessionsSQL = dbx.SQL{
	SQLite: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
		 FROM fb_sessions
		 WHERE agent_id = ? AND project_id = ? AND id LIKE ?
		 ORDER BY updated_at DESC, id
		 LIMIT ?`,
	MySQL: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
		 FROM fb_sessions
		 WHERE agent_id = ? AND project_id = ? AND LOWER(id) LIKE LOWER(?)
		 ORDER BY updated_at DESC, id
		 LIMIT ?`,
	Postgres: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
		 FROM fb_sessions
		 WHERE agent_id = $1 AND project_id = $2 AND id ILIKE $3
		 ORDER BY updated_at DESC, id
		 LIMIT $4`,
}

// touchSessionModelSelectionSQL is the refresh TouchSessionModelSelection runs.
func touchSessionModelSelectionSQL(d dbx.Dialect) string {
	switch d {
	case dbx.Postgres:
		return `UPDATE fb_session_model_state SET updated_at = ` + sessionModelStampFor(dbx.Postgres, 1) + `
		WHERE session_id = $2
		  AND session_id IN (SELECT id FROM fb_sessions WHERE agent_id = $3 AND source IN ($4, $5))`
	case dbx.MySQL:
		return `UPDATE fb_session_model_state SET updated_at = ` + sessionModelStampFor(dbx.MySQL, 1) + `
		WHERE session_id = ?
		  AND session_id IN (SELECT id FROM fb_sessions WHERE agent_id = ? AND source IN (?, ?))`
	default:
		return `UPDATE fb_session_model_state SET updated_at = ` + sessionModelStampFor(dbx.SQLite, 1) + `
		WHERE session_id = ?
		  AND session_id IN (SELECT id FROM fb_sessions WHERE agent_id = ? AND source IN (?, ?))`
	}
}

// deleteSessionsSpillPathsSQL reads the spilled-output paths a session's tool
// rows point at. SQLite's json_valid has no PostgreSQL 14 built-in; the column
// holds what the append paths validated with encoding/json or the empty
// default, so NULLIF(…, ”) excludes the one value that is not JSON.
func deleteSessionsSpillPathsSQL(d dbx.Dialect, placeholders string) string {
	if d == dbx.Postgres {
		return `
SELECT DISTINCT m.tool_meta_json::jsonb->>'full_path'
FROM fb_messages m
JOIN fb_sessions s ON s.id = m.session_id AND s.agent_id = $1
WHERE m.session_id IN (` + placeholders + `)
  AND NULLIF(m.tool_meta_json, '') IS NOT NULL
  AND m.tool_meta_json::jsonb->>'full_path' IS NOT NULL
  AND TRIM(m.tool_meta_json::jsonb->>'full_path') <> ''`
	}
	if d == dbx.MySQL {
		return `
SELECT DISTINCT JSON_UNQUOTE(JSON_EXTRACT(m.tool_meta_json, '$.full_path'))
FROM fb_messages m
JOIN fb_sessions s ON s.id = m.session_id AND s.agent_id = ?
WHERE m.session_id IN (` + placeholders + `)
  AND JSON_VALID(m.tool_meta_json)
  AND JSON_EXTRACT(m.tool_meta_json, '$.full_path') IS NOT NULL
  AND TRIM(JSON_UNQUOTE(JSON_EXTRACT(m.tool_meta_json, '$.full_path'))) <> ''`
	}
	return `
SELECT DISTINCT json_extract(m.tool_meta_json, '$.full_path')
FROM fb_messages m
JOIN fb_sessions s ON s.id = m.session_id AND s.agent_id = ?
WHERE m.session_id IN (` + placeholders + `)
  AND json_valid(m.tool_meta_json)
  AND json_extract(m.tool_meta_json, '$.full_path') IS NOT NULL
  AND TRIM(json_extract(m.tool_meta_json, '$.full_path')) <> ''`
}

// escapeLikeArg makes a search term match literally. LIKE reads % as "any run
// of characters" and _ as "any one character" on every engine, so a search for
// "100%" or "under_score" has to escape them; the clause rendered by
// titleLikeFor names ! as the escape character, so ! itself is escaped too.
//
// The backslash is deliberately left alone: with the escape character named
// explicitly it is an ordinary character, and that is what makes a search for
// C:\Users match only the row that holds it — on MySQL and PostgreSQL a bare
// backslash would otherwise escape the character after it, and the same term
// would mean three different things on three engines.
func escapeLikeArg(s string) string {
	if !strings.ContainsAny(s, `%_!`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 4)
	for _, ch := range s {
		if ch == '%' || ch == '_' || ch == '!' {
			b.WriteByte('!')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

// titleLikeFor renders the drawer's title search on d: SQLite's LIKE is
// case-insensitive for ASCII, so MySQL lowercases both sides and PostgreSQL
// writes ILIKE. The argument is the same "%"+escapeLikeArg(q)+"%" on every
// engine, and the ESCAPE clause is written out rather than left to each
// engine's default: MySQL and PostgreSQL default to a backslash escape and
// SQLite has none, so only an explicit character makes one pattern mean one
// thing everywhere.
func titleLikeFor(d dbx.Dialect, column, placeholder string) string {
	switch d {
	case dbx.MySQL:
		return `LOWER(` + column + `) LIKE LOWER(` + placeholder + `) ESCAPE '!'`
	case dbx.Postgres:
		return column + ` ILIKE ` + placeholder + ` ESCAPE '!'`
	default:
		return column + ` LIKE ` + placeholder + ` ESCAPE '!'`
	}
}

type SessionStore struct {
	db           *sql.DB
	defaultsMu   sync.RWMutex
	memoryMode   string
	memorySource string
	cwd          string
	gitBranch    string
	projectID    string
	// approvalPreset is the global approval preset a session is born with
	// (plan 203 §2b). It is copied into the new session's own permission row
	// at creation and never read again for that session: afterwards the
	// session's picker owns the row, which is why changing this value reaches
	// only sessions created after it.
	approvalPreset string
	// birthPresets holds presets chosen for sessions that had no row yet,
	// keyed by session id, until ensureSession births them with it.
	birthPresetsMu sync.Mutex
	birthPresets   map[string]bornSessionPreset

	agentMu sync.RWMutex
	agentID string
}

var lastInsertID = func(res sql.Result) (int64, error) {
	return res.LastInsertId()
}

// New opens the session store on behalf of one primary agent. agentID is
// stamped on every session the store creates, which is what lets the memory
// pipeline tell whose conversations it may consolidate; it is a constructor
// argument rather than a setter so a surface cannot start recording sessions
// before it has resolved the tenant they belong to.
func NewSessionStore(db *sql.DB, agentID string) *SessionStore {
	if db == nil {
		return nil
	}
	return &SessionStore{db: db, agentID: strings.TrimSpace(agentID)}
}

// BindPrimaryAgent re-points the store at the tenant that is now active, so
// sessions opened after a primary-agent switch are recorded against it.
func (s *SessionStore) BindPrimaryAgent(agentID string) {
	if s == nil {
		return
	}
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	s.agentID = strings.TrimSpace(agentID)
}

// AgentID returns the primary agent new sessions are recorded against.
func (s *SessionStore) AgentID() string {
	if s == nil {
		return ""
	}
	s.agentMu.RLock()
	defer s.agentMu.RUnlock()
	return s.agentID
}

// sessionAgentIDSQL reads a session's owning primary agent without an agent_id
// filter: the caller uses it to learn which tenant owns the row before it can
// pick that tenant's store. It deliberately bypasses the ownership gate, so
// callers must establish authority themselves.
var sessionAgentIDSQL = dbx.SQL{
	SQLite:   `SELECT agent_id FROM fb_sessions WHERE id=?`,
	MySQL:    `SELECT agent_id FROM fb_sessions WHERE id=?`,
	Postgres: `SELECT agent_id FROM fb_sessions WHERE id=$1`,
}

// SessionAgentID returns the agent_id fb_sessions holds for sessionID. An
// empty string with a nil error means no row exists for that id. This read
// bypasses the store's tenant ownership gate by design; callers must
// establish why they are resolving another tenant's session.
func (s *SessionStore) SessionAgentID(ctx context.Context, sessionID string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", nil
	}
	var owner string
	err := s.db.QueryRowContext(ctx, sessionAgentIDSQL.For(dbx.DialectOf(s.db)), sessionID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(owner), nil
}

func (s *SessionStore) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// SessionBirth is what a session is born with and keeps: the directory it
// is about. The memory pipeline files the session's memories under that
// directory's project, so it is decided by whoever creates the session —
// a project's session is born in the project root — and never by a
// default some other request changed. A zero Cwd is the process's launch
// directory, the default every ordinary session is born in.
type SessionBirth struct {
	Cwd       string
	GitBranch string
	// ProjectID is the project the session is filed under; born with it,
	// never changed by later writes. A child session inherits its parent's
	// project instead of this value, and an empty id falls back to the
	// process default set by ConfigureProjectDefault.
	ProjectID string
	// Source is what the session is for (SessionSource*); born with it,
	// never changed by later writes.
	Source string
	// ParentSessionID is the conversation this session belongs to; born
	// with it, never changed by later writes.
	ParentSessionID string
}

// ConfigureMemoryDefaults stamps the process-wide values a session row is
// created with when its creator gave it no directory of its own.
//
// cwd is the session's project identity: the memory pipeline resolves a
// thread's project scope from it (memory.ProjectScopeForCwd), so it must be the
// directory the conversation is about. It is never the agent's workspace root:
// that is Forebrain Harness's own state directory, not a project, and filing a
// session under it writes every memory the session produces into a scope no
// session ever reads back.
//
// It is called once at process startup by the composition root and names the
// launch directory. A session that is about some other directory is born with
// that directory through EnsureAt, not by rewriting this default; a caller
// that merely reacts to a configuration change uses SetMemoryMode instead.
func (s *SessionStore) ConfigureMemoryDefaults(memoryMode, memorySource, cwd, gitBranch string) {
	if s == nil {
		return
	}
	s.defaultsMu.Lock()
	defer s.defaultsMu.Unlock()
	s.memoryMode = strings.TrimSpace(memoryMode)
	s.memorySource = strings.TrimSpace(memorySource)
	s.cwd = strings.TrimSpace(cwd)
	s.gitBranch = strings.TrimSpace(gitBranch)
}

// SetMemoryMode updates only the memory mode new session rows are stamped with.
//
// A configuration reload can turn memory on or off, but it cannot move the
// session to another project. Re-supplying the identity fields on a reload is
// what let a reload site pass a value it did not own, so the mode is the only
// thing this exposes.
func (s *SessionStore) SetMemoryMode(memoryMode string) {
	if s == nil {
		return
	}
	s.defaultsMu.Lock()
	defer s.defaultsMu.Unlock()
	s.memoryMode = strings.TrimSpace(memoryMode)
}

// SetApprovalPresetDefault names the global approval preset (plan 203) that a
// session created from now on is born with. An empty value is the
// workspace-write default, which is what an install whose configuration has not
// filled the setting in yet means.
//
// It shares the defaults lock with the other birth defaults and, like
// SetMemoryMode, is safe to call from a configuration reload: the copy into a
// session's row happens once, at creation, so a reload reaches only the
// sessions born after it and never rewrites a choice a picker already made.
func (s *SessionStore) SetApprovalPresetDefault(preset string) {
	if s == nil {
		return
	}
	preset = strings.TrimSpace(preset)
	if preset == "" {
		preset = SessionPresetWorkspaceWrite
	}
	s.defaultsMu.Lock()
	defer s.defaultsMu.Unlock()
	s.approvalPreset = preset
}

// ConfigureProjectDefault names the project a session is filed under when its
// creator gave it none of its own. It is the project twin of
// ConfigureMemoryDefaults and shares its lock: the interactive surface
// registers its launch directory as a project and points here, so every
// conversation it starts is bound to that project at birth. An empty id
// clears the default (a session is then born with no project, or with its
// parent's).
func (s *SessionStore) ConfigureProjectDefault(projectID string) {
	if s == nil {
		return
	}
	s.defaultsMu.Lock()
	defer s.defaultsMu.Unlock()
	s.projectID = strings.TrimSpace(projectID)
}

func (s *SessionStore) Ensure(ctx context.Context, id string, title string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	return s.ensureSessionLocked(ctx, id, title, SessionBirth{})
}

// EnsureAt opens a session born with the identity its creator chose: the row's
// cwd and git_branch come from birth and are written only at creation, exactly
// as in Ensure.
func (s *SessionStore) EnsureAt(ctx context.Context, id, title string, birth SessionBirth) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	return s.ensureSessionLocked(ctx, id, title, birth)
}

// ensureSessionLocked writes the session row and the approval posture it is
// born with in the one transaction that holds the write lock: the upsert is a
// write, and on PostgreSQL a standalone one takes no lock — two creations
// could then interleave with the appends that run after them.
func (s *SessionStore) ensureSessionLocked(ctx context.Context, id string, title string, birth SessionBirth) error {
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.ensureSession(ctx, tx, id, title, birth); err != nil {
		return err
	}
	return tx.Commit()
}

// SetSessionSource marks what a session is for. The value set is a gateway
// whitelist decision; the store only writes it for a session this agent owns.
func (s *SessionStore) SetSessionSource(ctx context.Context, sessionID, source string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("session id required")
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return err
	}
	res, err := dbx.Exec(ctx, s.db, setSessionSourceSQL.For(dbx.DialectOf(s.db)),
		strings.TrimSpace(source), sessionID, s.AgentID())
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return fmt.Errorf("%w: %s", ErrSessionNotOwned, sessionID)
	}
	return nil
}

// ensureSession is the one session upsert: it creates the row (owner recorded
// at birth) or, on conflict, updates updated_at for this owner only. Sharing
// it is what lets every append path run it inside its own transaction.
func (s *SessionStore) ensureSession(ctx context.Context, q dbtx, id string, title string, birth SessionBirth) error {
	now := time.Now().Unix()
	// The defaults are read as one snapshot under the lock: an HTTP request
	// creating a project session races a configuration reload, so neither
	// read may see a half-updated set.
	s.defaultsMu.RLock()
	mode := strings.TrimSpace(s.memoryMode)
	source := strings.TrimSpace(s.memorySource)
	cwd := strings.TrimSpace(s.cwd)
	branch := strings.TrimSpace(s.gitBranch)
	defaultProject := strings.TrimSpace(s.projectID)
	bornPreset := strings.TrimSpace(s.approvalPreset)
	s.defaultsMu.RUnlock()
	if mode == "" {
		mode = "disabled"
	}
	if bornPreset == "" {
		bornPreset = SessionPresetWorkspaceWrite
	}
	// Cwd and GitBranch are a pair. A session born with a directory carries
	// that directory's branch too; a session born without one takes both
	// process defaults — never the given directory with another request's
	// branch, nor the reverse.
	birthCwd := strings.TrimSpace(birth.Cwd)
	if birthCwd != "" {
		cwd = birthCwd
		branch = strings.TrimSpace(birth.GitBranch)
	}
	parentID := strings.TrimSpace(birth.ParentSessionID)
	// A child born with no directory of its own falls back to its parent's
	// directory, but only when the parent is a project's conversation: the
	// parent's directory is where that project ran. A child born with its own
	// directory keeps it, so the parent lookup is disabled by a blank id.
	cwdParent := parentID
	if birthCwd != "" {
		cwdParent = ""
	}
	// The project a session is born under never changes. A child inherits its
	// parent's project; otherwise the creator's birth project; otherwise the
	// process default; otherwise none (NULL).
	birthProject := strings.TrimSpace(birth.ProjectID)
	// agent_id is written when the row is created and never afterwards: a
	// session's owning primary agent is fixed at birth. The conflict clause
	// updates only rows this agent owns, so touching another agent's
	// conversation fails here instead of quietly writing into it — every append
	// path runs this first, which is what keeps writes inside the boundary.
	// Source is the same kind of fact, so it too is written at birth only.
	// ParentSessionID is as well: the conversation a session belongs to is
	// whoever created it, never a later writer. ProjectType is too: a session
	// freezes its project's type at birth (the parent's frozen type when the
	// parent belongs to a project, else the birth project's), so a later type
	// edit only reaches sessions born after it. A batch session is born with
	// memory disabled: it never generates memories (owner 2026-10-26).
	res, err := q.ExecContext(ctx, ensureSessionUpsertSQL.For(dbx.DialectOf(q)),
		id, dbx.ValidText(title), now, now,
		parentID, birthProject, defaultProject, mode, source,
		cwdParent, cwd,
		branch, s.AgentID(), strings.TrimSpace(birth.Source), parentID,
		parentID, birthProject, defaultProject,
		parentID, birthProject, defaultProject)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// MySQL reports 0 both when another primary agent owns the row and
		// when the row was already current; the owner is fixed at birth, so a
		// read settles which. SQLite and PostgreSQL answer from the statement
		// itself, and the read reaches the same verdict.
		var owner string
		err := q.QueryRowContext(ctx, sessionOwnerSelectSQL.For(dbx.DialectOf(q)), id).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrSessionNotOwned, id)
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(owner) != s.AgentID() {
			return fmt.Errorf("%w: %s", ErrSessionNotOwned, id)
		}
	}
	// The session is born with the global approval preset (plan 203 §2b): the
	// setting is the default a new session starts from, and it is copied into
	// the session's own row here — in this same handle, so a session never
	// exists for a moment without the posture it will run under. Two guards
	// make the copy safe to run on every append: a batch task runs in its own
	// fixed posture and gets no row at all, and an existing row (a picker's
	// choice, a --yolo one, an inferred one) is never overwritten. The SELECT
	// ends with a WHERE clause so SQLite binds ON CONFLICT to the insert.
	// A preset chosen before the session existed is the one it is born with:
	// the choice was made for this conversation, the default was not.
	bornSource := SessionPresetSourceDefault
	held, holding := s.takeBirthPreset(id)
	if holding {
		bornPreset, bornSource = held.preset, held.source
	}
	nowMillis := time.Now().UnixMilli()
	if _, err := q.ExecContext(ctx, ensureSessionPresetSQL.For(dbx.DialectOf(q)),
		bornPreset, bornSource, nowMillis, id, s.AgentID(), id,
	); err != nil {
		if holding {
			s.holdBirthPreset(id, held)
		}
		return fmt.Errorf("seed session approval preset: %w", err)
	}
	return nil
}

// ErrSessionNotOwned reports an attempt to reach a conversation that belongs to
// another primary agent.
var ErrSessionNotOwned = errors.New("session belongs to another primary agent")

// requireOwned is the gate every by-id read and write passes through. A primary
// agent is a tenant, so its conversations are tenant data: listing hides other
// agents' sessions, and this stops an id learned some other way — resumed from
// a command, posted by a client — from reaching one.
//
// An id with no session row is allowed: there is no conversation to protect yet,
// and callers read empty history or create the session under their own name.
func (s *SessionStore) requireOwned(ctx context.Context, q dbtx, sessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	var owner string
	err := q.QueryRowContext(ctx, sessionOwnerSelectSQL.For(dbx.DialectOf(q)), sessionID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(owner) != s.AgentID() {
		return fmt.Errorf("%w: %s", ErrSessionNotOwned, sessionID)
	}
	return nil
}

func (s *SessionStore) HasSession(ctx context.Context, id string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false, nil
	}
	// Only this agent's conversations exist as far as callers are concerned:
	// answering "yes" for another agent's session is what lets a resume reach it.
	var exists int
	err := s.db.QueryRowContext(ctx, sessionExistsSQL.For(dbx.DialectOf(s.db)),
		id, s.AgentID()).Scan(&exists)
	if err != nil {
		return false, err
	}
	return exists == 1, nil
}

// sessionLastActiveChunk caps one query's IN list. SQLite's default bound
// parameter limit is 999; staying well under it keeps one caller's id list
// working regardless of how the install tuned the driver.
const sessionLastActiveChunk = 400

// LastActiveByIDs returns the last-updated timestamp of each id that has a
// session row, keyed by id. Ids with no row are absent from the map: to the
// caller an absent conversation and a never-created one read the same, and
// which of the two it is the database cannot say either.
//
// The query is by exact id in bounded chunks — never a scan of the session
// table — so a pool asking about the conversations it holds costs work
// proportional to what it holds, not to how many sessions exist.
func (s *SessionStore) LastActiveByIDs(ctx context.Context, ids []string) (map[string]int64, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			cleaned = append(cleaned, id)
		}
	}
	out := make(map[string]int64, len(cleaned))
	d := dbx.DialectOf(s.db)
	for start := 0; start < len(cleaned); start += sessionLastActiveChunk {
		end := start + sessionLastActiveChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		chunk := cleaned[start:end]
		placeholders := dbx.Placeholders(d, 1, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, s.AgentID())
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, updated_at FROM fb_sessions WHERE id IN (`+placeholders+`) AND agent_id=`+dbx.Placeholder(d, len(chunk)+1), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var updatedAt int64
			if err := rows.Scan(&id, &updatedAt); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[id] = updatedAt
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// SessionLeftovers is what deleting sessions leaves outside the database:
// the uploaded files' stored bytes and the spilled tool outputs their
// transcripts point at. The caller removes them once the rows are gone.
// Survived lists the sessions the delete left in place because a live
// primary run still holds them; the caller leaves those entirely alone and
// a later pass settles them.
type SessionLeftovers struct {
	Files      []File
	SpillPaths []string
	Survived   []string
}

// DeleteSessions deletes this agent's sessions with the given ids and every
// row that hangs off them (the foreign keys cascade), in one transaction,
// and returns what they leave on disk. A session another agent owns is not
// touched, and one a live primary run still holds is not touched either:
// the sweep that read it as expired may have raced a conversation coming
// back to life, so the delete re-checks liveness inside the transaction and
// reports what it spared in Survived. A conversation forked from one of
// them keeps its own life: its parent link is cleared, not followed.
func (s *SessionStore) DeleteSessions(ctx context.Context, ids []string) (SessionLeftovers, error) {
	if s == nil || s.db == nil {
		return SessionLeftovers{}, fmt.Errorf("session store unavailable")
	}
	cleaned := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			cleaned = append(cleaned, id)
		}
	}
	if len(cleaned) == 0 {
		return SessionLeftovers{}, nil
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return SessionLeftovers{}, err
	}
	defer func() { _ = tx.Rollback() }()
	out := SessionLeftovers{}
	agentID := s.AgentID()
	// One clock for the whole transaction: the liveness the spare reads and
	// the liveness the delete vetoes are the same facts, so what was spared
	// here cannot be deleted three statements later.
	liveArgs := liveRunArgs(time.Now())
	for start := 0; start < len(cleaned); start += sessionLastActiveChunk {
		end := start + sessionLastActiveChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		chunk := cleaned[start:end]
		survivors, err := deleteSessionsSurvivors(ctx, tx, chunk, agentID, liveArgs)
		if err != nil {
			return SessionLeftovers{}, err
		}
		if len(survivors) > 0 {
			out.Survived = append(out.Survived, survivors...)
			if len(survivors) == len(chunk) {
				continue
			}
			surviving := make(map[string]bool, len(survivors))
			for _, id := range survivors {
				surviving[id] = true
			}
			deletable := make([]string, 0, len(chunk)-len(survivors))
			for _, id := range chunk {
				if !surviving[id] {
					deletable = append(deletable, id)
				}
			}
			chunk = deletable
		}
		placeholders := dbx.Placeholders(tx.Dialect(), 2, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		args = append(args, agentID)
		for _, id := range chunk {
			args = append(args, id)
		}
		files, err := deleteSessionsFiles(ctx, tx, placeholders, args)
		if err != nil {
			return SessionLeftovers{}, err
		}
		out.Files = append(out.Files, files...)
		paths, err := deleteSessionsSpillPaths(ctx, tx, placeholders, args)
		if err != nil {
			return SessionLeftovers{}, err
		}
		out.SpillPaths = append(out.SpillPaths, paths...)
		deleteArgs := make([]any, 0, len(args)+len(liveArgs))
		deleteArgs = append(deleteArgs, args...)
		deleteArgs = append(deleteArgs, liveArgs...)
		deleteStmt := `DELETE FROM fb_sessions WHERE agent_id = ` + dbx.Placeholder(tx.Dialect(), 1) + ` AND id IN (` + placeholders + `)
  AND NOT EXISTS (
    SELECT 1 FROM fb_runs rr
    WHERE rr.session_id = fb_sessions.id AND rr.parent_run_id IS NULL
      AND ` + livePrimaryRunConditionFor(tx.Dialect(), "rr", len(args)+1) + `)`
		if _, err := tx.ExecContext(ctx, deleteStmt, deleteArgs...); err != nil {
			return SessionLeftovers{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return SessionLeftovers{}, err
	}
	return out, nil
}

// deleteSessionsSurvivors returns which of the agent's sessions in ids a
// live primary run still holds. DeleteSessions asks it inside the delete's
// own transaction and with the delete's own clock, so the two never disagree.
func deleteSessionsSurvivors(ctx context.Context, q dbtx, ids []string, agentID string, liveArgs []any) ([]string, error) {
	d := dbx.DialectOf(q)
	placeholders := dbx.Placeholders(d, 2, len(ids))
	args := make([]any, 0, len(ids)+1+len(liveArgs))
	args = append(args, agentID)
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, liveArgs...)
	query := `
SELECT id FROM fb_sessions
WHERE agent_id = ` + dbx.Placeholder(d, 1) + ` AND id IN (` + placeholders + `)
  AND EXISTS (
    SELECT 1 FROM fb_runs rr
    WHERE rr.session_id = fb_sessions.id AND rr.parent_run_id IS NULL
      AND ` + livePrimaryRunConditionFor(d, "rr", len(args)-len(liveArgs)+1) + `)`
	rows, err := q.QueryContext(ctx, query, args...)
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

func deleteSessionsFiles(ctx context.Context, q dbtx, placeholders string, args []any) ([]File, error) {
	query := `
SELECT f.id, f.session_id, f.original_name, f.media_type, f.size_bytes, f.sha256,
       f.storage_backend, f.storage_bucket, f.storage_key,
       f.parse_status, f.parsed_text_path, f.parse_error, f.created_at, f.updated_at
FROM fb_files f
JOIN fb_sessions s ON s.id = f.session_id AND s.agent_id = ` + dbx.Placeholder(dbx.DialectOf(q), 1) + `
WHERE f.session_id IN (` + placeholders + `)`
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ID, &f.SessionID, &f.OriginalName, &f.MediaType, &f.SizeBytes, &f.SHA256,
			&f.StorageBackend, &f.StorageBucket, &f.StorageKey,
			&f.ParseStatus, &f.ParsedTextPath, &f.ParseError, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// deleteSessionsSpillPaths reads the paths a session's transcripts point at
// for spilled tool output: the governor records where it stored the full bytes
// in the tool row's metadata, so the files can be found again from the
// database alone once the rows are about to go.
func deleteSessionsSpillPaths(ctx context.Context, q dbtx, placeholders string, args []any) ([]string, error) {
	rows, err := q.QueryContext(ctx, deleteSessionsSpillPathsSQL(dbx.DialectOf(q), placeholders), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *SessionStore) SetTitle(ctx context.Context, id string, title string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	title = dbx.ValidText(strings.TrimSpace(title))
	if title == "" {
		title = id
	}
	now := time.Now().Unix()
	if err := s.Ensure(ctx, id, title); err != nil {
		return err
	}
	_, err := dbx.Exec(ctx, s.db, setSessionTitleSQL.For(dbx.DialectOf(s.db)), title, now, id, s.AgentID())
	return err
}

// SessionTitle returns the session's own title, "" when it has none. A
// session that was never named stores its id as its title; that is not a
// name, so it reads as none.
func (s *SessionStore) SessionTitle(ctx context.Context, id string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return "", nil
	}
	var title string
	err := s.db.QueryRowContext(ctx, sessionTitleSelectSQL.For(dbx.DialectOf(s.db)), id, s.AgentID()).Scan(&title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if title = strings.TrimSpace(title); title == id {
		return "", nil
	}
	return title, nil
}

// sessionTitlesChunk caps one query's IN list, for the reason
// sessionLastActiveChunk gives: SQLite's default bound parameter limit is 999,
// and staying well under it keeps one caller's id list working regardless of how
// the install tuned the driver.
const sessionTitlesChunk = 400

// SessionTitles is SessionTitle for a list: the same agent boundary, the same
// reading of a session that was never named (it stores its id as its title,
// which is not a name), and the same answer for an id with no row.
//
// What differs is the shape of the answer, and it differs the way
// LastActiveByIDs's does: a session with no title is absent from the map rather
// than present with an empty one. Callers index the map, so both read as no
// title, and one JSON field with omitempty on it cannot tell them apart.
//
// The query is by exact id in bounded chunks — never a scan of the session
// table — so naming a page of log records costs one round trip per chunk
// instead of one per record. On SQLite that is a hundred indexed lookups
// becoming one; on a server engine it is a hundred network round trips becoming
// one, which is the case this exists for.
//
// Ids are deduplicated here rather than left to the caller: a page of records
// mentions a handful of conversations many times each, and a repeated id in the
// IN list is a bound parameter spent on nothing.
func (s *SessionStore) SessionTitles(ctx context.Context, ids []string) (map[string]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	cleaned := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if _, repeat := seen[id]; repeat {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, id)
	}
	out := make(map[string]string, len(cleaned))
	d := dbx.DialectOf(s.db)
	for start := 0; start < len(cleaned); start += sessionTitlesChunk {
		end := start + sessionTitlesChunk
		if end > len(cleaned) {
			end = len(cleaned)
		}
		chunk := cleaned[start:end]
		placeholders := dbx.Placeholders(d, 1, len(chunk))
		args := make([]any, 0, len(chunk)+1)
		for _, id := range chunk {
			args = append(args, id)
		}
		args = append(args, s.AgentID())
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, title FROM fb_sessions WHERE id IN (`+placeholders+`) AND agent_id=`+dbx.Placeholder(d, len(chunk)+1), args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, title string
			if err := rows.Scan(&id, &title); err != nil {
				_ = rows.Close()
				return nil, err
			}
			// The two ways SessionTitle answers "": a row that stores the id as
			// its title, and one whose title is only whitespace.
			if title = strings.TrimSpace(title); title == "" || title == id {
				continue
			}
			out[id] = title
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

func (s *SessionStore) SetParentSessionID(ctx context.Context, id string, parentSessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	parentSessionID = strings.TrimSpace(parentSessionID)
	now := time.Now().Unix()
	if err := s.Ensure(ctx, id, id); err != nil {
		return err
	}
	_, err := dbx.Exec(ctx, s.db, setParentSessionIDSQL.For(dbx.DialectOf(s.db)), parentSessionID, now, id, s.AgentID())
	return err
}

type Message struct {
	RowID            int64
	RunID            string
	Role             string
	Content          string
	MessageID        string
	PartsJSON        string
	Model            string
	UsageJSON        string
	ToolStepID       string
	ToolMetaJSON     string
	ExecStartedAtMs  int64
	ExecFinishedAtMs int64
	ExecDurationMs   int64
	// Run-level timing, read from fb_runs through the run_id this row carries:
	// the window and worked time of the run that produced the row, shared by
	// every row of that run.
	RunStartedAtMs  int64
	RunFinishedAtMs int64
	RunWorkedMs     int64
	// How long the run waited for its first output; 0 when the run never
	// measured it (pre-first_token rows) or never produced output.
	RunFirstTokenMs int64
	CreatedAt       int64
}

type MessageHit struct {
	MessageID int64   `json:"message_id"`
	SessionID string  `json:"session_id"`
	Role      string  `json:"role"`
	Content   string  `json:"content"`
	CreatedAt int64   `json:"created_at"`
	Score     float64 `json:"score,omitempty"`
}

// What a session is for, stored in fb_sessions.source. It is a different
// fact from memory.SessionSource* (which surface wrote the session, in
// fb_sessions.memory_source).
const (
	SessionSourceConversation = ""         // an ordinary conversation
	SessionSourceWorkshop     = "workshop" // a skill-workshop task
	SessionSourceCron         = "cron"     // one fire of a scheduled task
	// SessionSourceSubagent is the private conversation of one subagent;
	// reached only through that subagent's view, never listed.
	SessionSourceSubagent = "subagent"
)

type SessionSummary struct {
	ID        string
	Title     string
	UpdatedAt int64
	ProjectID string
	// Source is what the session is for: SessionSourceConversation,
	// SessionSourceWorkshop, or SessionSourceCron. The chat drawer filters
	// on it.
	Source string
}

// ListChildSessions returns this agent's sessions whose parent_session_id is
// parentSessionID, oldest first — the session-tree walk the memory-recall
// collector descends. Every child counts whatever its source: the tree is
// defined by the parent link alone.
func (s *SessionStore) ListChildSessions(ctx context.Context, parentSessionID string) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	parentSessionID = strings.TrimSpace(parentSessionID)
	if parentSessionID == "" {
		return []SessionSummary{}, nil
	}
	rows, err := s.db.QueryContext(ctx, childSessionsSelectSQL.For(dbx.DialectOf(s.db)),
		parentSessionID, s.AgentID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, 8)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SessionWorkingDir returns the working directory and title a session was
// born with (state.SessionBirth's cwd): the persisted base relative shell
// output is resolved against, and the name a surface may show. ok=false for
// an id this agent does not own.
func (s *SessionStore) SessionWorkingDir(ctx context.Context, sessionID string) (cwd string, title string, ok bool, err error) {
	if s == nil || s.db == nil {
		return "", "", false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", "", false, nil
	}
	err = s.db.QueryRowContext(ctx, sessionWorkingDirSelectSQL.For(dbx.DialectOf(s.db)),
		sessionID, s.AgentID()).Scan(&cwd, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return cwd, title, true, nil
}

func (s *SessionStore) ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	parentSessionID = strings.TrimSpace(parentSessionID)
	if parentSessionID == "" {
		return []SessionSummary{}, nil
	}
	if limit <= 0 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, childSessionsRecentSQL.For(dbx.DialectOf(s.db)),
		parentSessionID, s.AgentID(), SessionSourceSubagent, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// conversationHoldsAMessage is the condition every conversation list carries:
// a session is a conversation once it holds a message. A row exists as soon as
// a surface needs the session's identity — /new, /model, /migrate, the web's
// create endpoint all ensure it before the conversation has said anything — so
// listing rows would offer a person conversations with nothing to resume.
//
// Any message row counts, whatever its visibility: a conversation the user
// rewound to before its first message still holds its rows, and its own view is
// the only place the rewind can be undone.
const conversationHoldsAMessage = `EXISTS (SELECT 1 FROM fb_messages m WHERE m.session_id = fb_sessions.id)`

// ListSessionsRecent is what a person may want back, newest first: every
// purpose but a scheduled task's fire, which is reached from its task's run
// record instead (decision D3). A session with no message is not a
// conversation and is never listed: see conversationHoldsAMessage.
func (s *SessionStore) ListSessionsRecent(ctx context.Context, limit int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	// project_id rides along so a surface can tell a project's sessions from
	// the agent's own conversations without a second lookup per row.
	rows, err := s.db.QueryContext(ctx, listSessionsRecentSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), SessionSourceCron, SessionSourceSubagent, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionSummary
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source, &r.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListSessionsOfSource returns the agent's own sessions — not bound to a
// project — that are for one purpose, newest first. The filter is in the
// query, so sessions of another purpose never take a row of the limit. A
// session with no message is not a conversation and is never listed: see
// conversationHoldsAMessage. The conversation drawer reads
// ListConversationsPage instead: since plan 029 every ordinary conversation
// is born bound to a project, so this list's project-less ordinary half can
// only hold legacy rows. What it still serves is the workshop list — the
// primary agent's own skill-workshop tasks.
func (s *SessionStore) ListSessionsOfSource(ctx context.Context, source string, limit int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	source = strings.TrimSpace(source)
	if limit <= 0 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, listSessionsOfSourceSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), source, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// conversationsMaxPageSize is the page ceiling the conversation drawer asks
// for, the same magnitude as the gateway list contract's own maximum. The
// drawer's "load more" walks the list a page at a time, so no request may
// ask for the whole history.
const conversationsMaxPageSize = 100

// conversationsWhere is the predicate the conversation drawer's list
// carries: this agent's conversations and skill-workshop tasks — every
// ordinary one bound to a project, because since plan 029 a project is where
// an ordinary conversation is born, and one without a project is legacy data
// the drawer leaves out — that hold a message (see
// conversationHoldsAMessage), optionally narrowed to the ones whose title
// matches the drawer's search box and to one project. A scheduled task's fire is reached from
// its task's run record and a subagent's conversation from its own view, so
// neither is listed. Neither is a batch project's execution: each one is an
// execution of a task, reached from that project's task page and its execution
// history, so the drawer leaves them out even when it asks for one project's
// rows (plan 153).
func (s *SessionStore) conversationsWhere(d dbx.Dialect, q, projectID string) (string, []any) {
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	where := `agent_id = ` + next() + ` AND source IN (` + next() + `, ` + next() + `) AND (project_id IS NOT NULL OR source = ` + next() + `) AND ` + conversationHoldsAMessage + ` AND project_type <> 'batch'`
	args := []any{s.AgentID(), SessionSourceConversation, SessionSourceWorkshop, SessionSourceWorkshop}
	if projectID = strings.TrimSpace(projectID); projectID != "" {
		where += ` AND project_id = ` + next()
		args = append(args, projectID)
	}
	if q = strings.TrimSpace(q); q != "" {
		where += ` AND ` + titleLikeFor(d, "title", next())
		args = append(args, "%"+escapeLikeArg(q)+"%")
	}
	return where, args
}

// ListConversationsPage returns one page of the conversation drawer's list
// and how many rows the same search matches, so a page and its "load more"
// come from one round trip. The rows are what conversationsWhere selects,
// newest first with id as a deterministic tie-breaker so equal updated_at
// values cannot shuffle rows between pages. An offset past the end reads the
// last page rather than an empty one — the paging contract every list
// endpoint follows. The near-twin without the legacy exclusion is
// ListResumeSessionsPage, the terminal /resume picker's list; whether the
// terminal should drop the legacy rows too is undecided, so the two methods
// stay separate — that one also lists the batch executions the drawer must
// not show. A non-empty projectID narrows the list to that project's
// conversations, the drawer's project filter.
func (s *SessionStore) ListConversationsPage(ctx context.Context, q, projectID string, limit, offset int) ([]SessionSummary, int, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	if limit <= 0 {
		limit = conversationsMaxPageSize
	}
	if limit > conversationsMaxPageSize {
		limit = conversationsMaxPageSize
	}
	if offset < 0 {
		offset = 0
	}
	d := dbx.DialectOf(s.db)
	where, args := s.conversationsWhere(d, q, projectID)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	// An offset past the end reads the last page rather than an empty one: a
	// delete that empties the last page lands on the page before it.
	if offset >= total {
		offset = max(total-1, 0) / limit * limit
	}
	query := `SELECT id, title, updated_at, source, COALESCE(project_id, '')
	 FROM fb_sessions
	 WHERE ` + where + `
	 ORDER BY updated_at DESC, id ASC
	 LIMIT ` + dbx.Placeholder(d, len(args)+1) + ` OFFSET ` + dbx.Placeholder(d, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source, &r.ProjectID); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// ListSessionsForProject returns one page of the conversations bound to one
// project, newest first. Paged for the same reason every session list is: a
// long history must not be loaded whole. Only conversations are listed: a
// project's scheduled-task fires are reached from the project's
// scheduled-tasks tab, and a session with no message is not a conversation
// (see conversationHoldsAMessage).
func (s *SessionStore) ListSessionsForProject(ctx context.Context, projectID string, limit, offset int) ([]SessionSummary, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return []SessionSummary{}, nil
	}
	if limit <= 0 {
		limit = 50
	}
	return s.ListResumeSessionsPage(ctx, ResumeSessionsQuery{ProjectID: projectID}, limit, offset)
}

// ProjectChannelSessions returns a project's conversations that a project
// channel opened, newest first. WrapProjectChannelSession stamps
// <channel prefix>-<hex project id>-<peer id> onto the peer's own session id,
// so the project's own stamp finds them all without knowing which channel
// wrote each one; the caller splits the id back apart with
// UnwrapProjectChannelSession.
func (s *SessionStore) ProjectChannelSessions(ctx context.Context, projectID string, limit int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return []SessionSummary{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	pattern := "%-" + hex.EncodeToString([]byte(projectID)) + "-%"
	rows, err := s.db.QueryContext(ctx, projectChannelSessionsSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), projectID, pattern, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionSummary{}
	for rows.Next() {
		var item SessionSummary
		if err := rows.Scan(&item.ID, &item.Title, &item.UpdatedAt, &item.Source, &item.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ProjectSessionsQuery is one project conversation table's request: its search
// box, and which time its rows are ordered by.
type ProjectSessionsQuery struct {
	// Search matches the conversation's title.
	Search string
	// Sort is "created" or "updated"; anything else, "" included, reads as
	// "updated" — the time a conversation last said something.
	Sort string
	// Desc orders newest first.
	Desc bool
}

// ProjectSessionRow is one row of a project's conversation table: the
// conversation's own facts, plus the two the table derives — the model it last
// ran with and how many messages it shows.
type ProjectSessionRow struct {
	ID        string
	Title     string
	CreatedAt int64
	UpdatedAt int64
	// Model is the session's own stored model choice, empty when the session
	// never pinned one (it then runs on whatever the agent defaults to).
	Model string
	// MessageCount counts the messages a person exchanged in the
	// conversation: the visible user and assistant rows. See
	// projectSessionMessageCount for what that excludes.
	MessageCount int
	// ProjectType is the type the conversation froze at birth — never the
	// project's current type.
	ProjectType string
}

// projectSessionMessageCount is the conversation table's "messages" column: the
// rows a person actually exchanged. Tool and reasoning rows are the work of an
// answer rather than something said in it, and a repaired, withdrawn or rewound
// row is hidden from the transcript — the same set the transcript shows, without
// the runtime-authored rows that no surface draws (they are recognisable only by
// a marker inside their parts JSON, never by a column here).
//
// It is a correlated count by session, so it rides
// idx_fb_messages_session_visibility instead of reading the table.
const projectSessionMessageCount = `(SELECT COUNT(*) FROM fb_messages m
	 WHERE m.session_id = fb_sessions.id AND m.visibility = 'visible'
	   AND m.role IN ('user', 'assistant'))`

// projectSessionsWhere is the predicate every read of a project's conversation
// table carries: this agent's conversations, bound to the project, that hold a
// message (the same rows ListSessionsForProject lists), optionally narrowed to
// the ones whose title matches the search box.
func (s *SessionStore) projectSessionsWhere(d dbx.Dialect, projectID, search string) (string, []any) {
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	where := `fb_sessions.agent_id = ` + next() + ` AND fb_sessions.project_id = ` + next() + ` AND fb_sessions.source = ` + next() + ` AND ` + conversationHoldsAMessage
	args := []any{s.AgentID(), projectID, SessionSourceConversation}
	if search = strings.TrimSpace(search); search != "" {
		where += ` AND ` + titleLikeFor(d, "fb_sessions.title", next())
		args = append(args, "%"+escapeLikeArg(search)+"%")
	}
	return where, args
}

// projectSessionsOrder puts the rows in the order the table asked for: the
// chosen time, newest or oldest first, and the id as a tie-breaker so equal
// timestamps cannot shuffle rows between pages.
func projectSessionsOrder(opts ProjectSessionsQuery) string {
	order := "fb_sessions.updated_at"
	if strings.EqualFold(strings.TrimSpace(opts.Sort), "created") {
		order = "fb_sessions.created_at"
	}
	direction := "ASC"
	if opts.Desc {
		direction = "DESC"
	}
	return order + " " + direction + ", fb_sessions.id"
}

// projectSessionsPageSQL is one page's query, with its arguments. It is a named
// function so the test that pins the query plan can run EXPLAIN over the very
// text the store executes — the plan cannot drift away from the query it
// describes.
func (s *SessionStore) projectSessionsPageSQL(d dbx.Dialect, projectID string, opts ProjectSessionsQuery, limit, offset int) (string, []any) {
	where, args := s.projectSessionsWhere(d, projectID, opts.Search)
	query := `SELECT fb_sessions.id, fb_sessions.title, fb_sessions.created_at, fb_sessions.updated_at,
	        COALESCE(model_state.model, ''),
	        ` + projectSessionMessageCount + `,
	        fb_sessions.project_type
	 FROM fb_sessions
	 LEFT JOIN fb_session_model_state model_state ON model_state.session_id = fb_sessions.id
	 WHERE ` + where + `
	 ORDER BY ` + projectSessionsOrder(opts) + `
	 LIMIT ` + dbx.Placeholder(d, len(args)+1) + ` OFFSET ` + dbx.Placeholder(d, len(args)+2)
	return query, append(args, limit, offset)
}

// ListSessionsForProjectPage returns one page of a project's conversation
// table and how many rows the same search matches, so the page and its pager
// come from one round trip. The rows are the ones ListSessionsForProject
// lists — this agent's conversations bound to the project that hold a message —
// searched by title and ordered by the chosen time, newest first.
func (s *SessionStore) ListSessionsForProjectPage(ctx context.Context, projectID string, opts ProjectSessionsQuery, limit, offset int) ([]ProjectSessionRow, int, error) {
	if s == nil || s.db == nil {
		return nil, 0, nil
	}
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return []ProjectSessionRow{}, 0, nil
	}
	limit, offset = projectPageWindow(limit, offset)
	d := dbx.DialectOf(s.db)
	where, countArgs := s.projectSessionsWhere(d, projectID, opts.Search)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_sessions WHERE `+where, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	// An offset past the end reads the last page rather than an empty one: a
	// delete that empties the last page lands on the page before it.
	if offset >= total {
		offset = max(total-1, 0) / limit * limit
	}
	query, args := s.projectSessionsPageSQL(d, projectID, opts, limit, offset)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []ProjectSessionRow{}
	for rows.Next() {
		var item ProjectSessionRow
		if err := rows.Scan(&item.ID, &item.Title, &item.CreatedAt, &item.UpdatedAt, &item.Model, &item.MessageCount, &item.ProjectType); err != nil {
			return nil, 0, err
		}
		item.ProjectType = NormalizeProjectType(item.ProjectType)
		out = append(out, item)
	}
	return out, total, rows.Err()
}

// ConversationCountsByProject counts each named project's conversations in
// one query: the same predicate ListSessionsForProject lists by (this agent's
// conversations that hold a message), grouped by project, so a project table
// can draw a conversation count per row without a lookup per row. A project
// with no conversation is absent from the map, which is the same thing as
// counting zero.
func (s *SessionStore) ConversationCountsByProject(ctx context.Context, projectIDs []string) (map[string]int, error) {
	counts := map[string]int{}
	if s == nil || s.db == nil || len(projectIDs) == 0 {
		return counts, nil
	}
	args := make([]any, 0, len(projectIDs)+2)
	args = append(args, s.AgentID(), SessionSourceConversation)
	for _, id := range projectIDs {
		args = append(args, id)
	}
	d := dbx.DialectOf(s.db)
	placeholders := dbx.Placeholders(d, 3, len(projectIDs))
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, COUNT(*) FROM fb_sessions
		 WHERE agent_id = `+dbx.Placeholder(d, 1)+` AND source = `+dbx.Placeholder(d, 2)+` AND project_id IN (`+placeholders+`)
		   AND `+conversationHoldsAMessage+`
		 GROUP BY project_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var projectID string
		var count int
		if err := rows.Scan(&projectID, &count); err != nil {
			return nil, err
		}
		counts[projectID] = count
	}
	return counts, rows.Err()
}

// ListSessionsRecentPaged returns one page of the agent's sessions ordered by
// most recently updated. Callers browsing a long history must page through
// with limit/offset instead of requesting the whole list: the picker keeps
// only the pages the user actually visited in memory. The list is what a person
// may want back, like ListSessionsRecent: a scheduled task's fire is reached
// from its task's run record instead (decision D3), and a session with no
// message is not a conversation and is never listed: see
// conversationHoldsAMessage. The conversation drawer's paged list is
// ListConversationsPage, which also drops the project-less legacy rows; this
// list keeps them. Callers narrowing the list by title pass Search and
// ExcludeID through ListResumeSessionsPage.
func (s *SessionStore) ListSessionsRecentPaged(ctx context.Context, limit, offset int) ([]SessionSummary, error) {
	return s.ListResumeSessionsPage(ctx, ResumeSessionsQuery{}, limit, offset)
}

// ResumeSessionsQuery is one page request from the terminal /resume picker.
// ProjectID keeps /resume's scope rule: a session bound to a project lists only
// that project's conversations, while an empty ProjectID lists the agent's
// project-less and cross-project non-cron/non-subagent sessions. Search narrows
// by title (and, when ExecutionStatus is set, by the execution status suffix
// withExecutionStatuses appends to a batch row's label). ExcludeID keeps the
// conversation on screen out of the SQL page itself, so LIMIT/OFFSET and the
// page size count only rows the picker can actually offer.
type ResumeSessionsQuery struct {
	ProjectID       string
	Search          string
	ExcludeID       string
	ExecutionStatus bool
}

func (s *SessionStore) resumeSessionsWhere(d dbx.Dialect, opts ResumeSessionsQuery) (string, []any) {
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	where := `fb_sessions.agent_id = ` + next()
	args := []any{s.AgentID()}
	if projectID := strings.TrimSpace(opts.ProjectID); projectID != "" {
		where += ` AND fb_sessions.project_id = ` + next() + ` AND fb_sessions.source = ` + next()
		args = append(args, projectID, SessionSourceConversation)
	} else {
		where += ` AND fb_sessions.source NOT IN (` + next() + `, ` + next() + `)`
		args = append(args, SessionSourceCron, SessionSourceSubagent)
	}
	where += ` AND ` + conversationHoldsAMessage
	if excludeID := strings.TrimSpace(opts.ExcludeID); excludeID != "" {
		where += ` AND fb_sessions.id <> ` + next()
		args = append(args, excludeID)
	}
	if search := strings.TrimSpace(opts.Search); search != "" {
		pattern := "%" + escapeLikeArg(search) + "%"
		titleCond := titleLikeFor(d, "fb_sessions.title", next())
		if opts.ExecutionStatus {
			agentPh := next()
			statusCond := titleLikeFor(d, "e.status", next())
			where += ` AND (` + titleCond + ` OR EXISTS (SELECT 1 FROM fb_task_executions e JOIN fb_tasks t ON t.id = e.task_id WHERE e.session_id = fb_sessions.id AND t.agent_id = ` + agentPh + ` AND ` + statusCond + `))`
			args = append(args, pattern, s.AgentID(), pattern)
		} else {
			where += ` AND ` + titleCond
			args = append(args, pattern)
		}
	}
	return where, args
}

// ListResumeSessionsPage returns one page of the sessions /resume may offer,
// newest first with id as the deterministic tie-breaker so equal updated_at
// values cannot shuffle rows between pages of the same query. Search runs in
// SQL on the same predicate, so a filter reaches conversations far beyond the
// pages already loaded into the picker. Callers that also need to know whether
// another page follows fetch limit+1 rows (or compare a full page) rather than
// running a COUNT over the whole history on every keystroke.
func (s *SessionStore) ListResumeSessionsPage(ctx context.Context, opts ResumeSessionsQuery, limit, offset int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	d := dbx.DialectOf(s.db)
	where, args := s.resumeSessionsWhere(d, opts)
	query := `SELECT fb_sessions.id, fb_sessions.title, fb_sessions.updated_at, fb_sessions.source, COALESCE(fb_sessions.project_id, '')
	 FROM fb_sessions
	 WHERE ` + where + `
	 ORDER BY fb_sessions.updated_at DESC, fb_sessions.id ASC
	 LIMIT ` + dbx.Placeholder(d, len(args)+1) + ` OFFSET ` + dbx.Placeholder(d, len(args)+2)
	rows, err := s.db.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source, &r.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SessionStore) SessionIDWithLatestMessage(ctx context.Context) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	// Walks the agent's sessions newest-first and returns the first one that
	// has a visible message: an index-range answer to what the message row
	// scan used to compute over every row the tenant ever wrote.
	var sid sql.NullString
	err := s.db.QueryRowContext(ctx, sessionIDWithLatestMessageSQL.For(dbx.DialectOf(s.db)), s.AgentID()).Scan(&sid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	out := strings.TrimSpace(sid.String)
	return out, nil
}

type TranscriptTurn struct {
	ID         int64
	Role       string
	Content    string
	MessageID  string
	PartsJSON  string
	ToolStepID string
	CreatedAt  int64
}

func (s *SessionStore) ListTranscriptRecent(ctx context.Context, sessionID string, limit int) ([]TranscriptTurn, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []TranscriptTurn{}, nil
	}
	floor, boundaryID, useProjection, err := s.modelContextFloor(ctx, s.db, sessionID)
	if err != nil {
		return nil, err
	}
	if useProjection {
		projected, ok, err := s.listProjectedMessageRows(ctx, s.db, sessionID, boundaryID, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			out := make([]TranscriptTurn, 0, len(projected))
			for _, row := range projected {
				out = append(out, transcriptTurnFromStoredMessage(row))
			}
			return out, nil
		}
	}
	d := dbx.DialectOf(s.db)
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	query := `SELECT id, role, content, message_id, parts, tool_step_id, created_at
		 FROM fb_messages
		 WHERE session_id = ` + next() + `
		   AND visibility = 'visible'`
	args := []any{sessionID}
	if useProjection && boundaryID > 0 {
		query += ` AND id >= ` + next()
		args = append(args, boundaryID)
	} else if floor > 0 {
		query += ` AND id > ` + next()
		args = append(args, floor)
	}
	query += ` ORDER BY id DESC`
	if limit > 0 {
		query += ` LIMIT ` + next()
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []TranscriptTurn
	for rows.Next() {
		var t TranscriptTurn
		if err := rows.Scan(&t.ID, &t.Role, &t.Content, &t.MessageID, &t.PartsJSON, &t.ToolStepID, &t.CreatedAt); err != nil {
			return nil, err
		}
		rev = append(rev, t)
	}
	out := make([]TranscriptTurn, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out, rows.Err()
}

func (s *SessionStore) ListRecentMessages(ctx context.Context, sessionID string, limit int) ([]Message, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []Message{}, nil
	}
	floor, boundaryID, useProjection, err := s.modelContextFloor(ctx, s.db, sessionID)
	if err != nil {
		return nil, err
	}
	if useProjection {
		projected, ok, err := s.listProjectedMessageRows(ctx, s.db, sessionID, boundaryID, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			out := make([]Message, 0, len(projected))
			for _, row := range projected {
				out = append(out, messageFromStored(row))
			}
			return out, nil
		}
	}
	d := dbx.DialectOf(s.db)
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	query := `SELECT ` + messageColumnsJoined + `
		 FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id
		 WHERE m.session_id = ` + next() + `
		   AND m.visibility = 'visible'`
	args := []any{sessionID}
	if useProjection && boundaryID > 0 {
		query += ` AND m.id >= ` + next()
		args = append(args, boundaryID)
	} else if floor > 0 {
		query += ` AND m.id > ` + next()
		args = append(args, floor)
	}
	query += ` ORDER BY m.id DESC`
	if limit > 0 {
		query += ` LIMIT ` + next()
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []Message
	for rows.Next() {
		row, err := scanMessageWithRun(rows)
		if err != nil {
			return nil, err
		}
		rev = append(rev, messageFromStored(row))
	}
	out := make([]Message, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out, rows.Err()
}

type storedMessage struct {
	ID               int64
	RunID            string
	Role             string
	Content          string
	MessageID        string
	PartsJSON        string
	Model            string
	CreatedAt        int64
	UsageJSON        string
	ToolStepID       string
	ToolMetaJSON     string
	ExecStartedAtMs  int64
	ExecFinishedAtMs int64
	ExecDurationMs   int64
	// Run timing, read through the LEFT JOIN on fb_runs; zero when the row's
	// run never completed a timed turn.
	RunStartedAtMs  int64
	RunFinishedAtMs int64
	RunWorkedMs     int64
	RunFirstTokenMs int64
}

// messageColumns is the one stored-transcript column list; scanMessage is its
// one reader. run_id is the only nullable column in it and reads as "".
const messageColumns = `id, run_id, role, content, message_id, parts, model, created_at, usage_json, tool_step_id, tool_meta_json, exec_started_at_ms, exec_finished_at_ms, exec_duration_ms`

// messageColumnsJoined is messageColumns plus the run's timing tail, every
// column qualified for the `fb_messages m LEFT JOIN fb_runs r` shape every
// message reader uses: a row reports its run's clock without storing a copy.
const messageColumnsJoined = `m.id, m.run_id, m.role, m.content, m.message_id, m.parts, m.model, m.created_at, m.usage_json, m.tool_step_id, m.tool_meta_json, m.exec_started_at_ms, m.exec_finished_at_ms, m.exec_duration_ms, r.started_at_ms, r.finished_at_ms, r.worked_ms, r.first_token_ms`

// scanMessageWithRun scans the joined form and fills the run timing tail.
func scanMessageWithRun(scanner interface{ Scan(...any) error }) (storedMessage, error) {
	var row storedMessage
	var runID sql.NullString
	var execStart, execFinish, execDuration sql.NullInt64
	// The run tail is NULL whenever the row has no run (LEFT JOIN misses) or
	// that run was never timed; both read as zero.
	var runStart, runFinish, runWorked, runFirstToken sql.NullInt64
	if err := scanner.Scan(&row.ID, &runID, &row.Role, &row.Content, &row.MessageID, &row.PartsJSON, &row.Model, &row.CreatedAt, &row.UsageJSON, &row.ToolStepID, &row.ToolMetaJSON, &execStart, &execFinish, &execDuration,
		&runStart, &runFinish, &runWorked, &runFirstToken); err != nil {
		return storedMessage{}, err
	}
	row.RunID = runID.String
	exec := execTimingFromColumns(execStart, execFinish, execDuration)
	row.ExecStartedAtMs, row.ExecFinishedAtMs, row.ExecDurationMs = exec.StartedAtMs, exec.FinishedAtMs, exec.DurationMs
	row.RunStartedAtMs, row.RunFinishedAtMs, row.RunWorkedMs = runStart.Int64, runFinish.Int64, runWorked.Int64
	row.RunFirstTokenMs = runFirstToken.Int64
	return row, nil
}

func messageFromStored(row storedMessage) Message {
	return Message{
		RowID:            row.ID,
		RunID:            row.RunID,
		Role:             row.Role,
		Content:          row.Content,
		MessageID:        row.MessageID,
		PartsJSON:        row.PartsJSON,
		Model:            row.Model,
		UsageJSON:        row.UsageJSON,
		ToolStepID:       row.ToolStepID,
		ToolMetaJSON:     row.ToolMetaJSON,
		ExecStartedAtMs:  row.ExecStartedAtMs,
		ExecFinishedAtMs: row.ExecFinishedAtMs,
		ExecDurationMs:   row.ExecDurationMs,
		RunStartedAtMs:   row.RunStartedAtMs,
		RunFinishedAtMs:  row.RunFinishedAtMs,
		RunWorkedMs:      row.RunWorkedMs,
		RunFirstTokenMs:  row.RunFirstTokenMs,
		CreatedAt:        row.CreatedAt,
	}
}

func transcriptTurnFromStoredMessage(row storedMessage) TranscriptTurn {
	return TranscriptTurn{
		ID:         row.ID,
		Role:       row.Role,
		Content:    row.Content,
		MessageID:  row.MessageID,
		PartsJSON:  row.PartsJSON,
		ToolStepID: row.ToolStepID,
		CreatedAt:  row.CreatedAt,
	}
}

func (s *SessionStore) ListTranscriptMessages(ctx context.Context, sessionID string, limit int) ([]llm.Message, error) {
	entries, err := s.ListTranscriptMessagesWithRefs(ctx, sessionID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]llm.Message, len(entries))
	for i, e := range entries {
		out[i] = e.Message
	}
	return out, nil
}

// LastAssistantTextForRun returns the answer the run's transcript ends with —
// its last assistant row's text — or "" when the run has none. It is the reader
// a scheduled fire's delivery uses now that a run's lifecycle event no longer
// carries the answer: the transcript is the one durable record of a
// conversation's words (each block written as it ends), and an ending event
// says only that the run ended, not what it said.
func (s *SessionStore) LastAssistantTextForRun(ctx context.Context, runID string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return "", nil
	}
	var content string
	err := s.db.QueryRowContext(ctx, lastAssistantTextSQL.For(dbx.DialectOf(s.db)), runID).Scan(&content)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	case err != nil:
		return "", err
	}
	return strings.TrimSpace(content), nil
}

// ListMemoryTranscriptMessagesAfter returns the append-only transcript without
// applying model-context compaction or clear cursors — memory extraction needs
// the complete thread evidence, not only the current inference window — limited
// to the rows stored after afterRowID (0 reads the whole transcript).
//
// The second result is the id of the last stored row read, or afterRowID when
// nothing newer exists: it is the cursor an incremental extraction stores and
// resumes from (plan 205 §3.4). Ordering is by that id, and the transcript is
// append-only, so the id is a stable high-water mark — a later read with the
// same cursor returns exactly the rows appended since, and a compaction
// boundary or a context reset does not move it.
func (s *SessionStore) ListMemoryTranscriptMessagesAfter(ctx context.Context, sessionID string, afterRowID int64) ([]llm.Message, int64, error) {
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, 0, err
	}
	rows, err := s.listStoredMessagesSince(ctx, s.db, sessionID, afterRowID, 0)
	if err != nil {
		return nil, 0, err
	}
	lastRowID := afterRowID
	if len(rows) > 0 {
		lastRowID = rows[len(rows)-1].ID
	}
	return messagesFromStoredRows(rows), lastRowID, nil
}

func messagesFromStoredRows(rows []storedMessage) []llm.Message {
	out := make([]llm.Message, 0, len(rows))
	for _, row := range rows {
		if _, isBoundary := ParseCompactBoundaryPart(row.PartsJSON); isBoundary {
			continue
		}
		message, ok := ParseMessage(row.Role, row.Content, row.PartsJSON)
		if ok {
			out = append(out, message)
		}
	}
	return out
}

func (s *SessionStore) listTranscriptStoredMessages(ctx context.Context, q dbtx, sessionID string, limit int) ([]storedMessage, error) {
	if err := s.requireOwned(ctx, q, sessionID); err != nil {
		return nil, err
	}
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []storedMessage{}, nil
	}
	if limit <= 0 {
		limit = 400
	}
	if limit > 5000 {
		limit = 5000
	}
	floor, boundaryID, useProjection, err := s.modelContextFloor(ctx, q, sessionID)
	if err != nil {
		return nil, err
	}
	if useProjection {
		projected, ok, err := s.listProjectedMessageRows(ctx, q, sessionID, boundaryID, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			return projected, nil
		}
	}
	// No active compaction projection: read the transcript after the model
	// context floor. floor==0 (never cleared, never compacted) reads all rows.
	return s.listStoredMessagesSince(ctx, q, sessionID, floor, limit)
}

// listAllStoredMessages reads the full stored transcript in chronological order,
// ignoring any compaction boundary projection AND any context-reset cursor. This
// is the raw on-disk history (what the user actually saw) used by resume replay,
// as distinct from the compacted/cleared model-context window.
func (s *SessionStore) listAllStoredMessages(ctx context.Context, sessionID string, limit int) ([]storedMessage, error) {
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	return s.listStoredMessagesSince(ctx, s.db, sessionID, 0, limit)
}

// LastTranscriptRowID is the id of the newest visible transcript row of the
// session, 0 when it has none: the anchor a display event recorded after it is
// drawn after.
func (s *SessionStore) LastTranscriptRowID(ctx context.Context, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return 0, err
	}
	// MAX over a session with no visible rows is NULL: there is no anchor yet.
	var id sql.NullInt64
	err := s.db.QueryRowContext(ctx, lastTranscriptRowIDSQL.For(dbx.DialectOf(s.db)), strings.TrimSpace(sessionID)).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id.Int64, nil
}

// listStoredMessagesSince reads stored transcript rows with id > sinceRowID in
// chronological order. sinceRowID==0 returns the entire transcript.
func (s *SessionStore) listStoredMessagesSince(ctx context.Context, q dbtx, sessionID string, sinceRowID int64, limit int) ([]storedMessage, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []storedMessage{}, nil
	}
	d := dbx.DialectOf(q)
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	query := `SELECT ` + messageColumnsJoined + `
		FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id
		WHERE m.session_id = ` + next() + `
		  AND m.visibility = 'visible'`
	args := []any{sessionID}
	if sinceRowID > 0 {
		query += ` AND m.id > ` + next()
		args = append(args, sinceRowID)
	}
	query += ` ORDER BY m.id DESC`
	if limit > 0 {
		query += ` LIMIT ` + next()
		args = append(args, limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	rev := make([]storedMessage, 0, 32)
	for rows.Next() {
		row, err := scanMessageWithRun(rows)
		if err != nil {
			return nil, err
		}
		rev = append(rev, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]storedMessage, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out, nil
}

// ListAllMessages returns the full stored transcript as Turns in chronological
// order, ignoring any compaction boundary. Resume replay uses this so the user
// sees their entire conversation history to scroll through — not the compacted
// model-context window that ListRecentMessages returns for the next prompt.
func (s *SessionStore) ListAllMessages(ctx context.Context, sessionID string, limit int) ([]Message, error) {
	rows, err := s.listAllStoredMessages(ctx, sessionID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, messageFromStored(row))
	}
	return out, nil
}

// RecallMessage is one transcript row the memory-recall collector reads: an
// assistant row (its tool calls and memory citation) or a tool result row (the
// text a call returned). The collector reads no other role and no other
// column, so neither is fetched.
type RecallMessage struct {
	Role      string
	Content   string
	PartsJSON string
	CreatedAt int64
}

// ListRecallMessages returns one session's visible assistant and tool rows in
// chronological order, narrowed to the columns the memory-recall collector
// reads. It replaces a whole-transcript read for that caller: the user's and
// the system's rows carry no recall evidence, and a row's run timing, usage,
// display metadata and model are never consulted, so the collector no longer
// pays for reading, scanning and holding them.
func (s *SessionStore) ListRecallMessages(ctx context.Context, sessionID string) ([]RecallMessage, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, recallMessagesSelectSQL.For(dbx.DialectOf(s.db)), sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RecallMessage, 0, 32)
	for rows.Next() {
		var row RecallMessage
		if err := rows.Scan(&row.Role, &row.Content, &row.PartsJSON, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListMessagesBefore returns up to limit visible rows strictly older than
// beforeRowID (0 = the newest page), in chronological order, plus whether an
// older visible row exists. Paging is by row id, not by offset: the transcript
// is append-only, so a row id is a stable cursor while an offset shifts under
// a session that is still being written.
func (s *SessionStore) ListMessagesBefore(ctx context.Context, sessionID string, beforeRowID int64, limit int) ([]Message, bool, error) {
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, false, err
	}
	rows, hasOlder, err := s.listStoredMessagesBefore(ctx, s.db, sessionID, beforeRowID, limit)
	if err != nil {
		return nil, false, err
	}
	out := make([]Message, 0, len(rows))
	for _, row := range rows {
		out = append(out, messageFromStored(row))
	}
	return out, hasOlder, nil
}

// listStoredMessagesBefore reads one backwards page of visible rows — those
// with id strictly below beforeRowID, 0 meaning from the newest — newest-first
// from SQLite and returned in chronological order. Whether an older visible
// row exists is answered inside the same statement, by a correlated EXISTS
// probe carried on each row: fetching one extra row to find out (LIMIT n+1,
// then dropping it) would read a whole extra row of body columns. Rows arrive
// newest-first, so the last flag read is the page's oldest row's — the one
// that says whether anything older remains.
func (s *SessionStore) listStoredMessagesBefore(ctx context.Context, q dbtx, sessionID string, beforeRowID int64, limit int) ([]storedMessage, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []storedMessage{}, false, nil
	}
	d := dbx.DialectOf(q)
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	query := `SELECT ` + messageColumnsJoined + `,
		EXISTS(SELECT 1 FROM fb_messages older
			WHERE older.session_id = m.session_id
			  AND older.visibility = 'visible'
			  AND older.id < m.id)
		FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id
		WHERE m.session_id = ` + next() + `
		  AND m.visibility = 'visible'`
	args := []any{sessionID}
	if beforeRowID > 0 {
		query += ` AND m.id < ` + next()
		args = append(args, beforeRowID)
	}
	query += ` ORDER BY m.id DESC`
	if limit > 0 {
		query += ` LIMIT ` + next()
		args = append(args, limit)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	rev := make([]storedMessage, 0, 32)
	hasOlder := false
	for rows.Next() {
		var olderExists bool
		row, err := scanMessageWithRun(trailingColumnScanner{rows, &olderExists})
		if err != nil {
			return nil, false, err
		}
		rev = append(rev, row)
		hasOlder = olderExists
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	out := make([]storedMessage, 0, len(rev))
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i])
	}
	return out, hasOlder, nil
}

// trailingColumnScanner forwards scanMessageWithRun's column destinations to
// the underlying row plus one extra trailing destination of the caller's, for
// statements that append a computed column after messageColumnsJoined.
type trailingColumnScanner struct {
	row  interface{ Scan(...any) error }
	last any
}

func (s trailingColumnScanner) Scan(dest ...any) error {
	return s.row.Scan(append(dest, s.last)...)
}

func (s *SessionStore) listProjectedMessageRows(ctx context.Context, q dbtx, sessionID string, boundaryID int64, limit int) ([]storedMessage, bool, error) {
	boundaryRow, ok, err := s.loadStoredMessageByRowID(ctx, q, boundaryID)
	if err != nil || !ok {
		return nil, false, err
	}
	meta, ok := ParseCompactBoundaryPart(boundaryRow.PartsJSON)
	if !ok || len(meta.ReplacementHistory) == 0 {
		return nil, false, nil
	}

	// A compact checkpoint is a replacement, not a synthetic summary followed
	// by selected old rows. Rebuild exactly the persisted replacement history.
	inheritRunID, inheritMessageID, inheritModel, err := s.preBoundaryRowIdentity(ctx, q, sessionID, boundaryID)
	if err != nil {
		return nil, false, err
	}
	out := make([]storedMessage, 0, len(meta.ReplacementHistory)+8)
	for i, msg := range meta.ReplacementHistory {
		role := strings.TrimSpace(msg.Role)
		if msg.Compaction != nil {
			role = "compaction"
		}
		out = append(out, storedMessage{
			ID:        -int64(len(meta.ReplacementHistory) - i),
			RunID:     inheritRunID,
			Role:      role,
			Content:   msg.TextContent(),
			MessageID: inheritMessageID,
			PartsJSON: MessagePartsJSON(msg, msg.TextContent()),
			Model:     inheritModel,
			CreatedAt: boundaryRow.CreatedAt,
		})
	}

	futureRows, err := s.listStoredMessagesAfterRowID(ctx, q, sessionID, boundaryID)
	if err != nil {
		return nil, false, err
	}
	for _, row := range dropRowsTheCheckpointAlreadyAnswers(meta.ReplacementHistory, futureRows) {
		if _, isBoundary := ParseCompactBoundaryPart(row.PartsJSON); isBoundary {
			continue
		}
		// The authoritative summary already lives in ReplacementHistory above.
		// Any summary sitting in the post-boundary rows is stale duplication from
		// an earlier compacted-prefix leak; skipping it here keeps the projected
		// context from stacking handoff summaries and lets already-corrupted
		// sessions recover on the next read.
		if msg, ok := ParseMessage(row.Role, row.Content, row.PartsJSON); ok && IsCompactSummaryMessage(msg) {
			continue
		}
		out = append(out, row)
	}

	if limit > 0 && len(out) > limit {
		out = truncateProjection(out, len(meta.ReplacementHistory), limit)
	}
	return out, true, nil
}

// truncateProjection cuts a projection to limit rows from the tail under two
// rules the naive cut breaks.
//
// The checkpoint is the floor the whole conversation now rests on, so the cut
// never reaches into it: a window that opens inside the replacement history
// would drop the summary and hand the model a conversation that starts in the
// middle. When the checkpoint alone is longer than limit it is returned whole
// and the tail is dropped instead.
//
// The window also never opens on a tool result whose call the cut took with
// it: a result that answers nothing is a request no provider accepts, so the
// cut moves forward until the first kept row stands on its own.
func truncateProjection(out []storedMessage, checkpoint int, limit int) []storedMessage {
	if limit <= 0 || len(out) <= limit || checkpoint > len(out) {
		return out
	}
	tail := limit - checkpoint
	start := len(out)
	if tail > 0 {
		start = len(out) - tail
	}
	start = projectionWindowStart(out, checkpoint, start)
	kept := make([]storedMessage, 0, checkpoint+len(out)-start)
	kept = append(kept, out[:checkpoint]...)
	kept = append(kept, out[start:]...)
	return kept
}

// projectionWindowStart moves a cut point forward past every leading tool
// result whose call no kept assistant row issues.
func projectionWindowStart(out []storedMessage, checkpoint int, start int) int {
	if start >= len(out) {
		return start
	}
	issued := make(map[string]struct{}, len(out))
	collectIssuedCalls := func(rows []storedMessage) {
		for _, row := range rows {
			msg, ok := ParseMessage(row.Role, row.Content, row.PartsJSON)
			if !ok || strings.TrimSpace(msg.Role) != llm.RoleAssistant {
				continue
			}
			for _, call := range msg.ToolCalls {
				if id := strings.TrimSpace(call.ID); id != "" {
					issued[id] = struct{}{}
				}
			}
		}
	}
	collectIssuedCalls(out[:checkpoint])
	collectIssuedCalls(out[start:])
	// Advancing only ever drops tool rows, so the set of issued calls cannot
	// change while the loop runs.
	for start < len(out) {
		msg, ok := ParseMessage(out[start].Role, out[start].Content, out[start].PartsJSON)
		if !ok || strings.TrimSpace(msg.Role) != llm.RoleTool {
			break
		}
		if _, answered := issued[strings.TrimSpace(msg.ToolCallID)]; answered {
			break
		}
		start++
	}
	return start
}

// dropRowsTheCheckpointAlreadyAnswers removes post-boundary rows the checkpoint
// already carries: a tool result whose call the checkpoint both issued and
// answered, and the assistant row that re-issues only such calls. The pair goes
// together — dropping the result alone leaves a call nothing answers.
//
// It is the read-side backstop for a compacted prefix that leaked past the
// boundary, and it recognises only ids the checkpoint holds as a complete pair.
// An id the checkpoint issued but never answered stays, because the checkpoint
// truncated that result and the post-boundary row is the only answer there is;
// user rows and plain assistant text are never touched, so a person repeating
// themselves keeps both copies.
func dropRowsTheCheckpointAlreadyAnswers(replacement []llm.Message, future []storedMessage) []storedMessage {
	answered := checkpointAnsweredCallIDs(replacement)
	if len(answered) == 0 || len(future) == 0 {
		return future
	}
	out := make([]storedMessage, 0, len(future))
	for _, row := range future {
		msg, ok := ParseMessage(row.Role, row.Content, row.PartsJSON)
		if !ok {
			out = append(out, row)
			continue
		}
		switch strings.TrimSpace(msg.Role) {
		case llm.RoleTool:
			if _, dup := answered[strings.TrimSpace(msg.ToolCallID)]; dup {
				continue
			}
		case llm.RoleAssistant:
			// A plain assistant row issues nothing and is never a duplicate.
			if len(msg.ToolCalls) > 0 && everyToolCallIDIn(msg.ToolCalls, answered) {
				continue
			}
		}
		out = append(out, row)
	}
	return out
}

// checkpointAnsweredCallIDs is the set the rule is written against: ids the
// checkpoint's replacement history both issued from an assistant row and
// answered from a tool row. An id only one side holds is not in it.
func checkpointAnsweredCallIDs(replacement []llm.Message) map[string]struct{} {
	issued := make(map[string]struct{}, len(replacement))
	answered := make(map[string]struct{}, len(replacement))
	for _, msg := range replacement {
		switch strings.TrimSpace(msg.Role) {
		case llm.RoleAssistant:
			for _, call := range msg.ToolCalls {
				if id := strings.TrimSpace(call.ID); id != "" {
					issued[id] = struct{}{}
				}
			}
		case llm.RoleTool:
			if id := strings.TrimSpace(msg.ToolCallID); id != "" {
				answered[id] = struct{}{}
			}
		}
	}
	for id := range answered {
		if _, ok := issued[id]; !ok {
			delete(answered, id)
		}
	}
	return answered
}

// everyToolCallIDIn reports whether every call a row issues is one the
// checkpoint already answered. An assistant row that also issues a call the
// checkpoint never saw keeps its whole row: dropping only the answered calls
// would leave the unanswered one with no row to carry it.
func everyToolCallIDIn(calls []llm.ToolCall, answered map[string]struct{}) bool {
	for _, call := range calls {
		if _, ok := answered[strings.TrimSpace(call.ID)]; !ok {
			return false
		}
	}
	return true
}

// preBoundaryRowIdentity reads what the newest visible row before the boundary
// carried: the run, message id and model a replacement row inherits.
//
// A replacement row is rebuilt from the checkpoint alone and carries none of
// them, so until a new assistant row lands after the boundary the projection
// names no model at all — and the "the model changed, compact" trigger, which
// reads the last assistant row's model, is skipped for the first turn after
// every compaction. The row the checkpoint replaced is the one that answers.
func (s *SessionStore) preBoundaryRowIdentity(ctx context.Context, q dbtx, sessionID string, boundaryID int64) (runID string, messageID string, model string, err error) {
	if s == nil || s.db == nil || boundaryID <= 0 {
		return "", "", "", nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", "", "", nil
	}
	d := dbx.DialectOf(q)
	var run sql.NullString
	err = q.QueryRowContext(ctx, `
		SELECT run_id, message_id, model
		FROM fb_messages
		WHERE session_id = `+dbx.Placeholder(d, 1)+`
		  AND visibility = 'visible'
		  AND id < `+dbx.Placeholder(d, 2)+`
		ORDER BY id DESC
		LIMIT 1`,
		sessionID,
		boundaryID,
	).Scan(&run, &messageID, &model)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", nil
	}
	if err != nil {
		return "", "", "", err
	}
	return run.String, messageID, model, nil
}

// loadStoredMessageByRowID reads one row through q, the caller's own
// transaction: a boundary row read outside it lets a concurrent checkpoint
// commit between the two reads, and the projection then mixes the old boundary
// with the new tail.
func (s *SessionStore) loadStoredMessageByRowID(ctx context.Context, q dbtx, rowID int64) (storedMessage, bool, error) {
	if s == nil || s.db == nil || rowID <= 0 {
		return storedMessage{}, false, nil
	}
	row, err := scanMessageWithRun(q.QueryRowContext(ctx, `
		SELECT `+messageColumnsJoined+`
		FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id
		WHERE m.id = `+dbx.Placeholder(dbx.DialectOf(q), 1),
		rowID))
	if errors.Is(err, sql.ErrNoRows) {
		return storedMessage{}, false, nil
	}
	if err != nil {
		return storedMessage{}, false, err
	}
	return row, true, nil
}

func (s *SessionStore) listStoredMessagesAfterRowID(ctx context.Context, q dbtx, sessionID string, rowID int64) ([]storedMessage, error) {
	if s == nil || s.db == nil || rowID <= 0 {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []storedMessage{}, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT `+messageColumnsJoined+`
		FROM fb_messages m LEFT JOIN fb_runs r ON r.id = m.run_id
		WHERE m.session_id = `+dbx.Placeholder(dbx.DialectOf(q), 1)+`
		  AND m.visibility = 'visible'
		  AND m.id > `+dbx.Placeholder(dbx.DialectOf(q), 2)+`
		ORDER BY m.id ASC`,
		sessionID,
		rowID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]storedMessage, 0, 8)
	for rows.Next() {
		row, err := scanMessageWithRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *SessionStore) LatestCompactBoundary(ctx context.Context, sessionID string) (int64, CompactBoundaryPart, error) {
	if s == nil || s.db == nil {
		return 0, CompactBoundaryPart{}, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return 0, CompactBoundaryPart{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, CompactBoundaryPart{}, nil
	}
	boundaryID, err := s.compactBoundaryRowID(ctx, s.db, sessionID)
	if err != nil || boundaryID <= 0 {
		return boundaryID, CompactBoundaryPart{}, err
	}
	var partsJSON string
	if err := s.db.QueryRowContext(ctx, messagePartsSelectSQL.For(dbx.DialectOf(s.db)), boundaryID).Scan(&partsJSON); err != nil {
		return 0, CompactBoundaryPart{}, err
	}
	part, ok := ParseCompactBoundaryPart(partsJSON)
	if !ok {
		return boundaryID, CompactBoundaryPart{}, nil
	}
	return boundaryID, part, nil
}

func (s *SessionStore) EnsureInitialWindowID(ctx context.Context, sessionID, candidate string) (string, error) {
	if s == nil || s.db == nil {
		return "", errors.New("nil session store")
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return "", err
	}
	sessionID, candidate = strings.TrimSpace(sessionID), strings.TrimSpace(candidate)
	if sessionID == "" || candidate == "" {
		return "", errors.New("session id and initial window id are required")
	}
	if _, err := dbx.Exec(ctx, s.db, initialWindowUpdateSQL.For(dbx.DialectOf(s.db)), candidate, sessionID, s.AgentID()); err != nil {
		return "", err
	}
	var windowID string
	if err := s.db.QueryRowContext(ctx, initialWindowSelectSQL.For(dbx.DialectOf(s.db)), sessionID).Scan(&windowID); err != nil {
		return "", err
	}
	return strings.TrimSpace(windowID), nil
}

func (s *SessionStore) Append(ctx context.Context, sessionID string, role string, content string) (int64, error) {
	return s.AppendMessageForRun(ctx, sessionID, "", role, content, "", "", messageExecTiming{})
}

// RunTiming is a completed run's clock: the window the surface that ran the
// turn measured, and how long it worked. The surface owns this clock — it is
// the same one the "Worked for" line reports live — and records it once, on
// the run row, when the turn ends. The zero value means "not timed".
type RunTiming struct {
	StartedAt  time.Time
	FinishedAt time.Time
	Worked     time.Duration
}

func (t RunTiming) valid() bool {
	return !t.StartedAt.IsZero() && !t.FinishedAt.IsZero()
}

// StampRunTiming records a run's clock when the run ends — however it ends:
// finished, failed or stopped. Every run closes with a "Worked for" line live,
// and this is what gives a replay that same line back, whether or not the run
// wrote a single row of its own. The surface that measured the run stamps it.
//
// A run ends once, so the first stamp is its clock and a later one changes
// nothing: the stamp written where the surface measured the run precisely
// stands, and a surface's catch-all at the very end of a run only fills in
// for an ending that wrote none. An untimed window (the zero value) changes
// nothing either.
func (s *SessionStore) StampRunTiming(ctx context.Context, runID string, timing RunTiming) error {
	if s == nil || s.db == nil {
		return nil
	}
	runID = strings.TrimSpace(runID)
	if runID == "" || !timing.valid() {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, stampRunTimingSQL.For(dbx.DialectOf(s.db)),
		timing.StartedAt.UnixMilli(), timing.FinishedAt.UnixMilli(), timing.Worked.Milliseconds(), time.Now().Unix(), runID)
	return err
}

// StampRunFirstToken records how long the run waited for the model's first
// output — the moment it began answering this turn. It is written once: the
// guard keeps the run's own first answer's wait, and a continuation past an
// approval is the same run, so it does not restart the clock. The surface that
// measured it passes it in already resolved, the way it owns the run's clock.
func (s *SessionStore) StampRunFirstToken(ctx context.Context, runID string, wait time.Duration) error {
	if s == nil || s.db == nil {
		return nil
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, stampRunFirstTokenSQL.For(dbx.DialectOf(s.db)),
		wait.Milliseconds(), time.Now().Unix(), runID)
	return err
}

// BindMessageToRun records that a row written before its run existed belongs
// to that run: the user message the terminal stores before the engine creates
// the run it starts. A row already bound to a run keeps it.
func (s *SessionStore) BindMessageToRun(ctx context.Context, sessionID string, rowID int64, runID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID, runID = strings.TrimSpace(sessionID), strings.TrimSpace(runID)
	if sessionID == "" || runID == "" || rowID <= 0 {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, bindMessageToRunSQL.For(dbx.DialectOf(s.db)), runID, rowID, sessionID)
	return err
}

// messageExecTiming is the row's own execution window: a tool call, or a
// shell command the user ran. It becomes the exec_* columns.
type messageExecTiming struct {
	StartedAtMs  int64
	FinishedAtMs int64
	DurationMs   int64
}

// columns renders the window as the three exec_* values. They are one fact —
// a row has its own execution window or it does not — so they are NULL
// together or set together, which is what the table's CHECK holds them to. A
// call that finished inside a millisecond has a zero duration, and a zero
// duration is a duration, not the absence of one.
func (t messageExecTiming) columns() (startedAtMs, finishedAtMs, durationMs any) {
	if t.StartedAtMs == 0 {
		return nil, nil, nil
	}
	return t.StartedAtMs, t.FinishedAtMs, t.DurationMs
}

// execTimingFromColumns reads the exec_* columns back; a row without its own
// execution window reads as the zero value.
func execTimingFromColumns(startedAtMs, finishedAtMs, durationMs sql.NullInt64) messageExecTiming {
	if !startedAtMs.Valid {
		return messageExecTiming{}
	}
	return messageExecTiming{StartedAtMs: startedAtMs.Int64, FinishedAtMs: finishedAtMs.Int64, DurationMs: durationMs.Int64}
}

// MessageExecTiming is the exported form a caller passes to the append
// family: the row's own execution window.
type MessageExecTiming = messageExecTiming

// AppendMessageForRun durably associates a display row with the execution that
// produced it: runID empty for rows outside any run.
func (s *SessionStore) AppendMessageForRun(ctx context.Context, sessionID, runID string, role string, content string, toolStepID string, toolMetaJSON string, exec messageExecTiming) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	if toolMetaJSON != "" && !json.Valid([]byte(toolMetaJSON)) {
		return 0, fmt.Errorf("invalid tool_meta_json")
	}
	return s.appendRow(ctx, messageRow{
		SessionID:    sessionID,
		RunID:        strings.TrimSpace(runID),
		Role:         role,
		Visibility:   messageVisible,
		Content:      content,
		PartsJSON:    "[]",
		CreatedAt:    time.Now().Unix(),
		ToolStepID:   strings.TrimSpace(toolStepID),
		ToolMetaJSON: toolMetaJSON,
		Exec:         exec,
	})
}

// AppendShellCommandTurn records a shell command the user ran directly — the
// `!cmd` row — with the command's own execution window and tool metadata.
func (s *SessionStore) AppendShellCommandTurn(ctx context.Context, sessionID, body, toolMetaJSON string, timing llm.ExecutionTiming) (int64, error) {
	startedMs, finishedMs := timing.StartedAt.UnixMilli(), timing.CompletedAt.UnixMilli()
	if timing.StartedAt.IsZero() || timing.CompletedAt.IsZero() {
		startedMs, finishedMs = 0, 0
	}
	return s.AppendMessageForRun(ctx, sessionID, "", "user", body, "", toolMetaJSON, messageExecTiming{
		StartedAtMs:  startedMs,
		FinishedAtMs: finishedMs,
		DurationMs:   timing.Duration.Milliseconds(),
	})
}

// AppendToolTurnWithMeta records a tool result row with its own execution
// window.
func (s *SessionStore) AppendToolTurnWithMeta(ctx context.Context, sessionID string, role string, content string, toolStepID string, toolMetaJSON string, exec messageExecTiming) (int64, error) {
	return s.AppendMessageForRun(ctx, sessionID, "", role, content, toolStepID, toolMetaJSON, exec)
}

func (s *SessionStore) AppendStructuredMessage(ctx context.Context, sessionID string, role string, content string, messageID string, partsJSON string, model string, usageJSON string, toolStepID string, toolMetaJSON string, exec messageExecTiming) (int64, error) {
	return s.AppendStructuredMessageForRun(ctx, sessionID, "", role, content, messageID, partsJSON, model, usageJSON, toolStepID, toolMetaJSON, exec)
}

// AppendStructuredMessageForRun stores a fully described transcript row: the
// rendered content with its structured parts, the model and usage of the call
// that produced it, and the run it belongs to.
func (s *SessionStore) AppendStructuredMessageForRun(ctx context.Context, sessionID, runID string, role string, content string, messageID string, partsJSON string, model string, usageJSON string, toolStepID string, toolMetaJSON string, exec messageExecTiming) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	messageID = strings.TrimSpace(messageID)
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	if !json.Valid([]byte(partsJSON)) {
		return 0, fmt.Errorf("invalid parts json")
	}
	usageJSON = strings.TrimSpace(usageJSON)
	if usageJSON != "" && !json.Valid([]byte(usageJSON)) {
		return 0, fmt.Errorf("invalid usage json")
	}
	if toolMetaJSON != "" && !json.Valid([]byte(toolMetaJSON)) {
		return 0, fmt.Errorf("invalid tool_meta_json")
	}
	return s.appendRow(ctx, messageRow{
		SessionID:    sessionID,
		RunID:        strings.TrimSpace(runID),
		Role:         role,
		Visibility:   messageVisible,
		Content:      content,
		MessageID:    messageID,
		PartsJSON:    partsJSON,
		Model:        strings.TrimSpace(model),
		UsageJSON:    usageJSON,
		CreatedAt:    time.Now().Unix(),
		ToolStepID:   strings.TrimSpace(toolStepID),
		ToolMetaJSON: toolMetaJSON,
		Exec:         exec,
	})
}

// messageRow is one transcript row in the shape fb_messages stores it, so a
// single INSERT covers every column no matter which append path builds it.
type messageRow struct {
	SessionID    string
	RunID        string
	Role         string
	Visibility   string
	Content      string
	MessageID    string
	PartsJSON    string
	Model        string
	UsageJSON    string
	ToolStepID   string
	ToolMetaJSON string
	Exec         messageExecTiming
	CreatedAt    int64
}

// insertMessage is the one INSERT onto fb_messages.
func insertMessage(ctx context.Context, q dbtx, row messageRow) (int64, error) {
	execStarted, execFinished, execDuration := row.Exec.columns()
	// The store is the one place every writer passes through, so the repair
	// lives here rather than in each caller (plan 228): content is prose from a
	// tool or a person, and parts/tool_meta_json are JSON documents that can
	// carry a NUL escape. Both are idempotent on clean input.
	content := dbx.ValidText(row.Content)
	partsJSON := string(dbx.ValidJSONText([]byte(row.PartsJSON)))
	toolMetaJSON := string(dbx.ValidJSONText([]byte(row.ToolMetaJSON)))
	args := []any{row.SessionID, nullIfEmpty(row.RunID), row.Role, row.Visibility, content, partsJSON, row.MessageID, row.Model, row.UsageJSON, row.ToolStepID, toolMetaJSON,
		execStarted, execFinished, execDuration, row.CreatedAt}
	if dbx.DialectOf(q) == dbx.Postgres {
		// pgx's database/sql result carries no LastInsertId; the statement
		// returns the new row's id instead.
		var id int64
		if err := q.QueryRowContext(ctx, insertMessageSQL.Postgres, args...).Scan(&id); err != nil {
			return 0, err
		}
		return id, nil
	}
	res, err := q.ExecContext(ctx, insertMessageSQL.For(dbx.DialectOf(q)), args...)
	if err != nil {
		return 0, err
	}
	return lastInsertID(res)
}

func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

// appendRow writes one transcript row and the session bookkeeping around it
// in a single transaction: the session row is ensured (its owner recorded at
// creation, never assigned later), the row lands, and the first visible user
// message names the session by an atomic conditional update — the title flips
// only while it still equals the id, so two racing first messages cannot both
// claim the naming and a title a caller set by hand survives.
func (s *SessionStore) appendRow(ctx context.Context, row messageRow) (int64, error) {
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	rowID, err := s.appendRowInTx(ctx, tx, row)
	if err != nil {
		return 0, err
	}
	return rowID, tx.Commit()
}

// appendRowInTx is appendRow for a caller that owns the transaction (the
// message-sync reconciler batches its rows into one).
func (s *SessionStore) appendRowInTx(ctx context.Context, q dbtx, row messageRow) (int64, error) {
	if err := s.ensureSession(ctx, q, row.SessionID, row.SessionID, SessionBirth{}); err != nil {
		return 0, err
	}
	rowID, err := insertMessage(ctx, q, row)
	if err != nil {
		return 0, err
	}
	if row.Role == "user" && row.Visibility == messageVisible {
		// A new user message fixes any undoable rewind of the conversation in
		// place: once the conversation has moved on, the rewind can no longer
		// be undone. This is the single write every surface's user turn goes
		// through, so the rule lives here rather than in each surface. The
		// fix also prunes the ledger rows and savepoint gaps the abandoned
		// branch left behind.
		if err := s.fixPendingRewindsInTx(ctx, q, row.SessionID); err != nil {
			return 0, err
		}
	}
	if row.Role == "user" && row.Visibility == messageVisible && strings.TrimSpace(row.Content) != "" {
		if _, err := q.ExecContext(ctx, nameSessionFromTurnSQL.For(dbx.DialectOf(q)),
			generateSessionTitle(row.Content), time.Now().Unix(), row.SessionID, s.AgentID()); err != nil {
			return 0, err
		}
	}
	return rowID, nil
}

// WithdrawUserTurn hides exactly one owned user row from both display and model
// transcripts and releases the session name that row generated. The row stays on
// disk for audit; repeating a withdrawal is harmless, but a mismatched identity
// never counts as success.
//
// Only this one row changes. Every earlier row keeps its id, its order and its
// bytes, so the next request still matches the provider's cached prompt prefix
// everywhere up to the withdrawn message and forks only at the final message
// block. Nothing here may grow into a rewrite of surrounding history.
func (s *SessionStore) WithdrawUserTurn(ctx context.Context, sessionID string, rowID int64) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("withdraw user turn: session store unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || rowID <= 0 {
		return fmt.Errorf("withdraw user turn: invalid message identity")
	}
	// Read the display content before hiding the row: it is what named the
	// session, and the release below compares against it.
	var content string
	switch err := s.db.QueryRowContext(ctx, withdrawUserTurnSelectSQL.For(dbx.DialectOf(s.db)),
		rowID, sessionID).Scan(&content); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	}
	// The visibility move is a write: it runs in the transaction that holds the
	// write lock, so it cannot slip between two writers the lock orders.
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	moved, err := s.setMessageVisibility(ctx, tx, rowID, messageWithdrawn,
		[]string{messageVisible, messageWithdrawn}, sessionID, "user")
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if !moved {
		if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
			return err
		}
		return fmt.Errorf("withdraw user turn: user transcript row not found")
	}
	return s.releaseWithdrawnSessionTitle(ctx, sessionID, content)
}

// releaseWithdrawnSessionTitle re-derives the session name after a user row
// leaves the transcript. touchSessionFromTurn names a session from its first
// visible user message, so withdrawing that message would otherwise leave the
// text the user took back naming the session in /resume, in the session list and
// in the terminal window title — permanently, if they never send another
// message. A title that does not match the withdrawn text was set from something
// else and is left alone.
func (s *SessionStore) releaseWithdrawnSessionTitle(ctx context.Context, sessionID string, withdrawnContent string) error {
	var current string
	switch err := s.db.QueryRowContext(ctx, sessionTitleForReleaseSQL.For(dbx.DialectOf(s.db)),
		sessionID, s.AgentID()).Scan(&current); {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	if strings.TrimSpace(current) != strings.TrimSpace(generateSessionTitle(withdrawnContent)) {
		return nil
	}
	var next string
	switch err := s.db.QueryRowContext(ctx, firstVisibleUserContentSQL.For(dbx.DialectOf(s.db)),
		sessionID, messageVisible).Scan(&next); {
	case errors.Is(err, sql.ErrNoRows):
		// Nothing visible is left to name the session: fall back to the id,
		// which every title reader already treats as "unnamed".
		return s.SetTitle(ctx, sessionID, sessionID)
	case err != nil:
		return err
	}
	return s.SetTitle(ctx, sessionID, generateSessionTitle(next))
}

func (s *SessionStore) UpdateMessageParts(ctx context.Context, q dbtx, rowID int64, partsJSON string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if rowID <= 0 {
		return fmt.Errorf("invalid message row id")
	}
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	if !json.Valid([]byte(partsJSON)) {
		return fmt.Errorf("invalid parts json")
	}
	// Row ids reach this from elsewhere in the process (compaction hands back a
	// boundary row it read), so ownership is re-derived from the row's own
	// session rather than trusted: this is the one write in the package that is
	// not keyed by a session id, and it must still stay inside the boundary.
	res, err := q.ExecContext(ctx, updateMessagePartsSQL.For(dbx.DialectOf(q)),
		partsJSON, rowID, s.AgentID())
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected > 0 {
		return err
	}
	// Nothing changed: either the row is gone, which callers have always
	// tolerated, or it belongs to another primary agent, which they must not.
	return s.messageRowOwnershipError(ctx, q, rowID)
}

// UpdateMessagePartsIfUnchanged rewrites a message row's parts only while the
// row still holds previousPartsJSON. It is the write a caller that read the row
// first uses: a writer that committed between its read and this write keeps
// its update instead of losing it to a blind overwrite. The report is whether
// this call wrote: true when it did, false when the row changed, is gone or
// belongs to another primary agent — the last of which is still an
// ErrSessionNotOwned error, so a row outside the boundary is not silently
// reported as "changed". On MySQL the driver counts changed rows only (no
// clientFoundRows), so writing bytes identical to the stored ones reports
// false there while SQLite and PostgreSQL report true; every caller here
// changes the bytes, so the three dialects agree for them.
//
// previousPartsJSON is compared byte for byte with the stored column and is
// taken as is: it is the bytes the caller read, never normalized, because the
// comparison is against what the database holds now.
func (s *SessionStore) UpdateMessagePartsIfUnchanged(ctx context.Context, q dbtx, rowID int64, partsJSON, previousPartsJSON string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	if rowID <= 0 {
		return false, fmt.Errorf("invalid message row id")
	}
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	if !json.Valid([]byte(partsJSON)) {
		return false, fmt.Errorf("invalid parts json")
	}
	res, err := q.ExecContext(ctx, updateMessagePartsIfUnchangedSQL.For(dbx.DialectOf(q)),
		partsJSON, rowID, previousPartsJSON, s.AgentID())
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		return true, nil
	}
	return false, s.messageRowOwnershipError(ctx, q, rowID)
}

// UpdateMessageContentAndParts rewrites a message row's body text together
// with its parts: the completion of an assistant row a partial writer stored
// before the response it belongs to was finished. Ownership is re-derived the
// same way UpdateMessageParts derives it.
func (s *SessionStore) UpdateMessageContentAndParts(ctx context.Context, q dbtx, rowID int64, content, partsJSON string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if rowID <= 0 {
		return fmt.Errorf("invalid message row id")
	}
	partsJSON = strings.TrimSpace(partsJSON)
	if partsJSON == "" {
		partsJSON = "[]"
	}
	// Repaired before it is validated: the repair only removes what an engine
	// refuses, so a document it can save is one that parses.
	partsJSON = string(dbx.ValidJSONText([]byte(partsJSON)))
	if !json.Valid([]byte(partsJSON)) {
		return fmt.Errorf("invalid parts json")
	}
	res, err := q.ExecContext(ctx, updateMessageContentAndPartsSQL.For(dbx.DialectOf(q)),
		dbx.ValidText(strings.TrimSpace(content)), partsJSON, rowID, s.AgentID())
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil || affected > 0 {
		return err
	}
	return s.messageRowOwnershipError(ctx, q, rowID)
}

// messageRowOwnershipError reports ErrSessionNotOwned when rowID exists but
// belongs to another primary agent, and nil when there is no such row.
func (s *SessionStore) messageRowOwnershipError(ctx context.Context, q dbtx, rowID int64) error {
	var sessionID string
	err := q.QueryRowContext(ctx, messageRowOwnerSelectSQL.For(dbx.DialectOf(q)), rowID).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.requireOwned(ctx, q, sessionID)
}

// Message visibility. Every transcript loader filters on visibility='visible',
// so any other value hides a row from the display transcript and from the next
// model request while keeping it on disk for inspection. The three hidden
// values stay distinct because an audit read has to tell a mechanical
// transcript repair from a message the user deliberately took back from a row
// a "rewind to before a message" moved aside. A 'rewound' row returns to
// 'visible' when its rewind is undone.
const (
	messageVisible   = "visible"
	messageRepaired  = "repaired"
	messageWithdrawn = "withdrawn"
	messageRewound   = "rewound"
)

// setMessageVisibility is the single writer that moves one owned row between
// visibility values, so the reader contract above is enforced by one statement
// instead of one per reason. from restricts which values the move may start
// from (nil means any); sessionID and role, when non-empty, are additional
// identity predicates the caller requires to match. It reports whether a row
// actually moved, leaving each caller to turn a false into the specific
// not-found/not-owned error it owes its own caller.
func (s *SessionStore) setMessageVisibility(ctx context.Context, q dbtx, rowID int64, to string, from []string, sessionID string, role string) (bool, error) {
	d := dbx.DialectOf(q)
	// matchWhere is the row's identity predicate, numbered from start: the
	// update's SET placeholder takes the first slot, the probe's takes none.
	matchWhere := func(start int) (string, []any) {
		n := start - 1
		next := func() string {
			n++
			return dbx.Placeholder(d, n)
		}
		where := `id=` + next()
		args := []any{rowID}
		if sessionID != "" {
			where += ` AND session_id=` + next()
			args = append(args, sessionID)
		}
		if role != "" {
			where += ` AND role=` + next()
			args = append(args, role)
		}
		if len(from) > 0 {
			where += ` AND visibility IN (` + dbx.Placeholders(d, n+1, len(from)) + `)`
			for _, src := range from {
				n++
				args = append(args, src)
			}
		}
		where += ` AND EXISTS (SELECT 1 FROM fb_sessions s WHERE s.id=fb_messages.session_id AND s.agent_id=` + next() + `)`
		args = append(args, s.AgentID())
		return where, args
	}
	where, whereArgs := matchWhere(2)
	res, err := q.ExecContext(ctx, `UPDATE fb_messages SET visibility=`+dbx.Placeholder(d, 1)+` WHERE `+where,
		append([]any{to}, whereArgs...)...)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected > 0 {
		return true, nil
	}
	// MySQL counts a row whose values do not change as unaffected; the move
	// still matched it, so ask the row itself.
	probeWhere, probeArgs := matchWhere(1)
	var exists int
	if err := q.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS(SELECT 1 FROM fb_messages WHERE `+probeWhere+`) THEN 1 ELSE 0 END`, probeArgs...).Scan(&exists); err != nil {
		return false, err
	}
	return exists == 1, nil
}

// excludeMessageFromTranscript moves a row off the 'transcript' source so it is
// no longer loaded into the model-facing message list, marking it as a repair.
func (s *SessionStore) excludeMessageFromTranscript(ctx context.Context, q dbtx, rowID int64) error {
	if s == nil || s.db == nil {
		return nil
	}
	if rowID <= 0 {
		return fmt.Errorf("invalid message row id")
	}
	moved, err := s.setMessageVisibility(ctx, q, rowID, messageRepaired, nil, "", "")
	if err != nil || moved {
		return err
	}
	return s.messageRowOwnershipError(ctx, q, rowID)
}

// RepairDanglingToolResults makes a session transcript valid to re-send to the
// model by reconciling assistant tool_calls against the tool-result rows that
// answer them, in transcript order. Providers (OpenAI/DeepSeek) enforce two
// reciprocal invariants:
//
//   - "An assistant message with 'tool_calls' must be followed by tool messages
//     responding to each 'tool_call_id'." — a cancelled run or dismissed approval
//     can leave an assistant tool_calls row with no following result.
//   - "Messages with role 'tool' must be a response to a preceding message with
//     'tool_calls'." — an approval resume that re-stitches an already-persisted
//     batch in a different order (the divergent-suffix append in
//     AppendMessageSequence) can leave duplicate or misattached tool-result rows
//     buried mid-history, where no preceding assistant opened that id.
//
// A single order-aware walk repairs both. For each assistant batch we record the
// tool_call ids it declares; a following tool-result row is valid only while its
// id is still open in the current batch — an unopened id (orphan / answer to an
// earlier or duplicate batch) or a second answer to the same id (duplicate) is
// excluded from the transcript. Any non-tool message that reaches the provider
// closes the current batch (rows the model never sees — reasoning blocks,
// compact boundaries — are skipped, since they are not turn boundaries).
// After the walk, each assistant row keeps only the tool_calls actually answered
// by a surviving result; an assistant row left with neither text nor surviving
// tool_calls is excluded. It returns the number of rows changed.
//
// The repair is position-independent and idempotent: it heals a dangling or
// orphaned row whether at the transcript tail or buried mid-history, and a
// second pass over an already-valid transcript changes nothing. Callers should
// run it before reading the transcript for a new turn or a resume.
func (s *SessionStore) RepairDanglingToolResults(ctx context.Context, sessionID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return 0, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	// The walk and the repairs it plans run in one transaction, so a second
	// writer appending to the same tail mid-repair cannot strand rows the
	// walk already judged.
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := s.listTranscriptStoredMessages(ctx, tx, sessionID, 5000)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}

	toolResultID := func(row storedMessage) string {
		if id := strings.TrimSpace(row.ToolStepID); id != "" {
			return id
		}
		_, _, id, _ := ParseMessageParts(row.PartsJSON, row.Content)
		return strings.TrimSpace(id)
	}

	// assistantBatch tracks one assistant tool_calls row and which of its ids end
	// up answered by a surviving (valid, deduplicated) tool-result row.
	type assistantBatch struct {
		row      storedMessage
		answered map[string]struct{}
	}
	var batches []*assistantBatch
	var current *assistantBatch
	open := map[string]struct{}{}
	var invalidToolRows []int64

	for _, row := range rows {
		if !transcriptRowReachesModel(row) {
			// Reasoning blocks and compact boundaries never reach the provider,
			// so they do not close an assistant batch. Treating them as a
			// boundary stripped a call whose answer landed right after them.
			continue
		}
		switch strings.TrimSpace(strings.ToLower(row.Role)) {
		case llm.RoleAssistant:
			_, calls, _, _ := ParseMessageParts(row.PartsJSON, row.Content)
			open = make(map[string]struct{}, len(calls))
			for _, c := range calls {
				if id := strings.TrimSpace(c.ID); id != "" {
					open[id] = struct{}{}
				}
			}
			current = &assistantBatch{row: row, answered: make(map[string]struct{}, len(calls))}
			batches = append(batches, current)
		case llm.RoleTool:
			id := toolResultID(row)
			if _, ok := open[id]; id == "" || current == nil || !ok {
				invalidToolRows = append(invalidToolRows, row.ID)
				continue
			}
			// Consume the id so a duplicate answer in the same batch is treated as
			// an orphan on its next occurrence.
			delete(open, id)
			current.answered[id] = struct{}{}
		default:
			// A user message closes any open assistant batch: ids still open
			// are dangling and their assistant tool_calls get stripped below.
			open = map[string]struct{}{}
			current = nil
		}
	}

	repaired := 0
	for _, rowID := range invalidToolRows {
		if rowID <= 0 {
			continue
		}
		if err := s.excludeMessageFromTranscript(ctx, tx, rowID); err != nil {
			return repaired, err
		}
		repaired++
	}
	for _, batch := range batches {
		stripped, strippedCalls := StripUnansweredToolCalls(batch.row.PartsJSON, batch.answered)
		if !assistantRowStillSendsSomething(batch.row.Content, stripped) {
			// Nothing a provider would accept is left: drop the row. This also
			// heals a row an earlier repair already stripped (strippedCalls is
			// false there) — otherwise a damaged conversation could never be
			// sent again.
			if err := s.excludeMessageFromTranscript(ctx, tx, batch.row.ID); err != nil {
				return repaired, err
			}
			repaired++
			continue
		}
		if !strippedCalls {
			continue
		}
		if err := s.UpdateMessageParts(ctx, tx, batch.row.ID, stripped); err != nil {
			return repaired, err
		}
		repaired++
	}
	if err := tx.Commit(); err != nil {
		return repaired, err
	}
	return repaired, nil
}

// assistantRowStillSendsSomething reports whether an assistant row's surviving
// parts still carry what a provider accepts: text or tool calls. Structural
// parts (the IsMeta marker, a memory citation) are bookkeeping that never
// reaches the wire, so a row left with only those is exactly the message
// providers reject ("Invalid assistant message: content or tool_calls must be
// set").
func assistantRowStillSendsSomething(content, partsJSON string) bool {
	row, _ := ParseMessage(llm.RoleAssistant, content, partsJSON)
	return strings.TrimSpace(llm.TextContent(row.Parts...)) != "" || len(row.ToolCalls) > 0
}

// SessionTitleFromContent exposes the session-title derivation rule (first
// line, truncated to 50 runes) for surfaces that need a provisional display
// title before the store has persisted one — e.g. the stream terminal's
// animated window title during a first turn. Reuse this instead of
// re-implementing the truncation rule.
func SessionTitleFromContent(content string) string {
	return generateSessionTitle(content)
}

// generateSessionTitle creates a concise title from user input.
// All sources use the same rule: first line, truncated to 50 runes.
//
// The text is repaired before the rule runs: a title is a text column, and the
// truncation converts bytes to runes, which turns every invalid byte into its
// own replacement character. Repairing first keeps the name the same text the
// message row holds — one replacement per run — and keeps it storable on an
// engine that refuses the raw bytes.
func generateSessionTitle(content string) string {
	content = dbx.ValidText(strings.TrimSpace(content))
	if content == "" {
		return "New session"
	}

	// Take first line
	if idx := strings.IndexAny(content, "\r\n"); idx > 0 {
		content = content[:idx]
	}

	// Truncate to reasonable length
	const maxLen = 50
	runes := []rune(content)
	if len(runes) > maxLen {
		return string(runes[:maxLen]) + "..."
	}

	return content
}

// ErrCompactBoundaryMoved reports that a checkpoint was refused because the
// session's compaction boundary is no longer the one it was written against:
// another compaction committed a boundary in between, so this one would add a
// second checkpoint for the same window — two cards on the timeline, an orphan
// checkpoint row, and a boundary whose ReplacementHistory no longer matches the
// transcript. The loser writes nothing and must not retry.
var ErrCompactBoundaryMoved = errors.New("compact boundary moved: another compaction wrote a checkpoint first")

// ErrContextResetDuringCompact reports that a checkpoint was refused because
// the session's context was cleared while the compaction was summarizing: the
// boundary would sit after the reset cursor, so the projection would hand the
// model a summary of history the user had just cleared. Nothing is written.
var ErrContextResetDuringCompact = errors.New("compact refused: the context was cleared while summarizing")

// AppendCompactCheckpoint records a compaction checkpoint: the system row that
// carries the summary text and its compact-boundary part, and the session's
// pointer to that row. The three facts are one state change — a row without the
// pointer is a stray summary the next request replays as an ordinary system
// message, and a pointer to a row without its part is a checkpoint every reader
// rejects — so they commit in one transaction or not at all.
//
// expectPreviousBoundaryRowID is the boundary the caller read before it
// summarized (0 = none), checked inside that same transaction: two compactions
// of one session that both read the same predecessor cannot both commit.
// coveredRowID is the newest row the checkpoint summarizes (0 = not declared):
// a context reset at or past it means the user cleared that history while it
// was being summarized, so the checkpoint is refused — also inside the
// transaction, so the reset cursor is read under the write lock the boundary
// write already holds rather than in a read that could precede the clear.
func (s *SessionStore) AppendCompactCheckpoint(ctx context.Context, sessionID string, text string, part CompactBoundaryPart, expectPreviousBoundaryRowID, coveredRowID int64) error {
	if s == nil || s.db == nil {
		return errors.New("append compact checkpoint: session store unavailable")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("append compact checkpoint: empty session id")
	}
	partsJSON := PartsJSONWithCompactPart(text, EncodeCompactBoundaryPart(part))
	if !json.Valid([]byte(partsJSON)) {
		return fmt.Errorf("invalid parts json")
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// The upsert is also the ownership check: it refuses a session another
	// primary agent owns before anything is written.
	if err := s.ensureSession(ctx, tx, sessionID, sessionID, SessionBirth{}); err != nil {
		return err
	}
	// The conditional write. Every dialect serializes writers on this
	// transaction (SQLite takes the write lock at BEGIN, MySQL and PostgreSQL
	// a global one), so reading the boundary here and comparing it with what
	// the caller summarized against is atomic: a compaction that lost the race
	// writes no row and no pointer.
	current, err := s.compactBoundaryRowID(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	if current != expectPreviousBoundaryRowID {
		return ErrCompactBoundaryMoved
	}
	if coveredRowID > 0 {
		resetRowID, err := s.sessionContextResetRowID(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if resetRowID > 0 && resetRowID >= coveredRowID {
			return ErrContextResetDuringCompact
		}
	}
	rowID, err := insertMessage(ctx, tx, messageRow{
		SessionID:  sessionID,
		Role:       "system",
		Visibility: messageVisible,
		Content:    text,
		PartsJSON:  partsJSON,
		CreatedAt:  time.Now().Unix(),
	})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, setCompactBoundarySQL.For(tx.Dialect()),
		rowID, time.Now().Unix(), sessionID, s.AgentID()); err != nil {
		return err
	}
	return tx.Commit()
}

// ForkInto makes target the same conversation as source, in one transaction:
// every message row as stored — tool calls, attachments, compaction
// checkpoints and hidden rows alike — with the session's pointers into them
// (compaction boundary, context reset, first window) moved to the copies, the
// session's project, directory and memory settings, the recorded prompt state
// that keeps the copy's prompt prefix byte-identical to the source's, and the
// event history its transcript replays from. target is a session this agent
// owns that has no messages yet.
func (s *SessionStore) ForkInto(ctx context.Context, sourceID, targetID string) error {
	if s == nil || s.db == nil {
		return errors.New("nil session store")
	}
	sourceID, targetID = strings.TrimSpace(sourceID), strings.TrimSpace(targetID)
	if sourceID == "" || targetID == "" || sourceID == targetID {
		return errors.New("a fork needs a source session and a different target session")
	}
	if err := s.requireOwned(ctx, s.db, sourceID); err != nil {
		return err
	}
	if err := s.Ensure(ctx, targetID, targetID); err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// The fork copies rows as stored — hidden rows, timing and all — through
	// the one insert path, then re-points the copied session's row pointers at
	// the copied rows.
	rows, err := tx.QueryContext(ctx, `SELECT `+messageColumns+`, visibility FROM fb_messages WHERE session_id=`+dbx.Placeholder(dbx.DialectOf(tx), 1)+` ORDER BY id`, sourceID)
	if err != nil {
		return err
	}
	type sourceRow struct {
		id  int64
		row messageRow
	}
	var copied []sourceRow
	for rows.Next() {
		var item sourceRow
		var runID sql.NullString
		var execStart, execFinish, execDuration sql.NullInt64
		if err := rows.Scan(&item.id, &runID, &item.row.Role, &item.row.Content, &item.row.MessageID, &item.row.PartsJSON, &item.row.Model, &item.row.CreatedAt, &item.row.UsageJSON, &item.row.ToolStepID, &item.row.ToolMetaJSON, &execStart, &execFinish, &execDuration, &item.row.Visibility); err != nil {
			_ = rows.Close()
			return err
		}
		item.row.RunID = runID.String
		item.row.SessionID = targetID
		item.row.Exec = execTimingFromColumns(execStart, execFinish, execDuration)
		copied = append(copied, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	copyOf := make(map[int64]int64, len(copied))
	for _, item := range copied {
		row := item.row
		rowID, err := insertMessage(ctx, tx, row)
		if err != nil {
			return err
		}
		copyOf[item.id] = rowID
	}

	var (
		window, memoryMode, memorySource, cwd, gitBranch string
		projectID                                        sql.NullString
		boundary, resetRow                               sql.NullInt64
	)
	if err := tx.QueryRowContext(ctx, forkSessionSelectSQL.For(tx.Dialect()),
		sourceID).Scan(&boundary, &resetRow, &window, &memoryMode, &memorySource, &cwd, &gitBranch, &projectID); err != nil {
		return err
	}
	mapRow := func(v sql.NullInt64) any {
		if !v.Valid || v.Int64 <= 0 {
			return nil
		}
		return copyOf[v.Int64]
	}
	if _, err := tx.ExecContext(ctx, forkSessionUpdateSQL.For(tx.Dialect()),
		mapRow(boundary), mapRow(resetRow), window, memoryMode, memorySource, cwd, gitBranch, projectID.String, time.Now().Unix(), targetID, s.AgentID()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, forkPromptStateSQL.For(tx.Dialect()),
		targetID, sourceID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, forkEventsSQL.For(tx.Dialect()),
		targetID, sourceID); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSessionMessages deletes all transcript turns for a
// This is used by the hard clear implementation (matching claude-code's
// clearConversation semantics) and by the /clear slash command.
func (s *SessionStore) DeleteSessionMessages(ctx context.Context, sessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, deleteSessionMessagesSQL.For(dbx.DialectOf(s.db)), sessionID, s.AgentID())
	return err
}

// DeleteRunMessageRow removes one row from a run's transcript by its id. It
// is how a resent attempt's already-written reasoning rows are withdrawn:
// scoped to the session and the run so a stray id from another conversation
// can never delete anything.
func (s *SessionStore) DeleteRunMessageRow(ctx context.Context, sessionID, runID string, rowID int64) error {
	if s == nil || s.db == nil {
		return nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	runID = strings.TrimSpace(runID)
	if sessionID == "" || runID == "" {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, deleteRunMessageRowSQL.For(dbx.DialectOf(s.db)), rowID, sessionID, runID)
	return err
}

// SetSessionContextResetToLatest advances the session's context-reset cursor to
// the latest transcript row id. Rows with id <= the cursor are retained on disk
// (and remain fully replayable via ListAllMessages) but are excluded from the
// model-context projection readers. This implements "clear context" without
// deleting any history. It Ensures the session row exists first so /resume and
// `forebrain resume <id>` keep finding the session, and returns the new cursor.
func (s *SessionStore) SetSessionContextResetToLatest(ctx context.Context, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return 0, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	if err := s.Ensure(ctx, sessionID, sessionID); err != nil {
		return 0, err
	}
	latest, err := s.LastTranscriptRowID(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	now := time.Now().Unix()
	if _, err := dbx.Exec(ctx, s.db, setContextResetSQL.For(dbx.DialectOf(s.db)),
		latest, now, sessionID, s.AgentID()); err != nil {
		return 0, err
	}
	return latest, nil
}

// sessionContextResetRowID returns the session's context-reset cursor (0 when
// never cleared). Rows with id <= the cursor are excluded from the model
// context projection.
func (s *SessionStore) sessionContextResetRowID(ctx context.Context, q dbtx, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	var rowID sql.NullInt64
	err := q.QueryRowContext(ctx, contextResetSelectSQL.For(dbx.DialectOf(q)), sessionID).Scan(&rowID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if rowID.Int64 < 0 {
		return 0, nil
	}
	return rowID.Int64, nil
}

// SessionContextResetRowID returns the session's context-reset cursor (0 when
// never cleared), as read by the model-context projection: rows with id <= the
// cursor are outside the context. A compaction that started before a clear
// reads it before committing its checkpoint, so a checkpoint summarizing
// history the user has since cleared never becomes the model context.
func (s *SessionStore) SessionContextResetRowID(ctx context.Context, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return 0, err
	}
	return s.sessionContextResetRowID(ctx, s.db, sessionID)
}

// modelContextFloor computes the row-id floor for model-context projection. It
// combines the compaction boundary with the context-reset cursor and returns:
//   - floor: rows with id > floor are the active model context (used when the
//     compaction projection does not apply).
//   - boundaryID: the compaction boundary row id (0 when none).
//   - useProjection: true when the compact checkpoint projection should be
//     applied (i.e. a checkpoint is the active floor and no later clear
//     superseded it). When a context reset happened at or after the compaction
//     boundary, the projection is skipped and simple id > floor filtering is
//     used, yielding an empty active context immediately after a fresh clear.
func (s *SessionStore) modelContextFloor(ctx context.Context, q dbtx, sessionID string) (floor int64, boundaryID int64, useProjection bool, err error) {
	boundaryID, err = s.compactBoundaryRowID(ctx, q, sessionID)
	if err != nil {
		return 0, 0, false, err
	}
	if boundaryID > 0 {
		row, ok, loadErr := s.loadStoredMessageByRowID(ctx, q, boundaryID)
		if loadErr != nil {
			return 0, 0, false, loadErr
		}
		part, isCheckpoint := ParseCompactBoundaryPart(row.PartsJSON)
		if !ok || !isCheckpoint || len(part.ReplacementHistory) == 0 {
			// An invalid pointer cannot become an active checkpoint. Falling back
			// to the unprojected transcript is the safe choice, but it is also
			// indistinguishable from "never compacted": the session silently
			// re-reads its whole history, and the auto-compact check keeps firing
			// on every turn. Log at ERROR to make a persisted-but-unusable
			// checkpoint diagnosable instead of showing up only as unexplained
			// token spend or repeated compaction triggers.
			slog.Error("compact boundary is not a usable checkpoint; falling back to full transcript",
				"session", sessionID,
				"boundary_row_id", boundaryID,
				"row_found", ok,
				"is_checkpoint", isCheckpoint,
				"replacement_history_len", len(part.ReplacementHistory))
			boundaryID = 0
		}
	}
	resetID, err := s.sessionContextResetRowID(ctx, q, sessionID)
	if err != nil {
		return 0, 0, false, err
	}
	floor = boundaryID
	if resetID > floor {
		floor = resetID
	}
	// The checkpoint projection only applies when the compact boundary is the
	// active floor. A later
	// clear (resetID >= boundaryID) supersedes it: the model context is simply
	// everything after the reset cursor.
	useProjection = boundaryID > 0 && boundaryID > resetID
	return floor, boundaryID, useProjection, nil
}

func (s *SessionStore) compactBoundaryRowID(ctx context.Context, q dbtx, sessionID string) (int64, error) {
	if s == nil || s.db == nil {
		return 0, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return 0, nil
	}
	var v sql.NullInt64
	err := q.QueryRowContext(ctx, compactBoundarySelectSQL.For(dbx.DialectOf(q)), sessionID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !v.Valid || v.Int64 <= 0 {
		return 0, nil
	}
	return v.Int64, nil
}

// SessionPromptState returns one frozen piece of a session's prompt prefix, and
// whether it has been frozen at all. An empty frozen value is a real value: a
// session whose skill set is empty freezes an empty catalog, and must not
// re-render one on every request.
func (s *SessionStore) SessionPromptState(ctx context.Context, sessionID, key string) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, nil
	}
	sessionID, key = strings.TrimSpace(sessionID), strings.TrimSpace(key)
	if sessionID == "" || key == "" {
		return "", false, nil
	}
	var value string
	err := s.db.QueryRowContext(ctx, sessionPromptStateSelectSQL.For(dbx.DialectOf(s.db)),
		sessionID, key,
	).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// FreezeSessionPromptState stores candidate as this session's value for key and
// returns the value that is now frozen — which is the one already there when
// another request of the same session won the race. First write wins, because
// the value that is already on the wire is the one the provider cached.
//
// The second return says whether the value is actually frozen. A session row
// that does not exist stores nothing — prompt state belongs to a session, and a
// run without one has nothing to stay identical across — and the caller is told
// so, because a caller that mistook the returned candidate for a frozen value
// would render a fresh one on every single request and re-bill its whole cached
// prefix each time. Such a caller must fall back to a freeze of its own.
func (s *SessionStore) FreezeSessionPromptState(ctx context.Context, sessionID, key, candidate string) (string, bool, error) {
	if s == nil || s.db == nil {
		return candidate, false, nil
	}
	sessionID, key = strings.TrimSpace(sessionID), strings.TrimSpace(key)
	if sessionID == "" || key == "" {
		return candidate, false, nil
	}
	if _, err := dbx.Exec(ctx, s.db, freezeSessionPromptStateSQL.For(dbx.DialectOf(s.db)),
		sessionID, key, candidate, time.Now().Unix(), sessionID, s.AgentID(),
	); err != nil {
		return "", false, err
	}
	frozen, ok, err := s.SessionPromptState(ctx, sessionID, key)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return candidate, false, nil
	}
	return frozen, true, nil
}

// SessionPromptStateRow is one prompt-state row with its key, so a prefix
// listing can tell the rows of a family apart.
type SessionPromptStateRow struct {
	Key       string
	Value     string
	UpdatedAt int64
}

// ListSessionPromptStateByPrefix returns the prompt-state rows whose key
// starts with prefix, ordered by key. The prefix is matched literally: `%`
// and `_` in it are data, not wildcards.
func (s *SessionStore) ListSessionPromptStateByPrefix(ctx context.Context, sessionID, prefix string) ([]SessionPromptStateRow, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID, prefix = strings.TrimSpace(sessionID), strings.TrimSpace(prefix)
	if sessionID == "" || prefix == "" {
		return []SessionPromptStateRow{}, nil
	}
	var b strings.Builder
	for _, r := range prefix {
		switch r {
		case '\\', '%', '_':
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('%')
	rows, err := s.db.QueryContext(ctx, sessionPromptStatePrefixSQL.For(dbx.DialectOf(s.db)), sessionID, b.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionPromptStateRow, 0, 4)
	for rows.Next() {
		var row SessionPromptStateRow
		if err := rows.Scan(&row.Key, &row.Value, &row.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// FreezeSessionPromptStateWithManifest freezes a session's prompt-state value
// and a sibling row (the manifest that documents what the value injected) in
// one transaction: both land or neither does. The freeze semantics are
// FreezeSessionPromptState's — first write wins, and the sibling is written
// only by the request whose value actually won, so the manifest always
// describes the bytes that are on the wire.
func (s *SessionStore) FreezeSessionPromptStateWithManifest(ctx context.Context, sessionID, key, candidate, manifestKey, manifestValue string) (string, bool, error) {
	if s == nil || s.db == nil {
		return candidate, false, nil
	}
	sessionID, key = strings.TrimSpace(sessionID), strings.TrimSpace(key)
	manifestKey = strings.TrimSpace(manifestKey)
	if sessionID == "" || key == "" {
		return candidate, false, nil
	}
	tx, err := dbx.BeginTx(ctx, s.db, nil)
	if err != nil {
		return "", false, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(ctx, freezeSessionPromptStateSQL.For(tx.Dialect()),
		sessionID, key, candidate, time.Now().Unix(), sessionID, s.AgentID(),
	); err != nil {
		return "", false, err
	}
	frozen, ok, err := s.sessionPromptStateInTx(ctx, tx, sessionID, key)
	if err != nil {
		return "", false, err
	}
	if ok && frozen == candidate && manifestKey != "" {
		if _, err := tx.ExecContext(ctx, freezeSessionPromptStateSQL.For(tx.Dialect()),
			sessionID, manifestKey, manifestValue, time.Now().Unix(), sessionID, s.AgentID(),
		); err != nil {
			// A failed manifest write fails the freeze: the caller re-renders
			// next request instead of carrying an instruction whose provenance
			// never landed.
			return "", false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", false, err
	}
	committed = true
	if !ok {
		return candidate, false, nil
	}
	return frozen, true, nil
}

// sessionPromptStateInTx reads one prompt-state row inside a transaction.
func (s *SessionStore) sessionPromptStateInTx(ctx context.Context, q dbtx, sessionID, key string) (string, bool, error) {
	var value string
	err := q.QueryRowContext(ctx, sessionPromptStateSelectSQL.For(dbx.DialectOf(q)), sessionID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SessionModelSelection is one session's own effective primary-model choice.
// ModelID names the fb_llm_models row the session runs on; empty is a row
// written before model ids existed, which readers resolve by provider+model.
// Effort is the concrete pinned value; empty means explicitly no effort, never
// "re-read the file next time".
type SessionModelSelection struct {
	ModelID  string
	Provider string
	Model    string
	Effort   string
}

// sessionModelStampSQL is the updated_at value every write to
// fb_session_model_state uses: the wall clock in milliseconds, lifted to one
// past the table's current maximum when a write would otherwise share a
// millisecond with an existing row. "Most recently used"
// (LatestSessionModelSelection) is an order, so the value it orders by must be
// total: without this, two writes inside one millisecond — or a save and a
// touch — leave the newest row to the storage engine's pick. The lift runs
// inside the writing statement, so SQLite's write lock makes it atomic across
// processes sharing the file. fb_session_model_state is STRICT, WITHOUT ROWID
// (there is no rowid to break ties with), and it holds one small row per
// session, so the scan behind MAX is cheaper than an index would be to
// maintain.
const sessionModelStampSQL = `MAX(?, COALESCE((SELECT MAX(updated_at) FROM fb_session_model_state), 0) + 1)`

// SaveSessionModelSelection stores sel as the session's model choice,
// last-write-wins. It reports stored=false, without error, when the session
// row does not exist: model state belongs to a conversation, and there is
// nothing to pin for one that was never created.
func (s *SessionStore) SaveSessionModelSelection(
	ctx context.Context, sessionID string, sel SessionModelSelection,
) (stored bool, err error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	sel.ModelID = strings.TrimSpace(sel.ModelID)
	sel.Provider = strings.TrimSpace(sel.Provider)
	sel.Model = strings.TrimSpace(sel.Model)
	sel.Effort = strings.TrimSpace(sel.Effort)
	if sessionID == "" {
		return false, nil
	}
	if sel.Provider == "" || sel.Model == "" {
		return false, fmt.Errorf("session model selection requires a provider and a model")
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return false, err
	}
	res, err := dbx.Exec(ctx, s.db, saveSessionModelSelectionSQL(dbx.DialectOf(s.db)),
		// Milliseconds for the wall clock, lifted past the table's maximum
		// when needed: updated_at orders "most recently used", so two writes
		// inside one millisecond must still order by the later one.
		sessionID, sel.Provider, sel.Model, sel.Effort, sel.ModelID, time.Now().UnixMilli(), sessionID, s.AgentID(),
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// SessionModelSelection returns the session's stored model choice, and false
// when it has none (or the session belongs to another primary agent, which is
// the same answer as not existing).
func (s *SessionStore) SessionModelSelection(
	ctx context.Context, sessionID string,
) (SessionModelSelection, bool, error) {
	if s == nil || s.db == nil {
		return SessionModelSelection{}, false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SessionModelSelection{}, false, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return SessionModelSelection{}, false, err
	}
	var sel SessionModelSelection
	err := s.db.QueryRowContext(ctx, sessionModelSelectionSelectSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), sessionID,
	).Scan(&sel.Provider, &sel.Model, &sel.Effort, &sel.ModelID)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionModelSelection{}, false, nil
	}
	if err != nil {
		return SessionModelSelection{}, false, err
	}
	return sel, true, nil
}

// errMediaKindRequired is the refusal to file a record under no media kind at
// all: the column is part of the key, so an empty one would either overwrite
// another kind's row or sit where nothing reads it, and a provider refusal
// silently filed as the wrong kind is worse than a refusal nobody remembered.
var errMediaKindRequired = errors.New("state: a media refusal needs the media kind it is about")

// RecordMediaRefusal remembers that this session's model refused one kind of
// media, so the next request that would carry that kind is withheld instead of
// sent to be refused again. Coarse on purpose: the provider's refusal never
// says which file it meant, so the fact recorded is "this conversation, this
// provider+model, cannot take this kind".
//
// An empty session, provider or model is not an error: there is no identity to
// file it under, and this record only ever saves a wasted request — it is never
// the reason a turn is refused (the request's own content decides that). The
// write is last-write-wins on (session_id, provider, model, media), so a second
// refusal of the same kind refreshes the reason rather than growing the table,
// while another kind's row is left alone.
func (s *SessionStore) RecordMediaRefusal(ctx context.Context, sessionID, provider, model, media, reason string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	media = strings.TrimSpace(media)
	if sessionID == "" || provider == "" || model == "" {
		return nil
	}
	if media == "" {
		return errMediaKindRequired
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return err
	}
	_, err := dbx.Exec(ctx, s.db, recordMediaRefusalSQL.For(dbx.DialectOf(s.db)),
		sessionID, provider, model, media, mediaRefusalReason(reason), time.Now().Unix(), sessionID, s.AgentID(),
	)
	return err
}

// MediaRefusal returns the recorded reason for this session on this exact
// provider+model and this kind of media, and false when there is none. A
// session that belongs to another primary agent is an error, exactly as the
// model-selection read reports it — the record is that tenant's. The lookup is
// keyed by the model in force, so switching model is the recovery: nothing is
// deleted, the refusal simply does not apply to the new model.
func (s *SessionStore) MediaRefusal(
	ctx context.Context, sessionID, provider, model, media string,
) (string, bool, error) {
	if s == nil || s.db == nil {
		return "", false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	media = strings.TrimSpace(media)
	if sessionID == "" || provider == "" || model == "" {
		return "", false, nil
	}
	if media == "" {
		return "", false, errMediaKindRequired
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return "", false, err
	}
	var reason string
	err := s.db.QueryRowContext(ctx, mediaRefusalSelectSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), sessionID, provider, model, media,
	).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return reason, true, nil
}

// MediaRefusals returns every kind of media this session's model refused, each
// with the reason it gave, in one lookup: it is what a caller that has to
// decide what a conversation may still send asks, and the table holds at most
// one row per kind. A session that belongs to another primary agent is an
// error, exactly as MediaRefusal reports it.
func (s *SessionStore) MediaRefusals(
	ctx context.Context, sessionID, provider, model string,
) (map[string]string, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if sessionID == "" || provider == "" || model == "" {
		return nil, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, mediaRefusalsSelectSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), sessionID, provider, model,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refused map[string]string
	for rows.Next() {
		var media, reason string
		if err := rows.Scan(&media, &reason); err != nil {
			return nil, err
		}
		if refused == nil {
			refused = map[string]string{}
		}
		refused[media] = reason
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return refused, nil
}

// mediaRefusalReason folds a provider's sentence into the one line the record
// keeps: whitespace collapsed, and cut at the same 200 characters pkg/llm
// bounds it to, so a stored reason is safe to embed in a prompt-adjacent
// sentence on any surface.
func mediaRefusalReason(reason string) string {
	flat := strings.Join(strings.Fields(reason), " ")
	if len(flat) <= 200 {
		return flat
	}
	cut := 200
	for cut > 0 && flat[cut]&0xC0 == 0x80 {
		cut--
	}
	return strings.TrimSpace(flat[:cut]) + "…"
}

// CopySessionModelSelection copies the source session's stored model choice
// onto the target session, overwriting whatever the target held. Both sides
// must belong to this primary agent: the source is checked by ownership, the
// target by an agent-scoped existence check, so a missing target is rejected
// by policy instead of surfacing as a raw foreign-key error. It reports
// copied=false when the source has no model row — a fork of a session that
// never pinned a model inherits nothing, which the caller resolves from the
// live runner before copying.
func (s *SessionStore) CopySessionModelSelection(
	ctx context.Context, sourceSessionID, targetSessionID string,
) (copied bool, err error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	sourceSessionID = strings.TrimSpace(sourceSessionID)
	targetSessionID = strings.TrimSpace(targetSessionID)
	if sourceSessionID == "" || targetSessionID == "" || sourceSessionID == targetSessionID {
		return false, nil
	}
	if err := s.requireOwned(ctx, s.db, sourceSessionID); err != nil {
		return false, err
	}
	var target int
	if err := s.db.QueryRowContext(ctx, sessionExistsForCopySQL.For(dbx.DialectOf(s.db)),
		targetSessionID, s.AgentID(),
	).Scan(&target); err != nil {
		return false, err
	}
	if target != 1 {
		return false, fmt.Errorf("%w: %s", ErrSessionNotOwned, targetSessionID)
	}
	// The SELECT ends with a WHERE clause on purpose: SQLite binds ON
	// CONFLICT to the upsert only then; without it the statement is a syntax
	// error.
	res, err := dbx.Exec(ctx, s.db, copySessionModelSelectionSQL(dbx.DialectOf(s.db)),
		targetSessionID, time.Now().UnixMilli(), sourceSessionID, s.AgentID(),
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// LatestSessionModelSelection returns the newest model row among this
// primary agent's own conversation and workshop sessions — the "most
// recently used" model a new session should start on (D6/D7/D8: by agent,
// across projects and surfaces; scheduled fires, channel conversations and
// subagent workers hold no row in this set and never count). Every write
// stamps updated_at strictly increasing, so the newest row is the one written
// last. This table carries no index beyond its
// primary key, so the read costs one scan of a table holding one small row
// per session; it never touches fb_messages. Rows with the same updated_at —
// written by a build that stamped in seconds, copied in by a migration, or
// seeded by hand — are ordered by session id: same-value rows pick by session
// id, deterministically — a stable pick, not a claim about which write came
// first.
func (s *SessionStore) LatestSessionModelSelection(ctx context.Context) (SessionModelSelection, bool, error) {
	if s == nil || s.db == nil {
		return SessionModelSelection{}, false, nil
	}
	var sel SessionModelSelection
	err := s.db.QueryRowContext(ctx, latestSessionModelSelectionSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), SessionSourceConversation, SessionSourceWorkshop,
	).Scan(&sel.Provider, &sel.Model, &sel.Effort, &sel.ModelID)
	if errors.Is(err, sql.ErrNoRows) {
		return SessionModelSelection{}, false, nil
	}
	if err != nil {
		return SessionModelSelection{}, false, err
	}
	return sel, true, nil
}

// TouchSessionModelSelection refreshes one session row's updated_at without
// touching its provider/model/effort — the every-turn half of "the row is
// what the session actually uses": a turn that runs on the stored model
// makes that row the agent's most recently used one. Scoped to this agent's
// own sessions; a missing row is a quiet no-op (nothing to touch).
func (s *SessionStore) TouchSessionModelSelection(ctx context.Context, sessionID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	_, err := dbx.Exec(ctx, s.db, touchSessionModelSelectionSQL(dbx.DialectOf(s.db)),
		time.Now().UnixMilli(), sessionID, s.AgentID(), SessionSourceConversation, SessionSourceWorkshop,
	)
	return err
}

// SessionFactsForModelDefault reports what the new-session default needs to
// know about one session: its source (the D8 scope — only conversations and
// workshops take part) and whether it has ever produced model output (a
// non-user row). At the run entry the surface has already persisted the
// current turn's user message, so "holds a message" cannot tell a new session
// from an old one — but a session that has run a turn always has an assistant
// or tool row, and a brand-new session has nothing but user rows: that is the
// discriminator. A session with no output row adopts the most recently used
// model on its first turn; one with output but no model row is older than the
// model-state table and gets its actually used model written as its row
// instead (D9a).
func (s *SessionStore) SessionFactsForModelDefault(ctx context.Context, sessionID string) (source string, hasRunATurn bool, err error) {
	if s == nil || s.db == nil {
		return "", false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", false, nil
	}
	err = s.db.QueryRowContext(ctx, sessionFactsForModelDefaultSQL.For(dbx.DialectOf(s.db)),
		sessionID,
	).Scan(&source, &hasRunATurn)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return source, hasRunATurn, nil
}

// Session-preset sources, the "who set this row" half of
// fb_session_permission_state. Backend and logs only — never a surface label.
const (
	// SessionPresetSourceDefault marks the row a session was born with: the
	// global approval preset copied in at creation (plan 203 §2b). It is what
	// tells an untouched session apart from one somebody chose for.
	SessionPresetSourceDefault = "default"
	// SessionPresetSourcePicker is a deliberate choice in a preset picker
	// (web dropdown, /permissions).
	SessionPresetSourcePicker = "picker"
	// SessionPresetSourceYolo marks the row a --yolo process wrote for the
	// session it is running, so the full-access effect outlives the flag.
	SessionPresetSourceYolo = "yolo"
	// SessionPresetSourceObserved marks a row inferred from history: the
	// session's tool results carry the YOLO bypass marker, so it is recorded
	// as full-access instead of re-inferring on every read.
	SessionPresetSourceObserved = "observed"
)

// SessionPresetWorkspaceWrite is the preset id a session is born with when the
// install has no global preset of its own. It is the same wire value
// pkg/config's ApprovalPresetWorkspaceWrite holds; it is repeated here because
// this package stores the row and must not import the configuration to name a
// default it writes on its own.
const SessionPresetWorkspaceWrite = "workspace_write"

// SaveSessionPermissionPreset stores the approval preset one session runs
// under, last-write-wins, the persistence twin of the in-process session
// update. source is one of the SessionPresetSource* constants.
//
// A session with no row yet — a terminal conversation before its first
// message — has nowhere to store the choice, so it is held until the session
// is born and becomes the row it is born with, in place of the global default
// (ensureSession). stored stays false: nothing is in the table yet.
func (s *SessionStore) SaveSessionPermissionPreset(
	ctx context.Context, sessionID, presetID, source string,
) (stored bool, err error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	presetID = strings.TrimSpace(presetID)
	if sessionID == "" || presetID == "" {
		return false, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return false, err
	}
	res, err := dbx.Exec(ctx, s.db, saveSessionPermissionPresetSQL.For(dbx.DialectOf(s.db)),
		sessionID, presetID, source, time.Now().UnixMilli(), sessionID, s.AgentID(),
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if affected == 0 {
		s.holdBirthPreset(sessionID, bornSessionPreset{preset: presetID, source: source})
		return false, nil
	}
	s.takeBirthPreset(sessionID)
	return true, nil
}

// bornSessionPreset is a preset chosen for a session that has no row yet.
type bornSessionPreset struct {
	preset string
	source string
}

func (s *SessionStore) holdBirthPreset(sessionID string, p bornSessionPreset) {
	s.birthPresetsMu.Lock()
	defer s.birthPresetsMu.Unlock()
	if s.birthPresets == nil {
		s.birthPresets = map[string]bornSessionPreset{}
	}
	s.birthPresets[sessionID] = p
}

// takeBirthPreset removes and returns the preset held for a session.
func (s *SessionStore) takeBirthPreset(sessionID string) (bornSessionPreset, bool) {
	s.birthPresetsMu.Lock()
	defer s.birthPresetsMu.Unlock()
	p, ok := s.birthPresets[sessionID]
	if ok {
		delete(s.birthPresets, sessionID)
	}
	return p, ok
}

// SessionPermissionPreset returns the session's stored approval preset, its
// source and the row's updated_at (the caller's skip-if-unchanged stamp), and
// false when it has none (or the session belongs to another primary agent,
// which is the same answer as not existing).
func (s *SessionStore) SessionPermissionPreset(
	ctx context.Context, sessionID string,
) (presetID, source string, updatedAt int64, stored bool, err error) {
	if s == nil || s.db == nil {
		return "", "", 0, false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", "", 0, false, nil
	}
	if err := s.requireOwned(ctx, s.db, sessionID); err != nil {
		return "", "", 0, false, err
	}
	err = s.db.QueryRowContext(ctx, sessionPermissionPresetSelectSQL.For(dbx.DialectOf(s.db)),
		s.AgentID(), sessionID,
	).Scan(&presetID, &source, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", 0, false, nil
	}
	if err != nil {
		return "", "", 0, false, err
	}
	return presetID, source, updatedAt, true, nil
}

// CopySessionPermissionPreset copies the source session's stored approval
// preset onto the target, the /fork half of preset inheritance (/new starts
// fresh on purpose). No row on the source copies nothing.
func (s *SessionStore) CopySessionPermissionPreset(
	ctx context.Context, sourceSessionID, targetSessionID string,
) (copied bool, err error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	sourceSessionID = strings.TrimSpace(sourceSessionID)
	targetSessionID = strings.TrimSpace(targetSessionID)
	if sourceSessionID == "" || targetSessionID == "" || sourceSessionID == targetSessionID {
		return false, nil
	}
	if err := s.requireOwned(ctx, s.db, sourceSessionID); err != nil {
		return false, err
	}
	var target int
	if err := s.db.QueryRowContext(ctx, sessionExistsForCopySQL.For(dbx.DialectOf(s.db)),
		targetSessionID, s.AgentID(),
	).Scan(&target); err != nil {
		return false, err
	}
	if target != 1 {
		return false, fmt.Errorf("%w: %s", ErrSessionNotOwned, targetSessionID)
	}
	// The SELECT ends with a WHERE clause on purpose: SQLite binds ON
	// CONFLICT to the upsert only then; without it the statement is a syntax
	// error.
	res, err := dbx.Exec(ctx, s.db, copySessionPermissionPresetSQL.For(dbx.DialectOf(s.db)),
		targetSessionID, time.Now().UnixMilli(), sourceSessionID, s.AgentID(),
	)
	if err != nil {
		return false, err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// SessionLastToolResultBypassedApprovals reports whether the session's newest
// tool result carries the YOLO bypass marker — the read half of lazy
// inference for sessions that ran under --yolo before presets were persisted.
// One row, newest first; sessions with no tool result answer false.
func (s *SessionStore) SessionLastToolResultBypassedApprovals(
	ctx context.Context, sessionID string,
) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	var content string
	err := s.db.QueryRowContext(ctx, lastToolResultContentSQL.For(dbx.DialectOf(s.db)),
		sessionID,
	).Scan(&content)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.Contains(content, `"approval_bypassed_by_yolo":true`), nil
}
