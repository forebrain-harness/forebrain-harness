# Plan 629: TUI Recall 有界异步读取、错误保留与提示、打开中刷新与 resize 模式（F10 TUI 侧/F28/F30）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → focused 闭环评审 APPROVE；CR629-01..05 全部 CLOSED)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. Do not edit `plans/README.md` or this plan file (the reviewer
> maintains their status). Every code block below marked as an EDIT block is
> machine-replayable: apply it verbatim, in the order given, `Find` matching
> exactly once in the file at that moment.
>
> **Drift check (run first)**: `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/reducer.go pkg/tui/run.go`
> and read the code quoted in `Current state` below: `pkg/tui/recall_panel.go`'s
> `const recallSplitMinContentWidth`, `type memoryRecallPanelState`,
> `func (st *memoryRecallPanelState) stepCitation`,
> `func openMemoryRecallPanel`, `func refreshMemoryRecallFooter`,
> `func buildMemoryRecallPanel`, and `pkg/tui/run.go`'s
> `flushNotifications` / `idleNotifications` fields of `streamState`,
> `handlePaidTierNotification` / `case RunEndedMsg:` in `processUINotification`,
> `func closeUIPanel`, the `state.leaveAutoContinue()` … `SetViewingSession(next)`
> stretch of `switchStreamSession`, the tail of `func refreshSessionFooter`
> (the `refreshMemoryRecallFooter` line), the body of `func recallScrollSource`,
> and `pkg/tui/recall_panel_test.go`'s `import` block and file tail. Line numbers
> may move; the quoted text must match. A departure from `Current state` on the
> blocks this plan actually edits → STOP 1. Your worktree's starting HEAD is
> whatever `git rev-parse HEAD` prints in Step 0 item 1; it may be `7d193fea` or a
> later commit (e.g. after plan 625 merged), and anything already committed
> before it is neither drift nor an out-of-scope change — the Done boundary check
> is measured from that recorded SHA, not from `7d193fea`.
>
> **Depends on plan 625** (`plans/625-tui-recall-source-window-and-sanitize.md`,
> APPROVE) which itself depends on plan 617 (APPROVE). Expected and read as
> present in `Current state`: `memoryRecallPanelState.sourceTop` and its three
> resets, `recallSourceText` / `recallWrapSourceText` / `recallSourceColumn` /
> `recallTabStop`, the `width, scroll int` signature of `buildRecallSource`,
> `panelSide.scroll`, `panelLayout.sideTop|sideMaxScroll`, `panelSideWindow`'s
> 5th parameter, `func recallScrollSource` in `pkg/tui/run.go`, and 617's
> `room := tailStart - headLines - 1` in `pkg/tui/render.go`. This plan builds on
> exactly those and changes none of their semantics (the one line it changes in
> `recallScrollSource` is the clamp at its head). A clean worktree cut from
> `7d193fea` also lacks the Excerpt fix that landed on dev afterwards
> (`pkg/memory/recall.go`, `pkg/tui/recall_panel.go` 的 excerpt 循环,
> `frontend/src/lib/memoryRecall.ts` and their tests) — **expected**: this plan
> never edits `excerptOf`, any `pkg/memory` file, or the excerpt-rendering loop,
> and its `recall_panel.go` anchors are all outside that loop.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改 3 个文件的读取/状态/键夹取：recall 面板与页脚的读取从事件循环上同步挪到有界后台读取并经既有的 `NotifyUIMessage` → UI 通知通道回主循环（新增 1 个消息类型、1 个读状态机 `streamState.memoryRecallRead`、1 个循环处理函数 `handleMemoryRecallRead`）、失败保留同一会话的上一份数据并给面板一句固定文案、换会话时页脚计数随会话离开（清零）、打开期间随回合结束/换会话刷新、resize 后键位夹取；不改 `MemoryRecall`/`MemoryRecallSource` 接口、不改持久化结构、不写库、不加依赖、不加文件、不新增 SQL/schema；回滚 = 回退提交）
- **Depends on**: `plans/625-tui-recall-source-window-and-sanitize.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含派发简报说明的前置补丁：617 + 625 最终 20 块已回放，另加主树未提交的 Excerpt 修复）

## Owner decisions（本计划已定死的契约，不给执行器留二选一）

1. **读在后台、回答经既有 UI 通知通道回主循环**。`requestMemoryRecallRead(renderer, state)` 只在事件循环上调用：它把这一代（`seq`）记在 `streamState.memoryRecallRead`，用 `context.WithTimeout(context.Background(), memoryRecallReadTimeout)` 起一个 goroutine 调 `source.MemoryRecall(ctx, strings.TrimSpace(sessionID))`，结果装成 `memoryRecallReadMsg{seq, sessionID, recall, err}` 经 **`state.session.(interface{ NotifyUIMessage(any) }).NotifyUIMessage(...)`** 投回事件循环（与 `run.go:225` 给 approvalSink 接通知用的是同一个可选能力断言；生产的唯一 `Session` 是 `*ChatSession`，它实现了 `NotifyUIMessage`）。回主循环后由 `handleMemoryRecallRead(renderer, state, m)` 应用，`processUINotification` 里以 `if handleMemoryRecallRead(renderer, &state, m) { return }` 接入（与旁边 `handlePeerTreeCountNotification` 同型）。**非主 goroutine 只读 + 投递，绝不碰 `state`、面板或 renderer。**
2. **没有通知通道的会话（测试/嵌入者的 fake）就地有界读**：`state.session` 不实现 `NotifyUIMessage` 时，`requestMemoryRecallRead` 在同一处调用 `readMemoryRecall(source, sessionID)`（同一个 `memoryRecallReadTimeout` 上限）并立刻 `handleMemoryRecallRead`，因为没有别的回主循环的路。生产不会走这条（`*ChatSession` 有 `NotifyUIMessage`）。这条保证既有测试（`fakeSession`）与任何不自带通知的嵌入者行为不变。
3. **超时上限逐字**：`var memoryRecallReadTimeout = 3 * time.Second`（包级 var，与同包 `composerHintTimeout` / `skillPullTimeout` 同型，测试可暂改并 `t.Cleanup` 还原）。**不允许 `context.Background()` 裸调 `MemoryRecall`**：`pkg/tui/recall_panel.go` 里 `source.MemoryRecall` 只在两处被调用，两处都带 `WithTimeout` 的 ctx。启动时的页脚读取（`run.go` 的 `refreshMemoryRecallFooter(renderer, opts.Session, initialSessionID)`）**保持同步但有界**：那一刻事件循环与 `PrependUINotify` 都还不存在（`notifyUI` 无 sink 时丢弃），首帧页脚计数是计划 585 的契约。
   - **这个上限是硬的，取舍交 owner 知情**：采集器读一旦合法地超过 3 秒（大会话树、或计划 627 的窄查询尚未合入），行为从「慢一点但正确」变成「按失败上报」——页脚没有 `memories` 条目、开着的面板显示 `Could not read memory recall.`；读者再点一次或下一回合结束会重读。启动读保持同步，所以最坏情况下**首帧延迟最多 3 秒且期间没有任何进度反馈**（读者看到的是终端先停住、再出首帧）。本计划不改这个取舍：上限是一个数（`memoryRecallReadTimeout`），要换口径（例如放宽到 10 秒，或启动读也异步化但首帧先不带条目）只需改这一处。启动读之所以不去异步化：那一刻还没有回主循环的投递口（`PrependUINotify` 在 `run()` 后段才接线，`notifyUI` 无 sink 时直接丢弃），要改它就得把接线前移，会改变启动阶段「无 sink 时丢弃」的语义，超出本计划 In scope。
4. **代次（generation）与丢弃规则**：`reads.seq` 只在**真正发起一次读**时自增；`handleMemoryRecallRead` 先比 `msg.seq != reads.seq` → 直接丢弃（**不**动 `inflight`，否则会把在飞的新读错认成已结束）；再比 `msg.sessionID != state.sessionID` → 清 `inflight`/`cancel` 后丢弃（旧会话的结果永不画到新会话上）。
5. **同一时刻至多一个有界读取**：`reads.inflight` 为真时，新请求只置 `reads.again = true` 并返回（不增 `seq`、不起 goroutine）；当前读的答复被应用后，`again` 为真则立刻再发一轮。因此一串触发（回合结束 + 换会话 + 打开）最多叠一次读，不会堆 goroutine。
6. **取消**：`state.abandonMemoryRecallRead()`（`cancel()` + `inflight=false` + `again=false` + `seq++`，使在飞读的答复永远过期）在三个地方调用：① `closeUIPanel` 且 `state.panel.kind == memoryRecallPanelKind`（面板关闭/被 Esc 关掉/被 Ctrl+C 关掉都走它）；② `switchStreamSession` 换会话前（并顺带关闭仍开着的 recall overlay，它显示的是要离开的那个会话的数据）；③ 退出时（`quitRequested` 分支）不额外调用：读自带 3 秒上限，进程退出不等待它，迟到的答复落到没人读的队列里（见 Maintenance notes）。
   换会话那一段还要**把页脚计数清零**（`if renderer != nil { renderer.SetMemoryRecallCounts(0, 0) }`，紧跟放弃在飞读、关闭 recall overlay 之后、`state.sessionID = next` 之前）：页脚的 `memories M/N` 是那个会话自己的会话树读出来的数字，它随会话离开；新会话在**它自己的**第一次读回来之前页脚不显示条目，读失败也只保留「无」，不会把上一个会话的数字挂到新会话的页脚上（评审 CR629-01：只放弃在飞读的话，`memories 2/4` 会从 s-A 挂到 s-B 的页脚上，一次 3 秒超时、`ErrSessionNotOwned` 或采集器报错就会把它显示成 s-B 的账）。这不违背 decision 8 的「失败保留上一份」——那位「上一份」只在**同一个会话内**保留。
7. **加载态文案（逐字定稿，英文、无中点、不暴露内部）**：面板首次读未回来时画一行正文 `Reading memory recall…`（常量 `memoryRecallReadingLine`，`b.text(panelIndent, …, &panelHintStyle)`），提示行仍是 `esc to close`。面板在这期间 `state.panel.memoryRecall.recall == nil`、`entries == nil`、`detail == -1`：键不 panic（`accept`/`open`/`applyMemoryRecallClick` 都按越界返回，`back` 直接关面板）。
8. **错误保留与提示（F28）**：
   - 面板：读失败（`err != nil` 或 `recall == nil`）时**保留**上一份成功数据（`recall`/`entries`/`panel.cursor` 一个字不动），并在标题下加一行正文固定文案 `Could not read memory recall.`（常量 `memoryRecallErrorNotice`）；面板里**不**出现底层 error 文本、内部字段名、JSON 或工具名。下一次成功的读把它清掉（`replace` 清 `notice`）。首次读就失败的面板没有数据可留：照样开着，只画这一句。
   - 页脚：读失败时**不动**页脚计数（保留**本会话**上一份，与"读取失败 ↔ 什么都没召回"区分开；换了会话则计数已在 switch 时清零，见 decision 6，因此不会跨会话保留）；成功且 `Counts.Recalled >= 1` 才 `SetMemoryRecallCounts(cited, recalled)`；成功且 `Recalled < 1` 仍 `SetMemoryRecallCounts(0, 0)`（条目消失，与今天一致）；会话没有 `MemoryRecallSource` 能力（类型断言失败）仍 `SetMemoryRecallCounts(0, 0)`——那是能力判定，不是读取失败。
   - 面板打开读成功但 `Counts.Recalled < 1` → `closeUIPanel` + `renderComposerWithState`（**保持原行为**：什么都没召回的会话，点页脚条目等于什么都没发生，页脚也随之无条目）。
9. **打开面板（`openMemoryRecallPanel`）的顺序**：守卫不变（`renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0` 或会话不支持 `MemoryRecallSource` 就返回）→ `setUIPanelActive(true)` → 装上 `recall == nil` 的"读取中"面板（`top: true`、`newMemoryRecallPanelState(nil)`）→ **先 `drawUIPanel` 再 `requestMemoryRecallRead`**（读者立刻看到面板与 `Reading memory recall…`，读再开始）。
10. **打开期间刷新（F30 数据面）的触发点**：`processUINotification` 的 `case RunEndedMsg:` → `requestMemoryRecallRead(renderer, &state)`（回合结束：模型读过的快照与它引用的记录都已经落盘）；`switchStreamSession` 换会话后 → `requestMemoryRecallRead(renderer, state)`；启动 → 仍由 `run.go:156` 的 `refreshMemoryRecallFooter` 同步有界读。`refreshSessionFooter` 里那 3 行 `refreshMemoryRecallFooter` 调用**删除**（循环不再在回合边界同步读，那条读由上面两处异步承担）。
11. **刷新替换策略（`memoryRecallPanelState.replace`）**：按新 `recall` 重建 `entries`（顺序仍由 `newMemoryRecallPanelState` 决定）；`detail >= 0` 时按**entry ID** 找回同一条目：找回 → `detail` 指向它、`panel.cursor`（引用光标）夹到新引用数内（`clampInt(cursor, 0, len(citations)-1)`）；找不回 → `detail = -1` 回列表、`panel.cursor = clampInt(旧 detail, 0, len(entries)-1)`；本来在列表 → `panel.cursor = clampInt(panel.cursor, 0, len(entries)-1)`。无论哪种情形 `sourceTop` 复位为 `-1`（回到跟随新读的引用行）、`notice` 清空。
12. **resize 夹取（F30 状态面）**：`recallScrollSource` 先把读者位置夹进**当前布局**再走一步：`top := layout.sideTop`；若 `st.sourceTop >= 0` 则 `top = clampInt(st.sourceTop, 0, layout.sideMaxScroll)`；再 `st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)`。因此终端变高/变宽后 `sideMaxScroll` 变小，按一次 `↑`/`↓` 会从**屏上正在显示的行**挪一行（不再被一个已经越界的旧 `sourceTop` 吃掉——探针里那条键是死键）。`r.overlayScrollOffset` 由既有 `paintViewportLocked` 的 `layout.top` 夹取（探针实测 13 → 0，本计划不改 reducer.go）；列表屏的光标由 `memoryRecallCursor` + `replace` 夹取；`st.detail` 由 `replace` 复位。
13. **分栏↔堆叠**：`width-viewportRightPadding < recallSplitMinContentWidth` 的堆叠态下 `st.sourceTop` **不**被动（它是分栏 Source 栏的位置，加宽回来继续用），滚动键仍走 `renderer.ViewportScrollOverlay`（625 契约不变）；加宽回分栏时 `panelSideWindow` 与 `recallScrollSource` 都会按新的 `sideMaxScroll` 夹取。
14. **本计划刻意保留的限制（不越界）**：**纯 resize 触发的重绘（期间没有任何按键）仍用上一次 `buildUIPanel` 构建的面板结构**——`drawUIPanel` 在 `pkg/tui/render.go`，`ViewportResize` 重绘的是安装时的 `r.overlayPanel`（`slashPanel` 是构建期快照，分栏/堆叠是构建期决定，所有面板同此）；要即时重排得在 `render.go` 给 `Renderer`/`slashPanel` 加重建钩子，**不在本计划 In scope**。读者下一次按键（含 `↑`/`↓`）或下一次鼠标事件时循环重建面板，此时模式、行、滚动与光标都按本计划第 11/12/13 条正确。这一条在 Maintenance notes 里写明了最小后续改法与原因。
   - **口径（评审 CR629-02 定死）**：本计划对 F30 只固定**状态层与按键层**——① 打开期间随数据刷新（decision 10/11）；② resize 之后的第一下滚动键从屏上那一行走一格、不再被越界的旧 `sourceTop` 吃掉（decision 12）；③ 滚动/光标/详情的夹取（decision 11/12/13）；④ 分栏↔堆叠的切换**发生在下一次重建面板时**（任何一次按键/鼠标事件），那一刻模型、行、滚动与光标一致。**纯 resize 的即时重排不在本计划**（`drawUIPanel` 是按宽度构建 `slashPanel` 的安装点，`ViewportResize` 只重绘已装的面板；peers/anchors/btw/status 全同此，是 renderer 级属性、与 recall 无关）。因此 Done criteria 与评审记录里不得把本计划当作「F30 resize 全闭」的证据。

## Why this matters

回忆面板是读者核对「这一轮到底把哪些记忆塞进上下文、模型又引用了哪几行」的唯一 TUI 窗口，而它的数字与行都来自采集器读本会话树已落盘的行（`memory_recall` 相关表 + 冻结 manifest）。今天有三件事同时不对：① 点开它、以及每次回合结束刷新页脚时，采集器读都在**事件循环上同步跑**，`context.Background()` 既没有截止时间也没有取消——采集器读慢几百毫秒时终端整体冻结，读者不知道发生了什么，读完之前的任何输入都不响应；② 读取失败时两端都**静默归零**：点页脚条目什么也不出现（像是点了没反应），页脚 `memories M/N` 直接消失（像是本会话什么都没召回），读者拿到的是假事实；③ 面板打开后只取一次数据，回合结束后页脚已经是新数字、面板还是旧数字，读者读到的是自相矛盾的两份账；而终端变高/变宽后，Source 栏里已经越界的旧滚动位置会把第一次 `↑` 吃掉。修后：面板与页脚的数字来自同一次有界读取、读在后台跑且可被关闭/换会话取消、失败时保留同一会话的上一份数字并明说、换会话时旧数字随会话离开、面板跟着会话刷新、resize 后的第一下键就动一格（从屏上那一行走）。**纯 resize 的即时重排不在本计划（Owner decision 14）**：分栏/堆叠是安装面板时的构建期决定，本计划只固定状态/按键层，以及分栏↔堆叠切换发生在下一次重建面板时——所以本计划不是「F30 resize 全闭」的证据。

## Root cause and evidence（发现编号 F10 TUI 侧 / F28 / F30）

### 因果链 1（F10 TUI 侧：事件循环上的同步无界读）

1. `pkg/tui/recall_panel.go` 的 `func openMemoryRecallPanel(renderer *Renderer, state *streamState)`（基线 `:275`）第 283 行直接 `recall, err := source.MemoryRecall(context.Background(), state.sessionID)`；调用者是 `pkg/tui/run.go` 的 `func (s *streamState) handleMouse`（`:3050-3053`：`if s != nil && click.memoryRecall { openMemoryRecallPanel(renderer, s) }`），也就是**主事件循环**。`context.Background()` 没有 deadline、`Done()` 为 nil：读到多久就冻结多久，无法取消。
2. 同文件 `func refreshMemoryRecallFooter(renderer *Renderer, session Session, sessionID string)`（基线 `:304`）第 313 行同样 `source.MemoryRecall(context.Background(), strings.TrimSpace(sessionID))`；它由 `refreshSessionFooter`（`pkg/tui/run.go:6551`）调用，而 `refreshSessionFooter` 在 `run.go` 的 2322/2451/4797/4833/6467/6499 被调用（会话切换、回合两端、slash 结果）——都在主循环上。
3. 采集器侧（`ChatSession.MemoryRecall`，`pkg/tui/chat_slash.go:1433`）每次构造 collector 并读会话树的持久化行，耗时随会话树规模增长。计划 627 已经把查询收窄，TUI 侧这条同步读仍在。
4. 状态机缺失：`memoryRecallPanelState` 只有 `recall/entries/detail/sourceTop`，没有代次、在飞标记、取消函数或错误位；`streamState` 里也没有任何 recall 读状态。因此「丢弃过期结果」「至多一个在飞」「关闭/换会话取消」都没有载体。

**复现（作者在 `/tmp` 隔离树实跑，基线代码未改；探针 session 包住 `fakeSession` 只覆盖 `MemoryRecall`，用一个 channel 卡住读）**

- 探针 `TestProbe629OpenBlocksTheLoop`：`openMemoryRecallPanel` 在读被卡住时不返回（200ms 后仍在阻塞），读到的 ctx 原文：
  `PROBE ctx hasDeadline=false when=0001-01-01 00:00:00 +0000 UTC done=<nil>`
  `PROBE panel after read = true`（放开 channel 后面板才出现——读期间屏幕上什么也没有）。

### 因果链 2（F28：失败静默、计数被清零）

1. `openMemoryRecallPanel` 基线 `:284`：`if err != nil || recall == nil || recall.Counts.Recalled < 1 { return }`——**错误与"什么都没召回"走同一条静默 return**。读者点了页脚 `memories 2/4`，采集器报错，屏幕上不发生任何事，也没有任何提示。
2. `refreshMemoryRecallFooter` 基线 `:314-316`：`if err != nil || recall == nil { renderer.SetMemoryRecallCounts(0, 0); return }`——一次失败的读把页脚计数清零。`memoryRecallFooterSegment` 在 `recalled < 1` 时不画条目，于是失败表现为「`memories 2/4` 凭空消失」，读者只能读成"本会话没有召回任何记忆"。
3. 面板侧没有错误位：`memoryRecallPanelState` 没有 `notice` 字段，`buildMemoryRecallPanel` 只画「有数据」与「没数据就只画提示行」两种，没有"上次读失败"的表达。

**复现（同上隔离树，基线）**

- 探针 `TestProbe629FooterFailureZeroesCounts`（先成功读 2/4，再让读失败）原文：
  `PROBE after success counts={Cited:2 Recalled:4} footer="opencode-go/deepseek-v4.1-flash max memories 2/4 ⇄ 1 … 75%/1M"`
  `PROBE after failure counts={Cited:0 Recalled:0} footer="opencode-go/deepseek-v4.1-flash max ⇄ 1 …" span={row:-1 startCol:0 endCol:0}`（条目消失，命中区变成 `-1`）。
- 探针 `TestProbe629OpenFailureShowsNothing`（采集器返回 error）原文：`PROBE panel after failed open = <nil>`（点开面板等于没发生）。

### 因果链 3（F30：打开中不刷新 + resize 后越界的旧位置）

1. `panel.memoryRecall.recall` 只在 `openMemoryRecallPanel` 取一次；`refreshMemoryRecallFooter` 只 `SetMemoryRecallCounts`，从不触碰已开面板。于是回合结束后页脚与面板各说一套。
2. `memoryRecallPanelState.sourceTop` 只在 `open`/`stepCitation`/`applyMemoryRecallClick` 复位为 `-1`，以及 `recallScrollSource`（`pkg/tui/run.go:7559`）里按 `clampInt(top+step, 0, layout.sideMaxScroll)` 夹取——但 `top` 取自 `st.sourceTop` 本身，**不先夹到新布局**。终端变高（或变宽，折行变少）后 `sideMaxScroll` 变小，`st.sourceTop` 仍是旧的大值：`panelSideWindow` 画的时候会夹（`sideTop`），读者看到的位置已经合法，可 `st.sourceTop` 没被修正，下一次按键 `clampInt(旧值+step, 0, 新 max)` 仍等于新 `max` ——**那一下键是死键**（屏上没有任何变化）。
3. `r.overlayScrollOffset`（堆叠态 body 的滚动）在 `paintViewportLocked` 里被 `layout.top` 夹取（探针证实 13 → 0），这一半本来就是对的，本计划不改 `reducer.go`。
4. 探针还测到一个**超出本计划 In scope 的面板结构陈旧**（见 Owner decision 14，与所有 overlay 面板共有）：`buildUIPanel` 在安装时按当时的宽度决定分栏/堆叠，纯 resize 重绘不会重建。

**复现（同上隔离树，基线）**

- 探针 `TestProbe629PanelGoesStaleAfterFooterRefresh`（打开 4 recalled / 2 cited，随后采集器多召回 1 条并多引用 1 条，再刷页脚）原文：
  `PROBE footer counts={Cited:3 Recalled:5} panel counts={Recalled:4 Cited:2 CitedPercent:50} entries=4` —— 页脚说 3/5，面板还写 2/4（3 行不同账）。
- 探针 `TestProbe629ResizeHeightShrinksSideMax`（120×24 把 Source 栏滚到底，再拉高到 120×40）原文：
  `PROBE before=9 sideMaxScroll=1 sideTop=1`
  `PROBE after one up: sourceTop=1 (was 9, sideMaxScroll=1)` —— 读者屏上早已停在 `sideTop=1`，按一次 `↑` 的终点还是 1：**死键**（期望是从屏上那一行再往上走一格 = 0）。
- 探针 `TestProbe629ResizeDoesNotRebuildPanel`（120 列开详情，`ViewportResize` 到 60 列）原文（节选）：
  `PROBE narrow-after-resize[6]="> 20:21  main  lines 8-9         8      indented body of l" width=58`
  `PROBE narrow-rebuilt[6]="   6      indented body of line 06 with a run of words "`
  —— resize 重绘把 120 列构建的两栏压进 58 格、Source 行被砍；同宽重建才会按堆叠态画出完整行。这条即 Owner decision 14 的已知限制。
- 探针 `TestProbe629StackedBottomThenWiden`（60 列 body 滚到底 → 加宽到 120 再 `drawUIPanel`）原文：
  `PROBE narrow offset=13` / `PROBE wide offset after draw=0` —— `overlayScrollOffset` 的夹取本来就成立（本计划不动它）。

### 竞争解释与排除

- 「`context.Background()` 没事，采集器很快」——不成立：采集器读的是本会话树持久化的行（快照 + 引用记录），耗时随树增长；同一份读取在 Web/VS Code 侧已被审计列为 F10（计划 627 收窄查询），TUI 侧这通调用既无 deadline 也无取消，采集器一旦卡住终端就永久冻结（探针：`hasDeadline=false`、`done=<nil>`）。
- 「失败清零是对的，读数就该反映真相」——不成立：`err != nil` 与"什么都没召回"是两件事，清零后读者看到的是"没有记忆被召回"这个**假事实**（探针：页脚条目连命中区一起消失）。审计 F28 要的是保留上一份 + 明说。
- 「打开面板不刷新也能接受，重开一次就行」——不成立：页脚与面板是同一屏上的两份数字，`memories 3/5` 与面板里 `2 cited / 4 recalled` 同时可见（探针原文），面板还提供读者点开的详情与引用，陈旧的那份正是被追问的那份。
- 「resize 后死键是 `panelSideWindow` 的夹取没生效」——不成立：画是对的（`sideTop=1`），错在 `st.sourceTop` 没被修正，死键出在 `recallScrollSource` 用它算下一步（探针原文 `sourceTop=1 (was 9 …)`）。
- 「resize 的模式陈旧应当在 `recall_panel.go` 里修」——不成立：模式是 `buildUIPanel` 在**安装时**决定的 `slashPanel` 结构（`render.go`），`ViewportResize` 只重绘已安装的 `slashPanel`；本计划 In scope 不含 `render.go`，故按 Owner decision 14 记录并留后续（探针给出了精确对比）。

## Current state

目标文件角色：`pkg/tui/recall_panel.go` 是只读回忆 overlay（列表/详情/Source 块/键与点击语义，计划 585 + 625 的成果）；`pkg/tui/run.go` 是事件循环（`processUINotification`、`handleMouse`、`closeUIPanel`、`switchStreamSession`、`refreshSessionFooter`、`recallScrollSource`、`streamState`）；`pkg/tui/recall_panel_test.go` 是 `recall_panel.go` 的配对测试文件；`pkg/tui/reducer.go` 在 In scope 清单里但**本计划无需改动**（`overlayScrollOffset` 的夹取已由既有 `paintViewportLocked` 的 `layout.top` 完成，探针实测证实；读状态机放在 `streamState`）。以下全部是作者在基线树（`7d193fea` + 617 + 625）上实读的逐字摘录。

- `pkg/tui/recall_panel.go` 的 `recallSplitMinContentWidth` 与其后的 `type memoryRecallPanelState`（本计划在常量后加三个常量/变量、在结构里加 `notice string`）：
  ```go
  const recallSplitMinContentWidth = 60

  // memoryRecallPanelState is the overlay's view state: the collector's answer,
  // the list's row order, the entry open on the detail (-1 on the list) and where
  // the reader scrolled that detail's Source block to.
  type memoryRecallPanelState struct {
  	recall  *memory.MemoryRecall
  	entries []memory.RecalledEntry
  	detail  int
  	// sourceTop is the Source block's first body row below its heading, -1
  	// while the block still slides to keep the cited lines on screen.
  	sourceTop int
  }
  ```
- `pkg/tui/recall_panel.go` 的 `func (st *memoryRecallPanelState) stepCitation` 收尾（本计划在这里追加 `replace` 与 `fail` 两个方法）：
  ```go
  	st.sourceTop = -1
  }

  // memoryRecallCursor is the panel's cursor clamped onto the rows on screen.
  func memoryRecallCursor(panel *uiPanel, rows int) int {
  ```
- `pkg/tui/recall_panel.go` 的 `func openMemoryRecallPanel` 与 `func refreshMemoryRecallFooter`（基线 `:269-319`，本计划整体改写：前者变成"装面板 → 画 → 请求读"，后者变成有界同步读并保留计数）：
  ```go
  func openMemoryRecallPanel(renderer *Renderer, state *streamState) {
  	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
  		return
  	}
  	source, ok := state.session.(MemoryRecallSource)
  	if !ok {
  		return
  	}
  	recall, err := source.MemoryRecall(context.Background(), state.sessionID)
  	if err != nil || recall == nil || recall.Counts.Recalled < 1 {
  		return
  	}
  	// Opening the overlay re-reads the view, so the entry the reader clicked
  	// states the counts the panel is about to show.
  	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
  	setUIPanelActive(true)
  	state.panel = &uiPanel{
  		kind:         memoryRecallPanelKind,
  		top:          true,
  		memoryRecall: newMemoryRecallPanelState(recall),
  	}
  	drawUIPanel(renderer, state)
  }

  // refreshMemoryRecallFooter recomputes the footer's memories entry from the
  // session's own recall view. …
  func refreshMemoryRecallFooter(renderer *Renderer, session Session, sessionID string) {
  	if renderer == nil || session == nil {
  		return
  	}
  	source, ok := session.(MemoryRecallSource)
  	if !ok {
  		renderer.SetMemoryRecallCounts(0, 0)
  		return
  	}
  	recall, err := source.MemoryRecall(context.Background(), strings.TrimSpace(sessionID))
  	if err != nil || recall == nil {
  		renderer.SetMemoryRecallCounts(0, 0)
  		return
  	}
  	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
  }
  ```
- `pkg/tui/recall_panel.go` 的 `func buildMemoryRecallPanel` 头部（本计划加「读取中」与「notice」两条正文行）：
  ```go
  func buildMemoryRecallPanel(b *panelBuilder, panel *uiPanel, width int) {
  	b.title("Memory recall")
  	var state *memoryRecallPanelState
  	if panel != nil {
  		state = panel.memoryRecall
  	}
  	if state == nil || state.recall == nil {
  		b.hint("esc to close")
  		return
  	}
  	if state.detail >= 0 && state.detail < len(state.entries) {
  		buildMemoryRecallDetail(b, panel, state, width)
  		return
  	}
  	buildMemoryRecallList(b, panel, state, width)
  }
  ```
- `pkg/tui/run.go` 的 `streamState` 末尾两个字段（本计划在 `idleNotifications` 后加 `memoryRecallRead memoryRecallReads`）：
  ```go
  	flushNotifications func(ctx context.Context)
  	idleNotifications  func() <-chan struct{}
  }
  ```
- `pkg/tui/run.go` 的 `processUINotification` 里逐条 handler 的收尾与 `reducer.Reduce`（本计划在 `handlePaidTierNotification` 之后插入 `handleMemoryRecallRead`，并在 `case RunEndedMsg:` 里加一次刷新请求）：
  ```go
  		if handlePaidTierNotification(renderer, &state, m) {
  			return
  		}
  		ev := reducer.Reduce(m)
  ```
  ```go
  		case RunEndedMsg:
  			state.refreshAgentRoster(&reducer)
  			rosterChanged = true
  ```
- `pkg/tui/run.go` 的 `func closeUIPanel`（本计划在 `cancelLSP` 之后关闭 recall 面板的在飞读）：
  ```go
  func closeUIPanel(renderer *Renderer, state *streamState) {
  	setUIPanelActive(false)
  	if state.panel != nil {
  		if state.panel.cancelMCP != nil {
  			state.panel.cancelMCP()
  		}
  		if state.panel.cancelLSP != nil {
  			state.panel.cancelLSP()
  		}
  	}
  	state.panel = nil
  	if renderer != nil {
  		renderer.EndOverlay()
  	}
  }
  ```
- `pkg/tui/run.go` 的 `switchStreamSession` 里换会话那三行（本计划在它前面放弃在飞读 + 关掉 recall overlay，在 `SetViewingSession(next)` 之后为新会话发起一次读）：
  ```go
  	state.leaveAutoContinue()
  	state.sessionID = next
  	// The event funnel gates painting on the conversation being looked at,
  	// so the switch has to re-point it together with the surface.
  	state.session.SetViewingSession(next)
  ```
- `pkg/tui/run.go` 的 `refreshSessionFooter` 尾段（本计划删掉其中那 3 行 recall 刷新）：
  ```go
  	// The footer's memories entry is read from this session tree's persisted
  	// rows, so it moves with them: a session load and the two ends of a turn
  	// are exactly when those rows can have changed (plan 585).
  	refreshMemoryRecallFooter(renderer, session, sessionID)
  	if !modelMoved {
  		return
  	}
  ```
- `pkg/tui/run.go` 的 `func recallScrollSource` 主体（625 的成果；本计划只改它的夹取那几行）：
  ```go
  	st := panel.memoryRecall
  	p := buildUIPanel(panel, "", width)
  	layout := p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(termHeightOrDefault())-1, 0, false)
  	top := st.sourceTop
  	if top < 0 {
  		top = layout.sideTop
  	}
  	st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)
  }
  ```
- `pkg/tui/recall_panel_test.go` 的 `import` 块（本计划加 `errors`、`sync`、`time`）与文件末尾（最后一个测试的收尾 4 行是块 2 的锚）：
  ```go
  import (
  	"context"
  	"encoding/json"
  	"fmt"
  	"os"
  	"path/filepath"
  	"strings"
  	"testing"

  	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
  	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
  	"github.com/forebrain-harness/forebrain-harness/pkg/run"
  	"github.com/forebrain-harness/forebrain-harness/pkg/state"
  	"github.com/mattn/go-runewidth"
  	"github.com/stretchr/testify/require"
  )
  ```
  ```go
  	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[31m", "the excerpt's own colour must not reach the terminal")
  	require.NotContains(t, strings.Join(excerpt.lines, "\n"), "\x1b[K", "the excerpt's own erase-to-end-of-row must not reach the terminal")
  	require.Contains(t, strings.Join(recallPlainLines(excerpt), "\n"), "excerpt red alert tailcut")
  }
  ```
- 测试里会复用的既有 helper（全部在基线树实读，签名如下）：`recallTestFixture()`（4 recalled / 2 cited 的夹具，`memory.MemoryRecall`）、`recallPanelFor(recall *memory.MemoryRecall, detail int) *uiPanel`、`recallPanelLayout(t *testing.T, panel *uiPanel, width int) panelLayout`、`recallPlainLines(layout panelLayout) []string`、`recallLongSourceFixture(lines, citedFrom, citedTo int) *memory.MemoryRecall`（20 行 4 空格缩进超宽快照 + 1 条引用）、`memoryRecallFooterScreen(t *testing.T, width, height int) *Renderer`（`newPlanDrawerScreen` + 页脚 `memories 2/4` + `⇄ 1`）、`repaintPeerPanelScreen(r *Renderer)`（`reducer_test.go`）、`newPlanDrawerScreen(t, width, height)` / `newPlanDrawerScreenWithOut`（`plan_drawer_test.go:526/534`，内部 `setForcedTermSize` + `EnableViewportMode`）、`setForcedTermSize(width, height int)`（`render_test.go:2260`，测试专用）、`stripANSI`（`chat_session_test.go`）。
- `pkg/tui/run_test.go` 的 `fakeSession`（**不改它**，本计划只在 `recall_panel_test.go` 里包一层）：`type fakeSession struct{ mu sync.Mutex; … }`，`func (f *fakeSession) MemoryRecall(_ context.Context, _ string) (*memory.MemoryRecall, error) { f.memoryRecallCalls++; return f.memoryRecall, nil }`，`func (f *fakeSession) PrependUINotify(fn func(any)) { … }`。它**没有** `NotifyUIMessage`，所以新测试的 `recallReadSession` 自己加一个（Owner decision 1 的那条断言）。
- 既有入口先例：`pkg/tui/run.go:225` `if notifier, ok := opts.Session.(interface{ NotifyUIMessage(any) }); ok { approvalSink.notify = notifier.NotifyUIMessage }`；`pkg/tui/chat_session.go:4178` `func (s *ChatSession) NotifyUIMessage(msg any)`（→ `notifyUI` → 序列化 dispatcher → `PrependUINotify` 注册的 `notifyQ.Push(scopedUINotification(session, m))`，在 `run.go:754` 接线）；`pkg/tui/run.go:321` `go watchPeerTreeCount(ctx, opts.Session, notifyQ)`（后台生产者经队列回主循环的先例）；`pkg/tui/run.go:7417` `refreshProcesses`（`/processes` 面板读失败时保留屏幕上的行并给一句话——F28 的同型先例）。
- 项目约定：`gofmt -l` 必须无输出；Conventional Commits（`fix(tui): …`）+ `git commit -s` + footer `Executed-by: qkey/deepseek-flash@max`；文案英文短句、全小写提示行（`b.hint` 会转小写）、**不得用中点 `·`**、不暴露内部字段/JSON/工具名；新 Git 文件名最多 2 个下划线（本计划不新建文件）；纯字符串/整数逻辑，无平台分支，macOS/Windows/Linux 一致。

## Commands you will need

在 worktree 根目录执行；先 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（若派发方已给等价环境按派发方为准），所有 `go test` 带 `CGO_ENABLED=1`、`-tags fts5`、`-count=1`、`FOREBRAIN_HOME="$(mktemp -d)"`。

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/run.go` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` | exit 0，无输出 |
| 焦点测试（10 个新测试） | 下方代码块第 1 条 | exit 0，`grep -c '^--- PASS:'` 恰 10、`grep -c '^--- FAIL:'` 0、`grep -c 'no tests to run'` 0 |
| 红态（Step 1 后、生产未修，5 个新测试） | 下方代码块第 2 条 | exit 非 0，`--- FAIL:` 恰 5、`--- PASS:` 0、`no tests to run` 0、`build failed` 0（**断言红，非编译红**） |
| `^TestMemoryRecall` 全组（34） | 下方代码块第 3 条 | exit 0，`--- PASS:` 恰 34、`--- FAIL:` 0、`no tests to run` 0 |
| 回归（面板/overlay/回忆面板 79 既有 + 10 新 = 89） | 下方代码块第 4 条 | exit 0，`--- PASS:` 恰 89、`--- FAIL:` 0、`no tests to run` 0 |
| 架构门禁 | 下方代码块第 5 条 | `arch_exit=0`，且包结果行计数 = 1 |
| 全包 | 下方代码块第 6 条 | `ok`（约 4 分钟；作者实跑 `ok … 235.549s`，无 FAIL） |
| 竞态（可选但建议） | 下方代码块第 7 条 | exit 0，`--- PASS:` 恰 11、`grep -c 'WARNING: DATA RACE'` 0 |

```bash
# 1) 焦点：10 个新测试（两次 3 秒等待只在红态发生；绿态 <0.1s）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallOverlayOpensWithoutWaitingForTheRead$|^TestMemoryRecallOverlayCloseCancelsTheReadInFlight$|^TestMemoryRecallFooterFailureKeepsTheEntry$|^TestMemoryRecallResizeClampsTheSourcePane$|^TestMemoryRecallSessionSwitchDropsTheFootersFigures$|^TestMemoryRecallOverlayAnswerFillsThePanel$|^TestMemoryRecallReadTimeoutAndFailureKeepTheFigures$|^TestMemoryRecallOverlayRefreshWhileOpen$|^TestMemoryRecallCloseAndStaleAnswersAreDropped$|^TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures$' -count=1 -v > /tmp/p629_focus.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p629_focus.log; grep -c '^--- FAIL:' /tmp/p629_focus.log; grep -c 'no tests to run' /tmp/p629_focus.log

