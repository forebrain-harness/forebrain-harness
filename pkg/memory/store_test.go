package memory

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
)

const testAgentID = "main"

// testCwd is the launch directory every test thread is inserted with, so
// every thread inserted through insertMemoryThread(ForAgent) belongs to the
// same project scope by default — the common case these tests exercise.
// Project-isolation tests that specifically need two projects construct
// distinct cwds of their own instead of using this helper.
const testCwd = "/project"

// testProjectKey is the project scope every thread inserted through
// insertMemoryThread(ForAgent) belongs to.
var testProjectKey = ProjectKey(testCwd)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return newTestStoreForAgent(t, testAgentID)
}

func newTestStoreForAgent(t *testing.T, agentID string) *Store {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open test state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewStore(db, agentID)
}

func insertMemoryThread(t *testing.T, store *Store, id, mode, source string, updatedAt int64) {
	t.Helper()
	insertMemoryThreadForAgent(t, store, store.AgentID(), id, mode, source, updatedAt)
}

func insertMemoryThreadForAgent(t *testing.T, store *Store, agentID, id, mode, source string, updatedAt int64) {
	t.Helper()
	_, err := store.DB.ExecContext(context.Background(), dbx.Rebind(dbx.DialectOf(store.DB), `INSERT INTO fb_sessions(
		id,agent_id,title,updated_at,created_at,memory_mode,memory_source,cwd,git_branch
	) VALUES(?,?,?,?,?,?,?,?,?)`), id, agentID, id, updatedAt, updatedAt-1, mode, source, testCwd, "branch/"+id)
	if err != nil {
		t.Fatalf("insert thread %s: %v", id, err)
	}
}

func TestStage1OutputSelectionAndUsage(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread-a", ThreadMemoryEnabled, SessionSourceTUI, now-7200)
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET git_branch='feature/memory' WHERE id='thread-a'`); err != nil {
		t.Fatal(err)
	}
	out := Stage1Output{ThreadID: "thread-a", ProjectKey: testProjectKey, SourceUpdatedAt: now - 7200, RawMemory: "raw", RolloutSummary: "summary", GeneratedAt: now - 7100}
	if err := store.UpsertStage1Output(ctx, out); err != nil {
		t.Fatal(err)
	}
	rows, err := store.SelectStage1ForPhase2(ctx, testProjectKey, 10, 30)
	if err != nil || len(rows) != 1 || rows[0].ThreadID != "thread-a" {
		t.Fatalf("rows=%#v err=%v", rows, err)
	}
	if rows[0].RolloutPath != "" || rows[0].Cwd != testCwd || rows[0].GitBranch != "feature/memory" {
		t.Fatalf("metadata = %#v", rows[0])
	}
	if err := store.UpdateUsage(ctx, []string{"thread-a"}, now); err != nil {
		t.Fatal(err)
	}
	rows, _ = store.SelectStage1ForPhase2(ctx, testProjectKey, 10, 30)
	if !rows[0].UsageCount.Valid || rows[0].UsageCount.Int64 != 1 || rows[0].LastUsage.Int64 != now {
		t.Fatalf("usage = %#v", rows[0])
	}

	out.SourceUpdatedAt = now - 8000
	out.RawMemory = "stale"
	if err := store.UpsertStage1Output(ctx, out); err != nil {
		t.Fatal(err)
	}
	rows, _ = store.SelectStage1ForPhase2(ctx, testProjectKey, 10, 30)
	if rows[0].RawMemory != "raw" {
		t.Fatalf("older output replaced current output: %#v", rows[0])
	}
}

func TestSelectStage1RanksThenReturnsStableThreadOrder(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	for _, id := range []string{"c", "a", "b", "disabled", "empty"} {
		mode := ThreadMemoryEnabled
		if id == "disabled" {
			mode = ThreadMemoryDisabled
		}
		insertMemoryThread(t, store, id, mode, SessionSourceTUI, now-100)
		raw := id
		if id == "empty" {
			raw = ""
		}
		if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: id, ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: raw}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_memory_stage1_outputs SET usage_count=5 WHERE thread_id IN ('b','c')`); err != nil {
		t.Fatal(err)
	}
	rows, err := store.SelectStage1ForPhase2(ctx, testProjectKey, 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ThreadID != "b" || rows[1].ThreadID != "c" {
		t.Fatalf("rows = %#v", rows)
	}
}

