# 522 — TUI 多会话执行与后台唤醒（Foreground 单锁；A/B 两道独立门禁）

> **Executor instructions**：本计划有 Stage A、Stage B 两次独立执行/评审。operator 必须点名阶段；Stage A 保持离屏 drop 行为，Stage A 合并并评审后才可做 Stage B。不得新增第二把 turnLocker，不得在 Stage A 提前打开后台 wake。遇到 STOP 立即报告。

## Status

- **Priority**: P1 · **Effort**: XL · **Risk**: HIGH
- **Planned at**: dev `669681ee`，2026-12-16
- **Depends on**: 518（process origin/RunningProcessSessions）+ 521E（同文件迁移完成）。523 可先行回收 Locker entry，但不再是本计划的架构依赖。
- **Worktrees**: `.worktrees/exec-522a-session-execution`、`.worktrees/exec-522b-background-wake`，均从当时 dev tip 创建。

## Why / owner contract

当前空闲会话的离屏 `PeerWakeMsg` 在 `handlePeerWakeNotification` 无条件 drop。目标：

- 后台会话离屏正常唤醒；非后台离屏仍丢弃并记录。
- peer/subagent/process 对齐；同 session 串行且 peer wake FIFO，不同 session 全并发、不设上限。
- 离屏审批/user_interaction 不弹到别的会话；停放后切回可回答并恢复。
- 切回正在离屏运行的会话可看到 Working、Esc 取消正确 run。
- 不用第二把锁制造 Foreground→turnLocker 的交错生命周期。

## Current state / 证据

- 普通 surface：`dispatchSurfaceContent` 在 `pkg/tui/chat_surface.go` 获取 `Env.Foreground.Lock(ctx,sessionID)`，跨 dispatch + 审批循环持有。
- `DispatchPeerTurn` 绕过 Foreground；真正全局串行来自 `dispatchUserTurnContent` 与 `runResumeTurn` 的 `dispatchTurnMu`。
- TUI Core 明确不安装 `WithForegroundLocker`，因为外层锁覆盖审批且 Locker 非重入；不存在计划可依赖的第三把 TUI submit 锁。
- 同步 resume 在同一个 Foreground 持有期间发生，故不能再 Lock；解决方式是拆 outer/locked body，而不是新增独立锁。
- `resumeAfterApproval` 目前在 `runResumeTurn` 之前就 take pending、ClaimResume、SetStatusRunning、clearPending；异步加锁必须移到这些副作用之前。
- 单槽不仅是 4 个 turn 字段：还包括 `tuiTurnInputRT/Queue`、`planReviewCancel`、`skillDraftNotes`。
- `tuiTurnRunID` 特意活到 final delivered-steer drain；Controller Finish/idle 不等于消费者已完成。
- `notifyUIForSession` 当前在生产时过滤，随后进入异步 UI queue；切换会话后仍需在消费时再过滤。
- `activeForeground` 只由主循环的 composer/peer turn 设置；idle Esc 当前不会取消 detached run，因此 Stage B 必须实现 adoption，不能只写期待测试。

## 固定架构：只有 Env.Foreground 一把执行锁

### A1. outer / locked body

- 正常 surface 与 detached wake 都在最外层执行边界调用同一个 `withForegroundExecution(ctx,sessionID,fn)`。
- `dispatchUserTurnContent` 与 `runResumeTurn` 改为要求调用者已持锁的 locked body；删除 `dispatchTurnMu`。
- 正常 surface 锁继续覆盖初始 dispatch + 后续审批循环；同步 resume 直接调用 locked body，不重复 Lock。
- 离屏初始 turn 遇 RAE 时释放执行锁但保留该 session 的 input runtime/queue；resume 完成或取消后才清理。
- 所有锁等待使用会话/TUI 生命周期 context；取消等待时不得落 user row、take approval、ClaimResume 或 SetStatus。

### A2. resume 顺序

将 approve/deny/rejected-stop 三条路径统一成：

1. 通过 actionID 做只读 lookup，得到目标 session/run；不做 take。
2. 已在当前 surface 的同步执行上下文 → 直接使用已持锁路径；否则启动有生命周期的 async resume，先 `Foreground.Lock(ctx,sid)`。
3. 锁成功后重新读取 pending（等待期间可能已被其它路径结算），再执行 take → ClaimResume → SetStatusRunning → clearPending → locked resume body。
4. 任一步失败都按现有 fence 规则恢复/释放；锁失败不产生任何副作用。

