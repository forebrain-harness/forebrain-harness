package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
)

// The gateway reports permissions but never changes them: the preset picker is
// a terminal surface, and every rule-editing subcommand was removed with it.
func TestHandlePermissionsSlashReportsButDoesNotMutate(t *testing.T) {
	home := t.TempDir()
	s := &Server{
		Home:   home,
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}

	statusReply, handled := s.HandlePermissionsSlash("s1", "webchat", nil)
	require.True(t, handled)
	require.Contains(t, statusReply, "Forebrain Harness asks before going further")
	require.Contains(t, statusReply, "No allow, deny or ask rules refine it.")

	for _, args := range [][]string{
		{"mode", "status"},
		{"mode", "never", "session"},
		{"allow", "Bash", "go test ./...", "session"},
		{"audit"},
	} {
		reply, handled := s.HandlePermissionsSlash("s1", "webchat", args)
		require.True(t, handled, args)
		require.Contains(t, reply, "/permissions explain <tool> [input]", args)
	}
	require.Equal(t, safety.ModeOnRequest, s.Runner.PermissionSnapshotForSession("s1").Mode)
}

func TestHandleContextSlashStatsUsesRunnerStateRoot(t *testing.T) {
	root := t.TempDir()
	tool.ResetCompressors()
	t.Cleanup(tool.ResetCompressors)

	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	// The history is a table of the state database, which the runner hands the
	// /context report: there is no file under the state root to write.
	store, err := state.OpenOutputHistory(context.Background(), db, root)
	require.NoError(t, err)
	_, err = store.Save(state.Entry{
		Kind:          state.KindMCP,
		OriginalBytes: 8192,
		FilteredBytes: 2048,
		SavedTokens:   200,
		CapabilityID:  tool.MCPCapabilityTOON,
	})
	require.NoError(t, err)

	s := &Server{Sessions: sessions, Runner: &run.Runner{Deps: &run.Deps{WorkspaceRoot: root, SessionStore: sessions}}}
	reply, handled := s.HandleContextSlash(context.Background(), "s1", "webchat", nil)
	require.True(t, handled)
	require.Contains(t, reply, "Filtered tool output, across this agent's conversations")
	require.Contains(t, reply, "MCP tools 1 of 1 trimmed about 200 tokens saved")
}

func TestHandlePermissionsSlashGatewayExplain(t *testing.T) {
	home := t.TempDir()
	s := &Server{
		Home:   home,
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}
	s.Runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   "s1",
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run:*"}},
	})

	reply, handled := s.HandlePermissionsSlash("s1", "webchat", []string{"explain", "Bash", "npm run build"})
	require.True(t, handled)
	require.Contains(t, reply, "Permissions: Bash")
	require.Contains(t, reply, "Allowed — runs without asking.")
	require.Contains(t, reply, "allow npm run:*  (this session)")

	usage, handled := s.HandlePermissionsSlash("s1", "webchat", []string{"explain"})
	require.True(t, handled)
	require.Contains(t, usage, "/permissions explain")
}

func TestHandleMCPSlashSummary(t *testing.T) {
	cfg := &appcfg.Root{
		Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{
				MCPServers: []appcfg.MCPServerConfig{{
					Name:      "github",
					Transport: "streamable_http",
					URL:       "https://example.com/mcp",
				}},
			},
		},
	}
	// The session's frozen list is what /mcp reports; the config file's list
	// is not read in its place.
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{MCPServers: cfg.Agents.Defaults.MCPServers}},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}

	reply, handled := s.HandleMCPSlash("s1", "webchat")
	require.True(t, handled)
	require.Contains(t, reply, "MCP servers 1 server")
	require.Contains(t, reply, "github")
	require.Contains(t, reply, "streamable_http")

	empty := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{}},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}
	reply, _ = empty.HandleMCPSlash("s1", "webchat")
	require.Contains(t, reply, "No MCP servers configured")
}

