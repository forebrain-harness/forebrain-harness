package turn

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/stretchr/testify/require"
)

func TestListSlashCommandsFiltersByPrefix(t *testing.T) {
	// /plan is terminal-only now; the prefix filter and its full record are
	// exercised on the surface that still offers it.
	records := ListSlashCommands(SurfaceTUI, "pl", DiscoveryOptions{})
	require.Len(t, records, 1)
	require.Equal(t, "plan", records[0].Name)
	require.Equal(t, "plan", records[0].CanonicalName)
	require.Equal(t, "agent", records[0].Category)
	require.Equal(t, "inject-prompt", records[0].ActionKind)
	require.NotEmpty(t, records[0].ArgumentHint)
	require.NotEmpty(t, records[0].AllowedModes)
}

func TestListSlashCommandsSideConversationFiltersToSafeCommands(t *testing.T) {
	// /status is the one built-in safe in a side conversation, and it is
	// terminal-only now, so the filter is exercised on the terminal.
	records := ListSlashCommands(SurfaceTUI, "", DiscoveryOptions{SideConversation: true})
	require.NotEmpty(t, records)
	names := make(map[string]bool, len(records))
	for _, r := range records {
		names[r.Name] = true
	}
	require.True(t, names["status"])
	require.False(t, names["plan"])
	require.False(t, names["new"])

	// The web chat's remaining built-ins (/compact, /init, /goal) are none of
	// them side-conversation safe, so a web side conversation offers no built-in.
	web := make(map[string]bool)
	for _, r := range ListSlashCommands(SurfaceWebChat, "", DiscoveryOptions{SideConversation: true}) {
		web[r.Name] = true
	}
	require.False(t, web["status"])
	require.False(t, web["compact"])
	require.False(t, web["init"])
	require.False(t, web["goal"])
}

func TestExecuteSlashCommandDelegatesToUnifiedExecutor(t *testing.T) {
	res := ExecuteSlashCommand(Context{
		Home:      t.TempDir(),
		SessionID: "s1",
		Surface:   SurfaceWebChat,
	}, "/approvals")

	// The web chat has no command by that name, so the line is the user's
	// own text and goes to the model as it is (owner 2026-12-09).
	require.False(t, res.Handled)
	require.Empty(t, res.Reply)

	// The terminal answers the same line with the executor's own discovery
	// reply, which is what the facade above hands back unchanged.
	term := ExecuteSlashCommand(Context{
		Home:      t.TempDir(),
		SessionID: "s1",
		Surface:   SurfaceTUI,
	}, "/approvals")
	require.True(t, term.Handled)
	require.Contains(t, term.Reply, "There is no /approvals")
}

func TestServiceSlashFacadeDelegatesToUnifiedRegistryAndExecutor(t *testing.T) {
	svc := New(nil)

	records := svc.ListSlashCommands(SurfaceTUI, "pl", DiscoveryOptions{})
	require.Len(t, records, 1)
	require.Equal(t, "plan", records[0].Name)

	res := svc.ExecuteSlashCommand(Context{
		Home:      t.TempDir(),
		SessionID: "s1",
		Surface:   SurfaceWebChat,
	}, "/approvals")
	// The web chat has no command by that name: the line goes to the model
	// as it is (owner 2026-12-09).
	require.False(t, res.Handled)
	require.Empty(t, res.Reply)
}

func TestCommandServiceUsesCanonicalExecutor(t *testing.T) {
	service := CommandService{}
	// The web chat has no command by that name: the line goes to the model
	// as it is (owner 2026-12-09).
	res := service.Execute(Context{Surface: SurfaceWebChat}, "/unknown")
	require.False(t, res.Handled)
	require.Empty(t, res.Reply)

	// The terminal answers it with the canonical executor's own reply.
	term := service.Execute(Context{Surface: SurfaceTUI}, "/unknown")
	require.True(t, term.Handled)
	require.Contains(t, term.Reply, "There is no /unknown")
}

