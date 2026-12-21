package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/cardview"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/safety"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

// testStepCards is the facts-first card renderer a test session wires in.
var testStepCards = cardview.StepCards{}

// cardBodyForTest renders a step's card body from its facts through the
// injected facts-first renderer.
func cardBodyForTest(evt tool.StepEvent, _ ...int) (string, bool) {
	return cardview.StepBody(tool.CardFactsJSON(evt), evt, tool.DefaultMaxFormattedBody), false
}

// renderedNotificationForTest is the facts-first notification producer the
// composition edge injects in production.
func renderedNotificationForTest(sessionID, runID, channel string, evt tool.StepEvent) (tool.RenderedNotification, bool) {
	return cardview.StepCards{}.ToolStepNotification(sessionID, runID, channel, evt)
}

// displayFactsOf parses the card facts a persisted display state carries.
func displayFactsOf(display *llm.ToolDisplayState) tool.CardFacts {
	if display == nil {
		return tool.CardFacts{}
	}
	facts, _ := tool.ParseCardFacts([]byte(display.FactsJSON))
	return facts
}

// testStoppedCallBody is the sentence every stopped call's card carries.
const testStoppedCallBody = "You stopped this call before it finished."

// testReasonFacts is a facts document with the given not-run verdict, for a
// row no surface draws.
func testReasonFacts(toolName, status, reason string) string {
	return string(tool.NotRunCardFactsJSON(toolName, status, reason))
}

// jsonRaw is a small convenience for tests building facts documents.
func jsonRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// The hidden-row drop keys the legacy display body once carried; tests use the
// same sentences on rows whose facts name the matching reason.
const (
	testPlanReviewDeliveredKey  = "Plan review delivered — the planner is revising the plan."
	testSteerPreemptedKey       = "Not run — a queued user message took the turn first."
	testRejectionStoppedKey     = "Not run — the user refused a call in this response and stopped the turn."
	testCancelledBeforeStartKey = "Not run — the turn was cancelled before this call started."
)

// factsToolParts builds a stored tool row's parts with a facts-only display
// part from a step event, the shape every new writer persists.
func factsToolParts(callID, content, metaJSON string, evt tool.StepEvent) string {
	msg := llm.ToolResultMessage(callID, llm.Text(content))
	msg.ToolDisplay = &llm.ToolDisplayState{ToolMetaJSON: metaJSON, FactsJSON: string(tool.CardFactsJSON(evt))}
	return state.MessagePartsJSON(msg, content)
}

// factsToolRow builds a stored tool row in the shape every new writer
// persists: the display part carries the facts and the tool meta derived from
// the same step event.
func factsToolRow(rowID int64, callID string, evt tool.StepEvent, content string) state.Message {
	metaJSON, err := json.Marshal(tool.BuildToolMeta(evt))
	if err != nil {
		panic(err)
	}
	return state.Message{
		RowID: rowID, Role: "tool", ToolStepID: callID, Content: content,
		PartsJSON: factsToolParts(callID, content, string(metaJSON), evt),
		CreatedAt: 101,
	}
}

// jsonMap decodes a JSON object fixture into the output map a step event
// carries.
func jsonMap(t *testing.T, raw string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode fixture %q: %v", raw, err)
	}
	return out
}

// parseJSONMap is jsonMap for fixture helpers that have no *testing.T.
func parseJSONMap(raw string) map[string]any {
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		panic(err)
	}
	return out
}

// factsPtr parses a facts document into the Frame's pointer shape.
func factsPtr(raw json.RawMessage) *tool.CardFacts {
	facts, ok := tool.ParseCardFacts(raw)
	if !ok {
		return nil
	}
	return &facts
}

// factsOfEvent builds and parses one step event's card facts.
func factsOfEvent(t *testing.T, evt tool.StepEvent) *tool.CardFacts {
	t.Helper()
	facts, ok := tool.ParseCardFacts(tool.CardFactsJSON(evt))
	if !ok {
		t.Fatalf("step event produced no usable facts: %+v", evt)
	}
	return &facts
}

// sampleTurnDiffSummary is the turn-diff fixture the diff-card tests share.
func sampleTurnDiffSummary() event.Summary {
	return event.Summary{
		Path:    "/repo/internal/foo/bar.go",
		Added:   2,
		Deleted: 1,
		UnifiedDiff: "--- /repo/internal/foo/bar.go:before\n" +
			"+++ /repo/internal/foo/bar.go:after\n" +
			"@@ -10,3 +10,4 @@\n" +
			" func main() {\n" +
			"-\tx := oldValue\n" +
			"+\tx := newValue\n" +
			"+\ty := 42\n" +
			" }\n",
	}
}

// sampleTurnDiffFacts is a completed edit_file card's facts for the shared
// turn-diff fixture, optionally carrying an lsp_diagnostics summary.
func sampleTurnDiffFacts(t *testing.T, diagnostics any) *tool.CardFacts {
	t.Helper()
	out := map[string]any{"turn_diff": sampleTurnDiffSummary()}
	if diagnostics != nil {
		out["lsp_diagnostics"] = diagnostics
	}
	return factsOfEvent(t, tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "edit_file",
		Input:  map[string]any{"file_path": "/repo/internal/foo/bar.go"},
		Output: out,
	})
}

// TestRendererViewportBeginComposerOverlayHidesCursorOnRacingPaint verifies
// that BeginComposerOverlay initialises overlayComposer.cursorRow to -1 (not
// the Go zero value 0). Without this, a racing paintViewportLocked triggered
// by an agent frame arriving between BeginComposerOverlay and the first
// SetOverlayComposer would show the hardware cursor (\x1b[?25h) at an
// off-screen row that the terminal clamps onto a visible option, making the
// approval overlay's cursor arrow appear on the wrong option.
func TestRendererViewportBeginComposerOverlayHidesCursorOnRacingPaint(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "context", Final: true})
	out.Reset()

	r.BeginComposerOverlay()
	// Simulate a racing frame arriving before SetOverlayComposer is called.
	// This triggers paintViewportLocked with the initial (empty) overlayComposer.
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "racing", Final: true})

	output := out.String()
	// The hardware cursor must NOT be shown during this race window.
	if strings.Contains(output, "\x1b[?25h") {
		t.Fatalf("racing paint after BeginComposerOverlay should hide cursor (no \\x1b[?25h), got:\n%s", output)
	}
	// The cursor should be explicitly hidden.
	if !strings.Contains(output, "\x1b[?25l") {
		t.Fatalf("racing paint after BeginComposerOverlay should emit \\x1b[?25l to hide cursor, got:\n%s", output)
	}
}

func TestRendererViewportPrintApprovalConfirmationRetainsStatusBeforeTool(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", Content: "done", Final: true})
	r.PrintApprovalConfirmation("", "\x1b[32m✔\x1b[0m approved this time", approvalConfirmationMaxLines, true)

	if len(r.vm.blocks) != 2 {
		t.Fatalf("expected approval and tool viewport blocks, got %d", len(r.vm.blocks))
	}
	approval := r.vm.blocks[0].frame
	if approval.Kind != FrameStatus || approval.Content != "✔ approved this time" {
		t.Fatalf("unexpected retained approval frame %#v", approval)
	}
	if got := r.vm.blocks[1].frame.Kind; got != FrameTool {
		t.Fatalf("expected approval before tool, got trailing frame kind %q", got)
	}
}

func TestRendererViewportRetainsCompletedSandboxAttemptAcrossRetryLifecycle(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1",
		ToolMeta: tool.ToolMeta{Status: "running"},
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1", Content: "sandbox failure output",
		ToolMeta: tool.ToolMeta{Status: "completed"}, RetainAsHistory: true,
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1",
		ToolMeta: tool.ToolMeta{Status: "awaiting approval"},
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1",
		ToolMeta: tool.ToolMeta{Status: "running"},
	})
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "shell", StepID: "call-1", Content: "host retry output",
		ToolMeta: tool.ToolMeta{Status: "completed"},
	})

	if len(r.vm.blocks) != 2 {
		t.Fatalf("sandbox attempt and host retry must both remain, got %d blocks", len(r.vm.blocks))
	}
	if got := r.vm.blocks[0].frame; !got.RetainAsHistory || got.Content != "sandbox failure output" {
		t.Fatalf("first sandbox attempt was overwritten: %#v", got)
	}
	if got := r.vm.blocks[1].frame; got.RetainAsHistory || got.Content != "host retry output" || got.ToolMeta.Status != "completed" {
		t.Fatalf("retry lifecycle did not update its own block: %#v", got)
	}
}

// A resumed conversation's new turn can reuse a StepID an earlier turn's call
// already had: providers that number calls per response (and the fake
// provider) restart at call_fake_0. A tool card belongs to the run that issued
// it, so the new turn's frame must append a card of its own instead of
// replacing the old turn's card with the new call's command and result.
func TestSameStepIDToolCardsStaySeparateAcrossRunID(t *testing.T) {
	vm := &viewModel{}
	vm.replaceOrAppendBlock(Frame{
		Kind: FrameTool, StepID: "call_x", RunID: "run-a",
		Title: "shell", Content: "one", Final: true,
	})
	vm.replaceOrAppendBlock(Frame{
		Kind: FrameTool, StepID: "call_x", RunID: "run-b",
		Title: "shell", Content: "two", Final: true,
	})

	if len(vm.blocks) != 2 {
		t.Fatalf("blocks = %d, want 2 (the new run's card replaced the old run's): %#v", len(vm.blocks), vm.blocks)
	}
	if got := vm.blocks[0].frame; got.RunID != "run-a" || got.Content != "one" {
		t.Fatalf("earlier run's tool card was rewritten: %#v", got)
	}
	if got := vm.blocks[1].frame; got.RunID != "run-b" || got.Content != "two" {
		t.Fatalf("new run's tool card missing or wrong: %#v", got)
	}
}

func TestRendererViewportApprovalConfirmationLimitedToThreeLines(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	r.PrintApprovalConfirmation("", strings.Repeat("approval command ", 40), 3, true)

	if len(r.vm.blocks) != 1 {
		t.Fatalf("expected retained viewport block, got %d", len(r.vm.blocks))
	}
	frame := r.vm.blocks[0].frame
	if frame.MaxDisplayLines != 3 {
		t.Fatalf("MaxDisplayLines = %d, want 3", frame.MaxDisplayLines)
	}
	lines := renderFrameLines(frame, 40, DiffThemeDark, 0)
	if len(lines) != 3 {
		t.Fatalf("rendered %d lines, want 3: %#v", len(lines), lines)
	}
	if !strings.HasSuffix(strings.TrimSpace(stripANSI(lines[2])), "…") {
		t.Fatalf("final line %q does not end in ellipsis", lines[2])
	}
}

func TestRendererViewportPrintErrorRetainsStatusFrame(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	r.PrintError(fmt.Errorf("boom"))

	if len(r.vm.blocks) != 1 {
		t.Fatalf("expected retained viewport error block, got %d", len(r.vm.blocks))
	}
	if got := r.vm.blocks[0].frame.Title; got != "error" {
		t.Fatalf("unexpected retained title %q", got)
	}
	if got := r.vm.blocks[0].frame.Kind; got != FrameError {
		t.Fatalf("unexpected retained kind %q", got)
	}
	if got := r.vm.blocks[0].frame.Content; got != "boom" {
		t.Fatalf("unexpected retained content %q", got)
	}
}

func TestRendererViewportPrintErrorPrecedesWorkedStatus(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", StepID: "call-1", Content: "done", Final: true})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "completed", Final: true})
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1s", Final: true})
	r.PrintError(fmt.Errorf("provider context_length_exceeded"))

	if len(r.vm.blocks) != 4 {
		t.Fatalf("expected tool, assistant, error, worked blocks; got %#v", r.vm.blocks)
	}
	got := make([]FrameKind, len(r.vm.blocks))
	for i, block := range r.vm.blocks {
		got[i] = block.frame.Kind
	}
	want := []FrameKind{FrameTool, FrameAssistant, FrameError, FrameStatus}
	if !slices.Equal(got, want) {
		t.Fatalf("frame order = %v, want %v", got, want)
	}
	if got := r.vm.blocks[2].frame.Content; got != "provider context_length_exceeded" {
		t.Fatalf("error content = %q", got)
	}
}

func TestRendererViewportPrintErrorDoesNotCrossPreviousTurnWorkedStatus(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{Kind: FrameUser, Content: "first turn", Final: true})
	r.RenderFrame(Frame{Kind: FrameAssistant, Content: "first response", Final: true})
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 1s", Final: true})
	r.RenderFrame(Frame{Kind: FrameUser, Content: "second turn", Final: true})
	r.PrintError(fmt.Errorf("second turn provider error"))
	r.RenderFrame(Frame{Kind: FrameStatus, Title: "Worked for 2s", Final: true})

	if len(r.vm.blocks) != 6 {
		t.Fatalf("expected two complete turns, got %#v", r.vm.blocks)
	}
	if got := r.vm.blocks[2].frame; got.Kind != FrameStatus || got.Title != "Worked for 1s" {
		t.Fatalf("first turn boundary moved: %#v", got)
	}
	if got := r.vm.blocks[3].frame; got.Kind != FrameUser || got.Content != "second turn" {
		t.Fatalf("second turn user frame moved: %#v", got)
	}
	if got := r.vm.blocks[4].frame; got.Kind != FrameError || got.Content != "second turn provider error" {
		t.Fatalf("second turn error misplaced: %#v", got)
	}
	if got := r.vm.blocks[5].frame; got.Kind != FrameStatus || got.Title != "Worked for 2s" {
		t.Fatalf("second turn worked status misplaced: %#v", got)
	}
}

// TestRendererViewportSeedsStartupChromeAsBannerBlock verifies the banner is
// retained inside the alt-screen viewport as one FrameBannerInfo block when
// viewport mode is active, instead of being written to the hidden normal
// buffer, and that the block reflows to whatever width it is painted at.
func TestRendererViewportSeedsStartupChromeAsBannerBlock(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	out.Reset()

	r.Banner(StartupInfo{Version: "v9.9.9", Directory: "~/proj"})
	r.StartupInfo(StartupInfo{Version: "v9.9.9", Directory: "~/proj"})
	r.StartupHint()

	var rawBlocks []*viewBlock
	var bannerBlocks []*viewBlock
	for _, b := range r.vm.blocks {
		switch b.frame.Kind {
		case FrameRaw:
			rawBlocks = append(rawBlocks, b)
		case FrameBannerInfo:
			bannerBlocks = append(bannerBlocks, b)
		}
	}
	if len(rawBlocks) != 0 {
		t.Fatalf("expected no FrameRaw blocks, got %d (total blocks %d)", len(rawBlocks), len(r.vm.blocks))
	}
	if len(bannerBlocks) != 1 {
		t.Fatalf("expected 1 FrameBannerInfo block, got %d (total blocks %d)", len(bannerBlocks), len(r.vm.blocks))
	}
	frame := bannerBlocks[0].frame
	for _, width := range []int{200, 80, 56, 40, 20} {
		lines := renderFrameLines(frame, width, r.DiffTheme(), 0)
		plain := stripANSI(strings.Join(lines, "\n"))
		for _, want := range []string{"Forebrain Harness", "v9.9.9", "~/proj", "/ commands", "@ mention", "esc interrupt", "ctrl+j newline"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("width %d: startup card missing %q: %q", width, want, plain)
			}
		}
		for _, line := range lines {
			if w := displayLineWidth(line); w > width {
				t.Fatalf("width %d: startup card line is %d columns wide: %q", width, w, stripANSI(line))
			}
		}
	}
	// The mascot sits beside the text only when the card has room for both.
	// Its crown row — a solid dome with its corners rounded off — is the
	// same in every profile.
	wide := stripANSI(strings.Join(renderFrameLines(frame, 200, r.DiffTheme(), 0), "\n"))
	narrow := stripANSI(strings.Join(renderFrameLines(frame, 40, r.DiffTheme(), 0), "\n"))
	crown := "  ████████████████  "
	if !strings.Contains(wide, crown) || strings.Contains(narrow, crown) {
		t.Fatalf("mascot should show at width 200 and not at width 40:\n%s\n---\n%s", wide, narrow)
	}
}

func TestRendererBeginBatchSuppressesRepaint(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	// Seed one frame and clear the buffer so only subsequent writes are measured.
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "seed", Final: true})
	out.Reset()

	// During a batch, appends must NOT repaint the viewport.
	r.BeginBatch()
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "batched-a", Final: true})
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "batched-b", Final: true})
	if out.Len() != 0 {
		t.Fatalf("batch should suppress repaint, but %d bytes were written", out.Len())
	}

	// Ending the outermost batch paints exactly once.
	r.EndBatch()
	if out.Len() == 0 {
		t.Fatalf("EndBatch should repaint once after the batch")
	}

	// Nesting: only the outermost EndBatch paints.
	out.Reset()
	r.BeginBatch()
	r.BeginBatch()
	r.RenderFrame(Frame{Kind: FrameSystem, Title: "sys", Content: "nested", Final: true})
	r.EndBatch()
	if out.Len() != 0 {
		t.Fatalf("inner EndBatch must not paint while outer batch is open, got %d bytes", out.Len())
	}
	r.EndBatch()
	if out.Len() == 0 {
		t.Fatalf("outer EndBatch should paint once")
	}
}

// The recall hint is gated by the queue's own answer, not by what the section
// happens to list: a peer message is drawn there too — it is going to run —
// but it is not the person's to recall, so a section holding only those must
// not advertise the key. Assertions updated from the pre-field list check:
// Editable is now the queue's statement about who wrote the entries.
func TestComposerPreviewHasEditableQueuedInputFollowsTheQueue(t *testing.T) {
	cases := []struct {
		name    string
		preview ComposerPendingInputPreview
		want    bool
	}{
		{"pending steer the person wrote", ComposerPendingInputPreview{PendingSteers: []string{"adjust"}, Editable: true}, true},
		{"rejected steer the person wrote", ComposerPendingInputPreview{RejectedSteers: []string{"retry"}, Editable: true}, true},
		{"queued follow-up the person wrote", ComposerPendingInputPreview{QueuedMessages: []string{"next"}, Editable: true}, true},
		{"peer message only", ComposerPendingInputPreview{QueuedMessages: []string{"<cross-session-message>hi</cross-session-message>"}}, false},
		{"empty", ComposerPendingInputPreview{}, false},
	}
	for _, tc := range cases {
		if got := composerPreviewHasEditableQueuedInput(tc.preview); got != tc.want {
			t.Fatalf("%s: expected %v, got %v", tc.name, tc.want, got)
		}
	}
}

