# Plan 559: Add /shortcut, a multi-tab keyboard-shortcut panel in the TUI

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**:
> `git diff --stat 4ddfeadd -- pkg/turn/slash.go pkg/turn/executor.go pkg/turn/slash_test.go pkg/tui/run.go pkg/tui/commands.go pkg/tui/render.go`
> and `git status --porcelain -- <the same paths>`. Expected: clean (the
> Ctrl+U/Ctrl+D anchor WIP this plan's copy depends on was committed as
> `4ddfeadd` by owner instruction before planning). Any difference means
> comparing the "Current state" excerpts against the live code before
> proceeding; a content mismatch is a STOP condition. Moved line numbers
> alone are not.
>
> **Sibling plan**: plans/560 (middle-dot copy fix) also edits
> `pkg/tui/render.go` and `pkg/tui/commands.go`, in disjoint regions:
> render.go's process panel label ~9564 and log subtitle ~9667 (far from
> `buildUIPanel` ~8630 and the new `buildShortcutPanel` beside
> `buildStatusPanel` ~9000), and commands.go's /processes text fallback
> ~2955 (far from the new `handleShortcut` ~2873). Execute 559 first, then
> 560 on top; if dispatched in parallel, each plan's drift check must
> tolerate the sibling's hunks in those two files and STOP on anything
> else.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none (execute before plans/560; both touch render.go in
  disjoint regions)
- **Category**: Feature（TUI 面板）
- **Planned at**: commit `4ddfeadd` (dev), 2026-12-21
- **Design**: `plans/559-tui-shortcut-prototype.html` — multi-tab revision
  after owner ruling 「改成多标签」; owner confirmation of this revision
  precedes any execute dispatch. Regression
  `plans/559-tui-shortcut-prototype.test.cjs` (8 checks).

## Why this matters

The TUI answers ~28 hotkeys plus footer-action, approval and mouse
gestures, but the only places a user can learn them are scattered footer
hints and the approval overlay's `?` keymap; there is no help-style command
at all. Owner request (2026-12-21): a `/shortcut` slash command opening a
panel that lists every shortcut the terminal actually answers, each with a
short description; HTML prototype first, implementation only after
confirmation. The owner then ruled the panel must be **multi-tab**. The
design reuses the `/status` uiPanel mechanism and the `/config` panelChrome
tab bar — six tabs, one per group, each tab fitting the half-screen panel
at a 40-row terminal — and adds no new rendering machinery.

## Current state

All excerpts were read from the working tree at planning time (dev
`4ddfeadd`). Line numbers are anchors, not contracts; match by content.

### The slash registry — `pkg/turn/slash.go`

`var commands = []Command{...}` (lines 83–119) is the single built-in
table; the TUI slash overlay, the bare-`/` catalog and the subagent-view
filter all read it. The last row today:

```go
// pkg/turn/slash.go:118
{Name: "migrate", Description: "migrate sessions, memories, skills, and MCP servers from another agent", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

Fields that matter: `AllowedSurfaces` (TUI-only commands pass through as
plain model text on every other surface — owner 2026-12-09,
`passesUnsupportedCommandsThrough`, slash.go:135), `SupportsInlineArgs`
(false ⇒ the shared `InlineArgsRefusal` sentence answers any argument),
`SubagentView` (every row must declare one; `SubagentViewGlobal` = runs the
same in a subagent's view, like `/sandbox`).

### The engine switch — `pkg/turn/executor.go`

`executeSlash` (line 41) checks surface/during-run/side/args gates, then
dispatches by name (switch at line 89). The precedent for a command the
terminal drives natively is `/rewind`:

```go
// pkg/turn/executor.go:94-100
case "rewind":
	// Handled natively by the terminal, whose picker flow runs before the
	// executor is consulted; reaching here means a surface without it.
	if ctx.Surface == SurfaceTUI {
		return Result{Handled: true}
	}
	return Result{Handled: true, Reply: "/rewind is only available in the terminal UI."}
```

### The terminal dispatcher — `pkg/tui/run.go`

`dispatchStreamSlashCommand` (line 1453) is the one place both the idle and
the active-run slash lines go through. The shared inline-args refusal runs
before the switch (~1489, `turn.InlineArgsRefusal`). The `/sandbox` case is
the shape to copy:

```go
// pkg/tui/run.go:1540-1542
case "sandbox":
	_ = cmds.handleSandbox(state.sessionID)
	return true, false, ComposerSubmission{}, false
