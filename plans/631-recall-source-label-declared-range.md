# Plan 631: 统一 TUI 与 Web/VS Code Source 头部区间标签为引用声明区间（F42）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 主控文档级修订 → focused 闭环评审 APPROVE；CR631-01..03 全部 CLOSED)

> **Executor instructions**: 按 `## Steps` 顺序执行，每步跑完 Verify 命令并确认输出符合期望后才进下一步。触发
> `STOP conditions` 中任一条立刻停下并附完整输出报告，不要即兴发挥、不要顺手改相邻文件、不要为了让测试变绿去改
> `Out of scope` 的文件。**不要改 `plans/README.md` 与本计划文件**（由 reviewer 维护状态）。
> 本计划只改四个文件，改动是「展示层的区间标签取哪个字段」一件事，不含后端语义、不含文案 key、不含样式。
>
> **Drift check (run first)**:
> - 本计划 `Depends on` **plans/615** 与 **plans/629**（两份均已 APPROVE，其最终块已在基线里）。因此你的树里
>   `frontend/src/components/chat/MemoryRecallPopover.vue` 带 615 的 `entryKey`/`activeKey`/`selectCitation`/
>   `bodyRef`/`srcLinesRef`，`pkg/tui/recall_panel.go` 带 625/629 的 `buildRecallSource(b *panelBuilder, entry
>   memory.RecalledEntry, record memory.CitationRecord, width, scroll int)` 与 `readMemoryRecall` 等；这些都是**预期状态**，
>   不是漂移。**不要**把它们当成本计划之前的历史版本去「恢复」。
> - `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts`：执行开始时**必须无输出**（四个文件在基线里干净）；有输出先报告，不要覆盖别人的编辑。
> - 对照 `## Current state` 的逐段摘录（锚点是 `func 签名` 与逐字代码行，`file:line` 只作参考）：`pkg/tui/recall_panel.go` 的 `func buildRecallSource(` 里的
>   `if record.Available && record.Window != nil {` 分支与 `func recallCitationRow(` 里的 `recallRangeLabel(record.LineStart, record.LineEnd)`；
>   `MemoryRecallPopover.vue` 的 `memrec-src-head` 三行与 `const sourceWindow = computed(`；测试文件的
>   `func TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures(` 末尾三行。**内容摘录对不上 → STOP 1**（行号移动不算）。
> - `MemoryRecallPopover.test.ts` 里的 `import { excerptOf } from '@/lib/memoryRecall'` 与 `excerptOf({…})` 用例属于 586
>   与已随 `d8c3e842`（chore: land the recall excerpt fix…）落 dev 的「Recall 未引用 Excerpt 单行改多行」修复，
>   **已在基线里、是预期状态，不是漂移**（`## Current state` 的摘录即含它）；**不要**据此触发 STOP 1，也不要据此改任何
>   Find 块或期望数字。`MemoryRecallPopover.vue` 的 `excerptOf(active)` 调用属 586 既有代码，正常存在。
> - 兄弟计划 **615** 的 drift check 里点名过「631 负责 Source 头区间标签」，所以 Source 头区域若已被改动到
>   `grep -cF 'class="memrec-src-range"'` 不为 `1`，也是 **STOP 1**（本计划的前提就是它还是基线那一版）。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（只改两处「Source 头部区间标签取哪个字段」与对应断言；不动后端 `citationWindow` 语义、JSON 形状、i18n key、样式与 615/629 的既有契约；回滚 = 回退本次提交）
- **Depends on**: `plans/615-memory-recall-popover-key-scroll.md`、`plans/629-tui-recall-async-state-and-resize.md`
- **Category**: bug（发现编号 **F42**）
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 = `w1-src` + 617 + 625 最终块 + 615 的 10 块 + 629 的 18 块）

## Owner decisions（本批已定死的契约，执行器照做，不要另选方案）

1. **Source 头部的区间标签 = 引用声明区间**，两端一致：
   - TUI（`pkg/tui/recall_panel.go` 的 `buildRecallSource`）：取 `record`（`memory.CitationRecord`）的 `LineStart`/`LineEnd`，
     即 `if label := recallRangeLabel(record.LineStart, record.LineEnd); label != "" { head += panelGlyphStyle.Render("  " + label) }`。
     **删掉**原来的 `record.Available && record.Window != nil` 分支（那支读的是 `record.Window.StartLine/EndLine`）。
   - Web / VS Code（`frontend/src/components/chat/MemoryRecallPopover.vue`）：新增 computed
     `sourceRange`（读 `activeRecord.value.lineStart/lineEnd`），模板的
     `data-testid="memory-recall-source-range"` span 改为渲染 `rangeLabel(sourceRange.start, sourceRange.end)`，
     条件由 `v-if="sourceWindow"` 改为 `v-if="sourceRange"`。
   - 同一个引用在**同一屏**上必须只出现一个区间：Source 头部与它下面的引用卡（TUI `recallCitationRow`、
     Web `:100` 的 `rangeLabel(record.lineStart, record.lineEnd)`）写同一个声明区间。
2. **可见窗口交集只决定「画什么、高亮什么、能不能滚」**，不许再参与「这个引用声明了哪几行」：
   - 后端 `pkg/memory/recall.go` 的 `citationWindow`（`Window.StartLine/EndLine/Lines` 是被引用区间与该条目快照行集的交集）
     **语义、字段、JSON 形状一字不改**；
   - 前端 `frontend/src/lib/memoryRecall.ts` 的 `citationSource`（返回 `{ lines, startLine, endLine }`，`lines` 带 `hit`、
     `startLine/endLine` 来自 `citation.window`）**一字不改**；
   - TUI 的 `cited := line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine`（高亮）、
     `recallSourceLines`（`Window ± 2` 的上下文行）、`b.side.focusStart/focusEnd`（滚动焦点）、`↑/↓ scroll` 提示（`records[cursor].Window != nil`）
     **全部保持读 `Window`**；
   - Web 的 `sourceWindow.lines`（含 `data-hit`）与 `data-line` 行集合**保持来自 `citationSource`**。
3. **文案逐字定稿（不新增 key、不用中点 `·`、不暴露字段名）**：
   - TUI：`recallRangeLabel` 现行输出，单行 = `line 2`，区间 = `lines 10-14`，头部两个空格分隔 → 整行读作
     `Source  lines 10-14`（无可用区间时整行只有 `Source`）。**不加新文案**。
   - Web / VS Code：沿用现有 i18n key `chat.memoryRecallLines`（en `lines {start}-{end}` / zh `第 {start}-{end} 行`）与
     `chat.memoryRecallLine`（en `line {n}` / zh `第 {n} 行`），也就是引用卡已在用的那两条。**`frontend/src/locales/index.ts` 不动**。
4. **没有可用声明区间时不写区间**（不拿窗口顶替，否则又把交集写成了「引用声明」）：TUI 靠 `recallRangeLabel` 对
   `start < 1 || end < 1` 返回空串；Web 靠 `sourceRange` 同时要求 `sourceWindow.value` 与 `hasRange(activeRecord.value)`。
   未定位的引用（`available: false`、无 `window`）因此**仍然**没有 `memory-recall-source-range` 元素（615 的既有断言保持，
   TUI 仍只写 `Source`，正文仍是 `Location not recorded. No highlight available.`）。