删除全局 `surfaceSyncResume atomic.Bool`；同步性由当前 dispatch context 标记决定。`resumeAfterApproval`、denial、rejected-stop 可改内部签名以携带该 context，但 `ClaimResume`、Control.Steer、turn.Submit 公共契约不变。

### A3. per-session 状态与清理

`tuiTurnState` 按 session 持有：

- turn 作用域：`turnBeforeAgent`、`tuiPartialCapture`、`tuiStreamAccum`、`skillDraftNotes`；在本 turn locked body 收尾、释放锁前清理。
- dispatch 作用域：`tuiTurnInputRT/Queue`、`planReviewCancel`；正常 surface 在整个 dispatch+审批结束时、仍在 Foreground 内清理；离屏 RAE 不清理，直到最终 resume/cancel。
- `tuiTurnRunID`：per-session 字段锁保护；在 final drain/background worker 收尾后按 `(sessionID,runID)` compare-and-delete，**禁止 idle-tick 清理**。
- 每次 ensure/discard/tuiFinish 只操作目标 session；旧 turn 的外层 defer 不得 detach 新 turn 已安装的 runtime。

### B1. 有序离屏 wake

- `PeerPrompt.BackgroundWork` 由 subagent report/process exit 置 true；`parkQueuedPeerTurns` 和事件重建保留该字段，process origin 视为 true。
- 离屏通知按 `BackgroundWork || isBackgroundConversation(session)` 决定；后者复用 Controller.LiveRuns、live subagent ParentSessionID、518 `RunningProcessSessions`。退出进程自身 running=false，因此 process/subagent 完成报告依靠 BackgroundWork。
- 同 session 的 detached wake 进入 FIFO pending queue，由单 worker 顺序 drain；不同 session worker 可并行。worker 队列空时退出并删除调度项；入队/退出竞态由同一 mutex 处理。
- 非后台离屏继续 drop+warn；切走时只丢非后台 peerDue，不丢在飞后台 turn。

### B2. UI 与审批归属

- 新 `sessionScopedUIMsg{SessionID,Msg}` 把身份带入队列，在主循环/reducer **消费时**按当时 sessionID 再过滤；生产时过滤可保留作快速路径，但不能作为唯一防线。
- 所有背景可达路径都使用该 wrapper，包括 RunStarted/Ended、StreamReset、错误/denial、tool/skill draft、first-token。FirstTokenMsg 增 SessionID（可由 runID 查询 Controller/RunStore），不能靠当前屏。
- `resolveInlineApproval`、`resolveSubagentApproval`、plan-review resolver 都在获取 `subagentApprovalMu` 前按目标 session 判断；离屏返回原 RAE，不弹屏、不占全局审批锁。
- plan review 的事件归属/取消从 actionID→session 反查，不再用 current/newest pending 决定另一个会话的 owner。
- 离屏 user_interaction/exit/tool gate 停放并持久化；切回 replay 后调用同一 surface approval loop 重新提问，决定后在 Foreground 内 resume。

### B3. 切回 adoption

在 session switch/replay 完成后：

- `Controller.Find(target)` 为 Running：为现有 run 启动附着态 Working/事件 drain，不创建第二个 executor；Esc/Ctrl+C 经 `cancelConversation(target)` → 对应 run。
- Waiting/pending：恢复该 session 的 approval overlay/user_interaction，并在回答后走 A2。
- 已完成：只 replay，不制造 Working。
- adoption 与 worker Finish 竞态必须幂等；不得重复渲染 run-end 或重复恢复审批。

## Scope

Stage A：

- `pkg/tui/chat_surface.go`、`chat_session.go`、`chat_turn.go`、`run.go`、`notify.go`、`skills_versions.go` 及对应测试。
- 为只读 action→session/consumer-time UI/adoption 所必需的现有 pkg/tui 文件；执行前列出精确文件清单，超出现有 TUI 文件族 STOP。
- 不改 peer 投递谓词，不开离屏 wake。

Stage B 额外允许：

- `pkg/process/peers.go`、`peer_inbound.go`、`one_shot.go`、`process_exit.go` 及测试（BackgroundWork/delivery 携带）。
- `pkg/tui/run.go`、`notify.go`、`chat_session.go`、`chat_turn.go`、`chat_surface.go`、`skills_versions.go` 及测试。
- 518 已提供的 process 查询只读调用；不改 518 dispatcher/claim。

两阶段都不改：gateway/web 离屏逻辑、Control.Steer、deliverPrimary 签名、turn.Submit 锁、ClaimResume 契约、reducer 单 activeTurn 公共形状、模型 payload。

## Commands

