package tui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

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
	if !strings.Contains(buf.String(), "Other: dddd"+otherCaretCell) {
		t.Fatalf("Other row rendered without a caret after its text:\n%s", buf.String())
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

// "Chat about this" is Claude Code's clarify, not a cancel: the ask is refused
// and the turn carries on so the model can ask what the person wants to
// clarify. The contract was revised in 2026-11 to match Claude Code; the old
// case here asserted a cancel.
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
// asked, the way Claude Code's declined ask reads — never the engine's clarify
// instruction, and never the empty-body placeholder.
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
