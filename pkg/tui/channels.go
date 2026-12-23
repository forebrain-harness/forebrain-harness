// The interactive selector and the approval surface.
package tui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
)

// ApprovalDisplayRecorder persists the approval question and its answer as
// display history, so a gate the user saw is still there after a resume. It is
// the sink's only persistence dependency, and a narrow one: the sink shows the
// request, so the sink is where "shown implies recorded" can be made
// unconditional.
//
// The recorded text is a display record, never an authority on the action's
// stored state - the sink records the decision before the action service
// applies it, and the two can diverge if the process dies in between.
type ApprovalDisplayRecorder interface {
	RecordApprovalGate(req turn.ToolApprovalRequest)
	RecordApprovalDecision(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision, confirmation string)
}

type ApprovalSink struct {
	out      io.Writer
	rawSel   *rawSelector
	renderer *Renderer
	recorder ApprovalDisplayRecorder
	// notify, when wired, reaches the main loop: an approval asks an open
	// slash panel to yield the composer area (PanelCloseMsg) before it paints.
	notify func(any)
	// projectTypeOf, when wired, resolves a session's project type so an
	// exit-plan request that arrives without one still gets the choice group
	// of its conversation (office vs coding, plan 148).
	projectTypeOf func(sessionID string) string
}

// WithProjectTypeOf wires the session project-type resolver.
func (s *ApprovalSink) WithProjectTypeOf(fn func(string) string) *ApprovalSink {
	if s != nil {
		s.projectTypeOf = fn
	}
	return s
}

// WithRecorder wires the display recorder. Optional: without it the sink is
// exactly as before (print-only), which is what the non-composer surfaces and
// the unit tests that exercise the overlay in isolation want.
func (s *ApprovalSink) WithRecorder(recorder ApprovalDisplayRecorder) *ApprovalSink {
	if s != nil {
		s.recorder = recorder
	}
	return s
}

// WithRenderer wires the renderer so post-decision text (the approval
// confirmation) is printed above the composer with a deterministic clear,
// instead of racing the working-status redraw. Optional; nil keeps the plain
// direct-write path used by tests and non-composer surfaces.
func (s *ApprovalSink) WithRenderer(r *Renderer) *ApprovalSink {
	if s != nil {
		s.renderer = r
	}
	return s
}

func NewInteractiveApprovalSinkWithTTY(out io.Writer, selector Selector) *ApprovalSink {
	if out == nil {
		out = io.Discard
	}
	sink := &ApprovalSink{out: out}
	if rs, ok := selector.(*rawSelector); ok {
		sink.rawSel = rs
	}
	return sink
}

func (s *ApprovalSink) PromptToolApproval(ctx context.Context, req turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
	select {
	case <-ctx.Done():
		return turn.ToolApprovalDecision{}, ctx.Err()
	default:
	}
	if s.rawSel == nil {
		return turn.ToolApprovalDecision{}, fmt.Errorf("tui approvals require an interactive raw terminal")
	}
	if s.projectTypeOf != nil && strings.TrimSpace(req.ProjectType) == "" {
		req.ProjectType = s.projectTypeOf(req.SessionID)
	}
	// A slash panel shares the composer area with the approval overlay: it
	// yields first, and the approval paints only once the main loop has taken
	// the panel down — otherwise closing the panel would erase the approval.
	if s.notify != nil && uiPanelActive.Load() {
		yielded := make(chan struct{})
		s.notify(PanelCloseMsg{Reason: "approval", Done: yielded})
		select {
		case <-yielded:
		case <-ctx.Done():
			return turn.ToolApprovalDecision{}, ctx.Err()
		}
	}
	if strings.TrimSpace(req.ActionKind) == "user_interaction" {
		overlay, err := newQuestionOverlay(ctx, s.out, s.rawSel, req)
		if err != nil {
			return turn.ToolApprovalDecision{}, err
		}
		// The gate is recorded before the question is drawn, so a user who
		// answers it and quits - or is interrupted while it is open - leaves
		// the fact that it was asked behind.
		if s.recorder != nil {
			s.recorder.RecordApprovalGate(req)
		}
		return overlay.Run()
	}
	overlay := newApprovalOverlay(ctx, s.out, s.rawSel, req, s.printApprovalConfirmation)
	if s.recorder != nil {
		s.recorder.RecordApprovalGate(req)
	}
	decision, err := overlay.Run()
	return decision, err
}

