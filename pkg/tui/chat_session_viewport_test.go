package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func TestViewportPaintShowsJumpToBottomControlOnlyWhenScrolledUp(t *testing.T) {
	r, out := newScrolledJumpToBottomRenderer(t)

	if !strings.Contains(stripAnsi(out.String()), strings.TrimSpace(jumpToBottomButtonLabel)) {
		t.Fatalf("scrolled viewport should paint jump control; output=%q", stripAnsi(out.String()))
	}

	out.Reset()
	r.ViewportJumpToBottom()
	if !r.vpFollow {
		t.Fatal("jump should restore follow mode")
	}
	if r.vpScrollOffset != r.vpLastRender.maxScrollOffset() {
		t.Fatalf("jump offset=%d, want bottom=%d", r.vpScrollOffset, r.vpLastRender.maxScrollOffset())
	}
	if strings.Contains(stripAnsi(out.String()), strings.TrimSpace(jumpToBottomButtonLabel)) {
		t.Fatalf("control should disappear at bottom; output=%q", stripAnsi(out.String()))
	}
}

func TestViewportMouseClickOnJumpToBottomControl(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	_, startCol, endCol, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)
	col := (startCol + endCol) / 2

	r.ViewportSelectStart(col, row)
	if !r.vpPress.onJumpButton {
		t.Fatal("press inside control should arm jump action")
	}
	if r.selectStartRow != -1 {
		t.Fatalf("button press should not select transcript underneath, start row=%d", r.selectStartRow)
	}
	r.ViewportSelectEnd(col, row)

	if !r.vpFollow {
		t.Fatal("release inside control should jump to bottom")
	}
	if r.vpScrollOffset != r.vpLastRender.maxScrollOffset() {
		t.Fatalf("click offset=%d, want bottom=%d", r.vpScrollOffset, r.vpLastRender.maxScrollOffset())
	}
}

func TestViewportDirectClickOnJumpToBottomControl(t *testing.T) {
	r, _ := newScrolledJumpToBottomRenderer(t)
	_, startCol, _, row := jumpToBottomButtonLayout(forcedTermWidth, r.vpBodyHeight, r.vpNewMessages)

	if !r.ViewportClickToggle(startCol, row) {
		t.Fatal("direct click path should consume jump-control click")
	}
	if !r.vpFollow {
		t.Fatal("direct click should restore follow mode")
	}
}

func TestCtrlEndSequenceVariants(t *testing.T) {
	tests := []struct {
		name string
		seq  string
		want bool
	}{
		{name: "xterm cursor form", seq: "\x1b[1;5F", want: true},
		{name: "modified tilde form", seq: "\x1b[1;5~", want: true},
		{name: "legacy end tilde form", seq: "\x1b[4;5~", want: true},
		{name: "plain end", seq: "\x1b[F", want: false},
		{name: "ctrl home", seq: "\x1b[1;5H", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCtrlEndSequence([]byte(tt.seq)); got != tt.want {
				t.Fatalf("isCtrlEndSequence(%q)=%v, want %v", tt.seq, got, tt.want)
			}
		})
	}
}

// TestSelectionExtractWideRunesAlignedToDisplayColumns guards bug 1: dragging
// to select on a line containing wide (CJK) runes used to extract the wrong
// text because extractColumnRange counted one column per rune while the
// terminal (and the wrap math in renderer.go) counts via runewidth. The mouse
// column therefore landed on the wrong rune. After the fix the visual columns
// map to display cells, so selecting the first two wide runes yields exactly
// them.
func TestSelectionExtractWideRunesAlignedToDisplayColumns(t *testing.T) {
	// "你好世界" = four CJK runes, each 2 display cells wide => 8 cells total.
	plain := "你好世界"
	startCol, endCol := 0, 4 // first two runes (4 display cells)
	got := extractColumnRange(plain, startCol, endCol)
	if got != "你好" {
		t.Fatalf("expected first two wide runes '你好', got %q", got)
	}

	// Select starting mid-rune (cell 1 of '你') to cell 5 (second cell of '世'):
	// a selection overlapping a wide rune captures that whole rune, matching
	// native terminal selection. So '你' (cells 0-1), '好' (2-3) and '世' (4-5)
	// are all included.
	got = extractColumnRange(plain, 1, 5)
	if got != "你好世" {
		t.Fatalf("expected '你好世' for range [1,5), got %q", got)
	}

	// Select the last two runes (cells 4..8).
	got = extractColumnRange(plain, 4, 8)
	if got != "世界" {
		t.Fatalf("expected '世界' for range [4,8), got %q", got)
	}
}

// TestSelectionHighlightWideRunesAligned guards bug 1 for the highlight
// painter: applySelectionHighlight must start the selection background at the
// wide rune whose cell overlaps the start column, not at the rune whose index
// equals the column.
func TestSelectionHighlightWideRunesAligned(t *testing.T) {
	line := "你好世界"
	highlighted := applySelectionHighlight(line, "\x1b[48;5;24m", 0, 4)
	if !strings.Contains(highlighted, "\x1b[48;5;24m") {
		t.Fatalf("expected selection background applied, got %q", highlighted)
	}
	// The highlight must end before the first unselected rune '世'. The leave
	// marker is now \x1b[0m plus a replay of the row's own ops (here: none)
	// instead of a bare \x1b[49m — leaving the selection must restore the row's
	// state, not reset the background to the terminal default.
	idxLeave := strings.Index(highlighted, "\x1b[0m")
	idxUnsel := strings.Index(highlighted, "世界")
	if idxLeave < 0 {
		t.Fatalf("expected a \\x1b[0m leave marker in highlighted output, got %q", highlighted)
	}
	if strings.Contains(highlighted, "\x1b[49m") {
		t.Fatalf("leaving the selection must not emit a bare \\x1b[49m, got %q", highlighted)
	}
	if idxUnsel < 0 || idxLeave >= idxUnsel {
		t.Fatalf("selection background should be restored before '世界', got leave@%d unsel@%d: %q", idxLeave, idxUnsel, highlighted)
	}
}

// TestSelectionRowOnFullWidthFooterKeepsLastCell pins the Terminal.app drag
// selection fix: the painted selection row is composerLine plus the
// \x1b[49m\x1b[0m close. A trailing \x1b[K there erased the footer's last
// painted character (100%/1M -> 100%/1) on terminals that keep the cursor in
// the deferred-wrap cell through an EL. The selection row of a full-width
// footer must carry no \x1b[K and end in the close sequence.
func TestSelectionRowOnFullWidthFooterKeepsLastCell(t *testing.T) {
	const termWidth = 40
	footer := "\x1b[2m" + layoutComposerFooter("glm high", "100%/1M", termWidth) + "\x1b[0m"
	if w := lipgloss.Width(footer); w != termWidth {
		t.Fatalf("fixture must be a full-width footer row, got %d columns", w)
	}
	row := applySelectionHighlight(footer, "\x1b[48;5;24m", 0, 5) + "\x1b[49m\x1b[0m"
	if strings.Contains(row, "\x1b[K") {
		t.Fatalf("selection row of a full-width footer must not end in \\x1b[K: %q", row)
	}
	plain := stripANSI(row)
	if !strings.HasSuffix(plain, "M") {
		t.Fatalf("the footer's last painted character must survive the selection layer: %q (plain %q)", row, plain)
	}
}

// TestSelectionLeaveRestoresUnderlyingStyle pins the exit half of the selection
// decoration: leaving the selection must replay the row's own SGR ops rather
// than resetting the background to the terminal default. The player was a bare
// \x1b[49m, which unpainted every cell after the release point until the row's
// next background op — for a composer row released inside the pad, the whole
// rest of the line.
func TestSelectionLeaveRestoresUnderlyingStyle(t *testing.T) {
	const (
		cardBg = "\x1b[38;5;252;48;5;238m"
		selBg  = "\x1b[48;5;24m"
		codeFg = "\x1b[38;5;203m"
	)
	// A composer text row: the card's combined fg+bg opener, a code-coloured
	// segment, then the pad boundary re-opening the card background — the shape
	// renderSharedBlockPromptLine produces.
	line := cardBg + "ab" + codeFg + "cd" + cardBg + "    "
	painted := applySelectionHighlight(line, selBg, 1, 3)
	if strings.Contains(painted, "\x1b[49m") {
		t.Fatalf("leaving the selection must not emit a bare \\x1b[49m: %q", painted)
	}
	// The leave point replays the row's state as it was there: the card
	// background and the foreground of the segment the release landed in.
	if !strings.Contains(painted, "\x1b[0m"+cardBg+codeFg) {
		t.Fatalf("leaving the selection must reset and replay the row's own ops: %q", painted)
	}
	cells := rowCellBackgrounds(painted)
	if len(cells) != 8 {
		t.Fatalf("expected 8 cells, got %d: %q", len(cells), painted)
	}
	if cells[0] != cardBg {
		t.Fatalf("cell 0 before the selection must keep the card background, got %q", cells[0])
	}
	for _, c := range []int{1, 2} {
		if cells[c] != selBg {
			t.Fatalf("cell %d must carry the selection background, got %q: %q", c, cells[c], painted)
		}
	}
	for _, c := range []int{3, 4, 5, 6, 7} {
		if cells[c] != cardBg {
			t.Fatalf("cell %d after the selection must keep the card background, got %q: %q", c, cells[c], painted)
		}
	}
}

// TestSelectionCoversStyledPadRunes pins the entry half: a background-setting SGR
// inside the selection (the card's pad-boundary re-opener) must not knock the
// highlight out, so a drag that overshoots the text keeps highlighting the pad.
func TestSelectionCoversStyledPadRunes(t *testing.T) {
	const (
		cardBg = "\x1b[38;5;252;48;5;238m"
		selBg  = "\x1b[48;5;24m"
	)
	line := cardBg + "ab" + cardBg + strings.Repeat(" ", 10)
	painted := applySelectionHighlight(line, selBg, 1, 8)
	cells := rowCellBackgrounds(painted)
	if len(cells) != 12 {
		t.Fatalf("expected 12 cells, got %d: %q", len(cells), painted)
	}
	for c := 1; c < 8; c++ {
		if cells[c] != selBg {
			t.Fatalf("cell %d inside the selection must be highlighted across the pad boundary, got %q: %q", c, cells[c], painted)
		}
	}
	for c := 0; c < 1; c++ {
		if cells[c] != cardBg {
			t.Fatalf("cell %d before the selection must keep the card background, got %q", c, cells[c])
		}
	}
	for c := 8; c < 12; c++ {
		if cells[c] != cardBg {
			t.Fatalf("cell %d after the selection must return to the card background, got %q: %q", c, cells[c], painted)
		}
	}
}

// TestSelectionHighlightsImageChipBackground is the chip regression: the
// composer's "[Image #1]" placeholder carries its own fg15/bg27, so a selection
// covering it must re-assert the selection background after that chip's own
// background op — and restore the chip's background where the chip continues
// past the release point.
func TestSelectionHighlightsImageChipBackground(t *testing.T) {
	forceColorProfile(t)
	const selBg = "\x1b[48;5;24m"
	chip := renderComposerImagePlaceholder(0)
	chipBg := rowCellBackgrounds(chip)[0]
	if chipBg == "" {
		t.Fatalf("fixture: the image chip must carry its own background, got %q", chip)
	}
	line := chip + "look"
	cells := rowCellBackgrounds(applySelectionHighlight(line, selBg, 2, 6))
	if len(cells) != len(rowCellBackgrounds(line)) {
		t.Fatalf("the decoration must not change the row's width: %q", line)
	}
	if cells[0] != chipBg || cells[1] != chipBg {
		t.Fatalf("cells before the selection must keep the chip background, got %q/%q", cells[0], cells[1])
	}
	for c := 2; c < 6; c++ {
		if cells[c] != selBg {
			t.Fatalf("cell %d inside the chip must carry the selection background, got %q", c, cells[c])
		}
	}
	for c := 6; c < 10; c++ {
		if cells[c] != chipBg {
			t.Fatalf("cell %d after the selection must be restored to the chip background, got %q", c, cells[c])
		}
	}
}