// recordingSlashHandlers implements every shared slash handler interface and
// records what it was asked to do. It stands in for a surface, so the same
// instance can answer both a terminal and a web-chat Context.
type recordingSlashHandlers struct {
	calls     []string
	selection ModelSelectionState
	selectErr error
	// chosen is what each SelectModel was handed, whole: a surface persists the
	// row id it carries, which the call log's "provider/model" note cannot show.
	chosen []ModelChoice
	// settings, when set, answers ModelSettings in place of the built-in
	// fixture config (tests that drive the file-writing half install it).
	settings func(sessionID string) (ModelSettings, error)
}

func (r *recordingSlashHandlers) record(name, sessionID string, args []string) (string, bool) {
	r.calls = append(r.calls, name+"("+sessionID+","+strings.Join(args, " ")+")")
	return name + ": ok", true
}

func (r *recordingSlashHandlers) HandleCompactSlash(_ context.Context, sessionID, _ string, args []string) (string, bool) {
	return r.record("compact", sessionID, args)
}
func (r *recordingSlashHandlers) HandleClearSlash(_ context.Context, sessionID, _ string, args []string) (string, bool) {
	return r.record("clear", sessionID, args)
}
func (r *recordingSlashHandlers) HandleContextSlash(_ context.Context, sessionID, _ string, args []string) (string, bool) {
	return r.record("context", sessionID, args)
}
func (r *recordingSlashHandlers) HandleMemoriesSlash(_ context.Context, sessionID, _ string, args []string) (string, bool) {
	return r.record("memories", sessionID, args)
}
func (r *recordingSlashHandlers) HandleStatusSlash(sessionID, _ string, side bool) (string, bool) {
	if side {
		return r.record("status", sessionID, []string{"side"})
	}
	return r.record("status", sessionID, nil)
}
func (r *recordingSlashHandlers) HandlePermissionsSlash(sessionID, _ string, args []string) (string, bool) {
	return r.record("permissions", sessionID, args)
}
func (r *recordingSlashHandlers) HandleMCPSlash(sessionID, _ string) (string, bool) {
	return r.record("mcp", sessionID, nil)
}
func (r *recordingSlashHandlers) HandleSandboxSlash(sessionID, _ string, args []string) (string, bool) {
	return r.record("sandbox", sessionID, args)
}
func (r *recordingSlashHandlers) ModelSettings(sessionID string) (ModelSettings, error) {
	r.record("model", sessionID, nil)
	if r.settings != nil {
		return r.settings(sessionID)
	}
	cfg := &appcfg.Root{
		LLMModels: turnModelRows(
			appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-5"},
			appcfg.AgentLLMProviderConfig{Provider: "deepseek", Model: "deepseek-chat"},
		),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {Primary: true},
		}},
	}
	return ModelSettings{Config: cfg, AgentName: "main", Selection: r.selection}, nil
}
func (r *recordingSlashHandlers) SelectModel(_ context.Context, sessionID string, choice ModelChoice, effort *string) error {
	r.chosen = append(r.chosen, choice)
	r.record("select", sessionID, []string{choice.Provider + "/" + choice.Model})
	if effort != nil {
		r.record("select-effort", sessionID, []string{*effort})
	}
	return r.selectErr
}
func (r *recordingSlashHandlers) PrimaryAgents() ([]PrimaryAgent, error) {
	r.record("agents", "", nil)
	return []PrimaryAgent{{ID: "main", WorkspaceRoot: "/w/main", Active: true}, {ID: "ops", WorkspaceRoot: "/w/ops"}}, nil
}
func (r *recordingSlashHandlers) SwitchPrimaryAgent(_ context.Context, id string) (PrimaryAgent, error) {
	r.record("switch", id, nil)
	return PrimaryAgent{ID: id, WorkspaceRoot: "/w/" + id, Active: true}, nil
}