func TestClaimStage1FiltersThreadsAndHonorsOwnership(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "eligible-new", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)
	insertMemoryThread(t, store, "eligible-old", ThreadMemoryEnabled, SessionSourceWebchat, now-8*3600)
	insertMemoryThread(t, store, "current", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	insertMemoryThread(t, store, "disabled", ThreadMemoryDisabled, SessionSourceTUI, now-10*3600)
	insertMemoryThread(t, store, "unsupported", ThreadMemoryEnabled, "external", now-11*3600)
	insertMemoryThread(t, store, "recent", ThreadMemoryEnabled, SessionSourceTUI, now-60)
	insertMemoryThread(t, store, "expired", ThreadMemoryEnabled, SessionSourceTUI, now-11*24*3600)

	claims, err := store.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 2 || claims[0].Thread.ThreadID != "eligible-new" || claims[1].Thread.ThreadID != "eligible-old" {
		t.Fatalf("claims = %#v", claims)
	}
	if claims[0].Thread.GitBranch != "branch/eligible-new" || claims[1].Thread.GitBranch != "branch/eligible-old" {
		t.Fatalf("git branches = %#v", claims)
	}
	if updated, err := store.MarkStage1Succeeded(ctx, "eligible-new", testProjectKey, "wrong-token", now-7*3600, "raw", "summary", nil, 0); err != nil || updated {
		t.Fatalf("wrong ownership updated=%v err=%v", updated, err)
	}
	if updated, err := store.MarkStage1Succeeded(ctx, "eligible-new", testProjectKey, claims[0].OwnershipToken, now-7*3600, "raw", "summary", nil, 0); err != nil || !updated {
		t.Fatalf("owned success updated=%v err=%v", updated, err)
	}
	outcome, _, err := store.TryClaimStage1Job(ctx, "eligible-new", now-7*3600, 3600, 2)
	if err != nil || outcome != Stage1UpToDate {
		t.Fatalf("second claim outcome=%q err=%v", outcome, err)
	}
}

// TestClaimStage1SkipsCronConversations pins D6: a scheduled task's
// conversations never become extraction candidates. Each fire is a fresh,
// report-shaped transcript, so extracting one would pay a stage-1 model call
// to relearn what the last fire already wrote. The exclusion reads the
// session-purpose column through this package's own constant, which must
// stay the same value the session store births fires with.
func TestClaimStage1SkipsCronConversations(t *testing.T) {
	if sessionSourceCron != state.SessionSourceCron {
		t.Fatalf("memory's sessionSourceCron = %q, want state.SessionSourceCron %q", sessionSourceCron, state.SessionSourceCron)
	}
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "fire-conversation", ThreadMemoryEnabled, SessionSourceWebchat, now-7*3600)
	if _, err := store.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `UPDATE fb_sessions SET source=? WHERE id='fire-conversation'`), sessionSourceCron); err != nil {
		t.Fatal(err)
	}
	insertMemoryThread(t, store, "ordinary", ThreadMemoryEnabled, SessionSourceWebchat, now-8*3600)

	claims, err := store.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].Thread.ThreadID != "ordinary" {
		t.Fatalf("claims = %#v, want only the ordinary conversation", claims)
	}
}

