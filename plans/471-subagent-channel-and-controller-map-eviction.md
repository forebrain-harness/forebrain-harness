# Plan 471: 子代理 channel 表与 Controller 映射的回收——内存泄漏修复

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/subagent.go
> pkg/run/subagent_progress.go pkg/run/controller.go pkg/process/peers.go`
> 成功后，跑 `git diff --stat 065c27fb -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> 相对基线的差异必须**恰是 plan 468 已落入的那几处**（`controller.go` 的
> `RunKind`/`TrackChild`/`LiveRun`/`LiveRuns`/确定性 `Current`；`subagent.go:2029` 改 `TrackChild`）。
> 此外 `grep -c 'func SweepIdleSubagentChannels' pkg/run/subagent.go` 必须是 0、
> `grep -c 'delete(subagentChannels' pkg/run/subagent.go` 必须是 0。任一不符即 STOP
> （行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P1（独立于 469/470 的正确性修复；不影响功能，只影响内存与一次 O(n) 扫描的成本）
- **Effort**: M
- **Risk**: MED（驱逐错时机静默破坏「一次只跑一个执行」「暂停可唤醒」「未取消息还给用户」三条不变量）
- **Depends on**: **plan 468**（`controller.go` 会被本计划改动；`LiveRuns()` 也让回收的判定更准）。
  与 469/470 无先后要求，但**必须在 469/470 之后或同时**——那两者要求后台会话保持可见可停，
  而本计划的驱逐条件**明确排除**任何有活执行的 channel。
- **Category**: bugfix（run / process）
- **Planned at**: commit `065c27fb`（dev），2026-12-09，工作树干净。下文行号均指该提交。

## Why this matters

`pkg/run/subagent.go:825-833` 有两张**包级**（进程全局）映射：

```go
var (
	subagentChannelsMu sync.Mutex
	subagentChannels   = map[string]*subagentChannel{}
	// subagentChannelsByTask indexes the same channels by what a surface names
	// a subagent with — the conversation and the task id — ...
	subagentChannelsByTask = map[subagentTaskKey]*subagentChannel{}
)
```

**全仓库没有任何 `delete(subagentChannels…)` / `delete(subagentChannelsByTask…)`（grep 命中 0）。**
唯一写入点是 `subagentChannelFor`（`:846-882`），五个生产调用点都可能创建
（`:1292` `runSubagentExecution`、`:1473` first-token stream sink、`:2768` `subagentChannelForConversation`、
`:4051` `subagent_wait` 的 `addWaiter`、`pkg/run/subagent_progress.go:355` `subagentRunning`）。

于是每个派发过的子代理都在进程存活期内永久占一条 channel。后果有两层：

1. **内存单调增长**（真正的泄漏）。
2. **`LiveSubagents` 每次调用扫全表**（`:3015-3048`），而 `pkg/process/peers.go:1228` 每次刷新记录都调它
   —— 成本是 O(本进程历史上派发过的全部子代理数)，不是 O(当前会话的)。plan 470 让记录每多列后台会话，
   这个成本会再乘一遍。

`pkg/run/controller.go` 有同类问题：`c.inputs`（`:137-144` `sessionQueueLocked`）**只增不删**——
`controller.go` 里只有两处 `delete(`（`:237` `Untrack`、`:473` `Finish`），都只删 `c.runs`。
每个子代理的 `workerSessionID` 都会在 `c.inputs` 留一个 `*InputQueue`。
（`c.sessions`（`:249-258`）看似同类，实则**恒空**：`sessionLock` 只被 `Begin` 调，而 `Begin` 零生产调用方。）

## Current state

**`subagentChannel` 的字段**（`pkg/run/subagent.go:748-802`）

`workerSessionID` / `agentKey` / `runID` / `sessionID` / `store` / `queue *InputQueue` /
`exec chan struct{}`（cap 1，一次一个执行的信号量）/ `wake chan struct{}`（cap 1）/
`mu` / `running *subagentExecution` / `surface SubagentSurface` / `waiters int` / `title` / `worktree` /
`firstTokenExecID` / `firstTokenStarted` / `firstTokenWait` / `queueHookMu` / `onQueueChanged`。

