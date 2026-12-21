package tui

// session_anchors_test.go covers the TUI session anchors (plan 549): the
// derived title/reply fields, the reading-line and navigation-cursor rules,
// the right-edge rail, the Ctrl+O list panel and the Alt+↑/↓ jumps.
//
// These tests set the package-level terminal size and the process-wide
// uiPanelActive flag, so none of them may run in parallel and every panel
// test cleans the flag up.

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// TestAnchorTitleAndReplySnippet pins the derived fields: the prompt's first
// non-empty line with whitespace collapsed and cut at 160 runes, and the
// reply's markdown reduced to one paragraph of at most 300 runes.
func TestAnchorTitleAndReplySnippet(t *testing.T) {
	longTitle := strings.Repeat("字", anchorTitleLimit+10)
	if got := anchorTitle("\n  第一   行\t提问  \n第二行"); got != "第一 行 提问" {
		t.Fatalf("anchorTitle = %q, want the collapsed first line", got)
	}
	if got := anchorTitle("  \n\t\n"); got != "" {
		t.Fatalf("anchorTitle of blank content = %q, want empty", got)
	}
	if got := anchorTitle(longTitle); got != strings.Repeat("字", anchorTitleLimit)+"…" {
		t.Fatalf("anchorTitle did not cut at %d runes: %q", anchorTitleLimit, got)
	}
	if got := anchorTitle(strings.Repeat("a", anchorTitleLimit)); got != strings.Repeat("a", anchorTitleLimit) {
		t.Fatalf("anchorTitle cut a title that fit: %q", got)
	}

	markdown := strings.Join([]string{
		"```go",
		"code line",
		"```",
		"## 标题",
		"> 引用",
		"- 列表",
		"1. 条目",
		"见 [文档](https://x) 与 `代码`",
		"**粗体** *斜体* __下划线__",
	}, "\n")
	want := "code line 标题 引用 列表 条目 见 文档 与 代码 粗体 斜体 下划线"
	if got := anchorReplySnippet(markdown); got != want {
		t.Fatalf("anchorReplySnippet(markdown) = %q, want %q", got, want)
	}
	if got := anchorReplySnippet("~~~\ntilde fence\n~~~\n纯文本 保持 不变"); got != "tilde fence 纯文本 保持 不变" {
		t.Fatalf("anchorReplySnippet(plain) = %q", got)
	}
	long := strings.Repeat("答", anchorReplyLimit+20)
	if got := anchorReplySnippet(long); got != strings.Repeat("答", anchorReplyLimit)+"…" {
		t.Fatalf("anchorReplySnippet did not cut at %d runes: %d runes", anchorReplyLimit, len([]rune(got)))
	}
	if got := anchorReplySnippet("   "); got != "" {
		t.Fatalf("anchorReplySnippet of blank text = %q, want empty", got)
	}
}

// TestAnchorsFromViewAndExcerpts pins which blocks are anchors and that the
// paint path carries layout facts only: the title and reply are derived just
// when the list asks for them.
func TestAnchorsFromViewAndExcerpts(t *testing.T) {
	var vm viewModel
	first := vm.append(Frame{Kind: FrameUser, Title: "you", Content: "第一条 提问", Anchor: true})
	vm.append(Frame{Kind: FrameAssistant, Final: true, Content: "**答复一**\n- 细节"})
	vm.append(Frame{Kind: FrameUser, Title: "peer", Content: "peer 的消息"})
	vm.append(Frame{Kind: FrameUser, Title: "you", Content: "   "})
	second := vm.append(Frame{Kind: FrameUser, Title: "you", Content: "第二条 提问\n第二行", Anchor: true})
	vm.append(Frame{Kind: FrameAssistant, Content: "进行中的答复"})
	vm.append(Frame{Kind: FrameAssistant, Final: true, Content: "最终答复二"})

	vr := renderViewport(&vm, 80, 24, 0, DiffThemeDark)
	anchors := anchorsFromView(&vm, vr)
	if len(anchors) != 2 {
		t.Fatalf("anchors = %d, want 2: %+v", len(anchors), anchors)
	}
	for i, a := range anchors {
		if a.title != "" || a.reply != "" {
			t.Fatalf("anchor %d derived excerpts on the layout pass: %+v", i, a)
		}
	}
	if anchors[0].blockID != first.id || anchors[1].blockID != second.id {
		t.Fatalf("anchor block ids = %d,%d want %d,%d", anchors[0].blockID, anchors[1].blockID, first.id, second.id)
	}
	for i, b := range []*viewBlock{first, second} {
		span, ok := vr.spanForBlock(b.id)
		if !ok {
			t.Fatalf("block %d has no span", b.id)
		}
		if anchors[i].row != span.startRow || anchors[i].rowCount != span.rowCount {
			t.Fatalf("anchor %d layout = (%d,%d), want (%d,%d)", i, anchors[i].row, anchors[i].rowCount, span.startRow, span.rowCount)
		}
	}

	withExcerpts := anchorEntriesWithExcerpts(&vm, anchors)
	if len(withExcerpts) != 2 {
		t.Fatalf("with excerpts = %d entries, want 2", len(withExcerpts))
	}
	if withExcerpts[0].title != "第一条 提问" {
		t.Fatalf("first title = %q", withExcerpts[0].title)
	}
	if !strings.Contains(withExcerpts[0].reply, "答复一 细节") || strings.Contains(withExcerpts[0].reply, "答复二") {
		t.Fatalf("first reply = %q, want 答复一 细节 and nothing from the second turn", withExcerpts[0].reply)
	}
	if withExcerpts[1].title != "第二条 提问" {
		t.Fatalf("second title = %q, want the first line only", withExcerpts[1].title)
	}
	if withExcerpts[1].reply != "最终答复二" {
		t.Fatalf("second reply = %q, want 最终答复二", withExcerpts[1].reply)
	}
	// The input slice is left untouched.
	if anchors[0].title != "" || anchors[1].reply != "" {
		t.Fatalf("anchorEntriesWithExcerpts modified its input: %+v", anchors)
	}
}

