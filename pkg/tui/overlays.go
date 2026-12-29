// Modal overlays: approvals, questions, and the rich selector.
package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"golang.org/x/term"
)

// approvalOverlay renders the dedicated tool-approval UI: command header,
// decision-specific choices and an optional explain pane. It drives rawSelector
// key input directly — it does NOT call rawSelector.Select. The overlay
// renders IN the viewport surface as a bottom-pinned composer block with a
// separator rule above; the transcript stays visible and text-selectable.
type approvalOverlay struct {
	// ctx is the request's context: it cancels a wait for the input while
	// another surface owns it, so a cancelled run's approval leaves the queue
	// without an answer.
	ctx            context.Context
	out            io.Writer
	rs             *rawSelector
	req            turn.ToolApprovalRequest
	options        []overlayChoice
	cursor         int
	showExplain    bool
	showHelp       bool
	feedbackBuf    []rune
	feedbackCursor int
	// feedback is which flow the feedback editor is open for (see
	// feedbackKind); feedbackBuf/feedbackCursor hold its text.
	feedback feedbackKind
	// feedbackFirstRow is the index, within the lines the overlay last built,
	// of the first row of the feedback field. feedbackLayout is the exact visual
	// layout rendered there, shared by cursor placement, vertical movement and
	// mouse hit-testing.
	feedbackFirstRow int
	feedbackLayout   approvalFeedbackLayout
	// planReviewPicking is true while the user is choosing a model in the
	// picker (which purpose it serves is planPickerPurpose). planReviewCursor
	// indexes planReviewFiltered — the models the filter leaves, in the order
	// the list draws them.
	planReviewPicking bool
	planPickerPurpose planPickerPurpose
	planReviewCursor  int
	// planReviewShown is set once the picker has been painted since it opened:
	// its first paint starts the overlay at the picker's question, at row
	// planReviewTopRow, and later ones only follow the selection.
	planReviewShown  bool
	planReviewTopRow int
	// planReviewFilter narrows the reviewer list and planReviewInFilter is true
	// while the keyboard is in it: the list keeps no > then, exactly like every
	// other picker's filter. planReviewFiltered indexes req.PlanReviewModels in
	// the order the list draws them — positions, not copies, so a row keeps its
	// id and endpoint.
	planReviewFilter   filterField
	planReviewInFilter bool
	planReviewFiltered []int
	// planEffortPicking is true while the picker's second screen — the model's
	// thinking levels — is open. planEffortModel is the row chosen on the first
	// screen (it carries the levels and the one it is configured with),
	// planEffortOptions the levels drawn, and planEffortCursor the one under
	// the >.
	planEffortPicking bool
	planEffortModel   turn.PlanReviewModelOption
	planEffortPurpose planPickerPurpose
	planEffortOptions []string
	planEffortCursor  int
	// focusStart and focusEnd are the rows [start, end) kept on screen as last
	// rendered: the selected option, or the selected reviewer while picking —
	// with the picker's question over the first and its key hint under the
	// last, which the list's two ends would otherwise scroll out of sight.
	// Equal when nothing is selected.
	focusStart, focusEnd int
	// confirmFn is called with the decision before Run() returns (and before
	// the deferred release/EndOverlay) so the approval confirmation frame is
	// added to the viewport without a race window against async tool
	// notifications from the paused run.
	confirmFn func(turn.ToolApprovalRequest, turn.ToolApprovalDecision)
	// keepOptionsInView is true for renders that must bring the option rows
	// back on screen: the initial open and every key that changes what is
	// selected or shown. The scroll keys clear it so paging up through a tall
	// diff is not undone by the repaint that follows the key.
	keepOptionsInView bool
	// diffBody memoises the styled diff for the current width and theme. The
	// request is immutable for the overlay's lifetime, so the syntax
	// highlighting runs once instead of on every keystroke
	// (buildApprovalContent runs on each key, and a whole-file diff is far too
	// expensive to re-highlight that often).
	diffBody approvalDiffCache
}

// approvalDiffCache holds one rendered diff body keyed by the render inputs
// that can change while the overlay is open.
type approvalDiffCache struct {
	valid bool
	width int
	theme DiffTheme
	lines []string
}

// approvalFeedbackLayout is the one visual layout of the feedback field that
// rendering, the hardware cursor, vertical movement and mouse hit-testing all
// read. lines are the rows exactly as they are painted (prefix included); rows
// carries each row's prefix width and the half-open feedbackBuf rune range it
// shows; cursorRow/cursorCol are the caret's position within the field, with
// the column measured from the start of the row including its prefix.
type approvalFeedbackLayout struct {
	lines     []string
	rows      []composerTextRow
	cursorRow int
	cursorCol int
}

// planPickerPurpose is what the shared model picker is open for: a reviewer
// (the request the row always meant) or the executor of a hand-off (283). The
// list, cursor and scrolling are one implementation; the question line, the
// footer and what Enter returns are the purpose's.
type planPickerPurpose int

const (
	pickReview planPickerPurpose = iota
	pickHandOff
)

// overlayChoice holds the server-derived decision represented by one row.
type overlayChoice struct {
	label       string
	dst         safety.PermissionDestination
	allowOnce   bool
	denyOnce    bool
	cancel      bool
	ruleContent string
	isPlanDeny  bool
	// feedbackInput marks the "No" row: selecting it opens the feedback
	// editor rather than deciding — empty Enter refuses without words,
	// written Enter refuses with them (plan 129).
	feedbackInput bool
	isPlanReview  bool
	isHandOff     bool
	isReviewAgain bool
	clearContext  bool
	planOnly      bool
	commandPrefix safety.ExecPolicyAmendment
	// commandRules is the server-proposed rule set a remembered Bash command
	// stores, which replaces ruleContent when the row carries one.
	commandRules []safety.PermissionRuleValue
}

// approvalRefusalPlaceholder is what the No row's input field shows before the
// user has typed anything: the invitation to say what to do differently.
const approvalRefusalPlaceholder = "and tell Forebrain Harness what to do differently"

// feedbackKind names which flow the feedback editor is open for. The closed
// value means the option list is what is on screen.
type feedbackKind int

const (
	feedbackClosed feedbackKind = iota
	// feedbackRefusal is the No row of an ordinary approval: Enter with words
	// refuses with them, empty Enter refuses without words, Esc refuses
	// without words too (plan 129).
	feedbackRefusal
	// feedbackPlanDeny is exit-plan's "keep planning": the words are required
	// — empty Enter submits nothing — while Esc refuses without words and
	// stops the turn (plan 129).
	feedbackPlanDeny
)

// rememberCommandLabel words the persistent command choice from the scope the
// service derived for it. The engine decides what the choice covers; this
// decides only how to say it, which is why every other surface renders the
// same scope in its own language instead of re-deriving the answer.
func rememberCommandLabel(scope safety.CommandApprovalScope) string {
	switch scope.Kind {
	case safety.CommandApprovalScopePrefix:
		if len(scope.Prefixes) == 0 {
			return "Yes, and don't ask again for commands that start with this prefix"
		}
		return fmt.Sprintf("Yes, and don't ask again for commands that start with `%s`", scope.Prefixes[0])
	case safety.CommandApprovalScopeCommandWithVariants:
		// Past a few prefixes the list is longer than the row, and naming some
		// of them would describe less than what is granted.
		if len(scope.Prefixes) > 3 {
			return "Yes, and don't ask again for this command or its variants"
		}
		quoted := make([]string, 0, len(scope.Prefixes))
		for _, prefix := range scope.Prefixes {
			quoted = append(quoted, "`"+prefix+"`")
		}
		return fmt.Sprintf("Yes, and don't ask again for this command or its %s variants", strings.Join(quoted, ", "))
	default:
		// The command is displayed in full above the choices and the rules
		// authorize it alone, so the row says so once. Repeating the text here
		// would wrap the long ones and, worse, read like a pattern.
		return "Yes, and don't ask again for this command"
	}
}

func newApprovalOverlay(ctx context.Context, out io.Writer, rs *rawSelector, req turn.ToolApprovalRequest, confirmFn func(turn.ToolApprovalRequest, turn.ToolApprovalDecision)) *approvalOverlay {
	percentUsed := 0
	if rs != nil && rs.renderer != nil {
		stats := rs.renderer.ComposerTokenStats("")
		if stats.PercentLeft > 0 {
			percentUsed = 100 - stats.PercentLeft
		}
	}
	choices := buildOverlayChoices(req, percentUsed)
	return &approvalOverlay{
		ctx:               ctx,
		out:               out,
		rs:                rs,
		req:               req,
		options:           choices,
		confirmFn:         confirmFn,
		keepOptionsInView: true,
	}
}

func buildOverlayChoices(req turn.ToolApprovalRequest, percentUsed int) []overlayChoice {
	if isApprovalExitPlanMode(req) {
		return buildExitPlanChoices(req, percentUsed)
	}
	return buildProposedOverlayChoices(req)
}

func buildProposedOverlayChoices(req turn.ToolApprovalRequest) []overlayChoice {
	ruleContent, _, _ := overlayRuleContent(req)
	choices := make([]overlayChoice, 0, len(req.AvailableDecisions))
	for _, option := range req.AvailableDecisions {
		switch option.Decision {
		case safety.DecisionAccept:
			label := "Yes, proceed"
			if isApprovalWebSearch(req) {
				label = "Yes, search the web"
			} else if isApprovalWebFetch(req) {
				label = "Yes, fetch the page"
			}
			choices = append(choices, overlayChoice{label: label, allowOnce: true})
		case safety.DecisionAcceptForSession:
			label := "Yes, and don't ask again for this request in this session"
			switch {
			case req.RequestedPermissions != nil:
				label = "Yes, grant these permissions for this session"
			case isApprovalFileMutation(req):
				label = "Yes, and don't ask again for these files"
			case safety.ApprovalFileTool(approvalToolName(req)):
				label = "Yes, and don't ask again for this file in this session"
			case strings.HasPrefix(strings.ToLower(approvalToolName(req)), "mcp__"):
				label = "Yes, and don't ask again for this tool in this session"
			}
			choices = append(choices, overlayChoice{label: label, dst: safety.DestinationSession, ruleContent: ruleContent})
		case safety.DecisionAcceptAndRemember:
			label := "Yes, and don't ask again for this tool"
			host := strings.TrimSpace(strings.TrimPrefix(ruleContent, "domain:"))
			dst := safety.DestinationLocalSettings
			switch {
			case approvalIsBash(req):
				label = rememberCommandLabel(option.CommandScope)
				dst = safety.DestinationOperatorRules
			case host != "" && host != strings.TrimSpace(ruleContent):
				label = fmt.Sprintf("Yes, and don't ask again for `%s`", host)
			}
			choices = append(choices, overlayChoice{
				label: label, dst: dst, ruleContent: ruleContent,
				commandRules: append([]safety.PermissionRuleValue(nil), option.CommandRules...),
			})
		case safety.DecisionAcceptWithExecPolicyAmendment:
			if len(option.ExecPolicyAmendment) > 0 {
				choices = append(choices, overlayChoice{
					label: rememberCommandLabel(option.CommandScope), dst: safety.DestinationOperatorRules,
					commandPrefix: append(safety.ExecPolicyAmendment(nil), option.ExecPolicyAmendment...),
				})
			}
		case safety.DecisionGrantForTurn:
			choices = append(choices, overlayChoice{label: "Yes, grant these permissions for this turn", allowOnce: true})
		case safety.DecisionGrantForSession:
			choices = append(choices, overlayChoice{label: "Yes, grant these permissions for this session", dst: safety.DestinationSession})
		case safety.DecisionDecline:
			label := "No, continue without permissions"
			switch {
			case isApprovalMemoryNote(req):
				label = "No, don't save this note"
			case isApprovalMemoryQuery(req):
				label = "No, continue without reading memory"
			}
			choices = append(choices, overlayChoice{label: label, denyOnce: true})
		case safety.DecisionCancel:
			// The No row is an input field (plan 129): the label says no,
			// the placeholder says the words are optional, and selecting
			// the row opens the editor instead of deciding.
			choices = append(choices, overlayChoice{label: "No", cancel: true, feedbackInput: true})
		}
	}
	if len(choices) == 0 {
		return []overlayChoice{{label: "No", cancel: true, feedbackInput: true}}
	}
	return choices
}

// buildExitPlanChoices lays the exit-plan rows out in one order for both
// project types: agree-class first, then No, then the review rows (owner
// 2026-11-10). The number keys follow the visible rows, so they move with
// what the request offers — the hand-off row only when another model makes
// it real (plan 439 dropped the git-repository half), the again row only
// when a previous review exists — while y, n and m keep their
// semantic jumps wherever the rows land.
func buildExitPlanChoices(req turn.ToolApprovalRequest, percentUsed int) []overlayChoice {
	handOff := overlayChoice{label: "Yes, hand off to another model", isHandOff: true}
	review := overlayChoice{label: "Ask another model to review this plan", isPlanReview: true}
	again := overlayChoice{}
	if req.PreviousPlanReview != nil {
		again = overlayChoice{
			label: "Ask " + planReviewModelDisplay(
				req.PreviousPlanReview.Model.Provider, req.PreviousPlanReview.Model.Model, req.PreviousPlanReview.Model.CatalogProvider,
			) + " to review it again",
			isReviewAgain: true,
		}
	}
	reviewRows := func() []overlayChoice {
		if len(req.PlanReviewModels) == 0 {
			return nil
		}
		rows := []overlayChoice{review}
		if req.PreviousPlanReview != nil {
			rows = append(rows, again)
		}
		return rows
	}
	// Office conversations keep their own verdicts (plan 148): no
	// clear-context exit, plus "keep the plan only" as a first-class answer.
	// The deny row keeps the same input field the coding one has.
	if req.ProjectType == state.ProjectTypeOffice {
		choices := []overlayChoice{
			{label: "Yes, carry out the plan", allowOnce: true},
		}
		if req.HandOffAvailable {
			choices = append(choices, handOff)
		}
		choices = append(choices,
			overlayChoice{label: "No, revise the plan", denyOnce: true, isPlanDeny: true},
			overlayChoice{label: "Keep the plan only, don't carry it out", allowOnce: true, planOnly: true},
		)
		return append(choices, reviewRows()...)
	}
	clearLabel := "Yes, clear context and proceed"
	if percentUsed > 0 {
		clearLabel = fmt.Sprintf("Yes, clear context (%d%% used) and proceed", percentUsed)
	}
	choices := []overlayChoice{
		{label: clearLabel, allowOnce: true, clearContext: true},
		{label: "Yes, proceed", allowOnce: true},
	}
	if req.HandOffAvailable {
		choices = append(choices, handOff)
	}
	choices = append(choices, overlayChoice{label: "No, keep planning", denyOnce: true, isPlanDeny: true})
	return append(choices, reviewRows()...)
}

func overlayRuleContent(req turn.ToolApprovalRequest) (ruleContent string, labelContent string, prefixMode bool) {
	exact := strings.TrimSpace(req.ExactRuleContent)
	prefix := strings.TrimSpace(req.PrefixRuleContent)
	tool := approvalToolName(req)
	canonical := safety.CanonicalToolName(tool)
	if strings.EqualFold(canonical, "Bash") {
		if prefix != "" && prefix != "*" {
			return prefix, prefix, true
		}
		return exact, "", false
	}
	if strings.HasPrefix(tool, "mcp__") {
		if prefix != "" && prefix != "*" {
			return prefix, prefix, true
		}
		if exact != "" {
			return exact, "", false
		}
		return tool, "", false
	}
	if prefix != "" && prefix != "*" {
		return prefix, prefix, true
	}
	if exact != "" {
		return exact, "", false
	}
	if tool != "" {
		return tool, "", false
	}
	return prefix, "", prefix != "" && prefix != "*"
}

// Run acquires raw input, renders the overlay IN the viewport surface as a
// bottom-pinned composer block (with a separator rule above), and blocks until
// the user makes a decision or the operation is cancelled. The transcript stays
// visible and text-selectable with the same mouse semantics as the main turn.
// In viewport mode the renderer mutex is NOT held across readKey — each
// renderViewport call locks it internally via SetOverlayComposer — so a racing
// frame paint can't deadlock. In non-viewport mode the raw-selector mutex is
// held for the overlay's background rendering but is released before the
// confirmation callback runs, so confirmFn (which calls
// PrintApprovalConfirmation → Renderer mutex) never re-enters the same mutex.
func (o *approvalOverlay) Run() (turn.ToolApprovalDecision, error) {
	if o.rs == nil {
		return turn.ToolApprovalDecision{}, fmt.Errorf("tui approvals require an interactive raw terminal")
	}
	release, acquired := o.waitForComposerInput()
	if !acquired {
		// The request's context was cancelled while this approval waited for
		// stdin. There is nobody left to answer it, so it leaves exactly the
		// way a cancelled approval always has.
		return o.dismissDecision(), nil
	}
	defer release()
	// Ignore selection keys that were queued before this overlay owned stdin.
	// Input typed after the first render below remains normal approval input.
	o.rs.discardPreOpenInput()
	// In non-viewport mode, hold the raw-selector mutex to serialise writes
	// against the renderer.  In viewport mode the renderer locks per-render
	// via SetOverlayComposer, so the mutex is NOT held across readKey.
	mutexHeld := false
	if o.rs != nil && !o.rs.inViewportOverlay() && o.rs.mu != nil {
		o.rs.mu.Lock()
		mutexHeld = true
	}
	defer func() {
		if mutexHeld {
			o.rs.mu.Unlock()
		}
	}()
	o.resetFocusForOpen()
	o.rs.resetOverlayViewportState()
	o.renderViewport()
	defer o.rs.withCaretPlacer(o.placeFeedbackCaret)()
	defer o.rs.withFieldProbe(o.feedbackTakes)()
	for {
		key, err := o.rs.readKeyWithMode(o.feedback != feedbackClosed)
		if err != nil {
			return turn.ToolApprovalDecision{}, err
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			// Forward the mouse event to the viewport's text selection
			// system so the user can drag-select text, double-click to
			// select a word, or triple-click to select a line in the
			// overlay content and the transcript above it. The viewport
			// routes press/drag/release for text selection, wheel for
			// scrolling (overlay content or transcript depending on the
			// pointer row), and move for hover highlights.
			// dispatchMouse handles all of these internally.
			o.rs.dispatchMouse(key.mouse)
			continue
		}
		// A selection made in the feedback field belongs to this key: the edit
		// keys consume it, anything else drops it, so the highlight never hangs
		// over text a later key has already moved or replaced.
		if !keyEditsTextField(key.kind) {
			o.rs.clearViewportSelection()
		}
		decision, done := o.handleKey(key)
		if done {
			// Release the non-viewport mutex before the confirmation
			// callback so printApprovalConfirmation →
			// PrintApprovalConfirmation can acquire the renderer mutex
			// without re-entrancy.
			if mutexHeld {
				o.rs.mu.Unlock()
				mutexHeld = false
			}
			if o.confirmFn != nil {
				o.confirmFn(o.req, decision)
			}
			return decision, nil
		}
		o.renderViewport()
	}
}

func (o *approvalOverlay) resetFocusForOpen() {
	o.cursor = 0
	o.keepOptionsInView = true
	o.showExplain = false
	o.showHelp = false
	o.feedback = feedbackClosed
	o.exitPlanReviewMode()
	o.clearFeedback()
}

// clearFeedback drops the feedback field. feedbackLayout addresses feedbackBuf
// by rune range, so the two are only ever cleared together: a layout left
// behind would describe a buffer that no longer exists.
func (o *approvalOverlay) clearFeedback() {
	o.feedbackBuf = nil
	o.feedbackCursor = 0
	o.feedbackLayout = approvalFeedbackLayout{}
	o.feedbackFirstRow = 0
}

// buildApprovalContent renders the overlay body (everything EXCEPT the top
// separator rule) to a flat slice of visual lines plus the 0-based cursor row
// within them. renderViewport hands the lines to the viewport painter, which
// prepends the separator rule and positions the block at the bottom.
// cursorLine points at the feedback editor row when editing, or -1 to
// hide the hardware cursor during option selection (the "> " arrow is the
// indicator).
func (o *approvalOverlay) buildApprovalContent(width int) ([]string, int) {
	lines := make([]string, 0, 24)
	cursorLine := -1
	lineCount := 0
	o.focusStart, o.focusEnd = 0, 0
	focusToEnd := false
	writeLine := func(format string, args ...any) {
		line := format
		if len(args) != 0 {
			line = fmt.Sprintf(format, args...)
		}
		for _, visual := range approvalOverlayVisualLines(line, width) {
			lines = append(lines, visual)
			lineCount++
		}
	}

	// Command header
	switch {
	case isApprovalWebSearch(o.req):
		writeLine("\x1b[1mWeb search approval\x1b[0m")
	case isApprovalWebFetch(o.req):
		// The first body line already names the action, so a title would only
		// repeat it. An empty case keeps web_fetch out of the generic
		// "Tool approval" header without inventing a second wording.
	case isApprovalRetrieveOutput(o.req):
		writeLine("\x1b[1mSaved output approval\x1b[0m")
	case isApprovalMemoryNote(o.req):
		writeLine("\x1b[1mMemory note approval\x1b[0m")
	case isApprovalMemoryQuery(o.req):
		writeLine("\x1b[1mMemory access approval\x1b[0m")
	case isSkillPublishApproval(o.req):
		writeLine("\x1b[1mPublish skill\x1b[0m")
	default:
		// The question this approval asks, in the words the person answers.
		// The tool's name is the engine's own label for the call, and the
		// reader is approving what the call does (owner 2026-12-05).
		writeLine("\x1b[1m%s\x1b[0m", approvalTitle(o.req))
	}
	if strings.TrimSpace(o.req.AgentID) != "" {
		// The worker's kind names who is blocked, the way the web card names
		// it; a roster id is the engine's label for the worker, not a name
		// the reader gave it.
		if subtype := strings.TrimSpace(o.req.SubagentType); subtype != "" {
			writeLine("Requested by the %s subagent", subtype)
		} else {
			writeLine("Requested by a subagent")
		}
	}
	// Where an approved command runs — on the host, or back inside the
	// sandbox with one more allowance — read once for the title and for the
	// command's own lines.
	sandboxAsk, _ := approvalSandboxAskOf(o.req)

	if isApprovalEnterPlanMode(o.req) {
		if reason := approvalEnterPlanReason(o.req); reason != "" {
			writeLine("Reason: %s", reason)
		}
	} else if isApprovalExitPlanMode(o.req) {
		planContent := approvalPlanContent(o)
		if planContent != "" {
			writeLine("")
			writeLine("Here is the plan:")
			writeLine("%s", approvalSeparatorLine(width))
			bodyWidth := width - 4
			if bodyWidth < 20 {
				bodyWidth = 20
			}
			md := renderAssistantMarkdownWithWidth(planContent, bodyWidth, DiffThemeUnknown)
			if md == "" {
				md = planContent
			}
			for _, l := range strings.Split(md, "\n") {
				writeLine("%s", l)
			}
			writeLine("%s", approvalSeparatorLine(width))
		}
		for _, review := range o.req.PlanReviews {
			writeLine("")
			writeLine("\x1b[1mReview by %s\x1b[0m", planReviewModelDisplay(review.Provider, review.Model, review.CatalogProvider))
			writeLine("%s", approvalSeparatorLine(width))
			bodyWidth := width - 4
			if bodyWidth < 20 {
				bodyWidth = 20
			}
			md := renderAssistantMarkdownWithWidth(strings.TrimSpace(review.Text), bodyWidth, DiffThemeUnknown)
			if md == "" {
				md = strings.TrimSpace(review.Text)
			}
			for _, l := range strings.Split(md, "\n") {
				writeLine("%s", l)
			}
			writeLine("%s", approvalSeparatorLine(width))
		}
		// A review this approval collected is shown in full above; when it
		// collected none, the conclusion of the review it is answering — the
		// one the planner already absorbed — is the whole of what the user
		// needs to decide.
		if v := o.req.LatestReviewVerdict; v != nil {
			writeLine("")
			writeLine("\x1b[1mReview by %s\x1b[0m", planReviewModelDisplay(v.Provider, v.Model, v.CatalogProvider))
			bodyWidth := width - 4
			if bodyWidth < 20 {
				bodyWidth = 20
			}
			md := renderAssistantMarkdownWithWidth(strings.TrimSpace(v.Line), bodyWidth, DiffThemeUnknown)
			if md == "" {
				md = strings.TrimSpace(v.Line)
			}
			for _, l := range strings.Split(md, "\n") {
				writeLine("%s", l)
			}
		}
		// A reviewer picker asks its question in the verdict line's place
		// instead of below it: the panel asks one thing at a time, and the
		// proceed question cannot be answered while the model list holds
		// the keys. The row is recorded here because the first paint
		// anchors the picker on its question.
		switch {
		case o.planEffortPicking:
			// The second screen names the model the levels belong to, so the
			// row it is about is on screen rather than remembered.
			o.planReviewTopRow = lineCount
			writeLine("Which reasoning effort should %s use? (Esc to go back)",
				planReviewModelDisplay(o.planEffortModel.Provider, o.planEffortModel.Model, o.planEffortModel.CatalogProvider))
		case o.planReviewPicking && o.planPickerPurpose == pickHandOff:
			o.planReviewTopRow = lineCount
			writeLine("Which model should carry out this plan? (Esc to go back)")
		case o.planReviewPicking:
			o.planReviewTopRow = lineCount
			writeLine("Which model should review this plan? (Esc to go back)")
		case planContent != "" || len(o.req.PlanReviews) > 0 || o.req.LatestReviewVerdict != nil:
			writeLine("Would you like to proceed?")
		}
	} else if isApprovalWebSearch(o.req) {
		writeLine("Forebrain Harness wants to search the public web.")
		if query := approvalWebSearchQuery(o.req); query != "" {
			writeLine("Query: %s", query)
		} else {
			writeLine("Query details are unavailable.")
		}
		if limit := approvalWebSearchLimit(o.req); limit > 0 {
			writeLine("Maximum results: %d", limit)
		}
	} else if isApprovalWebFetch(o.req) {
		writeLine("Would you like me to fetch this page from the public web?")
		writeLine("  %s", approvalWebFetchURL(o.req))
	} else if isApprovalBrowserAct(o.req) {
		// The question the title asks is about one action on one site: those
		// are the facts the reader answers with, not the gate payload's own
		// rule and summary keys (plan 555).
		action, site := approvalBrowserActFacts(o.req)
		if action != "" {
			writeLine("Action: %s", action)
		}
		if site != "" {
			writeLine("Site: %s", site)
		}
	} else if isApprovalRetrieveOutput(o.req) {
		for _, detail := range retrieveOutputApprovalDetails(o.req) {
			writeLine("%s", detail)
		}
	} else if isApprovalMemoryNote(o.req) {
		writeLine("Action: Save durable memory note")
		filename, note, ok := approvalMemoryNoteInput(o.req)
		if !ok {
			writeLine("Memory note details are unavailable.")
		} else {
			writeLine("Filename: %s", filename)
			writeLine("")
			writeLine("Note preview:")
			writeLine("%s", approvalSeparatorLine(width))
			bodyWidth := width - 4
			if bodyWidth < 20 {
				bodyWidth = 20
			}
			theme := DiffThemeUnknown
			if o.rs != nil && o.rs.renderer != nil {
				theme = o.rs.renderer.DiffTheme()
			}
			md := renderAssistantMarkdownWithWidth(note, bodyWidth, theme)
			if md == "" {
				md = note
			}
			for _, line := range strings.Split(md, "\n") {
				writeLine("%s", line)
			}
			writeLine("%s", approvalSeparatorLine(width))
		}
	} else if isApprovalMemoryQuery(o.req) {
		for _, detail := range memoryQueryApprovalDetails(o.req) {
			writeLine("%s", detail)
		}
	} else if isSkillPublishApproval(o.req) {
		// The question is about the skill's next version and the note the user
		// is accepting: the tool's name and its JSON say neither.
		name, note, ok := approvalSkillPublishInput(o.req)
		if !ok {
			writeLine("Publish details are unavailable.")
		} else {
			writeLine("Publish %s as its next version", name)
			if note != "" {
				writeLine("Note: %s", note)
			}
		}
	} else if o.req.RequestedPermissions != nil {
		// What a yes grants, one line each. A request may carry the network
		// alone — a profile with no file-system part keeps that part nil — so
		// each part is read only when the request has one.
		permissions := o.req.RequestedPermissions.Permissions
		if fs := permissions.FileSystem; fs != nil {
			for _, entry := range fs.Entries {
				writeLine("%s: %s", approvalPermissionAccess(entry.Access), entry.Path.Path)
			}
		}
		if permissions.Network.AllowsNetwork() {
			writeLine("Network: yes")
		}
	} else if approvalHasFileDiff(o.req) {
		fp, diffText := approvalFileDiff(o.req)
		if fp != "" {
			writeLine("Path: %s", fp)
		}
		if reason := approvalJustification(o.req); reason != "" {
			writeLine("Reason: %s", reason)
		}
		if diffText != "" {
			theme := DiffThemeUnknown
			if o.rs != nil && o.rs.renderer != nil {
				theme = o.rs.renderer.DiffTheme()
			}
			for _, l := range o.diffBodyLines(diffText, fp, width, theme) {
				lines = append(lines, l)
				lineCount++
			}
		}
	} else if approvalIsBash(o.req) || sandboxAsk != sandboxNotInvolved {
		if cmd := approvalShellCommand(o.req); cmd != "" {
			writeLine("Command: %s", cmd)
		}
		// A command that was refused carries the concrete reason it was
		// blocked: the title has already asked the question, so the reason is
		// given without the engine's wrapping sentence.
		if denial := approvalSandboxDenial(o.req); denial != "" {
			writeLine("This command was blocked: %s", denial)
		} else if reason := strings.TrimSpace(o.req.Reason); reason != "" {
			writeLine("Reason: %s", reason)
		}
		if desc := strings.TrimSpace(o.req.Description); desc != "" {
			writeLine("Description: %s", desc)
		}
		// A read-only worker's command: a yes widens this one call to write in
		// the workspace. The same fact the web card states, in plain words —
		// the reader is told what a yes grants, not the engine's profile names.
		if o.req.ProfileElevation {
			writeLine("A yes lets this one command write files in the workspace.")
		}
	} else {
		for _, line := range approvalArgLines(o.req) {
			writeLine("%s", line)
		}
		if reason := approvalJustification(o.req); reason != "" {
			writeLine("Reason: %s", reason)
		}
	}
	if !approvalIsBash(o.req) && !isApprovalEnterPlanMode(o.req) && !isApprovalExitPlanMode(o.req) {
		if o.req.Description != "" {
			writeLine("Description: %s", o.req.Description)
		}
	}
	writeLine("")

	switch {
	case o.feedback != feedbackClosed:
		if o.feedback == feedbackPlanDeny {
			if len(o.req.PlanReviews) > 0 {
				writeLine("\x1b[2mThe review above is sent to Forebrain Harness with your feedback.\x1b[0m")
			}
			// The newline shortcut lives in the footer with the other key
			// hints: spelled out here too, this title runs past 80 columns
			// and wraps. Esc is the refusal without words: it stops the turn
			// (plan 129).
			writeLine("Feedback for Forebrain Harness (Enter to send, Esc to refuse without words):")
		} else {
			writeLine("No (Enter to refuse; write first to tell Forebrain Harness what to do differently):")
		}
		o.feedbackFirstRow = lineCount
		o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, width)
		if len(o.feedbackBuf) == 0 && o.feedback == feedbackRefusal {
			// The empty No field states its own invitation, dimmed; the first
			// keystroke replaces it. The layout still describes the empty
			// field, so the caret sits where the text will start.
			lines = append(lines, approvalFeedbackPrompt+"\x1b[2m"+approvalRefusalPlaceholder+"\x1b[0m")
			lineCount++
		} else {
			for _, line := range o.feedbackLayout.lines {
				lines = append(lines, line)
				lineCount++
			}
		}
		cursorLine = o.feedbackFirstRow + o.feedbackLayout.cursorRow
	case o.planEffortPicking:
		// The second screen is one column: the wire value alone — the id the
		// request carries, lower-cased (owner 2026-12-02), with nothing marking
		// which level the model row is configured with (owner 2026-12-03).
		// The blank line the question needs under it is the one every panel's
		// body gets (above), so adding another here would draw two.
		for i, effort := range o.planEffortOptions {
			lead := panelIndent
			if i == o.planEffortCursor {
				lead = panelCursor
				o.focusStart = lineCount
				if i == 0 {
					o.focusStart = o.planReviewTopRow
				}
			}
			row := lead + turn.EffortEnglishLabel(effort)
			writeLine("%s", row)
			if i == o.planEffortCursor {
				o.focusEnd = lineCount
				focusToEnd = i == len(o.planEffortOptions)-1
			}
		}
	case o.planReviewPicking:
		models := o.planReviewVisible()
		// The reviewer list carries the same filter bar every picker in this
		// terminal does, in the same shape: air above it, a padded row, the
		// text's row, a padded row, then air before the list it narrows. The
		// air above it is the blank every panel body opens with (above), so
		// the bar does not add a second one.
		if o.planReviewShowsFilter() {
			field := o.planReviewFilter.pickerField(o.planReviewInFilter)
			lines = append(lines, field.padRow(width))
			lineCount++
			if o.planReviewInFilter {
				// Only the field's own keyboard shows the hardware caret; on
				// the rows the list's > is the indicator, and the bar is
				// dimmed. Handing the painter the row only while it is focused
				// is also what keeps the bar on screen as the user types —
				// the paint follows the caret row.
				cursorLine = lineCount
			}
			lines = append(lines, field.row(width))
			lineCount++
			lines = append(lines, field.padRow(width))
			lineCount++
			writeLine("")
		}
		if len(models) == 0 {
			writeLine("%sNo matches", panelIndent)
		}
		list := newPlanReviewList(models, width)
		for i, model := range models {
			lead := panelIndent
			if i == o.planReviewCursor {
				// The list keeps its > only while the keyboard is on it: a
				// picker shows its cursor or its >, never both.
				if !o.planReviewInFilter {
					lead = panelCursor
				}
				o.focusStart = lineCount
				if i == 0 {
					o.focusStart = o.planReviewTopRow
				}
			}
			for _, row := range list.rows(lead, i, model, width) {
				writeLine("%s", row)
			}
			if i == o.planReviewCursor {
				o.focusEnd = lineCount
				focusToEnd = i == len(models)-1
			}
		}
	default:
		for i, opt := range o.options {
			marker := "  "
			label := opt.label
			if i == o.cursor {
				marker = "\x1b[1m> \x1b[0m"
				o.focusStart = lineCount
				if opt.feedbackInput {
					// The No row is an input field: selected, it shows the
					// invitation its editor opens with (plan 129).
					label += " \x1b[2m" + approvalRefusalPlaceholder + "\x1b[0m"
				}
			}
			writeLine("%s%d. %s", marker, i+1, label)
			if i == o.cursor {
				o.focusEnd = lineCount
			}
		}
	}

	if o.showExplain {
		writeLine("")
		writeLine("\x1b[2m--- Explain ---\x1b[0m")
		if isApprovalWebSearch(o.req) {
			if query := approvalWebSearchQuery(o.req); query != "" {
				writeLine("Search query: %s", query)
			}
			if limit := approvalWebSearchLimit(o.req); limit > 0 {
				writeLine("Maximum results: %d", limit)
			}
			writeLine("Access: Public web")
		} else if isApprovalWebFetch(o.req) {
			writeLine("  %s", approvalWebFetchURL(o.req))
			routed, private := approvalWebFetchRoute(o.req)
			if routed != "" {
				// A server-side fetch is a different promise from a local one:
				// nothing here sees the hops the provider takes, and the
				// provider cannot reach this machine's private space at all.
				writeLine("Fetched by: %s (server-side; redirects and private addresses are not controlled locally)", routed)
			} else {
				writeLine("Access: Public web")
				writeLine("Redirects: only to the same host; another host stops the fetch and asks again")
			}
			if private {
				writeLine("Fails: authenticated URLs (private addresses are allowed by agents.defaults.web_fetch.allow_private_ip)")
			} else {
				writeLine("Fails: authenticated and private URLs")
			}
		} else if isApprovalBrowserAct(o.req) {
			action, site := approvalBrowserActFacts(o.req)
			if action != "" {
				writeLine("Action: %s", action)
			}
			if site != "" {
				writeLine("Site: %s", site)
			}
		} else if isApprovalRetrieveOutput(o.req) {
			for _, detail := range retrieveOutputApprovalDetails(o.req) {
				writeLine("%s", detail)
			}
			writeLine("Access: Forebrain Harness's saved tool-output cache")
		} else if isApprovalMemoryNote(o.req) {
			filename, _, ok := approvalMemoryNoteInput(o.req)
			if ok {
				writeLine("Action: Save durable memory note")
				writeLine("Filename: %s", filename)
			} else {
				writeLine("Memory note details are unavailable.")
			}
		} else if isApprovalMemoryQuery(o.req) {
			for _, detail := range memoryQueryApprovalDetails(o.req) {
				writeLine("%s", detail)
			}
			writeLine("Access: Your local memory store")
		} else if isSkillPublishApproval(o.req) {
			// The same two lines the panel states, then the one fact the
			// reader has to know before answering: the release lands next
			// session, not this one.
			name, note, ok := approvalSkillPublishInput(o.req)
			if !ok {
				writeLine("Publish details are unavailable.")
			} else {
				writeLine("Publish %s as its next version", name)
				if note != "" {
					writeLine("Note: %s", note)
				}
				writeLine("It takes effect in the next session: this conversation keeps loading the copy it started with.")
			}
		} else {
			for _, line := range approvalInputLines(o.req.ToolInputJSON) {
				writeLine("%s", line)
			}
		}
		if o.req.Description != "" {
			writeLine("Description: %s", o.req.Description)
		}
	}

	if o.showHelp {
		writeLine("")
		writeLine("\x1b[2m--- Keymap ---\x1b[0m")
		writeLine("  ↑/↓ / j/k  move selection")
		writeLine("  1..%d       jump to option", len(o.options))
		yesLabel := "Yes, proceed"
		if len(o.options) > 0 {
			yesLabel = o.options[0].label
		}
		noLabel := "No, continue without running it"
		if denyIdx := denyChoiceIndex(o.options); denyIdx >= 0 && denyIdx < len(o.options) {
			noLabel = o.options[denyIdx].label
		}
		writeLine("  y / Y      %s (option 1)", yesLabel)
		writeLine("  n / N      %s (option %d)", noLabel, denyChoiceIndex(o.options)+1)
		if idx := planReviewChoiceIndex(o.options); idx >= 0 {
			writeLine("  m / M      %s (option %d)", o.options[idx].label, idx+1)
		}
		writeLine("  Enter      commit selection")
		writeLine("  PgUp/PgDn  scroll overlay content")
		writeLine("  Home/End   jump to top/bottom of content")
		writeLine("  ctrl+e     toggle Explain pane")
		writeLine("  ?          toggle this Keymap pane")
		if o.dismissDecision().Denied {
			writeLine("  Esc        %s", noLabel)
			writeLine("  ctrl+c     cancel")
		} else {
			writeLine("  Esc/ctrl+c cancel")
		}
	}

	writeLine("")
	switch {
	case o.feedback != feedbackClosed:
		writeLine("\x1b[2mesc to refuse without words ctrl+j/alt+enter for newline enter to submit\x1b[0m")
	case o.planEffortPicking:
		writeLine("\x1b[2mesc to go back enter to confirm\x1b[0m")
	case o.planReviewPicking && o.planPickerPurpose == pickHandOff:
		writeLine("\x1b[2mesc to go back enter to hand off\x1b[0m")
	case o.planReviewPicking:
		writeLine("\x1b[2mesc to go back enter to request the review\x1b[0m")
	default:
		dismiss := "esc to cancel"
		if o.dismissDecision().Denied {
			dismiss = "esc to decline"
		}
		writeLine("\x1b[2m%s ctrl+e to explain ? for keys\x1b[0m", dismiss)
	}
	if focusToEnd {
		o.focusEnd = lineCount
	}

	return lines, cursorLine
}

