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
	"sync/atomic"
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
	"github.com/stretchr/testify/require"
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
		AgentWorkspace: t.TempDir(),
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

// The legacy shell row the backfill fixtures are built from: the body the
// engine formatted before facts existed, its summary, and the meta document
// the row stored beside them.
const legacyShellMeta = `{"tool_name":"shell","status":"completed","purpose":"Run a shell command requested by the agent.","invocation":"make","input":{"command":"make"}}`

func legacyShellBody(stdout string) string {
	return "**shell**\n\nstdout:\n\n```text\n" + stdout + "\n```"
}

// legacyToolParts is one stored tool row's parts as a row written before plan
// 521A keeps them: the model-facing text, the tool_result_meta and a
// tool_display part without facts.
func legacyToolParts(callID, body, summary, metaJSON string) string {
	msg := llm.ToolResultMessage(callID, llm.Text("model-facing result"))
	msg.ToolDisplay = &llm.ToolDisplayState{Body: body, Summary: summary, ToolMetaJSON: metaJSON}
	return state.MessagePartsJSON(msg, "model-facing result")
}

// assistantToolCallsParts is an assistant row that issued the given calls.
func assistantToolCallsParts(calls ...llm.ToolCall) string {
	msg := llm.AssistantMessage(nil, calls...)
	return state.MessagePartsJSON(msg, "")
}

