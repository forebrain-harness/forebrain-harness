# Plan 615: Recall 浮层按稳定键选中、切会话收起重置与滚动复位

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环评审 APPROVE；CR615-05/06/07 文档级清理已补)

> **Executor instructions**: 按步骤顺序执行，每步跑 Verify 命令并确认预期结果后再进下一步。触发
> "STOP conditions" 时立刻停下报告（附完整输出），不要即兴发挥、不要顺手改相邻文件。
> **不要改 `plans/README.md` 与本计划文件**（由 reviewer 维护状态）。提交、DCO 与 footer 见 `## Git workflow`。
>
> **Drift check (run first)**:
> - **本计划基线 = 纯提交 `7d193fea` 的干净 worktree**。派发方从 `7d193fea` 切出的 worktree 不含主检出工作区里上一轮「Recall 未引用 Excerpt 单行改多行」的未提交修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts` 及各自测试）。下面 `Current state` 的每个数字与摘录都是纯基线实读。若你的树里 `frontend/src/components/chat/MemoryRecallPopover.test.ts` 出现 `import { excerptOf }`、481 行或 14 个 `it(`，说明树带入了主检出未提交的 Excerpt 修复，**不是本计划基线 → STOP 1**（不要据此改任何 Find 块或期望数字，也不要回退别人的文件）。
> - `git status --porcelain -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts`：执行开始时**必须无输出**（本计划四个文件在纯基线里干净）；有输出先报告，不要覆盖别人的编辑。
> - 对照下方 `Current state` 的逐段摘录：`MemoryRecallPopover.vue` 里 `<div class="memrec-body">`、`<div v-if="sourceWindow" class="memrec-src-lines">`、`@click="activeCitation = index"`、`import { computed, ref, watch } from 'vue'`、`const activeId = ref<string | null>(null)` 起的 `active`/`activeCitations`/`watch(active, …)` 块、`function openEntry(entry: RecalledEntry): void {` 到 `stepCitation` 块；`MemoryRecallChip.vue` 里 `watch(() => props.sessionId, () => {` 起三行；测试文件末尾的 `for (const key of keys) {` 块（popover）与 `expect(code.emitted('project-memory')).toBeUndefined()` 三行（chip）。行号只作参考；**内容摘录对不上 → STOP 1**。
> - 本计划 Depends on none。同域后续计划 **631** 的 `depends_nums` 是 `[615, 629]`（631 依赖本计划，**不可能先于本计划合入**），它会改 `MemoryRecallPopover.vue` 的 Source 头部区间标签（`chat.memoryRecallSource` 与 `memrec-src-range` 两个 span，基线 `:62-68`）。本计划**不改** `:62-68`（`rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 表达式与两个 span 的文案/class 原样保留）；若发现那里已被改动（`rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 不在 `:65`，或 `class="memrec-src-range"` 计数不为 `1`），属**执行顺序异常 → STOP 4**，不许当「后续计划已合入」放行、也不许顺手改回或适配。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改共享 Recall 浮层与其 chip 的选中键、会话切换与滚动行为；不改后端 `rN` 契约、不改文案、不改样式；回滚 = 回退提交）
- **Depends on**: none
- **Category**: bug（发现编号 **F41**、**F44**）
- **Planned at**: commit `7d193fea`（dev，2026-12-28）

## Owner decisions（本批已定死的契约，执行器照做，不要另选方案）

1. **稳定选中键在前端做，不改后端 `rN`**：`pkg/memory/recall.go` 的 `sortedRecalled` 只保证单次响应内按位置编号 `r1..rN` 且顺序确定（plan 584），**不许**改 Go 后端。在 `MemoryRecallPopover.vue` 内新增纯函数 `entryKey(entry: RecalledEntry): string`，返回 `` `${entry.scope}|${entry.path}` ``；选中状态由 `activeId`（存 `entry.id`）改为 `activeKey`（存 `entryKey(entry)`），`active` computed 改为在 `props.recall.recalled` 里 `find((entry) => entryKey(entry) === activeKey.value) ?? null`。
2. **引用序号只在换条目时复位**：`watch(active, () => { activeCitation.value = 0 })` 改为 `watch(activeKey, () => { activeCitation.value = 0 })`（同一文件列表刷新不再把已选的第 2 条引用打回第 1 条）；另加 `watch(activeCitations, (citations) => { if (activeCitation.value >= citations.length) activeCitation.value = 0 })` 兜住刷新后引用变少的越界；再加 `watch(active, (entry) => { if (!entry && activeKey.value !== null) activeKey.value = null })`，条目从集合消失时清掉旧键（之后同一路径再出现不会自动重开详情）。
3. **切会话立即收起重置**（`MemoryRecallChip.vue`）：`watch(() => props.sessionId, (sid, oldSid) => { if (sid !== oldSid) { close(false); recall.value = null } void load() }, { immediate: true })`。`immediate` 首次触发时 `oldSid` 为 `undefined`、`close(false)` 幂等、`recall` 本为 `null`，首次仍只 `load()` 一次。
4. **滚动复位，`jsdom` 可断言**：`.memrec-body` 加 `ref="bodyRef"`，`.memrec-src-lines` 加 `ref="srcLinesRef"`；普通变量 `let savedListScrollTop = 0`。`openEntry` 先存 `savedListScrollTop = bodyRef.value?.scrollTop ?? 0`，设 `activeKey` 后 `void nextTick(() => { if (bodyRef.value) bodyRef.value.scrollTop = 0 })`；`leaveEntry` 清 `activeKey` 后 `void nextTick(() => { if (bodyRef.value) bodyRef.value.scrollTop = savedListScrollTop })`；引用切换统一走新函数 `selectCitation(index)`（`activeCitation.value = index` 后 `void nextTick(() => { if (srcLinesRef.value) srcLinesRef.value.scrollTop = 0 })`），模板引用按钮 `@click="selectCitation(index)"`，`stepCitation` 内部改成 `selectCitation(((...) % total + total) % total)`。**定死用直接赋值 `scrollTop = 0`**，不用 `scrollIntoView`/`offsetTop`（jsdom 不实现布局，断言恒真/会抛错）。
5. **不动**：`MemoryRecallPopover.vue` 的 Source 头区间标签（`:62-68`，计划 631 负责）、`classes`/样式/文案、`isCited`/`citationsOf`/`citationSource` 等 `frontend/src/lib/memoryRecall.ts` 纯函数、`MemoryRecallChip.vue` 的 `load()`/`toggle()`/`close()`/`pointerdown`/`running` watch、任何后端 Go 文件。

## Why this matters

记忆召回浮层（Web 与 VS Code webview 共用同一个组件）今天把「打开的是哪条」记在后端按位置发的 `rN` 编号上：会话里再召回/读一条排序更靠前的记忆（全局条目在 `sortedRecalled` 里排在项目条目之前）后，同一次响应里的 `rN` 全体后移一位，用户点开 `r2`（`b.md`）后详情会在无操作的情况下自己跳成 `a.md`，甚至看的是另一个文件的引用与摘录。切会话时浮层还保持打开并用旧会话的读数渲染，随后自动跳成新会话同 `rN` 的另一个文件。列表滚到半截打开一条文件时，详情页仍停在原来的滚动位置，Back 按钮和路径被卷在视口上方；切引用时源码窗口也不回到新引用的上下文起点。

## Root cause and evidence

发现编号 **F41**（选中不稳定 + 切会话不清）与 **F44**（滚动不复位），均已由 vitest 独立复现。

### F41｜选中按位置 id、切会话不生效

1. **触发 A（集合刷新）**：打开的浮层上发生一次新的读数（`toggle()` 打开时先 `open.value = true` 用旧 `recall` 渲染再 `void load()`；或 `running` 结束后的 `load()`；或 chip 的 `watch(() => props.sessionId)` 发起的读）：`MemoryRecallChip.vue:94-110` 的 `load()` 以 `forebrainApi.chatSessionMemories(sid)` 返回新 `MemoryRecall` 赋 `recall.value`，浮层收到新的 `recall` prop。
2. **中间函数 A**：`MemoryRecallPopover.vue:247-250` 的 `const activeId = ref<string | null>(null)` 与 `active = computed(() => props.recall.recalled.find((entry) => entry.id === activeId.value) ?? null)` —— 按 `entry.id` 查找。后端 `pkg/memory/recall.go:634-658` 的 `sortedRecalled`（只读事实）把条目按 `(Scope, Path)` 排序后**重新**给 `seed.entry.ID = "r" + strconv.Itoa(i+1)`（`:647`）：加入一个 `scope='global'` 的条目后（`'global' < 'project'`），原来 `r2` 的文件变成 `r3`，而 `r2` 落到另一个文件上（plan 584 只承诺单次响应内稳定）。
3. **触发/中间函数 B（切会话）**：`MemoryRecallChip.vue:136-138` 的 `watch(() => props.sessionId, () => { void load() }, { immediate: true })` —— 只 `load()`，既**不关**已打开的浮层，也**不先清**旧 `recall`；`<MemoryRecallPopover v-if="open" :recall="recall" …>`（`:25-35`）在整个切换期间保持挂载并先拿旧会话的读数渲染，直到新响应覆盖 `recall`。`<MemoryRecallPopover v-if="open">` 关闭时才销毁内部状态，所以问题限定在「浮层未关时数据刷新或 `sessionId` 变」。
4. **症状 A（红线复现）**：`MemoryRecallChip.test.ts` 的 `keeps the open entry when a refresh inserts an entry ahead of it`：先读 `[a(r1), b(r2)]` 并打开浮层（第二读挂起），点 `r2` 详情显示 `notes/b.md`，随后新响应 `[g(r1), a(r2), b(r3)]` 到达 → 基线 `activeId='r2'` 找到的是 `notes/a.md`，`[data-testid="memory-recall-path"]` 变成 `notes/a.md`（红线实跑断言原文：`AssertionError: expected 'notes/a.md' to be 'notes/b.md' // Object.is equality`）。
   症状 B（`MemoryRecallChip.test.ts` 的 `closes the popover and drops the old reading when the conversation changes`）：`setProps({ sessionId: 's2' })` 后 `[data-testid="memory-recall-popover"]` 仍存在 → `AssertionError: expected true to be false`。
5. **排除的其它解释**：不是浮层被销毁重建（`v-if="open"` 在切换时仍为 true，组件不卸载）；不是后端 id 不稳定（单次响应内 `rN` 稳定且唯一，`sortedRecalled` 每次重算）；不是 `watch(active, …)` 重置引用序号的连带现象（该 watch 与「路径显示错」是两条独立断言）。

### F44｜滚动容器没有句柄，切条目/切引用都不复位

1. **触发**：把列表滚到底部（`scrollTop = 600`）点开底部条目；或详情里选中第二条引用。
2. **中间函数**：`MemoryRecallPopover.vue:44` `<div class="memrec-body">`（样式 `:409-413` `overflow: auto`）与 `:68` `<div v-if="sourceWindow" class="memrec-src-lines">`（样式 `:553-558` `max-height: 190px; overflow: auto`）都**没有 ref**；`openEntry`/`leaveEntry`（`:267-275`）与 `stepCitation`（`:279-283`）、引用按钮 `@click="activeCitation = index"`（`:97`）只改状态，不碰元素滚动。
3. **症状（红线复现）**：`MemoryRecallPopover.test.ts` 的 `resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation`：`body().scrollTop = 600` → 点开条目后 `body().scrollTop` 仍为 `600`（红线 `AssertionError: expected 600 to be +0`）；源码框 `scrollTop = 120` 后切引用仍为 `120`；`leaveEntry` 回来也不恢复/复位。

## Current state

以下均为基线 `7d193fea` 实读（本计划只改四个文件）。两个组件被 Web 与 VS Code 共用：`frontend/src/views/ChatView.vue:697` `import MemoryRecallChip from '@/components/chat/MemoryRecallChip.vue'`（模板 `:435`），VS Code webview 的 `tsconfig.json` 把 `@/*` 映射到 `../../../frontend/src/*`，所以 `editors/vscode/webview/src/App.vue` 用的是**同一份**组件。

### `frontend/src/components/chat/MemoryRecallPopover.vue`（共享 Recall 浮层，653 行）

- 模板锚点（Block 4/5/6 的 Find）：`:44` `<div class="memrec-body">`；`:68` `<div v-if="sourceWindow" class="memrec-src-lines">`；`:97` 引用按钮 `@click="activeCitation = index"`。
- 模板里 **不改** 的 Source 头（计划 631 负责）：

```vue
            <div class="memrec-src-head">
              <span>{{ t('chat.memoryRecallSource') }}</span>
              <span v-if="sourceWindow" class="memrec-src-range" data-testid="memory-recall-source-range">{{
                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)
              }}</span>
            </div>
```

- 模板里其它既有锚点（只读）：列表行 `data-testid="memory-recall-entry"` 带 `:data-entry-id="entry.id"`、`:key="entry.id"`；详情 `data-testid="memory-recall-detail"`、路径 `memory-recall-path`、返回 `memory-recall-back`、引用按钮 `memory-recall-citation`（带 `:class="{ on: index === activeCitation }"`）、源码行 `memory-recall-source-line`（`:data-line`/`:data-hit`）、无定位提示 `memory-recall-no-location`、摘录 `memory-recall-excerpt`、浮层根 `memory-recall-popover`（键盘 `.left/.right` 触发 `stepCitation(-1/1)`）。
- 脚本头部（`:192-197`）：`import { computed, ref, watch } from 'vue'`（Block 7 的 Find）；`ChevronLeft, X`；`import type { CitationRecord, MemoryRecall, RecalledEntry } from '@/lib/api'`；`import { citationSource, citationsOf, excerptOf, hasCitationRange, isCited, recallClock } from '@/lib/memoryRecall'`。
- 选中与引用状态（`:247-283`，Block 8/9 的 Find）：

```ts
const activeId = ref<string | null>(null)
const active = computed<RecalledEntry | null>(
  () => props.recall.recalled.find((entry) => entry.id === activeId.value) ?? null,
)
const activeCitations = computed<CitationRecord[]>(() => (active.value ? citationsOf(props.recall, active.value) : []))
const activeCitation = ref(0)
const activeRecord = computed<CitationRecord | null>(() => activeCitations.value[activeCitation.value] ?? null)
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)

watch(active, () => {
  activeCitation.value = 0
})

const citationsHeading = computed(() => {
  const total = activeCitations.value.length
  return total > 1 ? t('chat.memoryRecallCitedTimes', { count: total }) : t('chat.memoryRecallCitedOnce')
})

function openEntry(entry: RecalledEntry): void {
  activeId.value = entry.id
  activeCitation.value = 0
}

function leaveEntry(): void {
  activeId.value = null
  activeCitation.value = 0
}

/** Left/right move between the citations a cited entry carries, keeping the
 *  highlighted range in step with the record on show. */
function stepCitation(delta: number): void {
  const total = activeCitations.value.length
  if (!active.value || total < 2) return
  activeCitation.value = ((activeCitation.value + delta) % total + total) % total
}
```

- 样式锚点（只读，不改）：`.memrec-body { flex: 1; min-height: 0; overflow: auto; }`（`:409-413`）、`.memrec-src-lines { padding: 7px 0; max-height: 190px; overflow: auto; font: … }`（`:553-558`）。现有样式断言用例（`is anchored above the chip: a relative wrapper and a 4px gap in the component styles`）读 `./MemoryRecallPopover.vue` 的 regex 必须继续匹配，本计划不动这些块。

### `frontend/src/components/chat/MemoryRecallChip.vue`（chip + 浮层宿主，168 行）

- `recall`/`open` 与 `load`/`toggle`/`close`（`:85-130`）：`async function load()` 用 `const current = ++generation` 丢弃晚到答案；`toggle()` 先 `open.value = true` 再 `await nextTick()` 聚焦关闭按钮再 `void load()`；`function close(refocus: boolean)` 仅当 `open.value` 为真时置 false 并按需回焦 chip。
- 会话 watch（`:136-138`，Block 10 的 Find）：

```ts
watch(() => props.sessionId, () => {
  void load()
}, { immediate: true })
```

- 其它 watch（只读）：`watch(() => props.running, (running, wasRunning) => { if (wasRunning && !running) void load() })`（`:140-142`）；`watch(() => recall.value?.counts.recalled ?? 0, (recalled) => { if (recalled === 0) close(false) })`（`:145-147`）。模板根 `v-if="recall && recall.counts.recalled > 0"`、浮层 `<MemoryRecallPopover v-if="open" :id="popoverId" :recall="recall" … @close="close(true)" … />`（`:25-35`）。

### `pkg/memory/recall.go`（后端契约，**只读不改**）

- `:634-658` `func sortedRecalled(merged map[string]*recalledSeed) []RecalledEntry`：先按 `(Scope, Path)` 排序（`:639-644`），再 `seed.entry.ID = "r" + strconv.Itoa(i+1)`（`:647`），最后 `excerptOf(snapshotLinesOf(...))` 重算摘录。**这就是位置 id 会在集合插入后整体后移的根因**；前端按 `scope|path` 记选中即可，无需改后端。

### `frontend/src/lib/memoryRecall.ts`（纯函数，只读不改）

- 实读签名：`citationsOf(recall: MemoryRecall, entry: RecalledEntry): CitationRecord[]`（按 `record.recalledId === entry.id` 过滤，用**当前** `entry.id` 查当前 `recall.cited`，所以刷新后同 `scope|path` 条目即使 id 变了引用仍对得上）、`isCited(recall, entry)`、`hasCitationRange(citation)`、`citationSource(entry: RecalledEntry, citation: CitationRecord): RecallSourceWindow | null`、`excerptOf(entry): string`、`recallClock(at): string`。

### `frontend/src/components/chat/MemoryRecallPopover.test.ts`（本计划追加测试，纯基线 453 行，13 个 `it(`）

- **基线说明**：本节所有数字与摘录取自纯提交 `7d193fea`（等价于 `git show 7d193fea:frontend/src/components/chat/MemoryRecallPopover.test.ts`）。主检出工作区里该文件还带着上一轮未提交的 Excerpt 修复（481 行、14 个 `it(`、多一行 `import { excerptOf } from '@/lib/memoryRecall'`）——**不属于本计划基线**：不要按 481/14 核对，也不要去动它。
- 导入（`:1-10`）：`import { afterEach, beforeEach, describe, expect, it } from 'vitest'`、`import { enableAutoUnmount, mount } from '@vue/test-utils'`（**Block 2 在此后加 `import { nextTick } from 'vue'`**）、`readFileSync`/`fileURLToPath`（`@ts-expect-error` 注释保留）、`import type { CitationRecord, MemoryRecall, RecalledEntry } from '@/lib/api'`、`import { setLocale, tIn, type I18nKey } from '@/locales'`、`import MemoryRecallPopover from './MemoryRecallPopover.vue'`（纯基线**没有** `excerptOf` 那一行）。`enableAutoUnmount(afterEach)`（`:24`）；`beforeEach`/`afterEach` 都是 `setLocale('en')`。
- 夹具（`:26-105`）：`summary()`（id `'r1'`，project `memory_summary.md`，injected，快照 1..5 行）、`note()`（id `'r2'`，project `notes/…-replay-safe-webhooks.md`，source `'read'`）、`summaryCitation()`（`recalledId: 'r1'`，窗口 2..3 行，available）、`lostCitation()`（`recalledId: 'r1'`，40..42 行，`available: false`，无 window）；`recall(citations: CitationRecord[] = [summaryCitation()]): MemoryRecall` 返回 `recalled: [summary(), note()]`；`panel(data: MemoryRecall = recall(), props: Record<string, unknown> = {})` 做 `mount(MemoryRecallPopover, { props: { recall: data, ...props } })`。
- 现有 13 个用例的结尾（Step 1 第 3 块的 Find 锚点）：

```ts
    for (const key of keys) {
      for (const locale of ['zh', 'en'] as const) {
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe('')
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe(key)
      }
    }
  })
})
```

### `frontend/src/components/chat/MemoryRecallChip.test.ts`（本计划追加测试，197 行，7 个 `it(`）

- 导入 `config, flushPromises, mount, enableAutoUnmount`、`nextTick`、`tip`、`forebrainApi, type MemoryRecall`、`setLocale`；`config.global.directives = { tip }`；`enableAutoUnmount(afterEach)`（`:29`）；`beforeEach`/`afterEach` 都是 `setLocale('en')`。
- 夹具（`:31-54`）：

```ts
  const recall = (counts: Partial<MemoryRecall['counts']> = {}): MemoryRecall => ({
    recalled: [
      { id: 'r1', scope: 'project', path: 'memory_summary.md', kind: 'summary', source: 'injected', firstSeen: { … }, tokens: 742, excerpt: '- Every inbound webhook handler checks the dedupe table.' },
    ],
    cited: [],
    counts: { recalled: 6, cited: 3, citedPercent: 50, ...counts },
    sessions: [{ id: 's1', role: 'main' }],
  })

  function chip(props: Record<string, unknown> = {}) {
    return mount(MemoryRecallChip, { attachTo: document.body, props: { sessionId: 's1', running: false, ...props } })
  }
```

- 现有 7 个用例的结尾（Step 1 第 1 块的 Find 锚点）：

```ts
    expect(code.emitted('project-memory')).toBeUndefined()
  })
})
```

- `RecalledEntry` 形状实读（`frontend/src/lib/api.ts:259-269`）：`{ id: string; scope: 'project' | 'global'; path: string; kind: 'summary' | 'note' | 'file'; source: 'injected' | 'read' | 'search'; firstSeen: { at: string; sessionId: string; agent: 'main' | 'subagent' }; tokens: number; excerpt?: string; snapshot?: { startLine: number; lines: { number: number; text: string }[] } }`；`MemoryRecall = { recalled: RecalledEntry[]; cited: CitationRecord[]; counts: { recalled; cited; citedPercent }; sessions: { id; role; name? }[] }`（`:245-250`）。
- 项目约定：前端单测 `vitest` + `@vue/test-utils`，locale 在测试内用 `setLocale('en')`；代码风格 2 空格、无分号、单引号；提交信息 Conventional Commits + `git commit -s` + `Executed-by` footer；界面文案禁止中点 `·`、不暴露内部字段。

## Commands you will need

执行器在自己的 worktree 根目录下跑。**本计划所有 vitest / vue-tsc 命令都带 `NO_COLOR=1`**（默认输出带 ANSI，`grep -qF 'Tests  25 passed (25)'` 会匹配不到），**都写成「子 shell 内 `cd` + `tee`」并前置 `set -o pipefail`**（否则 `tee` 让管道 `$?` 恒为 0、`cd frontend` 会污染整块 shell 的 cwd）。照抄下表与下面的代码块即可。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`，无需 `pkg/gateway/dist`。

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-615`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。worktree 的 `node_modules` 是 gitignored，执行前先在缺件时准备一次（与 plan 610/614 同型）：

```bash
cd "$WT"
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
ln -sfn "$MAIN_CHECKOUT/editors/vscode/webview/node_modules" editors/vscode/webview/node_modules
```

若 `vue-tsc` 报 `../ai-elements-vue/**` 的 `Cannot find module` 错，那是缺上面软链的环境错，不是本次改动引入。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts` | 开始无输出；Step 1 后列两个测试文件；Step 2 后加 popover；Step 3 后四个文件 |
| 焦点测试（红） | 整块见下方「单独跑一次焦点测试」代码块，判据见 Step 1 Verify 块（`set -o pipefail` + `export NO_COLOR=1` + 子 shell `cd frontend` + `tee /tmp/plan615-test.log`） | exit 非 0，`Test Files  2 failed (2)`、`Tests  5 failed \| 20 passed (25)`、`grep -c 'FAIL'` = `5` |
| 焦点测试（绿） | 见 Step 3 Verify 块（同形式，日志 `/tmp/plan615-test.log`） | exit 0，`Test Files  2 passed (2)`、`Tests  25 passed (25)`、`grep -c 'FAIL'` = `0` |
| 相邻回归（Web 宿主） | 见 Step 3 Verify 块（子 shell `cd frontend`，日志 `/tmp/plan615-web-reg.log`） | exit 0，`Test Files  1 passed (1)`、`Tests  89 passed (89)` |
| 相邻回归（VS Code 宿主） | 见 Step 3 Verify 块（子 shell `cd editors/vscode/webview`，日志 `/tmp/plan615-vsc-reg.log`） | exit 0，`Test Files  1 passed (1)`、`Tests  49 passed (49)` |
| 类型检查（frontend） | `(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)` | exit 0，无输出 |
| 类型检查（webview） | `(cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false)` | exit 0，无输出 |
| 改动范围 | `git diff --name-only -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts` | 只有这四个路径 |

表格里的命令只作一览，**执行时照抄各 Step 的 Verify 块或 `## Done criteria` 里的自包含命令块**（它们带 `set -o pipefail`、`NO_COLOR=1`、子 shell 与退出码/`grep -qF` 判据）。单独跑一次焦点测试的等价写法：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan615-test.log)
echo "vitest-exit=$?"
grep -E "Test Files|Tests " /tmp/plan615-test.log
```

（**不要**写 `pnpm test -- <file>`：仓库的 `pnpm test` 不过滤单文件。执行器在 worktree 里用仓库自带 vitest 配置即可，**不要**加 `--config vitest.scratch.mts`——那是评审/作者在 `/tmp` 隔离树里用的配置。）

## Scope

**In scope**（只许改这四个文件）：
- `frontend/src/components/chat/MemoryRecallPopover.vue`：`.memrec-body` / `.memrec-src-lines` 两个 `ref`、引用按钮 `@click="selectCitation(index)"`、`import { computed, nextTick, ref, watch }`、`entryKey`/`activeKey` 选中、三条 `watch`、`bodyRef`/`srcLinesRef`/`savedListScrollTop`、`openEntry`/`leaveEntry`/`selectCitation`/`stepCitation`。模板其余部分、Source 头 `:62-68`、样式块一律不动。
- `frontend/src/components/chat/MemoryRecallChip.vue`：只改 `watch(() => props.sessionId, …)` 三行。
- `frontend/src/components/chat/MemoryRecallPopover.test.ts`：加 `import { nextTick } from 'vue'` + describe 末尾追加 3 个用例。
- `frontend/src/components/chat/MemoryRecallChip.test.ts`：describe 末尾追加 2 个用例，不加 import、不改现有 7 个用例。

**Out of scope**（不要碰，哪怕看起来相关）：
- `plans/README.md` 与本计划文件（reviewer 维护）。
- `frontend/src/lib/memoryRecall.ts`（纯函数，只读；主检出的未提交 Excerpt 修复也不属于本计划，不要动）。
- `pkg/memory/recall.go`（后端 `rN` 契约保持不变，本计划不动 Go）。
- `frontend/src/views/ChatView.vue` / `ChatView.test.ts`、`editors/vscode/webview/src/App.vue` / `App.test.ts`（只读回归）。
- `MemoryRecallPopover.vue` 的 Source 头区间标签（`:62-68`，**计划 631** 负责，声明 Depends on 本计划）。
- 任何「给 `MemoryRecallChip` 增加 session 切换回调 prop」「在 `lib/memoryRecall.ts` 加 `entryKey`」「把列表行 `:key="entry.id"` 改成稳定键」「改 `rN` 编号规则」「加 `scrollIntoView` 平滑滚动」的扩展。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(chat): keep the recall popover on its entry, its session and its scroll"`，正文可写一句根因；footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
P=frontend/src/components/chat/MemoryRecallPopover.vue
C=frontend/src/components/chat/MemoryRecallChip.vue
PT=frontend/src/components/chat/MemoryRecallPopover.test.ts
CT=frontend/src/components/chat/MemoryRecallChip.test.ts
grep -cF "const activeId = ref<string | null>(null)" "$P"
grep -cF 'class="memrec-body"' "$P"
grep -cF 'class="memrec-src-lines"' "$P"
grep -cF 'activeCitation = index' "$P"
grep -cF "watch(active, () => {" "$P"
grep -n "import { computed, ref, watch } from 'vue'" "$P"
grep -n "watch(() => props.sessionId, () => {" "$C"
grep -c "^  it(" "$PT" "$CT"
wc -l "$PT" "$CT"
grep -cF "import { excerptOf }" "$PT" || true
grep -n "rangeLabel(sourceWindow.startLine, sourceWindow.endLine)" "$P"
```

期望（纯基线 `7d193fea` 实跑）：

| 行 | 期望输出 |
|---|---|
| `git status` | 无输出（本计划四个文件在纯基线里干净） |
| 第 1 条（`activeId` 声明计数） | `1` |
| 第 2 条（`memrec-body` class 计数） | `1` |
| 第 3 条（`memrec-src-lines` class 计数） | `1` |
| 第 4 条（`activeCitation = index` 绑定计数） | `1` |
| 第 5 条（`watch(active, () => {` 计数） | `1` |
| `grep -n "import { computed, ref, watch } from 'vue'" "$P"` | `192:import { computed, ref, watch } from 'vue'` |
| `grep -n "watch(() => props.sessionId, () => {" "$C"` | `136:watch(() => props.sessionId, () => {` |
| `grep -c "^  it(" "$PT" "$CT"` | `frontend/src/components/chat/MemoryRecallPopover.test.ts:13` 与 `frontend/src/components/chat/MemoryRecallChip.test.ts:7` |
| `wc -l "$PT" "$CT"` | `453`（popover）与 `197`（chip） |
| `grep -cF "import { excerptOf }" "$PT" \|\| true` | `0`（纯基线没有 Excerpt 修复） |
| `grep -n "rangeLabel(sourceWindow.startLine, sourceWindow.endLine)" "$P"` | `65:                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` |

判定：
- 上面任一条 grep/计数与表格不符（内容漂移）→ **STOP 1**（附实际输出）。
- 但若 `grep -c "^  it(" "$PT"` 得到 `14`、`wc -l "$PT"` 得到 `481`、或 `import { excerptOf }` 得到 `1`，说明你的树带入了主检出未提交的 Excerpt 修复、**不是本计划基线** → 同样 **STOP 1**，报告并停止，不要按 481/14 改本计划任何块。
- `rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 一行不在 `:65`、或 `grep -cF 'class="memrec-src-range"' "$P"` 不是 `1`（计划 631 的区域被改过）→ **STOP 4**（执行顺序异常），不要放行。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

三块测试 EDIT：第 1 块在 `MemoryRecallChip.test.ts` 的 describe 末尾追加 2 个用例；第 2 块给 `MemoryRecallPopover.test.ts` 加 `import { nextTick } from 'vue'`；第 3 块在 `MemoryRecallPopover.test.ts` 的 describe 末尾追加 3 个用例。本步结束后**累计补丁块数 = 3**（`replay.py --upto-block 3` 时到达红态）。

<!-- EDIT frontend/src/components/chat/MemoryRecallChip.test.ts -->
Find:
```ts
    expect(code.emitted('project-memory')).toBeUndefined()
  })
})
```
Replace:
```ts
    expect(code.emitted('project-memory')).toBeUndefined()
  })

  it('keeps the open entry when a refresh inserts an entry ahead of it', async () => {
    type Entry = MemoryRecall['recalled'][number]
    const entry = (id: string, scope: Entry['scope'], path: string, excerpt: string): Entry => ({
      id,
      scope,
      path,
      kind: 'note',
      source: 'read',
      firstSeen: { at: '2026-12-27T09:49:00Z', sessionId: 's1', agent: 'main' },
      tokens: 12,
      excerpt,
    })
    const withEntries = (entries: Entry[]): MemoryRecall => ({
      recalled: entries,
      cited: [],
      counts: { recalled: entries.length, cited: 0, citedPercent: 0 },
      sessions: [{ id: 's1', role: 'main' }],
    })
    const a = entry('r1', 'project', 'notes/a.md', 'a excerpt')
    const b = entry('r2', 'project', 'notes/b.md', 'b excerpt')
    const first = withEntries([a, b])
    // 'global' < 'project': the new global entry sorts ahead of both, and the
    // collector renumbers its positional ids after it.
    const shifted = withEntries([
      entry('r1', 'global', 'notes/g.md', 'g excerpt'),
      { ...a, id: 'r2' },
      { ...b, id: 'r3' },
    ])
    const dropped = withEntries([{ ...a, id: 'r1' }])

    let answerNext: ((value: MemoryRecall) => void) | null = null
    vi.spyOn(forebrainApi, 'chatSessionMemories')
      .mockResolvedValueOnce(first)
      .mockImplementationOnce(() => new Promise<MemoryRecall>((resolve) => { answerNext = resolve }))
      .mockImplementationOnce(() => new Promise<MemoryRecall>((resolve) => { answerNext = resolve }))
    const wrapper = chip()
    await flushPromises()

    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-entry"][data-entry-id="r2"]').trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')

    answerNext!(shifted)
    await flushPromises()
    // The old r2 is notes/a.md now; the detail still shows the file that was open.
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')
    expect(wrapper.get('[data-testid="memory-recall-excerpt"]').text()).toContain('b excerpt')

    // Reopening reads again; a reading that no longer recalls the file goes
    // back to the list instead.
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-entry"][data-entry-id="r3"]').trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')
    answerNext!(dropped)
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="memory-recall-entry"]')).toHaveLength(1)
  })

  it('closes the popover and drops the old reading when the conversation changes', async () => {
    const first = recall()
    const second = recall({ recalled: 4, cited: 0, citedPercent: 0 })
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockImplementation(
      async (sessionId: string) => (sessionId === 's2' ? second : first),
    )
    const wrapper = chip({ sessionId: 's1' })
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('3/6')

    await wrapper.setProps({ sessionId: 's2' })
    // The old conversation's popover is gone before the new read lands.
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
    await flushPromises()
    expect(read).toHaveBeenLastCalledWith('s2')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/4')
  })
})
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.test.ts -->
Find:
```ts
import { enableAutoUnmount, mount } from '@vue/test-utils'
```
Replace:
```ts
import { enableAutoUnmount, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.test.ts -->
Find:
```ts
    for (const key of keys) {
      for (const locale of ['zh', 'en'] as const) {
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe('')
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe(key)
      }
    }
  })
})
```
Replace:
```ts
    for (const key of keys) {
      for (const locale of ['zh', 'en'] as const) {
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe('')
        expect(tIn(locale, key), `${locale} ${key}`).not.toBe(key)
      }
    }
  })

  it('keeps the open entry and the chosen citation when a refresh renumbers the set', async () => {
    const wrapper = panel(recall([summaryCitation(), lostCitation()]))
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('memory_summary.md')
    await wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.trigger('click')
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.classes()).toContain('on')

    // A refresh brings a global entry in ahead of it: every positional id
    // shifts by one and memory_summary.md's id becomes r3.
    const shifted: MemoryRecall = {
      recalled: [
        { ...note(), id: 'r1', scope: 'global', path: 'global-first.md' },
        { ...summary(), id: 'r3' },
      ],
      cited: [summaryCitation(), lostCitation()].map((record) => ({ ...record, recalledId: 'r3' })),
      counts: { recalled: 2, cited: 1, citedPercent: 50 },
      sessions: recall().sessions,
    }
    await wrapper.setProps({ recall: shifted })
    // Still memory_summary.md — not the entry the old position points at now
    // — and the second citation is still the one on show.
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('memory_summary.md')
    const cites = wrapper.findAll('[data-testid="memory-recall-citation"]')
    expect(cites).toHaveLength(2)
    expect(cites[1]!.classes()).toContain('on')
    expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(true)

    // A reading with fewer citations keeps the selection inside the list.
    await wrapper.setProps({
      recall: { ...shifted, cited: [{ ...summaryCitation(), recalledId: 'r3' }] },
    })
    expect(wrapper.findAll('[data-testid="memory-recall-citation"]')[0]!.classes()).toContain('on')
    expect(wrapper.find('[data-testid="memory-recall-no-location"]').exists()).toBe(false)
  })

  it('falls back to the list when a refresh drops the entry on show', async () => {
    const wrapper = panel()
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(true)

    const dropped: MemoryRecall = {
      recalled: [note()],
      cited: [],
      counts: { recalled: 1, cited: 0, citedPercent: 0 },
      sessions: [],
    }
    await wrapper.setProps({ recall: dropped })
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="memory-recall-entry"]')).toHaveLength(1)

    // A later reading that recalls the same path does not reopen it by surprise.
    await wrapper.setProps({ recall: recall() })
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
  })

  it('resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation', async () => {
    const second: CitationRecord = {
      ...summaryCitation(),
      lineStart: 4,
      lineEnd: 4,
      note: 'Signature failures are terminal.',
      at: '2026-12-27T10:10:00Z',
      sessionId: 'sub-1',
      agent: 'subagent',
      window: { startLine: 4, endLine: 4, lines: [{ number: 4, text: '- Signature failures are terminal.' }] },
    }
    const wrapper = panel(recall([summaryCitation(), second]))
    const body = () => wrapper.get('.memrec-body').element as HTMLElement
    const source = () => wrapper.get('.memrec-src-lines').element as HTMLElement

    // Scrolled down the list, opening a file starts at its top.
    body().scrollTop = 600
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(0)

    // Scrolled down the source box, the next citation starts at the head of
    // its window — by click and by arrow key alike.
    source().scrollTop = 120
    await wrapper.findAll('[data-testid="memory-recall-citation"]')[1]!.trigger('click')
    await nextTick()
    expect(source().scrollTop).toBe(0)
    source().scrollTop = 120
    await wrapper.get('[data-testid="memory-recall-popover"]').trigger('keydown', { key: 'ArrowLeft' })
    await nextTick()
    expect(source().scrollTop).toBe(0)

    // Going back returns the list to where it was left.
    body().scrollTop = 40
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(600)
  })
})
```

**Verify（预期红；整块可照抄执行，失败时以 `step1-gate-failed=1` 与最后一行退出码为准）**:

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan615-test.log)
rc=$?
echo "vitest-exit=$rc"
GATE=0
[ "$rc" -ne 0 ] || { echo "GATE: expected red, vitest exited 0"; GATE=1; }
grep -qF 'Test Files  2 failed (2)' /tmp/plan615-test.log || { echo "GATE: missing 'Test Files  2 failed (2)'"; GATE=1; }
grep -qF 'Tests  5 failed | 20 passed (25)' /tmp/plan615-test.log || { echo "GATE: missing 'Tests  5 failed | 20 passed (25)'"; GATE=1; }
n=$(grep -c 'FAIL' /tmp/plan615-test.log)
[ "$n" -eq 5 ] || { echo "GATE: FAIL line count $n != 5"; GATE=1; }
echo "step1-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`vitest-exit=1`（非 0）；`Test Files  2 failed (2)`、`Tests  5 failed | 20 passed (25)`（新增 5 条全红：chip 2 条 + popover 3 条；纯基线旧用例 7 + 13 = 20 条全绿）；`grep -c 'FAIL'` 为 `5`；`step1-gate-failed=0` 且整块退出码 `0`。失败断言关键字（纯基线红态实跑原文）：
- `MemoryRecallChip > keeps the open entry when a refresh inserts an entry ahead of it` → `AssertionError: expected 'notes/a.md' to be 'notes/b.md'`；
- `MemoryRecallChip > closes the popover and drops the old reading when the conversation changes` → `AssertionError: expected true to be false // Object.is equality`（`memory-recall-popover` 未关）；
- `MemoryRecallPopover > keeps the open entry and the chosen citation when a refresh renumbers the set` → `AssertionError: expected 'global-first.md' to be 'memory_summary.md'`；
- `MemoryRecallPopover > falls back to the list when a refresh drops the entry on show` → `AssertionError: expected true to be false // Object.is equality`（旧 `r1` 在新集合再次出现时详情自己重开了）；
- `MemoryRecallPopover > resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation` → `AssertionError: expected 600 to be +0 // Object.is equality`。
若不是这些断言（例如编译失败、挂载报错、`no tests to run`，或 `Tests` 行是别的数字）→ 先对照 `Current state`，必要时 **STOP 5**。

### Step 2: `MemoryRecallPopover.vue` 稳定键、切条目清键与滚动复位（生产修复，6 块）

第 1-3 块挂两个 ref 与引用按钮改走 `selectCitation`；第 4 块导入 `nextTick`；第 5 块把选中状态换成稳定键 `activeKey` 并调整三条 watch；第 6 块重写 `openEntry`/`leaveEntry` 并新增 `selectCitation`、`stepCitation` 转调它。本步结束后**累计补丁块数 = 9**；此时 popover 的 3 条新用例与 chip 的刷新选中用例已绿，只剩 chip 的切会话用例仍红（第 10 块才修）。

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```vue
    <div class="memrec-body">
```
Replace:
```vue
    <div ref="bodyRef" class="memrec-body">
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```vue
            <div v-if="sourceWindow" class="memrec-src-lines">
```
Replace:
```vue
            <div v-if="sourceWindow" ref="srcLinesRef" class="memrec-src-lines">
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```vue
              @click="activeCitation = index"
```
Replace:
```vue
              @click="selectCitation(index)"
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```ts
import { computed, ref, watch } from 'vue'
```
Replace:
```ts
import { computed, nextTick, ref, watch } from 'vue'
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```ts
const activeId = ref<string | null>(null)
const active = computed<RecalledEntry | null>(
  () => props.recall.recalled.find((entry) => entry.id === activeId.value) ?? null,
)
const activeCitations = computed<CitationRecord[]>(() => (active.value ? citationsOf(props.recall, active.value) : []))
const activeCitation = ref(0)
const activeRecord = computed<CitationRecord | null>(() => activeCitations.value[activeCitation.value] ?? null)
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)

watch(active, () => {
  activeCitation.value = 0
})
```
Replace:
```ts
/**
 * The collector numbers recalled entries by position (r1..rN, ordered by
 * scope then path), so a refresh that brings an earlier entry in shifts every
 * later number. The open entry is therefore held by what it is — its scope
 * and its path — never by that position number.
 */
function entryKey(entry: RecalledEntry): string {
  return `${entry.scope}|${entry.path}`
}

const activeKey = ref<string | null>(null)
const active = computed<RecalledEntry | null>(
  () => props.recall.recalled.find((entry) => entryKey(entry) === activeKey.value) ?? null,
)
const activeCitations = computed<CitationRecord[]>(() => (active.value ? citationsOf(props.recall, active.value) : []))
const activeCitation = ref(0)
const activeRecord = computed<CitationRecord | null>(() => activeCitations.value[activeCitation.value] ?? null)
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)

/** The scrolling list and the scrolling source box inside a document: opening
 *  a file starts at the top, going back returns the list to where it was, and
 *  stepping citations puts the source back at the head of its window. */
const bodyRef = ref<HTMLElement | null>(null)
const srcLinesRef = ref<HTMLElement | null>(null)
let savedListScrollTop = 0

// Another entry is another document: its first citation is the one on show.
watch(activeKey, () => {
  activeCitation.value = 0
})
// The same entry can come back with fewer citations: keep the chosen one
// while it still exists and fall back to the first when it does not.
watch(activeCitations, (citations) => {
  if (activeCitation.value >= citations.length) activeCitation.value = 0
})
// An entry that left the recalled set leaves no selection behind, so a later
// set carrying the same file does not reopen it by surprise.
watch(active, (entry) => {
  if (!entry && activeKey.value !== null) activeKey.value = null
})
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```ts
function openEntry(entry: RecalledEntry): void {
  activeId.value = entry.id
  activeCitation.value = 0
}

function leaveEntry(): void {
  activeId.value = null
  activeCitation.value = 0
}

/** Left/right move between the citations a cited entry carries, keeping the
 *  highlighted range in step with the record on show. */
function stepCitation(delta: number): void {
  const total = activeCitations.value.length
  if (!active.value || total < 2) return
  activeCitation.value = ((activeCitation.value + delta) % total + total) % total
}
```
Replace:
```ts
function openEntry(entry: RecalledEntry): void {
  savedListScrollTop = bodyRef.value?.scrollTop ?? 0
  activeKey.value = entryKey(entry)
  void nextTick(() => {
    if (bodyRef.value) bodyRef.value.scrollTop = 0
  })
}

function leaveEntry(): void {
  activeKey.value = null
  void nextTick(() => {
    if (bodyRef.value) bodyRef.value.scrollTop = savedListScrollTop
  })
}

/** One citation on show: a click and an arrow key land in the same place —
 *  the source box starts at the head of its window. */
function selectCitation(index: number): void {
  activeCitation.value = index
  void nextTick(() => {
    if (srcLinesRef.value) srcLinesRef.value.scrollTop = 0
  })
}

/** Left/right move between the citations a cited entry carries, keeping the
 *  highlighted range in step with the record on show. */
function stepCitation(delta: number): void {
  const total = activeCitations.value.length
  if (!active.value || total < 2) return
  selectCitation(((activeCitation.value + delta) % total + total) % total)
}
```

**Verify（绿 popover / 红 chip；一个文件一次 `vitest run`，不要把两个文件写进同一条命令）**:

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan615-popover.log)
pop_rc=$?
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts 2>&1 | tee /tmp/plan615-chip.log)
chip_rc=$?
echo "popover-exit=$pop_rc chip-exit=$chip_rc"
GATE=0
[ "$pop_rc" -eq 0 ] || { echo "GATE: popover expected green"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan615-popover.log || { echo "GATE: popover Test Files"; GATE=1; }
grep -qF 'Tests  16 passed (16)' /tmp/plan615-popover.log || { echo "GATE: popover Tests"; GATE=1; }
[ "$chip_rc" -ne 0 ] || { echo "GATE: chip expected red"; GATE=1; }
grep -qF 'Test Files  1 failed (1)' /tmp/plan615-chip.log || { echo "GATE: chip Test Files"; GATE=1; }
grep -qF 'Tests  1 failed | 8 passed (9)' /tmp/plan615-chip.log || { echo "GATE: chip Tests"; GATE=1; }
grep -qF 'closes the popover and drops the old reading when the conversation changes' /tmp/plan615-chip.log || { echo "GATE: chip red test name"; GATE=1; }
echo "step2-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`popover-exit=0`、`Test Files  1 passed (1)`、`Tests  16 passed (16)`（纯基线 13 旧 + 3 新）；`chip-exit=1`、`Test Files  1 failed (1)`、`Tests  1 failed | 8 passed (9)`，且红的那条正是 `closes the popover and drops the old reading when the conversation changes`（chip 的刷新选中用例 `keeps the open entry when a refresh inserts an entry ahead of it` 靠 popover 的稳定键修复已转绿）；`step2-gate-failed=0` 且整块退出码 `0`。这个中间态已在纯基线树上实跑确认。

### Step 3: `MemoryRecallChip.vue` 切会话立即收起并清读数（生产修复，1 块）

本步结束后**累计补丁块数 = 10**（全量）。

<!-- EDIT frontend/src/components/chat/MemoryRecallChip.vue -->
Find:
```ts
watch(() => props.sessionId, () => {
  void load()
}, { immediate: true })
```
Replace:
```ts
watch(() => props.sessionId, (sid, oldSid) => {
  // Another conversation is another reading: the open popover closes and the
  // last one's answer goes, so none of it can show under the new session id.
  if (sid !== oldSid) {
    close(false)
    recall.value = null
  }
  void load()
}, { immediate: true })
```

**Verify（绿 + 回归 + 类型检查；每条命令独立子 shell，整块退出码 == `step3-gate-failed` 的判定）**:

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan615-test.log)
focal=$?
(cd frontend && pnpm exec vitest run src/views/ChatView.test.ts 2>&1 | tee /tmp/plan615-web-reg.log)
web=$?
(cd editors/vscode/webview && pnpm exec vitest run src/App.test.ts 2>&1 | tee /tmp/plan615-vsc-reg.log)
vsc=$?
(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)
fe_tsc=$?
(cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false)
vsc_tsc=$?
echo "focal=$focal web=$web vsc=$vsc fe-tsc=$fe_tsc vsc-tsc=$vsc_tsc"
GATE=0
[ "$focal" -eq 0 ] || { echo "GATE: focal expected green"; GATE=1; }
grep -qF 'Test Files  2 passed (2)' /tmp/plan615-test.log || { echo "GATE: focal Test Files"; GATE=1; }
grep -qF 'Tests  25 passed (25)' /tmp/plan615-test.log || { echo "GATE: focal Tests"; GATE=1; }
[ "$(grep -c 'FAIL' /tmp/plan615-test.log)" -eq 0 ] || { echo "GATE: focal FAIL lines"; GATE=1; }
[ "$web" -eq 0 ] || { echo "GATE: web expected green"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan615-web-reg.log || { echo "GATE: web Test Files"; GATE=1; }
grep -qF 'Tests  89 passed (89)' /tmp/plan615-web-reg.log || { echo "GATE: web Tests"; GATE=1; }
[ "$vsc" -eq 0 ] || { echo "GATE: vsc expected green"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan615-vsc-reg.log || { echo "GATE: vsc Test Files"; GATE=1; }
grep -qF 'Tests  49 passed (49)' /tmp/plan615-vsc-reg.log || { echo "GATE: vsc Tests"; GATE=1; }
[ "$fe_tsc" -eq 0 ] || { echo "GATE: frontend vue-tsc"; GATE=1; }
[ "$vsc_tsc" -eq 0 ] || { echo "GATE: webview vue-tsc"; GATE=1; }
echo "step3-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`focal=0`、`Test Files  2 passed (2)`、`Tests  25 passed (25)`（纯基线 chip 9 + popover 16），日志里 `FAIL` 行数 `0`；`web=0`、`Test Files  1 passed (1)`、`Tests  89 passed (89)`；`vsc=0`、`Test Files  1 passed (1)`、`Tests  49 passed (49)`；`fe-tsc=0` 与 `vsc-tsc=0` 且两条 `vue-tsc` 都**无输出**；`step3-gate-failed=0` 且整块退出码 `0`。

### Step 4: 收尾核对（只读命令，不改文件）

```bash
git status --porcelain -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
git diff --stat -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
P=frontend/src/components/chat/MemoryRecallPopover.vue
grep -c "activeId" "$P"
grep -cF "function entryKey(entry: RecalledEntry): string {" "$P"
grep -cF "function selectCitation(index: number): void {" "$P"
grep -cF "bodyRef.value.scrollTop = 0" "$P"
grep -cF "srcLinesRef.value.scrollTop = 0" "$P"
grep -cF 'class="memrec-src-range"' "$P"
grep -cF "rangeLabel(sourceWindow.startLine, sourceWindow.endLine)" "$P"
grep -cF "close(false)" frontend/src/components/chat/MemoryRecallChip.vue
```

期望：`git status` 只列这四个文件（或已提交的干净状态）；`activeId` 计数 `0`（旧选择键全部退出，含注释）；`entryKey` = `1`；`selectCitation` 函数定义 = `1`；`bodyRef.value.scrollTop = 0` = `1`；`srcLinesRef.value.scrollTop = 0` = `1`；`memrec-src-range` = `1`、`rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` = `1`（计划 631 区域原样）；`MemoryRecallChip.vue` 的 `close(false)` = `4`（原本 3 处：`toggle`、`pointerdown`、`recalled === 0` watch + 新 watch 1 处）。任何额外文件出现 → **STOP 3**。

## Test plan

新增 5 个用例，全部走真实组件挂载（chip 侧 `chip(props)` helper、`attachTo: document.body` + `enableAutoUnmount`，沿用现有 `toggles the popover from the chip…` 的 mock 方式；popover 侧 `panel(data)` + `setProps({ recall })`，沿用现有 `switches between several citations…` 与 `goes back from an entry to the list…` 的写法）：

1. `MemoryRecallChip.test.ts` · `keeps the open entry when a refresh inserts an entry ahead of it` —— F41 正常路径（集合刷新插入更靠前条目 + 条目消失）：`chatSessionMemories` 先回 `[a(r1), b(r2)]`，打开浮层时第二读挂起（deferred），点 `r2`（`notes/b.md`）→ 详情 `memory-recall-path` 为 `notes/b.md`；回 `[g(r1), a(r2), b(r3)]` 后仍为 `notes/b.md` 且 `memory-recall-excerpt` 含 `b excerpt`；关开浮层触发第三读（deferred），点 `r3` 进详情，回只含 `a(r1)` 的读数 → 详情消失、列表只剩 1 行、不报错。
2. `MemoryRecallChip.test.ts` · `closes the popover and drops the old reading when the conversation changes` —— F41 切会话：`chip({ sessionId: 's1' })` 读 `recall()`（计数 `3/6`），点 chip 打开浮层（`memory-recall-popover` 存在）；`setProps({ sessionId: 's2' })` 后**立刻**（不等 flush）`memory-recall-popover` 不存在；`flushPromises` 后最后一次读是 `'s2'`，chip 计数 `0/4`。
3. `MemoryRecallPopover.test.ts` · `keeps the open entry and the chosen citation when a refresh renumbers the set` —— F41 稳定键与引用序号：`panel(recall([summaryCitation(), lostCitation()]))` 点第一条进详情（`memory_summary.md`），点第 2 条引用（无定位，`memory-recall-no-location` 出现）；`setProps({ recall: shifted })`（新 global 条目 `r1` + `{ ...summary(), id: 'r3' }`，引用 `recalledId` 全改 `'r3'`）→ 路径仍 `memory_summary.md`、2 条引用且第 2 条仍 `on`、仍无定位；再 `setProps` 成只剩 1 条引用 → 第 1 条 `on`、`memory-recall-no-location` 消失（越界回落）。
4. `MemoryRecallPopover.test.ts` · `falls back to the list when a refresh drops the entry on show` —— F41 边界（条目消失/重现）：打开 `memory_summary.md` 详情后 `setProps` 只留 `[note()]` → 详情消失、列表 1 行；再 `setProps(recall())`（同一路径带 `r1` 回来）→ 详情**不**自动重开。
5. `MemoryRecallPopover.test.ts` · `resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation` —— F44 滚动：两条都有 window 的引用 fixture（`summaryCitation()` + 行 4..4 的 `second`）；`.memrec-body` 设 `scrollTop = 600` → 点开条目 → `nextTick` 后为 `0`；`.memrec-src-lines` 设 `120` → 点第 2 条引用 → `nextTick` 后为 `0`；再设 `120` → 按 `ArrowLeft` → 为 `0`；`body().scrollTop = 40` → 点 `memory-recall-back` → `nextTick` 后恢复 `600`。

回归（只读）：`frontend/src/views/ChatView.test.ts`（89 例，Web 挂载 chip 并路由记忆页）与 `editors/vscode/webview/src/App.test.ts`（49 例，VS Code webview 用同一 `@` alias 组件）必须全绿；`frontend` 与 `editors/vscode/webview` 各自 `vue-tsc --noEmit --incremental false` 通过。未覆及的路径：真实浏览器/VS Code 里的滚动位置感知（jsdom 的 `scrollTop` 是存储值，测试断言赋值结果，覆盖逻辑而非布局）；后端 `rN` 重排由测试里手搓的 `shifted` 读数模拟（不改 Go）。

## Done criteria

下面每条都**自带完整路径**（没有省略号路径）、**自带日志与退出码判据**（不依赖任何别的步骤留下的日志），可在 worktree 根目录**逐条单独照抄执行**；每条里的变量都在该条内部定义，不要跨条复用。全部通过才算完成。

- [ ] **改动范围**（只这四个文件，无多余文件）：

```bash
git status --porcelain -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
git diff --name-only -- frontend/src/components/chat/MemoryRecallChip.vue frontend/src/components/chat/MemoryRecallChip.test.ts frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
git status --porcelain -- frontend/src/lib/memoryRecall.ts pkg/memory/recall.go frontend/src/views/ChatView.vue editors/vscode/webview/src/App.vue
```

期望：第一条只列这四个路径（提交后为空）；第二条只列这四个路径中被改的那些（提交后为空）；第三条应为空（本计划不改这些只读对照文件；纯基线树里它们本应干净）。

- [ ] **popover 源码锚点计数**（`activeId` 已全部退出；其余都恰好一次）：

```bash
P=frontend/src/components/chat/MemoryRecallPopover.vue
echo "activeId=$(grep -c 'activeId' "$P")"
echo "entryKey-def=$(grep -cF 'function entryKey(entry: RecalledEntry): string {' "$P")"
echo "activeKey-decl=$(grep -cF 'const activeKey = ref<string | null>(null)' "$P")"
echo "selectCitation-def=$(grep -cF 'function selectCitation(index: number): void {' "$P")"
echo "body-scroll-0=$(grep -cF 'bodyRef.value.scrollTop = 0' "$P")"
echo "src-scroll-0=$(grep -cF 'srcLinesRef.value.scrollTop = 0' "$P")"
echo "saved-scroll=$(grep -cF 'let savedListScrollTop = 0' "$P")"
echo "src-range-span=$(grep -cF 'class="memrec-src-range"' "$P")"
echo "range-label=$(grep -cF 'rangeLabel(sourceWindow.startLine, sourceWindow.endLine)' "$P")"
```

期望逐行：`activeId=0`、`entryKey-def=1`、`activeKey-decl=1`、`selectCitation-def=1`、`body-scroll-0=1`、`src-scroll-0=1`、`saved-scroll=1`、`src-range-span=1`、`range-label=1`（最后两条同时证明计划 631 的 Source 头区域原样未动）。

- [ ] **chip 源码锚点计数**：

```bash
C=frontend/src/components/chat/MemoryRecallChip.vue
echo "close-false=$(grep -cF 'close(false)' "$C")"
echo "sid-guard=$(grep -cF 'if (sid !== oldSid) {' "$C")"
```

期望：`close-false=4`（原本 3 处：`toggle`、`pointerdown`、`recalled === 0` watch，加新 watch 1 处）、`sid-guard=1`。

- [ ] **焦点测试门**（本次自跑、自己落日志、自己判退出码与汇总行）：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan615-done-test.log)
rc=$?
echo "vitest-exit=$rc"
GATE=0
[ "$rc" -eq 0 ] || { echo "GATE: focal expected exit 0"; GATE=1; }
grep -qF 'Test Files  2 passed (2)' /tmp/plan615-done-test.log || { echo "GATE: missing Test Files  2 passed (2)"; GATE=1; }
grep -qF 'Tests  25 passed (25)' /tmp/plan615-done-test.log || { echo "GATE: missing Tests  25 passed (25)"; GATE=1; }
[ "$(grep -c 'FAIL' /tmp/plan615-done-test.log)" -eq 0 ] || { echo "GATE: FAIL lines present"; GATE=1; }
echo "done-focal-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`vitest-exit=0`、`grep -F` 两条都命中（`Test Files  2 passed (2)`、`Tests  25 passed (25)` = 纯基线 chip 9 + popover 16）、`FAIL` 行数 `0`、`done-focal-gate-failed=0` 且整块退出码 `0`。

- [ ] **相邻回归门**（Web 宿主 + VS Code 宿主，各自自跑自判）：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/views/ChatView.test.ts 2>&1 | tee /tmp/plan615-done-web-reg.log)
web=$?
(cd editors/vscode/webview && pnpm exec vitest run src/App.test.ts 2>&1 | tee /tmp/plan615-done-vsc-reg.log)
vsc=$?
echo "web-exit=$web vsc-exit=$vsc"
GATE=0
[ "$web" -eq 0 ] || { echo "GATE: web expected exit 0"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan615-done-web-reg.log || { echo "GATE: web Test Files"; GATE=1; }
grep -qF 'Tests  89 passed (89)' /tmp/plan615-done-web-reg.log || { echo "GATE: web Tests"; GATE=1; }
[ "$vsc" -eq 0 ] || { echo "GATE: vsc expected exit 0"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan615-done-vsc-reg.log || { echo "GATE: vsc Test Files"; GATE=1; }
grep -qF 'Tests  49 passed (49)' /tmp/plan615-done-vsc-reg.log || { echo "GATE: vsc Tests"; GATE=1; }
echo "done-reg-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`web-exit=0`、`Tests  89 passed (89)`；`vsc-exit=0`、`Tests  49 passed (49)`；`done-reg-gate-failed=0` 且整块退出码 `0`。

- [ ] **类型检查门**（两处都要 exit 0 且无输出）：

```bash
set -o pipefail
(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)
fe=$?
(cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false)
vsc=$?
echo "fe-tsc-exit=$fe vsc-tsc-exit=$vsc"
[ "$fe" -eq 0 ] && [ "$vsc" -eq 0 ]
```

期望：`fe-tsc-exit=0 vsc-tsc-exit=0`、两条 `vue-tsc` 都无任何输出、整块退出码 `0`。

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` 摘录不符（内容漂移，而非仅行号移动），或本计划四个目标文件已有别人未提交的改动。**特别地：本计划基线是纯提交 `7d193fea` 的干净 worktree——若你的树里 `frontend/src/components/chat/MemoryRecallPopover.test.ts` 有 `import { excerptOf }`、481 行、14 个 `it(`（即带入了主检出未提交的 Excerpt 修复），停在这里报告，不要按 481/14 调整本计划任何块或期望数字。**
2. 前置计划契约缺失（本计划 Depends on none；若发现 `frontend/src/lib/memoryRecall.ts` 的 `citationsOf`/`citationSource`/`excerptOf` 签名与 `Current state` 不符，例如被别的计划改掉，立即停）。
3. 需要修改 Out of scope 文件（尤其 `pkg/memory/recall.go`、`frontend/src/lib/memoryRecall.ts`、`ChatView.vue`、`editors/vscode/webview/src/App.vue`）才能让测试通过。
4. 发现 `MemoryRecallPopover.vue` 的 Source 头区间标签已被计划 631 改过（`grep -cF 'class="memrec-src-range"'` 不为 `1`，或 `rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 不在 `:65`、`grep -cF` 不为 `1`）：**631 依赖本计划，不可能先合入**，属执行顺序异常——先报告；**不许**当「后续计划已合入」放行、不许顺手改回或适配。
5. 同一 Verify 修复一次后第二次仍失败，或红态失败不是 `Test plan` / Step 1 列出的断言关键字（附两次完整输出与 `/tmp/plan615-*.log`）。
6. 回归失败点落在非本计划改动的文件（如 `ChatView.test.ts`、`editors/vscode/webview/src/App.test.ts` 的既有用例）——原样上报，不修、不回退、不绕过。

## Maintenance notes

- 延迟/资源：新增的都是纯同步判断与 `nextTick` 回调；`watch(activeCitations, …)` 每次读数重算引用数组时只做一次越界比较，无额外请求、无定时器；`savedListScrollTop` 是模块实例级普通变量（每个浮层实例一份，`v-if="open"` 关闭即销毁重置）。
- 并发/竞态：`activeKey` 是字符串，`watch(activeKey)` 只在真正换条目时复位引用；条目刷新成同 `scope|path` 但 `id` 变了时 `citationsOf(props.recall, active)` 用新 `id` 查同一次响应的 `cited`（同源一致）；条目消失时 `watch(active, …)` 清键，避免之后「自己重开」。
- 已知取舍：`<button :key="entry.id">`（列表行的 Vue key）仍是位置 id，刷新时行会按新 key 重渲染 —— 无状态依赖其稳定（选中在 `activeKey` 上），本计划不为它改模板以免与 631 撞行；如 reviewer 认为需要，另开计划统一为 `entryKey(entry)`。
- 跨平台：纯 Vue 组件状态与 DOM `scrollTop` 赋值，无路径/平台分支；Windows/macOS/Linux 行为一致。
- 回滚：单提交回退即可，无数据/存储结构变更；后端 `rN` 契约完全未动。

## 评审记录

### 起草 dry-run 自验（作者实跑）

> **注（第 1 轮评审修订时重测）**：本节以下数字全部由修订者在**纯提交 `7d193fea`** 的隔离树上重跑得到。起草阶段的原记录读过带主检出未提交 Excerpt 修复的 `MemoryRecallPopover.test.ts`（481 行 / 14 个 `it(`），因此旧数字为 `26/21/17`，与纯提交基线不符 —— 以本节为准。

- **基线树**：修订者建 `/private/tmp/mem615-rev/pure`（`python3 /tmp/memory-plans-gen/mktree.py /tmp/mem615-rev/pure --from-tree /private/tmp/memory-plans-gen/base/w1-src --fe --vsc`），再把 `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`pkg/tui/recall_panel.go`、`pkg/tui/recall_panel_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts` 六个文件用 `git -C <主检出> show 7d193fea:<path>` 恢复成纯提交版。纯基线实测：`MemoryRecallPopover.test.ts` **453 行 / 13 个 `it(` / 无 `import { excerptOf }`**；`MemoryRecallChip.test.ts` 197 行 / 7 个 `it(`；`MemoryRecallPopover.vue` 653 行；`MemoryRecallChip.vue` 168 行。红/中/绿三份副本 `/private/tmp/mem615-rev/{red,mid,green}` 由 `cp -a pure` 得到。
- **回放**：`replay.py --list-blocks` → 10 个块（1–3 测试 EDIT、4–9 popover EDIT、10 chip EDIT），块目标全部 ⊆ 本计划 4 个 In scope 文件；在纯基线上 `--upto-block 3` → `edits=3 files=MemoryRecallChip.test.ts,MemoryRecallPopover.test.ts`，`--upto-block 9` → `edits=9 files=…MemoryRecallPopover.vue`，全量 → `edits=10 new_files=0 files=…（四个 In scope 文件）`，三次都无报错、无 Find 锚点失配（10 个 Find 在纯版文件里各精确命中 1 次）。
- **红态（`--upto-block 3`，只打测试补丁）**：`set -o pipefail; export NO_COLOR=1; (cd frontend && pnpm exec vitest run --config vitest.scratch.mts src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts)`（`--config vitest.scratch.mts` 只存在于 `/tmp` scratch 树；worktree 里执行器用仓库自己的配置）→ exit `1`、`Test Files  2 failed (2)`、**`Tests  5 failed | 20 passed (25)`**、`grep -c 'FAIL'` = `5`；失败用例名与原文关键行：
  - `MemoryRecallChip > keeps the open entry when a refresh inserts an entry ahead of it`：`AssertionError: expected 'notes/a.md' to be 'notes/b.md' // Object.is equality`；
  - `MemoryRecallChip > closes the popover and drops the old reading when the conversation changes`：`AssertionError: expected true to be false // Object.is equality`；
  - `MemoryRecallPopover > keeps the open entry and the chosen citation when a refresh renumbers the set`：`AssertionError: expected 'global-first.md' to be 'memory_summary.md' // Object.is equality`；
  - `MemoryRecallPopover > falls back to the list when a refresh drops the entry on show`：`AssertionError: expected true to be false // Object.is equality`；
  - `MemoryRecallPopover > resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation`：`AssertionError: expected 600 to be +0 // Object.is equality`。
  不是编译错误、不是 `no tests to run`（同次纯基线旧用例 7 + 13 = 20 条 PASS）。
- **绿态（全量 10 块）**：同一命令 → exit `0`、`Test Files  2 passed (2)`、**`Tests  25 passed (25)`**（chip 9 + popover 16），`grep -c 'FAIL'` = `0`；中间态（只回放到 Step 2 的 9 块，chip 仍基线）实跑：popover `Test Files  1 passed (1)` / `Tests  16 passed (16)`（13 旧 + 3 新）、chip `Test Files  1 failed (1)` / `Tests  1 failed | 8 passed (9)`（仅 `closes the popover and drops the old reading when the conversation changes` 红，与 Step 2 的预期一致）；相邻只读回归：`editors`/`frontend` 两处 `--config vitest.scratch.mts` → ChatView `Test Files  1 passed (1)`、`Tests  89 passed (89)`；App.test.ts `Test Files  1 passed (1)`、`Tests  49 passed (49)`。
- **类型检查**：scratch 树的 `ai-elements-vue` 副本没有 `node_modules`，直接跑 `pnpm exec vue-tsc --noEmit --incremental false` 会报 666 条与本次改动无关的环境错误（全在 `ai-elements-vue/**` 与既有 `frontend/src/**` 文件上，**落在本计划四个文件上的 0 条**：`grep 'error TS' | grep -cE 'MemoryRecall(Popover|Chip)\.(vue|test\.ts)'` = `0`）。用只在 `/tmp` 树存的临时 tsconfig（`extends ./tsconfig.json`，把 `@repo/elements`、`@repo/shadcn-vue` 指回已安装依赖的主检出 `ai-elements-vue` 路径）分别跑两处：frontend 侧 `include` 只留本计划四个文件 → `pnpm exec vue-tsc --noEmit --incremental false -p tsconfig.rev615.json` **exit 0、0 条 error**；`editors/vscode/webview` 侧（`@/*` 仍指 scratch 的 `frontend/src`，因此同时检查了改后的共享 `MemoryRecallPopover.vue`/`MemoryRecallChip.vue`）→ **exit 0、0 条 error**。主检出（完整 `node_modules`）上 `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` 为 exit 0、无输出。因此执行器必须在真正 worktree 里照抄 `## Done criteria` 的类型检查门并看到 `fe-tsc-exit=0 vsc-tsc-exit=0` 且无输出。
- **反证（mutation）**：在纯基线绿态副本上做四次（每次单独 `cp -a` 一份再改），每次改完重跑两个焦点测试文件：
  - ① `MemoryRecallPopover.vue` 的 `entryKey` 把 `return \`${entry.scope}|${entry.path}\`` 改成 `return entry.id` → `Tests  2 failed | 23 passed (25)`，红的正是 `keeps the open entry when a refresh inserts an entry ahead of it`（chip）与 `keeps the open entry and the chosen citation when a refresh renumbers the set`（popover）；
  - ② `MemoryRecallChip.vue` 新 watch 里 `if (sid !== oldSid) {` 改成 `if (false) {` → `Tests  1 failed | 24 passed (25)`，红的是 `closes the popover and drops the old reading when the conversation changes`；
  - ③ 把 `MemoryRecallChip.vue` 新 watch 里的 `if (sid !== oldSid) { close(false); recall.value = null }` 整段删掉 → `Tests  1 failed | 24 passed (25)`，红的是同一条；
  - ④ 把 `openEntry` 里 `void nextTick(() => { if (bodyRef.value) bodyRef.value.scrollTop = 0 })` 整段删掉 → `Tests  1 failed | 24 passed (25)`，红的是 `resets the list scroll on opening a file, restores it on Back, and puts the source at its head per citation`（`AssertionError: expected 600 to be +0 // Object.is equality`）。
  每次都在未改动的绿态副本上复跑得到 `Tests  25 passed (25)` 作为对照。
- **测试片段三问自检**：① helper 签名实读：chip 侧 `chip(props)` 与 `recall(counts)` 见 `MemoryRecallChip.test.ts:31-54`，`chatSessionMemories(sessionId: string)` 返回 `MemoryRecall`（`api.ts:3553`），`RecalledEntry` 字段按 `api.ts:259-269` 构造并用 `MemoryRecall['recalled'][number]` 类型别名避免新增 import；popover 侧 `panel(data, props)` 与 `summary()`/`note()`/`summaryCitation()`/`lostCitation()`/`recall()` 见 `MemoryRecallPopover.test.ts:26-105`（纯基线行号），`CitationRecord` 已在文件 import；`nextTick` 由 Step 1 第 2 块加入。② 触发前置：chip 侧第一读 `mockResolvedValueOnce`、第二/三读 `mockImplementationOnce` 挂起由测试手动 resolve，复刻 `toggle()` 打开用旧 `recall` 渲染再 `load()` 的时序；切会话用例 `setProps({ sessionId: 's2' })` 后**不 flush** 直接断言浮层已关（watch 是 pre-flush，`setProps` 自身 `await nextTick` 已让它跑过）。③ mock 不顶掉被测对象：只 mock `forebrainApi.chatSessionMemories`，chip/popover 与 `fetch` 无关；popover 侧直接 `setProps({ recall })` 驱动刷新；`document.body` 挂载 + `enableAutoUnmount(afterEach)` 保证 `document.activeElement` 与 `pointerdown` 监听清理；`scrollTop` 在 jsdom 是可存储属性（实跑确认赋值后读回原值），断言的是我们赋的 `0`/`600` 而不是布局。
- **未跑/无法在此环境跑**：真实浏览器/VS Code webview 的滚动与焦点端到端；全仓 `pnpm test` 全量（只跑本计划两个测试文件与两个相邻回归文件）；Windows 真机（纯前端状态逻辑，无平台分支）；Go 侧无改动，未跑 Go 测试。

（后续冷读评审记录由 reviewer/advisor 追加）

### 修订记录（第 1 轮评审后）

第 1 轮独立冷读评审给出 4 条 finding（主控逐条核实成立），本计划已全部修净并全计划同步。**基线统一钉死为纯提交 `7d193fea`**：所有数字、摘录、行号、`it(` 计数与期望输出都改成纯基线实测值，`Depends on` 仍为 `none`，In scope 仍为那 4 个文件，回放块仍是同一批 10 块（`K_total=10`、`K_red=3`）。

**CR615-01（MAJOR，基线自相矛盾）** 原计划把 `Current state`/Step 0 的测试文件写成 481 行 / 14 个 `it(` / 带 `import { excerptOf }`——那是主检出工作区里上一轮未提交 Excerpt 修复的样子，纯提交 `7d193fea` 的 worktree 里是 453 行 / 13 个 `it(` / 无该 import，Step 0 会实测 `13` 而期望 `14` 立刻 STOP。修法：
- Drift check 首条改为「本计划基线 = 纯提交 `7d193fea` 的干净 worktree」，并写死反向判定：树里出现 `import { excerptOf }` / 481 行 / 14 个 `it(` → 非本计划基线 → STOP 1（STOP 1 正文同步）。
- `Current state` 的 `MemoryRecallPopover.test.ts` 一节改成纯基线：**453 行、13 个 `it(`**，导入清单去掉 `excerptOf` 那行（`:1-10`），`enableAutoUnmount(afterEach)` 在 `:24`，夹具 `:26-105`，结尾锚点说明改为「现有 13 个用例」。
- Step 0 换成带期望表格的核对块，`grep -c "^  it("` 期望 `…Popover.test.ts:13` / `…Chip.test.ts:7`，新增 `wc -l` = `453`/`197` 与 `grep -cF "import { excerptOf }"` = `0` 两条纯基线断言。
- 红/绿数字按纯基线重测：红态 `Test Files  2 failed (2)` / **`Tests  5 failed | 20 passed (25)`**（失败仍是那 5 条，断言原文未变；纯基线旧用例 7 + 13 = 20 PASS）；Step 2 中间态 popover **`Tests  16 passed (16)`**、chip **`Tests  1 failed | 8 passed (9)`**；全绿 **`Tests  25 passed (25)`**（chip 9 + popover 16）。原 `26/21/17` 在全文（Commands 表、Step 1/2/3 Verify、Done criteria、评审记录）已全部替换。
- 10 个回放块在纯基线文件上全量回放成功：`--upto-block 3` → `edits=3`（两测试文件）、`--upto-block 9` → `edits=9`（加 popover）、全量 → `edits=10 new_files=0`（四个 In scope 文件），10 个 `Find` 各精确命中 1 次。

**CR615-02（MAJOR，Verify bash 块不可照抄）** 原 Verify 块在同一 shell 里连写 `cd frontend && … | tee`：缺 `set -o pipefail`（`tee` 让 `$?` 恒 0，红态判据假绿）、`cd frontend` 二次执行报 `No such file or directory`（chip/回归/vue-tsc 根本没跑，grep 读到旧日志）、缺 `NO_COLOR=1`（汇总行带 ANSI，`grep -qF` 匹配不到）。修法：Step 1/2/3 的 Verify 与 `Commands you will need` 代码块，以及 Done 的测试门，全部改成
- 首行 `set -o pipefail` + `export NO_COLOR=1`；
- 每条跨目录命令用子 shell 包裹 `(cd frontend && pnpm exec vitest run … 2>&1 | tee /tmp/plan615-*.log)`，整块 shell 的 cwd 始终是 worktree 根（后续 `cd editors/vscode/webview` 可达）；
- 显式捕获退出码并断言方向：红态 `[ "$rc" -ne 0 ]`、绿态 `[ "$..." -eq 0 ]`，再 `grep -qF` 固定串核对 `Test Files`/`Tests` 行，最后 `echo "…-gate-failed=$GATE"` + `[ "$GATE" -eq 0 ]` 让整块退出码可判（不用 `exit 1`，避免关掉执行器终端）；
- `Commands you will need` 表格里的裸 `| tee` 单元格改成指向对应 Verify 块的形式，不再出现无 `pipefail` 的裸管道。
- 执行器命令保持工作树原生 `pnpm exec vitest run <file>`；`--config vitest.scratch.mts` 只说清是作者/评审在 `/tmp` 树用的（明确写「执行器不要加」）。

**CR615-03（MAJOR，Done criteria 不可机器执行）** 原 Done 用字面 `…` 当文件路径（照抄报 `No such file or directory`）、测试命令不落日志却 grep 上一步旧日志、汇总串没 `NO_COLOR=1` 匹配不上。修法：Done 改成 6 条自包含门 —— ①改动范围三条带完整路径的 `git status`/`git diff --name-only`；②③源码锚点用块内自定变量 `P`/`C` 输出 `activeId=0`/`entryKey-def=1`/…/`close-false=4`/`sid-guard=1`；④焦点测试门自己 `NO_COLOR=1` 跑并落 `/tmp/plan615-done-test.log`、判 `vitest-exit=0` + `grep -qF 'Test Files  2 passed (2)'` + `grep -qF 'Tests  25 passed (25)'` + `FAIL` 行数 0；⑤回归门自跑 ChatView（`Tests  89 passed (89)`）与 App（`Tests  49 passed (49)`）、各自独立日志；⑥类型检查门两处 `vue-tsc` 都判 exit 0。全文再无依赖其它步骤日志的 grep。

**CR615-04（MINOR，Drift 第 14 行与 STOP 4 矛盾）** 原 Drift 说「631 改动属预期放行」，但 631 的 `depends_nums` 是 `[615, 629]`（依赖本计划，不可能先合入）。修法：删掉那句放行，改为「631 依赖本计划；若发现 `memrec-src-range`/`rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 已被改动 → 执行顺序异常 → STOP 4」；Step 0 的对应检查失败也改成指向 STOP 4（原指向 STOP 1），STOP 4 正文同步收紧（不许当「后续计划已合入」放行）。

**修订后实跑（全部在第 1 轮修订者新建的 `/tmp` 纯基线树上，不碰主检出）**：

- 纯基线树 `/private/tmp/mem615-rev/pure`（`mktree.py --from-tree …/base/w1-src --fe --vsc` + 六个文件 `git show 7d193fea:` 覆写）；红/中/绿副本 `red`/`mid`/`green`。
- Step 0 核对块逐条实跑：六个 `1`、`192:import { computed, ref, watch } from 'vue'`、`136:watch(() => props.sessionId, () => {`、`…Popover.test.ts:13`/`…Chip.test.ts:7`、`453`/`197`、`excerptOf` = `0`、`65:                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)`。
- Step 1 Verify 块照抄执行（仅把 `pnpm exec vitest run` 换成树内可跑的 `pnpm exec vitest run --config vitest.scratch.mts`）→ `vitest-exit=1`、`Test Files  2 failed (2)`、`Tests  5 failed | 20 passed (25)`、`FAIL` 行 5、`step1-gate-failed=0`、整块退出码 0。
- Step 2 Verify 块照抄 → `popover-exit=0 chip-exit=1`、popover `Test Files  1 passed (1)` / `Tests  16 passed (16)`、chip `Test Files  1 failed (1)` / `Tests  1 failed | 8 passed (9)` 且红的那条名字命中、`step2-gate-failed=0`、整块退出码 0。
- Step 3 Verify 块照抄 → 焦点 `Tests  25 passed (25)`、`FAIL` 行 0；ChatView `Tests  89 passed (89)`；App `Tests  49 passed (49)`；两块 vitest 门 `focal=0 web=0 vsc=0`。两条 `vue-tsc` 在 scratch 树里因环境（`ai-elements-vue` 副本缺 `node_modules`，666 条无关 error，本计划四文件 0 条）拿不到 exit 0，改用临时 tsconfig 把 `@repo/*` 指回主检出后 exit 0 / 0 error（如实记录，未跑成的一律不写成 PASS）；`step3-gate-failed` 里两条 tsc 门因此在本环境为 1，执行器必须在完整 worktree 里跑到 0。
- Done criteria 六个命令块逐条照抄实跑（vitest 同样换成 scratch 配置）：`activeId=0`、`entryKey-def=1`、`activeKey-decl=1`、`selectCitation-def=1`、`body-scroll-0=1`、`src-scroll-0=1`、`saved-scroll=1`、`src-range-span=1`、`range-label=1`、`close-false=4`、`sid-guard=1`；焦点门 `vitest-exit=0`/`done-focal-gate-failed=0`；回归门 `web-exit=0 vsc-exit=0`/`done-reg-gate-failed=0`。类型检查门的 scratch 侧结果同上（scoped tsconfig 两处 exit 0）。
- mutation 四组见上节（`2 failed | 23 passed (25)`、`1 failed | 24 passed (25)` ×3，红的都是预期那一条/那两条）；每次都另起一份未经改动的 `cp -a` 副本复跑 `Tests  25 passed (25)` 作对照。
- 临时树 `/private/tmp/mem615-rev`（含 `pure`/`red`/`mid`/`green`/`mut1..4` 与日志）在回报前已整体删除；本计划文件之外没有任何源码/测试/其它计划/README 改动。

（主控/评审闭环结论追加于此行下方）

### 第 1 轮评审结论与闭环（独立冷读评审 → 修订 → 闭环复核）

- **第 1 轮冷读评审**：`VERDICT: REVISE`（CR615-01 MAJOR：基线数字按主树未提交 Excerpt 修复写，纯 `7d193fea` worktree 会 Step 0 误触 STOP 1 且计数差 1；CR615-02 MAJOR：Verify 同块多次 `cd`、无 `pipefail`/`NO_COLOR`；CR615-03 MAJOR：Done 字面 `…` 路径、旧日志依赖、缺 NO_COLOR；CR615-04 MINOR：drift 第 14 行 631 例外与 STOP 4 矛盾）。
- **修订**：整份计划钉死纯 `7d193fea` 基线（Popover.test.ts 453 行/13 个 `it(`/无 `excerptOf`；红 `5 failed | 20 passed (25)`、Step 2 中间态 popover `16 passed`/chip `1 failed | 8 passed (9)`、全绿 `25 passed (25)`）；Verify 块改 `set -o pipefail` + `NO_COLOR=1` + 子 shell `cd` + `rc` 门；Done 改 6 条自包含门（无 `…` 路径、本次日志）；删 631 放行例外统一 STOP 4。
- **闭环复核（新独立评审员）**：`VERDICT: APPROVE`，**CR615-01–04 全部 CLOSED**。实跑证据：纯基线（`git archive 7d193fea`）四文件 653/168/453/197 行、`it(` 13/7、`excerptOf`=0；10 块 `--upto-block 3` 红 `5 failed | 20 passed (25)`、`--upto-block 9` 中间态 popover `16 passed (16)` + chip `1 failed | 8 passed (9)`、全量 `25 passed (25)`；Step 1/2/3 Verify 块逐字实跑（换 scratch config）`step1-gate-failed=0`、`step2-gate-failed=0`、`focal=0 web=0 vsc=0`；Done 六门逐条实跑（`activeId=0`、`entryKey-def=1`、`activeKey-decl=1`、`selectCitation-def=1`、`body-scroll-0=1`、`src-scroll-0=1`、`saved-scroll=1`、`src-range-span=1`、`range-label=1`、`close-false=4`、`sid-guard=1`；焦点/回归门 `done-focal-gate-failed=0`、`done-reg-gate-failed=0`）；2 组 mutation（`entryKey→entry.id` 2 failed；chip `if (sid !== oldSid)`→`if (false)` 1 failed）；`vue-tsc` scratch 树 381 条环境错 0 条落在四文件（执行器真 worktree 须 `fe-tsc-exit=0 vsc-tsc-exit=0`）。
- **闭环新增 MINOR（CR615-05/06/07，文档级，已全部顺手修净）**：CR615-05 删两处残留的「主检出 `memoryRecall.ts` 未提交修复」旧基线措辞（Done 改动范围期望改「第三条应为空」；STOP 6 删该子句）；CR615-06 在 `## Commands you will need` 补 worktree 侧 `node_modules` 软链准备片段（`frontend`、`editors/vscode/webview`、`ai-elements-vue/packages/{elements,shadcn-vue}`，不写死 `/Users/...`）；CR615-07 五处 `62-67` 校正为 `62-68`（`rangeLabel(...)` 在 `:65` 的判据不变）。
- **评审轮次**：full round = 1（第 1 轮 REVISE），闭环复核 1 次（不计新 full round），最终 `APPROVE`。未跑项：真实 worktree 完整 node_modules 的 `vue-tsc` 绿态（评审隔离树环境缺依赖；实跑 0 条落在四文件）、`git` 相关判定在无 `.git` 树中仅文本核对（路径与范围已逐条核）、全量 `pnpm test`、Windows 真机。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。`vitest` 三文件 115 passed（chip 9 + popover 17 + ChatView 89）、webview `App.test.ts` 49 passed、两处 `vue-tsc` 干净；11 条源码锚点全中（`activeId` = 0、`entryKey` / `activeKey` / `selectCitation` 各 1、三处滚动复位各 1、`memrec-src-range` 与 `rangeLabel(...)` 各 1 证明 631 区域未动）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-615-recall-popover-key`，提交 `686135a2`（`fix(chat): keep the recall popover on its entry, its session and its scroll`）。
- **收口**：ff-only 落 dev `686135a2`（未 push）；worktree/分支已删。
- **基线裁决**：计划写「树里出现 `import { excerptOf }` / 481 行 / 14 个 `it(` → STOP 1」，而该 excerpt 修复早以 `d8c3e842` 合入 dev 成为基线；reviewer 干跑 10 个 EDIT 块逐字命中后按基线更新判行，唯一被改写的数字是 popover 基线 13→14（焦点门期望 `Tests 26 passed (26)`），其余 STOP 照旧。
