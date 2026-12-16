# 518 — 后台进程退出可靠唤醒 agent（通知状态机 + 按会话投递 + TUI/网关卡）

> **Executor instructions**：按步骤执行，每步先跑验证再继续。遇到 STOP 条件立即停止并报告。不得把“一次投递失败可丢弃”重新写成已接受局限。完成后由 reviewer 更新 `plans/README.md`；若 reviewer 明确维护索引，执行器不要另改。

## Status

- **Priority**: P1 · **Effort**: L · **Risk**: HIGH
- **Category**: bug / feature（后台任务可靠性）
- **Planned at**: dev `669681ee`，2026-12-16
- **Depends on**: 无
- **被依赖**: 519（web/VS Code 卡）、520（手动停止抑制）、522（后台会话谓词）
- **Worktree**: 必须在主 worktree 的 `.worktrees/exec-518-process-exit-wake`，从执行时 dev tip 建分支，不得携带主检出 WIP。

## Why

当前 `processStart` 的退出 watcher 只做：

```go
<-handle.Done()
registry.release(id)
removeProcessLedgerRecord(dir, id)
close(rec.settled)
```

它不把退出事实交给 run/turn/agent。独立 fake-provider 复现中，起始 turn 已显示 `Worked for`，进程日志随后写入 `process-exit-repro`，但 8 秒后 provider 请求数仍为 3→3，没有新 turn。

仅复用 `deliverPrimary` 的一次性调用仍不满足需求：`Controller.Steer` 会拒绝 Finishing/Finished，`RunStore.SessionBusy` 对同 owner 的收尾 run 也会返回 busy，Wake 失败同样会丢失唯一通知。本计划交付的是**可靠、有序、可关闭的退出通知**，不是 best-effort 日志提醒。

## Binding rules

1. 起始 turn 被 Esc 取消、后台进程仍存活时，之后自然退出仍要唤醒。
2. 子 agent 启动的进程：能原子 steer 到活子 agent 时优先子 agent；已结束、找不到或未 attach 时落回所属 conversation，绝不能把 system-reminder 塞回用户 composer。
3. 新 origin `MessageOriginProcess="process"`；TUI、网关历史与 live 都有专属卡。web/VS Code 模板由 519 完成。
4. 显式 kill、teardown、已经向模型报告 `exited:true` 的 wait 不另唤醒；其它自然退出不得因一次 race 消失。
5. 518 沿用现有 TUI 离屏行为；522 才开启后台离屏 wake。518 不得顺手实现 522。

## Current state / 必须复用

- `pkg/tool/process_tool.go`：`processRecord`、`processRegistry`、start/wait/kill/teardown 与 watcher 都在此。
- `pkg/tool/registry.go` `AgentToolRuntime`：新 port 必须在这里定义。
- `pkg/run/runner.go` `loadLocked`：构造 `tool.AgentToolRuntime`，必须复制 `run.Deps.ProcessExitNote`。
- `pkg/process/runner_pool.go` `buildEntryLocked`：project runner 重新构造 `run.Deps`，必须显式复制该 port。
- `pkg/process/peer_inbound.go` `deliverPrimary`：保留现有签名和 peer 行为；内部可抽出带分类结果的 helper 给 process worker 使用。
- `pkg/run/subagent.go` 现有 `SteerLiveSubagent` 会把未 attach 的输入记为 queued/rejected，不能拿来当“已 steer”。
- `pkg/run/turn_input.go`：新增原子 `SteerIfAttached`，只在 `rt != nil` 时入队；不得先写 rejected 再 fallback。
- `pkg/process/one_shot.go` `deliverSubagentReport` 是 origin/prompt 先例，但其“一次尝试”语义不复制到 process exit。
- 心跳的 `detachedTurn.Announce`（`pkg/gateway/run_control.go`）是 idle live 公告先例；process origin 用同一入口发 `process_exit_fired`。
- 真机验收使用项目 `run-forebrain` skill 的 fake-provider harness；不得连接真实付费模型。