func contextForSurface(h *recordingSlashHandlers, surface Surface, channel, home string) Context {
	return Context{
		CommandContext: context.Background(),
		Home:           home,
		StateRoot:      home,
		SessionID:      "sid-1",
		Channel:        channel,
		Surface:        surface,
		Compact:        h,
		Clear:          h,
		ContextDebug:   h,
		Status:         h,
		Permissions:    h,
		MCP:            h,
		Sandbox:        h,
		Model:          h,
		Agent:          h,
		Memories:       h,
	}
}

// TestSharedSlashCommandsDispatchIdenticallyOnBothSurfaces is P4-11's contract:
// the built-ins both surfaces offer (/compact, /init, /goal — every other
// built-in is terminal-only now) must reach the same handler with the same
// arguments and produce the same canonical Result, whichever surface asked.
//
// It compares the canonical fields, not the reply text -- a surface is allowed
// to render differently (the web chat fences a diff, the terminal does not),
// but it is not allowed to route, parse, or decide differently. Any surface
// special-case added inside the dispatcher fails this.
func TestSharedSlashCommandsDispatchIdenticallyOnBothSurfaces(t *testing.T) {
	home := t.TempDir()
	inputs := []string{
		"/compact too long",
		"/compact",
		"/init",
		"/goal ship the feature",
		"/goal",
	}
	for _, input := range inputs {
		t.Run(strings.TrimPrefix(strings.Fields(input)[0], "/"), func(t *testing.T) {
			term := &recordingSlashHandlers{}
			web := &recordingSlashHandlers{}
			termRes := Execute(contextForSurface(term, SurfaceTUI, "tui", home), input)
			webRes := Execute(contextForSurface(web, SurfaceWebChat, "webchat", home), input)

			// Inject-prompt commands (/init, /goal <objective>) answer with
			// Handled=false and a continuation on both surfaces alike; the
			// contract is that the flag matches, not that it is true.
			if termRes.Handled != webRes.Handled {
				t.Fatalf("%q handled differently: terminal=%v web=%v",
					input, termRes.Handled, webRes.Handled)
			}
			if !slices.Equal(term.calls, web.calls) {
				t.Fatalf("%q dispatched differently: terminal=%v web=%v", input, term.calls, web.calls)
			}
			if termRes.ShouldContinueRun != webRes.ShouldContinueRun ||
				termRes.ContinueInput != webRes.ContinueInput ||
				termRes.SessionChanged != webRes.SessionChanged ||
				termRes.ModeChanged != webRes.ModeChanged ||
				termRes.Mode != webRes.Mode ||
				termRes.ForcePlan != webRes.ForcePlan ||
				!reflect.DeepEqual(termRes.Picker, webRes.Picker) {
				t.Fatalf("%q canonical outcome differs:\n terminal=%+v\n web=%+v", input, termRes, webRes)
			}
		})
	}
}

// baseArgTestContext is a Context with no handlers wired: every command that
// needs a surface service answers "unavailable", never with a usage error.
// That is exactly the seam the consistency contract needs — whether a parser
// refuses an argument is independent of whether a handler is present.
func baseArgTestContext(t *testing.T) Context {
	return Context{
		CommandContext: context.Background(),
		Surface:        SurfaceTUI,
		Channel:        "tui",
		SessionID:      "s1",
		// Mode and plan writes must land in a temp root, never in the source
		// tree: the bare-form probe below exercises /plan, which switches
		// mode on entry.
		StateRoot: t.TempDir(),
	}
}

// usageReply reports whether a reply is a usage refusal: the one outcome the
// hint-and-parser contract forbids for a hinted example.
func usageReply(name, reply string) bool {
	return strings.Contains(reply, "usage") ||
		strings.Contains(reply, "takes no arguments") ||
		strings.Contains(reply, "does not accept inline arguments") ||
		strings.HasPrefix(reply, "/"+name)
}

