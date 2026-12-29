# Plan 612: Web `ProjectMemory` 项目路由切换后列表、选中与写操作同步到新项目

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环 APPROVE；CR612-03 focused 复核 CLOSED)

> **Executor instructions**: 按步骤顺序执行，每步跑 Verify 命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时立刻停下报告（附完整输出），不要即兴发挥、不要顺手改相邻文件。
> **不要改 `plans/README.md` 与本计划文件**（由 reviewer 维护状态）。提交、DCO 与 footer 见 `## Git workflow`。
>
> **Drift check (run first)**:
> - `git status --porcelain -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts`：执行开始时只允许为空（若有改动先报告，不要覆盖别人的编辑）。
> - 对照下方 `Current state` 的逐段摘录：`ProjectMemory.vue` 里 `const { rows, total, page, pageSize, q, sort, order, loading, error, reload } = useServerList<MemoryFileRecord>(fetchFiles, {` 那一行、`filters: { scope: 'project', projectId: props.projectId },` 那一行、`watch(hasScope, …)` 块、模板里 `<MemoryFilesPanel` 起始标签到 `:project-id="projectId"` 那几行（当前**没有** `:key`），以及 `ProjectMemory.test.ts` 的 `mountTab` 与文件末尾 `cancels the New note dialog without writing anything` 用例的结尾三行。行号随后续改动只作参考；**内容摘录对不上 → STOP 1**。
> - 本计划 Depends on none；同批兄弟计划 613（`MemoryFilesPanel.vue` / `MemoryFilesPanel.test.ts`）与后续计划 621（改本文件的 `createNote` 与 `ProjectMemory.test.ts`）在本计划执行时都**尚未**合入，工作树里这些文件就是 `Current state` 的样子。本计划不依赖 613：`MemoryFilesPanel.vue` 是否已有 `projectId` watch 都不影响本计划（编辑器关闭由本计划在 `ProjectMemory.vue` 的 `<MemoryFilesPanel :key="projectId">` 自己闭环）。

## Status

- **Priority**: P0
- **Effort**: S
- **Risk**: LOW（只改一个项目页签组件的列表过滤、状态重置与 `<MemoryFilesPanel>` 上的一处 `:key="projectId"` 重挂载，复用共享列表 composable 既有的 filters watch 与 Vue 的 key 重挂载语义；不改 `MemoryFilesPanel.vue`；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug（发现编号 **F34**：Web `ProjectMemory` 项目路由切换不同步）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本批已定死的契约，执行器照做，不要另选方案）

1. **单一修法**：**不改** `frontend/src/composables/useServerList.ts`。它的 `watch(filters, …, { deep: true })` 已经在 filters ref 被赋值新对象时自动 `firstPage()` + 一次 `load()`；`ProjectMemory.vue` 只需把 `filters` 从 `useServerList` 返回值里解构出来，并在 `props.projectId` 变化时赋新对象即可——**不许**在 watch 里再手动改 `page` 或手动 `reload()`（会与 filters watch 重复发请求）。
2. 路由切到另一个项目时，除同步 `filters` 外，清空这五项页面状态：`selected`（新的空 `Set`）、`notice`、`pageError`、`confirmReset`、`newNoteOpen`（避免上一个项目的选择/确认框/新笔记弹窗跟到新项目上提交）。
3. **不重置搜索词 `q`**（搜索框是用户输入，不随路由清空）；其它状态（`sort`/`order`/`pageSize`）也不动。
4. **保持 `createNote` 与 `<NewNoteDialog>` 标签原样不动**：后续计划 621 依赖本计划并会改 `createNote`（`NewNoteDialog` 的 `creating`/`error`）。本计划的改动只落在 `useServerList` 解构行、`hasScope` watch 之后新增的 props watch，以及模板里 `<MemoryFilesPanel` 起始标签上的 `:key="projectId"` 一行。
5. `MemoryFilesPanel.vue` 属于计划 613，本计划**不改它**；`MemoriesView.vue` 与本计划无关，只做只读回归。
6. 切到的项目没有 `projectKey` 时，`hasScope` 变 false，模板照旧只显示 `memories.noProjectScope` 提示；`filters` 仍然同步为新 `projectId`（保证之后切到一个有 key 的项目时 filters 不会还停在更早的项目上）。这一过渡会向新 `projectId` 发一次列表请求（模板已隐藏结果，`useServerList` 的 `latest` 序号守卫也不会让旧答案串页），本批接受这一条代价，不为其增加额外状态。
7. **放行 `<MemoryFilesPanel>` 上的一处模板改动 `:key="projectId"`**（第 1 轮评审 CR612-01 定死的闭环）：`MemoryFilesPanel.vue` 的编辑器状态 `editing` 是面板内部 ref，只有该组件卸载才会清零；`ProjectMemory.vue` 的 `<MemoryFilesPanel>` 目前没有 `:key`，路由切到 B 后 A 文件仍开在编辑器里，在 B 的标题下点编辑器里的删除/保存会用实时 `props.projectId`（B）去动 A 的路径。本计划**只**在 `ProjectMemory.vue` 模板的 `<MemoryFilesPanel` 起始标签上加 `:key="projectId"`——`projectId` 变化即重挂载面板、关闭旧项目的编辑器并丢弃其内部草稿/错误状态；**不改** `MemoryFilesPanel.vue`，也**不依赖** 613 将来可能加的 `projectId` watch（612 单独先合入时这条闭合同样成立）。测试必须真实挂载面板并断言「切项目后旧编辑器关闭」（见 Step 1 第 4 个新用例）。

## Why this matters

项目空间的记忆页签在 `/projects/:id/memory` 之间切换时（例如从一个项目页面的记忆页签跳/返回到另一个项目的记忆页签），组件实例被路由复用。今天列表仍按**上一个项目**拉取与渲染，但页面工具栏、弹窗与所有写操作都读**当前路由**的项目：用户在新项目标题下看到另一个项目的记忆行，点「编辑」打开的其实是旧项目的路径、却按新项目读写，点「删除所选」「重置全部」「新建笔记」会把旧项目的路径记到新项目名下；而且旧项目开着的编辑器在切换项目后仍然留在屏幕上，在 B 的标题下点编辑器里的删除/保存同样会把 A 的路径按 B 执行。修好后切换项目即重新从第 1 页列出新项目的文件，旧项目的选中项、弹窗与编辑器一律丢弃，列表与写操作永远指向同一项目。

## Root cause and evidence

发现编号 **F34**（Web `ProjectMemory` 项目路由切换不同步）。逐环因果链（行号为基线 `7d193fea`）：

