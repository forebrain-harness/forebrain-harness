package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// fakeMemoryLibrary backs the panel's tests with a real temporary library
// through the shared FileService, so the keys the tests send read and write
// files the way the panel will.
type fakeMemoryLibrary struct {
	roots      *memory.Roots
	projectKey string
	resets     []string
	noteTitles []string
	notePaths  []string
}

func newFakeMemoryLibrary(t *testing.T) (*fakeMemoryLibrary, memory.Root, memory.Root) {
	t.Helper()
	roots, err := memory.ResolveRootsForAgent(strings.Join([]string{t.TempDir(), "workspace"}, "/"))
	require.NoError(t, err)
	global := roots.Scope(memory.GlobalScope())
	project := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: "-Test-memfiles"})
	for _, root := range []memory.Root{global, project} {
		require.NoError(t, os.MkdirAll(root.MemoryRoot, 0o755))
	}
	return &fakeMemoryLibrary{roots: &roots, projectKey: "-Test-memfiles"}, global, project
}

func (f *fakeMemoryLibrary) scope(scope string) (memory.FileScope, error) {
	switch scope {
	case memoryScopeProject:
		projectScope, ok := memory.ProjectScope(f.projectKey)
		if !ok {
			return memory.FileScope{}, ErrNotAMemoryScope
		}
		return memory.FileScope{Root: f.roots.Scope(projectScope), Name: memoryScopeProject}, nil
	case memoryScopeGlobal:
		return memory.FileScope{Root: f.roots.Scope(memory.GlobalScope()), Name: memoryScopeGlobal}, nil
	}
	return memory.FileScope{}, ErrNotAMemoryScope
}

// ErrNotAMemoryScope is what an unknown scope name answers.
var ErrNotAMemoryScope = errNotAMemoryScope{}

type errNotAMemoryScope struct{}

func (errNotAMemoryScope) Error() string { return "unknown memory scope" }

// ListMemoryFiles mirrors the session's own answer: every page of the scope's
// listing, newest updated first, the way ChatSession serves it.
func (f *fakeMemoryLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return listAllMemoryFiles(memory.FileService{}, fileScope)
}

func (f *fakeMemoryLibrary) ReadMemoryFile(scope, rel string) (memory.FileContent, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return memory.FileContent{}, err
	}
	return memory.FileService{}.Read(fileScope, rel)
}

func (f *fakeMemoryLibrary) WriteMemoryFile(scope, rel string, content []byte) error {
	fileScope, err := f.scope(scope)
	if err != nil {
		return err
	}
	return memory.FileService{}.Write(fileScope, rel, content)
}

func (f *fakeMemoryLibrary) DeleteMemoryFile(scope, rel string) error {
	fileScope, err := f.scope(scope)
	if err != nil {
		return err
	}
	return memory.FileService{}.Delete(fileScope, rel)
}

func (f *fakeMemoryLibrary) NewMemoryNoteRelPath(scope, title string) (string, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return "", err
	}
	f.noteTitles = append(f.noteTitles, title)
	rel, err := memory.FileService{}.NewNoteRelPath(fileScope, title, time.Now())
	if err == nil {
		f.notePaths = append(f.notePaths, rel)
	}
	return rel, err
}

// ResetMemories clears the asked scope's files and records the ask; a scoped
// reset never touches the other scope.
func (f *fakeMemoryLibrary) ResetMemories(_ context.Context, scope string) error {
	f.resets = append(f.resets, scope)
	names := []string{scope}
	if scope == "all" {
		names = []string{memoryScopeProject, memoryScopeGlobal}
	}
	for _, name := range names {
		fileScope, err := f.scope(name)
		if err != nil {
			return err
		}
		if err := memory.Clear(fileScope.Root); err != nil {
			return err
		}
	}
	return nil
}