// renderViewport paints the overlay as a viewport composer block. The painter
// prepends the separator rule and positions the block at the bottom. During
// option selection the hardware cursor is hidden (the "> " arrow is the
// indicator); during feedback editing it is positioned at the edit point.
func (o *approvalOverlay) renderViewport() {
	width, _ := o.termSize()
	lines, cursorLine := o.buildApprovalContent(width)
	cursorCol := 0
	if cursorLine >= 0 && o.feedback != feedbackClosed {
		cursorCol = o.feedbackLayout.cursorCol
	}
	if cursorLine >= 0 && o.planReviewPicking && o.planReviewInFilter {
		cursorCol = o.planReviewFilter.pickerField(o.planReviewInFilter).caretCol()
	}
	if o.rs != nil && o.rs.inViewportOverlay() {
		switch {
		case !o.keepOptionsInView:
			// The user scrolled away on purpose. The paint keeps a visible
			// caret on screen by scrolling back to it, which would undo that
			// scroll on the spot, so the caret is reported hidden until the
			// next key re-anchors the overlay on it.
			o.rs.setOverlayComposer(lines, -1, 0)
		case o.planReviewPicking && !o.planReviewShown:
			// The reviewer list can be taller than the overlay. Pinned to the
			// end like the verdict rows, it would open with its question and
			// first models — the selection among them — above the overlay.
			o.planReviewShown = true
			o.rs.setOverlayComposerAt(lines, cursorLine, cursorCol, o.planReviewTopRow, o.focusStart, o.focusEnd)
		case o.planReviewPicking:
			// Moving through the list scrolls only as far as the selection
			// needs: re-pinning the end on each key carried the rows above the
			// selection, and then the selection itself, off the top.
			o.rs.setOverlayComposerAt(lines, cursorLine, cursorCol, overlayKeepScroll, o.focusStart, o.focusEnd)
		default:
			o.rs.setOverlayComposerAt(lines, cursorLine, cursorCol, overlayScrollToEdge, o.focusStart, o.focusEnd)
		}
		return
	}
	// Non-viewport fallback: write lines directly.
	for _, line := range lines {
		_, _ = fmt.Fprintln(o.out, line)
	}
}

func (o *approvalOverlay) handleKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	if o.feedback != feedbackClosed {
		return o.handleFeedbackKey(key)
	}
	// The second screen sits on top of the model list: it takes the keys first.
	if o.planEffortPicking {
		return o.handlePlanEffortKey(key)
	}
	if o.planReviewPicking {
		return o.handlePlanReviewKey(key)
	}
	// Every key re-anchors the overlay on its option rows except the scroll
	// keys below, which exist precisely to move away from them.
	o.keepOptionsInView = true
	switch key.kind {
	case rawKeyUp:
		if o.cursor > 0 {
			o.cursor--
		}
	case rawKeyDown:
		if o.cursor < len(o.options)-1 {
			o.cursor++
		}
	case rawKeyPageUp:
		o.scrollOverlay(-10)
	case rawKeyPageDown:
		o.scrollOverlay(10)
	case rawKeyHome:
		o.scrollOverlay(-overlayScrollToEdge)
	case rawKeyEnd:
		o.scrollOverlay(overlayScrollToEdge)
	case rawKeyEnter:
		// If the selected option is a "keep planning" deny, enter feedback
		// text input mode instead of immediately denying.
		if o.cursor < len(o.options) && o.options[o.cursor].isPlanDeny {
			o.enterFeedbackMode(feedbackPlanDeny)
			return turn.ToolApprovalDecision{}, false
		}
		// The No row is an input field (plan 129): Enter opens its feedback
		// editor rather than deciding, so an empty Enter that follows is the
		// refusal without words.
		if o.cursor < len(o.options) && o.options[o.cursor].feedbackInput {
			o.enterFeedbackMode(feedbackRefusal)
			return turn.ToolApprovalDecision{}, false
		}
		// The review row is not a verdict: it opens the reviewer picker and
		// leaves the approval on screen.
		if o.cursor < len(o.options) && o.options[o.cursor].isPlanReview {
			o.enterPlanReviewMode()
			return turn.ToolApprovalDecision{}, false
		}
		// The hand-off row opens the same picker for the executor: the model
		// it returns is the approval's answer, so nothing is decided here.
		if o.cursor < len(o.options) && o.options[o.cursor].isHandOff {
			o.enterHandOffMode()
			return turn.ToolApprovalDecision{}, false
		}
		// The again row continues the previous reviewer's conversation: the
		// engine re-reads which review that is, so no picker opens here.
		if o.cursor < len(o.options) && o.options[o.cursor].isReviewAgain {
			return turn.ToolApprovalDecision{RequestPlanReviewAgain: true}, true
		}
		return o.commit(), true
	case rawKeyCtrlE:
		o.showExplain = !o.showExplain
	case rawKeyEscape:
		return o.dismissDecision(), true
	case rawKeyCtrlC:
		// ctrl+c is the terminal's interrupt, not an answer to the question on
		// screen, so it keeps tearing the run down whatever the request offers.
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyRune:
		switch key.r {
		case '?':
			o.showHelp = !o.showHelp
		case 'y', 'Y':
			o.cursor = 0
			return o.commit(), true
		case 'n', 'N':
			// The No row opens its editor when there is one; a request whose
			// only refusal is a decline keeps the one-key deny it always had.
			if idx := feedbackInputChoiceIndex(o.options); idx >= 0 {
				o.cursor = idx
				o.enterFeedbackMode(feedbackRefusal)
				return turn.ToolApprovalDecision{}, false
			}
			o.cursor = denyChoiceIndex(o.options)
			return o.commit(), true
		case 'r', 'R':
			if o.req.RequestedPermissions != nil && len(o.options) > 1 {
				o.cursor = 1
				return o.commit(), true
			}
		case 'm', 'M':
			if idx := planReviewChoiceIndex(o.options); idx >= 0 {
				o.cursor = idx
				o.enterPlanReviewMode()
			}
		case 'j':
			if o.cursor < len(o.options)-1 {
				o.cursor++
			}
		case 'k':
			if o.cursor > 0 {
				o.cursor--
			}
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			idx := int(key.r - '1')
			if idx < len(o.options) {
				o.cursor = idx
			}
		}
	}
	return turn.ToolApprovalDecision{}, false
}

// dismissDecision is what Esc resolves to. Dismissing the prompt is a refusal,
// and which refusal it is belongs to the request rather than to the key: one
// that offers a cancel is torn down, while one whose only refusal is a decline
// — a memory note, a permission request — is declined, which hands the model a
// refusal result and leaves the run alive. Synthesizing a cancel the request
// never offered ended turns over something the user had merely said no to.
func (o *approvalOverlay) dismissDecision() turn.ToolApprovalDecision {
	declines := false
	for _, option := range o.req.AvailableDecisions {
		switch option.Decision {
		case safety.DecisionCancel:
			return turn.ToolApprovalDecision{Cancelled: true}
		case safety.DecisionDecline:
			declines = true
		}
	}
	if declines {
		return turn.ToolApprovalDecision{Denied: true}
	}
	return turn.ToolApprovalDecision{Cancelled: true}
}

// feedbackInputChoiceIndex finds the No row — the one whose answer is typed
// rather than chosen — when the request offers one.
func feedbackInputChoiceIndex(options []overlayChoice) int {
	for i, option := range options {
		if option.feedbackInput {
			return i
		}
	}
	return -1
}

func denyChoiceIndex(options []overlayChoice) int {
	for i, option := range options {
		if option.denyOnce {
			return i
		}
	}
	if len(options) == 0 {
		return 0
	}
	return len(options) - 1
}

func (o *approvalOverlay) insertEditText(text string) {
	insert := []rune(text)
	if len(insert) == 0 {
		return
	}
	o.cutFeedbackSelection()
	o.feedbackBuf, o.feedbackCursor = insertRunesAtCursor(o.feedbackBuf, o.feedbackCursor, insert)
}

// cutFeedbackSelection deletes the part of the feedback the mouse selection
// covers, reporting whether it deleted anything. The field wraps like the
// composer, so its layout's own row table (feedbackLayout.rows) resolves both
// anchors, exactly as placeFeedbackCaret resolves a click.
func (o *approvalOverlay) cutFeedbackSelection() bool {
	if o.rs == nil || !o.rs.inViewportOverlay() {
		return false
	}
	startLine, startCol, endLine, endCol, ok := o.rs.renderer.OverlaySelection()
	if !ok {
		return false
	}
	start, end, ok := o.feedbackRange(startLine, startCol, endLine, endCol)
	if !ok {
		return false
	}
	o.feedbackBuf = deleteRuneRange(o.feedbackBuf, start, end)
	o.feedbackCursor = start
	o.rs.clearViewportSelection() // taken, not kept (see fieldSelection)
	return true
}

// feedbackRange is the part of the open feedback an overlay selection covers;
// ok is false when the feedback is closed or the selection covers none of it.
func (o *approvalOverlay) feedbackRange(startLine, startCol, endLine, endCol int) (start, end int, ok bool) {
	if o.feedback == feedbackClosed {
		return 0, 0, false
	}
	area := composerTextArea{runes: o.feedbackBuf, firstLine: o.feedbackFirstRow, rows: o.feedbackLayout.rows}
	return area.selectionRunes(startLine, startCol, endLine, endCol)
}

// feedbackTakes is the overlay's field probe (withFieldProbe): whether an edit
// would take part of a selection over these cells.
func (o *approvalOverlay) feedbackTakes(startLine, startCol, endLine, endCol int) bool {
	_, _, ok := o.feedbackRange(startLine, startCol, endLine, endCol)
	return ok
}

// approvalFeedbackPrompt precedes the feedback text on its first row;
// approvalFeedbackIndent is the equally wide blank that continuation rows carry
// instead, so a wrapped row is never mistaken for a second input prompt.
const (
	approvalFeedbackPrompt = "> "
	approvalFeedbackIndent = "  "
)

// layoutApprovalFeedback lays the feedback text out at the terminal width the
// overlay is painted at. It wraps once, through the same span wrapper the
// composer uses, and derives the painted rows, their rune ranges and the caret
// position from that single wrap: nothing downstream re-runs the line breaking,
// which is what keeps the text, the caret, Up/Down and a click on the field
// from drifting apart on hard newlines, soft wraps and wide runes.
func layoutApprovalFeedback(text string, cursor, width int) approvalFeedbackLayout {
	prefixWidth := displayLineWidth(approvalFeedbackPrompt)
	contentWidth := width - viewportRightPadding - prefixWidth
	if contentWidth < 1 {
		contentWidth = 1
	}
	spans := wrapCardContentSpans(text, contentWidth)
	rows := composerTextRowsFromSpans(text, spans)
	lines := make([]string, len(spans))
	for i, span := range spans {
		prefix := approvalFeedbackIndent
		if i == 0 {
			prefix = approvalFeedbackPrompt
		}
		rows[i].prefixWidth = displayLineWidth(prefix)
		lines[i] = prefix + span.content
	}
	cursor = composerCursorClampRunes([]rune(text), cursor)
	cursorRow, contentCol := composerCursorVisualPos(text, cursor, spans)
	return approvalFeedbackLayout{
		lines:     lines,
		rows:      rows,
		cursorRow: cursorRow,
		cursorCol: rows[cursorRow].prefixWidth + contentCol,
	}
}

// moveFeedbackCursorVertically moves the caret one visual row up or down within
// the layout that is currently on screen, keeping its display column. A row
// that ends before that column takes the caret to its end, and a move off
// either end of the field is a no-op.
func (o *approvalOverlay) moveFeedbackCursorVertically(delta int) {
	row := o.feedbackLayout.cursorRow
	target := row + delta
	if target < 0 || target >= len(o.feedbackLayout.rows) {
		return
	}
	contentCol := o.feedbackLayout.cursorCol - o.feedbackLayout.rows[row].prefixWidth
	targetRow := o.feedbackLayout.rows[target]
	targetRunes := o.feedbackBuf[targetRow.startRune:targetRow.endRune]
	o.feedbackCursor = targetRow.startRune + runeIndexAtVisualCol(targetRunes, contentCol)
}

// moveFeedbackCursorToLineEdge moves the caret to the start or the end of the
// hard line it sits on. A soft wrap is not a line boundary here: Up and Down
// already walk the visual rows, and a row that was broken mid-word shares its
// last position with the next row's first, so a visual-row End would leave the
// caret rendered a row below the key the user pressed. A hard line's edges are
// always positions the field can show, which is why Home and End work on the
// text as it was typed, the way a terminal line editor does.
func (o *approvalOverlay) moveFeedbackCursorToLineEdge(toEnd bool) {
	start := lineStart(o.feedbackBuf, o.feedbackCursor)
	if !toEnd {
		o.feedbackCursor = start
		return
	}
	o.feedbackCursor = visualLineEnd(o.feedbackBuf, start, 0)
}

// placeFeedbackCaret moves the feedback caret to the cell the user clicked.
// line and col are overlay-relative, as the renderer resolved them; the same
// row table that rendered the field maps the click back into feedbackBuf.
func (o *approvalOverlay) placeFeedbackCaret(line, col int) {
	if o.feedback == feedbackClosed {
		return
	}
	row := line - o.feedbackFirstRow
	if row < 0 || row >= len(o.feedbackLayout.rows) {
		return
	}
	feedbackRow := o.feedbackLayout.rows[row]
	idx := caretIndexForClick(
		o.feedbackBuf[feedbackRow.startRune:feedbackRow.endRune],
		feedbackRow.prefixWidth,
		col,
	)
	o.feedbackCursor = feedbackRow.startRune + idx
	o.renderViewport()
}

// overlayScrollToEdge is a row count larger than any overlay is tall: as a
// scroll delta it is how the jump-to-top and jump-to-bottom keys ask for the end
// of the content, and as the row an overlay starts at it pins the end.
const overlayScrollToEdge = 100000

// scrollOverlay moves the overlay body by delta rows. A scroll that actually
// moved releases the view from the row the overlay otherwise keeps anchored —
// the option list, or the feedback caret — so the next paint does not pull the
// content straight back to it; a scroll with nowhere to go leaves that anchor
// alone, because nothing moved for the user to lose.
func (o *approvalOverlay) scrollOverlay(delta int) {
	if o.rs == nil || o.rs.renderer == nil || !o.rs.inViewportOverlay() {
		return
	}
	if o.rs.renderer.ViewportScrollOverlay(delta) {
		o.keepOptionsInView = false
	}
}

// enterFeedbackMode opens the feedback editor for one flow: the No row of an
// ordinary approval, or exit-plan's keep-planning row.
func (o *approvalOverlay) enterFeedbackMode(kind feedbackKind) {
	o.feedback = kind
	o.clearFeedback()
}

// handleFeedbackKey drives the feedback editor both flows share — the input,
// caret, paste and newline handling are one field. What a key means when the
// field is empty is the flow's own: the No row refuses without words (a
// subagent's own refusal denies its call and carries on), while keep-planning
// requires words and leaves an empty Enter in the editor (plan 129).
func (o *approvalOverlay) handleFeedbackKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	o.keepOptionsInView = true
	switch key.kind {
	case rawKeyEscape:
		// Esc is the refusal without words, whichever editor is open: the
		// turn stops and waits for the user (plan 129).
		o.feedback = feedbackClosed
		o.clearFeedback()
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyEnter:
		feedback := strings.TrimSpace(string(o.feedbackBuf))
		if o.feedback == feedbackPlanDeny && feedback == "" {
			// Keep planning needs the words: an empty Enter submits nothing.
			return turn.ToolApprovalDecision{}, false
		}
		kind := o.feedback
		o.feedback = feedbackClosed
		o.clearFeedback()
		if feedback != "" {
			return turn.ToolApprovalDecision{Denied: true, DenyReason: feedback}, true
		}
		if kind == feedbackRefusal && strings.TrimSpace(o.req.AgentID) != "" {
			// A subagent's own call refused without words denies that call
			// and the subagent carries on with the try-another-approach text.
			return turn.ToolApprovalDecision{Denied: true}, true
		}
		// The primary agent's refusal without words stops the turn.
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyBackspace:
		if !o.cutFeedbackSelection() && o.feedbackCursor > 0 {
			o.feedbackBuf = append(o.feedbackBuf[:o.feedbackCursor-1], o.feedbackBuf[o.feedbackCursor:]...)
			o.feedbackCursor--
		}
	case rawKeyDelete:
		if !o.cutFeedbackSelection() {
			o.feedbackBuf, o.feedbackCursor, _ = deleteRuneAfterCursor(o.feedbackBuf, o.feedbackCursor)
		}
	case rawKeyLeft:
		if o.feedbackCursor > 0 {
			o.feedbackCursor--
		}
	case rawKeyRight:
		if o.feedbackCursor < len(o.feedbackBuf) {
			o.feedbackCursor++
		}
	case rawKeyUp:
		o.moveFeedbackCursorVertically(-1)
	case rawKeyDown:
		o.moveFeedbackCursorVertically(1)
	case rawKeyHome:
		o.moveFeedbackCursorToLineEdge(false)
	case rawKeyEnd:
		o.moveFeedbackCursorToLineEdge(true)
	case rawKeyPageUp:
		// Home and End are caret keys in this field, so the page keys are what
		// scrolls the plan or diff the feedback is about back into view.
		o.scrollOverlay(-10)
	case rawKeyPageDown:
		o.scrollOverlay(10)
	case rawKeyNewline:
		o.insertEditText("\n")
	case rawKeyPaste:
		o.insertEditText(key.text)
	case rawKeyRune:
		o.insertEditText(string(key.r))
	case rawKeySpace:
		o.insertEditText(" ")
	}
	return turn.ToolApprovalDecision{}, false
}

// enterPlanPickerMode opens the shared model picker for one purpose. The
// cursor starts on the reviewer the install configured — the offer carrying
// Preferred — so a user who set agents.plan_reviewer does not pick it by hand
// at every approval. Without one it starts on a model other than the
// conversation's own: a second opinion is the point of the review row, a
// cheaper or stronger executor of the hand-off row — and the current model is
// still one keypress away for both, which is a legitimate choice (plan 320).
func (o *approvalOverlay) enterPlanPickerMode(purpose planPickerPurpose) {
	o.planReviewPicking = true
	o.planPickerPurpose = purpose
	o.planReviewShown = false
	o.planReviewFilter = filterField{}
	o.planReviewInFilter = false
	o.planReviewFiltered = o.planReviewFiltered[:0]
	o.applyPlanReviewFilter()
	opening := -1
	for i, modelIdx := range o.planReviewFiltered {
		if o.req.PlanReviewModels[modelIdx].Preferred {
			opening = i
			break
		}
	}
	if opening < 0 {
		// No configured reviewer: the first row that is not the one in force,
		// the row this list has always opened on.
		for i, modelIdx := range o.planReviewFiltered {
			if !o.req.PlanReviewModels[modelIdx].Current {
				opening = i
				break
			}
		}
	}
	if opening >= 0 {
		o.planReviewCursor = opening
	}
}

func (o *approvalOverlay) enterPlanReviewMode() {
	o.enterPlanPickerMode(pickReview)
}

func (o *approvalOverlay) enterHandOffMode() {
	o.enterPlanPickerMode(pickHandOff)
}

func (o *approvalOverlay) exitPlanReviewMode() {
	o.planReviewPicking = false
	o.planPickerPurpose = pickReview
	o.planReviewShown = false
	o.planReviewCursor = 0
	o.planReviewFilter = filterField{}
	o.planReviewInFilter = false
	o.planReviewFiltered = o.planReviewFiltered[:0]
	o.exitPlanEffortMode()
}

// enterPlanEffortMode opens the picker's second screen on the row chosen on the
// first one: the levels that row offers, opening on the one it is configured
// with and — for a row that configures none — on the level nearest to medium,
// the one rule every surface shares (turn.PreselectedEffort). There is no bare
// entry standing for "the provider decides" (owner 2026-12-03: 删掉 default/默认
// 这个档位选项). The first screen's list, cursor and filter are left exactly as
// they are, so Esc returns to the row the user picked in the list they picked it
// from.
func (o *approvalOverlay) enterPlanEffortMode(selected turn.PlanReviewModelOption, purpose planPickerPurpose) {
	options := append([]string(nil), selected.Efforts...)
	preselected := turn.PreselectedEffort(selected.DefaultEffort, options, false)
	o.planEffortPicking = true
	o.planEffortModel = selected
	o.planEffortPurpose = purpose
	o.planEffortOptions = options
	// 0 is the loop's starting point, not a fallback branch: PreselectedEffort
	// answers with a level the row sends whenever the row has one, so the loop
	// below always finds it.
	o.planEffortCursor = 0
	for i, effort := range options {
		if effort == preselected {
			o.planEffortCursor = i
			break
		}
	}
}

// exitPlanEffortMode closes the second screen alone, leaving the model list (and
// its filter) as the user left it.
func (o *approvalOverlay) exitPlanEffortMode() {
	o.planEffortPicking = false
	o.planEffortModel = turn.PlanReviewModelOption{}
	o.planEffortPurpose = pickReview
	o.planEffortOptions = nil
	o.planEffortCursor = 0
}

// planPickerDecision is what a finished pick decides: a hand-off approves the
// exit and names the executor (the conversation's own model stays as the tech
// lead), a review asks for the second opinion without deciding anything.
func (o *approvalOverlay) planPickerDecision(selected turn.PlanReviewModelOption, purpose planPickerPurpose, effort string) turn.ToolApprovalDecision {
	if purpose == pickHandOff {
		option := selected
		return turn.ToolApprovalDecision{Approved: true, HandOffModel: &option, Effort: effort}
	}
	option := selected
	return turn.ToolApprovalDecision{RequestPlanReview: &option, Effort: effort}
}

// handlePlanEffortKey drives the second screen. It answers nothing until Enter:
// ↑/↓ move the >, Esc returns to the model list, ctrl+c cancels like every
// other screen, and digit/j/k shortcuts do not apply — a short list of levels
// does not need them and a stray key must not settle a decision (plan 282).
func (o *approvalOverlay) handlePlanEffortKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	o.keepOptionsInView = true
	switch key.kind {
	case rawKeyEscape:
		o.exitPlanEffortMode()
	case rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyUp:
		noFilter := false
		navigatePicker(&noFilter, &o.planEffortCursor, len(o.planEffortOptions), -1, false)
	case rawKeyDown:
		noFilter := false
		navigatePicker(&noFilter, &o.planEffortCursor, len(o.planEffortOptions), 1, false)
	case rawKeyEnter:
		if len(o.planEffortOptions) == 0 {
			return turn.ToolApprovalDecision{}, false
		}
		// The state is read before it is cleared: exitPlanEffortMode resets the
		// model and the purpose, and a zero row would decide nothing.
		effort := o.planEffortOptions[o.planEffortCursor]
		model, purpose := o.planEffortModel, o.planEffortPurpose
		o.exitPlanEffortMode()
		o.exitPlanReviewMode()
		return o.planPickerDecision(model, purpose, effort), true
	}
	return turn.ToolApprovalDecision{}, false
}

// handlePlanReviewKey drives the reviewer picker. Choosing a model returns a
// decision that requests the review without approving or denying, so the
// surface owner re-prompts this overlay once the review is in. A filter narrows
// the list; the cursor indexes the rows it leaves.
func (o *approvalOverlay) handlePlanReviewKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	o.keepOptionsInView = true
	models := o.planReviewVisible()
	filterShown := o.planReviewShowsFilter()
	switch key.kind {
	case rawKeyEscape:
		o.exitPlanReviewMode()
	case rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyUp:
		navigatePicker(&o.planReviewInFilter, &o.planReviewCursor, len(models), -1, filterShown)
	case rawKeyDown:
		navigatePicker(&o.planReviewInFilter, &o.planReviewCursor, len(models), 1, filterShown)
	case rawKeyPageUp:
		o.scrollOverlay(-10)
	case rawKeyPageDown:
		o.scrollOverlay(10)
	case rawKeyBackspace:
		if !filterShown {
			return turn.ToolApprovalDecision{}, false
		}
		// An empty filter the keyboard is not in has nothing to delete: taking
		// the keyboard to edit nothing would trade the list's > for a caret
		// that changes no query (the guard in selectState's rawKeyBackspace /
		// rawKeyDelete cases).
		if !o.planReviewInFilter && o.planReviewFilter.text == "" {
			return turn.ToolApprovalDecision{}, false
		}
		o.planReviewInFilter = true
		if o.planReviewFilter.backspace() {
			o.applyPlanReviewFilter()
		}
	case rawKeyDelete:
		if !filterShown {
			return turn.ToolApprovalDecision{}, false
		}
		if !o.planReviewInFilter && o.planReviewFilter.text == "" {
			return turn.ToolApprovalDecision{}, false
		}
		o.planReviewInFilter = true
		if o.planReviewFilter.deleteForward() {
			o.applyPlanReviewFilter()
		}
	case rawKeyLeft:
		if filterShown && o.planReviewInFilter {
			o.planReviewFilter.move(-1)
		}
	case rawKeyRight:
		if filterShown && o.planReviewInFilter {
			o.planReviewFilter.move(1)
		}
	case rawKeyHome:
		if filterShown && o.planReviewInFilter {
			o.planReviewFilter.moveTo(0)
		}
	case rawKeyEnd:
		if filterShown && o.planReviewInFilter {
			o.planReviewFilter.moveTo(len(o.planReviewFilter.runes()))
		}
	case rawKeyPaste:
		if !filterShown {
			return turn.ToolApprovalDecision{}, false
		}
		o.planReviewInFilter = true
		o.planReviewFilter.insert(strings.ReplaceAll(key.text, "\n", " "))
		o.applyPlanReviewFilter()
	case rawKeySpace:
		if !filterShown {
			return turn.ToolApprovalDecision{}, false
		}
		o.planReviewInFilter = true
		o.planReviewFilter.insert(" ")
		o.applyPlanReviewFilter()
	case rawKeyEnter:
		// A filter that matches nothing is not an answer: the picker stays open
		// on it rather than closing on a model the user never saw.
		if len(models) == 0 {
			return turn.ToolApprovalDecision{}, false
		}
		selected := models[o.planReviewCursor]
		purpose := o.planPickerPurpose
		// A row that offers thinking levels asks which one on a second screen,
		// and the decision waits for it. A row that offers none — or a list
		// built before offers carried levels — decides here, exactly as it
		// always did (plan 310).
		if len(selected.Efforts) != 0 {
			o.enterPlanEffortMode(selected, purpose)
			return turn.ToolApprovalDecision{}, false
		}
		o.exitPlanReviewMode()
		return o.planPickerDecision(selected, purpose, ""), true
	case rawKeyRune:
		// A picker with a filter types into it, the way every other picker
		// does — j/k included — and a short list with no filter keeps its
		// one-key navigation.
		if filterShown {
			o.planReviewInFilter = true
			o.planReviewFilter.insert(string(key.r))
			o.applyPlanReviewFilter()
			return turn.ToolApprovalDecision{}, false
		}
		switch {
		case key.r == 'j':
			if o.planReviewCursor < len(models)-1 {
				o.planReviewCursor++
			}
		case key.r == 'k':
			if o.planReviewCursor > 0 {
				o.planReviewCursor--
			}
		}
	}
	return turn.ToolApprovalDecision{}, false
}