func TestTTYNewlineWriterNormalizesBareLFToCRLF(t *testing.T) {
	var out bytes.Buffer
	w := newTTYNewlineWriter(&out)
	if _, err := w.Write([]byte("assistant\nhello\n\nworld")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if got, want := out.String(), "assistant\r\nhello\r\n\r\nworld"; got != want {
		t.Fatalf("unexpected newline normalization:\nwant=%q\ngot=%q", want, got)
	}
}

func TestTTYNewlineWriterPreservesExistingCRLF(t *testing.T) {
	var out bytes.Buffer
	w := newTTYNewlineWriter(&out)
	if _, err := w.Write([]byte("a\r\nb\nc\r\nd")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	if got, want := out.String(), "a\r\nb\r\nc\r\nd"; got != want {
		t.Fatalf("unexpected CRLF preservation:\nwant=%q\ngot=%q", want, got)
	}
}
func TestRendererFormatsAutoCompactTokenBudgetClearly(t *testing.T) {
	got := formatComposerTokenStats(ComposerTokenStats{
		Active:       true,
		InputTokens:  1500,
		OutputTokens: 300,
		PercentLeft:  93,
	})
	if got != "93%" {
		t.Fatalf("unexpected composer token stats: %q", got)
	}
}

func TestRendererFormatsContextWindowCompactly(t *testing.T) {
	got := formatComposerTokenStats(ComposerTokenStats{
		Active:        true,
		InputTokens:   1500,
		OutputTokens:  300,
		PercentLeft:   93,
		ContextWindow: 1000000,
	})
	if got != "93%/1M" {
		t.Fatalf("expected compactly formatted context window, got %q", got)
	}
}
func TestRendererComposerTextUsesBlackForegroundAfterPromptMarker(t *testing.T) {
	line := renderSharedBlockPromptLine("列出当前仓库", 40)
	want := composerPromptStyle + composerPromptMarker + sharedBlockTextStyle + "列出当前仓库"
	if !strings.Contains(line, want) {
		t.Fatalf("expected prompt content to reset to black text style after marker, got %q", line)
	}
}

func TestSharedBlockBackgroundStandsOutOnDarkTerminal(t *testing.T) {
	if sharedBlockBackgroundColor != "238" {
		t.Fatalf("shared card background = %q, want elevated dark gray 238", sharedBlockBackgroundColor)
	}
	for name, line := range map[string]string{
		"border":       renderSharedBlockBorderLine(20),
		"prompt":       renderSharedBlockPromptLine("hello", 20),
		"continuation": renderSharedBlockContinuationLine("world", 20),
	} {
		if !strings.Contains(line, "48;5;"+sharedBlockBackgroundColor+"m") {
			t.Errorf("%s does not use shared card background: %q", name, line)
		}
	}
}

// TestSharedCardRowsPaintEveryCellToTheEdge pins the terminal-independent
// contract: the card rows must reach the right edge with explicitly painted
// cells instead of an \x1b[K fill. On a terminal without back-color-erase an
// EL erases to the default background and leaves a gap after the card's last
// glyph (see sharedCardPad).
func TestSharedCardRowsPaintEveryCellToTheEdge(t *testing.T) {
	const termWidth = 20
	rows := map[string]string{
		"border":       renderSharedBlockBorderLine(termWidth),
		"prompt":       renderSharedBlockPromptLine("hello", termWidth),
		"continuation": renderSharedBlockContinuationLine("world", termWidth),
	}
	for name, row := range rows {
		body := strings.TrimSuffix(row, "\r\n")
		if strings.Contains(body, "\x1b[K") {
			t.Errorf("%s still relies on \\x1b[K for the edge: %q", name, body)
		}
		if w := lipgloss.Width(body); w != termWidth {
			t.Errorf("%s spans %d columns, want the full %d", name, w, termWidth)
		}
	}
	if !strings.HasSuffix(strings.TrimSuffix(rows["border"], "\r\n"), " "+sharedBlockReset) {
		t.Errorf("border rule must end in an explicit card-background space cell: %q", rows["border"])
	}
}

func TestLayoutNormalComposerLeavesColumnForTerminalWrap(t *testing.T) {
	const termWidth = 20
	text := "列出当前仓库下所有的worktree列出当前仓库下所有的worktree"
	cursor := len([]rune(text))
	layout := layoutNormalComposer(text, &cursor, termWidth)
	for i, line := range layout.lines {
		prefix := "  "
		if i == 0 {
			prefix = composerPromptMarker
		}
		if width := lipgloss.Width(prefix + line); width >= termWidth {
			t.Fatalf("composer row %d can trigger terminal autowrap: width=%d term=%d line=%q", i, width, termWidth, line)
		}
	}
}

func TestLayoutNormalComposerLeavesExtraSafetyMarginForTerminalWrap(t *testing.T) {
	const termWidth = 40
	text := "列出当前仓库下所有的worktree，按照最近一次提交的时间降序排序"
	cursor := len([]rune(text))
	layout := layoutNormalComposer(text, &cursor, termWidth)
	for i, line := range layout.lines {
		prefix := "  "
		if i == 0 {
			prefix = composerPromptMarker
		}
		if width := lipgloss.Width(prefix + line); width > termWidth-2 {
			t.Fatalf("composer row %d leaves too little safety margin: width=%d term=%d line=%q", i, width, termWidth, line)
		}
	}
}

// TestLayoutNormalComposerCursorAtSoftWrapBoundary locks in the fix for the
// cursor-misalignment bug at soft-wrap break points. When long input word-wraps,
// the space at the break point is consumed (trimmed) between the two visual
// lines. Previously the cursor was positioned by re-wrapping the text prefix,
// which kept that trailing space and left the caret in the blank area past the
// end of the first visual line when the cursor sat right after the break space.
// The cursor must instead land on the next visual line.
func TestLayoutNormalComposerCursorAtSoftWrapBoundary(t *testing.T) {
	// normalComposerContentWidth(14) = 14 - 2 (prefix) - 2 (safety) = 10.
	// "aaaa bbbb cccc" word-wraps to ["aaaa bbbb", "cccc"]; the space after
	// "bbbb" (rune index 9) is the consumed break point.
	const termWidth = 14
	text := "aaaa bbbb cccc"
	// Each visual line is prefixed: "› " on row 0, "  " on row 1 (both width 2).
	const prefix = 2

	cases := []struct {
		name    string
		cursor  int
		wantRow int
		wantCol int
	}{
		{"start", 0, 0, prefix + 0},
		{"mid line0", 5, 0, prefix + 5},                         // after "aaaa "
		{"end of line0 content", 9, 0, prefix + 9},              // after "aaaa bbbb", before break space
		{"start of line1 after break space", 10, 1, prefix + 0}, // after consumed space -> line 1
		{"mid line1", 12, 1, prefix + 2},                        // after "cc"
		{"end", 14, 1, prefix + 4},                              // after "cccc"
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cursor := tc.cursor
			layout := layoutNormalComposer(text, &cursor, termWidth)
			if layout.cursorRowFromTop != tc.wantRow {
				t.Fatalf("cursor row: got %d, want %d (cursor=%d)", layout.cursorRowFromTop, tc.wantRow, tc.cursor)
			}
			if layout.cursorCol != tc.wantCol {
				t.Fatalf("cursor col: got %d, want %d (cursor=%d)", layout.cursorCol, tc.wantCol, tc.cursor)
			}
		})
	}

	// Multiple consecutive break spaces are all consumed; the caret stays at the
	// end of the first line's visible content until it reaches line 1's content.
	t.Run("multiple break spaces", func(t *testing.T) {
		multi := "aaaa bbbb  cccc" // two spaces between bbbb and cccc
		cursor := 10               // the second space (consumed)
		layout := layoutNormalComposer(multi, &cursor, termWidth)
		if layout.cursorRowFromTop != 0 || layout.cursorCol != prefix+9 {
			t.Fatalf("cursor in consumed spaces should stay at end of line0 content: got row=%d col=%d, want row=0 col=%d",
				layout.cursorRowFromTop, layout.cursorCol, prefix+9)
		}
		cursor = 11 // start of "cccc"
		layout = layoutNormalComposer(multi, &cursor, termWidth)
		if layout.cursorRowFromTop != 1 || layout.cursorCol != prefix+0 {
			t.Fatalf("cursor at start of line1: got row=%d col=%d, want row=1 col=%d",
				layout.cursorRowFromTop, layout.cursorCol, prefix+0)
		}
	})

	// Character wrap (no spaces): the caret at the exact boundary lands on the
	// next visual line rather than one column past the end of the previous one.
	t.Run("char wrap boundary", func(t *testing.T) {
		nowrap := "aaaaaaaaaabbbbbbbbbb" // 10 + 10, wraps to two full lines
		cursor := 10
		layout := layoutNormalComposer(nowrap, &cursor, termWidth)
		if layout.cursorRowFromTop != 1 || layout.cursorCol != prefix+0 {
			t.Fatalf("cursor at char-wrap boundary: got row=%d col=%d, want row=1 col=%d",
				layout.cursorRowFromTop, layout.cursorCol, prefix+0)
		}
	})
}

func TestRendererMCPAwaitingApprovalShowsHeaderOnly(t *testing.T) {
	content := strings.TrimSpace(`input:

` + "```json" + `
{"query": "x"}
` + "```")

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		Summary: "awaiting approval codegraph.codegraph_explore query=x",
	})
	plain := stripANSI(out.String())
	for _, sub := range []string{"why:", "params:", "produced:", "details:", "  └ "} {
		if strings.Contains(plain, sub) {
			t.Fatalf("awaiting-approval MCP frame should show the header line only, found %q in %q", sub, plain)
		}
	}
}

func TestRendererMCPRunningShowsHeaderOnly(t *testing.T) {
	const query = "inspect the tui MCP renderer"
	content := strings.TrimSpace(`input:

` + "```json" + `
{"query":"` + query + `","maxFiles":6}
` + "```")

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
		ToolMeta: tool.ToolMeta{
			ToolName: "mcp__codegraph__codegraph_explore",
			Status:   "running",
			Input: map[string]any{
				"query":    query,
				"maxFiles": 6,
			},
		},
	}, "tool", "214")

	plain := stripANSI(out.String())
	// A wrapped header continues under its "  │ " rule; drop the rule so the
	// header reads back as the one line it was wrapped from.
	flat := strings.Join(strings.Fields(strings.ReplaceAll(plain, "\n  │ ", "\n")), " ")
	for _, want := range []string{"codegraph.codegraph_explore", "max files: 6", "query: " + query} {
		if !strings.Contains(flat, want) {
			t.Fatalf("running MCP header missing %q: %q", want, plain)
		}
	}
	if strings.Contains(plain, "  └ ") {
		t.Fatalf("running MCP frame should not render an output area: %q", plain)
	}
	if count := strings.Count(flat, query); count != 1 {
		t.Fatalf("running MCP arguments should appear only in the header; query count = %d, output=%q", count, plain)
	}
}

func TestRendererFailedToolRendersNormalizedErrorOnce(t *testing.T) {
	const failure = "apply_patch heredoc must not contain trailing shell commands"
	content := "**error** (shell)\n\n```\n" + failure + "\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Content: content,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "failed",
			Input:    map[string]any{"command": "apply_patch <<'PATCH'"},
		},
	}, "tool", "214")

	plain := stripANSI(out.String())
	if count := strings.Count(plain, failure); count != 1 {
		t.Fatalf("failure text count = %d, want 1:\n%s", count, plain)
	}
	for _, leaked := range []string{"**error**", "```", "error: " + failure} {
		if strings.Contains(plain, leaked) {
			t.Fatalf("failed tool output leaked %q:\n%s", leaked, plain)
		}
	}
	if !strings.Contains(plain, "Failed to run apply_patch <<'PATCH'") {
		t.Fatalf("failed tool header missing command:\n%s", plain)
	}
}

func TestNormalizeFailedToolContent(t *testing.T) {
	tests := []struct {
		name     string
		toolName string
		content  string
		want     string
	}{
		{
			name:     "plain error",
			toolName: "shell",
			content:  "permission denied",
			want:     "permission denied",
		},
		{
			name:     "fenced envelope",
			toolName: "shell",
			content:  "**error** (shell)\n\n```\nfirst line\nsecond line\n```",
			want:     "first line\nsecond line",
		},
		{
			name:     "heading with plain remainder",
			toolName: "shell",
			content:  "**error** (shell)\npermission denied",
			want:     "permission denied",
		},
		{
			name:     "unclosed fence",
			toolName: "shell",
			content:  "**error** (shell)\n\n```\npermission denied",
			want:     "permission denied",
		},
		{
			name:     "inline detail",
			toolName: "shell",
			content:  "**error** (shell) permission denied",
			want:     "permission denied",
		},
		{
			name:     "pre-D1 envelope",
			toolName: "shell",
			content:  "**error** (shell)\n\n```\ntool shell: context deadline exceeded\n```",
			want:     "context deadline exceeded",
		},
		{
			name:     "stored fenced text with the prefix",
			toolName: "shell",
			content:  "tool shell: permission denied",
			want:     "permission denied",
		},
		{
			name:     "another tool's prefix is a sentence",
			toolName: "shell",
			content:  "**error** (shell)\n\n```\ntool other: boom\n```",
			want:     "tool other: boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeFailedToolContent(tt.toolName, tt.content); got != tt.want {
				t.Fatalf("normalizeFailedToolContent(%q, %q) = %q, want %q", tt.toolName, tt.content, got, tt.want)
			}
		})
	}
}

// A failed call's card body is the reason and nothing else: the header already
// names the call, so a "tool <name>: " prefix under it says the same thing
// twice (owner 2026-12-02). The engine writes the reason bare today; this pins
// the card's own wording for the owner's own example.
func TestFailedToolCardBodyIsTheBareReason(t *testing.T) {
	const why = `No agent named "forebrain-harness-70". Run peer_list to see who is reachable.`
	evt := tool.StepEvent{
		Kind: event.RunEventToolCompleted, StepID: "call-1", ToolName: "peer_send",
		Input:    map[string]any{"to": "forebrain-harness-70", "message": "hi"},
		Error:    why,
		Duration: 120 * time.Millisecond,
	}
	rendered, ok := renderedNotificationForTest("s", "r", "terminal", evt)
	if !ok {
		t.Fatal("a failed call must render a notification")
	}
	plain := stripANSI(renderToolCardFrame(Frame{
		Kind: FrameTool, Title: "peer_send", StepID: "call-1",
		Content: rendered.DisplayBody, Summary: toolStepSummary(evt),
		ToolMeta: tool.BuildToolMeta(evt), Duration: evt.Duration,
	}))
	if !strings.Contains(plain, `└ No agent named "forebrain-harness-70"`) {
		t.Fatalf("card body is not the bare reason:\n%s", plain)
	}
	for _, unwanted := range []string{"tool peer_send:", "(peer_send)"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("card body carries %q:\n%s", unwanted, plain)
		}
	}
}

func TestRendererMCPUsesCanonicalHeaderAndSemanticArguments(t *testing.T) {
	setForcedTermSize(200, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: `{"content":[{"type":"text","text":"Done."}]}`,
		ToolMeta: tool.ToolMeta{Input: map[string]any{
			"query":       "render tool calls",
			"projectPath": "/repo",
			"maxFiles":    5,
		}},
	}, "tool", "214")
	plain := stripANSI(out.String())
	flat := strings.Join(strings.Fields(plain), " ")
	if count := strings.Count(flat, "codegraph.codegraph_explore"); count != 1 {
		t.Fatalf("canonical MCP tool name count = %d, output=%q", count, plain)
	}
	for _, unwanted := range []string{"codegraph / codegraph_explore", `{"maxFiles"`} {
		if strings.Contains(flat, unwanted) {
			t.Fatalf("MCP header contains %q: %q", unwanted, plain)
		}
	}
	for _, want := range []string{"max files: 5", "project path: /repo", "query: render tool calls"} {
		if !strings.Contains(flat, want) {
			t.Fatalf("MCP header missing %q: %q", want, plain)
		}
	}
}

func TestRendererMCPUnwrapsNestedTextContentAsMarkdown(t *testing.T) {
	inner := `{"content":[{"type":"text","text":"# Exploration\n\n- first result\n- second result"}]}`
	outer, err := json.Marshal(map[string]any{"output": inner})
	if err != nil {
		t.Fatalf("marshal nested MCP envelope: %v", err)
	}
	content := "output:\n\n```json\n" + string(outer) + "\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.fullBodyMode = true
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
	}, "tool", "214")
	plain := stripANSI(out.String())
	for _, want := range []string{"Exploration", "- first result", "- second result"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered MCP Markdown missing %q: %q", want, plain)
		}
	}
	for _, unwanted := range []string{`"content"`, `"type"`, `"text"`, `\\\"content\\\"`} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("MCP transport envelope leaked %q: %q", unwanted, plain)
		}
	}
}

func TestRendererMCPUnwrapsStructuredOutputContentAsMarkdown(t *testing.T) {
	outer, err := json.Marshal(map[string]any{
		"output": map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": "# Exploration\n\n- first result"},
				{"type": "resource", "text": "## Follow-up\n\n- second result"},
				{"type": "image", "mimeType": "image/png"},
			},
			"trace": "hidden",
		},
	})
	if err != nil {
		t.Fatalf("marshal structured MCP envelope: %v", err)
	}
	content := "output:\n\n```json\n" + string(outer) + "\n```"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.fullBodyMode = true
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Content: content,
	}, "tool", "214")
	plain := stripANSI(out.String())
	for _, want := range []string{"Exploration", "- first result", "Follow-up", "- second result"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("rendered structured MCP Markdown missing %q: %q", want, plain)
		}
	}
	for _, unwanted := range []string{`"output"`, `"content"`, `"type"`, `"text"`, "trace", "hidden", "image/png"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("structured MCP transport envelope leaked %q: %q", unwanted, plain)
		}
	}
}

