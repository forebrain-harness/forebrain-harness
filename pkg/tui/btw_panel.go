// The /btw panel (plan 541): a side question asked beside the conversation,
// answered in the composer area while the transcript keeps streaming above it.
// The engine keeps the conversation's side questions (plan 540); this file is
// the terminal's drawing of them and the keys that move through them.
package tui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// btwPanelTick is how often the panel repaints while an answer is on its way:
// enough for the spinner to move, few enough to cost nothing.
const btwPanelTick = 120 * time.Millisecond

// btwPanelEarlier is how many earlier questions the panel lists above the one
// on screen; the rest are counted.
const btwPanelEarlier = 5

// btwNoticeTombstones bounds the already-drained ids awaiting a late queued
// outcome, matching the engine's 20-exchange in-memory history bound.
const btwNoticeTombstones = 20

// btwRequestSeq gives each question asked by this process a distinct local id;
// it is correlation state, not a session or engine identifier.
var btwRequestSeq atomic.Uint64

// The panel's two pages: the answer, and the rows that act on it.
const (
	btwPageAnswer  = "answer"
	btwPageActions = "actions"
)

// The /btw panel's rows: copy the answer on screen, clear the conversation's
// side questions, and the way back to the answer.
const (
	panelBtwCopy  panelRowAction = "btw-copy"
	panelBtwClear panelRowAction = "btw-clear"
	panelBtwBack  panelRowAction = "btw-back"
)

// btwPanelSession is what a session must expose for the /btw panel: the
// engine's three side-question calls. The read and the clear return at once;
// the question is answered off the main loop and reports back as
// SideQuestionMsg, with SideQuestionTickMsg between while it is being
// answered. Nothing here blocks the main loop.
type btwPanelSession interface {
	PanelSideQuestions(sessionID string) turn.SideQuestionSnapshot
	PanelClearSideQuestions(sessionID string)
	PanelAckSideQuestionNotice(sessionID, outcomeID string) (alreadyDisplayed bool)
	PanelTakeSideQuestionNotices(sessionID string) []turn.SideQuestionOutcome
	// PanelAskSideQuestion asks one side question off the main loop. Its local
	// request id correlates ticks and the outcome even when two successive
	// questions have the same text; cancel withdraws only this request.
	PanelAskSideQuestion(ctx context.Context, sessionID, question string) (requestID string, cancel func())
}

// btwEntry is one question the panel can show.
type btwEntry struct {
	question string
	// id is the engine's in-flight/outcome id when it is known (an adopted
	// question); requestID is this ChatSession's local correlation id.
	id        string
	requestID string
	// answer is the kept answer, or — when notice is set — a sentence about the
	// answer: why the request failed, or that the model asked for a tool.
	answer string
	// pending: the engine is still answering it.
	pending bool
	notice  bool
}

// btwPanelState is the /btw panel's own state.
type btwPanelState struct {
	session   btwPanelSession
	sessionID string
	// exchanges are the conversation's kept side questions, oldest first, as
	// the engine last answered.
	exchanges []turn.SideExchange
	// live is the question that is on screen ahead of the kept ones: the one
	// just asked, or one the engine did not keep. Nil once it is kept.
	live *btwEntry
	// view is the entry on screen, as an index into entries.
	view int
	// notice is one line under the content: a copy's confirmation, a clear's.
	notice string
	// cancel withdraws the question this screen asked, while it is still
	// being answered. Nil for a question adopted from the engine's record —
	// one another screen left, or this one before its panel was replaced:
	// that one is not this panel's to take back, and closing only closes.
	cancel func()
}

// cancelPending withdraws the question on screen while it is still being
// answered and this screen asked it. The engine settles it as cancelled and
// nothing is kept; how it settled still arrives as SideQuestionMsg.
func (st *btwPanelState) cancelPending() {
	if st == nil || st.cancel == nil || st.live == nil || !st.live.pending {
		return
	}
	cancel := st.cancel
	st.cancel = nil
	cancel()
}