func buildRuleDecisionToDestination(req turn.ToolApprovalRequest, dst safety.PermissionDestination) (turn.ToolApprovalDecision, error) {
	toolName := strings.TrimSpace(req.PermissionToolName)
	if dst == "" {
		dst = req.SuggestedDestination
	}
	if dst == "" && len(req.DestinationOptions) > 0 {
		dst = req.DestinationOptions[0]
	}
	if dst == "" {
		dst = safety.DestinationLocalSettings
	}
	if strings.EqualFold(safety.CanonicalToolName(toolName), "Bash") {
		update, err := safety.BuildCommandApprovalUpdate(safety.BuildToolApprovalSuggestion(toolName, req.ToolInputJSON), nil)
		if err != nil {
			return turn.ToolApprovalDecision{}, err
		}
		return turn.ToolApprovalDecision{Approved: true, Update: &update}, nil
	}
	rule := strings.TrimSpace(selectRuleContent(req, dst))
	if toolName == "" || rule == "" {
		return turn.ToolApprovalDecision{}, fmt.Errorf("missing permission rule suggestion")
	}
	permissionRule := safety.PermissionRuleValue{
		ToolName: toolName, RuleContent: rule, BypassSandbox: req.BypassSandbox,
	}
	return turn.ToolApprovalDecision{
		Approved: true,
		Update: &safety.PermissionUpdate{
			Type:        safety.UpdateAddRules,
			Destination: dst,
			Behavior:    safety.BehaviorAllow,
			Rules:       []safety.PermissionRuleValue{permissionRule},
		},
	}, nil
}

func selectRuleContent(req turn.ToolApprovalRequest, dst safety.PermissionDestination) string {
	exact := strings.TrimSpace(req.ExactRuleContent)
	prefix := strings.TrimSpace(req.PrefixRuleContent)
	tool := strings.TrimSpace(req.PermissionToolName)
	// Persistent MCP approval applies to the current MCP tool across future
	// sessions, not the entire MCP server and not this single invocation only.
	if strings.HasPrefix(tool, "mcp__") && dst != safety.DestinationSession {
		if prefix != "" {
			return prefix
		}
	}
	// For persistent approvals, prefer the prefix pattern (e.g. "dir/*" for
	// file tools, "git:*" for Bash, "domain:host" for WebFetch) over the
	// exact input so future commands matching the prefix are auto-approved.
	if prefix != "" && dst != safety.DestinationSession {
		return prefix
	}
	if exact != "" {
		return exact
	}
	return prefix
}

func persistentDestination(req turn.ToolApprovalRequest) safety.PermissionDestination {
	if req.SuggestedDestination == safety.DestinationSession || req.SuggestedDestination == "" {
		for _, dst := range req.DestinationOptions {
			if dst == safety.DestinationLocalSettings || dst == safety.DestinationProjectSettings {
				return dst
			}
		}
		return safety.DestinationLocalSettings
	}
	return req.SuggestedDestination
}

// approvalConfirmationMaxLines caps every approval confirmation at three
// display lines, ellipsizing the gateway. The confirmations name model-authored
// content (a shell command, a host), which has no length bound of its own.
const approvalConfirmationMaxLines = 3

func (s *ApprovalSink) printApprovalConfirmation(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) {
	if s == nil || s.out == nil {
		return
	}
	line, ok := approvalConfirmationLine(req, decision)
	if line == "" {
		return
	}
	// Recorded here, before the line reaches the terminal, so drawing and
	// persisting cannot be separated: every confirmFn call site inherits the
	// order, and a user who quits the moment the line appears still gets it
	// back from a resume.
	if s.recorder != nil {
		s.recorder.RecordApprovalDecision(req, decision, line)
	}
	symbol := "\x1b[31m✗\x1b[0m"
	if ok {
		symbol = "\x1b[32m✔\x1b[0m"
	}
	msg := strings.TrimSpace(strings.TrimPrefix(line, confirmationSymbol(ok)))
	if s.renderer != nil {
		// Clears the composer before printing, so the confirmation always
		// lands in scrollback above the repainted composer — no redraw race.
		// The request's AgentID decides which transcript it lands in: a
		// subagent's confirmation belongs in that subagent's view, beside the
		// call it authorises, not in the conversation.
		// A gate whose call holds no card has no parked block to sit above:
		// its line keeps producer order, right after the response that asked.
		// Both identities are checked because the line's own wording keys off
		// the tool name while a replayed record only carries the action kind.
		cardless := approvalGateHoldsNoCard(req.ActionKind) || approvalGateHoldsNoCard(approvalToolName(req))
		s.renderer.PrintApprovalConfirmation(req.AgentID, symbol+" "+msg, approvalConfirmationMaxLines, !cardless)
		return
	}
	// The renderer-less path (tests, non-composer surfaces) writes straight to
	// the terminal, so it has to apply the same wrap and cap itself rather than
	// inherit them. Lines are rejoined with CRLF because this path prints to a
	// raw-mode terminal, where a bare LF would stair-step the output.
	limited := limitVisualLines(wrapToolDisplayLine(symbol+" "+msg, "  "), approvalConfirmationMaxLines)
	_, _ = fmt.Fprintf(s.out, "\r\n%s\r\n\r\n", strings.ReplaceAll(limited, "\n", "\r\n"))
}

// approvalConfirmationLine is the single constructor of a confirmation line:
// the ✔/✗ glyph the decision resolves to, followed by the sentence, already
// cleaned for display. Live printing colorises the glyph and the recorder
// stores the plain one, so what a resume replays is the text the user read,
// and neither path can drift from the other's wording.
func approvalConfirmationLine(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) (string, bool) {
	msg, ok := approvalConfirmationText(req, decision)
	if strings.TrimSpace(msg) == "" {
		return "", ok
	}
	return confirmationSymbol(ok) + " " + approvalConfirmationDisplayText(msg), ok
}