# 2) 红态（只在 Step 1 的两块就位时跑）：5 个用例都应 FAIL
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecallOverlayOpensWithoutWaitingForTheRead$|^TestMemoryRecallOverlayCloseCancelsTheReadInFlight$|^TestMemoryRecallFooterFailureKeepsTheEntry$|^TestMemoryRecallResizeClampsTheSourcePane$|^TestMemoryRecallSessionSwitchDropsTheFootersFigures$' -count=1 -v > /tmp/p629_red.log 2>&1; echo "exit=$?"; grep -c '^--- FAIL:' /tmp/p629_red.log; grep -c '^--- PASS:' /tmp/p629_red.log; grep -c 'no tests to run' /tmp/p629_red.log; grep -c 'build failed' /tmp/p629_red.log

# 3) 回忆面板全组（34 个顶层用例）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall' -count=1 -v > /tmp/p629_recall.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p629_recall.log; grep -c '^--- FAIL:' /tmp/p629_recall.log; grep -c 'no tests to run' /tmp/p629_recall.log

# 4) 回归：面板/overlay/回忆面板（79 既有 + 10 新 = 89 个顶层用例）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run '^TestMemoryRecall|^TestOverlay|^TestPanel|^TestSlashPanel|^TestMemoriesPanel|^TestHandleMouse|^TestPeerTreePanel|^TestSessionAnchorPanel' -count=1 -v > /tmp/p629_regress.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p629_regress.log; grep -c '^--- FAIL:' /tmp/p629_regress.log; grep -c 'no tests to run' /tmp/p629_regress.log