func TestRendererToolHeaderContinuationRespectsRightMargin(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() {
		setForcedTermSize(0, 0)
	})

	summary := `ran codegraph.codegraph_explore {"query":"keyhandler up down arrow history tui some more words here to force wrap"}`

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "mcp__codegraph__codegraph_explore",
		Summary: summary,
		Final:   true,
	})
	plain := stripANSI(out.String())
	lines := strings.Split(strings.TrimRight(plain, "\n"), "\n")

	maxAllowed := forcedTermWidth - contentRightMargin // 70
	for i, line := range lines {
		if len(line) == 0 {
			continue
		}
		if len(line) > maxAllowed {
			t.Fatalf("line %d exceeds right margin: width=%d max=%d (term=%d margin=%d): %q",
				i, len(line), maxAllowed, forcedTermWidth, contentRightMargin, line)
		}
	}
}

func TestCompactPlainLineSkipsFencedJSONBrace(t *testing.T) {
	content := "output:\n\n```json\n{\n  \"launch_message\": \"Launching skill: review\"\n}\n```"
	if got := compactPlainLine(content); got != "" {
		t.Fatalf("expected fenced json to be skipped, got %q", got)
	}
}

func TestReadFileToolNoBlankLines(t *testing.T) {
	// Simulate read_file content after
	// formatToolContentWithInput/stripToolMetadataSections has extracted the
	// fenced body with line numbers.
	content := "1|# Forebrain Harness build/release chain.\n2|#\n3|#   make ui       build the Vue frontend\n4|\n5|VERSION      := $(shell cat VERSION)"

	// Log the input
	t.Logf("input content: %q", content)
	inputLines := strings.Split(content, "\n")
	t.Logf("input has %d lines:", len(inputLines))
	for i, l := range inputLines {
		t.Logf("  input[%d]: %q", i, l)
	}

	// Step 1: wrapCardContent
	wrapped := wrapCardContent(content, maxCardContentWidth(termWidthOrDefault())-2)
	t.Logf("after wrapCardContent: %q", wrapped)
	wrappedLines := strings.Split(wrapped, "\n")
	t.Logf("wrapCardContent produced %d lines:", len(wrappedLines))
	for i, l := range wrappedLines {
		t.Logf("  wrapped[%d]: %q", i, l)
	}

	// Step 2: trace inside formatHighlightedToolOutput by manually splitting
	trimmed := strings.TrimRight(wrapped, "\n")
	lines := strings.Split(trimmed, "\n")
	t.Logf("after split by \\n: %d parts", len(lines))
	for i, l := range lines {
		t.Logf("  split[%d]: %q (len=%d)", i, l, len(l))
	}

	// Step 3: for each line, wrapCardLine and highlightCodeLine
	width := termWidthOrDefault() - contentRightMargin
	t.Logf("width = %d, contentRightMargin = %d", width, contentRightMargin)
	for i, line := range lines {
		first := i == 0
		prefix := toolOutputLinePrefix("", first, true)
		wrapWidth := width - lipgloss.Width(prefix)
		if wrapWidth < 20 {
			wrapWidth = 20
		}
		t.Logf("line[%d]: %q, prefix=%q, wrapWidth=%d", i, line, prefix, wrapWidth)
		wrapped := wrapCardLine(line, wrapWidth)
		t.Logf("  wrapCardLine returned %d parts:", len(wrapped))
		for j, part := range wrapped {
			highlighted := highlightCodeLine(part, resolveReadFileLexer("Makefile", DiffThemeDark), resolveCodeStyle(DiffThemeDark), plainSyntaxBrightnessFor(DiffThemeDark))
			t.Logf("    part[%d]: %q → highlighted: %q (len=%d)", j, part, highlighted, len(highlighted))
		}
	}

	// Full result
	result := formatHighlightedToolOutput(wrapped, "Makefile", DiffThemeDark, termWidthOrDefault())
	plain := stripANSI(result)
	resultLines := strings.Split(plain, "\n")
	t.Logf("final result: %d lines:", len(resultLines))
	for i, l := range resultLines {
		t.Logf("  %d: %q", i, l)
	}
}

func TestFormatHighlightedToolOutputSeparatesLineNumberGutter(t *testing.T) {
	content := "41|func TruncateRunes() {\n42|\treturn\n50|}"
	plain := stripANSI(formatHighlightedToolOutput(content, "truncate_runes.go", DiffThemeDark, termWidthOrDefault()))

	for _, want := range []string{"41| func TruncateRunes() {", "42| \treturn", "50| }"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("highlighted read_file output missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "|}") {
		t.Fatalf("line-number separator can still form a font ligature with closing brace:\n%s", plain)
	}
}

// TestRendererFinalizePendingToolsMarksAwaitingApprovalAsCanceled verifies
// that FinalizePendingTools (called when a run is aborted, e.g. the user
// cancels a tool approval) transitions any in-flight tool frame from
// "awaiting approval" to "canceled" so the transcript shows "Canceled"
// instead of a perpetual "Running" block.
func TestRendererFinalizePendingToolsMarksAwaitingApprovalAsCanceled(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "shell",
		StepID: "call-1",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "awaiting approval",
			Input:    map[string]any{"command": "go build ./..."},
		},
		Summary: "awaiting approval go build ./...",
	})

	if len(r.vm.blocks) != 1 {
		t.Fatalf("expected 1 block, got %d", len(r.vm.blocks))
	}
	if !toolStatusPending(r.vm.blocks[0].frame) {
		t.Fatalf("tool frame should be pending before finalize, status=%q", r.vm.blocks[0].frame.ToolMeta.Status)
	}

	r.FinalizePendingTools()

	if len(r.vm.blocks) != 1 {
		t.Fatalf("expected 1 block after finalize, got %d", len(r.vm.blocks))
	}
	f := r.vm.blocks[0].frame
	if !toolStatusCanceled(f) {
		t.Fatalf("tool frame should be canceled after finalize, status=%q", f.ToolMeta.Status)
	}
	if !f.Final {
		t.Fatal("canceled tool frame should be Final")
	}

	plain := paintedScreen(r)
	if !strings.Contains(plain, "Canceled") {
		t.Fatalf("expected 'Canceled' on screen, got %q", plain)
	}
	if strings.Contains(plain, "Running") {
		t.Fatalf("canceled tool should not show 'Running', got %q", plain)
	}
}

// TestRendererFinalizePendingToolsMarksRunningAsCanceled verifies that
// FinalizePendingTools also transitions "running" (not just awaiting-approval)
// tool frames to canceled.
func TestRendererFinalizePendingToolsMarksRunningAsCanceled(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "shell",
		StepID: "call-2",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "running",
			Input:    map[string]any{"command": "echo hi"},
		},
	})

	r.FinalizePendingTools()

	if !toolStatusCanceled(r.vm.blocks[0].frame) {
		t.Fatalf("running tool should be canceled after finalize, status=%q", r.vm.blocks[0].frame.ToolMeta.Status)
	}
}

// A cancel of the conversation's turn closes the conversation's own cards. A
// subagent dispatched in the background keeps running behind it, so the call its
// view shows in flight was not the one that was cancelled: it stays Running
// until that agent's own ending settles it.
func TestFinalizePendingToolsLeavesRunningSubagentCardsAlone(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	const agentID = "task-explore-3"
	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "shell",
		StepID: "primary-call",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "running",
			Input:    map[string]any{"command": "sleep 25"},
		},
	})
	r.RenderFrame(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		StepID:  "subagent-call",
		AgentID: agentID,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "running",
			Input:    map[string]any{"command": "sleep 25"},
			AgentID:  agentID,
		},
	})

	r.FinalizePendingTools()

	if !toolStatusCanceled(r.vm.blocks[0].frame) {
		t.Fatalf("the conversation's own pending card stayed %q after its turn was cancelled", r.vm.blocks[0].frame.ToolMeta.Status)
	}
	vm := r.perAgentVM[agentID]
	if vm == nil || len(vm.blocks) != 1 {
		t.Fatalf("subagent view = %#v", vm)
	}
	if got := vm.blocks[0].frame.ToolMeta.Status; got != "running" {
		t.Fatalf("the conversation's cancel marked the still-running subagent's card %q", got)
	}

	// Its own ending is what closes it.
	r.FinalizeAgentPendingTools(agentID)
	if got := vm.blocks[0].frame.ToolMeta.Status; got != "canceled" {
		t.Fatalf("the subagent's own ending left its card %q", got)
	}
}

// TestRendererFinalizePendingToolsLeavesCompletedToolsUnchanged verifies that
// FinalizePendingTools does not touch tool frames that are already in a
// terminal state (completed, failed).
func TestRendererFinalizePendingToolsLeavesCompletedToolsUnchanged(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "shell",
		StepID: "call-done",
		Final:  true,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "completed",
			Input:    map[string]any{"command": "echo done"},
		},
		Summary: "ran echo done",
	})

	r.FinalizePendingTools()

	f := r.vm.blocks[0].frame
	if f.ToolMeta.Status != "completed" {
		t.Fatalf("completed tool should be unchanged, status=%q", f.ToolMeta.Status)
	}
}

// A subagent's card that never gets a completion — a call stopped while it
// waited for an approval — is settled when that subagent's execution ends, the
// way a stopped run's are; another agent's running card and the
// conversation's are left alone.
func TestSubagentEndSettlesOnlyThatSubagentsRunningToolCards(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)
	running := func(agentID, stepID string) Frame {
		return Frame{
			Kind: FrameTool, Title: "shell", StepID: stepID, AgentID: agentID,
			ToolMeta: tool.ToolMeta{ToolName: "shell", Status: "running", Input: map[string]any{"command": "sleep 600"}},
		}
	}
	r.RenderFrame(running("", "main-call"))
	r.RenderFrame(running("agent-a", "a-call"))
	r.RenderFrame(running("agent-b", "b-call"))
	status := func(vm *viewModel, stepID string) string {
		t.Helper()
		for _, b := range vm.blocks {
			if b.frame.StepID == stepID {
				return b.frame.ToolMeta.Status
			}
		}
		t.Fatalf("no block for %s", stepID)
		return ""
	}

	r.FinalizeAgentPendingTools("agent-a")

	if got := status(r.perAgentVM["agent-a"], "a-call"); got != "canceled" {
		t.Fatalf("the ended subagent's running card = %q, want canceled", got)
	}
	if got := status(r.perAgentVM["agent-b"], "b-call"); got != "running" {
		t.Fatalf("another subagent's running card = %q, want running", got)
	}
	if got := status(&r.vm, "main-call"); got != "running" {
		t.Fatalf("the conversation's running card = %q, want running", got)
	}
}

func TestRendererCompletedToolHeaderUsesOneForegroundColor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	useANSI256ColorProfile(t)
	tests := []struct {
		name       string
		title      string
		input      map[string]any
		summary    string
		target     string
		invocation string
		duration   time.Duration
		agentID    string
	}{
		{
			name:     "shell",
			title:    "shell",
			input:    map[string]any{"command": "go test ./internal/tui"},
			summary:  "ran go test ./internal/tui",
			target:   "go test ./internal/tui",
			duration: 250 * time.Millisecond,
		},
		{
			// A tool this build has no words for is named by its own name; the
			// invocation's argument JSON never reaches the head.
			name:       "unknown tool",
			title:      "future_lookup",
			input:      map[string]any{"query": "palette"},
			summary:    "completed",
			target:     "future_lookup",
			invocation: `future_lookup {"query":"palette"}`,
			duration:   1100 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.renderCompactFrame(Frame{
				Kind:     FrameTool,
				Title:    tt.title,
				Content:  "ok",
				Summary:  tt.summary,
				Final:    true,
				Duration: tt.duration,
				ToolMeta: tool.ToolMeta{
					ToolName:   tt.title,
					Status:     "completed",
					Input:      tt.input,
					Invocation: tt.invocation,
					AgentID:    tt.agentID,
				},
			}, "tool", "214")

			header := strings.SplitN(out.String(), "\n", 2)[0]
			action, target, suffix := toolDisplayParts(Frame{
				Kind:     FrameTool,
				Title:    tt.title,
				Summary:  tt.summary,
				Final:    true,
				Duration: tt.duration,
				ToolMeta: tool.ToolMeta{
					ToolName:   tt.title,
					Status:     "completed",
					Input:      tt.input,
					Invocation: tt.invocation,
					AgentID:    tt.agentID,
				},
			}, tt.summary, "")
			if target != tt.target {
				t.Fatalf("target = %q, want %q", target, tt.target)
			}
			for _, text := range []string{"●", action, target, suffix} {
				assertHeaderTextANSIStyle(t, header, text, "214", false)
			}
			if tt.agentID != "" {
				assertHeaderTextANSIStyle(t, header, "["+tt.agentID+"]", "214", false)
			}
		})
	}
}

// Memory query cards used to fall through to the generic header, which prints
// the whole argument JSON ("memories_search {"case_sensitive":false,…}").
func TestToolDisplayHeaderMemoryToolsReadAsPlainLanguage(t *testing.T) {
	tests := []struct {
		name   string
		tool   string
		status string
		input  map[string]any
		want   string
	}{
		{
			name:   "search completed",
			tool:   "memories_search",
			status: "completed",
			input:  map[string]any{"queries": []any{"commit all changes", "forebrain git commit"}, "case_sensitive": false, "cursor": "0", "context_lines": float64(3)},
			want:   `Searched memories "commit all changes", "forebrain git commit"`,
		},
		{
			name:   "search running",
			tool:   "memories_search",
			status: "running",
			input:  map[string]any{"queries": []any{"deploy"}},
			want:   `Searching memories "deploy"`,
		},
		{
			name:   "read completed shows line range",
			tool:   "memories_read",
			status: "completed",
			input:  map[string]any{"path": "MEMORY.md", "line_offset": float64(80), "max_lines": float64(30)},
			want:   "Read memory MEMORY.md lines 80-109",
		},
		{
			name:   "read without bounds",
			tool:   "memories_read",
			status: "completed",
			input:  map[string]any{"path": "MEMORY.md"},
			want:   "Read memory MEMORY.md",
		},
		{
			name:   "list root",
			tool:   "memories_list",
			status: "completed",
			input:  map[string]any{"cursor": "0"},
			want:   "Listed memories",
		},
		{
			name:   "search failed",
			tool:   "memories_search",
			status: "failed",
			input:  map[string]any{"queries": []any{"deploy"}},
			want:   `Failed to search memories "deploy"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := Frame{
				Kind:     FrameTool,
				Title:    tt.tool,
				Final:    tt.status != "running",
				ToolMeta: tool.ToolMeta{ToolName: tt.tool, Status: tt.status, Input: tt.input},
			}
			header := ToolDisplayHeader(frame, "")
			if header != tt.want {
				t.Fatalf("header = %q, want %q", header, tt.want)
			}
			for _, forbidden := range []string{"{", "}", `":`} {
				if strings.Contains(header, forbidden) {
					t.Fatalf("header leaked raw JSON %q: %q", forbidden, header)
				}
			}
		})
	}
}

// A refused memory query never touched the store, so its header must not read
// like a completed one ("Read memory MEMORY.md") or collapse to a bare
// "Canceled" that drops what was refused.
func TestToolDisplayHeaderRefusedMemoryToolsDoNotClaimSuccess(t *testing.T) {
	for _, tt := range []struct {
		name   string
		tool   string
		status string
		input  map[string]any
		want   string
	}{
		{
			name:   "denied read",
			tool:   "memories_read",
			status: "denied",
			input:  map[string]any{"path": "MEMORY.md", "line_offset": float64(80), "max_lines": float64(30)},
			want:   "Memory read denied MEMORY.md",
		},
		{
			name:   "canceled read",
			tool:   "memories_read",
			status: "canceled",
			input:  map[string]any{"path": "MEMORY.md"},
			want:   "Memory read canceled MEMORY.md",
		},
		{
			name:   "canceled search",
			tool:   "memories_search",
			status: "canceled",
			input:  map[string]any{"queries": []any{"deploy"}},
			want:   `Memory search canceled "deploy"`,
		},
		{
			name:   "denied list",
			tool:   "memories_list",
			status: "denied",
			input:  map[string]any{"path": "rollout_summaries"},
			want:   "Memory listing denied rollout_summaries",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			header := ToolDisplayHeader(Frame{
				Kind:     FrameTool,
				Title:    tt.tool,
				Final:    true,
				ToolMeta: tool.ToolMeta{ToolName: tt.tool, Status: tt.status, Input: tt.input},
			}, "")
			if header != tt.want {
				t.Fatalf("header = %q, want %q", header, tt.want)
			}
		})
	}
}

// The memory result body is Markdown built by tool, and the card renders it:
// the chrome the formatter writes — the path's code span, the mark on a matched
// term — is markup and is drawn, never shown as source.
//
// The quoted lines are the opposite. They are an exact slice of a memory file,
// so they are shown as the file spells them: a line that begins with "##" reads
// "##" here, because that is what a reader who opens the file will find. Once
// the card rendered them as Markdown instead, and a path holding
// "chatibs_claw_client" came out as "chatibsclawclient" — a quote of a line the
// file does not contain.
func TestRendererMemoryToolOutputRendersMarkdown(t *testing.T) {
	body, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    map[string]any{"queries": []any{"commit all changes"}},
		Output:   map[string]any{"output": `{"queries":["commit all changes"],"matches":[{"path":"MEMORY.md","match_line_number":99,"content":"## User preferences\n\n- Always commit all changes"}],"truncated":false}`},
	}, tool.DefaultMaxFormattedBody)

	frame := Frame{
		Kind:    FrameTool,
		Title:   "memories_search",
		StepID:  "call-1",
		Content: body,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "memories_search",
			Status:   "completed",
			Input:    map[string]any{"queries": []any{"commit all changes"}},
		},
	}
	plain := stripANSI(strings.Join(renderFrameLines(frame, 100, DiffThemeDark, 0), "\n"))

	// The body is the result and nothing else: the header already carries the
	// queries, so repeating them below would say the same thing twice.
	if strings.Contains(plain, "Memory matches") {
		t.Fatalf("memory search card repeated its header in the body:\n%s", plain)
	}
	if !strings.Contains(plain, "MEMORY.md") || !strings.Contains(plain, "line 99") {
		t.Fatalf("memory search card lost its match location:\n%s", plain)
	}
	// The quoted lines are the file's, character for character.
	for _, quoted := range []string{"> ## User preferences", "> - Always commit all changes"} {
		if !strings.Contains(plain, quoted) {
			t.Fatalf("memory search card did not quote %q verbatim:\n%s", quoted, plain)
		}
	}
	// The formatter's own markup is drawn, not shown, and the escapes that keep
	// the quoted text literal never reach the screen.
	for _, source := range []string{"**", "`MEMORY.md`", "\\#", "\\-", "\\_"} {
		if strings.Contains(plain, source) {
			t.Fatalf("memory search card shows raw Markdown %q:\n%s", source, plain)
		}
	}
}

