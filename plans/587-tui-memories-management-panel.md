# Plan 587: TUI `/memories` 只管理记忆库面板 + 共享记忆文件服务

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca -- pkg/gateway/memories_api.go pkg/gateway/memories_api_test.go pkg/gateway/memtimes_darwin.go pkg/gateway/memtimes_other.go pkg/memory/backend.go pkg/memory/control.go pkg/memory/instruction.go pkg/tui/commands.go pkg/tui/overlays.go pkg/tui/chat_slash.go pkg/tui/channels.go pkg/tui/render.go pkg/tui/config_panel_schema.go pkg/tui/run_test.go pkg/tui/chat_surface_test.go pkg/tui/plan_drawer_test.go`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none
- **Category**: feature / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

The confirmed management prototype `plans/581-memories-panel-prototype.html`
replaces the old TUI `/memories` panel (feature switch + reset only). Owner
rulings for this panel:

- `/memories` manages only the memory library: current scope file list,
  read/edit, new note, delete note, clear core content, reset by scope.
- The `features.memories` Memory switch is **not** shown in `/memories`; it
  belongs in `/config` (already exists in `pkg/tui/config_panel_schema.go`
  `features` > `memories` — do not add a duplicate switch). `/memories` works
  whether or not the switch is on: managing the library is not recall.
- Actions must not be mixed into the memory file list: file list scroll area
  contains only files; `New note` and `Reset memory` live in a separate fixed
  `Actions` section below it.
- Slash panel style matches existing TUI: dark surface, blue `#87AFD7` accent,
  21px grid, `>` cursor, faint lowercase hints; panels with tabs show no title
  (tabs are the header); reset page has no redundant body title; no `Back` /
  `Go back` action rows (Esc footer returns), no middle dots, no `Read only`
  copy, no session recall state.
- Core files (`memory_summary.md`, `MEMORY.md`) can be edited or cleared but not
  deleted; notes can be edited/deleted; New note creates notes only; reset
  supports current scope and explicit project/global/everything choices per
  prototype; destructive reset defaults cursor to the least destructive option
  (`This project's memories`).
- File safety rules must be shared with the gateway implementation, not
  duplicated: path containment/no hidden entries/no symlinks, editable
  extensions, 2 MiB write limit, core-file protection.

**Note directory (decided 2026-12-27, deviation from the prototype's literal
path flagged to the owner):** the prototype generates `notes/<UTC>-<slug>.md`,
but the library's only note directory is `AdHocNotesDir = "extensions/ad_hoc/notes"`
(`pkg/memory/backend.go:590`); pending-note injection reads only that directory
(`pkg/memory/instruction.go:299`) and the prompt tells the model notes live
there (`instruction.go:242`). A note written anywhere else is listed but never
injected or consolidated. This plan therefore writes UI notes to
`extensions/ad_hoc/notes/<YYYY-MM-DDTHH-MM-SS>-<slug>.md` — the exact name the
library's own `StampNoteFilename` produces (`backend.go:788-794`,
`validateNoteFilename` `:724-741`) — so a note the person writes reaches the
model like any other.

## Current state

All excerpts are verbatim from `5a43e2ca`.

- Gateway file rules in `pkg/gateway/memories_api.go`:
  `resolveMemoriesScope`, `resolveMemoryFilePath` (`:330-350`, it calls
  `tool.ValidateArchiveRelPath` / `tool.ResolveWithinRoots` / `tool.ErrPathNotAllowed`),
  `collectMemoryFiles`, `memoryFilePreview`, `isCoreMemoryFile`,
  `memoryFileMatches` (`:443-459`), `handleMemoriesFilesList` (`:462-520`,
  default page 20, `q.PageSize = min(q.PageSize, memoryListMaxPage)` with
  `memoryListMaxPage = 50` at `:240`), `handleMemoriesFileRead/Write`
  (`:590-639` create path), `handleMemoriesFilesDelete`, `handleMemoriesReset`
  (`:99-213`: scopes `session|all|global|project`, uses `s.MemoryStore`,
  `s.Runner.StateRoot()`, `s.projectStore()`), `memoryFileMaxBytes` /
  editable extension constants. Birth time comes from
  `pkg/gateway/memtimes_darwin.go` / `memtimes_other.go` (`memoryFileBirthTime`,
  only caller `memories_api.go:387`, alias `osFileInfo` at `:702`).