// TestActiveAnchorIndex pins the shared reading-line rule.
func TestActiveAnchorIndex(t *testing.T) {
	rows := []int{10, 30, 50}
	if got := activeAnchorIndex(rows, 40); got != 1 {
		t.Fatalf("activeAnchorIndex(40) = %d, want 1", got)
	}
	if got := activeAnchorIndex(rows, 5); got != 0 {
		t.Fatalf("activeAnchorIndex(5) = %d, want 0", got)
	}
	if got := activeAnchorIndex(rows, 80); got != 2 {
		t.Fatalf("activeAnchorIndex(80) = %d, want 2", got)
	}
	if got := activeAnchorIndex(nil, 80); got != -1 {
		t.Fatalf("activeAnchorIndex of no anchors = %d, want -1", got)
	}
}

// TestAnchorJumpActionRoundTrip pins the anchor-list row action encoding.
func TestAnchorJumpActionRoundTrip(t *testing.T) {
	if got := anchorJumpAction(3); got != "anchor:3" {
		t.Fatalf("anchorJumpAction(3) = %q", got)
	}
	if idx, ok := parseAnchorJumpAction("anchor:3"); !ok || idx != 3 {
		t.Fatalf("parseAnchorJumpAction(anchor:3) = %d,%v", idx, ok)
	}
	for _, bad := range []string{"anchor:-1", "anchor:x", "peers", ""} {
		if idx, ok := parseAnchorJumpAction(bad); ok {
			t.Fatalf("parseAnchorJumpAction(%q) = %d, want failure", bad, idx)
		}
	}
}

// TestAnchorFrameMarking pins which frames carry Frame.Anchor: the person's
// own words do, and peer messages, subagent prompts and everything else do
// not.
func TestAnchorFrameMarking(t *testing.T) {
	hasAnchor := func(frames []Frame) bool {
		for _, f := range frames {
			if f.Anchor {
				return true
			}
		}
		return false
	}

	// Replayed conversation message: the person's own.
	res := (&Reducer{}).Reduce(NewMessageMsg{Msg: Message{Kind: MsgKindUser, Content: "hi"}})
	found := false
	for _, f := range res.Frames {
		if f.Kind == FrameUser && f.Anchor {
			found = true
		}
	}
	if !found {
		t.Fatalf("MsgKindUser replayed no anchored FrameUser: %+v", res.Frames)
	}

	// A message the person sent a subagent is an anchor; a peer letter is
	// drawn as the peer's card and carries none.
	own := (&Reducer{}).Reduce(SubagentInputDeliveredMsg{AgentID: "a", Text: "steer", Origin: ""})
	if !hasAnchor(own.Frames) {
		t.Fatalf("person-sent subagent input not anchored: %+v", own.Frames)
	}
	peer := (&Reducer{}).Reduce(SubagentInputDeliveredMsg{AgentID: "a", Text: "letter", Origin: state.MessageOriginPeer})
	if hasAnchor(peer.Frames) {
		t.Fatalf("peer subagent input anchored: %+v", peer.Frames)
	}

	// The dispatch prompt is not something the person typed.
	prompts := (&Reducer{}).subagentPromptFrames(SubagentSpawnedMsg{AgentID: "a", Task: "任务"})
	if len(prompts) == 0 {
		t.Fatal("subagentPromptFrames returned nothing")
	}
	for _, f := range prompts {
		if f.Kind != FrameUser || f.Anchor {
			t.Fatalf("dispatch prompt = %+v, want a FrameUser without Anchor", f)
		}
	}

	// An assistant frame is never an anchor.
	if f := (&Reducer{}).buildFrame(FrameAssistant, "", Message{Content: "x"}); f.Anchor {
		t.Fatalf("assistant frame anchored: %+v", f)
	}
}

// appendAnchorTurn renders one anchor prompt and its reply. The reply is
// replyLines list items — one rendered row each, where a plain paragraph
// would fold back onto a single line — so a turn is replyLines+4 rows tall:
// replyLines long enough pushes the transcript past one screen, which is
// what lets the reading line and the newest anchor disagree.
func appendAnchorTurn(r *Renderer, prompt string, replyLines int) {
	r.RenderFrame(Frame{Kind: FrameUser, Title: "you", Content: prompt, Final: true, Anchor: true})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: strings.Repeat("- 答复正文\n", replyLines), Final: true})
}

// anchorHitFor returns the rail hit of the anchor at index, or fails.
func anchorHitFor(t *testing.T, r *Renderer, index int) shownAnchor {
	t.Helper()
	for _, h := range r.vpAnchorHits {
		if h.index == index {
			return h
		}
	}
	t.Fatalf("anchor %d has no rail tick on screen: %+v", index, r.vpAnchorHits)
	return shownAnchor{}
}

// anchorActiveTickRows lists the body rows that paint the active tick ▌.
func anchorActiveTickRows(r *Renderer) []int {
	var rows []int
	for row := 0; row < r.vpBodyHeight && row < len(r.vpPainted); row++ {
		if strings.Contains(r.vpPainted[row], "▌") {
			rows = append(rows, row)
		}
	}
	return rows
}

// draftComposer pins the composer to one typed line so bodyHeight stays put
// across a test's renders.
func draftComposer(r *Renderer) {
	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "draft", Cursor: &cursor})
}