## Commands

所有 Go 命令在 worktree 根目录运行：

```bash
export PATH=/usr/local/go/bin:$PATH
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| 目的 | 命令 | 成功结果 |
|---|---|---|
| 基线/工具回归 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` | exit 0 |
| 投递 | 同一环境 `go test -tags fts5 ./pkg/process -run 'TestProcessExit|TestSubagent' -count=1` | exit 0 |
| 其它包 | `go test -tags fts5 ./pkg/run ./pkg/state ./pkg/event ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/architecture -count=1` | exit 0 |
| race | `go test -tags fts5 -race ./pkg/tool ./pkg/process ./pkg/run -run 'TestProcessExit|TestProcess|TestSteer' -count=1` | exit 0 |
| 格式/vet | `gofmt -l cmd pkg third_party plugins`；`CGO_ENABLED=1 go vet -tags fts5 ./...` | gofmt 空；vet 0 |

worktree 首次构建按仓库惯例软链 `third_party/pdfium`、`third_party/libtokenizers`，并 `make ui` 或软链 `pkg/gateway/dist`。这些是 ignored 接线，不得提交。

## Design

### A. 退出事实与报告所有权

`pkg/tool` 新增：

```go
type ProcessExitInfo struct {
    ID, PID              int
    Command, WorkDir     string
    SessionID, AgentKey  string
    LogPath              string
    ExitCode, ExitSignal int
    StartedAtMS, ExitedAtMS int64
}
```

`AgentToolRuntime.ProcessExitNote func(ProcessExitInfo)`；run.Deps 使用同类型 port。通知 metadata 不含 tail，避免 pending queue 按 64 KiB/进程膨胀。

`processRecord` 捕获 `agentKey=HookAgentIDFromContext(ctx)`。registry mutex 内为每个 record 维护 `exitObserved`、`waitClaimed`、`exitSuppressed`、`exitQueued`、`exitInFlight`、`exitDelivered`：

- watcher 始终先设置 `exitObserved`；若 waitClaimed，则保留 pending，不得跳过并遗忘。
- wait 返回 `exited:true` → `exitSuppressed=true`。
- wait 返回 ready/timeout/cancel 且未报告 exited → 清 waitClaimed；若此时 `exitObserved && !exitSuppressed && !exitQueued`，补一次 enqueue。
- kill/teardown 在 `handle.Kill()` 前设置 `exitSuppressed=true`。
- watcher 在无 waitClaim、未 suppress、未 queued 时设置 `exitQueued=true`，然后在 registry mutex 外交给 port。

这关闭“ready 返回后、release 前 watcher 跳过，随后 release 无人投递”的竞态。

### B. watcher 顺序与资源边界

顺序固定：`Done → 收集 Result → release 日志/删 ledger → close(settled) → 状态转移 → port enqueue`。

`close(settled)` 必须早于任何 DB/Wake 工作。port enqueue 只放 metadata 并唤醒 worker，不在 watcher 中读日志或调用 LLM。

真正生成 note 时以 seek 读取尾 **64 KiB / 40 行**，新 helper 同时限制字节和行数；不得调用整文件 `os.ReadFile` 的 `logTail`。

start-with-wait 的 `context.Canceled` 返回 `err=nil` 和至少 `{id,pid,log,command,running,cancelled:true}`，不得吞掉仍活进程的句柄信息；返回前按 A 释放 wait claim。

### C. 按 session 的可靠投递队列

`pkg/process/process_exit.go` 新增 dispatcher：