func confirmationSymbol(approved bool) string {
	if approved {
		return "✔"
	}
	return "✗"
}

// approvalConfirmationDisplayText makes a confirmation safe to print.
//
// The text interpolates rule content the model authored — a shell command, a
// host, a tool name — so it cannot be assumed inert. It is stripped of
// terminal control sequences and flattened to a single logical line, then
// cleared of format characters (zero-width spaces, bidi overrides) that can
// make a command read as something other than what was approved. Sanitizing
// at the sink rather than in the builder covers every branch of
// approvalConfirmationText and both print paths above.
//
// This also keeps the line cap honest: a surviving ESC makes the wrapper
// measure the message as one unbreakable token, so it emits a single enormous
// line that limitVisualLines then counts as being within budget.
func approvalConfirmationDisplayText(msg string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, sanitizeTerminalInputText(msg))
	return strings.Join(strings.Fields(cleaned), " ")
}

// approvalEffortSuffix names the thinking level a review or hand-off was pinned
// to, for the confirmation line; "" when none was picked, which is what keeps
// the line every earlier decision printed byte for byte.
func approvalEffortSuffix(effort string) string {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return ""
	}
	return " (effort: " + turn.EffortEnglishLabel(effort) + ")"
}

func approvalConfirmationText(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) (string, bool) {
	// Requesting a review decides nothing: the approval is still open, and the
	// confirmation says what was set in motion rather than what was allowed.
	if decision.RequestPlanReview != nil {
		return "You asked " + planReviewModelDisplay(
			decision.RequestPlanReview.Provider, decision.RequestPlanReview.Model, decision.RequestPlanReview.CatalogProvider,
		) + " to review the plan" + approvalEffortSuffix(decision.Effort), true
	}
	// Continuing the previous review decides nothing either; the line says
	// who is looking again, from the gate's own record of that review.
	if decision.RequestPlanReviewAgain && req.PreviousPlanReview != nil {
		return "You asked " + planReviewModelDisplay(
			req.PreviousPlanReview.Model.Provider, req.PreviousPlanReview.Model.Model, req.PreviousPlanReview.Model.CatalogProvider,
		) + " to review the plan again", true
	}

	// Plan-mode entry is an action-level approval, rather than permission to run
	// its JSON input. Match both the internal and canonical tool names and give
	// it precedence over persistent-rule updates so its confirmation is stable.
	if isApprovalEnterPlanMode(req) {
		switch {
		case decision.Approved:
			return "You approved forebrain to enter plan mode", true
		case decision.Denied:
			return "You did not approve forebrain to enter plan mode", false
		case decision.Cancelled:
			// Without this branch the cancellation fell through to the generic
			// wording below, which names the permission input - for plan mode
			// that is the tool's whole argument JSON, so the user was shown a
			// plan document as the thing they had just cancelled.
			return "You canceled forebrain's request to enter plan mode", false
		}
	}

	if isApprovalExitPlanMode(req) {
		switch {
		case decision.Approved && decision.HandOffModel != nil:
			return "You approved forebrain to exit plan mode and hand off to " + planReviewModelDisplay(
				decision.HandOffModel.Provider, decision.HandOffModel.Model, decision.HandOffModel.CatalogProvider,
			) + approvalEffortSuffix(decision.Effort), true
		case decision.Approved:
			return "You approved forebrain to exit plan mode", true
		case decision.Denied:
			return "You did not approve forebrain to exit plan mode", false
		case decision.Cancelled:
			return "You canceled forebrain's request to exit plan mode", false
		}
	}
	if strings.EqualFold(approvalToolName(req), "request_permissions") {
		switch {
		case decision.Approved:
			return "You approved the requested permissions", true
		case decision.Denied:
			return "You did not approve the requested permissions", false
		}
	}
	if isApprovalMemoryNote(req) {
		filename, _, ok := approvalMemoryNoteInput(req)
		target := "this memory note"
		if ok {
			target = "memory note " + filename
		}
		switch {
		case decision.Approved:
			return "You approved saving " + target, true
		case decision.Denied:
			return "You did not approve saving " + target, false
		case decision.Cancelled:
			return "You canceled saving " + target, false
		}
	}
	// A publish's gate names the skill and its next version; the generic tail
	// below would answer with "run <input>" and leak the tool name the whole
	// panel avoids.
	if isSkillPublishApproval(req) {
		name, _, ok := approvalSkillPublishInput(req)
		if ok {
			switch {
			case decision.Approved:
				return "You approved publishing " + name, true
			case decision.Denied:
				return "You did not approve publishing " + name, false
			case decision.Cancelled:
				return "You canceled publishing " + name, false
			}
		}
	}
	// Memory queries carry their whole argument JSON as the permission input, so
	// the generic "run <input>" wording below would print that JSON back at the
	// user. Name the action being authorized instead.
	if action := memoryQueryApprovalAction(req); action != "" {
		switch {
		case decision.Approved:
			return "You approved " + action, true
		case decision.Denied:
			return "You did not approve " + action, false
		case decision.Cancelled:
			return "You canceled " + action, false
		}
	}
	if isApprovalWebSearch(req) {
		query := approvalWebSearchQuery(req)
		target := "this web search"
		if query != "" {
			target = "a web search for “" + query + "”"
		}
		switch {
		case decision.Approved:
			return "You approved " + target, true
		case decision.Denied, decision.Cancelled:
			return "You did not approve " + target, false
		}
	}
	if isApprovalRetrieveOutput(req) {
		return retrieveOutputApprovalConfirmationText(req, decision)
	}
	if isApprovalFileMutation(req) {
		return fileMutationApprovalConfirmationText(req, decision)
	}

	update := decision.Update
	if update == nil {
		target := approvalConfirmationTarget(req)
		switch {
		case decision.Approved:
			if target == "" {
				return "You approved this request this time", true
			}
			return "You approved forebrain to run " + target + " this time", true
		case decision.Denied:
			if target == "" {
				return "You did not approve this request", false
			}
			return "You did not approve forebrain to run " + target, false
		case decision.Cancelled:
			if target == "" {
				return "You canceled this request", false
			}
			return "You canceled the request to run " + target, false
		default:
			return "", false
		}
	}
	if update.Type != safety.UpdateAddRules || update.Behavior != safety.BehaviorAllow || len(update.Rules) == 0 {
		return "", false
	}
	// A command remembered as one rule per clause is still one command, so the
	// confirmation names that command and then the part of it left free to
	// vary. Reading only the first rule would name a fragment instead.
	if len(update.Rules) > 1 && approvalIsBash(req) {
		command := approvalBashCommand(req)
		if command == "" {
			return "", false
		}
		prefixes := safety.CommandApprovalRulePrefixes(update.Rules)
		suffix := " every time this session"
		if update.Destination != safety.DestinationSession {
			suffix = ""
		}
		if len(prefixes) == 0 {
			if suffix == "" {
				return "You approved forebrain to always run " + command, true
			}
			return "You approved forebrain to run " + command + suffix, true
		}
		variants := " or its " + strings.Join(prefixes, ", ") + " variants"
		if suffix == "" {
			return "You approved forebrain to always run " + command + variants, true
		}
		return "You approved forebrain to run " + command + variants + suffix, true
	}
	// Which field the rule uses is what it grants, so the sentence reads it
	// rather than re-deriving the answer from the command.
	literalCommand := strings.TrimSpace(update.Rules[0].Command)
	commandPrefix := update.Rules[0].CommandPrefix
	rule := strings.TrimSpace(update.Rules[0].RuleContent)
	switch {
	// Rule content that is a JSON object is a tool's gate facts, not a
	// command; like approvalConfirmationTarget, the tool's name stands in.
	case rule != "" && !isToolOutputJSON(rule):
	case literalCommand != "":
		rule = literalCommand
	case len(commandPrefix) > 0:
		rule = strings.Join(commandPrefix, " ")
	default:
		rule = strings.TrimSpace(update.Rules[0].ToolName)
	}
	if rule == "" {
		return "", false
	}
	switch update.Destination {
	case safety.DestinationSession:
		return "You approved forebrain to run " + rule + " every time this session", true
	default:
		// A remembered host is not a command; "run domain:example.com" would
		// describe the wrong thing entirely. What the rule grants depends on
		// the tool that asked: a browser action is not a fetch (plan 555).
		if host := strings.TrimSpace(strings.TrimPrefix(rule, "domain:")); host != rule && host != "" {
			if isApprovalBrowserAct(req) {
				return "You approved forebrain to always act on " + host, true
			}
			return "You approved forebrain to always fetch " + host, true
		}
		// The confirmation spells the command out; printApprovalConfirmation
		// bounds it to approvalConfirmationMaxLines, so length is not this
		// function's problem.
		if len(commandPrefix) > 0 {
			return "You approved forebrain to always run commands that start with " + rule, true
		}
		return "You approved forebrain to always run " + rule, true
	}
}