// TestSessionAnchorRailPaintsTicks pins the rail: one tick per anchor in the
// rail's window at a fixed pitch, vertically centred in the body, two cells
// wide for the hit span at the history region's right edge, the active one ▌
// and the rest ▏, and no CUP on any row without a tick.
func TestSessionAnchorRailPaintsTicks(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 7)
	appendAnchorTurn(r, "第二条 提问", 7)
	appendAnchorTurn(r, "第三条 提问", 7)
	if len(r.vpAnchors) != 3 {
		t.Fatalf("anchors = %d, want 3", len(r.vpAnchors))
	}
	if len(r.vpAnchorHits) != 3 {
		t.Fatalf("rail ticks on screen = %d, want 3: %+v", len(r.vpAnchorHits), r.vpAnchorHits)
	}
	span := (3-1)*anchorRailPitch + 1
	top := (r.vpBodyHeight - span) / 2
	for i, hit := range r.vpAnchorHits {
		if hit.index != i {
			t.Fatalf("hit %d index = %d, want %d", i, hit.index, i)
		}
		if want := top + i*anchorRailPitch; hit.span.row != want {
			t.Fatalf("hit %d row = %d, want the centred rail row %d", hit.index, hit.span.row, want)
		}
		if hit.span.startCol != 118 || hit.span.endCol != 120 {
			t.Fatalf("hit %d span = %+v, want cols [118,120)", hit.index, hit.span)
		}
		painted := r.vpPainted[hit.span.row]
		if !strings.Contains(painted, fmt.Sprintf("\x1b[%d;120H", hit.span.row+1)) {
			t.Fatalf("row %d carries no tick CUP: %q", hit.span.row, painted)
		}
		if hit.index == r.highlightedAnchorLocked() {
			if !strings.Contains(painted, "▌") {
				t.Fatalf("highlighted anchor %d is not ▌: %q", hit.index, painted)
			}
			continue
		}
		if !strings.Contains(painted, "▏") || strings.Contains(painted, "▌") {
			t.Fatalf("non-active anchor %d is not ▏: %q", hit.index, painted)
		}
	}
	activeRows := anchorActiveTickRows(r)
	if len(activeRows) != 1 {
		t.Fatalf("▌ painted on %d rows (%v), want exactly one", len(activeRows), activeRows)
	}
	if want := anchorHitFor(t, r, r.highlightedAnchorLocked()).span.row; activeRows[0] != want {
		t.Fatalf("▌ on row %d, want the highlighted anchor's row %d", activeRows[0], want)
	}
	for row := 0; row < r.vpBodyHeight; row++ {
		if row >= len(r.vpPainted) {
			break
		}
		isAnchorRow := false
		for _, hit := range r.vpAnchorHits {
			if hit.span.row == row {
				isAnchorRow = true
			}
		}
		if !isAnchorRow && strings.Contains(r.vpPainted[row], ";120H") {
			t.Fatalf("row %d carries a rail CUP without an anchor: %q", row, r.vpPainted[row])
		}
	}
}

// TestSessionAnchorRailNeedsTwoAnchors pins the threshold: one anchor draws
// no rail at all and registers no hit.
func TestSessionAnchorRailNeedsTwoAnchors(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "唯一一条 提问", 4)
	if len(r.vpAnchors) != 1 {
		t.Fatalf("anchors = %d, want 1", len(r.vpAnchors))
	}
	if len(r.vpAnchorHits) != 0 {
		t.Fatalf("rail drew %d ticks with one anchor: %+v", len(r.vpAnchorHits), r.vpAnchorHits)
	}
	for row := 0; row < r.vpBodyHeight && row < len(r.vpPainted); row++ {
		if strings.Contains(r.vpPainted[row], ";120H") {
			t.Fatalf("row %d carries a rail CUP with one anchor: %q", row, r.vpPainted[row])
		}
	}
	appendAnchorTurn(r, "第二条 提问", 4)
	if len(r.vpAnchorHits) != 2 {
		t.Fatalf("rail ticks = %d after the second anchor, want 2", len(r.vpAnchorHits))
	}
}

// TestSessionAnchorRailActiveFollowsReadingLine pins the reading-line rule on
// screen: the active tick is the last anchor whose card starts at or above
// the transcript body's middle, recomputed on every paint.
func TestSessionAnchorRailActiveFollowsReadingLine(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	// Turns of 20, 20 and 12 rows: at the top the reading line sits above the
	// second anchor's card, and at the bottom above the third's.
	appendAnchorTurn(r, "第一条 提问", 16)
	appendAnchorTurn(r, "第二条 提问", 16)
	appendAnchorTurn(r, "第三条 提问", 8)

	r.ViewportScroll(-1000)
	if r.vpAnchorCursor != -1 {
		t.Fatalf("scrolling set the navigation cursor to %d", r.vpAnchorCursor)
	}
	if r.vpActiveAnchor != 0 {
		t.Fatalf("at the top the reading-line anchor = %d, want 0 (anchors %v)", r.vpActiveAnchor, anchorRowsOf(r.vpAnchors))
	}
	if rows := anchorActiveTickRows(r); len(rows) != 1 || rows[0] != anchorHitFor(t, r, 0).span.row {
		t.Fatalf("at the top the active tick is on rows %v, want anchor 0's row %d", rows, anchorHitFor(t, r, 0).span.row)
	}

	r.ViewportScroll(1000)
	want := activeAnchorIndex(anchorRowsOf(r.vpAnchors), r.vpLastRender.firstRow+r.vpBodyHeight/2)
	if r.vpActiveAnchor != want {
		t.Fatalf("at the bottom the reading-line anchor = %d, want %d", r.vpActiveAnchor, want)
	}
	if want == 2 {
		t.Fatalf("fixture: the reading line landed on the newest anchor (rows %v, firstRow %d)", anchorRowsOf(r.vpAnchors), r.vpLastRender.firstRow)
	}
	if rows := anchorActiveTickRows(r); len(rows) != 1 || rows[0] != anchorHitFor(t, r, want).span.row {
		t.Fatalf("at the bottom the active tick is on rows %v, want anchor %d's row %d", rows, want, anchorHitFor(t, r, want).span.row)
	}
}

