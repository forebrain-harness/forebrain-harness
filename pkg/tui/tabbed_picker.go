package tui

import (
	"sort"
	"strconv"
	"strings"
)

// selectRichTabbed opens the tabbed picker when the selector supports it and
// falls back to the plain rich picker for every other selector, so callers
// name the shape they want without having to probe for the capability.
func selectRichTabbed(sel Selector, label string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error) {
	if tabbed, ok := sel.(TabbedRichSelector); ok {
		return tabbed.SelectRichTabbed(label, items, opts)
	}
	return sel.SelectRich(label, items, opts.DefaultIdx)
}

// multiSelectSelector is what a multi-select needs of a selector: one
// implementation of the check-box list for every caller, whether or not the
// caller carries the setup's own prompt set.
type multiSelectSelector interface {
	MultiSelect(label string, options []string, defaultOptions []string) ([]string, bool, error)
}

// multiSelectRichTabbed opens the tabbed multi-select, falling back to a plain
// MultiSelect whose options name each row's category so the tabs' information
// survives even without the tabbed picker.
func multiSelectRichTabbed(sel multiSelectSelector, label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	if tabbed, ok := sel.(TabbedRichSelector); ok {
		return tabbed.MultiSelectRichTabbed(label, items, opts)
	}
	labels := tabbedFallbackLabels(items)
	defaults := make([]string, 0, len(opts.Checked))
	for _, idx := range opts.Checked {
		defaults = append(defaults, labels[idx])
	}
	selected, ok, err := sel.MultiSelect(label, labels, defaults)
	if err != nil || !ok {
		return nil, ok, err
	}
	index := make(map[string]int, len(labels))
	for i, l := range labels {
		index[strings.TrimSpace(l)] = i
	}
	out := make([]int, 0, len(selected))
	for _, label := range selected {
		out = append(out, index[strings.TrimSpace(label)])
	}
	sort.Ints(out)
	return out, true, nil
}

// tabbedFallbackLabels names each row for a selector that cannot show tabs:
// the label with its category in parentheses, de-duplicated so every option
// stays unique when one name sits in several tabs.
func tabbedFallbackLabels(items []SelectItem) []string {
	seen := make(map[string]int, len(items))
	labels := make([]string, 0, len(items))
	for _, item := range items {
		label := strings.TrimSpace(item.Label) + " (" + strings.TrimSpace(item.Category) + ")"
		if n, dup := seen[label]; dup {
			n++
			seen[label] = n
			label += " #" + strconv.Itoa(n)
		} else {
			seen[label] = 1
		}
		labels = append(labels, label)
	}
	return labels
}

// tabbedPickerState is a tabbed picker's whole state, kept apart from the key
// loop so the layout can be laid out and checked on its own.
type tabbedPickerState struct {
	items     []SelectItem
	tabs      []string // categories, in first-appearance order
	tabOf     []int    // per item, its index in tabs
	uncounted map[string]bool
	tab       int   // the tab shown
	matches   []int // per tab, its selectable rows matching the filter
	visible   []int // indices into items: the shown tab's matching rows, best match first
	cursor    int   // index into visible
	nameWidth int   // widest label of all items, at most panelNameColumnMax
	filter    filterField
	inFilter  bool // the keyboard is in the filter, not on the rows
	noFilter  bool // too few rows to need a filter: none is shown
	// configPage draws the picker as the /config overview (plan 325): airier
	// rows and no filter box. Every other tabbed picker leaves it false and
	// keeps the shape it has always drawn.
	configPage bool
	// chrome is the /config panel's tab bar as the panel draws it on every one
	// of its pages (plan 350); nil on every other tabbed picker, which keeps
	// the bar its categories draw.
	chrome  *panelChrome
	multi   bool
	checked map[int]bool // indices into items (multi-select only)
	esc     string
}