func planReviewChoiceIndex(options []overlayChoice) int {
	for i, option := range options {
		if option.isPlanReview {
			return i
		}
	}
	return -1
}

// planReviewList is the reviewer list laid out once for the width it is drawn
// at: each row's name — the provider/model pair — the name column they all
// share, and the cell the endpoint column starts at. A name too wide for that
// column stacks the whole list (names on one line, endpoints hung under them)
// rather than pushing one row's endpoint out of line with the others. The mark
// the model in force carries is measured out of this layout: it can neither
// widen the name column nor move an endpoint away from the others.
type planReviewList struct {
	names  []string
	colW   int // the name column itself: the names alone
	endsAt int // cells from the lead to the endpoint column, marks included
	stack  bool
}

// newPlanReviewList measures the list: the widest name, capped at
// panelNameColumnMax and narrowed to two fifths of the row past the cursor
// column — the two-column rule every list in this terminal shares
// (panel_columns.go) — and the cell the endpoint column starts at.
func newPlanReviewList(models []turn.PlanReviewModelOption, width int) planReviewList {
	list := planReviewList{names: make([]string, len(models))}
	widest := 0
	for i, model := range models {
		list.names[i] = planReviewModelDisplay(model.Provider, model.Model, model.CatalogProvider)
		widest = maxInt(widest, displayLineWidth(list.names[i]))
	}
	room := (width - displayLineWidth(selectorCursorGlyph+" ")) * 2 / 5
	list.colW = min(min(panelNameColumnMax, widest), maxInt(1, room))
	list.stack = widest > list.colW
	// The ● closes the name cell of the model in force, so a name that fills
	// the column would hand it the whole gap and the endpoint would touch the
	// glyph: the endpoint column starts one cell past that name cell instead,
	// and every row — marked or not — keeps the one column.
	list.endsAt = list.colW + panelColumnGap
	for i, model := range models {
		if model.Current && strings.TrimSpace(model.Endpoint) != "" {
			list.endsAt = maxInt(list.endsAt, displayLineWidth(list.names[i])+planReviewMarkRoom()+1)
		}
	}
	return list
}

// planReviewMarkRoom is the room the model-in-force mark takes: the space
// before the glyph plus the glyph itself. Measured, never assumed — a locale
// may draw the ● two cells wide.
func planReviewMarkRoom() int { return displayLineWidth(" " + selectorCheckedGlyph) }

// rows lays one row out: the cursor, the name, the mark the model in force
// carries, then the endpoint at the list's endpoint column — cut from the base
// of its URL so the api path a narrow column must keep stays whole
// (elideEndpoint). The mark widens the name cell it closes rather than the name
// column, so a marked row's endpoint still starts where every other row's does,
// with one cell between the ● and the URL. A stacked list keeps the mark on the
// name line and hangs the endpoint under it, at the cursor's width.
func (l planReviewList) rows(lead string, i int, model turn.PlanReviewModelOption, width int) []string {
	leadW := displayLineWidth(selectorCursorGlyph + " ")
	name := l.names[i]
	mark, markW := "", 0
	if model.Current {
		mark = " " + panelAccentStyle.Render(selectorCheckedGlyph)
		markW = planReviewMarkRoom()
	}
	endpoint := strings.TrimSpace(model.Endpoint)
	if l.stack {
		lines := []string{lead + name + mark}
		if endpoint != "" {
			// elideEndpoint keeps one segment: the cut endpoint, never wrapped.
			for _, chunk := range elideEndpoint(endpoint, model.EndpointTail, maxInt(1, width-leadW)) {
				lines = append(lines, strings.Repeat(" ", leadW)+chunk)
			}
		}
		return lines
	}
	row := lead + name + mark
	if endpoint != "" {
		pad := maxInt(0, l.endsAt-displayLineWidth(name)-markW)
		row += strings.Repeat(" ", pad) +
			elideEndpoint(endpoint, model.EndpointTail, maxInt(1, width-leadW-l.endsAt))[0]
	}
	return []string{row}
}

func planReviewModelDisplay(provider, model, catalogProvider string) string {
	if label := llm.FormatRowModelDisplay(provider, model, catalogProvider); label != "" {
		return label
	}
	return "the selected model"
}

func (o *approvalOverlay) commit() turn.ToolApprovalDecision {
	choice := o.options[o.cursor]
	if o.req.RequestedPermissions != nil && !choice.denyOnce && !choice.cancel {
		response := *o.req.RequestedPermissions
		response.Scope = safety.GrantScopeTurn
		if choice.dst == safety.DestinationSession {
			response.Scope = safety.GrantScopeSession
		}
		return turn.ToolApprovalDecision{Approved: true, RequestPermissionsResponse: &response}
	}
	if choice.allowOnce {
		return turn.ToolApprovalDecision{Approved: true, ClearContext: choice.clearContext, PlanOnly: choice.planOnly}
	}
	if choice.denyOnce {
		return turn.ToolApprovalDecision{Denied: true}
	}
	if choice.cancel {
		return turn.ToolApprovalDecision{Cancelled: true}
	}
	if len(choice.commandPrefix) > 0 || len(choice.commandRules) > 0 {
		// Build the update through the same engine constructor every other
		// surface goes through, never a TUI-specific rule literal.
		suggestion := safety.BuildToolApprovalSuggestion(approvalToolName(o.req), o.req.ToolInputJSON)
		var amendment safety.ExecPolicyAmendment
		if len(choice.commandPrefix) > 0 {
			amendment = safety.ExecPolicyAmendment(choice.commandPrefix)
		}
		update, err := safety.BuildCommandApprovalUpdate(suggestion, amendment)
		if err != nil {
			_, _ = fmt.Fprintf(o.out, "\r\nApproval rule could not be built: %v\r\nCancelled — no rule persisted.\r\n", err)
			return turn.ToolApprovalDecision{Cancelled: true}
		}
		return turn.ToolApprovalDecision{Approved: true, Update: &update}
	}
	if strings.EqualFold(strings.TrimSpace(approvalToolName(o.req)), "apply_patch") {
		var payload struct {
			ResolvedPaths []string `json:"resolved_paths"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(o.req.ToolInputJSON)), &payload) != nil {
			return turn.ToolApprovalDecision{Cancelled: true}
		}
		rules := make([]safety.PermissionRuleValue, 0, len(payload.ResolvedPaths))
		seen := map[string]struct{}{}
		for _, path := range payload.ResolvedPaths {
			path = strings.TrimSpace(path)
			if path == "" {
				continue
			}
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			rules = append(rules, safety.PermissionRuleValue{ToolName: "apply_patch", RuleContent: path, BypassSandbox: true})
		}
		if len(rules) == 0 {
			return turn.ToolApprovalDecision{Cancelled: true}
		}
		return turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
			Type: safety.UpdateAddRules, Destination: safety.DestinationSession,
			Behavior: safety.BehaviorAllow, Rules: rules,
		}}
	}
	// Build the exact server-proposed rule decision.
	req := o.req
	if choice.ruleContent != "" {
		req.PrefixRuleContent = choice.ruleContent
	}
	dst := choice.dst
	if dst == "" {
		dst = persistentDestination(req)
	}
	decision, err := buildRuleDecisionToDestination(req, dst)
	if err != nil {
		// Surface the failure: silently downgrading to allow-once would let
		// the user think they persisted a rule when they didn't. Cancel and
		// print why so the user can retry without persisting a different rule.
		_, _ = fmt.Fprintf(o.out, "\r\nApproval rule could not be built: %v\r\nCancelled — no rule persisted.\r\n", err)
		return turn.ToolApprovalDecision{Cancelled: true}
	}
	return decision
}

func (o *approvalOverlay) termSize() (width, height int) {
	if o != nil && o.rs != nil {
		return o.rs.termSize()
	}
	w, h, err := termSizeWithFallback()
	if err == nil && w > 0 && h > 0 {
		return w, h
	}
	return 80, 24
}

// approvalSeparatorLine generates a width-aware horizontal separator for the
// approval overlay, matching the style used in plan content blocks.
func approvalSeparatorLine(width int) string {
	if width < 1 {
		width = 80
	}
	return "\x1b[2m" + strings.Repeat("─", width) + "\x1b[0m"
}

// approvalOverlayVisualLines folds one overlay line to width with the same
// word wrap every other surface uses.
func approvalOverlayVisualLines(line string, width int) []string {
	line = strings.TrimRight(line, "\r")
	if width < 1 {
		width = 80
	}
	plainParts := strings.Split(line, "\n")
	out := make([]string, 0, len(plainParts))
	for _, part := range plainParts {
		out = append(out, wrapCardLine(part, width)...)
	}
	return out
}

func approvalToolName(req turn.ToolApprovalRequest) string {
	if s := strings.TrimSpace(req.PermissionToolName); s != "" {
		return s
	}
	return strings.TrimSpace(req.ToolName)
}

// approvalTitle is the line the overlay opens with for every family that has
// no title of its own: the question this approval asks, in the words the
// person answers it with. It is the web card's own question (the
// approvalQuestion table in frontend/src/lib/approvalGates.ts), so the two
// surfaces ask the same thing; the tool's name appears nowhere in it — that
// is the engine's label for the call, not what the reader is approving
// (owner 2026-12-05).
func approvalTitle(req turn.ToolApprovalRequest) string {
	switch {
	case isApprovalExitPlanMode(req):
		return "Carry out the plan?"
	case isApprovalEnterPlanMode(req):
		return "Enter plan mode?"
	case req.RequestedPermissions != nil:
		return "Grant these permissions?"
	}
	if ask, path := approvalSandboxAskOf(req); ask != sandboxNotInvolved {
		return approvalSandboxTitle(ask, path)
	}
	tool := strings.ToLower(strings.TrimSpace(approvalToolName(req)))
	switch safety.CanonicalToolName(tool) {
	case "Bash":
		return "Run this command?"
	case "Write":
		if approvalWriteOverwrites(req) {
			return "Overwrite this file?"
		}
		return "Create this file?"
	case "Edit", "MultiEdit":
		return "Change this file?"
	case "Read":
		return "Read this file?"
	}
	if tool == "apply_patch" {
		return "Apply this patch?"
	}
	if strings.HasPrefix(tool, "mcp__") {
		parts := strings.Split(tool, "__")
		if len(parts) > 2 && parts[1] != "" {
			return "Call " + strings.Join(parts[2:], "__") + " on " + parts[1] + "?"
		}
	}
	payload := approvalInput(req)
	if title, ok := builtinApprovalTitle(tool, payload); ok {
		return title
	}
	// The engine builds its request with the tool's canonical permission name
	// ("BrowserAct", "WebFetch", "Agent"), while the table is keyed by the
	// registered snake name the call carries: retry with that name before
	// settling for the generic question (plan 555).
	if registered := strings.ToLower(strings.TrimSpace(req.ToolName)); registered != tool {
		if title, ok := builtinApprovalTitle(registered, payload); ok {
			return title
		}
	}
	// Not a built-in tool and not an MCP call: nothing is known of it but
	// that it wants a yes. TestEveryBuiltInToolHasAnApprovalTitle keeps
	// every built-in tool out of this branch.
	return "Allow this call?"
}

// approvalInput is the call's own payload as a map, for the title tables that
// read an argument out of it; a payload that is no object reads as empty.
func approvalInput(req turn.ToolApprovalRequest) map[string]any {
	var payload map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &payload) != nil {
		return map[string]any{}
	}
	return payload
}

func approvalArg(payload map[string]any, key string) string {
	text, _ := payload[key].(string)
	return strings.TrimSpace(text)
}

const approvalFallbackTitle = "Allow this call?"

// builtinApprovalTitle is what every built-in tool's call does, by the name
// the engine parks it under. A built-in tool reaches an approval either by
// design or because a rule (or the default ask, pkg/safety/engine.go) makes
// its calls ask, and the title is where the reader learns what they are
// approving. The set is closed — every name here is a tool the source
// registers — so it is written out in full rather than left to a fallback:
// TestEveryBuiltInToolHasAnApprovalTitle reads the registry and fails on a
// tool that has no entry (owner 2026-12-05). The web card and the VS Code
// notification carry the same table in their own words.
var builtinApprovalTitles = map[string]func(payload map[string]any) string{
	"apply_patch":              fixed("Apply this patch?"),
	"browser":                  fixed("Read the browser?"),
	"browser_act":              fixed("Let the agent do this in your browser?"),
	"browser_evaluate":         fixed("Run this JavaScript in the page?"),
	"capture":                  captureApprovalTitle,
	"context_budget":           fixed("Read how full the context is?"),
	"intermediate_tool":        fixed("Take a working note?"),
	"list_usable_models":       fixed("List the configured models?"),
	"lsp":                      fixed("Look up code symbols?"),
	"memories_add_ad_hoc_note": fixed("Keep this in long-term memory?"),
	"memories_list":            fixed("List your memory files?"),
	"memories_read":            fixed("Read this memory file?"),
	"memories_search":          fixed("Search your memories?"),
	// The citation channel never gates (read-only bookkeeping), but a
	// built-in tool is never an unknown tool: its title exists for the one
	// panel that could ever name it.
	"report_memory_citations": fixed("Record which memories this answer used?"),
	"peer_list":               fixed("List the agents in this conversation?"),
	"peer_send":               peerSendApprovalTitle,
	"present_files":           fixed("Deliver these files?"),
	"process":                 processApprovalTitle,
	"read_file":               fixed("Read this file?"),
	"request_permissions":     fixed("Grant these permissions?"),
	"retrieve_output":         fixed("Read this saved output?"),
	"session_todo":            fixed("Update the checklist?"),
	"skill":                   skillApprovalTitle,
	"skill_publish":           fixed("Publish this skill as its next version?"),
	"subagent_close":          fixed("Close that subagent?"),
	"subagent_continue":       fixed("Continue that subagent with this message?"),
	"subagent_fanout":         subagentFanoutApprovalTitle,
	"subagent_list":           fixed("List the subagents?"),
	"subagent_run":            startsSubagent("on this task?"),
	"subagent_send":           startsSubagent("in the background?"),
	"subagent_status":         fixed("Check on that subagent?"),
	"subagent_wait":           fixed("Wait for that subagent?"),
	"web_fetch":               fixed("Fetch this page from the public web?"),
	"web_search":              fixed("Search the public web?"),
	"write_file":              fixed("Write this file?"),
}

func builtinApprovalTitle(tool string, payload map[string]any) (string, bool) {
	title, ok := builtinApprovalTitles[strings.ToLower(strings.TrimSpace(tool))]
	if !ok {
		return "", false
	}
	return title(payload), true
}

func fixed(title string) func(map[string]any) string {
	return func(map[string]any) string { return title }
}

// A background process is one tool with five actions; each is its own
// question, and the reader should not have to read the arguments to tell
// a start from a kill.
func processApprovalTitle(payload map[string]any) string {
	switch strings.ToLower(approvalArg(payload, "action")) {
	case "start":
		return "Start this command in the background?"
	case "kill":
		return "Stop this background process?"
	case "wait":
		return "Wait for this background process to be ready?"
	case "log":
		return "Read this background process's log?"
	case "list":
		return "List the background processes?"
	default:
		return "Manage a background process?"
	}
}

// The whole display, part of it, or a page in a headless browser: screen is
// the one that can take another window's private content, so it is named.
func captureApprovalTitle(payload map[string]any) string {
	switch strings.ToLower(approvalArg(payload, "mode")) {
	case "screen":
		return "Capture the screen?"
	case "region":
		return "Capture part of the screen?"
	case "browser":
		return "Capture this page in a headless browser?"
	default:
		return "Take a screenshot?"
	}
}

// The recipient and the skill name are required arguments of their calls,
// so each title names the one it was given.
func peerSendApprovalTitle(payload map[string]any) string {
	return "Send this message to " + approvalArg(payload, "to") + "?"
}

func skillApprovalTitle(payload map[string]any) string {
	return "Load the skill " + approvalArg(payload, "name") + "?"
}

// A dispatch names the kind of worker it starts when it says which; the
// roster id is never the reader's name for it.
func startsSubagent(what string) func(map[string]any) string {
	return func(payload map[string]any) string {
		if subtype := approvalArg(payload, "subagent_type"); subtype != "" {
			return "Start the " + subtype + " subagent " + what
		}
		return "Start a subagent " + what
	}
}

func subagentFanoutApprovalTitle(payload map[string]any) string {
	tasks, _ := payload["tasks"].([]any)
	if len(tasks) == 0 {
		return "Start subagents on these tasks?"
	}
	return fmt.Sprintf("Start %d subagents on these tasks?", len(tasks))
}

// An overwrite replaces what is there; the engine counted the lines it
// replaces, and a new file has none (0 or no count at all).
func approvalWriteOverwrites(req turn.ToolApprovalRequest) bool {
	var input struct {
		ExistingLines *int `json:"existing_lines"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &input) != nil {
		return false
	}
	return input.ExistingLines != nil && *input.ExistingLines > 0
}

// approvalSandboxAsk names what a shell approval changes about where or how
// far the command runs, read from the markers the engine writes into the
// payload (pkg/tool/shell_tool.go: the shell tool's own approval payload and
// requestSandboxRetryApproval). Each is a different question with a different
// answer — a retry on the host, the model's own request to leave the sandbox,
// or a retry that stays inside it with one more allowance — and the title is
// where the reader learns which one they are approving.
type approvalSandboxAsk int

const (
	sandboxNotInvolved approvalSandboxAsk = iota
	sandboxRetryOnHost
	sandboxModelAskedOutside
	sandboxRetryWritesOnePath
	sandboxRetryReachesNetwork
)

func approvalSandboxAskOf(req turn.ToolApprovalRequest) (approvalSandboxAsk, string) {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if !strings.HasPrefix(raw, "{") {
		return sandboxNotInvolved, ""
	}
	var payload struct {
		SandboxPermissions string `json:"sandbox_permissions"`
		ApprovalReason     string `json:"approval_reason"`
		ScopedRetry        bool   `json:"scoped_sandbox_retry"`
		Additional         *struct {
			FileSystem *struct {
				Entries []struct {
					Access string `json:"access"`
					Path   struct {
						Path string `json:"path"`
					} `json:"path"`
				} `json:"entries"`
			} `json:"file_system"`
		} `json:"additional_permissions"`
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return sandboxNotInvolved, ""
	}
	switch {
	case payload.ScopedRetry && payload.Additional != nil:
		// The engine offers one allowance or the other, never both
		// (requestSandboxRetryApproval): a path it names, else the network.
		if fs := payload.Additional.FileSystem; fs != nil && len(fs.Entries) > 0 {
			for _, entry := range fs.Entries {
				if entry.Access == string(safety.FileSystemAccessWrite) {
					return sandboxRetryWritesOnePath, strings.TrimSpace(entry.Path.Path)
				}
			}
		}
		return sandboxRetryReachesNetwork, ""
	case payload.SandboxPermissions == string(safety.SandboxPermissionsRequireEscalated):
		if payload.ApprovalReason == "sandbox_denied" {
			return sandboxRetryOnHost, ""
		}
		return sandboxModelAskedOutside, ""
	}
	return sandboxNotInvolved, ""
}

func approvalSandboxTitle(ask approvalSandboxAsk, path string) string {
	switch ask {
	case sandboxRetryWritesOnePath:
		return "Let this command write " + path + " and try again?"
	case sandboxRetryReachesNetwork:
		return "Let this command reach the network and try again?"
	case sandboxNotInvolved:
		return "Run this command?"
	default:
		// The command was refused, or the model asked for more reach: either
		// way an approved retry runs with the user's own access, which is the
		// full-access posture the picker names.
		return "Run this command with full access?"
	}
}

// approvalSandboxDenial is the sandbox's own sentence for a refusal, when the
// payload carries one.
func approvalSandboxDenial(req turn.ToolApprovalRequest) string {
	var input struct {
		Denial string `json:"sandbox_denial_reason"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &input) != nil {
		return ""
	}
	return strings.TrimSpace(input.Denial)
}

// approvalPermissionAccess is a permission entry's access as a word on a line.
func approvalPermissionAccess(access safety.FileSystemPermissionAccess) string {
	switch access {
	case safety.FileSystemAccessRead:
		return "Read"
	case safety.FileSystemAccessWrite:
		return "Write"
	case safety.FileSystemAccessDeny:
		return "Deny"
	default:
		return string(access)
	}
}

func approvalIsBash(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "Bash")
}

func isApprovalMemoryNote(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "memories_add_ad_hoc_note")
}

// isSkillPublishApproval reports the gate a publish's own question rides: the
// panel then speaks of the skill and its version, never of the tool.
func isSkillPublishApproval(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "skill_publish")
}

// approvalSkillPublishInput is the skill a publish would release and the note
// the user is accepting — the two facts the question turns on.
func approvalSkillPublishInput(req turn.ToolApprovalRequest) (name, note string, ok bool) {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return "", "", false
	}
	var input struct {
		Name string `json:"name"`
		Note string `json:"note"`
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return "", "", false
	}
	name = strings.TrimSpace(input.Name)
	note = strings.TrimSpace(input.Note)
	return name, note, name != ""
}

func approvalMemoryNoteInput(req turn.ToolApprovalRequest) (filename, note string, ok bool) {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return "", "", false
	}
	var input struct {
		Filename string `json:"filename"`
		Note     string `json:"note"`
	}
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return "", "", false
	}
	filename = strings.TrimSpace(input.Filename)
	note = strings.TrimSpace(input.Note)
	return filename, note, filename != "" && note != ""
}

func isApprovalMemoryQuery(req turn.ToolApprovalRequest) bool {
	return isMemoryQueryTool(approvalToolName(req))
}

// memoryQueryApprovalAction names what a memory query approval authorizes
// ("reading memory MEMORY.md"), so confirmations describe the action instead of
// asking the user to read back the tool's argument JSON. Returns "" for tools
// that are not memory queries.
func memoryQueryApprovalAction(req turn.ToolApprovalRequest) string {
	input := approvalMemoryQueryInput(req)
	path, _ := input["path"].(string)
	path = strings.TrimSpace(path)
	switch strings.ToLower(strings.TrimSpace(approvalToolName(req))) {
	case "memories_read":
		if path != "" {
			return "reading memory " + path
		}
		return "reading this memory file"
	case "memories_search":
		if queries := tool.MemorySearchQueryLabel(input); queries != "" {
			return "searching memories for " + queries
		}
		return "searching your memories"
	case "memories_list":
		if path != "" {
			return "listing memories in " + path
		}
		return "listing your memories"
	default:
		return ""
	}
}

// memoryQueryApprovalDetails describes a memory query as the fields the user
// needs to decide on it, replacing the generic "Tool: … / Input: {json}" panel.
func memoryQueryApprovalDetails(req turn.ToolApprovalRequest) []string {
	input := approvalMemoryQueryInput(req)
	path, _ := input["path"].(string)
	path = strings.TrimSpace(path)
	switch strings.ToLower(strings.TrimSpace(approvalToolName(req))) {
	case "memories_read":
		details := []string{"Action: Read a memory file"}
		if path == "" {
			return append(details, "Memory file details are unavailable.")
		}
		details = append(details, "File: "+path)
		if lo, hi, ok := tool.MemoryReadLineRange(input); ok {
			details = append(details, fmt.Sprintf("Lines: %d-%d", lo, hi))
		}
		return details
	case "memories_search":
		details := []string{"Action: Search memories"}
		if queries := tool.MemorySearchQueryLabel(input); queries != "" {
			details = append(details, "Queries: "+queries)
		} else {
			details = append(details, "Query details are unavailable.")
		}
		if path != "" {
			details = append(details, "Scope: "+path)
		} else {
			details = append(details, "Scope: All memories")
		}
		return details
	case "memories_list":
		if path == "" {
			return []string{"Action: List memories", "Folder: Memory root"}
		}
		return []string{"Action: List memories", "Folder: " + path}
	default:
		return nil
	}
}

// approvalMemoryQueryInput decodes the memory tool arguments. The permission
// fields carry the same JSON for these tools, so they serve as fallbacks when
// the request was rebuilt without ToolInputJSON.
func approvalMemoryQueryInput(req turn.ToolApprovalRequest) map[string]any {
	for _, raw := range []string{req.ToolInputJSON, req.PermissionInput, req.ExactRuleContent} {
		raw = strings.TrimSpace(raw)
		if !strings.HasPrefix(raw, "{") {
			continue
		}
		var input map[string]any
		if json.Unmarshal([]byte(raw), &input) == nil && len(input) > 0 {
			return input
		}
	}
	return nil
}

func isApprovalWebSearch(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "WebSearch")
}

func isApprovalWebFetch(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "WebFetch")
}

// isApprovalBrowserAct reports the page-changing browser tool's approval: the
// question is about one action on one site, and the site is what the remember
// choice covers (plan 547).
func isApprovalBrowserAct(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "BrowserAct")
}

// approvalBrowserActFacts reads the action and the page from the gate's
// payload (pkg/run/browser.go's browserAct payload).
func approvalBrowserActFacts(req turn.ToolApprovalRequest) (action, site string) {
	payload := approvalInput(req)
	return approvalArg(payload, "action"), approvalArg(payload, "url")
}

// approvalWebFetchURL decodes the page a fetch approval is about. The
// arguments always parse: the approval serializes the gate's payload, which
// carries the URL alongside the routing and private-address facts. A decode
// that fails leaves the page empty and no branch dresses that up.
func approvalWebFetchURL(req turn.ToolApprovalRequest) string {
	var input struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &input)
	return strings.TrimSpace(input.URL)
}

// approvalWebFetchRoute reads the two routing facts the fetch gate writes into
// its payload: which provider performs the fetch, and whether private addresses
// were opened for it. A server-side fetch changes what this surface can
// promise — it sees none of the provider's hops, and the provider cannot reach
// this machine's private space — so the overlay states what the payload says
// instead of assuming the direct fetcher.
func approvalWebFetchRoute(req turn.ToolApprovalRequest) (routed string, private bool) {
	var input struct {
		RoutedProvider string `json:"routed_provider"`
		AllowPrivateIP bool   `json:"allow_private_ip"`
	}
	_ = json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &input)
	return strings.TrimSpace(input.RoutedProvider), input.AllowPrivateIP
}

func isApprovalRetrieveOutput(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "retrieve_output")
}

type approvalRetrieveOutputInput struct {
	ID       int64  `json:"id"`
	Query    string `json:"query"`
	Lines    string `json:"lines"`
	Reason   string `json:"reason"`
	Top      int    `json:"top"`
	Category string `json:"category"`
}

func approvalRetrieveOutputInputValue(req turn.ToolApprovalRequest) (approvalRetrieveOutputInput, bool) {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if !strings.HasPrefix(raw, "{") {
		return approvalRetrieveOutputInput{}, false
	}
	var input approvalRetrieveOutputInput
	if json.Unmarshal([]byte(raw), &input) == nil && input.ID > 0 {
		input.Query = approvalWebSearchDisplayText(input.Query)
		input.Lines = approvalWebSearchDisplayText(input.Lines)
		input.Reason = approvalWebSearchDisplayText(input.Reason)
		input.Category = approvalWebSearchDisplayText(input.Category)
		return input, true
	}
	return approvalRetrieveOutputInput{}, false
}

func retrieveOutputApprovalDetails(req turn.ToolApprovalRequest) []string {
	input, ok := approvalRetrieveOutputInputValue(req)
	if !ok {
		return []string{
			"Action: Retrieve saved tool output",
			"Saved output details are unavailable.",
		}
	}
	action := "Retrieve the full saved output"
	if input.Query != "" {
		action = "Search within saved output"
	} else if input.Lines != "" {
		action = "Read lines from saved output"
	}
	details := []string{
		"Action: " + action,
		fmt.Sprintf("Saved output: #%d", input.ID),
	}
	switch strings.ToLower(input.Category) {
	case "shell":
		details = append(details, "Source: Shell command output")
	case "mcp":
		details = append(details, "Source: MCP tool output")
	}
	if input.Query != "" {
		details = append(details, "Query: "+input.Query)
		if input.Top > 0 {
			details = append(details, fmt.Sprintf("Maximum matches: %d", input.Top))
		}
	}
	if input.Lines != "" {
		details = append(details, "Lines: "+input.Lines)
	}
	if input.Reason != "" {
		details = append(details, "Reason: "+input.Reason)
	}
	return details
}

func approvalWebSearchQuery(req turn.ToolApprovalRequest) string {
	for _, raw := range []string{req.ToolInputJSON, req.PermissionInput, req.ExactRuleContent} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		var payload struct {
			Query string `json:"query"`
			Q     string `json:"q"`
		}
		if json.Unmarshal([]byte(raw), &payload) == nil {
			if query := strings.TrimSpace(payload.Query); query != "" {
				return approvalWebSearchDisplayText(query)
			}
			if query := strings.TrimSpace(payload.Q); query != "" {
				return approvalWebSearchDisplayText(query)
			}
			continue
		}
		if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") {
			continue
		}
		if query, ok := strings.CutPrefix(raw, "query:"); ok {
			raw = strings.TrimSpace(query)
		}
		if raw != "" && !strings.EqualFold(raw, "web_search") && !strings.EqualFold(raw, "WebSearch") {
			return approvalWebSearchDisplayText(raw)
		}
	}
	return ""
}

func approvalWebSearchLimit(req turn.ToolApprovalRequest) int {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return 5
	}
	var payload struct {
		Limit int `json:"limit"`
	}
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return 0
	}
	if payload.Limit <= 0 {
		return 5
	}
	if payload.Limit > 10 {
		return 10
	}
	return payload.Limit
}

func approvalWebSearchDisplayText(value string) string {
	clean := make([]rune, 0, len(value))
	for _, r := range value {
		if unicode.IsControl(r) {
			clean = append(clean, ' ')
			continue
		}
		clean = append(clean, r)
	}
	return strings.Join(strings.Fields(string(clean)), " ")
}

func isApprovalFileMutation(req turn.ToolApprovalRequest) bool {
	if strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "apply_patch") {
		return true
	}
	switch safety.CanonicalToolName(approvalToolName(req)) {
	case "Write", "Edit", "MultiEdit":
		return true
	default:
		return false
	}
}

func approvalBashCommand(req turn.ToolApprovalRequest) string {
	if s := strings.TrimSpace(req.PermissionInput); s != "" {
		return s
	}
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err == nil && strings.TrimSpace(in.Command) != "" {
		return strings.TrimSpace(in.Command)
	}
	return raw
}

// approvalInputLines renders a tool's JSON arguments as the lines the approval
// overlay shows: one "Field: value" row per argument, nested objects indented,
// arrays as comma lists (or "- " blocks when they hold objects), fields in key
// order — tool.ReadableJSONLines, the one way every surface writes a value, so
// a call's arguments here and a tool's answer on its card never read
// differently. The overlay must never print the call's JSON itself: braces,
// quoted keys and escaped newlines are the model's wire format, not a
// description of what the tool is about to do. ToolInputJSON is serialized
// from a structured input (pkg/turn/approval.go approvalInputJSON), so it
// parses; a value that does not parse carries no readable argument.
func approvalInputLines(raw string) []string {
	input := strings.TrimSpace(raw)
	if input == "" || input == "{}" {
		return nil
	}
	return tool.ReadableJSONLines(input)
}

// approvalArgLines is approvalInputLines for a call with no shape of its own:
// the arguments without the markers the engine stamps on a parked call. The
// forced-approval markers (pkg/tool markProtectedApproval and its kin) say
// that a question is being asked, which the title already does, and the
// sentence the engine wrote for it is the overlay's reason line. The
// permission layer's category is its own classification, and the requester's
// id and kind, which the run's hook stamps on a subagent's call
// (pkg/run/runner.go), are already the line under the title. The Explain
// pane keeps the whole payload, markers included.
func approvalArgLines(req turn.ToolApprovalRequest) []string {
	var payload map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(req.ToolInputJSON)), &payload) != nil {
		return approvalInputLines(req.ToolInputJSON)
	}
	for _, marker := range []string{"force_tool_approval", "approval_reason", "justification", "category"} {
		delete(payload, marker)
	}
	if strings.TrimSpace(req.AgentID) != "" {
		delete(payload, "agent_id")
		delete(payload, "subagent_type")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	return tool.ReadableJSONLines(string(raw))
}

func isApprovalEnterPlanMode(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(approvalToolName(req), "enter_plan_mode") ||
		strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "EnterPlanMode")
}

func isApprovalExitPlanMode(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(approvalToolName(req), "exit_plan_mode") ||
		strings.EqualFold(safety.CanonicalToolName(approvalToolName(req)), "ExitPlanMode")
}

func approvalEnterPlanReason(req turn.ToolApprovalRequest) string {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" || raw == "{}" {
		return ""
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return ""
	}
	return strings.TrimSpace(in.Reason)
}

// approvalJustification returns the sentence an approval has to show when the
// runtime supplied one. The question the user is being asked is not always
// "may this write happen?": a protected path, a plan-mode command whose effect
// could not be proven read-only, and an escalation the sandbox already refused
// all carry their own reason, and that reason is the only thing on the overlay
// the user can act on. Crucially the test is whether the payload carries a
// reason, not which tag it carries: enumerating tags means every new reason
// silently renders as a bare action id.
func approvalJustification(req turn.ToolApprovalRequest) string {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" || raw == "{}" {
		return ""
	}
	var in struct {
		Justification string `json:"justification"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return ""
	}
	return strings.TrimSpace(in.Justification)
}

func approvalHasFileDiff(req turn.ToolApprovalRequest) bool {
	tool := strings.ToLower(strings.TrimSpace(approvalToolName(req)))
	return tool == "edit_file" || tool == "edit" || tool == "write_file" || tool == "write" || tool == "apply_patch"
}

func approvalFileDiff(req turn.ToolApprovalRequest) (filePath, diffText string) {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" || raw == "{}" {
		return "", ""
	}
	var patchInput struct {
		Patch         string   `json:"patch"`
		ResolvedPaths []string `json:"resolved_paths"`
	}
	if strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "apply_patch") && json.Unmarshal([]byte(raw), &patchInput) == nil {
		return strings.Join(patchInput.ResolvedPaths, ", "), strings.TrimSpace(patchInput.Patch)
	}
	var in struct {
		FilePath  string `json:"file_path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Content   string `json:"content"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "", ""
	}
	filePath = strings.TrimSpace(in.FilePath)
	if in.OldString != "" || in.NewString != "" {
		if in.OldString != in.NewString {
			summary, err := event.Build(filepath.Base(filePath), []byte(in.OldString), []byte(in.NewString))
			if err == nil && summary.UnifiedDiff != "" {
				diffText = summary.UnifiedDiff
			} else {
				diffText = in.OldString + "\n" + in.NewString
			}
		}
	} else if in.Content != "" {
		summary, err := event.Build(filepath.Base(filePath), []byte(""), []byte(in.Content))
		if err == nil && summary.UnifiedDiff != "" {
			diffText = summary.UnifiedDiff
		} else {
			diffText = in.Content
		}
	}
	return filePath, diffText
}