- The three `tool.*` path helpers are forwarding shims over `pkg/home`
  (`pkg/tool/state.go:3228,3238,3245` → `pkg/home/pathguard.go:11,36,54`).
  `pkg/tool` imports `pkg/memory` (`format.go:19`, `header_parts.go:10`,
  `registry.go:21`, `session_tools.go:19`); `pkg/memory` does **not** import
  `pkg/tool` and must not (import cycle; `sameLayerEdges` in
  `pkg/architecture/cache_test.go` registers only `tool → memory`). `pkg/memory`
  already imports `pkg/home` (`dictionary.go:24`).
- `pkg/memory/control.go:54` `func Clear(root Root) error` clears a root's
  files; `pkg/memory/backend.go:590` `AdHocNotesDir`,
  `:724-741` `validateNoteFilename`, `:788-794` `StampNoteFilename`.
- Existing TUI `/memories` is only feature switch + reset: `pkg/tui/commands.go:2485`
  `handleMemories` (asserts a session interface with `UpdateMemorySettings` /
  `ResetMemories(ctx, all bool)` at `:2489-2493`, offers "Enable memories?" at
  `:2498-2512`, calls `UpdateMemorySettings` at `:2523,2558` and
  `ResetMemories(ctx, false|true)` at `:2529,2535,2578`);
  `pkg/tui/overlays.go:6007` `memorySettingsPanel` (raw selector);
  `pkg/tui/channels.go:739-760` `MemorySettingsAction/Result/Selector` and
  `:978-1025` `lineSelector.SelectMemorySettings` (a second `/memories`
  implementation); `pkg/tui/chat_slash.go:1440-1515`
  `MemorySettings`/`UpdateMemorySettings`/`ResetMemories(all bool)`.
  Tests that drive them: `pkg/tui/run_test.go:1481-1500` (`fakeSession`),
  `pkg/tui/chat_surface_test.go:4584-4590` and `:5648-5724`,
  `pkg/tui/plan_drawer_test.go:3053-3105`.
- `/config` already renders the `features` section with
  `{Path: "memories", Label: "Memory"}` in `pkg/tui/config_panel_schema.go:314-318`.
- Slash panel building blocks: `pkg/tui/render.go` `panelBuilder` (`:8782`),
  `slashPanel.layout` (`:8511-8606`: fixed `head`, optional `field`, windowed
  scrolling `body`, `panelScrollNote`, `hint` — **no fixed region below the
  body**), `panelHitsAt` (`:8611-8632`, maps hits by body row and drops rows
  scrolled out of view), `panelChrome` (`:8924-8961`, appends a tab bar to
  `head`), `panelTitleStyle`/`panelAccentStyle`/`panelHintStyle`/`panelCursor`;
  `pkg/tui/tabbed_picker.go` for tabbed panels.
- Multiline editor today: `pkg/tui/overlays.go:6406` `rawSelector.inputMultiline`
  — `rawKeyNewline` (Ctrl+Enter) saves, `rawKeyEscape`/`rawKeyCtrlC` discard
  without confirmation, `rawKeyEnter` inserts a newline. Panel keys are decoded
  by `rawSelector.readKeyWithMode` (`pkg/tui/overlays.go:5228`) into the
  `rawKey` iota (`:5091`, with CtrlA/D/U/E precedents): its byte switch maps
  `case 0x03:` → `rawKeyCtrlC` (`:5253`) and `case 0x05:` → `rawKeyCtrlE`
  (`:5255`); no `0x13` (Ctrl+S) kind exists.
- Fan-out ratchets (`pkg/architecture/cache_test.go:170`): `tui` 20 = ceiling,
  `gateway` 19 = ceiling, `memory` 5 of 8. `pkg/tui` and `pkg/gateway` already
  import `pkg/memory`; a new package would also need `packageLayer` registration.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/gateway ./pkg/tui` | exit 0 |
| Focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/gateway ./pkg/tui -run 'MemoryFile|Memories' -count=1 -v` | ok, and the named tests below actually run |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/gateway ./pkg/tui -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |
| Gateway API stability | `git diff 5a43e2ca -- pkg/gateway/memories_api_test.go \| grep '^-[^-]'` | no output (only additions; no removed assertion) |

