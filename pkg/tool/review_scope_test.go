package tool

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
)

// reviewFixture is a project with one production file and one existing test,
// and a scope over it with its own scratch directory and a worktree directory
// under the project's .worktrees.
func reviewFixture(t *testing.T) (project, scratch string, scope *ReviewWriteScope) {
	t.Helper()
	project = t.TempDir()
	scratch = t.TempDir()
	worktree := filepath.Join(project, WorktreesDirName, "plan-review-1")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"pkg/a.go", "pkg/a_test.go"} {
		path := filepath.Join(project, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return project, scratch, NewReviewWriteScope(scratch, filepath.Join(project, ".git", "worktrees"), worktree)
}

// The reviewer's file tools are visible without any scope, and its run still
// cannot take the two plan-mode tools: those decide the very question the review
// was called to advise on (owner ruling 2026-11-30 removed the write gate, not
// the mode gate).
func TestPlanReviewerSeesTheFileToolsAndNoModeTools(t *testing.T) {
	st := NewState(t.TempDir())
	reviewer := WithSubagentType(context.Background(), "plan-reviewer")
	for _, name := range []string{"write_file", "edit_file"} {
		if err := st.GuardTool(reviewer, name); err != nil {
			t.Errorf("a plan reviewer may not call %s: %v", name, err)
		}
	}
	for _, name := range []string{"enter_plan_mode", "exit_plan_mode"} {
		if err := st.GuardTool(reviewer, name); err == nil {
			t.Errorf("a plan reviewer may call %s", name)
		}
	}
	all := []string{"read_file", "shell", "write_file", "edit_file", "exit_plan_mode"}
	got := VisibleToolsForSubagentRun("plan-reviewer", all)
	if !containsTool(got, "write_file") || !containsTool(got, "edit_file") || containsTool(got, "exit_plan_mode") {
		t.Errorf("reviewer tools = %v, want the writing tools and no plan-mode tool", got)
	}
	// The type is write-capable, so it may ask for write grants like any other.
	if TypedSubagentBlocksFileWrites("plan-reviewer") {
		t.Error("plan-reviewer still counts as write-free")
	}
	if tier := BuiltinSubagentToolsTier("plan-reviewer"); tier != appcfg.SubagentToolsEdit {
		t.Errorf("plan-reviewer tier = %q, want edit", tier)
	}
}

// TestReleaseKeepsOnlyWhatTheReviewerWrote checks a finished review's
// scratch: temporary files go, a directory nothing was written to goes, and
// anything the reviewer did write stays.
func TestReleaseKeepsOnlyWhatTheReviewerWrote(t *testing.T) {
	base := t.TempDir()
	empty := filepath.Join(base, "empty")
	if err := os.MkdirAll(filepath.Join(empty, "tmp", "go-build1"), 0o755); err != nil {
		t.Fatal(err)
	}
	unusedTree := filepath.Join(base, WorktreesDirName, "plan-review-1")
	if err := os.MkdirAll(unusedTree, 0o755); err != nil {
		t.Fatal(err)
	}
	NewReviewWriteScope(empty, filepath.Join(base, ".git", "worktrees"), unusedTree).Release()
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("an unused scratch directory survived: %v", err)
	}
	if _, err := os.Stat(unusedTree); !os.IsNotExist(err) {
		t.Errorf("an unused worktree directory survived: %v", err)
	}
	used := filepath.Join(base, "used")
	if err := os.MkdirAll(filepath.Join(used, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(used, "repro.sh")
	if err := os.WriteFile(script, []byte("echo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	usedTree := filepath.Join(base, WorktreesDirName, "plan-review-2")
	if err := os.MkdirAll(usedTree, 0o755); err != nil {
		t.Fatal(err)
	}
	checkout := filepath.Join(usedTree, "main.go")
	if err := os.WriteFile(checkout, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	NewReviewWriteScope(used, filepath.Join(base, ".git", "worktrees"), usedTree).Release()
	if _, err := os.Stat(script); err != nil {
		t.Errorf("the reviewer's script was removed: %v", err)
	}
	if _, err := os.Stat(checkout); err != nil {
		t.Errorf("the reviewer's worktree was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(used, "tmp")); !os.IsNotExist(err) {
		t.Errorf("tmp/ survived: %v", err)
	}
}

// ownRoots is what makes the review's own directories resolvable by the file
// tools: a path inside them never falls to the approval path, which is the point
// of provisioning them.
func TestReviewOwnRootsAreResolvable(t *testing.T) {
	project, scratch, scope := reviewFixture(t)
	st := NewState(project)
	ctx := WithReviewWriteScope(WithSubagentType(context.Background(), "plan-reviewer"), scope)
	for _, target := range []string{filepath.Join(scratch, "repro.sh"), filepath.Join(scope.Worktree(), "pkg", "a.go")} {
		resolved, err := resolveFileToolPath(ctx, st, target, "write")
		if err != nil {
			t.Fatalf("the review's own directory is not resolvable (%s): %v", target, err)
		}
		if resolved == "" {
			t.Fatalf("resolving %s returned nothing", target)
		}
	}
}
