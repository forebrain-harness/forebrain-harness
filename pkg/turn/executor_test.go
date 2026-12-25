package turn

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

type contextRecordingCompactHandler struct {
	err    error
	called bool
}

func (h *contextRecordingCompactHandler) HandleCompactSlash(ctx context.Context, _, _ string, _ []string) (string, bool) {
	h.called = true
	h.err = ctx.Err()
	return "", true
}

func TestCompactIsRejectedWhileTurnIsRunning(t *testing.T) {
	handler := &contextRecordingCompactHandler{}
	result := Execute(Context{
		CommandContext: context.Background(),
		SessionID:      "s1",
		Channel:        "tui",
		Surface:        SurfaceTUI,
		DuringRun:      true,
		Compact:        handler,
	}, "/compact")

	if !result.Handled || result.Reply != "/compact is unavailable while a task is running." {
		t.Fatalf("unexpected result: %+v", result)
	}
	if handler.called {
		t.Fatal("compact handler ran concurrently with an active turn")
	}
}

func TestCompactUsesSurfaceCommandContext(t *testing.T) {
	commandCtx, cancel := context.WithCancel(context.Background())
	cancel()
	handler := &contextRecordingCompactHandler{}

	result := Execute(Context{
		CommandContext: commandCtx,
		SessionID:      "s1",
		Channel:        "tui",
		Surface:        SurfaceTUI,
		Compact:        handler,
	}, "/compact")

	if !result.Handled {
		t.Fatal("expected /compact to be handled")
	}
	if handler.err != context.Canceled {
		t.Fatalf("compact context error=%v want %v", handler.err, context.Canceled)
	}
}

// The session-switching commands move the surface to another conversation:
// they write that conversation's rows, not the running turn's history, so a
// running turn must let them through (plan 469). The turn the user leaves
// behind keeps running as a background conversation, and the /peers panel
// lists and stops it.
func TestSessionSwitchingCommandsAreAvailableWhileTurnIsRunning(t *testing.T) {
	store := &fakeNewSessionStore{}
	ctx := Context{
		CommandContext: context.Background(),
		StateRoot:      t.TempDir(),
		SessionID:      "s1",
		Channel:        "tui",
		Surface:        SurfaceTUI,
		DuringRun:      true,
		Sessions:       store,
	}
	for _, line := range []string{"/new", "/resume", "/fork"} {
		res := Execute(ctx, line)
		require.True(t, res.Handled, line)
		require.NotContains(t, res.Reply, "is unavailable while a task is running", line)
	}
}

// The commands that do act on the running conversation's own history keep the
// engine's refusal, word for word: the terminal answers the same sentence
// for the commands it drives itself (plan 469).
func TestHistoryCommandsStayRefusedWhileTurnIsRunning(t *testing.T) {
	for _, name := range []string{"compact", "rewind", "migrate", "memories", "exit"} {
		res := Execute(Context{
			CommandContext: context.Background(),
			SessionID:      "s1",
			Channel:        "tui",
			Surface:        SurfaceTUI,
			DuringRun:      true,
		}, "/"+name)
		require.True(t, res.Handled, name)
		require.Equal(t, "/"+name+" is unavailable while a task is running.", res.Reply, name)
	}
}

func TestExecGoalWithObjective(t *testing.T) {
	res := Execute(Context{Surface: SurfaceTUI}, "/goal ship the parser")
	require.True(t, res.ShouldContinueRun, "ShouldContinueRun=false, want true")
	require.Equal(t, "ship the parser", res.GoalObjective)
	require.True(t, strings.Contains(res.ContinueInput, "ship the parser"), "ContinueInput missing objective: %q", res.ContinueInput)
}

func TestExecGoalWithoutObjectiveIsUsageHint(t *testing.T) {
	res := Execute(Context{Surface: SurfaceTUI}, "/goal")
	require.False(t, res.ShouldContinueRun, "ShouldContinueRun=true, want false for empty objective")
	require.True(t, res.Handled, "expected handled")
	require.NotEmpty(t, res.Reply, "expected usage hint reply")
	require.Empty(t, res.GoalObjective)
}

