# Plan 613: Web `MemoryFilesPanel` 编辑器慢读代次与保存中关闭守卫

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 原评审闭环 APPROVE)

> **Executor instructions**: 按步骤顺序执行，每步跑 Verify 命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时立刻停下报告（附完整输出），不要即兴发挥、不要顺手改相邻文件。
> **不要改 `plans/README.md` 与本计划文件**（由 reviewer 维护状态）。提交、DCO 与 footer 见 `## Git workflow`。
>
> **Drift check (run first)**:
> - `git status --porcelain -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts`：执行开始时只允许为空（若有改动先报告，不要覆盖别人的编辑）。
> - 对照下方 `Current state` 的逐段摘录：`MemoryFilesPanel.vue` 的 `openEditor` / `closeEditor` / `saveEditor` / `deleteFromEditor` 四个函数、`<Button … @click="closeEditor">{{ t('common.cancel') }}</Button>` 那一行、`import { computed, defineAsyncComponent, ref } from 'vue'` 那一行，以及 `MemoryFilesPanel.test.ts` 的 `mountPanel` helper 与文件末尾 `asks the page to reload after a delete, and says what it did` 用例的结尾三行。行号随后续改动只作参考；**内容摘录对不上 → STOP 1**。
> - 本计划 Depends on none。同批兄弟计划 612 只改 `ProjectMemory.vue` / `ProjectMemory.test.ts`，不触碰本计划文件；本计划不改 `MemoriesView.vue`（只读回归）。

## Status

- **Priority**: P0
- **Effort**: S
- **Risk**: LOW（只改一个记忆文件表格组件与它的测试；全部改动是组件内的代次号/守卫与一处按钮 `:disabled`，无接口/文案变更；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug（发现编号 **F35**：Web `MemoryFilesPanel` 编辑器竞态）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本批已定死的契约，执行器照做，不要另选方案）

1. **单一修法（三项组合，缺一不可）**：
   - 组件内 `let openSeq = 0` 读取代次；`openEditor` 每次 `const seq = ++openSeq`，并把调用时的 `scope`、`projectId`、`path` 一起捕获；读请求的**成功 / 失败 / finally 三段**都只在「`seq === openSeq` 且 `props.scope`/`props.projectId` 仍是调用时那对 且 `editing.value?.path === path`」时才写 `draft` / `editorError` / `loadingEditor` / `editorKey`；过期答案一概不碰任何状态。
   - 保存/删除中（`saving.value === true`）不允许换编辑对象或收起编辑器：`openEditor` 开头 `if (saving.value) return`，`closeEditor` 开头 `if (saving.value) return`，模板里编辑器弹窗的 Cancel 按钮补 `:disabled="saving"`（X、遮罩、Esc 都经 `@close="closeEditor"`，由函数内守卫挡住）。
   - `watch([() => props.scope, () => props.projectId], …)`：`openSeq += 1` 作废旧读请求；`saving.value` 为 false 时 `editing.value = null`（切 scope/项目不带着旧 scope 草稿，杜绝跨 scope 误写）；保存/删除中暂不收编辑器，等本次操作结束时由保存/删除路径自己收。
2. **保存/删除的收尾（无不可达分支）**：`saveEditor` / `deleteFromEditor` 在第一个 `await` 前捕获 `file = editing.value`；`await` 成功后**直接把 `editing.value` 置 `null`**（不能再调 `closeEditor()`——它已被 `saving` 守卫挡住，调它收不掉编辑器），`catch` 保持基线的 `editorError.value = getErrorMessage(e)`。**不加** `if (editing.value?.path === file.path)` 包装，也不加 `else emit('error', …)`：在 `saving` 守卫下 `await` 返回时 `editing` 必仍是本次操作的文件，那样的分支不可达（owner 规则：禁止为不可达状态写防御代码）。`emit('notice', …)` 与 `emit('reload')` 只要本次写入/删除确实成功就照发。
3. **`saveEditor` 的 scope 快照**：`saveEditor` 在 `saving.value = true` 之前 `const { scope, projectId } = props`，`memoryFileWrite(scope, file.path, draft.value, projectId)` 只用这份调用时快照（与 `openEditor` 捕获 `scope/projectId` 同形），不再在写请求参数里实时读 `props`。
4. **不加「未保存内容确认」弹窗**：Web 关窗不做 dirty 确认是预览原型定案；`closeEditor` 直接关，不改交互。也不把 `draft`/`dirty` 存在本地状态之外。
5. 不改 `FileEditor.vue`（测试里 stub 它）、不改 `MemoriesView.vue` / `ProjectMemory.vue`（只读回归）、不改任何 locale 文案与 API 客户端。
6. 不改列表、选择、删除行（`deleteOne`）、`sortBy`、`toggleSelect` 等既有行为。测试必须同时覆盖**保存**与**删除**两条在飞路径（以及两条失败路径）。
7. 补丁块顺序硬约束：所有测试块的块号必须连续在最前 `1..3`（`K_red = 3`），所有生产块在 `4..8`（`K_total = 8`），保证 `--upto-block 3` 严格等于「只加测试、未加生产」。

## Why this matters

记忆文件表格的行「编辑」打开的是同一个编辑器与同一份 `draft`。今天 `openEditor` 的读请求没有代次守卫：先点开文件 A（读请求慢）→ 关窗 → 打开文件 B（先返回）→ A 的读晚到，会把编辑器里的正文**替换成 A 的正文**（并把编辑器整个 remount 一次），用户再点「保存」，`memoryFileWrite` 就用 **B 的路径写入 A 的内容**——一条真实的数据写坏路径。反过来，A 的保存/删除还在飞时用户关窗并打开 B，A 的请求晚到会把 B 刚打开的编辑器直接关掉、并多发一次 `reload`；A 的读失败晚到则会把「read timed out」之类的错误显示在 B 的编辑器上。修好后编辑器永远只显示/保存最后一次打开的那个文件，保存/删除在飞期间不能被换掉或关掉，切 scope/项目也不会带着旧草稿。

## Root cause and evidence

发现编号 **F35**（Web `MemoryFilesPanel` 编辑器竞态）。逐环因果链（行号为基线 `7d193fea`）：

