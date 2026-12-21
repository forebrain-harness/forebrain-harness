package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	statepkg "github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// fakeBtwPanelSession answers the /btw panel's three engine calls from a
// mutable snapshot: an ask records the question and marks it in flight — the
// test settles it through the snapshot or a SideQuestionMsg.
type fakeBtwPanelSession struct {
	*fakeSession
	mu      sync.Mutex
	snap    turn.SideQuestionSnapshot
	asks    []string
	cancels int
	clears  int
	notices []turn.SideQuestionOutcome
	drained []string
	liveRun bool
}

func newFakeBtwPanelSession(exchanges ...turn.SideExchange) *fakeBtwPanelSession {
	return &fakeBtwPanelSession{fakeSession: &fakeSession{}, snap: turn.SideQuestionSnapshot{Exchanges: exchanges}}
}

func (f *fakeBtwPanelSession) PanelSideQuestions(string) turn.SideQuestionSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}

func (f *fakeBtwPanelSession) PanelClearSideQuestions(string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clears++
	f.snap.Exchanges = nil
}

func (f *fakeBtwPanelSession) PanelAckSideQuestionNotice(_ string, outcomeID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, id := range f.drained {
		if id == outcomeID {
			f.drained = append(f.drained[:i], f.drained[i+1:]...)
			return true
		}
	}
	for i := range f.notices {
		if f.notices[i].ID == outcomeID {
			f.notices = append(f.notices[:i], f.notices[i+1:]...)
			return false
		}
	}
	return false
}

func (f *fakeBtwPanelSession) PanelTakeSideQuestionNotices(string) []turn.SideQuestionOutcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]turn.SideQuestionOutcome(nil), f.notices...)
	for _, outcome := range f.notices {
		f.drained = append(f.drained, outcome.ID)
	}
	f.notices = nil
	return out
}

func (f *fakeBtwPanelSession) PanelAskSideQuestion(_ context.Context, _ string, question string) (string, func()) {
	f.mu.Lock()
	f.asks = append(f.asks, question)
	f.snap.InFlight = &turn.SideQuestionInFlight{ID: "in-flight", Question: question}
	requestID := fmt.Sprintf("request-%d", len(f.asks))
	f.mu.Unlock()
	return requestID, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.cancels++
		f.snap.InFlight = nil
	}
}

func (f *fakeBtwPanelSession) LiveRunFor(string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "run-live", f.liveRun
}

func (f *fakeBtwPanelSession) WaitForLiveRun(context.Context, string, string) error { return nil }

func (f *fakeBtwPanelSession) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asks...)
}

// btwTestScreen is a renderer in viewport mode and the stream state a /btw
// panel opens on.
func btwTestScreen(t *testing.T, session Session) (*Renderer, *streamState) {
	t.Helper()
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	state := &streamState{sessionID: "s1", session: session}
	// uiPanelActive is process-wide, and the raw reader of the next test's
	// terminal obeys it: a panel a test leaves open makes that terminal hand
	// its arrows to a panel that is not there and drop what is typed. Every
	// panel test therefore ends with no panel. (Registered after the renderer's
	// own cleanup, so it runs first, while the viewport is still enabled.)
	t.Cleanup(func() { closeUIPanel(renderer, state) })
	return renderer, state
}

// systemFrames are the system frames a renderer was given, in order — what a
// line that lands in the transcript shows.
func systemFrames(renderer *Renderer) []Frame {
	var out []Frame
	for _, block := range renderer.vm.blocks {
		if block.frame.Kind == FrameSystem {
			out = append(out, block.frame)
		}
	}
	return out
}

// btwPanelText is the panel's rows as plain text, run together.
func btwPanelText(panel *uiPanel) string {
	lines, _ := panelTestLines(panel, 100, "⠋")
	return strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
}

func kept(n int) []turn.SideExchange {
	out := make([]turn.SideExchange, n)
	for i := range out {
		out[i] = turn.SideExchange{Question: "question " + string(rune('a'+i)), Answer: "answer " + string(rune('a'+i))}
	}
	return out
}

// applyBtwOutcome drives the normal delivery path for the pending entry. The
// stale-outcome tests call applySideQuestionOutcomeForRequest directly with a
// deliberately older request id.
func applyBtwOutcome(renderer *Renderer, state *streamState, out turn.SideQuestionOutcome) {
	requestID := ""
	if state != nil && state.panel != nil && state.panel.kind == "btw" && state.panel.btw != nil && state.panel.btw.live != nil {
		requestID = state.panel.btw.live.requestID
	}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
}

