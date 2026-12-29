# Plan 614: VS Code 记忆设置页跟随晚到的窗口目标、锁定编辑器作用域并把 reset 失败说在弹窗里

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 独立闭环评审 APPROVE；CR614-04 worktree 准备说明已补)

> **Executor instructions**: 按步骤顺序执行，每步跑 Verify 命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时立刻停下报告（附完整输出），不要即兴发挥、不要顺手改相邻文件。
> **不要改 `plans/README.md` 与本计划文件**（由 reviewer 维护状态）。提交、DCO 与 footer 见 `## Git workflow`。
>
> **Drift check (run first)**:
> - `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`：执行开始时只允许为空（若有改动先报告，不要覆盖别人的编辑）。
> - 对照下方 `Current state` 的逐段摘录：`MemoriesSettingsPage.vue` 里 `const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')`、`function pickScope(next: 'project' | 'global'): void {` 块、`async function openFile(row: MemoryFileRecord): Promise<void> {` 块、`function closeEditor(): void {` 块、`async function saveEditor(): Promise<void> {` 块、`async function resetScope(): Promise<void> {` 块、模板 `<div class="fhs inline" data-testid="memories-reset-dialog">` 块，以及测试文件末尾 `expect(source).not.toMatch(/class="[^"]*\bfb-/)` 起的三行；行号随后续改动只作参考；**内容摘录对不上 → STOP 1**。
> - 本计划 Depends on none；同域后续计划 **622** 会在本文件模板里只补 `fhs inline` CSS 类与行 meta 的全角逗号 `<span>` 拆分，且 `plans.json` 里 **622 声明 Depends on 614**（绝不可能先于本计划合入）。因此执行本计划时**622 尚未合入**：本计划**不改**模板里 `更新于 …，…` 那一行的全角逗号（`:90`）、`data-testid="memories-editor"` 所在容器的 class（`:121`）、三个 footer 的 `fh-dialog-acts` class（`:137`/`:182`/`:205`），只在 reset 弹窗正文里加一个错误 `<p>`（让下面的行号顺移）。若发现这些位置已被 622 改过（顺序异常）→ **STOP 4**；除此之外的锚点内容对不上 → **STOP 1**。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: LOW（只改一个 VS Code webview 设置页组件的 props 同步、编辑器状态机与 reset 错误展示；复用 `useServerList` 既有的 filters watch，无状态库/路由/公共契约变更；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug（发现编号 **F36**、**F37**、**F43**）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本批已定死的契约，执行器照做，不要另选方案）

1. **单一修法，不动 `useServerList.ts`（只读）**：`useServerList` 的 `watch(filters, () => { firstPage(); void load() }, { deep: true })` 已经在 `filters.value` 被赋新对象时自动回到第 1 页并发一次 `load()`。props watch 里**只做**：同步 `scope`，再按需给 `filters.value` 赋新对象 —— **不许**在 watch 里再手动写 `page.value = 1` 或 `reload()`（会与 filters watch 双发请求）。
2. **用户手选 scope 的优先权**：`let userPickedScope = false`，在 `pickScope` 里 `if (next === scope.value) return` **之前**置 `true`（点在当前已选中的 global 页签上也算手选，否则异步到的 `hasProjectScope` 会把它顶回 project）。规则：`!props.hasProjectScope` 无条件 `scope.value = 'global'`；否则只有 `!userPickedScope` 时 `scope.value = 'project'`。
3. **编辑器打开快照 + 请求代次**：`const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)` 与 `let openSeq = 0`。`openFile(row)` 开头 `if (saving.value) return`，捕获 `context = { scope: scope.value, projectId: projectIdOf.value, path: row.path }` 与 `const seq = ++openSeq`；`await` 返回后只在 `seq === openSeq && editing.value?.path === row.path` 时写 `draft`/`loaded`/`editorError`，`finally` 里只在 `seq === openSeq` 时清 `loadingEditor`。`saveEditor`/`clearCore`/`deleteNote` **只**用 `openedContext.value` 里的 `{ scope, projectId, path }` 发请求（校验 `editing.value?.path === context.path`），成功后走 `resetEditor()` 再写 `notice`、`await reload()`。三条写路径的快照各由专门用例钉住：保存 = `keeps writing …mid-save`，删除 = `deletes a note …before the retry`，清空 = `empties a core file …before the retry`（场景都是「第一次保存挂起 → `setProps({projectId:'prj_B'})` → 保存失败 `saving=false` 但编辑器仍开着（A 的文件）→ 用户点删除/清空」；任何一条改用实时 `scope.value`/`projectIdOf.value` 都会让对应用例变红）。
4. **`resetEditor()` / `closeEditor()`**：`resetEditor()` 做 `openSeq += 1` 并清 `editing`/`openedContext`/`draft`/`loaded`/`editorError`/`loadingEditor`；`closeEditor()` 保留 `if (saving.value) return` 后调用 `resetEditor()`。
5. **作用域上下文变化（`scopeContext` watch）**：以 `libraryKey(scope, projectId)`（global 为 `'global'`，project 为 `` `project|${projectId}` ``）比较「屏幕上的库」；它变化时清空 `notice`、`pageError`，`resetOpen.value = false`（关掉名称与目标已不一致的确认弹窗），并在 `openedContext` 的库与新 `scopeContext` 不一致时调 `closeEditor()`（saving 中由它自己的守卫拦住，那次保存仍用 A 的快照）。
6. **reset 失败在弹窗内显示**：新增独立 `const resetError = ref('')`；`watch(resetOpen, …)` 回调开头清 `resetError.value = ''`（开窗、关窗都清）；`resetScope` 开头 `resetError.value = ''`，catch 里写 `resetError.value = getErrorMessage(cause)`（**不再**写 `pageError`；开头原有的 `pageError.value = ''` 保留）；模板在 reset 弹窗 `data-testid="memories-reset-dialog"` 内、现有提示 `<p>` 之后加 `<p v-if="resetError" class="ferr" data-testid="memories-reset-error">{{ resetError }}</p>`。默认焦点仍在 Cancel（`resetCancelRef`）逻辑不动。
7. **不动**：`ForebrainModal.vue`（不在 scope，`:modal="false"` 保持）、`useServerList.ts`、`editors/vscode/webview/src/App.vue`、`SettingsPages.vue`、`SettingsWorkbench.vue`、`createNote` / `pathTaken` / New note 弹窗（仍用页面当前 `scope.value`，不在本计划范围）、模板里与 622 有关的三处 class 与全角逗号。

## Why this matters

VS Code 窗口打开时，宿主先按工作区推送 folder，再异步加载项目列表。记忆设置页（`MemoriesSettingsPage`）在窗口里常常先于那个项目目标挂载，于是：有自己记忆作用域的项目打开记忆页也一直停在「全局记忆」；运行期窗口切到另一个项目后，列表仍列旧项目的文件，而打开文件、保存、删除、重置全按新项目（或反过来）发请求 —— 用户在 B 项目标题下看到 A 的文件、把 A 的内容保存/删除进 B。编辑器还存在读请求乱序覆盖与「打开的 A 行、保存时按实时 B 作用域写」的可能；scope 页签可通过键盘焦点在后台被触发而无任何关闭保护。最后，重置确认弹窗失败（例如网关 503）时错误只写进页面级 `pageError`，被弹窗遮罩盖住，弹窗内一片空白，用户以为点了没反应。

## Root cause and evidence

发现编号 **F36**（props 同步）、**F37**（编辑器状态与作用域安全）、**F43**（reset 错误内显）。行号为基线 `7d193fea`、均已由独立复现确认。

### F36｜props 只在 setup 读一次

1. **触发**：`editors/vscode/webview/src/App.vue` 的 `const settingsHasProjectScope = computed(() => { … projects.value.find((project) => project.id === id)?.projectKey })` 在 `loadProjects()`（`App.vue:633`）或 `bindWorkspaceTarget`（`:652`，由 `transport.onWorkspace` 调用）返回后，才从 `false` 翻成 `true`；`settingsProjectId` 同理。运行期窗口/目标切到另一个项目时，这两个 computed 再变一次。`SettingsPages.vue:38-42` 把 `<MemoriesSettingsPage :project-id="projectId" :has-project-scope="hasProjectScope" />` 挂出来；`SettingsWorkbench.vue:58-59` 同样透传。
2. **中间函数**：`MemoriesSettingsPage.vue:250` 的 `const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')` 与 `:262` 的 `filters: props.hasProjectScope ? { scope: 'project', projectId: props.projectId } : { scope: 'global' }` 都在 setup 里各读一次 props；全脚本唯一的 `watch(` 是 `:448` 的 `watch(resetOpen, …)`，**没有任何 props watch**。而 `projectIdOf`（`:252`）是 computed，实时读 `props.projectId` —— 于是 `:274` 的 `pickScope` 与 `:346`/`:364`/`:382` 的写请求用实时项目，`:321` 的读也一样，列表的 filters 却永远停在首读。
3. **症状**：①挂载时 `{projectId:'', hasProjectScope:false}`、随后 props 变 `{projectId:'prj_A', hasProjectScope:true}` → 项目页签出现了（`v-if="hasProjectScope"`），但 `aria-selected` 仍是 global，且 `memoryFilesPage` 最后一次调用仍是 `{ scope: 'global' }`，不是 `{ scope: 'project', projectId: 'prj_A' }`；②初始在 project 作用域下、props `projectId` 从 `prj_A` 变 `prj_B` → 列表仍按 A 拉取（`filters` 没变），编辑器仍显示 A 的文件；此时打开/保存/重置带着实时 B 发请求（vitest 复现：保存写进 `prj_B` 路径）。
4. **复现（实跑，见评审记录）**：干净基线树只打上 Step 1 的测试补丁，跑 `MemoriesSettingsPage.test.ts`：`follows the workspace target that arrives after the page mounted` 在 `expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('true')` 上失败，实际 `'false'`；`moves the list, the open file and the reset to the new project when the target changes` 在 `expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)` 上失败（实测 `expected true to be false`：换项目后旧编辑器还开着）。排除的其它解释：不是 `useServerList` 的 `page` watch 抢跑（红线里切项目后没有任何新请求）；不是 `hasProjectScope` 被重新挂载（组件实例复用，`mountPage` 只挂一次）。

### F37｜编辑器读请求无代次、写入不带打开时的作用域、切 scope 不关编辑器