// TestSelectionAbsentLeavesRowBytesUnchanged is the no-selection red line: when
// no cell is selected the decorator is a pass-through, byte for byte. Everything
// else about the painter may change shape; this may not.
func TestSelectionAbsentLeavesRowBytesUnchanged(t *testing.T) {
	forceColorProfile(t)
	rows := []string{
		"plain text",
		"\x1b[38;5;252;48;5;238m› text\x1b[38;5;252;48;5;238m   \x1b[0m",
		renderComposerImagePlaceholder(0) + "look at this",
		"\x1b[2m" + layoutComposerFooter("glm high", "100%/1M", 40) + "\x1b[0m",
		"\x1b[1;93m•\x1b[0m \x1b[1;93mRan\x1b[0m echo\x1b[0m",
	}
	for _, row := range rows {
		for _, span := range [][2]int{{0, 0}, {4, 4}, {len(row), len(row)}} {
			got := applySelectionHighlight(row, "\x1b[48;5;24m", span[0], span[1])
			if got != row {
				t.Fatalf("an empty selection [%d,%d) must leave the row unchanged:\n got %q\nwant %q", span[0], span[1], got, row)
			}
		}
	}
}

// TestSelectWordAtLockedWideRuneClickMapsToVisualCol guards bug 1 for double-
// click word selection: a double-click on a CJK word must store visual-column
// anchors (not rune indices) so the clicked word is extracted. Before the fix
// the mouse column was used directly as a rune index, drifting the selection
// on CJK text.
func TestSelectWordAtLockedWideRuneClickMapsToVisualCol(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true // paint early-returns; seed render manually

	r.vm.append(Frame{Kind: FrameStatus, Content: "你好 世界"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Double-click at visual column 0 on the first body line: "你好" is a word.
	r.selectWordAtLocked(r.liveScreenLocked(), 0, 0)
	if r.selectStartCol != 0 {
		t.Fatalf("expected selectStartCol=0 (visual), got %d", r.selectStartCol)
	}
	// "你好" occupies display cells [0,4), so endCol should be 4, not the rune
	// count 2.
	if r.selectEndCol != 4 {
		t.Fatalf("expected selectEndCol=4 (visual width of '你好'), got %d", r.selectEndCol)
	}
	got := r.extractSelectedTextLocked()
	if got != "你好" {
		t.Fatalf("expected double-click to select '你好', got %q", got)
	}
}

// TestSelectWordAtLockedWideRuneSecondWord guards that double-clicking the
// second CJK word (after a space) selects it via the correct visual offset.
func TestSelectWordAtLockedWideRuneSecondWord(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "你好 世界"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// "你好 世界": '世' starts at visual column 5 (after 你好 + space = 4+1).
	// Double-click on column 5 selects "世界".
	r.selectWordAtLocked(r.liveScreenLocked(), 5, 0)
	got := r.extractSelectedTextLocked()
	if got != "世界" {
		t.Fatalf("expected double-click on second word to select '世界', got %q", got)
	}
}

// TestSelectWordAtLockedAsciiStillCorrect is a regression guard that the
// visual-column mapping did not break ASCII word selection.
func TestSelectWordAtLockedAsciiStillCorrect(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "hello world"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	r.selectWordAtLocked(r.liveScreenLocked(), 0, 0)
	got := r.extractSelectedTextLocked()
	if got != "hello" {
		t.Fatalf("expected 'hello', got %q", got)
	}
	// 'w' is at column 6 (after "hello " = 6 chars).
	r.selectWordAtLocked(r.liveScreenLocked(), 6, 0)
	got = r.extractSelectedTextLocked()
	if got != "world" {
		t.Fatalf("expected 'world', got %q", got)
	}
}

// TestRuneIndexAtVisualColCoversWideAndNarrow verifies the column->rune-index
// helper used to map mouse clicks to runes.
func TestRuneIndexAtVisualColCoversWideAndNarrow(t *testing.T) {
	runes := []rune("a你b")
	// 'a' at cells [0,1), '你' at [1,3), 'b' at [3,4)
	cases := []struct {
		col, want int
	}{
		{0, 0}, // 'a'
		{1, 1}, // '你' (first cell)
		{2, 1}, // '你' (second cell)
		{3, 2}, // 'b'
		{4, 3}, // past end
		{-1, 0},
	}
	for _, c := range cases {
		if got := runeIndexAtVisualCol(runes, c.col); got != c.want {
			t.Fatalf("runeIndexAtVisualCol(%d) = %d, want %d", c.col, got, c.want)
		}
	}
}

// TestVisualColAtRuneIndexSumsDisplayWidth verifies rune-index->column
// conversion so word boundaries are stored as visual columns.
func TestVisualColAtRuneIndexSumsDisplayWidth(t *testing.T) {
	runes := []rune("a你b")
	cases := []struct {
		idx, want int
	}{
		{0, 0},
		{1, 1}, // after 'a'
		{2, 3}, // after '你' (2 cells)
		{3, 4}, // after 'b'
		{4, 4}, // clamped past end
	}
	for _, c := range cases {
		if got := visualColAtRuneIndex(runes, c.idx); got != c.want {
			t.Fatalf("visualColAtRuneIndex(%d) = %d, want %d", c.idx, got, c.want)
		}
	}
}

// TestViewportSelectEndPersistsSelectionAfterCopy guards the native-terminal
// selection model: after a drag-select copy the selection anchors MUST persist
// (highlight stays until the user clicks elsewhere) while the mouse-button flag
// selectDragging is released so the composer cursor is restored. The cursor is
// no longer coupled to the highlight (paintViewportLocked hides the caret only
// while selectDragging, not while a selection merely exists). A subsequent
// single-click press dismisses the persisted selection.
func TestViewportSelectEndPersistsSelectionAfterCopy(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "line one"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Simulate a completed drag: start then end.
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(8, 0)
	r.ViewportSelectEnd(8, 0)

	// The selection must persist (native-terminal model): anchors remain set so
	// the highlight stays, while the button is released so the cursor shows.
	if r.selectStartRow < 0 {
		t.Fatalf("selection should persist after copy, got selectStartRow=%d", r.selectStartRow)
	}
	if r.selectDragging {
		t.Fatal("selectDragging should be false after release even while the selection persists")
	}
}

// TestViewportSelectEndRepositionsCursorToComposer guards bug 2 end-to-end via
// the actual paint output: after a copy, the rendered viewport must reposition
// the hardware cursor to the composer prompt (\x1b[?25h at the prompt cell),
// not leave it hidden (\x1b[?25l) which stranded it at the footer's right edge.
func TestViewportSelectEndRepositionsCursorToComposer(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})

	// Seed a visible transcript line to select.
	r.RenderFrame(Frame{Kind: FrameStatus, Content: "selectable line", Final: true})

	// Perform a drag selection + copy.
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(8, 0)
	out.Reset()
	r.ViewportSelectEnd(8, 0)

	repaint := out.String()
	// The cursor must be shown (\x1b[?25h) and repositioned to the composer
	// prompt via a CPR-style \x1b[<row>;<col>H. It must NOT be left hidden.
	if !strings.Contains(repaint, "\x1b[?25h") {
		t.Fatalf("after copy, cursor should be shown (\\x1b[?25h) at the composer prompt; output:\n%q", repaint)
	}
	if !strings.Contains(repaint, "\x1b[") || !strings.Contains(repaint, "H") {
		t.Fatalf("after copy, cursor should be repositioned via \\x1b[<row>;<col>H; output:\n%q", repaint)
	}
	if strings.HasSuffix(strings.TrimSpace(repaint), "\x1b[?25l") {
		t.Fatalf("after copy, paint must not end with cursor-hidden (\\x1b[?25l); output:\n%q", repaint)
	}
	// The selection must persist (native-terminal model): anchors remain set so
	// the highlight stays, while the button is released so the cursor shows.
	if r.selectStartRow < 0 {
		t.Fatalf("selection should persist after copy, got selectStartRow=%d", r.selectStartRow)
	}
	if r.selectDragging {
		t.Fatal("selectDragging should be false after release even while the selection persists")
	}
}

// TestViewportCursorBlinkPreservedWhileStreaming locks in the native-blink fix.
// While the agent streams, paintViewportLocked runs many times per second but
// the composer caret does not move. Re-issuing DECTCEM show (\x1b[?25h) on
// every paint restarts the terminal's blink timer (iTerm2 / Terminal.app) and
// freezes the caret solid - the reported "cursor doesn't blink during a
// conversation" bug. After the fix a steady-state paint emits only the
// cursor-position sequence (CUP) and never ?25h/?25l; ?25h is reserved for an
// actual visibility transition (e.g. releasing a mouse-drag selection).
func TestViewportCursorBlinkPreservedWhileStreaming(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	out.Reset()

	// Paint twice at the same caret cell; the second paint must be steady.
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	first := out.String()
	out.Reset()
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	second := out.String()

	for _, s := range []string{first, second} {
		if strings.Contains(s, "\x1b[?25l") {
			t.Fatalf("steady composer paint should not hide cursor (\\x1b[?25l), got:\n%q", s)
		}
		if strings.Contains(s, "\x1b[?25h") {
			t.Fatalf("steady composer paint should not re-show cursor (\\x1b[?25h), got:\n%q", s)
		}
		if !strings.Contains(s, "H") {
			t.Fatalf("steady composer paint should still position cursor via CUP, got:\n%q", s)
		}
	}
}

// TestSoftwareCursorHidesHardwareAndPaintsBlock verifies that enabling the
// software cursor hides the hardware caret and paints a reverse-video block at
// the composer prompt.
func TestSoftwareCursorHidesHardwareAndPaintsBlock(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "", Cursor: &cursor})
	out.Reset()

	r.EnableSoftwareCursor()
	if !strings.Contains(out.String(), "\x1b[?25l") {
		t.Fatalf("EnableSoftwareCursor should hide hardware cursor (\\x1b[?25l), got:\n%q", out.String())
	}
	out.Reset()

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	paint := out.String()
	if !strings.Contains(paint, "\x1b[7m") {
		t.Fatalf("software cursor should paint reverse-video block (\\x1b[7m), got:\n%q", paint)
	}
	if strings.Contains(paint, "\x1b[?25h") {
		t.Fatalf("software cursor should never re-show hardware cursor, got:\n%q", paint)
	}
}

// TestSoftwareCursorBlinkToggle verifies the 500ms ticker toggles the
// reverse-video block on and off, producing a blinking caret.
func TestSoftwareCursorBlinkToggle(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	r.EnableSoftwareCursor()
	out.Reset()

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})

	// cursorBlinkVisible starts true -> block is painted.
	r.mu.Lock()
	if !r.cursorBlinkVisible {
		t.Fatal("cursorBlinkVisible should start true after EnableSoftwareCursor")
	}
	// Manually toggle to simulate the ticker's off phase.
	r.cursorBlinkVisible = false
	out.Reset()
	r.paintViewportLocked()
	offPaint := out.String()
	r.mu.Unlock()

	// In the off phase the reverse-video block must NOT be painted.
	if strings.Contains(offPaint, "\x1b[7m") {
		t.Fatalf("off-phase paint must not paint the reverse-video block, got:\n%q", offPaint)
	}
	// But the hardware cursor must still be hidden (no ?25h).
	if strings.Contains(offPaint, "\x1b[?25h") {
		t.Fatalf("off-phase paint must not emit \\x1b[?25h, got:\n%q", offPaint)
	}
}

// TestSoftwareCursorBlinkOffRepositionsCaret guards the pinyin-IME jump bug.
// In the blink-off phase the software cursor must STILL emit a CUP to the caret
// cell. Previously the off phase emitted nothing, so the (hidden) hardware
// cursor stayed at the footer's right edge - the last cell written by the
// repaint. An inline IME (pinyin) anchors its preedit at the hardware cursor,
// so it drew the pinyin there, overflowed the bottom screen row and scrolled
// the viewport up every 500ms: the TUI jumped while typing pinyin, and a stray
// third caret appeared after "xxxxx tokens". After the fix every frame
// repositions the cursor at the caret, matching the hardware-cursor path.
func TestSoftwareCursorBlinkOffRepositionsCaret(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	cursor := 2
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	r.EnableSoftwareCursor()
	out.Reset()

	r.mu.Lock()
	r.cursorBlinkVisible = false // simulate the ticker's off phase
	r.paintViewportLocked()
	offPaint := out.String()
	r.mu.Unlock()

	// The caret cell the on-phase would paint at, in 1-based screen coords.
	wantRow := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1
	wantCol := r.vpLastComposer.cursorCol + 1
	wantCUP := fmt.Sprintf("\x1b[%d;%dH", wantRow, wantCol)
	if !strings.Contains(offPaint, wantCUP) {
		t.Fatalf("off-phase paint must reposition the cursor at the caret (%q), "+
			"otherwise an inline IME drifts its preedit to the footer and the "+
			"viewport jumps. got:\n%q", wantCUP, offPaint)
	}
	// The reverse-video block is still only painted on the visible phase.
	if strings.Contains(offPaint, "\x1b[7m") {
		t.Fatalf("off-phase paint must not paint the reverse-video block, got:\n%q", offPaint)
	}
	if strings.Contains(offPaint, "\x1b[?25h") {
		t.Fatalf("off-phase paint must not emit \\x1b[?25h, got:\n%q", offPaint)
	}
}