// TestAnchorRailSlots pins the rail's layout: a window of at most
// bodyHeight/anchorRailPitch anchors, centred on the highlighted one and
// clamped to the list's ends, the ticks themselves centred vertically in the
// body at a fixed pitch.
func TestAnchorRailSlots(t *testing.T) {
	indices := func(slots []anchorRailSlot) []int {
		out := make([]int, len(slots))
		for i, s := range slots {
			out[i] = s.index
		}
		return out
	}
	rows := func(slots []anchorRailSlot) []int {
		out := make([]int, len(slots))
		for i, s := range slots {
			out[i] = s.row
		}
		return out
	}
	equal := func(name string, got, want []int) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s = %v, want %v", name, got, want)
		}
	}

	// Fewer anchors than the body can hold: all of them, centred as a block.
	few := anchorRailSlots(3, 1, 35)
	equal("few indices", indices(few), []int{0, 1, 2})
	equal("few rows", rows(few), []int{15, 17, 19})

	// More anchors than fit: a centred window, clamped at both ends.
	many := anchorRailSlots(40, 20, 20)
	if len(many) != 10 {
		t.Fatalf("many slots = %d, want 10 (body 20 / pitch %d)", len(many), anchorRailPitch)
	}
	equal("many indices", indices(many), []int{16, 17, 18, 19, 20, 21, 22, 23, 24, 25})
	equal("many rows", rows(many), []int{0, 2, 4, 6, 8, 10, 12, 14, 16, 18})
	equal("first indices", indices(anchorRailSlots(40, 0, 20)), []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	equal("last indices", indices(anchorRailSlots(40, 39, 20)), []int{30, 31, 32, 33, 34, 35, 36, 37, 38, 39})

	// Degenerate bodies and lists.
	if got := anchorRailSlots(0, 0, 40); len(got) != 0 {
		t.Fatalf("no anchors gave slots %+v", got)
	}
	one := anchorRailSlots(5, 2, 1)
	if len(one) != 1 || one[0].index != 2 || one[0].row != 0 {
		t.Fatalf("body 1 slots = %+v, want one slot at row 0 for anchor 2", one)
	}
	if got := anchorRailSlots(5, 2, 0); len(got) != 0 {
		t.Fatalf("body 0 gave slots %+v", got)
	}
}

// TestSessionAnchorRailStaysVisibleInALongSession pins the long-session
// contract: the rail still shows a window of ticks when every prompt card is
// scrolled off screen, the newest anchor is lit while the reading line sits
// below all of them, and clicking an older tick jumps to its off-screen
// anchor. A tick drawn only beside an on-screen prompt card would leave a
// long session with no rail at all, or one tick beside the message already in
// view.
func TestSessionAnchorRailStaysVisibleInALongSession(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	for i := 0; i < 10; i++ {
		appendAnchorTurn(r, fmt.Sprintf("第%d条 提问", i+1), 8)
	}
	appendAnchorTurn(r, "最后一条 提问", 60)
	r.ViewportScroll(1000)
	if len(r.vpAnchors) != 11 {
		t.Fatalf("anchors = %d, want 11", len(r.vpAnchors))
	}
	for i, a := range r.vpAnchors {
		if screen := a.row - r.vpLastRender.firstRow; screen >= 0 && screen < r.vpBodyHeight {
			t.Fatalf("fixture: anchor %d card starts on screen at row %d; want all off screen", i, screen)
		}
	}
	if len(r.vpAnchorHits) != len(r.vpAnchors) {
		t.Fatalf("rail ticks = %d, want all %d anchors (anchors %+v)", len(r.vpAnchorHits), len(r.vpAnchors), r.vpAnchors)
	}
	last := len(r.vpAnchors) - 1
	if r.highlightedAnchorLocked() != last {
		t.Fatalf("highlighted anchor = %d, want the newest %d", r.highlightedAnchorLocked(), last)
	}
	if row := anchorHitFor(t, r, last).span.row; !strings.Contains(r.vpPainted[row], "▌") {
		t.Fatalf("newest anchor tick is not ▌: %q", r.vpPainted[row])
	}
	older := r.vpAnchorHits[0].index
	if older >= last {
		t.Fatalf("rail window = %+v, want earlier anchors before the newest", r.vpAnchorHits)
	}
	if !r.ViewportClickToggle(119, r.vpAnchorHits[0].span.row) {
		t.Fatal("clicking a rail tick did not move the view")
	}
	if r.vpAnchorCursor != older {
		t.Fatalf("cursor = %d, want the clicked anchor %d", r.vpAnchorCursor, older)
	}
	if screen := r.vpAnchors[older].row - r.vpLastRender.firstRow; screen < 0 || screen >= r.vpBodyHeight {
		t.Fatalf("the clicked anchor card is not on screen after the jump: row %d", screen)
	}
}

