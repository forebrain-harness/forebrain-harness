// Rewind to before a message: the engine both surfaces share. The files it
// puts back are every file the conversation changed with a file tool or a
// shell command — the rewind ledger's rows, whatever wrote them.
package turn

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// Rewind modes.
const (
	RewindModeBoth = "both"
	RewindModeChat = "chat"
	RewindModeCode = "code"
)

// ErrRewindBusy reports that a rewind was asked for while the conversation has
// a run in flight; a running turn's file writes and messages are still moving,
// so there is no stable point to rewind to.
var ErrRewindBusy = errors.New("session_busy")

// ErrSavepointUnsupported reports that a conversation cannot rewind files:
// it has no project root, its project type is batch, or the root directory
// is gone. Only the conversation half of the rewind (chat mode) stays.
var ErrSavepointUnsupported = errors.New("savepoint_unsupported")

// ErrNoPendingRewind reports an undo with nothing to undo.
var ErrNoPendingRewind = errors.New("no rewind to undo")

// SnapshotWriter saves the bytes of a file before it is rewritten and returns
// the path they were saved to. *tool.State implements it, so a rewind's undo
// snapshots live beside the file tools' own.
type SnapshotWriter interface {
	SnapshotBeforeWrite(ctx context.Context, absPath string, content []byte, existed bool) (string, error)
}

// RewindStore is the state the rewind engine reads and writes: the session and
// run stores, and the snapshot writer for the files it rewrites.
type RewindStore struct {
	Store *state.SessionStore
	Runs  *state.RunStore
	Snap  SnapshotWriter
	// ResolveScope answers a conversation's project type and root, so the
	// engine can tell whether its project gives the rewind a file half. The
	// gateway and the terminal wire it from their own stores; an engine
	// without one falls back to ProjectType and ProjectRoot below.
	ResolveScope func(ctx context.Context, sessionID string) (projectType, projectRoot string, err error)
	// ProjectType and ProjectRoot are the scope for an engine whose caller
	// wires no ResolveScope. An empty ProjectRoot keeps the legacy in-memory
	// behaviour of the tests' bare engines: rewind everything.
	ProjectType string
	ProjectRoot string
}

// RewindFile is one file a rewind would restore, as the confirm dialog lists it.
type RewindFile struct {
	Path string `json:"path"`
	// Added/Removed are the line counts between the file as it stands and the
	// content a restore would put back.
	Added        int  `json:"added"`
	Removed      int  `json:"removed"`
	ChangedAfter bool `json:"changed_after"`
	Created      bool `json:"created"`
}

// RewindPreview is what a surface shows before a rewind runs.
type RewindPreview struct {
	AnchorMessageID int64        `json:"anchor_message_id"`
	AnchorText      string       `json:"anchor_text"`
	Files           []RewindFile `json:"files"`
	// SavepointSupported says whether this conversation's project gives the
	// rewind a file half; false means only the conversation can be rewound.
	SavepointSupported bool `json:"savepoint_supported"`
	// Gaps are the changed paths snapshot tracking cannot restore, listed
	// beside the files so the person sees what a restore leaves alone.
	Gaps []state.SavepointGap `json:"gaps"`
}

// RewindResult is what a completed rewind reports.
type RewindResult struct {
	AnchorText string   `json:"anchor_text"`
	Mode       string   `json:"mode"`
	Restored   []string `json:"restored"`
}