// TestTallComposerClampsHeightAndKeepsCursorOnScreen guards the bug where a
// very tall composer (large pasted content) grew beyond the terminal height and
// pushed the hardware cursor into the footer row.
func TestTallComposerClampsHeightAndKeepsCursorOnScreen(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Build a 20-line composer; with a 10-row terminal the composer area is
	// capped to height - minBodyHeight = 7 rows.
	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := len([]rune(text))

	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	maxComposerHeight := forcedTermHeight / 3 // minBodyHeight = max(height/3,3) = 3
	if forcedTermHeight/3 < 3 {
		maxComposerHeight = 3
	}
	maxComposerHeight = forcedTermHeight - maxComposerHeight // 7

	if got := len(r.vpLastComposer.lines); got > maxComposerHeight {
		t.Fatalf("tall composer should be clamped to at most %d visible rows, got %d", maxComposerHeight, got)
	}
	if r.vpLastComposer.fullLines == nil {
		t.Fatal("tall composer should preserve fullLines for selection lookup")
	}
	if r.composerScrollOffset <= 0 {
		t.Fatalf("tall composer should have a positive scroll offset to keep the cursor visible, got %d", r.composerScrollOffset)
	}
	if r.cursorScreenRow <= 0 || r.cursorScreenRow > forcedTermHeight {
		t.Fatalf("hardware cursor must stay inside the terminal (%d rows), got row %d", forcedTermHeight, r.cursorScreenRow)
	}
	// The cursor must be on a visible composer row.
	if got := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1; got != r.cursorScreenRow {
		t.Fatalf("cursor screen row mismatch: bodyHeight=%d visibleCursorRow=%d -> %d, got %d",
			r.vpBodyHeight, r.vpLastComposer.cursorRow, got, r.cursorScreenRow)
	}
}

// TestTallComposerSelectionMapsToScrolledLine verifies that mouse selection in
// a scrolled composer resolves to the correct logical line rather than the
// top of the full composer block.
func TestTallComposerSelectionMapsToScrolledLine(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	// Pick a visible composer row (the second row of the visible slice).
	visibleRow := r.vpBodyHeight + 1
	if visibleRow >= r.vpBodyHeight+len(r.vpLastComposer.lines) {
		t.Fatalf("test assumes at least two visible composer rows")
	}

	r.ViewportSelectStart(0, visibleRow)
	r.ViewportSelectDrag(4, visibleRow)

	got := r.extractSelectedTextLocked()
	want := stripAnsi(r.vpLastComposer.lines[visibleRow-r.vpBodyHeight])
	if got != want[:4] {
		t.Fatalf("selection on scrolled composer extracted wrong text: got %q, want first 4 chars of visible line %q", got, want)
	}
}

// TestTallComposerMouseWheelScrollsComposer verifies that wheel events over
// the composer area scroll the composer itself when it is taller than its
// allocated area. The cursor is placed at the top of the content so the
// auto-scroll logic does not immediately pull the offset back down.
func TestTallComposerMouseWheelScrollsComposer(t *testing.T) {
	setForcedTermSize(80, 10)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	var lines []string
	for i := 0; i < 20; i++ {
		lines = append(lines, "line-"+strings.Repeat("x", i))
	}
	text := strings.Join(lines, "\n")
	cursor := 0 // at the top of the composer content
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	if r.composerScrollOffset != 0 {
		t.Fatalf("expected composer to start unscrolled, got offset %d", r.composerScrollOffset)
	}
	// Wheel down over the composer area should scroll toward the bottom.
	r.ViewportScrollAt(1, 0, r.vpBodyHeight)
	if r.composerScrollOffset != 1 {
		t.Fatalf("wheel down should increase composer scroll offset by 1, got %d", r.composerScrollOffset)
	}
}

// TestStripAnsiSGRMouse guards that stripAnsi removes SGR mouse sequences
// (ESC [ < ... M or ESC [ < ... m) which could otherwise leak into the
// clipboard text as trailing garbage like "[<35;42;28M".
func TestStripAnsiSGRMouse(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		// SGR mouse press: ESC [ < Cb ; Cx ; Cy M
		{"hello\x1b[<35;42;28M", "hello"},
		// SGR mouse release: ESC [ < Cb ; Cx ; Cy m
		{"hello\x1b[<0;5;10m", "hello"},
		// SGR mouse in the middle
		{"before\x1b[<1;2;3Mafter", "beforeafter"},
		// Normal CSI sequences should still be stripped
		{"\x1b[31mred\x1b[0m", "red"},
		// OSC sequences should still be stripped
		{"\x1b]0;title\x07text", "text"},
		// Mixed: SGR + normal CSI
		{"\x1b[1m\x1b[<0;0;0Mbold\x1b[0m", "bold"},
		// Clipboard/multiplexer corruption can lose the ESC prefix.
		{"hello[<35;42;28Mworld", "helloworld"},
		// Generic CSI must not leave cursor-affecting bytes in copied text.
		{"hello\x1b[2Kworld", "helloworld"},
	}
	for _, c := range cases {
		got := stripAnsi(c.input)
		if got != c.want {
			t.Fatalf("stripAnsi(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

// TestViewportPaintUsesAbsoluteRowPositioningAfterFullWidthToolOutput guards
// the delayed-wrap regression: a full-width tool row must not make the next
// viewport repaint clear or draw at the wrong physical terminal row.
func TestViewportPaintUsesAbsoluteRowPositioningAfterFullWidthToolOutput(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	// A long tool result exercises the tool-output path over repeated full
	// viewport paints. Terminals may leave a full-width rendered row in
	// delayed-wrap state; each subsequent physical row must therefore be
	// addressed independently instead of relying on CRLF from its predecessor.
	//
	// The painter skips rows whose bytes did not change, so the shadow of the
	// screen is dropped before each paint here to make both frames full ones —
	// the case where every row is written and every row must therefore carry
	// its own absolute address.
	forceFullPaint(r)
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Summary: "ran command",
		Content: strings.Repeat("x", 240),
		Final:   true,
	})
	firstPaint := out.String()
	out.Reset()
	forceFullPaint(r)
	r.RenderComposerState(ComposerRenderState{Text: "next paint"})
	secondPaint := out.String()

	for name, paint := range map[string]string{"first": firstPaint, "second": secondPaint} {
		for row := 1; row <= forcedTermHeight; row++ {
			prefix := fmt.Sprintf("\x1b[%d;1H\x1b[2K", row)
			if !strings.Contains(paint, prefix) {
				t.Fatalf("%s paint does not absolutely clear and draw terminal row %d; missing %q in:\n%q", name, row, prefix, paint)
			}
		}
		if strings.Contains(paint, "\r\n") {
			t.Fatalf("%s paint must not use relative CRLF row advancement; got:\n%q", name, paint)
		}
	}
}

// forceFullPaint makes the next paint write every row, by forgetting what the
// painter believes is already on screen.
func forceFullPaint(r *Renderer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropPaintShadowLocked()
}

// TestExtractColumnRangeEndColSemantics verifies that extractColumnRange
// uses endCol as an exclusive upper bound (half-open interval [startCol, endCol))
// and that a drag selection from column 0 to column N selects the correct text.
// This guards the bug where the selection was one character off.
func TestExtractColumnRangeEndColSemantics(t *testing.T) {
	plain := "hello world"
	// endCol is exclusive: [0, 5) => columns 0-4 => "hello"
	got := extractColumnRange(plain, 0, 5)
	if got != "hello" {
		t.Fatalf("extractColumnRange(%q, 0, 5) = %q, want %q", plain, got, "hello")
	}
	// [0, 11) => all 11 characters
	got = extractColumnRange(plain, 0, 11)
	if got != plain {
		t.Fatalf("extractColumnRange(%q, 0, 11) = %q, want %q", plain, got, plain)
	}
	// [6, 11) => "world"
	got = extractColumnRange(plain, 6, 11)
	if got != "world" {
		t.Fatalf("extractColumnRange(%q, 6, 11) = %q, want %q", plain, got, "world")
	}
	// endCol -1 means "to end of line"
	got = extractColumnRange(plain, 6, -1)
	if got != "world" {
		t.Fatalf("extractColumnRange(%q, 6, -1) = %q, want %q", plain, got, "world")
	}
}

// TestViewportDragSelectExtractedText guards that a drag selection from
// column 0 to column N on a viewport line extracts the correct text.
func TestViewportDragSelectExtractedText(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	r.vm.append(Frame{Kind: FrameStatus, Content: "hello world"})
	r.vpBodyHeight = 5
	r.vpHeight = 5
	r.vpLastRender = renderViewport(&r.vm, 80, 5, 0, DiffThemeDark)

	// Drag from column 0 to column 5 (exclusive in extractColumnRange).
	// With the half-open interval [0, 5), the extracted text should be "hello".
	r.ViewportSelectStart(0, 0)
	r.ViewportSelectDrag(5, 0)
	r.ViewportSelectEnd(5, 0)

	got := r.extractSelectedTextLocked()
	if got != "hello" {
		t.Fatalf("drag [0,5) extracted %q, want %q", got, "hello")
	}

	// Drag from column 6 to column 11 (exclusive) => "world"
	r.ViewportSelectClear()
	r.ViewportSelectStart(6, 0)
	r.ViewportSelectDrag(11, 0)
	r.ViewportSelectEnd(11, 0)

	got = r.extractSelectedTextLocked()
	if got != "world" {
		t.Fatalf("drag [6,11) extracted %q, want %q", got, "world")
	}
}

// TestExtractColumnRangeCJKPrecedingChar guards the bug where selecting from
// the middle of a CJK text line includes the preceding wide character. The
// user reported dragging to select "我已经仔细审查了" but getting "。我已经仔细审查了"
// (the preceding period was included). This test verifies the visual-column
// mapping correctly excludes the character at [0,2) when startCol=4.
func TestExtractColumnRangeCJKPrecedingChar(t *testing.T) {
	plain := "。我已经仔细审查了"
	// "。" at visual columns [0,2), "我" at [2,4), "已" at [4,6), etc.
	// Select from column 4 (start of "已"): should get "已经仔细审查了"
	got := extractColumnRange(plain, 4, -1)
	want := "已经仔细审查了"
	if got != want {
		t.Fatalf("extractColumnRange(%q, 4, -1) = %q, want %q", plain, got, want)
	}
	// Select from column 2 (start of "我"): should get "我已经仔细审查了"
	got = extractColumnRange(plain, 2, -1)
	want = "我已经仔细审查了"
	if got != want {
		t.Fatalf("extractColumnRange(%q, 2, -1) = %q, want %q", plain, got, want)
	}
	// Select from column 0 (start of "。"): should get the whole line
	got = extractColumnRange(plain, 0, -1)
	if got != plain {
		t.Fatalf("extractColumnRange(%q, 0, -1) = %q, want %q", plain, got, plain)
	}
}

// TestViewportDragSelectCJK guards the end-to-end behavior of CJK text
// selection in the viewport body. The assistant message renders with a
// bullet prefix, so the first rendered line is "● <content>". The user
// clicks on the content text, and the selection must respect the visual
// column of the bullet + any leading content characters.
func TestViewportDragSelectCJK(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	// Render an assistant-style message with CJK content that has a
	// leading period character, similar to the user's reported scenario.
	// The viewport renders FrameAssistant with a bullet prefix.
	content := "。我已经仔细审查了"
	r.vm.append(Frame{Kind: FrameAssistant, Content: content, Final: true})
	r.vpBodyHeight = 10
	r.vpHeight = 10
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)

	// Print the first rendered line to see what it actually looks like
	if len(r.vpLastRender.lines) > 0 {
		t.Logf("First rendered line: %q", r.vpLastRender.lines[0])
		plain := stripAnsi(r.vpLastRender.lines[0])
		t.Logf("Stripped: %q", plain)
	}

	// The first rendered line should be: "● 。我已经仔细审查了"
	// The bullet ● is at visual column 0, space at 1, 。 at [2,4), 我 at [4,6), etc.
	// If the user clicks on "我" (column 4), the selection should start from "我"
	// But if the selection includes "。", the startCol was 2 instead of 4.

	// Simulate clicking on "我" (visual column 4) and dragging to the end of line
	r.ViewportSelectStart(4, 0)
	r.ViewportSelectDrag(30, 0)
	r.ViewportSelectEnd(30, 0)

	got := r.extractSelectedTextLocked()
	// Expected: "我已经仔细审查了" (without "。")
	expected := "我已经仔细审查了"
	if got != expected {
		t.Fatalf("drag [4,30) on CJK assistant line extracted %q, want %q\nRendered line: %q\nStripped: %q",
			got, expected, r.vpLastRender.lines[0], stripAnsi(r.vpLastRender.lines[0]))
	}
}

func TestViewportCollapsedIntermediateToolPreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	content := strings.Join([]string{
		"## Investigation Notes",
		"",
		"- **Finding**: collapsed previews must preserve rich rendering.",
		"- `edit_file` uses a diff card.",
		"- `write_file` uses the same path.",
		"- extra line 1",
		"- extra line 2",
	}, "\n")
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "intermediate_tool",
		Content: content,
		Summary: "saved intermediate notes",
		Final:   true,
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Investigation Notes") {
		t.Fatalf("collapsed markdown preview missing heading text:\n%s", plain)
	}
	if strings.Contains(plain, "## Investigation Notes") {
		t.Fatalf("collapsed preview should render markdown heading, not raw markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "Finding: collapsed previews must preserve rich rendering") {
		t.Fatalf("collapsed preview should include rendered markdown list text:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long markdown preview should remain folded with hint:\n%s", plain)
	}
}

func TestViewportCollapsedMemoryNotePreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	content := strings.Join([]string{
		"## Durable preference",
		"",
		"- **Finding**: preserve rich rendering.",
		"- extra line 1",
		"- extra line 2",
		"- extra line 3",
		"- extra line 4",
	}, "\n")
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "memories_add_ad_hoc_note",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			Status: "completed",
			Input: map[string]any{
				"filename": "user-profile.md",
				"note":     content,
			},
		},
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Saved memory note extensions/ad_hoc/notes/user-profile.md") {
		t.Fatalf("collapsed memory note missing semantic header:\n%s", plain)
	}
	if !strings.Contains(plain, "Durable preference") || strings.Contains(plain, "## Durable preference") {
		t.Fatalf("collapsed memory note should preserve rendered heading:\n%s", plain)
	}
	if !strings.Contains(plain, "Finding: preserve rich rendering.") {
		t.Fatalf("collapsed memory note should preserve rendered list text:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long memory note should remain folded with hint:\n%s", plain)
	}
}

func TestViewportCollapsedMemorySearchPreservesMarkdownRendering(t *testing.T) {
	vm := viewModel{}
	input := map[string]any{"queries": []any{"deploy"}, "context_lines": float64(3), "cursor": "0"}
	content, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    input,
		Output: map[string]any{"output": `{"queries":["deploy"],"matches":[` +
			`{"path":"MEMORY.md","match_line_number":8,"content":"## Deploys\n\n- staging first\n- then production\n- never on Friday"},` +
			`{"path":"rollout_summaries/2026-08-13.md","match_line_number":42,"content":"- deploy runbook\n- rollback steps"}` +
			`],"truncated":false}`},
	}, tool.DefaultMaxFormattedBody)
	vm.append(Frame{
		Kind:     FrameTool,
		Title:    "memories_search",
		Content:  content,
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "memories_search", Status: "completed", Input: input},
	})

	vr := renderViewport(&vm, 100, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, `Searched memories "deploy"`) {
		t.Fatalf("collapsed memory search missing semantic header:\n%s", plain)
	}
	if strings.Contains(plain, "**") || strings.Contains(plain, "`MEMORY.md`") {
		t.Fatalf("collapsed memory search should render markdown, not its source:\n%s", plain)
	}
	if strings.Contains(plain, "Memory matches") {
		t.Fatalf("collapsed memory search repeated its header in the body:\n%s", plain)
	}
	if !strings.Contains(plain, "line 8") || !strings.Contains(plain, "staging first") {
		t.Fatalf("collapsed memory search lost its rendered matches:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long memory search result should remain folded with hint:\n%s", plain)
	}
}

func TestViewportMCPHeaderSoftWrapsAllArgumentsAndPreservesMarkdown(t *testing.T) {
	query := "EventResult WorkedStatus consumption apply reducer result append frames history transcript worked status RunStartedMsg multi-turn internal/tui run.go commands.go renderer view model"
	markdown := strings.Join([]string{
		"## Exploration: MCP viewport rendering",
		"",
		"- first result",
		"- second result",
		"- third result",
		"- fourth result",
	}, "\n")
	payload, err := json.Marshal(map[string]any{
		"content": []map[string]any{{"type": "text", "text": markdown}},
	})
	if err != nil {
		t.Fatalf("marshal MCP result: %v", err)
	}

	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: string(payload),
		ToolMeta: tool.ToolMeta{Input: map[string]any{
			"maxFiles":    12,
			"projectPath": "/Users/doudou/workspace/unionj-cloud/forebrain-harness",
			"query":       query,
		}},
		Final: true,
	})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	flattened := strings.ReplaceAll(plain, "\n  │ ", " ")
	flattened = strings.Join(strings.Fields(flattened), " ")
	for _, want := range []string{
		"max files: 12",
		"project path: /Users/doudou/workspace/unionj-cloud/forebrain-harness",
		"query: " + query,
	} {
		if !strings.Contains(flattened, want) {
			t.Fatalf("MCP header missing complete argument %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "...") || strings.Contains(plain, "…") {
		t.Fatalf("MCP header should soft-wrap without ellipsis:\n%s", plain)
	}
	if !strings.Contains(plain, "Exploration: MCP viewport rendering") {
		t.Fatalf("MCP Markdown heading missing:\n%s", plain)
	}
	if strings.Contains(plain, "## Exploration: MCP viewport rendering") {
		t.Fatalf("MCP heading rendered as raw Markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "- first result") {
		t.Fatalf("MCP Markdown list missing:\n%s", plain)
	}
	for _, leaked := range []string{`"content"`, `"type"`, `"text"`} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("MCP transport envelope leaked %q:\n%s", leaked, plain)
		}
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long MCP Markdown should retain the folded preview affordance:\n%s", plain)
	}
	for i, line := range vr.lines {
		if width := displayLineWidth(line); width > 80 {
			t.Fatalf("MCP line %d exceeds viewport width: width=%d line=%q", i, width, stripANSI(line))
		}
	}
}

func TestViewportCollapsedEditFilePreservesDiffCardRendering(t *testing.T) {
	assertCollapsedDiffToolPreservesDiffCard(t, "edit_file")
}

func TestViewportCollapsedWriteFilePreservesDiffCardRendering(t *testing.T) {
	assertCollapsedDiffToolPreservesDiffCard(t, "write_file")
}

func assertCollapsedDiffToolPreservesDiffCard(t *testing.T, title string) {
	t.Helper()
	evt := longViewportTurnDiffEvent(title)
	body, _ := cardBodyForTest(evt)
	vm := viewModel{}
	vm.append(Frame{
		Kind:     FrameTool,
		Title:    title,
		Content:  body,
		Facts:    factsOfEvent(t, evt),
		ToolMeta: tool.BuildToolMeta(evt),
		Summary:  "ran " + title,
		Final:    true,
	})

	vr := renderViewport(&vm, 100, 50, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Added 35 lines, removed 1 line") {
		t.Fatalf("collapsed diff preview should use rendered diff-card summary, got:\n%s", plain)
	}
	if !strings.Contains(plain, "+ var line 00 = 0") {
		t.Fatalf("collapsed diff preview should include rendered diff rows, got:\n%s", plain)
	}
	if strings.Contains(plain, "turn diff:") || strings.Contains(plain, "```diff") {
		t.Fatalf("collapsed diff preview should not show raw turn-diff markdown fence, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("long diff preview should remain folded with hint, got:\n%s", plain)
	}
}

func longViewportTurnDiffEvent(title string) tool.StepEvent {
	var b strings.Builder
	path := "/repo/" + title + ".go"
	b.WriteString("--- " + path + ":before\n")
	b.WriteString("+++ " + path + ":after\n")
	b.WriteString("@@ -1,2 +1,36 @@\n")
	b.WriteString(" package demo\n")
	b.WriteString("-var oldValue = 1\n")
	for i := 0; i < 35; i++ {
		b.WriteString(fmt.Sprintf("+var line %02d = %d\n", i, i))
	}
	return tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: title,
		Input: map[string]any{"file_path": path},
		Output: map[string]any{"turn_diff": event.Summary{
			Path: path, Added: 35, Deleted: 1, UnifiedDiff: b.String(),
		}},
	}
}

func TestViewportToolHeaderColorMatchesShortAndFoldedPaths(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	useANSI256ColorProfile(t)
	tests := []struct {
		name   string
		title  string
		input  map[string]any
		target string
	}{
		{
			name:   "shell",
			title:  "shell",
			input:  map[string]any{"command": "echo header-color"},
			target: "echo header-color",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			renderHeader := func(bodyLines int) string {
				t.Helper()
				body := make([]string, bodyLines)
				for i := range body {
					body[i] = fmt.Sprintf("row %02d", i+1)
				}
				vm := viewModel{}
				vm.append(Frame{
					Kind:     FrameTool,
					Title:    tt.title,
					Content:  strings.Join(body, "\n"),
					Summary:  "completed",
					Final:    true,
					Duration: 1500 * time.Millisecond,
					ToolMeta: tool.ToolMeta{
						ToolName: tt.title,
						Status:   "completed",
						Input:    tt.input,
					},
				})
				vr := renderViewport(&vm, 100, 30, 0, DiffThemeDark)
				if len(vr.allLines) == 0 {
					t.Fatal("viewport rendered no lines")
				}
				return vr.allLines[0]
			}

			shortHeader := renderHeader(2)
			foldedHeader := renderHeader(toolOutputMaxLines + 2)
			for path, header := range map[string]string{
				"short":  shortHeader,
				"folded": foldedHeader,
			} {
				t.Run(path, func(t *testing.T) {
					for _, text := range []string{"●", tt.target, "1.5s"} {
						assertHeaderTextANSIStyle(t, header, text, "214", false)
					}
				})
			}
			if stripANSI(shortHeader) != stripANSI(foldedHeader) {
				t.Fatalf("short and folded headers differ:\nshort:  %q\nfolded: %q", stripANSI(shortHeader), stripANSI(foldedHeader))
			}
		})
	}
}

func TestViewportCollapsedToolUsesDisclosureHeader(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Ran echo") {
		t.Fatalf("expected preview disclosure header, got %q", plain)
	}
	// With toolOutputMaxLines=3, only the first 3 body rows show in preview.
	for _, r := range []string{"row 01", "row 02", "row 03"} {
		if !strings.Contains(plain, r) {
			t.Fatalf("preview should show first %d body rows, missing %q in:\n%s", toolOutputMaxLines, r, plain)
		}
	}
	if strings.Contains(plain, "row 04") {
		t.Fatalf("preview should not show row 04, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got:\n%s", plain)
	}
}

func TestViewportFailedToolNormalizesMultilineErrorEnvelope(t *testing.T) {
	failureLines := []string{
		"apply_patch heredoc must not contain trailing shell commands",
		"run gofmt in a separate shell call",
		"run tests in a separate shell call",
		"do not append commands after PATCH",
	}
	content := "**error** (shell)\n\n```\n" + strings.Join(failureLines, "\n") + "\n```"

	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "failed",
			Input:    map[string]any{"command": "apply_patch <<'PATCH'"},
		},
	})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if count := strings.Count(plain, failureLines[0]); count != 1 {
		t.Fatalf("failure text count = %d, want 1:\n%s", count, plain)
	}
	for _, leaked := range []string{"**error**", "```", "error: " + failureLines[0]} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("failed viewport tool leaked %q:\n%s", leaked, plain)
		}
	}
	for _, want := range failureLines[:toolOutputMaxLines] {
		if !strings.Contains(plain, want) {
			t.Fatalf("failed viewport preview missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, failureLines[toolOutputMaxLines]) {
		t.Fatalf("collapsed failed tool should hide the fourth error line:\n%s", plain)
	}
	if !strings.Contains(plain, "1 more lines (click to expand)") {
		t.Fatalf("collapsed failed tool missing expansion hint:\n%s", plain)
	}
}

// TestViewportShortToolShowsHeaderAndFullBody verifies that a short tool block
// (≤ toolOutputMaxLines body rows) renders the renderCompactFrame header +
// full body inline, with NO click-to-expand (full content already visible).
func TestViewportShortToolShowsHeaderAndFullBody(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: "row 01\nrow 02", Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Ran echo") {
		t.Fatalf("expected short tool header, got %q", plain)
	}
	if !strings.Contains(plain, "row 01") || !strings.Contains(plain, "row 02") {
		t.Fatalf("short tool should show full body, got %q", plain)
	}
	if strings.Contains(plain, "… +") {
		t.Fatalf("short tool should not show truncation hint, got %q", plain)
	}
	// Short blocks are NOT clickable.
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("short tool block should not be toggleable")
	}
	if vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("short tool block body should not be toggleable")
	}
}

