# Plan 486: 停止一个停在审批门上的会话，要把它真正结束掉

> **Executor instructions**: 按步骤执行，每步的 `Verify` 命令跑过、结果与期望一致才进入下一步。命中「STOP 条件」就停下汇报，不要临场发挥。完成后更新 `plans/README.md` 里本计划的状态行——除非派发你的 reviewer 说明由他维护索引。
>
> **Drift check（先跑）**：`git ls-files --error-unmatch pkg/run/controller.go pkg/tui/chat_session.go pkg/tui/chat_turn.go pkg/process/peer_inbound.go pkg/state/runrt.go` 成功后，跑 `git diff --stat 10a49b81 -- <上述文件>` 与 `git status --porcelain -- <上述文件>`。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func (s \*ChatSession) cancelConversation(sessionID string, scoped bool) bool {' pkg/tui/chat_session.go   # 期望 1
> grep -c 'cancelled = ctl.Cancel(runID, context.Canceled)' pkg/tui/chat_session.go                            # 期望 1
> grep -c 'func (s \*ChatSession) abortPendingApproval(sessionID, actionID string) bool {' pkg/tui/chat_turn.go  # 期望 1
> grep -c 'func (in \*peerInbox) stopPrimary(ctx context.Context, a peerArrival, sessionID string) {' pkg/process/peer_inbound.go   # 期望 1
> grep -c 'in.svc.env.Control.Cancel(runID, context.Canceled)' pkg/process/peer_inbound.go                      # 期望 1
> grep -c 'func (c \*Controller) Cancel(runID string, cause error) bool {' pkg/run/controller.go                 # 期望 1
> grep -c 'func (s \*RunStore) ClearWait(ctx context.Context, runID string) error {' pkg/state/runrt.go          # 期望 1
> test ! -e pkg/run/abandon.go && echo absent   # 期望打印 absent：文件还不存在
> ```
>
> **工作树里已有一批不属于本计划的未提交改动**（以你**开始前**跑出的 `git status --porcelain` 为基线；2026-12-11 实测至少包括：`pkg/tui/notify.go`、`pkg/tui/reducer.go`、`pkg/tui/run.go`、`pkg/tui/run_test.go`、`pkg/tui/setup.go`、`pkg/tui/setup_test.go`——finding #3 的 `AgentRosterRow.fromReducer` 修复跨这几个文件；`pkg/state/schema_migrations.go` 与其测试；`pkg/architecture/cache_test.go` 与 `pkg/architecture/testdata/sqlite_sql_snapshot.json`；另有 Scope 之外的改动与未跟踪文件，例如 `plans/476-487`、`pkg/llm/input_modalities.go`）。它们都**不是**本计划的范围：**不要还原、不要 `git checkout`/`git stash`/`git restore`、不要提交、不要 `git add -A`**。`git status` 看见它们**不是** STOP。结束时的判定方式是「与基线对照」而不是「与一份固定文件清单对照」：除了本计划 Scope 列出的文件（新建为 `??`、修改为 ` M`），其余条目必须与基线**逐条相同**。

## Status

- **Verdict**: DONE（2026-12-12 `execute` ＋ 评审 **APPROVE**；worktree `.worktrees/486-parked-stop-finalizes`／同名分支，BASE `10a49b81`，提交 `dcdc6bff`＋`c36b0175`＋`2e7d95c8`；**已按 owner 指示 ff-only 落 dev `10a49b81..f82b310b`（随 487 分支一并带入，未 push）**）
- **Priority**: P1（它让一个后台会话**永久卡死在 Finishing**，且下一次 `Submit` 会再次停在同一个门上；`LiveRuns` 永远列着它，`/peers` 的「停止」实际什么也没结束，peer 还会回一条「已停止」的回执）
- **Effort**: M（`pkg/run` 一个约 50 行的共享方法 + `pkg/tui` 的取消分支 + `pkg/process` 的停止分支 + 三处测试）
- **Risk**: MED（改了「停止」在**停驻态**下的语义；运行态的取消路径不动，签名与既有调用点不变）
- **Depends on**: 无（与 plan 476–485 不同文件；与 plan 487 共享 `pkg/tui/chat_session.go` 与 `pkg/process/peer_inbound.go`，**不得与 487 并行**，建议 486 → 487；若 487 先落地，动手前重跑本计划 drift check）
- **Category**: bug（run/tui/process 生命周期）
- **Planned at**: commit `10a49b81`（dev），2026-12-11，源码零改动。下文行号均指该提交。

## Why this matters

一个回合撞到工具审批门时，`turn.Submit` 返回 `TurnWaitingApproval`，控制器条目停在 `Waiting`，**执行器已经退出**——没有谁会在之后把这个条目推进到结束。今天所有「停止」入口（TUI `/peers` 的停止、peer 的 stop 帧、以及 `CancelActiveRun`）都只调 `Controller.Cancel`：它把相位翻到 `Finishing` 就返回，既不清 durable wait、不置 `cancelled`、不调 `Finish` 释放会话槽，也没有任何执行器来替它收尾。

后果是三重的、都是用户可见的：

1. **永久卡死**：条目停在 `Finishing`，`LiveRuns()` 永远把它列出来；`/peers` 面板和 peer 记录永远显示这个会话「还在工作」。
2. **停止是假的**：peer 收到 stop 帧、回执 `StatusDelivered`，但对端什么都没停；用户以为停了，额度还在等一个永远不会回来的续跑。
3. **再次停驻**：durable wait 行还在，下一次 `Submit` 走到同一道闸，再次返回 `TurnWaitingApproval`，继续停在 `Waiting`。

正确语义其实已经存在——审批卡的取消按钮走 `ChatSession.abortPendingApproval`：它会 `Cancel` → 收尾 durable run（`ClearWait`、`SetStatus(cancelled)`、`CancelRunningDescendants`）→ `tuiFinish`/`Finish` → 发 `turn_cancelled` → 清内存审批槽 → 给**屏幕上的**会话发 `StreamResetMsg`/`RunEndedMsg` 关掉回合。本计划把这套语义抽成不依赖屏幕的共享方法，让 TUI 的后台停止与 peer 停止都落到同一份 durable 收尾上。

## Current state（逐行核实过）

### 1) 停驻的回合没有执行器

`pkg/run/supervisor.go:64-86` 的 `settleRunError`：`RequiresActionError` ⇒ `suspendRun` ⇒ `Control.WaitApproval(runID)`，把相位从 `Running` 推到 `Waiting`，然后返回。函数返回后**没有 goroutine 留下**。

`pkg/run/controller.go:641-662` 的 `Cancel` 只做两件事：相位 `Waiting|Running → Finishing`，并触发 `state.stop`/`state.cancel`（指向一个早已返回的执行器）。它不 `Finish`、不碰 durable run。

`pkg/run/controller.go:694-728` 的 `Finish` 才是「删条目、释放会话槽（`locked` 的 `Begin` 路径）」。

`pkg/run/controller.go:491-503` 的 `LiveRuns` 把 `Finishing` 也列出来。`pkg/tui/chat_session.go:1892-1933` 的 `BackgroundConversations` 与 `pkg/process/peers.go:1246-1262` 的 `backgroundSessions` 都按 `LiveRuns` 过滤 `Kind == RunKindPrimary`，所以卡死的条目一直出现在面板与记录里。

### 2) 两个停止入口都只调 `Cancel`

TUI `/peers` 的停止（`pkg/tui/commands.go:3000-3013`）：

```go
func (c *commandController) stopBackgroundConversation(bg BackgroundConversation) {
	if c == nil || c.session == nil {
		return
	}
	if canceler, ok := c.session.(sessionRunCanceler); ok {
		canceler.CancelSessionRun(bg.SessionID)
	}
	for _, sub := range bg.Subagents {
		c.session.CancelSubagent(SubagentControlQuery{TaskID: sub.TaskID, RunID: sub.RunID})
	}
}
```

`CancelSessionRun` → `cancelConversation(sid, true)` → `pkg/tui/chat_session.go:1679-1733`，摘录关键段：

```go
	s.tuiRunMu.Unlock()
	cancelled := false
	if runID != "" {
		cancelled = ctl.Cancel(runID, context.Canceled)
	}
	if reviewCancel != nil {
		reviewCancel()
		cancelled = true
	}
	for _, cancel := range shellCancels {
		cancel()
		cancelled = true
	}
	return cancelled
```

peer 的停止（`pkg/process/peer_inbound.go:848-868`）：

```go
func (in *peerInbox) stopPrimary(ctx context.Context, a peerArrival, sessionID string) {
	if in.batchSession(ctx, sessionID) { ... }
	if in.svc.env == nil || in.svc.env.Control == nil { ... }
	runID, ok := in.primaryRunFor(sessionID)
	if !ok {
		in.refuse(ctx, a, peerStopNotRunning)
		return
	}
	if !in.svc.env.Control.Cancel(runID, context.Canceled) {
		in.refuse(ctx, a, peerStopNotRunning)
		return
	}
	in.answerStop(ctx, a)
	slog.Debug("peer stopped a conversation", "session_id", sessionID, "run_id", runID, "from", a.Frame.From)
}
```

### 3) 正确语义所在的 `abortPendingApproval`

`pkg/tui/chat_turn.go:1418-1540`（只给屏幕上的审批卡用）。它做对了这些：`CollectRunDeliverables` → `controller.Cancel` → `tuiFinish`（主代理路径）→ `ClearWait` → `SetStatus(cancelled)` → 发 `turn_cancelled` → `CancelRunningDescendants` → `turn.AnswerAbandonedToolCalls` → `clearPendingApproval` → `StreamResetMsg` + `RunEndedMsg{ClosesTurn:true}`。

**不能把它整段复用到后台会话**：它对非子代理路径无条件 `s.tuiFinish(runID)`（会 `Detach` 掉这个 surface **唯一**的 `tuiTurnInputRT`/`tuiTurnInputQueue`），并 `notifyUI(StreamResetMsg{})`/`RunEndedMsg`（会把屏幕上**另一个**会话的流与回合关掉）。后台会话不在屏幕上，这两件事都不该发生。

### 4) 共享的 durable 收尾（要新增的部分）

`pkg/run` 已经 import `pkg/state`（`pkg/run/supervisor.go:15`），所以新增一个方法没有 import 环。`pkg/tui` 与 `pkg/process` 都已 import `pkg/run`。需要的 store API 都在 `pkg/state/runrt.go`：

- `ClearWait(ctx, runID) error`（`:1538-1544`）
- `SetStatus(ctx, runID, state.RunStatusCancelled)`（`:1577` 起；常量 `RunStatusCancelled` 在 `:86`）
- `CancelRunningDescendants(ctx, parentRunID) error`（`:904-906`）
- `GetWaitForRun(ctx, runID) (*Wait, error)`（`:1546-1565`）
- `GetRun(ctx, id) (*Run, error)`（`:922`）

`Controller.Get(runID)` 返回的 `*RunState` 的 `phase` 字段未导出，跨包读不到；用 `Controller.LiveRuns()`（`pkg/run/controller.go:481-503`，无锁快照、按 RunID 排序）取相位。

### 5) peer 侧已有一条现成的事件漏斗

`pkg/process/peers.go:62-86` 的 `PeerSurface.Publish func(ctx, sessionID, runID, typ string, payload any) error` 就是「surface 的 run-event 漏斗」，TUI 在 `pkg/tui/notify.go:1804-1809` 把它接到 `s.publishPeerRunEvent`（`pkg/tui/notify.go:2474-2482` → `publishTUIRunEvent`：落库 `AppendSessionEventOnce`，且对非当前会话不画屏）。peer 可以复用它写 `turn_cancelled`，不要另造落库代码。

### 6) 停驻记录被 peer 清掉后，TUI 的内存审批槽会让 run「复活」

peer 停止**同一个进程里的**后台会话时，durable wait 被清空、控制器条目被 `Finish`，但 TUI 的 `approvalPending[key]`（`pkg/tui/chat_turn.go:78-91`）还在。用户之后切到那个会话时，`PendingApproval()` 仍会从内存槽里画出一张审批卡；点「批准」会走 `takePendingApprovalForAction`（`pkg/tui/chat_turn.go:245-269`），它容忍 `GetWaitForRun` 返回 `nil`（注释说明：内存记录可能早于 durable wait），于是把记录交回去；续跑路径再 `ClaimResume`，而 `pkg/run/controller.go:601-616` 对**缺失的条目**会重建一个 `Running` 状态——于是一个已 `cancelled` 的 run 被复活、把停驻的调用真的执行掉。

因此收尾还必须加一道最小护栏：**durable run 已经是终态（`done`/`failed`/`cancelled`）的审批记录不可续跑**，在 `takePendingApprovalForAction` 里丢弃它。这不改变「内存记录早于 wait 行」的合法竞态（那时 run 仍是 `running`/`waiting_action`）。

## 你需要的命令

每个 shell 先导出（macOS 本机实测必需，缺 pdfium 的包会 `Library not loaded`）：

```bash
export PATH=/usr/local/go/bin:$PATH
export CGO_ENABLED=1
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/darwin_arm64"
export CGO_CFLAGS="-I$PWD/third_party/pdfium/darwin_arm64/include"
export CGO_LDFLAGS="-L$PWD/third_party/pdfium/darwin_arm64/lib -lpdfium -Wl,-rpath,$PWD/third_party/pdfium/darwin_arm64/lib"
```

| 目的 | 命令 | 成功时 |
|---|---|---|
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/run ./pkg/tui ./pkg/process` | exit 0，无输出 |
| 定点测试 | `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/process -count=1` | `ok`（`pkg/tui` 约 230s，属正常） |
| 架构守卫 | `go test -tags fts5 ./pkg/architecture -count=1` | **无新增失败名**（见下） |

**架构守卫的读法**：`pkg/architecture` 的基线**以你动手前的一次实测为准**——先跑 `go test -tags fts5 ./pkg/architecture -count=1`，把输出里每个 `--- FAIL: <TestName>` 的名字记成一个集合（**可能是空集**：2026-12-11 本机在工作区的既有改动下实跑就是 `ok`，不要再把任何两条红当成固定基线）。改完再跑一次，**两个集合必须逐名相同（允许都为空）**。本计划不新增 SQL、不改快照，也不该新增失败；新增文件与 import 仍要满足「标准库在前、空行、模块路径在后」。**注意**：旧 README 引用的「每包生产文件上限 34」守卫在 `10a49b81` 上已不存在，不要再拿它当闸门；现存的相关规则是 `TestFileNamesHaveAtMostTwoUnderscores`（文件名 ≤2 个下划线）与 `TestTestFilesCorrespondToProductionFiles`（每个 `X_test.go` 必须紧邻同名 `X.go`，所以新建的 `abandon.go`/`abandon_test.go` 必须同名相邻）。

## Scope

**In scope**（只改这些）：

- `pkg/run/abandon.go`（新建）+ `pkg/run/abandon_test.go`（新建，与前者同名）
- `pkg/tui/chat_session.go`（`cancelConversation` 加停驻分支 + 两个小 helper）
- `pkg/tui/chat_turn.go`（新增 `abandonParkedConversation`；给 `takePendingApprovalForAction` 加终态护栏）
- `pkg/tui/chat_session_test.go`、`pkg/tui/chat_turn_test.go`（测试）
- `pkg/process/peer_inbound.go`（`stopPrimary` 改走共享方法 + `publishStopped`）
- `pkg/process/peer_inbound_test.go`（测试）
- `plans/README.md`（状态行）

**Out of scope**（看起来相关，不许动）：

- `pkg/tui/notify.go` 的未提交 `AgentRosterRow.fromReducer` 改动（别人的 finding #3 修复）。
- `abortPendingApproval` 的既有语义与文案（本计划只*调用*它，不改它；它内部的 `"turn_cancelled"` 字面量也不顺手替换）。
- `pkg/run/controller.go` 的 `Cancel`/`Finish`/`ClaimResume` 语义（只调用）。
- `BackgroundConversations` / `backgroundSessions` 的过滤逻辑（那是 plan 487 的范围）。
- web/gateway 的前端与服务端点（无 UI 改动）。
- `pkg/state` 的 SQL/迁移（不新增 SQL，不改快照）。

## Git workflow

- 分支：沿用本仓惯例 `advisor/486-parked-stop-finalizes`（或沿用当前执行分支），**不要自行 push/开 PR**，除非 owner 指示。
- 提交按步骤或按逻辑单元，message 风格对齐近期 `git log`（如 `fix(turn): …`、`fix(run): …`）。
- 单文件 `git add`，不要 `git add -A`。

## Steps

### Step 1: 新增共享的停驻收尾 `run.AbandonParkedRun`

新建 `pkg/run/abandon.go`（package `run`）：

```go
package run

import (
	"context"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// AbandonParkedRun ends a run parked on its approval gate. A parked run has no
// executor: the turn that raised the gate returned at it, so a Cancel is the
// last thing that ever touches the controller entry. Cancel alone would leave
// the run in Finishing forever - LiveRuns would keep naming it, the peer
// record would keep calling the conversation busy, and the next Submit would
// park again on the wait row that was never cleared.
//
// It reports false when runID is unknown or not parked: a running turn keeps
// its ordinary Cancel path, because its executor is still there to settle it.
// The run is finished before returning, releasing its session slot.
func AbandonParkedRun(ctx context.Context, ctl *Controller, runs *state.RunStore, runID string) bool {
	if ctl == nil {
		return false
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return false
	}
	phase := Finished
	found := false
	for _, live := range ctl.LiveRuns() {
		if live.RunID != runID {
			continue
		}
		phase, found = live.Phase, true
		break
	}
	if !found || phase != Waiting {
		return false
	}
	if !ctl.Cancel(runID, context.Canceled) {
		return false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if runs != nil {
		_ = runs.ClearWait(ctx, runID)
		_ = runs.SetStatus(ctx, runID, state.RunStatusCancelled)
		_ = runs.CancelRunningDescendants(ctx, runID)
	}
	ctl.Finish(runID)
	return true
}
```

**Verify**: `gofmt -l pkg/run/abandon.go` → 无输出；`go build -tags fts5 ./pkg/run` → exit 0。

### Step 2: `pkg/run/abandon_test.go` 覆盖四个判据

照 `pkg/state/action_service_test.go:1231`（`TestCancelRunningDescendantsTraversesTheWholeRunTree`）的建库方式：`state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))` 拿 `*sql.DB`，再 `&state.RunStore{DB: db}`。**建库后必须先 `state.NewSessionStore(db, "main").Ensure(ctx, "conv-x", "conv-x")`**（`RunStore` 里已有同名 helper 的写法见 `pkg/state/runrt_test.go:298` 的 `ensureSessionsForRuns`）：`fb_runs.session_id` 是 `REFERENCES fb_sessions(id)` 的外键，连接开了 `_foreign_keys=1`，会话行不存在时 `CreateRun` 会直接报错。四个用例，函数名统一以 `TestAbandonParkedRun` 开头（Step 的 `-run` 正则靠这个匹配）：

1. `TestAbandonParkedRunFinishesAParkedRun`：`runs.CreateRun(ctx, "conv-x", "hi")` 拿到 `parked.ID`；`ctl.Begin(ctx, parked.ID, "conv-x")`（**两个返回值**：`(*RunState, error)`，不是 `LiveRun`）；`ctl.WaitApproval(parked.ID)` 返回 `true`；`runs.SetWaitingAction(ctx, parked.ID, state.Wait{RunID: parked.ID, ActionID: "act-1"})`。调 `AbandonParkedRun(ctx, ctl, runs, parked.ID)` → 返回 `true`；`ctl.Get(parked.ID)` 第二个返回值为 `false`；`runs.GetWaitForRun(ctx, parked.ID)` 返回 `nil`；`runs.GetRun(ctx, parked.ID).Status == state.RunStatusCancelled`；会话槽已释放——用 `ctl.Begin(ctx, "another", "conv-x")` 成功来证明（同一个 `conv-x` 的第二条 run 能拿到槽，说明前一条 `Finish` 过）。
2. `TestAbandonParkedRunLeavesARunningRun`：只 `Begin`（相位 `Running`），`AbandonParkedRun` 返回 `false`，`ctl.Get(parked.ID)` 仍在。
3. `TestAbandonParkedRunRefusesAnUnknownRun`：`AbandonParkedRun(ctx, ctl, runs, "no-such-run")` 返回 `false`。
4. `TestAbandonParkedRunCancelsItsDescendants`：停驻的父 run 照用例 1 建好；子 run 用 `runs.CreateSubagentRun(ctx, parked.ID, "conv-x", "child")`（`pkg/state/runrt.go:862`；**`CreateRun` 没有 parent 参数**，不要拿它硬凑 `ParentRunID`）；再 `AbandonParkedRun` 后 `runs.GetRun(ctx, child.ID).Status == state.RunStatusCancelled`（`CancelRunningDescendants` 只改 `running`/`waiting_action` 的后代，子 run 建出来就是 `running`）。

**Verify**: `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/run -run 'TestAbandonParkedRun' -count=1 -v` → 四个用例全部 `PASS`。

### Step 3: TUI 在停驻态改走收尾路径

在 `pkg/tui/chat_session.go` 的 `cancelConversation`（`:1679-1733`）里，把 **`:1719-1723` 这 5 行**——即从 `s.tuiRunMu.Unlock()` 开始，到 `if runID != "" { cancelled = ctl.Cancel(runID, context.Canceled) }` 的闭合 `}` 为止——**整段替换**为下面这块。新块**自身以 `s.tuiRunMu.Unlock()` 开头**：不要保留旧的 `Unlock` 行后在其后追加，否则同一个互斥锁会被解锁两次（能编译，运行时 panic）。`:1724-1731` 的 `reviewCancel` 与 `shellCancels` 两段原样保留在后面。

```go
	s.tuiRunMu.Unlock()
	cancelled := false
	if runID != "" {
		// The durable close-out, transcript repair and event all need the
		// conversation the run belongs to. An unscoped cancel names none.
		conv := sessionID
		p := s.parkedApprovalForRun(sessionID, runID)
		if p != nil && strings.TrimSpace(p.SessionID) != "" {
			conv = strings.TrimSpace(p.SessionID)
		} else if conv == "" {
			conv = runSessionFor(ctl, runID)
		}
		viewed := !scoped || sessionID == s.currentSessionID()
		if parkedPhase(ctl, runID) == run.Waiting {
			// A parked run has no executor: cancelling only the controller entry
			// would leave it Finishing forever while its durable wait re-parks the
			// conversation's next turn. Settle it through the parked path.
			if viewed && p != nil {
				cancelled = s.abortPendingApproval(conv, p.ActionID)
			} else {
				cancelled = s.abandonParkedConversation(conv, runID, p, viewed)
			}
			if !cancelled {
				// The gate was answered between the phase check and the settle,
				// so the run is no longer parked and its executor is back: the
				// ordinary cancel is what is left.
				cancelled = ctl.Cancel(runID, context.Canceled)
			}
		} else {
			cancelled = ctl.Cancel(runID, context.Canceled)
		}
	}
```

在 `pkg/tui/chat_session.go` 里、`cancelConversation` 附近新增两个 package-level helper 和一个方法（都只用 `LiveRuns` 快照，不新增控制器 API）：

```go
// parkedPhase is runID's live phase, or Finished when the controller no longer
// holds it.
func parkedPhase(ctl *run.Controller, runID string) run.Phase {
	if ctl == nil {
		return run.Finished
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID == runID {
			return live.Phase
		}
	}
	return run.Finished
}

// runSessionFor is the conversation a live run belongs to, or "" when the
// controller no longer holds it. An unscoped cancel has no conversation to
// name; the run's durable close-out and transcript repair still need one.
func runSessionFor(ctl *run.Controller, runID string) string {
	if ctl == nil {
		return ""
	}
	for _, live := range ctl.LiveRuns() {
		if live.RunID == runID {
			return strings.TrimSpace(live.SessionID)
		}
	}
	return ""
}

// parkedApprovalForRun is the in-memory approval record for a run. The slot is
// per conversation; with no conversation named the surface runs one, so the
// last parked gate is that conversation's.
func (s *ChatSession) parkedApprovalForRun(sessionID, runID string) *chatApprovalResume {
	var p *chatApprovalResume
	if strings.TrimSpace(sessionID) != "" {
		p = s.pendingApprovalFor(sessionID)
	} else {
		p = s.newestPendingApproval()
	}
	if p == nil || strings.TrimSpace(p.RunID) != strings.TrimSpace(runID) {
		return nil
	}
	return p
}
```

在 `pkg/tui/chat_turn.go`、`abortPendingApproval` 之后新增：

```go
// abandonParkedConversation finalizes a parked run when the gate's own abort
// path is not the one to use: a background conversation (the surface's single
// turn runtime and the view it paints belong to the conversation on screen,
// not to it) or a gate rebuilt without an in-memory record. It settles the
// durable run the same way, but draws no stream reset or run-end into whatever
// conversation the surface shows.
func (s *ChatSession) abandonParkedConversation(sessionID, runID string, p *chatApprovalResume, viewed bool) bool {
	ctl := s.tuiController()
	if !run.AbandonParkedRun(context.Background(), ctl, s.runSvc(), runID) {
		return false
	}
	ctx := context.Background()
	if s.Core != nil {
		s.Core.CollectRunDeliverables(ctx, sessionID, runID)
	}
	if store := s.sessStore(); store != nil {
		turn.AnswerAbandonedToolCalls(ctx, store, sessionID, cliResultModel(s, sessionID))
		if p != nil && !p.TurnStartedAt.IsZero() {
			end := completeTurn(p.TurnStartedAt)
			_ = store.StampRunTiming(ctx, runID, state.RunTiming{StartedAt: end.StartedAt, FinishedAt: end.FinishedAt, Worked: end.Duration})
		}
	}
	_ = s.publishTUIRunEvent(ctx, sessionID, runID, event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"})
	s.clearPendingApproval(sessionID)
	if viewed {
		// Nothing else ends this turn: the parked dispatch suppressed its own
		// run-end so the resume could close it, and the resume never comes.
		s.notifyUI(StreamResetMsg{})
		s.notifyUI(RunEndedMsg{RunID: runID, ClosesTurn: true})
	}
	return true
}
```

**注意**：`RunEndedMsg` 在这里不带 `WorkedDuration`/token 计数——reducer 仍持有停驻 run 的开始时间，`0` 会被它当成「没有时长」而不是「立即结束」；这与 `abortPendingApproval` 里 `!cancelledActive` 分支的处理一致。

**Verify**: `gofmt -l pkg/tui/chat_session.go pkg/tui/chat_turn.go` → 无输出；`go build -tags fts5 ./pkg/tui` → exit 0。

### Step 4: 给续跑加终态护栏

在 `pkg/tui/chat_turn.go` 的 `takePendingApprovalForAction`（`:245-269`）里，`wait, waitErr := runs.GetWaitForRun(...)` 的 `waitErr != nil` 分支之后、`if wait != nil && ...` 之前插入：

```go
			if wait == nil {
				// The wait row is gone. If the run itself already reached a
				// terminal status, the gate was closed elsewhere (a peer stop, a
				// cancel) and this in-memory record is stale: resuming it would
				// restore a controller entry for a cancelled run and execute the
				// parked call after the fact.
				if rn, runErr := runs.GetRun(context.Background(), p.RunID); runErr == nil && rn != nil && terminalRunStatus(rn.Status) {
					return nil
				}
			}
```

并在同一文件加一个小 helper：

```go
func terminalRunStatus(status state.RunStatus) bool {
	switch status {
	case state.RunStatusDone, state.RunStatusFailed, state.RunStatusCancelled:
		return true
	}
	return false
}
```

（`state` 已在 `pkg/tui/chat_turn.go` 的 import 里。）**不要**把 `waiting_action`/`running` 算作终态——那会破坏「内存记录早于 wait 行」的合法竞态与重启恢复。

**Verify**: `go build -tags fts5 ./pkg/tui` → exit 0。

### Step 5: peer 停止改走共享方法并写 `turn_cancelled`

**只替换 `pkg/process/peer_inbound.go:857-868`**（从 `runID, ok := in.primaryRunFor(sessionID)` 到 `stopPrimary` 结尾的 `}`）；`:849-855` 的两道门——`in.batchSession(ctx, sessionID)` 与 `in.svc.env == nil || in.svc.env.Control == nil`——**逐字保留在原位**，不要因为「后面会重写」就删掉：前者是 `TestPeerStopRefusesABatchConversation` 的唯一依据，后者挡住 nil 解引用。替换后的函数体应长这样（前面的两道门原样在上）：

```go
	runID, ok := in.primaryRunFor(sessionID)
	if !ok {
		in.refuse(ctx, a, peerStopNotRunning)
		return
	}
	var runs *state.RunStore
	if d := in.svc.env.deps(); d != nil {
		runs = d.RunRT
	}
	if run.AbandonParkedRun(ctx, in.svc.env.Control, runs, runID) {
		// A parked run has no executor of its own to record its end, so this
		// surface writes the fact the TUI would have written.
		in.publishStopped(ctx, sessionID, runID)
		in.answerStop(ctx, a)
		slog.Debug("peer stopped a parked conversation", "session_id", sessionID, "run_id", runID, "from", a.Frame.From)
		return
	}
	if !in.svc.env.Control.Cancel(runID, context.Canceled) {
		in.refuse(ctx, a, peerStopNotRunning)
		return
	}
	in.answerStop(ctx, a)
	slog.Debug("peer stopped a conversation", "session_id", sessionID, "run_id", runID, "from", a.Frame.From)
}
```

在同文件新增：

```go
// publishStopped records a parked run's cancellation in its conversation's log.
// The surface's run-event funnel is the writer the TUI itself uses; a process
// with no funnel falls back to the run store so the fact is not lost.
func (in *peerInbox) publishStopped(ctx context.Context, sessionID, runID string) {
	payload := event.TurnCancelledPayload{Message: "stopped by a peer"}
	if in.svc.surface.Publish != nil {
		_ = in.svc.surface.Publish(ctx, sessionID, runID, event.RunEventTurnCancelled, payload)
		return
	}
	var runs *state.RunStore
	if d := in.svc.env.deps(); d != nil {
		runs = d.RunRT
	}
	if runs == nil {
		return
	}
	evt := event.NewRunEvent("", runID, sessionID, event.RunEventTurnCancelled, payload, time.Now())
	_, _, _ = runs.AppendSessionEventOnce(ctx, state.SessionEvent{
		ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID,
		Type: evt.Type, Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
	})
}
```

（`event`、`state`、`json`、`time` 都已在 `peer_inbound.go` 的 import 里。）

**已知且接受的限制**：peer 停止**同进程**的后台会话后，TUI 的内存审批槽可能仍让那个会话在切过去时显示一张卡；点它会因为 Step 4 的护栏被丢弃、什么都不会执行（不会复活 run）。彻底把卡从视图隐去需要在 `PeerSurface` 上新增回调让 TUI 清槽，本期不做，作为维护备注登记。

**Verify**: `gofmt -l pkg/process/peer_inbound.go` → 无输出；`go build -tags fts5 ./pkg/process` → exit 0。

### Step 6: 测试

**`pkg/tui/chat_session_test.go`**（照 `TestBackgroundConversationsListsTheConversationsLeftBehind`（约 `:34426`）与 `sessionEnv`（约 `:30598`）的写法；`sessionEnv{Home, SessStore, RunSvc}.session()` 会把 `RunSvc` 接到 `Deps.RunRT`）：

- `TestCancelSessionRunFinalizesAParkedBackgroundConversation`：
  - `state.OpenStateForTest` + `state.NewSessionStore`，`Ensure(ctx, "conv-a", ...)`、`Ensure(ctx, "conv-cur", ...)`。
  - `runs := &state.RunStore{DB: db}`；`run, _ := runs.CreateRun(ctx, "conv-a", "do it")`；`runs.SetWaitingAction(ctx, run.ID, state.Wait{ActionID: "act-1"})`。
  - `cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()`；`cs.SetViewingSession("conv-cur")`。
  - `ctl := cs.tuiController()`；`ctl.Track(run.ID, "conv-a", func() {})`；`ctl.WaitApproval(run.ID)`。
  - `cs.CancelSessionRun("conv-a")` 返回 `true`；随后 `ctl.Get(run.ID)` 不存在；`runs.GetWaitForRun(ctx, run.ID)` 为 `nil`；`runs.GetRun(ctx, run.ID).Status == state.RunStatusCancelled`。
- `TestCancelActiveRunAbortsTheGateOnScreen`：用 `setPendingApproval` 放一条与 run 匹配的记录（`RunID` 一致），`SetViewingSession("conv-a")`，`ctl.Track` + `WaitApproval`，`CancelActiveRun()` 后记录被清、条目不存在。（此用例证明屏幕上仍走 `abortPendingApproval`。）
- `TestAStaleGateCannotResumeATerminalRun`（放 `chat_turn_test.go` 更贴切）：直接放一条内存记录、durable run 置 `cancelled` 且无 wait 行，调 `takePendingApprovalForAction(actionID)` 返回 `nil`，且控制器里没有被重建的条目。

**`pkg/process/peer_inbound_test.go`**（照 `TestPeerStopEndsTheConversationItNames`（`:1499-1524`）+ `startPeerTestService`（`:191-221`））：

- `TestPeerStopFinalizesAParkedConversation`（**一个新用例**；其余同文件拒绝用例作为回归）：
  - `view := &peerTestView{}`；`svc := startPeerTestService(t, "tui", "cli-park-1", view, configure)`。
  - `configure` 里：`store := openPeerSessions(t, env)`（既有 helper，`:396`，会建库、设 `env.SQL` 与 `env.deps().SessionStore`）；`runs := &state.RunStore{DB: store.DB()}`；`env.deps().RunRT = runs`；**先建会话行** `store.Ensure(context.Background(), "cli-park-1", "cli-park-1")`（`fb_runs.session_id` 外键；`openPeerSessions` 只建库不建会话）；再 `parked, err := runs.CreateRun(context.Background(), "cli-park-1", "hi")`（**变量名不要叫 `run`**，会遮蔽 `run` 包）；`env.Control.Begin(context.Background(), parked.ID, "cli-park-1")`；`env.Control.WaitApproval(parked.ID)`；`runs.SetWaitingAction(context.Background(), parked.ID, state.Wait{RunID: parked.ID, ActionID: "act-1"})`。
  - 发 `stopFrame("cli-park-1")` → 回执 `StatusDelivered`；`env.Control.Get(parked.ID)` 不存在；`runs.GetWaitForRun(context.Background(), parked.ID)` 为 `nil`；`runs.GetRun(...)` 的 `Status == state.RunStatusCancelled`。
- 既有回归必须仍绿：`TestPeerStopRefusesABatchConversation`（`:1665`，`stopPrimary` 的 `batchSession` 门）、`TestPeerStopRefusesAConversationThatIsNotRunning`、`TestPeerStopRefusesAWorkerSession`、`TestPeerStopEndsTheConversationItNames`（运行态路径不变）。

**Verify**: `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/run ./pkg/process -count=1` → `ok`；再跑 `pkg/tui` 里上述三个用例：`go test -tags fts5 ./pkg/tui -run 'TestCancelSessionRunFinalizesAParkedBackgroundConversation|TestCancelActiveRunAbortsTheGateOnScreen|TestAStaleGateCannotResumeATerminalRun' -count=1 -v` → 全 PASS。

### Step 7: 完整门禁

- `gofmt -l cmd pkg third_party plugins` → 空。
- `go vet -tags fts5 ./pkg/run ./pkg/tui ./pkg/process` → 静默。
- `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/process -count=1` → 三包 `ok`。
- `go test -tags fts5 ./pkg/architecture -count=1` → `--- FAIL:` 名称集合与**你动手前实测的集合**逐名相同（允许两边都为空；不要假设有一组固定的红）。
- `git status --porcelain` → 与动手前的基线逐条对照：新增条目只允许是本计划 Scope 列出的文件，其余必须与基线相同。

## Test plan

- 新增 `pkg/run/abandon_test.go`：停驻结束 / 运行中不动 / 未知返回 false / 后代随父取消。
- 新增 TUI 三例（见 Step 6）：后台停驻被结束；屏幕停驻仍走卡取消；终态 run 的旧记录不可续跑。
- 新增 peer 一例：停驻会话被结束（durable wait 清、状态 cancelled、回执 Delivered）；既有批次/运行态/工作会话拒绝用例作为回归保持绿。
- 结构范式：`TestPeerStopEndsTheConversationItNames`（peer）、`TestBackgroundConversationsListsTheConversationsLeftBehind`（TUI）。

## Done criteria

全部成立才算完成：

- [ ] `test -e pkg/run/abandon.go` 为真（drift check 时它是假），且 `test -e pkg/run/abandon_test.go` 为真、与前者同名前缀。
- [ ] `grep -c 'func AbandonParkedRun(ctx context.Context, ctl \*Controller, runs \*state.RunStore, runID string) bool {' pkg/run/abandon.go` = 1。
- [ ] `grep -c 'run.AbandonParkedRun(' pkg/tui/chat_turn.go pkg/process/peer_inbound.go`：两文件各 ≥1。
- [ ] `grep -c 'parkedPhase(ctl, runID) == run.Waiting' pkg/tui/chat_session.go` = 1。
- [ ] `grep -c 'terminalRunStatus(run.Status)' pkg/tui/chat_turn.go` = 1。
- [ ] `gofmt -l cmd pkg third_party plugins` 空；`go vet` 静默；三包测试 `ok`；`pkg/architecture` 失败集合与动手前实测集合相同。
- [ ] `git status` 与动手前的基线逐条对照后，新增条目只有 Scope 列出的文件（`pkg/tui/notify.go` 等既有条目仍在、且 diff 未被改动）。
- [ ] `plans/README.md` 本计划状态行已更新。

## STOP conditions

- Drift check 的任一内容锚不符（行号漂移不算，**内容**不一致才算），或 `pkg/run/abandon.go` 已存在。
- 动手前读一遍 `pkg/run/controller.go` 的 `LiveRuns`/`setPhase`/`Cancel`：若 `LiveRuns` 快照不带 `Phase`、或 `Waiting` 不是 `setPhase` 能到达的相位、或 `Cancel` 对 `Waiting` 返回 `false`，说明语义与计划假设不符，停下汇报（不要临场改设计）。
- `pkg/state` 的 `ClearWait`/`SetStatus`/`CancelRunningDescendants`/`GetRun` 签名与「Current state」不符，或 `CreateSubagentRun` 不存在。
- 为了让测试通过而必须修改 `abortPendingApproval` 的既有行为，或必须改动 Scope 之外的文件。
- `pkg/tui` 整包测试出现与本计划无关的新失败，且两次合理修复后仍红（先确认它是否在基线上已红，再决定）。
- 你发现「peer 停止同进程后台会话」在本仓不是同进程（例如 peer 服务被拆到独立进程）——那会改变 Step 4 的必要性论证，停下汇报。

## Maintenance notes

- **未来会碰这里的东西**：任何给 `Controller` 增加「非 Cancel 的结束方式」的改动；任何把 `abortPendingApproval` 的 durable 收尾抽公共化的重构（届时 `abandonParkedConversation` 应被它替代，而不是并存两套）；plan 487 改了 `BackgroundConversations`/`backgroundSessions` 的过滤，与本计划的取消分支同文件，串行执行。
- **reviewer 该盯的**：`AbandonParkedRun` 只对 `Waiting` 生效（运行态必须留给执行器收尾）；TUI 后台分支**绝不能**碰 `tuiTurnInputRT`/`tuiTurnInputQueue`（那是屏幕会话唯一的一套）；peer 写 `turn_cancelled` 必须走 `PeerSurface.Publish` 而不是自己拼事件（两处写会重复落库）。
- **`runs == nil` 的取舍**：`AbandonParkedRun` 在 `runs == nil` 时仍会 `Cancel` + `Finish`（控制器条目清掉），但**跳过 durable 收尾**（wait 行会留下）。生产调用点必须传 `deps().RunRT`；只有真正的无状态 surface 才允许 nil。改这个方法的签名前先想清楚：把 nil 当「跳过 durable」是刻意的，不是漏判。
- **进程重启前的残留**：控制器是内存态。修复前已经卡在 `Finishing` 的条目不会因为本计划落地而消失——它们没有执行器、也不在 `Waiting`，只能随进程重启清掉。不要为本计划加「扫描所有 Finishing 条目」的清理逻辑（那会把仍在正常收尾的执行器条目也一并删掉）。
- **明确 deferred**：peer 停止后 TUI 内存审批卡的彻底隐去（需要 `PeerSurface` 新增回调）；`abortPendingApproval` 里 `"turn_cancelled"` 字面量替换成 `event.RunEventTurnCancelled`。

## Execution record（2026-12-12）

**Verdict**: APPROVE。执行由独立 executor subagent 在 `.worktrees/486-parked-stop-finalizes`（分支同名，BASE `10a49b81`）完成，3 个提交 `dcdc6bff`（run）／`c36b0175`（tui）／`2e7d95c8`（peer），8 文件 +565/−1，`git status --porcelain` 干净。**未合并、未 push**——合并与清理是 owner 的决定。

**评审自跑证据**（reviewer 独立复跑，不采信执行者的报告）：

- `gofmt -l cmd pkg third_party plugins` → 无输出；`go vet -tags fts5 ./pkg/run ./pkg/tui ./pkg/process` → 静默。
- `go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/process -count=1` → `pkg/run` ok(54.5s)、`pkg/process` ok(239.2s)、`pkg/tui` **FAIL，仅 2 条**：`TestConnectPanelReportsBusyInputInsteadOfPrinting`、`TestModalTakesTheTerminalWhileTheReaderWaits`。评审另起 `10a49b81` 的干净 worktree 复跑这两条：**基线即红**，与本计划无关。
- `go test -tags fts5 ./pkg/architecture -count=1`：`--- FAIL:` 名集合在 `10a49b81` 基线与改后**逐名相同**（`TestEveryPackageIsInTheLayerTable`、`TestImportsAreGroupedStdlibFirst`、`TestWebBuildLoadsNoExternalAsset`；第三条是工作树缺 `pkg/gateway/dist` 的 Vue 构建产物）。
- done criteria 的 grep 全部命中（`AbandonParkedRun` 签名 1、`run.AbandonParkedRun(` 两文件各 ≥1、`parkedPhase(ctl, runID) == run.Waiting` 1、`terminalRunStatus(run.Status)` 1）。
- 新用例逐个点名 PASS：`TestAbandonParkedRun`×4（`pkg/run`）、`TestCancelSessionRunFinalizesAParkedBackgroundConversation`／`TestCancelActiveRunAbortsTheGateOnScreen`／`TestAStaleGateCannotResumeATerminalRun`（`pkg/tui`）、`TestPeerStopFinalizesAParkedConversation`（`pkg/process`），既有 peer 拒绝用例（batch／未运行／worker 会话）全绿。
- 三平台一致性：新增/改动代码只用 `context`/`strings`/`sort`/`run`/`state` 等既有 import，无 `//go:build`、无平台相关系统调用，Windows/macOS/Linux 语义一致。

**偏差与裁决**：

1. **计划给的 wait 行建法不完整**（必要修正，已接受）：`fb_run_waits.action_id` 外键指向 `fb_actions(id)`，`SetWaitingAction` 在没有 action 行时直接 FOREIGN KEY 失败。执行者先建 action 行（`state.ActionService{DB: db}.CreatePending(ctx, sessionID, "tool_approval", …)`）再挂 wait 行——否则测不到真实 durable 路径。三个新测试文件都按此改。
2. **计划 Step 4 的代码片段与 Done criteria 的 grep 互斥**（计划自身矛盾，已接受）：片段写 `terminalRunStatus(rn.Status)`，Done criteria 写 `grep -c 'terminalRunStatus(run.Status)'` ＝ 1，两者不可能同时成立。执行者按 Done criteria 实现，代价是 `if` 语句作用域内出现一个遮蔽 `pkg/run` 包名的局部变量 `run`；该写法与仓库既有风格一致（`pkg/tui/notify.go:1289` 同样是 `run, err := …GetRun(…)`），`go vet` 干净，故不判 REVISE。

**未做（计划明确 deferred，非遗留缺口）**：peer 停止后 TUI 内存审批卡的彻底隐去（需要 `PeerSurface` 新增回调）；`abortPendingApproval` 里 `"turn_cancelled"` 字面量替换。

**合并记录（2026-12-12）**：owner 指示「合并回 dev」→ 以 487 分支 ff-only 落 dev（487 分支已含本计划的 3 个提交）：`10a49b81..f82b310b`，10 文件 +1096/−23，**未 push**。落 dev 后门禁复跑：`gofmt` 无输出／`go vet -tags fts5 ./pkg/run ./pkg/tui ./pkg/process` 静默／`pkg/run` ok(54.0s)、`pkg/process` ok(234.8s)／`pkg/architecture` **ok**（主树既有 WIP 把基线那三条红修掉了）／`pkg/tui` 仍只有那 2 条既有红（基线即红）／本计划 8 个新用例逐个 PASS。worktree 与分支按 owner 保留未清理。