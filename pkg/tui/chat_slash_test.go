package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/hook"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// TestCancelAllAgentsStopsEveryLiveConversation pins that cancel-all is
// process-wide and counts what it stopped: one press stops the turn of every
// conversation the controller holds, not just the one on screen, and a
// subagent's child run is left to the registry path that detaches it.
func TestCancelAllAgentsStopsEveryLiveConversation(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	cs.SetViewingSession("s1")
	ctl := cs.tuiController()
	first, second, child := 0, 0, 0
	if !ctl.Track("run-s1", "s1", func() { first++ }) ||
		!ctl.Track("run-s2", "s2", func() { second++ }) ||
		!ctl.TrackChild("child-a", "main:s1:a", "s1", func() { child++ }) {
		t.Fatal("track")
	}
	summary := cs.CancelAllAgents()
	if summary.Main != 2 {
		t.Fatalf("Main = %d, want the two conversations actually stopped", summary.Main)
	}
	if first != 1 || second != 1 {
		t.Fatalf("cancel calls = %d/%d, want both conversations stopped", first, second)
	}
	for _, sessionID := range []string{"s1", "s2"} {
		if _, phase, ok := ctl.Find(sessionID); ok && phase == run.Running {
			t.Fatalf("%s is still running after cancel-all", sessionID)
		}
	}
	if child != 0 {
		t.Fatalf("the child run was cancelled through the controller (%d calls); the registry owns it", child)
	}
	// Nothing is live anymore, so the tally says so instead of claiming one.
	if again := cs.CancelAllAgents(); again.Main != 0 {
		t.Fatalf("Main on the second press = %d, want 0", again.Main)
	}
}

// TestAgentRosterPrimaryRowReadsItsOwnConversation pins the roster's main row:
// it reports the conversation it is drawn for, so a conversation running in the
// background neither hides an idle one nor marks an unrelated one busy.
func TestAgentRosterPrimaryRowReadsItsOwnConversation(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	ctl := cs.tuiController()
	if !ctl.Track("run-background", "background", func() {}) {
		t.Fatal("track")
	}
	snapshot := cs.AgentRosterSnapshot("viewed")
	if len(snapshot.Rows) == 0 {
		t.Fatal("the roster has no primary row")
	}
	if row := snapshot.Rows[0]; row.Status != "idle" || row.RunID != "" {
		t.Fatalf("primary row = %+v, want an idle conversation with no run", row)
	}
	if !ctl.Track("run-viewed", "viewed", func() {}) {
		t.Fatal("track")
	}
	snapshot = cs.AgentRosterSnapshot("viewed")
	row := snapshot.Rows[0]
	if row.Status != "running" || row.RunID != "run-viewed" {
		t.Fatalf("primary row = %+v, want this conversation's own running turn", row)
	}
	// The background conversation keeps its own answer.
	if bg := cs.AgentRosterSnapshot("background").Rows[0]; bg.Status != "running" || bg.RunID != "run-background" {
		t.Fatalf("background row = %+v, want its own running turn", bg)
	}
}

// TestAgentRosterExcludesChildConversations pins that the roster lists only the
// primary agent and live subagents, not the conversation's child sessions. A
// migrated subagent transcript (or a fork) is a child conversation with source
// ” under a parent link; listing it as an "available" subagent row painted a
// ghost whose id is a session id, not an agent view key — Enter opened a phantom
// "viewing cli-" view. Those conversations stay reachable through /subagents.
func TestAgentRosterExcludesChildConversations(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := state.NewSessionStore(db, "main")
	cs := sessionEnv{Home: home, SQL: db, SessStore: store}.session()

	if err := store.Ensure(ctx, "conv", "the conversation"); err != nil {
		t.Fatal(err)
	}
	if err := store.Ensure(ctx, "cli-conv-agent-a1", "Cold-read plans 484 and 485"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetParentSessionID(ctx, "cli-conv-agent-a1", "conv"); err != nil {
		t.Fatal(err)
	}

	h := agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		AgentID: "agent-live", TaskID: "task-live", RunID: "run-live", SessionID: "conv",
		Task: "write plans", Status: agent.StatusRunning,
		StartedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix(),
		AgentType: "general-purpose", RuntimeKind: "typed_subagent",
	}, func() {})
	t.Cleanup(func() {
		h.Finish(agent.HistoryEntry{AgentID: "agent-live", TaskID: "task-live", RunID: "run-live", SessionID: "conv", Status: agent.StatusCancelled, UpdatedAt: time.Now().Unix()})
	})

	snap := cs.AgentRosterSnapshot("conv")
	live := false
	for _, row := range snap.Rows {
		if row.ID == "cli-conv-agent-a1" {
			t.Fatalf("roster lists a child conversation as a row: %+v", row)
		}
		if strings.EqualFold(strings.TrimSpace(row.Status), "available") {
			t.Fatalf("roster carries an available conversation row: %+v", row)
		}
		if row.ID == "agent-live" {
			live = true
		}
	}
	if !live {
		t.Fatalf("roster lost the live subagent: %+v", snap.Rows)
	}
}

// chooseInSession picks value from the picker command offered, as the
// terminal's picker does.
func chooseInSession(t *testing.T, s *ChatSession, command, value string) turn.SlashOutcome {
	t.Helper()
	return s.ChooseSurfaceSlash(context.Background(), "s1", turn.SlashChoice{Command: command, Value: value})
}

func TestApplyModelSelectionKeepsSessionPermissionPreset(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("sandbox_mode: workspace-write\n"), 0o600))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s := sessionEnv{
		Home: home, SQL: db, SessStore: state.NewSessionStore(db, "main"), Sandbox: safety.NewManager(),
		Config: appcfg.Root{LLMModels: modelRowsForTest(
			appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-old", APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1"},
			appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-new", APIKey: "${OPENAI_API_KEY}", BaseURL: "http://localhost:0/v1"},
		)},
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	require.NoError(t, seedConfigFromFile(s))

	_, err = s.ApplyPermissionPreset("s1", safety.PresetFullAccess)
	require.NoError(t, err)
	sessionSandbox := func() appcfg.SandboxMode {
		return safety.ConfigForSnapshot(s.cfg(), s.runner().PermissionSnapshotForSession("s1")).SandboxMode
	}
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())

	reply := chooseInSession(t, s, "model", "openai/gpt-new").Reply
	require.Equal(t, "Switched to openai/gpt-new.", reply)

	// The model change landed as this session's own persisted selection and
	// the preset is still the session's sandbox. The configured default —
	// which every other process and every conversation that has not chosen
	// reads — is untouched.
	require.Equal(t, appcfg.SandboxModeDangerFullAccess, sessionSandbox())
	require.Equal(t, appcfg.SandboxModeReadOnly, s.cfg().SandboxMode)
	require.Equal(t, "gpt-old", s.cfg().LLMModels[0].Model, "the configured model table was rewritten")
	require.Same(t, s.cfg(), s.runner().Config())
	sel, hasRow, selErr := s.sessStore().SessionModelSelection(context.Background(), "s1")
	require.NoError(t, selErr)
	require.True(t, hasRow, "the model choice must be durable for the session")
	require.Equal(t, "gpt-new", sel.Model)
}

