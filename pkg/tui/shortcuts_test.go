package tui

import (
	"context"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestShortcutPanelFramesEveryTab pins the /shortcut panel's golden shape at
// both chrome widths: one head row with the tab chips (wide: full labels with
// row counts; narrow: short labels alone), a blank row, exactly the shown
// group's rows with the key padded to 26 cells in the lead, a blank and the
// lowercase /status hint.
func TestShortcutPanelFramesEveryTab(t *testing.T) {
	if len(shortcutGroups) != 6 {
		t.Fatalf("shortcutGroups = %d groups, want 6", len(shortcutGroups))
	}
	total := 0
	for _, g := range shortcutGroups {
		total += len(g.rows)
	}
	if total != 59 {
		t.Fatalf("shortcut rows = %d, want 59", total)
	}
	wideChips := []string{"General 15", "Input 7", "While running 5", "Panels and lists 13", "Approvals 8", "Mouse 11"}
	shortChips := []string{"General", "Input", "Running", "Panels", "Approvals", "Mouse"}
	plainLines := func(built slashPanel, width int) []string {
		raw := built.layout(width, 0, 0, false).lines
		out := make([]string, len(raw))
		for i, line := range raw {
			out[i] = stripANSI(line)
		}
		return out
	}
	for i, g := range shortcutGroups {
		built := buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: len(shortcutGroups)}, "", 120)
		lines := plainLines(built, 118)
		wantRows := 1 + 1 + len(g.rows) + 1 + 1
		if len(lines) != wantRows {
			t.Fatalf("tab %q at 118: %d rows, want %d:\n%s", g.title, len(lines), wantRows, strings.Join(lines, "\n"))
		}
		head := lines[0]
		for _, chip := range wideChips {
			if !strings.Contains(head, chip) {
				t.Fatalf("tab %q: chrome row %q is missing chip %q", g.title, head, chip)
			}
		}
		if lines[1] != "" {
			t.Fatalf("tab %q: row 1 = %q, want the blank between chrome and body", g.title, lines[1])
		}
		for r, row := range g.rows {
			lead := panelIndent + row[0] + strings.Repeat(" ", shortcutKeyColumn-displayLineWidth(row[0])+2)
			if w := displayLineWidth(lead); w != 26 {
				t.Fatalf("tab %q key %q: lead = %d cells, want 26", g.title, row[0], w)
			}
			if got := lines[2+r]; got != lead+row[1] {
				t.Fatalf("tab %q row %d = %q, want %q", g.title, r, got, lead+row[1])
			}
		}
		if got := lines[len(lines)-1]; got != "  esc to close tab to switch pgup/pgdn to scroll" {
			t.Fatalf("tab %q hint = %q, want the lowercase /status sentence", g.title, got)
		}
		for _, line := range lines {
			if strings.Contains(line, "·") {
				t.Fatalf("tab %q: a middle dot is in the panel copy: %q", g.title, line)
			}
		}

		// Narrow chrome (panel width < 100): the short labels without counts,
		// still one row.
		narrow := plainLines(buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: len(shortcutGroups)}, "", 66), 66)
		if len(narrow) != wantRows {
			t.Fatalf("tab %q at 66: %d rows, want %d (the narrow chrome must stay one row):\n%s", g.title, len(narrow), wantRows, strings.Join(narrow, "\n"))
		}
		narrowHead := narrow[0]
		for _, chip := range shortChips {
			if !strings.Contains(narrowHead, chip) {
				t.Fatalf("tab %q: narrow chrome row %q is missing chip %q", g.title, narrowHead, chip)
			}
		}
		for _, chip := range wideChips {
			if strings.Contains(narrowHead, chip) {
				t.Fatalf("tab %q: narrow chrome row %q still carries the wide chip %q", g.title, narrowHead, chip)
			}
		}
	}
}

