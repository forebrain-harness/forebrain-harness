package tui

import (
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	anchorTitleLimit = 160 // runes; same limit as the web anchors (plan 548)
	anchorReplyLimit = 300 // runes
)

// anchorEntry is one session anchor in the view on screen: the block holding
// the prompt, the absolute transcript row its card starts on (from the last
// renderViewport layout) and the card's drawn row count. title and reply are
// derived lazily — only for the Ctrl+O list snapshot (anchorEntriesWithExcerpts)
// — never on the paint path: the transcript repaints on every streamed delta,
// the working tick, the caret blink and every hover, and the rail itself has
// no preview card, so the paint only ever needs the layout facts.
type anchorEntry struct {
	blockID  int
	row      int
	rowCount int
	title    string
	reply    string
}

// shownAnchor is one anchor tick a paint drew on the rail: the anchor's index
// in the view's anchor list and the screen cells a click on it occupies.
type shownAnchor struct {
	index int
	span  screenSpan
}

// anchorAt reports the anchor whose rail tick covers this screen cell, or -1.
func (s shownScreen) anchorAt(col, row int) int {
	for _, a := range s.anchors {
		if a.span.contains(col, row) {
			return a.index
		}
	}
	return -1
}

// anchorRailPitch is the body rows between two rail ticks: one blank row
// keeps the ticks readable as a rail rather than a solid edge.
const anchorRailPitch = 2

// anchorRailSlot is one anchor the paint puts on the rail and the body row
// its tick sits on.
type anchorRailSlot struct {
	index int
	row   int
}

// anchorRailSlots lays out the rail's window of ticks for a body of
// bodyHeight rows: up to bodyHeight/anchorRailPitch ticks, a window over the
// anchor list centred on the highlighted anchor and clamped to the list's
// ends, with the window itself centred vertically in the body. The rail is a
// fixed list of the anchors near the reader — not a tick at each card's
// transcript row — so a long session keeps its rail even while every prompt
// card is scrolled off screen. nil when there are no anchors or the body
// cannot hold one tick.
func anchorRailSlots(total, highlighted, bodyHeight int) []anchorRailSlot {
	if total < 1 || bodyHeight < 1 {
		return nil
	}
	most := bodyHeight / anchorRailPitch
	if most < 1 {
		most = 1
	}
	if most > total {
		most = total
	}
	if highlighted < 0 || highlighted >= total {
		highlighted = 0
	}
	first := highlighted - (most-1)/2
	if first < 0 {
		first = 0
	}
	if first > total-most {
		first = total - most
	}
	span := (most-1)*anchorRailPitch + 1
	top := (bodyHeight - span) / 2
	if top < 0 {
		top = 0
	}
	slots := make([]anchorRailSlot, most)
	for i := range slots {
		slots[i] = anchorRailSlot{index: first + i, row: top + i*anchorRailPitch}
	}
	return slots
}

// anchorsFromView lists the view's anchors in transcript order, carrying only
// the layout facts (block id, start row, row count) — cheap enough for the
// paint path: one pass over the blocks and one map over the render's spans,
// no formatting and no regexps. Only FrameUser blocks whose frame carries
// Anchor are anchors (set where the person's own message is built, never for
// peer messages or subagent prompts). A block the layout gave no rows has no
// row and is not listed, and a prompt whose content is all whitespace is not
// an anchor.
func anchorsFromView(vm *viewModel, vr viewportRender) []anchorEntry {
	if vm == nil {
		return nil
	}
	spanByID := make(map[int]lineSpan, len(vr.spans))
	for _, span := range vr.spans {
		spanByID[span.blockID] = span
	}
	anchors := make([]anchorEntry, 0, 4)
	for _, b := range vm.blocks {
		if b == nil {
			continue
		}
		f := b.frame
		if f.Kind != FrameUser || !f.Anchor || strings.TrimSpace(f.Content) == "" {
			continue
		}
		span, ok := spanByID[b.id]
		if !ok || span.rowCount == 0 {
			continue
		}
		anchors = append(anchors, anchorEntry{
			blockID:  b.id,
			row:      span.startRow,
			rowCount: span.rowCount,
		})
	}
	return anchors
}

