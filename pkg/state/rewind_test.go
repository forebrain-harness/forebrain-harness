package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/stretchr/testify/require"
)

func insertRun(t *testing.T, db *sql.DB, id, sessionID string) {
	t.Helper()
	insertRunAt(t, db, id, sessionID, 1, 1)
}

// insertRunAt is insertRun at a given second: created_at is the turn's clock
// for the deliverable top-up (runSince in rewind.go) and updated_at is what
// a continuation of the run touches.
func insertRunAt(t *testing.T, db *sql.DB, id, sessionID string, createdAt, updatedAt int64) {
	t.Helper()
	if _, err := db.Exec(
		dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at) VALUES(?,?,?,'done',?,?)`),
		id, sessionID, id, createdAt, updatedAt); err != nil {
		t.Fatalf("insert run %s: %v", id, err)
	}
}

// insertFileChangeAt is one ledger row at a given millisecond, written the
// way RecordFileChange would have written it then.
func insertFileChangeAt(t *testing.T, db *sql.DB, sessionID, runID, path string, deleted bool, createdAtMs int64) {
	t.Helper()
	gone := 0
	if deleted {
		gone = 1
	}
	if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db),
		`INSERT INTO fb_file_changes(session_id, run_id, step_id, anchor_message_id, path, existed_before, before_snapshot, after_sha256, deleted, created_at_ms) VALUES(?,?,'',0,?,0,'','',?,?)`),
		sessionID, runID, path, gone, createdAtMs); err != nil {
		t.Fatalf("insert file change %s: %v", path, err)
	}
}

// TestFileChangesForRunTree pins the tracked write set the turn-end
// deliverable top-up delivers: the turn's run tree plus what the conversation
// recorded since the turn began — a subagent the turn continued keeps the run
// id of the turn that dispatched it, so only the clock finds its late writes
// — and nothing beside them: not a write from before the turn, not another
// conversation's.
func TestFileChangesForRunTree(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s-tree", "s-tree"))
	require.NoError(t, store.Ensure(ctx, "s-other", "s-other"))
	const turn = 1_000_000 // the second the turn began
	insertRunAt(t, db, "root", "s-tree", turn, turn+5)
	insertChildRunAt(t, db, "child", "s-tree", "root", turn+1, turn+2)
	insertChildRunAt(t, db, "grandchild", "s-tree", "child", turn+2, turn+3)
	// An earlier turn, over before this one began.
	insertRunAt(t, db, "sibling", "s-tree", turn-500, turn-400)
	// The turn that dispatched the executor, and the executor itself: its
	// first write belongs to that turn, its late one to the turn that
	// continued it.
	insertRunAt(t, db, "earlier", "s-tree", turn-900, turn-800)
	insertChildRunAt(t, db, "executor", "s-tree", "earlier", turn-800, turn+60)
	insertRunAt(t, db, "foreign", "s-other", turn-10, turn+10)
	for _, row := range []struct {
		session, run, path string
		deleted            bool
		atMs               int64
	}{
		{"s-tree", "root", "/repo/root.go", false, turn*1000 + 1},
		{"s-tree", "child", "/repo/child.go", true, turn*1000 + 2},
		{"s-tree", "grandchild", "/repo/grandchild.go", false, turn*1000 + 3},
		{"s-tree", "executor", "/repo/executor-first.go", false, (turn - 700) * 1000},
		{"s-tree", "executor", "/repo/executor-late.go", false, turn*1000 + 60_000},
		{"s-tree", "sibling", "/repo/sibling.go", false, (turn - 300) * 1000},
		{"s-other", "foreign", "/repo/foreign.go", false, turn*1000 + 5},
	} {
		insertFileChangeAt(t, db, row.session, row.run, row.path, row.deleted, row.atMs)
	}
	rows, err := store.FileChangesForRunTree(ctx, "s-tree", "root")
	require.NoError(t, err)
	require.Equal(t, []string{"/repo/root.go", "/repo/child.go", "/repo/grandchild.go", "/repo/executor-late.go"}, fileChangePaths(rows))
	require.True(t, rows[1].Deleted, "a deleted write is a row the caller filters")
	// An unknown run seeds an empty tree, and its clock reads as none: the
	// conversation's rows since never were a turn's.
	none, err := store.FileChangesForRunTree(ctx, "s-tree", "nope")
	require.NoError(t, err)
	require.Empty(t, none)
}

func fileChangePaths(rows []FileChangeRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Path)
	}
	return out
}

func insertChildRun(t *testing.T, db *sql.DB, id, sessionID, parentID string) {
	t.Helper()
	insertChildRunAt(t, db, id, sessionID, parentID, 1, 1)
}

func insertChildRunAt(t *testing.T, db *sql.DB, id, sessionID, parentID string, createdAt, updatedAt int64) {
	t.Helper()
	if _, err := db.Exec(
		dbx.Rebind(dbx.DialectOf(db), `INSERT INTO fb_runs(id, session_id, parent_run_id, input_text, status, created_at, updated_at) VALUES(?,?,?,?,'done',?,?)`),
		id, sessionID, parentID, id, createdAt, updatedAt); err != nil {
		t.Fatalf("insert child run %s: %v", id, err)
	}
}

// TestRunTreeIDs pins the id list the top-up reads shell steps for: the run,
// its descendants, every run of the conversation a continuation touched since
// the run began (the run's own clock tells those steps apart), and nothing
// outside the conversation.
func TestRunTreeIDs(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s-tree", "s-tree"))
	require.NoError(t, store.Ensure(ctx, "s-other", "s-other"))
	const turn = 1_000_000
	insertRunAt(t, db, "root", "s-tree", turn, turn+5)
	insertChildRunAt(t, db, "child", "s-tree", "root", turn+1, turn+2)
	insertChildRunAt(t, db, "grandchild", "s-tree", "child", turn+2, turn+3)
	insertRunAt(t, db, "sibling", "s-tree", turn-500, turn-400)
	insertRunAt(t, db, "earlier", "s-tree", turn-900, turn-800)
	// The executor an earlier turn dispatched and this turn went on to
	// continue: in by its updated_at, though no parent link reaches it.
	insertChildRunAt(t, db, "executor", "s-tree", "earlier", turn-800, turn+60)
	insertRunAt(t, db, "foreign", "s-other", turn-10, turn+10)
	ids, err := store.RunTreeIDs(ctx, "s-tree", "root")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"root", "child", "grandchild", "executor"}, ids)
	// A run id that belongs to another conversation grows no tree here, and
	// borrows no clock either: that conversation's runs stay its own.
	foreign, err := store.RunTreeIDs(ctx, "s-other", "root")
	require.NoError(t, err)
	require.Empty(t, foreign)
	empty, err := store.RunTreeIDs(ctx, "s-tree", "")
	require.NoError(t, err)
	require.Empty(t, empty)
}

// TestRewindMessagesAndEventsHideFromEveryReader pins the reader contract: a
// rewind's rows leave the visible transcript and model history, and the events
// of the turn it rewound to leave every event reader, until the rewind is
// fixed and a genuinely new turn follows it.
func TestRewindMessagesAndEventsHideFromEveryReader(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	runs := &RunStore{DB: db}
	const sid = "s-rewind"
	require.NoError(t, store.Ensure(ctx, sid, sid))
	insertRun(t, db, "r1", sid)
	insertRun(t, db, "r2", sid)
	insertRun(t, db, "r3", sid)

	rowID := func(runID, role, content string) int64 {
		id, err := store.AppendMessageForRun(ctx, sid, runID, role, content, "", "", MessageExecTiming{})
		require.NoError(t, err)
		return id
	}
	u1 := rowID("r1", "user", "first question")
	_ = rowID("r1", "assistant", "first answer")
	_ = rowID("r2", "user", "second question")

	seqOf := func(runID string) int64 {
		evt, err := runs.AppendSessionEvent(ctx, SessionEvent{ID: "evt-" + runID + "-" + fmt.Sprint(len(runID)), SessionID: sid, RunID: runID, Type: "tool_call_completed", Payload: json.RawMessage(`{"tool_name":"read_file"}`)})
		require.NoError(t, err)
		return evt.Sequence
	}
	s1 := seqOf("r1")
	s2 := seqOf("r2")
	require.Less(t, s1, s2)

	// The rewind to before u1 hides every message from it on and every event
	// from its turn's first event on, while pending.
	start, err := store.RewindEventStart(ctx, sid, u1)
	require.NoError(t, err)
	require.Equal(t, s1, start)
	moved, err := store.RewindMessagesFrom(ctx, sid, u1)
	require.NoError(t, err)
	require.Equal(t, 3, moved)
	require.NoError(t, store.InsertRewind(ctx, RewindRecord{
		ID: "rw-1", SessionID: sid, AnchorMessageID: u1, Mode: "both",
		HiddenEventSeqFrom: start, State: "pending", CreatedAtMs: 1,
	}))

	msgs, err := store.ListRecentMessages(ctx, sid, 50)
	require.NoError(t, err)
	require.Empty(t, msgs, "every rewound row left the visible transcript")

	page, err := runs.ListSessionEvents(ctx, sid, 0, 0, 50)
	require.NoError(t, err)
	require.Empty(t, page.Events, "a pending rewind hides every event from its turn on")

	// A new user message fixes the rewind in place, and the rewind's hidden
	// range now ends at the new turn's first event.
	require.NoError(t, store.FixPendingRewinds(ctx, sid))
	_ = rowID("r3", "user", "a fresh question")
	s3 := seqOf("r3")
	require.Less(t, s2, s3)
	page, err = runs.ListSessionEvents(ctx, sid, 0, 0, 50)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	require.Equal(t, s3, page.Events[0].Sequence, "round two stays hidden; only the new turn's events show")
}

// TestRewoundVisibilityIsAccepted pins the fourth visibility value the
// migration adds to the CHECK.
func TestRewoundVisibilityIsAccepted(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s", "s"))
	id, err := store.Append(ctx, "s", "user", "hi")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_messages SET visibility='rewound' WHERE id=?`), id)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_messages SET visibility='visible' WHERE id=?`), id)
	require.NoError(t, err)
}

func TestRecordFileChangeLedger(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s", "s"))
	require.NoError(t, store.RecordFileChange(ctx, FileChange{
		SessionID: "s", RunID: "r", StepID: "st", AnchorMessageID: 7,
		Path: "/repo/a.go", ExistedBefore: true, BeforeSnapshot: "/snap/a", AfterSHA256: "deadbeef",
	}))
	require.NoError(t, store.RecordFileChange(ctx, FileChange{
		SessionID: "s", RunID: "r", StepID: "st", AnchorMessageID: 9,
		Path: "/repo/b.go", ExistedBefore: false, AfterSHA256: "cafe",
	}))
	since, err := store.FileChangesSince(ctx, "s", 8)
	require.NoError(t, err)
	require.Len(t, since, 1)
	require.Equal(t, "/repo/b.go", since[0].Path)
	all, err := store.AllFileChanges(ctx, "s")
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.NoError(t, store.DeleteFileChangePath(ctx, "s", "/repo/a.go"))
	all, err = store.AllFileChanges(ctx, "s")
	require.NoError(t, err)
	require.Len(t, all, 1)
}

// A rewind hides its own conversation's events, and only its own. Sequences
// are global, so a session that keeps writing after another session's rewind
// holds events past that rewind's hidden range; an unqualified session term
// inside the subquery would bind to fb_rewinds itself and hide them too.
func TestRewindHidesNothingInAnotherSession(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	runs := &RunStore{DB: db}
	require.NoError(t, store.Ensure(ctx, "s-rwd", "s-rwd"))
	require.NoError(t, store.Ensure(ctx, "s-other", "s-other"))
	insertRun(t, db, "r-rwd", "s-rwd")
	insertRun(t, db, "r-other", "s-other")

	// Give r-rwd one event before asking where its hidden range starts:
	// RewindEventStart answers 0 for a run with no events, and a rewind whose
	// range starts at 0 is inert under both the buggy and the fixed predicate
	// — the fixture would pass before the fix and prove nothing.
	_, err := runs.AppendSessionEvent(ctx, SessionEvent{
		ID: "evt-rwd", SessionID: "s-rwd", RunID: "r-rwd", Type: "tool_call_completed",
		Payload: json.RawMessage(`{"tool_name":"read_file"}`),
	})
	require.NoError(t, err)

	// s-rwd rewinds to before its first user message (pending, never fixed).
	anchor, err := store.AppendMessageForRun(ctx, "s-rwd", "r-rwd", "user", "q", "", "", MessageExecTiming{})
	require.NoError(t, err)
	start, err := store.RewindEventStart(ctx, "s-rwd", anchor)
	require.NoError(t, err)
	require.Greater(t, start, int64(0), "a rewind with a zero range hides nothing, in any session")
	require.NoError(t, store.InsertRewind(ctx, RewindRecord{
		ID: "rw-cross", SessionID: "s-rwd", AnchorMessageID: anchor, Mode: "both",
		HiddenEventSeqFrom: start, State: "pending", CreatedAtMs: 1,
	}))

	// s-other writes after that, so its event's sequence is past the range.
	evt, err := runs.AppendSessionEvent(ctx, SessionEvent{
		ID: "evt-other", SessionID: "s-other", RunID: "r-other", Type: "tool_call_completed",
		Payload: json.RawMessage(`{"tool_name":"read_file"}`),
	})
	require.NoError(t, err)

	page, err := runs.ListSessionEvents(ctx, "s-other", 0, 0, 50)
	require.NoError(t, err)
	require.Len(t, page.Events, 1, "another conversation's rewind hid this session's events")
	require.Equal(t, evt.Sequence, page.Events[0].Sequence)

	high, err := runs.SessionEventHighWater(ctx, "s-other")
	require.NoError(t, err)
	require.Equal(t, evt.Sequence, high, "the high-water cursor must count this session's own events")

	byTool, total, err := runs.CountSessionToolCalls(ctx, "s-other")
	require.NoError(t, err)
	require.Equal(t, 1, total)
	require.Equal(t, 1, byTool["read_file"])
}

// appendUserRow stores one user row, stamps it with createdAt, and returns
// its id.
func appendUserRow(t *testing.T, db *sql.DB, store *SessionStore, sid, text string, meta bool, createdAt int64) int64 {
	t.Helper()
	ctx := context.Background()
	msg := llm.UserMessage(llm.Text(text))
	msg.IsMeta = meta
	require.NoError(t, store.AppendNewMessages(ctx, sid, "", []llm.Message{msg}, "", ""))
	var id int64
	require.NoError(t, db.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(db), `SELECT MAX(id) FROM fb_messages WHERE session_id=?`), sid).Scan(&id))
	if createdAt > 0 {
		_, err := db.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(db), `UPDATE fb_messages SET created_at=? WHERE id=?`), createdAt, id)
		require.NoError(t, err)
	}
	return id
}

// The runtime injects meta user rows — a turn can inject dozens in a row — and
// the limit must count the person's messages, not rows, or the injected rows
// crowd the messages out of the window.
func TestListVisibleUserMessagesLimitCountsMessagesNotMetaRows(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))
	for i := 0; i < 3; i++ {
		appendUserRow(t, db, store, "s1", fmt.Sprintf("message %d", i), false, 0)
		for j := 0; j < 10; j++ {
			appendUserRow(t, db, store, "s1", "<system-reminder>injected</system-reminder>", true, 0)
		}
	}

	two, err := store.ListVisibleUserMessages(ctx, "s1", 2)
	require.NoError(t, err)
	require.Len(t, two, 2)
	require.Equal(t, "message 2", two[0].Content)
	require.Equal(t, "message 1", two[1].Content)

	all, err := store.ListVisibleUserMessages(ctx, "s1", 0)
	require.NoError(t, err)
	require.Len(t, all, 3, "a non-positive limit reads every message")
}

// A turn the runtime started (a reminder, a peer's message, a hook) can stack
// more meta rows after the person's last message than any fixed row window.
func TestLatestUserMessageRowIDSeesPastALongRunOfMetaRows(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))
	want := appendUserRow(t, db, store, "s1", "fix the installer", false, 0)
	for i := 0; i < 60; i++ {
		appendUserRow(t, db, store, "s1", "<system-reminder>injected</system-reminder>", true, 0)
	}

	got, err := store.LatestUserMessageRowID(ctx, "s1")
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestListVisibleUserMessagesPageSearchesFullContentAndPagesNonMeta(t *testing.T) {
	ctx := context.Background()
	db := openSessionDB(t)
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s1", "s1"))

	var humanIDs []int64
	for i := 0; i < 30; i++ {
		text := fmt.Sprintf("ordinary prompt %02d", i)
		if i == 2 {
			text = strings.Repeat("preamble ", 12) + " tailneedle beyond label"
		}
		if i == 4 {
			text = "first line\nsecond-line-needle here"
		}
		humanIDs = append(humanIDs, appendUserRow(t, db, store, "s1", text, false, 0))
		// Injected reminders carry matching words too and must never appear.
		appendUserRow(t, db, store, "s1", "tailneedle injected system reminder", true, 0)
	}
	appendUserRow(t, db, store, "s1", "discount 100% off", false, 0)
	appendUserRow(t, db, store, "s1", "discount 100X off", false, 0)
	allHuman := append([]int64(nil), humanIDs...)
	var lastID int64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT MAX(id) FROM fb_messages`).Scan(&lastID))
	allHuman = append(allHuman, lastID-1, lastID)

	// Page the whole non-meta list newest-first and check exact tiling.
	var gotIDs []int64
	for offset := 0; ; offset += 7 {
		page, err := store.ListVisibleUserMessagesPage(ctx, "s1", "", 7, offset)
		require.NoError(t, err)
		for _, m := range page {
			require.NotContains(t, m.Content, "injected system reminder", "meta rows excluded in SQL")
			gotIDs = append(gotIDs, m.RowID)
		}
		if len(page) < 7 {
			break
		}
	}
	require.Len(t, gotIDs, 32)
	for i := range gotIDs {
		require.Equal(t, allHuman[len(allHuman)-1-i], gotIDs[i], "position %d must be newest-first non-meta id", i)
	}

	byID := func(rows []UserMessageRef) []int64 {
		ids := make([]int64, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, r.RowID)
		}
		return ids
	}
	deep, err := store.ListVisibleUserMessagesPage(ctx, "s1", "tailneedle", 20, 0)
	require.NoError(t, err)
	require.Equal(t, []int64{humanIDs[2]}, byID(deep), "matches text past 72 columns without matching meta rows")

	multiLine, err := store.ListVisibleUserMessagesPage(ctx, "s1", "second-line-needle", 20, 0)
	require.NoError(t, err)
	require.Equal(t, []int64{humanIDs[4]}, byID(multiLine), "matches content past firstLine")

	literal, err := store.ListVisibleUserMessagesPage(ctx, "s1", "100%", 20, 0)
	require.NoError(t, err)
	require.Len(t, literal, 1)
	require.Equal(t, "discount 100% off", literal[0].Content)
}

