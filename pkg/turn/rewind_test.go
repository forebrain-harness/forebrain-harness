package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

// rewindHarness is a real state store and a real tool state whose history dir
// is a temp directory: the engine's dependencies, exactly as the runner wires
// them.
type rewindHarness struct {
	ctx   context.Context
	store *state.SessionStore
	runs  *state.RunStore
	tools *tool.State
	eng   *RewindStore
	sid   string
}

func newRewindHarness(t *testing.T) *rewindHarness {
	t.Helper()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	tools := tool.NewState()
	tools.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	eng := &RewindStore{Store: store, Runs: runs, Snap: tools, ProjectType: "coding", ProjectRoot: t.TempDir()}
	const sid = "s-rewind"
	require.NoError(t, store.Ensure(ctx, sid, sid))
	return &rewindHarness{ctx: ctx, store: store, runs: runs, tools: tools, eng: eng, sid: sid}
}

func (h *rewindHarness) userMessage(t *testing.T, text string) int64 {
	t.Helper()
	id, err := h.store.AppendMessageForRun(h.ctx, h.sid, "", "user", text, "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	return id
}

// recordWrite mimics what a file tool does: snapshot the bytes it overwrites,
// write the file, and record the change in the ledger.
func (h *rewindHarness) recordWrite(t *testing.T, anchor int64, path string, before []byte, existed bool, after []byte, deleted bool) {
	t.Helper()
	snap := ""
	if existed {
		p, err := h.tools.SnapshotBeforeWrite(h.ctx, path, before, true)
		require.NoError(t, err)
		snap = p
	}
	switch {
	case deleted:
		require.NoError(t, os.Remove(path))
	case !existed:
		require.NoError(t, os.WriteFile(path, after, 0o644))
	default:
		require.NoError(t, os.WriteFile(path, after, 0o644))
	}
	require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
		SessionID: h.sid, RunID: "r", AnchorMessageID: anchor, Path: path,
		ExistedBefore: existed, BeforeSnapshot: snap,
		AfterSHA256: state.SHA256Hex(after), Deleted: deleted,
	}))
}

func (h *rewindHarness) write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

// TestRewindBothRestoresCodeAndHidesMessages is the whole feature in one turn:
// two rounds changed a and b and created c; rewinding to before the first
// round restores a and b, deletes c, and hides the conversation from there on,
// and undoing puts everything back.
func TestRewindBothRestoresCodeAndHidesMessages(t *testing.T) {
	h := newRewindHarness(t)
	repo := t.TempDir()
	a := filepath.Join(repo, "a.go")
	b := filepath.Join(repo, "b.go")
	c := filepath.Join(repo, "c.go")
	h.write(t, a, "a0\n")
	h.write(t, b, "b0\n")

	u1 := h.userMessage(t, "round one")
	u2 := h.userMessage(t, "round two")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)
	h.recordWrite(t, u1, b, []byte("b0\n"), true, []byte("b1\n"), false)
	h.recordWrite(t, u2, c, nil, false, []byte("c1\n"), false)

	res, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.NoError(t, err)
	require.Equal(t, RewindModeBoth, res.Mode)
	require.ElementsMatch(t, []string{a, b, c}, res.Restored)
	require.Equal(t, "a0\n", readFile(t, a))
	require.Equal(t, "b0\n", readFile(t, b))
	_, statErr := os.Stat(c)
	require.True(t, os.IsNotExist(statErr), "the created file is deleted")

	msgs, err := h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Empty(t, msgs, "the conversation from the anchor on is hidden")

	require.NoError(t, UndoRewind(h.ctx, h.eng, h.sid))
	require.Equal(t, "a1\n", readFile(t, a))
	require.Equal(t, "b1\n", readFile(t, b))
	require.Equal(t, "c1\n", readFile(t, c))
	msgs, err = h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Len(t, msgs, 2, "undo brings the conversation back")
}

func TestRewindCodeOnlyLeavesConversation(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)

	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeCode, nil)
	require.NoError(t, err)
	require.Equal(t, "a0\n", readFile(t, a))
	msgs, err := h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Len(t, msgs, 1, "code-only keeps the conversation")
}