// newTabbedPickerState opens on the row the options name — the row the user
// left the picker on — or on the first row of the first tab. nameWidth is
// taken over every item, so neither typing a filter nor switching tabs moves
// the description column.
func newTabbedPickerState(items []SelectItem, opts TabbedSelectOptions, multi bool, esc string) *tabbedPickerState {
	p := &tabbedPickerState{
		items:     items,
		uncounted: make(map[string]bool, len(opts.Uncounted)),
		multi:     multi,
		checked:   make(map[int]bool, len(opts.Checked)),
		esc:       esc,
	}
	for _, name := range opts.Uncounted {
		p.uncounted[name] = true
	}
	for _, idx := range opts.Checked {
		p.checked[idx] = true
	}
	tabIndex := make(map[string]int, len(items))
	p.tabOf = make([]int, len(items))
	selectable := 0
	for i, item := range items {
		if !item.Disabled {
			selectable++
		}
		if _, ok := tabIndex[item.Category]; !ok {
			tabIndex[item.Category] = len(p.tabs)
			p.tabs = append(p.tabs, item.Category)
		}
		p.tabOf[i] = tabIndex[item.Category]
		if w := displayLineWidth(item.Label); w > p.nameWidth {
			p.nameWidth = w
		}
	}
	p.nameWidth = min(p.nameWidth, panelNameColumnMax)
	// The rows of every tab count: the filter reaches across tabs.
	p.noFilter = !pickerShowsFilter(selectable)
	p.rebuild()
	p.focus(opts.DefaultIdx)
	return p
}

// filterPass scores every row against the filter and counts the matches of
// every tab in the same pass.
func (p *tabbedPickerState) filterPass() (query string, ranks map[int]int) {
	p.matches = make([]int, len(p.tabs))
	ranks = make(map[int]int, len(p.items))
	query = strings.ToLower(strings.TrimSpace(p.filter.text))
	for i, item := range p.items {
		if item.Disabled {
			continue
		}
		rank := pickerMatchRank(item.Label, item.Description, query)
		if rank < 0 {
			continue
		}
		ranks[i] = rank
		p.matches[p.tabOf[i]]++
	}
	return query, ranks
}

// revisible gathers the shown tab's matching rows, best match first, in the
// items' own order within a rank.
func (p *tabbedPickerState) revisible(ranks map[int]int) {
	p.visible = p.visible[:0]
	for i := range p.items {
		if _, ok := ranks[i]; !ok || p.tabOf[i] != p.tab {
			continue
		}
		p.visible = append(p.visible, i)
	}
	sort.SliceStable(p.visible, func(a, b int) bool {
		return ranks[p.visible[a]] < ranks[p.visible[b]]
	})
}

func (p *tabbedPickerState) rebuild() {
	query, ranks := p.filterPass()
	// A filter the shown tab cannot answer would leave the user staring at
	// "No matches" while another tab holds the answer, so the picker moves to
	// the first tab that does match.
	if query != "" && p.matches[p.tab] == 0 {
		for t, n := range p.matches {
			if n > 0 {
				p.tab = t
				break
			}
		}
	}
	p.revisible(ranks)
	// The cursor returns to the first row after every filter change, as the
	// plain rich picker does.
	p.cursor = 0
}

// switchTab steps to the next tab that has matches, wrapping around the tab
// bar; when no other tab matches the filter it keeps the tab, leaving the
// filter visible as the reason the list is empty.
func (p *tabbedPickerState) switchTab(step int) {
	if len(p.tabs) == 0 {
		return
	}
	for n := 1; n <= len(p.tabs); n++ {
		t := ((p.tab+step*n)%len(p.tabs) + len(p.tabs)) % len(p.tabs)
		if t == p.tab {
			return
		}
		if p.matches[t] == 0 {
			continue
		}
		p.tab = t
		p.cursor = 0
		_, ranks := p.filterPass()
		p.revisible(ranks)
		return
	}
}

// focus moves to the row's tab and puts the cursor on the row, so a picker
// reopened after a cancelled sub-flow lands where the user left it.
func (p *tabbedPickerState) focus(idx int) {
	if idx < 0 || idx >= len(p.items) || p.items[idx].Disabled {
		return
	}
	p.tab = p.tabOf[idx]
	_, ranks := p.filterPass()
	p.revisible(ranks)
	for ci, i := range p.visible {
		if i == idx {
			p.cursor = ci
			return
		}
	}
	p.cursor = 0
}

func (p *tabbedPickerState) current() int {
	if len(p.visible) == 0 {
		return -1
	}
	return p.visible[p.cursor]
}

func (p *tabbedPickerState) toggle() {
	if !p.multi {
		return
	}
	idx := p.current()
	if idx < 0 {
		return
	}
	if p.checked[idx] {
		delete(p.checked, idx)
	} else {
		p.checked[idx] = true
	}
}

func (p *tabbedPickerState) checkedIndices() []int {
	out := make([]int, 0, len(p.checked))
	for idx, on := range p.checked {
		if on {
			out = append(out, idx)
		}
	}
	sort.Ints(out)
	return out
}

// tabStepKey reports whether a key is one of the two arrows that step through
// a picker's tabs while the keyboard is on its rows: /status answers them the
// same way, and a /config page — which shows no filter box to move a caret in —
// answers nothing else with them (plan 350).
func tabStepKey(k rawKey) bool { return k == rawKeyLeft || k == rawKeyRight }