func TestMarkShellContestedArtifactOrigin(t *testing.T) {
	ctx := context.Background()
	db, err := OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := NewSessionStore(db, "main")
	require.NoError(t, store.Ensure(ctx, "s-a", "s-a"))
	require.NoError(t, store.Ensure(ctx, "s-b", "s-b"))
	rec := func(sid, path, origin string) {
		require.NoError(t, store.RecordFileChange(ctx, FileChange{SessionID: sid, Path: path, Origin: origin}))
	}
	rec("s-a", "/w/shell.txt", "shell")
	rec("s-a", "/w/tool.txt", "file_tool")
	rec("s-b", "/w/shell.txt", "shell")
	require.NoError(t, store.MarkShellContested(ctx, "s-a", "/w/shell.txt"))
	origins := func(sid string) map[string]string {
		rows, err := store.AllFileChanges(ctx, sid)
		require.NoError(t, err)
		out := map[string]string{}
		for _, row := range rows {
			out[row.Path] = row.Origin
		}
		return out
	}
	got := origins("s-a")
	require.Equal(t, ShellContestedOrigin, got["/w/shell.txt"], "the conversation's shell row is marked")
	require.Equal(t, "file_tool", got["/w/tool.txt"], "a file-tool row is exact evidence and stays")
	require.Equal(t, "shell", origins("s-b")["/w/shell.txt"], "another session's rows are untouched")
	require.NoError(t, store.MarkShellContested(ctx, "s-a", "/w/tool.txt"))
	require.Equal(t, "file_tool", origins("s-a")["/w/tool.txt"], "marking never rewrites a file-tool row")
}