func retrieveOutputApprovalConfirmationText(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) (string, bool) {
	action := "retrieve saved tool output"
	if input, ok := approvalRetrieveOutputInputValue(req); ok {
		target := fmt.Sprintf("saved output #%d", input.ID)
		switch {
		case input.Query != "":
			action = "search " + target + " for “" + truncateForDisplay(input.Query, 96) + "”"
		case input.Lines != "":
			action = "read " + target + " lines " + truncateForDisplay(input.Lines, 32)
		default:
			action = "retrieve " + target
		}
	}
	switch {
	case decision.Approved:
		suffix := " this time"
		if decision.Update != nil {
			if decision.Update.Destination == safety.DestinationSession {
				suffix = " for this session"
			} else {
				suffix = " without asking again"
			}
		}
		return "You approved Forebrain Harness to " + action + suffix, true
	case decision.Denied:
		return "You did not approve Forebrain Harness to " + action, false
	case decision.Cancelled:
		return "You canceled the request to " + action, false
	default:
		return "", false
	}
}

func fileMutationApprovalConfirmationText(req turn.ToolApprovalRequest, decision turn.ToolApprovalDecision) (string, bool) {
	update := decision.Update
	if update == nil {
		target := approvalFileMutationTarget(req)
		switch {
		case decision.Approved:
			if target == "" {
				return "You approved this file change", true
			}
			return fmt.Sprintf("You approved this change to `%s`", target), true
		case decision.Denied:
			if target == "" {
				return "You did not approve this file change", false
			}
			return fmt.Sprintf("You did not approve this change to `%s`", target), false
		case decision.Cancelled:
			if target == "" {
				return "You canceled this file change", false
			}
			return fmt.Sprintf("You canceled this change to `%s`", target), false
		default:
			return "", false
		}
	}
	if update.Type != safety.UpdateAddRules || update.Behavior != safety.BehaviorAllow || len(update.Rules) == 0 {
		return "", false
	}
	rule := strings.TrimSpace(update.Rules[0].RuleContent)
	if rule == "" {
		rule = approvalFileMutationTarget(req)
	}
	if update.Destination == safety.DestinationSession {
		if rule == "" {
			return "You approved changes to this file for this session", true
		}
		return fmt.Sprintf("You approved changes to `%s` for this session", rule), true
	}
	if rule == "" {
		return "You approved this file change", true
	}
	if fileRuleIsPattern(req, rule) {
		return fmt.Sprintf("You approved changes to files matching `%s`", rule), true
	}
	return fmt.Sprintf("You approved changes to `%s`", rule), true
}

