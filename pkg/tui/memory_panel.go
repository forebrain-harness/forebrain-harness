package tui

// memory_panel.go is the /memories panel: the memory library's own management
// surface (plan 587, the confirmed prototype plans/581). It lists, opens,
// edits, creates and clears the current scope's memory files and resets by
// scope. The memory feature switch is /config's (features.memories) and never
// appears here: managing the library is not recall, and the panel works
// whether or not the switch is on. Every file operation goes through the
// shared memory.FileService the session exposes as MemoryLibrary — the panel
// never touches a memory path itself.

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// The scopes the panel's tabs name. They are the session's own vocabulary:
// MemoryLibrary takes them, and ResetMemories adds "all".
const (
	memoryScopeProject = "project"
	memoryScopeGlobal  = "global"
)

// memoryTabScopes is the tab bar's order.
var memoryTabScopes = []string{memoryScopeProject, memoryScopeGlobal}

// memoryDetailLineCap is how many numbered content lines a detail view draws.
// A memory file is a document, not a log; a scope whose core file grew past
// this many lines is opened in the editor to read the rest.
const memoryDetailLineCap = 200

// memoryEditorHeadLineCap is how many complete lines above the caret's own
// line the editor pins in its head. A panel's head is not a scrolling window:
// it is redrawn above the field on every keystroke, so a long file would push
// the caret's line off the screen. The two lines nearest the caret are the
// context a person reads while editing; the lines above them are named by one
// omitted-lines row and come back into view as the caret moves up.
const memoryEditorHeadLineCap = 2

type memoryPanelScreen int

const (
	memoryScreenList memoryPanelScreen = iota
	memoryScreenDetail
	memoryScreenEditor
	memoryScreenNewNote
	memoryScreenReset
	memoryScreenConfirm // clear-content / delete-note confirmation
	memoryScreenDiscard // editor discard confirmation
)

type memoryPanel struct {
	sel *rawSelector
	lib MemoryLibrary

	screen memoryPanelScreen
	tab    int
	// counts are the two scopes' visible file counts, for the tab bar.
	counts [2]int
	// files are the two scopes' served listings.
	files [2][]memory.FileRow

	// cursor is the list cursor: a file row first, the tail actions after it.
	cursor int
	// detailCursor rides the detail screen's tail actions.
	detailCursor int

	// row is the entry the detail screen shows.
	row memory.FileRow
	// content is the detail's read body.
	content string

	// editor state: the caret position and the text it stands in, and the
	// baseline the dirty check compares against.
	value    []rune
	caret    int
	baseline string
	// editingRel is the file being edited, empty for a new note.
	editingRel string
	// noteTitle is the staged title of the note being written.
	noteTitle string

	// confirmKind is "clear" or "delete"; confirmCursor and resetCursor ride
	// their screens' rows, both starting on the safe option.
	confirmKind   string
	confirmCursor int
	resetCursor   int

	notice string
	errMsg string
}

// SelectMemoryLibrary owns the terminal from the panel's first paint to its
// close: the tabbed library list, a file's detail, its editor, the new-note
// form and the reset screen all run inside this one loop, the way the old
// settings panel did. Esc backs out one level and closes from the list.
func (s *rawSelector) SelectMemoryLibrary(lib MemoryLibrary) error {
	if s.renderer != nil && !s.renderer.IsViewportMode() {
		// A renderer that is not painting the viewport draws no panel: the loop
		// would sit on the keyboard with nothing on screen, taking keys for a
		// list the person cannot see.
		return fmt.Errorf("/memories needs an interactive terminal to open its panel")
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		return err
	}
	defer release()
	s.resetOverlayViewportState()
	s.discardPreOpenInput()
	m := &memoryPanel{sel: s, lib: lib}
	m.refresh()
	if m.errMsg != "" {
		// A library that cannot be read opens anyway: the empty list and the
		// error are both honest answers.
	}
	m.render()
	defer s.withCaretPlacer(m.placeClick)()
	for {
		key, err := s.readKeyWithMode(m.screen == memoryScreenEditor)
		if err != nil {
			return err
		}
		if m.key(key) {
			return nil
		}
		m.render()
	}
}

// refresh reloads both scopes' listings: the tab bar's counts and the rows
// the active tab shows.
func (m *memoryPanel) refresh() {
	for i, scope := range memoryTabScopes {
		page, err := m.lib.ListMemoryFiles(scope)
		if err != nil {
			m.errMsg = err.Error()
			continue
		}
		m.counts[i] = page.Total
		m.files[i] = page.Files
	}
}