// TestArgumentHintsMatchParsers is the single source of truth guarding
// R-args: the hint a user sees and the arguments a parser accepts can never
// drift apart, because both sides are derived from this table.
func TestArgumentHintsMatchParsers(t *testing.T) {
	for _, cmd := range commands {
		switch {
		case cmd.SupportsInlineArgs && strings.TrimSpace(cmd.ArgumentHint) == "":
			t.Errorf("/%s accepts inline args but shows no hint", cmd.Name)
		case !cmd.SupportsInlineArgs && strings.TrimSpace(cmd.ArgumentHint) != "":
			t.Errorf("/%s shows a hint %q but refuses inline args", cmd.Name, cmd.ArgumentHint)
		}
	}
}

// TestNoArgCommandsRefuseAnyArgument drives every no-argument command with an
// argument: the reply must be the inline-args refusal, never a partial
// execution or a different usage line.
func TestNoArgCommandsRefuseAnyArgument(t *testing.T) {
	for _, cmd := range commands {
		if cmd.SupportsInlineArgs {
			continue
		}
		res := Execute(baseArgTestContext(t), "/"+cmd.Name+" an-arg")
		if !res.Handled && !res.ShouldContinueRun {
			t.Errorf("/%s an-arg: not handled", cmd.Name)
			continue
		}
		if !strings.Contains(res.Reply, "does not accept inline arguments") {
			t.Errorf("/%s an-arg = %q, want the inline-args refusal", cmd.Name, res.Reply)
		}
		// The bare form must not be a usage error on its own.
		bare := Execute(baseArgTestContext(t), "/"+cmd.Name)
		if !bare.Handled && !bare.ShouldContinueRun {
			// Inject-prompt commands (init, plan) legitimately answer with
			// ShouldContinueRun instead of Handled.
			t.Errorf("/%s: not handled", cmd.Name)
		}
		if strings.HasPrefix(strings.ToLower(bare.Reply), "usage") || strings.Contains(bare.Reply, ": usage") {
			t.Errorf("/%s bare = %q, unexpectedly a usage error", cmd.Name, bare.Reply)
		}
	}
}

// TestHintedCommandsAcceptTheirOwnHint exercises each hinted command with a
// representative argument drawn from its own hint: the reply must never be a
// usage refusal. Unavailable handlers answer "unavailable", which is honest —
// the parser accepted the shape.
func TestHintedCommandsAcceptTheirOwnHint(t *testing.T) {
	examples := map[string]string{
		"permissions": "/permissions explain read_file",
		"rename":      "/rename a fresh title",
		"plan":        "/plan ship the parser rewrite",
		"goal":        "/goal finish the parser rewrite",
		"config":      "/config memories",
		"btw":         "/btw why this approach",
	}
	for _, cmd := range commands {
		if !cmd.SupportsInlineArgs {
			continue
		}
		example, ok := examples[cmd.Name]
		if !ok {
			t.Errorf("/%s accepts inline args but has no hint example in the consistency test — add one", cmd.Name)
			continue
		}
		res := Execute(baseArgTestContext(t), example)
		if !res.Handled && !res.ShouldContinueRun {
			t.Errorf("%s: not handled", example)
			continue
		}
		if usageReply(cmd.Name, res.Reply) {
			t.Errorf("%s = %q, the parser refused its own hint's example", example, res.Reply)
		}
	}
}