# 5) 架构门禁（机器判据：退出码 + 包结果行计数；`ok` 与包路径之间是空白字符，不要写字面 \t）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 > /tmp/p629_arch.log 2>&1; echo "arch_exit=$?"; grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/p629_arch.log | wc -l

# 6) 全包 ./pkg/tui（约 4 分钟；后台跑或单独一条命令，别和别的编译并发）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -timeout 30m > /tmp/p629_fullpkg.log 2>&1; echo "exit=$?"; tail -2 /tmp/p629_fullpkg.log

# 7) 竞态（新测试 + 既有的打开用例；约 1 分钟编译）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/tui -run '^TestMemoryRecallOverlayOpensWithoutWaitingForTheRead$|^TestMemoryRecallOverlayCloseCancelsTheReadInFlight$|^TestMemoryRecallFooterFailureKeepsTheEntry$|^TestMemoryRecallResizeClampsTheSourcePane$|^TestMemoryRecallSessionSwitchDropsTheFootersFigures$|^TestMemoryRecallOverlayAnswerFillsThePanel$|^TestMemoryRecallReadTimeoutAndFailureKeepTheFigures$|^TestMemoryRecallOverlayRefreshWhileOpen$|^TestMemoryRecallCloseAndStaleAnswersAreDropped$|^TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures$|^TestMemoryRecallOverlayOpensFromFooterClick$' -count=1 -v > /tmp/p629_race.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/p629_race.log; grep -c 'WARNING: DATA RACE' /tmp/p629_race.log
```

fresh worktree 准备（若派发方给的 worktree 里 `pkg/gateway/dist` 只有 `.gitkeep`、`third_party/*` 未软链，与计划 610/625 同型）：

```bash
cp -R "${MAIN_CHECKOUT}/pkg/gateway/dist/." pkg/gateway/dist/
for lib in libtokenizers pdfium; do [ -e "third_party/$lib" ] || ln -s "${MAIN_CHECKOUT}/third_party/$lib" "third_party/$lib"; done
```

（`MAIN_CHECKOUT` 为派发方告知的主检出路径，命令里不要写死 `/Users/...`；本计划不碰前端与 VS Code，**不需要** `node_modules` 与 `pnpm`。若 `pkg/architecture` 报 `no documents were read under .../pkg/gateway/dist`，按上面复制产物即可；不要改测试、不要改 `pkg/gateway`。）

## Scope

**In scope**（只许修改这些文件）：

- `pkg/tui/recall_panel.go`：`import` 不变（`context`/`strings`/`time` 已在）；在 `recallSplitMinContentWidth` 之后加 `memoryRecallReadingLine`、`memoryRecallErrorNotice`、`memoryRecallReadTimeout`；`memoryRecallPanelState` 加 `notice string`；新增 `replace`、`fail`、`memoryRecallReadMsg`、`memoryRecallReads`、`requestMemoryRecallRead`、`readMemoryRecall`、`abandonMemoryRecallRead`、`handleMemoryRecallRead`；改写 `openMemoryRecallPanel`（装面板 → 画 → 请求读）与 `refreshMemoryRecallFooter`（有界同步读，失败保留计数）；`buildMemoryRecallPanel` 加「读取中」与 `notice` 两条正文行。其余函数（`newMemoryRecallPanelState`、`groups`、`citations`、`citedIDs`、`open`、`accept`、`back`、`stepCitation`、`memoryRecallCursor`、`memoryRecallRows`、`recallSourceText`、`recallWrapSourceText`、`recallScrollSource` 之外的一切）一个字不动。
- `pkg/tui/recall_panel_test.go`：`import` 加 `errors`/`sync`/`time`；文件末尾追加 10 个测试与 16 个 helper（`recallReadSession` 及其 7 个方法（`MemoryRecall`/`NotifyUIMessage`/`setRecall`/`setErr`/`setGate`/`readCount`/`contexts`/`maxConcurrentReads` 中的并发度计数）、`newRecallReadSession`、`recallAwaitStart`、`recallAwaitAnswer`、`recallOpenWithoutWaiting`、`recallGrownFixture`、`recallPaneMaxScroll`、`recallOverlayOffset`、`recallPaintedOverlay`）。既有测试与 helper 一个字不动。
- `pkg/tui/run.go`：`streamState` 加 `memoryRecallRead memoryRecallReads`；`processUINotification` 加 `handleMemoryRecallRead` 分支；`case RunEndedMsg:` 加 `requestMemoryRecallRead`；`closeUIPanel` 加 recall 面板的读放弃；`switchStreamSession` 加放弃在飞读 + 关 recall overlay + **清零页脚计数（`renderer.SetMemoryRecallCounts(0, 0)`）** + 为新会话发起读；`refreshSessionFooter` 删掉那 3 行 recall 刷新；`recallScrollSource` 的夹取改为先夹进当前布局。其余任何函数不动。
- `pkg/tui/reducer.go`：**零改动（守护项，见 STOP 3）**。它在 In scope 清单里但本计划不需要改它：`overlayScrollOffset` 的夹取由既有 `paintViewportLocked` 的 `layout.top` 完成（探针实测 13 → 0），读状态机放在 `streamState` 不进 renderer。`git diff -- pkg/tui/reducer.go` 必须为空——非空说明执行偏离了契约，按 STOP 3 停下报告。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（由 reviewer 维护）。
- `pkg/tui/render.go`（`drawUIPanel`、`buildUIPanel`、`slashPanel`、`panelSide`、`panelSideWindow`、`layoutSideBySide`、`SetOverlayPanel`、`SetMemoryRecallCounts`、`memoryRecallFooterSegment` 等一律不改——含 Owner decision 14 的即时重排限制）、`pkg/tui/overlays.go`、`pkg/tui/notify.go`（不新增消息类型到 notify.go；`memoryRecallReadMsg` 留在 `recall_panel.go`）、`pkg/tui/chat_session.go` / `chat_slash.go`（`ChatSession.MemoryRecall`、`NotifyUIMessage`、`PrependUINotify` 只调用不改）、`pkg/tui/input_events.go`、`pkg/tui/platform_unix.go` / `platform_windows.go`（resize watcher 不改）。
- `pkg/tui/run_test.go`（`fakeSession` 不改——新测试里的 `recallReadSession` 包它一层）、`pkg/tui/render_test.go`（617/625 的用例）、`pkg/tui/memory_panel.go` / `memory_panel_test.go`（616/623/624）、`pkg/tui/chat_slash.go`、`pkg/tui/btw_panel.go`、`pkg/tui/plan_drawer_test.go`、`pkg/tui/panel_columns.go`。
- 不新建任何文件（不新建 `recall_async.go` / `recall_async_test.go` 之类）。
- `pkg/memory/**`（`MemoryRecall`/采集器/`excerptOf` 语义一个字不动）、`pkg/gateway/**`、`pkg/architecture/**`、`frontend/**`、`editors/**`。
- 同批兄弟计划：627（F10 采集器侧：`pkg/memory/recall.go`、`pkg/state/session_store.go`）、631（F42：Source 头区间标签，改 `recall_panel.go` 的 `buildRecallSource` 标签与前端 `MemoryRecallPopover.vue`——它 `Depends on` 本计划，本计划不改它的标签语义）、630/632/633 各自文件。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree。按逻辑单元提交（Conventional Commits，例如 `fix(tui): read the memory recall view off the event loop with a bounded read`、`fix(tui): keep the recall figures a failed read could not replace`、`fix(tui): refresh an open recall overlay and clamp its pane after a resize`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

在 worktree 根执行：

```bash
git rev-parse HEAD > /tmp/p629_start_sha
cat /tmp/p629_start_sha
git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/reducer.go pkg/tui/run.go
grep -c 'const recallSplitMinContentWidth = 60' pkg/tui/recall_panel.go
grep -c 'memoryRecallPanelState' pkg/tui/recall_panel.go
grep -c 'sourceTop' pkg/tui/recall_panel.go
grep -c 'notice' pkg/tui/recall_panel.go
grep -c '^func openMemoryRecallPanel' pkg/tui/recall_panel.go
grep -c '^func refreshMemoryRecallFooter' pkg/tui/recall_panel.go
grep -c 'source.MemoryRecall(context.Background()' pkg/tui/recall_panel.go
grep -c '^func buildMemoryRecallPanel' pkg/tui/recall_panel.go
grep -c '^func recallSourceLines' pkg/tui/recall_panel.go
grep -c '^func recallScrollSource' pkg/tui/run.go
grep -c '^func sanitizeTerminalInputText' pkg/tui/tty_session.go
grep -c '^func handleMemoryRecallRead\|^func requestMemoryRecallRead\|^type memoryRecallReadMsg' pkg/tui/recall_panel.go pkg/tui/run.go
grep -c 'refreshMemoryRecallFooter(renderer, session, sessionID)' pkg/tui/run.go
grep -c 'refreshMemoryRecallFooter(renderer, opts.Session, initialSessionID)' pkg/tui/run.go
grep -c 'if handlePaidTierNotification(renderer, &state, m)' pkg/tui/run.go
grep -c 'state.leaveAutoContinue()' pkg/tui/run.go
grep -c 'st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)' pkg/tui/run.go
grep -c 'func (s \*ChatSession) NotifyUIMessage' pkg/tui/chat_session.go
grep -c 'NotifyUIMessage(any)' pkg/tui/run.go
grep -c '^func TestMemoryRecall' pkg/tui/recall_panel_test.go
grep -rn '^func TestMemoryRecall' pkg/tui/ | wc -l
ls pkg/tui/recall_async.go pkg/tui/recall_async_test.go
```

在基线树（`7d193fea` + 617 + 625）实跑过的期望输出：

- `git rev-parse HEAD > /tmp/p629_start_sha; cat /tmp/p629_start_sha` → 40 位 commit SHA，**这就是「起点 HEAD」**，`Done criteria` 的越界检查拿它当基准。`/tmp/p629_start_sha` 只在动手前写这一次，之后重跑 Step 0 用 `cat` 核对、**不要覆盖**（执行器 worktree 的起点 HEAD 不必等于 `7d193fea`）。
- `git status --porcelain -- <4 文件>` → 无输出（干净）；若主树预存的 Excerpt 修复已在同一 worktree 未提交地存在（`recall_panel.go` 里 `excerptOf` 相邻区域），照常继续，它不是漂移。
- `grep -c 'const recallSplitMinContentWidth = 60' pkg/tui/recall_panel.go` → `1`；`grep -c 'memoryRecallPanelState'` → `14`；`grep -c 'sourceTop'` → `7`；`grep -c 'notice'` → `0`（本计划的新字段还不存在）；`grep -c '^func openMemoryRecallPanel'` → `1`；`^func refreshMemoryRecallFooter` → `1`；`source.MemoryRecall(context.Background()` → `2`；`^func buildMemoryRecallPanel` → `1`；`^func recallSourceLines` → `1`。
- `grep -c '^func recallScrollSource' pkg/tui/run.go` → `1`（**计划 625 的契约符号**，缺失说明前置计划没合入 → STOP 2）；`grep -c 'st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)' pkg/tui/run.go` → `1`（625 的夹取原样）。
- `grep -c '^func sanitizeTerminalInputText' pkg/tui/tty_session.go` → `1`。
- `grep -c '^func handleMemoryRecallRead\|^func requestMemoryRecallRead\|^type memoryRecallReadMsg' pkg/tui/recall_panel.go pkg/tui/run.go` → 两个文件各 `0`（新符号还不存在）。
- `grep -c 'refreshMemoryRecallFooter(renderer, session, sessionID)' pkg/tui/run.go` → `1`（`refreshSessionFooter` 里那行，本计划删它）；`grep -c 'refreshMemoryRecallFooter(renderer, opts.Session, initialSessionID)' pkg/tui/run.go` → `1`（启动那行，本计划留它）。
- `grep -c 'if handlePaidTierNotification(renderer, &state, m)' pkg/tui/run.go` → `1`；`grep -c 'state.leaveAutoContinue()' pkg/tui/run.go` → `1`。
- `grep -c 'func (s \*ChatSession) NotifyUIMessage' pkg/tui/chat_session.go` → `1`（回主循环的既有通道在）；`grep -c 'NotifyUIMessage(any)' pkg/tui/run.go` → `1`（approvalSink 的那处断言，Owner decision 1 的同型先例）。
- `grep -c '^func TestMemoryRecall' pkg/tui/recall_panel_test.go` → `23`；`grep -rn '^func TestMemoryRecall' pkg/tui/ | wc -l` → `24`（+ `render_test.go:2203` 的 `TestMemoryRecallScrollNoteAndHintCarryNoClick`；`-run '^TestMemoryRecall'` 会跑到 24 个）。
- `ls pkg/tui/recall_async.go pkg/tui/recall_async_test.go` → 两个都 `No such file or directory`（本计划不新建文件）。
- 再逐字核对 `Current state` 里 `recall_panel.go` 的五段摘录（常量+状态结构、`stepCitation` 收尾、`openMemoryRecallPanel`+`refreshMemoryRecallFooter`、`buildMemoryRecallPanel` 头）、`run.go` 的七段（`flushNotifications`/`idleNotifications`、`handlePaidTierNotification` 区域、`case RunEndedMsg:`、`closeUIPanel`、`switchStreamSession` 换会话三行、`refreshSessionFooter` 尾段、`recallScrollSource` 主体）与 `recall_panel_test.go` 的 import 块与文件末尾 4 行（允许行号移动与 `excerptOf` 相邻区域的主树改动）。内容不符 → STOP 1。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个 EDIT 块，都只改 `pkg/tui/recall_panel_test.go`。这五个用例**只引用基线已有的符号**（`openMemoryRecallPanel`、`closeUIPanel`、`refreshMemoryRecallFooter`、`recallScrollSource`、`drawUIPanel`、`recallPanelFor`、`ViewportScrollOverlay`、`switchStreamSession`），所以在生产未修时**能编译**、以断言失败收场。

**块 1** —— `import` 块加 `errors`、`sync`、`time`。

<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
```
Replace:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
```
<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
	require.Contains(t, strings.Join(recallPlainLines(excerpt), "\n"), "excerpt red alert tailcut")
}
```
Replace:
```go
	require.Contains(t, strings.Join(recallPlainLines(excerpt), "\n"), "excerpt red alert tailcut")
}

// recallReadSession is a session whose recall read the test drives by hand: it
// answers with the view it holds, can hold a read on a gate so the test owns the
// order of "the read began", "the loop kept running" and "the answer landed",
// and posts every answer back the way the real session does (plan 629). Reads
// are counted, so a test can pin that one bounded read at a time runs.
type recallReadSession struct {
	*fakeSession
	mu        sync.Mutex
	recall    *memory.MemoryRecall
	err       error
	gate      chan struct{}
	reads     int
	active    int
	maxActive int
	ctxs      []context.Context
	started   chan struct{}
	sent      chan any
}

func newRecallReadSession(recall *memory.MemoryRecall) *recallReadSession {
	return &recallReadSession{
		fakeSession: &fakeSession{},
		recall:      recall,
		started:     make(chan struct{}, 64),
		sent:        make(chan any, 8),
	}
}

// MemoryRecall answers with the view the test set, waiting on the gate while one
// is set or for the read's own context to end, whichever comes first — what the
// collector does.
func (s *recallReadSession) MemoryRecall(ctx context.Context, sessionID string) (*memory.MemoryRecall, error) {
	_ = sessionID
	s.mu.Lock()
	s.reads++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	s.ctxs = append(s.ctxs, ctx)
	gate, recall, err := s.gate, s.recall, s.err
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	if s.started != nil {
		s.started <- struct{}{}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return recall, err
}

// maxConcurrentReads is the most reads the session ever had running at once: one
// bounded read at a time means this never leaves 1 (plan 629).
func (s *recallReadSession) maxConcurrentReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

// NotifyUIMessage is the way back into the event loop a real session gives a
// read running off it: the answer waits on sent for the test to hand to the loop.
func (s *recallReadSession) NotifyUIMessage(msg any) {
	s.sent <- msg
}

func (s *recallReadSession) setRecall(recall *memory.MemoryRecall) {
	s.mu.Lock()
	s.recall = recall
	s.mu.Unlock()
}

func (s *recallReadSession) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *recallReadSession) setGate(gate chan struct{}) {
	s.mu.Lock()
	s.gate = gate
	s.mu.Unlock()
}

func (s *recallReadSession) readCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads
}

func (s *recallReadSession) contexts() []context.Context {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]context.Context(nil), s.ctxs...)
}

// recallAwaitStart waits for the session to begin one read.
func recallAwaitStart(t *testing.T, s *recallReadSession) {
	t.Helper()
	select {
	case <-s.started:
	case <-time.After(3 * time.Second):
		t.Fatal("no recall read began")
	}
}

// recallOpenWithoutWaiting opens the recall overlay over the footer screen and
// reports whether the opening returned without waiting for the read: the overlay
// must be on screen while its read runs (plan 629).
func recallOpenWithoutWaiting(t *testing.T, r *Renderer, state *streamState) {
	t.Helper()
	opened := make(chan struct{})
	go func() {
		openMemoryRecallPanel(r, state)
		close(opened)
	}()
	select {
	case <-opened:
	case <-time.After(3 * time.Second):
		t.Fatal("opening the recall overlay waited for the collector read")
	}
}

// recallGrownFixture is the same conversation one turn later: one more recalled
// entry and one more citation of r1.
func recallGrownFixture() *memory.MemoryRecall {
	recall := recallTestFixture()
	recall.Recalled = append(recall.Recalled, memory.RecalledEntry{
		ID: "r5", Scope: memory.RecallScopeProject, Path: "extra.md",
		Kind: memory.RecallKindFile, Source: memory.RecallSourceRead, Tokens: 99,
		FirstSeen: memory.RecallFirstSeen{At: "2026-12-28T10:00:00Z", SessionID: "s-main", Agent: memory.RecallAgentMain},
	})
	recall.Cited = append(recall.Cited, memory.CitationRecord{
		RecalledID: "r1", Path: "memory_summary.md", LineStart: 4, LineEnd: 4,
		Note: "Prefer small, root-cause patches.", At: "2026-12-28T10:00:00Z",
		SessionID: "s-main", Agent: memory.RecallAgentMain, Available: true,
		Window: &memory.CitationWindow{StartLine: 4, EndLine: 4, Lines: []memory.RecallSnapshotLine{
			{Number: 4, Text: "- Prefer small, root-cause patches."},
		}},
	})
	recall.Counts = memory.RecallCounts{Recalled: 5, Cited: 3, CitedPercent: 60}
	return recall
}

// recallPaneMaxScroll is the furthest the recall detail's Source pane can scroll
// at a terminal size, read from the same layout the renderer paints.
func recallPaneMaxScroll(panel *uiPanel, width, height int) int {
	p := buildUIPanel(panel, "", width)
	return p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(height)-1, 0, false).sideMaxScroll
}

// recallOverlayOffset reads the renderer's overlay scroll offset.
func recallOverlayOffset(r *Renderer) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.overlayScrollOffset
}

// recallPaintedOverlay reads the rows the overlay currently paints into the
// viewport's composer area.
func recallPaintedOverlay(r *Renderer) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, r.vpBodyHeight)
	for i := 0; i < r.vpBodyHeight; i++ {
		out = append(out, stripANSI(r.liveScreenLocked().lineAt(r.vpBodyHeight+1+i)))
	}
	return out
}

// TestMemoryRecallOverlayOpensWithoutWaitingForTheRead pins the read moving off
// the event loop (plan 629 F10): opening the overlay returns at once, the panel
// is on screen naming what it is waiting for while the collector is still
// reading, and the read it starts carries a deadline and a cancel.
func TestMemoryRecallOverlayOpensWithoutWaitingForTheRead(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}

	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)
	require.NotNil(t, state.panel, "the overlay is on screen while its read runs")
	require.Equal(t, memoryRecallPanelKind, state.panel.kind)
	require.Nil(t, state.panel.memoryRecall.recall, "the overlay waits for the read rather than holding a view it never read")
	reading := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, reading, "Reading memory recall…", "the overlay says what it is waiting for")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "nothing reaches the footer before a read answers")

	ctxs := session.contexts()
	require.Len(t, ctxs, 1)
	_, hasDeadline := ctxs[0].Deadline()
	require.True(t, hasDeadline, "the recall read carries a deadline")
	require.NotNil(t, ctxs[0].Done(), "the recall read carries a cancel")
	release()
}

// TestMemoryRecallOverlayCloseCancelsTheReadInFlight pins the overlay's read
// dying with it (plan 629 F10): closing the panel cancels the read it started
// instead of leaving the collector running for a panel nobody is looking at.
func TestMemoryRecallOverlayCloseCancelsTheReadInFlight(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	opened := make(chan struct{})
	t.Cleanup(func() {
		release()
		<-opened
	})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}

	go func() {
		openMemoryRecallPanel(r, state)
		close(opened)
	}()
	recallAwaitStart(t, session)
	ctx := session.contexts()[0]
	require.NoError(t, ctx.Err())
	closeUIPanel(r, state)
	require.Nil(t, state.panel)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("closing the recall overlay left its read running")
	}
}

// TestMemoryRecallFooterFailureKeepsTheEntry pins the footer's own failed read:
// the entry the reader saw stays, with the figures it had, rather than vanishing
// as though the conversation had stopped recalling anything (plan 629 F28).
func TestMemoryRecallFooterFailureKeepsTheEntry(t *testing.T) {
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := &fakeSession{memoryRecall: recallTestFixture()}
	refreshMemoryRecallFooter(r, session, "s-main")
	repaintPeerPanelScreen(r)
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")

	// The read comes back with nothing: the figures stay.
	session.memoryRecall = nil
	refreshMemoryRecallFooter(r, session, "s-main")
	repaintPeerPanelScreen(r)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "a read that brought nothing back keeps the figures on screen")
	require.Contains(t, stripANSI(r.composerFooterText(120)), "memories 2/4")
	require.GreaterOrEqual(t, r.vpMemoriesSpan.row, 0, "the entry the reader clicks is still there")

	// The read errors: the figures stay.
	broken := newRecallReadSession(nil)
	broken.setErr(errors.New("collector exploded"))
	refreshMemoryRecallFooter(r, broken, "s-main")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "a read that failed keeps the figures on screen")

	// The read works and the tree grew: the figures follow it.
	refreshMemoryRecallFooter(r, newRecallReadSession(recallGrownFixture()), "s-main")
	require.Equal(t, memoryRecallCounts{Cited: 3, Recalled: 5}, r.memoryRecall)
}

// TestMemoryRecallResizeClampsTheSourcePane pins a resize moving the pane the
// reader was scrolled into (plan 629 F30): the first key after the size changed
// moves the window one row from where it is drawn instead of being spent on a
// row the pane can no longer start at, and the body's scroll stays inside the
// layout it is painted in.
func TestMemoryRecallResizeClampsTheSourcePane(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := newPlanDrawerScreen(t, 120, 24)
	panel := recallPanelFor(recallLongSourceFixture(20, 8, 9), 0)
	state := &streamState{panel: panel}
	panel.memoryRecall.open(panel, 0)
	for i := 0; i < 40; i++ {
		recallScrollSource(r, panel, 1)
	}
	wide := recallPaneMaxScroll(panel, 120, 24)
	require.Equal(t, wide, panel.memoryRecall.sourceTop, "the pane stops at the last row it can start at")

	// A taller terminal gives the pane more room, so the row it was scrolled to
	// is past the end of what the pane can start at.
	setForcedTermSize(120, 40)
	tall := recallPaneMaxScroll(panel, 120, 40)
	require.Less(t, tall, wide)
	recallScrollSource(r, panel, -1)
	require.Equal(t, maxInt(0, tall-1), panel.memoryRecall.sourceTop, "↑ moves the pane one row from the row it is drawn at")

	// Below the split threshold the Source is the panel's own body: the body
	// scrolls, and widening back puts the window inside the new layout.
	setForcedTermSize(60, 24)
	drawUIPanel(r, state)
	for i := 0; i < 12; i++ {
		r.ViewportScrollOverlay(3)
	}
	require.Greater(t, recallOverlayOffset(r), 0, "the stacked detail's body scrolls")
	setForcedTermSize(120, 24)
	drawUIPanel(r, state)
	require.Equal(t, 0, recallOverlayOffset(r), "the body's scroll is clamped to the split layout")
	painted := strings.Join(recallPaintedOverlay(r), "\n")
	require.Contains(t, painted, "Cited")
	require.Contains(t, painted, "Source  lines 8-9", "the split detail lays Cited and Source out again")
}

// TestMemoryRecallSessionSwitchDropsTheFootersFigures pins the footer's figures
// belonging to the conversation they were read for (plan 629): a switch leaves
// them behind, so the conversation now on screen never wears the counts of the
// one the reader left — not while its own read runs, and not if that read fails.
func TestMemoryRecallSessionSwitchDropsTheFootersFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the fixture opens on s-main's figures")
	// The conversation switching in has figures of its own, read for its own
	// session tree: what the footer must not wear meanwhile is anything of the
	// conversation the reader left.
	session := newRecallReadSession(recallGrownFixture())
	state := &streamState{session: session, sessionID: "s-main"}

	switched, _, err := switchStreamSession(context.Background(), state, r, NewTracker(), "s-2")
	require.NoError(t, err)
	require.True(t, switched)
	require.Equal(t, "s-2", state.sessionID)
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "the footer shows no figures until this conversation's own read answers")
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry for a conversation whose read has not answered")
}
```
**块 2** —— 在文件末尾追加 helper（`recallReadSession` 及其方法（`MemoryRecall` 里用已有的 `mu` 记 `active`/`maxActive` 并发度，`maxConcurrentReads()` 读出）、`newRecallReadSession`、`recallAwaitStart`、`recallOpenWithoutWaiting`、`recallGrownFixture`、`recallPaneMaxScroll`、`recallOverlayOffset`、`recallPaintedOverlay`）与 5 个新测试：`TestMemoryRecallOverlayOpensWithoutWaitingForTheRead`、`TestMemoryRecallOverlayCloseCancelsTheReadInFlight`、`TestMemoryRecallFooterFailureKeepsTheEntry`、`TestMemoryRecallResizeClampsTheSourcePane`、`TestMemoryRecallSessionSwitchDropsTheFootersFigures`。

**本步结束后累计补丁块数 = 2**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <干净副本> --upto-block 2` 即红态）。

**Verify**（红态，预期失败）：跑 `Commands you will need` 第 2 条。期望：`exit=1`，`--- FAIL:` = `5`，`--- PASS:` = `0`，`no tests to run` = `0`，`build failed` = `0`（**编译通过**），5 条全是断言失败（原文见文末评审记录）：`TestMemoryRecallOverlayOpensWithoutWaitingForTheRead`（`opening the recall overlay waited for the collector read`）、`TestMemoryRecallOverlayCloseCancelsTheReadInFlight`（`closing the recall overlay left its read running`）、`TestMemoryRecallFooterFailureKeepsTheEntry`（`expected: tui.memoryRecallCounts{Cited:2, Recalled:4} actual: tui.memoryRecallCounts{Cited:0, Recalled:0}`）、`TestMemoryRecallResizeClampsTheSourcePane`（`expected: 0 actual: 1`）、`TestMemoryRecallSessionSwitchDropsTheFootersFigures`（`expected: tui.memoryRecallCounts{Cited:0, Recalled:0} actual: tui.memoryRecallCounts{Cited:3, Recalled:5}`，`the footer shows no figures until this conversation's own read answers`）。若出现 `build failed` 或失败数不是 5 → STOP 5。

### Step 2: 有界读驱动、状态机与打开/刷新改写（`recall_panel.go` 8 块 + `run.go` 的 `streamState` 字段）

九块：`recall_panel.go` 的常量与错误文案（块 3）、`memoryRecallPanelState.notice`（块 4）、`replace`/`fail`（块 5）、读驱动与 `openMemoryRecallPanel`（块 6–8）、`refreshMemoryRecallFooter`（块 9）、`buildMemoryRecallPanel`（块 10），以及 `run.go` 的 `streamState.memoryRecallRead` 字段（块 11，驱动要往里记代次，必须与驱动同一批落地，否则不编译）。

<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
// above Cited rather than squeezing both into unreadable columns.
const recallSplitMinContentWidth = 60

// memoryRecallPanelState is the overlay's view state: the collector's answer,
// the list's row order, the entry open on the detail (-1 on the list) and where
// the reader scrolled that detail's Source block to.
```
Replace:
```go
// above Cited rather than squeezing both into unreadable columns.
const recallSplitMinContentWidth = 60

// memoryRecallReadingLine is what the overlay says while the first read of the
// conversation's recall view is still in flight (plan 629): the read runs off
// the event loop, so the panel is on screen at once naming what it is waiting
// for instead of freezing the terminal.
const memoryRecallReadingLine = "Reading memory recall…"

// memoryRecallErrorNotice is the one sentence the overlay adds when the newest
// read failed: the figures under it are the last read that worked, kept rather
// than blanked (plan 629). The reason the read failed stays where it was
// raised; nothing internal reaches the reader.
const memoryRecallErrorNotice = "Could not read memory recall."

// memoryRecallReadTimeout bounds one read of the conversation's recall view.
// The collector reads the session tree's persisted rows, so no read runs without
// a deadline, and the cancel that comes with it is what the loop uses to abandon
// a read whose overlay closed or whose conversation left.
var memoryRecallReadTimeout = 3 * time.Second

// memoryRecallPanelState is the overlay's view state: the collector's answer,
// the list's row order, the entry open on the detail (-1 on the list) and where
// the reader scrolled that detail's Source block to.
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	// sourceTop is the Source block's first body row below its heading, -1
	// while the block still slides to keep the cited lines on screen.
	sourceTop int
}

// newMemoryRecallPanelState orders the collector's entries the way the overlay
```
Replace:
```go
	// sourceTop is the Source block's first body row below its heading, -1
	// while the block still slides to keep the cited lines on screen.
	sourceTop int
	// notice is the fixed sentence the overlay adds while the newest read is
	// the one that failed: what it shows is then the last read that worked.
	// Empty once a read succeeds.
	notice string
}

// newMemoryRecallPanelState orders the collector's entries the way the overlay
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	st.sourceTop = -1
}

// memoryRecallCursor is the panel's cursor clamped onto the rows on screen.
func memoryRecallCursor(panel *uiPanel, rows int) int {
	if panel == nil || rows < 1 {
```
Replace:
```go
	st.sourceTop = -1
}

// replace swaps in a newer read of the same conversation's recall view. The
// entry open on the detail stays open while the new read still lists it — its
// citation cursor clamped to the citations that beat the old one, the Source
// block back to following the cited lines — and an entry the new read no longer
// lists returns the reader to the list with the cursor on the row nearest the
// one it sat on. The notice a failed read left goes with it: the figures on
// screen are this read's.
func (st *memoryRecallPanelState) replace(recall *memory.MemoryRecall, panel *uiPanel) {
	if st == nil {
		return
	}
	cursor, detail := 0, st.detail
	if panel != nil {
		cursor = panel.cursor
	}
	openID := ""
	if detail >= 0 && detail < len(st.entries) {
		openID = st.entries[detail].ID
	}
	next := newMemoryRecallPanelState(recall)
	st.recall, st.entries, st.detail, st.sourceTop, st.notice = next.recall, next.entries, -1, -1, ""
	rows := maxInt(0, len(st.entries)-1)
	if openID != "" {
		for i, entry := range st.entries {
			if entry.ID != openID {
				continue
			}
			st.detail = i
			if panel != nil {
				panel.cursor = clampInt(cursor, 0, maxInt(0, len(st.citations(i))-1))
			}
			return
		}
		// The entry the detail showed is gone: the list it belongs to is this
		// read's, and the cursor lands on the row nearest the one it sat on.
		if panel != nil {
			panel.cursor = clampInt(detail, 0, rows)
		}
		return
	}
	if panel != nil {
		panel.cursor = clampInt(cursor, 0, rows)
	}
}

// fail keeps what the overlay shows and says the read failed: the figures are
// the last read that worked rather than a blank page (plan 629). A panel whose
// first read failed has nothing to keep and states the sentence alone.
func (st *memoryRecallPanelState) fail() {
	if st == nil {
		return
	}
	st.notice = memoryRecallErrorNotice
}

// memoryRecallCursor is the panel's cursor clamped onto the rows on screen.
func memoryRecallCursor(panel *uiPanel, rows int) int {
	if panel == nil || rows < 1 {
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	}
}

// openMemoryRecallPanel opens the read-only recall overlay the footer's
// `memories M/N` entry names. The view is re-read from the session when it
// opens, so the panel and the footer state the same rows; a session with
// nothing recalled opens nothing, because the footer shows no entry and there
// would be nothing to show. It is composer state like the peers panel: the
// transcript keeps streaming above it and its keys are the panel's.
func openMemoryRecallPanel(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
		return
	}
	source, ok := state.session.(MemoryRecallSource)
```
Replace:
```go
	}
}

// memoryRecallReadMsg delivers one bounded read of the conversation's recall
// view back to the event loop. It travels the session's own UI notification path
// — the same hop the approval sink takes — so the read itself never runs on the
// loop and nothing but the loop touches the state it updates. seq is the
// generation the read was started for: an answer for a generation the loop has
// moved past is dropped, so a slow read cannot overwrite a newer view.
type memoryRecallReadMsg struct {
	seq       int
	sessionID string
	recall    *memory.MemoryRecall
	err       error
}

// memoryRecallReads is the conversation's side of that read: the generation the
// loop is waiting for, whether a read is running, whether a request arrived while
// it ran, and the cancel that abandons it. Only the event loop touches it.
type memoryRecallReads struct {
	seq      int
	inflight bool
	again    bool
	cancel   context.CancelFunc
}

// requestMemoryRecallRead asks for the conversation's recall view to be read
// again, off the event loop, and for the answer to be applied when it lands. One
// bounded read at a time: a request that arrives while one runs is remembered
// and served the moment that one answers, so a burst of triggers never stacks
// goroutines. A session with no way back into the loop (the tests' fakes) is
// read here, bounded by the same deadline, and its answer applied at once.
func requestMemoryRecallRead(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil {
		return
	}
	source, ok := state.session.(MemoryRecallSource)
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	if !ok {
		return
	}
	recall, err := source.MemoryRecall(context.Background(), state.sessionID)
	if err != nil || recall == nil || recall.Counts.Recalled < 1 {
		return
	}
	// Opening the overlay re-reads the view, so the entry the reader clicked
	// states the counts the panel is about to show.
	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
	setUIPanelActive(true)
	state.panel = &uiPanel{
		kind:         memoryRecallPanelKind,
```
Replace:
```go
	if !ok {
		return
	}
	reads := &state.memoryRecallRead
	if reads.inflight {
		reads.again = true
		return
	}
	reads.seq++
	seq, sessionID := reads.seq, state.sessionID
	notifier, ok := state.session.(interface{ NotifyUIMessage(any) })
	if !ok {
		recall, err := readMemoryRecall(source, sessionID)
		handleMemoryRecallRead(renderer, state, memoryRecallReadMsg{seq: seq, sessionID: sessionID, recall: recall, err: err})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), memoryRecallReadTimeout)
	reads.inflight, reads.again, reads.cancel = true, false, cancel
	go func() {
		defer cancel()
		recall, err := source.MemoryRecall(ctx, strings.TrimSpace(sessionID))
		notifier.NotifyUIMessage(memoryRecallReadMsg{seq: seq, sessionID: sessionID, recall: recall, err: err})
	}()
}

// readMemoryRecall is the one bounded read of the conversation's recall view a
// caller on the loop may take itself, for the sessions that have no way back
// into the loop: the same deadline the background read carries.
func readMemoryRecall(source MemoryRecallSource, sessionID string) (*memory.MemoryRecall, error) {
	ctx, cancel := context.WithTimeout(context.Background(), memoryRecallReadTimeout)
	defer cancel()
	return source.MemoryRecall(ctx, strings.TrimSpace(sessionID))
}

// abandonMemoryRecallRead stops the read in flight, if one is running, and makes
// its answer stale: closing the overlay or leaving the conversation must not
// leave a read that can still paint. The generation moves on, so whatever the
// abandoned read still returns is dropped.
func (s *streamState) abandonMemoryRecallRead() {
	if s == nil || !s.memoryRecallRead.inflight {
		return
	}
	if s.memoryRecallRead.cancel != nil {
		s.memoryRecallRead.cancel()
	}
	s.memoryRecallRead.inflight, s.memoryRecallRead.again, s.memoryRecallRead.cancel = false, false, nil
	s.memoryRecallRead.seq++
}

// handleMemoryRecallRead applies one recall read to the loop's state, reporting
// false for every other message so the loop's other handlers still see it. The
// footer and an open overlay take their figures from this one answer: a read
// that failed keeps the figures on screen and has an open overlay say so, a read
// of another conversation or of a generation the loop has replaced is dropped,
// and a read that came back with nothing recalled takes the footer entry away
// and closes an overlay with nothing to show.
func handleMemoryRecallRead(renderer *Renderer, state *streamState, m any) bool {
	msg, ok := m.(memoryRecallReadMsg)
	if !ok {
		return false
	}
	if state == nil {
		return true
	}
	reads := &state.memoryRecallRead
	if msg.seq != reads.seq {
		return true
	}
	reads.inflight, reads.cancel = false, nil
	if renderer == nil || msg.sessionID != state.sessionID {
		return true
	}
	panel := state.panel
	if panel != nil && panel.kind != memoryRecallPanelKind {
		panel = nil
	}
	switch {
	case msg.err != nil || msg.recall == nil:
		if panel != nil {
			panel.memoryRecall.fail()
			drawUIPanel(renderer, state)
		}
	case msg.recall.Counts.Recalled < 1:
		renderer.SetMemoryRecallCounts(0, 0)
		if panel != nil {
			closeUIPanel(renderer, state)
		}
		renderComposerWithState(renderer, state)
	default:
		renderer.SetMemoryRecallCounts(msg.recall.Counts.Cited, msg.recall.Counts.Recalled)
		if panel != nil {
			panel.memoryRecall.replace(msg.recall, panel)
			drawUIPanel(renderer, state)
		} else {
			renderComposerWithState(renderer, state)
		}
	}
	if reads.again {
		reads.again = false
		requestMemoryRecallRead(renderer, state)
	}
	return true
}

// openMemoryRecallPanel opens the read-only recall overlay the footer's
// `memories M/N` entry names. The view is read again for the conversation it
// opens on, off the event loop (plan 629): the overlay is on screen at once
// saying it is reading, and the answer fills it in — or says the read failed. A
// conversation with nothing recalled opens nothing, because the footer shows no
// entry and there would be nothing to show. It is composer state like the peers
// panel: the transcript keeps streaming above it and its keys are the panel's.
func openMemoryRecallPanel(renderer *Renderer, state *streamState) {
	if renderer == nil || state == nil || state.panel != nil || interactiveInputPauseDepth.Load() > 0 {
		return
	}
	if _, ok := state.session.(MemoryRecallSource); !ok {
		return
	}
	setUIPanelActive(true)
	state.panel = &uiPanel{
		kind:         memoryRecallPanelKind,
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
	state.panel = &uiPanel{
		kind:         memoryRecallPanelKind,
		top:          true,
		memoryRecall: newMemoryRecallPanelState(recall),
	}
	drawUIPanel(renderer, state)
}

// refreshMemoryRecallFooter recomputes the footer's memories entry from the
// session's own recall view. The collector reads this session tree's persisted
// rows, so it is asked again exactly when those rows can have changed: a
// session load, and the start and the end of a turn. A read that fails leaves
// the entry empty rather than showing a count nobody computed.
func refreshMemoryRecallFooter(renderer *Renderer, session Session, sessionID string) {
	if renderer == nil || session == nil {
		return
```
Replace:
```go
	state.panel = &uiPanel{
		kind:         memoryRecallPanelKind,
		top:          true,
		memoryRecall: newMemoryRecallPanelState(nil),
	}
	// On screen first, saying it is reading, then the read: the reader sees the
	// overlay at once even when the answer takes its time.
	drawUIPanel(renderer, state)
	requestMemoryRecallRead(renderer, state)
}

// refreshMemoryRecallFooter paints the footer's memories entry from one bounded
// read of the session's recall view, before the event loop exists: a resumed
// conversation's first frame states the figures it opened on (plan 585). A read
// that failed keeps the figures already on screen — an entry that vanished and
// came back would read as a fact about the conversation rather than a read that
// did not land — and a session with no recall view has none. Every read the loop
// makes runs off it, through requestMemoryRecallRead (plan 629).
func refreshMemoryRecallFooter(renderer *Renderer, session Session, sessionID string) {
	if renderer == nil || session == nil {
		return
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
		renderer.SetMemoryRecallCounts(0, 0)
		return
	}
	recall, err := source.MemoryRecall(context.Background(), strings.TrimSpace(sessionID))
	if err != nil || recall == nil {
		renderer.SetMemoryRecallCounts(0, 0)
		return
	}
	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
```
Replace:
```go
		renderer.SetMemoryRecallCounts(0, 0)
		return
	}
	recall, err := readMemoryRecall(source, sessionID)
	if err != nil || recall == nil {
		return
	}
	renderer.SetMemoryRecallCounts(recall.Counts.Cited, recall.Counts.Recalled)
```
<!-- EDIT pkg/tui/recall_panel.go -->
Find:
```go
		state = panel.memoryRecall
	}
	if state == nil || state.recall == nil {
		b.hint("esc to close")
		return
	}
	if state.detail >= 0 && state.detail < len(state.entries) {
		buildMemoryRecallDetail(b, panel, state, width)
```
Replace:
```go
		state = panel.memoryRecall
	}
	if state == nil || state.recall == nil {
		// This panel's first read is still in flight, or it is the one that
		// failed: there are no rows yet, and the panel says which of the two it
		// is rather than drawing nothing.
		if state != nil && state.notice != "" {
			b.text(panelIndent, state.notice, &panelHintStyle)
		} else {
			b.text(panelIndent, memoryRecallReadingLine, &panelHintStyle)
		}
		b.hint("esc to close")
		return
	}
	if state.notice != "" {
		b.text(panelIndent, state.notice, &panelHintStyle)
	}
	if state.detail >= 0 && state.detail < len(state.entries) {
		buildMemoryRecallDetail(b, panel, state, width)
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
	// it always did.
	flushNotifications func(ctx context.Context)
	idleNotifications  func() <-chan struct{}
}

// stateRoot returns the per-agent state root (the active agent's workspace
```
Replace:
```go
	// it always did.
	flushNotifications func(ctx context.Context)
	idleNotifications  func() <-chan struct{}
	// memoryRecallRead is the one bounded read of this conversation's recall
	// view that may be in flight (plan 629): the footer's entry and an open
	// recall overlay take their figures from its answer, applied on this loop.
	memoryRecallRead memoryRecallReads
}

// stateRoot returns the per-agent state root (the active agent's workspace
```
**本步结束后累计补丁块数 = 11**。

**Verify**：
1. `gofmt -l pkg/tui/recall_panel.go pkg/tui/run.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0（这一步代码可编译）。
2. `Commands you will need` 第 3 条（`^TestMemoryRecall` 全组，此刻 24 既有 + 5 新 = 29 个顶层用例）：`exit=1`，`--- PASS:` = `26`，`--- FAIL:` = `3`，`no tests to run` = `0`，失败的三条恰是 `TestMemoryRecallOverlayCloseCancelsTheReadInFlight`（取消还没接到 `closeUIPanel`，块 16）、`TestMemoryRecallResizeClampsTheSourcePane`（夹取还没改，块 17）与 `TestMemoryRecallSessionSwitchDropsTheFootersFigures`（换会话清页脚还没接，块 14）。若失败集合不是这三条 → STOP 5。
3. 其余 24 个既有 `^TestMemoryRecall` 用例与 `TestMemoryRecallOverlayOpensWithoutWaitingForTheRead` / `TestMemoryRecallFooterFailureKeepsTheEntry` 必须全绿（`--- PASS:` 26 已覆盖）。

### Step 3: 循环接线与 resize 夹取（`run.go` 6 块）

六块：`processUINotification` 的 `handleMemoryRecallRead` 分支（块 12）、`case RunEndedMsg:` 的刷新请求（块 13）、`switchStreamSession` 的放弃在飞读/关 overlay/**清页脚计数**/新会话读（块 14）、`refreshSessionFooter` 删掉那 3 行（块 15）、`closeUIPanel` 的放弃（块 16）、`recallScrollSource` 的先夹后走（块 17）。