// TestMCPInventorySourceKeepsGatewayConfigAndLogsDir pins the two facts the
// gateway's /mcp and /status inventory owns rather than shares: the cfg its
// caller passed names the global MCP source, and the logs directory is the
// gateway home's logs folder.
func TestMCPInventorySourceKeepsGatewayConfigAndLogsDir(t *testing.T) {
	servers := []appcfg.MCPServerConfig{{
		Name:      "github",
		Transport: "streamable_http",
		URL:       "https://example.com/mcp",
	}}
	cfg := &appcfg.Root{
		SourceFiles: []string{"/gateway/config/forebrain.yaml"},
		Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{
				MCPServers: []appcfg.MCPServerConfig{{
					Name:      "config-only-entry",
					Transport: "stdio",
					Command:   "noop",
				}},
			},
		},
	}
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{MCPServers: servers}},
	}

	src := s.mcpInventorySource(s.Runner, cfg)
	require.Equal(t, cfg.SourceFiles[0], src.GlobalSource)
	require.Equal(t, servers, src.Servers)
	require.Equal(t, process.LogsDirPath(s.Home), src.LogsDir)
}

func TestHandleMCPServersV1MarksOfficialRegistryURLs(t *testing.T) {
	t.Setenv("FOREBRAIN_MCP_OFFICIAL_REGISTRY_JSON", `{
		"servers": [
			{"server": {"remotes": [{"url": "https://example.com/mcp?token=redacted"}]}}
		]
	}`)
	cfg := &appcfg.Root{
		Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{
				MCPServers: []appcfg.MCPServerConfig{{
					Name:      "docs",
					Transport: "streamable_http",
					URL:       "https://example.com/mcp",
				}},
			},
		},
	}
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(""), 0o600))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	s := &Server{
		Home: home,
		Env: (&process.Environment{
			Deps:       &run.Deps{Home: home},
			Root:       home,
			SQL:        db,
			ConfigPath: cfgPath,
		}).WithDepsConfig(cfg),
	}
	rec := httptest.NewRecorder()

	s.handleMCPServersV1(rec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	var body struct {
		Servers []map[string]any `json:"servers"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Servers, 1)
	require.Equal(t, true, body.Servers[0]["official_url"])
}

// /model on the web offers the agent's configured models as a picker, the one
// in force marked, and a pick becomes this session's own durable selection —
// the same engine choice the terminal makes. The shared configuration file is
// not rewritten: a pick there would retarget every other process and every
// conversation that has not chosen yet.
func TestTuiModelPickerSwitchesTheModel(t *testing.T) {
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	t.Setenv("FOREBRAIN_WEB_MODEL_TEST_KEY", "test-key")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o", APIKey: "${FOREBRAIN_WEB_MODEL_TEST_KEY}", BaseURL: "http://a.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-chat", APIKey: "${FOREBRAIN_WEB_MODEL_TEST_KEY}", BaseURL: "http://b.test/v1"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(cfgPath, cfg))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	require.NoError(t, sess.Ensure(context.Background(), "s1", "s1"))
	env := (&process.Environment{Root: home, ConfigPath: cfgPath, Deps: &run.Deps{Home: home, AgentName: "main", SessionStore: sess}}).WithDepsConfig(&cfg)
	runner := &run.Runner{Deps: env.Deps}
	env.Runner = runner
	s := &Server{
		Home:     home,
		Runner:   runner,
		Sessions: sess,
		Env:      env,
	}
	// The fixture states its configuration directly: the file is not a runtime
	// source any more (plan 189), and this server never ran an Open.
	s.Env.AdoptConfig(&cfg)

	res := parseSlashCommandWithOptions(s, "s1", "tui", "/model", turn.Context{}, nil)
	require.True(t, res.Handled)
	require.NotNil(t, res.Picker, res.Reply)
	require.Equal(t, "model", res.Picker.Command)
	require.Len(t, res.Picker.Items, 2)
	// The rows are drawn in the pickers' display order — deepseek before
	// openai — so the model in force is wherever that order puts it, and a
	// pick names the row it means, never a position.
	current := -1
	for i, item := range res.Picker.Items {
		if item.Current {
			current = i
		}
	}
	require.Equal(t, 1, current, "the model in force is openai/gpt-4o, second in provider order")
	require.Equal(t, "openai/gpt-4o", res.Picker.Items[current].Label)

	other := res.Picker.Items[0]
	require.False(t, other.Current)
	require.Equal(t, "deepseek/deepseek-chat", other.Label)

	chosen := parseSlashCommandWithOptions(s, "s1", "tui", "/model", turn.Context{}, &turn.SlashChoice{Command: "model", Value: other.Value})
	require.Equal(t, "Switched to deepseek/deepseek-chat.", chosen.Reply)
	require.Equal(t, "gpt-4o", s.Runner.Config().LLMModels[0].Model, "the configured model table was rewritten")
	// The pick is the session's own durable selection; the runner's published
	// default is what the next session without a row starts from.
	row, hasRow, rowErr := sess.SessionModelSelection(context.Background(), "s1")
	require.NoError(t, rowErr)
	require.True(t, hasRow)
	require.Equal(t, "deepseek-chat", row.Model)
}

func TestGatewaySlashHelpersOnProductPaths(t *testing.T) {
	require.Contains(t, gatewayPermissionsUsage(), "/permissions")
}

func TestGatewayStatusAndModelHelpers(t *testing.T) {
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "main-model"},
		appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "worker-model"},
	)}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"worker": {DefaultModel: "llm-2"},
	}
	cfg.Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{{Name: "docs"}, {Name: "code"}}
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: (&run.Deps{AgentName: "worker"}).WithConfig(cfg)},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}

	// The active-agent model resolution lives in run.PrimaryModel now; it is
	// asserted against the worker agent, then against a missing Runner.
	provider, model := run.PrimaryModel(s.Runner)
	require.Equal(t, "openai", provider)
	require.Equal(t, "worker-model", model)
	provider, model = run.PrimaryModel(nil)
	require.Empty(t, provider)
	require.Empty(t, model)

}

func TestHandleStatusSlashUsesRuntimeStores(t *testing.T) {
	home := t.TempDir()
	// Main agent state lives under its workspace root, not raw home.
	stateRoot := filepath.Join(home, "workspace")
	require.NoError(t, state.Set(stateRoot, "s1", state.State{Mode: state.ModePlan, Phase: "draft"}))
	planPath := filepath.Join(state.PlanDir("", stateRoot), "001-work.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(planPath), 0o755))
	require.NoError(t, os.WriteFile(planPath, []byte("1. do work"), 0o600))
	require.NoError(t, state.RecordPlanOwnership(stateRoot, "s1", planPath))
	require.NoError(t, state.Save(stateRoot, "s1", state.List{Items: []state.Item{
		{ID: "1", Content: "todo", Status: state.StatusPending},
	}}))
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-main"})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}
	s := &Server{
		Home:   home,
		Runner: &run.Runner{Deps: (&run.Deps{AgentName: "main"}).WithConfig(cfg)},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}
	s.Runner.ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateSetMode,
		Destination: safety.DestinationSession,
		SessionID:   "s1",
		Mode:        safety.ModeNever,
	})

	reply, handled := s.HandleStatusSlash("s1", "webchat", false)
	require.True(t, handled)
	require.Contains(t, reply, "s1")
	require.Contains(t, reply, "plan")
	require.Contains(t, reply, "draft")
	require.Contains(t, reply, "gpt-main")
	require.Contains(t, reply, "never")
	require.NotContains(t, reply, "side conversation")

	reply, handled = s.HandleStatusSlash("s1", "webchat", true)
	require.True(t, handled)
	require.Contains(t, reply, "side conversation")
}

// TestHandleStatusSlashReportsUnavailableInsteadOfPanicking pins a real
// regression: every other handler in this file guards s.liveCfg() before
// dereferencing it (HandleMCPSlash, HandleSandboxSlash, ...), but
// HandleStatusSlash read s.liveCfg().Agents.Defaults.MCPServers unguarded.
// liveCfg returns nil whenever Env is nil -- a real, reachable state
// before the environment is attached, not a should-never-happen invariant --
// so /status crashed the whole process at exactly the moment a caller most
// wants a status reply instead of a panic.
func TestHandleStatusSlashReportsUnavailableInsteadOfPanicking(t *testing.T) {
	s := &Server{Home: t.TempDir()}

	reply, handled := s.HandleStatusSlash("s1", "webchat", false)
	require.True(t, handled)
	require.Contains(t, reply, "unavailable")
}

func TestHandleSandboxSlashStatus(t *testing.T) {
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	cfg.SandboxWorkspaceWrite.WritableRoots = []string{"/tmp/allowed"}
	cfg.SandboxWorkspaceWrite.NetworkAccess = appcfg.BoolPtr(true)
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{}},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}
	reply, handled := s.HandleSandboxSlash("s1", "webchat", nil)
	require.True(t, handled)
	// The implicit writable roots are the platform's own: a Windows sandbox
	// grants its temp directory but no /tmp, a unix convention it lacks.
	wantFiles := "Files: commands can read files and change them only in the workspace, $TMPDIR, /tmp, /tmp/allowed."
	if runtime.GOOS == "windows" {
		wantFiles = "Files: commands can read files and change them only in the workspace, $TMPDIR, /tmp/allowed."
	}
	require.Contains(t, reply, wantFiles)
	require.Contains(t, reply, "Network: commands can reach the internet.")
	require.Contains(t, reply, "Enforcement: ")
	require.NotContains(t, reply, "_")
}

// This surface reports the sandbox and never sets it — it has no preset picker,
// so setting the sandbox here would move one half of the decision with no way
// to move the other. Durable choices are declared in forebrain.yaml.
func TestHandleSandboxSlashDoesNotChangeMode(t *testing.T) {
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	// An empty configuration launched in an undecided project derives the
	// read-only sandbox (plan 203): the trust decision, not a sandbox_mode key,
	// is what narrows it.
	body := "{}\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(body), 0o600))
	s := &Server{
		Home:   home,
		Runner: &run.Runner{Deps: &run.Deps{}},
		Env: &process.Environment{
			Root:       home,
			ConfigPath: cfgPath,
		},
	}
	// The file states the sandbox the fixture runs under; the server adopts it
	// as its live configuration (the file is a restart-time source, not a
	// watched one — plan 189).
	loaded, err := loadDocumentForTest(cfgPath)
	require.NoError(t, err)
	effective := safety.EffectiveConfig(loaded, safety.ProjectContext{})
	s.Env.AdoptConfig(&effective)

	for _, mode := range []string{"workspace-write", "danger-full-access", "read-only"} {
		reply, handled := s.HandleSandboxSlash("s1", "webchat", []string{mode})
		require.True(t, handled)
		require.NotContains(t, reply, "sandbox: updated", mode)
		require.Contains(t, reply, "Files: commands can read files but not change them.", mode)
	}

	status, handled := s.HandleSandboxSlash("s1", "webchat", nil)
	require.True(t, handled)
	require.Contains(t, status, "Files: commands can read files but not change them.")
	require.Contains(t, status, "Enforcement: ", "the report carries the diagnostics too")
	onDisk, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.Equal(t, body, string(onDisk), "/sandbox must not write the config")
}

// The diagnostics are part of the single report; there is no `doctor`
// subcommand to reach them with.
func TestSandboxReportShowsUnavailableReason(t *testing.T) {
	if runtime.GOOS == "windows" {
		// This case empties PATH to take a helper-based sandbox (bwrap) away.
		// The Windows sandbox is a restricted token held by the process, not
		// a program found on PATH, so the unavailable reason cannot be
		// produced that way here.
		t.Skip("the Windows sandbox does not depend on a helper on PATH")
	}
	t.Setenv("PATH", "")
	cfg := &appcfg.Root{}
	cfg.SandboxMode = appcfg.SandboxModeWorkspaceWrite
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{}},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(cfg),
	}
	reply, handled := s.HandleSandboxSlash("s1", "webchat", nil)
	require.True(t, handled)
	require.Contains(t, reply, "Enforcement: nothing can enforce it here (")
	require.Contains(t, reply, "is not ")
	require.Contains(t, reply, "so commands that need it are refused.")
}

// TestMCPServerToggleSharesTheTerminalsAction pins the web's Disable/Enable:
// it records the choice in the serving Runner's agent store exactly as the
// terminal panel does, refuses a required server with its own sentence, and
// the servers list then shows a server the store kept out of every new session
// as not running, so it can be re-enabled from the web too. The rows come from
// the resolved configuration — the base runner hosts no servers — so the store
// is the one live fact the listing adds to the config.
func TestMCPServerToggleSharesTheTerminalsAction(t *testing.T) {
	ws := t.TempDir()
	cfg := &appcfg.Root{}
	cfg.Agents.Defaults.MCPServers = []appcfg.MCPServerConfig{
		{Name: "docs", Transport: "stdio", Command: "docs"},
		{Name: "must", Command: "must", Required: true},
		{Name: "paused", Transport: "stdio", Command: "paused"},
	}
	// "paused" is already switched off in the store, the way the terminal
	// panel leaves it.
	if _, err := turn.SetMCPServerDisabled(ws, cfg.Agents.Defaults.MCPServers, nil, "paused", true); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(""), 0o600))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	s := &Server{
		Home:   home,
		Runner: &run.Runner{Deps: &run.Deps{WorkspaceRoot: ws}},
		Env: (&process.Environment{
			Deps:       &run.Deps{Home: home},
			Root:       home,
			SQL:        db,
			ConfigPath: cfgPath,
		}).WithDepsConfig(cfg),
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if strings.HasSuffix(path, "disable") {
			s.handleMCPServerDisableV1(rec, req)
		} else {
			s.handleMCPServerEnableV1(rec, req)
		}
		return rec
	}
	rec := post("/api/v1/mcp/servers/disable", `{"name":"docs"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Contains(t, rec.Body.String(), "docs: disabled from next session")
	rec = post("/api/v1/mcp/servers/disable", `{"name":"must"}`)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "required by config")
	rec = post("/api/v1/mcp/servers/enable", `{"name":"paused"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	list := httptest.NewRecorder()
	s.handleMCPServersV1(list, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/servers", nil))
	require.Equal(t, http.StatusOK, list.Code)
	var body struct {
		Servers []map[string]any `json:"servers"`
	}
	require.NoError(t, json.Unmarshal(list.Body.Bytes(), &body))
	byName := map[string]map[string]any{}
	for _, row := range body.Servers {
		byName[row["name"].(string)] = row
	}
	// The store is the one live fact: a switched-off entry drops out of the
	// resolved list (not running) and says so for the next session; the
	// re-enabled one is back in the list.
	require.Equal(t, false, byName["docs"]["running"])
	require.Equal(t, true, byName["docs"]["disabled_next_session"])
	require.Equal(t, true, byName["paused"]["running"])
	require.Equal(t, false, byName["paused"]["disabled_next_session"])
	require.Equal(t, true, byName["must"]["required"])
}

// /clear works on the web the way it does in the terminal: the conversation
// stays for reading, and nothing before it is sent to the model again.
func TestTuiClearStartsTheModelContextOver(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessions := state.NewSessionStore(db, "main")
	for _, text := range []string{"first", "second"} {
		if _, err := sessions.Append(ctx, "s1", "user", text); err != nil {
			t.Fatal(err)
		}
	}
	s := &Server{Sessions: sessions}

	res := turn.Execute(turn.Context{Surface: turn.SurfaceTUI, SessionID: "s1", Sessions: sessions, Clear: s}, "/clear")
	require.True(t, res.Handled)
	require.Equal(t, turn.ContextClearedReply, res.Reply)

	sent, err := sessions.ListTranscriptMessages(ctx, "s1", 0)
	require.NoError(t, err)
	require.Empty(t, sent)
	var kept int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM fb_messages WHERE session_id='s1'`).Scan(&kept))
	require.Equal(t, 2, kept)
}