func shellCall(id, command string) llm.ToolCall {
	return llm.ToolCall{
		ID: id, Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"` + command + `"}`},
	}
}

// backfillTestEnv opens an environment over a fresh home and clears the
// process-wide handles Open installs when the test ends.
func backfillTestEnv(t *testing.T, home string, hook func(context.Context) error) *Environment {
	t.Helper()
	env, err := Open(context.Background(), OpenOptions{
		Home: home, NoLaunchProject: true, SessionSource: "webchat",
		displayBackfillHook: hook,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		env.Close()
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
	})
	return env
}

// backfillTestState opens the home's state database the way Open will find
// it, so a test can seed rows before the process starts.
func backfillTestState(t *testing.T, home string) *sql.DB {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.Open(context.Background(), state.StateDBPath(home), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func seedStructuredRow(t *testing.T, db *sql.DB, sessionID, role, content, partsJSON, toolStepID, toolMetaJSON string, durationMs int64) int64 {
	t.Helper()
	var exec state.MessageExecTiming
	if durationMs > 0 {
		exec = state.MessageExecTiming{StartedAtMs: 1_000, FinishedAtMs: 1_000 + durationMs, DurationMs: durationMs}
	}
	id, err := state.NewSessionStore(db, "main").AppendStructuredMessageForRun(context.Background(), sessionID, "",
		role, content, "", partsJSON, "", "", toolStepID, toolMetaJSON, exec)
	require.NoError(t, err)
	return id
}

func readParts(t *testing.T, db *sql.DB, id int64) string {
	t.Helper()
	var parts string
	q := dbx.Rebind(dbx.DialectOf(db), `SELECT parts FROM fb_messages WHERE id=?`)
	require.NoError(t, db.QueryRowContext(context.Background(), q, id).Scan(&parts))
	return parts
}

// waitBackfillDone waits for the environment's backfill worker to return.
func waitBackfillDone(t *testing.T, env *Environment, wait time.Duration) {
	t.Helper()
	require.NotNil(t, env.displayBackfill, "Open must start the display backfill worker")
	select {
	case <-env.displayBackfill.done:
	case <-time.After(wait):
		t.Fatalf("the display backfill worker did not finish within %s", wait)
	}
}

func backfillMarkerSet(t *testing.T, db *sql.DB) bool {
	t.Helper()
	done, err := state.ToolDisplayBackfillDone(context.Background(), db, state.ToolDisplayBackfillKey)
	require.NoError(t, err)
	return done
}

// One walk turns every legacy row it can read into facts beside the body it
// already stored: the shell card and the turn diff are the ones read out of
// the body, a row that already carried facts is left alone, an unreadable row
// keeps its exact bytes, and a row with no display part is rebuilt from the
// assistant call it answers. Only after the walk finished is the marker
// written, and a second start finds it and touches nothing.
func TestDisplayBackfillWritesFactsToLegacyRows(t *testing.T) {
	home := t.TempDir()
	db := backfillTestState(t, home)

	// A legacy shell row.
	shellID := seedStructuredRow(t, db, "s-backfill", "tool", "model-facing result",
		legacyToolParts("call-shell", legacyShellBody("hello"), "ran make", legacyShellMeta),
		"call-shell", "", 1500)
	// A legacy write_file row: its body is the turn diff.
	writeMeta := `{"tool_name":"write_file","status":"completed","invocation":"write /repo/a.go","input":{"file_path":"/repo/a.go"}}`
	writeBody := "turn diff: `a.go` (+1/-0)\n\n```diff\n@@ -0,0 +1 @@\n+a\n```"
	writeID := seedStructuredRow(t, db, "s-backfill", "tool", "ok",
		legacyToolParts("call-write", writeBody, "wrote /repo/a.go", writeMeta),
		"call-write", "", 900)
	// A row that already carries facts: never rewritten.
	alreadyMsg := llm.ToolResultMessage("call-already", llm.Text("model-facing result"))
	alreadyMsg.ToolDisplay = &llm.ToolDisplayState{
		Body:         legacyShellBody("kept"),
		Summary:      "ran keep",
		ToolMetaJSON: legacyShellMeta,
		FactsJSON:    firstFactsJSON(t),
	}
	alreadyID := seedStructuredRow(t, db, "s-backfill", "tool", "model-facing result",
		state.MessagePartsJSON(alreadyMsg, "model-facing result"), "call-already", "", 100)
	// An unreadable row: the meta is not a ToolMeta document.
	badParts := legacyToolParts("call-bad", legacyShellBody("x"), "ran bad", `{"tool_name":`)
	badID := seedStructuredRow(t, db, "s-backfill", "tool", "model-facing result", badParts, "call-bad", "", 100)
	// A row with no display part whose assistant call names its tool and
	// arguments.
	seedStructuredRow(t, db, "s-backfill", "assistant", "", assistantToolCallsParts(shellCall("call-nodisplay", "echo hi")), "", "", 0)
	noDisplayParts := state.MessagePartsJSON(llm.ToolResultMessage("call-nodisplay", llm.Text(`{"stdout":"hi\n","stderr":"","exit_code":0}`)), `{"stdout":"hi\n","stderr":"","exit_code":0}`)
	noDisplayID := seedStructuredRow(t, db, "s-backfill", "tool", `{"stdout":"hi\n","stderr":"","exit_code":0}`,
		noDisplayParts, "call-nodisplay", "", 700)

	beforeAlready := readParts(t, db, alreadyID)
	beforeBad := readParts(t, db, badID)

	env := backfillTestEnv(t, home, nil)
	waitBackfillDone(t, env, 30*time.Second)

	require.Equal(t, int64(3), env.displayBackfill.updated.Load(), "three rows must gain facts")
	require.Equal(t, int64(1), env.displayBackfill.skipped.Load(), "the row that already had facts is skipped")
	require.Equal(t, int64(1), env.displayBackfill.unsupported.Load(), "the unreadable row is left alone")
	require.Equal(t, int64(1), env.displayBackfill.batches.Load(), "five tool rows fit one batch")
	require.True(t, backfillMarkerSet(t, db), "the marker is written after a finished walk")

	// The shell row: facts beside the body, and the facts are the ones read
	// out of the legacy body.
	shellParts := readParts(t, db, shellID)
	part, ok := state.ReadToolDisplayBackfillPart(shellParts)
	require.True(t, ok && part.Found && !part.Malformed)
	require.Equal(t, legacyShellBody("hello"), part.Body, "the body is kept verbatim")
	require.NotEmpty(t, part.FactsJSON)
	facts, ok := tool.ParseCardFacts([]byte(part.FactsJSON))
	require.True(t, ok)
	require.Equal(t, "shell", facts.Tool)
	require.Equal(t, "completed", facts.Status)
	require.Equal(t, "Ran", facts.Action)
	require.Equal(t, "make", facts.Target)
	require.Equal(t, int64(1500), facts.DurationMs)
	require.NotNil(t, facts.Result.Shell)
	require.Equal(t, "hello", facts.Result.Shell.Stdout)

	// The write row: the diff in the facts is the diff in the body.
	writeParts := readParts(t, db, writeID)
	part, ok = state.ReadToolDisplayBackfillPart(writeParts)
	require.True(t, ok && part.Found && !part.Malformed)
	writeFacts, ok := tool.ParseCardFacts([]byte(part.FactsJSON))
	require.True(t, ok)
	require.NotNil(t, writeFacts.Result.File)
	require.NotNil(t, writeFacts.Result.File.Diff)
	wantDiff, ok := tool.ParseFileDiff(writeBody)
	require.True(t, ok)
	require.Equal(t, wantDiff, *writeFacts.Result.File.Diff)

	// The row that already carried facts and the unreadable row are
	// byte-identical: nothing was overwritten and nothing was invented.
	require.Equal(t, beforeAlready, readParts(t, db, alreadyID))
	require.Equal(t, beforeBad, readParts(t, db, badID))

	// The row with no display part gained a facts-only part built from the
	// assistant call and the result content, and its meta and summary came
	// along.
	noDisplay := readParts(t, db, noDisplayID)
	part, ok = state.ReadToolDisplayBackfillPart(noDisplay)
	require.True(t, ok && part.Found && !part.Malformed)
	require.Empty(t, part.Body, "a rebuilt row gets facts only, no invented body")
	require.NotEmpty(t, part.FactsJSON)
	require.NotEmpty(t, part.ToolMetaJSON)
	require.Equal(t, "ran echo hi", part.Summary)
	rebuiltFacts, ok := tool.ParseCardFacts([]byte(part.FactsJSON))
	require.True(t, ok)
	require.Equal(t, "shell", rebuiltFacts.Tool)
	require.Equal(t, "echo hi", rebuiltFacts.Target)
	require.NotNil(t, rebuiltFacts.Result.Shell)
	require.Equal(t, "hi", rebuiltFacts.Result.Shell.Stdout)
	// The row's model-facing text is still the model-facing text.
	require.Contains(t, noDisplay, `"tool_call_id":"call-nodisplay"`)

	// A second start finds the recorded marker and touches nothing at all.
	snapshot := map[int64]string{
		shellID: readParts(t, db, shellID), writeID: readParts(t, db, writeID),
		alreadyID: readParts(t, db, alreadyID), badID: readParts(t, db, badID), noDisplayID: readParts(t, db, noDisplayID),
	}
	env2 := backfillTestEnv(t, home, func(ctx context.Context) error {
		t.Error("a finished backfill must not read a batch")
		return nil
	})
	waitBackfillDone(t, env2, 30*time.Second)
	require.Zero(t, env2.displayBackfill.batches.Load(), "a recorded marker ends the walk before any batch")
	require.Zero(t, env2.displayBackfill.updated.Load())
	for id, want := range snapshot {
		require.Equal(t, want, readParts(t, db, id), "row %d changed on an idempotent rerun", id)
	}
}

func firstFactsJSON(t *testing.T) string {
	t.Helper()
	evt := tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "shell",
		Input:    map[string]any{"command": "make"},
		Output:   map[string]any{"stdout": "already\n", "exit_code": 0},
	}
	raw := tool.CardFactsJSON(evt)
	require.NotEmpty(t, raw)
	return string(raw)
}

// Open returns before the walk finishes: the worker is held inside its first
// batch while Open has already returned, no marker exists and no row has
// facts. Close cancels the worker, waits a bounded moment for it to return,
// and never records a completion it cancelled.
func TestOpenDoesNotWaitForTheBackfillAndCloseCancelsIt(t *testing.T) {
	home := t.TempDir()
	db := backfillTestState(t, home)
	rowID := seedStructuredRow(t, db, "s-open", "tool", "model-facing result",
		legacyToolParts("call-open", legacyShellBody("hello"), "ran make", legacyShellMeta),
		"call-open", "", 1500)
	before := readParts(t, db, rowID)

	entered := make(chan struct{})
	release := make(chan struct{})
	hook := func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}

	opened := make(chan *Environment, 1)
	go func() {
		env, err := Open(context.Background(), OpenOptions{
			Home: home, NoLaunchProject: true, SessionSource: "webchat", displayBackfillHook: hook,
		})
		if err != nil {
			t.Errorf("Open: %v", err)
			opened <- nil
			return
		}
		opened <- env
	}()
	var env *Environment
	select {
	case env = <-opened:
	case <-time.After(60 * time.Second):
		t.Fatal("Open did not return while the backfill was held inside a batch")
	}
	require.NotNil(t, env)
	t.Cleanup(func() {
		env.Close()
		state.SetSectionValidator(nil)
		llm.SetModelOverrides(nil, nil)
	})
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the backfill worker never reached its first batch")
	}
	// Open returned while the worker is held: no row has facts and the marker
	// is not written.
	require.Equal(t, before, readParts(t, db, rowID))
	require.False(t, backfillMarkerSet(t, db))

	started := time.Now()
	env.Close()
	require.Less(t, time.Since(started), displayBackfillCloseWait+2*time.Second,
		"Close must wait a bounded moment for the cancelled worker")
	select {
	case <-env.displayBackfill.done:
	default:
		t.Fatal("the worker did not return before Close did")
	}
	require.False(t, backfillMarkerSet(t, db), "a cancelled walk records no completion")
	require.Equal(t, before, readParts(t, db, rowID))
	close(release)
}

// A second Open does not wait on a walk already in flight, does not write the
// marker before the walk is complete, and CAS keeps a concurrent writer's
// bytes: the first process is held mid-walk, the second finishes the walk and
// records the marker, and the first ends on the marker without touching a row
// the second already wrote.
func TestTwoProcessesShareOneBackfill(t *testing.T) {
	home := t.TempDir()
	db := backfillTestState(t, home)
	var rows []int64
	for i := 0; i < 130; i++ {
		rows = append(rows, seedStructuredRow(t, db, "s-two", "tool", "model-facing result",
			legacyToolParts("call-"+string(rune('a'+i%26))+string(rune('0'+i/26)),
				legacyShellBody("hello"), "ran make", legacyShellMeta),
			"call-two-"+string(rune('0'+i/26))+string(rune('a'+i%26)), "", 1500))
	}

	entered := make(chan struct{}, 1)
	first := backfillTestEnv(t, home, func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	})
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the first process never reached its first batch")
	}
	// In flight: nothing written yet, no marker.
	require.False(t, backfillMarkerSet(t, db))
	firstParts := readParts(t, db, rows[0])
	_, hasPart := state.ReadToolDisplayBackfillPart(firstParts)
	require.True(t, hasPart)
	require.NotContains(t, firstParts, `"facts_json"`)

	// The second process opens while the first is held: Open returns, its own
	// walk runs to the end, and the marker is written only after it.
	opened := make(chan *Environment, 1)
	go func() {
		env, err := Open(context.Background(), OpenOptions{Home: home, NoLaunchProject: true, SessionSource: "webchat"})
		if err != nil {
			t.Errorf("second Open: %v", err)
			opened <- nil
			return
		}
		opened <- env
	}()
	var second *Environment
	select {
	case second = <-opened:
	case <-time.After(60 * time.Second):
		t.Fatal("the second Open waited on the walk in flight")
	}
	require.NotNil(t, second)
	t.Cleanup(func() { second.Close() })
	waitBackfillDone(t, second, 30*time.Second)
	require.Equal(t, int64(130), second.displayBackfill.updated.Load())
	require.Equal(t, int64(2), second.displayBackfill.batches.Load(), "130 rows are two keyset batches")
	require.True(t, backfillMarkerSet(t, db))

	// Every row now carries the facts the second process wrote.
	wantParts := readParts(t, db, rows[0])
	part, ok := state.ReadToolDisplayBackfillPart(wantParts)
	require.True(t, ok && part.Found && part.FactsJSON != "")

	// Releasing the first process: it re-reads the marker before its next
	// batch and ends, updating nothing and rewriting no row.
	first.displayBackfill.cancel()
	waitBackfillDone(t, first, 30*time.Second)
	require.Zero(t, first.displayBackfill.updated.Load(), "the first process must not update a row the second already wrote")
	require.Equal(t, wantParts, readParts(t, db, rows[0]))
}

// A compare-and-swap that lost the race is never counted as an update: the row
// is re-read, reclassified against the bytes actually stored, and the
// concurrent writer's change survives into the row's new parts.
func TestBackfillRereadsARowAContentWriterChanged(t *testing.T) {
	ctx := context.Background()
	db := backfillTestState(t, t.TempDir())
	rowID := seedStructuredRow(t, db, "s-conflict", "tool", "model-facing result",
		legacyToolParts("call-conflict", legacyShellBody("hello"), "ran make", legacyShellMeta),
		"call-conflict", "", 1500)

	stale, ok, err := state.ToolDisplayBackfillRowByID(ctx, db, rowID)
	require.NoError(t, err)
	require.True(t, ok)

	// Another writer changes the row between the read and the swap: a
	// different body lands, with no facts — as a live replay repair would.
	concurrent := legacyToolParts("call-conflict", legacyShellBody("changed"), "ran make", legacyShellMeta)
	require.Contains(t, concurrent, "changed")
	swapped, err := state.CompareAndSwapToolDisplayParts(ctx, db, rowID, stale.PartsJSON, concurrent)
	require.NoError(t, err)
	require.True(t, swapped)

	w := &toolDisplayBackfill{env: &Environment{SQL: db}}
	require.NoError(t, w.backfillRow(ctx, stale))

	require.Equal(t, int64(1), w.updated.Load(), "the reclassified swap is the one update")
	final := readParts(t, db, rowID)
	part, ok := state.ReadToolDisplayBackfillPart(final)
	require.True(t, ok && part.Found && !part.Malformed)
	require.Contains(t, part.Body, "changed", "the concurrent writer's body must survive")
	facts, ok := tool.ParseCardFacts([]byte(part.FactsJSON))
	require.True(t, ok)
	require.NotNil(t, facts.Result.Shell)
	require.Equal(t, "changed", facts.Result.Shell.Stdout, "facts must be derived from the row as it now stands")
}

// A walk that stops on a store error before finishing records no marker, so
// the next start retries it; that retry finishes the job.
func TestBackfillCrashBeforeTheMarkerIsRetried(t *testing.T) {
	home := t.TempDir()
	db := backfillTestState(t, home)
	rowID := seedStructuredRow(t, db, "s-crash", "tool", "model-facing result",
		legacyToolParts("call-crash", legacyShellBody("hello"), "ran make", legacyShellMeta),
		"call-crash", "", 1500)

	// The first start is stopped by a transient error before any batch.
	env1 := backfillTestEnv(t, home, func(ctx context.Context) error {
		return context.DeadlineExceeded
	})
	waitBackfillDone(t, env1, 30*time.Second)
	require.False(t, backfillMarkerSet(t, db), "a walk stopped by an error records no marker")
	require.NotContains(t, readParts(t, db, rowID), `"facts_json"`)

	// The next start finds no marker and finishes the walk.
	env2 := backfillTestEnv(t, home, nil)
	waitBackfillDone(t, env2, 30*time.Second)
	require.Equal(t, int64(1), env2.displayBackfill.updated.Load())
	require.True(t, backfillMarkerSet(t, db))
	require.Contains(t, readParts(t, db, rowID), `"facts_json"`)
}

// The append-only event log is not the backfill's to rewrite: an old tool
// event payload keeps its exact bytes, still decodes through the typed
// payload, and the tool row's model-facing read is the same before and after.
func TestBackfillLeavesTheEventLogAndModelFaceUntouched(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db := backfillTestState(t, home)

	parts := legacyToolParts("call-evt", legacyShellBody("hello"), "ran make", legacyShellMeta)
	rowID := seedStructuredRow(t, db, "s-evt", "tool", "model-facing result", parts, "call-evt", "", 1500)
	// An event written before facts existed: no display_facts key at all.
	oldPayload := `{"kind":"tool_completed","step_id":"call-evt","tool_name":"shell","summary":"ran make","display_body":"` +
		strings.ReplaceAll(legacyShellBody("hello"), "\n", `\n`) + `","tool_meta":{"tool_name":"shell","status":"completed"}}`
	if _, err := db.ExecContext(ctx, dbx.Rebind(dbx.DialectOf(db),
		`INSERT INTO fb_session_events(session_id, event_id, event_type, payload_json, occurred_at_ms) VALUES(?,?,?,?,?)`),
		"s-evt", "tool:run:call-evt:completed", "tool_call_completed", oldPayload, 1_700_000_000_000); err != nil {
		t.Fatalf("seed the old event log: %v", err)
	}
	var eventsBefore []string
	rows, err := db.QueryContext(ctx, `SELECT event_id || '|' || payload_json FROM fb_session_events WHERE session_id=? ORDER BY sequence`, "s-evt")
	require.NoError(t, err)
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		eventsBefore = append(eventsBefore, row)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	require.Len(t, eventsBefore, 1)

	modelBefore, ok := state.ParseMessage(llm.RoleTool, "model-facing result", parts)
	require.True(t, ok)

	env := backfillTestEnv(t, home, nil)
	waitBackfillDone(t, env, 30*time.Second)
	require.Equal(t, int64(1), env.displayBackfill.updated.Load())

	// The event log is byte-identical.
	var eventsAfter []string
	rows, err = db.QueryContext(ctx, `SELECT event_id || '|' || payload_json FROM fb_session_events WHERE session_id=? ORDER BY sequence`, "s-evt")
	require.NoError(t, err)
	for rows.Next() {
		var row string
		require.NoError(t, rows.Scan(&row))
		eventsAfter = append(eventsAfter, row)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	require.Equal(t, eventsBefore, eventsAfter, "the append-only event log must not be rewritten")
	// The old payload still decodes through the typed payload, with no facts.
	var decoded event.ToolCallCompletedPayload
	require.NoError(t, json.Unmarshal([]byte(strings.SplitN(eventsAfter[0], "|", 2)[1]), &decoded))
	require.Equal(t, "shell", decoded.ToolName)
	require.Equal(t, "ran make", decoded.Summary)
	require.NotEmpty(t, decoded.DisplayBody)
	require.Empty(t, decoded.DisplayFacts, "an old payload carries no display_facts and the backfill writes none")

	// The model-facing read of the row is unchanged: same call id, same
	// content parts, same tool calls; only the facts reached the row.
	modelAfter, ok := state.ParseMessage(llm.RoleTool, "model-facing result", readParts(t, db, rowID))
	require.True(t, ok)
	require.Equal(t, modelBefore.ToolCallID, modelAfter.ToolCallID)
	require.Equal(t, llm.TextContent(modelBefore.Parts...), llm.TextContent(modelAfter.Parts...))
	require.Equal(t, len(modelBefore.ToolCalls), len(modelAfter.ToolCalls))
	require.NotNil(t, modelAfter.ToolDisplay)
	require.NotEmpty(t, modelAfter.ToolDisplay.FactsJSON, "the facts reached the display half only")
}

// The 10k fixture (plan 521D step 4): one walk over ten thousand stored legacy
// tool rows reads exactly ceil(eligible/100) keyset batches, keeps only one
// batch's rows resident at a time, and leaves no worker running after Close.
// Elapsed time and the sampled heap are logged as the measurement.
func TestBackfillTenThousandRows(t *testing.T) {
	if testing.Short() {
		t.Skip("the 10k fixture is a measurement, not a unit test")
	}
	const (
		total    = 10_000
		batchMax = state.ToolDisplayBackfillBatchSize
		totalCan = 20 * 1024 * 1024
	)
	home := t.TempDir()
	db := backfillTestState(t, home)

	// Seed 10,000 tool rows (each with a legacy shell card body of ~1.5 KiB)
	// plus non-tool rows that are not eligible, in one transaction.
	body := legacyShellBody(strings.Repeat("0123456789abcdef", 96))
	partsFor := func(i int) string {
		return legacyToolParts("call-ten-"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)),
			body, "ran make", legacyShellMeta)
	}
	seedCtx := context.Background()
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(seedCtx, "s-ten", "s-ten"))
	tx, err := dbx.BeginTx(seedCtx, db, nil)
	require.NoError(t, err)
	insert, err := tx.PrepareContext(seedCtx, dbx.Rebind(dbx.DialectOf(db),
		`INSERT INTO fb_messages(session_id, role, visibility, content, parts, message_id, model, usage_json, tool_step_id, tool_meta_json, created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?)`))
	require.NoError(t, err)
	for i := 0; i < total; i++ {
		if _, err := insert.ExecContext(seedCtx, "s-ten", "tool", "visible", "model-facing result",
			partsFor(i), "", "", "", "call-ten-"+string(rune('a'+i%26))+string(rune('a'+i/26%26))+string(rune('a'+i/676)), "", 1_700_000_000); err != nil {
			t.Fatalf("seed tool row %d: %v", i, err)
		}
		if i%50 == 0 {
			if _, err := insert.ExecContext(seedCtx, "s-ten", "user", "visible", "hello", "[]", "", "", "", "", "", 1_700_000_000); err != nil {
				t.Fatalf("seed user row: %v", err)
			}
		}
	}
	require.NoError(t, insert.Close())
	require.NoError(t, tx.Commit())

	// The hook samples the heap before every batch: one sample per batch, and
	// a batch count that proves the keyset walk is ceil(eligible/100).
	var batches, beforeCalls atomic.Int64
	var baseHeap, peakHeap atomic.Uint64
	hook := func(ctx context.Context) error {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		if beforeCalls.Add(1) == 1 {
			baseHeap.Store(ms.HeapAlloc)
		}
		for {
			peak := peakHeap.Load()
			if ms.HeapAlloc <= peak || peakHeap.CompareAndSwap(peak, ms.HeapAlloc) {
				break
			}
		}
		batches.Add(1)
		return nil
	}

	started := time.Now()
	env := backfillTestEnv(t, home, hook)
	waitBackfillDone(t, env, 120*time.Second)
	elapsed := time.Since(started)
	closeStarted := time.Now()
	env.Close()
	closeElapsed := time.Since(closeStarted)

	batchCount := env.displayBackfill.batches.Load()
	wantBatches := int64((total + batchMax - 1) / batchMax) // ceil(eligible/batch size)
	require.Equal(t, wantBatches, batchCount, "batches over %d eligible rows", total)
	require.Equal(t, int64(total), env.displayBackfill.updated.Load(), "every fixture row must be updated")
	require.Zero(t, env.displayBackfill.unsupported.Load())
	require.True(t, backfillMarkerSet(t, db))

	// Only one batch's rows are ever held: the heap growth over the whole walk
	// must stay far below the size of the fixture the walk reads through.
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	growth := int64(peakHeap.Load()) - int64(baseHeap.Load())
	require.Less(t, growth, int64(totalCan/4),
		"heap grew by %d bytes walking %d rows of ~1.5KiB: a batch must not hold the whole table", growth, total)

	// A spot check across the table: the first, a middle and the last row
	// carry facts beside their bodies.
	for _, offset := range []int{0, total / 2, total - 1} {
		rows, err := state.ListToolDisplayBackfillRows(seedCtx, db, 0, offset+1)
		require.NoError(t, err)
		row := rows[len(rows)-1]
		part, ok := state.ReadToolDisplayBackfillPart(row.PartsJSON)
		require.True(t, ok && part.Found && part.FactsJSON != "", "row at offset %d must carry facts", offset)
		require.Contains(t, part.Body, "**shell**")
	}

	// The worker returned before Close did — no goroutine is left behind.
	select {
	case <-env.displayBackfill.done:
	default:
		t.Fatal("the worker is still running after Close")
	}
	t.Logf("10k rows: %d batches, %d updated, elapsed %s, close %s, sampled heap growth %d bytes of %d total body bytes",
		batchCount, env.displayBackfill.updated.Load(), elapsed, closeElapsed, growth,
		total*len(body))
}