// TestShortcutPanelGeometry pins the half-screen fit and the short-terminal
// scroll: at a 40-row terminal (panel rows 19) every tab fits with no scroll
// note, at a 24-row terminal (panel rows 11) General scrolls by 8 rows, and at
// width 60 the one Input row whose description outgrows the 34-cell column
// wraps with its continuation hanging under the description.
func TestShortcutPanelGeometry(t *testing.T) {
	for i, g := range shortcutGroups {
		built := buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: len(shortcutGroups)}, "", 120)
		lay := built.layout(118, 19, 0, false)
		if lay.maxTop != 0 {
			t.Fatalf("tab %q at 19 rows: maxTop = %d, want 0 (every tab fits half a 40-row terminal)", g.title, lay.maxTop)
		}
		for _, line := range lay.lines {
			if strings.Contains(stripANSI(line), " more") {
				t.Fatalf("tab %q at 19 rows carries a scroll note: %q", g.title, stripANSI(line))
			}
		}
	}

	general := buildUIPanel(&uiPanel{kind: "shortcut", tab: 0, tabCount: len(shortcutGroups)}, "", 120)
	top := general.layout(118, 11, 0, false)
	if top.maxTop != 8 {
		t.Fatalf("General at 11 rows: maxTop = %d, want 8", top.maxTop)
	}
	topPlain := make([]string, len(top.lines))
	for i, line := range top.lines {
		topPlain[i] = stripANSI(line)
	}
	if !strings.Contains(strings.Join(topPlain, "\n"), "↓ 8 more") {
		t.Fatalf("General at 11 rows shows no bottom scroll note:\n%s", strings.Join(topPlain, "\n"))
	}
	if strings.Contains(strings.Join(topPlain, "\n"), "↑ 8 more") {
		t.Fatalf("General at 11 rows scrolled to the top shows an above note:\n%s", strings.Join(topPlain, "\n"))
	}

	bottom := general.layout(118, 11, 8, false)
	if bottom.top != 8 {
		t.Fatalf("General at 11 rows, top 8: top = %d, want 8", bottom.top)
	}
	bottomPlain := make([]string, len(bottom.lines))
	for i, line := range bottom.lines {
		bottomPlain[i] = stripANSI(line)
	}
	if !strings.Contains(strings.Join(bottomPlain, "\n"), "↑ 8 more") {
		t.Fatalf("General at 11 rows, bottom: no above scroll note:\n%s", strings.Join(bottomPlain, "\n"))
	}
	if strings.Contains(strings.Join(bottomPlain, "\n"), "↓ 8 more") {
		t.Fatalf("General at 11 rows, bottom: still says rows are below:\n%s", strings.Join(bottomPlain, "\n"))
	}
	lastRow := bottomPlain[len(bottomPlain)-3]
	if !strings.Contains(lastRow, "Ctrl+P") || !strings.Contains(lastRow, "Take the paid-tier offer") {
		t.Fatalf("General at 11 rows, bottom: last body row = %q, want Ctrl+P / Take the paid-tier offer", lastRow)
	}

	// Narrow width: the Tab row's description is 35 cells in a 34-cell column,
	// the only row that wraps at width 60.
	hang := strings.Repeat(" ", 26) + "follow-up"
	wrapped := 0
	for i, g := range shortcutGroups {
		built := buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: len(shortcutGroups)}, "", 120)
		lay := built.layout(60, 0, 0, false)
		assertRowsFit(t, lay.lines, 60)
		wantRows := 1 + 1 + len(g.rows) + 1 + 1
		if i == 1 {
			wantRows++ // Input's Tab row folds onto a continuation row
		}
		if len(lay.lines) != wantRows {
			plain := make([]string, len(lay.lines))
			for j, line := range lay.lines {
				plain[j] = stripANSI(line)
			}
			t.Fatalf("tab %q at 60: %d rows, want %d:\n%s", g.title, len(lay.lines), wantRows, strings.Join(plain, "\n"))
		}
		for _, line := range lay.lines {
			if stripANSI(line) == hang {
				wrapped++
			}
		}
		if i == 1 {
			plain := stripANSI(strings.Join(lay.lines, "\n"))
			if !strings.Contains(plain, "Accept suggestion / queue") {
				t.Fatalf("Input at 60: the Tab description did not lay out:\n%s", plain)
			}
		}
	}
	if wrapped != 1 {
		t.Fatalf("continuation rows at width 60 = %d, want exactly 1 (the Input Tab row)", wrapped)
	}
}

