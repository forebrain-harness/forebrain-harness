package process

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	state "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// executeStoredConfig reads the configuration a setup or /connect Execute
// left behind: the composed stored source over that home (plan 188 W9 — the
// agents section, not the file, is the write's destination).
//
// It opens the database the write opened — the one the configuration file names
// — rather than a scratch one of the test's own: under a MySQL or PostgreSQL
// server the write and the read have to meet in the same database, which is what
// production does too.
func executeStoredConfig(t *testing.T, rt Context) appcfg.Root {
	t.Helper()
	databaseURL, err := appcfg.FileDatabaseURL(rt.ConfigPath)
	if err != nil {
		t.Fatalf("read database.url: %v", err)
	}
	db, err := state.OpenStateFromHome(context.Background(), rt.Home, databaseURL)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	env := &Environment{Root: rt.Home, ConfigPath: rt.ConfigPath, SQL: db}
	cfg, err := env.ComposedPersistedConfig(context.Background())
	if err != nil {
		t.Fatalf("read stored configuration: %v", err)
	}
	return cfg
}

// /connect stores one row per configured model: a second model under the same
// provider becomes its own row beside the first, and it never takes the default
// away from the model the agent already runs on.
func TestExecuteSecondModelOfAProviderKeepsTheFirst(t *testing.T) {
	rt := newAgentTargetRuntime(t)

	if _, err := Execute(rt, Options{
		Provider: "openai",
		Model:    "gpt-old",
		APIKey:   "sk-live-secret",
		BaseURL:  "https://api.openai.com/v1",
	}); err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	rep, err := Execute(rt, Options{
		Provider: "openai",
		Model:    "gpt-new",
		APIKey:   "sk-live-secret",
		BaseURL:  "https://api.openai.com/v1",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if rep.Provider != "openai" || rep.Model != "gpt-old" {
		t.Fatalf("report = %s/%s, want the agent's unchanged default", rep.Provider, rep.Model)
	}

	cfg := executeStoredConfig(t, rt)
	if len(cfg.LLMModels) != 2 {
		t.Fatalf("model rows = %+v, want one per configured model", cfg.LLMModels)
	}
	for _, row := range cfg.LLMModels {
		if row.APIKey != "sk-live-secret" {
			t.Fatalf("row %+v does not carry the key", row)
		}
	}
	if entry := appcfg.EffectiveDefaultLLMFor(&cfg, "main"); entry == nil || entry.Model != "gpt-old" {
		t.Fatalf("main default = %+v, want the pre-existing model kept", entry)
	}
}

// Re-connecting the same model only refreshes its row: no duplicate, and the
// row id the session may already name stays the same.
func TestExecuteConnectUpdatesCurrentPrimaryInPlace(t *testing.T) {
	rt := newAgentTargetRuntime(t)
	before := seedModelRowForTest(t, rt, "openai", "gpt-old", "https://api.openai.com/v1", "sk-old")

	rep, err := Execute(rt, Options{
		Provider: "openai",
		Model:    "gpt-old",
		APIKey:   "sk-live-secret",
		BaseURL:  "https://api.openai.com/v1",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if rep.ModelID != before.ID {
		t.Fatalf("model id = %q, want the row it updated %q", rep.ModelID, before.ID)
	}

	rows := modelRowsForTest(t, rt)
	if len(rows) != 1 {
		t.Fatalf("model rows = %+v, want exactly one", rows)
	}
	if rows[0].ID != before.ID || rows[0].APIKey != "sk-live-secret" {
		t.Fatalf("row = %+v, want the same row with the new key", rows[0])
	}
}

// The provider half of the identity is case-insensitive, so reconnecting
// "OpenAI" updates the stored openai row instead of adding a second one.
func TestExecuteConnectMatchesProviderCaseInsensitively(t *testing.T) {
	rt := newAgentTargetRuntime(t)
	seedModelRowForTest(t, rt, "openai", "gpt-old", "https://api.openai.com/v1", "sk-old")

	if _, err := Execute(rt, Options{
		Provider: "OpenAI",
		Model:    "gpt-old",
		APIKey:   "sk-live-secret",
		BaseURL:  "https://api.openai.com/v1",
	}); err != nil {
		t.Fatalf("Execute error: %v", err)
	}

	rows := modelRowsForTest(t, rt)
	if len(rows) != 1 {
		t.Fatalf("model rows = %+v, want the case-variant to match the stored row", rows)
	}
	if rows[0].Provider != "openai" || rows[0].APIKey != "sk-live-secret" {
		t.Fatalf("row = %+v, want the stored row with the new key", rows[0])
	}
}

// modelRowsForTest reads the model table of the database the setup flow wrote.
func modelRowsForTest(t *testing.T, rt Context) []state.LLMModel {
	t.Helper()
	db, err := openStateForWrite(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	rows, err := (&state.LLMModelStore{DB: db}).List(context.Background())
	if err != nil {
		t.Fatalf("list the model table: %v", err)
	}
	return rows
}

// seedModelRowForTest stores one model row before the flow runs — what a
// previous /connect leaves behind, written the way that flow writes it.
func seedModelRowForTest(t *testing.T, rt Context, provider, model, baseURL, key string) state.LLMModel {
	t.Helper()
	db, err := openStateForWrite(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	id, err := UpsertLLMModel(context.Background(), db, LLMModelInput{
		Provider: provider, Model: model, BaseURL: baseURL, APIKey: &key,
	})
	if err != nil {
		t.Fatalf("store the seed row: %v", err)
	}
	row, err := (&state.LLMModelStore{DB: db}).Get(context.Background(), id)
	if err != nil {
		t.Fatalf("read the seed row: %v", err)
	}
	return row
}

// twoPrimaryConfig defines a main and a non-main primary agent, each loadable
// so Apply can actually rebuild the runner rather than failing on config.
func twoPrimaryConfig() *appcfg.Root {
	cfg := &appcfg.Root{LLMModels: modelRowsFromEntriesForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5",
		APIKey:   "test-key",
		BaseURL:  "https://api.openai.com/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-1"},
	}
	return cfg
}

func TestSwitchRebindsRunnerToTargetWorkspace(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(cfg)}

	active, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "review")
	if err != nil {
		t.Fatalf("switch: %v", err)
	}

	if active.ID != "review" {
		t.Fatalf("active = %q", active.ID)
	}
	want := filepath.Join(home, "workspaces", "review")
	if runner.WorkspaceRoot != want {
		t.Errorf("runner workspace = %q, want %q", runner.WorkspaceRoot, want)
	}
	if runner.AgentName != "review" {
		t.Errorf("runner agent = %q", runner.AgentName)
	}
}

// Approvals granted while one agent was active answer "may this agent do that
// in this workspace". Carrying them into another agent's workspace would widen
// its permissions beyond anything the user approved for it.
func TestApplyDropsRuntimeGrantsFromThePreviousAgent(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(cfg)}

	runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   "sess-1",
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "bash", RuleContent: "rm -rf *"}},
	})
	before := runner.PermissionSnapshotForSession("sess-1")
	if len(before.Rules[safety.SourceSession]) == 0 {
		t.Fatal("precondition: expected a session-scoped grant")
	}

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	after := runner.PermissionSnapshotForSession("sess-1")
	if len(after.Rules[safety.SourceSession]) != 0 {
		t.Fatalf("session grant survived the switch: %#v", after.Rules[safety.SourceSession])
	}
}

