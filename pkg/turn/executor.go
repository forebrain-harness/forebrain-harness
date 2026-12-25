package turn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// Execute resolves a message against the slash-command registry and reports the
// skills it activates by name.
//
// A message that starts with "/" is the whole slash surface: a built-in command
// or a skill's own command. Anywhere else a "/name" is a skill reference only —
// built-in commands mean something only at the start — so those are collected
// into Skills and the message runs as ordinary text with its "/name" left in
// it. Both surfaces read the list off this one result, so a slash-command turn
// and a plain message with a mid-sentence skill resolve identically.
func Execute(ctx Context, content string) Result {
	res := executeSlash(ctx, content)
	refs := SkillReferences(content)
	if res.SkillName != "" && res.SkillPath != "" {
		res.Skills = append([]SkillSelection{{Name: res.SkillName, Path: res.SkillPath}}, refs...)
	} else {
		res.Skills = refs
	}
	return res
}

func executeSlash(ctx Context, content string) Result {
	line := strings.TrimSpace(content)
	if !strings.HasPrefix(line, "/") {
		return Result{}
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return Result{}
	}
	cmdName := strings.TrimPrefix(strings.ToLower(toks[0]), "/")
	if cmdName == "" {
		return Result{Handled: true, Reply: CommandCatalog(ctx.Surface, discoveryOptionsOf(ctx))}
	}
	cmd, ok := Find(cmdName)
	if !ok {
		// A name this surface has no command for is not a command there:
		// the line is the user's own text and goes to the model as it is
		// (owner 2026-12-09).
		if passesUnsupportedCommandsThrough(ctx.Surface) {
			return Result{}
		}
		return Result{Handled: true, Reply: UnknownCommandReply(ctx.Surface, cmdName, discoveryOptionsOf(ctx))}
	}
	if !cmd.AllowedOn(ctx.Surface) {
		// A built-in this surface does not offer is not a command there
		// either: the line is the user's own text and goes to the model as
		// it is (owner 2026-12-09). A skill command is not that — it works
		// on every surface, so it keeps its own answer.
		if passesUnsupportedCommandsThrough(ctx.Surface) && isBuiltinCommand(cmd.Name) {
			return Result{}
		}
		return Result{Handled: true, Reply: fmt.Sprintf("/%s is unavailable in %s.", cmd.Name, surfaceInWords(ctx.Surface))}
	}
	if ctx.DuringRun && !availableDuringRun(cmd) {
		return Result{Handled: true, Reply: fmt.Sprintf("/%s is unavailable while a task is running.", cmd.Name)}
	}
	if ctx.SideConversation && !cmd.AvailableInSideConversation {
		return Result{Handled: true, Reply: fmt.Sprintf("/%s is unavailable in side conversations.", cmd.Name)}
	}
	// Argument shape precedes availability: a refusal for the argument is
	// the same answer whatever the model supports, and /rename an-arg must not
	// be answered with a model capability note.
	if reply, refuse := InlineArgsRefusal(cmd.Name, toks[1:]); refuse {
		return Result{Handled: true, Reply: reply}
	}
	if dyn, ok := findDynamic(cmd.Name); ok {
		return dyn.Handler(ctx, line, toks)
	}
	switch cmd.Name {
	case "new":
		return execNew(ctx)
	case "resume":
		return execResume(ctx)
	case "rewind":
		// Handled natively by the terminal, whose picker flow runs before the
		// executor is consulted; reaching here means a surface without it.
		if ctx.Surface == SurfaceTUI {
			return Result{Handled: true}
		}
		return Result{Handled: true, Reply: "/rewind is only available in the terminal UI."}
	case "rename":
		return execRename(ctx, line, toks)
	case "fork":
		return execFork(ctx)
	case "plan":
		return execPlan(ctx, line, toks)
	case "init":
		return execInit(ctx)
	case "goal":
		return execGoal(ctx, line, toks)
	case "status":
		return execStatus(ctx)
	case "permissions":
		return execPermissions(ctx, toks)
	case "agent":
		return execAgent(ctx)
	case "subagents":
		return execSubagents(ctx)
	case "mcp":
		return execMCP(ctx)
	case "lsp":
		return execLSP(ctx)
	case "sandbox":
		return execSandbox(ctx, toks)
	case "compact":
		return execCompact(ctx, toks)
	case "clear":
		return execClear(ctx, toks)
	case "context":
		return execContext(ctx, toks)
	case "memories":
		return execMemories(ctx, toks)
	case "migrate":
		return execMigrate()
	case "model":
		return execModel(ctx)
	case "skills":
		return execSkills(ctx, line)
	case "connect":
		return execConnect(ctx, toks)
	case "exit":
		return execExit()
	case "btw":
		return execBtw(ctx, line, toks)
	case "shortcut":
		// Handled natively by the terminal, whose panel runs before the
		// executor is consulted; reaching here means a surface without it.
		if ctx.Surface == SurfaceTUI {
			return Result{Handled: true}
		}
		return Result{Handled: true, Reply: "/shortcut is only available in the terminal UI."}
	default:
		return Result{Handled: true, Reply: UnknownCommandReply(ctx.Surface, cmdName, discoveryOptionsOf(ctx))}
	}
}

// execBtw answers /btw <question> with the side-question port the surface
// installed. It is the baseline every surface has: one that draws its own
// panel calls the port itself and never reaches here. The question is the
// line after the command, its inner spacing kept. A surface with no port, or
// no conversation, says so instead of sending the line to the model.
func execBtw(ctx Context, line string, toks []string) Result {
	question := strings.TrimSpace(line[len(toks[0]):])
	if ctx.SessionSource == state.SessionSourceWorkshop {
		// Workshop's composer belongs to a skill request, not to a chat panel.
		// Leave the line unhandled so it keeps that original turn semantics.
		return Result{}
	}
	if question == "" {
		return Result{Handled: true, Reply: SideQuestionUsage}
	}
	if ctx.SideQuestion == nil || strings.TrimSpace(ctx.SessionID) == "" {
		return Result{Handled: true, Reply: SideQuestionNoService}
	}
	askCtx := ctx.CommandContext
	if askCtx == nil {
		askCtx = context.Background()
	}
	out := ctx.SideQuestion.AskSideQuestion(askCtx, ctx.SessionID, question)
	if out.Status == SideQuestionCancelled {
		return Result{Handled: true, Reply: "The side question was cancelled."}
	}
	return Result{Handled: true, Reply: out.Response}
}