// TestClaimStage1SkipsSubagentConversations pins the same exclusion for a
// subagent's private conversation (README decision D5): everything a
// subagent did already stands in the conversation that dispatched it, so
// extracting its worker session would pay a stage-1 model call to relearn
// what the main session already holds. The exclusion reads the
// session-purpose column through this package's own constant, which must
// stay the same value the state store births worker sessions with.
func TestClaimStage1SkipsSubagentConversations(t *testing.T) {
	if sessionSourceSubagent != state.SessionSourceSubagent {
		t.Fatalf("memory's sessionSourceSubagent = %q, want state.SessionSourceSubagent %q", sessionSourceSubagent, state.SessionSourceSubagent)
	}
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "worker-conversation", ThreadMemoryEnabled, SessionSourceTUI, now-7*3600)
	if _, err := store.DB.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `UPDATE fb_sessions SET source=? WHERE id='worker-conversation'`), sessionSourceSubagent); err != nil {
		t.Fatal(err)
	}
	insertMemoryThread(t, store, "ordinary", ThreadMemoryEnabled, SessionSourceWebchat, now-8*3600)

	claims, err := store.ClaimStage1JobsForStartup(ctx, "current", 10, 6, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].Thread.ThreadID != "ordinary" {
		t.Fatalf("claims = %#v, want only the ordinary conversation", claims)
	}
}

func TestNoOutputDeletesPriorOutputAndEnqueuesConsolidation(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 200, RawMemory: "old"}); err != nil {
		t.Fatal(err)
	}
	outcome, token, err := store.TryClaimStage1Job(ctx, "thread", now-100, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	updated, err := store.MarkStage1SucceededNoOutput(ctx, "thread", token)
	if err != nil || !updated {
		t.Fatalf("no output updated=%v err=%v", updated, err)
	}
	var count int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("output count=%d err=%v", count, err)
	}
	if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT COUNT(*) FROM fb_memory_jobs WHERE kind=? AND job_key=?`), JobKindConsolidate, consolidateJobKey(store.AgentID(), Scope{Kind: ScopeProject, Key: testProjectKey})).Scan(&count); err != nil || count != 1 {
		t.Fatalf("consolidation jobs=%d err=%v", count, err)
	}
}

func TestGlobalConsolidationLockAndExactSelectionSnapshot(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	for _, id := range []string{"a", "b"} {
		insertMemoryThread(t, store, id, ThreadMemoryEnabled, SessionSourceTUI, now-100)
		if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: id, ProjectKey: testProjectKey, SourceUpdatedAt: now - 100, RawMemory: id}); err != nil {
			t.Fatal(err)
		}
	}
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	if err := store.EnqueueGlobalPhase2(ctx, scope, now); err != nil {
		t.Fatal(err)
	}
	claim, err := store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("claim=%#v err=%v", claim, err)
	}
	second, err := store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || second.Outcome != Phase2Running {
		t.Fatalf("second=%#v err=%v", second, err)
	}
	selected := []Stage1Output{{ThreadID: "b", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100}}
	updated, err := store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, now, selected)
	if err != nil || !updated {
		t.Fatalf("success updated=%v err=%v", updated, err)
	}
	var selectedA, selectedB int
	if err := store.DB.QueryRowContext(ctx, `SELECT selected_for_phase2 FROM fb_memory_stage1_outputs WHERE thread_id='a'`).Scan(&selectedA); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRowContext(ctx, `SELECT selected_for_phase2 FROM fb_memory_stage1_outputs WHERE thread_id='b'`).Scan(&selectedB); err != nil {
		t.Fatal(err)
	}
	if selectedA != 0 || selectedB != 1 {
		t.Fatalf("selected a=%d b=%d", selectedA, selectedB)
	}
}

func TestResetLeavesThreadsIntact(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "parent", ThreadMemoryDisabled, SessionSourceTUI, now)
	insertMemoryThread(t, store, "thread", threadMemoryPolluted, SessionSourceTUI, now)
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET title='Preserved title',parent_session_id='parent',initial_window_id='window',cwd='/preserved',git_branch='feature/reset' WHERE id='thread'`); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now, RawMemory: "raw"}); err != nil {
		t.Fatal(err)
	}
	if err := store.EnqueueGlobalPhase2(ctx, Scope{Kind: ScopeProject, Key: testProjectKey}, now); err != nil {
		t.Fatal(err)
	}
	if err := store.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	count := func(query string) int {
		var n int
		if err := store.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if threads := count(`SELECT COUNT(*) FROM fb_sessions WHERE id='thread'`); threads != 1 {
		t.Fatalf("threads=%d, want the session left intact", threads)
	}
	if payloads := count(`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>''`); payloads != 0 {
		t.Fatalf("stage-one rows with extracted payload=%d, want none left", payloads)
	}
	if jobs := count(`SELECT COUNT(*) FROM fb_memory_jobs`); jobs != 0 {
		t.Fatalf("memory jobs=%d, want none left", jobs)
	}
	if cursors := count(`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND last_message_row_id IS NOT NULL`); cursors != 1 {
		t.Fatalf("stage-one rows keeping a transcript cursor=%d, want the reset row to keep it", cursors)
	}
	var title, parent, window, mode, source, cwd, branch string
	if err := store.DB.QueryRowContext(ctx, `SELECT title,parent_session_id,initial_window_id,memory_mode,memory_source,cwd,git_branch FROM fb_sessions WHERE id='thread'`).Scan(
		&title, &parent, &window, &mode, &source, &cwd, &branch,
	); err != nil {
		t.Fatal(err)
	}
	if title != "Preserved title" || parent != "parent" || window != "window" || mode != threadMemoryPolluted || source != SessionSourceTUI || cwd != "/preserved" || branch != "feature/reset" {
		t.Fatalf("reset changed session metadata: title=%q parent=%q window=%q mode=%q source=%q cwd=%q branch=%q", title, parent, window, mode, source, cwd, branch)
	}
}