func TestHandleContextSlashStatsUsesRunnerStateRoot(t *testing.T) {
	root := t.TempDir()
	tool.ResetCompressors()
	t.Cleanup(tool.ResetCompressors)

	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	// The history is a table of the state database, which the runner hands the
	// /context report: there is no file under the state root to write.
	store, err := state.OpenOutputHistory(context.Background(), db, root)
	require.NoError(t, err)
	_, err = store.Save(state.Entry{
		Kind:          state.KindShell,
		OriginalBytes: 4096,
		FilteredBytes: 1024,
		SavedTokens:   100,
		CapabilityID:  "toml:make",
	})
	require.NoError(t, err)

	s := sessionEnv{Runner: &run.Runner{Deps: &run.Deps{WorkspaceRoot: root, SessionStore: sess}}}.session()
	// The filtered tool output folds into the plain /context reply: one
	// command answers for everything that shapes the context.
	reply, handled := s.HandleContextSlash(context.Background(), "s1", "tui", nil)
	require.True(t, handled)
	require.Contains(t, reply, "Filtered tool output, across this agent's conversations")
	require.Contains(t, reply, "Shell commands 1 of 1 trimmed about 100 tokens saved")
}

// TestManualCompactSlashEmitsRunningAndTerminalFailureEvents pins the manual
// /compact end to end on the terminal: the compaction's own lifecycle — not a
// message the slash handler made up — reaches the screen through the runner's
// event sink, and it is written to the session's event log, which is what a
// resumed session replays the card from.
func TestManualCompactSlashEmitsRunningAndTerminalFailureEvents(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sess := state.NewSessionStore(db, "main")
	runs := &state.RunStore{DB: db}
	_, err = sess.Append(ctx, "s1", "user", "compact this conversation")
	require.NoError(t, err)

	s := sessionEnv{Home: home, SessStore: sess, RunSvc: runs, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session()
	s.runner().Events = event.SinkFunc(s.publishRunEvent)
	t.Cleanup(s.stopUINotificationDispatcher)
	events := make(chan any, 4)
	s.PrependUINotify(func(msg any) { events <- msg })
	reply, handled := s.HandleCompactSlash(ctx, "s1", "tui", nil)
	require.True(t, handled)
	require.Empty(t, reply)

	nextEvent := func() any {
		select {
		case event := <-events:
			return event
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for compact lifecycle event")
			return nil
		}
	}
	first := nextEvent()
	second := nextEvent()
	started, ok := first.(ContextCompactingMsg)
	require.True(t, ok, "first event=%T", first)
	failed, ok := second.(ContextCompactFailedMsg)
	require.True(t, ok, "second event=%T", second)
	require.Equal(t, started.CompactionID, failed.CompactionID)
	require.Equal(t, "manual", started.Trigger)
	require.Contains(t, failed.Error, "current model unavailable")

	logged, err := runs.ListSessionEventsOfType(ctx, "s1", event.RunEventContextCompactError, 10)
	require.NoError(t, err)
	require.Len(t, logged, 1)
}

func TestPrimaryAgentOptionsAndSwitchUseResolver(t *testing.T) {
	home := t.TempDir()
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-1"},
	}
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(&cfg)}
	// Env is what production always has, and the session now reads the tool
	// state through it rather than through the Runner (R4).
	s := sessionEnv{Home: home, Config: cfg, Runner: runner}.session()
	opts, err := s.PrimaryAgents()
	require.NoError(t, err)
	require.Len(t, opts, 2)
	require.Equal(t, "main", opts[0].ID)
	require.True(t, opts[0].Active)

	switched, err := s.SwitchPrimaryAgent(context.Background(), "rev")
	require.NoError(t, err)
	require.Equal(t, "review", switched.ID)
	require.True(t, switched.Active)
	require.Equal(t, "review", s.runner().AgentName)
	reviewWS := filepath.Join(home, "workspaces", "review")
	mainWS := filepath.Join(home, "workspace")
	require.Equal(t, reviewWS, s.runner().WorkspaceRoot)
	require.True(t, s.Env.Tools().PathUnderPrimaryWorkspace(filepath.Join(reviewWS, "state", "note.md")))
	require.False(t, s.Env.Tools().PathUnderPrimaryWorkspace(filepath.Join(mainWS, "state", "note.md")))
	_, err = tool.ResolveWithinRoots(filepath.Join(mainWS, "private.txt"), s.Env.Tools().AllowedRoots())
	require.ErrorIs(t, err, tool.ErrPathNotAllowed)
}

func TestHandlePermissionsSlashExplainRendersDecisionAndMatchedRule(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home:    home,
		Config:  appcfg.Root{},
		Sandbox: safety.NewManager(),
		Runner:  &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	s.runner().ApplyPermissionUpdate(safety.PermissionUpdate{
		Type:        safety.UpdateAddRules,
		Destination: safety.DestinationSession,
		SessionID:   "s1",
		Behavior:    safety.BehaviorAllow,
		Rules:       []safety.PermissionRuleValue{{ToolName: "Bash", RuleContent: "npm run:*"}},
	})

	reply, handled := s.HandlePermissionsSlash("s1", "cli", []string{"explain", "Bash", "npm run build"})
	require.True(t, handled)
	require.Contains(t, reply, "Permissions: Bash")
	require.Contains(t, reply, "npm run build")
	require.Contains(t, reply, "Allowed — runs without asking.")
	require.Contains(t, reply, "An allow rule in this session matched.")
	require.Contains(t, reply, "Matched rules")
	require.Contains(t, reply, "allow npm run:*  (this session)")
	require.Contains(t, reply, "Approval mode: on-request")
}

func TestHandlePermissionsSlashExplainWithoutToolReturnsUsage(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{
		Home:   home,
		Runner: &run.Runner{Deps: &run.Deps{Home: home}},
	}.session()
	reply, handled := s.HandlePermissionsSlash("s1", "cli", []string{"explain"})
	require.True(t, handled)
	require.Contains(t, reply, "/permissions explain")
}

