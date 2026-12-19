package tui

import (
	"bytes"
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// pngTestHeader is the full 8-byte PNG signature. Mention classification
// sniffs content, so a stub shorter than this is not recognized as an image.
var pngTestHeader = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func newMentionTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal", "webui"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "webui", "x.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// No index reset needed: the engine caches per root, and every test gets a
	// fresh temp root.
	setMentionRoot(root)
	return root
}

func TestUpdateMentionOverlayLifecycle(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}

	c.Cursor = 1
	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay == nil || !c.MentionOverlay.Active || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("overlay did not open: %#v", c.MentionOverlay)
	}

	c.Cursor = 4
	c.HandleDraftUpdate("@int", nil)
	if c.MentionOverlay == nil || c.MentionOverlay.Query != "int" {
		t.Fatalf("overlay did not refilter: %#v", c.MentionOverlay)
	}

	c.Cursor = 5
	c.HandleDraftUpdate("@int ", nil)
	if c.MentionOverlay != nil {
		t.Fatalf("overlay should close on space")
	}

	c.Cursor = 1
	c.HandleDraftUpdate("/", nil)
	if c.MentionOverlay != nil {
		t.Fatal("mention overlay active alongside slash overlay")
	}
}

// 选择器是从草稿派生出来的，而「谁持有键盘」的闸门必须与「有没有可选项」一致：
// 0 候选的 @ 菜单（"(no matching files)"）与 0 匹配的 / 面板（"No matching commands"）都不该
// 扣押 ↑/↓/Tab，也不该在 Enter 时抑制「草稿已空」的回声；反过来，有可选项时它们照旧持键。
func TestComposerPickersHoldTheKeyboardOnlyWithRows(t *testing.T) {
	newMentionTestRoot(t)
	renderer := NewRenderer(nil, nil)
	renderer.viewportMode = true
	state := &streamState{sessionID: "conv", session: &fakeSession{}}
	t.Cleanup(func() {
		mentionOverlayActive.Store(false)
		slashOverlayActive.Store(false)
		composerReadOnly.Store(false)
		setMentionRoot("")
	})

	// 0 候选的 @ 菜单：画出来，但不持键。
	draft := "@vscode/test-electron"
	state.composer.Cursor = len([]rune(draft))
	state.composer.HandleDraftUpdate(draft, nil)
	if state.composer.MentionOverlay == nil {
		t.Fatalf("fixture: %q must open the picker", draft)
	}
	renderComposerWithState(renderer, state)
	lines := stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if !strings.Contains(lines, "(no matching files)") {
		t.Fatalf("fixture: the empty menu must be drawn, got %q", lines)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("a picker with no candidates claimed the keyboard")
	}

	// 发送路径：草稿走了，选择器不能留下（resetComposerForActiveRunDraft）。
	state.composer.Text = draft
	state.resetComposerForActiveRunDraft()
	renderComposerWithState(renderer, state)
	if state.composer.MentionOverlay != nil {
		t.Fatalf("the emptied draft kept the picker: %#v", state.composer.MentionOverlay)
	}
	if mentionOverlayActive.Load() {
		t.Fatal("the emptied draft still claims the keyboard")
	}
	lines = stripANSI(strings.Join(renderer.buildComposerBlock(renderer.composerState, 100).lines, "\n"))
	if strings.Contains(lines, "(no matching files)") {
		t.Fatalf("the composer still draws the dead menu: %q", lines)
	}

	// 有候选时闸门照旧：rows 在，方向键归菜单。
	state.composer.Cursor = 1
	state.composer.HandleDraftUpdate("@", nil)
	renderComposerWithState(renderer, state)
	if !mentionOverlayActive.Load() {
		t.Fatal("a picker with rows must keep the arrow keys")
	}

	// / 选择器同一个形状：0 匹配时面板自己写着 "No matching commands"，但仍 Active=true。
	cmd := "/zzzznosuchcommand"
	state.composer.Cursor = len([]rune(cmd))
	state.composer.HandleDraftUpdate(cmd, nil)
	if state.composer.SlashOverlay == nil {
		t.Fatalf("fixture: %q must open the slash picker", cmd)
	}
	if len(state.composer.SlashOverlay.Visible) != 0 {
		t.Fatalf("fixture: %q must match nothing, got %d rows", cmd, len(state.composer.SlashOverlay.Visible))
	}
	renderComposerWithState(renderer, state)
	if slashOverlayActive.Load() {
		t.Fatal("a slash picker with no matches claimed the keyboard")
	}

	// 有匹配的 / 查询（内建命令表里 /mod 恰好只命中一个）仍归菜单。
	state.composer.Cursor = len([]rune("/mod"))
	state.composer.HandleDraftUpdate("/mod", nil)
	renderComposerWithState(renderer, state)
	if state.composer.SlashOverlay == nil || len(state.composer.SlashOverlay.Visible) == 0 {
		t.Fatalf("fixture: /mod must match something: %+v", state.composer.SlashOverlay)
	}
	if !slashOverlayActive.Load() {
		t.Fatal("a slash picker with matches must keep the arrow keys")
	}
}