// entries is what the panel can show, newest first: the live question, then
// the kept ones.
func (st *btwPanelState) entries() []btwEntry {
	if st == nil {
		return nil
	}
	out := make([]btwEntry, 0, len(st.exchanges)+1)
	if st.live != nil {
		out = append(out, *st.live)
	}
	for i := len(st.exchanges) - 1; i >= 0; i-- {
		out = append(out, btwEntry{question: st.exchanges[i].Question, answer: st.exchanges[i].Answer})
	}
	return out
}

// current is the entry on screen, when there is one.
func (st *btwPanelState) current() (btwEntry, bool) {
	entries := st.entries()
	if st == nil || st.view < 0 || st.view >= len(entries) {
		return btwEntry{}, false
	}
	return entries[st.view], true
}

// step moves the view by delta entries — positive is an earlier question,
// negative a later one — and stays in range. A moved view drops the notice.
func (st *btwPanelState) step(panel *uiPanel, delta int) {
	if st == nil || panel == nil {
		return
	}
	n := len(st.entries())
	if n == 0 {
		st.view = 0
		return
	}
	next := clampInt(st.view+delta, 0, n-1)
	if next != st.view {
		panel.top = true
		panel.cursor = 0
	}
	st.view = next
	st.notice = ""
}

// toggleActions moves between the answer page and the rows that act on it.
func (st *btwPanelState) toggleActions(panel *uiPanel) {
	if st == nil || panel == nil {
		return
	}
	if panel.page == btwPageActions {
		panel.page = btwPageAnswer
		st.notice = ""
	} else {
		panel.page = btwPageActions
	}
	panel.cursor = 0
	panel.top = true
}

// accepts reports whether an outcome belongs to the pending entry. Engine ids
// cover adopted questions; the surface's request id covers one asked here.
// Question text is deliberately not an identity.
func (st *btwPanelState) accepts(requestID string, out turn.SideQuestionOutcome) bool {
	if st == nil || st.live == nil || !st.live.pending {
		return false
	}
	if st.live.id != "" && out.ID != "" && st.live.id == out.ID {
		return true
	}
	return requestID != "" && st.live.requestID == requestID
}

// settle records how the engine settled the live question. The engine records
// a kept answer before reporting it, so the snapshot is the one source of the
// exchange list: identical question/answer pairs are separate exchanges, not
// duplicates to be reconciled by text.
func (st *btwPanelState) settle(requestID string, out turn.SideQuestionOutcome) bool {
	if !st.accepts(requestID, out) {
		return false
	}
	st.cancel = nil
	if out.Kept {
		st.exchanges = append([]turn.SideExchange(nil), st.session.PanelSideQuestions(st.sessionID).Exchanges...)
		st.live = nil
		st.view = 0
		return true
	}
	answer := out.Response
	if answer == "" {
		answer = "The side question was cancelled."
	}
	st.live = &btwEntry{id: out.ID, requestID: requestID, question: out.Question, answer: answer, notice: out.Status != turn.SideQuestionAnswered}
	st.view = 0
	return true
}

// openBtwPanel opens the /btw panel. With a question it starts asking it;
// with none it reopens the conversation's side questions — the one still
// being answered, or the last one kept. reply is a sentence to print instead
// of opening: the usage when there is nothing to show, a refusal when a
// question is already being answered. opened says the panel is on screen.
//
// It does not open while a modal owns the input, and does nothing at all
// when no viewport is on screen: the caller lets the engine answer in text.
func openBtwPanel(ctx context.Context, renderer *Renderer, state *streamState, ps btwPanelSession, question string) (opened bool, reply string) {
	if state == nil || renderer == nil {
		return false, ""
	}
	// An unkept outcome delivered while another conversation was on screen is
	// retained by ChatSession. Reading /btw is the acknowledgement that prints
	// and drains it; a kept answer needs no slot because it is in the snapshot.
	for _, out := range ps.PanelTakeSideQuestionNotices(state.sessionID) {
		renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
	}
	if !renderer.viewportMode || interactiveInputPauseDepth.Load() > 0 {
		return false, ""
	}
	snap := ps.PanelSideQuestions(state.sessionID)
	st := &btwPanelState{session: ps, sessionID: state.sessionID, exchanges: append([]turn.SideExchange(nil), snap.Exchanges...)}
	switch {
	case question != "":
		if snap.InFlight != nil {
			return false, turn.SideQuestionBusyReply
		}
		st.live = &btwEntry{question: question, pending: true}
	case snap.InFlight != nil:
		// The question that was left to finish on its own.
		st.live = &btwEntry{id: snap.InFlight.ID, question: snap.InFlight.Question, pending: true}
	case len(snap.Exchanges) > 0:
	default:
		return false, turn.SideQuestionUsage
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "btw", btw: st, sessionID: state.sessionID, page: btwPageAnswer, top: true}
	drawUIPanel(renderer, state)
	if question != "" {
		st.live.requestID, st.cancel = ps.PanelAskSideQuestion(ctx, state.sessionID, question)
	}
	return true, ""
}