1. **打开没有代次**：`frontend/src/components/memory/MemoryFilesPanel.vue:226-241` 的 `openEditor(file)` 先 `editing.value = file`，再 `const data = await forebrainApi.memoryFileRead(props.scope, file.path, props.projectId)`，返回后**无条件**写 `draft.value = data.content`；`catch` 无条件写 `editorError.value = getErrorMessage(e)`；`finally` 无条件 `loadingEditor.value = false; editorKey.value += 1`（`editorKey` 让 `<FileEditor :key="editorKey" v-model="draft">` 整块 remount）。全程没有请求序号，也不核对答案是否属于当前打开的文件。
2. **关闭与保存/删除没有在飞约束**：`:243-245` `closeEditor()` 无条件 `editing.value = null`；`:247-262` `saveEditor()` 在 `await memoryFileWrite(...)` 之后无条件 `emit('notice', …)`、`closeEditor()`、`emit('reload')`，`catch` 写 `editorError`；`:264-291` `deleteFromEditor()` 同构（核心文件清空走 `memoryFileWrite(…, '')`，否则 `memoryFilesDelete`，结束时同样调 `closeEditor()`）。没有 `saving` 守卫，也没有「await 回来后编辑器是否还是同一个文件」的判断。
3. **症状一（慢读换正文→写错文件）**：开 A（读挂起）→ 点 X/Cancel 关 → 开 B（`editing = b.md`，`draft = ''`）→ B 读返回：`draft = 'B body'`、`editorKey += 1` → A 读晚到：无守卫 → `draft = 'A body'` 并再 `editorKey += 1`；编辑器里 `b.md` 的正文变成 A 的内容，点「保存」→ `saveEditor` 发 `memoryFileWrite('global', 'b.md', 'A body', undefined)`。
4. **症状二（保存/删除晚到的关闭）**：A 的保存或删除请求挂起时，用户点 X/Cancel 关窗（`closeEditor` 立刻把 `editing` 置 null）并打开 B；A 的 PUT/删除晚到 → `saveEditor`/`deleteFromEditor` 无条件 `closeEditor()` 把 B 的编辑器关掉 + `emit('reload')`。
5. **症状三（晚到的失败污染错误行）**：A 的读 reject 在 B 打开之后到达 → `catch` 无条件写 `editorError`，B 的编辑器下出现 A 的错误。
6. **复现（实跑，见评审记录）**：基线树只打上 Step 1 的测试补丁（3 个 EDIT 块）后跑 `MemoryFilesPanel.test.ts`：`Test Files  1 failed (1)`、`Tests  5 failed | 9 passed (14)`，五条失败用例与原文关键行：
   - `keeps the file opened last on screen when an earlier read answers late`：`AssertionError: expected 'A body\n' to be 'B body\n'`（编辑器文本被 A 覆盖）；
   - `drops a late failed read instead of showing its error over the file opened after it`：`AssertionError: expected '更新于 2025-10-09 17:53read timed out删除此…' not to contain 'read timed out'`；
   - `holds the editor open while a save is in flight and closes it once the save lands`：`AssertionError: expected 'b.md' to be 'a.md'`（保存在飞时关窗后又打开了 `b.md`）；
   - `holds the editor open while a delete is in flight and closes it once the delete lands`：`AssertionError: expected 'b.md' to be 'a.md'`（删除在飞时关窗后又打开了 `b.md`）；
   - `closes the editor and drops its pending read when the scope or project changes`：`AssertionError: expected true to be false`（`projectId` 变了编辑器还开着）。
   两条失败路径回归钉（`keeps the editor open with the draft when a save fails`、`keeps the editor open with its error when a delete fails`）与既有 7 条用例在红态通过。排除的其它解释：非 `FileEditor` 自身问题（测试把它 stub 掉，只看面板状态）；非挂载/mock 缺件（同次 8 条既有/钉用例全绿）。另：基线 `MemoryFilesPanel.test.ts` 对编辑器流程覆盖为 0（`grep -cE "memories-editor|openEditor|openSeq|EditorStub" frontend/src/components/memory/MemoryFilesPanel.test.ts` → 0），所以之前没有回归网。

## Current state

以下均为基线 `7d193fea` 实读（本计划只改两个文件）。

### `frontend/src/components/memory/MemoryFilesPanel.vue`（两个记忆页共用的文件表格）

- 编辑器弹窗与按钮（`:66-97` 节选，**只有 Cancel 那一行会在 Step 2 加 `:disabled="saving"`**；删除按钮已带 `data-testid="memories-editor-delete"` 与 `:disabled="saving"`，保存按钮已带 `data-testid="memories-editor-save"` 与 `:disabled="saving || !dirty"`）：

```vue
    <!-- Editor -->
    <ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">
      <template #title>
        <span class="font-mono">{{ editing?.path }}</span>
      </template>
      <div data-testid="memories-editor">
        ...
        <div class="mt-3 flex items-center gap-2 border-t border-[var(--forebrain-divider)] pt-3">
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs text-[var(--forebrain-danger)]" :disabled="saving" data-testid="memories-editor-delete" @click="deleteFromEditor">
            {{ editing?.core ? t('memories.emptyContent') : t('memories.deleteFile') }}
          </Button>
          <span class="flex-1" />
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" @click="closeEditor">{{ t('common.cancel') }}</Button>
          <Button type="button" class="forebrain-btn forebrain-btn-primary h-auto text-xs" :disabled="saving || !dirty" data-testid="memories-editor-save" @click="saveEditor">
            {{ saving ? t('common.loading') : t('common.save') }}
          </Button>
        </div>
      </div>
    </ForebrainModal>
```

- import 行（`:102`，Step 2 要加 `watch`）：`import { computed, defineAsyncComponent, ref } from 'vue'`
- 状态 ref（`:156-167`）：`saving`/`editing`（`ref<MemoryFileRecord | null>(null)`）/`draft`/`loadingEditor`/`editorError`/`dirty`/`editorKey`；`FileEditor = defineAsyncComponent(() => import('@/components/editor/FileEditor.vue'))`（`:116`）。
- 四个被改函数原文（`:226-291`；**注意 `saveEditor` 与 `deleteFromEditor` 成功路径今天都调 `closeEditor()`**——Step 2 给 `closeEditor` 加 `saving` 守卫后，这两处必须改成直接 `editing.value = null`，否则保存/删除成功后收不掉编辑器）：

```ts
async function openEditor(file: MemoryFileRecord) {
  editing.value = file
  draft.value = ''
  editorError.value = ''
  dirty.value = false
  loadingEditor.value = true
  try {
    const data = await forebrainApi.memoryFileRead(props.scope, file.path, props.projectId)
    draft.value = data.content
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    loadingEditor.value = false
    editorKey.value += 1
  }
}

function closeEditor() {
  editing.value = null
}

async function saveEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    await forebrainApi.memoryFileWrite(props.scope, file.path, draft.value, props.projectId)
    emit('notice', t('memories.savedFile', { path: file.path }))
    closeEditor()
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}

async function deleteFromEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    if (file.core) {
      // A core file can be cleared but never removed.
      await forebrainApi.memoryFileWrite(props.scope, file.path, '', props.projectId)
      emit('notice', t('memories.emptiedFile', { path: file.path }))
    } else {
      const res = await forebrainApi.memoryFilesDelete(props.scope, [file.path], props.projectId)
      const refused = res.results.filter((row) => !row.ok)
      emit(
        'notice',
        refused.length
          ? refused.map((row) => `${row.path}: ${row.error ?? ''}`).join('; ')
          : t('memories.deletedFile', { path: file.path }),
      )
    }
    closeEditor()
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}
```

- props/emits（`:131-152`）：`scope: 'global' | 'project'`、`projectId?: string`、`rows`、`loading`、`sort`、`order`、`selected`；emits `sort`、`update:selected`、`reload`、`notice`、`error`。`FileEditor` 在模板里以 `<FileEditor v-if="!loadingEditor" :key="editorKey" :path="editing?.path ?? ''" height="440px" v-model="draft" @dirty="dirty = $event" />` 使用（`:74-81`）。
- 行操作按钮（`:45-60`）：``<RowAction … :data-testid="`memories-edit-${row.path}`" … @click="openEditor(row)" />``，`RowAction` 把 `data-testid` 直接落在 `<button>` 上（`RowAction.vue` 注释与模板实读：`aria-label` 为 `编辑 <path>` / `删除 <path>`）。
- `ForebrainModal.vue`：遮罩与对话框内容走 `<Teleport to="body">`（测试里用 `InlineTeleport` 才能在 `wrapper` 里找到），关闭 X 按钮是 `<button class="forebrain-modal-close" :aria-label="t('common.close')" @click="requestClose">`，Escape / 遮罩点击最终都 `emit('close')` → `closeEditor`。

### `frontend/src/components/memory/MemoryFilesPanel.test.ts`（本计划追加测试）

- 现有 7 个用例全部不碰编辑器（只验证表格列、核心徽标、时间/预览、排序、选择、行删除）。`beforeEach` 把 `forebrainApi.memoryFileRead` mock 成 `{ path: 'notes/habit.md', content: 'prefers short answers\n', core: false }`；`afterEach` 卸载并 `vi.restoreAllMocks()`；`beforeAll(() => setLocale('zh'))`。
- 挂载 helper 原文（`:31-47`，Step 1 要给它加 `teleport` 与 `FileEditor` stub）：

```ts
async function mountPanel(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoryFilesPanel, {
    props: {
      scope: 'global',
      rows: [file({ path: 'MEMORY.md', core: true }), file()],
      loading: false,
      sort: 'updated',
      order: 'desc',
      selected: new Set<string>(),
      ...overrides,
    },
    global: { directives: { tip } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```

- import 块原文（`:1-8`）：`afterEach, beforeAll, beforeEach, describe, expect, it, vi` from `vitest`、`flushPromises, mount, type VueWrapper` from `@vue/test-utils`、`tip`、`forebrainApi, type MemoryFileRecord` from `@/lib/api`、`setLocale`、`MemoryFilesPanel`。
- 文件末尾三行锚点（`asks the page to reload after a delete, and says what it did` 的结尾）：