// scope is the active tab's scope name.
func (m *memoryPanel) scope() string { return memoryTabScopes[m.tab] }

// listActions is the list screen's tail actions: Reset memory joins New note
// only when the scope has files to reset.
func (m *memoryPanel) listActions() []string {
	if len(m.files[m.tab]) == 0 {
		return []string{"New note"}
	}
	return []string{"New note", "Reset memory"}
}

// listItems is how many rows the list screen's cursor rides.
func (m *memoryPanel) listItems() int {
	return len(m.files[m.tab]) + len(m.listActions())
}

// detailActions is the detail screen's tail actions: core files can be edited
// or cleared, notes can be edited or deleted, and core rows never show a
// delete.
func (m *memoryPanel) detailActions() []string {
	if m.row.Core {
		return []string{"Edit", "Clear content"}
	}
	return []string{"Edit", "Delete note"}
}

// key runs one key through the open screen. It reports whether the panel
// closed.
func (m *memoryPanel) key(key parsedKey) bool {
	if key.kind == rawKeyMouse {
		m.sel.dispatchMouse(key.mouse)
		return false
	}
	switch m.screen {
	case memoryScreenList:
		return m.listKey(key)
	case memoryScreenDetail:
		return m.detailKey(key)
	case memoryScreenEditor:
		return m.editorKey(key)
	case memoryScreenNewNote:
		return m.newNoteKey(key)
	case memoryScreenReset:
		return m.resetKey(key)
	case memoryScreenConfirm:
		return m.confirmKey(key)
	case memoryScreenDiscard:
		return m.discardKey(key)
	}
	return false
}

func (m *memoryPanel) listKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		return true
	case rawKeyUp:
		if m.cursor > 0 {
			m.cursor--
		}
	case rawKeyDown:
		if m.cursor < m.listItems()-1 {
			m.cursor++
		}
	case rawKeyTab, rawKeyShiftTab:
		m.switchTab()
	case rawKeyEnter:
		m.activateListRow(m.cursor)
	case rawKeyNone:
		return false
	}
	return false
}

// switchTab moves the panel to the scope beside it, the cursor starting over.
func (m *memoryPanel) switchTab() {
	m.tab = (m.tab + 1) % len(memoryTabScopes)
	m.cursor = 0
	m.notice, m.errMsg = "", ""
}

// activateListRow opens what the cursor stands on: a file's detail, or one of
// the tail actions.
func (m *memoryPanel) activateListRow(index int) {
	m.notice, m.errMsg = "", ""
	files := m.files[m.tab]
	if index < len(files) {
		m.openDetail(files[index])
		return
	}
	switch m.listActions()[index-len(files)] {
	case "New note":
		m.errMsg = ""
		m.editingRel = ""
		m.screen = memoryScreenNewNote
		m.noteTitle = ""
		m.value = nil
		m.caret = 0
	case "Reset memory":
		m.errMsg = ""
		m.screen = memoryScreenReset
		m.resetCursor = 0 // the least destructive choice leads
	}
}

// openDetail reads one file and opens it. A read that fails keeps the list up
// with the error instead.
func (m *memoryPanel) openDetail(row memory.FileRow) {
	content, err := m.lib.ReadMemoryFile(m.scope(), row.Path)
	if err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	m.row = row
	m.content = content.Content
	m.detailCursor = 0
	m.screen = memoryScreenDetail
}

func (m *memoryPanel) detailKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenList
	case rawKeyUp:
		if m.detailCursor > 0 {
			m.detailCursor--
		}
	case rawKeyDown:
		if m.detailCursor < len(m.detailActions())-1 {
			m.detailCursor++
		}
	case rawKeyEnter:
		m.fireDetailAction(m.detailActions()[m.detailCursor])
	}
	return false
}

// fireDetailAction runs one of the detail screen's tail actions.
func (m *memoryPanel) fireDetailAction(action string) {
	switch action {
	case "Edit":
		m.editingRel = m.row.Path
		m.openEditor(m.content)
	case "Clear content":
		m.confirmKind = "clear"
		m.confirmCursor = 1 // the safe option leads the cursor
		m.screen = memoryScreenConfirm
	case "Delete note":
		m.confirmKind = "delete"
		m.confirmCursor = 1 // the safe option leads the cursor
		m.screen = memoryScreenConfirm
	}
}