// A memory search card shows every query it was given and the file it was
// scoped to, wrapping onto continuation rows rather than cutting the list
// short, and a search that matched nothing carries the same "(no output)"
// placeholder every other empty tool call shows.
//
// This card once clipped its queries at 60 columns and hid the scope entirely,
// so a search of a single stale file read as "memory holds nothing about any of
// this" — which is how an empty-looking memory store was misdiagnosed.
// A quoted line carries one marker however narrow the terminal is.
//
// "> " marks a line of the file. The rows a long line spills onto are the
// terminal's width showing, not lines of the quote, so a second marker on a
// wrapped row told the reader the file held a line it does not — here, a second
// line reading "nt".
func TestRendererQuotedMemoryLineKeepsOneMarkerWhenItWraps(t *testing.T) {
	body, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    map[string]any{"queries": []any{"chatibs_claw_client"}},
		Output: map[string]any{"output": `{"queries":["chatibs_claw_client"],"matches":[{"path":"MEMORY.md","match_line_number":24,` +
			`"content":"cwd: /Users/doudou/workspace/hundsun/guangfa/chatibsagent/chatibs_claw_client",` +
			`"matched_terms":["chatibs_claw_client"]}],"truncated":false}`},
	}, tool.DefaultMaxFormattedBody)

	plain := stripANSI(renderAssistantMarkdownWithWidth(body, 40, DiffThemeDark))
	quoted := 0
	for _, line := range strings.Split(plain, "\n") {
		if strings.Count(line, ">") > 1 {
			t.Fatalf("a row took more than one quote marker:\n%s", plain)
		}
		if strings.HasPrefix(line, "> ") {
			quoted++
		}
	}
	if quoted != 1 {
		t.Fatalf("quoted rows = %d, want the file's one line:\n%s", quoted, plain)
	}
	// The path is quoted as the file spells it, across the wrap.
	var unwrapped strings.Builder
	for _, line := range strings.Split(plain, "\n") {
		unwrapped.WriteString(strings.TrimLeft(strings.TrimPrefix(line, "> "), " "))
	}
	if !strings.Contains(unwrapped.String(), "chatibs_claw_client") {
		t.Fatalf("the wrapped path lost its underscores:\n%s", plain)
	}
}

// A list inside a quote is the same rule one level down: the bullet and the
// quote marker each belong to a line, and neither is repeated on the rows that
// line wraps onto.
func TestRendererQuotedListItemWrapsUnderItsBullet(t *testing.T) {
	plain := stripANSI(renderAssistantMarkdownWithWidth("> - one two three four five six seven eight nine ten", 24, DiffThemeDark))
	rows := strings.Split(plain, "\n")
	if len(rows) < 2 {
		t.Fatalf("expected the item to wrap:\n%s", plain)
	}
	if !strings.HasPrefix(rows[0], "> - ") {
		t.Fatalf("first row = %q, want the marker and the bullet:\n%s", rows[0], plain)
	}
	for _, row := range rows[1:] {
		if strings.Contains(row, ">") || strings.Contains(row, "- ") {
			t.Fatalf("a wrapped row repeated a marker: %q\n%s", row, plain)
		}
	}
}

func TestRendererMemorySearchHeaderShowsEveryQueryAndEmptyBodySaysNoOutput(t *testing.T) {
	queries := []string{"exit_plan_mode", "multiline editor", "shared layout", "hard wrapping", "soft wrapping", "wide runes", "click mapping"}
	anyQueries := make([]any, 0, len(queries))
	for _, query := range queries {
		anyQueries = append(anyQueries, query)
	}
	input := map[string]any{"queries": anyQueries, "path": "MEMORY.md", "match_mode": map[string]any{"type": "any"}}
	body, _ := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "memories_search",
		Input:    input,
		Output:   map[string]any{"output": `{"queries":["exit_plan_mode"],"path":"MEMORY.md","matches":null,"truncated":false}`},
	}, tool.DefaultMaxFormattedBody)
	if body != "" {
		t.Fatalf("a search without matches must produce no body, got %q", body)
	}

	plain := stripANSI(strings.Join(renderFrameLines(Frame{
		Kind:     FrameTool,
		Title:    "memories_search",
		StepID:   "call-1",
		Content:  body,
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "memories_search", Status: "completed", Input: input},
	}, 100, DiffThemeDark, 0), "\n"))

	// The header wraps, so a query can straddle two rows. Unwrap before looking
	// for it: the point is that nothing was dropped, not where the rows break.
	unwrapped := ""
	for _, line := range strings.Split(plain, "\n") {
		unwrapped += " " + strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "●│└ "))
	}
	unwrapped = strings.Join(strings.Fields(unwrapped), " ")
	for _, query := range queries {
		if !strings.Contains(unwrapped, query) {
			t.Fatalf("memory search header dropped query %q:\n%s", query, plain)
		}
	}
	if strings.Contains(plain, "\u2026") || strings.Contains(plain, "...") {
		t.Fatalf("memory search header truncated its queries instead of wrapping:\n%s", plain)
	}
	if !strings.Contains(unwrapped, "in MEMORY.md") {
		t.Fatalf("memory search header does not say it was scoped to MEMORY.md:\n%s", plain)
	}
	if !strings.Contains(plain, "(no output)") {
		t.Fatalf("an empty memory search must show the shared empty-output placeholder:\n%s", plain)
	}
}

// The mark on a matched term stays visible when the matched line is itself
// Markdown.
//
// Memory files are full of headings, and a search hits them: a line beginning
// with "#" renders as a heading, in bold, and a bold mark inside it vanishes
// into the style the heading already had. The mark is a code span, which
// carries its own colour and survives every block a memory line can be.
func TestRendererMemorySearchMarkStaysVisibleInsideAHeading(t *testing.T) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	input := map[string]any{"queries": []any{"审批覆盖层"}}
	body, _ := cardBodyForTest(tool.StepEvent{
		Kind: tool.StepKindToolCompleted, ToolName: "memories_search", Input: input,
		Output: map[string]any{"output": map[string]any{
			"queries": []any{"审批覆盖层"}, "truncated": false,
			"matches": []any{map[string]any{
				"path": "MEMORY.md", "match_line_number": float64(1),
				"content":         "# Task Group: TUI 审批交互",
				"matched_queries": []any{"审批覆盖层"}, "matched_terms": []any{"审批"},
			}},
		}},
	}, tool.DefaultMaxFormattedBody)
	if !strings.Contains(body, "**审批**") {
		t.Fatalf("the matched term must be marked with strong emphasis: %q", body)
	}

	rendered := renderAssistantMarkdownWithWidth(body, 80, DiffThemeDark)
	marked := ""
	for _, line := range strings.Split(rendered, "\n") {
		if strings.Contains(line, "Task Group") {
			marked = line
		}
	}
	if marked == "" {
		t.Fatalf("matched line missing from the rendered body:\n%s", stripANSI(rendered))
	}
	term := strings.Index(marked, "审批")
	if term < 0 {
		t.Fatalf("matched term missing: %q", marked)
	}
	// A style sequence of its own has to open immediately before the term.
	// Without one the term is rendered in whatever style the heading set, which
	// is the failure this pins.
	opener := strings.LastIndex(marked[:term], "\x1b[")
	if opener < 0 || strings.Contains(marked[opener:term], "审批") {
		t.Fatalf("no style opens at the matched term: %q", marked)
	}
	// Colour tells the mark apart from the heading, which is only bold; bold
	// tells it apart from the code spans memory files are full of, which are
	// only coloured. It needs both to be a mark wherever the line lands.
	style := marked[opener:term]
	if !strings.Contains(style, markedSpanColor) {
		t.Fatalf("the matched term must carry the mark colour, got %q", marked)
	}
	// The heading around it is bold and uncoloured, and the code spans a memory
	// line is full of are coloured and not bold, so the mark has to be both.
	if !strings.Contains(style, "1;") && !strings.Contains(style, "[1m") {
		t.Fatalf("the matched term must also be bold, got %q", marked)
	}
	if strings.Contains(stripANSI(marked), "\\") {
		t.Fatalf("no escape character may reach the screen: %q", stripANSI(marked))
	}
}

func TestRendererMemoryToolOutputNeverShowsTransportJSON(t *testing.T) {
	raw := `{"path":"MEMORY.md","start_line_number":80,"content":"### keywords\n","truncated":false}`
	frame := Frame{
		Kind:     FrameTool,
		Title:    "memories_read",
		StepID:   "call-1",
		Content:  raw,
		Final:    true,
		ToolMeta: tool.ToolMeta{ToolName: "memories_read", Status: "completed", Input: map[string]any{"path": "MEMORY.md"}},
	}
	plain := stripANSI(strings.Join(renderFrameLines(frame, 100, DiffThemeDark, 0), "\n"))
	if strings.Contains(plain, `"start_line_number"`) || strings.Contains(plain, `"truncated"`) {
		t.Fatalf("memory card leaked transport JSON:\n%s", plain)
	}
	if !strings.Contains(plain, "could not be displayed") {
		t.Fatalf("unformatted memory payload should degrade to a neutral line:\n%s", plain)
	}
}

func TestToolDisplayHeaderShellCommandAppearsOnce(t *testing.T) {
	tests := []struct {
		name    string
		command string
		input   map[string]any
		summary string
		content string
		want    string
	}{
		{
			name:    "command from input",
			command: "echo done",
			input:   map[string]any{"command": "echo done"},
			summary: "ran echo done",
			want:    "Ran echo done",
		},
		{
			name:    "command from summary",
			command: "pwd",
			summary: "ran pwd",
			want:    "Ran pwd",
		},
		{
			name:    "command omits exit status from summary",
			command: "false",
			input:   map[string]any{"command": "false"},
			summary: "ran false exit 1",
			want:    "Ran false",
		},
		{
			name:    "command omits exit status from content",
			command: "echo done",
			input:   map[string]any{"command": "echo done"},
			summary: "ran echo done",
			content: `{"stdout":"done\n","stderr":"","exit_code":0}`,
			want:    "Ran echo done",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := ToolDisplayHeader(Frame{
				Kind:    FrameTool,
				Title:   "shell",
				Final:   true,
				Summary: tt.summary,
				Content: tt.content,
				ToolMeta: tool.ToolMeta{
					ToolName: "shell",
					Status:   "completed",
					Input:    tt.input,
				},
			}, "")
			if header != tt.want {
				t.Fatalf("header = %q, want %q", header, tt.want)
			}
			if count := strings.Count(header, tt.command); count != 1 {
				t.Fatalf("command %q appears %d times in header %q, want once", tt.command, count, header)
			}
		})
	}
}

func TestToolDisplayHeaderShellIgnoresNonExitSummaryDetail(t *testing.T) {
	header := ToolDisplayHeader(Frame{
		Kind:    FrameTool,
		Title:   "shell",
		Final:   true,
		Summary: "ran git diff 122.2 KB",
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "completed",
			Input:    map[string]any{"command": "git diff"},
		},
	}, "")
	if header != "Ran git diff" {
		t.Fatalf("header = %q, want %q", header, "Ran git diff")
	}
}

func TestToolDisplayHeaderOmitsOutputDerivedSuffixes(t *testing.T) {
	tests := []struct {
		name           string
		frame          Frame
		cwd            string
		wantContains   []string
		wantNotContain []string
	}{
		{
			name: "read_file line range",
			frame: Frame{
				Kind:     FrameTool,
				Title:    "read_file",
				Final:    true,
				Duration: 1500 * time.Millisecond,
				Content:  `{"offset":999,"limit":1}`,
				ToolMeta: tool.ToolMeta{
					ToolName: "read_file",
					Status:   "completed",
					Input: map[string]any{
						"file_path": "/repo/hello.go",
						"offset":    float64(0),
						"limit":     float64(27),
					},
				},
			},
			wantContains:   []string{"Read /repo/hello.go lines 1-27 1.5s"},
			wantNotContain: []string{"lines 1000-1000"},
		},
		{
			name: "web_fetch long URL",
			frame: Frame{
				Kind:    FrameTool,
				Title:   "web_fetch",
				Final:   true,
				Content: "output:\n\n```json\n{\"bytes\":2048}\n```",
				ToolMeta: tool.ToolMeta{
					ToolName: "web_fetch",
					Status:   "completed",
					Input:    map[string]any{"url": "https://raw.githubusercontent.com/erlang/otp/main/lib/erlang/src/erlang_long_example_file_name.rs"},
				},
			},
			wantContains:   []string{"Fetched", "https://raw.githubusercontent.com/erlang/otp/main/lib/erlang/src/erlang_long_example_file_name.rs"},
			wantNotContain: []string{"2048", "2.0 KB", "…"},
		},
		{
			name: "web_fetch size",
			frame: Frame{
				Kind:    FrameTool,
				Title:   "web_fetch",
				Final:   true,
				Content: "output:\n\n```json\n{\"bytes\":2048}\n```",
				ToolMeta: tool.ToolMeta{
					ToolName: "web_fetch",
					Status:   "completed",
					Input:    map[string]any{"url": "https://example.com/very/long/path"},
				},
			},
			wantContains:   []string{"Fetched", "https://example.com/very/long/path"},
			wantNotContain: []string{"2048", "2.0 KB"},
		},
		{
			name: "web_search count",
			frame: Frame{
				Kind:    FrameTool,
				Title:   "web_search",
				Final:   true,
				Content: `{"count":5}`,
				ToolMeta: tool.ToolMeta{
					ToolName: "web_search",
					Status:   "completed",
					Input:    map[string]any{"query": "tui replay"},
				},
			},
			wantContains:   []string{"Searched", "tui replay"},
			wantNotContain: []string{"5 results"},
		},
		{
			name: "edit_file diff stats",
			frame: Frame{
				Kind:    FrameTool,
				Title:   "edit_file",
				Final:   true,
				Content: "turn diff: `/repo/edit.go` (+2/-1)\n\n```diff\n--- /repo/edit.go:before\n+++ /repo/edit.go:after\n@@ -1 +1,2 @@\n-old\n+new\n+more\n```",
				ToolMeta: tool.ToolMeta{
					ToolName: "edit_file",
					Status:   "completed",
					Input:    map[string]any{"file_path": "/repo/edit.go"},
				},
			},
			wantContains:   []string{"Edited /repo/edit.go"},
			wantNotContain: []string{"(+", "−", "no changes"},
		},
		{
			name: "write_file diff stats",
			frame: Frame{
				Kind:    FrameTool,
				Title:   "write_file",
				Final:   true,
				Content: "turn diff: `/repo/new.go` (+3/-0)\n\n```diff\n--- /repo/new.go:before\n+++ /repo/new.go:after\n@@ -0,0 +1,3 @@\n+one\n+two\n+three\n```",
				ToolMeta: tool.ToolMeta{
					ToolName: "write_file",
					Status:   "completed",
					Input:    map[string]any{"file_path": "/repo/new.go"},
				},
			},
			wantContains:   []string{"Created /repo/new.go"},
			wantNotContain: []string{"(+", "−"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := ToolDisplayHeader(tt.frame, tt.cwd)
			for _, want := range tt.wantContains {
				if !strings.Contains(header, want) {
					t.Fatalf("header %q missing %q", header, want)
				}
			}
			for _, unwanted := range tt.wantNotContain {
				if strings.Contains(header, unwanted) {
					t.Fatalf("header %q unexpectedly contains %q", header, unwanted)
				}
			}
		})
	}
}