```ts
    expect(forebrainApi.memoryFilesDelete).toHaveBeenCalledWith('global', ['notes/habit.md'], undefined)
    expect(wrapper.emitted('notice')).toEqual([['已删除 notes/habit.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })
})
```

- stub 先例：`frontend/src/components/settings/ConfigTab.test.ts:19` 用 `defineComponent` 造 `EditorStub`，经 `global: { stubs: { FileEditor: EditorStub } }` 顶掉 `defineAsyncComponent(() => import('@/components/editor/FileEditor.vue'))`（同一引入方式实读确认）；本计划的 stub 声明 `FileEditor` 模板实际绑定的 `path`、`modelValue`（`v-model`）、`height` 与 `update:modelValue`/`dirty` 两个 emit（真实组件 `FileEditor.vue:68-82` 的 props/emits 实读），输入框 `input` 时同时发两者，模拟「用户改了正文并变脏」。
- `forebrainApi` 相关签名（`frontend/src/lib/api.ts` 实读）：`memoryFileRead(scope, path, projectId?) → Promise<MemoryFileContent>`（`{ path, content, core }`，`:2597`）；`memoryFileWrite(scope, path, content, projectId?) → Promise<{ ok, path }>`（`:4198`）；`memoryFilesDelete(scope, paths, projectId?) → Promise<{ ok, deleted, results }>`（`:4204`）；`getErrorMessage`（`:29-46`）对 `Error` 返回 `err.message`。
- 文案（zh locale 实读）：`common.cancel` = `取消`、`memories.savedFile` = `已保存 {path}`、`memories.deletedFile` = `已删除 {path}`。
- 项目约定：`vitest` + `@vue/test-utils`；打开模态框的测试要 `stubs: { teleport: InlineTeleport }`（`@/test-utils/portal`）；2 空格、无分号、单引号、prettier；提交 Conventional Commits + `git commit -s` + `Executed-by` footer；文案禁中点 `·`、不暴露内部字段。

## Commands you will need