func TestMentionDismissSuppressionUntilDraftChanges(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}
	c.Cursor = 1
	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay == nil {
		t.Fatal("overlay did not open")
	}

	c.MentionOverlay = nil
	c.MentionDismissedDraft = "@"

	c.HandleDraftUpdate("@", nil)
	if c.MentionOverlay != nil {
		t.Fatal("overlay reopened on unchanged draft after dismissal")
	}
	c.Cursor = 2
	c.HandleDraftUpdate("@m", nil)
	if c.MentionOverlay == nil {
		t.Fatal("overlay did not reopen after draft changed")
	}
}

func TestAcceptMentionSelection(t *testing.T) {
	newMentionTestRoot(t)
	c := &ComposerState{}

	// A directory keeps the "@" so the token stays open for drill-down.
	c.Cursor = 4
	c.HandleDraftUpdate("@int", nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates for @int: %#v", c.MentionOverlay)
	}
	c.MentionOverlay.SelectedIdx = 0
	acc, ok := c.AcceptMentionSelection()
	if !ok || acc.Draft != "@internal/" {
		t.Fatalf("dir accept: got %q %v", acc.Draft, ok)
	}
	if acc.Cursor != len([]rune("@internal/")) {
		t.Fatalf("dir accept cursor = %d, want %d", acc.Cursor, len([]rune("@internal/")))
	}
	if c.MentionOverlay == nil {
		t.Fatal("overlay closed on directory accept")
	}

	// A file resolves to a bare path: "@" is a picker affordance, not syntax
	// the model is ever told about.
	c.Cursor = len([]rune("@main.go"))
	c.HandleDraftUpdate("@main.go", nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates for @main.go")
	}
	for i, cand := range c.MentionOverlay.Visible {
		if cand.Path == "main.go" {
			c.MentionOverlay.SelectedIdx = i
		}
	}
	acc, ok = c.AcceptMentionSelection()
	if !ok || acc.Draft != "main.go " {
		t.Fatalf("file accept: got %q %v", acc.Draft, ok)
	}
	if acc.ImagePath != "" {
		t.Fatalf("text file routed to the attachment pipeline: %q", acc.ImagePath)
	}
	if c.MentionOverlay != nil {
		t.Fatal("overlay still open after file accept")
	}
}