// The bare "/" lists the built-in commands, then the skills, on every
// surface; a command a surface does not have, including a removed one, is
// answered with the closest ones it does.
func TestUnknownCommandSuggestionsAndBareSlashCatalog(t *testing.T) {
	ResetDynamic()
	t.Cleanup(ResetDynamic)
	skill := DynamicCommand{
		Command: Command{Name: "context-save", Description: "save the session context", Category: SkillCategory, AllowedSurfaces: []Surface{SurfaceWebChat, SurfaceTUI}, Visibility: VisibilityPublic},
		Handler: func(Context, string, []string) Result { return Result{Handled: true} },
	}
	require.NoError(t, ReplaceDynamicSource("test", []DynamicCommand{skill}))

	for _, surface := range []Surface{SurfaceWebChat, SurfaceTUI} {
		res := Execute(Context{Home: t.TempDir(), SessionID: "s1", Surface: surface}, "/")
		require.True(t, res.Handled)
		require.True(t, strings.HasPrefix(res.Reply, "Commands\n/"), res.Reply)
		require.Contains(t, res.Reply, "\n\nSkills\n/context-save — save the session context")
		require.Less(t, strings.Index(res.Reply, "/compact —"), strings.Index(res.Reply, "Skills"))
	}

	// A removed command is a command the terminal does not have either, and
	// there it is answered with the closest ones it does.
	removed := Execute(Context{Home: t.TempDir(), SessionID: "s1", Surface: SurfaceTUI}, "/help")
	require.True(t, removed.Handled)
	require.True(t, strings.HasPrefix(removed.Reply, "There is no /help"), removed.Reply)

	// The web chat has no command by that name either, so the line is the
	// user's own text and goes to the model as it is (owner 2026-12-09).
	removed = Execute(Context{Home: t.TempDir(), SessionID: "s1", Surface: SurfaceWebChat}, "/help")
	require.False(t, removed.Handled)
	require.Empty(t, removed.Reply)
	// /model is terminal-only: a slip of it is suggested on the terminal but
	// not on the web chat, where the model picker lives in the composer instead.
	require.Equal(t, "There is no /modle; did you mean /model?", UnknownCommandReply(SurfaceTUI, "modle", DiscoveryOptions{}))
	require.Equal(t, "There is no /modle; type / to see every command.", UnknownCommandReply(SurfaceWebChat, "modle", DiscoveryOptions{}))
	require.Equal(t, "There is no /zzzq; type / to see every command.", UnknownCommandReply(SurfaceWebChat, "zzzq", DiscoveryOptions{}))
}

// /model offers every model the install has configured — a model array
// expanded into one choice each — the agent's own default in force. One
// install-wide list (owner 2026-11-07, plan 260): the agent a picker is drawn
// for no longer narrows it, only its default differs. The rows come in the
// pickers' one display order (provider, then model name, then endpoint), not
// in the order the configuration stores them.
func TestModelChoicesAreTheInstallWideModels(t *testing.T) {
	codex := "gpt-5.3-co" + "dex"
	cfg := appcfg.Root{
		LLMModels: turnModelRows(
			appcfg.AgentLLMProviderConfig{Provider: "zhipuai", Model: "glm-5.1"},
			appcfg.AgentLLMProviderConfig{Provider: "openai", Model: codex},
			appcfg.AgentLLMProviderConfig{Provider: "openai", Model: "gpt-5.4", Models: appcfg.StringList{"gpt-5.4", "gpt-5.5"}},
			appcfg.AgentLLMProviderConfig{Provider: "anthropic", Model: "claude-sonnet-4-5"},
		),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main":   {Primary: true},
			"writer": {},
		}},
	}
	want := []string{"anthropic/claude-sonnet-4-5", "openai/" + codex, "openai/gpt-5.4", "openai/gpt-5.5", "zhipuai/glm-5.1"}
	labels := func(choices []ModelChoice) []string {
		out := make([]string, 0, len(choices))
		for _, choice := range choices {
			out = append(out, choice.Provider+"/"+choice.Model)
		}
		return out
	}
	require.Equal(t, want, labels(ModelChoices(&cfg, "main")))
	require.Equal(t, want, labels(ModelChoices(&cfg, "writer")), "every agent reads the same install-wide list")
	require.Equal(t, ModelChoices(&cfg, "main"), ModelChoices(&cfg, "no-such-agent"), "an unknown agent runs on the same list")
	// The sorting is the display projection alone: the view the default
	// resolution reads keeps the configured order.
	var stored []string
	for _, configured := range appcfg.ConfiguredLLMs(&cfg) {
		stored = append(stored, configured.Provider+"/"+configured.Model)
	}
	require.Equal(t, []string{"zhipuai/glm-5.1", "openai/" + codex, "openai/gpt-5.4", "openai/gpt-5.5", "anthropic/claude-sonnet-4-5"}, stored,
		"ConfiguredLLMs keeps the configured order the default's first-row fallback reads")
}