func writeMemoryTestFile(t *testing.T, root memory.Root, rel, content string) {
	t.Helper()
	path := root.MemoryRoot + "/" + rel
	require.NoError(t, os.MkdirAll(root.MemoryRoot+"/"+dirOf(rel), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

func dirOf(rel string) string {
	if i := strings.LastIndex(rel, "/"); i >= 0 {
		return rel[:i]
	}
	return "."
}

// TestSlashPanelLayoutUnchangedWithoutTail pins the invariant the tail region
// adds without changing anything for the panels that carry none: with no
// tail, the layout is exactly the head, a blank, the body, a blank and the
// hint it always laid out.
func TestSlashPanelLayoutUnchangedWithoutTail(t *testing.T) {
	b := newPanelBuilder()
	b.title("Title")
	b.selectable(true, "", "first row")
	b.selectable(false, "", "second row")
	b.hint("esc to close")
	p := b.panel()
	require.Empty(t, p.tail)

	layout := p.layout(60, 0, 0, false)
	require.Equal(t, []string{
		"  " + panelTitleStyle.Render("Title"),
		"",
		panelCursor + "first row",
		"  second row",
		"",
		"  " + panelHintStyle.Render("esc to close"),
	}, layout.lines)
}

// TestSlashPanelTailIsFixedAndHittable pins the tail region's own contract:
// it renders whole after the scrolling body and before the hint at any body
// scroll, and its rows carry the panel's clickable regions wherever the body
// has scrolled.
func TestSlashPanelTailIsFixedAndHittable(t *testing.T) {
	b := newPanelBuilder()
	for i := 0; i < 20; i++ {
		b.selectable(i == 0, "", strings.Repeat("row ", 1)+string(rune('a'+i)))
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	b.tailSelectable(false, "New note")
	b.tailSelectable(true, "Reset memory")
	b.tailHit(0, 4096, "reset")
	b.hint("esc to close")
	p := b.panel()

	atTop := p.layout(60, 12, 0, false)
	atBottom := p.layout(60, 12, atTop.maxTop, false)
	// The tail's two lines sit right before the hint, in both scrolls.
	tailLines := func(layout panelLayout) []string {
		return layout.lines[len(layout.lines)-3 : len(layout.lines)-1]
	}
	require.Contains(t, tailLines(atTop)[1], "Reset memory")
	require.Equal(t, tailLines(atTop), tailLines(atBottom), "the tail never scrolls with the body")
	require.True(t, strings.HasSuffix(atTop.lines[len(atTop.lines)-1], "esc to close"))

	// The tail hit lands on the tail row it was marked on, in both scrolls.
	var tailHitTop, tailHitBottom *panelHit
	for i := range atTop.hits {
		if atTop.hits[i].action == "reset" {
			tailHitTop = &atTop.hits[i]
		}
	}
	for i := range atBottom.hits {
		if atBottom.hits[i].action == "reset" {
			tailHitBottom = &atBottom.hits[i]
		}
	}
	require.NotNil(t, tailHitTop)
	require.NotNil(t, tailHitBottom)
	require.Contains(t, atTop.lines[tailHitTop.line], "Reset memory")
	require.Contains(t, atBottom.lines[tailHitBottom.line], "Reset memory")

	// A body row the scroll took out of view is not hittable; the focused
	// first row is.
	for _, hit := range atBottom.hits {
		if hit.action == "reset" {
			continue
		}
		require.NotContains(t, atBottom.lines[hit.line], "row a")
	}
}

func memoryPanelWithLibrary(t *testing.T, lib *fakeMemoryLibrary) *memoryPanel {
	t.Helper()
	m := &memoryPanel{lib: lib}
	m.refresh()
	return m
}

// TestMemoriesPanelTabsShowCountsWithoutTitle pins the header: the tab bar
// with both scopes' visible counts is the whole header — no title row — while
// the reset screen carries the single heading and no tabs at all.
func TestMemoriesPanelTabsShowCountsWithoutTitle(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, global, "MEMORY.md", "# global")
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, project, "notes/one.md", "one")
	m := memoryPanelWithLibrary(t, lib)

	p := m.listPanel()
	require.Len(t, p.head, 1, "tabs are the header: no title row beside them")
	require.Contains(t, p.head[0].chips[0], "Project 2")
	require.Contains(t, p.head[0].chips[1], "Global 1")

	m.screen = memoryScreenReset
	m.resetCursor = 0
	rp := m.resetPanel()
	require.Empty(t, rp.head[0].chips, "the reset screen has no tabs")
	require.Equal(t, "Reset memories", rp.head[0].text)
	// No duplicate title inside the body.
	for _, line := range rp.body {
		require.NotEqual(t, "Reset memories", line.text)
	}
}

// TestMemoriesPanelListHasOnlyFilesAndTailHasActions pins the separation the
// owner ruled: the file list holds only files, and the actions live in the
// fixed region below it.
func TestMemoriesPanelListHasOnlyFilesAndTailHasActions(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project prefs")
	writeMemoryTestFile(t, project, "notes/habit.md", "prefers short answers")
	m := memoryPanelWithLibrary(t, lib)

	p := m.listPanel()
	require.Len(t, p.body, 4, "two file rows, each with its preview line")
	for _, line := range p.body {
		require.NotEqual(t, "New note", line.text)
		require.NotEqual(t, "Reset memory", line.text)
		require.NotEqual(t, "Actions", line.text)
	}
	require.Len(t, p.tail, 3, "the Actions heading and the two actions")
	require.Equal(t, "Actions", p.tail[0].text)
	require.Equal(t, "New note", p.tail[1].text)
	require.Equal(t, "Reset memory", p.tail[2].text)
}

// TestMemoriesPanelEmptyScopeShowsOnlyNewNote pins the empty scope: the
// empty-state line, and only New note in the actions — nothing to reset.
func TestMemoriesPanelEmptyScopeShowsOnlyNewNote(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)
	m := memoryPanelWithLibrary(t, lib)

	p := m.listPanel()
	require.Len(t, p.body, 1)
	require.Equal(t, "No memory files yet", p.body[0].text)
	require.Len(t, p.tail, 2)
	require.Equal(t, "Actions", p.tail[0].text)
	require.Equal(t, "New note", p.tail[1].text)
	require.Len(t, m.listActions(), 1)
}

// TestMemoriesPanelDetailCoreHasNoDelete pins the detail screen's actions: a
// core file offers Edit and Clear content and never a delete, a note offers
// Edit and Delete note.
func TestMemoriesPanelDetailCoreHasNoDelete(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# core")
	writeMemoryTestFile(t, project, "notes/disposable.md", "bye")
	m := memoryPanelWithLibrary(t, lib)

	m.openDetail(m.files[0][0])
	require.Equal(t, memoryScreenDetail, m.screen)
	require.True(t, m.row.Core)
	p := m.detailPanel()
	require.Len(t, p.tail, 3)
	require.Equal(t, "Edit", p.tail[1].text)
	require.Equal(t, "Clear content", p.tail[2].text)
	for _, line := range p.tail {
		require.NotEqual(t, "Delete note", line.text)
	}

	m.openDetail(m.files[0][1])
	require.False(t, m.row.Core)
	p = m.detailPanel()
	require.Len(t, p.tail, 3)
	require.Equal(t, "Delete note", p.tail[2].text)
	for _, line := range p.tail {
		require.NotEqual(t, "Clear content", line.text)
	}
}

// --- the loop-driven tests ------------------------------------------------
//
// Each drives one panel over a pipe, the way the raw-selector tests do.

type memoryPanelKeys []memoryPanelKey

type memoryPanelKey struct {
	bytes []byte
	wait  time.Duration
}

var (
	memKeyEnter = memoryPanelKey{bytes: []byte{'\r'}}
	memKeyUp    = memoryPanelKey{bytes: []byte{0x1b, '[', 'A'}, wait: 80 * time.Millisecond}
	memKeyDown  = memoryPanelKey{bytes: []byte{0x1b, '[', 'B'}, wait: 80 * time.Millisecond}
	memKeyEsc   = memoryPanelKey{bytes: []byte{0x1b}, wait: 80 * time.Millisecond}
	memKeyTab   = memoryPanelKey{bytes: []byte{'\t'}, wait: 80 * time.Millisecond}
	memKeyCtrlS = memoryPanelKey{bytes: []byte{0x13}, wait: 80 * time.Millisecond}
)

func memKeyText(s string) memoryPanelKey {
	return memoryPanelKey{bytes: []byte(s), wait: 40 * time.Millisecond}
}

// driveMemoryPanel opens the panel over a pipe, feeds it keys after the modal
// has taken the input, and hands the closed panel's library back.
func driveMemoryPanel(t *testing.T, lib *fakeMemoryLibrary, keys memoryPanelKeys) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	sel := newRawSelector(r, nil)
	done := make(chan error, 1)
	go func() {
		done <- sel.SelectMemoryLibrary(lib)
	}()
	// The modal drains what queued before it owned the input; only keys sent
	// after the open are panel input.
	time.Sleep(250 * time.Millisecond)
	for _, key := range keys {
		_, err := w.Write(key.bytes)
		require.NoError(t, err)
		time.Sleep(key.wait)
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the memory panel never closed")
	}
	_ = w.Close()
}

// TestMemoriesPanelEditorCtrlSSaves opens a core file, types a line and saves
// it with Ctrl+S: the file holds the edit and no other file moved.
func TestMemoriesPanelEditorCtrlSSaves(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, global, "MEMORY.md", "# global")

	// Enter opens the file's detail, Enter again opens the editor.
	driveMemoryPanel(t, lib, memoryPanelKeys{
		memKeyEnter, memKeyEnter,
		memKeyText("- appended"),
		memKeyCtrlS,
		memKeyEsc, memKeyEsc,
	})
	content, err := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# project- appended", content.Content)
	require.True(t, content.Core)
	kept, err := lib.ReadMemoryFile(memoryScopeGlobal, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# global", kept.Content)
}

