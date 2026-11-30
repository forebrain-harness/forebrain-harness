package tool

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReviewWriteScope is the reproduction workspace a coding conversation's plan
// reviewer is given: a scratch directory of its own under the OS temp directory
// and, in a repository, a directory under the project's .worktrees for a git
// worktree, plus the repository's worktrees registry. The directories are what
// the review task names, and ownRoots is what makes the file tools able to
// resolve them.
//
// It is a convenience, not a write gate: a review's file tools and shell run
// under the session's ordinary sandbox and approval policy, and the reviewer
// keeps the project's production code unchanged by instruction (owner ruling
// 2026-11-30). An office or batch reviewer gets no scope at all and does its
// document work in OS temp.
type ReviewWriteScope struct {
	scratch string
	// gitWorktrees is <git common dir>/worktrees when the review has a
	// worktree directory, "" otherwise.
	gitWorktrees string
	// worktree is the empty directory under <main worktree>/.worktrees the
	// review's git worktree goes in, "" outside a repository.
	worktree string
}

// NewReviewWriteScope builds the scope of one review. scratch is the review's
// own directory, gitWorktrees the repository's worktrees registry and worktree
// the review's directory under <main worktree>/.worktrees — both "" outside a
// repository.
func NewReviewWriteScope(scratch, gitWorktrees, worktree string) *ReviewWriteScope {
	scope := &ReviewWriteScope{
		scratch: filepath.Clean(scratch),
	}
	// Either both or neither: the registry is only named so a worktree can be
	// added in the review's directory.
	if gitWorktrees, worktree = strings.TrimSpace(gitWorktrees), strings.TrimSpace(worktree); gitWorktrees != "" && worktree != "" {
		scope.gitWorktrees = filepath.Clean(gitWorktrees)
		scope.worktree = filepath.Clean(worktree)
	}
	return scope
}

// PrepareReviewWriteScope builds a review's scope for the project at
// projectRoot: a fresh scratch directory under the OS temp directory, and — in
// a git repository — an empty directory of its own under the repository's
// .worktrees for the review's worktree, plus the repository's worktrees
// registry, created if git has not made it yet.
func PrepareReviewWriteScope(ctx context.Context, projectRoot string) (*ReviewWriteScope, error) {
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return nil, fmt.Errorf("plan review: no project root")
	}
	scratch, err := os.MkdirTemp("", "forebrain-plan-review-")
	if err != nil {
		return nil, err
	}
	registry, worktree := "", ""
	if out, gitErr := shellDiffRun(ctx, shellDiffDiscoveryEnv(), worktreeGitTimeout, nil,
		"-C", projectRoot, "rev-parse", "--path-format=absolute", "--git-common-dir"); gitErr == nil {
		if common := strings.TrimSpace(out); common != "" {
			dir := filepath.Join(filepath.Clean(common), "worktrees")
			if os.MkdirAll(dir, 0o755) == nil {
				registry = dir
			}
		}
	}
	if registry != "" {
		if parent := WorktreesDir(ctx, projectRoot); parent != "" && os.MkdirAll(parent, 0o755) == nil {
			EnsureWorktreesIgnored(ctx, projectRoot)
			if dir, mkErr := os.MkdirTemp(parent, "plan-review-"); mkErr == nil {
				worktree = dir
			}
		}
	}
	return NewReviewWriteScope(scratch, registry, worktree), nil
}

// Release tidies a finished review's directories. Its tmp/ only ever held
// temporary files, and a directory the reviewer never wrote to is removed, so
// a review that reproduced nothing leaves nothing behind. What the reviewer
// did write - tests, scripts, a worktree - stays, as its report lists.
func (s *ReviewWriteScope) Release() {
	if s == nil || s.scratch == "" {
		return
	}
	_ = os.RemoveAll(filepath.Join(s.scratch, "tmp"))
	// Remove only succeeds on an empty directory, which is exactly the case
	// to clean up.
	_ = os.Remove(s.scratch)
	if s.worktree != "" {
		_ = os.Remove(s.worktree)
	}
}

// Scratch is the review's own directory.
func (s *ReviewWriteScope) Scratch() string {
	if s == nil {
		return ""
	}
	return s.scratch
}

// GitWorktrees is the repository's worktrees registry, "" when the review has
// no worktree directory.
func (s *ReviewWriteScope) GitWorktrees() string {
	if s == nil {
		return ""
	}
	return s.gitWorktrees
}

// Worktree is the empty directory the review's git worktree goes in, under
// the repository's .worktrees; "" outside a repository.
func (s *ReviewWriteScope) Worktree() string {
	if s == nil {
		return ""
	}
	return s.worktree
}

// ownRoots are the directories that belong to the review alone: its scratch
// directory and, in a repository, its worktree directory. The file tools resolve
// a path inside them without falling to the approval path, which is what lets a
// reviewer write the directories its task names.
func (s *ReviewWriteScope) ownRoots() []string {
	if s == nil {
		return nil
	}
	roots := []string{s.scratch}
	if s.worktree != "" {
		roots = append(roots, s.worktree)
	}
	return roots
}

// WithReviewWriteScope attaches a plan review's write scope to its context.
func WithReviewWriteScope(ctx context.Context, scope *ReviewWriteScope) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyReviewWriteScope, scope)
}

// ReviewWriteScopeFromContext returns the review write scope on ctx, nil when
// the run is not a coding plan review.
func ReviewWriteScopeFromContext(ctx context.Context) *ReviewWriteScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(ctxKeyReviewWriteScope).(*ReviewWriteScope)
	return scope
}
