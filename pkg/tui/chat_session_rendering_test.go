package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/peer"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/state/dbx"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

func TestCJKComposerBlockNoExtraBlankLines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	text := "到底是发生了什么事情"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	plain := stripANSI(strings.Join(r.vpLastComposer.lines, "\n"))
	fmt.Println("Composer lines:")
	for i, line := range r.vpLastComposer.lines {
		fmt.Printf("  %d: %q\n", i, stripANSI(line))
	}
	fmt.Printf("Total lines: %d\n", len(r.vpLastComposer.lines))
	fmt.Printf("Cursor: row=%d col=%d\n", r.vpLastComposer.cursorRow, r.vpLastComposer.cursorCol)

	// A normal composer with short CJK text should have exactly:
	// blank spacer + border + prompt line + border + footer = 5 lines
	if len(r.vpLastComposer.lines) != 5 {
		t.Fatalf("expected 5 composer lines for short CJK text, got %d\nplain:\n%s", len(r.vpLastComposer.lines), plain)
	}
}

func TestCJKComposerPaintOutputNoExtraBlankLines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	text := "到底是发生了什么事情"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	output := out.String()
	// Count how many lines the output contains (transcript + composer)
	lines := strings.Split(output, "\r\n")
	fmt.Printf("Paint output has %d CRLF-separated chunks\n", len(lines))

	// The composer block should be bottom-pinned; the last few lines should be
	// the composer content with no trailing blank lines.
	for i := len(lines) - 5; i < len(lines); i++ {
		if i >= 0 {
			fmt.Printf("  line %d: %q\n", i, stripANSI(lines[i]))
		}
	}
}

func TestCJKComposerWithTrailingNewlines(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	r := NewRenderer(nil, nil)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	// Simulate draft text with trailing newlines (possible IME artifact).
	text := "到底是发生了什么事情\n\n\n"
	cursor := len([]rune(text))
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})

	fmt.Println("Composer lines with trailing newlines:")
	for i, line := range r.vpLastComposer.lines {
		fmt.Printf("  %d: %q\n", i, stripANSI(line))
	}
	fmt.Printf("Total lines: %d\n", len(r.vpLastComposer.lines))
}

func TestResumeAfterDenialNotifiesExitPlanCardWithFeedback(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, "Please add rollback criteria."); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "make a plan")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:   act.ID,
		RunID:      run.ID,
		SessionID:  "session-1",
		ToolName:   "exit_plan_mode",
		ToolStepID: "exit-call-1",
		SessionSnapshot: []llm.Message{llm.AssistantMessage(nil, llm.ToolCall{
			ID:       "exit-call-1",
			Type:     llm.ToolTypeFunction,
			Function: llm.FunctionCall{Name: "exit_plan_mode", Arguments: `{}`},
		})},
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "exit-call-1" || event.Msg.ToolName != "exit_plan_mode" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "denied" || event.Msg.Content != "Please add rollback criteria." {
			t.Fatalf("notification terminal state = %#v", event.Msg)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied exit-plan notification")
	}
}

func TestPendingApprovalToolStepIDUsesMatchingLastToolCall(t *testing.T) {
	snapshot := []llm.Message{llm.AssistantMessage(nil,
		llm.ToolCall{ID: "other-call", Function: llm.FunctionCall{Name: "shell"}},
		llm.ToolCall{ID: "exit-call", Function: llm.FunctionCall{Name: "exit_plan_mode"}},
	)}
	if got := turn.PendingApprovalToolStepID(snapshot, "exit_plan_mode"); got != "exit-call" {
		t.Fatalf("step ID = %q, want exit-call", got)
	}
	if got := turn.PendingApprovalToolStepID(snapshot, "missing"); got != "" {
		t.Fatalf("missing tool step ID = %q, want empty", got)
	}
}