**写入**（`:846-882`）：`subagentChannels[workerSessionID]` 是真身表；
`subagentChannelsByTask[{conv, taskID}]` 在 `conv != "" && task != ""` 时才写（`:872`）。
`title`/`worktree` 有 `!= ""` 守卫（`:875-880`）。`queue` 来自 `control.SessionQueue(workerSessionID)`（`:864`）
——**队列对象归 Controller 所有，不归 channel**，所以驱逐 channel 不丢队列内容；
但 `ch.queue.SetChangeHook(ch.queueChanged)`（`:865`）会随驱逐丢失。

**两张表的全部读者与 nil 语义**

| 读者 | 行 | 缺席 / nil 时 |
|---|---|---|
| `subagentFirstTokenWaitMs` | `:2519-2531` | 直接读 `subagentChannels`，返回 0 → ended 事件 `FirstTokenMs` 变 0 |
| `liveSubagentChannel` | `:2784-2798` | 读 `subagentChannelsByTask`；nil 表示「本进程没有它的 channel」 |
| `SubagentInputPreview` | `:2914-2920` | `QueuePreview{}` |
| `RecallSubagentInput` | `:2924-2930` | `(Input{}, false)` |
| `InterruptSubagentToSend` | `:2936-2942` | `false` |
| `PauseSubagent` | `:2950-2959` | `false` |
| `SubagentPaused` | `:2963-2969` | `false` |
| `DiscardSubagentInput` | `:2973-2979` | `0` |
| `SubagentRunning` | `:2984-2992` | `false` |
| `LiveSubagents` | `:3015-3048` | 遍历 byTask，`ex == nil` 则 skip |

**执行结束时的收尾**（`runSubagentExecution` `:1289-1377`）

- `:1366-1370` `ch.running = nil`；
- `:1371-1373` `ch.queue.Next(BoundaryInterrupted)` → `surface.OnReturned`（把子代理没取走的消息还给用户）；
- `:1374` `reportSubagentExecutionEnded(fac, record, err, awaited, ch.hasLiveWait(), out)`；
- 之后 `return out, err`（`:1375`），`defer func() { <-ch.exec }()`（`:1295`）在返回时释放信号量。

**暂停**：`awaitUserMessage`（`:1128-1144`）阻塞在 `ch.wake`；`signalWake`（`:1115`）打到同一个 channel。
**暂停期间 `ch.running` 仍非 nil**（`setRunning` 在 `:1319`，`running = nil` 只在 `:1366`）。

**`hasLiveWait`**（`:944`）读 `ch.waiters`；`reportSubagentExecutionEnded`（`:1374`/`:1402`）用它决定
是否发自动 peer 报告（plan 338：dispatcher 自己已经在等时不再重复发）。

**Controller**（`pkg/run/controller.go`）：`c.inputs map[string]*InputQueue`（`:137-144` `sessionQueueLocked`）、
`c.sessions map[string]chan struct{}`（`:249-258` `sessionLock`），均无 delete。

## Approach

**驱逐的安全条件（全部满足才驱逐）。** 全部判定在 `subagentChannelsMu` + `ch.mu` 下完成：

1. `ch.running == nil` —— 没有执行在飞、没有暂停执行阻塞在 `ch.wake`。
2. **`exec` 槽空闲** —— `len(ch.exec) == 0`。**这一条不可省，也不能由条件 1 推出。**
   `runSubagentExecution`（`subagent.go:1289-1319`）的顺序是：
   `subagentChannelFor`（`:1292`）→ **`ch.exec <- struct{}{}`（`:1294`，拿到槽）** →
   `openFirstTokenWindow`（`:1309`）→ `beginAttempt`（`:1314`）→ **才 `ch.setRunning(ex)`（`:1318`）**。
   **`:1294` 到 `:1318` 之间槽已被持有而 `running` 仍是 nil。** 若 sweep 落在这个窗口，
   会删掉 `subagentChannels[workerSessionID]`，下一次 `subagentChannelFor`（`:846-882`）
   为同一个 worker session 建**第二个** channel（自己的 `exec`/`wake`），
   破坏「一次只跑一个执行」，并让 `LiveSubagents`（`:3015-3048`）列出两行。
   用 `len(ch.exec) == 0` 判空（cap 1 的 chan，非阻塞读会消耗槽，**不能用 select 试读**）。
3. `ch.waiters == 0` —— 没有 `subagent_wait` 阻塞（否则 `hasLiveWait()` 读 0 会让 ended 报告重复发）。
4. `ch.queue.Preview()` 的 steers/rejected/followUp 全空，且 `ch.queue.Runtime() == nil` —— 队列已结算。
5. **plan 469/470 的后台会话不变量**：有活执行的 channel 由条件 1+2 覆盖；
   会话已无活 run 时，该子代理不可能再被 `steerRunningSubagent`（要求 `running != nil`）触达。