1. **触发**：同一编辑器上连续打开两个文件（`openFile` 无 `saving` 守卫、无序号），或打开后点 Cancel 再开另一个；或编辑器打开时背景的 scope 页签被触发（`ForebrainModal.vue:9` 的 `<Dialog :open="open" :modal="false" …>` 不做 focus trap，页签按钮 `@click="pickScope('global')"` 仍在文档里可达）。
2. **中间函数**：`openFile`（`:314-329`）`await memoryFileRead(scope.value, row.path, projectIdOf.value)` 之后**无条件**写 `draft`/`loaded`/`loadingEditor`/`editorError`；`closeEditor`（`:331`）只拦 `saving` 不拦在途读也不作废它；`saveEditor`（`:346`）/`clearCore`（`:364`）/`deleteNote`（`:382`）发请求用的是**实时** `scope.value` 与 `projectIdOf.value`；`pickScope`（`:274`）切 scope 时不清编辑器。
3. **症状**：①先点 A（慢读）、再点 B（快读）→ B 标题下显示 A 的正文；两边都覆写 `draft`/`loaded` 使 `dirty` 为假 clean，敲一个字后 Save 亮起，保存把 A 的正文写进 B 的路径。红线实测 `expected 'a body\n' to be 'b body\n'`；②打开 A 后点 Cancel、再开 B → A 的晚到响应落进 B 的编辑框（红线 `expected 'a body\n' to be ''`）；③编辑器开着（已改草稿）点 scope 页签切到 global → 编辑器仍在（红线 `expected true to be false`），点保存会用 global 作用域写项目文件路径；④跨库清空/删除的真实可达路径：一次保存挂起期间 `projectId` 从 A 切到 B，保存失败后 `saving` 回 false 而编辑器仍开着 A 的文件（`editing` 没被清），此时点「删除文件」/「清空内容」按基线代码会用实时 B 的 `scope.value`/`projectIdOf.value` 去删/清 A 的路径 —— 红线两条用例 `deletes a note in the library it was opened from when the target moves before the retry` 与 `empties a core file in the library it was opened from when the target moves before the retry` 即此路径（断言 `expected "memoryFilesDelete" to be called with arguments: [ 'project', …(2) ]` 与 `expected last "memoryFileWrite" call to have been called with [ 'project', 'MEMORY.md', '', 'prj_A' ]`，实收 `prj_B`）。
4. **排除的其它解释**：不是 `dirty` 计算错误（`dirty = editing !== null && !loadingEditor && draft !== loaded`，`:312`，两边同被覆写所以为假）；不是 `openFile` 被禁止二次打开（`openFile` 没有任何并发守卫）。

### F43｜reset 失败写进被遮罩盖住的 `pageError`

1. **触发**：reset 弹窗（`data-testid="memories-reset-confirm"`）确认后 `resetMemories` 拒绝（如网关 503）。
2. **中间函数**：`resetScope`（`:453-470`）的 catch 写 `pageError.value = getErrorMessage(cause)`，`resetOpen` 保持 `true`（成功路径才 `resetOpen.value = false`，`:463`）；但 reset 弹窗正文（`:201-203`）只有一句提示 `<p>`，**没有**任何错误元素；页面里唯一的错误行 `<p v-if="pageError" … data-testid="memories-page-error">` 在 `:63`，位于 Teleport 弹窗与遮罩（`ForebrainModal.vue:6-8` 的 `forebrain-modal-mask`）之下。
3. **症状**：弹窗内找不到任何错误文本，用户看不到失败原因；红线复现中 `memories-page-error` 在弹窗外输出 `HTTP 503`，而 `[data-testid="memories-reset-dialog"]` 内没有 `memories-reset-error`：`shows a failed reset inside the dialog and keeps it open until a retry succeeds` 在 `wrapper.get('[data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"]')` 上失败（`Error: Unable to get [data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"] within: …`）。

## Current state

以下均为基线 `7d193fea` 实读（本计划只改两个文件）。行号为基线路号；Step 1 只改测试文件，Step 2 起改 `.vue`。

### `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`（VS Code 记忆设置页，472 行）

- props 与作用域初始化（`:239-264`，Block 3/4 的相邻区）：

```ts
const props = withDefaults(
  defineProps<{
    /** The project whose memory the project tab manages; empty is no project. */
    projectId?: string
    /** Whether that project has a memory scope of its own. */
    hasProjectScope?: boolean
  }>(),
  { projectId: '', hasProjectScope: false },
)

/** The scope on screen; a project without its own scope never leaves global. */
const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')

const projectIdOf = computed(() => (scope.value === 'project' ? props.projectId : undefined))

const { rows, total, page, q, loading, error, reload, hasMore, filters } = useServerList<MemoryFileRecord>(
  (query) => forebrainApi.memoryFilesPage(query),
  {
    // The gateway caps a page at fifty; a real library pages past it.
    pageSize: 50,
    append: true,
    sort: 'updated',
    order: 'desc',
    filters: props.hasProjectScope ? { scope: 'project', projectId: props.projectId } : { scope: 'global' },
  },
)
```

- `pickScope`（`:274-279`，Block 4 的 Find）：

```ts
function pickScope(next: 'project' | 'global'): void {
  if (next === scope.value) return
  if (next === 'project' && !props.hasProjectScope) return
  scope.value = next
  filters.value = next === 'project' ? { scope: 'project', projectId: props.projectId } : { scope: 'global' }
}
```

- `notice`/`pageError`/`onMounted`（`:290-295`）：`const notice = ref('')`、`const pageError = ref('')`、`onMounted(() => { void reload() })`。模板里页面级错误行在 `:63`：`<p v-if="pageError" class="ferr" data-testid="memories-page-error">{{ pageError }}</p>`（**保留**：New note 弹窗 `:171` 仍用它）。
- 编辑器状态与 `openFile`/`closeEditor`（`:304-337`，Block 5 的 Find）：

```ts
const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
/** The bytes the draft started from: saving is refused until they differ. */
const loaded = ref('')
const loadingEditor = ref(false)
const editorError = ref('')
const saving = ref(false)

const dirty = computed(() => editing.value !== null && !loadingEditor.value && draft.value !== loaded.value)

async function openFile(row: MemoryFileRecord): Promise<void> {
  editing.value = row
  editorError.value = ''
  draft.value = ''
  loaded.value = ''
  loadingEditor.value = true
  try {
    const answer = await forebrainApi.memoryFileRead(scope.value, row.path, projectIdOf.value)
    draft.value = answer.content
    loaded.value = answer.content
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    loadingEditor.value = false
  }
}

function closeEditor(): void {
  if (saving.value) return
  editing.value = null
  draft.value = ''
  loaded.value = ''
  editorError.value = ''
}
```

- `saveEditor`/`clearCore`/`deleteNote`（`:339-391`，Block 6 的 Find）：三处都形如 `await forebrainApi.memoryFileWrite(scope.value, row.path, …)` / `memoryFilesDelete(scope.value, [row.path], projectIdOf.value)`，成功后 `editing.value = null` 再写 `notice`、`await reload()`。
- reset 段（`:442-471`，Block 7 的 Find）：

```ts
const resetOpen = ref(false)
const resetting = ref(false)
const resetCancelRef = ref<HTMLButtonElement | null>(null)

// The dialog's first stop is Cancel: Enter where the hands already are must
// not be the key that clears a scope.
watch(resetOpen, (open) => {
  if (!open) return
  void nextTick(() => resetCancelRef.value?.focus())
})

async function resetScope(): Promise<void> {
  if (resetting.value) return
  resetting.value = true
  pageError.value = ''
  try {
    if (scope.value === 'project') {
      await forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })
    } else {
      await forebrainApi.resetMemories({ scope: 'global' })
    }
    resetOpen.value = false
    notice.value = t('memories.resetDone')
    await reload()
  } catch (cause) {
    pageError.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}
```

- 模板 reset 弹窗正文（`:200-203`，Block 2 的 Find）：

```vue
      <ForebrainModal :open="resetOpen" size="sm" :title="t('memories.resetAllTitle')" @close="resetOpen = false">
        <div class="fhs inline" data-testid="memories-reset-dialog">
          <p>{{ scope === 'project' ? t('memories.resetProjectHint') : t('memories.resetGlobalHint') }}</p>
        </div>
```

- 模板其余相关锚点（**都不改**）：`:90` `<span class="mrow-sub">{{ t('memories.updatedAtLabel', …) }}，{{ sizeLabel(row.sizeBytes) }}</span>`（全角逗号属计划 622）、`:121` `<div data-testid="memories-editor">`（容器 class 属计划 622）、`:137`/`:182`/`:205` 三个 `<div class="fh-dialog-acts">`。编辑器文本域 `data-testid="memories-editor-text"`、保存 `memories-editor-save`、取消 `memories-editor-cancel`、删除 `memories-editor-delete`、清空 `memories-editor-clear`、错误 `memories-editor-error`、行按钮 `memories-open-<path>`、页签 `memories-scope-project`/`memories-scope-global`（`aria-selected`）、通知 `memories-notice`、reset `memories-reset-all`/`memories-reset-confirm`/`memories-reset-cancel`/`memories-reset-dialog`。
- 其它已知事实：`account of getErrorMessage`（`frontend/src/lib/api.ts:29-46`）对 `new Error('HTTP 503')` 返回 `'HTTP 503'`（`err.response` 不存在，落 `err?.message`）。

### `frontend/src/composables/useServerList.ts`（共享列表 composable，**只读不改**）

- `:65`：`const filters = ref<Record<string, unknown>>({ ...(options.filters ?? {}) })` —— 只拷贝一次。
- `:77-118`：`load()` 用 `...filters.value`（`:88`）组查询，`const sequence = ++latest` 丢弃旧答案；`firstPage()` 把 `applyingPage = true` 再置 `page = 1`，`watch(page, …)` 见到标记只清标记、不再 `load()`。
- `:130-133`（本计划据此定死「赋新对象即唯一刷新动作」）：

```ts
  watch(filters, () => {
    firstPage()
    void load()
  }, { deep: true })
```

- 结论：**给 `filters.value` 赋一个新对象就会且只会发一次 `load()`**；`reload()` 只是当前页重拉（`append` 时先 `firstPage()`），不要在 props watch 里调它。首次挂载只有 `onMounted` 的 `reload()` 一次（props watch 不加 `immediate`）。

### `frontend/src/components/common/ForebrainModal.vue`（只读）

- `:9` `<Dialog :open="open" :modal="false" @update:open="onOpenChange">`：非模态、无 focus trap（组件注释 `:41-47` 说明这是刻意设计）。`:6-8` 的遮罩在 `<Teleport to="body">` 里的 `div.forebrain-modal-mask`，所以页面级 `pageError` 文本被压在遮罩/弹窗之下。

### `editors/vscode/webview/src/App.vue` / `SettingsPages.vue` / `SettingsWorkbench.vue`（只读，不改）

- `App.vue:591-600`：`settingsProjectId` / `settingsHasProjectScope` 两个 computed 依赖异步加载的 `projects`；`:633` `loadProjects()` 与 `:652` `bindWorkspaceTarget()`（`transport.onWorkspace` 里调用）决定它们何时从 `false` 翻 `true` / 换项目。
- `SettingsPages.vue:38-42` 与 `SettingsWorkbench.vue:58-59` 把 `projectId`/`hasProjectScope` 透传给 `<MemoriesSettingsPage>`。

### `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`（本计划追加测试，基线 268 行，11 个 `it(`；执行后 21 个 `it(`）

- 导入：`import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'`、`import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'`、`import { nextTick } from 'vue'`、`import { forebrainApi, type ListQuery, type MemoryFileRecord } from '@/lib/api'`、`import { InlineTeleport } from '@/test-utils/portal'`、`import MemoriesSettingsPage from './MemoriesSettingsPage.vue'`。已有 `nextTick`、`flushPromises`、`vi`、`forebrainApi`，本计划**不需要**新增 import。
- 夹具与 helper（`:19-64` 实读）：

```ts
const mounted: VueWrapper[] = []
const at = 1760000000

function file(overrides: Partial<MemoryFileRecord> = {}): MemoryFileRecord {
  return { path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md', sizeBytes: 24, createdAt: at, updatedAt: at + 3600, core: false, preview: 'prefers short answers', ...overrides }
}

function library(): MemoryFileRecord[] { /* 120 行，路径 …-00.md … …-119.md */ }

function pageMock(overrides: { rows?: MemoryFileRecord[]; total?: number } = {}) {
  return vi.spyOn(forebrainApi, 'memoryFilesPage').mockImplementation(async (query: ListQuery) => {
    const all = overrides.rows ?? library()
    const start = ((query.page ?? 1) - 1) * (query.pageSize ?? 50)
    return { rows: all.slice(start, start + (query.pageSize ?? 50)), total: overrides.total ?? all.length, page: query.page ?? 1, pageSize: query.pageSize ?? 50 }
  })
}

async function mountPage(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoriesSettingsPage, {
    props: { projectId: 'p1', hasProjectScope: true, ...overrides },
    attachTo: document.body,
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
```