func approvalFileMutationTarget(req turn.ToolApprovalRequest) string {
	if input := strings.TrimSpace(req.PermissionInput); input != "" {
		return input
	}
	return strings.TrimSpace(req.ExactRuleContent)
}

func fileRuleIsPattern(req turn.ToolApprovalRequest, rule string) bool {
	prefix := strings.TrimSpace(req.PrefixRuleContent)
	if prefix != "" && prefix != "*" && rule == prefix {
		return true
	}
	return strings.ContainsAny(rule, "*?[")
}

func approvalConfirmationTarget(req turn.ToolApprovalRequest) string {
	// A tool with no command of its own carries its gate facts as a JSON
	// object ({"category":"session"}, and a subagent's ids beside it): that
	// is not something forebrain runs, and printing it showed the user raw
	// JSON. Such a call is named by its tool.
	for _, target := range []string{approvalBashCommand(req), req.ExactRuleContent, req.PrefixRuleContent} {
		if target = strings.TrimSpace(target); target != "" && !isToolOutputJSON(target) {
			return target
		}
	}
	if tool := approvalToolName(req); tool != "" {
		return tool
	}
	return ""
}

// truncate clips overlay body text (tool input JSON, an option description) to
// max terminal columns. Like truncateForDisplay it counts columns rather than
// bytes, and repairs invalid UTF-8, so a non-ASCII path or commit message in
// the approved input is not cut mid-character or drawn as a stray glyph on the
// very screen the user is reading to decide.
func truncate(s string, max int) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "�")
	}
	if max <= 0 {
		return s
	}
	return runewidth.Truncate(s, max, "...")
}

type SelectItem struct {
	Label       string
	Description string
	Category    string
	Disabled    bool
	// ElideTail is the end of Description a two-column row must keep visible
	// when the column is too narrow: the /model picker sets the endpoint's api
	// path here, so a shortened URL still names its protocol (plan 267). ""
	// means the description wraps as every other list's does.
	ElideTail string
	// Protocol is a short protocol tag ("Anthropic" / "OpenAI") drawn in its own
	// accent column on an endpoint page opened through SelectEndpointPage. Only
	// endpoint pages set it; every other picker leaves it "" and keeps its own
	// columns.
	Protocol string
	// Mark is a bare glyph drawn one space right of the label — the /model
	// effort picker's gear on the level the model row is configured with. ""
	// is no mark. The glyph is not styled here: the renderer colours it, so
	// this type keeps no lipgloss dependency.
	Mark string
	// Status is a short label drawn at the row's right edge, quiet and whole —
	// the /config definitions list's "Primary" marker (plan 313, prototype
	// scene primary-listed). "" is no status. Like the mark it is unstyled
	// here: the renderer owns its colour, and a narrow row drops it.
	Status string
	// Value is what the row holds, drawn right-aligned in a track of its own
	// just left of the status — the /config panel's value column, so a list of
	// settings reads as name, value and status (plan 321). "" is no value; the
	// renderer caps and elides it, and a narrow row drops it.
	Value string
	// Danger marks the row's label destructive — the /config delete
	// confirmation's Remove item (prototype .item.danger), so the row that
	// discards work reads as the risky one. Like the mark it carries no style:
	// the renderer owns the colour, and no other list sets it.
	Danger bool
	// Locked marks a row whose value was set when it was created and cannot be
	// changed afterwards — a saved definition's Name and Primary (plan 350,
	// prototype .item.locked). The row stays on screen and stays reachable so
	// Enter can answer why it will not open; it is drawn muted. Nothing else
	// sets it.
	Locked bool
}