1. **触发**：路由参数 `id` 从 A 变成 B。`frontend/src/views/ProjectDetailView.vue` 的 `<RouterView v-else :project="project" :project-id="projectId" @saved="load()" />`（`:22`）按同名路由记录复用子组件实例；`projectId = computed(() => String(route.params.id ?? ''))`（`:42`）立即变成 B，而 `project` ref（`:43`）要等 `project.value = await forebrainApi.projectGet(projectId.value)`（`:119`）返回后才替换。A、B 都有 `projectKey` 时，`ProjectMemory` 的 `hasScope = computed(() => Boolean(props.project?.projectKey))`（`:119`）一直为 `true`，前后不变。
2. **中间函数**：`ProjectMemory.vue:138-143` 把普通对象 `filters: { scope: 'project', projectId: props.projectId }` 传给 `useServerList`；`useServerList.ts:65` 只做一次浅拷贝 `const filters = ref<Record<string, unknown>>({ ...(options.filters ?? {}) })`。组件里唯一会刷新列表的 watch 是 `ProjectMemory.vue:152-158` 的 `watch(hasScope, (ready) => { if (ready) void reload() }, { immediate: true })`——A→B 两个都有 key 时 `hasScope` 恒 `true`，watch 不触发，`filters.value.projectId` 永远停在 A。
3. **症状**：列表拿 A 的 `projectId` 拉取并渲染 A 的行；而同一份模板与脚本里传给 `MemoryFilesPanel` 的是 `:project-id="projectId"`（`:58`，实时 B），写操作 `deleteSelected`（`:166`）、`resetAll`（`:184`）、`pathTaken`（`:197`）、`createNote`（`:211`）以及面板内 `memoryFileRead/Write/Delete` 读的都是实时 `props.projectId`（B）。于是 B 页面标题下显示 A 的行，删除/保存/新建会把 A 的路径在 B 上执行。
4. **编辑器跨项目残留（CR612-01）**：`frontend/src/components/memory/MemoryFilesPanel.vue` 的 `const editing = ref<MemoryFileRecord | null>(null)`（`:157`）只由面板自己的 `openEditor`/`closeEditor`/`saveEditor`/`deleteFromEditor` 改，模板用 `<ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">`（`:67`）画编辑器；`ProjectMemory.vue:55-67` 给 `<MemoryFilesPanel>` 传实时 `:project-id="projectId"`（B），却**没有 `:key`**，所以 `projectId` 变化时 Vue 复用同一个面板实例，`editing` 仍指向 A 的文件。评审探针在只有 filters/props watch 的 612-only 绿树上复现：A 行点「编辑」打开编辑器 → `setProps({ projectId: 'prj_B' })` → 编辑器仍开着，点 `[data-testid="memories-editor-delete"]` 实际调用了 `memoryFilesDelete('project', ['notes/A-note.md'], 'prj_B')`——A 的路径被按 B 的 `projectId` 删。这条不靠 613（613 也会给 `MemoryFilesPanel` 加 `projectId` watch，但 613 同样 `Depends on: none`，612 可能单独先落地），本计划在 `ProjectMemory.vue` 的 `<MemoryFilesPanel>` 上加 `:key="projectId"` 让面板随项目重挂载、`editing` 随卸载清零。
5. **复现（实跑，见评审记录）**：在基线树只打上 Step 1 的测试补丁（`prj_A` 挂载 → 切到 `projectId: 'prj_B'` → `project` 换成 B），`replay.py --upto-block 2` 后跑该测试文件实测 `Tests  3 failed | 6 passed (9)`：`follows the route to another project instead of listing the first one under the new one` 在 `expect(wrapper.findAll('[data-memory-file]')…).toEqual(['notes/B-note.md'])` 上失败（`AssertionError: expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`，列表仍是 A 的行且 `memoryFilesPage` 从未按 `prj_B` 调用）；`acts the bulk delete and the reset on the project the route moved to` 在 B 上检查 `project-memories-delete-selected` 应为 disabled 时失败（`AssertionError: expected undefined to be defined`）——A 上勾选的选中项跟着按钮带到了 B，点了就会用实时 `props.projectId`（B）去删 `notes/A-note.md`；`closes the editor of the old project when the route moves to another project` 在切到 B 后检查 `memories-editor` 应不存在时失败（`AssertionError: expected true to be false // Object.is equality`）——A 的编辑器窗口仍挂在 B 下。排除的其它解释：非 `useServerList` 的 `page` watch 引起（红线里根本没发第二次请求）；非 `hasScope` 值变化（A、B 都有 key，`true→true`）；编辑器残留不是数据/列表问题而是 `MemoryFilesPanel` 内部 `editing` 状态在实例复用时保留（因为 `<MemoryFilesPanel>` 无 `:key`，`projectId` prop 更新不会重启该组件）。

## Current state

以下均为基线 `7d193fea` 实读（本计划只改两个文件）。

### `frontend/src/components/project/ProjectMemory.vue`（项目空间的记忆页签）

- 列表状态与过滤对象（`:138-143`，本计划 Block 3 的 Find）：

```ts
const { rows, total, page, pageSize, q, sort, order, loading, error, reload } = useServerList<MemoryFileRecord>(fetchFiles, {
  pageSize: 10,
  sort: 'updated',
  order: 'desc',
  filters: { scope: 'project', projectId: props.projectId },
})
```

- 唯一的刷新 watch（`:151-158`，本计划 Block 4 的 Find）：

```ts
// The listing is only asked once the project is known to have a scope.
watch(
  hasScope,
  (ready) => {
    if (ready) void reload()
  },
  { immediate: true },
)
```

- 模板里的面板标签（`:55-67`，当前**没有** `:key`；Block 5 的 Find 取开头两行 `<MemoryFilesPanel` / `v-model:selected="selected"`，Replace 在 `<MemoryFilesPanel` 之后插入一行 `:key="projectId"`）：

```vue
      <MemoryFilesPanel
        v-model:selected="selected"
        scope="project"
        :project-id="projectId"
        :rows="rows"
        :loading="loading"
        :sort="sort"
        :order="order"
        @sort="sortBy"
        @reload="reload"
        @notice="notice = $event"
        @error="pageError = $event"
      />
```

- 写操作与面板都用实时 `props.projectId`（只读摘录，**不改**）：
  `const res = await forebrainApi.memoryFilesDelete('project', paths, props.projectId)`（`:166`）、
  `await forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })`（`:184`）、
  `await forebrainApi.memoryFileRead('project', path, props.projectId)`（`:197`）、
  `await forebrainApi.memoryFileWrite('project', path, input.content, props.projectId)`（`:211`）、
  `:project-id="projectId"`（`:58`）。
- 页面状态 ref：`selected`（`new Set<string>()`）、`notice`、`pageError`、`deleting`、`confirmReset`、`newNoteOpen`、`creating`（`:121-127`）；`hasScope`（`:119`）；`watch` 已在 `:88` 从 `vue` 导入；`setProps` 用的 props 为 `defineProps<{ project: ProjectRecord | null; projectId: string }>()`（`:115`）。

### `frontend/src/components/memory/MemoryFilesPanel.vue`（计划 613 负责，**只读参考，本计划不改**）

- 编辑器状态（`:156-167`）：

```ts
const saving = ref(false)
const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
// The editor stays read-only until the file's current bytes arrive: editing
// into a stale draft would silently save the old content over the user's.
const loadingEditor = ref(false)
const editorError = ref('')
// True once the open file differs from the bytes it was loaded with; saving is
// refused otherwise, so an untouched file is never rewritten.
const dirty = ref(false)
// Remounting the editor re-baselines it for each newly opened file.
const editorKey = ref(0)
```

- 编辑器只由面板自己的 `openEditor(file)`（`:226-241`，第一行 `editing.value = file`，然后 `await forebrainApi.memoryFileRead(props.scope, file.path, props.projectId)`）打开、`closeEditor()`（`:243-245`，`editing.value = null`）关闭；模板 `:67` `<ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">`，`:71` `<div data-testid="memories-editor">`，`:87` 删除按钮 `data-testid="memories-editor-delete"`。
- 行操作按钮的 testid 是 `:data-testid="`memories-edit-${row.path}`"`（`:49`，`RowAction` 把透传 listener 与 `data-testid` 落在自己的 `<button>` 上）与 `:data-testid="`memories-delete-${row.path}`"`（`:58`）。
- 结论：`editing` 是面板实例内部状态，只有该组件卸载（或其自身 `closeEditor`/保存/删除收尾）才会清零；`ProjectMemory.vue` 的 `<MemoryFilesPanel>` 没有 `:key`，所以 `projectId` 变化不会让它重置——这是 CR612-01 的直接原因，也是修法选 `:key="projectId"` 而不动 `MemoryFilesPanel.vue` 的原因。

### `frontend/src/composables/useServerList.ts`（共享列表 composable，**只读不改**）

- `const filters = ref<Record<string, unknown>>({ ...(options.filters ?? {}) })`（`:65`）：只拷贝一次；对 `filters.value` **赋值新对象**（或改内部字段）会触发下面的深度 watch。
- `:106-118`：

```ts
  /** Back to page 1 for a change that redefines the result set. */
  function firstPage(): void {
    if (page.value === 1) return
    applyingPage = true
    page.value = 1
  }

  watch(page, () => {
    if (applyingPage) {
      applyingPage = false
      return
    }
    void load()
  })
```

- `:130-133`：

```ts
  watch(filters, () => {
    firstPage()
    void load()
  }, { deep: true })
```

- 结论（据此定死顺序）：**给 `filters.value` 赋新对象就是唯一动作**。filters watch 先 `firstPage()`（把 `applyingPage = true` 再置 `page = 1`，`watch(page)` 因而只清标记、不再 `load()`），再 `load()` 一次；`load()` 用 `...filters.value`（`:88`）带上新 `projectId`，`const sequence = ++latest`（`:78`）保证旧项目晚到的答案被丢弃（`:90/:98`）。`reload()`（`:150-153`）只是当前页重拉，本计划不在 watch 里调用它。
- 首次挂载：`hasScope` 的 immediate watch 触发一次 `reload()` → 1 次 `memoryFilesPage`。新增的 props watch 不加 `immediate`，所以初次挂载仍是 1 次。

### `frontend/src/components/project/ProjectMemory.test.ts`（本计划追加测试）

- mock 方式：`beforeEach` 里 `vi.spyOn(forebrainApi, 'memoryFilesPage').mockImplementation(async (query: ListQuery) => ({ rows: […], total: 2, page: query.page, pageSize: query.pageSize }))`，`memoryFileRead` 同理；`afterEach` 卸载并 `vi.restoreAllMocks()`；`beforeAll(() => setLocale('zh'))`。
- 夹具与挂载 helper（`:19-50`）：

```ts
async function mountTab(overrides: Partial<ProjectRecord> = {}): Promise<VueWrapper> {
  const wrapper = mount(ProjectMemory, {
    props: { project: project(overrides), projectId: 'p1' },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```