// The panel shows the question with the spinner while it is being answered,
// then the answer; earlier questions sit above, five at most and the rest
// counted; every row fits the width.
func TestBtwPanelShowsTheQuestionItsAnswerAndEarlierOnes(t *testing.T) {
	session := newFakeBtwPanelSession(kept(7)...)
	renderer, state := btwTestScreen(t, session)
	opened, reply := openBtwPanel(context.Background(), renderer, state, session, "why this approach?")
	if !opened || reply != "" {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	panel := state.panel
	if panel == nil || panel.kind != "btw" || panel.page != btwPageAnswer {
		t.Fatalf("panel = %+v", panel)
	}
	for _, width := range []int{120, 80, 50} {
		lines, focus := panelTestLines(panel, width, "⠋")
		assertRowsFit(t, lines, width)
		joined := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
		for _, want := range []string{
			"Side question",
			"(+2 earlier)",
			"/btw question g", "/btw question f", "/btw question e", "/btw question d", "/btw question c",
			"/btw why this approach?",
			"⠋ Answering…",
			"esc to close ←/→ earlier/later",
		} {
			if !strings.Contains(joined, want) {
				t.Fatalf("width %d: panel missing %q:\n%s", width, want, joined)
			}
		}
		if strings.Contains(joined, "question b") {
			t.Fatalf("width %d: a sixth earlier question is listed:\n%s", width, joined)
		}
		if focus >= 0 {
			t.Fatalf("width %d: the answer page has a selected row:\n%s", width, joined)
		}
	}
	// No action is offered on a question still being answered.
	if rows := panelSelectableRows(panel); len(rows) != 0 {
		t.Fatalf("the answer page offered rows: %+v", rows)
	}

	// The answer lands: the engine records it before reporting the outcome;
	// markdown replaces the spinner, and actions/scroll keys join the hint.
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "why this approach?", Answer: "It reuses the **cache**.\n\n- one\n- two"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{
		ID: "o1", Status: turn.SideQuestionAnswered, Question: "why this approach?", Response: "It reuses the **cache**.\n\n- one\n- two", Kept: true,
	})
	if state.panel != panel {
		t.Fatal("the panel showing the question was replaced")
	}
	text := btwPanelText(panel)
	for _, want := range []string{"/btw why this approach?", "It reuses the cache.", "one", "two", "enter for copy / clear pgup/pgdn to scroll", "(+2 earlier)"} {
		if !strings.Contains(text, want) {
			t.Fatalf("answered panel missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Answering") {
		t.Fatalf("the spinner outlived the answer:\n%s", text)
	}
}

// A kept answer that was not shown in a panel is what a bare /btw reopens;
// a question left to finish on its own is adopted; nothing to show is the
// usage; a second question while one is in flight is refused.
func TestOpenBtwPanelReopensAdoptsAndRefuses(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)

	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); opened || reply != turn.SideQuestionUsage {
		t.Fatalf("bare /btw with nothing to show: opened = %v, reply = %q", opened, reply)
	}
	// No viewport (a pipe, a non-interactive run): neither opened nor a
	// reply, so the line goes on to the engine's text answer.
	plain := NewRenderer(nil, nil)
	if opened, reply := openBtwPanel(context.Background(), plain, state, session, "why?"); opened || reply != "" || len(session.asked()) != 0 {
		t.Fatalf("no viewport: opened = %v, reply = %q asks = %q", opened, reply, session.asked())
	}

	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened || reply != "" {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	if asks := session.asked(); len(asks) != 1 || asks[0] != "why?" {
		t.Fatalf("asks = %q, want the one question", asks)
	}
	// While it is being answered a second question is refused and nothing
	// is asked; a bare /btw adopts the one in flight without asking again.
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, "and this?"); opened || reply != turn.SideQuestionBusyReply {
		t.Fatalf("second question: opened = %v, reply = %q", opened, reply)
	}
	closeUIPanel(renderer, state)
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); !opened || reply != "" {
		t.Fatalf("bare /btw while in flight: opened = %v, reply = %q", opened, reply)
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "Answering…") {
		t.Fatalf("the adopted question is not on screen:\n%s", text)
	}
	if asks := session.asked(); len(asks) != 1 {
		t.Fatalf("adopting asked again: %q", asks)
	}

	// The question landed and was kept while the panel was closed by a
	// modal: a bare /btw shows the answer that was kept.
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); !opened || reply != "" {
		t.Fatalf("bare /btw with history: opened = %v, reply = %q", opened, reply)
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "because") || strings.Contains(text, "Answering") {
		t.Fatalf("the kept answer is not on screen:\n%s", text)
	}
}