func TestResumeAfterDenialCancelsOriginatingReadFileCard(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", map[string]any{"path": "/outside"})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "read outside file")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "completed-call", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"pwd"}`}},
			llm.ToolCall{ID: "read-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/outside/note.txt","offset":0,"limit":20}`}},
		),
		llm.ToolResultMessage("completed-call", llm.Text("/workspace")),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "request_permissions",
		ToolStepID:      "read-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "read-call-1" || event.Msg.ToolName != "read_file" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "canceled" || event.Msg.ToolPhase != "tool_call_completed" || event.Msg.Duration != 0 {
			t.Fatalf("notification terminal state = %#v", event.Msg)
		}
		if event.Msg.FilePath != "/outside/note.txt" || event.Msg.ToolMeta.Input["file_path"] != "/outside/note.txt" {
			t.Fatalf("notification input = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Input["limit"] != float64(20) {
			t.Fatalf("notification structured input = %#v", event.Msg.ToolMeta.Input)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for canceled read-file notification")
	}
}

func TestResumeAfterDenialMarksDirectRequestPermissionsCardDenied(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	defer db.Close()

	actions := newTestActions(t, db)
	act, err := actions.CreatePending(ctx, "s1", "request_permissions", map[string]any{"request_permissions": true})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, ""); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	runs := &state.RunStore{DB: db}
	if err := state.NewSessionStore(db, "main").Ensure(ctx, "session-1", "session-1"); err != nil {
		t.Fatal(err)
	}
	run, err := runs.CreateRun(ctx, "session-1", "request extra permissions")
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	// The model called request_permissions directly, so the pending tool call
	// is the request_permissions call itself.
	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "rp-call-1", Type: llm.ToolTypeFunction, Function: llm.FunctionCall{Name: "request_permissions", Arguments: `{"reason":"inspect","permissions":{"file_system":{"read":["/outside"]}}}`}},
		),
	}
	cs := sessionEnv{Home: home, ActionSvc: actions, RunSvc: runs}.session()
	settleAsyncResumesOnCleanup(t, cs)
	notified := make(chan NewMessageMsg, 1)
	cs.PrependUINotify(func(msg any) {
		if event, ok := msg.(NewMessageMsg); ok {
			notified <- event
		}
	})
	cs.setPendingApproval(&chatApprovalResume{
		ActionID:        act.ID,
		RunID:           run.ID,
		SessionID:       "session-1",
		ToolName:        "request_permissions",
		ToolStepID:      "rp-call-1",
		SessionSnapshot: snapshot,
	})
	t.Cleanup(cs.stopUINotificationDispatcher)

	if !cs.resumeAfterDenial(context.Background(), act.ID) {
		t.Fatal("resumeAfterDenial returned false")
	}
	select {
	case event := <-notified:
		if event.Msg.StepID != "rp-call-1" || event.Msg.ToolName != "request_permissions" {
			t.Fatalf("notification identity = %#v", event.Msg)
		}
		if event.Msg.ToolMeta.Status != "denied" {
			t.Fatalf("notification status = %q want denied", event.Msg.ToolMeta.Status)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for denied request_permissions notification")
	}
}

func TestPendingApprovalToolCallAllowedRootUsesUnresolvedOriginalCall(t *testing.T) {
	snapshot := []llm.Message{
		llm.AssistantMessage(nil,
			llm.ToolCall{ID: "completed-call", Function: llm.FunctionCall{Name: "shell", Arguments: `{"command":"pwd"}`}},
			llm.ToolCall{ID: "read-call", Function: llm.FunctionCall{Name: "read_file", Arguments: `{"file_path":"/outside/note.txt"}`}},
		),
		llm.ToolResultMessage("completed-call", llm.Text("/workspace")),
	}
	call, ok := turn.PendingApprovalToolCall(snapshot, "request_permissions", "")
	if !ok || call.ID != "read-call" || call.Function.Name != "read_file" {
		t.Fatalf("pending call = %#v, ok=%t", call, ok)
	}
}

// compactCheckpointFrame builds a finalized compact block whose body is a
// Markdown checkpoint long enough to fold.
func compactCheckpointFrame() Frame {
	return Frame{
		Kind: FrameMemoryCompact, Title: compactTitleDone, StepID: "compact-1", Final: true,
		Summary: "120k → 28k tokens (−76%) 3s",
		Content: "# Context Checkpoint: Filter pip artifacts\n\n## Goal\n\n- item one\n- item two\n- item three\n\nTrailing **prose** about the checkpoint.\n",
	}
}

// A folded compact block promises "click to expand" on its truncation hint, so
// every row of the block — not just the header — must toggle it.
func TestCompactBlockTogglesOnAnyRow(t *testing.T) {
	vm := &viewModel{}
	vm.append(compactCheckpointFrame())
	vr := renderViewport(vm, 90, 40, 0, DiffThemeDark)
	if len(vr.lines) < 2 {
		t.Fatalf("compact block did not fold: %d lines", len(vr.lines))
	}
	hintRow := len(vr.lines) - 1
	if !strings.Contains(vr.lines[hintRow], "click to expand") {
		t.Fatalf("last folded row is not the truncation hint: %q", vr.lines[hintRow])
	}
	for row := range vr.lines {
		if !vr.isClickableRow(row, vm) {
			t.Errorf("row %d is not clickable", row)
		}
	}
	if !vm.toggleAtScreenRow(vr, hintRow) {
		t.Fatalf("clicking the truncation hint did not expand the block")
	}
	expanded := renderViewport(vm, 90, 60, 0, DiffThemeDark)
	if len(expanded.lines) <= len(vr.lines) {
		t.Fatalf("expanded block is not longer: %d <= %d", len(expanded.lines), len(vr.lines))
	}
	if !vm.toggleAtScreenRow(expanded, 0) {
		t.Fatalf("clicking the header did not collapse the block")
	}
}

// The compact body carries only the checkpoint, rendered as Markdown: no
// strategy/reason debug lines, and no literal "#"/list markup.
func TestCompactBlockRendersCheckpointAsMarkdown(t *testing.T) {
	vm := &viewModel{}
	f := compactCheckpointFrame()
	vm.append(f)
	if b := vm.blocks[0]; b != nil {
		b.expanded = true
	}
	lines := renderViewport(vm, 90, 60, 0, DiffThemeDark).lines
	body := strings.Join(lines, "\n")
	for _, banned := range []string{"strategy:", "model_context_window_pressure", "# Context Checkpoint"} {
		if strings.Contains(body, banned) {
			t.Errorf("compact body still contains %q:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "Context Checkpoint: Filter pip artifacts") {
		t.Errorf("checkpoint heading missing:\n%s", body)
	}
	if !strings.Contains(body, "item three") {
		t.Errorf("checkpoint body missing:\n%s", body)
	}
	// The banner belongs on the header line, next to the title.
	if !strings.Contains(lines[0], compactTitleDone+" 120k → 28k tokens (−76%) 3s") {
		t.Errorf("header lost the compact banner: %q", lines[0])
	}
}

// TestPaintCJKCaretColumn enables viewport mode + software cursor and verifies
// the painted caret CUP column matches the expected display column for each
// cursor position in CJK text. The composer prompt is "› " (2 cols), so for
// "我爱北京" (each CJK = 2 cols), the caret at logical cursor N must be painted
// at 1-based screen column 3 + 2*N.
func TestPaintCJKCaretColumn(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	// rune -> cumulative display width: 我=2 爱=4 北=6 京=8
	for cursor := 0; cursor <= 4; cursor++ {
		t.Run(fmt.Sprintf("cursor=%d", cursor), func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)
			cur := cursor
			r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cur})
			r.EnableSoftwareCursor()
			out.Reset()
			r.mu.Lock()
			r.cursorBlinkVisible = true // force the on-phase so the block + CUP are emitted
			r.paintViewportLocked()
			paint := out.String()
			r.mu.Unlock()

			wantCol := 3 + 2*cursor // 1-based: prompt(2) + contentWidth
			wantRow := r.vpBodyHeight + r.vpLastComposer.cursorRow + 1
			wantCUP := fmt.Sprintf("\x1b[%d;%dH", wantRow, wantCol)
			if !strings.Contains(paint, wantCUP) {
				t.Fatalf("cursor=%d: painted caret CUP not found at expected %q.\nLayout cursorCol=%d (want %d). paint:\n%q",
					cursor, wantCUP, r.vpLastComposer.cursorCol, wantCol-1, paint)
			}
			t.Logf("cursor=%d: OK caret at col %d (1-based)", cursor, wantCol)
		})
	}
}

// TestSoftwareCursorBlockPreservesWideRune verifies the fix for the CJK caret
// corruption bug. When the caret sits in front of a wide (CJK) rune, the
// software cursor must re-emit that rune in reverse video (covering BOTH cells)
// rather than painting a single 1-cell reverse space that overwrites only the
// wide rune's first cell and leaves a dangling second cell — which made the
// caret visually drift by one CJK column.
func TestSoftwareCursorBlockPreservesWideRune(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	// At cursor=2 the caret is between 爱 and 北; the cell at the caret is 北
	// (wide, 2 cells). The reverse block must contain 北, not a bare space.
	cursor := 2
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	// The wide rune 北 must appear inside the reverse-video block.
	wantBlock := "\x1b[7m北\x1b[0m"
	if !strings.Contains(paint, wantBlock) {
		t.Fatalf("caret before wide rune 北 must re-emit 北 in reverse (%q), "+
			"not a 1-cell space that corrupts the wide char. paint:\n%q", wantBlock, paint)
	}
	// And it must NOT be the old bare-space block over 北's first cell.
	if strings.Contains(paint, "\x1b[7m \x1b[0m") {
		// A bare reverse space is only acceptable at end-of-line (cursor=4);
		// here (cursor=2) it indicates the wide-rune bug.
		t.Fatalf("caret before wide rune must not paint a 1-cell reverse space. paint:\n%q", paint)
	}
}

// TestSoftwareCursorBlockAfterAmbiguousWidthRune covers the composer half of
// the same caret arithmetic the pickers use. "·" is East Asian Ambiguous: the
// terminal draws it in one cell, so the caret behind "a·b" belongs in the cell
// right after "b". A width model that charged the rune two cells pushed the
// caret one column past the text and made it repaint the character it skipped.
func TestSoftwareCursorBlockAfterAmbiguousWidthRune(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "ab"
	cursor := 3 // end of line
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	col, glyph := softwareCaretCellFromPaint(t, paint)
	// "› " + "a·b", all one cell each, and the CUP column is 1-based.
	wantCol := lipgloss.Width(composerPromptMarker) + lipgloss.Width(text) + 1
	if col != wantCol {
		t.Errorf("caret painted at column %d, want %d (paint: %q)", col, wantCol, paint)
	}
	if glyph != " " {
		t.Errorf("caret at end of line painted %q, want a blank cell (paint: %q)", glyph, paint)
	}
}

// softwareCaretCellFromPaint pulls the one cell the software caret painted out
// of a frame: the column it addressed and the glyph it put there.
func softwareCaretCellFromPaint(t *testing.T, paint string) (col int, glyph string) {
	t.Helper()
	re := regexp.MustCompile("\x1b\\[[0-9]+;([0-9]+)H((?:\x1b\\[[0-9;]*m)*)\x1b\\[7m(.)")
	m := re.FindStringSubmatch(paint)
	if m == nil {
		t.Fatalf("no software caret cell in paint %q", paint)
	}
	col, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("caret column %q: %v", m[1], err)
	}
	return col, m[3]
}

// blinkCaretOn drives one full off->on cycle of the software caret and returns
// the bytes the on-phase paint emitted. The caret is a one-cell object, so a
// blink must produce only that cell: the assertion below is what keeps the
// blink from erasing and rewriting the line the user is typing on.
func blinkCaretOn(t *testing.T, r *Renderer, out *bytes.Buffer) string {
	t.Helper()
	r.mu.Lock()
	r.cursorBlinkVisible = false
	r.paintViewportLocked()
	out.Reset()
	r.cursorBlinkVisible = true
	r.paintViewportLocked()
	paint := out.String()
	r.mu.Unlock()
	if strings.Contains(paint, "\x1b[2K") {
		t.Fatalf("caret blink must repaint only the caret cell, never erase a screen row; got %q", paint)
	}
	return paint
}

// TestSoftwareCursorBlockEmptyCellAtEndOfLine verifies that at the end of the
// text (no rune to the right of the caret) the caret is still a 1-cell reverse
// space.
func TestSoftwareCursorBlockEmptyCellAtEndOfLine(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	text := "我爱北京"
	cursor := 4 // end of line
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderComposerState(ComposerRenderState{Text: text, Cursor: &cursor})
	r.EnableSoftwareCursor()
	paint := blinkCaretOn(t, r, &out)

	if !strings.Contains(paint, "\x1b[7m \x1b[0m") {
		t.Fatalf("caret at end of line must paint a 1-cell reverse space. paint:\n%q", paint)
	}
}

// TestCellAtDisplayCol exercises the cell-extraction helper directly: it must
// return the glyph occupying a display column together with the styling in
// effect there, so the software caret can repaint that one cell exactly.
func TestCellAtDisplayCol(t *testing.T) {
	// "› 我爱北京" with ANSI styling around the prompt + content.
	line := composerPromptStyle + composerPromptMarker + sharedBlockTextStyle + "我爱北京" + sharedBlockTextStyle + "\x1b[K\x1b[0m"
	// display cols (0-based): ›=0, space=1, 我=2-3, 爱=4-5, 北=6-7, 京=8-9
	cases := []struct {
		col       int
		wantGlyph string
		wantStyle string
	}{
		{0, "›", composerPromptStyle},
		{1, " ", composerPromptStyle},
		{2, "我", composerPromptStyle + sharedBlockTextStyle},
		{4, "爱", composerPromptStyle + sharedBlockTextStyle},
		{6, "北", composerPromptStyle + sharedBlockTextStyle},
		{8, "京", composerPromptStyle + sharedBlockTextStyle},
		// Past the text: the cell was painted by the line's erase-to-end-of-line,
		// so it carries the styling that was active at that EL — the composer
		// card's background — rather than the reset the line ends with.
		{10, " ", composerPromptStyle + sharedBlockTextStyle + sharedBlockTextStyle},
		// The second cell of a wide rune starts no rune of its own.
		{3, " ", composerPromptStyle + sharedBlockTextStyle},
		{-1, " ", ""},
	}
	for _, c := range cases {
		gotStyle, gotGlyph := cellAtDisplayCol([]string{line}, 0, c.col)
		if gotGlyph != c.wantGlyph || gotStyle != c.wantStyle {
			t.Errorf("col=%d: got (%q,%q) want (%q,%q)", c.col, gotStyle, gotGlyph, c.wantStyle, c.wantGlyph)
		}
	}
	// Out-of-range row.
	if _, glyph := cellAtDisplayCol([]string{line}, 5, 0); glyph != " " {
		t.Errorf("out-of-range row should return a blank cell, got %q", glyph)
	}
}

type pasteCursorVariant struct {
	name      string
	setup     func(w *os.File)
	setupWait time.Duration
}

// TestReproPasteCJKCursorOffsetVariants tries several paste/type variants and
// reports exactly where the raw reader inserts 大 when the user believes the
// caret is "after 爱" (logical cursor 2). A correct implementation always
// produces "我爱大北京".
func TestReproPasteCJKCursorOffsetVariants(t *testing.T) {
	drainInteractiveInputSeedQueue()
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	variants := []pasteCursorVariant{
		{
			name:      "bracketed_paste",
			setup:     bracketedPaste("我爱北京"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "bracketed_paste_trailing_newline",
			setup:     bracketedPaste("我爱北京\n"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "fast_typed_burst",
			setup:     fastType("我爱北京"),
			setupWait: 120 * time.Millisecond,
		},
		{
			name:      "slow_typed_ime",
			setup:     slowType("我爱北京", 25*time.Millisecond),
			setupWait: 120 * time.Millisecond,
		},
	}

	left := []byte{0x1b, '[', 'D'}
	for _, v := range variants {
		t.Run(v.name, func(t *testing.T) {
			drainInteractiveInputSeedQueue()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatalf("pipe: %v", err)
			}
			defer r.Close()

			session := newRTSession()
			state := &streamState{sessionID: "s1"}
			renderer := NewRenderer(io.Discard, io.Discard)

			var mu sync.Mutex
			events := readRawInputEvents(ctx, r, io.Discard, stubRawInputController{}, nil)
			go func() {
				for ev := range events {
					mu.Lock()
					handleActiveRunInput(ctx, session, renderer, nil, state, nil, ev, nil)
					mu.Unlock()
				}
			}()
			defer func() {
				cancel()
				_ = w.Close()
				for range events {
				}
			}()

			writeAll := func(b []byte) {
				if _, err := w.Write(b); err != nil {
					t.Fatalf("write: %v", err)
				}
			}

			v.setup(w)
			time.Sleep(v.setupWait)

			mu.Lock()
			draftAfter := state.composer.DraftText
			cursorAfter := state.composer.Cursor
			mu.Unlock()
			t.Logf("after setup: draft=%q cursor=%d", draftAfter, cursorAfter)

			// Move caret left until state.composer.Cursor == 2 (after 爱), but
			// also record the reader's cursor from each draft event to detect
			// divergence between paint cursor and insertion cursor.
			leftPresses := 0
			for {
				mu.Lock()
				c := state.composer.Cursor
				mu.Unlock()
				if c <= 2 {
					break
				}
				writeAll(left)
				leftPresses++
				time.Sleep(40 * time.Millisecond)
				if leftPresses > 10 {
					t.Fatalf("could not reach cursor 2 after %d left presses (cursor=%d)", leftPresses, c)
				}
			}
			t.Logf("reached cursor 2 after %d left presses", leftPresses)

			// Drain pending drafts so the insertion 大 is processed cleanly.
			time.Sleep(60 * time.Millisecond)

			writeAll([]byte("大"))
			// Single non-ASCII char is held as pasteBurst pendingFirstChar and
			// flushed after ~8ms idle, so wait long enough for the flush + the
			// draft round-trip through the handler.
			time.Sleep(150 * time.Millisecond)
			mu.Lock()
			stateDraft := state.composer.DraftText
			stateCursor := state.composer.Cursor
			mu.Unlock()
			t.Logf("after typing 大: stateDraft=%q stateCursor=%d", stateDraft, stateCursor)

			// 大 must be inserted at logical cursor 2 (right after 爱),
			// regardless of any trailing newline. A correct caret produces
			// "我爱大北京...".
			runes := []rune(stateDraft)
			wantPrefix := []rune("我爱大北京")
			if len(runes) < len(wantPrefix) || string(runes[:len(wantPrefix)]) != string(wantPrefix) {
				t.Errorf("INSERTION OFFSET: stateDraft=%q want prefix %q (leftPresses=%d)", stateDraft, string(wantPrefix), leftPresses)
			}
		})
	}
}

func bracketedPaste(content string) func(*os.File) {
	return func(w *os.File) {
		w.Write([]byte{0x1b, '[', '2', '0', '0', '~'})
		w.Write([]byte(content))
		w.Write([]byte{0x1b, '[', '2', '0', '1', '~'})
	}
}

func fastType(content string) func(*os.File) {
	return func(w *os.File) {
		w.Write([]byte(content))
	}
}

func slowType(content string, per time.Duration) func(*os.File) {
	return func(w *os.File) {
		for _, b := range []byte(content) {
			w.Write([]byte{b})
			time.Sleep(per)
		}
	}
}

// Every queue action must be visible while a run is working, otherwise the
// queue is only operable by users who already memorised the keys.
func TestQueuePreviewShowsEveryQueueShortcut(t *testing.T) {
	cases := []struct {
		name    string
		preview ComposerPendingInputPreview
		want    []string
	}{
		{
			name:    "pending steer",
			preview: ComposerPendingInputPreview{PendingSteers: []string{"adjust the plan"}, Editable: true},
			want:    []string{"press esc to interrupt", "⇧+← recall last queued", "tab queue follow-up"},
		},
		{
			name:    "rejected steer",
			preview: ComposerPendingInputPreview{RejectedSteers: []string{"retry"}, Editable: true},
			want:    []string{"⇧+← recall last queued", "tab queue follow-up"},
		},
		{
			name:    "queued follow-up",
			preview: ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true},
			want:    []string{"⇧+← recall last queued", "tab queue follow-up"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rendered := strings.Join(queuePreviewPlainLines(tc.preview, 100), "\n")
			for _, want := range tc.want {
				if !strings.Contains(rendered, want) {
					t.Fatalf("missing shortcut hint %q in:\n%s", want, rendered)
				}
			}
		})
	}
}

// A rejected steer is a follow-up that missed the steer window. The user never
// chose that state and cannot act on it differently, so it shares the follow-up
// section rather than getting a header that names an internal failure mode.
func TestQueuePreviewMergesRejectedSteersIntoFollowUps(t *testing.T) {
	lines := queuePreviewPlainLines(ComposerPendingInputPreview{
		RejectedSteers: []string{"missed the window"},
		QueuedMessages: []string{"ordinary follow-up"},
	}, 100)
	rendered := strings.Join(lines, "\n")

	headers := 0
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "•") {
			headers++
		}
	}
	if headers != 1 {
		t.Fatalf("expected a single follow-up header, got %d:\n%s", headers, rendered)
	}
	if strings.Contains(rendered, "end of turn") {
		t.Fatalf("the rejected-steer header must be gone:\n%s", rendered)
	}
	for _, want := range []string{"missed the window", "ordinary follow-up"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("merged section dropped %q:\n%s", want, rendered)
		}
	}
	// Listed in the order they will run: rejected steers are submitted first.
	if strings.Index(rendered, "missed the window") > strings.Index(rendered, "ordinary follow-up") {
		t.Fatalf("merged section must list messages in execution order:\n%s", rendered)
	}
}

// An empty queue shows no preview at all, so it must not show shortcuts either.
func TestQueuePreviewShowsNoShortcutsWhenEmpty(t *testing.T) {
	if got := formatComposerPendingInputPreview(ComposerPendingInputPreview{}, 100); len(got) != 0 {
		t.Fatalf("expected no preview rows for an empty queue, got %#v", got)
	}
}

// The hints wrap instead of being cut mid-key, which would leave a shortcut
// unreadable ("⇧+…") and hide the very key it documents. 40 columns is the
// floor: below that the wrap itself lands inside a key name, but the composer is
// unusable at that size anyway.
func TestQueuePreviewShortcutsWrapInsteadOfTruncating(t *testing.T) {
	preview := ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true}
	for _, width := range []int{120, 100, 80, 60, 40} {
		rows := composerPreviewShortcutLines(composerQueueShortcutHints(preview), "  ", width)
		if len(rows) == 0 {
			t.Fatalf("width %d: no shortcut rows rendered", width)
		}
		joined := strings.Join(rows, " ")
		for _, key := range []string{"⇧+←", "tab"} {
			if !strings.Contains(joined, key) {
				t.Fatalf("width %d: key %q was dropped:\n%s", width, key, strings.Join(rows, "\n"))
			}
		}
		for _, row := range rows {
			if strings.HasSuffix(row, "…") {
				t.Fatalf("width %d: row was truncated mid-hint: %q", width, row)
			}
			if got := displayLineWidth(row); got > width-1 {
				t.Fatalf("width %d: row overflows at %d columns: %q", width, got, row)
			}
		}
	}
}

// At a usable terminal width the whole block stays compact: the queue must not
// push the transcript off screen to document itself.
func TestQueuePreviewShortcutsStayCompactAtNormalWidths(t *testing.T) {
	preview := ComposerPendingInputPreview{QueuedMessages: []string{"then commit"}, Editable: true}
	for _, width := range []int{100, 120} {
		if rows := composerPreviewShortcutLines(composerQueueShortcutHints(preview), "  ", width); len(rows) != 1 {
			t.Fatalf("width %d: expected a single shortcut row, got %#v", width, rows)
		}
	}
}

// Packing is what keeps the block short: hints share a row until one no longer
// fits, so a wide terminal spends a single row on the whole set.
func TestComposerPreviewShortcutLinesPacksHintsPerRow(t *testing.T) {
	hints := []string{"aaaa", "bbbb", "cccc"}
	if got := composerPreviewShortcutLines(hints, "  ", 100); len(got) != 1 {
		t.Fatalf("expected one packed row at width 100, got %#v", got)
	}
	// Room for "aaaa · bbbb" (12 columns — the middle dot is ambiguous-width and
	// counts as 2) plus the 2-column indent and the reserved trailing column,
	// but not for a third hint.
	got := composerPreviewShortcutLines(hints, "  ", 15)
	if len(got) != 2 || got[0] != "  aaaa bbbb" || got[1] != "  cccc" {
		t.Fatalf("expected the row to break between whole hints, got %#v", got)
	}
	if composerPreviewShortcutLines(nil, "  ", 100) != nil {
		t.Fatal("expected no rows for an empty hint list")
	}
}

const connectTestConfig = "approval_preset: %MODE%\n" +
	"agents:\n  definitions:\n    main:\n      primary: true\n      default_model: llm-connect\n"

// seedConnectModelRow stores the one model /connect works on, under the row id
// the fixture's definition names: the second call replaces that row's model,
// which is what a write path does (plan 315).
func seedConnectModelRow(t *testing.T, home, model string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.OpenStateFromHome(context.Background(), home, "")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	store := &state.LLMModelStore{DB: db}
	row := state.LLMModel{
		ID: "llm-connect", Provider: "openai", Model: model,
		BaseURL: "http://localhost:0/v1", APIPath: "/chat/completions",
		APIKey: "${OPENAI_API_KEY}",
	}
	if _, getErr := store.Get(context.Background(), row.ID); getErr == nil {
		_, err = store.Update(context.Background(), row)
	} else {
		_, err = store.Create(context.Background(), row)
	}
	require.NoError(t, err)
}

// storeStoredSectionForTest writes one stored section the way a surface does:
// the runtime settings live in the database, and the file keeps only its
// startup sections (plans 187, 315).
func storeStoredSectionForTest(t *testing.T, home, section, doc string) {
	t.Helper()
	// The section validator is process-wide: a fixture leaves it bound to its
	// own home, and this write composes against that home's file. Clearing it
	// here keeps the write judged by the store's own rules.
	state.SetSectionValidator(nil)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	require.NoError(t, os.MkdirAll(filepath.Join(home, "state"), 0o755))
	db, err := state.OpenStateFromHome(context.Background(), home, "")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	if err := (&state.ConfigStore{DB: db}).UpdateSection(context.Background(), section, func(json.RawMessage) (json.RawMessage, error) {
		return json.RawMessage(doc), nil
	}); err != nil {
		t.Fatalf("store the %s section: %v", section, err)
	}
}

func writeConnectConfig(t *testing.T, path, mode, model string) {
	t.Helper()
	body := strings.ReplaceAll(connectTestConfig, "%MODE%", mode)
	body = strings.ReplaceAll(body, "%MODEL%", model)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
}

// /connect saves the whole config document. Resolve() caches the file as it was
// when the process started, so writing that copy back would revert everything
// changed since — the preset picked with /permissions, the model picked with
// /model — as a side effect of configuring one provider.
func TestConnectRuntimeContextReadsCurrentFileNotStartupCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfgPath := filepath.Join(home, "forebrain.yaml")
	writeConnectConfig(t, cfgPath, "workspace_write", "gpt-startup")
	storeStoredSectionForTest(t, home, "approval_preset", `"workspace_write"`)
	storeStoredSectionForTest(t, home, "agents", `{"definitions":{"main":{"primary":true,"default_model":"llm-connect"}}}`)
	seedConnectModelRow(t, home, "gpt-startup")

	process.ResetResolve()
	t.Cleanup(process.ResetResolve)
	if _, err := process.Resolve(); err != nil {
		t.Fatalf("resolve: %v", err)
	}

	// Something else in the session changes both stores, as /permissions and
	// /model do.
	writeConnectConfig(t, cfgPath, "full_access", "gpt-chosen-in-session")
	storeStoredSectionForTest(t, home, "approval_preset", `"full_access"`)
	seedConnectModelRow(t, home, "gpt-chosen-in-session")

	rt, err := connectRuntimeContext()
	if err != nil {
		t.Fatalf("connectRuntimeContext: %v", err)
	}
	if got := rt.Config.ApprovalPreset; got != appcfg.ApprovalPresetFullAccess {
		t.Fatalf("approval_preset = %q, want the value on disk; saving this back would revert it", got)
	}
	p := connectCurrentLLM(&rt.Config, "main")
	if p == nil || p.Model != "gpt-chosen-in-session" {
		t.Fatalf("model = %+v, want the value the store holds now", p)
	}
	// The persisted form keeps the reference, so saving cannot bake a resolved
	// secret into the file.
	if p.APIKey != "${OPENAI_API_KEY}" {
		t.Fatalf("api_key = %q, want the unexpanded reference", p.APIKey)
	}
}

// The prompt offers the active primary agent's current values as defaults, not
// main's, so a session running another agent is not shown someone else's setup.
func TestConnectCurrentValuesFollowTheNamedAgent(t *testing.T) {
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-main", BaseURL: "https://main.example/v1", APIPath: "/chat",
	}, appcfg.AgentLLMProviderConfig{
		Provider: "openai", Model: "gpt-review", BaseURL: "https://review.example/v1", APIPath: "/responses",
	}), Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
		"main":   {Primary: true, DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-2"},
	}}}

	if got := connectCurrentBaseURL(&cfg, "review"); got != "https://review.example/v1" {
		t.Fatalf("base url = %q, want review's", got)
	}
	if got := connectCurrentAPIPath(&cfg, "review"); got != "/responses" {
		t.Fatalf("api path = %q, want review's", got)
	}
	// An empty name still means main, which is what onboarding configures.
	if got := connectCurrentBaseURL(&cfg, ""); got != "https://main.example/v1" {
		t.Fatalf("base url = %q, want main's", got)
	}
}

// The turn boundary reports features.copy_on_select even when the adoption
// itself finds nothing new: a /config write moves the renderer flag without an
// adoption, so the boundary must re-emit the adopted value on every pass —
// including the pass whose SyncConfigFromDB short-circuits on the unchanged
// composed snapshot's fingerprint. The session here is composed from the
// database (OpenChatSessionForProject with the /connect fixture), because a
// session opened from a handed-in config never enters the fingerprint path at
// all: both passes below short-circuit and must both still report.
func TestSyncConfigAtBoundaryReportsCopyOnSelectEveryPass(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FOREBRAIN_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")
	cfgPath := filepath.Join(home, "forebrain.yaml")
	writeConnectConfig(t, cfgPath, "workspace_write", "gpt-startup")
	storeStoredSectionForTest(t, home, "agents", `{"definitions":{"main":{"primary":true,"default_model":"llm-connect"}}}`)
	seedConnectModelRow(t, home, "gpt-startup")
	storeStoredSectionForTest(t, home, "features", `{"copy_on_select":false}`)

	process.ResetResolve()
	t.Cleanup(process.ResetResolve)

	ctx := context.Background()
	s, err := OpenChatSessionForProject(ctx, home)
	require.NoError(t, err)
	defer s.Close()

	rec := &notifiedRecorder{}
	s.PrependUINotify(rec.record)

	if err := s.syncConfigAtBoundary(ctx); err != nil {
		t.Fatalf("first boundary sync: %v", err)
	}
	if err := s.syncConfigAtBoundary(ctx); err != nil {
		t.Fatalf("second boundary sync: %v", err)
	}

	count := 0
	for _, msg := range rec.awaitStable(t) {
		if m, ok := msg.(CopyOnSelectMsg); ok {
			count++
			if m.Enabled {
				t.Fatal("the boundary must report the stored copy_on_select=false")
			}
		}
	}
	if count != 2 {
		t.Fatalf("expected two CopyOnSelectMsg reports, got %d", count)
	}
}

func TestTrackerConcurrentAccess(t *testing.T) {
	tracker := NewTracker()

	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			tracker.ObserveTool("Read")
		}()
		go func() {
			defer wg.Done()
			_ = tracker.SnapshotSession()
		}()
	}
	wg.Wait()

	snap := tracker.SnapshotSession()
	if snap.Tools != 50 {
		t.Errorf("expected Tools=50, got %d", snap.Tools)
	}
}

func TestTrackerObserveToolStepDedupesByStepID(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveToolStep("", "call-1", "shell", "")
	tracker.ObserveToolStep("", "call-1", "shell", "")
	tracker.ObserveToolStep("", "call-2", "shell", "")
	tracker.ObserveToolStep("", "", "shell", "")
	tracker.ObserveToolStep("", "", "shell", "")

	snap := tracker.SnapshotSession()
	if snap.Tools != 4 {
		t.Fatalf("expected 4 logical tools, got %d", snap.Tools)
	}
}

func TestTrackerCountsToolStepsDedup(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveToolStep("", "edit-1", "edit_file", "")
	tracker.ObserveToolStep("", "shell-1", "shell", "")

	snap := tracker.SnapshotSession()
	if snap.Tools != 3 {
		t.Fatalf("expected 3 logical tools, got %d", snap.Tools)
	}
}

func TestTrackerObserveRunEndExactTokens(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveRunEnd(1500, 300)
	tracker.ObserveRunEnd(2000, 500)

	snap := tracker.SnapshotSession()
	if snap.InputTokens != 3500 {
		t.Errorf("expected InputTokens=3500, got %d", snap.InputTokens)
	}
	if snap.OutputTokens != 800 {
		t.Errorf("expected OutputTokens=800, got %d", snap.OutputTokens)
	}
}

func TestTrackerObserveUsageDeltaDedupesAgainstRunEnd(t *testing.T) {
	tracker := NewTracker()

	tracker.ObserveUsageDelta("run-1", 1000, 200)
	tracker.ObserveUsageDelta("run-1", 500, 50)
	tracker.ObserveRunEndForRun("run-1", 1500, 250)

	snap := tracker.SnapshotSession()
	if snap.InputTokens != 1500 {
		t.Fatalf("expected InputTokens=1500, got %d", snap.InputTokens)
	}
	if snap.OutputTokens != 250 {
		t.Fatalf("expected OutputTokens=250, got %d", snap.OutputTokens)
	}
}

func TestTrackerObserveAgentDedupes(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("", "", time.Time{})
	tracker.ObserveAgent("   ", "", time.Time{})
	if got := tracker.SnapshotSession().Agents; got != 0 {
		t.Fatalf("empty id should be no-op, got Agents=%d", got)
	}
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveAgent("task-2", "", time.Time{})
	if got := tracker.SnapshotSession().Agents; got != 2 {
		t.Fatalf("expected 2 unique agents, got %d", got)
	}
}

func TestTrackerResetClearsSessionScopedCounters(t *testing.T) {
	tracker := NewTracker()
	tracker.ObserveAgent("task-1", "", time.Time{})
	tracker.ObserveToolStep("", "read-1", "read_file", "")
	tracker.ObserveUsageDelta("run-1", 1500, 200)
	tracker.ObservePlanProgress(2, 5)

	tracker.Reset()

	snap := tracker.SnapshotSession()
	if snap != (Counters{}) {
		t.Fatalf("expected zeroed counters after reset, got %+v", snap)
	}
}

// TestTrackerPerRunCountersIsolateTurns verifies tools/agents/tokens are
// scoped to the active run, not accumulated session-wide, so the "Worked for"
// and "Working for" lines reflect only the current turn.
func TestTrackerPerRunCountersIsolateTurns(t *testing.T) {
	tracker := NewTracker()

	// Turn 1. Streaming deltas (emitted by OnUsage, or back-filled by
	// reportFinalIfNeeded for non-streaming providers) feed the per-run
	// counter; ObserveRunEndForRun no longer overwrites them.
	tracker.StartRun("run-1")
	tracker.ObserveToolStep("", "t1", "read_file", "")
	tracker.ObserveToolStep("", "t2", "read_file", "")
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveUsageDelta("run-1", 1000, 100)
	tracker.ObserveRunEndForRun("run-1", 1000, 100)

	r1 := tracker.SnapshotRun("run-1")
	if r1.Tools != 2 || r1.Agents != 1 || r1.InputTokens != 1000 || r1.OutputTokens != 100 {
		t.Fatalf("run-1 snapshot = %+v, want tools=2 agents=1 in=1000 out=100", r1)
	}

	// Turn 2 — different run.
	tracker.StartRun("run-2")
	tracker.ObserveToolStep("", "t3", "read_file", "")
	tracker.ObserveUsageDelta("run-2", 500, 50)
	tracker.ObserveRunEndForRun("run-2", 500, 50)

	r2 := tracker.SnapshotRun("run-2")
	if r2.Tools != 1 || r2.Agents != 0 || r2.InputTokens != 500 || r2.OutputTokens != 50 {
		t.Fatalf("run-2 snapshot = %+v, want tools=1 agents=0 in=500 out=50", r2)
	}

	// Session totals still aggregate across both turns.
	sess := tracker.SnapshotSession()
	if sess.Tools != 3 || sess.Agents != 1 || sess.InputTokens != 1500 || sess.OutputTokens != 150 {
		t.Fatalf("session snapshot = %+v, want tools=3 agents=1 in=1500 out=150", sess)
	}
}

// TestTrackerRunEndKeepsSessionCumulativeOnOvershoot verifies that when
// streaming usage deltas overshoot the run's authoritative final, the per-run
// counter KEEPS the streamed total (the "Worked for" line reuses the "Working"
// total verbatim) while the session total (composer footer) is NOT pulled down
// to the single-run final: the negative delta is clamped so the cross-turn
// cumulative stays monotonic. Pulling the footer or the per-run counter down to
// match each run's final collapsed it onto the latest turn - the bug where
// "after a turn finishes, Worked for becomes equal to the (lower) final".
func TestTrackerRunEndKeepsSessionCumulativeOnOvershoot(t *testing.T) {
	tracker := NewTracker()

	tracker.StartRun("run-1")
	// Streaming deltas accumulate the inflated live total (29k in / 510 out).
	tracker.ObserveUsageDelta("run-1", 29000, 510)
	// Authoritative final from the run Summary is lower (12k in / 224 out).
	tracker.ObserveRunEndForRun("run-1", 12000, 224)

	run := tracker.SnapshotRun("run-1")
	if run.InputTokens != 29000 || run.OutputTokens != 510 {
		t.Fatalf("run snapshot = %+v, want in=29000 out=510 (streamed total preserved, not overwritten by lower final)", run)
	}
	// The footer keeps the streamed accumulation; it must not collapse to the
	// single-run final.
	sess := tracker.SnapshotSession()
	if sess.InputTokens != 29000 || sess.OutputTokens != 510 {
		t.Fatalf("session = %+v, want in=29000 out=510 (cumulative, not pulled down to final)", sess)
	}
}

// TestTrackerSessionAccumulatesAcrossTurns verifies the composer footer
// (session total) is the sum of each turn's authoritative final across turns
// when streaming deltas match the final - the norm once external LLM calls no
// longer leak into the live stream. The footer must grow turn over turn, not
// reset to the latest run's final.
func TestTrackerSessionAccumulatesAcrossTurns(t *testing.T) {
	tracker := NewTracker()

	tracker.StartRun("run-1")
	tracker.ObserveUsageDelta("run-1", 12000, 224)
	tracker.ObserveRunEndForRun("run-1", 12000, 224)
	if sess := tracker.SnapshotSession(); sess.InputTokens != 12000 || sess.OutputTokens != 224 {
		t.Fatalf("after turn 1 session = %+v, want in=12000 out=224", sess)
	}

	tracker.StartRun("run-2")
	tracker.ObserveUsageDelta("run-2", 8000, 176)
	tracker.ObserveRunEndForRun("run-2", 8000, 176)
	if sess := tracker.SnapshotSession(); sess.InputTokens != 20000 || sess.OutputTokens != 400 {
		t.Fatalf("after turn 2 session = %+v, want in=20000 out=400 (cumulative)", sess)
	}
	if r2 := tracker.SnapshotRun("run-2"); r2.InputTokens != 8000 || r2.OutputTokens != 176 {
		t.Fatalf("run-2 = %+v, want in=8000 out=176", r2)
	}
}

// TestTrackerLiveSessionEqualsActiveRunSingleTurn verifies that mid-turn (before
// the run ends) the session totals equal the active-run totals: every streaming
// usage delta folds into both counters by the same amount. The composer footer
// (session) and the "Working" line (active run) read these two snapshots, so any
// inequality here would surface as a mismatch on the very first turn.
func TestTrackerLiveSessionEqualsActiveRunSingleTurn(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveUsageDelta("run-1", 50000, 1000)
	tracker.ObserveUsageDelta("run-1", 47000, 1400)
	tracker.ObserveUsageDelta("run-1", 34000, 0)

	run := tracker.SnapshotActiveRun()
	sess := tracker.SnapshotSession()
	if run.InputTokens != sess.InputTokens || run.OutputTokens != sess.OutputTokens {
		t.Fatalf("live active-run %+v must equal session %+v", run, sess)
	}
	if sess.InputTokens != 131000 || sess.OutputTokens != 2400 {
		t.Fatalf("session = %+v, want in=131000 out=2400", sess)
	}
}

// TestTrackerEndRunFreesScratchMapsKeepsCounts verifies EndRun drops the per-run
// dedup scratch maps (bounding memory) while preserving the run's counts for the
// "Worked for" snapshot read after the run ends.
func TestTrackerEndRunFreesScratchMapsKeepsCounts(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveToolStep("", "t1", "read_file", "")
	tracker.ObserveAgent("agent-1", "", time.Time{})
	tracker.ObserveUsageDelta("run-1", 1000, 100)
	tracker.ObserveRunEndForRun("run-1", 1000, 100)

	tracker.EndRun("run-1")

	tracker.mu.RLock()
	_, hasAgents := tracker.runAgentIDs["run-1"]
	tracker.mu.RUnlock()
	if hasAgents {
		t.Fatalf("EndRun should free scratch maps, got runAgentIDs=%v", hasAgents)
	}

	// Counts survive for the post-run "Worked for" snapshot.
	r := tracker.SnapshotRun("run-1")
	if r.Tools != 1 || r.Agents != 1 || r.InputTokens != 1000 {
		t.Fatalf("post-EndRun snapshot = %+v, want tools=1 agents=1 in=1000", r)
	}
}

// TestTrackerSubagentUsageCombinesIntoRunAndSession verifies subagent token
// usage is added on top of the parent run's own tokens in the per-run
// (Working/Worked line) and session (footer) snapshots, and — crucially —
// survives ObserveRunEndForRun, which reconciles the parent's runUsage entry
// down to its authoritative Summary.Usage that does NOT account for subagent
// LLM calls.
func TestTrackerSubagentUsageCombinesIntoRunAndSession(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")

	// Parent streams its own usage; a subagent reports usage attributed to the
	// same parent run.
	tracker.ObserveUsageDelta("run-1", 1000, 200)
	tracker.ObserveSubagentUsage("run-1", "", 600, 150)

	live := tracker.SnapshotActiveRun()
	if live.InputTokens != 1600 || live.OutputTokens != 350 {
		t.Fatalf("live active-run = %+v, want in=1600 out=350 (parent+subagent)", live)
	}
	sess := tracker.SnapshotSession()
	if sess.InputTokens != 1600 || sess.OutputTokens != 350 {
		t.Fatalf("session = %+v, want in=1600 out=350 (parent+subagent)", sess)
	}

	// Parent run ends: authoritative final reconciles the PARENT's tokens only.
	// Subagent tokens must remain on top, not be wiped by reconciliation.
	tracker.ObserveRunEndForRun("run-1", 1000, 200)

	run := tracker.SnapshotRun("run-1")
	if run.InputTokens != 1600 || run.OutputTokens != 350 {
		t.Fatalf("post-RunEnd run = %+v, want in=1600 out=350 (subagent survives reconcile)", run)
	}
	sess = tracker.SnapshotSession()
	if sess.InputTokens != 1600 || sess.OutputTokens != 350 {
		t.Fatalf("post-RunEnd session = %+v, want in=1600 out=350", sess)
	}
}

// TestTrackerSubagentUsageResetCleared verifies Reset zeroes the subagent
// accumulators along with the primary counters.
func TestTrackerSubagentUsageResetCleared(t *testing.T) {
	tracker := NewTracker()
	tracker.StartRun("run-1")
	tracker.ObserveSubagentUsage("run-1", "", 500, 100)
	tracker.Reset()
	if snap := tracker.SnapshotSession(); snap != (Counters{}) {
		t.Fatalf("expected zeroed counters after reset, got %+v", snap)
	}
}

// A steer delivered to the model at a tool boundary must be rendered as a user
// transcript message ("you") so it does not silently vanish from the pending
// preview.
func TestRenderDeliveredSteerMessagesSkipsBlank(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{}, {Text: "   "}})
	if got := deliveredSteerTranscript(t, renderer); len(got) != 0 {
		t.Fatalf("expected no frame for blank delivered steers, got %#v", got)
	}
}

// An image-only steer has no text at all: it must still land in the transcript
// as its composer placeholder, otherwise the user sees the message leave the
// queue with nothing taking its place and assumes it was dropped.
func TestRenderDeliveredSteerMessagesRendersImageOnlySubmission(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{
		Parts:       []llm.ContentPart{{Type: llm.ContentTypeImageURL}},
		DisplayText: "[Image #1]",
		Attachments: []InputAttachment{{Path: "/tmp/shot.png"}},
	}})
	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 || !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image placeholder in transcript, got %#v", got)
	}
}

// Text and attachments together: the transcript shows the composer's display
// form (placeholders intact), not the model-facing text that has the image
// placeholder stripped and the large paste expanded.
func TestRenderDeliveredSteerMessagesRendersDisplayTextNotModelText(t *testing.T) {
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredSteerMessages(renderer, []ComposerSubmission{{
		Text:        "look at this " + strings.Repeat("x", 40),
		DisplayText: "[Image #1] look at this [Pasted Content 40 chars]",
		Attachments: []InputAttachment{{Path: "/tmp/shot.png"}},
	}})
	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 {
		t.Fatalf("expected one transcript card, got %#v", got)
	}
	if !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image placeholder in transcript, got %q", got[0])
	}
	if !strings.Contains(got[0], "[Pasted Content 40 chars]") {
		t.Fatalf("expected paste placeholder in transcript, got %q", got[0])
	}
	if strings.Contains(got[0], strings.Repeat("x", 40)) {
		t.Fatalf("expected expanded paste to stay out of the transcript, got %q", got[0])
	}
}

// A peer message delivered into a running turn carries no composer submission —
// nobody typed it — so draining the delivered list must skip it rather than
// assert a Payload that is not there, and the reader must still see the letter:
// the same `↘ Received a message from <sender>` card a resume draws, never a
// "you" row. Plan 201 hit the assert on a real machine and the TUI died.
func TestDeliveredPeerInputDrawsItsCardWithoutPanicking(t *testing.T) {
	session := &fakeSession{}
	st := &streamState{sessionID: "s1", session: session}
	queue := session.SurfaceInputQueue("s1")
	// Built by the protocol, not hand-typed: the receiver parses an envelope
	// and re-renders it, so a hand-written one that does not round-trip reads
	// as plain text and the card has no sender to name.
	envelope := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go"})
	// The queue keeps a peer letter's text as written (plan 397), so what
	// process.peerInput delivers arrives whole.
	queue.Steer(run.Input{
		Parts:  []llm.ContentPart{llm.Text(envelope)},
		Origin: state.MessageOriginPeer,
	})
	queue.Steer(run.Input{
		Parts:  []llm.ContentPart{llm.Text("<system-reminder>\nPeer message delivery update:\n- to builder: delivered.\n</system-reminder>")},
		Origin: state.MessageOriginPeerStatus,
	})
	// The run hands both to the model at a tool boundary.
	if drained := queue.Runtime().DrainSteers(); len(drained) != 2 {
		t.Fatalf("expected the two steers delivered, got %#v", drained)
	}

	// One drain hands back both halves: neither entry is a composer
	// submission, and the drain must not panic on either.
	deliveries, peer := st.takeDeliveredSteersForDisplay()
	if len(peer) != 2 {
		t.Fatalf("expected both peer deliveries back, got %#v", peer)
	}
	if len(deliveries) != 0 {
		t.Fatalf("peer deliveries are not composer submissions, got %#v", deliveries)
	}
	// The text the queue kept is the letter as written: newlines and all.
	if peer[0].Text != strings.TrimSpace(envelope) {
		t.Fatalf("the peer letter's text = %q, want the envelope as written", peer[0].Text)
	}
	if !strings.Contains(peer[1].Text, "\n") {
		t.Fatalf("the delivery note lost its newlines: %q", peer[1].Text)
	}
	if peer[0].Origin != state.MessageOriginPeer || peer[1].Origin != state.MessageOriginPeerStatus {
		t.Fatalf("peer deliveries lost their origin: %#v", peer)
	}

	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderDeliveredInputCards(renderer, peer)
	if got := deliveredSteerTranscript(t, renderer); len(got) != 0 {
		t.Fatalf("a peer delivery must not render as a user message, got %#v", got)
	}
	var titles []string
	for _, block := range renderer.vm.blocks {
		titles = append(titles, block.frame.Title)
	}
	if !slices.Contains(titles, "Received a message from builder") {
		t.Fatalf("peer message must render as its sender's letter card, got %#v", titles)
	}
	if !slices.Contains(titles, "Delivery") {
		t.Fatalf("delivery note must render as its Delivery card, got %#v", titles)
	}
}

// A delivery note is not a letter from anyone: it is this process saying what
// became of the messages the conversation sent. Both reach the same dispatch, so
// the row the turn leaves behind carries the prompt's own origin — a note
// stored as a letter replays as one, and a resume then drew the
// system-reminder wrapper at the reader (plan 420, owner's report).
func TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin(t *testing.T) {
	ctx := context.Background()
	s := newCharacterizationSession(t, scriptedLLM{text: "noted"})
	const sessionID = "peer-origin"
	require.NoError(t, s.Env.Deps.SessionStore.Ensure(ctx, sessionID, sessionID))

	lastOrigin := func(t *testing.T) string {
		t.Helper()
		var partsJSON string
		if err := s.sessStore().DB().QueryRow(
			dbx.Rebind(dbx.DialectOf(s.sessStore().DB()),
				`SELECT parts FROM fb_messages WHERE session_id=? AND role='user' ORDER BY id DESC LIMIT 1`),
			sessionID).Scan(&partsJSON); err != nil {
			t.Fatalf("last user row: %v", err)
		}
		return state.MessageOrigin(partsJSON)
	}

	note := "<system-reminder>\nPeer message delivery update:\n- to builder: held by the receiving session; it has not seen your message yet.\n</system-reminder>"
	require.NoError(t, s.DispatchPeerTurn(ctx, sessionID, note, state.MessageOriginPeerStatus))
	if got := lastOrigin(t); got != state.MessageOriginPeerStatus {
		t.Fatalf("a delivery note was stored with origin %q, want %q: a resume would draw it as a letter", got, state.MessageOriginPeerStatus)
	}

	letter := peer.Build(peer.Envelope{From: "uds:/tmp/a.sock", FromName: "builder", Body: "please review a.go"})
	require.NoError(t, s.DispatchPeerTurn(ctx, sessionID, letter, state.MessageOriginPeer))
	if got := lastOrigin(t); got != state.MessageOriginPeer {
		t.Fatalf("a peer letter was stored with origin %q, want %q", got, state.MessageOriginPeer)
	}
}

// The queue's delivered list is what carries the display form, so taking it
// must hand the delivered submissions back rather than dropping them on the
// floor.
func TestReconcilePendingSteersCountReturnsDeliveredPrefix(t *testing.T) {
	session := &fakeSession{}
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A"})
	session.enqueueSteer("s1", ComposerSubmission{Text: "B", Parts: []llm.ContentPart{llm.Text("B")}, DisplayText: "B"})
	// The run hands the queued steers to the model at a tool boundary; the one
	// typed after that boundary is still queued behind them.
	if drained := session.SurfaceInputQueue("s1").Runtime().DrainSteers(); len(drained) != 2 {
		t.Fatalf("expected the queued steers delivered, got %#v", drained)
	}
	session.enqueueSteer("s1", ComposerSubmission{Text: "C", Parts: []llm.ContentPart{llm.Text("C")}, DisplayText: "C"})

	delivered := state.takeDeliveredSteers()

	if len(delivered) != 2 || delivered[0].DisplayText != "A" || delivered[1].DisplayText != "B" {
		t.Fatalf("expected delivered prefix [A B], got %#v", delivered)
	}
	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 || preview.Steers[0] != "C" {
		t.Fatalf("expected undelivered suffix [C], got %#v", preview.Steers)
	}
	// Popping is destructive so the other observer path cannot render a
	// second copy of the same steers.
	if again := state.takeDeliveredSteers(); len(again) != 0 {
		t.Fatalf("expected no re-delivery on a second drain, got %#v", again)
	}
}

func TestDiffGutterWidthFor(t *testing.T) {
	hunks := []event.Hunk{{Lines: []event.DiffLine{
		{Kind: event.LineContext, OldNo: 9, NewNo: 9},
		{Kind: event.LineAdd, NewNo: 1234},
	}}}
	if got := diffGutterWidthFor(hunks); got != 4 {
		t.Fatalf("gutter width for max=1234 = %d, want 4", got)
	}
	if got := diffGutterWidthFor(nil); got != 3 {
		t.Fatalf("min gutter width = %d, want 3", got)
	}
}

func TestRenderDiffLine_AddBandPadding(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")
	p := diffPaletteFor(DiffThemeDark)
	lexer, style := resolveDiffHighlight("x.go", p)
	rows := renderDiffLine(
		event.DiffLine{Kind: event.LineAdd, NewNo: 5, Text: "ok := true"},
		p, 3, 40, lexer, style,
	)
	if len(rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(rows))
	}
	row := rows[0]
	// One band encoding, never both: on a 24-bit terminal the row opens with
	// the 24-bit band alone.
	wantPrefix := "\x1b[48;2;18;77;31m"
	if !strings.HasPrefix(row, wantPrefix) {
		t.Fatalf("row should open with the add band SGR: %q", row)
	}
	if strings.Contains(row, "\x1b[48;5;") {
		t.Fatalf("24-bit terminal row also carried a 256-colour band: %q", row)
	}
	if !strings.HasSuffix(row, "\x1b[0m") {
		t.Fatalf("row should end with a reset: %q", row)
	}
	// Visible width is padded to bandW (40).
	if w := visualWidth(row); w != 40 {
		t.Fatalf("padded visible width = %d, want 40", w)
	}
}

func TestRenderDiffLine_NoColorPlain(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	p := diffPaletteFor(DiffThemeDark)
	lexer, style := resolveDiffHighlight("x.go", p)
	rows := renderDiffLine(
		event.DiffLine{Kind: event.LineDel, OldNo: 7, Text: "drop()"},
		p, 3, 40, lexer, style,
	)
	if len(rows) != 1 || strings.Contains(rows[0], "\x1b[") {
		t.Fatalf("NO_COLOR row must be plain: %q", rows[0])
	}
	if rows[0] != "  7 - drop()" {
		t.Fatalf("unexpected plain row: %q", rows[0])
	}
}

func visualWidth(s string) int {
	return len([]rune(stripANSI(s)))
}

func minimalDoc() event.DiffDoc {
	return event.Parse(`diff --git a/foo.go b/foo.go
index abc..def 100644
--- a/foo.go
+++ b/foo.go
@@ -1,3 +1,4 @@
 package main
-// old
+// new
+// added
 func main() {}`)
}

func TestRenderDiff_FileHeaderPresent(t *testing.T) {
	doc := minimalDoc()
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight, DiffThemeUnknown} {
		out := RenderDiff(doc, theme)
		if !strings.Contains(out, "foo.go") {
			t.Errorf("theme %v: file name not in output:\n%s", theme, out)
		}
		if !strings.Contains(out, "+2") && !strings.Contains(out, "−1") {
			t.Errorf("theme %v: stats not in output:\n%s", theme, out)
		}
	}
}

func TestRenderDiff_AddDelPresent(t *testing.T) {
	doc := minimalDoc()
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight, DiffThemeUnknown} {
		out := RenderDiff(doc, theme)
		if !strings.Contains(out, "// new") || !strings.Contains(out, "// old") {
			t.Errorf("theme %v: add/del text not in output:\n%s", theme, out)
		}
		if !strings.Contains(out, "+") || !strings.Contains(out, "-") {
			t.Errorf("theme %v: markers not in output:\n%s", theme, out)
		}
	}
}

// /diff is what the user asked to see: a long file is shown line by line,
// never summarised in place of its lines.
func TestRenderDiff_ShowsEveryLineOfALongFile(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("diff --git a/big.go b/big.go\nindex a..b 100644\n--- a/big.go\n+++ b/big.go\n@@ -1,1 +1,60 @@\n")
	for i := 0; i < 55; i++ {
		fmt.Fprintf(&sb, "+added line %d\n", i)
	}
	out := stripAllANSI(RenderDiff(event.Parse(sb.String()), DiffThemeDark))
	for _, want := range []string{"added line 0", "added line 54"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "collapsed") {
		t.Fatalf("a long file was collapsed:\n%s", out)
	}
}

// yamlDiffFixture mirrors the shape that showed the problem: a config file
// whose changed hunk is mostly comments, the token type every chroma style
// mutes hardest.
const yamlDiffFixture = `diff --git a/forebrain.yaml b/forebrain.yaml
index 1111111..2222222 100644
--- a/forebrain.yaml
+++ b/forebrain.yaml
@@ -1209,7 +1209,7 @@ memories:
 # Run the background pipeline that extracts and consolidates memories
 # from completed turns.
 generate_memories: true
-# Register the namespaced memory tools (memories/list, memories/read).
+# Register the dedicated memory tools (memories_list, memories_read).
 dedicated_tools: true
`

var diffTrueColorFG = regexp.MustCompile(`\x1b\[38;2;(\d+);(\d+);(\d+)m`)

func diffForegroundLuminances(t *testing.T, rendered string) []float64 {
	t.Helper()
	matches := diffTrueColorFG.FindAllStringSubmatch(rendered, -1)
	if len(matches) == 0 {
		t.Fatalf("no syntax colours emitted:\n%q", rendered)
	}
	lums := make([]float64, 0, len(matches))
	for _, m := range matches {
		var rgb [3]uint8
		for i := 0; i < 3; i++ {
			v, err := strconv.Atoi(m[i+1])
			if err != nil || v < 0 || v > 255 {
				t.Fatalf("bad colour component %q in %q", m[i+1], m[0])
			}
			rgb[i] = uint8(v)
		}
		lums = append(lums, relativeLuminance(rgb[0], rgb[1], rgb[2]))
	}
	return lums
}

// TestRenderDiffSyntaxColorsMatchProseBrightness pins the rule that the diff
// body reads at the brightness of the assistant text around it: chroma's muted
// comment/punctuation greys are lifted to the palette's target, and no part of
// the block uses ANSI dim.
func TestRenderDiffSyntaxColorsMatchProseBrightness(t *testing.T) {
	const tolerance = 0.02
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")

	dark := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark)
	if strings.Contains(dark, "\x1b[2m") {
		t.Fatalf("diff used ANSI dim:\n%q", dark)
	}
	for _, lum := range diffForegroundLuminances(t, dark) {
		if lum < syntaxLuminanceDark-tolerance {
			t.Fatalf("dark diff colour at luminance %.3f is dimmer than the %.2f target", lum, syntaxLuminanceDark)
		}
	}

	light := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeLight)
	for _, lum := range diffForegroundLuminances(t, light) {
		if lum > syntaxLuminanceLight+tolerance {
			t.Fatalf("light diff colour at luminance %.3f is lighter than the %.2f target", lum, syntaxLuminanceLight)
		}
	}
}

// TestNormalizeFGKeepsHueAndLeavesAccentsAlone checks the two halves of the
// normalisation: a muted colour is lifted to the target while keeping the hue
// the style chose, and a colour already at or past the target is returned
// byte-for-byte.
func TestNormalizeFGKeepsHueAndLeavesAccentsAlone(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := diffPaletteFor(DiffThemeDark)

	// github-dark's comment grey, the colour that made the report's diff dim.
	r, g, b := p.fg.normalize(0x8b, 0x94, 0x9e)
	if got := relativeLuminance(r, g, b); got < syntaxLuminanceDark-0.02 {
		t.Fatalf("comment grey stayed at luminance %.3f, want >= %.2f", got, syntaxLuminanceDark)
	}
	if !(r < g && g < b) {
		t.Fatalf("normalisation lost the colour's hue order: #%02x%02x%02x", r, g, b)
	}

	// A colour already brighter than the target must be untouched.
	const wr, wg, wb = 0xe6, 0xed, 0xf3
	if r, g, b := p.fg.normalize(wr, wg, wb); r != wr || g != wg || b != wb {
		t.Fatalf("bright colour was altered: #%02x%02x%02x", r, g, b)
	}

	// The same rule inverts on a light background: bright colours are deepened.
	light := diffPaletteFor(DiffThemeLight)
	if r, g, b := light.fg.normalize(0xff, 0xd0, 0xd0); relativeLuminance(r, g, b) > syntaxLuminanceLight+0.02 {
		t.Fatalf("light theme kept a washed-out colour: #%02x%02x%02x", r, g, b)
	}
}

var ansi256FG = regexp.MustCompile(`\x1b\[38;5;(\d+)m`)

// syntaxRGBs returns the distinct 24-bit foreground colours a rendered string
// emits, in emission order.
func syntaxRGBs(t *testing.T, rendered string) [][3]uint8 {
	t.Helper()
	var out [][3]uint8
	for _, m := range diffTrueColorFG.FindAllStringSubmatch(rendered, -1) {
		var rgb [3]uint8
		for i := 0; i < 3; i++ {
			v, err := strconv.Atoi(m[i+1])
			if err != nil || v < 0 || v > 255 {
				t.Fatalf("bad colour component %q in %q", m[i+1], m[0])
			}
			rgb[i] = uint8(v)
		}
		dup := false
		for _, seen := range out {
			if seen == rgb {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, rgb)
		}
	}
	return out
}

// closestSyntaxColours returns the two colours of a palette that look most
// alike, as a plain RGB distance (0 = identical, 441 = opposite corners).
func closestSyntaxColours(colours [][3]uint8) (int, [3]uint8, [3]uint8) {
	best := -1
	var a, b [3]uint8
	for i := range colours {
		for j := i + 1; j < len(colours); j++ {
			d := 0
			for k := 0; k < 3; k++ {
				delta := int(colours[i][k]) - int(colours[j][k])
				d += delta * delta
			}
			if best < 0 || d < best {
				best, a, b = d, colours[i], colours[j]
			}
		}
	}
	return int(math.Sqrt(float64(best))), a, b
}

// TestPlainCodeHighlightKeepsTokenClassesApart is the regression guard for the
// read_file card whose code read as one pale tone: the diff's brightness lift was
// applied to code painted straight onto the terminal background, which pulled
// every token to a single luminance — the comment and the whitespace around it
// came out one RGB step apart — and left plain text brighter than every
// highlighted token. Code on a plain background keeps its theme's own
// emphasis; it is only held above the legibility floor.
func TestPlainCodeHighlightKeepsTokenClassesApart(t *testing.T) {
	const minDistance = 60
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")

	const goBody = "1|// parked reports whether the call is awaiting approval\n" +
		"2|func parked(f Frame) bool {\n" +
		"3|\treturn f.Status == \"awaiting approval\" && f.Lines > 0\n" +
		"4|}"

	// The surfaces the user reads: a read_file card and a fenced block in a
	// message. Both are painted on the terminal's own background.
	surfaces := map[string]string{
		"read_file":  formatHighlightedToolOutput(goBody, "render.go", DiffThemeDark, termWidthOrDefault()),
		"code block": renderMarkdownCodeBlock("go", "// comment\nfunc main() {\n\treturn \"awaiting approval\"\n}", 60, DiffThemeDark),
	}
	for name, rendered := range surfaces {
		colours := syntaxRGBs(t, rendered)
		if len(colours) < 4 {
			t.Fatalf("%s emitted %d distinct syntax colours, want the theme's classes:\n%q", name, len(colours), rendered)
		}
		dist, a, b := closestSyntaxColours(colours)
		if dist < minDistance {
			t.Fatalf("%s: #%02x%02x%02x and #%02x%02x%02x are only %d apart, want >= %d",
				name, a[0], a[1], a[2], b[0], b[1], b[2], dist, minDistance)
		}
		for _, c := range colours {
			if lum := relativeLuminance(c[0], c[1], c[2]); lum < plainLuminanceDark-0.02 {
				t.Fatalf("%s emitted #%02x%02x%02x at luminance %.3f, below the %.2f legibility floor",
					name, c[0], c[1], c[2], lum, plainLuminanceDark)
			}
		}
	}

	// Every code surface carries the same mainstream theme.
	if got := resolveCodeStyle(DiffThemeDark); got == nil || got.Name != codeStyleDark {
		t.Fatalf("dark plain code style = %v, want %q", got, codeStyleDark)
	}
	if got := resolveCodeStyle(DiffThemeLight); got == nil || got.Name != codeStyleLight {
		t.Fatalf("light plain code style = %v, want %q", got, codeStyleLight)
	}

	// Code over a diff's add/del band keeps the band policy: the band raises the
	// background under the text, so every token is still held at the target.
	dark := RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark)
	for _, lum := range diffForegroundLuminances(t, dark) {
		if lum < syntaxLuminanceDark-0.02 {
			t.Fatalf("dark diff colour at luminance %.3f is dimmer than the %.2f target", lum, syntaxLuminanceDark)
		}
	}
}

// TestSyntaxColorsNeverEmitTrueColorToA256Terminal is the regression guard for
// the bug this pattern caused: a terminal without 24-bit support (Apple
// Terminal, say) does not ignore "\x1b[38;2;r;g;bm" — it reads the parameters
// one at a time and the "2" lands as SGR 2, faint. Emitting the 24-bit form as
// a "fallback" therefore rendered every syntax-coloured span at half
// brightness, on exactly the terminals that could least afford it.
func TestSyntaxColorsNeverEmitTrueColorToA256Terminal(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "")
	t.Setenv("TERM", "xterm-256color")

	surfaces := map[string]string{
		"diff":       RenderDiff(event.Parse(yamlDiffFixture), DiffThemeDark),
		"code block": renderMarkdownCodeBlock("go", "// comment\nfunc main() {}", 60, DiffThemeDark),
		"read_file":  formatHighlightedToolOutput("1|// comment\n2|func main() {}", "main.go", DiffThemeDark, termWidthOrDefault()),
	}
	for name, rendered := range surfaces {
		if strings.Contains(rendered, "\x1b[38;2;") || strings.Contains(rendered, "\x1b[48;2;") {
			t.Fatalf("%s sent 24-bit colour to a 256-colour terminal, which renders it faint:\n%q", name, rendered)
		}
		if strings.Contains(rendered, "\x1b[2m") {
			t.Fatalf("%s used ANSI dim:\n%q", name, rendered)
		}
	}

	// The brightness floor has to survive quantisation: the palette's steps are
	// coarse, and plain nearest-colour matching rounds back down a step.
	matches := ansi256FG.FindAllStringSubmatch(surfaces["diff"], -1)
	if len(matches) == 0 {
		t.Fatalf("no 256-colour syntax codes emitted:\n%q", surfaces["diff"])
	}
	checked := 0
	for _, m := range matches {
		idx, err := strconv.Atoi(m[1])
		if err != nil || idx < 16 || idx > 255 {
			t.Fatalf("bad palette index %q", m[1])
		}
		entry := xterm256Palette()[idx-16]
		if entry.lum < syntaxLuminanceDark-0.02 {
			// The gutter and +/- markers are chrome with their own colours;
			// only syntax colours carry the floor.
			if idx == 78 || idx == 217 || idx == 252 {
				continue
			}
			t.Fatalf("256-colour index %d sits at luminance %.3f, below the %.2f floor", idx, entry.lum, syntaxLuminanceDark)
		}
		checked++
	}
	if checked == 0 {
		t.Fatalf("no syntax colours were checked:\n%q", surfaces["diff"])
	}
}

// TestTerminalTrueColorReadsTheEnvironment covers the detection itself: only an
// explicit 24-bit claim counts, because guessing wrong in that direction is the
// failure that dims the whole diff.
func TestTerminalTrueColorReadsTheEnvironment(t *testing.T) {
	for _, tc := range []struct {
		colorterm, term string
		want            bool
	}{
		{"truecolor", "xterm-256color", true},
		{"24bit", "xterm-256color", true},
		{"", "xterm-direct", true},
		{"", "xterm-256color", false},
		{"", "", false},
		{"256", "screen-256color", false},
	} {
		t.Setenv("COLORTERM", tc.colorterm)
		t.Setenv("TERM", tc.term)
		if got := terminalTrueColor(); got != tc.want {
			t.Fatalf("COLORTERM=%q TERM=%q: terminalTrueColor() = %v, want %v", tc.colorterm, tc.term, got, tc.want)
		}
	}
}

func TestRenderDiff_BinaryFile(t *testing.T) {
	doc := event.Parse(`diff --git a/img.png b/img.png
index abc..def 100644
Binary files a/img.png and b/img.png differ`)
	out := RenderDiff(doc, DiffThemeDark)
	if !strings.Contains(out, "img.png") {
		t.Fatalf("binary: file name missing:\n%s", out)
	}
	if !strings.Contains(out, "[binary]") {
		t.Fatalf("binary: status tag missing:\n%s", out)
	}
}

func TestSoftWrap(t *testing.T) {
	short := "hello world"
	if got := softWrap(short, 80); len(got) != 1 || got[0] != short {
		t.Fatalf("short string should not wrap: %v", got)
	}

	long := strings.Repeat("a", 100)
	chunks := softWrap(long, 20)
	for _, c := range chunks {
		if len([]rune(c)) > 20 {
			t.Fatalf("chunk too long: %q", c)
		}
	}
	if strings.Join(chunks, "") != long {
		t.Fatalf("chunks don't reassemble: got %v", chunks)
	}

	withSpaces := "one two three four five six"
	chunks2 := softWrap(withSpaces, 10)
	for _, c := range chunks2 {
		if len([]rune(c)) > 10 {
			t.Fatalf("chunk too long after space wrap: %q", c)
		}
	}
}

func TestSoftWrapUsesDisplayWidth(t *testing.T) {
	input := strings.Repeat("界", 8)
	chunks := softWrap(input, 10)

	if len(chunks) != 2 {
		t.Fatalf("softWrap wide runes produced %d chunks, want 2: %#v", len(chunks), chunks)
	}
	for _, c := range chunks {
		if width := lipgloss.Width(c); width > 10 {
			t.Fatalf("chunk display width = %d, want <= 10 for %q", width, c)
		}
	}
	if strings.Join(chunks, "") != input {
		t.Fatalf("chunks don't reassemble: got %#v", chunks)
	}
}

func TestSoftWrapLongWordBreaksAtCharacterLevel(t *testing.T) {
	longWord := strings.Repeat("a", 100)
	text := "short " + longWord
	maxWidth := 20

	chunks := softWrap(text, maxWidth)
	if len(chunks) <= 1 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	firstChunk := chunks[0]
	firstWidth := displayLineWidth(firstChunk)
	if firstWidth != maxWidth {
		t.Fatalf("first chunk width %d, want %d: %q", firstWidth, maxWidth, firstChunk)
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > maxWidth {
			t.Fatalf("chunk %d width %d exceeds maxWidth %d: %q", i, width, maxWidth, chunk)
		}
	}
	if got := strings.Join(chunks, ""); got != text {
		t.Fatalf("chunks don't reconstruct the original text:\n  got:  %q\n  want: %q", got, text)
	}
}

// A path wider than the whole line has to be broken somewhere, so it starts
// where it stands and fills the columns it is given.
func TestSoftWrapPathWiderThanTheLineFillsTheColumns(t *testing.T) {
	longPath := "/Users/doudou/.forebrain/workspace/plans/forebrain/simplify-openclaw-event-forwarding.md"
	text := "○ Created " + longPath + " (+96 −0)"
	maxWidth := 40

	chunks := softWrap(text, maxWidth)
	if len(chunks) <= 1 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for i, chunk := range chunks {
		w := displayLineWidth(chunk)
		if w > maxWidth {
			t.Fatalf("chunk %d width %d exceeds maxWidth %d: %q", i, w, maxWidth, chunk)
		}
	}
	if width := displayLineWidth(chunks[0]); width != maxWidth {
		t.Fatalf("first chunk width %d, want %d: %q", width, maxWidth, chunks[0])
	}
}

// A Latin word beside Chinese text is still a word: it moves to the next line
// whole rather than leaving its first letters behind, while each Chinese
// character is a word of its own that a line may end after.
func TestSoftWrapMixedEnglishAndChineseAtWordBoundaries(t *testing.T) {
	input := "abc中文def中文ghi"
	chunks := softWrap(input, 8)

	want := []string{"abc中文", "def中文", "ghi"}
	if strings.Join(chunks, "|") != strings.Join(want, "|") {
		t.Fatalf("unexpected mixed CJK chunks:\n  got:  %#v\n  want: %#v", chunks, want)
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > 8 {
			t.Fatalf("chunk %d width %d exceeds maxWidth 8: %q", i, width, chunk)
		}
	}
	if got := strings.Join(chunks, ""); got != input {
		t.Fatalf("chunks don't reconstruct input: got %q want %q", got, input)
	}
}

func TestSoftWrapApprovalCommandUsesAvailableColumns(t *testing.T) {
	line := "✔ You approved forebrain to run go test ./internal/agent -run 'TestOpenAICompatLLMPreservesRawProviderErrorBody|TestOpenAIResponsesLLMPreservesRawProviderErrorBody|TestOpenAIResponsesLLMIncludesConfiguredParamsInRequestBody|TestOpenAICompatLLMParsesReasoningAliasToolCallUnary' every time this session"
	chunks := softWrap(line, 74)

	if len(chunks) < 2 {
		t.Fatalf("expected approval command to wrap, got %#v", chunks)
	}
	if !strings.Contains(chunks[0], "TestOpenAI") {
		t.Fatalf("first chunk should use columns after -run for command regex, got %q", chunks[0])
	}
	for i, chunk := range chunks {
		if width := displayLineWidth(chunk); width > 74 {
			t.Fatalf("chunk %d width %d exceeds maxWidth 74: %q", i, width, chunk)
		}
	}
}

func TestDiffPaletteFor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	// A diff paints code with the same theme as every other code surface, so
	// the same file reads the same in a read_file card, an edit_file card and
	// the approval overlay.
	dark := diffPaletteFor(DiffThemeDark)
	if dark.noColor || dark.chromaStyle != codeStyleDark {
		t.Fatalf("dark palette wrong: %+v", dark)
	}
	light := diffPaletteFor(DiffThemeLight)
	if light.noColor || light.chromaStyle != codeStyleLight {
		t.Fatalf("light palette wrong: %+v", light)
	}
	// unknown falls back to the dark band/style
	unknown := diffPaletteFor(DiffThemeUnknown)
	if unknown.noColor || unknown.chromaStyle != codeStyleDark {
		t.Fatalf("unknown palette should match dark: %+v", unknown)
	}

	// End to end: the style a diff row is tokenised with is the very style the
	// read_file card next to it uses.
	for _, theme := range []DiffTheme{DiffThemeDark, DiffThemeLight} {
		_, diffStyle := resolveDiffHighlight("x.go", diffPaletteFor(theme))
		plainStyle := resolveCodeStyle(theme)
		if diffStyle == nil || plainStyle == nil || diffStyle.Name != plainStyle.Name {
			t.Fatalf("theme %v: diff style %v != plain code style %v", theme, diffStyle, plainStyle)
		}
	}

	t.Setenv("NO_COLOR", "1")
	if got := diffPaletteFor(DiffThemeDark); !got.noColor {
		t.Fatalf("NO_COLOR should force noColor palette: %+v", got)
	}
}