- 现有 5 个用例（`draws the tab toolbar…`、`picks the memory scope nowhere…`、`says so when the project has no memory scope of its own`、`creates a note at the library's stamped path…`、`cancels the New note dialog without writing anything`）结尾三行是 Step 1 第二个 EDIT 块的锚点：`expect(write).not.toHaveBeenCalled()` / `expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)` / `})` + describe 的 `})`。
- 测试**不 stub `MemoryFilesPanel`**：`mountTab` 的 `global.stubs` 只有 `{ teleport: InlineTeleport }`，面板是真实挂载的（所以 `memories-edit-<path>` 能点开真实编辑器、`[data-testid="memories-editor"]` 与 `memories-editor-delete` 能在 `wrapper` 里查到）。
- 页面可用的 DOM 锚点（实跑确认）：行 `[data-memory-file="<path>"]`（含 `[role="checkbox"]` 勾选框）、行编辑按钮 `[data-testid="memories-edit-<path>"]`、编辑器 `[data-testid="memories-editor"]` 与其中的 `[data-testid="memories-editor-delete"]`、分页按钮 `[data-testid="pager-page-2"]`（`total: 25` 时出现）、批量删除 `[data-testid="project-memories-delete-selected"]`（无选中时有 `disabled`）、重置 `[data-testid="project-memories-reset-all"]`、确认框 `[data-testid="confirm-ok"]` 与 `.forebrain-confirm-message`、新笔记 `[data-testid="project-memories-new-note"]` 与 `[data-testid="memories-new-note-dialog"]`。
- `forebrainApi.resetMemories` 返回 `Promise<{ ok: boolean; scope?: string }>`；`forebrainApi.memoryFilesDelete('project', paths, projectId)` 返回 `{ ok, deleted, results }`；`forebrainApi.memoryFileRead('project', path, projectId)` 在 `beforeEach` 里已 mock 成 resolve（打开编辑器不需要额外 mock）。
- 项目约定：前端单测用 `vitest` + `@vue/test-utils`，`mount` 时把 `teleport` 换成 `InlineTeleport`（`@/test-utils/portal`）；文案在 zh locale 下断言（如 `已选 N 个`、`项目` 相关提示）；代码风格 2 空格、无分号、单引号（prettier），提交信息 Conventional Commits + `git commit -s` + `Executed-by` footer；界面文案禁止中点 `·`、不暴露内部字段。

## Commands you will need

执行器在自己的 worktree 根目录下跑；前端命令先 `cd frontend`。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`。
**每条 vitest 命令都加 `NO_COLOR=1`**（非 TTY reporter 默认输出带 ANSI 色码，会让 `grep -F` 失配），**日志用重定向 `> /tmp/plan612-*.log 2>&1` 写入、紧接着 `rc=$?` 取退出码**（不要用无 `pipefail` 的 `| tee`：`$?` 会是 tee 的状态），bash 块首行统一 `set -o pipefail`，每条验证命令都自己生成它要 grep 的日志。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` | 开始为空；Step 1 后只列 test 文件；Step 2 后列两个文件 |
| 焦点测试（红 / 绿） | 见下方代码块 `Focus (red)` / `Focus (green)` | 红态：`vitest rc=1`，`Test Files` 行 `1 failed (1)`，`Tests` 行 `3 failed` 与 `6 passed`（共 9），`grep -c "×"` = 3；绿态：`vitest rc=0`，`Test Files` 行 `1 passed (1)`，`Tests` 行 `9 passed (9)`，`grep -c "×"` = 0（实测 `grep -cE 'Tests[[:space:]]+9 passed \(9\)'` = 1） |
| 相邻回归（只读） | 见下方代码块 `Regression` | `vitest rc=0`，`Test Files` 行 `2 passed (2)`，`grep -c "×"` = 0；`Tests` 行按分支核对：`c=0` 时 `14 passed (14)`（wave-1 独立树基线 = `MemoriesView` 7 + `MemoryFilesPanel` 7），`c=1`（613 已先合入）时 else 分支（正则见下方 `Regression` 代码块，同时接受 19 与 21）命中 1：`19 passed (19)` 对应 613 第 0 轮 12 个用例，`21 passed (21)` 对应 613 第 1 轮修订后 MemoryFilesPanel 14 个用例 + MemoriesView 7（修订者在 `/tmp` 叠加回放实测为 `21 passed (21)`） |
| 类型检查 | `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` | exit 0，无输出（`pnpm typecheck` 是同一 `vue-tsc --noEmit`） |
| 改动范围 | `git diff --name-only -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` | 只有这两个路径 |

```bash
# Focus (red) — 只在 Step 1 后（--upto-block 2）跑
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan612-test.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-test.log
grep -c "×" /tmp/plan612-test.log
```

```bash
# Focus (green) — Step 2 后跑
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan612-test.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-test.log
grep -c "×" /tmp/plan612-test.log
```

```bash
# Regression — Step 2 后与 Done criteria 里都跑；14 / 19 或 21 分支由 613 的测试名是否在工作树里决定
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/memory/MemoryFilesPanel.test.ts > /tmp/plan612-reg.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-reg.log
c=$(grep -cF "closes the editor and drops its pending read when the scope or project changes" src/components/memory/MemoryFilesPanel.test.ts)
if [ "$c" -eq 0 ]; then
  grep -cE 'Tests[[:space:]]+14 passed \(14\)' /tmp/plan612-reg.log
else
  grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)' /tmp/plan612-reg.log
fi
grep -c "×" /tmp/plan612-reg.log
```

（**不要**用 `pnpm test` 加文件名过滤单文件：仓库的 `pnpm test` 脚本不过滤单文件，必须用上面的 `pnpm exec vitest run <file>`。**不要**用 `grep -cE "<测试名>"` 核对 vitest 日志：默认非 TTY reporter 只打印文件级一行 `✓ <文件> (N tests)` 与汇总行，单条测试名只在失败时出现；结果靠精确总数门（红态 3 failed / 6 passed、绿态 9 passed）与 `grep -c "×"` = 0 判定。）

## Scope