// openBtwPanelFromSlash is the /btw line of the slash dispatcher: the text
// after the command is the question, its inner spacing kept. A session with
// no /btw panel, or a screen that cannot show one, answers false with no
// reply, and the line goes on to the engine.
func openBtwPanelFromSlash(ctx context.Context, renderer *Renderer, state *streamState, line string, toks []string) (opened bool, reply string) {
	if state == nil {
		return false, ""
	}
	ps, ok := state.session.(btwPanelSession)
	if !ok {
		return false, ""
	}
	question := ""
	if len(toks) > 0 && strings.HasPrefix(line, toks[0]) {
		question = strings.TrimSpace(line[len(toks[0]):])
	}
	return openBtwPanel(ctx, renderer, state, ps, question)
}

// btwComposerIdle reports whether reopening a panel would steal work rather
// than present an answer. A panel owns the keyboard and the idle loop defers
// run adoption, continuations and peer turns while one is open, so an empty
// draft alone is not enough: those pending tasks must be clear too. An already
// attached foreground run is safe — the panel is designed to sit above it.
func btwComposerIdle(state *streamState) bool {
	if state == nil || state.panel != nil || state.blockingSlashDepth > 0 || interactiveInputPauseDepth.Load() > 0 ||
		state.agentRosterFocused || state.restoredQueuedSubmissionActive ||
		strings.TrimSpace(state.composer.Text) != "" || strings.TrimSpace(state.composer.DraftText) != "" ||
		len(state.composer.Attachments) > 0 || len(state.composer.PendingPastes) > 0 ||
		state.autoContinueDue != nil || state.autoContinueFor("") != nil || len(state.peerDue) > 0 {
		return false
	}
	if _, waiting := state.nextHeldPeer(); waiting {
		return false
	}
	if state.activeForeground == nil {
		if waiter, ok := state.session.(attachedRunWaiter); ok {
			if _, live := waiter.LiveRunFor(state.sessionID); live {
				return false
			}
		}
	}
	return true
}

// applySideQuestionOutcomeForRequest is what the main loop does when a side
// question lands. Only the matching pending entry settles. An older kept
// outcome may refresh the snapshot behind a newer pending entry, but it never
// closes that entry or gets mistaken for it by question text.
func applySideQuestionOutcomeForRequest(renderer *Renderer, state *streamState, requestID string, out turn.SideQuestionOutcome) {
	if state == nil || renderer == nil {
		return
	}
	ps, _ := state.session.(btwPanelSession)
	if ps != nil && ps.PanelAckSideQuestionNotice(state.sessionID, out.ID) {
		// The person already drained this outcome through /btw before its
		// queued SideQuestionMsg arrived: do not display it a second time.
		return
	}
	if panel := state.panel; panel != nil && panel.kind == "btw" && panel.btw != nil {
		if panel.btw.settle(requestID, out) {
			panel.top = true
			panel.cursor = 0
			drawUIPanel(renderer, state)
			return
		}
		if out.Kept && ps != nil {
			panel.btw.exchanges = append([]turn.SideExchange(nil), ps.PanelSideQuestions(state.sessionID).Exchanges...)
			drawUIPanel(renderer, state)
		}
	}
	// A withdrawn question was taken back by its own panel. It neither reopens
	// nor interrupts whatever question or panel followed it.
	if out.Status == turn.SideQuestionCancelled {
		return
	}
	if state.panel == nil && renderer.viewportMode && btwComposerIdle(state) && ps != nil {
		snap := ps.PanelSideQuestions(state.sessionID)
		if snap.InFlight != nil {
			// A newer question is already running. The late outcome gets its
			// system line, never a live entry that would hide the new question.
			renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
			return
		}
		st := &btwPanelState{session: ps, sessionID: state.sessionID, exchanges: append([]turn.SideExchange(nil), snap.Exchanges...)}
		if !out.Kept {
			st.live = &btwEntry{id: out.ID, requestID: requestID, question: out.Question,
				answer: out.Response, notice: out.Status != turn.SideQuestionAnswered}
		}
		setUIPanelActive(true)
		state.panel = &uiPanel{kind: "btw", btw: st, sessionID: state.sessionID, page: btwPageAnswer, top: true}
		drawUIPanel(renderer, state)
		return
	}
	renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "btw", Content: sideQuestionLandedLine(out), Final: true})
}