// ← and → move between the questions; Enter opens the actions and runs the
// highlighted row; Esc walks back and then closes.
func TestBtwPanelKeysBrowseActAndClose(t *testing.T) {
	session := newFakeBtwPanelSession(kept(3)...)
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not open on the kept questions")
	}
	panel := state.panel
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	if text := btwPanelText(panel); !strings.Contains(text, "/btw question c") {
		t.Fatalf("the newest question is not on screen first:\n%s", text)
	}
	panel.top = false
	panel.cursor = 2
	if !key(hotkeyPanelLeft) || panel.btw.view != 1 {
		t.Fatal("← did not move to the earlier question")
	}
	if !panel.top || panel.cursor != 0 {
		t.Fatalf("← kept the previous entry's scroll/cursor: top=%v cursor=%d", panel.top, panel.cursor)
	}
	if text := btwPanelText(panel); !strings.Contains(text, "/btw question b") || !strings.Contains(text, "(1 newer)") {
		t.Fatalf("the second question is not on screen:\n%s", text)
	}
	if !key(hotkeyPanelRight) || panel.btw.view != 0 {
		t.Fatal("→ did not move back")
	}
	if !key(hotkeyPanelRight) || panel.btw.view != 0 {
		t.Fatal("→ past the newest question moved the view")
	}

	// Enter opens the actions: copy, clear, back.
	if !key(hotkeyPanelAccept) || panel.page != btwPageActions {
		t.Fatalf("Enter did not open the actions: page %q", panel.page)
	}
	rows := panelSelectableRows(panel)
	if len(rows) != 3 || rows[0].action != panelBtwCopy || rows[1].action != panelBtwClear || rows[2].action != panelBtwBack {
		t.Fatalf("action rows = %+v", rows)
	}
	if text := btwPanelText(panel); !strings.Contains(text, "Copy the answer") || !strings.Contains(text, "Clear the side questions") || !strings.Contains(text, "esc to go back") {
		t.Fatalf("actions page:\n%s", text)
	}
	// ← on the actions page still browses; Esc returns to the answer.
	if !key(hotkeyPanelLeft) || panel.page != btwPageActions || panel.btw.view != 1 {
		t.Fatal("← on the actions page did not browse")
	}
	if !key(hotkeyEscapeInterrupt) || panel.page != btwPageAnswer {
		t.Fatalf("Esc did not return to the answer: page %q", panel.page)
	}

	// Clear drops what the conversation kept — the engine is told — and
	// leaves nothing to show.
	if !key(hotkeyPanelTab) || panel.page != btwPageActions {
		t.Fatal("Tab did not open the actions")
	}
	panel.cursor = 1
	if !key(hotkeyPanelAccept) || panel.page != btwPageAnswer {
		t.Fatal("Enter on a row did not return to the answer")
	}
	if session.clears != 1 || len(panel.btw.exchanges) != 0 {
		t.Fatalf("clears = %d, kept = %d", session.clears, len(panel.btw.exchanges))
	}
	if text := btwPanelText(panel); !strings.Contains(text, "Side questions cleared") || !strings.Contains(text, "Nothing to show") {
		t.Fatalf("after the clear:\n%s", text)
	}
	// Esc on the answer page closes; Ctrl+C closes outright from any page.
	if key(hotkeyEscapeInterrupt) {
		t.Fatal("Esc on the answer page kept the panel open")
	}
	if !key(hotkeyPanelAccept) {
		t.Fatal("Enter was swallowed")
	}
	if key(hotkeyInterrupt) {
		t.Fatal("Ctrl+C kept the panel open")
	}
}

// Enter on a long answer keeps the whole action list in view: the rows are
// one block that the follow paint brings on screen, not a single row hidden
// under the folded answer.
func TestBtwPanelActionsAreAllInViewBelowALongAnswer(t *testing.T) {
	long := strings.Repeat("a long answer paragraph that fills the panel body\n\n", 20)
	session := newFakeBtwPanelSession(turn.SideExchange{Question: "why?", Answer: long})
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not open on the kept answer")
	}
	panel := state.panel
	if !handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkeyPanelAccept}) || panel.page != btwPageActions {
		t.Fatalf("Enter did not open the actions: page %q", panel.page)
	}
	const width, rows = 100, 16
	laid := buildUIPanel(panel, "⠋", width+viewportRightPadding).layout(width, rows, 0, true)
	joined := strings.Join(strings.Fields(stripANSI(strings.Join(laid.lines, "\n"))), " ")
	for _, want := range []string{"Actions", "Copy the answer", "Clear the side questions", "Back to the answer"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("the actions page hid %q:\n%s", want, joined)
		}
	}
}

// A copy's confirmation is pinned under the panel title: however long the
// answer and wherever the body is scrolled, the notice stays in view.
func TestBtwPanelNoticeIsPinnedUnderTheTitle(t *testing.T) {
	prev := clipboardWriteText
	clipboardWriteText = func(context.Context, string) error { return nil }
	t.Cleanup(func() { clipboardWriteText = prev })

	long := strings.Repeat("a long answer paragraph that fills the panel body\n\n", 20)
	session := newFakeBtwPanelSession(turn.SideExchange{Question: "why?", Answer: long})
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not open on the kept answer")
	}
	panel := state.panel
	key := func(hotkey inputHotkey) bool {
		return handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey})
	}
	if !key(hotkeyPanelAccept) || panel.page != btwPageActions {
		t.Fatalf("Enter did not open the actions: page %q", panel.page)
	}
	if !key(hotkeyPanelAccept) || panel.page != btwPageAnswer {
		t.Fatalf("Enter on the copy row did not return to the answer: page %q", panel.page)
	}
	if panel.btw.notice != "Copied to clipboard" {
		t.Fatalf("notice = %q", panel.btw.notice)
	}
	const width, rows = 100, 12
	laid := buildUIPanel(panel, "⠋", width+viewportRightPadding).layout(width, rows, 0, true)
	joined := strings.Join(strings.Fields(stripANSI(strings.Join(laid.lines, "\n"))), " ")
	if !strings.Contains(joined, "Side question Copied to clipboard") {
		t.Fatalf("the notice is not pinned under the title:\n%s", joined)
	}
}