```

`batchViewerSlashGate` (~1474) refuses every command outside
`batchViewerCommands` before the switch; this plan does not touch that
whitelist.

### The uiPanel mechanism (the multi-tab route — all existing)

- `uiPanel` struct (run.go:6898): `kind string // "status" | "mcp" | "lsp" |
  "peers" | "processes" | "anchors"` (plus "btw"), `tab int`, `top bool`,
  `cursor int`, per-kind payloads. **Add kind "shortcut" and a `tabCount
  int` field** (0 = the status default of 2).
- `openStatusPanel` (run.go:7008): guards `interactiveInputPauseDepth.Load()
  > 0` (a modal owns the input), `setUIPanelActive(true)`, sets
  `state.panel = &uiPanel{kind: "status", ..., top: true}`. The shortcut
  panel needs no session payload — its content is static.
- `cmds.openPanel` hook (commands.go:31-33, wired at run.go:216-236):
  `func(kind string) bool`, switch over kinds, requires
  `renderer.viewportMode`, and `drawUIPanel(renderer, &state)` immediately
  after opening (a panel opened during a run has no idle iteration coming).
  **Add `case "shortcut": opened = openShortcutPanel(&state)`.**
- `handleStatus` (commands.go:2861): `if c.openPanel != nil &&
  c.openPanel("status") { return true }`, else the engine report frame.
  `handleShortcut` copies this shape with the plain-text fallback.
- `drawUIPanel` (render.go:8609) → `buildUIPanel(panel, spinner, width)`
  (render.go:8622), a PURE switch over `panel.kind` calling
  `buildStatusPanel` / `buildMCPPanel` / ... **Add `case "shortcut":
  buildShortcutPanel(b, panel)`.**
- `buildStatusPanel` (render.go, right after `buildUIPanel`'s helpers): the
  tab bar is a HEAD line, active tab `panelTabStyle` (110 bold underline);
  content below; hint `"Esc to close Tab to switch PgUp/PgDn to scroll"`.
  The shortcut panel uses the richer `panelChrome` bar instead (below).
- `panelChrome` (render.go:~8880): `{Labels []string; Short []string;
  Counts []int; Active int}`; `b.chrome(c)` appends one head line carrying
  `chips` (full labels + counts) and `chipsNarrow` (short labels, no
  counts). `chipRows` (panel_columns.go) takes the narrow set when
  `width < panelNarrowWidth` (=100), lays chips with `panelChipGap` (=3),
  wrapping as needed. Active chip rendered `panelTabStyle`.
- `switchTab` (run.go:7361): **forward-only and hardcoded `% 2` today** —
  `(panel.tab + 1) % 2`; BOTH the ← branch (~7242) and the →/Tab branch
  (~7258) call it, which is harmless for status (2 tabs are symmetric) but
  wrong for 6. **Generalize to `switchTab(step int)`** (precedent:
  `tabbedPickerState.switchTab(step)`, tabbed_picker.go:201): ← passes −1,
  →/Tab pass +1. Status shares the branches, so its ← also passes −1 —
  equivalent to +1 mod 2, byte-identical behavior at 2 tabs. Sets
  `panel.top = true`.
- `handleUIPanelKey` (run.go:7208): the ← branch (~7236) and the →/Tab
  branch (~7248) each do `if panel.kind == "status" { panel.switchTab() }`
  — **extend both to `panel.kind == "status" || panel.kind == "shortcut"`
  with the right step**. ↑/↓/PgUp/PgDn: `panelSelectableRows(panel)` is nil
  for shortcut (it falls through to `panel.inv == nil` → nil, run.go:7667),
  so the keys scroll via `renderer.ViewportScrollOverlay(step)` — existing
  behavior, no change. **Home/End are NOT uiPanel keys**: the raw reader
  decodes them only for the modal `readKey` path (overlays.go rawKeyHome/
  rawKeyEnd); `handleUIPanelKey` has no case for them and drops them. The
  panel answers ←/→/Tab, ↑/↓, PgUp/PgDn, Esc only.
  Enter: `panelAccept` (run.go:7389) returns without acting for any kind
  other than lsp/processes/mcp — shortcut inherits the no-op, like status.
  Esc: `panel.back()` (run.go:~7300) returns false for kinds other than
  btw/processes/lsp/mcp → the caller closes the panel — like status.
- Geometry: `slashPanelHeight(termH) = termH / 2` (render.go:8185);
  `panelRows() = slashPanelHeight − 1`; panel width = term width −
  `viewportRightPadding` (=2). At the driver's 120×40 tmux: 19 panel rows,
  width 118; head = chrome 1 line + blank 1; hint 1 line; room = 15. The
  largest tab (General, 15 rows) fits exactly; every tab fits, no scroll
  note. At 24 rows: panelRows 11, room 7, General scrolls (maxTop 8).

### Panel rendering facts (load-bearing — verified against source)

- `panelBuilder.hint` **lowercases everything** (owner 2026-11-22):
  `func (b *panelBuilder) hint(text string) { b.hintText = strings.ToLower(text) }`
  (render.go, right after `wrapPanelWords`). The status hint therefore
  renders `esc to close tab to switch pgup/pgdn to scroll`.
- `wrapPanelWords` (render.go) **collapses runs of spaces inside `text`**
  (`strings.Split(text, " ")`, empty words skipped). Alignment padding must
  live in `panelLine.lead`, painted as-is; wrapped continuation rows hang
  under `lead.w` (`rowsStacks`, render.go:8249). Putting the key column in
  `text` would collapse to single spaces — do not do it.
- `displayLineWidth` (render.go:5505) is the package's width helper;
  `EastAsianWidth=false` (render.go:61) so ↑ ↓ ← ⇄ are width 1 but multi-byte
  — pad by display width, never `len()`.
- `panelScrollNote` (render.go:8595) joins `↑ N more` / `↓ N more` with a
  **space**, painted faint. No middle dot anywhere in copy (owner
  2026-11-16: every `·` connector on every surface, prototypes included, is
  replaced by a space).
- `panelIndent = "  "` (render.go:8177).

### Footer actions, approval aliases and mouse gestures (the copy's facts)

- Footer action keys: `rawKeyCtrlA` / `rawKeyCtrlD` / `rawKeyCtrlU` are
  reserved for footer actions (overlays.go:5114-5120, plan 326 D1):
  `inputActionKey` (overlays.go:6588) maps Add→Ctrl+A, Remove→Ctrl+D,
  Default→Ctrl+U, firing even while a filter is active; `fireAction`
  (overlays.go:7113) also accepts bare `a`/`d` on pickers without a filter.
  Wired in /model (run.go:6240-6252), /peers (commands.go:3082-3094, "Stop
  the selected background conversation") and /config
  (config_panel.go:1696-1705; `configDefaultActionKey = "Ctrl+U"`,
  config_panel.go:56). Outside any panel, Ctrl+U/Ctrl+D step session anchors
  (committed `4ddfeadd`, input_events.go `case 0x15, 0x04:`) — both rows are
  true in their own context.
- `r`/`R` on a permission approval commits option index 1
  (overlays.go:1187-1191, guarded by `RequestedPermissions != nil`); not in
  the `?` keymap pane — /shortcut is the first place it is documented.
- Mouse clicks in the transcript (`transcriptClickLocked`, reducer.go):
  a deliverables file row opens through the same `openImagePreview` path as
  an image row; a subagent row opens its view (`openAgentViewAtRowLocked`);
  a disclosure/fold row toggles (`vm.toggleAtScreenRow`). The input-box
  caret, the footer ⇄ N segment (opens the uiPanel kind "peers", whose
  title is "Listed agents" — NOT the /peers command picker, commands.go
  handlePeers) and the anchor rail rows are the other listed clicks. The
  checklist drawer's entry is **exactly the ☑N/M token's own
  cells**, in two places: the live Working status line
  (buildReadOnlyComposerBlock / buildNormalComposerBlock, reducer.go
  ~4540/~4737: "its own cells are the hit zone, nothing else on the row
  is") and a run-closing Worked-for line that carries a ☑
  (reducer.go ~5793: `workedForTokenSpan`, "the hot zone is exactly the
  token on screen"). Clicking the Working/Worked line TEXT does nothing —
  the copy names the token, not the line.
- `Ctrl+B` is decoded (input_events.go:1917) but has NO consumer
  (run.go:6126 returns without acting on a global turn; run.go:6603 is a
  no-op at idle) — deliberately absent from the table.

### Test fixtures to reuse (all in package `tui`)

- `buildUIPanel(panel, spinner, width)` is pure — golden tests lay it out
  directly: `built.layout(width, rows, top, false).lines` + `stripANSI`
  (the `TestInfoPanelFramesTheReport` pattern, step_cards_test.go:3527).
- `panelTestLines(panel, width, spinner)` and `assertRowsFit(t, lines,
  width)` (run_test.go:5689/5703) — the process-panel layout test's helpers.
- `newCommandController(session, renderer, selector, readLine, home)`
  (commands.go:61); `cmds.openPanel` is an unexported field the same-package
  test can stub. `dispatchStreamSlashCommand(ctx, cmds, renderer,
  NewTracker(), state, line, ComposerSubmission{})` test shape:
  run_test.go:8731, btw_panel_test.go:527. `rendererFrameContents(renderer)`
  (run_test.go:8665) reads frame contents; `&fakeSession{}` and
  `NewRenderer(io.Discard, io.Discard)` are the standard fixture.
- `handleUIPanelKey(renderer, state, ev)` (run.go:7208) is callable from
  tests with `state.panel` set; `inputEvent{kind: inputEventHotkey, hotkey:
  hotkeyPanelRight}` etc. drive it.
- Exhaustive-registry guard: `TestEveryBuiltinCommandHasASubagentViewScope`
  (pkg/turn/slash_test.go:478) iterates `commands` against a `want` map and
  fails both ways. Adding a registry row WITHOUT a map entry turns it red.
- Architecture pairing: `pkg/architecture/cache_test.go`
  `TestTestFilesCorrespondToProductionFiles` requires every `X_test.go` to
  have an `X.go`; the new test file pairs with the new `shortcuts.go`.

## The panel content (verbatim — the prototype is the source of truth)

Six tabs, 59 rows. Tab labels are the group names (Input and Panels and
lists say what a user sees, not "composer"/"pickers"); wide chips carry
the row count (`General 15`); narrow chips (panel width < 100) use the
short labels
`General / Input / Running / Panels / Approvals / Mouse` without counts.
Key column width 22 (longest key `Double / triple click` = 21, tied with
`Ctrl+C with selection`), then 2 spaces, then the description; the padded
key lives in `lead` after `panelIndent`. Descriptions are plain English a user can act on (no internal terms:
token, roster, picker, disclosure, modal, caret, deliverable, footer
action), one short clause, no `·`, no em dash. Every row states what the
key really does — source-verified, including its conditions (see the
fact sections above).

| Tab | Key | Description |
|---|---|---|
| General | Enter | Send the message |
| General | Alt+Enter | New line (also Ctrl+J) |
| General | Shift+Tab | Cycle plan mode and access |
| General | Esc | Interrupt or close |
| General | Ctrl+C | Clear input or interrupt |
| General | Ctrl+C with selection | Copy the selection |
| General | Ctrl+C twice | Quit the app |
| General | Ctrl+L | Redraw the screen |
| General | Ctrl+O | Session anchors list |
| General | Ctrl+U / Ctrl+D | Previous / next anchor |
| General | Alt+↑ / Alt+↓ | Previous / next anchor |
| General | Ctrl+End | Jump to latest |
| General | Shift+← | Edit last queued message |
| General | Ctrl+X Ctrl+K | Stop every agent |
| General | Ctrl+P | Take the paid-tier offer |
| Input | ↑ / ↓ | Browse history / move across lines |
| Input | ← / → | Move the cursor |
| Input | Backspace / Delete | Delete back / forward |
| Input | Tab | Accept suggestion / queue follow-up |
| Input | / | Commands and skills |
| Input | @ | Mention a file |
| Input | Ctrl+V | Paste clipboard image |
| While running | Esc | Take back or interrupt |
| While running | Tab | Queue a follow-up |
| While running | ↓ | Focus the agent list |
| While running | ↑ / ↓ | Select an agent |
| While running | Enter / x | View / stop the agent |
| Panels and lists | ↑ / ↓ | Navigate |
| Panels and lists | Tab / ← / → | Switch tabs / next question |
| Panels and lists | Shift+Tab | Previous question in forms |
| Panels and lists | Enter | Confirm or open |
| Panels and lists | Esc | Close or go back |
| Panels and lists | Space | Toggle a checkbox |
| Panels and lists | PgUp / PgDn | Scroll a page |
| Panels and lists | Home / End | Top / bottom (in dialogs) |
| Panels and lists | Type to filter | Filter the list |
| Panels and lists | Ctrl+Enter | Save the text box |
| Panels and lists | Ctrl+A / Ctrl+D | Add / remove, or stop a chat |
| Panels and lists | Ctrl+U | Restore the default (/config) |
| Panels and lists | q | Close a report |
| Approvals | ↑/↓ or j/k | Move selection |
| Approvals | 1-9 | Jump to an option |
| Approvals | y / n | Yes / No |
| Approvals | m | Pick the review model |
| Approvals | r / R | Grant for this session |
| Approvals | Ctrl+E | Explain pane |
| Approvals | ? | Full keymap |
| Approvals | Esc | Decline or cancel |
| Mouse | Wheel | Scroll |
| Mouse | Drag | Select text |
| Mouse | Double / triple click | Select word / line |
| Mouse | Click the input box | Move the cursor |
| Mouse | Click an image | Open its preview |
| Mouse | Click a fold row | Expand or collapse |
| Mouse | Click a subagent card | Open its view |
| Mouse | Click a file row | Open the file |
| Mouse | Click ☑N/M | Toggle the checklist |
| Mouse | Click an anchor row | Jump there |
| Mouse | Click ⇄ N | Open the listed agents |

Tab order and row order are exactly as above. The prototype's
`SHORTCUT_GROUPS` (plans/559-tui-shortcut-prototype.html) carries the same
strings plus the `short` labels; Step 9 cross-checks them.

## Commands you will need

Run from the worktree root. CGO is mandatory; `pkg/pdf`'s cgo step needs
the fetched PDFium on `PKG_CONFIG_PATH`. Tests run against a scratch home
(house rule). Never run `scripts/test-db.sh` (owner standing rule); no
store dialect is touched.

```bash
export CGO_ENABLED=1
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export GOCACHE="$PWD/.gocache"   # private cache: parallel worktrees evict each other
```

| Purpose | Command | Expected on success |
|---|---|---|
| Build | `go build -tags fts5 ./...` | exit 0 |
| Focused new tests | `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -run 'TestShortcut' -count=1 -v` | 5 top-level tests `--- PASS`, exit 0 |
| Package suites | `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui ./pkg/turn ./pkg/architecture -count=1 -timeout 30m` | 3 `ok`, exit 0 (pkg/tui alone ~200s; the 30m timeout is required, the default 10m flakes under load) |
| Vet | `go vet -tags fts5 ./pkg/tui ./pkg/turn` | exit 0 |
| Format | `gofmt -l pkg/tui pkg/turn` | prints nothing |
| Prototype regression | `node plans/559-tui-shortcut-prototype.test.cjs` | `passed=8`, exit 0 (run from the MAIN checkout — the plan and prototype are untracked, so a fresh worktree does not carry them; see Step 9) |
| Real run | `.forebrain/skills/run-forebrain/driver.sh` recipe in Step 10 | screen assertions listed there |

The focused registry gate (kept out of the table: a markdown cell forces
`\|`, and Go's `-run` is RE2 where `\|` is a LITERAL pipe — the gate would
run zero tests and exit 0, a false green):

```bash
FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/turn \
  -run 'TestEveryBuiltinCommandHasASubagentViewScope|TestSubagentViewHidesConversationCommands|TestNoArgCommandsRefuseAnyArgument' \
  -count=1 -v