// sideQuestionLandedLine is the one line a landed question leaves when no
// panel can show it: the answer is kept, so /btw reads it; an answer that was
// not kept is printed in full, or there would be nowhere to read it again.
func sideQuestionLandedLine(out turn.SideQuestionOutcome) string {
	if out.Kept {
		return "Side question answered. Run /btw to read it."
	}
	if out.Response == "" {
		return "The side question was cancelled."
	}
	return "/btw " + out.Question + "\n\n" + out.Response
}

// btwPanelRows is the panel's cursor-addressable rows: none on the answer
// page, where the arrows scroll the answer; on the actions page, a copy when
// there is an answer to copy, a clear when something is kept, and the way back.
func btwPanelRows(panel *uiPanel) []panelRow {
	if panel == nil || panel.page != btwPageActions || panel.btw == nil {
		return nil
	}
	rows := []panelRow{{label: "Back to the answer", action: panelBtwBack}}
	if cur, ok := panel.btw.current(); ok && cur.answer != "" && !cur.pending {
		rows = append([]panelRow{{label: "Copy the answer", action: panelBtwCopy}}, rows...)
	}
	if len(panel.btw.exchanges) > 0 {
		rows = append(rows[:len(rows)-1], panelRow{label: "Clear the side questions", action: panelBtwClear}, rows[len(rows)-1])
	}
	return rows
}

// panelAcceptBtw runs Enter on the /btw panel: the answer page opens the
// actions, and the actions page runs the highlighted row and returns to the
// answer. Copy puts the answer on the clipboard the way a selection's Ctrl+C
// does; clear drops what the conversation kept and leaves a question still
// being answered alone.
func panelAcceptBtw(renderer *Renderer, panel *uiPanel) {
	if panel == nil || panel.btw == nil {
		return
	}
	st := panel.btw
	if panel.page != btwPageActions {
		st.toggleActions(panel)
		return
	}
	rows := btwPanelRows(panel)
	if panel.cursor >= 0 && panel.cursor < len(rows) {
		switch rows[panel.cursor].action {
		case panelBtwCopy:
			if cur, ok := st.current(); ok && renderer != nil {
				renderer.writeClipboard(cur.answer)
				st.notice = "Copied to clipboard"
			}
		case panelBtwClear:
			st.session.PanelClearSideQuestions(st.sessionID)
			st.exchanges = nil
			st.view = 0
			st.notice = "Side questions cleared"
		case panelBtwBack:
			st.notice = ""
		}
	}
	if st.view >= len(st.entries()) {
		st.view = 0
	}
	panel.page = btwPageAnswer
	panel.cursor = 0
	panel.top = true
}

// btwBack is Esc on the /btw panel: the actions page returns to the answer;
// the answer page closes, and a question still being answered is withdrawn —
// closing the panel is taking the question back. A question the panel only
// adopted (nil cancel) keeps running: the panel reopens on it when it lands.
func (panel *uiPanel) btwBack() bool {
	if panel.btw == nil {
		return false
	}
	if panel.page != btwPageActions {
		panel.btw.cancelPending()
		return false
	}
	panel.btw.toggleActions(panel)
	return true
}