**In scope**（只许改这两个文件）：
- `frontend/src/components/project/ProjectMemory.vue`：只改 `useServerList` 解构行、`hasScope` watch 之后新增的 props watch，以及 `<MemoryFilesPanel>` 模板起始标签上加一行 `:key="projectId"`（`createNote`、`<NewNoteDialog>`、`deleteSelected`、`resetAll`、`pathTaken`、模板其余部分一律不动）。
- `frontend/src/components/project/ProjectMemory.test.ts`：`mountTab` 增可选 `projectId` 形参 + describe 末尾追加 4 个用例（3 个路由切换同步 + 1 个切项目后旧编辑器关闭）。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（reviewer 维护）。
- `frontend/src/composables/useServerList.ts`（公共列表 composable，只调用不改；它的 filters watch 已完成本计划要的 `firstPage()+load()`）。
- `frontend/src/components/memory/MemoryFilesPanel.vue` 与 `MemoryFilesPanel.test.ts`（**计划 613** 负责；本计划只在 `ProjectMemory.vue` 模板的 `<MemoryFilesPanel>` 标签上加 `:key="projectId"`，不改这两个文件）。
- `frontend/src/components/memory/NewNoteDialog.vue` 与 `ProjectMemory.vue` 的 `createNote`（**计划 621** 之后改）。
- `frontend/src/views/MemoriesView.vue` / `MemoriesView.test.ts`、`ProjectDetailView.vue`、`frontend/src/router/index.ts`（只读回归，不改）。
- 任何「切换时重置 `q` / `sort` / `order` / `pageSize`」「在 watch 里手动 `page.value = 1` 或 `reload()`」「给 `useServerList` 增加 API」的扩展。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(web): re-ask the project memory listing when the route moves to another project"`，正文可写一句根因；footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts
grep -c "const { rows, total, page, pageSize, q, sort, order, loading, error, reload } = useServerList" frontend/src/components/project/ProjectMemory.vue
grep -c "filters: { scope: 'project', projectId: props.projectId }" frontend/src/components/project/ProjectMemory.vue
grep -cF "watch(" frontend/src/components/project/ProjectMemory.vue
grep -cF "<MemoryFilesPanel" frontend/src/components/project/ProjectMemory.vue
grep -cF ':key="projectId"' frontend/src/components/project/ProjectMemory.vue
grep -n "watch(filters" frontend/src/composables/useServerList.ts
grep -n "function firstPage" frontend/src/composables/useServerList.ts
```

期望（基线实跑）：第一条**无输出**；第二条 `1`（解构里尚无 `filters`）；第三条 `1`；第四条 `1`（只有 `hasScope` 一个 watch）；第五条 `1`（模板里有一个 `<MemoryFilesPanel` 起始标签）；第六条 `0`（模板里尚无 `:key="projectId"`，Step 2 第 3 块后变 `1`）；第七条 `130:  watch(filters, () => {`；第八条 `106:  function firstPage(): void {`。若第一条有输出，或某条计数不符 → **STOP 1**。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两步测试 EDIT 块，都打在 `frontend/src/components/project/ProjectMemory.test.ts` 上：先把 `mountTab` 加可选 `projectId` 形参（默认 `'p1'`，现有 5 个用例不变），再在 describe 末尾追加 4 个用例（3 个路由切换同步 + 1 个「切项目前先打开 A 的编辑器 → 切到 B 后编辑器关闭」）。本步结束后**累计补丁块数 = 2**（`replay.py --upto-block 2` 时到达红态；测试块 1..2 在最前，`K_red = 2`）。

<!-- EDIT frontend/src/components/project/ProjectMemory.test.ts -->
Find:
```ts
async function mountTab(overrides: Partial<ProjectRecord> = {}): Promise<VueWrapper> {
  const wrapper = mount(ProjectMemory, {
    props: { project: project(overrides), projectId: 'p1' },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```
Replace:
```ts
async function mountTab(overrides: Partial<ProjectRecord> = {}, projectId = 'p1'): Promise<VueWrapper> {
  const wrapper = mount(ProjectMemory, {
    props: { project: project(overrides), projectId },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```

<!-- EDIT frontend/src/components/project/ProjectMemory.test.ts -->
Find:
```ts
    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })
})
```
Replace:
```ts
    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })

  it('follows the route to another project instead of listing the first one under the new one', async () => {
    const page = vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      if (pid === 'prj_B') {
        return { rows: [file({ path: 'notes/B-note.md', preview: 'B row' })], total: 1, page: query.page, pageSize: query.pageSize }
      }
      return { rows: [file({ path: 'notes/A-note.md', preview: 'A row' })], total: 25, page: query.page, pageSize: query.pageSize }
    })

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-memory-file="notes/A-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.find('[data-testid="pager-page-2"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="project-memories-reset-all"]').trigger('click')
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
    expect(page).toHaveBeenCalledTimes(2)

    // The route moves first; the shell's row for B lands after it. The tab
    // instance is reused and both projects have a memory scope of their own.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    expect(wrapper.findAll('[data-memory-file]').map((row) => row.attributes('data-memory-file'))).toEqual(['notes/B-note.md'])
    expect(page).toHaveBeenCalledTimes(3)
    expect(page.mock.calls[2][0]).toMatchObject({ scope: 'project', projectId: 'prj_B', page: 1 })
    // The old project's selection and its open dialogs do not follow the route.
    expect(wrapper.find('.forebrain-list-toolbar').text()).not.toContain('已选')
    expect(wrapper.find('[data-testid="project-memories-delete-selected"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.find('.forebrain-confirm-message').exists()).toBe(false)
  })

  it('acts the bulk delete and the reset on the project the route moved to', async () => {
    vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      return {
        rows: pid === 'prj_B' ? [file({ path: 'notes/B-note.md' })] : [file({ path: 'notes/A-note.md' })],
        total: 1,
        page: query.page,
        pageSize: query.pageSize,
      }
    })
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({
      ok: true,
      deleted: 1,
      results: [{ path: 'notes/B-note.md', ok: true }],
    })
    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-memory-file="notes/A-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    // Nothing is ticked on B yet: the tick left on A does not count here.
    expect(wrapper.find('[data-testid="project-memories-delete-selected"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-memory-file="notes/B-note.md"] [role="checkbox"]').trigger('click')
    await wrapper.find('[data-testid="project-memories-delete-selected"]').trigger('click')
    await flushPromises()
    expect(del).toHaveBeenCalledWith('project', ['notes/B-note.md'], 'prj_B')

    await wrapper.find('[data-testid="project-memories-reset-all"]').trigger('click')
    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledWith({ scope: 'project', projectId: 'prj_B' })
  })

  it('asks the server once on mount and not again for a same-project prop refresh', async () => {
    const page = vi.mocked(forebrainApi.memoryFilesPage)

    const wrapper = await mountTab()
    expect(page).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ projectId: 'p1' })
    await flushPromises()
    await wrapper.setProps({ project: project(), projectId: 'p1' })
    await flushPromises()

    expect(page).toHaveBeenCalledTimes(1)
  })

  it('closes the editor of the old project when the route moves to another project', async () => {
    vi.mocked(forebrainApi.memoryFilesPage).mockImplementation(async (query: ListQuery) => {
      const pid = String(query.projectId ?? '')
      return {
        rows: pid === 'prj_B' ? [file({ path: 'notes/B-note.md' })] : [file({ path: 'notes/A-note.md' })],
        total: 1,
        page: query.page,
        pageSize: query.pageSize,
      }
    })
    const read = vi.mocked(forebrainApi.memoryFileRead)

    const wrapper = await mountTab({ id: 'prj_A', projectKey: 'proj-key-a' }, 'prj_A')
    await wrapper.find('[data-testid="memories-edit-notes/A-note.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(read).toHaveBeenCalledWith('project', 'notes/A-note.md', 'prj_A')

    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    await wrapper.setProps({ project: project({ id: 'prj_B', projectKey: 'proj-key-b' }) })
    await flushPromises()

    // The old project's editor goes away with the panel that belonged to it;
    // left open it would delete or save the old path on the new project.
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memories-editor-delete"]').exists()).toBe(false)
  })
})
```

**Verify（预期红）**:

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan612-test.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-test.log
grep -c "×" /tmp/plan612-test.log
```

期望（实跑）：`vitest rc=1`、`Test Files  1 failed (1)`、`Tests  3 failed | 6 passed (9)`、`grep -c "×"` = `3`；失败的三条正是新增用例，断言关键字是
`AssertionError: expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`（用例 `follows the route to another project instead of listing the first one under the new one`，`ProjectMemory.test.ts:165`）、
`AssertionError: expected undefined to be defined`（用例 `acts the bulk delete and the reset on the project the route moved to`，`:200`，`project-memories-delete-selected` 在 B 上未 disabled）与
`AssertionError: expected true to be false // Object.is equality`（用例 `closes the editor of the old project when the route moves to another project`，`:251`，切到 B 后 `[data-testid="memories-editor"]` 仍存在——此时既没有 props watch 也没有 `:key`）。
第 3 条新用例（`asks the server once on mount…`）与 5 条旧用例通过（它是修复防过冲的回归钉，红态本来就应绿）。若失败原因不是上面三条断言（例如找不到 `[data-testid="memories-edit-notes/A-note.md"]`/挂载报错）→ 修测试挂载前先停下来对照 `Current state`，必要时 **STOP 5**。

### Step 2: 列表 filters 与面板重挂载跟随 `projectId`（生产修复，三个 EDIT 块）

第 1 块把 `filters` 从 `useServerList` 的返回值解构出来；第 2 块在 `hasScope` watch 之后新增 `props.projectId` 的 watch：先清空该项目的选择与弹窗/提示状态，再把新对象赋给 `filters.value`（共享列表的 filters watch 会自动 `firstPage()` + 一次 `load()`）；第 3 块（块 5）给模板里的 `<MemoryFilesPanel>` 起始标签加 `:key="projectId"`——`projectId` 变化时 Vue 重挂载面板，`MemoryFilesPanel` 内部的 `editing` 随卸载清零，旧项目的编辑器立即关闭（不改 `MemoryFilesPanel.vue`，也不依赖 613 的 `projectId` watch）。本步结束后**累计补丁块数 = 5**（`K_total = 5`；块 1–2 测试、块 3–5 生产）。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```ts
const { rows, total, page, pageSize, q, sort, order, loading, error, reload } = useServerList<MemoryFileRecord>(fetchFiles, {
```
Replace:
```ts
const { rows, total, page, pageSize, q, sort, order, filters, loading, error, reload } = useServerList<MemoryFileRecord>(fetchFiles, {
```

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```ts
// The listing is only asked once the project is known to have a scope.
watch(
  hasScope,
  (ready) => {
    if (ready) void reload()
  },
  { immediate: true },
)
```
Replace:
```ts
// The listing is only asked once the project is known to have a scope.
watch(
  hasScope,
  (ready) => {
    if (ready) void reload()
  },
  { immediate: true },
)

// The project space reuses this tab when the route moves to another project:
// the first project's filters ref would keep listing that project's files
// under the new one's toolbar while every write below reads the live
// projectId. Assigning the filters ref is what re-asks the list from page one
// — the shared list's own filters watch calls firstPage and load once — and
// the old project's selection and dialogs are dropped with it.
watch(
  () => props.projectId,
  (nextPid) => {
    selected.value = new Set()
    notice.value = ''
    pageError.value = ''
    confirmReset.value = false
    newNoteOpen.value = false
    filters.value = { scope: 'project', projectId: nextPid }
  },
)
```

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```vue
      <MemoryFilesPanel
        v-model:selected="selected"
        scope="project"
```
Replace:
```vue
      <MemoryFilesPanel
        :key="projectId"
        v-model:selected="selected"
        scope="project"
```