// diffBodyLines returns the rendered diff rows for the approval body, rendering
// them at most once per (width, theme). buildApprovalContent runs on every
// keystroke, and the styled renderer runs a chroma tokeniser over every line of
// the diff, so re-rendering per key is what makes a large diff feel slow — not
// showing it. The request cannot change while the overlay is open, so the rows
// are memoised and every key after the first is a slice read.
func (o *approvalOverlay) diffBodyLines(diffText, filePath string, width int, theme DiffTheme) []string {
	if o.diffBody.valid && o.diffBody.width == width && o.diffBody.theme == theme {
		return o.diffBody.lines
	}
	rows := strings.Split(renderApprovalDiff(diffText, filePath, width, theme), "\n")
	o.diffBody = approvalDiffCache{valid: true, width: width, theme: theme, lines: rows}
	return rows
}

// renderApprovalDiff parses a unified diff string and renders it with the same
// styled pipeline used for tool-result diff cards: line-number gutter,
// full-width add/del background bands, and syntax highlighting.
// width is the overlay width; the band fills width - 2.
// filePath is the file being edited; used to construct a synthetic "diff --git"
// header when the diff text (from go-difflib/event.Build) lacks one.
//
// Every changed line is rendered, however large the diff: this is the modal
// that asks the user to approve the write, so hiding part of what they are
// approving defeats it. Height is the overlay's problem, not the renderer's —
// the block scrolls (PgUp/PgDn/Home/End, wheel) — and cost is handled by
// diffBodyLines, which renders once per width and theme.
func renderApprovalDiff(diffText, filePath string, width int, theme DiffTheme) string {
	doc := event.Parse(diffText)
	// event.Build uses go-difflib which produces unified diffs without the
	// "diff --git a/… b/…" header that event.Parse expects to detect files.
	// Prepend a synthetic header so the structured parser can consume the hunks.
	if len(doc.Files) == 0 && strings.TrimSpace(diffText) != "" {
		base := filepath.Base(filePath)
		if base == "" {
			base = "file"
		}
		doc = event.Parse("diff --git a/" + base + " b/" + base + "\n" + diffText)
	}
	bandW := width - 2
	if bandW < 20 {
		bandW = 20
	}
	return renderDiffCore(doc.Files, theme, bandW)
}

func approvalShellCommand(req turn.ToolApprovalRequest) string {
	if s := strings.TrimSpace(req.PermissionInput); s != "" {
		return s
	}
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return ""
	}
	var in struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err == nil && strings.TrimSpace(in.Command) != "" {
		return strings.TrimSpace(in.Command)
	}
	return raw
}

func approvalPlanContent(o *approvalOverlay) string {
	// The gate resolves the document by ownership and hands it over: for a plan
	// set the file it names is the shared README index, and rendering that index
	// instead of the phases would put the whole project's backlog on the card.
	if text := strings.TrimSpace(o.req.PlanText); text != "" {
		return text
	}
	planFile := approvalPlanFilePath(o.req)
	if planFile == "" {
		return ""
	}
	b, err := os.ReadFile(planFile)
	if err != nil || len(b) == 0 {
		return "No plan found."
	}
	return strings.TrimSpace(string(b))
}