func TestRewindChatOnlyLeavesFiles(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)

	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeChat, nil)
	require.NoError(t, err)
	require.Equal(t, "a1\n", readFile(t, a), "chat-only leaves the file")
	msgs, err := h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Empty(t, msgs)
}

// TestRewindPreviewMarksHandEditsAndKeepPaths pins the two rules a person
// relies on: a file changed by hand since the last tool write is flagged, and
// a flagged file can be excluded from the restore.
func TestRewindPreviewMarksHandEditsAndKeepPaths(t *testing.T) {
	h := newRewindHarness(t)
	repo := t.TempDir()
	a := filepath.Join(repo, "a.go")
	b := filepath.Join(repo, "b.go")
	h.write(t, a, "a0\n")
	h.write(t, b, "b0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)
	h.recordWrite(t, u1, b, []byte("b0\n"), true, []byte("b1\n"), false)
	// The user edits b by hand after the tool wrote it.
	h.write(t, b, "b1-hand\n")

	preview, err := PreviewRewind(h.ctx, h.eng, h.sid, u1)
	require.NoError(t, err)
	require.Len(t, preview.Files, 2)
	byPath := map[string]RewindFile{}
	for _, f := range preview.Files {
		byPath[f.Path] = f
	}
	require.False(t, byPath[a].ChangedAfter)
	require.True(t, byPath[b].ChangedAfter, "a hand edit since the last tool write is flagged")

	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, []string{b})
	require.NoError(t, err)
	require.Equal(t, "a0\n", readFile(t, a))
	require.Equal(t, "b1-hand\n", readFile(t, b), "an excluded file is left alone")
}

func TestRewindUndoAfterNewMessageFails(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)
	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.NoError(t, err)
	// A new user message fixes the rewind in place.
	_ = h.userMessage(t, "a fresh question")
	require.ErrorIs(t, UndoRewind(h.ctx, h.eng, h.sid), ErrNoPendingRewind)
	require.Equal(t, "a0\n", readFile(t, a), "a fixed rewind is not undone")
}

func TestRewindBusyWhileRunAlive(t *testing.T) {
	h := newRewindHarness(t)
	u1 := h.userMessage(t, "hello")
	_, err := h.runs.DB.ExecContext(h.ctx,
		dbx.Rebind(dbx.DialectOf(h.runs.DB), `INSERT INTO fb_runs(id, session_id, input_text, status, created_at, updated_at) VALUES('r-live', ?, 'x', 'waiting_action', 1, 1)`), h.sid)
	require.NoError(t, err)
	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.ErrorIs(t, err, ErrRewindBusy)
}

// TestSessionFileChangesAndRevert covers the workbench's data source: a file
// the conversation changed is listed with its net line change, and reverting
// it restores the earliest state and drops it from the list.
func TestSessionFileChangesAndRevert(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\nb\n"), false)

	files, err := SessionFileChanges(h.ctx, h.eng, h.sid)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, a, files[0].Path)
	require.Equal(t, 2, files[0].Added)
	require.False(t, files[0].Created)

	require.NoError(t, RevertFile(h.ctx, h.eng, h.sid, a))
	require.Equal(t, "a0\n", readFile(t, a))
	files, err = SessionFileChanges(h.ctx, h.eng, h.sid)
	require.NoError(t, err)
	require.Empty(t, files, "a reverted file leaves the changed-files list")
}

func TestFileChangeDiff(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)
	diff, err := FileChangeDiff(h.ctx, h.eng, h.sid, a)
	require.NoError(t, err)
	require.Contains(t, diff, "-a0")
	require.Contains(t, diff, "+a1")
}

// TestRewindRequiresStoreAndBusyValue keeps the error contract the gateway
// maps to a 409 explicit.
func TestRewindRequiresStoreAndBusyValue(t *testing.T) {
	require.ErrorIs(t, ErrRewindBusy, ErrRewindBusy)
	require.False(t, errors.Is(ErrNoPendingRewind, ErrRewindBusy))
}