// TestMemoriesPanelEditorEscDirtyAsksBeforeDiscard pins the discard gate: Esc
// on a dirty editor asks, the cursor starts on Keep editing, and confirming
// the default keeps the edit.
func TestMemoriesPanelEditorEscDirtyAsksBeforeDiscard(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")

	driveMemoryPanel(t, lib, memoryPanelKeys{
		memKeyEnter, memKeyEnter,
		memKeyText("x"),
		memKeyEsc,       // dirty: the confirm opens
		memKeyEnter,     // Enter on the default (Keep editing) returns to the editor
		memKeyText("y"), // still editing
		memKeyCtrlS,     // saves what was kept
		memKeyEsc, memKeyEsc,
	})
	content, err := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# projectxy", content.Content, "the default kept the edit and the save landed it")
}

// TestMemoriesPanelNewNoteUsesSharedPath writes a note through the panel and
// pins that its path comes from the shared service: the store's own stamped
// name in the store's only note directory, byte-identical to what the session
// answers, never a name the panel built.
func TestMemoriesPanelNewNoteUsesSharedPath(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)

	driveMemoryPanel(t, lib, memoryPanelKeys{
		memKeyEnter, // the empty scope's only action: New note
		memKeyText("Deploy freeze"),
		memKeyEnter, // the title accepted, the content editor opens
		memKeyText("remember the freeze"),
		memKeyCtrlS,
		memKeyEsc,
	})
	require.Len(t, lib.noteTitles, 1)
	require.Equal(t, "Deploy freeze", lib.noteTitles[0])
	require.Len(t, lib.notePaths, 1)
	rel := lib.notePaths[0]
	require.Regexp(t, regexp.MustCompile(
		`^extensions/ad_hoc/notes/\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-deploy-freeze\.md$`), rel)
	content, err := lib.ReadMemoryFile(memoryScopeProject, rel)
	require.NoError(t, err)
	require.Equal(t, "remember the freeze", content.Content)
	require.False(t, content.Core)
}

// TestMemoriesPanelResetDefaultsToProjectAndKeepsOtherScope pins the reset
// screen: the cursor starts on This project's memories (Enter confirms
// exactly that), and the project reset leaves every global file standing.
func TestMemoriesPanelResetDefaultsToProjectAndKeepsOtherScope(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, project, "notes/one.md", "one")
	writeMemoryTestFile(t, global, "MEMORY.md", "# global")
	writeMemoryTestFile(t, global, "notes/pref.md", "prefers short answers")

	// Two project files, so the actions sit at rows 2 and 3.
	require.Len(t, memoryPanelWithLibrary(t, lib).files[0], 2)
	driveMemoryPanel(t, lib, memoryPanelKeys{
		memKeyDown, memKeyDown, memKeyDown, // the Reset memory action
		memKeyEnter, // the reset screen opens
		memKeyEnter, // Enter on the default: This project's memories
		memKeyEsc,
	})
	require.Equal(t, []string{memoryScopeProject}, lib.resets)

	_, err := os.Stat(project.MemoryRoot + "/MEMORY.md")
	require.True(t, os.IsNotExist(err), "the project scope was cleared")
	_, err = os.Stat(project.MemoryRoot + "/notes/one.md")
	require.True(t, os.IsNotExist(err))
	kept, err := lib.ReadMemoryFile(memoryScopeGlobal, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# global", kept.Content, "a project reset never touches the global scope")
	kept, err = lib.ReadMemoryFile(memoryScopeGlobal, "notes/pref.md")
	require.NoError(t, err)
	require.Equal(t, "prefers short answers", kept.Content)
}

// TestMemoriesPanelHintsMatchPrototype pins the four footers word for word
// from the prototype.
func TestMemoriesPanelHintsMatchPrototype(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	m := memoryPanelWithLibrary(t, lib)
	require.Equal(t, "↑/↓ to navigate enter to open tab to switch esc to close", m.listPanel().hint)

	m.openDetail(m.files[0][0])
	require.Equal(t, "↑/↓ to navigate enter to choose esc to go back", m.detailPanel().hint)

	m.openEditor(m.content)
	require.Equal(t, "ctrl+s to save esc to go back", m.editorPanel().hint)

	m.screen = memoryScreenReset
	m.resetCursor = 0
	require.Equal(t, "↑/↓ to navigate enter to confirm esc to go back", m.resetPanel().hint)

	_ = global
}

// TestChatSessionResetMemoriesScopesNeverCross drives the real ChatSession
// implementation over a real store and roots: a scoped reset clears its own
// scope's files and store rows and never touches the other scope, and "all"
// clears both.
func TestChatSessionResetMemoriesScopesNeverCross(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, "main")
	const projectKey = "-Test-memreset"
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: projectKey}}
	session := sessionEnv{Home: home, SQL: db, MemoryStore: store, Runner: runner}.session()

	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(runner.StateRoot()))
	require.NoError(t, err)
	projectRoot := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: projectKey})
	globalRoot := roots.Scope(memory.GlobalScope())
	writeMemoryTestFile(t, projectRoot, "MEMORY.md", "# project")
	writeMemoryTestFile(t, globalRoot, "MEMORY.md", "# global")

	// A project reset clears the project scope and leaves global standing.
	require.NoError(t, session.ResetMemories(ctx, memoryScopeProject))
	_, err = os.Stat(projectRoot.MemoryRoot + "/MEMORY.md")
	require.True(t, os.IsNotExist(err))
	kept, err := os.ReadFile(globalRoot.MemoryRoot + "/MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# global", string(kept))

	// A global reset is the mirror image.
	writeMemoryTestFile(t, projectRoot, "MEMORY.md", "# project again")
	require.NoError(t, session.ResetMemories(ctx, memoryScopeGlobal))
	_, err = os.Stat(globalRoot.MemoryRoot + "/MEMORY.md")
	require.True(t, os.IsNotExist(err))
	kept, err = os.ReadFile(projectRoot.MemoryRoot + "/MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# project again", string(kept))

	// "all" clears both.
	require.NoError(t, session.ResetMemories(ctx, "all"))
	_, err = os.Stat(projectRoot.MemoryRoot + "/MEMORY.md")
	require.True(t, os.IsNotExist(err))
	_, err = os.Stat(globalRoot.MemoryRoot + "/MEMORY.md")
	require.True(t, os.IsNotExist(err))

	// An unknown scope is an error, never a guess.
	require.Error(t, session.ResetMemories(ctx, "bogus"))
}

// memoryPanelClickFixture builds the scrolled-click scene: 60 project files
// on disk (the listing serves every one of them across its pages), the panel
// over a viewport-mode renderer whose overlay state says the paint showed the
// body from top, at the test's pinned terminal size.
func memoryPanelClickFixture(t *testing.T, top int) (*memoryPanel, *Renderer, func()) {
	t.Helper()
	setForcedTermSize(120, 40)
	lib, _, project := newFakeMemoryLibrary(t)
	for i := 0; i < 60; i++ {
		writeMemoryTestFile(t, project, fmt.Sprintf("notes/file-%02d.md", i), fmt.Sprintf("body %d", i))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], 60, "a scope past one page is listed whole: every file is reachable")
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	renderer.viewportMode = true
	renderer.overlayActive = true
	panel := m.currentPanel()
	renderer.overlayPanel = &panel
	renderer.overlayScrollOffset = top
	m.sel = &rawSelector{renderer: renderer, mu: renderer.Mu(), composer: renderer}
	return m, renderer, func() { setForcedTermSize(0, 0) }
}