// panel lays the tabbed picker out as a slash panel: the label and the filter
// in the head, the tab bar under them when there is more than one tab, the
// shown tab's rows in two columns, and the keys.
func (p *tabbedPickerState) panel(label string) slashPanel {
	b := newPanelBuilder()
	b.unmarked = p.inFilter
	if p.chrome != nil {
		// The bar is the panel's chrome (plan 350): the labels and counts it
		// fixes, with the tab the picker shows marked.
		chrome := *p.chrome
		chrome.Active = p.tab
		b.chrome(&chrome)
	} else {
		pickerHead(b, label)
		if len(p.tabs) > 1 {
			b.tabs(p.tabChips())
		}
	}
	for ci, idx := range p.visible {
		if p.configPage {
			// One blank line between rows — the overview breathes the way
			// the prototype's padded rows do (plan 325 D5); the layout's own
			// blank under the tab bar sets the first row off the bar.
			b.breathe()
		}
		if p.configPage {
			// A /config overview row is the prototype's two-line block: the
			// section's title, its summary under it, and the one status word
			// a section nobody stored carries (plan 350).
			b.selectableBlock(ci == p.cursor, p.items[idx].Label, strings.TrimSpace(p.items[idx].Description), p.items[idx].Value, p.items[idx].Status)
			continue
		}
		lead := ""
		if p.multi {
			lead = selectorUncheckedGlyph + " "
			if p.checked[idx] {
				lead = selectorCheckedGlyph + " "
			}
		}
		b.selectableColumnsValue(ci == p.cursor, lead, p.items[idx].Label, p.nameWidth, strings.TrimSpace(p.items[idx].Description), "", p.items[idx].Value, p.items[idx].Status)
	}
	if len(p.visible) == 0 {
		b.text(panelIndent, "No matches", nil)
	}
	if p.chrome != nil {
		// The /config overview names its keys the prototype's way (plan 350):
		// the bar is navigation, and Enter opens the section under the cursor.
		b.hint("↑/↓ to navigate Enter to open Esc to close")
	} else {
		b.hint(tabbedFooterHint(len(p.tabs) > 1, p.multi, p.esc))
	}
	panel := b.panel()
	if !p.noFilter {
		panel.field = p.filter.pickerField(p.inFilter)
	}
	return panel
}

// tabChips styles the tab bar: the tab shown in the /status tab colour, a tab
// the filter leaves empty dimmed (Tab skips it), its row count beside every
// counted tab.
func (p *tabbedPickerState) tabChips() []string {
	chips := make([]string, len(p.tabs))
	for t, name := range p.tabs {
		text := name
		if !p.uncounted[name] {
			text = name + " " + strconv.Itoa(p.matches[t])
		}
		switch {
		case t == p.tab:
			chips[t] = panelTabStyle.Render(text)
		case p.matches[t] == 0:
			chips[t] = panelHintStyle.Render(text)
		default:
			chips[t] = text
		}
	}
	return chips
}

func tabbedFooterHint(switchable, multi bool, esc string) string {
	if esc == "" {
		esc = "Esc to cancel"
	}
	parts := make([]string, 0, 4)
	if switchable {
		parts = append(parts, "Tab to switch")
	}
	parts = append(parts, "↑/↓ to navigate")
	if multi {
		parts = append(parts, "Space to select")
	}
	parts = append(parts, "Enter to confirm", esc)
	return strings.Join(parts, " ")
}

// SelectRichTabbed opens the tabbed picker and returns the index into items
// of the row chosen.
func (s *rawSelector) SelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) (int, bool, error) {
	p, ok, err := s.tabbedKeyLoop(label, items, opts, false, false, nil)
	if err != nil || !ok || p.current() < 0 {
		return -1, false, err
	}
	return p.current(), true, nil
}

// SelectRichTabbedPage is SelectRichTabbed as the /config overview draws it
// (plan 325): the tab bar stays — it is navigation, the way /status keeps
// its own — with one blank line under it, airier rows and no filter box.
// chrome is that bar as the panel draws it on every page; its active tab is
// the picker's, which owns the switching (plan 350).
func (s *rawSelector) SelectRichTabbedPage(label string, items []SelectItem, opts TabbedSelectOptions, chrome *panelChrome) (int, bool, error) {
	p, ok, err := s.tabbedKeyLoop(label, items, opts, false, true, chrome)
	if err != nil || !ok || p.current() < 0 {
		return -1, false, err
	}
	return p.current(), true, nil
}