// shortcutHotkeyNames names every inputHotkey constant the decoder declares
// (input_events.go) so the source scan below can tell a constant left out of
// the table from one the test simply forgot. Go cannot enumerate constants.
var shortcutHotkeyNames = map[string]inputHotkey{
	"hotkeyInterrupt":          hotkeyInterrupt,
	"hotkeyEscapeInterrupt":    hotkeyEscapeInterrupt,
	"hotkeyClearInput":         hotkeyClearInput,
	"hotkeyPasteImage":         hotkeyPasteImage,
	"hotkeyBackground":         hotkeyBackground,
	"hotkeyQueueFollowUp":      hotkeyQueueFollowUp,
	"hotkeyAcceptSuggestion":   hotkeyAcceptSuggestion,
	"hotkeyEditLastQueued":     hotkeyEditLastQueued,
	"hotkeyOverlayUp":          hotkeyOverlayUp,
	"hotkeyOverlayDown":        hotkeyOverlayDown,
	"hotkeyOverlayAccept":      hotkeyOverlayAccept,
	"hotkeyCycleMode":          hotkeyCycleMode,
	"hotkeyPanelLeft":          hotkeyPanelLeft,
	"hotkeyPanelRight":         hotkeyPanelRight,
	"hotkeyPanelTab":           hotkeyPanelTab,
	"hotkeyPanelPageUp":        hotkeyPanelPageUp,
	"hotkeyPanelPageDown":      hotkeyPanelPageDown,
	"hotkeyPanelAccept":        hotkeyPanelAccept,
	"hotkeyAgentControlPrefix": hotkeyAgentControlPrefix,
	"hotkeyAgentStopAll":       hotkeyAgentStopAll,
	"hotkeyRosterStop":         hotkeyRosterStop,
	"hotkeyJumpToBottom":       hotkeyJumpToBottom,
	"hotkeyAnchorPrev":         hotkeyAnchorPrev,
	"hotkeyAnchorNext":         hotkeyAnchorNext,
	"hotkeyOpenAnchors":        hotkeyOpenAnchors,
	"hotkeyRedraw":             hotkeyRedraw,
	"hotkeyCopySelection":      hotkeyCopySelection,
	"hotkeyPaidTierSwitch":     hotkeyPaidTierSwitch,
}

// TestShortcutPanelNamesEveryHotkey ties every decoded inputHotkey to the key
// cell that lists it. Ctrl+B is decoded but has no consumer, so it must stay
// absent. The decoder source is scanned so a new constant turns this red until
// the table, the prototype and both maps are updated together.
func TestShortcutPanelNamesEveryHotkey(t *testing.T) {
	want := map[inputHotkey]string{
		hotkeyInterrupt:          "Ctrl+C",
		hotkeyEscapeInterrupt:    "Esc",
		hotkeyClearInput:         "Ctrl+C",
		hotkeyPasteImage:         "Ctrl+V",
		hotkeyBackground:         "", // decoded but unbound; must stay absent
		hotkeyQueueFollowUp:      "Tab",
		hotkeyAcceptSuggestion:   "Tab",
		hotkeyEditLastQueued:     "Shift+←",
		hotkeyOverlayUp:          "↑ / ↓",
		hotkeyOverlayDown:        "↑ / ↓",
		hotkeyOverlayAccept:      "Tab",
		hotkeyCycleMode:          "Shift+Tab",
		hotkeyPanelLeft:          "Tab / ← / →",
		hotkeyPanelRight:         "Tab / ← / →",
		hotkeyPanelTab:           "Tab / ← / →",
		hotkeyPanelPageUp:        "PgUp / PgDn",
		hotkeyPanelPageDown:      "PgUp / PgDn",
		hotkeyPanelAccept:        "Enter",
		hotkeyAgentControlPrefix: "Ctrl+X Ctrl+K",
		hotkeyAgentStopAll:       "Ctrl+X Ctrl+K",
		hotkeyRosterStop:         "Enter / x",
		hotkeyJumpToBottom:       "Ctrl+End",
		hotkeyAnchorPrev:         "Ctrl+U / Ctrl+D",
		hotkeyAnchorNext:         "Ctrl+U / Ctrl+D",
		hotkeyOpenAnchors:        "Ctrl+O",
		hotkeyRedraw:             "Ctrl+L",
		hotkeyCopySelection:      "Ctrl+C with selection",
		hotkeyPaidTierSwitch:     "Ctrl+P",
	}

	keys := map[string]bool{}
	for _, g := range shortcutGroups {
		for _, row := range g.rows {
			keys[row[0]] = true
		}
	}
	for hk, key := range want {
		if key == "" {
			for i := range shortcutGroups {
				built := buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: len(shortcutGroups)}, "", 120)
				for _, line := range built.layout(118, 0, 0, false).lines {
					if strings.Contains(stripANSI(line), "Ctrl+B") {
						t.Fatalf("%s is unbound but appears in the panel: %q", hk, stripANSI(line))
					}
				}
			}
			continue
		}
		if !keys[key] {
			t.Fatalf("hotkey %s maps to key cell %q, which no tab lists", hk, key)
		}
	}

	// The coverage map names the same constants the key map does.
	for name, hk := range shortcutHotkeyNames {
		if _, ok := want[hk]; !ok {
			t.Fatalf("coverage entry %s names %q, which the key map does not cover", name, hk)
		}
	}
	for hk := range want {
		found := false
		for _, named := range shortcutHotkeyNames {
			if named == hk {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("hotkey %q is missing from shortcutHotkeyNames", hk)
		}
	}

	src, err := os.ReadFile("input_events.go") // go test runs in pkg/tui
	if err != nil {
		t.Fatal(err)
	}
	decl := regexp.MustCompile(`(?m)^\s*(hotkey[A-Za-z]+)\s+inputHotkey\s*=`)
	declared := map[string]bool{}
	for _, m := range decl.FindAllStringSubmatch(string(src), -1) {
		declared[m[1]] = true
	}
	for name := range declared {
		if _, ok := shortcutHotkeyNames[name]; !ok {
			t.Fatalf("inputHotkey %s is declared but not covered by the /shortcut table", name)
		}
	}
	for name := range shortcutHotkeyNames {
		if !declared[name] {
			t.Fatalf("stale coverage entry %s", name)
		}
	}
}