// TestMemoriesPanelClickAfterScrollResolvesVisibleRow pins the scrolled
// click: after the body window has scrolled (the renderer's overlay scroll
// offset at 5), a click on a visible file row's painted line opens that row —
// not the row that sits at the same line in an unscrolled layout.
func TestMemoriesPanelClickAfterScrollResolvesVisibleRow(t *testing.T) {
	const top = 5
	m, _, cleanup := memoryPanelClickFixture(t, top)
	defer cleanup()

	want := 7 // a visible row strictly below the window's first
	painted := m.currentPanel().layout(m.sel.panelWidth(), m.sel.panelRows(), top, false)
	var hitLine, hitCol int
	found := false
	for _, hit := range painted.hits {
		if hit.action == "open:"+strconv.Itoa(want) {
			hitLine, hitCol, found = hit.line, hit.col, true
			break
		}
	}
	require.True(t, found, "row %d is inside the window and must be clickable", want)

	m.placeClick(hitLine, hitCol)
	require.Equal(t, memoryScreenDetail, m.screen, "the click opened the detail")
	require.Equal(t, m.files[0][want].Path, m.row.Path,
		"the click must open row %d, the row the painted window showed at that line", want)
}

// TestMemoriesPanelClickOnTailStaysExactWhenScrolled pins the tail's
// exactness under scroll: the New note tail row fires wherever the body has
// scrolled, and — with no painted panel to read and the cursor on the tail —
// a body hit on the unknown window is refused instead of guessed.
func TestMemoriesPanelClickOnTailStaysExactWhenScrolled(t *testing.T) {
	const top = 5
	m, renderer, cleanup := memoryPanelClickFixture(t, top)
	defer cleanup()

	painted := m.currentPanel().layout(m.sel.panelWidth(), m.sel.panelRows(), top, false)
	var hitLine, hitCol int
	found := false
	for _, hit := range painted.hits {
		if hit.action == "new" {
			hitLine, hitCol, found = hit.line, hit.col, true
			break
		}
	}
	require.True(t, found, "the New note tail row must be clickable")

	m.placeClick(hitLine, hitCol)
	require.Equal(t, memoryScreenNewNote, m.screen, "the tail click opened the new-note form")

	// No painted panel to read: the cursor sits on the tail (no body focus)
	// and the body is longer than the window, so a body hit on the unknown
	// window is refused — while the tail hit on its stable line still fires.
	renderer.overlayActive = false
	renderer.overlayPanel = nil
	m.screen = memoryScreenList
	m.cursor = len(m.files[0]) // the New note action; no body row is focused
	unknown := m.currentPanel().layout(m.sel.panelWidth(), m.sel.panelRows(), 0, false)
	var bodyLine, bodyCol int
	for _, hit := range unknown.hits {
		if strings.HasPrefix(hit.action, "open:") {
			bodyLine, bodyCol = hit.line, hit.col
			break
		}
	}
	m.placeClick(bodyLine, bodyCol)
	require.Equal(t, memoryScreenList, m.screen, "a body hit on an unknown window is refused")

	m.placeClick(hitLine, hitCol)
	require.Equal(t, memoryScreenNewNote, m.screen, "the tail hit is exact whatever the body window is")
}

// --- plan 616: the /memories panel's title input, listing, hits, field and
// --- message state ---------------------------------------------------------

// failingListLibrary is the fake library with a listing that can be made to
// fail while every other call still reads and writes the real temporary
// library: the scene of a save whose refresh cannot read the listing back.
type failingListLibrary struct {
	*fakeMemoryLibrary
	fail bool
}

func (f *failingListLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	if f.fail {
		return memory.FilePage{}, fmt.Errorf("listing unavailable")
	}
	return f.fakeMemoryLibrary.ListMemoryFiles(scope)
}

// memoryPanelWithFailingList opens the panel over that library and hands back
// the switch that makes the next listing call fail.
func memoryPanelWithFailingList(t *testing.T, lib *fakeMemoryLibrary) (*memoryPanel, *failingListLibrary) {
	t.Helper()
	failer := &failingListLibrary{fakeMemoryLibrary: lib}
	m := &memoryPanel{lib: failer}
	m.refresh()
	return m, failer
}

// TestMemoriesPanelNewNoteTitleEditsAndMovesByRune pins the note title as
// text: typing, pasting and the arrow/home/end keys work in runes, so a title
// written in Chinese stays whole and the caret names the rune it was moved to.
func TestMemoriesPanelNewNoteTitleEditsAndMovesByRune(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenNewNote
	press := func(k parsedKey) { m.newNoteKey(k) }
	runeKey := func(r rune) parsedKey { return parsedKey{kind: rawKeyRune, r: r} }

	press(runeKey('部'))
	press(runeKey('署'))
	require.Equal(t, "部署", m.noteTitle, "a title typed in Chinese stays valid text")
	require.Equal(t, 2, m.caret)

	press(parsedKey{kind: rawKeyLeft})
	require.Equal(t, 1, m.caret)
	press(runeKey('中'))
	require.Equal(t, "部中署", m.noteTitle, "a rune inserted mid-title splits it by rune, not by byte")
	require.Equal(t, 2, m.caret)

	press(parsedKey{kind: rawKeyHome})
	require.Equal(t, 0, m.caret)
	press(runeKey('「'))
	require.Equal(t, "「部中署", m.noteTitle)
	require.Equal(t, 1, m.caret)

	press(parsedKey{kind: rawKeyEnd})
	require.Equal(t, 4, m.caret)
	press(parsedKey{kind: rawKeyPaste, text: "终\n"})
	require.Equal(t, "「部中署终 ", m.noteTitle, "a pasted newline becomes a space in the single-line title")
	require.Equal(t, 6, m.caret)

	press(parsedKey{kind: rawKeyLeft})
	press(parsedKey{kind: rawKeyBackspace})
	require.Equal(t, "「部中署 ", m.noteTitle)
	require.Equal(t, 4, m.caret)

	press(parsedKey{kind: rawKeyRight})
	require.Equal(t, 5, m.caret, "→ moves one rune and stops at the end of the title")
}

// TestMemoriesPanelNewNoteTitleTypingClearsRefusal pins the refused-title line:
// it answers the Enter that was refused, and typing again takes it away.
func TestMemoriesPanelNewNoteTitleTypingClearsRefusal(t *testing.T) {
	lib, _, _ := newFakeMemoryLibrary(t)
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenNewNote
	m.newNoteKey(parsedKey{kind: rawKeyEnter})
	require.Equal(t, "Enter a title.", m.errMsg)
	require.Equal(t, memoryScreenNewNote, m.screen, "an empty title keeps the form open")

	m.newNoteKey(parsedKey{kind: rawKeyRune, r: 'a'})
	require.Empty(t, m.errMsg, "typing again drops the refusal the last Enter earned")
	require.Equal(t, "a", m.noteTitle)
}

