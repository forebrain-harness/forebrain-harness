package tui

import "strings"

// The /shortcut panel: every shortcut the terminal answers, six tabs.
// The table is the copy contract of plans/559-tui-shortcut-prototype.html;
// keep the two in sync (the prototype regression pins the same strings).
// Only keys with a live consumer belong here: Ctrl+B is decoded but unbound,
// so it is deliberately absent (TestShortcutPanelNamesEveryHotkey pins that).

const shortcutKeyColumn = 22

type shortcutGroup struct {
	title string      // tab label, wide chrome
	short string      // narrow chrome label
	rows  [][2]string // key, description
}

var shortcutGroups = []shortcutGroup{
	{title: "General", short: "General", rows: [][2]string{
		{"Enter", "Send the message"},
		{"Alt+Enter", "New line (also Ctrl+J)"},
		{"Shift+Tab", "Cycle plan mode and access"},
		{"Esc", "Interrupt or close"},
		{"Ctrl+C", "Clear input or interrupt"},
		{"Ctrl+C with selection", "Copy the selection"},
		{"Ctrl+C twice", "Quit the app"},
		{"Ctrl+L", "Redraw the screen"},
		{"Ctrl+O", "Session anchors list"},
		{"Ctrl+U / Ctrl+D", "Previous / next anchor"},
		{"Alt+↑ / Alt+↓", "Previous / next anchor"},
		{"Ctrl+End", "Jump to latest"},
		{"Shift+←", "Edit last queued message"},
		{"Ctrl+X Ctrl+K", "Stop every agent"},
		{"Ctrl+P", "Take the paid-tier offer"},
	}},
	{title: "Input", short: "Input", rows: [][2]string{
		{"↑ / ↓", "Browse history / move across lines"},
		{"← / →", "Move the cursor"},
		{"Backspace / Delete", "Delete back / forward"},
		{"Tab", "Accept suggestion / queue follow-up"},
		{"/", "Commands and skills"},
		{"@", "Mention a file"},
		{"Ctrl+V", "Paste clipboard image"},
	}},
	{title: "While running", short: "Running", rows: [][2]string{
		{"Esc", "Take back or interrupt"},
		{"Tab", "Queue a follow-up"},
		{"↓", "Focus the agent list"},
		{"↑ / ↓", "Select an agent"},
		{"Enter / x", "View / stop the agent"},
	}},
	{title: "Panels and lists", short: "Panels", rows: [][2]string{
		{"↑ / ↓", "Navigate"},
		{"Tab / ← / →", "Switch tabs / next question"},
		{"Shift+Tab", "Previous question in forms"},
		{"Enter", "Confirm or open"},
		{"Esc", "Close or go back"},
		{"Space", "Toggle a checkbox"},
		{"PgUp / PgDn", "Scroll a page"},
		{"Home / End", "Top / bottom (in dialogs)"},
		{"Type to filter", "Filter the list"},
		{"Ctrl+Enter", "Save the text box"},
		{"Ctrl+A / Ctrl+D", "Add / remove, or stop a chat"},
		{"Ctrl+U", "Restore the default (/config)"},
		{"q", "Close a report"},
	}},
	{title: "Approvals", short: "Approvals", rows: [][2]string{
		{"↑/↓ or j/k", "Move selection"},
		{"1-9", "Jump to an option"},
		{"y / n", "Yes / No"},
		{"m", "Pick the review model"},
		{"r / R", "Grant for this session"},
		{"Ctrl+E", "Explain pane"},
		{"?", "Full keymap"},
		{"Esc", "Decline or cancel"},
	}},
	{title: "Mouse", short: "Mouse", rows: [][2]string{
		{"Wheel", "Scroll"},
		{"Drag", "Select text"},
		{"Double / triple click", "Select word / line"},
		{"Click the input box", "Move the cursor"},
		{"Click an image", "Open its preview"},
		{"Click a fold row", "Expand or collapse"},
		{"Click a subagent card", "Open its view"},
		{"Click a file row", "Open the file"},
		{"Click ☑N/M", "Toggle the checklist"},
		{"Click an anchor row", "Jump there"},
		{"Click ⇄ N", "Open the listed agents"},
	}},
}

// shortcutBody is the plain-text list for surfaces without a viewport
// (non-TTY, tests): group titles and the same padded rows.
func shortcutBody() string {
	var lines []string
	for i, g := range shortcutGroups {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, g.title)
		for _, row := range g.rows {
			lines = append(lines, row[0]+strings.Repeat(" ", shortcutKeyColumn-displayLineWidth(row[0])+2)+row[1])
		}
	}
	return strings.Join(lines, "\n")
}