> **原稿的「条件 4：没有待发的 ended 事件」已删除**——它**不是可判定的谓词**：
> channel 字段（`subagent.go:748-802`）里没有任何「ended 事件待发」的标记，`waiters`（`:779`）是唯一计数器。
> 在执行结束驱逐点它天然成立（驱逐排在 `reportSubagentExecutionEnded`（`:1374`）**之后**）；
> 对 sweep 兜底路径，条件 1+2 已经保证没有执行在飞，因此也没有待发的 ended 事件。
> **不要为它新增字段**——那是为不可能状态写防御代码。

**两个驱逐点，都不做轮询：**

- **执行结束时**（主路径）：`runSubagentExecution` 在 `reportSubagentExecutionEnded` 之后、
  `return` 之前判定并驱逐。这一步覆盖「跑过一次执行的子代理」——增长的主要来源。
- **导出 `SweepIdleSubagentChannels()`**（兜底路径）：覆盖那些**只被创建、从未跑过执行**的 channel
  （`subagent_wait` 的 `addWaiter`、`subagent_progress.go:355`、`subagentChannelForConversation` 都可能创建）。
  由 `pkg/process/peers.go` 的 tick 在既有的 `peerCleanTicks` 节拍上调用——**不新增定时器**，
  复用已有的死记录清扫节拍。

**两张表同时清，且以 `subagentChannels` 为准。** 驱逐时：
`delete(subagentChannels, ch.workerSessionID)`；
再**反向扫 `subagentChannelsByTask`**，删掉所有 `value == ch` 的键（不能只按
`{record.SessionID, record.TaskID}` 精确删——同一 `{conv, taskID}` 可能被后来的
`subagentChannelFor` 覆盖（`:873`），旧 channel 仍在真身表里但从 byTask 不可达，
精确删会漏掉这种）。反向扫是 O(byTask 规模)，只在驱逐时发生，**全程持 `subagentChannelsMu`**
（两张表共用这一把锁，所以反向扫无竞态）。

**必须先摘掉队列的 change hook。** `ch.queue.SetChangeHook(ch.queueChanged)`（`:865`）装的闭包
（`:901-909`，内部调 `ch.queue.TakeDelivered()` 与 `notify(ch.agentKey, …)`）**捕获了 ch**。
队列对象归 Controller 所有（`:864`）、比 channel 活得久，所以只删 map 条目会让**已驱逐的 channel
仍被队列的 hook 引用而不可回收**——泄漏没修掉。驱逐前必须 `ch.queue.SetChangeHook(nil)`
（nil 安全，`pkg/run/turn_input.go:829-836`）。

**Controller `c.inputs` 的回收（`c.sessions` 不动）。** 驱逐 channel 时，若该 `workerSessionID`
在 `c.inputs` 里的队列满足同样的「空且无 runtime」条件，一并 `delete(c.inputs, workerSessionID)`。
新增包内方法（例如 `Controller.forgetSession(sessionID)`）。

> **`c.sessions` 不在本计划范围**：`sessionLock`（`controller.go:249-258`）只被 `Begin`（`:165`）调用，
> 而 `Begin` **零生产调用方**，所以 `c.sessions` **恒空**——原稿说它「只增不删」是错的，回收它是死代码。
>
> **`c.inputs` 的已知读者（Step 4 必须逐个复核）**：
> `pkg/process/run_executor.go:209-210`（`SessionQueue(sid).Close()`）、
> `pkg/run/peer_tools.go:362`（`fac.ownerControl().SessionQueue(...)`），
> 以及 `SessionQueue` 自身（`controller.go:287-299`）**不存在则创建**——
> 删掉条目后，后来的调用者会拿到一个**与任何仍持旧指针者不同的**队列对象。
> 因此只在「该 worker session 已无活 run 且队列已结算」时才删，且 Step 4 要证明没有活指针持有者。