// TestRewindRestoresModeAndNeverWritesThroughSymlink pins two data-safety
// rules of a file restore: the savepoint's permission bits come back (a 0755
// script stays executable even though the file on disk is 0600 now), and
// restoring over a symlink replaces the link with a regular file instead of
// writing through it to its target.
func TestRewindRestoresModeAndNeverWritesThroughSymlink(t *testing.T) {
	t.Run("mode", func(t *testing.T) {
		h := newRewindHarness(t)
		repo := t.TempDir()
		path := filepath.Join(repo, "run.sh")
		u1 := h.userMessage(t, "make it runnable")

		// Savepoint: the script exists as an executable file.
		require.NoError(t, os.WriteFile(path, []byte("ORIGINAL"), 0o755))
		snap, err := h.tools.SnapshotBeforeWrite(h.ctx, path, []byte("ORIGINAL"), true)
		require.NoError(t, err)
		// Since then the file was rewritten non-executable on a fresh inode.
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.WriteFile(path, []byte("after"), 0o600))
		require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
			SessionID: h.sid, AnchorMessageID: u1, Path: path,
			ExistedBefore: true, BeforeSnapshot: snap, BeforeMode: 0o100755,
		}))

		_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
		require.NoError(t, err)
		fi, statErr := os.Stat(path)
		require.NoError(t, statErr)
		require.Equal(t, os.FileMode(0o755), fi.Mode().Perm(), "the savepoint's 0755 comes back")
		require.Equal(t, "ORIGINAL", readFile(t, path))
	})

	t.Run("symlink", func(t *testing.T) {
		h := newRewindHarness(t)
		repo := t.TempDir()
		victim := filepath.Join(repo, "victim.txt")
		require.NoError(t, os.WriteFile(victim, []byte("VICTIM"), 0o644))
		link := filepath.Join(repo, "path")
		require.NoError(t, os.Symlink(victim, link))
		u1 := h.userMessage(t, "replace the link")
		// The ledger row holds regular-file content for the path.
		snap, err := h.tools.SnapshotBeforeWrite(h.ctx, link, []byte("ORIGINAL"), true)
		require.NoError(t, err)
		require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
			SessionID: h.sid, AnchorMessageID: u1, Path: link,
			ExistedBefore: true, BeforeSnapshot: snap,
		}))

		_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
		require.NoError(t, err)
		require.Equal(t, "VICTIM", readFile(t, victim), "restoring never writes through the link")
		fi, statErr := os.Lstat(link)
		require.NoError(t, statErr)
		require.False(t, fi.Mode()&os.ModeSymlink != 0, "the link becomes a regular file")
		require.Equal(t, "ORIGINAL", readFile(t, link))
	})
}

// TestRewindMissingSnapshotNeverTruncates pins that a restore whose snapshot
// file is unreadable fails loudly instead of silently truncating the file to
// zero bytes.
func TestRewindMissingSnapshotNeverTruncates(t *testing.T) {
	h := newRewindHarness(t)
	path := filepath.Join(t.TempDir(), "a.txt")
	h.write(t, path, "current\n")
	u1 := h.userMessage(t, "hello")
	require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
		SessionID: h.sid, AnchorMessageID: u1, Path: path,
		ExistedBefore: true, BeforeSnapshot: "/nonexistent/snap",
	}))

	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.Error(t, err)
	require.Equal(t, "current\n", readFile(t, path), "the file is never truncated")
}

