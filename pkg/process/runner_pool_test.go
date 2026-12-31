package process

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/stretchr/testify/require"
)

func newPoolTestEnv(t *testing.T) (*Environment, *state.ProjectStore, *sql.DB) {
	t.Helper()
	t.Setenv("FOREBRAIN_POOL_TEST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	const body = "agents:\n  definitions:\n    main:\n      primary: true\n"
	if err := osWriteFile(cfgPath, body); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadDocumentForTest(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	// The model table is state, not a file section (plan 315).
	cfg.LLMModels = fixtureModelRows("http://localhost:0/v1")
	live := &cfg
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace")}).WithConfig(live)}
	if err := runner.Load(); err != nil {
		t.Fatalf("base runner load: %v", err)
	}
	sessStore := state.NewSessionStore(db, "main")
	// RawConfig is the underived config project runners derive their own
	// effective sandbox/approval from; a hand-built Environment must set it the
	// way Open does.
	env := (&Environment{Root: home, Deps: &run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace"), SessionStore: sessStore}, ConfigPath: cfgPath, Runner: runner, SQL: db}).WithRawConfig(cfg).WithDepsConfig(live)
	projects := state.NewProjectStore(db, "main")
	return env, projects, db
}

func osWriteFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}

func TestRunnerPoolDifferentProjectsGetDifferentRunners(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	projA, err := projects.Create(ctx, state.CreateProjectInput{Name: "a", Root: "/tmp/pool-a", ProjectKey: "-tmp-pool-a"})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := projects.Create(ctx, state.CreateProjectInput{Name: "b", Root: "/tmp/pool-b", ProjectKey: "-tmp-pool-b"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-a", "sess-b")
	if err := projects.BindSession(ctx, "sess-a", projA.ID); err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "sess-b", projB.ID); err != nil {
		t.Fatal(err)
	}
	runnerA := pool.RunnerForSession(ctx, "sess-a")
	runnerB := pool.RunnerForSession(ctx, "sess-b")
	if runnerA == nil || runnerB == nil {
		t.Fatalf("runners missing")
	}
	if runnerA == runnerB {
		t.Fatalf("two projects must get different runners")
	}
	if runnerA == env.Runner || runnerB == env.Runner {
		t.Fatalf("project sessions must not run on the base runner")
	}
	if runnerA.ProjectRoot != "/tmp/pool-a" || runnerB.ProjectRoot != "/tmp/pool-b" {
		t.Fatalf("project roots not applied: %q %q", runnerA.ProjectRoot, runnerB.ProjectRoot)
	}
	// Same session resolves to the same runner repeatedly.
	if again := pool.RunnerForSession(ctx, "sess-a"); again != runnerA {
		t.Fatalf("session must keep its runner")
	}
	// A session with no project runs on the base runner, unchanged behavior.
	if got := pool.RunnerForSession(ctx, "sess-plain"); got != env.Runner {
		t.Fatalf("no-project session must use the base runner")
	}
}

// TestRunnerPoolEntryRunsSubagents pins that a project runner is wired the way
// the base runner is: it must carry this environment as its in-process subagent
// executor and a file-reference resolver. Plan 027 built the pool entry by hand
// and dropped both, so a gateway session bound to a project could not start a
// subagent (subagent_run refused every subtype with "subagent requires an
// in-process executor") and could not resolve file references. This test fails
// if wireRunner is ever skipped in buildEntryLocked again.
func TestRunnerPoolEntryRunsSubagents(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "sub", Root: "/tmp/pool-subagents", ProjectKey: "-tmp-pool-subagents"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-sub")
	if err := projects.BindSession(ctx, "sess-sub", proj.ID); err != nil {
		t.Fatal(err)
	}
	runner := pool.RunnerForSession(ctx, "sess-sub")
	if runner == nil {
		t.Fatal("project runner missing")
	}
	if runner.SubagentExecutor == nil {
		t.Fatal("project runner must carry the environment as its subagent executor")
	}
	if runner.FileResolver == nil {
		t.Fatal("project runner must carry a file-reference resolver")
	}
}

// TestRunnerPoolRunnersPublishToTheSurface pins that a project runner speaks
// to the same surface as the environment's own. Without the sink a session
// bound to a project never showed its subagents' streams or its compactions.
func TestRunnerPoolRunnersPublishToTheSurface(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	var got []string
	env.Runner.Events = event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
		got = append(got, evt.Type)
		return nil
	})
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "a", Root: "/tmp/pool-events", ProjectKey: "-tmp-pool-events"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-a")
	if err := projects.BindSession(ctx, "sess-a", proj.ID); err != nil {
		t.Fatal(err)
	}
	pooled := pool.RunnerForSession(ctx, "sess-a")
	if pooled == env.Runner || pooled.Events == nil {
		t.Fatal("the project runner has no surface to publish to")
	}
	if err := pooled.Events.Publish(ctx, event.NewRunEvent("", "", "sess-a", event.RunEventContextCompacting, event.ContextCompactingPayload{}, time.Now())); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != event.RunEventContextCompacting {
		t.Fatalf("surface saw %v", got)
	}
}

// TestRunnerPoolKeepsBoundEntriesAndClosesEvictedOnes pins both halves of the
// eviction contract.
//
// A session bound to an entry must keep it even when the pool is over its soft
// bound: re-resolving would build a fresh Runner, restart its MCP servers, and
// hand that session a different tool table — and with it a different prompt
// prefix — in the middle of a conversation. The entry that is evictable is the
// one nothing is bound to any more, and evicting it must close its Runner,
// because an evicted Runner's servers must not keep running as orphans.
func TestRunnerPoolKeepsBoundEntriesAndClosesEvictedOnes(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 1)
	defer pool.Close()

	newProject := func(name string) state.Project {
		t.Helper()
		root := "/tmp/pool-evict-" + name
		p, err := projects.Create(ctx, state.CreateProjectInput{Name: root, Root: root, ProjectKey: "-tmp-pool-evict"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	resolve := func(sid string, p state.Project) *run.Runner {
		t.Helper()
		ensurePoolSessions(t, env, sid)
		if err := projects.BindSession(ctx, sid, p.ID); err != nil {
			t.Fatal(err)
		}
		return pool.RunnerForSession(ctx, sid)
	}

	var runners []*run.Runner
	var sessions []string
	for i, name := range []string{"a", "b", "c"} {
		sid := "sess-evict-" + name
		sessions = append(sessions, sid)
		r := resolve(sid, newProject(name))
		if i > 0 && r == runners[i-1] {
			t.Fatalf("session %s reused the previous project's runner", sid)
		}
		runners = append(runners, r)
	}
	pool.mu.Lock()
	live := len(pool.entries)
	pool.mu.Unlock()
	if live != 3 {
		t.Fatalf("every entry is bound to a session, so none may be evicted: live=%d", live)
	}

	// Unbinding the oldest session makes its entry evictable; creating one more
	// entry is what runs the eviction.
	if err := pool.BindSession(ctx, sessions[0], ""); err != nil {
		t.Fatal(err)
	}
	resolve("sess-evict-d", newProject("d"))
	pool.mu.Lock()
	live = len(pool.entries)
	pool.mu.Unlock()
	if live != 3 {
		t.Fatalf("eviction must drop exactly the unbound entry: live=%d", live)
	}
	if runners[0].MCPRegistry() != nil {
		t.Fatal("evicting an entry must close its runner; its MCP registry is still live")
	}
	for _, r := range runners[1:] {
		if r.MCPRegistry() == nil {
			t.Fatal("a runner a session is still bound to must not be closed")
		}
	}
}

func TestRunnerPoolNoProjectSessionMatchesBase(t *testing.T) {
	ctx := context.Background()
	env, _, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	if got := pool.RunnerForSession(ctx, "unknown-session"); got != env.Runner {
		t.Fatalf("unknown session must fall back to the base runner")
	}
	if got := pool.RunnerForSession(ctx, ""); got != env.Runner {
		t.Fatalf("empty session id must fall back to the base runner")
	}
}

// TestBoundRunnerForSessionDoesNotCreateEntry pins the read side of the model
// fix: answering "which runner will this conversation's next turn use" must
// never build one. A read that created an entry would start a whole project
// runner — MCP children included — from a footer repaint.
func TestBoundRunnerForSessionDoesNotCreateEntry(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	// No project row: the turn runs on the base runner, exactly as
	// RunnerForTurn answers for it.
	ensurePoolSessions(t, env, "sess-plain", "sess-bound")
	if got, ok := pool.BoundRunnerForSession(ctx, "sess-plain"); !ok || got != env.Runner {
		t.Fatalf("project-less session = %v/%v, want the base runner", got, ok)
	}

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "bound", Root: "/tmp/pool-bound", ProjectKey: "-tmp-pool-bound"})
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "sess-bound", proj.ID); err != nil {
		t.Fatal(err)
	}
	// The first turn has not run yet: there is no entry to name, and the read
	// must not make one.
	before := len(pool.entries)
	if got, ok := pool.BoundRunnerForSession(ctx, "sess-bound"); ok || got != nil {
		t.Fatalf("unbuilt project runner = %v/%v, want no answer", got, ok)
	}
	if len(pool.entries) != before {
		t.Fatalf("the read created an entry: %d → %d", before, len(pool.entries))
	}
	if _, ok := pool.sessions["sess-bound"]; ok {
		t.Fatal("the read bound the session to an entry")
	}

	// Once the turn has built it, the read names that very runner.
	built := pool.RunnerForSession(ctx, "sess-bound")
	require.NotNil(t, built)
	require.NotSame(t, env.Runner, built)
	got, ok := pool.BoundRunnerForSession(ctx, "sess-bound")
	require.True(t, ok)
	require.Same(t, built, got)
}

func TestRunnerPoolProjectEditFreezesExistingSessions(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "edit", Root: "/tmp/pool-edit", ProjectKey: "-tmp-pool-edit", Instructions: "first"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-edit", "sess-edit-2")
	if err := projects.BindSession(ctx, "sess-edit", proj.ID); err != nil {
		t.Fatal(err)
	}
	bound := pool.RunnerForSession(ctx, "sess-edit")
	if bound == nil || bound == env.Runner {
		t.Fatalf("project runner not built")
	}
	if got := bound.ProjectInstructionsFor("sess-edit"); got != "first" {
		t.Fatalf("instructions snapshot: %q", got)
	}
	// Edit the project. New sessions get the new instructions; the bound
	// session keeps its frozen snapshot.
	newInstructions := "second"
	if _, err := projects.Update(ctx, proj.ID, state.UpdateProjectInput{Instructions: &newInstructions}); err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "sess-edit-2", proj.ID); err != nil {
		t.Fatal(err)
	}
	fresh := pool.RunnerForSession(ctx, "sess-edit-2")
	if fresh == nil || fresh == env.Runner {
		t.Fatalf("second project runner not built")
	}
	if got := fresh.ProjectInstructionsFor("sess-edit-2"); got != "second" {
		t.Fatalf("new session should see updated instructions: %q", got)
	}
	if got := bound.ProjectInstructionsFor("sess-edit"); got != "first" {
		t.Fatalf("bound session's instructions moved mid-session: %q", got)
	}
	if got := pool.RunnerForSession(ctx, "sess-edit"); got != bound {
		t.Fatalf("bound session must keep its entry after the edit")
	}
}