// TestSessionAnchorRailWindowFollowsTheHighlightedAnchor pins the window when
// the anchors outnumber the ticks the body holds: it is a window of the list
// centred on the highlighted anchor, clamped at both ends, and it follows the
// navigation cursor as the anchors are stepped.
func TestSessionAnchorRailWindowFollowsTheHighlightedAnchor(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	for i := 0; i < 30; i++ {
		appendAnchorTurn(r, fmt.Sprintf("第%d条 提问", i+1), 6)
	}
	most := r.vpBodyHeight / anchorRailPitch
	if len(r.vpAnchors) <= most {
		t.Fatalf("fixture: anchors %d <= window capacity %d", len(r.vpAnchors), most)
	}
	windowIndices := func() []int {
		out := make([]int, len(r.vpAnchorHits))
		for i, hit := range r.vpAnchorHits {
			out[i] = hit.index
		}
		return out
	}

	r.ViewportJumpToAnchor(0)
	if got, want := windowIndices(), func() []int {
		out := make([]int, most)
		for i := range out {
			out[i] = i
		}
		return out
	}(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("window at anchor 0 = %v, want %v", got, want)
	}

	r.ViewportJumpToAnchor(10)
	want := make([]int, most)
	for i := range want {
		want[i] = 10 - (most-1)/2 + i
	}
	if got := windowIndices(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("window at anchor 10 = %v, want %v", got, want)
	}
	if row := anchorHitFor(t, r, 10).span.row; !strings.Contains(r.vpPainted[row], "▌") {
		t.Fatalf("highlighted anchor 10 is not ▌: %q", r.vpPainted[row])
	}

	last := len(r.vpAnchors) - 1
	r.ViewportJumpToAnchor(last)
	want = make([]int, most)
	for i := range want {
		want[i] = last - most + 1 + i
	}
	if got := windowIndices(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("window at the last anchor = %v, want %v", got, want)
	}
}

// TestSessionAnchorRailStaysBesideDrawer pins that an open todo drawer keeps
// the rail on the history region's own right edge, left of the divider.
func TestSessionAnchorRailStaysBesideDrawer(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	r.RenderFrame(planDrawerTestFrame())
	appendAnchorTurn(r, "第一条 提问", 4)
	appendAnchorTurn(r, "第二条 提问", 4)
	appendAnchorTurn(r, "第三条 提问", 4)
	planDrawerOpenForTest(t, r)
	if !r.vpDrawerOpen {
		t.Fatal("the drawer did not stay open over the anchored transcript")
	}
	if len(r.vpAnchors) < 2 {
		t.Fatalf("anchors = %d, want at least 2 for a rail", len(r.vpAnchors))
	}
	if len(r.vpAnchorHits) == 0 {
		t.Fatalf("no rail tick on screen beside the drawer: anchors %+v", r.vpAnchors)
	}
	left := r.vpDrawerLayout.leftWidth
	for _, hit := range r.vpAnchorHits {
		if hit.span.endCol > left {
			t.Fatalf("tick %d span %+v reaches into the drawer at col %d", hit.index, hit.span, left)
		}
		if !strings.Contains(r.vpPainted[hit.span.row], fmt.Sprintf("\x1b[%d;%dH", hit.span.row+1, left)) {
			t.Fatalf("tick %d row %d has no CUP on the history region's edge column %d: %q", hit.index, hit.span.row, left, r.vpPainted[hit.span.row])
		}
	}
}

// TestSessionAnchorHoverHighlightsTick pins the rail hover: the tick under
// the pointer turns █, a repeated report on the same cell writes nothing, and
// leaving the rail restores ▏ and clears the hover state.
func TestSessionAnchorHoverHighlightsTick(t *testing.T) {
	r, out := newPlanDrawerScreenWithOut(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 7)
	appendAnchorTurn(r, "第二条 提问", 7)
	appendAnchorTurn(r, "第三条 提问", 7)
	hit := anchorHitFor(t, r, 0)
	drainCaretRequest()

	r.ViewportHover(119, hit.span.row)
	if r.vpControlHover != hoverTargetAnchor || r.vpHoverAnchor != 0 {
		t.Fatalf("hover state = control %d anchor %d, want the rail tick 0", r.vpControlHover, r.vpHoverAnchor)
	}
	if !strings.Contains(r.vpPainted[hit.span.row], "█") {
		t.Fatalf("hovered tick is not █: %q", r.vpPainted[hit.span.row])
	}

	out.Reset()
	for i := 0; i < 20; i++ {
		r.ViewportHover(119, hit.span.row)
	}
	if out.Len() != 0 {
		t.Fatalf("20 repeated hover reports on the same tick wrote %d bytes", out.Len())
	}

	r.ViewportHover(10, hit.span.row)
	if r.vpHoverAnchor != -1 || r.vpControlHover != hoverTargetNone {
		t.Fatalf("leaving the rail left hover state control %d anchor %d", r.vpControlHover, r.vpHoverAnchor)
	}
	if got := r.vpPainted[hit.span.row]; !strings.Contains(got, "▏") || strings.Contains(got, "█") {
		t.Fatalf("row did not return to the plain tick: %q", got)
	}
}

// TestSessionAnchorClickJumpsAndCenters pins that clicking a rail tick jumps
// to that anchor, centers it, clears the selection and keeps the highlight on
// it through the navigation cursor even when the reading line points at an
// earlier anchor.
func TestSessionAnchorClickJumpsAndCenters(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 10)
	appendAnchorTurn(r, "第二条 提问", 10)
	appendAnchorTurn(r, "第三条 提问", 10)
	if r.vpAnchorCursor != -1 {
		t.Fatalf("cursor = %d before any jump, want -1", r.vpAnchorCursor)
	}
	hit2 := anchorHitFor(t, r, 2)
	if !r.ViewportClickToggle(119, hit2.span.row) {
		t.Fatal("a click on the rail tick did not change the view")
	}
	a := r.vpAnchors[2]
	maxOffset := r.vpLastRender.maxScrollOffset()
	want := a.row - maxInt(0, (r.vpBodyHeight-a.rowCount)/2)
	if want < 0 {
		want = 0
	}
	if want > maxOffset {
		want = maxOffset
	}
	if r.vpScrollOffset != want {
		t.Fatalf("scroll offset = %d, want the centered target %d", r.vpScrollOffset, want)
	}
	if r.selectStartRow >= 0 {
		t.Fatalf("selection not cleared: start row %d", r.selectStartRow)
	}
	if r.vpAnchorCursor != 2 {
		t.Fatalf("navigation cursor = %d, want 2", r.vpAnchorCursor)
	}
	hit2 = anchorHitFor(t, r, 2)
	if !strings.Contains(r.vpPainted[hit2.span.row], "▌") {
		t.Fatalf("clicked anchor is not ▌: %q", r.vpPainted[hit2.span.row])
	}
	if r.vpActiveAnchor == 2 {
		t.Fatalf("fixture: the reading line landed on the clicked anchor (active %d); the cursor rule is untested", r.vpActiveAnchor)
	}
}