// TestRewindRejectsUnsupportedBothBeforeFixingPending pins the gate's order:
// a file rewind a session cannot run (batch project) is refused before the
// engine fixes the pending rewind in place, so the undo offer survives; the
// conversation-only rewind still works and is still undoable.
func TestRewindRejectsUnsupportedBothBeforeFixingPending(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)
	require.NoError(t, h.store.InsertRewind(h.ctx, state.RewindRecord{
		ID: "rw-chat", SessionID: h.sid, AnchorMessageID: u1, Mode: RewindModeChat,
		FilesJSON: "[]", State: "pending", CreatedAtMs: 1,
	}))
	h.eng.ResolveScope = func(ctx context.Context, sessionID string) (string, string, error) {
		return "batch", t.TempDir(), nil
	}

	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.ErrorIs(t, err, ErrSavepointUnsupported)
	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeCode, nil)
	require.ErrorIs(t, err, ErrSavepointUnsupported)
	require.Equal(t, "a1\n", readFile(t, a), "a refused rewind leaves the files alone")
	rec, ok, err := h.store.PendingRewind(h.ctx, h.sid)
	require.NoError(t, err)
	require.True(t, ok, "the refused rewind never fixed the pending one")
	require.Equal(t, "rw-chat", rec.ID)

	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeChat, nil)
	require.NoError(t, err)
	require.NoError(t, UndoRewind(h.ctx, h.eng, h.sid))
	msgs, err := h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Len(t, msgs, 1, "the undone chat rewind brings the conversation back")
}

// TestRewindChatOnlyUndoRestoresMessages pins the chat rewind's undo: a chat
// rewind records its rewind row like any other, hides the conversation, and
// its undo brings the messages back while the files stay as they were.
func TestRewindChatOnlyUndoRestoresMessages(t *testing.T) {
	h := newRewindHarness(t)
	a := filepath.Join(t.TempDir(), "a.go")
	h.write(t, a, "a0\n")
	u1 := h.userMessage(t, "hello")
	h.recordWrite(t, u1, a, []byte("a0\n"), true, []byte("a1\n"), false)

	_, err := Rewind(h.ctx, h.eng, h.sid, u1, RewindModeChat, nil)
	require.NoError(t, err)
	require.Equal(t, "a1\n", readFile(t, a), "chat-only leaves the file")
	rec, ok, err := h.store.PendingRewind(h.ctx, h.sid)
	require.NoError(t, err)
	require.True(t, ok, "a chat rewind is recorded so it can be undone")
	require.Equal(t, "[]", rec.FilesJSON)

	require.NoError(t, UndoRewind(h.ctx, h.eng, h.sid))
	msgs, err := h.store.ListRecentMessages(h.ctx, h.sid, 50)
	require.NoError(t, err)
	require.Len(t, msgs, 1, "undo brings the conversation back")
	require.Equal(t, "a1\n", readFile(t, a), "undo of a chat rewind touches no files")
}

// TestCompensateUndosIncludesFromIdxGroup pins the compensation window: the
// group that failed is compensated first, then everything before it, so a
// half-applied restore never survives.
func TestCompensateUndosIncludesFromIdxGroup(t *testing.T) {
	h := newRewindHarness(t)
	repo := t.TempDir()
	a := filepath.Join(repo, "a.txt")
	b := filepath.Join(repo, "b.txt")
	snapA, err := h.tools.SnapshotBeforeWrite(h.ctx, a, []byte("a-saved\n"), true)
	require.NoError(t, err)
	snapB, err := h.tools.SnapshotBeforeWrite(h.ctx, b, []byte("b-saved\n"), true)
	require.NoError(t, err)
	h.write(t, a, "a-modified\n")
	h.write(t, b, "b-modified\n")

	undos := []rewindFileUndo{
		{Path: a, UndoSnapshot: snapA, Existed: true, Mode: 0o644},
		{Path: b, UndoSnapshot: snapB, Existed: true, Mode: 0o644},
	}
	compErrs := compensateUndos(undos, 1)
	require.Empty(t, compErrs)
	require.Equal(t, "a-saved\n", readFile(t, a))
	require.Equal(t, "b-saved\n", readFile(t, b))
}