// TestRunnerPoolKeysEntriesBySessionType pins the generation rule for project
// types: a session's entry is chosen by the type it froze at birth, so a type
// edit builds a new entry for new sessions while the bound session keeps its
// runner, and a fresh pool (a restart, whose in-memory bindings are gone)
// still resolves the old session by its birth type.
func TestRunnerPoolKeysEntriesBySessionType(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "typed", Root: "/tmp/pool-type", ProjectKey: "-tmp-pool-type", ProjectType: state.ProjectTypeOffice})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.deps().SessionStore.EnsureAt(ctx, "sess-type-a", "sess-type-a", state.SessionBirth{ProjectID: proj.ID}); err != nil {
		t.Fatal(err)
	}
	bound := pool.RunnerForSession(ctx, "sess-type-a")
	if bound == nil || bound == env.Runner {
		t.Fatalf("project runner not built")
	}
	if got := bound.ProjectType(); got != state.ProjectTypeOffice {
		t.Fatalf("session A's runner must be office, got %q", got)
	}

	// Change the project's type. A session born now is coding and resolves to
	// a different runner; A keeps the office one.
	coding := state.ProjectTypeCoding
	if _, err := projects.Update(ctx, proj.ID, state.UpdateProjectInput{ProjectType: &coding}); err != nil {
		t.Fatal(err)
	}
	if err := env.deps().SessionStore.EnsureAt(ctx, "sess-type-b", "sess-type-b", state.SessionBirth{ProjectID: proj.ID}); err != nil {
		t.Fatal(err)
	}
	fresh := pool.RunnerForSession(ctx, "sess-type-b")
	if fresh == nil || fresh == env.Runner {
		t.Fatalf("second project runner not built")
	}
	if fresh == bound {
		t.Fatalf("a type edit must build a new entry for new sessions")
	}
	if got := fresh.ProjectType(); got != state.ProjectTypeCoding {
		t.Fatalf("session B's runner must be coding, got %q", got)
	}
	if got := pool.RunnerForSession(ctx, "sess-type-a"); got != bound {
		t.Fatalf("session A must keep its office entry after the edit")
	}

	// A restart drops the in-memory bindings; the reborn pool must still read
	// A's frozen type from the session row, not the project's current one.
	pool.Close()
	restarted := NewRunnerPool(env, 4)
	defer restarted.Close()
	after := restarted.RunnerForSession(ctx, "sess-type-a")
	if after == nil || after == env.Runner {
		t.Fatalf("project runner not rebuilt after restart")
	}
	if got := after.ProjectType(); got != state.ProjectTypeOffice {
		t.Fatalf("after a restart session A must still resolve by its birth type office, got %q", got)
	}
}