// buildBtwPanel is the /btw panel: the earlier questions above the one on
// screen (five at most, the rest counted), that question, its answer — the
// spinner while it is being answered — and on the actions page the rows that
// act on it.
func buildBtwPanel(b *panelBuilder, panel *uiPanel, spinner string, width int) {
	b.title("Side question")
	st := panel.btw
	if st == nil {
		b.text(panelIndent, "Nothing to show", nil)
		b.hint("Esc to close")
		return
	}
	// A notice — a copy's confirmation, a clear's — is pinned under the
	// title, where the body's scroll can never hide it.
	if st.notice != "" {
		b.subtitle(st.notice)
	}
	entries := st.entries()
	if st.view >= len(entries) {
		st.view = 0
	}
	cur, ok := st.current()
	if st.view > 0 {
		b.subtitle(fmt.Sprintf("(%d newer)", st.view))
	}
	start := st.view + 1
	if rest := len(entries) - btwPanelEarlier - start; rest > 0 {
		b.subtitle(fmt.Sprintf("(+%d earlier)", rest))
	}
	for i := start; i < len(entries) && i < start+btwPanelEarlier; i++ {
		b.text(panelIndent, "/btw "+entries[i].question, &panelHintStyle)
	}
	b.blank()
	if !ok {
		b.text(panelIndent, "Nothing to show", nil)
	} else {
		b.text(panelIndent, "/btw "+cur.question, &panelTitleStyle)
		b.blank()
		switch {
		case cur.pending:
			b.text(panelIndent, spinner+" Answering…", &panelAccentStyle)
		case cur.notice:
			b.text(panelIndent, cur.answer, &panelWarnStyle)
		default:
			// The overlay lays a row out in termWidth - viewportRightPadding
			// cells and the row's lead takes panelIndent of them.
			rowWidth := max(1, width-viewportRightPadding-displayLineWidth(panelIndent))
			for _, line := range btwAnswerLines(cur.answer, rowWidth) {
				b.prelaid(panelIndent, line)
			}
		}
	}
	if panel.page == btwPageActions {
		b.group("Actions")
		for i, row := range btwPanelRows(panel) {
			b.selectable(i == panel.cursor, "", row.label)
		}
		// The focus runs from the selected row to the list's end: the page
		// keeps every action in view, not only the row the cursor starts on
		// at the bottom edge of a long answer.
		if b.focusEnd > b.focusStart {
			b.focusEnd = len(b.body)
		}
		b.hint("↑/↓ to navigate Enter to run Esc to go back")
		return
	}
	hint := "Esc to close"
	if len(entries) > 1 {
		hint += " ←/→ earlier/later"
	}
	if ok && cur.answer != "" && !cur.pending && !cur.notice {
		if len(st.exchanges) > 0 {
			hint += " Enter for copy / clear PgUp/PgDn to scroll"
		} else {
			hint += " Enter for copy PgUp/PgDn to scroll"
		}
	}
	b.hint(hint)
}

// btwAnswerLines is the answer as the transcript would draw it — markdown
// rendered at the panel's width — one row per line and no blank row at
// either end. A row that still runs past the width is kept as it is: the
// layout cuts it.
func btwAnswerLines(answer string, width int) []string {
	if width < 1 {
		width = 1
	}
	text := renderAssistantMarkdownWithWidth(answer, width, DiffThemeUnknown)
	if strings.TrimSpace(text) == "" {
		text = answer
	}
	lines := strings.Split(text, "\n")
	start, end := 0, len(lines)
	for start < end && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if start >= end {
		return []string{""}
	}
	return lines[start:end]
}

// ---- The session's three panel ports ----
//
// They are methods on ChatSession in this file on purpose: the slash command
// files beside them are reorganized often (plan 535 split their tests), and a
// port that belongs to the panel should not have to follow.

// PanelSideQuestions is the /btw panel's read of the engine's record.
func (s *ChatSession) PanelSideQuestions(sessionID string) turn.SideQuestionSnapshot {
	if s == nil || s.Core == nil {
		return turn.SideQuestionSnapshot{}
	}
	return s.Core.SideQuestions(sessionID)
}

