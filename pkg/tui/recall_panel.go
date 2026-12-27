package tui

// recall_panel.go is the read-only memory recall overlay (plan 585): the
// panel the footer's `memories M/N` entry opens. It shows what entered this
// session tree's model context and what the model actually cited — the counts,
// the recalled memories grouped by how they arrived, and one entry's own detail
// with the cited source lines highlighted.
//
// It reads the shared collector's answer (MemoryRecallSource) and nothing else:
// there is no editing, opening, clearing or toggling here, because managing
// memory is /memories' surface (plan 587). The overlay is composer state like
// the peers and anchor lists — never a modal — and keeps no state of its own
// beyond where the reader is looking, so a replayed or resumed conversation
// shows the same content rebuilt from the same persisted rows.

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
)

// memoryRecallPanelKind is the uiPanel kind of the read-only recall overlay.
const memoryRecallPanelKind = "memory-recall"

// The overlay's clickable rows name themselves through the overlay hit table
// (run.go applyPanelAction), the way the anchor list's rows do.
const (
	memoryRecallEntryAction    = "recall-entry:"
	memoryRecallCitationAction = "recall-citation:"
)

// The list row's two fixed columns: the scope, padded so the path column lines
// up under both scopes, and the path, elided to fit and padded so the kind and
// cited marks do not wander with the path's length.
const (
	recallRowScopeWidth = 8
	recallRowPathWidth  = 36
	recallRowPathElide  = 34
)

// recallMaxExcerptLines is how many lines of an uncited entry's excerpt the
// detail draws: the excerpt is a reminder of the entry, not the entry itself.
const recallMaxExcerptLines = 10

// memoryRecallPanelState is the overlay's view state: the collector's answer,
// the list's row order and the entry open on the detail (-1 on the list).
type memoryRecallPanelState struct {
	recall  *memory.MemoryRecall
	entries []memory.RecalledEntry
	detail  int
}

// newMemoryRecallPanelState orders the collector's entries the way the overlay
// lists them: what was brought in automatically first, what the model looked up
// after, each group in the collector's own order.
func newMemoryRecallPanelState(recall *memory.MemoryRecall) *memoryRecallPanelState {
	state := &memoryRecallPanelState{recall: recall, detail: -1}
	if recall == nil {
		return state
	}
	for _, entry := range recall.Recalled {
		if recallEntryBroughtIn(entry) {
			state.entries = append(state.entries, entry)
		}
	}
	for _, entry := range recall.Recalled {
		if !recallEntryBroughtIn(entry) {
			state.entries = append(state.entries, entry)
		}
	}
	return state
}

// recallEntryBroughtIn reports whether an entry entered the model context on
// its own (the frozen memory instruction) rather than being looked up by the
// model: the overlay's two groups.
func recallEntryBroughtIn(entry memory.RecalledEntry) bool {
	return entry.Source == memory.RecallSourceInjected
}

// groups splits the row order into the two groups the list draws.
func (st *memoryRecallPanelState) groups() (brought, looked []memory.RecalledEntry) {
	for _, entry := range st.entries {
		if recallEntryBroughtIn(entry) {
			brought = append(brought, entry)
		} else {
			looked = append(looked, entry)
		}
	}
	return brought, looked
}

// citations are the records naming one entry. The collector keeps only records
// whose path names a recalled entry and drops fabricated ones internally, so
// every record here belongs to a row the list shows.
func (st *memoryRecallPanelState) citations(index int) []memory.CitationRecord {
	if st == nil || st.recall == nil || index < 0 || index >= len(st.entries) {
		return nil
	}
	id := st.entries[index].ID
	var out []memory.CitationRecord
	for _, record := range st.recall.Cited {
		if record.RecalledID == id {
			out = append(out, record)
		}
	}
	return out
}

// citedIDs are the entries the model cited, for the list's cited mark.
func (st *memoryRecallPanelState) citedIDs() map[string]bool {
	out := make(map[string]bool, len(st.recall.Cited))
	if st == nil || st.recall == nil {
		return out
	}
	for _, record := range st.recall.Cited {
		out[record.RecalledID] = true
	}
	return out
}

// open shows one entry's detail, its cursor on the first citation.
func (st *memoryRecallPanelState) open(panel *uiPanel, index int) {
	if panel == nil || st == nil || index < 0 || index >= len(st.entries) {
		return
	}
	st.detail = index
	panel.cursor = 0
	panel.top = true
}