func TestViewportToggleExpandsAndCollapsesToolBlock(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	previewPlain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(previewPlain, "row 03") {
		t.Fatalf("preview should show first 3 lines, got %q", previewPlain)
	}
	if strings.Contains(previewPlain, "row 04") {
		t.Fatalf("preview should hide row 04, got %q", previewPlain)
	}
	if !strings.Contains(previewPlain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got %q", previewPlain)
	}

	// Click body row (row 1) — header is a static status indicator, not toggleable.
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected first click on body row to expand block")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, "row 13") {
		t.Fatalf("expanded tool block should show full body, got %q", expandedPlain)
	}
	if strings.Contains(expandedPlain, "more lines") {
		t.Fatalf("expanded tool block should not show truncation hint, got %q", expandedPlain)
	}

	if !vm.toggleAtScreenRow(expanded, 1) {
		t.Fatal("expected second click on body row to return to preview")
	}
	collapsed := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	collapsedPlain := stripANSI(strings.Join(collapsed.lines, "\n"))
	if !strings.Contains(collapsedPlain, "row 01") {
		t.Fatalf("preview after second click should show body rows, got %q", collapsedPlain)
	}
	if !strings.Contains(collapsedPlain, "more lines (click to expand)") {
		t.Fatalf("preview after second click should show truncation hint, got %q", collapsedPlain)
	}
}

func TestViewportClickInComposerAreaDoesNotToggle(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.vpHeight = 3
	r.vm.append(Frame{Kind: FrameTool, Title: "shell", Content: strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n"), Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	r.vpLastRender = renderViewport(&r.vm, 80, 3, 0, DiffThemeDark)

	if r.ViewportClickToggle(0, 3) {
		t.Fatal("expected click in composer area to be ignored")
	}
}

func TestViewportComposerRendersRosterBelowFooterOnlyForRunningSubagent(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.SetComposerFooter(ComposerFooter{Model: "m", Directory: "d"})

	r.composerState = ComposerRenderState{
		Text:   "hello",
		Cursor: ptrInt(5),
		AgentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "primary", Kind: "primary", Label: "primary", Status: "running"},
		}},
	}
	block := r.buildComposerBlock(r.composerState, 80)
	plain := stripANSI(strings.Join(block.lines, "\n"))
	if strings.Contains(plain, "Live agents") {
		t.Fatalf("primary-only roster should stay hidden, got %q", plain)
	}

	r.composerState = ComposerRenderState{
		Text:   "hello",
		Cursor: ptrInt(5),
		AgentRoster: AgentRosterSnapshot{Rows: []AgentRosterRow{
			{ID: "primary", Kind: "primary", Label: "primary", Status: "running"},
			{ID: "sub-1", Kind: "subagent", Label: "review", Status: "running", Title: "working"},
		}},
		RosterFocused: true,
	}
	block = r.buildComposerBlock(r.composerState, 80)
	plain = stripANSI(strings.Join(block.lines, "\n"))
	footerIdx := strings.Index(plain, "m")
	blankIdx := strings.Index(plain, "\n\n")
	// The cursor row (index 0, focused) is primary → "❯ primary" with hint.
	rosterIdx := strings.Index(plain, "❯ primary")
	if footerIdx < 0 || blankIdx < 0 || rosterIdx < 0 || !(footerIdx < blankIdx && blankIdx < rosterIdx) {
		t.Fatalf("expected footer before roster, got %q", plain)
	}
	if !strings.Contains(plain, "\n\n❯ primary") {
		t.Fatalf("expected blank separator directly before selected roster row, got %q", plain)
	}
	// The subagent row is named by what it is, with what it is working on
	// beside it; its uuid key stays out of the line.
	if !strings.Contains(plain, "  review  working") {
		t.Fatalf("expected named roster row for running subagent, got %q", plain)
	}
	if strings.Contains(plain, "sub-1") {
		t.Fatalf("roster line must not show the raw id, got %q", plain)
	}
}

func TestViewportComposerKeepsSingleSpacingAroundWorkingAndPendingQueue(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.RenderTransientStatus(transientSourceWorking, "Working (51s • esc to interrupt)")
	cursor := 0
	state := ComposerRenderState{
		Text:   "",
		Cursor: &cursor,
		PendingInput: ComposerPendingInputPreview{
			PendingSteers: []string{"需要先给出方案"},
		},
	}

	assertSpacing := func(t *testing.T, block composerBlock, composerLine func(string) bool) {
		t.Helper()
		plainLines := make([]string, len(block.lines))
		for i, line := range block.lines {
			plainLines[i] = stripANSI(line)
		}
		isBlank := func(line string) bool {
			return strings.TrimSpace(strings.ReplaceAll(line, "\x1b[K", "")) == ""
		}

		workingRow := -1
		queuedMessageRow := -1
		composerRow := -1
		for i, line := range plainLines {
			switch {
			case strings.Contains(line, "Working ("):
				workingRow = i
			case strings.Contains(line, "需要先给出方案"):
				queuedMessageRow = i
			case composerRow < 0 && composerLine(line):
				composerRow = i
			}
		}
		if workingRow < 1 || !isBlank(plainLines[workingRow-1]) {
			t.Fatalf("expected one blank boundary row before Working, got %#v", plainLines)
		}
		if workingRow != 1 {
			t.Fatalf("expected Working immediately after its single leading spacer, row=%d lines=%#v", workingRow, plainLines)
		}
		if queuedMessageRow < 0 || composerRow < 0 {
			t.Fatalf("missing pending message or composer row: %#v", plainLines)
		}
		// The queue block (message plus its recall hint) runs straight into the
		// composer: no blank row is allowed to open up between them.
		if queuedMessageRow > composerRow {
			t.Fatalf("expected pending message above composer, got %#v", plainLines)
		}
		for i := queuedMessageRow; i < composerRow; i++ {
			if isBlank(plainLines[i]) {
				t.Fatalf("expected no blank row between pending queue and composer, got %#v", plainLines)
			}
		}
	}

	t.Run("normal composer", func(t *testing.T) {
		block := r.buildComposerBlock(state, 80)
		assertSpacing(t, block, func(line string) bool {
			return strings.Contains(line, "──")
		})
	})

	t.Run("slash composer", func(t *testing.T) {
		slashCursor := len([]rune("/help"))
		slashState := state
		slashState.Text = "/help"
		slashState.Cursor = &slashCursor
		block := r.buildComposerBlock(slashState, 80)
		assertSpacing(t, block, func(line string) bool {
			return strings.HasPrefix(line, composerPromptMarker+"/help")
		})
	})
}

func TestViewportAppendPreservesManualScrollPosition(t *testing.T) {
	setForcedTermSize(80, 5)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true
	for i := 0; i < 12; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}
	r.vpScrollOffset = 2
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, 5, r.vpScrollOffset, DiffThemeDark)

	r.appendFrameViewportLocked(Frame{Kind: FrameStatus, Content: "new line"})

	if r.vpFollow {
		t.Fatal("manual scroll should remain unfollowed after append")
	}
	if r.vpScrollOffset != 2 {
		t.Fatalf("expected scroll offset to stay at 2, got %d", r.vpScrollOffset)
	}
}

func TestRenderBlockFullCacheInvalidatesOnFrameMutation(t *testing.T) {
	b := &viewBlock{
		id:          1,
		frame:       Frame{Kind: FrameStatus, Content: "alpha"},
		collapsible: true,
	}
	first := renderBlockFull(b, 80, DiffThemeDark, 0)
	// renderBlockFull detects content changes via the cache validity flag, not
	// by re-deriving a per-frame string signature (that O(content) signature
	// was the dominant cost when thousands of blocks are checked every repaint).
	// The contract is: every frame mutation must set cache.valid=false, exactly
	// as viewmodel.append/replaceOrAppendBlock and FinalizePendingTools do.
	b.frame.Content = "omega"
	b.cache.valid = false
	second := renderBlockFull(b, 80, DiffThemeDark, 0)

	if strings.Join(first, "\n") == strings.Join(second, "\n") {
		t.Fatalf("expected invalidated content change to refresh cache: %q", strings.Join(second, "\n"))
	}
	if !strings.Contains(strings.Join(second, "\n"), "omega") {
		t.Fatalf("expected refreshed content in second render, got %q", strings.Join(second, "\n"))
	}
	// A subsequent render with no mutation reuses the cache (no re-render).
	b.cache.valid = true // simulate "no change since last render"
	cached := renderBlockFull(b, 80, DiffThemeDark, 0)
	if strings.Join(cached, "\n") != strings.Join(second, "\n") {
		t.Fatalf("expected cached reuse when no mutation occurred")
	}
}

// TestFoldBlockMemoizes guards the fold cache: foldBlock runs for every block
// on every repaint, so for a session with thousands of blocks it must not
// re-derive the fold each frame. The cache must hit on identical inputs,
// invalidate on expand/width changes, and refresh when the underlying full
// lines change (gen bump).
func TestFoldBlockMemoizes(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"r01", "r02", "r03", "r04", "r05", "r06", "r07", "r08", "r09", "r10",
		"r11", "r12", "r13",
	}, "\n")
	b := vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	full := renderBlockFull(b, 80, DiffThemeDark, 0)

	lines1, hdr1 := foldBlock(b, full, 80, 0)
	if len(lines1) == 0 {
		t.Fatalf("expected folded output")
	}
	// Identical inputs: cache hit returns the SAME slice (no recompute).
	lines2, hdr2 := foldBlock(b, full, 80, 0)
	if hdr1 != hdr2 || strings.Join(lines1, "\n") != strings.Join(lines2, "\n") {
		t.Fatalf("fold cache should return cached result on identical inputs")
	}
	if len(lines1) > 0 && len(lines2) > 0 && &lines1[0] != &lines2[0] {
		t.Fatalf("fold cache hit should return the stored slice, not a recompute")
	}

	// Toggling expanded invalidates and changes the output.
	b.expanded = true
	lines3, _ := foldBlock(b, full, 80, 0)
	if strings.Join(lines2, "\n") == strings.Join(lines3, "\n") {
		t.Fatalf("expanding should change the folded output")
	}
	// Re-collapsing recomputes the collapsed view (matches the original).
	b.expanded = false
	lines4, _ := foldBlock(b, full, 80, 0)
	if strings.Join(lines1, "\n") != strings.Join(lines4, "\n") {
		t.Fatalf("re-collapsing should match the original collapsed output")
	}

	// A content change (valid=false -> renderBlockFull recompute -> gen bump)
	// invalidates the fold cache.
	b.frame.Content = body + "\nr14"
	b.cache.valid = false
	full2 := renderBlockFull(b, 80, DiffThemeDark, 0)
	lines5, _ := foldBlock(b, full2, 80, 0)
	if strings.Join(lines4, "\n") == strings.Join(lines5, "\n") {
		t.Fatalf("content change should refresh the fold")
	}
}