// anchorEntriesWithExcerpts returns a copy of entries with title and reply
// filled in from the view's blocks: the first non-empty line of each prompt
// and the markdown-cleaned excerpt of the last non-empty assistant block
// between it and the next anchor. It walks the view once and runs the regexps
// only here — the Ctrl+O list snapshot, never a paint.
func anchorEntriesWithExcerpts(vm *viewModel, entries []anchorEntry) []anchorEntry {
	out := append([]anchorEntry(nil), entries...)
	if vm == nil || len(out) == 0 {
		return out
	}
	next := 0
	for _, b := range vm.blocks {
		if b == nil {
			continue
		}
		f := b.frame
		if f.Kind == FrameAssistant {
			if next > 0 {
				if text := strings.TrimSpace(f.Content); text != "" {
					out[next-1].reply = anchorReplySnippet(text)
				}
			}
			continue
		}
		if next < len(out) && b.id == out[next].blockID {
			out[next].title = anchorTitle(f.Content)
			next++
		}
	}
	return out
}

// anchorRowsOf returns the anchors' absolute start rows for activeAnchorIndex.
func anchorRowsOf(anchors []anchorEntry) []int {
	rows := make([]int, len(anchors))
	for i, a := range anchors {
		rows[i] = a.row
	}
	return rows
}

// activeAnchorIndex is the shared reading-line rule: the last anchor whose
// start row is at or above readingLine; the first anchor when every anchor sits
// below it; -1 when there are none.
func activeAnchorIndex(rows []int, readingLine int) int {
	if len(rows) == 0 {
		return -1
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i] <= readingLine {
			return i
		}
	}
	return 0
}

// anchorTitle is the prompt's first non-empty line, whitespace collapsed and
// cut to anchorTitleLimit characters with a trailing ellipsis.
func anchorTitle(content string) string {
	for _, line := range strings.Split(content, "\n") {
		if title := collapseAnchorWhitespace(line); title != "" {
			return truncateAnchorRunes(title, anchorTitleLimit)
		}
	}
	return ""
}

func collapseAnchorWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateAnchorRunes(s string, max int) string {
	if max < 1 || utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max]) + "…"
}

var (
	anchorLinkPattern     = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	anchorBacktickPattern = regexp.MustCompile("`+")
	anchorStarsPattern    = regexp.MustCompile(`\*+`)
	anchorListPrefix      = regexp.MustCompile(`^([-+*]|\d+[.)])\s+`)
)

// anchorReplySnippet turns a reply's markdown into a one-paragraph excerpt:
// fence lines dropped, heading/quote/list markers removed, links reduced to
// their text, emphasis and backticks stripped, whitespace collapsed, and the
// result cut to anchorReplyLimit characters.
func anchorReplySnippet(text string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		trimmed = strings.TrimLeft(trimmed, "#>")
		trimmed = anchorListPrefix.ReplaceAllString(trimmed, "")
		kept = append(kept, trimmed)
	}
	joined := collapseAnchorWhitespace(strings.Join(kept, " "))
	joined = anchorLinkPattern.ReplaceAllString(joined, "$1")
	joined = anchorBacktickPattern.ReplaceAllString(joined, "")
	joined = strings.ReplaceAll(joined, "**", "")
	joined = strings.ReplaceAll(joined, "__", "")
	joined = anchorStarsPattern.ReplaceAllString(joined, "")
	return truncateAnchorRunes(joined, anchorReplyLimit)
}

// anchorJumpAction / parseAnchorJumpAction carry an anchor-list row's mouse
// click through the overlay hit table (run.go applyPanelAction).
func anchorJumpAction(index int) string {
	return "anchor:" + strconv.Itoa(index)
}