```

Expected: 3 `--- PASS`, exit 0.

`go` may live at `/usr/local/go/bin/go` rather than on PATH on this
machine; if `go` is not found, use that absolute path.

## Suggested executor toolkit

- The project's `run-forebrain` skill (`.forebrain/skills/run-forebrain/SKILL.md`)
  is the record of how to build, launch and drive the TUI; Step 10 uses its
  `driver.sh` (tmux session `forebrain-run`, 120×40). Read its Gotchas
  before driving (tmux only, rebuild before driving, `wait` patterns).
- The design prototype `plans/559-tui-shortcut-prototype.html` (open in a
  browser) is the visual contract; its notes repeat the rendering rules.

## Scope

**In scope** (the only files you should modify):

- `pkg/tui/shortcuts.go` (create) — content table (with `short` labels),
  `shortcutBody` plain-text fallback, tab label/count helpers.
- `pkg/tui/shortcuts_test.go` (create) — golden per tab, geometry, hotkey
  coverage + source scan, fallback, dispatch, tab-key tests.
- `pkg/tui/render.go` — `buildUIPanel` case + `buildShortcutPanel` (beside
  `buildStatusPanel`). NOTHING else in render.go (the middle-dot copy fix
  at ~9564/~9667 is plans/560).
- `pkg/tui/run.go` — `uiPanel.tabCount` field + kind comment, `switchTab`
  generalization, `openShortcutPanel`, `cmds.openPanel` case, the two
  `handleUIPanelKey` status branches, the dispatcher case.
- `pkg/tui/commands.go` — `handleShortcut`.
- `pkg/turn/slash.go` — one registry row.
- `pkg/turn/executor.go` — one `case "shortcut":`.
- `pkg/turn/slash_test.go` — the exhaustive subagent-view map entry (+ the
  shown-list entry).

**Out of scope** (do NOT touch, even though they look related):

- `pkg/tui/overlays.go`, `pkg/tui/channels.go` — the earlier single-list
  draft's `showReportPanel` extraction / new selector interface route is
  ABANDONED; the multi-tab panel rides the existing uiPanel, zero new
  mechanism there.
- `pkg/tui/input_events.go` / `input_events_test.go` — no key binding,
  hotkey constant or decoder change; the anchor pair is already committed.
- `batchViewerCommands` whitelist — batch viewers keep refusing /shortcut
  like every other non-whitelisted command; widening it is an owner call.
- `AvailableInSideConversation` — leave false (the standard "unavailable in
  side conversations" sentence answers /btw-side use, like most commands).
- Web / VS Code / channel surfaces — TUI-only; other surfaces pass the line
  through as plain text by the existing 2026-12-09 rule. No frontend files.
- The process-panel label / log subtitle middle dots (render.go ~9564/
  ~9667) — plans/560 owns them.
- The prototype files — the confirmed design; if implementation reality
  forces a copy change, STOP and report instead of editing them.

## Git workflow

- Dispatched into an isolated worktree `.worktrees/exec-559-tui-shortcut-panel`
  under the main worktree, branch `exec-559-tui-shortcut-panel` from HEAD.
  Never push, never merge into the user's branch.
- Fresh-worktree wiring (this repo's gitignored assets): if
  `pkg/gateway/dist` is empty, copy it from the main checkout
  (`cp -R <main>/pkg/gateway/dist pkg/gateway/dist`); if `third_party/`
  lacks the fetched deps, symlink them from the main checkout
  (`ln -s <main>/third_party/* third_party/`). The architecture tests and
  the cgo build fail without these; they are environment, never part of the
  diff.
- This plan and the prototype are untracked in the main checkout: a fresh
  worktree only checks out tracked content, so it cannot see them; the
  dispatcher inlines the plan text, and Step 9's prototype check runs in
  the main checkout.
- Commits: conventional style with DCO signoff (`git commit -s`), matching
  `git log` (e.g. `feat(tui): step session anchors with ctrl+u and ctrl+d`).
  Suggested units: (1) tests + table + render/run/commands wiring together,
  (2) registry + engine + guards. The first commit lands no earlier than
  Step 5's green build: the tests reference symbols the implementation
  steps create, so a red-tests-only commit would be a non-building commit.
  Example subject: `feat(tui): add /shortcut multi-tab keyboard-shortcut panel`.

## Steps

### Step 0: Preconditions

1. Drift check (top of file). Expected: clean at `4ddfeadd`.
2. `grep -n "case 0x15, 0x04:" pkg/tui/input_events.go` → exactly 1 hit
   (the committed anchor pair the General tab lists). No hit ⇒ STOP.
3. `grep -n "func (b \*panelBuilder) hint" pkg/tui/render.go` → body is
   `strings.ToLower(text)`; `grep -n "panelNarrowWidth\s*=\|panelChipGap\s*="
   pkg/tui/panel_columns.go` → 100 and 3. Either changed ⇒ STOP (rendering
   contract moved).

**Verify**: the greps return the stated shapes.

### Step 1: Red tests

Create `pkg/tui/shortcuts_test.go` with the five tests below (bodies in
"Test plan"). They reference `shortcutGroups`, `shortcutBody`,
`buildShortcutPanel`, `openShortcutPanel` — none exist yet.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -run 'TestShortcut' -count=1` → compile failure naming the undefined symbols (red).

### Step 2: The content table — `pkg/tui/shortcuts.go`

```go
package tui

import "strings"

// The /shortcut panel: every shortcut the terminal answers, six tabs.
// The table is the copy contract of plans/559-tui-shortcut-prototype.html;
// keep the two in sync (the prototype regression pins the same strings).
// Only keys with a live consumer belong here: Ctrl+B is decoded but unbound,
// so it is deliberately absent (TestShortcutPanelNamesEveryHotkey pins that).

const shortcutKeyColumn = 22

type shortcutGroup struct {
	title string // tab label, wide chrome
	short string // narrow chrome label
	rows  [][2]string // key, description
}

var shortcutGroups = []shortcutGroup{
	{title: "General", short: "General", rows: [][2]string{
		{"Enter", "Send the message"},
		// ... all 15 General rows, verbatim from the content table above ...
	}},
	// ... Input (7, short "Input"), While running (5, short "Running"),
	// Panels and lists (13, short "Panels"), Approvals (8, short "Approvals"),
	// Mouse (11, short "Mouse") — verbatim, in order ...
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
```

Fill every row from the content table — all 59, exact strings, exact order.
Pad by **display width** (`displayLineWidth`), never `len()`: keys carry
multi-byte arrows (each 3 bytes, 1 cell). Key cells are ≤ 21 display cells
today; if a future key exceeds the column, widen `shortcutKeyColumn` and
the prototype together (STOP here if that seems needed now).

**Verify**: `go build -tags fts5 ./pkg/tui` → still fails on the missing
panel/open symbols (expected until Steps 3–4).

### Step 3: The panel builder — `pkg/tui/render.go`

In `buildUIPanel`'s switch, add:

```go
case "shortcut":
	buildShortcutPanel(b, panel)
```

Beside `buildStatusPanel`, add:

```go
// buildShortcutPanel is the /shortcut list: one tab per group, the chrome
// bar the /config pages use, and the group's rows in two columns — the
// padded key in lead (wrapPanelWords collapses spaces in text), the
// description in text. No title: the bar is the head, as on /config.
func buildShortcutPanel(b *panelBuilder, panel *uiPanel) {
	tab := panel.tab
	if tab < 0 || tab >= len(shortcutGroups) {
		tab = 0
	}
	labels := make([]string, len(shortcutGroups))
	short := make([]string, len(shortcutGroups))
	counts := make([]int, len(shortcutGroups))
	for i, g := range shortcutGroups {
		labels[i], short[i], counts[i] = g.title, g.short, len(g.rows)
	}
	b.chrome(&panelChrome{Labels: labels, Short: short, Counts: counts, Active: tab})
	for _, row := range shortcutGroups[tab].rows {
		lead := panelIndent + row[0] + strings.Repeat(" ", shortcutKeyColumn-displayLineWidth(row[0])+2)
		b.body = append(b.body, panelLine{lead: lead, text: row[1]})
	}
	b.hint("Esc to close Tab to switch PgUp/PgDn to scroll")
}
```

The hint is the /status sentence verbatim; `hint()` lowercases it. Do not
touch anything else in render.go.

**Verify**: `go build -tags fts5 ./pkg/tui` → still fails on
`openShortcutPanel`/`tabCount` (expected until Step 4).

### Step 4: The panel plumbing — `pkg/tui/run.go`

1. `uiPanel` struct: add the field and extend the kind comment:

```go
kind string // "status" | "mcp" | "lsp" | "peers" | "processes" | "anchors" | "shortcut"
tab  int    // status: 0 = Status, 1 = Usage; shortcut: the group shown
// tabCount is the number of tabs switchTab cycles; 0 means the status
// default of 2. The /shortcut panel sets len(shortcutGroups).
tabCount int
```

2. Generalize `switchTab` (run.go:7361) to a signed step, keeping status
   byte-identical (2 tabs are symmetric, so +1 in both branches is what it
   already does):

```go
func (panel *uiPanel) switchTab(step int) {
	n := panel.tabCount
	if n < 2 {
		n = 2
	}
	panel.tab = ((panel.tab+step)%n + n) % n
	panel.top = true
}
```

3. Add `openShortcutPanel` beside `openStatusPanel` (no session payload —
the content is static):

```go
// openShortcutPanel builds the /shortcut panel. Like every panel it never
// opens while a modal owns the input; unlike /status it needs no session
// report — the list is the terminal's own static copy.
func openShortcutPanel(state *streamState) bool {
	if state == nil || interactiveInputPauseDepth.Load() > 0 {
		return false
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{kind: "shortcut", tabCount: len(shortcutGroups), top: true}
	return true
}
```

4. `cmds.openPanel` switch (run.go:216): add
   `case "shortcut": opened = openShortcutPanel(&state)`.
5. `handleUIPanelKey`: in the `hotkeyPanelLeft` branch (~7242) change
   `if panel.kind == "status" { panel.switchTab(); return true }` to
   `if panel.kind == "status" || panel.kind == "shortcut" { panel.switchTab(-1); return true }`;
   in the `hotkeyPanelRight, hotkeyPanelTab` branch (~7258) change
   `if panel.kind == "status" { panel.switchTab() }` to
   `if panel.kind == "status" || panel.kind == "shortcut" { panel.switchTab(1) }`.
   ← goes BACK, →/Tab go forward — the prototype's behavior; a forward-only
   ← would contradict it (status never noticed because 2 tabs are
   symmetric).
6. `dispatchStreamSlashCommand`'s `switch cmd`, right after the `"sandbox"`
   case:

```go
case "shortcut":
	_ = cmds.handleShortcut()
	return true, false, ComposerSubmission{}, false
```

Do not touch `batchViewerSlashGate` or its whitelist.

**Verify**: `go build -tags fts5 ./pkg/tui` → still fails on
`handleShortcut` (expected until Step 5).

### Step 5: The handler — `pkg/tui/commands.go`

After `handleStatus`, copy its shape:

```go
// handleShortcut opens the keyboard-shortcut panel. The command takes no
// arguments and changes nothing, so it answers during a run too, exactly
// like /status.
func (c *commandController) handleShortcut() bool {
	if c.openPanel != nil && c.openPanel("shortcut") {
		return true
	}
	if c.renderer == nil {
		return false
	}
	// No viewport (non-TTY, tests): the list still has to arrive.
	c.renderer.RenderFrame(Frame{Kind: FrameSystem, Title: "shortcut", Content: shortcutBody(), Final: true})
	return true
}
```

**Verify**: `go build -tags fts5 ./...` → exit 0.

### Step 6: Registry + engine — `pkg/turn/slash.go`, `pkg/turn/executor.go`

Append after the `migrate` row in `var commands`:

```go
{Name: "shortcut", Description: "list the terminal's keyboard shortcuts", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

In `executeSlash`'s switch, after `case "btw":`:

```go
case "shortcut":
	// Handled natively by the terminal, whose panel runs before the
	// executor is consulted; reaching here means a surface without it.
	if ctx.Surface == SurfaceTUI {
		return Result{Handled: true}
	}
	return Result{Handled: true, Reply: "/shortcut is only available in the terminal UI."}
```

**Verify**: `go build -tags fts5 ./...` → exit 0.
`FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/turn -run 'TestEveryBuiltinCommandHasASubagentViewScope' -count=1` → RED with `builtin /shortcut has no expected subagent-view scope in this test` (the exhaustive guard doing its job).

### Step 7: Registry guards — `pkg/turn/slash_test.go`

In `TestEveryBuiltinCommandHasASubagentViewScope`'s `want` map, beside the
other Global entries: `"shortcut": SubagentViewGlobal,`. In
`TestSubagentViewHidesConversationCommands`, add `"shortcut"` to the
`shown` list.

**Verify**: the focused registry gate from "Commands you will need" (the
code block with the bare `|` alternation, NOT Step 6's single-test command)
→ 3 `--- PASS` (`TestNoArgCommandsRefuseAnyArgument` iterates every no-arg
command, so it already exercises `/shortcut` bare and `/shortcut an-arg`).

### Step 8: Full gates

1. `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -run 'TestShortcut' -count=1 -v` → 5 top-level `--- PASS` (plus subtests), exit 0.
2. `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui ./pkg/turn ./pkg/architecture -count=1 -timeout 30m` → 3 `ok`, exit 0.
3. `go vet -tags fts5 ./pkg/tui ./pkg/turn` → exit 0; `gofmt -l pkg/tui pkg/turn` → empty.

**Verify**: all three green.

### Step 9: Prototype cross-check (main checkout)

1. `node plans/559-tui-shortcut-prototype.test.cjs` → `passed=8`.
2. Every key/description string in `shortcutGroups` appears verbatim in the
   prototype's `SHORTCUT_GROUPS` and vice versa (a manual diff of the two
   tables; the prototype's `bodyLines()` output is the same 70-line list
   `shortcutBody()` produces). Any mismatch ⇒ STOP — the prototype is the
   owner-confirmed copy.

**Verify**: both green.

### Step 10: Real run (run-forebrain driver)

From the worktree (the skill's driver.sh is tracked, present in the
worktree). Rebuild first — `start` alone runs a stale binary.

```bash
D=.forebrain/skills/run-forebrain/driver.sh
mkdir -p /private/tmp/plan559
$D build
$D start hang
$D submit '/shortcut'
$D wait 'General 15' 15
$D screen > /private/tmp/plan559/screen-general.txt
$D key Right
$D screen > /private/tmp/plan559/screen-composer.txt
$D key Tab
$D screen > /private/tmp/plan559/screen-running.txt
$D key Left
$D key Left
$D key Left
$D screen > /private/tmp/plan559/screen-mouse.txt
$D key Escape
$D screen > /private/tmp/plan559/screen-closed.txt
$D submit '/shortcut an-arg'
$D wait 'does not accept inline arguments' 10
# scroll behavior at a short terminal (the TUI watches resizes).
# Home/End are NOT uiPanel keys (modal readKey only) — use PageDown/PageUp:
tmux resize-window -t forebrain-run -y 24
$D submit '/shortcut'
$D wait 'General 15' 15
$D screen > /private/tmp/plan559/screen-24.txt
$D key PageDown
$D screen > /private/tmp/plan559/screen-24-bottom.txt
tmux resize-window -t forebrain-run -y 40
$D key Escape
$D stop
```

Assertions on the captures (tmux 120×40, same geometry as the prototype):

- `screen-general.txt`: chrome row carries `General 15`, `Input 7`,
  `While running 5`, `Panels and lists 13`, `Approvals 8`, `Mouse 11`;
  `Enter` + `Send the message` on one row with the description starting at
  column 27 (1-based; 26 0-based); the lowercase hint
  `esc to close tab to switch pgup/pgdn to scroll`; NO `more` scroll note
  (every tab fits at 40 rows).
- `screen-composer.txt`: `Paste clipboard image` present, `Send the
  message` gone; the active chip is now Input.
- `screen-running.txt`: `Focus the agent list` present (Tab advanced to
  While running).
- `screen-mouse.txt`: `Open the listed agents` present (Right 0→1, Tab 1→2, then
  three Lefts 2→1→0→5 wrapped back to Mouse — ← is backward).
- `screen-closed.txt`: no `General 15`; the composer footer is back; no
  `Worked for` / error frame appeared between opening and closing (the
  panel is a pure overlay; the fake run is untouched).
- The refusal line appears for `/shortcut an-arg`.
- `screen-24.txt`: `↓ 8 more` (General 15 rows in room 7).
- `screen-24-bottom.txt`: `↑ 8 more` (PageDown's 10-row step clamps at
  maxTop 8), `Take the paid-tier offer` visible, no `↓` note.

If tmux key names `Right`/`Left`/`Tab`/`PageDown` misbehave on this tmux
version, the ↑/↓/Enter/Escape assertions plus the refusal are the
load-bearing ones; report the deviation instead of improvising.

**Verify**: every assertion holds; `$D stop` clean. Record the captures'
paths in the execution report.

## Test plan

All in `pkg/tui/shortcuts_test.go` (package `tui`), modeled on
`TestInfoPanelFramesTheReport` (step_cards_test.go:3527),
`TestProcessesPanelListLayout` (run_test.go:9581) and
`TestBatchViewerAdmitsProject` (run_test.go:8721).

1. **TestShortcutPanelFramesEveryTab** — golden. For each tab i:
   `built := buildUIPanel(&uiPanel{kind: "shortcut", tab: i, tabCount: 6},
   "", 120)`; `plain := stripANSI` over `built.layout(118, 0, 0, false).lines`.
   Assert: head is one chrome row carrying all six wide chips with counts
   (`General 15` ... `Mouse 11`); body is exactly that group's rows, every
   row's lead measuring 26 display columns (`displayLineWidth(lead) == 26`
   — NOT a byte index: keys carry multi-byte arrows); last row
   `  esc to close tab to switch pgup/pgdn to scroll`; no row contains `·`;
   total rows = 1 chrome + 1 blank + len(rows) + 1 blank + 1 hint. Then
   `built.layout(66, 0, 0, false)`: the chrome row carries the SHORT labels
   without counts (`Running`, `Panels`), still one row.
2. **TestShortcutPanelGeometry** — `built.layout(118, 19, 0, false)` for
   every tab: `maxTop == 0` (largest tab General 15 = room 15), no scroll
   note. `built.layout(118, 11, 0, false)` for General: `maxTop == 8`;
   top 0 shows `↓ 8 more`; top 8 shows `↑ 8 more` and the last row
   `Ctrl+P` / `Take the paid-tier offer`. At width 60 the Tab description
   (35 cells) wraps inside the 34-cell description column with the
   continuation hanging at 26 spaces (the only wrapping row).
3. **TestShortcutPanelNamesEveryHotkey** — exhaustive coverage map plus a
   source-scan exhaustiveness leg:

   ```go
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
   // name → value, one entry per constant above (28 today).
   var shortcutHotkeyNames = map[string]inputHotkey{
       "hotkeyInterrupt": hotkeyInterrupt, /* ... all 28 ... */ }
   ```

   For each want entry: `""` ⇒ `Ctrl+B` appears NOWHERE in any tab's
   laid-out rows; otherwise the mapped string is an exact key cell in
   `shortcutGroups`. Exhaustiveness leg (the real tripwire — iterating the
   test's own map proves nothing about production, Go cannot enumerate
   constants): read the decoder source and scan its const block, the way
   `pkg/architecture`'s cache tests scan source:

   ```go
   src, err := os.ReadFile("input_events.go") // go test runs in pkg/tui
   if err != nil { t.Fatal(err) }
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
       if !declared[name] { t.Fatalf("stale coverage entry %s", name) }
   }
   ```

   A new constant turns this red until table, prototype and both maps are
   updated together.
4. **TestShortcutBodyFallbackCarriesEveryRow** — `shortcutBody()` contains
   all six titles and all 59 descriptions, no `·`, and the same 70 lines
   the prototype's `bodyLines()` produces (line count + spot strings).
5. **TestShortcutSlashDispatchAndTabKeys** — legs:
   - Dispatch fallback: `cmds := newCommandController(&fakeSession{},
     renderer, nil, nil, home)` (openPanel nil),
     `state := &streamState{sessionID: "s1", session: session, home: home,
     workspaceRoot: home}`; `dispatchStreamSlashCommand(..., "/shortcut",
     ComposerSubmission{})` → handled true, one frame whose content
     contains `General` and `Send the message`.
   - Dispatch panel: `cmds.openPanel = func(kind string) bool { got = kind;
     return true }` → handled true, got == "shortcut", zero frames.
   - Refusal: `/shortcut an-arg` → handled true, frame content contains
     `does not accept inline arguments`.
   - Tab keys: `state.panel = &uiPanel{kind: "shortcut", tabCount: 6}`;
     `handleUIPanelKey(renderer, state, inputEvent{kind: inputEventHotkey,
     hotkey: hotkeyPanelRight})` → tab 1, top true; five more Rights wrap
     to 0; `hotkeyPanelLeft` from 0 wraps to 5 (backward); `hotkeyPanelTab`
     advances; a `&uiPanel{kind: "status"}` still cycles % 2 in both
     directions (the generalization keeps status). Esc
     (`hotkeyEscapeInterrupt`) returns false (the caller closes), Enter
     (`hotkeyPanelAccept`) returns true without changing tab (the
     status-parity no-op).

Plus the `pkg/turn/slash_test.go` map/list edits (Step 7). No other test
file changes.

## Done criteria

ALL must hold:

- [ ] Step 0 greps match; the tree is clean at `4ddfeadd` for in-scope paths.
- [ ] `go build -tags fts5 ./...` exit 0.
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui -run 'TestShortcut' -count=1 -v` shows 5 top-level `--- PASS`.
- [ ] The focused registry gate (bare `|` code block) → 3 `--- PASS`.
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" go test -tags fts5 ./pkg/tui ./pkg/turn ./pkg/architecture -count=1 -timeout 30m` → 3 `ok`.
- [ ] `go vet -tags fts5 ./pkg/tui ./pkg/turn` exit 0; `gofmt -l pkg/tui pkg/turn` empty.
- [ ] `node plans/559-tui-shortcut-prototype.test.cjs` (main checkout) → `passed=8`; the two content tables match verbatim.
- [ ] Step 10 real-run assertions all hold; captures kept.
- [ ] `git status --porcelain` in the worktree shows only the 8 in-scope
      files (plus gitignored environment: `.gocache/`, copied `dist`,
      `third_party` symlinks).