// TestWrapCardLineHugeLineCompletesFast is a regression guard for the TUI
// freeze: wrapCardLine used to call displayLineWidth (ANSI-strip regex +
// runewidth over the whole remaining suffix) inside its loop, making it O(n^2).
// A replayed block whose fold header carried a multi-KB summary pinned the
// renderer lock for seconds. The fixed wrapCardLine is O(n), so wrapping a
// 100KB line must finish near-instantly.
func TestWrapCardLineHugeLineCompletesFast(t *testing.T) {
	// 100KB single "word" (no spaces) wider than any terminal -> exercises the
	// no-break-point path, which previously re-scanned the whole suffix.
	huge := strings.Repeat("x", 100*1024)
	done := make(chan []string, 1)
	go func() { done <- wrapCardLine(huge, 80) }()
	select {
	case got := <-done:
		// Each wrapped line is at most ~80 visible columns.
		for _, l := range got {
			if displayLineWidth(l) > 80 {
				t.Fatalf("wrapped line exceeds maxWidth: %d", displayLineWidth(l))
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("wrapCardLine on 100KB line did not complete within 2s (O(n^2) regression?)")
	}
}

func BenchmarkWrapCardLineHuge(b *testing.B) {
	// 50KB line with occasional spaces -> exercises the break-point path.
	parts := make([]string, 500)
	for i := range parts {
		parts[i] = strings.Repeat("w", 100)
	}
	huge := strings.Join(parts, " ")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		wrapCardLine(huge, 80)
	}
}

// TestViewportClickToolBodyRowToggles verifies that clicking ANY row in a tool
// block's preview area (not just the header) toggles expand/collapse, matching
// the "click preview area to expand" requirement.
func TestViewportClickToolBodyRowToggles(t *testing.T) {
	vm := viewModel{}
	body := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: body, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	// Click on row 1 (first body row, NOT the header at row 0).
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected clicking body row 1 to toggle tool block")
	}
	expanded := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, "row 13") {
		t.Fatalf("clicking body row should expand to full content, got:\n%s", expandedPlain)
	}

	// Click on a body row in expanded mode should collapse back to preview.
	if !vm.toggleAtScreenRow(expanded, 5) {
		t.Fatal("expected clicking body row 5 to toggle back to preview")
	}
	preview := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	previewPlain := stripANSI(strings.Join(preview.lines, "\n"))
	if !strings.Contains(previewPlain, "more lines (click to expand)") {
		t.Fatalf("clicking body row in expanded mode should return to preview, got:\n%s", previewPlain)
	}
}

// TestViewportClickTruncationHintToggles verifies that clicking the "… +N lines"
// hint row (which is a body row, not the header) toggles the block.
func TestViewportClickTruncationHintToggles(t *testing.T) {
	vm := viewModel{}
	lines := make([]string, toolOutputMaxLines+5)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i)
	}
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: strings.Join(lines, "\n"), Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	// The truncation hint is the row right after the 12 preview body lines.
	// Header at row 0, body rows 1..12, hint at row 13.
	hintRow := 1 + toolOutputMaxLines
	if hintRow >= len(vr.lines) {
		t.Fatalf("hint row %d out of range (only %d lines)", hintRow, len(vr.lines))
	}
	hintLine := stripANSI(vr.lines[hintRow])
	if !strings.Contains(hintLine, "more lines") {
		t.Fatalf("expected truncation hint at row %d, got %q", hintRow, hintLine)
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatal("expected clicking truncation hint to toggle tool block")
	}
}

// TestViewportThinkingPreviewShowsTwelveLines verifies that a finalized thinking
// block shows the "Thought" header + up to 12 body lines + truncation hint.
func TestViewportThinkingPreviewShowsTwelveLines(t *testing.T) {
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+5)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("thinking step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	if !strings.Contains(plain, "Thought") {
		t.Fatalf("expected Thought header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "thinking step 0") {
		t.Fatalf("preview should show first thinking line, got:\n%s", plain)
	}
	if !strings.Contains(plain, fmt.Sprintf("thinking step %d", toolOutputMaxLines-1)) {
		t.Fatalf("preview should show line %d, got:\n%s", toolOutputMaxLines-1, plain)
	}
	if strings.Contains(plain, fmt.Sprintf("thinking step %d", toolOutputMaxLines)) {
		t.Fatalf("preview should not show line %d, got:\n%s", toolOutputMaxLines, plain)
	}
	if !strings.Contains(plain, "more lines (click to expand)") {
		t.Fatalf("preview should show truncation hint, got:\n%s", plain)
	}
}

// TestViewportThinkingPreviewNoDoubleMarker verifies that the thinking preview
// does NOT show a double "▸" marker — the "▸ Thought" header replaces the
// "▸ " prefix baked into the first body line by thinkingDisplayLinesWithWidth.
func TestViewportThinkingPreviewNoDoubleMarker(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)

	// The header line is "▸ Thought". The first body line must NOT start
	// with "▸ " — it should be "  first thought".
	for _, line := range vr.lines {
		clean := stripANSI(line)
		if strings.HasPrefix(clean, "▸ ▸") {
			t.Fatalf("double ▸ marker detected in line: %q", clean)
		}
	}
	// Verify first body line starts with "  " not "▸ ".
	if len(vr.lines) < 2 {
		t.Fatalf("expected at least header + 1 body line, got %d lines", len(vr.lines))
	}
	firstBody := stripANSI(vr.lines[1])
	if !strings.HasPrefix(firstBody, "  first thought") {
		t.Fatalf("first body line should be '  first thought', got %q", firstBody)
	}
}

// TestViewportShortThinkingShowsHeaderAndFullBody verifies that a short
// finalized thinking block (≤ toolOutputMaxLines rows) renders a "Thought"
// header + full body inline, with NO click-to-expand.
func TestViewportShortThinkingShowsHeaderAndFullBody(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Thought") {
		t.Fatalf("expected short thinking 'Thought' header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "first thought") || !strings.Contains(plain, "second thought") {
		t.Fatalf("short thinking should show full body, got:\n%s", plain)
	}
	// First body line must not have double marker.
	if len(vr.lines) < 2 {
		t.Fatalf("expected at least header + 1 body line, got %d lines", len(vr.lines))
	}
	firstBody := stripANSI(vr.lines[1])
	if !strings.HasPrefix(firstBody, "  first thought") {
		t.Fatalf("first body line should be '  first thought', got %q", firstBody)
	}
	// Short blocks are NOT clickable.
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("short thinking block should not be toggleable")
	}
	if vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("short thinking block body should not be toggleable")
	}
}

// TestViewportClickThinkingBodyRowToggles verifies that clicking a body row of
// a finalized thinking block toggles expand/collapse.
func TestViewportClickThinkingBodyRowToggles(t *testing.T) {
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	// Click on row 1 (first body row, not header at row 0).
	if !vm.toggleAtScreenRow(vr, 1) {
		t.Fatal("expected clicking body row to toggle thinking block")
	}
	expanded := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	expandedPlain := stripANSI(strings.Join(expanded.lines, "\n"))
	if !strings.Contains(expandedPlain, fmt.Sprintf("step %d", toolOutputMaxLines+2)) {
		t.Fatalf("clicking body row should expand to show full thinking, got:\n%s", expandedPlain)
	}
}

// TestViewportStreamingThinkingShowsAllContent verifies that a non-final
// (still streaming) thinking block renders all content without a header, so
// live reasoning is fully visible during streaming.
func TestViewportStreamingThinkingShowsAllContent(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "partial reasoning line 1\npartial reasoning line 2", Final: false})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))

	if strings.Contains(plain, "Thought") {
		t.Fatalf("streaming thinking should not show 'Thought' header, got:\n%s", plain)
	}
	if !strings.Contains(plain, "partial reasoning line 1") || !strings.Contains(plain, "partial reasoning line 2") {
		t.Fatalf("streaming thinking should show all content, got:\n%s", plain)
	}
	// Should not be clickable (no header).
	if vm.toggleAtScreenRow(vr, 0) {
		t.Fatal("streaming thinking should not be toggleable")
	}
}

// TestViewportThinkingCacheNotMutatedByFold verifies that foldBlock's
// normalization of the first thinking line does not corrupt the render cache.
func TestViewportThinkingCacheNotMutatedByFold(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})

	// First render — populates cache and normalizes the "▸ " prefix.
	first := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	firstPlain := stripANSI(strings.Join(first.lines, "\n"))

	// Second render — should produce the same output (cache was not mutated).
	second := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	secondPlain := stripANSI(strings.Join(second.lines, "\n"))

	if firstPlain != secondPlain {
		t.Fatalf("cache corrupted by foldBlock normalization:\nfirst:\n%s\nsecond:\n%s", firstPlain, secondPlain)
	}
}

// TestViewportThinkingHeaderShowsDuration verifies that a finalized thinking
// block with a non-zero Duration renders "Thought for 1m 10s" in the header,
// and that zero duration falls back to plain "Thought".
func TestViewportThinkingHeaderShowsDuration(t *testing.T) {
	// Long block (> 12 lines) → clickable header with duration.
	vm := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true, Duration: time.Minute + 10*time.Second})

	vr := renderViewport(&vm, 80, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "Thought for 1m 10s") {
		t.Fatalf("expected 'Thought for 1m 10s' header, got:\n%s", plain)
	}

	// Short block (≤ 12 lines) → non-clickable header with duration.
	vm2 := viewModel{}
	vm2.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true, Duration: 42 * time.Second})
	vr2 := renderViewport(&vm2, 80, 20, 0, DiffThemeDark)
	plain2 := stripANSI(strings.Join(vr2.lines, "\n"))
	if !strings.Contains(plain2, "Thought for 42s") {
		t.Fatalf("expected 'Thought for 42s' header, got:\n%s", plain2)
	}

	// Zero duration → plain "Thought".
	vm3 := viewModel{}
	vm3.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})
	vr3 := renderViewport(&vm3, 80, 20, 0, DiffThemeDark)
	plain3 := stripANSI(strings.Join(vr3.lines, "\n"))
	if !strings.Contains(plain3, "Thought") || strings.Contains(plain3, "Thought for") {
		t.Fatalf("expected plain 'Thought' header for zero duration, got:\n%s", plain3)
	}
}