func execConnect(ctx Context, toks []string) Result {
	if ctx.Surface == SurfaceTUI {
		// Handled natively by the TUI — just signal open-panel.
		return Result{Handled: true}
	}
	return Result{Handled: true, Reply: "/connect is only available in the terminal UI."}
}

// execMigrate answers /migrate where it cannot run. The terminal drives
// /migrate with its own pickers before the executor is consulted, so reaching
// here means a surface without them — including a gateway client that claims
// the terminal's channel (B11): AllowedSurfaces filters the catalog, and this
// refusal is the second guarantee that migration stays terminal-only.
func execMigrate() Result {
	return Result{Handled: true, Reply: "/migrate can only be run in the terminal UI."}
}

func ExecuteDynamicOnly(ctx Context, content string) Result {
	line := strings.TrimSpace(content)
	if !strings.HasPrefix(line, "/") {
		return Result{}
	}
	toks := strings.Fields(line)
	if len(toks) == 0 {
		return Result{}
	}
	cmdName := strings.TrimPrefix(strings.ToLower(toks[0]), "/")
	if cmdName == "" {
		return Result{}
	}
	dyn, ok := findDynamic(cmdName)
	if !ok {
		// A skill command is the only command a channel surface offers. A
		// name it has no command for is not a command there: the line is the
		// user's own text and goes to the model as it is, unanswered and
		// unrefused (owner 2026-12-09).
		if passesUnsupportedCommandsThrough(ctx.Surface) {
			return Result{}
		}
		return Result{
			Handled: true,
			Reply:   "channel slash supports skill commands only",
		}
	}
	return dyn.Handler(ctx, line, toks)
}

