package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/google/uuid"
)

var ErrRunNotFound = errors.New("run not found")

// ErrNoWaitContinuation reports that the durable continuation a caller tried to
// claim does not exist: the run is no longer parked at that approval, because
// it finished, was cancelled, or the wait was already resolved. It is a
// different fact from losing the fence to a live owner, and saying so matters —
// a caller that conflates the two reports a contended process where there is
// none.
var ErrNoWaitContinuation = errors.New("the approval this continuation belongs to is no longer pending")

// ErrSessionBusy is the family of refusals to start a turn in a session that
// already has one alive; errors.Is matches both members below.
var ErrSessionBusy = errors.New("session busy")

// sessionBusyError is one member of the ErrSessionBusy family. It matches the
// family sentinel and its own member value, so a caller can ask "was the
// session busy" and "which way" with the same errors.Is.
type sessionBusyError struct{ message string }

func (e sessionBusyError) Error() string { return e.message }

func (e sessionBusyError) Is(target error) bool { return target == ErrSessionBusy }

var (
	// ErrSessionRunning: another live run is driving the conversation.
	ErrSessionRunning = sessionBusyError{"This conversation is already running a turn; send again when it finishes."}
	// ErrSessionAwaitingApproval: a run in it is parked on an approval.
	ErrSessionAwaitingApproval = sessionBusyError{"This conversation is waiting for an approval; answer it before sending another message."}
	// ErrSessionRunningElsewhere: the live run driving the conversation belongs
	// to another process — the other surface, or another window of this one.
	ErrSessionRunningElsewhere = sessionBusyError{"This conversation is running on another surface (the terminal or the web); send again when it finishes there."}
	// ErrSessionAwaitingApprovalElsewhere: a run parked on an approval that
	// another process is holding.
	ErrSessionAwaitingApprovalElsewhere = sessionBusyError{"This conversation is waiting for an approval on another surface (the terminal or the web); answer it there before sending another message."}
)

// SessionBusyCode is the stable wire code of a session-busy refusal, "" for
// anything else. A surface that localises the sentence for its viewer keys
// off the code, not the English text.
func SessionBusyCode(err error) string {
	switch {
	case errors.Is(err, ErrSessionAwaitingApprovalElsewhere):
		return "session_awaiting_approval_elsewhere"
	case errors.Is(err, ErrSessionRunningElsewhere):
		return "session_running_elsewhere"
	case errors.Is(err, ErrSessionAwaitingApproval):
		return "session_awaiting_approval"
	case errors.Is(err, ErrSessionRunning):
		return "session_running"
	default:
		return ""
	}
}

// RunOwnerLease is how long a process may go without renewing its
// registration before its running runs read as abandoned. It is generous on
// purpose: a process starved of the write lock for a few seconds is alive,
// and reaping a live run is far worse than reaping a dead one a minute late.
const RunOwnerLease = 60 * time.Second

type RunStatus string

const (
	RunStatusRunning       RunStatus = "running"
	RunStatusWaitingAction RunStatus = "waiting_action"
	RunStatusDone          RunStatus = "done"
	RunStatusFailed        RunStatus = "failed"
	RunStatusCancelled     RunStatus = "cancelled"
)

type Run struct {
	ID                    string    `json:"id"`
	SessionID             string    `json:"session_id"`
	InputText             string    `json:"input_text"`
	Status                RunStatus `json:"status"`
	UsagePromptTokens     int       `json:"usage_prompt_tokens,omitempty"`
	UsageCompletionTokens int       `json:"usage_completion_tokens,omitempty"`
	ParentRunID           string    `json:"parent_run_id,omitempty"`
	CreatedAt             int64     `json:"created_at"`
	UpdatedAt             int64     `json:"updated_at"`
}

// runColumns is the one fb_runs column list; scanRun is its one reader.
// parent_run_id is the only nullable column in it and reads as "".
const runColumns = `id, session_id, parent_run_id, input_text, status, usage_prompt_tokens, usage_completion_tokens, usage_cache_read_tokens, usage_cache_creation_tokens, usage_llm_calls, usage_llm_ms, created_at, updated_at`

// prefixedRunColumns is runColumns under one table alias, for the queries
// that join fb_sessions.
func prefixedRunColumns(alias string) string {
	parts := strings.Split(runColumns, ", ")
	for i, part := range parts {
		parts[i] = alias + "." + part
	}
	return strings.Join(parts, ", ")
}

func scanRun(scanner interface{ Scan(...any) error }) (Run, error) {
	var r Run
	var parent sql.NullString
	var cacheRead, cacheWrite, llmCalls, llmMs int
	if err := scanner.Scan(&r.ID, &r.SessionID, &parent, &r.InputText, &r.Status, &r.UsagePromptTokens, &r.UsageCompletionTokens, &cacheRead, &cacheWrite, &llmCalls, &llmMs, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return Run{}, err
	}
	r.ParentRunID = parent.String
	return r, nil
}

type Wait struct {
	RunID           string        `json:"run_id"`
	ActionID        string        `json:"action_id"`
	ToolName        string        `json:"tool_name"`
	ToolInputJSON   string        `json:"tool_input_json"`
	SessionSnapshot []llm.Message `json:"session_snapshot,omitempty"`
	// SessionSnapshotJSON is the stored form of SessionSnapshot; the scanner
	// fills it and the parse helper decodes it, so a reader never marshals.
	SessionSnapshotJSON string `json:"-"`
	// Source metadata keeps an approval associated with the child VM that
	// requested it, instead of assuming every pending action belongs to main.
	AgentID      string `json:"agent_id,omitempty"`
	SubagentType string `json:"subagent_type,omitempty"`
	// SubagentRunID is the run ID of the subagent whose own tool call raised
	// this gate, when it originated inside one (empty for a gate the
	// top-level agent raised itself). It survives a process restart because
	// it is persisted here, unlike the in-memory agent.Registry: resuming
	// this wait must look the subagent's WorkerSessionID back up (via
	// agent.GetMerged, which also reads the durable subagent-history ledger)
	// and continue under that session instead of the top-level chat one, or
	// everything the subagent recorded under its own session before the gate
	// fired - notes, todos, mode - becomes unreachable to it afterward.
	SubagentRunID    string `json:"subagent_run_id,omitempty"`
	SandboxProfile   string `json:"sandbox_profile,omitempty"`
	RequestedProfile string `json:"requested_profile,omitempty"`
	ProfileElevation bool   `json:"profile_elevation,omitempty"`
	ResumeOwner      string `json:"resume_owner,omitempty"`
	ResumeClaimedAt  int64  `json:"resume_claimed_at,omitempty"`
	// ResumePhase is empty/claimed until the continuation crosses its durable
	// execution fence. Once execution_started is committed, another process
	// must never replay the tool automatically: a crash can no longer prove
	// whether an external side effect happened.
	ResumePhase string `json:"resume_phase,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

const (
	WaitResumePhaseClaimed          = "claimed"
	WaitResumePhaseExecutionStarted = "execution_started"
	WaitResumePhaseUncertain        = "outcome_uncertain"
)

// resumeLeaseFresh reports whether the owner named on this wait is still
// renewing it. A row with no timestamp predates any live owner and is stale by
// definition.
func (w Wait) resumeLeaseFresh(now time.Time) bool {
	return w.ResumeClaimedAt > 0 && now.Sub(time.UnixMilli(w.ResumeClaimedAt)) < WaitResumeLease
}

// WaitResumeLease is the fencing window for a continuation owner. Live
// surfaces refresh it while presenting an approval; another process may take
// over only after the lease is stale.
const WaitResumeLease = 5 * time.Second

func MarshalWaitSessionSnapshot(messages []llm.Message) string {
	if len(messages) == 0 {
		return ""
	}
	b, err := json.Marshal(messages)
	if err != nil {
		return ""
	}
	return string(b)
}

func ParseWaitSessionSnapshot(raw string) []llm.Message {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []llm.Message
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

type RunStore struct {
	DB *sql.DB
	// SingleProcess opts into single_process=true startup refusal when ANY
	// other live owner (including same-host and terminal kind) is registered.
	SingleProcess bool
	// Owner is the process this store writes runs for. Every run it creates,
	// and every run it moves back to running, is stamped with it; a store
	// without one creates runs no live process vouches for.
	Owner string
}

// The replica kinds recorded in fb_run_owners.kind (plan 213 §3.1). A gateway
// serves the internal endpoints the other replicas forward to, so it is the
// only kind that carries an internal_addr. A terminal serves none: nothing is
// ever forwarded to it, and its row says so by leaving the address empty.
const (
	RunOwnerKindGateway  = "gateway"
	RunOwnerKindTerminal = "tui"
)

// liveRunArgs binds the condition's parameters in order, with the lease
// cutoff computed from now.
func liveRunArgs(now time.Time) []any {
	return []any{string(RunStatusWaitingAction), string(RunStatusRunning),
		now.UnixMilli() - RunOwnerLease.Milliseconds()}
}

// livePrimaryRunConditionFor is the one definition of "this session has a live
// primary run": one parked on an approval, or one running under an owner whose
// lease is still fresh. CreateRun's atomic INSERT and SessionHasLiveRun both
// read it, so the writer's rule and the reader's rule cannot drift apart. The
// predicate takes the dialect's placeholders — SQLite and MySQL write '?',
// PostgreSQL numbers its parameters from start — and the fb_runs alias it
// qualifies.
func livePrimaryRunConditionFor(d dbx.Dialect, alias string, start int) string {
	ph := func(n int) string { return dbx.Placeholder(d, start+n) }
	return `(status = ` + ph(0) + ` OR (status = ` + ph(1) + ` AND EXISTS (
  SELECT 1 FROM fb_run_owners o WHERE o.owner = ` + alias + `.owner AND o.heartbeat_at_ms >= ` + ph(2) + `)))`
}

// The run store's statements. Each SQLite arm is the text this file carried
// before multi-database support; PostgreSQL numbers its parameters and takes
// COALESCE where the others take IFNULL, and MySQL has no RETURNING — the one
// statement that reports what it wrote (ReapAbandonedRuns) reads the row back
// inside the same transaction there.
var (
	createSubagentRunInsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, owner, created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?)`,
		MySQL: `
INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, owner, created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?)`,
		Postgres: `
INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, owner, created_at, updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
	}
	setRunningDescendantsStatusSQL = dbx.SQL{
		SQLite: `
WITH RECURSIVE descendants(id) AS (
	SELECT id FROM fb_runs WHERE parent_run_id=?
	UNION ALL
	SELECT child.id FROM fb_runs child JOIN descendants parent ON child.parent_run_id=parent.id
)
UPDATE fb_runs SET status=?, updated_at=?
WHERE id IN (SELECT id FROM descendants) AND (status=? OR status=?)`,
		MySQL: `
WITH RECURSIVE descendants(id) AS (
	SELECT id FROM fb_runs WHERE parent_run_id=?
	UNION ALL
	SELECT child.id FROM fb_runs child JOIN descendants parent ON child.parent_run_id=parent.id
)
UPDATE fb_runs SET status=?, updated_at=?
WHERE id IN (SELECT id FROM descendants) AND (status=? OR status=?)`,
		Postgres: `
WITH RECURSIVE descendants(id) AS (
	SELECT id FROM fb_runs WHERE parent_run_id=$1
	UNION ALL
	SELECT child.id FROM fb_runs child JOIN descendants parent ON child.parent_run_id=parent.id
)
UPDATE fb_runs SET status=$2, updated_at=$3
WHERE id IN (SELECT id FROM descendants) AND (status=$4 OR status=$5)`,
	}
	// A run's live totals come from its physical attempt rows the moment each
	// request settles; fb_runs.usage_* is only written when the whole run
	// finishes (and its usage_llm_calls misses inner orchestration requests).
	// Two plain per-run queries merge in Go (sessionUsageByRun) so each statement
	// references run_tree once — MySQL refuses multi-referenced CTEs — and both
	// drive off indexes rather than scanning the whole attempt ledger.
	sessionRunUsageRowsSQL = dbx.SQL{
		SQLite: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
		MySQL: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
		Postgres: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=$1
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
	}
	// A NULL SUM means no attempt row of this run reported that token column
	// (a transport failure reports none, or a pre-v2 row lacks cache columns):
	// only non-NULL sums replace the run column, so sources never mix.
	sessionAttemptUsageRowsSQL = dbx.SQL{
		SQLite: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
		MySQL: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
		Postgres: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE session_id=$1
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
	}
	// mainAgentRunUsageRowsSQL and mainAgentAttemptUsageRowsSQL read the runs
	// the conversation itself owns — its top-level runs — so the main agent's
	// output rate leaves out every subagent run those turns dispatched. Same
	// per-run rows and merge as the session tree; only the root set differs.
	mainAgentRunUsageRowsSQL = dbx.SQL{
		SQLite: `
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM fb_runs r
WHERE r.session_id=? AND r.parent_run_id IS NULL`,
		MySQL: `
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM fb_runs r
WHERE r.session_id=? AND r.parent_run_id IS NULL`,
		Postgres: `
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM fb_runs r
WHERE r.session_id=$1 AND r.parent_run_id IS NULL`,
	}
	mainAgentAttemptUsageRowsSQL = dbx.SQL{
		SQLite: `
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM fb_runs WHERE session_id=? AND parent_run_id IS NULL)
GROUP BY a.run_id`,
		MySQL: `
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM fb_runs WHERE session_id=? AND parent_run_id IS NULL)
GROUP BY a.run_id`,
		Postgres: `
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM fb_runs WHERE session_id=$1 AND parent_run_id IS NULL)
GROUP BY a.run_id`,
	}
	// runTreeRunUsageRowsSQL and runTreeAttemptUsageRowsSQL read one run's own
	// tree — the run itself and every descendant carrying its id in
	// parent_run_id — so a subagent's output rate covers exactly the runs that
	// subagent made.
	runTreeRunUsageRowsSQL = dbx.SQL{
		SQLite: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
		MySQL: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
		Postgres: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=$1
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT r.id, r.usage_prompt_tokens, r.usage_completion_tokens,
       r.usage_cache_read_tokens, r.usage_cache_creation_tokens,
       r.usage_llm_calls, r.usage_llm_ms
FROM run_tree t
JOIN fb_runs r ON r.id = t.id`,
	}
	runTreeAttemptUsageRowsSQL = dbx.SQL{
		SQLite: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
		MySQL: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=?
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
		Postgres: `
WITH RECURSIVE run_tree(id) AS (
  SELECT id FROM fb_runs WHERE id=$1
  UNION
  SELECT r.id FROM fb_runs r JOIN run_tree t ON r.parent_run_id=t.id
)
SELECT a.run_id, COUNT(*), SUM(a.input_tokens), SUM(a.output_tokens),
       SUM(a.cache_read_tokens), SUM(a.cache_creation_tokens), SUM(a.elapsed_ms)
FROM fb_llm_attempts a
WHERE a.run_id IN (SELECT id FROM run_tree)
GROUP BY a.run_id`,
	}
	lastRunUsageSQL = dbx.SQL{
		SQLite: `
SELECT usage_prompt_tokens, usage_completion_tokens,
       usage_cache_read_tokens, usage_cache_creation_tokens,
       usage_llm_calls, usage_llm_ms
FROM fb_runs WHERE session_id=? AND status=? AND parent_run_id IS NULL
ORDER BY updated_at DESC LIMIT 1`,
		MySQL: `
SELECT usage_prompt_tokens, usage_completion_tokens,
       usage_cache_read_tokens, usage_cache_creation_tokens,
       usage_llm_calls, usage_llm_ms
FROM fb_runs WHERE session_id=? AND status=? AND parent_run_id IS NULL
ORDER BY updated_at DESC LIMIT 1`,
		Postgres: `
SELECT usage_prompt_tokens, usage_completion_tokens,
       usage_cache_read_tokens, usage_cache_creation_tokens,
       usage_llm_calls, usage_llm_ms
FROM fb_runs WHERE session_id=$1 AND status=$2 AND parent_run_id IS NULL
ORDER BY updated_at DESC LIMIT 1`,
	}

	setRunUsageSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs SET usage_prompt_tokens=?, usage_completion_tokens=?,
  usage_cache_read_tokens=?, usage_cache_creation_tokens=?, usage_llm_calls=?,
  usage_llm_ms=?, updated_at=? WHERE id=?`,
		MySQL: `