func TestAcceptMentionSelectionAttachesImageInsteadOfNamingIt(t *testing.T) {
	root := newMentionTestRoot(t)
	imgPath := filepath.Join(root, "shot.png")
	if err := os.WriteFile(imgPath, pngTestHeader, 0o644); err != nil {
		t.Fatal(err)
	}

	c := &ComposerState{}
	draft := "look at @shot.png"
	c.Cursor = len([]rune(draft))
	c.HandleDraftUpdate(draft, nil)
	if c.MentionOverlay == nil || len(c.MentionOverlay.Visible) == 0 {
		t.Fatalf("no candidates: %#v", c.MentionOverlay)
	}
	for i, cand := range c.MentionOverlay.Visible {
		if cand.Path == "shot.png" {
			c.MentionOverlay.SelectedIdx = i
		}
	}

	acc, ok := c.AcceptMentionSelection()
	if !ok {
		t.Fatal("accept failed")
	}
	if acc.ImagePath != imgPath {
		t.Fatalf("image path = %q, want %q", acc.ImagePath, imgPath)
	}
	// The token is gone entirely: the image arrives as an attachment, so
	// naming it in the prompt too would be redundant.
	if acc.Draft != "look at " {
		t.Fatalf("draft = %q, want the token removed", acc.Draft)
	}
	if want := len([]rune("look at ")); acc.Cursor != want {
		t.Fatalf("cursor = %d, want %d", acc.Cursor, want)
	}
	if c.MentionOverlay != nil {
		t.Fatal("overlay still open after image accept")
	}
}

func TestOverlayRowsFromMentionListsEveryCandidate(t *testing.T) {
	o := &MentionOverlay{Active: true, Visible: []MentionCandidate{
		{Path: "internal/", IsDir: true},
		{Path: "main.go"},
	}, SelectedIdx: 1}
	rows := overlayRowsFromMention(o)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].Lead+rows[0].Text != "+ internal/" || rows[0].Selected {
		t.Fatalf("row0 = %#v", rows[0])
	}
	if rows[1].Lead+rows[1].Text != "+ main.go" || !rows[1].Selected {
		t.Fatalf("row1 = %#v", rows[1])
	}
}

func TestMentionOverlayMoveSelectionWraps(t *testing.T) {
	o := &MentionOverlay{Active: true, Visible: []MentionCandidate{{Path: "a"}, {Path: "b"}, {Path: "c"}}}
	o.MoveSelection(-1)
	if o.SelectedIdx != 2 {
		t.Fatalf("up from 0: got %d, want 2", o.SelectedIdx)
	}
	o.MoveSelection(1)
	if o.SelectedIdx != 0 {
		t.Fatalf("down from 2: got %d, want 0", o.SelectedIdx)
	}
}