**Verify（绿 + 回归）**:

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan612-test.log 2>&1
rc=$?
echo "focus rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-test.log
grep -c "×" /tmp/plan612-test.log
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/memory/MemoryFilesPanel.test.ts > /tmp/plan612-reg.log 2>&1
rc=$?
echo "regression rc=$rc"
grep -E "Test Files|Tests " /tmp/plan612-reg.log
c=$(grep -cF "closes the editor and drops its pending read when the scope or project changes" src/components/memory/MemoryFilesPanel.test.ts)
if [ "$c" -eq 0 ]; then
  grep -cE 'Tests[[:space:]]+14 passed \(14\)' /tmp/plan612-reg.log
else
  grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)' /tmp/plan612-reg.log
fi
grep -c "×" /tmp/plan612-reg.log
pnpm exec vue-tsc --noEmit --incremental false; echo "tsc exit=$?"
```

期望：`focus rc=0`，`Test Files  1 passed (1)`、`Tests  9 passed (9)`（5 旧 + 4 新），`grep -c "×" /tmp/plan612-test.log` = `0`（等价于 `! grep -q "×" /tmp/plan612-test.log`）；`regression rc=0`，`grep -c "×" /tmp/plan612-reg.log` = `0`，`Test Files  2 passed (2)`，`Tests` 行按 613 分支核对：`c=0` 时 `grep -cE 'Tests[[:space:]]+14 passed \(14\)' /tmp/plan612-reg.log` = `1`（wave-1 独立树基线 = `MemoriesView` 7 + `MemoryFilesPanel` 7），`c=1`（613 已先合入）时 else 分支 `grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)' /tmp/plan612-reg.log` = `1`（613 第 0 轮 12 个用例 → 19；613 第 1 轮修订后 14 个用例 → 21，修订者叠加回放实测 `21 passed (21)`）；`tsc exit=0` 且无输出。
实测调用序列（绿态日志确认）：挂载 A → `memoryFilesPage` 1 次（`{ page: 1, scope: 'project', projectId: 'prj_A' }`）→ 点分页第 2 页 → 第 2 次（`page: 2`）→ `setProps({ projectId: 'prj_B' })` → 第 3 次（`{ page: 1, scope: 'project', projectId: 'prj_B' }`，`firstPage` 的 `applyingPage` 吸收了 `page` watch，没有第 4 次）→ `setProps({ project: B })` 不新增请求（`hasScope` 仍 true）；同值 `setProps({ projectId: 'p1' })` 不新增请求，初次挂载恒 1 次。编辑器用例：A 行点 `memories-edit-notes/A-note.md` → `memoryFileRead('project', 'notes/A-note.md', 'prj_A')` 1 次、`memories-editor` 出现 → `setProps({ projectId: 'prj_B' })` → `:key="projectId"` 使 `<MemoryFilesPanel>` 重挂载，`memories-editor` 与其 `memories-editor-delete` 都不存在，没有额外 `memoryFileRead` 调用。

### Step 3: 收尾核对（只读命令，不改文件）

```bash
git status --porcelain -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts
git diff --stat -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts
grep -cF "watch(" frontend/src/components/project/ProjectMemory.vue
grep -cF "filters.value = { scope: 'project', projectId: nextPid }" frontend/src/components/project/ProjectMemory.vue
grep -cF ':key="projectId"' frontend/src/components/project/ProjectMemory.vue
grep -cF "createNote(input" frontend/src/components/project/ProjectMemory.vue
```

期望：`git status` 只列这两个文件（或已提交的干净状态）；`watch(` 计数 = `2`；新 watch 的 filters 赋值行 = `1`；`:key="projectId"` = `1`（模板 `<MemoryFilesPanel>` 上唯一一处）；`createNote(input` 仍 1 处（未动计划 621 的区域）。任何额外文件出现 → **STOP 3**。

## Test plan

新增 4 个用例（`frontend/src/components/project/ProjectMemory.test.ts`），全部走真实组件挂载（`mount(ProjectMemory)` + `InlineTeleport`，不 stub `MemoryFilesPanel`，参照 `mountTab` 与现有 `draws the tab toolbar…` 的 mock 方式）：

1. `follows the route to another project instead of listing the first one under the new one` —— 正常路径（F34 回归）：A 有 key、切到 B 也有 key（`hasScope` 保持 true 复现路由实例复用）。先在 A 上选中一行、翻到第 2 页、打开重置确认框与新笔记弹窗；`setProps({ projectId: 'prj_B' })` 再 `setProps({ project: B })` 后断言：表格只剩 B 的行（`notes/B-note.md`，无 A 行）、`memoryFilesPage` 共 3 次且第 3 次参数 `{ scope:'project', projectId:'prj_B', page:1 }`（页码回到 1）、工具条不再显示 `已选`、`project-memories-delete-selected` 为 disabled、新笔记弹窗与确认框都不存在。
2. `acts the bulk delete and the reset on the project the route moved to` —— 写操作归属（F34 回归）：A 上勾选一行 → 切到 B → B 上 `delete-selected` 为 disabled（A 的勾选已清）→ 勾 B 行点删除，`memoryFilesDelete` 实参 `('project', ['notes/B-note.md'], 'prj_B')`；点重置 → 点 `confirm-ok`，`resetMemories` 实参 `{ scope: 'project', projectId: 'prj_B' }`。
3. `asks the server once on mount and not again for a same-project prop refresh` —— 边界/性能：初次挂载 `memoryFilesPage` 恰 1 次（新增 watch 不 immediate、不翻倍）；`setProps({ projectId: 'p1' })` 同值再 `setProps({ project: project(), projectId: 'p1' })` 均不新增请求（仍 1 次）。
4. `closes the editor of the old project when the route moves to another project` —— 跨项目编辑器闭环（CR612-01 回归）：A 行点 `[data-testid="memories-edit-notes/A-note.md"]` 打开真实 `MemoryFilesPanel` 的编辑器（`[data-testid="memories-editor"]` 存在、`memoryFileRead` 以 `('project', 'notes/A-note.md', 'prj_A')` 调用），切 `projectId` 到 `'prj_B'`（再切 `project` 为 B）后断言 `[data-testid="memories-editor"]` 与 `[data-testid="memories-editor-delete"]` 都不存在——没有 `:key="projectId"` 时面板实例被复用、`editing` 仍指 A 文件，这条用例必红（mutation 已证明）。

回归（只读）：`MemoriesView.test.ts`（7 个用例，共享 `MemoryFilesPanel` 的父页面）与 `MemoryFilesPanel.test.ts`（7 个用例，计划 613 负责的文件，本计划不触碰）必须全绿（wave-1 独立树基线 `Tests  14 passed (14)`；若 613 已先合入则 `MemoryFilesPanel.test.ts` 变 12 或 14 个用例、相邻回归为 `19 passed (19)` 或 `21 passed (21)`，判定门见 Done gate B）；`vue-tsc --noEmit` 通过。未覆及的路径：切到无 `projectKey` 项目的过渡（Owner decisions 6 已写明行为，靠 `hasScope` 既有 `says so when the project has no memory scope of its own` 用例守住空态）；真实的 vue-router 跳转由 DOM 层 `setProps` 模拟（`ProjectDetailView.vue:22/:42/:119` 的时序即测试里先 `projectId` 后 `project` 的两步 `setProps`）。与计划 613 共存：613 的 `MemoryFilesPanel` `projectId` watch 与本计划的 `:key="projectId"` 同时存在没有冲突（两条路径都会关闭编辑器，测试仍全绿，见评审记录）。

## Done criteria