- 生命周期：`beforeAll(() => setLocale('zh'))`；`beforeEach` 默认 `vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })`；`afterEach` 卸载全部挂载、清 `document.body`、`vi.restoreAllMocks()`、`vi.useRealTimers()`。
- 现有 11 个用例末尾三行是 Step 1 EDIT 块的 Find 锚点：

```ts
    expect(source).not.toMatch(/class="[^"]*\bfb-/)
  })
})
```

- 测试调用形态实读：`const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })`；`expect(write).toHaveBeenCalledWith('project', row.path, 'prefers shorter answers\n', 'p1')`（`:163`）；`vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })`（`:224`）；reset 弹窗焦点断言 `expect(document.activeElement).toBe(wrapper.get('[data-testid="memories-reset-cancel"]').element)`（`:234`）。
- `forebrainApi` 签名实读（`frontend/src/lib/api.ts`）：`memoryFileRead(scope: 'global' | 'project', path: string, projectId?: string)`（`:4192`）、`memoryFileWrite(scope, path, content, projectId?)`（`:4198`）、`memoryFilesDelete(scope, paths: string[], projectId?)`（`:4204`）、`resetMemories(body?: { scope?: 'session' | 'all' | 'global' | 'project'; projectId?: string })`（`:4151`）、`MemoryFileContent = { path: string; content: string; core: boolean }`（`:2597`）。
- 项目约定：前端单测 `vitest` + `@vue/test-utils`，`mount` 时 `stubs: { teleport: InlineTeleport }`；文案在 zh locale 下断言（如 `已保存 ${path}`、`已删除 ${path}`、`已清空 MEMORY.md`、`记忆已重置。`、`该项目未启用独立记忆作用域`）；代码风格 2 空格、无分号、单引号；提交信息 Conventional Commits + `git commit -s` + `Executed-by` footer；界面文案禁止中点 `·`、不暴露内部字段。

## Commands you will need

执行器在自己的 worktree 根目录下跑；前端命令先 `cd editors/vscode/webview`。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`，无需 `pkg/gateway/dist`。

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-614`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。worktree 的 `node_modules` 是 gitignored，执行前先在缺件时准备一次（与 plan 610 同型）：

```bash
cd "$WT"
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
ln -sfn "$MAIN_CHECKOUT/editors/vscode/webview/node_modules" editors/vscode/webview/node_modules
```