- [ ] `plans/README.md` status row updated (advisor maintains it when
      dispatched).

## STOP conditions

Stop and report back (do not improvise) if:

- The drift check finds in-scope content that contradicts the "Current
  state" excerpts (beyond plans/560's disclosed render.go hunks when run
  in parallel).
- `case 0x15, 0x04:` is absent from input_events.go (the anchor pair was
  reverted) — the General tab's copy would lie.
- `hint()` no longer lowercases, `wrapPanelWords` no longer collapses
  spaces, `panelScrollNote` joins with anything but a space, or
  `panelNarrowWidth`/`panelChipGap` moved — the rendering contract changed;
  the prototype needs re-confirmation.
- A key cell exceeds 21 display cells, or any description wraps at 118
  width (the copy contract broke).
- The prototype cross-check (Step 9) finds any string mismatch.
- A step's verification fails twice after a reasonable fix attempt.
- The fix appears to require touching an out-of-scope file (including
  overlays.go, channels.go, input_events.go, the batch whitelist, the
  process-panel/log copy, or any frontend file).
- The real run shows the panel consuming or cancelling the in-flight run,
  or leaving transcript rows behind on close.

## Maintenance notes

- **New hotkey ⇒ three places**: the decoder (input_events.go), this table
  (shortcuts.go), and the coverage maps (shortcuts_test.go). The test's
  source-scan leg is the tripwire: it reads input_events.go's const block
  and fails on any declared constant the maps do not name. The prototype
  must be updated in the same change (owner 2026-11-19 rule: prototypes
  track UI copy).