- [ ] `git status --porcelain -- frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` 只出现这两个路径（或提交后为空），且 `git status --porcelain -- frontend/src/composables/useServerList.ts frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts frontend/src/views/MemoriesView.vue` 为空。
- [ ] `grep -cF "watch(" frontend/src/components/project/ProjectMemory.vue` = `2`；`grep -cF "filters, loading, error, reload } = useServerList" frontend/src/components/project/ProjectMemory.vue` = `1`；`grep -cF "filters.value = { scope: 'project', projectId: nextPid }" frontend/src/components/project/ProjectMemory.vue` = `1`；`grep -cF ':key="projectId"' frontend/src/components/project/ProjectMemory.vue` = `1`。
- [ ] `grep -cF "createNote(input" frontend/src/components/project/ProjectMemory.vue` = `1` 且 `<NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />` 原样保留（计划 621 的区域未动）。
- [ ] 焦点测试门（自包含，不依赖前面步骤的日志）：在 worktree 根执行下方代码块 `Done gate A`，期望输出依次为 `vitest rc=0`、`1`、`1`、`0`（`Test Files` 行、`Tests` 行与 `×` 计数）。
- [ ] 相邻回归门（自包含）：在 worktree 根执行下方代码块 `Done gate B`，期望输出依次为 `vitest rc=0`、`1`（`Test Files  2 passed (2)`）、`1`（`c=0` 时 `Tests  14 passed (14)`；`c=1` 即 613 已先合入时 else 分支接受 `Tests  19 passed (19)` 或 `Tests  21 passed (21)`，按 613 当前计划实测为 `21 passed (21)`）、`0`（`×` 计数）。
- [ ] `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且无输出。

```bash
# Done gate A — 焦点测试（自己跑 vitest、判 rc、再 grep 本次生成的日志）
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan612-done-test.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -cE 'Test Files[[:space:]]+1 passed \(1\)' /tmp/plan612-done-test.log
grep -cE 'Tests[[:space:]]+9 passed \(9\)' /tmp/plan612-done-test.log
grep -c '×' /tmp/plan612-done-test.log
```

```bash
# Done gate B — 相邻回归（14 / 19 或 21 分支由 613 的测试名是否在工作树里决定）
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/memory/MemoryFilesPanel.test.ts > /tmp/plan612-done-reg.log 2>&1
rc=$?
echo "vitest rc=$rc"
grep -cE 'Test Files[[:space:]]+2 passed \(2\)' /tmp/plan612-done-reg.log
c=$(grep -cF "closes the editor and drops its pending read when the scope or project changes" src/components/memory/MemoryFilesPanel.test.ts)
if [ "$c" -eq 0 ]; then
  grep -cE 'Tests[[:space:]]+14 passed \(14\)' /tmp/plan612-done-reg.log
else
  grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)' /tmp/plan612-done-reg.log
fi
grep -c '×' /tmp/plan612-done-reg.log
```

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` 摘录不符（内容漂移，而非仅行号移动），或 `git status` 显示这两个目标文件已有别人未提交的改动。
2. 前置计划契约缺失（本计划 Depends on none；若发现 `useServerList` 的 `filters` 返回值/watch 行为与 `Current state` 不符，例如被别的计划改掉，立即停）。
3. 需要修改 Out of scope 文件（尤其 `useServerList.ts`、`MemoryFilesPanel.vue`、`NewNoteDialog.vue`、`MemoriesView.vue`）才能让测试通过。编辑器关闭的唯一批准修法是 `ProjectMemory.vue` 模板里的 `<MemoryFilesPanel :key="projectId">`（Block 5），不需要也不允许动 `MemoryFilesPanel.vue`。
4. 发现 `ProjectMemory.vue` 里出现计划 621 的 `createNote`/`NewNoteDialog` 改动痕迹（说明执行顺序错了，先报告）。
5. 同一 Verify 修复一次后第二次仍失败，或失败不是本计划预期的断言关键字（附两次完整输出与 `/tmp/plan612-*.log`）。
6. 相邻回归失败点落在非本计划改动的文件（如 `MemoriesView.test.ts`、`MemoryFilesPanel.test.ts` 的既有用例）——原样上报，不修、不回退、不绕过。

## Maintenance notes

- 延迟/请求次数：路由切换只多一次 `memoryFilesPage`（filters watch 的 `firstPage()+load()`，与翻页同量级）；初次挂载请求数与基线一致（1 次）；`projectId` 同值刷新不发请求。`useServerList` 的 `latest` 序号守卫保证旧项目晚到的答案不会覆盖新项目的页面。
- 并发/竞态：`filters.value` 只作整对象赋值，避免深改动触发两次 watch；**不要**在 watch 里再写 `page.value = 1` 或 `reload()`，否则会出现同一轮两次请求的竞态。
- 面板重挂载（`:key="projectId"`）的代价与收益：只在 `projectId` 变化时触发（同值 prop 刷新不重挂载，也不多发请求）；重挂载丢弃的仅是 `MemoryFilesPanel` 的内部状态（打开的编辑器、未保存草稿、编辑器错误/加载标记），这正是 CR612-01 要的闭环——旧项目打开的编辑器不会留到新项目下用新 `projectId` 删/存旧路径。渲染成本与一次普通列表刷新同量级。与计划 613 兼容：613 给 `MemoryFilesPanel` 加的 `projectId` watch 与 `:key="projectId"` 各自都能关闭编辑器，同时存在无冲突（评审实测与修订者叠加回放均全绿）。
- 已知取舍：切到一个没有 `projectKey` 的项目时，watch 会把 `filters` 同步到新 `projectId` 并发一次请求（面板此时隐藏），随后若再切回有 key 的项目，`hasScope` 变 true 时会再 `reload()` 一次同一查询（`useServerList` 用 `latest` 丢弃前一个）。为省掉这一次角落请求需要在 `hasScope` watch 里加状态判断，收益不值得；若 reviewer 要求收敛，再另行裁决。
- 搜索词 `q` 不随路由重置（Owner decisions 3）：用户输入保留；若产品要求切换项目清空搜索框，属后续 UX 变更。
- 跨平台：纯 Vue 组件状态与请求参数，无路径/平台相关行为；Windows/macOS/Linux 行为一致。
- 回滚：单提交回退即可，无数据/存储结构变更。

## 评审记录

### 起草 dry-run 自验（作者实跑）

（以下为**第 0 轮起草**时的记录；其「4 块 / 红态 2 failed | 6 passed (8) / 绿态 8 passed」已被下方「修订记录（第 1 轮评审后）」取代：现行 **K_red = 2、K_total = 5**，红态 `Tests  3 failed | 6 passed (9)`，绿态 `Tests  9 passed (9)`。）