// A landed question reaches the panel showing it; with the panel closed it
// reopens on the answer; with another panel up, or nowhere to show an answer
// that was not kept, it leaves one system line.
func TestSideQuestionOutcomeReopensAClosedPanelOrLeavesALine(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	answered := turn.SideQuestionOutcome{ID: "o1", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true}

	// Closed while the answer was on its way: it reopens on the answer. The
	// engine records a kept answer before the outcome is reported, the way
	// the snapshot does here; every kept outcome is recorded before delivery.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the panel did not open")
	}
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, answered)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the panel did not reopen on the landed answer")
	}
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw why?") || !strings.Contains(text, "because") || strings.Contains(text, "Answering") {
		t.Fatalf("reopened panel:\n%s", text)
	}
	if len(state.panel.btw.exchanges) != 1 {
		t.Fatalf("the kept answer did not join the exchanges: %+v", state.panel.btw.exchanges)
	}

	// A second kept answer is also already in the record when its outcome
	// arrives. The panel reloads that record rather than de-duplicating text.
	closeUIPanel(renderer, state)
	session.mu.Lock()
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "and later?", Answer: "this too"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{ID: "o2", Status: turn.SideQuestionAnswered, Question: "and later?", Response: "this too", Kept: true})
	if text := btwPanelText(state.panel); !strings.Contains(text, "/btw and later?") || !strings.Contains(text, "this too") {
		t.Fatalf("reopened on the second kept answer:\n%s", text)
	}
	if ex := state.panel.btw.exchanges; len(ex) != 2 || ex[0].Answer != "because" || ex[1].Answer != "this too" {
		t.Fatalf("exchanges = %+v, want the earlier one then the one that landed, once each", ex)
	}

	// Another panel is up: one line, and the answer stays readable with /btw.
	// A question that failed is not kept, so its sentence is printed in full
	// — there is nowhere else to read it now. A withdrawn one stays silent.
	closeUIPanel(renderer, state)
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "status"}
	var out bytes.Buffer
	lineRenderer := NewRenderer(&out, &out)
	lineRenderer.EnableViewportMode()
	t.Cleanup(lineRenderer.DisableViewportMode)
	for _, landed := range []turn.SideQuestionOutcome{
		{ID: "o3", Status: turn.SideQuestionAnswered, Question: "later?", Response: "this", Kept: true},
		{ID: "o4", Status: turn.SideQuestionFailed, Question: "oops?", Response: "(API error: provider down)"},
	} {
		applyBtwOutcome(lineRenderer, state, landed)
		if state.panel == nil || state.panel.kind != "status" {
			t.Fatalf("a landed answer replaced the panel that was open: %+v", state.panel)
		}
	}
	frames := systemFrames(lineRenderer)
	if len(frames) != 2 {
		t.Fatalf("system frames = %+v, want one per visible outcome", frames)
	}
	applyBtwOutcome(lineRenderer, state, turn.SideQuestionOutcome{ID: "o5", Status: turn.SideQuestionCancelled, Question: "gone?"})
	if len(systemFrames(lineRenderer)) != 2 {
		t.Fatal("a withdrawn question left a line behind")
	}
	for _, frame := range frames {
		if frame.Title != "btw" || !frame.Final {
			t.Fatalf("frame = %+v, want a final system frame titled btw", frame)
		}
	}
	if frames[0].Content != "Side question answered. Run /btw to read it." {
		t.Fatalf("the kept answer's line = %q", frames[0].Content)
	}
	if frames[1].Content != "/btw oops?\n\n(API error: provider down)" {
		t.Fatalf("the failed question's line = %q", frames[1].Content)
	}
}