// openEditor puts text in the editor with its caret at the end.
func (m *memoryPanel) openEditor(text string) {
	m.value = []rune(text)
	m.caret = len(m.value)
	m.baseline = text
	m.screen = memoryScreenEditor
}

func (m *memoryPanel) editorDirty() bool { return string(m.value) != m.baseline }

func (m *memoryPanel) editorKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyCtrlS, rawKeyNewline:
		m.saveEditor()
	case rawKeyEscape:
		if m.editorDirty() {
			m.confirmCursor = 0 // "Keep editing" leads
			m.screen = memoryScreenDiscard
			return false
		}
		m.leaveEditor()
	case rawKeyCtrlC:
		// A force-out discards without asking, the way every editor here has.
		m.value, m.caret = nil, 0
		m.leaveEditor()
	case rawKeyUp:
		m.caret = multilineMove(m.value, m.caret, -1)
	case rawKeyDown:
		m.caret = multilineMove(m.value, m.caret, 1)
	case rawKeyHome:
		m.caret = multilineLineStart(m.value, m.caret)
	case rawKeyEnd:
		m.caret = multilineLineEnd(m.value, m.caret)
	case rawKeyLeft:
		if m.caret > 0 {
			m.caret--
		}
	case rawKeyRight:
		if m.caret < len(m.value) {
			m.caret++
		}
	case rawKeyBackspace:
		m.value, m.caret, _ = deleteRuneBeforeCursor(m.value, m.caret)
	case rawKeyDelete:
		m.value, m.caret, _ = deleteRuneAfterCursor(m.value, m.caret)
	case rawKeyPaste:
		m.value, m.caret = insertRunesAtCursor(m.value, m.caret, []rune(key.text))
	case rawKeyRune:
		m.value, m.caret = insertRunesAtCursor(m.value, m.caret, []rune{key.r})
	case rawKeySpace:
		m.value, m.caret = insertRunesAtCursor(m.value, m.caret, []rune{' '})
	case rawKeyEnter:
		m.value, m.caret = insertRunesAtCursor(m.value, m.caret, []rune{'\n'})
	case rawKeyNone:
		return false
	}
	return false
}

// leaveEditor backs out of a clean editor: to the detail it opened from, or
// to the new-note form it belongs to.
func (m *memoryPanel) leaveEditor() {
	m.screen = memoryScreenNewNote
	if m.editingRel != "" {
		m.screen = memoryScreenDetail
	}
}

// saveEditor stores the editor's text: an existing file writes in place, a
// new note takes the shared service's stamped path first. A refusal keeps the
// editor and shows the reason inline, and a save that follows one drops that
// reason. After a save the panel shows what the refreshed listing says about
// the file, never the facts read before the write: a listing that cannot name
// the saved file sends the panel back to the list with the listing's own
// refusal instead of standing the old facts up as the file's.
func (m *memoryPanel) saveEditor() {
	content := []byte(string(m.value))
	if m.editingRel == "" {
		if strings.TrimSpace(string(content)) == "" {
			m.errMsg = "Write some content."
			return
		}
		rel, err := m.lib.NewMemoryNoteRelPath(m.scope(), m.noteTitle)
		if err != nil {
			m.errMsg = err.Error()
			return
		}
		if err := m.lib.WriteMemoryFile(m.scope(), rel, content); err != nil {
			m.errMsg = err.Error()
			return
		}
		m.errMsg = ""
		m.refresh()
		m.screen = memoryScreenList
		// The write landed, so the banner stands; a refresh that failed has
		// its own error outrank it on screen (panelMessages).
		m.notice = "Saved " + rel
		if idx := m.indexOfFile(rel); m.errMsg == "" && idx >= 0 {
			m.cursor = idx
		} else {
			m.clampCursor()
		}
		m.value, m.caret = nil, 0
		return
	}
	if err := m.lib.WriteMemoryFile(m.scope(), m.editingRel, content); err != nil {
		m.errMsg = err.Error()
		return
	}
	m.errMsg = ""
	m.refresh()
	if idx := m.indexOfFile(m.editingRel); m.errMsg == "" && idx >= 0 {
		m.notice = "Saved " + m.editingRel
		m.openDetail(m.files[m.tab][idx])
		return
	}
	// The refreshed listing cannot name the saved file (a listing that failed
	// left the old rows standing): go back to the list with the listing's own
	// refusal instead of showing the facts read before the write as the
	// file's now.
	m.screen = memoryScreenList
	m.clampCursor()
}