// TestShortcutBodyFallbackCarriesEveryRow pins the plain-text list a terminal
// without a viewport gets: the same 70 lines the prototype's bodyLines()
// produces, all six titles and all 59 descriptions, and no middle dot.
func TestShortcutBodyFallbackCarriesEveryRow(t *testing.T) {
	body := shortcutBody()
	if strings.Contains(body, "·") {
		t.Fatalf("shortcutBody carries a middle dot:\n%s", body)
	}
	lines := strings.Split(body, "\n")
	if len(lines) != 70 {
		t.Fatalf("shortcutBody = %d lines, want 70", len(lines))
	}
	var wantLines []string
	for i, g := range shortcutGroups {
		if i > 0 {
			wantLines = append(wantLines, "")
		}
		wantLines = append(wantLines, g.title)
		for _, row := range g.rows {
			wantLines = append(wantLines, row[0]+strings.Repeat(" ", shortcutKeyColumn-displayLineWidth(row[0])+2)+row[1])
		}
	}
	if len(wantLines) != len(lines) {
		t.Fatalf("want %d lines, got %d", len(wantLines), len(lines))
	}
	for i := range wantLines {
		if lines[i] != wantLines[i] {
			t.Fatalf("shortcutBody line %d = %q, want %q", i, lines[i], wantLines[i])
		}
	}
	for _, g := range shortcutGroups {
		if !strings.Contains(body, g.title) {
			t.Fatalf("shortcutBody is missing the title %q", g.title)
		}
		for _, row := range g.rows {
			if !strings.Contains(body, row[1]) {
				t.Fatalf("shortcutBody is missing the description %q", row[1])
			}
		}
	}
	// Spot lines of the prototype's bodyLines(): the key padded to 22 plus two
	// spaces, by display width even for the multi-byte arrows.
	if lines[0] != "General" || lines[1] != "Enter"+strings.Repeat(" ", 19)+"Send the message" {
		t.Fatalf("shortcutBody spot lines = %q / %q", lines[0], lines[1])
	}
	if last := lines[len(lines)-1]; last != "Click ⇄ N"+strings.Repeat(" ", 15)+"Open the listed agents" {
		t.Fatalf("shortcutBody last line = %q", last)
	}
}