func approvalPlanFilePath(req turn.ToolApprovalRequest) string {
	// First try the PlanFilePath field (set by surface for enter/exit_plan_mode).
	if pp := strings.TrimSpace(req.PlanFilePath); pp != "" {
		return pp
	}
	// Fall back to parsing plan_file from the tool input JSON.
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return ""
	}
	var in struct {
		PlanFile string `json:"plan_file"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil || in.PlanFile == "" {
		return ""
	}
	return in.PlanFile
}

// questionOverlay renders a multi-question Ask form created by the
// user_interaction tool:
//   - Navigation bar with per-question chips (☐ unanswered / ✔ answered) and
//     a Submit tab, bounded by ← → arrows.
//   - Question title (the question prompt).
//   - Numbered options in compact-vertical layout with descriptions and a
//     pointer (>) on the focused row.
//   - "Other" row that is a text field holding the caret for as long as it
//     is focused.
//   - Submit button (multi-select only) to advance after toggling options.
//   - Divider, then "Chat about this" footer action.
//   - Bottom help line: "Enter to select Tab/Arrow keys to navigate Esc to cancel"
//     (or "↑/↓ to navigate" when there is a single question).
//   - Submit review view when the Submit tab is focused.
//
// Key bindings:
//   - ↑/↓ or j/k or ctrl+p/ctrl+n: move focus through options → Other →
//     (Submit button if multi-select) → "Chat about this".
//   - Enter: select option (single-select auto-advances / auto-submits when
//     only one question); toggle option (multi-select); confirm the Other text;
//     advance from the Submit button; refuses the question from "Chat about
//     this" (the turn continues, and the model asks what to clarify).
//   - Space: toggle option (multi-select).
//   - Tab / → : next question tab (or Submit tab).
//   - Shift+Tab / ← : previous question tab.
//   - 1..9: jump to option by number.
//   - Esc / ctrl+c: cancel.
//   - ?: toggle keymap help (forebrain extension).
//
// While the Other row is focused its edit session owns every key: printable
// runes and Space type, ←/→ move the caret, ↑/↓ and Tab leave the field and
// save what was typed, Enter confirms, and Esc discards the uncommitted edit —
// once there is nothing left to discard it cancels the form like anywhere else.
type questionOverlay struct {
	// ctx is the request's context (see approvalOverlay).
	ctx       context.Context
	out       io.Writer
	rs        *rawSelector
	req       turn.ToolApprovalRequest
	form      state.AskForm
	current   int            // 0..len(questions)-1 for questions, len(questions) for submit view
	cursor    int            // index of focused row within the current question (see row indices below)
	answers   []map[int]bool // per-question selected option indices (multi-select aware)
	otherText []string       // per-question custom free-text answer
	// editingOther reports whether an edit session is open, i.e. whether
	// otherBuf/otherCursor hold the Other answer of question `current` rather
	// than stale scratch from a question visited earlier. syncOtherEditMode is
	// the only place that opens and closes it, always following focus.
	editingOther bool
	otherBuf     []rune // text buffer while editing Other
	otherCursor  int    // cursor position within otherBuf
	// otherRow is the index, among the lines the last render produced, of the
	// Other row while it is being edited (-1 otherwise), and otherPrefixWidth
	// is the display width of the pointer, number and label that precede the
	// text on it. Together they turn a click on the row into a caret position
	// in otherBuf.
	otherRow         int
	otherPrefixWidth int
	showHelp         bool // toggle keymap pane with "?"

	// Submit review view state. submitCursor is 0 = "Submit answers", 1 = "Cancel".
	submitCursor int
}

// Row indices within a question (cursor values):
//
//	0 .. len(q.Options)-1            : option rows
//	len(q.Options)                   : "Other" row
//	len(q.Options)+1 (multi-select)  : Submit button row ("Submit" / "Next")
//	after divider:
//	chatIdx                          : "Chat about this"
//
// For single-select: chatIdx = len(q.Options)+1
// For multi-select:  chatIdx = len(q.Options)+2
func newQuestionOverlay(ctx context.Context, out io.Writer, rs *rawSelector, req turn.ToolApprovalRequest) (*questionOverlay, error) {
	var form state.AskForm
	payload := strings.TrimSpace(req.AskFormJSON)
	if payload == "" {
		return nil, fmt.Errorf("missing ask form payload")
	}
	if err := json.Unmarshal([]byte(payload), &form); err != nil {
		return nil, fmt.Errorf("decode ask form: %w", err)
	}
	if len(form.Questions) == 0 {
		return nil, fmt.Errorf("ask form has no questions")
	}
	answers := make([]map[int]bool, len(form.Questions))
	for i := range answers {
		answers[i] = make(map[int]bool)
	}
	otherText := make([]string, len(form.Questions))
	return &questionOverlay{
		ctx:       ctx,
		out:       out,
		rs:        rs,
		req:       req,
		form:      form,
		answers:   answers,
		otherText: otherText,
		otherRow:  -1,
	}, nil
}

func (o *questionOverlay) Run() (turn.ToolApprovalDecision, error) {
	if o.rs == nil {
		return turn.ToolApprovalDecision{}, fmt.Errorf("tui question overlays require an interactive raw terminal")
	}
	release, acquired := o.waitForComposerInput()
	if !acquired {
		// The request's context was cancelled while this question waited for
		// stdin; there is nobody left to answer it.
		return turn.ToolApprovalDecision{Cancelled: true}, nil
	}
	defer release()
	// Ignore selection keys that were queued before this overlay owned stdin.
	// Input typed after the first render below remains normal question input.
	o.rs.discardPreOpenInput()

	// In non-viewport mode serialise writes against the renderer, matching
	// approvalOverlay so direct fmt.Fprintln writes bracketed by the mutex
	// cannot interleave with renderer output.
	mutexHeld := false
	if o.rs != nil && !o.rs.inViewportOverlay() && o.rs.mu != nil {
		o.rs.mu.Lock()
		mutexHeld = true
	}
	defer func() {
		if mutexHeld {
			o.rs.mu.Unlock()
		}
	}()

	o.resetFocusForOpen()
	o.rs.resetOverlayViewportState()
	o.syncOtherEditMode()
	o.render()
	defer o.rs.withCaretPlacer(o.placeOtherCaret)()
	defer o.rs.withFieldProbe(o.otherTakes)()
	for {
		key, err := o.rs.readKey()
		if err != nil {
			return turn.ToolApprovalDecision{}, err
		}
		if key.kind == rawKeyNone {
			continue
		}
		if key.kind == rawKeyMouse {
			o.rs.dispatchMouse(key.mouse)
			continue
		}
		// A selection made in the Other field belongs to this key: the edit keys
		// consume it, anything else drops it, so the highlight never hangs over
		// text a later key has already moved or replaced.
		if !keyEditsTextField(key.kind) {
			o.rs.clearViewportSelection()
		}
		decision, done := o.handleKey(key)
		if done {
			return decision, nil
		}
		o.render()
	}
}

func (o *questionOverlay) resetFocusForOpen() {
	o.current = 0
	o.cursor = 0
	o.editingOther = false
	o.otherBuf = nil
	o.otherCursor = 0
	o.showHelp = false
	o.submitCursor = 0
}

// ---- helpers for question/tab structure ----

func (o *questionOverlay) curQuestion() *state.AskQuestion {
	if o.current < 0 || o.current >= len(o.form.Questions) {
		return nil
	}
	return &o.form.Questions[o.current]
}

func (o *questionOverlay) inSubmitView() bool {
	return o.current == len(o.form.Questions)
}

func (o *questionOverlay) showSubmitTab() bool {
	return !(len(o.form.Questions) == 1 && !o.form.Questions[0].AllowMultiple)
}

func (o *questionOverlay) showArrows() bool {
	return o.showSubmitTab()
}

// maxTabIndex is the highest value `current` can reach via Tab/→ navigation.
// It is len(questions) when the Submit tab is shown, else len(questions)-1.
func (o *questionOverlay) maxTabIndex() int {
	if o.showSubmitTab() {
		return len(o.form.Questions)
	}
	return len(o.form.Questions) - 1
}

func (o *questionOverlay) otherIdx() int {
	q := o.curQuestion()
	if q == nil {
		return 0
	}
	return len(q.Options)
}

// submitIdx returns the cursor index of the Submit button row, or -1 when
// the current question is single-select (no Submit button).
func (o *questionOverlay) submitIdx() int {
	q := o.curQuestion()
	if q == nil || !q.AllowMultiple {
		return -1
	}
	return len(q.Options) + 1
}

func (o *questionOverlay) chatIdx() int {
	q := o.curQuestion()
	if q == nil {
		return 0
	}
	if q.AllowMultiple {
		return len(q.Options) + 2
	}
	return len(q.Options) + 1
}

func (o *questionOverlay) maxCursor() int {
	return o.chatIdx()
}

// isQuestionAnswered reports whether the question at index i has any selection
// or non-empty Other text.
func (o *questionOverlay) isQuestionAnswered(i int) bool {
	if i < 0 || i >= len(o.form.Questions) {
		return false
	}
	if len(o.answers[i]) > 0 {
		return true
	}
	return strings.TrimSpace(o.otherText[i]) != ""
}

// allQuestionsAnswered reports whether every question has an answer.
func (o *questionOverlay) allQuestionsAnswered() bool {
	for i := range o.form.Questions {
		if !o.isQuestionAnswered(i) {
			return false
		}
	}
	return true
}

// syncOtherEditMode reconciles the Other field's edit session with the focused
// row. That row is a text field, so it owns an edit session — the buffer and
// its caret — for exactly as long as the cursor rests on it: focus arriving
// opens one seeded from the saved answer, and focus leaving (or the form moving
// to the submit view) writes the buffer back. Every cursor and tab movement
// goes through here, which is what makes a question reached again through the
// tab bar put the caret back into its Other text instead of pointing at a field
// nothing types into.
func (o *questionOverlay) syncOtherEditMode() {
	if o.inSubmitView() || o.cursor != o.otherIdx() {
		o.flushOtherEdit()
		return
	}
	if !o.editingOther {
		o.beginOtherEdit()
	}
}

func (o *questionOverlay) beginOtherEdit() bool {
	if o.current < 0 || o.current >= len(o.otherText) {
		return false
	}
	o.otherBuf = []rune(o.otherText[o.current])
	o.otherCursor = len(o.otherBuf)
	o.editingOther = true
	return true
}

func (o *questionOverlay) endOtherEdit() {
	o.editingOther = false
	o.otherBuf = nil
	o.otherCursor = 0
}

func (o *questionOverlay) flushOtherEdit() {
	if !o.editingOther {
		return
	}
	if o.current >= 0 && o.current < len(o.otherText) {
		o.otherText[o.current] = strings.TrimSpace(string(o.otherBuf))
	}
	o.endOtherEdit()
}

// ---- key handling ----

func (o *questionOverlay) handleKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	if o.inSubmitView() {
		return o.handleSubmitViewKey(key)
	}
	if o.editingOther {
		return o.handleOtherEditKey(key)
	}
	return o.handleQuestionKey(key)
}

func (o *questionOverlay) handleQuestionKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	q := o.curQuestion()
	if q == nil {
		return turn.ToolApprovalDecision{Cancelled: true}, true
	}
	switch key.kind {
	case rawKeyUp:
		o.moveCursorUp()
	case rawKeyDown:
		o.moveCursorDown()
	case rawKeyRune:
		switch key.r {
		case 'j':
			o.moveCursorDown()
		case 'k':
			o.moveCursorUp()
		case '?':
			o.showHelp = !o.showHelp
		default:
			o.handleQuestionRune(key.r)
		}
	case rawKeySpace:
		if q.AllowMultiple && o.cursor < len(q.Options) {
			o.toggleAt(o.cursor)
		}
	case rawKeyEnter:
		return o.commitCurrent()
	case rawKeyTab:
		o.goNextTab()
	case rawKeyShiftTab:
		o.goPrevTab()
	case rawKeyLeft:
		o.goPrevTab()
	case rawKeyRight:
		o.goNextTab()
	case rawKeyEscape, rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	}
	return turn.ToolApprovalDecision{}, false
}

// handleQuestionRune handles printable runes on an option row: 1..9 jumps to
// that option. Runes cannot reach here with the Other row focused, because that
// row always holds an open edit session and handleOtherEditKey takes its keys.
func (o *questionOverlay) handleQuestionRune(r rune) {
	q := o.curQuestion()
	if q == nil {
		return
	}
	if r >= '1' && r <= '9' {
		idx := int(r - '1')
		if idx < len(q.Options) {
			o.cursor = idx
			o.syncOtherEditMode()
		}
	}
}

func (o *questionOverlay) handleOtherEditKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	switch key.kind {
	case rawKeyEscape:
		// The field is focused for as long as the cursor rests on its row, so
		// Esc discards the uncommitted edit instead of closing the session, and
		// cancels the form once there is nothing left to discard — which keeps
		// Esc a cancel key on a field the user has not typed into.
		if saved := o.otherText[o.current]; string(o.otherBuf) != saved {
			o.otherBuf = []rune(saved)
			o.otherCursor = len(o.otherBuf)
			return turn.ToolApprovalDecision{}, false
		}
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyEnter:
		text := strings.TrimSpace(string(o.otherBuf))
		if text == "" {
			return turn.ToolApprovalDecision{}, false
		}
		o.otherText[o.current] = text
		q := o.curQuestion()
		if q != nil && !q.AllowMultiple {
			// Focus leaves this question, so the session closes with it.
			o.endOtherEdit()
			sel := o.answers[o.current]
			for k := range sel {
				delete(sel, k)
			}
			return o.advanceOrSubmit()
		}
		// Multi-select stays on the row until the Submit button, so the session
		// stays open on the text it just committed.
		o.otherBuf = []rune(text)
		o.otherCursor = len(o.otherBuf)
		return turn.ToolApprovalDecision{}, false
	case rawKeyBackspace:
		if o.cutOtherSelection() {
			break
		}
		if o.otherCursor > 0 {
			o.otherBuf = append(o.otherBuf[:o.otherCursor-1], o.otherBuf[o.otherCursor:]...)
			o.otherCursor--
		}
	case rawKeyDelete:
		if !o.cutOtherSelection() {
			o.otherBuf, o.otherCursor, _ = deleteRuneAfterCursor(o.otherBuf, o.otherCursor)
		}
	case rawKeyLeft:
		if o.otherCursor > 0 {
			o.otherCursor--
		}
	case rawKeyRight:
		if o.otherCursor < len(o.otherBuf) {
			o.otherCursor++
		}
	case rawKeyHome:
		o.otherCursor = 0
	case rawKeyEnd:
		o.otherCursor = len(o.otherBuf)
	case rawKeyUp:
		o.flushOtherEdit()
		o.moveCursorUp()
	case rawKeyDown:
		o.flushOtherEdit()
		o.moveCursorDown()
	case rawKeyTab:
		o.flushOtherEdit()
		o.goNextTab()
	case rawKeyShiftTab:
		o.flushOtherEdit()
		o.goPrevTab()
	case rawKeyPaste:
		// The Other answer is a single-line field: a pasted newline would split
		// the row it is rendered on, so it folds to a space the way the picker
		// filters do.
		o.insertOther(strings.ReplaceAll(key.text, "\n", " "))
	case rawKeyRune:
		o.insertOther(string(key.r))
	case rawKeySpace:
		o.insertOther(" ")
	}
	return turn.ToolApprovalDecision{}, false
}

// cutOtherSelection deletes the part of the Other answer the mouse selection
// covers, reporting whether it deleted anything. The caret covers the rune it
// stands on and takes no column of its own, so the anchors resolve straight to
// rune offsets.
func (o *questionOverlay) cutOtherSelection() bool {
	if o.rs == nil || !o.rs.inViewportOverlay() {
		return false
	}
	startLine, startCol, endLine, endCol, ok := o.rs.renderer.OverlaySelection()
	if !ok {
		return false
	}
	start, end, ok := o.otherRange(startLine, startCol, endLine, endCol)
	if !ok {
		return false
	}
	o.otherBuf = deleteRuneRange(o.otherBuf, start, end)
	o.otherCursor = start
	o.rs.clearViewportSelection() // taken, not kept (see fieldSelection)
	return true
}

// otherRange is the part of the Other answer being edited an overlay selection
// covers; ok is false when no edit session is open or it covers none of it.
func (o *questionOverlay) otherRange(startLine, startCol, endLine, endCol int) (start, end int, ok bool) {
	if o.otherRow < 0 || startLine > o.otherRow || endLine < o.otherRow {
		return 0, 0, false
	}
	start, end = 0, len(o.otherBuf)
	if startLine == o.otherRow {
		start = caretIndexForClick(o.otherBuf, o.otherPrefixWidth, startCol)
	}
	if endLine == o.otherRow {
		end = selectionEndIndexForClick(o.otherBuf, o.otherPrefixWidth, endCol)
	}
	return start, end, end > start
}

// otherTakes is the overlay's field probe (withFieldProbe): whether an edit
// would take part of a selection over these cells.
func (o *questionOverlay) otherTakes(startLine, startCol, endLine, endCol int) bool {
	_, _, ok := o.otherRange(startLine, startCol, endLine, endCol)
	return ok
}

// insertOther puts text into the Other answer, replacing a selection first the
// way a native editor does.
func (o *questionOverlay) insertOther(text string) {
	if text == "" {
		return
	}
	o.cutOtherSelection()
	o.otherBuf, o.otherCursor = insertRunesAtCursor(o.otherBuf, o.otherCursor, []rune(text))
}

func (o *questionOverlay) handleSubmitViewKey(key parsedKey) (turn.ToolApprovalDecision, bool) {
	switch key.kind {
	case rawKeyUp:
		if o.submitCursor > 0 {
			o.submitCursor--
		}
	case rawKeyDown:
		if o.submitCursor < 1 {
			o.submitCursor++
		}
	case rawKeyRune:
		switch key.r {
		case 'j':
			if o.submitCursor < 1 {
				o.submitCursor++
			}
		case 'k':
			if o.submitCursor > 0 {
				o.submitCursor--
			}
		case '?':
			o.showHelp = !o.showHelp
		}
	case rawKeyEnter:
		if o.submitCursor == 0 {
			return o.commitForm(), true
		}
		return turn.ToolApprovalDecision{Cancelled: true}, true
	case rawKeyTab, rawKeyRight:
		o.goNextTab()
	case rawKeyShiftTab, rawKeyLeft:
		o.goPrevTab()
	case rawKeyEscape, rawKeyCtrlC:
		return turn.ToolApprovalDecision{Cancelled: true}, true
	}
	return turn.ToolApprovalDecision{}, false
}

// ---- navigation ----

func (o *questionOverlay) moveCursorUp() {
	if o.cursor > 0 {
		o.cursor--
	}
	o.syncOtherEditMode()
}

func (o *questionOverlay) moveCursorDown() {
	if o.cursor < o.maxCursor() {
		o.cursor++
	}
	o.syncOtherEditMode()
}

func (o *questionOverlay) goNextTab() {
	maxTab := o.maxTabIndex()
	if maxTab == 0 {
		return
	}
	o.flushOtherEdit()
	if o.current < maxTab {
		o.current++
	} else {
		o.current = 0
	}
	if o.current < len(o.form.Questions) {
		o.restoreCursor()
		o.syncOtherEditMode()
	} else {
		o.submitCursor = 0
	}
}

func (o *questionOverlay) goPrevTab() {
	maxTab := o.maxTabIndex()
	if o.current == 0 && maxTab == 0 {
		return
	}
	o.flushOtherEdit()
	if o.current > 0 {
		o.current--
	} else {
		o.current = maxTab
	}
	if o.current < len(o.form.Questions) {
		o.restoreCursor()
		o.syncOtherEditMode()
	} else {
		o.submitCursor = 0
	}
}

// restoreCursor positions the cursor on the previously selected option when
// navigating back to a question, or at the first option otherwise.
func (o *questionOverlay) restoreCursor() {
	q := o.curQuestion()
	if q == nil {
		return
	}
	sel := o.answers[o.current]
	if !q.AllowMultiple {
		for i := range q.Options {
			if sel[i] {
				o.cursor = i
				return
			}
		}
		if strings.TrimSpace(o.otherText[o.current]) != "" {
			o.cursor = o.otherIdx()
			return
		}
		o.cursor = 0
		return
	}
	for i := range q.Options {
		if sel[i] {
			o.cursor = i
			return
		}
	}
	if strings.TrimSpace(o.otherText[o.current]) != "" {
		o.cursor = o.otherIdx()
		return
	}
	o.cursor = 0
}

func (o *questionOverlay) toggleAt(idx int) {
	q := o.curQuestion()
	if q == nil || idx < 0 || idx >= len(q.Options) {
		return
	}
	sel := o.answers[o.current]
	if sel[idx] {
		delete(sel, idx)
	} else {
		sel[idx] = true
	}
}

// placeOtherCaret moves the Other field's caret to the cell the user clicked.
// line and col are overlay-relative, as the renderer resolved them through the
// soft wrap it applied to the row.
func (o *questionOverlay) placeOtherCaret(line, col int) {
	if !o.editingOther || o.otherRow < 0 || line != o.otherRow {
		return
	}
	o.otherCursor = caretIndexForClick(o.otherBuf, o.otherPrefixWidth, col)
	o.render()
}

func (o *questionOverlay) commitCurrent() (turn.ToolApprovalDecision, bool) {
	q := o.curQuestion()
	if q == nil {
		return turn.ToolApprovalDecision{Cancelled: true}, true
	}

	if o.cursor == o.chatIdx() {
		// Clarify instead of cancel ("Chat about this"): refused with the clarify instruction,
		// not cancelled — the turn carries on and the model asks what the person
		// wants to clarify. What they answered so far rides along: this is the
		// last the model hears of the form.
		//
		// state.AskAnswer is strings and slices only, so the encode cannot fail.
		encoded, _ := json.Marshal(o.formAnswer())
		return turn.ToolApprovalDecision{
			Denied: true, AskClarify: true, AskAnswerJSON: string(encoded),
		}, true
	}

	if o.cursor == o.submitIdx() {
		return o.advanceOrSubmit()
	}

	if o.cursor < len(q.Options) {
		if q.AllowMultiple {
			o.toggleAt(o.cursor)
			return turn.ToolApprovalDecision{}, false
		}
		sel := o.answers[o.current]
		for k := range sel {
			delete(sel, k)
		}
		sel[o.cursor] = true
		o.otherText[o.current] = ""
		return o.advanceOrSubmit()
	}

	return turn.ToolApprovalDecision{}, false
}

// advanceOrSubmit moves to the next question, the submit view, or commits the
// form. For a single-question single-select form, Enter auto-submits
// immediately (no submit view).
func (o *questionOverlay) advanceOrSubmit() (turn.ToolApprovalDecision, bool) {
	if len(o.form.Questions) == 1 && !o.form.Questions[0].AllowMultiple {
		return o.commitForm(), true
	}
	if o.current < len(o.form.Questions)-1 {
		o.current++
		o.restoreCursor()
		o.syncOtherEditMode()
		return turn.ToolApprovalDecision{}, false
	}
	if o.showSubmitTab() {
		o.current = len(o.form.Questions)
		o.submitCursor = 0
		return turn.ToolApprovalDecision{}, false
	}
	return o.commitForm(), true
}

func (o *questionOverlay) commitForm() turn.ToolApprovalDecision {
	ans := o.formAnswer()
	b, err := json.Marshal(ans)
	if err != nil {
		_, _ = fmt.Fprintf(o.out, "\r\nFailed to encode answer: %v\r\n", err)
		return turn.ToolApprovalDecision{Cancelled: true}
	}
	return turn.ToolApprovalDecision{Approved: true, AskAnswerJSON: string(b)}
}

// formAnswer is the answer the form holds right now: the selections and the
// Other text per question, skipping questions the person has not touched.
func (o *questionOverlay) formAnswer() state.AskAnswer {
	ans := state.AskAnswer{Answers: make([]state.AskAnswerItem, 0, len(o.form.Questions))}
	for i, q := range o.form.Questions {
		sel := o.answers[i]
		otherText := strings.TrimSpace(o.otherText[i])
		if len(sel) == 0 && otherText == "" {
			continue
		}
		ids := make([]string, 0, len(sel))
		for j := range q.Options {
			if sel[j] {
				ids = append(ids, q.Options[j].ID)
			}
		}
		item := state.AskAnswerItem{
			QuestionID: q.ID,
			OptionIDs:  ids,
		}
		if otherText != "" {
			item.OtherText = otherText
		}
		ans.Answers = append(ans.Answers, item)
	}
	return ans
}

// ---- rendering ----

func (o *questionOverlay) render() {
	if o.inSubmitView() {
		o.renderSubmitView()
	} else {
		o.renderQuestionView()
	}
}

// renderQuestionView renders a single question with the nav bar, options,
// Other row, optional Submit button, footer, and help line.
func (o *questionOverlay) renderQuestionView() {
	c := o.newCollector()

	q := o.curQuestion()

	// Nav bar
	o.renderNavBar(c)

	// Question title
	c.writeLine("")
	c.writeLinef("\x1b[1m%s\x1b[0m", strings.TrimSpace(q.Prompt))
	c.writeLine("")

	// Options
	sel := o.answers[o.current]
	maxIdx := len(q.Options)                     // for number width
	idxWidth := len(fmt.Sprintf("%d", maxIdx+1)) // width of the largest option number (Other = maxIdx+1)
	for i, opt := range q.Options {
		focused := o.cursor == i
		if focused {
			c.markFocusStart()
		}
		o.renderOptionRow(c, i, opt, sel, q.AllowMultiple, idxWidth)
		if focused {
			o.renderFocusedPreview(c, opt)
			c.markFocusEnd()
		}
	}

	// Other row
	otherFocused := o.cursor == o.otherIdx()
	if otherFocused {
		c.markFocusStart()
	}
	o.renderOtherRow(c, q, idxWidth)
	if otherFocused {
		c.markFocusEnd()
	}

	// Submit button (multi-select only)
	if si := o.submitIdx(); si >= 0 {
		btnFocused := o.cursor == si
		pointer := "  "
		if btnFocused {
			pointer = "\x1b[36m>\x1b[0m "
			c.markFocusStart()
		}
		label := "Next"
		if o.current == len(o.form.Questions)-1 {
			label = "Submit"
		}
		c.writeLinef("%s\x1b[1m%s\x1b[0m", pointer, label)
		if btnFocused {
			c.markFocusEnd()
		}
	}

	// Divider
	c.writeLine("")
	c.writeLine(c.questionSeparatorLine())

	// Chat about this footer
	chatFocused := o.cursor == o.chatIdx()
	// +2 because "Other" (len(q.Options)+1) sits between the last option
	// and this row.  The Submit button in multi-select mode is unnumbered
	// so the offset is the same for both single- and multi-select.
	chatNum := len(q.Options) + 2
	chatPointer := "  "
	chatColor := ""
	if chatFocused {
		chatPointer = "\x1b[36m>\x1b[0m "
		chatColor = "\x1b[36m"
		c.markFocusStart()
	}
	c.writeLinef("%s%s%d. Chat about this\x1b[0m", chatPointer, chatColor, chatNum)

	// Help line
	c.writeLine("")
	helpNav := "tab/arrow keys to navigate"
	if len(o.form.Questions) == 1 {
		helpNav = "↑/↓ to navigate"
	}
	// The overlay is soft-wrapped at paint, so the hint wraps whole.
	if o.editingOther {
		c.writeLine("\x1b[2menter to confirm ←/→ to move cursor ↑/↓ to leave the field esc to discard\x1b[0m")
	} else if q.AllowMultiple {
		c.writeLinef("\x1b[2menter to select %s space to toggle esc to cancel\x1b[0m", helpNav)
	} else {
		c.writeLinef("\x1b[2menter to select %s esc to cancel\x1b[0m", helpNav)
	}

	if o.showHelp {
		c.writeLine("")
		c.writeLine("\x1b[2m--- Keymap ---\x1b[0m")
		c.writeLine("  ↑/↓ or j/k       move selection")
		c.writeLine("  1..9             jump to option")
		c.writeLine("  Tab / →          next tab (cycles)")
		c.writeLine("  Shift+Tab / ←    previous tab (cycles)")
		c.writeLine("  Space            toggle (multi-select)")
		c.writeLine("  Enter            select / advance / submit")
		c.writeLine("  Esc / ctrl+c     cancel")
		c.writeLine("  ?                toggle this Keymap pane")
	}

	// The pointer on the form's last row means its end, key hint included. On
	// its first row it means its start: the window opens at the tab bar and the
	// question when they fit above the row, and the focus below still brings
	// the row on screen when a longer question does not.
	top := overlayKeepScroll
	if o.cursor == o.chatIdx() {
		c.focusEnd = len(c.lines)
	}
	if o.cursor == 0 {
		top = 0
	}

	o.finishCollector(c, top)
}

// renderFocusedPreview writes the focused option's preview under the option it
// belongs to. Inline rather than side by side, as this form has always done it:
// but attached to its own row, because the painter keeps one continuous range
// on screen and a preview parked after the whole list could never be seen
// beside the row it describes.
func (o *questionOverlay) renderFocusedPreview(c *qlineCollector, opt state.AskOption) {
	preview := strings.TrimSpace(opt.Preview)
	if preview == "" {
		return
	}
	c.writeLine("")
	c.writeLine("\x1b[2m--- Preview ---\x1b[0m")
	for _, line := range strings.Split(preview, "\n") {
		c.writeLinef("%s", line)
	}
}

// renderOptionRow renders a single option line (and its description) in the
// compact-vertical layout: `> 1. Label` for the focused row, `  1. Label`
// otherwise. Selected single-select options get a trailing ✓; multi-select
// options get a `[x]` / `[ ]` prefix.
func (o *questionOverlay) renderOptionRow(c *qlineCollector, i int, opt state.AskOption, sel map[int]bool, multi bool, idxWidth int) {
	focused := o.cursor == i
	pointer := "  "
	if focused {
		pointer = "\x1b[36m>\x1b[0m "
	}
	numStr := fmt.Sprintf("%d.", i+1)
	if len(numStr) < idxWidth+1 {
		numStr = numStr + strings.Repeat(" ", idxWidth+1-len(numStr))
	}
	label := opt.Label
	if opt.Recommended {
		label += " \x1b[36m(recommended)\x1b[0m"
	}
	var row string
	if multi {
		check := " "
		if sel[i] {
			check = "x"
		}
		row = fmt.Sprintf("%s\x1b[2m%s\x1b[0m [%s] %s", pointer, numStr, check, label)
		if focused {
			row = fmt.Sprintf("%s\x1b[2m%s\x1b[0m [%s] \x1b[36m%s\x1b[0m", pointer, numStr, check, label)
		}
	} else {
		tick := ""
		if sel[i] {
			tick = " \x1b[32m✓\x1b[0m"
		}
		row = fmt.Sprintf("%s\x1b[2m%s\x1b[0m %s%s", pointer, numStr, label, tick)
		if focused {
			row = fmt.Sprintf("%s\x1b[2m%s\x1b[0m \x1b[36m%s\x1b[0m%s", pointer, numStr, label, tick)
		}
	}
	c.writeLinef("%s", row)
	if desc := strings.TrimSpace(opt.Description); desc != "" {
		pad := strings.Repeat(" ", idxWidth+4)
		// Descriptions are model-written prose of arbitrary length: show them
		// whole and let the viewport soft-wrap. Any literal newline inside the
		// description gets the same indent so continuation lines stay in the
		// description column instead of falling back to column 0.
		desc = strings.ReplaceAll(desc, "\r\n", "\n")
		for _, line := range strings.Split(desc, "\n") {
			c.writeLinef("%s\x1b[2m%s\x1b[0m", pad, line)
		}
	}
}

// renderOtherRow renders the "Other" option row. When editing, shows the text
// buffer with a cursor; when not editing but text exists, shows the saved text;
// when empty, shows the "Type something." placeholder.
func (o *questionOverlay) renderOtherRow(c *qlineCollector, q *state.AskQuestion, idxWidth int) {
	otherIdx := o.otherIdx()
	focused := o.cursor == otherIdx
	pointer := "  "
	if focused {
		pointer = "\x1b[36m>\x1b[0m "
	}
	num := len(q.Options) + 1
	numStr := fmt.Sprintf("%d.", num)
	if len(numStr) < idxWidth+1 {
		numStr = numStr + strings.Repeat(" ", idxWidth+1-len(numStr))
	}
	otherText := strings.TrimSpace(o.otherText[o.current])
	if o.editingOther {
		cursor := composerCursorClampRunes(o.otherBuf, o.otherCursor)
		before := string(o.otherBuf[:cursor])
		prefix := fmt.Sprintf("%s\x1b[2m%s\x1b[0m Other: ", pointer, numStr)
		if q.AllowMultiple {
			check := " "
			if otherText != "" {
				check = "x"
			}
			prefix = fmt.Sprintf("%s\x1b[2m%s\x1b[0m [%s] Other: ", pointer, numStr, check)
		}
		o.otherRow = len(c.lines)
		o.otherPrefixWidth = lipgloss.Width(prefix)
		c.writeLine(prefix + overlayHangMarker + string(o.otherBuf))
		// The caret is the renderer's software caret, the one the composer and
		// the panel fields are drawn with — the rune it stands on re-emitted in
		// reverse video and blinked by the painter — so the paint is told where
		// it is: the row is the one just written — the buffer holds no newline,
		// since the only bulk insertion path folds one to a space and a typed
		// rune below 0x20 is not a rune at all — and the column is the prefix
		// plus the text before the caret in display cells, the unit the
		// soft-wrap refs count in.
		c.caret = softWrapCaret{Set: true, Line: o.otherRow, Col: o.otherPrefixWidth + lipgloss.Width(before)}
		c.writeLinef("%s\x1b[2menter to confirm esc to discard ←/→ to move cursor click to place the cursor\x1b[0m", strings.Repeat(" ", idxWidth+4))
		return
	}
	o.otherRow = -1
	if otherText != "" {
		if q.AllowMultiple {
			check := " "
			if otherText != "" {
				check = "x"
			}
			c.writeLinef("%s\x1b[2m%s\x1b[0m [%s] Other: %s", pointer, numStr, check, otherText)
		} else {
			c.writeLinef("%s\x1b[2m%s\x1b[0m Other: %s", pointer, numStr, otherText)
		}
		return
	}
	// Empty, not editing
	if q.AllowMultiple {
		c.writeLinef("%s\x1b[2m%s\x1b[0m [ ] Other \x1b[2m(type to enter custom text)\x1b[0m", pointer, numStr)
	} else {
		c.writeLinef("%s\x1b[2m%s\x1b[0m Other \x1b[2m(type to enter custom text)\x1b[0m", pointer, numStr)
	}
}

// renderNavBar renders the top navigation bar:
//
//	← [☐ header1] [✔ header2] ... [✔ Submit] →
//
// The current tab is rendered in reverse video. Arrows and the Submit tab are
// hidden for single-question single-select forms.
func (o *questionOverlay) renderNavBar(c *qlineCollector) {
	if !o.showSubmitTab() && !o.showArrows() && len(o.form.Questions) <= 1 {
		// Still render the single chip so the user sees the question header.
	}
	var b strings.Builder
	if o.showArrows() {
		b.WriteString("← ")
	}
	for i, q := range o.form.Questions {
		header := strings.TrimSpace(q.ID)
		if header == "" {
			header = fmt.Sprintf("Q%d", i+1)
		}
		answered := o.isQuestionAnswered(i)
		check := "☐"
		if answered {
			check = "✔"
		}
		isCurrent := i == o.current
		chip := fmt.Sprintf(" %s %s ", check, header)
		if isCurrent {
			b.WriteString("\x1b[7m" + chip + "\x1b[0m")
		} else if answered {
			b.WriteString("\x1b[32m" + check + "\x1b[0m " + header)
		} else {
			b.WriteString("\x1b[2m" + chip + "\x1b[0m")
		}
	}
	if o.showSubmitTab() {
		isSubmit := o.current == len(o.form.Questions)
		chip := " ✔ Submit "
		if isSubmit {
			b.WriteString("\x1b[7m" + chip + "\x1b[0m")
		} else {
			b.WriteString("\x1b[2m" + chip + "\x1b[0m")
		}
	}
	if o.showArrows() {
		b.WriteString(" →")
	}
	c.writeLine(b.String())
}

// renderSubmitView renders the submit review screen shown when the Submit tab
// is focused: a recap of answers, then a Submit/Cancel select.
func (o *questionOverlay) renderSubmitView() {
	c := o.newCollector()

	// Nav bar
	o.renderNavBar(c)

	c.writeLine("")
	c.writeLinef("\x1b[1mReview your answers\x1b[0m")
	c.writeLine("")

	if !o.allQuestionsAnswered() {
		c.writeLine("\x1b[33m⚠ You have not answered all questions\x1b[0m")
		c.writeLine("")
	}

	for _, q := range o.form.Questions {
		answer := o.answerSummary(q)
		c.writeLinef("  • %s", strings.TrimSpace(q.Prompt))
		if answer != "" {
			c.writeLinef("    \x1b[32m→ %s\x1b[0m", answer)
		} else {
			c.writeLine("    \x1b[2m(no answer)\x1b[0m")
		}
	}

	c.writeLine("")
	c.writeLine("Ready to submit your answers?")
	c.writeLine("")

	// Submit / Cancel select
	labels := []string{"Submit answers", "Cancel"}
	for i, label := range labels {
		pointer := "  "
		color := ""
		if i == o.submitCursor {
			pointer = "\x1b[36m>\x1b[0m "
			color = "\x1b[36m"
			c.markFocusStart()
		}
		c.writeLinef("%s%s%s\x1b[0m", pointer, color, label)
		if i == o.submitCursor {
			c.markFocusEnd()
		}
	}

	c.writeLine("")
	c.writeLine("\x1b[2menter to confirm ↑/↓ to choose esc to cancel\x1b[0m")
	// Cancel is the view's last row: the pointer there means the end of the
	// form, its key hint included.
	if o.submitCursor == len(labels)-1 {
		c.focusEnd = len(c.lines)
	}

	o.finishCollector(c, overlayKeepScroll)
}

// answerSummary builds a human-readable summary of a question's answer for the
// submit review view: selected option labels joined by ", " plus any Other
// text.
func (o *questionOverlay) answerSummary(q state.AskQuestion) string {
	i := -1
	for j := range o.form.Questions {
		if o.form.Questions[j].ID == q.ID {
			i = j
			break
		}
	}
	if i < 0 {
		return ""
	}
	sel := o.answers[i]
	var parts []string
	for j, opt := range q.Options {
		if sel[j] {
			parts = append(parts, opt.Label)
		}
	}
	if other := strings.TrimSpace(o.otherText[i]); other != "" {
		parts = append(parts, "Other: "+other)
	}
	return strings.Join(parts, ", ")
}

// ---- viewport collector ----

// qlineCollector collects overlay content as clean visual lines for the
// viewport painter. The painter prepends a separator rule and pins the block
// at the bottom of the viewport surface, keeping the transcript visible and
// text-selectable above.
type qlineCollector struct {
	lines []string
	width int
	// focusStart/focusEnd are the logical lines [start, end) the pointer is
	// on with whatever is read along with it, focusStart -1 until a row
	// claims them: what the painter keeps on screen, named in the lines the
	// collector writes the way the approval overlay names its focus in rows.
	focusStart int
	focusEnd   int
	// caret is the editable field's caret, when the form shows one: the
	// painter brings its row on screen even when the field is taller than the
	// overlay area, where the focus range above can only keep its start.
	caret softWrapCaret
}

func (o *questionOverlay) newCollector() *qlineCollector {
	width, _ := o.termSize()
	return &qlineCollector{width: width, focusStart: -1}
}

// markFocusStart opens the focus range at the next line written;
// markFocusEnd closes it after the row and whatever is read along with it.
func (c *qlineCollector) markFocusStart() { c.focusStart = len(c.lines) }
func (c *qlineCollector) markFocusEnd()   { c.focusEnd = len(c.lines) }

func (c *qlineCollector) writeLinef(format string, args ...any) {
	line := format
	if len(args) != 0 {
		line = fmt.Sprintf(format, args...)
	}
	c.writeLine(line)
}

func (c *qlineCollector) writeLine(line string) {
	if strings.Contains(line, "\n") {
		c.lines = append(c.lines, strings.Split(line, "\n")...)
		return
	}
	c.lines = append(c.lines, line)
}

// finishCollector installs what the collector wrote as the overlay: top is the
// content row the window opens at (overlayKeepScroll to leave it), and the
// collector's focus range travels with it for the paint to keep on screen.
func (o *questionOverlay) finishCollector(c *qlineCollector, top int) {
	if o.rs != nil && o.rs.inViewportOverlay() {
		o.rs.setSoftWrappingOverlayComposer(c.lines, -1, 0, top, softWrapFocus{Start: c.focusStart, End: c.focusEnd, Caret: c.caret})
		return
	}
	// Non-viewport fallback: write lines directly.
	for _, line := range c.lines {
		line = strings.ReplaceAll(line, overlayHangMarker, "")
		line = strings.ReplaceAll(line, overlaySepMarker, "")
		_, _ = fmt.Fprintln(o.out, line)
	}
}

func (o *questionOverlay) termSize() (width, height int) {
	if o != nil && o.rs != nil {
		return o.rs.termSize()
	}
	w, h, err := termSizeWithFallback()
	if err == nil && w > 0 && h > 0 {
		return w, h
	}
	return 80, 24
}

// questionSeparatorLine returns a special marker that will be expanded to a
// full-width separator during soft wrapping. This allows the separator to
// adapt to terminal resizes.
func (c *qlineCollector) questionSeparatorLine() string {
	return overlaySepMarker
}

// --- held peer messages (plan 199 §3.3) ---

// heldPeerChoice is what the person answered about one held peer message.
type heldPeerChoice int

const (
	// heldPeerLeft is Esc: the prompt closes and the message stays held, to be
	// answered from /peers whenever the person wants to.
	heldPeerLeft heldPeerChoice = iota
	heldPeerRelease
	heldPeerDeny
)

// heldPeerAnswers are the question's two answers in the order the row shows
// them. Release comes first because that is what the sender is waiting for.
var heldPeerAnswers = []string{"Release", "Deny"}

// heldPeerPreviewMaxLines is how much of a held message the question shows: its
// opening is enough to know what it is about.
const heldPeerPreviewMaxLines = 3

// heldPeerOverlay asks whether one peer message the engine is holding for this
// conversation may be delivered. It is the approval overlay's shape with the
// approval logic left out: the same raw selector, the same bottom-pinned
// composer block above the transcript, two answers and Esc.
//
// It is opened from the idle loop and nowhere else, so a tool approval inside a
// turn is always answered first; while another modal owns the input it queues
// behind it, exactly as an approval queues behind a selector.
type heldPeerOverlay struct {
	ctx    context.Context
	out    io.Writer
	rs     *rawSelector
	held   process.HeldPeerMessage
	cursor int
}

func newHeldPeerOverlay(ctx context.Context, out io.Writer, rs *rawSelector, held process.HeldPeerMessage) *heldPeerOverlay {
	return &heldPeerOverlay{ctx: ctx, out: out, rs: rs, held: held}
}

// Run paints the question and blocks until the person answers it or leaves it.
func (o *heldPeerOverlay) Run() (heldPeerChoice, error) {
	if o.rs == nil {
		return heldPeerLeft, fmt.Errorf("tui peer prompts require an interactive raw terminal")
	}
	release, acquired := waitForComposerInput(o.ctx, o.rs)
	if !acquired {
		// The context was cancelled while this question waited for the input:
		// the message stays held, which is where it was.
		return heldPeerLeft, nil
	}
	defer release()
	// Ignore keys queued before this prompt owned stdin, the way every other
	// modal does.
	o.rs.discardPreOpenInput()
	// In non-viewport mode serialise writes against the renderer; in viewport
	// mode the renderer locks per render, so the mutex is not held across a
	// key read.
	mutexHeld := false
	if !o.rs.inViewportOverlay() && o.rs.mu != nil {
		o.rs.mu.Lock()
		mutexHeld = true
	}
	defer func() {
		if mutexHeld {
			o.rs.mu.Unlock()
		}
	}()
	o.cursor = 0
	o.rs.resetOverlayViewportState()
	o.render()
	for {
		key, err := o.rs.readKey()
		if err != nil {
			return heldPeerLeft, err
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			o.rs.dispatchMouse(key.mouse)
			continue
		}
		o.rs.clearViewportSelection()
		choice, done := o.handleKey(key)
		if done {
			return choice, nil
		}
		o.render()
	}
}

func (o *heldPeerOverlay) handleKey(key parsedKey) (heldPeerChoice, bool) {
	switch key.kind {
	case rawKeyUp, rawKeyLeft, rawKeyShiftTab:
		if o.cursor > 0 {
			o.cursor--
		}
	case rawKeyDown, rawKeyRight, rawKeyTab:
		if o.cursor < len(heldPeerAnswers)-1 {
			o.cursor++
		}
	case rawKeyEnter:
		if o.cursor == 0 {
			return heldPeerRelease, true
		}
		return heldPeerDeny, true
	case rawKeyEscape, rawKeyCtrlC:
		return heldPeerLeft, true
	case rawKeyRune:
		switch key.r {
		case 'r', 'R':
			return heldPeerRelease, true
		case 'd', 'D':
			return heldPeerDeny, true
		}
	}
	return heldPeerLeft, false
}

func (o *heldPeerOverlay) render() {
	lines, start, end := o.lines(o.width())
	if o.rs != nil && o.rs.inViewportOverlay() {
		// The answers are the row to answer on: a narrow terminal folds the
		// preview onto more rows than the overlay area holds, and without this
		// the row they are on would be the first thing scrolled away. Its rows
		// are already visual, so the picker's own focus signature applies as it
		// stands.
		o.rs.setOverlayComposerAt(lines, -1, 0, overlayKeepScroll, start, end)
		return
	}
	for _, line := range lines {
		_, _ = fmt.Fprintln(o.out, line)
	}
}

func (o *heldPeerOverlay) width() int {
	if o != nil && o.rs != nil {
		w, _ := o.rs.termSize()
		return w
	}
	w, h, err := termSizeWithFallback()
	if err == nil && w > 0 && h > 0 {
		return w
	}
	return 80
}

// lines is the question's content: who is waiting, the opening of what they
// sent, why it was held, and the two answers, folded to width the way the
// approval overlay folds its own content. It also names the row the answers are
// on, [focusStart, focusEnd), for the paint to keep on screen.
func (o *heldPeerOverlay) lines(width int) (lines []string, focusStart, focusEnd int) {
	write := func(style, text string) {
		for _, visual := range approvalOverlayVisualLines(text, width) {
			lines = append(lines, style+visual+"\x1b[0m")
		}
	}
	write("\x1b[1m", "Message from "+heldPeerName(o.held)+" is held")
	for _, line := range heldPeerPreviewLines(o.held.Preview, heldPeerPreviewMaxLines) {
		write("  ", line)
	}
	if cause := heldPeerCauseLabel(o.held.Cause); cause != "" {
		write("\x1b[2m", cause)
	}
	// One row, whatever the width: the answers are two words side by side.
	focusStart = len(lines)
	lines = append(lines, o.answersLine())
	focusEnd = len(lines)
	write("\x1b[2m", "←/→ to choose enter to answer esc to leave it held")
	return lines, focusStart, focusEnd
}

// answersLine is the two answers on one row, the focused one marked: the
// question is a choice between two words, not a list to page through.
func (o *heldPeerOverlay) answersLine() string {
	parts := make([]string, 0, len(heldPeerAnswers))
	for i, label := range heldPeerAnswers {
		if i == o.cursor {
			parts = append(parts, "\x1b[36m>\x1b[0m "+label)
			continue
		}
		parts = append(parts, "  "+label)
	}
	return strings.Join(parts, "   ")
}

// stripControlForDisplay removes the C0 and C1 control characters from text a
// terminal will be asked to draw, keeping the newline and tab that give it its
// shape. Peer text is not this program's text: a body carrying ESC can move the
// cursor, redraw the question that asks a person to release it, or open an OSC
// sequence, so it is flattened before it is measured, folded or written.
//
// Escape sequences this program wrote itself must not pass through here: the
// overlay composer's lines carry the SGR sequences its styles are made of, and
// they are cleaned of bells alone (stripTerminalBells). The same flattening
// guards the value's way out of the engine (process.stripControlForDisplay), so
// a surface other than this one is handed clean text as well.
func stripControlForDisplay(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r != '\n' && r != '\t' && unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// heldPeerPreviewLines is the opening of the held message cut to the few lines
// the question shows; the last line says there is more rather than the prompt
// pretending this is all of it.
func heldPeerPreviewLines(preview string, max int) []string {
	// Cleaned before splitting: a control character is removed rather than
	// becoming a line of its own, and a lone CR cannot overwrite the row above.
	raw := strings.Split(stripControlForDisplay(preview), "\n")
	kept := make([]string, 0, max+1)
	for _, line := range raw {
		if len(kept) == max {
			kept = append(kept, "…")
			break
		}
		kept = append(kept, line)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	return kept
}

// heldPeerCauseLabel says why the message was held, in the words the reader
// needs: the modes differ, the sender asserted none, or this conversation holds
// everything it receives. A cause this build does not know is not explained.
func heldPeerCauseLabel(cause string) string {
	switch strings.TrimSpace(cause) {
	case event.PeerHoldCauseModeMismatch:
		return "permission modes differ"
	case event.PeerHoldCauseNoModeAsserted:
		return "sender mode unknown"
	case event.PeerHoldCauseHoldAll:
		return "holding all peer messages"
	}
	return ""
}

// heldPeerName is what the question and the settle line call the sender: the
// name they went by, their address when they gave none, and a plain word when
// both are missing.
func heldPeerName(held process.HeldPeerMessage) string {
	for _, candidate := range []string{held.FromName, held.From} {
		if name := strings.TrimSpace(candidate); name != "" {
			return name
		}
	}
	return "a peer"
}

// errStdinBusy is returned by acquireComposerInput when another modal
// (e.g. an approval overlay on the agent goroutine) already holds stdinReadMu.
// Callers should surface this as a user-visible message and skip the operation
// rather than retrying, because the lock holder is waiting for user input that
// would deadlock with the caller.
var errStdinBusy = errors.New("stdin busy: another dialog is active — complete it before opening this one")

// rawSelector implements Selector by reading raw bytes directly from the
// terminal fd. It stays in raw mode the entire time — no cooked-mode handoff,
// no stdin race. The caller must ensure no other goroutine reads from `in`
// while a rawSelector method is active (the raw input reader blocks on
// <-resume before we get here).
type rawSelector struct {
	in       *os.File
	mu       *sync.Mutex // renderer mu — held during renders to avoid clobbering
	composer composerSuspender
	renderer *Renderer // non-nil in interactive mode; drives the in-surface composer-overlay path

	// out is set only for standalone commands (onboarding wizard) that own the
	// terminal and have no renderer/viewport to render through. See
	// standalone_render.go.
	out io.Writer
	// placeCaret is installed by whichever modal currently owns the screen and
	// has an editable field on it. dispatchMouse calls it with the position of
	// a plain click inside the overlay — the index of the line the modal wrote
	// and the display column within it — so the modal moves its own text cursor
	// to the cell the user clicked. Modals nest, so it is saved and restored
	// rather than cleared.
	placeCaret func(line, col int)
	// setupPage and setupPages place the prompts in a setup flow: the page
	// they belong to and how many the flow has, zero outside one.
	setupPage, setupPages int
	// pageTop is the first body row a setup page shows.
	pageTop int
}

// composerSuspender hides/restores the interactive composer around a modal
// overlay. *Renderer implements it; nil in tests and non-interactive paths.
type composerSuspender interface {
	EndOverlay()
	BeginComposerOverlay()
}

func newRawSelector(in *os.File, renderer *Renderer) *rawSelector {
	rs := &rawSelector{in: in, renderer: renderer}
	if renderer != nil {
		rs.mu = renderer.Mu()
		rs.composer = renderer
	}
	return rs
}

// newStandaloneRawSelector builds a selector for a command that owns the
// terminal outright (no renderer, no viewport): every prompt is painted
// directly to out. See standalone_render.go.
func newStandaloneRawSelector(in *os.File, out io.Writer) *rawSelector {
	return &rawSelector{in: in, out: out}
}

// inViewportOverlay reports whether the selector should render IN the viewport
// surface (as a bottom-pinned, text-selectable composer block). True only for
// real interactive terminals in viewport mode; false for tests and non-TTY
// paths.
func (s *rawSelector) inViewportOverlay() bool {
	return s != nil && s.renderer != nil && s.renderer.IsViewportMode()
}

// dispatchMouse forwards an SGR mouse report to the viewport's app-level text
// selection while a composer overlay owns the screen. This is what makes the
// overlay text (and the transcript above it) selectable with the same
// press/drag/release/copy semantics as the main conversation turn.
func (s *rawSelector) dispatchMouse(mev sgrMouseEvent) {
	if !s.inViewportOverlay() {
		return
	}
	ev, ok := mouseEventFromSGR(mev)
	if !ok {
		return
	}
	// Stamped before the renderer's lock is taken: a paint in progress on the
	// main loop must not decide which screen this report is resolved against.
	// The modal runs on the loop, so the newest paint is stable here, and the
	// stamp never falls behind it.
	ev.at = s.renderer.nowForEvent()
	// A release that ended a drag copied a selection, unless the modal's field
	// takes it (withFieldProbe); only a plain click moves the caret, which is
	// what the modal's placeCaret does with the overlay-relative position of
	// the cell that was clicked.
	if click := s.renderer.HandleMouse(ev); click.overlay && s.placeCaret != nil {
		s.placeCaret(click.overlayLine, click.overlayCol)
	}
}

const (
	// How often the sign-in wait looks up from the terminal to ask whether the
	// flow ended. One paint tick; long enough to cost nothing, short enough
	// that the wizard resumes the moment the browser finishes.
	connectWaitPollMillis = 50
	// How long an ESC gets a second look before it counts as the Esc that
	// abandons the sign-in. readKey reports rawKeyEscape both for a bare Esc
	// and for the ESC of a report whose tail had not arrived inside its own
	// 50 ms window (readKeyWithMode); one more look tells them apart, so a
	// mouse report split across two writes cannot discard a sign-in.
	connectWaitEscapeSettleMillis = 60
)

// AwaitSignIn owns the terminal while a sign-in waits for the person in the
// browser. The page the flow printed is transcript text, so without an input
// owner nothing on it can be selected: reports are decoded by the shared reader
// and pile up in a channel the blocked input loop cannot drain. Owning the fd
// directly makes the page behave like every other transcript page — drag to
// select, release to copy — and lets Esc or Ctrl+C abandon the sign-in instead
// of waiting out the setup window.
func (s *rawSelector) AwaitSignIn(done <-chan error) error {
	// Only a real interactive terminal has a viewport whose selection this wait
	// can serve, and only where the fd can be polled can the wait also notice
	// the flow ending. Everywhere else — the onboarding's own pages, piped
	// stdin, Windows consoles — the answer is a plain wait, which is what
	// Login.Wait already was there.
	if s == nil || s.in == nil || !s.inViewportOverlay() || !canGateTerminalReads {
		return <-done
	}
	release, ok := s.pauseSharedInput()
	if !ok {
		// Another modal owns the input (an approval overlay, a nested prompt).
		// Wait without it rather than take it from something the user is
		// answering.
		return <-done
	}
	defer release()
	fd := int(s.in.Fd())
	for {
		select {
		case err := <-done:
			return err
		default:
		}
		readable, pollErr := pollReadableInputFD(fd, connectWaitPollMillis)
		if pollErr != nil {
			return fmt.Errorf("sign-in wait: %w", pollErr)
		}
		if !readable {
			continue
		}
		key, readErr := s.readKey()
		if readErr != nil {
			// The terminal is gone (EOF or a read error). Waiting longer cannot
			// help: report it instead of parking here for the setup's window.
			return fmt.Errorf("sign-in wait: %w", readErr)
		}
		switch key.kind {
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
		case rawKeyEscape:
			if tail, _ := pollReadableInputFD(fd, connectWaitEscapeSettleMillis); tail {
				// Part of the report was still in flight: it belongs to that
				// gesture, not to the sign-in. The fragment is unusable on its
				// own, so drop it (stdinReadMu is ours: nobody else can be
				// mid-sequence) and keep waiting.
				stdinReadMu.Lock()
				drainImmediatelyAvailableInput(s.in)
				stdinReadMu.Unlock()
				continue
			}
			return ErrCancelled
		case rawKeyCtrlC:
			return ErrCancelled
		}
		// Keys typed during the wait are dropped: nothing on screen accepts
		// text there, and that is the owner's decision rather than a gap.
	}
}

// connectPanelNotAccepted is what the panel says when the flow refused the
// pasted address. The flow's own error is never shown: a callback URL carries a
// short-lived authorization code, and an error that quotes it would put that
// code in the transcript and in a screenshot.
const connectPanelNotAccepted = "That callback was not accepted. Check the address and try again."

// TryRunConnectPanel shows one /connect stage as the command panel and owns the
// terminal until it ends. The work it waits for runs beside it — a device poll,
// a browser callback, a model listing — so this loop is what keeps the panel
// live: every tick it asks the stage what it now says, repaints only when that
// changed, and watches three ends at once — the flow's outcome, the caller's
// context, and the person pressing Esc.
func (s *rawSelector) TryRunConnectPanel(ctx context.Context, page func() ConnectPanelPage,
	done <-chan error, submit func(context.Context, string) error) (bool, error) {
	// Only a surface that holds a real terminal can show a panel, and only
	// where the fd can be polled can it also notice the work ending while it
	// waits for a key. Everywhere else the caller keeps its transcript page,
	// which is the whole answer there: a modal that cannot see the flow end
	// would park on a prompt nobody can answer.
	if s == nil || s.in == nil || page == nil || done == nil || ctx == nil ||
		!canGateTerminalReads || !(s.inViewportOverlay() || s.standalone()) {
		return false, nil
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		// The panel is there and something else holds the terminal. Saying so is
		// what keeps the stage from quietly falling back to the transcript.
		return true, err
	}
	defer release()
	s.resetOverlayViewportState()
	s.discardPreOpenInput()

	shown := ConnectPanelPage{}
	shownStatus := ""
	shownEditing := false
	field := newTextField("")
	status := ""
	inflight := false
	accepted := false
	// results is buffered: a submit that finishes after this panel is gone must
	// not be left holding a sender nobody will read.
	results := make(chan error, 1)
	submitCtx, cancelSubmit := context.WithCancel(ctx)
	defer cancelSubmit()

	editing := func() bool { return shown.InputLabel != "" && !inflight && !accepted }
	panel := func() slashPanel { return s.connectPanel(shown, field, editing(), status) }
	draw := func(top bool) {
		if s.standalone() {
			s.paintPage(panel())
			return
		}
		// Only the first paint takes the top and the focus: a repaint on a tick
		// must not undo a wheel scroll over a page the user is reading.
		s.renderer.SetOverlayPanel(panel(), top, false)
	}

	defer s.withCaretPlacer(func(line, col int) {
		if !editing() {
			return
		}
		p := panel()
		if p.field == nil || !s.onFieldBar(p, line) {
			return
		}
		field.cursor = caretIndexForClick(field.value, p.field.textCol(), col)
		draw(false)
	})()
	defer s.withPanelFieldProbe(panel, field.runes)()

	painted := false
	for {
		// The flow's own answer outranks everything: it is the only signal that
		// the work finished, and a key still in flight must not outlive it.
		select {
		case err := <-done:
			return true, err
		default:
		}
		select {
		case err := <-results:
			inflight = false
			if err != nil {
				status = connectPanelNotAccepted
			} else {
				accepted = true
				status = ""
				field = newTextField("")
			}
		default:
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		default:
		}
		// A repaint is the stage's news or this panel's own — a submit that
		// finished, a field that opened or closed — and nothing else: a page
		// whose words did not change must not disturb a scroll or a selection.
		next := page()
		editNow := next.InputLabel != "" && !inflight && !accepted
		if !painted || next != shown || status != shownStatus || editNow != shownEditing {
			shown, shownStatus, shownEditing = next, status, editNow
			draw(!painted)
			painted = true
		}
		readable, pollErr := pollReadableInputFD(int(s.in.Fd()), connectWaitPollMillis)
		if pollErr != nil {
			return true, fmt.Errorf("connect panel: %w", pollErr)
		}
		if !readable {
			continue
		}
		key, readErr := s.readKey()
		if readErr != nil {
			// The terminal is gone (EOF or a read error): waiting longer cannot
			// help, and the caller needs to hear it rather than park.
			return true, fmt.Errorf("connect panel: %w", readErr)
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyEscape:
			if tail, _ := pollReadableInputFD(int(s.in.Fd()), connectWaitEscapeSettleMillis); tail {
				// Part of a report was still in flight: it belongs to that
				// gesture, not to the sign-in (see AwaitSignIn).
				stdinReadMu.Lock()
				drainImmediatelyAvailableInput(s.in)
				stdinReadMu.Unlock()
				continue
			}
			return true, ErrCancelled
		case rawKeyCtrlC:
			return true, ErrCancelled
		case rawKeyEnter:
			if !editing() || submit == nil || inflight {
				// A page with no field cannot be submitted, and a page the flow
				// has not finished cannot be confirmed from here: Enter is never
				// what says the sign-in worked.
				continue
			}
			text := field.text()
			if text == "" {
				continue
			}
			inflight = true
			status = ""
			go func(pasted string) { results <- submit(submitCtx, pasted) }(text)
			continue
		}
		if !editing() {
			// Keys during the wait scroll the page — a long address wraps past
			// the panel — and everything else is dropped: nothing on screen
			// accepts text there.
			switch key.kind {
			case rawKeyUp:
				s.scrollOverlay(-1)
			case rawKeyDown:
				s.scrollOverlay(1)
			case rawKeyPageUp:
				s.scrollOverlay(-10)
			case rawKeyPageDown:
				s.scrollOverlay(10)
			case rawKeyHome:
				s.scrollOverlay(-overlayScrollToEdge)
			case rawKeyEnd:
				s.scrollOverlay(overlayScrollToEdge)
			}
			continue
		}
		if field.edit(s, key, panel) {
			draw(false)
		}
	}
}

// connectPanel lays one /connect stage out: the title, the field's own label and
// the stage's words in the body — which scrolls, so a long OAuth address or a
// rejected attempt never pushes the field off the screen — and the keys that end
// it pinned underneath.
func (s *rawSelector) connectPanel(page ConnectPanelPage, field *textField, editing bool,
	status string) slashPanel {
	b := newPanelBuilder()
	pickerHead(b, page.Title)
	if page.InputLabel != "" {
		b.subtitle(page.InputLabel)
	}
	body := page.Body
	if status != "" {
		body = strings.TrimRight(body, "\n") + "\n\n" + status
	}
	for _, row := range strings.Split(strings.TrimRight(strings.ReplaceAll(body, "\r\n", "\n"), "\n"), "\n") {
		b.body = append(b.body, panelReportLine(row))
	}
	b.hint(page.Hint)
	p := b.panel()
	if editing {
		p.field = &panelField{text: field.runes(), cursor: field.cursor}
	}
	return p
}

// textField is one modal's editable text: the runes on screen and the caret in
// them. The plain Input/Secret pages and /connect's callback field are the same
// editing behaviour with different frames around them, so they share these key
// rules instead of drifting into two sets.
type textField struct {
	value  []rune
	cursor int
}

func newTextField(defaultValue string) *textField {
	value := []rune(defaultValue)
	return &textField{value: value, cursor: len(value)}
}

func (f *textField) runes() []rune { return f.value }

// text is what the field hands over: the user's own paste, trimmed because a
// terminal adds spaces and a browser's copy can carry a newline.
func (f *textField) text() string { return strings.TrimSpace(string(f.value)) }

// edit applies one editing key at the caret and reports whether the key was
// one. A mouse selection is taken here, where the field's layout is the one the
// selection was drawn on, and replaces the caret for this key.
func (f *textField) edit(s *rawSelector, key parsedKey, panel func() slashPanel) bool {
	sel := s.fieldSelection(key.kind, panel(), f.value)
	cut := sel != nil
	if cut {
		f.value = deleteRuneRange(f.value, sel[0], sel[1])
		f.cursor = sel[0]
	}
	switch key.kind {
	case rawKeyLeft:
		if f.cursor > 0 {
			f.cursor--
		}
	case rawKeyRight:
		if f.cursor < len(f.value) {
			f.cursor++
		}
	case rawKeyBackspace:
		if !cut {
			f.value, f.cursor, _ = deleteRuneBeforeCursor(f.value, f.cursor)
		}
	case rawKeyDelete:
		if !cut {
			f.value, f.cursor, _ = deleteRuneAfterCursor(f.value, f.cursor)
		}
	case rawKeyPaste:
		f.value, f.cursor = insertRunesAtCursor(f.value, f.cursor, []rune(key.text))
	case rawKeyRune:
		f.value, f.cursor = insertRunesAtCursor(f.value, f.cursor, []rune{key.r})
	case rawKeySpace:
		f.value, f.cursor = insertRunesAtCursor(f.value, f.cursor, []rune{' '})
	default:
		return false
	}
	return true
}

// withCaretPlacer installs the caret hook for the duration of one modal and
// returns the restore for its defer. Nested modals stack, so the previous
// owner's hook is put back rather than dropped.
func (s *rawSelector) withCaretPlacer(place func(line, col int)) func() {
	previous := s.placeCaret
	s.placeCaret = place
	return func() { s.placeCaret = previous }
}

// setOverlayComposer installs the selector's rendered lines as the viewport's
// composer block (with a separator rule above). No-op outside viewport mode.
func (s *rawSelector) setOverlayComposer(lines []string, cursorRow, cursorCol int) {
	if !s.inViewportOverlay() {
		return
	}
	s.renderer.SetOverlayComposer(lines, cursorRow, cursorCol)
}

// setOverlayComposerAt is the variant used for renders that follow a decision
// key: it installs the lines, starts the overlay at row top (overlayScrollToEdge
// pins the end, keeping the option rows visible under a body taller than the
// overlay area) and keeps the selection rows [focusStart, focusEnd) on screen.
// No-op outside viewport mode.
func (s *rawSelector) setOverlayComposerAt(lines []string, cursorRow, cursorCol, top, focusStart, focusEnd int) {
	if !s.inViewportOverlay() {
		return
	}
	s.renderer.SetOverlayComposerAt(lines, cursorRow, cursorCol, top, focusStart, focusEnd)
}

// setSoftWrappingOverlayComposer is the long-form text variant used by
// user_interaction. The renderer retains logical rows and reflows them at the
// current terminal width, including after resize events. top and the focus
// range are setOverlayComposerAt's, the focus counted in logical lines.
func (s *rawSelector) setSoftWrappingOverlayComposer(lines []string, cursorRow, cursorCol, top int, focus softWrapFocus) {
	if !s.inViewportOverlay() {
		return
	}
	s.renderer.SetSoftWrappingOverlayComposer(lines, cursorRow, cursorCol, top, focus)
}

// resetOverlayViewportState clears per-overlay viewport state that can linger
// across modal opens (for example wheel-scrolled overlay offset). Call this
// exactly once when a fresh modal/picker opens, before its first render.
func (s *rawSelector) resetOverlayViewportState() {
	if !s.inViewportOverlay() {
		return
	}
	s.renderer.ResetOverlayScroll()
}

// discardPreOpenInput clears bytes that were already waiting for a newly opened
// modal before it could take exclusive ownership of stdin. It must only be used
// after tryAcquireComposerInput succeeds and before the modal's first render:
// keys entered after that render remain normal modal input.
//
// The raw input reader and readKey both use stdinReadMu, so hold it while
// draining to prevent an overlapping fd read. drainImmediatelyAvailableInput
// consumes queued escape sequences as raw bytes, allowing a short grace window
// for a burst's tail so a partial CSI cannot leak into the new modal.
func (s *rawSelector) discardPreOpenInput() {
	if s == nil || s.in == nil || !s.inViewportOverlay() {
		return
	}
	if !s.modalReadsTerminalDirectly() {
		// The background reader owns the fd here and hands its bytes over
		// through the pending queue: the pre-open bytes are whatever it has
		// already queued, and draining the fd instead would race its read.
		takePendingTerminalInput()
		return
	}
	stdinReadMu.Lock()
	defer stdinReadMu.Unlock()
	// Even where the modal reads the fd itself, the background reader may have
	// already taken pre-open bytes off the fd before reaching its pause check
	// and handed them to this modal through pendingTerminalInput. Drop both
	// stores, or a pre-open Esc (such as one pressed to leave a subagent view)
	// cancels a question the user has not even seen yet.
	takePendingTerminalInput()
	drainImmediatelyAvailableInput(s.in)
}

// acquireComposerInput pauses the shared input reader (so the selector owns the
// fd) and marks the renderer for composer-overlay render without clearing the
// screen or suppressing the transcript. The returned closure restores the normal
// composer + input reader on exit.
//
// stdinReadMu is acquired before setting the pause flag so any in-flight
// background Read() on the terminal fd completes first. After releasing it
// the inner reader goroutine checks the pause flag before starting its next
// read, so readKey() (which also holds stdinReadMu around each Read()) never
// races the background reader on the same fd.
func (s *rawSelector) acquireComposerInput() (func(), error) {
	// A new prompt starts its page from the top.
	s.pageTop = 0
	release, ok := s.tryAcquireComposerInput()
	if !ok {
		// Another modal (e.g. an approval overlay opened by the agent
		// goroutine during an active run) holds stdinReadMu.  Return an
		// error so the caller can surface a message instead of deadlocking
		// (as the old blocking Lock did) or crashing (as the old panic did).
		return func() {}, errStdinBusy
	}
	return release, nil
}

// tryAcquireComposerInput is like acquireComposerInput but returns false
// when another modal (e.g. a selector opened by a slash command during an
// active run) already holds stdinReadMu via its readKey(). Callers that
// can be invoked from a different goroutine than the outer modal
// (approvalOverlay, questionOverlay) must use this and cancel themselves
// when ok==false instead of calling readKey() and deadlocking.
func (s *rawSelector) tryAcquireComposerInput() (func(), bool) {
	releaseReader, ok := s.pauseSharedInput()
	if !ok {
		return func() {}, false
	}
	if s.composer != nil {
		s.composer.BeginComposerOverlay()
	}
	return func() {
		if s.composer != nil {
			s.composer.EndOverlay()
		}
		releaseReader()
	}, true
}

// pauseSharedInput takes exclusive ownership of the terminal fd for a caller
// that draws no overlay of its own: it pauses the shared input reader and waits
// for it to acknowledge, so this caller's reads cannot race it. The returned
// closure resumes the reader. ok is false when another modal already owns it.
func (s *rawSelector) pauseSharedInput() (func(), bool) {
	// Another modal owns the input: refuse. The pause depth is the ownership
	// signal — a modal holds the terminal for its whole lifetime, not just
	// while a read is in flight, so the gaps between key reads are not a
	// window in which a second modal may take it. The terminal fd itself is
	// not the signal: the background reader holds it for as long as it waits
	// for input on a platform that cannot gate reads, and a reader waiting
	// for input is not a dialog the person has to complete.
	if modalOwnsTerminalInput() {
		return func() {}, false
	}
	acquireInteractiveInputPause()
	if canGateTerminalReads {
		// Wait for the inner goroutine to acknowledge the pause, retrying with
		// a doubling timeout when the viewport-mode input pipeline is active.
		// The inner goroutine normally responds within 2 ms, but when the
		// middle-goroutine pipeline is congested it may take longer.  Outside
		// of viewport mode (tests, non-TTY) there is no background reader, so
		// we skip the retry and rely on the original 50 ms timeout.
		pauseInteractiveInputReadAndWait(50 * time.Millisecond)
		if s.inViewportOverlay() {
			deadline := time.Now().Add(2 * time.Second)
			limit := 100 * time.Millisecond
			for time.Now().Before(deadline) && interactiveInputPaused.Load() && !interactiveInputPausedAck.Load() {
				pauseInteractiveInputReadAndWait(limit)
				limit *= 2
				if limit > 200*time.Millisecond {
					limit = 200 * time.Millisecond
				}
			}
		}
	}
	if s.modalReadsTerminalDirectly() {
		// Re-acquire stdinReadMu to drain any read that started before the inner
		// goroutine reached its pause check. By the time we unlock, the inner
		// goroutine is either in its pause loop (not holding the lock) or it has
		// just finished a read and is now acknowledging — in either case the next
		// readKey() call has exclusive access to stdin.
		stdinReadMu.Lock()
		stdinReadMu.Unlock()
	}
	return func() { releaseInteractiveInputPause() }, true
}

// waitForComposerInput queues this overlay behind whichever surface owns the
// input instead of declining the request. The holder is a user-facing surface
// — a selector, another approval — that never waits on the agent, so the
// queue cannot deadlock: the holder closes on its own or the user closes it,
// and the approval takes over the moment the input frees. Approvals take the
// input one at a time, in turn. Waiting ends when the input is acquired (true)
// or the request's context is cancelled (false); while it lasts, the renderer
// shows how many approvals are waiting under whatever holds the input.
func (o *approvalOverlay) waitForComposerInput() (func(), bool) {
	return waitForComposerInput(o.ctx, o.rs)
}

func (o *questionOverlay) waitForComposerInput() (func(), bool) {
	return waitForComposerInput(o.ctx, o.rs)
}

// approvalTurn is held by the one approval or question that owns the input.
var approvalTurn = make(chan struct{}, 1)

// approvalQueueDepth counts approvals and questions waiting for the input.
var approvalQueueDepth atomic.Int64

func waitForComposerInput(ctx context.Context, rs *rawSelector) (func(), bool) {
	noop := func() {}
	queued := false
	enqueue := func() {
		if !queued {
			queued = true
			noteApprovalQueue(rs, approvalQueueDepth.Add(1))
		}
	}
	defer func() {
		if queued {
			noteApprovalQueue(rs, approvalQueueDepth.Add(-1))
		}
	}()
	select {
	case approvalTurn <- struct{}{}:
	default:
		enqueue()
		select {
		case approvalTurn <- struct{}{}:
		case <-ctx.Done():
			return noop, false
		}
	}
	for {
		// The pause depth is the ownership signal: a modal holds the input for
		// its whole Run, not just during each raw read, so a nonzero depth
		// means another surface owns it even in the gaps between key reads,
		// and trying to acquire in those gaps would steal it.
		if interactiveInputPauseDepth.Load() == 0 {
			if release, acquired := rs.tryAcquireComposerInput(); acquired {
				return func() {
					release()
					<-approvalTurn
				}, true
			}
		}
		enqueue()
		select {
		case <-ctx.Done():
			<-approvalTurn
			return noop, false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// noteApprovalQueue shows the waiting count under whatever overlay holds the
// input; zero clears it.
func noteApprovalQueue(rs *rawSelector, n int64) {
	if rs == nil || rs.renderer == nil {
		return
	}
	rs.renderer.SetOverlayNote(pendingApprovalNote(n))
}

func pendingApprovalNote(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return "1 approval waiting — it opens when this closes"
	default:
		return fmt.Sprintf("%d approvals waiting — the next opens when this closes", n)
	}
}

// --- key parsing ---

type rawKey int

const (
	rawKeyNone rawKey = iota
	rawKeyUp
	rawKeyDown
	rawKeyLeft
	rawKeyRight
	rawKeyPageUp
	rawKeyPageDown
	rawKeyHome
	rawKeyEnd
	rawKeyEnter
	rawKeyNewline
	rawKeyEscape
	rawKeyCtrlC
	rawKeyCtrlE
	// rawKeyCtrlA, rawKeyCtrlD and rawKeyCtrlU are the /config footer
	// actions' keys (plan 326 D1): Ctrl+A adds and Ctrl+D removes — both
	// reserved from the filter, so they fire even while one is active — and
	// Ctrl+U carries the edit view's Default. rawKeyCtrlS saves the /memories
	// panel's editor (plan 587). No other modal reads them.
	rawKeyCtrlA
	rawKeyCtrlD
	rawKeyCtrlU
	rawKeyCtrlS
	rawKeyBackspace
	rawKeyDelete // forward delete: an Apple fn+Delete or a PC's Delete (ESC[3~)
	rawKeyTab
	rawKeySpace
	rawKeyShiftTab
	rawKeyMouse
	rawKeyPaste
	rawKeyRune
)

type parsedKey struct {
	kind  rawKey
	r     rune
	text  string
	mouse sgrMouseEvent
}

func (s *rawSelector) readKey() (parsedKey, error) {
	return s.readKeyWithMode(false)
}

// readModalByte reads one byte of the modal's input.
//
// Where the modal owns the terminal fd it reads the fd itself: the bytes
// already queued (a key handed back after a bare Esc, the startup theme
// probe's byte) come first, then the fd. Where the background reader owns
// the fd — a platform that cannot gate terminal reads — the modal takes the
// bytes the reader hands over through the pending queue instead, because the
// reader is parked in a read it cannot cancel and would otherwise take the
// keys the modal is waiting for.
func (s *rawSelector) readModalByte() (byte, error) {
	if !s.modalReadsTerminalDirectly() {
		b, ok := waitForPendingTerminalInputByte(0)
		if !ok {
			return 0, io.EOF
		}
		return b, nil
	}
	if queued, ok := takePendingTerminalInputByte(); ok {
		return queued, nil
	}
	buf := make([]byte, 1)
	if _, err := s.in.Read(buf); err != nil {
		return 0, err
	}
	return buf[0], nil
}

// readModalByteWithin reads one byte of the modal's input, waiting at most d
// for it to arrive. It reports false when nothing arrived in time.
func (s *rawSelector) readModalByteWithin(d time.Duration) (byte, bool, error) {
	if !s.modalReadsTerminalDirectly() {
		b, ok := waitForPendingTerminalInputByte(d)
		if !ok {
			return 0, false, nil
		}
		return b, true, nil
	}
	// readModalByte takes pendingTerminalInput before the fd, so the timed
	// read must follow the same order. Polling only the fd used to miss the
	// rest of an escape sequence sitting in the queue (its ESC was popped
	// from the queue, its tail was not on the fd) and report a window focus
	// report or arrow key as a bare Esc that cancels a question. Poll in short
	// slices until d elapses so bytes queued while waiting are seen too.
	deadline := time.Now().Add(d)
	for {
		if b, ok := takePendingTerminalInputByte(); ok {
			return b, true, nil
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, false, nil
		}
		waitMs := int(remaining / time.Millisecond)
		if remaining%time.Millisecond != 0 {
			waitMs++
		}
		if waitMs > 5 {
			waitMs = 5
		}
		readable, err := pollReadableInputFD(int(s.in.Fd()), waitMs)
		if err != nil {
			return 0, false, err
		}
		if !readable {
			continue
		}
		// A byte queued while poll slept is older than what is on the fd now:
		// take it first, exactly as readModalByte would.
		if b, ok := takePendingTerminalInputByte(); ok {
			return b, true, nil
		}
		buf := make([]byte, 1)
		n, err := s.in.Read(buf)
		if err != nil {
			return 0, false, err
		}
		if n == 0 {
			return 0, false, nil
		}
		return buf[0], true, nil
	}
}

// pushBackModalInputByte puts a byte read one ahead back at the front of the
// modal's byte stream, so it stays ahead of both later queued bytes and the fd.
func pushBackModalInputByte(b byte) {
	pendingTerminalInputMu.Lock()
	pendingTerminalInput = append([]byte{b}, pendingTerminalInput...)
	pendingTerminalInputMu.Unlock()
	signalPendingTerminalInput()
}

func (s *rawSelector) readKeyWithMode(multiline bool) (parsedKey, error) {
	// Hold stdinReadMu for the entire call so follow-up reads for escape
	// sequences and UTF-8 continuation bytes are also serialised against
	// the background reader goroutine. All callers of readKey run inside
	// a modal overlay that has already paused the background reader via
	// acquireComposerInput, so the mutex is uncontended. A modal that does
	// not read the terminal fd itself takes its bytes from the pending queue
	// instead, and must not take the mutex: the background reader holds it
	// for as long as it waits for input there.
	if s.modalReadsTerminalDirectly() {
		stdinReadMu.Lock()
		defer stdinReadMu.Unlock()
	}

	b, err := s.readModalByte()
	if err != nil {
		return parsedKey{}, err
	}

	switch b {
	case 0x03:
		if s.inViewportOverlay() && s.renderer.CopySelectionForCtrlC() {
			// With text selected Ctrl+C copies it and does nothing else: the
			// modal is not dismissed and sees no key at all.
			return parsedKey{kind: rawKeyNone}, nil
		}
		return parsedKey{kind: rawKeyCtrlC}, nil
	case 0x05:
		return parsedKey{kind: rawKeyCtrlE}, nil
	case 0x01:
		return parsedKey{kind: rawKeyCtrlA}, nil
	case 0x04:
		return parsedKey{kind: rawKeyCtrlD}, nil
	case 0x15:
		return parsedKey{kind: rawKeyCtrlU}, nil
	case 0x13:
		return parsedKey{kind: rawKeyCtrlS}, nil
	case 0x1b:
		// Check if more bytes follow within a short window (50ms).
		// In a real terminal, escape sequences arrive as a burst; bare Esc
		// has no follow-up. On a pipe, data is immediately available.
		next, ok, err := s.readModalByteWithin(50 * time.Millisecond)
		if err != nil || !ok {
			return parsedKey{kind: rawKeyEscape}, nil
		}
		if next != '[' && next != 'O' {
			if multiline && (next == '\r' || next == '\n') {
				return parsedKey{kind: rawKeyNewline}, nil
			}
			// Not part of a sequence: it is the next keypress, read one chunk
			// early. Hand it back to the front of this modal's stream instead
			// of dropping it or moving it behind bytes queued after it.
			pushBackModalInputByte(next)
			return parsedKey{kind: rawKeyEscape}, nil
		}
		// SGR mouse report: ESC [ < Cb ; Cx ; Cy (M|m). Read until the M/m
		// terminator rather than the A-Z/~ terminator the arrow-key loop below
		// expects — a release ('m') would otherwise never terminate that loop.
		if next == '[' {
			peek, perr := s.readModalByte()
			if perr != nil {
				return parsedKey{kind: rawKeyEscape}, nil
			}
			if peek == '<' {
				seq := []byte{'[', '<'}
				for {
					tb, terr := s.readModalByte()
					if terr != nil {
						return parsedKey{kind: rawKeyNone}, nil
					}
					seq = append(seq, tb)
					if tb == 'M' || tb == 'm' {
						full := append([]byte{0x1b}, seq...)
						if mev, ok := parseSGRMouse(full); ok {
							return parsedKey{kind: rawKeyMouse, mouse: mev}, nil
						}
						return parsedKey{kind: rawKeyNone}, nil
					}
					if len(seq) > 32 {
						return parsedKey{kind: rawKeyNone}, nil
					}
				}
			}
			// Not a mouse report — fall through with the byte we peeked already
			// part of the sequence.
			seq := []byte{next, peek}
			return s.readEscapeTail(seq)
		}
		// Read until we get a terminator (A-Z or ~)
		seq := []byte{next}
		return s.readEscapeTail(seq)
	case '\r':
		return parsedKey{kind: rawKeyEnter}, nil
	case '\n':
		if multiline {
			return parsedKey{kind: rawKeyNewline}, nil
		}
		return parsedKey{kind: rawKeyEnter}, nil
	case 0x7f, 0x08:
		return parsedKey{kind: rawKeyBackspace}, nil
	case '\t':
		return parsedKey{kind: rawKeyTab}, nil
	case ' ':
		return parsedKey{kind: rawKeySpace}, nil
	}

	if b < 0x20 {
		return parsedKey{kind: rawKeyNone}, nil
	}

	// UTF-8: accumulate multi-byte rune
	pending := []byte{b}
	for !utf8.FullRune(pending) {
		extra, err := s.readModalByte()
		if err != nil {
			return parsedKey{kind: rawKeyNone}, nil
		}
		pending = append(pending, extra)
		if len(pending) > 4 {
			return parsedKey{kind: rawKeyNone}, nil
		}
	}
	r, size := utf8.DecodeRune(pending)
	if r == utf8.RuneError && size == 1 {
		return parsedKey{kind: rawKeyNone}, nil
	}
	return parsedKey{kind: rawKeyRune, r: r}, nil
}

// readEscapeTail consumes a CSI/SS3 escape sequence body (seq already holds the
// bytes after ESC) up to its A-Z or '~' terminator and maps it to a navigation
// key. Returns rawKeyNone for sequences it does not recognize.
func (s *rawSelector) readEscapeTail(seq []byte) (parsedKey, error) {
	for {
		// Terminator may already be present (caller pre-read bytes).
		if n := len(seq); n > 0 {
			c := seq[n-1]
			// 'u' ends a CSI-u key report: Cmd+C arrives this way (see
			// keyReportCopyKey), and nowhere else in a modal does it mean a key.
			if (c >= 'A' && c <= 'Z') || c == '~' || c == 'u' {
				if string(seq) == "[200~" {
					return s.readBracketedPaste()
				}
				if kind := keyReportCopyKey(append([]byte{0x1b}, seq...)); kind != notCopyKey {
					// Cmd+C copies a selection and is nothing else; Ctrl+C is
					// Ctrl+C unless a selection is what it would copy.
					if s.inViewportOverlay() && s.renderer.CopySelectionForCtrlC() {
						return parsedKey{kind: rawKeyNone}, nil
					}
					if kind == copyKeyCtrl {
						return parsedKey{kind: rawKeyCtrlC}, nil
					}
					return parsedKey{kind: rawKeyNone}, nil
				}
				return mapEscapeSeq(seq), nil
			}
		}
		tb, terr := s.readModalByte()
		if terr != nil {
			return parsedKey{kind: rawKeyEscape}, nil
		}
		seq = append(seq, tb)
		if len(seq) > 32 {
			return parsedKey{kind: rawKeyNone}, nil
		}
	}
}

func (s *rawSelector) readBracketedPaste() (parsedKey, error) {
	end := []byte{0x1b, '[', '2', '0', '1', '~'}
	var content []byte
	for {
		b, err := s.readModalByte()
		if err != nil {
			return parsedKey{}, err
		}
		content = append(content, b)
		if bytes.HasSuffix(content, end) {
			content = content[:len(content)-len(end)]
			return parsedKey{kind: rawKeyPaste, text: sanitizeTerminalInputText(string(content))}, nil
		}
	}
}

func mapEscapeSeq(seq []byte) parsedKey {
	if len(seq) == 0 {
		return parsedKey{kind: rawKeyNone}
	}
	c := seq[len(seq)-1]
	switch c {
	case 'A':
		return parsedKey{kind: rawKeyUp}
	case 'B':
		return parsedKey{kind: rawKeyDown}
	case 'C':
		return parsedKey{kind: rawKeyRight}
	case 'D':
		return parsedKey{kind: rawKeyLeft}
	case 'Z':
		return parsedKey{kind: rawKeyShiftTab}
	case 'H':
		return parsedKey{kind: rawKeyHome}
	case 'F':
		return parsedKey{kind: rawKeyEnd}
	case '~':
		switch string(seq) {
		case "[1~", "[7~":
			return parsedKey{kind: rawKeyHome}
		case "[4~", "[8~":
			return parsedKey{kind: rawKeyEnd}
		case "[5~":
			return parsedKey{kind: rawKeyPageUp}
		case "[6~":
			return parsedKey{kind: rawKeyPageDown}
		case "[3~":
			return parsedKey{kind: rawKeyDelete}
		}
	}
	return parsedKey{kind: rawKeyNone}
}

// --- terminal size ---

func (s *rawSelector) termSize() (width, height int) {
	// Check for test-injected forced dimensions first
	if forcedTermWidth > 0 || forcedTermHeight > 0 {
		w, h := forcedTermWidth, forcedTermHeight
		if w <= 0 {
			w = 80
		}
		if h <= 0 {
			h = 24
		}
		return w, h
	}
	if s.in != nil {
		w, h, err := term.GetSize(int(s.in.Fd()))
		if err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	fds := []int{int(os.Stdout.Fd()), int(os.Stderr.Fd())}
	for _, fd := range fds {
		w, h, err := term.GetSize(fd)
		if err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
}

// --- rendering ---

const (
	selectorFilterStyle = "\x1b[33m" // yellow — a prompt's label outside the viewport
	selectorResetStyle  = "\x1b[0m"
)

// Picker glyphs: the cursor on the selected row and the check boxes of a
// multi-select.
const (
	selectorCursorGlyph    = ">"
	selectorCheckedGlyph   = "●"
	selectorUncheckedGlyph = "○"
)

// keyEditsTextField reports whether a key changes a text field's contents, and
// so is one the field's selection must be applied to rather than dropped for.
func keyEditsTextField(k rawKey) bool {
	switch k {
	case rawKeyBackspace, rawKeyDelete, rawKeyRune, rawKeyPaste, rawKeySpace:
		return true
	}
	return false
}

// fieldSelection takes the part of a panel's field the mouse selection covers,
// for the edit key that is about to run, and consumes that selection: the range
// is returned, the painted anchors are dropped. A key that does not edit the
// field drops the selection without returning a range, because the anchors are
// columns of the rows as they were painted and any other edit makes them
// address other characters.
//
// A selection that reaches past the field's bar is clamped to it, so a drag that
// started in the panel's head or ran on into the list still deletes the field's
// part of it. Every row of the bar — the padded rows as well as the text's —
// is measured in the text row's columns, so a drag that starts on the bar's top
// row begins at the cell it started on. runes is the field's own buffer — the
// same slice the field's click mapping measures against, which for a secret
// field is the unmasked value (the row paints dots, but the rune count and the
// caret math are the value's own). The field's rows are the panel's own row
// indices, which for a panel overlay equal the logical lines OverlaySelection
// reports (the panel path's row refs are the identity, reducer.go's
// vpOverlayRefs build in paintViewportLocked).
func (s *rawSelector) fieldSelection(k rawKey, p slashPanel, runes []rune) *[2]int {
	switch {
	case k == rawKeyMouse || k == rawKeyNone:
		return nil
	case !keyEditsTextField(k):
		s.clearViewportSelection()
		return nil
	}
	if p.field == nil || !s.inViewportOverlay() {
		return nil
	}
	startLine, startCol, endLine, endCol, ok := s.renderer.OverlaySelection()
	if !ok {
		return nil
	}
	first, last := p.fieldBar(s.panelWidth(), s.panelRows())
	if first < 0 || startLine > last || endLine < first {
		return nil
	}
	start, end, ok := s.fieldRange(p, runes, startLine, startCol, endLine, endCol)
	if !ok {
		// A selection that covers no rune (a drag inside one wide rune, say) is
		// still this key's: drop the anchors, so the next edit cannot remap them
		// onto text this one changed.
		s.clearViewportSelection()
		return nil
	}
	// Taken, not kept: the range now belongs to the field, and the painted
	// anchors must not survive this keystroke — a second Backspace would map
	// them onto the text this edit is about to shorten.
	s.clearViewportSelection()
	return &[2]int{start, end}
}

// fieldRange is the part of a panel field's runes an overlay selection covers;
// ok is false when it covers none of them.
func (s *rawSelector) fieldRange(p slashPanel, runes []rune, startLine, startCol, endLine, endCol int) (start, end int, ok bool) {
	if p.field == nil {
		return 0, 0, false
	}
	first, last := p.fieldBar(s.panelWidth(), s.panelRows())
	if first < 0 || startLine > last || endLine < first {
		return 0, 0, false
	}
	textCol := p.field.textCol()
	start, end = 0, len(runes)
	if startLine >= first {
		start = caretIndexForClick(runes, textCol, startCol)
	}
	if endLine <= last {
		end = selectionEndIndexForClick(runes, textCol, endCol)
	}
	return start, end, end > start
}

// withFieldProbe tells the renderer, for the duration of one modal, which
// selections the modal's field would take, so a drag over the field is left
// off the clipboard (selectionIsEditTargetLocked). It returns the restore for
// the modal's defer; nested modals stack. The renderer calls takes with its
// lock held, so takes reads only the modal's state.
func (s *rawSelector) withFieldProbe(takes func(startLine, startCol, endLine, endCol int) bool) func() {
	if !s.inViewportOverlay() {
		return func() {}
	}
	previous := s.renderer.SwapOverlayFieldProbe(takes)
	return func() { s.renderer.SwapOverlayFieldProbe(previous) }
}

// withPanelFieldProbe is withFieldProbe for a panel's field: panel and runes
// give the panel as it is drawn and the field's text when the selection ends.
func (s *rawSelector) withPanelFieldProbe(panel func() slashPanel, runes func() []rune) func() {
	return s.withFieldProbe(func(startLine, startCol, endLine, endCol int) bool {
		_, _, ok := s.fieldRange(panel(), runes(), startLine, startCol, endLine, endCol)
		return ok
	})
}

// clearViewportSelection drops the app-level text selection a modal is done
// with, leaving the transcript's own selection alone: a modal only ever owns
// the selection it can act on.
func (s *rawSelector) clearViewportSelection() {
	if s.inViewportOverlay() {
		s.renderer.ViewportSelectClear()
	}
}

// filterField is the editable filter a picker shows next to its label: the
// text plus the caret position inside it. Typing, backspace, the arrow keys and
// a mouse click all act at the caret, which is why the pickers keep one instead
// of appending to a bare string.
type filterField struct {
	text   string
	cursor int // rune offset into text
	// selection is the rune range a mouse selection covers in this filter, set
	// by the picker's key loop before the key is handled (fieldSelection) and
	// cleared by the edit that consumes it.
	selection *[2]int
}

func (f *filterField) runes() []rune { return []rune(f.text) }

// cutSelection deletes the selected part of the filter, reporting whether the
// text changed so the caller re-filters.
func (f *filterField) cutSelection() bool {
	if f.selection == nil {
		return false
	}
	start, end := f.selection[0], f.selection[1]
	f.selection = nil
	runes := f.runes()
	if end <= start || start >= len(runes) {
		return false
	}
	f.text = string(deleteRuneRange(runes, start, end))
	f.cursor = start
	return true
}

func (f *filterField) insert(text string) {
	if text == "" {
		return
	}
	f.cutSelection()
	runes, cursor := insertRunesAtCursor(f.runes(), f.cursor, []rune(text))
	f.text, f.cursor = string(runes), cursor
}

// backspace deletes the rune before the caret and reports whether anything was
// deleted, so the caller re-filters only when the query actually changed. A
// selection replaces the caret: deleting it is this key's whole edit.
func (f *filterField) backspace() bool {
	if f.cutSelection() {
		return true
	}
	runes, cursor, deleted := deleteRuneBeforeCursor(f.runes(), f.cursor)
	if !deleted {
		return false
	}
	f.text, f.cursor = string(runes), cursor
	return true
}

// deleteForward removes the rune under the caret, reporting whether anything
// was deleted. A selection replaces the caret, so deleting it is this key's
// whole edit — the mirror of backspace.
func (f *filterField) deleteForward() bool {
	if f.cutSelection() {
		return true
	}
	runes, cursor, deleted := deleteRuneAfterCursor(f.runes(), f.cursor)
	if !deleted {
		return false
	}
	f.text, f.cursor = string(runes), cursor
	return true
}

func (f *filterField) move(delta int) {
	f.cursor = composerCursorClampRunes(f.runes(), f.cursor+delta)
}

func (f *filterField) moveTo(cursor int) {
	f.cursor = composerCursorClampRunes(f.runes(), cursor)
}

// placeCaretAt moves the caret onto the text cell a click at display column col
// landed on, measured against the label that precedes the filter on the row.
func (f *filterField) placeCaretAt(prefixWidth, col int) {
	f.cursor = caretIndexForClick(f.runes(), prefixWidth, col)
}

// pickerFilterMinRows is how many rows a picker must offer before it shows a
// filter: a list this short is read at a glance, and a filter over it is a
// field to ignore. The count is of the rows the picker opens with, so the
// filter does not vanish as the user narrows the list.
const pickerFilterMinRows = 8

// pickerShowsFilter reports whether a picker of rows selectable rows shows its
// filter.
func pickerShowsFilter(rows int) bool { return rows >= pickerFilterMinRows }

// editsFilter reports whether a key does nothing but edit a picker's filter,
// which a picker without one ignores.
func editsFilter(k rawKey) bool {
	switch k {
	case rawKeyBackspace, rawKeyDelete, rawKeyLeft, rawKeyRight, rawKeyHome, rawKeyEnd, rawKeyPaste, rawKeyRune:
		return true
	}
	return false
}

// navigatePicker moves the keyboard through a picker made of a filter field
// above count rows, for ↑ (delta < 0) or ↓ (delta > 0). ↓ from the filter drops
// onto the first row; ↑ from the first row climbs back to the filter; anywhere
// else the cursor steps within the rows and stops at their ends. inFilter is
// where the keyboard is, and a picker opens with it on the rows (false). A
// picker with no filter (hasFilter false) keeps the keyboard on its rows.
func navigatePicker(inFilter *bool, cursor *int, count, delta int, hasFilter bool) {
	switch {
	case *inFilter:
		if delta > 0 && count > 0 {
			*inFilter, *cursor = false, 0
		}
	case delta < 0 && *cursor <= 0 && hasFilter:
		*inFilter, *cursor = true, 0
	default:
		*cursor = clampInt(*cursor+delta, 0, maxInt(0, count-1))
	}
}

// pickerField is the filter as a panel's field, its caret shown only while the
// keyboard is in it.
func (f *filterField) pickerField(inFilter bool) *panelField {
	field := f.panelField()
	field.blurred = !inFilter
	return field
}

type selectState struct {
	options     []string
	filtered    []int // indices into options
	cursor      int   // index into filtered
	filter      filterField
	inFilter    bool // the keyboard is in the filter, not on the rows
	noFilter    bool // too few rows to need a filter: none is shown
	label       string
	esc         string // what Esc does, for the key hint
	multiSelect bool
	selected    map[int]bool // indices into options (for multi-select)
}

func (st *selectState) applyFilter() {
	query := strings.ToLower(strings.TrimSpace(st.filter.text))
	st.filtered = st.filtered[:0]
	ranks := make(map[int]int, len(st.options))
	for i, opt := range st.options {
		if rank := pickerMatchRank(opt, "", query); rank >= 0 {
			st.filtered = append(st.filtered, i)
			ranks[i] = rank
		}
	}
	sort.SliceStable(st.filtered, func(a, b int) bool { return ranks[st.filtered[a]] < ranks[st.filtered[b]] })
	// Reset the cursor to the first matching option so the selection arrow
	// is always on the first item after a filter change. Without this the
	// cursor stays at its old (possibly off-list) index and is merely
	// clamped, leaving the arrow on a non-first option.
	st.cursor = 0
}

func (s *rawSelector) renderSelect(st *selectState) {
	s.showPanel(st.panel())
}

// panel lays the picker out as a slash panel: the label and the filter in the
// head, one row per matching option — the > on the focused one while the
// keyboard is on the rows, the filter's caret while it is in the filter, a
// check box before each in a multi-select — and the keys.
func (st *selectState) panel() slashPanel {
	b := newPanelBuilder()
	b.unmarked = st.inFilter
	pickerHead(b, st.label)
	for vi, optIdx := range st.filtered {
		lead := ""
		if st.multiSelect {
			lead = selectorUncheckedGlyph + " "
			if st.selected[optIdx] {
				lead = selectorCheckedGlyph + " "
			}
		}
		b.selectable(vi == st.cursor, lead, st.options[optIdx])
	}
	if len(st.filtered) == 0 {
		b.text(panelIndent, "No matches", nil)
	}
	b.hint(selectFooterHint(st.multiSelect, st.esc))
	p := b.panel()
	if !st.noFilter {
		p.field = st.filter.pickerField(st.inFilter)
	}
	return p
}

// panelField is the filter as a panel's field.
func (f *filterField) panelField() *panelField {
	return &panelField{text: f.runes(), cursor: f.cursor, placeholder: "Type to filter", glyph: panelFilterGlyph}
}

// pickerHead puts a picker's label in its panel's head: the first line as the
// title, the lines after it as the subtitle.
func pickerHead(b *panelBuilder, label string) {
	lines := compactNonEmpty(strings.Split(strings.ReplaceAll(label, "\r", ""), "\n"))
	if len(lines) == 0 {
		return
	}
	b.title(lines[0])
	if len(lines) > 1 {
		b.subtitle(strings.Join(lines[1:], " "))
	}
}

func selectFooterHint(multi bool, esc string) string {
	if esc == "" {
		esc = "Esc to cancel"
	}
	if multi {
		return "↑/↓ to navigate Space to select Enter to confirm " + esc
	}
	return "↑/↓ to navigate Enter to confirm " + esc
}

// showPanel paints a selector's panel: pinned in the overlay area inside the
// viewport, or as a setup page outside it; either way a key always brings the
// selection into view.
func (s *rawSelector) showPanel(p slashPanel) {
	if s.standalone() {
		s.paintPage(p)
		return
	}
	if s.inViewportOverlay() {
		s.renderer.SetOverlayPanel(p, false, true)
	}
}

// panelWidth is the width the overlay area lays a panel out at.
func (s *rawSelector) panelWidth() int {
	width, _ := s.termSize()
	return maxInt(1, width-viewportRightPadding)
}

// panelRows is the height the overlay area lays a panel out at: the fixed
// height every slash panel takes, less the rule above it.
func (s *rawSelector) panelRows() int {
	_, height := s.termSize()
	return slashPanelHeight(height) - 1
}

// onFieldBar reports whether a click at line landed on the panel's field: any
// row of its bar, the padded rows around the text included.
func (s *rawSelector) onFieldBar(p slashPanel, line int) bool {
	first, last := p.fieldBar(s.panelWidth(), s.panelRows())
	return first >= 0 && line >= first && line <= last
}

// placeFieldCaret moves a panel field's caret onto the cell a click at line
// and col landed on, reporting whether the click was on the field's bar.
func (s *rawSelector) placeFieldCaret(p slashPanel, f *filterField, line, col int) bool {
	if !s.onFieldBar(p, line) {
		return false
	}
	f.placeCaretAt(p.field.textCol(), col)
	return true
}

// --- Select ---

func (s *rawSelector) Select(label string, options []string, defaultOption string) (string, bool, error) {
	if len(options) == 0 {
		return "", false, nil
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		return "", false, err
	}
	defer release()

	menuOptions, values := pickerOptions(options)
	if len(menuOptions) == 0 {
		return "", false, nil
	}

	st := &selectState{
		options:  menuOptions,
		filtered: make([]int, 0, len(menuOptions)),
		label:    label,
		esc:      s.escHint(),
		noFilter: !pickerShowsFilter(len(menuOptions)),
	}
	st.applyFilter()
	for i, optIdx := range st.filtered {
		if values[optIdx] == strings.TrimSpace(defaultOption) {
			st.cursor = i
			break
		}
	}
	// Honor defaultOption only for the initial open. Subsequent filter edits
	// still call applyFilter(), which resets the cursor to the first matching
	// option so type-to-filter behavior stays predictable.
	s.resetOverlayViewportState()

	s.renderSelect(st)
	defer s.withCaretPlacer(func(line, col int) {
		if s.placeFieldCaret(st.panel(), &st.filter, line, col) {
			st.inFilter = true
			s.renderSelect(st)
		}
	})()
	defer s.withPanelFieldProbe(func() slashPanel { return st.panel() }, func() []rune { return st.filter.runes() })()

	for {
		key, err := s.readKey()
		if err != nil {
			return "", false, err
		}
		st.filter.selection = s.fieldSelection(key.kind, st.panel(), st.filter.runes())
		if st.noFilter && editsFilter(key.kind) {
			continue
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			// Forward to the viewport's app-level text selection so overlay and
			// transcript text is selectable/copyable like the main turn.
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyUp:
			navigatePicker(&st.inFilter, &st.cursor, len(st.filtered), -1, !st.noFilter)
		case rawKeyDown:
			navigatePicker(&st.inFilter, &st.cursor, len(st.filtered), 1, !st.noFilter)
		case rawKeyEnter:
			if len(st.filtered) == 0 {
				return "", false, nil
			}
			return values[st.filtered[st.cursor]], true, nil
		case rawKeyEscape, rawKeyCtrlC:
			return "", false, s.dismissed(key.kind)
		case rawKeyBackspace:
			if !st.inFilter && st.filter.text == "" {
				continue
			}
			st.inFilter = true
			if st.filter.backspace() {
				st.applyFilter()
			}
		case rawKeyDelete:
			if !st.inFilter && st.filter.text == "" {
				continue
			}
			st.inFilter = true
			if st.filter.deleteForward() {
				st.applyFilter()
			}
		case rawKeyLeft:
			if !st.inFilter {
				continue
			}
			st.filter.move(-1)
		case rawKeyRight:
			if !st.inFilter {
				continue
			}
			st.filter.move(1)
		case rawKeyHome:
			if !st.inFilter {
				continue
			}
			st.filter.moveTo(0)
		case rawKeyEnd:
			if !st.inFilter {
				continue
			}
			st.filter.moveTo(len(st.filter.runes()))
		case rawKeyTab:
			// Tab does nothing in select
			continue
		case rawKeyPaste:
			st.inFilter = true
			st.filter.insert(strings.ReplaceAll(key.text, "\n", " "))
			st.applyFilter()
		case rawKeyRune:
			st.inFilter = true
			st.filter.insert(string(key.r))
			st.applyFilter()
		case rawKeySpace:
			if st.noFilter {
				continue
			}
			st.inFilter = true
			st.filter.insert(" ")
			st.applyFilter()
		}
		s.renderSelect(st)
	}
}

// --- ShowInfo ---

// ShowInfo paints a read-only report as a composer overlay and returns when the
// user dismisses it. It reuses the picker's machinery — the same input
// acquisition, the same bottom-pinned block, the same mouse forwarding — so the
// report is selectable and scrollable exactly like a picker, and the transcript
// stays visible above it. Body lines are handed over as logical rows and reflow
// at the current width, which matters here because a status line can be wider
// than the terminal.
func (s *rawSelector) ShowInfo(label string, body string) error {
	_, err := s.showInfoBlock(label, body, "")
	return err
}

// ConfirmInfo shows a report the user has to read before deciding, and asks
// for the decision in the same panel: Enter takes action, Esc declines. The
// key hint is pinned under the report, so both keys are on screen however
// long the report is; the report scrolls.
func (s *rawSelector) ConfirmInfo(label string, body string, action string) (bool, error) {
	return s.showInfoBlock(label, body, action)
}

// showInfoBlock draws a report as a slash panel and waits for the key that
// closes it. With no action, Enter or Esc close it; with one,
// Enter takes the action (true) and Esc declines it. Keys typed before the
// block opened are dropped, so a report cannot be dismissed by a key the
// user pressed while waiting for it.
func (s *rawSelector) showInfoBlock(label string, body string, action string) (bool, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return false, err
	}
	defer release()
	s.resetOverlayViewportState()
	s.discardPreOpenInput()

	panel := infoPanel(label, body, action)
	render := func() { s.showPanel(panel) }
	scroll := s.scrollOverlay
	render()
	for {
		key, err := s.readKey()
		if err != nil {
			return false, err
		}
		switch key.kind {
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyEnter:
			return action != "", nil
		case rawKeyEscape, rawKeyCtrlC:
			return false, nil
		case rawKeyUp:
			scroll(-1)
		case rawKeyDown:
			scroll(1)
		case rawKeyPageUp:
			scroll(-10)
		case rawKeyPageDown:
			scroll(10)
		case rawKeyHome:
			scroll(-overlayScrollToEdge)
		case rawKeyEnd:
			scroll(overlayScrollToEdge)
		case rawKeyRune:
			if action == "" && (key.r == 'q' || key.r == 'Q') {
				return false, nil
			}
		}
		render()
	}
}

// scrollOverlay moves the panel body the surface is showing by delta rows: the
// setup page's own offset outside the viewport, the overlay's offset inside it.
func (s *rawSelector) scrollOverlay(delta int) {
	switch {
	case s.standalone():
		s.pageTop = max(0, s.pageTop+delta)
	case s.renderer != nil && s.inViewportOverlay():
		s.renderer.ViewportScrollOverlay(delta)
	}
}

// infoPanel lays a report out as a slash panel: the label in the head, the
// report as the body and the keys that close it — or, for a report that asks
// for a decision, the keys that take and decline its action.
func infoPanel(label string, body string, action string) slashPanel {
	b := newPanelBuilder()
	pickerHead(b, label)
	for _, row := range strings.Split(strings.TrimRight(strings.ReplaceAll(body, "\r\n", "\n"), "\n"), "\n") {
		b.body = append(b.body, panelReportLine(row))
	}
	if action != "" {
		b.hint("Enter to " + action + " Esc to cancel ↑/↓ PgUp/PgDn to scroll")
	} else {
		b.hint("↑/↓ PgUp/PgDn to scroll Enter or Esc to close")
	}
	return b.panel()
}

// panelReportLine is one line of a report, its indentation and list bullet
// kept as the lead its wrapped rows hang under.
func panelReportLine(row string) panelLine {
	if strings.TrimSpace(row) == "" {
		return panelLine{}
	}
	text := strings.TrimLeft(row, " ")
	lead := panelIndent + row[:len(row)-len(text)]
	for _, bullet := range []string{"· ", "↳ ", "• ", "- "} {
		if strings.HasPrefix(text, bullet) {
			lead += bullet
			text = text[len(bullet):]
			break
		}
	}
	return panelLine{lead: lead, text: text}
}

// --- MultiSelect ---

func (s *rawSelector) MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error) {
	if len(options) == 0 {
		return nil, false, nil
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		return nil, false, err
	}
	defer release()

	menuOptions, values := pickerOptions(options)
	if len(menuOptions) == 0 {
		return nil, false, nil
	}
	defaults := make(map[string]bool, len(defaultOptions))
	for _, opt := range defaultOptions {
		defaults[strings.TrimSpace(opt)] = true
	}
	selected := make(map[int]bool, len(defaults))
	for i, value := range values {
		if defaults[value] {
			selected[i] = true
		}
	}

	st := &selectState{
		options:     menuOptions,
		filtered:    make([]int, 0, len(menuOptions)),
		label:       label,
		esc:         s.escHint(),
		multiSelect: true,
		selected:    selected,
		noFilter:    !pickerShowsFilter(len(menuOptions)),
	}
	st.applyFilter()

	s.renderSelect(st)
	defer s.withCaretPlacer(func(line, col int) {
		if s.placeFieldCaret(st.panel(), &st.filter, line, col) {
			st.inFilter = true
			s.renderSelect(st)
		}
	})()
	defer s.withPanelFieldProbe(func() slashPanel { return st.panel() }, func() []rune { return st.filter.runes() })()

	for {
		key, err := s.readKey()
		if err != nil {
			return nil, false, err
		}
		st.filter.selection = s.fieldSelection(key.kind, st.panel(), st.filter.runes())
		if st.noFilter && editsFilter(key.kind) {
			continue
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyUp:
			navigatePicker(&st.inFilter, &st.cursor, len(st.filtered), -1, !st.noFilter)
		case rawKeyDown:
			navigatePicker(&st.inFilter, &st.cursor, len(st.filtered), 1, !st.noFilter)
		case rawKeyEnter:
			out := make([]string, 0, len(selected))
			// Preserve original order
			for i, value := range values {
				if selected[i] {
					out = append(out, value)
				}
			}
			return out, true, nil
		case rawKeyEscape, rawKeyCtrlC:
			return nil, false, s.dismissed(key.kind)
		case rawKeyBackspace:
			if !st.inFilter && st.filter.text == "" {
				continue
			}
			st.inFilter = true
			if st.filter.backspace() {
				st.applyFilter()
			}
		case rawKeyDelete:
			if !st.inFilter && st.filter.text == "" {
				continue
			}
			st.inFilter = true
			if st.filter.deleteForward() {
				st.applyFilter()
			}
		case rawKeyLeft:
			if !st.inFilter {
				continue
			}
			st.filter.move(-1)
		case rawKeyRight:
			if !st.inFilter {
				continue
			}
			st.filter.move(1)
		case rawKeyHome:
			if !st.inFilter {
				continue
			}
			st.filter.moveTo(0)
		case rawKeyEnd:
			if !st.inFilter {
				continue
			}
			st.filter.moveTo(len(st.filter.runes()))
		case rawKeySpace:
			// A space is text while the keyboard is in the filter, and the
			// toggle of the focused row while it is on the rows.
			if st.inFilter {
				st.filter.insert(" ")
				st.applyFilter()
			} else if len(st.filtered) > 0 {
				optIdx := st.filtered[st.cursor]
				if selected[optIdx] {
					delete(selected, optIdx)
				} else {
					selected[optIdx] = true
				}
			}
		case rawKeyTab:
			continue
		case rawKeyPaste:
			st.inFilter = true
			st.filter.insert(strings.ReplaceAll(key.text, "\n", " "))
			st.applyFilter()
		case rawKeyRune:
			st.inFilter = true
			st.filter.insert(string(key.r))
			st.applyFilter()
		}
		s.renderSelect(st)
	}
}

// --- Input ---

func (s *rawSelector) Input(label string, defaultValue string) (string, bool, error) {
	res, err := s.input(label, defaultValue, false, ActionOptions{})
	if err != nil || !res.OK {
		return "", false, err
	}
	return res.Text, true, nil
}

// Secret asks for a value that must not be shown, such as an API key: the
// field masks what is typed or pasted and shows only its last characters,
// enough to tell which key it is.
func (s *rawSelector) Secret(label string, defaultValue string) (string, bool, error) {
	res, err := s.input(label, defaultValue, true, ActionOptions{})
	if err != nil || !res.OK {
		return "", false, err
	}
	return res.Text, true, nil
}

// InputActions is Input with footer actions (plan 326 D1): the actions ride
// the footer beside the confirm keys and fire on their own keys — the edit
// view's Default on Ctrl+U fills the field with the setting's default — instead
// of interrupting the field. With Multiline set it is the textarea instead
// (plan 328 D2).
func (s *rawSelector) InputActions(label string, defaultValue string, opts ActionOptions) (InputResult, error) {
	if opts.Multiline {
		return s.inputMultiline(label, defaultValue, opts)
	}
	return s.input(label, defaultValue, opts.Secret, opts)
}

// inputMultiline is the editor a multiline setting opens (plan 328 D2, the
// prototype's textarea): plain Enter starts a new line and Ctrl+Enter — the
// LF every terminal this panel runs in sends for it — saves; Esc leaves with
// nothing, and the footer's actions keep their own keys. The whole text stays
// on screen: the lines above the caret are pinned in the head, the caret's
// own line is the field, the lines below ride the body. The saved text is
// handed over untrimmed — a prompt's whitespace is part of it.
func (s *rawSelector) inputMultiline(label string, defaultValue string, opts ActionOptions) (InputResult, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return InputResult{}, err
	}
	defer release()
	value := []rune(defaultValue)
	cursor := len(value)
	panel := func() slashPanel {
		return multilineEditorPanel(label, value, cursor, s.escHint(), opts)
	}
	s.showPanel(panel())
	for {
		key, err := s.readKeyWithMode(true)
		if err != nil {
			return InputResult{}, err
		}
		if action, fired := inputActionKey(opts.FooterActions, key.kind); fired {
			if action == FooterActionDefault {
				value = []rune(opts.DefaultValue)
				cursor = len(value)
				s.showPanel(panel())
				continue
			}
			return InputResult{Action: action, OK: true}, nil
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyEscape, rawKeyCtrlC:
			return InputResult{}, s.dismissed(key.kind)
		case rawKeyNewline:
			return InputResult{Text: string(value), OK: true}, nil
		case rawKeyEnter:
			value, cursor = insertRunesAtCursor(value, cursor, []rune{'\n'})
		case rawKeyUp:
			cursor = multilineMove(value, cursor, -1)
		case rawKeyDown:
			cursor = multilineMove(value, cursor, 1)
		case rawKeyHome:
			cursor = multilineLineStart(value, cursor)
		case rawKeyEnd:
			cursor = multilineLineEnd(value, cursor)
		case rawKeyLeft:
			if cursor > 0 {
				cursor--
			}
		case rawKeyRight:
			if cursor < len(value) {
				cursor++
			}
		case rawKeyBackspace:
			value, cursor, _ = deleteRuneBeforeCursor(value, cursor)
		case rawKeyDelete:
			value, cursor, _ = deleteRuneAfterCursor(value, cursor)
		case rawKeyPaste:
			value, cursor = insertRunesAtCursor(value, cursor, []rune(key.text))
		case rawKeyRune:
			value, cursor = insertRunesAtCursor(value, cursor, []rune{key.r})
		case rawKeySpace:
			value, cursor = insertRunesAtCursor(value, cursor, []rune{' '})
		default:
			continue
		}
		s.showPanel(panel())
	}
}

// multilineMove moves the caret one line up or down, keeping the column it
// stands at the way an editor does: a line shorter than the column lands on
// its end.
func multilineMove(value []rune, cursor, dir int) int {
	start := multilineLineStart(value, cursor)
	col := cursor - start
	if dir < 0 {
		if start == 0 {
			return 0
		}
		prevEnd := start - 1
		prevStart := multilineLineStart(value, prevEnd)
		return min(prevStart+col, prevEnd)
	}
	end := multilineLineEnd(value, cursor)
	if end >= len(value) {
		return len(value)
	}
	nextEnd := multilineLineEnd(value, end+1)
	return min(end+1+col, nextEnd)
}

// multilineLineStart is the index the caret's line begins at: just past the
// previous newline, or the text's own start.
func multilineLineStart(value []rune, cursor int) int {
	for i := cursor - 1; i >= 0; i-- {
		if value[i] == '\n' {
			return i + 1
		}
	}
	return 0
}

// multilineLineEnd is the index the caret's line ends at: the newline that
// closes it, or the text's own end.
func multilineLineEnd(value []rune, cursor int) int {
	for i := cursor; i < len(value); i++ {
		if value[i] == '\n' {
			return i
		}
	}
	return len(value)
}

// multilineEditorHeadLineCap is how many finished lines above the caret the
// multiline editor keeps pinned in its head: the ones nearest the caret. The
// head is not a scrolling window, so the lines beyond the cap are counted on
// one row instead of pushing the caret's own line off the screen.
const multilineEditorHeadLineCap = 2

// multilineEditorPanel lays the multiline editor out: the question in the
// head, the lines above the caret under it, the caret's line as the field, the
// lines below as the body, and the keys that answer it. It is the same page
// chrome, help and key wording as the one-line editor, shared with the /config
// panel's textarea (plan 350). The head is a bounded window — only the
// multilineEditorHeadLineCap lines nearest the caret stay pinned, under one
// row naming the lines it left out — so the caret's line keeps its place on
// screen whatever the text's length. The window is the head's alone: the body
// keeps every line below the caret for the layout's own scroll window, and the
// text the editor hands back is never cut.
func multilineEditorPanel(title string, value []rune, cursor int, esc string, opts ActionOptions) slashPanel {
	b := newPanelBuilder()
	if opts.Chrome != nil {
		b.chrome(opts.Chrome)
	} else {
		pickerHead(b, title)
	}
	start := multilineLineStart(value, cursor)
	if start > 0 {
		// The finished lines above the caret, the newline that closed the last
		// of them aside; only those nearest the caret stay pinned.
		above := strings.Split(string(value[:start-1]), "\n")
		if len(above) > multilineEditorHeadLineCap {
			hidden := len(above) - multilineEditorHeadLineCap
			b.head = append(b.head, panelLine{
				lead:  panelIndent,
				text:  fmt.Sprintf("… %d more line%s above", hidden, pluralSuffix(hidden)),
				style: &panelHintStyle,
			})
			above = above[hidden:]
		}
		for _, line := range above {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(value, cursor)
	if end < len(value) {
		for _, line := range strings.Split(string(value[end+1:]), "\n") {
			b.text(panelIndent, line, nil)
		}
	}
	if opts.Label != "" {
		b.subtitle(opts.Label)
	}
	if opts.Help != "" {
		b.text(panelIndent, opts.Help, &panelHintStyle)
	}
	hint := "Ctrl+Enter to save" + footerActionKeys(opts.FooterActions) + " Enter for a new line " + esc
	if opts.Keys != nil {
		hint = "Ctrl+Enter to " + opts.Keys.Enter + footerActionKeys(opts.FooterActions) +
			" Enter for a new line Esc to " + opts.Keys.Esc
	}
	b.hint(hint)
	p := b.panel()
	p.field = &panelField{text: value[start:end], cursor: cursor - start}
	return p
}

func (s *rawSelector) input(label string, defaultValue string, secret bool, opts ActionOptions) (InputResult, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return InputResult{}, err
	}
	defer release()
	field := newTextField(defaultValue)
	panel := func() slashPanel {
		return editorPanel(label, field.runes(), field.cursor, secret, s.escHint(), opts)
	}
	s.showPanel(panel())
	// Clicks on the field row move the caret; the field's text starts after
	// its bar's margin and glyph.
	defer s.withCaretPlacer(func(line, col int) {
		p := panel()
		if !s.onFieldBar(p, line) {
			return
		}
		field.cursor = caretIndexForClick(field.value, p.field.textCol(), col)
		s.showPanel(panel())
	})()
	defer s.withPanelFieldProbe(panel, field.runes)()

	for {
		key, err := s.readKey()
		if err != nil {
			return InputResult{}, err
		}
		if action, fired := inputActionKey(opts.FooterActions, key.kind); fired {
			if action == FooterActionDefault {
				field.value = []rune(opts.DefaultValue)
				field.cursor = len(field.value)
				s.showPanel(panel())
				continue
			}
			return InputResult{Action: action, OK: true}, nil
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyEnter:
			return InputResult{Text: field.text(), OK: true}, nil
		case rawKeyEscape, rawKeyCtrlC:
			return InputResult{}, s.dismissed(key.kind)
		}
		if !field.edit(s, key, panel) {
			continue
		}
		s.showPanel(panel())
	}
}

// inputActionKey reports the footer action a key fires in an editor, if any:
// the same reserved keys the pickers honor (plan 326 D1), with Default on
// Ctrl+U the one an editor carries — the editor fills its field with the
// setting's default rather than leaving it.
func inputActionKey(actions []FooterAction, kind rawKey) (FooterActionKind, bool) {
	for _, a := range actions {
		switch {
		case a.Kind == FooterActionAdd && kind == rawKeyCtrlA,
			a.Kind == FooterActionRemove && kind == rawKeyCtrlD,
			a.Kind == FooterActionDefault && kind == rawKeyCtrlU:
			return a.Kind, true
		}
	}
	return footerActionNone, false
}

// inputPanel lays a question out as a slash panel: the question in the head,
// the answer as its field — masked when it is a secret — the keys that answer
// it, and any footer actions beside them.
func inputPanel(title string, value []rune, cursor int, secret bool, esc string, actions []FooterAction) slashPanel {
	return editorPanel(title, value, cursor, secret, esc, ActionOptions{FooterActions: actions})
}

// editorPanel is inputPanel's body, shared with the /config panel's editors: a
// page that carries the panel's tab bar draws it instead of a heading, puts the
// setting's help under the input rather than above it, and names its keys in
// the prototype's own words (plan 350).
func editorPanel(title string, value []rune, cursor int, secret bool, esc string, opts ActionOptions) slashPanel {
	b := newPanelBuilder()
	if opts.Chrome != nil {
		b.chrome(opts.Chrome)
	} else {
		pickerHead(b, title)
	}
	if opts.Label != "" {
		b.subtitle(opts.Label)
	}
	if opts.Help != "" {
		// The body already sits below the field's bar, which is where the
		// prototype puts editor-help.
		b.text(panelIndent, opts.Help, &panelHintStyle)
	}
	if opts.Keys != nil {
		b.hint("Enter to " + opts.Keys.Enter + footerActionKeys(opts.FooterActions) + " Esc to " + opts.Keys.Esc)
	} else {
		b.hint("Enter to confirm " + esc + footerActionKeys(opts.FooterActions))
	}
	p := b.panel()
	if secret {
		value = maskSecret(value)
	}
	p.field = &panelField{text: value, cursor: cursor}
	return p
}

// footerActionKeys is a page's footer actions as the key hint spells them, in
// the order the page armed them.
func footerActionKeys(actions []FooterAction) string {
	hint := ""
	for _, a := range actions {
		if a.Key != "" {
			hint += " " + a.Key + " to " + a.Label
			continue
		}
		hint += " " + a.Label
	}
	return hint
}

// maskSecret hides a secret behind dots, one per character so the caret
// still lands where it is, keeping the last four in sight once there are
// enough characters left hidden that they give nothing away.
func maskSecret(value []rune) []rune {
	const shown = 4
	masked := make([]rune, len(value))
	for i, r := range value {
		masked[i] = '•'
		if len(value) > 2*shown && i >= len(value)-shown {
			masked[i] = r
		}
	}
	return masked
}

// --- Confirm ---

func (s *rawSelector) Confirm(label string, defaultValue bool) (bool, bool, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return false, false, err
	}
	defer release()
	keys := "Y to confirm N or Enter to decline "
	if defaultValue {
		keys = "Y or Enter to confirm N to decline "
	}
	b := newPanelBuilder()
	pickerHead(b, label)
	b.hint(keys + s.escHint())
	s.showPanel(b.panel())

	for {
		key, err := s.readKey()
		if err != nil {
			return false, false, err
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyEnter:
			return defaultValue, true, nil
		case rawKeyEscape, rawKeyCtrlC:
			return false, false, s.dismissed(key.kind)
		case rawKeyRune:
			switch key.r {
			case 'y', 'Y':
				return true, true, nil
			case 'n', 'N':
				return false, true, nil
			}
		default:
			continue
		}
	}
}

// --- Review ---

// Review shows facts for the user to check and the actions they can take on
// them, opening on actions[defaultIdx] (the first when -1), and returns the
// index of the action chosen. The label is the title, with any lines after
// the first as its subtitle.
func (s *rawSelector) Review(label string, facts []turn.StatusFact, actions []string, defaultIdx int) (int, bool, error) {
	return s.reviewWith(label, facts, actions, defaultIdx, s.escHint())
}

// reviewWith is Review with the Esc hint fixed by the caller. The selector's
// own hint says what Esc does over the conversation ("cancel"); a panel whose
// Esc quits the surface needs to say that instead.
func (s *rawSelector) reviewWith(label string, facts []turn.StatusFact, actions []string, defaultIdx int, escHint string) (int, bool, error) {
	if len(actions) == 0 {
		return -1, false, nil
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		return -1, false, err
	}
	defer release()
	cursor := 0
	if defaultIdx >= 0 && defaultIdx < len(actions) {
		cursor = defaultIdx
	}
	panel := func() slashPanel {
		b := newPanelBuilder()
		pickerHead(b, label)
		b.facts(facts, nil)
		b.blank()
		for i, action := range actions {
			b.selectable(i == cursor, "", action)
		}
		b.hint("↑/↓ to navigate Enter to confirm " + escHint)
		return b.panel()
	}
	s.showPanel(panel())
	for {
		key, err := s.readKey()
		if err != nil {
			return -1, false, err
		}
		switch key.kind {
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyUp:
			cursor = max(0, cursor-1)
		case rawKeyDown:
			cursor = min(len(actions)-1, cursor+1)
		case rawKeyEnter:
			return cursor, true, nil
		case rawKeyEscape, rawKeyCtrlC:
			return -1, false, s.dismissed(key.kind)
		default:
			continue
		}
		s.showPanel(panel())
	}
}

// --- helpers ---

// pickerMatchRank is how well a picker row matches a lowercased filter, lower
// is better and -1 is no match: the label equal to the filter, the label
// starting with it, a word of the label starting with it, the label holding
// it, the description holding it. Every picker lists its matches in this
// order, keeping the rows' own order within a rank.
func pickerMatchRank(label, description, query string) int {
	if query == "" {
		return 0
	}
	label = strings.ToLower(label)
	switch at := strings.Index(label, query); {
	case label == query:
		return 0
	case at == 0:
		return 1
	case at > 0 && pickerWordStartsWith(label, query):
		return 2
	case at > 0:
		return 3
	case strings.Contains(strings.ToLower(description), query):
		return 4
	}
	return -1
}

// pickerWordStartsWith reports whether a word of s — a run of letters and
// digits — starts with query.
func pickerWordStartsWith(s, query string) bool {
	for at := 0; at < len(s); {
		i := strings.Index(s[at:], query)
		if i < 0 {
			return false
		}
		i += at
		if prev, _ := utf8.DecodeLastRuneInString(s[:i]); i == 0 || !isPickerWordRune(prev) {
			return true
		}
		at = i + 1
	}
	return false
}

func isPickerWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// wrapMenuText wraps a menu row's text at width: whole, word-wrapped, a word
// longer than the width broken — never cut short.
func wrapMenuText(text string, width int) []string {
	return strings.Split(xansi.WrapWc(text, max(width, 1), ""), "\n")
}

// pickerOptions is what a picker lists for its options — each one on one
// line, its whitespace collapsed — and, row for row, the option it stands
// for, trimmed. Blank options are left out.
func pickerOptions(options []string) (display, values []string) {
	for _, opt := range options {
		if row := sanitizeInteractiveOption(opt); row != "" {
			display = append(display, row)
			values = append(values, strings.TrimSpace(opt))
		}
	}
	return display, values
}

// menuWindowAround is the run of rows [start, end) an inline menu shows within
// budget screen lines around the selected row: about half the room above it,
// the rest below, and whatever an end of the list leaves over.
func menuWindowAround(heights []int, selected, budget int) (start, end int) {
	n := len(heights)
	if n == 0 {
		return 0, 0
	}
	selected = min(max(selected, 0), n-1)
	start, end = selected, selected+1
	used := heights[selected]
	for above := 0; start > 0 && above+heights[start-1] <= (budget-heights[selected])/2; {
		start--
		above += heights[start]
		used += heights[start]
	}
	for end < n && used+heights[end] <= budget {
		used += heights[end]
		end++
	}
	for start > 0 && used+heights[start-1] <= budget {
		start--
		used += heights[start]
	}
	return start, end
}

// --- SelectRich ---

// richPickerState extends selectState with pre-computed selectable indices
// (items where Disabled=false) so j/k navigation is O(1) per keypress.
type richPickerState struct {
	items      []SelectItem
	selectable []int // indices into items where Disabled=false
	cursor     int   // index into selectable
	filter     filterField
	inFilter   bool   // the keyboard is in the filter, not on the rows
	noFilter   bool   // too few rows to need a filter: none is shown
	esc        string // what Esc does, for the key hint
	// configPage draws the picker as one of the /config panel's own pages
	// (plan 325): airier rows, ruled group labels and no filter box. Every
	// other picker leaves it false and keeps the head and groups it has
	// always drawn.
	configPage bool
	// actions are the footer actions the caller armed the picker with, if
	// any (plan 326 D1); nil is the plain picker exactly as it was.
	actions []FooterAction
	// chrome is the /config panel's tab bar, drawn in the head of every page
	// the panel opens (plan 350). With it set the page carries no title block
	// of its own: what is left of its label is the outcome line under the
	// bar. Nil on every other picker.
	chrome *panelChrome
	// keys is how a /config page names Enter and Esc in its footer (plan
	// 350); nil keeps the pickers' own wording.
	keys *configPageKeys
	// multi draws the page as a multi-select chooser (plan 377): a check box
	// before every row, space toggling the row under the cursor, and an
	// Enter that answers the whole checked set. Only SelectConfigMultiPage
	// sets it; every other picker picks one row.
	multi bool
	// checked is that set, by index into items, so a row checked before a
	// filter narrowed the page stays checked while it is hidden.
	checked map[int]bool
	// endpoint draws rows as one-line three-column endpoint rows (short label,
	// accent protocol tag, faint request URL) with category headings and never
	// stacks them into two-line pairs. Only SelectEndpointPage sets it.
	endpoint bool
	// search, when non-nil, makes the filter box query the backing list and
	// loads further pages of the current query instead of filtering p.items
	// locally. Only SelectRichSearch sets it.
	search *richSearchState
}

// richSearchState is the query-backed mode of richPickerState: search answers
// one page for (query, offset) and hasMore tracks whether the current query has
// another page after p.items.
type richSearchState struct {
	search  func(query string, offset int) ([]SelectItem, bool, error)
	hasMore bool
}

// checkedIndices is the checked set in row order — the order the page lists
// its rows, which is the order a saved list keeps.
func (p *richPickerState) checkedIndices() []int {
	out := make([]int, 0, len(p.checked))
	for idx, on := range p.checked {
		if on {
			out = append(out, idx)
		}
	}
	sort.Ints(out)
	return out
}

func (p *richPickerState) rebuildSelectable() {
	if p.search != nil {
		// The backing list already matched and ordered these rows for the
		// query (its label carries decorations such as "2h ago" or a batch
		// status that are not store columns). Keep that order verbatim.
		p.selectable = p.selectable[:0]
		for i, item := range p.items {
			if !item.Disabled {
				p.selectable = append(p.selectable, i)
			}
		}
		p.cursor = 0
		return
	}
	query := strings.ToLower(strings.TrimSpace(p.filter.text))
	p.selectable = p.selectable[:0]
	ranks := make(map[int]int, len(p.items))
	// A category ranks by its best match, so the rows stay grouped under one
	// header each while the best match leads. categoryOrder breaks ties between
	// categories sharing a best rank by first appearance — never by an item's
	// own rank, which would be non-transitive across categories and could
	// interleave them and draw one heading twice.
	categoryRank := map[string]int{}
	categoryOrder := map[string]int{}
	for i, item := range p.items {
		if item.Disabled {
			continue
		}
		desc := item.Description
		if p.endpoint {
			// Endpoint rows show only region/protocol/URL, so the plan
			// category and protocol tag must stay searchable too.
			desc = strings.TrimSpace(item.Description + " " + item.Category + " " + item.Protocol)
		}
		rank := pickerMatchRank(item.Label, desc, query)
		if rank < 0 {
			continue
		}
		if _, ok := categoryOrder[item.Category]; !ok {
			categoryOrder[item.Category] = len(categoryOrder)
		}
		p.selectable = append(p.selectable, i)
		ranks[i] = rank
		if best, ok := categoryRank[item.Category]; !ok || rank < best {
			categoryRank[item.Category] = rank
		}
	}
	sort.SliceStable(p.selectable, func(a, b int) bool {
		ia, ib := p.items[p.selectable[a]], p.items[p.selectable[b]]
		if ia.Category != ib.Category {
			if categoryRank[ia.Category] != categoryRank[ib.Category] {
				return categoryRank[ia.Category] < categoryRank[ib.Category]
			}
			return categoryOrder[ia.Category] < categoryOrder[ib.Category]
		}
		return ranks[p.selectable[a]] < ranks[p.selectable[b]]
	})
	// Reset the cursor to the first selectable item so the selection arrow
	// is always on the first option after a filter change. Without this the
	// cursor stays at its old (possibly off-list) index and is merely
	// clamped, leaving the arrow on a non-first option.
	p.cursor = 0
}

// refreshFilter applies a filter edit: locally for an ordinary picker, or by
// fetching the new query's first page from the backing source for a
// SelectRichSearch picker. An empty first page is kept (the panel draws
// "No matches" and stays open for further editing) rather than closing.
func (p *richPickerState) refreshFilter() error {
	if p.search == nil {
		p.rebuildSelectable()
		return nil
	}
	items, hasMore, err := p.search.search(strings.TrimSpace(p.filter.text), 0)
	if err != nil {
		return err
	}
	p.items = items
	p.search.hasMore = hasMore
	p.rebuildSelectable()
	return nil
}

func (p *richPickerState) absoluteRow() int {
	if len(p.selectable) == 0 {
		return -1
	}
	return p.selectable[p.cursor]
}

func (s *rawSelector) renderRichPicker(p *richPickerState, label string) {
	s.showPanel(p.panel(label))
}

// panel lays the rich picker out as a slash panel: the label and the filter
// in the head, the matching items grouped under their categories' headings,
// each in two columns — the label, then its description, each left-aligned a
// fixed gap apart — the > on the focused one, and the keys.
func (p *richPickerState) panel(label string) slashPanel {
	b := newPanelBuilder()
	b.unmarked = p.inFilter
	if p.chrome != nil {
		// The /config page's header is the tab bar alone (plan 350): the
		// page's own title and summary are gone (owner 2026-11-18/21), and
		// what the label still carries — the outcome an edit refused with —
		// sits under the bar, where the prototype's notice bar does.
		b.chrome(p.chrome)
		for _, line := range compactNonEmpty(strings.Split(strings.ReplaceAll(label, "\r", ""), "\n")) {
			b.subtitle(line)
		}
	} else {
		pickerHead(b, label)
	}
	nameWidth := p.nameWidth()
	category := ""
	for ci, idx := range p.selectable {
		item := p.items[idx]
		if item.Category != category && item.Category != "" {
			if p.configPage {
				// The /config prototype's group label: upper-cased, ruled to
				// the edge (plan 329 D4), one blank line before it (plan 325
				// D5). The plain picker keeps its own heading, and so does
				// every other panel.
				b.breathe()
				b.groupRule(item.Category)
			} else {
				b.group(item.Category)
			}
			category = item.Category
		}
		if p.configPage {
			// One blank line between rows, and one before each group after
			// the first — the page breathes the way the prototype's padded
			// rows do (plan 325 D5); the layout's own blank under the head
			// sets the first row off the head.
			b.breathe()
		}
		// The mark — the effort list's gear — is coloured here, in the one
		// place a picker draws its rows: the item carries a bare glyph and the
		// renderer owns the accent. The value and the status are drawn by the
		// row renderer itself, at the row's right edge (plans 313, 321).
		mark := ""
		if item.Mark != "" {
			mark = panelAccentStyle.Render(item.Mark)
		}
		// A danger row's label takes the panel's own failure red (prototype
		// .item.danger): the delete confirmation's Remove item, the choice
		// that discards the row. Widths still measure the bare label —
		// displayLineWidth skips the SGR — and no other list sets the flag.
		name := item.Label
		if item.Danger {
			name = panelFailStyle.Render(name)
		}
		if item.Locked {
			// A locked row reads as the prototype's .item.locked: quiet, not
			// gone — Enter still answers why it will not open (plan 350).
			name = panelHintStyle.Render(name)
		}
		// A multi-select page draws the check box before each row, ahead of
		// the cursor, the way the plain multi-select always has (plan 377).
		lead := ""
		if p.multi {
			lead = selectorUncheckedGlyph + " "
			if p.checked[idx] {
				lead = selectorCheckedGlyph + " "
			}
		}
		if p.endpoint {
			b.selectableEndpoint(ci == p.cursor, lead, item.Label, item.Protocol, strings.TrimSpace(item.Description), item.ElideTail)
			continue
		}
		b.selectableColumnsValue(ci == p.cursor, lead, name, nameWidth, strings.TrimSpace(item.Description), item.ElideTail, item.Value, item.Status, mark)
	}
	if len(p.selectable) == 0 && !p.configPage {
		b.text(panelIndent, "No matches", nil)
	}
	b.hint(p.footerHint())
	panel := b.panel()
	if !p.noFilter {
		panel.field = p.filter.pickerField(p.inFilter)
	}
	return panel
}

// footerHint is the picker's keys plus its footer actions: each active action
// drawn as its key and label, so the footer says what the keys do. An action
// that serves particular rows is drawn only while the cursor is on one of
// them. A /config page names its own verbs (plan 350): the prototype spells
// Enter and Esc out per view, and "Enter to open" on a section page is not
// "Enter to confirm".
func (p *richPickerState) footerHint() string {
	hint := selectFooterHint(false, p.esc)
	if p.keys != nil {
		switch {
		case p.multi:
			// A multi-select page names the toggle it adds, in the lower-case
			// words every slash footer is moving to (owner 2026-11-24, plan
			// 377): the check box is the one key this page has that no other
			// page of the panel does.
			hint = "↑/↓ to navigate space to toggle enter to " + p.keys.Enter + " esc to " + p.keys.Esc
		case p.keys.Enter == "":
			// A page whose rows answer nothing has no Enter key to name: the
			// footer says what the page has, not a key it does not have.
			hint = "↑/↓ to navigate esc to " + p.keys.Esc
		default:
			hint = "↑/↓ to navigate Enter to " + p.keys.Enter + " Esc to " + p.keys.Esc
		}
	}
	for i := range p.actions {
		if !p.actionServesRow(i) {
			continue
		}
		if key := p.actions[i].Key; key != "" {
			hint += " " + key + " to " + p.actions[i].Label
		} else {
			hint += " " + p.actions[i].Label
		}
	}
	return hint
}

// chromeStep is the tab an arrow steps to on one of the panel's pages,
// wrapping around the tab bar; ok is false where there is no bar to step
// through, which is every other picker.
func (p *richPickerState) chromeStep(step int) (int, bool) {
	if p.chrome == nil || len(p.chrome.Labels) == 0 {
		return -1, false
	}
	n := len(p.chrome.Labels)
	return ((p.chrome.Active+step)%n + n) % n, true
}

// actionServesRow reports whether the cursor is on a row the action serves;
// a page-wide action always serves.
func (p *richPickerState) actionServesRow(i int) bool {
	if p.actions[i].RowActive == nil {
		return true
	}
	row := p.absoluteRow()
	return row >= 0 && p.actions[i].RowActive(row)
}

// fireAction reports the result of the footer action the key fires, if any.
// The ctrl-held keys fire whatever the filter is doing; the plain letters
// fire only on a picker that shows no filter box to feed (owner 2026-11-18).
func (p *richPickerState) fireAction(kind rawKey, r rune) (ActionResult, bool) {
	for i := range p.actions {
		a := p.actions[i]
		switch a.Kind {
		case FooterActionAdd:
			if kind != rawKeyCtrlA && !(p.noFilter && kind == rawKeyRune && r == 'a') {
				continue
			}
		case FooterActionRemove:
			if kind != rawKeyCtrlD && !(p.noFilter && kind == rawKeyRune && r == 'd') {
				continue
			}
		case FooterActionDefault:
			if kind != rawKeyCtrlU {
				continue
			}
		case FooterActionSave:
			if kind != rawKeyRune || !p.noFilter || a.Key == "" || string(r) != a.Key {
				continue
			}
		default:
			continue
		}
		if !p.actionServesRow(i) {
			continue
		}
		row := -1
		if a.RowActive != nil {
			row = p.absoluteRow()
		}
		return ActionResult{Row: row, Action: a.Kind, OK: true}, true
	}
	return ActionResult{}, false
}

// nameWidth is the name column for every row the picker could show: the
// widest label of all its items, not just the ones matching the filter, so the
// description column holds still while the user types; at most
// panelNameColumnMax.
func (p *richPickerState) nameWidth() int {
	width := 0
	for _, item := range p.items {
		if item.Disabled {
			continue
		}
		width = maxInt(width, displayLineWidth(item.Label))
	}
	return min(width, panelNameColumnMax)
}

// --- footer actions (plan 326 D1) ---

// FooterActionKind names what one footer action does. Esc is not one: backing
// out stays the Esc ladder every picker already owns.
type FooterActionKind int

const (
	footerActionNone FooterActionKind = iota
	FooterActionAdd
	FooterActionRemove
	// FooterActionDefault restores a setting's own default — the edit view's
	// one action.
	FooterActionDefault
	// FooterActionSave submits a form: it writes the whole of what the page
	// held in one go (owner 2026-11-22). Unlike the others, its key is the
	// action's own — the create forms say s, and a second create page may say
	// something else.
	FooterActionSave
)

// FooterAction is one action a picker's or an editor's footer offers beyond
// its keys. The key that fires it belongs to the surface, not the caller:
// Add answers Ctrl+A, Remove Ctrl+D — both reserved from the filter, so they
// fire even while one is active — and Default Ctrl+U, with the plain letters
// a and d also firing on a picker that shows no filter box (owner
// 2026-11-18). Key is how the footer writes it ("a", "^A"); empty draws the
// label alone, the way the edit view's Default reads.
type FooterAction struct {
	Label string
	Key   string
	Kind  FooterActionKind
	// RowActive, when set, names the rows the action serves: the footer draws
	// it and its key fires only while the cursor is on an item it accepts,
	// given as an index into items. nil serves the whole page.
	RowActive func(itemIdx int) bool
}

// ActionOptions shapes a picker's or an editor's footer actions. With none,
// the surface behaves exactly as its plain primitive does.
type ActionOptions struct {
	FooterActions []FooterAction
	// Page draws the picker as one /config page (plan 325): airier rows,
	// ruled group labels and no filter box. The plain picker keeps its own
	// head and groups.
	Page bool
	// Multiline opens the editor as the prototype's textarea (plan 328 D2):
	// plain Enter starts a new line and Ctrl+Enter saves. Only a multiline
	// setting's editor sets it; every other caller keeps the one-line field
	// whose Enter confirms.
	Multiline bool
	// Chrome is the /config panel's tab bar, drawn above the page's own rows
	// and below nothing: the pages carry no title block (plan 350). Nil on
	// every other picker, which keeps the head it has always drawn.
	Chrome *panelChrome
	// Keys is how the page names its two keys in the footer, word for word
	// from the prototype (plan 350). Nil keeps the pickers' own wording.
	Keys *configPageKeys
	// Label names the editor's input box above it, in the prototype's own
	// words for what it holds ("New value", "Replacement value", plan 350).
	Label string
	// Help is an editor's help sentence, drawn under its input where the
	// prototype's editor-help sits (plan 350) instead of above the field.
	Help string
	// Secret opens the masked editor: a private value's replacement is never
	// shown as it is typed (plan 328 D3).
	Secret bool
	// Filter shows the filter box on a /config page that would otherwise carry
	// none (owner 2026-11-22): the model picker lists hundreds of rows and needs
	// narrowing, the way /model's own picker does. Every other config page keeps
	// the keyboard on its rows.
	Filter bool
	// Checked is the set a multi-select page opens with, by index into items
	// (plan 377). No other page reads it: a page that picks one row has no
	// set to open with.
	Checked []int
	// DefaultValue is what an editor's Default action writes into its field
	// when it fires (Ctrl+U): the setting's own default, echoed into the input
	// so the reader can save it or keep editing. "" when no Default action is
	// armed.
	DefaultValue string
	// DefaultIdx is the row a multi-select page opens on, an index into items;
	// one that names no row opens the first selectable row. Single-row pages
	// take their opening row as their own parameter instead.
	DefaultIdx int
}

// configPageKeys names what Enter and Esc do on one /config page, in the
// prototype's own words for that view: a section page's Enter opens a setting,
// a choice's saves the value (plan 350, prototype footerHTML).
type configPageKeys struct {
	Enter string
	Esc   string
}

// ActionResult is the outcome of an action-aware picker: the row Enter chose,
// or the action that fired — on the row it fired on, when it serves rows.
// Row is -1 whenever neither happened, and OK is false for Esc and Ctrl+C.
type ActionResult struct {
	Row    int
	Action FooterActionKind
	OK     bool
	// TabStep is the arrow that asked to switch tabs on a /config page — -1
	// or 1 — and 0 when the page ended any other way, so a caller that does
	// not read it sees nothing changed (plan 350). Tab is the tab it steps to,
	// counted among the pages' own tabs.
	TabStep int
	Tab     int
	// Checked is a multi-select page's answer (plan 377): the rows checked
	// when Enter saved the page, in row order and regardless of any filter
	// that was narrowing it. The pages that pick one row leave it nil.
	Checked []int
}

// InputResult is ActionResult's form for an editor with footer actions: the
// text Enter saved, or the action that fired.
type InputResult struct {
	Text   string
	Action FooterActionKind
	OK     bool
}

// ActionRichSelector is an optional Selector capability for surfaces that
// carry footer actions (plan 326 D1). Implemented by the interactive selector
// without widening Selector; a selector without it keeps the plain
// primitives, so every other caller is unaffected. The /config panel is the
// one caller: its pages open through it when it is there and fall back to
// tail action rows when it is not.
type ActionRichSelector interface {
	Selector
	// SelectRichActions is SelectRich with footer actions; ActionOptions.Page
	// draws it as one /config page instead.
	SelectRichActions(label string, items []SelectItem, defaultIdx int, opts ActionOptions) (ActionResult, error)
	// InputActions is Input with footer actions: the edit view's Default.
	InputActions(label string, defaultValue string, opts ActionOptions) (InputResult, error)
}

var _ ActionRichSelector = (*rawSelector)(nil)

func (s *rawSelector) SelectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	return s.selectRich(label, items, defaultIdx)
}

var _ RichSearchSelector = (*rawSelector)(nil)

// SelectRichSearch opens a query-backed picker on initial and pages through
// search as the cursor walks down or the filter text changes. Unlike SelectRich
// it always shows its filter box and stays open when a query matches nothing,
// because rows that do not match the current query are simply absent from
// p.items until the query changes. Returned Row indexes the concatenated items
// search returned for the active query, exactly as SelectRich's Row indexes its
// items slice.

func (s *rawSelector) SelectRichSearch(label string, initial []SelectItem, hasMore bool, defaultIdx int, search func(query string, offset int) ([]SelectItem, bool, error)) (int, bool, error) {
	if search == nil {
		return -1, false, nil
	}
	p := &richPickerState{
		items:      initial,
		selectable: make([]int, 0, len(initial)),
		esc:        s.escHint(),
		search:     &richSearchState{search: search, hasMore: hasMore},
	}
	p.rebuildSelectable()
	// A query-backed picker cannot judge its filter by the loaded row count:
	// five matches of a thousand rows still need a box to type another query.
	p.noFilter = false
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	res, err := s.richKeyLoopResult(p, label)
	return res.Row, res.OK, err
}

// SelectRichPage is SelectRich as one of the /config panel's list pages draws
// it (plan 325): the plain picker — title, rows, hint — with the prototype's
// content structure only: ruled group labels, a blank line under the head,
// airier rows and no filter box. It is a capability the panel probes for,
// never a behavior another picker gains: the page style travels with the
// call.
func (s *rawSelector) SelectRichPage(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		esc:        s.escHint(),
		configPage: true,
	}
	p.rebuildSelectable()
	// The /config pages carry no filter box whatever their row count (plan
	// 325 D6): the keyboard stays on the rows.
	p.noFilter = true
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	res, err := s.richKeyLoopResult(p, label)
	return res.Row, res.OK, err
}

// SelectEndpointPage is SelectRich as a multi-endpoint sub-page draws it
// (owner 2026-12-23): the provider's name alone in the head, category headings,
// and one three-column row per endpoint with a faint request URL — never the
// two-line stacked rhythm one long label would otherwise impose on the list.
// It is a probed capability like SelectRichPage, so scripted selectors keep
// answering through SelectRich without learning a new method.
func (s *rawSelector) SelectEndpointPage(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		// Esc on the endpoint list goes back to the provider list, never cancels
		// the flow — name that in the footer (owner 2026-12-23).
		esc:      "Esc to go back",
		endpoint: true,
	}
	p.rebuildSelectable()
	p.noFilter = !pickerShowsFilter(len(p.selectable))
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	res, err := s.richKeyLoopResult(p, label)
	return res.Row, res.OK, err
}

// SelectConfigPage is SelectRichPage as one /config page draws it with the
// panel's own header (plan 350): the tab bar the panel builds, the keys the
// page names in its footer, and the outcome line under the bar. It is the
// panel's capability the way SelectRichPage is — no other picker gains a
// tab bar from it — and it answers the arrow that asks to step to another tab.
func (s *rawSelector) SelectConfigPage(label string, items []SelectItem, defaultIdx int, opts ActionOptions) (ActionResult, error) {
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		esc:        s.escHint(),
		configPage: true,
		chrome:     opts.Chrome,
		keys:       opts.Keys,
		actions:    opts.FooterActions,
	}
	p.rebuildSelectable()
	// The /config pages carry no filter box whatever their row count (plan
	// 325 D6): the keyboard stays on the rows. The model picker opts into the
	// filter (owner 2026-11-22) and narrows like /model's own list.
	p.noFilter = true
	if opts.Filter {
		p.noFilter = !pickerShowsFilter(len(p.selectable))
	}
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	return s.richKeyLoopResult(p, label)
}

// SelectConfigMultiPage is one /config page drawn as a chooser over a set
// (plan 377): the panel's own header, a check box before every row, space
// toggling the row under the cursor and Enter saving the whole checked set at
// once. It is the panel's capability the way SelectConfigPage is — no other
// picker grows a check box from it — and the set it answers with is the one on
// screen, the rows a filter is hiding included.
func (s *rawSelector) SelectConfigMultiPage(label string, items []SelectItem, opts ActionOptions) (ActionResult, error) {
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		esc:        s.escHint(),
		configPage: true,
		chrome:     opts.Chrome,
		keys:       opts.Keys,
		multi:      true,
		checked:    make(map[int]bool, len(opts.Checked)),
	}
	for _, idx := range opts.Checked {
		p.checked[idx] = true
	}
	p.rebuildSelectable()
	for ci, idx := range p.selectable {
		if idx == opts.DefaultIdx {
			p.cursor = ci
			break
		}
	}
	// The list is longer than a page — the tool table is — so the filter
	// narrows it below the picker's own row threshold, the way the model
	// picker's does (owner 2026-11-22).
	p.noFilter = !pickerShowsFilter(len(p.selectable))
	return s.richKeyLoopResult(p, label)
}

// SelectRichActions is SelectRich with footer actions (plan 326 D1), or as
// one /config page draws it when opts.Page is set. With no actions and no
// Page it is SelectRich exactly; an empty item list still opens when actions
// are armed — an empty collection's page is where its Add lives — and closes
// as unset when none are.
func (s *rawSelector) SelectRichActions(label string, items []SelectItem, defaultIdx int, opts ActionOptions) (ActionResult, error) {
	if len(items) == 0 && len(opts.FooterActions) == 0 {
		return ActionResult{Row: -1}, nil
	}
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		esc:        s.escHint(),
		configPage: opts.Page,
		actions:    opts.FooterActions,
		chrome:     opts.Chrome,
		keys:       opts.Keys,
	}
	p.rebuildSelectable()
	if opts.Page {
		// The /config pages carry no filter box whatever their row count
		// (plan 325 D6): the keyboard stays on the rows. The model picker opts
		// into the filter (owner 2026-11-22) and narrows like /model's own list.
		p.noFilter = true
		if opts.Filter {
			p.noFilter = !pickerShowsFilter(len(p.selectable))
		}
	} else {
		p.noFilter = !pickerShowsFilter(len(p.selectable))
	}
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	return s.richKeyLoopResult(p, label)
}

func (s *rawSelector) selectRich(label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if len(items) == 0 {
		return -1, false, nil
	}
	p := &richPickerState{
		items:      items,
		selectable: make([]int, 0, len(items)),
		esc:        s.escHint(),
	}
	p.rebuildSelectable()
	p.noFilter = !pickerShowsFilter(len(p.selectable))
	// The picker opens on the row the caller names — the setting in force,
	// or the answer given before on a page shown again — and on the first
	// row when it names none.
	for ci, idx := range p.selectable {
		if idx == defaultIdx {
			p.cursor = ci
			break
		}
	}
	res, err := s.richKeyLoopResult(p, label)
	return res.Row, res.OK, err
}

// richKeyLoopResult is the rich picker's one key loop (plan 326 D1): it renders
// the state's panel and reads keys until the user confirms, cancels, or fires a
// footer action — a footer action's key ends the picker with the action it
// fires instead of a row, before any key the filter could take.
func (s *rawSelector) richKeyLoopResult(p *richPickerState, label string) (ActionResult, error) {
	release, err := s.acquireComposerInput()
	if err != nil {
		return ActionResult{}, err
	}
	defer release()

	s.renderRichPicker(p, label)
	defer s.withCaretPlacer(func(line, col int) {
		if s.placeFieldCaret(p.panel(label), &p.filter, line, col) {
			p.inFilter = true
			s.renderRichPicker(p, label)
		}
	})()
	defer s.withPanelFieldProbe(func() slashPanel { return p.panel(label) }, func() []rune { return p.filter.runes() })()

	for {
		key, err := s.readKey()
		if err != nil {
			return ActionResult{}, err
		}
		p.filter.selection = s.fieldSelection(key.kind, p.panel(label), p.filter.runes())
		if res, fired := p.fireAction(key.kind, key.r); fired {
			return res, nil
		}
		// A picker with no filter box ignores the keys that would edit one —
		// except ←/→ on a /config page, which step through the tab bar the way
		// /status's own tabs answer them (plan 350).
		if p.noFilter && editsFilter(key.kind) && !(p.chrome != nil && tabStepKey(key.kind)) {
			continue
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyUp:
			navigatePicker(&p.inFilter, &p.cursor, len(p.selectable), -1, !p.noFilter)
		case rawKeyDown:
			if p.inFilter || p.cursor < len(p.selectable)-1 {
				navigatePicker(&p.inFilter, &p.cursor, len(p.selectable), 1, !p.noFilter)
			} else if p.search != nil && p.search.hasMore && len(p.selectable) > 0 {
				more, hasMore, err := p.search.search(strings.TrimSpace(p.filter.text), len(p.items))
				if err != nil {
					return ActionResult{}, err
				}
				// Appended rows keep every existing index in p.items and
				// rebuildSelectable in search mode preserves that order, so
				// the cursor simply steps onto the first new row (or stays
				// put when a concurrent delete left the page empty).
				cur := p.cursor
				p.items = append(p.items, more...)
				p.search.hasMore = hasMore
				p.rebuildSelectable()
				if len(more) > 0 {
					p.cursor = min(cur+1, max(0, len(p.selectable)-1))
				} else {
					p.cursor = min(cur, max(0, len(p.selectable)-1))
				}
			}
		case rawKeyEnter:
			if p.multi {
				// A multi-select page confirms the set, not the row: the
				// rows checked are the answer even when a filter has
				// narrowed the page to none (plan 377). The row under the
				// cursor travels back so a caller that asks the page again
				// can leave the cursor where the person left it.
				return ActionResult{Row: p.absoluteRow(), OK: true, Checked: p.checkedIndices()}, nil
			}
			if len(p.selectable) == 0 {
				return ActionResult{Row: -1}, nil
			}
			return ActionResult{Row: p.absoluteRow(), OK: true}, nil
		case rawKeyEscape, rawKeyCtrlC:
			return ActionResult{Row: -1}, s.dismissed(key.kind)
		case rawKeyBackspace:
			if !p.inFilter && p.filter.text == "" {
				continue
			}
			p.inFilter = true
			if p.filter.backspace() {
				if err := p.refreshFilter(); err != nil {
					return ActionResult{}, err
				}
			}
		case rawKeyDelete:
			if !p.inFilter && p.filter.text == "" {
				continue
			}
			p.inFilter = true
			if p.filter.deleteForward() {
				if err := p.refreshFilter(); err != nil {
					return ActionResult{}, err
				}
			}
		case rawKeyLeft:
			if !p.inFilter {
				// ← steps back a tab on a /config page, and does nothing
				// anywhere else (plan 350).
				if tab, ok := p.chromeStep(-1); ok {
					return ActionResult{Row: -1, TabStep: -1, Tab: tab}, nil
				}
				continue
			}
			p.filter.move(-1)
		case rawKeyRight:
			if !p.inFilter {
				if tab, ok := p.chromeStep(1); ok {
					return ActionResult{Row: -1, TabStep: 1, Tab: tab}, nil
				}
				continue
			}
			p.filter.move(1)
		case rawKeyHome:
			if !p.inFilter {
				continue
			}
			p.filter.moveTo(0)
		case rawKeyEnd:
			if !p.inFilter {
				continue
			}
			p.filter.moveTo(len(p.filter.runes()))
		case rawKeyPaste:
			p.inFilter = true
			p.filter.insert(strings.ReplaceAll(key.text, "\n", " "))
			if err := p.refreshFilter(); err != nil {
				return ActionResult{}, err
			}
		case rawKeyRune:
			p.inFilter = true
			p.filter.insert(string(key.r))
			if err := p.refreshFilter(); err != nil {
				return ActionResult{}, err
			}
		case rawKeySpace:
			switch {
			case p.multi && !p.inFilter:
				// Space is the toggle on a multi-select page (plan 377): the
				// row under the cursor is checked or unchecked where it
				// stands. In the filter it stays the space it always was.
				if idx := p.absoluteRow(); idx >= 0 {
					if p.checked[idx] {
						delete(p.checked, idx)
					} else {
						p.checked[idx] = true
					}
				}
			case p.noFilter:
				continue
			default:
				p.inFilter = true
				p.filter.insert(" ")
				if err := p.refreshFilter(); err != nil {
					return ActionResult{}, err
				}
			}
		}
		s.renderRichPicker(p, label)
	}
}