// TestChatSessionListMemoryFilesServesEveryPageNewestFirst drives the session's
// own list answer over a real scope holding more files than one page: every
// file is served, newest updated first, so the panel's tab count and its rows
// can never disagree and a brand-new file is never missing from the answer.
func TestChatSessionListMemoryFilesServesEveryPageNewestFirst(t *testing.T) {
	home := t.TempDir()
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	store := memory.NewStore(db, "main")
	const projectKey = "-Test-memlist"
	runner := &run.Runner{Deps: &run.Deps{Home: home, WorkspaceRoot: filepath.Join(home, "workspace"), ProjectKey: projectKey}}
	session := sessionEnv{Home: home, SQL: db, MemoryStore: store, Runner: runner}.session()

	roots, err := memory.ResolveRootsForAgent(strings.TrimSpace(runner.StateRoot()))
	require.NoError(t, err)
	projectRoot := roots.Scope(memory.Scope{Kind: memory.ScopeProject, Key: projectKey})

	const count = 60
	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for i := 0; i < count; i++ {
		name := fmt.Sprintf("n-%02d.md", i)
		rel := "notes/" + name
		writeMemoryTestFile(t, projectRoot, rel, fmt.Sprintf("body %d", i))
		when := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(filepath.Join(projectRoot.MemoryRoot, "notes", name), when, when))
	}

	page, err := session.ListMemoryFiles(memoryScopeProject)
	require.NoError(t, err)
	require.Equal(t, count, page.Total)
	require.Len(t, page.Files, count, "a scope past one page is still served whole")
	seen := make(map[string]bool, count)
	for i, row := range page.Files {
		require.False(t, seen[row.Path], "row %d repeats %s", i, row.Path)
		seen[row.Path] = true
	}
	require.Equal(t, "notes/n-59.md", page.Files[0].Path, "the newest updated file leads the listing")
	require.Equal(t, "notes/n-00.md", page.Files[count-1].Path, "the oldest updated file closes it")
	require.Equal(t, "body 59", page.Files[0].Preview, "the first page's rows carry their previews")
	require.Equal(t, "body 9", page.Files[50].Preview, "the second page's rows carry theirs too")
}

// TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor pins what the
// panel does with a scope larger than one page: the listing serves every file
// newest first, a path the listing does not carry answers -1, and a note saved
// through the panel leaves the cursor on the note itself rather than on some
// older file's row.
func TestMemoriesPanelListServesEveryFileAndNewNoteLandsOnCursor(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	base := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	for i := 0; i < 60; i++ {
		name := fmt.Sprintf("n-%02d.md", i)
		rel := "notes/" + name
		writeMemoryTestFile(t, project, rel, fmt.Sprintf("body %d", i))
		when := base.Add(time.Duration(i) * time.Minute)
		require.NoError(t, os.Chtimes(filepath.Join(project.MemoryRoot, "notes", name), when, when))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], 60, "every file in the scope is reachable in the list")
	require.Equal(t, 60, m.counts[0])
	require.Equal(t, "notes/n-59.md", m.files[0][0].Path, "the newest updated file leads the listing")
	require.Equal(t, -1, m.indexOfFile("notes/not-in-the-listing.md"))

	m.screen = memoryScreenEditor
	m.editingRel = ""
	m.noteTitle = "Deploy freeze"
	m.value = []rune("remember the freeze")
	m.caret = len(m.value)
	m.saveEditor()
	require.Equal(t, memoryScreenList, m.screen)
	require.Len(t, lib.notePaths, 1)
	rel := lib.notePaths[0]
	require.Equal(t, "Saved "+rel, m.notice)
	require.Equal(t, 0, m.cursor, "the cursor sits on the note just saved")
	require.Equal(t, rel, m.files[0][m.cursor].Path)
	require.Equal(t, 61, m.counts[0])
}

// TestMemoriesPanelListHitsCoverLabelAndPreview pins each file row's whole area
// as one click target: the label line and the preview line under it both open
// the same file, and a row without a preview still has its label clickable.
func TestMemoriesPanelListHitsCoverLabelAndPreview(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project prefs")
	writeMemoryTestFile(t, project, "notes/quiet.md", "")
	m := memoryPanelWithLibrary(t, lib)

	p := m.listPanel()
	previewRows := 0
	for i, row := range m.files[m.tab] {
		action := "open:" + strconv.Itoa(i)
		var hitLines []int
		for _, hit := range p.hits {
			if hit.action == action {
				hitLines = append(hitLines, hit.line)
			}
		}
		require.NotEmpty(t, hitLines, "row %s has a click region", row.Path)
		require.Contains(t, p.body[hitLines[0]].col, memoryShortPath(row.Path), "the label row is the first region")
		if row.Preview == "" {
			require.Len(t, hitLines, 1, "row %s has only its label line", row.Path)
			continue
		}
		previewRows++
		require.Len(t, hitLines, 2, "row %s: the label and its preview are both regions", row.Path)
		require.Equal(t, row.Preview, p.body[hitLines[1]].text)
	}
	require.Equal(t, 1, previewRows, "the core file carries a preview; the empty note does not")

	// Clicking an open region opens that file.
	m.fire("open:0")
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Equal(t, m.files[m.tab][0].Path, m.row.Path)
}

// TestMemoriesPanelResetHitsCoverLabelAndDesc pins each reset option as one
// click target: its label and its description both choose that option, and the
// choice resets exactly the scope the row names.
func TestMemoriesPanelResetHitsCoverLabelAndDesc(t *testing.T) {
	lib, global, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, global, "MEMORY.md", "# global")
	m := memoryPanelWithLibrary(t, lib)
	m.screen = memoryScreenReset
	m.resetCursor = 0

	p := m.resetPanel()
	options := m.memoryResetOptions()
	for i, option := range options {
		action := "reset-choose:" + strconv.Itoa(i)
		var hitLines []int
		for _, hit := range p.hits {
			if hit.action == action {
				hitLines = append(hitLines, hit.line)
			}
		}
		require.Len(t, hitLines, 2, "option %q: label and description are both clickable", option.label)
		require.Contains(t, p.body[hitLines[0]].col, option.label)
		require.Equal(t, option.desc, p.body[hitLines[1]].text)
	}

	// Choosing by click resets exactly the scope the row names and leaves the
	// other scope standing.
	m.fire("reset-choose:" + strconv.Itoa(1))
	require.Equal(t, []string{memoryScopeGlobal}, lib.resets)
	require.Equal(t, memoryScreenList, m.screen)
	require.Equal(t, "Global memory reset.", m.notice)
	content, err := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, err)
	require.Equal(t, "# project", content.Content)
}