// TestRunnerPoolBindsANewSessionToItsProjectsType pins the first turn of a new
// conversation. A surface binds the conversation before anything is said, so
// the session row does not exist yet and nothing is frozen: the binding must be
// built with the project's current type, which is exactly the type the row will
// freeze when the first turn creates it.
func TestRunnerPoolBindsANewSessionToItsProjectsType(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	office, err := projects.Create(ctx, state.CreateProjectInput{Name: "office", Root: "/tmp/pool-new-office", ProjectKey: "-tmp-pool-new-office", ProjectType: state.ProjectTypeOffice})
	if err != nil {
		t.Fatal(err)
	}
	coding, err := projects.Create(ctx, state.CreateProjectInput{Name: "coding", Root: "/tmp/pool-new-coding", ProjectKey: "-tmp-pool-new-coding", ProjectType: state.ProjectTypeCoding})
	if err != nil {
		t.Fatal(err)
	}

	// The conversation exists as an id only: its row arrives with the turn.
	// BindSession is the call a surface makes before the first turn, and the
	// binding it records is what BoundRunnerForSession reports back.
	if err := pool.BindSession(ctx, "sess-new-office", office.ID); err != nil {
		t.Fatal(err)
	}
	bound, ok := pool.BoundRunnerForSession(ctx, "sess-new-office")
	if !ok || bound == nil || bound == env.Runner {
		t.Fatalf("the new conversation has no project runner after binding")
	}
	if got := bound.ProjectType(); got != state.ProjectTypeOffice {
		t.Fatalf("a new conversation in an office project must bind office, got %q", got)
	}
	// The row then freezes office, and the binding it was made with stands.
	if err := env.deps().SessionStore.EnsureAt(ctx, "sess-new-office", "sess-new-office", state.SessionBirth{ProjectID: office.ID}); err != nil {
		t.Fatal(err)
	}
	after, ok := pool.BoundRunnerForSession(ctx, "sess-new-office")
	if !ok || after != bound {
		t.Fatalf("the birth of the row must not restart the binding")
	}
	if got := pool.RunnerForSession(ctx, "sess-new-office"); got != bound {
		t.Fatalf("the first turn must run on the runner the binding built")
	}
	if got := after.ProjectType(); got != state.ProjectTypeOffice {
		t.Fatalf("the new conversation must stay office after its row is born, got %q", got)
	}

	if err := pool.BindSession(ctx, "sess-new-coding", coding.ID); err != nil {
		t.Fatal(err)
	}
	fresh, ok := pool.BoundRunnerForSession(ctx, "sess-new-coding")
	if !ok || fresh == nil || fresh == env.Runner {
		t.Fatalf("the new coding conversation has no project runner after binding")
	}
	if got := fresh.ProjectType(); got != state.ProjectTypeCoding {
		t.Fatalf("a new conversation in a coding project must bind coding, got %q", got)
	}
	if err := env.deps().SessionStore.EnsureAt(ctx, "sess-new-coding", "sess-new-coding", state.SessionBirth{ProjectID: coding.ID}); err != nil {
		t.Fatal(err)
	}
	if got := pool.RunnerForSession(ctx, "sess-new-coding"); got != fresh {
		t.Fatalf("the birth of a coding row must not restart the binding")
	}

	// The freeze still wins over the project's current type: editing the
	// office project to coding leaves the conversation it already holds office.
	toCoding := state.ProjectTypeCoding
	if _, err := projects.Update(ctx, office.ID, state.UpdateProjectInput{ProjectType: &toCoding}); err != nil {
		t.Fatal(err)
	}
	restarted := NewRunnerPool(env, 4)
	defer restarted.Close()
	reborn := restarted.RunnerForSession(ctx, "sess-new-office")
	if reborn == nil || reborn == env.Runner {
		t.Fatalf("project runner not rebuilt after restart")
	}
	if got := reborn.ProjectType(); got != state.ProjectTypeOffice {
		t.Fatalf("the born conversation must keep office after the project became coding, got %q", got)
	}
}

func TestRunnerPoolMemoryScopeReachesRunner(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "scoped", Root: "/tmp/pool-scope", ProjectKey: "-tmp-pool-scope", MemoryScope: state.ProjectMemoryProjectOnly})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-scope")
	if err := projects.BindSession(ctx, "sess-scope", proj.ID); err != nil {
		t.Fatal(err)
	}
	r := pool.RunnerForSession(ctx, "sess-scope")
	if !r.ProjectMemoryOnly() {
		t.Fatalf("project_only memory scope did not reach the runner")
	}
}

func TestRunnerPoolRebindAgentClearsEntries(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	proj, _ := projects.Create(ctx, state.CreateProjectInput{Name: "x", Root: "/tmp/pool-rebind", ProjectKey: "-tmp-pool-rebind"})
	ensurePoolSessions(t, env, "sess-rebind")
	if err := projects.BindSession(ctx, "sess-rebind", proj.ID); err != nil {
		t.Fatal(err)
	}
	rMain := pool.RunnerForSession(ctx, "sess-rebind")
	if rMain == env.Runner {
		t.Fatalf("project runner expected")
	}
	// Scoped invalidation: RebindAgent("other") only invalidates "other".
	pool.RebindAgent("other")
	pool.mu.Lock()
	live := len(pool.entries)
	stillThere := false
	for _, e := range pool.entries {
		if e != nil && e.agentID == "main" {
			stillThere = true
		}
	}
	poolsessions := pool.sessions["sess-rebind"] != ""
	pool.mu.Unlock()
	if live != 1 || !stillThere || !poolsessions {
		t.Fatalf("other tenant rebind touched main entries: live=%d stillThere=%v", live, stillThere)
	}
	// Invalidating main's own generation detaches the binding from future
	// resolution. Because sess-rebind is bound (not in a turn right now it is
	// still protected by binding), the old runner is marked stale and NOT closed.
	pool.RebindAgent("main")
	pool.mu.Lock()
	oldStillIndexed := false
	for _, e := range pool.entries {
		if e != nil && e.agentID == "main" {
			oldStillIndexed = true
		}
	}
	staleCount := len(pool.stale)
	staleFlag := len(pool.stale) == 1 && pool.stale[0].stale
	pool.mu.Unlock()
	if oldStillIndexed || staleCount != 1 || !staleFlag {
		t.Fatalf("expected main's bound entry detached as stale (1), got indexed=%v stale=%d flag=%v", oldStillIndexed, staleCount, staleFlag)
	}
	if err := rMain.Load(); run.IsRunnerClosed(err) {
		t.Fatalf("scoped RebindAgent closed a bound/in-flight runner: %v", err)
	}
}