func TestApplyRunsSurfaceHookAndReportsMissingWorkspace(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()

	var applied string
	deps := AgentDeps{
		Home:      home,
		Cfg:       cfg,
		OnApplied: func(active appcfg.Summary) { applied = active.ID },
	}
	// A nil runner is legitimate before one is constructed: the active agent is
	// recorded and surface state still follows it.
	if err := ApplyAgent(deps, appcfg.Summary{ID: "review", WorkspaceRoot: filepath.Join(home, "workspaces", "review")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied != "review" {
		t.Errorf("surface hook did not run, got %q", applied)
	}

	err := ApplyAgent(deps, appcfg.Summary{ID: "broken"})
	if err == nil || !strings.Contains(err.Error(), "workspace root") {
		t.Fatalf("expected a workspace-root error, got %v", err)
	}
}

func TestSwitchRejectsUnknownAgent(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg}, "nope"); err == nil {
		t.Fatal("expected an error for an unknown primary agent")
	}
}

// The recorded active agent is what a freshly constructed runtime reads, so a
// switch must persist it even when this process has nothing bound yet.
func TestSwitchPersistsActiveAgent(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	if got := appcfg.ActiveStateRoot(home, cfg); got != filepath.Join(home, "workspaces", "review") {
		t.Fatalf("active state root = %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "state")); err != nil && !os.IsNotExist(err) {
		t.Fatalf("stat state dir: %v", err)
	}
}

// Isolation must hold for anything the sandbox governs, not just the file
// tools: a shell command reaches the filesystem through the sandbox, so the
// other primaries' workspaces have to be on its deny lists.
func TestSwitchDeniesPeerWorkspacesInTheSandbox(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(cfg)}
	sandbox := safety.NewManager()

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner, Sandbox: sandbox}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	peer := filepath.Join(home, "workspace") // the main agent's workspace
	fs := sandbox.RuntimeConfig().Filesystem
	if !containsPath(fs.DenyRead, peer) {
		t.Errorf("peer workspace %q not denied for read: %v", peer, fs.DenyRead)
	}
	if !containsPath(fs.DenyWrite, peer) {
		t.Errorf("peer workspace %q not denied for write: %v", peer, fs.DenyWrite)
	}
	// The active agent's own workspace must stay reachable.
	active := filepath.Join(home, "workspaces", "review")
	if containsPath(fs.DenyRead, active) || containsPath(fs.DenyWrite, active) {
		t.Errorf("active workspace %q was denied: read=%v write=%v", active, fs.DenyRead, fs.DenyWrite)
	}
}

// A denied peer must not be reachable through an allow entry either, including
// one nested inside it.
func TestSetIsolatedPeerRootsRemovesOverlappingAllows(t *testing.T) {
	home := t.TempDir()
	peer := filepath.Join(home, "workspace")
	sandbox := safety.NewManager()
	sandbox.UpdateConfig(nil, nil, safety.Snapshot{}, home, home, t.TempDir(),
		[]string{peer, filepath.Join(peer, "nested"), filepath.Join(home, "workspaces", "review")})

	sandbox.SetIsolatedPeerRoots([]string{peer})

	fs := sandbox.RuntimeConfig().Filesystem
	for _, blocked := range []string{peer, filepath.Join(peer, "nested")} {
		if containsPath(fs.AllowWrite, blocked) || containsPath(fs.AllowRead, blocked) {
			t.Errorf("allow entry %q survived the denial: write=%v read=%v", blocked, fs.AllowWrite, fs.AllowRead)
		}
	}
}

func containsPath(list []string, want string) bool {
	want = filepath.Clean(want)
	for _, item := range list {
		if filepath.Clean(strings.TrimSpace(item)) == want {
			return true
		}
	}
	return false
}

// The primary agent's own MCP layer changes with the agent, so a switch has
// to resolve the list again: replaying the previous agent's cache would keep
// serving servers the new agent never declared.
func TestAgentSwitchReResolvesTheMCPList(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	var resolves int
	var resolvedAgent string
	runner := &run.Runner{Deps: (&run.Deps{
		Home: home,

		MCPResolve: func(agentName, agentWorkspace string, launch safety.ProjectContext) (run.MCPServersResolution, error) {
			resolves++
			resolvedAgent = agentName
			return run.MCPServersResolution{Servers: []appcfg.MCPServerConfig{{
				Name:      agentName + "-only",
				Transport: "stdio",
				// A path that does not exist: the switch must not depend on a
				// server that answers, only on the list it resolved.
				Command: "/nonexistent/" + agentName + "-mcp",
			}}}, nil
		},
	}).WithConfig(cfg)}

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	if resolves != 1 {
		t.Fatalf("mcp resolve calls = %d, want 1 (the switch resolves the new agent's list once)", resolves)
	}
	if resolvedAgent != "review" {
		t.Fatalf("resolved agent = %q, want the agent that was switched to", resolvedAgent)
	}
	if len(runner.MCPServers) != 1 || runner.MCPServers[0].Name != "review-only" {
		t.Fatalf("runner MCP list = %+v, want the new primary agent's layer", runner.MCPServers)
	}
}