5. **不改**：`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`frontend/src/lib/memoryRecall.ts`、
   `frontend/src/components/chat/MemoryRecallChip.vue`、其它 chat 组件、i18n、样式；615 的稳定选中键与滚动复位语义；
   629 的 TUI 异步读 / resize / 页脚计数语义。

## Why this matters

模型引用一段记忆时说的是「我用的在第 10-14 行」。可这条记忆这次会话只被看到 12-14 行时，后端 `citationWindow` 会把
声明区间和快照求交，而两端的 Source 头部恰恰拿了**交集**去写标签：于是 TUI 一屏里同一行写着 `Cited  lines 10-14` 和
`Source  lines 12-14`，Web/VS Code 浮层里头部写 `lines 12-14`、下面引用卡写 `lines 10-14`。读者无法判断这条引用到底
指名了哪几行，会照着被悄悄收窄的范围去核对原文（甚至去判断「模型是不是编了行号」）。修好后两端一屏只有一个区间，
且它是引用自己声明的那个；哪些行高亮、上下文画到哪，仍由交集与快照决定，所以不会多画一行模型没看到的内容。

## Root cause and evidence

发现编号 **F42**（两端同源：Source 头部标签取的是可见窗口交集而非引用的声明区间），作者已在基线树复现两端。

### 因果链

1. **触发**：一次引用声明了比快照更宽（或与快照错位）的行区间。真实路径两处：
   (a) 模型 `memory_read` 的行区间与条目快照里实际存在/记录的行不一致（例如模型说 10-14，快照只记了 12-14）；
   (b) 615 已有的「合并快照」形状：快照行号不连续（`75,76,79..85,121`），引用区间 80-84 落在 79-85。
2. **中间函数 1（后端交集）**：`pkg/memory/recall.go:1208-1229` `func citationWindow(entry RecalledEntry, lineStart, lineEnd int) (*CitationWindow, bool, string)`：
   `:1215-1217` `first, last, _ := snapshotBounds(entry.Snapshot)` → `from, to := max(lineStart, first), min(lineEnd, last)` →
   `window := &CitationWindow{StartLine: from, EndLine: to}`，随后 `:1226-1227` 把 `StartLine/EndLine` 收紧到实际存在的
   首行/末行（`window.StartLine = window.Lines[0].Number`）。记录里因此同时有两个区间：`LineStart/LineEnd`（声明，
   `:1182-1183` 由 `seed.lineStart/lineEnd` 写入）与 `Window.StartLine/EndLine`（交集）。
3. **中间函数 2（TUI 头部取错字段）**：基线 `pkg/tui/recall_panel.go:873-883`（`func buildRecallSource` 内）：
   ```
   head := panelAccentStyle.Render("Source")
   label := ""
   if record.Available && record.Window != nil {
       label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)
   } else {
       label = recallRangeLabel(record.LineStart, record.LineEnd)
   }
   if label != "" { head += panelGlyphStyle.Render("  " + label) }
   ```
   同一份 `record` 在 `func recallCitationRow`（`:749`）用的是 `recallRangeLabel(record.LineStart, record.LineEnd)`。
4. **中间函数 3（Web/VS Code 头部取错字段）**：`frontend/src/components/chat/MemoryRecallPopover.vue:62-67` 的
   `memrec-src-head` 里写的是 `rangeLabel(sourceWindow.startLine, sourceWindow.endLine)`，而
   `const sourceWindow = computed(() => active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null)`
   （`:264-266`）返回的 `startLine/endLine` 来自 `frontend/src/lib/memoryRecall.ts:48-67` 的
   `citationSource`：`const startLine = hasCitationRange(citation) ? window.startLine : window.lines[0]!.number`
   —— 即 `record.window`（交集）。同一屏 `:100` 的引用卡写的是 `rangeLabel(record.lineStart, record.lineEnd)`（声明）。
5. **症状（两端复现原文，作者在 `/private/tmp/p631` 基线树实跑）**：
   - **TUI 探针**（临时测试用 `recallPanelFor` + `recallPanelLayout(..., 120)` 画一条 `LineStart: 10, LineEnd: 14,
     Window: {StartLine: 12, EndLine: 14, Lines: snapshot[11:14]}` 的引用，`recallPlainLines` 输出，`PROBE|…|` 为原样打印）：
     ```
     PROBE|  Cited                                                        Source  lines 12-14|
     PROBE|> 17:10  main  lines 10-14                                     10  line 10 body|
     ```
     同一屏：头部 `Source  lines 12-14`，紧邻的引用行 `lines 10-14`（`17:10` 是本地时区下的时钟，与缺陷无关）。
   - **Web/VS Code 探针**（vitest 探针挂载同一组件，引用 `lineStart: 10, lineEnd: 14`、`window: {startLine: 12,
     endLine: 14, lines: [12,13,14]}`，快照 4..18）：
     ```
     PROBE source-range= "lines 12-14"
     PROBE citation= "lines 10-1417:10mainthe cited rule"
     PROBE lines= ["10:false","11:false","12:true","13:true","14:true","15:false","16:false"]
     ```
     头部 `lines 12-14` vs 引用卡 `lines 10-14`；`data-line`/`data-hit` 证明交集仍决定画哪些行（10..16）与高亮（12-14）。
6. **排除的其它解释**：
   - 不是后端 `citationWindow` 算错：交集本身是对的（只高亮会话真的给模型看过的行），缺陷在「头部把它当成了引用声明的区间」；
   - 不是 `rangeLabel`/`recallRangeLabel` 文案错：两端同一个区间在两个位置写法一致（`lines A-B`），差别只在传进去的字段；
   - 不是 615 的 `citationSource` 拟合问题：它按后端形状算出交集是设计（`:296-299` 的注释就写着 window 是交集），
     缺陷在消费端取了它的 `startLine/endLine`；
   - 不是「未定位引用」分支：`available: false` 时两端都已经走另一条分支（TUI 探针输出 `Source  lines 12-18` 与
     `Location not recorded. No highlight available.`，Web 不出区间元素），那条行为属**保留**。

## Current state

以下均为基线树实读（四个文件）。

### `pkg/tui/recall_panel.go`（1012 行；只改 `buildRecallSource` 的头部标签）

- `buildRecallSource`（`:861` 起）签名与头部（`:873-887`，**本计划的 EDIT 目标**）：

```go
func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, width, scroll int) {
	...
	head := panelAccentStyle.Render("Source")
	label := ""
	if record.Available && record.Window != nil {
		label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)
	} else {
		label = recallRangeLabel(record.LineStart, record.LineEnd)
	}
	if label != "" {
		head += panelGlyphStyle.Render("  " + label)
	}
	prelaid(panelIndent, head)
	if !record.Available || record.Window == nil {
		plain(panelIndent, "Location not recorded. No highlight available.", &panelHintStyle)
		return
	}
```

- 同一函数里**保持不动**的窗口语义：`cited := line.Number >= record.Window.StartLine && line.Number <= record.Window.EndLine`（`:909`，高亮）、
  `b.side.focusStart/focusEnd`（`:923-928`，滚动焦点）。
- `func recallSourceLines(entry memory.RecalledEntry, record memory.CitationRecord) []memory.RecallSnapshotLine`（`:937-954`）：
  `from, to := record.Window.StartLine-2, record.Window.EndLine+2`，快照里取该区间，空则回退 `record.Window.Lines`。**不动**。
- `func recallRangeLabel(start, end int) string`（`:958-966`）：`start < 1 || end < 1` → `""`；相等 → `"line N"`；否则
  `"lines A-B"`。**不动**（决策 3 的文案就是它）。
- `func recallCitationRow(recall *memory.MemoryRecall, record memory.CitationRecord, active bool) string`（`:741-757`）：
  `if label := recallRangeLabel(record.LineStart, record.LineEnd); label != "" { parts = append(parts, label) }`。**不动**
  （本计划要把头部对齐到它）。
- 详情面板里 `↑/↓ scroll` 提示的判据（`:697`）：`if records[cursor].Available && records[cursor].Window != nil`。**不动**。
- 数据来源：`pkg/tui/recall_panel.go:400/408-411` 的 `readMemoryRecall(source, sessionID)` 走 `source.MemoryRecall(ctx, sessionID)`
  （`pkg/tui/chat_slash.go:1433`），即**进程内**采集器的输出，`Window != nil` 时 `LineStart/LineEnd` 必然有效
  （`citationWindow` 对 `lineStart < 1` 直接回 `unavailable`），所以删掉旧分支不会丢任何可达状态的信息。

### `pkg/tui/recall_panel_test.go`（1944 行，33 个 `^func Test`，全部 `TestMemoryRecall*`）

- 夹具 `recallTestFixture()`（`:31-101`）：4 条召回（r1..r4），3 条引用；`r1` 两条（`LineStart: 2/3`，各自 `Window` 与其声明**相同**），
  `r3` 一条 `Available: false`、`LineStart: 12, LineEnd: 18`、无 `Window`（不可定位的引用）。
- 现成 helper：`recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel`（`:105-109`）、
  `recallPanelLayout(t *testing.T, panel *uiPanel, width int) panelLayout`（`:113-117`）、
  `recallPlainLines(layout panelLayout) []string`（`:121-127`，`stripANSI` 去色）、
  `lineWith(lines []string, want string) string`（`:140-147`，第一条含 `want` 的纯文本行）、
  `recallLongSourceFixture(lines, citedFrom, citedTo int) *memory.MemoryRecall`（`:1061-1086`）、
  `useANSI256ColorProfile(t)`（样式断言前先开彩色，既有用例 `:486` 就用它）。
- 高亮断言写法（既有 `TestMemoryRecallPanelDetailHighlightsCitedRange`，`:523-525`）：
  `require.Contains(t, cited, panelTitleStyle.Render("2  - Every inbound webhook handler checks the tenant-scoped dedupe table."))`
  与 `require.Contains(t, plain, panelGlyphStyle.Render("3")+"  - Retry policy: 3 attempts with exponential backoff.")`
  —— 被引行是 `panelTitleStyle`，非引行是 `panelGlyphStyle.Render(<number>) + "  " + <text>`。
- 不可定位引用的既有断言（`TestMemoryRecallPanelDetailUnavailableRangeIsHonest`，`:533-542`）：
  `require.Contains(t, lineWith(lines, "Location not recorded"), "Location not recorded. No highlight available.")`；
  它**没有**断言头部标签（本计划补一条守卫）。
- **本计划追加测试的 Find 锚点**（文件末尾最后一个函数的结尾三行，全文唯一）：

```go
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry while this conversation has no figures")
}
```

### `frontend/src/components/chat/MemoryRecallPopover.vue`（695 行；只改 Source 头的 span 与新增一个 computed）

- Source 头部（`:62-67`，**本计划的 EDIT 目标**）：

```vue
            <div class="memrec-src-head">
              <span>{{ t('chat.memoryRecallSource') }}</span>
              <span v-if="sourceWindow" class="memrec-src-range" data-testid="memory-recall-source-range">{{
                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)
              }}</span>
            </div>
```

- 同一屏引用卡的区间（`:100`，**不动**）：`<span v-if="hasRange(record)">{{ rangeLabel(record.lineStart, record.lineEnd) }}</span>`。
- 脚本里的窗口与记录（`:261-266`，**本计划的 EDIT 目标就在 `sourceWindow` 之后**）：

```ts
const activeCitations = computed<CitationRecord[]>(() => (active.value ? citationsOf(props.recall, active.value) : []))
const activeCitation = ref(0)
const activeRecord = computed<CitationRecord | null>(() => activeCitations.value[activeCitation.value] ?? null)
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)
```

- 脚本末尾的两个本地包装（`:360-368`，**不动**，新 computed 会用到它们；函数声明会提升）：

```ts
function hasRange(record: CitationRecord): boolean {
  return hasCitationRange(record)
}