// accept opens the row the list cursor sits on. On the detail Enter does
// nothing: the detail has nothing to open.
func (st *memoryRecallPanelState) accept(panel *uiPanel) {
	if panel == nil || st == nil || st.detail >= 0 {
		return
	}
	st.open(panel, panel.cursor)
}

// back leaves the detail for the list with the cursor on the entry it showed;
// on the list it reports false, which closes the overlay.
func (st *memoryRecallPanelState) back(panel *uiPanel) bool {
	if panel == nil || st == nil || st.detail < 0 {
		return false
	}
	panel.cursor = st.detail
	st.detail = -1
	panel.top = true
	return true
}

// stepCitation moves the citation the detail highlights, wrapping. An entry
// with one citation (or none) has nothing to switch.
func (st *memoryRecallPanelState) stepCitation(panel *uiPanel, step int) {
	if panel == nil || st == nil || st.detail < 0 {
		return
	}
	n := len(st.citations(st.detail))
	if n < 2 {
		return
	}
	panel.cursor = ((panel.cursor+step)%n + n) % n
}

// memoryRecallCursor is the panel's cursor clamped onto the rows on screen.
func memoryRecallCursor(panel *uiPanel, rows int) int {
	if panel == nil || rows < 1 {
		return 0
	}
	if panel.cursor < 0 {
		return 0
	}
	if panel.cursor >= rows {
		return rows - 1
	}
	return panel.cursor
}

// memoryRecallRows is the overlay's cursor-addressable rows: one per recalled
// entry on the list, one per citation of the open entry on its detail. Only
// the count matters here — the rows' own text is laid out by the builder — but
// it is what keeps the cursor inside the rows a view shows.
func memoryRecallRows(panel *uiPanel) []panelRow {
	if panel == nil || panel.memoryRecall == nil {
		return nil
	}
	st := panel.memoryRecall
	if st.detail < 0 {
		rows := make([]panelRow, 0, len(st.entries))
		for i := range st.entries {
			rows = append(rows, panelRow{label: st.entries[i].Path})
		}
		return rows
	}
	records := st.citations(st.detail)
	rows := make([]panelRow, 0, len(records))
	for range records {
		rows = append(rows, panelRow{})
	}
	return rows
}

// memoryRecallClickAction builds / parses the action string a clickable row
// carries through the overlay hit table.
func memoryRecallClickAction(kind string, index int) string {
	return kind + strconv.Itoa(index)
}

func parseMemoryRecallClick(action, kind string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(action), kind)
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

// applyMemoryRecallClick acts on a click on one of the overlay's own rows: a
// list row opens its detail the way Enter does, a citation row highlights the
// window the source block shows.
func applyMemoryRecallClick(panel *uiPanel, action string) {
	if panel == nil || panel.memoryRecall == nil {
		return
	}
	st := panel.memoryRecall
	if index, ok := parseMemoryRecallClick(action, memoryRecallEntryAction); ok {
		panel.cursor = index
		st.open(panel, index)
		return
	}
	if index, ok := parseMemoryRecallClick(action, memoryRecallCitationAction); ok {
		panel.cursor = index
	}
}

// openMemoryRecallPanel opens the read-only recall overlay the footer's
// `memories M/N` entry names. The view is re-read from the session when it
// opens, so the panel and the footer state the same rows; a session with
// nothing recalled opens nothing, because the footer shows no entry and there
// would be nothing to show. It is composer state like the peers panel: the
// transcript keeps streaming above it and its keys are the panel's.
func openMemoryRecallPanel(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
		return
	}
	source, ok := state.session.(MemoryRecallSource)
	if !ok {
		return
	}
	recall, err := source.MemoryRecall(context.Background(), state.sessionID)
	if err != nil || recall == nil || recall.Counts.Recalled < 1 {
		return
	}
	// Opening the overlay re-reads the view, so the entry the reader clicked
	// states the counts the panel is about to show.
	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
	setUIPanelActive(true)
	state.panel = &uiPanel{
		kind:         memoryRecallPanelKind,
		top:          true,
		memoryRecall: newMemoryRecallPanelState(recall),
	}
	drawUIPanel(renderer, state)
}

// refreshMemoryRecallFooter recomputes the footer's memories entry from the
// session's own recall view. The collector reads this session tree's persisted
// rows, so it is asked again exactly when those rows can have changed: a
// session load, and the start and the end of a turn. A read that fails leaves
// the entry empty rather than showing a count nobody computed.
func refreshMemoryRecallFooter(renderer *Renderer, session Session, sessionID string) {
	if renderer == nil || session == nil {
		return
	}
	source, ok := session.(MemoryRecallSource)
	if !ok {
		renderer.SetMemoryRecallCounts(0, 0)
		return
	}
	recall, err := source.MemoryRecall(context.Background(), strings.TrimSpace(sessionID))
	if err != nil || recall == nil {
		renderer.SetMemoryRecallCounts(0, 0)
		return
	}
	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
}