type Selector interface {
	Select(label string, options []string, defaultOption string) (string, bool, error)
	MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error)
	Input(label string, defaultValue string) (string, bool, error)
	// Secret asks for a value that must not be shown, such as an API key.
	Secret(label string, defaultValue string) (string, bool, error)
	Confirm(label string, defaultValue bool) (bool, bool, error)
	// SelectRich opens on items[defaultIdx] — the setting in force, or the
	// answer given before on a page shown again — or on the first row when
	// defaultIdx names none (-1).
	SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error)
	// Review shows facts to check and the actions to take on them, opening
	// on actions[defaultIdx] (the first when -1), and returns the index of
	// the action chosen.
	Review(label string, facts []turn.StatusFact, actions []string, defaultIdx int) (int, bool, error)
}

// PagedRichSelector is an optional Selector capability for pickers backed by a
// paginated store. When the cursor reaches the last loaded item, the picker
// calls fetchMore for the next page (nil or empty means exhausted) and appends
// the returned rows, so the whole history is browsable with ↓ while memory
// stays bounded by the pages actually visited. Implemented by Forebrain Harness's
// interactive selector without widening the general Selector interface used by
// callers; line-based selectors keep the plain SelectRich single-page behavior.
type PagedRichSelector interface {
	SelectRichPaged(label string, items []SelectItem, defaultIdx int, fetchMore func() []SelectItem) (int, bool, error)
}

// TabbedSelectOptions shapes a tabbed picker.
type TabbedSelectOptions struct {
	// DefaultIdx is the row the picker opens on, an index into items; one that
	// names no selectable row opens the first tab's first row.
	DefaultIdx int
	// Checked are the rows checked when a multi-select opens.
	Checked []int
	// Uncounted are tabs shown without a row count: a tab of actions rather
	// than of things.
	Uncounted []string
}

// TabbedRichSelector is an optional Selector capability for a long list that
// sorts into a few kinds: each item's Category is a tab, one tab is shown at a
// time, and every row is two columns — the label, then the description, each
// left-aligned, a fixed gap apart. Tabs come in the order their category first
// appears in items. Implemented by the interactive selector without widening
// Selector; selectRichTabbed and multiSelectRichTabbed fall back to the plain
// primitives for every other selector.
type TabbedRichSelector interface {
	// SelectRichTabbed returns the index into items of the row chosen.
	SelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error)
	// MultiSelectRichTabbed returns the indices into items checked when the
	// user confirms, ascending.
	MultiSelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error)
}

type MemorySettingsAction int

const (
	MemorySettingsCancel MemorySettingsAction = iota
	MemorySettingsSave
	// MemorySettingsResetProject clears only the current session's own
	// project scope — the common "forget what you learned about this repo"
	// ask, and the default of the two reset options.
	MemorySettingsResetProject
	// MemorySettingsResetAll clears every project plus global preferences.
	MemorySettingsResetAll
)

type MemorySettingsResult struct {
	Action  MemorySettingsAction
	Enabled bool
}

// MemorySettingsSelector is an optional capability implemented by Forebrain Harness's
// selectors without widening the general Selector interface used by callers.
type MemorySettingsSelector interface {
	SelectMemorySettings(enabled bool) (MemorySettingsResult, error)
}

// InfoOverlaySelector shows a read-only report as a dismissable overlay. It is
// optional for the same reason MemorySettingsSelector is: only the raw selector
// owns a terminal it can paint an overlay into, so callers fall back to writing
// the report into the transcript when a selector does not implement it.
type InfoOverlaySelector interface {
	ShowInfo(label string, body string) error
	// ConfirmInfo shows a report the user reads before deciding, with the
	// decision in the same block: true when they take action.
	ConfirmInfo(label string, body string, action string) (bool, error)
}

// ConnectProgressSelector is an optional capability of a selector that
// can show a live line while a sign-in runs. A selector without it
// simply shows nothing: the sign-in still works, it just has no
// progress line.
type ConnectProgressSelector interface {
	// ConnectProgress installs a live line whose text comes from stage()
	// on every paint, and returns a call that ends the line.
	ConnectProgress(stage func() string) func()
}

// ConnectWaitSelector is an optional capability of a selector that can hold the
// terminal's input while a sign-in waits for the person in the browser. Without
// it the wait owns nothing: the page the flow printed — the address and the
// code — cannot be selected, because the surface has captured the mouse and the
// only servo that selection has is the input loop the wait is blocking.
type ConnectWaitSelector interface {
	// AwaitSignIn owns input until the flow's outcome arrives on done: a mouse
	// drag selects and copies the page's text with the conversation's own
	// semantics (release copies, Ctrl+C copies while a selection stands), the
	// wheel scrolls the transcript, and Esc or Ctrl+C abandons the sign-in —
	// which reports ErrCancelled to the caller. It otherwise returns the flow's
	// outcome exactly as Login.Wait did.
	AwaitSignIn(done <-chan error) error
}