- **基线树**：`/private/tmp/memory-plans-gen/scratch/a612`（`python3 /tmp/memory-plans-gen/mktree.py scratch/a612 --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe`，基线 `7d193fea`，目标文件与主检出逐字节相同）。
- **回放（绿态全量）**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/612-project-memory-route-switch-sync.md --tree /private/tmp/memory-plans-gen/scratch/r612-green`（4 块全部应用，输出 `OK 612-project-memory-route-switch-sync.md: edits=4 new_files=0`；`diff -r` 该树 `frontend/src` 与作者手改的 `scratch/a612/frontend/src` 无差异 = 逐字节一致）。红态在另一棵干净树 `scratch/r612-red` 上用 `--upto-block 2` 实跑（`--upto-block` 要在未打补丁的树上用）。
- **红态（到 K=2，测试补丁后）**：`replay.py --plan … --tree <scratch/r612-red> --upto-block 2`（`edits=2`）→ `cd frontend && pnpm exec vitest run --config vitest.scratch.mts src/components/project/ProjectMemory.test.ts`：`Test Files  1 failed (1)`、`Tests  2 failed | 6 passed (8)`；失败用例与原文关键行：
  - `ProjectMemory > follows the route to another project instead of listing the first one under the new one`：`AssertionError: expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`（行 `ProjectMemory.test.ts:165`）；
  - `ProjectMemory > acts the bulk delete and the reset on the project the route moved to`：`AssertionError: expected undefined to be defined`（行 `ProjectMemory.test.ts:200`，B 上 `project-memories-delete-selected` 未 disabled）。
  不是编译错误、不是 `no tests to run`（同次另 6 条用例 PASS）。
- **绿态（全量 4 块）**：同一命令输出 `Test Files  1 passed (1)`、`Tests  8 passed (8)`；日志出现 `✓ follows the route to another project…`、`✓ acts the bulk delete and the reset…`、`✓ asks the server once on mount…` 3 条新用例与 5 条旧用例。相邻只读回归 `src/views/MemoriesView.test.ts src/components/memory/MemoryFilesPanel.test.ts` → `Test Files  2 passed (2)`、`Tests  14 passed (14)`。
- **类型检查**：scratch 树里 `pnpm exec vue-tsc --noEmit --incremental false` 因 symlink 的 `ai-elements-vue` 找不到包内依赖而输出 381 条与本次改动无关的环境错误（全部为 `../ai-elements-vue/...` 的 `TS2307/Cannot find module '@vueuse/core'/'shiki'` 与既有模板 slot 隐式 any；对 `src/…` 仅 58 条同类的既有文件错误，**没有任何一条落在 `ProjectMemory.vue` / `ProjectMemory.test.ts` 上**），且与 613 树的同命令输出逐行相同（证明两份计划各自改的文件都不引入新类型错误）。作为基线对照，在主检出只读跑 `cd frontend && pnpm typecheck`（`vue-tsc --noEmit`）→ exit 0、无输出，`git status --porcelain -- frontend editors` 前后一致（仍只有既有的 `MemoryRecallPopover.test.ts`/`memoryRecall.ts` 两个未提交修改），未产生 `*.tsbuildinfo`。因此执行器必须在真正 worktree（完整 node_modules）里跑 `pnpm exec vue-tsc --noEmit --incremental false` 并看到 exit 0 无输出。
- **反证（mutation）**：在绿态副本上把新增的 `watch(() => props.projectId, …)` 整段删掉（其余不动）重跑 `ProjectMemory.test.ts` → `Tests  2 failed | 6 passed (8)`，两条失败正是 `follows the route…`（`expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`）与 `acts the bulk delete and the reset…`（`expected undefined to be defined`）；第 3 条 `asks the server once on mount…` 保持通过（说明它只是防过冲，不替代缺陷断言）。随后恢复绿态文件复跑全绿。
- **测试片段三问自检**：① helper 签名实读：`mountTab` 原签名与 props 类型来自基线 `ProjectMemory.test.ts:42-50` 与 `ProjectMemory.vue:115`；DOM 锚点 `pager-page-2`、`confirm-ok`、`project-memories-*` 均在现有模板/组件里实读确认，且 `MemoriesView.test.ts:121` 已有 `pager-page-2` 点击先例；`resetMemories` 返回类型实读 `frontend/src/lib/api.ts:4151`。② 触发前置：测试用 `setProps({ projectId })` 再 `setProps({ project })` 复刻 `ProjectDetailView.vue:22/:42/:119` 的「路由先变、项目行后到」次序；A、B 都带 `projectKey` 才复现 `hasScope` 恒 true。③ mock 不顶掉被测对象：`memoryFilesPage` 的 per-test 实现按 `query.projectId` 分行、`total: 25` 才会出现第 2 页按钮，`InlineTeleport` 只换 Teleport 渲染位置，不改变组件状态与请求路径。
- **未跑/无法在此环境跑**：真实浏览器 + 网关下的路由跳转端到端（由 DOM 层 `setProps` 覆盖语义，`ProjectDetailView` 自身不在 In scope）；全仓 `pnpm test` 全量（只跑两个计划文件与两个相邻回归文件）；Windows 真机（纯前端状态逻辑，无平台分支）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审给 2 条 finding：**CR612-01（MAJOR）** 612 单独合入时切项目后 A 的编辑器仍开着（`ProjectMemory.vue` 的 `<MemoryFilesPanel>` 没有 `:key`，面板内部 `editing` 跨 prop 更新保留，点 `memories-editor-delete` 实际调 `memoryFilesDelete('project', ['notes/A-note.md'], 'prj_B')`）；**CR612-02（MINOR）** grep 靠 stderr 告警头行凑数、原始日志含 ANSI、`| tee` 无 pipefail、Done 读旧日志、14/19 分支写法不可执行。两条均按主控定死的最小修法落实；**未改 `plans/613-web-memory-files-editor-guards.md` 或任何源码/测试文件**。修订专用 `/tmp` 树（`mktree.py --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe` 建：`/private/tmp/rev612/t_red`、`t_green`、`overlay`、`mut1`、`mut2`）跑完已全部删除；主仓只改了本计划文件。

**CR612-01 修法（生产 +1 块、测试 +1 条，`K_red` 不变）**
- 新增 **Block 5**（`frontend/src/components/project/ProjectMemory.vue`）：在模板 `<MemoryFilesPanel` 起始标签后插入 `:key="projectId"`（Find 取 `<MemoryFilesPanel` / `v-model:selected="selected"` / `scope="project"` 三行，全文唯一）。`projectId` 变化 → Vue 重挂载面板 → `MemoryFilesPanel` 内部 `editing` 随卸载清零、旧编辑器立即关闭；**不改 `MemoryFilesPanel.vue`**，不依赖 613 的 `projectId` watch（612 单独合入也闭环）。
- 在 Block 2 的 Replace 内追加第 4 条新用例 `closes the editor of the old project when the route moves to another project`（不新增测试块）：A 行点 `[data-testid="memories-edit-notes/A-note.md"]` 打开真实挂载（未 stub）的编辑器 → 断言 `[data-testid="memories-editor"]` 存在、`memoryFileRead` 被以 `('project', 'notes/A-note.md', 'prj_A')` 调用 → `setProps({ projectId: 'prj_B' })` 再 `setProps({ project: B })` → 断言 `[data-testid="memories-editor"]` 与 `[data-testid="memories-editor-delete"]` 都不存在。
- 结构（`replay.py --list-blocks` 实跑）：块 1–2 = `frontend/src/components/project/ProjectMemory.test.ts`（测试），块 3–5 = `frontend/src/components/project/ProjectMemory.vue`（生产）；**`K_red = 2`（不变）、`K_total = 5`**。
- **新红态**（干净基线树 `--upto-block 2`，`edits=2`）：`vitest rc=1`、`Test Files  1 failed (1)`、`Tests  3 failed | 6 passed (9)`、`grep -c "×"` = 3；失败用例与原文关键行：
  - `ProjectMemory > follows the route to another project instead of listing the first one under the new one`：`AssertionError: expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`（`ProjectMemory.test.ts:165`）；
  - `ProjectMemory > acts the bulk delete and the reset on the project the route moved to`：`AssertionError: expected undefined to be defined`（`:200`，B 上 `project-memories-delete-selected` 未 disabled）；
  - `ProjectMemory > closes the editor of the old project when the route moves to another project`：`AssertionError: expected true to be false // Object.is equality`（`:251`，切到 B 后 `[data-testid="memories-editor"]` 仍存在）。
  同次 `asks the server once on mount and not again for a same-project prop refresh` 与 5 条旧用例通过（6 passed）；不是编译错误、不是 `no tests to run`。
- **新绿态**（全量 5 块，`edits=5 new_files=0`）：`vitest rc=0`、`Test Files  1 passed (1)`、`Tests  9 passed (9)`（5 旧 + 4 新）、`grep -c "×"` = 0；`NO_COLOR=1` 下日志 ANSI 转义行数（`grep -c $'\x1b'`）= 0，`grep -cE 'Tests[[:space:]]+9 passed \(9\)'` = 1，`grep -cE 'Test Files[[:space:]]+1 passed \(1\)'` = 1。
- **回归（未含 613）**：`Test Files  2 passed (2)`、`Tests  14 passed (14)`（`MemoriesView` 7 + `MemoryFilesPanel` 7）、`c=0`、`grep -cE 'Tests[[:space:]]+14 passed \(14\)'` = 1、`×` = 0。
- **与 613 共存**：用本轮修订时抓取的 613 计划快照（8 块）在另一棵干净树叠加回放 612（5 块）+ 613（8 块）→ 三个测试文件 `Test Files  3 passed (3)`、`Tests  30 passed (30)`（`ProjectMemory` 9 + `MemoriesView` 7 + `MemoryFilesPanel` 14）、`×` = 0；相邻回归子集 `Tests  21 passed (21)`，`c=1` 时 else 分支 `grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)'` = 1。注：613 正由另一位修订者同步修订（第 1 轮后 `MemoryFilesPanel.test.ts` 已有 14 个用例 = 7 旧 + 7 新），故 612 的 else 分支同时接受 `19 passed (19)`（613 第 0 轮 12 个用例）与 `21 passed (21)`（613 当前 14 个用例）；此项只作评审参考，不进 Done 硬依赖。主控已被告知：613 计划里「612 合入后 ProjectMemory 8 个」与「相邻回归 15 passed」的旧措辞需随 612 现为 9 个用例同步（属 613 的修订范围，本计划未改 613）。
- **mutation ①（去掉 `:key="projectId"`，保留 watch）**：`Tests  1 failed | 8 passed (9)`，唯一失败为 `closes the editor of the old project when the route moves to another project`（`AssertionError: expected true to be false // Object.is equality`）→ 证明 612 单独合入时编辑器闭环由 `:key="projectId"` 承重。
- **mutation ②（去掉 `watch(() => props.projectId, …)`，保留 `:key`）**：`Tests  2 failed | 7 passed (9)`，失败正是 `follows the route…`（`AssertionError: expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]`）与 `acts the bulk delete and the reset…`（`AssertionError: expected undefined to be defined`）；含编辑器的第 4 条与 `asks the server once on mount…` 通过（`projectId` 变化时面板重挂载不影响列表行——`rows` 是父组件传入的 prop）。