若 `vue-tsc` 报 `../ai-elements-vue/**` 的 `Cannot find module` 错，那是缺上面 `ai-elements-vue/packages/*/node_modules` 软链的环境错，不是本次改动引入（补齐后应 exit 0 无输出）。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` | 开始为空；Step 1 后只列 test 文件；Step 2 起列两个文件 |
| 焦点测试（红 / 绿） | `cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan614-test.log 2>&1; echo "vitest-exit=$?"` | 红态：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  9 failed \| 12 passed (21)`、`grep -c 'FAIL'` = `9`；绿态：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  21 passed (21)`、`grep -c 'FAIL'` = `0` |
| 相邻回归（VS Code 宿主） | `cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan614-reg.log 2>&1; echo "vitest-exit=$?"` | `vitest-exit=0`，`Test Files  2 passed (2)`、`Tests  54 passed (54)`（App 49 + SettingsWorkbench 5）、`grep -c 'FAIL'` = `0` |
| 类型检查 | `cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false; echo "tsc-exit=$?"` | `tsc-exit=0`，无输出（`pnpm typecheck` 是同一 `vue-tsc --noEmit`） |
| 改动范围 | `git diff --name-only -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` | 只有这两个路径 |

```
cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan614-test.log 2>&1; rc=$?; echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan614-test.log
grep -c 'FAIL' /tmp/plan614-test.log || true
```

（**不要**写 `pnpm test -- <file>`：仓库的 `pnpm test` 不过滤单文件。测试一律用**重定向 + `$?`** 而不是管道 `| tee`：管道会吞掉 vitest 的退出码；`NO_COLOR=1` 让日志不含 ANSI 转义，后面的 `grep -c`/`grep -qF` 才能按字面匹配。）

## Scope

**In scope**（只许改这两个文件）：
- `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`：只做「模板 reset 弹窗内加错误 `<p>`」「props 同步 + `scopeFilters`/`userPickedScope`/`scopeContext`」「`openedContext`/`openSeq`/`resetEditor` 与 `openFile`/`closeEditor`/`saveEditor`/`clearCore`/`deleteNote` 改用快照」「`resetError` 与现有 `watch(resetOpen)`、`resetScope` catch、新增 `watch(scopeContext)`」这几块；模板其它行与 `createNote`/`pathTaken`/New note 弹窗原样不动。
- `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`：describe 末尾追加 10 个用例（`it(` 由 11 变 21），不加 import、不改现有 11 个用例。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（reviewer 维护）。
- `frontend/src/composables/useServerList.ts`（公共列表 composable，只调用不改）。
- `frontend/src/components/common/ForebrainModal.vue`（`:modal="false"` 属共享弹窗契约，不改 focus trap）。
- `editors/vscode/webview/src/App.vue`、`components/settings/SettingsPages.vue`、`SettingsWorkbench.vue`（只读回归）。
- 模板 `:90` 的全角逗号行 meta、`:121` 的 `memories-editor` 容器 class、三个 `fh-dialog-acts` footer（**计划 622** 负责，声明 Depends on 本计划）。
- `createNote` / `pathTaken` / New note 弹窗（仍用页面当前 `scope.value`；若 reviewer 之后要求新笔记也跟随打开时 scope，属后续计划）。
- 任何「给 `openFile` 加 debounce/取消 token 抽象」「在 `useServerList` 增加 props 同步 API」「改 `App.vue` 的 computed 让 props 永不晚到」的扩展。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(vscode): keep the memories settings page on the window's project and its editor on its own scope"`，正文可写一句根因；footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
T=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue
TT=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
grep -cF "const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')" "$T"
grep -n "watch(" "$T"
grep -cF "async function openFile(row: MemoryFileRecord): Promise<void> {" "$T"
grep -cF "memoryFileRead(scope.value, row.path, projectIdOf.value)" "$T"
grep -cF "pageError.value = getErrorMessage(cause)" "$T"
grep -n 'data-testid="memories-reset-dialog"' "$T"
grep -c "^  it(" "$TT"
```

期望（基线实跑）：第一条**无输出**；第二条 `1`；第三条只有一行 `448:watch(resetOpen, (open) => {`（全脚本唯一 watch）；第四条 `1`；第五条 `1`；第六条 `2`（New note 弹窗 `createNote` 的 catch 与 `resetScope` 的 catch）；第七条 `201:        <div class="fhs inline" data-testid="memories-reset-dialog">`；第八条 `11`。若第一条有输出，或任一计数/行内容不符 → **STOP 1**。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

一个测试 EDIT 块，打在 `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` 的 describe 末尾（现有最后一个用例 `colors through VS Code tokens only…` 的结尾三行之后追加 10 个用例，包在同一个 `describe('MemoriesSettingsPage', …)` 里）。本步结束后**累计补丁块数 = 1**（`replay.py --upto-block 1` 时到达红态）。

这 10 个用例覆盖：F36 三例（晚到目标自动切 project 且只发一次新请求 / 切项目后列表、编辑器、reset 都跟到新项目 / 手选 scope 优先于晚到目标）、F37 六例（乱序读不覆盖新文件 / 关闭编辑器作废在途读 / 切 scope 关掉编辑器 / 保存挂起中切项目且保存失败后重试保存仍写原库 / 同场景下点「删除文件」仍打原库 / 同场景下核心文件点「清空内容」仍打原库）、F43 一例（reset 失败在弹窗内显示、关窗重开清空、重试成功关窗）。后三例都是 `openedContext` 快照的承重用例：把 `saveEditor`/`deleteNote`/`clearCore` 任一处改回实时 `scope.value`/`projectIdOf.value`，对应用例必红。

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts -->
Find:
```ts
    expect(source).not.toMatch(/class="[^"]*\bfb-/)
  })
})
```
Replace:
```ts
    expect(source).not.toMatch(/class="[^"]*\bfb-/)
  })

  it('follows the workspace target that arrives after the page mounted', async () => {
    const page = pageMock()
    const wrapper = await mountPage({ projectId: '', hasProjectScope: false })
    expect(page.mock.calls[0][0]).toMatchObject({ scope: 'global' })

    await wrapper.setProps({ projectId: 'prj_A', hasProjectScope: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('false')
    expect(page.mock.calls.at(-1)![0]).toMatchObject({ scope: 'project', projectId: 'prj_A' })
    // One read per change: the mount's global page, then the one project page.
    expect(page).toHaveBeenCalledTimes(2)
  })

  it('moves the list, the open file and the reset to the new project when the target changes', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    const page = pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('project', row.path, 'edited in A\n', 'prj_A')
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain(`已保存 ${row.path}`)

    // The window's project switches: an editor opened under A must not stay
    // open to be saved into B, and A's notice leaves with it.
    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memories-notice"]').exists()).toBe(false)
    expect(page.mock.calls.at(-1)![0]).toMatchObject({ scope: 'project', projectId: 'prj_B' })

    // Reopened under B, the same path saves into B.
    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in B\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenLastCalledWith('project', row.path, 'edited in B\n', 'prj_B')

    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true, scope: 'project' })
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledWith({ scope: 'project', projectId: 'prj_B' })
  })

  it('lets a scope picked before the target arrives outrank the arriving project tab', async () => {
    const page = pageMock()
    const wrapper = await mountPage({ projectId: '', hasProjectScope: false })
    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('true')

    await wrapper.setProps({ projectId: 'prj_A', hasProjectScope: true })
    await flushPromises()

    expect(wrapper.get('[data-testid="memories-scope-global"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="memories-scope-project"]').attributes('aria-selected')).toBe('false')
    const last = page.mock.calls.at(-1)![0]
    expect(last).toMatchObject({ scope: 'global' })
    expect(last).not.toHaveProperty('projectId')
    // The hand's choice left the list where it was: still the one read.
    expect(page).toHaveBeenCalledTimes(1)
  })

  it('keeps the newer file when a slower read of the last one answers late', async () => {
    type ReadAnswer = Awaited<ReturnType<typeof forebrainApi.memoryFileRead>>
    const a = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-01-a.md' })
    const b = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-02-b.md' })
    pageMock({ rows: [a, b], total: 2 })
    const answers: Record<string, (value: ReadAnswer) => void> = {}
    vi.spyOn(forebrainApi, 'memoryFileRead').mockImplementation(
      (_scope, path) => new Promise<ReadAnswer>((resolve) => { answers[path] = resolve }),
    )
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: b.path })
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${a.path}"]`).trigger('click')
    await wrapper.get(`[data-testid="memories-open-${b.path}"]`).trigger('click')
    answers[b.path]!({ path: b.path, content: 'b body\n', core: false })
    await flushPromises()
    const textarea = () => wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement
    expect(textarea().value).toBe('b body\n')

    answers[a.path]!({ path: a.path, content: 'a body\n', core: false })
    await flushPromises()
    // The late answer is dropped: B's body stays, still clean, still B's path.
    expect(textarea().value).toBe('b body\n')
    expect(wrapper.get('[data-testid="memories-editor-save"]').attributes('disabled')).toBeDefined()

    await wrapper.get('[data-testid="memories-editor-text"]').setValue('b edited\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('project', b.path, 'b edited\n', 'p1')
  })

  it('never lets a read from a closed editor land in the next file', async () => {
    type ReadAnswer = Awaited<ReturnType<typeof forebrainApi.memoryFileRead>>
    const a = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-01-a.md' })
    const b = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-02-b.md' })
    pageMock({ rows: [a, b], total: 2 })
    const answers: Record<string, (value: ReadAnswer) => void> = {}
    vi.spyOn(forebrainApi, 'memoryFileRead').mockImplementation(
      (_scope, path) => new Promise<ReadAnswer>((resolve) => { answers[path] = resolve }),
    )
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${a.path}"]`).trigger('click')
    await wrapper.get('[data-testid="memories-editor-cancel"]').trigger('click')
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    await wrapper.get(`[data-testid="memories-open-${b.path}"]`).trigger('click')
    answers[a.path]!({ path: a.path, content: 'a body\n', core: false })
    await flushPromises()
    // The closed file's answer must not show up under B.
    expect((wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement).value).toBe('')

    answers[b.path]!({ path: b.path, content: 'b body\n', core: false })
    await flushPromises()
    expect((wrapper.get('[data-testid="memories-editor-text"]').element as HTMLTextAreaElement).value).toBe('b body\n')
  })

  it('closes the open file when the scope changes so nothing is saved into the other library', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: row.path })
    const wrapper = await mountPage()

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in the project\n')
    await wrapper.get('[data-testid="memories-scope-global"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(write).not.toHaveBeenCalled()
  })

  it('keeps writing the file to the library it was opened from when the target moves mid-save', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    let failSave: (cause: Error) => void = () => {}
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
      .mockImplementationOnce(() => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }))
      .mockResolvedValueOnce({ ok: true, path: row.path })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    expect(write).toHaveBeenCalledWith('project', row.path, 'edited in A\n', 'prj_A')

    // The window's target moves while the save is in flight, and the save
    // fails: the file on screen is still A's, so its retry stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', row.path, 'edited in A\n', 'prj_A')
  })

  it('shows a failed reset inside the dialog and keeps it open until a retry succeeds', async () => {
    pageMock({ rows: [file()], total: 1 })
    const reset = vi.spyOn(forebrainApi, 'resetMemories')
      .mockRejectedValueOnce(new Error('HTTP 503'))
      .mockResolvedValueOnce({ ok: true, scope: 'project' })
    const wrapper = await mountPage()

    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"]').text()).toContain('HTTP 503')
    // The page's own error line stays out of it: this failure belongs to the dialog.
    expect(wrapper.find('[data-testid="memories-page-error"]').exists()).toBe(false)

    // Closing and reopening starts clean.
    await wrapper.get('[data-testid="memories-reset-cancel"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(false)
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await nextTick()
    expect(wrapper.find('[data-testid="memories-reset-error"]').exists()).toBe(false)

    await wrapper.get('[data-testid="memories-reset-confirm"]').trigger('click')
    await flushPromises()
    expect(reset).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="memories-reset-dialog"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="memories-notice"]').text()).toContain('记忆已重置。')
  })

  it('deletes a note in the library it was opened from when the target moves before the retry', async () => {
    const row = file({ path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md' })
    pageMock({ rows: [row], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: row.path, content: 'prefers short answers\n', core: false })
    let failSave: (cause: Error) => void = () => {}
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockImplementationOnce(
      () => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }),
    )
    const del = vi.spyOn(forebrainApi, 'memoryFilesDelete').mockResolvedValue({ ok: true, deleted: 1, results: [{ path: row.path, ok: true }] })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get(`[data-testid="memories-open-${row.path}"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('edited in A\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')

    // The window's target moves while the save is in flight and the save
    // fails: the note on screen is still A's, so its delete stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()
    expect(del).toHaveBeenCalledWith('project', [row.path], 'prj_A')
  })

  it('empties a core file in the library it was opened from when the target moves before the retry', async () => {
    const core = file({ path: 'MEMORY.md', core: true, preview: '' })
    pageMock({ rows: [core], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'MEMORY.md', content: '# MEMORY\n', core: true })
    let failSave: (cause: Error) => void = () => {}
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
      .mockImplementationOnce(() => new Promise<{ ok: boolean; path: string }>((_resolve, reject) => { failSave = reject }))
      .mockResolvedValueOnce({ ok: true, path: 'MEMORY.md' })
    const wrapper = await mountPage({ projectId: 'prj_A', hasProjectScope: true })

    await wrapper.get('[data-testid="memories-open-MEMORY.md"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memories-editor-text"]').setValue('# MEMORY\nchanged\n')
    await wrapper.get('[data-testid="memories-editor-save"]').trigger('click')

    // Same target move and failed save: the core file is still A's, so
    // emptying it stays in A.
    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    failSave(new Error('HTTP 503'))
    await flushPromises()
    expect(wrapper.get('[data-testid="memories-editor-error"]').text()).toContain('HTTP 503')

    await wrapper.get('[data-testid="memories-editor-clear"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', 'MEMORY.md', '', 'prj_A')
  })
})
```

**Verify（预期红）**:

```bash
set -o pipefail
cd editors/vscode/webview
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan614-red.log 2>&1
rc=$?
echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan614-red.log
grep -c 'FAIL' /tmp/plan614-red.log || true
if [ "$rc" -ne 1 ]; then echo "STOP: 红态要求 vitest 退出码 1，实得 $rc"; exit 1; fi
if ! grep -qF 'Tests  9 failed | 12 passed (21)' /tmp/plan614-red.log; then echo "STOP: 红态汇总行不是 Tests  9 failed | 12 passed (21)"; exit 1; fi
if ! grep -qF 'Test Files  1 failed (1)' /tmp/plan614-red.log; then echo "STOP: 红态 Test Files 行不符"; exit 1; fi
echo "RED-OK"
```

期望：整段 shell 末行打印 `RED-OK`、整段退出码 `0`（即三项判据都成立）；`vitest-exit=1`；`Test Files  1 failed (1)`；`Tests  9 failed | 12 passed (21)`；`grep -c 'FAIL'` 为 `9`。失败的是新增用例中除 `lets a scope picked before the target arrives outrank the arriving project tab` 之外的 9 条（那 1 条是防「粗暴自动切 project」的守门用例，红态本来就应绿 —— 现 11 条旧用例也全绿，合计 `12 passed`）。失败断言关键字（红态实跑原文）：
- `follows the workspace target that arrives after the page mounted` → `AssertionError: expected 'false' to be 'true'`（`memories-scope-project` 的 `aria-selected`）；
- `moves the list, the open file and the reset to the new project when the target changes` → `AssertionError: expected true to be false`（换项目后 `memories-editor` 仍在）；
- `keeps the newer file when a slower read of the last one answers late` → `AssertionError: expected 'a body\n' to be 'b body\n'`；
- `never lets a read from a closed editor land in the next file` → `AssertionError: expected 'a body\n' to be ''`；
- `closes the open file when the scope changes so nothing is saved into the other library` → `AssertionError: expected true to be false`；
- `keeps writing the file to the library it was opened from when the target moves mid-save` → `AssertionError: expected last "memoryFileWrite" call to have been called with [ 'project', …(3) ]`（实际第 2 参是 `prj_B`，期望 `prj_A`）；
- `deletes a note in the library it was opened from when the target moves before the retry` → `AssertionError: expected "memoryFilesDelete" to be called with arguments: [ 'project', …(2) ]`（实参第 3 项收到 `prj_B`，期望 `prj_A`）；
- `empties a core file in the library it was opened from when the target moves before the retry` → `AssertionError: expected last "memoryFileWrite" call to have been called with [ 'project', 'MEMORY.md', '', 'prj_A' ]`（实收 `prj_B`）；
- `shows a failed reset inside the dialog and keeps it open until a retry succeeds` → `Error: Unable to get [data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"] within: …` 找不到元素。
若不是这些断言（例如编译失败、挂载报错、`no tests to run`）→ 先对照 `Current state`，必要时 **STOP 5**。

### Step 2: 模板在 reset 弹窗内显示错误（生产修复，1 块）

在 reset 弹窗 `data-testid="memories-reset-dialog"` 正文里、现有提示 `<p>` 之后加错误行（`resetError` 在 Step 4 的脚本块里定义；本步与 Step 3/4 一起在后续 Verify 里变绿）。本步结束后**累计补丁块数 = 2**。

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
        <div class="fhs inline" data-testid="memories-reset-dialog">
          <p>{{ scope === 'project' ? t('memories.resetProjectHint') : t('memories.resetGlobalHint') }}</p>
        </div>
```
Replace:
```vue
        <div class="fhs inline" data-testid="memories-reset-dialog">
          <p>{{ scope === 'project' ? t('memories.resetProjectHint') : t('memories.resetGlobalHint') }}</p>
          <p v-if="resetError" class="ferr" data-testid="memories-reset-error">{{ resetError }}</p>
        </div>
```

**Verify（只读核对，不期待测试全绿）**:

```bash
set -o pipefail
cd editors/vscode/webview
P=src/components/settings/MemoriesSettingsPage.vue
grep -cF 'data-testid="memories-reset-error"' "$P"
git diff --stat -- "$P" || true
[ "$(grep -cF 'data-testid="memories-reset-error"' "$P")" = "1" ] || { echo "STOP: 未找到 memories-reset-error 错误行"; exit 1; }
[ "$(grep -cF '<p v-if="resetError" class="ferr" data-testid="memories-reset-error">{{ resetError }}</p>' "$P")" = "1" ] || { echo "STOP: 错误 <p> 行不是恰好 1 行"; exit 1; }
echo "STEP2-OK"
```

期望：末行 `STEP2-OK`、整段退出码 `0`；计数 `1`、错误 `<p>` 整行恰好 `1` 行；`git diff --stat` 供参考，真实 worktree 里应为 `1 file changed, 1 insertion(+)`（只多了 reset 弹窗里那一个 `<p>` 行）。 （此步后组件引用的 `resetError` 尚未定义 —— 由 Step 4 的脚本块补上；本计划按脚本块顺序一次回放到 Step 4 才跑全量 Verify，中途不要求 vue-tsc 通过。）

### Step 3: props 同步（生产修复，2 块）

第 1 块在 `projectIdOf` 之后加 `libraryKey`/`scopeContext`；第 2 块把 `pickScope` 换成 `scopeFilters` + `userPickedScope` 版，并在其后加 props watch（只赋 `filters.value`，刷新交给 `useServerList` 的 filters watch）。本步结束后**累计补丁块数 = 4**。

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```ts
/** The scope on screen; a project without its own scope never leaves global. */
const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')

const projectIdOf = computed(() => (scope.value === 'project' ? props.projectId : undefined))
```
Replace:
```ts
/** The scope on screen; a project without its own scope never leaves global. */
const scope = ref<'project' | 'global'>(props.hasProjectScope ? 'project' : 'global')

const projectIdOf = computed(() => (scope.value === 'project' ? props.projectId : undefined))

/** A scope and the project it names, as one comparable value: the library on
 *  screen. Two scopes never share it, and neither do two projects. */
function libraryKey(scope: 'project' | 'global', projectId?: string): string {
  return scope === 'project' ? `project|${projectId ?? ''}` : 'global'
}

const scopeContext = computed(() => libraryKey(scope.value, props.projectId))
```

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```ts
function pickScope(next: 'project' | 'global'): void {
  if (next === scope.value) return
  if (next === 'project' && !props.hasProjectScope) return
  scope.value = next
  filters.value = next === 'project' ? { scope: 'project', projectId: props.projectId } : { scope: 'global' }
}
```
Replace:
```ts
/** The server-list filters that name the library on screen. */
function scopeFilters(): Record<string, unknown> {
  return scope.value === 'project' ? { scope: 'project', projectId: props.projectId } : { scope: 'global' }
}

/** A tab picked by hand outranks the workspace's late answer: once a scope is
 *  chosen there, no arriving project target moves it. */
let userPickedScope = false

function pickScope(next: 'project' | 'global'): void {
  if (next === 'project' && !props.hasProjectScope) return
  userPickedScope = true
  if (next === scope.value) return
  scope.value = next
  filters.value = scopeFilters()
}

// The page can mount before the window's target resolves (the host loads the
// project list asynchronously and names the project later): follow the props
// that name the project instead of keeping the first read. Assigning the
// filters is what asks the server — the list's own watch reloads on it — so a
// change is one read, never two.
watch(
  () => [props.hasProjectScope, props.projectId] as const,
  ([hasProjectScope]) => {
    if (!hasProjectScope) scope.value = 'global'
    else if (!userPickedScope) scope.value = 'project'
    const next = scopeFilters()
    if (next.scope !== filters.value.scope || String(next.projectId ?? '') !== String(filters.value.projectId ?? '')) {
      filters.value = next
    }
  },
)
```

**Verify（只读核对）**:

```bash
set -o pipefail
cd editors/vscode/webview
P=src/components/settings/MemoriesSettingsPage.vue
grep -cF "function scopeFilters(): Record<string, unknown> {" "$P"
grep -cF "let userPickedScope = false" "$P"
grep -n "watch(" "$P"
[ "$(grep -cF 'function scopeFilters(): Record<string, unknown> {' "$P")" = "1" ] || { echo "STOP: scopeFilters 缺失"; exit 1; }
[ "$(grep -cF 'let userPickedScope = false' "$P")" = "1" ] || { echo "STOP: userPickedScope 缺失"; exit 1; }
[ "$(grep -cF 'watch(' "$P")" = "2" ] || { echo "STOP: watch( 行数不是 2（应为 resetOpen + props watch）"; exit 1; }
echo "STEP3-OK"
```

期望：末行 `STEP3-OK`、整段退出码 `0`；前两条各 `1`；第三条恰好 2 行（`watch(resetOpen, (open) => {` 与 props watch 的 `watch(` 独占一行）。

### Step 4: 编辑器快照、请求代次与 reset 错误内显（生产修复，3 块）

第 1 块改编辑器状态与 `openFile`/`closeEditor`（加 `openedContext`、`openSeq`、`resetEditor`）；第 2 块改 `saveEditor`/`clearCore`/`deleteNote` 用 `openedContext` 快照；第 3 块改 reset 段（`resetError`、`watch(resetOpen)`、`resetScope` catch、`watch(scopeContext)`）。本步结束后**累计补丁块数 = 7**（全量）。

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```ts
const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
/** The bytes the draft started from: saving is refused until they differ. */
const loaded = ref('')
const loadingEditor = ref(false)
const editorError = ref('')
const saving = ref(false)

const dirty = computed(() => editing.value !== null && !loadingEditor.value && draft.value !== loaded.value)

async function openFile(row: MemoryFileRecord): Promise<void> {
  editing.value = row
  editorError.value = ''
  draft.value = ''
  loaded.value = ''
  loadingEditor.value = true
  try {
    const answer = await forebrainApi.memoryFileRead(scope.value, row.path, projectIdOf.value)
    draft.value = answer.content
    loaded.value = answer.content
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    loadingEditor.value = false
  }
}

function closeEditor(): void {
  if (saving.value) return
  editing.value = null
  draft.value = ''
  loaded.value = ''
  editorError.value = ''
}
```
Replace:
```ts
const editing = ref<MemoryFileRecord | null>(null)
const draft = ref('')
/** The bytes the draft started from: saving is refused until they differ. */
const loaded = ref('')
const loadingEditor = ref(false)
const editorError = ref('')
const saving = ref(false)

/** The library and the file the open editor was read from: a save or a delete
 *  writes here, never to whatever library the page shows later. */
const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)
/** The newest read's number: an answer older than it is dropped instead of
 *  landing in whichever editor is open now. */
let openSeq = 0

const dirty = computed(() => editing.value !== null && !loadingEditor.value && draft.value !== loaded.value)

async function openFile(row: MemoryFileRecord): Promise<void> {
  if (saving.value) return
  const context = { scope: scope.value, projectId: projectIdOf.value, path: row.path }
  const seq = ++openSeq
  openedContext.value = context
  editing.value = row
  editorError.value = ''
  draft.value = ''
  loaded.value = ''
  loadingEditor.value = true
  try {
    const answer = await forebrainApi.memoryFileRead(context.scope, context.path, context.projectId)
    if (seq !== openSeq || editing.value?.path !== row.path) return
    draft.value = answer.content
    loaded.value = answer.content
  } catch (cause) {
    if (seq !== openSeq || editing.value?.path !== row.path) return
    editorError.value = getErrorMessage(cause)
  } finally {
    if (seq === openSeq) loadingEditor.value = false
  }
}

/** Put the editor away and drop any read still on its way. */
function resetEditor(): void {
  openSeq += 1
  editing.value = null
  openedContext.value = null
  draft.value = ''
  loaded.value = ''
  editorError.value = ''
  loadingEditor.value = false
}

function closeEditor(): void {
  if (saving.value) return
  resetEditor()
}
```

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```ts
async function saveEditor(): Promise<void> {
  const row = editing.value
  if (!row || !dirty.value || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(scope.value, row.path, draft.value, projectIdOf.value)
    editing.value = null
    notice.value = t('memories.savedFile', { path: row.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function clearCore(): Promise<void> {
  const row = editing.value
  if (!row || !row.core || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(scope.value, row.path, '', projectIdOf.value)
    editing.value = null
    notice.value = t('memories.emptiedFile', { path: row.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function deleteNote(): Promise<void> {
  const row = editing.value
  if (!row || row.core || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFilesDelete(scope.value, [row.path], projectIdOf.value)
    editing.value = null
    notice.value = t('memories.deletedFile', { path: row.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}
```
Replace:
```ts
async function saveEditor(): Promise<void> {
  const context = openedContext.value
  if (!context || editing.value?.path !== context.path || !dirty.value || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(context.scope, context.path, draft.value, context.projectId)
    resetEditor()
    notice.value = t('memories.savedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function clearCore(): Promise<void> {
  const row = editing.value
  const context = openedContext.value
  if (!row || !row.core || !context || context.path !== row.path || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFileWrite(context.scope, context.path, '', context.projectId)
    resetEditor()
    notice.value = t('memories.emptiedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}

async function deleteNote(): Promise<void> {
  const row = editing.value
  const context = openedContext.value
  if (!row || row.core || !context || context.path !== row.path || saving.value) return
  saving.value = true
  editorError.value = ''
  pageError.value = ''
  try {
    await forebrainApi.memoryFilesDelete(context.scope, [context.path], context.projectId)
    resetEditor()
    notice.value = t('memories.deletedFile', { path: context.path })
    await reload()
  } catch (cause) {
    editorError.value = getErrorMessage(cause)
  } finally {
    saving.value = false
  }
}
```

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```ts
const resetOpen = ref(false)
const resetting = ref(false)
const resetCancelRef = ref<HTMLButtonElement | null>(null)

// The dialog's first stop is Cancel: Enter where the hands already are must
// not be the key that clears a scope.
watch(resetOpen, (open) => {
  if (!open) return
  void nextTick(() => resetCancelRef.value?.focus())
})

async function resetScope(): Promise<void> {
  if (resetting.value) return
  resetting.value = true
  pageError.value = ''
  try {
    if (scope.value === 'project') {
      await forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })
    } else {
      await forebrainApi.resetMemories({ scope: 'global' })
    }
    resetOpen.value = false
    notice.value = t('memories.resetDone')
    await reload()
  } catch (cause) {
    pageError.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}
```
Replace:
```ts
const resetOpen = ref(false)
const resetting = ref(false)
/** A failed reset says so inside the dialog that asked, not on the page
 *  behind its mask. */
const resetError = ref('')
const resetCancelRef = ref<HTMLButtonElement | null>(null)

// The dialog's first stop is Cancel: Enter where the hands already are must
// not be the key that clears a scope.
watch(resetOpen, (open) => {
  resetError.value = ''
  if (!open) return
  void nextTick(() => resetCancelRef.value?.focus())
})

async function resetScope(): Promise<void> {
  if (resetting.value) return
  resetting.value = true
  resetError.value = ''
  pageError.value = ''
  try {
    if (scope.value === 'project') {
      await forebrainApi.resetMemories({ scope: 'project', projectId: props.projectId })
    } else {
      await forebrainApi.resetMemories({ scope: 'global' })
    }
    resetOpen.value = false
    notice.value = t('memories.resetDone')
    await reload()
  } catch (cause) {
    resetError.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}

// A new library on screen leaves nothing of the last one behind: no notice
// from the old scope, no reset dialog naming it, and no editor that could
// still be saved into it.
watch(scopeContext, () => {
  notice.value = ''
  pageError.value = ''
  resetOpen.value = false
  const opened = openedContext.value
  if (opened && libraryKey(opened.scope, opened.projectId) !== scopeContext.value) closeEditor()
})
```

**Verify（绿 + 回归）**:

```bash
set -o pipefail
cd editors/vscode/webview
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan614-test.log 2>&1
rc=$?
echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan614-test.log
grep -c 'FAIL' /tmp/plan614-test.log || true
if [ "$rc" -ne 0 ]; then echo "STOP: 绿态 vitest 退出码不是 0，实得 $rc"; exit 1; fi
if ! grep -qF 'Test Files  1 passed (1)' /tmp/plan614-test.log; then echo "STOP: Test Files 行不是 1 passed (1)"; exit 1; fi
if ! grep -qF 'Tests  21 passed (21)' /tmp/plan614-test.log; then echo "STOP: 绿态汇总行不是 Tests  21 passed (21)"; exit 1; fi
if grep -qF 'FAIL' /tmp/plan614-test.log; then echo "STOP: 绿态日志出现 FAIL"; exit 1; fi
NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan614-reg.log 2>&1
rc=$?
echo "reg-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan614-reg.log
if [ "$rc" -ne 0 ]; then echo "STOP: 回归 vitest 退出码不是 0，实得 $rc"; exit 1; fi
if ! grep -qF 'Tests  54 passed (54)' /tmp/plan614-reg.log; then echo "STOP: 回归汇总行不是 Tests  54 passed (54)"; exit 1; fi
if grep -qF 'FAIL' /tmp/plan614-reg.log; then echo "STOP: 回归日志出现 FAIL"; exit 1; fi
pnpm exec vue-tsc --noEmit --incremental false
rc=$?
echo "tsc-exit=$rc"
if [ "$rc" -ne 0 ]; then echo "STOP: vue-tsc 退出码不是 0（附其输出）"; exit 1; fi
echo "GREEN-OK"
```

期望：末行 `GREEN-OK`、整段退出码 `0`；`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  21 passed (21)`（11 旧 + 10 新；`grep -c 'FAIL'` 为 `0`）；`reg-exit=0`、`Test Files  2 passed (2)`、`Tests  54 passed (54)`、`FAIL` 为 `0`；`tsc-exit=0` 且无输出。

实测调用序列（绿态）：挂载 `{projectId:'', hasProjectScope:false}` → `memoryFilesPage` 1 次 `{scope:'global'}`；`setProps({projectId:'prj_A', hasProjectScope:true})` → 经 filters watch 只发 1 次 `{scope:'project', projectId:'prj_A'}`（合计 2 次，没有双发）；手选 global 后再来 `hasProjectScope:true` → 不新发请求（合计 1 次）；`projectId` A→B → 1 次 `{scope:'project', projectId:'prj_B'}` 且旧编辑器被关掉、`notice` 清空；保存挂起中 A→B 且保存失败后，重试保存 / 删除 / 清空仍发 `prj_A`。

### Step 5: 收尾核对（只读命令，不改文件）

```bash
set -o pipefail
git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
git diff --stat -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
T=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue
TT=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
grep -cF "watch(scopeContext, () => {" "$T"
grep -cF "const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)" "$T"
grep -cF "resetError.value = getErrorMessage(cause)" "$T"
grep -cF "data-testid=\"memories-reset-error\"" "$T"
grep -cF 'class="fh-dialog-acts"' "$T"
grep -cF 'data-testid="memories-editor"' "$T"
grep -cF '，{{ sizeLabel(row.sizeBytes) }}' "$T"
grep -c "^  it(" "$TT"
[ "$(grep -cF 'watch(scopeContext, () => {' "$T")" = "1" ] || { echo "STOP: watch(scopeContext 计数不是 1"; exit 1; }
[ "$(grep -cF "const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)" "$T")" = "1" ] || { echo "STOP: openedContext 声明行不是 1"; exit 1; }
[ "$(grep -cF 'resetError.value = getErrorMessage(cause)' "$T")" = "1" ] || { echo "STOP: resetError catch 不是 1"; exit 1; }
[ "$(grep -cF 'data-testid="memories-reset-error"' "$T")" = "1" ] || { echo "STOP: memories-reset-error 不是 1"; exit 1; }
[ "$(grep -cF 'class="fh-dialog-acts"' "$T")" = "3" ] || { echo "STOP: fh-dialog-acts 不是 3"; exit 1; }
[ "$(grep -cF 'data-testid="memories-editor"' "$T")" = "1" ] || { echo "STOP: memories-editor 不是 1"; exit 1; }
[ "$(grep -cF '，{{ sizeLabel(row.sizeBytes) }}' "$T")" = "1" ] || { echo "STOP: 行 meta 全角逗号行不是 1"; exit 1; }
[ "$(grep -c '^  it(' "$TT")" = "21" ] || { echo "STOP: 测试用例数不是 21"; exit 1; }
echo "STEP5-OK"
```

期望：末行 `STEP5-OK`、整段退出码 `0`；`git status` 只列这两个文件（或已提交的干净状态）；`watch(scopeContext` = `1`；`openedContext` 声明行 = `1`；`resetError.value = getErrorMessage(cause)` = `1`；`memories-reset-error` = `1`；`fh-dialog-acts` = `3`（三个 footer 原样）；`memories-editor` = `1`；全角逗号行 meta = `1`（未动计划 622 的区域）；测试文件 `it(` 数 = `21`（11 旧 + 10 新）。任何额外文件出现 → **STOP 3**。

## Test plan

新增 10 个用例（`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`，都挂在 `describe('MemoriesSettingsPage', …)` 内），全部走真实组件挂载（`mountPage` + `InlineTeleport`，沿用 `pageMock` / `file` 夹具与现有 `opens a note in the editor…` 的 mock 方式）：

1. `follows the workspace target that arrives after the page mounted` —— F36 正常路径（晚到目标）：挂 `{projectId:'', hasProjectScope:false}` 断言首读 `{scope:'global'}`；`setProps({projectId:'prj_A', hasProjectScope:true})` 后项目页签 `aria-selected='true'`、global `'false'`、最后一次 `memoryFilesPage` 为 `{scope:'project', projectId:'prj_A'}`、总次数恰 2（证明 props watch 走 filters watch 单发、不与 `onMounted` 重复）。
2. `moves the list, the open file and the reset to the new project when the target changes` —— F36 运行期切项目：在 `prj_A` 保存一次（实参 `('project', path, 'edited in A\n', 'prj_A')`，出现 `已保存` 通知）→ 重新打开编辑器 → `setProps({projectId:'prj_B'})` → 编辑器关闭、旧通知消失、列表最后请求 `{scope:'project', projectId:'prj_B'}`；在 B 重新打开同一路径保存得 `prj_B`；reset 实参 `{scope:'project', projectId:'prj_B'}`。
3. `lets a scope picked before the target arrives outrank the arriving project tab` —— F36 边界（用户优先权）：`{projectId:'', hasProjectScope:false}` 下点 global 页签（此时已是选中态，仍算手选）→ `setProps({projectId:'prj_A', hasProjectScope:true})` → global 仍 `aria-selected='true'`、project `'false'`、最后请求仍 `{scope:'global'}` 且不带 `projectId`、总次数仍 1（不因目标到达发新请求）。
4. `keeps the newer file when a slower read of the last one answers late` —— F37 乱序读：两个 deferred 读；先点 A 再点 B，先回 B 正文（`'b body\n'`）→ 文本域为 B 正文；再回 A 正文 → 文本域仍为 B、Save 仍 disabled（不被晚到答案搅脏）；改一字保存写 `('project', b.path, 'b edited\n', 'p1')`。
5. `never lets a read from a closed editor land in the next file` —— F37 关闭作废在途读：点 A（deferred）→ 点 `memories-editor-cancel` → 编辑器消失 → 点 B（deferred）→ 回 A 正文 → 文本域为 `''`（A 的答案没落进 B）；回 B 正文 → 文本域 `'b body\n'`。
6. `closes the open file when the scope changes so nothing is saved into the other library` —— F37 切 scope 关编辑器：打开行、改草稿、点 `memories-scope-global` → 编辑器不存在、`memoryFileWrite` 未被调用。
7. `keeps writing the file to the library it was opened from when the target moves mid-save` —— F37 快照生效（可达路径）：`prj_A` 打开并改草稿，点保存（第一次 write 挂起，实参 `prj_A`）→ `setProps({projectId:'prj_B'})` → saving 中编辑器不关 → 让第一次保存失败（错误 `HTTP 503` 显示在 `memories-editor-error`）→ 再点保存 → 第二次 write 仍是 `('project', path, 'edited in A\n', 'prj_A')`（走 `openedContext` 快照，不是实时 B）。
8. `shows a failed reset inside the dialog and keeps it open until a retry succeeds` —— F43 失败路径 + 恢复路径：`resetMemories` 先 reject `new Error('HTTP 503')` 后 resolve `{ok:true, scope:'project'}`；确认后 `memories-reset-dialog` 仍在且其内 `memories-reset-error` 文本含 `HTTP 503`，页面级 `memories-page-error` 不存在；点取消关窗、再开窗时无 `memories-reset-error`；重试确认后 `resetMemories` 共 2 次、弹窗关闭、`memories-notice` 含 `记忆已重置。`。
9. `deletes a note in the library it was opened from when the target moves before the retry` —— F37 删除路径快照（可达路径）：`prj_A` 打开普通笔记、改草稿、点保存（第一次 write 挂起）→ `setProps({projectId:'prj_B'})`（saving 中编辑器不关）→ 第一次保存 reject `HTTP 503`（`memories-editor-error` 显示）→ 点 `memories-editor-delete` → `memoryFilesDelete` 实参为 `('project', [row.path], 'prj_A')`。把 `deleteNote` 的 `context.scope`/`context.projectId` 改回实时 `scope.value`/`projectIdOf.value` 时此用例变红（实收 `prj_B`）。
10. `empties a core file in the library it was opened from when the target moves before the retry` —— F37 清空路径快照（可达路径）：`MEMORY.md`（`core: true`）同场景：保存挂起 → `setProps({projectId:'prj_B'})` → 保存 reject `HTTP 503` → 点 `memories-editor-clear` → 第二次 `memoryFileWrite` 实参为 `('project', 'MEMORY.md', '', 'prj_A')`。把 `clearCore` 的实参改回实时值此用例变红（实收 `prj_B`）。

回归（只读）：`editors/vscode/webview/src/App.test.ts`（49 例，VS Code 宿主整体）与 `src/components/settings/SettingsWorkbench.test.ts`（5 例，另一处透传 props 的宿主）必须全绿；`vue-tsc --noEmit --incremental false` 通过。未覆及的路径：真实 VS Code webview 里 `transport.onWorkspace` 的时序（用 `setProps` 模拟 `App.vue:591-600` 两个 computed 的变化）；`createNote`/`pathTaken` 仍用页面实时 scope（Owner decisions 7 已写明不改）。

## Done criteria

- [ ] `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` 只出现这两个路径（或提交后为空），且 `git status --porcelain -- frontend/src/composables/useServerList.ts frontend/src/components/common/ForebrainModal.vue editors/vscode/webview/src/App.vue editors/vscode/webview/src/components/settings/SettingsPages.vue editors/vscode/webview/src/components/settings/SettingsWorkbench.vue` 为空。
- [ ] `grep -cF "watch(" editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue` = `3`（`watch(resetOpen`、props watch、`watch(scopeContext`）；`grep -cF "let userPickedScope = false" …` = `1`；`grep -cF "const openedContext = ref<{ scope: 'project' | 'global'; projectId?: string; path: string } | null>(null)" …` = `1`；`grep -cF "let openSeq = 0" …` = `1`；`grep -cF "resetError.value = getErrorMessage(cause)" …` = `1`；`grep -cF 'data-testid="memories-reset-error"' …` = `1`；`grep -c '^  it(' editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` = `21`（11 旧 + 10 新）。
- [ ] 计划 622 区域原样：`grep -cF 'class="fh-dialog-acts"' …` = `3`、`grep -cF '，{{ sizeLabel(row.sizeBytes) }}' …` = `1`、`grep -cF 'data-testid="memories-editor"' …` = `1`、`grep -cF '<div data-testid="memories-editor">' …` = `1`。
- [ ] 焦点测试（自包含单段 bash：自己跑 `NO_COLOR=1` 落本次日志、判 vitest 退出码与文本、不依赖任何其它步骤的日志）：
  ```bash
  cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan614-done-test.log 2>&1 && grep -qF 'Test Files  1 passed (1)' /tmp/plan614-done-test.log && grep -qF 'Tests  21 passed (21)' /tmp/plan614-done-test.log && ! grep -qF 'FAIL' /tmp/plan614-done-test.log
  ```
  整段退出码 `0`（`&&` 链首条即是 vitest 自身，失败会短路）。
- [ ] 相邻回归（同样自包含）：
  ```bash
  cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan614-done-reg.log 2>&1 && grep -qF 'Test Files  2 passed (2)' /tmp/plan614-done-reg.log && grep -qF 'Tests  54 passed (54)' /tmp/plan614-done-reg.log && ! grep -qF 'FAIL' /tmp/plan614-done-reg.log
  ```
  整段退出码 `0`。
- [ ] `cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且无输出。

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` 摘录不符（内容漂移，而非仅行号移动），或 `git status` 显示这两个目标文件已有别人未提交的改动。
2. 前置计划契约缺失（本计划 Depends on none；若发现 `useServerList` 的 `filters` watch / `firstPage` 行为与 `Current state` 不符，例如被别的计划改掉，立即停）。
3. 需要修改 Out of scope 文件（尤其 `useServerList.ts`、`ForebrainModal.vue`、`App.vue`、`SettingsPages.vue`、`SettingsWorkbench.vue`）才能让测试通过。
4. 发现 `MemoriesSettingsPage.vue` 已有计划 622 的痕迹：`<div data-testid="memories-editor">` 容器或三个 `<div class="fh-dialog-acts">` footer 上出现了新增的 `fhs inline` 类改动，或行 meta（`更新于 …，…` 那行）被拆成多个 `<span>` / 加上 `fhs` 相关类 —— `plans.json` 里 622 声明 Depends on 本计划，先见 622 痕迹即执行顺序异常，先报告（基线里 reset 弹窗与 new-note 弹窗本来就带 `class="fhs inline"` 是合法的，不算痕迹）。
5. 同一 Verify 修复一次后第二次仍失败，或红态失败不是 `Test plan` / Step 1 列出的断言关键字（附两次完整输出与 `/tmp/plan614-*.log`）。
6. 回归失败点落在非本计划改动的文件（如 `App.test.ts`、`SettingsWorkbench.test.ts` 的既有用例）——原样上报，不修、不回退、不绕过。

## Maintenance notes

- 请求次数/延迟：props watch 只赋 `filters.value`，由 `useServerList` 的 filters watch 发一次 `load()`；`onMounted` 仍只有首读 1 次；`projectId` 同值或 global 作用域下改 `projectId` 不发新请求；手动切 scope 与自动切换不会重复（`scopeFilters()` 相等时不赋值）。`useServerList` 的 `latest` 序号守卫继续丢弃旧答案。
- 并发/竞态：编辑器读请求用 `openSeq` 单调递增作废；保存/清空/删除全部走 `openedContext` 快照（`saving` 中 `openFile` 与 `closeEditor` 都被挡住；`scopeContext` 变化时若 saving 则编辑器不关，那次保存仍发原库，失败后重试仍发原库）。`resetOpen` 在库身份变化时关闭，确认按钮不可能对着已换掉的目标。
- 未修/刻意延后：`createNote`/`pathTaken` 仍用页面当前 `scope.value`（新笔记弹窗开着时切库的行为未纳入本契约；Owner decisions 7）；`ForebrainModal` 的 `:modal="false"` 无 focus trap 是共享弹窗契约，本计划只通过「切库即关编辑器」把可误触发的路径关掉，不改共享组件。
- 跨平台：纯 Vue 组件状态与请求参数，无路径/平台分支；Windows/macOS/Linux 行为一致。
- 回滚：单提交回退即可，无数据/存储结构变更。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/scratch/a614`（`python3 /tmp/memory-plans-gen/mktree.py scratch/a614 --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe --vsc`，基线 `7d193fea`）；机械回放在另建的干净副本 `/private/tmp/memory-plans-gen/scratch/r614`（同命令，同基线树）。第 1 轮修订后的全部实测在全新的干净树 `/private/tmp/memory-plans-gen/scratch/rv614`（同 `mktree.py --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe --vsc`）重跑（见下方「修订记录」）；三个树均已删除。
- **回放（绿态全量）**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/614-vscode-memories-settings-state-guards.md --tree /private/tmp/memory-plans-gen/scratch/rv614` → 7 块全部应用、无报错；`replay.py --list-blocks` 输出 7 个块（1 个 test EDIT + 6 个 .vue EDIT）；块 1 的 Replace 产出即 `rv614` 的测试文件（21 个 `it(`：11 旧 + 10 新），与 `--upto-block 1` 后保存的测试文件 `diff -q` 一致。
- **红态（`--upto-block 1`，只打测试补丁）**：在干净副本上 `replay.py --upto-block 1` → 计划 Step 1 的 Verify 块整段实跑（scratch 沙箱里把 `pnpm exec vitest run` 换成 `pnpm exec vitest run --config vitest.scratch.mts`，其余逐字照抄）→ `vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  9 failed | 12 passed (21)`、`grep -c 'FAIL'` 为 `9`，块末打印 `RED-OK`、整段退出码 `0`（`rc` 判据 `[ "$rc" -ne 1 ]` 成立）。失败用例名与原文关键行：
  - `MemoriesSettingsPage > follows the workspace target that arrives after the page mounted`：`AssertionError: expected 'false' to be 'true' // Object.is equality`（`memories-scope-project` 的 `aria-selected`）；
  - `MemoriesSettingsPage > moves the list, the open file and the reset to the new project when the target changes`：`AssertionError: expected true to be false // Object.is equality`（`memories-editor` 仍在）；
  - `MemoriesSettingsPage > keeps the newer file when a slower read of the last one answers late`：`AssertionError: expected 'a body\n' to be 'b body\n' // Object.is equality`；
  - `MemoriesSettingsPage > never lets a read from a closed editor land in the next file`：`AssertionError: expected 'a body\n' to be '' // Object.is equality`；
  - `MemoriesSettingsPage > closes the open file when the scope changes so nothing is saved into the other library`：`AssertionError: expected true to be false // Object.is equality`；
  - `MemoriesSettingsPage > keeps writing the file to the library it was opened from when the target moves mid-save`：`AssertionError: expected last "memoryFileWrite" call to have been called with [ 'project', …(3) ]`（第二次 write 带 `prj_B`）；
  - `MemoriesSettingsPage > deletes a note in the library it was opened from when the target moves before the retry`：`AssertionError: expected "memoryFilesDelete" to be called with arguments: [ 'project', …(2) ]`（实收第 3 项 `prj_B`，期望 `prj_A`）；
  - `MemoriesSettingsPage > empties a core file in the library it was opened from when the target moves before the retry`：`AssertionError: expected last "memoryFileWrite" call to have been called with [ 'project', 'MEMORY.md', '', 'prj_A' ]`（实收 `prj_B`）；
  - `MemoriesSettingsPage > shows a failed reset inside the dialog and keeps it open until a retry succeeds`：`Error: Unable to get [data-testid="memories-reset-dialog"] [data-testid="memories-reset-error"] within: …`（同次输出里可见弹窗外的 `<p class="ferr" data-testid="memories-page-error">HTTP 503</p>`）；
  - 守门用例 `lets a scope picked before the target arrives outrank the arriving project tab` 与 11 条旧用例通过（`12 passed`）。不是编译错误、不是 `no tests to run`。
- **绿态（全量 7 块）**：计划 Step 4 的 Verify 块整段实跑（scratch 沙箱里加 `--config vitest.scratch.mts`，`vue-tsc` 加 `-p tsconfig.scratch-check.json`，其余逐字照抄）→ `vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  21 passed (21)`、`FAIL` 为 `0`；`reg-exit=0`、`Test Files  2 passed (2)`、`Tests  54 passed (54)`（App 49 + SettingsWorkbench 5）、`FAIL` 为 `0`；`tsc-exit=0`（无输出）；末行 `GREEN-OK`、整段退出码 `0`。`NO_COLOR=1` 下日志确为无 ANSI 的 `Test Files  1 passed (1)` / `Tests  21 passed (21)` / `Tests  54 passed (54)` 文本（`grep -qF` 逐条实测命中）。
- **类型检查**：scratch 树里直接跑 `pnpm exec vue-tsc --noEmit --incremental false` 会因 scratch 的 `ai-elements-vue` 软链让 `@repo/shadcn-vue` 找不到包内依赖（`reka-ui`/`@vueuse/core`）而报 285 条与本次改动无关的环境错误（272 条落在 `ai-elements-vue/**`，13 条落在 `frontend/src/**` 既有文件的隐式 any / 缺失依赖类型，**没有任何一条落在 `MemoriesSettingsPage.vue` / `MemoriesSettingsPage.test.ts` 上**）。用只在 scratch 存的临时 tsconfig（把 `@repo/elements`、`@repo/shadcn-vue` 指回已安装依赖的主检出 `ai-elements-vue` 路径，其余不变）跑 `pnpm exec vue-tsc --noEmit --incremental false -p tsconfig.scratch-check.json` → 起草树 `scratch/a614`、机械回放树 `scratch/r614` 与修订树 `scratch/rv614`（21 用例版）都是 **exit 0、0 条 error**。作为基线对照，在主检出只读跑 `cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false` → exit 0、无输出（0 条 error），主检出 `git status --porcelain -- frontend editors` 前后一致（仍只有既有的 `MemoryRecallPopover.test.ts`/`memoryRecall.ts` 两个未提交修改）。因此执行器必须在真正 worktree（完整 node_modules）里跑 `pnpm exec vue-tsc --noEmit --incremental false` 并看到 exit 0 无输出。
- **反证（mutation，21 用例版）**：在绿态副本上做三次：①把新增的 props `watch(() => [props.hasProjectScope, props.projectId] as const, …)` 整段删掉重跑 `MemoriesSettingsPage.test.ts` → `Tests  2 failed | 19 passed (21)`，失败正是 `follows the workspace target that arrives after the page mounted` 与 `moves the list, the open file and the reset to the new project when the target changes`；②把 `saveEditor` 的 `context.scope, context.path, …, context.projectId` 换回实时 `scope.value` / `projectIdOf.value` 重跑 → `Tests  1 failed | 20 passed (21)`，失败正是 `keeps writing the file to the library it was opened from when the target moves mid-save`（`expected last "memoryFileWrite" call …`）；③把 `clearCore` 的 `context.scope`/`context.projectId` 与 `deleteNote` 的 `context.scope`/`context.projectId` 都换回实时 `scope.value` / `projectIdOf.value` 重跑 → `Tests  2 failed | 19 passed (21)`，失败**恰是**新增的两条 `deletes a note in the library it was opened from when the target moves before the retry` 与 `empties a core file in the library it was opened from when the target moves before the retry`（原文 `expected "memoryFilesDelete" to be called with arguments: [ 'project', …(2) ]`、`expected last "memoryFileWrite" call to have been called with [ 'project', 'MEMORY.md', '', 'prj_A' ]`）。三次各自随后恢复绿态文件复跑 `Tests  21 passed (21)` 全绿。
- **测试片段三问自检**：① helper 签名实读：`mountPage(overrides)` 可覆盖 `projectId`/`hasProjectScope`（`:53-62`）；`pageMock` 返回 spy，可在其上断言调用次数与参数（`:40-51`）；`file()` 的 `MemoryFileRecord` 字段与 `forebrainApi.memoryFileRead` 返回的 `MemoryFileContent = { path, content, core }`（`api.ts:2597`）实读一致，deferred 的 resolve 值按此结构写；`nextTick` 已在测试文件 import；模板里删除按钮 `data-testid="memories-editor-delete"`（普通笔记）、清空按钮 `data-testid="memories-editor-clear"`（`editing?.core` 时）与错误行 `memories-editor-error` 均实读确认，`saving=false` 后按钮可点。② 触发前置：F36 用 `setProps` 复刻 `App.vue:591-600` 的 computed 先 `false` 后 `true` / 换项目；F37 用两个 deferred 读复刻乱序；`keeps writing…mid-save`、`deletes a note…before the retry`、`empties a core file…before the retry` 三例都用「第一次 write 挂起 → setProps 切项目 → reject 失败 → 重试保存/点删除/点清空」复刻 `saving` 中切库的可达路径（失败后编辑器不关、`saving` 回 false，按钮确实可点）。③ mock 不顶掉被测对象：`pageMock` 只替换 `memoryFilesPage`；`InlineTeleport` 只换 Teleport 渲染位置，不改组件状态与请求路径；`document.activeElement` 焦点断言沿用现有 `resets the scope it names…` 写法。
- **未跑/无法在此环境跑**：真实 VS Code webview 里 `transport.onWorkspace` 的时序端到端（由 `setProps` 覆盖语义）；全仓 `pnpm test` 全量（只跑本计划文件与两个相邻回归文件）；Windows 真机（纯前端状态逻辑，无平台分支）。

### 修订记录（第 1 轮评审后）

**结论**：REVISE（1 MAJOR + 2 MINOR）三条已全部修订并重跑验证；`--list-blocks` 仍 **7 块**（`K_red=1` / `K_total=7`），块 2–7 的生产代码 EDIT 文本逐字未改，只扩了块 1 的 Replace 文本并把 Verify/Done 判据改成带退出码门的自包含写法。

1. **CR614-01（MAJOR：`clearCore`/`deleteNote` 快照未被测试钉住）** — 已修：
   - 块 1 Replace 追加两例（不新增块）：`deletes a note in the library it was opened from when the target moves before the retry`、`empties a core file in the library it was opened from when the target moves before the retry`。两例都走「`prj_A` 打开文件 → 改草稿 → 首次保存挂起（`memoryFileWrite` `mockImplementationOnce` deferred）→ `setProps({projectId:'prj_B'})`（saving 中编辑器不关）→ 首次保存 reject `HTTP 503`（`memories-editor-error` 显示、`saving` 回 false、编辑器仍开着 A 的文件）→ 点 `memories-editor-delete` / `memories-editor-clear`」；断言末次 `memoryFilesDelete('project', [row.path], 'prj_A')` 与 `memoryFileWrite('project', 'MEMORY.md', '', 'prj_A')`（`write` 共 2 次）。评审探针给出的触发顺序在该实现下按钮可达且点击有效（绿态全过，非放宽断言）。
   - 实跑（新树 `rv614`）：`--upto-block 1` → `vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  9 failed | 12 passed (21)`、`grep -c 'FAIL'` = `9`（原 7 条 + 新 2 条；新两条失败原文：`AssertionError: expected "memoryFilesDelete" to be called with arguments: [ 'project', …(2) ]` 与 `AssertionError: expected last "memoryFileWrite" call to have been called with [ 'project', 'MEMORY.md', '', 'prj_A' ]`；守门用例与 11 条旧用例仍绿，`12 passed`）。全量回放 → `Tests  21 passed (21)`、`FAIL` = 0；相邻回归 `src/App.test.ts src/components/settings/SettingsWorkbench.test.ts` → `Test Files  2 passed (2)`、`Tests  54 passed (54)`。
   - Mutation：把 `clearCore` 的 `context.scope`/`context.projectId` 与 `deleteNote` 的同样两处同时改回实时 `scope.value` / `projectIdOf.value` → `Tests  2 failed | 19 passed (21)`，失败**恰是**新增两例（并记录原文）；恢复后 `Tests  21 passed (21)`。另两处旧反证在 21 用例版重跑：删 props watch → `Tests  2 failed | 19 passed (21)`（`follows the workspace target…`、`moves the list, the open file…`）；`saveEditor` 改回实时 → `Tests  1 failed | 20 passed (21)`（`keeps writing…mid-save`）。
   - 同步更新：Step 1 / Step 4 / Step 5 的期望数字、`## Commands you will need` 表、`## Test plan`（8 → 10 条）、`## Done criteria`（19 → 21、新增 `^  it(` = 21 门）、`## Scope` 与 `Current state` 里「追加 8 个用例」的描述（改为 10、总 21）、`## Root cause and evidence` F37 症状 ④ 与 Owner decisions 3（写清三条写路径各由哪条用例钉住）。
2. **CR614-02（MINOR：`| tee` 无 pipefail / 末尾 `grep -c` 掩盖退出码 / Done 读旧日志且无 `NO_COLOR`）** — 已修：
   - 所有 Verify 块首行加 `set -o pipefail`，vitest 一律改成 `NO_COLOR=1 pnpm exec vitest run … > /tmp/plan614-<x>.log 2>&1; rc=$?; echo "vitest-exit=$rc"`（无管道，退出码取 `$?`），块末用 `if [ "$rc" -ne <期望> ]; then … exit 1; fi` + `grep -qF '<精确汇总行>'` 显式门收尾，通过时末行打印 `RED-OK` / `STEP2-OK` / `STEP3-OK` / `GREEN-OK` / `STEP5-OK`；`grep -c 'FAIL'` 写成 `grep -c 'FAIL' … || true` 只作展示、不再充当退出码门（红态期望值 9，绿态 0，写进正文判据）。Step 2 的 diff 门改成内容门（`grep -cF '<p v-if="resetError" …>{{ resetError }}</p>'` 恰 1 行），避免 `git diff | grep -q` + `pipefail` 的 SIGPIPE 假红；`git diff --stat` 保留为参考输出（`|| true`）。
   - Step 1–5 五个 Verify 块逐块在 `rv614` 实跑（scratch 沙箱里只把 `pnpm exec vitest run` 加 `--config vitest.scratch.mts`、`vue-tsc` 加 `-p tsconfig.scratch-check.json`，其余逐字）：Step 1 红态打印 `vitest-exit=1`、`Tests  9 failed | 12 passed (21)`、`FAIL` 9、末行 `RED-OK`、整段退出码 `0`；Step 2 `STEP2-OK`（exit 0）；Step 3 `STEP3-OK`（exit 0，`watch(` 2 行）；Step 4 `vitest-exit=0`、`Tests  21 passed (21)`、`reg-exit=0`、`Tests  54 passed (54)`、`tsc-exit=0`、`GREEN-OK`（exit 0）；Step 5 `STEP5-OK`（exit 0）。
   - Done criteria 两条测试门改成**自包含单段 bash**：各自 `NO_COLOR=1 pnpm exec vitest run … > /tmp/plan614-done-<x>.log 2>&1 && grep -qF 'Test Files  … passed (…)' … && grep -qF 'Tests  21 passed (21)' … && ! grep -qF 'FAIL' …`（回归门为 `Tests  54 passed (54)`）；`&&` 链首条就是 vitest 自身，退出码短路，不再读任何其它步骤的日志。两条命令在 `rv614` 实跑整段退出码 `0`（`done-test-chain=0`、`done-reg-chain=0`）。
   - `NO_COLOR=1` 日志行文本已实读后写进判据：` Test Files  1 passed (1)`、`      Tests  21 passed (21)`、` Test Files  2 passed (2)`、`      Tests  54 passed (54)`；绿态日志 `grep -c 'FAIL'` = 0（`grep -qF` 逐条命中）。
   - Done 里全部 grep 判据在最终回放树逐条实跑命中：`watch(`=3、`let userPickedScope = false`=1、`openedContext` 声明=1、`let openSeq = 0`=1、`resetError.value = getErrorMessage(cause)`=1、`data-testid="memories-reset-error"`=1、`^  it(`=21、`class="fh-dialog-acts"`=3、`，{{ sizeLabel(row.sizeBytes) }}`=1、`data-testid="memories-editor"`=1、`<div data-testid="memories-editor">`=1、`watch(scopeContext, () => {`=1。
3. **CR614-03（MINOR：行 14 与 STOP 4 / Done 矛盾）** — 已修：Drift check 第 3 条删去「已被 622 改过按后续计划已合入属预期继续」的例外，改为「`plans.json` 里 622 声明 Depends on 614，执行本计划时 622 尚未合入；发现 `:90`/`:121`/`:205` 等 622 区域已被改过（顺序异常）→ **STOP 4**，其余锚点内容对不上 → STOP 1」；STOP 4 收窄为「`<div data-testid="memories-editor">` 容器或三个 `<div class="fh-dialog-acts">` footer 上出现新增的 `fhs inline` 类改动，或行 meta（`更新于 …，…`）被拆成多个 `<span>` / 加上 `fhs` 相关类」，并注明基线 reset 弹窗与 new-note 弹窗本来就带 `class="fhs inline"` 是合法的、不算痕迹。

**修订后仍不变的项**：`--list-blocks` 仍 7 块（1 test EDIT + 6 .vue EDIT），`K_red=1` / `K_total=7`；块 2–7 的生产代码 EDIT 文本逐字未改；In scope / Out of scope 未扩（仍只 `MemoriesSettingsPage.vue` 与 `MemoriesSettingsPage.test.ts`）；未触碰 `plans/615-memory-recall-popover-key-scroll.md` 与任何主仓源码/配置/README；本次修订的临时树 `rv614` 与临时日志已删。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`（CR614-01 MAJOR：`clearCore`/`deleteNote` 快照未被测试钉住；CR614-02 MINOR：Verify/Done 退出码与日志判据；CR614-03 MINOR：drift 622 例外与 STOP 4 矛盾）。评审在干净树实跑红 `Tests 7 failed | 12 passed (19)`、绿 `19 passed (19)`、回归 `54 passed`、mutation 2 组。
- **修订**：块 1 追加 2 条真挂载用例（保存挂起→切 `prj_B`→reject→`memories-editor-delete`/`memories-editor-clear` 断言仍打 `prj_A`）；全部 Verify 改 `set -o pipefail` + `NO_COLOR=1` + 重定向日志 + 显式 `rc` 门（打印 RED-OK/STEP2-OK/…）；Done 两测试门自包含、Step 2 diff 改内容门；drift 删 622 例外改 STOP 4 并收窄措辞。
- **闭环复核（新独立评审员）**：`VERDICT: APPROVE`，**CR614-01/02/03 全部 CLOSED**。实跑：7 块/K_red=1；红 `--upto-block 1` `Tests 9 failed | 12 passed (21)`（含新增两例原文）；绿 `Tests 21 passed (21)`；回归 `54 passed`；mutation 把 `clearCore`+`deleteNote` 改回实时 → 恰新增 2 条红（`2 failed | 19 passed (21)`）；Step 1–5 Verify 块与 Done 自包含门逐字实跑通过（`RED-OK`/`STEP2-OK`/…/`done-test-chain=0`）；Done grep 计数逐条一致；`vue-tsc` scratch 树 291 条环境错 0 条落在 in-scope 文件（主检出只读基线 exit 0）。
- **评审新增 MINOR CR614-04（worktree 准备缺口，已按评审修法补齐）**：原 Commands 未写 worktree 侧 `node_modules` 软链准备（`frontend/node_modules`、`editors/vscode/webview/node_modules`、`ai-elements-vue/packages/{elements,shadcn-vue}/node_modules`）→ 本条已在上方 `## Commands you will need` 增补准备片段及 `../ai-elements-vue/**` 环境错说明（不写死 `/Users/...`）。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：真实 VS Code webview 端到端（由 `setProps` 语义覆盖）、真实 worktree 完整 node_modules 的 `vue-tsc` 绿态（评审只读边界；执行器照 Commands 在真 worktree 跑）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 21 PASS、相邻 `App.test.ts + SettingsWorkbench.test.ts` 54 PASS、`./node_modules/.bin/vue-tsc` exit 0 无输出；11 条 grep 门全中（`watch(` = 3、`userPickedScope` = 1、`openedContext` 声明 1、`openSeq` 1、`resetError` 与 `memories-reset-error` 各 1、622 区域 4 条计数原样）；out-of-scope 五文件零改动。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-614-vscode-settings-guards`，提交 `7e9c0c0e`（`fix(vscode): keep the memories settings page on the window's project and its editor on its own scope`）。
- **收口**：ff-only 落 dev `7e9c0c0e`（未 push）；worktree/分支已删。
- **环境备注**：`pnpm exec` 会对软链的 `node_modules` 打 `ERR_PNPM_CATALOG_ENTRY_NOT_FOUND_FOR_SPEC` 提示（环境噪声），直接调 `./node_modules/.bin/vue-tsc` 可绕开。