// TestViewportIsClickableRow verifies the hover-target predicate used by the
// paint loop to decide which rows to highlight.
func TestViewportIsClickableRow(t *testing.T) {
	// Long tool block: body rows are clickable, header is a static status indicator.
	vm := viewModel{}
	longBody := strings.Join([]string{
		"row 01", "row 02", "row 03", "row 04", "row 05", "row 06",
		"row 07", "row 08", "row 09", "row 10", "row 11", "row 12", "row 13",
	}, "\n")
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: longBody, Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	if vr.isClickableRow(0, &vm) {
		t.Fatal("long tool header row should not be clickable")
	}
	if !vr.isClickableRow(2, &vm) {
		t.Fatal("long tool body row should be clickable")
	}
	if !vr.isClickableRow(1+toolOutputMaxLines, &vm) {
		t.Fatal("long tool truncation hint row should be clickable")
	}
	// Row outside the block span → not clickable.
	if vr.isClickableRow(100, &vm) {
		t.Fatal("row outside any block should not be clickable")
	}

	// Short tool block: not clickable (full content shown inline, no header).
	vm2 := viewModel{}
	vm2.append(Frame{Kind: FrameTool, Title: "shell", Content: "row 01\nrow 02", Summary: "ran echo", ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", Input: map[string]any{"command": "echo"}}})
	vr2 := renderViewport(&vm2, 80, 20, 0, DiffThemeDark)
	if vr2.isClickableRow(0, &vm2) {
		t.Fatal("short tool header row should not be clickable")
	}

	// Long thinking block: body rows are clickable, header is a static status indicator.
	vm3 := viewModel{}
	paragraphs := make([]string, toolOutputMaxLines+3)
	for i := range paragraphs {
		paragraphs[i] = fmt.Sprintf("step %d", i)
	}
	vm3.append(Frame{Kind: FrameThinking, Content: strings.Join(paragraphs, "\n"), Final: true})
	vr3 := renderViewport(&vm3, 80, 30, 0, DiffThemeDark)
	if vr3.isClickableRow(0, &vm3) {
		t.Fatal("long thinking header row should not be clickable")
	}
	if !vr3.isClickableRow(3, &vm3) {
		t.Fatal("long thinking body row should be clickable")
	}

	// Short thinking block: not clickable.
	vm4 := viewModel{}
	vm4.append(Frame{Kind: FrameThinking, Content: "first thought\nsecond thought", Final: true})
	vr4 := renderViewport(&vm4, 80, 20, 0, DiffThemeDark)
	if vr4.isClickableRow(0, &vm4) {
		t.Fatal("short thinking header row should not be clickable")
	}

	// Streaming thinking: not clickable (no header).
	vm5 := viewModel{}
	vm5.append(Frame{Kind: FrameThinking, Content: "partial reasoning", Final: false})
	vr5 := renderViewport(&vm5, 80, 20, 0, DiffThemeDark)
	if vr5.isClickableRow(0, &vm5) {
		t.Fatal("streaming thinking row should not be clickable")
	}
}

// TestViewportHoverBackgroundReappliedAfterReset verifies that the hover
// background highlight survives \x1b[0m resets inside a lipgloss-rendered line.
// lipgloss emits \x1b[0m after each styled segment; without re-applying the
// background, only the first segment would be highlighted. It also pins the
// fill-to-the-edge contract: the highlight must reach the full width with
// explicitly painted spaces, because terminals without back-color-erase
// would stop an \x1b[K fill right after the text.
func TestViewportHoverBackgroundReappliedAfterReset(t *testing.T) {
	// Simulate a lipgloss-rendered tool header line: multiple styled segments
	// each terminated by \x1b[0m, exactly as lipgloss produces.
	line := "\x1b[1;93m•\x1b[0m \x1b[1;93mRan\x1b[0m echo\x1b[0m"

	hoverBgSeq := "\x1b[48;5;236m"
	const width = 80
	painted := applyHoverHighlight(line, width, hoverBgSeq)

	// The hover background must appear at the start.
	if !strings.HasPrefix(painted, hoverBgSeq) {
		t.Fatalf("hover background should prefix the line, got %q", painted)
	}
	// The hover background must be re-applied after each \x1b[0m reset.
	// The line has 3 \x1b[0m occurrences, so 3 re-applications.
	reapplyCount := strings.Count(painted, "\x1b[0m"+hoverBgSeq)
	if reapplyCount != 3 {
		t.Fatalf("expected 3 background re-applications after resets, got %d in:\n%q", reapplyCount, painted)
	}
	// The fill to the edge must be explicit pad spaces, not \x1b[K, so the
	// background survives terminals without back-color-erase.
	if strings.Contains(painted, "\x1b[K") {
		t.Fatalf("hover row must not rely on \\x1b[K for the edge fill:\n%q", painted)
	}
	plain := stripANSI(painted)
	if w := lipgloss.Width(painted); w != width {
		t.Fatalf("hover row spans %d columns, want the full %d (plain %q)", w, width, plain)
	}
	if padCount := strings.Count(plain, " "); padCount < width-lipgloss.Width(line) {
		t.Fatalf("expected %d pad spaces after the text, plain row %q", width-lipgloss.Width(line), plain)
	}
	// The final reset must be present.
	if !strings.HasSuffix(painted, "\x1b[0m") {
		t.Fatalf("expected final \\x1b[0m reset, got tail %q", painted[len(painted)-20:])
	}

	// Verify there is NO gap where the background is missing between segments.
	// Every space between segments should be preceded by a re-application.
	// "•\x1b[0m\x1b[48;5;236m " — the space after bullet has the background.
	if !strings.Contains(painted, "\x1b[0m"+hoverBgSeq+" \x1b[1;93mRan") {
		t.Fatalf("background not re-applied before 'Ran' segment:\n%q", painted)
	}
}

// TestHoverBackgroundSurvivesRowBackgroundOps is the hover half of the same
// defect: the hover background must be re-asserted after every sequence that
// takes the background away — not only after a full reset. A clickable row that
// carries a card background (bg238) or an inline chip (bg27) otherwise loses the
// hover fill at that boundary, exactly where the selection used to lose its own
// highlight.
func TestHoverBackgroundSurvivesRowBackgroundOps(t *testing.T) {
	forceColorProfile(t)
	const (
		hoverBgSeq = "\x1b[48;5;236m"
		cardBg     = "\x1b[38;5;252;48;5;238m"
		width      = 40
	)
	line := cardBg + "ab" + "\x1b[38;5;203m" + "cd" + renderComposerImagePlaceholder(0) + " tail\x1b[0m"
	painted := applyHoverHighlight(line, width, hoverBgSeq)
	if strings.Contains(painted, "\x1b[K") {
		t.Fatalf("hover row must not rely on \\x1b[K for the edge fill:\n%q", painted)
	}
	cells := rowCellBackgrounds(painted)
	if len(cells) != width {
		t.Fatalf("hover row spans %d cells, want the full %d: %q", len(cells), width, painted)
	}
	for i, bg := range cells {
		if bg != hoverBgSeq {
			t.Fatalf("cell %d lost the hover background to %q: %q", i, bg, painted)
		}
	}
}

// TestViewportScrollClearsHover verifies that scrolling clears the hover row
// so a stale highlight doesn't land on the wrong content after the viewport
// shifts.
func TestViewportScrollClearsHover(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	// Manually set vpLastRender (paintViewportLocked returns early when
	// composerSuppressed is true, so we seed the render cache directly).
	r.vpLastRender = renderViewport(&r.vm, 80, 10, 0, DiffThemeDark)
	r.vpScrollOffset = 0
	r.vpFollow = false

	// Simulate a hover on row 2.
	r.vpHoverRow = 2

	// Scroll up by 3 rows.
	r.ViewportScroll(-3)

	if r.vpHoverRow != -1 {
		t.Fatalf("expected hover row cleared to -1 after scroll, got %d", r.vpHoverRow)
	}
}

// TestViewportDragPastTopEdgeAutoScrolls verifies that when a drag-selection is
// pinned at the top body row, autoScrollStepLocked scrolls the transcript up one
// row and extends the selection end into the newly-revealed row — the core of
// the "drag to the top edge to keep selecting off-screen content" fix.
func TestViewportDragPastTopEdgeAutoScrolls(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true // paintViewportLocked early-returns; seed render manually

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	const bodyHeight = 10
	r.vpBodyHeight = bodyHeight
	r.vpHeight = bodyHeight
	// Start scrolled part-way down so there is content above the window to scroll into.
	r.vpScrollOffset = 5
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, 5, DiffThemeDark)

	// Simulate an in-progress drag whose end is pinned at the top body row.
	r.selectStartRow = r.vpLastRender.firstRow + 4 // an absolute row inside the window
	r.selectStartCol = 0
	r.selectEndRow = r.vpLastRender.firstRow // top of the window
	r.selectEndCol = 3
	r.selectDidDrag = true
	r.autoScrollCol = 3

	beforeOffset := r.vpScrollOffset
	r.autoScrollStepLocked(-1)

	if r.vpScrollOffset != beforeOffset-1 {
		t.Fatalf("expected scroll offset to decrease by 1 (from %d), got %d", beforeOffset, r.vpScrollOffset)
	}
	// Refresh the render at the new offset (paint was suppressed) and confirm the
	// selection end now pins to the newly-exposed top row.
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, r.vpScrollOffset, DiffThemeDark)
	if r.selectEndRow != r.vpScrollOffset {
		t.Fatalf("expected selection end pinned to new top row %d, got %d", r.vpScrollOffset, r.selectEndRow)
	}
}

// TestViewportSelectionExtractsOffScreenRows verifies that after auto-scrolling,
// the extracted selection text includes rows that are no longer in the visible
// window — extraction reads the full transcript (allLines), not just vr.lines.
func TestViewportSelectionExtractsOffScreenRows(t *testing.T) {
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	for i := 0; i < 30; i++ {
		r.vm.append(Frame{Kind: FrameStatus, Content: fmt.Sprintf("line %02d", i)})
	}

	const bodyHeight = 5
	r.vpBodyHeight = bodyHeight
	r.vpHeight = bodyHeight
	r.vpScrollOffset = 20
	r.vpFollow = false
	r.vpLastRender = renderViewport(&r.vm, 80, bodyHeight, 20, DiffThemeDark)

	// Select an absolute row range that spans well above the current window,
	// which starts at row 20. The first block starts at row 0 and each later
	// block carries a leading blank separator, so "line NN" lands at absolute
	// row 2*NN. Rows 2..22 therefore cover line 01..line 11, all off-screen.
	r.selectStartRow = 2
	r.selectStartCol = 0
	r.selectEndRow = 22
	r.selectEndCol = -1
	r.selectDidDrag = true

	text := r.extractSelectedTextLocked()
	// Off-screen early rows must be present (proves allLines, not the visible slice).
	for _, want := range []string{"line 01", "line 05", "line 11"} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected extracted text to contain off-screen %q, got:\n%s", want, text)
		}
	}
}

// An ownerless error belongs to the conversation's transcript.
//
// It used to be mirrored into whichever subagent view happened to be open, so a
// conversation whose turn failed painted its error under a subagent's own
// "subagent failed" and "Worked for" lines, in a view about a different run.
// The owner's 2026-11-17 ruling that the views are independent revises that
// contract: a view holds only the frames that name it, so a subagent's own error
// still lands in its view by AgentID while the conversation's stays in the
// conversation.
func TestViewportTerminalErrorStaysOutOfSubagentView(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	var out strings.Builder
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "task-explore-1"
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "example_tool",
		Content: "subagent tool output",
		Summary: "ran example tool",
		AgentID: agentID,
		Final:   true,
	})
	r.SetActiveView(agentID)
	out.Reset()

	r.PrintError(fmt.Errorf("context_length_exceeded: input too large"))

	if len(r.vm.blocks) != 1 || r.vm.blocks[0].frame.Kind != FrameError {
		t.Fatalf("primary transcript error = %#v", r.vm.blocks)
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 {
		t.Fatalf("the conversation's error was mirrored into the subagent's view: %#v", vm)
	}
	if painted := stripAllANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n")); strings.Contains(painted, "context_length_exceeded") {
		t.Fatalf("the subagent's viewport painted the conversation's error:\n%s", painted)
	}
}

// The mirrored error used to land after a subagent's closing "Worked for" line,
// which is what the owner's screenshot showed. With ownerless errors confined to
// the conversation, that view keeps only its own frames — and the conversation
// still puts its error ahead of its own turn-final status, the position a reader
// of a failed turn expects.
func TestOwnerlessErrorAfterSubagentWorkedLineStaysInPrimary(t *testing.T) {
	const agentID = "task-explore-2"
	r := NewRenderer(nil, nil)
	r.viewportMode = true

	r.RenderFrame(Frame{Kind: FrameTool, StepID: "sub-call", AgentID: agentID, Title: "shell", Final: true,
		ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "completed", AgentID: agentID}})
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 42m 49s", AgentID: agentID, Final: true})
	// The conversation's own turn closes behind the subagent that outlived it.
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1s", Final: true})

	r.SetActiveView(agentID)
	subBefore := len(r.perAgentVM[agentID].blocks)
	r.RenderFrame(Frame{Kind: FrameError, Title: "error", Content: "token-plan.maas: no such host", Final: true})

	if after := len(r.perAgentVM[agentID].blocks); after != subBefore {
		t.Fatalf("the conversation's error was appended to the subagent's view (%d -> %d blocks)", subBefore, after)
	}
	tail := r.perAgentVM[agentID].blocks[subBefore-1].frame
	if tail.Title != "Worked for 42m 49s" {
		t.Fatalf("the subagent's view no longer ends on its own worked line: %#v", tail)
	}

	blocks := r.vm.blocks
	if len(blocks) != 2 {
		t.Fatalf("primary transcript = %#v, want the turn's status and the error", blocks)
	}
	if blocks[0].frame.Kind != FrameError || blocks[1].frame.Title != "Worked for 1s" {
		t.Fatalf("the conversation's error must stay ahead of its turn-final status: %#v", blocks)
	}
}