**CR612-02 修法（命令与 Done criteria 去假绿）**
- 所有 vitest 命令统一 **`NO_COLOR=1`** + 日志重定向 `> /tmp/plan612-*.log 2>&1` + 紧接 `rc=$?` 判退出码（不再用无 pipefail 的 `| tee`）；所有 Commands / Step Verify / Done gate bash 块首行统一 **`set -o pipefail`**；每条验证命令都自己生成它要 grep 的日志。实测 `NO_COLOR=1` 下日志 `grep -c $'\x1b'` = 0（无 ANSI）。
- **删掉** Done 里靠日志点名 3 条新用例的 `grep -cE "测试名…" = 3` 判据（默认非 TTY reporter 只打印文件级一行 `✓ <文件> (N tests)` 与汇总行，单条测试名只在失败时出现；旧判据实际命中 stderr 弹窗告警头行）。结果改由精确总数门（红态 `Tests  3 failed | 6 passed (9)`；绿态 `Tests  9 passed (9)`）+ `grep -c "×"` = 0 判定，红态另由 Step 1 逐条列出失败用例与断言原文。
- Done criteria 的两个测试门改成**自包含代码块**（`Done gate A` 焦点 / `Done gate B` 相邻回归）：各自重新跑 vitest 写 `/tmp/plan612-done-*.log`、判 `rc`、再 grep 本次生成的日志，不依赖前一步的旧日志。
- **14/19 分支写成确定可执行判据**：`c=$(grep -cF "closes the editor and drops its pending read when the scope or project changes" frontend/src/components/memory/MemoryFilesPanel.test.ts)`；`c=0` → `grep -cE 'Tests[[:space:]]+14 passed \(14\)'`，`else` → `grep -cE 'Tests[[:space:]]+(19|21) passed \((19|21)\)'`（见上：613 第 0 轮 12 个用例 → 19；613 当前 14 个用例 → 21，实测后者 = 1）。散文（Commands 表、Regression 注释、Step 2 Verify、Test plan、Done criteria）已同步。
- **Done criteria 各 grep/命令在最终回放绿树逐条实测**：源码 grep 全对——`watch(` = 2、`filters, loading, error, reload } = useServerList` = 1、`filters.value = { scope: 'project', projectId: nextPid }` = 1、`:key="projectId"` = 1、`createNote(input` = 1、`<NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />` = 1；Done gate A 输出 `vitest rc=0` / `1` / `1` / `0`；Done gate B 输出 `vitest rc=0` / `1` / `c=0` → `1` / `0`（叠加 613 树 `c=1` → `1`，`Tests  21 passed (21)`）；Step 0 基线锚点：`useServerList` 解构行 = 1、`filters: { scope: 'project', projectId: props.projectId }` = 1、`watch(` = 1、`<MemoryFilesPanel` = 1、`:key="projectId"` = 0；Step 3：`watch(` = 2、filters 赋值 = 1、`:key="projectId"` = 1、`createNote(input` = 1。
- 类型检查：修订轮在 `/tmp` 树重跑 `pnpm exec vue-tsc --noEmit --incremental false` 超时（scratch 树 symlink 依赖的既有环境错误与耗时，第 0 轮已如实记录未跑成）；本轮新增仅一个静态 `:key` 属性，不改 TS 类型；执行器仍在真 worktree 跑该命令并应看到 exit 0 无输出。
- 未跑项同第 0 轮：真实浏览器路由跳转端到端、全仓 `pnpm test`、Windows 真机。

### 闭环复核与 CR612-03 清理

- **闭环评审结论：APPROVE**（第 1 轮 REVISE → 按主控定死的修法修订 → 闭环复核通过）。**CR612-01 CLOSED**：新增的 `:key="projectId"`（Block 5）在 612 单独合入时即关闭旧项目的编辑器（mutation ① 去掉 `:key` → 恰 `closes the editor of the old project when the route moves to another project` 一条变红）；**CR612-02 CLOSED**：`NO_COLOR=1` + 日志重定向 + `rc=$?` + `set -o pipefail` 消灭假绿，Done gate A/B 自包含且 14/19(21) 分支可执行，逐条实测——红态 `Tests  3 failed | 6 passed (9)`、绿态 `Tests  9 passed (9)`、相邻回归 `Tests  14 passed (14)`（612-only）、Done gate A 输出 `vitest rc=0` / `1` / `1` / `0`、Done gate B 输出 `vitest rc=0` / `1` / `c=0` → `1` / `0`；与计划 613 叠加回放 `Test Files  3 passed (3)` / `Tests  30 passed (30)`（612 的 9 + `MemoriesView` 7 + 613 的 `MemoryFilesPanel` 14）。
- **CR612-03（MINOR，本次清理）**：Block 4（`ProjectMemory.vue` 的 `watch(() => props.projectId, …)`）原先第一行是 `if (nextPid === prevPid) return`。闭环评审实测把这一行删掉后 `ProjectMemory.test.ts` 仍 `9 passed (9)`——Vue 对 getter 源（`() => props.projectId`）只在返回值真正变化时才触发回调，`nextPid === prevPid` 这一支不可达，违反 owner 红线「禁止为不可达状态写防御代码」。**已从 Block 4 的 Replace 文本中删掉这一行**；同一处回调签名随之由 `(nextPid, prevPid) => {` 收窄为 `(nextPid) => {`——`frontend/tsconfig.json` 开了 `"noUnusedParameters": true`，只删守卫而留着 `prevPid` 会让 Done criteria 的 `vue-tsc --noEmit` 报 `TS6133: 'prevPid' is declared but its value is never read`（用项目自带 `node_modules/.bin/tsc --noEmit --noUnusedParameters` 对同形片段实跑确认）。注释、其余逻辑、块 1/2/3/5 一字未动；计划其余各节（`Current state`、Test plan、Owner decisions、Maintenance notes）均未引用该守卫，无需同步（Test plan 第 3 条 `asks the server once on mount and not again for a same-project prop refresh` 仍原样守住"同值 prop 刷新不发请求"）。
- **清理后复查（隔离树实跑）**：树由 `python3 /tmp/memory-plans-gen/mktree.py /tmp/rev612c/{red,green} --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe` 建（`/private/tmp/rev612c/{red,green}`），跑完已删除。
  - `replay.py --list-blocks`：**5 块**，目标 ⊆ In scope（块 1–2 = `frontend/src/components/project/ProjectMemory.test.ts`，块 3–5 = `frontend/src/components/project/ProjectMemory.vue`），**K_red = 2、K_total = 5** 不变。
  - 干净副本全量回放：`OK 612-project-memory-route-switch-sync.md: edits=5 new_files=0 files=frontend/src/components/project/ProjectMemory.test.ts,frontend/src/components/project/ProjectMemory.vue`。
  - 红态（`--upto-block 2`，`edits=2`）→ `NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/project/ProjectMemory.test.ts`：`vitest rc=1`、`Test Files  1 failed (1)`、`Tests  3 failed | 6 passed (9)`、`grep -c "×"` = 3；三条失败与断言原文即上列 Step 1 期望（`expected [ 'notes/A-note.md' ] to deeply equal [ 'notes/B-note.md' ]` / `expected undefined to be defined` / `expected true to be false // Object.is equality`）。
  - 绿态（全量 5 块）：`focus rc=0`、`Test Files  1 passed (1)`、`Tests  9 passed (9)`、`grep -c "×"` = 0；相邻回归 `src/views/MemoriesView.test.ts src/components/memory/MemoryFilesPanel.test.ts` → `reg rc=0`、`Test Files  2 passed (2)`、`Tests  14 passed (14)`、`×` = 0。
  - 回放后 `ProjectMemory.vue` grep：`watch(` = 2、`prevPid` = 0、`:key="projectId"` = 1；新增 watch 体只含 5 项状态重置 + `filters.value = { scope: 'project', projectId: nextPid }`。
  - 未跑：`vue-tsc --noEmit`（scratch 树 symlink 依赖的既有环境错误 + 超时，见上文两轮记录，由执行器在真 worktree 跑）、612+613 叠加重跑（本次改动只删一行不可达分支，不影响与 613 的共存结论——两处修法互不依赖，评审已实测 `30 passed (30)`）。

（后续冷读评审记录由 reviewer/advisor 追加）
- **CR612-03 focused 闭环（同一评审员）**：`CR612-03 | CLOSED`，`VERDICT: APPROVE`。实跑：块 4 已无 `if (nextPid === prevPid) return` 且签名收窄为 `(nextPid) =>`（`frontend/tsconfig.json:16` `noUnusedParameters: true` 配套成立）；5 块回放（K_red=2/K_total=5）；红态 `--upto-block 2` `Tests 3 failed | 6 passed (9)`、绿态 `Tests 9 passed (9)`、相邻回归 `Tests 14 passed (14)`，均 `×`=0；绿树 grep `watch(`=2、`prevPid`=0、`:key="projectId"`=1；`diff -rq` 仅两 In scope 文件变化。未跑项（focused 豁免）：`vue-tsc`（scratch 环境噪声，前轮两文件 0 条命中）、mutation、613 叠加树。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。`vitest` 三文件 23 passed、`vue-tsc --noEmit` 无输出；六条 grep 门全中（`watch(` = 2、解构含 `filters` = 1、`filters.value = { scope:'project', projectId: nextPid }` = 1、`:key="projectId"` = 1、`createNote(input` = 1、`<NewNoteDialog …>` 原样）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-612-project-memory-route`，提交 `b70301bc`（`fix(web): re-ask the project memory listing when the route moves to another project`）。
- **收口**：ff-only 落 dev `b70301bc`（未 push）；worktree/分支已删。
- **环境备注**：前端 worktree 需软链 `frontend/node_modules` **加** `ai-elements-vue/packages/{shadcn-vue,elements}/node_modules` 才能跑 vitest（否则 import 解析失败）——已写进后续每份派发简报。