func TestRunnerPoolProjectMCPServesProjectServers(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	// The project store canonicalizes a root before it reaches the runner
	// (abs + EvalSymlinks), so the test passes it the same canonical shape:
	// on Windows t.TempDir's 8.3 short form would otherwise differ from the
	// long form the runner sees, and a hardcoded /tmp path means nothing
	// here.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "mcpproj", Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-mcp")
	if err := projects.BindSession(ctx, "sess-mcp", proj.ID); err != nil {
		t.Fatal(err)
	}
	r := pool.RunnerForSession(ctx, "sess-mcp")
	if r.MCPProject != root {
		t.Fatalf("project runner MCPProject=%q, want %q", r.MCPProject, root)
	}
	if r.LaunchProject.Project.Root == "" {
		t.Fatalf("launch context not captured")
	}
	if !strings.Contains(poolKey("main", proj), "main") {
		t.Fatalf("pool key must include the agent")
	}
	// The untrusted project contributes no project entries to the list.
	for _, srv := range r.MCPServers {
		if mcp.IsProjectScope(srv) {
			t.Fatalf("unconfirmed project server should not be in the list: %+v", srv)
		}
	}
}

func ensurePoolSessions(t *testing.T, env *Environment, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if err := env.deps().SessionStore.Ensure(context.Background(), id, id); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSweepReleasesIdleEntriesAndKeepsThemBound pins what the idle sweeper is
// allowed to take: the connections of an entry nobody has resolved through
// lately, and nothing else. The entry, its runner and its binding all stay —
// a session that comes back must resolve to the very Runner it froze with.
//
// The release call is substituted with a recorder because what is being pinned
// here is the sweeper's selection and its restraint; the release itself — that
// it reclaims a child and grows the connection back — is pinned against real
// processes in pkg/run and pkg/mcp.
func TestSweepReleasesIdleEntriesAndKeepsThemBound(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "idle", Root: "/tmp/pool-idle", ProjectKey: "-tmp-pool-idle"})
	if err != nil {
		t.Fatal(err)
	}
	// The gateway binds both halves before the first turn resolves: the store
	// owns session→project, the pool owns session→entry. A session with only
	// the second resolves to the base runner, which is not what this test is
	// about.
	ensurePoolSessions(t, env, "s-idle")
	if err := projects.BindSession(ctx, "s-idle", proj.ID); err != nil {
		t.Fatal(err)
	}
	if err := pool.BindSession(ctx, "s-idle", proj.ID); err != nil {
		t.Fatal(err)
	}
	runner := pool.RunnerForSession(ctx, "s-idle")
	if runner == nil {
		t.Fatal("binding did not resolve a runner")
	}

	var released []*run.Runner
	pool.sweepMu.Lock()
	pool.releaseIdleMCP = func(r *run.Runner) bool {
		released = append(released, r)
		return true
	}
	pool.sweepMu.Unlock()

	// Fresh entries are left alone: an active conversation resolves on every
	// turn, so a lastUsed within the threshold means somebody is using it.
	pool.sweepIdleEntries(time.Now())
	if len(released) != 0 {
		t.Fatalf("a fresh entry was released: %d calls", len(released))
	}

	// Past the threshold the release happens — through the runner the entry
	// holds, which is where the real release checks its own quiet period.
	old := time.Now().Add(-2 * runnerPoolIdleRelease)
	pool.mu.Lock()
	for _, entry := range pool.entries {
		entry.lastUsed = old
	}
	pool.mu.Unlock()
	pool.sweepIdleEntries(time.Now())
	if len(released) != 1 || released[0] != runner {
		t.Fatalf("the idle entry was not released through its own runner: %d calls", len(released))
	}

	// And nothing was taken: same runner, same binding, same entry count.
	if got := pool.RunnerForSession(ctx, "s-idle"); got != runner {
		t.Fatal("the idle entry's runner changed after a release — the freeze was broken")
	}
	pool.mu.Lock()
	entries := len(pool.entries)
	pool.mu.Unlock()
	if entries != 1 {
		t.Fatalf("the sweeper evicted an entry: %d remain", entries)
	}
}

// TestPoolSweepStopsWithThePool pins the sweeper's lifecycle: Close ends it,
// and a pool that is reused after a teardown (RebindAgent) runs exactly one
// sweeper again. A goroutine per abandoned pool is the leak this exists to
// prevent, one sweeper per live pool is the fix.
func TestPoolSweepStopsWithThePool(t *testing.T) {
	env, _, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 1)

	pool.sweepMu.Lock()
	first := pool.sweepStop
	pool.sweepMu.Unlock()
	if first == nil {
		t.Fatal("NewRunnerPool must start the sweeper")
	}

	// Scoped RebindAgent no longer tears the pool down: one sweeper keeps
	// running (never stopped and restarted, never duplicated).
	pool.RebindAgent("other")
	pool.sweepMu.Lock()
	second := pool.sweepStop
	pool.sweepMu.Unlock()
	if second == nil || second != first {
		t.Fatal("scoped RebindAgent must keep the pool's single live sweeper")
	}
	select {
	case <-first:
		t.Fatal("sweeper exited during scoped RebindAgent")
	default:
	}

	pool.Close()
	pool.sweepMu.Lock()
	afterClose := pool.sweepStop
	pool.sweepMu.Unlock()
	if afterClose != nil {
		t.Fatal("Close must stop the sweeper")
	}
	select {
	case <-first:
	case <-time.After(time.Second):
		t.Fatal("sweeper did not exit on pool Close")
	}
	// Stopping twice must not panic on a double channel close.
	pool.stopSweep()
	pool.stopSweep()
}