func TestWebSearchToolBodyFormatsLegacyJSONEnvelope(t *testing.T) {
	providerBody := `{"results":[{"title":"Terminal UX Guide","url":"https://example.com/tui","description":"Readable terminal interfaces."}]}`
	transportBytes, err := json.Marshal(map[string]any{
		"status":       200,
		"content_type": "application/json",
		"body":         providerBody,
		"limit":        5,
		"truncated":    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	eventBytes, err := json.Marshal(map[string]any{"output": string(transportBytes)})
	if err != nil {
		t.Fatal(err)
	}
	legacy := "output:\n\n```json\n" + string(eventBytes) + "\n```"
	frame := Frame{
		Kind:    FrameTool,
		Title:   "web_search",
		Final:   true,
		Content: legacy,
		ToolMeta: tool.ToolMeta{
			ToolName: "web_search",
			Status:   "completed",
			Input:    map[string]any{"query": "terminal UX"},
		},
	}

	body := summaryToolBody(frame, frame.Title)
	for _, want := range []string{"**1 search result**", "[Terminal UX Guide](https://example.com/tui)", "Readable terminal interfaces."} {
		if !strings.Contains(body, want) {
			t.Fatalf("formatted legacy body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "{") || strings.Contains(body, `"content_type"`) || strings.Contains(body, `"results"`) {
		t.Fatalf("legacy web search body exposed raw JSON:\n%s", body)
	}

	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "legacy replay", content: legacy},
		{name: "live markdown", content: body},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			liveFrame := frame
			liveFrame.Content = tc.content
			renderer.renderCompactFrame(liveFrame, "tool", "214")
			plain := stripANSI(out.String())
			flat := strings.Join(strings.Fields(plain), " ")
			for _, forbidden := range []string{"output:", "```json", `"content_type"`, `"results"`} {
				if strings.Contains(flat, forbidden) {
					t.Fatalf("rendered web search card exposed %q:\n%s", forbidden, plain)
				}
			}
			for _, want := range []string{"1 search result", "Terminal UX Guide", "Readable terminal interface"} {
				if !strings.Contains(flat, want) {
					t.Fatalf("rendered Markdown card missing %q:\n%s", want, plain)
				}
			}
		})
	}
}

func TestWebFetchToolBodyRendersOnlyFetchedMarkdown(t *testing.T) {
	transportBytes, err := json.Marshal(map[string]any{
		"status":       200,
		"content_type": "text/html; charset=utf-8",
		"body":         "# API reference\n\n- First parameter\n- Second parameter",
		"bytes":        2048,
		"final_url":    "https://example.com/api",
		"truncated":    false,
		"rule_content": "domain:example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	eventOutput := map[string]any{"output": string(transportBytes)}
	eventBytes, err := json.Marshal(eventOutput)
	if err != nil {
		t.Fatal(err)
	}
	liveBody, truncated := cardBodyForTest(tool.StepEvent{
		Kind:     tool.StepKindToolCompleted,
		ToolName: "web_fetch",
		Input:    map[string]any{"url": "https://example.com/api"},
		Output:   eventOutput,
	}, tool.DefaultMaxFormattedBody)
	if truncated {
		t.Fatal("unexpected truncation")
	}
	legacyBody := "output:\n\n```json\n" + string(eventBytes) + "\n```"

	for _, tc := range []struct {
		name    string
		content string
	}{
		{name: "legacy replay", content: legacyBody},
		{name: "live markdown", content: liveBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := Frame{
				Kind:    FrameTool,
				Title:   "web_fetch",
				Final:   true,
				Content: tc.content,
				ToolMeta: tool.ToolMeta{
					ToolName: "web_fetch",
					Status:   "completed",
					Input:    map[string]any{"url": "https://example.com/api"},
				},
			}
			if body := summaryToolBody(frame, frame.Title); body != liveBody {
				t.Fatalf("summary body = %q, want fetched Markdown %q", body, liveBody)
			}

			var out bytes.Buffer
			renderer := NewRenderer(&out, &out)
			renderer.renderCompactFrame(frame, "tool", "214")
			plain := stripANSI(out.String())
			flat := strings.Join(strings.Fields(plain), " ")
			for _, forbidden := range []string{"output:", "```json", `"content_type"`, `"rule_content"`, `"final_url"`, "# API reference"} {
				if strings.Contains(flat, forbidden) {
					t.Fatalf("rendered web fetch card exposed %q:\n%s", forbidden, plain)
				}
			}
			for _, want := range []string{"API reference", "First parameter", "Second parameter"} {
				if !strings.Contains(flat, want) {
					t.Fatalf("rendered Markdown card missing %q:\n%s", want, plain)
				}
			}
		})
	}
}

func TestToolDisplayHeaderIncludesDurationWithoutOutputSuffix(t *testing.T) {
	header := ToolDisplayHeader(Frame{
		Kind:     FrameTool,
		Title:    "shell",
		Final:    true,
		Duration: 1500 * time.Millisecond,
		Content:  `{"stdout":"ok","exit_code":0}`,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "completed",
			Input:    map[string]any{"command": "printf ok"},
		},
	}, "")
	if !strings.Contains(header, "1.5s") {
		t.Fatalf("header = %q, want duration suffix", header)
	}
}

// A tool this build has no words for — in practice a row another agent
// recorded — is named by what happened and by its own name: the head is a
// sentence a surface can word ("Called unknown_tool" / "已调用 SendMessage"),
// and the call's argument JSON never reaches it.
func TestToolDisplayHeaderUnknownToolIsNamedByItsOwnName(t *testing.T) {
	header := ToolDisplayHeader(Frame{
		Kind:    FrameTool,
		Title:   "unknown_tool",
		Final:   true,
		Summary: `ran unknown_tool {"path":"/repo/demo"} 42 bytes`,
		ToolMeta: tool.ToolMeta{
			ToolName:   "unknown_tool",
			Status:     "completed",
			Invocation: `unknown_tool {"path":"/repo/demo"}`,
		},
	}, "")
	if header != "Called unknown_tool" {
		t.Fatalf("header = %q", header)
	}
	if strings.Contains(header, "42 bytes") || strings.Contains(header, `{"path"`) {
		t.Fatalf("unknown tool header leaked call detail: %q", header)
	}
	// A call still running, and a call that failed, say so in the same words.
	running := ToolDisplayHeader(Frame{
		Kind: FrameTool, Title: "unknown_tool",
		ToolMeta: tool.ToolMeta{ToolName: "unknown_tool", Status: "running"},
	}, "")
	if running != "Calling unknown_tool" {
		t.Fatalf("running header = %q", running)
	}
	failed := ToolDisplayHeader(Frame{
		Kind: FrameTool, Title: "unknown_tool", Final: true,
		ToolMeta: tool.ToolMeta{ToolName: "unknown_tool", Status: "failed"},
	}, "")
	if failed != "Failed to call unknown_tool" {
		t.Fatalf("failed header = %q", failed)
	}
}

// TestRendererCanceledToolDisplaysCanceledAction verifies the toolDisplayParts
// override renders "Canceled" for a canceled shell tool instead of "Ran" or
// "Running".
func TestRendererCanceledToolDisplaysCanceledAction(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "shell",
		StepID: "call-cancel",
		Final:  true,
		ToolMeta: tool.ToolMeta{
			ToolName: "shell",
			Status:   "canceled",
			Input:    map[string]any{"command": "go test ./..."},
		},
		Summary: "awaiting approval go test ./...",
	})

	plain := stripANSI(out.String())
	if !strings.Contains(plain, "Canceled") {
		t.Fatalf("expected 'Canceled' action for canceled shell tool, got %q", plain)
	}
	if strings.Contains(plain, "Running") {
		t.Fatalf("canceled shell tool should not show 'Running', got %q", plain)
	}
	if !strings.Contains(plain, "go test ./...") {
		t.Fatalf("canceled shell tool should still show the command target, got %q", plain)
	}
}

// TestRendererRequestPermissionsHeaderStates verifies the request_permissions
// tool card renders distinct headers for completed, denied, and canceled
// outcomes now that the lifecycle is always user-visible.
func TestRendererRequestPermissionsHeaderStates(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"completed", "Requested permissions"},
		{"awaiting approval", "Requesting permissions"},
		{"denied", "Permission request denied"},
		{"canceled", "Permission request canceled"},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			var out bytes.Buffer
			r := NewRenderer(&out, &out)
			r.EnableViewportMode()
			t.Cleanup(r.DisableViewportMode)

			r.RenderFrame(Frame{
				Kind:   FrameTool,
				Title:  "request_permissions",
				StepID: "call-rp",
				Final:  true,
				ToolMeta: tool.ToolMeta{
					ToolName: "request_permissions",
					Status:   tc.status,
				},
				Summary: "request permissions",
			})

			plain := stripANSI(out.String())
			if !strings.Contains(plain, tc.want) {
				t.Fatalf("status=%q header missing %q, got %q", tc.status, tc.want, plain)
			}
		})
	}
}

// TestRendererReadFileHeaderShowsRoot verifies that a completed read_file
// header includes the requested file path so users can identify the target.
func TestRendererReadFileHeaderShowsRoot(t *testing.T) {
	cwd := "/home/user/project"
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.cwd = cwd
	r.EnableViewportMode()
	t.Cleanup(r.DisableViewportMode)

	r.RenderFrame(Frame{
		Kind:   FrameTool,
		Title:  "read_file",
		StepID: "call-read",
		Final:  true,
		ToolMeta: tool.ToolMeta{
			ToolName: "read_file",
			Status:   "completed",
			Input:    map[string]any{"file_path": "/other/dir/openapi.yaml"},
		},
		Content: `{"content":"openapi"}`,
	})

	plain := stripANSI(out.String())
	if !strings.Contains(plain, "Read") {
		t.Fatalf("expected read action in header, got %q", plain)
	}
	if !strings.Contains(plain, "openapi.yaml") {
		t.Fatalf("expected file path in header, got %q", plain)
	}
}

// TestRendererReadFileHeaderDoesNotTruncatePathUnderCwd verifies that a long
// file path under the cwd is shown in full (relative) in the tool header,
// not middle-truncated with "…/".
func TestRendererReadFileHeaderDoesNotTruncatePathUnderCwd(t *testing.T) {
	cwd := "/home/user/project"
	// Relative form exceeds the old 60-char truncation limit so the old code
	// would have reduced it to "…/jjjj/openapi.yaml".
	relPath := "aaaa/bbbb/cccc/dddd/eeee/ffff/gggg/hhhh/iiii/jjjj/openapi.yaml"
	filePath := cwd + "/" + relPath

	setForcedTermSize(200, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.cwd = cwd

	r.renderCompactFrame(Frame{
		Kind:   FrameTool,
		Title:  "read_file",
		StepID: "call-read",
		Final:  true,
		ToolMeta: tool.ToolMeta{
			ToolName: "read_file",
			Status:   "completed",
			Input:    map[string]any{"file_path": filePath},
		},
		Content: `{"line_start":1,"line_end":200}`,
	}, "tool", "214")

	plain := stripANSI(out.String())
	if !strings.Contains(plain, relPath) {
		t.Fatalf("expected full relative path %q in header, got %q", relPath, plain)
	}
	if strings.Contains(plain, "…/") {
		t.Fatalf("header must not truncate the file path, got %q", plain)
	}
}

// TestRendererReadFileHeaderDoesNotTruncatePathOutsideCwd verifies that a long
// file path outside the cwd is shown in full (absolute) in the tool header,
// not middle-truncated with "…/".
func TestRendererReadFileHeaderDoesNotTruncatePathOutsideCwd(t *testing.T) {
	cwd := "/home/user/project"
	filePath := "/other/workspace/aaaa/bbbb/cccc/dddd/eeee/ffff/gggg/hhhh/iiii/jjjj/openapi.yaml"

	setForcedTermSize(200, 0)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.cwd = cwd

	r.renderCompactFrame(Frame{
		Kind:   FrameTool,
		Title:  "read_file",
		StepID: "call-read2",
		Final:  true,
		ToolMeta: tool.ToolMeta{
			ToolName: "read_file",
			Status:   "completed",
			Input:    map[string]any{"file_path": filePath},
		},
		Content: `{"line_start":1,"line_end":200}`,
	}, "tool", "214")

	plain := stripANSI(out.String())
	if !strings.Contains(plain, filePath) {
		t.Fatalf("expected full absolute path %q in header, got %q", filePath, plain)
	}
	if strings.Contains(plain, "…/") {
		t.Fatalf("header must not truncate the file path, got %q", plain)
	}
}

func TestRendererUserInteractionShowsFriendlyAnswers(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	content := "output:\n\n```json\n" +
		`{"output":"{\"answers\":{\"补充说明\":{\"other\":\"保留旧会话展示能力\"},\"修改范围\":{\"selections\":[\"TUI\",\"回放兼容\"]},\"交付方式\":{\"selections\":[\"设计方案并开发实施\"]}}}"}` +
		"\n```"

	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "user_interaction",
		StepID:  "call-user-interaction",
		Final:   true,
		Content: content,
		ToolMeta: tool.ToolMeta{
			ToolName: "user_interaction",
			Status:   "completed",
			Input: map[string]any{"questions": []any{
				map[string]any{"header": "交付方式", "question": "这次改动怎么交付？"},
				map[string]any{"header": "修改范围", "question": "要动哪些范围？"},
				map[string]any{"header": "补充说明", "question": "还有要补充的吗？"},
			}},
		},
	}, "tool", "214")

	plain := stripANSI(out.String())
	// The header says only that the user was asked; the questions themselves —
	// in their own words, never their headers — are the body's business, paired
	// with their answers in the order asked.
	header, body, _ := strings.Cut(plain, "\n")
	if header != "● Asked user" {
		t.Fatalf("header = %q, want %q", header, "● Asked user")
	}
	wantOrder := []string{"这次改动怎么交付？", "→ 设计方案并开发实施", "要动哪些范围？", "→ TUI", "→ 回放兼容", "还有要补充的吗？", "→ 保留旧会话展示能力"}
	previous := -1
	for _, needle := range wantOrder {
		idx := strings.Index(body, needle)
		if idx < 0 {
			t.Fatalf("expected rendered card to contain %q, got %q", needle, plain)
		}
		if idx <= previous {
			t.Fatalf("expected %q after prior answer in %q", needle, plain)
		}
		previous = idx
	}
	// A question's header is a lookup key, not display copy, and neither is
	// the transport that carried the answers.
	for _, needle := range []string{"交付方式", "修改范围", "补充说明", "output:", "```json", `\"answers\"`, `\"selections\"`, `\"other\"`} {
		if strings.Contains(plain, needle) {
			t.Fatalf("rendered card must not contain %q: %q", needle, plain)
		}
	}
}

func TestRendererUserInteractionFullBodyAndFormattedReplay(t *testing.T) {
	t.Run("full body raw payload", func(t *testing.T) {
		var out bytes.Buffer
		r := NewRenderer(&out, &out)
		r.fullBodyMode = true
		r.renderCompactFrame(Frame{
			Kind:    FrameTool,
			Title:   "user_interaction",
			Final:   true,
			Content: `{"answers":{"范围":{"selections":["TUI"]}}}`,
			ToolMeta: tool.ToolMeta{
				ToolName: "user_interaction",
				Status:   "completed",
			},
		}, "tool", "214")
		plain := stripANSI(out.String())
		if !strings.Contains(plain, "范围") || !strings.Contains(plain, "→ TUI") {
			t.Fatalf("expected friendly answers in full-body card, got %q", plain)
		}
		if strings.Contains(plain, `"answers"`) || strings.Contains(plain, `"selections"`) {
			t.Fatalf("full-body card leaked raw JSON: %q", plain)
		}
	})

	t.Run("formatted notification body", func(t *testing.T) {
		const formatted = "交付方式\n  → 设计方案并开发实施"
		got := formatToolContentWithInput("user_interaction", formatted, "", nil)
		if got != formatted {
			t.Fatalf("formatted body changed from %q to %q", formatted, got)
		}
	})
}

func TestRendererUserInteractionReplaySortsAnswersWithoutInput(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "user_interaction",
		Final:   true,
		Content: `{"answers":{"Zulu":{"selections":["last"]},"alpha":{"other":"first"}}}`,
		ToolMeta: tool.ToolMeta{
			ToolName: "user_interaction",
			Status:   "completed",
		},
	}, "tool", "214")
	plain := stripANSI(out.String())
	alpha := strings.Index(plain, "alpha")
	zulu := strings.Index(plain, "Zulu")
	if alpha < 0 || zulu < 0 || alpha >= zulu {
		t.Fatalf("expected stable header order without input metadata, got %q", plain)
	}
}

func TestRendererExitPlanModeShowsMessage(t *testing.T) {
	cwd := "/home/user/project"

	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.cwd = cwd

	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "exit_plan_mode",
		StepID:  "call-exit",
		Final:   true,
		Content: "Exited plan mode. You can now make edits, run tools, and take actions. The plan file is available for reference if needed.",
		Summary: "ran exit_plan_mode",
		ToolMeta: tool.ToolMeta{
			ToolName: "exit_plan_mode",
			Status:   "completed",
		},
	}, "tool", "70")

	plain := stripANSI(out.String())
	// The confirmation message must appear in the output area (under └).
	if !strings.Contains(plain, "Exited plan mode. You can now make edits") {
		t.Fatalf("expected confirmation message in output, got %q", plain)
	}
	// Must NOT show the old "output:" label or raw JSON.
	if strings.Contains(plain, "output:") {
		t.Fatalf("must not show 'output:' label, got %q", plain)
	}
	// The header must NOT redundantly repeat the tool name.
	if strings.Contains(plain, "Exited plan mode exit_plan_mode") {
		t.Fatalf("header must not repeat tool name, got %q", plain)
	}
}

func TestRendererMemoryNoteUsesSemanticHeaderAndMarkdownBody(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	note := "## User preference\n\n- Prefer **concise** updates."

	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "memories_add_ad_hoc_note",
		Content: note,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "memories_add_ad_hoc_note",
			Status:   "completed",
			Input: map[string]any{
				"filename": "user-profile.md",
				"note":     note,
			},
		},
	}, "tool", "214")

	plain := stripANSI(out.String())
	if !strings.Contains(plain, "Saved memory note extensions/ad_hoc/notes/user-profile.md") {
		t.Fatalf("expected semantic completed header, got %q", plain)
	}
	if !strings.Contains(plain, "User preference") || !strings.Contains(plain, "Prefer concise updates.") {
		t.Fatalf("expected rendered note Markdown, got %q", plain)
	}
	for _, raw := range []string{"## User preference", `"filename"`, `"note"`, "Memory note saved."} {
		if strings.Contains(plain, raw) {
			t.Fatalf("rendered card leaks raw transport text %q: %q", raw, plain)
		}
	}
}

func TestRendererUsableModelsCardRendersMarkdownRoster(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	roster := `{"models":[` +
		`{"id":"llm_a","provider":"zhipuai","model":"glm-5.3","current":true,"efforts":["low","medium","high"],"default_effort":"medium"},` +
		`{"id":"llm_b","provider":"qodercn","model":"DeepSeek-Flash","handed_off":true}` +
		`]}`
	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "list_usable_models",
		Content: roster,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "list_usable_models",
			Status:   "completed",
		},
	}, "tool", "214")
	plain := stripANSI(out.String())
	for _, want := range []string{"zhipuai", "glm-5.3", "DeepSeek-Flash", "thinking: low, medium, high", "default medium", "current", "handed off", "└"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in rendered card, got %q", want, plain)
		}
	}
	for _, leak := range []string{"Models:", "Id:", "llm_a", "llm_b", "endpoint", `"models"`, "{", "```", "Provider:"} {
		if strings.Contains(plain, leak) {
			t.Fatalf("rendered card exposed %q:\n%s", leak, plain)
		}
	}

	// The live card's output envelope renders line-for-line the same as the
	// replayed row's bare JSON.
	var liveOut bytes.Buffer
	live := NewRenderer(&liveOut, &liveOut)
	envelope := "output:\n\n```json\n{\"output\":" + strconv.Quote(roster) + "}\n```"
	live.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "list_usable_models",
		Content: envelope,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "list_usable_models",
			Status:   "completed",
		},
	}, "tool", "214")
	if plain != stripANSI(liveOut.String()) {
		t.Fatalf("live and replayed cards differ:\nlive:\n%s\nreplayed:\n%s", stripANSI(liveOut.String()), plain)
	}

	// An empty roster carries its note, not the JSON or the old "Models:" label.
	var emptyOut bytes.Buffer
	empty := NewRenderer(&emptyOut, &emptyOut)
	empty.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "list_usable_models",
		Content: `{"models":[],"note":"No model is allowed for subagents you pick. Omit model to run on the conversation's model."}`,
		Final:   true,
		ToolMeta: tool.ToolMeta{
			ToolName: "list_usable_models",
			Status:   "completed",
		},
	}, "tool", "214")
	emptyPlain := stripANSI(emptyOut.String())
	// The card wraps the note at its content width; collapse that wrapping so
	// the assertion checks the note's words, not the wrap points.
	flat := strings.Join(strings.Fields(emptyPlain), " ")
	note := "No model is allowed for subagents you pick. Omit model to run on the conversation's model."
	if !strings.Contains(flat, strings.Join(strings.Fields(note), " ")) {
		t.Fatalf("expected the empty-roster note, got %q", emptyPlain)
	}
	if strings.Contains(emptyPlain, "Models:") {
		t.Fatalf("empty roster must not show the old label: %q", emptyPlain)
	}
}