- `map[sessionID][]ProcessExitInfo`，FIFO；每个 session 同时至多一个 worker，不同 session 可并行。
- 队首只有收到明确 delivered 才出队；delivery ID 固定为 `process-exit:<id>`，同 ID 重试不得生成第二张卡/第二条 user row。
- **投递前有原子 claim**：dispatcher 经 Environment→BoundRunnerForSession→该 runner 的 `tool.State.ClaimProcessExitDelivery(id)`，在 registry mutex 内检查 suppress/delivered/inFlight。suppress 或 delivered 返回 false 并出队；否则 inFlight=true。成功时 `FinishProcessExitDelivery(id,true)` 记 delivered；失败时 `FinishProcessExitDelivery(id,false)` 清 inFlight 以允许重试。该 claim 是 suppress 与投递的线性化点：kill/wait-exited 在 claim 前获胜则不投递；claim 先获胜表示投递已开始，之后的 kill 不产生第二次通知。不得为压住竞态而持 registry 锁执行 DB/Wake。
- 子 agent 先走新的 `run.TrySteerLiveSubagent` + `InputQueue.SteerIfAttached`：原子成功才算 delivered；false/NotRunning/NotFound/结束竞态均落回 primary，且不产生 rejected/composer 输入。
- primary 通过 `peerInbox` 的既有 steer/wake 表投递。将结果区分为 delivered、暂时 busy（本进程收尾）、外部 busy、closed/unavailable；保留 `deliverPrimary` 的现有字符串契约供 peer 使用。
- 暂时/外部 busy 保留队列并按有上限的 backoff 重试；DB/Wake 每次尝试带 timeout。不得硬编码“失败一次即完成”。
- worker 的所有等待都 select dispatcher ctx；`Environment.Close` 先 cancel+等待 dispatcher，再停 peers/runner/SQL。不得留下永久等待 goroutine。
- `StartPeers` 对 `peerDelivery` 的读写用同一 `reloadMu` 快照；StartPeers 后 kick 已 pending 的 queue。

note 是 `<system-reminder>` 模型输入，包含 id、命令、退出码/信号、bounded tail、日志路径和继续任务指令。`ProcessExitNoteDisplay(content)` 是唯一的人读解析点，返回 `{Body, Failed, ExitCode, ExitSignal}`，前端不得自行解析 wrapper。

### D. origin、事件与展示

- `state.MessageOriginProcess="process"`，扩 `IsPeerOrigin`，保持 peer/peer_status 行为不变。
- `tool.State.RunningProcessSessions() map[string]bool`：对 registry.running() 的 sessionID 去重，供 522 的后台谓词使用；不读库、不返回已退出记录。
- `noteHanded` 只对 peer/peer_status 计数，process 不污染 peer queue 计数。
- `run.PeerDisplay` 增 `DescribeProcessExit(content)`，由 pkg/process 实现，供 run 的 subagent 展示使用，不让 L3 import L4。
- `InputDeliveredPayload` 与 `SubagentInputDeliveredPayload` 都增加 `ProcessExitBody`、`ProcessExitFailed`、`ProcessExitCode`、`ProcessExitSignal`。
- 网关历史 DTO 增加同义 camelCase 字段；`wakePeerTurn` 对 process origin 设置 `Announce`，发 `RunEventProcessExitFired="process_exit_fired"`，payload 含同一组字段。
- TUI `peerOriginCard` 对 process 调 `ProcessExitNoteDisplay`，画专属卡；live 与 replay 共用该读取点。

## Scope

只允许修改：

- `pkg/tool/process_tool.go`、`process_tool_test.go`、`registry.go`、`format.go`（仅退出码解释薄包装）及对应测试。
- `pkg/run/runner.go`、`peer_display.go`、`subagent.go`、`turn_input.go` 及对应测试。
- `pkg/process/open.go`、`runner_pool.go`、`peer_inbound.go`、`peers.go`、`peer_display.go`；新增 `process_exit.go`、`process_exit_test.go`；相关测试。
- `pkg/state/message_parts.go` 及测试。
- `pkg/event/run_events.go` 及测试。
- `pkg/gateway/api_extra.go`、`run_control.go` 及相关测试。
- `pkg/tui/commands.go` 及相关测试。
- `plans/README.md`（仅 reviewer）。