// indexOfFile is where a path sits in the active tab's listing, -1 when the
// listing does not carry it.
func (m *memoryPanel) indexOfFile(rel string) int {
	for i, row := range m.files[m.tab] {
		if row.Path == rel {
			return i
		}
	}
	return -1
}

// newNoteKey runs one key through the new-note form: the title is text, so
// every edit and every caret move counts runes the way the editor counts them,
// and typing again drops the refusal the last Enter earned.
func (m *memoryPanel) newNoteKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenList
	case rawKeyEnter:
		if strings.TrimSpace(m.noteTitle) == "" {
			m.errMsg = "Enter a title."
			return false
		}
		m.errMsg = ""
		m.openEditor("")
	case rawKeyBackspace:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		if m.caret > 0 {
			m.noteTitle = string(runes[:m.caret-1]) + string(runes[m.caret:])
			m.caret--
		}
	case rawKeyDelete:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		if m.caret < len(runes) {
			m.noteTitle = string(runes[:m.caret]) + string(runes[m.caret+1:])
		}
	case rawKeyLeft:
		m.errMsg = ""
		if m.caret > 0 {
			m.caret--
		}
	case rawKeyRight:
		m.errMsg = ""
		if m.caret < len([]rune(m.noteTitle)) {
			m.caret++
		}
	case rawKeyHome:
		m.errMsg = ""
		m.caret = 0
	case rawKeyEnd:
		m.errMsg = ""
		m.caret = len([]rune(m.noteTitle))
	case rawKeyPaste:
		m.errMsg = ""
		text := strings.ReplaceAll(key.text, "\n", " ")
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + text + string(runes[m.caret:])
		m.caret += len([]rune(text))
	case rawKeyRune:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + string(key.r) + string(runes[m.caret:])
		m.caret++
	case rawKeySpace:
		m.errMsg = ""
		runes := []rune(m.noteTitle)
		m.noteTitle = string(runes[:m.caret]) + " " + string(runes[m.caret:])
		m.caret++
	}
	return false
}

func (m *memoryPanel) resetKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenList
	case rawKeyUp:
		if m.resetCursor > 0 {
			m.resetCursor--
		}
	case rawKeyDown:
		if m.resetCursor < 2 {
			m.resetCursor++
		}
	case rawKeyEnter:
		m.runReset([]string{memoryScopeProject, memoryScopeGlobal, "all"}[m.resetCursor])
	}
	return false
}

// runReset clears one scope through the session and returns to the list. A
// scoped reset never touches the other scope.
func (m *memoryPanel) runReset(scope string) {
	if err := m.lib.ResetMemories(context.Background(), scope); err != nil {
		m.errMsg = err.Error()
		return
	}
	m.refresh()
	m.screen = memoryScreenList
	m.cursor = 0
	m.errMsg = ""
	switch scope {
	case memoryScopeProject:
		m.notice = "Project memory reset."
	case memoryScopeGlobal:
		m.notice = "Global memory reset."
	default:
		m.notice = "Memories reset."
	}
}

func (m *memoryPanel) confirmKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenDetail
	case rawKeyUp, rawKeyDown:
		m.confirmCursor = 1 - m.confirmCursor
	case rawKeyEnter:
		if m.confirmCursor == 0 {
			m.runConfirm()
			return false
		}
		m.screen = memoryScreenDetail
	}
	return false
}

// runConfirm carries out the confirmed destructive action: a core file's
// content is cleared (the file stays), a note is deleted.
func (m *memoryPanel) runConfirm() {
	rel := m.row.Path
	if m.confirmKind == "clear" {
		if err := m.lib.WriteMemoryFile(m.scope(), rel, []byte{}); err != nil {
			m.errMsg = err.Error()
			m.screen = memoryScreenDetail
			return
		}
		m.notice = "Cleared " + rel
	} else {
		if err := m.lib.DeleteMemoryFile(m.scope(), rel); err != nil {
			m.errMsg = err.Error()
			m.screen = memoryScreenDetail
			return
		}
		m.notice = "Deleted " + rel
	}
	m.refresh()
	m.screen = memoryScreenList
	m.errMsg = ""
	m.clampCursor()
}

// clampCursor keeps the list cursor inside the listing after it shrinks.
func (m *memoryPanel) clampCursor() {
	if m.cursor >= m.listItems() {
		m.cursor = max(m.listItems()-1, 0)
	}
}