// TestSetActiveViewShowsSubagentToolFramesByRosterKey guards the roster-Enter
// behaviour end to end. Subagent tool frames carry AgentID = the roster key
// (task_id); appendFrameViewportLocked routes them to perAgentVM[key], and
// pressing Enter on the roster row calls SetActiveView(key), which must paint
// that per-agent transcript. If the routing key and the roster key ever drift
// apart (the nested-subagent bug), the switched view is empty and Enter appears
// to "do nothing".
func TestSetActiveViewShowsSubagentToolFramesByRosterKey(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})
	r := NewRenderer(nil, nil)
	r.viewportMode = true
	r.composerSuppressed = true

	const rosterKey = "task-explore-1"

	// Primary-view frame and a subagent-tagged tool frame arrive interleaved.
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "primary answer"})
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "example_tool",
		Content: "subagent tool output",
		Summary: "ran example tool",
		ToolMeta: tool.ToolMeta{
			ToolName: "example_tool",
			Status:   "completed",
			Input:    map[string]any{"query": "subagent example"},
		},
		AgentID: rosterKey,
	})

	// The subagent tool frame must NOT be on the primary transcript.
	if got := stripANSI(strings.Join(renderViewport(&r.vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n")); strings.Contains(got, "subagent tool output") {
		t.Fatalf("subagent tool frame leaked onto primary view:\n%s", got)
	}
	// It must live on the per-agent VM keyed by the roster key.
	vm, ok := r.perAgentVM[rosterKey]
	if !ok || vm == nil {
		t.Fatalf("expected per-agent VM for roster key %q, got %v", rosterKey, r.perAgentVM)
	}

	// Enter on the roster row switches the active view to the roster key.
	r.SetActiveView(rosterKey)
	if r.ActiveView() != rosterKey {
		t.Fatalf("active view=%q want %q", r.ActiveView(), rosterKey)
	}
	painted := stripANSI(strings.Join(renderViewport(vm, 80, 24, 1<<30, DiffThemeDark).lines, "\n"))
	if !strings.Contains(painted, "example_tool") || !strings.Contains(painted, "subagent tool output") {
		t.Fatalf("switched subagent view should show its tool frame, got:\n%s", painted)
	}
}

func TestRendererBrowseStateRoundTripsPrimaryAndSubagentViews(t *testing.T) {
	build := func() *Renderer {
		r := NewRenderer(io.Discard, io.Discard)
		r.viewportMode = true
		r.composerSuppressed = true
		for i := 0; i < 50; i++ {
			r.vm.append(Frame{Kind: FrameMemoryCompact, Title: fmt.Sprintf("primary-%d", i), Content: "line\nline\nline\nline", Final: true})
		}
		agentVM := r.ensurePerAgentVM("agent-1")
		for i := 0; i < 50; i++ {
			agentVM.append(Frame{Kind: FrameTool, AgentID: "agent-1", StepID: fmt.Sprintf("tool-%d", i), Content: "line\nline\nline\nline", Final: true})
		}
		return r
	}

	live := build()
	live.vm.blocks[10].expanded = true
	live.perAgentVM["agent-1"].blocks[11].expanded = true
	live.viewBrowseState = map[string]viewportBrowseState{
		"": {ScrollOffset: 7, Follow: false, NewMessages: 2},
	}
	live.activeView = "agent-1"
	live.vpScrollOffset = 9
	live.vpFollow = false
	live.vpNewMessages = 3
	snapshot := live.SnapshotBrowseState()

	replayed := build()
	replayed.RestoreBrowseState(snapshot)
	if replayed.ActiveView() != "agent-1" {
		t.Fatalf("active view = %q, want agent-1", replayed.ActiveView())
	}
	if replayed.vpFollow || replayed.vpNewMessages != 3 {
		t.Fatalf("agent browse state = follow %v unseen %d", replayed.vpFollow, replayed.vpNewMessages)
	}
	if !replayed.perAgentVM["agent-1"].blocks[11].expanded {
		t.Fatal("subagent fold state was not restored")
	}
	replayed.SetActiveView("")
	if replayed.vpFollow || replayed.vpNewMessages != 2 {
		t.Fatalf("primary browse state = follow %v unseen %d", replayed.vpFollow, replayed.vpNewMessages)
	}
	if !replayed.vm.blocks[10].expanded {
		t.Fatal("primary fold state was not restored")
	}
}

func TestViewportToolFallbackOmitsSummaryForUnknownTool(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "unknown_tool",
		Content: strings.Join([]string{"row 01", "row 02", "row 03", "row 04", "row 05"}, "\n"),
		Summary: "running unknown_tool",
		Final:   true,
	})

	vr := renderViewport(&vm, 80, 20, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "unknown_tool") {
		t.Fatalf("expected tool title fallback, got:\n%s", plain)
	}
	if strings.Contains(plain, "running unknown_tool") {
		t.Fatalf("tool fallback must not leak full summary into header:\n%s", plain)
	}
	if !strings.Contains(plain, "row 01") {
		t.Fatalf("expected tool body to remain visible, got:\n%s", plain)
	}
}

// TestViewportFoldHeaderWrapsAndDoesNotDuplicate guards against three
// regressions in the viewport fold path for long mixed-language tool summaries:
//  1. The fold header must be wrapped to the viewport width (no overflow that
//     triggers terminal autowrap).
//  2. Continuation lines must respect contentRightMargin (no flush-right text).
//  3. The body must not contain header continuation lines (no duplicate text).
func TestViewportFoldHeaderWrapsAndDoesNotDuplicate(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	longBody := ""
	for i := 0; i < 300; i++ {
		longBody += fmt.Sprintf("line %03d\n", i)
	}
	const headerText = "完成工具调用后继续检查这个没有空格的中文摘要以确保软换行正确工作 duplicate-marker 后续内容"

	var vm viewModel
	vm.append(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Summary: "ran " + headerText + " exit 0",
		Content: longBody,
		Final:   true,
	})

	contentWidth := 80 - viewportRightPadding
	vr := renderViewport(&vm, contentWidth, 40, 1<<30, DiffThemeDark)

	// Use contentWidth directly for the max allowed width, as the body
	// rendering (formatToolOutputBlock) wraps to termWidth - contentRightMargin,
	// and contentWidth = forcedTermWidth - viewportRightPadding. The extra
	// viewportRightPadding (2) is free space; body lines may use it.
	maxAllowed := contentWidth
	markerCount := 0
	for i, line := range vr.lines {
		plain := stripANSI(line)
		// 1+2: no line may exceed the right margin. This must use terminal
		// display cells because UTF-8 byte length overcounts Chinese text.
		if lineWidth := displayLineWidth(line); lineWidth > maxAllowed {
			t.Fatalf("line %d exceeds right margin: width=%d max=%d: %q",
				i, lineWidth, maxAllowed, plain)
		}
		// 3: duplicate-marker belongs to a continuation header line and must
		// appear only once; a second copy means it leaked into the body.
		if strings.Contains(plain, "duplicate-marker") {
			markerCount++
		}
	}
	if markerCount != 1 {
		t.Fatalf("header marker appeared %d times, expected 1:\n%s",
			markerCount, stripANSI(strings.Join(vr.lines, "\n")))
	}

	plain := stripANSI(strings.Join(vr.lines, "\n"))
	flattened := strings.ReplaceAll(plain, "\n  │ ", "")
	flattened = strings.ReplaceAll(flattened, "\n", "")
	headerWithoutSpaces := strings.ReplaceAll(headerText, " ", "")
	if !strings.Contains(strings.ReplaceAll(flattened, " ", ""), headerWithoutSpaces) {
		t.Fatalf("folded header lost or changed mixed-language content:\n%s", plain)
	}
	// Sanity: the actual tool output must be present.
	if !strings.Contains(plain, "line 000") {
		t.Fatalf("folded body should show first output row, got:\n%s", plain)
	}
	if !strings.Contains(plain, "more lines") {
		t.Fatalf("folded body should show truncation hint, got:\n%s", plain)
	}
}

// TestViewportStripsTerminalBells ensures that raw BEL (0x07) bytes in model or
// tool output are not emitted to the terminal. Terminal.app shows a bell icon on
// the tab and plays the alert sound when it receives a BEL, which must not
// happen while a turn is still streaming.
func TestViewportStripsTerminalBells(t *testing.T) {
	vm := viewModel{}
	vm.append(Frame{Kind: FrameAssistant, Content: "hello\x07world", Final: true})
	vm.append(Frame{Kind: FrameTool, Title: "shell", Content: "beep\x07boop", Summary: "ran echo", Final: true})

	vr := renderViewport(&vm, 80, 24, 1<<30, DiffThemeDark)
	for i, line := range vr.lines {
		if strings.Contains(line, "\x07") {
			t.Fatalf("rendered line %d still contains BEL: %q", i, line)
		}
	}
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "helloworld") {
		t.Fatalf("expected BEL-stripped assistant text, got:\n%s", plain)
	}
	if !strings.Contains(plain, "beepboop") {
		t.Fatalf("expected BEL-stripped tool output, got:\n%s", plain)
	}
}

func TestViewportRunningShellShowsNewestLiveOutput(t *testing.T) {
	var output strings.Builder
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&output, "live line %02d\n", i)
	}
	vm := viewModel{}
	vm.append(Frame{
		Kind:            FrameTool,
		Title:           "shell",
		Content:         output.String(),
		StepID:          "shell-live",
		Summary:         "running tests",
		ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: "running"},
		StreamingOutput: true,
	})

	vr := renderViewport(&vm, 80, 40, 1<<30, DiffThemeDark)
	plain := stripANSI(strings.Join(vr.lines, "\n"))
	if !strings.Contains(plain, "live line 20") {
		t.Fatalf("live shell preview did not follow newest output:\n%s", plain)
	}
	if strings.Contains(plain, "live line 01") {
		t.Fatalf("collapsed live shell preview should show the output tail:\n%s", plain)
	}
	if !strings.Contains(plain, "earlier lines") {
		t.Fatalf("live shell preview should explain omitted earlier lines:\n%s", plain)
	}
}

// TestViewportPendingToolWrappedHeaderIsNotItsOwnOutput pins a running (or
// approval-parked) command whose header wraps onto many rows and that has no
// output yet. The fold used to take every row past the first as the body, so
// the header's own continuations were folded under a rebuilt header and
// repeated below it as an unstyled "output" preview in the terminal's
// foreground, under bare spaces where the header above had its "│" rule.
func TestViewportPendingToolWrappedHeaderIsNotItsOwnOutput(t *testing.T) {
	forceColorProfile(t)
	command := longShellCommand + " && echo fold-dup-marker && " + longShellCommand + " && " + longShellCommand
	cases := []struct {
		name      string
		status    string
		streaming bool
	}{
		{"running", "running", false},
		{"running streaming", "running", true},
		{"awaiting approval", "awaiting approval", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := viewModel{}
			vm.append(Frame{
				Kind:            FrameTool,
				Title:           "shell",
				StepID:          "shell-pending",
				ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: tc.status, Input: map[string]any{"command": command}},
				StreamingOutput: tc.streaming,
			})

			vr := renderViewport(&vm, 100, 40, 1<<30, DiffThemeDark)
			plain := stripANSI(strings.Join(vr.lines, "\n"))
			if n := strings.Count(plain, "fold-dup-marker"); n != 1 {
				t.Fatalf("header text appeared %d times, expected once:\n%s", n, plain)
			}
			if strings.Contains(plain, "more lines") || strings.Contains(plain, "earlier lines") {
				t.Fatalf("a card with no output must not fold:\n%s", plain)
			}
			if len(vr.lines) < 5 {
				t.Fatalf("expected the header to wrap onto at least 5 rows, got %d:\n%s", len(vr.lines), plain)
			}
			for i, row := range vr.lines {
				if i > 0 && !strings.HasPrefix(stripANSI(row), "  │ ") {
					t.Fatalf("header continuation row %d lost its rule: %q", i, row)
				}
				if !opensSGRBeforeVisibleText(row) {
					t.Fatalf("row %d is drawn in the terminal's own foreground: %q", i, row)
				}
			}
		})
	}
}

// TestViewportRunningToolHeaderRuleDoesNotChangeWithOutputLength pins that a
// running command's wrapped header keeps its "│" rule whether its live output
// fits inline or is folded behind the newest rows: the full and folded paths
// used to wrap under different gutters, so the rule appeared mid-run.
func TestViewportRunningToolHeaderRuleDoesNotChangeWithOutputLength(t *testing.T) {
	for _, outputLines := range []int{2, liveToolOutputMaxLines + 5} {
		var output strings.Builder
		for i := 1; i <= outputLines; i++ {
			fmt.Fprintf(&output, "live line %02d\n", i)
		}
		vm := viewModel{}
		vm.append(Frame{
			Kind:            FrameTool,
			Title:           "shell",
			Content:         output.String(),
			StepID:          "shell-live",
			ToolMeta:        tool.ToolMeta{ToolName: "shell", Status: "running", Input: map[string]any{"command": longShellCommand}},
			StreamingOutput: true,
		})

		vr := renderViewport(&vm, 100, 40, 1<<30, DiffThemeDark)
		var continuations int
		for _, row := range vr.lines[1:] {
			plain := stripANSI(row)
			if strings.Contains(plain, "live line") || strings.Contains(plain, "earlier lines") {
				break
			}
			if !strings.HasPrefix(plain, "  │ ") {
				t.Fatalf("%d output lines: header continuation lost its rule: %q\n%s",
					outputLines, plain, stripANSI(strings.Join(vr.lines, "\n")))
			}
			continuations++
		}
		if continuations == 0 {
			t.Fatalf("%d output lines: expected the header to wrap:\n%s",
				outputLines, stripANSI(strings.Join(vr.lines, "\n")))
		}
	}
}