**可续性不受影响。** `continuable`/`oneShot` 与续跑能力存在 `agent.HistoryEntry`（ledger）与
`state.SessionStore` 里，不在 channel 里；`continueSubagentRecord`（`:3414`）经
`runSubagentExecution` → `subagentChannelFor` 按需重建。**驱逐不破坏 `subagent_continue`。**

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/run/subagent.go` | 新增驱逐判定与执行；新增导出 `SweepIdleSubagentChannels()` |
| `pkg/run/controller.go` | 新增 `forgetSession(sessionID)`；**只** `delete(c.inputs, …)`（`c.sessions` 恒空，不动） |
| `pkg/process/peers.go` | tick 的 `peerCleanTicks` 节拍上调用 `SweepIdleSubagentChannels()` |
| `pkg/run/subagent_test.go` | 驱逐的正/负用例（见 Test plan） |
| `pkg/run/controller_test.go` | `forgetSession` 用例 |

**不改**：`pkg/tui/*`、`pkg/turn/*`、`pkg/peer/*`、`pkg/agent/*`（ledger 不动）、
`LiveSubagents` / `liveSubagentChannel` / `subagentChannelFor` 的**签名与语义**。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -race -count=1
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/run/... 2>&1 | head
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/run/... 2>&1 | head
```

> 三平台（owner 2026-12-08 常设规则）：本计划不新增平台分支。`-race` 本机只跑宿主平台，
> Windows/Linux 运行期由既有 CI 覆盖；本机只交叉编译。

## Steps

**Step 0 — 基线与负证。** 跑上面五条（`-race` 可能较慢）。再确认：

```bash
grep -c 'delete(subagentChannels' pkg/run/subagent.go    # 期望 0
grep -c 'func SweepIdleSubagentChannels' pkg/run/subagent.go   # 期望 0
grep -c 'delete(c.inputs\|delete(c.sessions' pkg/run/controller.go   # 期望 0
```

**Step 1 — 驱逐判定函数（先不接调用点）。** 新增包内 `func (ch *subagentChannel) evictable() bool`，
按 Approach 的五条判定（**含 `len(ch.exec) == 0`**）；**此时不调用它**。
验证：`go build -tags fts5 ./pkg/run` 通过；`gofmt` 空。

**Step 2 — 执行结束时驱逐。** 在 `reportSubagentExecutionEnded`（`:1374`）之后、`return`（`:1375`）之前：
先 `ch.queue.SetChangeHook(nil)`，再驱逐。
验证：单测——跑完一次执行的子代理，其 channel 从两张表消失，且队列的 change hook 已摘。

**Step 3 — `SweepIdleSubagentChannels()`。** 扫真身表，逐个 `evictable()` 则驱逐（同样先摘 hook）。
验证：单测——只创建未执行的 channel 被清掉；有活执行的**必须保留**；
**`exec` 槽已持有但 `running` 仍 nil 的窗口**（模拟 `:1294`–`:1318` 之间）**必须保留**。

**Step 4 — Controller `c.inputs` 回收。** 新增 `forgetSession`；逐个复核 Current state 列出的三个读者。
验证：`go test -tags fts5 ./pkg/run ./pkg/process -count=1` ok。

**Step 5 — 接到 peer tick。** `pkg/process/peers.go` 的 `tick()` 在既有
`sweep := svc.ticks%peerCleanTicks == 0` 分支里调 `run.SweepIdleSubagentChannels()`
（在锁外，与 `sweepDeadRecords` 同侧）。
验证：`go test -tags fts5 ./pkg/process -count=1` ok。

**Step 6 — 负证与不变量回归。** 逐条确认：
（a）暂停中的子代理**不**被驱逐（`running != nil`）；
（b）**`exec` 槽已持有、`running` 仍 nil** 的窗口**不**被驱逐；
（c）有 `subagent_wait` 阻塞时**不**被驱逐；
（d）队列里有未取消息时**不**被驱逐；
（e）驱逐后 `subagent_continue` 仍能复活该子代理；
（f）驱逐后队列的 change hook 已摘（不再引用死 channel）；
（g）`-race` 通过。
把七条的结果贴进报告。

**Step 7 — 全量门禁。** 重跑 Verification 五条。

## Test plan

1. 跑完一次执行的子代理：channel 从 `subagentChannels` 与 `subagentChannelsByTask` 同时消失。
2. **有活执行**的 channel：`SweepIdleSubagentChannels()` 后仍在；`SubagentRunning` 仍为 true。
3. **暂停中**（`ch.running != nil` 且 `paused`）的 channel：不被驱逐；`signalWake` 仍能唤醒它。
4. **`exec` 槽已持有但 `running == nil`**（`:1294`–`:1318` 窗口）：**不被驱逐**（回归：原稿会误删）。
5. **有 waiter**（`addWaiter` 未 `removeWaiter`）的 channel：不被驱逐。
6. **队列有未取消息**的 channel：不被驱逐。
7. 驱逐后 `subagent_continue`：能按 ledger 重建 channel 并成功续跑（钉住「可续性不在 channel 里」）。
8. 被覆盖的 byTask 键：反向扫能清掉旧 channel 的索引指针。
9. `TaskID` 为空的 record：只进真身表，驱逐按 `workerSessionID` 清得掉。
10. **驱逐后队列 change hook 为 nil**（否则死 channel 仍被引用，泄漏没修掉）。
11. `Controller.forgetSession`：`c.inputs` 条目消失；仍有活 run 的会话**不**被清；
    `c.sessions` **零改动**。
12. `-race`：并发执行 + sweep 不 panic、不误删。

## Done criteria

- `gofmt`/`vet` 空；`pkg/run`、`pkg/process` 全绿；`pkg/run -race` 全绿。
- `grep -c 'delete(subagentChannels' pkg/run/subagent.go` ≥ 1。
- `grep -c 'delete(c.sessions' pkg/run/controller.go` 输出 `0`（恒空表，刻意不动）。
- Step 6 的七条结果全部贴进报告，且（a）（b）（c）（d）都是「**不**被驱逐」。
- Test plan 第 4、7、10 条通过（exec 槽窗口、驱逐后可续、hook 已摘）。
- 只改「Files to change」列出的文件。

## STOP conditions

- Drift check 不通过。
- Step 4 发现 `c.inputs` 有本计划未见到的读者，或那三个已知读者中任何一个仍持旧队列指针
  ——停下报告读者位置，不要强行删。
- Step 6 的（a）（b）（c）（d）任一为「被驱逐」——停下报告，说明 `evictable()` 判定有漏。
- Step 6 的（e）失败（驱逐后 `subagent_continue` 报找不到）——停下报告，这说明可续性**确实**依赖 channel，
  与源码阅读结论矛盾，需要重新分析。
- 需要改 `LiveSubagents` / `liveSubagentChannel` / `subagentChannelFor` 的签名或 nil 语义——停下报告。

## Maintenance

- 驱逐是**进程全局**的（两张表是包级 `var`），被该进程内所有 Runner / Controller / surface 共享，
  包括其它会话的 surface 正在读的那些。因此 `evictable()` 必须严格——宁可漏删，不可错删。
- **`evictable()` 的五条是安全边界**，其中 **`len(ch.exec) == 0` 不可由 `running == nil` 推出**
  （`:1294` 拿槽 → `:1318` 才 setRunning，中间有窗口）。任何新增的 channel 状态都必须在这里加保留条件。
- 与 plan 469/470 的关系：后台会话要可见可停，所以**有活执行的 channel 永远不驱逐**。
  若将来后台会话需要「空闲但仍要能被 surface 发消息」，`evictable()` 必须加条件。
- **驱逐必须先 `SetChangeHook(nil)`**：队列归 Controller、比 channel 活得久，
  hook 闭包捕获 ch，不摘就等于没回收。
- 回收后 `subagentFirstTokenWaitMs` 对已驱逐 channel 返回 0 → ended 事件 `FirstTokenMs` 变 0。
  执行结束驱逐点排在 `reportSubagentExecutionEnded` **之后**，正常路径不受影响；
  sweep 兜底路径由「无执行在飞」（条件 1+2）保证没有待发 ended 事件。
- `c.sessions` 恒空（`Begin` 零生产调用方），本计划刻意不动；`c.inputs` 的 `SessionQueue` 是
  **按需创建**的，删条目后新调用者会拿到不同队列对象——这是 `forgetSession` 必须严格判定的原因。
- 三平台：不新增平台分支；`-race` 门禁本机只跑宿主平台，Windows/Linux 由既有 CI 覆盖。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成；全部 done criteria 由我本人在 worktree 内独立复跑通过）

- **Worktree**：`.worktrees/471-channel-eviction`，分支同名，基线 `b89e6c6c` → HEAD `fbe84721`
  （单提交 `fix(run): a subagent's channel and queue go when nothing reaches them`）。
  **未合并、未 push**；dev 仍 `b89e6c6c`（我复核）。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（`llm-fdf39314-…`），reasoning_effort `max`。
- **改动范围**：5 文件 +697/−9，**全部在计划「Files to change」清单内，零越界**。
  三个受保护的签名我逐个 grep 确认未变：`subagentChannelFor(fac, record)`、`liveSubagentChannel(r, conv, agentKey)`、
  `LiveSubagents(r, conv)`——计划的「不改签名与语义」约束成立。

### 我本人复跑的验证（不采信执行器报告）

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| `CGO_ENABLED=1 go vet -tags fts5 ./...` | **exit 0，无输出** |
| `go test -tags fts5 ./pkg/run ./pkg/process -count=1` | **exit 0**：`ok pkg/run 51.079s`、`ok pkg/process 238.622s` |
| **`go test -tags fts5 ./pkg/run -race -count=1`** | **exit 0**：`ok 95.458s`，无 race 报告 |
| `grep -c 'delete(subagentChannels'` | **2**（≥1；真身表＋按值清 byTask 索引） |
| `grep -c 'delete(c.sessions'` | **0**（恒空表，刻意不动） |
| 工作树 / dev | `git status --porcelain` **空**；dev 仍 `b89e6c6c` |

### 测试审计（读断言）

18 个新用例覆盖计划 12 条 test plan。关键一条
`TestSweepKeepsAChannelHoldingTheExecutionSlot` 我逐字读了：**先断言 `ch.running == nil`
（确认窗口前提成立）→ 持槽 → sweep → 断言 channel 仍在**。非空洞。
执行器另外对 (a)(b)(c)(d) 四条做了**负证**（临时去掉对应条件使该用例转红），这是计划 Step 6 要求的证据。

### 计划的一处真实漏洞被执行器发现并补上（判定接受，且优于计划）

计划的条件 2（`len(ch.exec) == 0`）只覆盖 `:1294`–`:1318`（槽已持、`running` 仍 nil）。
**我核实了基线代码**（`git show b89e6c6c:pkg/run/subagent.go`）：
`ch := subagentChannelFor(fac, record)` 先解析 channel（**释放 `subagentChannelsMu`**），
**之后**才 `select { case ch.exec <- struct{}{}: }` 在锁外拿槽。
所以 `:1292`–`:1294` 之间存在一个更窄的窗口：channel 在表里、`running == nil`、**且 `len(ch.exec)==0`**
——sweep 落在那里会驱逐它，而执行随后在**孤儿 channel** 上拿槽并运行，
正是计划要避免的「一次只跑一个执行」被破坏。

执行器的修法：新增 `subagentChannelForExecution`，在 `subagentChannelsMu` 下**原子地**做
「解析 channel ＋ try-send 拿槽」（忙时仍在锁外等待，`len(ch.exec)==1` 保住 channel）。
`subagentChannelFor` 的签名与 nil 语义未变。**这是我的计划漏掉的一处，被正确补上了。**

### 另一处偏差（判定接受）

Controller 队列释放在两处：驱逐点调 `forgetSessionLocked`（子 run 还活着时**拒绝**），
而 `Controller.Finish` 对 `RunKindSubagent` 的 run 再调 `forgetSession`（此时 run 已消失、
`state.input` 已 nil）。会话自己的队列（`RunKindPrimary`）永不被回收。
理由：计划要求「该 worker session 已无活 run 且队列已结算」才删，而驱逐调用点跑在
子 run `Finish` **之前**，严格判据会永远拒绝。

### 未修、只报告的既有问题（执行器报备，均不属本计划范围）

- `pkg/run/subagent.go:2172` 在 `:2305` 的 `persist subagent session` 错误路径**之前**注册 child run，
  该错误路径返回时不调 `detach` → 一次失败的派发会把 child run 永久留在 `c.runs`、
  worker session 的队列永久留在 `c.inputs`。**未修**。
- 锁序：`subagentChannelsMu → c.mu → state.mu`（后两者是 `liveRunsLocked` 的既有顺序）；
  `track()` 里的 `state.mu → c.mu` 是**既有倒置**，本次未新增。
- 交叉编译（`CGO_ENABLED=0`）在**基线即失败**（`pkg/state/dbx`/go-pdfium/tokenizers 三个 cgo 依赖），
  执行器在未改动的基线上复现了同样的失败，确认本次未新增平台分支或 import。

### 与 470 的合并冲突提示

470（未合并，在 `.worktrees/470-peer-registry-stop-frame`）**也改了 `pkg/process/peers.go`**：
470 动 `statusAndAgentsLocked`，471 动 `tick()`（只 +4 行）。hunk 不重叠，
但两条分支都未合并时，owner 合并第二条约 470 时可能遇到一次平凡冲突。