func (m *memoryPanel) discardKey(key parsedKey) bool {
	switch key.kind {
	case rawKeyEscape, rawKeyCtrlC:
		m.screen = memoryScreenEditor
	case rawKeyUp, rawKeyDown:
		m.confirmCursor = 1 - m.confirmCursor
	case rawKeyEnter:
		if m.confirmCursor == 0 {
			// Keep editing.
			m.screen = memoryScreenEditor
			return false
		}
		// Discard the changes.
		m.value, m.caret = nil, 0
		m.errMsg = ""
		if m.editingRel != "" {
			m.screen = memoryScreenDetail
			return false
		}
		m.screen = memoryScreenNewNote
	}
	return false
}

// placeClick is the panel's caret placer: a plain click resolves against the
// window the renderer painted and fires the action the click landed on. It
// never fires a body hit whose row the painted window did not show — a
// library that offers delete must not open the row that happens to sit at the
// clicked line in some other window.
func (m *memoryPanel) placeClick(line, col int) {
	if m.sel == nil || m.sel.renderer == nil {
		return
	}
	width, rows := m.sel.panelWidth(), m.sel.panelRows()
	p := m.currentPanel()
	if m.placeFieldClick(p, line, col) {
		return
	}
	// The painted window: the panel paint path stores the laid-out body top
	// back into the renderer's overlay scroll offset, and a wheel scroll moves
	// that value and repaints, so while this panel is painted the value is
	// exactly the window on screen.
	top, trust := 0, false
	if m.sel.renderer.overlayActive && m.sel.renderer.overlayPanel != nil {
		top, trust = m.sel.renderer.overlayScrollOffset, true
	}
	// Without a painted panel to read (a bare selector), a cursor on a body
	// row still reproduces the painted window by following the focus; a
	// cursor on the tail has no window, and a body longer than the window
	// then has no known first row — its body hits are refused rather than
	// guessed.
	follow := !trust && p.focusEnd > p.focusStart
	layout := p.layout(width, rows, top, follow)
	action := memoryClickAction(p, layout.hits, line, col, trust)
	if action == "" {
		return
	}
	m.fire(action)
	m.render()
}

// placeFieldClick moves the caret onto the cell a click on the open form's
// field bar landed on: the new-note title, or the editor line the field shows.
// It reports whether the click was on the bar at all.
func (m *memoryPanel) placeFieldClick(p slashPanel, line, col int) bool {
	if p.field == nil || !m.sel.onFieldBar(p, line) {
		return false
	}
	idx := caretIndexForClick(p.field.text, p.field.textCol(), col)
	switch m.screen {
	case memoryScreenNewNote:
		m.caret = idx
	case memoryScreenEditor:
		m.caret = multilineLineStart(m.value, m.caret) + idx
	default:
		return false
	}
	return true
}

// memoryClickAction is the action of the laid-out hit the click landed on, or
// "" when the cell shows no hit or shows only a body hit the window does not
// vouch for.
//
// Two facts decide it. First, the kind: a hit the panel marks past its body is
// on the fixed tail, whose laid-out lines do not depend on the window, so it
// always fires. Second, the window: a body hit is only the row the paint
// showed at that line when the window it was resolved against is the painted
// one (trust); on an unknown window a body hit is refused rather than
// guessed. When a body hit and a tail hit cover the same cell, the tail hit
// is the row the paint drew there and wins — inside a trusted window a body
// row cannot reach a tail line.
func memoryClickAction(p slashPanel, placed []panelHit, line, col int, trust bool) string {
	tail := make(map[string]bool)
	for _, hit := range p.hits {
		if hit.line >= len(p.body) {
			tail[hit.action] = true
		}
	}
	body := ""
	for _, hit := range placed {
		if hit.line != line || col < hit.col || col >= hit.col+hit.width {
			continue
		}
		if tail[hit.action] {
			return hit.action
		}
		if body == "" {
			body = hit.action
		}
	}
	if trust {
		return body
	}
	return ""
}