func TestExecInitReturnsInjectPrompt(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git"), 0o755))
	orig, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	defer func() { _ = os.Chdir(orig) }()

	res := Execute(Context{Surface: SurfaceTUI}, "/init")
	require.False(t, res.Handled, "/init should not be handled inline")
	require.True(t, res.ShouldContinueRun, "/init should request continuation")
	require.NotEmpty(t, res.ContinueInput, "ContinueInput must contain the built prompt")
	require.Contains(t, res.ContinueInput, "FOREBRAIN.md")
	require.Contains(t, res.ContinueInput, "write_file")
}

func TestExecInitRejectsInlineArgs(t *testing.T) {
	// /init has SupportsInlineArgs=false, so the executor rejects "foo"
	// before reaching execInit.
	res := Execute(Context{Surface: SurfaceTUI}, "/init foo")
	require.True(t, res.Handled)
	require.Contains(t, res.Reply, "does not accept inline arguments")
}

// /sandbox shows one report and takes no arguments, so a leftover `doctor` or a
// sandbox mode is rejected here rather than reaching the handler.
func TestExecSandboxRejectsInlineArgs(t *testing.T) {
	for _, line := range []string{"/sandbox doctor", "/sandbox danger-full-access", "/sandbox status"} {
		res := Execute(Context{Surface: SurfaceTUI}, line)
		require.True(t, res.Handled, line)
		require.Contains(t, res.Reply, "does not accept inline arguments", line)
	}
}

func TestBuildInitPromptNewFile(t *testing.T) {
	p := buildInitPrompt("/repo/FOREBRAIN.md", false)
	require.True(t, strings.Contains(p, "create a FOREBRAIN.md"))
	require.True(t, strings.Contains(p, "What to add"))
	require.True(t, strings.Contains(p, "Usage notes"))
	require.True(t, strings.Contains(p, "write_file"))
}

func TestBuildInitPromptExistingFile(t *testing.T) {
	p := buildInitPrompt("/repo/FOREBRAIN.md", true)
	require.True(t, strings.Contains(p, "improve the existing FOREBRAIN.md"))
	require.True(t, strings.Contains(p, "First read the current FOREBRAIN.md"))
}

// A /plan that cannot write the mode file must say so: answering "Plan mode is
// on" would leave the surface working in plan mode over a session the store
// still records as agent, and starting the turn would run the whole turn on
// that lie.
func TestSlashPlanReportsASwitchThatCouldNotBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("0o500 does not stop writes on Windows")
	}
	root := t.TempDir()
	modes := filepath.Join(root, "state", "modes")
	require.NoError(t, os.MkdirAll(modes, 0o755))
	require.NoError(t, os.Chmod(modes, 0o500))
	t.Cleanup(func() { _ = os.Chmod(modes, 0o755) })

	ctx := Context{
		CommandContext: context.Background(),
		StateRoot:      root,
		SessionID:      "s1",
		Surface:        SurfaceTUI,
	}

	t.Run("bare /plan", func(t *testing.T) {
		res := Execute(ctx, "/plan")
		require.True(t, res.Handled)
		require.False(t, res.ModeChanged)
		require.NotContains(t, res.Reply, "Plan mode is on")
		require.Contains(t, res.Reply, "Plan mode could not be switched on")
	})

	t.Run("/plan with a description does not start the turn", func(t *testing.T) {
		res := Execute(ctx, "/plan add a retry knob")
		require.True(t, res.Handled)
		require.False(t, res.ModeChanged)
		require.False(t, res.ShouldContinueRun)
		require.Contains(t, res.Reply, "Plan mode could not be switched on")
	})
}

// fakeNewSessionStore records the id/title pairs passed to Ensure.
type fakeNewSessionStore struct {
	ensuredID        string
	ensuredTitle     string
	copiedModel      bool
	copiedModelErr   error
	copiedModelFrom  string
	copiedModelTo    string
	copiedPreset     bool
	copiedPresetErr  error
	copiedPresetFrom string
	copiedPresetTo   string
}

func (f *fakeNewSessionStore) Ensure(ctx context.Context, id string, title string) error {
	f.ensuredID = id
	f.ensuredTitle = title
	return nil
}

func (f *fakeNewSessionStore) ListSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error) {
	return nil, nil
}

func (f *fakeNewSessionStore) SessionTitle(ctx context.Context, id string) (string, error) {
	return "", nil
}

func (f *fakeNewSessionStore) ForkInto(ctx context.Context, sourceID, targetID string) error {
	return nil
}

func (f *fakeNewSessionStore) ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]state.SessionSummary, error) {
	return nil, nil
}

func (f *fakeNewSessionStore) SetTitle(ctx context.Context, id string, title string) error {
	return nil
}