// buildMemoryRecallPanel renders the read-only recall overlay: the counts, the
// recalled memories grouped by how they arrived, or — once an entry is open —
// its detail. width is the terminal width the panel is built for, which the
// rows' click regions are marked against.
func buildMemoryRecallPanel(b *panelBuilder, panel *uiPanel, width int) {
	b.title("Memory recall")
	var state *memoryRecallPanelState
	if panel != nil {
		state = panel.memoryRecall
	}
	if state == nil || state.recall == nil {
		b.hint("esc to close")
		return
	}
	if state.detail >= 0 && state.detail < len(state.entries) {
		buildMemoryRecallDetail(b, panel, state, width)
		return
	}
	buildMemoryRecallList(b, panel, state, width)
}

// buildMemoryRecallList draws the counts and the two groups of recalled
// memories. Rows are the only selectable things here: the counts and the group
// headings are text.
func buildMemoryRecallList(b *panelBuilder, panel *uiPanel, st *memoryRecallPanelState, width int) {
	b.prelaid(panelIndent, memoryRecallStatsLine(st.recall.Counts))
	cursor := memoryRecallCursor(panel, len(st.entries))
	cited := st.citedIDs()
	row := 0
	emit := func(entry memory.RecalledEntry) {
		b.addSelectable(row == cursor, panelLine{text: memoryRecallListRow(entry, cited[entry.ID]), prelaid: true})
		b.hit(0, width, memoryRecallClickAction(memoryRecallEntryAction, row))
		row++
	}
	brought, looked := st.groups()
	if len(brought) > 0 {
		b.group("Brought in automatically")
		for _, entry := range brought {
			emit(entry)
		}
	}
	if len(looked) > 0 {
		b.group("Looked up by the model")
		for _, entry := range looked {
			emit(entry)
		}
	}
	b.hint("↑/↓ to navigate enter to open esc to close")
}

// memoryRecallStatsLine is the overlay's summary row: how many recalled
// memories the model cited, over how many entered its context, that share as a
// percentage and a thin bar of it. It states the figures and never a verdict on
// them: nothing cited is a count, not a conclusion.
func memoryRecallStatsLine(counts memory.RecallCounts) string {
	const meterCells = 12
	cited, recalled := counts.Cited, counts.Recalled
	if recalled < 1 {
		cited, recalled = 0, 0
	}
	filled := (counts.CitedPercent*meterCells + 50) / 100
	if filled < 0 {
		filled = 0
	}
	if filled > meterCells {
		filled = meterCells
	}
	meter := panelAccentStyle.Render(strings.Repeat("━", filled)) +
		panelGlyphStyle.Render(strings.Repeat("─", meterCells-filled))
	return panelTitleStyle.Render(strconv.Itoa(cited)+" cited") +
		panelGlyphStyle.Render(" / "+strconv.Itoa(recalled)+" recalled") +
		panelAccentStyle.Render("  "+strconv.Itoa(counts.CitedPercent)+"% cited") +
		"  " + meter
}

// memoryRecallListRow is one list row: the scope, the short path, the kind of
// an automatically brought-in entry, and the cited mark when the model cited
// it. A looked-up entry names no kind — how it arrived is already its group
// heading — and nothing on the row says a memory was cut short: a trimmed
// entry counts and reads like any other.
func memoryRecallListRow(entry memory.RecalledEntry, cited bool) string {
	scope := entry.Scope
	if pad := recallRowScopeWidth - displayLineWidth(scope); pad > 0 {
		scope += strings.Repeat(" ", pad)
	}
	path := recallElide(recallShortPath(entry.Path), recallRowPathElide)
	padded := path
	if pad := recallRowPathWidth - displayLineWidth(path); pad > 0 {
		padded += strings.Repeat(" ", pad)
	}
	row := panelGlyphStyle.Render(scope) + "  " + padded
	if recallEntryBroughtIn(entry) {
		if kind := strings.TrimSpace(entry.Kind); kind != "" {
			row += "  " + panelGlyphStyle.Render(kind)
		}
	}
	if cited {
		row += "  " + panelAccentStyle.Render("cited")
	}
	// The column padding only lines up the marks behind the path; a row with
	// no mark behind it does not drag its padding to the end of the line.
	return strings.TrimRight(row, " ")
}