UPDATE fb_runs SET usage_prompt_tokens=?, usage_completion_tokens=?,
  usage_cache_read_tokens=?, usage_cache_creation_tokens=?, usage_llm_calls=?,
  usage_llm_ms=?, updated_at=? WHERE id=?`,
		Postgres: `
UPDATE fb_runs SET usage_prompt_tokens=$1, usage_completion_tokens=$2,
  usage_cache_read_tokens=$3, usage_cache_creation_tokens=$4, usage_llm_calls=$5,
  usage_llm_ms=$6, updated_at=$7 WHERE id=$8`,
	}
	// setWaitingActionUpsertSQL keys on fb_run_waits.run_id, the primary key.
	setWaitingActionUpsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_run_waits(run_id, action_id, tool_name, tool_input_json, session_snapshot_json,
  agent_id, subagent_type, subagent_run_id, sandbox_profile, requested_profile, profile_elevation,
  resume_owner, resume_claimed_at_ms, resume_phase, created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(run_id) DO UPDATE SET
  action_id=excluded.action_id,
  tool_name=excluded.tool_name,
  tool_input_json=excluded.tool_input_json,
  session_snapshot_json=excluded.session_snapshot_json,
  agent_id=excluded.agent_id,
  subagent_type=excluded.subagent_type,
  subagent_run_id=excluded.subagent_run_id,
  sandbox_profile=excluded.sandbox_profile,
  requested_profile=excluded.requested_profile,
  profile_elevation=excluded.profile_elevation,
  resume_owner=excluded.resume_owner,
  resume_claimed_at_ms=excluded.resume_claimed_at_ms,
  resume_phase=excluded.resume_phase,
  updated_at=excluded.updated_at`,
		MySQL: `
INSERT INTO fb_run_waits(run_id, action_id, tool_name, tool_input_json, session_snapshot_json,
  agent_id, subagent_type, subagent_run_id, sandbox_profile, requested_profile, profile_elevation,
  resume_owner, resume_claimed_at_ms, resume_phase, created_at, updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON DUPLICATE KEY UPDATE
  action_id=VALUES(action_id),
  tool_name=VALUES(tool_name),
  tool_input_json=VALUES(tool_input_json),
  session_snapshot_json=VALUES(session_snapshot_json),
  agent_id=VALUES(agent_id),
  subagent_type=VALUES(subagent_type),
  subagent_run_id=VALUES(subagent_run_id),
  sandbox_profile=VALUES(sandbox_profile),
  requested_profile=VALUES(requested_profile),
  profile_elevation=VALUES(profile_elevation),
  resume_owner=VALUES(resume_owner),
  resume_claimed_at_ms=VALUES(resume_claimed_at_ms),
  resume_phase=VALUES(resume_phase),
  updated_at=VALUES(updated_at)`,
		Postgres: `
INSERT INTO fb_run_waits(run_id, action_id, tool_name, tool_input_json, session_snapshot_json,
  agent_id, subagent_type, subagent_run_id, sandbox_profile, requested_profile, profile_elevation,
  resume_owner, resume_claimed_at_ms, resume_phase, created_at, updated_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
ON CONFLICT(run_id) DO UPDATE SET
  action_id=excluded.action_id,
  tool_name=excluded.tool_name,
  tool_input_json=excluded.tool_input_json,
  session_snapshot_json=excluded.session_snapshot_json,
  agent_id=excluded.agent_id,
  subagent_type=excluded.subagent_type,
  subagent_run_id=excluded.subagent_run_id,
  sandbox_profile=excluded.sandbox_profile,
  requested_profile=excluded.requested_profile,
  profile_elevation=excluded.profile_elevation,
  resume_owner=excluded.resume_owner,
  resume_claimed_at_ms=excluded.resume_claimed_at_ms,
  resume_phase=excluded.resume_phase,
  updated_at=excluded.updated_at`,
	}
	setRunWaitingActionSQL = dbx.SQL{
		SQLite:   `UPDATE fb_runs SET status=?, updated_at=? WHERE id=?`,
		MySQL:    `UPDATE fb_runs SET status=?, updated_at=? WHERE id=?`,
		Postgres: `UPDATE fb_runs SET status=$1, updated_at=$2 WHERE id=$3`,
	}
	setWaitSessionSnapshotSQL = dbx.SQL{
		SQLite: `
UPDATE fb_run_waits SET session_snapshot_json=?, updated_at=? WHERE run_id=? AND action_id=?`,
		MySQL: `
UPDATE fb_run_waits SET session_snapshot_json=?, updated_at=? WHERE run_id=? AND action_id=?`,
		Postgres: `
UPDATE fb_run_waits SET session_snapshot_json=$1, updated_at=$2 WHERE run_id=$3 AND action_id=$4`,
	}
	sessionHasRunWaitingOnToolApprovalSQL = dbx.SQL{
		SQLite:   `SELECT EXISTS(SELECT 1 FROM fb_runs WHERE session_id=? AND status=?)`,
		MySQL:    `SELECT EXISTS(SELECT 1 FROM fb_runs WHERE session_id=? AND status=?)`,
		Postgres: `SELECT CASE WHEN EXISTS(SELECT 1 FROM fb_runs WHERE session_id=$1 AND status=$2) THEN 1 ELSE 0 END`,
	}
	firstWaitingRunIDForSessionSQL = dbx.SQL{
		SQLite: `
SELECT id FROM fb_runs WHERE session_id=? AND status=? ORDER BY updated_at ASC LIMIT 1`,
		MySQL: `
SELECT id FROM fb_runs WHERE session_id=? AND status=? ORDER BY updated_at ASC LIMIT 1`,
		Postgres: `
SELECT id FROM fb_runs WHERE session_id=$1 AND status=$2 ORDER BY updated_at ASC LIMIT 1`,
	}
	waitResumeOwnedBySQL = dbx.SQL{
		SQLite:   `SELECT resume_owner = ? FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		MySQL:    `SELECT resume_owner = ? FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		Postgres: `SELECT resume_owner = $1 FROM fb_run_waits WHERE run_id=$2 AND action_id=$3`,
	}
	releaseWaitResumeOwnerUpdateSQL = dbx.SQL{
		SQLite: `
UPDATE fb_run_waits
SET resume_owner='', resume_claimed_at_ms=NULL, resume_phase='', updated_at=?
WHERE run_id=? AND action_id=? AND resume_owner=? AND resume_phase NOT IN (?, ?)`,
		MySQL: `
UPDATE fb_run_waits
SET resume_owner='', resume_claimed_at_ms=NULL, resume_phase='', updated_at=?
WHERE run_id=? AND action_id=? AND resume_owner=? AND resume_phase NOT IN (?, ?)`,
		Postgres: `
UPDATE fb_run_waits
SET resume_owner='', resume_claimed_at_ms=NULL, resume_phase='', updated_at=$1
WHERE run_id=$2 AND action_id=$3 AND resume_owner=$4 AND resume_phase NOT IN ($5, $6)`,
	}
	releaseWaitResumeOwnerSelectSQL = dbx.SQL{
		SQLite:   `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		MySQL:    `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		Postgres: `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=$1 AND action_id=$2`,
	}
	beginWaitResumeExecutionUpdateSQL = dbx.SQL{
		SQLite: `
UPDATE fb_run_waits
SET resume_phase=?, resume_claimed_at_ms=?, updated_at=?
WHERE run_id=? AND action_id=? AND resume_owner=? AND resume_phase NOT IN (?, ?)`,
		MySQL: `
UPDATE fb_run_waits
SET resume_phase=?, resume_claimed_at_ms=?, updated_at=?
WHERE run_id=? AND action_id=? AND resume_owner=? AND resume_phase NOT IN (?, ?)`,
		Postgres: `
UPDATE fb_run_waits
SET resume_phase=$1, resume_claimed_at_ms=$2, updated_at=$3
WHERE run_id=$4 AND action_id=$5 AND resume_owner=$6 AND resume_phase NOT IN ($7, $8)`,
	}
	beginWaitResumeExecutionSelectSQL = dbx.SQL{
		SQLite:   `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		MySQL:    `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		Postgres: `SELECT resume_owner, resume_phase FROM fb_run_waits WHERE run_id=$1 AND action_id=$2`,
	}
	markWaitResumeUncertainUpdateSQL = dbx.SQL{
		SQLite: `
UPDATE fb_run_waits SET resume_phase=?, updated_at=?
WHERE run_id=? AND action_id=? AND resume_phase=?`,
		MySQL: `
UPDATE fb_run_waits SET resume_phase=?, updated_at=?
WHERE run_id=? AND action_id=? AND resume_phase=?`,
		Postgres: `
UPDATE fb_run_waits SET resume_phase=$1, updated_at=$2
WHERE run_id=$3 AND action_id=$4 AND resume_phase=$5`,
	}
	markWaitResumeUncertainSelectSQL = dbx.SQL{
		SQLite:   `SELECT resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		MySQL:    `SELECT resume_phase FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		Postgres: `SELECT resume_phase FROM fb_run_waits WHERE run_id=$1 AND action_id=$2`,
	}
	claimWaitResumeUpdateSQL = dbx.SQL{
		SQLite: `
UPDATE fb_run_waits
SET resume_owner = ?, resume_claimed_at_ms = ?,
    resume_phase = CASE WHEN resume_phase = '' THEN ? ELSE resume_phase END,
    updated_at = ?
WHERE run_id = ? AND action_id = ?
  AND (
    (? AND resume_owner = ?)
    OR (resume_phase NOT IN (?, ?)
        AND (resume_owner = '' OR resume_claimed_at_ms IS NULL OR resume_claimed_at_ms < ?))
  )`,
		MySQL: `
UPDATE fb_run_waits
SET resume_owner = ?, resume_claimed_at_ms = ?,
    resume_phase = CASE WHEN resume_phase = '' THEN ? ELSE resume_phase END,
    updated_at = ?
WHERE run_id = ? AND action_id = ?
  AND (
    (? AND resume_owner = ?)
    OR (resume_phase NOT IN (?, ?)
        AND (resume_owner = '' OR resume_claimed_at_ms IS NULL OR resume_claimed_at_ms < ?))
  )`,
		Postgres: `
UPDATE fb_run_waits
SET resume_owner = $1, resume_claimed_at_ms = $2,
    resume_phase = CASE WHEN resume_phase = '' THEN $3 ELSE resume_phase END,
    updated_at = $4
WHERE run_id = $5 AND action_id = $6
  AND (
    ($7 AND resume_owner = $8)
    OR (resume_phase NOT IN ($9, $10)
        AND (resume_owner = '' OR resume_claimed_at_ms IS NULL OR resume_claimed_at_ms < $11))
  )`,
	}
	claimWaitResumeSelectSQL = dbx.SQL{
		SQLite:   `SELECT resume_owner FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		MySQL:    `SELECT resume_owner FROM fb_run_waits WHERE run_id=? AND action_id=?`,
		Postgres: `SELECT resume_owner FROM fb_run_waits WHERE run_id=$1 AND action_id=$2`,
	}
	clearWaitSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_run_waits WHERE run_id=?`,
		MySQL:    `DELETE FROM fb_run_waits WHERE run_id=?`,
		Postgres: `DELETE FROM fb_run_waits WHERE run_id=$1`,
	}
	setRunStatusRunningSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs SET status=?, owner=?, updated_at=? WHERE id=? AND status IN (?, ?)`,
		MySQL: `