func (f *fakeNewSessionStore) SetParentSessionID(ctx context.Context, id string, parentSessionID string) error {
	return nil
}

func (f *fakeNewSessionStore) CopySessionModelSelection(ctx context.Context, source, target string) (bool, error) {
	f.copiedModelFrom = source
	f.copiedModelTo = target
	if f.copiedModelErr != nil {
		return false, f.copiedModelErr
	}
	return f.copiedModel, nil
}

func (f *fakeNewSessionStore) CopySessionPermissionPreset(ctx context.Context, source, target string) (bool, error) {
	f.copiedPresetFrom = source
	f.copiedPresetTo = target
	return f.copiedPreset, f.copiedPresetErr
}

// TestExecNewPersistsSessionIDAsTitleSentinel guards against regressing to a
// hardcoded placeholder title (e.g. "New Session") on session creation. Every
// other creation path (AppendMessageWithSource, execResume) stores title==id to
// mean "no title yet"; lookupSessionTitle and sessionTitleForTurn rely on
// that sentinel to let the first turn's message-derived title take effect
// during the animated terminal title. Persisting a literal placeholder
// instead would make that stored value look like a real, finalized title and
// mask the correct title for the entire first turn.
func TestExecNewPersistsSessionIDAsTitleSentinel(t *testing.T) {
	store := &fakeNewSessionStore{}
	res := execNew(Context{Surface: SurfaceTUI, Sessions: store})
	if !res.Handled || !res.SessionChanged {
		t.Fatalf("expected handled session-change result, got %+v", res)
	}
	if store.ensuredID == "" {
		t.Fatalf("expected Ensure to be called with a session id")
	}
	if store.ensuredTitle != store.ensuredID {
		t.Fatalf("expected stored title to equal the session id sentinel, got id=%q title=%q", store.ensuredID, store.ensuredTitle)
	}
}

// titledSessions answers the by-id title lookup the way the store does,
// while its recent list stays bounded and never reaches the older session.
type titledSessions struct {
	fakeNewSessionStore
	titles map[string]string
}

func (t titledSessions) ListSessionsRecent(context.Context, int) ([]state.SessionSummary, error) {
	list := make([]state.SessionSummary, 300)
	for i := range list {
		list[i] = state.SessionSummary{ID: fmt.Sprintf("newer-%03d", i), Title: "newer", UpdatedAt: int64(1000 - i)}
	}
	return list, nil
}

func (t titledSessions) SessionTitle(_ context.Context, id string) (string, error) {
	return t.titles[id], nil
}

// TestCurrentSessionTitleReadsTheSessionByID pins that a conversation's title
// is looked up by its id rather than found by scanning a recent list: a
// session older than the list still has its name, and an unnamed one still
// reads as "New conversation".
func TestCurrentSessionTitleReadsTheSessionByID(t *testing.T) {
	store := &titledSessions{titles: map[string]string{
		"older":   "An older conversation",
		"unnamed": "",
	}}

	require.Equal(t, "An older conversation", currentSessionTitle(Context{Sessions: store}, "older"))
	require.Equal(t, "New conversation", currentSessionTitle(Context{Sessions: store}, "unnamed"))
}

// pickerSessions is a session store with a few conversations and one child.
type pickerSessions struct{ fakeNewSessionStore }

func (pickerSessions) ListSessionsRecent(context.Context, int) ([]state.SessionSummary, error) {
	return []state.SessionSummary{{ID: "here", Title: "this one"}, {ID: "older", Title: "an older chat"}, {ID: "blank", Title: "blank"}}, nil
}

func (pickerSessions) ListChildSessionsRecent(context.Context, string, int) ([]state.SessionSummary, error) {
	return []state.SessionSummary{{ID: "child-1", Title: "explore the repo"}}, nil
}

// On the web, /resume and /subagents offer conversations as pickers — never
// the one the command was typed in — and a pick moves there.
func TestResumeAndSubagentsOfferConversations(t *testing.T) {
	ctx := Context{Surface: SurfaceTUI, SessionID: "here", Sessions: &pickerSessions{}}
	// /resume is terminal-only, and the terminal owns the selector natively
	// rather than building a picker the way the web chat once did.
	resume := Execute(ctx, "/resume")
	require.True(t, resume.Handled)
	require.True(t, resume.SelectSession)

	sub := Execute(ctx, "/subagents")
	require.NotNil(t, sub.Picker)
	require.Equal(t, "explore the repo", sub.Picker.Items[0].Label)

	moved := Choose(ctx, SlashChoice{Command: "subagents", Value: "child-1"})
	require.True(t, moved.SessionSwitched)
	require.Equal(t, "child-1", moved.SessionID)
}