<!-- EDIT pkg/tui/run.go -->
Find:
```go
		if handlePaidTierNotification(renderer, &state, m) {
			return
		}
		ev := reducer.Reduce(m)
		shouldRefreshWorking := false
		rosterChanged := false
```
Replace:
```go
		if handlePaidTierNotification(renderer, &state, m) {
			return
		}
		if handleMemoryRecallRead(renderer, &state, m) {
			return
		}
		ev := reducer.Reduce(m)
		shouldRefreshWorking := false
		rosterChanged := false
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
			shouldRefreshWorking = true
		case RunEndedMsg:
			state.refreshAgentRoster(&reducer)
			rosterChanged = true
		case SubagentSpawnedMsg:
			state.refreshAgentRoster(&reducer)
```
Replace:
```go
			shouldRefreshWorking = true
		case RunEndedMsg:
			state.refreshAgentRoster(&reducer)
			// A turn is where this conversation tree's recall rows grow: what
			// the model read and what it cited are persisted by the time it
			// ends, so the footer's entry and an open recall overlay are read
			// again from here, off the loop (plan 629).
			requestMemoryRecallRead(renderer, &state)
			rosterChanged = true
		case SubagentSpawnedMsg:
			state.refreshAgentRoster(&reducer)
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
	// being left. It is cancelled rather than carried along: it would resume a
	// conversation the reader is no longer looking at.
	state.leaveAutoContinue()
	state.sessionID = next
	// The event funnel gates painting on the conversation being looked at,
	// so the switch has to re-point it together with the surface.
	state.session.SetViewingSession(next)
	syncPlanModeIndicator(renderer, state)
	// The conversation's runtime follows the conversation: it is bound to its
	// project's runner here, and the status line — failures and progress —
```
Replace:
```go
	// being left. It is cancelled rather than carried along: it would resume a
	// conversation the reader is no longer looking at.
	state.leaveAutoContinue()
	state.abandonMemoryRecallRead()
	if state.panel != nil && state.panel.kind == memoryRecallPanelKind {
		// The recall overlay names the conversation being left: it closes with
		// it, and a read still running for it cannot paint (plan 629).
		closeUIPanel(renderer, state)
	}
	if renderer != nil {
		// The footer's memories figures are the conversation's own, read from
		// its session tree: they leave with it, so the one now on screen never
		// wears the figures of the one before it — not even while its own read
		// is still running, and not if that read fails (plan 629).
		renderer.SetMemoryRecallCounts(0, 0)
	}
	state.sessionID = next
	// The event funnel gates painting on the conversation being looked at,
	// so the switch has to re-point it together with the surface.
	state.session.SetViewingSession(next)
	// The conversation's recall view is its own session tree's: the footer's
	// entry is read again for the one now on screen (plan 629).
	requestMemoryRecallRead(renderer, state)
	syncPlanModeIndicator(renderer, state)
	// The conversation's runtime follows the conversation: it is bound to its
	// project's runner here, and the status line — failures and progress —
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
		Directory:       footer.Directory,
		ModelRowID:      row,
	})
	// The footer's memories entry is read from this session tree's persisted
	// rows, so it moves with them: a session load and the two ends of a turn
	// are exactly when those rows can have changed (plan 585).
	refreshMemoryRecallFooter(renderer, session, sessionID)
	if !modelMoved {
		return
	}
```
Replace:
```go
		Directory:       footer.Directory,
		ModelRowID:      row,
	})
	if !modelMoved {
		return
	}
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
		if state.panel.cancelLSP != nil {
			state.panel.cancelLSP()
		}
	}
	state.panel = nil
	if renderer != nil {
```
Replace:
```go
		if state.panel.cancelLSP != nil {
			state.panel.cancelLSP()
		}
		if state.panel.kind == memoryRecallPanelKind {
			// The recall overlay's read dies with it: nothing it still returns
			// may paint into a panel the reader has closed (plan 629).
			state.abandonMemoryRecallRead()
		}
	}
	state.panel = nil
	if renderer != nil {
```
<!-- EDIT pkg/tui/run.go -->
Find:
```go
	st := panel.memoryRecall
	p := buildUIPanel(panel, "", width)
	layout := p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(termHeightOrDefault())-1, 0, false)
	top := st.sourceTop
	if top < 0 {
		top = layout.sideTop
	}
	st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)
}
```
Replace:
```go
	st := panel.memoryRecall
	p := buildUIPanel(panel, "", width)
	layout := p.layout(maxInt(1, width-viewportRightPadding), slashPanelHeight(termHeightOrDefault())-1, 0, false)
	// The pane's position is brought into the layout this key is read against
	// first: a resize moves where the pane can start, and a key moves the window
	// from where the reader sees it rather than from a row it can no longer
	// start at (plan 629).
	top := layout.sideTop
	if st.sourceTop >= 0 {
		top = clampInt(st.sourceTop, 0, layout.sideMaxScroll)
	}
	st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)
}
```
**本步结束后累计补丁块数 = 17**。