// The slash line opens the panel while a turn runs or rests, and falls
// through to the engine when the screen cannot show one.
func TestDispatchBtwOpensThePanelOrFallsThroughToTheEngine(t *testing.T) {
	newSetup := func(session Session) (*commandController, *Renderer, *streamState) {
		renderer, state := btwTestScreen(t, session)
		return newCommandController(session, renderer, &stubSelector{}, nil, ""), renderer, state
	}

	session := newFakeBtwPanelSession()
	cmds, renderer, state := newSetup(session)
	// Drive the production active-run entry point: plan 540's temporary
	// cancellable-text branch must be gone, so the panel gets the line.
	dispatchActiveRunInput(context.Background(), nil, nil, nil, nil, session, renderer, NewTracker(), state, nil,
		inputEvent{kind: inputEventLine, line: "/btw why  this?"}, cmds)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatalf("active-run panel = %+v", state.panel)
	}
	if asks := session.asked(); len(asks) != 1 || asks[0] != "why  this?" {
		t.Fatalf("asks = %q, want the question with its spacing", asks)
	}
	// A refusal is a system frame, still handled.
	closeUIPanel(renderer, state)
	var out bytes.Buffer
	refusalRenderer := NewRenderer(&out, &out)
	refusalRenderer.viewportMode = true
	cmds.renderer = refusalRenderer
	handled, _, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, refusalRenderer, NewTracker(), state, "/btw another?", ComposerSubmission{})
	// The viewport folds a long line across its rows, so the sentence is
	// checked by the half of it that stays on one row.
	if !handled || !strings.Contains(stripANSI(out.String()), "A side question is already being answered.") {
		t.Fatalf("a refused question: handled = %v, out = %q", handled, stripANSI(out.String()))
	}

	// No panel on this session: the line is the engine's, unanswered here.
	engineLines := []string{}
	plain := &fakeSession{streamSlashFn: func(_ context.Context, _ string, line string) (SlashOutcome, bool) {
		engineLines = append(engineLines, line)
		return SlashOutcome{Handled: true, Reply: "the engine's answer"}, true
	}}
	cmds, renderer, state = newSetup(plain)
	handled, _, _, _ = dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/btw why?", ComposerSubmission{})
	if !handled || state.panel != nil || len(engineLines) != 1 || engineLines[0] != "/btw why?" {
		t.Fatalf("without the panel: handled = %v, panel = %+v, engine lines = %q", handled, state.panel, engineLines)
	}
}

// batchBtwSession is a /btw panel session in a batch project's terminal: the
// viewer the read-only gate (plan 152) answers.
type batchBtwSession struct {
	*fakeBtwPanelSession
	types map[string]string
}

func (s *batchBtwSession) SessionProjectType(sessionID string) string { return s.types[sessionID] }

// A batch project's terminal is a read-only viewer: /btw is not one of its
// whitelisted commands, so nothing is asked there — the refusal a session
// viewed read-only gets everywhere.
func TestDispatchBtwInABatchViewerIsRefused(t *testing.T) {
	session := &batchBtwSession{
		fakeBtwPanelSession: newFakeBtwPanelSession(),
		types:               map[string]string{"s1": statepkg.ProjectTypeBatch},
	}
	renderer, state := btwTestScreen(t, session)
	cmds := newCommandController(session, renderer, &stubSelector{}, nil, "")
	handled, continueRun, _, _ := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/btw why?", ComposerSubmission{})
	if !handled || continueRun {
		t.Fatalf("handled = %v continue = %v, want handled", handled, continueRun)
	}
	contents := rendererFrameContents(renderer)
	if len(contents) == 0 || contents[len(contents)-1] != batchReadOnlyNotice {
		t.Fatalf("/btw answered %q, want the read-only notice", contents)
	}
	if asks := session.asked(); len(asks) != 0 || state.panel != nil {
		t.Fatalf("asks = %q panel = %+v, want nothing asked and no panel", asks, state.panel)
	}
}