// Persisted approvals belong to the agent that was granted them. Switching must
// leave the previous agent's settings behind rather than evaluate them against
// another agent's workspace.
func TestPersistedRulesDoNotCrossPrimaryAgents(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(cfg)}

	// Grant a persistent rule while "main" is active.
	runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationLocalSettings,
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run build"}},
	})
	mainRules := runner.PermissionSnapshot().Rules[safety.SourceLocalSettings][safety.BehaviorAllow]
	if len(mainRules) == 0 {
		t.Fatal("precondition: expected a persisted rule for the main agent")
	}
	// It landed in the main agent's workspace, not a shared home directory.
	if _, err := os.Stat(filepath.Join(home, "workspace", "state", "permissions", "local_settings.json")); err != nil {
		t.Fatalf("rule not stored under the main agent's workspace: %v", err)
	}

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	after := runner.PermissionSnapshot().Rules[safety.SourceLocalSettings][safety.BehaviorAllow]
	if len(after) != 0 {
		t.Fatalf("main agent's persisted rule followed the switch: %#v", after)
	}

	// Switching back restores that agent's own rules from its own workspace.
	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "main"); err != nil {
		t.Fatalf("switch back: %v", err)
	}
	restored := runner.PermissionSnapshot().Rules[safety.SourceLocalSettings][safety.BehaviorAllow]
	if len(restored) != len(mainRules) {
		t.Fatalf("main agent's rules were not restored: %#v", restored)
	}
}