// TestEvictStaleEntriesOnlyWhenEverySessionIsQuiet pins the eviction rule this
// whole design turns on: liveness, not recency of the entry.
//
// An entry is evictable when every session bound to it has been quiet past the
// threshold — and only then, because that is the point at which the frozen tool
// table the entry protects has no live provider cache to match any more. One
// conversation that talked within the threshold pins its runner however stale
// the entry itself looks, which is the opposite of an LRU: the busy entry of an
// unpopular project survives a full pool.
func TestEvictStaleEntriesOnlyWhenEverySessionIsQuiet(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	store := env.deps().SessionStore

	projPin, err := projects.Create(ctx, state.CreateProjectInput{Name: "pin", Root: "/tmp/ev-pin", ProjectKey: "-tmp-ev-pin"})
	if err != nil {
		t.Fatal(err)
	}
	projGone, err := projects.Create(ctx, state.CreateProjectInput{Name: "gone", Root: "/tmp/ev-gone", ProjectKey: "-tmp-ev-gone"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "s-pin", "s-quiet-a", "s-quiet-b", "s-gone")
	for _, pair := range []struct {
		sid string
		pid string
	}{{"s-pin", projPin.ID}, {"s-quiet-a", projPin.ID}, {"s-quiet-b", projGone.ID}, {"s-gone", projGone.ID}} {
		if err := projects.BindSession(ctx, pair.sid, pair.pid); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Append(ctx, "s-pin", "user", "talked within the window"); err != nil {
		t.Fatal(err)
	}
	pinned := pool.RunnerForSession(ctx, "s-pin")
	quietA := pool.RunnerForSession(ctx, "s-quiet-a")
	if pinned == nil || quietA == nil {
		t.Fatal("bindings did not resolve runners")
	}
	// s-gone's conversation is deleted before the sweep: a deleted session has
	// no liveness to contribute and must not hold its entry open.
	if err := evictTestDeleteSession(t, env, "s-gone"); err != nil {
		t.Fatal(err)
	}

	old := time.Now().Add(-2 * runnerPoolSessionEviction)
	pool.mu.Lock()
	for _, entry := range pool.entries {
		entry.lastUsed = old
	}
	pool.mu.Unlock()
	pool.evictStaleEntries(ctx, time.Now())

	pool.mu.Lock()
	entries := len(pool.entries)
	pool.mu.Unlock()
	// The pinned project keeps its entry (s-quiet-a is quiet but s-pin talked);
	// the gone project's every session is quiet or deleted, so it goes.
	if entries != 1 {
		t.Fatalf("%d entries survive, want the pinned project's one", entries)
	}
	if got := pool.RunnerForSession(ctx, "s-pin"); got != pinned {
		t.Fatal("the live session's runner was evicted from under it")
	}
	if got := pool.RunnerForSession(ctx, "s-quiet-b"); got == quietA || got == nil {
		t.Fatal("the stale session must re-resolve to a fresh runner, not the evicted one")
	}
}

// TestEvictStaleEntriesRefusesRecentEntries pins the guard that keeps a
// just-resolved entry alive even when its sessions have no rows yet: a session
// that bound to a project but has not spoken has no updated_at to vouch for it,
// and the entry's own lastUsed is what stands in until it does.
func TestEvictStaleEntriesRefusesRecentEntries(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "fresh", Root: "/tmp/ev-fresh", ProjectKey: "-tmp-ev-fresh"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "s-new")
	if err := projects.BindSession(ctx, "s-new", proj.ID); err != nil {
		t.Fatal(err)
	}
	if pool.RunnerForSession(ctx, "s-new") == nil {
		t.Fatal("binding did not resolve a runner")
	}
	// No session activity, no stale lastUsed: eviction must refuse.
	pool.evictStaleEntries(ctx, time.Now())
	pool.mu.Lock()
	entries := len(pool.entries)
	pool.mu.Unlock()
	if entries != 1 {
		t.Fatalf("%d entries after an eviction of a fresh entry, want 1", entries)
	}
}

// evictTestDeleteSession removes a conversation row the way the store's own
// delete path would, so a test can make a session's liveness unanswerable.
func evictTestDeleteSession(t *testing.T, env *Environment, sessionID string) error {
	t.Helper()
	_, err := env.SQL.ExecContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(env.SQL), `DELETE FROM fb_sessions WHERE id=? AND agent_id=?`), sessionID, env.deps().AgentName)
	return err
}

// TestEntryEvictableLockedIsTheRuleItself pins each leg of the eviction
// decision in isolation, including the one a flow test cannot reach
// deterministically: a resolution that arrived between the candidate pass and
// the removal must un-candidate the entry, because the activity map read in
// between does not know a session merely resolved — only the store knows when
// a conversation talked.
func TestEntryEvictableLockedIsTheRuleItself(t *testing.T) {
	env, _, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 1)
	defer pool.Close()
	stale := time.Now().Add(-2 * runnerPoolSessionEviction)
	fresh := time.Now()
	entry := &poolEntry{key: "k", runner: env.Runner, lastUsed: stale}
	oldActivity := map[string]int64{"s": stale.Add(-time.Hour).Unix()}
	freshActivity := map[string]int64{"s": time.Now().Unix()}

	if !entryEvictableLocked(entry, []string{"s"}, oldActivity, time.Now()) {
		t.Fatal("a quiet entry with only quiet sessions is evictable")
	}
	if entryEvictableLocked(entry, []string{"s"}, freshActivity, time.Now()) {
		t.Fatal("a session that talked within the threshold pins its entry")
	}
	// The mid-race save: lastUsed moved after the candidate pass.
	recentlyUsed := &poolEntry{key: entry.key, runner: entry.runner, lastUsed: fresh}
	if entryEvictableLocked(recentlyUsed, []string{"s"}, oldActivity, time.Now()) {
		t.Fatal("an entry resolved through during the activity read must be spared")
	}
	// A binding with no conversation row cannot hold a runner open forever;
	// the entry's own lastUsed is what covered it until now.
	if !entryEvictableLocked(entry, []string{"never-created"}, oldActivity, time.Now()) {
		t.Fatal("a rowless binding must not veto eviction of a stale entry")
	}
	// The busy-runner leg of the rule is the probe itself (MCPStartup.IdleFor),
	// which pkg/run pins against a real foreground turn; here the runner is
	// untouched and reads idle, which is the leg this test exercises above.
}

// TestSweepToolStateCleansBaseAndPooledRunners pins the third leg of the sweep:
// the per-session state a runner accumulates is collected when the conversation
// it belonged to has gone quiet, on the base runner as well as on pooled ones.
//
// The base runner carries every project-less session — the pool never sees
// those conversations, so cleaning only entries would leak exactly the ones
// the gateway serves the most of.
func TestSweepToolStateCleansBaseAndPooledRunners(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	store := env.deps().SessionStore

	// A quiet session on the base runner and an active one beside it.
	ensurePoolSessions(t, env, "base-quiet", "base-live")
	if _, err := store.Append(ctx, "base-live", "user", "still talking"); err != nil {
		t.Fatal(err)
	}
	// A pooled entry with its own quiet session.
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "state", Root: "/tmp/st-proj", ProjectKey: "-tmp-st-proj"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "pool-quiet")
	if err := projects.BindSession(ctx, "pool-quiet", proj.ID); err != nil {
		t.Fatal(err)
	}
	pooled := pool.RunnerForSession(ctx, "pool-quiet")
	if pooled == nil {
		t.Fatal("binding did not resolve a runner")
	}

	// Both runners' states know about their sessions (and the base runner also
	// knows the live one), with data the sweep should take or keep.
	baseState, poolState := env.Runner.Tools(), pooled.Tools()
	if baseState == nil || poolState == nil {
		t.Fatal("a loaded runner has no tool state")
	}
	// Append and session creation stamp now; age both quiet rows past the
	// threshold only after every binding has resolved, so nothing re-stamps
	// them.
	if _, err := env.SQL.ExecContext(ctx,
		dbx.Rebind(dbx.DialectOf(env.SQL), `UPDATE fb_sessions SET updated_at=? WHERE id IN (?,?)`),
		time.Now().Add(-2*runnerPoolSessionEviction).Unix(), "base-quiet", "pool-quiet"); err != nil {
		t.Fatal(err)
	}
	baseState.RecordToolResultSpill(tool.ToolResultSpill{SessionID: "base-quiet", RunID: "r-bq", Path: "/tmp/bq"})
	baseState.RecordToolResultSpill(tool.ToolResultSpill{SessionID: "base-live", RunID: "r-bl", Path: "/tmp/bl"})
	poolState.RecordToolResultSpill(tool.ToolResultSpill{SessionID: "pool-quiet", RunID: "r-pq", Path: "/tmp/pq"})

	pool.sweepToolState(ctx, time.Now())

	if ids := baseState.SessionIDs(); len(ids) != 1 || ids[0] != "base-live" {
		t.Fatalf("base runner sessions after sweep = %v, want only the live one", ids)
	}
	if ids := poolState.SessionIDs(); len(ids) != 0 {
		t.Fatalf("pooled runner sessions after sweep = %v, want none", ids)
	}
	if spills := baseState.ToolResultSpills("base-live", ""); len(spills) == 0 {
		t.Fatal("the live session's data was collected with the quiet ones")
	}
}