明确不改：frontend/VS Code（519）、进程面板（520）、TUI 离屏语义（522）、process 工具五动作 schema、模型面工具结果、`deliverPrimary` 签名、append-only event log。

## Steps

1. **Drift + 基线**：从 dev tip 建 worktree；对上述 scope 跑 `git diff 669681ee -- <paths>` 和 `git status --porcelain -- <paths>`。current-state 符号内容不一致则 STOP。跑工具基线，记录实际 PASS 数，不假定旧数。
2. **先写行为复现**：在 `pkg/process` 加 `TestProcessExitStartsANewTurnAfterOriginTurnEnds`，真实 Open()+主 runner、fake surface/fake LLM，start 短进程、起始 turn 完成、等待退出，断言 wake 次数增加。改动前必须 FAIL；再补真实 `RunnerForTurn` pooled runner 用例，在只接 main port 时必须 FAIL。
3. **port 全链接线**：连接 `registry.go → run.Deps → loadLocked → AgentToolRuntime`；在 `open.go` 主 runner Load 前安装调用时读取 dispatcher 的闭包，并在 `runner_pool.go` 复制。跑步骤 2，主/pool 用例转绿。
4. **退出状态机与 watcher**：先加红测：`ready→release 前退出` 的两种 watcher 交错、wait 已报 exited、kill、teardown、cancel 保留 id/pid、64 KiB/40 行双上限、close(settled) 先于 enqueue。实现 A/B 后工具测试及 `-race` 绿。
5. **可靠 dispatcher**：红测覆盖同 session 两进程同时退出保持 FIFO、暂时 busy 后成功、Wake 第一次失败重试并释放 inFlight、相同 delivery ID 去重、**入队后/ClaimProcessExitDelivery 前 kill 或 wait-exited 能取消投递**、claim 先获胜时 kill 不产生第二次通知、nil port、Close 取消等待、StartPeers/Close 与退出并发。实现 C 后 process/run race 绿。
6. **子 agent 原子 steer**：保持现有 `SteerLiveSubagent` 不变。确定性覆盖 lookup 后结束、Detach 窗口、未 attach 不落 composer、fallback primary。
7. **origin/事件/卡**：测试 running steer、idle wake announcement、history DTO、subagent payload、TUI live/replay、noteHanded 不计 process。
8. **红/绿反证**：watcher 遇 waitClaim 直接跳过，步骤 4 必须红；去掉 retry，步骤 5 必须红；移除 pool port 拷贝，步骤 2 pooled 用例必须红；恢复后全绿。
9. **门禁 + 真机**：跑 Commands 全部。用 run-forebrain fake-provider 起 `sh -c 'sleep 1; echo done'`，起始 turn 结束后看到专属卡和新 turn，模型读取 bounded tail 并继续；另验取消起始 turn、显式 kill 不唤醒、pooled project session。保存截图/日志证据。

## Done criteria

- [ ] 所有 Commands 与新增测试通过，含 tool/process/run 的 race。
- [ ] 原始复现由红转绿；main 与 pooled runner 都覆盖。
- [ ] ready/release 竞态两种交错均不丢通知；kill/teardown/wait-exited 不重复唤醒。
- [ ] 同 session 退出 FIFO，不同 session 不共享 worker；busy/Wake 暂时失败不丢队首。
- [ ] 子 agent 未 attach/结束不会留下 rejected/composer 文本，能 fallback primary。
- [ ] 主 runner Load 前 port 已安装，pool 显式复制；Close 无泄漏 goroutine。
- [ ] process origin、两类 input-delivered payload、history DTO、idle `process_exit_fired`、TUI 卡字段闭合。
- [ ] watcher/队列不携带无界日志；tail 同时受 64 KiB 与 40 行限制。
- [ ] diff 仅 scope；真机截图与日志齐全。

## STOP conditions

