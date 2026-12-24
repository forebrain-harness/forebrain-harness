package process

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/assembly"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/lsp"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/pdf"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/testkit"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func activeAgentTestConfig() appcfg.Root {
	return appcfg.Root{LLMModels: modelRowsFromEntriesForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main",
		APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
	}, appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-review",
		APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1",
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main":   {Primary: true, DefaultModel: "llm-1"},
				"review": {Primary: true, DefaultModel: "llm-2"},
			},
		},
	}
}

// TestActivePrimaryAgentBindsTheSwitchedAgent pins that the process serves the
// primary agent the user switched to, not main.
//
// Open resolves this once and feeds it to the session store, the memory store
// and the Runner's AgentName and WorkspaceRoot, so getting it wrong answers
// with main's model out of another agent's workspace — and makes /connect and
// /model, which both target the active agent, write a definition nothing reads.
//
// P2-3 moved the runner assembly into this package, so the assertion lives
// here, against the function Open actually resolves the tenant with.
func TestActivePrimaryAgentBindsTheSwitchedAgent(t *testing.T) {
	home := t.TempDir()
	cfg := activeAgentTestConfig()

	resolver, err := appcfg.NewResolver(home, &cfg)
	if err != nil {
		t.Fatalf("NewResolver: %v", err)
	}
	switched, err := resolver.Switch("review")
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if switched.ID != "review" {
		t.Fatalf("Switch returned %q, want review", switched.ID)
	}

	active := activePrimaryAgent(home, &cfg)
	if active.ID != "review" {
		t.Fatalf("activePrimaryAgent = %q, want the switched agent %q", active.ID, "review")
	}
	if got, want := filepath.Clean(active.WorkspaceRoot), filepath.Clean(switched.WorkspaceRoot); got != want {
		t.Fatalf("WorkspaceRoot = %q, want %q", got, want)
	}
}

// TestActivePrimaryAgentFallsBackToMainWhenUnresolvable covers the other half
// of the contract in activePrimaryAgent's comment: the tenant it names must
// always be the workspace the runtime actually reads and writes, so an
// unresolvable config falls back to main's rather than to an empty id.
func TestActivePrimaryAgentFallsBackToMainWhenUnresolvable(t *testing.T) {
	home := t.TempDir()
	empty := appcfg.Root{}

	active := activePrimaryAgent(home, &empty)
	if active.ID != appcfg.ActiveID(home, &empty) {
		t.Fatalf("ID = %q, want the same fallback ActiveID reports (%q)", active.ID, appcfg.ActiveID(home, &empty))
	}
	if active.WorkspaceRoot != appcfg.ActiveStateRoot(home, &empty) {
		t.Fatalf("WorkspaceRoot = %q, want the same fallback ActiveStateRoot reports (%q)",
			active.WorkspaceRoot, appcfg.ActiveStateRoot(home, &empty))
	}
}

