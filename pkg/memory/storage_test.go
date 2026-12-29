package memory

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhase2WorkspaceInputsPreserveMetadataAndStableOrder(t *testing.T) {
	root := t.TempDir()
	rows := []Stage1Output{
		{ThreadID: "thread-b", SourceUpdatedAt: 100, Cwd: "/work/b", RolloutPath: "/state/thread-b.jsonl", RawMemory: "raw b", RolloutSummary: "summary b"},
		{ThreadID: "thread-a", SourceUpdatedAt: 50, Cwd: "/work/a", RolloutPath: "/state/thread-a.jsonl", GitBranch: "feature/memory", RawMemory: "raw a", RolloutSummary: "summary a", RolloutSlug: sql.NullString{String: "Useful Task", Valid: true}},
	}
	if err := syncPhase2WorkspaceInputs(root, rows); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "raw_memories.md"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Index(body, "thread-a") > strings.Index(body, "thread-b") || !strings.Contains(body, "updated_at: 1970-01-01T00:00:50+00:00") {
		t.Fatalf("raw memories = %q", body)
	}
	files, err := filepath.Glob(filepath.Join(root, rolloutSummariesDir, "*.md"))
	if err != nil || len(files) != 2 {
		t.Fatalf("summary files=%#v err=%v", files, err)
	}
	var foundBranch bool
	for _, path := range files {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(content), "thread_id: thread-a") {
			foundBranch = strings.Contains(string(content), "git_branch: feature/memory") && strings.Contains(string(content), "\n\nsummary a\n")
		}
	}
	if !foundBranch {
		t.Fatal("thread branch metadata missing from rollout summary")
	}
}

func TestPruneOldExtensionResourcesUsesTimestampedMarkdownOnly(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, extensionsDir, "ad_hoc")
	resources := filepath.Join(dir, "resources")
	if err := os.MkdirAll(resources, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "instructions.md"), []byte("instructions"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"2026-01-01T00-00-00-old.md", "2026-01-10T00-00-01-new.md", "untimestamped.md", "2026-01-01T00-00-00-old.txt"} {
		if err := os.WriteFile(filepath.Join(resources, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pruneOldExtensionResources(root, time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC))
	if _, err := os.Stat(filepath.Join(resources, "2026-01-01T00-00-00-old.md")); !os.IsNotExist(err) {
		t.Fatalf("old resource remains: %v", err)
	}
	for _, name := range []string{"2026-01-10T00-00-01-new.md", "untimestamped.md", "2026-01-01T00-00-00-old.txt"} {
		if _, err := os.Stat(filepath.Join(resources, name)); err != nil {
			t.Fatalf("resource %s was removed: %v", name, err)
		}
	}
}

// TestIsolatedWorkspacePublishAppliesOnlyThePassChanges pins the publish
// contract: only the paths the copy's own baseline reports as changed are
// written back, no file the pass never touched is deleted or rewritten, a note
// captured in the live root after the copy was taken is neither removed nor
// rewritten, the pass's own diff file never lands in the live root, and a file
// whose bytes already match is left with its modification time alone — which
// is what keeps a note captured during the pass pending for the next one.
func TestIsolatedWorkspacePublishAppliesOnlyThePassChanges(t *testing.T) {
	ctx := context.Background()
	live := t.TempDir()
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	readFile := func(path string) string {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(body)
	}
	notes := filepath.Join(live, "notes")
	writeFile(filepath.Join(live, "MEMORY.md"), "# Memory\n\nold\n")
	writeFile(filepath.Join(notes, "old.md"), "old note\n")
	writeFile(filepath.Join(notes, "keep.md"), "kept note\n")
	if err := prepareMemoryWorkspace(ctx, live); err != nil {
		t.Fatal(err)
	}
	// A note captured after the baseline was taken: untracked in the pass's
	// copy, so the copy reports it as a change although the pass left it
	// exactly as it found it.
	pending := filepath.Join(live, AdHocNotesDir, "2026-12-28T00-00-00-pending.md")
	writeFile(pending, "# note\n\ncaptured while the pass ran\n")
	pendingBefore, err := os.Stat(pending)
	if err != nil {
		t.Fatal(err)
	}
	keptBefore, err := os.Stat(filepath.Join(notes, "keep.md"))
	if err != nil {
		t.Fatal(err)
	}

	workspace, err := newIsolatedMemoryWorkspace(live)
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.discard()
	if err := prepareMemoryWorkspace(ctx, workspace.dir); err != nil {
		t.Fatal(err)
	}
	// A note a turn captures in the live root while the pass is running: the
	// copy never saw it, so it appears in no change set — publishing must
	// leave it alone instead of mirroring the copy's file list onto the live
	// root.
	late := filepath.Join(live, AdHocNotesDir, "2026-12-29T00-00-00-late.md")
	writeFile(late, "# note\n\ncaptured after the copy was taken\n")
	lateBefore, err := os.Stat(late)
	if err != nil {
		t.Fatal(err)
	}
	// The pass's own edits, all of them inside the copy.
	writeFile(filepath.Join(workspace.dir, "MEMORY.md"), "# Memory\n\nnew\n")
	writeFile(filepath.Join(workspace.dir, "notes", "new.md"), "new note\n")
	if err := os.Remove(filepath.Join(workspace.dir, "notes", "old.md")); err != nil {
		t.Fatal(err)
	}
	if err := writeMemoryWorkspaceDiff(workspace.dir, "# Memory Workspace Diff\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := workspace.publish(ctx); err != nil {
		t.Fatal(err)
	}

	if got := readFile(filepath.Join(live, "MEMORY.md")); got != "# Memory\n\nnew\n" {
		t.Fatalf("published MEMORY.md = %q", got)
	}
	if got := readFile(filepath.Join(notes, "new.md")); got != "new note\n" {
		t.Fatalf("published notes/new.md = %q", got)
	}
	if _, err := os.Stat(filepath.Join(notes, "old.md")); !os.IsNotExist(err) {
		t.Fatalf("the file the pass deleted is still in the live root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(live, phase2WorkspaceDiffFile)); !os.IsNotExist(err) {
		t.Fatalf("the pass's own diff file was published into the live root: %v", err)
	}
	pendingAfter, err := os.Stat(pending)
	if err != nil {
		t.Fatalf("the note captured while the pass ran was removed or rewritten: %v", err)
	}
	if !pendingAfter.ModTime().Equal(pendingBefore.ModTime()) || readFile(pending) != "# note\n\ncaptured while the pass ran\n" {
		t.Fatalf("publish rewrote a note the pass never changed: mtime %v -> %v", pendingBefore.ModTime(), pendingAfter.ModTime())
	}
	keptAfter, err := os.Stat(filepath.Join(notes, "keep.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !keptAfter.ModTime().Equal(keptBefore.ModTime()) {
		t.Fatalf("publish rewrote a file the pass never touched: mtime %v -> %v", keptBefore.ModTime(), keptAfter.ModTime())
	}
	lateAfter, err := os.Stat(late)
	if err != nil {
		t.Fatalf("publish removed a note the pass never saw: %v", err)
	}
	if !lateAfter.ModTime().Equal(lateBefore.ModTime()) || readFile(late) != "# note\n\ncaptured after the copy was taken\n" {
		t.Fatalf("publish rewrote a note the pass never saw: mtime %v -> %v", lateBefore.ModTime(), lateAfter.ModTime())
	}
}