// TestMemoriesPanelDiscardHitsChooseTheRowTheyName pins the discard question as
// clickable: Keep editing returns to the editor with the draft intact, and
// Discard changes drops the draft the way Enter on it does.
func TestMemoriesPanelDiscardHitsChooseTheRowTheyName(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "before")
	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	m.fireDetailAction("Edit")
	m.value = []rune("before-x")
	m.caret = len(m.value)
	m.editorKey(parsedKey{kind: rawKeyEscape})
	require.Equal(t, memoryScreenDiscard, m.screen)

	p := m.discardPanel()
	require.Len(t, p.body, 2)
	require.Equal(t, "Keep editing", p.body[0].text)
	require.Equal(t, "Discard changes", p.body[1].text)
	hits := map[string]int{}
	for _, hit := range p.hits {
		hits[hit.action] = hit.line
	}
	keepLine, keepOK := hits["discard:keep"]
	require.True(t, keepOK, "Keep editing carries its own click region")
	require.Equal(t, 0, keepLine)
	discardLine, discardOK := hits["discard:discard"]
	require.True(t, discardOK, "Discard changes carries its own click region")
	require.Equal(t, 1, discardLine)

	m.fire("discard:keep")
	require.Equal(t, memoryScreenEditor, m.screen)
	require.Equal(t, "before-x", string(m.value), "keeping the draft leaves the editor's text alone")

	m.editorKey(parsedKey{kind: rawKeyEscape})
	require.Equal(t, memoryScreenDiscard, m.screen)
	m.fire("discard:discard")
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Empty(t, m.value)
}

// TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen pins the discard
// screen's only two outcomes: a region naming anything else does nothing.
func TestMemoriesPanelDiscardUnknownActionLeavesTheQuestionOpen(t *testing.T) {
	m := &memoryPanel{screen: memoryScreenDiscard, confirmCursor: 0, editingRel: "MEMORY.md", value: []rune("draft")}
	m.fire("discard:elsewhere")
	require.Equal(t, memoryScreenDiscard, m.screen)
	require.Equal(t, 0, m.confirmCursor)
	require.Equal(t, "draft", string(m.value))
}

// TestMemoriesPanelFieldClickPlacesCaret pins the form's field as a text field:
// a click on its bar puts the caret on the rune the clicked cell shows, on the
// new-note title and inside the editor's line.
func TestMemoriesPanelFieldClickPlacesCaret(t *testing.T) {
	setForcedTermSize(120, 40)
	defer setForcedTermSize(0, 0)
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "alpha\nbeta\ngamma")
	m := memoryPanelWithLibrary(t, lib)
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	renderer.viewportMode = true
	renderer.overlayActive = true
	m.sel = &rawSelector{renderer: renderer, mu: renderer.Mu(), composer: renderer}

	// The new-note title: the cell of the second rune puts the caret before it.
	m.screen = memoryScreenNewNote
	m.noteTitle = "部署计划"
	m.caret = 0
	panel := m.currentPanel()
	require.NotNil(t, panel.field)
	textRow := panel.fieldRow(m.sel.panelWidth(), m.sel.panelRows())
	require.GreaterOrEqual(t, textRow, 0)
	m.placeClick(textRow, panel.field.textCol()+2)
	require.Equal(t, 1, m.caret, "the click on the second rune's first cell places the caret before it")
	m.placeClick(textRow, panel.field.textCol())
	require.Equal(t, 0, m.caret, "the first cell puts the caret at the start of the title")

	// The editor: the field shows the caret's line, so the click moves the
	// caret inside that line.
	m.screen = memoryScreenEditor
	m.value = []rune("alpha\nbeta\ngamma")
	m.caret = len(m.value)
	m.baseline = string(m.value)
	m.editingRel = "MEMORY.md"
	panel = m.currentPanel()
	require.NotNil(t, panel.field)
	require.Equal(t, "gamma", string(panel.field.text))
	textRow = panel.fieldRow(m.sel.panelWidth(), m.sel.panelRows())
	lineStart := multilineLineStart(m.value, m.caret)
	m.placeClick(textRow, panel.field.textCol()+3)
	require.Equal(t, lineStart+3, m.caret, "the click lands on the fourth rune of the line the field shows")
	m.placeClick(textRow, panel.field.textCol()+100)
	require.Equal(t, multilineLineEnd(m.value, m.caret), m.caret, "a click past the text puts the caret at the line's end")
}

// TestMemoriesPanelSaveRefreshesTheDetailFacts pins the detail screen after a
// save: the size and updated time it shows are the file's now, not the facts
// read before the write.
func TestMemoriesPanelSaveRefreshesTheDetailFacts(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "before")
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	require.NoError(t, os.Chtimes(filepath.Join(project.MemoryRoot, "MEMORY.md"), old, old))

	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	require.Equal(t, int64(len("before")), m.row.SizeBytes)
	require.Equal(t, old.Unix(), m.row.UpdatedAt)

	m.fireDetailAction("Edit")
	m.value = []rune("before and after")
	m.caret = len(m.value)
	m.saveEditor()
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Equal(t, "Saved MEMORY.md", m.notice)
	require.Equal(t, int64(len("before and after")), m.row.SizeBytes, "the detail shows the size the file has now")
	require.Equal(t, "before and after", m.content)
	require.Greater(t, m.row.UpdatedAt, old.Unix(), "the detail shows the time the file was saved")

	// A listing that cannot be read back after the write leaves the rows read
	// before it standing: the panel goes back to the list with the listing's
	// own refusal instead of showing those stale facts as the file's now.
	lib2, _, project2 := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project2, "MEMORY.md", "before")
	m2, failer := memoryPanelWithFailingList(t, lib2)
	m2.openDetail(m2.files[0][0])
	require.Equal(t, int64(len("before")), m2.row.SizeBytes)
	m2.fireDetailAction("Edit")
	m2.value = []rune("before and after")
	m2.caret = len(m2.value)
	failer.fail = true
	m2.saveEditor()
	failer.fail = false
	require.Equal(t, memoryScreenList, m2.screen, "an unread listing sends the save back to the list, not the detail")
	require.Equal(t, "listing unavailable", m2.errMsg, "the listing's own refusal stands")
	require.Empty(t, m2.notice, "no saved banner over a listing the panel could not read back")
	require.Equal(t, int64(len("before")), m2.row.SizeBytes, "the detail facts are not the stale ones read before the write")
}