- The panel is static copy, not derived from the decoder: a binding change
  without a table change ships a lying panel. Reviewers should diff the
  table against input_events.go's `case` arms and the footer-action /
  approval / mouse consumers on any hotkey PR.
- `Ctrl+B` stays out until it gains a consumer; the coverage map's `""`
  entry flips to a real key when that happens.
- A seventh group is a new `shortcutGroup` entry + prototype tab; the
  chrome bar wraps chips on narrow widths by itself (`chipRows`).
- `switchTab` now reads `tabCount`; any future multi-tab uiPanel sets it at
  open (0 keeps the status default of 2).
- Sibling plans/560 (`560-tui-middle-dot-connectors.md`) fixes ALL six
  pre-existing middle-dot connectors in TUI copy (render.go ~9564/~9667,
  commands.go ~2955, setup.go ~1156/~1211/~2685) against the same owner
  2026-11-16 rule; execute it after this plan.
- Cmd+C copies the selection only under the kitty keyboard protocol
  (`keyReportCopyKey`); the panel names Ctrl+C, which works everywhere.
- The batch viewer whitelist could admit /shortcut (read-only) — an owner
  call, deliberately not done here.

## Review notes

- **2026-12-21 计划阶段 v1（单列表路线）**：调查逐环核实；原型复用
  tui-prototype.html 渲染器移植，9 项回归全过＋无头 Chrome 截图自查。
  独立评审：冷读 REVISE（F1 MAJOR＝`-run 'A\|B'` 假绿已活体证明；F2 MAJOR＝
  Ctrl+A/Ctrl+D/Ctrl+U footer action、r/R、三条鼠标手势漏列→表 54→59；
  F3–F7 MINOR）→ 全部亲核折入 → 闭环 APPROVE（F1–F7 CLOSED）→ 全新
  verification PASS（一次性 worktree 编译证明＋注册守卫红绿闭环＋Go 输出
  与原型字节相同）。