UPDATE fb_runs SET status=?, owner=?, updated_at=? WHERE id=? AND status IN (?, ?)`,
		Postgres: `
UPDATE fb_runs SET status=$1, owner=$2, updated_at=$3 WHERE id=$4 AND status IN ($5, $6)`,
	}
	setRunStatusTerminalSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status IN (?, ?)`,
		MySQL: `
UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status IN (?, ?)`,
		Postgres: `
UPDATE fb_runs SET status=$1, updated_at=$2 WHERE id=$3 AND status IN ($4, $5)`,
	}
	setRunStatusWaitingSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status=?`,
		MySQL: `
UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status=?`,
		Postgres: `
UPDATE fb_runs SET status=$1, updated_at=$2 WHERE id=$3 AND status=$4`,
	}
	// firstPrimaryRunIDSQL and livePrimaryInputSQL order same-timestamp runs by
	// fb_runs.rowid, which is the explicit row_id column on the other engines.
	firstPrimaryRunIDSQL = dbx.SQL{
		SQLite: `
SELECT id FROM fb_runs WHERE session_id=? AND parent_run_id IS NULL ORDER BY created_at ASC, rowid ASC LIMIT 1`,
		MySQL: `
SELECT id FROM fb_runs WHERE session_id=? AND parent_run_id IS NULL ORDER BY created_at ASC, row_id ASC LIMIT 1`,
		Postgres: `
SELECT id FROM fb_runs WHERE session_id=$1 AND parent_run_id IS NULL ORDER BY created_at ASC, row_id ASC LIMIT 1`,
	}
	livePrimaryInputSQL = dbx.SQL{
		SQLite: `
SELECT input_text FROM fb_runs
WHERE session_id=? AND parent_run_id IS NULL AND status IN (?, ?)
ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		MySQL: `
SELECT input_text FROM fb_runs
WHERE session_id=? AND parent_run_id IS NULL AND status IN (?, ?)
ORDER BY created_at DESC, row_id DESC LIMIT 1`,
		Postgres: `
SELECT input_text FROM fb_runs
WHERE session_id=$1 AND parent_run_id IS NULL AND status IN ($2, $3)
ORDER BY created_at DESC, row_id DESC LIMIT 1`,
	}
	runOwnerLeaseUpsertSQL = dbx.SQL{
		SQLite: `
INSERT INTO fb_run_owners(owner, heartbeat_at_ms) VALUES(?, ?)
ON CONFLICT(owner) DO UPDATE SET heartbeat_at_ms=excluded.heartbeat_at_ms`,
		MySQL: `
INSERT INTO fb_run_owners(owner, heartbeat_at_ms) VALUES(?, ?)
ON DUPLICATE KEY UPDATE heartbeat_at_ms=VALUES(heartbeat_at_ms)`,
		Postgres: `
INSERT INTO fb_run_owners(owner, heartbeat_at_ms) VALUES($1, $2)
ON CONFLICT(owner) DO UPDATE SET heartbeat_at_ms=excluded.heartbeat_at_ms`,
	}
	runOwnerLeaseDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_run_owners WHERE owner=?`,
		MySQL:    `DELETE FROM fb_run_owners WHERE owner=?`,
		Postgres: `DELETE FROM fb_run_owners WHERE owner=$1`,
	}
	// runOwnerLeaseProfileSQL records what this replica is and where the other
	// replicas reach it, once, right after the lease row is first written. The
	// heartbeat upsert stays the statement it was, so renewing a lease never
	// has to know about the registration.
	runOwnerLeaseProfileSQL = dbx.SQL{
		SQLite:   `UPDATE fb_run_owners SET internal_addr=?, host=?, kind=? WHERE owner=?`,
		MySQL:    `UPDATE fb_run_owners SET internal_addr=?, host=?, kind=? WHERE owner=?`,
		Postgres: `UPDATE fb_run_owners SET internal_addr=$1, host=$2, kind=$3 WHERE owner=$4`,
	}
	reapAbandonedRunsSelectSQL = dbx.SQL{
		SQLite: `
SELECT id, session_id, parent_run_id, owner FROM fb_runs
WHERE status=?
  AND NOT EXISTS (SELECT 1 FROM fb_run_waits w WHERE w.run_id=fb_runs.id)
  AND (? = '' OR owner <> ? OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner))
  AND (owner=''
       OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner)
       OR (SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner) < ?)
ORDER BY created_at ASC, id ASC`,
		MySQL: `
SELECT id, session_id, parent_run_id, owner FROM fb_runs
WHERE status=?
  AND NOT EXISTS (SELECT 1 FROM fb_run_waits w WHERE w.run_id=fb_runs.id)
  AND (? = '' OR owner <> ? OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner))
  AND (owner=''
       OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner)
       OR (SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner) < ?)
ORDER BY created_at ASC, id ASC`,
		Postgres: `
SELECT id, session_id, parent_run_id, owner FROM fb_runs
WHERE status=$1
  AND NOT EXISTS (SELECT 1 FROM fb_run_waits w WHERE w.run_id=fb_runs.id)
  AND ($2 = '' OR owner <> $3 OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner))
  AND (owner=''
       OR NOT EXISTS (SELECT 1 FROM fb_run_owners o WHERE o.owner=fb_runs.owner)
       OR (SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner) < $4)
