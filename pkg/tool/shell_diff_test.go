package tool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// newShellDiffRepo builds a committed scratch repository and returns its
// resolved work tree root. The registry entry is dropped when the test ends.
func newShellDiffRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := t.TempDir()
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "t@t")
	gitRun("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "-A")
	gitRun("commit", "-qm", "init")
	top := strings.TrimSpace(gitOutput(t, root, "rev-parse", "--show-toplevel"))
	t.Cleanup(func() { forgetShellDiffRepo(top) })
	return top
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// applyShellDiffFixtureChanges makes the change set the capture tests run under
// their begin/finish pair: modify a.txt, create new.py, create an empty file,
// and write into the ignored directory.
func applyShellDiffFixtureChanges(t *testing.T, root string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nB\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "new.py"), []byte("print()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "ignored"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "ignored", "x"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func shellDiffFileByBase(diff *ShellEditDiff, base string) *ShellEditDiffFile {
	for i := range diff.Files {
		if filepath.Base(diff.Files[i].Path) == base {
			return &diff.Files[i]
		}
	}
	return nil
}

func TestShellEditDiffCapturesModifyCreateDelete(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "sed -i s/b/B/ a.txt", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	applyShellDiffFixtureChanges(t, root)
	diff := run.finish(ctx, "sed -i s/b/B/ a.txt", 0, nil)
	if diff == nil {
		t.Fatal("finish returned nil")
	}
	if len(diff.Files) != 3 {
		t.Fatalf("files = %+v, want 3 entries", diff.Files)
	}
	// The empty created file comes first and carries no hunks.
	empty := diff.Files[0]
	if filepath.Base(empty.Path) != "empty.txt" || empty.Status != "created" || empty.UnifiedDiff != "" {
		t.Fatalf("first file = %+v, want empty.txt created without hunks", empty)
	}
	if empty.DisplayPath != "empty.txt" || !filepath.IsAbs(empty.Path) {
		t.Fatalf("empty file paths: abs=%q display=%q", empty.Path, empty.DisplayPath)
	}
	names := []string{filepath.Base(diff.Files[1].Path), filepath.Base(diff.Files[2].Path)}
	if !reflect.DeepEqual(names, []string{"a.txt", "new.py"}) {
		t.Fatalf("remaining files = %v", names)
	}
	a := shellDiffFileByBase(diff, "a.txt")
	if a == nil || a.Status != "updated" || !strings.Contains(a.UnifiedDiff, "+B") {
		t.Fatalf("a.txt entry = %+v", a)
	}
	n := shellDiffFileByBase(diff, "new.py")
	if n == nil || n.Status != "created" || !strings.Contains(n.UnifiedDiff, "+print()") {
		t.Fatalf("new.py entry = %+v", n)
	}
	for _, f := range diff.Files {
		if strings.Contains(f.Path, "ignored") {
			t.Fatalf("ignored file reported: %+v", f)
		}
	}
	if len(diff.ChangedFiles) != 3 || !filepath.IsAbs(diff.ChangedFiles[0]) {
		t.Fatalf("changed files = %#v", diff.ChangedFiles)
	}
	if diff.MoreFiles != 0 || diff.Unavailable || diff.Skipped || diff.Shared || diff.TreeMoved {
		t.Fatalf("unexpected diff flags: %+v", diff)
	}
}

// The card reports what THIS command changed. A path another tool wrote inside
// the same window is not this command's work — parallel tool calls are normal
// (plan 124), so the window alone cannot decide it.
func TestShellCardDoesNotClaimAFileAnotherToolWrote(t *testing.T) {
	ctx := context.Background()
	root := newShellDiffRepo(t)
	run := beginShellEditDiff(ctx, "go test ./...", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	file := filepath.Join(root, "plans", "177-x.md")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	noteToolFileWrite(file, time.Now()) // another tool just wrote it
	diff := run.finish(ctx, "go test ./...", 0, nil)
	if diff != nil && len(diff.Files) > 0 {
		t.Fatalf("the card claimed another tool's write: %+v", diff.Files)
	}
}

// …and the same holds when the writer is a different forebrain process: two
// terminals share one machine and one work tree, not one address space, so the
// card must not claim the edit the other session is making (plan 186 — the
// `go vet` card that reported another session's git_install.go diff).
func TestShellCardDoesNotClaimAFileAnotherProcessWrote(t *testing.T) {
	ctx := context.Background()
	root := newShellDiffRepo(t)
	t.Setenv(toolWriteDirEnv, t.TempDir())
	run := beginShellEditDiff(ctx, "go vet ./...", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	file := filepath.Join(root, "git_install.go")
	if err := os.WriteFile(file, []byte("package skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runToolWriteHelperProcess(t, file, time.Now()) // a second forebrain wrote it
	diff := run.finish(ctx, "go vet ./...", 0, nil)
	if diff != nil && len(diff.Files) > 0 {
		t.Fatalf("the card claimed another process's write: %+v", diff.Files)
	}
}

// …and it still reports the file the command itself wrote, so the fix is not a
// blanket suppression.
func TestShellCardStillClaimsWhatTheCommandWrote(t *testing.T) {
	ctx := context.Background()
	root := newShellDiffRepo(t)
	run := beginShellEditDiff(ctx, "printf hi > made.txt", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	file := filepath.Join(root, "made.txt")
	if err := os.WriteFile(file, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// No noteToolFileWrite: the command itself is the only writer here.
	diff := run.finish(ctx, "printf hi > made.txt", 0, nil)
	if diff == nil || len(diff.Files) != 1 {
		t.Fatalf("diff = %+v, want exactly one file", diff)
	}
	if diff.Files[0].Status != "created" {
		t.Fatalf("status = %q, want created", diff.Files[0].Status)
	}
}

// End to end over the real snapshots: a command that creates a file counts
// every line it wrote and no deleted one — the empty before-side must not
// become a phantom "-" row (plan 180).
func TestShellCardCountsACreatedFileWithNoDeletedLine(t *testing.T) {
	ctx := context.Background()
	root := newShellDiffRepo(t)
	run := beginShellEditDiff(ctx, "printf 'l1\nl2\nl3' > three.txt", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	file := filepath.Join(root, "three.txt")
	// No trailing newline: that is the case whose phantom "-" row used to show.
	if err := os.WriteFile(file, []byte("l1\nl2\nl3"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "printf 'l1\nl2\nl3' > three.txt", 0, nil)
	if diff == nil || len(diff.Files) != 1 {
		t.Fatalf("diff = %+v, want exactly one file", diff)
	}
	f := diff.Files[0]
	if f.Status != "created" {
		t.Fatalf("status = %q, want created", f.Status)
	}
	if f.Added != 3 {
		t.Fatalf("added = %d, want 3", f.Added)
	}
	if f.Deleted != 0 {
		t.Fatalf("deleted = %d, want 0", f.Deleted)
	}
	if strings.Contains(f.UnifiedDiff, "\n-\n") {
		t.Fatalf("created file carries a phantom deleted row: %q", f.UnifiedDiff)
	}
}

func TestShellEditDiffLeavesTheUserRepositoryAlone(t *testing.T) {
	root := newShellDiffRepo(t)
	gitDir := strings.TrimSpace(gitOutput(t, root, "rev-parse", "--absolute-git-dir"))
	// Warm the stat cache first so the control readings are stable.
	gitOutput(t, root, "status", "--porcelain")
	countObjects := func() string {
		out := gitOutput(t, root, "count-objects", "-v")
		var b strings.Builder
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "count:") || strings.HasPrefix(line, "in-pack:") {
				b.WriteString(line + "\n")
			}
		}
		return b.String()
	}
	readIndex := func() []byte {
		data, err := os.ReadFile(filepath.Join(gitDir, "index"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	objectsBefore := countObjects()
	indexBefore := readIndex()

	ctx := context.Background()
	run := beginShellEditDiff(ctx, "make changes", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	applyShellDiffFixtureChanges(t, root)
	if diff := run.finish(ctx, "make changes", 0, nil); diff == nil || len(diff.Files) == 0 {
		t.Fatalf("finish = %+v, want a diff", diff)
	}

	if objectsAfter := countObjects(); objectsAfter != objectsBefore {
		t.Fatalf("user repository objects changed:\nbefore:\n%safter:\n%s", objectsBefore, objectsAfter)
	}
	if indexAfter := readIndex(); !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("the user's .git/index was modified by the snapshot")
	}
	watched := gitOutput(t, root, "status", "--porcelain")
	control := newShellDiffRepo(t)
	applyShellDiffFixtureChanges(t, control)
	if direct := gitOutput(t, control, "status", "--porcelain"); watched != direct {
		t.Fatalf("status differs from a repository that never saw a snapshot:\nwatched:\n%sdirect:\n%s", watched, direct)
	}
}

func TestShellEditDiffNotAGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	run := beginShellEditDiff(context.Background(), "echo hi > a.txt", t.TempDir(), false, "")
	if run != nil {
		t.Fatalf("beginShellEditDiff outside a git work tree = %+v, want nil", run)
	}
}

func TestShellEditDiffReadOnlyAndFailedCommands(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	if run := beginShellEditDiff(ctx, "cat a.txt", root, true, ""); run != nil {
		t.Fatalf("read-only command snapshotted: %+v", run)
	}
	// A launch error wrote nothing, so its card reports no diff — the truth
	// about the tree is that the command never touched it.
	run := beginShellEditDiff(ctx, "make", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if diff := run.finish(ctx, "make", 0, errors.New("launch failed")); diff != nil {
		t.Fatalf("a launch error with no writes produced a diff: %+v", diff)
	}
	// A failed exit whose writes landed reports them (owner 2026-11-18
	// 「纳入本期根治」): the card tells the truth about what the command did
	// to the tree, and the turn-end top-up reads the same payload.
	run = beginShellEditDiff(ctx, "make", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "partial.o"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "make", 1, nil)
	if diff == nil || len(diff.ChangedFiles) == 0 || diff.ChangedFiles[0] != filepath.Join(root, "partial.o") {
		t.Fatalf("failed command must report its writes, got %+v", diff)
	}
	// grep's exit 1 means "no match", not failure.
	run = beginShellEditDiff(ctx, "grep b a.txt", root, false, "")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := run.finish(ctx, "grep b a.txt", 1, nil); diff == nil || len(diff.Files) == 0 {
		t.Fatalf("grep exit 1 must still diff, got %+v", diff)
	}
	run = beginShellEditDiff(ctx, "git diff", root, false, "")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := run.finish(ctx, "git diff", 1, nil); diff == nil || len(diff.Files) == 0 {
		t.Fatalf("git diff exit 1 must still diff, got %+v", diff)
	}
	// A cancelled command's writes landed before the cancellation: the diff
	// runs detached from the cancelled context and reports them.
	cancelCtx, cancel := context.WithCancel(context.Background())
	run = beginShellEditDiff(cancelCtx, "echo hi > x.txt", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "x.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cancel()
	diff = run.finish(cancelCtx, "echo hi > x.txt", 0, nil)
	if diff == nil || len(diff.ChangedFiles) == 0 || diff.ChangedFiles[0] != filepath.Join(root, "x.txt") {
		t.Fatalf("cancelled command must report its writes, got %+v", diff)
	}
}

func TestShellEditDiffSkipsGitTreeMoves(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "git checkout main", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if !run.skipped {
		t.Fatal("git checkout alone must be a skipped run")
	}
	diff := run.finish(ctx, "git checkout main", 0, nil)
	if diff == nil || !diff.Skipped || len(diff.Files) != 0 {
		t.Fatalf("git checkout alone = %+v, want skipped", diff)
	}
	// A compound command still diffs; it just says the tree may have moved.
	run = beginShellEditDiff(ctx, "make && git pull", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nC\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff = run.finish(ctx, "make && git pull", 0, nil)
	if diff == nil || !diff.TreeMoved || len(diff.Files) == 0 {
		t.Fatalf("make && git pull = %+v, want TreeMoved with files", diff)
	}
}

func TestShellEditDiffMoreFilesAndLimits(t *testing.T) {
	root := newShellDiffRepo(t)
	t.Cleanup(func() {
		shellDiffMaxFiles = 5
		shellDiffMaxHunkLines = 400
	})
	shellDiffMaxFiles = 2
	shellDiffMaxHunkLines = 5
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "touch f1 f2 f3 f4", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	for _, name := range []string{"f1.txt", "f2.txt", "f3.txt", "f4.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// f2 grows past the shrunken hunk limit and must only be counted.
	growth := &strings.Builder{}
	for i := 0; i < 10; i++ {
		growth.WriteString("extra\n")
	}
	if err := os.WriteFile(filepath.Join(root, "f2.txt"), []byte("1\n"+growth.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "touch f1 f2 f3 f4", 0, nil)
	if diff == nil {
		t.Fatal("finish returned nil")
	}
	if len(diff.Files) != 2 {
		t.Fatalf("files = %d (%+v), want 2", len(diff.Files), diff.Files)
	}
	if diff.MoreFiles != 2 {
		t.Fatalf("MoreFiles = %d, want 2", diff.MoreFiles)
	}
	// A binary file is never selected, only counted.
	run = beginShellEditDiff(ctx, "write bin.dat", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), []byte("a\x00b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff = run.finish(ctx, "write bin.dat", 0, nil)
	if diff == nil {
		t.Fatal("finish returned nil")
	}
	if f := shellDiffFileByBase(diff, "bin.dat"); f != nil {
		t.Fatalf("binary file selected: %+v", f)
	}
	if diff.MoreFiles < 1 {
		t.Fatalf("binary file not counted: %+v", diff)
	}
}

func TestShellEditDiffLargeFilesAreUnavailable(t *testing.T) {
	root := newShellDiffRepo(t)
	t.Cleanup(func() { shellDiffMaxHashBytes = int64(20_000_000) })
	shellDiffMaxHashBytes = 10
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "write big.bin", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "big.bin"), make([]byte, 20), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "write big.bin", 0, nil)
	if diff == nil || !diff.Unavailable {
		t.Fatalf("large file diff = %+v, want unavailable", diff)
	}
	if diff.MoreFiles < 1 {
		t.Fatalf("large file not counted: %+v", diff)
	}
	if len(diff.Files) != 0 {
		t.Fatalf("large file selected: %+v", diff.Files)
	}
}

func TestShellEditDiffShared(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	a := beginShellEditDiff(ctx, "cmd-a", root, false, "")
	b := beginShellEditDiff(ctx, "cmd-b", root, false, "")
	if a == nil || b == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a\nZ\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	da := a.finish(ctx, "cmd-a", 0, nil)
	db := b.finish(ctx, "cmd-b", 0, nil)
	if da == nil || !da.Shared {
		t.Fatalf("first overlapping run = %+v, want Shared", da)
	}
	if db == nil || !db.Shared {
		t.Fatalf("second overlapping run = %+v, want Shared", db)
	}
}

func TestShellEditDiffGivesUpAfterTwoFailures(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "echo x", root, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	run.finish(ctx, "echo x", 0, nil) // no changes: nil is fine, the repo is registered now
	repo := shellDiffRepoFor(ctx, root)
	if repo == nil {
		t.Fatal("repository not registered")
	}
	t.Cleanup(func() { shellDiffGit = "git" })
	shellDiffGit = "forebrain-test-missing-git"
	repo.mu.Lock()
	_, err1 := repo.snapshot(ctx)
	_, err2 := repo.snapshot(ctx)
	repo.mu.Unlock()
	if err1 == nil || err2 == nil {
		t.Fatalf("snapshots with a missing git = %v, %v; want errors", err1, err2)
	}
	if repo.private != "" {
		t.Fatal("private directory must be removed after a failure")
	}
	if repo.failures != shellDiffGiveUpAfter {
		t.Fatalf("failures = %d, want %d", repo.failures, shellDiffGiveUpAfter)
	}
	shellDiffGit = "git"
	if run := beginShellEditDiff(ctx, "echo x", root, false, ""); run != nil {
		t.Fatalf("repository must be given up for this process, got %+v", run)
	}
}

// The private repository holds a copy of the user's index; a process that ran one
// shell command must not leave it behind for the 24-hour sweep.
func TestCloseShellDiffReposRemovesThePrivateDirectories(t *testing.T) {
	ctx := context.Background()
	root := newShellDiffRepo(t)
	repo := shellDiffRepoFor(ctx, root)
	if repo == nil {
		t.Fatal("repository not registered")
	}
	repo.mu.Lock()
	_, err := repo.snapshot(ctx)
	repo.mu.Unlock()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if strings.TrimSpace(repo.private) == "" {
		t.Fatal("a snapshot must set up the private repository")
	}
	if _, err := os.Stat(repo.private); err != nil {
		t.Fatalf("the private directory must exist before the release: %v", err)
	}

	CloseShellDiffRepos()

	if _, err := os.Stat(repo.private); !os.IsNotExist(err) {
		t.Fatalf("the private directory must be gone after the release, stat err = %v", err)
	}
	if _, ok := shellDiffRepos.m[root]; ok {
		t.Fatal("the registry entry must be dropped as well")
	}
	CloseShellDiffRepos() // safe to call more than once
}

func TestShellExitIsFailure(t *testing.T) {
	cases := []struct {
		command string
		code    int
		want    bool
	}{
		{"grep x f", 0, false},
		{"grep x f", 1, false},
		{"grep x f", 2, true},
		{"rg x", 1, false},
		{"egrep x f", 2, true},
		{"fgrep x f", 1, false},
		{"find . -name x", 1, false},
		{"find . -name x", 2, true},
		{"diff a b", 1, false},
		{"diff a b", 2, true},
		{"test -f x", 1, false},
		{"[ -f x ]", 1, false},
		{"git diff", 1, false},
		{"git diff", 2, true},
		{"git -C repo diff", 1, false},
		{"git -c a=b grep foo", 1, false},
		{"git status", 1, true},
		{"git commit -m x", 1, true},
		{"echo hi && grep x f", 1, false},
		{"grep x f && echo hi", 1, true},
		{"make", 2, true},
		{"ls", 0, false},
		{"ls", 1, true},
		{"", 0, false},
	}
	for _, tc := range cases {
		if got := shellExitIsFailure(tc.command, tc.code); got != tc.want {
			t.Errorf("shellExitIsFailure(%q, %d) = %v, want %v", tc.command, tc.code, got, tc.want)
		}
	}
}

func TestShellCommandMovesGitTree(t *testing.T) {
	cases := []struct {
		command string
		alone   bool
		moves   bool
	}{
		{"git checkout main", true, true},
		{"git   stash", true, true},
		{"git checkout --orphan branch2", false, true},
		{"sudo git reset --hard", false, true},
		{"git cherry-pick abc123", true, true},
		{"git revert HEAD", true, true},
		{"git status", false, false},
		{"git log --oneline", false, false},
		{"git commit -m x", false, false},
		{"git diff", false, false},
		{"make && git pull", false, true},
		{"git pull || true", false, true},
		{"cd sub && git switch other", false, true},
		{"echo hi", false, false},
		{"git checkout -- file || echo restored", false, true},
		{"GIT_DIR=x git checkout y", false, false},
	}
	for _, tc := range cases {
		if got := shellCommandMovesGitTreeAlone(tc.command); got != tc.alone {
			t.Errorf("shellCommandMovesGitTreeAlone(%q) = %v, want %v", tc.command, got, tc.alone)
		}
		if got := shellCommandMovesGitTree(tc.command); got != tc.moves {
			t.Errorf("shellCommandMovesGitTree(%q) = %v, want %v", tc.command, got, tc.moves)
		}
	}
}

// A single command can cross repositories with `cd`: the snapshot pair has to
// watch every repository it enters, or the card reports only the changes in
// the directory the command started in.
func TestShellEditDiffWatchesEveryRepositoryTheCommandEnters(t *testing.T) {
	ctx := context.Background()
	rootA := newShellDiffRepo(t)
	rootB := newShellDiffRepo(t)
	cmd := "cd " + rootB + " && printf 'hi\\n' > b.txt"
	run := beginShellEditDiff(ctx, cmd, rootA, false, "")
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil in a git work tree")
	}
	if err := os.WriteFile(filepath.Join(rootA, "a.txt"), []byte("a\nZ\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "b.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, cmd, 0, nil)
	if diff == nil {
		t.Fatal("finish returned nil")
	}
	if len(diff.Files) != 2 {
		t.Fatalf("files = %+v, want the changed file in both repositories", diff.Files)
	}
	if a := shellDiffFileByBase(diff, "a.txt"); a == nil || a.DisplayPath != "a.txt" {
		t.Fatalf("file in the starting repository = %+v", a)
	}
	b := shellDiffFileByBase(diff, "b.txt")
	if b == nil || b.Path != filepath.Join(rootB, "b.txt") {
		t.Fatalf("file in the cd target repository = %+v", b)
	}
	if b.DisplayPath != "b.txt" {
		t.Fatalf("display path in the cd target = %q, want b.txt", b.DisplayPath)
	}
	if len(diff.ChangedFiles) != 2 {
		t.Fatalf("changed files = %#v, want 2", diff.ChangedFiles)
	}
}

func TestShellDiffWatchDirsFollowsCDClauses(t *testing.T) {
	rootA := t.TempDir()
	rootB := t.TempDir()
	cmd := "cd " + rootA + " && python3 - <<'PY'\np='skills/x/SKILL.md'\nold = \"a `chat_id` b\"\nassert s.count(old)==1\nPY\n" +
		"cd " + rootB + " && python3 - <<'PY'\np='plans/052.md'\nold = \"\"\"- 平台(`chat_id`)\n  说明\"\"\"\nPY\n" +
		"sed -n '148,158p' " + filepath.Join(rootA, "skills/x/SKILL.md")
	want := []string{filepath.Clean(rootA), filepath.Clean(rootB)}
	if got := shellDiffWatchDirs(cmd, rootA); !reflect.DeepEqual(got, want) {
		t.Fatalf("watch dirs = %#v, want %#v", got, want)
	}
	// A relative cd resolves against the directory the previous cd reached.
	rel := shellDiffWatchDirs("cd "+rootB+" && cd sub && true", rootA)
	wantRel := []string{filepath.Clean(rootA), filepath.Clean(rootB), filepath.Join(filepath.Clean(rootB), "sub")}
	if !reflect.DeepEqual(rel, wantRel) {
		t.Fatalf("relative watch dirs = %#v, want %#v", rel, wantRel)
	}
}

func TestHookToolResponse(t *testing.T) {
	// A non-shell result passes through unchanged: the same map pointer, the
	// same string.
	sentinel := map[string]any{"stdout": "hi"}
	if got := HookToolResponse(context.Background(), "read_file", sentinel); reflect.ValueOf(got).Pointer() != reflect.ValueOf(sentinel).Pointer() {
		t.Fatalf("non-shell map result = %#v", got)
	}
	if got := HookToolResponse(context.Background(), "read_file", "ok"); got != "ok" {
		t.Fatalf("non-shell string result = %#v", got)
	}

	// Shell: the encoded result object the model was given decodes to an
	// object carrying the command's diff from the completion capture.
	ctx := WithToolCompletionCapture(context.Background())
	CaptureToolOutput(ctx, map[string]any{"shell_edit_diff": ShellEditDiff{
		Files:        []ShellEditDiffFile{{Path: "/abs/a.txt", Status: "updated"}},
		ChangedFiles: []string{"/abs/a.txt"},
	}})
	got := HookToolResponse(ctx, "shell", `{"stdout":"hi","exit_code":0}`)
	obj, ok := got.(map[string]any)
	if !ok {
		t.Fatalf("shell result = %#v, want an object", got)
	}
	if obj["stdout"] != "hi" {
		t.Fatalf("stdout=%#v", obj["stdout"])
	}
	diff, ok := DecodeShellEditDiff(obj["shell_edit_diff"])
	if !ok || !reflect.DeepEqual(diff.ChangedFiles, []string{"/abs/a.txt"}) {
		t.Fatalf("shell_edit_diff=%#v", obj["shell_edit_diff"])
	}

	// Shell with a capture that holds no diff: the object, without the key.
	plainCtx := WithToolCompletionCapture(context.Background())
	CaptureToolOutput(plainCtx, map[string]any{"stdout": "hi"})
	got = HookToolResponse(plainCtx, "shell", `{"stdout":"hi","exit_code":0}`)
	obj, ok = got.(map[string]any)
	if !ok {
		t.Fatalf("shell result = %#v, want an object", got)
	}
	if _, exists := obj["shell_edit_diff"]; exists {
		t.Fatalf("shell_edit_diff=%#v, want absent", obj["shell_edit_diff"])
	}

	// Shell result that is not JSON: handed over unchanged.
	if got := HookToolResponse(context.Background(), "shell", "plain output"); got != "plain output" {
		t.Fatalf("non-JSON shell result = %#v", got)
	}
}

// newNonGitRoot is a plain directory with no git inside: the standalone
// repository's territory.
func newNonGitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "base.txt"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestStandaloneShellDiffNonGitRoot pins D1's non-git half: a project root
// with no git still gets a real card diff through its standalone repository,
// and no .git is ever created inside it.
func TestStandaloneShellDiffNonGitRoot(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := newNonGitRoot(t)
	ctx := context.Background()
	run := beginShellEditDiff(ctx, "cmd", root, false, root)
	if run == nil {
		t.Fatal("beginShellEditDiff on a non-git root = nil, want a standalone watch")
	}
	if err := os.WriteFile(filepath.Join(root, "made.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "base.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "cmd", 0, nil)
	if diff == nil || len(diff.ChangedFiles) < 2 {
		t.Fatalf("standalone diff = %+v, want the created and updated files", diff)
	}
	if f := shellDiffFileByBase(diff, "made.txt"); f == nil || f.Status != "created" {
		t.Fatalf("made.txt entry = %+v, want created", f)
	}
	if f := shellDiffFileByBase(diff, "base.txt"); f == nil || f.Status != "updated" {
		t.Fatalf("base.txt entry = %+v, want updated", f)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); !os.IsNotExist(err) {
		t.Fatalf("the standalone repository must never create <root>/.git: stat err = %v", err)
	}
	t.Cleanup(func() { forgetShellDiffRepo(root) })
}

// TestShellDiffFiltersExternalWritesBeforeTruncating pins D2: the external
// tool writes are excluded while the per-watch result is built, so the
// display files, ChangedFiles and the exact MoreFiles count never count a
// path another tool wrote.
func TestShellDiffFiltersExternalWritesBeforeTruncating(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	writeN := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("v0-%d\n", i)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	t.Run("twelve files four external", func(t *testing.T) {
		writeN(12)
		gitRun("add", "-A")
		gitRun("commit", "-qm", "seed")
		run := beginShellEditDiff(ctx, "cmd", root, false, "")
		if run == nil {
			t.Fatal("beginShellEditDiff returned nil")
		}
		for i := 0; i < 12; i++ {
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("v1-%d\n", i)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		external := map[string]struct{}{}
		for i := 0; i < 4; i++ {
			external[resolveForLedger(filepath.Join(root, fmt.Sprintf("f%d.txt", i)))] = struct{}{}
		}
		run.externalWrites = func(from, to time.Time) map[string]struct{} { return external }
		diff := run.finish(ctx, "cmd", 0, nil)
		if diff == nil {
			t.Fatal("finish returned nil")
		}
		if len(diff.Files) != 5 {
			t.Fatalf("files = %d, want the 5 shown survivors", len(diff.Files))
		}
		for _, f := range diff.Files {
			if strings.Contains(filepath.Base(f.Path), "f0.") || strings.Contains(filepath.Base(f.Path), "f1.") ||
				strings.Contains(filepath.Base(f.Path), "f2.") || strings.Contains(filepath.Base(f.Path), "f3.") {
				t.Fatalf("an external write leaked into Files: %+v", f)
			}
		}
		if len(diff.ChangedFiles) != 8 {
			t.Fatalf("changed files = %d (%v), want exactly the 8 non-excluded paths", len(diff.ChangedFiles), diff.ChangedFiles)
		}
		for _, p := range diff.ChangedFiles {
			base := filepath.Base(p)
			if base == "f0.txt" || base == "f1.txt" || base == "f2.txt" || base == "f3.txt" {
				t.Fatalf("an external write leaked into ChangedFiles: %s", p)
			}
		}
		if diff.MoreFiles != 3 {
			t.Fatalf("more files = %d, want 3 (12 - 4 excluded - 5 shown)", diff.MoreFiles)
		}
	})

	t.Run("six files two external", func(t *testing.T) {
		writeN(6)
		gitRun("add", "-A")
		gitRun("commit", "-qm", "seed-six")
		run := beginShellEditDiff(ctx, "cmd", root, false, "")
		if run == nil {
			t.Fatal("beginShellEditDiff returned nil")
		}
		for i := 0; i < 6; i++ {
			if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("f%d.txt", i)), []byte(fmt.Sprintf("v2-%d\n", i)), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		external := map[string]struct{}{
			resolveForLedger(filepath.Join(root, "f0.txt")): {},
			resolveForLedger(filepath.Join(root, "f1.txt")): {},
		}
		run.externalWrites = func(from, to time.Time) map[string]struct{} { return external }
		diff := run.finish(ctx, "cmd", 0, nil)
		if diff == nil {
			t.Fatal("finish returned nil")
		}
		if len(diff.Files) != 4 || diff.MoreFiles != 0 {
			t.Fatalf("files = %d more = %d, want all 4 survivors shown with no more", len(diff.Files), diff.MoreFiles)
		}
	})
}

// TestShellSnapStatePerWatchLargeIsolation pins the per-snapshot large map:
// each watch compares its own before state against the fresh after state, so
// one run's large-file change never leaks into a later run whose window saw
// nothing, and an earlier watch's before map is never mutated by later
// snapshots.
func TestShellSnapStatePerWatchLargeIsolation(t *testing.T) {
	root := newShellDiffRepo(t)
	t.Cleanup(func() { shellDiffMaxHashBytes = int64(20_000_000) })
	shellDiffMaxHashBytes = 1024
	ctx := context.Background()
	if err := os.WriteFile(filepath.Join(root, "huge.log"), []byte(strings.Repeat("x", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("add", "-A")
	gitRun("commit", "-qm", "seed-large")

	first := beginShellEditDiff(ctx, "cmd-a", root, false, "")
	if first == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	beforeLarge := first.watches[0].beforeSnap.large
	if _, ok := beforeLarge["huge.log"]; !ok {
		t.Fatalf("the large file is missing from the before snapshot: %v", beforeLarge)
	}
	// Run the change inside the first watch's window.
	if err := os.WriteFile(filepath.Join(root, "huge.log"), []byte(strings.Repeat("y", 4096)), 0o644); err != nil {
		t.Fatal(err)
	}
	da := first.finish(ctx, "cmd-a", 0, nil)
	if da == nil || !da.Unavailable || len(da.ChangedFiles) == 0 {
		t.Fatalf("first run diff = %+v, want the large change reported", da)
	}
	// The before map handed out at begin time keeps its key even after later
	// snapshots pruned the repo's own copy.
	if _, ok := first.watches[0].beforeSnap.large["huge.log"]; !ok {
		t.Fatal("a later snapshot mutated an earlier watch's before-large map")
	}
	// A settled third snapshot with nothing moving reports nothing: no stale
	// shared largeChanged leaks across watches.
	third := beginShellEditDiff(ctx, "cmd-c", root, false, "")
	if third == nil {
		t.Fatal("third beginShellEditDiff returned nil")
	}
	dc := third.finish(ctx, "cmd-c", 0, nil)
	if dc != nil {
		t.Fatalf("a settled watch diff = %+v, want nil", dc)
	}
}

// TestStandaloneShellDiffBudgetOnManyFiles pins the cold-snapshot budget: the
// first standalone snapshot of a 3000-file non-git root completes within the
// first-snapshot ceiling, and the diff still comes back.
func TestStandaloneShellDiffBudgetOnManyFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	root := newNonGitRoot(t)
	ctx := context.Background()
	for i := 0; i < 3000; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("n%04d.txt", i)), []byte(fmt.Sprintf("%d\n", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	run := beginShellEditDiff(ctx, "cmd", root, false, root)
	if run == nil {
		t.Fatal("standalone watch on 3000 files = nil")
	}
	elapsed := time.Since(start)
	if elapsed >= shellDiffFirstTimeout {
		t.Fatalf("first standalone snapshot took %v, budget %v", elapsed, shellDiffFirstTimeout)
	}
	if err := os.WriteFile(filepath.Join(root, "late.txt"), []byte("late\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if diff := run.finish(ctx, "cmd", 0, nil); diff == nil || len(diff.ChangedFiles) == 0 {
		t.Fatalf("finish after cold snapshot = %+v, want changes", diff)
	}
	t.Cleanup(func() { forgetShellDiffRepo(root) })
}

// TestCatFileBatchMissingShaDoesNotDesync pins the cat-file --batch framing:
// a missing sha (two-field header, no body) before, between and after real
// blobs leaves the stream in sync — every real blob reads back exactly.
func TestCatFileBatchMissingShaDoesNotDesync(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	repo := shellDiffRepoFor(ctx, root)
	if repo == nil {
		t.Fatal("repository not registered")
	}
	// Set the private repository up: a snapshot creates it and its
	// alternates, which is where cat-file reads the blobs from.
	repo.mu.Lock()
	if _, err := repo.snapshot(ctx); err != nil {
		t.Fatalf("baseline snapshot: %v", err)
	}
	repo.mu.Unlock()
	blobA := func() string {
		t.Helper()
		cmd := exec.Command("git", "hash-object", "-w", "--stdin")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader("alpha-bytes\n")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("hash-object a: %v", err)
		}
		return strings.TrimSpace(string(out))
	}()
	blobB := func() string {
		t.Helper()
		cmd := exec.Command("git", "hash-object", "-w", "--stdin")
		cmd.Dir = root
		cmd.Stdin = strings.NewReader("beta-bytes\n")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("hash-object b: %v", err)
		}
		return strings.TrimSpace(string(out))
	}()
	missing1 := strings.Repeat("0", 40)
	missing2 := strings.Repeat("f", 40)

	got := map[string]blobRead{}
	// withBlobsBatch takes repo.mu itself; do not hold it here.
	repo.withBlobsBatch(ctx, []string{missing1, blobA, missing2, blobB}, func(sha string, res blobRead) {
		got[sha] = res
	})

	if res := got[blobA]; !res.Found || res.TooLarge || string(res.Data) != "alpha-bytes\n" {
		t.Fatalf("blobA = %+v, want its exact bytes", res)
	}
	if res := got[blobB]; !res.Found || res.TooLarge || string(res.Data) != "beta-bytes\n" {
		t.Fatalf("blobB = %+v, want its exact bytes", res)
	}
	for _, missing := range []string{missing1, missing2} {
		if res := got[missing]; res.Found || len(res.Data) != 0 {
			t.Fatalf("missing sha %s read back %+v, want Found=false", missing, res)
		}
	}
}

// TestShellLedgerTreeMoverLedgerOnly pins D4: a whole-command git tree move
// keeps the card's skipped marker with no files, while the ledger records
// exactly what the move did to the working tree. A second ledger run for the
// same command records nothing more.
func TestShellLedgerTreeMoverLedgerOnly(t *testing.T) {
	root := newShellDiffRepo(t)
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("checkout", "-q", "-b", "other")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("commit", "-qam", "other")
	gitRun("checkout", "-q", "main")

	st := NewState(root)
	st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
	rec := &recordingShellLedger{}
	st.SetFileChangeRecorder(rec)
	ctx := WithConversationSessionID(WithProjectRoot(WithProjectType(context.Background(), "coding"), root), "sess-tree")
	ctx = WithTurnAnchorMessageID(ctx, 42)

	// The command is spelled the way beginShellEditDiff sees it (the shell
	// tool's rewrite inserts --no-pager before this classification, so the
	// mover contract is exercised at the run's own boundary).
	command := "git checkout other"
	run := beginShellEditDiff(ctx, command, root, false, root)
	if run == nil || !run.skipped {
		t.Fatalf("tree mover run = %+v, want a skipped run with watches", run)
	}
	// The checkout actually moves the working tree between the branches,
	// inside the run's window.
	gitRun("checkout", "-q", "other")
	if diff := run.finish(ctx, command, 0, nil); diff == nil || !diff.Skipped || len(diff.Files) != 0 {
		t.Fatalf("tree mover card = %+v, want the skipped marker with no files", diff)
	}
	st.recordShellLedger(ctx, command, run)
	rows, gaps := rec.snapshot()
	if len(gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", gaps)
	}
	found := false
	for _, row := range rows {
		if filepath.Base(row.Path) == "a.txt" && row.ExistedBefore && !row.Deleted {
			found = true
			snap, err := os.ReadFile(row.BeforeSnapshot)
			if err != nil || string(snap) != "a\nb\n" {
				t.Fatalf("a.txt before snapshot = %q err=%v, want the pre-checkout bytes", snap, err)
			}
		}
	}
	if !found {
		t.Fatalf("the checkout recorded %+v, want an a.txt row with the savepoint bytes", rows)
	}
	// A second ledger pass for the same command is a no-op.
	st.recordShellLedger(ctx, "git checkout other", nil)
	rows2, gaps2 := rec.snapshot()
	if len(rows2) != len(rows) || len(gaps2) != len(gaps) {
		t.Fatalf("a second ledger run grew rows %d->%d gaps %d->%d", len(rows), len(rows2), len(gaps), len(gaps2))
	}
}

// TestShellLedgerSymlinkDirGap pins D6: paths under a symlinked directory are
// classified as skipped (never indexed, never shown), and the ledger records
// them as symlinked_dir gaps while the card carries no Unavailable flag from
// them.
func TestShellLedgerSymlinkDirGap(t *testing.T) {
	root := newShellDiffRepo(t)
	ctx := context.Background()
	repo := shellDiffRepoFor(ctx, root)
	if repo == nil {
		t.Fatal("repository not registered")
	}
	realDir := filepath.Join(root, "realdir")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	t.Run("classify", func(t *testing.T) {
		kept, newLarge, symlinkSkipped := repo.classifyChanged(map[string]struct{}{"linkdir/a.txt": {}})
		if len(kept) != 0 || len(newLarge) != 0 {
			t.Fatalf("kept = %v large = %v, want nothing kept for a symlinked dir", kept, newLarge)
		}
		if !symlinkSkipped["linkdir/a.txt"] {
			t.Fatalf("symlinkSkipped = %v, want linkdir/a.txt", symlinkSkipped)
		}
	})
	t.Run("ledger-gap", func(t *testing.T) {
		st := NewState(root)
		st.SetHistoryDir(filepath.Join(t.TempDir(), "history"))
		rec := &recordingShellLedger{}
		st.SetFileChangeRecorder(rec)
		gatedCtx := WithConversationSessionID(WithProjectRoot(WithProjectType(context.Background(), "coding"), root), "sess-link")
		gatedCtx = WithTurnAnchorMessageID(gatedCtx, 7)

		run := &shellEditDiffRun{token: &shellDiffToken{}, startedAt: time.Now()}
		repo.mu.Lock()
		snap, err := repo.snapshot(ctx)
		repo.mu.Unlock()
		if err != nil {
			t.Fatalf("baseline snapshot: %v", err)
		}
		run.watches = []shellDiffWatch{{
			repo:       repo,
			before:     snap.tree,
			beforeSnap: shellSnapState{tree: snap.tree, large: map[string]string{}, symlink: map[string]bool{}},
			beforeAtMs: time.Now().UnixMilli(),
			cwd:        root,
		}}
		run.watchResults = []*watchDiffResult{{
			largeRel:      nil,
			largeDeltaRel: nil,
			beforeLarge:   map[string]string{},
			afterSymlink:  map[string]bool{"linkdir/a.txt": true},
			afterLarge:    map[string]string{},
		}}
		run.mu.Lock()
		run.finished = true
		run.lastExternal = map[string]struct{}{}
		run.mu.Unlock()

		st.recordShellLedger(gatedCtx, "cmd", run)
		rows, gaps := rec.snapshot()
		if len(rows) != 0 {
			t.Fatalf("rows = %+v, want none", rows)
		}
		found := false
		for _, g := range gaps {
			// addGap canonicalizes through resolveForLedger, which resolves
			// the parent symlink: the gap is recorded under realdir/a.txt.
			if g.Reason == "symlinked_dir" && strings.HasSuffix(g.Path, "realdir"+string(filepath.Separator)+"a.txt") {
				found = true
			}
		}
		if !found {
			t.Fatalf("gaps = %+v, want a symlinked_dir gap for the canonical path", gaps)
		}
		// The symlink alone never marks a card unavailable.
		run.mu.Lock()
		fin := run.finished
		run.mu.Unlock()
		if fin && run.cachedDiff != nil && run.cachedDiff.Unavailable {
			t.Fatalf("the symlink gap set the card's Unavailable flag: %+v", run.cachedDiff)
		}
	})
}

// TestShellDiffNestedRepoNoDoubleCount pins NF5: an outer non-git root with a
// nested git repository counts the nested file exactly once — on the card,
// in MoreFiles, and in the ledger.
func TestShellDiffNestedRepoNoDoubleCount(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	outer := t.TempDir()
	sub := filepath.Join(outer, "subrepo")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = sub
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "t@t")
	gitRun("config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun("add", "-A")
	gitRun("commit", "-qm", "init")
	top := strings.TrimSpace(gitOutput(t, sub, "rev-parse", "--show-toplevel"))
	t.Cleanup(func() { forgetShellDiffRepo(top); forgetShellDiffRepo(outer) })

	ctx := context.Background()
	run := beginShellEditDiff(ctx, "printf 'v2\\n' > a.txt", sub, false, outer)
	if run == nil {
		t.Fatal("beginShellEditDiff returned nil")
	}
	if len(run.watches) != 2 {
		t.Fatalf("watches = %d, want the nested repo and the outer standalone root", len(run.watches))
	}
	if err := os.WriteFile(filepath.Join(sub, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	diff := run.finish(ctx, "printf 'v2\\n' > a.txt", 0, nil)
	if diff == nil {
		t.Fatal("finish returned nil")
	}
	count := 0
	for _, p := range diff.ChangedFiles {
		if p == filepath.Join(top, "a.txt") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("ChangedFiles mentions subrepo/a.txt %d times (%v)", count, diff.ChangedFiles)
	}
	files := 0
	for _, f := range diff.Files {
		if f.Path == filepath.Join(top, "a.txt") {
			files++
		}
	}
	if files != 1 {
		t.Fatalf("Files mentions subrepo/a.txt %d times (%+v)", files, diff.Files)
	}
	if diff.MoreFiles != 0 {
		t.Fatalf("MoreFiles = %d, want 0", diff.MoreFiles)
	}
}