- **2026-12-21 owner 裁决**：①原型「改成多标签」→ v2 重写：弃
  showReportPanel 抽取路线，改走 /status uiPanel + /config panelChrome
  （六标签、宽屏带条数/窄屏短标签、40 行整页可见、24 行滚动）；原型 8 项
  回归全过＋截图自查（/private/tmp/plan559-shots-v2/）。②Ctrl+U/D WIP 先
  提交→聚焦测试绿后提交 dev `4ddfeadd`（owner 明确指令；peer
  forebrain-harness-01 已确认无在途冲突）。③相邻 · 违规另立 plans/560。
  v2 基线 `4ddfeadd`。
- **v2 独立评审（收敛门，批量 559+560）**：冷读 **REVISE**（F1 MAJOR＝
  switchTab 前进-only 使 ← 前进，与原型/测试矛盾，活体证明；F2 MAJOR＝
  uiPanel 不解码 Home/End，Step 10 的 End 键与原型仿真过度承诺；F3 MAJOR＝
  560 日志腿守卫变量不在作用域，活体编译失败；F4 MAJOR＝「仅两处连接符」
  证伪→560 扩围至 6 处 3 文件；F5 MINOR＝grep 判据含注释）→ 全部亲核折入
  （switchTab(step int)、原型/配方去 Home/End、560 重写扩围并更名
  560-tui-middle-dot-connectors.md）→ 同评审闭环 F1–F5 全 CLOSED，但揪出
  修订引入的 **NB1**（Step 10 左键次数算错，捕获落在 General 却断言 Mouse）
  → 补第三个 Left＋断言改 three Lefts → 全新 verification 终 gate
  **PASS**：一次性 worktree 编译证明（两计划全部形状 build 0）、注册守卫
  红→绿、559 五测试 5/5、560 四守卫恰 4 红→29 PASS、全量三包 ok
  （233s/5.8s/2.5s）、vet 0/gofmt 空、Go shortcutBody 与原型 bodyLines
  字节相同、Right/Tab/Left×3 活体落 tab 5、worktree 已删主树零改动。
  非阻塞收口：560 焦点门补 TestHandleProcessesPanelAndTextFallback、
  commands.go 交集双向披露、golden 判据改 display column。真机 driver
  走查（Step 10）是执行器步骤，计划阶段未跑。