// TestMemoriesPanelMessagesBelongToTheScreenThatSetThem pins the panel's two
// message lines: a saved banner is dropped when the person opens another file
// or changes tab, and an error never shares the screen with a stale notice.
func TestMemoriesPanelMessagesBelongToTheScreenThatSetThem(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	writeMemoryTestFile(t, project, "notes/one.md", "one")
	writeMemoryTestFile(t, project, "notes/two.md", "two")
	m := memoryPanelWithLibrary(t, lib)

	// A notice set on one file does not follow the person to another.
	m.notice = "Saved MEMORY.md"
	m.activateListRow(m.indexOfFile("notes/one.md"))
	require.Equal(t, memoryScreenDetail, m.screen)
	require.Empty(t, m.notice, "opening another file drops the previous file's notice")

	// Switching tab drops the notice too: a banner about one scope's file has
	// nothing to say about the other scope.
	m.screen = memoryScreenList
	m.notice = "Saved notes/one.md"
	m.switchTab()
	require.Empty(t, m.notice)
	require.Equal(t, 0, m.cursor)

	// An error outranks a stale notice: the body carries the failure and never
	// the old success line beside it.
	m.notice = "Saved MEMORY.md"
	m.errMsg = "file not found"
	m.screen = memoryScreenList
	b := newPanelBuilder()
	m.panelMessages(b)
	require.Len(t, b.body, 1)
	require.Equal(t, "file not found", b.body[0].text)

	// A refused save leaves its reason standing; the save that follows takes
	// the reason away, so the list shows the new banner alone.
	lib2, _, _ := newFakeMemoryLibrary(t)
	m2 := memoryPanelWithLibrary(t, lib2)
	m2.screen = memoryScreenNewNote
	m2.noteTitle = "Deploy freeze"
	m2.saveEditor()
	require.Equal(t, "Write some content.", m2.errMsg)
	require.Equal(t, memoryScreenNewNote, m2.screen)
	m2.value = []rune("ok")
	m2.caret = len(m2.value)
	m2.saveEditor()
	require.Equal(t, memoryScreenList, m2.screen)
	require.Empty(t, m2.errMsg, "the save that follows a refusal drops the refusal")
	require.Len(t, lib2.notePaths, 1)
	rel := lib2.notePaths[0]
	require.Equal(t, "Saved "+rel, m2.notice)
	require.Equal(t, 0, m2.cursor, "the cursor sits on the note just saved")
	require.Equal(t, rel, m2.files[0][m2.cursor].Path)
	b2 := newPanelBuilder()
	m2.panelMessages(b2)
	require.Len(t, b2.body, 1)
	require.Equal(t, "Saved "+rel, b2.body[0].text, "the new banner is not hidden by the refusal it replaced")
}

// TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport pins the panel's
// guard against a renderer that paints no viewport: with nothing on screen the
// input loop would take keys for a list the person cannot see, so the panel
// refuses before it reads and before it touches the library.
func TestMemoriesPanelNeedsInteractiveTerminalWhenNotViewport(t *testing.T) {
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", "# project")
	r, w, err := os.Pipe()
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, r.Close())
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	sel := newRawSelector(r, renderer)
	require.False(t, renderer.IsViewportMode(), "a bare renderer is not in viewport mode")

	err = sel.SelectMemoryLibrary(lib)
	require.Error(t, err)
	require.Equal(t, "/memories needs an interactive terminal to open its panel", err.Error())

	content, readErr := lib.ReadMemoryFile(memoryScopeProject, "MEMORY.md")
	require.NoError(t, readErr)
	require.Equal(t, "# project", content.Content, "the refused panel never touched the library")
	require.Empty(t, lib.resets)
}

// --- plan 623: the editor's head is a bounded window ------------------------

// memoryEditorText is a file of lines, one "line NN of the memory file" per
// line, numbered from 01: long enough that the editor's head has to choose
// what it pins above the caret.
func memoryEditorText(lines int) string {
	parts := make([]string, lines)
	for i := range parts {
		parts[i] = fmt.Sprintf("line %02d of the memory file", i+1)
	}
	return strings.Join(parts, "\n")
}

// memoryEditorLineStart is the index the 1-based line's first rune sits at,
// or the text's own end past the last line.
func memoryEditorLineStart(value []rune, line int) int {
	n := 1
	for i, r := range value {
		if r == '\n' {
			n++
			if n == line {
				return i + 1
			}
		}
	}
	return len(value)
}

// memoryEditorFixture opens a 60-line file in the editor with the caret on
// the first rune of line 50 and a live renderer behind the panel, so a test
// can lay the editor out at any terminal size.
func memoryEditorFixture(t *testing.T) *memoryPanel {
	t.Helper()
	lib, _, project := newFakeMemoryLibrary(t)
	writeMemoryTestFile(t, project, "MEMORY.md", memoryEditorText(60))
	m := memoryPanelWithLibrary(t, lib)
	m.openDetail(m.files[0][0])
	m.fireDetailAction("Edit")
	m.caret = memoryEditorLineStart(m.value, 50)
	renderer := NewRenderer(&strings.Builder{}, &strings.Builder{})
	renderer.viewportMode = true
	renderer.overlayActive = true
	m.sel = &rawSelector{renderer: renderer, mu: renderer.Mu(), composer: renderer}
	return m
}

// TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret pins the editor's
// head as a bounded window: the title, one row naming the lines it left out,
// and the two lines nearest the caret — never the whole file above it.
func TestMemoriesPanelEditorHeadKeepsTheLinesAboveTheCaret(t *testing.T) {
	text := memoryEditorText(60)
	m := memoryEditorFixture(t)

	p := m.editorPanel()
	require.Len(t, p.head, 4, "the head is the title, the omitted-lines row and the two lines above the caret")
	require.Contains(t, stripANSI(p.head[0].text), "MEMORY.md", "the title leads the head")
	require.Equal(t, "… 47 more lines above", p.head[1].text)
	require.Same(t, &panelHintStyle, p.head[1].style, "the omitted-lines row reads as a hint, not as file content")
	require.Equal(t, "line 48 of the memory file", p.head[2].text)
	require.Equal(t, "line 49 of the memory file", p.head[3].text)

	require.NotNil(t, p.field, "the caret's own line is the field")
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor, "the caret keeps its column inside the line it stands on")

	require.Len(t, p.body, 10, "every line below the caret still rides the body")
	require.Equal(t, "line 51 of the memory file", p.body[0].text)
	require.Equal(t, "line 60 of the memory file", p.body[9].text)
	require.Equal(t, text, string(m.value), "the head window never cuts the text the editor saves")
}

// TestMemoriesPanelEditorHeadBoundaryCases pins the head window at its edges:
// an empty file, a single line, exactly the capped lines above the caret, one
// line past the cap, and one line longer than a screen is wide.
func TestMemoriesPanelEditorHeadBoundaryCases(t *testing.T) {
	huge := strings.Repeat("x", 500)
	cases := []struct {
		name      string
		value     string
		caret     int
		wantHead  []string
		wantField string
		wantBody  int
	}{
		{
			name:      "empty file",
			value:     "",
			caret:     0,
			wantHead:  nil,
			wantField: "",
			wantBody:  0,
		},
		{
			name:      "single line",
			value:     "only line",
			caret:     len("only line"),
			wantHead:  nil,
			wantField: "only line",
			wantBody:  0,
		},
		{
			name:      "exactly the capped lines above",
			value:     "one\ntwo\nthree",
			caret:     len("one\ntwo\n"),
			wantHead:  []string{"one", "two"},
			wantField: "three",
			wantBody:  0,
		},
		{
			name:      "one line past the cap",
			value:     "one\ntwo\nthree\nfour",
			caret:     len("one\ntwo\nthree\n"),
			wantHead:  []string{"… 1 more line above", "two", "three"},
			wantField: "four",
			wantBody:  0,
		},
		{
			name:      "caret at the end of the last line",
			value:     "one\ntwo\nthree",
			caret:     len("one\ntwo\nthree"),
			wantHead:  []string{"one", "two"},
			wantField: "three",
			wantBody:  0,
		},
		{
			name:      "one line longer than the screen",
			value:     huge,
			caret:     len(huge),
			wantHead:  nil,
			wantField: huge,
			wantBody:  0,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := &memoryPanel{lib: &fakeMemoryLibrary{}, editingRel: "MEMORY.md"}
			m.screen = memoryScreenDetail
			m.openEditor(tc.value)
			m.caret = tc.caret

			p := m.editorPanel()
			require.Len(t, p.head, 1+len(tc.wantHead), "the head is the title plus the windowed lines above the caret")
			for i, want := range tc.wantHead {
				require.Equal(t, want, p.head[i+1].text)
			}
			require.NotNil(t, p.field)
			require.Equal(t, tc.wantField, string(p.field.text))
			require.Equal(t, tc.caret-multilineLineStart(m.value, tc.caret), p.field.cursor)
			require.Len(t, p.body, tc.wantBody)
			require.Equal(t, tc.value, string(m.value), "no case cuts the editor's text")
		})
	}
}