func parseAnchorJumpAction(action string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(action), "anchor:")
	if !ok {
		return 0, false
	}
	index, err := strconv.Atoi(rest)
	if err != nil || index < 0 {
		return 0, false
	}
	return index, true
}

// AnchorEntries returns the anchors of the view on screen as the last paint
// laid them out, with title and reply filled in for the list panel: the
// excerpts are derived here, once per panel open, never on the paint path.
// nil outside viewport mode or with none.
func (r *Renderer) AnchorEntries() []anchorEntry {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode || len(r.vpAnchors) == 0 {
		return nil
	}
	return anchorEntriesWithExcerpts(r.activeVMLocked(), r.vpAnchors)
}

// ActiveAnchorIndex is the reading-line anchor of the view on screen, -1 when
// the view has none. It says where the reader is, not what is highlighted.
func (r *Renderer) ActiveAnchorIndex() int {
	if r == nil {
		return -1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return -1
	}
	return r.vpActiveAnchor
}

// HighlightedAnchorIndex is the anchor the UI treats as current: the
// navigation cursor while it names an anchor of the current paint (the last
// tick clicked, stepped to or chosen in the list), else the reading-line
// anchor. -1 when the view has none.
func (r *Renderer) HighlightedAnchorIndex() int {
	if r == nil {
		return -1
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return -1
	}
	return r.highlightedAnchorLocked()
}

// highlightedAnchorLocked is HighlightedAnchorIndex without the lock. Caller
// holds r.mu.
func (r *Renderer) highlightedAnchorLocked() int {
	if r.vpAnchorCursor >= 0 && r.vpAnchorCursor < len(r.vpAnchors) {
		return r.vpAnchorCursor
	}
	return r.vpActiveAnchor
}

// ViewportJumpToAnchor scrolls the anchor at index into the middle of the
// transcript body (clamped to the scroll range), clearing any selection and
// setting the navigation cursor to it.
func (r *Renderer) ViewportJumpToAnchor(index int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode {
		return
	}
	r.jumpToAnchorLocked(index)
}

// ViewportStepAnchor jumps to the anchor before (-1) or after (+1) the
// highlighted one — the navigation cursor when set, else the reading-line
// anchor — and moves the cursor there. At either end it does nothing and
// reports false.
func (r *Renderer) ViewportStepAnchor(delta int) bool {
	if r == nil || delta == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.viewportMode || len(r.vpAnchors) == 0 {
		return false
	}
	current := r.highlightedAnchorLocked()
	if current < 0 || current >= len(r.vpAnchors) {
		current = 0
	}
	next := current + delta
	if next < 0 || next >= len(r.vpAnchors) {
		return false
	}
	r.jumpToAnchorLocked(next)
	return true
}

// jumpToAnchorLocked scrolls anchor index into the middle of the body and
// sets the navigation cursor to it, so the highlight stays on the anchor the
// jump asked for even when the scroll clamps at either end. Caller holds r.mu.
func (r *Renderer) jumpToAnchorLocked(index int) {
	if index < 0 || index >= len(r.vpAnchors) {
		return
	}
	a := r.vpAnchors[index]
	bodyHeight := r.vpBodyHeight
	if bodyHeight < 1 {
		bodyHeight = 1
	}
	maxOffset := r.vpLastRender.maxScrollOffset()
	target := a.row - maxInt(0, (bodyHeight-a.rowCount)/2)
	if target > maxOffset {
		target = maxOffset
	}
	if target < 0 {
		target = 0
	}
	r.vpAnchorCursor = index
	r.vpScrollOffset = target
	r.vpFollow = target >= maxOffset
	if r.vpFollow {
		r.vpNewMessages = 0
	}
	r.vpHoverRow = -1
	r.vpControlHover = hoverTargetNone
	r.vpHoverAnchor = -1
	r.selectClearLocked()
	r.paintViewportLocked()
}