func TestUsableModelsPreviewUsesRenderedBody(t *testing.T) {
	if !toolPreviewUsesRenderedBody(Frame{Kind: FrameTool, Title: "list_usable_models"}) {
		t.Fatal("toolPreviewUsesRenderedBody(list_usable_models tool) = false, want true")
	}
	if toolPreviewUsesRenderedBody(Frame{Kind: FrameAssistant, Title: "list_usable_models"}) {
		t.Fatal("toolPreviewUsesRenderedBody(assistant frame titled list_usable_models) = true, want false")
	}
}

func TestMemoryNoteToolDisplayPartsAreTruthfulForTerminalStates(t *testing.T) {
	for _, tc := range []struct {
		status string
		want   string
	}{
		{status: "running", want: "Saving memory note"},
		{status: "failed", want: "Failed to save memory note"},
		{status: "denied", want: "Memory note save denied"},
		{status: "canceled", want: "Memory note save canceled"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := Frame{Kind: FrameTool, Title: "memories_add_ad_hoc_note", ToolMeta: tool.ToolMeta{
				Status: tc.status,
				Input:  map[string]any{"filename": "user-profile.md"},
			}}
			action, target, _ := toolDisplayParts(f, "", "")
			if action != tc.want || target != "user-profile.md" {
				t.Fatalf("display=(%q, %q) want=(%q, %q)", action, target, tc.want, "user-profile.md")
			}
		})
	}
}

func TestRendererNoOpEditCompletionShowsNoOutput(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)

	r.renderCompactFrame(Frame{
		Kind:     FrameTool,
		Title:    "edit_file",
		StepID:   "call-edit-noop",
		Final:    true,
		Content:  "",
		Summary:  "ran edit /repo/demo.go demo.go",
		FilePath: "/repo/demo.go",
		ToolMeta: tool.ToolMeta{
			ToolName:   "edit_file",
			Status:     "completed",
			Invocation: "edit /repo/demo.go",
			Input:      map[string]any{"file_path": "/repo/demo.go"},
		},
	}, "tool", "214")

	plain := stripANSI(out.String())
	if !strings.Contains(plain, "Edited /repo/demo.go") {
		t.Fatalf("expected completed edit header, got %q", plain)
	}
	if !strings.Contains(plain, "(no output)") {
		t.Fatalf("expected empty-output placeholder, got %q", plain)
	}
	if strings.Contains(plain, "turn diff:") || strings.Contains(plain, "(+0/-0)") {
		t.Fatalf("no-op edit must not expose raw turn diff text: %q", plain)
	}
}

func TestRendererEnterPlanModeHeaderNoRedundantToolName(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)

	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "enter_plan_mode",
		StepID:  "call-enter",
		Final:   true,
		Content: "",
		Summary: "ran enter_plan_mode",
		ToolMeta: tool.ToolMeta{
			ToolName: "enter_plan_mode",
			Status:   "completed",
		},
	}, "tool", "39")

	plain := stripANSI(out.String())
	// Header should show the action text without the redundant tool name.
	if !strings.Contains(plain, "Entered plan mode") {
		t.Fatalf("expected 'Entered plan mode' in header, got %q", plain)
	}
	if strings.Contains(plain, "Entered plan mode enter_plan_mode") {
		t.Fatalf("header must not repeat tool name, got %q", plain)
	}
}

func TestRendererEnterPlanModeShowsReasonNotRawJSON(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.cwd = "/home/user/project"

	// Live completions are formatted as an outer output envelope whose string
	// value holds the enter_plan_mode response JSON.
	content := `output:

` + "```json\n" + `{"output":"{\"mode\":\"plan\",\"reason\":\"Need to plan implementation steps\",\"next_steps\":\"Explore the codebase, then create a plan.\"}"}` + "\n```"

	r.renderCompactFrame(Frame{
		Kind:    FrameTool,
		Title:   "enter_plan_mode",
		StepID:  "call-enter",
		Final:   true,
		Content: content,
		Summary: "ran enter_plan_mode",
		ToolMeta: tool.ToolMeta{
			ToolName: "enter_plan_mode",
			Status:   "completed",
		},
	}, "tool", "39")

	plain := stripANSI(out.String())
	// Should show the reason text.
	if !strings.Contains(plain, "Need to plan implementation steps") {
		t.Fatalf("expected reason text in output, got %q", plain)
	}
	// The completion's output region intentionally omits next_steps; entering
	// plan mode itself establishes those instructions for the following turn.
	if strings.Contains(plain, "Explore the codebase, then create a plan.") {
		t.Fatalf("must not show next steps text in output, got %q", plain)
	}
	// Must NOT show the "output:" label.
	if strings.Contains(plain, "output:") {
		t.Fatalf("must not show 'output:' label, got %q", plain)
	}
	// Must NOT show raw JSON fence.
	if strings.Contains(plain, "```json") {
		t.Fatalf("must not show raw JSON fence, got %q", plain)
	}
	// Must NOT show the JSON object structure.
	if strings.Contains(plain, `{"reason"`) {
		t.Fatalf("must not show raw JSON object, got %q", plain)
	}
}

func TestWrapCardLineIndexFillsTheLineWithAWordWiderThanIt(t *testing.T) {
	longPath := "/Users/doudou/.forebrain/workspace/plans/forebrain/simplify-openclaw-event-forwarding.md"
	header := "○ Created " + longPath + " (+96 −0)"
	maxWidth := 40

	idx := wrapCardLineIndex(header, maxWidth)
	if idx >= len(header) {
		t.Fatalf("expected wrapCardLineIndex to break within the line, got full length %d", idx)
	}
	firstSegment := header[:idx]
	firstWidth := runewidth.StringWidth(firstSegment)
	if firstWidth > maxWidth {
		t.Fatalf("first segment width %d exceeds maxWidth %d: %q", firstWidth, maxWidth, firstSegment)
	}
	if firstWidth != maxWidth {
		t.Fatalf("expected first segment to use all %d columns, got width %d: %q", maxWidth, firstWidth, firstSegment)
	}
	if !strings.Contains(firstSegment, "/Users/") {
		t.Fatalf("expected first segment to include the long path instead of stopping at the previous space: %q", firstSegment)
	}
}

func TestWrapCardLineIndexHardBreaksALineWithNoWordBoundary(t *testing.T) {
	// A line with no word boundary at all can only be broken inside itself.
	text := strings.Repeat("a", 100)
	maxWidth := 20

	idx := wrapCardLineIndex(text, maxWidth)
	if idx >= len(text) {
		t.Fatalf("expected wrapCardLineIndex to break within the line")
	}
	firstSegment := text[:idx]
	firstWidth := runewidth.StringWidth(firstSegment)
	if firstWidth > maxWidth {
		t.Fatalf("first segment width %d exceeds maxWidth %d: %q", firstWidth, maxWidth, firstSegment)
	}
	// It fills the line: 20 'a's.
	if firstWidth != 20 {
		t.Fatalf("expected first segment width 20, got %d: %q", firstWidth, firstSegment)
	}
}

func TestWrapCardLineIndexUsesAvailableColumnsAcrossWords(t *testing.T) {
	text := "hello world foo bar baz"
	maxWidth := 15

	idx := wrapCardLineIndex(text, maxWidth)
	if idx >= len(text) {
		t.Fatalf("expected wrapCardLineIndex to break within the line")
	}
	firstSegment := text[:idx]
	firstWidth := runewidth.StringWidth(firstSegment)
	if firstWidth > maxWidth {
		t.Fatalf("first segment width %d exceeds maxWidth %d: %q", firstWidth, maxWidth, firstSegment)
	}
	if firstSegment != "hello world foo" {
		t.Fatalf("expected the break at the last space that fits, got segment: %q", firstSegment)
	}
}

func TestWrapCardLineIndexBreaksBetweenCJKCharacters(t *testing.T) {
	// CJK characters are 2 display cells wide; should break correctly.
	text := "这是一个很长的中文字符串测试软换行功能"
	maxWidth := 10

	idx := wrapCardLineIndex(text, maxWidth)
	if idx >= len(text) {
		t.Fatalf("expected wrapCardLineIndex to break within the CJK string")
	}
	firstSegment := text[:idx]
	firstWidth := runewidth.StringWidth(firstSegment)
	if firstWidth > maxWidth {
		t.Fatalf("first segment width %d exceeds maxWidth %d: %q", firstWidth, maxWidth, firstSegment)
	}
	// Each CJK char is 2 wide, so with maxWidth=10 we should get 5 chars.
	if firstWidth != 10 {
		t.Fatalf("expected first segment width 10 (5 CJK chars), got %d: %q", firstWidth, firstSegment)
	}
}

// A word that fits on a line is never split across two: it moves to the next
// line whole. Character packing used to leave "Approv" at the end of one row
// and "al" at the start of the next.
func TestWrapCardLineKeepsAWordThatFitsWhole(t *testing.T) {
	text := "Waiting for your Approval before the plan is carried out"
	for width := 10; width <= len(text); width++ {
		lines := wrapCardLine(text, width)
		if got := strings.Join(lines, " "); got != text {
			t.Fatalf("width %d: lines %q do not rejoin into the text at spaces", width, lines)
		}
		for _, line := range lines {
			if displayLineWidth(line) > width {
				t.Fatalf("width %d: line %q is wider than the width", width, line)
			}
		}
	}
}

// A hyphen inside a word is a place a line may end, so a hyphenated word that
// straddles the edge breaks after its hyphen, not inside one of its parts.
func TestWrapCardLineBreaksAfterAHyphenInsideAWord(t *testing.T) {
	lines := wrapCardLine("the module cache is mounted read-only today", 35)
	want := []string{"the module cache is mounted read-", "only today"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}

// Chinese breaks between characters, but punctuation that closes a phrase
// never begins a line: it stays with the character it follows.
func TestWrapCardLineKeepsClosingPunctuationOffTheStartOfALine(t *testing.T) {
	lines := wrapCardLine("这是第一句，这是第二句。", 10)
	want := []string{"这是第一", "句，这是第", "二句。"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", lines, want)
	}
}

func TestWrapCardLineBreaksLongWordAcrossMultipleLines(t *testing.T) {
	// A path wider than the line is broken inside itself, starting where it
	// stands after the short words before it.
	longPath := "/Users/doudou/.forebrain/workspace/plans/forebrain/simplify-openclaw-event-forwarding.md"
	header := "○ Created " + longPath + " (+96 −0)"
	maxWidth := 40

	lines := wrapCardLine(header, maxWidth)
	if len(lines) <= 1 {
		t.Fatalf("expected multiple lines after wrapping, got %d", len(lines))
	}
	firstWidth := runewidth.StringWidth(lines[0])
	if firstWidth > maxWidth {
		t.Fatalf("first line width %d exceeds maxWidth %d: %q", firstWidth, maxWidth, lines[0])
	}
	// All lines should fit within maxWidth.
	for i, line := range lines {
		w := runewidth.StringWidth(line)
		if w > maxWidth {
			t.Fatalf("line %d width %d exceeds maxWidth %d: %q", i, w, maxWidth, line)
		}
	}
	// The first line should contain the initial text before the long path.
	if !strings.HasPrefix(lines[0], "○ Created") {
		t.Fatalf("first line should start with '○ Created', got: %q", lines[0])
	}
}

func TestWrapToolDisplayLineWidthPreservesWordBoundaries(t *testing.T) {
	line := "Ran gofmt -w internal/clifacade/chat_session.go internal/clifacade/chat_surface.go internal/clifacade/tool_step_notify.go internal/clifacade/chat_surface_test.go internal/clifacade/chat_session_slash_handlers_test.go internal/surface/types.go internal/tui/run.go internal/tui/run_test.go && go test ./internal/clifacade ./internal/tui ./internal/surface"

	out := wrapToolDisplayLineWidth(line, "  │ ", 120)

	// Check that no ordinary words are broken across lines.
	if strings.Contains(out, "int\n") || strings.Contains(out, "ste\n") || strings.Contains(out, "p_not\n") {
		t.Errorf("wrapToolDisplayLineWidth broke words mid-character:\n%s", out)
	}

	assertWrappedToolDisplayLines(t, out, "  │ ", 120)

	// Check that all words from the original appear in the output (joined).
	outClean := strings.ReplaceAll(out, "\n  │ ", " ")
	outClean = strings.ReplaceAll(outClean, "\n", " ")
	for _, word := range strings.Fields(line) {
		if !strings.Contains(outClean, word) {
			t.Errorf("word %q missing from wrapped output", word)
		}
	}
}

func TestWrapToolDisplayLineWidthWrapsCJKAndLongTokens(t *testing.T) {
	const prefix = "  │ "
	longPath := "/Users/doudou/.forebrain/workspace/plans/forebrain/simplify-openclaw-event-forwarding.md"
	tests := []struct {
		name string
		line string
	}{
		{
			name: "Chinese",
			line: "完成工具调用后继续检查这个没有空格的中文摘要以确保软换行正确工作",
		},
		{
			name: "Mixed Chinese and English",
			line: "完成任务后检查tui工具完成状态以及长英文标识符ToolCompletionSummary",
		},
		{
			name: "Long path",
			line: "Created " + longPath,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := wrapToolDisplayLineWidth(tt.line, prefix, 48)
			if !strings.Contains(out, "\n") {
				t.Fatalf("expected wrapped output, got %q", out)
			}
			assertWrappedToolDisplayLines(t, out, prefix, 48)

			got := strings.ReplaceAll(out, "\n"+prefix, "")
			got = strings.ReplaceAll(got, "\n", "")
			want := strings.Join(strings.Fields(tt.line), "")
			if got != want {
				t.Fatalf("wrapped content changed: got %q, want %q", got, want)
			}
		})
	}
}

func TestWebFetchHeaderWrapsLongURLWithoutLoss(t *testing.T) {
	const prefix = "  │ "
	url := "https://raw.githubusercontent.com/erlang/otp/main/lib/erlang/src/erlang_long_example_file_name.rs"
	header := ToolDisplayHeader(Frame{
		Kind:  FrameTool,
		Title: "web_fetch",
		Final: true,
		ToolMeta: tool.ToolMeta{
			ToolName: "web_fetch",
			Status:   "completed",
			Input:    map[string]any{"url": url},
		},
	}, "")

	out := wrapToolDisplayLineWidth(header, prefix, 48)
	if !strings.Contains(out, "\n") {
		t.Fatalf("expected long URL header to wrap, got %q", out)
	}
	assertWrappedToolDisplayLines(t, out, prefix, 48)
	if strings.Contains(out, "…") {
		t.Fatalf("wrapped web_fetch header contains an ellipsis: %q", out)
	}

	got := strings.ReplaceAll(out, "\n"+prefix, "")
	got = strings.ReplaceAll(got, "\n", "")
	if !strings.Contains(got, url) {
		t.Fatalf("wrapped header lost URL characters: got %q, want %q", got, url)
	}
}

func TestWrapToolDisplayLineWidthPreservesANSIStyledContent(t *testing.T) {
	const prefix = "  │ "
	line := "\x1b[38;5;214m完成工具调用\x1b[0m \x1b[2mwith-an-uninterrupted-English-token-that-needs-wrapping\x1b[0m"

	out := wrapToolDisplayLineWidth(line, prefix, 48)
	assertWrappedToolDisplayLines(t, out, prefix, 48)

	got := strings.ReplaceAll(out, "\n"+prefix, "")
	got = strings.ReplaceAll(got, "\n", "")
	gotPlain := strings.Join(strings.Fields(stripANSI(got)), "")
	wantPlain := strings.Join(strings.Fields(stripANSI(line)), "")
	if gotPlain != wantPlain {
		t.Fatalf("ANSI-wrapped content changed: got %q, want %q", gotPlain, wantPlain)
	}
	if !strings.Contains(out, "\x1b[38;5;214m") || !strings.Contains(out, "\x1b[0m") {
		t.Fatalf("ANSI styling was not preserved: %q", out)
	}
}

// TestFoldedMultiLineToolHeaderKeepsEveryRowColoured drives a shell header
// that wraps onto several rows through the real fold path and pins what the
// viewport painter relies on: every continuation row keeps its prefix, opens
// the header foreground before any visible rune, and ends back in the default
// SGR state. The old wrapper left the opener on the first row only, so a row
// the damage painter redrew on its own came back terminal-white.
func TestFoldedMultiLineToolHeaderKeepsEveryRowColoured(t *testing.T) {
	forceColorProfile(t)
	r := newComposerRenderer(t, 100, 40)
	r.RenderFrame(Frame{Kind: FrameTool, Title: "shell", Content: "ok", Final: true,
		ToolMeta: tool.ToolMeta{Input: map[string]any{"command": longShellCommand}}})

	r.mu.Lock()
	defer r.mu.Unlock()
	// Leading header rows: the marker row plus every "  │ " continuation, up
	// to the "  └ " body marker.
	var headerRows []string
	for _, row := range r.vpPainted {
		plain := stripANSI(row)
		if strings.TrimSpace(plain) == "" || (!strings.HasPrefix(plain, "  │ ") && len(headerRows) > 0) {
			break
		}
		headerRows = append(headerRows, row)
	}
	if len(headerRows) < 3 {
		t.Fatalf("expected the header to wrap onto at least 3 rows, got %d: %q",
			len(headerRows), headerRows)
	}
	// The width/prefix budget is about the visible layout: normalisation
	// opens the carry before the prefix (zero-width), so assert on plain text.
	plainRows := make([]string, len(headerRows))
	for i, row := range headerRows {
		plainRows[i] = stripANSI(row)
	}
	assertWrappedToolDisplayLines(t, strings.Join(plainRows, "\n"), "  │ ", 100)
	for i, row := range headerRows {
		plain := plainRows[i]
		if i > 0 && !strings.HasPrefix(plain, "  │ ") {
			t.Fatalf("continuation row %d lost its prefix: %q", i, row)
		}
		if !opensSGRBeforeVisibleText(row) {
			t.Fatalf("row %d draws visible text before any SGR opener, so repainting it alone loses the header colour: %q", i, row)
		}
		if state := sgrStateAfter(row); state != "" {
			t.Fatalf("row %d leaves SGR %q in effect: %q", i, state, row)
		}
	}
}