// Closing the panel takes back a question still being answered: Esc and
// Ctrl+C both withdraw it. A question the panel only adopted — one the engine
// is answering for another screen, or for this one before its panel was
// replaced — is not this panel's to withdraw, and closing only closes. A
// withdrawn question reopens nothing.
func TestBtwPanelClosingWithdrawsAQuestionStillBeingAnswered(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	// The main loop closes the panel when the key handler hands it back.
	key := func(hotkey inputHotkey) bool {
		if handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hotkey}) {
			drawUIPanel(renderer, state)
			return true
		}
		closeUIPanel(renderer, state)
		return false
	}

	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the first?"); !opened {
		t.Fatal("the panel did not open")
	}
	if key(hotkeyEscapeInterrupt) {
		t.Fatal("Esc on the answer page kept the panel open")
	}
	if session.cancels != 1 || state.panel != nil {
		t.Fatalf("cancels = %d, panel = %+v: Esc must withdraw the question and close", session.cancels, state.panel)
	}
	// How the engine settled it arrives afterwards: a withdrawn question with
	// no panel showing it neither reopens nor leaves a line.
	var out bytes.Buffer
	lineRenderer := NewRenderer(&out, &out)
	lineRenderer.EnableViewportMode()
	t.Cleanup(lineRenderer.DisableViewportMode)
	applyBtwOutcome(lineRenderer, state, turn.SideQuestionOutcome{ID: "o1", Status: turn.SideQuestionCancelled, Question: "the first?"})
	if state.panel != nil || len(systemFrames(lineRenderer)) != 0 {
		t.Fatalf("a withdrawn question reopened a panel (%+v) or left a line (%+v)", state.panel, systemFrames(lineRenderer))
	}

	// A question adopted from the record: no cancel of its own, so Esc only
	// closes, and its answer reopens the panel when it lands.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); opened || len(session.asks) != 1 {
		t.Fatal("nothing is in flight or kept, so a bare /btw has nothing to open")
	}
	session.mu.Lock()
	session.snap.InFlight = &turn.SideQuestionInFlight{ID: "foreign", Question: "asked elsewhere?"}
	session.mu.Unlock()
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, ""); !opened {
		t.Fatal("the panel did not adopt the question in flight")
	}
	if key(hotkeyEscapeInterrupt) || session.cancels != 1 || state.panel != nil {
		t.Fatalf("an adopted question: cancels = %d, panel = %+v", session.cancels, state.panel)
	}
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = append(session.snap.Exchanges, turn.SideExchange{Question: "asked elsewhere?", Answer: "kept"})
	session.mu.Unlock()
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{ID: "foreign", Status: turn.SideQuestionAnswered, Question: "asked elsewhere?", Response: "kept", Kept: true})
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the landed answer did not reopen the panel")
	}

	// Ctrl+C withdraws too, from the answer page and from the actions page.
	// The engine's record after that landing: the answer kept, nothing in
	// flight.
	session.mu.Lock()
	session.snap.Exchanges = nil
	session.snap.InFlight = nil
	session.mu.Unlock()
	closeUIPanel(renderer, state)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the second?"); !opened {
		t.Fatal("the panel did not open")
	}
	if !key(hotkeyPanelAccept) || state.panel.page != btwPageActions {
		t.Fatal("Enter did not open the actions")
	}
	if key(hotkeyInterrupt) || session.cancels != 2 || state.panel != nil {
		t.Fatalf("Ctrl+C from the actions page: cancels = %d, panel = %+v", session.cancels, state.panel)
	}
	// Withdrawn once, not twice: the cancel is spent when it is used.
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "the third?"); !opened {
		t.Fatal("the panel did not open")
	}
	state.panel.btw.cancelPending()
	state.panel.btw.cancelPending()
	if session.cancels != 3 {
		t.Fatalf("cancels = %d, want the second question's cancel spent once", session.cancels)
	}
}

// A stale outcome cannot settle a newer request with the same text, and two
// identical exchanges both survive because the kept list comes from the
// engine's snapshot rather than question/answer de-duplication.
func TestBtwPanelRejectsAStaleOutcomeAndKeepsIdenticalExchanges(t *testing.T) {
	same := turn.SideExchange{Question: "why?", Answer: "because"}
	session := newFakeBtwPanelSession(same)
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the first question did not open")
	}
	firstRequest := state.panel.btw.live.requestID
	closeUIPanel(renderer, state) // displacement does not withdraw the request
	session.mu.Lock()
	session.snap.InFlight = nil
	session.mu.Unlock()
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the same question asked again did not open")
	}
	secondRequest := state.panel.btw.live.requestID
	if firstRequest == secondRequest {
		t.Fatal("successive questions share a request id")
	}
	applySideQuestionOutcomeForRequest(renderer, state, firstRequest, turn.SideQuestionOutcome{
		ID: "old", Status: turn.SideQuestionFailed, Question: "why?", Response: "old failure",
	})
	if live := state.panel.btw.live; live == nil || !live.pending || live.requestID != secondRequest {
		t.Fatalf("the old outcome settled the new question: %+v", live)
	}
	session.mu.Lock()
	session.snap.Exchanges = []turn.SideExchange{same, same}
	session.snap.InFlight = nil
	session.mu.Unlock()
	applySideQuestionOutcomeForRequest(renderer, state, secondRequest, turn.SideQuestionOutcome{
		ID: "new", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true,
	})
	if state.panel.btw.live != nil || len(state.panel.btw.exchanges) != 2 {
		t.Fatalf("identical exchanges were collapsed: live=%+v exchanges=%+v", state.panel.btw.live, state.panel.btw.exchanges)
	}
}

// An outcome must not steal a draft or postpone the idle loop's own work. A
// run already attached to this loop is the one case where reopening above it
// is safe and intended.
func TestBtwPanelOutcomeDoesNotStealComposerOrDeferWork(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "why?"); !opened {
		t.Fatal("the question did not open")
	}
	requestID := state.panel.btw.live.requestID
	closeUIPanel(renderer, state)
	out := turn.SideQuestionOutcome{ID: "done", Status: turn.SideQuestionAnswered, Question: "why?", Response: "because", Kept: true}
	session.mu.Lock()
	session.snap.InFlight = nil
	session.snap.Exchanges = []turn.SideExchange{{Question: "why?", Answer: "because"}}
	session.mu.Unlock()

	state.composer.DraftText = "unfinished draft"
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer stole a non-empty composer")
	}
	state.composer.DraftText = ""
	state.autoContinueDue = &ComposerSubmission{}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer deferred a due auto-continuation")
	}
	state.autoContinueDue = nil
	session.liveRun = true
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer prevented adoption of a live conversation run")
	}
	state.blockingSlashDepth = 1
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel != nil {
		t.Fatal("the answer opened a panel the blocking-slash input loop cannot drive")
	}
	state.blockingSlashDepth = 0
	state.activeForeground = &foregroundTurn{}
	applySideQuestionOutcomeForRequest(renderer, state, requestID, out)
	if state.panel == nil || state.panel.kind != "btw" {
		t.Fatal("the answer did not reopen above an already attached run")
	}
}

