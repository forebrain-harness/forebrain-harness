# Plan 588: Web 现有记忆管理页补 New note，VS Code 用原生 Forebrain Settings 页管理记忆

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca -- frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts frontend/src/lib/api.ts frontend/src/lib/memoryNotePath.ts frontend/src/locales/index.ts editors/vscode/src/settingsSurface.ts editors/vscode/src/settingsSurface.test.ts editors/vscode/src/webviewRpc.ts editors/vscode/src/webviewRpc.test.ts editors/vscode/src/extension.ts editors/vscode/webview/src/transport.ts editors/vscode/webview/src/transport.test.ts editors/vscode/webview/src/App.vue editors/vscode/webview/src/App.test.ts editors/vscode/webview/src/components/settings`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none (uses the existing gateway memory HTTP API; the shared Go
  service extraction is plan 587, which keeps these endpoints' behaviour and
  response shapes stable). The composer `Manage memory` entry is wired by plan
  586; this plan delivers the page and the open path it calls.
- **Category**: feature / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

The confirmed management prototype (`plans/581-memories-panel-prototype.html`)
requires management surfaces to manage only the memory library, never session
recall state. Owner rulings:

- **Web**: reuse the existing memory pages (`MemoriesView.vue` global,
  `ProjectMemory.vue` project tab) and shared `MemoryFilesPanel.vue`; do not
  rewrite them into a new page. Add the missing `New note` entry. Keep existing
  table/toolbar/pager/confirm styles; edit/clear core, delete notes; reset per
  scope; no session recall state.
- **VS Code**: management page must reuse VS Code native configuration/settings
  UI/UX. Use the existing **Forebrain Settings** custom editor tab and
  `.fhs`/`settings.css` VS Code theme styles (same rail/search/rows/26px
  controls/2px radius/tokens), not a standalone webview page and not Web
  `.fb-*` table styles. It must support project/global scope, library facts
  only, new note, edit/clear core, delete note, per-scope reset; no project
  shows global only with an explanatory native info row; all dialogs/buttons are
  VS Code-native styled.
- Core files (`memory_summary.md`, `MEMORY.md`) can be edited or cleared but
  never deleted; notes can be edited/deleted; New note creates only notes.
- No middle-dot separators, no implementation details, no session recall state.

**Note directory (decided 2026-12-27, same as plan 587):** the library's only
note directory is `extensions/ad_hoc/notes` (`pkg/memory/backend.go:590`
`AdHocNotesDir`; pending-note injection reads only it, `pkg/memory/instruction.go:299`).
The prototype's `notes/<UTC>-<slug>.md` is treated as display shorthand: this
plan writes `extensions/ad_hoc/notes/<YYYY-MM-DDTHH-MM-SS>-<slug>.md`, the name
the library's `StampNoteFilename` produces (`backend.go:788-794`), with the slug
rules of `noteSlugProblem` (`:767-777`). The prototype's `ctrl+s`/`New note`
interaction is unchanged.

## Current state

All excerpts are verbatim from `5a43e2ca`.

- Web global page `frontend/src/views/MemoriesView.vue` (161 lines) and project
  tab `frontend/src/components/project/ProjectMemory.vue` (177) use
  `ListToolbar`, `MemoryFilesPanel`, `TablePager`, `ListNote`, `ConfirmDialog`;
  the project page has the no-scope state `memories.noProjectScope`
  (`ProjectMemory.vue:106` `hasScope`). Neither has a New note entry.
- `frontend/src/components/memory/MemoryFilesPanel.vue` (308) renders
  `DataTable` columns path/preview/created/updated/actions, core badge,
  `Pencil`/`Trash2`, `ForebrainModal xl` + `FileEditor`; the path column shows
  `row.path` verbatim.
- API client `frontend/src/lib/api.ts`:
  `memoryFilesPage(query: ListQuery)` (`:4101`, returns `{rows,total,page,pageSize}`),
  `memoryFileRead(scope, path, projectId?)` (`:4110`), `memoryFileWrite`,
  `memoryFilesDelete`, and **`resetMemories(body?: { scope?: 'session'|'all'|'global'|'project'; projectId?: string })`**
  (`:4069-4077`) — there is no `memoriesReset`. Callers: `MemoriesView.vue:149`,
  `ProjectMemory.vue:169`.
- Gateway (`pkg/gateway/memories_api.go`): `PUT /memories/file` creates a missing
  file whose extension is in the whitelist under containment (`:584-639`,
  test `memories_api_test.go:345-370` writes `notes/fresh.md`); core delete is
  refused (`:682-683`); reset scopes `session|all|global|project` (`:99-213`);
  list is server-paged with default 20 and **cap 50** (`:240`, `:473-476`) and
  supports the server-side keyword `q` (`memoryFileMatches` `:443-459`); a
  project without its own memory scope is a 400 (`:299-303`).
- VS Code host: `editors/vscode/src/settingsSurface.ts` (40 lines) —
  `SETTINGS_VIEW_TYPE='forebrain.settings'`, `SETTINGS_SCHEME`,
  `export type SettingsPage = 'models' | 'accounts'` (`:17`),
  `settingsUriText`, and `settingsPageOf` (`:26-29`):
  ```ts
  return uri.path === 'accounts' ? 'accounts' : 'models';
  ```
  `editors/vscode/src/extension.ts` opens the tab via `openSettingsTab(page)`
  (`:584-586`, registered `:665`) and pushes workspace frames to the settings
  tab (`:560-566` `pushWorkspaceTo`).
- VS Code host RPC `editors/vscode/src/webviewRpc.ts`:
  `export type SettingsTabPage = 'models' | 'accounts'` (`:35`),
  `openSettingsTab(page: SettingsTabPage)` (`:104`) and the silent downgrade
  `:528`:
  ```ts
  return this.deps.openSettingsTab(page === 'accounts' ? 'accounts' : 'models');
  ```
  Tests pin it: `webviewRpc.test.ts:323-335`.
- VS Code webview transport `editors/vscode/webview/src/transport.ts`:
  `openSettingsHandler: ((page: 'models' | 'accounts') => void)` (`:90`),
  `onOpenSettings(handler)` (`:112`), the downgrade on the incoming frame
  (`:167-169`):
  ```ts
  this.openSettingsHandler?.((raw as { page?: unknown }).page === 'accounts' ? 'accounts' : 'models')
  ```
  and `openSettingsTab(page: 'models' | 'accounts')` (`:428`); `transport.test.ts:330-332`
  pins the downgrade. `App.vue:461`:
  `const settingsTabPage = ref<'models' | 'accounts' | null>(null)` (`App.test.ts:1077`).
- Settings webview: `SettingsWorkbench.vue` (93 lines) draws `.fhs` `.wide`
  with rail items and mounts `SettingsPages.vue`; its props are only
  `page: 'models'|'accounts'|'suggestions'`, `settingsCount`, `onOpenNative`
  (`:64-74`); `SettingsPages.vue` (210) props `variant`, `onOpenTab`,
  `initialPage` (`:69-80`) and `defineExpose({ openModels, openSuggestions })`
  (`:210`). `SettingsWorkbench.test.ts:37-54` asserts **exactly three** rail
  items in order (模型管理, 扩展设置, 下一步推荐). `settings.css` (791) is
  token-based (`:353` `border: 1px solid var(--vscode-menu-border, #454545)`).
- Project state exists in the webview (`App.vue:570-581` `projects`/`target`;
  `:653-663` `bindWorkspaceTarget` → `loadProjects`/`targetFromProject`) but no
  prop carries it into the settings pages. The webview aliases `@` to
  `frontend/src` (`vite.config.ts`), so `forebrainApi` and its memory
  endpoints are available in the settings tab; the host RPC only checks the
  `/api/` prefix (`webviewRpc.ts:330-333`).

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Web typecheck/tests/build | `cd frontend && pnpm typecheck && pnpm test && pnpm build` | all pass |
| Web focused | `cd frontend && pnpm typecheck && pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/memory/MemoryFilesPanel.test.ts src/components/memory/NewNoteDialog.test.ts src/lib/memoryNotePath.test.ts` | exit 0 |
| VS Code extension | `cd editors/vscode && pnpm typecheck && pnpm test` | exit 0 |
| VS Code webview | `cd editors/vscode/webview && pnpm typecheck && pnpm test && pnpm build` | all pass |
| Webview focused | `cd editors/vscode/webview && pnpm exec vitest run src/transport.test.ts src/App.test.ts src/components/settings/SettingsWorkbench.test.ts src/components/settings/MemoriesSettingsPage.test.ts` | exit 0 |
| Go safety regression | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'Memories' -count=1` | ok (no Go file changes expected) |

## Scope

**In scope**:
- `frontend/src/views/MemoriesView.vue`, `frontend/src/components/project/ProjectMemory.vue`,
  new shared `frontend/src/components/memory/NewNoteDialog.vue` (+
  tests); new `frontend/src/lib/memoryNotePath.ts` (+ test);
  `frontend/src/lib/api.ts` only to add the `resetMemories` return type if
  needed; `frontend/src/locales/index.ts`. `MemoryFilesPanel.vue` is **not**
  modified (it stays the table/editor the pages embed).
- VS Code host: `editors/vscode/src/settingsSurface.ts` (+ test),
  `editors/vscode/src/webviewRpc.ts` (+ test), `editors/vscode/src/extension.ts`
  (page enum/URI/open-tab switch as needed) and its tests
- VS Code webview: `editors/vscode/webview/src/transport.ts` (+ test),
  `editors/vscode/webview/src/App.vue` (+ test) for the settings page type,
  project props and the `openSettings` handler, the settings components
  `SettingsWorkbench.vue`, `SettingsPages.vue`, new `MemoriesSettingsPage.vue`
  (+ tests), `settings.css` only for a missing native class
- All copy (Web and VS Code webview) lives in `frontend/src/locales/index.ts`:
  the webview reads `@/locales` through the `@` → `frontend/src` alias and has
  no locale source of its own

**Out of scope**:
- `pkg/gateway/memories_api.go` and any Go file (plan 587); do not change file
  rules. If a missing server capability is found, STOP and report rather than
  adding a duplicate handler.
- `editors/vscode/webview/src/components/ComposerBar.vue` — the `Manage memory`
  chip event is plan 586's; this plan only provides the page and the
  `openSettingsTab('memory')` path it calls.
- TUI `/memories` (plan 587); read-only recall chip/popover (plans 585/586);
  session recall state in management pages.

## Steps

### Step 1: Add New note to the existing Web memory pages

- Add a `New note` button to the existing `ListToolbar` in `MemoriesView.vue`
  and `ProjectMemory.vue` (existing `.forebrain-btn`/`forebrain-btn-primary`
  styles; disabled while busy; hidden on the project page's no-scope state).
- New shared `frontend/src/components/memory/NewNoteDialog.vue`: a
  `ForebrainModal` with Title + Content fields using existing `.forebrain-btn`
  styles; it emits `{ title, content }` and never offers creating core files;
  Escape/close returns safely to the form state.
- New `frontend/src/lib/memoryNotePath.ts`:
  `memoryNotePath(title: string, now: Date, exists: (path: string) => boolean): string`
  — lower-case the title; every run of characters outside `[a-z0-9]` becomes one
  `-`; trim leading/trailing `-`; truncate the slug to 80 bytes (the library's
  `noteSlugProblem` limit, `pkg/memory/backend.go:767-777`) trimming any
  trailing `-`; empty result → `note`; path =
  `extensions/ad_hoc/notes/<YYYY-MM-DDTHH-MM-SS>-<slug>.md` with the UTC stamp
  `now.toISOString().slice(0,19).replace(/:/g,'-')`; on collision append `-2`,
  `-3`, … before `.md`, shrinking the slug so the stem's slug part stays
  ≤ 80 bytes. `exists` is implemented with
  `forebrainApi.memoryFileRead(scope, path, projectId)` — a 404 means the path
  is free; never pass a constant `false`. Test vectors (identical to plan
  587's Go test): `Deploy freeze` → `deploy-freeze`; `Queue & drain!` →
  `queue-drain`; `部署冻结` → `note`; `A/B` → `a-b`; a 100-character ASCII
  title → an 80-byte slug ending without `-`; a stamp never contains `:` or `.`.
- Both pages write with the existing
  `forebrainApi.memoryFileWrite(scope, path, content, projectId)` (project page
  passes `projectId`), then refresh the table and show the existing notice/error
  style. No path input is exposed to the user.
- Existing edit/clear/delete/reset behaviour is untouched; deleting a core
  file never appears; clearing core content stays allowed; no recall state.

**Verify**: `pnpm exec vitest run src/lib/memoryNotePath.test.ts src/components/memory/NewNoteDialog.test.ts src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts src/components/memory/MemoryFilesPanel.test.ts`
→ new cases: `memoryNotePath` vectors; New note writes to
`extensions/ad_hoc/notes/<stamp>-<slug>.md` with the right scope/projectId;
cancel writes nothing; the project no-scope state hides the button;
`MemoryFilesPanel.test.ts` unchanged and green; `pnpm typecheck`.

### Step 2: Extend the VS Code Forebrain Settings surface for Memories (host → webview, full chain)

- `editors/vscode/src/settingsSurface.ts`: widen `SettingsPage` to
  `'models' | 'accounts' | 'memory'`; make `settingsPageOf` pass each known page
  through (unknown → `'models'`); `settingsUriText` unchanged.
- `editors/vscode/src/webviewRpc.ts`: widen `SettingsTabPage` to include
  `'memory'`; replace the downgrade at `:528` with a known-page pass-through
  (`settingsPageOf`-equivalent) so `'memory'` reaches `openSettingsTab`.
- `editors/vscode/src/extension.ts`: include `'memory'` in any open-tab switch
  that enumerates pages; the settings tab already receives workspace frames
  (`:560-566`) — keep that.
- `editors/vscode/webview/src/transport.ts`: widen the handler type (`:90`,
  `:112`, `:428`) to `'models' | 'accounts' | 'suggestions' | 'memory'` and
  replace the downgrade at `:169` with a known-page pass-through (unknown →
  `'models'`). Update `transport.test.ts:330-332` to assert `'memory'` passes
  and unknown still falls back.
- `editors/vscode/webview/src/App.vue`: widen `settingsTabPage` (`:461`);
  pass the project down — `projectId = target?.projectId` and a
  `hasProjectScope` flag derived the same way `ProjectMemory.vue:106` does — as
  props to `SettingsWorkbench`; handle the incoming `openSettings` frame with
  `'memory'` by setting `settingsTabPage`.
- `SettingsWorkbench.vue`: add the rail item `Memories` (reuse `.rail-item`,
  `aria-current`) **after 扩展设置 and before 下一步推荐** (the component's own
  comment keeps 下一步推荐 last); widen the `page` prop union; pass
  `projectId`/`hasProjectScope` to `SettingsPages`.
- `SettingsPages.vue`: widen `initialPage`; render `MemoriesSettingsPage` for
  `'memory'`; add `openMemories` to `defineExpose`.
- Update `SettingsWorkbench.test.ts:37-54` deliberately: four rail items, order
  模型管理 / 扩展设置 / 记忆管理 / 下一步推荐, `aria-current` on the active one.

**Verify** (the component-mount test alone is not enough — the old downgrade
made `page='memory'` green while the real chain never delivered it):
`cd editors/vscode && pnpm typecheck && pnpm test` (the host package has no
vitest: `pretest` compiles `build.mjs --test` and `test` runs
`node --test 'dist-test/*.test.js'`) → the output lists the new passing cases
in `settingsSurface.test.ts` (`settingsPageOf` returns `'memory'`) and
`webviewRpc.test.ts` (`handleRpc(n, 'openSettingsTab', { page: 'memory' })`
calls `deps.openSettingsTab('memory')`);
`cd editors/vscode/webview && pnpm exec vitest run src/transport.test.ts src/App.test.ts src/components/settings/SettingsWorkbench.test.ts`
→ `onHostMessage({ type: 'openSettings', page: 'memory' })` delivers `'memory'`
to the `onOpenSettings` handler; `App` sets `settingsTabPage='memory'`; the rail
has four items in the stated order; `pnpm typecheck && pnpm test && pnpm build`
for extension and webview.

### Step 3: Implement the native VS Code Memories settings page

Create `MemoriesSettingsPage.vue` using only `.fhs` classes/tokens from
`settings.css` (no Web `.fb-*` styling; colours through
`var(--vscode-*)` with the file's existing fallbacks, e.g.
`var(--vscode-menu-border, #454545)` — never a bare hex).

- Header: `.wide-head` with the native 26px search input (server-side `q`) and
  native scope tabs `Project memory` / `Global memory` (underline/focus token
  style); `.page-actions` with native `.btn` controls `New note` and `Reset all`
  (danger text token on reset).
- Scope: `projectId` prop selects project scope; when `hasProjectScope` is false
  the project tab is hidden/disabled and a native `.fhs` info row says only
  global memory is shown (reuse the Web copy key `memories.noProjectScope` in
  both languages); never mix project and global data.
- List: native `.fhs` rows under `.group` `Memory files` + total; each row shows
  path (mono), `Core` `.tag tag-plain`, preview, Updated + size; hover
  `--vscode-list-hoverBackground`, 26px/22px icon buttons, blue focus token.
  **Paging:** the list endpoint caps a page at 50 rows (`memoryListMaxPage`)
  while a real project holds hundreds of files — request `pageSize: 50`, show
  `total`, and page with a native pager or a `Load more` row until `total` is
  reached; search always goes to the server (`q`), never filters only the
  loaded page.
- Actions (all native `.fhs` dialogs with VS Code tokens, radius 4, 26px
  buttons):
  - Row click/eye opens a viewer/editor with a Markdown textarea; Save is
    disabled until modified; a core row offers `Clear content` (never delete);
    a note offers `Delete this file`.
  - `New note` dialog (Title + Content) computes the path with the same rule
    as Step 1 (port `memoryNotePath` into the webview, or import it via the
    `@` alias) and writes via `forebrainApi.memoryFileWrite` in the selected
    scope; no core creation.
  - `Reset all` opens a confirmation that names the selected scope only;
    **default focus on Cancel**; confirm calls
    `forebrainApi.resetMemories({ scope: 'global' })` or
    `forebrainApi.resetMemories({ scope: 'project', projectId })`; show an
    inline notice.
- Use the existing `forebrainApi` memory endpoints with the same
  scope/projectId shape the Web pages pass to `memoryFilesPage`; loading,
  error and empty copy plain and minimal; no recall or token UI.

**Verify**: `pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts`
→ cases: project/global scope switching; no-project info row; core row has no
delete control (`core: true` fixtures); edit/Save-disabled-until-modified/clear;
new note creates the Step-1 path in the selected scope; reset confirmation
starts with focus on Cancel and calls `resetMemories` with the selected scope
only; a 120-row fixture paged at 50 shows `total` and loads the next page;
search sends `q`; every colour assertion checks a `var(--vscode-` token;
`pnpm typecheck && pnpm test && pnpm build`.

### Step 4: Localization and copy cleanup

- Add English/Chinese strings for every new copy in `frontend/src/locales/index.ts`
  only (the webview reads it through `@/locales`); no middle dots, no
  `Read only`, no internal field/tool names.
- No leftover recall-measurement controls in the Web modal or the VS Code page.

**Verify**: `grep -rn "·" frontend/src/components/memory/NewNoteDialog.vue frontend/src/lib/memoryNotePath.ts editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`
→ no output; `grep -rn "Read only\|report_memory_citations\|line_start\|rollout_ids" <same three files>`
→ no output; frontend and webview tests/build pass.

## Test plan

- Frontend: `memoryNotePath.test.ts`, `NewNoteDialog.test.ts`, New note flow in
  `MemoriesView.test.ts` / `ProjectMemory.test.ts`; `MemoryFilesPanel.test.ts`
  as the unchanged regression.
- VS Code extension: `settingsSurface.test.ts`, `webviewRpc.test.ts` for the
  `'memory'` page end to end on the host side.
- VS Code webview: `transport.test.ts`, `App.test.ts`, `SettingsWorkbench.test.ts`
  (four rail items), `MemoriesSettingsPage.test.ts` (scope, no-project,
  paging, CRUD/core rules, reset focus, token-only colours).
- Run every command in the table; if a real VS Code harness exists, verify
  opening Forebrain Settings on the memory tab and record it; otherwise the
  unit-test evidence above is the record.

## Done criteria

- [ ] `cd frontend && pnpm exec vitest run src/lib/memoryNotePath.test.ts ...` passes the
      shared vectors; `grep -n "extensions/ad_hoc/notes/" frontend/src/lib/memoryNotePath.ts`
      → present; no test asserts a top-level `notes/` path.
- [ ] `cd editors/vscode && pnpm typecheck && pnpm test` passes and its output lists the
      new `settingsPageOf('…memory')` and `openSettingsTab('memory')` cases;
      `grep -n "=== 'accounts' ? 'accounts' : 'models'" editors/vscode/src/settingsSurface.ts editors/vscode/src/webviewRpc.ts editors/vscode/webview/src/transport.ts`
      → no output.
- [ ] `cd editors/vscode/webview && pnpm exec vitest run src/transport.test.ts src/App.test.ts src/components/settings/SettingsWorkbench.test.ts src/components/settings/MemoriesSettingsPage.test.ts`
      passes: `'memory'` delivered through `onOpenSettings`, four rail items in
      order, scope/no-project/paging/core/reset-focus cases green.
- [ ] `grep -rn "memoriesReset" frontend/src editors/vscode/webview/src` → no output;
      `grep -rn "resetMemories" frontend/src/components/memory frontend/src/views/MemoriesView.vue frontend/src/components/project/ProjectMemory.vue editors/vscode/webview/src/components/settings`
      → the reset calls use `resetMemories`.
- [ ] `grep -n "#454545" editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`
      → either no output or only inside `var(--vscode-menu-border, #454545)`.
- [ ] Step 4 greps clean; frontend + extension + webview typecheck/tests/build pass;
      `git status --porcelain` lists only files in Scope; no Go file changed.

## STOP conditions

- The gateway memory endpoint cannot create a scoped note at
  `extensions/ad_hoc/notes/<YYYY-MM-DDTHH-MM-SS>-<slug>.md` (rejects the path,
  projectId or extension) and would require a backend change; stop and report
  the exact failing request so plan 587 can address it.
- Adding the memory page requires changing the settings URI scheme or a
  transport message in a way that breaks the existing `models`/`accounts`/
  `suggestions` tabs; report and stop.
- The settings webview cannot obtain the current project id through existing
  App state (`target`/`projects`) without a host protocol change; report and stop.
- A paging or search need cannot be met with the existing list endpoint
  (`page`, `page_size` ≤ 50, `q`, `total`) without a backend change.

## Maintenance notes

- Reuse the existing Web memory pages and the VS Code `.fhs` settings
  components; do not fork a second memory table style or a separate webview.
- Plan 587 extracts the shared Go memory file service; the HTTP response
  shapes this plan consumes must stay stable. Its `NewNoteRelPath` and this
  plan's `memoryNotePath` share test vectors — change both together.
- Plan 586 wires the composer `Manage memory` link to `transport.openSettingsTab('memory')`;
  this plan owns the page and the widened open path.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（minimax-m4 冷读）：REVISE，P588-01…12（1 BLOCKER：设置页枚举六处钉死且两处运行期静默降级；6 MAJOR：`memoriesReset` 不存在、列表封顶 50 行、笔记文件名未定义、项目 id 无通道、`Manage memory` 事件归属、判据非机械；5 MINOR）。按发现重写计划。
- 第 2 轮（zhipuai/glm-5.3-flash 闭环复审）：P588-01…12 全部 CLOSED；新增 P588-13…17（扩展宿主无 vitest、slug 缺 80 字节上限且规则与向量矛盾、不存在的 webview locales 路径、降级 grep 漏 `settingsSurface.ts`、`exists` 探测未定义）。已修订。
- 第 3 轮（同一 glm 评审员）：P588-13…17 全部 CLOSED，无新发现 → **APPROVE**，可派发执行器。

## Implementation Status（2026-12-27，execute）

- 执行器 `zhipuai/glm-5.3-flash@max`，worktree `.worktrees/exec-588-memory-management`，分支 `exec-588-memory-management`，提交 `61b95ee0`（基线 `5a43e2ca`，23 文件 +1515/−41，全部在 Scope，无 Go 文件改动）。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑）：前端 typecheck + 聚焦 5 文件 31 用例 + 全量 221 文件/2127 用例 + build ✓；扩展宿主 typecheck + 189 用例（188 过、1 既有 skip）+ `node build.mjs` ✓；webview typecheck + 聚焦 4 文件 89 用例 + 全量 14 文件/227 用例 + build ✓；Go 安全回归 `./pkg/gateway -run Memories` ok；Step 4 两条 grep 零命中；降级字面量、`memoriesReset`、裸 `#454545` 零命中；提交信息含 `Executed-by: zhipuai/glm-5.3-flash@max`。
- 已接受偏差：① `memoryNotePath` 保留计划的同步签名，页面改用同一候选生成器的异步驱动 `nextFreeNotePath`（`memoryFileRead` 的 404 探测是异步的，不重复规则）；② 扩展宿主无 pnpm lockfile，用 `npm ci` 安装；③ `settings.css` 仅新增 `.scopetabs/.scopetab`、`.btn-danger-text`、`.fhs .mono`，颜色全走 `var(--vscode-*)`；④ `ProjectMemory.test.ts` 的 teleport stub 改为 `InlineTeleport`（与 `MemoriesView.test.ts` 一致），既有断言未动；⑤ `extension.ts` 无需改动（没有枚举页面的 switch）。
- 未做：真实 VS Code 打开设置页记忆标签（本机无 harness），以单测证据为记录。**已于 2026-12-27 rebase 到 587 之上并 ff-only 落 dev（`a39700d7`；rebase 树上前端/webview/宿主全量与 build 全绿），worktree 与分支已删，未 push。**