func TestContextSnapshotResolvesConfiguredPrimaryModel(t *testing.T) {
	home := t.TempDir()
	// The catalog lives beside the binary, not in the home (owner 2026-11-09).
	assets := t.TempDir()
	if err := os.WriteFile(filepath.Join(assets, "models.json"), []byte(`{
		"openai/compact-test": {"id":"openai/compact-test", "limit":{"context":1000,"input":900,"output":100}}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(llm.AssetsDirEnv, assets)
	cfg := &appcfg.Root{LLMModels: modelRowsFromEntriesForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Models: appcfg.StringList{"compact-test", "another-model"},
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main":   {Primary: true, DefaultModel: "llm-1"},
		"review": {Primary: true},
	}}}
	for _, agentName := range []string{"main", "review"} {
		t.Run(agentName, func(t *testing.T) {
			runner := &run.Runner{Deps: (&run.Deps{AgentName: agentName}).WithConfig(cfg)}
			h := assembly.NewRuntimeHook(assembly.HookParams{
				Cfg: cfg, Home: home,
				PrimaryModel: func(string) (string, string) { return run.PrimaryModel(runner) },
			})
			snapshot, ok, err := h.Assemble(context.Background(), hook.HookContext{SessionID: "s1", Trigger: "user"}, "continue")
			if err != nil || !ok {
				t.Fatalf("Assemble: ok=%v err=%v", ok, err)
			}
			if snapshot.ModelContextTokens != 1000 || snapshot.EffectiveInputTokens != 900 {
				t.Fatalf("snapshot window=%d effective input=%d, want 1000/900", snapshot.ModelContextTokens, snapshot.EffectiveInputTokens)
			}
		})
	}
}

// The resolver a process installs has to answer both file_id namespaces its
// two surfaces write. When it only understood upload IDs, every replayed
// terminal attachment resolved to nothing and rehydration left the text
// placeholder, so the model never received the attached image.
func TestFileReferenceResolverAnswersTerminalAttachmentPaths(t *testing.T) {
	ctx := context.Background()
	resolver := fileReferenceResolver(nil, "main")

	attachment := filepath.Join(t.TempDir(), "shot.png")
	if got, ok := resolver.ResolveFilePath(ctx, attachment); !ok || got != attachment {
		t.Fatalf("terminal attachment path resolved to %q ok=%v, want %q", got, ok, attachment)
	}
	if _, ok := resolver.ResolveFilePath(ctx, "upload-1"); ok {
		t.Fatal("an upload id must not resolve without a file service")
	}
	if _, ok := resolver.ResolveFilePath(ctx, ""); ok {
		t.Fatal("a blank file_id must not resolve")
	}
}

// A session is filed under the project it was launched in, and a config reload
// cannot move it.
//
// fb_sessions.cwd is the only input the memory pipeline resolves a thread's
// project scope from (memory.ProjectScopeForCwd), while the memory a turn
// recalls comes from Runner.ProjectKey. Open once stamped the agent workspace
// root here instead of the launch directory, so the two disagreed: every
// memory a session produced was consolidated into a scope
// (projects/-Users-...-forebrain-workspace) that no session ever searched, and the
// real project's MEMORY.md stopped growing. The apply path repeated the same
// derivation, so a config change re-broke a session that Open had got right.
func TestOpenFilesSessionsUnderTheLaunchProjectScope(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The raw config below references ${OPENAI_API_KEY}; the test must set it
	// itself rather than lean on the developer's shell having it exported
	// (CI has not), or Open fails before the assertion is reached.
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, LaunchDir: project, Config: &cfg, SessionSource: memory.SessionSourceTUI})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	defer env.Close()

	sessionCwd := func(id string) string {
		t.Helper()
		if err := env.deps().SessionStore.Ensure(ctx, id, id); err != nil {
			t.Fatalf("Ensure %s: %v", id, err)
		}
		var cwd string
		if err := env.SQL.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(env.SQL), `SELECT cwd FROM fb_sessions WHERE id=?`), id).Scan(&cwd); err != nil {
			t.Fatalf("read cwd for %s: %v", id, err)
		}
		return cwd
	}
	assertScope := func(label, cwd string) {
		t.Helper()
		if cwd == env.Runner.WorkspaceRoot {
			t.Fatalf("%s: cwd is the agent workspace root %q; the workspace is state, not a project", label, cwd)
		}
		scope, ok := memory.ProjectScopeForCwd(cwd)
		if !ok {
			t.Fatalf("%s: cwd %q carries no project scope", label, cwd)
		}
		if scope.Key != env.Runner.ProjectKey {
			t.Fatalf("%s: writes go to scope %q but recall reads %q", label, scope.Key, env.Runner.ProjectKey)
		}
	}

	assertScope("after Open", sessionCwd("s-open"))

	// A configuration application re-derives everything the environment froze
	// from it; the project a session's memory is filed under is not one of them.
	if err := env.applyComposedConfigLocked(env.RawConfigValue()); err != nil {
		t.Fatalf("apply config: %v", err)
	}
	assertScope("after a config application", sessionCwd("s-apply"))
}

// TestOpenWiresCodeIntelligence pins the composition-root contract of task 03:
// Open builds the process-wide language-server pool, hands the primary Runner
// its view through the Deps ports, and Close releases both. The skeleton
// registers no tool, so the frozen decision must read false.
func TestOpenWiresCodeIntelligence(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, LaunchDir: project, Config: &cfg, SessionSource: memory.SessionSourceTUI})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	if env.LSP == nil {
		t.Fatal("Open built no language-server pool")
	}
	if env.deps().CodeIntel == nil || env.deps().CodeIntelControl == nil {
		t.Fatal("the primary runner's Deps carry no language-server runtime")
	}
	if env.deps().CodeIntelTool {
		t.Fatal("the skeleton must not register the lsp tool")
	}
	// The launch project's root is stored symlink-resolved, which on macOS
	// turns t.TempDir()'s /var/... into /private/var/...; compare against
	// the resolved form.
	wantRoot := project
	if resolved, rerr := filepath.EvalSymlinks(project); rerr == nil {
		wantRoot = resolved
	}
	if got := env.deps().CodeIntelControl.Snapshot().ProjectRoot; got != wantRoot {
		t.Fatalf("snapshot project root = %q, want the launch project %q", got, wantRoot)
	}

	env.Close()
	late := env.LSP.NewManager(lsp.ManagerOptions{})
	if snap := late.Snapshot(); snap.Servers == nil || len(snap.Servers) != 0 {
		t.Fatalf("a manager built after Close answered with %v, want an empty snapshot", snap.Servers)
	}
	cancel := late.Subscribe(func(event.LSPSnapshot) {})
	if cancel == nil {
		t.Fatal("nil cancel from a closed manager's Subscribe")
	}
	cancel()
}

// TestLSPRecommendationPublishedToSurface pins the composition-root wiring
// of task 13: a recommendation the manager makes becomes one run event on
// the runner's sink, carrying the session and run of the edit that earned
// it, and a runner no surface has attached yet is simply skipped.
func TestLSPRecommendationPublishedToSurface(t *testing.T) {
	// The real catalog's gopls entry stands in for a recommendable server:
	// a fake gopls on PATH makes detection answer "installed", so the
	// recommendation is the enable kind and no install recipe runs.
	bin := t.TempDir()
	gopls := filepath.Join(bin, "gopls")
	if err := os.WriteFile(gopls, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	project := t.TempDir()
	file := filepath.Join(project, "main.go")
	if err := os.WriteFile(file, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := lsp.NewPool(&appcfg.Root{})
	t.Cleanup(func() { _ = pool.Close() })

	// Detection's version probe is an exec under a 3-second timeout; on a
	// loaded machine that probe can fail or miss the deadline, detection
	// then answers "not installed", and the recommendation flips to the
	// install kind. resolveVersion answers from
	// <agent workspace>/state/lsp/detect.json while the binary's mtime is
	// unchanged, and Detect with no VersionArgs records found-on-disk as
	// installed without running anything — so prime that cache for the fake
	// binary here and the manager's own detection never execs. This Detect
	// call runs the same PATH walk over the same process PATH, so the entry
	// it writes is keyed by the path the manager's detection resolves.
	workspace := t.TempDir()
	detected := lsp.Detect(context.Background(),
		lsp.ServerConfig{ID: "gopls", Command: "gopls"}, os.Environ(), runtime.GOOS,
		filepath.Join(lsp.StateDir(workspace), "detect.json"))
	if !detected.Installed || detected.Path != gopls {
		t.Skipf("detection resolved %q installed=%v, want the fake gopls at %q", detected.Path, detected.Installed, gopls)
	}

	var mu sync.Mutex
	var events []event.RunEvent
	runner := &run.Runner{Events: event.SinkFunc(func(_ context.Context, evt event.RunEvent) error {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, evt)
		return nil
	})}
	mgr := pool.NewManager(lsp.ManagerOptions{
		Home:           t.TempDir(),
		AgentWorkspace: workspace,
		ProjectRoot:    project,
		Trusted:        true,
	})
	publishLSPRecommendations(mgr, runner)

	// The first edit only probes; retries keep editing until the probe has
	// answered and the recommendation lands on the sink.
	ctx := tool.WithRunID(tool.WithConversationSessionID(context.Background(), "sess-7"), "run-9")
	deadline := time.Now().Add(5 * time.Second)
	for {
		_ = mgr.DidWrite(ctx, "sess-7", []tool.FileChange{{AbsPath: file, After: []byte("package main\n")}})
		mu.Lock()
		got := len(events)
		mu.Unlock()
		if got > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 {
		t.Fatalf("events = %d, want exactly one recommendation", len(events))
	}
	evt := events[0]
	if evt.Type != event.RunEventLSPRecommendation {
		t.Fatalf("type = %q, want %q", evt.Type, event.RunEventLSPRecommendation)
	}
	if evt.SessionID != "sess-7" || evt.RunID != "run-9" {
		t.Fatalf("session/run = %q/%q, want sess-7/run-9 from the edit's context", evt.SessionID, evt.RunID)
	}
	if !strings.HasPrefix(evt.ID, "lsprec-") {
		t.Fatalf("event id = %q, want the recommendation's own id", evt.ID)
	}
	var rec event.LSPRecommendation
	if err := json.Unmarshal(evt.Payload, &rec); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if rec.ServerID != "gopls" || rec.Mode != "enable" || rec.TriggerExtension != ".go" {
		t.Fatalf("recommendation = %+v, want gopls enable-mode on .go", rec)
	}

	// A runner no surface has attached (Events nil) publishes nothing and
	// must not panic doing it.
	bareRunner := &run.Runner{}
	bareMgr := pool.NewManager(lsp.ManagerOptions{
		Home:           t.TempDir(),
		AgentWorkspace: t.TempDir(),
		ProjectRoot:    project,
		Trusted:        true,
	})
	publishLSPRecommendations(bareMgr, bareRunner)
	_ = bareMgr.DidWrite(ctx, "sess-bare", []tool.FileChange{{AbsPath: file, After: []byte("package main\n")}})
	time.Sleep(200 * time.Millisecond)
}

// TestOpenRegistersTheRunOwner pins the process-identity contract of the
// abandoned-run plan: Open stamps the one production RunStore with an owner
// and registers its lease, so every run this process starts is vouched for
// while it lives; Close deregisters it, so any run it failed to settle is
// immediately readable as abandoned.
func TestOpenRegistersTheRunOwner(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, LaunchDir: project, Config: &cfg, SessionSource: memory.SessionSourceTUI})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	owner := env.deps().RunRT.Owner
	if owner == "" {
		t.Fatal("the production RunStore must carry the process owner")
	}
	if !strings.HasPrefix(owner, memory.SessionSourceTUI+"-") {
		t.Fatalf("owner %q must name the session source it was opened for", owner)
	}
	ownerRows := func() int {
		var n int
		if err := env.SQL.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(env.SQL), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), owner).Scan(&n); err != nil {
			t.Fatalf("read owner lease row: %v", err)
		}
		return n
	}
	if n := ownerRows(); n != 1 {
		t.Fatalf("owner lease rows after Open = %d, want 1", n)
	}
	env.Close()
	// The environment owned the handle; read the file back through a fresh
	// one to see what Close left behind.
	after, err := state.Open(ctx, state.StateDBPath(home), nil)
	if err != nil {
		t.Fatalf("reopen state database: %v", err)
	}
	defer after.Close()
	var left int
	if err := after.QueryRowContext(ctx, dbx.Rebind(dbx.DialectOf(after), `SELECT COUNT(*) FROM fb_run_owners WHERE owner=?`), owner).Scan(&left); err != nil {
		t.Fatalf("read owner lease row after Close: %v", err)
	}
	if left != 0 {
		t.Fatalf("owner lease rows after Close = %d, want 0", left)
	}
}

// TestGatewayEnvironmentHasNoLaunchProject pins R4: a process started with
// NoLaunchProject — the gateway — treats its working directory as having no
// business meaning. Even when that directory is a trusted project carrying
// FOREBRAIN.md and project MCP servers, it does not become the base runner's
// project, its trust does not derive the sandbox, and its project MCP servers
// do not load. Sessions get their project from their own row instead.
func TestGatewayEnvironmentHasNoLaunchProject(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "FOREBRAIN.md"), []byte("# project rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(projectDir, ".forebrain", "mcp_servers.yaml")
	if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpPath, []byte("mcp_servers:\n  - name: projtool\n    transport: stdio\n    command: /bin/pt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := safety.MarkTrusted(home, safety.Project{Root: projectDir}); err != nil {
		t.Fatal(err)
	}
	// The process is started INSIDE the trusted project: NoLaunchProject must
	// ignore the working directory entirely.
	t.Chdir(projectDir)

	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}

	env, err := Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, Config: &cfg, NoLaunchProject: true, SessionSource: "webchat"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	defer env.Close()

	if env.LaunchProject.Project.Root != "" {
		t.Fatalf("LaunchProject.Root = %q, want empty under NoLaunchProject", env.LaunchProject.Project.Root)
	}
	if env.LaunchDir != "" {
		t.Fatalf("LaunchDir = %q, want empty under NoLaunchProject", env.LaunchDir)
	}
	if env.Runner.ProjectRoot != "" {
		t.Fatalf("base runner ProjectRoot = %q, want empty", env.Runner.ProjectRoot)
	}
	for _, srv := range env.deps().MCPServers {
		if strings.EqualFold(strings.TrimSpace(srv.Name), "projtool") {
			t.Fatalf("the launch directory's project MCP entry loaded: %+v", env.deps().MCPServers)
		}
	}
}

// TestOpenBaseRunnerHostsNoMCP pins the unconditional behavior the transitional
// switch of plans/111 became: the environment's own runner is the primary
// agent's and serves no conversation, so it hosts no MCP servers and offers no
// re-resolution — every conversation's servers live on its project runner.
func TestOpenBaseRunnerHostsNoMCP(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	cfg.Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{{
		Name: "global-srv", Transport: "stdio", Command: "/usr/bin/true",
	}}
	env, err := Open(ctx, OpenOptions{
		Home: home, LaunchDir: project, Config: &cfg,
		SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { env.Close() })
	if len(env.Runner.MCPServers) != 0 {
		t.Fatalf("base runner MCPServers = %+v, want none even with a configured global entry", env.Runner.MCPServers)
	}
	if env.deps().MCPResolve != nil {
		t.Fatal("MCPResolve must be nil: no conversation ever re-resolves on the base runner")
	}
	if got := env.Runner.MCPStartup().Snapshot().Servers; len(got) != 0 {
		t.Fatalf("startup snapshot servers = %+v, want none", got)
	}
}

// --yolo forces the effective approval preset to full access, and the
// derivation that runs afterwards turns it into the pair full access means:
// never ask, run uncontained. A project nobody has judged is not an exception —
// the trust decision does not narrow full access.
func TestEffectiveForAppliesYOLOAsFullAccess(t *testing.T) {
	t.Setenv("FOREBRAIN_YOLO", "1")
	untried := safety.ProjectContext{Project: safety.Project{Root: t.TempDir(), VersionControlled: true}}
	cfg := effectiveFor(appcfg.Root{}, untried)
	if cfg.ApprovalPreset != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("preset = %q, want full_access", cfg.ApprovalPreset)
	}
	if cfg.ApprovalPolicy.Mode != appcfg.ApprovalPolicyNever || !cfg.DangerFullAccessEnabled() {
		t.Fatalf("derived pair = policy %q sandbox %q, want never + danger-full-access", cfg.ApprovalPolicy.Mode, cfg.SandboxMode)
	}

	// Without the flag the same configuration derives the preset it declares.
	t.Setenv("FOREBRAIN_YOLO", "")
	plain := effectiveFor(appcfg.Root{}, untried)
	if plain.ApprovalPreset != appcfg.ApprovalPresetWorkspaceWrite || plain.SandboxMode != appcfg.SandboxModeReadOnly {
		t.Fatalf("plain config = preset %q sandbox %q, want workspace_write + read-only", plain.ApprovalPreset, plain.SandboxMode)
	}
}

// A host with no usable sandbox starts anyway: the sandbox is used when there
// is one and skipped when there is not, so Open records the fact and carries on
// rather than refusing to boot (owner 2026-10-31, plan 215 §3.1).
func TestOpenSucceedsWithoutASandbox(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("OPENAI_API_KEY", "test-key")
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	raw := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n" +
		"        - provider: openai\n          model: gpt-main\n          api_key: ${OPENAI_API_KEY}\n          base_url: http://localhost:0/v1\n"
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := Open(ctx, OpenOptions{Home: home, ConfigPath: cfgPath, LaunchDir: project, SessionSource: memory.SessionSourceTUI})
	if err != nil {
		t.Fatalf("Open without a sandbox: %v", err)
	}
	defer env.Close()
	if env.Runner == nil {
		t.Fatal("Open without a sandbox produced no runner")
	}
}

// seedProjectRow registers a project in the home's state database the way the
// projects API does, before a process opens on that home. The row is written
// through its own handle and closed, so the open below owns the database.
func seedProjectRow(t *testing.T, home, agentID string, in state.CreateProjectInput) state.Project {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "state"), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := state.OpenStateForTest(context.Background(), state.StateDBPath(home))
	if err != nil {
		t.Fatalf("open state for seeding: %v", err)
	}
	project := seedProjectRowOn(t, db, home, agentID, in)
	if cerr := db.Close(); cerr != nil {
		t.Fatalf("close seeding state: %v", cerr)
	}
	return project
}

// seedProjectRowOn is seedProjectRow for a database someone already holds open.
func seedProjectRowOn(t *testing.T, db *sql.DB, home, agentID string, in state.CreateProjectInput) state.Project {
	t.Helper()
	root, err := state.ValidateProjectRoot(home, in.Root)
	if err != nil {
		t.Fatalf("validate project root: %v", err)
	}
	in.Root = root
	in.ProjectKey = state.ProjectKeyForRoot(root)
	project, err := state.NewProjectStore(db, agentID).Create(context.Background(), in)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	return project
}

// TestBatchLaunchFolderKeepsItsBaseRuntimeTrusted pins the base-runtime half of
// the batch exemption (owner 2026-11-25): the terminal started inside a
// registered batch project reads as trusted without a record, so its sandbox is
// writable and the project's skills load. Without it the process would fall back
// to the undecided context — read-only, no project resources — which is the
// state the exemption exists to prevent.
func TestBatchLaunchFolderKeepsItsBaseRuntimeTrusted(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	projectDir := t.TempDir()
	cfg := activeAgentTestConfig()
	agentID := activePrimaryAgent(home, &cfg).ID
	proj := seedProjectRow(t, home, agentID, state.CreateProjectInput{
		Name: "batch-launch", Root: projectDir, ProjectType: state.ProjectTypeBatch,
	})
	if trusted, err := safety.IsTrusted(home, safety.Project{Root: proj.Root}); err != nil || trusted {
		t.Fatalf("the fixture must start without a trust record: %v %v", trusted, err)
	}
	if err := os.MkdirAll(filepath.Join(proj.Root, ".forebrain", "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}

	env, err := Open(ctx, OpenOptions{
		Home: home, LaunchDir: proj.Root, ExactLaunchRoot: true, Config: &cfg,
		SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { env.Close() })

	if !env.LaunchProject.IsTrusted() {
		t.Fatalf("launch trust = %q, want trusted: a batch project needs no record", env.LaunchProject.TrustLevel)
	}
	if got := env.deps().Config().SandboxMode; got != appcfg.SandboxModeWorkspaceWrite {
		t.Fatalf("sandbox = %q, want workspace-write rather than the undecided read-only", got)
	}
	roots := skill.AgentSkillRoots(home, env.deps().WorkspaceRoot, env.LaunchProject)
	want := filepath.Join(proj.Root, ".forebrain", "skills")
	found := false
	for _, r := range roots {
		if r == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("skill roots %v do not include the project's %v", roots, want)
	}

	// A plain undecided folder is unchanged: still read-only, still no trust.
	plain := t.TempDir()
	other, err := Open(ctx, OpenOptions{
		Home: t.TempDir(), LaunchDir: plain, ExactLaunchRoot: true,
		Config: &cfg, SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open (plain folder): %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { other.Close() })
	if got := other.deps().Config().SandboxMode; got != appcfg.SandboxModeReadOnly {
		t.Fatalf("an undecided folder's sandbox = %q, want read-only", got)
	}
}

// TestBatchLaunchFolderSpelledThroughASymlinkTrusts pins the lookup the launch
// exemption does: the rows hold canonical roots, and the terminal may have been
// started through a link, so the row has to be found anyway.
func TestBatchLaunchFolderSpelledThroughASymlinkTrusts(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	projectDir := t.TempDir()
	cfg := activeAgentTestConfig()
	agentID := activePrimaryAgent(home, &cfg).ID
	proj := seedProjectRow(t, home, agentID, state.CreateProjectInput{
		Name: "batch-link", Root: projectDir, ProjectType: state.ProjectTypeBatch,
	})
	link := filepath.Join(t.TempDir(), "spelled-differently")
	testkit.SymlinkOrSkip(t, proj.Root, link)

	env, err := Open(ctx, OpenOptions{
		Home: home, LaunchDir: link, ExactLaunchRoot: true, Config: &cfg,
		SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { env.Close() })

	if !env.LaunchProject.IsTrusted() {
		t.Fatalf("launch trust = %q, want trusted through the link", env.LaunchProject.TrustLevel)
	}
	if got := env.deps().Config().SandboxMode; got != appcfg.SandboxModeWorkspaceWrite {
		t.Fatalf("sandbox = %q, want workspace-write", got)
	}
}

// TestRegisteredInnerProjectKeepsTheLaunchBoundaryItHad is the guard beside the
// exemption: a registered project that has no .git of its own and sits inside a
// checkout keeps the boundary the launch resolution walked up to — the value it
// resolved to before the batch exemption existed. Replacing the context with the
// registered root would move the process's project space, so the substitution
// only happens for a batch project.
func TestRegisteredInnerProjectKeepsTheLaunchBoundaryItHad(t *testing.T) {
	ctx := context.Background()
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	checkout := t.TempDir()
	if err := os.MkdirAll(filepath.Join(checkout, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(checkout, "services", "api")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := activeAgentTestConfig()
	agentID := activePrimaryAgent(home, &cfg).ID
	proj := seedProjectRow(t, home, agentID, state.CreateProjectInput{
		Name: "inner", Root: inner, ProjectType: state.ProjectTypeCoding,
	})
	// What the launch resolution produced before this change: the walk-up
	// boundary, undecided.
	before, err := safety.ResolveProjectContext(home, inner)
	if err != nil {
		t.Fatalf("ResolveProjectContext: %v", err)
	}

	env, err := Open(ctx, OpenOptions{
		Home: home, LaunchDir: inner, ExactLaunchRoot: false, Config: &cfg,
		SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { env.Close() })

	if got := env.LaunchProject.Project.Root; got != before.Project.Root {
		t.Fatalf("launch root = %q, want the boundary resolution gives it %q (row root %q)", got, before.Project.Root, proj.Root)
	}
	if got := env.LaunchProject.TrustLevel; got != before.TrustLevel {
		t.Fatalf("launch trust = %q, want %q", got, before.TrustLevel)
	}
	if got := env.deps().Config().SandboxMode; got != appcfg.SandboxModeReadOnly {
		t.Fatalf("sandbox = %q, want read-only", got)
	}
}

// The composition root is the one layer that may import pkg/pdf (its fan-out
// ceiling was raised from 20 to 21 for this on 2026-12-06), so both Deps it
// builds carry the renderer's page counter: the base runtime's, installed by
// Open, and a project runner's, which the pool copies from it. A PDF
// attachment is then estimated by its pages on every runner; pkg/run cannot
// take the import itself.
func TestCompositionRootInstallsThePDFPageCounter(t *testing.T) {
	ctx := context.Background()
	home, project := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfg := activeAgentTestConfig()
	env, err := Open(ctx, OpenOptions{
		Home: home, LaunchDir: project, Config: &cfg,
		SessionSource: memory.SessionSourceTUI,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(func() { env.Close() })

	want := reflect.ValueOf(pdf.PageCount).Pointer()
	if got := reflect.ValueOf(env.Deps.PageCount).Pointer(); got != want {
		t.Fatalf("base runtime Deps.PageCount is %#x, want pdf.PageCount (%#x)", got, want)
	}

	projects := state.NewProjectStore(env.SQL, env.Deps.AgentName)
	proj, err := projects.Create(ctx, state.CreateProjectInput{Name: "pdf", Root: "/tmp/pool-pdf", ProjectKey: "-tmp-pool-pdf"})
	if err != nil {
		t.Fatal(err)
	}
	ensurePoolSessions(t, env, "sess-pdf")
	if err := projects.BindSession(ctx, "sess-pdf", proj.ID); err != nil {
		t.Fatal(err)
	}
	pool := NewRunnerPool(env, 4)
	defer pool.Close()
	r := pool.RunnerForSession(ctx, "sess-pdf")
	if r == nil || r.Deps == nil {
		t.Fatal("no project runner for the bound session")
	}
	if got := reflect.ValueOf(r.Deps.PageCount).Pointer(); got != want {
		t.Fatalf("project runner Deps.PageCount is %#x, want pdf.PageCount (%#x)", got, want)
	}
}