// MultiSelectRichTabbed opens the tabbed picker with check boxes and returns
// the indices into items checked on confirm, ascending.
func (s *rawSelector) MultiSelectRichTabbed(label string, items []SelectItem, opts TabbedSelectOptions) ([]int, bool, error) {
	p, ok, err := s.tabbedKeyLoop(label, items, opts, true, false, nil)
	if err != nil || !ok {
		return nil, false, err
	}
	return p.checkedIndices(), true, nil
}

// tabbedKeyLoop is the one key loop behind the tabbed primitives, shaped
// after selectRichPaged: it renders the panel, then reads keys until the user
// confirms or cancels, reporting ok only for a confirmation. configPage draws
// the loop's pages the /config panel's way (plan 325).
func (s *rawSelector) tabbedKeyLoop(label string, items []SelectItem, opts TabbedSelectOptions, multi, configPage bool, chrome *panelChrome) (*tabbedPickerState, bool, error) {
	if len(items) == 0 {
		return nil, false, nil
	}
	release, err := s.acquireComposerInput()
	if err != nil {
		return nil, false, err
	}
	defer release()

	p := newTabbedPickerState(items, opts, multi, s.escHint())
	p.configPage = configPage
	// The panel's own bar, its active tab the picker's: the picker owns the
	// switching, the panel owns the wording and the counts (plan 350).
	p.chrome = chrome
	if configPage {
		// The /config pages carry no filter box whatever their row count
		// (plan 325 D6): the keyboard stays on the rows.
		p.noFilter = true
	}
	s.showPanel(p.panel(label))
	defer s.withCaretPlacer(func(line, col int) {
		if s.placeFieldCaret(p.panel(label), &p.filter, line, col) {
			p.inFilter = true
			s.showPanel(p.panel(label))
		}
	})()
	defer s.withPanelFieldProbe(func() slashPanel { return p.panel(label) }, func() []rune { return p.filter.runes() })()

	for {
		key, err := s.readKey()
		if err != nil {
			return nil, false, err
		}
		p.filter.selection = s.fieldSelection(key.kind, p.panel(label), p.filter.runes())
		// A picker with no filter box ignores the keys that would edit one —
		// except ←/→, which step through the tabs while the keyboard is on
		// the rows (plan 350).
		if p.noFilter && editsFilter(key.kind) && !tabStepKey(key.kind) {
			continue
		}
		switch key.kind {
		case rawKeyNone:
			continue
		case rawKeyMouse:
			s.dispatchMouse(key.mouse)
			continue
		case rawKeyUp:
			navigatePicker(&p.inFilter, &p.cursor, len(p.visible), -1, !p.noFilter)
		case rawKeyDown:
			navigatePicker(&p.inFilter, &p.cursor, len(p.visible), 1, !p.noFilter)
		case rawKeyTab:
			p.switchTab(1)
		case rawKeyShiftTab:
			p.switchTab(-1)
		case rawKeyEnter:
			if multi {
				return p, true, nil
			}
			if p.current() < 0 {
				return p, false, nil
			}
			return p, true, nil
		case rawKeyEscape, rawKeyCtrlC:
			return nil, false, s.dismissed(key.kind)
		case rawKeyBackspace:
			if !p.inFilter && p.filter.text == "" {
				continue
			}
			p.inFilter = true
			if p.filter.backspace() {
				p.rebuild()
			}
		case rawKeyDelete:
			if !p.inFilter && p.filter.text == "" {
				continue
			}
			p.inFilter = true
			if p.filter.deleteForward() {
				p.rebuild()
			}
		case rawKeyLeft:
			if !p.inFilter {
				// On the rows ← steps back a tab, as /status's own tabs do
				// (plan 350): a picker with no filter box — every /config
				// page — has no caret for the arrow to move, and one with a
				// filter keeps the arrow for the caret while the keyboard
				// is in it.
				p.switchTab(-1)
				break
			}
			p.filter.move(-1)
		case rawKeyRight:
			if !p.inFilter {
				p.switchTab(1)
				break
			}
			p.filter.move(1)
		case rawKeyHome:
			if !p.inFilter {
				continue
			}
			p.filter.moveTo(0)
		case rawKeyEnd:
			if !p.inFilter {
				continue
			}
			p.filter.moveTo(len(p.filter.runes()))
		case rawKeyPaste:
			p.inFilter = true
			p.filter.insert(strings.ReplaceAll(key.text, "\n", " "))
			p.rebuild()
		case rawKeyRune:
			p.inFilter = true
			p.filter.insert(string(key.r))
			p.rebuild()
		case rawKeySpace:
			// A space is text while the keyboard is in the filter; on the rows
			// a multi-select reads it as the toggle, a single select as text.
			if multi && !p.inFilter {
				p.toggle()
			} else if p.noFilter {
				continue
			} else {
				p.inFilter = true
				p.filter.insert(" ")
				p.rebuild()
			}
		}
		s.showPanel(p.panel(label))
	}
}

