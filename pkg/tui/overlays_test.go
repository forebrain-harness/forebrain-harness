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
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/subscription"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"
)

type approvalPaintWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	painted chan struct{}
	once    sync.Once
	writes  chan struct{}
}

func newApprovalPaintWriter() *approvalPaintWriter {
	return &approvalPaintWriter{
		painted: make(chan struct{}),
		writes:  make(chan struct{}, 64),
	}
}

func (w *approvalPaintWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	hasOverlay := strings.Contains(w.buf.String(), "? for keys")
	w.mu.Unlock()
	if hasOverlay {
		w.once.Do(func() { close(w.painted) })
	}
	select {
	case w.writes <- struct{}{}:
	default:
	}
	return n, err
}

func (w *approvalPaintWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// clearWriteSignals drops pending write notifications so a later waitForWrites
// observes only paints that happen after this point.
func (w *approvalPaintWriter) clearWriteSignals() {
	for {
		select {
		case <-w.writes:
		default:
			return
		}
	}
}

func (w *approvalPaintWriter) waitForWrites(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-w.writes:
		case <-time.After(5 * time.Second):
			t.Fatal("approval overlay did not paint")
		}
	}
}

func (w *approvalPaintWriter) waitForPaint(t *testing.T) {
	t.Helper()
	select {
	case <-w.painted:
	case <-time.After(5 * time.Second):
		t.Fatal("approval overlay did not render")
	}
}

func TestApprovalOverlayRunDiscardsQueuedNavigationBeforeInitialRender(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}), nil)

	// This Down arrow represents navigation typed before the approval overlay
	// took exclusive ownership of stdin. It must not select option 2.
	if _, err := writeEnd.Write([]byte{0x1b, '[', 'B'}); err != nil {
		t.Fatalf("write stale navigation: %v", err)
	}

	type result struct {
		decision turn.ToolApprovalDecision
		err      error
	}
	done := make(chan result, 1)
	go func() {
		decision, err := overlay.Run()
		done <- result{decision: decision, err: err}
	}()

	out.waitForPaint(t)
	if _, err := writeEnd.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("Run: %v", got.err)
	}
	if !got.decision.Approved || got.decision.Denied || got.decision.Cancelled || got.decision.Update != nil {
		t.Fatalf("expected Enter to approve option 1 after discarding stale navigation, got %+v", got.decision)
	}
}

func TestApprovalOverlayRunResetsInitialFocusToFirstOption(t *testing.T) {
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, nil)
	overlay := newApprovalOverlay(context.Background(), &bytes.Buffer{}, rs, withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}), nil)
	overlay.cursor = 3

	go func() {
		_, _ = writeEnd.Write([]byte{'\r'})
		_ = writeEnd.Close()
	}()

	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !decision.Approved || decision.Denied || decision.Cancelled || decision.Update != nil {
		t.Fatalf("expected Enter to approve option 1 after open reset, got %+v", decision)
	}
}

func TestQuestionOverlayRunResetsInitialFocusToFirstOption(t *testing.T) {
	form := state.AskForm{Questions: []state.AskQuestion{{
		ID:     "q1",
		Prompt: "Pick one",
		Options: []state.AskOption{
			{ID: "a", Label: "Alpha"},
			{ID: "b", Label: "Beta"},
			{ID: "c", Label: "Gamma"},
		},
	}}}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, nil)
	overlay, err := newQuestionOverlay(context.Background(), &bytes.Buffer{}, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	overlay.cursor = 2

	go func() {
		_, _ = writeEnd.Write([]byte{'\r'})
		_ = writeEnd.Close()
	}()

	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !decision.Approved {
		t.Fatalf("expected approved answer, got %+v", decision)
	}
	var answer state.AskAnswer
	if err := json.Unmarshal([]byte(decision.AskAnswerJSON), &answer); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	if len(answer.Answers) != 1 || len(answer.Answers[0].OptionIDs) != 1 || answer.Answers[0].OptionIDs[0] != "a" {
		t.Fatalf("expected first option selected after open reset, got %+v", answer)
	}
}

func TestViewportSelectionOverlayForceHidesDesyncedHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	// Simulate a desync where the renderer believes the cursor is hidden, but the
	// terminal may still have a visible hardware cursor from earlier output.
	r.mu.Lock()
	r.cursorShown = false
	r.mu.Unlock()
	out.Reset()

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}, nil)
	overlay.renderViewport()

	rendered := out.String()
	if !strings.Contains(rendered, "\x1b[?25l") {
		t.Fatalf("selection overlay must explicitly hide a possibly desynced hardware cursor, got:\n%s", rendered)
	}
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("selection overlay must not show the hardware cursor, got:\n%s", rendered)
	}
}

// TestOverlaySeparatorStaysPinnedWhileScrolling guards the fix for a tall modal
// overlay losing its top border: the separator rule used to be prepended INTO
// the scrollable slice, so the first wheel notch scrolled it away and the
// overlay appeared fused to the transcript above it. The rule is pinned to row
// 0 of the composer block and only the content below it scrolls.
func TestOverlaySeparatorStaysPinnedWhileScrolling(t *testing.T) {
	setForcedTermSize(80, 12)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	for i := 0; i < 40; i++ {
		r.RenderFrame(Frame{Kind: FrameStatus, Content: fmt.Sprintf("transcript line %d", i), Final: true})
	}

	// 20 lines against a maxComposerHeight of 12 - 4 = 8: the overlay is tall
	// enough to be independently scrollable.
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("overlay line %d", i)
	}
	r.BeginComposerOverlay()
	r.SetOverlayComposer(lines, -1, 0)

	sep := overlaySeparatorLine(forcedTermWidth - viewportRightPadding)

	// Scroll from the top all the way to the bottom; the rule must head the
	// block at every offset, with the content sliding underneath it.
	for step := 0; ; step++ {
		got := r.vpLastComposer.lines
		if len(got) == 0 {
			t.Fatalf("step %d: overlay painted no rows", step)
		}
		if got[0] != sep {
			t.Fatalf("step %d (scroll offset %d): first overlay row = %q, want the separator rule %q",
				step, r.overlayScrollOffset, got[0], sep)
		}
		if len(got) < 2 {
			t.Fatalf("step %d: overlay painted only the separator", step)
		}
		want := fmt.Sprintf("overlay line %d", r.overlayScrollOffset)
		if got[1] != want {
			t.Fatalf("step %d: row below the separator = %q, want %q", step, got[1], want)
		}
		// The pinned rule replaces one content row, so the block height is
		// unchanged from the pre-fix layout.
		if len(got) != 8 {
			t.Fatalf("step %d: overlay block height = %d, want 8", step, len(got))
		}

		before := r.overlayScrollOffset
		r.ViewportScrollOverlay(1)
		if r.overlayScrollOffset == before {
			break // reached max scroll
		}
		if step > 40 {
			t.Fatalf("overlay scroll did not converge")
		}
	}

	// At the bottom the last overlay line is visible and the rule is still there.
	got := r.vpLastComposer.lines
	if got[0] != sep {
		t.Fatalf("at max scroll: first overlay row = %q, want the separator rule", got[0])
	}
	if last := got[len(got)-1]; last != "overlay line 19" {
		t.Fatalf("at max scroll: last overlay row = %q, want %q", last, "overlay line 19")
	}
}

// TestOverlayCursorRowAccountsForPinnedSeparator guards the cursor offset math
// across the pin: the caret row is reported in content coordinates and must be
// shifted past the separator only after the content slice is taken.
func TestOverlayCursorRowAccountsForPinnedSeparator(t *testing.T) {
	setForcedTermSize(80, 12)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("overlay line %d", i)
	}

	// A caret near the end forces an auto-scroll; wherever it lands, the
	// reported row must point at the line that actually holds the caret.
	const caret = 18
	r.BeginComposerOverlay()
	r.SetOverlayComposer(lines, caret, 0)

	cb := r.vpLastComposer
	if cb.cursorRow <= 0 {
		t.Fatalf("caret row = %d, want a row below the pinned separator", cb.cursorRow)
	}
	if cb.cursorRow >= len(cb.lines) {
		t.Fatalf("caret row %d is outside the %d painted overlay rows", cb.cursorRow, len(cb.lines))
	}
	if got, want := cb.lines[cb.cursorRow], fmt.Sprintf("overlay line %d", caret); got != want {
		t.Fatalf("caret row %d holds %q, want %q", cb.cursorRow, got, want)
	}
}

// TestMouseWheelEventCarriesPointerPosition guards the fix to
// mouseEventFromSGR: wheel notches must carry the pointer's col/row so
// ViewportScrollAt can route them to the overlay (when the cursor is over it)
// instead of always scrolling the transcript at row 0.
func TestMouseWheelEventCarriesPointerPosition(t *testing.T) {
	// Wheel up: Cb=64 (bit6 set, bit0 clear => up), Cx=6 => col 5, Cy=11 => row 10.
	ev, ok := parseSGRMouse([]byte("\x1b[<64;6;11M"))
	if !ok {
		t.Fatalf("parseSGRMouse failed to decode wheel-up report")
	}
	if !ev.wheel || !ev.wheelUp {
		t.Fatalf("decoded wheel-up report wrong: %+v", ev)
	}
	got, ok := mouseEventFromSGR(ev)
	if !ok {
		t.Fatalf("mouseEventFromSGR dropped a wheel report")
	}
	if got.kind != inputEventMouseWheel {
		t.Fatalf("expected inputEventMouseWheel, got %v", got.kind)
	}
	if got.wheelDelta != -wheelScrollLines {
		t.Fatalf("wheel-up delta = %d, want %d", got.wheelDelta, -wheelScrollLines)
	}
	if got.mouseCol != 5 || got.mouseRow != 10 {
		t.Fatalf("wheel event must carry pointer position col=5 row=10, got col=%d row=%d", got.mouseCol, got.mouseRow)
	}

	// Wheel down: Cb=65 (bit6 set, bit0 set => down), same position.
	ev2, ok := parseSGRMouse([]byte("\x1b[<65;6;11M"))
	if !ok {
		t.Fatalf("parseSGRMouse failed to decode wheel-down report")
	}
	got2, ok := mouseEventFromSGR(ev2)
	if !ok {
		t.Fatalf("mouseEventFromSGR dropped a wheel report")
	}
	if got2.wheelDelta != wheelScrollLines {
		t.Fatalf("wheel-down delta = %d, want %d", got2.wheelDelta, wheelScrollLines)
	}
	if got2.mouseCol != 5 || got2.mouseRow != 10 {
		t.Fatalf("wheel-down event must carry pointer position col=5 row=10, got col=%d row=%d", got2.mouseCol, got2.mouseRow)
	}
}

// TestViewportScrollAtOverTallOverlayScrollsOverlay verifies that a wheel notch
// whose pointer is over a tall (scrollable) composer overlay scrolls the overlay
// content, not the transcript.
func TestViewportScrollAtOverTallOverlayScrollsOverlay(t *testing.T) {
	setForcedTermSize(80, 12)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Enough transcript to be independently scrollable, so a leaked wheel would
	// be observable as a transcript scroll.
	for i := 0; i < 40; i++ {
		r.RenderFrame(Frame{Kind: FrameStatus, Content: fmt.Sprintf("transcript line %d", i), Final: true})
	}
	out.Reset()

	// Tall overlay: 20 lines + separator = 21 > maxComposerHeight (= 12 - 4 = 8).
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = fmt.Sprintf("overlay line %d", i)
	}
	r.BeginComposerOverlay()
	r.SetOverlayComposer(lines, -1, 0)

	if r.overlayScrollOffset != 0 {
		t.Fatalf("tall overlay should start unscrolled, got offset %d", r.overlayScrollOffset)
	}
	bodyHeight := r.vpBodyHeight

	// Wheel down over the overlay area.
	r.ViewportScrollAt(1, 0, bodyHeight)
	if r.overlayScrollOffset != 1 {
		t.Fatalf("wheel over tall overlay should scroll overlay by 1, got offset %d", r.overlayScrollOffset)
	}
	// The transcript must be untouched: follow stays armed and offset pinned.
	if !r.vpFollow {
		t.Fatalf("wheel over overlay leaked to transcript (follow disarmed)")
	}
}

// TestViewportScrollAtOverShortOverlayFallsThroughToTranscript verifies that a
// wheel notch over a short overlay that cannot scroll falls through to the
// transcript instead of being swallowed. This preserves the pre-overlay-scroll
// behaviour where wheeling during a short picker scrolled the conversation.
func TestViewportScrollAtOverShortOverlayFallsThroughToTranscript(t *testing.T) {
	setForcedTermSize(80, 12)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	for i := 0; i < 40; i++ {
		r.RenderFrame(Frame{Kind: FrameStatus, Content: fmt.Sprintf("transcript line %d", i), Final: true})
	}
	out.Reset()

	// Short overlay: 3 lines + separator = 4, fits in maxComposerHeight (8).
	r.BeginComposerOverlay()
	r.SetOverlayComposer([]string{"a", "b", "c"}, -1, 0)

	if r.overlayScrollOffset != 0 {
		t.Fatalf("short overlay must not scroll, got offset %d", r.overlayScrollOffset)
	}
	bodyHeight := r.vpBodyHeight

	// Wheel up over the overlay area: overlay can't scroll, so it must fall
	// through to the transcript.
	r.ViewportScrollAt(-1, 0, bodyHeight)
	if r.overlayScrollOffset != 0 {
		t.Fatalf("short overlay must not scroll, got offset %d", r.overlayScrollOffset)
	}
	if r.vpFollow {
		t.Fatalf("wheel over short overlay should fall through and scroll transcript (disarm follow)")
	}
}

// TestApprovalOverlayWheelScrollsTallOverlay verifies the approval overlay's
// Run loop routes mouse-wheel notches to the viewport so a tall overlay (long
// wrapped command, file diff, keymap/explain panes) can be scrolled with the
// wheel instead of only PgUp/PgDn. Before the fix Run dropped every mouse
// event including wheel notches.
func TestApprovalOverlayWheelScrollsTallOverlay(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	// A long command so the "Command:" line wraps to many rows, pushing the
	// overlay taller than its allocated area (independently scrollable).
	longCmd := strings.Repeat("echo-"+strings.Repeat("x", 30)+" ", 20)
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: fmt.Sprintf(`{"command":%q}`, longCmd),
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	// Render once to establish the overlay layout. A tall overlay opens
	// anchored at the end of its content so the option rows are on screen.
	overlay.renderViewport()
	r.mu.Lock()
	startOffset := r.overlayScrollOffset
	bodyHeight := r.vpBodyHeight
	r.mu.Unlock()
	if startOffset <= 0 {
		t.Fatalf("tall overlay should open anchored on its options, got offset %d", startOffset)
	}
	if bodyHeight < 1 {
		t.Fatalf("unexpected bodyHeight %d", bodyHeight)
	}

	// Input must arrive after Run's first paint; earlier bytes are pre-open
	// input that Run discards.
	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForWrites(t, 1)
	// Inject a wheel-up SGR report over the overlay area (row well within the
	// bottom-pinned overlay block), then Enter to commit option 1 and exit.
	// The overlay opens at the end of its content, so wheeling UP is what
	// proves the notch reached it.
	// ESC [ < 64 ; 5 ; <row+1> M  => wheel up at col 4, screen row `row`.
	wheelRow := bodyHeight + 2
	seq := fmt.Sprintf("\x1b[<64;5;%dM", wheelRow+1)
	if _, err := writeEnd.Write([]byte(seq)); err != nil {
		t.Fatalf("write wheel event: %v", err)
	}
	// Esc ends the overlay without a repaint (plan 129's No row would reopen
	// the editor and re-anchor the scroll the wheel just moved).
	if _, err := writeEnd.Write([]byte{0x1b}); err != nil {
		t.Fatalf("write Esc: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	r.mu.Lock()
	got := r.overlayScrollOffset
	r.mu.Unlock()
	if got >= startOffset {
		t.Fatalf("wheel-up over tall approval overlay should scroll it; overlayScrollOffset=%d (open offset %d, bodyHeight=%d)", got, startOffset, bodyHeight)
	}
}

// TestApprovalOverlayReopenDropsStaleScrollOffset checks that an offset left by
// a previous modal never carries into a freshly opened approval: the new
// overlay positions itself from its own content, anchored at the end so its
// option rows are visible under a body (a full file diff, a wrapped command)
// taller than the overlay area.
func TestApprovalOverlayReopenDropsStaleScrollOffset(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	longCmd := strings.Repeat("echo-"+strings.Repeat("x", 30)+" ", 20)
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: fmt.Sprintf(`{"command":%q}`, longCmd),
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	r.mu.Lock()
	r.overlayScrollOffset = 5
	r.mu.Unlock()

	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForWrites(t, 1)
	r.mu.Lock()
	openOffset := r.overlayScrollOffset
	wantOffset := r.overlayMaxScrollLocked()
	r.mu.Unlock()
	if openOffset == 5 {
		t.Fatalf("reopened approval overlay kept the stale scroll offset")
	}
	if openOffset != wantOffset {
		t.Fatalf("reopened approval overlay should anchor on its option rows (offset %d), got %d", wantOffset, openOffset)
	}

	// The fallback row is the No input row (plan 129): the first Enter opens
	// its editor, an empty second Enter refuses without words.
	if _, err := writeEnd.Write([]byte{'\r', '\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}
}

func TestQuestionOverlayWheelScrollsTallOverlay(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	// 30 options => the option list wraps well past the overlay's allocated
	// area, making it independently scrollable.
	opts := make([]state.AskOption, 30)
	for i := range opts {
		opts[i] = state.AskOption{
			ID:          fmt.Sprintf("opt-%d", i),
			Label:       fmt.Sprintf("Option %d", i),
			Description: fmt.Sprintf("description text for option number %d", i),
		}
	}
	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose an option", Options: opts}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	req := turn.ToolApprovalRequest{AskFormJSON: string(payload)}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay, err := newQuestionOverlay(context.Background(), out, rs, req)
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}

	// Render once to establish layout; the overlay should start unscrolled
	// (the question overlay hides the hardware cursor with cursorRow=-1, so
	// no auto-scroll fights the manual offset).
	overlay.render()
	r.mu.Lock()
	startOffset := r.overlayScrollOffset
	bodyHeight := r.vpBodyHeight
	r.mu.Unlock()
	if startOffset != 0 {
		t.Fatalf("overlay should start unscrolled, got offset %d", startOffset)
	}
	if bodyHeight < 1 {
		t.Fatalf("unexpected bodyHeight %d", bodyHeight)
	}

	// Input must arrive after Run's first paint; earlier bytes are pre-open
	// input that Run discards.
	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForWrites(t, 1)
	// Inject a wheel-down SGR report over the overlay area, then Enter.
	// Single-question single-select auto-submits on Enter, exiting Run.
	wheelRow := bodyHeight + 2
	seq := fmt.Sprintf("\x1b[<65;5;%dM", wheelRow+1)
	if _, err := writeEnd.Write([]byte(seq)); err != nil {
		t.Fatalf("write wheel event: %v", err)
	}
	if _, err := writeEnd.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	r.mu.Lock()
	got := r.overlayScrollOffset
	r.mu.Unlock()
	if got <= 0 {
		t.Fatalf("wheel-down over tall question overlay should scroll it; overlayScrollOffset=%d (bodyHeight=%d)", got, bodyHeight)
	}
}

func TestQuestionOverlayReopenResetsScrollOffset(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	opts := make([]state.AskOption, 30)
	for i := range opts {
		opts[i] = state.AskOption{
			ID:          fmt.Sprintf("opt-%d", i),
			Label:       fmt.Sprintf("Option %d", i),
			Description: fmt.Sprintf("description text for option number %d", i),
		}
	}
	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose an option", Options: opts}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	req := turn.ToolApprovalRequest{AskFormJSON: string(payload)}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay, err := newQuestionOverlay(context.Background(), out, rs, req)
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}

	r.mu.Lock()
	r.overlayScrollOffset = 7
	r.mu.Unlock()

	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForWrites(t, 1)
	if _, err := writeEnd.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	r.mu.Lock()
	got := r.overlayScrollOffset
	r.mu.Unlock()
	if got != 0 {
		t.Fatalf("reopened question overlay should reset scroll offset to 0, got %d", got)
	}
}

// tallQuestionForm returns a single-select form whose option list is taller
// than the overlay area of a 16-row terminal: n options, each a one-row label
// over a one-row description. Numbers are zero-padded so no label is a prefix
// of another.
func tallQuestionForm(n int) state.AskForm {
	opts := make([]state.AskOption, n)
	for i := range opts {
		opts[i] = state.AskOption{
			ID:          fmt.Sprintf("opt-%d", i),
			Label:       fmt.Sprintf("Option %02d", i),
			Description: fmt.Sprintf("note %02d", i),
		}
	}
	return state.AskForm{
		Title: "Pick one",
		Questions: []state.AskQuestion{{
			ID: "q1", Prompt: "Choose one of the options below", Options: opts,
		}},
	}
}

// manyQuestionForm returns an n-question single-select form: once every
// question is answered its review lists each prompt over its answer, which
// for n of them is taller than the overlay area of a 16-row terminal.
func manyQuestionForm(n int) state.AskForm {
	questions := make([]state.AskQuestion, n)
	for i := range questions {
		questions[i] = state.AskQuestion{
			ID:      fmt.Sprintf("q%d", i+1),
			Prompt:  fmt.Sprintf("Question %d", i+1),
			Options: []state.AskOption{{ID: "x", Label: "X"}, {ID: "y", Label: "Y"}},
		}
	}
	return state.AskForm{Title: "Survey", Questions: questions}
}

// openQuestionOverlay wires a question overlay to a viewport renderer the way
// Run does before its first key, and renders it once.
func openQuestionOverlay(r *Renderer, form state.AskForm) *questionOverlay {
	o := newTestOverlay(form)
	o.rs = newRawSelector(nil, r)
	o.resetFocusForOpen()
	o.rs.resetOverlayViewportState()
	o.render()
	return o
}

// arrowRow is the painted row carrying the question overlay's pointer, or ""
// when the pointer is off screen. The arrow itself is common text (an answer
// may spell one), so only the accent-styled run the cursor is painted with
// counts as the pointer — which is why this reads the painted rows before
// stripANSI, unlike paintedScreen.
func arrowRow(r *Renderer) string {
	r.mu.Lock()
	rows := append([]string(nil), r.vpPainted...)
	r.mu.Unlock()
	for _, row := range rows {
		if strings.Contains(row, "\x1b[36m>") || strings.Contains(row, "\x1b[38;5;110m>") {
			return stripANSI(row)
		}
	}
	return ""
}

// flattenedScreen is a painted screen with its row breaks and repeated spaces
// folded, so a phrase the overlay wrapped across rows is found whole.
func flattenedScreen(screen string) string {
	return strings.Join(strings.Fields(screen), " ")
}

// The reported bug: a user_interaction list taller than the overlay area kept
// its window at the top while the pointer walked down, so the > and the row it
// was on left the screen. The window must follow the pointer, carrying the
// focused option's description with it, and come back up with it.
func TestQuestionOverlayArrowKeysKeepTheFocusedRowOnScreen(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	o := openQuestionOverlay(r, tallQuestionForm(30))

	press := func(key parsedKey) {
		t.Helper()
		if _, done := o.handleKey(key); done {
			t.Fatalf("key %v ended the overlay", key.kind)
		}
		o.render()
	}
	// focused asserts the pointer is on screen on the row naming want, and
	// that note — the focused option's description, "" for none — is on
	// screen with it.
	focused := func(step, want, note string) {
		t.Helper()
		if row := arrowRow(r); !strings.Contains(row, want) {
			t.Fatalf("%s: the pointer is not on the row %q (pointer row %q):\n%s", step, want, row, paintedScreen(r))
		}
		if note != "" && !strings.Contains(paintedScreen(r), note) {
			t.Fatalf("%s: the focused option's description %q is off screen:\n%s", step, note, paintedScreen(r))
		}
	}

	focused("open", "Option 00", "note 00")
	// A row already on screen moves nothing above it.
	press(parsedKey{kind: rawKeyDown})
	focused("Down to option 1", "Option 01", "note 01")
	if screen := flattenedScreen(paintedScreen(r)); !strings.Contains(screen, "Choose one of the options below") {
		t.Fatalf("Down to a row already on screen scrolled the question away:\n%s", screen)
	}

	// 9 jumps to the ninth option, far below the first screen; 1 comes back.
	press(parsedKey{kind: rawKeyRune, r: '9'})
	focused("9", "Option 08", "note 08")
	press(parsedKey{kind: rawKeyRune, r: '1'})
	focused("1", "Option 00", "note 00")
	if screen := paintedScreen(r); !strings.Contains(screen, "q1") {
		t.Fatalf("the first row must bring the tab bar back:\n%s", screen)
	}

	// Down through every option, then Other, then "Chat about this".
	for i := 1; i < 30; i++ {
		press(parsedKey{kind: rawKeyDown})
		focused(fmt.Sprintf("Down to option %d", i), fmt.Sprintf("Option %02d", i), fmt.Sprintf("note %02d", i))
	}
	press(parsedKey{kind: rawKeyDown})
	focused("Down to Other", "Other", "")
	press(parsedKey{kind: rawKeyDown})
	focused("Down to Chat about this", "Chat about this", "")
	r.mu.Lock()
	lowest := r.overlayScrollOffset
	r.mu.Unlock()
	if lowest == 0 {
		t.Fatal("the list is taller than the overlay area, so following the pointer must have scrolled it")
	}
	// The form's last row carries its key hint along.
	if screen := flattenedScreen(paintedScreen(r)); !strings.Contains(screen, "esc to cancel") {
		t.Fatalf("the pointer on the last row left the key hint off screen:\n%s", screen)
	}

	// And back up: each row in turn, then the top of the form.
	press(parsedKey{kind: rawKeyUp})
	focused("Up to Other", "Other", "")
	for i := 29; i >= 0; i-- {
		press(parsedKey{kind: rawKeyUp})
		focused(fmt.Sprintf("Up to option %d", i), fmt.Sprintf("Option %02d", i), fmt.Sprintf("note %02d", i))
	}
	if screen := paintedScreen(r); !strings.Contains(screen, "Choose one of the options below") {
		t.Fatalf("the first row must bring the question back:\n%s", screen)
	}
	r.mu.Lock()
	offset := r.overlayScrollOffset
	r.mu.Unlock()
	if offset != 0 {
		t.Fatalf("the first row is the top of the form, offset=%d", offset)
	}
}

// A narrower terminal wraps the overlay's long rows onto more of them, so the
// pointer's rows move down under a selection that did not move: the window
// must be aimed at them again on the repaint the resize causes.
func TestQuestionOverlayFocusFollowsAcrossAResize(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	form := tallQuestionForm(30)
	// A question long enough to take more rows the narrower the terminal gets.
	form.Questions[0].Prompt = strings.Repeat("Choose wisely ", 6)
	o := openQuestionOverlay(r, form)
	for i := 0; i < 12; i++ {
		if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
			t.Fatalf("Down %d ended the overlay", i)
		}
	}
	o.render()
	if row := arrowRow(r); !strings.Contains(row, "Option 12") {
		t.Fatalf("Down to option 12 lost the pointer (pointer row %q):\n%s", row, paintedScreen(r))
	}

	setForcedTermSize(20, 16)
	r.ViewportResize()
	if row := arrowRow(r); !strings.Contains(row, "Option 12") {
		t.Fatalf("after the resize the pointer is off screen (pointer row %q):\n%s", row, paintedScreen(r))
	}
	if screen := paintedScreen(r); !strings.Contains(screen, "note 12") {
		t.Fatalf("after the resize the focused option's description is off screen:\n%s", screen)
	}
}

// The wheel is the user's own scroll through the list: a repaint alone must
// not pull the window back to the pointer over it, but the next key, which
// re-renders the overlay, does re-anchor on the pointer.
func TestQuestionOverlayWheelScrollHoldsUntilTheNextKey(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	o := openQuestionOverlay(r, tallQuestionForm(30))
	for i := 0; i < 12; i++ {
		if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
			t.Fatalf("Down %d ended the overlay", i)
		}
	}
	o.render()
	offset := func() int {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.overlayScrollOffset
	}
	followed := offset()
	if followed == 0 {
		t.Fatal("following the pointer down to option 12 must have scrolled the overlay")
	}

	// Wheel up three rows to read what the pointer scrolled past.
	if !r.ViewportScrollOverlay(-3) {
		t.Fatal("the overlay had room to scroll up")
	}
	if got := offset(); got != followed-3 {
		t.Fatalf("wheel up by 3 moved the overlay to %d, want %d", got, followed-3)
	}
	// A status tick repaints without re-installing the overlay: the user's
	// scroll stands.
	r.mu.Lock()
	r.paintViewportLocked()
	r.mu.Unlock()
	if got := offset(); got != followed-3 {
		t.Fatalf("a repaint snapped the window back over the user's scroll: offset=%d, want %d", got, followed-3)
	}

	// The next key moves the pointer, and the window returns to it.
	if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
		t.Fatal("Down ended the overlay")
	}
	o.render()
	if row := arrowRow(r); !strings.Contains(row, "Option 13") {
		t.Fatalf("Down after a wheel scroll lost the pointer (pointer row %q):\n%s", row, paintedScreen(r))
	}
	if got := offset(); got <= followed-3 {
		t.Fatalf("the window did not come back down to the pointer: offset=%d", got)
	}
}

// The review behind the Submit tab is the same list in another shape: with
// enough questions its Submit/Cancel rows start below the overlay area, and
// the pointer on them must still be seen.
func TestQuestionOverlaySubmitViewKeepsTheChosenActionOnScreen(t *testing.T) {
	r := newComposerRenderer(t, 60, 16)
	o := openQuestionOverlay(r, manyQuestionForm(10))
	// Enter picks each question's first option and advances; the last one
	// opens the review.
	for i := 0; i < 10; i++ {
		if _, done := o.handleKey(parsedKey{kind: rawKeyEnter}); done {
			t.Fatalf("Enter on question %d ended the overlay", i+1)
		}
	}
	if !o.inSubmitView() {
		t.Fatalf("expected the review after the last question, current=%d", o.current)
	}
	o.render()
	if row := arrowRow(r); !strings.Contains(row, "Submit answers") {
		t.Fatalf("the review opened with its pointer off screen (pointer row %q):\n%s", row, paintedScreen(r))
	}
	if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
		t.Fatal("Down ended the overlay")
	}
	o.render()
	if row := arrowRow(r); !strings.Contains(row, "Cancel") {
		t.Fatalf("Down to Cancel lost the pointer (pointer row %q):\n%s", row, paintedScreen(r))
	}
	if screen := flattenedScreen(paintedScreen(r)); !strings.Contains(screen, "esc to cancel") {
		t.Fatalf("the pointer on the last row left the key hint off screen:\n%s", screen)
	}
}

// A question longer than the overlay area leaves no room above the first row
// for the tab bar and the question: the pointer must still be seen there, so
// the window opens on the row instead of the form's top.
func TestQuestionOverlayLongQuestionKeepsTheFirstRowOnScreen(t *testing.T) {
	r := newComposerRenderer(t, 40, 16)
	form := tallQuestionForm(3)
	// Twelve rows of question at this width, against ten rows of overlay area.
	form.Questions[0].Prompt = strings.Repeat("Choose wisely ", 30)
	openQuestionOverlay(r, form)
	if row := arrowRow(r); !strings.Contains(row, "Option 00") {
		t.Fatalf("the pointer on the first row is off screen under a long question (pointer row %q):\n%s", row, paintedScreen(r))
	}
	if screen := paintedScreen(r); !strings.Contains(screen, "note 00") {
		t.Fatalf("the first option's description is off screen under a long question:\n%s", screen)
	}
}

// The focused option's preview belongs to that option: it must sit under its
// own row (where the paint can keep it on screen with the pointer) and travel
// with the pointer, not sit after the whole list.
func TestQuestionOverlayPreviewStaysWithItsOption(t *testing.T) {
	// 20 rows, not 16: the option, its description and a two-line preview are
	// six rows of focus, and at 16 rows the window's last row is the preview's
	// — the option after it would be the first line cut, and the ordering this
	// test is about would be unobservable there.
	r := newComposerRenderer(t, 60, 20)
	form := tallQuestionForm(12)
	form.Questions[0].Options[0].Preview = "first preview line\nPREVIEW_LAST_LINE"
	o := openQuestionOverlay(r, form)

	rowOf := func(screen, want string) int {
		for i, row := range strings.Split(screen, "\n") {
			if strings.Contains(row, want) {
				return i
			}
		}
		return -1
	}
	screen := paintedScreen(r)
	if got := arrowRow(r); !strings.Contains(got, "Option 00") {
		t.Fatalf("the pointer is not on option 0 (pointer row %q):\n%s", got, screen)
	}
	if !strings.Contains(screen, "PREVIEW_LAST_LINE") {
		t.Fatalf("the focused option's preview is off screen:\n%s", screen)
	}
	option, preview, next := rowOf(screen, "Option 00"), rowOf(screen, "PREVIEW_LAST_LINE"), rowOf(screen, "Option 01")
	if !(option < preview && preview < next) {
		t.Fatalf("the preview must sit between its option and the next one (option %d, preview %d, next %d):\n%s", option, preview, next, screen)
	}

	// Moving the pointer away from option 0 takes its preview with it.
	for i := 0; i < 5; i++ {
		if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
			t.Fatalf("Down %d ended the overlay", i)
		}
	}
	o.render()
	if screen := paintedScreen(r); strings.Contains(screen, "PREVIEW_LAST_LINE") {
		t.Fatalf("option 0's preview stayed after the pointer left it:\n%s", screen)
	}
}

// The Other field's caret is the renderer's software caret, so a text longer
// than the overlay used to type off the bottom of the screen: the caret must be
// brought into view on its own row.
func TestQuestionOverlayOtherCaretStaysOnScreenWhileTyping(t *testing.T) {
	r := newComposerRenderer(t, 30, 16)
	form := tallQuestionForm(6)
	o := openQuestionOverlay(r, form)
	// Down to the Other row, then type a text far longer than the overlay.
	for i := 0; i < 6; i++ {
		if _, done := o.handleKey(parsedKey{kind: rawKeyDown}); done {
			t.Fatalf("Down %d ended the overlay", i)
		}
	}
	if !o.editingOther {
		t.Fatalf("the Other row must open its editor, cursor=%d otherIdx=%d", o.cursor, o.otherIdx())
	}
	// Three hundred characters rather than a shorter text: at this width the
	// field wraps to 28 columns a row against a ten-row overlay area, so the
	// field itself must be taller than the window before a head-preserving focus
	// range can leave the caret — which sits at the end of the text — below it.
	// A hundred and twenty characters wrap to ten rows here and would prove
	// nothing.
	for _, rn := range strings.Repeat("abcdefghij", 30) {
		if _, done := o.handleKey(parsedKey{kind: rawKeyRune, r: rn}); done {
			t.Fatalf("typing %q ended the overlay", rn)
		}
	}
	o.render()

	// The caret is the renderer's software caret, painted on the row and column
	// the reflow put the field's text on — read back from what the painter
	// recorded, which is where the terminal draws it.
	r.EnableSoftwareCursor()
	o.render()
	r.mu.Lock()
	caretRow := r.vpCursor.row
	rows := append([]string(nil), r.vpPainted...)
	r.mu.Unlock()
	if caretRow < 0 || caretRow >= len(rows) {
		t.Fatalf("the Other caret is off screen after typing a long text (row %d of %d):\n%s",
			caretRow, len(rows), paintedScreen(r))
	}
	if got := stripANSI(rows[caretRow]); !strings.Contains(got, "abcdefghij") {
		t.Fatalf("the caret row must carry the field's text, got %q:\n%s", got, paintedScreen(r))
	}
	// The caret stands at the end of the text, so no row below it carries any.
	for i := caretRow + 1; i < len(rows); i++ {
		if strings.Contains(stripANSI(rows[i]), "abcdefghij") {
			t.Fatalf("the caret is not on the text's last row (row %d):\n%s", caretRow, paintedScreen(r))
		}
	}
}

// A narrow terminal wraps the held-message prompt onto more rows than the
// overlay area holds: the two answers must still be seen, so the pointer can
// be answered at all.
func TestHeldPeerOverlayKeepsItsAnswersOnScreenInANarrowTerminal(t *testing.T) {
	r := newComposerRenderer(t, 20, 16)
	held := process.HeldPeerMessage{
		FromName: "peer-a",
		Preview:  strings.Repeat("a held message line that wraps onto more rows than fit ", 3),
		Cause:    event.PeerHoldCauseHoldAll,
	}
	o := newHeldPeerOverlay(context.Background(), io.Discard, newRawSelector(nil, r), held)
	o.render()
	screen := paintedScreen(r)
	if !strings.Contains(screen, "Release") || !strings.Contains(screen, "Deny") {
		t.Fatalf("the answers are off screen in a narrow terminal:\n%s", screen)
	}
	if row := arrowRow(r); !strings.Contains(row, "Release") {
		t.Fatalf("the pointer is not on the answered row (pointer row %q):\n%s", row, screen)
	}
}

// A question header is arbitrary model text and the tab chip is the only place
// the terminal shows it; that chip row is one logical overlay line, so the
// paint must fold a header longer than the terminal — including one with no
// space to break at — onto further rows inside the overlay's width instead of
// running it off the card.
func TestQuestionHeaderChipWrapsAtTheTerminalWidth(t *testing.T) {
	setForcedTermSize(40, 16)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	// One header with no break opportunities at all and one CJK phrase: every
	// terminal width below the header's own must still hold the tab row.
	headers := []string{
		"交付方式与修改范围以及验收标准请在此一并确认清楚再继续往下走",
		"AVeryLongHeaderWithoutAnySpacesToBreakAtAllAVeryLongHeaderWithout",
	}
	questions := make([]state.AskQuestion, len(headers))
	for i, header := range headers {
		questions[i] = state.AskQuestion{
			ID:     header,
			Prompt: fmt.Sprintf("Question %d", i+1),
			Options: []state.AskOption{
				{ID: "a", Label: "A"},
				{ID: "b", Label: "B"},
			},
			AllowOther: true,
		}
	}
	payload, err := json.Marshal(state.AskForm{Title: "Pick one", Questions: questions})
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay, err := newQuestionOverlay(context.Background(), out, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	overlay.render()

	width := 40 - viewportRightPadding
	r.mu.Lock()
	rows, refs := r.overlayComposerLinesLocked(width)
	r.mu.Unlock()

	navRows := 0
	for i, row := range rows {
		if refs[i].line != 0 {
			continue
		}
		navRows++
		if got := runewidth.StringWidth(stripAnsi(row)); got > width {
			t.Fatalf("tab row %d is %d cells wide, wider than the overlay's %d: %q", i, got, width, stripAnsi(row))
		}
	}
	if navRows < 2 {
		t.Fatalf("a header wider than the terminal must wrap the tab row, got %d row(s)", navRows)
	}
}

// TestSelectorInputClickInsertsAtTheClickedPosition drives the modal text input
// end to end: click into the middle of the value, type, and the character lands
// where the click was.
func TestSelectorInputClickInsertsAtTheClickedPosition(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })

	sel := newRawSelector(pr, r)
	type result struct {
		value string
		ok    bool
	}
	done := make(chan result, 1)
	go func() {
		value, ok, err := sel.Input("Name", "hello")
		if err != nil {
			t.Errorf("Input: %v", err)
		}
		done <- result{value, ok}
	}()

	// The panel is bottom-pinned in its fixed height: the rule, the
	// question, the blank row, then the field's bar, whose text's row the
	// click must land on.
	row := 24 - slashPanelHeight(24) + 4
	col := (&panelField{}).textCol() + 2 // between "he" and "llo"
	writeMouseClick(t, pw, col, row)
	time.Sleep(50 * time.Millisecond)
	pw.Write([]byte("X\r"))

	select {
	case got := <-done:
		if !got.ok || got.value != "heXllo" {
			t.Fatalf("typing after a click should insert at the click, got %q (ok=%v)", got.value, got.ok)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Input did not return")
	}
}

// TestSelectorFilterClickInsertsAtTheClickedPosition covers the picker filter,
// which is an editable field like any other: the caret goes where it is
// clicked and typing inserts there.
func TestSelectorFilterClickInsertsAtTheClickedPosition(t *testing.T) {
	st := &selectState{
		options:  []string{"alpha", "beta"},
		filtered: make([]int, 0, 2),
		label:    "pick",
	}
	st.filter = filterField{text: "abc", cursor: 3}
	st.applyFilter()

	sel := &rawSelector{}
	filterCol := st.filter.panelField().textCol()
	if !sel.placeFieldCaret(st.panel(), &st.filter, st.panel().fieldRow(sel.panelWidth(), sel.panelRows()), filterCol+1) {
		t.Fatal("a click on the filter row did not reach the filter")
	}
	st.filter.insert("X")
	if st.filter.text != "aXbc" {
		t.Fatalf("typing after a click should insert at the click, got %q", st.filter.text)
	}
	if got := st.filter.panelField().caretCol(); got != filterCol+2 {
		t.Fatalf("the caret column must follow the insertion, got %d", got)
	}
}

// TestSelectorFilterCaretCellHoldsWhatIsUnderIt walks the exact path the
// software caret takes across a picker's filter row: panelField.row builds the
// row, panelField.caretCol says which display column the caret occupies, and
// cellAtDisplayCol hands the painter the one cell to repaint there. The row
// opens with its margin, the bar and a glyph, so a second width model anywhere
// in that chain shifts the lookup one column and the caret repaints the
// character in front of it: typing "a" painted "aa", and on an empty filter the
// placeholder's leading "T" was replaced by a blank.
func TestSelectorFilterCaretCellHoldsWhatIsUnderIt(t *testing.T) {
	const width = 40
	cell := func(f *filterField) string {
		field := f.panelField()
		_, glyph := cellAtDisplayCol([]string{field.row(width)}, 0, field.caretCol())
		return glyph
	}

	// Empty filter: the caret sits on the placeholder's first cell.
	if glyph := cell(&filterField{}); glyph != "T" {
		t.Errorf("caret cell on an empty filter = %q, want the placeholder's %q", glyph, "T")
	}

	// Typing: the caret trails the text, so its cell is blank — never a copy of
	// the character before it.
	for _, text := range []string{"a", "as", "ass", "中文"} {
		field := &filterField{text: text, cursor: len([]rune(text))}
		if glyph := cell(field); glyph != " " {
			t.Errorf("filter %q: caret cell = %q, want a blank cell", text, glyph)
		}
		// The row still claims for the text exactly the columns the caret
		// arithmetic assumes it does.
		runes := []rune(text)
		lastRune := string(runes[len(runes)-1])
		last := field.panelField().caretCol() - lipgloss.Width(lastRune)
		if _, glyph := cellAtDisplayCol([]string{field.panelField().row(width)}, 0, last); glyph != lastRune {
			t.Errorf("filter %q: cell before the caret = %q, want %q", text, glyph, lastRune)
		}
	}

	// Caret moved back into the text: the cell is the character it covers.
	if glyph := cell(&filterField{text: "abc", cursor: 1}); glyph != "b" {
		t.Fatalf("caret cell inside the filter = %q, want %q", glyph, "b")
	}
}

// TestOverlayRulesSpanTheFullContentWidth pins the rules that head the modal
// overlays to the width they are asked for. They are built from ─, another
// ambiguous glyph, and used to divide their dash count by whatever width
// go-runewidth attributed to it — which drew them at half width on the very
// locales that workaround was written for. The overlay rule stops one column
// short, like renderSharedBlockBorderLine, so it never reaches the terminal's
// autowrap threshold; the approval rule is measured at its requested width.
func TestOverlayRulesSpanTheFullContentWidth(t *testing.T) {
	for _, width := range []int{1, 20, 118} {
		want := width - 1
		if width < 2 {
			want = 1
		}
		if got := lipgloss.Width(overlaySeparatorLine(width)); got != want {
			t.Errorf("overlaySeparatorLine(%d) spans %d columns, want %d", width, got, want)
		}
		if got := lipgloss.Width(approvalSeparatorLine(width)); got != width {
			t.Errorf("approvalSeparatorLine(%d) spans %d columns", width, got)
		}
	}
}

func TestApprovalFeedbackLayoutTracksHardAndSoftWraps(t *testing.T) {
	text := "abcd中文ef\n\nlast\n"
	layout := layoutApprovalFeedback(text, len([]rune(text)), 12)
	wantLines := []string{
		"> abcd中文",
		"  ef",
		"  ",
		"  last",
		"  ",
	}
	if fmt.Sprint(layout.lines) != fmt.Sprint(wantLines) {
		t.Fatalf("feedback lines = %#v, want %#v", layout.lines, wantLines)
	}
	if layout.cursorRow != 4 || layout.cursorCol != 2 {
		t.Fatalf("trailing-newline cursor = (%d,%d), want (4,2)", layout.cursorRow, layout.cursorCol)
	}

	cursor := len([]rune("abcd中文"))
	layout = layoutApprovalFeedback(text, cursor, 12)
	if layout.cursorRow != 1 || layout.cursorCol != 2 {
		t.Fatalf("soft-wrap boundary cursor = (%d,%d), want (1,2)", layout.cursorRow, layout.cursorCol)
	}
}

func TestApprovalFeedbackBuildUsesLayoutCursor(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("abcd中文ef\nnext")
	o.feedbackCursor = len([]rune("abcd中文"))

	lines, cursorLine := o.buildApprovalContent(12)
	if cursorLine != o.feedbackFirstRow+1 {
		t.Fatalf("cursor line = %d, want second feedback row at %d", cursorLine, o.feedbackFirstRow+1)
	}
	if o.feedbackLayout.cursorCol != 2 {
		t.Fatalf("cursor column = %d, want 2", o.feedbackLayout.cursorCol)
	}
	if got := lines[o.feedbackFirstRow : o.feedbackFirstRow+len(o.feedbackLayout.lines)]; fmt.Sprint(got) != fmt.Sprint(o.feedbackLayout.lines) {
		t.Fatalf("rendered feedback rows = %#v, want %#v", got, o.feedbackLayout.lines)
	}
}

// At the width most terminals open at, the feedback editor's own rows — its
// title, the field and its footer — each stay one row wide. A title long enough
// to wrap arrives above the field as a broken half-sentence, and the key hints
// it would be carrying are already spelled out in the footer.
func TestApprovalFeedbackRowsFitTheViewportWidth(t *testing.T) {
	const width = 80
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune(strings.Repeat("feedback ", 40) + "中文内容")
	o.feedbackCursor = len(o.feedbackBuf)

	lines, _ := o.buildApprovalContent(width)
	max := width - viewportRightPadding
	for i, line := range lines {
		if got := displayLineWidth(line); got > max {
			t.Fatalf("row %d is %d columns wide, over the %d the viewport paints: %q", i, got, max, stripANSI(line))
		}
	}
	title := stripANSI(lines[o.feedbackFirstRow-1])
	if !strings.HasPrefix(title, "Feedback for Forebrain Harness") || !strings.HasSuffix(title, ":") {
		t.Fatalf("the row above the field is not the whole title, so the title wrapped: %q", title)
	}
	footer := stripANSI(lines[len(lines)-1])
	if !strings.Contains(footer, "newline") || !strings.Contains(footer, "enter to submit") {
		t.Fatalf("the footer must carry the newline and submit hints on one row, got %q", footer)
	}
}

// feedbackLayout addresses feedbackBuf by rune range, so dropping the field
// must drop the layout with it: a layout left behind describes a buffer that is
// no longer there.
func TestApprovalFeedbackLayoutIsClearedWithTheBuffer(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("some feedback\nover two rows")
	o.feedbackCursor = len(o.feedbackBuf)
	o.buildApprovalContent(40)
	if len(o.feedbackLayout.rows) < 2 {
		t.Fatalf("expected the field to occupy several rows, got %d", len(o.feedbackLayout.rows))
	}

	o.handleFeedbackKey(parsedKey{kind: rawKeyEscape})
	if o.feedbackBuf != nil || o.feedbackLayout.rows != nil || o.feedbackLayout.lines != nil {
		t.Fatalf("cancelling feedback left buf=%q layout=%#v", string(o.feedbackBuf), o.feedbackLayout)
	}
	if o.feedbackCursor != 0 || o.feedbackFirstRow != 0 {
		t.Fatalf("cancelling feedback left cursor=%d firstRow=%d", o.feedbackCursor, o.feedbackFirstRow)
	}
}

func TestApprovalFeedbackVerticalNavigationUsesVisualRows(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("abcdefghi\nxy")
	o.feedbackCursor = 4

	o.buildApprovalContent(10)
	o.handleFeedbackKey(parsedKey{kind: rawKeyDown})
	if o.feedbackCursor != 9 {
		t.Fatalf("Down to short soft-wrapped row cursor = %d, want 9", o.feedbackCursor)
	}

	o.buildApprovalContent(10)
	o.handleFeedbackKey(parsedKey{kind: rawKeyDown})
	if o.feedbackCursor != 12 {
		t.Fatalf("Down across hard newline cursor = %d, want 12", o.feedbackCursor)
	}

	o.buildApprovalContent(10)
	o.handleFeedbackKey(parsedKey{kind: rawKeyUp})
	if o.feedbackCursor != 8 {
		t.Fatalf("Up from hard line cursor = %d, want 8", o.feedbackCursor)
	}
}

// Home and End work on the hard line the caret is on, not on the visual row:
// a soft-wrapped row that broke mid-word shares its last position with the next
// row's first, so a visual-row End would render the caret a row below the key
// that was pressed.
func TestApprovalFeedbackHomeEndMoveToTheHardLineEdges(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("abcdefghi\nxy\n")
	wrapped := len([]rune("abcdefghi"))

	// A caret inside the second visual row of the first hard line.
	o.feedbackCursor = 7
	o.buildApprovalContent(10)
	if len(o.feedbackLayout.rows) != 4 {
		t.Fatalf("expected the fixture to lay out as four rows, got %d", len(o.feedbackLayout.rows))
	}
	o.handleFeedbackKey(parsedKey{kind: rawKeyHome})
	if o.feedbackCursor != 0 {
		t.Fatalf("Home from a wrapped row = %d, want the hard line start 0", o.feedbackCursor)
	}
	o.buildApprovalContent(10)
	if o.feedbackLayout.cursorRow != 0 || o.feedbackLayout.cursorCol != 2 {
		t.Fatalf("Home left the caret at (%d,%d), want the first row at column 2", o.feedbackLayout.cursorRow, o.feedbackLayout.cursorCol)
	}

	o.handleFeedbackKey(parsedKey{kind: rawKeyEnd})
	if o.feedbackCursor != wrapped {
		t.Fatalf("End from the first row = %d, want the hard line end %d", o.feedbackCursor, wrapped)
	}
	o.buildApprovalContent(10)
	if o.feedbackLayout.cursorRow != 1 || o.feedbackLayout.cursorCol != 5 {
		t.Fatalf("End left the caret at (%d,%d), want the row that ends the hard line at column 5", o.feedbackLayout.cursorRow, o.feedbackLayout.cursorCol)
	}

	// The empty row a trailing newline leaves is its own hard line, so both keys
	// stay put on it.
	o.feedbackCursor = len(o.feedbackBuf)
	o.buildApprovalContent(10)
	for _, key := range []rawKey{rawKeyHome, rawKeyEnd} {
		o.handleFeedbackKey(parsedKey{kind: key})
		if o.feedbackCursor != len(o.feedbackBuf) {
			t.Fatalf("key %v on the trailing empty line moved the caret to %d", key, o.feedbackCursor)
		}
	}
}

// Esc steps back to the option list while editing feedback, so Ctrl+C is the
// key that abandons the approval, the same as on every other modal row.
func TestApprovalFeedbackCtrlCCancelsTheApproval(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("half-written feedback")
	o.feedbackCursor = len(o.feedbackBuf)

	decision, done := o.handleFeedbackKey(parsedKey{kind: rawKeyCtrlC})
	if !done || !decision.Cancelled {
		t.Fatalf("Ctrl+C while editing feedback = (%#v, done=%v), want a cancelled approval", decision, done)
	}
	if decision.Denied || decision.Approved {
		t.Fatalf("Ctrl+C must not decide the approval: %#v", decision)
	}
}

// The page keys scroll the plan or diff the feedback is about. The paint keeps a
// visible caret on screen by scrolling back to it, so a render that follows a
// scroll must report the caret hidden or the scroll is undone on the spot.
func TestApprovalFeedbackPageKeysScrollTheOverlay(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	o := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), editApprovalRequest(t, 57), nil)
	o.resetFocusForOpen()
	o.feedback = feedbackPlanDeny
	o.feedbackBuf = []rune("why this plan is wrong")
	o.feedbackCursor = len(o.feedbackBuf)
	o.renderViewport()

	r.mu.Lock()
	pinned := r.overlayScrollOffset
	r.mu.Unlock()
	if pinned == 0 {
		t.Fatalf("the fixture must be tall enough to scroll")
	}

	if _, done := o.handleFeedbackKey(parsedKey{kind: rawKeyPageUp}); done {
		t.Fatal("PageUp ended the overlay")
	}
	o.renderViewport()
	r.mu.Lock()
	scrolled := r.overlayScrollOffset
	cursorRow := r.overlayComposer.cursorRow
	r.mu.Unlock()
	if scrolled >= pinned {
		t.Fatalf("PageUp left the overlay at offset %d, want it above the pinned %d", scrolled, pinned)
	}
	if cursorRow >= 0 {
		t.Fatalf("a render that follows a scroll must hide the caret, got row %d", cursorRow)
	}

	// Typing re-anchors the overlay on the caret and brings it back.
	if _, done := o.handleFeedbackKey(parsedKey{kind: rawKeyRune, r: '!'}); done {
		t.Fatal("typing ended the overlay")
	}
	o.renderViewport()
	r.mu.Lock()
	cursorRow = r.overlayComposer.cursorRow
	r.mu.Unlock()
	if cursorRow < 0 {
		t.Fatal("typing after a scroll must show the caret again")
	}
}

func TestApprovalFeedbackClickPlacesCaret(t *testing.T) {
	o := &approvalOverlay{feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("abcdefgh中文")
	o.feedbackCursor = len(o.feedbackBuf)
	o.feedbackFirstRow = 7
	o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, 10)
	if len(o.feedbackLayout.lines) != 2 {
		t.Fatalf("expected two feedback rows, got %d", len(o.feedbackLayout.lines))
	}

	o.placeFeedbackCaret(o.feedbackFirstRow, 5)
	if o.feedbackCursor != 3 {
		t.Fatalf("click on the first feedback row should place the caret at 3, got %d", o.feedbackCursor)
	}

	o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, 10)
	o.placeFeedbackCaret(o.feedbackFirstRow+1, 5)
	if o.feedbackCursor != 8 {
		t.Fatalf("click inside the wide rune on the continuation row should place the caret at 8, got %d", o.feedbackCursor)
	}

	o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, 10)
	o.placeFeedbackCaret(o.feedbackFirstRow+1, 4)
	if o.feedbackCursor != 8 {
		t.Fatalf("both cells of one wide rune must resolve to the same caret, got %d", o.feedbackCursor)
	}

	o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, 10)
	o.placeFeedbackCaret(o.feedbackFirstRow+1, 7)
	if o.feedbackCursor != 9 {
		t.Fatalf("a click on the cell after the wide rune should place the caret at 9, got %d", o.feedbackCursor)
	}

	o.feedbackLayout = layoutApprovalFeedback(string(o.feedbackBuf), o.feedbackCursor, 10)
	o.placeFeedbackCaret(o.feedbackFirstRow+1, 9)
	if o.feedbackCursor != 10 {
		t.Fatalf("a click past the last cell must place the caret at the row end 10, got %d", o.feedbackCursor)
	}
}

func TestRawSelectorFeedbackNewlineModeIsIsolated(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		multiline bool
		want      rawKey
	}{
		{name: "normal CR submits", input: "\r", want: rawKeyEnter},
		{name: "normal LF submits", input: "\n", want: rawKeyEnter},
		{name: "normal Alt CR escapes", input: "\x1b\r", want: rawKeyEscape},
		{name: "normal Alt LF escapes", input: "\x1b\n", want: rawKeyEscape},
		{name: "feedback CR submits", input: "\r", multiline: true, want: rawKeyEnter},
		{name: "feedback LF inserts newline", input: "\n", multiline: true, want: rawKeyNewline},
		{name: "feedback Alt CR inserts newline", input: "\x1b\r", multiline: true, want: rawKeyNewline},
		{name: "feedback Alt LF inserts newline", input: "\x1b\n", multiline: true, want: rawKeyNewline},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The bytes after a bare Esc that are not part of a sequence are
			// handed back to the queue: drain them so they do not become the
			// first key of the next case.
			t.Cleanup(func() { takePendingTerminalInput() })
			takePendingTerminalInput()

			readEnd, writeEnd, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			t.Cleanup(func() {
				readEnd.Close()
				writeEnd.Close()
			})
			if _, err := writeEnd.Write([]byte(tt.input)); err != nil {
				t.Fatalf("write input: %v", err)
			}
			if err := writeEnd.Close(); err != nil {
				t.Fatalf("close input: %v", err)
			}

			rs := newRawSelector(readEnd, nil)
			key, err := rs.readKeyWithMode(tt.multiline)
			if err != nil {
				t.Fatalf("readKeyWithMode: %v", err)
			}
			if key.kind != tt.want {
				t.Fatalf("key kind = %v, want %v", key.kind, tt.want)
			}
		})
	}
}

// Esc followed by a byte that is not part of a sequence: that byte was read one
// chunk early, and it is the user's next key. Dropping it lost the first
// character typed right after leaving a panel.
func TestRawSelectorHandsBackTheByteAfterABareEscape(t *testing.T) {
	t.Cleanup(func() { takePendingTerminalInput() })
	takePendingTerminalInput()

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})
	if _, err := writeEnd.Write([]byte("\x1bx")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	if err := writeEnd.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}

	sel := newRawSelector(readEnd, nil)
	key, err := sel.readKey()
	if err != nil {
		t.Fatalf("first readKey: %v", err)
	}
	if key.kind != rawKeyEscape {
		t.Fatalf("first key kind = %v, want %v", key.kind, rawKeyEscape)
	}
	key, err = sel.readKey()
	if err != nil {
		t.Fatalf("second readKey dropped the byte after Esc: %v", err)
	}
	if key.kind != rawKeyRune || key.r != 'x' {
		t.Fatalf("second key = %v %q, want rune 'x'", key.kind, key.r)
	}
}

func questionOverlayForInputTest(t *testing.T, rs *rawSelector) *questionOverlay {
	t.Helper()
	form := state.AskForm{Kind: "user_interaction", SessionID: "s1", Questions: []state.AskQuestion{{
		ID: "q1", Prompt: "Pick one",
		Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}},
	}}}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	overlay, err := newQuestionOverlay(context.Background(), io.Discard, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	return overlay
}

// A window switch makes the terminal send CSI I / CSI O. When the background
// reader takes those bytes during a modal's input handoff, handChunkToModal
// queues them in pendingTerminalInput — not on the fd. readKey must read the
// whole sequence from that queue, never report the queued ESC as a bare Esc
// that cancels an open question.
func TestQuestionOverlayIsNotCancelledByAHandedOverFocusReport(t *testing.T) {
	for _, seq := range []string{"\x1b[I", "\x1b[O"} {
		t.Run(fmt.Sprintf("%q", seq), func(t *testing.T) {
			t.Cleanup(func() { takePendingTerminalInput() })
			takePendingTerminalInput()

			readEnd, writeEnd, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			defer readEnd.Close()
			defer writeEnd.Close()

			keepTerminalInputForInputPipeline([]byte(seq))

			rs := newRawSelector(readEnd, nil)
			overlay := questionOverlayForInputTest(t, rs)
			key, err := rs.readKey()
			if err != nil {
				t.Fatalf("readKey: %v", err)
			}
			decision, done := overlay.handleKey(key)
			if done || decision.Cancelled {
				t.Fatalf("focus report %q cancelled the question: key=%v decision=%+v", seq, key, decision)
			}
		})
	}
}

// Esc pressed to leave a subagent view just as its question overlay opens is
// read by the background reader and handed to the modal queue before the
// modal's first read. discardPreOpenInput promises to drop pre-open input; it
// must drop that queue as well as the fd, or the pre-open Esc cancels the new
// question instead of being ignored.
func TestDiscardPreOpenInputDropsKeysQueuedForModalHandoff(t *testing.T) {
	t.Cleanup(func() { takePendingTerminalInput() })
	takePendingTerminalInput()

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer readEnd.Close()
	defer writeEnd.Close()

	renderer := NewRenderer(io.Discard, io.Discard)
	renderer.viewportMode = true
	rs := newRawSelector(readEnd, renderer)

	// Pre-open Esc handed over by the reader during input handoff.
	keepTerminalInputForInputPipeline([]byte{0x1b})
	rs.discardPreOpenInput()

	// A real key typed after the modal took the screen.
	if _, err := writeEnd.Write([]byte("x")); err != nil {
		t.Fatalf("write post-open key: %v", err)
	}

	overlay := questionOverlayForInputTest(t, rs)
	key, err := rs.readKey()
	if err != nil {
		t.Fatalf("readKey: %v", err)
	}
	decision, done := overlay.handleKey(key)
	if key.kind != rawKeyRune || key.r != 'x' || done {
		t.Fatalf("post-open key was swallowed by pre-open queue bytes: key=%v %+v decision=%+v", key, key, decision)
	}
}

// An escape sequence can arrive part in the modal's queue and part still on the
// fd, or with its tail queued a moment after its ESC. readKey must assemble the
// whole sequence from the one ordered stream, not declare a bare Esc.
func TestQuestionOverlayReadsEscapeSequenceSplitAcrossQueueAndFD(t *testing.T) {
	t.Run("esc in queue tail on fd", func(t *testing.T) {
		t.Cleanup(func() { takePendingTerminalInput() })
		takePendingTerminalInput()

		readEnd, writeEnd, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer readEnd.Close()
		defer writeEnd.Close()

		if _, err := writeEnd.Write([]byte("[A")); err != nil {
			t.Fatalf("write tail: %v", err)
		}
		keepTerminalInputForInputPipeline([]byte{0x1b})

		rs := newRawSelector(readEnd, nil)
		overlay := questionOverlayForInputTest(t, rs)
		key, err := rs.readKey()
		if err != nil {
			t.Fatalf("readKey: %v", err)
		}
		decision, done := overlay.handleKey(key)
		if key.kind != rawKeyUp || done {
			t.Fatalf("split arrow key = %v, want rawKeyUp (decision=%+v)", key, decision)
		}
	})

	t.Run("tail queued during wait", func(t *testing.T) {
		t.Cleanup(func() { takePendingTerminalInput() })
		takePendingTerminalInput()

		readEnd, writeEnd, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		defer readEnd.Close()
		defer writeEnd.Close()

		keepTerminalInputForInputPipeline([]byte{0x1b})
		go func() {
			time.Sleep(15 * time.Millisecond)
			keepTerminalInputForInputPipeline([]byte("[B"))
		}()

		rs := newRawSelector(readEnd, nil)
		overlay := questionOverlayForInputTest(t, rs)
		key, err := rs.readKey()
		if err != nil {
			t.Fatalf("readKey: %v", err)
		}
		decision, done := overlay.handleKey(key)
		if key.kind != rawKeyDown || done {
			t.Fatalf("late-queued arrow key = %v, want rawKeyDown (decision=%+v)", key, decision)
		}
	})
}

// Reading one byte past a bare Esc must put it back ahead of everything else
// the modal has not read yet, never behind later queued bytes.
func TestRawSelectorPushbackKeepsQueuedOrder(t *testing.T) {
	t.Cleanup(func() { takePendingTerminalInput() })
	takePendingTerminalInput()

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer readEnd.Close()
	defer writeEnd.Close()

	keepTerminalInputForInputPipeline([]byte{0x1b, 'x', 'y'})

	sel := newRawSelector(readEnd, nil)
	key, err := sel.readKey()
	if err != nil || key.kind != rawKeyEscape {
		t.Fatalf("first key = %v, err=%v, want bare Esc", key, err)
	}
	for _, want := range []rune{'x', 'y'} {
		key, err = sel.readKey()
		if err != nil {
			t.Fatalf("readKey after Esc: %v", err)
		}
		if key.kind != rawKeyRune || key.r != want {
			t.Fatalf("key after Esc = %v, want rune %q", key, want)
		}
	}
}

func TestApprovalOverlay_PlanDenyMultilineInput(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		ToolInputJSON:      `{}`,
		PermissionToolName: "exit_plan_mode",
	})
	f := newFakeRawSelector(t)
	out := newApprovalPaintWriter()
	overlay := newApprovalOverlay(context.Background(), out, f.rs, req, nil)
	done := make(chan struct{})
	var decision turn.ToolApprovalDecision
	var runErr error
	go func() {
		decision, runErr = overlay.Run()
		close(done)
	}()

	out.waitForPaint(t)
	f.write([]byte{'3', '\r'})
	f.write([]byte("\x1b[200~first\r\nsecond\x1b[201~"))

	select {
	case <-done:
		t.Fatalf("overlay submitted during paste: decision=%#v err=%v", decision, runErr)
	case <-time.After(100 * time.Millisecond):
	}

	f.write([]byte{'\n'})
	f.write([]byte("third\r"))
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overlay did not submit after explicit Enter")
	}
	if runErr != nil {
		t.Fatalf("overlay run failed: %v", runErr)
	}
	if !decision.Denied || decision.DenyReason != "first\nsecond\nthird" {
		t.Fatalf("unexpected denial decision: %#v", decision)
	}
}

// Every editable field in a modal takes Home and End to the ends of its text.
// The Other answer is one line, so both are absolute.
func TestQuestionOtherHomeEndMoveToTheTextEdges(t *testing.T) {
	o := &questionOverlay{editingOther: true, otherRow: 3, out: io.Discard}
	o.otherBuf = []rune("hello world")
	o.otherCursor = 4

	o.handleOtherEditKey(parsedKey{kind: rawKeyHome})
	if o.otherCursor != 0 {
		t.Fatalf("Home = %d, want 0", o.otherCursor)
	}
	o.handleOtherEditKey(parsedKey{kind: rawKeyEnd})
	if o.otherCursor != len(o.otherBuf) {
		t.Fatalf("End = %d, want %d", o.otherCursor, len(o.otherBuf))
	}
}

// TestQuestionOtherClickPlacesCaret covers the Other field. Its caret covers
// the rune it stands on and takes no column of its own, so a click resolves
// straight to the rune whose cell it lands in.
func TestQuestionOtherClickPlacesCaret(t *testing.T) {
	o := &questionOverlay{editingOther: true, otherRow: 3, otherPrefixWidth: 10, out: io.Discard}
	o.otherBuf = []rune("hello world")
	o.otherCursor = 2

	o.placeOtherCaret(3, 10+1)
	if o.otherCursor != 1 {
		t.Fatalf("click on the first cell of \"e\" should place the caret at 1, got %d", o.otherCursor)
	}

	o.otherCursor = 2
	// "he" then "llo world": column 10+2 is the "l" the caret covers, 10+3 is
	// the "l" right after it.
	o.placeOtherCaret(3, 10+3)
	if o.otherCursor != 3 {
		t.Fatalf("click on the cell after the caret rune should place the caret at 3, got %d", o.otherCursor)
	}
	o.placeOtherCaret(3, 10+5)
	if o.otherCursor != 5 {
		t.Fatalf("click three cells past the caret rune should place the caret at 5, got %d", o.otherCursor)
	}
	o.placeOtherCaret(4, 12)
	if o.otherCursor != 5 {
		t.Fatalf("a click on another row must not move the Other caret, got %d", o.otherCursor)
	}
}

// The Other field's caret is the composer's software caret: the painter
// re-emits the rune standing at the caret in reverse video — so moving the
// caret with ←/→ highlights the character under it rather than inserting a
// block between two characters — and the 500ms blink toggles that one cell,
// leaving the rest of the row alone. Past the end of the text there is no rune
// to cover and the caret is one reverse cell.
func TestOtherCaretInvertsTheRuneUnderIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		keys   []parsedKey
		glyph  string
		wantIn string
	}{
		{
			name:   "on a rune",
			keys:   []parsedKey{{kind: rawKeyLeft}},
			glyph:  "发",
			wantIn: "\x1b[7m发\x1b[0m",
		},
		{
			name:   "past the end of the text",
			keys:   nil,
			glyph:  " ",
			wantIn: "\x1b[7m \x1b[0m",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setForcedTermSize(80, 24)
			t.Cleanup(func() { setForcedTermSize(0, 0) })
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)

			o := openQuestionOverlay(r, twoQuestionForm())
			o.handleKey(parsedKey{kind: rawKeyDown})
			o.handleKey(parsedKey{kind: rawKeyDown})
			for _, rn := range "水发" {
				o.handleKey(parsedKey{kind: rawKeyRune, r: rn})
			}
			for _, k := range tc.keys {
				o.handleKey(k)
			}
			o.render()
			r.EnableSoftwareCursor()
			paint := blinkCaretOn(t, r, &out)
			if !strings.Contains(paint, tc.wantIn) {
				t.Fatalf("the Other caret must paint %q, as the composer's does:\n%q", tc.wantIn, paint)
			}
			// The row itself is the plain text: the caret adds no column to it.
			r.mu.Lock()
			rows := append([]string(nil), r.vpPainted...)
			r.mu.Unlock()
			found := false
			for _, row := range rows {
				if strings.Contains(stripANSI(row), "Other: 水发") && !strings.Contains(row, "\x1b[7m") {
					found = true
				}
			}
			if !found {
				t.Fatalf("the Other row must carry its text whole and unstyled:\n%s", paintedScreen(r))
			}
		})
	}
}

// writeMouseClick writes the SGR press/release pair a left-button click at the
// given 0-based cell produces.
func writeMouseClick(t *testing.T, w *os.File, col, row int) {
	t.Helper()
	if _, err := fmt.Fprintf(w, "\x1b[<0;%d;%dM\x1b[<0;%d;%dm", col+1, row+1, col+1, row+1); err != nil {
		t.Fatalf("write mouse click: %v", err)
	}
}

// approvalJustification answers "why is this approval on my screen?" for every
// reason the runtime can raise, not for one of them. Rendering only the
// protected-path reason made every later reason - a command the sandbox denied,
// for instance - show up as the pending action's id, which tells the user
// nothing they can act on.
func TestApprovalJustificationRendersAnyReason(t *testing.T) {
	tests := []struct {
		name string
		req  turn.ToolApprovalRequest
		want string
	}{
		{
			name: "protected path",
			req:  turn.ToolApprovalRequest{ToolInputJSON: `{"file_path":"/x","approval_reason":"protected_path","justification":"Writing /x changes the release skill."}`},
			want: "Writing /x changes the release skill.",
		},
		{
			name: "sandbox denial",
			req:  turn.ToolApprovalRequest{ToolInputJSON: `{"command":"python3 script.py","approval_reason":"sandbox_denied","justification":"The sandbox denied this command; it runs outside only if you allow it."}`},
			want: "The sandbox denied this command; it runs outside only if you allow it.",
		},
		{
			name: "no reason",
			req:  turn.ToolApprovalRequest{ToolInputJSON: `{"command":"ls","approval_reason":"unknown_shell_command"}`},
			want: "",
		},
		{
			name: "no payload",
			req:  turn.ToolApprovalRequest{ToolInputJSON: "{}"},
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := approvalJustification(tt.req); got != tt.want {
				t.Fatalf("approvalJustification = %q, want %q", got, tt.want)
			}
		})
	}
}

// The sentence has to reach the screen: an approval raised for a reason the
// overlay has never seen before still shows it.
func TestApprovalOverlayShowsAnUnfamiliarReason(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "write_file",
		ToolInputJSON: `{"file_path":"/src/main.go","resolved_file_path":"/src/main.go","content":"package main\n","force_tool_approval":true,"approval_reason":"sandbox_denied","justification":"The sandbox denied this command; it runs outside only if you allow it."}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "Reason: The sandbox denied this command") {
		t.Fatalf("the reason is missing from the overlay:\n%s", plain)
	}
}

// The Explain fold is where a fetch approval states what the fetch will and
// will not do. Two of those lines used to be unconditional promises — redirects
// never leave the host, private URLs always fail — and neither survives a
// server-side fetch or allow_private_ip, so they now follow the payload the
// gate wrote.
func TestWebFetchExplainStatesTheRoute(t *testing.T) {
	explain := func(payload string) string {
		t.Helper()
		overlay := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
			ToolName:      "web_fetch",
			ToolInputJSON: payload,
		}, nil)
		overlay.showExplain = true
		lines, _ := overlay.buildApprovalContent(100)
		return stripANSI(strings.Join(lines, "\n"))
	}

	direct := explain(`{"url":"https://example.org/page","rule_content":"domain:example.org"}`)
	if !strings.Contains(direct, "Redirects: only to the same host") {
		t.Fatalf("a direct fetch must state its redirect bound:\n%s", direct)
	}
	if strings.Contains(direct, "Fetched by:") {
		t.Fatalf("a direct fetch must not name a provider:\n%s", direct)
	}
	if !strings.Contains(direct, "Fails: authenticated and private URLs") {
		t.Fatalf("a direct fetch with private space closed says so:\n%s", direct)
	}

	routed := explain(`{"url":"https://example.org/page","routed_provider":"deepseek"}`)
	if strings.Contains(routed, "Redirects: only to the same host") {
		t.Fatalf("a server-side fetch cannot promise same-host redirects:\n%s", routed)
	}
	if !strings.Contains(routed, "Fetched by: deepseek") || !strings.Contains(routed, "not controlled locally") {
		t.Fatalf("a routed fetch must name the provider and its limits:\n%s", routed)
	}

	private := explain(`{"url":"http://127.0.0.1:3000/","allow_private_ip":true}`)
	if strings.Contains(private, "authenticated and private URLs") {
		t.Fatalf("allow_private_ip must not claim private URLs always fail:\n%s", private)
	}
	// The line wraps at 100 columns, so the fragment asserted stops short of
	// the setting's full path.
	if !strings.Contains(private, "private addresses are allowed by") {
		t.Fatalf("the opened private space must be attributed to its setting:\n%s", private)
	}
}

// A picker shows every option whole: a row too long for the terminal wraps
// under its own text instead of being cut, the panel keeps its height while
// the filter narrows, and the body scrolls just far enough to show the
// focused option on every line it takes.
func TestPickersShowEveryRowWhole(t *testing.T) {
	long := "Full access: runs anything, anywhere, without asking first"
	st := &selectState{
		options: []string{"Default: asks before leaving the project", "Read only", long, "Auto"},
		label:   "Permissions",
	}
	st.applyFilter()
	st.cursor = 2
	// The panel's fixed frame here is the head, the blank under it, the bar's
	// three rows, the blank under them, the scroll note and the two-row hint:
	// nine rows, and the body needs three more to show the wrapped option.
	const width, rows = 38, 12
	layout := st.panel().layout(width, rows, 0, true)
	plain := make([]string, len(layout.lines))
	for i, line := range layout.lines {
		plain[i] = stripAnsi(line)
		if w := runewidth.StringWidth(plain[i]); w > width {
			t.Fatalf("row %q is %d columns wide", plain[i], w)
		}
	}
	if len(plain) != rows {
		t.Fatalf("picker takes %d rows, want %d: %q", len(plain), rows, plain)
	}
	joined := strings.Join(plain, "\n")
	if strings.Contains(joined, "...") || strings.Contains(joined, "…") {
		t.Fatalf("a row was cut:\n%s", joined)
	}
	// At this width the focused option takes two rows: the > row and the one
	// hanging under it.
	var focused []string
	for i, line := range plain {
		if strings.HasPrefix(line, selectorCursorGlyph+" ") && i+1 < len(plain) {
			focused = []string{strings.TrimPrefix(line, selectorCursorGlyph+" "), strings.TrimSpace(plain[i+1])}
		}
	}
	if strings.Join(focused, " ") != long {
		t.Fatalf("focused option reads %q, want %q whole:\n%s", strings.Join(focused, " "), long, joined)
	}
	if !strings.Contains(joined, "↑ ") {
		t.Fatalf("the scroll note does not say rows are above:\n%s", joined)
	}

	st.filter = filterField{text: "auto", cursor: 4}
	st.applyFilter()
	if got := st.panel().layout(width, rows, layout.top, true).lines; len(got) != rows {
		t.Fatalf("the panel changed height as the filter narrowed: %q", got)
	}

	p := &richPickerState{items: []SelectItem{
		{Label: "gpt-5", Description: "the default model for everyday work", Category: "OpenAI"},
		{Label: "deepseek-chat", Description: long, Category: "DeepSeek"},
	}}
	p.rebuildSelectable()
	p.cursor = 1
	rich := stripAnsi(strings.Join(p.panel("Model").layout(40, 0, 0, false).lines, "\n"))
	if strings.Contains(rich, "...") || !strings.Contains(strings.Join(strings.Fields(rich), " "), "without asking first") {
		t.Fatalf("rich picker cut a row:\n%s", rich)
	}
	// A label too long for the terminal wraps whole above the filter row.
	long2 := slashPanel{field: &panelField{placeholder: "Type to filter"}}
	b := newPanelBuilder()
	pickerHead(b, "Migrate\nImport another agent's history, memories and skills")
	long2.head = b.head
	head := long2.layout(40, 0, 0, false)
	if headRows := long2.headRows(40); headRows < 2 || head.caretRow != headRows+2 ||
		!strings.Contains(stripAnsi(head.lines[head.caretRow]), "Type to filter") {
		t.Fatalf("long label head = %q", head.lines)
	}
}

// requirePlainLines lays nothing out itself: it strips a panel's rendered
// lines of their styling and pins them, row for row, to want.
func requirePlainLines(t *testing.T, lines []string, want []string) {
	t.Helper()
	plain := make([]string, len(lines))
	for i, line := range lines {
		plain[i] = stripANSI(line)
	}
	if !slices.Equal(plain, want) {
		t.Fatalf("picker rows:\ngot:  %q\nwant: %q", plain, want)
	}
}

// richPickerPanelLines builds the picker's panel and lays it out, returning
// its still-styled rows.
func richPickerPanelLines(t *testing.T, p *richPickerState, label string, width int) []string {
	t.Helper()
	return p.panel(label).layout(width, 0, 0, false).lines
}

// The rich picker lays each item in two columns: the label in a column as
// wide as the widest label, the description a fixed gap right of it, so every
// description starts — and wraps — in one column of its own.
func TestRichPickerLaysRowsInTwoColumns(t *testing.T) {
	p := &richPickerState{items: []SelectItem{
		{Label: "Default", Description: "Asks before edits and commands outside the workspace."},
		{Label: "Read only", Description: "Never writes."},
	}}
	p.rebuildSelectable()
	p.cursor = 0
	requirePlainLines(t, richPickerPanelLines(t, p, "Permissions\nWhat may run without asking", 80), withFilterBar(2, []string{
		"  Permissions",
		"  What may run without asking",
		"",
		"> Default    Asks before edits and commands outside the workspace.",
		"  Read only  Never writes.",
		"",
		"  ↑/↓ to navigate enter to confirm esc to cancel",
	}, filterBarPlain(80, panelFilterGlyph, "Type to filter")))
	for _, line := range richPickerPanelLines(t, p, "Permissions\nWhat may run without asking", 80) {
		if strings.Contains(stripANSI(line), " — ") {
			t.Fatalf("a row still joins name and description with a dash: %q", stripANSI(line))
		}
	}
}

// Groups share one name column: every category's descriptions start in the
// column the widest label across all of them set.
func TestRichPickerAlignsDescriptionsAcrossGroups(t *testing.T) {
	p := &richPickerState{items: []SelectItem{
		{Label: "gpt-5", Description: "the default model", Category: "OpenAI"},
		{Label: "deepseek-chat", Description: "fast and cheap", Category: "DeepSeek"},
	}}
	p.rebuildSelectable()
	requirePlainLines(t, richPickerPanelLines(t, p, "Model", 80), withFilterBar(1, []string{
		"  Model",
		"",
		"  OpenAI",
		"> gpt-5" + strings.Repeat(" ", 10) + "the default model",
		"",
		"  DeepSeek",
		"  deepseek-chat  fast and cheap",
		"",
		"  ↑/↓ to navigate enter to confirm esc to cancel",
	}, filterBarPlain(80, panelFilterGlyph, "Type to filter")))
}

// containsRun reports whether needle appears in haystack as one unbroken run.
func containsRun(haystack, needle []string) bool {
	if len(needle) == 0 {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if slices.Equal(haystack[i:i+len(needle)], needle) {
			return true
		}
	}
	return false
}

// A query-backed picker asks its search callback for every filter change and
// for later pages of that query, keeps an empty result open for more typing,
// and returns an index aligned with the rows search produced for the query.
func TestSelectRichSearchFiltersQueriesBackendAndPagesResults(t *testing.T) {
	all := make([]SelectItem, 0, 45)
	for i := 0; i < 45; i++ {
		label := fmt.Sprintf("topic %02d", i)
		if i == 27 {
			label = "zebra-only-topic"
		}
		all = append(all, SelectItem{Label: label})
	}
	var queries []string
	var served []SelectItem
	search := func(query string, offset int) ([]SelectItem, bool, error) {
		queries = append(queries, fmt.Sprintf("%s@%d", query, offset))
		var matches []SelectItem
		for _, item := range all {
			if strings.Contains(strings.ToLower(item.Label), strings.ToLower(query)) {
				matches = append(matches, item)
			}
		}
		if offset >= len(matches) {
			served = append(served[:0], matches[:0]...)
			return nil, false, nil
		}
		end := min(offset+10, len(matches))
		page := matches[offset:end]
		served = append(served[:0], matches[:end]...)
		return page, end < len(matches), nil
	}
	// Page size 10: after "topic" matches 44 rows, 20 ↓ steps walk past the
	// first 10 loaded rows and fetch page 2 of that query.
	keys := "topic" + keyDown + strings.Repeat(keyDown, 12) + keyEnter
	sel := pickerKeys(t, keys)
	initial := all[:10]
	idx, ok, err := sel.SelectRichSearch("pick", initial, true, 0, search)
	if err != nil || !ok || idx < 0 || idx >= len(served) || served[idx].Label != "topic 12" {
		t.Fatalf("SelectRichSearch paged result = (%d, %v, %v, served[%d]=%+v), want topic 12", idx, ok, err, idx, served)
	}
	if !slices.Contains(queries, "topic@10") {
		t.Fatalf("paging past the first 10 rows of query 'topic' did not query offset 10: %v", queries)
	}

	// A query with zero matches keeps the picker open; clearing it via
	// backspace fetches the unfiltered first page again and Enter works.
	served = nil
	sel2 := pickerKeys(t, "zzz\x7f\x7f\x7f"+keyEnter)
	idx2, ok2, err2 := sel2.SelectRichSearch("pick", initial, true, 0, search)
	if err2 != nil || !ok2 || idx2 != 0 || served[idx2].Label != "topic 00" {
		t.Fatalf("empty-then-cleared search = (%d, %v, %v), want topic 00", idx2, ok2, err2)
	}
}

// An item without a description (/resume labels its rows whole) keeps the
// rows it had before the two-column layout: exactly what a plain selectable
// row of the same label produces.
func TestRichPickerWithoutDescriptionsKeepsItsRows(t *testing.T) {
	p := &richPickerState{items: []SelectItem{
		{Label: "just now New conversation"},
		{Label: "2h ago   " + strings.Repeat("a long conversation title ", 4)},
	}}
	p.rebuildSelectable()
	for _, width := range []int{80, 30} {
		var want []string
		for ci, idx := range p.selectable {
			lead := panelIndent
			if ci == p.cursor {
				lead = panelCursor
			}
			for _, row := range (panelLine{lead: lead, text: p.items[idx].Label}).rows(width) {
				want = append(want, stripANSI(row))
			}
		}
		plain := make([]string, 0, len(want))
		for _, line := range richPickerPanelLines(t, p, "Resume", width) {
			plain = append(plain, stripANSI(line))
		}
		if !containsRun(plain, want) {
			t.Fatalf("width %d: description-less rows changed:\ngot:  %q\nwant: %q", width, plain, want)
		}
	}
}

// The column holds still while the filter narrows: its width follows every
// item the picker holds, not only the ones matching right now.
func TestRichPickerColumnHoldsStillWhileFiltering(t *testing.T) {
	p := &richPickerState{items: []SelectItem{
		{Label: "Default", Description: "Asks before edits and commands outside the workspace."},
		{Label: "Read only", Description: "Never writes."},
	}}
	p.filter = filterField{text: "read", cursor: 4}
	p.rebuildSelectable()
	for _, line := range richPickerPanelLines(t, p, "Permissions", 80) {
		if stripANSI(line) == "> Read only  Never writes." {
			return
		}
	}
	t.Fatalf("the filtered row lost the column shared with every item:\n%q", richPickerPanelLines(t, p, "Permissions", 80))
}

// Whatever the width, every row fits it whole: nothing is cut, nothing is
// ellipsized, the description wraps inside its column.
func TestRichPickerRowsFitAtEveryWidth(t *testing.T) {
	pickers := []*richPickerState{
		{items: []SelectItem{
			{Label: "Default", Description: "Asks before edits and commands outside the workspace."},
			{Label: "Read only", Description: "Never writes."},
		}},
		{items: []SelectItem{
			{Label: "gpt-5", Description: "the default model", Category: "OpenAI"},
			{Label: "deepseek-chat", Description: "fast and cheap", Category: "DeepSeek"},
		}},
	}
	for _, p := range pickers {
		p.rebuildSelectable()
		for _, width := range []int{120, 80, 50, 30} {
			lines := richPickerPanelLines(t, p, "Model", width)
			assertRowsFit(t, lines, width)
			for _, line := range lines {
				if plain := stripANSI(line); strings.Contains(plain, "…") || strings.Contains(plain, "...") {
					t.Fatalf("width %d cut a row: %q", width, plain)
				}
			}
		}
	}
}

const (
	keyUp    = "\x1b[A"
	keyDown  = "\x1b[B"
	keyEnter = "\r"
)

// pickerKeys is a selector reading the keys as if typed, the way the other
// picker tests drive one through a pipe.
func pickerKeys(t *testing.T, keys string) *rawSelector {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	if _, err := w.WriteString(keys); err != nil {
		t.Fatal(err)
	}
	return newRawSelector(r, nil)
}

// filterBarPlain is how a panel's field shows, as plain text, laid out at
// width: the bar's padded row, the row holding the bar's margin and padding
// before the glyph, a gap after it and the rest of the row filled, then the
// bar's other padded row. Layout tests use it to spell out a whole panel
// without repeating the bar's whitespace.
func filterBarPlain(width int, glyph, text string) []string {
	pad := strings.Repeat(" ", width)
	row := "    " + glyph + "  " + text
	row += strings.Repeat(" ", max(0, width-displayLineWidth(row)))
	return []string{pad, row, pad}
}

// withFilterBar puts the blank row above the field and the filter bar's three
// rows into a panel's expected lines after the first head rows.
func withFilterBar(head int, lines []string, bar []string) []string {
	out := append([]string(nil), lines[:head]...)
	out = append(out, "")
	out = append(out, bar...)
	return append(out, lines[head:]...)
}

// manyOptions is enough options for a picker to show its filter: "alpha",
// "banana", "cherry", then filler rows that match none of the letters the tests
// type.
func manyOptions() []string {
	options := []string{"alpha", "banana", "cherry"}
	for i := len(options); i < pickerFilterMinRows+2; i++ {
		options = append(options, fmt.Sprintf("row-%d", i))
	}
	return options
}

func manyItems() []SelectItem {
	items := make([]SelectItem, 0, pickerFilterMinRows+2)
	for _, label := range manyOptions() {
		items = append(items, SelectItem{Label: label})
	}
	return items
}

// A picker keeps its keyboard either on the rows or in the filter: ↓ from the
// filter drops onto the first row, ↑ from the first row climbs back, and the
// rows stop at their ends.
func TestNavigatePickerMovesBetweenTheFilterAndTheRows(t *testing.T) {
	type at struct {
		inFilter bool
		cursor   int
	}
	for _, tc := range []struct {
		name         string
		from         at
		count, delta int
		noFilter     bool
		want         at
	}{
		{"down from the filter lands on the first row", at{true, 0}, 3, 1, false, at{false, 0}},
		{"down from the filter with no rows stays", at{true, 0}, 0, 1, false, at{true, 0}},
		{"up in the filter stays", at{true, 0}, 3, -1, false, at{true, 0}},
		{"up from the first row climbs to the filter", at{false, 0}, 3, -1, false, at{true, 0}},
		{"up from a lower row steps up", at{false, 2}, 3, -1, false, at{false, 1}},
		{"up with no rows climbs to the filter", at{false, 0}, 0, -1, false, at{true, 0}},
		{"down steps down", at{false, 0}, 3, 1, false, at{false, 1}},
		{"down on the last row stays", at{false, 2}, 3, 1, false, at{false, 2}},
		{"up from the first row without a filter stays", at{false, 0}, 3, -1, true, at{false, 0}},
		{"up without a filter steps up", at{false, 2}, 3, -1, true, at{false, 1}},
	} {
		got := tc.from
		navigatePicker(&got.inFilter, &got.cursor, tc.count, tc.delta, !tc.noFilter)
		if got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// A picker shows its filter only when it has rows enough to need one.
func TestPickerShowsAFilterOnlyForALongList(t *testing.T) {
	if pickerShowsFilter(pickerFilterMinRows-1) || !pickerShowsFilter(pickerFilterMinRows) {
		t.Fatalf("the filter must appear at %d rows, not at %d", pickerFilterMinRows, pickerFilterMinRows-1)
	}
	short := []SelectItem{{Label: "Read Only"}, {Label: "Default"}, {Label: "Full Access"}}
	for _, tc := range []struct {
		name  string
		panel slashPanel
		long  slashPanel
	}{
		{"select", (&selectState{options: []string{"a", "b", "c"}, noFilter: true}).panel(), (&selectState{options: manyOptions()}).panel()},
		{"rich", (&richPickerState{items: short, noFilter: true}).panel("pick"), (&richPickerState{items: manyItems()}).panel("pick")},
		{"tabbed", newTabbedPickerState(short, TabbedSelectOptions{}, false, "").panel("pick"), newTabbedPickerState(manyItems(), TabbedSelectOptions{}, false, "").panel("pick")},
	} {
		if tc.panel.field != nil {
			t.Errorf("%s: a short picker shows a filter", tc.name)
		}
		if tc.long.field == nil {
			t.Errorf("%s: a long picker shows no filter", tc.name)
		}
	}
}

// A picker shows the > on its focused row or the caret in its filter, never
// both: it opens with the keyboard on the rows, and with it in the filter the
// row loses its > — keeping the focus, so the body does not scroll.
func TestPickerShowsTheArrowOrTheCaretNeverBoth(t *testing.T) {
	items := manyItems()
	rich := &richPickerState{items: items}
	rich.rebuildSelectable()
	sel := &selectState{options: manyOptions(), label: "pick"}
	sel.applyFilter()
	tabbed := newTabbedPickerState(items, TabbedSelectOptions{}, false, "")

	for _, tc := range []struct {
		name   string
		panel  func(inFilter bool) slashPanel
		opened func() bool
	}{
		{"select", func(in bool) slashPanel { sel.inFilter = in; return sel.panel() }, func() bool { return sel.inFilter }},
		{"rich", func(in bool) slashPanel { rich.inFilter = in; return rich.panel("pick") }, func() bool { return rich.inFilter }},
		{"tabbed", func(in bool) slashPanel { tabbed.inFilter = in; return tabbed.panel("pick") }, func() bool { return tabbed.inFilter }},
	} {
		if tc.opened() {
			t.Errorf("%s: opens with the keyboard in the filter, want it on the rows", tc.name)
		}
		for _, inFilter := range []bool{false, true} {
			panel := tc.panel(inFilter)
			layout := panel.layout(60, 0, 0, false)
			arrows := 0
			for _, line := range layout.lines {
				arrows += strings.Count(stripANSI(line), selectorCursorGlyph)
			}
			wantArrows, wantCaret := 1, false
			if inFilter {
				wantArrows, wantCaret = 0, true
			}
			if arrows != wantArrows || (layout.caretRow >= 0) != wantCaret {
				t.Errorf("%s, keyboard in filter=%v: %d arrows, caret row %d; want %d arrows, caret=%v",
					tc.name, inFilter, arrows, layout.caretRow, wantArrows, wantCaret)
			}
			if !strings.Contains(stripANSI(strings.Join(layout.lines, "\n")), "Type to filter") {
				t.Errorf("%s, keyboard in filter=%v: the filter row is gone", tc.name, inFilter)
			}
			if panel.focusEnd <= panel.focusStart {
				t.Errorf("%s, keyboard in filter=%v: the cursor row lost its focus, so the body would not follow it", tc.name, inFilter)
			}
		}
	}
}

// The filter is a bar with one background, the same whether or not the keyboard
// is in it: its glyph is the filter mark, never the → or → a row could be mistaken
// for, and only the glyph and the text dim while the keyboard is on the list.
func TestFilterBarKeepsOneBackgroundWhileItsGlyphDims(t *testing.T) {
	focused := (&filterField{}).pickerField(true).row(40)
	blurred := (&filterField{}).pickerField(false).row(40)
	for name, row := range map[string]string{"focused": focused, "blurred": blurred} {
		plain := stripANSI(row)
		if !strings.Contains(plain, panelFilterGlyph) || strings.ContainsAny(plain, "›>") {
			t.Errorf("%s filter row = %q, want the magnifier and no arrow", name, plain)
		}
		if displayLineWidth(row) != 40 {
			t.Errorf("%s filter row is %d columns wide, want the 40 it was laid out at", name, displayLineWidth(row))
		}
		if strings.Count(row, "\x1b[48;5;") != 1 || !strings.Contains(row, panelFieldBg) {
			t.Errorf("%s filter row must paint one background, the panel's bar: %q", name, row)
		}
	}
	if focused == blurred {
		t.Errorf("the glyph and text must dim while the keyboard is on the list:\nfocused %q\nblurred %q", focused, blurred)
	}
}

// ↑ from the first row reaches the filter, ↓ comes back down onto the first
// row, and the cursor then walks the rows again.
func TestSelectKeyboardMovesBetweenTheFilterAndTheRows(t *testing.T) {
	// Opens on "cherry" (row 2): ↑ → banana, ↑ → alpha, ↑ → the filter, ↓ →
	// alpha, ↓ → banana.
	sel := pickerKeys(t, keyUp+keyUp+keyUp+keyDown+keyDown+keyEnter)
	got, ok, err := sel.Select("pick", manyOptions(), "cherry")
	if err != nil || !ok || got != "banana" {
		t.Fatalf("Select = %q, %v, %v; want banana", got, ok, err)
	}
}

// Typing while the keyboard is on the rows filters, as it did before the
// keyboard could leave the filter.
func TestSelectTypingOnTheRowsFiltersThem(t *testing.T) {
	sel := pickerKeys(t, "an"+keyEnter)
	got, ok, err := sel.Select("pick", manyOptions(), "cherry")
	if err != nil || !ok || got != "banana" {
		t.Fatalf("Select = %q, %v, %v; want banana", got, ok, err)
	}
}

// A short picker has no filter to type into: letters and edits do nothing, and
// ↑ stops at the first row instead of leaving the list.
func TestShortSelectIgnoresTypingAndKeepsTheKeyboardOnTheRows(t *testing.T) {
	// "x" matches nothing, yet the list is still whole; ↑ from "alpha" stays
	// on it, so Enter takes alpha.
	sel := pickerKeys(t, "xyz\x7f"+keyUp+keyUp+keyEnter)
	got, ok, err := sel.Select("pick", []string{"alpha", "banana", "cherry"}, "banana")
	if err != nil || !ok || got != "alpha" {
		t.Fatalf("Select = %q, %v, %v; want alpha", got, ok, err)
	}
}

// A /model row whose endpoint does not fit the description column keeps its api
// path and elides the base URL: the path is what tells two endpoints of one
// provider apart, so a narrow terminal must not cut it off (plan 267).
func TestModelPickerKeepsTheEndpointPathWhenTheColumnIsNarrow(t *testing.T) {
	const url = "https://ark.cn-beijing.volces.com/api/coding/v1/messages"
	const tail = "/v1/messages"
	elided := elideEndpoint(url, tail, 40)
	if len(elided) != 1 {
		t.Fatalf("rows = %#v, want one", elided)
	}
	if !strings.HasSuffix(elided[0], tail) {
		t.Fatalf("elided = %q, want the path kept", elided[0])
	}
	if !strings.Contains(elided[0], "…") {
		t.Fatalf("elided = %q, want the cut marked", elided[0])
	}
	if got := displayLineWidth(elided[0]); got > 40 {
		t.Fatalf("elided %q is %d cells, want it to fit 40", elided[0], got)
	}
	if !strings.HasPrefix(url, strings.TrimSuffix(elided[0], "…"+tail)) {
		t.Fatalf("elided = %q, want a prefix of the address", elided[0])
	}

	// An endpoint that fits is shown as it is.
	if got := elideEndpoint(url, tail, displayLineWidth(url)); !reflect.DeepEqual(got, []string{url}) {
		t.Fatalf("fit = %#v", got)
	}

	// A 「自定义协议」 row names no path, so its whole address takes the cut.
	if got := elideEndpoint("http://127.0.0.1:8731/v1", "", 20); !reflect.DeepEqual(got, []string{"http://127.0.0.1:873"}) {
		t.Fatalf("verbatim = %#v", got)
	}

	// The two-column row hands the description column its width, so the same
	// rule holds where the row is laid out.
	line := panelLine{col: "custom/qwen3-coder", colWidth: 20, text: url, elideTail: tail}
	rows := line.rows(60)
	if len(rows) != 1 {
		t.Fatalf("rows = %#v, want one line", rows)
	}
	if !strings.HasSuffix(strings.TrimRight(rows[0], " "), tail) {
		t.Fatalf("row = %q, want the path at its end", rows[0])
	}

	// A name too wide for its column stacks the row, and the description under
	// it keeps the path the same way.
	stacked := panelLine{col: "custom/a-very-long-model-name-that-cannot-fit", colWidth: 12, text: url, elideTail: tail}
	rows = stacked.rowsStacks(40, true)
	if len(rows) < 2 {
		t.Fatalf("stacked rows = %#v, want the name and the description", rows)
	}
	last := strings.TrimRight(rows[len(rows)-1], " ")
	if !strings.HasSuffix(last, tail) || !strings.Contains(last, "…") {
		t.Fatalf("stacked description = %q, want the path kept and the cut marked", last)
	}
}

func TestSelectRichKeyboardMovesBetweenTheFilterAndTheRows(t *testing.T) {
	// ↓ → row 1, ↑ → row 0, ↑ → the filter, ↓ → row 0, ↓ → row 1.
	sel := pickerKeys(t, keyDown+keyUp+keyUp+keyDown+keyDown+keyEnter)
	idx, ok, err := sel.SelectRich("pick", manyItems(), -1)
	if err != nil || !ok || idx != 1 {
		t.Fatalf("SelectRich = %d, %v, %v; want 1", idx, ok, err)
	}
}

// Ctrl+U in an editor fills the field with the setting's default and keeps
// the editor open: the default is echoed into the input, and Enter after it
// saves the default rather than the editor having already closed. A
// multiline editor echoes a multiline default the same way.
func TestEditorDefaultActionEchoesDefaultIntoField(t *testing.T) {
	actions := []FooterAction{{Label: configDefaultActionLabel, Key: configDefaultActionKey, Kind: FooterActionDefault}}
	res, err := pickerKeys(t, "5\x15\r").InputActions("", "12", ActionOptions{
		FooterActions: actions,
		DefaultValue:  "100",
	})
	if err != nil || !res.OK || res.Action != footerActionNone || res.Text != "100" {
		t.Fatalf("Ctrl+U then Enter = %+v, %v; want the default 100 filled and saved, not an action", res, err)
	}

	res, err = pickerKeys(t, "x\x15\n").InputActions("", "old", ActionOptions{
		Multiline:     true,
		FooterActions: actions,
		DefaultValue:  "one\ntwo",
	})
	if err != nil || !res.OK || res.Text != "one\ntwo" {
		t.Fatalf("multiline Ctrl+U then Ctrl+Enter = %+v, %v; want the default filled and saved", res, err)
	}
}

// A collection's footer actions fire while a filter is active (owner
// 2026-11-18, plan 326 D1): Ctrl+A adds and Ctrl+D removes, the keys the
// filter cannot take, so a narrowed list still grows and shrinks. The plain
// letters fire only where no filter box is shown, Enter still chooses the
// filtered row, and an action picker without actions is SelectRich exactly.
func TestConfigPanelFilterActiveCollectionStillAddsRemoves(t *testing.T) {
	actions := []FooterAction{
		{Label: "Add", Key: "^A", Kind: FooterActionAdd},
		{Label: "Remove", Key: "^D", Kind: FooterActionRemove},
	}
	// "al" narrows the list to alpha and puts the keyboard in the filter;
	// the ctrl-held keys still fire from there.
	sel := pickerKeys(t, "al\x01")
	res, err := sel.SelectRichActions("Rows", manyItems(), -1, ActionOptions{FooterActions: actions})
	if err != nil || !res.OK || res.Action != FooterActionAdd {
		t.Fatalf("Ctrl+A under an active filter = %+v, %v; want the add action", res, err)
	}
	sel = pickerKeys(t, "al\x04")
	res, err = sel.SelectRichActions("Rows", manyItems(), -1, ActionOptions{FooterActions: actions})
	if err != nil || !res.OK || res.Action != FooterActionRemove {
		t.Fatalf("Ctrl+D under an active filter = %+v, %v; want the remove action", res, err)
	}
	// Enter still confirms the row the filter left: alpha, the first row.
	sel = pickerKeys(t, "al"+keyEnter)
	res, err = sel.SelectRichActions("Rows", manyItems(), -1, ActionOptions{FooterActions: actions})
	if err != nil || !res.OK || res.Action != footerActionNone || res.Row != 0 {
		t.Fatalf("Enter under an active filter = %+v, %v; want row 0", res, err)
	}

	// A short list shows no filter box, so the plain letters fire instead.
	sel = pickerKeys(t, "a")
	res, err = sel.SelectRichActions("Rows", []SelectItem{{Label: "one"}, {Label: "two"}}, -1, ActionOptions{FooterActions: actions})
	if err != nil || !res.OK || res.Action != FooterActionAdd {
		t.Fatalf("a with no filter = %+v, %v; want the add action", res, err)
	}
	// An action that serves particular rows fires only on one of them, and
	// its letter is swallowed — not typed into a filter it would feed —
	// everywhere else.
	sel = pickerKeys(t, "d"+keyDown+"d")
	res, err = sel.SelectRichActions("Rows", []SelectItem{{Label: "one"}, {Label: "two"}}, -1, ActionOptions{
		FooterActions: []FooterAction{{Label: "Remove", Key: "d", Kind: FooterActionRemove, RowActive: func(i int) bool { return i == 1 }}}})
	if err != nil || !res.OK || res.Action != FooterActionRemove || res.Row != 1 {
		t.Fatalf("d on the row it serves = %+v, %v; want remove on row 1", res, err)
	}

	// Without actions the capability is SelectRich exactly: ↓ Enter picks
	// row 1.
	sel = pickerKeys(t, keyDown+keyEnter)
	res, err = sel.SelectRichActions("pick", manyItems(), -1, ActionOptions{})
	if err != nil || !res.OK || res.Action != footerActionNone || res.Row != 1 {
		t.Fatalf("no-action SelectRichActions = %+v, %v; want row 1 like SelectRich", res, err)
	}
}

// In a multi-select Space toggles the focused row while the keyboard is on the
// rows, and is a character of the filter while it is in the filter.
func TestMultiSelectSpaceFollowsTheKeyboard(t *testing.T) {
	// Space checks alpha, ↓ Space checks banana, ↑ ↑ climbs to the filter, where
	// Space is text and checks nothing.
	sel := pickerKeys(t, " "+keyDown+" "+keyUp+keyUp+" "+keyEnter)
	got, ok, err := sel.MultiSelect("pick", manyOptions(), nil)
	if err != nil || !ok || !reflect.DeepEqual(got, []string{"alpha", "banana"}) {
		t.Fatalf("MultiSelect = %q, %v, %v; want [alpha banana]", got, ok, err)
	}
}

// A short multi-select has no filter, so Space always toggles.
func TestShortMultiSelectSpaceAlwaysToggles(t *testing.T) {
	sel := pickerKeys(t, " "+keyUp+" "+keyEnter)
	got, ok, err := sel.MultiSelect("pick", []string{"a", "b", "c"}, nil)
	if err != nil || !ok || len(got) != 0 {
		t.Fatalf("MultiSelect = %q, %v, %v; want the toggle undone", got, ok, err)
	}
}

// The filter bar is three rows, with a blank row above it, in every panel, at
// every height, on every path: its height is a property of the widget, not of
// how many rows are left over.
func TestFilterBarIsThreeRowsWhateverThePanelHeight(t *testing.T) {
	st := &selectState{options: manyOptions(), label: "pick", inFilter: true}
	st.applyFilter()
	panel := st.panel()
	const width = 60
	// 0 lays the panel out for a terminal it is not pinned in a height of.
	for _, rows := range []int{11, 14, 19, 24, 36, 0} {
		first, last := panel.fieldBar(width, rows)
		if first < 0 || last-first != 2 {
			t.Fatalf("rows %d: bar spans %d-%d, want three rows", rows, first, last)
		}
		if headRows := panel.headRows(width); first != headRows+1 {
			t.Fatalf("rows %d: the bar starts on %d, want the row after the blank under the head's %d", rows, first, headRows)
		}
		layout := panel.layout(width, rows, 0, false)
		if layout.caretRow != first+1 {
			t.Fatalf("rows %d: caret on %d, want the bar's middle row %d", rows, layout.caretRow, first+1)
		}
		if rows > 0 && len(layout.lines) != rows {
			t.Fatalf("rows %d: laid out %d rows, the panel must fill the height it is given", rows, len(layout.lines))
		}
		// The bar is held off the head above it and the body below it.
		if layout.lines[first-1] != "" {
			t.Fatalf("rows %d: the row above the bar must be blank, got %q", rows, stripANSI(layout.lines[first-1]))
		}
		if last+1 < len(layout.lines) && layout.lines[last+1] != "" {
			t.Fatalf("rows %d: the row under the bar must stay blank, got %q", rows, stripANSI(layout.lines[last+1]))
		}
	}
}

// Two command panels opened in the same terminal show the same bar: the tab bar
// a picker adds to its head must not change the field's height.
func TestEveryPanelShowsTheSameFilterBar(t *testing.T) {
	const width, rows = 60, 19
	plain := &selectState{options: manyOptions(), label: "Model\nWhich model", inFilter: true}
	plain.applyFilter()
	tabbedItems := manyItems()
	for i := range tabbedItems {
		tabbedItems[i].Category = "All"
	}
	tabbedItems[len(tabbedItems)-1].Category = "More"
	tabbed := newTabbedPickerState(tabbedItems, TabbedSelectOptions{}, false, "")
	tabbed.inFilter = true
	for _, tc := range []struct {
		name  string
		panel slashPanel
	}{
		{"plain picker", plain.panel()},
		{"tabbed picker", tabbed.panel("Skills")},
	} {
		first, last := tc.panel.fieldBar(width, rows)
		headRows := tc.panel.headRows(width)
		if first < 0 || first != headRows+1 || last != headRows+3 {
			t.Errorf("%s: bar spans %d-%d, want %d-%d under the head's %d rows", tc.name, first, last, headRows+1, headRows+3, headRows)
		}
		layout := tc.panel.layout(width, rows, 0, false)
		if layout.caretRow != first+1 {
			t.Errorf("%s: bar on %d, caret on %d, head rows %d", tc.name, first, layout.caretRow, headRows)
		}
	}
}

// A click on any of the bar's three rows is a click on the field, and one on
// the blank row above it or the blank under it — neither of which is part of
// the bar — is not.
func TestClickAnywhereOnTheFilterBarReachesTheFilter(t *testing.T) {
	setForcedTermSize(100, 40)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	st := &selectState{options: manyOptions(), label: "pick", inFilter: true}
	st.applyFilter()
	st.filter = filterField{text: "abc", cursor: 3}
	sel := &rawSelector{}
	first, last := st.panel().fieldBar(sel.panelWidth(), sel.panelRows())
	if first < 0 || last-first != 2 {
		t.Fatalf("the bar is three rows on a 40-row terminal, spanning %d-%d", first, last)
	}
	col := st.filter.panelField().textCol() + 1
	for line := first - 2; line <= last+2; line++ {
		hit := sel.placeFieldCaret(st.panel(), &st.filter, line, col)
		if want := line >= first && line <= last; hit != want {
			t.Errorf("click on row %d: reached the filter = %v, want %v", line, hit, want)
		}
	}
}

// Every panel's field is one widget, so every panel shows the same shape: a
// blank row under the head, then three rows of bar with the text in the middle,
// at every height a panel is laid out at. This is the gate that keeps a future
// panel from drawing a field of its own.
func TestEveryPanelFieldIsThreeRows(t *testing.T) {
	sel := &selectState{options: manyOptions(), label: "pick", inFilter: true}
	sel.applyFilter()
	rich := &richPickerState{items: manyItems(), inFilter: true}
	rich.rebuildSelectable()
	tabbedItems := manyItems()
	for i := range tabbedItems {
		tabbedItems[i].Category = "All"
	}
	tabbedItems[len(tabbedItems)-1].Category = "More"
	tabbed := newTabbedPickerState(tabbedItems, TabbedSelectOptions{}, false, "")
	tabbed.inFilter = true

	for _, tc := range []struct {
		name   string
		panel  slashPanel
		secret bool
	}{
		{"select", sel.panel(), false},
		{"rich picker", rich.panel("pick"), false},
		{"tabbed picker", tabbed.panel("Skills"), false},
		{"form answer", inputPanel("Base URL", []rune("abc"), 3, false, "esc to cancel", nil), false},
		{"form secret", inputPanel("API key", []rune("sk-1"), 4, true, "esc to cancel", nil), true},
	} {
		if tc.panel.field == nil {
			t.Fatalf("%s: the panel has no field to lay out", tc.name)
		}
		const width = 60
		for _, rows := range []int{11, 14, 19, 24, 36, 0} {
			first, last := tc.panel.fieldBar(width, rows)
			if first < 0 || last-first != 2 {
				t.Fatalf("%s at %d rows: bar spans %d-%d, want three rows", tc.name, rows, first, last)
			}
			if first < 1 {
				t.Fatalf("%s at %d rows: the bar starts on %d, with no blank row above it", tc.name, rows, first)
			}
			layout := tc.panel.layout(width, rows, 0, false)
			if layout.lines[first-1] != "" {
				t.Fatalf("%s at %d rows: the row above the bar must be blank, got %q", tc.name, rows, stripANSI(layout.lines[first-1]))
			}
			if layout.caretRow != first+1 {
				t.Fatalf("%s at %d rows: caret on %d, want the bar's middle row %d", tc.name, rows, layout.caretRow, first+1)
			}
			if rows > 0 && len(layout.lines) != rows {
				t.Fatalf("%s at %d rows: laid out %d rows, the panel must fill its height", tc.name, rows, len(layout.lines))
			}
		}
	}
}

// A drag that starts on the bar's top padded row starts at the cell it started
// on: every row of the bar addresses the text row's columns, so a selection
// taken from the padding must not swallow the field's first characters. A drag
// inside the blank row above the bar names no part of the field at all.
func TestFieldSelectionStartsOnAnyBarRow(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	sel := &rawSelector{renderer: r}
	value := []rune("abcd")

	// The panel as the picker draws it: the filter filled in, the keyboard in
	// it, the layout the terminal's own size gives.
	outline := func() slashPanel {
		st := &selectState{options: manyOptions(), label: "pick", inFilter: true}
		st.applyFilter()
		st.filter = filterField{text: string(value), cursor: len(value)}
		return st.panel()
	}
	panel := outline()
	r.SetOverlayPanel(panel, false, true)

	first, _ := panel.fieldBar(sel.panelWidth(), sel.panelRows())
	textCol := panel.field.textCol()
	// The block is bottom-pinned with a separator row on top of it, so the
	// panel's own line i is painted at this screen row.
	screenRow := func(line int) int { return r.vpBodyHeight + 1 + line }
	drag := func(from, to int) *[2]int {
		r.ViewportSelectStart(textCol+1, screenRow(from))
		r.ViewportSelectDrag(textCol+3, screenRow(to))
		r.ViewportSelectEnd(textCol+3, screenRow(to))
		return sel.fieldSelection(rawKeyBackspace, outline(), value)
	}

	// The same drag, taken from the bar's top padded row and from its text
	// row, lands on the same runes.
	want := [2]int{1, 3}
	for _, from := range []int{first, first + 1} {
		got := drag(from, first+1)
		if got == nil || *got != want {
			t.Fatalf("a drag from the bar's row %d = %v, want %v", from, got, want)
		}
	}
	if got := drag(first-1, first-1); got != nil {
		t.Fatalf("a drag inside the blank row above the bar took %v, want nothing", got)
	}
}

// writeMouseDrag performs the press, motion and release an SGR-reporting
// terminal sends for a left-button drag, so tests take the real mouse path.
func writeMouseDrag(t *testing.T, w *os.File, col1, row1, col2, row2 int) {
	t.Helper()
	seq := fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM\x1b[<0;%d;%dm", col1+1, row1+1, col2+1, row2+1, col2+1, row2+1)
	if _, err := w.Write([]byte(seq)); err != nil {
		t.Fatalf("write mouse drag: %v", err)
	}
}

// overlayRowContaining returns the screen row of the painted overlay row whose
// plain text contains needle, together with that text.
func overlayRowContaining(t *testing.T, r *Renderer, needle string) (int, string) {
	t.Helper()
	r.mu.Lock()
	lines := append([]string(nil), r.vpLastComposer.lines...)
	body := r.vpBodyHeight
	r.mu.Unlock()
	for i, line := range lines {
		plain := stripAnsi(line)
		if strings.Contains(plain, needle) {
			return body + i, plain
		}
	}
	t.Fatalf("no painted overlay row contains %q (rows: %q)", needle, lines)
	return 0, ""
}

// overlayCellOf returns the screen cell of the offset-th rune of needle, in the
// painted overlay row that shows it.
func overlayCellOf(t *testing.T, r *Renderer, needle string, offset int) (col, row int) {
	t.Helper()
	row, plain := overlayRowContaining(t, r, needle)
	idx := strings.Index(plain, needle)
	head := []rune(needle)
	if offset > len(head) {
		offset = len(head)
	}
	col = displayLineWidth(plain[:idx]) + displayLineWidth(string(head[:offset]))
	return col, row
}

// waitForPaintedRow waits until a painted overlay row contains needle, so a
// test can act on what the user would actually see.
func waitForPaintedRow(t *testing.T, r *Renderer, needle string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		lines := append([]string(nil), r.vpLastComposer.lines...)
		r.mu.Unlock()
		for _, line := range lines {
			if strings.Contains(stripAnsi(line), needle) {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for a painted row containing %q", needle)
}

// startFilterPicker opens a picker that shows its filter and returns the pipe
// its keys go into, its rendered rows' renderer, and the channel its answer
// arrives on.
func startFilterPicker(t *testing.T) (*Renderer, *os.File, <-chan string) {
	t.Helper()
	r := newComposerRenderer(t, 80, 24)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })

	opts := []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta", "eta", "theta"}
	sel := newRawSelector(pr, r)
	done := make(chan string, 1)
	go func() {
		value, _, err := sel.Select("pick", opts, "")
		if err != nil {
			t.Errorf("Select: %v", err)
		}
		done <- value
	}()
	waitForPaintedRow(t, r, panelFilterGlyph)
	return r, pw, done
}

// typeIntoPicker writes text to the picker and waits for it to be painted into
// the filter, so the next step acts on a settled field.
func typeIntoPicker(t *testing.T, r *Renderer, pw *os.File, text string) {
	t.Helper()
	if _, err := pw.Write([]byte(text)); err != nil {
		t.Fatalf("write %q: %v", text, err)
	}
	waitForPaintedRow(t, r, text)
}

// finishPicker presses Enter, ending the picker, and reports its answer.
func finishPicker(t *testing.T, pw *os.File, done <-chan string) string {
	t.Helper()
	if _, err := pw.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	select {
	case value := <-done:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("the picker did not return")
		return ""
	}
}

// TestSelectorFilterSelectionIsDeleted drives the picker filter end to end: a
// mouse drag over two characters, then Delete, and the painted filter is two
// characters shorter.
func TestSelectorFilterSelectionIsDeleted(t *testing.T) {
	r, pw, done := startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	time.Sleep(50 * time.Millisecond)

	if _, err := pw.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}
	waitForPaintedRow(t, r, "ad")
	row, plain := overlayRowContaining(t, r, "ad")
	if strings.Contains(plain, "abcd") {
		t.Fatalf("the selected characters should be gone, row is %q", plain)
	}
	_ = row

	finishPicker(t, pw, done)
}

// TestSelectorFilterSelectionIsReplacedByTyping covers the other half: typing
// over a selection replaces it inside the picker's filter.
func TestSelectorFilterSelectionIsReplacedByTyping(t *testing.T) {
	r, pw, done := startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	time.Sleep(50 * time.Millisecond)

	if _, err := pw.Write([]byte("Z")); err != nil {
		t.Fatalf("write Z: %v", err)
	}
	waitForPaintedRow(t, r, "aZd")
	if _, plain := overlayRowContaining(t, r, "aZd"); strings.Contains(plain, "abcd") {
		t.Fatalf("typing over a selection should replace it, row is %q", plain)
	}

	finishPicker(t, pw, done)
}

// waitForDragRelease waits until the modal's goroutine has handed a drag's
// release to the renderer, so a test can check what the release did.
func waitForDragRelease(t *testing.T, r *Renderer) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		released := r.selectDidDrag && !r.selectDragging
		r.mu.Unlock()
		if released {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the drag's release never reached the renderer")
}

// TestSelectorFilterSelectionLeavesTheClipboardAlone keeps the composer's
// clipboard bug fixed as features.copy_on_select's off state: in a picker, a
// drag over the filter's text is the next edit's target and is not copied over
// what the user copied elsewhere, while a drag over the list below it is still
// copied.
func TestSelectorFilterSelectionLeavesTheClipboardAlone(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	r, pw, done := startFilterPicker(t)
	r.SetCopyOnSelect(false)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag over the filter must leave the clipboard alone, got %q", notice)
	}

	startCol, row = overlayCellOf(t, r, "No matches", 0)
	endCol, _ = overlayCellOf(t, r, "No matches", 10)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	deadline := time.Now().Add(3 * time.Second)
	for copyNotice(r) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if notice := copyNotice(r); !strings.HasPrefix(notice, "copied ") {
		t.Fatalf("a drag over the list should still copy it, got notice %q", notice)
	}

	finishPicker(t, pw, done)
}

// TestSelectorFilterSelectionCopiesByDefault pins features.copy_on_select's
// default in a picker: the release over the filter copies the selected filter
// text to the clipboard, and the range still reaches the next edit — Delete
// takes it as before.
func TestSelectorFilterSelectionCopiesByDefault(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	r, pw, done := startFilterPicker(t)
	clip := captureClipboardWrites(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("the default release should copy the filter's \"bc\", got notice %q", notice)
	}
	if got := clip.wait(t); got != "bc" {
		t.Fatalf("the default release should write \"bc\" to the clipboard, got %q", got)
	}

	if _, err := pw.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write backspace: %v", err)
	}
	waitForPaintedRow(t, r, "ad")

	finishPicker(t, pw, done)
}

// TestSelectorCtrlCCopiesTheSelection: in a modal, Ctrl+C with text selected
// copies it and does nothing else — the picker stays open and its filter keeps
// its text. With copy on select off the release left the selection off the
// clipboard and Ctrl+C does the copying; with it on, the default, the release
// already copied and Ctrl+C only drops the selection and announces the copy
// again, without writing a second time.
func TestSelectorCtrlCCopiesTheSelection(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	r, pw, done := startFilterPicker(t)
	r.SetCopyOnSelect(false)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if _, err := pw.Write([]byte{0x03}); err != nil {
		t.Fatalf("write ctrl+c: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for copyNotice(r) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("Ctrl+C should copy the selected \"bc\", got notice %q", notice)
	}
	select {
	case <-done:
		t.Fatal("Ctrl+C over a selection must not dismiss the picker")
	case <-time.After(100 * time.Millisecond):
	}
	if r.HasSelection() {
		t.Fatal("the copy should drop the selection")
	}
	if _, plain := overlayRowContaining(t, r, panelFilterGlyph); !strings.Contains(plain, "abcd") {
		t.Fatalf("Ctrl+C must leave the filter as it was, row is %q", plain)
	}

	finishPicker(t, pw, done)

	// On: the release already copied the selection, so Ctrl+C only drops it
	// and announces the copy again — the picker stays open, the filter keeps
	// its text, and no second write lands.
	clip := captureClipboardWrites(t)
	r, pw, done = startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row = overlayCellOf(t, r, "abcd", 1)
	endCol, _ = overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if got := clip.wait(t); got != "bc" {
		t.Fatalf("with copy on select on, the release should write \"bc\", got %q", got)
	}
	if _, err := pw.Write([]byte{0x03}); err != nil {
		t.Fatalf("write ctrl+c: %v", err)
	}
	deadline2 := time.Now().Add(3 * time.Second)
	for r.HasSelection() && time.Now().Before(deadline2) {
		time.Sleep(5 * time.Millisecond)
	}
	if r.HasSelection() {
		t.Fatal("Ctrl+C should drop the release-copied selection")
	}
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("Ctrl+C should announce the release's copy again, got notice %q", notice)
	}
	if pending := clip.pending(); pending != 0 {
		t.Fatalf("Ctrl+C over a release-copied selection must not write again, got %d pending writes", pending)
	}
	select {
	case <-done:
		t.Fatal("Ctrl+C over a selection must not dismiss the picker")
	default:
	}
	if _, plain := overlayRowContaining(t, r, panelFilterGlyph); !strings.Contains(plain, "abcd") {
		t.Fatalf("Ctrl+C must leave the filter as it was, row is %q", plain)
	}

	finishPicker(t, pw, done)
}

// TestSelectorCmdCCopiesTheSelection: a Cmd+C key report — what a terminal
// that reports it, or a Terminal.app key binding, delivers — copies the
// selection in a modal and, with nothing selected, does nothing at all. With
// copy on select on, the default, the release already copied and Cmd+C only
// drops the selection, without writing a second time.
func TestSelectorCmdCCopiesTheSelection(t *testing.T) {
	pinNativeClipboardTextMethod(t)
	r, pw, done := startFilterPicker(t)
	r.SetCopyOnSelect(false)
	typeIntoPicker(t, r, pw, "abcd")

	if _, err := pw.Write([]byte("\x1b[99;9u")); err != nil {
		t.Fatalf("write cmd+c: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("cmd+c with nothing selected must do nothing, got notice %q", notice)
	}
	select {
	case <-done:
		t.Fatal("cmd+c with nothing selected must not dismiss the picker")
	default:
	}

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if _, err := pw.Write([]byte("\x1b[99;9u")); err != nil {
		t.Fatalf("write cmd+c: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for copyNotice(r) == "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("cmd+c should copy the selected \"bc\", got notice %q", notice)
	}
	if _, plain := overlayRowContaining(t, r, panelFilterGlyph); !strings.Contains(plain, "abcd") {
		t.Fatalf("cmd+c must leave the filter as it was, row is %q", plain)
	}

	finishPicker(t, pw, done)

	// On: the release already copied the selection, so Cmd+C only drops it —
	// no second write lands, the picker stays open and the filter is intact.
	clip := captureClipboardWrites(t)
	r, pw, done = startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row = overlayCellOf(t, r, "abcd", 1)
	endCol, _ = overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if got := clip.wait(t); got != "bc" {
		t.Fatalf("with copy on select on, the release should write \"bc\", got %q", got)
	}
	if _, err := pw.Write([]byte("\x1b[99;9u")); err != nil {
		t.Fatalf("write cmd+c: %v", err)
	}
	deadline2 := time.Now().Add(3 * time.Second)
	for r.HasSelection() && time.Now().Before(deadline2) {
		time.Sleep(5 * time.Millisecond)
	}
	if r.HasSelection() {
		t.Fatal("cmd+c should drop the release-copied selection")
	}
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("cmd+c should announce the release's copy again, got notice %q", notice)
	}
	if pending := clip.pending(); pending != 0 {
		t.Fatalf("cmd+c over a release-copied selection must not write again, got %d pending writes", pending)
	}
	select {
	case <-done:
		t.Fatal("cmd+c over a selection must not dismiss the picker")
	default:
	}
	if _, plain := overlayRowContaining(t, r, panelFilterGlyph); !strings.Contains(plain, "abcd") {
		t.Fatalf("cmd+c must leave the filter as it was, row is %q", plain)
	}

	finishPicker(t, pw, done)
}

// TestSelectorFilterSelectionIsConsumedOnce proves the range is handed over
// once: the second Delete removes one character, not the span again.
func TestSelectorFilterSelectionIsConsumedOnce(t *testing.T) {
	r, pw, done := startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	time.Sleep(50 * time.Millisecond)

	if _, err := pw.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write first backspace: %v", err)
	}
	waitForPaintedRow(t, r, "ad")
	if _, err := pw.Write([]byte{0x7f}); err != nil {
		t.Fatalf("write second backspace: %v", err)
	}
	// Wait for a row that contains "d" but not "ad": plain substring wait
	// would match the stale "ad" paint and race the second backspace.
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, plain := overlayRowContaining(t, r, panelFilterGlyph)
		if strings.Contains(plain, "d") && !strings.Contains(plain, "ad") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the second backspace never landed, row is %q", plain)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, plain := overlayRowContaining(t, r, panelFilterGlyph); strings.Contains(plain, "ad") {
		t.Fatalf("the second Delete should remove one character, row is %q", plain)
	}

	finishPicker(t, pw, done)
}

// TestSelectorInputSelectionIsDeleted covers Input()'s field: a drag inside the
// default value, then Delete. The drag leaves the clipboard alone because the
// test runs with copy on select off; the default is pinned separately.
func TestSelectorInputSelectionIsDeleted(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	r.SetCopyOnSelect(false)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })

	sel := newRawSelector(pr, r)
	done := make(chan string, 1)
	go func() {
		value, _, err := sel.Input("Name", "hello")
		if err != nil {
			t.Errorf("Input: %v", err)
		}
		done <- value
	}()
	waitForPaintedRow(t, r, "hello")

	startCol, row := overlayCellOf(t, r, "hello", 1)
	endCol, _ := overlayCellOf(t, r, "hello", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag over the field must leave the clipboard alone, got %q", notice)
	}

	if _, err := pw.Write([]byte{0x7f, '\r'}); err != nil {
		t.Fatalf("write backspace and Enter: %v", err)
	}
	select {
	case value := <-done:
		if value != "hlo" {
			t.Fatalf("Delete over a selection in Input should leave %q, got %q", "hlo", value)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Input did not return")
	}
}

// TestSelectorInputSelectionCopiesByDefault pins features.copy_on_select's
// default in Input()'s field: the release copies the selected default text,
// and Delete still takes the selection.
func TestSelectorInputSelectionCopiesByDefault(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })
	clip := captureClipboardWrites(t)

	sel := newRawSelector(pr, r)
	done := make(chan string, 1)
	go func() {
		value, _, err := sel.Input("Name", "hello")
		if err != nil {
			t.Errorf("Input: %v", err)
		}
		done <- value
	}()
	waitForPaintedRow(t, r, "hello")

	startCol, row := overlayCellOf(t, r, "hello", 1)
	endCol, _ := overlayCellOf(t, r, "hello", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("the default release should copy \"el\", got notice %q", notice)
	}
	if got := clip.wait(t); got != "el" {
		t.Fatalf("the default release should write \"el\" to the clipboard, got %q", got)
	}

	if _, err := pw.Write([]byte{0x7f, '\r'}); err != nil {
		t.Fatalf("write backspace and Enter: %v", err)
	}
	select {
	case value := <-done:
		if value != "hlo" {
			t.Fatalf("Delete over a selection in Input should leave %q, got %q", "hlo", value)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Input did not return")
	}
}

// TestQuestionOtherSelectionIsDeleted covers user_interaction's Other field,
// whose row carries a one-cell caret block the mapping has to skip. The drag
// leaves the clipboard alone because the test runs with copy on select off;
// the default is pinned separately.
func TestQuestionOtherSelectionIsDeleted(t *testing.T) {
	setForcedTermSize(80, 30)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.SetCopyOnSelect(false)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })
	rs := newRawSelector(pr, r)

	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose", Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	overlay, err := newQuestionOverlay(context.Background(), io.Discard, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()
	// Input must arrive once the overlay is on screen; earlier bytes are
	// pre-open input that Run discards.
	waitForPaintedRow(t, r, "type to enter custom text")

	// Down twice reaches the Other row, which opens its edit session.
	if _, err := pw.Write([]byte("\x1b[B")); err != nil {
		t.Fatalf("write Down: %v", err)
	}
	if _, err := pw.Write([]byte("\x1b[B")); err != nil {
		t.Fatalf("write Down: %v", err)
	}
	waitForPaintedRow(t, r, "Other:")
	if _, err := pw.Write([]byte("abcdef")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	waitForPaintedRow(t, r, "abcdef")

	startCol, row := overlayCellOf(t, r, "abcdef", 2)
	endCol, _ := overlayCellOf(t, r, "abcdef", 4)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag over the Other answer must leave the clipboard alone, got %q", notice)
	}

	if _, err := pw.Write([]byte{0x7f, '\r'}); err != nil {
		t.Fatalf("write backspace and Enter: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("question overlay: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question overlay did not return")
	}
	if got := overlay.otherText[0]; got != "abef" {
		t.Fatalf("Delete over a selection in the Other field should leave %q, got %q", "abef", got)
	}
}

// TestQuestionOtherSelectionCopiesByDefault pins features.copy_on_select's
// default on the Other row: the release copies the selected answer text, and
// Delete still takes the selection.
func TestQuestionOtherSelectionCopiesByDefault(t *testing.T) {
	setForcedTermSize(80, 30)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })
	rs := newRawSelector(pr, r)
	clip := captureClipboardWrites(t)

	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose", Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	overlay, err := newQuestionOverlay(context.Background(), io.Discard, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()
	waitForPaintedRow(t, r, "type to enter custom text")

	for range 2 {
		if _, err := pw.Write([]byte("\x1b[B")); err != nil {
			t.Fatalf("write Down: %v", err)
		}
	}
	waitForPaintedRow(t, r, "Other:")
	if _, err := pw.Write([]byte("abcdef")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	waitForPaintedRow(t, r, "abcdef")

	startCol, row := overlayCellOf(t, r, "abcdef", 2)
	endCol, _ := overlayCellOf(t, r, "abcdef", 4)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	waitForDragRelease(t, r)
	if notice := copyNotice(r); notice != "copied 2 chars to clipboard" {
		t.Fatalf("the default release should copy \"cd\", got notice %q", notice)
	}
	if got := clip.wait(t); got != "cd" {
		t.Fatalf("the default release should write \"cd\" to the clipboard, got %q", got)
	}

	if _, err := pw.Write([]byte{0x7f, '\r'}); err != nil {
		t.Fatalf("write backspace and Enter: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("question overlay: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question overlay did not return")
	}
	if got := overlay.otherText[0]; got != "abef" {
		t.Fatalf("Delete over a selection in the Other field should leave %q, got %q", "abef", got)
	}
}

// TestQuestionOtherSelectionDeletesAWideRuneWhole is the CJK half of the drag
// bug on the Other row: the row highlights a wide rune the drag only partly
// covers, so Delete must take the characters the highlight showed and no less.
func TestQuestionOtherSelectionDeletesAWideRuneWhole(t *testing.T) {
	setForcedTermSize(80, 30)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })
	rs := newRawSelector(pr, r)

	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose", Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	overlay, err := newQuestionOverlay(context.Background(), io.Discard, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()
	waitForPaintedRow(t, r, "type to enter custom text")

	// Down twice reaches the Other row, which opens its edit session.
	for range 2 {
		if _, err := pw.Write([]byte("\x1b[B")); err != nil {
			t.Fatalf("write Down: %v", err)
		}
	}
	waitForPaintedRow(t, r, "Other:")
	const typed = "原始数据 tail"
	if _, err := pw.Write([]byte(typed)); err != nil {
		t.Fatalf("write text: %v", err)
	}
	waitForPaintedRow(t, r, typed)

	startCol, row := overlayCellOf(t, r, typed, 0)
	endCol, _ := overlayCellOf(t, r, typed, 3)
	writeMouseDrag(t, pw, startCol, row, endCol+1, row) // stop on 据's trailing cell
	time.Sleep(50 * time.Millisecond)

	if _, err := pw.Write([]byte{0x7f, '\r'}); err != nil {
		t.Fatalf("write backspace and Enter: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("question overlay: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question overlay did not return")
	}
	if got := overlay.otherText[0]; got != "tail" {
		t.Fatalf("Delete over 原始数据 should leave %q, got %q", "tail", got)
	}
}

// TestApprovalFeedbackSelectionIsDeleted covers the plan-approval feedback
// field: a drag inside it, then Delete, and the rule's own row table resolves
// the selection the way a click does. The drag leaves the clipboard alone
// because the test runs with copy on select off; the default is pinned
// separately.
func TestApprovalFeedbackSelectionIsDeleted(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	r.SetCopyOnSelect(false)
	o := &approvalOverlay{rs: newRawSelector(nil, r), feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("please fix the plan")
	o.feedbackCursor = len(o.feedbackBuf)
	o.keepOptionsInView = true
	o.renderViewport()
	defer o.rs.withFieldProbe(o.feedbackTakes)()

	startCol, row := overlayCellOf(t, r, "please fix the plan", 7)
	endCol, _ := overlayCellOf(t, r, "please fix the plan", 10)
	r.ViewportSelectStart(startCol, row)
	r.ViewportSelectDrag(endCol, row)
	r.ViewportSelectEnd(endCol, row)
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("a drag over the feedback must leave the clipboard alone, got %q", notice)
	}

	o.handleFeedbackKey(parsedKey{kind: rawKeyBackspace})
	if got := string(o.feedbackBuf); got != "please  the plan" {
		t.Fatalf("Delete over a selection should remove it, got %q", got)
	}
	if o.feedbackCursor != 7 {
		t.Fatalf("the caret must land at the start of the selection, got %d", o.feedbackCursor)
	}

	// Typing over a fresh selection replaces it, as it does everywhere else.
	o.renderViewport()
	startCol, row = overlayCellOf(t, r, "please  the plan", 8)
	endCol, _ = overlayCellOf(t, r, "please  the plan", 11)
	r.ViewportSelectStart(startCol, row)
	r.ViewportSelectDrag(endCol, row)
	r.ViewportSelectEnd(endCol, row)

	o.insertEditText("X")
	if got := string(o.feedbackBuf); got != "please  X plan" {
		t.Fatalf("typing over a selection should replace it, got %q", got)
	}
}

// TestApprovalFeedbackSelectionCopiesByDefault pins features.copy_on_select's
// default in the plan-approval feedback field: the release copies the selected
// feedback text, and Delete still takes it.
func TestApprovalFeedbackSelectionCopiesByDefault(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	clip := captureClipboardWrites(t)
	o := &approvalOverlay{rs: newRawSelector(nil, r), feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("please fix the plan")
	o.feedbackCursor = len(o.feedbackBuf)
	o.keepOptionsInView = true
	o.renderViewport()
	defer o.rs.withFieldProbe(o.feedbackTakes)()

	startCol, row := overlayCellOf(t, r, "please fix the plan", 7)
	endCol, _ := overlayCellOf(t, r, "please fix the plan", 10)
	r.ViewportSelectStart(startCol, row)
	r.ViewportSelectDrag(endCol, row)
	r.ViewportSelectEnd(endCol, row)
	if notice := copyNotice(r); notice != "copied 3 chars to clipboard" {
		t.Fatalf("the default release should copy \"fix\", got notice %q", notice)
	}
	if got := clip.wait(t); got != "fix" {
		t.Fatalf("the default release should write \"fix\" to the clipboard, got %q", got)
	}

	o.handleFeedbackKey(parsedKey{kind: rawKeyBackspace})
	if got := string(o.feedbackBuf); got != "please  the plan" {
		t.Fatalf("Delete over a selection should remove it, got %q", got)
	}
	if o.feedbackCursor != 7 {
		t.Fatalf("the caret must land at the start of the selection, got %d", o.feedbackCursor)
	}
}

// TestApprovalFeedbackSelectionDeletesAWideRuneWhole is the same drag one row
// type over: the feedback field wraps like the composer, so its drag has to take
// a partly covered wide rune whole too.
func TestApprovalFeedbackSelectionDeletesAWideRuneWhole(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	o := &approvalOverlay{rs: newRawSelector(nil, r), feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("原始数据")
	o.feedbackCursor = len(o.feedbackBuf)
	o.keepOptionsInView = true
	o.renderViewport()

	startCol, row := overlayCellOf(t, r, "原始数据", 0)
	endCol, _ := overlayCellOf(t, r, "原始数据", 3)
	r.ViewportSelectStart(startCol, row)
	r.ViewportSelectDrag(endCol+1, row) // 据's trailing cell
	r.ViewportSelectEnd(endCol+1, row)

	o.handleFeedbackKey(parsedKey{kind: rawKeyBackspace})
	if got := string(o.feedbackBuf); got != "" {
		t.Fatalf("Delete over 原始数据 should remove all four runes, got %q", got)
	}
	if o.feedbackCursor != 0 {
		t.Fatalf("the caret must land at the start of the selection, got %d", o.feedbackCursor)
	}
}

// TestMapEscapeSeqForwardDelete pins the sequence a terminal sends for an Apple
// fn+Delete or a PC's Delete, and the modifier variants this key deliberately
// does not claim.
func TestMapEscapeSeqForwardDelete(t *testing.T) {
	if got := mapEscapeSeq([]byte("[3~")).kind; got != rawKeyDelete {
		t.Fatalf("ESC[3~ should parse as forward delete, got %v", got)
	}
	// Out of scope: shift+Delete and friends are another key-mapping job, and
	// the bare sequence is what Terminal.app and tmux send.
	for _, seq := range []string{"[3;2~", "[3;5~"} {
		if got := mapEscapeSeq([]byte(seq)).kind; got != rawKeyNone {
			t.Fatalf("ESC%s should stay unclaimed, got %v", seq, got)
		}
	}
}

// filterRowQuery returns the text a painted filter row shows after its glyph,
// which is the query the picker is filtering by.
func filterRowQuery(plain string) string {
	idx := strings.Index(plain, panelFilterGlyph)
	if idx < 0 {
		return ""
	}
	return strings.TrimRight(strings.TrimLeft(plain[idx+len(panelFilterGlyph):], " "), " ")
}

// waitForFilterQuery waits until the picker's painted filter shows exactly
// want, so a test acts on what the user would see rather than racing a paint.
func waitForFilterQuery(t *testing.T, r *Renderer, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, plain := overlayRowContaining(t, r, panelFilterGlyph)
		if got := filterRowQuery(plain); got == want {
			return
		} else if time.Now().After(deadline) {
			t.Fatalf("the picker filter shows %q, want %q (row %q)", got, want, plain)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestSelectorFilterForwardDeleteDeletesAtTheCaret drives the picker filter
// with the key that has no binding before this change: the caret stays put and
// the character under it goes.
func TestSelectorFilterForwardDeleteDeletesAtTheCaret(t *testing.T) {
	r, pw, done := startFilterPicker(t)
	typeIntoPicker(t, r, pw, "et")

	if _, err := pw.Write([]byte{0x1b, '[', 'D'}); err != nil {
		t.Fatalf("write Left: %v", err)
	}
	if _, err := pw.Write([]byte{0x1b, '[', '3', '~'}); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}

	waitForFilterQuery(t, r, "e")

	finishPicker(t, pw, done)
}

// TestSelectorFilterForwardDeleteTakesTheSelection covers the selection path:
// the drag is deleted whole, and the next press deletes one character.
func TestSelectorFilterForwardDeleteTakesTheSelection(t *testing.T) {
	r, pw, done := startFilterPicker(t)
	typeIntoPicker(t, r, pw, "abcd")

	startCol, row := overlayCellOf(t, r, "abcd", 1)
	endCol, _ := overlayCellOf(t, r, "abcd", 3)
	writeMouseDrag(t, pw, startCol, row, endCol, row)
	time.Sleep(50 * time.Millisecond)

	if _, err := pw.Write([]byte{0x1b, '[', '3', '~'}); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}
	waitForFilterQuery(t, r, "ad")

	if _, err := pw.Write([]byte{0x1b, '[', '3', '~'}); err != nil {
		t.Fatalf("write second forward delete: %v", err)
	}
	waitForFilterQuery(t, r, "a")

	finishPicker(t, pw, done)
}

// TestSelectorInputForwardDeleteDeletesAtTheCaret covers Input()'s field, whose
// caret starts at the end of its default value.
func TestSelectorInputForwardDeleteDeletesAtTheCaret(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })

	sel := newRawSelector(pr, r)
	done := make(chan string, 1)
	go func() {
		value, _, err := sel.Input("Name", "hello")
		if err != nil {
			t.Errorf("Input: %v", err)
		}
		done <- value
	}()
	waitForPaintedRow(t, r, "hello")

	if _, err := pw.Write([]byte{0x1b, '[', 'D', 0x1b, '[', '3', '~', '\r'}); err != nil {
		t.Fatalf("write Left, forward delete and Enter: %v", err)
	}
	select {
	case value := <-done:
		if value != "hell" {
			t.Fatalf("forward delete in Input should leave %q, got %q", "hell", value)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Input did not return")
	}
}

// TestQuestionOtherForwardDeleteDeletesAtTheCaret covers user_interaction's
// Other field, whose row carries a one-cell caret block the mapping has to
// skip.
func TestQuestionOtherForwardDeleteDeletesAtTheCaret(t *testing.T) {
	setForcedTermSize(80, 30)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close(); pw.Close() })
	rs := newRawSelector(pr, r)

	form := state.AskForm{
		Title:     "Pick one",
		Questions: []state.AskQuestion{{ID: "q1", Prompt: "Choose", Options: []state.AskOption{{ID: "a", Label: "Alpha"}, {ID: "b", Label: "Beta"}}}},
	}
	payload, err := json.Marshal(form)
	if err != nil {
		t.Fatalf("marshal form: %v", err)
	}
	overlay, err := newQuestionOverlay(context.Background(), io.Discard, rs, turn.ToolApprovalRequest{AskFormJSON: string(payload)})
	if err != nil {
		t.Fatalf("newQuestionOverlay: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()
	waitForPaintedRow(t, r, "type to enter custom text")

	if _, err := pw.Write([]byte("\x1b[B")); err != nil {
		t.Fatalf("write Down: %v", err)
	}
	if _, err := pw.Write([]byte("\x1b[B")); err != nil {
		t.Fatalf("write Down: %v", err)
	}
	waitForPaintedRow(t, r, "Other:")
	if _, err := pw.Write([]byte("abcdef")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	waitForPaintedRow(t, r, "abcdef")

	// Three Lefts put the caret before "d", so forward delete removes it.
	if _, err := pw.Write([]byte("\x1b[D\x1b[D\x1b[D")); err != nil {
		t.Fatalf("write Left: %v", err)
	}
	if _, err := pw.Write([]byte{0x1b, '[', '3', '~'}); err != nil {
		t.Fatalf("write forward delete: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, plain := overlayRowContaining(t, r, "Other:")
		if !strings.Contains(plain, "abcdef") && strings.Contains(plain, "abc") && strings.Contains(plain, "ef") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("forward delete never landed in the Other field, row is %q", plain)
		}
		time.Sleep(5 * time.Millisecond)
	}

	if _, err := pw.Write([]byte{'\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("question overlay: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the question overlay did not return")
	}
	if got := overlay.otherText[0]; got != "abcef" {
		t.Fatalf("forward delete in the Other field should leave %q, got %q", "abcef", got)
	}
}

// TestApprovalFeedbackForwardDeleteDeletesAtTheCaret covers the plan-approval
// feedback field, on both of its paths: the rune under the caret, and a
// selection the key replaces.
func TestApprovalFeedbackForwardDeleteDeletesAtTheCaret(t *testing.T) {
	r := newComposerRenderer(t, 80, 24)
	o := &approvalOverlay{rs: newRawSelector(nil, r), feedback: feedbackPlanDeny, out: io.Discard}
	o.feedbackBuf = []rune("please fix")
	o.feedbackCursor = 7
	o.keepOptionsInView = true
	o.renderViewport()

	o.handleFeedbackKey(parsedKey{kind: rawKeyDelete})
	if got := string(o.feedbackBuf); got != "please ix" {
		t.Fatalf("forward delete should remove the rune under the caret, got %q", got)
	}
	if o.feedbackCursor != 7 {
		t.Fatalf("forward delete must leave the caret alone, got %d", o.feedbackCursor)
	}

	// The selection path: the drag is deleted whole by the same key.
	o.renderViewport()
	startCol, row := overlayCellOf(t, r, "please ix", 7)
	endCol, _ := overlayCellOf(t, r, "please ix", 9)
	r.ViewportSelectStart(startCol, row)
	r.ViewportSelectDrag(endCol, row)
	r.ViewportSelectEnd(endCol, row)

	o.handleFeedbackKey(parsedKey{kind: rawKeyDelete})
	if got := string(o.feedbackBuf); got != "please " {
		t.Fatalf("forward delete over a selection should remove it, got %q", got)
	}
	if o.feedbackCursor != 7 {
		t.Fatalf("the caret must land at the start of the selection, got %d", o.feedbackCursor)
	}
}

// TestApprovalFieldLinesCoversEmptyCollections covers the two shapes an empty
// collection takes in a tool call's arguments. Both must say "(none)": a label
// with nothing after it reads as a value the overlay failed to draw, and an
// empty list is exactly as empty as an empty object.
func TestApprovalFieldLinesCoversEmptyCollections(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want []string
	}{
		{"empty list", `{"paths": []}`, []string{"Paths: (none)"}},
		{"empty object", `{"options": {}}`, []string{"Options: (none)"}},
		{
			// A list with values in it still reads as one comma line.
			"list with values",
			`{"paths": ["a.go", "b.go"]}`,
			[]string{"Paths: a.go, b.go"},
		},
		{
			// An empty list nested inside an object is the same case one level
			// down, and an empty list of objects is not a scalar list.
			"nested empty list",
			`{"patch": {"files": []}}`,
			[]string{"Patch:", "  Files: (none)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := approvalInputLines(tc.raw)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("approvalInputLines(%s) = %q, want %q", tc.raw, got, tc.want)
			}
			// The defect this pins: a label on its own, with nothing under it. A
			// label ending in ":" is legitimate only when an indented block
			// follows it — that is how a nested value renders.
			for i, line := range got {
				if !strings.HasSuffix(line, ":") {
					continue
				}
				if i+1 >= len(got) || strings.TrimSpace(got[i+1]) == "" {
					t.Fatalf("approvalInputLines(%s) printed a label with no value: %q", tc.raw, line)
				}
			}
		})
	}
}

// --- office exit-plan choices (plan 148) ----------------------------------

func TestOfficeExitPlanChoices(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
		ProjectType:        "office",
	}
	choices := buildExitPlanChoices(req, 90)
	if len(choices) != 3 {
		t.Fatalf("office choices=%d want 3 (no review models configured)", len(choices))
	}
	wantLabels := []string{
		"Yes, carry out the plan",
		"No, revise the plan",
		"Keep the plan only, don't carry it out",
	}
	for i, want := range wantLabels {
		if choices[i].label != want {
			t.Fatalf("office choice %d label=%q want %q", i+1, choices[i].label, want)
		}
	}
	if !choices[1].isPlanDeny || !choices[1].denyOnce {
		t.Fatalf("the revise row must reuse the plan-deny input field: %+v", choices[1])
	}
	if !choices[2].planOnly || !choices[2].allowOnce || choices[2].clearContext {
		t.Fatalf("the keep-plan row must be an approve with planOnly: %+v", choices[2])
	}

	// The decisions the rows commit to.
	first := (&approvalOverlay{req: req, options: choices, cursor: 0}).commit()
	if !first.Approved || first.ClearContext || first.PlanOnly {
		t.Fatalf("carry-out decision=%#v", first)
	}
	third := (&approvalOverlay{req: req, options: choices, cursor: 2}).commit()
	if !third.Approved || !third.PlanOnly || third.ClearContext {
		t.Fatalf("keep-plan decision=%#v", third)
	}

	// With reviewers configured the fourth row appears.
	req.PlanReviewModels = []turn.PlanReviewModelOption{{Provider: "p", Model: "m"}}
	withReview := buildExitPlanChoices(req, 0)
	if len(withReview) != 4 {
		t.Fatalf("office choices with review models=%d want 4", len(withReview))
	}
	if withReview[3].label != "Ask another model to review this plan" || !withReview[3].isPlanReview {
		t.Fatalf("review row=%+v", withReview[3])
	}
}

func TestCodingExitPlanChoicesUnchanged(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
	}
	choices := buildExitPlanChoices(req, 37)
	wantLabels := []string{
		"Yes, clear context (37% used) and proceed",
		"Yes, proceed",
		"No, keep planning",
	}
	if len(choices) != len(wantLabels) {
		t.Fatalf("coding choices=%d want %d", len(choices), len(wantLabels))
	}
	for i, want := range wantLabels {
		if choices[i].label != want {
			t.Fatalf("coding choice %d label=%q want %q", i+1, choices[i].label, want)
		}
	}
	if !choices[0].clearContext || !choices[0].allowOnce {
		t.Fatalf("coding first row must keep clearContext: %+v", choices[0])
	}
	if choices[2].label != "No, keep planning" || !choices[2].isPlanDeny {
		t.Fatalf("coding deny row drifted: %+v", choices[2])
	}
	for i := range choices {
		if choices[i].planOnly {
			t.Fatalf("coding rows must never set planOnly: %+v", choices[i])
		}
	}
}

// --- held peer messages (plan 199 §3.3) ---

// heldPeerExample is one message the engine is holding for the person.
func heldPeerExample() process.HeldPeerMessage {
	return process.HeldPeerMessage{
		MsgID:    "held-1",
		From:     "uds:/tmp/b.sock",
		FromName: "builder",
		Preview:  "please review line 12\nand the rest of the diff\nthird line\nfourth line",
		Cause:    event.PeerHoldCauseModeMismatch,
	}
}

// The question says who is waiting, what they sent, why it was held and what
// can be answered — and never the whole message.
func TestHeldPeerOverlayShowsSenderPreviewAndCause(t *testing.T) {
	overlay := newHeldPeerOverlay(context.Background(), io.Discard, nil, heldPeerExample())

	lines, _, _ := overlay.lines(80)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Message from builder is held",
		"please review line 12",
		"and the rest of the diff",
		"third line",
		"permission modes differ",
		"Release",
		"Deny",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("held prompt %q missing %q", joined, want)
		}
	}
	if strings.Contains(joined, "fourth line") {
		t.Fatalf("held prompt shows beyond the preview's first %d lines: %q", heldPeerPreviewMaxLines, joined)
	}
	if !strings.Contains(joined, "…") {
		t.Fatalf("held prompt must say the message continues: %q", joined)
	}
	// The focused answer is the first one: releasing is what the sender waits
	// for, so Enter is the answer that delivers.
	if !strings.HasPrefix(overlay.answersLine(), "\x1b[36m>\x1b[0m Release") {
		t.Fatalf("focused answer row=%q want the pointer on Release", overlay.answersLine())
	}
}

// The preview is peer text, so the escape sequences in it are not the ones this
// program wrote: a body carrying ESC or BEL must reach the question as plain
// characters, or its sender could redraw the question being answered about it.
func TestHeldPeerPreviewStripsControlCharacters(t *testing.T) {
	lines := heldPeerPreviewLines("first\x1b[2J line\x07\nsecond\tline", heldPeerPreviewMaxLines)
	joined := strings.Join(lines, "\n")
	if strings.ContainsAny(joined, "\x1b\x07") {
		t.Fatalf("the preview kept control characters: %q", joined)
	}
	if !strings.Contains(joined, "second\tline") {
		t.Fatalf("the preview lost its newline or its tab: %q", joined)
	}
	if len(lines) != 2 {
		t.Fatalf("the preview split into %d lines, want the message's own two: %q", len(lines), joined)
	}
}

// Every hold cause is said in the person's words; a cause this build does not
// know is not explained at all.
func TestHeldPeerCauseLabels(t *testing.T) {
	cases := map[string]string{
		event.PeerHoldCauseModeMismatch:   "permission modes differ",
		event.PeerHoldCauseNoModeAsserted: "sender mode unknown",
		event.PeerHoldCauseHoldAll:        "holding all peer messages",
		"":                                "",
		"future-cause":                    "",
	}
	for cause, want := range cases {
		if got := heldPeerCauseLabel(cause); got != want {
			t.Fatalf("cause %q label=%q want %q", cause, got, want)
		}
	}
}

// A prompt with no preview says who is waiting and nothing else rather than
// leaving a blank body behind.
func TestHeldPeerOverlayWithoutPreviewOrName(t *testing.T) {
	overlay := newHeldPeerOverlay(context.Background(), io.Discard, nil, process.HeldPeerMessage{
		MsgID: "held-2", From: "uds:/tmp/b.sock", Cause: event.PeerHoldCauseHoldAll,
	})
	heldLines, _, _ := overlay.lines(80)
	joined := strings.Join(heldLines, "\n")
	if !strings.Contains(joined, "Message from uds:/tmp/b.sock is held") {
		t.Fatalf("held prompt without a name must use the address: %q", joined)
	}
	if !strings.Contains(joined, "holding all peer messages") {
		t.Fatalf("held prompt lost its cause: %q", joined)
	}
}

// The keys answer the question the way they answer an approval's: Enter takes
// the focused answer, the arrows move it, and Esc leaves the message held.
func TestHeldPeerOverlayAnswersWithTheKeyPressed(t *testing.T) {
	cases := []struct {
		name string
		keys []byte
		want heldPeerChoice
	}{
		{"enter releases", []byte("\r"), heldPeerRelease},
		{"right then enter denies", []byte{0x1b, '[', 'C', '\r'}, heldPeerDeny},
		{"d denies", []byte("d"), heldPeerDeny},
		{"escape leaves it held", []byte{0x1b}, heldPeerLeft},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readEnd, writeEnd, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			t.Cleanup(func() {
				readEnd.Close()
				writeEnd.Close()
			})
			rs := newRawSelector(readEnd, nil)
			overlay := newHeldPeerOverlay(context.Background(), io.Discard, rs, heldPeerExample())
			go func() {
				_, _ = writeEnd.Write(tc.keys)
			}()
			got, err := overlay.Run()
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got != tc.want {
				t.Fatalf("answer=%v want %v", got, tc.want)
			}
		})
	}
}

// The question is an approval the person answers, not a modal that can take the
// input from the approval already on screen: it queues behind it, and the note
// under that approval says it is waiting.
func TestHeldPeerPromptQueuesBehindAnApproval(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	rs := newRawSelector(nil, r)

	// Hold stdin the way an approval does; the hold is process-wide state, so
	// every exit path releases it.
	release := heldInput(t, rs)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	overlay := newHeldPeerOverlay(ctx, &out, rs, heldPeerExample())

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = overlay.Run()
	}()
	waitFor(t, 2*time.Second, func() bool {
		return approvalQueueDepth.Load() == 1
	})
	r.mu.Lock()
	note := r.overlayNote
	r.mu.Unlock()
	if !strings.Contains(note, "1 approval waiting") {
		t.Fatalf("overlay note %q must report the held question waiting behind the approval", note)
	}

	release()
	waitFor(t, 5*time.Second, func() bool {
		return approvalQueueDepth.Load() == 0
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("held prompt did not return once its context was cancelled")
	}
}

// askHeldPeerMessage is what the idle loop calls: the answer reaches the
// session's own ports, and a question left with Esc reaches neither.
func TestAskHeldPeerMessageAppliesTheAnswer(t *testing.T) {
	cases := []struct {
		name        string
		keys        []byte
		wantRelease bool
		wantDeny    bool
	}{
		{"enter releases", []byte("\r"), true, false},
		{"right then enter denies", []byte{0x1b, '[', 'C', '\r'}, false, true},
		{"escape answers nothing", []byte{0x1b}, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			readEnd, writeEnd, err := os.Pipe()
			if err != nil {
				t.Fatalf("os.Pipe: %v", err)
			}
			t.Cleanup(func() {
				readEnd.Close()
				writeEnd.Close()
			})
			rs := newRawSelector(readEnd, nil)
			session := &heldPeerTestSession{}
			state := &streamState{sessionID: "conv-1"}
			held := heldPeerExample()
			state.addHeldPeer(held)
			go func() {
				_, _ = writeEnd.Write(tc.keys)
			}()
			askHeldPeerMessage(context.Background(), io.Discard, rs, session, state, NewRenderer(io.Discard, io.Discard), held)

			if got := len(session.released) > 0; got != tc.wantRelease {
				t.Fatalf("released=%v want %v", session.released, tc.wantRelease)
			}
			if got := len(session.denied) > 0; got != tc.wantDeny {
				t.Fatalf("denied=%v want %v", session.denied, tc.wantDeny)
			}
			if tc.wantRelease && session.released[0] != held.MsgID {
				t.Fatalf("released %q want %q", session.released[0], held.MsgID)
			}
			if tc.wantDeny && session.denied[0] != held.MsgID {
				t.Fatalf("denied %q want %q", session.denied[0], held.MsgID)
			}
			// Asked once is asked: the question never reopens on its own, so
			// the person is not interrupted again by a message they chose not
			// to answer now.
			if _, waiting := state.nextHeldPeer(); waiting {
				t.Fatal("a message whose question was asked must not be asked again on its own")
			}
		})
	}
}

// heldPeerTestSession is the slice of Session askHeldPeerMessage talks to: the
// peer hold ports. Every other method belongs to a real session and is never
// reached here.
type heldPeerTestSession struct {
	Session
	released []string
	denied   []string
}

func (s *heldPeerTestSession) HeldPeerMessages(string) []process.HeldPeerMessage { return nil }

func (s *heldPeerTestSession) ReleasePeerMessage(msgID string) error {
	s.released = append(s.released, msgID)
	return nil
}

func (s *heldPeerTestSession) DenyPeerMessage(msgID string) error {
	s.denied = append(s.denied, msgID)
	return nil
}

// handOffReviewRequest is an exit-plan request with everything the two new
// rows need: a git-backed project with another model to hand to, and a
// previous review that can be continued.
func handOffReviewRequest(projectType string) turn.ToolApprovalRequest {
	return turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
		ProjectType:        projectType,
		HandOffAvailable:   true,
		PlanReviewModels: []turn.PlanReviewModelOption{
			{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true},
			{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash"},
		},
		PreviousPlanReview: &turn.PreviousPlanReview{
			PlanReviewAgain: turn.PlanReviewAgain{ReviewID: "plan-review:r1", AgentID: "task-r1", TaskID: "task-r1"},
			Model:           turn.PlanReviewModelOption{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash"},
		},
	}
}

// The exit-plan rows follow one order (owner 2026-11-10): agree-class → No →
// review-class. Coding and office differ only in their agree-class rows; the
// hand-off row sits with them, the again row with the reviews.
func TestExitPlanChoicesOrderHandOffAndAgain(t *testing.T) {
	coding := buildExitPlanChoices(handOffReviewRequest(""), 37)
	wantCoding := []string{
		"Yes, clear context (37% used) and proceed",
		"Yes, proceed",
		"Yes, hand off to another model",
		"No, keep planning",
		"Ask another model to review this plan",
		"Ask deepseek/deepseek-v4-flash to review it again",
	}
	if len(coding) != len(wantCoding) {
		t.Fatalf("coding choices=%d want %d: %+v", len(coding), len(wantCoding), coding)
	}
	for i, want := range wantCoding {
		if coding[i].label != want {
			t.Fatalf("coding choice %d label=%q want %q", i+1, coding[i].label, want)
		}
	}
	if !coding[2].isHandOff || coding[2].allowOnce {
		t.Fatalf("the hand-off row must open the picker, not commit: %+v", coding[2])
	}
	if !coding[5].isReviewAgain || coding[5].isPlanReview {
		t.Fatalf("the again row must not open the picker: %+v", coding[5])
	}

	office := buildExitPlanChoices(handOffReviewRequest("office"), 0)
	wantOffice := []string{
		"Yes, carry out the plan",
		"Yes, hand off to another model",
		"No, revise the plan",
		"Keep the plan only, don't carry it out",
		"Ask another model to review this plan",
		"Ask deepseek/deepseek-v4-flash to review it again",
	}
	if len(office) != len(wantOffice) {
		t.Fatalf("office choices=%d want %d: %+v", len(office), len(wantOffice), office)
	}
	for i, want := range wantOffice {
		if office[i].label != want {
			t.Fatalf("office choice %d label=%q want %q", i+1, office[i].label, want)
		}
	}

	// Only one of the two conditions: five rows, the absent one gone and No
	// staying after the agree-class rows that remain.
	noHandOff := handOffReviewRequest("")
	noHandOff.HandOffAvailable = false
	five := buildExitPlanChoices(noHandOff, 0)
	if len(five) != 5 || five[2].label != "No, keep planning" {
		t.Fatalf("no hand-off coding choices=%+v", five)
	}
	noAgain := handOffReviewRequest("")
	noAgain.PreviousPlanReview = nil
	five = buildExitPlanChoices(noAgain, 0)
	if len(five) != 5 || five[4].label != "Ask another model to review this plan" {
		t.Fatalf("no again coding choices=%+v", five)
	}
}

// Pressing 3 opens the hand-off picker: the question takes the verdict line,
// the same list the reviewer picker draws, and Enter approves the exit with
// the selected row — the current model included, though the cursor starts
// elsewhere. Esc goes back to the options on the same row.
func TestExitPlanOverlayPicksHandOffModel(t *testing.T) {
	req := handOffReviewRequest("")
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'3'})
	f.write([]byte{'\r'})
	f.write([]byte("j")) // deepseek/deepseek-v4-flash, already the first non-current
	f.write([]byte{'\r'})
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.HandOffModel == nil || decision.HandOffModel.ID != "llm_row2" {
		t.Fatalf("hand-off decision=%#v", decision)
	}
	rendered := out.String()
	for _, want := range []string{
		"Which model should carry out this plan? (Esc to go back)",
		"enter to hand off",
		"deepseek/deepseek-v4-flash",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("picker render missing %q:\n%s", want, rendered)
		}
	}

	// Esc from the picker returns to the options without deciding anything.
	var back strings.Builder
	f2 := newFakeRawSelector(t)
	f2.write([]byte{'3'})
	f2.write([]byte{'\r'})
	f2.write([]byte{0x1b}) // Esc
	f2.write([]byte{'\r'}) // still on the hand-off row: reopens the picker
	f2.write([]byte{0x1b}) // Esc again
	f2.write([]byte{'y'})  // the ordinary approve shortcut still works
	f2.close()
	overlay2 := newApprovalOverlay(context.Background(), &back, f2.rs, withServiceDecisions(req), nil)
	decision2, err := overlay2.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision2.Approved || decision2.ClearContext != true || decision2.HandOffModel != nil {
		t.Fatalf("after Esc the first row approves with clear-context and no hand-off: %#v", decision2)
	}
}

// The again row (6 with everything offered) decides nothing and opens no
// picker: it asks the engine to continue the previous review, which re-reads
// which review that is.
func TestExitPlanOverlayReviewAgainRow(t *testing.T) {
	req := handOffReviewRequest("")
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'6'})
	f.write([]byte{'\r'})
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.RequestPlanReviewAgain || decision.Approved || decision.RequestPlanReview != nil {
		t.Fatalf("again decision=%#v", decision)
	}
	rendered := out.String()
	if strings.Contains(rendered, "Which model should") {
		t.Fatalf("the again row must not open a picker:\n%s", rendered)
	}
}

// signInWaitPage is the page /connect prints while a device-code sign-in waits
// for the person in the browser: the address to open and the code to enter.
const signInWaitPage = "Open https://signin.volcengine.com/authorize/oauth/device and enter this code.\n\n27S2-9U93"

// signInWaitRenderer paints that page into a viewport renderer and returns the
// screen row the device code landed on, so a test drags over the code without
// hardcoding coordinates. Clipboard writes are stubbed: a release that ends a
// drag copies to the system clipboard, which a test must not touch.
func signInWaitRenderer(t *testing.T) (*Renderer, int) {
	t.Helper()
	prev := clipboardWriteText
	clipboardWriteText = func(context.Context, string) error { return nil }
	t.Cleanup(func() { clipboardWriteText = prev })
	r := newComposerRenderer(t, 80, 24)
	r.RenderFrame(Frame{Kind: FrameRaw, Content: signInWaitPage, Final: true})
	row := -1
	for i, line := range r.vpLastRender.lines {
		if strings.Contains(stripANSI(line), "27S2-9U93") {
			row = i
		}
	}
	if row < 0 {
		t.Fatalf("the sign-in page is not on screen:\n%s", strings.Join(r.vpLastRender.lines, "\n"))
	}
	return r, row
}

// sgrMouseReport builds one SGR mouse report with 1-based coordinates: button 0
// is a press, 32 a drag (button held), and a release ends with 'm'.
func sgrMouseReport(col, row, button int, press bool) []byte {
	term := "M"
	if !press {
		term = "m"
	}
	return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%s", button, col, row, term))
}

// sgrDrag is the gesture that selects a run of text: press at col, drag span
// cells right, release there.
func sgrDrag(col, row, span int) []byte {
	out := sgrMouseReport(col, row, 0, true)
	out = append(out, sgrMouseReport(col+span, row, 32, true)...)
	out = append(out, sgrMouseReport(col+span, row, 0, false)...)
	return out
}

// TestSignInWaitWithoutAnInputOwnerLosesTheDrag pins the reported defect: while
// a sign-in wait blocks the input loop, the shared reader decodes the mouse
// report but has nobody to hand it to, so a drag over the page selects nothing
// and copies nothing. The fix gives the wait its own input ownership; this case
// stays to keep that requirement visible — with no owner, nothing arrives.
func TestSignInWaitWithoutAnInputOwnerLosesTheDrag(t *testing.T) {
	r, row := signInWaitRenderer(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})

	// The main loop is blocked in the sign-in wait: nobody drains `events`.
	if _, err := pw.Write(sgrDrag(1, row+1, 9)); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case ev := <-events:
		t.Logf("the reader decoded the report (kind=%v) — stuck in the channel", ev.kind)
	case <-time.After(2 * time.Second):
		t.Fatal("the reader never decoded the mouse report")
	}
	if r.HasSelection() {
		t.Fatal("BUG NOT REPRODUCED: the renderer holds a selection")
	}
	if notice := copyNotice(r); notice != "" {
		t.Fatalf("BUG NOT REPRODUCED: the footer says %q", notice)
	}
}

// selectCopiedText is the text the renderer last copied, read under its lock.
func selectCopiedText(r *Renderer) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.selectCopied
}

// TestAwaitSignInSelectsAndCopiesThePageWhileTheFlowRuns is the fix itself:
// while the flow waits for the person in the browser, the wait owns the
// terminal, so a drag over the page /connect printed selects it and the release
// copies it — and a bare Esc is the person abandoning the sign-in.
func TestAwaitSignInSelectsAndCopiesThePageWhileTheFlowRuns(t *testing.T) {
	if !canGateTerminalReads {
		// The wait only owns the terminal where a read can be gated and the
		// flow's end observed beside it; elsewhere the sign-in is a plain
		// wait, with no selection to make.
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, row := signInWaitRenderer(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	rs := newRawSelector(pr, r)
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { result <- rs.AwaitSignIn(done) }()

	// The drag waits in the pipe until the wait reaches the fd, which is what a
	// terminal does with input that arrives while the reader is paused.
	if _, err := pw.Write(sgrDrag(1, row+1, 9)); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for !strings.Contains(selectCopiedText(r), "27S2-9U93") {
		select {
		case err := <-result:
			t.Fatalf("the wait ended before the release copied: err=%v notice=%q", err, copyNotice(r))
		case <-deadline:
			t.Fatalf("a drag over the device code copied nothing; screen:\n%s", strings.Join(r.vpLastRender.lines, "\n"))
		case <-time.After(10 * time.Millisecond):
		}
	}
	if notice := copyNotice(r); !strings.HasPrefix(notice, "copied ") {
		t.Fatalf("footer notice = %q, want the release's copy notice", notice)
	}
	if _, err := pw.Write([]byte{0x1b}); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("the wait returned %v, want ErrCancelled for a bare Esc", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the wait ignored Esc")
	}
}

// TestAwaitSignInEndsWhenTheFlowEndsWithoutAKey: the wait comes back the moment
// the flow ends — it watches the outcome, it does not park until a key arrives.
// The shared reader runs here, which is the real topology and the reason the
// pause is immediate.
func TestAwaitSignInEndsWhenTheFlowEndsWithoutAKey(t *testing.T) {
	r, _ := signInWaitRenderer(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Nobody drains the events channel: the input loop is blocked here, in the
	// wait, which is the whole point.
	_ = readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, testRawInputHistoryStore{})

	rs := newRawSelector(pr, r)
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { result <- rs.AwaitSignIn(done) }()

	done <- nil
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("the wait returned %v, want the flow's outcome", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the wait parked after the flow ended: it only came back for a key")
	}
}

// TestAwaitSignInFallsBackWhenTheInputIsOwned: another modal is mid-key, so the
// wait must not take the input from it, must not block, and must return the
// flow's outcome when it arrives.
func TestAwaitSignInFallsBackWhenTheInputIsOwned(t *testing.T) {
	r, _ := signInWaitRenderer(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	rs := newRawSelector(pr, r)
	// A modal that owns the terminal holds the input pause for its whole
	// lifetime; that depth is what says the terminal is taken.
	acquireInteractiveInputPause()
	taken := true
	release := func() {
		if taken {
			releaseInteractiveInputPause()
			taken = false
		}
	}
	defer release()

	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { result <- rs.AwaitSignIn(done) }()

	done <- nil
	select {
	case err := <-result:
		release()
		if err != nil {
			t.Fatalf("the wait returned %v, want the flow's outcome", err)
		}
	case <-time.After(time.Second):
		release()
		t.Fatal("the wait took the input from a modal that was reading it")
	}
	if depth := interactiveInputPauseDepth.Load(); depth != 0 {
		t.Fatalf("pause depth = %d, want the wait to leave the input alone", depth)
	}
}

// TestAwaitSignInFallsBackWithoutAViewport: the onboarding's own pages and piped
// stdin draw no viewport, so there is no selection to serve and the wait is the
// plain wait it always was.
func TestAwaitSignInFallsBackWithoutAViewport(t *testing.T) {
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()

	rs := newRawSelector(pr, nil)
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { result <- rs.AwaitSignIn(done) }()

	done <- nil
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("the wait returned %v, want the flow's outcome", err)
		}
	case <-time.After(time.Second):
		t.Fatal("the wait did not fall back to the plain wait")
	}
	if depth := interactiveInputPauseDepth.Load(); depth != 0 {
		t.Fatalf("pause depth = %d, want no ownership without a viewport", depth)
	}
}

// TestAwaitSignInReportsAReadError: a terminal that has gone away is reported
// instead of parking the whole setup on it.
func TestAwaitSignInReportsAReadError(t *testing.T) {
	if !canGateTerminalReads {
		// The wait does not read the terminal here: it blocks on the flow's
		// own outcome channel, so a dead fd is not its error to report.
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r, _ := signInWaitRenderer(t)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()

	rs := newRawSelector(pr, r)
	done := make(chan error, 1)
	result := make(chan error, 1)
	go func() { result <- rs.AwaitSignIn(done) }()

	// The other end is gone: every read now reports EOF.
	if err := pw.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("the wait returned no error after the terminal closed")
		}
		if !strings.Contains(err.Error(), "sign-in wait") {
			t.Fatalf("error = %v, want it to name the wait", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait parked on a terminal that cannot deliver input")
	}
}

// effortPlanReviewRequest is the exit-plan request whose picker offers rows with
// thinking levels: the first non-current row carries a configured level, a
// second row offers levels but configures none, and a third offers none at all —
// that row keeps the one-step pick it has always had.
func effortPlanReviewRequest(t *testing.T) turn.ToolApprovalRequest {
	t.Helper()
	req := handOffReviewRequest("")
	req.PreviousPlanReview = nil
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true},
		{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash",
			Efforts: []string{"none", "low", "medium", "high", "xhigh"}, DefaultEffort: "low"},
		{ID: "llm_row3", Provider: "anthropic", Model: "claude-opus-4-1",
			Efforts: []string{"low", "medium"}},
		{ID: "llm_row4", Provider: "openai", Model: "gpt-5.1"},
	}
	return req
}

// openEffortScreen puts an overlay on the picker's second screen for the row the
// list opens on (or the purpose asked for), without going through the keyboard.
func openEffortScreen(t *testing.T, req turn.ToolApprovalRequest, purpose planPickerPurpose) *approvalOverlay {
	t.Helper()
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanPickerMode(purpose)
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter}); done {
		t.Fatal("picking a row that offers levels must open the second screen, not decide")
	}
	if !overlay.planEffortPicking {
		t.Fatalf("second screen did not open: %#v", overlay.planReviewPicking)
	}
	return overlay
}

func effortScreenLines(t *testing.T, overlay *approvalOverlay, width int) []string {
	t.Helper()
	rendered, _ := overlay.buildApprovalContent(width)
	lines := make([]string, len(rendered))
	for i, line := range rendered {
		lines[i] = stripANSI(line)
	}
	return lines
}

func indexOfLine(lines []string, want string) int {
	for i, line := range lines {
		if line == want {
			return i
		}
	}
	return -1
}

// Choosing a row that offers levels asks which one on a second screen, opening
// on the level the row is configured with: confirming there submits that level,
// so a user who does not touch the list still pins a concrete level rather than
// leaving the choice implicit.
func TestExitPlanEffortPickerOpensOnTheRowsDefault(t *testing.T) {
	decision, err := runOverlayWithKeys(t, effortPlanReviewRequest(t), []byte{'m', '\r', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a review request, got %#v", decision)
	}
	if got := decision.RequestPlanReview.ID; got != "llm_row2" {
		t.Fatalf("row=%q, want the row the list opened on", got)
	}
	if decision.Effort != "low" {
		t.Fatalf("effort=%q, want the level the row is configured with", decision.Effort)
	}
}

// The second screen asks its question naming the model, keeps air between the
// question and the levels, lists them in the one order every picker draws, shows
// each as the wire value alone, and confirms with the level the cursor is on.
func TestExitPlanEffortPickerConfirmsWithThePickedLevel(t *testing.T) {
	req := effortPlanReviewRequest(t)
	overlay := openEffortScreen(t, req, pickReview)
	lines := effortScreenLines(t, overlay, 120)
	joined := strings.Join(lines, "\n")
	for _, want := range []string{
		"Which reasoning effort should deepseek/deepseek-v4-flash use? (Esc to go back)",
		"> low",
		"  none",
		"  xhigh",
		"esc to go back enter to confirm",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("second screen missing %q:\n%s", want, joined)
		}
	}
	// Air between the question and the first level (owner feedback F).
	question := indexOfLine(lines, "Which reasoning effort should deepseek/deepseek-v4-flash use? (Esc to go back)")
	if question < 0 {
		t.Fatalf("question row missing:\n%s", joined)
	}
	if lines[question+1] != "" {
		t.Fatalf("no blank line under the question:\n%s", joined)
	}
	if strings.TrimSpace(lines[question+2]) != "none" {
		t.Fatalf("first level = %q, want the list in the one fixed order", lines[question+2])
	}
	if strings.TrimSpace(lines[question+3]) != "> low" {
		t.Fatalf("cursor row = %q, want the configured level, named by its wire value", lines[question+3])
	}

	// One step down picks the next level up.
	decision, done := overlay.handlePlanEffortKey(parsedKey{kind: rawKeyDown})
	if done {
		t.Fatalf("moving the cursor must not decide: %#v", decision)
	}
	decision, done = overlay.handlePlanEffortKey(parsedKey{kind: rawKeyEnter})
	if !done {
		t.Fatal("Enter on the second screen must decide")
	}
	if decision.RequestPlanReview == nil || decision.RequestPlanReview.ID != "llm_row2" {
		t.Fatalf("decision=%#v, want a review request for the row the second screen is about", decision)
	}
	if decision.Effort != "medium" {
		t.Fatalf("effort=%q, want the level the cursor was on", decision.Effort)
	}
}

// A row that configures no level opens on the level nearest to medium — the one
// rule every surface shares (owner 2026-12-03: 默认选中默认值即可). There is no bare
// 「Default」 entry to take, and nothing marks the row's own level.
func TestExitPlanEffortPickerOpensOnTheNearestToMediumForARowWithoutOne(t *testing.T) {
	req := effortPlanReviewRequest(t)
	req.PlanReviewModels[2].Efforts = []string{"low", "high"}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanPickerMode(pickReview)
	overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown}) // onto llm_row3: levels, no configured one
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter}); done {
		t.Fatal("a row with levels must open the second screen")
	}
	lines := effortScreenLines(t, overlay, 120)
	joined := strings.Join(lines, "\n")
	question := indexOfLine(lines, "Which reasoning effort should anthropic/claude-opus-4-1 use? (Esc to go back)")
	if question < 0 {
		t.Fatalf("question row missing:\n%s", joined)
	}
	if got := strings.TrimSpace(lines[question+3]); got != "> high" {
		t.Fatalf("cursor row = %q, want the level nearest to medium", got)
	}
	if strings.Contains(strings.ToLower(joined), "default") {
		t.Fatalf("the screen still offers a default entry:\n%s", joined)
	}
	if strings.Contains(joined, "⚙") {
		t.Fatalf("the screen still marks the row's own level:\n%s", joined)
	}
	decision, done := overlay.handlePlanEffortKey(parsedKey{kind: rawKeyEnter})
	if !done || decision.Effort != "high" {
		t.Fatalf("decision=%#v, want the level the cursor opened on", decision)
	}
	if decision.RequestPlanReview == nil || decision.RequestPlanReview.ID != "llm_row3" {
		t.Fatalf("decision=%#v, want the review of the row the second screen is about", decision)
	}
}

// Esc on the second screen goes back one step, not out of the picker: the model
// list, its cursor and its filter are exactly as they were, a second Esc leaves
// the picker without a request, and the approval is still there to answer.
func TestExitPlanEffortPickerEscReturnsToTheModelList(t *testing.T) {
	req := effortPlanReviewRequest(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanPickerMode(pickReview)
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter}); done {
		t.Fatal("a row with levels must open the second screen")
	}
	if _, done := overlay.handlePlanEffortKey(parsedKey{kind: rawKeyEscape}); done {
		t.Fatal("Esc on the second screen must not decide anything")
	}
	if overlay.planEffortPicking {
		t.Fatal("Esc must close the second screen")
	}
	if !overlay.planReviewPicking {
		t.Fatal("Esc must leave the model list open, not the picker")
	}
	if got := overlay.planReviewVisible()[overlay.planReviewCursor].ID; got != "llm_row2" {
		t.Fatalf("cursor row=%q after Esc, want the row the user picked", got)
	}
	lines := effortScreenLines(t, overlay, 120)
	if !strings.Contains(strings.Join(lines, "\n"), "Which model should review this plan? (Esc to go back)") {
		t.Fatalf("back on the model list must show its question:\n%s", strings.Join(lines, "\n"))
	}
	// The second Esc leaves the picker for the verdict rows: nothing decided.
	if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEscape}); done {
		t.Fatal("leaving the picker must not decide anything")
	}
	if overlay.planReviewPicking {
		t.Fatal("the picker must be closed")
	}
}

// Re-entering the draft row's second screen after Esc opens on the same level,
// so backing out and back in does not silently move the choice.
func TestExitPlanEffortPickerReopensOnTheSameLevel(t *testing.T) {
	req := effortPlanReviewRequest(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanPickerMode(pickReview)
	overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter})
	overlay.handlePlanEffortKey(parsedKey{kind: rawKeyDown})
	overlay.handlePlanEffortKey(parsedKey{kind: rawKeyEscape})
	overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter})
	if got := overlay.planEffortOptions[overlay.planEffortCursor]; got != "low" {
		t.Fatalf("reopened on %q, want the row's configured level", got)
	}
}

// The picker opens on the reviewer the install configured — the offer carrying
// Preferred — not on the first row that is not in force, for both purposes
// (plan 320). The mark is a starting point, not the choice: ↓ still moves and
// Enter records the row the user moved to.
func TestExitPlanPickerOpensOnTheConfiguredReviewer(t *testing.T) {
	req := effortPlanReviewRequest(t)
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true},
		{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash"},
		// The configured reviewer, third in the list: only the mark can put
		// the cursor here.
		{ID: "llm_row3", Provider: "openai", Model: "gpt-5.1", Preferred: true},
		{ID: "llm_row4", Provider: "anthropic", Model: "claude-opus-4-1"},
	}
	cases := []struct {
		name    string
		purpose planPickerPurpose
		review  bool
	}{
		{name: "review", purpose: pickReview, review: true},
		{name: "hand-off", purpose: pickHandOff},
	}
	for _, tc := range cases {
		overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
		overlay.enterPlanPickerMode(tc.purpose)
		if got := overlay.planReviewVisible()[overlay.planReviewCursor].ID; got != "llm_row3" {
			t.Fatalf("%s: cursor row = %q, want the configured reviewer", tc.name, got)
		}
		overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown})
		decision, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter})
		if !done {
			t.Fatalf("%s: Enter on a row without levels must decide", tc.name)
		}
		if tc.review {
			if decision.RequestPlanReview == nil || decision.RequestPlanReview.ID != "llm_row4" {
				t.Fatalf("%s: decision=%#v, want the review of the row the user moved to", tc.name, decision)
			}
			continue
		}
		if decision.HandOffModel == nil || decision.HandOffModel.ID != "llm_row4" {
			t.Fatalf("%s: decision=%#v, want the hand-off to the row the user moved to", tc.name, decision)
		}
	}
}

// A configured reviewer that is also the model in force is still where the list
// opens: the install named it, and the current model is a legitimate reviewer.
// Without a mark the list keeps opening on the first row that is not in force.
func TestExitPlanPickerOpensOnTheConfiguredReviewerEvenWhenItIsInForce(t *testing.T) {
	req := effortPlanReviewRequest(t)
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true, Preferred: true},
		{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash"},
	}
	decision, err := runOverlayWithKeys(t, req, []byte{'m', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil || decision.RequestPlanReview.ID != "llm_row1" {
		t.Fatalf("decision=%#v, want the review of the configured reviewer", decision)
	}

	// The same list with nothing configured: the old opening row, unchanged.
	plain := effortPlanReviewRequest(t)
	plain.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true},
		{ID: "llm_row2", Provider: "deepseek", Model: "deepseek-v4-flash"},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, plain, nil)
	overlay.enterPlanReviewMode()
	if got := overlay.planReviewVisible()[overlay.planReviewCursor].ID; got != "llm_row2" {
		t.Fatalf("cursor row = %q, want the first row that is not in force", got)
	}
}

// A row that offers no levels keeps the one-step pick: Enter on the model list
// decides, with the empty level that leaves the row in charge. This is the 283
// behaviour the second screen must not take away.
func TestExitPlanPickerSkipsEffortStepWhenTheRowHasNoLevels(t *testing.T) {
	// The list opens on the first row that is not the conversation's own, so
	// this fixture puts the row without levels there.
	req := effortPlanReviewRequest(t)
	req.PlanReviewModels = []turn.PlanReviewModelOption{
		{ID: "llm_row1", Provider: "zhipuai", Model: "glm-5.3", Current: true},
		{ID: "llm_row4", Provider: "openai", Model: "gpt-5.1"},
	}
	decision, err := runOverlayWithKeys(t, req, []byte{'m', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.RequestPlanReview == nil {
		t.Fatalf("expected a review request, got %#v", decision)
	}
	if decision.RequestPlanReview.ID != "llm_row4" {
		t.Fatalf("row=%q, want the row without levels", decision.RequestPlanReview.ID)
	}
	if decision.Effort != "" {
		t.Fatalf("effort=%q, want none — the row offers no level", decision.Effort)
	}

	// The same through the hand-off row: the second screen belongs to both
	// purposes, and a row without levels decides on Enter there too.
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, effortPlanReviewRequest(t), nil)
	overlay.enterHandOffMode()
	for overlay.planReviewVisible()[overlay.planReviewCursor].ID != "llm_row4" {
		if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown}); done {
			t.Fatal("moving through the list must not decide")
		}
	}
	decision, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter})
	if !done || !decision.Approved || decision.HandOffModel == nil || decision.HandOffModel.ID != "llm_row4" {
		t.Fatalf("decision=%#v, want the hand-off to the row without levels", decision)
	}
	if decision.Effort != "" {
		t.Fatalf("effort=%q, want none", decision.Effort)
	}
}

// The hand-off row's second screen is the review row's, and its decision is the
// approval: the hand-off names the executor and carries the level picked.
func TestExitPlanEffortPickerHandsOffAtThePickedLevel(t *testing.T) {
	decision, err := runOverlayWithKeys(t, effortPlanReviewRequest(t), []byte{'3', '\r', '\r', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.HandOffModel == nil || decision.HandOffModel.ID != "llm_row2" {
		t.Fatalf("decision=%#v, want the hand-off to the row the list opened on", decision)
	}
	if decision.Effort != "low" {
		t.Fatalf("effort=%q, want the level the row is configured with", decision.Effort)
	}
}

// Air, in the places the owner asked for it, one line each: between the second
// screen's question and the levels it offers (review, hand-off and the row with
// no configured level all share that branch), and between the first screen's
// question and its filter bar.
func TestExitPlanEffortPickerLeavesAirBelowTheQuestion(t *testing.T) {
	cases := []struct {
		name     string
		req      turn.ToolApprovalRequest
		purpose  planPickerPurpose
		down     int
		question string
	}{
		{name: "review", req: effortPlanReviewRequest(t), purpose: pickReview,
			question: "Which reasoning effort should deepseek/deepseek-v4-flash use? (Esc to go back)"},
		{name: "hand-off", req: effortPlanReviewRequest(t), purpose: pickHandOff,
			question: "Which reasoning effort should deepseek/deepseek-v4-flash use? (Esc to go back)"},
		{name: "no configured level", req: effortPlanReviewRequest(t), purpose: pickReview, down: 1,
			question: "Which reasoning effort should anthropic/claude-opus-4-1 use? (Esc to go back)"},
	}
	for _, tc := range cases {
		overlay := newApprovalOverlay(context.Background(), io.Discard, nil, tc.req, nil)
		overlay.enterPlanPickerMode(tc.purpose)
		for i := 0; i < tc.down; i++ {
			overlay.handlePlanReviewKey(parsedKey{kind: rawKeyDown})
		}
		if _, done := overlay.handlePlanReviewKey(parsedKey{kind: rawKeyEnter}); done {
			t.Fatalf("%s: a row with levels must open the second screen", tc.name)
		}
		lines := effortScreenLines(t, overlay, 120)
		at := indexOfLine(lines, tc.question)
		if at < 0 {
			t.Fatalf("%s: question row missing:\n%s", tc.name, strings.Join(lines, "\n"))
		}
		if lines[at+1] != "" {
			t.Fatalf("%s: line under the question = %q, want blank", tc.name, lines[at+1])
		}
		if lines[at+2] == "" {
			t.Fatalf("%s: a second blank line under the question is one too many:\n%s", tc.name, strings.Join(lines, "\n"))
		}
		if !strings.HasPrefix(strings.TrimSpace(lines[at+2]), "> ") && !strings.HasPrefix(strings.TrimSpace(lines[at+2]), "none") &&
			strings.Contains(lines[at+2], "reasoning effort") {
			t.Fatalf("%s: the row under the air = %q, want a level", tc.name, lines[at+2])
		}
	}
}

// The first screen keeps the shape the source has: one question, then one blank
// line of air, then the filter bar's padded row / text row / padded row, then one
// blank line before the list it narrows.
func TestExitPlanPickerLeavesAirAboveTheFilterBar(t *testing.T) {
	req := handOffReviewRequest("")
	req.PreviousPlanReview = nil
	req.PlanReviewModels = nil
	for i := 0; i < pickerFilterMinRows+2; i++ {
		req.PlanReviewModels = append(req.PlanReviewModels, turn.PlanReviewModelOption{
			ID: "row-" + strconv.Itoa(i), Provider: "openai", Model: "gpt-5.1",
			Endpoint: "http://one.test/v1", EndpointTail: "/v1",
		})
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	overlay.enterPlanReviewMode()
	lines := effortScreenLines(t, overlay, 120)

	question := indexOfLine(lines, "Which model should review this plan? (Esc to go back)")
	if question < 0 {
		t.Fatalf("question row missing:\n%s", strings.Join(lines, "\n"))
	}
	if lines[question+1] != "" {
		t.Fatalf("line under the question = %q, want blank", lines[question+1])
	}
	// The three bar rows: a padded row, the field's text, another padded row.
	if got := strings.TrimSpace(lines[question+2]); got != "" {
		t.Fatalf("filter pad row = %q, want padding", lines[question+2])
	}
	if !strings.Contains(lines[question+3], "Type to filter") {
		t.Fatalf("filter row = %q, want the field", lines[question+3])
	}
	if lines[question+4] != "" && strings.TrimSpace(lines[question+4]) != "" {
		t.Fatalf("filter trailing pad = %q, want padding", lines[question+4])
	}
	if lines[question+5] != "" {
		t.Fatalf("line under the bar = %q, want the one blank line before the list", lines[question+5])
	}
	if strings.TrimSpace(lines[question+6]) == "" {
		t.Fatalf("a second blank under the bar is one too many:\n%s", strings.Join(lines, "\n"))
	}
}

// --- /connect panels (plan 312) ---

// connectPanelBox is one running /connect panel as a test drives it: the keys
// typed into the terminal it owns and the renderer its page is painted on.
type connectPanelBox struct {
	sel  *rawSelector
	keys *os.File
	r    *Renderer
}

func newConnectPanelBox(t *testing.T, width, height int) *connectPanelBox {
	t.Helper()
	// The panel owns the terminal while it runs, and a platform whose reads
	// cannot be gated has no way to take it from the reader: there the
	// panel is not offered at all. The cases below wait for a page that never
	// comes, so they skip rather than spend their timeout on it.
	if !canGateTerminalReads {
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	r := newComposerRenderer(t, width, height)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		pr.Close()
		pw.Close()
	})
	return &connectPanelBox{sel: newRawSelector(pr, r), keys: pw, r: r}
}

func (b *connectPanelBox) typeKeys(t *testing.T, keys string) {
	t.Helper()
	if _, err := b.keys.WriteString(keys); err != nil {
		t.Fatalf("type %q: %v", keys, err)
	}
}

// connectPanelResult is what one panel run answered.
type connectPanelResult struct {
	handled bool
	err     error
}

// start runs the panel in the background, so the test types into it while it
// owns the terminal.
func (b *connectPanelBox) start(ctx context.Context, page func() ConnectPanelPage,
	done <-chan error, submit func(context.Context, string) error) <-chan connectPanelResult {
	result := make(chan connectPanelResult, 1)
	go func() {
		handled, err := b.sel.TryRunConnectPanel(ctx, page, done, submit)
		result <- connectPanelResult{handled: handled, err: err}
	}()
	return result
}

// finish reads the panel's own answer within a deadline.
func finishConnectPanel(t *testing.T, result <-chan connectPanelResult) connectPanelResult {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the connect panel never returned")
		return connectPanelResult{}
	}
}

// paintedPanel carries needle and is the overlay area's plain text.
func paintedPanel(t *testing.T, r *Renderer, needle string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.mu.Lock()
		var b strings.Builder
		on := r.overlayPanel != nil
		for _, line := range r.vpLastComposer.lines {
			b.WriteString(stripAnsi(line))
			b.WriteByte('\n')
		}
		r.mu.Unlock()
		if !on {
			if time.Now().After(deadline) {
				t.Fatalf("no panel is on screen; the overlay area shows nothing (waiting for %q)", needle)
			}
			time.Sleep(10 * time.Millisecond)
			continue
		}
		text := b.String()
		if strings.Contains(text, needle) || time.Now().After(deadline) {
			if !strings.Contains(text, needle) {
				t.Fatalf("the panel never showed %q:\n%s", needle, text)
			}
			return text
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// panelCellOf returns the screen cell of needle as the renderer itself resolves
// a press: against the screen it recorded for this moment, not against a row
// count a test guessed, because a panel opening changes how many rows the
// transcript keeps.
func panelCellOf(t *testing.T, r *Renderer, needle string, offset int) (col, row int) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.screenAtLocked(time.Now())
	for row = 0; row < s.bodyHeight+len(s.composer.lines); row++ {
		plain := stripAnsi(s.lineAt(row))
		idx := strings.Index(plain, needle)
		if idx < 0 {
			continue
		}
		head := []rune(needle)
		if offset > len(head) {
			offset = len(head)
		}
		col = displayLineWidth(plain[:idx]) + displayLineWidth(string(head[:offset]))
		return col, row
	}
	t.Fatalf("the panel does not show %q on the screen a press resolves against", needle)
	return 0, 0
}

// waitForUntil waits until cond holds.
func waitForUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func devicePage(body string) ConnectPanelPage {
	return ConnectPanelPage{
		Title: "Sign in with OpenCode",
		Body:  body,
		Hint:  "enter when signed in esc to cancel",
	}
}

// transcriptBefore is a conversation the panel must leave exactly as it is.
func transcriptBefore(t *testing.T, r *Renderer, draft string) string {
	t.Helper()
	r.RenderFrame(Frame{Kind: FrameUser, Content: "what is on the screen before /connect", Final: true})
	r.RenderComposerState(ComposerRenderState{Text: draft, Cursor: intPtr(len([]rune(draft)))})
	before := strings.Join(r.vpLastRender.lines, "\n") + "\n---\n" + strings.Join(r.vpLastComposer.lines, "\n")
	return before
}

func intPtr(i int) *int { return &i }

// The sign-in page is the panel's, and the conversation it was opened over is
// untouched: no page, no code and no fetch line goes into the transcript while
// the person works in another window.
func TestConnectPanelShowsThePageAndLeavesTheTranscript(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	before := transcriptBefore(t, box.r, "a draft I was typing")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	page := func() ConnectPanelPage {
		return devicePage("Opening your browser…\n\nIf it did not open, visit: https://opencode.ai/auth\n\nCode:  QK7M-2PLX")
	}
	result := box.start(ctx, page, done, nil)

	text := paintedPanel(t, box.r, "QK7M-2PLX")
	for _, want := range []string{"Sign in with OpenCode", "https://opencode.ai/auth", "Code: QK7M-2PLX", "enter when signed in esc to cancel"} {
		if !strings.Contains(text, want) {
			t.Fatalf("panel = %q, want it to carry %q", text, want)
		}
	}
	after := strings.Join(box.r.vpLastRender.lines, "\n") + "\n---\n" + strings.Join(box.r.vpLastComposer.lines, "\n")
	if strings.Count(after, "what is on the screen before /connect") != 1 {
		t.Fatalf("the conversation above the panel changed:\n%s", after)
	}
	if strings.Contains(strings.SplitN(after, "\n---\n", 2)[0], "QK7M-2PLX") {
		t.Fatalf("the code reached the transcript:\n%s", after)
	}
	if draftKept := box.r.composerState.Text; draftKept != "a draft I was typing" {
		t.Fatalf("composer draft = %q, want it untouched", draftKept)
	}
	if before == after {
		t.Fatal("the panel painted nothing at all")
	}
	// The flow's own outcome ends the page; no key is needed.
	done <- errors.New("the console said no")
	got := finishConnectPanel(t, result)
	if !got.handled || got.err == nil || got.err.Error() != "the console said no" {
		t.Fatalf("panel = %+v, want the flow's own error", got)
	}
	if text := box.r.overlayPanel; text != nil {
		t.Fatal("the panel was left on screen after it ended")
	}
}

// The code on the page is the panel's text, so a drag over it selects and copies
// it exactly as transcript text does — and a repaint on the next tick keeps the
// page it copied from.
func TestConnectPanelCopiesTheCodeWhileTheFlowRuns(t *testing.T) {
	prevClipboard := clipboardWriteText
	clipboardWriteText = func(context.Context, string) error { return nil }
	t.Cleanup(func() { clipboardWriteText = prevClipboard })

	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	// The stage's words are read by the panel's goroutine and rewritten by the
	// test, so they travel through an atomic value.
	var body atomic.Value
	body.Store("If it did not open, visit: https://opencode.ai/auth\n\nCode: QK7M-2PLX")
	result := box.start(ctx, func() ConnectPanelPage { return devicePage(body.Load().(string)) }, done, nil)
	paintedPanel(t, box.r, "QK7M-2PLX")

	col, row := panelCellOf(t, box.r, "QK7M-2PLX", 0)
	// sgrDrag builds 1-based reports, as a terminal sends them.
	if _, err := box.keys.Write(sgrDrag(col+1, row+1, len("QK7M-2PLX"))); err != nil {
		t.Fatalf("write drag: %v", err)
	}
	waitForUntil(t, "the release to copy the code", func() bool {
		return strings.Contains(selectCopiedText(box.r), "QK7M-2PLX")
	})
	if notice := copyNotice(box.r); !strings.HasPrefix(notice, "copied ") {
		t.Fatalf("footer notice = %q, want the release's copy notice", notice)
	}
	// A tick that changes nothing on an unchanged page must not disturb it, and
	// a changed one must repaint — the countdown case.
	body.Store(body.Load().(string) + "\n\nWaiting for you to confirm in the browser expires in 9:41")
	paintedPanel(t, box.r, "expires in 9:41")
	if text := paintedPanel(t, box.r, "QK7M-2PLX"); !strings.Contains(text, "Code: QK7M-2PLX") {
		t.Fatalf("panel = %q, want the page still showing the code", text)
	}
	box.typeKeys(t, "\x1b")
	if got := finishConnectPanel(t, result); !errors.Is(got.err, ErrCancelled) {
		t.Fatalf("panel = %+v, want ErrCancelled for a bare Esc", got)
	}
	if depth := interactiveInputPauseDepth.Load(); depth != 0 {
		t.Fatalf("input pause depth = %d, want the terminal handed back", depth)
	}
}

// A page with no field cannot be confirmed from here: Enter is never what says
// the sign-in worked, so the flow's own outcome stays the only end.
func TestConnectPanelEnterDoesNotConfirmAPageWithoutAField(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var submits atomic.Int64
	result := box.start(ctx, func() ConnectPanelPage { return devicePage("Code: QK7M-2PLX") }, done,
		func(context.Context, string) error { submits.Add(1); return nil })
	paintedPanel(t, box.r, "QK7M-2PLX")
	box.typeKeys(t, "\r\r\r")
	// Enter must not end the panel: it is still painted a tick later...
	time.Sleep(150 * time.Millisecond)
	if got := submits.Load(); got != 0 {
		t.Fatalf("submits = %d, want none from a page with no field", got)
	}
	paintedPanel(t, box.r, "QK7M-2PLX")
	done <- nil
	if got := finishConnectPanel(t, result); got.err != nil {
		t.Fatalf("panel = %+v, want the flow's own success", got)
	}
}

// The callback field is the panel's, and everything a person does in it — typing,
// the arrows, backspace, delete, a selection, a paste, a wide character — lands
// in one text the flow is handed once.
func TestConnectPanelEditsTheCallbackField(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	submitted := make(chan string, 1)
	page := func() ConnectPanelPage {
		return ConnectPanelPage{
			Title:      "Sign in with ChatGPT",
			Body:       "Open this URL on any device: https://auth.openai.com/authorize?state=synthetic\n\nSign in, then paste the address your browser ended on.",
			Hint:       "enter to submit esc to cancel",
			InputLabel: "Paste callback URL",
		}
	}
	result := box.start(ctx, page, done, func(_ context.Context, pasted string) error {
		submitted <- pasted
		return nil
	})
	paintedPanel(t, box.r, "Paste callback URL")

	box.typeKeys(t, "http://127.0.0.1:9/cb?code=ab界c")
	// The arrows and the deletions act at the caret, the way the plain Input
	// pages do: one rune back, delete forward, then space and paste the rest.
	box.typeKeys(t, "\x1b[D\x7f")           // left, backspace
	box.typeKeys(t, "\x1b[3~")              // delete
	box.typeKeys(t, "X")                    // typed at the caret
	box.typeKeys(t, "\x1b[200~YZ\x1b[201~") // bracketed paste
	paintedPanel(t, box.r, "Paste callback URL")
	box.typeKeys(t, "\r")

	var got string
	select {
	case got = <-submitted:
	case <-time.After(5 * time.Second):
		t.Fatalf("the panel never submitted; it shows:\n%s", paintedPanel(t, box.r, "Paste callback URL"))
	}
	// The typed text lost its last rune to the backspace and its next one to the
	// delete, and took X plus the pasted YZ before the Enter.
	const want = "http://127.0.0.1:9/cb?code=abXYZ"
	if got != want {
		t.Fatalf("submitted %q, want %q", got, want)
	}
	if text := paintedPanel(t, box.r, "Paste callback URL"); strings.Contains(text, "That callback") {
		t.Fatalf("panel = %q, want no rejection of an accepted address", text)
	}
	done <- nil
	if got := finishConnectPanel(t, result); got.err != nil {
		t.Fatalf("panel = %+v", got)
	}
}

// A rejected paste leaves the field editable and says one safe line: the flow's
// own error can quote the address, which carries a short-lived authorization
// code, so it never reaches the panel.
func TestConnectPanelRejectionKeepsTheFieldAndHidesTheError(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var attempts atomic.Int64
	page := func() ConnectPanelPage {
		return ConnectPanelPage{
			Title:      "Sign in with ChatGPT",
			Body:       "https://auth.openai.com/authorize?state=synthetic",
			Hint:       "enter to submit esc to cancel",
			InputLabel: "Paste callback URL",
		}
	}
	result := box.start(ctx, page, done, func(_ context.Context, pasted string) error {
		if attempts.Add(1) == 1 {
			return errors.New("that address did not belong: code=synthetic-secret")
		}
		return nil
	})
	paintedPanel(t, box.r, "Paste callback URL")
	box.typeKeys(t, "http://127.0.0.1:9/cb?code=synthetic-secret\r")
	text := paintedPanel(t, box.r, "That callback was not accepted")
	if strings.Contains(text, "did not belong") {
		t.Fatalf("panel = %q, want the flow's error text kept out of it", text)
	}
	// Still editable: the corrected address replaces what was typed.
	box.typeKeys(t, "\x15")
	for range "http://127.0.0.1:9/cb?code=synthetic-secret" {
		box.typeKeys(t, "\x7f")
	}
	box.typeKeys(t, "http://127.0.0.1:9/cb?code=synthetic-next\r")
	waitForUntil(t, "the corrected address to be accepted", func() bool {
		r := box.r
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.overlayPanel != nil && r.overlayPanel.field == nil
	})
	if got := attempts.Load(); got != 2 {
		t.Fatalf("submits = %d, want the rejected one and its correction", got)
	}
	done <- nil
	if got := finishConnectPanel(t, result); got.err != nil {
		t.Fatalf("panel = %+v", got)
	}
}

// Esc and the caller's context are the two ways a person leaves; both release
// the terminal, and a submit still in flight is cancelled rather than left to
// finish into a panel that is gone.
func TestConnectPanelEscapeAndContextReleaseTheStage(t *testing.T) {
	for _, tc := range []struct {
		name  string
		leave func(box *connectPanelBox, cancel context.CancelFunc, t *testing.T)
		want  func(err error) bool
	}{
		{"escape", func(box *connectPanelBox, _ context.CancelFunc, t *testing.T) { box.typeKeys(t, "\x1b") }, func(err error) bool { return errors.Is(err, ErrCancelled) }},
		{"context", func(_ *connectPanelBox, cancel context.CancelFunc, _ *testing.T) { cancel() }, func(err error) bool { return errors.Is(err, context.Canceled) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			box := newConnectPanelBox(t, 100, 40)
			transcriptBefore(t, box.r, "")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			started := make(chan struct{}, 1)
			submitted := make(chan error, 1)
			page := func() ConnectPanelPage {
				return ConnectPanelPage{
					Title:      "Sign in with ChatGPT",
					Body:       "https://auth.openai.com/authorize?state=synthetic",
					Hint:       "enter to submit esc to cancel",
					InputLabel: "Paste callback URL",
				}
			}
			result := box.start(ctx, page, done, func(ctx context.Context, _ string) error {
				started <- struct{}{}
				<-ctx.Done() // a submit the flow has not answered yet
				submitted <- ctx.Err()
				return ctx.Err()
			})
			paintedPanel(t, box.r, "Paste callback URL")
			box.typeKeys(t, "http://127.0.0.1:9/cb?code=synthetic\r")
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("the panel never handed the address to the flow")
			}
			tc.leave(box, cancel, t)
			got := finishConnectPanel(t, result)
			if !got.handled || !tc.want(got.err) {
				t.Fatalf("panel = %+v, want the person's own end", got)
			}
			select {
			case err := <-submitted:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("submit ended with %v, want its context cancelled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the submit in flight was left running after the panel closed")
			}
			if depth := interactiveInputPauseDepth.Load(); depth != 0 {
				t.Fatalf("input pause depth = %d, want the terminal handed back", depth)
			}
		})
	}
}

// Enter while a submit is in flight does not start another one: the panel keeps
// one submission at a time, and the second Enter waits for the answer.
func TestConnectPanelSubmitsOnceWhileItIsInFlight(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	var calls atomic.Int64
	release := make(chan struct{})
	result := box.start(ctx, func() ConnectPanelPage {
		return ConnectPanelPage{Title: "Sign in with ChatGPT", Hint: "enter to submit esc to cancel", InputLabel: "Paste callback URL"}
	}, done, func(context.Context, string) error {
		calls.Add(1)
		<-release
		return nil
	})
	paintedPanel(t, box.r, "Paste callback URL")
	box.typeKeys(t, "http://127.0.0.1:9/cb?code=synthetic\r\r\r")
	time.Sleep(100 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("submits = %d, want one at a time", got)
	}
	close(release)
	waitForUntil(t, "the accepted submit to clear the field", func() bool {
		box.r.mu.Lock()
		defer box.r.mu.Unlock()
		return box.r.overlayPanel != nil && box.r.overlayPanel.field == nil
	})
	done <- nil
	if got := finishConnectPanel(t, result); got.err != nil {
		t.Fatalf("panel = %+v", got)
	}
}

// A surface with no panel capability is left completely alone: the page is never
// asked for, the outcome is never consumed, and nothing is painted, so the caller
// can take its plain-text path.
func TestConnectPanelWithoutACapableSurfaceIsUnhandled(t *testing.T) {
	out := &bytes.Buffer{}
	plain := NewRenderer(out, out) // no viewport: no panel area to paint into
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()
	sel := newRawSelector(pr, plain)
	asked := 0
	done := make(chan error, 1)
	done <- nil
	handled, err := sel.TryRunConnectPanel(context.Background(), func() ConnectPanelPage {
		asked++
		return devicePage("Code: QK7M-2PLX")
	}, done, nil)
	if handled || err != nil {
		t.Fatalf("handled=%t err=%v, want the plain-text path", handled, err)
	}
	if asked != 0 {
		t.Fatalf("the page was asked for %d times, want none", asked)
	}
	if len(done) != 1 {
		t.Fatal("the panel consumed the flow's outcome")
	}
	if out.String() != "" {
		t.Fatalf("output = %q, want nothing painted", out.String())
	}
}

// The onboarding's own selector shows the same page: a standalone command owns
// the whole screen, and its panel is that screen rather than a viewport overlay.
func TestConnectPanelStandaloneShowsTheSamePage(t *testing.T) {
	if !canGateTerminalReads {
		// The panel only runs where the fd can be polled: the caller keeps its
		// transcript page elsewhere — the plain-text path right above.
		t.Skip("terminal reads cannot be gated on readiness on this platform")
	}
	out := &lockedBuffer{}
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer pr.Close()
	defer pw.Close()
	sel := newStandaloneRawSelector(pr, out)
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	done := make(chan error, 1)
	result := make(chan connectPanelResult, 1)
	go func() {
		handled, err := sel.TryRunConnectPanel(context.Background(),
			func() ConnectPanelPage { return devicePage("Code: QK7M-2PLX") }, done, nil)
		result <- connectPanelResult{handled: handled, err: err}
	}()
	waitForUntil(t, "the standalone page", func() bool {
		return strings.Contains(out.String(), "QK7M-2PLX")
	})
	if text := out.String(); !strings.Contains(text, "Sign in with OpenCode") {
		t.Fatalf("page = %q, want its title", text)
	}
	if _, err := pw.Write([]byte{0x1b}); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := finishConnectPanel(t, result); !got.handled || !errors.Is(got.err, ErrCancelled) {
		t.Fatalf("panel = %+v, want ErrCancelled for a bare Esc", got)
	}
}

// Closing the terminal under the panel is an error the caller hears: the panel
// comes back, clears itself and hands the input back, instead of parking on an fd
// nobody will ever type into.
func TestConnectPanelEndsWhenItsTerminalGoesAway(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	result := box.start(ctx, func() ConnectPanelPage { return devicePage("Code: QK7M-2PLX") }, done, nil)
	paintedPanel(t, box.r, "QK7M-2PLX")

	box.keys.Close()
	got := finishConnectPanel(t, result)
	if !got.handled {
		t.Fatalf("panel = %+v, want the stage handled by the terminal that owned it", got)
	}
	if got.err == nil {
		t.Fatal("the panel reported no error after its terminal went away")
	}
	if text := paintedPanelText(box.r); text != "" {
		t.Fatalf("the panel was left on screen after its terminal went away:\n%s", text)
	}
	if depth := interactiveInputPauseDepth.Load(); depth != 0 {
		t.Fatalf("input pause depth = %d, want the terminal handed back", depth)
	}
	if text := transcriptText(box.r); strings.Contains(text, "QK7M-2PLX") {
		t.Fatalf("transcript = %q, want the page kept out of it", text)
	}
}

// A surface that can show a panel and cannot take the terminal says so: the
// stage is reported as handled and refused, never quietly printed into the
// conversation instead — and the page is not even asked for, because nothing was
// consumed or drawn.
func TestConnectPanelReportsBusyInputInsteadOfPrinting(t *testing.T) {
	box := newConnectPanelBox(t, 100, 40)
	transcriptBefore(t, box.r, "")
	done := make(chan error, 1)
	asked := 0
	// The input pause is held by what stands for another modal in front of
	// the terminal: the depth is the ownership signal.
	acquireInteractiveInputPause()
	t.Cleanup(releaseInteractiveInputPause)

	handled, err := box.sel.TryRunConnectPanel(context.Background(), func() ConnectPanelPage {
		asked++
		return devicePage("Code: QK7M-2PLX")
	}, done, nil)
	if !handled {
		t.Fatalf("handled=%t, want the capability reported even while the terminal is held", handled)
	}
	if !errors.Is(err, errStdinBusy) {
		t.Fatalf("err=%v, want errStdinBusy", err)
	}
	if asked != 0 {
		t.Fatalf("the page was asked for %d times, want none before a terminal is held", asked)
	}
	if text := paintedPanelText(box.r); text != "" {
		t.Fatalf("panel = %q, want nothing drawn over the conversation", text)
	}
	if text := transcriptText(box.r); strings.Contains(text, "QK7M-2PLX") || strings.Contains(text, "Sign in with") {
		t.Fatalf("transcript = %q, want the page kept out of it", text)
	}
	// The panel found the terminal held by another modal and never took it,
	// so the depth is the hold this case put there, untouched.
	if depth := interactiveInputPauseDepth.Load(); depth != 1 {
		t.Fatalf("input pause depth = %d, want the holder's own depth untouched", depth)
	}
}

// A modal that opens while the background reader is waiting for input takes
// the terminal: a reader waiting for keys is not a dialog the person has to
// complete.
//
// This is the bug that stopped the TUI from starting on Windows. The reader
// there parks in a read it cannot cancel, so it holds the terminal for as long
// as nobody types, and the modal took that for another dialog and refused to
// open — the trust question at startup, and with it the whole launch. Where
// reads can be gated the reader stops and the modal reads the terminal itself;
// where they cannot, the reader keeps the terminal and hands the keys over, and
// the modal gets them either way.
func TestModalTakesTheTerminalWhileTheReaderWaits(t *testing.T) {
	r := newComposerRenderer(t, 100, 40)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	events := readRawInputEvents(ctx, pr, io.Discard, stubRawInputController{}, nil)
	t.Cleanup(func() {
		cancel()
		pr.Close()
		pw.Close()
		for range events {
		}
	})
	// The reader is alive once it has taken a byte off the terminal: it is
	// back at the top of its loop, waiting for the next one. Only then does
	// the panel open, so the case is the real one — a modal that opens while
	// the reader is waiting, not a race between the two.
	if _, err := pw.WriteString("x"); err != nil {
		t.Fatalf("write to the reader: %v", err)
	}
	waitForReaderDelivery(t, events)
	time.Sleep(100 * time.Millisecond)

	rs := newRawSelector(pr, r)
	type panelAnswer struct {
		idx int
		ok  bool
		err error
	}
	answered := make(chan panelAnswer, 1)
	go func() {
		idx, ok, err := rs.reviewWith("Trust this folder?", nil, []string{"Quit", "Trust and continue"}, 0, "Esc to quit")
		answered <- panelAnswer{idx: idx, ok: ok, err: err}
	}()
	// The panel owns the input before the key is typed: the reader hands the
	// bytes to the panel that owns the input, and the panel has to own it
	// before the key arrives.
	waitForModalOwningInput(t)
	if _, err := pw.WriteString("\r"); err != nil {
		t.Fatalf("write the answer: %v", err)
	}
	select {
	case got := <-answered:
		if got.err != nil {
			t.Fatalf("the panel failed to open: %v", got.err)
		}
		if !got.ok || got.idx != 0 {
			t.Fatalf("the panel answered idx=%d ok=%t, want the action under the cursor", got.idx, got.ok)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the panel never saw the key")
	}
	if depth := interactiveInputPauseDepth.Load(); depth != 0 {
		t.Fatalf("input pause depth = %d, want the terminal handed back", depth)
	}
}

// waitForModalOwningInput waits until a modal holds the terminal input.
func waitForModalOwningInput(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for interactiveInputPauseDepth.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the modal never took the terminal")
		}
		time.Sleep(time.Millisecond)
	}
}

// waitForReaderDelivery waits until the input pipeline's reader has delivered
// what it read: the reader is alive and back at the top of its loop.
func waitForReaderDelivery(t *testing.T, events <-chan inputEvent) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				t.Fatal("the input pipeline closed before it delivered anything")
			}
			if ev.kind == inputEventDraft && ev.draft != "" {
				return
			}
		case <-deadline:
			t.Fatal("the reader never delivered what it read")
		}
	}
}

// connectPanelPreviewFixture is one previewed /connect panel with a synthetic
// sign-in behind it: no account, no network, nothing but the page a real flow
// would paint. Every mode but the model fetch is the production page builder over
// a placeholder login, so the preview draws the same words the app does.
func connectPanelPreviewFixture(mode string) (func() ConnectPanelPage, func(context.Context, string) error) {
	const address = "https://signin.example.test/authorize?user_code=QK7M-2PLX"
	login := newPanelLogin(address, "")
	stage := func(label, flow string) *signInPanel {
		return &signInPanel{label: label, flow: flow, login: login, browser: &connectBrowser{}}
	}
	switch mode {
	case "ark-local", "ark-headless":
		login.publish(address, "QK7M-2PLX")
		login.expires = time.Now().Add(9*time.Minute + 41*time.Second)
		page := stage("Volcengine Ark", subscription.FlowDeviceCode)
		return page.page, nil
	case "browser":
		page := stage("ChatGPT", subscription.FlowBrowserCallback)
		return page.page, nil
	case "paste":
		page := stage("ChatGPT", subscription.FlowPasteCallback)
		page.pasting.Store(true)
		return page.page, page.pasteCallback
	case "fetch":
		return func() ConnectPanelPage {
			return ConnectPanelPage{
				Title: "OpenCode",
				Body:  "Fetching this account's available models…",
				Hint:  "esc to cancel",
			}
		}, nil
	}
	return nil, nil
}

// TestConnectPanelInteractivePreview draws one /connect panel on the terminal the
// test runs in. It is opt-in twice over — an explicit mode and a real terminal —
// because it is the screen, not a buffer: the automated layout tests pin the same
// page, and this one is what a person looks at before believing them.
//
//	FOREBRAIN_CONNECT_PANEL_PREVIEW=ark-headless go test -c -tags fts5 -o tui.test ./pkg/tui
//	FOREBRAIN_CONNECT_PANEL_PREVIEW=ark-headless ./tui.test -test.run '^TestConnectPanelInteractivePreview$' -test.v
//
// The fake flow finishes on its own after 90 seconds; Esc or Ctrl+C leaves it at
// once. Nothing here reaches a provider: the login, the address and the code are
// placeholders.
func TestConnectPanelInteractivePreview(t *testing.T) {
	mode := strings.TrimSpace(os.Getenv("FOREBRAIN_CONNECT_PANEL_PREVIEW"))
	if mode == "" {
		t.Skip("set FOREBRAIN_CONNECT_PANEL_PREVIEW=ark-local|ark-headless|browser|paste|fetch to draw the panel on this terminal")
	}
	page, submit := connectPanelPreviewFixture(mode)
	if page == nil {
		t.Fatalf("unknown preview mode %q", mode)
	}
	session, err := newRawTerminalSession(os.Stdin)
	if err != nil || session == nil {
		t.Skipf("the preview needs a terminal on stdin: %v", err)
	}
	if err := session.EnterRaw(); err != nil {
		t.Fatalf("raw mode: %v", err)
	}
	defer session.Restore()
	render := NewRenderer(os.Stdout, os.Stdout)
	render.EnableViewportMode()
	defer render.DisableViewportMode()
	// The conversation the panel lives over: a chat block and a draft, both of
	// which the page must leave where they are.
	render.RenderFrame(Frame{Kind: FrameUser, Content: "preview: the conversation keeps its own text", Final: true})
	draft := "a draft while /connect runs"
	render.RenderComposerState(ComposerRenderState{Text: draft, Cursor: intPtr(len([]rune(draft)))})
	prevClipboard := clipboardWriteText
	clipboardWriteText = func(context.Context, string) error { return nil }
	defer func() { clipboardWriteText = prevClipboard }()
	prevOpener, prevBrowser := browserOpener, localBrowser
	browserOpener = func(string, func(error)) error { return nil }
	// The paste flow is the one a machine without its own browser drives: this
	// preview therefore has none, and the page says where to open the address.
	localBrowser = func() bool { return mode != "ark-headless" && mode != "paste" }
	defer func() { browserOpener, localBrowser = prevOpener, prevBrowser }()

	// The flow's own completion, so the page never advances on an Enter the
	// person pressed to see what it does.
	done := make(chan error, 1)
	go func() {
		time.Sleep(90 * time.Second)
		done <- nil
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	sel := newRawSelector(os.Stdin, render)
	handled, panelErr := sel.TryRunConnectPanel(ctx, page, done, submit)
	if !handled {
		t.Fatalf("this terminal cannot show a panel: %v", panelErr)
	}
	t.Logf("preview %q ended with %v", mode, panelErr)
}

// The endpoint column clears the ● by one cell, and only a marked row with an
// endpoint widens it; the name column itself never grows.
func TestPlanReviewListReservesOneCellAfterTheMark(t *testing.T) {
	const marked = "deepseek/deepseek-flash" // 23 cells
	models := []turn.PlanReviewModelOption{
		{Provider: "deepseek", Model: "deepseek-flash", Current: true, Endpoint: "https://api.deepseek.com"},
		{Provider: "qdercn", Model: "DeepSeek-Flash", Endpoint: "https://gateway.qoder.com.cn"},
	}
	list := newPlanReviewList(models, 120)
	if list.colW != displayLineWidth(marked) {
		t.Fatalf("colW = %d, want the widest name alone (%d)", list.colW, displayLineWidth(marked))
	}
	if want := displayLineWidth(marked) + panelColumnGap + 1; list.endsAt != want {
		t.Fatalf("endsAt = %d, want %d (one cell after the ●)", list.endsAt, want)
	}

	// A marked row that is not the widest name leaves the column where it was.
	const widest = "anthropic/claude-sonnet-4-6"
	narrow := []turn.PlanReviewModelOption{
		{Provider: "qdercn", Model: "DeepSeek-Flash", Current: true, Endpoint: "https://gateway.qoder.com.cn"},
		{Provider: "anthropic", Model: "claude-sonnet-4-6", Endpoint: "https://api.anthropic.com"},
	}
	if got, want := newPlanReviewList(narrow, 120).endsAt, displayLineWidth(widest)+panelColumnGap; got != want {
		t.Fatalf("endsAt = %d, want the name column plus the gap (%d)", got, want)
	}

	// A marked row without an endpoint draws nothing after its name, so it must
	// not move anyone else's endpoint either.
	noEndpoint := []turn.PlanReviewModelOption{
		{Provider: "deepseek", Model: "deepseek-flash", Current: true},
		{Provider: "qdercn", Model: "DeepSeek-Flash", Endpoint: "https://gateway.qoder.com.cn"},
	}
	if got, want := newPlanReviewList(noEndpoint, 120).endsAt, displayLineWidth(marked)+panelColumnGap; got != want {
		t.Fatalf("endsAt = %d, want the name column plus the gap (%d)", got, want)
	}
}

// A style a soft-wrapped row leaves open is replayed after the next row's
// hang, not in front of it: every continuation row hangs under the text column
// unstyled. A run that wraps inside its own reverse video — the tab chips are
// one — otherwise painted the whole indent as a solid block.
func TestSoftWrapCarriesStyleAfterTheHang(t *testing.T) {
	prefix := "\x1b[36m>\x1b[0m \x1b[2m4.\x1b[0m Other: "
	pw := lipgloss.Width(prefix)
	line := prefix + overlayHangMarker + "\x1b[7m" + strings.Repeat("选项文字", 12) + "\x1b[0m"
	for width := pw + 2; width <= 120; width++ {
		rows := selfContainedRows(softWrapOverlayLine(line, width))
		for i, row := range rows {
			if w := lipgloss.Width(row); w > width {
				t.Fatalf("width=%d row%d is wider than the terminal (%d):\n%q", width, i, w, row)
			}
			if i == 0 {
				continue
			}
			if strings.HasPrefix(row, "\x1b[") && !strings.HasPrefix(row, strings.Repeat(" ", pw)) {
				t.Fatalf("width=%d row%d replays its style before the hang:\n%q", width, i, row)
			}
			if !strings.HasPrefix(row, strings.Repeat(" ", pw)) {
				t.Fatalf("width=%d row%d lost its hang:\n%q", width, i, row)
			}
		}
	}
}

func TestOtherContinuationHangsUnderTextColumn(t *testing.T) {
	prefix := "\x1b[36m>\x1b[0m \x1b[2m4.\x1b[0m Other: "
	pw := lipgloss.Width(prefix)
	text := "移到 Agents & tools – Agents – Agent definitions节，既可以新建主代理又可以新建子代理，配置项是完全一致的，只通过primary配置项区分主代理还是子代理，primary为true表示主代理，primary为false表示子代理"
	line := prefix + overlayHangMarker + text
	buf := []rune(text) // the field stores the text only: the caret takes no column of it
	prefixPlain := stripAnsi(prefix)
	// cont mirrors softWrapOverlayLine: the prefix hangs when contentWidth >= 2
	// (a wide rune needs two cells; below that the hang is dropped).
	contFor := func(width int) string {
		if width-pw >= 2 {
			return strings.Repeat(" ", pw)
		}
		return ""
	}
	// Narrow widths (4..pw+1): only rows/refs agreement is guaranteed. No
	// hang/overflow/click claim below contentWidth 2 (pre-existing wide-rune
	// overflow in xansi.WrapWc).
	for width := 4; width <= pw+1; width++ {
		rows := softWrapOverlayLine(line, width)
		refs := overlaySoftWrapRefs(line, rows, 0, width)
		cont := contFor(width)
		for i := 1; i < len(rows); i++ {
			if refs[i].rowCol != lipgloss.Width(cont) {
				t.Fatalf("narrow width=%d row%d rows/refs disagree: rowCol=%d cont=%q", width, i, refs[i].rowCol, cont)
			}
		}
	}
	// width >= pw+2: hang under the text column, no overflow, clicks map.
	for width := pw + 2; width <= 220; width++ {
		rows := softWrapOverlayLine(line, width)
		if len(rows) < 2 {
			continue
		}
		cont := contFor(width) // == spaces(pw) here
		if !strings.HasPrefix(rows[0], prefix) || lipgloss.Width(rows[0]) > width {
			t.Fatalf("width=%d row0 bad: %q", width, rows[0])
		}
		refs := overlaySoftWrapRefs(line, rows, 0, width)
		plain := stripAnsi(strings.ReplaceAll(line, overlayHangMarker, ""))
		contents := make([]string, len(rows))
		for i, row := range rows {
			c := stripAnsi(row)
			if i > 0 {
				c = strings.TrimPrefix(c, cont)
			}
			contents[i] = c
		}
		starts := plainWrapRowStarts(plain, contents)
		for i := 1; i < len(rows); i++ {
			if !strings.HasPrefix(rows[i], cont) || lipgloss.Width(rows[i]) > width {
				t.Fatalf("width=%d row%d hang/overflow: %q", width, i, rows[i])
			}
			if refs[i].rowCol != pw {
				t.Fatalf("width=%d row%d rowCol=%d want %d", width, i, refs[i].rowCol, pw)
			}
			want := starts[i] - len([]rune(prefixPlain))
			if got := caretIndexForClick(buf, pw, refs[i].logicalCol); got != want {
				t.Fatalf("width=%d row%d click first cell: rune %d want %d", width, i, got, want)
			}
		}
	}
}

// A wide (CJK) rune needs two cells; before the contentWidth<2 fallback a
// one-cell budget made xansi.WrapWc emit an over-width row (the pristine tree
// overflowed too). No overlay row may exceed the terminal width at any width
// that can hold a wide rune (owner 2026-11-28: pre-existing overflow fixed).
func TestOverlayNarrowWidthDoesNotOverflow(t *testing.T) {
	cases := []string{
		strings.Repeat(" ", 12) + "移abc 既可以新建主代理又可以新建子代理",
		"\x1b[36m>\x1b[0m \x1b[2m4.\x1b[0m Other: " + overlayHangMarker + "移到 Agents & tools – Agent definitions节，既可以新建主代理又可以新建子代理",
		"     轮询间隔 2 秒，最多 60 秒。兼顾安装耗时与网关等待",
	}
	for _, line := range cases {
		for width := 2; width <= 40; width++ {
			for _, row := range softWrapOverlayLine(line, width) {
				if w := lipgloss.Width(row); w > width {
					t.Fatalf("width=%d row overflows (w=%d): %q\nline=%q", width, w, row, line)
				}
			}
		}
	}
}

func TestOverlayDescriptionWrapUnchangedByHangMarker(t *testing.T) {
	desc := "     轮询间隔 2 秒，最多 60 秒。兼顾安装耗时与网关等待，请求快但较慢的安装会超时等待充分但请求长时间占用连接"
	for width := 20; width <= 120; width++ {
		rows := softWrapOverlayLine(desc, width)
		for i := 1; i < len(rows); i++ {
			if !strings.HasPrefix(rows[i], "     ") {
				t.Fatalf("width=%d row%d lost its 5-space hang: %q", width, i, rows[i])
			}
		}
	}
}

func TestQuestionOverlayFallbackStripsReflowMarkers(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "dddd" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	s := buf.String()
	// The caret is the renderer's software caret in the viewport overlay, so
	// the printed row carries the text alone.
	if !strings.Contains(s, "Other: dddd") {
		t.Fatalf("Other row rendered without its text:\n%s", s)
	}
	for _, tok := range []string{"\x00HANG\x00", "HANG", "\x00QSEP\x00", "QSEP", "\x00"} {
		if strings.Contains(s, tok) {
			t.Fatalf("reflow marker leaked %q:\n%s", tok, s)
		}
	}
}

// T38: the approval card renders the plan the gate resolved by ownership. A plan
// set's named file is the shared README index, so reading the path would put the
// whole project backlog on the card instead of the phases.
func TestApprovalPlanContentPrefersTheResolvedDocument(t *testing.T) {
	dir := t.TempDir()
	index := filepath.Join(dir, "README.md")
	if err := os.WriteFile(index, []byte("# Index\n\n- 394-someone-else.md (TODO)\n"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}
	doc := "---\n\n**Plan file 1/2: 001-foundation.md**\n\n# 001\n\n---\n\n**Plan file 2/2: 002-rollout.md**\n\n# 002"
	overlay := &approvalOverlay{req: turn.ToolApprovalRequest{PlanFilePath: index, PlanText: doc}}
	got := approvalPlanContent(overlay)
	if got != doc {
		t.Fatalf("card content = %q, want the resolved set document", got)
	}
	if strings.Contains(got, "394-someone-else.md") {
		t.Fatalf("the card rendered the shared index: %q", got)
	}

	// A request that carries no resolved document still falls back to the file:
	// every other surface and every older fixture builds one that way.
	single := filepath.Join(dir, "001-single.md")
	if err := os.WriteFile(single, []byte("# Single\n"), 0o600); err != nil {
		t.Fatalf("write single: %v", err)
	}
	if got := approvalPlanContent(&approvalOverlay{req: turn.ToolApprovalRequest{PlanFilePath: single}}); got != "# Single" {
		t.Fatalf("fallback content = %q", got)
	}
	// No document and no file is the one "No plan found." case.
	missing := filepath.Join(dir, "gone.md")
	if got := approvalPlanContent(&approvalOverlay{req: turn.ToolApprovalRequest{PlanFilePath: missing}}); got != "No plan found." {
		t.Fatalf("missing plan content = %q", got)
	}
}

// nameAdder is the ToolAdder the registry hands its tools to; here it only
// keeps the names, which is what the completeness gate reads.
type nameAdder struct{ names []string }

func (n *nameAdder) AddTool(t *llm.Tool) error {
	n.names = append(n.names, t.Name())
	return nil
}

// runRegisteredTools are the built-in tools registered on top of the default
// set (pkg/run: RegisterCaptureTool, RegisterSkillTool,
// RegisterSkillPublishTool, RegisterSubagentTool, registerPeerTools), plus
// the one default tool that needs a language-server runtime to register.
var runRegisteredTools = []string{
	"lsp", "capture", "skill", "skill_publish",
	"browser", "browser_act", "browser_evaluate",
	"list_usable_models", "peer_list", "peer_send",
	"subagent_run", "subagent_fanout", "subagent_send", "subagent_continue",
	"subagent_close", "subagent_wait", "subagent_status", "subagent_list",
	"apply_patch",
}

// Every tool the engine registers can park a call on an approval — by
// design, or because a rule or the default ask (pkg/safety/engine.go) makes
// it ask — so each one has a title of its own and none reads as the generic
// "Allow this call?" (owner 2026-12-05: a built-in tool is never an unknown
// tool). The names come from the registry itself for the default set. The
// web card and the VS Code notification word the same tools in their own
// languages, so each name must also appear in their tables.
func TestEveryBuiltInToolHasAnApprovalTitle(t *testing.T) {
	adder := &nameAdder{}
	if err := tool.RegisterDefaultTools(adder, tool.NewState(t.TempDir()), &tool.AgentToolRuntime{
		Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding,
	}); err != nil {
		t.Fatalf("RegisterDefaultTools: %v", err)
	}
	names := append(slices.Clone(adder.names), runRegisteredTools...)
	for _, name := range names {
		// A question is not an approval: the ask card asks it.
		if name == "user_interaction" {
			continue
		}
		req := turn.ToolApprovalRequest{
			ToolName: name, PermissionToolName: name, ToolInputJSON: `{}`,
			RequestedPermissions: &safety.RequestPermissionsResponse{},
		}
		if got := approvalTitle(req); got == approvalFallbackTitle {
			t.Errorf("built-in tool %q has no approval title: its panel would read %q", name, got)
		}
		// The engine builds its request with the canonical permission name
		// (BrowserAct, WebFetch, ...), not the registered snake name, so the
		// title table has to be reachable from either one (plan 555). This
		// request carries no permission grant, so it reaches the title table
		// rather than the grant-these-permissions question above.
		canonical := safety.CanonicalToolName(name)
		canonicalReq := turn.ToolApprovalRequest{
			ToolName: name, PermissionToolName: canonical, ToolInputJSON: `{}`,
		}
		if got := approvalTitle(canonicalReq); got == approvalFallbackTitle {
			t.Errorf("built-in tool %q has no approval title under its permission name %q: its panel would read %q", name, canonical, got)
		}
	}

	_, thisFile, _, _ := runtime.Caller(0)
	for _, surface := range []string{
		filepath.Join(thisFile, "..", "..", "..", "frontend", "src", "lib", "approvalGates.ts"),
		filepath.Join(thisFile, "..", "..", "..", "editors", "vscode", "src", "approvalText.ts"),
	} {
		source, err := os.ReadFile(surface)
		if err != nil {
			t.Fatalf("read %s: %v", surface, err)
		}
		for _, name := range names {
			if name == "user_interaction" {
				continue
			}
			// A table key or a case label: quoted or bare, at the head of a
			// line and followed by a colon. A mention in prose does not count.
			entry := regexp.MustCompile(`(?m)^\s*(?:case\s+)?['"]?` + regexp.QuoteMeta(name) + `['"]?\s*:`)
			if !entry.Match(source) {
				t.Errorf("%s words no approval for the built-in tool %q: add it to its table", filepath.Base(surface), name)
			}
		}
	}
}

func TestPreferredSessionIDNilSession(t *testing.T) {
	var s *ChatSession
	sid := s.preferredSessionID()
	require.Equal(t, "default", sid)
}

func TestPreferredSessionIDEmptySession(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	sid := s.preferredSessionID()
	require.Equal(t, "default", sid)
}

func TestNotifyUIDispatcherIsNonblockingAndFIFO(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	delivered := make(chan string, 2)
	s.PrependUINotify(func(msg any) {
		m, ok := msg.(NewMessageMsg)
		if !ok {
			return
		}
		if m.Msg.Content == "first" {
			entered <- struct{}{}
			<-release
		}
		delivered <- m.Msg.Content
	})

	start := time.Now()
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "first"}})
	require.Less(t, time.Since(start), 100*time.Millisecond, "enqueue must not wait for callback")

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not begin first callback")
	}

	start = time.Now()
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "second"}})
	require.Less(t, time.Since(start), 100*time.Millisecond, "later enqueue must not wait for blocked callback")

	close(release)
	var got []string
	for len(got) < 2 {
		select {
		case content := <-delivered:
			got = append(got, content)
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for FIFO delivery, got %v", got)
		}
	}
	require.Equal(t, []string{"first", "second"}, got)
	s.stopUINotificationDispatcher()
}

func TestNotifyUIKeepsQueuedEventsWhenSinkChanges(t *testing.T) {
	s := &ChatSession{cards: testStepCards}
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	firstDelivered := make(chan string, 1)
	secondDelivered := make(chan string, 1)
	s.PrependUINotify(func(msg any) {
		m, ok := msg.(NewMessageMsg)
		if !ok {
			return
		}
		entered <- struct{}{}
		<-release
		firstDelivered <- m.Msg.Content
	})

	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "first"}})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not begin first callback")
	}
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindAssistant, Content: "second"}})
	s.PrependUINotify(func(msg any) {
		if m, ok := msg.(NewMessageMsg); ok {
			secondDelivered <- m.Msg.Content
		}
	})
	close(release)

	select {
	case got := <-firstDelivered:
		require.Equal(t, "first", got)
	case <-time.After(time.Second):
		t.Fatal("first callback did not complete")
	}
	select {
	case got := <-secondDelivered:
		require.Equal(t, "second", got)
	case <-time.After(time.Second):
		t.Fatal("queued event was not delivered to replacement sink")
	}
	s.stopUINotificationDispatcher()
}

func TestSlashExecutionSurfaceRejectsUnsupportedChannel(t *testing.T) {
	s := &ChatSession{cards: testStepCards}

	res, ok := s.slashCommandResult(context.Background(), "s1", "cli", "/plan")
	require.True(t, ok)
	require.True(t, res.Handled)
	require.False(t, res.ShouldContinueRun)
	require.Equal(t, `unsupported slash channel "cli"`, res.Reply)
}

func TestSlashExecutionSurfaceRejectsUnsupportedChannelTrimmed(t *testing.T) {
	s := &ChatSession{cards: testStepCards}

	res, ok := s.slashCommandResult(context.Background(), "s1", " cli ", "/plan")
	require.True(t, ok)
	require.True(t, res.Handled)
	require.False(t, res.ShouldContinueRun)
	require.Equal(t, `unsupported slash channel "cli"`, res.Reply)
}

// A publish's gate names the skill and its next version, never the tool: the
// generic tail would have answered "You approved forebrain to run …" with the
// call's JSON.
func TestSkillPublishApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "skill_publish",
		ToolInputJSON: `{"name":"run-forebrain","note":"fix driver"}`,
	}
	for _, tc := range []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved publishing run-forebrain", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve publishing run-forebrain"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You canceled publishing run-forebrain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tc.decision)
			if got != tc.want || approved != tc.approved {
				t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, tc.want, tc.approved)
			}
			if strings.Contains(got, "skill_publish") || strings.Contains(got, `"note"`) {
				t.Fatalf("confirmation leaked the tool name or its payload: %q", got)
			}
		})
	}
}

func TestMemoryNoteApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":"user-profile.md","note":"sensitive body"}`,
	}
	for _, tc := range []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{name: "approved", decision: turn.ToolApprovalDecision{Approved: true}, want: "You approved saving memory note user-profile.md", approved: true},
		{name: "denied", decision: turn.ToolApprovalDecision{Denied: true}, want: "You did not approve saving memory note user-profile.md"},
		{name: "canceled", decision: turn.ToolApprovalDecision{Cancelled: true}, want: "You canceled saving memory note user-profile.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tc.decision)
			if got != tc.want || approved != tc.approved {
				t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, tc.want, tc.approved)
			}
			if strings.Contains(got, "sensitive body") || strings.Contains(got, `"note"`) {
				t.Fatalf("confirmation leaked note payload: %q", got)
			}
		})
	}
}

// Memory queries pass their whole argument JSON as the permission input, so the
// generic confirmation printed it back ("You approved forebrain to run
// {"path":"MEMORY.md",…} this time"). Every decision must name the action.
func TestMemoryQueryApprovalConfirmationText(t *testing.T) {
	for _, tc := range []struct {
		name      string
		tool      string
		inputJSON string
		approved  string
		denied    string
		canceled  string
	}{
		{
			name:      "read",
			tool:      "memories_read",
			inputJSON: `{"path":"MEMORY.md","line_offset":80,"max_lines":30}`,
			approved:  "You approved reading memory MEMORY.md",
			denied:    "You did not approve reading memory MEMORY.md",
			canceled:  "You canceled reading memory MEMORY.md",
		},
		{
			name:      "search",
			tool:      "memories_search",
			inputJSON: `{"queries":["deploy","rollback"],"case_sensitive":false,"cursor":"0"}`,
			approved:  `You approved searching memories for "deploy", "rollback"`,
			denied:    `You did not approve searching memories for "deploy", "rollback"`,
			canceled:  `You canceled searching memories for "deploy", "rollback"`,
		},
		{
			name:      "list",
			tool:      "memories_list",
			inputJSON: `{"path":"rollout_summaries"}`,
			approved:  "You approved listing memories in rollout_summaries",
			denied:    "You did not approve listing memories in rollout_summaries",
			canceled:  "You canceled listing memories in rollout_summaries",
		},
		{
			name:      "read without a path",
			tool:      "memories_read",
			inputJSON: `{}`,
			approved:  "You approved reading this memory file",
			denied:    "You did not approve reading this memory file",
			canceled:  "You canceled reading this memory file",
		},
		{
			name:      "search without queries",
			tool:      "memories_search",
			inputJSON: "",
			approved:  "You approved searching your memories",
			denied:    "You did not approve searching your memories",
			canceled:  "You canceled searching your memories",
		},
		{
			name:      "list at the root",
			tool:      "memories_list",
			inputJSON: `{"cursor":"0"}`,
			approved:  "You approved listing your memories",
			denied:    "You did not approve listing your memories",
			canceled:  "You canceled listing your memories",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{
				ToolName:           tc.tool,
				PermissionToolName: tc.tool,
				ToolInputJSON:      tc.inputJSON,
				PermissionInput:    tc.inputJSON,
				ExactRuleContent:   tc.inputJSON,
			}
			for _, decision := range []struct {
				decision turn.ToolApprovalDecision
				want     string
				approved bool
			}{
				{turn.ToolApprovalDecision{Approved: true}, tc.approved, true},
				{turn.ToolApprovalDecision{Denied: true}, tc.denied, false},
				{turn.ToolApprovalDecision{Cancelled: true}, tc.canceled, false},
			} {
				got, approved := approvalConfirmationText(req, decision.decision)
				if got != decision.want || approved != decision.approved {
					t.Fatalf("confirmation=(%q, %v) want=(%q, %v)", got, approved, decision.want, decision.approved)
				}
				for _, forbidden := range []string{"run ", "{", "}", "cursor"} {
					if strings.Contains(got, forbidden) {
						t.Fatalf("memory confirmation uses generic/raw wording %q: %q", forbidden, got)
					}
				}
			}
		})
	}
}

func TestMemoryQueryApprovalOverlayDescribesActionNotJSON(t *testing.T) {
	for _, tc := range []struct {
		tool      string
		inputJSON string
		want      []string
	}{
		{
			tool:      "memories_read",
			inputJSON: `{"path":"MEMORY.md","line_offset":80,"max_lines":30}`,
			want:      []string{"Memory access approval", "Action: Read a memory file", "File: MEMORY.md", "Lines: 80-109"},
		},
		{
			tool:      "memories_search",
			inputJSON: `{"queries":["deploy"],"path":"rollout_summaries","cursor":"0"}`,
			want:      []string{"Memory access approval", "Action: Search memories", `Queries: "deploy"`, "Scope: rollout_summaries"},
		},
		{
			tool:      "memories_list",
			inputJSON: `{"cursor":"0"}`,
			want:      []string{"Memory access approval", "Action: List memories", "Folder: Memory root"},
		},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			overlay := &approvalOverlay{
				req:     turn.ToolApprovalRequest{ToolName: tc.tool, PermissionToolName: tc.tool, ToolInputJSON: tc.inputJSON},
				options: []overlayChoice{{label: "Yes, proceed"}},
			}
			lines, _ := overlay.buildApprovalContent(80)
			plain := stripANSI(strings.Join(lines, "\n"))
			for _, want := range tc.want {
				if !strings.Contains(plain, want) {
					t.Fatalf("overlay missing %q:\n%s", want, plain)
				}
			}
			for _, forbidden := range []string{"Input: {", `"cursor"`, "Tool: memories_"} {
				if strings.Contains(plain, forbidden) {
					t.Fatalf("overlay leaked raw arguments %q:\n%s", forbidden, plain)
				}
			}
		})
	}
}

func TestFileMutationApprovalConfirmationText(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "edit_file",
		PermissionToolName: "edit_file",
		PermissionInput:    "internal/memories/pollution_test.go",
		ExactRuleContent:   "internal/memories/pollution_test.go",
		PrefixRuleContent:  "internal/memories/*",
	}
	tests := []struct {
		name     string
		decision turn.ToolApprovalDecision
		want     string
		approved bool
	}{
		{
			name:     "allow once",
			decision: turn.ToolApprovalDecision{Approved: true},
			want:     "You approved this change to `internal/memories/pollution_test.go`",
			approved: true,
		},
		{
			name:     "deny",
			decision: turn.ToolApprovalDecision{Denied: true},
			want:     "You did not approve this change to `internal/memories/pollution_test.go`",
		},
		{
			name:     "cancel",
			decision: turn.ToolApprovalDecision{Cancelled: true},
			want:     "You canceled this change to `internal/memories/pollution_test.go`",
		},
		{
			name: "session",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationSession, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "internal/memories/pollution_test.go"}},
			}},
			want:     "You approved changes to `internal/memories/pollution_test.go` for this session",
			approved: true,
		},
		{
			name: "persistent pattern",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "internal/memories/*"}},
			}},
			want:     "You approved changes to files matching `internal/memories/*`",
			approved: true,
		},
		{
			name: "persistent exact",
			decision: turn.ToolApprovalDecision{Approved: true, Update: &safety.PermissionUpdate{
				Type: safety.UpdateAddRules, Destination: safety.DestinationLocalSettings, Behavior: safety.BehaviorAllow,
				Rules: []safety.PermissionRuleValue{{RuleContent: "forebrain.yaml"}},
			}},
			want:     "You approved changes to `forebrain.yaml`",
			approved: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, approved := approvalConfirmationText(req, tt.decision)
			if got != tt.want || approved != tt.approved {
				t.Fatalf("confirmation = %q, %v; want %q, %v", got, approved, tt.want, tt.approved)
			}
			if strings.Contains(got, "run") || strings.Contains(got, "command") {
				t.Fatalf("file confirmation uses command wording: %q", got)
			}
		})
	}
}

func TestFileMutationApprovalConfirmationAliases(t *testing.T) {
	for _, tool := range []string{"edit_file", "Edit", "write_file", "Write", "multi_edit", "MultiEdit"} {
		req := turn.ToolApprovalRequest{
			ToolName:           tool,
			PermissionToolName: tool,
			PermissionInput:    "forebrain.yaml",
		}
		got, ok := approvalConfirmationText(req, turn.ToolApprovalDecision{Approved: true})
		if !ok || got != "You approved this change to `forebrain.yaml`" {
			t.Errorf("%s confirmation = %q, %v", tool, got, ok)
		}
	}
}

func TestFileMutationApprovalConfirmationMissingPathFallback(t *testing.T) {
	for _, decision := range []turn.ToolApprovalDecision{
		{Approved: true}, {Denied: true}, {Cancelled: true},
	} {
		got, _ := approvalConfirmationText(turn.ToolApprovalRequest{
			ToolName:           "write_file",
			PermissionToolName: "write_file",
		}, decision)
		if strings.Contains(got, "run") || strings.Contains(got, "command") {
			t.Errorf("missing-path confirmation uses command wording: %q", got)
		}
	}
}

// TestApprovalOverlayQueuesBehindBusyInput pins D5: an approval that cannot
// get stdin while another modal holds it now waits — it is not declined. The
// wait is cancellable by the request's context, and while queued the overlay
// is counted so the holding surface can show "N approvals waiting".
func TestApprovalOverlayQueuesBehindBusyInput(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	rs := newRawSelector(nil, r)

	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}

	// Hold stdin the way a selector does. The hold is process-wide state
	// (the input pause depth), so it is released on every exit path: a
	// failure here must not leave every later approval test waiting for an
	// input nobody will ever give back.
	release := heldInput(t, rs)

	// A context wired but never cancelled: the overlay must queue, not decline.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	overlay := newApprovalOverlay(ctx, &out, rs, req, nil)

	done := make(chan turn.ToolApprovalDecision, 1)
	go func() { done <- <-runOverlayAsync(overlay) }()
	// Wait until the queued overlay is visible in the pending counter.
	waitFor(t, 2*time.Second, func() bool {
		return approvalQueueDepth.Load() == 1
	})
	// The renderer shows the count under whatever holds the input.
	r.mu.Lock()
	note := r.overlayNote
	r.mu.Unlock()
	if !strings.Contains(note, "1 approval waiting") {
		t.Fatalf("overlay note %q must report the queued approval", note)
	}

	// The holder releases; the queued approval must take over, which the
	// pending counter dropping to zero shows.
	release()
	waitFor(t, 5*time.Second, func() bool {
		return approvalQueueDepth.Load() == 0
	})
	cancel()
	// The queued overlay now owns the input; wait for its Run to return, and
	// run its deferred release, before the next holder tries to take it.
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("approval overlay did not return once its context was cancelled")
	}

	// A cancelled context must not queue: while another holder owns stdin it
	// declines immediately, exactly like a cancelled approval always has.
	release2 := heldInput(t, rs)
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	overlay2 := newApprovalOverlay(ctx2, &out, rs, req, nil)
	decision, err := overlay2.Run()
	require.NoError(t, err)
	require.False(t, decision.Approved)
	release2()
}

// runOverlayAsync runs the overlay's Run on its own goroutine so the test can
// hold and release stdin around it. Run blocks in readKey once it owns input;
// closing the renderer's viewport mode unblocks it, which the cleanup does.
func runOverlayAsync(overlay *approvalOverlay) <-chan turn.ToolApprovalDecision {
	ch := make(chan turn.ToolApprovalDecision, 1)
	go func() {
		d, _ := overlay.Run()
		ch <- d
	}()
	return ch
}

func TestApprovalOverlay_ViewportModeHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Simulate the composer having a visible caret before the overlay appears.
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	// Create a raw selector wired to the viewport renderer.
	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay in option-selection mode should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "\x1b[?25l") {
		t.Fatalf("approval overlay should emit \\x1b[?25l to hide cursor, got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeQuestionHelpHidesCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()
	out.Reset()

	// Toggle help on and re-render.
	overlay.showHelp = true
	overlay.renderViewport()

	rendered := out.String()
	if !strings.Contains(rendered, "Keymap") {
		t.Fatalf("keymap pane not rendered; output:\n%s", rendered)
	}
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with help open should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeCursorAtOption2HidesCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	cmd := "CGO_ENABLED=1 go test -tags fts5 ./internal/gateway/... -run 'TestPersistCancel' 2>&1 | tail -20"
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":` + quoteJSON(t, cmd) + `,"description":"Run new gateway cancel persistence tests"}`,
		Description:   "Run new gateway cancel persistence tests",
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.cursor = 1 // option 2 selected, like the screenshot
	out.Reset()
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with option 2 selected should hide hardware cursor (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_ViewportModeWithSoftwareCursorHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay with software cursor should keep hardware cursor hidden (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_AfterSoftwareCursorHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	cursor := 0
	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: &cursor})
	out.Reset()

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	rs := newRawSelector(nil, r)
	overlay := newApprovalOverlay(context.Background(), &out, rs, req, nil)
	overlay.renderViewport()

	rendered := out.String()
	if strings.Contains(rendered, "\x1b[?25h") {
		t.Fatalf("approval overlay after software cursor should keep hardware cursor hidden (no \\x1b[?25h), got:\n%s", rendered)
	}
}

func TestApprovalOverlay_RunLoopHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	// Keys must arrive after the overlay's first paint: bytes queued earlier are
	// pre-open input that Run intentionally discards.
	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForPaint(t)
	// The no-decisions fallback is the No input row (plan 129): the first
	// Enter opens its editor, an empty second Enter refuses without words.
	if _, err := writeEnd.Write([]byte{'\r', '\r'}); err != nil {
		t.Fatalf("write Enter: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	rendered := out.String()
	footerIdx := strings.Index(rendered, "? for keys")
	if footerIdx < 0 {
		t.Fatalf("overlay output should show footer; got:\n%s", rendered)
	}
	// Look at the segment after the footer for any show-cursor sequence while
	// the overlay is still on screen (before EndOverlay re-shows the composer
	// caret). The footer itself is part of the last overlay line, so anything
	// after it within a reasonable window belongs to the same paint.
	window := rendered[footerIdx:]
	if len(window) > 200 {
		window = window[:200]
	}
	if strings.Contains(window, "\x1b[?25h") {
		t.Fatalf("approval overlay footer should not be followed by hardware cursor show (\\x1b[?25h), got:\n%s", window)
	}
}

func TestApprovalOverlay_RunLoopAfterNavHidesHardwareCursor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	out := newApprovalPaintWriter()
	r := NewRenderer(out, out)
	r.EnableViewportMode()
	r.EnableSoftwareCursor()
	t.Cleanup(r.DisableViewportMode)

	r.RenderComposerState(ComposerRenderState{Text: "hi", Cursor: ptrInt(2)})

	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	t.Cleanup(func() {
		readEnd.Close()
		writeEnd.Close()
	})

	rs := newRawSelector(readEnd, r)
	overlay := newApprovalOverlay(context.Background(), out, rs, req, nil)

	out.clearWriteSignals()
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	out.waitForPaint(t)
	// Move down to option 2, then back to option 1, then confirm — the
	// fallback's only row is the No input row (plan 129), so the confirm
	// opens its editor and an empty Enter refuses without words.
	if _, err := writeEnd.Write([]byte{'j', 'k', '\r', '\r'}); err != nil {
		t.Fatalf("write navigation: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("overlay run failed: %v", err)
	}

	rendered := out.String()
	footerIdx := strings.Index(rendered, "? for keys")
	if footerIdx < 0 {
		t.Fatalf("overlay output should show footer; got:\n%s", rendered)
	}
	// After each navigation re-render the cursor must stay hidden while the
	// overlay is visible. Only the final EndOverlay restore may show it.
	window := rendered[footerIdx:]
	if len(window) > 400 {
		window = window[:400]
	}
	if strings.Contains(window, "\x1b[?25h") {
		t.Fatalf("approval overlay footer should not be followed by hardware cursor show (\\x1b[?25h) while navigating, got:\n%s", window)
	}
}

type signalWriter struct {
	wrote chan struct{}
	once  sync.Once
	mu    sync.Mutex
	buf   strings.Builder
}

func newSignalWriter() *signalWriter {
	return &signalWriter{wrote: make(chan struct{})}
}

func (w *signalWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.wrote)
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

// --- Tests ---

func TestApprovalOverlay_EnterOnAllowOnceApproves(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls -la"}`,
	}
	// cursor starts at 0 (Yes, proceed), Enter commits
	decision, err := runOverlayWithKeys(t, req, []byte{'\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once (no update): %#v", decision)
	}
}

func TestApprovalOverlayRequestPermissionsScopeChoices(t *testing.T) {
	requested := &safety.RequestPermissionsResponse{
		Scope: safety.GrantScopeSession,
		Permissions: safety.RequestPermissionProfile{FileSystem: &safety.FileSystemPermissionProfile{Entries: []safety.FileSystemPermissionEntry{{
			Path: safety.FileSystemPermissionPath{Path: "/tmp/external"}, Access: safety.FileSystemAccessRead,
		}}}},
	}
	req := turn.ToolApprovalRequest{ToolName: "request_permissions", RequestedPermissions: requested}
	turnDecision, err := runOverlayWithKeys(t, req, []byte{'\r'})
	if err != nil || !turnDecision.Approved || turnDecision.RequestPermissionsResponse == nil || turnDecision.RequestPermissionsResponse.Scope != safety.GrantScopeTurn {
		t.Fatalf("turn decision=%+v err=%v", turnDecision, err)
	}
	// Three rows and no reviewer (plan 203): a second row down is "for this
	// session".
	sessionDecision, err := runOverlayWithKeys(t, req, []byte{0x1b, '[', 'B', '\r'})
	if err != nil || !sessionDecision.Approved || sessionDecision.RequestPermissionsResponse == nil || sessionDecision.RequestPermissionsResponse.Scope != safety.GrantScopeSession {
		t.Fatalf("session decision=%+v err=%v", sessionDecision, err)
	}
	denyDecision, err := runOverlayWithKeys(t, req, []byte{'n'})
	if err != nil || !denyDecision.Denied {
		t.Fatalf("deny decision=%+v err=%v", denyDecision, err)
	}
}

func TestApprovalOverlayApplyPatchSessionChoiceCachesAffectedPaths(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "apply_patch",
		ToolInputJSON: `{"patch":"*** Begin Patch\\n*** End Patch","resolved_paths":["/repo/a.go","/repo/b.go"]}`,
	}
	decision, err := runOverlayWithKeys(t, req, []byte{0x1b, '[', 'B', '\r'})
	if err != nil || !decision.Approved || decision.Update == nil {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	if decision.Update.Destination != safety.DestinationSession || decision.Update.Behavior != safety.BehaviorAllow || len(decision.Update.Rules) != 2 {
		t.Fatalf("unexpected update: %+v", decision.Update)
	}
	for _, rule := range decision.Update.Rules {
		if rule.ToolName != "apply_patch" || !rule.BypassSandbox {
			t.Fatalf("unexpected rule: %+v", rule)
		}
	}
}

func TestApprovalOverlay_EscCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"rm -rf"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{0x1b})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Cancelled {
		t.Fatalf("expected cancelled: %#v", decision)
	}
}

func TestApprovalOverlay_CtrlCCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{0x03})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Cancelled {
		t.Fatalf("expected cancelled via Ctrl+C: %#v", decision)
	}
}

func TestApprovalOverlay_YShortcutApprovesAllowOnce(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{'y'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once via y: %#v", decision)
	}
}

func TestApprovalOverlay_NShortcutCancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"echo hi"}`}
	// n opens the No row's editor; an empty Enter is the refusal without
	// words (plan 129).
	decision, err := runOverlayWithKeys(t, req, []byte{'n', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Denied || !decision.Cancelled {
		t.Fatalf("expected cancelled via n + empty enter: %#v", decision)
	}
}

func TestApprovalOverlayWebSearchUsesReadableQueryWithoutJSON(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:        "web_search",
		ToolInputJSON:   `{"query":"latest Go release notes","limit":5}`,
		PermissionInput: `{"query":"latest Go release notes","limit":5}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Web search approval",
		"Forebrain Harness wants to search the public web.",
		"Query: latest Go release notes",
		"Maximum results: 5",
		"Yes, search the web",
		"No",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web search overlay missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "don't search") {
		t.Fatalf("the No row is one word now (plan 129):\n%s", plain)
	}
	if strings.Contains(plain, `{"query"`) || strings.Contains(plain, `"limit"`) {
		t.Fatalf("web search overlay exposed raw JSON:\n%s", plain)
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"query"`) || strings.Contains(plain, `"limit"`) {
		t.Fatalf("web search explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlayWebFetchShowsThePageAsTheSubject(t *testing.T) {
	// The arguments carry the two keys older models still send (prompt,
	// max_bytes): the panel must read the page and nothing else from them.
	req := turn.ToolApprovalRequest{
		ToolName:      "web_fetch",
		ToolInputJSON: `{"url":"https://example.com/pricing","prompt":"Summarize the pricing tiers","max_bytes":1048576}`,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionCancel},
		},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Would you like me to fetch this page from the public web?",
		"https://example.com/pricing",
		"Yes, fetch the page",
		"No",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web fetch overlay missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "don't fetch") {
		t.Fatalf("the No row is one word now (plan 129):\n%s", plain)
	}
	for _, forbidden := range []string{
		"Web fetch approval",
		"Request details are unavailable",
		"Host:",
		`{"url"`,
		`"prompt"`,
		`"max_bytes"`,
		"URL:",
		"Instruction:",
		"Maximum download:",
		"Markdown",
		"Tool: web_fetch",
	} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("web fetch overlay must not show %q:\n%s", forbidden, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"https://example.com/pricing",
		"Access: Public web",
		"Redirects:",
		"Fails:",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("web fetch explain pane missing %q:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{"Host:", `{"url"`} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("web fetch explain pane must not show %q:\n%s", forbidden, plain)
		}
	}
}

// browser_act's card states the one action and the one site it is about, in
// the main body rather than only behind ctrl+e; the gate payload's own
// summary and rule keys stay out of it (plan 555).
func TestApprovalOverlayBrowserActShowsActionAndSite(t *testing.T) {
	req, _, _ := turn.BuildToolApprovalRequest(turn.ApprovalSource{
		SessionID:  "s",
		ToolName:   "browser_act",
		ActionKind: "browser_act",
		ToolInput: map[string]any{
			"action":       "tab_open",
			"url":          "https://example.com",
			"summary":      "tab_open https://example.com",
			"rule_content": "domain:example.com",
		},
	}, nil)
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{"Action: tab_open", "Site: https://example.com"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("browser_act overlay missing %q:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{"Rule content:", "Summary:"} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("browser_act overlay must not show %q:\n%s", forbidden, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"Action: tab_open", "Site: https://example.com"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("browser_act explain pane missing %q:\n%s", want, plain)
		}
	}
}

func TestApprovalOverlayWebFetchShowsALongURLEntirelyWithoutEllipsis(t *testing.T) {
	url := "https://example.com/docs/2026/very-long-path-segment-without-spaces-that-exceeds-the-overlay-width/and-more/segments?query=1"
	req := turn.ToolApprovalRequest{
		ToolName:      "web_fetch",
		ToolInputJSON: `{"url":"` + url + `"}`,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(48)
	plain := stripANSI(strings.Join(lines, ""))

	if !strings.Contains(plain, url) {
		t.Fatalf("long URL must survive whole across the wrapped lines:\n%s", plain)
	}
	for _, ellipsis := range []string{"…", "..."} {
		if strings.Contains(plain, ellipsis) {
			t.Fatalf("long URL was shortened with %q:\n%s", ellipsis, plain)
		}
	}
}

func TestApprovalOverlayGenericToolInputReadsAsFieldsNotJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "mcp__demo__search",
		ToolInputJSON: `{"query":"deploy","options":{"limit":10,"exact":true},"tags":["a","b"],"empty":"","items":[{"name":"x"}]}`,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionCancel},
		},
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		// The title is the question in the reader's words; the tool's own
		// name is the engine's label for the call (owner 2026-12-05).
		"Call search on demo?",
		"Query: deploy",
		"Options:",
		"Limit: 10",
		"Exact: true",
		"Tags: a, b",
		"Empty: (empty)",
		"Items:",
		"- Name: x",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("generic tool overlay missing %q:\n%s", want, plain)
		}
	}
	for _, forbidden := range []string{`{"`, `"query"`, `"options"`, "Tool: ", "mcp__demo__search"} {
		if strings.Contains(plain, forbidden) {
			t.Fatalf("generic tool overlay exposed raw JSON (%s):\n%s", forbidden, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"query"`) {
		t.Fatalf("generic tool explain pane exposed raw JSON:\n%s", plain)
	}
}

// A write to a protected path is asked about rather than refused, so the overlay
// has to say what makes the path special: without it the user sees a diff and a
// path that look like any other write and cannot tell why they were stopped.
func TestApprovalOverlayShowsWhyAProtectedWriteWasStopped(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "write_file",
		ToolInputJSON: `{"file_path":"/home/u/.forebrain/skills/release/SKILL.md","resolved_file_path":"/home/u/.forebrain/skills/release/SKILL.md","content":"# Release\n","force_tool_approval":true,"approval_reason":"protected_path","justification":"Writing /home/u/.forebrain/skills/release/SKILL.md changes the \"release\" skill, whose files this session loads its instructions from."}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Create this file?",
		"Path: /home/u/.forebrain/skills/release/SKILL.md",
		"Reason: Writing",
		"loads its instructions from",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("protected-write overlay missing %q:\n%s", want, plain)
		}
	}
}

// An ordinary write carries no such reason and must not grow an empty row.
func TestApprovalOverlayOrdinaryWriteHasNoReasonLine(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "write_file",
		ToolInputJSON: `{"file_path":"/src/main.go","resolved_file_path":"/src/main.go","content":"package main\n"}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	if plain := stripANSI(strings.Join(lines, "\n")); strings.Contains(plain, "Reason:") {
		t.Fatalf("ordinary write overlay grew a reason row:\n%s", plain)
	}
}

// A permission request may carry the network alone. Its profile then has no
// file-system part, and the overlay used to read that part unconditionally —
// a nil dereference that took the terminal down on the request — while never
// naming the one thing a yes granted.
func TestApprovalOverlayNetworkOnlyPermissionRequestNamesTheNetwork(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName: "request_permissions",
		RequestedPermissions: &safety.RequestPermissionsResponse{
			Permissions: safety.RequestPermissionProfile{Network: safety.NewNetworkPermissionProfile(true)},
			Scope:       safety.GrantScopeTurn,
		},
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{"Network: yes", "Yes, grant these permissions for this turn"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("network-only permission overlay missing %q:\n%s", want, plain)
		}
	}
}

// TestApprovalOverlaySkillPublishAsksAboutTheSkill pins the publish panel (plan
// 425 D6): a title for the skill, the question and the note in the body, and an
// Explain pane that adds the one fact the answer turns on. The tool's name and
// its JSON rows are all absent — a publish touches none of that. (The raw
// "Sandbox:" mode line the explain pane once carried is gone for every tool.)
func TestApprovalOverlaySkillPublishAsksAboutTheSkill(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "skill_publish",
		ToolInputJSON: `{"name":"run-forebrain","note":"fix driver","draft_path":"/w/skills/.drafts/run-forebrain/SKILL.md"}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Publish skill",
		"Publish run-forebrain as its next version",
		"Note: fix driver",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("publish overlay missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{"skill_publish", "draft_path", "Tool: ", "Sandbox:"} {
		if strings.Contains(plain, raw) {
			t.Fatalf("publish overlay exposed %q:\n%s", raw, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(80)
	plain = stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Publish run-forebrain as its next version",
		"Note: fix driver",
		"It takes effect in the next session",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("publish explain pane missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{"skill_publish", "Sandbox:", "draft_path"} {
		if strings.Contains(plain, raw) {
			t.Fatalf("publish explain pane exposed %q:\n%s", raw, plain)
		}
	}
}

func TestApprovalOverlayMemoryNoteRendersMarkdownWithoutRawJSON(t *testing.T) {
	note := "## User preference\n\n- Prefer **concise** updates."
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":"user-profile.md","note":"## User preference\n\n- Prefer **concise** updates."}`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(80)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Memory note approval",
		"Action: Save durable memory note",
		"Filename: user-profile.md",
		"Note preview:",
		"User preference",
		"Prefer concise updates.",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("memory-note overlay missing %q:\n%s", want, plain)
		}
	}
	for _, raw := range []string{`"filename"`, `"note"`, `\n`, "Input: {", note} {
		if strings.Contains(plain, raw) {
			t.Fatalf("memory-note overlay exposed raw payload %q:\n%s", raw, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(80)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `"note"`) || strings.Contains(plain, `\n`) || strings.Contains(plain, "Tool input:") {
		t.Fatalf("memory-note explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlayMemoryNoteMalformedInputUsesSafeFallback(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "memories_add_ad_hoc_note",
		ToolInputJSON: `{"filename":`,
	})
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(60)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "Memory note details are unavailable.") {
		t.Fatalf("missing malformed-input fallback:\n%s", plain)
	}
	if strings.Contains(plain, `{"filename":`) {
		t.Fatalf("malformed raw JSON leaked:\n%s", plain)
	}
}

func TestApprovalOverlay_DownArrowThenEnterPersistsSuggestedPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:             "Bash",
		ToolInputJSON:        `{"command":"go test ./..."}`,
		PermissionToolName:   "Bash",
		ExactRuleContent:     "go test ./...",
		PrefixRuleContent:    "go test:*",
		SuggestedDestination: safety.DestinationOperatorRules,
	}
	// Down once selects the remember prefix choice.
	keys := []byte{0x1b, '[', 'B', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected command memory update: %#v", decision)
	}
	if decision.Update.Destination != safety.DestinationOperatorRules {
		t.Fatalf("expected operator rules destination, got %s", decision.Update.Destination)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].RuleContent != "" ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test"}) {
		t.Fatalf("expected prefix rule, got %#v", decision.Update.Rules)
	}
}

func TestApprovalOverlay_NumberKey3Cancels(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Key 3 selects the No input row; Enter opens its editor and an empty
	// Enter refuses without words (plan 129).
	decision, err := runOverlayWithKeys(t, req, []byte{'3', '\r', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if decision.Denied || !decision.Cancelled {
		t.Fatalf("expected cancelled via key 3: %#v", decision)
	}
}

func TestApprovalOverlay_OutOfRangeNumberKeepsSelection(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	decision, err := runOverlayWithKeys(t, req, []byte{'5', '\r'})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Denied || decision.Cancelled {
		t.Fatalf("expected unchanged allow selection via key 5: %#v", decision)
	}
}

func TestApprovalOverlay_CtrlEToggleDoesNotChangeDecision(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls -la"}`,
	}
	// Ctrl+E to show explain, Ctrl+E to hide, then Enter on option 0 (Yes, proceed)
	keys := []byte{0x05, 0x05, '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once unchanged after Ctrl+E: %#v", decision)
	}
}

func TestApprovalOverlay_DescriptionRenderedWhenSet(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"command -v forebrain","description":"Check Forebrain Harness availability"}`,
		Description:   "Check Forebrain Harness availability",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "Check Forebrain Harness availability") {
		t.Fatalf("description not rendered; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_ShellApprovalReasonExplainsSandboxEscalation(t *testing.T) {
	reason := "This command was blocked: listen tcp 127.0.0.1:0: bind: operation not permitted. Allow it to run with full access?"
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"go test ./... -count=1","sandbox_permissions":"require_escalated"}`,
		Reason:        reason,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	lines, _ := overlay.buildApprovalContent(120)
	// The reason is folded at word boundaries, so it is read back with its
	// folds as the spaces they replaced.
	plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	for _, want := range []string{"Reason: This command was blocked", "127.0.0.1:0", "full access?"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("sandbox escalation reason missing %q from overlay:\n%s", want, plain)
		}
	}
}

// TestApprovalOverlay_SandboxAsksSpeakPlainly pins the shell escalation panel
// (owner 2026-12-16): the question names what a yes grants in the picker's own
// words — full access, one write path, the network — and neither the sandbox
// concept nor the engine's profile names appear anywhere on the panel.
func TestApprovalOverlay_SandboxAsksSpeakPlainly(t *testing.T) {
	cases := []struct {
		name      string
		inputJSON string
		reason    string
		wantTitle string
	}{
		{
			name:      "the model asked for more reach",
			inputJSON: `{"command":"echo gate-approve","sandbox_permissions":"require_escalated"}`,
			reason:    "explore approval overlay",
			wantTitle: "Run this command with full access?",
		},
		{
			name:      "a refused command retries on the host",
			inputJSON: `{"command":"go test ./...","sandbox_permissions":"require_escalated","approval_reason":"sandbox_denied","sandbox_denial_reason":"listen tcp 127.0.0.1:0: bind: operation not permitted"}`,
			wantTitle: "Run this command with full access?",
		},
		{
			name:      "a scoped retry gains one write path",
			inputJSON: `{"command":"cp x /tmp/out","scoped_sandbox_retry":true,"additional_permissions":{"file_system":{"entries":[{"access":"write","path":{"path":"/tmp/out"}}]}}}`,
			wantTitle: "Let this command write /tmp/out and try again?",
		},
		{
			name:      "a scoped retry gains the network",
			inputJSON: `{"command":"curl example.com","scoped_sandbox_retry":true,"additional_permissions":{"network":{"enabled":true}}}`,
			wantTitle: "Let this command reach the network and try again?",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: tc.inputJSON, Reason: tc.reason}
			overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
			lines, _ := overlay.buildApprovalContent(120)
			plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
			if !strings.Contains(plain, tc.wantTitle) {
				t.Fatalf("title %q missing from panel:\n%s", tc.wantTitle, plain)
			}
			if strings.Contains(strings.ToLower(plain), "sandbox") {
				t.Fatalf("panel exposed the sandbox concept:\n%s", plain)
			}
		})
	}
	// A read-only worker's command: the panel states what a yes grants without
	// naming the engine's profiles.
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"touch out.txt"}`, ProfileElevation: true}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	lines, _ := overlay.buildApprovalContent(120)
	plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), " ")
	if !strings.Contains(plain, "A yes lets this one command write files in the workspace.") {
		t.Fatalf("elevation fact missing from panel:\n%s", plain)
	}
	if strings.Contains(strings.ToLower(plain), "sandbox") {
		t.Fatalf("elevation panel exposed the sandbox concept:\n%s", plain)
	}
}

func TestApprovalOverlay_DescriptionSuppressedWhenEmpty(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
		Description:   "",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Description:") {
		t.Fatalf("description row should be absent when empty; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_FileMutationLabels(t *testing.T) {
	tests := []struct {
		name string
		tool string
	}{
		{name: "edit internal", tool: "edit_file"},
		{name: "edit alias", tool: "Edit"},
		{name: "write internal", tool: "write_file"},
		{name: "write alias", tool: "Write"},
		{name: "multi edit internal", tool: "multi_edit"},
		{name: "multi edit alias", tool: "MultiEdit"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := turn.ToolApprovalRequest{
				ToolName:           tt.tool,
				PermissionToolName: tt.tool,
				PermissionInput:    "internal/memories/pollution_test.go",
				ExactRuleContent:   "internal/memories/pollution_test.go",
				PrefixRuleContent:  "internal/memories/*",
			}
			choices := buildOverlayChoices(withServiceDecisions(req), 0)
			want := []string{
				"Yes, proceed",
				"Yes, and don't ask again for these files",
				"No",
			}
			if len(choices) != len(want) {
				t.Fatalf("choices = %d, want %d", len(choices), len(want))
			}
			for i, label := range want {
				if choices[i].label != label {
					t.Errorf("choice %d = %q, want %q", i+1, choices[i].label, label)
				}
			}
		})
	}
}

func TestApprovalOverlay_FileMutationSessionChoice(t *testing.T) {
	choices := buildOverlayChoices(withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "write_file",
		PermissionToolName: "write_file",
		ExactRuleContent:   "forebrain.yaml",
	}), 0)
	if got, want := choices[1].label, "Yes, and don't ask again for these files"; got != want {
		t.Fatalf("session label = %q, want %q", got, want)
	}
	if choices[1].dst != safety.DestinationSession {
		t.Fatalf("destination = %q, want session", choices[1].dst)
	}
}

func TestApprovalOverlay_FileMutationDoesNotOfferRuleAmendment(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "edit_file",
		PermissionToolName: "edit_file",
		ExactRuleContent:   "internal/memories/pollution_test.go",
		PrefixRuleContent:  "internal/memories/*",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.cursor = 1
	overlay.showHelp = true
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := strings.Join(lines, "\n")
	for _, want := range []string{
		"y / Y      Yes, proceed (option 1)",
		"n / N      No (option 3)",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered help missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "Tab        amend") {
		t.Fatalf("file mutation approval exposed rule amendment:\n%s", rendered)
	}
}

// TestApprovalOverlayRendersEveryChangedLine guards the property the overlay
// exists for: the user can read the whole change before approving it. The
// per-file auto-collapse is /diff's scrollback policy and must not reach a
// modal that asks for a decision — a file just past the threshold used to
// render as "▸ … (collapsed — 57 changed lines)" with no way to expand it.
func TestApprovalOverlayRendersEveryChangedLine(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 57), nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	if strings.Contains(plain, "collapsed") {
		t.Fatalf("approval overlay collapsed the diff it is asking about:\n%s", plain)
	}
	if strings.Contains(plain, "▸") {
		t.Fatalf("approval overlay showed a collapsed-file chevron:\n%s", plain)
	}
	for _, want := range []string{"const added000", "const added028", "const added056"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("approval overlay dropped %q from the diff:\n%s", want, plain)
		}
	}
	// The decision rows must still be part of the block, below the diff.
	if !strings.Contains(plain, "Yes, proceed") {
		t.Fatalf("approval overlay lost its options:\n%s", plain)
	}
}

// TestApprovalOverlayKeepsStyledRenderOnHugeDiff pins the removal of the old
// 500-line plain-text fallback: size changes nothing about how the diff is
// rendered, because the overlay scrolls and the render is cached.
func TestApprovalOverlayKeepsStyledRenderOnHugeDiff(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 900), nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	if strings.Contains(plain, "@@ ") || strings.Contains(plain, "+++ ") {
		t.Fatalf("huge diff fell back to raw unified-diff text:\n%s", firstLines(plain, 6))
	}
	if !strings.Contains(plain, "const added899") {
		t.Fatalf("huge diff was truncated before its last line:\n%s", firstLines(plain, 6))
	}
}

// TestApprovalOverlayCachesDiffBody covers the reason the size cap could be
// deleted: buildApprovalContent runs on every keystroke, so the styled render
// must happen once per width/theme instead of per key.
func TestApprovalOverlayCachesDiffBody(t *testing.T) {
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, editApprovalRequest(t, 57), nil)
	if _, _ = overlay.buildApprovalContent(100); !overlay.diffBody.valid {
		t.Fatalf("first render did not populate the diff cache")
	}

	// Poison the cache: a second render at the same width must reuse it.
	overlay.diffBody.lines = []string{"CACHED-BODY"}
	lines, _ := overlay.buildApprovalContent(100)
	if !strings.Contains(strings.Join(lines, "\n"), "CACHED-BODY") {
		t.Fatalf("second render re-rendered the diff instead of reusing the cache")
	}

	// A width change must invalidate it, or a resize would keep stale rows.
	lines, _ = overlay.buildApprovalContent(120)
	if strings.Contains(strings.Join(lines, "\n"), "CACHED-BODY") {
		t.Fatalf("width change reused the diff rendered for the old width")
	}
}

// TestApprovalOverlayScrollKeysReleaseTheOptionAnchor checks the halves of the
// scroll contract: keys that change the selection re-anchor the block on its
// option rows, and the scroll keys — whose whole purpose is to move away from
// them — do not.
func TestApprovalOverlayScrollKeysReleaseTheOptionAnchor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), editApprovalRequest(t, 57), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()
	if !overlay.keepOptionsInView {
		t.Fatalf("a freshly opened overlay must show its options")
	}
	// The overlay opens pinned to the end of its content, so the keys are walked
	// in an order where each one has somewhere to go: up a page, back down a
	// page, up to the top, back down to the bottom. The anchor is re-armed
	// without repainting, which would pin the content back to the end.
	for _, key := range []parsedKey{{kind: rawKeyPageUp}, {kind: rawKeyPageDown}, {kind: rawKeyHome}, {kind: rawKeyEnd}} {
		overlay.keepOptionsInView = true
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("scroll key %v ended the overlay", key.kind)
		}
		if overlay.keepOptionsInView {
			t.Fatalf("scroll key %v snapped the overlay back to its options", key.kind)
		}
	}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyDown}); done {
		t.Fatalf("selection key ended the overlay")
	}
	if !overlay.keepOptionsInView {
		t.Fatalf("moving the selection must bring the options back into view")
	}
}

// The reviewer picker takes the page keys too, and until they released the
// anchor the render that followed each one pinned the overlay straight back to
// the end of its content, which made both keys look dead.
func TestPlanReviewPickerScrollKeysReleaseTheOptionAnchor(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	req := exitPlanReviewRequest(t, "# Plan\n\n"+strings.Repeat("- a step of the plan\n", 60))
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(req), nil)
	overlay.resetFocusForOpen()
	overlay.enterPlanReviewMode()
	overlay.renderViewport()

	r.mu.Lock()
	pinned := r.overlayScrollOffset
	r.mu.Unlock()
	if pinned == 0 {
		t.Fatalf("the fixture must be tall enough to scroll")
	}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyPageUp}); done {
		t.Fatal("PageUp ended the overlay")
	}
	if overlay.keepOptionsInView {
		t.Fatal("PageUp in the reviewer picker must release the option anchor")
	}
	overlay.renderViewport()
	r.mu.Lock()
	scrolled := r.overlayScrollOffset
	r.mu.Unlock()
	if scrolled >= pinned {
		t.Fatalf("the render after PageUp pinned the overlay back to %d, want it above the pinned %d", scrolled, pinned)
	}
}

// A reviewer list taller than the overlay was pinned to the end of the content
// on every key, the way the short verdict list is, so the rows at its top — and
// the selection with them — were scrolled off the overlay: Down hid models 1 and
// 2 along with the arrow. The picker opens on its question and then scrolls
// only as far as the selection needs, in both directions — taking the question
// along at the first model and the key hint along at the last, which a scroll
// to the bare selection would leave off screen.
func TestPlanReviewPickerKeepsTheSelectionOnScreen(t *testing.T) {
	r := newComposerRenderer(t, 100, 30)
	req := exitPlanReviewRequest(t, "# Plan\n\n"+strings.Repeat("- a step of the plan\n", 10))
	req.PlanReviewModels = nil
	for i := 1; i <= 21; i++ {
		req.PlanReviewModels = append(req.PlanReviewModels, turn.PlanReviewModelOption{
			Provider: "opencode-go",
			Model:    fmt.Sprintf("model-%02d", i),
			Current:  i == 12,
		})
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(req), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()
	press := func(key parsedKey) string {
		t.Helper()
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("key %v ended the overlay", key.kind)
		}
		overlay.renderViewport()
		return paintedScreen(r)
	}
	const question = "Which model should review this plan?"
	// The rows carry the picker's cursor and the name, in two columns, with no
	// row number: a model is named, not numbered.
	selected := func(i int) string { return fmt.Sprintf("%s opencode-go/model-%02d", selectorCursorGlyph, i) }
	plainRow := func(i int) string { return fmt.Sprintf("  opencode-go/model-%02d", i) }

	screen := press(parsedKey{kind: rawKeyRune, r: 'm'})
	if !overlay.planReviewPicking {
		t.Fatal("m must open the reviewer picker")
	}
	if !strings.Contains(screen, question) || !strings.Contains(screen, selected(1)) {
		t.Fatalf("the picker must open on its question with model 1 selected:\n%s", screen)
	}

	screen = press(parsedKey{kind: rawKeyDown})
	if !strings.Contains(screen, selected(2)) {
		t.Fatalf("Down scrolled the selection off the overlay:\n%s", screen)
	}
	if !strings.Contains(screen, plainRow(1)) || !strings.Contains(screen, question) {
		t.Fatalf("Down moved a selection that was already on screen, hiding the rows above it:\n%s", screen)
	}
	for i := 3; i <= 21; i++ {
		if screen = press(parsedKey{kind: rawKeyDown}); !strings.Contains(screen, selected(i)) {
			t.Fatalf("model %d selected but not on screen:\n%s", i, screen)
		}
	}
	const hint = "esc to go back enter to request the review"
	if strings.Contains(screen, question) || !strings.Contains(screen, hint) {
		t.Fatalf("the last model must scroll the question away and bring the key hint along:\n%s", screen)
	}
	for i := 20; i >= 1; i-- {
		if screen = press(parsedKey{kind: rawKeyUp}); !strings.Contains(screen, selected(i)) {
			t.Fatalf("model %d selected but not on screen:\n%s", i, screen)
		}
	}
	if !strings.Contains(screen, question) || strings.Contains(screen, hint) {
		t.Fatalf("the first model must scroll the key hint away and bring the question along:\n%s", screen)
	}
}

// An overlay that already fits on screen has nowhere to scroll, so a scroll key
// must leave it anchored: releasing the anchor would stop pinning the option
// rows to the bottom, and in the feedback field it would hide the caret, both
// for a gesture that moved nothing.
func TestApprovalOverlayScrollKeysKeepTheAnchorWhenNothingMoves(t *testing.T) {
	setForcedTermSize(80, 40)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	overlay := newApprovalOverlay(context.Background(), io.Discard, newRawSelector(nil, r), withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}), nil)
	overlay.resetFocusForOpen()
	overlay.renderViewport()

	for _, key := range []parsedKey{{kind: rawKeyPageUp}, {kind: rawKeyPageDown}, {kind: rawKeyHome}, {kind: rawKeyEnd}} {
		if _, done := overlay.handleKey(key); done {
			t.Fatalf("scroll key %v ended the overlay", key.kind)
		}
		if !overlay.keepOptionsInView {
			t.Fatalf("scroll key %v released the anchor on an overlay that cannot scroll", key.kind)
		}
	}
}

func firstLines(s string, n int) string {
	rows := strings.Split(s, "\n")
	if len(rows) > n {
		rows = rows[:n]
	}
	return strings.Join(rows, "\n")
}

func TestApprovalOverlay_AlwaysLabelShowsPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:          "Bash",
		ToolInputJSON:     `{"command":"go test ./..."}`,
		PrefixRuleContent: "go test:*",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for commands that start with `go test`" {
		t.Fatalf("persistent label = %q, want prefix label", choices[1].label)
	}
	if choices[2].label != "No" || !choices[2].feedbackInput {
		t.Fatalf("cancel label = %q feedbackInput=%v, want the No input row (plan 129)", choices[2].label, choices[2].feedbackInput)
	}
}

// A compound command whose clauses yield no prefix at all offers the command
// itself instead of leaving "yes, this once" as the only way to approve it.
func TestApprovalOverlay_ExactCommandChoicePersistsThatCommandOnly(t *testing.T) {
	command := "gofmt -w internal/a.go && rm -rf /tmp/x"
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ToolInputJSON:      `{"command":"gofmt -w internal/a.go && rm -rf /tmp/x"}`,
		ExactRuleContent:   command,
		BypassSandbox:      true,
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d: %#v", len(choices), choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q", choices[1].label)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil || len(decision.Update.Rules) != 1 {
		t.Fatalf("decision did not persist a rule: %#v", decision)
	}
	rule := decision.Update.Rules[0]
	if decision.Update.Destination != safety.DestinationOperatorRules ||
		rule.Command != command || rule.RuleContent != "" || len(rule.CommandPrefix) != 0 || !rule.BypassSandbox {
		t.Fatalf("remembered rule = %+v (destination %q)", rule, decision.Update.Destination)
	}
	if msg, ok := approvalConfirmationText(req, decision); !ok || msg != "You approved forebrain to always run "+command {
		t.Fatalf("confirmation = %q (%v)", msg, ok)
	}
}

// Every persistent choice that covers one command and nothing else says so in
// the same words, whatever that command looks like. The command is displayed
// in full above the choices, so a row that repeated it added nothing and, on
// a long one, wrapped over several lines.
func TestApprovalOverlay_OneCommandScopeHasOneWording(t *testing.T) {
	const want = "Yes, and don't ask again for this command"
	for _, command := range []string{
		"gofmt -w internal/a.go && rm -rf /tmp/x",
		"gofmt -w internal/a.go && rm -rf /tmp/scratch/build/artifacts/generated/output",
		"gofmt -w internal/foo.go internal/bar.go",
		"sudo ls",
	} {
		req := withServiceDecisions(turn.ToolApprovalRequest{
			ToolName:           "Bash",
			PermissionToolName: "Bash",
			ToolInputJSON:      `{"command":` + quoteJSON(t, command) + `}`,
			ExactRuleContent:   command,
			BypassSandbox:      true,
		})
		choices := buildOverlayChoices(req, 0)
		if len(choices) != 3 || choices[1].label != want {
			t.Fatalf("%q persistent label = %q", command, choices[1].label)
		}
	}
}

// The model wraps its real work in the same scaffolding every call — an
// `export VAR=$(...)` in front, a `| tail -N` behind — and only the middle
// clause varies. The engine allows a compound command only when every clause
// that is not known-safe matches a rule of its own, so the persistent row has
// to store one rule per clause: the scaffolding verbatim, the work as a prefix.
// A single rule naming one clause would leave the prompt returning forever.
func TestApprovalOverlay_CompoundCommandPersistsOneRulePerClause(t *testing.T) {
	command := `export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean install -DskipTests 2>&1 | tail -12`
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ToolInputJSON:      `{"command":` + quoteJSON(t, command) + `}`,
		ExactRuleContent:   command,
		BypassSandbox:      true,
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d: %#v", len(choices), choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command or its `mvn clean` variants" {
		t.Fatalf("persistent label = %q", choices[1].label)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("decision did not persist a rule: %#v", decision)
	}
	want := []safety.PermissionRuleValue{
		{ToolName: "Bash", Command: "export JAVA_HOME=$(/usr/libexec/java_home -v 17)", BypassSandbox: true},
		{ToolName: "Bash", CommandPrefix: []string{"mvn", "clean"}, BypassSandbox: true},
	}
	if len(decision.Update.Rules) != len(want) {
		t.Fatalf("persisted rules = %+v", decision.Update.Rules)
	}
	for i, rule := range decision.Update.Rules {
		if rule.Command != want[i].Command || rule.RuleContent != want[i].RuleContent ||
			!slices.Equal(rule.CommandPrefix, want[i].CommandPrefix) || !rule.BypassSandbox {
			t.Fatalf("rule %d = %+v, want %+v", i, rule, want[i])
		}
	}
	// The remembered set is what the engine needs to stop asking: the same
	// command with a different pager, and a different mvn goal, both pass.
	store := safety.NewStore()
	store.ReplaceRules(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules)
	engine := &safety.Engine{}
	for _, next := range []string{
		command,
		`export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean install -DskipTests 2>&1 | tail -4`,
		`export JAVA_HOME=$(/usr/libexec/java_home -v 17) && mvn clean package -q 2>&1 | head -20`,
	} {
		if d := engine.EvaluateForSession(store, "", "Bash", next); d.Behavior != safety.BehaviorAllow {
			t.Fatalf("%q evaluated as %s/%s, want allow", next, d.Behavior, d.Reason)
		}
	}
}

// The confirmation names the approved command in full, so the sink — not the
// text builder — is what keeps it inside three display lines. Drives
// printApprovalConfirmation so removing the cap fails the test.
func TestApprovalSink_ConfirmationIsCappedAtThreeLines(t *testing.T) {
	setForcedTermSize(80, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	command := "git commit -m \"" + strings.Repeat("重构 approval ", 30) + "\""
	req, decision := exactCommandApproval(command)

	var buf bytes.Buffer
	NewInteractiveApprovalSinkWithTTY(&buf, nil).printApprovalConfirmation(req, decision)

	out := strings.TrimSpace(buf.String())
	lines := strings.Split(out, "\r\n")
	if len(lines) != approvalConfirmationMaxLines {
		t.Fatalf("expected %d display lines, got %d: %q", approvalConfirmationMaxLines, len(lines), out)
	}
	if !strings.HasSuffix(out, "…") {
		t.Fatalf("truncated confirmation missing ellipsis: %q", out)
	}
	if !strings.Contains(out, "always run git commit") {
		t.Fatalf("confirmation does not name the command: %q", out)
	}
	for _, line := range lines {
		if w := displayLineWidth(line); w > forcedTermWidth {
			t.Fatalf("line of %d columns exceeds the %d-column terminal: %q", w, forcedTermWidth, line)
		}
	}
}

// The approved command is model-authored, so it can carry terminal escapes and
// newlines. None of it may reach the terminal verbatim: a surviving CSI/OSC
// repaints or retitles the terminal, and an ESC also defeats the wrapper's
// width math, which is what the three-line cap rides on.
func TestApprovalSink_ConfirmationStripsTerminalControlSequences(t *testing.T) {
	setForcedTermSize(80, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	command := "echo hi\x1b[2J\x1b]0;pwned\x07 && \rrm -rf /\nsecond line\ttabbed‮gnitirw"
	req, decision := exactCommandApproval(command)

	var buf bytes.Buffer
	NewInteractiveApprovalSinkWithTTY(&buf, nil).printApprovalConfirmation(req, decision)

	// The leading ✔ is styled by the sink itself; strip that known-good SGR
	// pair before asserting no escapes survived from the command.
	out := strings.ReplaceAll(strings.ReplaceAll(buf.String(), "\x1b[32m", ""), "\x1b[0m", "")
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("escape sequence survived into the confirmation: %q", out)
	}
	// CRLF is the sink's own line separator; what must not survive is any
	// control character carried in from the command.
	body := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", " ")
	for _, bad := range []string{"\x07", "\n", "\r", "\t", "‮", "[2J", "0;pwned"} {
		if strings.Contains(body, bad) {
			t.Fatalf("control payload %q survived: %q", bad, out)
		}
	}
	if !strings.Contains(out, "echo hi") || !strings.Contains(out, "rm -rf /") {
		t.Fatalf("sanitizing dropped the command text itself: %q", out)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\r\n"); len(lines) > approvalConfirmationMaxLines {
		t.Fatalf("expected at most %d lines, got %d: %q", approvalConfirmationMaxLines, len(lines), out)
	}
}

func TestApprovalOverlay_WebFetchRemembersTheHost(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "WebFetch",
		PermissionToolName: "WebFetch",
		ToolInputJSON:      `{"url":"https://example.com/docs"}`,
		ExactRuleContent:   "https://example.com/docs",
		PrefixRuleContent:  "domain:example.com",
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 || choices[1].label != "Yes, and don't ask again for `example.com`" {
		t.Fatalf("webfetch choices = %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if decision.Update == nil || len(decision.Update.Rules) != 1 ||
		decision.Update.Rules[0].RuleContent != "domain:example.com" ||
		decision.Update.Destination != safety.DestinationLocalSettings {
		t.Fatalf("webfetch decision = %#v", decision)
	}
	if msg, ok := approvalConfirmationText(req, decision); !ok || msg != "You approved forebrain to always fetch example.com" {
		t.Fatalf("confirmation = %q (%v)", msg, ok)
	}
}

// Remembering a browser_act is remembering a site the agent may act on, not a
// page the terminal fetched: the confirmation says so (plan 555).
func TestApprovalOverlay_BrowserActRemembersTheSite(t *testing.T) {
	req, _, _ := turn.BuildToolApprovalRequest(turn.ApprovalSource{
		SessionID:  "s",
		ToolName:   "browser_act",
		ActionKind: "browser_act",
		ToolInput: map[string]any{
			"action":       "tab_open",
			"url":          "https://example.com",
			"summary":      "tab_open https://example.com",
			"rule_content": "domain:example.com",
		},
	}, nil)
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 || choices[1].label != "Yes, and don't ask again for `example.com`" {
		t.Fatalf("browser_act choices = %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if decision.Update == nil || len(decision.Update.Rules) != 1 ||
		decision.Update.Rules[0].RuleContent != "domain:example.com" ||
		decision.Update.Destination != safety.DestinationLocalSettings {
		t.Fatalf("browser_act decision = %#v", decision)
	}
	if msg, ok := approvalConfirmationText(req, decision); !ok || msg != "You approved forebrain to always act on example.com" {
		t.Fatalf("confirmation = %q (%v)", msg, ok)
	}
}

func TestApprovalOverlay_ReadRemembersThePathForTheSession(t *testing.T) {
	req := withServiceDecisions(turn.ToolApprovalRequest{
		ToolName:           "Read",
		PermissionToolName: "Read",
		ToolInputJSON:      `{"file_path":"/tmp/notes.txt"}`,
		ExactRuleContent:   "/tmp/notes.txt",
		PrefixRuleContent:  "/tmp/*",
	})
	choices := buildOverlayChoices(req, 0)
	if len(choices) != 3 || choices[1].label != "Yes, and don't ask again for this file in this session" {
		t.Fatalf("read choices = %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if decision.Update == nil || decision.Update.Destination != safety.DestinationSession ||
		len(decision.Update.Rules) != 1 || decision.Update.Rules[0].RuleContent != "/tmp/notes.txt" {
		t.Fatalf("read decision = %#v", decision)
	}
}

func TestApprovalOverlay_CommandPolicyChoiceUsesServerProposedPrefix(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:             "shell",
		PermissionToolName:   "Bash",
		ToolInputJSON:        `{"command":"go test ./... -run TestX"}`,
		ExactRuleContent:     "go test ./... -run TestX",
		PrefixRuleContent:    "go test:*",
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationOperatorRules},
		SuggestedDestination: safety.DestinationOperatorRules,
		AvailableDecisions: []safety.ApprovalDecisionOption{
			{Decision: safety.DecisionAccept},
			{Decision: safety.DecisionAcceptWithExecPolicyAmendment, ExecPolicyAmendment: safety.ExecPolicyAmendment{"go", "test"}},
			{Decision: safety.DecisionCancel},
		},
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 || !slices.Equal(choices[1].commandPrefix, []string{"go", "test"}) {
		t.Fatalf("choices did not preserve the service proposal: %#v", choices)
	}
	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	if _, done := overlay.handleKey(parsedKey{kind: rawKeyTab}); done {
		t.Fatal("Tab must not commit or edit a command policy amendment")
	}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil || decision.Update.Destination != safety.DestinationOperatorRules ||
		len(decision.Update.Rules) != 1 || !slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"go", "test"}) {
		t.Fatalf("decision did not preserve the server-proposed prefix: %#v", decision)
	}
}

// gofmt has no subcommand, so the prefix derived from the command keeps every
// word of it. Stored as a prefix rule that would still authorize "gofmt -w
// <those files> <anything else>", which is more than the row can promise, so
// the command itself is what gets remembered.
func TestApprovalOverlay_WholeWordPrefixPersistsTheCommandInstead(t *testing.T) {
	command := "gofmt -w internal/foo.go internal/bar.go"
	suggestion := safety.BuildToolApprovalSuggestion("shell", map[string]any{
		"command": command,
	})
	req := turn.ToolApprovalRequest{
		ToolName:             "shell",
		ToolInputJSON:        `{"command":"gofmt -w internal/foo.go internal/bar.go"}`,
		PermissionToolName:   suggestion.PermissionToolName,
		PermissionInput:      suggestion.PermissionInput,
		ExactRuleContent:     suggestion.ExactRuleContent,
		PrefixRuleContent:    suggestion.PrefixRuleContent,
		BypassSandbox:        true,
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationLocalSettings},
		SuggestedDestination: safety.DestinationLocalSettings,
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q, want the single-command label", choices[1].label)
	}
	if len(choices[1].commandPrefix) != 0 {
		t.Fatalf("persistent choice still carries a prefix amendment: %#v", choices[1].commandPrefix)
	}

	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if !decision.Approved || decision.Update == nil {
		t.Fatalf("expected approved persistent update: %#v", decision)
	}
	if len(decision.Update.Rules) != 1 || decision.Update.Rules[0].Command != command ||
		decision.Update.Rules[0].RuleContent != "" || len(decision.Update.Rules[0].CommandPrefix) != 0 ||
		!decision.Update.Rules[0].BypassSandbox {
		t.Fatalf("expected the command persisted as itself, got %#v", decision.Update.Rules)
	}

	// The grant covers the command the user saw and stops there.
	store := safety.NewStore()
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules[0])
	if d := safety.NewEngine().Evaluate(store, "Bash", command); d.Behavior != safety.BehaviorAllow {
		t.Fatalf("the remembered command does not authorize itself: %+v", d)
	}
	if d := safety.NewEngine().Evaluate(store, "Bash", command+" internal/extra.go"); d.Matched != nil {
		t.Fatalf("the grant leaked to a longer command: %+v", d)
	}
}

// The persistent choice for a subcommand-style tool names the reusable part of
// the command. Offering "git --no-pager revert cb9df32f --no-edit" remembered a
// rule for one commit that could never match again.
func TestApprovalOverlay_GitSuggestionDropsInvocationOperands(t *testing.T) {
	command := "git --no-pager revert cb9df32f --no-edit"
	suggestion := safety.BuildToolApprovalSuggestion("shell", map[string]any{"command": command})
	req := turn.ToolApprovalRequest{
		ToolName:             "shell",
		ToolInputJSON:        `{"command":` + quoteJSON(t, command) + `}`,
		PermissionToolName:   suggestion.PermissionToolName,
		PermissionInput:      suggestion.PermissionInput,
		ExactRuleContent:     suggestion.ExactRuleContent,
		PrefixRuleContent:    suggestion.PrefixRuleContent,
		DestinationOptions:   []safety.PermissionDestination{safety.DestinationLocalSettings},
		SuggestedDestination: safety.DestinationLocalSettings,
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 {
		t.Fatalf("expected 3 choices, got %d", len(choices))
	}
	if choices[1].label != "Yes, and don't ask again for commands that start with `git --no-pager revert`" {
		t.Fatalf("persistent label = %q, want the git revert prefix", choices[1].label)
	}
	if !slices.Equal(choices[1].commandPrefix, []string{"git", "--no-pager", "revert"}) {
		t.Fatalf("persistent choice amendment = %#v", choices[1].commandPrefix)
	}

	overlay := &approvalOverlay{out: io.Discard, req: req, options: choices, cursor: 1}
	decision := overlay.commit()
	if len(decision.Update.Rules) != 1 ||
		!slices.Equal(decision.Update.Rules[0].CommandPrefix, []string{"git", "--no-pager", "revert"}) {
		t.Fatalf("persisted rule = %#v", decision.Update.Rules)
	}
	// The rule the user just agreed to has to authorize the command in front of
	// them, and the next revert too.
	store := safety.NewStore()
	store.AddRule(safety.SourceLocalSettings, safety.BehaviorAllow, decision.Update.Rules[0])
	for _, cmd := range []string{command, "git --no-pager revert HEAD~1"} {
		if d := safety.NewEngine().Evaluate(store, "Bash", cmd); d.Behavior != safety.BehaviorAllow {
			t.Errorf("Evaluate(%q) = %q, want allow", cmd, d.Behavior)
		}
	}
}

// "sudo" alone is a banned prefix, so the engine refuses to shorten the
// command and the derived prefix keeps every word. That is not a prefix worth
// storing as one, so the command is remembered as itself.
func TestApprovalOverlay_BannedWidePrefixOffersTheCommandItself(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "Bash",
		ToolInputJSON:      `{"command":"sudo ls"}`,
		PermissionToolName: "Bash",
		ExactRuleContent:   "sudo ls",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 3 || len(choices[1].commandPrefix) != 0 ||
		len(choices[1].commandRules) != 1 || choices[1].commandRules[0].Command != "sudo ls" {
		t.Fatalf("choices = %#v, want the command remembered as itself", choices)
	}
	if choices[1].label != "Yes, and don't ask again for this command" {
		t.Fatalf("persistent label = %q, want the single-command label", choices[1].label)
	}
	if !choices[0].allowOnce || !choices[2].cancel {
		t.Fatalf("choices=%+v", choices)
	}
}

func TestApprovalOverlay_DoesNotOfferPrefixAmendment(t *testing.T) {
	withPrefix := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:           "Bash",
		PermissionToolName: "Bash",
		ExactRuleContent:   "go test ./...",
		PrefixRuleContent:  "go test:*",
	}, nil)
	withPrefix.cursor = 1
	width, _ := withPrefix.termSize()
	lines, _ := withPrefix.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Tab to amend") {
		t.Fatalf("command policy amendment must be fixed to the server proposal; output:\n%s", rendered)
	}

	generic := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}, nil)
	generic.cursor = 1
	width, _ = generic.termSize()
	lines, _ = generic.buildApprovalContent(width)
	rendered = overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.Contains(rendered, "Tab to amend") {
		t.Fatalf("generic tool approval must not show prefix amend hint; output:\n%s", rendered)
	}
}

func TestShellInput_DescriptionFieldRoundTrips(t *testing.T) {
	// Verify the Description field JSON round-trips through encoding/decoding.
	// This simulates the agent emitting a description field and the approval
	// plumbing extracting it for the UI.
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls","description":"List files"}`,
		Description:   "List files",
	}, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "List files") {
		t.Fatalf("description 'List files' not in render; output:\n%s", rendered)
	}
}

func TestApprovalOverlay_TabDoesNotAlterChoice(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Tab is ignored; Enter commits the selected decision.
	keys := []byte{'\t', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once after Tab no-op: %#v", decision)
	}
}

func TestApprovalOverlay_UpDoesNotWrapAtTop(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	// Up at cursor=0 → cursor stays at 0 → Enter → Yes, proceed
	keys := []byte{0x1b, '[', 'A', '\r'}
	decision, err := runOverlayWithKeys(t, req, keys)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved || decision.Update != nil {
		t.Fatalf("expected allow-once (no wrap at top): %#v", decision)
	}
}

func TestExitPlanChoicesOnlyControlContextAndProceeding(t *testing.T) {
	plan := filepath.Join(t.TempDir(), "implementation.md")
	if err := os.WriteFile(plan, []byte("# Plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		PermissionToolName: "exit_plan_mode",
		PlanFilePath:       plan,
	}
	choices := buildExitPlanChoices(req, 37)
	if len(choices) != 3 {
		t.Fatalf("choices=%d want 3", len(choices))
	}
	wantLabels := []string{
		"Yes, clear context (37% used) and proceed",
		"Yes, proceed",
		"No, keep planning",
	}
	for i, want := range wantLabels {
		if choices[i].label != want {
			t.Fatalf("choice %d label=%q want %q", i+1, choices[i].label, want)
		}
	}

	first := (&approvalOverlay{req: req, options: choices, cursor: 0}).commit()
	if !first.Approved || !first.ClearContext || first.Update != nil {
		t.Fatalf("first choice decision=%#v, want approve+clear without permission update", first)
	}
	second := (&approvalOverlay{req: req, options: choices, cursor: 1}).commit()
	if !second.Approved || second.ClearContext || second.Update != nil {
		t.Fatalf("second choice decision=%#v, want approve without clear or permission update", second)
	}
	third := (&approvalOverlay{req: req, options: choices, cursor: 2}).commit()
	if !third.Denied || third.Approved || third.Update != nil {
		t.Fatalf("third choice decision=%#v, want keep planning", third)
	}
}

func TestExitPlanChoicesRemainThreeWhenPlanFileIsMissing(t *testing.T) {
	choices := buildExitPlanChoices(turn.ToolApprovalRequest{
		ToolName: "exit_plan_mode", PermissionToolName: "exit_plan_mode",
	}, 0)
	if len(choices) != 3 {
		t.Fatalf("choices=%d want 3", len(choices))
	}
	if got := choices[0].label; got != "Yes, clear context and proceed" {
		t.Fatalf("first label=%q", got)
	}
}

func TestRetrieveOutputApprovalOverlayShowsReadableFieldsNotJSON(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "retrieve_output",
		PermissionToolName: "retrieve_output",
		ToolInputJSON:      `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
		PermissionInput:    `{"category":"shell","id":4,"query":"internal/clifacade/chat_session_permission_state.go","reason":"Recover the relevant diff.","top":5}`,
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	lines, _ := overlay.buildApprovalContent(100)
	plain := stripANSI(strings.Join(lines, "\n"))

	for _, want := range []string{
		"Saved output approval",
		"Action: Search within saved output",
		"Saved output: #4",
		"Source: Shell command output",
		"Query: internal/clifacade/chat_session_permission_state.go",
		"Maximum matches: 5",
		"Reason: Recover the relevant diff.",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("approval overlay missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{`{"category"`, `"query":`, `"reason":`, "Tool input:"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("approval overlay exposed %q:\n%s", unwanted, plain)
		}
	}

	overlay.showExplain = true
	lines, _ = overlay.buildApprovalContent(100)
	plain = stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(plain, `{"category"`) || strings.Contains(plain, "Tool input:") {
		t.Fatalf("approval explain pane exposed raw JSON:\n%s", plain)
	}
}

func TestApprovalOverlay_PlanDenyEditLineHasNoPipeCursor(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		ToolInputJSON:      `{}`,
		PermissionToolName: "exit_plan_mode",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.feedback = feedbackPlanDeny
	overlay.feedbackBuf = []rune("please revise")
	overlay.feedbackCursor = len(overlay.feedbackBuf)
	width, _ := overlay.termSize()
	lines, cursorLine := overlay.buildApprovalContent(width)
	rendered := strings.Join(lines, "\n")

	if strings.Contains(rendered, "|") {
		t.Fatalf("plan-deny edit line should not contain '|' pipe indicator; output:\n%s", rendered)
	}
	if !strings.Contains(rendered, "> please revise") {
		t.Fatalf("plan-deny edit line should contain '> please revise'; output:\n%s", rendered)
	}
	if cursorLine < 0 {
		t.Fatalf("expected cursorLine >= 0 in plan-deny mode, got %d", cursorLine)
	}
}

func TestApprovalOverlay_PlanDenyBracketedPasteDoesNotSubmit(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "exit_plan_mode",
		ToolInputJSON:      `{}`,
		PermissionToolName: "exit_plan_mode",
	}
	f := newFakeRawSelector(t)
	overlay := newApprovalOverlay(context.Background(), io.Discard, f.rs, req, nil)
	done := make(chan struct{})
	var decision turn.ToolApprovalDecision
	var runErr error
	go func() {
		decision, runErr = overlay.Run()
		close(done)
	}()

	// Choose "No, keep planning", then paste multiline feedback. The newline
	// inside the bracketed paste is content and must not act as Enter.
	f.write([]byte{'3', '\r'})
	f.write([]byte("\x1b[200~revise the API\nadd tests\x1b[201~"))

	select {
	case <-done:
		t.Fatalf("overlay submitted during paste: decision=%#v err=%v", decision, runErr)
	case <-time.After(100 * time.Millisecond):
	}

	// A separate, explicit Enter submits the feedback.
	f.write([]byte{'\r'})
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("overlay did not submit after explicit Enter")
	}
	if runErr != nil {
		t.Fatalf("overlay run failed: %v", runErr)
	}
	if !decision.Denied || decision.DenyReason != "revise the API\nadd tests" {
		t.Fatalf("unexpected denial decision: %#v", decision)
	}
}

func TestApprovalOverlay_QuestionMarkTogglesKeymap(t *testing.T) {
	req := turn.ToolApprovalRequest{ToolName: "Bash", ToolInputJSON: `{"command":"ls"}`}
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'?', '\r'}) // toggle help on, Enter → Yes, proceed
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved {
		t.Fatalf("expected approved after ?+Enter: %#v", decision)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "Keymap") {
		t.Fatalf("keymap pane not rendered after '?'; output:\n%s", rendered)
	}
	// The jump-key hint counts the visible rows (283: the exit-plan panel can
	// offer up to six), so it is asserted against this request's option count
	// rather than a fixed range.
	if !strings.Contains(rendered, fmt.Sprintf("1..%d", len(overlay.options))) {
		t.Fatalf("keymap missing 1..%d jump-key hint; output:\n%s", len(overlay.options), rendered)
	}
}

func TestApprovalOverlay_RunHoldsRendererMutexWhileAwaitingInput(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	f := newFakeRawSelector(t)
	renderMu := &sync.Mutex{}
	f.rs.mu = renderMu
	out := newSignalWriter()
	overlay := newApprovalOverlay(context.Background(), out, f.rs, req, nil)
	done := make(chan error, 1)
	go func() {
		_, err := overlay.Run()
		done <- err
	}()

	select {
	case <-out.wrote:
	case <-time.After(time.Second):
		t.Fatal("approval overlay did not render")
	}
	if renderMu.TryLock() {
		renderMu.Unlock()
		t.Fatal("approval overlay should hold renderer mutex while waiting for input")
	}

	// The fallback row is the No input row (plan 129): the first Enter opens
	// its editor, an empty second Enter refuses without words.
	f.write([]byte{'\r', '\r'})
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("overlay run failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("approval overlay did not finish")
	}
	if !renderMu.TryLock() {
		t.Fatal("approval overlay did not release renderer mutex after finishing")
	}
	renderMu.Unlock()
}

func TestApprovalOverlay_RerenderDoesNotStartWithBlankLine(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)

	width, _ := overlay.termSize()
	_, _ = overlay.buildApprovalContent(width)
	overlay.cursor = 1
	width, _ = overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if strings.HasPrefix(rendered, "\r\n") {
		t.Fatalf("rerender must not start with leading blank line; output bytes: %q", rendered[:min(len(rendered), 20)])
	}
	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("rerender should contain overlay content; output:\n%q", rendered)
	}
}

func TestApprovalOverlay_RerenderAccountsForMultilineWrappedCommandRows(t *testing.T) {
	cmd := strings.Join([]string{
		"set -euo pipefail",
		"root=$(git rev-parse --show-toplevel)",
		"printf '%s' '" + strings.Repeat("x", 180) + "'",
	}, "\n")
	req := turn.ToolApprovalRequest{
		ToolName:           "Bash",
		ToolInputJSON:      `{"command":` + quoteJSON(t, cmd) + `}`,
		PermissionToolName: "Bash",
		PermissionInput:    cmd,
		ExactRuleContent:   "Bash",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)

	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	if len(lines) <= 5 {
		t.Fatalf("expected wrapped command to produce many visual lines, got %d", len(lines))
	}

	overlay.cursor = 1
	width, _ = overlay.termSize()
	lines, _ = overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.Contains(rendered, "Run this command?") {
		t.Fatalf("rerender should contain overlay content; output:\n%q", rendered)
	}
}

func TestApprovalOverlay_RenderHidesCursorDuringOptionSelection(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, withServiceDecisions(req), nil)
	overlay.cursor = 1
	width, _ := overlay.termSize()
	lines, cursorLine := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")

	// During option selection the hardware cursor is hidden (cursorLine = -1);
	// the "> " arrow is the sole selection indicator.
	if cursorLine != -1 {
		t.Fatalf("expected cursorLine = -1 (cursor hidden) during option selection, got %d", cursorLine)
	}
	if !strings.Contains(rendered, "> ") {
		t.Fatalf("render should contain cursor indicator '> ', output:\n%s", rendered)
	}
}

func TestApprovalOverlay_RunClearsOverlayBeforeReturning(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	var out strings.Builder
	f := newFakeRawSelector(t)
	f.write([]byte{'\r'})
	f.close()
	overlay := newApprovalOverlay(context.Background(), &out, f.rs, withServiceDecisions(req), nil)
	decision, err := overlay.Run()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !decision.Approved {
		t.Fatalf("expected approved decision, got %#v", decision)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("expected overlay render, output:\n%s", rendered)
	}
}

// TestApprovalOverlay_UnknownToolAsksInPlainWords pins the overlay of a call
// with no shape of its own: the title is the question in the reader's words,
// and the tool's name — the engine's label for the call — appears nowhere in
// it (owner 2026-12-05).
func TestApprovalOverlay_UnknownToolAsksInPlainWords(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
	}
	overlay := newApprovalOverlay(context.Background(), io.Discard, nil, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")

	if !strings.Contains(rendered, "Allow this call?") {
		t.Fatalf("title should be the question in plain words; output:\n%s", rendered)
	}
	for _, forbidden := range []string{"Tool approval", "Tool: ", "custom_tool", "Input: {}"} {
		if strings.Contains(rendered, forbidden) {
			t.Fatalf("overlay must not show %q; output:\n%s", forbidden, rendered)
		}
	}
}

func TestApprovalOverlay_NonBashToolDoesNotOfferPersistentChoice(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:           "custom_tool",
		ToolInputJSON:      `{}`,
		PermissionToolName: "custom_tool",
		ExactRuleContent:   "custom_tool",
		PrefixRuleContent:  "*",
	}
	choices := buildOverlayChoices(withServiceDecisions(req), 0)
	if len(choices) != 2 || !choices[0].allowOnce || !choices[1].cancel {
		t.Fatalf("choices=%+v", choices)
	}
}

func TestApprovalOverlay_OneShotOnly(t *testing.T) {
	choices := buildOverlayChoices(withServiceDecisions(turn.ToolApprovalRequest{
		ToolName: "mcp__demo__write", OneShotOnly: true,
	}), 0)
	if len(choices) != 2 || !choices[0].allowOnce || !choices[1].cancel {
		t.Fatalf("choices=%+v", choices)
	}
	for _, choice := range choices {
		if choice.dst != "" {
			t.Fatalf("one-shot choice persisted: %+v", choice)
		}
	}
}

func TestApprovalOverlay_MissingServiceDecisionsFailsClosed(t *testing.T) {
	choices := buildOverlayChoices(turn.ToolApprovalRequest{
		ToolName: "Bash", ToolInputJSON: `{"command":"go test ./..."}`,
	}, 0)
	if len(choices) != 1 || !choices[0].cancel {
		t.Fatalf("missing service decisions must expose only cancel: %#v", choices)
	}
}

// TestApprovalOverlay_ViewportModeSkipsLeadingBlankLine verifies that when the
// overlay is rendered from a cleared screen (viewport mode), the first render
// does NOT emit a leading \r\n — content starts from screen row 1 so no blank
// row sits above the approval block.
func TestApprovalOverlay_ViewportModeSkipsLeadingBlankLine(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}
	rs := &rawSelector{}
	overlay := newApprovalOverlay(context.Background(), io.Discard, rs, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	// The content should start with the separator line, NOT with a leading \r\n.
	if strings.HasPrefix(rendered, "\r\n") {
		t.Fatalf("viewport-mode first render must not start with leading \\r\\n; output: %q", rendered[:min(len(rendered), 30)])
	}
	if !strings.Contains(rendered, "Run this command?") {
		t.Fatalf("expected approval header in render; output:\n%s", rendered)
	}
}

// TestApprovalOverlay_NonViewportModeKeepsLeadingNewline verifies the
// non-viewport path still emits the separator line so the overlay doesn't
// overwrite the line the cursor was on (the composer line in normal buffer).
func TestApprovalOverlay_NonViewportModeKeepsLeadingNewline(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName:      "Bash",
		ToolInputJSON: `{"command":"ls"}`,
	}
	rs := &rawSelector{}
	overlay := newApprovalOverlay(context.Background(), io.Discard, rs, req, nil)
	width, _ := overlay.termSize()
	lines, _ := overlay.buildApprovalContent(width)
	rendered := overlaySeparatorLine(width) + "\n" + strings.Join(lines, "\n")
	if !strings.HasPrefix(rendered, "\x1b[90m") {
		t.Fatalf("non-viewport first render should start with separator line; output: %q", rendered[:min(len(rendered), 30)])
	}
}

// The approval overlay folds its lines with the shared word wrap: a word that
// fits is never split, and a token wider than the overlay fills the columns.
func TestApprovalOverlayVisualLinesWrapAtWordBoundaries(t *testing.T) {
	lines := approvalOverlayVisualLines("hello world foo bar baz", 15)
	if want := []string{"hello world foo", "bar baz"}; strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
	lines = approvalOverlayVisualLines("short "+strings.Repeat("x", 100), 20)
	for i, line := range lines {
		if width := displayLineWidth(line); width > 20 || (i < len(lines)-1 && width != 20) {
			t.Fatalf("line %d = %q (width %d), want every full row 20 wide", i, line, width)
		}
	}
	if !strings.HasPrefix(lines[0], "short x") {
		t.Fatalf("first line = %q, want the long token to start where it stands", lines[0])
	}
}

// TestArrowStartsOnDefaultOption_SelectWithDefault verifies that the raw selector
// (used by /model, /permissions, /skills, etc.) starts with the selection
// arrow (>) on the supplied default option when one is provided.
func TestArrowStartsOnDefaultOption_SelectWithDefault(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	sel := newRawSelector(r, nil)

	// Feed Enter immediately to accept whatever option the arrow is on.
	go func() {
		w.Write([]byte{'\r'})
	}()

	got, ok, err := sel.Select("pick", []string{"one", "two", "three"}, "three")
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	// The arrow must start on "three" (the provided default), not "one".
	if !ok || got != "three" {
		t.Fatalf("arrow must start on default option: expected (three, true), got (%q, %v)", got, ok)
	}
}

// A rich picker opens on the row it is given — the setting in force, or the
// answer given before on a page shown again — and on its first row when it
// is given none. No row says "(current)": the cursor already shows it.
func TestSelectRichOpensOnTheRowItIsGiven(t *testing.T) {
	items := []SelectItem{
		{Label: "session-A"},
		{Label: "session-B"},
		{Label: "session-C"},
	}
	for _, tc := range []struct {
		defaultIdx, want int
	}{{-1, 0}, {2, 2}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		sel := newRawSelector(r, nil)
		go func() { w.Write([]byte{'\r'}) }()
		idx, ok, err := sel.SelectRich("Select session", items, tc.defaultIdx)
		r.Close()
		w.Close()
		if err != nil || !ok || idx != tc.want {
			t.Fatalf("defaultIdx %d: picked %d (ok=%v err=%v), want %d", tc.defaultIdx, idx, ok, err, tc.want)
		}
	}
	p := &richPickerState{items: items}
	p.rebuildSelectable()
	p.cursor = 2
	if rows := strings.Join(p.panel("Select session").layout(60, 0, 0, false).lines, "\n"); strings.Contains(rows, "current") {
		t.Fatalf("a row is marked current:\n%s", stripANSI(rows))
	}
}

// TestArrowStartsOnFirstOption_SlashOverlayFilterReset verifies that when the
// slash overlay's filter changes, the SelectedIdx resets to 0 so the highlight
// is always on the first matching command.
func TestArrowStartsOnFirstOption_SlashOverlayFilterReset(t *testing.T) {
	o := newSlashOverlay()
	o.rebuildFiltered(nil)
	if len(o.Visible) == 0 {
		t.Skip("registry has no visible commands")
	}

	// Simulate the user navigating down 3 options.
	o.SelectedIdx = 3
	if o.SelectedIdx >= len(o.Visible) {
		o.SelectedIdx = len(o.Visible) - 1
	}
	if o.SelectedIdx < 1 {
		t.Skip("registry too small for this test")
	}

	// Now filter - the cursor MUST reset to 0 (first match).
	o.FilterText = ""
	o.rebuildFiltered(nil)
	if o.SelectedIdx != 0 {
		t.Fatalf("after rebuildFiltered, SelectedIdx must be 0 (first option), got %d", o.SelectedIdx)
	}
}

// TestArrowStartsOnFirstOption_SelectFilterReset verifies that when the Select
// picker's filter changes (user types to filter), the cursor resets to 0 so the
// > is always on the first matching option.
func TestArrowStartsOnFirstOption_SelectFilterReset(t *testing.T) {
	st := &selectState{
		options:  []string{"apple", "apricot", "banana", "cherry"},
		filtered: []int{},
		cursor:   0,
	}
	st.applyFilter()
	// Navigate cursor to index 2 (banana).
	st.cursor = 2

	// Filter by "ap" - only "apple" and "apricot" match.
	st.filter = filterField{text: "ap", cursor: 2}
	st.applyFilter()

	// Cursor must reset to 0 (first match = "apple").
	if st.cursor != 0 {
		t.Fatalf("after filter, cursor must be 0 (first match), got %d", st.cursor)
	}
	if len(st.filtered) != 2 {
		t.Fatalf("expected 2 filtered options, got %d", len(st.filtered))
	}
}

// TestArrowStartsOnFirstOption_RichPickerFilterReset verifies that SelectRich's
// filter reset behavior puts the cursor on the first matching item.
func TestArrowStartsOnFirstOption_RichPickerFilterReset(t *testing.T) {
	p := &richPickerState{
		items: []SelectItem{
			{Label: "apple"},
			{Label: "apricot"},
			{Label: "banana"},
			{Label: "cherry"},
		},
		selectable: make([]int, 0, 4),
	}
	p.rebuildSelectable()
	// Navigate cursor to 2.
	p.cursor = 2

	// Filter by "ap".
	p.filter = filterField{text: "ap", cursor: 2}
	p.rebuildSelectable()

	// Cursor must reset to 0 (first match).
	if p.cursor != 0 {
		t.Fatalf("after filter, cursor must be 0 (first match), got %d", p.cursor)
	}
	if len(p.selectable) != 2 {
		t.Fatalf("expected 2 selectable items, got %d", len(p.selectable))
	}
}

func TestQuestionOverlaySingleSelectCommit(t *testing.T) {
	o := newTestOverlay(sampleForm())
	// Single-question single-select: Enter on cursor=0 (Alpha) auto-submits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done {
		t.Fatal("expected auto-submit done=true on single-question Enter")
	}
	if !dec.Approved {
		t.Fatalf("expected Approved=true, got %+v", dec)
	}
	var ans state.AskAnswer
	if err := json.Unmarshal([]byte(dec.AskAnswerJSON), &ans); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(ans.Answers) != 1 || ans.Answers[0].QuestionID != "q1" {
		t.Fatalf("answers=%+v", ans)
	}
	if len(ans.Answers[0].OptionIDs) != 1 || ans.Answers[0].OptionIDs[0] != "A" {
		t.Fatalf("expected A selected, got %v", ans.Answers[0].OptionIDs)
	}
}

func TestQuestionOverlaySingleSelectMoveAndCommit(t *testing.T) {
	o := newTestOverlay(sampleForm())
	o.handleKey(parsedKey{kind: rawKeyDown}) // cursor=1 (Beta)
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("auto-submit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if ans.Answers[0].OptionIDs[0] != "B" {
		t.Fatalf("expected B selected, got %v", ans.Answers[0].OptionIDs)
	}
}

func TestQuestionOverlayMultiSelectCommit(t *testing.T) {
	form := sampleForm()
	form.Questions[0].AllowMultiple = true
	o := newTestOverlay(form)
	// Multi-select: Space toggles. Toggle A (cursor=0).
	o.handleKey(parsedKey{kind: rawKeySpace})
	// Move to B, toggle.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeySpace})
	// Navigate to Submit button: Down from B → Other (cursor=2) → Submit (cursor=3).
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	// Enter on Submit advances to submit review view.
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("Submit button should go to submit view, not finalize")
	}
	if !o.inSubmitView() {
		t.Fatalf("expected submit view, current=%d", o.current)
	}
	// Enter on "Submit answers" commits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("commit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if len(ans.Answers[0].OptionIDs) != 2 {
		t.Fatalf("expected 2 selections, got %v", ans.Answers[0].OptionIDs)
	}
}

func TestQuestionOverlayMultiSelectEnterToggles(t *testing.T) {
	form := sampleForm()
	form.Questions[0].AllowMultiple = true
	o := newTestOverlay(form)
	// Enter on option A toggles it (does not advance in multi-select).
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("Enter on multi-select option must not finalize")
	}
	if !o.answers[0][0] {
		t.Fatal("Enter should toggle option A on")
	}
	// Enter again toggles off.
	o.handleKey(parsedKey{kind: rawKeyEnter})
	if o.answers[0][0] {
		t.Fatal("Enter should toggle option A off")
	}
}

func TestQuestionOverlayMultiSelectRefuseEmptySubmit(t *testing.T) {
	form := sampleForm()
	form.Questions[0].AllowMultiple = true
	o := newTestOverlay(form)
	// Navigate to Submit button without any toggles.
	o.handleKey(parsedKey{kind: rawKeyDown}) // Beta
	o.handleKey(parsedKey{kind: rawKeyDown}) // Other
	o.handleKey(parsedKey{kind: rawKeyDown}) // Submit
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("Submit button should go to submit view, not finalize")
	}
	if !o.inSubmitView() {
		t.Fatalf("expected submit view, current=%d", o.current)
	}
	// Enter on "Submit answers" commits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done {
		t.Fatalf("Submit in submit view should finalize: %+v", dec)
	}
}

func TestQuestionOverlayCancelEsc(t *testing.T) {
	o := newTestOverlay(sampleForm())
	dec, done := o.handleKey(parsedKey{kind: rawKeyEscape})
	if !done {
		t.Fatal("Esc should finalize")
	}
	if !dec.Cancelled {
		t.Fatalf("Esc must cancel: %+v", dec)
	}
}

func TestQuestionOverlayCancelCtrlC(t *testing.T) {
	o := newTestOverlay(sampleForm())
	dec, done := o.handleKey(parsedKey{kind: rawKeyCtrlC})
	if !done || !dec.Cancelled {
		t.Fatalf("ctrl+c must cancel: done=%v dec=%+v", done, dec)
	}
}

func TestQuestionOverlayRecommendedSuffixRendering(t *testing.T) {
	o := newTestOverlay(sampleForm())
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "(recommended)") {
		t.Fatalf("recommended suffix not rendered: %q", buf.String())
	}
}

func TestQuestionOverlayPreviewRendering(t *testing.T) {
	o := newTestOverlay(sampleForm())
	o.cursor = 1 // focus option B with preview
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "preview-b") {
		t.Fatalf("preview not rendered for focused option: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "Preview") {
		t.Fatalf("preview header missing")
	}
}

func TestQuestionOverlayDescriptionRendering(t *testing.T) {
	o := newTestOverlay(sampleForm())
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "first") || !strings.Contains(buf.String(), "second") {
		t.Fatalf("descriptions not rendered: %q", buf.String())
	}
}

func TestQuestionOverlayDescriptionNotTruncated(t *testing.T) {
	// 300 CJK cells: comfortably past the old 200-cell cap.
	description := strings.Repeat("说明文字", 75)
	if strings.Contains(description, "...") {
		t.Fatal("test fixture must not itself contain an ellipsis")
	}
	if w := displayLineWidth(description); w <= 200 {
		t.Fatalf("fixture must exceed the former 200-cell cap: %d", w)
	}
	form := sampleForm()
	form.Questions[0].Options[0].Description = description

	o := newTestOverlay(form)
	buf := o.out.(*bytes.Buffer)
	o.render()
	if !strings.Contains(buf.String(), description) {
		t.Fatalf("non-viewport render truncated the description:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "...") {
		t.Fatalf("render still emits an ellipsis:\n%s", buf.String())
	}
}

func TestQuestionOverlayDescriptionSoftWrapsInFullAtViewportWidth(t *testing.T) {
	setForcedTermSize(44, 200)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	description := strings.Repeat("说明文字", 75)
	form := sampleForm()
	form.Questions[0].Options[0].Description = description

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	o := newTestOverlay(form)
	o.out = &out
	o.rs = newRawSelector(nil, r)
	o.render()

	lines := r.vpLastComposer.lines
	for i, line := range lines {
		if got := displayLineWidth(line); got > forcedTermWidth-viewportRightPadding {
			t.Fatalf("overlay row %d exceeds viewport width: got=%d max=%d line=%q", i, got, forcedTermWidth-viewportRightPadding, stripANSI(line))
		}
	}
	plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), "")
	if want := strings.Join(strings.Fields(description), ""); !strings.Contains(plain, want) {
		t.Fatalf("soft-wrapped overlay lost part of the description:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

func TestQuestionOverlayDescriptionNewlinesKeepIndent(t *testing.T) {
	form := sampleForm()
	form.Questions[0].Options[0].Description = "第一行说明\n第二行说明"
	o := newTestOverlay(form)
	buf := o.out.(*bytes.Buffer)
	o.render()

	// idxWidth=1 for the 2-option form (Other is option 3), pad = idxWidth+4.
	pad := strings.Repeat(" ", 5)
	sawContinuation := false
	for _, line := range strings.Split(buf.String(), "\n") {
		if !strings.Contains(line, "行说明") {
			continue
		}
		if !strings.HasPrefix(line, pad) {
			t.Fatalf("description line is not indented to the description column: %q", line)
		}
		if strings.Contains(line, "第二行") {
			sawContinuation = true
		}
	}
	if !sawContinuation {
		t.Fatalf("continuation line missing from render:\n%s", buf.String())
	}
}

func TestQuestionOverlayDescriptionCRLFIsNormalized(t *testing.T) {
	form := sampleForm()
	form.Questions[0].Options[0].Description = "第一行说明\r\n第二行说明"
	o := newTestOverlay(form)
	buf := o.out.(*bytes.Buffer)
	o.render()
	if strings.Contains(buf.String(), "\r") {
		t.Fatalf("render leaked a carriage return:\n%q", buf.String())
	}
	if !strings.Contains(buf.String(), "第二行说明") {
		t.Fatalf("continuation line missing from render:\n%q", buf.String())
	}
}

func TestQuestionOverlayLongTextSoftWrapsAtViewportWidthAndReflowsOnResize(t *testing.T) {
	setForcedTermSize(44, 200)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	const description = "允许 rg、grep/egrep/fgrep、git grep、find；可通过管道连接只读结果整形命令（如 head、sort、uniq、wc、cut、只读 sed），每个命令都必须完整显示。"
	form := sampleForm()
	form.Questions[0].Prompt = "search-shell 应允许哪些命令？"
	form.Questions[0].Options[0].Description = description

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	o := newTestOverlay(form)
	o.out = &out
	o.rs = newRawSelector(nil, r)
	o.render()

	assertWrapped := func(width int) int {
		t.Helper()
		lines := r.vpLastComposer.lines
		for i, line := range lines {
			if got := displayLineWidth(line); got > width-viewportRightPadding {
				t.Fatalf("overlay row %d exceeds viewport width: got=%d max=%d line=%q", i, got, width-viewportRightPadding, stripANSI(line))
			}
		}
		plain := strings.Join(strings.Fields(stripANSI(strings.Join(lines, "\n"))), "")
		wantDescription := strings.Join(strings.Fields(description), "")
		if !strings.Contains(plain, wantDescription) {
			t.Fatalf("wrapped overlay lost long description text:\n%s", stripANSI(strings.Join(lines, "\n")))
		}
		return len(lines)
	}

	wideRows := assertWrapped(forcedTermWidth)
	if !r.overlaySoftWrap {
		t.Fatal("question overlay must enable resize-aware soft wrapping")
	}

	// A SIGWINCH repaint must reflow the retained logical rows immediately;
	// the overlay should not require another key press to reveal hidden text.
	setForcedTermSize(30, 200)
	r.ViewportResize()
	narrowRows := assertWrapped(forcedTermWidth)
	if narrowRows <= wideRows {
		t.Fatalf("narrower viewport should produce more visual rows: wide=%d narrow=%d", wideRows, narrowRows)
	}
}

func TestQuestionOverlayDigitJump(t *testing.T) {
	o := newTestOverlay(sampleForm())
	o.handleKey(parsedKey{kind: rawKeyRune, r: '2'})
	if o.cursor != 1 {
		t.Fatalf("digit jump cursor=%d", o.cursor)
	}
}

func TestQuestionOverlayTabNavigation(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	// Enter on Q1 selects X and advances to Q2.
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("first question Enter should advance not commit")
	}
	if o.current != 1 {
		t.Fatalf("did not advance to Q2: current=%d", o.current)
	}
	// Enter on Q2 selects Z and advances to submit view.
	_, done = o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("second question Enter should advance to submit view")
	}
	if !o.inSubmitView() {
		t.Fatalf("expected submit view, current=%d", o.current)
	}
	// Enter on submit view "Submit answers" commits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("submit view Enter must commit: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if len(ans.Answers) != 2 {
		t.Fatalf("expected 2 question answers, got %d", len(ans.Answers))
	}
}

func TestQuestionOverlayTabKeyGoesNext(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.handleKey(parsedKey{kind: rawKeyTab})
	if o.current != 1 {
		t.Fatalf("Tab should advance to Q2: current=%d", o.current)
	}
	o.handleKey(parsedKey{kind: rawKeyTab})
	if !o.inSubmitView() {
		t.Fatalf("Tab from last question should go to submit view: current=%d", o.current)
	}
}

func TestQuestionOverlayShiftTabGoesPrev(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.current = 1
	o.restoreCursor()
	o.syncOtherEditMode()
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if o.current != 0 {
		t.Fatalf("Shift+Tab should go to Q1: current=%d", o.current)
	}
}

func TestQuestionOverlayShiftTabCyclesAllTabs(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())

	// From the leftmost question, Shift+Tab wraps to the last tab (Submit).
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if !o.inSubmitView() {
		t.Fatalf("Shift+Tab from Q1 should wrap to submit view: current=%d", o.current)
	}

	// From Submit, Shift+Tab keeps stepping backwards through every tab.
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if o.current != 1 {
		t.Fatalf("Shift+Tab from submit view should go to Q2: current=%d", o.current)
	}
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if o.current != 0 {
		t.Fatalf("Shift+Tab from Q2 should go to Q1: current=%d", o.current)
	}

	// Wrapping away from Q1 while editing Other saves the draft and lands on Submit.
	o.cursor = o.otherIdx()
	o.syncOtherEditMode()
	for _, r := range "draft" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if !o.inSubmitView() || o.editingOther {
		t.Fatalf("Shift+Tab from Other edit should wrap to submit view and close edit: current=%d editing=%v", o.current, o.editingOther)
	}
	if o.otherText[0] != "draft" {
		t.Fatalf("wrapped Shift+Tab did not save Other text: %q", o.otherText[0])
	}

	// A form with no Submit tab stays on its only question instead of going out of range.
	single := newTestOverlay(sampleForm())
	single.handleKey(parsedKey{kind: rawKeyShiftTab})
	if single.current != 0 || single.inSubmitView() {
		t.Fatalf("single-question form without Submit tab must stay on Q1: current=%d", single.current)
	}
	single.handleKey(parsedKey{kind: rawKeyTab})
	if single.current != 0 || single.inSubmitView() {
		t.Fatalf("Tab on single-question form without Submit tab must stay on Q1: current=%d", single.current)
	}
}

func TestQuestionOverlayTabAndArrowsCycleAllTabs(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())

	// Forward cycle: Q1 → Q2 → Submit → Q1, wrapping back onto Q1's options.
	o.handleKey(parsedKey{kind: rawKeyTab})
	o.handleKey(parsedKey{kind: rawKeyTab})
	if !o.inSubmitView() {
		t.Fatalf("Tab twice from Q1 should reach submit view: current=%d", o.current)
	}
	o.handleKey(parsedKey{kind: rawKeyTab})
	if o.current != 0 || o.inSubmitView() {
		t.Fatalf("Tab from submit view should wrap to Q1: current=%d", o.current)
	}

	// Arrow keys share the same wrap-around outside the Other text field.
	o.handleKey(parsedKey{kind: rawKeyLeft})
	if !o.inSubmitView() {
		t.Fatalf("Left from Q1 should wrap to submit view: current=%d", o.current)
	}
	o.handleKey(parsedKey{kind: rawKeyRight})
	if o.current != 0 {
		t.Fatalf("Right from submit view should wrap to Q1: current=%d", o.current)
	}

	// Left/Right inside the Other field still move the caret, never tabs.
	o.cursor = o.otherIdx()
	o.syncOtherEditMode()
	o.handleKey(parsedKey{kind: rawKeyLeft})
	if o.current != 0 || !o.editingOther {
		t.Fatalf("Left on Other row must stay on Q1 editing: current=%d editing=%v", o.current, o.editingOther)
	}

	// Boundary arrows are never dimmed once tabs cycle in both directions.
	buf := &bytes.Buffer{}
	o.out = buf
	o.current = 0
	o.render()
	if strings.Contains(buf.String(), "\x1b[2m←") {
		t.Fatalf("left arrow must not be dimmed on the first tab:\n%q", buf.String())
	}
	buf.Reset()
	o.current = len(o.form.Questions)
	o.render()
	if strings.Contains(buf.String(), "\x1b[2m→") {
		t.Fatalf("right arrow must not be dimmed on the last tab:\n%q", buf.String())
	}
}

func TestQuestionOverlayArrowTabNavigation(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.handleKey(parsedKey{kind: rawKeyRight})
	if o.current != 1 {
		t.Fatalf("Right should advance to Q2: current=%d", o.current)
	}
	o.handleKey(parsedKey{kind: rawKeyLeft})
	if o.current != 0 {
		t.Fatalf("Left should go back to Q1: current=%d", o.current)
	}
}

func TestQuestionOverlaySubmitViewCancel(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.current = len(o.form.Questions) // enter submit view
	o.submitCursor = 1                // Cancel
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Cancelled {
		t.Fatalf("Cancel in submit view must cancel: done=%v dec=%+v", done, dec)
	}
}

func TestQuestionOverlayHelpToggle(t *testing.T) {
	o := newTestOverlay(sampleForm())
	o.handleKey(parsedKey{kind: rawKeyRune, r: '?'})
	if !o.showHelp {
		t.Fatal("? should toggle help on")
	}
	o.handleKey(parsedKey{kind: rawKeyRune, r: '?'})
	if o.showHelp {
		t.Fatal("? should toggle help off")
	}
}

// TestQuestionOverlayRerenderInPlace verifies that re-rendering produces
// content lines (the viewport painter handles in-place repaint in interactive
// mode; in tests the non-viewport fallback writes lines directly).
func TestQuestionOverlayRerenderInPlace(t *testing.T) {
	o := newTestOverlay(sampleForm())
	buf := &bytes.Buffer{}
	o.out = buf

	o.render()
	firstRender := buf.String()
	firstLines := strings.Count(firstRender, "\n")
	if firstLines < 3 {
		t.Fatalf("expected at least 3 lines in first render, got %d (content: %q)", firstLines, firstRender)
	}

	buf.Reset()
	o.render()
	secondRender := buf.String()
	secondLines := strings.Count(secondRender, "\n")
	if secondLines < 3 {
		t.Fatalf("expected at least 3 lines in second render, got %d (content: %q)", secondLines, secondRender)
	}
}

// TestQuestionOverlayViewportModeSkipsLeadingBlankLine verifies that in
// viewport mode (overlayFromTop=true), the first render starts from row 1
// without a leading \r\n.
func TestQuestionOverlayViewportModeSkipsLeadingBlankLine(t *testing.T) {
	o := newTestOverlay(sampleForm())
	o.rs = &rawSelector{}
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	rendered := buf.String()
	if strings.HasPrefix(rendered, "\r\n") {
		t.Fatalf("viewport-mode first render must not start with leading \\r\\n; output: %q", rendered[:min(len(rendered), 30)])
	}
	// The new render uses a nav bar with the question header, not a
	// "User interaction" header line.
	if !strings.Contains(rendered, "q1") {
		t.Fatalf("expected question header in nav bar; output:\n%s", rendered)
	}
	if !strings.Contains(rendered, "Pick one") {
		t.Fatalf("expected question prompt in render; output:\n%s", rendered)
	}
}

func TestQuestionOverlayOtherTextInputSingleSelect(t *testing.T) {
	o := newTestOverlay(sampleForm())
	// Move to Other row (cursor=2 for 2-option sample). syncOtherEditMode
	// auto-enters edit mode.
	o.handleKey(parsedKey{kind: rawKeyDown}) // cursor=1 (Beta)
	o.handleKey(parsedKey{kind: rawKeyDown}) // cursor=2 (Other)
	first := true
	for _, r := range "my custom answer" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
		if first {
			if !o.editingOther {
				t.Fatal("expected editingOther=true after typing first letter on Other")
			}
			first = false
		}
	}
	// Enter to confirm text — single-question single-select auto-submits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("commit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if len(ans.Answers) != 1 {
		t.Fatalf("expected 1 answer, got %d", len(ans.Answers))
	}
	if ans.Answers[0].OtherText != "my custom answer" {
		t.Fatalf("expected OtherText=%q, got %q", "my custom answer", ans.Answers[0].OtherText)
	}
	if len(ans.Answers[0].OptionIDs) != 0 {
		t.Fatalf("expected no OptionIDs for Other-only answer, got %v", ans.Answers[0].OptionIDs)
	}
}

func TestQuestionOverlayOtherTextMultiSelectWithOptions(t *testing.T) {
	form := sampleForm()
	form.Questions[0].AllowMultiple = true
	o := newTestOverlay(form)
	// Toggle option A.
	o.handleKey(parsedKey{kind: rawKeySpace})
	// Navigate to Other (cursor=2) and type custom text.
	o.handleKey(parsedKey{kind: rawKeyDown}) // Beta
	o.handleKey(parsedKey{kind: rawKeyDown}) // Other, editingOther=true
	for _, r := range "extra info" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	// Enter confirms Other text (multi-select does not advance). Focus stays on
	// the row, so its edit session stays open on the text just committed.
	o.handleKey(parsedKey{kind: rawKeyEnter})
	if !o.editingOther || string(o.otherBuf) != "extra info" {
		t.Fatalf("Other field lost focus after Enter: editing=%v buf=%q", o.editingOther, string(o.otherBuf))
	}
	if o.otherText[0] != "extra info" {
		t.Fatalf("expected otherText=%q, got %q", "extra info", o.otherText[0])
	}
	// Navigate to Submit button and commit.
	o.handleKey(parsedKey{kind: rawKeyDown}) // Submit (cursor=3)
	// Enter on Submit goes to submit view.
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("Submit button should go to submit view")
	}
	// Enter on "Submit answers" commits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("commit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if len(ans.Answers[0].OptionIDs) != 1 || ans.Answers[0].OptionIDs[0] != "A" {
		t.Fatalf("expected option A selected, got %v", ans.Answers[0].OptionIDs)
	}
	if ans.Answers[0].OtherText != "extra info" {
		t.Fatalf("expected OtherText=%q, got %q", "extra info", ans.Answers[0].OtherText)
	}
}

func TestQuestionOverlayOtherClearsOnSingleSelectOption(t *testing.T) {
	// Use a 2-question form so Enter doesn't auto-submit on Q1.
	o := newTestOverlay(twoQuestionForm())
	// Navigate to Other on Q1 and type "temp".
	o.handleKey(parsedKey{kind: rawKeyDown}) // Y
	o.handleKey(parsedKey{kind: rawKeyDown}) // Other, editingOther=true
	for _, r := range "temp" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyEnter}) // confirm Other text, advance to Q2
	if o.otherText[0] != "temp" {
		t.Fatalf("expected otherText=%q, got %q", "temp", o.otherText[0])
	}
	// Go back to Q1.
	o.handleKey(parsedKey{kind: rawKeyLeft})
	if o.current != 0 {
		t.Fatalf("expected current=0 after Left, got %d", o.current)
	}
	// restoreCursor should put cursor on Other (since otherText is non-empty).
	if o.cursor != o.otherIdx() {
		t.Fatalf("expected cursor on Other after restore, got %d", o.cursor)
	}
	// The refocused Other row holds the caret, so digits type into it. Leave
	// the field with ↑ — which saves it — before jumping by number.
	o.handleKey(parsedKey{kind: rawKeyUp})
	if o.editingOther {
		t.Fatal("expected the Other edit session to close when focus left the row")
	}
	// Jump to option 0 (X) with '1'.
	o.handleKey(parsedKey{kind: rawKeyRune, r: '1'})
	if o.cursor != 0 {
		t.Fatalf("expected cursor=0 after digit jump, got %d", o.cursor)
	}
	// Enter selects X, clears Other, advances to Q2.
	o.handleKey(parsedKey{kind: rawKeyEnter})
	if o.otherText[0] != "" {
		t.Fatalf("expected OtherText cleared, got %q", o.otherText[0])
	}
	if !o.answers[0][0] {
		t.Fatal("expected option X selected")
	}
	// Enter on Q2 selects Z and advances to submit view.
	o.handleKey(parsedKey{kind: rawKeyEnter})
	// Enter on submit view commits.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("commit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	_ = json.Unmarshal([]byte(dec.AskAnswerJSON), &ans)
	if ans.Answers[0].OtherText != "" {
		t.Fatalf("expected OtherText cleared in answer, got %q", ans.Answers[0].OtherText)
	}
	if len(ans.Answers[0].OptionIDs) != 1 || ans.Answers[0].OptionIDs[0] != "x" {
		t.Fatalf("expected option x, got %v", ans.Answers[0].OptionIDs)
	}
}

func TestQuestionOverlayOtherEscDiscardsEditThenCancels(t *testing.T) {
	o := newTestOverlay(sampleForm())
	// Navigate to Other and type "draft".
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "draft" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	// Esc discards the uncommitted edit and otherText stays empty. The row is
	// still the focused one, so it keeps its caret.
	if _, done := o.handleKey(parsedKey{kind: rawKeyEscape}); done {
		t.Fatal("Esc on an edited field must discard the edit, not cancel the form")
	}
	if !o.editingOther || len(o.otherBuf) != 0 {
		t.Fatalf("expected an empty open edit session after Esc: editing=%v buf=%q", o.editingOther, string(o.otherBuf))
	}
	if o.otherText[0] != "" {
		t.Fatalf("expected empty otherText after Esc, got %q", o.otherText[0])
	}
	// With nothing left to discard, Esc cancels like it does on any other row.
	dec, done := o.handleKey(parsedKey{kind: rawKeyEscape})
	if !done || !dec.Cancelled {
		t.Fatalf("second Esc must cancel the form: done=%v dec=%+v", done, dec)
	}
}

// TestQuestionOverlayOtherFieldKeepsCaretAcrossTabs covers an Other answer that
// is typed, left through the tab bar and returned to: the row was still pointed
// at on the way back but no longer held an edit session, so it drew no caret
// and read as a label instead of the field it looks like.
func TestQuestionOverlayOtherFieldKeepsCaretAcrossTabs(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	// Type an Other answer on Q1 without confirming it.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "dddd" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	// Leave for Q2: the session closes and the text is saved.
	o.handleKey(parsedKey{kind: rawKeyTab})
	if o.current != 1 || o.editingOther {
		t.Fatalf("Tab should leave Q1 and close its edit session: current=%d editing=%v", o.current, o.editingOther)
	}
	if o.otherText[0] != "dddd" {
		t.Fatalf("Tab did not save the Other answer: %q", o.otherText[0])
	}
	// Come back: focus returns to the Other row and so does the caret.
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if o.current != 0 {
		t.Fatalf("Shift+Tab should return to Q1, got current=%d", o.current)
	}
	if o.cursor != o.otherIdx() {
		t.Fatalf("expected focus back on the Other row, got cursor=%d", o.cursor)
	}
	if !o.editingOther {
		t.Fatal("the focused Other row must hold an open edit session")
	}
	if got := string(o.otherBuf); got != "dddd" {
		t.Fatalf("edit session did not reopen on the saved answer: %q", got)
	}
	if o.otherCursor != len(o.otherBuf) {
		t.Fatalf("caret should sit after the text, got %d", o.otherCursor)
	}
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "Other: dddd") {
		t.Fatalf("Other row rendered without the saved answer:\n%s", buf.String())
	}
	// Keys land in the field, digits included.
	o.handleKey(parsedKey{kind: rawKeyRune, r: '5'})
	if got := string(o.otherBuf); got != "dddd5" {
		t.Fatalf("typing on the refocused field did not extend it: %q", got)
	}
}

// TestQuestionOverlayMultiSelectRestoresOntoOtherAnswer checks the same
// restore path on a multi-select question whose only answer is its Other text:
// no option is ticked, so focus has to land on the field that holds the answer.
func TestQuestionOverlayMultiSelectRestoresOntoOtherAnswer(t *testing.T) {
	form := twoQuestionForm()
	for i := range form.Questions {
		form.Questions[i].AllowMultiple = true
	}
	o := newTestOverlay(form)
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "custom" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyTab})
	o.handleKey(parsedKey{kind: rawKeyShiftTab})
	if o.cursor != o.otherIdx() || !o.editingOther {
		t.Fatalf("expected the Other field focused and editing: cursor=%d editing=%v", o.cursor, o.editingOther)
	}
	if got := string(o.otherBuf); got != "custom" {
		t.Fatalf("edit session did not reopen on the saved answer: %q", got)
	}
}

func TestQuestionOverlayEmptyOtherDoesNotReusePreviousQuestionBuffer(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())

	// Save an Other answer for Q1, which advances to Q2.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "first answer" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyEnter})
	if o.current != 1 || o.otherText[0] != "first answer" {
		t.Fatalf("Q1 Other was not saved before advancing: current=%d otherText=%v", o.current, o.otherText)
	}

	// Q2's empty Other row must start a fresh edit state. It must not reuse
	// the completed Q1 edit buffer as an answer.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if out := stripANSI(buf.String()); strings.Contains(out, "first answer") {
		t.Fatalf("Q2 rendered Q1's Other text:\n%s", out)
	}
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("empty Q2 Other should enter edit mode, not submit")
	}
	if !o.editingOther {
		t.Fatal("empty Q2 Other should enter edit mode")
	}
	if got := string(o.otherBuf); got != "" {
		t.Fatalf("Q2 edit buffer reused Q1 text: %q", got)
	}
	if o.otherText[1] != "" {
		t.Fatalf("Q2 Other should remain empty, got %q", o.otherText[1])
	}
}

func TestQuestionOverlayTabDoesNotFlushInactiveOtherBuffer(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	o.current = 1
	o.restoreCursor()

	// A non-editing buffer is stale scratch state and must never be persisted by
	// tab navigation, even if one remains after an older or interrupted state.
	o.otherBuf = []rune("stale Q1 text")
	o.otherCursor = len(o.otherBuf)
	o.editingOther = false
	o.handleKey(parsedKey{kind: rawKeyTab})

	if !o.inSubmitView() {
		t.Fatalf("Tab should navigate to submit view, current=%d", o.current)
	}
	if o.otherText[1] != "" {
		t.Fatalf("inactive buffer was flushed into Q2: %q", o.otherText[1])
	}
}

func TestQuestionOverlayOtherTextIsolatedAcrossQuestionsAndSubmission(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())

	// Answer Q1 with one custom value.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "first answer" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyEnter})

	// Answer Q2 with a different custom value, advancing to submit review.
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	for _, r := range "second answer" {
		o.handleKey(parsedKey{kind: rawKeyRune, r: r})
	}
	o.handleKey(parsedKey{kind: rawKeyEnter})
	if !o.inSubmitView() {
		t.Fatalf("expected submit view after Q2, current=%d", o.current)
	}

	// Navigate back through both questions, then forward again. The shared edit
	// buffer must not overwrite either question while no edit session is active.
	// Q2's Other answer takes focus back on arrival, and ←/→ then move its
	// caret, so the tab bar is walked with Shift+Tab / Tab from here on.
	o.handleKey(parsedKey{kind: rawKeyLeft})     // Q2
	o.handleKey(parsedKey{kind: rawKeyShiftTab}) // Q1
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	q1Render := stripANSI(buf.String())
	if !strings.Contains(q1Render, "Other: first answer") || strings.Contains(q1Render, "Other: second answer") {
		t.Fatalf("Q1 rendered the wrong Other text:\n%s", q1Render)
	}

	o.handleKey(parsedKey{kind: rawKeyTab}) // Q2
	if got := o.otherText; got[0] != "first answer" || got[1] != "second answer" {
		t.Fatalf("Other answers changed while switching tabs: %v", got)
	}
	buf.Reset()
	o.render()
	q2Render := stripANSI(buf.String())
	if !strings.Contains(q2Render, "Other: second answer") || strings.Contains(q2Render, "Other: first answer") {
		t.Fatalf("Q2 rendered the wrong Other text:\n%s", q2Render)
	}

	// Move to review and submit, then verify the serialized question mapping.
	o.handleKey(parsedKey{kind: rawKeyTab})
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done || !dec.Approved {
		t.Fatalf("commit failed: done=%v dec=%+v", done, dec)
	}
	var ans state.AskAnswer
	if err := json.Unmarshal([]byte(dec.AskAnswerJSON), &ans); err != nil {
		t.Fatalf("decode answer: %v", err)
	}
	got := make(map[string]string, len(ans.Answers))
	for _, item := range ans.Answers {
		got[item.QuestionID] = item.OtherText
	}
	if got["q1"] != "first answer" || got["q2"] != "second answer" {
		t.Fatalf("submitted Other answers mapped to wrong questions: %v", got)
	}
}

func TestQuestionOverlayOtherEnterOnEmptyOtherEntersEditMode(t *testing.T) {
	o := newTestOverlay(sampleForm())
	// Move cursor to "Other" row (index 2 for 2-option sample form).
	o.handleKey(parsedKey{kind: rawKeyDown})
	o.handleKey(parsedKey{kind: rawKeyDown})
	// syncOtherEditMode already set editingOther=true. Enter on empty Other
	// in edit mode does nothing (no advance).
	_, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if done {
		t.Fatal("should not finalize on empty Other Enter")
	}
}

func TestQuestionOverlayOtherRenderShowsOtherRow(t *testing.T) {
	o := newTestOverlay(sampleForm())
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "Other") {
		t.Fatalf("expected 'Other' row in render: %q", buf.String())
	}
	if !strings.Contains(buf.String(), "type to enter custom text") {
		t.Fatalf("expected placeholder hint in render: %q", buf.String())
	}
}

func TestQuestionOverlayChatAboutThisNumberUnique(t *testing.T) {
	o := newTestOverlay(sampleForm())
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	out := stripANSI(buf.String())
	// sampleForm has 2 options → Other=3, Chat about this=4
	if !strings.Contains(out, "3. Other") {
		t.Fatalf("expected '3. Other' in render:\n%s", out)
	}
	if !strings.Contains(out, "4. Chat about this") {
		t.Fatalf("expected '4. Chat about this' in render:\n%s", out)
	}
}

// "Chat about this" clarifies rather than cancelling: the ask is refused and
// the turn carries on so the model can ask what the person wants to clarify.
// The contract was revised in 2026-11; the old case here asserted a cancel.
func TestQuestionOverlayChatAboutThisRefusesWithClarify(t *testing.T) {
	o := newTestOverlay(sampleForm())
	for o.cursor < o.chatIdx() {
		o.handleKey(parsedKey{kind: rawKeyDown})
	}
	dec, done := o.handleKey(parsedKey{kind: rawKeyEnter})
	if !done {
		t.Fatalf("chat row must close the form: dec=%+v", dec)
	}
	if dec.Cancelled || !dec.Denied || !dec.AskClarify {
		t.Fatalf("chat about this must refuse with clarify, not cancel: dec=%+v", dec)
	}
	if !strings.Contains(dec.AskAnswerJSON, `"answers"`) {
		t.Fatalf("the form's partial answer must ride along: %q", dec.AskAnswerJSON)
	}
}

// The declined ask card says the person refused to answer and lists what was
// asked — never the engine's clarify instruction, and never the empty-body
// placeholder.
func TestDeclinedAskCardDrawsTheQuestionsNotTheClarifyText(t *testing.T) {
	evt := tool.DeniedToolStep("call-1", "user_interaction", map[string]any{"questions": []any{
		map[string]any{
			"header":   "轮询方案",
			"question": "最多等待多久？",
			"options":  []any{map[string]any{"label": "60 秒"}, map[string]any{"label": "15 秒"}},
		},
	}}, "The user wants to clarify these questions.")
	meta := tool.BuildToolMeta(evt)
	body, _ := cardBodyForTest(evt, tool.DefaultMaxFormattedBody)
	frame := Frame{
		Kind: FrameTool, Title: meta.ToolName, Content: body, Final: true, ToolMeta: meta,
	}
	var out bytes.Buffer
	NewRenderer(&out, &out).renderCompactFrame(frame, "tool", toolHeaderColor(frame))
	plain := stripANSI(out.String())
	for _, want := range []string{"User declined to answer questions", "最多等待多久？ (60 秒 / 15 秒)"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("declined ask card missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{"(no output)", "The user wants to clarify"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("declined ask card must not show %q:\n%s", unwanted, plain)
		}
	}
}

// A declined ask is not an error: its head keeps the ordinary tool ink (and the
// flat gray under NO_COLOR), not the red of a failed or denied call.
func TestDeniedAskHeaderColor(t *testing.T) {
	f := Frame{Kind: FrameTool, Title: "user_interaction", ToolMeta: tool.ToolMeta{Status: "denied"}}
	if got := toolHeaderColor(f); got != ordinaryToolHeaderColor {
		t.Fatalf("declined ask header color = %q, want %q", got, ordinaryToolHeaderColor)
	}
	t.Setenv("NO_COLOR", "1")
	if got := toolHeaderColor(f); got != "244" {
		t.Fatalf("declined ask header color under NO_COLOR = %q, want 244", got)
	}
}

func TestQuestionOverlayNavBarRendering(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	out := buf.String()
	// Nav bar should contain chips with headers and a Submit tab.
	if !strings.Contains(out, "q1") || !strings.Contains(out, "q2") {
		t.Fatalf("nav bar missing question headers: %q", out)
	}
	if !strings.Contains(out, "Submit") {
		t.Fatalf("nav bar missing Submit tab: %q", out)
	}
	if !strings.Contains(out, "←") || !strings.Contains(out, "→") {
		t.Fatalf("nav bar missing arrows: %q", out)
	}
	// Unanswered questions show ☐.
	if !strings.Contains(out, "☐") {
		t.Fatalf("nav bar missing unanswered checkbox: %q", out)
	}
}

func TestQuestionOverlayNavBarAnsweredCheckmark(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	// Answer Q1 by pressing Enter (selects X, advances to Q2).
	o.handleKey(parsedKey{kind: rawKeyEnter})
	// Go back to Q1 to check the nav bar.
	o.handleKey(parsedKey{kind: rawKeyLeft})
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	if !strings.Contains(buf.String(), "✔") {
		t.Fatalf("nav bar missing answered checkmark: %q", buf.String())
	}
}

func TestQuestionOverlaySubmitViewRendering(t *testing.T) {
	o := newTestOverlay(twoQuestionForm())
	// Answer both questions.
	o.handleKey(parsedKey{kind: rawKeyEnter}) // Q1: X, advance to Q2
	o.handleKey(parsedKey{kind: rawKeyEnter}) // Q2: Z, advance to submit view
	buf := &bytes.Buffer{}
	o.out = buf
	o.render()
	out := buf.String()
	if !strings.Contains(out, "Review your answers") {
		t.Fatalf("submit view missing title: %q", out)
	}
	if !strings.Contains(out, "Submit answers") || !strings.Contains(out, "Cancel") {
		t.Fatalf("submit view missing submit/cancel options: %q", out)
	}
	if !strings.Contains(out, "→") {
		t.Fatalf("submit view missing answer arrows: %q", out)
	}
}

// The three browser tools' approval questions (plan 547). The read-only one is
// approval-free in the engine, so its card only appears when the operator wrote
// an ask rule for it; the two page-changing ones ask in their own words, and
// browser_act's explain block names the action and the site the remember choice
// covers.
func TestApprovalQuestionForBrowserKinds(t *testing.T) {
	payload := `{"action":"navigate","url":"https://github.com/x"}`
	for _, tc := range []struct{ tool, want string }{
		{"browser", "Read the browser?"},
		{"browser_act", "Let the agent do this in your browser?"},
		{"browser_evaluate", "Run this JavaScript in the page?"},
	} {
		req := turn.ToolApprovalRequest{ToolName: tc.tool, PermissionToolName: tc.tool, ToolInputJSON: payload}
		if got := approvalTitle(req); got != tc.want {
			t.Errorf("approvalTitle(%s) = %q, want %q", tc.tool, got, tc.want)
		}
	}

	req := turn.ToolApprovalRequest{ToolName: "browser_act", PermissionToolName: "browser_act", ToolInputJSON: payload}
	if !isApprovalBrowserAct(req) {
		t.Fatal("isApprovalBrowserAct = false for a browser_act approval")
	}
	if isApprovalWebFetch(req) {
		t.Fatal("isApprovalWebFetch = true for a browser_act approval")
	}
	action, site := approvalBrowserActFacts(req)
	if action != "navigate" || site != "https://github.com/x" {
		t.Fatalf("browser_act facts = (%q, %q), want the action and the site", action, site)
	}
	// Remembering is per site: the domain prefix is what the remember choice
	// stores, and the panel words it from that rule.
	req.PrefixRuleContent = "domain:github.com"
	rule, _, prefixMode := overlayRuleContent(req)
	if rule != "domain:github.com" || !prefixMode {
		t.Fatalf("overlayRuleContent = (%q, %v), want the domain prefix rule", rule, prefixMode)
	}
}

// The request the engine builds carries the tool's canonical permission name
// (BrowserAct, BrowserEvaluate, WebFetch, WebSearch), while the title table is
// keyed by the registered snake name: the card must still ask its own question
// rather than the generic "Allow this call?" (plan 555).
func TestApprovalTitleWithCanonicalPermissionToolName(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		input map[string]any
		perm  string
		title string
	}{
		{"browser_act", map[string]any{"action": "tab_open", "url": "https://example.com"}, "BrowserAct", "Let the agent do this in your browser?"},
		{"browser_evaluate", map[string]any{"expression": "document.title"}, "BrowserEvaluate", "Run this JavaScript in the page?"},
		{"web_fetch", map[string]any{"url": "https://example.com"}, "WebFetch", "Fetch this page from the public web?"},
		{"web_search", map[string]any{"query": "forebrain"}, "WebSearch", "Search the public web?"},
	} {
		req, _, _ := turn.BuildToolApprovalRequest(turn.ApprovalSource{
			SessionID: "s", ToolName: tc.tool, ActionKind: tc.tool, ToolInput: tc.input,
		}, nil)
		if req.PermissionToolName != tc.perm {
			t.Fatalf("BuildToolApprovalRequest(%s) PermissionToolName = %q, want %q", tc.tool, req.PermissionToolName, tc.perm)
		}
		if got := approvalTitle(req); got != tc.title {
			t.Errorf("approvalTitle(%s) = %q, want %q", tc.tool, got, tc.title)
		}
	}
}

// multilineEditorOpts are the options a /config multiline field opens its
// editor with: the page's own key words, the "New value" label above the box
// and the setting's help sentence under it. The tab bar (Chrome) is left nil
// so the editor draws its own title.
func multilineEditorOpts() ActionOptions {
	return ActionOptions{
		Page:      true,
		Keys:      configChoiceKeys,
		Label:     configEditorLabel,
		Help:      "Instructions for the model.",
		Multiline: true,
	}
}

func multilineEditorLines(n int) string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %02d of the prompt", i+1)
	}
	return strings.Join(lines, "\n")
}

// TestMultilineEditorHeadKeepsTheLinesAboveTheCaret pins the multiline
// editor's head as a bounded window — the same contract the /memories editor
// follows (plan 623): the title, one row naming the lines it left out, the two
// lines nearest the caret, then the label the page draws above the box. The
// caret's own line stays the field and every line below it stays in the body.
func TestMultilineEditorHeadKeepsTheLinesAboveTheCaret(t *testing.T) {
	text := multilineEditorLines(30)
	value := []rune(text)
	p := multilineEditorPanel("Prompt", value, len(value), "esc to cancel", multilineEditorOpts())

	require.Len(t, p.head, 5, "the head is the title, the omitted-lines row, the two lines above the caret and the label")
	require.Equal(t, "Prompt", stripANSI(p.head[0].text))
	require.Equal(t, "… 27 more lines above", p.head[1].text)
	require.Same(t, &panelHintStyle, p.head[1].style, "the omitted-lines row reads as a hint, not as content")
	require.Equal(t, "line 28 of the prompt", p.head[2].text)
	require.Equal(t, "line 29 of the prompt", p.head[3].text)
	require.Equal(t, configEditorLabel, p.head[4].text, "the label stays the last head row, as it was")

	require.NotNil(t, p.field, "the caret's own line is the field")
	require.Equal(t, "line 30 of the prompt", string(p.field.text))
	require.Equal(t, len("line 30 of the prompt"), p.field.cursor, "the caret keeps its column inside the line it stands on")
	require.Len(t, p.body, 1, "the help sentence is the only body row here: no line sits below the caret")
	require.Equal(t, "Instructions for the model.", p.body[0].text)
	require.Equal(t, "ctrl+enter to save enter for a new line esc to cancel", p.hint)
}

// TestMultilineEditorHeadBoundaryCases pins the head window at its edges: an
// empty value, one line, exactly the capped lines above the caret, one line
// past the cap, the caret at a line's end, the caret in the middle of the text
// with lines below it, and a long text whose caret stands far below its start
// with lines below it as well — the window and the body at once.
func TestMultilineEditorHeadBoundaryCases(t *testing.T) {
	cases := []struct {
		name      string
		value     string
		cursor    int
		wantHead  []string
		wantField string
		wantBelow []string
	}{
		{
			name:      "empty value",
			value:     "",
			cursor:    0,
			wantHead:  []string{"Prompt", configEditorLabel},
			wantField: "",
			wantBelow: nil,
		},
		{
			name:      "single line",
			value:     "only line",
			cursor:    len("only line"),
			wantHead:  []string{"Prompt", configEditorLabel},
			wantField: "only line",
			wantBelow: nil,
		},
		{
			name:      "exactly the capped lines above",
			value:     "one\ntwo\nthree",
			cursor:    len("one\ntwo\n"),
			wantHead:  []string{"Prompt", "one", "two", configEditorLabel},
			wantField: "three",
			wantBelow: nil,
		},
		{
			name:      "one line past the cap",
			value:     "one\ntwo\nthree\nfour",
			cursor:    len("one\ntwo\nthree\n"),
			wantHead:  []string{"Prompt", "… 1 more line above", "two", "three", configEditorLabel},
			wantField: "four",
			wantBelow: nil,
		},
		{
			name:      "caret at the head of the 20th line of a 30 line text",
			value:     multilineEditorLines(30),
			cursor:    strings.Index(multilineEditorLines(30), "line 20 of the prompt"),
			wantHead:  []string{"Prompt", "… 17 more lines above", "line 18 of the prompt", "line 19 of the prompt", configEditorLabel},
			wantField: "line 20 of the prompt",
			wantBelow: strings.Split(multilineEditorLines(30), "\n")[20:],
		},
		{
			name:      "caret at the end of the last line",
			value:     "one\ntwo\nthree",
			cursor:    len("one\ntwo\nthree"),
			wantHead:  []string{"Prompt", "one", "two", configEditorLabel},
			wantField: "three",
			wantBelow: nil,
		},
		{
			name:      "caret on a middle line",
			value:     "one\ntwo\nthree\nfour",
			cursor:    len("one\ntwo"),
			wantHead:  []string{"Prompt", "one", configEditorLabel},
			wantField: "two",
			wantBelow: []string{"three", "four"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := []rune(tc.value)
			p := multilineEditorPanel("Prompt", value, tc.cursor, "esc to cancel", multilineEditorOpts())

			require.Len(t, p.head, len(tc.wantHead), "the head is the title, the windowed lines above the caret and the label")
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i].text)
			}
			require.NotNil(t, p.field)
			require.Equal(t, tc.wantField, string(p.field.text))
			require.Equal(t, tc.cursor-multilineLineStart(value, tc.cursor), p.field.cursor)
			require.Equal(t, tc.value, string(value), "no case cuts the text the editor saves")

			want := append(append([]string{}, tc.wantBelow...), "Instructions for the model.")
			got := make([]string, 0, len(p.body))
			for _, line := range p.body {
				got = append(got, line.text)
			}
			require.Equal(t, want, got, "every line below the caret still rides the body")
		})
	}
}

// TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen pins the panel the
// editor lays out: with the head windowed, the caret's row and the footer sit
// inside the room the terminal gives the panel, the panel's height stops
// growing with the text, and the body's own window counts the lines below the
// caret that it left out.
func TestMultilineEditorLayoutKeepsTheCaretAndHintOnScreen(t *testing.T) {
	const width, rows = 78, 11
	for _, tc := range []struct {
		name          string
		lines         int
		caretAt       int
		wantHead      []string
		wantCaretRow  int
		wantCaretText string
		wantLines     int
		wantBodyFirst string
		wantBodyLast  string
		wantNote      string
	}{
		{
			name:    "caret at the end of a 30 line text",
			lines:   30,
			caretAt: -1, // the caret stands at the very end of the text
			wantHead: []string{"Prompt", "… 27 more lines above", "line 28 of the prompt",
				"line 29 of the prompt", configEditorLabel},
			wantCaretRow:  7,
			wantCaretText: "line 30 of the prompt",
			wantLines:     13,
		},
		{
			name:    "caret at the end of a 200 line text",
			lines:   200,
			caretAt: -1,
			wantHead: []string{"Prompt", "… 197 more lines above", "line 198 of the prompt",
				"line 199 of the prompt", configEditorLabel},
			wantCaretRow:  7,
			wantCaretText: "line 200 of the prompt",
			wantLines:     13,
		},
		{
			name:     "caret at the start of a 30 line text",
			lines:    30,
			caretAt:  0,
			wantHead: []string{"Prompt", configEditorLabel},
			// head 2, the blank row, the bar's three rows and the blank row
			// above the body put the field's text on row 4.
			wantCaretRow:  4,
			wantCaretText: "line 01 of the prompt",
			wantLines:     11,
			wantBodyFirst: "line 02 of the prompt",
			wantBodyLast:  "line 03 of the prompt",
			wantNote:      "↓ 28 more",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value := []rune(multilineEditorLines(tc.lines))
			cursor := len(value)
			if tc.caretAt >= 0 {
				cursor = tc.caretAt
			}
			p := multilineEditorPanel("Prompt", value, cursor, "esc to cancel", multilineEditorOpts())
			require.Len(t, p.head, len(tc.wantHead))
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i].text)
			}

			layout := p.layout(width, rows, 0, true)
			require.Len(t, layout.lines, tc.wantLines, "the panel's height stops growing with the text")
			require.Equal(t, tc.wantCaretRow, layout.caretRow, "the caret's row sits right under the bounded head")
			require.Less(t, layout.caretRow, rows, "the caret's row is inside the room the terminal gives the panel")

			plain := stripANSIAll(layout.lines)
			require.Contains(t, plain[layout.caretRow], tc.wantCaretText)
			require.Contains(t, plain[len(plain)-1], "ctrl+enter to save", "the footer stays inside the panel")
			if tc.wantBodyFirst != "" {
				require.Contains(t, plain[layout.caretRow+3], tc.wantBodyFirst, "the body window opens on the line below the caret")
				require.Contains(t, plain[len(plain)-3], tc.wantBodyLast, "and shows the body rows the room holds")
				require.Equal(t, tc.wantNote, strings.TrimSpace(plain[len(plain)-2]), "the note counts the lines still below")
			}
		})
	}
}

// TestMultilineEditorKeysKeepTheWholeText drives the real editor: ↑↑↑ moves
// the caret up three lines and Ctrl+Enter saves — the text handed back is the
// whole text, byte for byte, whatever the head's window left out of view.
func TestMultilineEditorKeysKeepTheWholeText(t *testing.T) {
	text := multilineEditorLines(30)
	res, err := pickerKeys(t, keyUp+keyUp+keyUp+"\n").InputActions("", text, multilineEditorOpts())
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, text, res.Text, "the window folds lines out of view, never out of the saved text")
}