**Regex note:** Go's `-run` takes an RE2 pattern; write alternation with a
plain `|` (never `\|`, which is a literal pipe and silently runs nothing).
Confirm with `-v` that tests ran.

## Scope

**In scope**:
- New `pkg/memory/files.go` + `files_test.go`; moved
  `pkg/memory/memtimes_darwin.go` + `memtimes_other.go` (from `pkg/gateway`);
  `pkg/memory/backend.go` / `control.go` only to export what the service needs
- `pkg/gateway/memories_api.go`, `pkg/gateway/memories_api_test.go`
  refactored to delegate to the service (HTTP behavior and response shapes
  unchanged; `pkg/gateway/memtimes_*.go` deleted after the move)
- `pkg/tui/commands.go`, `pkg/tui/overlays.go`, `pkg/tui/chat_slash.go`,
  `pkg/tui/channels.go`, `pkg/tui/render.go`,
  new `pkg/tui/memory_panel.go` + `memory_panel_test.go`; tests
  `pkg/tui/run_test.go`, `pkg/tui/chat_surface_test.go`,
  `pkg/tui/plan_drawer_test.go`
- `pkg/tui/config_panel_schema.go` only if verification shows the existing
  Memory switch is missing/wrong (otherwise no change)

**Out of scope**:
- Web/VS Code management UI (plan 588), which consumes the gateway HTTP API
  this plan keeps stable.
- Read-only recall overlay/footer (plan 585) and the citation tool card
  (plan 583 touches `pkg/tui/render.go` in the `FrameTool` region — keep your
  `slashPanel` hunks local to `:8511-8632`).
- Changing prompt injection/citation behavior; new memory granularity or
  core file names; changing gateway HTTP behavior or response shapes.

## Steps

### Step 1: Extract the shared memory file service

Create the service in `pkg/memory/files.go`. Hard constraints:

- Import `github.com/forebrain-harness/forebrain-harness/pkg/home` (already a
  `pkg/memory` dependency) and call `home.ValidateArchiveRelPath`,
  `home.ResolveWithinRoots`, `home.ErrPathNotAllowed` directly. **Never import
  `pkg/tool` from `pkg/memory`** (`pkg/tool` imports `pkg/memory`; the cycle
  will not compile and `sameLayerEdges` forbids it).
- Do not create a new package: `pkg/tui` and `pkg/gateway` are at their fan-out
  ceilings and a new package needs `packageLayer` registration in
  `pkg/architecture/cache_test.go`, which is out of scope.
- Move `memoryFileBirthTime` and the `osFileInfo` alias into
  `pkg/memory/memtimes_darwin.go` / `memtimes_other.go` (same build tags,
  same bodies), **exported** as `MemoryFileBirthTime` since the gateway
  references it across the package boundary, and delete the gateway copies.
  Move `memoryFilePreviewRunes` (`memories_api.go:407`) into the service as
  exported `MemoryFilePreviewRunes` and keep a gateway-side alias
  `var memoryFilePreviewRunes = memory.MemoryFilePreviewRunes` so the two
  gateway test references (`memories_api_test.go:291,312`) stay byte-identical
  (the additions-only check below forbids editing them).

Service surface (names are suggestions; keep behavior identical):

```go
type FileScope struct{ Root Root; Name string } // Name: "project" | "global"
type FileListQuery struct{ Q string; Page, PageSize int; Sort string; Desc bool }
type FilePage struct{ Files []FileRow; Total, Page, PageSize int }
func (s *FileService) List(scope FileScope, q FileListQuery) (FilePage, error)
func (s *FileService) Read(scope FileScope, rel string) (FileContent, error)
func (s *FileService) Write(scope FileScope, rel string, content []byte) error
func (s *FileService) Delete(scope FileScope, rel string) error
func (s *FileService) NewNoteRelPath(scope FileScope, title string, now time.Time) (string, error)
func IsCoreFile(rel string) bool
```

Rules carried over exactly from `memories_api.go` (move, do not restate):
reject absolute paths, `..`, hidden entries, symlinks; new files only with the
editable extensions; 2 MiB write limit; atomic write with the existing
mode/version behaviour; core files readable/writable/clearable but never
deletable; notes deletable; list rows with path, preview, created/updated,
size, core flag; pagination default 20 and cap 50; sort by created/updated;
keyword search via the moved `memoryFileMatches`. Scope resolution from HTTP
parameters and the project store **stays in the gateway**; reset of store rows
and the scope choice **stay in each surface** — the service only covers files
(the file side of reset is the existing `memory.Clear(root)`).