**Verify**：
1. `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/run.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
2. `Commands you will need` 第 3 条（`^TestMemoryRecall` 全组 29 个）：`exit=0`，`--- PASS:` = `29`，`--- FAIL:` = `0`，`no tests to run` = `0`。
3. `Commands you will need` 第 4 条（回归）：`exit=0`，`--- PASS:` = `84`（79 既有 + 5 新），`--- FAIL:` = `0`，`no tests to run` = `0`。
4. `Commands you will need` 第 5 条（架构门禁，先做 fresh worktree 准备）→ `arch_exit=0`，包结果行计数 = `1`。

### Step 4: 补上依赖驱动的异步用例（测试块 18）

一块：在文件末尾追加 `recallAwaitAnswer` 与 5 个新测试：`TestMemoryRecallOverlayAnswerFillsThePanel`、`TestMemoryRecallReadTimeoutAndFailureKeepTheFigures`、`TestMemoryRecallOverlayRefreshWhileOpen`、`TestMemoryRecallCloseAndStaleAnswersAreDropped`、`TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures`。**这是补测试（新增用例，不放宽任何缺陷断言）**：这些用例名了块 6 引入的 `memoryRecallReadMsg` / `handleMemoryRecallRead` / `requestMemoryRecallRead` / `memoryRecallReadTimeout`，在生产未修时无法编译（加上去会变成编译红，所以不放在 Step 1）；它们钉住的缺陷由 `Root cause and evidence` 的探针（失败静默、页脚清零、页脚与面板两套数字）与 `评审记录` 的反证（含 CR629-01 的 m8）证明。`TestMemoryRecallOverlayRefreshWhileOpen` 在末尾断言 `session.maxConcurrentReads() == 1`（块 2 的 `recallReadSession` 记的并发度），把「至多一个在飞」钉成不依赖 goroutine 调度时机的断言（评审 CR629-03）。

<!-- EDIT pkg/tui/recall_panel_test.go -->
Find:
```go
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry for a conversation whose read has not answered")
}
```
Replace:
```go
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry for a conversation whose read has not answered")
}

// recallAwaitAnswer takes the next answer the session posted, failing the test
// when none arrives: a read that never answers is a defect, not a slow test.
func recallAwaitAnswer(t *testing.T, s *recallReadSession) memoryRecallReadMsg {
	t.Helper()
	select {
	case msg := <-s.sent:
		read, ok := msg.(memoryRecallReadMsg)
		require.True(t, ok, "the read posted %T, want a recall read", msg)
		return read
	case <-time.After(3 * time.Second):
		t.Fatal("the recall read never answered")
		return memoryRecallReadMsg{}
	}
}

// TestMemoryRecallOverlayAnswerFillsThePanel pins the answer reaching the loop:
// the figures a read answers with are the ones the open overlay and the footer
// both state, and the line that said the read was running goes with it.
func TestMemoryRecallOverlayAnswerFillsThePanel(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)

	close(gate)
	msg := recallAwaitAnswer(t, session)
	require.Equal(t, state.memoryRecallRead.seq, msg.seq, "the answer names the generation the loop is waiting for")
	require.Equal(t, "s-main", msg.sessionID)
	require.True(t, handleMemoryRecallRead(r, state, msg), "the loop applies the read it asked for")
	require.NotNil(t, state.panel.memoryRecall.recall)
	applied := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, applied, "2 cited / 4 recalled")
	require.NotContains(t, applied, "Reading memory recall…")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
}

// TestMemoryRecallReadTimeoutAndFailureKeepTheFigures pins the two failure
// shapes: a read that outruns its deadline says so where the panel opened, and a
// read that fails after one that worked keeps the figures on screen — the panel
// kept its rows and said so, the footer kept its entry.
func TestMemoryRecallReadTimeoutAndFailureKeepTheFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	previous := memoryRecallReadTimeout
	memoryRecallReadTimeout = 20 * time.Millisecond
	t.Cleanup(func() { memoryRecallReadTimeout = previous })

	// The read never answers before its deadline.
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	stuck := newRecallReadSession(recallTestFixture())
	stuck.setGate(make(chan struct{}))
	state := &streamState{session: stuck, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	msg := recallAwaitAnswer(t, stuck)
	require.ErrorIs(t, msg.err, context.DeadlineExceeded, "the read's own deadline ends it")
	require.True(t, handleMemoryRecallRead(r, state, msg))
	require.NotNil(t, state.panel, "a read that ran out of time leaves the overlay on screen")
	timedOut := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, timedOut, "Could not read memory recall.")
	require.NotContains(t, timedOut, "Reading memory recall…", "the overlay stops saying it is reading")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall)

	// A read that works, then one that fails: the figures stay and the overlay
	// says the newest read did not land.
	memoryRecallReadTimeout = previous
	r = memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	state = &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall)
	session.setErr(errors.New("collector exploded"))
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, 4, state.panel.memoryRecall.recall.Counts.Recalled, "the last read that worked stays on screen")
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the footer keeps the figures a failed read did not replace")
	failed := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.Contains(t, failed, "Could not read memory recall.")
	require.Contains(t, failed, "2 cited / 4 recalled")

	// The next read that works clears the notice.
	session.setErr(nil)
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	cleared := strings.Join(recallPlainLines(recallPanelLayout(t, state.panel, 120)), "\n")
	require.NotContains(t, cleared, "Could not read memory recall.")
}

// TestMemoryRecallOverlayRefreshWhileOpen pins the open overlay following the
// conversation it is showing (plan 629 F30): a read that answers while the panel
// is open replaces its rows and the footer's figures together, the entry open on
// the detail stays open on its own row, and an entry the new read no longer
// lists returns the reader to the list inside the rows this read has.
func TestMemoryRecallOverlayRefreshWhileOpen(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	panel := state.panel
	require.NotNil(t, panel)
	openIndex := -1
	for i, entry := range panel.memoryRecall.entries {
		if entry.ID == "r1" {
			openIndex = i
		}
	}
	require.GreaterOrEqual(t, openIndex, 0)
	panel.memoryRecall.open(panel, openIndex)
	panel.cursor = 1
	panel.memoryRecall.sourceTop = 4

	// The tree grew. One read at a time: a second request while the first runs
	// starts no second read, and is served as soon as the first answers.
	session.setRecall(recallGrownFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	reads := session.readCount()
	requestMemoryRecallRead(r, state)
	recallAwaitStart(t, session)
	requestMemoryRecallRead(r, state)
	close(gate)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, memoryRecallCounts{Cited: 3, Recalled: 5}, r.memoryRecall)
	require.Equal(t, 5, panel.memoryRecall.recall.Counts.Recalled)
	rowsGrown := strings.Join(recallPlainLines(recallPanelLayout(t, panel, 120)), "\n")
	require.Contains(t, rowsGrown, "Cited 3×", "the detail shows the citations this read knows about")
	require.Equal(t, 1, panel.cursor, "the citation the reader was on stays selected")
	require.GreaterOrEqual(t, panel.memoryRecall.detail, 0, "the entry open on the detail stays open")
	require.Equal(t, "r1", panel.memoryRecall.entries[panel.memoryRecall.detail].ID)
	require.Equal(t, -1, panel.memoryRecall.sourceTop, "the Source block follows the new read's citations")
	// The request that arrived while the read ran is served now.
	recallAwaitStart(t, session)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, reads+2, session.readCount())
	require.Equal(t, 1, session.maxConcurrentReads(), "one bounded read runs at a time")

	// The entry the detail showed is gone: back to the list, inside this read's
	// rows.
	shrunk := recallTestFixture()
	shrunk.Recalled = shrunk.Recalled[1:2]
	shrunk.Cited = nil
	shrunk.Counts = memory.RecallCounts{Recalled: 1, Cited: 0}
	session.setRecall(shrunk)
	requestMemoryRecallRead(r, state)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)))
	require.Equal(t, -1, panel.memoryRecall.detail, "an entry the new read no longer lists returns the reader to the list")
	require.Len(t, panel.memoryRecall.entries, 1)
	require.Equal(t, 0, panel.cursor, "the cursor lands inside the rows this read has")
	require.Equal(t, memoryRecallCounts{Cited: 0, Recalled: 1}, r.memoryRecall, "the footer follows the read that replaced the rows")
}