// ChangedFile is one file the conversation changed with a file tool or a
// shell command.
type ChangedFile struct {
	Path    string `json:"path"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Created bool   `json:"created"`
}

// rewindFileUndo is one file the undo of a rewind must put back: the snapshot
// of its state as it was just before the rewind, whether it existed then, and
// the mode it had (a symlink's snapshot holds the link target text and
// IsSymlink says so).
type rewindFileUndo struct {
	Path         string `json:"path"`
	UndoSnapshot string `json:"undo_snapshot,omitempty"`
	Existed      bool   `json:"existed"`
	Mode         int    `json:"mode"`
	IsSymlink    bool   `json:"is_symlink"`
}

// fileGroup is every change a conversation made to one path, first and last.
type fileGroup struct {
	path  string
	first state.FileChangeRow
	last  state.FileChangeRow
}

// PreviewRewind reports the files a rewind to before anchorMessageID would
// restore, whether each has changed since the last tool write, the line
// counts of the restore, whether the project supports file restore at all,
// and the gaps a restore would leave.
func PreviewRewind(ctx context.Context, store *RewindStore, sessionID string, anchorMessageID int64) (RewindPreview, error) {
	if err := requireStore(store); err != nil {
		return RewindPreview{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || anchorMessageID <= 0 {
		return RewindPreview{}, fmt.Errorf("rewind preview: invalid session or message")
	}
	text, _, err := store.Store.UserMessageContent(ctx, sessionID, anchorMessageID)
	if err != nil {
		return RewindPreview{}, err
	}
	supported, err := resolveRewindScope(ctx, store, sessionID)
	if err != nil {
		return RewindPreview{}, err
	}
	rows, err := store.Store.FileChangesSince(ctx, sessionID, anchorMessageID)
	if err != nil {
		return RewindPreview{}, err
	}
	gaps, err := store.Store.SavepointGapsSince(ctx, sessionID, anchorMessageID)
	if err != nil {
		return RewindPreview{}, err
	}
	if gaps == nil {
		gaps = []state.SavepointGap{}
	}
	out := RewindPreview{
		AnchorMessageID:    anchorMessageID,
		AnchorText:         text,
		Files:              []RewindFile{},
		SavepointSupported: supported,
		Gaps:               gaps,
	}
	for _, g := range groupFileChanges(rows) {
		out.Files = append(out.Files, previewFile(g))
	}
	return out, nil
}

// SavepointSupported reports whether a conversation's project gives its
// rewinds a file half: a project root of a non-batch type whose directory
// still exists.
func SavepointSupported(ctx context.Context, store *RewindStore, sessionID string) (bool, error) {
	if err := requireStore(store); err != nil {
		return false, err
	}
	return resolveRewindScope(ctx, store, sessionID)
}

// resolveRewindScope answers the savepoint question for one conversation.
// A missing root directory counts as unsupported: restoring files into a
// directory that is gone would create it half-built.
func resolveRewindScope(ctx context.Context, store *RewindStore, sessionID string) (bool, error) {
	projectType, root := store.ProjectType, strings.TrimSpace(store.ProjectRoot)
	if store.ResolveScope != nil {
		pt, r, err := store.ResolveScope(ctx, sessionID)
		if err != nil {
			return false, err
		}
		projectType, root = pt, strings.TrimSpace(r)
	} else if root == "" {
		// A bare engine (the tests' in-memory harness) has no scope to ask:
		// keep the rewind-everything behaviour it has always had.
		return true, nil
	}
	if !state.SavepointScopeSupported(projectType, root) {
		return false, nil
	}
	fi, err := os.Stat(root)
	if err != nil || !fi.IsDir() {
		return false, nil
	}
	return true, nil
}

// Rewind restores the conversation and the files to the state before
// anchorMessageID. mode is "both", "chat" or "code"; keepPaths names files the
// code half must leave alone. The anchor's text is returned so a surface can
// put it back in the composer.
//
// The order is fixed: scope gate, preflight of every restore target, the
// rewind record (so even a chat rewind is undoable), then the file writes,
// then the message hiding. A failure along the way compensates the files it
// already restored, so a failed rewind never leaves a half-restored tree.
func Rewind(ctx context.Context, store *RewindStore, sessionID string, anchorMessageID int64, mode string, keepPaths []string) (RewindResult, error) {
	// (a) The checks every mode shares.
	if err := requireStore(store); err != nil {
		return RewindResult{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || anchorMessageID <= 0 {
		return RewindResult{}, fmt.Errorf("rewind: invalid session or message")
	}
	mode = normalizeRewindMode(mode)
	busy, err := store.Runs.SessionHasLiveRun(ctx, sessionID)
	if err != nil {
		return RewindResult{}, err
	}
	if busy {
		return RewindResult{}, ErrRewindBusy
	}
	text, found, err := store.Store.UserMessageContent(ctx, sessionID, anchorMessageID)
	if err != nil {
		return RewindResult{}, err
	}
	if !found {
		return RewindResult{}, fmt.Errorf("rewind: anchor message not found")
	}
	// (b) The scope gate runs before any pending rewind is touched: a
	// conversation without a file half must not have its earlier rewind
	// fixed in place by a file rewind it cannot run.
	if mode == RewindModeBoth || mode == RewindModeCode {
		supported, err := resolveRewindScope(ctx, store, sessionID)
		if err != nil {
			return RewindResult{}, err
		}
		if !supported {
			return RewindResult{}, ErrSavepointUnsupported
		}
	}
	// (c) One canonical list of the paths the restore must leave alone, used
	// for the skip set, the record and the branch pruning alike.
	keepList := make([]string, 0, len(keepPaths))
	skip := map[string]bool{}
	seenKeep := map[string]bool{}
	for _, p := range keepPaths {
		k := strings.TrimSpace(p)
		if k == "" || seenKeep[k] {
			continue
		}
		seenKeep[k] = true
		keepList = append(keepList, k)
		skip[k] = true
	}
	// (d) The file half: group the ledger rows and preflight every restore
	// target before anything is written, so a rewind that cannot run fails
	// before it touches a single file.
	var groups []fileGroup
	undos := make([]rewindFileUndo, 0)
	if mode == RewindModeBoth || mode == RewindModeCode {
		rows, err := store.Store.FileChangesSince(ctx, sessionID, anchorMessageID)
		if err != nil {
			return RewindResult{}, err
		}
		for _, g := range groupFileChanges(rows) {
			if skip[g.path] {
				continue
			}
			groups = append(groups, g)
		}
		for _, g := range groups {
			undo, err := preflightRestoreTarget(ctx, store, g)
			if err != nil {
				return RewindResult{}, err
			}
			undos = append(undos, undo)
		}
	}
	// (e) The rewind record every mode writes, chat included: without a
	// pending row a chat rewind could not be undone.
	hiddenFrom := int64(0)
	if mode == RewindModeBoth || mode == RewindModeChat {
		if hiddenFrom, err = store.Store.RewindEventStart(ctx, sessionID, anchorMessageID); err != nil {
			return RewindResult{}, err
		}
	}
	filesJSON, err := json.Marshal(undos)
	if err != nil {
		return RewindResult{}, err
	}
	keepJSON, err := json.Marshal(keepList)
	if err != nil {
		return RewindResult{}, err
	}
	rec := state.RewindRecord{
		ID:                 state.NewID("rw"),
		SessionID:          sessionID,
		AnchorMessageID:    anchorMessageID,
		Mode:               mode,
		HiddenEventSeqFrom: hiddenFrom,
		FilesJSON:          string(filesJSON),
		KeepPathsJSON:      string(keepJSON),
		State:              "pending",
		CreatedAtMs:        time.Now().UnixMilli(),
	}
	// (f) Fix the previous pending rewind first (pruning the branch it
	// abandoned), then record this one — before any file write and before
	// the messages are hidden.
	if err := store.Store.FixPendingRewinds(ctx, sessionID); err != nil {
		return RewindResult{}, err
	}
	if err := store.Store.InsertRewind(ctx, rec); err != nil {
		return RewindResult{}, err
	}
	// (g) The file restores. A failure at group k compensates groups
	// k..0 — k itself included, because a half-applied restore (the old
	// path already removed, the new one refused) must be undone too.
	restored := make([]string, 0, len(groups))
	if mode == RewindModeBoth || mode == RewindModeCode {
		for i, g := range groups {
			if err := applyRestore(g); err != nil {
				compErrs := compensateUndos(undos, i)
				if len(compErrs) == 0 {
					if derr := store.Store.DeleteRewind(ctx, rec.ID); derr != nil {
						return RewindResult{}, errors.Join(err, derr)
					}
					return RewindResult{}, err
				}
				// Something would not undo: keep the record so a retry of
				// the undo can finish the job, and report everything.
				return RewindResult{}, errors.Join(append([]error{err}, compErrs...)...)
			}
			restored = append(restored, g.path)
		}
	}
	// (h) The conversation half. If the messages cannot be hidden, the files
	// just restored go back and the record is dropped, so the conversation
	// stays exactly as it was.
	if mode == RewindModeBoth || mode == RewindModeChat {
		if _, err := store.Store.RewindMessagesFrom(ctx, sessionID, anchorMessageID); err != nil {
			if mode == RewindModeBoth {
				compErrs := compensateUndos(undos, len(undos)-1)
				if len(compErrs) == 0 {
					if derr := store.Store.DeleteRewind(ctx, rec.ID); derr != nil {
						return RewindResult{}, errors.Join(err, derr)
					}
				} else {
					return RewindResult{}, errors.Join(append([]error{err}, compErrs...)...)
				}
			}
			return RewindResult{}, err
		}
	}
	return RewindResult{AnchorText: text, Mode: mode, Restored: restored}, nil
}

// UndoRewind puts back the files and rows the conversation's pending rewind
// moved aside, and removes the rewind record. A failure keeps the record so
// the undo can be retried.
func UndoRewind(ctx context.Context, store *RewindStore, sessionID string) error {
	if err := requireStore(store); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("undo rewind: empty session")
	}
	rec, ok, err := store.Store.PendingRewind(ctx, sessionID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNoPendingRewind
	}
	var undos []rewindFileUndo
	if raw := strings.TrimSpace(rec.FilesJSON); raw != "" {
		if err := json.Unmarshal([]byte(raw), &undos); err != nil {
			return fmt.Errorf("undo rewind: parse files: %w", err)
		}
	}
	for _, u := range undos {
		if err := undoFile(u); err != nil {
			return err
		}
	}
	if rec.Mode == RewindModeBoth || rec.Mode == RewindModeChat {
		if _, err := store.Store.RestoreRewoundMessages(ctx, sessionID, rec.AnchorMessageID); err != nil {
			return err
		}
	}
	return store.Store.DeleteRewind(ctx, rec.ID)
}

// SessionFileChanges summarises every file the conversation changed with a
// file tool or a shell command: the change from the file's earliest recorded
// state to its current one. It is the data behind the workbench's
// changed-files list.
func SessionFileChanges(ctx context.Context, store *RewindStore, sessionID string) ([]ChangedFile, error) {
	if err := requireStore(store); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("file changes: empty session")
	}
	rows, err := store.Store.AllFileChanges(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := []ChangedFile{}
	for _, g := range groupFileChanges(rows) {
		before := restoredBytes(g.first)
		current, _ := readFileBytes(g.path)
		summary, _ := event.Build(g.path, before, current)
		out = append(out, ChangedFile{
			Path:    g.path,
			Added:   summary.Added,
			Removed: summary.Deleted,
			Created: !g.first.ExistedBefore,
		})
	}
	return out, nil
}

// RevertFile restores one path to the state before the conversation's first
// write to it (by a file tool or a shell command) and drops its ledger rows
// and gap, so the changed-files list no longer shows it.
func RevertFile(ctx context.Context, store *RewindStore, sessionID, path string) error {
	if err := requireStore(store); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	path = strings.TrimSpace(path)
	if sessionID == "" || path == "" {
		return fmt.Errorf("revert file: invalid session or path")
	}
	rows, err := store.Store.AllFileChanges(ctx, sessionID)
	if err != nil {
		return err
	}
	var target *fileGroup
	for _, g := range groupFileChanges(rows) {
		if g.path == path {
			gg := g
			target = &gg
			break
		}
	}
	if target == nil {
		return fmt.Errorf("revert file: no recorded change for %s", path)
	}
	if _, err := restoreFile(ctx, store, *target); err != nil {
		return err
	}
	if err := store.Store.DeleteFileChangePath(ctx, sessionID, path); err != nil {
		return err
	}
	return store.Store.DeleteSavepointGap(ctx, sessionID, path)
}

// FileChangeDiff returns the unified diff between a path's earliest recorded
// state and its current one, for the workbench's "compare" view.
func FileChangeDiff(ctx context.Context, store *RewindStore, sessionID, path string) (string, error) {
	if err := requireStore(store); err != nil {
		return "", err
	}
	sessionID = strings.TrimSpace(sessionID)
	path = strings.TrimSpace(path)
	if sessionID == "" || path == "" {
		return "", fmt.Errorf("file diff: invalid session or path")
	}
	rows, err := store.Store.AllFileChanges(ctx, sessionID)
	if err != nil {
		return "", err
	}
	for _, g := range groupFileChanges(rows) {
		if g.path != path {
			continue
		}
		before := restoredBytes(g.first)
		current, _ := readFileBytes(g.path)
		summary, _ := event.Build(g.path, before, current)
		return summary.UnifiedDiff, nil
	}
	return "", nil
}

func groupFileChanges(rows []state.FileChangeRow) []fileGroup {
	var groups []fileGroup
	idx := map[string]int{}
	for _, r := range rows {
		if i, ok := idx[r.Path]; ok {
			groups[i].last = r
			continue
		}
		idx[r.Path] = len(groups)
		groups = append(groups, fileGroup{path: r.Path, first: r, last: r})
	}
	return groups
}

func previewFile(g fileGroup) RewindFile {
	before := restoredBytes(g.first)
	current, _ := readFileBytes(g.path)
	summary, _ := event.Build(g.path, before, current)
	return RewindFile{
		Path:         g.path,
		Added:        summary.Added,
		Removed:      summary.Deleted,
		ChangedAfter: changedSinceLastWrite(g, current),
		Created:      !g.first.ExistedBefore,
	}
}

// changedSinceLastWrite reports whether the file no longer matches what the
// last tool write left. A last write that deleted the file matches when the
// file is still gone; a write is stale once someone edits the file by hand.
func changedSinceLastWrite(g fileGroup, current []byte) bool {
	if g.last.Deleted {
		_, exists := readFileBytes(g.path)
		return exists
	}
	if strings.TrimSpace(g.last.AfterSHA256) == "" {
		return false
	}
	return state.SHA256Hex(current) != g.last.AfterSHA256
}

// requiredBeforeContent is the content a restore puts back for a group's
// first change, read strictly: a restore whose snapshot is missing or
// unreadable fails instead of silently writing nothing (which would truncate
// the file). A created file restores to nothing.
func requiredBeforeContent(first state.FileChangeRow) ([]byte, error) {
	if !first.ExistedBefore {
		return nil, nil
	}
	if strings.TrimSpace(first.BeforeSnapshot) == "" {
		return nil, fmt.Errorf("rewind: snapshot missing for %s", first.Path)
	}
	content, err := os.ReadFile(first.BeforeSnapshot)
	if err != nil {
		return nil, fmt.Errorf("rewind: snapshot unreadable for %s: %w", first.Path, err)
	}
	return content, nil
}

// preflightRestoreTarget captures what the undo of a restore must put back
// and refuses restores that cannot run, all before any file is touched: a
// real directory at the target path is refused outright, a symlink's link
// text and a regular file's bytes and mode are snapshotted for the undo.
func preflightRestoreTarget(ctx context.Context, store *RewindStore, g fileGroup) (rewindFileUndo, error) {
	undo := rewindFileUndo{Path: g.path}
	if _, err := requiredBeforeContent(g.first); err != nil {
		return rewindFileUndo{Path: g.path}, err
	}
	fi, err := os.Lstat(g.path)
	switch {
	case err == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0:
		return rewindFileUndo{Path: g.path}, fmt.Errorf("rewind: refusing to restore over directory %s", g.path)
	case err == nil && fi.Mode()&os.ModeSymlink != 0:
		linkTarget, rerr := os.Readlink(g.path)
		if rerr != nil {
			return undo, rerr
		}
		snap, serr := snapshotUndoBytes(ctx, store, g.path, []byte(linkTarget))
		if serr != nil {
			return undo, serr
		}
		undo.UndoSnapshot = snap
		undo.IsSymlink = true
		undo.Mode = 0o777
		undo.Existed = true
	case err == nil:
		current, rerr := os.ReadFile(g.path)
		if rerr != nil {
			return undo, rerr
		}
		snap, serr := snapshotUndoBytes(ctx, store, g.path, current)
		if serr != nil {
			return undo, serr
		}
		undo.UndoSnapshot = snap
		undo.Mode = int(fi.Mode().Perm())
		undo.Existed = true
	case os.IsNotExist(err):
		undo.Existed = false
	default:
		return undo, err
	}
	return undo, nil
}

// snapshotUndoBytes saves the pre-rewind state of one path through the
// snapshot writer. A writer that reports success but no path is an error:
// an undo that cannot find its snapshot would silently drop the file.
func snapshotUndoBytes(ctx context.Context, store *RewindStore, path string, content []byte) (string, error) {
	if store.Snap == nil {
		return "", fmt.Errorf("rewind: no snapshot writer for %s", path)
	}
	snap, err := store.Snap.SnapshotBeforeWrite(ctx, path, content, true)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(snap) == "" {
		return "", fmt.Errorf("rewind: no snapshot saved for %s", path)
	}
	return snap, nil
}

// restoreFile puts a path back to the state before the group's first change,
// saving what it replaces so the rewind is undoable. It is preflight plus
// restore in one step, for the single-file revert.
func restoreFile(ctx context.Context, store *RewindStore, g fileGroup) (rewindFileUndo, error) {
	undo, err := preflightRestoreTarget(ctx, store, g)
	if err != nil {
		return rewindFileUndo{Path: g.path}, err
	}
	if err := applyRestore(g); err != nil {
		return undo, err
	}
	return undo, nil
}

// applyRestore writes one group's savepoint state back: the exact content
// and mode recorded before the conversation's first write to the path —
// a symlink whose target is the recorded link text, or a regular file with
// the recorded permission bits — or the absence of the file when the
// conversation created it.
func applyRestore(g fileGroup) error {
	content, err := requiredBeforeContent(g.first)
	if err != nil {
		return err
	}
	if !g.first.ExistedBefore {
		return removeExistingPath(g.path)
	}
	targetMode := g.first.BeforeMode
	if targetMode <= 0 {
		targetMode = 0o100644
	}
	if targetMode&0o170000 == 0o120000 {
		return restoreSymlink(g.path, content)
	}
	perm := os.FileMode(targetMode) & 0o777
	if perm == 0 {
		perm = 0o644
	}
	return writeRegularFileAtomic(g.path, content, perm)
}

// restoreSymlink replaces whatever is at path with a symlink to target. The
// replace never writes through an existing link: the old link is removed
// first, so its target keeps its bytes.
func restoreSymlink(path string, target []byte) error {
	if fi, err := os.Lstat(path); err == nil {
		if fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("rewind: refusing to restore over directory %s", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Symlink(string(target), path)
}

// writeRegularFileAtomic writes content to path through a temp file in the
// same directory and a rename, so a reader never sees a partial file and a
// symlink at path is replaced instead of followed. A real directory at path
// is refused: a restore must not try to unmake one.
func writeRegularFileAtomic(path string, content []byte, perm os.FileMode) error {
	if fi, err := os.Lstat(path); err == nil && fi.IsDir() && fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("rewind: refusing to restore over directory %s", path)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rewind-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

// removeExistingPath makes path absent, whatever kind of entry it is: an
// absent path is fine, a file or symlink is removed, and a real directory is
// left to os.Remove, which refuses a non-empty one rather than destroying it.
func removeExistingPath(path string) error {
	if _, err := os.Lstat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return os.Remove(path)
}

// compensateUndos undoes the restores from fromIdx down to the first, the
// index that failed itself included: a restore can fail after it already
// removed the old entry, and that half-applied step is exactly the one the
// undo must redo. Errors are collected, not raised, so one stuck path does
// not stop the rest of the tree from going back.
func compensateUndos(undos []rewindFileUndo, fromIdx int) []error {
	if fromIdx >= len(undos) {
		fromIdx = len(undos) - 1
	}
	var compErrs []error
	for j := fromIdx; j >= 0; j-- {
		if err := undoFile(undos[j]); err != nil {
			compErrs = append(compErrs, err)
		}
	}
	return compErrs
}

// undoFile puts one file back to the state its undo snapshot holds: the
// symlink's exact link text, the regular file's bytes with their permission
// bits, or the absence of the file when it did not exist before the rewind.
func undoFile(u rewindFileUndo) error {
	if !u.Existed {
		return removeExistingPath(u.Path)
	}
	content, ok := readFileBytes(u.UndoSnapshot)
	if !ok {
		return fmt.Errorf("undo rewind: snapshot missing for %s", u.Path)
	}
	if u.IsSymlink {
		return restoreSymlink(u.Path, content)
	}
	return writeRegularFileAtomic(u.Path, content, permFromInt(u.Mode))
}

// permFromInt reads a stored mode's permission bits, falling back to the
// plain 0644 a row written without a mode restores to.
func permFromInt(m int) os.FileMode {
	perm := os.FileMode(m) & 0o777
	if perm == 0 {
		return 0o644
	}
	return perm
}

// restoredBytes is the content a restore would put back for a group's first
// change: the saved snapshot when the file existed, nothing when it was
// created. Preview counts read it leniently — a missing snapshot previews as
// no change instead of failing the whole list; the restore itself reads
// strictly through requiredBeforeContent.
func restoredBytes(first state.FileChangeRow) []byte {
	if !first.ExistedBefore {
		return nil
	}
	content, _ := readFileBytes(first.BeforeSnapshot)
	return content
}

func readFileBytes(path string) ([]byte, bool) {
	if strings.TrimSpace(path) == "" {
		return nil, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return b, true
}

func normalizeRewindMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case RewindModeChat:
		return RewindModeChat
	case RewindModeCode:
		return RewindModeCode
	default:
		return RewindModeBoth
	}
}

func requireStore(store *RewindStore) error {
	if store == nil || store.Store == nil {
		return fmt.Errorf("rewind: session store unavailable")
	}
	return nil
}

var _ SnapshotWriter = (*tool.State)(nil)
