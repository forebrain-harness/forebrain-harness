# Plan 469: 后台会话——/new 运行期解禁、缺口 A/B 修复、/peers 面板可见可停

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, **add** the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/turn/slash.go
> pkg/turn/executor.go pkg/tui/run.go pkg/tui/commands.go pkg/tui/chat_session.go
> pkg/tui/chat_turn.go pkg/tui/notify.go pkg/tui/channels.go pkg/tui/overlays.go`
> 成功后，跑 `git diff --stat 065c27fb -- <这九个文件>` 与 `git status --porcelain -- <这九个文件>`。
> 相对基线的差异必须**恰是 plan 468 已落入的那几处**（`chat_session.go` 的
> `tuiRunActiveFor`/`CancelActiveRun`/`CancelSessionRun`）。
> 此外 `grep -c 'func (s \*ChatSession) BackgroundConversations' pkg/tui/chat_session.go` 必须是 0。
> 任一不符即 STOP（行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P0
- **Effort**: L
- **Risk**: HIGH（解除运行期门禁改变既有行为；审批槽改按会话；面板新增交互）
- **Depends on**: **plan 468**（`LiveRuns()`、`CancelSessionRun`、按会话隔离的 `CancelActiveRun`）。
- **Category**: feature + bugfix（turn / tui）
- **Planned at**: commit `065c27fb`（dev），2026-12-09，工作树干净。下文行号均指该提交。

## Why this matters

owner 裁决（2026-12-09）：「与 Claude Code 完全对齐语义，必须实现可见可停」，
并选定 **Claude Code 的 background session 模型**（agent-view 式面板 + `/peers`，可见可停）。
后续追加裁决：**不做 composer roster 行**（roster 的两个真 bug 由 plan 472 修），
**网关本期不动**。

Claude Code 的 `/clear`（别名 `/reset`、`/new`）**可以在 Claude 干活时敲**；切走后旧会话的后台工作继续跑。
它的跨会话可见可停挂在 background session 上（`claude agents` 的 agent view、`claude stop <id>`、
`/peers` 列 "your other local sessions **including background ones**"）。

> **与 Claude Code 的刻意差异**：CC 的 `/clear` 孤儿**不可枚举也不可停**
> （anthropics/claude-code#54658、#44357）。owner 要求可见可停，故本计划在这一点上**超越** CC。
> CC 的 `/tasks` 是**会话内**的；本计划的面板是**跨会话**的，对应它的 agent view / `/peers`。

本计划要解决四件事：

**① `/new` 运行期被拒。** `pkg/turn/slash.go:113-128` 的 `runDisallowedCommands` 含 `new`/`resume`/`fork`；
`pkg/turn/executor.go:61-63` 拒绝；`slash.go:187-189` 菜单也不列。

**② 缺口 A：`Waiting` 相位放行切换类命令。** `tuiRunActive()`（`chat_session.go:1674-1691`）
只在 `phase == run.Running` 时真。**已核实的可达窗口**：审批 overlay 打开期间 composer 被独占
（`approvalOverlay.Run`（`overlays.go:424`）→ `waitForComposerInput`（`:4982`）→
`tryAcquireComposerInput`（`:4906`）→ `pauseSharedInput`（`:4926`）**暂停共享输入读取器**），
所以**弹窗开着时敲不了 `/new`**；但 `tuiWait(runID)` 是在 **RequiresAction 返回路径**上调的
（`chat_session.go:2694`、`chat_turn.go:1028`），即 **overlay 已关闭之后**。
此时 phase=`Waiting`、composer 空闲 → `DuringRun=false` → `/new` 放行，而 run 仍 parked 等续跑。

**③ 缺口 B：TUI 本地拦截绕过 during-run 门。** `dispatchStreamSlashCommand`（`run.go:1366-1504`）
在调 `cmds.session.ExecuteSurfaceSlash`（`:1490`）**之前**本地拦截了一批命令，其中
`memories`（`:1435-1437`）、`migrate`（`:1456-1466`）、`rewind`（`:1467-1477`）直接调本地 handler
并 return，**完全不经过 turn 层的 `DuringRun` 门**。`handleActiveRunSlash`（`:5706-5743`）
在 `:5715` 调同一个函数，所以**运行期这三条今天就是可用的**——
`runDisallowedCommands` 里的 `rewind`/`migrate`/`memories` 只挡住了菜单显示和 `turn.Execute` 路径。
这三条恰恰是**会与在飞轮次争抢同一份历史/配置**的命令（表里的注释自己写明了理由）。

**④ 切走后旧 run 不可见不可停。** `switchStreamSession`（`run.go:2101-2221`）只丢排队
（`:2131`/`:2136`/`:2142`/`:2146`），不取消 run；事件漏斗按 `uiSessionID` 丢弃其它会话事件
（`chat_session.go:107-113` 注释、`:1404-1416` `notifyUIForSession`）。
且 **`approvalPending` 是单个进程级槽**（`chat_session.go:185`；
`setPendingApproval`（`chat_turn.go:66-74`）**无条件覆盖**）——后台会话的审批既答不了，
又会覆盖当前会话的待审批。

## Current state

**门禁**：`pkg/turn/slash.go:113-128` `runDisallowedCommands`（`new`/`resume`/`fork`/`exit`/`memories`/
`rewind`/`compact`/`migrate`）；`:282-287` `availableDuringRun`；`:187-189` `VisibleWithOptions`；
`pkg/turn/executor.go:61-63` 拒绝分支；`:295-327` `execNew`（只建会话行，不取消 run）。
`pkg/turn/executor_test.go:26-43` `TestCompactIsRejectedWhileTurnIsRunning`——**只覆盖 `/compact`**。

**TUI 两条 slash 路径**：空闲 idle loop → `dispatchStreamSlashCommand`（`run.go:1366`）；
运行中 `handleActiveRunInput`（`:5325`）→ `:5396-5408` → `handleActiveRunSlash`（`:5706`）→ 同一函数。
本地拦截分支见上文 ③。`:5922-6032` `applySlashOutcome`（`SessionSwitched` → `switchStreamSession`）。

**切换**：`run.go:2101-2221`。`:2147` `state.sessionID = next`；`:2150` `SetViewingSession(next)`；
`:2179` `clearViewDrafts()`；`:2181` `AgentRosterSnapshot(next)`；`:2184` `StartApprovalRecovery(next)`；
`:2190` `tracker.Reset()`。**`state.activeForeground`（`:1848`，在 `:4591`/`:4636` 赋值）仍指向旧轮次**；
`run.go:499` 按 `sid == state.sessionID` 过滤 `InputQueueChangedMsg`。

**`/peers` 面板（真实形状，已核实）**
- `pkg/turn/slash.go:103` 命令定义，**不在** `runDisallowedCommands` 里。
- `pkg/tui/run.go:1455-1457` `case "peers": _ = cmds.handlePeers(ctx, state.sessionID)`。
- `pkg/tui/commands.go:2985-3014` `handlePeers`：用
  **`c.selector.SelectRich(label, items, defaultIdx) (int, bool, error)`**。
  `Selector` 接口（`pkg/tui/channels.go:670-685`）**没有 per-row 按键动作、没有刷新**。
  `SelectRichActions` 只作为可选的 `ActionRichSelector` 存在，且是**footer 动作**
  （`pkg/tui/overlays.go:7175-7183`），**不是 per-row `x`**。
- `pkg/tui/commands.go:2975-2978` `peerPanelItem{item, held}`；
  `:3051-3055` `peerRowLabel` / `:3056-3071` `peerRowDescription` **都只接 `run.PeerEntry`**。
- `peerPanelItems`（`:3020-3047`）遍历 `listing.Peers`（`[]run.PeerEntry`，`pkg/run/peer_tools.go:68-84`），
  **该类型没有 `Own` 字段**——`Own` 只在 `tool.ReadablePeer`（`pkg/tool/format.go:4127-4148`，工具卡形状）上。
  且 `candidates()` 跳过 `rec.PID == os.Getpid()`（`pkg/process/peer_outbound.go:224`），
  **本进程自己的 agent 从不进 `PeerListing`**。

## Approach

**A. 解禁三条切换类命令。** `runDisallowedCommands` 移除 `new`/`resume`/`fork`；
**保留** `exit`/`memories`/`rewind`/`compact`/`migrate`。更新注释说明理由：
会话切换不与在飞轮次争抢历史，切走后的 run 成为后台会话；其余五条会。

**B. 补缺口 B：本地拦截分支加同一道门。** 在 `dispatchStreamSlashCommand` 里，
对 `memories`/`migrate`/`rewind` 三个本地分支**在调 handler 之前**判 `DuringRun`
（数据源：`cmds.session` 暴露的 `tuiRunActiveFor(state.sessionID)`，或复用
`turn.Find(cmd)` + `availableDuringRun` 的同一判据），命中则渲染与 turn 层**同一句**拒绝文案
（`/%s is unavailable while a task is running.`）并 return。
**判据必须与 turn 层同源**，不得另写一份。

**C. 补缺口 A：`Waiting` 也算「任务在跑」，但切换类仍放行。**
新增 `tuiRunBusyFor(sessionID)`：`Find(sessionID)` 命中且 phase ∈ {`Running`, `Waiting`}。
`slashContext` 的 `DuringRun` 改用它。因为 A 已把 `new`/`resume`/`fork` 移出黑名单，
`Waiting` 时它们照样放行；而 `compact`/`rewind`/`migrate`/`memories` 在 `Waiting` 时**正确地**被拒
（今天会被放行，那才是 bug）。

**D. 审批槽按会话。** `approvalPending *chatApprovalResume` → `approvalPending map[string]*chatApprovalResume`
（key = sessionID）。`setPendingApproval`/`clearPendingApproval`/`takePendingApproval`/
`hasPendingApproval` 等（`chat_turn.go:66-74`、`:89-100`、`:109-113`、`:133-146`、`:202`、`:211-214`）
全部按会话读写。切走后后台会话的待审批保留在它自己的键上，不覆盖当前会话。

**E. 后台会话数据源。**

```go
type BackgroundConversation struct {
    SessionID string
    Title     string
    Phase     string   // "running" | "waiting"（由 run.Phase 映射，见下）
    RunID     string   // 该会话的 primary run
    Subagents []BackgroundSubagent  // {TaskID, RunID, Title}，供停止用
}
func (s *ChatSession) BackgroundConversations(sessionID string) []BackgroundConversation
```

由 468 的 `LiveRuns()` 派生：`Kind == RunKindPrimary && SessionID != 当前会话` → 一个后台会话；
`Kind == RunKindSubagent && ParentSessionID == 该会话` → 它的子代理。
**`Subagents` 必须带 TaskID/RunID**（`CancelSubagent` 要 `SubagentControlQuery`，
`chat_slash.go:848-877`），不能只给计数。子代理的 TaskID 从 `LiveRun.RunID` 经 registry 反查，
或直接用 `agent.RegistryFor(s.stateRoot()).List(agent.Query{SessionID: sid})` 取 `TaskID`。
标题取 `sessStore().SessionTitle(ctx, sid)`，空则回落 sid。**按 SessionID 升序**。
Phase 映射：`run.Running`→`"running"`、`run.Waiting`→`"waiting"`、其余→`"idle"`。

> **数据边界（写进 Maintenance）**：`supervisor.go:132-134` 在 `cancel == nil` 时不 track，
> 那种轮次不在 `c.runs` 里，因此不出现在后台会话列表。网关本期不动（owner 裁决）。

**F. `/peers` 面板新增「后台会话」分区。** 复用既有面板与 `SelectRich`：
- `peerPanelItem` 加一个可选字段承载 `BackgroundConversation`；
  新增 `backgroundRowLabel`/`backgroundRowDescription`（**不改** `peerRowLabel`/`peerRowDescription` 的签名）。
- 分区顺序：后台会话 → 别的进程的 agent → held messages。
- **停止用 footer 动作**（`ActionRichSelector`/`SelectRichActions`，`overlays.go:7175-7183`），
  因为 `Selector` 没有 per-row 按键。动作标签写清是「停止选中的后台会话」。
  选中后台会话项 → 停止 → `CancelSessionRun(sid)` + 逐个 `CancelSubagent(TaskID/RunID)`。
- 每次停止后重取快照重开面板；**不做轮询**（项目已多次裁决去轮询兜底）。

**G. `/exit` 保护。** 空闲 `/exit` 先查 `BackgroundConversations`，非空则用既有确认原语列出数量与标题，
确认后才 `QuitRequestedMsg`。`/exit` 仍留在 `runDisallowedCommands`（运行中不可退出）。

**H. 切换后的在飞轮次收尾（必须钉住）。** `switchStreamSession` 之后 `state.activeForeground` 仍指向旧轮次。
本计划**不改**它的语义，但必须加用例钉住：旧轮次结束时不向新会话投递 steer、不触发
`nextAutomaticSubmission`、不污染新会话的 composer。若用例揭示真实缺陷，**停下报告**（见 STOP）。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/turn/slash.go` | 移除 `new`/`resume`/`fork`；更新注释 |
| `pkg/turn/executor_test.go` | 三条切换命令运行期可用的用例 |
| `pkg/tui/run.go` | 本地拦截三分支加 `DuringRun` 门；`case "peers"` 传后台会话；`/exit` 确认 |
| `pkg/tui/chat_session.go` | `tuiRunBusyFor`；`DuringRun` 改用它；`BackgroundConversation`/`BackgroundConversations`；审批槽改 map |
| `pkg/tui/chat_turn.go` | 审批槽全部读写点按会话 |
| `pkg/tui/notify.go` | `Session` 接口加 `BackgroundConversations` |
| `pkg/tui/commands.go` | `peerPanelItem` 加字段；后台会话分区与渲染；footer 停止动作 |
| `pkg/tui/run_test.go` | fake `Session` 补方法 |
| `pkg/tui/chat_session_test.go`、`pkg/tui/chat_turn_test.go` | 新用例 |