func TestNoExternalLegacyTUIImports(t *testing.T) {
	repoRoot := findRepoRoot(t)
	var offenders []string

	err := filepath.WalkDir(filepath.Join(repoRoot, "pkg"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(repoRoot, path)
		rel = filepath.ToSlash(rel)
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			spec := strings.Trim(imp.Path.Value, "\"")
			if strings.Contains(spec, "/internal/forebraintui") || strings.Contains(spec, "/internal/tui") {
				offenders = append(offenders, rel+" -> "+spec)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
	if len(offenders) == 0 {
		return
	}
	var b bytes.Buffer
	b.WriteString("legacy TUI imports detected:\n")
	for _, item := range offenders {
		b.WriteString(" - ")
		b.WriteString(item)
		b.WriteByte('\n')
	}
	t.Fatal(b.String())
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if fileExists(filepath.Join(cur, "go.mod")) {
			return cur
		}
		next := filepath.Dir(cur)
		if next == cur {
			t.Fatalf("repo root not found from %s", wd)
		}
		cur = next
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func codeModelID(version string) string {
	return "gpt-" + version + "-co" + "dex"
}

func mcLocalTexts(state *streamState) []string {
	return state.sessionQueue().Preview().Steers
}

// Simulate the screenshot: user repeatedly edits the last queued steer and
// resubmits with Enter, while the agent is actively working (draining steers at
// tool boundaries). interactive=true to match the real composer.
func TestMultiCycleEditAccumulates(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	edits := []string{
		"auto fix and commit",
		"auto fix and commits",
		"auto fix and commit and push",
		"auto fix and commit and push to remote",
	}

	// First queue.
	dispatch(inputEvent{kind: inputEventLine, line: edits[0]})
	t.Logf("cycle 0 queue: local=%v rt=%d", mcLocalTexts(state), len(session.rt.Snapshot()))

	for i := 1; i < len(edits); i++ {
		// Agent works between user actions: drain delivers pending steers.
		session.rt.DrainSteers()
		// User recalls last queued message to edit it.
		dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
		// User edits and resubmits with Enter.
		dispatch(inputEvent{kind: inputEventDraft, draft: edits[i], cursor: 0})
		dispatch(inputEvent{kind: inputEventLine, line: edits[i]})
		t.Logf("cycle %d: local=%v rt=%d", i, mcLocalTexts(state), len(session.rt.Snapshot()))
	}

	got := mcLocalTexts(state)
	if len(got) != 1 {
		t.Fatalf("expected queue to hold a single edited message, accumulated %d: %v", len(got), got)
	}
}

// Without a drain in between, every edit-hotkey recalls the steer it just
// queued, so repeated edit/resubmit cycles replace one message instead of
// stacking a new copy per cycle — in both the local mirror and the runtime.
func TestMultiCycleEditNoDrainReplacesPendingSteer(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}
	dispatch(inputEvent{kind: inputEventLine, line: "v0"})
	for i := 1; i <= 4; i++ {
		dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
		txt := "v" + string(rune('0'+i))
		dispatch(inputEvent{kind: inputEventDraft, draft: txt, cursor: 0})
		dispatch(inputEvent{kind: inputEventLine, line: txt})
		t.Logf("cycle %d: local=%v rt=%d", i, mcLocalTexts(state), len(session.rt.Snapshot()))
	}
	if got := mcLocalTexts(state); len(got) != 1 || got[0] != "v4" {
		t.Fatalf("expected the queue to hold only the newest edit, got %v", got)
	}
	if got := len(session.rt.Snapshot()); got != 1 {
		t.Fatalf("expected the runtime queue to match the mirror, got %d entries", got)
	}
	_ = run.TurnInputModeSteer
	_ = llm.Text
}

// rtSession backs the steer surface on a real TurnInputRuntime attached to the
// conversation's queue, exactly like the production ChatSession, so divergence
// between the queue and its runtime is observable.
type rtSession struct {
	*fakeSession
	rt *run.TurnInputRuntime
}

func newRTSession() *rtSession {
	s := &rtSession{fakeSession: &fakeSession{}}
	s.rt = run.NewTurnInputRuntime()
	s.SurfaceInputQueue("s1").Attach(s.rt)
	return s
}

func localSteerTexts(state *streamState) []string {
	return state.sessionQueue().Preview().Steers
}

// An undelivered pending steer is recalled by the queue-edit shortcut: it is
// retracted from the runtime and pulled back into the composer, so the preview's
// "edit last queued message" hint is honest for the pending-steer section.
func TestEditPendingSteerNoDrainRecallsSteerForEditing(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs"})
	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})

	if got := localSteerTexts(state); len(got) != 0 {
		t.Fatalf("recalled steer must leave the queue, got %v", got)
	}
	for _, entry := range session.rt.Snapshot() {
		if entry.Mode == run.TurnInputModeSteer {
			t.Fatalf("recalled steer must be retracted from the runtime, got %#v", entry)
		}
	}
	if state.composer.DraftText != "auto fix all bugs" {
		t.Fatalf("expected steer restored to composer, got %q", state.composer.DraftText)
	}
}

func TestDeliveredPendingSteerIsReconciledBeforeNewSteer(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	// User queues a steer while the agent works.
	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs"})
	// Agent hits a tool boundary and delivers the steer to the model.
	if delivered := session.rt.DrainSteers(); len(delivered) != 1 {
		t.Fatalf("expected 1 delivered steer, got %d", len(delivered))
	}
	// User submits a distinct follow-up after the original steer was delivered.
	dispatch(inputEvent{kind: inputEventDraft, draft: "auto fix all bugs and commit", cursor: 0})
	dispatch(inputEvent{kind: inputEventLine, line: "auto fix all bugs and commit"})

	got := localSteerTexts(state)
	if len(got) != 1 || got[0] != "auto fix all bugs and commit" {
		t.Fatalf("delivered steer was not reconciled — got duplicate queue: %v", got)
	}
}

func TestPendingSteerPreviewDropsDeliveredSteerAndKeepsNewOne(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "review后提交代码"})
	// Agent delivers it at a tool boundary, so it is no longer recallable and the
	// next message is queued alongside nothing.
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})
	dispatch(inputEvent{kind: inputEventDraft, draft: "review后修复问题并提交代码", cursor: len([]rune("review后修复问题并提交代码"))})
	dispatch(inputEvent{kind: inputEventLine, line: "review后修复问题并提交代码"})

	preview := state.composerPendingInputPreview()
	if len(preview.PendingSteers) != 1 {
		t.Fatalf("expected only the undelivered pending steer, got %#v", preview.PendingSteers)
	}
	if preview.PendingSteers[0] != "review后修复问题并提交代码" {
		t.Fatalf("unexpected pending steer preview: %#v", preview.PendingSteers)
	}
	// The delivered one moved into the transcript rather than vanishing.
	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || got[0] != "review后提交代码" {
		t.Fatalf("delivered steer missing from transcript: %#v", got)
	}
}