function rangeLabel(start: number, end: number): string {
  return start === end
    ? t('chat.memoryRecallLine', { n: start })
    : t('chat.memoryRecallLines', { start, end })
}
```

- `CitationRecord` 形状实读（`frontend/src/lib/api.ts:287-302`）：`{ recalledId: string; path: string; lineStart: number;
  lineEnd: number; note: string; at: string; sessionId: string; agent: 'main' | 'subagent'; window?: CitationWindow;
  available: boolean; unavailableReason?: string }`；`CitationWindow`（`:281-285`）`{ startLine: number; endLine: number;
  lines: RecallSnapshotLine[] }`，注释写明它是「与快照交集后的行」。
- `citationSource(entry, citation)` 实读（`frontend/src/lib/memoryRecall.ts:48-67`）：`available` 为假或无 `window`/空 `lines` →
  `null`；否则 `startLine = hasCitationRange(citation) ? window.startLine : window.lines[0].number`，`hit` 取 `window.lines`
  的行号集合，`lines` 取 `entry.snapshot?.lines ?? window.lines` 里 `startLine-2 .. endLine+2`（`SOURCE_CONTEXT_LINES = 2`）。
  **只读不改**。
- 文案实读（`frontend/src/locales/index.ts:2320-2321` zh、`:5146-5147` en）：
  `'chat.memoryRecallLine': '第 {n} 行'` / `'line {n}'`，`'chat.memoryRecallLines': '第 {start}-{end} 行'` / `'lines {start}-{end}'`。

### `frontend/src/components/chat/MemoryRecallPopover.test.ts`（576 行，17 个 `  it(`，615 的块已在内）

- 导入（`:1-12`）：`vitest`、`@vue/test-utils`（`enableAutoUnmount, mount`）、`nextTick`、`readFileSync`/`fileURLToPath`（带 `@ts-expect-error`）、
  `'{ @/lib/api }'` 的 `CitationRecord, MemoryRecall, RecalledEntry`、`{ excerptOf } from '@/lib/memoryRecall'`、`setLocale, tIn, I18nKey from '@/locales'`、
  `MemoryRecallPopover from './MemoryRecallPopover.vue'`。**本计划不加 import**。
- 夹具（`:28-107`）：`summary()`（id `r1`，`memory_summary.md`，injected，快照 1..5 行）、`note()`（id `r2`）、
  `summaryCitation()`（`recalledId: 'r1'`，`lineStart: 2, lineEnd: 3`，`window` 2..3，`available: true`）、
  `lostCitation()`（`recalledId: 'r1'`，`lineStart: 40, lineEnd: 42`，`available: false`，无 `window`）、
  `recall(citations: CitationRecord[] = [summaryCitation()]): MemoryRecall`、`panel(data = recall(), props = {})`
  （`mount(MemoryRecallPopover, { props: { recall: data, ...props } })`）。`beforeEach`/`afterEach` 都是 `setLocale('en')`；
  `enableAutoUnmount(afterEach)`。
- 既有的头部区间断言（`:159`，`opens a cited entry on its exact source window, with the lines that were shown`）：
  `expect(wrapper.get('[data-testid="memory-recall-source-range"]').text()).toBe('lines 2-3')` —— 夹具里 `window` 与声明**相同**，
  所以本计划的修改不影响它；`:186` 断言不可定位引用**没有** `memory-recall-source-range` 元素（决策 4 保持它）。
- **本计划追加测试的 Find 锚点**（文件末尾最后一个用例的结尾三行，全文唯一）：

```ts
    // Going back returns the list to where it was left.
    body().scrollTop = 40
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(600)
  })
})
```

- 项目约定：前端单测 vitest + `@vue/test-utils`，locale 用 `setLocale('en')`；2 空格、无分号、单引号；Go 侧 `gofmt` 干净；
  提交信息 Conventional Commits + `git commit -s` + `Executed-by` footer；界面文案禁止中点 `·`、不暴露内部字段；
  两端（Web 与 VS Code webview 共用同一组件）行为必须一致。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（形如 `.worktrees/plan-631`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；
命令里**不要写死** `/Users/...`）。所有命令在 worktree 根执行。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$PWD/.home"`（`GOTMPDIR` 用默认即可）；
所有前端命令带 `NO_COLOR=1`，并写成「子 shell 内 `cd` + `tee`」且前置 `set -o pipefail`（否则 `tee` 让管道 `$?` 恒为 0、
`cd frontend` 会污染整块 shell 的 cwd）。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 漂移检查 | `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts` | 开始无输出；Step 1 后只列两个测试文件；Step 2 后加 `recall_panel.go`；Step 3 后四个文件 |
| Go 红态（Step 1 之后，2 个新测试） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 1、`--- PASS:` 恰 1、`no tests to run` 0、`build failed` 0（**断言红，非编译红**） |
| Go 焦点绿（2 个新测试） | 下方代码块第 1 条 | exit 0，`--- PASS:` 恰 2、`--- FAIL:` 0、`no tests to run` 0 |
| Go `^TestMemoryRecall` 全组 | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 36（基线 34）、`--- FAIL:` 0、`no tests to run` 0 |
| Go 回归（面板/overlay/回忆面板） | 下方代码块第 4 条 | exit 0，`--- PASS:` 恰 91、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 5 条 | `arch_exit=0`，且包结果行计数 = 1 |
| 全包 `./pkg/tui`（约 4 分钟） | 下方代码块第 6 条 | `exit=0`，末行为 `ok … pkg/tui …`（作者实跑 `ok … 236.163s`，无 FAIL） |
| 前端焦点测试（红） | 下方代码块第 7 条 | exit 非 0，`Test Files  1 failed (1)`、`Tests  1 failed \| 17 passed (18)` |
| 前端焦点测试（绿） | 下方代码块第 8 条 | exit 0，`Test Files  1 passed (1)`、`Tests  18 passed (18)`、`FAIL` 行数 0 |
| 前端相邻回归 | 下方代码块第 9 条 | exit 0，`Test Files  2 passed (2)`、`Tests  98 passed (98)` |
| 类型检查 | `(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)` | exit 0，无输出（worktree 需先备好 `node_modules` 软链，见下） |

```bash
# 1) Go 焦点：2 个新测试
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceHeadNamesTheCitedRange$|^TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange$' -count=1 -v > /tmp/plan631_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan631_focus.log; grep -c '^--- FAIL:' /tmp/plan631_focus.log; grep -c 'no tests to run' /tmp/plan631_focus.log

# 2) Go 红态（只在 Step 1 的两块就位时跑）
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceHeadNamesTheCitedRange$|^TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange$' -count=1 -v > /tmp/plan631_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/plan631_red.log; grep -c '^--- PASS:' /tmp/plan631_red.log; grep -c 'no tests to run' /tmp/plan631_red.log; grep -c 'build failed' /tmp/plan631_red.log

# 3) 回忆面板全组（顶层用例；基线 34，本计划 +2 = 36）
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall' -count=1 -v > /tmp/plan631_recall.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan631_recall.log; grep -c '^--- FAIL:' /tmp/plan631_recall.log; grep -c 'no tests to run' /tmp/plan631_recall.log

# 4) 回归：面板/overlay/回忆面板（91 个顶层用例）
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall|^TestOverlay|^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestHandleMouse|^TestPeerTreePanel|^TestSessionAnchorPanel' -count=1 -v > /tmp/plan631_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan631_regress.log; grep -c '^--- FAIL:' /tmp/plan631_regress.log; grep -c 'no tests to run' /tmp/plan631_regress.log

# 5) 架构门禁（机器判据：退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan631_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan631_arch.log | wc -l

# 6) 全包 ./pkg/tui（约 4 分钟；单独一条，别和别的编译并发）
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -timeout 30m > /tmp/plan631_fullpkg.log 2>&1; echo "exit=$?"; tail -2 /tmp/plan631_fullpkg.log

# 7) 前端焦点测试——红态（只在 Step 1 的块 2 就位、Step 3 还没做时跑）
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan631_fe_red.log)
echo "vitest-exit=$?"
grep -E "Test Files|Tests " /tmp/plan631_fe_red.log

# 8) 前端焦点测试——绿态
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan631_fe.log)
echo "vitest-exit=$?"
grep -E "Test Files|Tests " /tmp/plan631_fe.log
grep -c 'FAIL' /tmp/plan631_fe.log

# 9) 前端相邻回归（挂载同一组件的两个宿主测试）
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/views/ChatView.test.ts 2>&1 | tee /tmp/plan631_fe_reg.log)
echo "vitest-exit=$?"
grep -E "Test Files|Tests " /tmp/plan631_fe_reg.log
```

（**不要**写 `pnpm test -- <file>`：仓库的 `pnpm test` 不过滤单文件。执行器在 worktree 里用仓库自带 vitest 配置即可，
**不要**加 `--config vitest.scratch.mts`——那是作者/评审在 `/tmp` 隔离树里用的配置。）