// reorderedPoolConfig writes a config whose model row is rotated onto a new
// credential and base URL, then loads it: the pointer a reload would
// propagate.
func reorderedPoolConfig(t *testing.T, cfgPath string) *appcfg.Root {
	t.Helper()
	body := "agents:\n  definitions:\n    main:\n      primary: true\n"
	if err := osWriteFile(cfgPath, body); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadDocumentForTest(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	rotated := fixtureModelRows("http://rotated.test/v1")
	rotated[0].APIKey = "rotated-key"
	cfg.LLMModels = rotated
	return &cfg
}

func boundPoolEntry(t *testing.T, env *Environment, projects *state.ProjectStore, session, name, root string) *run.Runner {
	t.Helper()
	ctx := context.Background()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: name, Root: root, ProjectKey: strings.ReplaceAll(root, "/", "-")})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, session)
	if err := projects.BindSession(ctx, session, proj.ID); err != nil {
		t.Fatal(err)
	}
	r := env.pool.RunnerForSession(ctx, session)
	if r == nil || r == env.Runner {
		t.Fatalf("session %s did not resolve to a pooled runner", session)
	}
	return r
}

// TestRunnerPoolPropagateConfigReachesEveryEntry pins the propagation
// contract: one reload offers every live entry the same config through its
// own LoadConfig transaction, so a pooled runner's provider details refresh
// while its published selection survives.
func TestRunnerPoolPropagateConfigReachesEveryEntry(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	env.poolOnce.Do(func() { env.pool = NewRunnerPool(env, 4) })
	defer env.pool.Close()
	pooled := boundPoolEntry(t, env, projects, "sess-a", "prop-a", "/tmp/pool-prop-a")
	pinnedBefore := run.PrimaryModelSelection(pooled)
	require.True(t, pinnedBefore.Set)

	next := reorderedPoolConfig(t, env.ConfigPath)
	before := pooled.Config()
	require.NoError(t, env.pool.PropagateConfig(ctx, *next))

	// The pool derives each entry's effective config from the raw config and
	// that entry's own launch context, so the pointer an entry adopts is a
	// fresh derivation, not the base runner's config it was handed.
	if pooled.Config() == before || pooled.Config() == next {
		t.Fatalf("pooled runner did not adopt a freshly derived config")
	}
	pinned := run.PrimaryModelSelection(pooled)
	require.True(t, pinned.Set)
	require.Equal(t, pinnedBefore.Model, pinned.Model, "an ordinary reload must keep the published selection")
	if got := run.PrimaryEndpoint(pooled); got != "http://rotated.test/v1" {
		t.Fatalf("provider details did not refresh: %q", got)
	}
	// The session keeps resolving to the same entry, which now runs the new
	// config: the freeze protects identity, not staleness.
	if again := env.pool.RunnerForSession(ctx, "sess-a"); again != pooled {
		t.Fatalf("propagation must not rebind the session")
	}
}

// TestRunnerPoolPropagateConfigKeepsEntryServingWhenPinRemoved pins the
// ordinary-reload rule across the pool: a config that drops an entry's pinned
// pair still propagates (LoadConfig succeeds — the runner keeps serving the
// published model, no switch, no error), the config pointer moves to the new
// config, and the served selection is exactly the one that was in force.
func TestRunnerPoolPropagateConfigKeepsEntryServingWhenPinRemoved(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	env.poolOnce.Do(func() { env.pool = NewRunnerPool(env, 4) })
	defer env.pool.Close()
	pooled := boundPoolEntry(t, env, projects, "sess-a", "prop-fail", "/tmp/pool-prop-fail")
	before := pooled.Config()
	pinnedBefore := run.PrimaryModelSelection(pooled)

	// The pinned pair is gone from this config; another entry remains.
	withoutPin := &appcfg.Root{LLMModels: modelRowsFromEntriesForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-other", APIKey: "${FOREBRAIN_POOL_TEST_KEY}", BaseURL: "http://localhost:0/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	err := env.pool.PropagateConfig(ctx, *withoutPin)
	require.NoError(t, err, "a reload whose pin disappeared must not fail")
	if pooled.Config() == before {
		t.Fatal("the entry did not adopt the new config pointer")
	}
	pinned := run.PrimaryModelSelection(pooled)
	require.True(t, pinned.Set)
	require.Equal(t, pinnedBefore.Model, pinned.Model, "the runner keeps serving the model that was in force")
}

// TestRunnerPoolPropagateConfigSkipsClosedRunners pins the teardown rule: a
// runner evicted concurrently with the propagation reports the closed
// sentinel, which is classified as "gone", not as a propagation failure.
func TestRunnerPoolPropagateConfigSkipsClosedRunners(t *testing.T) {
	closed := &run.Runner{Deps: &run.Deps{Home: t.TempDir()}}
	if cerr := closed.Close(); cerr != nil {
		t.Fatalf("Close: %v", cerr)
	}
	err := closed.LoadConfig(&appcfg.Root{})
	if !run.IsRunnerClosed(err) {
		t.Fatalf("closed runner load = %v, want the closed sentinel", err)
	}
	if run.IsRunnerClosed(nil) {
		t.Fatal("nil must not classify as closed")
	}

	env, _, _ := newPoolTestEnv(t)
	env.poolOnce.Do(func() { env.pool = NewRunnerPool(env, 4) })
	env.pool.Close()
	// The pool is empty after Close: propagating is a no-op, not an error.
	if err := env.pool.PropagateConfig(context.Background(), appcfg.Root{}); err != nil {
		t.Fatalf("empty pool propagation = %v, want nil", err)
	}
}

// A project registered inside a larger checkout is that subdirectory's
// project: its sessions run with the registered root as their launch project
// — the root its trust record, skills and project space name — never the
// enclosing checkout found by walking up to its .git.
func TestRunnerPoolRunsARegisteredSubdirectoryAtItsOwnRoot(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	checkout := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(checkout, ".git"), 0o755))
	inner := filepath.Join(checkout, "services", "api")
	require.NoError(t, os.MkdirAll(inner, 0o755))
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "api", Root: inner, ProjectKey: "-api"})
	require.NoError(t, err)
	ensurePoolSessions(t, env, "sess-api")
	require.NoError(t, projects.BindSession(ctx, "sess-api", proj.ID))

	runner := pool.RunnerForSession(ctx, "sess-api")
	require.NotNil(t, runner)
	require.NotSame(t, env.Runner, runner)
	canonicalInner, err := filepath.EvalSymlinks(inner)
	require.NoError(t, err)
	require.Equal(t, canonicalInner, runner.LaunchProject.Project.Root)
	require.False(t, runner.LaunchProject.Project.VersionControlled, "the subdirectory has no .git of its own")
}

