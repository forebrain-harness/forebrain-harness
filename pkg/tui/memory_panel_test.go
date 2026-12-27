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

func (f *fakeMemoryLibrary) ListMemoryFiles(scope string) (memory.FilePage, error) {
	fileScope, err := f.scope(scope)
	if err != nil {
		return memory.FilePage{}, err
	}
	return memory.FileService{}.List(fileScope, memory.FileListQuery{Page: 1, PageSize: memory.MemoryListMaxPage})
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
// on disk (the listing serves its 50-row page), the panel over a
// viewport-mode renderer whose overlay state says the paint showed the body
// from top, at the test's pinned terminal size.
func memoryPanelClickFixture(t *testing.T, top int) (*memoryPanel, *Renderer, func()) {
	t.Helper()
	setForcedTermSize(120, 40)
	lib, _, project := newFakeMemoryLibrary(t)
	for i := 0; i < 60; i++ {
		writeMemoryTestFile(t, project, fmt.Sprintf("notes/file-%02d.md", i), fmt.Sprintf("body %d", i))
	}
	m := memoryPanelWithLibrary(t, lib)
	require.Len(t, m.files[0], memory.MemoryListMaxPage)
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