// Once the runtime has drained a steer it is on its way to the model, so the
// recall shortcut must not hand the user an editable copy of it.
func TestEditDeliveredPendingSteerLeavesSteerUntouched(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	dispatch(inputEvent{kind: inputEventLine, line: "review后提交代码"})
	// The queue hook mirrors production: the surface renders the delivered
	// steers as soon as the delivery notification lands.
	session.SurfaceInputQueue("s1").SetChangeHook(func() {
		deliveries, peers := state.takeDeliveredSteersForDisplay()
		renderDeliveredInputCards(renderer, peers)
		renderDeliveredSteerMessages(renderer, deliveries)
	})
	session.rt.DrainSteers()

	dispatch(inputEvent{kind: inputEventHotkey, hotkey: hotkeyEditLastQueued})

	if got := strings.TrimSpace(state.composer.DraftText); got != "" {
		t.Fatalf("delivered steer must not be restored to composer, got %q", got)
	}
	if got := localSteerTexts(state); len(got) != 0 {
		t.Fatalf("delivered steer must leave the preview, got %v", got)
	}
	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || got[0] != "review后提交代码" {
		t.Fatalf("delivered steer missing from transcript: %#v", got)
	}
}

// End-to-end through the real composer: a steer carrying an image and a folded
// large paste must reach the transcript in its composer form. The model-facing
// text has the image placeholder stripped and the paste expanded, so rendering
// that instead would drop the image entirely (an image-only steer would render
// nothing at all) and dump the whole paste into history.
func TestDeliveredSteerTranscriptKeepsImageAndPastePlaceholders(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "clip.png")
	writeTinyPNG(t, imagePath)
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	pasted := strings.Repeat("payload", 200)
	dispatch(inputEvent{kind: inputEventPaste, paste: pasted})
	placeholder := strings.TrimSpace(state.composer.PendingPastes[0].Placeholder)
	state.appendImageAttachment(InputAttachment{Path: imagePath, MIMEType: "image/png", Label: "clip.png"})
	line := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: line, cursor: len([]rune(line))})
	dispatch(inputEvent{kind: inputEventLine, line: line})

	// Agent reaches a tool boundary and hands the steer to the model.
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventMouseMove})

	got := deliveredSteerTranscript(t, renderer)
	if len(got) != 1 {
		t.Fatalf("expected the delivered steer in the transcript, got %#v", got)
	}
	if !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("image placeholder missing from transcript: %q", got[0])
	}
	if !strings.Contains(got[0], placeholder) {
		t.Fatalf("paste placeholder %q missing from transcript: %q", placeholder, got[0])
	}
	if strings.Contains(got[0], pasted) {
		t.Fatalf("expanded paste leaked into transcript: %q", got[0])
	}
}