func TestHandleMCPSlashRendersInventory(t *testing.T) {
	home := t.TempDir()
	cfg := appcfg.Root{
		Agents: appcfg.AgentsSection{
			Defaults: appcfg.AgentDefaults{
				MCPServers: []appcfg.MCPServerConfig{{
					Name:      "docs",
					Transport: "stdio",
					Command:   "uvx",
					Args:      []string{"mcp-docs"},
				}},
			},
		},
	}
	s := sessionEnv{
		Home:   home,
		Config: cfg,
		Runner: &run.Runner{Deps: (&run.Deps{Home: home, MCPServers: cfg.Agents.Defaults.MCPServers}).WithConfig(&cfg)},
	}.session()

	reply, handled := s.HandleMCPSlash("s1", "cli")
	require.True(t, handled)
	require.Contains(t, reply, "MCP servers 1 server")
	require.Contains(t, reply, "docs")
}

func TestAvailableModelOptionsUseTheConfiguredModelTableOnly(t *testing.T) {
	codeModel := codeModelID("5.3")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.1"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: codeModel}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {DefaultModel: "llm-1"},
	}}}
	home := t.TempDir()
	require.NoError(t, appcfg.Save(filepath.Join(home, "forebrain.yaml"), cfg))
	s := sessionEnv{Home: home, Config: cfg, Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(&cfg)}}.session()

	res, ok := s.ExecuteSurfaceSlash(context.Background(), "s1", "/model")
	require.True(t, ok)
	require.NotNil(t, res.Picker, res.Reply)
	var labels []string
	for _, item := range res.Picker.Items {
		labels = append(labels, item.Label)
	}
	// The list is the configured models and nothing else: adding one is
	// /connect's, so the picker offers no row that would name no model. The
	// rows come in the pickers' one display order (provider, then the model's
	// name), and the model in force keeps its mark wherever that order puts
	// it.
	require.Equal(t, []string{
		"openai/" + codeModel,
		"zhipuai/glm-5.1",
	}, labels)
	current := -1
	for i, item := range res.Picker.Items {
		if item.Current {
			current = i
		}
	}
	require.Equal(t, 1, current, "the configured first entry is the one in force")
	require.Equal(t, "zhipuai/glm-5.1", labels[current])
}

func TestCurrentModelReasoningEffortReadsPrimaryProviderParams(t *testing.T) {
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    codeModelID("5.3"),
		Params:   appcfg.LLMRequestParams(`{"reasoning":{"effort":"high"}}`),
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {
			DefaultModel: "llm-1",
		},
	}}}
	s := sessionEnv{Config: cfg, Runner: &run.Runner{Deps: (&run.Deps{}).WithConfig(&cfg)}}.session()

	require.Equal(t, "high", s.CurrentModelReasoningEffort())
}

// Every answer this surface gives to "what does this conversation run on" is
// the conversation's own stored choice resolved against the live config —
// footer, /model's current marker, the rows it writes, effort included. The
// runner's published selection answers only for a conversation with no row of
// its own, so a web /model switch on the same conversation is reflected here
// immediately instead of the footer naming a model the requests never use.
func TestConversationModelAnswersFollowTheSessionsOwnRow(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	sessStore := state.NewSessionStore(db, "main")

	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-a", APIKey: "test-key", BaseURL: "https://a.example.invalid"}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-b", APIKey: "test-key", BaseURL: "https://b.example.invalid"}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {Primary: true, DefaultModel: "llm-1"},
	}}}
	require.NoError(t, appcfg.Save(filepath.Join(home, "forebrain.yaml"), cfg))
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", SessionStore: sessStore}).WithConfig(&cfg)}
	s := sessionEnv{Home: home, SQL: db, SessStore: sessStore, Config: cfg, Runner: runner}.session()
	restore := run.SetLLMOverrideForTest(&sequencedLLM{})
	t.Cleanup(restore)
	require.NoError(t, s.runner().Load())

	save := func(sid, provider, model, effort string) {
		t.Helper()
		require.NoError(t, sessStore.Ensure(ctx, sid, sid))
		_, err := sessStore.SaveSessionModelSelection(ctx, sid, state.SessionModelSelection{
			Provider: provider, Model: model, Effort: effort,
		})
		require.NoError(t, err)
	}
	save("s1", "openai", "gpt-b", "high")
	save("other-session", "openai", "gpt-a", "")

	s.SetViewingSession("s1")
	require.Equal(t, "openai/gpt-b", s.CurrentModelOption(), "the footer names the conversation's model")
	require.Equal(t, "high", s.CurrentModelReasoningEffort(), "and the effort its requests carry")
	require.Equal(t, "gpt-b", cliResultModel(s, "s1"), "the rows it writes record the conversation's model")
	settings, err := s.ModelSettings("s1")
	require.NoError(t, err)
	require.Equal(t, turn.ModelSelectionState{Provider: "openai", Model: "gpt-b", Effort: "high", Set: true}, settings.Selection,
		"/model marks the conversation's model current")

	// The id asked about is the one answered: another conversation's row is
	// not this surface's, even while this surface is looking at s1.
	other, err := s.ModelSettings("other-session")
	require.NoError(t, err)
	require.Equal(t, "gpt-a", other.Selection.Model, "/model answers for the session it was asked about")

	// A row the config no longer offers resolves to the published selection,
	// which is also what a conversation with no row at all answers.
	save("s1", "openai", "gpt-gone", "")
	require.Equal(t, "openai/gpt-a", s.CurrentModelOption())
	require.Equal(t, "", s.CurrentModelReasoningEffort())
	require.Equal(t, "gpt-a", cliResultModel(s, "s1"))
}