// TestMemoriesPanelEditorWindowFollowsTheCaret pins the window against the
// caret's own keys: moving up pulls one line back out of the omitted count,
// moving down folds it away again, Home and End leave the window alone, and a
// newline typed before the caret line keeps the caret on its own line.
func TestMemoriesPanelEditorWindowFollowsTheCaret(t *testing.T) {
	m := memoryEditorFixture(t)

	m.editorKey(parsedKey{kind: rawKeyUp})
	p := m.editorPanel()
	require.Len(t, p.head, 4)
	require.Equal(t, "… 46 more lines above", p.head[1].text)
	require.Equal(t, "line 47 of the memory file", p.head[2].text)
	require.Equal(t, "line 48 of the memory file", p.head[3].text)
	require.Equal(t, "line 49 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor)
	require.Len(t, p.body, 11)

	m.editorKey(parsedKey{kind: rawKeyEnd})
	p = m.editorPanel()
	require.Equal(t, "line 49 of the memory file", string(p.field.text))
	require.Equal(t, len("line 49 of the memory file"), p.field.cursor, "End moves the caret inside the line, not the window")
	require.Equal(t, "… 46 more lines above", p.head[1].text)

	m.editorKey(parsedKey{kind: rawKeyHome})
	require.Equal(t, 0, m.editorPanel().field.cursor)

	m.editorKey(parsedKey{kind: rawKeyDown})
	p = m.editorPanel()
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, "… 47 more lines above", p.head[1].text)
	require.Equal(t, "line 48 of the memory file", p.head[2].text)
	require.Equal(t, "line 49 of the memory file", p.head[3].text)
	require.Len(t, p.body, 10)

	// A newline typed at the head of line 50 makes that blank line the line
	// above the caret: the window shows it as context, and the caret stands at
	// the head of the line it was on.
	m.editorKey(parsedKey{kind: rawKeyEnter})
	p = m.editorPanel()
	require.Equal(t, "line 50 of the memory file", string(p.field.text))
	require.Equal(t, 0, p.field.cursor)
	require.Equal(t, "… 48 more lines above", p.head[1].text)
	require.Equal(t, "line 49 of the memory file", p.head[2].text)
	require.Equal(t, "", p.head[3].text, "the blank line just typed is the nearest line above the caret")
	require.Equal(t, strings.Replace(memoryEditorText(60), "line 50 of the memory file", "\nline 50 of the memory file", 1), string(m.value))
	require.Len(t, p.body, 10, "the lines below the caret are the lines it was followed by")
}

// TestMemoriesPanelEditorLayoutFitsTheTerminal pins the panel's laid-out
// height against the room the terminal gives it: the bounded head leaves the
// caret's row, the field bar, the body window's scroll note and the hint all
// inside the panel, and the body's note counts the lines the window left out.
func TestMemoriesPanelEditorLayoutFitsTheTerminal(t *testing.T) {
	defer setForcedTermSize(0, 0)
	for _, tc := range []struct {
		width, height int
		wantRows      int
		wantLines     int
		wantLastBody  string
		wantNote      string
	}{
		{80, 24, 11, 12, "line 51 of the memory file", "↓ 9 more"},
		{120, 40, 19, 19, "line 58 of the memory file", "↓ 2 more"},
	} {
		setForcedTermSize(tc.width, tc.height)
		m := memoryEditorFixture(t)
		require.Equal(t, tc.wantRows, m.sel.panelRows(), "the panel's room at %dx%d", tc.width, tc.height)

		p := m.editorPanel()
		layout := p.layout(m.sel.panelWidth(), tc.wantRows, 0, true)
		require.Len(t, layout.lines, tc.wantLines, "the panel fits the room at %dx%d", tc.width, tc.height)
		require.LessOrEqual(t, len(layout.lines), tc.wantRows+1)

		require.Equal(t, 6, layout.caretRow, "the caret's row sits under the title and the three head rows")
		require.Less(t, layout.caretRow, tc.wantRows, "the caret's row is inside the panel's room")

		plain := make([]string, len(layout.lines))
		for i, line := range layout.lines {
			plain[i] = stripANSI(line)
		}
		require.Contains(t, plain[0], "MEMORY.md")
		require.Contains(t, plain[1], "… 47 more lines above")
		require.Equal(t, "  line 48 of the memory file", plain[2])
		require.Equal(t, "  line 49 of the memory file", plain[3])
		require.Contains(t, plain[layout.caretRow], "line 50 of the memory file")
		require.Equal(t, "  "+tc.wantLastBody, plain[len(plain)-3])
		require.Equal(t, "  "+tc.wantNote, plain[len(plain)-2])
		require.Equal(t, "  "+memoryEditorHint, plain[len(plain)-1])
	}
}

// TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen pins the defect against a
// real paint: a long file's editor used to lay its whole head out above the
// field, so the frame ran far past the terminal's rows, the transcript lost
// its room and the caret's line was never painted.
func TestMemoriesPanelEditorPaintKeepsTheCaretOnScreen(t *testing.T) {
	const width, height = 80, 24
	r := newComposerRenderer(t, width, height)
	m := memoryEditorFixture(t)
	m.sel = &rawSelector{renderer: r, mu: r.Mu(), composer: r}

	r.BeginComposerOverlay()
	r.SetOverlayPanel(m.editorPanel(), false, true)
	r.mu.Lock()
	r.paintViewportLocked()
	painted := append([]string(nil), r.vpPainted...)
	bodyHeight := r.vpBodyHeight
	caretRow, caretShown := r.cursorScreenRow, r.cursorShown
	r.mu.Unlock()

	require.GreaterOrEqual(t, bodyHeight, 1, "the transcript keeps its own rows under the editor")
	require.LessOrEqual(t, len(painted), height, "the frame the editor paints fits the terminal")
	require.True(t, caretShown, "the editor's caret is on screen")
	require.Greater(t, caretRow, 0)
	require.LessOrEqual(t, caretRow, height)
	require.Contains(t, stripANSI(painted[caretRow-1]), "line 50 of the memory file",
		"the caret stands on the row its own line is painted on")
	require.Contains(t, stripANSI(painted[len(painted)-1]), memoryEditorHint, "the hint is on the screen's last row")
	r.EndOverlay()
}