ORDER BY created_at ASC, id ASC`,
	}
	// reapAbandonedRunUpdateSQL reports the clock it stamped through RETURNING,
	// which only SQLite and PostgreSQL have; MySQL moves the row and reads the
	// clock back in the same transaction instead.
	reapAbandonedRunUpdateSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs
SET status=?, updated_at=?,
    started_at_ms=COALESCE(started_at_ms, created_at*1000),
    finished_at_ms=COALESCE(finished_at_ms, ` + clockExpr + `),
    worked_ms=COALESCE(worked_ms, ` + clockExpr + `-created_at*1000)
WHERE id=? AND status=? AND owner=?
RETURNING finished_at_ms`,
		Postgres: `
UPDATE fb_runs
SET status=$1, updated_at=$2,
    started_at_ms=COALESCE(started_at_ms, created_at*1000),
    finished_at_ms=COALESCE(finished_at_ms, ` + reapClockExprPostgres + `),
    worked_ms=COALESCE(worked_ms, ` + reapClockExprPostgres + `-created_at*1000)
WHERE id=$3 AND status=$4 AND owner=$5
RETURNING finished_at_ms`,
	}
	// reapAbandonedRunUpdateMySQLSQL is reapAbandonedRunUpdateSQL's MySQL arm.
	// MySQL runs a SET list left to right, each assignment reading what the
	// ones before it already wrote, so the two clock expressions must come
	// before the updated_at they fall back to: with updated_at assigned first
	// they would read the reap's own clock, and a run left behind by a process
	// that exited cleanly would be stamped as ending at reap time — days late,
	// with worked_ms inflated by the same time. The order is load-bearing, not
	// tidiness: pkg/memory/jobs.go's memJobClaimUpdateMySQL is ordered for the
	// same reason. The placeholders are position-bound to it —
	// (status, id, status, owner, updated_at) — so moving a SET item means
	// moving its argument.
	reapAbandonedRunUpdateMySQLSQL = dbx.SQL{
		MySQL: `
UPDATE fb_runs
SET status=?,
    started_at_ms=COALESCE(started_at_ms, created_at*1000),
    finished_at_ms=COALESCE(finished_at_ms, ` + reapClockExprMySQL + `),
    worked_ms=COALESCE(worked_ms, ` + reapClockExprMySQL + `-created_at*1000),
    updated_at=?
WHERE id=? AND status=? AND owner=?`,
	}
	reapAbandonedRunClockMySQLSQL = dbx.SQL{
		MySQL: `SELECT finished_at_ms FROM fb_runs WHERE id=?`,
	}
	reapAbandonedOwnersDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_run_owners WHERE heartbeat_at_ms < ?`,
		MySQL:    `DELETE FROM fb_run_owners WHERE heartbeat_at_ms < ?`,
		Postgres: `DELETE FROM fb_run_owners WHERE heartbeat_at_ms < $1`,
	}
	listRunsBySessionSQL = dbx.SQL{
		SQLite:   `SELECT ` + runColumns + "\nFROM fb_runs WHERE session_id=? ORDER BY updated_at DESC, created_at DESC LIMIT ?",
		MySQL:    `SELECT ` + runColumns + "\nFROM fb_runs WHERE session_id=? ORDER BY updated_at DESC, created_at DESC LIMIT ?",
		Postgres: `SELECT ` + runColumns + "\nFROM fb_runs WHERE session_id=$1 ORDER BY updated_at DESC, created_at DESC LIMIT $2",
	}
)

// reapClockExprMySQL and reapClockExprPostgres are clockExpr with the scalar
// two-argument max the other engines spell GREATEST; SQLite's max(X,Y) is not
// an aggregate and has no counterpart there.
const (
	// clockExpr is the reap's end-of-run clock: the owner's last heartbeat,
	// falling back to the row's own last write, and never earlier than the
	// run's start.
	clockExpr             = `MAX(COALESCE((SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner), updated_at*1000), created_at*1000)`
	reapClockExprMySQL    = `GREATEST(COALESCE((SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner), updated_at*1000), created_at*1000)`
	reapClockExprPostgres = `GREATEST(COALESCE((SELECT o.heartbeat_at_ms FROM fb_run_owners o WHERE o.owner=fb_runs.owner), updated_at*1000), created_at*1000)`
)

func (s *RunStore) CreateRun(ctx context.Context, sessionID, inputText string) (*Run, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	now := time.Now()
	r := &Run{
		ID:        uuid.NewString(),
		SessionID: strings.TrimSpace(sessionID),
		InputText: inputText,
		Status:    RunStatusRunning,
		CreatedAt: now.Unix(),
		UpdatedAt: now.Unix(),
	}
	if r.SessionID == "" {
		return nil, fmt.Errorf("a run belongs to a session; create the session first")
	}
	if err := s.insertNewPrimaryRun(ctx, r, now); err != nil {
		return nil, err
	}
	return r, nil
}

// CreateRunWithID inserts a run row with a caller-supplied id using the exact
// same atomic INSERT...WHERE NOT EXISTS statement as CreateRun, so the
// session's single-live-primary-run rule still holds across processes and
// replicas. created reports whether THIS call inserted the row: false with
// nil error means a primary-key collision (concurrent loser on the same id)
// re-read the winning row with GetRun and returned it unchanged.
func (s *RunStore) CreateRunWithID(ctx context.Context, id, sessionID, inputText string) (r *Run, created bool, err error) {
	if s == nil || s.DB == nil {
		return nil, false, fmt.Errorf("nil db")
	}
	id = strings.TrimSpace(id)
	now := time.Now()
	r = &Run{
		ID:        id,
		SessionID: strings.TrimSpace(sessionID),
		InputText: inputText,
		Status:    RunStatusRunning,
		CreatedAt: now.Unix(),
		UpdatedAt: now.Unix(),
	}
	if id == "" {
		return nil, false, fmt.Errorf("a run id is required")
	}
	if r.SessionID == "" {
		return nil, false, fmt.Errorf("a run belongs to a session; create the session first")
	}
	if err := s.insertNewPrimaryRun(ctx, r, now); err != nil {
		if dbx.IsUniqueViolation(err) {
			existing, getErr := s.GetRun(ctx, id)
			if getErr != nil {
				return nil, false, getErr
			}
			if existing != nil {
				return existing, false, nil
			}
		}
		return nil, false, err
	}
	return r, true, nil
}

func (s *RunStore) insertNewPrimaryRun(ctx context.Context, r *Run, now time.Time) error {
	// One statement decides and inserts: a session may hold at most one live
	// primary run — one parked on an approval, or one whose owner still
	// renews its lease. SQLite allows a single writer at a time, so the check
	// and the insert are atomic against every other process sharing this
	// database. A running row whose owner's lease has lapsed does not block:
	// the reaper is on its way to end it.
	args := append([]any{r.ID, r.SessionID, r.InputText, string(r.Status), strings.TrimSpace(s.Owner), r.CreatedAt, r.UpdatedAt,
		r.SessionID}, liveRunArgs(now)...)
	d := dbx.DialectOf(s.DB)
	ph := func(n int) string { return dbx.Placeholder(d, n) }
	query := `
INSERT INTO fb_runs(id, session_id, input_text, status, owner, created_at, updated_at)
SELECT ` + ph(1) + `, ` + ph(2) + `, ` + ph(3) + `, ` + ph(4) + `, ` + ph(5) + `, ` + ph(6) + `, ` + ph(7) + `
WHERE NOT EXISTS (
  SELECT 1 FROM fb_runs r
  WHERE r.session_id = ` + ph(8) + ` AND r.parent_run_id IS NULL
    AND ` + livePrimaryRunConditionFor(d, "r", 9) + `)`
	res, err := dbx.Exec(ctx, s.DB, query, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		refusal, err := s.liveRunRefusal(ctx, r.SessionID, now)
		if err != nil {
			return err
		}
		if refusal != nil {
			return refusal
		}
		return ErrSessionRunning
	}
	return nil
}

// liveRunRefusal names the live primary run blocking a new turn of the
// session, as one of the ErrSessionBusy family; nil when there is none.
func (s *RunStore) liveRunRefusal(ctx context.Context, sessionID string, now time.Time) (refusal error, err error) {
	// Parked or running, and whether this process is the one holding it. A
	// running blocker counts as live only while its owner renews its lease
	// (livePrimaryRunConditionFor), so a running row found here is always another
	// live surface's; a parked one blocks whatever its owner's lease says, so
	// the lease is read too, to tell a surface that is still there from one
	// that is gone.
	var status, owner string
	var ownerLive int
	d := dbx.DialectOf(s.DB)
	ph := func(n int) string { return dbx.Placeholder(d, n) }
	ownerLiveExpr := `EXISTS(SELECT 1 FROM fb_run_owners o WHERE o.owner = r.owner AND o.heartbeat_at_ms >= ` + ph(1) + `)`
	if d == dbx.Postgres {
		// PostgreSQL answers EXISTS with a boolean, which does not scan into
		// the int the caller reads.
		ownerLiveExpr = `CASE WHEN ` + ownerLiveExpr + ` THEN 1 ELSE 0 END`
	}
	query := `
SELECT r.status, r.owner,
  ` + ownerLiveExpr + `