执行器在自己的 worktree 根目录下跑；前端命令先 `cd frontend`。本计划不碰 Go 代码。
所有 vitest 命令都带 `NO_COLOR=1`：它让 vitest 的汇总行成为纯文本（`Test Files  1 passed (1)` / `Tests  14 passed (14)`），`grep -qF` 才稳；所有 Verify bash 块首行是 `set -o pipefail`（`| tee` 会吞掉退出码，pipefail 让 vitest 失败时整段命令非 0）。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts` | 开始为空；Step 1 后只列 test 文件；Step 2 后列两个文件 |
| 焦点测试（红 / 绿） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory/MemoryFilesPanel.test.ts` | 红态：exit 非 0，`Test Files  1 failed (1)`、`Tests  5 failed | 9 passed (14)`；绿态：exit 0，`Test Files  1 passed (1)`、`Tests  14 passed (14)` |
| 相邻回归（只读） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts` | exit 0，`Test Files  2 passed (2)`、`Tests  12 passed (12)`（`MemoriesView` 7 + `ProjectMemory` 5，wave-1 独立树基线；若 612 已先合入则 `ProjectMemory` 为 9 个用例、合计 `Tests  16 passed (16)`），`failed` 为 0 |
| 类型检查 | `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` | exit 0，无输出（`pnpm typecheck` 是同一 `vue-tsc --noEmit`） |
| 改动范围 | `git diff --name-only -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts` | 只有这两个路径 |

```
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/MemoryFilesPanel.test.ts 2>&1 | tee /tmp/plan613-test.log
```

（**不要**用 `pnpm test` 加文件名过滤单文件：仓库的 `pnpm test` 脚本不过滤单文件，必须用上面的 `pnpm exec vitest run <file>`。）

## Scope

**In scope**（只许改这两个文件）：
- `frontend/src/components/memory/MemoryFilesPanel.vue`：只在编辑器功能区改——`openEditor` / `closeEditor` / `saveEditor` / `deleteFromEditor` 四个函数 + 新增 `openSeq`/`editorAnswerIsLive`/props watch + `watch` 的 import + 模板里 Cancel 按钮补 `:disabled="saving"`。
- `frontend/src/components/memory/MemoryFilesPanel.test.ts`：`EditorStub`/`deferred` helper、`mountPanel` 加两个 stub、describe 末尾追加 7 个用例（保存 3 + 删除 2 + 慢读/失败 2）。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（reviewer 维护）；`plans/612-project-memory-route-switch-sync.md`（计划 612，评审中，不得触碰）。
- `frontend/src/components/editor/FileEditor.vue`（测试里 stub；其 `dirty`/`v-model` 契约不改）。
- `frontend/src/components/project/ProjectMemory.vue` 与 `ProjectMemory.test.ts`（**计划 612** 负责；本计划只把它们当相邻回归读）。
- `frontend/src/views/MemoriesView.vue` / `MemoriesView.test.ts`（只读回归）。
- `frontend/src/lib/api.ts`、`frontend/src/locales/index.ts`、`NewNoteDialog.vue`。
- 任何「未保存内容确认弹窗」（Owner decisions 4）、「保存期间禁用整张表/行操作按钮」、「重写 `openEditor` 之外的表格逻辑」、「改 `deleteOne`/`toggleSelect`/`toggleAll`/`sortBy`」。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(web): guard the memory file editor against late reads and closes while saving"`，正文可写一句根因；footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts
grep -nE "async function openEditor|function closeEditor|async function saveEditor|async function deleteFromEditor" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cE "memories-editor|openEditor|openSeq|EditorStub" frontend/src/components/memory/MemoryFilesPanel.test.ts
grep -c "editorKey.value += 1" frontend/src/components/memory/MemoryFilesPanel.vue
grep -nF 'ForebrainModal :open="editing !== null"' frontend/src/components/memory/MemoryFilesPanel.vue
```

期望（基线实跑）：第一条**无输出**；第二条恰 4 行（`226:async function openEditor…`、`243:function closeEditor() {`、`247:async function saveEditor() {`、`264:async function deleteFromEditor() {`）；第三条 `0`（编辑器流程零覆盖）；第四条 `1`；第五条 `67:    <ForebrainModal :open="editing !== null" size="xl" @close="closeEditor">`。任何不符 → **STOP 1**。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三个测试 EDIT 块（**块 1..3，`K_red = 3`**），都打在 `frontend/src/components/memory/MemoryFilesPanel.test.ts` 上：① 加 `defineComponent`、`MemoryFileContent` 类型与 `InlineTeleport` 的 import；② 在 `mountPanel` 之前插入 `EditorStub` / `deferred` 并把 `mountPanel` 的 `global` 换成带 `teleport: InlineTeleport` 与 `FileEditor: EditorStub` 的 stubs；③ 在 describe 末尾追加 7 个编辑器用例（慢读乱序 1、晚到失败 1、保存在飞 1、保存失败钉 1、删除在飞 1、删除失败钉 1、scope/project 切换 1）。本步之后**累计补丁块数 = 3**，`replay.py --upto-block 3` 即红态；生产代码此时尚未改动。

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.test.ts -->
Find:
```ts
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type MemoryFileRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import MemoryFilesPanel from './MemoryFilesPanel.vue'
```
Replace:
```ts
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { defineComponent } from 'vue'

import tip from '@/directives/tip'
import { forebrainApi, type MemoryFileContent, type MemoryFileRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import MemoryFilesPanel from './MemoryFilesPanel.vue'
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.test.ts -->
Find:
```ts
async function mountPanel(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoryFilesPanel, {
    props: {
      scope: 'global',
      rows: [file({ path: 'MEMORY.md', core: true }), file()],
      loading: false,
      sort: 'updated',
      order: 'desc',
      selected: new Set<string>(),
      ...overrides,
    },
    global: { directives: { tip } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```
Replace:
```ts
// The editor is stubbed with a component that owns the two props this file
// hands over (the text and the dirty flag), so the panel's own open/save
// bookkeeping is what the editor tests see; typing a new value reports it
// dirty exactly as FileEditor's v-model and dirty emit do.
const EditorStub = defineComponent({
  name: 'FileEditor',
  props: ['path', 'modelValue', 'height'],
  emits: ['update:modelValue', 'dirty'],
  template: `<textarea data-testid="editor-text" :value="modelValue" @input="$emit('update:modelValue', $event.target.value); $emit('dirty', true)" />`,
})

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (cause: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function mountPanel(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoryFilesPanel, {
    props: {
      scope: 'global',
      rows: [file({ path: 'MEMORY.md', core: true }), file()],
      loading: false,
      sort: 'updated',
      order: 'desc',
      selected: new Set<string>(),
      ...overrides,
    },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport, FileEditor: EditorStub } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.test.ts -->
Find:
```ts
    expect(forebrainApi.memoryFilesDelete).toHaveBeenCalledWith('global', ['notes/habit.md'], undefined)
    expect(wrapper.emitted('notice')).toEqual([['已删除 notes/habit.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })
})
```
Replace:
```ts
    expect(forebrainApi.memoryFilesDelete).toHaveBeenCalledWith('global', ['notes/habit.md'], undefined)
    expect(wrapper.emitted('notice')).toEqual([['已删除 notes/habit.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the file opened last on screen when an earlier read answers late', async () => {
    const readA = deferred<MemoryFileContent>()
    const readB = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation((_scope, path) =>
      path === 'a.md' ? readA.promise : readB.promise,
    )
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockResolvedValue({ ok: true, path: '' })

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    readB.resolve({ path: 'b.md', content: 'B body\n', core: false })
    await flushPromises()
    // The first read lands after b.md is open: it must not replace B's bytes.
    readA.resolve({ path: 'a.md', content: 'A body\n', core: false })
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('b.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('B body\n')

    // What is saved is b.md and B's text, never the late answer's.
    await wrapper.find('[data-testid="editor-text"]').setValue('B body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledWith('global', 'b.md', 'B body edited', undefined)
  })

  it('drops a late failed read instead of showing its error over the file opened after it', async () => {
    const readA = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation((_scope, path) =>
      path === 'a.md' ? readA.promise : Promise.resolve({ path: 'b.md', content: 'B body\n', core: false }),
    )

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()

    readA.reject(new Error('read timed out'))
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('b.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('B body\n')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).not.toContain('read timed out')
  })

  it('holds the editor open while a save is in flight and closes it once the save lands', async () => {
    const write = deferred<{ ok: boolean; path: string }>()
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockReturnValue(write.promise)

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="editor-text"]').setValue('A body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()

    // The save is in flight: neither the modal's close nor another row's edit moves the editor.
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('A body edited')
    expect(vi.mocked(forebrainApi.memoryFileRead)).toHaveBeenCalledTimes(1)
    const cancel = wrapper.findAll('[data-testid="memories-editor"] button').find((button) => button.text() === '取消')
    expect(cancel?.attributes('disabled')).toBeDefined()

    write.resolve({ ok: true, path: 'a.md' })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.emitted('notice')).toEqual([['已保存 a.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the editor open with the draft when a save fails', async () => {
    vi.spyOn(forebrainApi, 'memoryFileWrite').mockRejectedValue(new Error('disk full'))

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="editor-text"]').setValue('A body edited')
    await wrapper.find('[data-testid="memories-editor-save"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect((wrapper.find('[data-testid="editor-text"]').element as HTMLTextAreaElement).value).toBe('A body edited')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).toContain('disk full')
    expect(wrapper.emitted('reload')).toBeUndefined()
  })

  it('holds the editor open while a delete is in flight and closes it once the delete lands', async () => {
    const removal = deferred<{ ok: boolean; deleted: number; results: Array<{ path: string; ok: boolean }> }>()
    vi.spyOn(forebrainApi, 'memoryFilesDelete').mockReturnValue(removal.promise)

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' }), file({ path: 'b.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    await wrapper.find('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()

    // The delete is in flight: neither the modal's close nor another row's edit moves the editor.
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-edit-b.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)
    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect(vi.mocked(forebrainApi.memoryFileRead)).toHaveBeenCalledTimes(1)

    removal.resolve({ ok: true, deleted: 1, results: [{ path: 'a.md', ok: true }] })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    expect(wrapper.emitted('notice')).toEqual([['已删除 a.md']])
    expect(wrapper.emitted('reload')).toHaveLength(1)
  })

  it('keeps the editor open with its error when a delete fails', async () => {
    vi.spyOn(forebrainApi, 'memoryFilesDelete').mockRejectedValue(new Error('delete failed'))

    const wrapper = await mountPanel({ rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-editor-delete"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('.forebrain-modal-title').text()).toBe('a.md')
    expect(wrapper.find('[data-testid="memories-editor"]').text()).toContain('delete failed')
    expect(wrapper.emitted('reload')).toBeUndefined()
  })

  it('closes the editor and drops its pending read when the scope or project changes', async () => {
    const readA = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation(() => readA.promise)

    const wrapper = await mountPanel({ scope: 'project', projectId: 'prj_A', rows: [file({ path: 'a.md' })] })
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)

    await wrapper.setProps({ projectId: 'prj_B' })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    // The read for the old project lands late: it must not fill a draft for the new one.
    readA.resolve({ path: 'a.md', content: 'A body\n', core: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)

    const readB = deferred<MemoryFileContent>()
    vi.mocked(forebrainApi.memoryFileRead).mockImplementation(() => readB.promise)
    await wrapper.find('[data-testid="memories-edit-a.md"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(true)

    await wrapper.setProps({ scope: 'global', projectId: undefined })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
    readB.resolve({ path: 'a.md', content: 'B body\n', core: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-editor"]').exists()).toBe(false)
  })
})
```

**Verify（预期红）**:

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/MemoryFilesPanel.test.ts 2>&1 | tee /tmp/plan613-test.log
grep -E "Test Files|Tests " /tmp/plan613-test.log
```

期望（作者实跑）：命令 exit 非 0（pipefail 把 vitest 的失败带出来）；`Test Files  1 failed (1)`、`Tests  5 failed | 9 passed (14)`；五条失败正是新增用例，断言关键字：
`AssertionError: expected 'A body\n' to be 'B body\n'`（`keeps the file opened last on screen when an earlier read answers late`）、
`AssertionError: expected '更新于 …read timed out删除此…' not to contain 'read timed out'`（`drops a late failed read instead of showing its error over the file opened after it`；行首时间戳随当前时间格式化为 `YYYY-MM-DD HH:mm`，断言关键字是 `not to contain 'read timed out'`）、
`AssertionError: expected 'b.md' to be 'a.md'`（`holds the editor open while a save is in flight and closes it once the save lands`）、
`AssertionError: expected 'b.md' to be 'a.md'`（`holds the editor open while a delete is in flight and closes it once the delete lands`）、
`AssertionError: expected true to be false`（`closes the editor and drops its pending read when the scope or project changes`）。
两条失败路径回归钉（`keeps the editor open with the draft when a save fails`、`keeps the editor open with its error when a delete fails`）与 7 条旧用例通过。若失败原因不是上面五条断言（例如挂载报错、找不到 `memories-edit-…` / `editor-text` / `.forebrain-modal-title` / `memories-editor-delete`）→ 先修测试挂载（对照 `Current state` 的 stub 先例与 DOM 锚点），仍不行 → **STOP 5**。

### Step 2: 生产修复（5 个 EDIT 块，块 4..8；一次完成，无中间失败步）

五块连续应用：④ import 加 `watch`；⑤ 把 `openEditor` + `closeEditor` 换成带 `openSeq` 代次、`editorAnswerIsLive` 判定、props watch（`scope`/`projectId` 变化时作废旧读、非保存状态收编辑器）与 `saving` 守卫的版本；⑥ 模板 Cancel 按钮补 `:disabled="saving"`；⑦ `saveEditor` 在 `saving.value = true` 之前捕获 `const { scope, projectId } = props`、写请求只用快照、成功后直接 `editing.value = null`（`closeEditor()` 已被守卫挡住，不能再用它收尾）；⑧ `deleteFromEditor` 成功收尾同样把 `closeEditor()` 换成直接 `editing.value = null`。两处 `catch` 都保持基线的 `editorError.value = getErrorMessage(e)`，不加任何 `if`/`else` 分支。本步结束后**累计补丁块数 = 8（= `K_total`）**。

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.vue -->
Find:
```ts
import { computed, defineAsyncComponent, ref } from 'vue'
```
Replace:
```ts
import { computed, defineAsyncComponent, ref, watch } from 'vue'
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.vue -->
Find:
```ts
async function openEditor(file: MemoryFileRecord) {
  editing.value = file
  draft.value = ''
  editorError.value = ''
  dirty.value = false
  loadingEditor.value = true
  try {
    const data = await forebrainApi.memoryFileRead(props.scope, file.path, props.projectId)
    draft.value = data.content
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    loadingEditor.value = false
    editorKey.value += 1
  }
}

function closeEditor() {
  editing.value = null
}
```
Replace:
```ts
// Which open is the live one: a read that answers after another file was
// opened, after a close, or after a scope switch belongs to nobody and is
// dropped instead of landing in this editor's draft.
let openSeq = 0

/** True while an answer still belongs to the file the editor has open. */
function editorAnswerIsLive(seq: number, scope: 'global' | 'project', projectId: string | undefined, path: string): boolean {
  return seq === openSeq && props.scope === scope && props.projectId === projectId && editing.value?.path === path
}

// Another scope or another project is another set of files: the open file and
// any read still in flight for the old one go with it, so a draft is never
// saved under a scope it was not read from.
watch([() => props.scope, () => props.projectId], () => {
  openSeq += 1
  if (saving.value) return
  editing.value = null
})

async function openEditor(file: MemoryFileRecord) {
  if (saving.value) return
  const seq = ++openSeq
  const { scope, projectId } = props
  const path = file.path
  editing.value = file
  draft.value = ''
  editorError.value = ''
  dirty.value = false
  loadingEditor.value = true
  try {
    const data = await forebrainApi.memoryFileRead(scope, path, projectId)
    if (!editorAnswerIsLive(seq, scope, projectId, path)) return
    draft.value = data.content
  } catch (e: unknown) {
    if (!editorAnswerIsLive(seq, scope, projectId, path)) return
    editorError.value = getErrorMessage(e)
  } finally {
    if (editorAnswerIsLive(seq, scope, projectId, path)) {
      loadingEditor.value = false
      editorKey.value += 1
    }
  }
}

/** The modal's own close paths (X, Esc, a mask press): a save or delete in
 *  flight keeps the panel up; a finished save or delete drops its own editor
 *  by assigning editing directly. */
function closeEditor() {
  if (saving.value) return
  editing.value = null
}
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.vue -->
Find:
```vue
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" @click="closeEditor">{{ t('common.cancel') }}</Button>
```
Replace:
```vue
          <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" :disabled="saving" @click="closeEditor">{{ t('common.cancel') }}</Button>
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.vue -->
Find:
```ts
async function saveEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    await forebrainApi.memoryFileWrite(props.scope, file.path, draft.value, props.projectId)
    emit('notice', t('memories.savedFile', { path: file.path }))
    closeEditor()
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}
```
Replace:
```ts
async function saveEditor() {
  const file = editing.value
  if (!file) return
  const { scope, projectId } = props
  saving.value = true
  editorError.value = ''
  try {
    await forebrainApi.memoryFileWrite(scope, file.path, draft.value, projectId)
    emit('notice', t('memories.savedFile', { path: file.path }))
    // The saving guard refuses the modal's own close; this finished save drops its own editor.
    editing.value = null
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}
```

<!-- EDIT frontend/src/components/memory/MemoryFilesPanel.vue -->
Find:
```ts
async function deleteFromEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    if (file.core) {
      // A core file can be cleared but never removed.
      await forebrainApi.memoryFileWrite(props.scope, file.path, '', props.projectId)
      emit('notice', t('memories.emptiedFile', { path: file.path }))
    } else {
      const res = await forebrainApi.memoryFilesDelete(props.scope, [file.path], props.projectId)
      const refused = res.results.filter((row) => !row.ok)
      emit(
        'notice',
        refused.length
          ? refused.map((row) => `${row.path}: ${row.error ?? ''}`).join('; ')
          : t('memories.deletedFile', { path: file.path }),
      )
    }
    closeEditor()
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}
```
Replace:
```ts
async function deleteFromEditor() {
  const file = editing.value
  if (!file) return
  saving.value = true
  editorError.value = ''
  try {
    if (file.core) {
      // A core file can be cleared but never removed.
      await forebrainApi.memoryFileWrite(props.scope, file.path, '', props.projectId)
      emit('notice', t('memories.emptiedFile', { path: file.path }))
    } else {
      const res = await forebrainApi.memoryFilesDelete(props.scope, [file.path], props.projectId)
      const refused = res.results.filter((row) => !row.ok)
      emit(
        'notice',
        refused.length
          ? refused.map((row) => `${row.path}: ${row.error ?? ''}`).join('; ')
          : t('memories.deletedFile', { path: file.path }),
      )
    }
    // The saving guard refuses the modal's own close; this finished delete drops its own editor.
    editing.value = null
    emit('reload')
  } catch (e: unknown) {
    editorError.value = getErrorMessage(e)
  } finally {
    saving.value = false
  }
}
```

**Verify（绿 + 相邻回归 + 类型检查）**:

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/MemoryFilesPanel.test.ts 2>&1 | tee /tmp/plan613-test.log
grep -E "Test Files|Tests " /tmp/plan613-test.log
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts 2>&1 | tee /tmp/plan613-reg.log
grep -E "Test Files|Tests " /tmp/plan613-reg.log
pnpm exec vue-tsc --noEmit --incremental false; echo "tsc exit=$?"
```

期望（作者实跑）：第 3 行命令 exit 0，`Test Files  1 passed (1)`、`Tests  14 passed (14)`（7 旧 + 7 新）；第 5 行命令 exit 0，`Test Files  2 passed (2)`、`Tests  12 passed (12)`（`MemoriesView` 7 + `ProjectMemory` 5；若 612 已先合入则 `ProjectMemory` 9 个、合计 `Tests  16 passed (16)`），两份日志里都没有 `×`；最后一行 `tsc exit=0` 且无输出。

### Step 3: 收尾核对（只读命令，不改文件）

```bash
git status --porcelain -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts
grep -cF "if (saving.value) return" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "let openSeq = 0" frontend/src/components/memory/MemoryFilesPanel.vue
grep -c "editorAnswerIsLive" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "watch([() => props.scope, () => props.projectId]" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF ':disabled="saving"' frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "editing.value = null" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "closeEditor()" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "const { scope, projectId } = props" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "else emit('error'" frontend/src/components/memory/MemoryFilesPanel.vue
grep -cF "if (editing.value?.path === file.path)" frontend/src/components/memory/MemoryFilesPanel.vue
```

期望（作者在最终回放树实跑核对，**逐条相等**）：`git status` 只列这两个文件（或已提交的干净状态）；`if (saving.value) return` = **3**（props watch、`openEditor`、`closeEditor` 各 1，不是 2）；`let openSeq = 0` = `1`；`editorAnswerIsLive` = `4`（1 处定义 + `openEditor` 的 try / catch / finally 各 1）；props watch 行 = `1`；`:disabled="saving"` = `2`（既有 `memories-editor-delete` + 本计划加的 Cancel）；`editing.value = null` = `4`（props watch、`closeEditor`、`saveEditor`、`deleteFromEditor` 各 1）；`closeEditor()` = `1`（只剩 `function closeEditor()` 定义行，save/delete 不再调它）；`const { scope, projectId } = props` = `2`（`openEditor` + `saveEditor`）；`else emit('error'` = `0`；`if (editing.value?.path === file.path)` = `0`。任何额外文件或不相等 → **STOP 3**。

## Test plan

新增 7 个用例（`frontend/src/components/memory/MemoryFilesPanel.test.ts`；7 旧 + 7 新 = 14），全部真实挂载 `MemoryFilesPanel`（`mountPanel` + `InlineTeleport` + `EditorStub`，参照既有 7 个用例与 `ConfigTab.test.ts:19` 的 stub 先例）：

1. `keeps the file opened last on screen when an earlier read answers late` —— F35 主回归（慢读换正文/写错文件）：A 读挂起 → 关窗 → 开 B → B 读返回 → A 读晚到。断言标题 `b.md`、编辑器文本是 `B body\n`（不是 A 的正文）；随后输入 `B body edited` 点保存，`memoryFileWrite` 实参 `('global', 'b.md', 'B body edited', undefined)`。
2. `drops a late failed read instead of showing its error over the file opened after it` —— 读失败路径：A 读挂起 → 关窗 → 开 B（读成功）→ A 读 reject(`read timed out`)。断言标题仍 `b.md`、文本仍 `B body\n`、`memories-editor` 文本不含 `read timed out`。
3. `holds the editor open while a save is in flight and closes it once the save lands` —— 保存在飞约束（正常收尾）：开 A、改正文、点保存（`memoryFileWrite` 挂起）→ 点 `.forebrain-modal-close`（走 `closeEditor` 守卫）→ 点 B 行编辑（走 `openEditor` 守卫）→ 断言编辑器仍在、标题仍 `a.md`、文本仍 `A body edited`、`memoryFileRead` 仅 1 次、Cancel 按钮有 `disabled`；resolve 保存 → 编辑器关闭、`notice` = `[['已保存 a.md']]`、`reload` 1 次。
4. `keeps the editor open with the draft when a save fails` —— 保存失败回归：`memoryFileWrite` reject(`disk full`) → 弹窗仍开、标题 `a.md`、草稿 `A body edited` 仍在、错误文本含 `disk full`、`reload` 未发。
5. `holds the editor open while a delete is in flight and closes it once the delete lands` —— 删除在飞约束（正常收尾，**补上 `deleteFromEditor` 生产块的覆盖**）：开 A → 点 `[data-testid="memories-editor-delete"]`（`memoryFilesDelete` 挂起）→ 点 `.forebrain-modal-close` 与 B 行编辑（都被 `saving` 守卫挡住，编辑器仍在、标题仍 `a.md`、`memoryFileRead` 仍 1 次）→ resolve 删除 `{ ok: true, deleted: 1, results: [{ path: 'a.md', ok: true }] }` → 编辑器关闭、`notice` = `[['已删除 a.md']]`、`reload` 1 次。
6. `keeps the editor open with its error when a delete fails` —— 删除失败回归：`memoryFilesDelete` reject(`delete failed`) → 弹窗仍开、标题 `a.md`、编辑器文本含 `delete failed`、`reload` 未发。
7. `closes the editor and drops its pending read when the scope or project changes` —— 边界（跨 scope 防误写）：`scope: 'project', projectId: 'prj_A'` 打开 A（读挂起）→ `setProps({ projectId: 'prj_B' })` → 编辑器关闭；旧读 resolve 后仍不出现编辑器；再开 A（新读挂起）→ `setProps({ scope: 'global', projectId: undefined })` → 编辑器关闭；旧读 resolve 后仍关闭。

既有 7 个用例（表格列宽、核心徽标、时间与预览、无预览、排序、选择、行删除）为回归；相邻只读回归 `MemoriesView.test.ts`（7 个用例，global scope 的父页面）与 `ProjectMemory.test.ts`（wave-1 基线 5 个用例，project scope 的父页面；612 第 1 轮修订后为 9 个用例——5 旧 + 4 新）确认 `editorAnswerIsLive`/`openSeq`/`watch` 的引入不破坏父组件。未覆及路径：`deleteFromEditor` 的**核心文件清空**分支（`file.core` 走 `memoryFileWrite(…, '')`）与 `saveEditor` 的快照等价性没有专门断言（核心清空由既有 `marks the core file…` 守住按钮形态，快照在同步调用参数求值下与基线语义一致）；真实的 FileEditor（Milkdown/CodeMirror）交互不在本计划（stub 掉）。

## Done criteria

- [ ] `git status --porcelain -- frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/memory/MemoryFilesPanel.test.ts` 只出现这两个路径（或提交后为空），且 `git status --porcelain -- frontend/src/components/editor/FileEditor.vue frontend/src/views/MemoriesView.vue` 为空（`ProjectMemory.vue` 只允许出现计划 612 的改动）。
- [ ] `grep -cF "if (saving.value) return" frontend/src/components/memory/MemoryFilesPanel.vue` = `3`；`grep -cF "let openSeq = 0" frontend/src/components/memory/MemoryFilesPanel.vue` = `1`；`grep -c "editorAnswerIsLive" frontend/src/components/memory/MemoryFilesPanel.vue` = `4`；`grep -cF "watch([() => props.scope, () => props.projectId]" frontend/src/components/memory/MemoryFilesPanel.vue` = `1`。
- [ ] `grep -cF "editing.value = null" frontend/src/components/memory/MemoryFilesPanel.vue` = `4`；`grep -cF "closeEditor()" frontend/src/components/memory/MemoryFilesPanel.vue` = `1`；`grep -cF "const { scope, projectId } = props" frontend/src/components/memory/MemoryFilesPanel.vue` = `2`；`grep -cF ':disabled="saving"' frontend/src/components/memory/MemoryFilesPanel.vue` = `2`。
- [ ] `grep -cF "else emit('error'" frontend/src/components/memory/MemoryFilesPanel.vue` = `0`；`grep -cF "if (editing.value?.path === file.path)" frontend/src/components/memory/MemoryFilesPanel.vue` = `0`（没有不可达分支）。
- [ ] 目标测试门（自包含单条命令，退出码 0 即通过；自己跑 vitest、写 `/tmp/plan613-test.log`、判退出码与精确总数，不依赖前一步旧日志、不按用例名计数）：
  `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory/MemoryFilesPanel.test.ts > /tmp/plan613-test.log 2>&1 && grep -qF "Test Files  1 passed (1)" /tmp/plan613-test.log && grep -qF "Tests  14 passed (14)" /tmp/plan613-test.log && ! grep -qF "×" /tmp/plan613-test.log`
- [ ] 相邻回归门（同形式自包含单条命令）：
  `cd frontend && NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan613-reg.log 2>&1 && grep -qF "Test Files  2 passed (2)" /tmp/plan613-reg.log && grep -qE "Tests  (12 passed \(12\)|16 passed \(16\))" /tmp/plan613-reg.log && ! grep -qF "×" /tmp/plan613-reg.log`
- [ ] `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且无输出。

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` 摘录不符（内容漂移，而非仅行号移动），或 `git status` 显示这两个目标文件已有别人未提交的改动。
2. 前置计划契约缺失（本计划 Depends on none；若 `MemoryFilesPanel.vue` 里的四个函数或模板按钮已不是 `Current state` 的样子，先报告）。
3. 需要修改 Out of scope 文件（尤其 `FileEditor.vue`、`MemoriesView.vue`、`ProjectMemory.vue`、`lib/api.ts`、locale，或 `plans/612-…md`）才能让测试通过。
4. 发现模板/脚本里出现本计划之外的编辑器行为（例如 dirty 确认弹窗、`readonly` 语义变化）才能满足测试。
5. 同一 Verify 修复一次后第二次仍失败，或红态失败不是本计划预期的五条断言关键字（附两次完整输出与 `/tmp/plan613-*.log`）。
6. 相邻回归失败点落在非本计划改动的文件（如 `MemoriesView.test.ts` 既有用例、`ProjectMemory.test.ts` 既有用例）——原样上报，不修、不回退、不绕过。

## Maintenance notes

- 延迟/请求次数：不增加任何请求；`openEditor` 只在现有读请求上多一个序号比较与一次 props 读取，`editorKey += 1` 只在答案合法时触发（过期答案不再无谓 remount 编辑器）。
- 并发/竞态：代次 `openSeq` 单调递增（打开、scope/project 变化都会 `+1`），`closeEditor` 不 `+1`——关窗后 `editing.value` 为 null，`editing.value?.path === path` 的判定已挡住晚到答案；再次打开同一文件会 `+1` 使前一次读失效。`openEditor`/`closeEditor` 的 `if (saving.value) return` 保证保存/删除期间编辑对象不变；props watch 在保存/删除期间只作废读请求、不收起编辑器，操作结束后由保存/删除路径自己收。
- 为什么 `saveEditor`/`deleteFromEditor` 成功后不能再调 `closeEditor()`：`saving.value` 在 `try/finally` 的 `finally` 里才复位，成功分支执行时 `saving` 仍为 true，`closeEditor()` 会命中 `if (saving.value) return` 而什么都不做，编辑器收不掉——所以两处成功后直接 `editing.value = null`；`catch` 保持基线 `editorError.value = getErrorMessage(e)`，没有 `if (editing.value?.path === file.path)` / `else emit('error', …)` 这类不可达分支（`saving` 期间 `editing` 不会被换掉）。
- `saveEditor` 的 `const { scope, projectId } = props` 与 `openEditor` 同形：写请求只用调用时快照，不在 `await` 之后读实时 props（与 `deleteFromEditor` 的同步参数求值语义一致）。
- 行为保持：保存/删除成功后 `emit('notice')` 与 `emit('reload')` 照发；失败时弹窗保持打开、草稿保留、错误显示在编辑器（`memories-editor` 文本里）；行删除 `deleteOne` 不变。
- 覆盖边界：`deleteFromEditor` 的核心文件清空分支（`file.core` → `memoryFileWrite(…, '')`）没有专门新用例，既有 `marks the core file…` 守住按钮形态；若要补核心清空测试，另开计划。
- 跨平台：纯组件状态，无平台分支；Windows/macOS/Linux 行为一致。
- 回滚：单提交回退即可，无数据结构/文案/API 变更。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/scratch/a613r`（`python3 /tmp/memory-plans-gen/mktree.py scratch/a613r --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe`，基线 `7d193fea`，目标文件与主检出逐字节相同）。
- **回放（绿态全量）**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/613-web-memory-files-editor-guards.md --tree /private/tmp/memory-plans-gen/scratch/r613-green`（修订后另建干净树重跑：`edits=8 new_files=0`；`diff -r` 该树 `frontend/src` 与本轮手改的 `scratch/a613r/frontend/src` 无差异 = 逐字节一致）。红态在干净树 `scratch/r613-red` 上用 `--upto-block 3`（`edits=3`）实跑（`--upto-block` 要在未打补丁的树上用）。
- **红态（到 `K_red = 3`，测试补丁后）**：`cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/memory/MemoryFilesPanel.test.ts`：`Test Files  1 failed (1)`、`Tests  5 failed | 9 passed (14)`；失败用例与原文关键行：
  - `MemoryFilesPanel > keeps the file opened last on screen when an earlier read answers late`：`AssertionError: expected 'A body\n' to be 'B body\n'`；
  - `MemoryFilesPanel > drops a late failed read instead of showing its error over the file opened after it`：`AssertionError: expected '更新于 2025-10-09 17:53read timed out删除此…' not to contain 'read timed out'`；
  - `MemoryFilesPanel > holds the editor open while a save is in flight and closes it once the save lands`：`AssertionError: expected 'b.md' to be 'a.md'`；
  - `MemoryFilesPanel > holds the editor open while a delete is in flight and closes it once the delete lands`：`AssertionError: expected 'b.md' to be 'a.md'`；
  - `MemoryFilesPanel > closes the editor and drops its pending read when the scope or project changes`：`AssertionError: expected true to be false`。
  两条失败路径回归钉（`keeps the editor open with the draft when a save fails`、`keeps the editor open with its error when a delete fails`）与既有 7 条用例通过（共 9 passed）；非编译错误、非 `no tests to run`。
- **绿态（全量 8 块）**：`Tests  14 passed (14)`（`Test Files  1 passed (1)`，7 旧 + 7 新）。相邻只读回归 `src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts` → `Test Files  2 passed (2)`、`Tests  12 passed (12)`（`MemoriesView` 7 + `ProjectMemory` 5，在未合入 612 的干净树上）。
- **类型检查**：scratch 树里 `pnpm exec vue-tsc --noEmit --incremental false` 因 symlink 的 `ai-elements-vue` 找不到包内依赖输出 381 条与本次改动无关的环境错误（`../ai-elements-vue/...` 的 `TS2307/Cannot find module '@vueuse/core'/'shiki'` 等；`src/…` 里 58 条既有错误，落在 `MemoryFilesPanel.vue` 的只有模板 slot 的既有隐式 any 两行 `:20/:27`，**没有任何一条落在本计划改动行或 `MemoryFilesPanel.test.ts`**）。主检出只读基线对照 `cd frontend && pnpm typecheck` → exit 0 无输出，`git status --porcelain -- frontend editors` 前后一致（仍只有既有的 `MemoryRecallPopover.test.ts`/`memoryRecall.ts`），未产生 `*.tsbuildinfo`。执行器须在真正 worktree 跑 `pnpm exec vue-tsc --noEmit --incremental false` 见 exit 0 无输出。
- **反证（mutation，三组）**：① 把 `editorAnswerIsLive` 函数体改成 `return true`（等价去掉 `openSeq`/scope/path 守卫）→ 重跑：`Tests  2 failed | 12 passed (14)`，失败正是 `keeps the file opened last…`（`expected 'A body\n' to be 'B body\n'`）与 `drops a late failed read…`（`not to contain 'read timed out'`）；② 把 `saveEditor` 与 `deleteFromEditor` 的 `editing.value = null` 改回 `closeEditor()` → `Tests  2 failed | 12 passed (14)`，失败正是 `holds the editor open while a save is in flight…` 与 `holds the editor open while a delete is in flight…`（两条都是 `expected true to be false`：保存/删除成功后编辑器收不掉）；③ 只把 `deleteFromEditor` 生产块还原成基线（其余块保留）→ `Tests  1 failed | 13 passed (14)`，失败正是 `holds the editor open while a delete is in flight and closes it once the delete lands`（`expected true to be false`），证明新增删除用例确实钉住 `deleteFromEditor` 那一块。每次改完都恢复绿态文件复跑 `Tests  14 passed (14)`。
- **测试片段三问自检**：① helper 签名实读：`FileEditor` 的 props `path`/`modelValue`/`height` 与 emits `update:modelValue`/`dirty` 来自 `FileEditor.vue:68-82` 实读；`stubs: { FileEditor: EditorStub }` 的先例是 `ConfigTab.test.ts:19`（同为 `defineAsyncComponent` 引入）；`memoryFileRead/Write/Delete` 的返回类型来自 `lib/api.ts:2597/4198/4204`；行编辑按钮 `data-testid="memories-edit-<path>"`、编辑器删除/保存按钮 `data-testid="memories-editor-delete"`/`"memories-editor-save"` 与 `RowAction` 把 `data-testid` 落到 `<button>` 均为模板实读；`ForebrainModal` 的 `.forebrain-modal-close`/`.forebrain-modal-title` 与 Teleport 实读；zh 文案 `取消`/`已保存 {path}`/`已删除 {path}` 实读 locales。② 触发前置：每个编辑器用例都先 `trigger('click')` 行编辑按钮再 `flushPromises()`；deferred 读/写/删请求保证到达顺序可控；保存/删除在飞用例在挂起时先点 X 再点 B 行编辑，走到 `closeEditor`/`openEditor` 两个 `saving` 守卫；scope 切换用例两次 `setProps` 分别只变 `projectId`、只变 `scope`+`projectId`。③ mock 不顶掉被测对象：`EditorStub` 只声明面板实际绑定的三个 prop 与两个 emit（`v-model` 与 `dirty`），输入触发两者，保存按钮的 `:disabled="saving || !dirty"` 才会解除；`InlineTeleport` 只把 Teleport 内容就地渲染，不改变面板状态与 API 调用。
- **未跑/无法在此环境跑**：真实 FileEditor（Milkdown/CodeMirror）交互与浏览器端到端（用了 stub，`FileEditor.vue` 不在 In scope）；全仓 `pnpm test` 全量（只跑本计划文件与两个相邻回归）；Windows 真机（纯前端状态逻辑，无平台分支）。

### 修订记录（第 1 轮评审后）

1. **CR613-01（MAJOR）** `if (saving.value) return` 期望值写错：最终回放树实跑为 **3**（props watch、`openEditor`、`closeEditor` 各 1），原文写的 2 会假红。已按最终回放代码实测值把 Step 3 与 Done criteria 改为 `3`，并补上其余每条 grep 的实测值（`let openSeq = 0`=1、`editorAnswerIsLive`=4、watch 行=1、`:disabled="saving"`=2、`editing.value = null`=4、`closeEditor()`=1、`const { scope, projectId } = props`=2、`else emit('error'`=0、`if (editing.value?.path === file.path)`=0），全部在最终回放树上逐条实跑核对相等。
2. **CR613-02（MAJOR）** 删掉 Done 里的用例名计数 grep（vitest 默认 reporter 只给慢用例打名单行、stderr warning 头行也含用例名，计数恒错/随耗时波动）。Done 的测试门改为自包含单条命令：`NO_COLOR=1` 跑 vitest、写 `/tmp/plan613-test.log`、`&&` 判退出码 + `grep -qF "Test Files  1 passed (1)"` + `grep -qF "Tests  14 passed (14)"` + `! grep -qF "×"`；新用例真实运行由 Step 1 红态门（`Tests  5 failed | 9 passed (14)`，五条失败断言逐条列出）证明。相邻回归门同形（`Test Files  2 passed (2)` + `Tests  (12|15) passed`）。
3. **CR613-03（MAJOR）** 去掉不可达死分支与「预期中间态失败」门：`saveEditor` 与 `deleteFromEditor` 的 `catch` 恢复基线 `editorError.value = getErrorMessage(e)`，删除全部 `if (editing.value?.path === file.path)` 包装与 `else emit('error', …)`（saving 期间 `editing` 不会被换掉，那些分支不可达）；成功收尾把基线 `closeEditor()` 直接换成 `editing.value = null`（否则被 `saving` 守卫挡住收不掉编辑器）。这两块并入 Step 2（五块一次完成），删除原来的「Step 2 中间态预期 1 failed」门与对应 Step 3 结构；Step 2 Verify 直接期望 `Tests  14 passed (14)` exit 0。Owner decisions 2、Maintenance notes、Test plan、评审记录同步改写。
4. **CR613-04（MAJOR）** 补 `deleteFromEditor` 真实覆盖：新增两条真实挂载用例 `holds the editor open while a delete is in flight and closes it once the delete lands`（挂起 `memoryFilesDelete` → 点 `[data-testid="memories-editor-delete"]` → 挂起中点 `.forebrain-modal-close` 与另一行编辑均被挡住、编辑器仍是 `a.md`、`memoryFileRead` 仍 1 次 → resolve 后弹窗关闭、`notice`=`[['已删除 a.md']]`、`reload` 1 次）与 `keeps the editor open with its error when a delete fails`（reject `delete failed` → 弹窗保持、错误显示、`reload` 未发）。两用例合并进块 3 的追加块内，**块顺序保持全部测试块在最前 `1..3`（`K_red = 3`）、全部生产块 `4..8`（`K_total = 8`）**，`--upto-block 3` 严格等于「只加测试未加生产」。反证③（只还原 `deleteFromEditor` 生产块）→ `Tests  1 failed | 13 passed (14)`，删除用例变红，覆盖证明成立。
5. **CR613-05（MINOR）** `saveEditor` 入口在 `saving.value = true` 之前 `const { scope, projectId } = props`，`memoryFileWrite(scope, file.path, draft.value, projectId)` 只用调用时快照（写入 Owner decisions 3；Step 3/Done 以 `grep -cF "const { scope, projectId } = props"` = 2 钉住 `openEditor` + `saveEditor` 两处）。
6. **CR613-06（MINOR）** 所有带 `| tee`/重定向的 Verify bash 块首行加 `set -o pipefail`（让 vitest 失败透传为整段非 0）；每条 Verify 自带生成被 grep 日志的命令（vitest 后紧跟 `tee`/`>` 写 `/tmp/plan613-test.log` 或 `/tmp/plan613-reg.log`）；Done 测试门写成自包含单条命令（自己跑 vitest 落日志并判退出码与 `Tests  N passed` 行），不再依赖上一步旧日志。`NO_COLOR=1` 使 vitest 汇总行成为纯文本，`grep -qF` 才可靠（实测：无 `NO_COLOR` 时汇总行夹 ANSI 转义，`grep -qF "Tests  14 passed (14)"` 不匹配）。

### 第 1 轮评审结论与闭环（独立冷读评审 + 原评审闭环）

- **第 1 轮冷读评审（独立评审员，未参与起草）**：`VERDICT: REVISE`，6 条 finding（CR613-01..06，3 MAJOR + 1 MAJOR + 2 MINOR）。评审在 `/tmp` 干净副本实跑：红态 `--upto-block 3` exit=1、`Tests  5 failed | 9 passed (14)`（5 条新增用例失败断言逐条核对），全量 8 块绿 `Tests  14 passed (14)`、相邻回归 `Tests  12 passed (12)`，3 组 mutation 复跑确认承重守卫；主仓只读未改，`MemoryFilesPanel.vue`/`.test.ts` 的 `git status --porcelain` 为空，评审自建 `/tmp/cr613-r2` 已删。未跑项：真实 `FileEditor` 浏览器交互、主仓 `pnpm typecheck`（只读边界禁止）。
- **修订**：见上节 6 条逐项修改（`if (saving.value) return` 计数 2→3；删用例名 grep 改自包含 `NO_COLOR=1` 测试门；去死分支/中间态失败门；补 2 条 `deleteFromEditor` 用例；`saveEditor` 快照参数；Verify/Done 加 `set -o pipefail` 与自包含日志命令）。
- **原评审闭环（同一评审员查 CR613-01..06）**：`VERDICT: APPROVE`，6 条全部 `CLOSED`。闭环实跑证据：全量 8 块干净回放树 `MemoryFilesPanel.test.ts` `Tests  14 passed (14)`；只还原 `deleteFromEditor` 生产块 → `1 failed | 13 passed (14)`（唯一失败为删除在飞用例）；save/delete 收尾改回 `closeEditor()` → `2 failed | 12 passed (14)`；`editorAnswerIsLive` 改 `return true` → `2 failed | 12 passed (14)`；10 条 Done grep 在最终回放树逐条实测与计划期望相等；Done 目标门与相邻回归门（`Tests  (12 passed \(12\)|15 passed \(15\))`；612 第 1 轮修订后 `ProjectMemory` 变 9 个用例，本计划已把回归门正则同步为 `(12 passed \(12\)|16 passed \(16\))`）代入 scratch config 实跑 exit 0。
- **评审轮次**：full round = 1（第 1 轮 REVISE），同评审闭环 1 次（不计新 full round），最终 `APPROVE`。未跑项：真实 FileEditor 浏览器交互、Windows 真机（纯前端状态逻辑）、全量 `pnpm test`。
- **后序对齐备注（612 第 1 轮修订后）**：612 修订后 `ProjectMemory.test.ts` 由 5 个用例增至 9 个（新增切项目关编辑器用例）；本计划相邻回归期望同步为含/不含 612 两种值 `12 passed (12)` / `16 passed (16)`（Done 回归门正则同步）。本计划自身 8 块与 14 passed 不变。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。目标门 14 PASS、相邻门 16 PASS、`vue-tsc` 无输出；11 条 grep 门全中；reviewer 打开源码核对压缩 diff 里看似重复的两条 `editorAnswerIsLive` 守卫分别在 `try` 与 `catch` 两支（非重复写入）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-613-web-file-guards`，提交 `6947e531`（`fix(web): guard the memory file editor against late reads and closes while saving`）。
- **收口**：ff-only 落 dev `6947e531`（未 push）；worktree/分支已删。
