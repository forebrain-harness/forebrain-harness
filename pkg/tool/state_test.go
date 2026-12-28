package tool

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
)

func TestPerRunHooksOverrideSharedStateWithoutCrossRouting(t *testing.T) {
	st := NewState(t.TempDir())
	var fallbackSteps, firstSteps, secondSteps atomic.Int32
	st.SetStepHook(func(context.Context, StepEvent) { fallbackSteps.Add(1) })
	st.SetSubagentApprovalHook(func(ctx context.Context, _ *RequiresActionError) (context.Context, error) {
		return context.WithValue(ctx, ctxKey("hook_result"), "fallback"), nil
	})

	first := WithStepHook(context.Background(), func(context.Context, StepEvent) { firstSteps.Add(1) })
	first = WithSubagentApprovalHook(first, func(ctx context.Context, _ *RequiresActionError) (context.Context, error) {
		return context.WithValue(ctx, ctxKey("hook_result"), "first"), nil
	})
	second := WithStepHook(context.Background(), func(context.Context, StepEvent) { secondSteps.Add(1) })
	second = WithSubagentApprovalHook(second, func(ctx context.Context, _ *RequiresActionError) (context.Context, error) {
		return context.WithValue(ctx, ctxKey("hook_result"), "second"), nil
	})

	StepHookFromContext(first, st)(first, StepEvent{})
	StepHookFromContext(second, st)(second, StepEvent{})
	StepHookFromContext(context.Background(), st)(context.Background(), StepEvent{})
	if firstSteps.Load() != 1 || secondSteps.Load() != 1 || fallbackSteps.Load() != 1 {
		t.Fatalf("step routing first=%d second=%d fallback=%d", firstSteps.Load(), secondSteps.Load(), fallbackSteps.Load())
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		want string
	}{{"first", first, "first"}, {"second", second, "second"}, {"fallback", context.Background(), "fallback"}} {
		resolved, err := SubagentApprovalHookFromContext(tc.ctx, st)(tc.ctx, nil)
		if err != nil || resolved.Value(ctxKey("hook_result")) != tc.want {
			t.Fatalf("%s subagent routing value=%v err=%v", tc.name, resolved.Value(ctxKey("hook_result")), err)
		}
	}
}