FROM fb_runs r
WHERE r.session_id = ` + ph(2) + ` AND r.parent_run_id IS NULL AND ` + livePrimaryRunConditionFor(d, "r", 3) + `
ORDER BY r.updated_at DESC LIMIT 1`
	err = s.DB.QueryRowContext(ctx, query,
		append([]any{now.UnixMilli() - RunOwnerLease.Milliseconds(), strings.TrimSpace(sessionID)}, liveRunArgs(now)...)...).Scan(&status, &owner, &ownerLive)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	elsewhere := strings.TrimSpace(s.Owner) != "" &&
		ownerLive != 0 &&
		strings.TrimSpace(owner) != strings.TrimSpace(s.Owner)
	switch {
	case status == string(RunStatusWaitingAction) && elsewhere:
		return ErrSessionAwaitingApprovalElsewhere, nil
	case status == string(RunStatusWaitingAction):
		return ErrSessionAwaitingApproval, nil
	case elsewhere:
		return ErrSessionRunningElsewhere, nil
	default:
		return ErrSessionRunning, nil
	}
}

// SessionBusy reports, without creating anything, whether a new turn of the
// session would be refused right now: the same refusal CreateRun returns, or
// nil when the session is free. A surface that keeps a message without
// starting a run (an image refusal) asks this first, so the message never
// lands in a conversation another surface is running.
func (s *RunStore) SessionBusy(ctx context.Context, sessionID string) error {
	if s == nil || s.DB == nil {
		return nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	refusal, err := s.liveRunRefusal(ctx, sid, time.Now())
	if err != nil {
		return err
	}
	return refusal
}

func (s *RunStore) CreateSubagentRun(ctx context.Context, parentRunID, sessionID, inputPreview string) (*Run, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	parentRunID = strings.TrimSpace(parentRunID)
	if parentRunID == "" {
		return nil, fmt.Errorf("empty parent run id")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, fmt.Errorf("a subagent run belongs to the session of the run that dispatched it")
	}
	preview := strings.TrimSpace(inputPreview)
	if preview == "" {
		preview = "(subagent)"
	}
	now := time.Now().Unix()
	r := &Run{
		ID:          uuid.NewString(),
		SessionID:   sid,
		InputText:   preview,
		Status:      RunStatusRunning,
		ParentRunID: parentRunID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	// No session-exclusivity check: a subagent run belongs to a parent run
	// that is alive, and several of them may share one session.
	_, err := dbx.Exec(ctx, s.DB, createSubagentRunInsertSQL.For(dbx.DialectOf(s.DB)),
		r.ID, r.SessionID, r.ParentRunID, r.InputText, string(r.Status), strings.TrimSpace(s.Owner), r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return r, nil
}

func (s *RunStore) FailRunningDescendants(ctx context.Context, parentRunID string) error {
	return s.setRunningDescendantsStatus(ctx, parentRunID, RunStatusFailed)
}

// CancelRunningDescendants preserves the difference between a user-directed
// cancellation and an execution failure in durable run history.
func (s *RunStore) CancelRunningDescendants(ctx context.Context, parentRunID string) error {
	return s.setRunningDescendantsStatus(ctx, parentRunID, RunStatusCancelled)
}

func (s *RunStore) setRunningDescendantsStatus(ctx context.Context, parentRunID string, status RunStatus) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	parentRunID = strings.TrimSpace(parentRunID)
	if parentRunID == "" {
		return nil
	}
	now := time.Now().Unix()
	_, err := dbx.Exec(ctx, s.DB, setRunningDescendantsStatusSQL.For(dbx.DialectOf(s.DB)),
		parentRunID, string(status), now, string(RunStatusRunning), string(RunStatusWaitingAction))
	return err
}

func (s *RunStore) GetRun(ctx context.Context, id string) (*Run, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	r, err := scanRun(s.DB.QueryRowContext(ctx, `
SELECT `+runColumns+`
FROM fb_runs WHERE id=`+dbx.Placeholder(dbx.DialectOf(s.DB), 1), id))
	if err == sql.ErrNoRows {
		return nil, ErrRunNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

var runFinishedAtMillisSQL = dbx.SQL{
	SQLite:   `SELECT COALESCE(finished_at_ms, updated_at * 1000) FROM fb_runs WHERE id=?`,
	MySQL:    `SELECT COALESCE(finished_at_ms, updated_at * 1000) FROM fb_runs WHERE id=?`,
	Postgres: `SELECT COALESCE(finished_at_ms, updated_at * 1000) FROM fb_runs WHERE id=$1`,
}

// RunFinishedAtMillis returns the run's finished_at_ms (falling back to
// updated_at*1000 for rows that predate or skipped the stamp), or 0 when the
// row does not exist. Used by DB-truth dedup replay windows.
func (s *RunStore) RunFinishedAtMillis(ctx context.Context, id string) (int64, error) {
	if s == nil || s.DB == nil {
		return 0, fmt.Errorf("nil db")
	}
	var ms sql.NullInt64
	err := s.DB.QueryRowContext(ctx, runFinishedAtMillisSQL.For(dbx.DialectOf(s.DB)), strings.TrimSpace(id)).Scan(&ms)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if ms.Valid {
		return ms.Int64, nil
	}
	return 0, nil
}

// SessionUsage totals one session's conversation consumption over its run
// tree: the session's own runs and every descendant subagent run. A child run
// carries its parent's id in parent_run_id, and a continued subagent's run is
// recorded under its worker session rather than this one, so the tree is
// walked by parent link rather than filtered by session id. Every row holds
// only the calls its own run made (a subagent's calls never roll up into the
// run that dispatched it), so the sum counts each model call exactly once.
// Cache read/creation tokens and model-call counts ride in the same rows.
type SessionUsage struct {
	PromptTokens     int // uncached input: cache reads and writes are separate
	CompletionTokens int
	CacheReadTokens  int
	CacheWriteTokens int
	LLMCalls         int
	// LLMMs is the model-call time summed from each run's attempts (or the
	// run's stored usage_llm_ms when it has no attempt rows). The rate query
	// pairs only runs with time > 0; this total sums every run's time.
	LLMMs int
}

// LastRunUsage is one run's own usage. PromptTokens is the uncached input
// only — the provider's cache reads and writes are reported beside it — so
// what the run cost to send is the sum of the three.
type LastRunUsage struct {
	PromptTokens     int
	CompletionTokens int
	CacheReadTokens  int
	CacheWriteTokens int
	LLMCalls         int
	// LLMMs is the model-call time the run's summary carried; 0 for a run
	// stored before the column existed or one that never wrote it.
	LLMMs int
}

// SessionUsageForSession sums usage over the session's run tree. Every run
// counts whatever its status, including one still in flight: a run with
// attempt rows sums its settled physical attempts (so input/output/cache
// tokens, physical request count and model time are live), and a run with no
// attempt rows reads the usage stored on its row.
func (s *RunStore) SessionUsageForSession(ctx context.Context, sessionID string) (SessionUsage, error) {
	out := SessionUsage{}
	if s == nil || s.DB == nil {
		return out, fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return out, fmt.Errorf("empty session id")
	}
	rows, err := s.sessionUsageByRun(ctx, sid)
	if err != nil {
		return out, err
	}
	for _, u := range rows {
		out.PromptTokens += u.PromptTokens
		out.CompletionTokens += u.CompletionTokens
		out.CacheReadTokens += u.CacheReadTokens
		out.CacheWriteTokens += u.CacheWriteTokens
		out.LLMCalls += u.LLMCalls
		out.LLMMs += u.LLMMs
	}
	return out, nil
}

// sessionUsageByRun returns one usage figure per run in the session's run
// tree, preferring each run's attempt ledger over its end-of-run columns for
// every figure the ledger reported. Both SessionUsageForSession and
// SessionOutputRate read this one merge so their sources never diverge.
func (s *RunStore) sessionUsageByRun(ctx context.Context, sid string) ([]SessionUsage, error) {
	return s.usageByRun(ctx, sessionAttemptUsageRowsSQL, sessionRunUsageRowsSQL, sid)
}

// usageByRun merges the attempt-ledger sums into one usage row per run of the
// root set its two queries select (a session's run tree, the session's own
// top-level runs, or one run's tree). The attempt columns a request did not
// report stay at the run row's stored value, so the two sources never mix.
func (s *RunStore) usageByRun(ctx context.Context, attemptSQL, runRowsSQL dbx.SQL, arg string) ([]SessionUsage, error) {
	type attemptSum struct {
		count                                     int64
		prompt, completion, cacheRead, cacheWrite sql.NullInt64
		llmMs                                     sql.NullInt64
	}
	byRun := map[string]attemptSum{}
	arows, err := s.DB.QueryContext(ctx, attemptSQL.For(dbx.DialectOf(s.DB)), arg)
	if err != nil {
		return nil, err
	}
	for arows.Next() {
		var runID string
		var sum attemptSum
		if err := arows.Scan(&runID, &sum.count, &sum.prompt, &sum.completion,
			&sum.cacheRead, &sum.cacheWrite, &sum.llmMs); err != nil {
			arows.Close()
			return nil, err
		}
		byRun[runID] = sum
	}
	if err := arows.Err(); err != nil {
		arows.Close()
		return nil, err
	}
	arows.Close()

	rrows, err := s.DB.QueryContext(ctx, runRowsSQL.For(dbx.DialectOf(s.DB)), arg)
	if err != nil {
		return nil, err
	}
	defer rrows.Close()
	var out []SessionUsage
	for rrows.Next() {
		var runID string
		var u SessionUsage
		if err := rrows.Scan(&runID, &u.PromptTokens, &u.CompletionTokens,
			&u.CacheReadTokens, &u.CacheWriteTokens, &u.LLMCalls, &u.LLMMs); err != nil {
			return nil, err
		}
		if a, ok := byRun[runID]; ok {
			if a.prompt.Valid {
				u.PromptTokens = int(a.prompt.Int64)
			}
			if a.completion.Valid {
				u.CompletionTokens = int(a.completion.Int64)
			}
			if a.cacheRead.Valid {
				u.CacheReadTokens = int(a.cacheRead.Int64)
			}
			if a.cacheWrite.Valid {
				u.CacheWriteTokens = int(a.cacheWrite.Int64)
			}
			u.LLMCalls = int(a.count)
			if a.llmMs.Valid {
				u.LLMMs = int(a.llmMs.Int64)
			}
		}
		out = append(out, u)
	}
	return out, rrows.Err()
}

// LastRunUsageForSession reads the session's most recently completed turn: a
// top-level run of the session. A subagent run shares the session id of the
// run that dispatched it, and one finishing after its parent must not stand in
// for the user's last turn.
func (s *RunStore) LastRunUsageForSession(ctx context.Context, sessionID string) (LastRunUsage, error) {
	out := LastRunUsage{}
	if s == nil || s.DB == nil {
		return out, fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return out, fmt.Errorf("empty session id")
	}
	err := s.DB.QueryRowContext(ctx, lastRunUsageSQL.For(dbx.DialectOf(s.DB)),
		sid, string(RunStatusDone)).Scan(
		&out.PromptTokens, &out.CompletionTokens,
		&out.CacheReadTokens, &out.CacheWriteTokens,
		&out.LLMCalls, &out.LLMMs)
	return out, err
}

// SessionOutputRate returns the completion tokens and model-call time of the
// runs in this session's tree that recorded a model-call time, so the rate's
// numerator and denominator describe the same runs: a failed run that spent
// tokens but never wrote a duration must not inflate it.
func (s *RunStore) SessionOutputRate(ctx context.Context, sessionID string) (completionTokens int, llmMs int64, err error) {
	if s == nil || s.DB == nil {
		return 0, 0, fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return 0, 0, fmt.Errorf("empty session id")
	}
	rows, err := s.sessionUsageByRun(ctx, sid)
	if err != nil {
		return 0, 0, err
	}
	completionTokens, llmMs = sessionRateTotals(rows)
	return completionTokens, llmMs, nil
}

// SetRunUsage persists a run's aggregated provider usage, cache traffic
// included. The figures come from the run's own usage accumulator, so every
// model call the run made — the loop's requests and any local compaction — is
// already summed in, and no call a subagent run made is.
func (s *RunStore) SetRunUsage(ctx context.Context, runID string, usage LastRunUsage) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("empty run id")
	}
	if usage.PromptTokens < 0 {
		usage.PromptTokens = 0
	}
	if usage.CompletionTokens < 0 {
		usage.CompletionTokens = 0
	}
	if usage.CacheReadTokens < 0 {
		usage.CacheReadTokens = 0
	}
	if usage.CacheWriteTokens < 0 {
		usage.CacheWriteTokens = 0
	}
	if usage.LLMCalls < 0 {
		usage.LLMCalls = 0
	}
	if usage.LLMMs < 0 {
		usage.LLMMs = 0
	}
	now := time.Now().Unix()
	_, err := dbx.Exec(ctx, s.DB, setRunUsageSQL.For(dbx.DialectOf(s.DB)),
		usage.PromptTokens, usage.CompletionTokens,
		usage.CacheReadTokens, usage.CacheWriteTokens, usage.LLMCalls,
		usage.LLMMs, now, runID)
	return err
}

// SetWaitingAction parks the run at one approval. run_id is the primary key,
// so the upsert replaces whatever the run was waiting on before — the old row
// is gone in the same statement that writes the new one, and no DELETE is
// needed to keep one wait per run.
func (s *RunStore) SetWaitingAction(ctx context.Context, runID string, w Wait) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	now := time.Now().Unix()
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, setWaitingActionUpsertSQL.For(tx.Dialect()),
		runID, w.ActionID, w.ToolName, w.ToolInputJSON, MarshalWaitSessionSnapshot(w.SessionSnapshot),
		w.AgentID, w.SubagentType, nullIfEmpty(w.SubagentRunID), w.SandboxProfile, w.RequestedProfile, boolInt(w.ProfileElevation),
		w.ResumeOwner, waitClaimedAtValue(w.ResumeClaimedAt), strings.TrimSpace(w.ResumePhase), now, now); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, setRunWaitingActionSQL.For(tx.Dialect()), string(RunStatusWaitingAction), now, runID); err != nil {
		return err
	}
	return tx.Commit()
}

func waitClaimedAtValue(ms int64) any {
	if ms <= 0 {
		return nil
	}
	return ms
}

// SetWaitSessionSnapshot replaces the session snapshot of runID's wait on
// actionID, leaving the rest of the row — its owner lease among it — as it is.
func (s *RunStore) SetWaitSessionSnapshot(ctx context.Context, runID, actionID string, snapshot []llm.Message) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	runID = strings.TrimSpace(runID)
	actionID = strings.TrimSpace(actionID)
	if runID == "" || actionID == "" {
		return fmt.Errorf("run id and action id are required")
	}
	res, err := dbx.Exec(ctx, s.DB, setWaitSessionSnapshotSQL.For(dbx.DialectOf(s.DB)),
		MarshalWaitSessionSnapshot(snapshot), time.Now().Unix(), runID, actionID)
	if err != nil {
		return err
	}
	if changed, _ := res.RowsAffected(); changed == 0 {
		return ErrNoWaitContinuation
	}
	return nil
}

// waitColumns is the one fb_run_waits column list; scanWait is its one reader.
// subagent_run_id is the only nullable column in it and reads as "".
const waitColumns = `run_id, action_id, tool_name, tool_input_json, session_snapshot_json,
  agent_id, subagent_type, subagent_run_id, sandbox_profile, requested_profile, profile_elevation,
  resume_owner, resume_claimed_at_ms, resume_phase, created_at, updated_at`

func scanWait(scanner interface{ Scan(...any) error }) (Wait, error) {
	var w Wait
	var subagentRunID sql.NullString
	var claimedAt sql.NullInt64
	var elevation int
	if err := scanner.Scan(&w.RunID, &w.ActionID, &w.ToolName, &w.ToolInputJSON, &w.SessionSnapshotJSON,
		&w.AgentID, &w.SubagentType, &subagentRunID, &w.SandboxProfile, &w.RequestedProfile, &elevation,
		&w.ResumeOwner, &claimedAt, &w.ResumePhase, &w.CreatedAt, &w.UpdatedAt); err != nil {
		return Wait{}, err
	}
	w.SubagentRunID = subagentRunID.String
	if claimedAt.Valid {
		w.ResumeClaimedAt = claimedAt.Int64
	}
	w.ProfileElevation = elevation != 0
	return w, nil
}

func (s *RunStore) SessionHasRunWaitingOnToolApproval(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.DB == nil {
		return false, nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false, nil
	}
	var n int
	err := s.DB.QueryRowContext(ctx, sessionHasRunWaitingOnToolApprovalSQL.For(dbx.DialectOf(s.DB)), sid, string(RunStatusWaitingAction)).Scan(&n)
	if err != nil {
		return false, err
	}
	return n != 0, nil
}

func (s *RunStore) FirstWaitingRunIDForSession(ctx context.Context, sessionID string) (string, error) {
	if s == nil || s.DB == nil {
		return "", nil
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", nil
	}
	var rid string
	err := s.DB.QueryRowContext(ctx, firstWaitingRunIDForSessionSQL.For(dbx.DialectOf(s.DB)),
		sid, string(RunStatusWaitingAction)).Scan(&rid)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(rid), nil
}

func (s *RunStore) FindRunByAction(ctx context.Context, actionID string) (string, *Wait, error) {
	if s == nil || s.DB == nil {
		return "", nil, fmt.Errorf("nil db")
	}
	w, err := scanWait(s.DB.QueryRowContext(ctx, `