// fire runs one click action — the same outcomes the panel's Enter rows take.
func (m *memoryPanel) fire(action string) {
	id, arg, _ := strings.Cut(action, ":")
	switch id {
	case "open":
		index, _ := strconv.Atoi(arg)
		m.cursor = index
		m.activateListRow(index)
	case "new":
		m.cursor = len(m.files[m.tab])
		m.activateListRow(m.cursor)
	case "reset":
		m.cursor = len(m.files[m.tab]) + 1
		if len(m.listActions()) < 2 {
			m.cursor = len(m.files[m.tab])
		}
		m.activateListRow(m.cursor)
	case "detail":
		index, _ := strconv.Atoi(arg)
		m.detailCursor = index
		m.fireDetailAction(m.detailActions()[index])
	case "confirm":
		if arg == "yes" {
			m.runConfirm()
		} else {
			m.screen = memoryScreenDetail
		}
	case "discard":
		switch arg {
		case "keep":
			m.screen = memoryScreenEditor
		case "discard":
			m.confirmCursor = 1
			m.value, m.caret = nil, 0
			if m.editingRel != "" {
				m.screen = memoryScreenDetail
			} else {
				m.screen = memoryScreenNewNote
			}
		}
	case "reset-choose":
		m.resetCursor = clampInt(mustInt(arg), 0, 2)
		m.runReset([]string{memoryScopeProject, memoryScopeGlobal, "all"}[m.resetCursor])
	}
}

func mustInt(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// render repaints the open screen.
func (m *memoryPanel) render() {
	m.sel.showPanel(m.currentPanel())
}

// currentPanel builds the open screen's panel. It is a pure function of the
// panel's state, so tests can lay any screen out at any width.
func (m *memoryPanel) currentPanel() slashPanel {
	switch m.screen {
	case memoryScreenDetail:
		return m.detailPanel()
	case memoryScreenEditor:
		return m.editorPanel()
	case memoryScreenNewNote:
		return m.newNotePanel()
	case memoryScreenReset:
		return m.resetPanel()
	case memoryScreenConfirm:
		return m.confirmPanel()
	case memoryScreenDiscard:
		return m.discardPanel()
	}
	return m.listPanel()
}

// panelMessages is the notice and error line every screen opens its body
// with: what just happened, or what went wrong, above the screen's own rows.
// An error outranks a notice: the one line answers the screen's last action,
// never two contradictory answers at once.
func (m *memoryPanel) panelMessages(b *panelBuilder) {
	if m.errMsg != "" {
		b.text(panelIndent, m.errMsg, &panelFailStyle)
		return
	}
	if m.notice != "" {
		b.text(panelIndent, m.notice, &panelOKStyle)
	}
}

// listPanel is the tabbed library list: memory files only in the scrolling
// body — path, core badge, size, updated, preview — and the fixed Actions
// region under it. No feature switch, no recall state, no token counts.
func (m *memoryPanel) listPanel() slashPanel {
	b := newPanelBuilder()
	b.chrome(&panelChrome{
		Labels: []string{"Project", "Global"},
		Counts: []int{m.counts[0], m.counts[1]},
		Active: m.tab,
	})
	m.panelMessages(b)
	files := m.files[m.tab]
	if len(files) == 0 {
		b.text(panelIndent, "No memory files yet", nil)
	} else {
		for i, row := range files {
			selected := i == m.cursor
			line := panelLine{
				col:      memoryFileLabel(row),
				colWidth: displayLineWidth(memoryFileLabel(row)),
				value:    memoryFormatSize(row.SizeBytes),
				status:   memoryFormatUpdated(row.UpdatedAt),
			}
			b.addSelectable(selected, line)
			b.hit(0, 4096, "open:"+strconv.Itoa(i))
			if row.Preview != "" {
				b.text(panelIndent, row.Preview, &panelHintStyle)
				b.hit(0, 4096, "open:"+strconv.Itoa(i))
				if selected {
					b.focusEnd = len(b.body)
				}
			}
		}
	}
	// The Actions region is the panel's fixed tail: never scrolled, never
	// mixed into the file list.
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	actions := m.listActions()
	for i, action := range actions {
		selected := len(files)+i == m.cursor
		b.tailSelectable(selected, action)
		switch action {
		case "New note":
			b.tailHit(0, 4096, "new")
		case "Reset memory":
			b.tailHit(0, 4096, "reset")
		}
	}
	b.hint(memoryListHint)
	return b.panel()
}

// memoryListHint is the list screen's footer, word for word from the
// prototype.
const memoryListHint = "↑/↓ to navigate enter to open tab to switch esc to close"

// memoryFileLabel is one file row's name: the path, shortened where the
// store's own naming repeats itself, with the core badge beside it.
func memoryFileLabel(row memory.FileRow) string {
	label := memoryShortPath(row.Path)
	if row.Core {
		return label + " " + panelAccentStyle.Render("[core]")
	}
	return label
}

// memoryShortPath strips the UTC stamp the store puts in front of every note
// and rollout name: the reader knows when a note was written from its own
// listing, and the panel lists files a person scans. The stamp is recognised
// on the file's own name, wherever in the root it lives.
func memoryShortPath(path string) string {
	name := path
	dir := ""
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir, name = path[:i+1], path[i+1:]
	}
	if len(name) > 20 && name[19] == '-' && memoryStampShaped(name[:19]) {
		return dir + name[20:]
	}
	return path
}