// CommandCatalog is the bare "/" answer on every surface: every command this
// surface offers, the built-in commands then the skills, each with what it does.
func CommandCatalog(surface Surface, opts DiscoveryOptions) string {
	cmds := FilterWithOptions(surface, "", opts)
	if len(cmds) == 0 {
		return "No slash commands are available here."
	}
	var b strings.Builder
	group := ""
	for _, cmd := range cmds {
		heading := "Commands"
		if cmd.Category == SkillCategory {
			heading = "Skills"
		}
		if heading != group {
			if group != "" {
				b.WriteString("\n")
			}
			b.WriteString(heading + "\n")
			group = heading
		}
		b.WriteString("/" + cmd.Name)
		if desc := strings.TrimSpace(cmd.Description); desc != "" {
			b.WriteString(" — " + desc)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// UnknownCommandReply answers a command this surface does not have, naming
// the closest ones it does.
func UnknownCommandReply(surface Surface, name string, opts DiscoveryOptions) string {
	matches := FilterWithOptions(surface, name, opts)
	if len(matches) == 0 {
		matches = closeByEdits(VisibleWithOptions(surface, opts), name)
	}
	var near []string
	for _, cmd := range matches {
		if len(near) == 3 {
			break
		}
		near = append(near, "/"+cmd.Name)
	}
	switch len(near) {
	case 0:
		return fmt.Sprintf("There is no /%s; type / to see every command.", name)
	case 1:
		return fmt.Sprintf("There is no /%s; did you mean %s?", name, near[0])
	default:
		return fmt.Sprintf("There is no /%s; did you mean %s or %s?", name, strings.Join(near[:len(near)-1], ", "), near[len(near)-1])
	}
}

// closeByEdits is the commands a mistyped name is a slip away from — a letter
// wrong, missing, extra or two swapped, one more for every four letters —
// nearest first.
func closeByEdits(cmds []Command, name string) []Command {
	name = strings.ToLower(strings.TrimSpace(name))
	limit := 1 + len([]rune(name))/4
	type near struct {
		cmd  Command
		dist int
	}
	var found []near
	for _, cmd := range cmds {
		if d := editDistance(name, strings.ToLower(cmd.Name)); d <= limit {
			found = append(found, near{cmd, d})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].dist < found[j].dist })
	out := make([]Command, len(found))
	for i, f := range found {
		out[i] = f.cmd
	}
	return out
}

// editDistance counts the single-letter edits — change, insert, delete, or
// swap of neighbours — between a and b.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

// surfaceInWords names a surface the way a reply to its user does.
func surfaceInWords(surface Surface) string {
	switch surface {
	case SurfaceWebChat:
		return "the web chat"
	case SurfaceTUI:
		return "the terminal"
	}
	return string(surface)
}

func discoveryOptionsOf(ctx Context) DiscoveryOptions {
	return DiscoveryOptions{DuringRun: ctx.DuringRun, SideConversation: ctx.SideConversation}
}

func execNew(ctx Context) Result {
	if ctx.Sessions == nil {
		return Result{Handled: true, Reply: "A new conversation cannot be started here."}
	}
	sessionID := newSessionID(ctx.Surface, ctx.Channel)
	// Ensure the row with title==sessionID, the sentinel every other creation
	// path uses (see AppendMessageWithSource, execResume) to mean "no title yet".
	// Persisting a display placeholder like "New Session" here instead would
	// make lookupSessionTitle treat it as a real, finalized title and mask the
	// message-derived title for the whole first turn.
	createCtx := ctx.CommandContext
	if createCtx == nil {
		createCtx = context.Background()
	}
	if err := ctx.Sessions.Ensure(createCtx, sessionID, sessionID); err != nil {
		return Result{Handled: true, Reply: "Could not start a new conversation: " + err.Error()}
	}
	title := "New Session"
	// /new inherits no permission preset on purpose (owner 2026-10-23, D4):
	// a preset is a grant and must not sneak into a new session.
	//
	// The model is the one thing /new does inherit (owner 2026-12-18): the new
	// conversation opens on the model the conversation it was typed in was
	// running — pinned as the new session's own row right here, not left to
	// whatever the agent's most recently used row says by the time its first
	// message goes out.
	if err := inheritNewSessionModel(ctx, sessionID); err != nil {
		return Result{Handled: true, Reply: "Could not start a new conversation: " + err.Error()}
	}
	return Result{
		Handled:         true,
		Reply:           "Started a new conversation.",
		SessionChanged:  true,
		SessionSwitched: true,
		SessionID:       sessionID,
		SessionTitle:    title,
	}
}

// inheritNewSessionModel pins the live model of the session /new was typed in
// onto targetSessionID, through the same SelectModel a /model pick uses — row
// id, provider, model and effort included. A source with nothing live (an
// unloaded runner, a fresh install) has no model to inherit and writes
// nothing: the target stays row-less and the row-less rule answers at its
// first message.
func inheritNewSessionModel(ctx Context, targetSessionID string) error {
	if ctx.Model == nil || ctx.Sessions == nil {
		return nil
	}
	sourceSessionID := strings.TrimSpace(ctx.SessionID)
	if sourceSessionID == "" {
		return nil
	}
	settings, err := ctx.Model.ModelSettings(sourceSessionID)
	if err != nil {
		return err
	}
	live := settings.LiveSelection
	if !live.Set {
		return nil
	}
	choice := ModelChoice{
		ID:       live.ModelID,
		Provider: live.Provider,
		Model:    live.Model,
	}
	effort := live.Effort
	if err := ctx.Model.SelectModel(ctx.commandContext(), targetSessionID, choice, &effort); err != nil {
		return fmt.Errorf("inherit the conversation's model: %w", err)
	}
	return nil
}

func execResume(ctx Context) Result {
	if ctx.Sessions == nil {
		return Result{Handled: true, Reply: "Conversations cannot be resumed here."}
	}
	// The selector owns the choice; scriptable resume lives in the CLI
	// (forebrain resume <id>), not in inline arguments.
	if ctx.Surface == SurfaceTUI {
		return Result{Handled: true, SelectSession: true}
	}
	summaries, err := ctx.Sessions.ListSessionsRecent(ctx.commandContext(), 51)
	if err != nil {
		return Result{Handled: true, Reply: "Could not list the conversations: " + err.Error()}
	}
	var items []PickerItem
	for _, summary := range summaries {
		// The conversation this command was typed in is not one to resume.
		if summary.ID != strings.TrimSpace(ctx.SessionID) && len(items) < 50 {
			items = append(items, sessionPickerItem(summary))
		}
	}
	if len(items) == 0 {
		return Result{Handled: true, Reply: "There is no other conversation to resume."}
	}
	return Result{Handled: true, Picker: &Picker{Command: "resume", Title: "Resume", Hint: "Pick a conversation to continue", Items: items}}
}

func execRename(ctx Context, line string, toks []string) Result {
	if ctx.Sessions == nil || strings.TrimSpace(ctx.SessionID) == "" {
		return Result{Handled: true, Reply: "This conversation cannot be renamed here."}
	}
	parts := strings.SplitN(line, " ", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
		return Result{Handled: true, Reply: "Give the new name after the command, as in /rename <title>."}
	}
	sessionID := strings.TrimSpace(ctx.SessionID)
	title := strings.TrimSpace(parts[1])
	if err := ctx.Sessions.SetTitle(context.Background(), sessionID, title); err != nil {
		return Result{Handled: true, Reply: "Could not rename the conversation: " + err.Error()}
	}
	return Result{
		Handled:        true,
		Reply:          fmt.Sprintf("Renamed this conversation to “%s”.", title),
		SessionChanged: true,
		SessionID:      sessionID,
		SessionTitle:   title,
	}
}

func execFork(ctx Context) Result {
	sourceSessionID := strings.TrimSpace(ctx.SessionID)
	if ctx.Sessions == nil || sourceSessionID == "" {
		return Result{Handled: true, Reply: "This conversation cannot be forked here."}
	}
	sourceTitle := currentSessionTitle(ctx, sourceSessionID)
	if sourceTitle == "" {
		sourceTitle = sourceSessionID
	}
	targetTitle := "Fork of " + sourceTitle
	targetSessionID := newSessionID(ctx.Surface, ctx.Channel)
	createCtx := ctx.CommandContext
	if createCtx == nil {
		createCtx = context.Background()
	}
	failed := func(err error) Result {
		return Result{Handled: true, Reply: "Could not fork the conversation: " + err.Error()}
	}
	if err := ctx.Sessions.Ensure(createCtx, targetSessionID, targetTitle); err != nil {
		return failed(err)
	}
	if err := ctx.Sessions.SetParentSessionID(createCtx, targetSessionID, sourceSessionID); err != nil {
		return failed(err)
	}
	// The copy is the conversation as stored, row for row, so what the model
	// is sent from the fork is byte for byte what it was sent before it.
	if err := ctx.Sessions.ForkInto(createCtx, sourceSessionID, targetSessionID); err != nil {
		return failed(err)
	}
	if err := copySlashSessionState(ctx, sourceSessionID, targetSessionID); err != nil {
		return failed(err)
	}
	return Result{
		Handled:         true,
		Reply:           fmt.Sprintf("You are in “%s” now; the original conversation stays as it was.", targetTitle),
		SessionChanged:  true,
		SessionSwitched: true,
		SessionID:       targetSessionID,
		SessionTitle:    targetTitle,
	}
}

func execPlan(ctx Context, line string, toks []string) Result {
	// Inline arguments narrowed to the one free-text form: /plan <description>
	// enters plan mode and starts toward the description. The plan body is
	// written by the model; show lives in /status's Work row; leaving plan
	// mode belongs to the approval flow and the plan-mode hotkey.
	desc := strings.TrimSpace(strings.TrimPrefix(line, toks[0]))
	st, _ := state.Get(ctx.stateRoot(), ctx.SessionID)
	// Read the plan BEFORE the switch: entering plan mode starts a fresh
	// episode and clears this conversation's ownership, so a bare /plan in a
	// conversation that has one would otherwise answer "no plan yet".
	existing := state.PlanSetForSession(ctx.ProjectRoot, ctx.stateRoot(), ctx.SessionID).Document()
	entered := false
	if st.Mode != state.ModePlan {
		if _, err := state.Switch(ctx.stateRoot(), ctx.SessionID, state.ModePlan); err != nil {
			// A switch that did not land on disk is not a plan mode: saying so
			// would leave the surface in plan mode over an agent-mode session.
			return Result{Handled: true, Reply: "Plan mode could not be switched on: " + err.Error()}
		}
		entered = true
	}
	if desc == "" {
		if entered {
			return Result{
				Handled:     true,
				Reply:       "Plan mode is on: Forebrain Harness works out a plan with you before it changes anything.",
				ModeChanged: true,
				Mode:        string(state.ModePlan),
				Phase:       "plan",
			}
		}
		if strings.TrimSpace(existing) == "" {
			return Result{Handled: true, Reply: "Plan mode is on and there is no plan yet; describe the task and Forebrain Harness will plan it."}
		}
		return Result{Handled: true, Reply: existing}
	}
	return Result{
		ShouldContinueRun: true,
		ContinueInput:     desc,
		ModeChanged:       entered,
		Mode:              string(state.ModePlan),
		Phase:             "plan",
		ForcePlan:         true,
	}
}

func execInit(ctx Context) Result {
	// /init seeds the session's own project, not the process directory: the
	// turn's project root is the directory the session launched in, which a
	// gateway process serving many projects does not share.
	wd := strings.TrimSpace(ctx.ProjectRoot)
	if wd == "" {
		var err error
		wd, err = os.Getwd()
		if err != nil || strings.TrimSpace(wd) == "" {
			wd = ctx.stateRoot()
		}
	}
	proj := projectRoot(wd)
	if strings.TrimSpace(proj) == "" {
		return Result{Handled: true, Reply: "init: unavailable"}
	}
	target := filepath.Join(proj, "FOREBRAIN.md")
	_, statErr := os.Stat(target)
	exists := statErr == nil
	return Result{
		ShouldContinueRun: true,
		ContinueInput:     buildInitPrompt(target, exists),
	}
}

func execGoal(ctx Context, line string, toks []string) Result {
	objective := ""
	if parts := strings.SplitN(line, " ", 2); len(parts) == 2 {
		objective = strings.TrimSpace(parts[1])
	}
	if objective == "" {
		return Result{
			Handled: true,
			Reply:   "Usage: /goal <objective> — works toward it in rounds and checks the workspace after each one, until it is met, stops making progress, or you press Esc. For example: /goal make the test suite pass",
		}
	}
	return Result{
		ShouldContinueRun: true,
		ContinueInput:     objective,
		GoalObjective:     objective,
	}
}

func buildInitPrompt(target string, exists bool) string {
	var b strings.Builder
	if exists {
		b.WriteString("Please analyze this codebase and improve the existing FOREBRAIN.md guidance file at ")
		b.WriteString(target)
		b.WriteString(".\n\n")
		b.WriteString("First read the current FOREBRAIN.md, then refine it without discarding useful user-authored content.\n")
	} else {
		b.WriteString("Please analyze this codebase and create a FOREBRAIN.md guidance file at ")
		b.WriteString(target)
		b.WriteString(".\n\n")
	}
	b.WriteString("FOREBRAIN.md is the project's instructions file: it is injected into context on every turn, so keep it concise and high-signal.\n\n")
	b.WriteString("What to add:\n")
	b.WriteString("1. Commands that will be commonly used, such as how to build, lint, and run tests. Include the necessary commands to develop in this codebase, such as how to run a single test.\n")
	b.WriteString("2. High-level code architecture and structure so that future sessions can be productive more quickly. Focus on the \"big picture\" architecture that requires reading multiple files to understand.\n")
	b.WriteString("3. Project-specific conventions and house rules worth enforcing.\n\n")
	b.WriteString("Usage notes:\n")
	b.WriteString("- When you make the initial FOREBRAIN.md, do not repeat yourself and do not include obvious instructions like \"Provide helpful error messages to users\", \"Write unit tests for all new utilities\", \"Never include sensitive information (API keys, tokens) in code or commits\".\n")
	b.WriteString("- Avoid listing every component or file structure that can be easily discovered.\n")
	b.WriteString("- Don't include generic development practices.\n")
	b.WriteString("- If there are Cursor rules (in .cursor/rules/ or .cursorrules) or Copilot rules (in .github/copilot-instructions.md), make sure to include the important parts.\n")
	b.WriteString("- If there is a README.md, make sure to include the important parts.\n")
	b.WriteString("- Do not make up information such as \"Common Development Tasks\", \"Tips for Development\", \"Support and Documentation\" unless this is expressly included in other files that you read.\n\n")
	b.WriteString("Inspect existing config (READMEs, build files, package manifests, CI) to ground the content in what the repo actually does. ")
	b.WriteString("Then write the file using the write_file tool. Keep it focused — commands, structure, and rules, not exhaustive documentation.")
	return strings.TrimSpace(b.String())
}

// projectRoot resolves the project root:
// walk up for a `.git` marker and return that repo root, else the cleaned
// absolute CWD. Kept local to avoid an import edge into assembly, which would
// close a cycle back through turn.
func projectRoot(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil && strings.TrimSpace(eval) != "" {
		abs = eval
	}
	cur := abs
	for {
		if st, err := os.Stat(filepath.Join(cur, ".git")); err == nil && (st.IsDir() || st.Mode().IsRegular()) {
			return filepath.Clean(cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return filepath.Clean(abs)
}

func execStatus(ctx Context) Result {
	if ctx.Status == nil {
		return Result{Handled: true, Reply: "status: unavailable"}
	}
	reply, handled := ctx.Status.HandleStatusSlash(ctx.SessionID, ctx.Channel, ctx.SideConversation)
	return Result{Handled: handled, Reply: reply}
}

func execPermissions(ctx Context, toks []string) Result {
	if len(toks) == 1 && ctx.Surface == SurfaceTUI {
		return Result{Handled: true, ManagePermissions: true}
	}
	if ctx.Permissions == nil {
		return Result{Handled: true, Reply: "permissions: unavailable"}
	}
	reply, handled := ctx.Permissions.HandlePermissionsSlash(ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}

// execAgent answers /agent on a surface without the agent picker, the only
// place the choice is made.
// execAgent is /agent on every surface: the primary agents, each with the
// workspace it owns and the one in force marked, as a choice.
func execAgent(ctx Context) Result {
	if ctx.Agent == nil {
		return Result{Handled: true, Reply: "Primary agents cannot be switched here."}
	}
	agents, err := ctx.Agent.PrimaryAgents()
	if err != nil {
		return Result{Handled: true, Reply: "Could not list the primary agents: " + err.Error()}
	}
	if len(agents) == 0 {
		return Result{Handled: true, Reply: "No primary agents are configured."}
	}
	items := make([]PickerItem, len(agents))
	for i, a := range agents {
		items[i] = PickerItem{Value: a.ID, Label: a.ID, Description: a.WorkspaceRoot, Current: a.Active}
	}
	return Result{Handled: true, Picker: &Picker{Command: "agent", Title: "Primary agent", Hint: "Each one works in its own workspace", Items: items}}
}

// chooseAgent switches to the primary agent picked from /agent.
func chooseAgent(ctx Context, id string) Result {
	if ctx.Agent == nil {
		return Result{Handled: true, Reply: "Primary agents cannot be switched here."}
	}
	agents, err := ctx.Agent.PrimaryAgents()
	if err != nil {
		return Result{Handled: true, Reply: "Could not list the primary agents: " + err.Error()}
	}
	at := slices.IndexFunc(agents, func(a PrimaryAgent) bool { return a.ID == id })
	if at < 0 {
		return Result{Handled: true, Reply: "There is no primary agent " + id + "."}
	}
	if agents[at].Active {
		return Result{Handled: true, Reply: "Still on primary agent " + id + "."}
	}
	switched, err := ctx.Agent.SwitchPrimaryAgent(ctx.commandContext(), id)
	if err != nil {
		return Result{Handled: true, Reply: "Could not switch the primary agent: " + err.Error()}
	}
	if root := strings.TrimSpace(switched.WorkspaceRoot); root != "" {
		return Result{Handled: true, Reply: "Switched to primary agent " + switched.ID + ", working in " + root + "."}
	}
	return Result{Handled: true, Reply: "Switched to primary agent " + switched.ID + "."}
}

// execSubagents is /subagents on every surface: this conversation's subagent
// sessions, newest first, as a choice of which to continue in.
func execSubagents(ctx Context) Result {
	if ctx.Sessions == nil || strings.TrimSpace(ctx.SessionID) == "" {
		return Result{Handled: true, Reply: "Subagent sessions cannot be opened here."}
	}
	children, err := ctx.Sessions.ListChildSessionsRecent(ctx.commandContext(), ctx.SessionID, 50)
	if err != nil {
		return Result{Handled: true, Reply: "Could not list the subagent sessions: " + err.Error()}
	}
	if len(children) == 0 {
		return Result{Handled: true, Reply: "This chat has not started any subagents yet."}
	}
	items := make([]PickerItem, len(children))
	for i, child := range children {
		items[i] = sessionPickerItem(child)
	}
	return Result{Handled: true, Picker: &Picker{Command: "subagents", Title: "Subagent sessions", Hint: "Open one to continue in it", Items: items}}
}

// sessionPickerItem is a conversation as a picker lists it: when it was last
// active and what it is called.
func sessionPickerItem(summary state.SessionSummary) PickerItem {
	return PickerItem{Value: summary.ID, Label: sessionSummaryTitle(summary), Description: slashTimeAgo(summary.UpdatedAt)}
}

// chooseSession moves to the conversation picked from /resume or /subagents.
func chooseSession(ctx Context, id string) Result {
	id = strings.TrimSpace(id)
	if id == "" || ctx.Sessions == nil {
		return Result{Handled: true, Reply: "That conversation cannot be opened here."}
	}
	// The picker offers this agent's conversations, but the chosen id is
	// client input all the same: a conversation another primary agent owns
	// is refused here, in the engine, so no surface can complete the
	// switch its own boundary check missed.
	if err := ctx.Sessions.Ensure(ctx.commandContext(), id, id); err != nil {
		if errors.Is(err, state.ErrSessionNotOwned) {
			return Result{Handled: true, Reply: "That conversation belongs to another primary agent."}
		}
		return Result{Handled: true, Reply: "Could not open that conversation: " + err.Error()}
	}
	title := currentSessionTitle(ctx, id)
	if title == "" {
		title = id
	}
	return Result{
		Handled:         true,
		Reply:           fmt.Sprintf("You are in “%s” now.", title),
		SessionChanged:  true,
		SessionSwitched: true,
		SessionID:       id,
		SessionTitle:    title,
	}
}

// Choose applies a choice made in a Picker a command offered, on every
// surface.
func Choose(ctx Context, choice SlashChoice) Result {
	value := choice.Value
	switch choice.Command {
	case "model":
		return chooseModel(ctx, value)
	case "model-effort":
		return chooseReasoningEffort(ctx, value)
	case "agent":
		return chooseAgent(ctx, value)
	case "subagents", "resume":
		return chooseSession(ctx, value)
	}
	return Result{Handled: true, Reply: "That choice is no longer offered."}
}

func execMCP(ctx Context) Result {
	if ctx.MCP == nil {
		return Result{Handled: true, Reply: "mcp: unavailable"}
	}
	reply, handled := ctx.MCP.HandleMCPSlash(ctx.SessionID, ctx.Channel)
	return Result{Handled: handled, Reply: reply}
}

func execLSP(ctx Context) Result {
	if ctx.LSP == nil {
		return Result{Handled: true, Reply: "lsp: unavailable"}
	}
	reply, handled := ctx.LSP.HandleLSPSlash(ctx.SessionID, ctx.Channel)
	return Result{Handled: handled, Reply: reply}
}

func execSandbox(ctx Context, toks []string) Result {
	if ctx.Sandbox == nil {
		return Result{Handled: true, Reply: "sandbox: unavailable"}
	}
	reply, handled := ctx.Sandbox.HandleSandboxSlash(ctx.SessionID, ctx.Channel, toks[1:])
	if !handled {
		return Result{}
	}
	return Result{Handled: true, Reply: strings.TrimSpace(reply)}
}

func execCompact(ctx Context, toks []string) Result {
	if ctx.Compact == nil {
		return Result{Handled: true, Reply: "compact: unavailable"}
	}
	parentCtx := ctx.CommandContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if rid := strings.TrimSpace(ctx.RunID); rid != "" {
		parentCtx = tool.WithRunID(parentCtx, rid)
	}
	reply, handled := ctx.Compact.HandleCompactSlash(parentCtx, ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}

func execClear(ctx Context, toks []string) Result {
	if ctx.Clear == nil {
		return Result{Handled: true, Reply: "The context cannot be cleared here."}
	}
	parentCtx := ctx.CommandContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if rid := strings.TrimSpace(ctx.RunID); rid != "" {
		parentCtx = tool.WithRunID(parentCtx, rid)
	}
	reply, handled := ctx.Clear.HandleClearSlash(parentCtx, ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}

func execContext(ctx Context, toks []string) Result {
	if ctx.ContextDebug == nil {
		return Result{Handled: true, Reply: "context: unavailable"}
	}
	parentCtx := ctx.CommandContext
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	if rid := strings.TrimSpace(ctx.RunID); rid != "" {
		parentCtx = tool.WithRunID(parentCtx, rid)
	}
	reply, handled := ctx.ContextDebug.HandleContextSlash(parentCtx, ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}

// execModel is /model on every surface: the models the session's agent is
// configured with, the one in force marked, as a choice. The list names only
// configured models; adding one (a custom endpoint included) is /connect's.
func execModel(ctx Context) Result {
	if ctx.Model == nil {
		return Result{Handled: true, Reply: "The model cannot be changed here."}
	}
	settings, err := ctx.Model.ModelSettings(ctx.SessionID)
	if err != nil {
		return Result{Handled: true, Reply: "Could not read the model settings: " + err.Error()}
	}
	choices := ModelChoices(settings.Config, settings.AgentName)
	if len(choices) == 0 {
		return Result{Handled: true, Reply: "This agent has no models configured."}
	}
	// The effective default (default_model, else the first) is what an empty
	// selection resolves to; index zero only matches it by coincidence.
	defaultAt := defaultModelIndex(settings.Config, settings.AgentName, choices)
	currentSel := currentSelection(settings)
	items := make([]PickerItem, len(choices))
	for i, choice := range choices {
		// The session's own row marks the current model; a session without one
		// marks what its runtime carries (the effort picker's rule); the config
		// default is only the fallback for a runtime that published nothing.
		// The value is the row's id, and the description column its endpoint:
		// twin rows of one provider/model are told apart by both.
		items[i] = PickerItem{Value: choice.ID, Label: choice.Label,
			Description:  ModelEndpointLabel(choice.BaseURL, choice.APIPath, choice.URLVerbatim),
			EndpointTail: endpointTail(choice),
			Current:      selectionMatches(currentSel, choice) || (!currentSel.Set && i == defaultAt)}
	}
	return Result{Handled: true, Picker: &Picker{Command: "model", Title: "Model", Hint: "The model this agent runs on", Items: items}}
}

// endpointTail is what a picker keeps of a row's endpoint when the description
// column is too narrow: the api path, which names the protocol. A 「自定义协议」
// row sends to its base url as stored, so it has no path to keep.
func endpointTail(choice ModelChoice) string {
	if choice.URLVerbatim {
		return ""
	}
	return strings.TrimSpace(choice.APIPath)
}

// selectionMatches reports whether the live selection is exactly choice: by
// row id when both name one, else by provider+model (a selection recorded
// before ids existed).
func selectionMatches(sel ModelSelectionState, choice ModelChoice) bool {
	if !sel.Set {
		return false
	}
	if id := strings.TrimSpace(sel.ModelID); id != "" && strings.TrimSpace(choice.ID) != "" {
		return id == strings.TrimSpace(choice.ID)
	}
	return strings.EqualFold(strings.TrimSpace(sel.Provider), strings.TrimSpace(choice.Provider)) &&
		strings.EqualFold(strings.TrimSpace(sel.Model), strings.TrimSpace(choice.Model))
}

// currentSelection is the selection a picker marks as current: the session's own
// row when it has one, otherwise what the runtime actually carries. The config's
// order-based default is only the last resort, for a runtime that has published
// nothing — asking the config instead is what let the model picker mark a model
// the conversation was not running on.
func currentSelection(settings ModelSettings) ModelSelectionState {
	if settings.Selection.Set {
		return settings.Selection
	}
	if settings.LiveSelection.Set {
		return settings.LiveSelection
	}
	return ModelSelectionState{}
}

// modelSelectionFailureReply words a live-apply failure by how far it got,
// so the answer never claims a model is healthy in the uncertain case.
func modelSelectionFailureReply(name string, err error) string {
	switch SelectionApplyOutcome(err) {
	case ModelRuntimeUncertain:
		return "The switch to " + name + " failed and the previous model could not be restored either. Reload the configuration or restart before sending another message. (" + err.Error() + ")"
	case ModelAppliedNotDurable:
		return "Switched to " + name + ", but the choice could not be saved for this session, so a later session switch will not restore it. (" + err.Error() + ")"
	default:
		return "Could not switch to " + name + ": " + err.Error()
	}
}

// chooseModel applies a model picked from /model. A model already in force is
// not written again; one that reasons is followed by its reasoning effort.
// The choice belongs to this conversation: SelectModel applies it to the live
// runtime and records it as this session's own row. Nothing is written to the
// shared configuration file, which every process on the machine watches — a
// selection written there would silently retarget other processes' sessions.
func chooseModel(ctx Context, value string) Result {
	if ctx.Model == nil {
		return Result{Handled: true, Reply: "The model cannot be changed here."}
	}
	settings, err := ctx.Model.ModelSettings(ctx.SessionID)
	if err != nil {
		return Result{Handled: true, Reply: "Could not read the model settings: " + err.Error()}
	}
	choices := ModelChoices(settings.Config, settings.AgentName)
	at := choiceByID(choices, value)
	if at < 0 {
		// A value that is not a row id: a picker drawn before its values were
		// ids — an unrefreshed web page, an old client — still names its pick
		// by the label. A label two rows share names neither of them.
		if matches := countChoicesByLabel(choices, value); matches > 1 {
			return Result{Handled: true, Reply: severalModelsForLabel(value)}
		}
		at = slices.IndexFunc(choices, func(c ModelChoice) bool { return c.Label == value })
	}
	if at < 0 {
		return Result{Handled: true, Reply: "That model is no longer configured for this agent."}
	}
	chosen := choices[at]
	name := llm.FormatRowModelDisplay(chosen.Provider, chosen.Model, chosen.CatalogProvider)
	// A published live selection decides what "changed" means; a runtime
	// that never published one diffs against the effective default.
	changed := false
	if settings.Selection.Set {
		changed = !selectionMatches(settings.Selection, chosen)
	} else if live := currentSelection(settings); live.Set {
		changed = !selectionMatches(live, chosen)
	} else {
		changed = at != defaultModelIndex(settings.Config, settings.AgentName, choices)
	}
	reply := ""
	if changed {
		// effort=nil: the runner derives and pins this entry's configured
		// effort.
		if err := ctx.Model.SelectModel(ctx.commandContext(), ctx.SessionID, chosen, nil); err != nil {
			return Result{Handled: true, Reply: modelSelectionFailureReply(name, err)}
		}
		reply = "Switched to " + name + "."
		// Re-read so the effort picker marks the effort the switch actually
		// pinned, not the outgoing model's.
		if settings, err = ctx.Model.ModelSettings(ctx.SessionID); err != nil {
			return Result{Handled: true, Reply: reply}
		}
	}
	if len(chosen.ReasoningEfforts) == 0 {
		if !changed {
			reply = "Still using " + name + "."
		}
		return Result{Handled: true, Reply: reply}
	}
	// The current marker reads the live selection's concrete effort, not
	// config order. The levels are the model's own: offering a global list
	// would let the picker pin a level this model would reject. A session
	// without a row shows the effort its runner actually carries (the
	// resolved view), while a session with one shows its own pinned effort.
	current := settings.Selection.Effort
	if !settings.Selection.Set {
		current = settings.LiveSelection.Effort
	}
	configured := strings.TrimSpace(chosen.ConfiguredEffort)
	ids := OrderedEfforts(chosen.ReasoningEfforts)
	// The list is the model's own levels in the one fixed order: no bare entry
	// stands for "the provider decides" any more (owner 2026-12-03: 删掉
	// default/默认 这个档位选项). A conversation that pins no level (a legacy
	// empty pin) opens on the one rule every surface shares — the row's
	// default, else the nearest to medium — so the picker has a row under the
	// cursor whenever the model offers one. A pin the row no longer sends is
	// left as it is: no row is Current and the terminal opens on the first
	// level (run.go's `current == -1`), which stays.
	if current == "" {
		current = PreselectedEffort(configured, ids, slices.Contains(ids, "none"))
	}
	items := make([]PickerItem, len(ids))
	for i, effort := range ids {
		items[i] = PickerItem{
			Value: encodeEffortChoice(chosen.ID, chosen.Label, effort, changed),
			// Label stays the raw level id: it is the protocol value the pick
			// sends, and the web localizes it. ValueLabel is that same id, the
			// value the request carries, because the terminal shows the wire
			// value alone (owner 2026-12-02).
			Label:      effort,
			ValueLabel: EffortEnglishLabel(effort),
			Current:    effort == current,
		}
	}
	return Result{Handled: true, Reply: reply, Picker: &Picker{Command: "model-effort", Title: "Reasoning effort", Hint: "How long " + name + " thinks before it answers", Items: items}}
}

// chooseReasoningEffort applies an effort picked after /model. The effort is
// part of the conversation's own choice, so it travels with the same single
// write /model makes — the session's live runtime and its row — and never
// reaches the shared configuration file.
func chooseReasoningEffort(ctx Context, value string) Result {
	modelID, label, effort, modelChanged := decodeEffortChoice(value)
	if ctx.Model == nil {
		return Result{Handled: true, Reply: "The model cannot be changed here."}
	}
	settings, err := ctx.Model.ModelSettings(ctx.SessionID)
	if err != nil {
		return Result{Handled: true, Reply: "Could not read the model settings: " + err.Error()}
	}
	choices := ModelChoices(settings.Config, settings.AgentName)
	at := choiceByID(choices, modelID)
	if at < 0 {
		// A value rendered before the effort picker named the row — an
		// unrefreshed web page, an old client — names the model by its label.
		// A label two rows share names neither of them: picking the level
		// would move the conversation to whichever row came first.
		if matches := countChoicesByLabel(choices, label); matches > 1 {
			return Result{Handled: true, Reply: severalModelsForLabel(label)}
		}
		at = slices.IndexFunc(choices, func(c ModelChoice) bool { return c.Label == label })
	}
	// An empty effort is the bare 「Default」 entry, and it is a real choice:
	// it pins the empty level, which the runner reads as「let the provider
	// decide」— the one rule the web's save path already follows. A non-empty
	// level still has to be one this row offers.
	if at < 0 || (effort != "" && !slices.Contains(choices[at].ReasoningEfforts, effort)) {
		return Result{Handled: true, Reply: "That reasoning effort is no longer offered for this model."}
	}
	chosen := choices[at]
	pinnedEffort := settings.Selection.Effort
	if !settings.Selection.Set {
		pinnedEffort = settings.LiveSelection.Effort
	}
	if selectionMatches(settings.Selection, chosen) && effort == pinnedEffort {
		if modelChanged {
			// The switch was already reported; its effort stayed as it was.
			return Result{Handled: true}
		}
		return Result{Handled: true, Reply: "Still using " + llm.FormatRowModelDisplay(chosen.Provider, chosen.Model, chosen.CatalogProvider) + " at " + EffortEnglishLabel(effort) + " reasoning effort."}
	}
	if err := ctx.Model.SelectModel(ctx.commandContext(), ctx.SessionID, chosen, &effort); err != nil {
		return Result{Handled: true, Reply: modelSelectionFailureReply(llm.FormatRowModelDisplay(chosen.Provider, chosen.Model, chosen.CatalogProvider), err)}
	}
	return Result{Handled: true, Reply: "Reasoning effort set to " + EffortEnglishLabel(effort) + "."}
}

// An effort choice carries the row it is for, the label it showed and whether
// picking that model just switched to it, so the answer can say what actually
// changed and the level lands on the row the user picked.
func encodeEffortChoice(modelID, label, effort string, modelChanged bool) string {
	return strings.Join([]string{modelID, label, effort, strconv.FormatBool(modelChanged)}, "\n")
}

func decodeEffortChoice(value string) (modelID, label, effort string, modelChanged bool) {
	parts := strings.SplitN(value, "\n", 4)
	switch len(parts) {
	case 4:
		changed, _ := strconv.ParseBool(parts[3])
		return parts[0], parts[1], parts[2], changed
	case 3:
		// A picker drawn before the value named the row: label, effort,
		// changed. An unrefreshed web page or an old client still sends one;
		// its row is resolved by the label it carries.
		changed, _ := strconv.ParseBool(parts[2])
		return "", parts[0], parts[1], changed
	default:
		return "", "", "", false
	}
}

// choiceByID reports the index of the choice that row id names, -1 when no
// choice is that row.
func choiceByID(choices []ModelChoice, modelID string) int {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return -1
	}
	return slices.IndexFunc(choices, func(c ModelChoice) bool { return strings.TrimSpace(c.ID) == id })
}

// countChoicesByLabel reports how many configured rows a label names. One is
// a pick; none is a stale value; several are twins a label cannot choose
// between.
func countChoicesByLabel(choices []ModelChoice, label string) int {
	count := 0
	for _, choice := range choices {
		if choice.Label == label {
			count++
		}
	}
	return count
}

// severalModelsForLabel is the one answer for a value that names twin rows:
// it switches nothing and tells the user how to pick one.
func severalModelsForLabel(label string) string {
	return "Several models are configured as " + label + "; pick one from /model."
}

func execSkills(ctx Context, _ string) Result {
	if ctx.Surface == SurfaceTUI {
		return Result{Handled: true, SelectSkill: true}
	}
	names, _ := skill.DistinctSkillNamesForWorkspace(ctx.Home, ctx.stateRoot(), ctx.ProjectRoot)
	if len(names) == 0 {
		return Result{Handled: true, Reply: "No skills are installed."}
	}
	items := make([]PickerItem, 0, len(names))
	for _, name := range names {
		item := PickerItem{Value: name, Label: "/" + name}
		if cmd, ok := Find(name); ok {
			item.Description = strings.TrimSpace(cmd.Description)
		}
		items = append(items, item)
	}
	return Result{Handled: true, Picker: &Picker{Command: "skills", Title: "Skills", Hint: "Pick one to run it", Items: items}}
}

// execExit closes the terminal app. It is the terminal's alone: the web chat
// has no app of its own to close, and does not offer the command.
func execExit() Result {
	return Result{
		Handled:       true,
		Reply:         "Closing Forebrain Harness.",
		ExitRequested: true,
	}
}

func newSessionID(surface Surface, channel string) string {
	return state.NewForSurface(string(surface), channel)
}

func currentSessionTitle(ctx Context, sessionID string) string {
	if ctx.Sessions == nil {
		return strings.TrimSpace(sessionID)
	}
	title, err := ctx.Sessions.SessionTitle(context.Background(), sessionID)
	switch {
	case err != nil:
		return strings.TrimSpace(sessionID)
	case title == "":
		return "New conversation"
	default:
		return title
	}
}

func copySlashSessionState(ctx Context, sourceSessionID, targetSessionID string) error {
	stateRoot := ctx.stateRoot()
	// The plan files themselves are project artifacts already on disk; what a
	// fork copies is the ownership, so the new conversation's approval, review
	// and execution resolve the same set.
	if err := state.CopySessionPlanOwnership(stateRoot, sourceSessionID, targetSessionID); err != nil {
		return err
	}
	if todos, err := state.Load(stateRoot, sourceSessionID); err != nil {
		return err
	} else if len(todos.Items) > 0 {
		items := make([]state.Item, 0, len(todos.Items))
		for _, item := range todos.Items {
			items = append(items, state.Item{
				ID:      item.ID,
				Content: item.Content,
				Status:  item.Status,
			})
		}
		if _, err := state.Replace(stateRoot, targetSessionID, items); err != nil {
			return err
		}
	}
	modeState, err := state.Get(stateRoot, sourceSessionID)
	if err != nil {
		return err
	}
	if err := state.Set(stateRoot, targetSessionID, modeState); err != nil {
		return err
	}
	if err := copySlashModelSelection(ctx, sourceSessionID, targetSessionID); err != nil {
		return err
	}
	return copySlashPermissionPreset(ctx, sourceSessionID, targetSessionID)
}

// copySlashModelSelection makes the fork inherit the source session's model
// choice. The live selection is materialized as a durable source row first —
// a source that never ran /model can be pinned at runtime with no row at all
// — and only then copied. Forking never writes the shared default file.
func copySlashModelSelection(ctx Context, sourceSessionID, targetSessionID string) error {
	if ctx.Model == nil || ctx.Sessions == nil {
		return nil
	}
	settings, err := ctx.Model.ModelSettings(sourceSessionID)
	if err != nil {
		return err
	}
	// The fork inherits what the conversation actually runs on — the resolved
	// view, falling back to the runner's published selection when the source
	// never chose — not the raw row (a stale row inherits nothing).
	if !settings.LiveSelection.Set {
		// No live selection: nothing to inherit; the fork starts on the
		// file default like any new session.
		return nil
	}
	choice := ModelChoice{
		ID:       settings.LiveSelection.ModelID,
		Provider: settings.LiveSelection.Provider,
		Model:    settings.LiveSelection.Model,
	}
	effort := settings.LiveSelection.Effort
	// A Runner no-op for the live runtime; what it makes durable is the
	// source session's row, so the copy below has something to copy.
	if err := ctx.Model.SelectModel(ctx.commandContext(), sourceSessionID, choice, &effort); err != nil {
		return fmt.Errorf("fork: persist the source session's model choice: %w", err)
	}
	copied, err := ctx.Sessions.CopySessionModelSelection(ctx.commandContext(), sourceSessionID, targetSessionID)
	if err != nil {
		return err
	}
	if !copied && ctx.Surface == SurfaceTUI {
		return fmt.Errorf("fork: the source session's model choice could not be copied")
	}
	return nil
}

// copySlashPermissionPreset makes the fork inherit the source session's
// approval preset. Unlike the model choice there is nothing to materialise
// first — the row either exists or it does not. Creating the fork gave it the
// row every new session is born with (the global preset, plan 203 §2b), so a
// source with a row overwrites that default with its own, and a source without
// one leaves the fork on the default /new would have given it too.
func copySlashPermissionPreset(ctx Context, sourceSessionID, targetSessionID string) error {
	if ctx.Sessions == nil {
		return nil
	}
	if _, err := ctx.Sessions.CopySessionPermissionPreset(ctx.commandContext(), sourceSessionID, targetSessionID); err != nil {
		return fmt.Errorf("fork: inherit the source session's approval preset: %w", err)
	}
	return nil
}

// stateRoot returns the per-agent state root for this slash context — the
// active agent's workspace root, onto which the mode/plan/todo stores join
// "state". Falls back to <home>/workspace (the main agent) when StateRoot was
// not filled by the constructor.
// commandContext is what a command's own work runs under: the surface's
// command context when it gave one.
func (c Context) commandContext() context.Context {
	if c.CommandContext != nil {
		return c.CommandContext
	}
	return context.Background()
}

func (c Context) stateRoot() string {
	if root := strings.TrimSpace(c.StateRoot); root != "" {
		return root
	}
	return workspaceRootForSlash(c.Home)
}

func (c Context) projectKey() string {
	return strings.TrimSpace(c.ProjectKey)
}

func workspaceRootForSlash(home string) string {
	root := strings.TrimSpace(home)
	if root == "" {
		return "workspace"
	}
	return filepath.Join(root, "workspace")
}

func slashTimeAgo(ts int64) string {
	if ts <= 0 {
		return ""
	}
	d := time.Since(time.Unix(ts, 0))
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	default:
		return fmt.Sprintf("%dy ago", int(d.Hours()/24/365))
	}
}

// sessionSummaryTitle is what a conversation is called in a list; one still
// titled by its id has not been named by a first message yet.
func sessionSummaryTitle(sum state.SessionSummary) string {
	title := strings.TrimSpace(sum.Title)
	if title == "" || title == strings.TrimSpace(sum.ID) {
		return "New conversation"
	}
	return title
}

func execMemories(ctx Context, toks []string) Result {
	if ctx.Memories == nil {
		return Result{Handled: true, Reply: "memories: unavailable"}
	}
	reply, handled := ctx.Memories.HandleMemoriesSlash(context.Background(), ctx.SessionID, ctx.Channel, toks[1:])
	return Result{Handled: handled, Reply: reply}
}