// TestMemoryRecallCloseAndStaleAnswersAreDropped pins the generation and the
// cancel (plan 629 F10): an answer for a generation the loop has moved past or
// for another conversation never paints, a read that brought nothing recalled
// opens nothing, and an abandoned read never reopens a closed overlay.
func TestMemoryRecallCloseAndStaleAnswersAreDropped(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	r.SetMemoryRecallCounts(0, 0)
	session := newRecallReadSession(recallTestFixture())
	gate := make(chan struct{})
	session.setGate(gate)
	state := &streamState{session: session, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, r, state)
	recallAwaitStart(t, session)

	closeUIPanel(r, state)
	require.Nil(t, state.panel)
	close(gate)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)), "the abandoned answer is consumed")
	require.Nil(t, state.panel, "an abandoned read never reopens the overlay")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall)

	// A generation the loop has moved past, and another conversation's answer,
	// are both dropped rather than painted.
	clean := memoryRecallFooterScreen(t, 120, 40)
	clean.SetMemoryRecallCounts(0, 0)
	live := newRecallReadSession(recallTestFixture())
	other := &streamState{session: live, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, clean, other)
	recallAwaitStart(t, live)
	require.True(t, handleMemoryRecallRead(clean, other, recallAwaitAnswer(t, live)))
	seq := other.memoryRecallRead.seq
	require.True(t, handleMemoryRecallRead(clean, other, memoryRecallReadMsg{seq: seq - 1, sessionID: "s-main", recall: recallGrownFixture()}))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, clean.memoryRecall, "an answer for a generation the loop moved past is dropped")
	require.Equal(t, 2, other.panel.memoryRecall.recall.Counts.Cited)
	require.True(t, handleMemoryRecallRead(clean, other, memoryRecallReadMsg{seq: seq, sessionID: "s-other", recall: recallGrownFixture()}))
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, clean.memoryRecall, "an answer for another conversation is dropped")
	require.Equal(t, 2, other.panel.memoryRecall.recall.Counts.Cited)

	// A conversation with nothing recalled opens nothing: the overlay the click
	// opened is taken back down, and the footer carries no entry.
	empty := memoryRecallFooterScreen(t, 120, 40)
	empty.SetMemoryRecallCounts(2, 4)
	nothing := newRecallReadSession(&memory.MemoryRecall{})
	quiet := &streamState{session: nothing, sessionID: "s-main"}
	recallOpenWithoutWaiting(t, empty, quiet)
	recallAwaitStart(t, nothing)
	require.True(t, handleMemoryRecallRead(empty, quiet, recallAwaitAnswer(t, nothing)))
	require.Nil(t, quiet.panel, "a conversation with nothing recalled opens nothing")
	require.Equal(t, memoryRecallCounts{}, empty.memoryRecall)
}

// TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures pins the two halves
// together (plan 629): the figures leave with the conversation, and a read that
// fails for the one now on screen keeps nothing rather than resurrecting the
// previous conversation's numbers.
func TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures(t *testing.T) {
	t.Cleanup(func() { setUIPanelActive(false) })
	r := memoryRecallFooterScreen(t, 120, 40)
	require.Equal(t, memoryRecallCounts{Cited: 2, Recalled: 4}, r.memoryRecall, "the fixture opens on s-main's figures")
	session := newRecallReadSession(recallTestFixture())
	// The conversation switching in fails its read: a collector error is what the
	// footer's entry must survive as nothing at all.
	session.setErr(errors.New("collector exploded"))
	state := &streamState{session: session, sessionID: "s-main"}

	switched, _, err := switchStreamSession(context.Background(), state, r, NewTracker(), "s-2")
	require.NoError(t, err)
	require.True(t, switched)
	require.True(t, handleMemoryRecallRead(r, state, recallAwaitAnswer(t, session)), "the failed read is consumed")
	require.Equal(t, memoryRecallCounts{}, r.memoryRecall, "a failed read leaves no figures, and none from the conversation that left")
	repaintPeerPanelScreen(r)
	require.Less(t, r.vpMemoriesSpan.row, 0, "no memories entry while this conversation has no figures")
}
```
**本步结束后累计补丁块数 = 18**（全量回放）。

**Verify**：
1. 焦点（`Commands you will need` 第 1 条）：`exit=0`、`grep -c '^--- PASS:'` = `10`、`--- FAIL:` = `0`、`no tests to run` = `0`，10 个测试名各有一行 `--- PASS:`。
2. `Commands you will need` 第 3 条（`^TestMemoryRecall` 34 个）：`exit=0`、`--- PASS:` = `34`、`--- FAIL:` = `0`、`no tests to run` = `0`。
3. `Commands you will need` 第 4 条（回归 89 个）：`exit=0`、`--- PASS:` = `89`、`--- FAIL:` = `0`、`no tests to run` = `0`。
4. `Commands you will need` 第 7 条（竞态）：`exit=0`、`--- PASS:` = `11`、`WARNING: DATA RACE` = `0`。
5. `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/run.go` → 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` → exit 0。
6. `Commands you will need` 第 5 条（架构门禁）→ `arch_exit=0`，包结果行计数 = `1`。
7. `Commands you will need` 第 6 条（全包 `./pkg/tui`）→ `ok`（作者实跑 `ok … 235.549s`，无 FAIL）。

## Test plan

新增 10 个测试与 16 个 helper，全部在 `pkg/tui/recall_panel_test.go`（In scope），比对对象是既有的 `TestMemoryRecallOverlayOpensFromFooterClick` / `TestMemoryRecallFooterEntryIsDrawnWithItsCounts` / `TestMemoryRecallChatSessionReadsTheCollector` / `TestMemoryRecallSourcePaneScrollsWithArrowKeys` 的写法。异步时序全部用 channel（`started` / `gate` / `sent`）确定性地摆，**没有 sleep 竞速**；唯一与时间有关的用例把 `memoryRecallReadTimeout` 临时改成 20ms 并用 `t.Cleanup` 还原（与同包 `image_open_test.go` 对 `composerHintTimeout` 的做法同型），它等的是「ctx 必然过期」而不是「跑得快」。

| 测试 | 步骤 | 覆盖 |
|---|---|---|
| `TestMemoryRecallOverlayOpensWithoutWaitingForTheRead` | Step 1 | 缺陷回归（F10）：`recallReadSession` 用 `gate` 卡住读；`openMemoryRecallPanel` 必须立刻返回（红态：3 秒后 `opening the recall overlay waited for the collector read`）；返回后 `state.panel` 已在屏上、`memoryRecall.recall == nil`、面板正文含 `Reading memory recall…`、页脚还没计数；交给采集器的 ctx **有 deadline** 且 `Done() != nil`。 |
| `TestMemoryRecallOverlayCloseCancelsTheReadInFlight` | Step 1 | 缺陷回归（F10 取消）：打开后（读被卡住）`closeUIPanel` → 面板 nil、交给采集器的 ctx 的 `Done()` 必须已关闭（红态：3 秒后 `closing the recall overlay left its read running`）。`t.Cleanup` 先放 gate 再等 goroutine 收尾，不留泄漏。 |
| `TestMemoryRecallFooterFailureKeepsTheEntry` | Step 1 | 缺陷回归（F28 页脚）：成功读（`memories 2/4`）后读"回来是空的"→ 计数仍 2/4、页脚仍画 `memories 2/4`、`vpMemoriesSpan.row >= 0`（红态：`{0,0}`，条目与命中区一起消失）；读报错（`errors.New("collector exploded")`）→ 仍 2/4；再成功读到 3/5 → 跟着变。 |
| `TestMemoryRecallSessionSwitchDropsTheFootersFigures` | Step 1 | 缺陷回归（CR629-01，F28 的跨会话面）：120×40 页脚先带 s-main 的 `{2,4}`，换到 s-2（会话读 `recallGrownFixture()` = 3/5，异步未回）→ 页脚必须 `{}`（红态：`expected: {Cited:0, Recalled:0} actual: {Cited:3, Recalled:5}`——基线在 `switchStreamSession` 里同步读并把新会话的数字直接写上，而本计划的修法是「清掉 + 等自己的读」）；`repaintPeerPanelScreen` 后 `vpMemoriesSpan.row < 0`（页脚不画旧条目）。 |
| `TestMemoryRecallResizeClampsTheSourcePane` | Step 1 | 缺陷回归（F30 resize）：`recallPanelFor(recallLongSourceFixture(20, 8, 9), 0)` 直接造详情（不依赖异步打开），120×24 把 Source 栏滚到底（`sourceTop == sideMaxScroll`）；`setForcedTermSize(120, 40)` 后 `sideMaxScroll` 变小，按一次 `↑` 后 `sourceTop == max(0, tall-1)`（红态：`expected: 0 actual: 1`，即死键）；再 60×24 `drawUIPanel` 后 `ViewportScrollOverlay` 能把 body 滚下去（偏移 > 0），回到 120×24 `drawUIPanel` 后偏移被夹回 0，且屏上同时有 `Cited` 与 `Source  lines 8-9`（分栏重排）。 |
| `TestMemoryRecallOverlayAnswerFillsThePanel` | Step 4 | 交付面（F10）：放 gate 后收到的答复 `seq == state.memoryRecallRead.seq`、`sessionID == "s-main"`；`handleMemoryRecallRead` 应用后面板`2 cited / 4 recalled`、`Reading memory recall…` 消失、页脚 `{2,4}`。 |
| `TestMemoryRecallReadTimeoutAndFailureKeepTheFigures` | Step 4 | 超时 + F28 面板：`memoryRecallReadTimeout = 20ms` + 永不打开的 gate → 答复 `context.DeadlineExceeded`、面板留着并画 `Could not read memory recall.`、不再画 `Reading memory recall…`、页脚仍空；随后（正常上限）成功读 → 再让读报错 → 面板**保留** 4 recalled 的行与 `2 cited / 4 recalled` 并加一句错误提示、页脚仍 `{2,4}`；再成功读 → 提示消失。 |
| `TestMemoryRecallOverlayRefreshWhileOpen` | Step 4 | F30 数据面 + 并发闸：详情开在 `r1`、引用光标 1、`sourceTop = 4`；会话换成 `recallGrownFixture()`（5 recalled / 3 cited / r1 多一条引用），带 gate 的刷新读期间再 `requestMemoryRecallRead` 一次 → 放 gate 应用后：面板 5/3、页脚 `{3,5}`、详情仍在 `r1`、引用光标仍 1、`sourceTop == -1`、正文含 `Cited 3×`；`again` 立刻补读一轮（`reads+2`）、`session.maxConcurrentReads() == 1`（**至多一个在飞**，并发度由 `recallReadSession` 自己的 `mu` 记；该并发度断言是补充不变量，m6「删单飞闸」的捕获由 `seq`/页脚断言承担——评审 CR629-03 闭环实测：出厂补丁上并发度断言恒真，m6 下 10/10 红）；再把会话换成只 1 条且不含 `r1` 的视图 → 应用后 `detail == -1`、`entry` 只剩 1、`cursor == 0`、页脚 `{0,1}`。 |
| `TestMemoryRecallCloseAndStaleAnswersAreDropped` | Step 4 | 代次/跨会话/空视图：关闭面板后放弃的答复被消费但不再开面板、页脚不变；手搓 `seq-1` 的答复被丢弃（页脚与面板不动）；`sessionID: "s-other"` 的答复被丢弃；`Recalled == 0` 的答复把打开的面板关掉并把页脚清零（与既有 `TestMemoryRecallOverlayOpensFromFooterClick` 的"什么都没召回就什么都不开"一致）。 |
| `TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures` | Step 4 | 缺陷回归（CR629-01 的第二半）：页脚带 s-main 的 `{2,4}` → 读会报错的会话换到 s-2 → `switchStreamSession` + 应用那条失败答复 → 页脚 `{}`、`vpMemoriesSpan.row < 0`（红态对应评审探针 `PROBE after failed read for s-B: counts={Cited:2 Recalled:4}`；本测试在 Step 4，但它的守卫是块 14 的清零，m8 反证会让它变红）。 |

回归（`Commands you will need` 第 4 条 = 89 个顶层用例）：重点是 `TestMemoryRecallOverlayOpensFromFooterClick`（`fakeSession` 无 `NotifyUIMessage` → 走 Owner decision 2 的就地有界读，行为与今天一致：打开即带数据、空视图不开）、`TestMemoryRecallChatSessionReadsTheCollector`（真 `ChatSession` + `refreshMemoryRecallFooter` 同步路径仍把 1/2 画到页脚）、625 的 4 个 `TestMemoryRecallSource*`（分栏滚动/堆叠滚动/软换行/清洗语义不变）、`TestMemoryRecallSourcePaneScrollsWithArrowKeys`（`↑`/`↓`/换引用/点引用行仍然按 625 的语义走）、`TestMemoryRecallPanelSourceStaysPinnedWhenCitedScrolls`、617 的 `TestPanelHitsAtDropsRowsOutsideTheWindow` 等同前缀用例。另加 `./pkg/architecture`、全包 `./pkg/tui`、可选 `-race`。预期全绿。

## Done criteria

每条都在 worktree 根、路径限定，作者已在 `/tmp` 树实跑核过：

- [ ] `gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/run.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- [ ] 焦点（`Commands you will need` 第 1 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/p629_focus.log` = `10`，`grep -c '^--- FAIL:'` = `0`，`grep -c 'no tests to run'` = `0`，且 10 个测试名各有一行 `--- PASS:`。
- [ ] `^TestMemoryRecall` 全组（第 3 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/p629_recall.log` = `34`，`--- FAIL:` = `0`，`no tests to run` = `0`。若同一 worktree 已合入计划 630/631/632 等同前缀用例，`--- PASS:` 等于 `34 + 它们新增的同前缀用例数`：两态判据都是 `--- FAIL:` = `0`、`no tests to run` = `0`、本计划 10 个测试名各有一行 `--- PASS:`，并把实际 PASS 数写进报告。
- [ ] 回归（第 4 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/p629_regress.log` = `89`，`--- FAIL:` = `0`，`no tests to run` = `0`（同样的同前缀增量说明：实际数写进报告）。
- [ ] 全包 `./pkg/tui`（第 6 条）→ `ok`，无 FAIL。
- [ ] 架构门禁（第 5 条，先做 fresh worktree 准备）→ `arch_exit=0`，`grep -E '^ok[[:space:]]+github.com/forebrain-harness/forebrain-harness/pkg/architecture' /tmp/p629_arch.log | wc -l` = `1`。
- [ ] 竞态（第 7 条）→ `exit=0`，`grep -c '^--- PASS:' /tmp/p629_race.log` = `11`，`grep -c 'WARNING: DATA RACE'` = `0`。
- [ ] 新符号落地计数（全部实跑核过）：`grep -c '^func requestMemoryRecallRead' pkg/tui/recall_panel.go` = `1`；`^func handleMemoryRecallRead` = `1`；`^type memoryRecallReadMsg` = `1`；`^type memoryRecallReads` = `1`；`^func readMemoryRecall` = `1`；`func (s \*streamState) abandonMemoryRecallRead` = `1`；`^func (st \*memoryRecallPanelState) replace` = `1`；`^func (st \*memoryRecallPanelState) fail` = `1`；`grep -c 'memoryRecallReadingLine' pkg/tui/recall_panel.go` = `3`；`grep -c 'memoryRecallErrorNotice' pkg/tui/recall_panel.go` = `3`；`grep -c 'memoryRecallReadTimeout' pkg/tui/recall_panel.go` = `4`；`grep -c 'context.Background()' pkg/tui/recall_panel.go` = `2`（都在 `WithTimeout` 的 base 上，**没有**裸调 `source.MemoryRecall(context.Background()`）；`grep -c 'source.MemoryRecall(context.Background()' pkg/tui/recall_panel.go` = `0`；`grep -c 'SetMemoryRecallCounts(0, 0)' pkg/tui/recall_panel.go` = `2`（能力判定一处 + 空视图一处，失败路径不再是其中之一）。
- [ ] `run.go` 接线计数：`grep -c '^	memoryRecallRead memoryRecallReads' pkg/tui/run.go` = `1`（Tab 缩进的那个字段声明，`grep -c 'memoryRecallRead'` 含注释是 `2`）；`grep -c 'requestMemoryRecallRead' pkg/tui/run.go` = `2`；`grep -c 'abandonMemoryRecallRead' pkg/tui/run.go` = `2`；`grep -c 'handleMemoryRecallRead' pkg/tui/run.go` = `1`；`grep -c 'refreshMemoryRecallFooter' pkg/tui/run.go` = `1`（只剩启动那一处）；`grep -c 'memoryRecallReads' pkg/tui/run.go` = `1`；`grep -c 'renderer.SetMemoryRecallCounts(0, 0)' pkg/tui/run.go` = `1`（换会话清零页脚，CR629-01 的守卫，且它在 `switchStreamSession` 里）。
- [ ] 新测试与 helper 计数：`grep -c '^func TestMemoryRecallOverlayOpensWithoutWaitingForTheRead\|^func TestMemoryRecallOverlayCloseCancelsTheReadInFlight\|^func TestMemoryRecallFooterFailureKeepsTheEntry\|^func TestMemoryRecallResizeClampsTheSourcePane\|^func TestMemoryRecallSessionSwitchDropsTheFootersFigures\|^func TestMemoryRecallOverlayAnswerFillsThePanel\|^func TestMemoryRecallReadTimeoutAndFailureKeepTheFigures\|^func TestMemoryRecallOverlayRefreshWhileOpen\|^func TestMemoryRecallCloseAndStaleAnswersAreDropped\|^func TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures' pkg/tui/recall_panel_test.go` = `10`；`grep -c '^func recallReadSession\|^func newRecallReadSession\|^func (s \*recallReadSession)' pkg/tui/recall_panel_test.go` = `9`；`grep -c '^func recallAwaitAnswer\|^func recallAwaitStart\|^func recallOpenWithoutWaiting\|^func recallGrownFixture\|^func recallPaneMaxScroll\|^func recallOverlayOffset\|^func recallPaintedOverlay' pkg/tui/recall_panel_test.go` = `7`；`grep -c 'maxConcurrentReads' pkg/tui/recall_panel_test.go` = `3`；`grep -c '^func TestMemoryRecall' pkg/tui/recall_panel_test.go` = `33`；`grep -rn '^func TestMemoryRecall' pkg/tui/ | wc -l` = `34`；`grep -c 'Reading memory recall' pkg/tui/recall_panel_test.go` = `3`；`grep -c 'Could not read memory recall\.' pkg/tui/recall_panel_test.go` = `3`；`grep -c 'TODO: ' pkg/tui/recall_panel.go pkg/tui/run.go` 每文件 `0`。
- [ ] **F30 口径（评审 CR629-02）**：本条不得被当作「F30 resize 全闭」的证据——本计划固定的是状态/按键层（打开中刷新、resize 后第一下键从屏上那一行走、滚动/光标/详情夹取、分栏↔堆叠在下一次重建时一致），**纯 resize 的即时重排不在本计划**（Owner decision 14）；报告里引用 `TestMemoryRecallResizeClampsTheSourcePane` 时按这个口径写。
- [ ] 文案逐字在位：`grep -c 'const memoryRecallReadingLine = "Reading memory recall…"' pkg/tui/recall_panel.go` = `1`；`grep -c 'const memoryRecallErrorNotice = "Could not read memory recall."' pkg/tui/recall_panel.go` = `1`（均无中点 `·`）；`grep -c '·' pkg/tui/recall_panel.go` = `0`。
- [ ] 未触碰清单：`git status --porcelain -- pkg/memory frontend editors pkg/gateway pkg/architecture pkg/tui/render.go pkg/tui/overlays.go pkg/tui/notify.go pkg/tui/chat_session.go pkg/tui/chat_slash.go pkg/tui/run_test.go pkg/tui/tty_session.go` 为空；`git status --porcelain -- pkg/tui/reducer.go` 为空（本计划无需改它，Owner decision 12 的 `overlayScrollOffset` 夹取是既有行为）；`git status --porcelain -uall -- pkg/tui | grep -c '^??'` = `0`（不新建文件）。
- [ ] `git status --porcelain -- pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/reducer.go pkg/tui/run.go` 只列出这 4 个路径（提交后为空）。
- [ ] 越界检查（允许清单过滤后必须为空）——下方代码块 → `wc -l` = `0`、`cat` 无内容。允许项只有三类：本计划 In scope 的 4 个文件；主树预存的 Excerpt 修复（`pkg/memory/recall.go`、`pkg/memory/recall_test.go`、`frontend/src/lib/memoryRecall.ts`、`frontend/src/components/chat/MemoryRecallPopover.test.ts`）与 `plans/README.md`；同 worktree 已合入的兄弟计划（627/630/631/632/633）各自自己的 In scope 文件。**其它任何路径被改动都判红**。
- [ ] 逻辑提交（Conventional Commits，`-s` + `Executed-by: qkey/deepseek-flash@max` footer），未 push。