// TestProjectRunnerDerivesSandboxFromItsOwnTrust is the defect this plan fixes:
// a project runner used to carry the base runner's config, whose sandbox was
// derived from the directory the process happened to be started in. Each
// project runner must instead derive its own sandbox from its own trust
// decision — trusted projects writable, undecided ones read-only — regardless
// of the process's own (here empty, read-only) launch project.
func TestProjectRunnerDerivesSandboxFromItsOwnTrust(t *testing.T) {
	ctx := context.Background()
	t.Setenv("FOREBRAIN_POOL_TRUST_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	// No sandbox_mode or approval policy in the file, so the effective values
	// are derived per project from its own trust decision.
	const body = "agents:\n  definitions:\n    main:\n      primary: true\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(body), 0o600))
	cfg, err := loadDocumentForTest(cfgPath)
	require.NoError(t, err)
	// The model table is state, not a file section (plan 315).
	cfg.LLMModels = fixtureModelRows("http://localhost:0/v1")
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	live := &cfg
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace")}).WithConfig(live)}
	require.NoError(t, runner.Load())
	sessStore := state.NewSessionStore(db, "main")
	// The process serves from no project of its own (the gateway): its empty
	// launch project derives a read-only sandbox, which must not leak onto any
	// project runner.
	env := (&Environment{Root: home, ConfigPath: cfgPath, SQL: db, Runner: runner,
		Deps: &run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace"), SessionStore: sessStore}}).WithRawConfig(cfg).WithDepsConfig(live)
	projects := state.NewProjectStore(db, "main")

	trustedRoot := t.TempDir()
	require.NoError(t, safety.MarkTrusted(home, safety.Project{Root: trustedRoot}))
	p1, err := projects.Create(ctx, state.CreateProjectInput{Name: "p1", Root: trustedRoot, ProjectKey: state.ProjectKeyForRoot(trustedRoot)})
	require.NoError(t, err)
	undecidedRoot := t.TempDir()
	p2, err := projects.Create(ctx, state.CreateProjectInput{Name: "p2", Root: undecidedRoot, ProjectKey: state.ProjectKeyForRoot(undecidedRoot)})
	require.NoError(t, err)
	require.NoError(t, sessStore.Ensure(ctx, "s-trusted", "s-trusted"))
	require.NoError(t, projects.BindSession(ctx, "s-trusted", p1.ID))
	require.NoError(t, sessStore.Ensure(ctx, "s-undecided", "s-undecided"))
	require.NoError(t, projects.BindSession(ctx, "s-undecided", p2.ID))

	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	trusted := pool.RunnerForSession(ctx, "s-trusted")
	require.NotNil(t, trusted)
	require.NotSame(t, env.Runner, trusted)
	require.Equal(t, appcfg.SandboxModeWorkspaceWrite, trusted.Config().SandboxMode,
		"a trusted project runner must be writable, from the project's own trust")

	undecided := pool.RunnerForSession(ctx, "s-undecided")
	require.NotNil(t, undecided)
	require.NotSame(t, env.Runner, undecided)
	require.Equal(t, appcfg.SandboxModeReadOnly, undecided.Config().SandboxMode,
		"an undecided project runner must stay read-only")
}

// TestRunnerPoolBoundRunnerForSessionSeesUnpersistedBinding pins the read half
// of binding a conversation ahead of its first turn: BindSession records the
// binding in memory and pre-builds the project's runner, but the session has
// no fb_sessions row yet — a conversation nothing was said in never touched
// the store — so the database lookup alone would answer the base runner. The
// binding itself is the answer, and it is the same runner the session's first
// turn gets once the row exists.
func TestRunnerPoolBoundRunnerForSessionSeesUnpersistedBinding(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	root := t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "prebound", Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.BindSession(ctx, "sess-prebound", proj.ID); err != nil {
		t.Fatalf("BindSession without a session row: %v", err)
	}
	r, ok := pool.BoundRunnerForSession(ctx, "sess-prebound")
	if !ok || r == nil {
		t.Fatal("the in-memory binding must answer before the session row exists")
	}
	if r == env.Runner {
		t.Fatal("the pre-bound runner is the project's, never the base runner")
	}

	ensurePoolSessions(t, env, "sess-prebound")
	if err := projects.BindSession(ctx, "sess-prebound", proj.ID); err != nil {
		t.Fatal(err)
	}
	turnRunner, err := pool.RunnerForTurn(ctx, "sess-prebound")
	if err != nil {
		t.Fatalf("RunnerForTurn after the row exists: %v", err)
	}
	if turnRunner != r {
		t.Fatalf("first-turn runner %p is not the pre-bound runner %p", turnRunner, r)
	}
}

// TestEnvironmentBindConversationBuildsTheProjectRunner pins the entry point a
// surface uses when it opens a conversation before anything is said in it:
// BindConversation builds the project's runner — carrying the global MCP
// entries — and answers it. The environment's own runner is never that runner.
func TestEnvironmentBindConversationBuildsTheProjectRunner(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	defer env.CloseRunnerPool()
	// The shared list every project runner inherits (the base runner was
	// already built without it, so only the pool sees the change).
	env.deps().Config().Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{{
		Name: "global-srv", Transport: "stdio", Command: "/usr/bin/true",
	}}

	root := t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "bindconv", Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
	if err != nil {
		t.Fatal(err)
	}
	r, err := env.BindConversation(ctx, "sess-bindconv", proj.ID)
	if err != nil {
		t.Fatalf("BindConversation: %v", err)
	}
	if r == nil || r == env.Runner {
		t.Fatal("BindConversation must answer the project runner, not the environment's own")
	}
	found := false
	for _, srv := range r.MCPServers {
		if strings.EqualFold(strings.TrimSpace(srv.Name), "global-srv") {
			found = true
		}
	}
	if !found {
		t.Fatalf("project runner MCPServers = %+v, want the global entry", r.MCPServers)
	}
}

// TestBatchProjectRunnerIsTrustedWithoutARecord pins the batch exemption (owner
// 2026-11-25): a batch project's tasks run unattended on the project's own
// skills, MCP servers and rules, so its launch context reads as trusted by its
// type alone. Nothing wrote a trust record here — which is the point: the
// exemption is a property of the type, not of a file.
func TestBatchProjectRunnerIsTrustedWithoutARecord(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)

	root := t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{
		Name: "batch", Root: root, ProjectKey: state.ProjectKeyForRoot(root),
		ProjectType: state.ProjectTypeBatch,
	})
	if err != nil {
		t.Fatal(err)
	}
	writeProjectMCP(t, root, "mcp_servers:\n  - name: projtool\n    transport: stdio\n    command: /bin/pt\n")
	if trusted, err := safety.IsTrusted(env.Root, safety.Project{Root: root}); err != nil || trusted {
		t.Fatalf("the fixture must start without a trust record: %v %v", trusted, err)
	}

	// The project's entries run unconfirmed, which is what a batch task needs;
	// the gate being open is what lets them be offered at all.
	launch, err := ProjectLaunchContext(env.Root, proj)
	if err != nil {
		t.Fatalf("ProjectLaunchContext: %v", err)
	}
	if !launch.IsTrusted() {
		t.Fatalf("a batch project's launch context reads as %q, want trusted", launch.TrustLevel)
	}
	ws := env.deps().WorkspaceRoot
	if err := SetProjectServersAutoAllow(ws, launch, true); err != nil {
		t.Fatalf("auto-allow: %v", err)
	}

	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	// No session row: the entry follows the project's own type, which is the
	// batch project a task belongs to.
	if err := pool.BindSession(ctx, "sess-batch", proj.ID); err != nil {
		t.Fatal(err)
	}
	runner, bound := pool.BoundRunnerForSession(ctx, "sess-batch")
	if !bound || runner == nil || runner == env.Runner {
		t.Fatalf("the batch project has no project runner (bound=%v runner=%p base=%p)", bound, runner, env.Runner)
	}
	if !runner.LaunchProject.IsTrusted() {
		t.Fatalf("the runner's launch trust = %q, want trusted without a record", runner.LaunchProject.TrustLevel)
	}
	if got := runner.Config().SandboxMode; got != appcfg.SandboxModeWorkspaceWrite {
		t.Fatalf("sandbox = %q, want workspace-write: a batch task writes inside its project", got)
	}
	found := false
	for _, srv := range runner.MCPServers {
		if strings.EqualFold(strings.TrimSpace(srv.Name), "projtool") {
			found = true
		}
	}
	if !found {
		t.Fatalf("the project's MCP entry did not load: %+v", runner.MCPServers)
	}
	roots := skill.AgentSkillRoots(env.Root, ws, runner.LaunchProject)
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(canonicalRoot, ".forebrain", "skills")
	hasSkillRoot := false
	for _, r := range roots {
		if r == want {
			hasSkillRoot = true
		}
	}
	if !hasSkillRoot {
		t.Fatalf("skill roots %v do not include the project's %v", roots, want)
	}
}

// TestRebindConversationMovesAnUnbornSessionToTheNewType pins the one case a
// rebind is for: a conversation with no session row was pre-bound to the type
// the project had at that moment, and a type edit since makes that entry stale —
// the row its first turn writes freezes the project's current type, so the
// runner has to be that type's too. A plain re-bind is not enough: the stale
// binding answers first, which is exactly why RebindConversation drops it.
func TestRebindConversationMovesAnUnbornSessionToTheNewType(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	defer env.CloseRunnerPool()

	root := t.TempDir()
	proj, err := projects.Create(ctx, state.CreateProjectInput{
		Name: "rebind", Root: root, ProjectKey: state.ProjectKeyForRoot(root),
		ProjectType: state.ProjectTypeOffice,
	})
	if err != nil {
		t.Fatal(err)
	}
	// No session row: this conversation has not started, so it has frozen
	// nothing and follows the project's current type.
	before, err := env.BindConversation(ctx, "sess-rebind", proj.ID)
	if err != nil {
		t.Fatalf("BindConversation: %v", err)
	}
	if got := before.Deps.ProjectType; got != state.ProjectTypeOffice {
		t.Fatalf("the pre-bound runner's type = %q, want office", got)
	}

	coding := state.ProjectTypeCoding
	if _, err := projects.Update(ctx, proj.ID, state.UpdateProjectInput{ProjectType: &coding}); err != nil {
		t.Fatalf("update: %v", err)
	}
	// A plain re-bind answers the stale entry, which is the defect the rebind
	// exists to fix.
	if again, err := env.BindConversation(ctx, "sess-rebind", proj.ID); err != nil || again != before {
		t.Fatalf("a plain re-bind must keep the stale binding (got %p err=%v, want %p)", again, err, before)
	}

	after, err := env.RebindConversation(ctx, "sess-rebind", proj.ID)
	if err != nil {
		t.Fatalf("RebindConversation: %v", err)
	}
	if after == nil || after == before {
		t.Fatal("RebindConversation must answer the new type's runner, not the stale one")
	}
	if got := after.Deps.ProjectType; got != state.ProjectTypeCoding {
		t.Fatalf("the re-bound runner's type = %q, want coding", got)
	}
	if r, ok := env.BoundRunnerForSession(ctx, "sess-rebind"); !ok || r != after {
		t.Fatalf("the session must be bound to the re-bound runner (got %p ok=%v, want %p)", r, ok, after)
	}
}

// TestRunnerPoolLatestRunnerForProjectPicksTheNewestGeneration pins what the
// project pages read: the project's most recently used live runner, whichever
// generation it belongs to — a settings edit moves new sessions to a fresh
// generation while the old one still serves its bound session — and a project
// with no entry answers false without building one.
func TestRunnerPoolLatestRunnerForProjectPicksTheNewestGeneration(t *testing.T) {
	ctx := context.Background()
	env, projects, _ := newPoolTestEnv(t)
	pool := NewRunnerPool(env, 4)
	defer pool.Close()

	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "gens", Root: "/tmp/pool-gens", ProjectKey: "-tmp-pool-gens"})
	if err != nil {
		t.Fatal(err)
	}
	// No entry yet: the read answers false and builds nothing.
	if r, ok := pool.LatestRunnerForProject(proj.ID); ok || r != nil {
		t.Fatalf("a project with no entry answered (%v, %v)", r, ok)
	}

	ensurePoolSessions(t, env, "sess-old", "sess-new")
	if err := projects.BindSession(ctx, "sess-old", proj.ID); err != nil {
		t.Fatal(err)
	}
	old := pool.RunnerForSession(ctx, "sess-old")
	if old == nil {
		t.Fatal("first generation runner missing")
	}
	// An instructions edit changes the project's fingerprint: the next session
	// resolves to a fresh generation while the first keeps its runner.
	instructions := "answer with care"
	proj, err = projects.Update(ctx, proj.ID, state.UpdateProjectInput{Instructions: &instructions})
	if err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "sess-new", proj.ID); err != nil {
		t.Fatal(err)
	}
	fresh := pool.RunnerForSession(ctx, "sess-new")
	if fresh == nil || fresh == old {
		t.Fatalf("the edit must mint a new generation: %v", fresh)
	}

	got, ok := pool.LatestRunnerForProject(proj.ID)
	if !ok || got != fresh {
		t.Fatalf("LatestRunnerForProject = (%v, %v), want the newest generation", got, ok)
	}
	// Another project's answer is unaffected, and the read never builds.
	other, err := projects.Create(ctx, state.CreateProjectInput{Name: "other", Root: "/tmp/pool-other", ProjectKey: "-tmp-pool-other"})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := pool.LatestRunnerForProject(other.ID); ok || r != nil {
		t.Fatalf("an untouched project answered (%v, %v)", r, ok)
	}
}
