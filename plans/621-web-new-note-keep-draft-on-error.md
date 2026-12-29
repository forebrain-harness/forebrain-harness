# Plan 621: Web「New note」弹窗提交失败保留草稿并在弹窗内显示错误（F39）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环评审 APPROVE；CR621-06 行号引用已校正)

> **Executor instructions**: 按下面的 Steps 顺序逐步执行，每步只放本步列出的补丁块（块必须在 `## Steps` 的正文里、顺序与 `--list-blocks` 一致），每步末尾的 **Verify** 逐条实跑并确认给出预期输出/计数（红态必须真的红、绿态必须真的绿，PASS 计数与 `no tests to run` 为 0 都要核到）。遇到 `## STOP conditions` 任一条立刻停下、附完整输出上报，不得自行发挥、不得改动 Out of scope 文件、不得改 `plans/README.md` 或本计划文件（状态由 reviewer 维护）。本计划不含 Go 代码、不含 SQL 字面量、不新增 i18n key。

> **Drift check (run first)**:
> ```bash
> git status --porcelain -- frontend/src/components/memory/NewNoteDialog.vue frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts
> ```
> 干净 worktree 上该命令应无输出（若派发简报要求留工作区未提交，则只应出现你自己改动的路径）。然后对照 `## Current state` 的逐段函数摘录核对**内容**（不是行号）：`NewNoteDialog.vue` 的 `create()` / `close()` / `defineProps` / 模板 footer；`MemoriesView.vue` 与 `ProjectMemory.vue` 的 `createNote`、`<NewNoteDialog …>` 行与 `noteError` 应不存在；三个测试文件的 `it(` 计数应为 **5 / 7 / 9**。
> - 本计划 `Depends on: plans/612-project-memory-route-switch-sync.md`（已 APPROVE；**必须在 612 的改动已经落到你执行的那棵树上的前提下执行**——612 的 `ProjectMemory.vue` 块含 `watch(() => props.projectId, …)` 路由同步与 `<MemoryFilesPanel :key="projectId">`，并把 `ProjectMemory.test.ts` 的 `it(` 从 5 增到 9）。判定分工：**缺 612**（`grep -c 'key="projectId"' frontend/src/components/project/ProjectMemory.vue` 为 `0`，或 `grep -c "^  it(" frontend/src/components/project/ProjectMemory.test.ts` 不是 `9`）→ 走 `STOP 2`（前置 612 未合入），**不是** `STOP 1`；只有「612 在位但本计划要改的代码块摘录仍对不上」（例如 `createNote` 已改写、`NewNoteDialog.vue` 已有 `error` prop、`title.value = ''` 计数不是 3）才是 `STOP 1`。**实测提醒**：修订时（2026-12-28）主检出 `dev` tip 是 `0d16b05d`，其 `frontend/src/components/project/ProjectMemory.vue` 的 `key="projectId"` 计数为 `0`、`ProjectMemory.test.ts` 的 `it(` 只有 `5`——即 **612 尚未在这个主检出里合入**，直接在这里（或从该 tip 直切的干净 worktree）执行本计划会命中 `STOP 2`。执行前先确认你的 worktree 与 `## Current state` 一致（612 在位）。
> - 主检出工作区里另一轮已完成的「Recall 未引用 Excerpt 单行改多行」修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts` 及各自测试）与本计划 6 个文件**零交集**；从 `7d193fea` 切出的干净 worktree 不含它们属预期，不影响本计划的任何锚点与摘录。
> - 摘录内容对不上（例如 `createNote` 已经改成别的写法、`it(` 计数不是 5/7/9、`NewNoteDialog.vue` 已有 `error` prop）→ 触发 `STOP 1`（612 缺失的情形见上一条，走 `STOP 2`）。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只动两个已经各自有测试覆盖的前端页面与它们共用的弹窗组件；无 API、无状态库、无持久化契约变化；失败路径只是把已有的错误文案从遮罩后的页面行挪进弹窗并在失败时保留表单）
- **Depends on**: `plans/612-project-memory-route-switch-sync.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 = w1-src + 612 最终 5 块，`ProjectMemory.vue` 含路由同步与 `<MemoryFilesPanel :key="projectId">`，`ProjectMemory.test.ts` 9 个用例）——注意 `612` 需在执行树里在位，见上方 `Drift check` 与 `STOP 2`

## Owner decisions

以下契约由本批已定死，执行器**直接照抄**，不要换成别的命名/文案/位置（唯一依据是仓库既有写法与现有 i18n key，不新增 key、不改 `lib/api.ts`、不改 locale 文件）：

1. **`NewNoteDialog.vue` 的 props**：`open: boolean`（原有）+ 新增 `creating?: boolean`、`error?: string`，用 `withDefaults` 给默认值 `false` / `''`（两个宿主之外的既有测试只传 `{ open }`，必须继续能挂载）。`error` 是**展示用**字符串，清空由宿主负责（宿主在打开弹窗与提交开始时清）。
2. **弹窗内错误位**：在 `data-testid="memories-new-note-dialog"` 容器内、标题字段之前，插入一行
   `<p v-if="error" class="text-[12px] text-[var(--forebrain-danger)]" role="alert" data-testid="new-note-error">{{ error }}</p>`；
   `error` 为空时该节点**不存在**。文案由宿主 `getErrorMessage(e)` 原样传入，不拼接任何前缀/后缀、不加中点 `·`、不暴露内部字段/工具名/JSON、不说教。
3. **`Create` 按钮**：`:disabled="creating || !title.trim()"`；标签在创建中切到既有 key `t('common.loading')`（zh `加载中…` / en `Loading…`），其余时候仍是 `t('memories.newNoteCreate')`（zh `创建` / en `Create`）。
4. **`Cancel` 按钮与关闭**：Cancel 按钮加 `:disabled="creating"`；`close()` 第一行 `if (props.creating) return`——这条守卫是 `creating` 期间**唯一**挡住三条真实关闭路径的东西：`ForebrainModal.vue:17-23` 的 X 按钮（`@click="requestClose"`）、`ForebrainModal.vue:65-70` 的 capture 阶段 `document` Escape 监听（`onKeydown` → `requestClose`）、`ForebrainModal.vue:94-101` 的遮罩 pointerdown（`onInteractOutside` → `requestClose`），三者都会 `emit('close')` 落到本组件的 `close()`，而 `:disabled="creating"` 只覆盖 Cancel 按钮，挡不住它们；`creating` 为 false 时 `close()` 行为不变（清空表单后 `emit('close')`），既有「Cancel 清空 + 再开为空」语义与旧测试原样保留。
5. **`create()`**：第一行 `if (props.creating) return`，保留空标题守卫，**不再**在 `emit('submit', …)` 后清空 `title`/`content`（表单内容归 `close()` 与 `watch(open)` 清）；`emit('submit', { title: clean, content: content.value })` 的载荷不变。
6. **两个宿主的 `createNote(input)`**：首行 `if (creating.value) return`；开头 `pageError.value = ''`、`noteError.value = ''`；成功路径按原样关弹窗（`newNoteOpen.value = false`）后清 `noteError`、写 `notice`（`t('memories.createdNote', { path })`）、`await reload()`；**失败只写 `noteError.value = getErrorMessage(e)`**（弹窗保持打开、草稿留在弹窗里），**不再**把创建失败写进 `pageError`（`pageError` 仍在遮罩后的页面行上，创建失败不再复用它）。
7. **宿主的 `noteError` 与打开入口**：新增 `const noteError = ref('')`；把「新建笔记」按钮的 `@click="newNoteOpen = true"` 改成 `@click="openNewNote"`，`openNewNote()` 先 `noteError.value = ''` 再 `newNoteOpen.value = true`；`ProjectMemory.vue` 的 `watch(() => props.projectId, …)` 里随其它浮层状态一起把 `noteError.value = ''`。`<NewNoteDialog …>` 行改为 `:open="newNoteOpen" :creating="creating" :error="noteError" @close="newNoteOpen = false" @submit="createNote"`。
8. **不动**：`NewNoteDialog` 里不调 API；不改 `frontend/src/lib/api.ts`、`frontend/src/lib/memoryNotePath.ts`、`frontend/src/components/memory/MemoryFilesPanel.vue`、`frontend/src/locales/index.ts`（不新增 i18n key，全部复用既有 key 与原样透传的 error 字符串）；不改 `editors/vscode/webview/**` 的任何文件（其 `createNote`/`closeNewNote` 是本次对照的正确写法，只读参考）。

## Why this matters

新建笔记写盘失败（记忆目录不可写、网关 5xx、路径冲突重试打空）时，今天用户看到的是：弹窗瞬间被清空、按钮又变灰，草稿正文彻底没了，而真正的失败原因写在页面顶部的 `pageError` 上——它在遮罩后面，用户根本看不到，于是只看到「点了没反应、内容也没了」。用户只有两种下场：要么重新手打一遍刚写好的笔记，要么误以为已经创建成功而丢内容。修好后：写盘失败时弹窗仍在、草稿原样留着、错误原文就在弹窗里，用户直接再点一次「创建」即可重试；创建进行中按钮显示「加载中…」并挡住重入与误关，避免同一条笔记被写两次。

## Root cause and evidence

四个环节连成一条链（行号为 `7d193fea` + 612 基线树参考值，锚点以符号名为准）：

1. **触发**：用户在记忆页（`frontend/src/views/MemoriesView.vue:186`）或项目记忆页（`frontend/src/components/project/ProjectMemory.vue:225`）的 New note 弹窗里填好标题与正文，点「创建」。
2. **弹窗同步清空**：`frontend/src/components/memory/NewNoteDialog.vue:78-84` 的 `create()` 在 `emit('submit', …)` **之后立刻** `title.value = ''` / `content.value = ''`（`:82-83`），不等宿主的异步写盘结果；弹窗只有 `:disabled="!title.trim()"`（`:21`），没有 `creating`/`error` 任何入参，既无法防止重入，也没有错误显示位。
3. **失败只写遮罩后的行**：两个宿主的 `createNote` 都只在 `catch` 里 `pageError.value = getErrorMessage(e)`（`MemoriesView.vue:196`、`ProjectMemory.vue:235`），`newNoteOpen` 只在成功分支被置 false（`MemoriesView.vue:192`、`ProjectMemory.vue:231`）。而 `pageError` 渲染在页面顶部（`MemoriesView.vue:4-6`、`ProjectMemory.vue:10`），弹窗的遮罩由 `frontend/src/components/common/ForebrainModal.vue:4-8` 的 `forebrain-modal-mask` 盖在页面之上、弹窗内容本身 teleport 到 body——所以失败原因被遮罩挡住，用户看不到。
4. **症状**：失败一次 = 草稿没了（环节 2）+ 看不到原因（环节 3）+ 连点可能写两次（无重入守卫）。对照正确写法：`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue:170` 在弹窗内渲染 `<p v-if="pageError" class="ferr">`，`:187` 用 `:disabled="creating || !noteTitle.trim()"`，`closeNewNote` 在 `:401` `if (creating.value) return`，`createNote` 在 `:422` `if (!title || creating.value) return`，且只在成功分支清表单（`:430-433`）。

**复现与红态证据**（在 `/tmp` 隔离树 `scratch/a621` 里对基线树实跑；命令与日志见 `## 评审记录`）：Step 1 的 4 个测试块回放后、生产代码未改时，三个测试文件 `Test Files 3 failed (3)` / `Tests 8 failed | 21 passed (29)`，8 条新增用例逐条红：

- `MemoriesView > keeps the draft and says why inside the dialog when the note cannot be written`：`AssertionError: expected '' to be 'Deploy freeze'`（提交失败后标题输入框已被清空 = 草稿丢了）；
- `MemoriesView > writes the kept draft on the retry, closes, and opens clean next time`：`AssertionError: expected false to be true`（失败后弹窗内根本没有 `new-note-error` 节点）；
- `MemoriesView > writes one note when Create is pressed twice before the first write lands`：`AssertionError: expected '' to be 'Deploy freeze'`（`MemoriesView.test.ts:273`，挂起期间表单已被清空，页面也不显示忙态）；
- `NewNoteDialog > keeps the note as typed after Create, so a write that fails still has its draft`：`AssertionError: expected '' to be 'Deploy freeze'`；
- `NewNoteDialog > stops a second submit and a close while the page is still writing the note`：`AssertionError: expected undefined to be defined`（`new-note-create` 在 `creating=true` 时没有 `disabled`）；
- `NewNoteDialog > shows the page error inside the dialog, and nothing while there is none`：`Error: Unable to get [data-testid="new-note-error"] within: …`（弹窗内没有错误位）；
- `ProjectMemory > keeps the draft and says why inside the dialog when the note cannot be written`：`AssertionError: expected '' to be 'Deploy freeze'`；
- `ProjectMemory > writes the kept draft on the retry, closes, and opens clean next time`：`AssertionError: expected false to be true`（`ProjectMemory.test.ts:181`，`new-note-error` 节点不存在）。

同一次红态运行里 21 条既有用例全绿（5 + 7 + 9），因此这 8 条失败**只由本缺陷引起**，不是夹具问题；失败是测试断言失败，不是编译失败、不是 `no tests to run`。红态下三条**新增**断言（块 2 的 X/Escape 关闭、块 3/4 的「失败后关窗再开」）都还没轮到执行——每条用例都先在自己前面的断言（草稿仍在 / 弹窗内有错误位）上失败。它们的判红/判绿由下面的 mutation 反证单独证明（见 `## 评审记录`）。

**同缺陷其余路径核对**（实跑）：`grep -rln "NewNoteDialog" frontend/src` 只命中三个文件——`frontend/src/components/memory/NewNoteDialog.test.ts`、`frontend/src/components/project/ProjectMemory.vue`、`frontend/src/views/MemoriesView.vue`；`grep -rn "NewNote" frontend/src/router/` 无输出（路由里没有 New note 弹窗的引用，此前版本写成「`router/index.ts` 的懒加载路由」是错的）。即全仓只有两处 New note 弹窗宿主，都在本计划 In scope 内，一并修。VS Code 侧 `MemoriesSettingsPage.vue` 已经是正确写法（成功才清表单、`creating` 守卫、弹窗内有错误位），无需改动。

## Current state

（以下摘录均在基线树 `/private/tmp/memory-plans-gen/base/for-621` 实读，行号为参考。）

**`frontend/src/components/memory/NewNoteDialog.vue`** —— 两个记忆页共用的 New note 弹窗：只有标题与正文两个字段，路径规则归页面；组件注释明确「关闭即清空，再开为空」。它把关闭交给 `ForebrainModal` 的 `@close="close"`，而 `frontend/src/components/common/ForebrainModal.vue` 有三条各自独立 `emit('close')` 的路径：X 按钮（`:17-23` `@click="requestClose"`）、capture 阶段 `document` Escape 监听（`:65-70`，由 `:111` `document.addEventListener('keydown', onKeydown, true)` 安装）、遮罩上的 pointerdown（`:94-101` `onInteractOutside`）；加上弹窗自己的 Cancel 按钮，`close()` 一共四个入口。

```vue
    <div class="flex flex-col gap-3" data-testid="memories-new-note-dialog">
      <label class="block">
```
```vue
        <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" data-testid="new-note-cancel" @click="close">
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="!title.trim()"
          data-testid="new-note-create"
          @click="create"
        >
          {{ t('memories.newNoteCreate') }}
        </Button>
```
```ts
const props = defineProps<{ open: boolean }>()
```
```ts
function close(): void {
  title.value = ''
  content.value = ''
  emit('close')
}

function create(): void {
  const clean = title.value.trim()
  if (!clean) return
  emit('submit', { title: clean, content: content.value })
  title.value = ''
  content.value = ''
}
```

**`frontend/src/views/MemoriesView.vue`** —— 通用记忆文件页：工具栏（搜索 / 新建笔记 / 删除所选 / 重置全部）+ `MemoryFilesPanel` + 分页 + 页尾说明；`pageError` 在页面顶部（遮罩后）。

```vue
      <p v-if="pageError || error" class="rounded-lg border border-[var(--forebrain-danger)] bg-[var(--forebrain-bg-alt)] px-4 py-3 text-sm text-[var(--forebrain-danger)]">
        {{ pageError || error }}
      </p>
```
```vue
            :disabled="creating"
            data-testid="memories-new-note"
            @click="newNoteOpen = true"
```
```vue
    <NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />
```
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
```
```ts
/** A 404 names a free path; any other answer is no answer at all, so the note
 * fails loudly rather than being written over a file the read could not see. */
async function pathTaken(path: string): Promise<boolean> {
```
```ts
async function createNote(input: { title: string; content: string }) {
  creating.value = true
  pageError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('global', path, input.content)
    newNoteOpen.value = false
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    pageError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```

**`frontend/src/components/project/ProjectMemory.vue`** —— 项目空间的记忆 tab：同一套工具栏/表格/分页/说明（`data-testid` 前缀 `project-memories-`），项目 key 来自 shell 传来的 `project` 行；含 612 合入的 `watch(() => props.projectId, …)` 路由同步与 `<MemoryFilesPanel :key="projectId">`。

```vue
      <p v-if="pageError || error" class="text-[12px] text-[var(--forebrain-danger)]">{{ pageError || error }}</p>
```
```vue
            :disabled="creating"
            data-testid="project-memories-new-note"
            @click="newNoteOpen = true"
```
```vue
    <NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />
```
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
```
```ts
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
```ts
async function createNote(input: { title: string; content: string }) {
  creating.value = true
  pageError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('project', path, input.content, props.projectId)
    newNoteOpen.value = false
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    pageError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```

**测试文件现状（实读的挂载/夹具模式，新用例必须沿用）**：

- `frontend/src/components/memory/NewNoteDialog.test.ts`（5 个 `it(`）：`const mounted: VueWrapper[] = []`；`async function mountDialog(open = true): Promise<VueWrapper>`（`props: { open }`、`global: { directives: { tip }, stubs: { teleport: InlineTeleport } }`、`attachTo: document.body`）；`beforeAll(() => setLocale('zh'))`；`afterEach` 卸载全部并 `document.body.innerHTML = ''` + `vi.restoreAllMocks()`。本计划把 helper 扩展成 `mountDialog(open = true, extra: { creating?: boolean; error?: string } = {})`，`props: { open, ...extra }`（既有 5 条用例调用形态不变）。
- `frontend/src/views/MemoriesView.test.ts`（7 个 `it(`）：`function file(overrides)`、`rows()`、`async function mountPage()`（`mount(MemoriesView, …)`，无 props）；`beforeEach` 里 `vi.spyOn(forebrainApi, 'memoryFilesPage')` 返回 2 行/总 23 与 `vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({...})`。既有新建用例的写法可参照 `creates a note at the library's stamped path in the global scope`（用 `vi.useFakeTimers({ toFake: ['Date'] })` 钉时间戳、`memoryFileRead` reject `{ response: { status: 404 } }` 让 `nextFreeNotePath` 认第一个候选路径为空闲、`memoryFileWrite` mock 成 `{ ok: true, path: '' }`）。
- `frontend/src/components/project/ProjectMemory.test.ts`（9 个 `it(`，含 612 的两条路由同步用例）：`function project(overrides)`（`projectKey: 'proj-key'`）、`function file(overrides)`、`async function mountTab(overrides = {}, projectId = 'p1')`；`beforeEach` 同型 mock。既有新建用例：`creates a note at the library's stamped path in the project's scope`。
- 真实 helper 签名（实读）：`frontend/src/lib/api.ts:29` `export function getErrorMessage(error: unknown): string`（依次取 `err.response.data` → 字符串 / `data.error` / `data.message`，否则 `err.message`，最后 `'Request failed'`）；`frontend/src/lib/api.ts:4198` `memoryFileWrite(scope: 'global' | 'project', path: string, content: string, projectId?: string)`；`frontend/src/lib/memoryNotePath.ts` `nextFreeNotePath(title, now, exists)`（首个 `exists` 返回 false 的候选即结果；候选名形如 `extensions/ad_hoc/notes/<UTC 戳>-<slug>.md`）。
- 既有 i18n key（实读 `frontend/src/locales/index.ts`）：zh `memories.newNoteCreate` = `创建`、`common.loading` = `加载中…`、`common.cancel` = `取消`、`memories.createdNote` = `已创建 {path}`；en 分别为 `Create` / `Loading…` / `Cancel` / `Created {path}`。
- 项目约定：前端单测 `vitest` + `@vue/test-utils`，挂载时 `stubs: { teleport: InlineTeleport }`、zh locale 下断言；2 空格、无分号、单引号；界面文案不用中点 `·`、不暴露内部字段/工具名/JSON、不说教；Conventional Commits + `git commit -s` + `Executed-by` footer；`pnpm test -- <file>` 不过滤单文件，单文件一律 `pnpm exec vitest run <file>`。

## Commands you will need

执行器在自己的 worktree 根目录（设为 `$WT`，如 `.worktrees/plan-621`）下跑；前端命令先 `cd frontend`。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`、无需 `pkg/gateway/dist`、无需 `FOREBRAIN_HOME`。

worktree 的 `node_modules` 是 gitignored，先在缺件时准备一次（与 plan 610/614 同型）：`$MAIN_CHECKOUT` 为主检出路径（派发方告知，命令里不要写死 `/Users/...`）：

```bash
cd "$WT"
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
ls -d frontend/node_modules/vitest ai-elements-vue/packages/shadcn-vue/node_modules/reka-ui
```

若 `vue-tsc` 报 `../ai-elements-vue/**` 的 `Cannot find module 'reka-ui' / '@vueuse/core' / 'shiki'` 之类错，那是缺上面 `ai-elements-vue/packages/*/node_modules` 软链的环境错、不是本次改动引入（补齐后应 exit 0 无输出）。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- frontend/src/components/memory/NewNoteDialog.vue frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` | 开始为空；Step 1 后只列三个 test 文件；Step 2 起再加 `NewNoteDialog.vue`；Step 3 起再加 `MemoriesView.vue`；Step 4 起 6 个文件全列 |
| 弹窗测试（red / green） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory/NewNoteDialog.test.ts > /tmp/plan621-dialog.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | Step 1 红态：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  3 failed \| 5 passed (8)`；Step 2 起绿态：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  8 passed (8)`、`grep -c 'FAIL' /tmp/plan621-dialog.log` 为 `0` |
| 通用记忆页测试（red / green） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts > /tmp/plan621-view.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | Step 1 红态：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  3 failed \| 7 passed (10)`；Step 3 起绿态：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  10 passed (10)`、`grep -c 'FAIL'` 为 `0` |
| 项目记忆页测试（red / green） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan621-proj.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | Step 1 红态：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  2 failed \| 9 passed (11)`；Step 4 起绿态：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  11 passed (11)`、`grep -c 'FAIL'` 为 `0` |
| 相邻回归（记忆面板 + 三个目标文件） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-reg.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | `vitest-exit=0`、`Test Files  4 passed (4)`、`Tests  36 passed (36)`（`NewNoteDialog.test.ts` 8 + `MemoryFilesPanel.test.ts` 7 + `MemoriesView.test.ts` 10 + `ProjectMemory.test.ts` 11）、`grep -c 'FAIL'` 为 `0` |
| 类型检查 | `cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan621-tsc.log 2>&1; echo "tsc-exit=$?"; test ! -s /tmp/plan621-tsc.log && echo "tsc-log-empty"` | `tsc-exit=0` 且打印 `tsc-log-empty`（`pnpm typecheck` 就是同一条 `vue-tsc --noEmit`；带 `--incremental false` 免得在树里留 `tsconfig.tsbuildinfo`） |
| 改动范围 | `git diff --name-only -- frontend/src/components/memory/NewNoteDialog.vue frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` | 恰好这 6 个路径（数行用 `grep -c ''`，不是 `wc -l`） |

说明（避免假绿）：

- 测试一律用**重定向 + `$?`**（或 `set -o pipefail` 后再管），不要只写 `... | tee`：管道会吞掉 vitest 的退出码，`| tee` 后 `echo $?` 恒为 0。
- `NO_COLOR=1` 让日志不带 ANSI 转义，`grep -E "Test Files|Tests "` / `grep -c 'FAIL'` 才能按字面匹配。
- 本计划的测试没有 `-run`/用例名正则过滤，不需要 fenced 正则块；一律整文件跑，判据看 `Test Files`/`Tests` 计数与 `FAIL` 计数。
- 没有 `pnpm test -- <file>`（不过滤单文件）；没有 `/Users/...` 硬编码；没有 `git stash`。
- **macOS 的 BSD `wc` 会左补空格**（`wc -l < 空文件` 输出 `[       0]`，4 行输出 `[       4]`），所以本计划一律不用 `wc -l`/`wc -c` 做等值判据：判「文件为空」用 `test ! -s <file>`，判「行数等于 N」用 `grep -c '' <file>`。类型检查的 `tsc-log-lines` 就用 `grep -c ''`，Step 4 的 `GREEN-OK` 链用 `test ! -s`。

## Scope

**In scope**（只许修改这 6 个文件，硬边界）：

- `frontend/src/components/memory/NewNoteDialog.vue`：加 `creating`/`error` props、错误位 `<p>`、Create/Cancel 的禁用以 loading 标签、`close()`/`create()` 的 `creating` 守卫、删掉提交后的同步清空、更新组件注释。其它模板与 `watch(open)` 原样不动。
- `frontend/src/components/memory/NewNoteDialog.test.ts`：`mountDialog` helper 扩第二个可选参数 + 追加 3 条用例（`it(` 由 5 变 8），不加 import，不改既有 5 条。
- `frontend/src/views/MemoriesView.vue`：新建按钮改走 `openNewNote`、`<NewNoteDialog …>` 传 `:creating`/`:error`、加 `noteError` ref、`createNote` 加重入守卫与错误分流。
- `frontend/src/views/MemoriesView.test.ts`：追加 3 条用例（`it(` 由 7 变 10），不加 import，不改既有 7 条。
- `frontend/src/components/project/ProjectMemory.vue`：同型改动 + `watch(() => props.projectId, …)` 里补一行 `noteError.value = ''`。
- `frontend/src/components/project/ProjectMemory.test.ts`：追加 2 条用例（`it(` 由 9 变 11），不加 import，不改既有 9 条（含 612 的两条路由同步用例）。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（reviewer 维护状态）。
- `plans/612-project-memory-route-switch-sync.md` 及其它兄弟计划（`613-web-memory-files-editor-guards.md`、`614-vscode-memories-settings-state-guards.md`、`622-vscode-memories-settings-dialog-style.md`、`626-memory-doc-and-dead-wrappers-cleanup.md`）负责的文件——`ProjectMemory.vue` 的 612 路由同步、`MemoryFilesPanel.vue` 的编辑器守卫（613）、VS Code `MemoriesSettingsPage.vue`（614/622）、`pkg/memory` 与文档清理（626）都不动。
- `frontend/src/lib/api.ts`、`frontend/src/lib/memoryNotePath.ts`、`frontend/src/composables/useServerList.ts`、`frontend/src/components/common/ForebrainModal.vue`（共享弹窗契约，只调用不改）。
- `frontend/src/locales/index.ts`：**不新增 key**（本计划不越界扩 scope；若评审认为需要新文案 key，由主控另行扩清单）。
- `frontend/src/components/memory/MemoryFilesPanel.vue`：New note 之外的面板逻辑不改。
- 主检出里未提交的「Recall 未引用 Excerpt」修复相关的 6 个文件（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts` 及各自测试）。
- 任何「顺手」重构：`deleteSelected`/`resetAll` 的错误分流、`pageError` 与 `error` 的合并、弹窗表单校验、`NewNoteDialog` 暴露 `defineExpose`、给其它弹窗加错误位。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：
  `git commit -s -m "fix(memory): keep the new note draft and show the write error inside the dialog"`
  正文可写一句根因（弹窗在 emit 后同步清空表单、失败只写遮罩后的页面错误行）。提交必须通过 `scripts/check-commit-message.sh`（Conventional Commits，header ≤ 72），并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（例如 `Executed-by: qkey/deepseek-flash@max`）。footer 用面向用户展示的模型显示名，不要写内部 model id。
- 若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- frontend/src/components/memory/NewNoteDialog.vue frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts
grep -c "const props = defineProps<{ open: boolean }>()" frontend/src/components/memory/NewNoteDialog.vue
grep -c "title.value = ''" frontend/src/components/memory/NewNoteDialog.vue
grep -c "new-note-error" frontend/src/components/memory/NewNoteDialog.vue
grep -c 'NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote"' frontend/src/views/MemoriesView.vue frontend/src/components/project/ProjectMemory.vue
grep -c "noteError" frontend/src/views/MemoriesView.vue frontend/src/components/project/ProjectMemory.vue
grep -c "pageError.value = getErrorMessage(e)" frontend/src/views/MemoriesView.vue frontend/src/components/project/ProjectMemory.vue
grep -c "^  it(" frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.test.ts
grep -c "watch(" frontend/src/components/project/ProjectMemory.vue
grep -c "MemoryFilesPanel" frontend/src/components/project/ProjectMemory.vue
```

在基线树上实跑得到的期望输出（逐条核对，任一不符 → `STOP 1`）：

| 命令 | 期望 |
|---|---|
| `git status --porcelain -- <6 路径>` | 无输出（干净 worktree；若派发简报要求留未提交则只列你自己的改动） |
| `grep -c "const props = defineProps<{ open: boolean }>()" NewNoteDialog.vue` | `1` |
| `grep -c "title.value = ''" NewNoteDialog.vue` | `3`（`watch(open)`、`close()`、`create()` 各一处） |
| `grep -c "new-note-error" NewNoteDialog.vue` | `0` |
| `grep -c 'NewNoteDialog :open="newNoteOpen" …' MemoriesView.vue ProjectMemory.vue` | 各 `1` |
| `grep -c "noteError" MemoriesView.vue ProjectMemory.vue` | 各 `0` |
| `grep -c "pageError.value = getErrorMessage(e)" MemoriesView.vue ProjectMemory.vue` | 各 `3`（`deleteSelected`、`resetAll`、`createNote`） |
| `grep -c "^  it(" <三个测试文件>` | `5` / `7` / `9` |
| `grep -c "watch(" ProjectMemory.vue` | `2`（`hasScope` 与 `projectId`，612 合入后） |

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

只放测试的 4 个 EDIT 块（块 1–4）。改完跑 Verify，必须看到 8 条新用例红、21 条旧用例绿。**本步结束后累计补丁块数 = 4 = `K_red`**（主控/评审用 `python3 /tmp/memory-plans-gen/replay.py --plan plans/621-web-new-note-keep-draft-on-error.md --tree <副本> --upto-block 4` 机械验证到此为止是红）。

块 1：`NewNoteDialog.test.ts` 的 `mountDialog` helper 扩一个可选的 `extra`，好让新用例把 `creating`/`error` 传给弹窗（既有 5 条调用 `mountDialog()` / `mountDialog(false)` 形态不变）。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.test.ts -->
Find:
```ts
async function mountDialog(open = true): Promise<VueWrapper> {
  const wrapper = mount(NewNoteDialog, {
    props: { open },
```
Replace:
```ts
async function mountDialog(open = true, extra: { creating?: boolean; error?: string } = {}): Promise<VueWrapper> {
  const wrapper = mount(NewNoteDialog, {
    props: { open, ...extra },
```

块 2：`NewNoteDialog.test.ts` describe 末尾追加 3 条用例（提交不清空、`creating` 挡住二次提交与关闭、`error` 在弹窗内出现/消失）。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.test.ts -->
Find:
```ts
  it('opens on an empty form, never with the last note still in it', async () => {
    const wrapper = await mountDialog(false)

    await wrapper.setProps({ open: true })
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
  })
})
```
Replace:
```ts
  it('opens on an empty form, never with the last note still in it', async () => {
    const wrapper = await mountDialog(false)

    await wrapper.setProps({ open: true })
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('keeps the note as typed after Create, so a write that fails still has its draft', async () => {
    const wrapper = await mountDialog()

    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Freeze deploys until 1 月 5 日')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')

    expect(wrapper.emitted('submit')).toHaveLength(1)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('Freeze deploys until 1 月 5 日')
  })

  it('stops a second submit and a close while the page is still writing the note', async () => {
    const wrapper = await mountDialog()
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')

    await wrapper.setProps({ creating: true })

    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="new-note-create"]').text()).toBe('加载中…')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    expect(wrapper.emitted('submit')).toBeUndefined()
    // A close would drop the note the page is still writing: Cancel, the X and
    // Escape all reach close() while the write is in the air.
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await wrapper.get('.forebrain-modal-close').trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('shows the page error inside the dialog, and nothing while there is none', async () => {
    const wrapper = await mountDialog()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)

    await wrapper.setProps({ error: 'memory directory is not writable' })

    expect(wrapper.get('[data-testid="new-note-error"]').text()).toBe('memory directory is not writable')

    await wrapper.setProps({ error: '' })
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
  })
})
```

块 3：`MemoriesView.test.ts` 追加 3 条真挂载用例（失败保留草稿 + 弹窗内错误；重试成功关闭并再开为空；挂起期间挡二次提交）。

<!-- EDIT frontend/src/views/MemoriesView.test.ts -->
Find:
```ts
  it('cancels the New note dialog without writing anything', async () => {
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })

    const wrapper = await mountPage()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()

    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })
})
```
Replace:
```ts
  it('cancels the New note dialog without writing anything', async () => {
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })

    const wrapper = await mountPage()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()

    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })

  it('keeps the draft and says why inside the dialog when the note cannot be written', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockRejectedValue({
      response: { data: { error: 'memory directory is not writable' } },
    })

    const wrapper = await mountPage()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen until 1 月 5 日')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(1)
    // The dialog is still up with the note as typed, and the reason is inside
    // it: the page's own error line sits behind the mask where nobody reads it.
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('Deploys stay frozen until 1 月 5 日')
    expect(wrapper.get('[data-testid="new-note-error"]').text()).toBe('memory directory is not writable')
    expect(wrapper.get('[data-testid="memories-new-note"]').attributes('disabled')).toBeUndefined()

    // Closing the failed dialog drops its message: the next New note starts clean.
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
  })

  it('writes the kept draft on the retry, closes, and opens clean next time', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi
      .spyOn(forebrainApi, 'memoryFileWrite')
      .mockRejectedValueOnce({ response: { data: { error: 'memory directory is not writable' } } })
      .mockResolvedValue({ ok: true, path: '' })

    const wrapper = await mountPage()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(true)

    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(2)
    expect(write.mock.calls[1][2]).toBe('Deploys stay frozen')
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已创建 extensions/ad_hoc/notes/')
    expect(vi.mocked(forebrainApi.memoryFilesPage).mock.calls.length).toBeGreaterThan(1)

    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
  })

  it('writes one note when Create is pressed twice before the first write lands', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    let land!: (value: { ok: boolean; path: string }) => void
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockImplementation(
      () => new Promise<{ ok: boolean; path: string }>((resolve) => { land = resolve }),
    )

    const wrapper = await mountPage()
    await wrapper.find('[data-testid="memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    // The first write is still in the air: the note is still in the form,
    // Create says it is busy, and pressing it again writes nothing.
    expect(write).toHaveBeenCalledTimes(1)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect(wrapper.get('[data-testid="new-note-create"]').text()).toBe('加载中…')
    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(1)

    land({ ok: true, path: '' })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已创建 extensions/ad_hoc/notes/')
  })
})
```

块 4：`ProjectMemory.test.ts` 追加 2 条真挂载用例（项目作用域的失败保留草稿 + 弹窗内错误；重试成功关闭并再开为空）。

<!-- EDIT frontend/src/components/project/ProjectMemory.test.ts -->
Find:
```ts
  it('cancels the New note dialog without writing anything', async () => {
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()

    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })
```
Replace:
```ts
  it('cancels the New note dialog without writing anything', async () => {
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite')
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()

    expect(write).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
  })

  it('keeps the draft and says why inside the dialog when the note cannot be written', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi.spyOn(forebrainApi, 'memoryFileWrite').mockRejectedValue({
      response: { data: { error: 'memory directory is not writable' } },
    })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(true)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('Deploys stay frozen')
    expect(wrapper.get('[data-testid="new-note-error"]').text()).toBe('memory directory is not writable')

    // Closing the failed dialog drops its message: the next New note starts clean.
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
  })

  it('writes the kept draft on the retry, closes, and opens clean next time', async () => {
    vi.spyOn(forebrainApi, 'memoryFileRead').mockRejectedValue({ response: { status: 404 } })
    const write = vi
      .spyOn(forebrainApi, 'memoryFileWrite')
      .mockRejectedValueOnce({ response: { data: { error: 'memory directory is not writable' } } })
      .mockResolvedValue({ ok: true, path: '' })

    const wrapper = await mountTab()
    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Deploys stay frozen')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(true)

    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    await flushPromises()

    expect(write).toHaveBeenCalledTimes(2)
    expect(write.mock.calls[1][0]).toBe('project')
    expect(write.mock.calls[1][2]).toBe('Deploys stay frozen')
    expect(write.mock.calls[1][3]).toBe('p1')
    expect(wrapper.find('[data-testid="memories-new-note-dialog"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('已创建 extensions/ad_hoc/notes/')

    await wrapper.find('[data-testid="project-memories-new-note"]').trigger('click')
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
  })
```

**Verify（红态，本步必须红）**：

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/NewNoteDialog.test.ts > /tmp/plan621-dialog.log 2>&1; rc1=$?; echo "dialog-exit=$rc1"
grep -E "Test Files|Tests " /tmp/plan621-dialog.log
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts > /tmp/plan621-view.log 2>&1; rc2=$?; echo "view-exit=$rc2"
grep -E "Test Files|Tests " /tmp/plan621-view.log
NO_COLOR=1 pnpm exec vitest run src/components/project/ProjectMemory.test.ts > /tmp/plan621-proj.log 2>&1; rc3=$?; echo "proj-exit=$rc3"
grep -E "Test Files|Tests " /tmp/plan621-proj.log
grep -h "^ FAIL" /tmp/plan621-dialog.log /tmp/plan621-view.log /tmp/plan621-proj.log
test "$rc1" = 1 && test "$rc2" = 1 && test "$rc3" = 1 && echo "RED-OK"
```

期望（实跑值，逐条核对）：`dialog-exit=1` + `Tests  3 failed | 5 passed (8)`；`view-exit=1` + `Tests  3 failed | 7 passed (10)`；`proj-exit=1` + `Tests  2 failed | 9 passed (11)`；三个文件合计 `Test Files 3 failed (3)`、`Tests 8 failed | 21 passed (29)`；`grep -h "^ FAIL"` 正好列出下面 8 行；末行打印 `RED-OK`：

```
 FAIL  src/components/memory/NewNoteDialog.test.ts > NewNoteDialog > keeps the note as typed after Create, so a write that fails still has its draft
 FAIL  src/components/memory/NewNoteDialog.test.ts > NewNoteDialog > stops a second submit and a close while the page is still writing the note
 FAIL  src/components/memory/NewNoteDialog.test.ts > NewNoteDialog > shows the page error inside the dialog, and nothing while there is none
 FAIL  src/views/MemoriesView.test.ts > MemoriesView > keeps the draft and says why inside the dialog when the note cannot be written
 FAIL  src/views/MemoriesView.test.ts > MemoriesView > writes the kept draft on the retry, closes, and opens clean next time
 FAIL  src/views/MemoriesView.test.ts > MemoriesView > writes one note when Create is pressed twice before the first write lands
 FAIL  src/components/project/ProjectMemory.test.ts > ProjectMemory > keeps the draft and says why inside the dialog when the note cannot be written
 FAIL  src/components/project/ProjectMemory.test.ts > ProjectMemory > writes the kept draft on the retry, closes, and opens clean next time
```

失败断言应是 `AssertionError: expected '' to be 'Deploy freeze'` / `AssertionError: expected undefined to be defined` / `AssertionError: expected false to be true` / `Error: Unable to get [data-testid="new-note-error"] …`（**不是**编译错误、**不是** `no tests to run`）。若出现 TS/导入编译错或失败条数不是 8 → `STOP 5`。

### Step 2: `NewNoteDialog.vue` —— 保留草稿、`creating`/`error` 入参、弹窗内错误位（块 5–9）

本步 5 个 EDIT 块都改 `frontend/src/components/memory/NewNoteDialog.vue`；新增的两个 prop 都有默认值，所以此刻两个宿主尚未传参也能编译、既有测试不受影响。做完本步，`NewNoteDialog.test.ts` 必须 8 条全绿（块 2 里对弹窗的 3 条新用例必须在这一步转绿）。

块 5：模板里加弹窗内错误位（`data-testid="new-note-error"`，仅 `error` 非空时渲染）。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.vue -->
Find:
```vue
    <div class="flex flex-col gap-3" data-testid="memories-new-note-dialog">
      <label class="block">
```
Replace:
```vue
    <div class="flex flex-col gap-3" data-testid="memories-new-note-dialog">
      <p v-if="error" class="text-[12px] text-[var(--forebrain-danger)]" role="alert" data-testid="new-note-error">{{ error }}</p>
      <label class="block">
```

块 6：footer 两个按钮——Cancel 在创建中禁用，Create 在创建中禁用并切到既有 `common.loading` 文案。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.vue -->
Find:
```vue
        <Button type="button" class="forebrain-btn forebrain-btn-ghost h-auto text-xs" data-testid="new-note-cancel" @click="close">
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="!title.trim()"
          data-testid="new-note-create"
          @click="create"
        >
          {{ t('memories.newNoteCreate') }}
        </Button>
```
Replace:
```vue
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-ghost h-auto text-xs"
          :disabled="creating"
          data-testid="new-note-cancel"
          @click="close"
        >
          {{ t('common.cancel') }}
        </Button>
        <Button
          type="button"
          class="forebrain-btn forebrain-btn-primary h-auto text-xs"
          :disabled="creating || !title.trim()"
          data-testid="new-note-create"
          @click="create"
        >
          {{ creating ? t('common.loading') : t('memories.newNoteCreate') }}
        </Button>
```

块 7：组件注释补一段说明提交不再清空表单、失败原因走 `error` 显示在弹窗内。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.vue -->
Find:
```ts
 * half-written note nobody remembers.
 */
```
Replace:
```ts
 * half-written note nobody remembers. A submit leaves the note in the form:
 * the page closes the dialog once the note has landed, so a write that fails
 * keeps the draft and says why through `error` inside this dialog, where the
 * writer can read it, instead of on the page behind the mask.
 */
```

块 8：props 加 `creating?: boolean` 与 `error?: string`（带默认值，既有只传 `{ open }` 的调用不变）。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.vue -->
Find:
```ts
const props = defineProps<{ open: boolean }>()
```
Replace:
```ts
const props = withDefaults(defineProps<{ open: boolean; creating?: boolean; error?: string }>(), {
  creating: false,
  error: '',
})
```

块 9：`close()` 在创建中不关，`create()` 挡重入且不再清空表单。

<!-- EDIT frontend/src/components/memory/NewNoteDialog.vue -->
Find:
```ts
function close(): void {
  title.value = ''
  content.value = ''
  emit('close')
}

function create(): void {
  const clean = title.value.trim()
  if (!clean) return
  emit('submit', { title: clean, content: content.value })
  title.value = ''
  content.value = ''
}
```
Replace:
```ts
function close(): void {
  // A write in the air keeps the dialog up: closing it would hide a failure
  // and with it the note that was typed.
  if (props.creating) return
  title.value = ''
  content.value = ''
  emit('close')
}

function create(): void {
  if (props.creating) return
  const clean = title.value.trim()
  if (!clean) return
  // The note stays in the form until the page says it landed: a failed write
  // must not cost the draft.
  emit('submit', { title: clean, content: content.value })
}
```

**Verify（块 5–9 后，`NewNoteDialog.test.ts` 必须转绿）**：

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/NewNoteDialog.test.ts > /tmp/plan621-dialog.log 2>&1; rc=$?; echo "dialog-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan621-dialog.log
grep -c 'FAIL' /tmp/plan621-dialog.log || true
test "$rc" = 0 && grep -qF "Tests  8 passed (8)" /tmp/plan621-dialog.log && test "$(grep -c 'FAIL' /tmp/plan621-dialog.log)" = 0 && echo "STEP2-OK"
```

期望：`dialog-exit=0`、`Test Files  1 passed (1)`、`Tests  8 passed (8)`、`FAIL` 计数 `0`、末行 `STEP2-OK`。（此刻宿主两条新用例仍是红的：两个页面还没传 `:error`/`:creating`，这是预期的中间态。）

### Step 3: `MemoriesView.vue` —— 失败留在弹窗内、成功才关闭（块 10–13）

本步 4 个 EDIT 块都改 `frontend/src/views/MemoriesView.vue`。做完本步，`MemoriesView.test.ts` 必须 10 条全绿。

块 10：新建按钮改走 `openNewNote`（打开即清掉上一次的失败文案）。

<!-- EDIT frontend/src/views/MemoriesView.vue -->
Find:
```vue
            :disabled="creating"
            data-testid="memories-new-note"
            @click="newNoteOpen = true"
```
Replace:
```vue
            :disabled="creating"
            data-testid="memories-new-note"
            @click="openNewNote"
```

块 11：`<NewNoteDialog …>` 把 `creating` 与 `noteError` 传下去。

<!-- EDIT frontend/src/views/MemoriesView.vue -->
Find:
```vue
    <NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />
```
Replace:
```vue
    <NewNoteDialog :open="newNoteOpen" :creating="creating" :error="noteError" @close="newNoteOpen = false" @submit="createNote" />
```

块 12：加 `noteError` ref（页面顶部的 `pageError` 在遮罩后，创建失败不复用它）。

<!-- EDIT frontend/src/views/MemoriesView.vue -->
Find:
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
```
Replace:
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
/** Why the last note could not be written, shown inside the dialog: the page's
 * own error line sits behind the mask. */
const noteError = ref('')
```

块 13：`createNote` 加重入守卫、错误分流到 `noteError`、成功后才关闭并清错误。

<!-- EDIT frontend/src/views/MemoriesView.vue -->
Find:
```ts
async function createNote(input: { title: string; content: string }) {
  creating.value = true
  pageError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('global', path, input.content)
    newNoteOpen.value = false
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    pageError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```
Replace:
```ts
/** A fresh note starts on a clean dialog: the last write's message does not
 * belong over it. */
function openNewNote(): void {
  noteError.value = ''
  newNoteOpen.value = true
}

/** A note that cannot be written keeps the dialog up with its draft and says
 * why inside it; only a note that landed closes the dialog. */
async function createNote(input: { title: string; content: string }) {
  if (creating.value) return
  creating.value = true
  pageError.value = ''
  noteError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('global', path, input.content)
    newNoteOpen.value = false
    noteError.value = ''
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    noteError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```

**Verify（块 10–13 后，`MemoriesView.test.ts` 必须转绿）**：

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts > /tmp/plan621-view.log 2>&1; rc=$?; echo "view-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan621-view.log
grep -c 'FAIL' /tmp/plan621-view.log || true
test "$rc" = 0 && grep -qF "Tests  10 passed (10)" /tmp/plan621-view.log && test "$(grep -c 'FAIL' /tmp/plan621-view.log)" = 0 && echo "STEP3-OK"
```

期望：`view-exit=0`、`Test Files  1 passed (1)`、`Tests  10 passed (10)`、`FAIL` 计数 `0`、末行 `STEP3-OK`。（此刻 `ProjectMemory.test.ts` 的两条新用例仍是红的。）

### Step 4: `ProjectMemory.vue` —— 同一个契约落到项目作用域（块 14–18）

本步 5 个 EDIT 块都改 `frontend/src/components/project/ProjectMemory.vue`。做完本步，三个测试文件全绿，再跑相邻回归与类型检查。**本步结束后累计补丁块数 = 18 = `K_total`**（全量回放 `python3 /tmp/memory-plans-gen/replay.py --plan plans/621-web-new-note-keep-draft-on-error.md --tree <副本>` 到 18 块即绿态）。

块 14：新建按钮改走 `openNewNote`。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```vue
            :disabled="creating"
            data-testid="project-memories-new-note"
            @click="newNoteOpen = true"
```
Replace:
```vue
            :disabled="creating"
            data-testid="project-memories-new-note"
            @click="openNewNote"
```

块 15：`<NewNoteDialog …>` 把 `creating` 与 `noteError` 传下去。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```vue
    <NewNoteDialog :open="newNoteOpen" @close="newNoteOpen = false" @submit="createNote" />
```
Replace:
```vue
    <NewNoteDialog :open="newNoteOpen" :creating="creating" :error="noteError" @close="newNoteOpen = false" @submit="createNote" />
```

块 16：加 `noteError` ref。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
```
Replace:
```ts
const newNoteOpen = ref(false)
const creating = ref(false)
/** Why the last note could not be written, shown inside the dialog: the tab's
 * own error line sits behind the mask. */
const noteError = ref('')
```

块 17：路由切到另一个项目时，上一个项目的失败文案也跟着丢掉。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```ts
    confirmReset.value = false
    newNoteOpen.value = false
    filters.value = { scope: 'project', projectId: nextPid }
```
Replace:
```ts
    confirmReset.value = false
    newNoteOpen.value = false
    noteError.value = ''
    filters.value = { scope: 'project', projectId: nextPid }
```

块 18：`createNote` 同型改造（入参重入守卫、错误分流到 `noteError`、成功后才关闭并清错误），并加 `openNewNote`。

<!-- EDIT frontend/src/components/project/ProjectMemory.vue -->
Find:
```ts
async function createNote(input: { title: string; content: string }) {
  creating.value = true
  pageError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('project', path, input.content, props.projectId)
    newNoteOpen.value = false
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    pageError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```
Replace:
```ts
/** A fresh note starts on a clean dialog: the last write's message does not
 * belong over it. */
function openNewNote(): void {
  noteError.value = ''
  newNoteOpen.value = true
}

/** A note that cannot be written keeps the dialog up with its draft and says
 * why inside it; only a note that landed closes the dialog. */
async function createNote(input: { title: string; content: string }) {
  if (creating.value) return
  creating.value = true
  pageError.value = ''
  noteError.value = ''
  try {
    const path = await nextFreeNotePath(input.title, new Date(), pathTaken)
    await forebrainApi.memoryFileWrite('project', path, input.content, props.projectId)
    newNoteOpen.value = false
    noteError.value = ''
    notice.value = t('memories.createdNote', { path })
    await reload()
  } catch (e: unknown) {
    noteError.value = getErrorMessage(e)
  } finally {
    creating.value = false
  }
}
```

**Verify（块 14–18 后：三文件全绿 + 相邻回归 + 类型检查）**：

```bash
set -o pipefail
cd frontend
NO_COLOR=1 pnpm exec vitest run src/components/memory/NewNoteDialog.test.ts src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-test.log 2>&1; rc=$?; echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan621-test.log
grep -c 'FAIL' /tmp/plan621-test.log || true
NO_COLOR=1 pnpm exec vitest run src/components/memory src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-reg.log 2>&1; reg=$?; echo "reg-exit=$reg"
grep -E "Test Files|Tests " /tmp/plan621-reg.log
grep -c 'FAIL' /tmp/plan621-reg.log || true
pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan621-tsc.log 2>&1; tsc=$?; echo "tsc-exit=$tsc"
echo "tsc-log-lines=$(grep -c '' /tmp/plan621-tsc.log || true)"
test "$rc" = 0 && grep -qF "Test Files  3 passed (3)" /tmp/plan621-test.log && grep -qF "Tests  29 passed (29)" /tmp/plan621-test.log && test "$(grep -c 'FAIL' /tmp/plan621-test.log)" = 0 && test "$reg" = 0 && grep -qF "Test Files  4 passed (4)" /tmp/plan621-reg.log && grep -qF "Tests  36 passed (36)" /tmp/plan621-reg.log && test "$(grep -c 'FAIL' /tmp/plan621-reg.log)" = 0 && test "$tsc" = 0 && test ! -s /tmp/plan621-tsc.log && echo "GREEN-OK"
```

期望：`vitest-exit=0`、`Test Files  3 passed (3)`、`Tests  29 passed (29)`（8 + 10 + 11）、`FAIL` `0`；`reg-exit=0`、`Test Files  4 passed (4)`、`Tests  36 passed (36)`（`NewNoteDialog.test.ts` 8 + `MemoryFilesPanel.test.ts` 7 + `MemoriesView.test.ts` 10 + `ProjectMemory.test.ts` 11）、`FAIL` `0`；`tsc-exit=0`、`tsc-log-lines=0`；末行 `GREEN-OK`（这条 `test ... && echo "GREEN-OK"` 整链的退出码是 `0`）。

**不要**把「类型检查日志为空」写成 `test "$(wc -l < /tmp/plan621-tsc.log)" = 0`：macOS 的 BSD `wc` 会**左补空格**（空文件输出 `[       0]`），等值比较恒假，正确实现也永远打不出 `GREEN-OK`（实测：同一组绿态日志下旧门退出码 `1`、无 `GREEN-OK`；换成 `test ! -s` 后 `GREEN-OK` 且整链退出码 `0`）。同理，本计划里凡是「行数等于某个整数」的判据都用 `grep -c ''` 而不是 `wc -l`。

## Test plan

新增 8 条用例（全部真实 `mount` 组件，不 mock 弹窗与页面本身；只 mock `forebrainApi.*`）：

**`frontend/src/components/memory/NewNoteDialog.test.ts`（5 → 8）** —— 沿用该文件既有的 `mountDialog` / `InlineTeleport` / zh locale 模式，参照既有 `keeps Create off until the form has a title` 与 `closes without submitting, and the next open starts from an empty form`：

1. `keeps the note as typed after Create, so a write that fails still has its draft`：缺陷回归（提交后表单不清空）；点 Create 后 `emitted('submit')` 1 次且标题/正文仍在。
2. `stops a second submit and a close while the page is still writing the note`：边界/失败路径（重入与误关）；`creating=true` 时 Create 有 `disabled`、标签 `加载中…`、点击不再 emit `submit`；然后走三条真实关闭路径——Cancel 按钮、`.forebrain-modal-close`（X）按钮、`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))`（命中 `ForebrainModal` 的 capture 监听）——`await flushPromises()` 后断言 `emitted('close')` 仍是 `undefined`。X 与 Escape 是 `close()` 里 `if (props.creating) return` 守卫的**唯一**拦截证明（Cancel 另有 `:disabled="creating"`；遮罩 pointerdown 由库事件触发、不在 jsdom 里复刻）。
3. `shows the page error inside the dialog, and nothing while there is none`：正常（`error=''` 时节点不存在）+ 失败路径（传 `error` 时原文出现在 `[data-testid="new-note-error"]`，清空后节点消失）。

**`frontend/src/views/MemoriesView.test.ts`（7 → 10）** —— 沿用该文件既有 `mountPage` + `beforeEach` 的 `memoryFilesPage`/`memoryFileRead` spy 与 `creates a note at the library's stamped path in the global scope` 的 `memoryFileRead` 404 + `memoryFileWrite` mock 写法：

4. `keeps the draft and says why inside the dialog when the note cannot be written`：缺陷回归；写盘 reject（网关 `{ error: … }` 形态）后弹窗仍在、标题与正文原样、`[data-testid="new-note-error"]` 原文为 `memory directory is not writable`、新建按钮不再 disabled（`creating` 已复位）；末尾再验「失败后关窗、重新打开」：点 Cancel → `flushPromises` → 点「新建笔记」→ `[data-testid="new-note-error"]` 不存在且标题输入为空（钉住 `openNewNote()` 里的 `noteError.value = ''`）。
5. `writes the kept draft on the retry, closes, and opens clean next time`：失败 → 重试成功路径；第二次点击写出同一条草稿（`write.mock.calls[1][2]`），弹窗关闭、notice 含 `已创建 extensions/ad_hoc/notes/`、`memoryFilesPage` 被再次调用（reload），重新打开时输入为空且错误位不存在。
6. `writes one note when Create is pressed twice before the first write lands`：并发/重入边界；`memoryFileWrite` 用未兑现的 Promise 挂起，挂起期间表单仍在、按钮显示 `加载中…` 且 disabled，再点一次 `write` 调用次数仍为 1；兑现后弹窗关闭并出现 notice。

**`frontend/src/components/project/ProjectMemory.test.ts`（9 → 11）** —— 沿用 612 合入后的 `mountTab(overrides, projectId)` + `project()`/`file()` 夹具：

7. `keeps the draft and says why inside the dialog when the note cannot be written`：项目作用域的缺陷回归（弹窗仍在、草稿原样、错误在弹窗内）；末尾同型断言「点 Cancel → 点 `project-memories-new-note` → 无 `new-note-error` 且标题为空」（钉住项目宿主 `openNewNote()` 的清错）。
8. `writes the kept draft on the retry, closes, and opens clean next time`：重试成功写出 `('project', …, 'Deploys stay frozen', 'p1')`、弹窗关闭、notice 出现、再开为空且无错误位。

既有用例回归（必须保持全绿，不得改断言）：`NewNoteDialog` 5 条、`MemoriesView` 7 条、`ProjectMemory` 9 条（含 612 的 `follows the route to another project …`、`acts the bulk delete and the reset …`、`asks the server once on mount …`、`closes the editor of the old project …`），以及 `frontend/src/components/memory/MemoryFilesPanel.test.ts` 的 7 条（相邻回归，共 36 条）。类型检查 `vue-tsc --noEmit --incremental false` exit 0 无输出。

## Done criteria

- [ ] `git status --porcelain -- frontend/src/components/memory/NewNoteDialog.vue frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.vue frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.vue frontend/src/components/project/ProjectMemory.test.ts` 恰好列出这 6 个路径（`git diff --name-only -- <同 6 路径> | grep -c ''` 为 `6`；不要用 `wc -l`，macOS 的 BSD `wc` 会左补空格输出 `       6`），仓库其它路径没有本计划引起的改动（`git status --porcelain -- frontend editors pkg` 里除这 6 个与派发方/他人既有改动外无新增）。
- [ ] 三文件测试门：`cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory/NewNoteDialog.test.ts src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-test.log 2>&1; echo "exit=$?"` → `exit=0`，`grep -qF "Test Files  3 passed (3)"` 且 `grep -qF "Tests  29 passed (29)"`，`grep -c 'FAIL' /tmp/plan621-test.log` 为 `0`，`grep -c 'no tests to run' /tmp/plan621-test.log` 为 `0`。
- [ ] 相邻回归门：`cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/memory src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-reg.log 2>&1; echo "exit=$?"` → `exit=0`，`grep -qF "Test Files  4 passed (4)"` 且 `grep -qF "Tests  36 passed (36)"`，`FAIL` 计数 `0`。
- [ ] 类型检查门：`cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan621-tsc.log 2>&1; echo "exit=$?"; test ! -s /tmp/plan621-tsc.log && echo "tsc-log-empty"` → `exit=0` 且打印 `tsc-log-empty`（不要用 `wc -l < …` 判空：macOS BSD `wc` 左补空格，`[       0]` 与 `0` 不等）。
- [ ] 新增用例数：`grep -c "^  it(" frontend/src/components/memory/NewNoteDialog.test.ts frontend/src/views/MemoriesView.test.ts frontend/src/components/project/ProjectMemory.test.ts` 输出 `8` / `10` / `11`。
- [ ] 弹窗内错误位落地：`grep -c 'new-note-error' frontend/src/components/memory/NewNoteDialog.vue` 为 `1`；`grep -c 'data-testid="new-note-error"' frontend/src/components/memory/NewNoteDialog.vue` 为 `1`；`grep -c 'role="alert"' frontend/src/components/memory/NewNoteDialog.vue` 为 `1`。
- [ ] 提交后不再清空：`grep -c "title.value = ''" frontend/src/components/memory/NewNoteDialog.vue` 为 `2`（只剩 `watch(open)` 与 `close()` 各一处）；`grep -c "content.value = ''" frontend/src/components/memory/NewNoteDialog.vue` 为 `2`。
- [ ] 创建中状态接上：`grep -c 'creating' frontend/src/components/memory/NewNoteDialog.vue` 为 `7`；`grep -c ':disabled="creating' frontend/src/components/memory/NewNoteDialog.vue` 为 `2`；`grep -c "if (props.creating) return" frontend/src/components/memory/NewNoteDialog.vue` 为 `2`。
- [ ] 宿主错误分流：`grep -c "noteError" frontend/src/views/MemoriesView.vue` 为 `6`；`grep -c "noteError" frontend/src/components/project/ProjectMemory.vue` 为 `7`；`grep -c "openNewNote" frontend/src/views/MemoriesView.vue` 为 `2`；`grep -c "openNewNote" frontend/src/components/project/ProjectMemory.vue` 为 `2`；`grep -c "if (creating.value) return" frontend/src/views/MemoriesView.vue` 为 `1`；`grep -c "if (creating.value) return" frontend/src/components/project/ProjectMemory.vue` 为 `1`。
- [ ] 创建失败不再写 `pageError`：`grep -c "pageError.value = getErrorMessage(e)" frontend/src/views/MemoriesView.vue` 与 `grep -c "pageError.value = getErrorMessage(e)" frontend/src/components/project/ProjectMemory.vue` 均为 `2`（只剩 `deleteSelected` 与 `resetAll`，由基线 `3` 减为 `2`）。
- [ ] 未越 scope：`git diff --name-only -- frontend/src/locales frontend/src/lib/api.ts frontend/src/lib/memoryNotePath.ts frontend/src/components/memory/MemoryFilesPanel.vue frontend/src/components/common/ForebrainModal.vue editors/vscode` 无输出；`grep -c "common.loading" frontend/src/components/memory/NewNoteDialog.vue` 为 `1`（复用既有 key，locale 文件未改）。
- [ ] 提交完成：`git log -1 --format=%B` 含 `Executed-by: ` footer 且 `scripts/check-commit-message.sh` 通过（未要求留工作区时）。

## STOP conditions

1. Step 0 的锚点或 `## Current state` 摘录对不上（内容漂移，不是行号移动）：`defineProps<{ open: boolean }>()` 计数不是 `1`、`title.value = ''` 不是 `3`、`new-note-error` 不是 `0`、`<NewNoteDialog …>` 行计数不是各 `1`、`noteError` 不是各 `0`、`it(` 计数不是 `5` / `7` / `9`。
2. 前置计划 `612` 的契约符号缺失：`ProjectMemory.vue` 里没有 `watch(() => props.projectId, …)` 路由同步或没有 `<MemoryFilesPanel :key="projectId">`（说明 612 未合入或已被回退）。
3. 要完成契约必须改 Out of scope 文件：例如必须新增 i18n key（`frontend/src/locales/index.ts`）、必须改 `lib/api.ts` 的 `memoryFileWrite`/`getErrorMessage`、必须改 `MemoryFilesPanel.vue` 或 `ForebrainModal.vue`——停下并上报主控申请扩 scope，不要自行新增。
4. 某个 EDIT 块的 `Find` 文本在目标文件里不是恰好 1 处（0 处或多处），或回放后 `grep -c` 的 Done criteria 计数与本计划给的数字系统性不一致（成块的顺序可能错），停下附 `git diff` 上报。
5. 同一 Verify 修一次后第二次仍失败；或 Step 1 的红态不是 8 条断言失败（出现编译错、导入错、`no tests to run`、失败条数不符），或红态里既有 21 条用例出现失败（说明夹具/环境问题而非本缺陷）。
6. 绿态失败点落在本计划 6 个文件之外（例如 `MemoryFilesPanel.test.ts` 或其它 peer 文件）：原样上报，不修、不回退、不绕过。
7. 类型检查在真 worktree（`node_modules` 齐备）里不是 exit 0 无输出，且错误落在本次改动的 6 个文件上；若错误落在 `../ai-elements-vue/**` 的 `Cannot find module`，那是缺 `ai-elements-vue/packages/*/node_modules` 软链的环境问题，按 `## Commands you will need` 补齐后重跑，补齐仍错再停。
8. 发现本计划的契约在实现时自相矛盾（例如 `creating` 为 true 时仍要求关闭弹窗、要求弹窗内发起 API 调用、要求改 `pageError` 与 `noteError` 合并），停下上报，不要自行选择一种改法。

## Maintenance notes

- **非功能权衡**：
  - 延迟：无新增网络/磁盘请求，`createNote` 仍是「一次 404 探测循环 + 一次写」两次请求；只是失败时多写一个本地 ref。
  - 资源：无定时器、无订阅、无长活监听；`noteError` 是一个普通 `ref('')`，随组件卸载释放；`openNewNote`/`createNote` 里清空错误不会有额外重渲染成本。
  - 并发/重入：`creating` 同时门住「新建按钮」「Create 按钮」「Cancel 关闭」与 `createNote` 入口，`finally` 一定复位 `creating`，所以不会有永久禁用态；写盘进行中用户不能关弹窗（与 VS Code 侧一致），若将来网关超时取消能力开放，再考虑给「取消」独立语义。
  - 失败语义：创建失败只写 `noteError`，`pageError` 保留给列表/批量删除/重置；因此列表自身的加载错误（`useServerList` 的 `error`）与创建失败不会互相覆盖。切项目（612 路由同步）时 `noteError` 一并清掉，不会把 A 项目的失败文案带到 B 项目。
  - 跨平台：纯前端 DOM/状态逻辑，无平台分支；无 `·` 中点、无新增可见文案（复用的 `加载中…` 已有 zh/en 两版）。
- **reviewer 必查点**：
  1. 两个 `if (props.creating) return` 守卫的拦截层**不同**，别按同一条读：`create()` 的守卫在 `:disabled="creating || !title.trim()"` **之下**（VTU/jsdom 的 `trigger('click')` 不会让 disabled 按钮的处理器跑起来，实跑反证：只删 `create()` 的守卫、保留 `disabled` 时 8 条弹窗用例仍全绿；同时删掉 `disabled` 的 `creating` 子句才会让两条「二次提交」用例变红）——它是与 VS Code `MemoriesSettingsPage.vue` 同型的防御层；而 **`close()` 的守卫是 Esc / X / 遮罩三条真实关闭路径的唯一拦截者**（`:disabled="creating"` 只盖住 Cancel 按钮），由块 2 新增的 `.forebrain-modal-close` 点击 + `document` Escape 断言钉住（删掉 `close()` 守卫 → `NewNoteDialog > stops a second submit and a close while the page is still writing the note` 红，`expected [ [], [] ] to be undefined`）。宿主 `createNote` 的 `if (creating.value) return` 与 `create()` 同属防御层。
  2. 是否只清 `noteError` 而不动 `pageError`（契约第 6 条）；以及「打开弹窗即清错误」是否只在 `openNewNote` 一处（不放在 `watch(newNoteOpen)`，保持最小改动）——这条已被两个宿主 `keeps the draft and says why inside the dialog when the note cannot be written` 末尾的「Cancel → 重新打开 → 无 `new-note-error` 且标题为空」断言钉住（删掉 `openNewNote` 里清错那一行 → 两条用例红，`expected true to be false`）。
  3. 既有 5 + 7 + 9 条用例是否一字未改；`ProjectMemory.test.ts` 的 612 用例是否仍绿。
  4. `NewNoteDialog` 仍未调 API、仍不改 `lib/api.ts`、locale 文件零改动。
- **刻意延后**：
  - 记忆文件编辑器（`MemoryFilesPanel.vue` 的保存/删除/清空失败）的同型「弹窗内错误」问题属兄弟计划 613 的范围，本计划不碰。
  - VS Code 侧 New note 弹窗已正确（成功才清表单 + 弹窗内错误位），不重复修改。
  - `createNote` 失败后自动重试、或把失败草稿持久化到本地存储，不在本计划范围（用户重试一次即可）。
- **回滚方式**：单 commit，`git revert <sha>` 即回滚；本计划不涉及数据/迁移/契约变更，回滚无副作用（`NewNoteDialog` 新 prop 都有默认值，回滚也不会破坏 612 的 `ProjectMemory.vue`）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与起草树**：基线 `/private/tmp/memory-plans-gen/base/for-621`（= w1-src + 612 最终 5 块）；起草用隔离树 `/private/tmp/plan621-tree`，由 `python3 /tmp/memory-plans-gen/mktree.py /tmp/plan621-tree --from-tree /private/tmp/memory-plans-gen/base/for-621 --fe` 建立（真实路径 `/private/tmp/plan621-tree`）。主检出只读，未在 `frontend/` 里跑过任何测试或 `vue-tsc`。起草树上的基线跑测：`cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/memory/NewNoteDialog.test.ts src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts` → `Test Files 3 passed (3)`、`Tests 21 passed (21)`（5 + 7 + 9）。
- **回放与 `--list-blocks`**：计划写完后在全新副本 `/private/tmp/plan621-replay`（同样由 `mktree.py --from-tree /private/tmp/memory-plans-gen/base/for-621 --fe` 建立）上跑 `python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree /private/tmp/plan621-replay --list-blocks` → 18 块、`K_red=4`、`K_total=18`，块序 = 4 个测试块（1–2 `NewNoteDialog.test.ts`、3 `MemoriesView.test.ts`、4 `ProjectMemory.test.ts`）+ 14 个生产块（5–9 `NewNoteDialog.vue`、10–13 `MemoriesView.vue`、14–18 `ProjectMemory.vue`）；在另一份同源全新副本 `/private/tmp/plan621-replay2` 上 `python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree /private/tmp/plan621-replay2` 全量回放一次通过（`edits=18 new_files=0`，每块 `Find` 恰好 1 处）。
- **红态（`--upto-block 4`）**：在回放副本上跑
  `cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/memory/NewNoteDialog.test.ts src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts > /tmp/plan621-red.log 2>&1; echo "exit=$?"`
  → `exit=1`、`Test Files 3 failed (3)`、`Tests 8 failed | 21 passed (29)`，`FAIL` 行正是 `## Root cause and evidence` 列出的 8 条；失败断言原文：
  - `NewNoteDialog > keeps the note as typed after Create, so a write that fails still has its draft`：`AssertionError: expected '' to be 'Deploy freeze' // Object.is equality`；
  - `NewNoteDialog > stops a second submit and a close while the page is still writing the note`：`AssertionError: expected undefined to be defined`（`NewNoteDialog.test.ts:113:83`，即 Create 按钮无 `disabled`）；
  - `NewNoteDialog > shows the page error inside the dialog, and nothing while there is none`：`Error: Unable to get [data-testid="new-note-error"] within: …`；
  - `MemoriesView > keeps the draft and says why inside the dialog when the note cannot be written`：`AssertionError: expected '' to be 'Deploy freeze' // Object.is equality`；
  - `MemoriesView > writes the kept draft on the retry, closes, and opens clean next time`：`AssertionError: expected false to be true // Object.is equality`（`MemoriesView.test.ts:239`，`new-note-error` 不存在）；
  - `MemoriesView > writes one note when Create is pressed twice before the first write lands`：`AssertionError: expected '' to be 'Deploy freeze' // Object.is equality`（`MemoriesView.test.ts:273`）；
  - `ProjectMemory > keeps the draft and says why inside the dialog when the note cannot be written`：`AssertionError: expected '' to be 'Deploy freeze' // Object.is equality`；
  - `ProjectMemory > writes the kept draft on the retry, closes, and opens clean next time`：`AssertionError: expected false to be true // Object.is equality`（`ProjectMemory.test.ts:181`）。
  不是编译错误、不是 `no tests to run`（同一日志里 21 条旧用例 PASS）。上面两处行号是按**第 1 轮修订后**的测试块重新实测的值。
- **绿态（全量 18 块）**：在 `/private/tmp/plan621-replay2`（`replay.py` 全量回放 18 块后的副本）上跑 Step 4 的 Verify 命令（scratch 沙箱里加 `--config vitest.scratch.mts`，其余逐字照抄）→ `Test Files 3 passed (3)`、`Tests 29 passed (29)`（`NewNoteDialog` 8 = 基线 5 + 新 3；`MemoriesView` 10 = 基线 7 + 新 3；`ProjectMemory` 11 = 基线 9 + 新 2）、`FAIL` 计数 `0`；相邻回归 `src/components/memory src/views/MemoriesView.test.ts src/components/project/ProjectMemory.test.ts` → `Test Files 4 passed (4)`、`Tests 36 passed (36)`（`NewNoteDialog` 8 + `MemoryFilesPanel` 7 + `MemoriesView` 10 + `ProjectMemory` 11）、`FAIL` 计数 `0`。`## Done criteria` 里的 grep 计数（`new-note-error` 1、`role="alert"` 1、`title.value = ''` 2、`content.value = ''` 2、`creating` 7、`:disabled="creating` 2、`if (props.creating) return` 2、`common.loading` 1、`noteError` 6/7、`openNewNote` 2/2、`if (creating.value) return` 1/1、`pageError.value = getErrorMessage(e)` 2/2、`it(` 8/10/11）在这份回放副本上逐条实跑到与计划一致的值。
- **类型检查**：scratch 树里直接跑 `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` 会因为 scratch 的 `ai-elements-vue` 是从 git 索引拷出来的**真实目录**（缺 packages 下的 `node_modules`，`mktree.py` 的软链步骤因目录已存在而跳过）而报 381 条与本次改动无关的环境错（271 条 `TS2307` 找不到 `reka-ui` / `@vueuse/core` / `shiki` / `class-variance-authority` / `ai` / `vue-stick-to-bottom` / `motion-v`，其余为这些缺失类型带出的隐式 `any` 与属性缺失）——**没有任何一条落在本次 6 个文件上**（`grep -E "NewNoteDialog|MemoriesView|ProjectMemory"` 无命中）。改用只在 scratch 树里存在的临时 tsconfig（`tsconfig.scratch.json`：`extends ./tsconfig.json`，只把 `@repo/elements`、`@repo/shadcn-vue` 的 `paths` 指回主检出已装依赖的 `ai-elements-vue` 路径，其余不变）跑 `cd frontend && pnpm exec vue-tsc --noEmit --incremental false -p tsconfig.scratch.json` → **exit 0、0 条 error**（起草树 `/private/tmp/plan621-tree` 与 18 块回放副本 `/private/tmp/plan621-replay2` 两棵都实跑过）。因此执行器在真 worktree（`node_modules` 齐备，见 `## Commands you will need` 的准备步骤）里跑 `pnpm exec vue-tsc --noEmit --incremental false` 应当 exit 0 无输出；这份临时 tsconfig 只留在作者草稿树，未进仓库、未进计划块。
- **反证（mutation，在起草树的绿态副本上做，每次改完复跑后恢复）**：
  1. 把 `NewNoteDialog.vue` 的 `create()` 改回「emit 后同步 `title.value = ''` / `content.value = ''`」→ `Test Files 3 failed (3)`、`Tests 6 failed | 23 passed (29)`，失败恰是 `NewNoteDialog > keeps the note as typed after Create…`、`MemoriesView > keeps the draft and says why…`、`MemoriesView > writes the kept draft on the retry…`、`MemoriesView > writes one note when Create is pressed twice…`、`ProjectMemory > keeps the draft…`、`ProjectMemory > writes the kept draft on the retry…`（草稿保留这条链真的被测试钉住）。
  2. 删掉模板里的 `new-note-error` `<p>` 一行 → `Tests 5 failed | 24 passed (29)`，失败恰是 `NewNoteDialog > shows the page error inside the dialog…` 与四个宿主「弹窗内可见错误」断言（`expected false to be true` / `Unable to get [data-testid="new-note-error"]`）。
  3. 同时删掉 `create()` 的 `if (props.creating) return` 与 Create 的 `:disabled="creating || !title.trim()"` 改回 `:disabled="!title.trim()"` → `Tests 2 failed | 27 passed (29)`，失败恰是 `NewNoteDialog > stops a second submit and a close while the page is still writing the note` 与 `MemoriesView > writes one note when Create is pressed twice before the first write lands`。**附加观察（如实记录）**：只删 `create()` 里那句守卫、保留 `:disabled` 时，8 条弹窗用例仍全绿（VTU/jsdom 的 `trigger('click')` 不会让 disabled 按钮上的点击处理函数跑起来），所以该守卫是 `disabled` 之下的防御层，见 `## Maintenance notes` 第 1 条。
  4. 把 `MemoriesView.vue` 的 `catch` 改回 `pageError.value = getErrorMessage(e)`（即失败仍写遮罩后的页面行）→ `MemoriesView.test.ts` `Tests 2 failed | 8 passed (10)`，失败恰是 `keeps the draft and says why inside the dialog when the note cannot be written` 与 `writes the kept draft on the retry, closes, and opens clean next time`。
- **测试片段三问自检**：
  1. helper 签名实读：`mountDialog(open = true, extra = {})` 只扩了第二个可选参数，既有 5 条调用形态不变；`mountPage()` / `mountTab(overrides, projectId)` 无参/默认参可覆盖；`getErrorMessage` 实读确认 `{ response: { data: { error: '…' } } }` 会原样取出 `data.error`，所以断言用同一字符串；`forebrainApi.memoryFileWrite(scope, path, content, projectId?)` 的参数位实读，`write.mock.calls[1][2]`（content）与 `[1][3]`（projectId `'p1'`）对得上；`nextFreeNotePath` 实读确认 `exists` 返回 false 的第一个候选即结果，故 `memoryFileRead` reject 404 时路径为 `extensions/ad_hoc/notes/<戳>-<slug>.md`，notice 文本为 `已创建 extensions/ad_hoc/notes/…`（断言只用前缀，不钉死时间戳）。
  2. 触发前置：失败/重试用例都是「点新建按钮 → 填字段 → 点 Create」，走真实用户路径；挂起用例用未兑现的 `Promise` 复刻慢写盘（`nextFreeNotePath` 的 404 探测在 `flushPromises` 内完成，随后停在 `memoryFileWrite`）；`creating` 断言依赖 `finally` 复位，测试用 `await flushPromises()` 让整个异步链跑完。
  3. mount/stub 默认值不顶掉被测对象：三个文件都只 mock `forebrainApi.*`，`NewNoteDialog` 是真组件（宿主测试里不 stub），`InlineTeleport` 只换 Teleport 渲染位置（沿用既有 `stubs: { teleport: InlineTeleport }`），`setLocale('zh')` 沿用既有 `beforeAll`；不断言样式类、不断言内部实现。
- **未跑/无法在此环境跑**：真实浏览器端到端（“弹窗在遮罩之上、错误肉眼可见”由 `memories-new-note-dialog` 内节点存在 + `role="alert"` 覆盖，没有起 Vite 服务截图）；全仓 `pnpm test` 全量（只跑本计划 3 个文件 + `src/components/memory` 相邻回归）；真实 worktree 完整 `node_modules` 下的 `vue-tsc` 绿态（作者只有 scratch 树，已用临时 tsconfig 证明 6 个文件 0 error，执行器需在真 worktree 复核）；`scripts/check-commit-message.sh`（未提交，留给执行器提交时跑）；Windows 真机（纯前端状态逻辑，无平台分支）。

### 修订记录（第 1 轮评审后）

**结论**：第 1 轮冷读评审 REVISE（2 MAJOR + 3 MINOR）五条已全部处理；`--list-blocks` 仍 **18 块**（`K_red=4` / `K_total=18`），目标 ⊆ 6 个 In scope 文件，`it(` 计数不变（8 / 10 / 11）——块 2/3/4 只在**既有用例里追加断言**、不新增测试函数；块 5–18 的生产代码 EDIT 文本逐字未改。

- **CR621-01（MAJOR，`close()` 的 `creating` 守卫没有测试钉住 + Maintenance 事实错误）**：
  - 事实核实（评审所指出成立）：`ForebrainModal.vue` 的 X 按钮（`:17-23` `@click="requestClose"`）、capture 阶段 `document` Escape 监听（`:65-70`，由 `:111` `document.addEventListener('keydown', onKeydown, true)` 安装）、遮罩 pointerdown（`:94-101` `onInteractOutside`）三条都会 `emit('close')` 落到 `NewNoteDialog.close()`；`:disabled="creating"` 只盖 Cancel 按钮，挡不住它们。
  - 修法：块 2 的 `stops a second submit and a close while the page is still writing the note` 末尾追加三条真实关闭动作（Cancel 点击、`.forebrain-modal-close` 点击、`document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))`）后统一 `await flushPromises()`，再断言 `emitted('close')` 仍是 `undefined`；遮罩 pointerdown 由库的 `@interact-outside` 自定义事件驱动，不在 jsdom 里复刻（已在 `## Test plan` 写明）。
  - `## Maintenance notes` 第 1 条改写：「`create()` 守卫在 `disabled` 之下（与 VS Code 同型防御层）；`close()` 的守卫是 Esc / X / 遮罩三条路径的唯一拦截者，由上述断言钉住」；`## Owner decisions` 第 4 条与 `## Current state` 的 `NewNoteDialog.vue` 段同步补上三条关闭路径的 `ForebrainModal.vue` 锚点。
  - 实测：正确实现下 `NewNoteDialog.test.ts` `Tests 8 passed (8)`；删掉 `close()` 里 `if (props.creating) return`（保留 `title.value = ''`）→ `Test Files 1 failed (1)`、`Tests 1 failed | 7 passed (8)`，失败恰是 `NewNoteDialog > stops a second submit and a close while the page is still writing the note`，原文 `AssertionError: expected [ [], [] ] to be undefined`（X 与 Escape 各发一次 close）。
- **CR621-02（MAJOR，Step 4 Verify 的 `wc -l` 门在 macOS BSD `wc` 恒假）**：
  - 事实核实：`wc -l < 空文件` → `[       0]`（左补空格），`test "$(wc -l < f)" = 0` 恒假；用同一组绿态日志实跑旧门 → `old-chain-status=1`、没有 `GREEN-OK`。
  - 修法：Step 4 Verify 的判据换成 `test ! -s /tmp/plan621-tsc.log`，打印行改为 `echo "tsc-log-lines=$(grep -c '' /tmp/plan621-tsc.log || true)"`；`## Commands you will need` 的类型检查行、`## Done criteria` 的「改动范围」（`| wc -l` → `| grep -c ''`）与「类型检查门」（→ `test ! -s … && echo "tsc-log-empty"`）三处同步；`## Steps` 说明与 `## Commands you will need` 说明各加一条 BSD `wc` 左补空格的警示。全计划已无 `wc -l`/`wc -c` 参与等值判据。
  - 实测（回放树 `/private/tmp/plan621-v2g`，沙箱里只给 vitest 加 `--config vitest.scratch.mts`、vue-tsc 加 `-p tsconfig.scratch.json`，其余逐字照抄 Step 4 块）：`vitest-exit=0`、`Test Files  3 passed (3)`、`Tests  29 passed (29)`、`0`（FAIL）、`reg-exit=0`、`Test Files  4 passed (4)`、`Tests  36 passed (36)`、`0`（FAIL）、`tsc-exit=0`、`tsc-log-lines=0`、末行 `GREEN-OK`，整链退出码 `0`。
- **CR621-03（MINOR，`openNewNote()` 清 `noteError` 无测试钉住）**：
  - 修法：块 3 / 块 4 的两个宿主 `keeps the draft and says why inside the dialog when the note cannot be written` 末尾各补「点 Cancel → `flushPromises` → 点新建按钮（`memories-new-note` / `project-memories-new-note`）→ `new-note-error` 不存在且标题输入为空」；`it(` 仍 8 / 10 / 11，`noteError` 仍 6 / 7。
  - 实测：正确实现下 `MemoriesView.test.ts` `Tests 10 passed (10)`、`ProjectMemory.test.ts` `Tests 11 passed (11)`；删两宿主 `openNewNote()` 里的 `noteError.value = ''` → `Test Files 2 failed (2)`、`Tests 2 failed | 19 passed (21)`，失败恰是两条 `keeps the draft and says why inside the dialog when the note cannot be written`，原文 `AssertionError: expected true to be false // Object.is equality`。
- **CR621-04（MINOR，假证据）**：`## Root cause and evidence` 的「同缺陷其余路径核对」改成实跑输出：`grep -rln "NewNoteDialog" frontend/src` 只命中 `NewNoteDialog.test.ts`、`ProjectMemory.vue`、`MemoriesView.vue` 三个文件；`grep -rn "NewNote" frontend/src/router/` 无输出（路由里没有该弹窗引用），并注明此前写成「`router/index.ts` 的懒加载路由」是错的。
- **CR621-05（MINOR，「612 已 APPROVE 合入」与主检出状态不符 + STOP 判定重叠）**：Drift check 改为「已 APPROVE；必须在 612 的改动已经落到你执行的那棵树上的前提下执行」，并写清判定分工——缺 612（`grep -c 'key="projectId"' frontend/src/components/project/ProjectMemory.vue` 为 `0`，或 `ProjectMemory.test.ts` 的 `it(` 不是 `9`）→ `STOP 2`；只有「612 在位但本计划要改的块对不上」才是 `STOP 1`。同时记下修订时的实测：主检出 `dev` tip `0d16b05d` 的 `key="projectId"` 计数 `0`、`ProjectMemory.test.ts` 的 `it(` 只有 `5`（612 未在该主检出里），从该 tip 直切执行会命中 `STOP 2`；`## Status` 的 `Planned at` 也加了指向 `Drift check` / `STOP 2` 的提示。
- **修订后复跑（两棵全新 `mktree.py … --from-tree /private/tmp/memory-plans-gen/base/for-621 --fe` 树）**：
  - `--list-blocks` → **18 块**（`K_red=4`、`K_total=18`），`edit` 18 / `new` 0，目标文件全在 6 个 In scope 路径内。
  - 红态树 `/private/tmp/plan621-v2r`（`--upto-block 4`）→ `exit=1`、`Test Files 3 failed (3)`、`Tests 8 failed | 21 passed (29)`，8 条失败名与 `## Root cause and evidence` 完全一致、断言原文相同；无新增编译错；本次新增的三条断言在红态**都还没轮到执行**（每条用例先在自己前面的断言上失败），它们的判红靠上面的 mutation 反证单独证明。
  - 绿态树 `/private/tmp/plan621-v2g`（全量 18 块）→ `Test Files 3 passed (3)`、`Tests 29 passed (29)`、`FAIL` 计数 `0`；Step 4 整链 → `GREEN-OK`、退出码 `0`；Done criteria 的 grep 计数逐条复跑到计划值（`new-note-error` 1、`role="alert"` 1、`title.value = ''` 2、`content.value = ''` 2、`creating` 7、`:disabled="creating` 2、`if (props.creating) return` 2、`common.loading` 1、`noteError` 6/7、`openNewNote` 2/2、`if (creating.value) return` 1/1、`pageError.value = getErrorMessage(e)` 2/2、`it(` 8/10/11）。
  - 头部：`Review rounds: 1`、`Last review conclusion: REVISE (revised, awaiting reviewer closure)`。块 5–18 的生产代码 EDIT 文本未改动。

（第 1 轮修订后的闭环结论由 reviewer/advisor 追加）

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`（CR621-01 MAJOR：`close()` 的 `creating` 守卫（挡 Esc/X/遮罩三条真实关闭路径）无测试钉住、删守卫 29 条全绿，且 Maintenance note 把 `:disabled` 说成拦截者是事实错误；CR621-02 MAJOR：Step 4 `test "$(wc -l < log)" = 0` 在 macOS BSD wc 左补空格恒假 → GREEN-OK 永不出；CR621-03 MINOR：`openNewNote()` 清 `noteError` 无测试；CR621-04 MINOR：line 68「router 懒加载」假证据；CR621-05 MINOR：「612 已合入」措辞与主检出（`0d16b05d`）不符且 STOP 判定重叠）。评审实测红 `8 failed | 21 passed (29)`、绿 `29 passed`、回归 `36 passed`及其它边界。
- **修订**：块 2 补 Cancel + `.forebrain-modal-close` + Escape keydown 三条真实关闭动作并断言 `emitted('close')` 为 undefined（Maintenance 与 Owner decisions 4 同步）；Step 4/Commands/Done 改 `test ! -s`/`grep -c ''` 去 `wc -l` 等值判据并加 BSD 警示；块 3/4 两宿主补 Cancel→重新打开清错断言；line 68 改实测输出；drift 改「612 已 APPROVE，须在 612 已落到执行树的树上执行；缺 612 → STOP 2，内容漂移才 STOP 1」。
- **闭环复核（同一评审员）**：`VERDICT: APPROVE`，**CR621-01..05 全部 CLOSED**。实跑证据：干净树红 `--upto-block 4` `8 failed | 21 passed (29)`（失败用例名与断言原文逐条一致，非编译错/no tests）、绿 18 块 `29 passed (29)`、回归 `4 files / 36 passed`；两条 mutation：删 `close()` 守卫 → `1 failed | 28 passed (29)`（`expected [ [], [] ] to be undefined`）；删两宿主 `openNewNote()` 的 `noteError.value=''` → `2 failed | 19 passed (21)`（`expected true to be false`）；Step 4 `GREEN-OK` 链三态实跑（绿、tsc=1、tsc=0 但日志 1 行）语义正确；Done grep 全对（`it(` 8/10/11、`new-note-error`=1、`creating`=7、`noteError` 6/7 等）；块 18/K_red=4/目标 ⊆ 6 In scope；STOP 1–8 闭合；无 `/Users/` 硬编码执行命令。
- **闭环新增 MINOR（CR621-06，文档级，已修）**：红态 prose 行号引用串位，实测为 `MemoriesView.test.ts:212`（keeps the draft 标题值断言）、`:239`（retry 的 `new-note-error` 存在）、`:273`（twice 标题值断言）；已把计划三处行号校正为 212/239/273。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：真 worktree 完整 `node_modules` 的 `vue-tsc` 绿态（scratch 环境错 0 条落 6 文件；临时 tsconfig exit 0/0 error）、真实浏览器端到端、全仓 `pnpm test`、Windows 真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。三文件 `vitest` 29 passed（NewNoteDialog 8 + MemoriesView 10 + ProjectMemory 11）、相邻回归 18 passed、`vue-tsc` 无输出；grep 门全中（`it(` 8/10/11、`new-note-error` 1、`title.value = ''` / `content.value = ''` 各 2、`creating` 7、`:disabled="creating` 2、`if (props.creating) return` 2、`noteError` 6/7、`openNewNote` 2/2）；out-of-scope 六文件零改动。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-621-new-note-draft`，提交 `11649f63`（`fix(memory): keep the new note draft and show the write error inside the dialog`）。
- **收口**：ff-only 落 dev `11649f63`（未 push）；worktree/分支已删。
- **计划陈旧数字**：`GREEN-OK` 链里嵌的「相邻回归 36」是旧数（613 给 `MemoryFilesPanel` 加了 7 条，现 43）——零失败即非 STOP 6，实际数已记录。