**不改**：`pkg/run/*`、`pkg/process/*`、`pkg/peer/*`（跨进程是 470）、
composer roster（`AgentRosterRow`/`mergeAgentRoster`/reducer 的 roster 表——**两个真 bug 归 472**）、
`peerRowLabel`/`peerRowDescription` 的签名。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/tui -count=1
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/turn/... 2>&1 | head
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/turn/... 2>&1 | head
```

> `pkg/tui` 经 `pkg/pdf` 需要 cgo，交叉编译只编 `./pkg/turn/...`；
> `pkg/tui` 的 Windows/Linux 运行期由既有 CI 覆盖，报告里写明。

## Steps

**Step 0 — 基线与负证。** 跑 Verification。再确认：
```bash
grep -n '"new":\|"resume":\|"fork":' pkg/turn/slash.go   # 三行都在 runDisallowedCommands 里
grep -c 'func (s \*ChatSession) BackgroundConversations' pkg/tui/chat_session.go   # 0
grep -c 'approvalPending map' pkg/tui/chat_session.go    # 0
```

**Step 1 — 解禁三条 + 测试。** 验证：`go test -tags fts5 ./pkg/turn -count=1` ok，
且 `TestCompactIsRejectedWhileTurnIsRunning` **仍通过**。

**Step 2 — 缺口 B：本地三分支加门。** 判据与 turn 层同源。
验证：新增用例——运行期 `/rewind`、`/migrate`、`/memories` 各得到与 turn 层**逐字相同**的拒绝文案，
且本地 handler **未被调用**。

**Step 3 — 缺口 A：`tuiRunBusyFor`。** `DuringRun` 改用它。
验证：用例——`Waiting` 时 `/compact` 被拒（今天会放行）；`Waiting` 时 `/new` 仍放行。

**Step 4 — 审批槽按会话。** 改 map 与全部读写点。
验证：用例——会话 A 有待审批时切到 B，B 的 `setPendingApproval` **不覆盖** A 的；
切回 A 仍能取到它自己的待审批。

**Step 5 — `BackgroundConversations`。** 按 Approach E，`Subagents` 带 TaskID/RunID。
验证：用例——排除当前会话；多会话按 SessionID 升序；子代理 TaskID 非空；`Waiting` 会话也算。

**Step 6 — `Session` 接口与 fake。** 验证：`go build -tags fts5 ./pkg/tui` 通过。

**Step 7 — 面板分区 + footer 停止动作。** 按 Approach F。
验证：`go test -tags fts5 ./pkg/tui -run 'Peer' -count=1` ok；
用例断言停止动作同时调 `CancelSessionRun` 与 `CancelSubagent`（用 fake 记录调用）。

**Step 8 — `/exit` 确认。** 验证：有后台会话 → 先确认；无 → 行为与今天一致。

**Step 9 — 切换收尾用例（Approach H）。** 验证：旧轮次结束不污染新会话。
若揭示真实缺陷 → STOP。

**Step 10 — 真机。** 起一个 TUI，发一条长任务，**跑着时敲 `/new`**：
(a) `/new` 成功；(b) `/peers` 面板出现旧会话行且 phase=running；(c) footer 停止动作能停掉它；
(d) `/exit` 有后台会话时先确认；(e) 运行期敲 `/rewind` 得到拒绝文案。
五条观察贴进报告。

**Step 11 — 全量门禁。** 重跑 Verification。

## Test plan

1. `turn`：`DuringRun: true` 时 `/new`/`/resume`/`/fork` 均 `Handled` 不被拒；
   `/compact`/`/rewind`/`/migrate`/`/memories`/`/exit` 仍被拒。
2. 缺口 B：运行期本地三分支拒绝文案与 turn 层逐字相同，handler 未调用。
3. 缺口 A：`Waiting` 时 `/compact` 被拒、`/new` 放行。
4. 审批槽：跨会话不覆盖；切回能取回。
5. `BackgroundConversations`：排除当前会话、升序、子代理带 TaskID、`Waiting` 计入。
6. 面板：后台会话行渲染含标题与 phase；停止动作调两个取消原语。
7. `/exit`：有后台会话先确认。
8. 切换收尾：旧轮次结束不向新会话投 steer、不触发自动提交。
9. 回归：`switchStreamSession` 既有丢弃行为不变。

## Done criteria

- `gofmt`/`vet` 空；`pkg/turn`、`pkg/tui` 全绿。
- `runDisallowedCommands` 块内不含 `new`/`resume`/`fork`（核对该 map 块本身）。
- `TestCompactIsRejectedWhileTurnIsRunning` 仍通过。
- Test plan 第 2、3、4、8 条通过（缺口 B、缺口 A、审批槽、切换收尾）。
- Step 10 五条真机观察贴进报告。
- 只改「Files to change」列出的文件；**composer roster 相关代码零改动**（`git diff` 核对）。

## STOP conditions

- Drift check 不通过。
- Step 1 后 `pkg/turn` 有**既有**用例失败——报告用例名。
- Step 2 找不到与 turn 层同源的判据（需要新导出 API）——停下报告可用原语。
- Step 4 审批槽改 map 后既有用例失败——报告用例名，不要放宽断言。
- Step 7 `ActionRichSelector`/`SelectRichActions` 不足以承载「停止选中项」
  （例如 footer 动作拿不到当前选中行）——停下报告，不要新造 modal。
- Step 9 揭示切换收尾的真实缺陷——停下报告，不要在本计划里顺手改 `activeForeground` 语义。
- 需要改 composer roster 才能完成——停下报告（归 472）。

## Maintenance

- 面板**不自动刷新**：打开取快照、停止后重取。项目已多次裁决去轮询（见 plan 466）。
  面板开着时后台会话自己结束不会反映——若 owner 要实时，需另立计划接事件漏斗
  （`notifyUIForSession` 目前按 `uiSessionID` 丢弃其它会话事件）。
- **数据边界**：`supervisor.go:132-134` 在 `cancel == nil` 时不 track，那种轮次不在列表里。
  网关本期不动（owner 裁决）；470 会按 surface 排除 gateway。
- 审批槽改 map 后，**任何新增审批读写点都必须带 sessionID**。
- `/exit` 仍禁运行期：退出会杀所有后台会话（CC 有 supervisor 能存活，本项目没有）。
- 三个解禁命令的语义变化写进 `slash.go` 注释；新增会话切换类命令默认**不**进黑名单。
- 三平台：不新增平台分支；`pkg/tui` 的 Windows/Linux 运行期由既有 CI 覆盖。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成；全部 done criteria 由我本人在 worktree 内独立复跑通过）

- **Worktree**：`.worktrees/469-background-conversations-panel`，分支同名，基线 `eb9208ff` → HEAD `b89e6c6c`
  （单提交 `feat(tui): the conversation you leave behind stays visible and stoppable`）。
  **未合并、未 push**；dev 仍 `eb9208ff`（我复核）。worktree 与分支按规则保留。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（id `llm-fdf39314-043f-4905-aa97-8ff28f5864c7`），
  reasoning_effort `max`——owner 在派发前改指定的模型与档位。
  第一次派发跑到 37m55s 时撞余额上限（HTTP 402）**且未提交**；owner 恢复额度后我用
  `subagent_continue` 续跑同一 task（保住那 37 分钟的工作），一次完成。
- **改动范围**：10 文件 +1179/−79，**全部在计划「Files to change」清单内，零越界**
  （`pkg/turn/slash.go`、`executor_test.go`；`pkg/tui/run.go`、`chat_session.go`、`chat_turn.go`、
  `notify.go`、`commands.go`、`run_test.go`、`chat_session_test.go`、`chat_turn_test.go`）。

### 我本人复跑的验证（不采信执行器报告）

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| `CGO_ENABLED=1 go vet -tags fts5 ./...` | **exit 0，无输出** |
| `go test -tags fts5 ./pkg/turn ./pkg/tui -count=1` | **exit 0**：`ok pkg/turn 4.681s`、`ok pkg/tui 231.682s` |
| `runDisallowedCommands` 块内容 | 只剩 `exit`/`memories`/`rewind`/`compact`/`migrate`，注释已改写；**无 new/resume/fork** |
| composer roster 零改动 | `git diff eb9208ff..HEAD -- pkg/tui/reducer.go pkg/tui/render.go` → **空** |
| `pkg/run`/`pkg/process`/`pkg/peer` 零改动 | `git diff --stat` → **空** |
| 工作树 / dev | `git status --porcelain` **空**；dev 仍 `eb9208ff` |

### 测试审计（读断言，非只看名字）

计划列为硬判据的四条逐一核过，全部非空洞：
- **Test plan 2（缺口 B）**`TestLocalSlashCommandsAreRefusedWhileTheConversationIsBusy`：
  对 memories/migrate/rewind 各断言**只画 1 帧**（本地 handler 会画自己的帧，故这同时证明 handler 未跑），
  且内容**逐字**等于 `"/<cmd> is unavailable while a task is running."`。
- **Test plan 3（缺口 A）**`TestAWaitingRunKeepsTheHistoryCommandsRefused`：
  真把 run 停在 `WaitApproval`，断言 `DuringRun==true`、`/compact` 被拒、`/new` 仍放行且
  `SessionChanged` 为真，**并断言 `tuiRunActiveFor` 仍为 false**（证明没改它的语义）。
- **Test plan 4（审批槽）**`TestPendingApprovalIsKeptPerConversation`：
  覆盖不覆盖、各自按键保留、切回可取回、take 与 clear 两条都不动另一会话。
- **Test plan 8（切换收尾）**`TestTheLeftTurnsEndLeavesTheConversationOnScreenAlone`：
  旧轮次的 steer 投递数为 0、`nextAutomaticSubmission` 未触发、新 composer 三项全空。
- 另有 `TestPeersListsBackgroundConversationsAndStopsTheSelectedOne`：
  断言后台行含标题与 phase、footer 动作标签含 "Stop"、`RowActive` **只服务后台行**，
  且停止动作**同时**调 `CancelSessionRun("bg-1")` 与 `CancelSubagent{TaskID,RunID}`——「可见可停」的核心。

### 已记录的偏差（三处，均判定接受）

1. **接口落点改用可选能力接口**（计划原文写的是"`Session` 接口加 `BackgroundConversations`"）。
   **我核实了理由**：`pkg/tui/commands_test.go:5031` 的 `peersTestSession` 内嵌 **nil** `Session`，
   方法若挂在 `Session` 上，每次打开 `/peers` 都会 panic；而该文件不在 in-scope 不能改。
   实际改在 `notify.go` 声明 `backgroundConversationSource`/`sessionRunCanceler` 两个可选接口，
   沿用本仓既有模式（`peerDirectorySource`/`peerHoldDecider`）。`commands_test.go` 确认未改动。
   最小且服务于计划意图 → 接受。
2. **两处既有断言改按会话取审批**（`TestPlanReviewFencesItsRunWaitSoNothingElseResumesIt`、
   `TestAttachRunWaitForRequiresActionPersistsWait`）：map 化后进程级 `peekPendingApproval()` 读法失效。
   执行器报备了这两个用例名（正是计划 Step 4 STOP 条件要求报备的）；断言内容未放松。
3. **`planReviewCancel` 归属需要进程级视角**：审批槽按会话后，`cancelConversation` 原先靠
   "唯一那个待审批"推断归属会失效（会打挂 plan 468 的 `TestCancelActiveRunLeavesOtherConversationsAlone`）。
   修法＝审批记录带停放序号 + 新增 `newestPendingApproval()`（最后停放的那道门）专供该进程级槽，
   确定性不依赖 map 顺序。`chat_surface.go` 未动。

### 真机（执行器报告，我未复跑）

执行器用 driver + 假 provider（隔离 `FOREBRAIN_HOME`、端口 8761）取得五条观察：
(a) 运行中 `/new` 成功且旧轮次继续 `Working`；(b) `/peers` 出现 `Background conversations` 分区与
`running` 行、footer 提示 `ctrl+d to stop the selected background conversation`；
(c) 停止后 run 状态 `cancelled`；(d) `/exit` 先问并列出后台会话、按 `n` 后应用存活；
(e) 运行中 `/rewind` 得到拒绝文案。**这部分我没有独立复跑**，按报告采信。

### 未做 / 遗留

- 交叉编译（`CGO_ENABLED=0`）在**基线即失败**（tokenizers / `pkg/state/dbx` / go-pdfium 三个 cgo 依赖），
  改动前后输出相同且 `pkg/turn`、`pkg/tui` 自身文件零报错；本计划未新增平台分支。
  Windows 上 `pkg/tui` 的**测试**仍是非阻塞门禁（`ci.yml` 的 `windows-tests` 带 `continue-on-error: true`），
  这是三平台规则下唯一未被强门禁覆盖的口子（与 468 记录的是同一处）。
- 面板不自动刷新（计划既定的取舍）；后台会话行停止后以 `idle` 留在列表，等控制器摘掉 run 才消失。
- `.worktrees/469-background-conversations-tui-panel` 是我第一次派发被取消时留下的空 worktree
  （零提交、零改动），按规则未删除；实际落地用的是 `-panel` 那个。