// gatewayModelEnv builds a Server whose base runner is loaded over a config
// with two reasoning-capable providers under main.
func gatewayModelServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("FOREBRAIN_GATEWAY_MODEL_TEST_KEY", "test-key")
	home := t.TempDir()
	key := "${FOREBRAIN_GATEWAY_MODEL_TEST_KEY}"
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: key, BaseURL: "http://a.test/v1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: key, BaseURL: "http://b.test/v1",
		Params: appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`)}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", SessionStore: sess}).WithConfig(cfg)}
	require.NoError(t, runner.Load())
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, appcfg.Save(cfgPath, *cfg))
	return &Server{
		Home:     home,
		Runner:   runner,
		Sessions: sess,
		Env: (&process.Environment{
			Root:       home,
			ConfigPath: cfgPath,
			// RawConfig is what project runners derive their own effective
			// config from; a hand-built Environment must set it as Open does.

			Deps:   &run.Deps{},
			Runner: runner,
		}).WithRawConfig(*cfg).WithDepsConfig(cfg),
	}
}

func requireGatewaySelection(t *testing.T, s *Server, sessionID, provider, model, effort string) {
	t.Helper()
	settings, err := s.ModelSettings(sessionID)
	require.NoError(t, err)
	require.True(t, settings.Selection.Set)
	require.Equal(t, provider, settings.Selection.Provider)
	require.Equal(t, model, settings.Selection.Model)
	require.Equal(t, effort, settings.Selection.Effort)
}

// requireGatewayNoSelection pins the raw-row rule: a session that never chose
// carries no selection into /model — the picker marks the effective default
// instead of borrowing the runner's process-level pin.
func requireGatewayNoSelection(t *testing.T, s *Server, sessionID string) {
	t.Helper()
	settings, err := s.ModelSettings(sessionID)
	require.NoError(t, err)
	require.False(t, settings.Selection.Set, "a session without a stored row must not borrow the runner's pin")
}

// TestGatewayModelSettingsReadsSessionSelection pins the marker's source:
// the session's own stored row, resolved against the runner's live config —
// never config order alone.
func TestGatewayModelSettingsReadsSessionSelection(t *testing.T) {
	s := gatewayModelServer(t)
	require.NoError(t, s.Sessions.Ensure(context.Background(), "s1", "s1"))
	requireGatewayNoSelection(t, s, "s1")

	// nil effort derives the entry's configured effort once.
	require.NoError(t, s.SelectModel(context.Background(), "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil))
	requireGatewaySelection(t, s, "s1", "openai", "gpt-b", "high")
	// A session with no row carries no selection of its own.
	requireGatewayNoSelection(t, s, "s2")
	// The catalog still comes from the live config.
	settings, err := s.ModelSettings("s1")
	require.NoError(t, err)
	require.Len(t, settings.Config.LLMModels, 2)
}

func TestGatewayModelSettingsWithoutConfiguration(t *testing.T) {
	s := &Server{Runner: &run.Runner{Deps: &run.Deps{}}}
	_, err := s.ModelSettings("s1")
	require.Error(t, err, "no configuration is bound")
}

func TestGatewaySelectModelNeedsARunner(t *testing.T) {
	s := &Server{Env: &process.Environment{Deps: &run.Deps{}}}
	err := s.SelectModel(context.Background(), "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-a"}, nil)
	require.Error(t, err)
}

// TestGatewayModelSelectionIsPerSession pins the fix for the runner-level
// boundary this test used to document: two web sessions sharing one runner
// keep independent selections. SelectModel writes only the session's own row;
// the runner's published selection — the process default — never moves.
func TestGatewayModelSelectionIsPerSession(t *testing.T) {
	s := gatewayModelServer(t)
	ctx := context.Background()
	require.NoError(t, s.Sessions.Ensure(ctx, "s1", "s1"))
	require.NoError(t, s.Sessions.Ensure(ctx, "s2", "s2"))

	require.NoError(t, s.SelectModel(ctx, "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil))
	// s2 resolves to the same base runner and observes nothing of s1's choice.
	requireGatewayNoSelection(t, s, "s2")
	requireGatewaySelection(t, s, "s1", "openai", "gpt-b", "high")

	// The runner's own published selection is the process default, untouched.
	sel := run.PrimaryModelSelection(s.Runner)
	require.True(t, sel.Set)
	require.Equal(t, "gpt-a", sel.Model, "a web selection must not move the shared runner's pin")

	// s2 chooses differently; both markers stay independent.
	require.NoError(t, s.SelectModel(ctx, "s2", turn.ModelChoice{Provider: "openai", Model: "gpt-a"}, nil))
	requireGatewaySelection(t, s, "s1", "openai", "gpt-b", "high")
	requireGatewaySelection(t, s, "s2", "openai", "gpt-a", "")
}

// TestGatewayProjectRunnerSelectionIsolated proves sessions on different
// project runners do not share a selection: the seam resolves the exact
// runner for the session and only that runner moves.
func TestGatewayProjectRunnerSelectionIsolated(t *testing.T) {
	s := gatewayModelServer(t)
	// Two hand-built project runners over their own Deps, the way the pool
	// builds them; the base runner stays untouched by their selections.
	projRunner := func() *run.Runner {
		r := &run.Runner{Deps: (&run.Deps{
			Home: t.TempDir(), AgentName: "main",
		}).WithConfig(s.Runner.Config())}
		require.NoError(t, r.Load())
		return r
	}
	p1, p2 := projRunner(), projRunner()

	require.NoError(t, p1.SetPrimaryModel("openai", "gpt-b", nil))
	require.Equal(t, "gpt-b", run.PrimaryModelSelection(p1).Model)
	require.Equal(t, "gpt-a", run.PrimaryModelSelection(p2).Model)
	require.Equal(t, "gpt-a", run.PrimaryModelSelection(s.Runner).Model)
	// The gateway seam routes through the pool's resolution; here it settles
	// on the base runner, which the project selections never touched.
	requireGatewayNoSelection(t, s, "any-session")
}

// TestGatewaySelectModelWritesOnlyTheSessionRow pins the gateway half of the
// cross-process contract: a web selection is recorded on the session's row so
// its next turn routes on it, and neither the process's runtime selection nor
// the shared configuration file moves — another process must never be
// retargeted by a choice made here.
func TestGatewaySelectModelWritesOnlyTheSessionRow(t *testing.T) {
	s := gatewayModelServer(t)
	ctx := context.Background()
	require.NoError(t, s.Sessions.Ensure(ctx, "s1", "s1"))
	before, err := os.ReadFile(s.Env.ConfigPath)
	require.NoError(t, err)
	baseBefore := run.PrimaryModelSelection(s.Runner)

	require.NoError(t, s.SelectModel(ctx, "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil))

	require.Equal(t, baseBefore, run.PrimaryModelSelection(s.Runner), "the process runtime selection moved")
	after, err := os.ReadFile(s.Env.ConfigPath)
	require.NoError(t, err)
	require.True(t, bytes.Equal(before, after), "the shared config file changed")
	requireGatewaySelection(t, s, "s1", "openai", "gpt-b", "high")
}

// TestGatewaySurfaceNamesEachSessionsOwnModel pins the surface identity
// chain: with two web sessions sharing the base runner on different stored
// selections, the persisted assistant model and the /status report each name
// that session's own model — not the runner's default, and not the other
// session's choice.
func TestGatewaySurfaceNamesEachSessionsOwnModel(t *testing.T) {
	s := gatewayModelServer(t)
	ctx := context.Background()
	for _, sid := range []string{"s1", "s2"} {
		require.NoError(t, s.Sessions.Ensure(ctx, sid, sid))
	}
	require.NoError(t, s.SelectModel(ctx, "s1", turn.ModelChoice{Provider: "openai", Model: "gpt-b"}, nil))
	require.NoError(t, s.SelectModel(ctx, "s2", turn.ModelChoice{Provider: "openai", Model: "gpt-a"}, nil))

	for _, tc := range []struct{ sid, want string }{
		{"s1", "gpt-b"},
		{"s2", "gpt-a"},
	} {
		s.appendTranscriptTurns(ctx, tc.sid, gatewayPostTurnOptions{
			AppendAssistant: true,
			AssistantText:   "answer for " + tc.sid,
		})
		rows, err := s.Sessions.ListRecentMessages(ctx, tc.sid, 4)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		last := rows[len(rows)-1]
		require.Equal(t, tc.want, last.Model, "session %s persisted model", tc.sid)

		reply, handled := s.HandleStatusSlash(tc.sid, "webchat", false)
		require.True(t, handled)
		require.Contains(t, reply, tc.want, "session %s status model", tc.sid)
	}
}

// /lsp on the web renders the same markdown the terminal's text fallback
// renders, and a gateway without a control plane says unavailable.
func TestHandleLSPSlashRendersSnapshot(t *testing.T) {
	ctl := &lspControlDouble{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{{ID: "gopls", Enabled: true, State: event.LSPStateReady, Languages: []string{"Go"}}},
	}}
	s := &Server{Runner: &run.Runner{Deps: &run.Deps{CodeIntelControl: ctl}}}
	reply, handled := s.HandleLSPSlash("s1", "webchat")
	require.True(t, handled)
	require.Contains(t, reply, "Language servers 1 configured, 1 enabled")
	require.Contains(t, reply, "gopls")

	bare := &Server{Runner: &run.Runner{Deps: &run.Deps{}}}
	reply, handled = bare.HandleLSPSlash("s1", "webchat")
	require.True(t, handled)
	require.Equal(t, "lsp: unavailable", reply)
}

// /status carries the Language servers row when a server is enabled, exactly
// as the terminal panel does.
func TestHandleStatusSlashIncludesLSPRow(t *testing.T) {
	ctl := &lspControlDouble{snapshot: event.LSPSnapshot{
		ProjectRoot: "/proj", Trusted: true, FeatureEnabled: true,
		Servers: []event.LSPServerStatus{
			{ID: "gopls", Enabled: true, State: event.LSPStateReady},
			{ID: "pyright", Enabled: true, State: event.LSPStateIndexing},
		},
	}}
	s := &Server{
		Home:   t.TempDir(),
		Runner: &run.Runner{Deps: &run.Deps{CodeIntelControl: ctl}},
		Env:    (&process.Environment{Deps: &run.Deps{}}).WithDepsConfig(&appcfg.Root{}),
	}
	reply, handled := s.HandleStatusSlash("s1", "webchat", false)
	require.True(t, handled)
	require.Contains(t, reply, "Language servers: 1 running, 1 indexing /lsp")
}