- **owner 文案微调（终 gate 后，前两轮）**：①「Click progress token 这个文案
  很奇怪」→ 曾改 `Click Working/Worked`；②owner 追问「侧面抽屉不是只能点击
  ☑N/M 才能打开吗？点击 working for 或者 worked for 行文字也能打开吗？」→
  源码核实 owner 正确：命中区恰为 ☑N/M token 自身格子（reducer.go ~4540
  "its own cells are the hit zone, nothing else on the row is"；~5793
  workedForTokenSpan "the hot zone is exactly the token on screen"），行
  文字不可点，Working/Worked 版过度承诺 → 定稿 `Click ☑N/M — Toggle the
  checklist`。计划表/原型/事实节三处同步，回归 8/8、表逐字一致 59/59、
  最长键 21 不变。
- **owner 文案审计（终 gate 后，第三轮）**：「评审一下原型稿里的文案，必须
  与源码一致，必须符合事实」「必须说人话」→ 59 行逐条对源码复核，改 17 处
  行文案 + 2 个标签名：
  · 标签：Composer→Input、Panels and pickers→Panels and lists（picker 是
    内部词）。
  · 事实更正：`r / R — Option 2 (permission approvals)` → `Grant for this
    session`（safety.BuildApprovalDecisionOptions 的 request_permissions 恒
    为 本次允许/本会话允许/拒绝，overlays.go:1187-1191 选并确认 index 1，
    即 "Yes, grant these permissions for this session"）；`Ctrl+A / Ctrl+D —
    Add / remove the row` → `Add / remove, or stop a chat`（/peers 的
    Ctrl+D 是 "Stop the selected background conversation"，
    commands.go:3082-3094）；`Esc — Decline` → `Decline or cancel`
    （dismissDecision：有 Decline 选项才 deny，否则 cancel）；`Click footer
    ⇄ N — Peers panel` → `Click ⇄ N — Open the listed agents`（⇄ N 开的是
    uiPanel kind "peers"，buildPeersPanel 标题 "Listed agents" 的同树代理
    面板，不是 /peers 命令选择器）；`Click a subagent row` → `Click a
    subagent card`（agentAtScreenRow 命中带 AgentID 的对话卡）；`Ctrl+C
    twice — Quit when idle` → `Quit the app`；`Shift+Tab — Cycle mode and
    access` → `Cycle plan mode and access`。
  · 说人话：caret→cursor（2 行）、toggle the disclosure→expand or
    collapse、open the deliverable→open the file、agent roster→agent list、
    narrow the rows→filter the list、text editor→text box、in modal
    panels→in dialogs、Click in composer→Click the input box。
  · 复核未改的真实行：y/n（y 选项 1，n 开 No 行/反馈编辑器）、m（plan
    review）、?/Ctrl+E、Space、Home/End 消费者（approval/feedback/plan
    review/question/connect/pickers/reports，均为模态 readKey）、j/k、1-9、
    鼠标 2/3 击、fold/subagent/file/anchor 行、☑N/M 仅 token 格、Tab 建议/
    排队、↑↓ 历史/跨行、Ctrl+P、锚点对等 42 行。选择器命令表与 slash.go
    TUI 注册表 29/29 逐字一致（+ 新的 /shortcut 行）。
  · 复查：计划↔原型 59/59 逐字一致；最长键 21、最长说明 35（仍只有 Tab
    行在 60 列折行，golden 契约不变）；回归 8/8。纯文案编辑，不增评审轮次。