// TestChooseModelEffortLeavesTheConfigFileAlone pins the effort half of the
// same contract: the picked effort lands on this conversation's row and its
// runtime, while the provider record in the shared configuration file — its
// endpoint, API path and configured effort — keeps exactly what it had.
func TestChooseModelEffortLeavesTheConfigFileAlone(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	model := codeModelID("5.3")
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    model,
		APIKey:   "${OPENAI_API_KEY}",
		BaseURL:  "https://fast.example/v1",
		APIPath:  "/responses",
		Params:   appcfg.LLMRequestParams(`{"stream":true,"reasoning":{"effort":"medium"}}`),
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main": {
			DefaultModel: "llm-1",
		},
	}}}
	require.NoError(t, appcfg.Save(filepath.Join(home, "forebrain.yaml"), cfg))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s := sessionEnv{
		Home:      home,
		SQL:       db,
		SessStore: state.NewSessionStore(db, "main"),
		Config:    cfg,
		Runner:    &run.Runner{Deps: (&run.Deps{}).WithConfig(&cfg)},
	}.session()

	picked := chooseInSession(t, s, "model", "openai/"+model)
	require.Equal(t, "", picked.Reply, "re-picking the model in force changes nothing")
	require.NotNil(t, picked.Picker)
	require.Equal(t, "model-effort", picked.Picker.Command)
	var xhigh string
	for _, item := range picked.Picker.Items {
		require.Equal(t, item.Label == "medium", item.Current)
		if item.Label == "xhigh" {
			xhigh = item.Value
		}
	}
	require.Equal(t, "Reasoning effort set to xhigh.", chooseInSession(t, s, "model-effort", xhigh).Reply,
		"the reply names the level by the wire value the request carries")

	// The effort is this conversation's, so its row carries it.
	sel := s.sessionModelState("s1")
	require.True(t, sel.Set)
	require.Equal(t, model, sel.Model)
	require.Equal(t, "xhigh", sel.Effort)

	got := s.cfg().LLMModels[0]
	require.Equal(t, "https://fast.example/v1", got.BaseURL)
	require.Equal(t, "/responses", got.APIPath)
	require.JSONEq(t, `{"stream":true,"reasoning":{"effort":"medium"}}`, string(got.Params), "the configured model table was rewritten")
}

// TestChooseModelInTheTerminalLeavesTheConfigFileAlone pins the terminal half
// of the cross-process contract: /model applies the picked entry — its
// credentials, endpoint, API path and configured effort — to this
// conversation's runtime and records it on the session's row, and the shared
// configuration file keeps both its bytes and its provider order. Rewriting
// it is what used to retarget other processes and their conversations.
func TestChooseModelInTheTerminalLeavesTheConfigFileAlone(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"}, appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-4o-mini",
		APIKey:   "${OPENAI_API_KEY}",
		BaseURL:  "https://fast.example/v1",
		APIPath:  "/responses",
		Params:   appcfg.LLMRequestParams(`{"stream":true,"reasoning":{"effort":"high"}}`),
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
			},
		},
	}
	require.NoError(t, appcfg.Save(filepath.Join(home, "forebrain.yaml"), cfg))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s := sessionEnv{
		Home:      home,
		SQL:       db,
		SessStore: state.NewSessionStore(db, "main"),
		Config:    cfg,
		Runner:    &run.Runner{Deps: (&run.Deps{AgentName: "main"}).WithConfig(&cfg)},
	}.session()

	require.Equal(t, "Switched to openai/gpt-4o-mini.", chooseInSession(t, s, "model", modelLabel(t, s, "openai/gpt-4o-mini")).Reply)

	// The choice is this conversation's, resolved against the picked entry:
	// model and its configured effort, which is what its next request carries.
	sel := s.sessionModelState("s1")
	require.True(t, sel.Set)
	require.Equal(t, "gpt-4o-mini", sel.Model)
	require.Equal(t, "high", sel.Effort)

	// It is durable for this conversation, and nowhere else.
	row, ok, err := s.sessStore().SessionModelSelection(context.Background(), "s1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "gpt-4o-mini", row.Model)
	require.Equal(t, "high", row.Effort)

	got := s.cfg().LLMModels[0]
	require.Equal(t, "gpt-4o", got.Model, "the configured model table was rewritten")
	require.Empty(t, got.BaseURL)
}

// TestChooseModelResolvesAgainstTheActiveAgent pins that /model offers and
// applies the active agent's providers, not main's: the pick lands on this
// conversation's row with that agent's provider record, and neither agent's
// entry moves in the shared file.
func TestChooseModelResolvesAgainstTheActiveAgent(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-key")
	home := t.TempDir()
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-4o",
	}, appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-4o"}, appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-4o-mini",
		APIKey:   "${OPENAI_API_KEY}",
		BaseURL:  "https://writer.example/v1",
		Params:   appcfg.LLMRequestParams(`{"stream":true}`),
	}),
		Agents: appcfg.AgentsSection{
			Definitions: map[string]appcfg.AgentDefinition{
				"main": {
					DefaultModel: "llm-1",
				},
				"writer": {
					DefaultModel: "llm-2",
				},
			},
		},
	}
	require.NoError(t, appcfg.Save(filepath.Join(home, "forebrain.yaml"), cfg))
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	s := sessionEnv{
		Home:      home,
		SQL:       db,
		SessStore: state.NewSessionStore(db, "main"),
		Config:    cfg,
		Runner:    &run.Runner{Deps: (&run.Deps{AgentName: "writer"}).WithConfig(&cfg)},
	}.session()

	require.Equal(t, "Switched to openai/gpt-4o-mini.", chooseInSession(t, s, "model", modelLabel(t, s, "openai/gpt-4o-mini")).Reply)

	// The pick resolved against writer's entry, not main's: the reason the
	// row names gpt-4o-mini while main only offers gpt-4o.
	sel := s.sessionModelState("s1")
	require.True(t, sel.Set)
	require.Equal(t, "gpt-4o-mini", sel.Model)

	require.Equal(t, "gpt-4o", s.cfg().LLMModels[0].Model)
	got := s.cfg().LLMModels[1]
	require.Equal(t, "gpt-4o", got.Model, "the configured model table was rewritten")
	require.Empty(t, got.BaseURL)
}

func TestChatSessionProjectContextAddendumUsesLaunchRootNotGitAncestor(t *testing.T) {
	home := t.TempDir()
	rawProjectRoot := filepath.Join(home, "src", "demo")
	nested := filepath.Join(rawProjectRoot, "cmd", "tui")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	// A .git marker above the launch directory must not be walked up to: the
	// directory the TUI was started in is the project (R2).
	runInDir(t, rawProjectRoot, "git", "init")
	t.Chdir(nested)

	s := &ChatSession{cards: testStepCards}
	s.WorkingDir = nested

	out, err := s.projectContextPreHook(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "go test")
	require.NoError(t, err)
	require.Equal(t, "go test", out.Text)
	require.Contains(t, out.SystemAddendum, "<project_context>")
	require.Contains(t, out.SystemAddendum, "project_root: "+nested+"\n")
	require.NotContains(t, out.SystemAddendum, "project_root: "+rawProjectRoot+"\n")
	require.Contains(t, out.SystemAddendum, "current_working_directory: "+nested)
	require.Contains(t, out.SystemAddendum, "Use project_root for project-relative shell commands")
	// The terminal is already at the project root, so no cd is needed.
	require.Contains(t, out.SystemAddendum, "without `cd "+nested+" &&`")
}