Two additions, each with a test:

- `NewNoteRelPath(scope, title, now)`: lower-case the title; every run of runes
  outside `[a-z0-9]` becomes one `-`; trim leading/trailing `-`; truncate the
  slug to 80 bytes (`noteSlugProblem`'s limit, `backend.go:767-777`) trimming a
  trailing `-`; empty result → `note`; name = `StampNoteFilename(slug+".md", now.UTC())`, i.e.
  `extensions/ad_hoc/notes/<YYYY-MM-DDTHH-MM-SS>-<slug>.md`; if that path exists
  append `-2`, `-3`, … before `.md`, shrinking the slug so its part stays
  ≤ 80 bytes (the collision check stats the path under `scope.Root`); the
  result must pass the service's own path validation. Test
  vectors (identical in plan 588): `Deploy freeze` → `deploy-freeze`;
  `Queue & drain!` → `queue-drain`; `部署冻结` → `note`; `A/B` → `a-b`; a
  100-character ASCII title → an 80-byte slug not ending in `-`; a collision
  yields `…-<slug truncated>-2.md` with the slug part still ≤ 80 bytes.
- `Write` rejects a path under `AdHocNotesDir` whose filename fails
  `validateNoteFilename` with the same error shape as other path rejections.
  This is the plan's one intended gateway behaviour addition (a malformed
  note name was silently written before); everything else in
  `memories_api.go` keeps its HTTP behaviour and response shapes byte-for-byte,
  and `memories_api_test.go` assertions may only be added, never removed or
  loosened.