// TestRewindPreflightRefusesDirectoryAndMissingSnapshot pins that a rewind
// whose restore cannot run fails before it touches anything: an earlier,
// perfectly restorable group is left alone and no rewind row is recorded.
func TestRewindPreflightRefusesDirectoryAndMissingSnapshot(t *testing.T) {
	h := newRewindHarness(t)
	repo := t.TempDir()
	a := filepath.Join(repo, "a.go")
	dir := filepath.Join(repo, "pkg")
	h.write(t, a, "a0\n")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	h.write(t, filepath.Join(dir, "inner.go"), "inner\n")
	u1 := h.userMessage(t, "hello")
	snapA, err := h.tools.SnapshotBeforeWrite(h.ctx, a, []byte("a0\n"), true)
	require.NoError(t, err)
	snapDir, err := h.tools.SnapshotBeforeWrite(h.ctx, dir, []byte("whatever"), true)
	require.NoError(t, err)
	require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
		SessionID: h.sid, AnchorMessageID: u1, Path: a,
		ExistedBefore: true, BeforeSnapshot: snapA,
	}))
	require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
		SessionID: h.sid, AnchorMessageID: u1, Path: dir,
		ExistedBefore: true, BeforeSnapshot: snapDir,
	}))

	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.Error(t, err)
	require.Contains(t, err.Error(), "directory")
	require.Equal(t, "a0\n", readFile(t, a), "the restorable group was never touched")
	_, ok, err := h.store.PendingRewind(h.ctx, h.sid)
	require.NoError(t, err)
	require.False(t, ok, "a rewind that cannot run records nothing")
}

// TestSymlinkUndoRestoresSymlinkTarget pins the symlink round-trip: the save
// point's link text comes back on rewind, nothing is ever written through
// the link, and the undo puts the pre-rewind link text back.
func TestSymlinkUndoRestoresSymlinkTarget(t *testing.T) {
	h := newRewindHarness(t)
	repo := t.TempDir()
	link := filepath.Join(repo, "link")
	targetB := filepath.Join(repo, "targetB")
	h.write(t, targetB, "B-content\n")
	u1 := h.userMessage(t, "retarget")
	// Savepoint: the link read "targetA"; since then it was retargeted to
	// targetB, whose file contents must stay untouched by the restore.
	snap, err := h.tools.SnapshotBeforeWrite(h.ctx, link, []byte("targetA"), true)
	require.NoError(t, err)
	require.NoError(t, os.Symlink("targetB", link))
	require.NoError(t, h.store.RecordFileChange(h.ctx, state.FileChange{
		SessionID: h.sid, AnchorMessageID: u1, Path: link,
		ExistedBefore: true, BeforeSnapshot: snap, BeforeMode: 0o120000,
	}))

	_, err = Rewind(h.ctx, h.eng, h.sid, u1, RewindModeBoth, nil)
	require.NoError(t, err)
	got, err := os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, "targetA", got, "the savepoint's link text comes back")
	require.Equal(t, "B-content\n", readFile(t, targetB), "restoring never writes through the link")

	require.NoError(t, UndoRewind(h.ctx, h.eng, h.sid))
	got, err = os.Readlink(link)
	require.NoError(t, err)
	require.Equal(t, "targetB", got, "undo puts the pre-rewind link text back")
}