// A cut-off answer is still model answer text, not a one-line synthetic
// notice: markdown and the copy action remain available even though it is not
// kept for the next question.
func TestBtwPanelCutOffAnswerStaysMarkdown(t *testing.T) {
	session := newFakeBtwPanelSession()
	renderer, state := btwTestScreen(t, session)
	if opened, _ := openBtwPanel(context.Background(), renderer, state, session, "long answer?"); !opened {
		t.Fatal("the question did not open")
	}
	applyBtwOutcome(renderer, state, turn.SideQuestionOutcome{
		ID: "cut", Status: turn.SideQuestionAnswered, Question: "long answer?", Response: "cut **short**\n\n- item", Kept: false,
	})
	live := state.panel.btw.live
	if live == nil || live.notice || live.pending {
		t.Fatalf("cut-off entry = %+v", live)
	}
	state.panel.page = btwPageActions
	rows := btwPanelRows(state.panel)
	if len(rows) != 2 || rows[0].action != panelBtwCopy {
		t.Fatalf("cut-off answer lost its copy action: %+v", rows)
	}
}

// An unkept failure delivered while another session is on screen is filtered
// out of that screen but retained on its own conversation until read.
func TestChatSessionBtwPanelRetainsAnOffscreenFailure(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(context.Context, string, string, []turn.SideExchange) (turn.SideQuestionReply, error) {
		return turn.SideQuestionReply{}, fmt.Errorf("provider down")
	}}))
	got := make(chan any, 16)
	cs.PrependUINotify(func(m any) { got <- scopedUINotification(cs, m) })
	cs.SetViewingSession("s2")
	cs.PanelAskSideQuestion(context.Background(), "s1", "why?")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-got:
			if _, tick := m.(SideQuestionTickMsg); tick {
				continue
			}
			if _, ok := consumeSessionScopedUIMsg(m, "s2"); ok {
				t.Fatal("s1's outcome was allowed to paint on s2")
			}
			notices := cs.PanelTakeSideQuestionNotices("s1")
			if len(notices) != 1 || notices[0].Status != turn.SideQuestionFailed || !strings.Contains(notices[0].Response, "provider down") {
				t.Fatalf("retained notices = %+v", notices)
			}
			if again := cs.PanelTakeSideQuestionNotices("s1"); len(again) != 0 {
				t.Fatalf("notices were not drained: %+v", again)
			}
			return
		case <-deadline:
			t.Fatal("the failed outcome never arrived")
		}
	}
}

// Draining an outcome through /btw acknowledges it before the queued copy
// arrives: the late copy neither reopens a panel nor prints a second line.
func TestBtwPanelDrainedOutcomeIsNotDisplayedTwice(t *testing.T) {
	out := turn.SideQuestionOutcome{ID: "failed-1", Status: turn.SideQuestionFailed, Question: "why?", Response: "provider down"}
	session := newFakeBtwPanelSession()
	session.notices = []turn.SideQuestionOutcome{out}
	renderer, state := btwTestScreen(t, session)
	if opened, reply := openBtwPanel(context.Background(), renderer, state, session, ""); opened || reply != turn.SideQuestionUsage {
		t.Fatalf("opened = %v, reply = %q", opened, reply)
	}
	before := len(systemFrames(renderer))
	applySideQuestionOutcomeForRequest(renderer, state, "request-old", out)
	if state.panel != nil || len(systemFrames(renderer)) != before {
		t.Fatalf("drained outcome displayed twice: panel=%+v frames=%d", state.panel, len(systemFrames(renderer)))
	}
}

// With no panel open, a late outcome must not replace a newer in-flight
// question found in the engine snapshot.
func TestBtwPanelLateOutcomeDoesNotHideNewInflight(t *testing.T) {
	session := newFakeBtwPanelSession()
	session.snap.InFlight = &turn.SideQuestionInFlight{ID: "new", Question: "new?"}
	renderer, state := btwTestScreen(t, session)
	applySideQuestionOutcomeForRequest(renderer, state, "old", turn.SideQuestionOutcome{ID: "old", Status: turn.SideQuestionFailed, Question: "old?", Response: "old failure"})
	if state.panel != nil {
		t.Fatalf("the late outcome opened a panel over the new question: %+v", state.panel)
	}
	frames := systemFrames(renderer)
	if len(frames) != 1 || !strings.Contains(frames[0].Content, "old failure") {
		t.Fatalf("late outcome did not leave its own system line: %+v", frames)
	}
}