// ConnectPanelPage is one stage of a /connect panel as its owner words it: the
// head, the body that scrolls, the key hint pinned under it, and — while the
// stage asks for one — the label of its editable field. It is a value, read by
// the surface on every paint, so a stage that learns something new (a late
// address, a ticking deadline) repaints by returning different words.
type ConnectPanelPage struct {
	Title string
	Body  string
	Hint  string
	// InputLabel names the field this stage asks for, empty when it asks for
	// none. The surface owns that field's text: what is typed, submitted and
	// cleared is never the caller's.
	InputLabel string
}

// ConnectPanelSelector is an optional capability of a selector that can show a
// /connect stage as the command panel rather than as transcript text. A
// sign-in's address, code, callback field, submit failure and fetch state all
// belong there: written into the conversation they scroll away from the wait
// that needs them, and the wait then blocks the very input loop that would let
// the user copy them.
type ConnectPanelSelector interface {
	// TryRunConnectPanel owns the terminal from the stage's first paint to its
	// end. page is called by the surface, outside its render lock, to ask what
	// the stage says now; done carries the flow's own outcome and is the only
	// signal that the work finished; submit, when not nil, hands over the
	// field's text and may block, so it never runs on the paint path.
	//
	// handled=false reports no panel capability at all: the caller then takes
	// its plain-text path exactly as before, and the surface has consumed
	// nothing. A surface that has the capability but cannot take the terminal
	// reports handled=true with the error, so a stage is never silently printed
	// instead of shown.
	TryRunConnectPanel(ctx context.Context, page func() ConnectPanelPage, done <-chan error,
		submit func(context.Context, string) error) (handled bool, err error)
}

func NewSelector(out io.Writer, readLine func(context.Context) (string, error)) Selector {
	return &lineSelector{out: out, readLine: readLine}
}

func NewInteractiveSelector(out io.Writer, readLine func(context.Context) (string, error), in *os.File, renderer *Renderer) Selector {
	if in == nil {
		return &lineSelector{out: out, readLine: readLine}
	}
	return newRawSelector(in, renderer)
}

func compactNonEmpty(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if strings.TrimSpace(item) == "" {
			continue
		}
		out = append(out, strings.TrimSpace(item))
	}
	return out
}

func sanitizeInteractiveOption(input string) string {
	replaced := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(input)
	parts := strings.Fields(replaced)
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " ")
}

type lineSelector struct {
	out      io.Writer
	readLine func(context.Context) (string, error)
}

func (s *lineSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	if len(options) == 0 || s.readLine == nil {
		return "", false, nil
	}
	if s.out != nil {
		if text := strings.TrimSpace(label); text != "" {
			writeSelectorLine(s.out, text)
		}
		for i, option := range options {
			writeSelectorLine(s.out, fmt.Sprintf("  %d) %s", i+1, option))
		}
		_, _ = fmt.Fprint(s.out, "> ")
	}
	line, err := s.readLine(context.Background())
	if err != nil {
		return "", false, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		if strings.TrimSpace(defaultOption) == "" {
			return "", false, nil
		}
		return strings.TrimSpace(defaultOption), true, nil
	}
	var idx int
	if _, scanErr := fmt.Sscanf(line, "%d", &idx); scanErr == nil {
		if idx >= 1 && idx <= len(options) {
			return options[idx-1], true, nil
		}
		return "", false, nil
	}
	for _, option := range options {
		if option == line {
			return option, true, nil
		}
	}
	return "", false, nil
}

func (s *lineSelector) MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error) {
	if len(options) == 0 || s.readLine == nil {
		return nil, false, nil
	}
	defaultSet := make(map[string]struct{}, len(defaultOptions))
	for _, option := range defaultOptions {
		option = strings.TrimSpace(option)
		if option != "" {
			defaultSet[option] = struct{}{}
		}
	}
	if s.out != nil {
		if text := strings.TrimSpace(label); text != "" {
			writeSelectorLine(s.out, text)
		}
		for i, option := range options {
			mark := " "
			if _, ok := defaultSet[option]; ok {
				mark = "x"
			}
			writeSelectorLine(s.out, fmt.Sprintf("  %d) [%s] %s", i+1, mark, option))
		}
		writeSelectorLine(s.out, "Enter comma-separated numbers or exact labels. Empty input keeps defaults.")
		_, _ = fmt.Fprint(s.out, "> ")
	}
	line, err := s.readLine(context.Background())
	if err != nil {
		return nil, false, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return append([]string(nil), defaultOptions...), true, nil
	}
	parts := strings.Split(line, ",")
	selected := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var idx int
		if _, scanErr := fmt.Sscanf(part, "%d", &idx); scanErr == nil {
			if idx >= 1 && idx <= len(options) {
				option := options[idx-1]
				if _, ok := seen[option]; !ok {
					seen[option] = struct{}{}
					selected = append(selected, option)
				}
			}
			continue
		}
		for _, option := range options {
			if option != part {
				continue
			}
			if _, ok := seen[option]; ok {
				break
			}
			seen[option] = struct{}{}
			selected = append(selected, option)
			break
		}
	}
	return selected, true, nil
}