// TestSessionAnchorPressOnRailSwallowsDrag pins the press/release gesture on
// a rail tick: a drag from it selects nothing and scrolls nothing, and a
// press and release on the same tick jumps there.
func TestSessionAnchorPressOnRailSwallowsDrag(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 10)
	appendAnchorTurn(r, "第二条 提问", 10)
	appendAnchorTurn(r, "第三条 提问", 10)
	hit := anchorHitFor(t, r, 2)
	before := r.vpScrollOffset

	r.HandleMouse(inputEvent{kind: inputEventMousePress, mouseCol: 119, mouseRow: hit.span.row})
	if !r.vpPress.onAnchorRail || r.vpPress.anchorIndex != 2 {
		t.Fatalf("press on the tick = %+v, want the rail gesture for anchor 2", r.vpPress)
	}
	r.HandleMouse(inputEvent{kind: inputEventMouseDrag, mouseCol: 10, mouseRow: hit.span.row + 1})
	r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: 10, mouseRow: hit.span.row + 1})
	if r.selectDidDrag || r.selectStartRow >= 0 {
		t.Fatalf("a drag from the rail selected text: drag=%v startRow=%d", r.selectDidDrag, r.selectStartRow)
	}
	if r.vpScrollOffset != before {
		t.Fatalf("a drag from the rail scrolled the transcript from %d to %d", before, r.vpScrollOffset)
	}
	if r.vpAnchorCursor != -1 {
		t.Fatalf("a release off the tick jumped to anchor %d", r.vpAnchorCursor)
	}

	r.HandleMouse(inputEvent{kind: inputEventMousePress, mouseCol: 119, mouseRow: hit.span.row})
	r.HandleMouse(inputEvent{kind: inputEventMouseRelease, mouseCol: 119, mouseRow: hit.span.row})
	if r.vpAnchorCursor != 2 {
		t.Fatalf("a press and release on tick 2 left the cursor at %d", r.vpAnchorCursor)
	}
}

// TestSessionAnchorStepClampsAtEnds pins ViewportStepAnchor: it steps from
// the highlighted anchor, keeps the cursor and the ▌ tick in step, and does
// nothing at either end.
func TestSessionAnchorStepClampsAtEnds(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 7)
	appendAnchorTurn(r, "第二条 提问", 7)
	appendAnchorTurn(r, "第三条 提问", 7)
	r.ViewportJumpToAnchor(2)
	if r.vpAnchorCursor != 2 {
		t.Fatalf("cursor after the jump = %d, want 2", r.vpAnchorCursor)
	}

	step := func(delta, wantCursor int, wantOK bool) {
		t.Helper()
		got := r.ViewportStepAnchor(delta)
		if got != wantOK {
			t.Fatalf("ViewportStepAnchor(%d) = %v, want %v", delta, got, wantOK)
		}
		if r.vpAnchorCursor != wantCursor {
			t.Fatalf("after step(%d) cursor = %d, want %d", delta, r.vpAnchorCursor, wantCursor)
		}
		if !wantOK {
			return
		}
		row := anchorHitFor(t, r, wantCursor).span.row
		if !strings.Contains(r.vpPainted[row], "▌") {
			t.Fatalf("after step(%d) tick %d on row %d is not ▌: %q", delta, wantCursor, row, r.vpPainted[row])
		}
	}

	step(-1, 1, true)
	step(-1, 0, true)
	offsetAtTop := r.vpScrollOffset
	step(-1, 0, false)
	if r.vpScrollOffset != offsetAtTop {
		t.Fatalf("a step past the first anchor scrolled from %d to %d", offsetAtTop, r.vpScrollOffset)
	}
	step(1, 1, true)
	step(1, 2, true)
	offsetAtEnd := r.vpScrollOffset
	step(1, 2, false)
	if r.vpScrollOffset != offsetAtEnd {
		t.Fatalf("a step past the last anchor scrolled from %d to %d", offsetAtEnd, r.vpScrollOffset)
	}
}