fresh worktree 准备（若派发方给的 worktree 里 `pkg/gateway/dist` 只有 `.gitkeep`、`third_party/*` 未软链、
`node_modules` 未软链，与计划 610/615/625 同型）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
for lib in libtokenizers pdfium; do [ -e "third_party/$lib" ] || ln -s "${MAIN_CHECKOUT}/third_party/$lib" "third_party/$lib"; done
ln -sfn "${MAIN_CHECKOUT}/frontend/node_modules" frontend/node_modules
ln -sfn "${MAIN_CHECKOUT}/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "${MAIN_CHECKOUT}/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
ln -sfn "${MAIN_CHECKOUT}/editors/vscode/webview/node_modules" editors/vscode/webview/node_modules
```

（若 `vue-tsc` 报 `../ai-elements-vue/**` 的 `Cannot find module`，那是缺上面软链的环境错，不是本次改动引入。）

## Scope

**In scope**（只许修改这四个文件）：

- `pkg/tui/recall_panel.go`：只改 `buildRecallSource` 里 Source 头部标签那 9 行（改成读 `record.LineStart/record.LineEnd`
  的 `if label := …`）。高亮（`cited :=`）、`recallSourceLines`、`recallRangeLabel`、`recallCitationRow`、`↑/↓ scroll` 提示一律不动。
- `pkg/tui/recall_panel_test.go`：文件末尾追加 `recallPartialWindowFixture()` + 2 个用例
  （`TestMemoryRecallSourceHeadNamesTheCitedRange`、`TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange`）；
  不加 import（`fmt`/`strings`/`memory`/`require` 都已在导入块里）。
- `frontend/src/components/chat/MemoryRecallPopover.vue`：模板 `memrec-src-head` 的 span 改为 `v-if="sourceRange"` +
  `rangeLabel(sourceRange.start, sourceRange.end)`；脚本在 `sourceWindow` 之后新增 `sourceRange` computed。其余（样式、
  文案、引用卡 `:100`、`selectCitation`/滚动/稳定键）一律不动。
- `frontend/src/components/chat/MemoryRecallPopover.test.ts`：describe 末尾追加 1 个用例；不加 import、不改现有 17 个用例。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（reviewer 维护）。
- `pkg/memory/recall.go` 与 `pkg/memory/recall_test.go`：后端 `citationWindow` 的交集语义、`CitationRecord.LineStart/LineEnd`、
  `CitationWindow.StartLine/EndLine`、JSON 形状**一字不改**（决策 2）。
- `frontend/src/lib/memoryRecall.ts`（`citationSource` 返回形状、`hasCitationRange`）与 `frontend/src/lib/api.ts`（类型）。
- `frontend/src/locales/index.ts`（沿用 `chat.memoryRecallLines` / `chat.memoryRecallLine`，不新增 key）。
- `frontend/src/components/chat/MemoryRecallChip.vue`、`frontend/src/views/ChatView.vue`、`editors/vscode/webview/src/App.vue`
  （只读回归宿主）。
- 同域兄弟计划的文件：**630**（`pkg/memory/memories_read.go` 一侧的截断）、**632**（dbx 补写 CAS）、**633**（FTS mtime 校验）、
  **626/627/628**（文档/查询收窄/开关重置）。
- 任何「顺手把 TUI 的 `↑/↓ scroll` 提示或 `recallSourceLines` 也改成用声明区间」「让引用卡改成显示交集」「在
  `lib/memoryRecall.ts` 里加 `declaredRange` helper」「把 `sourceWindow.startLine/endLine` 从 `citationSource` 返回值里删掉」
  的扩展——都超出 F42 的范围。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，**不要**自己创建 worktree、**不要** push、**不要** merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(recall): name the range a citation declared in the source head"`，正文一句根因
  （Source 头部取了 `citationWindow` 的交集而非引用声明的区间）；footer 带 `Executed-by: qkey/deepseek-flash@max`
  （必须通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
P=pkg/tui/recall_panel.go
PT=pkg/tui/recall_panel_test.go
V=frontend/src/components/chat/MemoryRecallPopover.vue
VT=frontend/src/components/chat/MemoryRecallPopover.test.ts
grep -n 'if record.Available && record.Window != nil {' "$P"
grep -cF 'label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)' "$P"
grep -cF 'func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, width, scroll int) {' "$P"
grep -cF 'recallRangeLabel(record.LineStart, record.LineEnd)' "$P"
grep -cF 'record.Window.StartLine' "$P"
grep -n "rangeLabel(sourceWindow.startLine, sourceWindow.endLine)" "$V"
grep -cF 'class="memrec-src-range"' "$V"
grep -cF 'const sourceWindow = computed(() =>' "$V"
grep -c '^func Test' "$PT"
grep -c '^  it(' "$VT"
wc -l "$P" "$PT" "$V" "$VT"
```

期望（基线树实跑）：

| 行 | 期望输出 |
|---|---|
| `git status` | 无输出（四个文件在基线里干净） |
| `grep -n 'if record.Available && record.Window != nil {' "$P"` | `875:	if record.Available && record.Window != nil {`（脚本内缩进为制表符） |
| `grep -cF 'label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)' "$P"` | `1` |
| `grep -cF 'func buildRecallSource(…width, scroll int) {' "$P"` | `1` |
| `grep -cF 'recallRangeLabel(record.LineStart, record.LineEnd)' "$P"` | `1`（只有 `recallCitationRow` 一处；改完是 `2`） |
| `grep -cF 'record.Window.StartLine' "$P"` | `2`（高亮 + `recallSourceLines`，本计划不动它们） |
| `grep -n "rangeLabel(sourceWindow.startLine, sourceWindow.endLine)" "$V"` | `65:                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` |
| `grep -cF 'class="memrec-src-range"' "$V"` | `1` |
| `grep -cF 'const sourceWindow = computed(() =>' "$V"` | `1` |
| `grep -c '^func Test' "$PT"` | `33` |
| `grep -c '^  it(' "$VT"` | `17` |
| `wc -l "$P" "$PT" "$V" "$VT"` | `1012`、`1944`、`695`、`576` |

判定：
- 任一 grep/计数与上表不符（**内容**漂移，而非仅行号移动）→ **STOP 1**（附实际输出）。
- `grep -cF 'class="memrec-src-range"' "$V"` 不是 `1`，或 `rangeLabel(sourceWindow.startLine, sourceWindow.endLine)` 不在了 →
  说明 Source 头已被别的计划改过 → **STOP 1**（不要放行、不要适配）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两块测试 EDIT：第 1 块在 `pkg/tui/recall_panel_test.go` 文件末尾追加一个夹具 + 2 个用例；第 2 块在
`MemoryRecallPopover.test.ts` 的 describe 末尾追加 1 个用例。本步结束后**累计补丁块数 = 2（K_red = 2）**。

<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry while this conversation has no figures")
}
```
Replace:
```go
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry while this conversation has no figures")
}

// recallPartialWindowFixture is one cited entry whose citation declared lines
// 10 to 14 while the snapshot the session was shown holds only lines 12 to 14
// of them: the collector intersects a citation's range with the entry's
// snapshot, so the declared range and the window can differ.
func recallPartialWindowFixture() *memory.MemoryRecall {
	snapshot := make([]memory.RecallSnapshotLine, 0, 20)
	for n := 1; n <= 20; n++ {
		snapshot = append(snapshot, memory.RecallSnapshotLine{
			Number: n,
			Text:   fmt.Sprintf("line %02d body", n),
		})
	}
	record := memory.CitationRecord{
		RecalledID: "r1", Path: "MEMORY.md", LineStart: 10, LineEnd: 14,
		Note: "cited from the wider range", At: "2026-12-28T09:10:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 12, EndLine: 14, Lines: snapshot[11:14]},
	}
	return &memory.MemoryRecall{
		Recalled: []memory.RecalledEntry{{
			ID: "r1", Scope: memory.RecallScopeProject, Path: "MEMORY.md",
			Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 100,
			FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T09:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
			Snapshot:  &memory.RecallSnapshot{StartLine: 1, Lines: snapshot},
		}},
		Cited:    []memory.CitationRecord{record},
		Counts:   memory.RecallCounts{Recalled: 1, Cited: 1, CitedPercent: 100},
		Sessions: []memory.SessionRef{{ID: "s-main", Role: memory.RecallRoleMain}},
	}
}

// TestMemoryRecallSourceHeadNamesTheCitedRange pins what the Source head names:
// the range the citation itself declared — the same range the Cited row beside
// it names — never the intersection with the lines the session was shown. That
// intersection still decides what highlights and which rows draw.
func TestMemoryRecallSourceHeadNamesTheCitedRange(t *testing.T) {
	useANSI256ColorProfile(t)
	layout := recallPanelLayout(t, recallPanelFor(recallPartialWindowFixture(), 0), 120)
	lines := recallPlainLines(layout)

	head := lineWith(lines, "Source")
	require.Contains(t, head, "lines 10-14", "the Source head names the range the citation declared")
	require.NotContains(t, head, "lines 12-14", "the head never names the narrowed window as the cited range")
	// The Cited row beside it names the same range, so one screen names one
	// range: the head row and the citation row, and nothing narrowed.
	named := 0
	for _, line := range lines {
		if strings.Contains(line, "lines 10-14") {
			named++
		}
	}
	require.Equal(t, 2, named, "the Source head and the Cited row both name the declared range")
	require.NotContains(t, strings.Join(lines, "\n"), "lines 12-14", "the narrowed window is never named as the cited range")

	// The window the snapshot narrowed the range to still decides the
	// highlight: lines 12 to 14 are drawn in the accent treatment, and the
	// snapshot rows either side of them are drawn plain.
	for _, number := range []int{12, 13, 14} {
		require.Contains(t, lineWith(layout.lines, fmt.Sprintf("line %02d body", number)),
			panelTitleStyle.Render(fmt.Sprintf("%d  line %02d body", number, number)),
			"line %d is inside the window the session was shown", number)
	}
	for _, number := range []int{10, 11, 15, 16} {
		require.Contains(t, lineWith(layout.lines, fmt.Sprintf("line %02d body", number)),
			panelGlyphStyle.Render(fmt.Sprintf("%d", number))+fmt.Sprintf("  line %02d body", number),
			"line %d is context, not a cited line", number)
	}
}

// TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange pins the honest
// fallback the head's range switch used to carry: a citation the collector
// could not place in the snapshot still names the range it declared, and still
// draws no numbered line and no highlight.
func TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange(t *testing.T) {
	lines := recallPlainLines(recallPanelLayout(t, recallPanelFor(recallTestFixture(), 2), 120))
	require.Contains(t, lineWith(lines, "Source"), "lines 12-18",
		"an unplaced citation still names the range it declared")
	require.Contains(t, strings.Join(lines, "\n"), "Location not recorded. No highlight available.")
}
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.test.ts -->
Find:
```ts
    // Going back returns the list to where it was left.
    body().scrollTop = 40
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(600)
  })
})
```
Replace:
```ts
    // Going back returns the list to where it was left.
    body().scrollTop = 40
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')
    await nextTick()
    expect(body().scrollTop).toBe(600)
  })

  it('names the range the citation declared in the Source head, not the part the session was shown', async () => {
    const snapshot = Array.from({ length: 15 }, (_, i) => ({ number: i + 4, text: `line ${i + 4} body` }))
    const data: MemoryRecall = {
      recalled: [{ ...summary(), snapshot: { startLine: 4, lines: snapshot } }],
      cited: [{
        ...summaryCitation(),
        lineStart: 10,
        lineEnd: 14,
        note: 'Used the dedupe rule from the wider range.',
        window: {
          startLine: 12,
          endLine: 14,
          lines: [12, 13, 14].map((number) => ({ number, text: `line ${number} body` })),
        },
      }],
      counts: { recalled: 1, cited: 1, citedPercent: 100 },
      sessions: [{ id: 's1', role: 'main' }],
    }
    const wrapper = panel(data)
    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')

    // The head and the citation card name the one range the citation declared
    // — 10 to 14 — never the 12 to 14 the snapshot intersection narrowed it to.
    expect(wrapper.get('[data-testid="memory-recall-source-range"]').text()).toBe('lines 10-14')
    expect(wrapper.get('[data-testid="memory-recall-citation"]').text()).toContain('lines 10-14')

    // The intersection still decides what draws and what highlights: the
    // window's 12 to 14 inside the snapshot rows around them.
    const lines = wrapper.findAll('[data-testid="memory-recall-source-line"]')
    expect(lines.map((line) => line.attributes('data-line'))).toEqual(['10', '11', '12', '13', '14', '15', '16'])
    expect(lines.map((line) => line.attributes('data-hit'))).toEqual(['false', 'false', 'true', 'true', 'true', 'false', 'false'])
  })
})
```

**Verify（预期红；两端各一条，都在本步结束后跑）**：

Go 侧（`Commands you will need` 第 2 条）：

```bash
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceHeadNamesTheCitedRange$|^TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange$' -count=1 -v > /tmp/plan631_red.log 2>&1
echo "exit=$?"
grep -c '^--- FAIL:' /tmp/plan631_red.log
grep -c '^--- PASS:' /tmp/plan631_red.log
grep -c 'no tests to run' /tmp/plan631_red.log
grep -c 'build failed' /tmp/plan631_red.log
```

期望：`exit=1`；`--- FAIL:` = `1`、`--- PASS:` = `1`、`no tests to run` = `0`、`build failed` = `0`（**断言红，编译通过**）。
失败断言关键字（基线树实跑原文）：

```
recall_panel_test.go:1987: Error: "  Cited                                                        Source  lines 12-14" does not contain "lines 10-14"
        Messages: the Source head names the range the citation declared
```

（`--- PASS:` 的那一条是守卫 `TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange`，它在基线就绿，作用是钉住
「删掉 `Available && Window != nil` 分支后，不可定位引用仍写它声明的 `lines 12-18`」。）

前端侧（`Commands you will need` 第 7 条，判据在 Step 3 的 Verify 里统一给；此刻期望）：

```
Test Files  1 failed (1)
Tests  1 failed | 17 passed (18)
```

失败断言原文（基线树实跑）：

```
FAIL  src/components/chat/MemoryRecallPopover.test.ts > MemoryRecallPopover > names the range the citation declared in the Source head, not the part the session was shown
AssertionError: expected 'lines 12-14' to be 'lines 10-14' // Object.is equality
```

若失败原因不是上面这两条断言（例如编译失败、挂载报错、`no tests to run`、或 `Tests` 行数字不同）→ 先对照 `Current state`，
必要时 **STOP 5**。

### Step 2: TUI Source 头部改读引用声明区间（生产修复，1 块）

第 3 块把 `buildRecallSource` 的头部标签从 `record.Window.StartLine/EndLine` 换成 `record.LineStart/LineEnd`（并删掉
`Available && Window != nil` 分支）。本步结束后**累计补丁块数 = 3**；Go 侧两条新测试已全绿，前端那条仍红（Step 3 才修）。

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	head := panelAccentStyle.Render("Source")
	label := ""
	if record.Available && record.Window != nil {
		label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)
	} else {
		label = recallRangeLabel(record.LineStart, record.LineEnd)
	}
	if label != "" {
		head += panelGlyphStyle.Render("  " + label)
	}
	prelaid(panelIndent, head)
```
Replace:
```go
	head := panelAccentStyle.Render("Source")
	// The head names the range the citation itself declared — the same range
	// the Cited row beside it names — never the part of it the session was
	// shown: the window the collector intersected that range with decides what
	// highlights and which rows draw, not what the citation was.
	if label := recallRangeLabel(record.LineStart, record.LineEnd); label != "" {
		head += panelGlyphStyle.Render("  " + label)
	}
	prelaid(panelIndent, head)
```

**Verify**（先焦点绿、再按风险跑全组与门禁）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui; echo "vet_exit=$?"
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceHeadNamesTheCitedRange$|^TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange$' -count=1 -v > /tmp/plan631_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan631_focus.log; grep -c '^--- FAIL:' /tmp/plan631_focus.log; grep -c 'no tests to run' /tmp/plan631_focus.log
```

期望：`gofmt -l` 无输出；`vet_exit=0`；焦点 `exit=0`、`--- PASS:` = `2`、`--- FAIL:` = `0`、`no tests to run` = `0`
（两条 `--- PASS:` 应是 `TestMemoryRecallSourceHeadNamesTheCitedRange` 与 `TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange`）。

### Step 3: Web / VS Code Source 头部改读引用声明区间（生产修复，2 块）

第 4 块改模板的 span（`v-if="sourceRange"` + `rangeLabel(sourceRange.start, sourceRange.end)`），第 5 块在 `sourceWindow`
之后新增 `sourceRange` computed。本步结束后**累计补丁块数 = 5（K_total = 5）**。

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```vue
            <div class="memrec-src-head">
              <span>{{ t('chat.memoryRecallSource') }}</span>
              <span v-if="sourceWindow" class="memrec-src-range" data-testid="memory-recall-source-range">{{
                rangeLabel(sourceWindow.startLine, sourceWindow.endLine)
              }}</span>
            </div>
```
Replace:
```vue
            <div class="memrec-src-head">
              <span>{{ t('chat.memoryRecallSource') }}</span>
              <span v-if="sourceRange" class="memrec-src-range" data-testid="memory-recall-source-range">{{
                rangeLabel(sourceRange.start, sourceRange.end)
              }}</span>
            </div>
```

<!-- EDIT frontend/src/components/chat/MemoryRecallPopover.vue -->
Find:
```ts
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)
```
Replace:
```ts
const sourceWindow = computed(() =>
  active.value && activeRecord.value ? citationSource(active.value, activeRecord.value) : null,
)
/** The range the Source head names: what the citation itself declared, which
 *  is the range its citation card names too. The window the record carries is
 *  that range intersected with the lines the session was shown, and it decides
 *  only which rows highlight and which rows draw. */