// TestToolCardRuleIsDrawnInTheHeaderColour pins the card's left rule — the "│"
// a wrapped header continues under and the "└" its body opens on — to the
// header's colour on every row, with the text beside it unchanged. A heredoc
// command makes every one of its lines its own styled segment, so some cuts
// land on a segment boundary: the gutter used to take whatever style was open
// at the cut, drawing those rows' "│" terminal-white and the others in the
// header colour, and the "└" took the output's grey.
func TestToolCardRuleIsDrawnInTheHeaderColour(t *testing.T) {
	forceColorProfile(t)
	command := "cd /Users/someone/workspace/project && python3 - <<'PY'\nimport re\n" +
		"src=open('pkg/tui/setup.go',encoding='utf-8').read()\ni=src.index('func x')\n" +
		"j=src.index('\\n}\\n', i)\nbody=src[i:j]\nfor m in re.finditer(r'Hint: \"([^\"]+)\"', body):\n" +
		"    print(m.group(1))\nprint(\"--- labels (top-level) ---\")\n" +
		"for m in re.finditer(r'^\\t+Label: \"([^\"]+)\"', body, re.M):\n    print(\"GROUP:\", m.group(1))\nPY"
	var long strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&long, "Label: thing %d\n", i)
	}
	cases := []struct {
		name     string
		status   string
		output   string
		expanded bool
		header   string
	}{
		{"folded", "completed", long.String(), false, "38;5;214"},
		{"expanded", "completed", long.String(), true, "38;5;214"},
		{"short", "completed", "Label: one\n", false, "38;5;214"},
		{"failed", "failed", "exit status 1\n", false, "38;5;203"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vm := viewModel{}
			vm.append(Frame{Kind: FrameTool, Title: "shell", Content: tc.output, Final: true, StepID: "s1",
				ToolMeta: tool.ToolMeta{ToolName: "shell", Status: tc.status, Input: map[string]any{"command": command}}})
			vm.blocks[0].expanded = tc.expanded
			vr := renderViewport(&vm, 100, 200, 1<<30, DiffThemeDark)

			continuations, corners := 0, 0
			for i, row := range vr.lines {
				plain := stripANSI(row)
				cells, _ := rowColumnStates(row, "")
				switch {
				case i > 0 && strings.HasPrefix(plain, "  │ "):
					continuations++
					if cells[2] != tc.header {
						t.Fatalf("row %d: the header's rule is drawn in SGR %q, want %q: %q", i, cells[2], tc.header, row)
					}
					if cells[4] != tc.header {
						t.Fatalf("row %d: the header text beside the rule lost its colour, SGR %q: %q", i, cells[4], row)
					}
				case strings.HasPrefix(plain, "  └ "):
					corners++
					if cells[2] != tc.header {
						t.Fatalf("row %d: the body's corner is drawn in SGR %q, want the header's %q: %q", i, cells[2], tc.header, row)
					}
					if cells[4] != "38;5;244" {
						t.Fatalf("row %d: the output beside the corner changed colour, SGR %q: %q", i, cells[4], row)
					}
				}
			}
			if continuations < 4 || corners != 1 {
				t.Fatalf("expected a header wrapped onto several rows and one body corner, got %d continuations and %d corners:\n%s",
					continuations, corners, stripANSI(strings.Join(vr.lines, "\n")))
			}
			assertRowsDrawIndependently(t, vr.lines)
		})
	}
}

// TestCheckpointCardRuleIsDrawnInItsTitleColour: a settled checkpoint draws the
// same rule a tool card does, in its own title's colour.
func TestCheckpointCardRuleIsDrawnInItsTitleColour(t *testing.T) {
	forceColorProfile(t)
	f := Frame{Kind: FrameMemoryCompact, Title: compactTitleDone, Final: true,
		Summary: strings.Repeat("history 182k tokens → 31k tokens ", 6), Content: "The session so far."}
	lines, _ := renderFrameLinesWithAgents(f, 80, DiffThemeDark, 0)
	corners := 0
	for i, row := range lines {
		plain := stripANSI(row)
		if !(i > 0 && strings.HasPrefix(plain, "  │ ")) && !strings.HasPrefix(plain, "  └ ") {
			continue
		}
		cells, _ := rowColumnStates(row, "")
		if cells[2] != "38;5;75" {
			t.Fatalf("row %d: the checkpoint's rule is drawn in SGR %q, want its title's 38;5;75: %q", i, cells[2], row)
		}
		if strings.HasPrefix(plain, "  └ ") {
			corners++
		}
	}
	if corners != 1 || !strings.HasPrefix(stripANSI(lines[1]), "  │ ") {
		t.Fatalf("expected a wrapped header and one body corner:\n%s", stripANSI(strings.Join(lines, "\n")))
	}
}

func assertWrappedToolDisplayLines(t *testing.T, out, prefix string, width int) {
	t.Helper()
	firstWidth := width - contentRightMargin
	if firstWidth < 20 {
		firstWidth = 20
	}
	continuationWidth := width - contentRightMargin - displayLineWidth(prefix)
	if continuationWidth < 20 {
		continuationWidth = 20
	}

	for i, line := range strings.Split(out, "\n") {
		maxWidth := firstWidth
		content := line
		if i > 0 {
			if !strings.HasPrefix(line, prefix) {
				t.Fatalf("continuation line %d missing prefix: %q", i, line)
			}
			maxWidth = continuationWidth
			content = strings.TrimPrefix(line, prefix)
		}
		if gotWidth := displayLineWidth(content); gotWidth > maxWidth {
			t.Fatalf("line %d width %d exceeds max %d: %q", i, gotWidth, maxWidth, line)
		}
	}
}

func TestRetrieveOutputHeaderUsesReadableInputSummary(t *testing.T) {
	input := map[string]any{
		"category": "shell",
		"id":       4,
		"query":    "internal/clifacade/chat_session_permission_state.go",
		"reason":   "Recover the relevant diff.",
		"top":      5,
	}
	for _, test := range []struct {
		name   string
		status string
		final  bool
		want   string
	}{
		{name: "running", status: "running", want: "Searching saved output #4 matching “internal/clifacade/chat_session_permission_state.go”"},
		{name: "completed", status: "completed", final: true, want: "Searched saved output #4 matching “internal/clifacade/chat_session_permission_state.go”"},
	} {
		t.Run(test.name, func(t *testing.T) {
			header := ToolDisplayHeader(Frame{
				Kind: FrameTool, Title: "retrieve_output", Final: test.final,
				ToolMeta: tool.ToolMeta{ToolName: "retrieve_output", Status: test.status, Input: input},
			}, "")
			if header != test.want {
				t.Fatalf("header=%q want %q", header, test.want)
			}
			if strings.Contains(header, "{") || strings.Contains(header, `"reason"`) {
				t.Fatalf("header exposed raw JSON: %q", header)
			}
		})
	}
}

func TestRetrieveOutputBodyRendersAsMarkdownWithoutTransportEnvelope(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, &out)
	r.EnableViewportMode()
	r.RenderFrame(Frame{
		Kind: FrameTool, Title: "retrieve_output", Final: true,
		Content: "# output 4 (`git diff`) — 2 matched groups\n130|first\n142|second",
		ToolMeta: tool.ToolMeta{
			ToolName: "retrieve_output", Status: "completed",
			Input: map[string]any{"id": 4, "query": "permission persistence"},
		},
	})
	for i := range r.vm.blocks {
		r.vm.blocks[i].expanded = true
	}
	view := renderViewport(&r.vm, 100, 30, 0, DiffThemeDark)
	plain := stripANSI(strings.Join(view.lines, "\n"))
	for _, want := range []string{"output 4 (git diff)", "2 matched groups", "130|first", "142|second"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("Markdown output missing %q:\n%s", want, plain)
		}
	}
	for _, unwanted := range []string{"output:", "# output", `"output"`, "```json"} {
		if strings.Contains(plain, unwanted) {
			t.Fatalf("output was not rendered as Markdown; found %q:\n%s", unwanted, plain)
		}
	}
}

func TestApprovalConfirmationTextRequestPermissions(t *testing.T) {
	msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
		ToolName:           "request_permissions",
		PermissionToolName: "request_permissions",
	}, turn.ToolApprovalDecision{Approved: true})
	if !approved || msg != "You approved the requested permissions" {
		t.Fatalf("confirmation=%q approved=%v", msg, approved)
	}
}

func TestApprovalConfirmationTextRequestPermissionsDenial(t *testing.T) {
	msg, approved := approvalConfirmationText(turn.ToolApprovalRequest{
		ToolName:           "request_permissions",
		PermissionToolName: "request_permissions",
	}, turn.ToolApprovalDecision{Denied: true})
	if approved || msg != "You did not approve the requested permissions" {
		t.Fatalf("confirmation=%q approved=%v", msg, approved)
	}
}

// Approval and denial share one resume implementation; these are the three
// things the variant decides, and the only places the two flows may differ.
func newResumeVariantSession(t *testing.T) (*ChatSession, *state.ActionService) {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	actions := newTestActions(t, db)
	return sessionEnv{Home: home, ActionSvc: actions, Runner: &run.Runner{Deps: &run.Deps{Home: home}}}.session(), actions
}

func TestResumeContextForApprovalReplaysTheCall(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}

	agBase, capture := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume"}, time.Now())

	if got := tool.ApprovedActionIDFromContext(agBase); got != act.ID {
		t.Fatalf("approved action id = %q, want %q", got, act.ID)
	}
	state := tool.ToolApprovalResumeFromContext(agBase)
	if state == nil || state.Denied || state.DenyReason != "" || len(state.Session) != 1 {
		t.Fatalf("resume state = %#v, want an undenied replay of the snapshot", state)
	}
	if capture == nil {
		t.Fatal("an approval replays a tool call, so its results must be captured")
	}
}

// A tool call raised by a subagent's own run must resume under that
// subagent's own WorkerSessionID, not the top-level chat session: notes,
// todos and mode all key off AgentSessionID, and the subagent wrote them
// under its own worker session before the gate paused it. Resuming under the
// top-level session instead would leave everything the subagent recorded
// before the gate unreachable to it afterward (e.g. intermediate_tool
// append succeeds, then a later read on the resumed conversation finds
// nothing).
func TestResumeContextForSubagentApprovalUsesTheSubagentsWorkerSession(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "write_file", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	// The subagent that raised the gate is still tracked live: run.Run
	// suspended its own run under its own run ID, distinct from the
	// top-level run driving this resume.
	agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{
		RunID:           "subagent-run-1",
		WorkerSessionID: "main:session-1:agent-1:worker-1",
	}, func() {})
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SubagentRunID: "subagent-run-1",
		SessionID: "session-1", ToolName: "write_file", SessionSnapshot: resumeSnapshotFixture(),
	}

	agBase, _ := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume"}, time.Now())

	if got := llm.AgentSessionIDFromContext(agBase); got != "main:session-1:agent-1:worker-1" {
		t.Fatalf("agent session id = %q, want the paused subagent's own worker session, not the top-level chat session", got)
	}
}

// SubagentRunID pointing at nothing the live registry knows about (e.g. the
// process restarted since the gate fired, or the gate was raised by the
// top-level agent itself) must fall back to the top-level chat session
// rather than resume under an AgentSessionID nothing wrote state under.
func TestResumeContextForApprovalWithoutALiveSubagentKeepsTheTopLevelSession(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SubagentRunID: "gone-run",
		SessionID: "session-1", ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}

	agBase, _ := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume"}, time.Now())

	if got := llm.AgentSessionIDFromContext(agBase); got != "session-1" {
		t.Fatalf("agent session id = %q, want the top-level chat session as a fallback", got)
	}
}

func TestResumeContextForDenialCarriesTheUsersFeedback(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	if _, err := actions.Deny(ctx, act.ID, "Please add rollback criteria."); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: resumeSnapshotFixture(),
	}

	agBase, capture := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())

	if got := tool.ApprovedActionIDFromContext(agBase); got != "" {
		t.Fatalf("a denial must not mark the action approved, got %q", got)
	}
	state := tool.ToolApprovalResumeFromContext(agBase)
	if state == nil || !state.Denied {
		t.Fatalf("resume state = %#v, want a denial", state)
	}
	if state.DenyReason != "Please add rollback criteria." {
		t.Fatalf("deny reason = %q, want the user's feedback", state.DenyReason)
	}
	if capture != nil {
		t.Fatal("a denial replays nothing, so there is nothing to capture")
	}
}

// Approving "clear context and proceed" must not replay the pre-clear history
// back into the model; only a minimal anchor survives.
func TestResumeContextForClearedApprovalTrimsTheSnapshot(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	snapshot := append([]llm.Message{
		llm.UserMessage(llm.Text("old turn")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("old answer")}),
	}, resumeSnapshotFixture()...)
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: snapshot, ClearedContext: true,
	}

	agBase, _ := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume"}, time.Now())

	state := tool.ToolApprovalResumeFromContext(agBase)
	if state == nil {
		t.Fatal("expected a resume state")
	}
	if len(state.Session) >= len(snapshot) {
		t.Fatalf("cleared context must trim the replay, got %d of %d messages",
			len(state.Session), len(snapshot))
	}
	for _, msg := range state.Session {
		if msg.TextContent() == "old answer" {
			t.Fatal("pre-clear history was replayed back into the model")
		}
	}
}

// The denial path never trims: its snapshot is what the model needs to see the
// tool call it is being told was rejected.
func TestResumeContextForDenialIgnoresClearedContext(t *testing.T) {
	ctx := context.Background()
	cs, actions := newResumeVariantSession(t)
	act, err := actions.CreatePending(ctx, "s1", "exit_plan_mode", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending: %v", err)
	}
	snapshot := resumeSnapshotFixture()
	p := &chatApprovalResume{
		ActionID: act.ID, RunID: "run-1", SessionID: "session-1",
		ToolName: "exit_plan_mode", SessionSnapshot: snapshot, ClearedContext: true,
	}

	agBase, _ := cs.resumeAgentContext(context.Background(), p, act.ID, resumeVariant{logLabel: "resume-denied", denied: true}, time.Now())

	state := tool.ToolApprovalResumeFromContext(agBase)
	if state == nil || len(state.Session) != len(snapshot) {
		t.Fatalf("resume state = %#v, want the snapshot untouched", state)
	}
}

// infoRecordingSelector is a Selector that also implements InfoOverlaySelector,
// standing in for the raw selector's overlay on a surface with no terminal.
type infoRecordingSelector struct {
	recordingSelector
	infoLabels []string
	infoBodies []string
	infoErr    error
}

func (s *infoRecordingSelector) ShowInfo(label string, body string) error {
	s.infoLabels = append(s.infoLabels, label)
	s.infoBodies = append(s.infoBodies, body)
	return s.infoErr
}

func (s *infoRecordingSelector) ConfirmInfo(label string, body string, _ string) (bool, error) {
	return false, s.ShowInfo(label, body)
}

// /sandbox opens the report as an overlay and passes no arguments: the command
// has one behaviour, and the report is the whole of it.
func TestHandleSandboxOpensOverlay(t *testing.T) {
	session := &fakeSession{sandboxReply: "Files: commands can read files but not change them.\nEnforcement: macOS Seatbelt enforces it."}
	selector := &infoRecordingSelector{}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	ctrl := newCommandController(session, renderer, selector, nil, "")

	if !ctrl.handleSandbox("thread-1") {
		t.Fatal("expected sandbox command handled")
	}
	if len(selector.infoLabels) != 1 || selector.infoLabels[0] != "Sandbox" {
		t.Fatalf("overlay labels = %#v", selector.infoLabels)
	}
	if !strings.Contains(selector.infoBodies[0], "Files: commands can read files but not change them.") ||
		!strings.Contains(selector.infoBodies[0], "Enforcement: macOS Seatbelt enforces it.") {
		t.Fatalf("overlay body = %q", selector.infoBodies[0])
	}
	if len(session.sandboxArgs) != 1 || len(session.sandboxArgs[0]) != 0 {
		t.Fatalf("sandbox args = %#v, want a single argument-free call", session.sandboxArgs)
	}
	// The overlay owns the display; nothing is also written into the transcript.
	if strings.Contains(out.String(), "read-only") {
		t.Fatalf("report was printed as well as shown in the overlay:\n%s", out.String())
	}
}

// A selector with no terminal to paint into (non-TTY runs, tests) still has to
// deliver the report rather than swallow it.
func TestHandleSandboxFallsBackToTranscript(t *testing.T) {
	setForcedTermSize(80, 24)
	t.Cleanup(func() { setForcedTermSize(0, 0) })

	session := &fakeSession{sandboxReply: "sandbox:\n- mode: workspace-write"}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	renderer.EnableViewportMode()
	t.Cleanup(renderer.DisableViewportMode)
	ctrl := newCommandController(session, renderer, &recordingSelector{}, nil, "")
	out.Reset()

	if !ctrl.handleSandbox("thread-1") {
		t.Fatal("expected sandbox command handled")
	}
	if !strings.Contains(out.String(), "workspace-write") {
		t.Fatalf("report never reached the transcript:\n%s", out.String())
	}
}

// A report is a panel like every other slash overlay: the label in the head,
// the report as the body with its indentation and bullets kept, and the keys
// pinned at the bottom — the keys that take and decline the action when the
// report asks for a decision.
func TestInfoPanelFramesTheReport(t *testing.T) {
	plain := func(p slashPanel) []string {
		var out []string
		for _, line := range p.layout(60, 0, 0, false).lines {
			out = append(out, stripANSI(line))
		}
		return out
	}
	got := plain(infoPanel("Sandbox", "sandbox:\n- mode: read-only\n\n  - backend: a seatbelt profile that is long enough to wrap\n", ""))
	want := []string{
		"  Sandbox",
		"",
		"  sandbox:",
		"  - mode: read-only",
		"",
		"    - backend: a seatbelt profile that is long enough to",
		"      wrap",
		"",
		"  ↑/↓ pgup/pgdn to scroll enter or esc to close",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("report panel = %q, want %q", got, want)
	}
	decision := plain(infoPanel("Migration preview", "From Codex", "import"))
	if decision[0] != "  Migration preview" || decision[len(decision)-1] != "  enter to import esc to cancel ↑/↓ pgup/pgdn to scroll" {
		t.Fatalf("decision panel = %q", decision)
	}
}