```bash
# 8) 越界检查：Step 0 记录的 START_SHA 以来的全部改动（已提交 + 未提交 + 已暂存）减去允许清单，剩下的必须为空
START_SHA=$(cat /tmp/p629_start_sha 2>/dev/null); echo "START_SHA=$START_SHA"; echo "HEAD=$(git rev-parse HEAD)"
test -n "$START_SHA" || echo "FATAL: /tmp/p629_start_sha 缺失，本条的 0 行结果无效——先回 Step 0 第 1 条补记"
{ git diff --name-only "$START_SHA" HEAD; git diff --name-only; git diff --name-only --cached; } | sort -u \
  | grep -v -E '^(pkg/tui/recall_panel\.go|pkg/tui/recall_panel_test\.go|pkg/tui/reducer\.go|pkg/tui/run\.go)$' \
  | grep -v -E '^(pkg/memory/recall\.go|pkg/memory/recall_test\.go|frontend/src/lib/memoryRecall\.ts|frontend/src/components/chat/MemoryRecallPopover\.test\.ts|plans/README\.md)$' \
  > /tmp/p629_boundary.txt
wc -l < /tmp/p629_boundary.txt; cat /tmp/p629_boundary.txt
```

`START_SHA` 为空说明 Step 0 的第 1 条被跳过：回到 Step 0 补记，**不要**拿 `7d193fea` 或别的 commit 顶替。第 8 条要求先完成逻辑提交（`$START_SHA..HEAD` 才有内容）；若尚未提交，前两段 diff 仍会覆盖工作区里的改动。

## STOP conditions

1. Step 0 的任一 grep 计数/内容与期望不符——尤其 `pkg/tui/recall_panel.go` 的 `const recallSplitMinContentWidth = 60`、`memoryRecallPanelState`、`stepCitation` 收尾、`openMemoryRecallPanel`、`refreshMemoryRecallFooter`、`buildMemoryRecallPanel` 头；`pkg/tui/run.go` 的 `flushNotifications`/`idleNotifications`、`handlePaidTierNotification` 区域、`case RunEndedMsg:`、`closeUIPanel`、`switchStreamSession` 换会话三行、`refreshSessionFooter` 尾段、`recallScrollSource` 主体；`pkg/tui/recall_panel_test.go` 的 import 块与文件末尾 4 行——与 `Current state` 摘录对不上（内容漂移，行号移动不算）。
2. 前置计划 625 的契约符号不在：`grep -c '^func recallScrollSource' pkg/tui/run.go` 不是 `1`，或 `grep -c 'st.sourceTop = clampInt(top+step, 0, layout.sideMaxScroll)' pkg/tui/run.go` 不是 `1`，或 `sourceTop` 在 `pkg/tui/recall_panel.go` 里计数不是 `7`（说明 625 没合入或又被改回）。
3. 需要修改 Out of scope 文件才能让测试通过——尤其 `pkg/tui/render.go`（`drawUIPanel` / `buildUIPanel` / `slashPanel` / `SetOverlayPanel` / `SetMemoryRecallCounts` / `memoryRecallFooterSegment`）、`pkg/tui/notify.go`（想把 `memoryRecallReadMsg` 挪进去）、`pkg/tui/chat_session.go`（想加 `NotifyUIMessage` 之外的方法）、`pkg/tui/run_test.go`（想给 `fakeSession` 加字段/方法）、`pkg/tui/platform_unix.go`（想改 resize watcher）、`pkg/memory/**`（想改 `MemoryRecall` 语义或给它加参数）；或需要新建文件（`pkg/tui/recall_async.go` / `_test.go`）。
4. 架构门禁（`TestTestFilesCorrespondToProductionFiles` / `TestFileNamesHaveAtMostTwoUnderscores` / `fanOutBudgets` / 分层规则 / SQL 快照或 schema 迁移约束）要求超出本计划契约——例如要求把新 helper 搬出 `recall_panel.go`、或新增包级 import 触发 fan-out 预算（本计划**不新增任何 import**：`recall_panel.go` 已 import `context`/`strings`/`time`，`run.go` 已 import 需要的；若门禁要求改预算表或白名单即停下报告）。
5. Verify 失败形态不对：Step 1 的红态不是 5 条断言失败（出现 `build failed` / `no tests to run` / 数量不是 5 / 某个用例挂住不返回），或 Step 2 的中间态不是「26 PASS / 3 FAIL 且失败恰为 `TestMemoryRecallOverlayCloseCancelsTheReadInFlight`、`TestMemoryRecallResizeClampsTheSourcePane` 与 `TestMemoryRecallSessionSwitchDropsTheFootersFigures`」，或同一 Verify 修复一次后第二次仍失败——停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件/包上（例如 631 正在改的 `recall_panel.go` 的 Source 标签或 `MemoryRecallPopover.*`、627 的 `pkg/memory/recall.go`、616/623 的 `memory_panel*`）——原样上报，不修、不回退、不绕过。
7. 某个 `Find` 锚在目标文件里匹配次数不是 1（含块 3 的 `recallSplitMinContentWidth` 段、块 6–8 的 `openMemoryRecallPanel` 主体、块 9 的 `refreshMemoryRecallFooter`、块 11 的 `idleNotifications` 段、块 14 的 `leaveAutoContinue()` … `SetViewingSession(next)` 段、块 17 的 `recallScrollSource` 主体）；或 Step 0 发现这些位置已经带本计划的新符号（`memoryRecallRead` / `handleMemoryRecallRead` / `requestMemoryRecallRead` / `memoryRecallReadingLine` / `notice`）。
8. 实跑发现 `state.session.(interface{ NotifyUIMessage(any) })` 为假却又期望异步（例如 `*ChatSession` 没有 `NotifyUIMessage`），或 `ChatSession.MemoryRecall` 在 goroutine 里不安全（需要加锁/加字段才能读）——那说明 Owner decision 1/2 的前提失效，停下报告，**不要**临时改 `chat_session.go` 或退化成同步读。
9. 实跑发现 `handleMemoryRecallRead` 的 `msg.seq != reads.seq` 丢弃会把 `inflight` 卡在 true（新读永不发起），或 `again` 分支导致读自激循环（`readCount` 增长不止 `+2`）——那说明代次/闸契约被改坏，停下报告，不要靠加 sleep 掩盖。

## Maintenance notes

- **延迟与线程**：事件循环上不再有采集器读（探针证明原来会阻塞）；一次请求只起 1 个 goroutine，跑完即退（`defer cancel()`），`reads.inflight` 保证同一时刻最多 1 个在飞，连续触发最多补 1 轮（`again`）。回主循环要经过会话说通知队列一跳（`NotifyUIMessage` → `notifyUI` → dispatcher → `notifyQ.Push`），所以答复在循环的下一次 `drainNotifications`/`awaitInputOrSignal` 被处理；期间终端不冻结，面板已显示 `Reading memory recall…`（owner 红线：阻塞式交互必须给活进度反馈）。
- **超时取舍（评审 CR629-04 显式交 owner）**：`memoryRecallReadTimeout = 3 * time.Second` 是硬上限；采集器读合法地超过 3 秒（大会话树、或计划 627 未合入）会按失败上报（页脚无条目、开着的面板写 `Could not read memory recall.`），启动读最坏让首帧推迟 3 秒且期间无进度反馈。换口径只改这一个数（或给启动读另立一条路，那要动 `run()` 的通知接线，超出本计划）。
- **换会话**：`switchStreamSession` 除了放弃在飞读、关 recall overlay，还把页脚计数清零（`renderer.SetMemoryRecallCounts(0, 0)`）——页脚的 `memories M/N` 是会话级事实，随会话离开；否则新会话第一次读失败（3 秒超时、`ErrSessionNotOwned`、采集器报错）会把上一个会话的数字留在页脚上（评审 CR629-01 的探针原文：`PROBE after failed read for s-B: counts={Cited:2 Recalled:4} footer="… memories 2/4 ⇄ 1 …"`）。「失败保留上一份」因此是**同一会话内**的语义。
- **生命周期 / 无泄漏**：每次读带 `WithTimeout`（3 秒）；`closeUIPanel`、`switchStreamSession`、换会话都会 `abandonMemoryRecallRead()`（取消 + 代次前移），被放弃的答复永远过期被丢弃；进程退出不等待在飞读（它有上限，迟到的答复落到没人读的队列）。goroutine 内部只持有 `source`/`ctx`/`notifier` 局部量，不持有 `state`/面板/renderer，符合"非主 goroutine 不改 UI"。
- **竞态**：`state.memoryRecallRead` 与面板状态只由主循环读写（请求、丢弃、应用都落在循环上）；`recallReadSession` 用自己的 `mu` 保护 `reads`/`ctxs`/`recall`/`err`/`gate`，答复只经 channel。`-race` 实跑 0 warning（见评审记录）。
- **内存/上界**：每次应用只替换 `entries` 切片（采集器返回的规模）；`notice` 是常量串；不累积历史读。`overlayScrollOffset`/`sourceTop`/`panel.cursor`/`detail` 四处都有夹取点（paint、`recallScrollSource`、`replace`、`memoryRecallCursor`）。
- **健壮性**：`err != nil || recall == nil`、`msg.seq` 过期、`msg.sessionID` 跨会话、`Recalled < 1`、面板已关、面板是别的 kind、`renderer == nil` 都各有明确分支（对应 `handleMemoryRecallRead` 的守卫）；读忽略 ctx（不守 deadline）时 goroutine 仍会被 `cancel()` 打断的结果投回并被丢弃，不会卡住循环。
- **跨平台**：纯字符串/整数/channel 逻辑，无路径、无 `SIGWINCH` 直连、无换行差异，macOS/Windows/Linux 一致（Windows 的 resize 轮询 watcher 不在本计划范围）。
- **reviewer 必查点**：① `recall_panel.go` 里没有裸 `context.Background()` 调 `MemoryRecall`（`grep -c 'source.MemoryRecall(context.Background()'` = 0）；② `refreshMemoryRecallFooter` 失败分支不再 `SetMemoryRecallCounts(0, 0)`（只剩能力判定与空视图两处）；③ `openMemoryRecallPanel` 是「先画再请求」；④ `handleMemoryRecallRead` 的丢弃分支**不**清 `inflight`；⑤ `requestMemoryRecallRead` 在 `inflight` 时不增 `seq`；⑥ `closeUIPanel` 只在 `kind == memoryRecallPanelKind` 时放弃读；⑦ `switchStreamSession` 关掉 recall overlay 后再换 `sessionID`；⑧ `refreshSessionFooter` 不再有 recall 读，启动那一处仍在；⑨ `recallScrollSource` 先夹后走（`layout.sideTop` 与 `clampInt(st.sourceTop, 0, sideMaxScroll)` 两条路都在）；⑩ 既有 `TestMemoryRecall*` / `TestOverlay*` / `TestPanel*` / `TestHandleMouse*` / 625 的 `TestMemoryRecallSource*` 一个断言都没改写；⑪ `switchStreamSession` 里页脚计数清零紧跟「放弃在飞读 + 关 recall overlay」、在 `state.sessionID = next` 之前（`grep -c 'renderer.SetMemoryRecallCounts(0, 0)' pkg/tui/run.go` = 1）；⑫ `TestMemoryRecallOverlayRefreshWhileOpen` 末尾断言 `maxConcurrentReads() == 1`（且不再有依赖调度时机的 `readCount` 中途断言）。
- **刻意延后（不在本计划，已报告）**：① **纯 resize 重绘不重建面板结构**（Owner decision 14，探针原文见上）——`drawUIPanel`/`slashPanel` 在 `pkg/tui/render.go`，最小后续改法是给面板安装留一个重建钩子（`SetOverlayPanel` 增加一个 `func(width int) slashPanel` 形态的参数或 `Renderer` 加一个 `overlayPanelBuild` 字段），由 `paintViewportLocked` 在宽度变化时重建；那会改 `render.go`（Out of scope），且同样影响 peers/anchors 等所有按宽度构建结构的面板，需要独立评审。读者任何一次按键/鼠标事件后即恢复正确（本计划保证那时状态与模式一致）。② 子代理在后台结束时的引用行要到下一回合结束才刷新页脚/面板（与计划 585 的触发语义一致；`SubagentEndedMsg` 不在本计划触发列表）。③ 采集器本身变慢的根治在计划 627（F10 采集器侧窄查询）；本计划只管 TUI 不冻结。④ 启动读仍同步（有界 3 秒）：`PrependUINotify` 在 `run()` 后段接线，提前移动它会影响启动阶段丢弃语义，超出本计划。
- **回滚**：`git revert` 单个提交即可（3 个文件、纯内存视图状态与读取时序、无持久化/SQL/schema 影响；`streamState.memoryRecallRead` 是运行时状态，回滚不需数据迁移）。

## 评审记录

### 起草 dry-run 自验（作者实跑；第 1 轮修订后已按 18 块重测）

- **基线树（隔离副本）**：作者用 `python3 /tmp/memory-plans-gen/mktree.py <树> --from-tree /private/tmp/memory-plans-gen/base/for-629 --go` 建了专属树：`/private/tmp/p629r1`（作者目标树，代码在此成形）、`/private/tmp/p629f`（全量回放 18 块）、`/private/tmp/p629rd`（`--upto-block 2` 红态）、`/private/tmp/p629s2`（`--upto-block 11`）、`/private/tmp/p629s3`（`--upto-block 17`）、`/private/tmp/p629m`（mutation 副）、`/private/tmp/p629v2`（用**写好的计划文件本身**再回放一次的对照树）。主检出只读、零写入；测完删除全部临时树（保留 `/tmp/memory-plans-gen/base/`、`replay.py`、`mktree.py`、`plans.json`）。**未**跑 `go clean -cache`，Go 用默认共享 `GOCACHE`（只把 `FOREBRAIN_HOME`/`GOTMPDIR` 指向树内）。
- **完整回放**：
  `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/p629f` →
  `OK: edits=18 new_files=0 files=pkg/tui/recall_panel.go,pkg/tui/recall_panel_test.go,pkg/tui/run.go`；回放结果与作者目标树 4 个文件逐字节相同（`diff -q` 全部 same，`reducer.go` 无差异）；用本计划文件本身回放到 `/private/tmp/p629v2` 也一样逐字节相同；`gofmt -l pkg/tui/recall_panel.go pkg/tui/recall_panel_test.go pkg/tui/run.go` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui` exit 0。
- **红态验证**（`--upto-block 2`，只 Step 1 的两块）：`edits=2 new_files=0 files=pkg/tui/recall_panel_test.go`；跑 `Commands you will need` 第 2 条 → `exit=1`，`--- FAIL:` = `5`，`--- PASS:` = `0`，`no tests to run` = `0`，`build failed` = `0`（**编译通过**，5 条全是断言失败）。逐条原文：
  1. `TestMemoryRecallOverlayOpensWithoutWaitingForTheRead`：`recall_panel_test.go:1564: opening the recall overlay waited for the collector read`（3.00s）
  2. `TestMemoryRecallOverlayCloseCancelsTheReadInFlight`：`recall_panel_test.go:1612: closing the recall overlay left its read running`（3.00s）
  3. `TestMemoryRecallFooterFailureKeepsTheEntry`：`recall_panel_test.go:1631: Not equal: expected: tui.memoryRecallCounts{Cited:2, Recalled:4} actual: tui.memoryRecallCounts{Cited:0, Recalled:0}` + `a read that brought nothing back keeps the figures on screen`
  4. `TestMemoryRecallResizeClampsTheSourcePane`：`recall_panel_test.go:1669: Not equal: expected: 0 actual: 1` + `↑ moves the pane one row from the row it is drawn at`
  5. `TestMemoryRecallSessionSwitchDropsTheFootersFigures`（CR629-01 的新回归）：`recall_panel_test.go:1705: Not equal: expected: tui.memoryRecallCounts{Cited:0, Recalled:0} actual: tui.memoryRecallCounts{Cited:3, Recalled:5}` + `the footer shows no figures until this conversation's own read answers`
- **中间态验证**：
  - `--upto-block 11`（Step 2 后：驱动 + `streamState` 字段，接线未做）：`^TestMemoryRecall` 全组 `exit=1`、`--- PASS:` = `26`、`--- FAIL:` = `3`（`TestMemoryRecallOverlayCloseCancelsTheReadInFlight` 3.00s、`TestMemoryRecallResizeClampsTheSourcePane` 0.01s、`TestMemoryRecallSessionSwitchDropsTheFootersFigures` 0.00s），其余 24 个既有 + `TestMemoryRecallOverlayOpensWithoutWaitingForTheRead` + `TestMemoryRecallFooterFailureKeepsTheEntry` 全绿。与 Step 2 的 Verify 逐项一致。
  - `--upto-block 17`（Step 3 后：接线 + 夹取，Step 4 的 5 个用例还没加）：`^TestMemoryRecall` 全组 `exit=0`、`--- PASS:` = `29`、`--- FAIL:` = `0`；同一步的回归 `-run` = `84` PASS（79 既有 + 5 新）。
- **绿态验证**（全量 18 块回放后，`/private/tmp/p629f`）：
  - 焦点（第 1 条）：`exit=0`、`grep -c '^--- PASS:' /tmp/p629_focus.log` = `10`、`--- FAIL:` = `0`、`no tests to run` = `0`；10 条 `--- PASS:` 逐条：`TestMemoryRecallOverlayOpensWithoutWaitingForTheRead`、`TestMemoryRecallOverlayCloseCancelsTheReadInFlight`、`TestMemoryRecallFooterFailureKeepsTheEntry`、`TestMemoryRecallResizeClampsTheSourcePane`、`TestMemoryRecallSessionSwitchDropsTheFootersFigures`、`TestMemoryRecallOverlayAnswerFillsThePanel`、`TestMemoryRecallReadTimeoutAndFailureKeepTheFigures`、`TestMemoryRecallOverlayRefreshWhileOpen`、`TestMemoryRecallCloseAndStaleAnswersAreDropped`、`TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures`。
  - `^TestMemoryRecall` 全组（第 3 条）：`exit=0`、`--- PASS:` = `34`、`--- FAIL:` = `0`、`no tests to run` = `0`（基线同一 -run 是 24）。
  - 回归（第 4 条）：`exit=0`、`--- PASS:` = `89`、`--- FAIL:` = `0`、`no tests to run` = `0`（基线同一 -run 是 79，本计划 +10）。
  - 架构门禁（第 5 条，树里 `pkg/gateway/dist` 有产物）：`arch_exit=0`，包结果行计数 = `1`。
  - 全包 `./pkg/tui`（第 6 条）：`ok github.com/forebrain-harness/forebrain-harness/pkg/tui 235.549s`（无 FAIL）。
  - 竞态（第 7 条，`-race`，含既有 `TestMemoryRecallOverlayOpensFromFooterClick`）：`exit=0`、`--- PASS:` = `11`、`WARNING: DATA RACE` = `0`。
  - `gofmt -l` 无输出；`go vet` exit 0。