var _ TabbedRichSelector = (*rawSelector)(nil)

// configPageSelector is what the /config panel's pages need of a selector
// (plan 325): the same pickers every other slash panel opens, drawn as the
// panel's own pages — airier rows, ruled group labels and no filter box. A
// selector without the capability still serves the panel: its pages open as
// the plain pickers, which is how a scripted selector keeps recording the
// labels it always saw.
type configPageSelector interface {
	Selector
	// SelectRichPage is SelectRich as one /config list page draws it.
	SelectRichPage(label string, items []SelectItem, defaultIdx int) (int, bool, error)
	// SelectConfigPage is that page with the panel's own header: the tab bar
	// every page of the panel carries, the keys the page names in its footer
	// and the keys it answers with (plan 350).
	SelectConfigPage(label string, items []SelectItem, defaultIdx int, opts ActionOptions) (ActionResult, error)
	// SelectRichTabbedPage is SelectRichTabbed as the /config overview draws
	// it: the tab bar stays — it is navigation, the way /status keeps its own
	// — and chrome is the bar the panel draws on every one of its pages, with
	// the tab shown marked (plan 350).
	SelectRichTabbedPage(label string, items []SelectItem, opts TabbedSelectOptions, chrome *panelChrome) (int, bool, error)
}

var _ configPageSelector = (*rawSelector)(nil)

// configMultiPageSelector is what a /config page over a set needs of a
// selector (plan 377): one page with a check box before every row, space
// toggling the row under the cursor and Enter saving the whole set. It is a
// capability of its own rather than a widening of configPageSelector, so every
// selector that draws the panel's other pages — a scripted double included —
// keeps compiling, and a selector without it falls back to the check-box list
// every multi-select already had.
type configMultiPageSelector interface {
	Selector
	// SelectConfigMultiPage is one multi-select page with the panel's own
	// header, answered as the set it held when Enter saved it.
	SelectConfigMultiPage(label string, items []SelectItem, opts ActionOptions) (ActionResult, error)
}

var _ configMultiPageSelector = (*rawSelector)(nil)

// selectRichPage opens one /config list page when the selector can draw it
// and the plain rich picker otherwise, so callers name the shape they want
// without probing for the capability themselves (plan 325).
func selectRichPage(sel Selector, label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if pages, ok := sel.(configPageSelector); ok {
		return pages.SelectRichPage(label, items, defaultIdx)
	}
	return sel.SelectRich(label, items, defaultIdx)
}

// endpointPageSelector is the multi-endpoint sub-page's capability of a
// selector (owner 2026-12-23): rows laid out as label, protocol tag and faint
// request URL under category headings. Like configPageSelector it is probed
// rather than added to Selector, so every existing selector — a scripted test
// double or the plain line prompt — still serves the page via SelectRich.
type endpointPageSelector interface {
	Selector
	// SelectEndpointPage opens the endpoint list and answers with the chosen
	// index into items, or ok=false when Esc backs out to the provider page.
	SelectEndpointPage(label string, items []SelectItem, defaultIdx int) (int, bool, error)
}

var _ endpointPageSelector = (*rawSelector)(nil)

// selectEndpointPage opens the endpoint sub-page in its three-column shape when
// the selector can draw it and falls back to the plain rich picker otherwise.
func selectEndpointPage(sel Selector, label string, items []SelectItem, defaultIdx int) (int, bool, error) {
	if pages, ok := sel.(endpointPageSelector); ok {
		return pages.SelectEndpointPage(label, items, defaultIdx)
	}
	return sel.SelectRich(label, items, defaultIdx)
}

// selectRichTabbedPage is selectRichPage's tabbed form, for the overview.
func selectRichTabbedPage(sel Selector, label string, items []SelectItem, opts TabbedSelectOptions, chrome *panelChrome) (int, bool, error) {
	if pages, ok := sel.(configPageSelector); ok {
		return pages.SelectRichTabbedPage(label, items, opts, chrome)
	}
	return selectRichTabbed(sel, label, items, opts)
}