// notOwnedSessions is a session store holding one conversation that belongs
// to another primary agent: Ensure refuses it exactly the way the sqlite
// store's ownership conflict does, while this agent's own conversations
// pass.
type notOwnedSessions struct {
	fakeNewSessionStore
	foreign string
}

func (n *notOwnedSessions) Ensure(ctx context.Context, id string, title string) error {
	if id == n.foreign {
		return fmt.Errorf("%w: %s", state.ErrSessionNotOwned, id)
	}
	return n.fakeNewSessionStore.Ensure(ctx, id, title)
}

// A conversation that belongs to another primary agent is not opened: the
// engine itself refuses the switch, so a surface that forgot the check at
// its own boundary still cannot move into it.
func TestChooseSessionRefusesAnotherAgentsConversation(t *testing.T) {
	ctx := Context{Surface: SurfaceWebChat, SessionID: "here", Sessions: &notOwnedSessions{foreign: "theirs"}}

	res := Choose(ctx, SlashChoice{Command: "resume", Value: "theirs"})
	require.True(t, res.Handled)
	require.False(t, res.SessionSwitched)
	require.False(t, res.SessionChanged)
	require.Empty(t, res.SessionID)
	require.Equal(t, "That conversation belongs to another primary agent.", res.Reply)

	own := Choose(ctx, SlashChoice{Command: "resume", Value: "mine"})
	require.True(t, own.SessionSwitched)
	require.Equal(t, "mine", own.SessionID)
}

// /agent offers the primary agents with the one in force marked; picking it
// again changes nothing, picking another switches.
func TestAgentPickerSwitchesPrimaryAgents(t *testing.T) {
	h := &recordingSlashHandlers{}
	ctx := Context{Surface: SurfaceTUI, SessionID: "s1", Agent: h}
	res := Execute(ctx, "/agent")
	require.NotNil(t, res.Picker)
	require.Equal(t, []PickerItem{{Value: "main", Label: "main", Description: "/w/main", Current: true}, {Value: "ops", Label: "ops", Description: "/w/ops"}}, res.Picker.Items)
	require.Equal(t, "Still on primary agent main.", Choose(ctx, SlashChoice{Command: "agent", Value: "main"}).Reply)
	require.Equal(t, "Switched to primary agent ops, working in /w/ops.", Choose(ctx, SlashChoice{Command: "agent", Value: "ops"}).Reply)
	require.Contains(t, h.calls, "switch(ops,)")
}

type lspSlashStub struct {
	reply   string
	handled bool
}

func (s lspSlashStub) HandleLSPSlash(_, _ string) (string, bool) {
	return s.reply, s.handled
}

// /lsp without a handler answers unavailable; with one it returns its text.
func TestExecLSPSlash(t *testing.T) {
	res := Execute(Context{Surface: SurfaceTUI}, "/lsp")
	require.True(t, res.Handled)
	require.Equal(t, "lsp: unavailable", res.Reply)

	res = Execute(Context{Surface: SurfaceTUI, LSP: lspSlashStub{reply: "Language servers 1 configured", handled: true}}, "/lsp")
	require.True(t, res.Handled)
	require.Equal(t, "Language servers 1 configured", res.Reply)
}

// passedThrough reports whether a result is the empty one the executor hands
// back for a line it gives to the model as it is: nothing answered, nothing
// continued, nothing run.
func passedThrough(res Result) bool {
	return !res.Handled && res.Reply == "" && !res.ShouldContinueRun &&
		res.ContinueInput == "" && res.SkillName == ""
}