// An image-only steer has no model-facing text whatsoever, so it is the case
// that vanished outright: nothing left the queue into the transcript and the
// user could only conclude the message had been dropped.
func TestDeliveredImageOnlySteerReachesTranscript(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "clip.png")
	writeTinyPNG(t, imagePath)
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	var out bytes.Buffer
	renderer := NewRenderer(&out, &out)
	dispatch := func(ev inputEvent) {
		handleActiveRunInput(context.Background(), session, renderer, nil, state, nil, ev, nil)
	}

	state.appendImageAttachment(InputAttachment{Path: imagePath, MIMEType: "image/png", Label: "clip.png"})
	line := state.composer.DraftText
	dispatch(inputEvent{kind: inputEventDraft, draft: line, cursor: len([]rune(line))})
	dispatch(inputEvent{kind: inputEventLine, line: line})

	if preview := session.SurfaceInputQueue("s1").Preview(); len(preview.Steers) != 1 || preview.Steers[0] != "[Image #1]" {
		t.Fatalf("expected one text-less pending steer, got %#v", preview.Steers)
	}
	session.rt.DrainSteers()
	dispatch(inputEvent{kind: inputEventMouseMove})

	if got := deliveredSteerTranscript(t, renderer); len(got) != 1 || !strings.Contains(got[0], "[Image #1]") {
		t.Fatalf("expected image-only steer in transcript, got %#v", got)
	}
}

// Reconciliation must keep the undelivered tail when only some steers were
// delivered: queue A then B, deliver both, queue C, then reconcile.
func TestReconcilePendingSteersKeepsUndeliveredSuffix(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A"})
	session.enqueueSteer("s1", ComposerSubmission{Text: "B", Parts: []llm.ContentPart{llm.Text("B")}, DisplayText: "B"})
	// The run delivers A and B at a tool boundary; C was typed after it.
	session.rt.DrainSteers()
	session.enqueueSteer("s1", ComposerSubmission{Text: "C", Parts: []llm.ContentPart{llm.Text("C")}, DisplayText: "C"})

	delivered := state.takeDeliveredSteers()
	if len(delivered) != 2 || delivered[0].DisplayText != "A" || delivered[1].DisplayText != "B" {
		t.Fatalf("expected the delivered prefix handed back, got %#v", delivered)
	}

	if got := localSteerTexts(state); len(got) != 1 || got[0] != "C" {
		t.Fatalf("expected only undelivered suffix [C], got %v", got)
	}
}

// When no run is active, the delivered-drain path leaves the queued steers
// untouched so other lifecycle code (turn-boundary decisions, interrupt
// resubmit) keeps working.
func TestReconcilePendingSteersNoopWhenInactive(t *testing.T) {
	session := newRTSession()
	state := &streamState{sessionID: "s1", session: session}
	session.enqueueSteer("s1", ComposerSubmission{
		Text: "A", Parts: []llm.ContentPart{llm.Text("A")}, DisplayText: "A",
	})
	// The turn ended: no runtime is attached, so nothing can be delivered.
	session.SurfaceInputQueue("s1").Detach()
	if got := state.takeDeliveredSteers(); len(got) != 0 {
		t.Fatalf("expected nothing delivered while inactive, got %v", got)
	}
	if got := localSteerTexts(state); len(got) != 1 {
		t.Fatalf("expected queue untouched when inactive, got %v", got)
	}
}