```bash
export PATH=/usr/local/go/bin:$PATH
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/process ./pkg/run -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/tui -run 'TestTurnLock|TestPerSession|TestPeerWake|TestBackgroundWake|TestTurnInput|TestApproval|TestPlanReview' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
CGO_ENABLED=1 go vet -tags fts5 ./...
gofmt -l cmd pkg third_party plugins
```

真机使用 `run-forebrain` skill + fake provider + 隔离 HOME，禁止真实付费模型。

## Stage A — 单锁与 per-session 状态（离屏仍 drop）

1. **Drift/基线**：518、521E 已落；重定位上述符号，内容 mismatch STOP。跑基线 Commands，记录现有失败。
2. **先写红测**：两会话并发不头阻塞、同会话串行；同步 resume 不死锁；异步锁取消无 take/Claim/Running 副作用；A/B runtime 不串；旧 turn defer 不 detach 新 turn；skill draft 不提前 flush。
3. 实现 outer/locked body、单 Foreground、context 同步标记、三条 resume 的锁前置与 per-session 状态；删除 dispatchTurnMu 和 surfaceSyncResume 全局槽。
4. 实现三组生命周期清理及 runID compare-delete；证明 RAE 排队消息活到最终 resume，plan review 仍可取消，final drain 仍能读原 runID。
5. 跑 focused、全量 pkg/tui、race、architecture。确认离屏 wake 的旧测试仍表现为 drop；Stage A 单独 review/merge。

**Stage A done**：并发/锁取消/生命周期红绿齐全，race 绿，行为除“不同会话可并行”外不变，diff 仅 Stage A scope。

## Stage B — 开启后台 wake、消费时 UI 过滤与 adoption

1. **先写行为红测**：后台离屏唤醒、普通 peer 非后台离屏仍 drop、同 session 两 wake FIFO、不同 session 同时 token stream、离屏 inline/subagent/plan/user_interaction 不弹屏、切回重建、在飞 turn 切回 Working/Esc。
2. 实现 BackgroundWork、谓词、FIFO worker 与切走保留；跑投递红绿。
3. 实现 consumer-time scoped UI、所有背景可达裸发点、三类审批锁前守卫、actionID 的 plan review 归属。
4. 实现 B3 adoption 与 approval recovery；覆盖 adoption 与 Finish 幂等、重复 run-end/approval 防御。
5. **反证**：恢复生产时单点过滤，错屏测试红；resume 在锁前 take，取消测试红；去掉 adoption，Working/Esc 红；去掉 FIFO worker，顺序测试红；恢复全绿。
6. 跑 Commands 与真机：后台进程退出→原会话离屏继续；在屏另一 turn 不冻结；两会话各自审批；切回在飞 turn 可 Working/Esc；离屏关卡切回可回答；普通非后台 peer 仍 drop。保存截图/日志。

## 全计划 Done criteria

- [ ] Stage A、Stage B 分别评审/合并，无一次性巨型 diff。
- [ ] 无 `dispatchTurnMu`、无独立 turnLocker、无全局 surfaceSyncResume；同 session 串行、不同 session 无上限并发。
- [ ] 三条 resume 均在副作用前取得目标 session 锁；锁取消不留下无主 Running。
- [ ] 所有列出的单槽按 session 隔离；runtime 清理覆盖同锁执行；runID 在 final drain 后 compare-delete。
- [ ] consumer-time UI 过滤、三类审批锁前离屏守卫、actionID plan review 归属有确定性测试。
- [ ] 后台 wake FIFO、非后台 drop、切回 Working/Esc、审批/user_interaction 恢复均真机通过。
- [ ] Go/race/vet/gofmt/architecture 全绿，diff 仅登记 scope，截图/日志齐全。

## STOP conditions

- 需要第二把 turn 锁、engine submit 新锁或修改 Control.Steer/ClaimResume 才能成立。
- 发现新的共享单槽但无法纳入明确 session/turn 生命周期；不得继续碰运气。
- 锁序出现反向嵌套、同步 resume 重入、Close 无限等待。
- 离屏审批/adoption 只能写成验收而找不到现有 surface loop 的接入点。
- 与 521/518 同文件内容漂移，或需要修改 gateway/web 离屏行为。

## Maintenance

- Locker refs=0 只回收锁 entry，不驱动 turn/input/review 状态清理。
- 将来新增背景 UI 消息必须携带 session 并经过 consumer-time filter；新增 resume 变体必须复用 A2。
- 新后台事件只扩充既有 FIFO worker/BackgroundWork，不另起 goroutine 抢锁。
- reviewer 重点：同会话审批窗口、离屏 RAE 的 queue 存活、final drain 的 runID、adoption 与 Finish 竞态。