// buildMemoryRecallDetail draws one recalled memory: what it is, and — when
// the model cited it — the source lines it was cited for and every citation
// record naming it. An uncited entry shows what the model was shown instead,
// plus the one honest sentence about a memory nobody cited.
func buildMemoryRecallDetail(b *panelBuilder, panel *uiPanel, st *memoryRecallPanelState, width int) {
	entry := st.entries[st.detail]
	records := st.citations(st.detail)
	b.prelaid(panelIndent, entry.Path)
	b.prelaid(panelIndent, recallDetailMeta(st.recall, entry))
	if len(records) == 0 {
		b.group(recallExcerptHeading(entry))
		for i, line := range strings.Split(entry.Excerpt, "\n") {
			if i >= recallMaxExcerptLines {
				break
			}
			b.text(panelIndent, line, &panelGlyphStyle)
		}
		b.blank()
		b.text(panelIndent, "Not cited. It may be unused — or simply not reported.", &panelHintStyle)
		b.hint("esc to go back")
		return
	}
	cursor := memoryRecallCursor(panel, len(records))
	buildRecallSource(b, entry, records[cursor])
	heading := "Cited"
	if len(records) > 1 {
		heading = "Cited " + strconv.Itoa(len(records)) + "×"
	}
	b.group(heading)
	for i, record := range records {
		active := i == cursor
		b.addSelectable(active, panelLine{text: recallCitationRow(st.recall, record, active), prelaid: true})
		b.hit(0, width, memoryRecallClickAction(memoryRecallCitationAction, i))
		if note := strings.TrimSpace(record.Note); note != "" {
			b.prelaid(panelIndent+"  ", panelGlyphStyle.Render("“"+note+"”"))
			b.hit(0, width, memoryRecallClickAction(memoryRecallCitationAction, i))
		}
	}
	hint := "esc to go back"
	if len(records) > 1 {
		hint = "←/→ citation esc to go back"
	}
	b.hint(hint)
}

// recallExcerptHeading names the block an uncited entry's detail shows: what
// was brought in carries its snapshot of the file, what the model looked up
// carries the result it read.
func recallExcerptHeading(entry memory.RecalledEntry) string {
	if recallEntryBroughtIn(entry) {
		return "Snapshot"
	}
	return "Result"
}

// recallDetailMeta is the detail's one meta row: the scope, how the entry
// arrived, the entry's own token count, when it first entered the context and
// from whose session. It describes this entry and never aggregates the
// session's tokens or its subagents.
func recallDetailMeta(recall *memory.MemoryRecall, entry memory.RecalledEntry) string {
	arrival := "looked up"
	if recallEntryBroughtIn(entry) {
		arrival = "brought in"
	}
	parts := []string{entry.Scope, arrival}
	if entry.Tokens > 0 {
		parts = append(parts, strconv.Itoa(entry.Tokens)+" tokens")
	}
	if when := recallClock(entry.FirstSeen.At); when != "" {
		parts = append(parts, when)
	}
	if who := recallSessionWho(recall, entry.FirstSeen.SessionID, entry.FirstSeen.Agent); who != "" {
		parts = append(parts, who)
	}
	return panelGlyphStyle.Render(strings.Join(parts, "  "))
}

// recallCitationRow is one citation record's own row: when it was made, from
// which session, and the line range it names. The row the source block above
// is highlighting is drawn in the panel's accent colour.
func recallCitationRow(recall *memory.MemoryRecall, record memory.CitationRecord, active bool) string {
	parts := make([]string, 0, 3)
	if when := recallClock(record.At); when != "" {
		parts = append(parts, when)
	}
	if who := recallSessionWho(recall, record.SessionID, record.Agent); who != "" {
		parts = append(parts, who)
	}
	if label := recallRangeLabel(record.LineStart, record.LineEnd); label != "" {
		parts = append(parts, label)
	}
	text := strings.Join(parts, "  ")
	if active {
		return panelAccentStyle.Render(text)
	}
	return panelGlyphStyle.Render(text)
}