// memoryStampShaped reports whether s is the store's YYYY-MM-DDTHH-MM-SS
// stamp.
func memoryStampShaped(s string) bool {
	for i, r := range s {
		if i == 4 || i == 7 || i == 10 || i == 13 || i == 16 {
			if r != '-' && r != 'T' {
				return false
			}
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return s[10] == 'T'
}

// memoryFormatSize is a listing's size cell.
func memoryFormatSize(n int64) string {
	switch {
	case n <= 0:
		return "0 B"
	case n < 1024:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// memoryFormatUpdated is a listing's updated cell.
func memoryFormatUpdated(unix int64) string {
	return time.Unix(unix, 0).Format("2006-01-02 15:04")
}

// detailPanel is one file's body with its numbered lines, the file's facts in
// the head, and its actions in the tail — no Back row, Esc returns.
func (m *memoryPanel) detailPanel() slashPanel {
	b := newPanelBuilder()
	title := memoryShortPath(m.row.Path)
	if m.row.Core {
		title += " " + panelAccentStyle.Render("[core]")
	}
	b.title(title)
	b.subtitle(strings.TrimSpace(strings.Join([]string{
		memoryScopeLabel(m.scope()),
		memoryFormatSize(m.row.SizeBytes),
		"updated " + memoryFormatUpdated(m.row.UpdatedAt),
	}, "  ")))
	m.panelMessages(b)
	if lines := strings.Split(strings.TrimRight(m.content, "\n"), "\n"); m.content != "" && len(lines) > 0 {
		shown := lines
		if len(shown) > memoryDetailLineCap {
			shown = shown[:memoryDetailLineCap]
			b.text(panelIndent, fmt.Sprintf("… %d more lines — Edit reads the whole file", len(lines)-memoryDetailLineCap), &panelHintStyle)
		}
		for i, line := range shown {
			b.text(panelIndent+fmt.Sprintf("%4d  ", i+1), line, nil)
		}
	}
	b.tailLine(panelLine{lead: panelIndent, text: "Actions", style: &panelAccentStyle})
	for i := range m.detailActions() {
		b.tailSelectable(i == m.detailCursor, m.detailActions()[i])
		b.tailHit(0, 4096, "detail:"+strconv.Itoa(i))
	}
	b.hint(memoryDetailHint)
	return b.panel()
}

// memoryDetailHint is the detail screen's footer, word for word from the
// prototype.
const memoryDetailHint = "↑/↓ to navigate enter to choose esc to go back"

// editorPanel lays the multiline editor out the way every editor here does:
// the lines above the caret pinned in the head, the caret's line the field,
// the lines below riding the body. The head is a bounded window — only the
// memoryEditorHeadLineCap lines nearest the caret stay pinned, under one row
// naming the lines it left out — so the caret's own line stays on screen
// whatever the file's length. The window is the head's alone: the body keeps
// every line below the caret for the layout's own scroll window, and the text
// the editor saves is never cut.
func (m *memoryPanel) editorPanel() slashPanel {
	b := newPanelBuilder()
	if m.editingRel == "" {
		b.title("New note")
		b.subtitle("Saves to " + memoryScopeLabel(m.scope()))
	} else {
		title := memoryShortPath(m.editingRel)
		if m.row.Core {
			title += " " + panelAccentStyle.Render("[core]")
		}
		b.title(title)
	}
	m.panelMessages(b)
	start := multilineLineStart(m.value, m.caret)
	if start > 0 {
		above := strings.Split(string(m.value[:start-1]), "\n")
		if len(above) > memoryEditorHeadLineCap {
			hidden := len(above) - memoryEditorHeadLineCap
			b.head = append(b.head, panelLine{
				lead:  panelIndent,
				text:  fmt.Sprintf("… %d more line%s above", hidden, memoryPluralSuffix(hidden)),
				style: &panelHintStyle,
			})
			above = above[hidden:]
		}
		for _, line := range above {
			b.subtitle(line)
		}
	}
	end := multilineLineEnd(m.value, m.caret)
	if end < len(m.value) {
		for _, line := range strings.Split(string(m.value[end+1:]), "\n") {
			b.text(panelIndent, line, nil)
		}
	}
	b.hint(memoryEditorHint)
	p := b.panel()
	p.field = &panelField{text: m.value[start:end], cursor: m.caret - start}
	return p
}

// memoryEditorHint is the editor's footer, word for word from the prototype.
const memoryEditorHint = "ctrl+s to save esc to go back"

// newNotePanel is the note form: a title to type, the scope it saves to, and
// the reason a refused title was refused, inline.
func (m *memoryPanel) newNotePanel() slashPanel {
	b := newPanelBuilder()
	b.title("New note")
	b.subtitle("Saves to " + memoryScopeLabel(m.scope()))
	m.panelMessages(b)
	b.hint("enter to continue esc to cancel")
	p := b.panel()
	p.field = &panelField{text: []rune(m.noteTitle), cursor: m.caret}
	return p
}

// memoryResetOptions is the reset screen's rows: least destructive first, the
// cursor always starting on the first of them.
func (m *memoryPanel) memoryResetOptions() []memoryResetChoice {
	p := m.counts[0]
	g := m.counts[1]
	return []memoryResetChoice{
		{scope: memoryScopeProject, label: "This project's memories",
			desc: fmt.Sprintf("Clears %d file%s in this project. Global memory stays.", p, memoryPluralSuffix(p))},
		{scope: memoryScopeGlobal, label: "Global memory",
			desc: fmt.Sprintf("Clears %d global file%s. Project memory stays.", g, memoryPluralSuffix(g))},
		{scope: "all", label: "Everything",
			desc: "Clears every project and global memory."},
	}
}

type memoryResetChoice struct {
	scope string
	label string
	desc  string
}

func memoryPluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// resetPanel asks what to clear, without tabs and without a second title
// inside the body: the heading is the screen.
func (m *memoryPanel) resetPanel() slashPanel {
	b := newPanelBuilder()
	b.title("Reset memories")
	b.text(panelIndent, "Choose what to clear. This cannot be undone.", nil)
	m.panelMessages(b)
	options := m.memoryResetOptions()
	for i, option := range options {
		selected := i == m.resetCursor
		line := panelLine{col: option.label, colWidth: displayLineWidth(option.label)}
		b.addSelectable(selected, line)
		b.hit(0, 4096, "reset-choose:"+strconv.Itoa(i))
		b.text(panelIndent, option.desc, &panelHintStyle)
		b.hit(0, 4096, "reset-choose:"+strconv.Itoa(i))
		if selected {
			b.focusEnd = len(b.body)
		}
	}
	b.hint(memoryResetHint)
	return b.panel()
}

// memoryResetHint is the reset screen's footer, word for word from the
// prototype.
const memoryResetHint = "↑/↓ to navigate enter to confirm esc to go back"

// confirmPanel is a destructive action's own question: what is about to
// happen, that it cannot be undone, and the safe option leading the cursor.
func (m *memoryPanel) confirmPanel() slashPanel {
	b := newPanelBuilder()
	if m.confirmKind == "clear" {
		b.title("Clear content of this file?")
	} else {
		b.title("Delete this note?")
	}
	b.text(panelIndent, "This cannot be undone.", nil)
	m.panelMessages(b)
	question := "Clear content"
	if m.confirmKind != "clear" {
		question = "Delete note"
	}
	b.addSelectable(m.confirmCursor == 0, panelLine{text: question})
	b.hit(0, 4096, "confirm:yes")
	b.addSelectable(m.confirmCursor == 1, panelLine{text: "Keep it"})
	b.hit(0, 4096, "confirm:no")
	b.hint(memoryConfirmHint)
	return b.panel()
}

// memoryConfirmHint is a confirmation's footer.
const memoryConfirmHint = "enter to confirm esc to go back"

// discardPanel asks before an editor's unsaved changes are thrown away, the
// cursor on Keep editing.
func (m *memoryPanel) discardPanel() slashPanel {
	b := newPanelBuilder()
	b.title("Discard changes?")
	m.panelMessages(b)
	b.addSelectable(m.confirmCursor == 0, panelLine{text: "Keep editing"})
	b.hit(0, 4096, "discard:keep")
	b.addSelectable(m.confirmCursor == 1, panelLine{text: "Discard changes"})
	b.hit(0, 4096, "discard:discard")
	b.hint("enter to choose esc to keep editing")
	return b.panel()
}

// memoryScopeLabel is a scope's display name.
func memoryScopeLabel(scope string) string {
	if scope == memoryScopeGlobal {
		return "Global memory"
	}
	return "Project memory"
}