// TestSessionAnchorCursorResets pins every place the navigation cursor hands
// the highlight back to the reading line — a manual scroll, a resize, a jump
// to the bottom and a view switch — and that an appended anchor leaves it
// where it was.
func TestSessionAnchorCursorResets(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 10)
	appendAnchorTurn(r, "第二条 提问", 10)
	appendAnchorTurn(r, "第三条 提问", 10)

	// 1. A manual scroll drops the cursor and the highlight follows the
	// reading line again.
	r.ViewportJumpToAnchor(2)
	if r.vpAnchorCursor != 2 {
		t.Fatalf("cursor after the jump = %d, want 2", r.vpAnchorCursor)
	}
	r.ViewportScroll(-3)
	if r.vpAnchorCursor != -1 {
		t.Fatalf("a manual scroll left the cursor at %d", r.vpAnchorCursor)
	}
	if r.vpActiveAnchor < 0 || r.vpActiveAnchor >= len(r.vpAnchors) {
		t.Fatalf("reading-line anchor = %d out of range", r.vpActiveAnchor)
	}
	if row := anchorHitFor(t, r, r.vpActiveAnchor).span.row; !strings.Contains(r.vpPainted[row], "▌") {
		t.Fatalf("after the scroll the highlight is not on the reading-line anchor's tick: %q", r.vpPainted[row])
	}

	// 2. A resize drops it.
	r.ViewportJumpToAnchor(2)
	r.ViewportResize()
	if r.vpAnchorCursor != -1 {
		t.Fatalf("a resize left the cursor at %d", r.vpAnchorCursor)
	}

	// 3. Jumping to the bottom drops it.
	r.ViewportJumpToAnchor(2)
	r.ViewportJumpToBottom()
	if r.vpAnchorCursor != -1 {
		t.Fatalf("jump to bottom left the cursor at %d", r.vpAnchorCursor)
	}

	// 4. Appending a new anchor leaves the cursor on the same block.
	r.ViewportJumpToAnchor(1)
	if r.vpAnchorCursor != 1 {
		t.Fatalf("cursor after the jump = %d, want 1", r.vpAnchorCursor)
	}
	blockID := r.vpAnchors[1].blockID
	appendAnchorTurn(r, "第四条 提问", 10)
	if r.vpAnchorCursor != 1 {
		t.Fatalf("an appended anchor dropped the cursor to %d", r.vpAnchorCursor)
	}
	if r.vpAnchors[1].blockID != blockID {
		t.Fatalf("the anchor under the cursor changed block from %d to %d", blockID, r.vpAnchors[1].blockID)
	}

	// 5. Switching views drops it.
	r.SetActiveView("agent-x")
	if r.vpAnchorCursor != -1 {
		t.Fatalf("a view switch left the cursor at %d", r.vpAnchorCursor)
	}
	r.SetActiveView("")
}

// TestSessionAnchorHotkeys pins the hotkey wiring: Alt+↑/↓ step the anchors
// from the idle loop and while a blocking slash runs, and Ctrl+O opens the
// list.
func TestSessionAnchorHotkeys(t *testing.T) {
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 10)
	appendAnchorTurn(r, "第二条 提问", 10)
	appendAnchorTurn(r, "第三条 提问", 10)

	if !handleIdleHotkey(context.Background(), nil, r, &streamState{}, nil, nil, hotkeyAnchorPrev) {
		t.Fatal("Alt+↑ was not consumed by the idle loop")
	}
	if r.vpAnchorCursor != 0 {
		t.Fatalf("Alt+↑ left the cursor at %d, want 0", r.vpAnchorCursor)
	}
	if handleBlockingSlashInput(nil, r, &streamState{}, inputEvent{kind: inputEventHotkey, hotkey: hotkeyAnchorNext}) {
		t.Fatal("Alt+↓ during a blocking slash must not cancel it")
	}
	if r.vpAnchorCursor != 1 {
		t.Fatalf("Alt+↓ left the cursor at %d, want 1", r.vpAnchorCursor)
	}

	state := &streamState{}
	t.Cleanup(func() {
		closeUIPanel(r, state)
		setUIPanelActive(false)
	})
	if !handleIdleHotkey(context.Background(), nil, r, state, nil, nil, hotkeyOpenAnchors) {
		t.Fatal("Ctrl+O was not consumed by the idle loop")
	}
	if state.panel == nil || state.panel.kind != "anchors" {
		t.Fatalf("Ctrl+O opened panel %+v, want the anchors list", state.panel)
	}
}