func TestChatSessionProjectContextAddendumNamesProjectAttachmentsDir(t *testing.T) {
	projectRoot := t.TempDir()
	t.Chdir(projectRoot)

	s := &ChatSession{cards: testStepCards}
	s.WorkingDir = projectRoot

	out, err := s.projectContextPreHook(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "look at my screenshot")
	require.NoError(t, err)
	require.Contains(t, out.SystemAddendum, "Pasted screenshots and images are saved under "+filepath.Join(projectRoot, ".forebrain", "attachments")+" (not ~/.forebrain/attachments)")
	require.Contains(t, out.SystemAddendum, "never guess ~/.forebrain/attachments")
}

func TestChatSessionProjectContextAddendumOmitsProjectRootCDHintWhenTerminalCWDIsNotProjectRoot(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "src", "demo")
	nested := filepath.Join(projectRoot, "cmd", "tui")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	t.Chdir(nested)

	s := &ChatSession{cards: testStepCards}
	// The launch directory is the project root (R2); the terminal, meanwhile,
	// sits in a subdirectory, so the "already there" cd hint must not appear.
	s.WorkingDir = projectRoot

	out, err := s.projectContextPreHook(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "go test")
	require.NoError(t, err)
	require.Contains(t, out.SystemAddendum, "project_root: "+projectRoot)
	require.Contains(t, out.SystemAddendum, "current_working_directory: "+nested)
	require.NotContains(t, out.SystemAddendum, "without `cd ")
}

func TestChatSessionProjectContextAddendumAddsProjectRootCDHintWhenTerminalCWDIsProjectRoot(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "src", "demo")
	require.NoError(t, os.MkdirAll(projectRoot, 0o755))
	t.Chdir(projectRoot)

	s := &ChatSession{cards: testStepCards}
	s.WorkingDir = projectRoot

	out, err := s.projectContextPreHook(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "go test")
	require.NoError(t, err)
	require.Contains(t, out.SystemAddendum, "project_root: "+projectRoot)
	require.Contains(t, out.SystemAddendum, "current_working_directory: "+projectRoot)
	require.Contains(t, out.SystemAddendum, "without `cd "+projectRoot+" &&`")
}

func TestChatSessionProjectContextAddendumDoesNotFallbackCurrentWorkingDirectory(t *testing.T) {
	home := t.TempDir()
	projectRoot := filepath.Join(home, "src", "demo")
	require.NoError(t, os.MkdirAll(projectRoot, 0o755))
	origGetwd := projectContextGetwd
	projectContextGetwd = func() (string, error) {
		return "", os.ErrNotExist
	}
	t.Cleanup(func() {
		projectContextGetwd = origGetwd
	})

	s := &ChatSession{cards: testStepCards}
	s.WorkingDir = projectRoot

	out, err := s.projectContextPreHook(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "go test")
	require.NoError(t, err)
	require.Equal(t, "go test", out.Text)
	require.Empty(t, out.SystemAddendum)
}

func TestOpenChatSessionWiresProjectContextPreHook(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	projectRoot := filepath.Join(home, "src", "demo")
	require.NoError(t, os.MkdirAll(projectRoot, 0o755))
	runInDir(t, projectRoot, "git", "init")

	// Exercise the real production entry point, which reports an agent it cannot
	// build rather than returning a session with nothing behind it. The config
	// therefore has to be one that loads: this test is about the project-context
	// hook, not about what a broken configuration does.
	cfg := testConfig()
	s, err := OpenChatSessionWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	defer s.Close()
	s.WorkingDir = projectRoot

	out, err := s.pipe().Run(context.Background(), "pre", hook.HookContext{SessionID: "s1", Channel: "tui"}, "pwd")
	require.NoError(t, err)
	require.Contains(t, out.SystemAddendum, "<project_context>")
	require.Contains(t, out.SystemAddendum, "project_root: "+projectRoot)
}

// TestAdoptLaunchProjectRegistersTheLaunchDirectory pins the TUI launch
// contract (R2): the directory the session was opened on becomes a project for
// the active primary agent, the session points at it, and conversations the
// session creates are filed under it.
func TestAdoptLaunchProjectRegistersTheLaunchDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	// A gitless subdirectory of a larger checkout: it is the project, and the
	// enclosing checkout is not walked up to.
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	sub := filepath.Join(repo, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))

	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), sub)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	require.NotEmpty(t, s.ProjectID)

	projects := state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName)
	project, err := projects.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, "sub", project.Name)

	// A conversation the surface starts is born under the project.
	require.NoError(t, s.sessStore().Ensure(ctx, "new-conv", "new-conv"))
	var projectID string
	require.NoError(t, s.Env.SQL.QueryRowContext(ctx, `SELECT COALESCE(project_id,'') FROM fb_sessions WHERE id='new-conv'`).Scan(&projectID))
	require.Equal(t, s.ProjectID, projectID)
}

// TestAdoptLaunchProjectUsesGitAwareDefaultType pins the launch default the
// two surfaces share (owner 2026-10-27): a folder not registered as a project
// yet is adopted as coding inside a Git worktree and office elsewhere, and an
// already-registered project is never reclassified by a later adoption.
func TestAdoptLaunchProjectUsesGitAwareDefaultType(t *testing.T) {
	ctx := context.Background()

	// A non-Git launch directory adopts as office.
	plainHome := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", plainHome)
	plain := t.TempDir()
	plainSession, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), plain)
	require.NoError(t, err)
	defer plainSession.Close()
	require.NoError(t, plainSession.AdoptLaunchProject(ctx))
	projects := state.NewProjectStore(plainSession.Env.SQL, plainSession.Env.Deps.AgentName)
	plainProject, err := projects.Get(ctx, plainSession.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeOffice, plainProject.ProjectType)

	// A Git subdirectory adopts as coding.
	gitHome := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", gitHome)
	repo := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	sub := filepath.Join(repo, "sub")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	gitSession, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), sub)
	require.NoError(t, err)
	defer gitSession.Close()
	require.NoError(t, gitSession.AdoptLaunchProject(ctx))
	gitProjects := state.NewProjectStore(gitSession.Env.SQL, gitSession.Env.Deps.AgentName)
	gitProject, err := gitProjects.Get(ctx, gitSession.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeCoding, gitProject.ProjectType)

	// Adopting again never reclassifies the registered project: the .git
	// marker is read once, when the row is inserted.
	require.NoError(t, os.Mkdir(filepath.Join(plain, ".git"), 0o755))
	require.NoError(t, plainSession.AdoptLaunchProject(ctx))
	reread, err := projects.Get(ctx, plainSession.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeOffice, reread.ProjectType)
}