// PanelClearSideQuestions drops what the conversation kept.
func (s *ChatSession) PanelClearSideQuestions(sessionID string) {
	if s == nil || s.Core == nil {
		return
	}
	s.Core.ClearSideQuestions(sessionID)
}

// PanelAckSideQuestionNotice removes an unkept outcome after the current
// conversation has displayed it. A scoped notification filtered out because
// the reader switched sessions never reaches this acknowledgement.
func (s *ChatSession) PanelAckSideQuestionNotice(sessionID, outcomeID string) bool {
	st := s.peekTUISessionState(sessionID)
	if st == nil || outcomeID == "" {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for i, id := range st.sideQuestionNoticeDrained {
		if id == outcomeID {
			st.sideQuestionNoticeDrained = append(st.sideQuestionNoticeDrained[:i], st.sideQuestionNoticeDrained[i+1:]...)
			return true
		}
	}
	for i := range st.sideQuestionNotices {
		if st.sideQuestionNotices[i].ID == outcomeID {
			st.sideQuestionNotices = append(st.sideQuestionNotices[:i], st.sideQuestionNotices[i+1:]...)
			return false
		}
	}
	return false
}

// PanelTakeSideQuestionNotices returns and clears the unkept outcomes whose
// session is being read again. They are printed in full; failures, synthetic
// notices and cut-off text otherwise have no engine history to be recovered.
func (s *ChatSession) PanelTakeSideQuestionNotices(sessionID string) []turn.SideQuestionOutcome {
	st := s.peekTUISessionState(sessionID)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	out := append([]turn.SideQuestionOutcome(nil), st.sideQuestionNotices...)
	for _, outcome := range st.sideQuestionNotices {
		if outcome.ID != "" {
			st.sideQuestionNoticeDrained = append(st.sideQuestionNoticeDrained, outcome.ID)
		}
	}
	if len(st.sideQuestionNoticeDrained) > btwNoticeTombstones {
		st.sideQuestionNoticeDrained = append([]string(nil), st.sideQuestionNoticeDrained[len(st.sideQuestionNoticeDrained)-btwNoticeTombstones:]...)
	}
	st.sideQuestionNotices = nil
	return out
}

// PanelAskSideQuestion asks one side question off the main loop and returns
// this surface's request id and what withdraws it. Unkept outcomes are first
// retained on their own tuiTurnState, then announced; if the session filter
// drops that announcement, a later /btw still prints the retained outcome.
func (s *ChatSession) PanelAskSideQuestion(ctx context.Context, sessionID, question string) (string, func()) {
	requestID := fmt.Sprintf("btw-%d", btwRequestSeq.Add(1))
	sid := strings.TrimSpace(sessionID)
	if s == nil || s.Core == nil {
		if s != nil {
			s.notifyUIScoped(sid, SideQuestionMsg{RequestID: requestID, Outcome: turn.SideQuestionOutcome{
				ID: requestID, Status: turn.SideQuestionFailed, Question: question, Response: turn.SideQuestionNoService,
			}})
		}
		return requestID, func() {}
	}
	core := s.Core
	askCtx, cancel := context.WithCancel(ctx)
	go func() {
		defer cancel()
		done := make(chan turn.SideQuestionOutcome, 1)
		go func() { done <- core.AskSideQuestion(askCtx, sid, question) }()
		ticker := time.NewTicker(btwPanelTick)
		defer ticker.Stop()
		for {
			select {
			case out := <-done:
				if out.ID == "" {
					// Busy and pre-board failures have no engine id. The local
					// request id still gives ack/drain exactly one identity.
					out.ID = requestID
				}
				if !out.Kept && out.Status != turn.SideQuestionCancelled {
					st := s.tuiTurnStateFor(sid)
					st.mu.Lock()
					st.sideQuestionNotices = append(st.sideQuestionNotices, out)
					st.mu.Unlock()
				}
				s.notifyUIScoped(sid, SideQuestionMsg{RequestID: requestID, Outcome: out})
				return
			case <-ticker.C:
				s.notifyUIScoped(sid, SideQuestionTickMsg{RequestID: requestID})
			}
		}
	}()
	return requestID, cancel
}