- current-state 内容不匹配，或需要修改 frontend、process schema、deliverPrimary 公共签名。
- 为解决投递而新增第二套 primary steer/wake 路由，或必须让 run import process。
- 测试只能靠 sleep 碰运气，无法构造确定性交错。
- Close 需要无超时等待，或通知队列必须保存完整日志才能工作。
- 验收需要真实付费 provider。

## Maintenance

- process exit 是可靠工作信号，不再按 courtesy peer note 处理。
- 新增工具后台能力必须复用此 dispatcher/状态机，不得另起 watcher→deliverPrimary 一次性调用。
- 519 只消费本计划定义的事件/字段；520 复用退出 claim/suppress；522 复用 `RunningProcessSessions`，不得改变可靠投递语义。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-16；1 轮 REVISE 修复后通过；评审方在 worktree 复跑全部 Commands 并读完整 diff）。
- **Worktree**：`.worktrees/exec-518-process-exit-wake`，分支 `exec-518-process-exit-wake`，基线 `97fa043e`（`git diff 669681ee -- <scope>` 仅 `pkg/tool/format.go` 的已提交工具卡 WIP +32，current-state 符号无漂移），提交 `d4ee4597`（主实现）与 `1ec92caa`（REVISE 修复），**未 push**。
- **范围**：27 文件 +3068/−33，全部在计划 Scope 内（`pkg/tool` 4 文件、`pkg/run` 6、`pkg/process` 8 含新 `process_exit.go`/`process_exit_test.go`、`pkg/state` 2、`pkg/event` 2、`pkg/gateway` 4、`pkg/tui` 2）；`git status --porcelain` 空（worktree 的 third_party 软链与 `pkg/gateway/dist` 产物是 gitignored 接线）。
- **REVISE 轮（1 次）**：评审发现 `processStart` 先启动退出 watcher、后 `beginWait`，fast-exit 进程可在 start-with-wait 自己的 wait 报告 `exited:true` 前被 watcher 观察并入队（违反 Binding rule 4）。修复：新增 `processRegistry.addStarted(rec, withWait)`，在安装 record 的同一锁内设置 `waitClaimed`，watcher 启动前已完成；补 `TestProcessStartWithWaitClaimsTheExitAtomicallyWithTheRecord` 与 20× `TestProcessStartWithWaitReportingExitNeverWakes`。
- **评审方复跑的 done 判据（worktree 内，HEAD `1ec92caa`）**：
  - `go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` → ok（8.9s，含新 12 条）；`-race ./pkg/tool -run 'TestProcess'` → ok（10.9s）。
  - `go test -tags fts5 ./pkg/process -run 'TestProcessExit|TestSubagent' -count=1` → ok（4.0s，17 条 dispatcher/repro 测试）。
  - `go test -tags fts5 ./pkg/run ./pkg/state ./pkg/event ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/architecture -count=1` → 七包全 ok（tui 232s、run 46s）。
  - `go test -tags fts5 -race ./pkg/tool ./pkg/process ./pkg/run -run 'TestProcessExit|TestProcess|TestSteer' -count=1` → 三包全 ok。
  - `gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0。
- **实现要点**：`ProcessExitInfo`/`AgentToolRuntime.ProcessExitNote`/`run.Deps.ProcessExitNote`→`loadLocked`→`runner_pool.buildEntryLocked` 全链；`open.go` 在 `runner.Load()`（:796）前安装读 dispatcher 的闭包（:755）；watcher 顺序 `Done→Result→release/ledger→close(settled)→observeExit→port`；状态机 `exitObserved/waitClaimed/exitSuppressed/exitQueued/exitInFlight/exitDelivered` + `ClaimProcessExitDelivery`/`FinishProcessExitDelivery` 线性化点；`ReadProcessLogTail` seek 64 KiB/40 行；`process_exit.go` per-session FIFO dispatcher（claim、backoff 100ms→5s、attempt timeout 15s、Close 5s 有界、`StartPeers` 在 `reloadMu` 下写表并 Kick）；`InputQueue.SteerIfAttached` + `TrySteerLiveSubagent`（原 `SteerLiveSubagent` 不动）；`MessageOriginProcess` 扩 `IsPeerOrigin`；`RunningProcessSessions()`；`noteHandedFor` 只计 peer/peer_status；`PeerDisplay.DescribeProcessExit`；`InputDeliveredPayload`/`SubagentInputDeliveredPayload`/history DTO/`ProcessExitFiredPayload` 四字段；`wakePeerTurn` Announce `process_exit_fired`；TUI `peerOriginCard` 专属卡；`ProcessExitNoteDisplay` 唯一人读解析点。
- **验证偏差/记录**：① executor NOTES 记录 `ProcessExitNoteDisplay(content)` 返回 `(ProcessExitNote, bool)` 且 `ProcessExitNoteText(info)` 同包导出（writer/reader 同处），判合理；② `waitFinishing` 分类只用于 process dispatcher，peer 路径保持既有字符串契约，判合理；③ 既有邻接问题（范围外未改，一行记录）：`pkg/process/one_shot.go` 仍不经 `reloadMu` 读 `env.peerDelivery`，而 `StartPeers` 现在在 `reloadMu` 下写它。
- **真机（run-forebrain fake-provider，不连真实模型）**：证据在 `$TMPDIR/forebrain-518-evidence/`——s1 自然退出画 `● Background process exited` 卡（含 `done-tail-marker`）并起新 turn（dump4 request-0004 携带 bounded note + instruction）；s2 起始 turn 被 Esc 取消后自然退出仍唤醒；s3 显式 kill 只显示 kill 卡、无退出卡无新 turn；s4 pooled project session 同样唤醒。评审方已核对 s1–s4 screen/messages 与项目绑定记录。
- **合并**：`git merge --ff-only exec-518-process-exit-wake` 落 dev `1ec92caa`（`97fa043e..1ec92caa`，27 文件 +3068/−33）；worktree 与同名分支删除，未 push。

### Follow-up（2026-12-16，519 真机验收回馈 → 已修复并合入 `39b23c49`）

- **缺陷**：`RunnerPool.buildEntryLocked`（`pkg/process/runner_pool.go`）从 `baseDeps` 复制 `Peers`、`ProcessExitNote`，却漏了 `PeerDisplay`；`Factory.peerDisplay()`（`pkg/run/factory.go:220`）在 pooled project runner（gateway 的正常会话路径）上返回 nil，导致子 agent 的 `subagent_input_delivered` 事件对 process 退出只有 `origin`/`text`、没有 `processExitBody/Failed/Code/Signal`（519 在真实 gateway 的 `fb_session_events` 检出；同一 nil port 也丢失 project runner 子 agent 的 peer letter 身份，属既有缺陷）。
- **修复**：`buildEntryLocked` 的 `run.Deps` 补 `PeerDisplay: baseDeps.PeerDisplay`（紧邻 `ProcessExitNote`）。评审方复核 `pkg/process -run 'TestProcessExitFromPooledRunnerWakesTheConversation|TestSubagentProcessExitDeliveryThroughThePooledRunnerCarriesTheDisplayFields'` ok（1.1s）、`pkg/architecture` ok（2.2s）、`go vet` exit 0、`gofmt` 空；worktree `.worktrees/fix-518-pool-display` 分支 `fix-518-pool-display` 提交 `43be4a4b`（rebase 后 `39b23c49`），`git merge --ff-only` 落 dev `39b23c49`（2 文件 +186/−3），worktree 与分支已删、未 push。
- **测试**：`TestProcessExitFromPooledRunnerWakesTheConversation` 增 pooled runner `Deps.PeerDisplay != nil`、`DescribeProcessExit` 四字段/peer letter 断言；新增 `TestSubagentProcessExitDeliveryThroughThePooledRunnerCarriesTheDisplayFields` 用真实 pooled runner + 运行中子 agent 证明 `subagent_input_delivered` payload 带四字段。