// TestBindingANewConversationUsesTheProjectsType pins the first turn of a new
// conversation in an office project. The launch binds the conversation before
// the first turn creates its row, so nothing is frozen yet and the binding has
// to be built with the project's current type — the type the row is about to
// freeze. Reading the missing row as coding is how a new office conversation's
// first turn ran the coding prompt and tool table (plans/145).
func TestBindingANewConversationUsesTheProjectsType(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	// Not a Git worktree: the launch directory is adopted as office.
	launch := t.TempDir()
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), launch)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	projects := state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName)
	project, err := projects.Get(ctx, s.ProjectID)
	require.NoError(t, err)
	require.Equal(t, state.ProjectTypeOffice, project.ProjectType)

	// The conversation is an id only: its row arrives with the first turn.
	const sid = "new-cli-conversation"
	var rows int
	require.NoError(t, s.Env.SQL.QueryRowContext(ctx,
		dbx.Rebind(dbx.DialectOf(s.Env.SQL), `SELECT COUNT(*) FROM fb_sessions WHERE id=?`), sid).Scan(&rows))
	require.Zero(t, rows, "the conversation has no row before its first turn")

	require.NoError(t, s.BindConversationRuntime(ctx, sid))
	bound, ok := s.Env.BoundRunnerForSession(ctx, sid)
	require.True(t, ok)
	require.NotNil(t, bound)
	require.NotSame(t, s.runner(), bound)
	require.Equal(t, state.ProjectTypeOffice, bound.ProjectType(),
		"a new conversation must be bound with the type it is about to freeze")
}

// sessionIDsOf maps a session list to the ids it holds, for membership checks.
func sessionIDsOf(list []state.SessionSummary) []string {
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, item.ID)
	}
	return out
}

// TestResumeListsOnlyTheSessionsProject pins /resume's scope: a session bound
// to a project lists only that project's conversations, not the agent's other
// projects'.
func TestResumeListsOnlyTheSessionsProject(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	launch := t.TempDir()
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), launch)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))

	projects := state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName)
	other, _, err := projects.FindOrCreateByRoot(ctx, t.TempDir(), state.CreateProjectInput{})
	require.NoError(t, err)

	sessions := s.sessStore()
	require.NoError(t, sessions.Ensure(ctx, "cur", "cur")) // born under the launch project
	require.NoError(t, sessions.Ensure(ctx, "oth", "oth"))
	// Both are conversations because they hold a message; a session with no
	// message is not listed by any list.
	_, err = sessions.Append(ctx, "cur", "user", "hello")
	require.NoError(t, err)
	_, err = sessions.Append(ctx, "oth", "user", "hello")
	require.NoError(t, err)
	require.NoError(t, projects.BindSession(ctx, "oth", other.ID))

	recent, err := s.ListSessionsRecent(ctx, 50)
	require.NoError(t, err)
	require.Contains(t, sessionIDsOf(recent), "cur")
	require.NotContains(t, sessionIDsOf(recent), "oth")

	paged, err := s.ListSessionsRecentPaged(ctx, 50, 0)
	require.NoError(t, err)
	require.Contains(t, sessionIDsOf(paged), "cur")
	require.NotContains(t, sessionIDsOf(paged), "oth")
}

// TestResumeListsOnlyConversationsWithMessages pins the panel's contract at
// the surface: /resume lists what the store returns, and a session that has
// not said anything yet is not something a person can resume — /new, /model
// and /migrate all create the row before the conversation exists.
func TestResumeListsOnlyConversationsWithMessages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	launch := t.TempDir()
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), launch)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))

	sessions := s.sessStore()
	require.NoError(t, sessions.Ensure(ctx, "empty", "empty"))
	require.NoError(t, sessions.Ensure(ctx, "talked", "talked"))
	_, err = sessions.Append(ctx, "talked", "user", "hello")
	require.NoError(t, err)

	recent, err := s.ListSessionsRecent(ctx, 50)
	require.NoError(t, err)
	require.Contains(t, sessionIDsOf(recent), "talked")
	require.NotContains(t, sessionIDsOf(recent), "empty")

	paged, err := s.ListSessionsRecentPaged(ctx, 50, 0)
	require.NoError(t, err)
	require.Contains(t, sessionIDsOf(paged), "talked")
	require.NotContains(t, sessionIDsOf(paged), "empty")
}

// TestResumeOnLaunchProjectRefusals pins the launch-time resume checks: a
// conversation from another project, one whose directory is gone, and a
// project-less workshop task are each refused, while a conversation in this
// launch directory is adopted and a missing session is left to the ordinary
// resume path.
func TestResumeOnLaunchProjectRefusals(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	launch := t.TempDir()
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), launch)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	projects := state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName)
	sessions := s.sessStore()

	// A conversation in another project is refused with its name and root.
	otherRoot := t.TempDir()
	other, _, err := projects.FindOrCreateByRoot(ctx, otherRoot, state.CreateProjectInput{Name: "elsewhere"})
	require.NoError(t, err)
	require.NoError(t, sessions.Ensure(ctx, "foreign", "foreign"))
	require.NoError(t, projects.BindSession(ctx, "foreign", other.ID))
	var foreign ErrResumeForeignProject
	require.ErrorAs(t, s.ResumeOnLaunchProject(ctx, "foreign"), &foreign)
	require.Equal(t, other.Root, foreign.Root)
	require.Equal(t, "elsewhere", foreign.Name)

	// A project-less conversation (a workshop task) is refused.
	require.NoError(t, sessions.EnsureAt(ctx, "workshop-1", "workshop-1", state.SessionBirth{Source: state.SessionSourceWorkshop}))
	require.NoError(t, projects.BindSession(ctx, "workshop-1", ""))
	var noProject ErrResumeNoProject
	require.ErrorAs(t, s.ResumeOnLaunchProject(ctx, "workshop-1"), &noProject)

	// A session id with no row has no project to check: the ordinary resume
	// path reports the missing session itself.
	require.NoError(t, s.ResumeOnLaunchProject(ctx, "does-not-exist"))

	// A conversation in this launch directory is adopted.
	require.NoError(t, sessions.Ensure(ctx, "here", "here"))
	require.NoError(t, s.ResumeOnLaunchProject(ctx, "here"))
}