// buildRecallSource draws one citation's source lines: the snapshot lines
// around the cited range, numbered as the file numbers them, with the cited
// lines themselves highlighted. A record the collector could not vouch for
// says so plainly — no range, no highlight and no invented line.
func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord) {
	head := panelAccentStyle.Render("Source")
	label := ""
	if record.Available && record.Window != nil {
		label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)
	} else {
		label = recallRangeLabel(record.LineStart, record.LineEnd)
	}
	if label != "" {
		head += panelGlyphStyle.Render("  " + label)
	}
	b.prelaid(panelIndent, head)
	if !record.Available || record.Window == nil {
		b.text(panelIndent, "Location not recorded. No highlight available.", &panelHintStyle)
		return
	}
	lines := recallSourceLines(entry, record)
	numberWidth := 0
	for _, line := range lines {
		if w := len(strconv.Itoa(line.Number)); w > numberWidth {
			numberWidth = w
		}
	}
	for _, line := range lines {
		number := strconv.Itoa(line.Number)
		if pad := numberWidth - len(number); pad > 0 {
			number = strings.Repeat(" ", pad) + number
		}
		text := line.Text
		if strings.TrimSpace(text) == "" {
			text = " "
		}
		if line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine {
			b.prelaid(panelIndent, panelTitleStyle.Render(number+"  "+text))
			continue
		}
		b.prelaid(panelIndent, panelGlyphStyle.Render(number)+"  "+text)
	}
}

// recallSourceLines is the context a citation's source block shows: the
// snapshot lines within two lines of the cited range, in absolute file line
// numbers. The snapshot is what the model was shown, so the block never draws
// a line that was never in its context.
func recallSourceLines(entry memory.RecalledEntry, record memory.CitationRecord) []memory.RecallSnapshotLine {
	if record.Window == nil {
		return nil
	}
	from, to := record.Window.StartLine-2, record.Window.EndLine+2
	var out []memory.RecallSnapshotLine
	if entry.Snapshot != nil {
		for _, line := range entry.Snapshot.Lines {
			if line.Number >= from && line.Number <= to {
				out = append(out, line)
			}
		}
	}
	if len(out) == 0 {
		out = append(out, record.Window.Lines...)
	}
	return out
}

// recallRangeLabel names a cited line range the way a reader reads it, or
// nothing when the record carries no usable range.
func recallRangeLabel(start, end int) string {
	if start < 1 || end < 1 {
		return ""
	}
	if start == end {
		return "line " + strconv.Itoa(start)
	}
	return "lines " + strconv.Itoa(start) + "-" + strconv.Itoa(end)
}

// recallSessionWho names where an entry arrived from or a citation was made:
// "main" for the conversation's own session, otherwise the subagent's name
// when the tree gave it one, or a short session key.
func recallSessionWho(recall *memory.MemoryRecall, sessionID, agent string) string {
	sessionID = strings.TrimSpace(sessionID)
	if recall != nil {
		for _, ref := range recall.Sessions {
			if ref.ID != sessionID {
				continue
			}
			if ref.Role == memory.RecallRoleMain {
				return "main"
			}
			if name := strings.TrimSpace(ref.Name); name != "" {
				return "subagent (" + name + ")"
			}
			break
		}
	}
	if sessionID == "" {
		if strings.TrimSpace(agent) == memory.RecallAgentMain {
			return "main"
		}
		return ""
	}
	if strings.TrimSpace(agent) == memory.RecallAgentMain {
		return "main"
	}
	return "subagent (" + shortAgentID(sessionID) + ")"
}

// recallClock is the time an entry arrived or a citation was made, as the
// reader's own clock reads it. A value that is not a timestamp is shown as it
// came rather than guessed into one.
func recallClock(at string) string {
	trimmed := strings.TrimSpace(at)
	if trimmed == "" {
		return ""
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return trimmed
	}
	return parsed.Local().Format("15:04")
}

// recallTimestampPrefix is the timestamp a generated note or rollout summary
// file name starts with.
var recallTimestampPrefix = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}(-[A-Za-z0-9]{4})?-`)

// recallShortPath shortens a memory path for a list row: a generated file
// keeps its directory and drops the timestamp prefix, so two notes of one day
// are told apart by what they are about rather than by when they were written.
func recallShortPath(path string) string {
	dir, base := "", path
	if i := strings.LastIndex(path, "/"); i >= 0 {
		dir, base = path[:i+1], path[i+1:]
	}
	switch dir {
	case memory.AdHocNotesDir + "/", "rollout_summaries/", "context/":
		base = recallTimestampPrefix.ReplaceAllString(base, "")
	}
	return dir + base
}

// recallElide shortens a path to n display cells by keeping its head and its
// tail around one ellipsis: a note's name at the end is what tells two notes
// apart, so it is the last thing to go.
func recallElide(text string, n int) string {
	if n < 2 || displayLineWidth(text) <= n {
		return text
	}
	runes := []rune(text)
	head := (n - 1) * 52 / 100
	if head < 1 {
		head = 1
	}
	tail := n - 1 - head
	if head+tail >= len(runes) {
		return text
	}
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}