// The web chat, the VS Code extension and the channel integrations carry
// none of the terminal-only built-ins, so a command they do not offer is not
// a command there at all: the line is the user's own text and goes to the
// model as it is, unanswered and unrefused (owner 2026-12-09).
func TestUnsupportedBuiltinsPassThroughOnEveryNonTerminalSurface(t *testing.T) {
	t.Parallel()
	checked := 0
	for _, cmd := range commands {
		if !cmd.AllowedOn(SurfaceTUI) || cmd.AllowedOn(SurfaceWebChat) {
			continue
		}
		checked++
		for _, surface := range []Surface{SurfaceWebChat, SurfaceVSCode, SurfaceChannel} {
			res := Execute(Context{Surface: surface, SessionID: "s1"}, "/"+cmd.Name)
			if !passedThrough(res) {
				t.Fatalf("/%s on %s = %+v, want it passed through as plain text", cmd.Name, surface, res)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no terminal-only built-in was exercised")
	}
}

// A name with no command behind it is not a command on the web chat, the VS
// Code extension or a channel surface either: it is the user's own text and
// goes to the model as it is (owner 2026-12-09).
func TestUnknownCommandPassesThroughOnEveryNonTerminalSurface(t *testing.T) {
	t.Parallel()
	for _, surface := range []Surface{SurfaceWebChat, SurfaceVSCode, SurfaceChannel} {
		res := Execute(Context{Surface: surface, SessionID: "s1"}, "/nosuchcmd")
		if !passedThrough(res) {
			t.Fatalf("/nosuchcmd on %s = %+v, want it passed through as plain text", surface, res)
		}
	}
	// The terminal keeps its discovery answer: there a refusal is how the
	// user finds out what the command is called.
	res := Execute(Context{Surface: SurfaceTUI, SessionID: "s1"}, "/nosuchcmd")
	if !res.Handled || !strings.Contains(res.Reply, "There is no /nosuchcmd") {
		t.Fatalf("/nosuchcmd on the terminal = %+v", res)
	}
}

// The built-ins the web chat does offer stay commands there.
func TestWebChatKeepsItsOwnCommands(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"init", "compact", "goal"} {
		res := Execute(Context{Surface: SurfaceWebChat, SessionID: "s1"}, "/"+name)
		if passedThrough(res) {
			t.Fatalf("/%s on the web chat = %+v, want it still a command", name, res)
		}
	}
}

// A skill command works on every surface: it is never handed to the model as
// plain text, whatever the surface it is typed in.
func TestSkillCommandStaysACommandOnWebChat(t *testing.T) {
	ResetDynamic()
	t.Cleanup(ResetDynamic)
	skill := func(name string, surfaces []Surface) DynamicCommand {
		return DynamicCommand{
			Command: Command{Name: name, Description: name, Category: SkillCategory, AllowedSurfaces: surfaces, Visibility: VisibilityPublic},
			Handler: func(ctx Context, line string, toks []string) Result {
				return Result{Handled: true, ShouldContinueRun: true, SkillName: name}
			},
		}
	}
	if err := ReplaceDynamicSource("test-home", []DynamicCommand{
		skill("demo-skill", []Surface{SurfaceWebChat, SurfaceTUI}),
		skill("tui-only-skill", []Surface{SurfaceTUI}),
	}); err != nil {
		t.Fatalf("ReplaceDynamicSource: %v", err)
	}

	res := Execute(Context{Home: t.TempDir(), SessionID: "s1", Surface: SurfaceWebChat}, "/demo-skill")
	if !res.Handled || res.SkillName != "demo-skill" {
		t.Fatalf("/demo-skill on the web chat = %+v, want it still a command", res)
	}
	// A skill another surface alone offers keeps its own refusal: it is not
	// a built-in this surface lacks, and a skill is never passed through.
	res = Execute(Context{Home: t.TempDir(), SessionID: "s1", Surface: SurfaceWebChat}, "/tui-only-skill")
	if !res.Handled || !strings.Contains(res.Reply, "unavailable in") {
		t.Fatalf("/tui-only-skill on the web chat = %+v, want it refused, not passed through", res)
	}
}

// A command the surface does offer but that cannot run right now keeps its
// own answer: "supported but not now" is not "not supported".
func TestWebChatKeepsItsOwnRefusals(t *testing.T) {
	t.Parallel()
	res := Execute(Context{Surface: SurfaceWebChat, SessionID: "s1", DuringRun: true}, "/compact")
	if !res.Handled || res.Reply != "/compact is unavailable while a task is running." {
		t.Fatalf("/compact during a run on the web chat = %+v", res)
	}
	res = Execute(Context{Surface: SurfaceWebChat, SessionID: "s1", SideConversation: true}, "/compact")
	if !res.Handled || res.Reply != "/compact is unavailable in side conversations." {
		t.Fatalf("/compact in a side conversation on the web chat = %+v", res)
	}
}