- **反证（mutation，8 组；都在 `/private/tmp/p629m` 的副本上改一处、跑 10 个新测试、然后还原）**：
  1. **m1 去掉代次守卫**（`handleMemoryRecallRead` 删 `if msg.seq != reads.seq { return true }`）→ `TestMemoryRecallCloseAndStaleAnswersAreDropped` 红：`recall_panel_test.go:1904: expected: {Cited:2, Recalled:4} actual: {Cited:3, Recalled:5}` + `an answer for a generation the loop moved past is dropped`（过期答复真的画上去了）。
  2. **m2 去掉关闭时的放弃**（`closeUIPanel` 删 `state.abandonMemoryRecallRead()` 那 4 行）→ `TestMemoryRecallOverlayCloseCancelsTheReadInFlight` 红：`recall_panel_test.go:1612: closing the recall overlay left its read running`；同时 `TestMemoryRecallCloseAndStaleAnswersAreDropped` 也红（`recall_panel_test.go:1891: expected: {Cited:0, Recalled:0}`，被放弃的答复画了页脚）。
  3. **m3 失败重新清零**（`refreshMemoryRecallFooter` 的失败分支加回 `renderer.SetMemoryRecallCounts(0, 0)`）→ `TestMemoryRecallFooterFailureKeepsTheEntry` 红：`recall_panel_test.go:1631: expected: {Cited:2, Recalled:4} actual: {Cited:0, Recalled:0}` + `a read that brought nothing back keeps the figures on screen`。
  4. **m4 刷新不复位 `sourceTop`**（`replace` 里去掉 `, st.sourceTop` 复位那一项）→ `TestMemoryRecallOverlayRefreshWhileOpen` 红：`recall_panel_test.go:1849: expected: -1 actual: 4` + `the Source block follows the new read's citations`。
  5. **m5 去掉 resize 的先夹后走**（`recallScrollSource` 改回 625 的 `top := st.sourceTop`）→ `TestMemoryRecallResizeClampsTheSourcePane` 红：`recall_panel_test.go:1669: expected: 0 actual: 1` + `↑ moves the pane one row from the row it is drawn at`（与红态同一条，证明它就是被修复的死键）。
  6. **m6 去掉单飞闸**（`requestMemoryRecallRead` 删 `if reads.inflight { reads.again = true; return }`）→ **连跑 3 次全红**（CR629-03 的确定性要求），每次都是同一条 `TestMemoryRecallOverlayRefreshWhileOpen`：`recall_panel_test.go:1842: expected: {Cited:3, Recalled:5} actual: {Cited:2, Recalled:4}`——多余的读在 `requestMemoryRecallRead` 里同步把 `seq` 推下一代，前一代的答复被丢弃、页脚停在 `{2,4}`。
  7. **m7 不画错误提示**（`buildMemoryRecallPanel` 删 `if state.notice != "" { b.text(...) }`）→ `TestMemoryRecallReadTimeoutAndFailureKeepTheFigures` 红：`recall_panel_test.go:1793`（面板正文里找不到 `Could not read memory recall.`，原文是只含 `2 cited / 4 recalled` 的列表）。
  8. **m8 去掉换会话的清零**（`switchStreamSession` 删 `if renderer != nil { renderer.SetMemoryRecallCounts(0, 0) }` 那 5 行，CR629-01 的守卫）→ 双红：`TestMemoryRecallSessionSwitchDropsTheFootersFigures`（`recall_panel_test.go:1705: expected: {Cited:0, Recalled:0}` + `the footer shows no figures until this conversation's own read answers`）与 `TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures`（`recall_panel_test.go:1941: expected: {Cited:0, Recalled:0}` + `a failed read leaves no figures, and none from the conversation that left`）。
- **测试片段三问自检结论**：
  - helper 签名实读：`recallTestFixture()`、`recallPanelFor(recall, detail)`、`recallPanelLayout(t, panel, width)`、`recallPlainLines(layout)`、`recallLongSourceFixture(lines, citedFrom, citedTo)`、`memoryRecallFooterScreen(t, w, h)`、`repaintPeerPanelScreen(r)`、`newPlanDrawerScreen(t, w, h)`、`setForcedTermSize(w, h)`、`stripANSI`、`switchStreamSession(ctx, state, renderer, tracker, sessionID)`、`NewTracker()`、`fakeSession{memoryRecall: …}` 全部在基线树实读；`r.memoryRecall`（`memoryRecallCounts`）、`r.overlayScrollOffset`、`r.vpMemoriesSpan`（`screenSpan`）、`r.liveScreenLocked().lineAt`、`r.vpBodyHeight` 都是 `pkg/tui` 包内字段/方法（测试同包可用），`recallOverlayOffset`/`recallPaintedOverlay` 自己加锁读取；新回归断言用的 `r.memoryRecall` 与 `r.vpMemoriesSpan` 都实读确认可断言（不是不可达字段）。
  - fake/触发前置：`recallReadSession` 包住 `*fakeSession` 只覆盖 `MemoryRecall` 并新增 `NotifyUIMessage`（`fakeSession` 自身不改，`run_test.go` 不动）；换会话用例走的是**生产** `switchStreamSession`；`openMemoryRecallPanel` 走生产同一函数；`handleMemoryRecallRead` / `requestMemoryRecallRead` 是事件循环上的那两个入口，测试直接调它们而不 stub 循环；`drawUIPanel` / `recallScrollSource` / `ViewportScrollOverlay` 都是既有生产函数。
  - 默认值不顶掉被测对象：`newPlanDrawerScreen` 设 `setForcedTermSize` + `EnableViewportMode`，`memoryRecallFooterScreen` 先 `SetMemoryRecallCounts(2, 4)`（换会话用例正需要它作「旧数字」，其余新用例先 `SetMemoryRecallCounts(0, 0)` 清基线）；`recallReadSession` 的 `gate` 默认 nil（读立刻返回），需要卡住的用例显式 `setGate`，`t.Cleanup` 放 gate 并等 goroutine 收尾；`memoryRecallReadTimeout` 的改动只在一个用例里做且 `t.Cleanup` 还原；换会话用例里新会话的 `MemoryRecall` **不**卡住（否则基线的同步读会挂住，见 CR629-01 的修订说明），它靠「异步答复还没被应用」来区分基线与修后。
- **未跑项及原因**：① `go test ./...` 全仓全量（单条 >3 分钟、数据卷余量紧张（测试期间 14–21Gi 可用、曾到 93–94%），按规则未跑；改动的 `./pkg/tui` 全包与 `./pkg/architecture` 已跑）；② Windows / Linux 真机（无平台分支、无路径 I/O）；③ 真机 TUI（真实 `~/.forebrain` + tmux）互动验证——本计划的视觉与进度反馈由真实绘制路径（`recallPanelLayout`/`drawUIPanel` + `liveScreenLocked().lineAt`）与真实键路径（`recallScrollSource`）覆盖，未起 tmux 会话；resize 面板结构即时重排按 Owner decision 14 未实现也未做真机对照（探针给出了基线行为对比）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审结论 **REVISE（2 MAJOR + 3 MINOR）**，逐条修法与实跑（均在 `/tmp` 新树跑；块数仍 **18**、K_red 仍 **2**、K_total 仍 **18**；块序不变，块 2 / 块 14 / 块 18 的内容与块 13 之后的累计数字按新用例更新）：

1. **CR629-01（MAJOR，失败保留跨会话张冠李戴）**：评审证实 `switchStreamSession` 只放弃在飞读 + 关 recall overlay，**不**清 `renderer.memoryRecall`，于是换会话后新会话的读一旦失败（3 秒超时 / `ErrSessionNotOwned` / 采集器报错），页脚仍然显示上一个会话的 `memories M/N`（评审原文 `PROBE after failed read for s-B: counts={Cited:2 Recalled:4} footer="… memories 2/4 ⇄ 1 … 75%/1M"`）。作者在该树上复现：页脚带 s-main 的 `{2,4}`，`switchStreamSession(..., "s-2")` 后 `r.memoryRecall` 仍是 `{Cited:2, Recalled:4}`。修法：
   - **生产（块 14 内）**：`switchStreamSession` 的 `abandonMemoryRecallRead()` + 关 recall overlay 之后、`state.sessionID = next` 之前加 `if renderer != nil { renderer.SetMemoryRecallCounts(0, 0) }`（4 行注释 + 3 行代码，一处）。
   - **测试（块 2 内 + 块 18 内）**：`TestMemoryRecallSessionSwitchDropsTheFootersFigures`（Step 1，只用基线已有符号，所以能先红）：夹具页脚 `{2,4}` → 换到 s-2（其会话读返回 `recallGrownFixture()` = 3/5，`NotifyUIMessage` 异步投递未应用）→ 断言 `r.memoryRecall == {}` 且 `repaintPeerPanelScreen` 后 `r.vpMemoriesSpan.row < 0`（两个字段都是 `pkg/tui` 包内可断言的：`Renderer.memoryRecall memoryRecallCounts` 与 `Renderer.vpMemoriesSpan screenSpan`，作者实读确认）。红态原文：`recall_panel_test.go:1705: expected: tui.memoryRecallCounts{Cited:0, Recalled:0} actual: tui.memoryRecallCounts{Cited:3, Recalled:5}` + `the footer shows no figures until this conversation's own read answers`（基线在 `switchStreamSession` 里同步读、把新会话的数字直接写上）。另有 `TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures`（Step 4，命名了新符号）：换会话 + 应用那条失败答复后仍 `{}` 且 `vpMemoriesSpan.row < 0`。
   - 契约同步：Owner decision 6 补「换会话时页脚计数清零」（含 CR629-01 的理由与探针原文），decision 8 把「失败保留上一份」限定为**同一会话内**，`Why this matters` / Scope / Maintenance notes / reviewer 必查点 ⑪ / STOP 3 同步；新增 Done grep `grep -c 'renderer.SetMemoryRecallCounts(0, 0)' pkg/tui/run.go` = `1`。
   - 实测：新测试在基线红（上面原文）、在全量树绿；mutation **m8**（删掉那 3 行清零）→ `TestMemoryRecallSessionSwitchDropsTheFootersFigures` 与 `TestMemoryRecallSessionSwitchThenFailedReadKeepsNoFigures` 双红（`recall_panel_test.go:1705` 与 `:1941`，两条 `expected: {Cited:0, Recalled:0}`）。
2. **CR629-02（MAJOR，F30 口径一致）**：接受评审结论——不把 `pkg/tui/render.go` 拉进 scope（分栏/堆叠是安装面板时的构建期决定，peers/anchors/btw/status 全同此，是 renderer 级属性）。改口径：
   - `Why this matters` 末句改为「**纯 resize 的即时重排不在本计划（Owner decision 14）**……所以本计划不是『F30 resize 全闭』的证据」；
   - Owner decision 14 加一条**口径**：本计划对 F30 只固定**状态层与按键层**（打开中刷新、resize 后第一下键从屏上那一行走、滚动/光标/详情夹取）与「分栏↔堆叠切换发生在下一次重建面板时」；
   - Done criteria 新增一条「**F30 口径（评审 CR629-02）**：不得把本计划当作 F30 resize 全闭的证据」，并保留 Maintenance ①（最小后续改法）；
   - 评审记录的本轮探针原文（`narrow-after-resize[6]="> 20:21  main  lines 8-9 …8      indented body of l" width=58`）保留在 `Root cause and evidence` 因果链 3 第 4 点。
3. **CR629-03（MINOR，m6 单飞 mutation 非确定假绿）**：`recallReadSession.MemoryRecall` 里用已有的 `mu` 记并发度（进入即 `reads++`、`active++`、`maxActive = max(maxActive, active)`，`defer` 里 `active--`），新增 `maxConcurrentReads()`；`TestMemoryRecallOverlayRefreshWhileOpen` 去掉依赖调度的中途 `require.Equal(t, reads+1, session.readCount())`，改为在两次答复都落地之后断言 `require.Equal(t, 1, session.maxConcurrentReads(), "one bounded read runs at a time")`（`readCount == reads+2` 保留）。实测：mutation **m6**（删 `if reads.inflight { reads.again = true; return }`）连跑 **3 次全红**，每次都是同一条 `TestMemoryRecallOverlayRefreshWhileOpen`（`recall_panel_test.go:1842: expected: tui.memoryRecallCounts{Cited:3, Recalled:5}`——多余的那次读在 `requestMemoryRecallRead` 里同步把 `seq` 推到下一代，前一代的答复被丢弃、页脚停在 `{2,4}`），不再有「首跑绿、重跑才红」。Done criteria 增 `grep -c 'maxConcurrentReads' pkg/tui/recall_panel_test.go` = `3`。
4. **CR629-04（MINOR，超时取舍显式化）**：Owner decision 3 补一段「**这个上限是硬的，取舍交 owner 知情**」：3 秒是硬上限，合法超过就按失败上报（页脚无 `memories` 条目、开着的面板 `Could not read memory recall.`，依赖计划 627 收窄查询），启动读最坏让首帧推迟 3 秒且无进度反馈；换口径只需改 `memoryRecallReadTimeout` 一个数，启动读不去异步化是因为此刻还没有回主循环的投递口（`PrependUINotify` 在 `run()` 后段接线），前移它会改启动阶段丢弃语义——超出本计划。实现不变；Maintenance notes 也加了同一条取舍。未为此扩 scope / 加文件。
5. **CR629-05（MINOR，Scope 措辞）**：`pkg/tui/reducer.go` 那条改为「**零改动（守护项，见 STOP 3）**」，其余 Scope 条目按 CR629-01/03 更新（测试数 8→10、helper 15→16、run.go 的 switch 段补「清零页脚计数」）。
6. **数字同步（全文一致）**：K_red = **2**、K_total = **18**（块数不变）；红态 `--- FAIL:` 4 → **5**、`--- PASS:` 0、`no tests to run` 0、`build failed` 0；中间态 `--upto-block 11` 26 PASS / 2 FAIL → **26 PASS / 3 FAIL**（新增 `TestMemoryRecallSessionSwitchDropsTheFootersFigures`）、`--upto-block 17` 28 PASS → **29 PASS**（该步回归 83 → **84**）；绿态焦点 8 → **10 PASS**、`^TestMemoryRecall` 32 → **34 PASS**、回归 87 → **89 PASS**、`-race` 9 → **11 PASS** / 0 DATA RACE、全包 `ok … 235.549s`（上轮 235.741s）、`./pkg/architecture` `arch_exit=0`（1 条 ok 行）、`gofmt -l` 空、`go vet` exit 0；`^func TestMemoryRecall`（本文件）31 → **33**、全包 32 → **34**、`recallReadSession` 组 8 → **9**。
7. **复验（修订后全跑，`/tmp` 新树）**：`--list-blocks` = 18 块、目标 ⊆ 3 个被改文件；干净树 `--upto-block 2` 红态 **5 FAIL / 0 PASS / 0 no-tests / 0 build-failed**（无挂起）；`--upto-block 11` **26 PASS / 3 FAIL**；`--upto-block 17` **29 PASS / 0 FAIL**（回归 84 PASS）；全量 18 块回放与作者目标树逐字节相同；焦点 10 PASS、`^TestMemoryRecall` 34 PASS、回归 89 PASS、`./pkg/tui` 全包 `ok … 235.549s`、`./pkg/architecture` `arch_exit=0`、`-race` 11 PASS / 0 race；mutation **8 组**（m1–m7 复验 + 新 m8）各自只让预期的那条（m2 两条、m8 两条）红，m6 连跑 3 次全红。
8. **头部**：`Review rounds: 1`、`Last review conclusion: REVISE (revised, awaiting reviewer closure)`。

### 第 1 轮修订 focused 闭环（同一评审员，qkey/deepseek-flash@max）

评审结论：**APPROVE**，CR629-01..05 全部 CLOSED（评审独立在 `/tmp/p629r2` 建树复跑，跑完已删）：

- **CR629-01 CLOSED**：块 14 的 `switchStreamSession` 现按序 `abandonMemoryRecallRead()` → 关 recall overlay → `if renderer != nil { renderer.SetMemoryRecallCounts(0, 0) }` → `state.sessionID = next` → 请求新读；`grep -c 'renderer.SetMemoryRecallCounts(0, 0)' pkg/tui/run.go` = 1。新测试走真实 `switchStreamSession` 路径断言 `r.memoryRecall` 与 `repaintPeerPanelScreen` 后 `r.vpMemoriesSpan.row < 0`；红态亲跑复现 `recall_panel_test.go:1705 expected {Cited:0, Recalled:0} actual {Cited:3, Recalled:5}`；评审亲跑 m8（删清零块）→ `:1705` 与 `:1941` 双红，actual 恰是上一个会话的 `{2,4}`。
- **CR629-02 CLOSED**：`Why this matters` 末句、Owner decision 14「口径（评审 CR629-02 定死）」四条、Done criteria「F30 口径」均已写入「纯 resize 的即时重排不在本计划……不是『F30 resize 全闭』的证据」；未把 `render.go` 拉进 scope。
- **CR629-03 CLOSED**：块 2 的 `recallReadSession` 记 `active/maxActive` + `maxConcurrentReads()`，块 18 末尾断言 `require.Equal(t, 1, session.maxConcurrentReads(), "one bounded read runs at a time")`；评审亲跑 m6 **10/10 全红**（`:1842 expected {Cited:3, Recalled:5} actual {Cited:2, Recalled:4}`），上轮首跑绿不再复现。评审附注（非阻塞）：m6 下该并发度断言恒为真（第二 goroutine 进入 `MemoryRecall` 时第一个已退出），m6 的捕获实际由 seq/页脚断言承担——主控已按此把 Test plan 表的措辞改为「并发度是补充不变量，m6 的捕获由 seq/页脚断言承担」。
- **CR629-04 CLOSED**：decision 3 已写明「3 秒是硬上限：超时按失败上报（依赖 627 收窄查询）；启动读保持同步，最坏首帧延迟 3 秒且无进度反馈；换口径只改一个数」；实现未变、无 scope 扩张。
- **CR629-05 CLOSED**：Scope 中 `pkg/tui/reducer.go` 已改为「零改动（守护项，见 STOP 3）」，全量回放后 `diff -q` 与基线逐字节相同。

评审复跑：18 块、K_red=2、目标 ⊆ In scope 4 文件（`reducer.go` 零 diff）；红态 `--upto-block 2` 5 FAIL / 0 PASS / 0 no-tests（行号 1564/1612/1631/1669/1705）；中间态 `--upto-block 11` 26 PASS / 3 FAIL、`--upto-block 17` 29 PASS / 0 FAIL；绿态焦点 10 PASS / 0 FAIL、`^TestMemoryRecall` 34 PASS / 0 FAIL、`gofmt -l` 3 文件空、`go vet -tags fts5 ./pkg/tui` exit 0；Done criteria 新增计数实跑全对（`renderer.SetMemoryRecallCounts(0, 0)`(run.go)=1、新测试 10、`maxConcurrentReads`=3、`^func TestMemoryRecall` 33/34 等）；STOP 1–9 编号闭合。未跑（本轮）：整包 `./pkg/tui`（作者报 235.549s 全绿；评审跑了 34 条 `^TestMemoryRecall` + 10 焦点子集 + 静态回归面）、`./pkg/architecture`、`-race`、89 条回归与 `Resume|Switch`（上轮已跑过 87/`Resume|Switch` 全绿，本轮只加一处清零调用且已静态核）、Windows/Linux 与真机 tmux 交互。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 10 条 10 PASS（逐名核过）、`^TestMemoryRecall` 35 PASS、回归前缀 106 PASS、整包 `./pkg/tui` `ok 236.232s`、`pkg/architecture` 1 条 ok、**`-race` 11 PASS 且 `WARNING: DATA RACE` = 0**；符号/grep 门全中（8 个新函数/类型各 1、`memoryRecallReadingLine` / `memoryRecallErrorNotice` 3、`memoryRecallReadTimeout` 4、`context.Background()` 2 且无裸调 `source.MemoryRecall(context.Background()`、`SetMemoryRecallCounts(0, 0)` 2、`·` 0、两文件 `TODO:` 0；`run.go` 字段/调用/换会话清零各按期望；测试侧 10 新测试 + 9 + 7 helpers、`maxConcurrentReads` 3、`^func TestMemoryRecall` 34 / 包内 35）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-629-recall-async-state`，提交 `25955e89`（`fix(tui): read the memory recall view off the loop and keep its figures`）。
- **收口**：ff-only 落 dev `25955e89`（未 push）；worktree/分支已删。
- **计数对账**：`^TestMemoryRecall` 34→35 是已合入的 `0918662c`（footer hover 用例）、回归 89→106 的 +17 同属 605–628，零失败。
- **环境事故（如实记录）**：执行器运行中数据卷满（可用 312 MiB）导致编译失败，它只执行了 `go clean -cache`（清 25G 可再生构建缓存），未删仓库/用户数据；后续磁盘约 18–22 GiB 可用。