// TestResumeOnLaunchProjectRefusesMissingDirectory pins the missing-directory
// refusal: a conversation whose project root no longer exists on disk cannot
// continue.
func TestResumeOnLaunchProjectRefusesMissingDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	launch := t.TempDir()
	s, err := OpenChatSessionWithConfigForProject(context.Background(), testConfig(), launch)
	require.NoError(t, err)
	defer s.Close()

	ctx := context.Background()
	require.NoError(t, s.AdoptLaunchProject(ctx))
	require.NoError(t, s.sessStore().Ensure(ctx, "gone", "gone"))

	// The launch directory vanished after the conversation was born.
	require.NoError(t, os.RemoveAll(launch))

	var missing ErrResumeProjectMissing
	require.ErrorAs(t, s.ResumeOnLaunchProject(ctx, "gone"), &missing)
}

func runInDir(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

// TestHandleStatusSlashReportsUnavailableInsteadOfPanicking mirrors the
// gateway's own regression test for the same shape of bug: HandleMCPSlash
// already guards mcpConfigFromChatSession(s) returning nil (a real, reachable
// state -- s.Env is nil before a session is fully opened, not a
// cannot-happen invariant), but HandleStatusSlash read
// cfg.Agents.Defaults.MCPServers unguarded, so /status crashed instead of
// reporting unavailable at exactly the moment a caller most wants a status
// reply.
func TestHandleStatusSlashReportsUnavailableInsteadOfPanicking(t *testing.T) {
	s := &ChatSession{cards: testStepCards}

	reply, handled := s.HandleStatusSlash("s1", "tui", false)
	require.True(t, handled)
	require.Contains(t, reply, "unavailable")
}

func TestHandleSandboxSlashStatus(t *testing.T) {
	s := sessionEnv{}.session()
	s.cfg().SandboxMode = appcfg.SandboxModeWorkspaceWrite
	s.cfg().SandboxWorkspaceWrite.WritableRoots = []string{"/tmp/allowed"}
	s.cfg().SandboxWorkspaceWrite.NetworkAccess = appcfg.BoolPtr(true)
	reply, handled := s.HandleSandboxSlash("s1", "tui", nil)
	require.True(t, handled)
	// The implicit writable roots are the platform's own: a Windows sandbox
	// grants the temp directory ($TMPDIR) but no /tmp, which is a unix
	// convention the platform does not have.
	wantFiles := "Files: commands can read files and change them only in the workspace, $TMPDIR, /tmp, /tmp/allowed."
	if runtime.GOOS == "windows" {
		wantFiles = "Files: commands can read files and change them only in the workspace, $TMPDIR, /tmp/allowed."
	}
	require.Contains(t, reply, wantFiles)
	require.Contains(t, reply, "Network: commands can reach the internet.")
	require.Contains(t, reply, "Enforcement: ")
	require.NotContains(t, reply, "_")
}

// /sandbox reports; it does not set. A mode argument is not a command here, and
// it must not reach the config file: moving the sandbox without the approval
// half is what produced a state no preset could name.
func TestHandleSandboxSlashDoesNotChangeMode(t *testing.T) {
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	body := "sandbox_mode: read-only\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(body), 0o600))
	s := sessionEnv{Home: home}.session()
	require.NoError(t, seedConfigFromFile(s))

	for _, mode := range []string{"workspace-write", "danger-full-access", "read-only"} {
		reply, handled := s.HandleSandboxSlash("s1", "tui", []string{mode})
		require.True(t, handled)
		require.NotContains(t, reply, "sandbox: updated", mode)
		require.Contains(t, reply, "Files: commands can read files but not change them.", mode)
	}

	require.Equal(t, appcfg.SandboxModeReadOnly, s.cfg().SandboxMode)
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
	s := sessionEnv{}.session()
	s.cfg().SandboxMode = appcfg.SandboxModeWorkspaceWrite
	reply, handled := s.HandleSandboxSlash("s1", "tui", nil)
	require.True(t, handled)
	require.Contains(t, reply, "Enforcement: nothing can enforce it here (")
	require.Contains(t, reply, "is not ")
	require.Contains(t, reply, "so commands that need it are refused.")
}

func TestApplySkillSelectionReturnsSkillMetadataWithoutAvailableActions(t *testing.T) {
	home := t.TempDir()
	skillPath := filepath.Join(home, "workspace", "skills", "demo", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(skillPath), 0o755))
	require.NoError(t, os.WriteFile(skillPath, []byte(`---
name: demo
description: test skill
allowed_tools: view bash
---

body`), 0o600))
	s := sessionEnv{Home: home}.session()
	out, err := s.ApplySkillSelection("demo")
	require.NoError(t, err)
	require.Contains(t, out, "skill: demo")
	require.Contains(t, out, "description: test skill")
	require.Contains(t, out, "origin: Agent")
	require.Contains(t, out, "allowed_tools: view bash")
	require.NotContains(t, out, "available_actions:")
}

func TestSkillsUsesSelectedPrimaryWorkspace(t *testing.T) {
	home := t.TempDir()
	cfg := appcfg.Root{}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {},
		"review": {Primary: true},
	}
	s := sessionEnv{Home: home, Config: cfg}.session()
	_, err := s.SwitchPrimaryAgent(context.Background(), "review")
	require.NoError(t, err)

	mainSkill := filepath.Join(home, "workspace", "skills", "demo", "SKILL.md")
	reviewSkill := filepath.Join(home, "workspaces", "review", "skills", "demo", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(mainSkill), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Dir(reviewSkill), 0o755))
	require.NoError(t, os.WriteFile(mainSkill, []byte(`---
name: demo
description: main skill
---

main`), 0o600))
	require.NoError(t, os.WriteFile(reviewSkill, []byte(`---
name: demo
description: review skill
---

review`), 0o600))

	out, err := s.ApplySkillSelection("demo")
	require.NoError(t, err)
	require.Contains(t, out, "description: review skill")
	require.Contains(t, filepath.ToSlash(out), "/workspaces/review/skills/demo")
	require.NotContains(t, out, "description: main skill")
}