SELECT `+waitColumns+`
FROM fb_run_waits WHERE action_id=`+dbx.Placeholder(dbx.DialectOf(s.DB), 1), actionID))
	if err == sql.ErrNoRows {
		return "", nil, ErrRunNotFound
	}
	if err != nil {
		return "", nil, err
	}
	w.SessionSnapshot = ParseWaitSessionSnapshot(w.SessionSnapshotJSON)
	return w.RunID, &w, nil
}

// waitRecoveryScan builds the recovery scan over waits whose action has been
// decided, oldest first, optionally restricted to one conversation.
//
// The restriction is what keeps a report where it belongs. Recovery does not
// only tidy rows: it fails the run it recovers and tells a user their approval
// was interrupted. A surface that speaks for one conversation therefore passes
// that conversation's id, and continuations belonging to other conversations
// stay in the outbox until the surface that owns them opens. The empty string
// scans every session and belongs to a multi-session server, which publishes
// each report onto the event stream of the session that owns it instead.
//
// Ancestry, not session_id alone, is the boundary: a subagent's run records the
// agent session that dispatched it, so a nested subagent's run carries its
// parent's worker session rather than the conversation. Walking parent_run_id
// down from the conversation's own runs reaches every one of them.
func waitRecoveryScan(d dbx.Dialect, columns, sessionID string, limit int) (string, []any) {
	sessionID = strings.TrimSpace(sessionID)
	// PostgreSQL refuses a SELECT DISTINCT whose ORDER BY names an expression
	// the select list does not carry ("for SELECT DISTINCT, ORDER BY
	// expressions must appear in select list", SQLSTATE 42P10), and MySQL
	// rejects the same shape ("Expression #1 of ORDER BY clause is not in
	// SELECT list ... incompatible with DISTINCT", Error 3065). This scan
	// orders by w.updated_at, which the wait row's own columns do not include.
	// DISTINCT buys nothing here: fb_run_waits.action_id is UNIQUE and the
	// conversation_runs join is on that table's primary key, so one wait row
	// can appear at most once. Dropping it for both is therefore the same
	// result set — and the SQLite statement, which must stay byte-identical,
	// is untouched.
	if d == dbx.Postgres || d == dbx.MySQL {
		columns = strings.TrimPrefix(columns, "DISTINCT ")
	}
	if limit > 5000 {
		limit = 5000
	}
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	query, args := "", []any{}
	if sessionID != "" {
		query = `
WITH RECURSIVE conversation_runs(id) AS (
	SELECT id FROM fb_runs WHERE session_id=` + next() + `
	UNION
	SELECT r.id FROM fb_runs r JOIN conversation_runs c ON r.parent_run_id=c.id
)`
		args = append(args, sessionID)
	}
	query += "\nSELECT " + columns + `
FROM fb_run_waits w
JOIN fb_actions a ON a.id=w.action_id`
	if sessionID != "" {
		query += `
JOIN conversation_runs c ON c.id=w.run_id`
	}
	query += `
WHERE a.status<>` + next() + `
	ORDER BY w.updated_at ASC, w.action_id ASC`
	args = append(args, string(ActionPending))
	if limit > 0 {
		query += ` LIMIT ` + next()
		args = append(args, limit)
	}
	return query, args
}

// ListResolvedWaitActionIDs finds decisions that were committed while their
// continuation snapshot still exists, and that no live process is already
// driving. A fresh process uses this as its durable approval outbox:
// ClaimResume supplies the unique execution claim and the wait is deleted only
// after the resumed run settles.
//
// The lease test belongs here rather than in each caller: every forebrain on this
// machine shares one state database, and recovery reaches decisions this scan
// does not resume but ends — a cancelled, expired or errored action fails its
// run outright. Without it, a second instance ends runs the first is still
// driving.
//
// sessionID is the conversation boundary; see waitRecoveryScan.
func (s *RunStore) ListResolvedWaitActionIDs(ctx context.Context, sessionID string, limit int) ([]string, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	query, args := waitRecoveryScan(dbx.DialectOf(s.DB), `DISTINCT w.action_id, w.resume_owner, w.resume_claimed_at_ms, w.resume_phase`, sessionID, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	var ids []string
	for rows.Next() {
		var id string
		var wait Wait
		var claimedAt sql.NullInt64
		if err := rows.Scan(&id, &wait.ResumeOwner, &claimedAt, &wait.ResumePhase); err != nil {
			return nil, err
		}
		if claimedAt.Valid {
			wait.ResumeClaimedAt = claimedAt.Int64
		}
		if wait.ResumePhase == WaitResumePhaseExecutionStarted || wait.ResumePhase == WaitResumePhaseUncertain {
			continue
		}
		if wait.resumeLeaseFresh(now) {
			continue
		}
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// ListUncertainResolvedWaits returns continuations whose durable execution
// fence was crossed but whose wait was never cleared, and whose owner has
// stopped renewing its lease. They may have performed an external side effect,
// so startup recovery must surface them as interrupted instead of invoking the
// tool again.
//
// The lease is what separates an abandoned continuation from a live one. Every
// forebrain on this machine shares one state database, so without that test a
// second instance reads the first instance's running tool as a dead process's
// leftovers: it reports an interrupted approval the user never had, and fails a
// run the other process is still driving.
//
// sessionID is the conversation boundary; see waitRecoveryScan.
func (s *RunStore) ListUncertainResolvedWaits(ctx context.Context, sessionID string, limit int) ([]Wait, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	query, args := waitRecoveryScan(dbx.DialectOf(s.DB), `w.`+strings.Join(strings.Split(waitColumns, ", "), ", w."), sessionID, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	var out []Wait
	for rows.Next() {
		wait, err := scanWait(rows)
		if err != nil {
			return nil, err
		}
		wait.SessionSnapshot = ParseWaitSessionSnapshot(wait.SessionSnapshotJSON)
		if wait.ResumePhase == WaitResumePhaseExecutionStarted && !wait.resumeLeaseFresh(now) {
			out = append(out, wait)
		}
	}
	return out, rows.Err()
}

// MarkWaitResumeOwner fences the generic resume path while an in-process
// subagent loop owns the continuation. The marker remains durable; a new
// process has a different owner and can recover a resolved wait.
func (s *RunStore) MarkWaitResumeOwner(ctx context.Context, runID, actionID, owner string) error {
	_, owned, found, err := s.claimWaitResume(ctx, runID, actionID, owner, true)
	if err != nil {
		return err
	}
	if !found {
		return ErrNoWaitContinuation
	}
	if !owned {
		return fmt.Errorf("approval continuation is owned by another live process")
	}
	return nil
}

// ClaimWaitResume atomically acquires an unowned or stale durable continuation
// lease. It returns false while another live owner holds the row, when this
// owner already claimed it, or when the row changed before the compare-and-swap.
// Callers must acquire this claim before executing a recovery continuation;
// in-memory run-controller claims alone cannot fence multiple processes that
// share one state database.
func (s *RunStore) ClaimWaitResume(ctx context.Context, runID, actionID, owner string) (bool, error) {
	claimed, _, _, err := s.claimWaitResume(ctx, runID, actionID, owner, false)
	return claimed, err
}

// WaitResumeOwnedBy verifies the durable fence immediately before an owner
// crosses the approval gate. It intentionally does not refresh the lease.
func (s *RunStore) WaitResumeOwnedBy(ctx context.Context, runID, actionID, owner string) (bool, error) {
	if s == nil || s.DB == nil {
		return false, fmt.Errorf("nil db")
	}
	var owned bool
	err := s.DB.QueryRowContext(ctx, waitResumeOwnedBySQL.For(dbx.DialectOf(s.DB)),
		strings.TrimSpace(owner), strings.TrimSpace(runID), strings.TrimSpace(actionID)).Scan(&owned)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return owned, nil
}

// ReleaseWaitResumeOwner relinquishes a claim that failed before execution
// started. The owner and phase predicates are the whole decision in one
// UPDATE: a row another process owns, or one that crossed its execution
// fence, does not move. Zero rows then distinguish "not this owner's row"
// (nothing to do) from the fenced refusal.
func (s *RunStore) ReleaseWaitResumeOwner(ctx context.Context, runID, actionID, owner string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	owner = strings.TrimSpace(owner)
	res, err := dbx.Exec(ctx, s.DB, releaseWaitResumeOwnerUpdateSQL.For(dbx.DialectOf(s.DB)),
		time.Now().Unix(), strings.TrimSpace(runID), strings.TrimSpace(actionID), owner,
		WaitResumePhaseExecutionStarted, WaitResumePhaseUncertain)
	if err != nil {
		return err
	}
	if changed, _ := res.RowsAffected(); changed == 1 {
		return nil
	}
	var resumeOwner, resumePhase string
	err = s.DB.QueryRowContext(ctx, releaseWaitResumeOwnerSelectSQL.For(dbx.DialectOf(s.DB)),
		strings.TrimSpace(runID), strings.TrimSpace(actionID)).Scan(&resumeOwner, &resumePhase)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if resumeOwner != owner {
		return nil
	}
	return fmt.Errorf("approval continuation already crossed its execution fence")
}

// BeginWaitResumeExecution atomically crosses the point after which automatic
// replay is unsafe. The owner predicate is the fencing token: if a stale
// process lost its lease, it cannot start the tool after the new owner wins.
func (s *RunStore) BeginWaitResumeExecution(ctx context.Context, runID, actionID, owner string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	runID, actionID, owner = strings.TrimSpace(runID), strings.TrimSpace(actionID), strings.TrimSpace(owner)
	if runID == "" || actionID == "" || owner == "" {
		return fmt.Errorf("run id, action id, and resume owner are required")
	}
	res, err := dbx.Exec(ctx, s.DB, beginWaitResumeExecutionUpdateSQL.For(dbx.DialectOf(s.DB)),
		WaitResumePhaseExecutionStarted, time.Now().UTC().UnixMilli(), time.Now().Unix(),
		runID, actionID, owner, WaitResumePhaseExecutionStarted, WaitResumePhaseUncertain)
	if err != nil {
		return err
	}
	if changed, _ := res.RowsAffected(); changed == 1 {
		return nil
	}
	var resumeOwner, resumePhase string
	err = s.DB.QueryRowContext(ctx, beginWaitResumeExecutionSelectSQL.For(dbx.DialectOf(s.DB)),
		runID, actionID).Scan(&resumeOwner, &resumePhase)
	if err == sql.ErrNoRows {
		return ErrRunNotFound
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(resumeOwner) != owner {
		return fmt.Errorf("approval continuation fence is not owned by this process")
	}
	return fmt.Errorf("approval continuation execution already started")
}

// MarkWaitResumeUncertain makes startup classification idempotent while
// retaining the original action, tool input and snapshot for diagnosis. A row
// already marked, or already gone, is success.
func (s *RunStore) MarkWaitResumeUncertain(ctx context.Context, runID, actionID string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	res, err := dbx.Exec(ctx, s.DB, markWaitResumeUncertainUpdateSQL.For(dbx.DialectOf(s.DB)),
		WaitResumePhaseUncertain, time.Now().Unix(), strings.TrimSpace(runID), strings.TrimSpace(actionID), WaitResumePhaseExecutionStarted)
	if err != nil {
		return err
	}
	if changed, _ := res.RowsAffected(); changed == 1 {
		return nil
	}
	var resumePhase string
	err = s.DB.QueryRowContext(ctx, markWaitResumeUncertainSelectSQL.For(dbx.DialectOf(s.DB)),
		strings.TrimSpace(runID), strings.TrimSpace(actionID)).Scan(&resumePhase)
	if err == sql.ErrNoRows || resumePhase == WaitResumePhaseUncertain {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("approval continuation has not started execution")
}

// claimWaitResume is the durable continuation lease claim. Every fencing
// rule is a predicate of one UPDATE — a protected phase only its own owner
// may refresh, an unowned or timestamp-less or stale lease claimable by
// anyone — so a second process never sees a half-written claim. When the
// statement matches nothing, one SELECT reports whether the continuation
// exists and who holds it, which is the (found, owned) answer the callers
// turn into their own errors.
func (s *RunStore) claimWaitResume(ctx context.Context, runID, actionID, owner string, refreshSame bool) (claimed bool, owned bool, found bool, err error) {
	if s == nil || s.DB == nil {
		return false, false, false, fmt.Errorf("nil db")
	}
	runID = strings.TrimSpace(runID)
	actionID = strings.TrimSpace(actionID)
	owner = strings.TrimSpace(owner)
	if runID == "" || actionID == "" || owner == "" {
		return false, false, false, fmt.Errorf("run id, action id, and resume owner are required")
	}
	now := time.Now().UTC()
	staleBefore := now.UnixMilli() - WaitResumeLease.Milliseconds()
	res, err := dbx.Exec(ctx, s.DB, claimWaitResumeUpdateSQL.For(dbx.DialectOf(s.DB)),
		owner, now.UnixMilli(), WaitResumePhaseClaimed, now.Unix(),
		runID, actionID,
		refreshSame, owner,
		WaitResumePhaseExecutionStarted, WaitResumePhaseUncertain, staleBefore)
	if err != nil {
		return false, false, true, err
	}
	if changed, _ := res.RowsAffected(); changed == 1 {
		return true, true, true, nil
	}
	var resumeOwner string
	err = s.DB.QueryRowContext(ctx, claimWaitResumeSelectSQL.For(dbx.DialectOf(s.DB)),
		runID, actionID).Scan(&resumeOwner)
	if err == sql.ErrNoRows {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, true, err
	}
	return false, strings.TrimSpace(resumeOwner) == owner, true, nil
}

func (s *RunStore) ClearWait(ctx context.Context, runID string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	_, err := dbx.Exec(ctx, s.DB, clearWaitSQL.For(dbx.DialectOf(s.DB)), runID)
	return err
}

func (s *RunStore) GetWaitForRun(ctx context.Context, runID string) (*Wait, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, nil
	}
	w, err := scanWait(s.DB.QueryRowContext(ctx, `