## Implementation Status

**DONE（2026-12-21 execute＋tech lead 评审 APPROVE，0 修订轮）**

- **Worktree／分支**：`.worktrees/exec-559-tui-shortcut-panel`／同名分支（合并后已删除）；基线 HEAD `b976260c`（对计划基线 `4ddfeadd` 的 in-scope 文件 drift check 干净）。
- **Commits**：`a5b822cf` `feat(tui): add /shortcut multi-tab keyboard-shortcut panel`、`93b64087` `feat(turn): register /shortcut as a terminal-only command`（`-s`，8 文件 +668/−9，全 in-scope）；已 `git merge --ff-only` 合入 dev（`b976260c..93b64087`），未 push。
- **tech lead 亲跑（worktree 内）**：Step 0 greps 匹配（`case 0x15, 0x04:` 1 命中；`hint()` 为 `strings.ToLower(text)`；`panelNarrowWidth=100`、`panelChipGap=3`）；`go build -tags fts5 ./...` exit 0；聚焦 5 顶层 `--- PASS`；注册焦点门 3 `--- PASS`；`pkg/tui`(233.8s)/`pkg/turn`(4.7s)/`pkg/architecture`(2.5s) 三包 `ok`；`go vet` 0、`gofmt -l` 空；`node plans/559-tui-shortcut-prototype.test.cjs` `passed=8`、`shortcutGroups` 与原型 `SHORTCUT_GROUPS` 6 组 59 行逐字节相同；真机 driver 走查复跑（`/shortcut` 打开 General 15、→/← 切页、Esc 关闭、`/shortcut an-arg` 拒绝、24 行 `↓ 8 more`/`↑ 8 more`）通过，截图为 `/private/tmp/plan559-advisor/` 与 executor 的 `/private/tmp/plan559/`；`git status --porcelain` 干净、仅 8 个 in-scope 文件。
- **偏差（按 merit 接受）**：① Step 2/3 的「build 仍失败」预测未发生（这些符号此时只被测试文件引用，非测试 build 成功；Step 4 如预期因 `handleShortcut` 未定义失败）；② Step 10 在 `$D key` 与 `$D screen` 之间加 0.2–0.5s 等重绘落地。
- **合并后主树门禁（dev `93b64087`）**：`go clean -cache` 后 `pkg/tui`/`pkg/turn`/`pkg/architecture` 三包 `ok`。