func TestApplySlashOutcomeCarriesExplicitSkillSelection(t *testing.T) {
	state := &streamState{sessionID: "s1"}
	outcome := SlashOutcome{
		Handled:           true,
		ShouldContinueRun: true,
		ContinueInput:     "review this diff",
		SkillName:         "review",
		SkillPath:         "/skills/review/SKILL.md",
	}

	handled, continueRun, submission, _ := applySlashOutcome(context.Background(), nil, nil, nil, state, "review", "/review review this diff", ComposerSubmission{}, outcome)
	if !handled || !continueRun {
		t.Fatalf("handled=%v continue=%v", handled, continueRun)
	}
	if submission.Text != "review this diff" || submission.SkillName != "review" {
		t.Fatalf("submission=%+v", submission)
	}
	if submission.SkillPath != "/skills/review/SKILL.md" {
		t.Fatalf("skill path=%q", submission.SkillPath)
	}
}

// A skill command typed into the main view's composer while the run is live
// steers like any other line: the steer carries the trusted selection, so the
// turn loads the skill at the boundary that takes it, and the view draws the
// line as typed ahead of the Skill card - the same as the subagent's view.
func TestActiveRunSteersExplicitSkillSlash(t *testing.T) {
	session := &fakeSession{
		steerAccepted: true,
		streamSlashReply: map[string]SlashOutcome{
			"/review change": {
				Handled:           true,
				ShouldContinueRun: true,
				ContinueInput:     "change",
				SkillName:         "review",
				SkillPath:         "/skills/review/SKILL.md",
			},
		},
	}
	state := &streamState{sessionID: "s1", session: session}

	handleActiveRunSlash(context.Background(), session, nil, nil, state, newCommandController(session, nil, &stubSelector{}, nil, ""), "/review change", ComposerSubmission{})

	q := session.SurfaceInputQueue("s1")
	preview := q.Preview()
	if len(preview.Steers) != 1 || preview.Steers[0] != "/review change" {
		t.Fatalf("steers = %+v, want the line as typed", preview.Steers)
	}
	if len(preview.FollowUp) != 0 || len(preview.Rejected) != 0 {
		t.Fatalf("follow-up=%+v rejected=%+v, want the steer lane only", preview.FollowUp, preview.Rejected)
	}
	entries := q.Runtime().Snapshot()
	if len(entries) != 1 {
		t.Fatalf("runtime entries = %+v, want the steer", entries)
	}
	entry := entries[0]
	if entry.SkillName != "review" || entry.SkillPath != "/skills/review/SKILL.md" {
		t.Fatalf("entry skill = %q/%q, want the trusted selection", entry.SkillName, entry.SkillPath)
	}
	if entry.Display != "/review change" {
		t.Fatalf("entry display = %q, want the line as typed", entry.Display)
	}
	if len(entry.Parts) != 1 || entry.Parts[0].Text != "change" {
		t.Fatalf("entry parts = %+v, want the request the command expanded into", entry.Parts)
	}
	if in, ok := q.Recall(); !ok || in.Payload.(ComposerSubmission).SkillName != "review" {
		t.Fatalf("recall = %+v ok=%v, want the whole submission back", in, ok)
	}
}

// A line typed while only the user's own shell commands run is not steerable:
// it waits for its own turn, because the shell never consults the model.
func TestActiveRunStillQueuesUserShellFollowUp(t *testing.T) {
	session := &fakeSession{
		steerAccepted: true,
		streamSlashReply: map[string]SlashOutcome{
			"/review change": {
				Handled:           true,
				ShouldContinueRun: true,
				ContinueInput:     "change",
				SkillName:         "review",
				SkillPath:         "/skills/review/SKILL.md",
			},
		},
	}
	state := &streamState{sessionID: "s1", session: session, activeRunIsUserShell: true}

	handleActiveRunSlash(context.Background(), session, nil, nil, state, newCommandController(session, nil, &stubSelector{}, nil, ""), "/review change", ComposerSubmission{})

	preview := session.SurfaceInputQueue("s1").Preview()
	if len(preview.FollowUp) != 1 || len(preview.Steers) != 0 {
		t.Fatalf("follow-up=%+v steers=%+v, want the line queued for its own turn", preview.FollowUp, preview.Steers)
	}
}

// memoryImportSelector answers the action menu with a fixed choice, then hands
// the import step a canned multi-select and confirmation.
type memoryImportSelector struct {
	action string

	multiPrompt  string
	multiOptions []string
	multiChoice  []string
	multiOK      bool

	confirmPrompt string
	confirmValue  bool
	confirmOK     bool
	confirmCalls  int

	selectCalls int
}

// Select answers the action menu once and then backs out, mirroring a user who
// picks one action and leaves. Answering every time would spin the menu loop
// forever on actions that fall through to another iteration.
func (s *memoryImportSelector) Select(string, []string, string) (string, bool, error) {
	s.selectCalls++
	if s.selectCalls > 1 {
		return "", false, nil
	}
	return s.action, true, nil
}

func (s *memoryImportSelector) MultiSelect(prompt string, options []string, _ []string) ([]string, bool, error) {
	s.multiPrompt = prompt
	s.multiOptions = append([]string(nil), options...)
	return s.multiChoice, s.multiOK, nil
}

func (s *memoryImportSelector) Input(string, string) (string, bool, error) { return "", false, nil }

func (s *memoryImportSelector) Confirm(prompt string, _ bool) (bool, bool, error) {
	s.confirmCalls++
	s.confirmPrompt = prompt
	return s.confirmValue, s.confirmOK, nil
}

// SelectRich answers the /skills picker once by finding the row whose label
// matches the action under test, then backs out, mirroring a user who picks one
// action and leaves.
func (s *memoryImportSelector) SelectRich(_ string, items []SelectItem, _ int) (int, bool, error) {
	s.selectCalls++
	if s.selectCalls > 1 {
		return -1, false, nil
	}
	for i, item := range items {
		if strings.TrimSpace(item.Label) == strings.TrimSpace(s.action) {
			return i, true, nil
		}
	}
	return -1, false, nil
}

func (s *memoryImportSelector) Secret(label string, defaultValue string) (string, bool, error) {
	return s.Input(label, defaultValue)
}

func (s *memoryImportSelector) Review(string, []turn.StatusFact, []string, int) (int, bool, error) {
	return -1, false, nil
}

func newMemoryImportController(t *testing.T, session *fakeSession, selector *memoryImportSelector) (*commandController, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	ctrl := newCommandController(session, NewRenderer(&out, &out), selector, nil, "")
	ctrl.selector = selector
	return ctrl, &out
}

// The action must not appear when consolidation has proposed nothing, so the
// menu never advertises a path to an empty list.
func TestSkillsMenuOffersMemoryImportOnlyWhenProposalsExist(t *testing.T) {
	selector := &memoryImportSelector{action: "Enable / disable skills"}
	ctrl, _ := newMemoryImportController(t, &fakeSession{}, selector)
	ctrl.handleSkills(context.Background())
	if strings.Contains(strings.Join(selector.multiOptions, "\n"), importFromMemoryAction) {
		t.Fatal("memory import offered with no proposals")
	}

	session := &fakeSession{memorySkillOpts: []MemorySkillOption{{
		Name: "release-check", Description: "Verify a release", Status: "new", SlashCommand: "/release-check",
	}}}
	selector = &memoryImportSelector{action: importFromMemoryAction, multiOK: false}
	ctrl, _ = newMemoryImportController(t, session, selector)
	ctrl.handleSkills(context.Background())
	if !strings.Contains(selector.multiPrompt, "Import from Memory") {
		t.Fatalf("import step not reached: prompt=%q", selector.multiPrompt)
	}
}

func TestMemoryImportPromotesOnlySelectedSkills(t *testing.T) {
	session := &fakeSession{memorySkillOpts: []MemorySkillOption{
		{Name: "release-check", Description: "Verify a release", Status: "new", SlashCommand: "/release-check"},
		{Name: "triage", Description: "Triage bugs", Status: "new", SlashCommand: "/triage"},
	}}
	selector := &memoryImportSelector{action: importFromMemoryAction, multiOK: true}
	ctrl, _ := newMemoryImportController(t, session, selector)
	selector.multiChoice = []string{selector.pick(t, session, "triage")}

	ctrl.handleSkills(context.Background())

	// Only the selected proposal is promoted; the one left unchecked is not.
	if len(session.promotedMemorySkills) != 1 || session.promotedMemorySkills[0] != "triage" {
		t.Fatalf("promoted=%v", session.promotedMemorySkills)
	}
}

// Cancelling the picker must not promote anything: this is the approval step.
func TestMemoryImportPromotesNothingWhenCancelled(t *testing.T) {
	session := &fakeSession{memorySkillOpts: []MemorySkillOption{
		{Name: "triage", Description: "Triage bugs", Status: "new"},
	}}
	selector := &memoryImportSelector{action: importFromMemoryAction, multiOK: false, multiChoice: []string{"triage"}}
	ctrl, _ := newMemoryImportController(t, session, selector)

	ctrl.handleSkills(context.Background())

	if len(session.promotedMemorySkills) != 0 {
		t.Fatalf("cancelled import still promoted %v", session.promotedMemorySkills)
	}
}

// A blocked proposal is shown with its reason but must never be selectable.
func TestMemoryImportKeepsBlockedProposalsOutOfTheChoices(t *testing.T) {
	session := &fakeSession{memorySkillOpts: []MemorySkillOption{
		{Name: "compact", Description: "Squeeze things", Status: "new", Blocked: "name collides with the built-in /compact command"},
		{Name: "triage", Description: "Triage bugs", Status: "new"},
	}}
	selector := &memoryImportSelector{action: importFromMemoryAction, multiOK: false}
	ctrl, _ := newMemoryImportController(t, session, selector)

	ctrl.handleSkills(context.Background())

	joined := strings.Join(selector.multiOptions, "\n")
	if strings.Contains(joined, "compact") {
		t.Fatalf("blocked proposal offered as a choice: %q", joined)
	}
	if !strings.Contains(selector.multiPrompt, "collides with the built-in /compact") {
		t.Fatalf("blocked reason not explained: %q", selector.multiPrompt)
	}
}

// Re-importing a diverged skill overwrites hand edits, so it needs a second yes.
func TestMemoryImportConfirmsBeforeOverwritingLocalEdits(t *testing.T) {
	session := &fakeSession{memorySkillOpts: []MemorySkillOption{
		{Name: "handoff", Description: "Hand off work", Status: "diverged", Promoted: true, LoadedInSession: true},
	}}
	selector := &memoryImportSelector{action: importFromMemoryAction, multiOK: true, confirmOK: true, confirmValue: false}
	ctrl, _ := newMemoryImportController(t, session, selector)
	selector.multiChoice = []string{selector.pick(t, session, "handoff")}

	ctrl.handleSkills(context.Background())

	if selector.confirmCalls != 1 || !strings.Contains(selector.confirmPrompt, "handoff") {
		t.Fatalf("confirm calls=%d prompt=%q", selector.confirmCalls, selector.confirmPrompt)
	}
	if len(session.promotedMemorySkills) != 0 {
		t.Fatalf("declined overwrite still promoted %v", session.promotedMemorySkills)
	}

	selector = &memoryImportSelector{action: importFromMemoryAction, multiOK: true, confirmOK: true, confirmValue: true}
	session.promotedMemorySkills = nil
	ctrl, _ = newMemoryImportController(t, session, selector)
	selector.multiChoice = []string{selector.pick(t, session, "handoff")}

	ctrl.handleSkills(context.Background())

	if len(session.promotedMemorySkills) != 1 {
		t.Fatalf("accepted overwrite promoted %v", session.promotedMemorySkills)
	}
}

// A promoted skill is deliberately not in this session's tool table, and the
// description column has to say so rather than looking like the promotion
// failed.
func TestMemorySkillDescriptionDistinguishesPromotedFromActive(t *testing.T) {
	pending := memorySkillDescription(MemorySkillOption{Name: "triage", Status: "up-to-date", Promoted: true})
	if !strings.Contains(pending, "active next session") {
		t.Fatalf("description=%q", pending)
	}
	active := memorySkillDescription(MemorySkillOption{Name: "triage", Status: "up-to-date", Promoted: true, LoadedInSession: true})
	if strings.Contains(active, "active next session") {
		t.Fatalf("description=%q", active)
	}
	shadowing := memorySkillDescription(MemorySkillOption{Name: "triage", Status: "new", SlashCommand: "/triage", Shadows: "/home/u/.forebrain/skills/triage"})
	if !strings.Contains(shadowing, "adds /triage") || !strings.Contains(shadowing, "shadows /home/u/.forebrain/skills/triage") {
		t.Fatalf("description=%q", shadowing)
	}
	for _, got := range []string{pending, active, shadowing} {
		if strings.Contains(got, " - ") {
			t.Fatalf("description glued with a dash: %q", got)
		}
	}
}

// pick returns the exact label the picker offers for name, so a test selects
// what a user would have clicked rather than a hand-built string.
func (s *memoryImportSelector) pick(t *testing.T, session *fakeSession, name string) string {
	t.Helper()
	rows, _, _ := memoryImportRows(session.memorySkillOpts)
	labels := tabbedFallbackLabels(rows)
	for i, row := range rows {
		if strings.TrimSpace(row.Label) == strings.TrimSpace(name) {
			return labels[i]
		}
	}
	t.Fatalf("no proposal named %q", name)
	return ""
}

func TestFormatPermissionExplainLeadsWithTheOutcome(t *testing.T) {
	result := safety.ExplainResult{
		Decision: safety.Decision{
			Behavior: safety.BehaviorAllow,
			Mode:     safety.ModeOnRequest,
			Reason:   "matched_allow_rule",
			Matched: &safety.PermissionRule{
				Behavior: safety.BehaviorAllow,
				Source:   safety.SourceSession,
				Value:    safety.PermissionRuleValue{ToolName: "Bash", RuleContent: "npm run:*"},
			},
		},
		Rules: []safety.ExplainRule{
			{Source: safety.SourceSession, Behavior: safety.BehaviorAllow, ToolName: "Bash", RuleContent: "npm run:*", Matched: true},
			{Source: safety.SourceProjectSettings, Behavior: safety.BehaviorDeny, ToolName: "Bash", RuleContent: "rm -rf:*"},
		},
	}
	got := turn.FormatPermissionExplain("Bash", "npm run build", result)

	for _, want := range []string{
		"Permissions: Bash",
		"npm run build",
		"Allowed — runs without asking.",
		"An allow rule in this session matched.",
		"allow npm run:*  (this session)",
		"Approval mode: on-request",
		"reason: matched_allow_rule",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
	// The unmatched rule is counted, not listed: only what decided the outcome
	// belongs in the evidence.
	if strings.Contains(got, "rm -rf:*") {
		t.Fatalf("unmatched rule leaked into the output:\n%s", got)
	}
}

// The outcome line and the reason both have to describe the decision, not the
// rule, when the approval mode overrode what the rule asked for.
func TestFormatPermissionExplainReportsModeOverridingARule(t *testing.T) {
	result := safety.ExplainResult{
		Decision: safety.Decision{
			Behavior: safety.BehaviorDeny,
			Mode:     safety.ModeNever,
			Reason:   "never_policy_converts_ask_to_deny",
			Matched: &safety.PermissionRule{
				Behavior: safety.BehaviorAsk,
				Source:   safety.SourceProjectSettings,
				Value:    safety.PermissionRuleValue{ToolName: "Bash", RuleContent: "terraform:*"},
			},
		},
		Rules: []safety.ExplainRule{
			{Source: safety.SourceProjectSettings, Behavior: safety.BehaviorAsk, ToolName: "Bash", RuleContent: "terraform:*", Matched: true},
		},
	}
	got := turn.FormatPermissionExplain("Bash", "terraform apply", result)

	for _, want := range []string{
		"Blocked — refused before it runs.",
		"An ask rule in project settings (.forebrain/safety.json) matched",
		"the never approval mode turned that into deny.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output missing %q:\n%s", want, got)
		}
	}
}

func TestFormatPermissionExplainWithoutMatches(t *testing.T) {
	ask := turn.FormatPermissionExplain("Bash", "curl https://example.com", safety.ExplainResult{
		Decision: safety.Decision{Behavior: safety.BehaviorAsk, Mode: safety.ModeOnRequest},
		Rules: []safety.ExplainRule{
			{Source: safety.SourceSession, Behavior: safety.BehaviorAllow, ToolName: "Bash", RuleContent: "npm run:*"},
		},
	})
	if !strings.Contains(ask, "Asks first — you approve or reject it when it comes up.") {
		t.Fatalf("unexpected ask output:\n%s", ask)
	}
	if !strings.Contains(ask, "The one rule for this tool did not match.") {
		t.Fatalf("expected singular phrasing for one rule:\n%s", ask)
	}

	none := turn.FormatPermissionExplain("Read", "", safety.ExplainResult{
		Decision: safety.Decision{Behavior: safety.BehaviorAllow, Mode: safety.ModeOnRequest},
	})
	if !strings.Contains(none, "No rules are configured for this tool.") {
		t.Fatalf("unexpected empty-rules output:\n%s", none)
	}
	// With no input there is nothing to echo, so no stray blank line.
	if strings.Contains(none, "Permissions: Read\n  \n") {
		t.Fatalf("empty input rendered a blank line:\n%s", none)
	}
}

func TestStatusMarkdownRendersMCPCountsAndTokens(t *testing.T) {
	out := turn.RenderStatusMarkdown(turn.StatusReport{
		SessionID:   "s1",
		Mode:        "agent",
		ModelLine:   "openai/gpt-main",
		MCP:         turn.MCPCountLine{Total: 2, Connected: 1, Failed: 1},
		Context:     turn.StatusContext{PercentLeft: 62, UsedTokens: 48_000, WindowTokens: 128_000, AutoCompactAt: 102_000},
		Session:     turn.StatusUsageTotals{InputTokens: 1_900_000, OutputTokens: 42_000, Requests: 38},
		Permissions: turn.StatusPermissions{Matched: true, Preset: "Workspace", Rules: 3},
	})
	for _, want := range []string{
		"MCP servers: 1 connected, 1 failed",
		"Model: openai/gpt-main",
		"Workspace 3 rules",
		"62% left 48k of 128k",
		"Auto-compact at: 102k",
		"Session: 1.9M input 42k output 38 requests",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("status markdown missing %q:\n%s", want, out)
		}
	}
}