Refactor `pkg/gateway/memories_api.go` to delegate list/read/write/delete and
the path/preview/core helpers to the service; keep handlers, JSON shapes and
status codes unchanged.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/gateway -run 'MemoryFile|Memories' -count=1 -v`
→ `TestMemoryFileServiceList*`, `...Read*`, `...WriteRejectsTraversalHiddenSymlink*`,
`...WriteRejectsOversizedAndBadExtension*`, `...WriteRejectsMalformedNoteName`,
`...DeleteRefusesCoreFile`, `...NewNoteRelPath*` run and pass; every existing
`TestMemories*` in `pkg/gateway` still passes; `grep -rln "forebrain-harness/pkg/tool" pkg/memory/*.go | grep -v _test`
→ no output; `git diff 5a43e2ca -- pkg/gateway/memories_api_test.go | grep '^-[^-]'`
→ no output.

### Step 2: Build the TUI library panel

New `pkg/tui/memory_panel.go` (+ `memory_panel_test.go`) built on
`panelBuilder`/`slashPanel`/`panelChrome`; do not reuse `memorySettingsPanel`.

- Fixed Actions region: add `tail []panelLine` to `slashPanel` and render it
  in `layout` after the scrolling body and before the hint (never scrolled,
  never windowed), and extend `panelHitsAt` so tail rows are hittable
  (`render.go:8511-8632`). Keep the change local to these two functions; other
  panels pass no tail and render exactly as before (`TestSlashPanelLayoutUnchangedWithoutTail`).
- Header: tabbed panel with `Project N` / `Global N` (visible file counts) via
  `panelChrome`; no title when tabs exist. Reset screen has no tabs and a
  single `Reset memories` heading, no duplicate title inside the body.
- Body list: memory files only — path, `[core]` badge, size, updated, preview;
  cursor `>` in the accent colour; ↑/↓ navigate; Enter opens the detail; Tab
  switches scope; Esc closes. Empty scope: `No memory files yet`. No feature
  switch row, no recall state, no token counts.
- Tail `Actions`: `New note` and `Reset memory` rows (only `New note` when the
  scope is empty); Enter/click opens the new-note form or the reset screen.
- Detail: path, scope, size, updated, numbered content lines; tail actions
  `Edit`, `Clear content` (core) or `Delete note` (note); Esc returns — no
  `Back`/`Go back` row; core rows never show delete; destructive confirmations
  default the cursor to the safe option.
- Editor (multiline): save on **Ctrl+S** and on Ctrl+Enter; Esc with unsaved
  changes shows an inline `Discard changes?` confirm (cursor on `Keep editing`),
  Esc with no changes goes back. Decode Ctrl+S by adding `rawKeyCtrlS` to the
  `rawKey` iota (`pkg/tui/overlays.go:5091`) and `case 0x13:` →
  `rawKeyCtrlS` in `readKeyWithMode`'s byte switch next to `case 0x03:`
  (`:5253`); do not touch `inputMultiline`'s existing callers.
- New note form: title + content; path comes from the shared service's
  `NewNoteRelPath` (never build a filename in TUI, never `os.WriteFile`);
  validation errors stay inline.
- Reset screen: `This project's memories`, `Global memory`, `Everything`;
  default cursor on `This project's memories`; Esc goes back; no `Go back` row;
  a scoped reset must not touch the other scope.
- Footer hints, lowercase/faint/single-spaced, exactly: list
  `↑/↓ to navigate enter to open tab to switch esc to close`; detail
  `↑/↓ to navigate enter to choose esc to go back`; editor
  `ctrl+s to save esc to go back`; reset
  `↑/↓ to navigate enter to confirm esc to go back`.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Memories|SlashPanel' -count=1 -v`
→ `TestSlashPanelLayoutUnchangedWithoutTail`, `TestSlashPanelTailIsFixedAndHittable`,
`TestMemoriesPanelTabsShowCountsWithoutTitle`, `TestMemoriesPanelListHasOnlyFilesAndTailHasActions`,
`TestMemoriesPanelEmptyScopeShowsOnlyNewNote`, `TestMemoriesPanelDetailCoreHasNoDelete`,
`TestMemoriesPanelEditorCtrlSSaves`, `TestMemoriesPanelEditorEscDirtyAsksBeforeDiscard`,
`TestMemoriesPanelNewNoteUsesSharedPath`, `TestMemoriesPanelResetDefaultsToProjectAndKeepsOtherScope`,
`TestMemoriesPanelHintsMatchPrototype` run and pass.

### Step 3: Wire the session service and reset behaviour

- Replace the memory part of the session interface `handleMemories` asserts
  (`commands.go:2489-2493`) with a `MemoryLibrary` interface backed by the
  shared service: scope list/read/write/delete, `NewNoteRelPath`, and
  `ResetMemories(ctx, scope string)` with `scope ∈ {"project","global","all"}`.
  Project scope roots at the current agent/workspace/project
  (`s.runner().ProjectKey`), global at the global root.
- `/memories` no longer reads or writes `features.memories` or the session
  memory mode: delete the "Enable memories?" branch (`commands.go:2498-2512`)
  and the `UpdateMemorySettings` calls in `handleMemories` (`:2523,2558`).
  Delete `MemorySettingsAction/Result/Selector`, `lineSelector.SelectMemorySettings`
  (`channels.go:739-760,978-1025`), `rawSelector`'s `memorySettingsPanel`
  (`overlays.go:6007-6045`) and `ChatSession.UpdateMemorySettings`
  (`chat_slash.go:1444-1470`) if no other caller remains; the switch keeps
  living only in `/config` (`config_panel_schema.go:314-318`, unchanged).
- Reset: `"project"` keeps today's project reset semantics, `"global"` clears
  only the global root (files via `memory.Clear` plus the store rows the
  existing path clears), `"all"` does both; never cross scopes.
- Migrate every caller and test you touch: `commands.go:2529,2535,2578` and
  `:2585` (`resetAllOption`) — all four `ResetMemories(ctx, bool)` calls →
  scope string; the raw-Select fallback loop `:2543-2596` loses its reset and
  enable rows; delete `rawSelector.SelectMemorySettings`
  (`overlays.go:6034-6100`) and `ChatSession.MemorySettings`
  (`chat_slash.go:1440-1443`) together with `UpdateMemorySettings`;
  `pkg/tui/run_test.go:1481-1500`
  (`fakeSession`), `pkg/tui/chat_surface_test.go:4584-4590` (signature) and
  `:5648-5724`, `pkg/tui/plan_drawer_test.go:3053-3105` (replace the
  `SelectMemorySettings` drivers with `TestMemoriesPanel*` cases).
- Notices and errors are human-readable; no tool or internal field names.

**Verify**: `grep -n "UpdateMemorySettings\|SelectMemorySettings\|MemorySettingsAction\|memorySettingsPanel" pkg/tui/*.go | grep -v _test`
→ no output; `grep -rn "ValidateArchiveRelPath\|ResolveWithinRoots\|ErrPathNotAllowed\|memoryHiddenEntry" pkg/tui --include=*.go | grep -v _test`
→ no output (TUI writes only through the service);
`grep -n "features" pkg/tui/config_panel_schema.go | grep -n memories` still
shows the `/config` switch; full affected Go tests + architecture pass.

## Test plan

- `pkg/memory/files_test.go`: safety (traversal, hidden, symlink, extension,
  size), CRUD, core protection, list/sort/page/search parity with the gateway
  fixtures, `NewNoteRelPath` vectors, malformed note-name rejection, atomic
  write preserving mode.
- `pkg/gateway`: every existing `TestMemories*` unchanged and passing through
  the service; one new test for the malformed note-name rejection.
- `pkg/tui/memory_panel_test.go`: layout/keys/mouse for tabs, list/tail
  separation, detail, editor, new note, reset scopes, hints; follow
  `config_panel_test.go` / `tabbed_picker_test.go` patterns.
- Optional real TUI smoke with an isolated home (record evidence in your
  report if run): `/memories` lists files, create/edit a note, clear a core
  file, reset project vs global; `/config` still shows the Memory switch.

## Done criteria

- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/gateway ./pkg/tui -run 'MemoryFile|Memories' -count=1 -v`
      lists and passes the named service, gateway and panel tests (not `no tests to run`).
- [ ] `grep -rln "forebrain-harness/pkg/tool" pkg/memory/*.go | grep -v _test` → no output;
      `go test ./pkg/architecture -count=1` → ok.
- [ ] `git diff 5a43e2ca -- pkg/gateway/memories_api_test.go | grep '^-[^-]'` → no output (no removed content lines).
- [ ] `grep -n "UpdateMemorySettings\|SelectMemorySettings\|MemorySettingsAction\|memorySettingsPanel" pkg/tui/*.go | grep -v _test`
      → no output; `grep -rn "ValidateArchiveRelPath\|ResolveWithinRoots\|ErrPathNotAllowed\|memoryHiddenEntry" pkg/tui --include=*.go | grep -v _test`
      → no output.
- [ ] `grep -n "This project's memories\|Global memory\|Everything" pkg/tui/memory_panel.go`
      → the three reset options exist; `TestMemoriesPanelResetDefaultsToProjectAndKeepsOtherScope`
      asserts the initial cursor and that global files survive a project reset.
- [ ] `grep -n "ctrl+s to save esc to go back\|↑/↓ to navigate enter to open tab to switch esc to close" pkg/tui/memory_panel.go`
      → hints present verbatim; `TestMemoriesPanelHintsMatchPrototype` passes.
- [ ] gofmt/vet/full affected tests/architecture pass; `git status --porcelain`
      lists only files in Scope.

## STOP conditions

- The service cannot be written against `pkg/home` alone (e.g. a gateway rule
  needs something only `pkg/tool` provides); report the exact helper — do not
  import `pkg/tool` into `pkg/memory` and do not create a new package.
- `slashPanel` cannot take a fixed tail without changing how existing panels
  lay out; report the layout/hit code you would have to alter.
- Keeping the gateway tests green would require changing an HTTP status,
  response shape or path rule other than the malformed-note-name rejection;
  plan 588 depends on them.
- Ctrl+S cannot be delivered in raw mode on the supported terminals (the byte
  never reaches the panel); report — do not silently change the hint.
- Existing callers of `ResetMemories(all bool)` outside the files named above
  exist and cannot be migrated without changing unrelated public semantics.

## Maintenance notes

- Future memory file rules change only in `pkg/memory/files.go`; gateway, TUI
  and the Web/VS Code management surfaces depend on it.
- Do not reintroduce the memory feature toggle into `/memories`; it lives in
  `/config` (`features.memories`).
- UI-created notes go to `extensions/ad_hoc/notes/` via `NewNoteRelPath`; plan
  588's Web/VS Code generator must produce identical names (shared test vectors).

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（minimax-m4 冷读）：BLOCKED，P587-01…10（1 BLOCKER：`pkg/memory` 不能 import `pkg/tool`；7 MAJOR：`-run` 假绿、Scope/drift 漏文件与第二套 `/memories` 实现、`slashPanel` 无固定尾部区、无 Ctrl+S 键路径、reset 归属与网关契约、调用方未枚举、TUI 校验判据空转；2 MINOR）。按发现重写计划。
- 第 2 轮（zhipuai/glm-5.3-flash 闭环复审）：P587-01…10 全部 CLOSED → APPROVE，附 7 条 MINOR（P587-11…17：Ctrl+S 解码位置、`git diff` 判据假红、调用方枚举补全、迁移需导出、`NewNoteRelPath` 缺 scope、slug 措辞、行号锚点）。已修订。
- 第 3 轮：P587-11…17 全部 CLOSED；新增 P587-18 MAJOR（`memoryFilePreviewRunes` 改名与"只增不删"判据冲突）→ 改为网关侧保留别名。第 4 轮：P587-18 CLOSED → **APPROVE**，可派发执行器。

## Implementation Status（2026-12-27，execute）

- 执行器 `zhipuai/glm-5.3-flash@max`，worktree `.worktrees/exec-587-memories-panel`，分支 `exec-587-memories-panel`，提交 `3ee5ca53`（主体，17 文件 +2759/−915）+ `d44731f2`（修订：面板点击按绘制窗口解析，2 文件 +168/−8），基线 `5a43e2ca`，全部在 Scope。
- 评审 **APPROVE**（一轮修订后；tech lead 在 worktree 亲跑）：gofmt 空；vet memory/gateway/tui 0；聚焦 `MemoryFile|Memories` 三包 ok（含 `TestMemoryFileService*`、网关 `TestMemories*`、`TestMemoriesPanel*` 13 项 + 修订新增 2 项）；全量 memory 4.7s / gateway 17.8s / tui 237.5s ok；六条 grep 判据 0 命中；网关测试只增不删（`grep '^-[^-]'` 空）；`./pkg/architecture` 仅基线预存 `max_tokens_test.go` 配对失败。执行器另做了真 TUI 冒烟（run-forebrain 假 provider、隔离 home）：`/memories` 列表/新建笔记落到 `extensions/ad_hoc/notes/2026-12-27T08-51-40-smoke-note.md`/详情/Tab 切换/重置三选项与默认光标/Esc 阶梯关闭，`/config` 的 Memory 开关仍在。
- 修订原因：首版 `placeClick` 用 `top=0` 重布局，滚轮滚动长列表后点击文件行会命中错误的行 → `d44731f2` 改为读取渲染器已绘制窗口的 `overlayScrollOffset`（无可信窗口时 follow 焦点、无焦点则拒绝主体命中），并用"一行窗口位移"区分尾部命中（位置稳定）与主体命中（随窗口移动），补 `TestMemoriesPanelClickAfterScrollResolvesVisibleRow`、`TestMemoriesPanelClickOnTailStaysExactWhenScrolled`（变异检查证明测试起作用）。
- 已接受偏差：① `pkg/memory` 新增 `writeMemoryFileAtomic(path, body, mode)`，与 `storage.go` 既有 `writeFileAtomic`（固定 0644）相近——收敛需改 Scope 外文件，**留作后续一行合并**；② 原子写用临时文件+rename，硬链接别名在覆盖后保留旧字节（旧网关为原地截断；无测试覆盖该差异）；③ `./MEMORY.md` 删除按隐藏首段路径拒绝而非核心拒绝（与旧网关字节行为一致）；④ Ctrl+C 在编辑器中沿 `inputMultiline` 先例直接丢弃，Esc 脏退出才询问；⑤ `memoryShortPath` 去掉文件名中的时间戳（原型只匹配根级 `notes/`）。
- 与 583 的并行重叠：两者都改 `pkg/tui/render.go`（587 在 `slashPanel.layout`/`panelHitsAt` :8511-8632，583 在 `FrameTool` 区）与 `pkg/tui/overlays.go`（583 仅审批标题表一项，587 删除 memorySettingsPanel 等）。**已于 2026-12-27 rebase 到 583 之上并 ff-only 落 dev（`0cdd053a`；重叠区自动合并，rebase 树上 gofmt/vet/build/六包全量全绿），worktree 与分支已删，未 push。**