// /lsp is a tools-category panel command in the terminal, next to /mcp; the
// web chat reaches language servers through its own panel, not a slash command.
func TestLSPCommandTables(t *testing.T) {
	cmd, ok := Find("lsp")
	require.True(t, ok, "/lsp must be a builtin command")
	require.Equal(t, []Surface{SurfaceTUI}, cmd.AllowedSurfaces)
	require.Equal(t, "tools", cmd.Category)
	require.Equal(t, "open-panel", cmd.ActionKind)
	names := make([]string, 0)
	for _, c := range VisibleWithOptions(SurfaceTUI, DiscoveryOptions{}) {
		names = append(names, c.Name)
	}
	require.Contains(t, names, "lsp")
	for _, c := range VisibleWithOptions(SurfaceWebChat, DiscoveryOptions{}) {
		require.NotEqual(t, "lsp", c.Name, "the web chat must not list /lsp")
	}
}

// With no sandbox on this machine there is no approval preset to choose, so
// /permissions leaves the table entirely: neither surface lists it, and typing
// it is answered as an unknown command (plan 215 §3.4).
func TestPermissionsCommandLeavesTheTableWithoutASandbox(t *testing.T) {
	restore := safety.SetSandboxAvailableForTest(false)
	defer restore()
	// The name stays reserved: a skill called "permissions" must not take over
	// a command the machine simply does not offer.
	require.True(t, IsBuiltinName("permissions"))
	_, ok := Find("permissions")
	require.False(t, ok, "/permissions must not resolve without a sandbox")
	for _, surface := range []Surface{SurfaceWebChat, SurfaceTUI} {
		for _, c := range VisibleWithOptions(surface, DiscoveryOptions{}) {
			require.NotEqual(t, "permissions", c.Name, "surface %s still lists /permissions", surface)
		}
	}
	require.NotContains(t, CommandCatalog(SurfaceTUI, DiscoveryOptions{}), "/permissions")
}