// TestSessionAnchorPanel pins the Ctrl+O list: its layout, its selectable
// rows, its keys, the view-drift guard, and opening it with the cursor on the
// highlighted anchor.
func TestSessionAnchorPanel(t *testing.T) {
	entries := []anchorEntry{
		{title: "第一条 提问"},
		{title: "第二条 提问"},
		{title: "第三条 提问"},
	}

	// Layout: title, cursor count, one row per anchor, clickable hits, hint.
	p := buildUIPanel(&uiPanel{kind: "anchors", anchors: entries, cursor: 1}, "", 100)
	if len(p.head) < 2 || !strings.Contains(p.head[0].text, "Session anchors") || !strings.Contains(p.head[1].text, "Prompt 2 of 3") {
		t.Fatalf("panel head = %+v, want Session anchors and Prompt 2 of 3", p.head)
	}
	if len(p.body) != 3 {
		t.Fatalf("panel body rows = %d, want 3", len(p.body))
	}
	if !strings.Contains(p.body[1].lead, panelCursor) || strings.Contains(p.body[0].lead, panelCursor) {
		t.Fatalf("cursor lead wrong: row0 lead %q row1 lead %q", p.body[0].lead, p.body[1].lead)
	}
	pl := p.layout(100, 0, 0, false)
	if len(pl.hits) != 3 {
		t.Fatalf("panel hits = %d, want 3: %+v", len(pl.hits), pl.hits)
	}
	for i, hit := range pl.hits {
		if want := anchorJumpAction(i); hit.action != want {
			t.Fatalf("hit %d action = %q, want %q", i, hit.action, want)
		}
	}
	if !strings.Contains(p.hint, "enter jump") {
		t.Fatalf("panel hint = %q, want the lowercase key hints", p.hint)
	}

	rows := panelSelectableRows(&uiPanel{kind: "anchors", anchors: entries})
	if len(rows) != 3 {
		t.Fatalf("selectable rows = %d, want 3", len(rows))
	}
	for i, row := range rows {
		if row.action != panelAnchorJump || row.value != fmt.Sprintf("%d", i) {
			t.Fatalf("row %d = %+v, want panelAnchorJump with value %d", i, row, i)
		}
	}

	// Keys: ↑/↓ move the cursor (clamped), ← does nothing, Ctrl+O asks to
	// close, Enter jumps and closes.
	r := newPlanDrawerScreen(t, 120, 40)
	draftComposer(r)
	appendAnchorTurn(r, "第一条 提问", 10)
	appendAnchorTurn(r, "第二条 提问", 10)
	appendAnchorTurn(r, "第三条 提问", 10)
	state := &streamState{panel: &uiPanel{kind: "anchors", anchors: r.AnchorEntries(), anchorsView: r.ActiveView(), cursor: 2}}
	setUIPanelActive(true)
	t.Cleanup(func() { setUIPanelActive(false) })
	key := func(k inputHotkey) bool {
		return handleUIPanelKey(r, state, inputEvent{kind: inputEventHotkey, hotkey: k})
	}
	if !key(hotkeyOverlayUp) || state.panel.cursor != 1 {
		t.Fatalf("↑ left the cursor at %d, want 1", state.panel.cursor)
	}
	if !key(hotkeyOverlayDown) || state.panel.cursor != 2 {
		t.Fatalf("↓ left the cursor at %d, want 2", state.panel.cursor)
	}
	if !key(hotkeyPanelLeft) || state.panel.cursor != 2 {
		t.Fatalf("← changed the cursor to %d", state.panel.cursor)
	}
	if key(hotkeyOpenAnchors) {
		t.Fatal("Ctrl+O on an open anchors list must close it")
	}
	if key(hotkeyPanelAccept) {
		t.Fatal("Enter on an anchors row must close the list after jumping")
	}
	if r.vpAnchorCursor != 2 {
		t.Fatalf("Enter left the cursor at %d, want 2", r.vpAnchorCursor)
	}
	a := r.vpAnchors[2]
	wantTarget := a.row - maxInt(0, (r.vpBodyHeight-a.rowCount)/2)
	if wantTarget < 0 {
		wantTarget = 0
	}
	if maxOffset := r.vpLastRender.maxScrollOffset(); wantTarget > maxOffset {
		wantTarget = maxOffset
	}
	if r.vpScrollOffset != wantTarget {
		t.Fatalf("Enter scrolled to %d, want anchor 2's centered target %d", r.vpScrollOffset, wantTarget)
	}

	// View drift: a view switch under an open list leaves its index naming
	// another view's anchor, so Enter and a row click only close.
	drift := &streamState{panel: &uiPanel{kind: "anchors", anchors: r.AnchorEntries(), anchorsView: r.ActiveView(), cursor: 0}}
	r.SetActiveView("agent-x")
	if handleUIPanelKey(r, drift, inputEvent{kind: inputEventHotkey, hotkey: hotkeyPanelAccept}) {
		t.Fatal("Enter on a stale anchors list must close it")
	}
	if r.vpAnchorCursor != -1 {
		t.Fatalf("a stale list jumped: cursor %d", r.vpAnchorCursor)
	}
	drift.panel = &uiPanel{kind: "anchors", anchors: r.AnchorEntries(), anchorsView: "", cursor: 0}
	drift.applyPanelAction(r, "anchor:0")
	if drift.panel != nil || r.vpAnchorCursor != -1 {
		t.Fatalf("a stale row click jumped: panel %+v cursor %d", drift.panel, r.vpAnchorCursor)
	}
	r.SetActiveView("")

	// Opening: the cursor lands on the highlighted anchor, and the snapshot
	// carries the derived titles.
	r.ViewportJumpToAnchor(1)
	opened := &streamState{}
	t.Cleanup(func() {
		closeUIPanel(r, opened)
		setUIPanelActive(false)
	})
	openAnchorsPanel(r, opened)
	if opened.panel == nil || opened.panel.kind != "anchors" {
		t.Fatalf("openAnchorsPanel left panel %+v", opened.panel)
	}
	if opened.panel.anchorsView != "" {
		t.Fatalf("anchorsView = %q, want the conversation view", opened.panel.anchorsView)
	}
	if opened.panel.cursor != 1 {
		t.Fatalf("initial cursor = %d, want the highlighted anchor 1", opened.panel.cursor)
	}
	if !uiPanelActive.Load() {
		t.Fatal("opening the list did not mark the panel active")
	}
	if len(opened.panel.anchors) != 3 || opened.panel.anchors[0].title == "" {
		t.Fatalf("snapshot = %+v, want 3 entries with derived titles", opened.panel.anchors)
	}
	opened.applyPanelAction(r, "anchor:0")
	if r.vpAnchorCursor != 0 {
		t.Fatalf("row click left the cursor at %d, want 0", r.vpAnchorCursor)
	}
	a0 := r.vpAnchors[0]
	want0 := a0.row - maxInt(0, (r.vpBodyHeight-a0.rowCount)/2)
	if want0 < 0 {
		want0 = 0
	}
	if maxOffset := r.vpLastRender.maxScrollOffset(); want0 > maxOffset {
		want0 = maxOffset
	}
	if r.vpScrollOffset != want0 {
		t.Fatalf("row click scrolled to %d, want anchor 0's centered target %d", r.vpScrollOffset, want0)
	}
	if opened.panel != nil || uiPanelActive.Load() {
		t.Fatalf("row click left panel %+v active=%v", opened.panel, uiPanelActive.Load())
	}

	// With no navigation cursor, opening lands on the reading-line anchor.
	r.ViewportJumpToBottom()
	r.ViewportScroll(-3)
	if r.vpAnchorCursor != -1 {
		t.Fatalf("manual scroll left the cursor at %d", r.vpAnchorCursor)
	}
	wantActive := r.vpActiveAnchor
	second := &streamState{}
	t.Cleanup(func() {
		closeUIPanel(r, second)
		setUIPanelActive(false)
	})
	openAnchorsPanel(r, second)
	if second.panel == nil || second.panel.cursor != wantActive {
		t.Fatalf("open with no cursor: panel %+v, want cursor at the reading-line anchor %d", second.panel, wantActive)
	}
}