// Busy has no engine id. The panel port assigns its local request id, so ack
// removes it once and a later /btw does not replay the refusal.
func TestChatSessionBtwPanelBusyOutcomeIsNotReplayed(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	started := make(chan struct{})
	var once sync.Once
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(ctx context.Context, _, _ string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return turn.SideQuestionReply{}, ctx.Err()
	}}))
	got := make(chan any, 32)
	cs.PrependUINotify(func(m any) { got <- m })
	_, cancelFirst := cs.PanelAskSideQuestion(context.Background(), "s1", "first?")
	defer cancelFirst()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the first question never started")
	}
	secondID, _ := cs.PanelAskSideQuestion(context.Background(), "s1", "second?")
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-got:
			msg, ok := m.(SideQuestionMsg)
			if !ok || msg.RequestID != secondID {
				continue
			}
			if msg.Outcome.Status != turn.SideQuestionBusy || msg.Outcome.ID != secondID {
				t.Fatalf("busy outcome = %+v, want id %q", msg.Outcome, secondID)
			}
			renderer := NewRenderer(io.Discard, io.Discard)
			state := &streamState{sessionID: "s1", session: cs}
			applySideQuestionOutcomeForRequest(renderer, state, secondID, msg.Outcome)
			if notices := cs.PanelTakeSideQuestionNotices("s1"); len(notices) != 0 {
				t.Fatalf("busy was replayed: %+v", notices)
			}
			return
		case <-deadline:
			t.Fatal("the busy outcome never arrived")
		}
	}
}

// The session's port is the engine's board: the read and the clear go
// straight to it, and a question asked off the main loop comes back as a
// SideQuestionMsg carrying how the engine settled it.
func TestChatSessionBtwPanelPortTalksToTheEngine(t *testing.T) {
	cs := sessionEnv{Home: t.TempDir()}.session()
	t.Cleanup(cs.stopUINotificationDispatcher)
	// The request honours its context the way the real one does: a withdrawn
	// question reports the cancellation. Errors cross the channel rather than
	// calling Fatal from a background goroutine.
	cs.Core = turn.New(turn.WithSideQuestions(turn.SideQuestionConfig{Ask: func(ctx context.Context, sessionID, question string, _ []turn.SideExchange) (turn.SideQuestionReply, error) {
		if sessionID != "s1" {
			return turn.SideQuestionReply{}, fmt.Errorf("the engine was asked for %q", sessionID)
		}
		if err := ctx.Err(); err != nil {
			return turn.SideQuestionReply{}, err
		}
		return turn.SideQuestionReply{Answer: "a side answer"}, nil
	}}))
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 0 || snap.InFlight != nil {
		t.Fatalf("empty snapshot = %+v", snap)
	}
	got := make(chan any, 16)
	cs.PrependUINotify(func(m any) { got <- m })
	cs.PanelAskSideQuestion(context.Background(), "s1", "why?")

	// settled skips repaint ticks until the outcome arrives, under one
	// deadline shared by every iteration.
	settled := func(what string) turn.SideQuestionOutcome {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case m := <-got:
				switch msg := m.(type) {
				case SideQuestionTickMsg:
					continue
				case SideQuestionMsg:
					return msg.Outcome
				default:
					t.Fatalf("%s: the UI got %T instead of a side question", what, m)
				}
			case <-deadline.C:
				t.Fatalf("%s never reached the UI", what)
				return turn.SideQuestionOutcome{}
			}
		}
	}
	out := settled("the answered question")
	if out.Status != turn.SideQuestionAnswered || !out.Kept || out.Response != "a side answer" || out.Question != "why?" {
		t.Fatalf("outcome = %+v", out)
	}
	// The engine kept it.
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 1 || snap.Exchanges[0].Answer != "a side answer" {
		t.Fatalf("snapshot after the answer = %+v", snap)
	}
	// The cancel the port returns withdraws the question: the engine settles
	// it as cancelled, keeps nothing, and the UI is told.
	_, cancel := cs.PanelAskSideQuestion(context.Background(), "s1", "take it back?")
	cancel()
	out = settled("the withdrawn question")
	if out.Status != turn.SideQuestionCancelled || out.Kept || out.Question != "take it back?" {
		t.Fatalf("withdrawn outcome = %+v", out)
	}
	if snap := cs.PanelSideQuestions("s1"); len(snap.Exchanges) != 1 || snap.InFlight != nil {
		t.Fatalf("snapshot after the withdraw = %+v, want the one kept answer and nothing in flight", snap)
	}
	// A session with no engine answers nothing and asks nothing; its cancel
	// is a no-op rather than a nil func.
	bare := &ChatSession{}
	_, cancelBare := bare.PanelAskSideQuestion(context.Background(), "s1", "why?")
	cancelBare()
	if snap := bare.PanelSideQuestions("s1"); snap.Exchanges != nil || snap.InFlight != nil {
		t.Fatalf("a session with no engine answered %+v", snap)
	}
}