const sourceRange = computed(() =>
  sourceWindow.value && activeRecord.value && hasRange(activeRecord.value)
    ? { start: activeRecord.value.lineStart, end: activeRecord.value.lineEnd }
    : null,
)
```

**Verify**（前端焦点绿 + 相邻回归 + 类型检查）：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan631_fe.log)
rc=$?
echo "vitest-exit=$rc"
GATE=0
[ "$rc" -eq 0 ] || { echo "GATE: focal expected exit 0"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan631_fe.log || { echo "GATE: missing Test Files  1 passed (1)"; GATE=1; }
grep -qF 'Tests  18 passed (18)' /tmp/plan631_fe.log || { echo "GATE: missing Tests  18 passed (18)"; GATE=1; }
[ "$(grep -c 'FAIL' /tmp/plan631_fe.log)" -eq 0 ] || { echo "GATE: FAIL lines present"; GATE=1; }
echo "step3-gate-failed=$GATE"
(cd frontend && pnpm exec vue-tsc --noEmit --incremental false); echo "tsc_exit=$?"
[ "$GATE" -eq 0 ]
```

期望：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  18 passed (18)`（17 既有 + 1 新）、`FAIL` 行数 `0`、
`step3-gate-failed=0`、`tsc_exit=0`（无输出）、整块退出码 `0`。

（`vue-tsc` 在 worktree 里若因缺 `node_modules` 软链报 `../ai-elements-vue/**` 的 `Cannot find module`，先按
`Commands you will need` 末尾的软链片段备好环境再跑；本计划改动的 `.vue` 与 `.test.ts` 不得出现任何 `error TS`。）

## Test plan

新增 3 个用例（Go 2 + 前端 1），全部走既有夹具与真实绘制/挂载路径，不新增 helper 之外的任何机制：

1. `pkg/tui/recall_panel_test.go` · `TestMemoryRecallSourceHeadNamesTheCitedRange` —— **F42 缺陷回归（主断言）**：
   夹具 `recallPartialWindowFixture()`（`LineStart: 10, LineEnd: 14`，`Window: {StartLine: 12, EndLine: 14, Lines: snapshot[11:14]}`，
   快照 1..20 行，文本 `line NN body`）以 `recallPanelFor(fixture, 0)` + `recallPanelLayout(t, panel, 120)` 绘制；
   `useANSI256ColorProfile(t)` 开彩色后断言：`lineWith(lines, "Source")` 含 `lines 10-14`、不含 `lines 12-14`；全文含
   `lines 10-14` 的行恰 `2` 条（头部行 + 引用行）；全文不含 `lines 12-14`；**窗口仍决定高亮**：`12`/`13`/`14` 三行以
   `panelTitleStyle.Render("<n>  line <nn> body")` 出现，`10`/`11`/`15`/`16` 四行以
   `panelGlyphStyle.Render("<n>") + "  line <nn> body"` 出现（即 ±2 上下文行照旧画出、但不高亮）。
   边界：声明区间宽于快照、且交集不为空（最常见的真实形状，参照 615 的合并快照形状）。
2. `pkg/tui/recall_panel_test.go` · `TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange` —— **修后行为守卫（基线也绿）**：
   用既有 `recallTestFixture()` 的第 3 条（`detail = 2`，`LineStart: 12, LineEnd: 18`、`Available: false`、无 `Window`）断言
   头部仍写 `lines 12-18`、正文仍写 `Location not recorded. No highlight available.`。它钉住「删掉 `Available && Window != nil`
   分支后，未定位的引用不会连声明区间一起丢掉」这条决策 4。
3. `frontend/src/components/chat/MemoryRecallPopover.test.ts` · `names the range the citation declared in the Source head, not the part the session was shown`
   —— **F42 缺陷回归（主断言）**：`panel(data)` 挂载（`data` 用既有 `summary()` 换成 4..18 行快照 + 既有 `summaryCitation()`
   改成 `lineStart: 10, lineEnd: 14`、`window: { startLine: 12, endLine: 14, lines: [12,13,14] }`），点第一行进详情后断言
   `memory-recall-source-range` 文本为 `lines 10-14`、`memory-recall-citation` 文本含 `lines 10-14`、`memory-recall-source-line`
   的 `data-line` 为 `['10','11','12','13','14','15','16']`、`data-hit` 为 `['false','false','true','true','true','false','false']`
   （窗口仍决定画哪些行与高亮）。写法沿用既有 `opens a cited entry on its exact source window, with the lines that were shown`
   与 `switches between several citations by click and by arrow keys, keeping the highlight in step`。

回归（只读）：
- Go：`./pkg/tui` 的 `^TestMemoryRecall` 全组（基线 34 → 36，含 `pkg/tui/render_test.go` 的 1 条）与
  `^TestMemoryRecall|^TestOverlay|^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestHandleMouse|^TestPeerTreePanel|^TestSessionAnchorPanel`
  组合（91）、`./pkg/tui` 全包（约 4 分钟，作者实跑 `ok … 236.163s`）、`./pkg/architecture` 门禁。
- 前端：`src/components/chat/MemoryRecallPopover.test.ts`（18）、`src/components/chat/MemoryRecallChip.test.ts` +
  `src/views/ChatView.test.ts`（98，挂载同一组件/同一 chip 宿主）、`pnpm exec vue-tsc --noEmit --incremental false`。
- 未覆及的路径：真实浏览器 / VS Code webview 的像素渲染（本改动不碰样式，只换标签取的字段）；TUI 真机 tmux（绘制路径由
  `recallPanelLayout` 覆盖，键路径本计划未改）；后端 `citationWindow` 的交集（本计划不改后端，由 `./pkg/memory` 既有测试守着，
  未在本计划跑）。

## Done criteria

每条都**自带完整路径**、**自带日志与退出码判据**（不依赖任何别的步骤留下的日志），可在 worktree 根目录**逐条单独照抄执行**；
变量都在该条内部定义，不要跨条复用。全部通过才算完成。

- [ ] **改动范围**（只这四个文件，无多余文件）：

```bash
git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
git diff --name-only -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go frontend/src/components/chat/MemoryRecallPopover.vue frontend/src/components/chat/MemoryRecallPopover.test.ts
git status --porcelain -- pkg/memory/recall.go pkg/memory/recall_test.go frontend/src/lib/memoryRecall.ts frontend/src/locales/index.ts frontend/src/components/chat/MemoryRecallChip.vue
```

期望：第一条只列这四个路径（提交后为空）；第二条只列这四个路径中被改的那些（提交后为空）；第三条应为空
（本计划不改这些只读对照文件）。

- [ ] **TUI 源码锚点计数**（头部改读声明区间；窗口语义仍在）：

```bash
P=pkg/tui/recall_panel.go
echo "head-declared=$(grep -cF 'if label := recallRangeLabel(record.LineStart, record.LineEnd); label != "" {' "$P")"
echo "window-label=$(grep -cF 'label = recallRangeLabel(record.Window.StartLine, record.Window.EndLine)' "$P")"
echo "available-branch=$(grep -cF 'if record.Available && record.Window != nil {' "$P")"
echo "window-startline=$(grep -cF 'record.Window.StartLine' "$P")"
echo "range-label-def=$(grep -cF 'func recallRangeLabel(start, end int) string {' "$P")"
```

期望逐行：`head-declared=2`（头部 + `recallCitationRow`，即两端都读声明区间）、`window-label=0`（旧分支已删）、
`available-branch=0`、`window-startline=2`（高亮 + `recallSourceLines` 仍读窗口）、`range-label-def=1`（文案函数未动）。

- [ ] **TUI 测试锚点计数**：

```bash
PT=pkg/tui/recall_panel_test.go
echo "func-test=$(grep -c '^func Test' "$PT")"
echo "new-head=$(grep -c '^func TestMemoryRecallSourceHeadNamesTheCitedRange' "$PT")"
echo "new-guard=$(grep -c '^func TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange' "$PT")"
echo "fixture=$(grep -cF 'func recallPartialWindowFixture() *memory.MemoryRecall {' "$PT")"
```

期望：`func-test=35`（基线 33 + 2，注释里出现的 `func Test` 不计因为锚定 `^func Test` 行首）、`new-head=1`、`new-guard=1`、
`fixture=1`。

- [ ] **前端源码锚点计数**：

```bash
V=frontend/src/components/chat/MemoryRecallPopover.vue
echo "sourcerange-def=$(grep -cF 'const sourceRange = computed(() =>' "$V")"
echo "sourcerange-vif=$(grep -cF 'v-if="sourceRange"' "$V")"
echo "sourcerange-label=$(grep -cF 'rangeLabel(sourceRange.start, sourceRange.end)' "$V")"
echo "window-label-left=$(grep -cF 'rangeLabel(sourceWindow.startLine, sourceWindow.endLine)' "$V")"
echo "src-range-span=$(grep -cF 'class="memrec-src-range"' "$V")"
```

期望：`sourcerange-def=1`、`sourcerange-vif=1`、`sourcerange-label=1`、`window-label-left=0`、`src-range-span=1`。

- [ ] **前端测试锚点计数**：

```bash
VT=frontend/src/components/chat/MemoryRecallPopover.test.ts
echo "it=$(grep -c '^  it(' "$VT")"
echo "new-case=$(grep -cF 'names the range the citation declared in the Source head, not the part the session was shown' "$VT")"
```

期望：`it=18`（基线 17 + 1）、`new-case=1`。

- [ ] **gofmt 与 vet 干净**：

```bash
gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go
echo "gofmt_exit=$?"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui; echo "vet_exit=$?"
```

期望：`gofmt -l` 无输出且 `gofmt_exit=0`；`vet_exit=0` 且无输出。

- [ ] **Go 焦点测试门**（2 个新测试，自跑自判）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallSourceHeadNamesTheCitedRange$|^TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange$' -count=1 -v > /tmp/plan631-done-focus.log 2>&1
rc=$?
echo "exit=$rc"
GATE=0
[ "$rc" -eq 0 ] || { echo "GATE: focus expected exit 0"; GATE=1; }
[ "$(grep -c '^--- PASS:' /tmp/plan631-done-focus.log)" -eq 2 ] || { echo "GATE: expected 2 PASS lines"; GATE=1; }
[ "$(grep -c '^--- FAIL:' /tmp/plan631-done-focus.log)" -eq 0 ] || { echo "GATE: FAIL lines present"; GATE=1; }
[ "$(grep -c 'no tests to run' /tmp/plan631-done-focus.log)" -eq 0 ] || { echo "GATE: no tests to run"; GATE=1; }
echo "done-focus-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`exit=0`、`^--- PASS:` 恰 `2`、`^--- FAIL:` `0`、`no tests to run` `0`、`done-focus-gate-failed=0` 且整块退出码 `0`。

- [ ] **Go 回归门**（`^TestMemoryRecall` 全组 36 + 面板/overlay 组合 91）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall' -count=1 -v > /tmp/plan631-done-recall.log 2>&1
r1=$?
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall|^TestOverlay|^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestHandleMouse|^TestPeerTreePanel|^TestSessionAnchorPanel' -count=1 -v > /tmp/plan631-done-regress.log 2>&1
r2=$?
echo "recall_exit=$r1 regress_exit=$r2"
GATE=0
[ "$r1" -eq 0 ] || { echo "GATE: recall group expected exit 0"; GATE=1; }
[ "$(grep -c '^--- PASS:' /tmp/plan631-done-recall.log)" -eq 36 ] || { echo "GATE: recall group expected 36 PASS"; GATE=1; }
[ "$(grep -c 'no tests to run' /tmp/plan631-done-recall.log)" -eq 0 ] || { echo "GATE: recall group no tests to run"; GATE=1; }
[ "$r2" -eq 0 ] || { echo "GATE: regress expected exit 0"; GATE=1; }
[ "$(grep -c '^--- PASS:' /tmp/plan631-done-regress.log)" -eq 91 ] || { echo "GATE: regress expected 91 PASS"; GATE=1; }
[ "$(grep -c 'no tests to run' /tmp/plan631-done-regress.log)" -eq 0 ] || { echo "GATE: regress no tests to run"; GATE=1; }
echo "done-go-reg-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`recall_exit=0` 且 `^--- PASS:` 恰 `36`（基线 34 + 2 新）、`regress_exit=0` 且 `^--- PASS:` 恰 `91`、
两处 `no tests to run` 都是 `0`、`done-go-reg-gate-failed=0` 且整块退出码 `0`。

- [ ] **架构门禁**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/plan631-done-arch.log 2>&1
echo "arch_exit=$?"
grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/plan631-done-arch.log | wc -l
```

期望：`arch_exit=0` 且包结果行计数为 `1`。

- [ ] **全包 `./pkg/tui`**（约 4 分钟；不改动与本计划无关的用例）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$PWD/.home" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -timeout 30m > /tmp/plan631-done-fullpkg.log 2>&1
echo "exit=$?"
tail -2 /tmp/plan631-done-fullpkg.log
```

期望：`exit=0`，末行为 `ok … github.com/forebrain-harness/forebrain-harness/pkg/tui …`，`grep -c '^FAIL' /tmp/plan631-done-fullpkg.log` 为 `0`
（作者实跑 `ok … 236.163s`）。

- [ ] **前端焦点测试门**（18 个用例，自跑自判）：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallPopover.test.ts 2>&1 | tee /tmp/plan631-done-fe.log)
rc=$?
echo "vitest-exit=$rc"
GATE=0
[ "$rc" -eq 0 ] || { echo "GATE: focal expected exit 0"; GATE=1; }
grep -qF 'Test Files  1 passed (1)' /tmp/plan631-done-fe.log || { echo "GATE: missing Test Files  1 passed (1)"; GATE=1; }
grep -qF 'Tests  18 passed (18)' /tmp/plan631-done-fe.log || { echo "GATE: missing Tests  18 passed (18)"; GATE=1; }
[ "$(grep -c 'FAIL' /tmp/plan631-done-fe.log)" -eq 0 ] || { echo "GATE: FAIL lines present"; GATE=1; }
echo "done-fe-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  18 passed (18)`、`FAIL` 行数 `0`、`done-fe-gate-failed=0` 且整块退出码 `0`。

- [ ] **前端相邻回归门**（同一组件/chip 的两个宿主）：

```bash
set -o pipefail
export NO_COLOR=1
(cd frontend && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/views/ChatView.test.ts 2>&1 | tee /tmp/plan631-done-fe-reg.log)
rc=$?
echo "vitest-exit=$rc"
GATE=0
[ "$rc" -eq 0 ] || { echo "GATE: regress expected exit 0"; GATE=1; }
grep -qF 'Test Files  2 passed (2)' /tmp/plan631-done-fe-reg.log || { echo "GATE: missing Test Files  2 passed (2)"; GATE=1; }
grep -qF 'Tests  98 passed (98)' /tmp/plan631-done-fe-reg.log || { echo "GATE: missing Tests  98 passed (98)"; GATE=1; }
echo "done-fe-reg-gate-failed=$GATE"
[ "$GATE" -eq 0 ]
```

期望：`vitest-exit=0`、`Test Files  2 passed (2)`、`Tests  98 passed (98)`、`done-fe-reg-gate-failed=0` 且整块退出码 `0`。

- [ ] **类型检查门**：

```bash
set -o pipefail
(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)
echo "fe-tsc-exit=$?"
```

期望：`fe-tsc-exit=0` 且无任何输出；输出里不得出现 `MemoryRecallPopover`。

- [ ] **后端未被触碰**：

```bash
grep -c 'func citationWindow(entry RecalledEntry, lineStart, lineEnd int)' pkg/memory/recall.go
grep -cF 'window.StartLine = window.Lines[0].Number' pkg/memory/recall.go
git status --porcelain -- pkg/memory frontend/src/lib/memoryRecall.ts frontend/src/locales/index.ts
```

期望：`1`、`1`、**空**（本计划不改任何后端文件、`lib/memoryRecall.ts` 与 i18n；若这些路径有别人未提交的改动，
按 STOP 1/STOP 6 原样上报，不要动它们）。

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` / 期望表不符（**内容**漂移，而非仅行号移动），或四个目标文件里有别人未提交的改动，或 `grep -cF 'class="memrec-src-range"' frontend/src/components/chat/MemoryRecallPopover.vue` 不是 `1`（Source 头已被改过）。
2. 前置计划契约符号缺失：`pkg/tui/recall_panel.go` 没有 `func buildRecallSource(b *panelBuilder, entry memory.RecalledEntry, record memory.CitationRecord, width, scroll int)` 或没有 `func recallRangeLabel(start, end int) string`；`MemoryRecallPopover.vue` 没有 `const sourceWindow = computed(` 或没有 `function hasRange(record: CitationRecord): boolean` / `function rangeLabel(start: number, end: number): string`；`frontend/src/lib/memoryRecall.ts` 的 `citationSource`/`hasCitationRange` 签名变了（615 的块应在基线里，其缺失属执行顺序异常）。
3. 需要修改 `Out of scope` 文件（尤其 `pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/locales/index.ts`、`MemoryRecallChip.vue`）才能让测试通过——**不许**为此改后端 `citationWindow` 语义、删 `citationSource` 的 `startLine/endLine`、或新增 i18n key；停下报告。
4. 同屏出现「头部区间 ≠ 引用卡区间」的任何残余（例如需要改 `recallSourceLines` 或高亮判据才能让断言过），或有人要求把 `Window` 的字段改名/新增——那超出 F42 契约并会破坏 615/629 的既有断言；停下报告。
5. 同一 Verify 修复一次后第二次仍失败；或红态失败不是 Step 1 列出的断言关键字（`Source  lines 12-14` / `expected 'lines 12-14' to be 'lines 10-14'`），尤其出现编译失败、`no tests to run`、挂载报错——停下并附两次完整输出与 `/tmp/plan631_*.log`。
6. 回归失败点落在非本计划改动的用例/文件（`pkg/tui` 的 overlay/panel/peer/anchor 用例、`MemoryRecallChip.test.ts`、`ChatView.test.ts`、`./pkg/architecture`）——原样上报，不修、不回退、不绕过。
7. `vue-tsc` 在备好 `node_modules` 软链后仍对 `MemoryRecallPopover.vue`/`MemoryRecallPopover.test.ts` 报出 `error TS`（本改动引入的类型错），或整棵树报出的错与作者记录的环境错不同——停下报告，不要改 `frontend/src/lib/api.ts` 或 `tsconfig` 绕过。

## Maintenance notes

- **延迟/资源**：两端都是同步纯计算。TUI 少了一次分支判断（删掉一个 if/else），不新增分配；前端 `sourceRange` 是一个
  computed（仅在 `sourceWindow`/`activeRecord` 变化时重算，O(1)，不发请求）。无定时器、无 goroutine、无新增 I/O。
- **并发/取消**：无共享状态改动；TUI 侧 629 的异步读、代次守卫与 resize 夹取全部未动；前端 615 的 `activeKey`/`selectCitation`/
  `savedListScrollTop` 全部未动。`sourceRange` 只依赖既有 computed，不会引入新的响应式环。
- **跨平台**：两端都是纯展示逻辑，无路径、无平台分支；时钟只出现在既有行里（本计划新增断言刻意不依赖时钟），
  Windows/macOS/Linux 一致。
- **为什么头标签不再回退到窗口**：`citationWindow` 保证 `Window != nil ⇒ LineStart/LineEnd` 是有效 1 索引区间
  （`lineStart < 1` 直接判 `unavailable`），所以 TUI 删掉旧分支不会丢任何可达状态；前端 `sourceRange` 仍加 `hasRange` 守卫，
  只为让**外部/手搓记录**（`available: true` 且 `window` 有行但 `lineStart` 无效）落回「不写区间」而不是写出 `line 0`
  ——这与 TUI 的 `recallRangeLabel` 返回空串同义（对称）。
- **已知取舍**：`citationSource` 仍返回 `startLine/endLine`（交集）并被 `sourceRange` 的 `v-if` 前置条件使用；不删它们是为了
  不动 `lib/memoryRecall.ts`（Out of scope）且保持 615 的既有断言与 `SOURCE_CONTEXT_LINES` 语义（±2 上下文围绕交集）。
  若将来要「头部写声明区间、上下文围绕声明区间展开」，那是另一个计划（会改 `citationSource` 与 615 的用例）。
- **reviewer 必查点**：① 两端头部是否都只读声明区间（`grep` 计数见 Done criteria）；② 高亮/绘制是否仍由窗口决定
  （Go 的高亮断言 + 前端 `data-hit` 断言）；③ 后端 `citationWindow` 零改动；④ 615 的 18 条前端用例与 629 的 34 条
  `^TestMemoryRecall` 用例是否全绿（本计划只 +2）；⑤ 不可定位引用的头部行为未变（`lines 12-18` / 无 range 元素）。
- **回滚**：单提交回退即可。无数据/存储结构变更、无迁移、无 JSON 形状变更、无 i18n key 变更；回滚后两端回到
  「头部写交集」的旧行为，不产生遗留状态。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树（隔离副本）**：`python3 /tmp/memory-plans-gen/mktree.py /private/tmp/p631 --from-tree /private/tmp/memory-plans-gen/base/for-631 --go --fe`
  → `/private/tmp/p631`（canonical `/private/tmp/p631`）。作者在该树里读码、落块、跑全部命令；主检出只读、零写入
  （`git status --porcelain` 在计划目录外无改动；只创建了本计划文件）。**未**跑 `go clean -cache`，Go 用默认共享
  `GOCACHE`，`FOREBRAIN_HOME`/`GOTMPDIR` 指向树内。测完删除临时树（保留 `/tmp/memory-plans-gen/` 下的 `base/`、
  `replay.py`、`mktree.py`、`plans.json`）。
- **完整回放**：`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p631v` →
  `OK 631-recall-source-label-declared-range.md: edits=5 new_files=0 files=frontend/src/components/chat/MemoryRecallPopover.test.ts,frontend/src/components/chat/MemoryRecallPopover.vue,pkg/tui/recall_panel.go,pkg/tui/recall_panel_test.go`；
  回放结果与作者工作树四个文件逐字节相同（`diff -q` 全部 same）；`gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go` 无输出；
  `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- **红态验证（`--upto-block 2`，只有 Step 1 的两块测试）**：在干净副本 `/private/tmp/p631r`
  （`mktree.py /private/tmp/p631r --from-tree /private/tmp/memory-plans-gen/base/for-631 --go --fe`）上跑
  `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p631r --upto-block 2` →
  `OK 631-recall-source-label-declared-range.md: edits=2 new_files=0 files=frontend/src/components/chat/MemoryRecallPopover.test.ts,pkg/tui/recall_panel_test.go`：
  - Go（`Commands you will need` 第 2 条）：`exit=1`、`--- FAIL:` 恰 `1`、`--- PASS:` 恰 `1`、`no tests to run` `0`、`build failed` `0`
    （**编译通过**）。失败原文：
    `recall_panel_test.go:1987: Error: "  Cited                                                        Source  lines 12-14" does not contain "lines 10-14"`
    + `Messages: the Source head names the range the citation declared`（测试名 `TestMemoryRecallSourceHeadNamesTheCitedRange`）；
    另一条 `TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange` 在基线就 `--- PASS`（决策 4 的守卫）。
  - 前端（`Commands you will need` 第 7 条）：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  1 failed | 17 passed (18)`；
    失败原文 `AssertionError: expected 'lines 12-14' to be 'lines 10-14' // Object.is equality`（`MemoryRecallPopover.test.ts:600`）。
  - 两端都不是 build failed / no tests to run：Go 侧 `build failed` 计数 `0`、前端 `Test Files 1 failed (1)` 且 `17 passed`。
- **绿态验证（全量 5 块回放后，`/private/tmp/p631`，与 `/private/tmp/p631v` 同内容）**：
  - Go 焦点（第 1 条）：`exit=0`、`grep -c '^--- PASS:'` = `2`、`--- FAIL:` `0`、`no tests to run` `0`（两条 `--- PASS:` =
    `TestMemoryRecallSourceHeadNamesTheCitedRange`、`TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange`）。
  - `^TestMemoryRecall` 全组（第 3 条）：`exit=0`、`--- PASS:` = `36`、`--- FAIL:` `0`、`no tests to run` `0`（基线同一 `-run` = 34）。
  - 回归（第 4 条）：`exit=0`、`--- PASS:` = `91`、`--- FAIL:` `0`、`no tests to run` `0`（基线同一 `-run` = 89）。
  - 架构门禁（第 5 条）：`arch_exit=0`，包结果行 `ok github.com/forebrain-harness/forebrain-harness/pkg/architecture 2.855s`（计数 1）。
  - 全包 `./pkg/tui`（第 6 条）：`exit=0`，`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 236.163s`（无 FAIL）。
  - 前端焦点（第 8 条，隔离树里带 `--config vitest.scratch.mts`）：`vitest-exit=0`、`Test Files  1 passed (1)`、
    `Tests  18 passed (18)`（17 既有 + 1 新）、`FAIL` 行数 `0`。
  - 前端相邻回归（第 9 条，同上隔离树）：`vitest-exit=0`、`Test Files  2 passed (2)`、`Tests  98 passed (98)`。
  - `gofmt -l` 无输出；`go vet -tags fts5 ./pkg/tui` exit 0。
  - **`vue-tsc`（如实记录）**：在 `/tmp` 隔离树里 `(cd frontend && pnpm exec vue-tsc --noEmit --incremental false)` **exit 2**，
    但输出 381 行全部是隔离树环境缺件造成的既有错（`../ai-elements-vue/packages/**` 与 `src/components/*` 的
    `Cannot find module` / `TS7006`），**没有一行**指向 `MemoryRecallPopover.vue` 或 `MemoryRecallPopover.test.ts`
    （`grep -c MemoryRecallPopover` = `0`）；把两个文件换回基线版本在同一树里重跑，输出与错误行**逐行相同**
    （`diff` 无差异），证据：改动未引入任何新的类型错。执行器在备好 `node_modules` 软链的 worktree 里应按 Done criteria 得到
    `fe-tsc-exit=0`；若得不到，按 **STOP 7** 处理。
- **反证（mutation，4 组；都在 `/private/tmp/p631` 副本上改一处、跑测试、然后还原）**：
  1. **m1 把头部改回读窗口**（`pkg/tui/recall_panel.go` 的 `recallRangeLabel(record.LineStart, record.LineEnd)` →
     `recallRangeLabel(record.Window.StartLine, record.Window.EndLine)`）→ 双红：`TestMemoryRecallSourceHeadNamesTheCitedRange`
     报 `"  Cited                                                        Source  lines 12-14" does not contain "lines 10-14"`
     （`Messages: the Source head names the range the citation declared`）；`TestMemoryRecallUnavailableCitationHeadKeepsItsDeclaredRange`
     因该记录 `Window == nil` 而 panic（`invalid memory address or nil pointer dereference`）——这正说明旧分支为什么需要
     `Available && Window != nil` 守卫，也说明本计划删它是安全的（新代码只读 `record.LineStart/LineEnd`，无 nil 解引用）。
  2. **m2 前端 `sourceRange` 改读窗口**（`{ start: activeRecord.value.lineStart, end: activeRecord.value.lineEnd }` →
     `{ start: sourceWindow.value.startLine, end: sourceWindow.value.endLine }`）→ `Tests  1 failed | 17 passed (18)`，
     `AssertionError: expected 'lines 12-14' to be 'lines 10-14' // Object.is equality`。
  3. **m3 高亮改跟声明区间**（`cited := line.Number >= record.Window.StartLine && … <= record.Window.EndLine` →
     `record.LineStart` / `record.LineEnd`）→ `TestMemoryRecallSourceHeadNamesTheCitedRange` 红：
     `"…\x1b[1;38;5;110m10  line 10 body\x1b[0m" does not contain "\x1b[38;5;245m10\x1b[0m  line 10 body"`
     + `Messages: line 10 is context, not a cited line`（窗口仍决定高亮这条断言是有牙的）。
  4. **m4 把 `v-if="sourceRange"` 换回 `v-if="sourceWindow"`** → **无红**（`Tests  18 passed (18)`）：在**可达**记录上两者
     等价（不可定位的引用两者都为假）；但去掉 `hasRange` 守卫会让 `sourceRange == null` 的记录在渲染期抛
     `TypeError: Cannot read properties of null (reading 'start')`（评审手搓探针 `lineStart:0,lineEnd:0,available:true,window:{startLine:1,endLine:1,lines:[1]}` 实测），
     所以 `hasRange` 守卫**必须保留、不许简化**（它不是多余分支）；测试观测不到该差别，如实记录，不作为缺陷断言的证明。
- **测试片段三问自检结论**：
  - helper 签名实读：`recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel`、`recallPanelLayout(t, panel, width int) panelLayout`、
    `recallPlainLines(layout panelLayout) []string`、`lineWith(lines []string, want string) string`、`recallTestFixture() *memory.MemoryRecall`、
    `useANSI256ColorProfile(t)`（既有用例 `:486` 已用）、`stripANSI`、`displayLineWidth` 全部在基线树实读并沿用；
    前端 `panel(data = recall(), props = {})` 就在 describe 内，`summary()`/`summaryCitation()` 实读复用；
    `panelTitleStyle`/`panelGlyphStyle.Render` 的用法照既有 `TestMemoryRecallPanelDetailHighlightsCitedRange`（`:523-525`）。
  - fake/触发前置：Go 侧不造 fake，全部走真实 `buildUIPanel` → `layout` 绘制路径，夹具是 `memory.MemoryRecall` 值；
    前端走 `mount(MemoryRecallPopover)`（无 mock、无 stub，`enableAutoUnmount` 照旧），点第一行进详情后的 DOM 就是生产渲染。
  - 默认值不顶掉被测对象：`recallPanelFor(fixture, 0)` 的 `detail = 0` 是第 1 条召回（唯一引用、光标 0），不会因列表状态
    把 Source 头换掉；`recallPanelFor(recallTestFixture(), 2)` 是第 3 条（不可定位那条）的详情，正是守卫要的形状；
    前端 `panel(data)` 的默认 props（`surface: 'web'`, `projectLink: true`）只影响页脚链接，不影响 Source 头。
    新断言不依赖时钟（`17:10` 这类只出现在失败的探针输出里，测试不引用）。
- **未跑项及原因**：① `go test ./...` 全仓全量（单条 >3 分钟、数据卷余量紧张，按规则未跑；改动的 `./pkg/tui` 全包与
  `./pkg/architecture` 已跑）；② `./pkg/memory` 全量（本计划未改后端，只读核对 `citationWindow` 未动）；③ Windows / Linux
  真机（无平台分支）；④ 真机 TUI tmux 与真实浏览器 / VS Code webview 像素验收（本改动只换一个展示字段，绘制/挂载路径已由
  `recallPanelLayout` 与 `@vue/test-utils` 覆盖）；⑤ 隔离树里的 `vue-tsc` 未得到 `exit 0`（环境缺件，见上）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审结论 **REVISE**（1 MAJOR + 2 MINOR，均为文档/命令级、无回放块改动；仍 5 块、K_red=2、K_total=5，红/绿计数不变）：

1. **CR631-01（MAJOR，漂移检查第 4 条过期会误触 STOP 1）**：该条原把 `MemoryRecallPopover.test.ts` 的 `import { excerptOf } from '@/lib/memoryRecall'` 当外来改动。实际该 import 与 `excerptOf` 用例属 586 + 已于 `d8c3e842` 落 dev 的 Excerpt 修复，**在基线里、是预期状态**（`## Current state` 摘录即含它）。已重写该条：明确它是预期状态、不得据此触发 STOP 1，也不要据此改 Find 块或期望数字。
2. **CR631-02（MINOR，m4 措辞）**：m4（`v-if="sourceRange"`→`v-if="sourceWindow"`）在可达记录上等价，但去掉 `hasRange` 守卫会让 `sourceRange == null` 的记录在渲染期抛 `TypeError: Cannot read properties of null (reading 'start')`（评审手搓探针实测 `lineStart:0,lineEnd:0,available:true,window:{startLine:1,endLine:1,lines:[1]}`）。已改写为「等价只在可达记录上；`hasRange` 守卫必须保留、不许简化」。
3. **CR631-03（MINOR，`mktemp -d` 孤儿目录）**：14 处 Go 命令的 `FOREBRAIN_HOME="$(mktemp -d)"` 已统一改为树内 `FOREBRAIN_HOME="$PWD/.home"`（不改变任何判据）。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR631-01..03 全部 CLOSED，无新 finding：

- **CR631-01 CLOSED**：漂移检查该条已重写为「`MemoryRecallPopover.test.ts` 的 `import { excerptOf } from '@/lib/memoryRecall'` 与 `excerptOf({…})` 用例属 586 + 已随 `d8c3e842` 落 dev 的 Excerpt 修复，**已在基线里、是预期状态，不是漂移**……不得据此触发 STOP 1」；全文再无「出现该 import 先报告 / STOP 1」条款；`base/for-631` 事实未动（`grep -c excerptOf` = 2）。
- **CR631-02 CLOSED**：m4 条已改为「在可达记录上等价；去掉 `hasRange` 守卫会让 `sourceRange == null` 的记录在渲染期抛 `TypeError: Cannot read properties of null (reading 'start')`（探针 `lineStart:0,lineEnd:0,available:true,window:{startLine:1,endLine:1,lines:[1]}` 实测）→ `hasRange` 守卫**必须保留、不许简化**；测试观测不到该差别」。
- **CR631-03 CLOSED**：`grep -c 'mktemp -d'` = 1 且唯一命中在修订记录描述句里；13 条 Go 命令 + 1 处说明已改 `FOREBRAIN_HOME="$PWD/.home"`；评审在删掉 `.home` 的树里按计划原样实跑，红/绿判据照旧成立（该目录无需预建）。

评审复跑（focused，仅改文档/命令、块内容与第 1 轮同锚）：`--list-blocks` 仍 5 块、目标 ⊆ 4 个 In scope 文件；`Review rounds: 1`；STOP 1–7 闭合、无新增 `/Users/` 可执行硬编码；干净树 A `--upto-block 2` 红态 Go `1 FAIL / 1 PASS`（`recall_panel_test.go:1987`）+ FE `1 failed | 17 passed (18)`；干净树 B 全量 5 块绿 Go 焦点 2 PASS、`^TestMemoryRecall` 36 PASS、`head-declared=2 window-label=0 avail-branch=0 window-startline=2 func-test=35 it=18 sourcerange-vif=1`、`gofmt` 空。未跑（focused 未扩大，第 1 轮已跑）：`./pkg/tui` 全包（作者报 236.163s ok）、91 组合回归、`./pkg/architecture`、FE 焦点绿/相邻回归 98、`vue-tsc`（第 1 轮补软链后 exit 0）、mutation。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。两条焦点 2 PASS、`^TestMemoryRecall` 37 PASS、整包 `./pkg/tui` `ok 236.385s`、`pkg/architecture` `ok 2.728s`、前端 `vitest`（popover + chip）27 passed、`vue-tsc` 无输出；锚点全中（`head-declared` 2、`window-label` 0、`available-branch` 0、`window-startline` 2、`range-label-def` 1；Vue 侧 `sourceRange` 1、`v-if="sourceRange"` 1、新 `rangeLabel(sourceRange.start, sourceRange.end)` 1 且旧 `rangeLabel(sourceWindow.startLine, …)` 0、`memrec-src-range` span 仍在 1、`it(` 18）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-631-recall-source-label`，提交 `cb82efea`（`fix(recall): name the range a citation declared in the source head`）。
- **收口**：ff-only 落 dev `cb82efea`（未 push）；worktree/分支已删。