func TestForkChildNotebookStateCopiesReadCache(t *testing.T) {
	tmp := t.TempDir()
	nb := filepath.Join(tmp, "note.md")
	if err := os.WriteFile(nb, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent := NewState(tmp)
	fi, err := os.Stat(nb)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(nb)
	if err != nil {
		t.Fatal(err)
	}
	parent.RememberRead(nb, fi.ModTime(), fi.Size(), raw)

	child := ForkChildNotebookState(parent, nb)
	if child == nil {
		t.Fatal("nil child")
	}
	rs, ok := child.GetReadState(nb)
	if !ok {
		t.Fatal("expected read state on child")
	}
	if rs.Size != fi.Size() {
		t.Fatalf("size=%d want %d", rs.Size, fi.Size())
	}
}

func TestForkChildNotebookStateEmptyPath(t *testing.T) {
	st := NewState(t.TempDir())
	if x := ForkChildNotebookState(st, "  "); x == nil {
		t.Fatal("expected non-nil")
	}
}

func TestForkChildNotebookStateNoParentEntry(t *testing.T) {
	tmp := t.TempDir()
	nb := filepath.Join(tmp, "nope.md")
	parent := NewState(tmp)
	ch := ForkChildNotebookState(parent, nb)
	if len(ch.AllowedRoots()) != 1 {
		t.Fatalf("roots=%d", len(ch.AllowedRoots()))
	}
	if _, ok := ch.GetReadState(nb); ok {
		t.Fatal("unexpected read state")
	}
}

// The helpers below were production functions that only the tests in this
// package ever called: each is a thin composition of live code. They live
// here so the production files carry no unused code while the tests keep
// exercising the live functions underneath.

func ForkChildNotebookState(parent *State, notebookAbs string) *State {
	notebookAbs = strings.TrimSpace(notebookAbs)
	if notebookAbs == "" {
		return NewState()
	}
	notebookAbs = filepath.Clean(notebookAbs)
	child := NewState(notebookAbs)
	if parent == nil {
		return child
	}
	parent.mu.Lock()
	rs, ok := parent.readFiles[notebookAbs]
	parent.mu.Unlock()
	if !ok {
		return child
	}
	child.mu.Lock()
	child.readFiles[notebookAbs] = rs
	child.mu.Unlock()
	return child
}

// ---- session-lifecycle cleanup ----
// The tests below pin the cleanup half of the state's session lifecycle: the
// maps a long-lived gateway accumulates forever unless something collects them,
// and the collection rules that keep it from taking something a live
// conversation still reads.

func newLifecycleTestState(t *testing.T) *State {
	t.Helper()
	st := NewState()
	if st == nil {
		t.Fatal("NewState")
	}
	return st
}

// The helpers below write the unexported maps directly (same package) with the
// timestamps a real writer would have recorded, so the tests pin the cleanup
// rules without reproducing each writer's call path.
func setContextShotForTest(st *State, sid string) {
	st.mu.Lock()
	st.contextShots[sid] = json.RawMessage(`{}`)
	st.mu.Unlock()
}

func setRuntimeModeForTest(st *State, sid string) {
	st.mu.Lock()
	if st.sessionRuntimeModes == nil {
		st.sessionRuntimeModes = make(map[string]runtimeSessionMode)
	}
	st.sessionRuntimeModes[sid] = runtimeSessionMode{mode: "agent"}
	st.mu.Unlock()
}

func recordSpillForTest(st *State, runID string, at time.Time) {
	st.mu.Lock()
	if st.toolSpills == nil {
		st.toolSpills = make(map[string][]ToolResultSpill)
	}
	st.toolSpills[runID] = append(st.toolSpills[runID], ToolResultSpill{RunID: runID, Path: "/tmp/x", CreatedAt: at})
	st.mu.Unlock()
}

func expireApprovedWriteForTest(st *State, path string) {
	// Grants are keyed by the normalized path, which on Windows is a native
	// drive path even when the test names "/p".
	key := path
	if normalized := normalizeRootPath(path); normalized != "" {
		key = normalized
	}
	st.mu.Lock()
	st.approvedWrites[key] = time.Now().Add(-2 * approvedWriteTTL)
	st.mu.Unlock()
}

func rememberTouchForTest(st *State, path string, at time.Time) {
	st.mu.Lock()
	st.readFiles[path] = ReadState{AbsPath: path, ReadAt: at}
	st.mu.Unlock()
}

func TestSessionIDsListsEverySessionKeyedMap(t *testing.T) {
	st := newLifecycleTestState(t)
	if ids := st.SessionIDs(); len(ids) != 0 {
		t.Fatalf("a fresh state reports %v", ids)
	}
	setContextShotForTest(st, "s-shot")
	st.RecordToolResultSpill(ToolResultSpill{SessionID: "s-spill", RunID: "r-2", Path: "/tmp/x"})
	setRuntimeModeForTest(st, "s-mode")

	got := map[string]bool{}
	for _, sid := range st.SessionIDs() {
		got[sid] = true
	}
	for _, want := range []string{"s-shot", "s-spill", "s-mode"} {
		if !got[want] {
			t.Fatalf("SessionIDs = %v, missing %s", got, want)
		}
	}
	if len(got) != 3 {
		t.Fatalf("SessionIDs = %v, want exactly the three sessions", got)
	}
}

func TestDropSessionsForgetsEverythingTheSessionLeft(t *testing.T) {
	st := newLifecycleTestState(t)
	setContextShotForTest(st, "gone")
	st.RecordToolResultSpill(ToolResultSpill{SessionID: "gone", RunID: "r-gone", Path: "/tmp/g"})
	st.RecordToolResultSpill(ToolResultSpill{SessionID: "kept", RunID: "r-kept", Path: "/tmp/k"})
	setRuntimeModeForTest(st, "gone")

	if dropped := st.DropSessions([]string{"gone"}); dropped != 1 {
		t.Fatalf("DropSessions reported %d, want 1", dropped)
	}
	// Idempotent, and an unknown id is a no-op.
	if dropped := st.DropSessions([]string{"gone", "never-here"}); dropped != 0 {
		t.Fatalf("second DropSessions reported %d, want 0", dropped)
	}
	if ids := st.SessionIDs(); len(ids) != 1 || ids[0] != "kept" {
		t.Fatalf("SessionIDs after drop = %v, want only the kept session", ids)
	}
	// The run bucket of the dropped session went with it; the live one's stayed.
	if spills := st.ToolResultSpills("kept", ""); len(spills) != 1 {
		t.Fatalf("the kept session's spills = %d, want 1", len(spills))
	}
}

func TestTrimRunKeyedDropsStaleBucketsAndExpiredWriteGrants(t *testing.T) {
	st := newLifecycleTestState(t)
	old := time.Now().Add(-2 * time.Hour)
	recordSpillForTest(st, "r-old", old)
	recordSpillForTest(st, "r-fresh", time.Now())
	st.RememberApprovedWrite("/approved/path")
	// A grant nobody has read since it expired: the read path cleans its own,
	// the trim is for the ones between reads.
	st.RememberApprovedWrite("/expired/path")
	expireApprovedWriteForTest(st, "/expired/path")

	if st.ApprovedWrite("/approved/path") != true {
		t.Fatal("a fresh write grant must hold")
	}
	dropped := st.TrimRunKeyed(time.Hour)
	if dropped != 2 {
		t.Fatalf("TrimRunKeyed dropped %d, want exactly the stale spill bucket and the expired grant", dropped)
	}
	if st.ApprovedWrite("/expired/path") {
		t.Fatal("the expired grant survived the trim")
	}
	if spills := st.ToolResultSpills("", "r-old"); len(spills) != 0 {
		t.Fatal("the stale run bucket survived")
	}
	if spills := st.ToolResultSpills("", "r-fresh"); len(spills) == 0 {
		t.Fatal("the fresh run bucket was trimmed")
	}
}

func TestApprovedWriteExpiresWithItsTurn(t *testing.T) {
	st := newLifecycleTestState(t)
	st.RememberApprovedWrite("/p")
	if !st.ApprovedWrite("/p") {
		t.Fatal("a grant must be valid immediately")
	}
	expireApprovedWriteForTest(st, "/p")
	if st.ApprovedWrite("/p") {
		t.Fatal("a grant older than the turn horizon must have expired")
	}
	// Expiry reads as absence, not as a poisoned entry.
	if st.ApprovedWrite("/never-granted") {
		t.Fatal("an ungranted path read as granted")
	}
}

func TestTrimStaleReadStatesKeepsFreshBaselines(t *testing.T) {
	st := newLifecycleTestState(t)
	rememberTouchForTest(st, "/old/file", time.Now().Add(-2*time.Hour))
	rememberTouchForTest(st, "/new/file", time.Now())
	if dropped := st.TrimStaleReadStates(time.Hour); dropped != 1 {
		t.Fatalf("TrimStaleReadStates dropped %d, want 1", dropped)
	}
	if _, ok := st.GetReadState("/new/file"); !ok {
		t.Fatal("the fresh baseline was trimmed")
	}
	if _, ok := st.GetReadState("/old/file"); ok {
		t.Fatal("the stale baseline survived")
	}
}

func TestToolStepStartedAtIsAbsentWithoutADispatcher(t *testing.T) {
	if got := ToolStepStartedAtFromContext(context.Background()); !got.IsZero() {
		t.Fatalf("start without WithToolStepStartedAt = %v, want zero", got)
	}
}

func TestNamedReadObservers(t *testing.T) {
	st := NewState(t.TempDir())
	if st.ReadObserver() != nil {
		t.Fatal("no observer installed, ReadObserver must be nil")
	}
	var order []string
	st.SetNamedReadObserver("zeta", func(context.Context, string, []byte) {
		order = append(order, "zeta")
	})
	st.SetNamedReadObserver("alpha", func(context.Context, string, []byte) {
		order = append(order, "alpha")
	})
	observer := st.ReadObserver()
	if observer == nil {
		t.Fatal("observers installed, ReadObserver must not be nil")
	}
	observer(context.Background(), "/x", []byte("body"))
	if len(order) != 2 || order[0] != "alpha" || order[1] != "zeta" {
		t.Fatalf("observer order=%v want [alpha zeta] (name order)", order)
	}
	// A fan-out already in hand is not affected by a later removal.
	st.SetNamedReadObserver("alpha", nil)
	observer(context.Background(), "/x", []byte("body"))
	if len(order) != 4 || order[2] != "alpha" || order[3] != "zeta" {
		t.Fatalf("held fan-out order=%v want [alpha zeta alpha zeta]", order)
	}
	if st.ReadObserver() == nil {
		t.Fatal("one observer still installed, ReadObserver must not be nil")
	}
	// Removing the last observer returns ReadObserver to nil.
	st.SetNamedReadObserver("zeta", nil)
	if st.ReadObserver() != nil {
		t.Fatal("all observers removed, ReadObserver must be nil")
	}
	// The legacy single-observer front door still works and joins the fan-out.
	var legacy int
	st.SetReadObserver(func(context.Context, string, []byte) { legacy++ })
	if observer := st.ReadObserver(); observer == nil {
		t.Fatal("legacy SetReadObserver must install an observer")
	} else {
		observer(context.Background(), "/x", []byte("body"))
	}
	if legacy != 1 {
		t.Fatalf("legacy observer calls=%d want 1", legacy)
	}
	// ...and clears it again with nil.
	st.SetReadObserver(nil)
	if st.ReadObserver() != nil {
		t.Fatal("legacy nil must remove the observer")
	}
}

// A typed run whose definition is custom — configuration, not a type name — has
// its tool policy on the context. One that carries the source without the
// policy is a run that lost it, and the static per-type table knows nothing
// about a custom name, so it must be recognised and refused.
func TestCustomSubagentPolicyMissing(t *testing.T) {
	typed := WithSubagentType(context.Background(), "repo-scout")
	custom := WithSubagentDefinitionSource(typed, SubagentDefinitionSourceCustom)
	cases := []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{"not a subagent", context.Background(), false},
		{"built-in typed run", WithSubagentDefinitionSource(WithSubagentType(context.Background(), "explore"), "built-in"), false},
		{"typed run, no source", typed, false},
		{"custom source, no type", WithSubagentDefinitionSource(context.Background(), SubagentDefinitionSourceCustom), false},
		{"custom source, no policy", custom, true},
		{"custom source with policy", WithSubagentToolPolicy(custom, SubagentToolPolicy{Mode: appcfg.SubagentToolsReadOnly}), false},
	}
	for _, tc := range cases {
		if got := CustomSubagentPolicyMissing(tc.ctx); got != tc.want {
			t.Errorf("%s: CustomSubagentPolicyMissing = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestIsWithinDirAcceptsDotDotNames(t *testing.T) {
	dir := t.TempDir()
	if !isWithinDir(filepath.Join(dir, "..idea.md"), dir) {
		t.Fatal("a file named ..idea.md directly inside the plan directory is a sanctioned plan write")
	}
	if isWithinDir(filepath.Join(dir, "sub", "..idea.md"), dir) {
		t.Fatal("a subdirectory must stay out")
	}
	if isWithinDir(dir, dir) {
		t.Fatal("the directory itself is not a file inside it")
	}
}

// TestWorkingDirPrefersTheTaskWorkspace pins where a batch turn's tools act:
// the execution's workspace, while the project root stays the conversation's
// identity for everything that resolves against it.
func TestWorkingDirPrefersTheTaskWorkspace(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "tasks", "tsk-1", "1")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := WithProjectRoot(context.Background(), root)
	ctx = WithTaskWorkspace(ctx, workspace)

	got, err := WorkingDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != workspace {
		t.Fatalf("WorkingDir = %q, want the task workspace %q", got, workspace)
	}
	if ProjectRootFromContext(ctx) != root {
		t.Fatalf("the project root changed to %q", ProjectRootFromContext(ctx))
	}
	resolved, err := ResolvePath(ctx, "outputs/report.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(workspace, "outputs", "report.xlsx"); resolved != want {
		t.Fatalf("ResolvePath = %q, want %q", resolved, want)
	}

	// A conversation without a task workspace is unchanged.
	plain, err := WorkingDir(WithProjectRoot(context.Background(), root))
	if err != nil {
		t.Fatal(err)
	}
	if plain != root {
		t.Fatalf("WorkingDir without a task workspace = %q, want the project root %q", plain, root)
	}
	if TaskWorkspaceFromContext(context.Background()) != "" {
		t.Fatal("a plain context carries a task workspace")
	}
}

// TestWorkingDirPrefersTheIsolatedWorktree pins where an isolated subagent's
// tools act (owner 2026-11-10): the worktree its dispatch resolved, ahead of
// every other root, so a relative edit and the shell's cwd land there.
func TestWorkingDirPrefersTheIsolatedWorktree(t *testing.T) {
	root := t.TempDir()
	worktree := filepath.Join(root, ".worktrees", "demo-exec")
	workspace := filepath.Join(root, "tasks", "tsk-1", "1")
	for _, dir := range []string{worktree, workspace} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := WithProjectRoot(context.Background(), root)
	ctx = WithTaskWorkspace(ctx, workspace)
	ctx = WithIsolatedWorktree(ctx, worktree)

	got, err := WorkingDir(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got != worktree {
		t.Fatalf("WorkingDir = %q, want the isolated worktree %q", got, worktree)
	}
	if ProjectRootFromContext(ctx) != root {
		t.Fatalf("the project root changed to %q", ProjectRootFromContext(ctx))
	}
	resolved, err := ResolvePath(ctx, "pkg/a.go")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(worktree, "pkg", "a.go"); resolved != want {
		t.Fatalf("ResolvePath = %q, want %q", resolved, want)
	}
	// The isolation is not a task workspace: a run without one keeps asking
	// for approvals.
	plain := WithIsolatedWorktree(WithProjectRoot(context.Background(), root), worktree)
	if TaskWorkspaceFromContext(plain) != "" {
		t.Fatal("an isolated worktree must not read as a task workspace")
	}
	if IsolatedWorktreeFromContext(context.Background()) != "" {
		t.Fatal("a plain context carries an isolated worktree")
	}
}

// TestGuardWriteRefusesOutsideTheIsolatedWorktree pins the hard boundary
// (owner 2026-11-10): a worktree subagent writes inside its worktree and
// nowhere else — not the conversation's tree it was checked out from, not a
// symlink out of the worktree — and an ordinary turn keeps its own guard.
func TestGuardWriteRefusesOutsideTheIsolatedWorktree(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	worktree := filepath.Join(project, ".worktrees", "demo-exec")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(worktree, "pkg"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(worktree, "escape")
	testkit.SymlinkOrSkip(t, outside, link)
	st := NewState(project)
	ctx := WithIsolatedWorktree(WithProjectRoot(context.Background(), project), worktree)

	for _, path := range []string{
		filepath.Join(worktree, "pkg", "a.go"),
		filepath.Join(worktree, "new.txt"),
	} {
		if err := st.GuardWrite(ctx, path); err != nil {
			t.Fatalf("a write inside the worktree must pass: %v", err)
		}
	}
	for name, path := range map[string]string{
		"the project root":    filepath.Join(project, "shared.txt"),
		"a sibling worktree":  filepath.Join(project, ".worktrees", "other", "x.txt"),
		"a symlink out of it": filepath.Join(link, "x.txt"),
		"a traversal":         filepath.Join(worktree, "..", "..", "x.txt"),
	} {
		err := st.GuardWrite(ctx, path)
		if err == nil {
			t.Fatalf("a write to %s must be refused", name)
		}
		if !strings.Contains(err.Error(), "writes are confined to its worktree "+worktree) {
			t.Fatalf("the refusal for %s must name the worktree, got %v", name, err)
		}
	}
	// A turn that is not isolated keeps today's behavior, whatever the path.
	ordinaryCtx := WithProjectRoot(context.Background(), project)
	if err := st.GuardWrite(ordinaryCtx, filepath.Join(project, "shared.txt")); err != nil {
		t.Fatalf("a turn without a worktree keeps its ordinary write guard: %v", err)
	}
}

// TestGuardWriteConfinesBatchWrites pins the file-tool half of a batch task's
// write boundary (plans/150): the task's own directory is writable, everything
// else — the project root it sits in, a traversal, a symlink out of it — is not,
// and a turn without a task workspace keeps today's behavior exactly.
func TestGuardWriteConfinesBatchWrites(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(workspace, "outputs"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(workspace, "escape")
	testkit.SymlinkOrSkip(t, outside, link)
	st := NewState(project)
	batchCtx := WithTaskWorkspace(context.Background(), workspace)

	for _, path := range []string{
		filepath.Join(workspace, "outputs", "a.txt"),
		filepath.Join(workspace, "new.txt"),
	} {
		if err := st.GuardWrite(batchCtx, path); err != nil {
			t.Fatalf("write inside the task workspace must pass: %v", err)
		}
	}
	for name, path := range map[string]string{
		"the project root":        filepath.Join(project, "shared.txt"),
		"a sibling task":          filepath.Join(project, "tasks", "T2", "1", "x.txt"),
		"a traversal":             filepath.Join(workspace, "..", "..", "..", "x.txt"),
		"a symlink out of the ws": filepath.Join(link, "x.txt"),
	} {
		if err := st.GuardWrite(batchCtx, path); err == nil {
			t.Fatalf("write to %s must be refused", name)
		}
	}
	// No task workspace: unchanged behavior, whatever the path.
	ordinaryCtx := WithProjectRoot(context.Background(), project)
	if err := st.GuardWrite(ordinaryCtx, filepath.Join(project, "shared.txt")); err != nil {
		t.Fatalf("a non-batch turn keeps its ordinary write guard: %v", err)
	}
}

// TestReadPathDeniedInForBatch pins the file-tool half of a batch task's read
// boundary (plans/150): the task's workspace and the shared skill roots are
// readable, the project root it sits in, a sibling task and the Forebrain home
// are not, and a turn without a task workspace falls back to the runner's own
// deny list.
func TestReadPathDeniedInForBatch(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	sibling := filepath.Join(project, "tasks", "T2", "1")
	home := filepath.Join(base, "home")
	skillRoots := filepath.Join(home, "skills")
	skillRoot := filepath.Join(skillRoots, "demo")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{workspace, sibling, skillRoot, filepath.Join(home, "other"), outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	st := NewState(project)
	st.ReplaceLoadedSkillCatalog([]LoadedSkill{{Name: "demo", RootDir: skillRoot}})
	batchCtx := WithTaskWorkspace(context.Background(), workspace)
	batchCtx = WithBatchBoundary(batchCtx, NewBatchBoundary(workspace, project, home, []string{skillRoots}))

	for name, path := range map[string]string{
		"the workspace":               filepath.Join(workspace, "inputs", "a.txt"),
		"a skill under the home":      filepath.Join(skillRoot, "SKILL.md"),
		"a file outside the boundary": filepath.Join(outside, "notes.txt"),
		"the system's own files":      "/etc/hosts",
	} {
		if st.ReadPathDeniedIn(batchCtx, path) {
			t.Fatalf("%s must stay readable", name)
		}
	}
	for name, path := range map[string]string{
		"the project root": filepath.Join(project, "shared.txt"),
		"a sibling task":   filepath.Join(sibling, "secret.txt"),
		"the home":         filepath.Join(home, "other", "private.txt"),
		"the state file":   filepath.Join(home, "state", "forebrain.state.sqlite"),
	} {
		if !st.ReadPathDeniedIn(batchCtx, path) {
			t.Fatalf("reading %s must be denied", name)
		}
	}
	if !st.ReadDirPrunableIn(batchCtx, sibling) {
		t.Fatal("a sibling task's directory is prunable in a batch walk")
	}
	if !st.ReadDirPrunableIn(batchCtx, filepath.Join(home, "other")) {
		t.Fatal("a home directory with no exception under it is prunable")
	}
	if st.ReadDirPrunableIn(batchCtx, project) || st.ReadDirPrunableIn(batchCtx, workspace) {
		t.Fatal("the project root is walkable down to the workspace, and the workspace itself is not prunable")
	}
	if st.ReadDirPrunableIn(batchCtx, skillRoots) {
		t.Fatal("the skill roots hold the exceptions, so a walk of them must continue")
	}

	// Without a boundary the runner's deny list answers, exactly as before.
	denied := filepath.Join(project, "private")
	st.SetReadPolicy([]string{denied}, nil, nil, project)
	ordinaryCtx := WithProjectRoot(context.Background(), project)
	if !st.ReadPathDeniedIn(ordinaryCtx, filepath.Join(denied, "a.txt")) {
		t.Fatal("a non-batch turn must fall back to the runner's deny list")
	}
	if st.ReadPathDeniedIn(ordinaryCtx, filepath.Join(project, "shared.txt")) {
		t.Fatal("a non-batch turn must not deny an undeniied path")
	}
}

// TestBatchFileToolRefusesTheHomeWithoutAsking pins the other enforcement
// layer of a batch task's boundary (plans/216 §3.1): a read the boundary denies
// is refused outright rather than offered to the approval path. Outside a batch
// turn the same file is asked about (a person can say yes); inside one there is
// nobody to ask, and the answer would be no anyway.
func TestBatchFileToolRefusesTheHomeWithoutAsking(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "project")
	workspace := filepath.Join(project, "tasks", "T", "1")
	home := filepath.Join(base, "home")
	skillRoots := filepath.Join(home, "skills")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{workspace, skillRoots, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(home, "forebrain.yaml"), "gateway:\n")
	writeFile(filepath.Join(skillRoots, "demo", "SKILL.md"), "# demo\n")
	writeFile(filepath.Join(outside, "notes.txt"), "outside notes")

	st := NewState(project)
	st.SetPrimaryWorkspaceBoundary(home, project, nil)
	var asks atomic.Int32
	st.SetActionHook(func(context.Context, string, any) (string, bool, error) {
		asks.Add(1)
		return "", false, nil
	})
	readTool, err := NewFileReadTool(st)
	if err != nil {
		t.Fatalf("NewFileReadTool: %v", err)
	}
	ctx := WithProjectRoot(context.Background(), project)
	ctx = WithTaskWorkspace(ctx, workspace)
	ctx = WithBatchBoundary(ctx, NewBatchBoundary(workspace, project, home, []string{skillRoots}))

	body, _ := json.Marshal(map[string]any{"file_path": filepath.Join(home, "forebrain.yaml")})
	if _, readErr := readTool.Handle(ctx, string(body)); readErr == nil {
		t.Fatal("the boundary's own home must not be readable")
	}
	if got := asks.Load(); got != 0 {
		t.Fatalf("a denied batch read asked for approval %d time(s); it must ask nobody", got)
	}

	for name, path := range map[string]string{
		"a skill under the home":      filepath.Join(skillRoots, "demo", "SKILL.md"),
		"a file outside the boundary": filepath.Join(outside, "notes.txt"),
	} {
		body, _ := json.Marshal(map[string]any{"file_path": path})
		if _, readErr := readTool.Handle(ctx, string(body)); readErr != nil {
			t.Fatalf("reading %s must succeed: %v", name, readErr)
		}
	}
}

func TestRedactForLogFollowsTheRedactionSwitch(t *testing.T) {
	const input = `curl -H "Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123" https://x`

	t.Setenv(RedactionDisabledEnv, "")
	if got := redactForLog(input); strings.Contains(got, "abcdefghijklmnopqrstuvwxyz0123") {
		t.Fatalf("default switch state must mask the bearer token, got %q", got)
	} else if !strings.Contains(got, RedactedMarker) {
		t.Fatalf("default switch state must leave %s in the log text, got %q", RedactedMarker, got)
	}

	t.Setenv(RedactionDisabledEnv, "1")
	if got := redactForLog(input); got != input {
		t.Fatalf("with redaction off the log text must match the input byte for byte, got %q", got)
	}
}

// TestToolLogLinesRedactCommandText keeps every slog attribute in this package
// whose value may carry command text (the command itself, its output, its
// denial reason) behind redactForLog, so a future log line cannot reintroduce
// raw secrets into gateway logs.
func TestToolLogLinesRedactCommandText(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob package files: %v", err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "slog" {
				return true
			}
			// Both spellings: the plain one leads with the message, the
			// Context one (which every function holding a context must use,
			// plan 285) leads with the context and then the message.
			firstAttr := 1
			switch sel.Sel.Name {
			case "Debug", "Info", "Warn", "Error":
			case "DebugContext", "InfoContext", "WarnContext", "ErrorContext":
				firstAttr = 2 // Args[0] is the context, Args[1] the message
			default:
				return true
			}
			if len(call.Args) < firstAttr {
				return true
			}
			args := call.Args[firstAttr:] // the rest are key/value pairs
			for i := 0; i+1 < len(args); i += 2 {
				lit, ok := args[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				key, err := strconv.Unquote(lit.Value)
				if err != nil {
					continue
				}
				if key != "command" && key != "reason" {
					continue
				}
				checked++
				val, ok := args[i+1].(*ast.CallExpr)
				if !ok {
					t.Errorf("%s: slog attribute %q carries command text without redactForLog", fset.Position(lit.Pos()), key)
					continue
				}
				fn, ok := val.Fun.(*ast.Ident)
				if !ok || fn.Name != "redactForLog" {
					t.Errorf("%s: slog attribute %q carries command text without redactForLog", fset.Position(lit.Pos()), key)
				}
			}
			return true
		})
	}
	if checked < 3 {
		t.Fatalf("expected at least 3 slog attributes carrying command text, found %d: the scan itself is broken", checked)
	}
}

func TestToolsCannotWriteOperatorUserRuleFiles(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "workspace")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	st := NewState(workspace)
	st.SetPrimaryWorkspaceBoundary(home, workspace, nil)
	target := filepath.Join(safety.OperatorRulesDir(home), "rules.json")

	// Even with policy-approved context, no file tool may write an operator rule file.
	ctx := WithPolicyApproved(context.Background(), true)
	if err := st.GuardWrite(ctx, target); err == nil {
		t.Fatal("GuardWrite must refuse operator rule files")
	}
	writeTool, err := NewFileWriteTool(st, nil)
	if err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]any{"file_path": target, "content": `{"rules":{"allow":[]}}`})
	if _, err := writeTool.Handle(ctx, string(args)); err == nil {
		t.Fatal("write_file must not overwrite operator user rules")
	}
	patch := "*** Begin Patch\n*** Add File: " + target + "\n+{}\n*** End Patch\n"
	ops, err := parseApplyPatch(patch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := applyPatchOperations(ctx, st, nil, patch, ops); err == nil {
		t.Fatal("apply_patch must not write operator user rules")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("operator rule file must never have been created by tools: err=%v", err)
	}

	// A symlink inside the writable workspace pointing at the operator rule
	// directory cannot be used to reach around the refusal either.
	rulesDir := safety.OperatorRulesDir(home)
	if err := os.MkdirAll(rulesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "rules-link")
	if err := os.Symlink(rulesDir, link); err != nil {
		t.Fatal(err)
	}
	if err := st.GuardWrite(ctx, filepath.Join(link, "rules.json")); err == nil {
		t.Fatal("GuardWrite must refuse a symlink leading into operator rule files")
	}
}

func TestRecordFileChangeAnnouncesBeforeSavepointGate(t *testing.T) {
	t.Setenv(toolWriteDirEnv, t.TempDir())
	st := NewState(t.TempDir())
	ctx := context.Background()
	if st.savepointEnabled(ctx) {
		t.Fatal("fixture precondition: context without project root must be non-savepoint")
	}
	target := filepath.Join(t.TempDir(), "created.go")
	removed := filepath.Join(t.TempDir(), "removed.go")
	start := time.Now().Add(-time.Second)
	st.recordFileChange(ctx, state.FileChange{Path: target, Origin: "file_tool"})
	st.recordFileChange(ctx, state.FileChange{Path: removed, Origin: "file_tool", Deleted: true})
	got := toolWritesBetween(start, time.Now().Add(time.Second))
	for _, path := range []string{target, removed} {
		if _, ok := got[resolveForLedger(path)]; !ok {
			t.Fatalf("tool-writes ledger missing %s: %v", path, got)
		}
	}
}