// TestShortcutSlashDispatchAndTabKeys covers the terminal's /shortcut line end
// to end: the plain-text fallback without a panel, the panel opening with a
// viewport, the inline-argument refusal, and the panel keys — ←/→/Tab step the
// six tabs both ways, status keeps its two-tab parity, Esc closes and Enter is
// a no-op.
func TestShortcutSlashDispatchAndTabKeys(t *testing.T) {
	home := t.TempDir()
	session := &fakeSession{}
	renderer := NewRenderer(io.Discard, io.Discard)
	state := &streamState{sessionID: "s1", session: session, home: home, workspaceRoot: home}
	t.Cleanup(func() { closeUIPanel(nil, state) })

	// No panel (no viewport): the list arrives as one system frame.
	cmds := newCommandController(session, renderer, nil, nil, home)
	handled, continueRun, _, exitRequested := dispatchStreamSlashCommand(context.Background(), cmds, renderer, NewTracker(), state, "/shortcut", ComposerSubmission{})
	if !handled || continueRun || exitRequested {
		t.Fatalf("/shortcut fallback: handled = %v continueRun = %v exit = %v", handled, continueRun, exitRequested)
	}
	frames := rendererFrameContents(renderer)
	if len(frames) != 1 {
		t.Fatalf("/shortcut fallback frames = %d, want one: %q", len(frames), frames)
	}
	if !strings.Contains(frames[0], "General") || !strings.Contains(frames[0], "Send the message") {
		t.Fatalf("/shortcut fallback frame is missing the list: %q", frames[0])
	}

	// With a panel hook: the panel opens and nothing is rendered.
	var got string
	panelRenderer := NewRenderer(io.Discard, io.Discard)
	panelCmds := newCommandController(session, panelRenderer, nil, nil, home)
	panelCmds.openPanel = func(kind string) bool {
		got = kind
		return true
	}
	handled, _, _, _ = dispatchStreamSlashCommand(context.Background(), panelCmds, panelRenderer, NewTracker(), state, "/shortcut", ComposerSubmission{})
	if !handled || got != "shortcut" {
		t.Fatalf("/shortcut panel: handled = %v openPanel kind = %q", handled, got)
	}
	if frames := rendererFrameContents(panelRenderer); len(frames) != 0 {
		t.Fatalf("/shortcut panel rendered frames: %q", frames)
	}

	// Inline arguments are refused by the shared sentence before the panel.
	refusalRenderer := NewRenderer(io.Discard, io.Discard)
	refusalCmds := newCommandController(session, refusalRenderer, nil, nil, home)
	refusalCmds.openPanel = func(kind string) bool {
		t.Fatalf("openPanel(%q) was called for a refused line", kind)
		return true
	}
	handled, _, _, _ = dispatchStreamSlashCommand(context.Background(), refusalCmds, refusalRenderer, NewTracker(), state, "/shortcut an-arg", ComposerSubmission{})
	refusals := rendererFrameContents(refusalRenderer)
	if !handled || len(refusals) != 1 || !strings.Contains(refusals[0], "does not accept inline arguments") {
		t.Fatalf("/shortcut an-arg: handled = %v frames = %q", handled, refusals)
	}

	// Panel keys: → / Tab step forward and ← steps back, both wrapping across
	// the six tabs and resetting the scroll to the top.
	state.panel = &uiPanel{kind: "shortcut", tabCount: len(shortcutGroups)}
	key := func(hk inputHotkey) bool {
		t.Helper()
		return handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey, hotkey: hk})
	}
	if !key(hotkeyPanelRight) || state.panel.tab != 1 || !state.panel.top {
		t.Fatalf("→ from General: tab = %d top = %v", state.panel.tab, state.panel.top)
	}
	for i := 0; i < 5; i++ {
		state.panel.top = false
		if !key(hotkeyPanelRight) {
			t.Fatal("→ closed the shortcut panel")
		}
	}
	if state.panel.tab != 0 || !state.panel.top {
		t.Fatalf("five more → should wrap back to General (0): tab = %d top = %v", state.panel.tab, state.panel.top)
	}
	if !key(hotkeyPanelLeft) || state.panel.tab != len(shortcutGroups)-1 || !state.panel.top {
		t.Fatalf("← from General should wrap back to Mouse (%d): tab = %d", len(shortcutGroups)-1, state.panel.tab)
	}
	if !key(hotkeyPanelTab) || state.panel.tab != 0 {
		t.Fatalf("Tab from Mouse should advance to General (0): tab = %d", state.panel.tab)
	}
	if !key(hotkeyPanelTab) || state.panel.tab != 1 {
		t.Fatalf("Tab should advance to Input (1): tab = %d", state.panel.tab)
	}

	// Status keeps its two-tab cycle in both directions.
	state.panel = &uiPanel{kind: "status"}
	if !key(hotkeyPanelRight) || state.panel.tab != 1 {
		t.Fatalf("status →: tab = %d", state.panel.tab)
	}
	if !key(hotkeyPanelRight) || state.panel.tab != 0 {
		t.Fatalf("status → twice: tab = %d", state.panel.tab)
	}
	if !key(hotkeyPanelLeft) || state.panel.tab != 1 {
		t.Fatalf("status ← from Status should wrap to Usage (1): tab = %d", state.panel.tab)
	}
	if !key(hotkeyPanelLeft) || state.panel.tab != 0 {
		t.Fatalf("status ← from Usage: tab = %d", state.panel.tab)
	}

	// Esc returns false so the caller closes the panel; Enter is the same
	// no-op it is on /status.
	state.panel = &uiPanel{kind: "shortcut", tab: 2, tabCount: len(shortcutGroups)}
	if key(hotkeyEscapeInterrupt) {
		t.Fatal("Esc on the shortcut panel must return false so the caller closes it")
	}
	if state.panel.tab != 2 {
		t.Fatalf("Esc changed the tab to %d", state.panel.tab)
	}
	if !key(hotkeyPanelAccept) {
		t.Fatal("Enter on the shortcut panel must keep it open")
	}
	if state.panel.tab != 2 {
		t.Fatalf("Enter changed the tab to %d", state.panel.tab)
	}
}