SELECT `+waitColumns+`
FROM fb_run_waits WHERE run_id=`+dbx.Placeholder(dbx.DialectOf(s.DB), 1), runID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w.SessionSnapshot = ParseWaitSessionSnapshot(w.SessionSnapshotJSON)
	return &w, nil
}

// SetStatus records where the run stands. A failure's text is not stored with
// it: the failure is an event the surface that ran the turn publishes, exactly
// once, not something the storage layer authors.
//
// A run ends once. The condition below is the same first-writer-wins rule
// StampRunTiming applies to the clock: a terminal row is never moved, not to
// another terminal state and not back to running, and moving a run back to
// running (an approval resume) is only legal from the two alive states. The
// caller's signature is unchanged; a transition the rule refuses simply
// changes nothing.
func (s *RunStore) SetStatus(ctx context.Context, runID string, st RunStatus) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	switch st {
	case RunStatusRunning:
		// Resuming past an approval re-stamps the driver: the lease that
		// vouches for this run now belongs to whoever continued it.
		_, err := dbx.Exec(ctx, s.DB, setRunStatusRunningSQL.For(dbx.DialectOf(s.DB)),
			string(st), strings.TrimSpace(s.Owner), time.Now().Unix(), runID,
			string(RunStatusWaitingAction), string(RunStatusRunning))
		return err
	case RunStatusDone, RunStatusFailed, RunStatusCancelled:
		_, err := dbx.Exec(ctx, s.DB, setRunStatusTerminalSQL.For(dbx.DialectOf(s.DB)),
			string(st), time.Now().Unix(), runID, string(RunStatusRunning), string(RunStatusWaitingAction))
		return err
	case RunStatusWaitingAction:
		_, err := dbx.Exec(ctx, s.DB, setRunStatusWaitingSQL.For(dbx.DialectOf(s.DB)),
			string(st), time.Now().Unix(), runID, string(RunStatusRunning))
		return err
	default:
		return fmt.Errorf("unknown run status %q", st)
	}
}

// SessionHasLiveRun reports whether the session holds a live primary run —
// the same predicate CreateRun refuses a second one for.
func (s *RunStore) SessionHasLiveRun(ctx context.Context, sessionID string) (bool, error) {
	if s == nil || s.DB == nil {
		return false, fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false, nil
	}
	var live int
	d := dbx.DialectOf(s.DB)
	existsExpr := `EXISTS(
  SELECT 1 FROM fb_runs r
  WHERE r.session_id=` + dbx.Placeholder(d, 1) + ` AND r.parent_run_id IS NULL
    AND ` + livePrimaryRunConditionFor(d, "r", 2) + `)`
	if d == dbx.Postgres {
		// PostgreSQL answers EXISTS with a boolean, which does not scan into
		// the int the caller reads.
		existsExpr = `CASE WHEN ` + existsExpr + ` THEN 1 ELSE 0 END`
	}
	query := `
SELECT ` + existsExpr
	err := s.DB.QueryRowContext(ctx, query,
		append([]any{sid}, liveRunArgs(time.Now())...)...).Scan(&live)
	if err != nil {
		return false, err
	}
	return live != 0, nil
}

// FirstPrimaryRunID returns the session's oldest primary run. A fire's run is
// the first primary run of its session — the fire's session is born empty,
// with nothing else in it — which is what makes one session name the fire's
// run from before the run exists until after it ends. Subagent runs are not
// the conversation's; a session with no primary run has none.
func (s *RunStore) FirstPrimaryRunID(ctx context.Context, sessionID string) (string, error) {
	if s == nil || s.DB == nil {
		return "", fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", nil
	}
	var id string
	err := s.DB.QueryRowContext(ctx, firstPrimaryRunIDSQL.For(dbx.DialectOf(s.DB)), sid).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

// LivePrimaryInput returns the input of the session's live primary run — the
// one line that says what the conversation is doing right now — truncated to
// 120 runes, or the empty string when the session is idle (plan 195 §3.3).
// Waiting on an approval counts as live: the question it stopped on is still
// what it is doing.
func (s *RunStore) LivePrimaryInput(ctx context.Context, sessionID string) (string, error) {
	if s == nil || s.DB == nil {
		return "", fmt.Errorf("nil db")
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", nil
	}
	var input string
	err := s.DB.QueryRowContext(ctx, livePrimaryInputSQL.For(dbx.DialectOf(s.DB)),
		sid, string(RunStatusRunning), string(RunStatusWaitingAction)).Scan(&input)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	runes := []rune(input)
	if len(runes) > 120 {
		return string(runes[:120]), nil
	}
	return input, nil
}

// HoldOwnerLease registers this store's owner and keeps its heartbeat fresh
// until the returned stop is called. Registration happens synchronously — a
// caller that ignored an error here would create runs no lease vouches for.
// Renewal failures are logged and retried on the next beat: one missed write
// must not deregister a live process. stop ends the loop and deletes the
// owner's row, so any run this process failed to settle is immediately
// readable as abandoned.
func (s *RunStore) HoldOwnerLease(ctx context.Context) (stop func(), err error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	owner := strings.TrimSpace(s.Owner)
	if owner == "" {
		return nil, fmt.Errorf("a run store without an owner cannot hold a lease")
	}
	renew := func(ctx context.Context) error {
		_, err := dbx.Exec(ctx, s.DB, runOwnerLeaseUpsertSQL.For(dbx.DialectOf(s.DB)),
			owner, time.Now().UnixMilli())
		return err
	}
	if err := renew(ctx); err != nil {
		return nil, err
	}
	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(RunOwnerLease / 6)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if err := renew(loopCtx); err != nil {
					slog.Warn("run owner lease renewal failed", "owner", owner, "err", err)
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
			if _, err := dbx.Exec(context.Background(), s.DB, runOwnerLeaseDeleteSQL.For(dbx.DialectOf(s.DB)), owner); err != nil {
				slog.Warn("run owner lease deregistration failed", "owner", owner, "err", err)
			}
		})
	}, nil
}

// ErrSQLiteMultiHost is the refusal a gateway makes when its state database is
// SQLite and a live gateway replica is already registered on another host
// (plan 213 §3.5, design §2.7.9). SQLite on shared storage is not safe for two
// writers, so the second host stops instead of corrupting the first one's data;
// the message names the configuration that fixes it.
var ErrSQLiteMultiHost = errors.New("多副本部署需要 MySQL 或 PostgreSQL（forebrain.yaml 的 database.url）")

// liveOtherOwnerAnyKindSQL finds any other live owner row (any kind, any host)
// with a fresh heartbeat that is not this process's own lease row.
var liveOtherOwnerAnyKindSQL = dbx.SQL{
	SQLite:   `SELECT owner, kind FROM fb_run_owners WHERE heartbeat_at_ms >= ? AND owner <> ? LIMIT 1`,
	MySQL:    `SELECT owner, kind FROM fb_run_owners WHERE heartbeat_at_ms >= ? AND owner <> ? LIMIT 1`,
	Postgres: `SELECT owner, kind FROM fb_run_owners WHERE heartbeat_at_ms >= $1 AND owner <> $2 LIMIT 1`,
}

// liveGatewayOwnerHostSQL finds a live gateway replica registered on a host
// other than selfHost. A row that names no host is not evidence of another
// machine — only a replica that could resolve its own hostname writes one — so
// it is left out rather than read as a mismatch.
var liveGatewayOwnerHostSQL = dbx.SQL{
	SQLite: `
SELECT host FROM fb_run_owners
WHERE kind=? AND heartbeat_at_ms >= ? AND host <> ? AND host <> ''
LIMIT 1`,
	MySQL: `
SELECT host FROM fb_run_owners
WHERE kind=? AND heartbeat_at_ms >= ? AND host <> ? AND host <> ''
LIMIT 1`,
	Postgres: `
SELECT host FROM fb_run_owners
WHERE kind=$1 AND heartbeat_at_ms >= $2 AND host <> $3 AND host <> ''
LIMIT 1`,
}

// CheckSQLiteSingleHost refuses a SQLite state database that a gateway on
// another host is already using. Only a gateway asks: a terminal shares
// SQLite with the gateway on its own machine as it always has, and a
// non-SQLite database is the supported multi-replica engine, where the check
// is a no-op.
//
// selfHost is the name this machine is known by; the caller passes the same
// value it registered, so a replica never refuses against its own row.
func (s *RunStore) CheckSQLiteSingleHost(ctx context.Context, selfHost string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	if dbx.DialectOf(s.DB) != dbx.SQLite {
		return nil
	}
	if s.SingleProcess {
		var owner, kind string
		err := s.DB.QueryRowContext(ctx, liveOtherOwnerAnyKindSQL.For(dbx.DialectOf(s.DB)),
			time.Now().UnixMilli()-RunOwnerLease.Milliseconds(), strings.TrimSpace(s.Owner)).Scan(&owner, &kind)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			return err
		}
		return fmt.Errorf("%w: single_process=true（形态 A 单进程前提）拒绝启动：本库已有其它存活 owner %s（kind=%s，含同主机/终端进程）在使用；任何终端或运维工具均不得打开同一 NAS 库", ErrSQLiteMultiHost, owner, kind)
	}
	var host string
	err := s.DB.QueryRowContext(ctx, liveGatewayOwnerHostSQL.For(dbx.SQLite),
		RunOwnerKindGateway, time.Now().UnixMilli()-RunOwnerLease.Milliseconds(), strings.TrimSpace(selfHost)).Scan(&host)
	switch {
	case err == sql.ErrNoRows:
		return nil
	case err != nil:
		return err
	}
	return fmt.Errorf("%w: 另一台主机 %s 上已有一个存活的网关副本", ErrSQLiteMultiHost, host)
}

// liveReplicaPeerSQL reads the replicas whose heartbeat is still fresh and that
// registered an address. A replica that registered none — a terminal, or a
// gateway that could not work out where its peers reach it — contributes
// nothing, because nothing can be sent to it.
var liveReplicaPeerSQL = dbx.SQL{
	SQLite: `
SELECT owner, internal_addr, kind FROM fb_run_owners
WHERE heartbeat_at_ms >= ? AND internal_addr <> ''
ORDER BY owner`,
	MySQL: `
