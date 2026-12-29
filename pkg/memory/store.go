package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

// The memory store's statements. Every row is tenant data, so every statement
// carries the owning agent; the upsert of a stage-one output conflicts on the
// thread, which is that table's primary key.
//
// The stage-one upsert's DO UPDATE is guarded: a row whose extraction is not
// newer, or that belongs to another tenant, must not be replaced. MySQL has no
// WHERE on its upsert, so the guard becomes one IF per assigned column — when
// it is false every column is assigned its own value, which is what SQLite's
// skipped update does.
var (
	memThreadProjectTypeSQL = dbx.SQL{
		SQLite:   `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		MySQL:    `SELECT project_type FROM fb_sessions WHERE id=? AND agent_id=?`,
		Postgres: `SELECT project_type FROM fb_sessions WHERE id=$1 AND agent_id=$2`,
	}
	memThreadModeSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=?`,
		Postgres: `UPDATE fb_sessions SET memory_mode=$1 WHERE id=$2 AND agent_id=$3`,
	}
	memThreadModeUnlessPollutedSQL = dbx.SQL{
		SQLite:   `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=? AND memory_mode<>?`,
		MySQL:    `UPDATE fb_sessions SET memory_mode=? WHERE id=? AND agent_id=? AND memory_mode<>?`,
		Postgres: `UPDATE fb_sessions SET memory_mode=$1 WHERE id=$2 AND agent_id=$3 AND memory_mode<>$4`,
	}
	memStage1UpsertSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_memory_stage1_outputs(
		thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at,
		usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at, last_message_row_id
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON CONFLICT(thread_id) DO UPDATE SET
		agent_id=excluded.agent_id,
		project_key=excluded.project_key,
		source_updated_at=excluded.source_updated_at,
		raw_memory=excluded.raw_memory,
		rollout_summary=excluded.rollout_summary,
		rollout_slug=excluded.rollout_slug,
		generated_at=excluded.generated_at,
		last_message_row_id=excluded.last_message_row_id
	WHERE excluded.source_updated_at>=fb_memory_stage1_outputs.source_updated_at
	  AND fb_memory_stage1_outputs.agent_id=excluded.agent_id`,
		MySQL: `INSERT INTO fb_memory_stage1_outputs(
		thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at,
		usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at, last_message_row_id
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)
	ON DUPLICATE KEY UPDATE
		agent_id=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(agent_id), fb_memory_stage1_outputs.agent_id),
		project_key=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(project_key), fb_memory_stage1_outputs.project_key),
		source_updated_at=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(source_updated_at), fb_memory_stage1_outputs.source_updated_at),
		raw_memory=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(raw_memory), fb_memory_stage1_outputs.raw_memory),
		rollout_summary=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(rollout_summary), fb_memory_stage1_outputs.rollout_summary),
		rollout_slug=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(rollout_slug), fb_memory_stage1_outputs.rollout_slug),
		generated_at=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(generated_at), fb_memory_stage1_outputs.generated_at),
		last_message_row_id=IF(VALUES(source_updated_at)>=fb_memory_stage1_outputs.source_updated_at AND fb_memory_stage1_outputs.agent_id=VALUES(agent_id), VALUES(last_message_row_id), fb_memory_stage1_outputs.last_message_row_id)`,
		Postgres: `INSERT INTO fb_memory_stage1_outputs(
		thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at,
		usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at, last_message_row_id
	) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
	ON CONFLICT(thread_id) DO UPDATE SET
		agent_id=excluded.agent_id,
		project_key=excluded.project_key,
		source_updated_at=excluded.source_updated_at,
		raw_memory=excluded.raw_memory,
		rollout_summary=excluded.rollout_summary,
		rollout_slug=excluded.rollout_slug,
		generated_at=excluded.generated_at,
		last_message_row_id=excluded.last_message_row_id
	WHERE excluded.source_updated_at>=fb_memory_stage1_outputs.source_updated_at
	  AND fb_memory_stage1_outputs.agent_id=excluded.agent_id`,
	}
	memStage1SelectionSQL = dbx.SQL{
		SQLite:   `SELECT selected_for_phase2, project_key FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		MySQL:    `SELECT selected_for_phase2, project_key FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		Postgres: `SELECT selected_for_phase2, project_key FROM fb_memory_stage1_outputs WHERE thread_id=$1 AND agent_id=$2`,
	}
	memStage1DeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		MySQL:    `DELETE FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		Postgres: `DELETE FROM fb_memory_stage1_outputs WHERE thread_id=$1 AND agent_id=$2`,
	}
	memStage1JobDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		MySQL:    `DELETE FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		Postgres: `DELETE FROM fb_memory_jobs WHERE kind=$1 AND job_key=$2 AND agent_id=$3`,
	}
	memStage1OutputSQL = dbx.SQL{
		SQLite: `SELECT thread_id, project_key, source_updated_at, raw_memory, rollout_summary,
		rollout_slug, generated_at, usage_count, last_usage, selected_for_phase2, last_message_row_id
	FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		MySQL: `SELECT thread_id, project_key, source_updated_at, raw_memory, rollout_summary,
		rollout_slug, generated_at, usage_count, last_usage, selected_for_phase2, last_message_row_id
	FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`,
		Postgres: `SELECT thread_id, project_key, source_updated_at, raw_memory, rollout_summary,
		rollout_slug, generated_at, usage_count, last_usage, selected_for_phase2, last_message_row_id
	FROM fb_memory_stage1_outputs WHERE thread_id=$1 AND agent_id=$2`,
	}
	memJobCloseOwnedSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,last_error=NULL,last_success_watermark=input_watermark
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,last_error=NULL,last_success_watermark=input_watermark
		WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,last_error=NULL,last_success_watermark=input_watermark
		WHERE kind=$3 AND job_key=$4 AND agent_id=$5 AND status=$6 AND ownership_token=$7`,
	}
	memStage1WatermarkSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, last_message_row_id=?
			WHERE thread_id=? AND agent_id=?`,
		MySQL: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, last_message_row_id=?
			WHERE thread_id=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_stage1_outputs SET source_updated_at=$1, last_message_row_id=$2
			WHERE thread_id=$3 AND agent_id=$4`,
	}
	memStage1Phase2InputSQL = dbx.SQL{
		SQLite: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.raw_memory, o.rollout_summary,
		o.rollout_slug, o.generated_at, o.usage_count, o.last_usage, o.selected_for_phase2,
		o.selected_for_phase2_source_updated_at, s.cwd, s.git_branch
	FROM fb_memory_stage1_outputs AS o
	JOIN fb_sessions AS s ON s.id=o.thread_id
	WHERE o.agent_id=? AND s.agent_id=? AND o.project_key=?
	  AND s.memory_mode=? AND (TRIM(o.raw_memory)<>'' OR TRIM(o.rollout_summary)<>'')
	  AND COALESCE(o.last_usage, o.source_updated_at)>=?
	ORDER BY o.usage_count DESC,
		COALESCE(o.last_usage,o.source_updated_at) DESC,
		o.source_updated_at DESC, o.thread_id DESC
	LIMIT ?`,
		MySQL: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.raw_memory, o.rollout_summary,
		o.rollout_slug, o.generated_at, o.usage_count, o.last_usage, o.selected_for_phase2,
		o.selected_for_phase2_source_updated_at, s.cwd, s.git_branch
	FROM fb_memory_stage1_outputs AS o
	JOIN fb_sessions AS s ON s.id=o.thread_id
	WHERE o.agent_id=? AND s.agent_id=? AND o.project_key=?
	  AND s.memory_mode=? AND (TRIM(o.raw_memory)<>'' OR TRIM(o.rollout_summary)<>'')
	  AND COALESCE(o.last_usage, o.source_updated_at)>=?
	ORDER BY o.usage_count DESC,
		COALESCE(o.last_usage,o.source_updated_at) DESC,
		o.source_updated_at DESC, o.thread_id DESC
	LIMIT ?`,
		Postgres: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.raw_memory, o.rollout_summary,
		o.rollout_slug, o.generated_at, o.usage_count, o.last_usage, o.selected_for_phase2,
		o.selected_for_phase2_source_updated_at, s.cwd, s.git_branch
	FROM fb_memory_stage1_outputs AS o
	JOIN fb_sessions AS s ON s.id=o.thread_id
	WHERE o.agent_id=$1 AND s.agent_id=$2 AND o.project_key=$3
	  AND s.memory_mode=$4 AND (TRIM(o.raw_memory)<>'' OR TRIM(o.rollout_summary)<>'')
	  AND COALESCE(o.last_usage, o.source_updated_at)>=$5
	ORDER BY o.usage_count DESC,
		COALESCE(o.last_usage,o.source_updated_at) DESC,
		o.source_updated_at DESC, o.thread_id DESC
	LIMIT $6`,
	}
	memStage1UsageSQL = dbx.SQL{
		SQLite:   `UPDATE fb_memory_stage1_outputs SET usage_count=usage_count+1, last_usage=? WHERE thread_id=? AND agent_id=?`,
		MySQL:    `UPDATE fb_memory_stage1_outputs SET usage_count=usage_count+1, last_usage=? WHERE thread_id=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_stage1_outputs SET usage_count=usage_count+1, last_usage=$1 WHERE thread_id=$2 AND agent_id=$3`,
	}
	// MySQL refuses a LIMIT inside an IN (…) subquery, so the pruned set is a
	// derived table there — the same rows, ordered the same way.
	memStage1PruneSQL = dbx.SQL{
		SQLite: `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND thread_id IN (
		SELECT thread_id FROM fb_memory_stage1_outputs
		WHERE agent_id=? AND selected_for_phase2=0 AND COALESCE(last_usage,source_updated_at)<?
		ORDER BY COALESCE(last_usage,source_updated_at) ASC, thread_id ASC LIMIT ?
	)`,
		MySQL: `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND thread_id IN (
		SELECT thread_id FROM (
			SELECT thread_id FROM fb_memory_stage1_outputs
			WHERE agent_id=? AND selected_for_phase2=0 AND COALESCE(last_usage,source_updated_at)<?
			ORDER BY COALESCE(last_usage,source_updated_at) ASC, thread_id ASC LIMIT ?
		) AS doomed
	)`,
		Postgres: `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND thread_id IN (
		SELECT thread_id FROM fb_memory_stage1_outputs
		WHERE agent_id=$2 AND selected_for_phase2=0 AND COALESCE(last_usage,source_updated_at)<$3
		ORDER BY COALESCE(last_usage,source_updated_at) ASC, thread_id ASC LIMIT $4
	)`,
	}
	memStage1VersionsSQL = dbx.SQL{
		SQLite:   `SELECT thread_id, project_key, source_updated_at FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		MySQL:    `SELECT thread_id, project_key, source_updated_at FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		Postgres: `SELECT thread_id, project_key, source_updated_at FROM fb_memory_stage1_outputs WHERE agent_id=$1`,
	}
	memAgentConsolidateDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`,
		MySQL:    `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`,
		Postgres: `DELETE FROM fb_memory_jobs WHERE agent_id=$1 AND kind=$2`,
	}
	memStage1ResetRowsSQL = dbx.SQL{
		SQLite: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=?`,
		MySQL: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=?`,
		Postgres: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=$1`,
	}
	memStage1ResetRowSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=?
	WHERE thread_id=? AND agent_id=?`,
		MySQL: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=?
	WHERE thread_id=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_stage1_outputs SET source_updated_at=$1, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=$2
	WHERE thread_id=$3 AND agent_id=$4`,
	}
	memStage1ZeroRowSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES(?,?,?,?,'','',NULL,?,?)`,
		MySQL: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES(?,?,?,?,'','',NULL,?,?)`,
		Postgres: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES($1,$2,$3,$4,'','',NULL,$5,$6)`,
	}
	memThreadLastMessageRowIDSQL = dbx.SQL{
		SQLite:   `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`,
		MySQL:    `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`,
		Postgres: `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=$1 AND visibility='visible'`,
	}
	memStage1JobRowsSQL = dbx.SQL{
		SQLite: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=? AND j.kind=?`,
		MySQL: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=? AND j.kind=?`,
		Postgres: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=$1 AND j.kind=$2`,
	}
	memResetJobSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=MAX(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE(?,0)),input_watermark=COALESCE(?,input_watermark)
	WHERE kind=? AND job_key=? AND agent_id=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=GREATEST(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE(?,0)),input_watermark=COALESCE(?,input_watermark)
	WHERE kind=? AND job_key=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=GREATEST(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE($3,0)),input_watermark=COALESCE($4,input_watermark)
	WHERE kind=$5 AND job_key=$6 AND agent_id=$7`,
	}
	memStage1CountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
	}
	memJobCountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_jobs WHERE agent_id=$1 AND kind IN ($2,$3)`,
	}
	memSelectedCountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND selected_for_phase2<>0`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND selected_for_phase2<>0`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND selected_for_phase2<>0`,
	}
)

const (
	ThreadMemoryEnabled  = "enabled"
	ThreadMemoryDisabled = "disabled"
	threadMemoryPolluted = "polluted"
)

// Store is the memory pipeline's view of the state database, bound to exactly
// one primary agent.
//
// A primary agent is a tenant, so every row the pipeline reads or writes is
// tenant data: the sessions it may consolidate, the extracted stage-one
// outputs, and the jobs that produce them. The tenant lives on the store rather
// than in each method's arguments so a query cannot be written that forgets it,
// and an unbound store refuses to touch the database at all rather than fall
// back to seeing everyone's rows.
type Store struct {
	DB *sql.DB

	mu      sync.RWMutex
	agentID string
}

// ErrUnboundStore reports a memory operation attempted without an owning
// primary agent. It is a programming error, not a runtime condition: it means
// a seam built a store without resolving the active agent first.
var ErrUnboundStore = errors.New("memories: store is not bound to a primary agent")

type Stage1Output struct {
	ThreadID                         string
	ProjectKey                       string
	SourceUpdatedAt                  int64
	RawMemory                        string
	RolloutSummary                   string
	RolloutSlug                      sql.NullString
	GeneratedAt                      int64
	UsageCount                       sql.NullInt64
	LastUsage                        sql.NullInt64
	SelectedForPhase2                bool
	SelectedForPhase2SourceUpdatedAt sql.NullInt64
	// LastMessageRowID is how far into the thread's transcript the extraction
	// that wrote this row read. Invalid means no cursor was recorded (a row
	// written before the column existed), which costs the thread one more full
	// extraction.
	LastMessageRowID sql.NullInt64
	Cwd              string
	RolloutPath      string
	GitBranch        string
}

type Status struct {
	Stage1Count   int `json:"stage1_count"`
	JobCount      int `json:"job_count"`
	SelectedCount int `json:"selected_count"`
}

type Stage1Version struct {
	ThreadID        string
	ProjectKey      string
	SourceUpdatedAt int64
}

// NewStore binds the memory tables to the primary agent that owns them.
// agentID is the active primary agent's id (primaryagent.Summary.ID).
func NewStore(db *sql.DB, agentID string) *Store {
	return &Store{DB: db, agentID: strings.TrimSpace(agentID)}
}

// BindPrimaryAgent re-points the store at another tenant. Switching primary
// agents rebinds the whole process, so the surfaces that share this store all
// follow the new tenant at once instead of each holding a stale one.
func (s *Store) BindPrimaryAgent(agentID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.agentID = strings.TrimSpace(agentID)
}

// AgentID returns the primary agent whose memories this store reads and writes.
func (s *Store) AgentID() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agentID
}

// agent returns the owning tenant, or ErrUnboundStore when there is none.
func (s *Store) agent() (string, error) {
	id := s.AgentID()
	if id == "" {
		return "", ErrUnboundStore
	}
	return id, nil
}

func ValidThreadMemoryMode(mode string) bool {
	mode = strings.TrimSpace(mode)
	return mode == ThreadMemoryEnabled || mode == ThreadMemoryDisabled
}

// ErrBatchProjectUsesNoMemory refuses to switch memory on for a batch project's
// conversation. The text is user-facing: the surfaces that offer the
// single-session toggle print this error as it stands, and a batch task runs
// unattended for a business system, so its transcript is not somewhere durable
// memory may be drawn from (owner 2026-10-26, plan 205 §0.2).
var ErrBatchProjectUsesNoMemory = errors.New("后台跑批项目不使用记忆")

// ErrThreadNotFound refuses a memory-mode change for a thread id no
// conversation of this store's primary agent answers to. The text is
// user-facing, like the batch rule's: the surfaces that offer the
// single-session toggle print it as it stands. A conversation another agent
// owns answers the same as one that does not exist, which is the tenant
// isolation every statement in this file keeps.
var ErrThreadNotFound = errors.New("会话不存在")

// sessionProjectTypeBatch mirrors state.ProjectTypeBatch. This package does not
// import state, so the one value it must recognise is repeated here.
const sessionProjectTypeBatch = "batch"

// SetThreadMemoryMode flips one conversation's memory switch.
//
// Two cases this refuses. A thread id no conversation of this store's primary
// agent answers to is ErrThreadNotFound: an UPDATE that matched no row is not a
// switch that landed, and a caller told otherwise reports a change it never
// stored. The existence check is this SELECT rather than the UPDATE's
// RowsAffected, which counts changed rows on MySQL: storing the value a
// conversation already has answers 0 there, and an existing conversation would
// read as missing.
//
// A batch project's conversation is the other: it is born disabled (the birth
// INSERT in pkg/state resolves the project type it is filed under), and this is
// the only path that could turn it back on — which would hand the extraction
// and phase-2 queries a batch transcript to remember. The switch that disables
// memory on such a conversation is allowed, since a caller storing the value
// the session already has is not a widening.
func (s *Store) SetThreadMemoryMode(ctx context.Context, threadID, mode string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID = strings.TrimSpace(threadID)
	mode = strings.TrimSpace(mode)
	if threadID == "" {
		return fmt.Errorf("thread_id is required")
	}
	if !ValidThreadMemoryMode(mode) {
		return fmt.Errorf("invalid memory mode %q", mode)
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	var projectType string
	switch err := s.DB.QueryRowContext(ctx, memThreadProjectTypeSQL.For(dbx.DialectOf(s.DB)), threadID, agentID).Scan(&projectType); {
	case errors.Is(err, sql.ErrNoRows):
		return ErrThreadNotFound
	case err != nil:
		return err
	case mode == ThreadMemoryEnabled && projectType == sessionProjectTypeBatch:
		return ErrBatchProjectUsesNoMemory
	}
	_, err = dbx.Exec(ctx, s.DB, memThreadModeSQL.For(dbx.DialectOf(s.DB)), mode, threadID, agentID)
	return err
}

func (s *Store) markThreadPolluted(ctx context.Context, threadID string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	_, err = dbx.Exec(ctx, s.DB, memThreadModeUnlessPollutedSQL.For(dbx.DialectOf(s.DB)), threadMemoryPolluted, strings.TrimSpace(threadID), agentID, threadMemoryPolluted)
	return err
}

func (s *Store) UpsertStage1Output(ctx context.Context, out Stage1Output) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID := strings.TrimSpace(out.ThreadID)
	if threadID == "" {
		return fmt.Errorf("thread_id is required")
	}
	projectKey := strings.TrimSpace(out.ProjectKey)
	if projectKey == "" {
		return fmt.Errorf("project_key is required")
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	generatedAt := out.GeneratedAt
	if generatedAt <= 0 {
		generatedAt = time.Now().Unix()
	}
	_, err = dbx.Exec(ctx, s.DB, memStage1UpsertSQL.For(dbx.DialectOf(s.DB)),
		threadID, agentID, projectKey, out.SourceUpdatedAt, out.RawMemory, out.RolloutSummary, nullStringValue(out.RolloutSlug), generatedAt,
		out.UsageCount.Int64, nullIntValue(out.LastUsage), boolInt(out.SelectedForPhase2), nullIntValue(out.SelectedForPhase2SourceUpdatedAt),
		nullIntValue(out.LastMessageRowID))
	return err
}

func (s *Store) DeleteThreadMemory(ctx context.Context, threadID string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	threadID = strings.TrimSpace(threadID)
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	return s.withImmediate(ctx, func(tx *dbx.Tx) error {
		var selected int
		var projectKey string
		err := tx.QueryRowContext(ctx, memStage1SelectionSQL.For(tx.Dialect()), threadID, agentID).Scan(&selected, &projectKey)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := tx.ExecContext(ctx, memStage1DeleteSQL.For(tx.Dialect()), threadID, agentID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindStage1, threadID, agentID); err != nil {
			return err
		}
		if selected != 0 {
			scope, ok := ProjectScope(projectKey)
			if !ok {
				return fmt.Errorf("stage-one row for thread %s carries no project scope", threadID)
			}
			return enqueueGlobalPhase2On(ctx, tx, agentID, scope, time.Now().Unix())
		}
		return nil
	})
}

// Stage1OutputForThread returns the row this thread's last extraction wrote,
// and whether there is one. An incremental pass starts from it: its content is
// what the new turns are merged into, and its row id is where its read stopped.
func (s *Store) Stage1OutputForThread(ctx context.Context, threadID string) (Stage1Output, bool, error) {
	if s == nil || s.DB == nil {
		return Stage1Output{}, false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return Stage1Output{}, false, err
	}
	var out Stage1Output
	var selected int
	err = s.DB.QueryRowContext(ctx, memStage1OutputSQL.For(dbx.DialectOf(s.DB)), strings.TrimSpace(threadID), agentID).
		Scan(&out.ThreadID, &out.ProjectKey, &out.SourceUpdatedAt, &out.RawMemory, &out.RolloutSummary,
			&out.RolloutSlug, &out.GeneratedAt, &out.UsageCount, &out.LastUsage, &selected, &out.LastMessageRowID)
	if errors.Is(err, sql.ErrNoRows) {
		return Stage1Output{}, false, nil
	}
	if err != nil {
		return Stage1Output{}, false, err
	}
	out.SelectedForPhase2 = selected != 0
	return out, true, nil
}

// AdvanceStage1Watermark records that a thread's extraction is current again
// without changing what it extracted — the case of a thread that gained no
// messages a model would need to see. The job is closed exactly as a completed
// extraction closes it, and the row's source_updated_at and cursor move
// forward, which is what stops the same idle thread from being claimed again
// for work that produced nothing. No phase-2 pass is enqueued: nothing in the
// memory the consolidation reads has changed.
func (s *Store) AdvanceStage1Watermark(ctx context.Context, threadID, ownershipToken string, sourceUpdatedAt, lastMessageRowID int64) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return false, err
	}
	threadID = strings.TrimSpace(threadID)
	owned := false
	err = s.withImmediate(ctx, func(tx *dbx.Tx) error {
		result, err := tx.ExecContext(ctx, memJobCloseOwnedSQL.For(tx.Dialect()),
			jobStatusDone, time.Now().Unix(), JobKindStage1, threadID, agentID, jobStatusRunning, ownershipToken)
		if err != nil {
			return err
		}
		affected, err := result.RowsAffected()
		if err != nil || affected == 0 {
			return err
		}
		owned = true
		var cursor any
		if lastMessageRowID > 0 {
			cursor = lastMessageRowID
		}
		_, err = tx.ExecContext(ctx, memStage1WatermarkSQL.For(tx.Dialect()), sourceUpdatedAt, cursor, threadID, agentID)
		return err
	})
	return owned, err
}

// HasSelectedStage1Output reports whether threadID's stage-1 output is
// currently selected as phase-2 input for its project scope, returning that
// scope alongside the flag. The scope comes from the row itself rather than
// the caller's own cwd, so a caller who only knows the thread ID (not which
// project it belonged to) can still learn which scope's consolidation to
// re-trigger.
func (s *Store) HasSelectedStage1Output(ctx context.Context, threadID string) (Scope, bool, error) {
	if s == nil || s.DB == nil {
		return Scope{}, false, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return Scope{}, false, err
	}
	var selected int
	var projectKey string
	err = s.DB.QueryRowContext(ctx, memStage1SelectionSQL.For(dbx.DialectOf(s.DB)), strings.TrimSpace(threadID), agentID).Scan(&selected, &projectKey)
	if errors.Is(err, sql.ErrNoRows) {
		return Scope{}, false, nil
	}
	if err != nil {
		return Scope{}, false, err
	}
	return Scope{Kind: ScopeProject, Key: projectKey}, selected != 0, nil
}

// SelectStage1ForPhase2 selects the raw memories that make up one project
// scope's next consolidation input. It never crosses scopes: both the output
// row and the session it was extracted from must carry this tenant's agent_id
// (so a mislabelled row or a session that changed hands cannot feed another
// tenant's consolidation) and this project's key (so one project's
// consolidation pass never reads another project's raw memory).
func (s *Store) SelectStage1ForPhase2(ctx context.Context, projectKey string, limit, maxUnusedDays int) ([]Stage1Output, error) {
	if s == nil || s.DB == nil {
		return nil, nil
	}
	projectKey = strings.TrimSpace(projectKey)
	if projectKey == "" {
		return nil, fmt.Errorf("project_key is required")
	}
	if limit < 1 {
		limit = 1
	}
	agentID, err := s.agent()
	if err != nil {
		return nil, err
	}
	cutoff := time.Now().Add(-time.Duration(maxUnusedDays) * 24 * time.Hour).Unix()
	rows, err := s.DB.QueryContext(ctx, memStage1Phase2InputSQL.For(dbx.DialectOf(s.DB)),
		agentID, agentID, projectKey, ThreadMemoryEnabled, cutoff, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Stage1Output, 0, limit)
	for rows.Next() {
		var item Stage1Output
		var selected int
		if err := rows.Scan(&item.ThreadID, &item.ProjectKey, &item.SourceUpdatedAt, &item.RawMemory, &item.RolloutSummary,
			&item.RolloutSlug, &item.GeneratedAt, &item.UsageCount, &item.LastUsage, &selected,
			&item.SelectedForPhase2SourceUpdatedAt, &item.Cwd, &item.GitBranch); err != nil {
			return nil, err
		}
		item.SelectedForPhase2 = selected != 0
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ThreadID < out[j].ThreadID })
	return out, nil
}

func (s *Store) UpdateUsage(ctx context.Context, threadIDs []string, at int64) error {
	if s == nil || s.DB == nil || len(threadIDs) == 0 {
		return nil
	}
	if at <= 0 {
		at = time.Now().Unix()
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, threadID := range threadIDs {
		threadID = strings.TrimSpace(threadID)
		if threadID == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, memStage1UsageSQL.For(tx.Dialect()), at, threadID, agentID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) PruneStage1Outputs(ctx context.Context, maxUnusedDays, batchSize int) (int64, error) {
	if s == nil || s.DB == nil {
		return 0, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-time.Duration(maxUnusedDays) * 24 * time.Hour).Unix()
	result, err := dbx.Exec(ctx, s.DB, memStage1PruneSQL.For(dbx.DialectOf(s.DB)), agentID, agentID, cutoff, batchSize)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *Store) ListStage1Versions(ctx context.Context) ([]Stage1Version, error) {
	if s == nil || s.DB == nil {
		return nil, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, memStage1VersionsSQL.For(dbx.DialectOf(s.DB)), agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Stage1Version
	for rows.Next() {
		var version Stage1Version
		if err := rows.Scan(&version.ThreadID, &version.ProjectKey, &version.SourceUpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, version)
	}
	return out, rows.Err()
}

// Reset clears the memories of the owning primary agent only. Resetting one
// tenant must not disturb another's pipeline, so the deletes are scoped the
// same way every read is.
//
// What a reset forgets is the extracted memory, never how far each
// conversation's extraction had already read. The stage-1 rows lose their
// payload while keeping their transcript cursor and moving their source
// timestamp to the conversation's current updated_at, and the stage-1 job rows
// stay as the consumed watermark of conversations whose extraction produced no
// output at all. Without that, the next startup finds every idle conversation
// unclaimed and reads its whole history again — writing the memory the reset
// just deleted straight back.
func (s *Store) Reset(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := resetStage1(ctx, tx, agentID, nil); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memAgentConsolidateDeleteSQL.For(tx.Dialect()), agentID, JobKindConsolidate); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetScope clears one scope's memory rows only: for a project scope, the
// payload of its stage-1 outputs, the stage-1 jobs that produced them, and its
// consolidation job; for the global scope, just its consolidation job, since
// the global scope has no stage-1 outputs of its own — its input is the
// project scopes' promotion candidates, not raw session transcripts.
//
// A project's stage-1 rows keep their transcript cursors and its stage-1 jobs
// keep their watermarks (see Reset), so a reset conversation is extracted
// again only from what it says after the reset. The global scope has no rows
// to keep: what a global reset must not hand back to the next pass is the
// candidates the surviving projects still assert, so the reset instant is
// recorded as that job's input watermark, in nanoseconds — a candidate file
// must have been written after that instant to be new input again — and any
// pass in flight is closed, which its heartbeat reads as lost ownership and
// cancels.
func (s *Store) ResetScope(ctx context.Context, scope Scope) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if scope.Kind == ScopeProject {
		if err := resetStage1(ctx, tx, agentID, &scope); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
			return err
		}
		return tx.Commit()
	}
	now := time.Now()
	if err := enqueueGlobalPhase2On(ctx, tx, agentID, scope, now.UnixNano()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memResetJobSQL.For(tx.Dialect()), jobStatusDone, now.Unix(), 0, now.UnixNano(), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// stage1ResetRow is one stage-1 output row a reset is about to empty, with the
// conversation's current updated_at alongside its own cursors.
type stage1ResetRow struct {
	threadID         string
	projectKey       string
	sourceUpdatedAt  int64
	lastMessageRowID sql.NullInt64
	sessionUpdatedAt int64
}

// resetStage1 forgets the extracted memory of every conversation of one
// project scope — or of the whole agent when scope is nil — while keeping how
// far each conversation's extraction had read. The transcript cursor is what
// makes the next pass read only the messages added after the reset, and
// source_updated_at moves to the conversation's current updated_at so the
// claim gate treats it as consumed up to this moment instead of claiming it
// for a fresh full extraction.
//
// A conversation whose extraction produced no stage-1 row at all (an empty
// model answer deletes it, leaving the job row as its only watermark) gets the
// row back, empty, so it too is read from the reset onwards and not from row
// zero; and every job row it keeps is closed, unowned, with its watermark at
// the conversation's current updated_at.
func resetStage1(ctx context.Context, tx *dbx.Tx, agentID string, scope *Scope) error {
	now := time.Now().Unix()
	rows, err := tx.QueryContext(ctx, memStage1ResetRowsSQL.For(tx.Dialect()), agentID)
	if err != nil {
		return err
	}
	var collected []stage1ResetRow
	withRow := map[string]bool{}
	for rows.Next() {
		var row stage1ResetRow
		if err := rows.Scan(&row.threadID, &row.projectKey, &row.sourceUpdatedAt, &row.lastMessageRowID, &row.sessionUpdatedAt); err != nil {
			rows.Close()
			return err
		}
		collected = append(collected, row)
		withRow[row.threadID] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	cleared := map[string]bool{}
	for _, row := range collected {
		if scope != nil && row.projectKey != scope.Key {
			continue
		}
		// The cursor only moves forward: a message that arrived after the last
		// extraction but before the reset is as forgotten as the extracted
		// ones, so the next pass must not read it back. A row written before
		// the cursor existed has none, and sql.NullInt64.Int64 is then 0.
		var lastRowID int64
		if err := tx.QueryRowContext(ctx, memThreadLastMessageRowIDSQL.For(tx.Dialect()), row.threadID).Scan(&lastRowID); err != nil {
			return err
		}
		cursor := max64(row.lastMessageRowID.Int64, lastRowID)
		// The timestamp never moves backwards: the success upsert only replaces
		// a row whose new source_updated_at is not older than the stored one, so
		// a backwards step here would drop the next extraction.
		source := max64(row.sessionUpdatedAt, row.sourceUpdatedAt)
		if _, err := tx.ExecContext(ctx, memStage1ResetRowSQL.For(tx.Dialect()), source, cursor, row.threadID, agentID); err != nil {
			return err
		}
		cleared[row.threadID] = true
	}

	type stage1JobRow struct {
		jobKey           string
		cwd              string
		sessionUpdatedAt int64
	}
	jobs, err := tx.QueryContext(ctx, memStage1JobRowsSQL.For(tx.Dialect()), agentID, JobKindStage1)
	if err != nil {
		return err
	}
	var stage1Jobs []stage1JobRow
	for jobs.Next() {
		var job stage1JobRow
		if err := jobs.Scan(&job.jobKey, &job.cwd, &job.sessionUpdatedAt); err != nil {
			jobs.Close()
			return err
		}
		stage1Jobs = append(stage1Jobs, job)
	}
	if err := jobs.Err(); err != nil {
		jobs.Close()
		return err
	}
	jobs.Close()
	for _, job := range stage1Jobs {
		resolved, resolvable := ProjectScopeForCwd(job.cwd)
		// A conversation whose stage-1 payload this reset emptied is closed
		// whether or not its current cwd still resolves to the project: the row
		// that was emptied carries the project, and leaving its job owned would
		// let an extraction still in flight write the forgotten memory back.
		// The cwd exemption is only for a conversation with no stage-1 row at
		// all (an empty-answer extraction keeps just its job row); a row that
		// belongs to another project keeps that project's job untouched, even
		// when the conversation's cwd now resolves to the project being reset.
		if scope != nil && !cleared[job.jobKey] && !(resolvable && resolved.Key == scope.Key && !withRow[job.jobKey]) {
			continue
		}
		if !withRow[job.jobKey] && resolvable {
			var cursor int64
			if err := tx.QueryRowContext(ctx, memThreadLastMessageRowIDSQL.For(tx.Dialect()), job.jobKey).Scan(&cursor); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, memStage1ZeroRowSQL.For(tx.Dialect()), job.jobKey, agentID, resolved.Key, job.sessionUpdatedAt, now, cursor); err != nil {
				return err
			}
		}
		// The job row stays, closed and unowned: its watermarks are the only
		// record that the conversation was consumed, and clearing the ownership
		// token is what stops an extraction still in flight when the reset
		// landed from writing its result back. The watermark is raised to the
		// conversation's current updated_at, not just to the claim-time input
		// watermark, so a message that arrived after the claim does not read as
		// unread work.
		if _, err := tx.ExecContext(ctx, memResetJobSQL.For(tx.Dialect()), jobStatusDone, now, job.sessionUpdatedAt, nil, JobKindStage1, job.jobKey, agentID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Status(ctx context.Context) (Status, error) {
	var status Status
	if s == nil || s.DB == nil {
		return status, nil
	}
	agentID, err := s.agent()
	if err != nil {
		return status, err
	}
	if err := s.DB.QueryRowContext(ctx, memStage1CountSQL.For(dbx.DialectOf(s.DB)), agentID).Scan(&status.Stage1Count); err != nil {
		return status, err
	}
	if err := s.DB.QueryRowContext(ctx, memJobCountSQL.For(dbx.DialectOf(s.DB)), agentID, JobKindStage1, JobKindConsolidate).Scan(&status.JobCount); err != nil {
		return status, err
	}
	if err := s.DB.QueryRowContext(ctx, memSelectedCountSQL.For(dbx.DialectOf(s.DB)), agentID).Scan(&status.SelectedCount); err != nil {
		return status, err
	}
	return status, nil
}

// withImmediate runs fn in one write transaction. The state database's DSN
// opens every transaction IMMEDIATE, so the write lock is taken before the
// first read and a reader-turned-writer queues behind busy_timeout instead of
// failing mid-transaction with SQLITE_BUSY_SNAPSHOT.
func (s *Store) withImmediate(ctx context.Context, fn func(*dbx.Tx) error) (err error) {
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func nullStringValue(value sql.NullString) any {
	if value.Valid {
		return value.String
	}
	return nil
}

func nullIntValue(value sql.NullInt64) any {
	if value.Valid {
		return value.Int64
	}
	return nil
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