func TestSkillToggleLifecycle(t *testing.T) {
	home := t.TempDir()
	turn.ResetDynamic()
	t.Cleanup(turn.ResetDynamic)

	// The skill runtime, the toggle store, and the picker key a skill by its
	// canonical spelling (skill.CanonicalSkillPath): absolute, cleaned, and
	// symlink-resolved. t.TempDir() on macOS returns the /var/folders/...
	// symlink form while the loader answers with /private/var/..., so the
	// expectation has to go through the same normalization the system uses.
	skillPath := skill.CanonicalSkillPath(
		filepath.Join(home, "workspace", "skills", "demo-opt", "SKILL.md"))
	require.NotEmpty(t, skillPath)
	require.NoError(t, os.MkdirAll(filepath.Dir(skillPath), 0o755))
	require.NoError(t, os.WriteFile(skillPath, []byte(`---
name: demo-opt
description: toggle demo
---
body`), 0o600))
	s := sessionEnv{Home: home}.session()
	options := s.AvailableSkillToggleOptions()
	require.NotEmpty(t, options)
	var targetFound bool
	for _, option := range options {
		if option.Name != "demo-opt" {
			continue
		}
		targetFound = true
		require.True(t, option.Enabled)
		break
	}
	require.True(t, targetFound)

	msg, err := s.ApplySkillEnabledSelection(nil)
	require.NoError(t, err)
	require.Contains(t, msg, "skills: updated enabled set (")
	// A disabled skill's command is no command at all, so the terminal
	// refuses the name and says so: that refusal is how the user finds out
	// the skill is off. The web chat has no such refusal — there the name
	// is the user's own text and goes to the model as it is (owner
	// 2026-12-09) — so this leg asks the terminal.
	res := turn.Execute(turn.Context{Home: home, SessionID: "s1", Surface: turn.SurfaceTUI}, "/demo-opt target")
	require.True(t, res.Handled)
	require.Contains(t, res.Reply, "There is no /demo-opt")

	msg, err = s.ApplySkillEnabledSelection([]string{filepath.Dir(skillPath)})
	require.NoError(t, err)
	require.Contains(t, msg, "skills: updated enabled set (")
	res = turn.Execute(turn.Context{Home: home, SessionID: "s1", Surface: turn.SurfaceWebChat}, "/demo-opt target")
	require.True(t, res.Handled)
	require.True(t, res.ShouldContinueRun)
	require.Equal(t, "target", res.ContinueInput)
	require.Equal(t, "demo-opt", res.SkillName)
	require.Equal(t, skillPath, res.SkillPath)

	st, err := skill.Load(home)
	require.NoError(t, err)
	require.False(t, st.Disabled[filepath.Dir(skillPath)])
}

func TestInstallSkillPackageMessageListsMultipleInstalledSkills(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "cc-skills-golang")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "skills", "golang-cli"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(repo, "skills", "golang-testing"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "skills", "golang-cli", "SKILL.md"), []byte(`---
name: golang-cli
description: cli
---
body`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "skills", "golang-testing", "SKILL.md"), []byte(`---
name: golang-testing
description: testing
---
body`), 0o600))
	cmd := exec.Command("git", "init")
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	cmd = exec.Command("git", "add", ".")
	cmd.Dir = repo
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	cmd = exec.Command("git", "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "init")
	cmd.Dir = repo
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	s := sessionEnv{Home: home}.session()
	done := make(chan SkillInstallDoneMsg, 1)
	s.PrependUINotify(func(msg any) {
		if finished, ok := msg.(SkillInstallDoneMsg); ok {
			select {
			case done <- finished:
			default:
			}
		}
	})
	s.InstallSkillPackageAsync(context.Background(), fileSourceRef(repo), "workspace")
	var finished SkillInstallDoneMsg
	select {
	case finished = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("install never reported completion")
	}
	require.NoError(t, finished.Err)
	require.Equal(t, "installed 2 skills", finished.Summary)
	require.Contains(t, finished.Report, "names: golang-cli, golang-testing")
	require.Contains(t, finished.Report, "source: git_repo")
}

// The install is a background job precisely so the surface keeps running, so
// the card it drives has to report itself while the package is still being
// fetched rather than only once the fetch is over.
func TestInstallSkillPackageAsyncReportsProgressBeforeCompletion(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home}.session()
	progress := make(chan SkillInstallProgressMsg, 8)
	s.PrependUINotify(func(msg any) {
		if checkpoint, ok := msg.(SkillInstallProgressMsg); ok {
			select {
			case progress <- checkpoint:
			default:
			}
		}
	})
	done := make(chan SkillInstallDoneMsg, 1)
	s.PrependUINotify(func(msg any) {
		if finished, ok := msg.(SkillInstallDoneMsg); ok {
			select {
			case done <- finished:
			default:
			}
		}
	})
	s.InstallSkillPackageAsync(context.Background(), fileSourceRef(filepath.Join(home, "missing-repo")), "workspace")
	select {
	case first := <-progress:
		require.NotEmpty(t, first.ID)
		require.NotEmpty(t, first.Phase)
	case <-time.After(5 * time.Second):
		t.Fatal("install never reported a first checkpoint")
	}
	// The install writes into the workspace under home, and home is a TempDir
	// this test's cleanup removes. Returning on the first checkpoint left that
	// goroutine writing into a directory being deleted, which fails the test
	// from the cleanup rather than from anything it asserted.
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("install never finished")
	}
}

// A failed install still has to close its card: the running card is the same
// block, and leaving it unfinished would animate forever.
func TestInstallSkillPackageAsyncReportsFailure(t *testing.T) {
	home := t.TempDir()
	s := sessionEnv{Home: home}.session()
	done := make(chan SkillInstallDoneMsg, 1)
	s.PrependUINotify(func(msg any) {
		if finished, ok := msg.(SkillInstallDoneMsg); ok {
			select {
			case done <- finished:
			default:
			}
		}
	})
	s.InstallSkillPackageAsync(context.Background(), fileSourceRef(filepath.Join(home, "missing-repo")), "workspace")
	select {
	case finished := <-done:
		require.Error(t, finished.Err)
	case <-time.After(30 * time.Second):
		t.Fatal("failed install never reported completion")
	}
}

// /memories opens the memory panel, where memory files are viewed and managed.
// The engine's own answer to the line — the one the terminal never shows,
// because its dispatcher opens the panel first — has to say the same thing,
// and an argument gets the refusal every no-argument command is given.
func TestHandleMemoriesSlashReplyMatchesThePanel(t *testing.T) {
	s := sessionEnv{}.session()
	reply, handled := s.HandleMemoriesSlash(context.Background(), "s1", "tui", nil)
	require.True(t, handled)
	require.Equal(t, "Open the memory panel to view and manage memory files.", reply)

	reply, handled = s.HandleMemoriesSlash(context.Background(), "s1", "tui", []string{"an-arg"})
	require.True(t, handled)
	require.Equal(t, "/memories does not accept inline arguments. Type just /memories.", reply)
}