// TestSetThreadMemoryModeStoresTheSwitch pins what the settings surface rests
// on: the switch lands on the conversation the store's own agent owns, and
// storing the value a conversation already has stays a success, so repeating a
// save is never answered with a refusal.
func TestSetThreadMemoryModeStoresTheSwitch(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread-mode", ThreadMemoryDisabled, SessionSourceTUI, now)
	mode := func() string {
		t.Helper()
		var stored string
		if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT memory_mode FROM fb_sessions WHERE id=?`), "thread-mode").Scan(&stored); err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryEnabled); err != nil {
		t.Fatalf("switching a conversation on: %v", err)
	}
	if got := mode(); got != ThreadMemoryEnabled {
		t.Fatalf("memory_mode=%q, want %q", got, ThreadMemoryEnabled)
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryEnabled); err != nil {
		t.Fatalf("storing the value the conversation already has: %v", err)
	}
	if err := store.SetThreadMemoryMode(ctx, "thread-mode", ThreadMemoryDisabled); err != nil {
		t.Fatalf("switching a conversation off: %v", err)
	}
	if got := mode(); got != ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q, want %q", got, ThreadMemoryDisabled)
	}
}

// TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn pins the refusal the
// settings surface answers an unknown conversation with: a thread id no row of
// this agent's answers to is ErrThreadNotFound for either switch, another
// agent's conversation included, and the rows stay as they were.
func TestSetThreadMemoryModeRefusesThreadsThisAgentDoesNotOwn(t *testing.T) {
	store := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread-mode", ThreadMemoryDisabled, SessionSourceTUI, now)
	other := NewStore(store.DB, "other-agent")
	for _, tc := range []struct {
		name  string
		store *Store
		id    string
		mode  string
	}{
		{name: "no such conversation", store: store, id: "missing-thread", mode: ThreadMemoryEnabled},
		{name: "no such conversation, disabling switch", store: store, id: "missing-thread", mode: ThreadMemoryDisabled},
		{name: "another agent's conversation", store: other, id: "thread-mode", mode: ThreadMemoryEnabled},
		{name: "another agent's conversation, disabling switch", store: other, id: "thread-mode", mode: ThreadMemoryDisabled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.store.SetThreadMemoryMode(ctx, tc.id, tc.mode); !errors.Is(err, ErrThreadNotFound) {
				t.Fatalf("SetThreadMemoryMode(%q, %q)=%v, want %v", tc.id, tc.mode, err, ErrThreadNotFound)
			}
		})
	}
	var stored string
	if err := store.DB.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(store.DB), `SELECT memory_mode FROM fb_sessions WHERE id=?`), "thread-mode").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != ThreadMemoryDisabled {
		t.Fatalf("memory_mode=%q after the refused switches, want %q", stored, ThreadMemoryDisabled)
	}
}