SELECT owner, internal_addr, kind FROM fb_run_owners
WHERE heartbeat_at_ms >= ? AND internal_addr <> ''
ORDER BY owner`,
	Postgres: `
SELECT owner, internal_addr, kind FROM fb_run_owners
WHERE heartbeat_at_ms >= $1 AND internal_addr <> ''
ORDER BY owner`,
}

// LiveReplicaPeers returns every replica that is heartbeating right now and can
// be reached, this process included: the set a replica-wide operation is
// broadcast to (plan 213 §3.2), and the set a peer request may have come from.
func (s *RunStore) LiveReplicaPeers(ctx context.Context) ([]ReplicaPeer, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	rows, err := s.DB.QueryContext(ctx, liveReplicaPeerSQL.For(dbx.DialectOf(s.DB)),
		time.Now().UnixMilli()-RunOwnerLease.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReplicaPeer
	for rows.Next() {
		var owner, addr, kind string
		if err := rows.Scan(&owner, &addr, &kind); err != nil {
			return nil, err
		}
		if strings.TrimSpace(addr) == "" {
			continue
		}
		out = append(out, ReplicaPeer{
			Owner:        strings.TrimSpace(owner),
			InternalAddr: strings.TrimSpace(addr),
			Kind:         strings.TrimSpace(kind),
		})
	}
	return out, rows.Err()
}

// LiveReplicaAddrs returns the internal addresses of the live replicas, which is
// what a peer request's source address is checked against.
func (s *RunStore) LiveReplicaAddrs(ctx context.Context) ([]string, error) {
	peers, err := s.LiveReplicaPeers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(peers))
	for _, peer := range peers {
		out = append(out, peer.InternalAddr)
	}
	return out, nil
}

// ReplicaPeer is the registered replica that owns a conversation's live run: who
// it is, where the other replicas reach it, and what kind of process it is.
type ReplicaPeer struct {
	Owner        string
	InternalAddr string
	Kind         string
}

// liveRunPeerSQL is LiveRunPeer's shape with the dialect's placeholders left
// open: the join's cutoff and the session take the first two, and the live-run
// predicate that follows is numbered from there by
// livePrimaryRunConditionFor, exactly as liveRunRefusal numbers it.
const liveRunPeerSQL = `
SELECT r.owner, o.internal_addr, o.kind
FROM fb_runs r
JOIN fb_run_owners o ON o.owner = r.owner AND o.heartbeat_at_ms >= %s
WHERE r.session_id = %s AND r.parent_run_id IS NULL AND %s
ORDER BY r.updated_at DESC LIMIT 1`

// LiveRunPeer returns the replica that owns the session's live primary run and
// can be reached over the internal network, or nil when the conversation is
// not running elsewhere: no live run, a run this process owns, a run whose
// owner is a terminal (which serves no internal endpoint), or one whose owner
// registered no address. The gateway relays a browser connection to exactly
// this replica (plan 213 §3.2).
func (s *RunStore) LiveRunPeer(ctx context.Context, sessionID string) (*ReplicaPeer, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	d := dbx.DialectOf(s.DB)
	cutoff := time.Now().UnixMilli() - RunOwnerLease.Milliseconds()
	query := fmt.Sprintf(liveRunPeerSQL,
		dbx.Placeholder(d, 1), dbx.Placeholder(d, 2), livePrimaryRunConditionFor(d, "r", 3))
	args := append([]any{cutoff, strings.TrimSpace(sessionID)}, liveRunArgs(time.Now())...)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var owner, addr, kind string
	if err := rows.Scan(&owner, &addr, &kind); err != nil {
		return nil, err
	}
	if strings.TrimSpace(owner) == strings.TrimSpace(s.Owner) {
		return nil, nil
	}
	if kind != RunOwnerKindGateway || strings.TrimSpace(addr) == "" {
		return nil, nil
	}
	return &ReplicaPeer{Owner: owner, InternalAddr: strings.TrimSpace(addr), Kind: kind}, nil
}

// HoldOwnerLease created: what it is (RunOwnerKindGateway or
// RunOwnerKindTerminal), which machine it runs on, and — for a gateway — the
// address the other replicas reach it at. A terminal passes an empty
// internalAddr: it serves no internal endpoint, so no other replica ever
// forwards to it, and an empty address is how the row says so.
//
// It is called once, after HoldOwnerLease, and a failure is fatal to the
// process that makes it: a replica the database cannot describe is one the
// others would forward to blindly, or refuse to forward to at all.
func (s *RunStore) RegisterReplica(ctx context.Context, kind, internalAddr, host string) error {
	if s == nil || s.DB == nil {
		return fmt.Errorf("nil db")
	}
	owner := strings.TrimSpace(s.Owner)
	if owner == "" {
		return fmt.Errorf("a run store without an owner cannot register a replica")
	}
	_, err := dbx.Exec(ctx, s.DB, runOwnerLeaseProfileSQL.For(dbx.DialectOf(s.DB)),
		strings.TrimSpace(internalAddr), strings.TrimSpace(host), strings.TrimSpace(kind), owner)
	if err != nil {
		return fmt.Errorf("register replica %s: %w", owner, err)
	}
	return nil
}

// renewing its lease. FinishedAtMs is the clock the reap stamped on it — the
// moment its owner was last seen — which is what a surface computes the
// run's final duration from.
type AbandonedRun struct {
	ID, SessionID, ParentRunID, Owner string
	FinishedAtMs                      int64
}

// ReapAbandonedRuns ends every running run whose owner's lease has lapsed —
// failed, with its clock stamped from when it started to when its owner was
// last seen — and returns them for the caller to report. A run with an
// approval continuation row is skipped: the continuation recovery
// (ListUncertainResolvedWaits) owns it and knows whether its tool ran.
func (s *RunStore) ReapAbandonedRuns(ctx context.Context, now time.Time) ([]AbandonedRun, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	staleBefore := now.UnixMilli() - RunOwnerLease.Milliseconds()
	// A process that is executing this reap is alive, so none of its own runs
	// is abandoned while it is registered (a stopped one has deregistered). Its heartbeat can still lapse - a laptop asleep stalls the
	// renewal ticker for the whole sleep - and on waking the reap may tick
	// before the renewal does; reaping then would end a live run as "stopped
	// before it finished" while it goes on to report its own, real ending.
	self := strings.TrimSpace(s.Owner)
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, reapAbandonedRunsSelectSQL.For(tx.Dialect()),
		string(RunStatusRunning), self, self, staleBefore)
	if err != nil {
		return nil, err
	}
	var candidates []AbandonedRun
	for rows.Next() {
		var r AbandonedRun
		var parent sql.NullString
		if err := rows.Scan(&r.ID, &r.SessionID, &parent, &r.Owner); err != nil {
			rows.Close()
			return nil, err
		}
		r.ParentRunID = parent.String
		candidates = append(candidates, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// The clock's end is the owner's last heartbeat — when its process was
	// last seen — falling back to the row's own last write when no owner row
	// exists at all. Every expression below reads the pre-update row, so the
	// updated_at this reap writes cannot feed its own arithmetic: SQLite and
	// PostgreSQL read the old row by definition, and the MySQL arm orders its
	// SET list so the clock expressions come before the updated_at it
	// assigns (see reapAbandonedRunUpdateMySQLSQL — the order is load-bearing
	// there). COALESCE
	// keeps a clock a surface already stamped, because a stamp is written
	// only once a run has ended, which makes it a better end than the lease
	// fallback. A row like that — clock stamped, status still running — is
	// exactly the process dying between the two writes, and it is reaped
	// like any other dead one. RETURNING yields the stamped end only for
	// the row this compare-and-swap won.
	out := make([]AbandonedRun, 0, len(candidates))
	for _, r := range candidates {
		var finished int64
		if tx.Dialect() == dbx.MySQL {
			// MySQL has no RETURNING: the compare-and-swap moves the row, and
			// the clock it wrote is read back in the same transaction. A
			// placeholder is numbered by its position in the statement text,
			// not by the SET item it belongs to, and none of the clock
			// expressions takes one — so updated_at stays the second
			// placeholder even though it is now the last assignment:
			// (status, updated_at, id, status, owner).
			res, err := tx.ExecContext(ctx, reapAbandonedRunUpdateMySQLSQL.For(dbx.MySQL),
				string(RunStatusFailed), now.Unix(), r.ID, string(RunStatusRunning), r.Owner)
			if err != nil {
				return nil, err
			}
			if changed, _ := res.RowsAffected(); changed == 0 {
				continue
			}
			if err := tx.QueryRowContext(ctx, reapAbandonedRunClockMySQLSQL.For(dbx.MySQL), r.ID).Scan(&finished); err != nil {
				return nil, err
			}
		} else {
			err := tx.QueryRowContext(ctx, reapAbandonedRunUpdateSQL.For(tx.Dialect()),
				string(RunStatusFailed), now.Unix(), r.ID, string(RunStatusRunning), r.Owner).Scan(&finished)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		r.FinishedAtMs = finished
		out = append(out, r)
	}
	// A lapsed lease reads as dead already; removing its rows keeps the
	// table from collecting one per process that ever crashed mid-run.
	if _, err := tx.ExecContext(ctx, reapAbandonedOwnersDeleteSQL.For(tx.Dialect()), staleBefore); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// ActivePrimaryRun returns the agent's newest top-level run that is still
// running or waiting on an action — the run a cancel/stop command targets.
// The tenant JOIN and the partial index keep it one indexed lookup instead of
// a global recent-runs scan that crosses every tenant and truncates at an
// arbitrary LIMIT.
func (s *RunStore) ActivePrimaryRun(ctx context.Context, agentID string) (Run, bool, error) {
	if s == nil || s.DB == nil {
		return Run{}, false, fmt.Errorf("nil db")
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return Run{}, false, nil
	}
	r, err := scanRun(s.DB.QueryRowContext(ctx, `
SELECT `+prefixedRunColumns("r")+`
FROM fb_runs r JOIN fb_sessions s ON s.id = r.session_id
WHERE s.agent_id = `+dbx.Placeholder(dbx.DialectOf(s.DB), 1)+` AND r.parent_run_id IS NULL AND r.status IN (`+dbx.Placeholder(dbx.DialectOf(s.DB), 2)+`, `+dbx.Placeholder(dbx.DialectOf(s.DB), 3)+`)
ORDER BY r.updated_at DESC LIMIT 1`, agentID, string(RunStatusRunning), string(RunStatusWaitingAction)))
	if err == sql.ErrNoRows {
		return Run{}, false, nil
	}
	if err != nil {
		return Run{}, false, err
	}
	return r, true, nil
}

func (s *RunStore) ListRunsBySession(ctx context.Context, sessionID string, limit int) ([]Run, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return []Run{}, nil
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 5000 {
		limit = 5000
	}
	rows, err := s.DB.QueryContext(ctx, listRunsBySessionSQL.For(dbx.DialectOf(s.DB)), sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Run, 0, limit)
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *RunStore) ListChildRuns(ctx context.Context, parentRunID string, limit int, statuses ...RunStatus) ([]Run, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("nil db")
	}
	parentRunID = strings.TrimSpace(parentRunID)
	if parentRunID == "" {
		return []Run{}, nil
	}
	if limit <= 0 {
		limit = 30
	}
	if limit > 500 {
		limit = 500
	}
	args := []any{parentRunID}
	d := dbx.DialectOf(s.DB)
	n := 0
	next := func() string {
		n++
		return dbx.Placeholder(d, n)
	}
	var b strings.Builder
	b.WriteString(`
SELECT ` + runColumns + `
FROM fb_runs
WHERE parent_run_id=` + next())
	if len(statuses) > 0 {
		b.WriteString(` AND status IN (`)
		for i, st := range statuses {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(next())
			args = append(args, string(st))
		}
		b.WriteString(")")
	}
	b.WriteString(` ORDER BY updated_at DESC, created_at DESC LIMIT ` + next())
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Run, 0, limit)
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