func (s *lineSelector) SelectMemorySettings(enabled bool) (MemorySettingsResult, error) {
	if s == nil || s.readLine == nil {
		return MemorySettingsResult{Action: MemorySettingsCancel}, nil
	}
	for {
		if s.out != nil {
			writeSelectorLine(s.out, "Memories")
			writeSelectorLine(s.out, fmt.Sprintf("  1) [%s] Memories — Read memories, generate memories from this and following threads, and expose the memories_* tools.", memoryCheckbox(enabled)))
			writeSelectorLine(s.out, "  2) Reset memories — Clear local memory files and summaries. Threads remain intact.")
			writeSelectorLine(s.out, "Enter 1 to toggle, s to save, 2 to reset, or q to cancel.")
			_, _ = fmt.Fprint(s.out, "> ")
		}
		line, err := s.readLine(context.Background())
		if err != nil {
			return MemorySettingsResult{}, err
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "1", "memories", "use memories", "use", "generate memories", "generate":
			enabled = !enabled
		case "", "s", "save":
			return MemorySettingsResult{Action: MemorySettingsSave, Enabled: enabled}, nil
		case "q", "quit", "cancel", "esc", "escape":
			return MemorySettingsResult{Action: MemorySettingsCancel}, nil
		case "2", "reset":
			if s.out != nil {
				writeSelectorLine(s.out, "Reset memories")
				writeSelectorLine(s.out, "  1) Reset this project's memories")
				writeSelectorLine(s.out, "  2) Reset everything (every project + global)")
				writeSelectorLine(s.out, "  3) Go back")
				_, _ = fmt.Fprint(s.out, "> ")
			}
			confirm, err := s.readLine(context.Background())
			if err != nil {
				return MemorySettingsResult{}, err
			}
			switch strings.ToLower(strings.TrimSpace(confirm)) {
			case "1", "reset this project's memories", "reset this project":
				return MemorySettingsResult{Action: MemorySettingsResetProject}, nil
			case "2", "reset everything (every project + global)", "reset everything":
				return MemorySettingsResult{Action: MemorySettingsResetAll}, nil
			}
		}
	}
}

func memoryCheckbox(value bool) string {
	if value {
		return "x"
	}
	return " "
}

func writeSelectorLine(out io.Writer, text string) {
	if out == nil {
		return
	}
	_, _ = fmt.Fprintf(out, "%s\r\n", text)
}

func (s *lineSelector) Input(label string, defaultValue string) (string, bool, error) {
	if s.readLine == nil {
		return "", false, nil
	}
	if s.out != nil {
		if text := strings.TrimSpace(label); text != "" {
			_, _ = fmt.Fprint(s.out, text+": ")
		}
	}
	line, err := s.readLine(context.Background())
	if err != nil {
		return "", false, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		line = strings.TrimSpace(defaultValue)
	}
	return line, true, nil
}

// Secret reads a secret like any other answer: piped input has no screen to
// hide it on.
func (s *lineSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *lineSelector) Review(label string, facts []turn.StatusFact, actions []string, defaultIdx int) (int, bool, error) {
	if len(actions) == 0 {
		return -1, false, nil
	}
	if s.out != nil {
		if text := strings.TrimSpace(label); text != "" {
			writeSelectorLine(s.out, text)
		}
		for _, fact := range facts {
			writeSelectorLine(s.out, "  "+fact.Label+": "+fact.Value)
		}
	}
	def := actions[0]
	if defaultIdx >= 0 && defaultIdx < len(actions) {
		def = actions[defaultIdx]
	}
	chosen, ok, err := s.Select("", actions, def)
	if err != nil || !ok {
		return -1, ok, err
	}
	for i, action := range actions {
		if action == chosen {
			return i, true, nil
		}
	}
	return -1, false, nil
}

func (s *lineSelector) Confirm(label string, defaultValue bool) (bool, bool, error) {
	if s.readLine == nil {
		return false, false, nil
	}
	def := "y/N"
	if defaultValue {
		def = "Y/n"
	}
	if s.out != nil {
		_, _ = fmt.Fprintf(s.out, "%s (%s): ", strings.TrimSpace(label), def)
	}
	line, err := s.readLine(context.Background())
	if err != nil {
		return false, false, err
	}
	line = strings.ToLower(strings.TrimSpace(line))
	if line == "" {
		return defaultValue, true, nil
	}
	switch line {
	case "y", "yes", "true", "1":
		return true, true, nil
	case "n", "no", "false", "0":
		return false, true, nil
	default:
		return defaultValue, false, nil
	}
}

func (s *lineSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	opts := make([]string, 0, len(items))
	idxMap := make([]int, 0, len(items))
	for i, item := range items {
		if item.Disabled {
			continue
		}
		opts = append(opts, item.Label)
		idxMap = append(idxMap, i)
	}
	if len(opts) == 0 {
		return -1, false, nil
	}
	defOpt := ""
	if defaultIdx >= 0 && defaultIdx < len(items) {
		defOpt = items[defaultIdx].Label
	}
	chosen, ok, err := s.Select(label, opts, defOpt)
	if err != nil || !ok {
		return -1, ok, err
	}
	for j, opt := range opts {
		if opt == chosen {
			return idxMap[j], true, nil
		}
	}
	return -1, false, nil
}