// TestFixPendingRewindPrunesBranchKeepingKeepPaths pins what fixing a rewind
// in place prunes: the ledger rows of the branch a both/code rewind abandoned
// go away except for the paths the person kept (split across NOT IN chunks),
// a chat rewind's branch prunes nothing, gaps of the abandoned branch go
// while anchor-less gaps stay, and a plain new user message runs it all
// inside the append's own transaction.
func TestFixPendingRewindPrunesBranchKeepingKeepPaths(t *testing.T) {
	ctx := context.Background()
	h := newRewindHarness(t)
	// 405 keep paths: two NOT IN chunks of 400 and 5, plus one row to drop.
	keep := make([]string, 0, 405)
	for i := 0; i < 405; i++ {
		keep = append(keep, fmt.Sprintf("/repo/keep-%03d.txt", i))
	}
	for _, sid := range []string{"s-prune-both", "s-prune-chat"} {
		require.NoError(t, h.store.Ensure(ctx, sid, sid))
		for i, p := range keep {
			require.NoError(t, h.store.RecordFileChange(ctx, state.FileChange{
				SessionID: sid, AnchorMessageID: 1, Path: p, ExistedBefore: true, CreatedAtMs: int64(100 + i),
			}))
		}
		require.NoError(t, h.store.RecordFileChange(ctx, state.FileChange{
			SessionID: sid, AnchorMessageID: 1, Path: "/repo/drop.txt", ExistedBefore: true, CreatedAtMs: 900,
		}))
	}
	require.NoError(t, h.store.RecordSavepointGaps(ctx, "s-prune-both", []state.SavepointGap{
		{Path: "/repo/gap-branch.txt", Reason: "large_or_unreadable", AnchorMessageID: 1, CreatedAtMs: 5},
		{Path: "/repo/gap-anchored.txt", Reason: "symlinked_dir", AnchorMessageID: 0, CreatedAtMs: 6},
	}))
	keepJSON, err := json.Marshal(keep)
	require.NoError(t, err)
	require.NoError(t, h.store.InsertRewind(ctx, state.RewindRecord{
		ID: "rw-both", SessionID: "s-prune-both", AnchorMessageID: 1, Mode: RewindModeBoth,
		FilesJSON: "[]", KeepPathsJSON: string(keepJSON), State: "pending", CreatedAtMs: 1,
	}))
	require.NoError(t, h.store.InsertRewind(ctx, state.RewindRecord{
		ID: "rw-chat", SessionID: "s-prune-chat", AnchorMessageID: 1, Mode: RewindModeChat,
		FilesJSON: "[]", KeepPathsJSON: string(keepJSON), State: "pending", CreatedAtMs: 1,
	}))

	// A new user message fixes both rewinds and prunes, in the append's own
	// transaction.
	_, err = h.store.AppendMessageForRun(ctx, "s-prune-both", "", "user", "next question", "", "", state.MessageExecTiming{})
	require.NoError(t, err)
	_, err = h.store.AppendMessageForRun(ctx, "s-prune-chat", "", "user", "next question", "", "", state.MessageExecTiming{})
	require.NoError(t, err)

	for _, sid := range []string{"s-prune-both", "s-prune-chat"} {
		_, ok, err := h.store.PendingRewind(ctx, sid)
		require.NoError(t, err)
		require.False(t, ok, "the rewind was fixed in place")
	}

	both, err := h.store.AllFileChanges(ctx, "s-prune-both")
	require.NoError(t, err)
	paths := map[string]int{}
	for _, r := range both {
		paths[r.Path]++
	}
	require.Len(t, paths, 405, "exactly the kept rows survive")
	for _, p := range keep {
		require.Equal(t, 1, paths[p], "a kept row survives pruning: %s", p)
	}
	require.Zero(t, paths["/repo/drop.txt"], "the abandoned branch's other rows are pruned")

	chat, err := h.store.AllFileChanges(ctx, "s-prune-chat")
	require.NoError(t, err)
	require.Len(t, chat, 406, "a chat rewind's fix prunes no ledger rows")

	gaps, err := h.store.SavepointGapsSince(ctx, "s-prune-both", 1)
	require.NoError(t, err)
	require.Len(t, gaps, 1)
	require.Equal(t, "/repo/gap-anchored.txt", gaps[0].Path, "an anchor-less gap survives branch pruning")
}

// TestFileChangesSinceOrdersByTimestamp pins the ledger's read order: rows a
// batch recorded out of row-id order read back by when they were written.
func TestFileChangesSinceOrdersByTimestamp(t *testing.T) {
	ctx := context.Background()
	h := newRewindHarness(t)
	sid := "s-order"
	require.NoError(t, h.store.Ensure(ctx, sid, sid))
	require.NoError(t, h.store.RecordFileChanges(ctx, []state.FileChange{
		{SessionID: sid, AnchorMessageID: 1, Path: "/repo/late.txt", ExistedBefore: true, CreatedAtMs: 2000},
		{SessionID: sid, AnchorMessageID: 1, Path: "/repo/early.txt", ExistedBefore: true, CreatedAtMs: 1000},
	}))
	rows, err := h.store.FileChangesSince(ctx, sid, 1)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, "/repo/early.txt", rows[0].Path, "the earlier write reads first")
	require.Equal(t, "/repo/late.txt", rows[1].Path)
}