// Every built-in command declares how it behaves in a subagent's own view
// (decision D4). A new command that forgets is caught here, before it silently
// runs against the wrong conversation in a subagent's view.
func TestEveryBuiltinCommandHasASubagentViewScope(t *testing.T) {
	want := map[string]SubagentViewScope{
		// Acts on the subagent whose view it is typed in.
		"context": SubagentViewActs,
		// Hidden: a subagent's context is not the user's to rewrite, and a
		// view that is only open while the subagent works has no idle moment
		// to compact in.
		"compact": SubagentViewHidden,
		// Runs exactly as it does in the conversation's view.
		"status":      SubagentViewGlobal,
		"project":     SubagentViewGlobal,
		"mcp":         SubagentViewGlobal,
		"lsp":         SubagentViewGlobal,
		"permissions": SubagentViewGlobal,
		"sandbox":     SubagentViewGlobal,
		"exit":        SubagentViewGlobal,
		"subagents":   SubagentViewGlobal,
		"skills":      SubagentViewGlobal,
		"connect":     SubagentViewGlobal,
		"memories":    SubagentViewGlobal,
		"migrate":     SubagentViewGlobal,
		"shortcut":    SubagentViewGlobal,
		"config":      SubagentViewGlobal,
		// The agents in this conversation's tree are the same ones from any
		// view of it, and a held message waits on the conversation rather than
		// on the subagent whose view happens to be open.
		"peers": SubagentViewGlobal,
		// The harness process's background processes (plan 520) are the same
		// from any view: a subagent's process rides the same runners.
		"processes": SubagentViewGlobal,
		// Hidden, and answered with one sentence pointing back to the conversation.
		"new":    SubagentViewHidden,
		"resume": SubagentViewHidden,
		"rewind": SubagentViewHidden,
		"fork":   SubagentViewHidden,
		"rename": SubagentViewHidden,
		"init":   SubagentViewHidden,
		"clear":  SubagentViewHidden,
		"plan":   SubagentViewHidden,
		"agent":  SubagentViewHidden,
		"model":  SubagentViewHidden,
		"goal":   SubagentViewHidden,
		// A side question's context is the conversation's, not the subagent's
		// transcript (plan 540).
		"btw": SubagentViewHidden,
	}
	for _, cmd := range commands {
		got, ok := want[cmd.Name]
		if !ok {
			t.Fatalf("builtin /%s has no expected subagent-view scope in this test", cmd.Name)
		}
		if cmd.SubagentView == SubagentViewUnset {
			t.Fatalf("builtin /%s must declare a subagent-view scope", cmd.Name)
		}
		if cmd.SubagentView != got {
			t.Fatalf("/%s subagent-view scope = %q, want %q", cmd.Name, cmd.SubagentView, got)
		}
		delete(want, cmd.Name)
	}
	if len(want) > 0 {
		t.Fatalf("commands in the test table are missing from the registry: %v", want)
	}
}

// A subagent's own view lists every command that runs there, and hides the ones
// that would change the conversation (D4).
func TestSubagentViewHidesConversationCommands(t *testing.T) {
	listed := map[string]bool{}
	for _, cmd := range VisibleWithOptions(SurfaceTUI, DiscoveryOptions{SubagentView: true}) {
		listed[cmd.Name] = true
	}
	for _, hidden := range []string{"new", "resume", "fork", "rename", "init", "clear", "plan", "agent", "model", "goal", "compact", "btw"} {
		if listed[hidden] {
			t.Fatalf("the subagent view must hide /%s", hidden)
		}
	}
	for _, shown := range []string{"context", "status", "mcp", "lsp", "permissions", "sandbox", "exit", "subagents", "skills", "connect", "memories", "migrate", "shortcut"} {
		if !listed[shown] {
			t.Fatalf("the subagent view must keep /%s", shown)
		}
	}
}

// /processes is the terminal's processes panel (plan 520): offered on the TUI,
// never on the web chat, where the processes page is the panel itself.
func TestProcessesCommandIsTerminalOnly(t *testing.T) {
	listed := func(surface Surface) bool {
		for _, cmd := range VisibleWithOptions(surface, DiscoveryOptions{}) {
			if cmd.Name == "processes" {
				return true
			}
		}
		return false
	}
	if !listed(SurfaceTUI) {
		t.Fatal("the TUI does not offer /processes")
	}
	if listed(SurfaceWebChat) {
		t.Fatal("the web chat offers /processes; the processes page is its panel there")
	}
}

// /memories opens the terminal's memory panel, where memory files are viewed
// and managed, so its entry says that instead of naming a configuration screen
// the command never opens.
func TestMemoriesCommandDescriptionMatchesItsPanel(t *testing.T) {
	cmd, ok := Find("memories")
	require.True(t, ok, "/memories must be a builtin command")
	require.Equal(t, "view and manage memory files", cmd.Description)
	require.False(t, cmd.SupportsInlineArgs, "/memories opens a panel and takes no inline arguments")
	require.Equal(t, []Surface{SurfaceTUI}, cmd.AllowedSurfaces)
	require.Contains(t, CommandCatalog(SurfaceTUI, DiscoveryOptions{}), "/memories — view and manage memory files")
}