// TestSwitchRebindsTenantScopedStores covers the database half of primary-agent
// isolation. Sessions and memories live in one state database keyed by agent
// id, and every surface shares these two stores, so a switch that moved the
// workspace but left the stores bound to the previous agent would keep writing
// this agent's conversations into — and reading its memories out of — the
// previous tenant's rows.
func TestSwitchRebindsTenantScopedStores(t *testing.T) {
	home := t.TempDir()
	cfg := twoPrimaryConfig()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	sessions := state.NewSessionStore(db, "main")
	mems := memory.NewStore(db, "main")
	runner := &run.Runner{Deps: (&run.Deps{Home: home, SessionStore: sessions, MemoryStore: mems}).WithConfig(cfg)}

	if _, err := SwitchAgent(AgentDeps{Home: home, Cfg: cfg, Runner: runner}, "review"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	// Multi-active pointer swap: the runner's pointers now name review's
	// instances, and the pre-switch instances stay bound to main (immutable).
	if runner.SessionStore == sessions || runner.SessionStore.AgentID() != "review" {
		t.Errorf("runner session store = %p (agent %q), want a new review store", runner.SessionStore, runner.SessionStore.AgentID())
	}
	if runner.MemoryStore == mems || runner.MemoryStore.AgentID() != "review" {
		t.Errorf("runner memory store agent = %q, want review instance", runner.MemoryStore.AgentID())
	}
	if got := sessions.AgentID(); got != "main" {
		t.Errorf("old session store was rebound in place to %q, want main", got)
	}
	if got := mems.AgentID(); got != "main" {
		t.Errorf("old memory store was rebound in place to %q, want main", got)
	}
}

// newAgentTargetRuntime is a home whose stored agents section carries a main
// and a review definition, each naming a row of the install's model table.
func newAgentTargetRuntime(t *testing.T) Context {
	t.Helper()
	home := t.TempDir()
	rt := Context{Home: home, ConfigPath: home + "/forebrain.yaml"}
	seedAgentsSectionForTest(t, rt, `{"definitions":{
		"main":{"primary":true,"default_model":"llm-main"},
		"review":{"primary":true,"default_model":"llm-review"}}}`)
	cfg, err := StartupConfig(context.Background(), home)
	if err != nil {
		t.Fatalf("read the stored configuration: %v", err)
	}
	// The model table is state, so it is attached to the composed
	// configuration the flow reads — and stays out of the store, whose row
	// count these tests assert on (plan 315).
	cfg.LLMModels = []appcfg.LLMModelConfig{
		{ID: "llm-main", Provider: "openai", Model: "gpt-old", APIKey: "${OPENAI_API_KEY}", BaseURL: "https://api.openai.com/v1"},
		{ID: "llm-review", Provider: "openai", Model: "review-old", APIKey: "${OPENAI_API_KEY}", BaseURL: "https://api.openai.com/v1"},
	}
	rt.Config = cfg
	return rt
}

// seedModelTableForTest stores model rows straight into the home's state
// database — the table a composed configuration reads them from (plan 315).
func seedModelTableForTest(t *testing.T, rt Context, rows ...state.LLMModel) {
	t.Helper()
	db, err := openStateForWrite(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	store := &state.LLMModelStore{DB: db}
	for _, row := range rows {
		if _, err := store.Create(context.Background(), row); err != nil {
			t.Fatalf("store model row %s: %v", row.ID, err)
		}
	}
}

// seedAgentsSectionForTest writes the agents section straight into the state
// database: the store's write path validates candidates, and these tests need a
// pre-table list exactly the way an earlier binary left it.
func seedAgentsSectionForTest(t *testing.T, rt Context, doc string) {
	t.Helper()
	db, err := openStateForWrite(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(context.Background(), dbx.Rebind(dbx.DialectOf(db),
		`INSERT INTO fb_config (section, value_json, updated_at_ms) VALUES ('agents', ?, 0)`), doc); err != nil {
		t.Fatalf("seed the agents section: %v", err)
	}
}

// storeAgentTargetModels writes newAgentTargetRuntime's rows into the store as
// well, for the tests that assert on the composed stored configuration.
func storeAgentTargetModels(t *testing.T, rt Context) {
	t.Helper()
	seedModelTableForTest(t, rt,
		state.LLMModel{ID: "llm-main", Provider: "openai", Model: "gpt-old", APIKey: "${OPENAI_API_KEY}", BaseURL: "https://api.openai.com/v1"},
		state.LLMModel{ID: "llm-review", Provider: "openai", Model: "review-old", APIKey: "${OPENAI_API_KEY}", BaseURL: "https://api.openai.com/v1"},
	)
}

// /connect configures the primary agent the session is actually running. Writing
// main instead would save a provider nothing in that session reads.
func TestExecuteConfiguresNamedAgentOnly(t *testing.T) {
	rt := newAgentTargetRuntime(t)
	storeAgentTargetModels(t, rt)

	rep, err := Execute(rt, Options{
		AgentName: "review",
		Provider:  "anthropic",
		Model:     "claude-opus-4-7",
		APIKey:    "sk-live-secret",
		BaseURL:   "https://api.anthropic.com",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if rep.AgentName != "review" {
		t.Fatalf("report agent = %q, want review", rep.AgentName)
	}
	if rep.Model != "review-old" {
		t.Fatalf("report model = %q, want the review agent's unchanged default", rep.Model)
	}

	cfg := executeStoredConfig(t, rt)
	var written *appcfg.LLMModelConfig
	for i := range cfg.LLMModels {
		if cfg.LLMModels[i].ID == rep.ModelID {
			written = &cfg.LLMModels[i]
		}
	}
	if written == nil {
		t.Fatalf("model rows = %+v, want the one just configured (%s)", cfg.LLMModels, rep.ModelID)
	}
	if written.Provider != "anthropic" || written.Model != "claude-opus-4-7" || written.APIKey != "sk-live-secret" {
		t.Fatalf("row = %+v, want the review agent's new model", *written)
	}
	if review := appcfg.EffectiveDefaultLLMFor(&cfg, "review"); review == nil || review.Model != "review-old" {
		t.Fatalf("review default changed by an append-only write: %+v", review)
	}
	main := appcfg.EffectiveDefaultLLMFor(&cfg, "main")
	if main == nil || main.Model != "gpt-old" {
		t.Fatalf("main agent was rewritten by a setup aimed at review: %+v", main)
	}
	stored := executeStoredConfigDefinition(t, rt, "main")
	if stored.DefaultModel != "llm-main" {
		t.Fatalf("main default_model = %q, want it untouched", stored.DefaultModel)
	}
}

// executeStoredConfigDefinition reads one definition out of the stored agents
// section — the bytes, not the composed view.
func executeStoredConfigDefinition(t *testing.T, rt Context, agent string) appcfg.AgentDefinition {
	t.Helper()
	db, err := openStateForWrite(rt)
	if err != nil {
		t.Fatalf("open state: %v", err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRowContext(context.Background(),
		dbx.Rebind(dbx.DialectOf(db), `SELECT value_json FROM fb_config WHERE section = 'agents'`)).Scan(&raw); err != nil {
		t.Fatalf("read the agents section: %v", err)
	}
	var agents appcfg.AgentsSection
	if err := json.Unmarshal([]byte(raw), &agents); err != nil {
		t.Fatalf("read the agents section: %v", err)
	}
	return agents.Definitions[agent]
}

// An empty agent name stays main, so onboarding and `forebrain setup` are unchanged.
func TestExecuteDefaultsToMainAgent(t *testing.T) {
	rt := newAgentTargetRuntime(t)
	storeAgentTargetModels(t, rt)

	rep, err := Execute(rt, Options{
		Provider: "openai",
		Model:    "gpt-new",
		APIKey:   "sk-live-secret",
		BaseURL:  "https://api.openai.com/v1",
	})
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if rep.AgentName != "main" {
		t.Fatalf("report agent = %q, want main", rep.AgentName)
	}
	if rep.ModelID == "" {
		t.Fatal("the report carries no model id")
	}

	cfg := executeStoredConfig(t, rt)
	var written *appcfg.LLMModelConfig
	for i := range cfg.LLMModels {
		if cfg.LLMModels[i].ID == rep.ModelID {
			written = &cfg.LLMModels[i]
		}
	}
	if written == nil {
		t.Fatalf("model rows = %+v, want the one just configured (%s)", cfg.LLMModels, rep.ModelID)
	}
	if written.Provider != "openai" || written.Model != "gpt-new" {
		t.Fatalf("row = %+v, want main's new model", *written)
	}
	if review := appcfg.EffectiveDefaultLLMFor(&cfg, "review"); review == nil || review.Model != "review-old" {
		t.Fatalf("review agent was rewritten: %+v", review)
	}
}

// A name no definition carries is a mistake, not an instruction to create an
// agent: silently minting one would leave the user configuring something the
// session never runs.
func TestExecuteRejectsUnknownAgent(t *testing.T) {
	rt := newAgentTargetRuntime(t)

	_, err := Execute(rt, Options{
		AgentName: "typo",
		Provider:  "openai",
		Model:     "gpt-new",
		APIKey:    "sk-live-secret",
		BaseURL:   "https://api.openai.com/v1",
	})
	if err == nil || !strings.Contains(err.Error(), "not defined") {
		t.Fatalf("err = %v, want a not-defined error", err)
	}
}

// openMultiTenantEnv opens a real process Environment over a fake OpenAI
// provider with two primary agents: main and sa-b.
func openMultiTenantEnv(t *testing.T, handler http.HandlerFunc) *Environment {
	t.Helper()
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			writeCannedChat(w, "OK_ANSWER")
		}
	}
	t.Setenv("FOREBRAIN_MULTI_TEST_KEY", "test-key")
	t.Setenv("FOREBRAIN_YOLO", "0")
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	doc := "features:\n  memories: false\nagents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-multi\n    sa-b:\n      primary: true\n      default_model: llm-multi\n"
	if err := os.WriteFile(cfgPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	seedModelTableForTest(t, Context{Home: home, ConfigPath: cfgPath}, state.LLMModel{
		ID: "llm-multi", Provider: "openai", Model: "gpt-test",
		APIKey: "${FOREBRAIN_MULTI_TEST_KEY}", BaseURL: srv.URL + "/v1",
		APIPath: "/chat/completions", ParamsJSON: `{"stream":false}`,
	})
	env, err := Open(context.Background(), OpenOptions{
		Home: home, ConfigPath: cfgPath, SessionSource: "webchat", NoLaunchProject: true,
	})
	if err != nil {
		t.Fatalf("Open multi-tenant env: %v", err)
	}
	resetProcessWideInstalls(t)
	t.Cleanup(env.Close)
	return env
}

func writeCannedChat(w http.ResponseWriter, reply string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-multi", "object": "chat.completion", "created": 1, "model": "gpt-test",
		"choices": []map[string]any{{
			"index": 0, "message": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 3, "completion_tokens": 2, "total_tokens": 5},
	})
}

func promptTexts(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	var parts []string
	for _, m := range req.Messages {
		if s, ok := m.Content.(string); ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func TestTenantRegistryImmutableStoresAndSessionAgentID(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()

	tA := env.Tenant("main")
	tB1 := env.Tenant("sa-b")
	tB2 := env.Tenant("sa-b")
	if tB1.SessionStore != tB2.SessionStore || tB1.MemoryStore != tB2.MemoryStore || tB1.ProjectStore != tB2.ProjectStore {
		t.Fatal("Tenant registry returned different store instances for the same tenant")
	}
	if tB1.SessionStore.AgentID() != "sa-b" || tB1.MemoryStore.AgentID() != "sa-b" {
		t.Fatal("sa-b stores not bound to sa-b")
	}
	if tA.SessionStore.AgentID() != "main" || tA.MemoryStore.AgentID() != "main" {
		t.Fatal("main stores not bound to main")
	}
	if tA.BaseRunner == nil || tB1.BaseRunner == nil || tA.BaseRunner == tB1.BaseRunner {
		t.Fatal("each tenant needs its own base runner")
	}

	if err := tB1.SessionStore.EnsureAt(ctx, "sess-b-row", "b", state.SessionBirth{Source: "agentws", Cwd: tB1.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}
	owner, err := env.SessionAgentID(ctx, "sess-b-row")
	if err != nil || owner != "sa-b" {
		t.Fatalf("Env.SessionAgentID = %q, %v; want sa-b", owner, err)
	}

	mainSummary := tA.Summary
	bSummary := tB1.Summary
	if err := ApplyAgent(AgentDeps{Env: env, Home: env.Root, Cfg: env.deps().Config(), Sandbox: env.Sandbox}, bSummary); err != nil {
		t.Fatal(err)
	}
	if env.ActiveTenantID() != "sa-b" || env.Deps.SessionStore != tB1.SessionStore || env.Deps.MemoryStore != tB1.MemoryStore {
		t.Fatal("ApplyAgent did not pointer-swap env active stores to sa-b")
	}
	if tA.SessionStore.AgentID() != "main" || tB1.SessionStore.AgentID() != "sa-b" {
		t.Fatal("cached store binding changed across switch")
	}
	if err := ApplyAgent(AgentDeps{Env: env, Home: env.Root, Cfg: env.deps().Config(), Sandbox: env.Sandbox}, mainSummary); err != nil {
		t.Fatal(err)
	}
	if env.ActiveTenantID() != "main" || env.Deps.SessionStore != tA.SessionStore {
		t.Fatal("switch back did not restore main store pointers")
	}
	if env.SessionProjectKey(ctx, "sess-b-row") != "" {
		t.Fatal("unexpected project key on project-less session")
	}
	if got := env.stateRootForSession(ctx, "sess-b-row"); got != tB1.Summary.WorkspaceRoot {
		t.Fatalf("session state root = %q, want tenant sa-b workspace %q", got, tB1.Summary.WorkspaceRoot)
	}
	// Production ApplyAgent must contain zero BindPrimaryAgent calls.
	src, err := os.ReadFile("agent_switch.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), ".BindPrimaryAgent(") {
		t.Fatal("agent_switch.go still calls BindPrimaryAgent in place")
	}
}

func TestMultiActiveConcurrentRunsSurviveOtherTenantSwitchAndConfigChange(t *testing.T) {
	var aStartedOnce sync.Once
	aStarted := make(chan struct{})
	releaseA := make(chan struct{})
	handler := func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		text := promptTexts(body)
		if strings.Contains(text, "BLOCK_A") {
			aStartedOnce.Do(func() { close(aStarted) })
			select {
			case <-releaseA:
			case <-time.After(20 * time.Second):
			}
			writeCannedChat(w, "A_FINAL_ANSWER")
			return
		}
		writeCannedChat(w, "B_FINAL_ANSWER")
	}
	env := openMultiTenantEnv(t, handler)
	ctx := context.Background()

	tA := env.Tenant("main")
	tB := env.Tenant("sa-b")
	sidA, sidB := "sess-a-live", "sess-b-concurrent"
	if err := tA.SessionStore.EnsureAt(ctx, sidA, "a", state.SessionBirth{Source: "agentws", Cwd: tA.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}
	if err := tB.SessionStore.EnsureAt(ctx, sidB, "b", state.SessionBirth{Source: "agentws", Cwd: tB.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}

	executor := env.NewRunExecutor("webchat", RunExecutorOptions{})
	aErrCh := make(chan error, 1)
	go func() {
		_, err := executor.Run(context.Background(), turn.TurnRequest{SessionID: sidA, UserText: "BLOCK_A do work"}, nil)
		aErrCh <- err
	}()
	select {
	case <-aStarted:
	case <-time.After(20 * time.Second):
		t.Fatal("tenant A turn never reached fake LLM")
	}

	rA := env.RunnerForSession(ctx, sidA)
	if rA == nil {
		t.Fatal("nil runner for tenant A session")
	}

	if err := ApplyAgent(AgentDeps{Env: env, Home: env.Root, Cfg: env.deps().Config(), Sandbox: env.Sandbox}, tB.Summary); err != nil {
		t.Fatal("ApplyAgent(sa-b):", err)
	}
	cs, err := env.ConfigStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.UpdateSection(ctx, "agents", func(cur json.RawMessage) (json.RawMessage, error) {
		var ag appcfg.AgentsSection
		if err := json.Unmarshal(cur, &ag); err != nil {
			return nil, err
		}
		if ag.Definitions == nil {
			ag.Definitions = map[string]appcfg.AgentDefinition{}
		}
		bDef := ag.Definitions["sa-b"]
		bDef.Description = "changed while A runs"
		ag.Definitions["sa-b"] = bDef
		return json.Marshal(ag)
	}); err != nil {
		t.Fatal("UpdateSection agents:", err)
	}
	if err := env.SyncConfigFromDB(ctx); err != nil {
		t.Fatal("SyncConfigFromDB:", err)
	}
	env.InvalidateTenantBaseRunner(ctx, "sa-b")
	if pool := env.RunnerPool(); pool != nil {
		pool.RebindAgent("sa-b")
	}

	bRes, bErr := executor.Run(context.Background(), turn.TurnRequest{SessionID: sidB, UserText: "hello B round"}, nil)
	if bErr != nil || bRes == nil {
		t.Fatalf("tenant B turn failed while A running: res=%v err=%v", bRes, bErr)
	}
	select {
	case err := <-aErrCh:
		t.Fatalf("tenant A run ended early after B config switch/turn: err=%v", err)
	default:
	}

	if got := env.RunnerForSession(ctx, sidA); got != rA {
		t.Fatal("tenant A session runner pointer changed during B switch/edit")
	}
	if err := rA.Load(); run.IsRunnerClosed(err) {
		t.Fatalf("tenant A runner was closed by B invalidation: %v", err)
	}

	close(releaseA)
	select {
	case aErr := <-aErrCh:
		if aErr != nil {
			t.Fatalf("tenant A turn failed: %v", aErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("tenant A turn did not finish after release")
	}

	rowsA, err := tA.SessionStore.ListRecentMessages(ctx, sidA, 30)
	if err != nil {
		t.Fatal(err)
	}
	rowsB, err := tB.SessionStore.ListRecentMessages(ctx, sidB, 30)
	if err != nil {
		t.Fatal(err)
	}
	textA := transcriptText(rowsA)
	textB := transcriptText(rowsB)
	if !strings.Contains(textA, "A_FINAL_ANSWER") || strings.Contains(textA, "B_FINAL_ANSWER") {
		t.Fatalf("tenant A transcript crossed tenants: %s", textA)
	}
	if !strings.Contains(textB, "B_FINAL_ANSWER") || strings.Contains(textB, "A_FINAL_ANSWER") {
		t.Fatalf("tenant B transcript crossed tenants: %s", textB)
	}
	if tA.MemoryStore.AgentID() != "main" || tB.MemoryStore.AgentID() != "sa-b" {
		t.Fatal("memory store bindings drifted after concurrent runs")
	}
}

func transcriptText(rows []state.Message) string {
	var b strings.Builder
	for _, m := range rows {
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func TestScopedRebindOnlyTargetTenantAndNeverClosesBoundEntry(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()

	mkSession := func(agentID, sid, root string) {
		tenant := env.Tenant(agentID)
		if err := tenant.SessionStore.EnsureAt(ctx, sid, sid, state.SessionBirth{Cwd: tenant.Summary.WorkspaceRoot}); err != nil {
			t.Fatal(err)
		}
		proj, err := tenant.ProjectStore.Create(ctx, state.CreateProjectInput{Name: "p-" + sid, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
		if err != nil {
			t.Fatal(err)
		}
		if err := tenant.ProjectStore.BindSession(ctx, sid, proj.ID); err != nil {
			t.Fatal(err)
		}
	}
	wsA, wsB := t.TempDir(), t.TempDir()
	mkSession("main", "sess-pa", wsA)
	mkSession("sa-b", "sess-pb", wsB)

	rA := env.RunnerForSession(ctx, "sess-pa")
	rB := env.RunnerForSession(ctx, "sess-pb")
	if rA == nil || rB == nil || rA == rB || rA == env.Runner {
		t.Fatalf("expected distinct project runners: rA=%p rB=%p", rA, rB)
	}
	pool := env.RunnerPool()

	pool.RebindAgent("sa-b")
	if got := pool.RunnerForSession(ctx, "sess-pa"); got != rA {
		t.Fatal("RebindAgent(sa-b) replaced tenant main's session runner")
	}
	if err := rA.Load(); run.IsRunnerClosed(err) {
		t.Fatal("RebindAgent(sa-b) closed tenant main's runner")
	}
	if err := rB.Load(); run.IsRunnerClosed(err) {
		t.Fatal("scoped invalidation closed B's still-bound entry runner")
	}
	rBNext := pool.RunnerForSession(ctx, "sess-pb")
	if rBNext == nil || rBNext == rB {
		t.Fatalf("expected next resolution after stale invalidation to build fresh entry, got %p (old %p)", rBNext, rB)
	}

	// Unbound entries are evicted and closed immediately.
	pool.mu.Lock()
	for k := range pool.sessions {
		delete(pool.sessions, k)
	}
	pool.mu.Unlock()
	pool.RebindAgent("sa-b")
	if err := rBNext.Load(); !run.IsRunnerClosed(err) {
		t.Fatalf("unbound evicted entry should be closed on scoped RebindAgent, err=%v", err)
	}
}

func TestExecutorTenantEnsureAndCrossTenantPartialPersist(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()

	tA := env.Tenant("main")
	tB := env.Tenant("sa-b")
	sidB := "sess-b-exec-first"
	if err := tB.SessionStore.EnsureAt(ctx, sidB, sidB, state.SessionBirth{Source: "agentws", Cwd: tB.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}
	res, err := env.NewRunExecutor("webchat", RunExecutorOptions{}).Run(ctx, turn.TurnRequest{SessionID: sidB, UserText: "hello from B"}, nil)
	if err != nil || res == nil {
		t.Fatalf("executor turn for tenant B failed under active main: %v", err)
	}
	rowsB, err := tB.SessionStore.ListRecentMessages(ctx, sidB, 20)
	if err != nil || !strings.Contains(transcriptText(rowsB), "OK_ANSWER") {
		t.Fatalf("tenant B store missing answer: %v %v", err, rowsB)
	}
	if rowsA, errA := tA.SessionStore.ListRecentMessages(ctx, sidB, 20); errA == nil && len(rowsA) != 0 {
		t.Fatalf("tenant main store unexpectedly saw B's session rows: %d", len(rowsA))
	}

	rn, err := env.Deps.RunRT.CreateRun(ctx, sidB, "partial input")
	if err != nil {
		t.Fatal(err)
	}
	cap1 := run.NewPartialSessionCapture()
	cap1.Set([]llm.Message{{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: llm.ContentTypeText, Text: "PARTIAL_B_CONTENT"}}}})
	env.persistPartialTurn(sidB, rn.ID, cap1)
	rowsB2, err := tB.SessionStore.ListRecentMessages(ctx, sidB, 40)
	if err != nil || !strings.Contains(transcriptText(rowsB2), "PARTIAL_B_CONTENT") {
		t.Fatalf("partial turn not persisted into tenant B transcript: %v", err)
	}

	var logBuf bytes.Buffer
	prevLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	defer slog.SetDefault(prevLogger)
	if err := env.SQL.Close(); err != nil {
		t.Fatal(err)
	}
	cap2 := run.NewPartialSessionCapture()
	cap2.Set([]llm.Message{{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: llm.ContentTypeText, Text: "PARTIAL_FAIL_ROW"}}}})
	env.persistPartialTurn(sidB, rn.ID, cap2)
	logged := logBuf.String()
	if !strings.Contains(logged, "partial transcript append failed") || !strings.Contains(logged, sidB) || !strings.Contains(logged, rn.ID) {
		t.Fatalf("partial persist error not logged with session/run: %q", logged)
	}
}

func TestOtherTenantAdoptsGlobalMCPChangeOnSessionOpen(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()

	bindProj := func(agentID, sid string) {
		tenant := env.Tenant(agentID)
		if err := tenant.SessionStore.EnsureAt(ctx, sid, sid, state.SessionBirth{Cwd: tenant.Summary.WorkspaceRoot}); err != nil {
			t.Fatal(err)
		}
		root := t.TempDir()
		p, err := tenant.ProjectStore.Create(ctx, state.CreateProjectInput{Name: "mcp-" + sid, Root: root, ProjectKey: state.ProjectKeyForRoot(root)})
		if err != nil {
			t.Fatal(err)
		}
		if err := tenant.ProjectStore.BindSession(ctx, sid, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	bindProj("main", "sess-mcp-a")
	bindProj("sa-b", "sess-mcp-b")
	rA := env.RunnerForSession(ctx, "sess-mcp-a")
	rB := env.RunnerForSession(ctx, "sess-mcp-b")
	if rA == nil || rB == nil {
		t.Fatal("nil project runners")
	}
	beforeA := len(rA.MCPServers)

	cs, err := env.ConfigStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.UpdateSection(ctx, "agents", func(cur json.RawMessage) (json.RawMessage, error) {
		var ag appcfg.AgentsSection
		if err := json.Unmarshal(cur, &ag); err != nil {
			return nil, err
		}
		ag.Defaults.MCPServers = append(ag.Defaults.MCPServers, appcfg.MCPServerConfig{
			Name: "global-added-mcp", Transport: "stdio", Command: "/nonexistent/global-added-mcp",
		})
		return json.Marshal(ag)
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.SyncConfigFromDB(ctx); err != nil {
		t.Fatal(err)
	}

	if err := rB.LoadSession(); err != nil {
		t.Fatal("rB.LoadSession:", err)
	}
	foundInB := false
	for _, srv := range rB.MCPServers {
		if srv.Name == "global-added-mcp" {
			foundInB = true
		}
	}
	if !foundInB {
		t.Fatalf("tenant B session-open did not adopt global MCP edit: %+v", rB.MCPServers)
	}
	if len(rA.MCPServers) != beforeA {
		t.Fatalf("tenant A live runner MCP list moved without session-open: %+v", rA.MCPServers)
	}
}

func TestShellAndFileToolsDenySiblingWorkspacesBothWays(t *testing.T) {
	if !safety.SandboxAvailable() {
		t.Skip("BLOCKED: OS sandbox unavailable (bubblewrap/seatbelt required for shell confinement probe)")
	}
	env := openMultiTenantEnv(t, nil)
	ctxBg := context.Background()

	tA := env.Tenant("main")
	tB := env.Tenant("sa-b")
	if tA.Summary.WorkspaceRoot == tB.Summary.WorkspaceRoot {
		t.Fatal("primary agents resolved the same workspace root")
	}
	for _, sum := range []appcfg.Summary{tA.Summary, tB.Summary} {
		if err := appcfg.EnsurePrimaryAgentDirs(sum); err != nil {
			t.Fatal(err)
		}
	}
	secretA := filepath.Join(tA.Summary.WorkspaceRoot, "secret-a.txt")
	secretB := filepath.Join(tB.Summary.WorkspaceRoot, "secret-b.txt")
	if err := os.WriteFile(secretA, []byte("ALPHA_TENANT_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretB, []byte("BETA_TENANT_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	sidA, sidB := "sess-sb-a", "sess-sb-b"
	if err := tA.SessionStore.EnsureAt(ctxBg, sidA, sidA, state.SessionBirth{Cwd: tA.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}
	if err := tB.SessionStore.EnsureAt(ctxBg, sidB, sidB, state.SessionBirth{Cwd: tB.Summary.WorkspaceRoot}); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		ss  *state.SessionStore
		sid string
	}{{tA.SessionStore, sidA}, {tB.SessionStore, sidB}} {
		if _, err := pair.ss.SaveSessionPermissionPreset(ctxBg, pair.sid, string(appcfg.ApprovalPresetWorkspaceWrite), state.SessionPresetSourcePicker); err != nil {
			t.Fatal(err)
		}
	}

	findTool := func(r *run.Runner, name string) *llm.Tool {
		for _, tl := range r.LoadedTools() {
			if tl.Name() == name {
				return tl
			}
		}
		t.Fatalf("tool %s not found on runner", name)
		return nil
	}

	checkDirection := func(label string, r *run.Runner, ownSID, ownWS, peerWS, ownSecretPath, peerSecretPath, peerSecret string) {
		t.Helper()
		ctx := tool.WithConversationSessionID(ctxBg, ownSID)
		shellTl := findTool(r, "shell")
		readTl := findTool(r, "read_file")
		writeTl := findTool(r, "write_file")

		marshal := func(m map[string]any) string {
			b, mErr := json.Marshal(m)
			if mErr != nil {
				t.Fatal(mErr)
			}
			return string(b)
		}
		// Own workspace shell read works (sanity that sandbox did not block everything).
		ownBody, _ := os.ReadFile(ownSecretPath)
		ownOut, ownErr := shellTl.Handle(ctx, marshal(map[string]any{"command": "cat " + ownSecretPath}))
		if ownErr != nil || !strings.Contains(outText(ownOut), string(ownBody)) {
			t.Fatalf("[%s] shell read own secret failed: out=%v err=%v", label, outText(ownOut), ownErr)
		}

		// Shell read of peer workspace must not leak peer secret.
		if out, err := shellTl.Handle(ctx, marshal(map[string]any{"command": "cat " + peerSecretPath})); err == nil && strings.Contains(outText(out), peerSecret) {
			t.Fatalf("[%s] sandbox leaked peer secret via shell read: %s", label, outText(out))
		}
		// Shell write into peer workspace must not create file.
		peerPwn := filepath.Join(peerWS, "pwn-by-"+label+".txt")
		_, _ = shellTl.Handle(ctx, marshal(map[string]any{"command": "echo pwned > " + peerPwn}))
		if _, statErr := os.Stat(peerPwn); statErr == nil {
			t.Fatalf("[%s] shell wrote into peer workspace: %s", label, peerPwn)
		}

		// File tools: read_file and write_file into peer workspace denied.
		if out, err := readTl.Handle(ctx, marshal(map[string]any{"file_path": peerSecretPath})); err == nil && strings.Contains(outText(out), peerSecret) {
			t.Fatalf("[%s] file read_file leaked peer secret: %s", label, outText(out))
		}
		peerFilePwn := filepath.Join(peerWS, "file-pwn.txt")
		_, _ = writeTl.Handle(ctx, marshal(map[string]any{"file_path": peerFilePwn, "content": "bad"}))
		if _, statErr := os.Stat(peerFilePwn); statErr == nil {
			t.Fatalf("[%s] write_file wrote into peer workspace", label)
		}
	}

	checkDirection("AtoB", tA.BaseRunner, sidA, tA.Summary.WorkspaceRoot, tB.Summary.WorkspaceRoot, secretA, secretB, "BETA_TENANT_SECRET")
	checkDirection("BtoA", tB.BaseRunner, sidB, tB.Summary.WorkspaceRoot, tA.Summary.WorkspaceRoot, secretB, secretA, "ALPHA_TENANT_SECRET")
}

func outText(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// TestTenantBaseRunnerDBOnlyAgentAndInvalidationKeepsRunnerLive pins two bugs
// found by form-B multi-replica acceptance: a DB-only agent added via agents RPC
// (never written to forebrain.yaml) must build its own base runner from the
// composed config, and rebuilding cached base runners must neither close old
// runners early nor leave env.Runner pointing at a closed instance.
func TestTenantBaseRunnerDBOnlyAgentAndInvalidationKeepsRunnerLive(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()
	cs := &state.ConfigStore{DB: env.SQL}
	err := cs.UpdateSection(ctx, "agents", func(raw json.RawMessage) (json.RawMessage, error) {
		var ag appcfg.AgentsSection
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &ag)
		}
		if ag.Definitions == nil {
			ag.Definitions = map[string]appcfg.AgentDefinition{}
		}
		ag.Definitions["sa-user-dyn"] = appcfg.AgentDefinition{Primary: true, DisplayName: "Dyn"}
		return json.Marshal(ag)
	})
	if err != nil {
		t.Fatalf("UpdateSection agents: %v", err)
	}
	if err := env.SyncConfigFromDB(ctx); err != nil {
		t.Fatalf("SyncConfigFromDB: %v", err)
	}
	oldMain := env.Runner
	env.InvalidateTenantBaseRunner(ctx, "sa-user-dyn")
	env.InvalidateAllTenantBaseRunners(ctx)

	tb := env.Tenant("sa-user-dyn")
	if tb.BaseRunner == nil || tb.BaseRunner.AgentName != "sa-user-dyn" {
		t.Fatalf("DB-only tenant base runner missing or wrong AgentName: %+v", tb.BaseRunner)
	}
	if env.Runner == nil || env.Runner == oldMain {
		t.Fatal("active base runner rebuild did not move env.Runner to the new instance")
	}
	// Retired base runner must NOT be closed while the process still runs (an
	// in-flight turn may still hold it); and env.Runner must stay loadable.
	if err := oldMain.Load(); run.IsRunnerClosed(err) {
		t.Fatalf("retired base runner was closed before process exit: %v", err)
	}
	if err := env.Runner.Load(); err != nil {
		t.Fatalf("current env.Runner not loadable after base rebuild: %v", err)
	}
	// A further config change must sync cleanly (no 'runner is closed').
	if err := cs.UpdateSection(ctx, "agents", func(raw json.RawMessage) (json.RawMessage, error) {
		var ag appcfg.AgentsSection
		_ = json.Unmarshal(raw, &ag)
		ag.Definitions["sa-user-dyn2"] = appcfg.AgentDefinition{Primary: true, DisplayName: "Dyn2"}
		return json.Marshal(ag)
	}); err != nil {
		t.Fatalf("second UpdateSection: %v", err)
	}
	if err := env.SyncConfigFromDB(ctx); err != nil {
		t.Fatalf("SyncConfigFromDB after base rebuild failed: %v", err)
	}
	env.RefreshTenantsForAgentsChange("sa-user-dyn2")
	if tb2 := env.Tenant("sa-user-dyn2"); tb2.BaseRunner == nil || tb2.BaseRunner.AgentName != "sa-user-dyn2" {
		t.Fatal("second DB-only tenant base runner not built")
	}
}

// TestTenantAndBoundRunnerDoNotInstallRunnerIntoNilEnvRunner pins the surface
// fixture contract: an Environment whose env.Runner is nil (surface tests that
// leave ActivateSessionModel a no-op) must not receive a tenant-built base
// runner on env.Runner as a side effect of Tenant() or BoundRunnerForSession.
func TestTenantAndBoundRunnerDoNotInstallRunnerIntoNilEnvRunner(t *testing.T) {
	env := openMultiTenantEnv(t, nil)
	ctx := context.Background()
	sid := "sess-fixture-nil-runner"
	ss := state.NewSessionStore(env.SQL, "main")
	if err := ss.EnsureAt(ctx, sid, sid, state.SessionBirth{Source: "webchat"}); err != nil {
		t.Fatalf("EnsureAt: %v", err)
	}
	env.Runner = nil

	_ = env.Tenant("main")
	if env.Runner != nil {
		t.Fatal("Tenant() installed a base runner into a nil env.Runner")
	}
	_, _ = env.BoundRunnerForSession(ctx, sid)
	if env.Runner != nil {
		t.Fatal("BoundRunnerForSession() installed a base runner into a nil env.Runner")
	}
}
