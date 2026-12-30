# Plan 480: 给三个 cron/heartbeat fire goroutine 加 recover 防崩进程，回收器首轮改用 loopCtx

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every verification
> command and confirm the expected result before moving to the next step. If anything
> in the "STOP conditions" section occurs, stop and report — do not improvise.

> **执行顺序（严格按文件中出现顺序执行，不得跳步、不得调换红绿顺序）**：
> 顶部 Drift check（`DRIFT_OK`）→ Git workflow 里的 Bootstrap（`BOOTSTRAP_OK`，幂等）→
> Step 0(a)–(d) 改动前基线 → Step 1（应用组 `s1-partA-test` + Part A 红态 Verify）→
> Step 2（应用组 `s2-partA-impl` + Part A 绿态 Verify）→ Step 3（应用组 `s3-partB-test` + Part B 红态 Verify）→
> Step 4（应用组 `s4-partB-impl` + Part B 绿态 Verify）→ Step 5(a)–(d) 全量门禁 →
> Step 6 一笔提交（`COMMIT_OK`）→ Done criteria D1、D2、D3（D3 填好字面 `BASE` 后输出 `SCOPE_AND_COMMITS_OK`）。
>
> **本计划是刷新后的自包含版本**：不要参考或合并任何旧版 plan 480。正文所有 `:行号` 只是阅读定位参考，
> **严禁按行号编辑**；所有代码修改一律按下方机器可读块逐字替换。
>
> **怎么落地机器可读修改块**：每个修改写成 `<!-- BEGIN EDIT id=... path=... group=... -->`，
> 紧跟 `Find:` 与它的围栏代码块、`Replace with:` 与它的围栏代码块，最后 `<!-- END EDIT -->`。
> 你**用普通文件编辑工具**（`edit_file` 等）按组顺序应用：组顺序固定为
> `s1-partA-test` → `s2-partA-impl` → `s3-partB-test` → `s4-partB-impl`；同一组内按块出现顺序全部应用完，
> 再运行该 Step 的 Verify 代码块。每次替换前确认 `Find` 围栏里的完整文本（含制表符 tab 与末尾换行）在目标文件中
> **恰好出现 1 次**（等价于 `strings.Count(content, find) == 1`）。你**不需要 Python，也不需要任何解析脚本**。
>
> **Shell 规则**：文中所有 bash 围栏代码块都是自包含的 POSIX `/bin/sh` 脚本，在 worktree 根目录执行。
> 不要加 `set -e` 或 `set -o pipefail`（预期失败的红测试必须显式捕获 `rc=$?`），不要依赖上一次 shell 调用留下的环境变量
> （每个块都重新导出 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`GOPROXY=off` 并自建临时 `GOTMPDIR` 与 `FOREBRAIN_HOME`）。
> 每个可执行块在预期结果满足时 **exit 0** 并打印约定的 `*_OK` 标记；打印 `STOP:` 并 exit 1 表示触发停止条件。
> 测试输出里出现的 `ld: warning: ... was built for newer 'macOS' version` 是本机预编译 `libtokenizers.a` 的既有链接器警告，
> 不是测试失败；判据只看脚本断言的退出码、`ok`/`FAIL`/`--- PASS:`/`--- FAIL:` 行与指定文本计数。
>
> **所有权边界**：`plans/README.md` 和本计划文件都由 **advisor 维护**。你绝不编辑、stage 或 commit 任何 `plans/` 下的文件。
> 最终 `git status --porcelain` 必须完全为空，且从开工起点 `BASE` 到 `HEAD` 的已提交 diff 恰好只有 4 个 in-scope 文件。
>
> **Drift check (run first)**：在干净的 executor worktree 里、**任何编辑与 Bootstrap 之前**运行下面这一块。
> 只对 4 个 in-scope 文件与 `002ae1f2`（`002ae1f22d7a488e944b4d78c701adefac55974b`）比较零 diff，并核对改动前内容锚。
> 不要用 `10a49b81` 对其它文件做零 diff 检查（`deliverables.go`、`notify.go` 等自原稿后已有无关漂移）。
> 成功时打印 `START_BASE=<40位hex>`（你开工时的 `HEAD`）和 `DRIFT_OK`。**把 `START_BASE` 原样记下来**，最后填进 Done D3 的 `BASE=`。

```bash
FILES="pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go"
git ls-files --error-unmatch $FILES >/dev/null || { echo "STOP: in-scope file not tracked"; exit 1; }
test -z "$(git diff 002ae1f2 -- $FILES)" || { echo "STOP: in-scope files differ from 002ae1f2"; git diff --stat 002ae1f2 -- $FILES; exit 1; }
test -z "$(git status --porcelain -- $FILES)" || { echo "STOP: in-scope files dirty"; git status --porcelain -- $FILES; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP: worktree not clean before plan 480"; git status --porcelain; exit 1; }
test "$(grep -c 'defer s.release(' pkg/turn/scheduler.go || true)" = "3" || { echo "STOP: defer s.release count != 3"; exit 1; }
test "$(grep -c 'recover()' pkg/turn/scheduler.go || true)" = "0" || { echo "STOP: recover() already present in scheduler.go"; exit 1; }
test "$(grep -c 'fire panicked' pkg/turn/scheduler.go || true)" = "0" || { echo "STOP: fire panicked already present in scheduler.go"; exit 1; }
test "$(grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go || true)" = "1" || { echo "STOP: r.ReapOnce(ctx) count != 1"; exit 1; }
test "$(grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go || true)" = "1" || { echo "STOP: r.ReapOnce(loopCtx) count != 1"; exit 1; }
test "$(grep -c 'owner, 2026-11-21' pkg/turn/events.go || true)" = "1" || { echo "STOP: owner ruling count != 1"; exit 1; }
test "$(grep -cF 'func (r AbandonedRunReaper) Start(ctx context.Context) (stop func())' pkg/turn/events.go || true)" = "1" || { echo "STOP: Start signature anchor mismatch"; exit 1; }
test "$(grep -c '_ = ctx' pkg/turn/events.go || true)" = "0" || { echo "STOP: unexpected _ = ctx in events.go"; exit 1; }
test "$(grep -c 'context.WithoutCancel(ctx), turnDeliverableTimeout' pkg/turn/deliverables.go || true)" = "1" || { echo "STOP: deliverables WithoutCancel count != 1"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass(' pkg/turn/events_test.go || true)" = "1" || { echo "STOP: owner guard test count != 1"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaper' pkg/turn/events_test.go || true)" = "3" || { echo "STOP: TestAbandonedRunReaper func count != 3"; exit 1; }
test "$(grep -c '^func TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim(' pkg/turn/scheduler_test.go || true)" = "0" || { echo "STOP: Part A test already exists"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStopInterruptsItsFirstPass(' pkg/turn/events_test.go || true)" = "0" || { echo "STOP: Part B test already exists"; exit 1; }
test "$(grep -c '\"bytes\"' pkg/turn/scheduler_test.go || true)" = "0" || { echo "STOP: scheduler_test.go already has bytes"; exit 1; }
test "$(grep -c '\"log/slog\"' pkg/turn/scheduler_test.go || true)" = "0" || { echo "STOP: scheduler_test.go already has log/slog"; exit 1; }
echo "START_BASE=$(git rev-parse HEAD)"
echo "DRIFT_OK"
```

预期：exit 0，倒数第二行 `START_BASE=<40位hex>`，最后一行 `DRIFT_OK`。任一检查失败触发 STOP #1。

## Status

- **Priority**: P1（Part A）/ P2（Part B）。
  Part A：Go 里**任何** goroutine 的未恢复 panic 都会终止整个进程；`fire` 直接调进 run 装配与 LLM 流水线，
  一次 nil 解引用就能让整个 harness 消失，用户丢掉的是**所有**正在跑的会话，不只是那一个定时任务。
  Part B：`stop()` 无法打断首轮回收，且首轮与后续轮次的 ctx 生命周期不一致。
- **Effort**: S（3 处同形 recover defer + 1 行 ctx 替换 + 4 行注释补充 + 2 个测试 + 1 个测试 import 补充；不抽 helper、不改签名）
- **Risk**: MED（Part A 的 defer 注册顺序决定恢复与释放的先后；Part B 改的是有 owner 裁决覆盖的 `Start`，必须保留裁决本身与 `WithoutCancel` 语义）
- **Depends on**: 无代码前置依赖。按批次串行顺序排在 `570`、`573`、`476`、`478`、`479` 之后执行。
  已逐一核对这些计划与已合入的 567/568 的 scope 均**不触碰**本计划 4 个文件：
  - 567（已合入）：`pkg/gateway/artifact_open*`、`pkg/tui/image_open*`、`editors/vscode/src/deliverableGate*`。
  - 568（已合入 `80d33f90`）：`pkg/home/pathguard*`、`pkg/gateway/files_write*`。
  - 570：`pkg/channel/slack.go`、`pkg/channel/slack_test.go`、`pkg/channel/channel.go`、`pkg/config/channels.go`。
  - 573（刷新后 scope）：`pkg/gateway/controlplane.go`、`pkg/gateway/controlplane_test.go`（即便按旧 scope 的 `redact`/`http_server` 也不碰 `pkg/turn`）。
  - 476：`pkg/run/subagent.go`、`pkg/run/subagent_test.go`。
  - 478：`pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/run/runner.go`、`pkg/tool/registry_test.go`。
  - 479：`pkg/run/supervisor.go`、`pkg/run/subagent.go`、`pkg/gateway/run_control.go`、`pkg/run/supervisor_test.go`、
    `pkg/run/subagent_test.go`；其原文明确把 `pkg/turn/events.go` 的回收器列为「不在范围内，那是 plan 480」。
  因此即使它们先落地，`git diff 002ae1f2 -- <本计划4文件>` 仍为空。与 479 语义相邻（479 让「run 为什么被遗弃/状态写失败」留痕，
  本计划让「定时任务 fire 崩溃不带走进程、回收器首轮能被 stop 打断」可靠），但不同文件。
- **Category**: bug
- **Planned at**: commit `002ae1f2`（完整 SHA `002ae1f22d7a488e944b4d78c701adefac55974b`），2026-12-30 刷新并在
  detached worktree `b46f4aaff748f4a841d09f2608c4867157197ad1` 上完整干跑验证，同时核对 dev HEAD
  `80d33f903105b9fcae969b0894229a4426fba302`（4 个 in-scope 文件从 `002ae1f2` 到 `80d33f90` 零提交触碰；
  事实上从原稿 `10a49b81` 起这 4 个文件也是零 diff，但全计划零 diff 门统一用 `002ae1f2`，提交后用开工 `BASE`）。

## Why this matters

`Scheduler` 把每一次 fire 放到独立 goroutine 上跑，避免 tick 循环被一次执行拖住。三处 fire goroutine 目前都没有 `recover`：
定时触发（`runDueJobs`）、用户点「立即运行」（`RunNow`）、心跳（`runDueHeartbeats`）。它们最终调用注入的 `StartFire` /
`StartHeartbeat` 运行时回调——一旦 panic 冒到 goroutine 顶层，Go 运行时打印栈并以 status 2 终止整个进程，所有正在进行的会话一起陪葬。

`AbandonedRunReaper.Start` 的第一轮回收跑在自己的 loop goroutine 里（这是 owner 2026-11-21 裁决，保留），但传给 `ReapOnce` 的却是
**调用方的 `ctx`**，从第二轮起才用回收器自己的 `loopCtx`。`stop()` 做的是 `cancel(); <-done`：`cancel()` 只取消 `loopCtx`，
所以第一轮里 `ReapAbandonedRuns` 的 DB 读写、`Publish` 事件写、`subagentSpawnFacts` 事件读、`Recover` 回调都不受 `stop()` 控制；
反过来，若调用方 surface 的 `ctx` 提前取消，第一轮又会用一个已取消的 ctx 跑回收与日志。

本计划落地后：三处 fire panic 会被 recover 捕获并用 `s.logger()` 留下 `cron: fire panicked` / `heartbeat: fire panicked` 错误日志，
随后 `s.release` 正常释放 claim，同一 job 下一轮还能再 fire；回收器首轮与后续轮次统一跑在 `loopCtx` 上，`stop()` 能取消首轮中
尊重 ctx 的步骤，而正在执行的 deliverable 补齐（`CollectRunDeliverables`）仍按既有设计脱离取消跑完自己的上限。

## Current state

### Part A — 三个没有 recover 的 fire goroutine

文件角色：

- `pkg/turn/scheduler.go` — `Scheduler` 实现（共 646 行，自 `10a49b81` 零改动）。第 8 行已 import `"log/slog"`（结构体字段
  `Log *slog.Logger` 需要它），**不需要新增任何 import**。
- `pkg/turn/scheduler_test.go` — `Scheduler` 测试（共 981 行）。既有 fixture：`testStore(t)`（`:17`）、`waitIdle(t, s)`（`:927`，
  等 `s.running` 清空，2 秒未完成则 `t.Fatal("scheduler still has work in flight")`）、`TestSchedulerHoldsAJobWhileItsFireRuns`（`:724`）。
  当前 stdlib import 为 `context`、`errors`、`fmt`、`path/filepath`、`strings`、`sync`、`testing`、`time`——**没有** `bytes` 和 `log/slog`，
  所以 Step 1 要补上这两个 import（`s1-partA-test` 的第 1 个块负责）。

三处现状（行号为 `002ae1f2` / `b46f4aaf` / `80d33f90` 实测，三者完全一致）：

`runDueJobs`（`pkg/turn/scheduler.go:234-237`）——排程触发：

```go
		go func(j state.CronJob) {
			defer s.release(j.ID)
			s.fire(ctx, j, "schedule")
		}(job)
```

`RunNow`（`:277-280`）——界面「立即运行」：

```go
	go func() {
		defer s.release(job.ID)
		s.fire(ctx, *job, "manual")
	}()
```

`runDueHeartbeats`（`:523-526`）——心跳：

```go
		go func(beat state.Heartbeat) {
			defer s.release("hb:" + beat.SessionID)
			s.fireHeartbeat(ctx, beat)
		}(hb)
```

`Scheduler.logger()`（`scheduler.go:134-139`）返回 `*slog.Logger`：

```go
func (s *Scheduler) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
```

`s.fire`（`:291` 起）先 `s.Store.StartRun`（`:294`），再调 `s.Deps.StartFire(ctx, CronFire{…})`（`:315`）；
`runDueJobs` 在起 goroutine 前已做 `s.claim(job.ID)`（`s.claim`/`s.release` 在 `:577`/`:590`，内部用 `s.running` map + `s.mu` 互斥锁）。

### 仓库既有的 recover 写法与为什么用 `s.logger().Error(...)`

同包 `pkg/turn/deliverables.go:358-362` 的 recover 形状：

```go
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "turn deliverable top-up panicked", "session", sid, "run_id", runID, "panic", r)
		}
	}()
```

`pkg/run/subagent.go` 的 `spawnAsyncSubagent`（`:2726-2734` 一带）也是 `defer func() { if recovered := recover(); ... }()`。

本计划用 **`s.logger().Error(...)`**，不用 `slog.Error` 或 `slog.ErrorContext` 包级调用，也不用 `telemetry.Log`，理由有三条且均已对源码核实：

1. `scheduler.go` 所有既有错误路径都是 `s.logger().Error("cron: …", …)` / `s.logger().Error("heartbeat: …", …)`
   （`:188`、`:199`、`:226`、`:304`、`:319`、`:345`、`:355`、`:367` 等），沿用同一日志出口与 `cron: ` / `heartbeat: ` 前缀，测试注入的
   `s.Log` 能直接捕获日志（Step 1 测试正依赖这一点）。
2. `pkg/architecture/cache_test.go:2132` 的 `engineLogPackages` 包含 `"turn"`，`TestEngineLogsCarryContext`（`:2152`）通过
   `bareSlogCalls`（`:2249`）检查日志调用：它只匹配 `selector.X` 为标识符 `slog` 的包级调用（`slog.Error(...)` 等），且跳过嵌套
   `FuncLit` 按各自参数列表单独判定。本计划的 recover 是 `func()`（无 `context.Context` 参数），且调用的是方法
   `s.logger().Error(...)`（`selector.X` 是 `CallExpr` 不是 `slog` 标识符）——两条都不违规，完整 `./pkg/architecture` 实测 `ok`。
3. `s.logger()` 只读 `s.Log` 字段（nil 时退回 `slog.Default()`），**不碰 `s.mu`**，不会与随后运行的 `s.release`（要拿 `s.mu`）产生锁顺序问题。

### Part B — 回收器首轮用调用方 ctx

`pkg/turn/events.go`（共 574 行，自 `10a49b81` 零改动）的 `Start`（`:543-574`）当前原样：

```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead).
func (r AbandonedRunReaper) Start(ctx context.Context) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ReapOnce(ctx)
		ticker := time.NewTicker(state.RunOwnerLease)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				r.ReapOnce(loopCtx)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}
```

首轮在 `:555` 用 `r.ReapOnce(ctx)`（调用方 ctx），`for` 循环 ticker 分支 `:563` 用 `r.ReapOnce(loopCtx)`。
`ReapOnce`（`:484` 起）内部依次调用 `r.Runs.ReapAbandonedRuns(ctx, …)`、主 run 的 `r.Settle(ctx, …)` 与 `r.Publish(ctx, …)`、
子 run 的 `subagentSpawnFacts(ctx, …)` 与 `r.Publish`，结尾还有 `if r.Recover != nil { r.Recover(ctx) }`（`:521-523`）——首轮传错 ctx，
这整条链上尊重 ctx 的读写与回调在首轮都不听 `stop()` 的取消。

两个生产调用点（本计划一行都不改）：

- `pkg/gateway/serve_run.go:218`：`}.Start(ctx)`（`serve_run.go:209` 构造 `turn.AbandonedRunReaper`，`:219` `defer stopReaper()`）。
- `pkg/tui/notify.go:1934`：`}.Start(ctx)`（`notify.go:1925` 起赋值 `s.stopAbandonedRunReaper = turn.AbandonedRunReaper{…}`）。

测试里的生产接线 `pkg/gateway/run_control_test.go:1615` 的 `startGatewayReaper` 先手动 `reaper.ReapOnce(context.Background())`（`:1626`），
再 `return reaper.Start(context.Background())`（`:1627`）——它传给 `Start` 的本就是 `Background`，首轮换成可取消的 `loopCtx` 后，
在 `stop()` 调用前 `loopCtx` 同样未取消，行为不变。

#### owner 裁决必须保留

`events.go:543-549` 的文档注释记录了一条 owner 裁决（2026-11-21，逐字保留，一个字都不删）：

```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead).
```

裁决定的是**首轮在哪个 goroutine 上跑**：在 loop goroutine 里、ticker 建立之前，而不是在 `Start` 的调用方 goroutine 上同步跑完再返回。
它由 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（`pkg/turn/events_test.go:649`）钉住。
本计划**完全保留**这一点：首轮仍在 loop goroutine 里、仍在 ticker 建立之前、`Start` 仍然立即返回 stop 函数。只把首轮的 `ctx` 换成 `loopCtx`。

#### 换 ctx 不能让 `stop()` 变成「立刻返回」——这是有意的

`ReapOnce` 对每个被回收的主 run 调 `r.Settle(ctx, run.SessionID, run.ID)`（`events.go:500`）。
两个生产 `Settle` 实现都转发给 `CollectRunDeliverables`，而它开头（`pkg/turn/deliverables.go:366-367`）是：

```go
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnDeliverableTimeout)
	defer cancel()
```

**`context.WithoutCancel`**——deliverable 的补齐刻意脱离取消，每个 run 最多 `turnDeliverableTimeout`
（`deliverables.go:44`，`var turnDeliverableTimeout = 10 * time.Second`）。所以换成 `loopCtx` 之后，`stop()` 仍然会等
「正在进行的那一次 Settle 里的 deliverable top-up」跑完（最多约 10 秒），这是设计如此：一个被取消的 turn 已经写下的文件仍然是用户该收到的。

换 ctx 真正买到的是：首轮里**尊重传入 ctx 的部分**（`ReapAbandonedRuns` 的 DB 读写、`r.Publish` 的事件写、`subagentSpawnFacts` 的事件读、
fake/实现方真正读取 `ctx` 的 `Settle` 等步骤）能被 `stop()` 打断，而且首轮与后续轮次的 ctx 生命周期一致。
注意：`ReapOnce` 会把 `loopCtx` 传给 `r.Recover(ctx)`（`events.go:520-522`），但**两个生产 `Recover` 回调当前都忽略这个参数**——
`pkg/gateway/serve_run.go:212` 的 `func(context.Context) { gw.recoverResolvedApprovalWaitsOnce() }`（内部 `api_extra_approvals.go:44,49` 用 `context.Background()`）与
`pkg/tui/notify.go:1928`（内部 `chat_session.go:1692,1696,1702` 全用 `context.Background()`）都不用传入参数，因此首轮若已进入 `Recover`，
`stop()` 仍要等进行中的 `Recover` 自己跑完；这是既有实现边界，本计划不改 `Recover` 回调，也不声称它能被 `stop()` 取消打断。
**不要**为了让 `stop()` 更快去动 `deliverables.go:366` 的 `WithoutCancel` 或 `:44` 的 `turnDeliverableTimeout`。
测试 `TestAbandonedRunReaperStopInterruptsItsFirstPass` 故意用一个自己尊重传入 ctx 的 fake `Settle`（阻塞在 `<-settleCtx.Done()`），
精确验证 `ReapOnce` 交下来的是不是会被 `stop()` 取消的 ctx。

### 明确不做的事（同样属于契约）

- **不在 recover 里 settle 那条 fire 记录**。panic 可能发生在 `StartRun`（`scheduler.go:294`）之前、之后或 `StartFire` 内部，
  goroutine 这一层拿不到 `rec`。后果与后续追踪见 Maintenance notes。
- **不给 tick 循环本身加 recover**（`Start` 的循环 `:153-165`、`RunDue` `:175-181`）。tick 循环里是 `SettleFires`/`Maintain`/`DueJobs`
  等本包 DB 读写，已有错误日志与返回处理，在那里加 recover 会掩盖真 bug。
- **不改 `claim`/`release` 的实现**，不加超时/定时器，不抽公共 `goFire` helper（三处 `release` key 形状不同：`j.ID` / `job.ID` /
  `"hb:" + beat.SessionID`）。
- **不给 `Start` 的 `loopCtx` 改父 ctx**。`loopCtx` 仍是 `context.WithCancel(context.Background())`（`:551` 行不动）：
  `loopCtx` 的寿命由 `stop()` 独占控制，不能改成 `context.WithCancel(ctx)`（否则调用方 surface ctx 一取消，`stop()` 的语义和首轮行为都会变）。

## Commands you will need

下表命令都已在 `b46f4aaff748f4a841d09f2608c4867157197ad1` 上实测通过（`go1.26.9 darwin/arm64`）。带正则或多步断言的命令
放在对应 Step / Done 的围栏 `bash` 代码块里（避免正则竖线进入表格单元格），按块整段运行即可，无需自己拼环境变量。

| 目的 | 命令（完整脚本见对应代码块） | 预期成功结果 |
|---|---|---|
| 顶部 Drift | 顶部 Drift check 代码块 | exit 0，打印 `START_BASE=...` 与 `DRIFT_OK` |
| Worktree 自举 | Git workflow 的 Bootstrap 代码块 | exit 0，`BOOTSTRAP_OK`，`git status` 干净 |
| Step 0 vet 基线 | Step 0(a) 代码块 | exit 0，`STEP0_VET_BASE_OK` |
| Step 0 包基线 | Step 0(b) 代码块 | exit 0，整包 `ok`，`STEP0_TURN_BASE_OK`（实测约 9s） |
| Step 0 race 基线 | Step 0(c) 代码块 | exit 0，整包 `ok`，`STEP0_TURN_RACE_BASE_OK`（实测约 21s） |
| Step 0 架构基线 | Step 0(d) 代码块 | exit 0，整包 `ok`，`STEP0_ARCH_BASE_OK`（实测约 4s） |
| Part A 红 / 绿 | Step 1 / Step 2 的 Verify 代码块 | 红块确认崩溃退出，绿块 `top_pass=1` |
| Part B 红 / 绿 | Step 3 / Step 4 的 Verify 代码块 | 红块确认 5s 打断失败，绿块 `top_pass=4` |
| 全套门禁 | Step 5(a)–(d) 四个代码块 | 全部 exit 0，`gofmt`/`vet` 干净，`turn`、`-race`、`architecture` 全 `ok` |
| 提交 | Step 6 代码块 | exit 0，`COMMIT_OK` |
| Done 复核与范围 | Done D1、D2、D3 代码块 | exit 0，分别输出 `DONE_D1_OK`、`DONE_D2_OK`、`SCOPE_AND_COMMITS_OK` |

## Scope

**In scope（你唯一允许修改的 4 个文件，最终那 1 笔提交也必须恰好是这 4 个文件）**：

| 文件 | 改动 | 所属组 |
|---|---|---|
| `pkg/turn/scheduler_test.go` | import 加 `"bytes"` 与 `"log/slog"`；文件末尾追加 `TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim` | `s1-partA-test` |
| `pkg/turn/scheduler.go` | `:234-237`、`:277-280`、`:523-526` 三处 goroutine 在 `defer s.release(...)` 之后各加一个 recover defer | `s2-partA-impl` |
| `pkg/turn/events_test.go` | 文件末尾追加 `TestAbandonedRunReaperStopInterruptsItsFirstPass`（`sync` 等所需 import 已全在，不改 import） | `s3-partB-test` |
| `pkg/turn/events.go` | `:543-555` 一段原子替换：保留 owner 裁决原文、在注释末尾追加首轮用 loopCtx 的说明，`:555` `r.ReapOnce(ctx)` 改为 `r.ReapOnce(loopCtx)` | `s4-partB-impl` |

**Out of scope（一个字符都不要改，也不得 stage/commit）**：

- `plans/README.md`、本计划文件以及 `plans/` 下所有文件（advisor 专属维护）。
- `pkg/turn/deliverables.go`（`context.WithoutCancel` 与 `turnDeliverableTimeout` 是有意设计）、`pkg/state/runrt.go`。
- `pkg/gateway/serve_run.go`、`pkg/tui/notify.go`、`pkg/gateway/run_control.go`、`pkg/gateway/run_control_test.go`（调用点与接线测试都不用改）。
- `s.claim`/`s.release` 的实现、`fire`/`fireHeartbeat`/`SettleFires`/`ReapOnce` 的逻辑、`Start` 的函数签名行。
- `pkg/architecture/testdata/graph.json`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`（不新增生产 import、不改 SQL，无需重新生成任何快照）。
- `.git/`、`third_party/`（Bootstrap 建的内部 symlink 与 `dist` 拷贝均被 `.gitignore` 忽略，不属于提交内容）。

## Git workflow

- 在 dispatch 创建的隔离 worktree 中工作（位于主仓库的 `.worktrees/` 下）。不要直接在主检出上改。
  永不 push，永不 merge 进用户分支，永不 `git stash`，永不 `git reset`，永不 `go clean -cache`，永不联网下载依赖。
- 本计划只产生 **1 笔本地提交**（Step 6）：`pkg/turn/scheduler.go`、`pkg/turn/events.go`、`pkg/turn/scheduler_test.go`、
  `pkg/turn/events_test.go` 四个文件一起提交，使用 `git commit -s -F`。
- Commit message 遵循仓库 `scripts/check-commit-message.sh`（Conventional Commits，标题不超过 100 字符、小写开头、无句号结尾，
  恰好 1 行 `Executed-by:` footer）。
  **`Executed-by` 取值规则**：照抄你自己 UI footer 的 Model@Effort（含 provider 前缀的完整形式 `<provider>/<ModelName>@<effort>`）。
  本次派发预期为 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；**只有当你自己 UI footer 显示的 Model@Effort 不同时**，
  才把 Step 6 heredoc 里那一行 `Executed-by:` 的值换成你自己 footer 的精确值（其余正文不动）；**永远不要写内部 model id `kmodel` 或 `qoqo/kmodel`**。
- `plans/README.md` 和本计划文件由 advisor 维护，你不更新状态行、不更新 Done 勾选状态到文件里、不改 `plans/`。

### Bootstrap（Drift 通过后、Step 0 之前运行一次；幂等，重跑也安全）

`third_party/silk` 是 tracked 真实目录，**绝不**对它做 symlink 或写入；`third_party/libtokenizers` 与 `third_party/pdfium` 必须是
**真实目录 + 内部平台子目录 symlink**（只链接 5 个指定平台名，已存在则跳过，不盲用 `ln -sfn`）；
`pkg/gateway/dist` 从主检出复制内容（`go:embed all:dist` 与 `pkg/architecture` 的 web 资源测试需要真实 `index.html`/`assets`，
`.gitkeep` 保留所以 `git status --porcelain` 为空）。本块假定当前目录就是 worktree 根目录，不做 `git rev-parse` 切换目录。

```bash
MAIN="/Users/doudou/workspace/unionj-cloud/forebrain-harness"
test -d third_party/silk || { echo "STOP: third_party/silk missing"; exit 1; }
test ! -L third_party/silk || { echo "STOP: third_party/silk is a symlink"; exit 1; }
mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway/dist || exit 1
for sub in libtokenizers pdfium; do
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ ! -e "third_party/$sub/$p" ]; then
      if [ -e "$MAIN/third_party/$sub/$p" ]; then
        ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p" || { echo "STOP: ln -s failed for $sub/$p"; exit 1; }
      fi
    fi
  done
done
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" || { echo "STOP: pdfium.pc missing"; exit 1; }
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/ || { echo "STOP: cp dist failed"; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP: git status not clean after Bootstrap"; git status --porcelain; exit 1; }
echo "BOOTSTRAP_OK"
```

预期：exit 0，末行 `BOOTSTRAP_OK`。失败触发 STOP #2。

## Steps

通用规则：

- 所有 `:行号` 仅为参考；所有 `EDIT` 块以 `Find` 围栏完整文本 `strings.Count == 1` 逐字匹配替换，同一组全部应用完再跑该 Step 的 Verify。
- 测试包严格串行：不要同时启动两个 `go test`；Step 1 的未恢复 panic 红测必须**单独一次 `go test` 调用**运行
  （如果测试二进制 panic 崩溃，同进程其它测试的结果会被崩溃掩盖，所以脚本里它自己独占一条 `go test` 命令）。
- 所有块都使用 Go 自带的 `-timeout` 参数防挂死（不用 macOS 上默认不存在的 `timeout` 命令）。
- 计划不保存任何跨 shell 调用的基线文件（不需要 `.fails`、`/tmp/arch-before.txt` 或 `STATE_DIR`）：基线四个套件在本机就是全绿，
  每个临时目录与日志文件都由各自脚本里的 `trap ... 0` 自动清理。

### Step 0 — 改动前基线（必须在任何 `EDIT` 之前全部跑过且全绿）

确认当前仍在 worktree 根目录且 `git status --porcelain` 为空（Bootstrap 已保证）。依次运行 (a)–(d)，任一块失败触发 STOP #3。

#### Step 0(a) — `go vet` 三包基线

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
test -f "$PKG_CONFIG_PATH/pdfium.pc" || { echo "STOP: pdfium.pc missing; run Bootstrap first"; exit 1; }
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go vet -tags fts5 ./pkg/turn ./pkg/gateway ./pkg/tui > "$log" 2>&1
rc=$?
t1=$(date +%s)
if [ "$rc" != "0" ]; then
  cat "$log"
  echo "STOP: baseline go vet failed rc=$rc"
  exit 1
fi
echo "STEP0_VET_BASE_OK wall=$((t1 - t0))s"
```

预期：exit 0，输出 `STEP0_VET_BASE_OK wall=...s`。

#### Step 0(b) — 全量 `./pkg/turn` 基线（并再次打印 `START_BASE`）

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
test -z "$(git status --porcelain)" || { echo "STOP: worktree dirty before baseline"; exit 1; }
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/turn -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: baseline pkg/turn failed rc=$rc top_fail=$top_fail build_failed=$build_failed"
  exit 1
fi
echo "START_BASE=$(git rev-parse HEAD)"
echo "STEP0_TURN_BASE_OK wall=$((t1 - t0))s"
```

预期：exit 0，看到包结果 `ok`，打印 `START_BASE=<40位hex>`（应与顶部 Drift 打印的一致）和 `STEP0_TURN_BASE_OK wall=...s`。

#### Step 0(c) — 全量 `./pkg/turn -race` 基线

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go test -tags fts5 -race ./pkg/turn -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
race_warn=$(grep -c 'WARNING: DATA RACE' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || [ "$race_warn" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: baseline pkg/turn -race failed rc=$rc top_fail=$top_fail race_warn=$race_warn"
  exit 1
fi
echo "STEP0_TURN_RACE_BASE_OK wall=$((t1 - t0))s"
```

预期：exit 0，输出 `STEP0_TURN_RACE_BASE_OK wall=...s`（实测约 20s，远低于 3 分钟前台上限）。

#### Step 0(d) — 全量 `./pkg/architecture` 基线（直接要求 `ok`，不留任何基线文件）

宿主在 `b46f4aaf` 与 `80d33f90` 上 `pkg/architecture` 基线就是全绿（前提是 Bootstrap 已复制 `pkg/gateway/dist`），
所以基线与改后都直接断言整包 `rc=0` 且 `ok`，不使用 `/tmp/arch-before.txt` 或 FAIL 名单 diff。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: baseline pkg/architecture failed rc=$rc top_fail=$top_fail"
  exit 1
fi
echo "STEP0_ARCH_BASE_OK wall=$((t1 - t0))s"
```

预期：exit 0，输出 `STEP0_ARCH_BASE_OK wall=...s`。

### Step 1 — Part A 红测试（组 `s1-partA-test`，只改 `scheduler_test.go`）

给 `scheduler_test.go` 补上 `"bytes"` 与 `"log/slog"` 两个 stdlib import，并在文件末尾追加
`TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim`。测试断言三件事：

1. `StartFire` panic 不会带走进程（有 recover 时 `s.RunDue` 后进程存活并走到后续断言）。
2. claim 已释放：`waitIdle(t, s)` 在 2 秒内看到 `s.running` 清空，且日志包含 `cron: fire panicked`、`job=job-panic`、panic 值
   `the fire's runtime panicked`（`slog` TextHandler 对含空格的值加引号，子串匹配不受影响）。
3. 同一 job 下一轮能再 fire 一次：把可变时钟 `clock` 推到 `now.Add(2 * time.Hour)`（第一次 fire 已把 `next_run_at` 推到 `now+1h`，
   时钟不动则第二轮不触发；`FireRunState` 返回 `FireRun{}` 使 `fireAlive` 读到 `Alive == false` 不拦截），再 `RunDue` 一次后
   `cron: fire panicked` 出现恰好 2 次。

应用组 `s1-partA-test` 的全部 2 个块（生产代码 `scheduler.go` 一行不动）：

<!-- BEGIN EDIT id=s1-partA-imports path=pkg/turn/scheduler_test.go group=s1-partA-test -->
Find:
```go
import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)
```
Replace with:
```go
import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-partA-test-append path=pkg/turn/scheduler_test.go group=s1-partA-test -->
Find:
```go
	if len(order) != 2 || order[0] != "settle" || order[1] != "maintain" {
		t.Fatalf("order = %v, want settle then maintain", order)
	}
}
```
Replace with:
```go
	if len(order) != 2 || order[0] != "settle" || order[1] != "maintain" {
		t.Fatalf("order = %v, want settle then maintain", order)
	}
}

// TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim 钉住两件事：
// 一次 panic 的 fire 不能带走进程（Go 里任何 goroutine 的未恢复 panic 都会终止它），
// 也不能带走这个 job 的 claim——否则那个 job 永远不能再 fire。
func TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	var logs bytes.Buffer
	now := time.Date(2026, 3, 15, 8, 0, 0, 0, time.UTC)
	clock := now // 可变：第二轮 fire 之前要把它推过 next_run_at（见下面第二段注释）
	job := state.CronJob{ID: "job-panic", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", Prompt: "x", Enabled: true}
	if err := ApplySchedule(&job, now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("ApplySchedule: %v", err)
	}
	if err := store.InsertJob(ctx, job); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
	s := &Scheduler{
		Store:   store,
		AgentID: "main",
		Log:     slog.New(slog.NewTextHandler(&logs, nil)),
		Deps: SchedulerDeps{
			// StartFire 是注入进来的运行时回调，生产实现走完整的 run 启动
			// 路径；它 panic 就是本测试要模拟的事故。
			StartFire:    func(context.Context, CronFire) error { panic("the fire's runtime panicked") },
			FireRunState: func(context.Context, string) (FireRun, error) { return FireRun{}, nil },
			Now:          func() time.Time { return clock },
		},
	}

	s.RunDue(ctx)
	// waitIdle 等的是 s.running 清空；claim 没被释放的话它 2 秒后 Fatal。
	waitIdle(t, s)

	out := logs.String()
	if !strings.Contains(out, "cron: fire panicked") {
		t.Fatalf("a fire that panicked left no trace:\n%s", out)
	}
	if !strings.Contains(out, "job=job-panic") {
		t.Fatalf("the log line does not name the job:\n%s", out)
	}
	if !strings.Contains(out, "the fire's runtime panicked") {
		t.Fatalf("the log line does not carry the panic value:\n%s", out)
	}

	// claim 已经还回去了，所以同一个 job 下一轮还能被 fire 一次。
	// 第一次 fire 已经把 next_run_at 推到 now+1h（`nextFire` → `ParseSchedule("every 1h", now)`），
	// 而 `DueJobs` 只返回 `next_run_at <= now` 的行——**时钟停在 now，第二轮一条都不会 fire**。
	// 照既有 `TestSchedulerHoldsAJobWhileItsFireRuns` 的写法把时钟推过下一轮。
	clock = now.Add(2 * time.Hour)
	s.RunDue(ctx)
	waitIdle(t, s)
	if got := strings.Count(logs.String(), "cron: fire panicked"); got != 2 {
		t.Fatalf("the job fired %d times after its first fire panicked, want 2:\n%s", got, logs.String())
	}
}
```
<!-- END EDIT -->

**Verify（Part A 红态确认块，自身在确认红态正确时 exit 0）**：

未恢复 panic 发生在后台 fire goroutine 里，没有 `[recovered]` 标记。实测在 `go1.26.9` 下：Go 运行时终止测试二进制，
日志含 `panic: the fire's runtime panicked`（恰 1 次，0 次 `[recovered]`）、goroutine 栈（栈帧含 `scheduler_test.go` 与 `scheduler.go`），
包结果打印 `FAIL`；`go test` 命令本身的退出码是 **1**（测试二进制内部退出 status 2，`go test` 统一对外返回 1 并打印包级 `FAIL`）。
本块用 `-timeout=60s` 防挂死，单独一条 `go test` 只跑这一个目标测试。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
test "$(grep -c 'recover()' pkg/turn/scheduler.go || true)" = "0" || { echo "STOP: scheduler.go already modified before Part A red"; exit 1; }
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/turn -run '^TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim$' -count=1 -v -timeout=60s > "$log" 2>&1
rc=$?
t1=$(date +%s)
panic_cnt=$(grep -c 'panic:' "$log" || true)
exact_panic=$(grep -cF "panic: the fire's runtime panicked" "$log" || true)
recovered_cnt=$(grep -cF '[recovered]' "$log" || true)
goroutine_cnt=$(grep -c 'goroutine ' "$log" || true)
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^(panic:|FAIL|--- FAIL:|=== RUN)' "$log" || true
if [ "$rc" != "1" ] || [ "$panic_cnt" != "1" ] || [ "$exact_panic" != "1" ] || [ "$recovered_cnt" != "0" ] \
  || [ "$top_pass" != "0" ] || [ "$build_failed" != "0" ]; then
  echo "STOP: Part A red counts mismatch rc=$rc panic=$panic_cnt exact=$exact_panic recovered=$recovered_cnt pass=$top_pass build=$build_failed"
  tail -n 40 "$log"
  exit 1
fi
if [ "$goroutine_cnt" -lt 1 ] || ! grep -q 'scheduler_test.go' "$log" || ! grep -q 'scheduler.go' "$log" || ! grep -qE '^FAIL' "$log"; then
  echo "STOP: Part A red missing panic stack frames or FAIL line"
  tail -n 40 "$log"
  exit 1
fi
echo "PART_A_RED_OK go_test_rc=$rc panic_cnt=$panic_cnt recovered_cnt=$recovered_cnt top_pass=$top_pass build_failed=$build_failed wall=$((t1 - t0))s"
```

预期：Verify 块 exit 0，末行以 `PART_A_RED_OK go_test_rc=1 panic_cnt=1 recovered_cnt=0 top_pass=0 build_failed=0` 开头。
若它意外 PASS 了（`recover()` 已存在）或编译失败，按 STOP #5 停下报告。

### Step 2 — Part A 实现：三个 fire goroutine 加 recover（组 `s2-partA-impl`）

在三个 goroutine 各自的 `defer s.release(...)` **之后**紧接着注册 recover defer。日志用 `s.logger().Error(...)`：
排程与手动触发用 `"cron: fire panicked", "job", ...`，心跳用 `"heartbeat: fire panicked", "session", beat.SessionID`，
统一带 `"panic", recovered` 字段。不引入新 import，不加注释（保证 `recover()` 与 `fire panicked` 字面 grep 计数精确为 3）。

**defer 顺序（LIFO）是关键且必须保持这个写法**：Go 的 defer 后进先出。`defer s.release(...)` 第一个注册（最后执行），
recover defer 第二个注册（第一个执行）——panic 展开时 recover **先**把 panic 吃掉并写日志，然后 `s.release` 才释放 claim。
这样 claim 不会在 panic 还没恢复时就被放出去。测试断言的「claim 不泄漏、同 job 能再 fire」与 `-race` 同时验证这一点。

应用组 `s2-partA-impl` 的全部 3 个块：

<!-- BEGIN EDIT id=s2-partA-schedule path=pkg/turn/scheduler.go group=s2-partA-impl -->
Find:
```go
		go func(j state.CronJob) {
			defer s.release(j.ID)
			s.fire(ctx, j, "schedule")
		}(job)
```
Replace with:
```go
		go func(j state.CronJob) {
			defer s.release(j.ID)
			defer func() {
				if recovered := recover(); recovered != nil {
					s.logger().Error("cron: fire panicked", "job", j.ID, "panic", recovered)
				}
			}()
			s.fire(ctx, j, "schedule")
		}(job)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-partA-manual path=pkg/turn/scheduler.go group=s2-partA-impl -->
Find:
```go
	go func() {
		defer s.release(job.ID)
		s.fire(ctx, *job, "manual")
	}()
```
Replace with:
```go
	go func() {
		defer s.release(job.ID)
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger().Error("cron: fire panicked", "job", job.ID, "panic", recovered)
			}
		}()
		s.fire(ctx, *job, "manual")
	}()
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-partA-heartbeat path=pkg/turn/scheduler.go group=s2-partA-impl -->
Find:
```go
		go func(beat state.Heartbeat) {
			defer s.release("hb:" + beat.SessionID)
			s.fireHeartbeat(ctx, beat)
		}(hb)
```
Replace with:
```go
		go func(beat state.Heartbeat) {
			defer s.release("hb:" + beat.SessionID)
			defer func() {
				if recovered := recover(); recovered != nil {
					s.logger().Error("heartbeat: fire panicked", "session", beat.SessionID, "panic", recovered)
				}
			}()
			s.fireHeartbeat(ctx, beat)
		}(hb)
```
<!-- END EDIT -->

**Verify（Part A 绿态与顺序断言）**：

除了跑目标测试（单独一条 `go test`，要求 `rc=0`、`top_pass=1`），还用 awk 机械断言三处 `defer s.release(` 每一处的下一行都是
`defer func() {`、再下一行含 `recover()`（即 `release` 仍是第一个注册的 defer），并断言 `defer s.release` 行本身在 diff 中零增删。
另起一条独立 `go test` 跑既有正对照 `TestSchedulerHoldsAJobWhileItsFireRuns` 证明调度器测试环境健康。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
log2=$(mktemp /private/tmp/fb-480-log2.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log" "$log2"' 0
test "$(grep -c 'recover()' pkg/turn/scheduler.go || true)" = "3" || { echo "STOP: recover() count != 3"; exit 1; }
test "$(grep -c 'fire panicked' pkg/turn/scheduler.go || true)" = "3" || { echo "STOP: fire panicked count != 3"; exit 1; }
test "$(grep -c 'defer s.release(' pkg/turn/scheduler.go || true)" = "3" || { echo "STOP: defer s.release count != 3"; exit 1; }
awk '/defer s\.release\(/ { cnt++; if ((getline l1) <= 0 || l1 !~ /^[[:space:]]*defer func\(\) \{$/) bad=1; if ((getline l2) <= 0 || l2 !~ /recover\(\)/) bad=1 } END { exit !(cnt==3 && bad==0) }' pkg/turn/scheduler.go || { echo "STOP: LIFO recover-after-release order violated"; exit 1; }
if git diff HEAD -- pkg/turn/scheduler.go | grep -E '^[+-].*defer s\.release'; then
  echo "STOP: existing defer s.release lines were modified"
  exit 1
fi
test -z "$(gofmt -l pkg/turn/scheduler.go pkg/turn/scheduler_test.go)" || { echo "STOP: gofmt not clean on scheduler files"; gofmt -l pkg/turn/scheduler.go pkg/turn/scheduler_test.go; exit 1; }
rc=0
go vet -tags fts5 ./pkg/turn > "$log" 2>&1
rc=$?
if [ "$rc" != "0" ]; then cat "$log"; echo "STOP: go vet pkg/turn failed rc=$rc"; exit 1; fi
rc=0
go test -tags fts5 ./pkg/turn -run '^TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim$' -count=1 -v -timeout=60s > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
named_pass=$(grep -c '^--- PASS: TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
if [ "$rc" != "0" ] || [ "$top_pass" != "1" ] || [ "$top_fail" != "0" ] || [ "$named_pass" != "1" ] || [ "$build_failed" != "0" ]; then
  cat "$log"
  echo "STOP: Part A target test not green rc=$rc pass=$top_pass fail=$top_fail"
  exit 1
fi
rc2=0
go test -tags fts5 ./pkg/turn -run '^TestSchedulerHoldsAJobWhileItsFireRuns$' -count=1 -v -timeout=60s > "$log2" 2>&1
rc2=$?
top_pass2=$(grep -c '^--- PASS: ' "$log2" || true)
if [ "$rc2" != "0" ] || [ "$top_pass2" != "1" ] || [ "$(grep -c 'build failed' "$log2" || true)" != "0" ]; then
  cat "$log2"
  echo "STOP: positive control TestSchedulerHoldsAJobWhileItsFireRuns failed"
  exit 1
fi
echo "PART_A_GREEN_OK recover=3 release_first=3 top_pass=$top_pass top_fail=$top_fail ctrl_pass=$top_pass2 gofmt_clean=1 vet_ok=1"
```

预期：exit 0，末行 `PART_A_GREEN_OK recover=3 release_first=3 top_pass=1 top_fail=0 ctrl_pass=1 gofmt_clean=1 vet_ok=1`。
失败触发 STOP #6。

### Step 3 — Part B 红测试（组 `s3-partB-test`，只改 `events_test.go`）

在 `pkg/turn/events_test.go` 末尾追加 `TestAbandonedRunReaperStopInterruptsItsFirstPass`。
fixture 结构照抄同文件 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（`:649`）前半段（建临时 state DB、一个 `s1` session、
`owner-dead` 持有 lease 后创建一个 run 再 `stopLease()` 使其成为可被回收的遗弃 run）。所需 import（`context`、`path/filepath`、
`sync`、`time`、`state`、`require`）**全部已在 `events_test.go` 顶部**，所以本组只有 1 个追加块、不改 import。

测试语义（先读清楚，不要把「5 秒超时上限」误当成「断言 stop 立刻返回」）：

- fake `Settle` 在第一次进入时 `close(settling)` 通知主测试，然后阻塞在 `<-settleCtx.Done()`——它**尊重交下来的 ctx**。
- 传给 `Start` 的外层 `ctx` 是 `context.Background()`（永不取消），所以只有 `loopCtx` 被取消才能让 `Settle` 返回。
- 修复前：首轮 `ReapOnce(ctx)` 拿到永不取消的 `ctx`，`stop()` 里的 `cancel()`（取消的是 `loopCtx`）对首轮无效，`stop()` 卡在 `<-done` 上；
  测试在 5 秒 `time.After` 处触发 `t.Fatal("stop() waited on a first pass it should have been able to interrupt")`——**确定性、约 5 秒就结束**，
  不是 60 秒的 `go test -timeout` 崩溃，也不是 panic。卡住的 goroutine 不阻塞测试进程退出（`t.Fatal` 后测试二进制照常以 FAIL 退出）。

应用组 `s3-partB-test` 的 1 个块（此时 `events.go` 生产代码仍未改）：

<!-- BEGIN EDIT id=s3-partB-test-append path=pkg/turn/events_test.go group=s3-partB-test -->
Find:
```go
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Start blocked on its first pass")
	}
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never ran in the background")
	}
	close(release)
	stop()
}
```
Replace with:
```go
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Start blocked on its first pass")
	}
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never ran in the background")
	}
	close(release)
	stop()
}

// TestAbandonedRunReaperStopInterruptsItsFirstPass 钉住 stop() 的契约：
// 它取消的是回收器自己的 loopCtx，所以首轮也必须跑在那个 ctx 上——
// 否则一次 stop() 要等一个它管不着的调用方 ctx 才能返回。
//
// 注意这里断言的不是「stop() 立刻返回」：Settle 转发到的
// CollectRunDeliverables 用 context.WithoutCancel 刻意脱离取消
// （deliverables.go 的 top-up 入口），一个被取消的 turn 已经写下的文件仍然是用户该收到的。
// 本测试的 Settle 自己尊重 ctx，所以它验的是 ReapOnce 把哪个 ctx 交了下来。
func TestAbandonedRunReaperStopInterruptsItsFirstPass(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stopLease, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	_, err = dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	stopLease()

	settling := make(chan struct{})
	var once sync.Once
	reaper := AbandonedRunReaper{
		Runs: dead,
		Settle: func(settleCtx context.Context, _, _ string) {
			once.Do(func() { close(settling) })
			// 尊重交下来的 ctx：这正是本测试要观察的那个 ctx。
			<-settleCtx.Done()
		},
		Publish: func(context.Context, string, string, string, any) error { return nil },
	}

	// Start 的调用方 ctx 永远不会被取消（Background），所以只有 loopCtx
	// 能让 Settle 返回。
	stop := reaper.Start(ctx)
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never reached Settle")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop() waited on a first pass it should have been able to interrupt")
	}
}
```
<!-- END EDIT -->

**Verify（Part B 红态确认 + owner 裁决守卫正对照）**：

先确认 `events.go` 首轮仍是 `r.ReapOnce(ctx)`（Part B 生产代码未动）；第一条 `go test` 单独跑新测试确认行为性 FAIL
（实测 `go test` `rc=1`、`top_fail=1`、`top_pass=0`、精确失败文案恰 1 次、`test timed out` 0 次、`panic:` 0 次、`build failed` 0 次，
整条命令含编译约 10 秒，远低于 `-timeout=60s`）；第二条**独立** `go test` 跑 owner 裁决守卫
`TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 确认仍绿（`top_pass=1`）。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
log2=$(mktemp /private/tmp/fb-480-log2.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log" "$log2"' 0
test "$(grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go || true)" = "1" || { echo "STOP: events.go first pass already changed before Part B red"; exit 1; }
test "$(grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go || true)" = "1" || { echo "STOP: r.ReapOnce(loopCtx) count != 1 before Part B impl"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass(' pkg/turn/events_test.go || true)" = "1" || { echo "STOP: owner guard func count != 1"; exit 1; }
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/turn -run '^TestAbandonedRunReaperStopInterruptsItsFirstPass$' -count=1 -v -timeout=60s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
named_fail=$(grep -c '^--- FAIL: TestAbandonedRunReaperStopInterruptsItsFirstPass ' "$log" || true)
fail_msg=$(grep -cF 'stop() waited on a first pass it should have been able to interrupt' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
timed_out=$(grep -c 'test timed out' "$log" || true)
panics=$(grep -c 'panic:' "$log" || true)
grep -E '^(--- FAIL:|FAIL|ok)' "$log" || true
if [ "$rc" != "1" ] || [ "$top_pass" != "0" ] || [ "$top_fail" != "1" ] || [ "$named_fail" != "1" ] \
  || [ "$fail_msg" != "1" ] || [ "$build_failed" != "0" ] || [ "$timed_out" != "0" ] || [ "$panics" != "0" ]; then
  echo "STOP: Part B red mismatch rc=$rc pass=$top_pass fail=$top_fail msg=$fail_msg timeout=$timed_out panic=$panics build=$build_failed"
  tail -n 40 "$log"
  exit 1
fi
rc2=0
go test -tags fts5 ./pkg/turn -run '^TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass$' -count=1 -v -timeout=60s > "$log2" 2>&1
rc2=$?
guard_pass=$(grep -c '^--- PASS: ' "$log2" || true)
if [ "$rc2" != "0" ] || [ "$guard_pass" != "1" ] || [ "$(grep -c 'build failed' "$log2" || true)" != "0" ]; then
  cat "$log2"
  echo "STOP: owner guard TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass failed before Part B impl"
  exit 1
fi
echo "PART_B_RED_OK red_rc=$rc red_fail=$top_fail fail_msg=$fail_msg guard_pass=$guard_pass build_failed=$build_failed wall=$((t1 - t0))s"
```

预期：exit 0，末行以 `PART_B_RED_OK red_rc=1 red_fail=1 fail_msg=1 guard_pass=1 build_failed=0` 开头。不符触发 STOP #7。

### Step 4 — Part B 实现：首轮改用 `loopCtx`（组 `s4-partB-impl`）

把 `pkg/turn/events.go:543-555` 一段原子替换：完整保留 `owner, 2026-11-21` 裁决原文，只在原注释末尾追加说明首轮与后续轮次共用 loop ctx 的
英文注释，并把首轮 `r.ReapOnce(ctx)` 改为 `r.ReapOnce(loopCtx)`。`loopCtx, cancel := context.WithCancel(context.Background())` 一行**不改**。

改完之后 `Start` 的 `ctx` 形参不再被函数体使用。这是预期的、合法的 Go（Go 只报未使用的局部变量和 import，不报未使用的函数形参）：
`go vet` 不会报，`gofmt` 也不会报。**保持函数签名行 `func (r AbandonedRunReaper) Start(ctx context.Context) (stop func()) {` 逐字不变**——
不要删形参（那是签名变更，会牵动 `serve_run.go:218`、`notify.go:1934` 与测试调用点），不要把参数名改成 `_`，也不要加 `_ = ctx` 凑数。

应用组 `s4-partB-impl` 的 1 个块：

<!-- BEGIN EDIT id=s4-partB-first-pass-loopctx path=pkg/turn/events.go group=s4-partB-impl -->
Find:
```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead).
func (r AbandonedRunReaper) Start(ctx context.Context) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ReapOnce(ctx)
```
Replace with:
```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead). Every pass, the first included, runs on the loop's own
// context, so stop reaches the pass in flight; the caller's context decides
// when the reaper was built, not how long a pass may run. A Settle already in
// progress still runs to its own bound: CollectRunDeliverables detaches from
// cancellation on purpose, because a cancelled turn's writes are still the
// user's to receive.
func (r AbandonedRunReaper) Start(ctx context.Context) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ReapOnce(loopCtx)
```
<!-- END EDIT -->

**Verify（Part B 绿态 + owner 裁决守卫 + `WithoutCancel` 未动）**：

先用 `go test -list '^TestAbandonedRunReaper'` 实测匹配到的顶层测试数（预期恰好 4 个：3 个既有 + 1 个新增），
再一次性运行 `-run '^TestAbandonedRunReaper'`，要求这 **4** 个测试全部 PASS（脚本同时核对 4 个精确名字的 `--- PASS:` 行各 1 次）。
如果 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 挂了，说明首轮位置被挪动了，违反 owner 裁决（STOP #8）。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
list_log=$(mktemp /private/tmp/fb-480-list.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$list_log"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$list_log" "$log"' 0
test "$(grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go || true)" = "0" || { echo "STOP: r.ReapOnce(ctx) count != 0"; exit 1; }
test "$(grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go || true)" = "2" || { echo "STOP: r.ReapOnce(loopCtx) count != 2"; exit 1; }
test "$(grep -c 'owner, 2026-11-21' pkg/turn/events.go || true)" = "1" || { echo "STOP: owner ruling comment count != 1"; exit 1; }
test "$(grep -cF 'func (r AbandonedRunReaper) Start(ctx context.Context) (stop func())' pkg/turn/events.go || true)" = "1" || { echo "STOP: Start signature line changed"; exit 1; }
test "$(grep -c '_ = ctx' pkg/turn/events.go || true)" = "0" || { echo "STOP: _ = ctx added"; exit 1; }
test "$(grep -c 'context.WithoutCancel(ctx), turnDeliverableTimeout' pkg/turn/deliverables.go || true)" = "1" || { echo "STOP: deliverables WithoutCancel count != 1"; exit 1; }
test -z "$(git diff HEAD -- pkg/turn/deliverables.go)" || { echo "STOP: deliverables.go modified"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass(' pkg/turn/events_test.go || true)" = "1" || { echo "STOP: owner guard func count != 1"; exit 1; }
test -z "$(gofmt -l pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go)" || { echo "STOP: gofmt not clean"; exit 1; }
rc=0
go vet -tags fts5 ./pkg/turn > "$log" 2>&1
rc=$?
if [ "$rc" != "0" ]; then cat "$log"; echo "STOP: go vet pkg/turn failed"; exit 1; fi
rc_list=0
go test -tags fts5 ./pkg/turn -list '^TestAbandonedRunReaper' -count=1 -timeout=60s > "$list_log" 2>&1
rc_list=$?
list_n=$(grep -c '^TestAbandonedRunReaper' "$list_log" || true)
if [ "$rc_list" != "0" ] || [ "$list_n" != "4" ]; then
  cat "$list_log"
  echo "STOP: TestAbandonedRunReaper -list count != 4 (got $list_n, rc=$rc_list)"
  exit 1
fi
rc=0
go test -tags fts5 ./pkg/turn -run '^TestAbandonedRunReaper' -count=1 -v -timeout=60s > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^--- (PASS|FAIL): ' "$log" || true
if [ "$rc" != "0" ] || [ "$top_pass" != "4" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ]; then
  echo "STOP: TestAbandonedRunReaper suite not all green rc=$rc pass=$top_pass fail=$top_fail"
  exit 1
fi
for name in \
  TestAbandonedRunReaperReportsEachEndingOnce \
  TestAbandonedRunReaperSettlesDeliverablesBeforeTheEnding \
  TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass \
  TestAbandonedRunReaperStopInterruptsItsFirstPass; do
  test "$(grep -c "^--- PASS: $name " "$log" || true)" = "1" || { echo "STOP: missing PASS for $name"; exit 1; }
done
echo "PART_B_GREEN_OK listed=$list_n top_pass=$top_pass top_fail=$top_fail without_cancel_untouched=1 vet_ok=1 gofmt_clean=1"
```

预期：exit 0，末行 `PART_B_GREEN_OK listed=4 top_pass=4 top_fail=0 without_cancel_untouched=1 vet_ok=1 gofmt_clean=1`。

### Step 5 — 全套门禁（四块串行依次跑，全部在改动后代码上）

为什么 consumer 侧只跑 `go vet` 而不跑全量 `pkg/gateway`/`pkg/tui` 测试：`AbandonedRunReaper.Start` 的两个生产调用点
`pkg/gateway/serve_run.go` 与 `pkg/tui/notify.go` 一行不改，签名也没变；`go vet -tags fts5 ./pkg/turn ./pkg/gateway ./pkg/tui`
会把三包及测试文件一起编译检查（覆盖 `run_control_test.go` 的 `startGatewayReaper` 接线编译）。
全量 `pkg/tui` 测试在本机约 236s，不作为本计划的前台门禁；本包 `pkg/turn` 全量、全量 `-race` 与 `pkg/architecture` 全量都跑且都已在基线验证全绿。

#### Step 5(a) — `gofmt` 与三包 `go vet`

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
FILES="pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go"
unfmt=$(gofmt -l $FILES)
test -z "$unfmt" || { echo "STOP: gofmt -l not empty:"; printf '%s\n' "$unfmt"; exit 1; }
t0=$(date +%s)
rc=0
go vet -tags fts5 ./pkg/turn ./pkg/gateway ./pkg/tui > "$log" 2>&1
rc=$?
t1=$(date +%s)
if [ "$rc" != "0" ]; then
  cat "$log"
  echo "STOP: go vet 3 packages failed rc=$rc"
  exit 1
fi
echo "STEP5_FORMAT_VET_OK gofmt_clean=1 vet_ok=1 wall=$((t1 - t0))s"
```

预期：exit 0，`STEP5_FORMAT_VET_OK gofmt_clean=1 vet_ok=1 wall=...s`。

#### Step 5(b) — 全量 `./pkg/turn`（非 race）

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/turn -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: full pkg/turn failed after change rc=$rc top_fail=$top_fail"
  exit 1
fi
echo "STEP5_TURN_FULL_OK wall=$((t1 - t0))s"
```

预期：exit 0，包结果 `ok`，末行 `STEP5_TURN_FULL_OK wall=...s`（基线全绿，改后也必须全绿 0 FAIL）。

#### Step 5(c) — 全量 `./pkg/turn -race`

这是必须保留的全量 race 门禁：Part A 在 recover 里读 `s.logger()` 并与 `s.release`/`s.mu` 先后运行；Part B 首轮在 loop goroutine
上跑 `ReapOnce(loopCtx)` 而 `stop()` 在调用方 goroutine 上 `cancel()` 并等 `<-done`。基线与改后实测均约 20s，整包前台跑完。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go test -tags fts5 -race ./pkg/turn -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
race_warn=$(grep -c 'WARNING: DATA RACE' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || [ "$race_warn" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: full pkg/turn -race failed rc=$rc top_fail=$top_fail race_warn=$race_warn"
  exit 1
fi
echo "STEP5_TURN_RACE_OK wall=$((t1 - t0))s"
```

预期：exit 0，包结果 `ok`，末行 `STEP5_TURN_RACE_OK wall=...s`。

#### Step 5(d) — 全量 `./pkg/architecture`（证明 `TestEngineLogsCarryContext` 与 fan-out 预算通过）

`TestEngineLogsCarryContext`（`cache_test.go:2152`）与 `TestFanOutOnlyShrinks`（`cache_test.go:263`）都在这个包里。
本计划没有给任何生产 `.go` 文件新增 import（`scheduler.go` 与 `events.go` 早已 import `log/slog`），也没有改 SQL，
所以不需要运行 `scripts/package-graph.sh` 或任何 SQL 快照生成器。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
t0=$(date +%s)
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=180s > "$log" 2>&1
rc=$?
t1=$(date +%s)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^ok[[:space:]]' "$log" || true
if [ "$rc" != "0" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ] || ! grep -qE '^ok[[:space:]]' "$log"; then
  cat "$log"
  echo "STOP: full pkg/architecture failed after change rc=$rc top_fail=$top_fail"
  exit 1
fi
echo "STEP5_ARCH_OK wall=$((t1 - t0))s"
```

预期：exit 0，包结果 `ok`，末行 `STEP5_ARCH_OK wall=...s`。失败触发 STOP #10。

### Step 6 — 提交（仅 1 笔提交，只在 Step 0–5 全部通过后执行）

确认 Step 5 四块都 exit 0 后再运行本块。默认 footer 是 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；
只有当你自己 UI footer 的 Model@Effort 与 `qoqo/Kimi-K3.2-Flash@max` 不同时，才把 heredoc 中那一行 `Executed-by:` 的值替换为
你 footer 的精确 `<provider>/<ModelName>@<effort>` 值（`scripts/check-commit-message.sh` 会校验格式）；永远不要写 `kmodel`。

```bash
msg=$(mktemp /private/tmp/fb-480-commit.XXXXXX) || exit 1
trap 'rm -f "$msg"' 0
cat > "$msg" <<'EOF'
fix(turn): recover panicking cron fires and cancel first reaper pass

Part A: register a recover defer after each fire goroutine's existing
defer s.release(...) (runDueJobs, RunNow, runDueHeartbeats). LIFO order
runs recover first so a runtime panic in StartFire or the heartbeat
runtime is logged via s.logger() instead of crashing the whole process,
and release still runs on unwind to free the claim.

Part B: run AbandonedRunReaper's first pass on loopCtx instead of the
caller's ctx so stop() cancels the in-flight first pass, keeping the
first pass inside the loop goroutine before the ticker (owner 2026-11-21)
and leaving CollectRunDeliverables' context.WithoutCancel bound intact.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { echo "STOP: check-commit-message.sh failed"; exit 1; }
git add pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go || { echo "STOP: git add failed"; exit 1; }
git commit -s -F "$msg" || { echo "STOP: git commit failed"; exit 1; }
rm -f "$msg"
body=$(git log -1 --format=%B)
test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "STOP: Signed-off-by count != 1"; exit 1; }
test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1" || { echo "STOP: total Signed-off-by lines != 1"; exit 1; }
test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" || { echo "STOP: Executed-by count != 1"; exit 1; }
test "$(printf '%s\n' "$body" | grep -ci 'kmodel' || true)" = "0" || { echo "STOP: commit contains kmodel"; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP: git status not clean after commit"; git status --porcelain; exit 1; }
git show --stat --oneline HEAD
echo "COMMIT_OK $(git rev-parse HEAD)"
```

预期：exit 0，`git show --stat` 显示恰好 4 个文件，末行 `COMMIT_OK <40位hex>`。失败触发 STOP #10。

## Test plan

| 测试 | 文件与位置 | 类型 | 断言与守卫内容 |
|---|---|---|---|
| `TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim`（新） | `pkg/turn/scheduler_test.go` 末尾 | 红（未恢复 panic 崩溃，`go test` rc=1）→绿（1 PASS） | 日志含 `cron: fire panicked`、`job=job-panic`、panic 值；`waitIdle` 确认 claim 释放；时钟推进后同 job 再 fire 一次（日志计数为 2） |
| `TestAbandonedRunReaperStopInterruptsItsFirstPass`（新） | `pkg/turn/events_test.go` 末尾 | 红（5s 后行为性 FAIL，`rc=1`）→绿（约 0.01s PASS） | `stop()` 在 5 秒内打断首轮返回；测试内 `Settle` 尊重传入 ctx，证明 `ReapOnce` 收到的是 `loopCtx` |
| `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（既有守卫） | `pkg/turn/events_test.go:649` | owner 2026-11-21 裁决守卫 | `Start` 不阻塞调用方、首轮在后台 loop goroutine 跑；`^func` 声明计数为 1 |
| `TestAbandonedRunReaperReportsEachEndingOnce`、`TestAbandonedRunReaperSettlesDeliverablesBeforeTheEnding`（既有） | `pkg/turn/events_test.go:190`、`:541` | 回归守卫 | 回收事件与 deliverable 先后顺序不变；与上面两个一起 `'^TestAbandonedRunReaper'` 共 4 PASS |
| `TestSchedulerHoldsAJobWhileItsFireRuns`（既有正对照）及全量 `pkg/turn`、全量 `-race` | `pkg/turn/scheduler_test.go:724` 等 | 回归守卫 | 正对照单独跑 1 PASS；全量 `pkg/turn` 与全量 `-race` 均 `ok` rc=0 |
| `pkg/architecture` 全量（含 `TestEngineLogsCarryContext`、`TestFanOutOnlyShrinks`） | `pkg/architecture/` | 架构与日志规范守卫 | 整包 `ok` rc=0，0 `--- FAIL:` |

诚实说明验证边界：`RunNow` 与 `runDueHeartbeats` 两条路径没有各自单独的 panic 单测——三处 recover 是完全同构的 5 行形状，
为它们各造一套 fixture（心跳要 `DueHeartbeats` 行与 `StartHeartbeat`，手动要 `RunNow` 已存在 job 路径）只是重复。
它们由 Step 2 / Done D1 的三处精确计数（`recover()` 为 3、`fire panicked` 为 3、`defer s.release(` 为 3、逐处 LIFO 顺序 awk 检查）
加上全量 `./pkg/turn` 与全量 `-race` 继续全绿共同保证。**不要**为了能测而把三处抽成一个共用 `goFire` helper（STOP #4 / STOP #9）。

## Done criteria

所有条件必须全部满足（机器可检查）。**`plans/README.md` 与本计划文件的状态由 advisor 更新，绝不是你的 Done 项。**

按顺序运行 D1、D2、D3 三个代码块（放在 Step 6 提交之后执行；D1 用已提交两端 diff `git diff 002ae1f2 HEAD` 与工作区干净检查核对提交态，D2 重跑测试/vet/gofmt，D3 用字面 `BASE` 核对提交区间）。
运行 D3 前只做一件事：把第一行单引号里的 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 替换成你开工时 Drift / Step 0(b) 打印并记下的
`START_BASE`（40 位小写十六进制 `git rev-parse HEAD`），**其它行一个字符都不要改**，尤其不要依赖任何外部 shell 变量。
D1 内**不**用 `git diff HEAD` 冒充已提交 diff（提交后该命令恒空）：`deliverables.go` 与 `scheduler.go`/`events.go` 的基线 `002ae1f2` 到开工 `START_BASE` 均零 diff（Drift 已强制断言 2 个生产文件相对 `002ae1f2` 零提交/未提交差异，`deliverables.go` 本就不在任何前序串行计划 scope 内），故 D1 以 `git diff 002ae1f2 HEAD` 同时覆盖 Step 6 之后 amend/新增提交改坏 `defer s.release` 行或 `deliverables.go` 的情况；工作区未提交脏改由下方 `git status --porcelain` 与 D3 双重拒绝。

### Done D1 — 静态锚点、LIFO 顺序、生产文件最小 diff 守卫

```bash
test -z "$(git status --porcelain)" || { echo "FAIL D1: worktree not clean"; exit 1; }
test "$(grep -c 'recover()' pkg/turn/scheduler.go || true)" = "3" || { echo "FAIL D1: recover() != 3"; exit 1; }
test "$(grep -c 'fire panicked' pkg/turn/scheduler.go || true)" = "3" || { echo "FAIL D1: fire panicked != 3"; exit 1; }
test "$(grep -c 'defer s.release(' pkg/turn/scheduler.go || true)" = "3" || { echo "FAIL D1: defer s.release != 3"; exit 1; }
awk '/defer s\.release\(/ { cnt++; if ((getline l1) <= 0 || l1 !~ /^[[:space:]]*defer func\(\) \{$/) bad=1; if ((getline l2) <= 0 || l2 !~ /recover\(\)/) bad=1 } END { exit !(cnt==3 && bad==0) }' pkg/turn/scheduler.go || { echo "FAIL D1: recover not immediately after release"; exit 1; }
if git diff 002ae1f2 HEAD -- pkg/turn/scheduler.go pkg/turn/events.go | grep -E '^[+-].*defer s\.release'; then
  echo "FAIL D1: release defer lines modified"; exit 1
fi
test "$(grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go || true)" = "0" || { echo "FAIL D1: r.ReapOnce(ctx) != 0"; exit 1; }
test "$(grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go || true)" = "2" || { echo "FAIL D1: r.ReapOnce(loopCtx) != 2"; exit 1; }
test "$(grep -c 'owner, 2026-11-21' pkg/turn/events.go || true)" = "1" || { echo "FAIL D1: owner ruling != 1"; exit 1; }
test "$(grep -cF 'func (r AbandonedRunReaper) Start(ctx context.Context) (stop func())' pkg/turn/events.go || true)" = "1" || { echo "FAIL D1: Start signature changed"; exit 1; }
test "$(grep -cF 'loopCtx, cancel := context.WithCancel(context.Background())' pkg/turn/events.go || true)" = "1" || { echo "FAIL D1: loopCtx derivation changed"; exit 1; }
test "$(grep -c '_ = ctx' pkg/turn/events.go || true)" = "0" || { echo "FAIL D1: _ = ctx present"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass(' pkg/turn/events_test.go || true)" = "1" || { echo "FAIL D1: owner guard func count != 1"; exit 1; }
test "$(grep -c '^func TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim(' pkg/turn/scheduler_test.go || true)" = "1" || { echo "FAIL D1: Part A test func missing"; exit 1; }
test "$(grep -c '^func TestAbandonedRunReaperStopInterruptsItsFirstPass(' pkg/turn/events_test.go || true)" = "1" || { echo "FAIL D1: Part B test func missing"; exit 1; }
test "$(grep -c 'context.WithoutCancel(ctx), turnDeliverableTimeout' pkg/turn/deliverables.go || true)" = "1" || { echo "FAIL D1: WithoutCancel changed"; exit 1; }
test -z "$(git diff 002ae1f2 HEAD -- pkg/turn/deliverables.go)" || { echo "FAIL D1: deliverables.go committed diff not empty"; exit 1; }
if git diff 002ae1f2 -- pkg/turn/scheduler.go pkg/turn/events.go | grep -E '^\+func |^\+.*time\.(After|NewTimer|Sleep)'; then
  echo "FAIL D1: new top-level func or timer/After/Sleep added in production"; exit 1
fi
if git diff 002ae1f2 -- pkg/turn/scheduler.go pkg/turn/events.go | grep -E '^[+-][[:space:]]*"'; then
  echo "FAIL D1: production import lines changed"; exit 1
fi
echo "DONE_D1_OK recover=3 fire_panicked=3 release_first=3 reap_loopctx=2 owner_ruling=1 prod_imports_unchanged=1"
```

预期：exit 0，末行 `DONE_D1_OK recover=3 fire_panicked=3 release_first=3 reap_loopctx=2 owner_ruling=1 prod_imports_unchanged=1`。

### Done D2 — 两个新测试与守卫共 5 个顶层测试 PASS + `gofmt` / `go vet`

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GOTMPDIR=$(mktemp -d /private/tmp/fb-480-gt.XXXXXX) || exit 1
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-480-hm.XXXXXX) || { rm -rf "$GOTMPDIR"; exit 1; }
log=$(mktemp /private/tmp/fb-480-log.XXXXXX) || { rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; exit 1; }
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"; rm -f "$log"' 0
FILES="pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go"
test -z "$(gofmt -l $FILES)" || { echo "FAIL D2: gofmt -l not empty"; gofmt -l $FILES; exit 1; }
rc=0
go vet -tags fts5 ./pkg/turn ./pkg/gateway ./pkg/tui > "$log" 2>&1
rc=$?
if [ "$rc" != "0" ]; then cat "$log"; echo "FAIL D2: go vet failed rc=$rc"; exit 1; fi
rc=0
go test -tags fts5 ./pkg/turn -run 'TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim|TestAbandonedRunReaper' -count=1 -v -timeout=60s > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
build_failed=$(grep -c 'build failed' "$log" || true)
grep -E '^--- (PASS|FAIL): ' "$log" || true
if [ "$rc" != "0" ] || [ "$top_pass" != "5" ] || [ "$top_fail" != "0" ] || [ "$build_failed" != "0" ]; then
  cat "$log"
  echo "FAIL D2: focused suite not 5 PASS rc=$rc pass=$top_pass fail=$top_fail"
  exit 1
fi
echo "DONE_D2_OK top_pass=$top_pass top_fail=$top_fail vet_ok=1 gofmt_clean=1"
```

预期：exit 0，末行 `DONE_D2_OK top_pass=5 top_fail=0 vet_ok=1 gofmt_clean=1`。

### Done D3 — Final scope and commit gate（单块自包含 POSIX `/bin/sh`，字面 `BASE`）

除把第一行单引号内的 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 换成开工 `START_BASE` 外，本块其它内容一字不改：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "STOP: BASE must be 40 lowercase hex"; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "STOP: BASE length != 40"; exit 1; }
git merge-base --is-ancestor "$BASE" HEAD || { echo "STOP: BASE is not an ancestor of HEAD"; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP: git status --porcelain not clean"; git status --porcelain; exit 1; }
test "$(git rev-list --count "$BASE..HEAD")" = "1" || { echo "STOP: BASE..HEAD commit count != 1"; exit 1; }
want=$(printf '%s\n' pkg/turn/events.go pkg/turn/events_test.go pkg/turn/scheduler.go pkg/turn/scheduler_test.go | LC_ALL=C sort)
changed=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
test "$changed" = "$want" || { echo "STOP: committed diff files != exact 4 in-scope files:"; printf '%s\n' "$changed"; exit 1; }
for c in $(git rev-list "$BASE..HEAD"); do
  for f in $(git diff-tree --no-commit-id --name-only -r "$c"); do
    case "$f" in
      pkg/turn/events.go|pkg/turn/events_test.go|pkg/turn/scheduler.go|pkg/turn/scheduler_test.go) ;;
      *) echo "STOP: commit $c touches out-of-scope file $f"; exit 1 ;;
    esac
  done
  m=$(mktemp /private/tmp/fb-480-verifymsg.XXXXXX) || exit 1
  git log -1 --format=%B "$c" > "$m"
  scripts/check-commit-message.sh "$m" || { rm -f "$m"; echo "STOP: commit $c failed check-commit-message.sh"; exit 1; }
  rm -f "$m"
  b=$(git log -1 --format=%B "$c")
  test "$(printf '%s\n' "$b" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "STOP: Signed-off-by count != 1"; exit 1; }
  test "$(printf '%s\n' "$b" | grep -c '^Signed-off-by:' || true)" = "1" || { echo "STOP: total Signed-off-by != 1"; exit 1; }
  test "$(printf '%s\n' "$b" | grep -c '^Executed-by:' || true)" = "1" || { echo "STOP: Executed-by count != 1"; exit 1; }
  test "$(printf '%s\n' "$b" | grep -ci 'kmodel' || true)" = "0" || { echo "STOP: commit contains kmodel"; exit 1; }
done
test -z "$(git diff --name-only "$BASE" HEAD -- pkg/turn/deliverables.go pkg/gateway/serve_run.go pkg/tui/notify.go pkg/gateway/run_control.go pkg/run/supervisor.go pkg/run/subagent.go plans)" || { echo "STOP: protected or plans files changed"; exit 1; }
echo "SCOPE_AND_COMMITS_OK"
```

预期：exit 0，最后一行精确为 `SCOPE_AND_COMMITS_OK`。

逐项勾选清单（ALL must hold，供复核对照，已由上面各块机械断言）：

- [ ] 顶部 Drift 输出 `DRIFT_OK`，Bootstrap 输出 `BOOTSTRAP_OK` 且 `git status --porcelain` 为空。
- [ ] Step 0 四块基线全绿（`go vet` 3 包 rc=0、全量 `pkg/turn` `ok`、全量 `pkg/turn -race` `ok` 且无 `DATA RACE`、全量 `pkg/architecture` `ok`），且在应用任何 `EDIT` 前完成。
- [ ] `s1-partA-test` 后 Part A 红态单独跑出 `PART_A_RED_OK`（`go test` rc=1、`panic: the fire's runtime panicked` 1 次、`[recovered]` 0 次、`build failed` 0 次），生产 `scheduler.go` 当时 `recover()` 为 0。
- [ ] `s2-partA-impl` 后 Part A 绿态 `PART_A_GREEN_OK`（目标测试 `top_pass=1 top_fail=0`，`recover()`/`fire panicked`/`defer s.release(` 均为 3，recover defer 紧随 `release` 注册）。
- [ ] `s3-partB-test` 后 Part B 红态 `PART_B_RED_OK`（`rc=1`、`top_fail=1`、精确失败文案 `stop() waited on a first pass it should have been able to interrupt` 1 次、0 超时 panic、0 `build failed`），同块内 owner 裁决守卫测试 `top_pass=1`。
- [ ] `s4-partB-impl` 后 Part B 绿态 `PART_B_GREEN_OK`（`-list` 计数 4，`-run '^TestAbandonedRunReaper'` 4 个测试全 PASS），`r.ReapOnce(ctx)` 为 0、`r.ReapOnce(loopCtx)` 为 2、`Start` 签名行未变、`deliverables.go` 零改动。
- [ ] Step 5(a)–(d) 全部 exit 0：4 个 in-scope 文件 `gofmt -l` 为空、`go vet` `pkg/turn pkg/gateway pkg/tui` rc=0、全量 `pkg/turn` 与全量 `pkg/turn -race` 均 `ok`、全量 `pkg/architecture` `ok`。
- [ ] Step 6 只产生 1 笔提交，`COMMIT_OK` 输出，`Signed-off-by` 与 `Executed-by` 各 1、`kmodel` 0；Done D1 `DONE_D1_OK`、D2 `DONE_D2_OK`、D3 `SCOPE_AND_COMMITS_OK` 全部 exit 0。
- [ ] `plans/` 下所有文件（含 `plans/README.md` 与本计划文件）零修改、未 stage、未 commit；最终 `git status --porcelain` 完全为空。

## STOP conditions

出现以下任一情况，**立即停止并报告**（写明触发的 STOP 编号、执行到哪一组/哪一块、相关命令的完整尾部输出与文件状态），
不要自行发挥、不要放宽判据、不要修改本计划或测试脚本里的期望来凑过：

1. **顶部 Drift 不通过或开工前树不干净**：4 个 in-scope 文件对 `002ae1f2` 的 `git diff` 非空、`git status --porcelain` 非空，
   或任一 pre-fix 内容锚计数不等于预期（`defer s.release(` 为 3，`recover()`/`fire panicked` 为 0，`r.ReapOnce(ctx)` 为 1，
   `r.ReapOnce(loopCtx)` 为 1，`owner, 2026-11-21` 为 1，`TestAbandonedRunReaper` 顶层函数为 3 等）。不要改用 `10a49b81` 或忽略 diff 硬闯。
2. **Bootstrap 失败或自举后工作区变脏**：`third_party/silk` 缺失或是 symlink、`pdfium.pc` 不存在、平台内部 symlink 建立失败、
   `pkg/gateway/dist` 拷贝失败，或 Bootstrap 后 `git status --porcelain` 非空。禁止把 `third_party/libtokenizers`/`pdfium` 做成顶层 symlink，
   禁止改动 `third_party/silk`，禁止联网下载依赖。
3. **Step 0 基线不绿**：`go vet` 三包非 0、全量 `./pkg/turn` 非 `rc=0`、全量 `./pkg/turn -race` 非 `rc=0` 或出现 `WARNING: DATA RACE`、
   全量 `./pkg/architecture` 非 `rc=0` 或无 `ok` 行。基线本身已坏时不能继续往下做红绿归因，停下报告基线原始日志。
4. **EDIT 匹配失败或需要越界修改**：任一 `BEGIN EDIT` 块的 `Find` 文本在目标文件中匹配次数不是恰好 1 次（0 次或多次），
   或发现必须改动 4 个 in-scope 文件之外的文件才能让编译或测试通过。禁止模糊匹配、禁止按行号跳行替换、禁止顺手改相邻代码。
5. **Step 1 Part A 红态不符**：`s1-partA-test` 后生产 `scheduler.go` 的 `recover()` 已非 0，或目标测试没有以未恢复 panic 崩溃
   （例如意外 PASS、`rc != 1`、缺 `panic: the fire's runtime panicked`、`[recovered]` 非 0、有 `--- PASS:`、有 `build failed`、
   缺 `scheduler_test.go`/`scheduler.go` 栈帧）。红测必须单独一条 `go test` 调用运行，不得和其它测试混在一个测试二进制里跑。
6. **Step 2 Part A 绿态或 defer 顺序守卫失败**：`recover()` / `fire panicked` / `defer s.release(` 计数不是 `3/3/3`，
   awk 的 LIFO 顺序检查失败（recover 未紧随 `defer s.release` 注册），`defer s.release` 行本身出现在 `git diff HEAD` 的增删行里，
   目标测试未 1 PASS 或正对照 `TestSchedulerHoldsAJobWhileItsFireRuns` 失败，或 `gofmt`/`go vet` 不净。不要把顺序写成 recover 在前、
   `release` 在后，也不要改用裸 `slog.Error` 或引入 `telemetry.Log`。
7. **Step 3 Part B 红态不符**：`s3-partB-test` 后 `events.go` 首轮已不是 `r.ReapOnce(ctx)`，或新测试未以 `rc=1` 行为性 FAIL
   （精确文案 `stop() waited on a first pass it should have been able to interrupt` 不为 1，或出现 `test timed out`、`panic:`、`build failed`），
   或既有 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 在这一步就已经失败。不要为了让红测「更像失败」去调长/调短 5 秒常量。
8. **owner 裁决或 `Start` 契约被破坏**：`owner, 2026-11-21` 计数不是 1；`loopCtx, cancel := context.WithCancel(context.Background())`
   被改；`Start` 的函数签名行 `func (r AbandonedRunReaper) Start(ctx context.Context) (stop func())` 被改（删 `ctx`、改名 `_`、改返回类型都不行）；
   加了 `_ = ctx`；首轮被挪出 loop goroutine 或被挪到 ticker 之后导致 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 失败
   （或任何既有 `TestAbandonedRunReaper*` 失败）。
9. **试图顺手做设计外改动**：想让 `stop()` 立刻返回而去改 `deliverables.go` 的 `context.WithoutCancel` 或 `turnDeliverableTimeout`；
   想在 recover 里 settle `fb_cron_runs`；想给 tick 循环加 recover；想改 `claim`/`release`/`fire`/`fireHeartbeat`/`SettleFires`/`ReapOnce` 逻辑；
   想抽公共 `goFire` helper；想改 `serve_run.go`/`notify.go`/`run_control.go`；想跑 `scripts/package-graph.sh`、SQL 快照生成器、`go clean -cache`
   或 `git stash`；想去编辑 `plans/README.md` 或本计划文件。这些全部超出契约，一律停下报告，不要实施。
10. **Step 5 门禁、Done、提交或 Scope 门禁失败**：`gofmt -l` 4 个文件非空、`go vet` 三包非 0、全量 `./pkg/turn` 或全量 `-race` 非 `ok`
    或出现新的 `DATA RACE`、全量 `pkg/architecture` 非 `ok`；`scripts/check-commit-message.sh` 非零、`Signed-off-by` 计数不是 1、
    `Executed-by:` 计数不是 1 或含 `kmodel`；`BASE` 未替换占位符、不是 40 位小写 hex 或不是 `HEAD` 祖先；`git rev-list --count "$BASE..HEAD"` 不是 1；
    `git diff --name-only "$BASE" HEAD` 排序后不等于精确 4 个 in-scope 文件；提交后 `git status --porcelain` 非空。
    禁止 `--no-verify`、禁止 amend 已有提交、禁止 push/merge。若 `-race` 报错，停下附上完整 race 报告，严禁随手加锁或 `git stash` 掩盖。

## Maintenance notes

- **一次 panic 的 fire 可能留下一条 open 的 `fb_cron_runs` 记录**（`StartRun` 成功之后、`StartFire` 内部 panic 的情况；若 panic 发生在
  `StartRun` 之前则没有记录）。它不会卡住 job：`fireAlive`（`scheduler.go:243`）读 `LatestOpenFire` 后问 `FireRunState`，
  拿到 `run.Alive == false` 就放行下一次 fire；`SettleFires`（`:340` 起）对 `!run.Ended` 的记录只是跳过。要彻底回收这种
  「open 但从未真正起过 run 的 fire」需要一个独立的小计划。现在有了 `cron: fire panicked` 日志，至少能直接查出这些记录的来源。
- **`s.logger()` 的 `Log` 字段可能为 nil**，`logger()`（`scheduler.go:134-139`）会退回 `slog.Default()`。recover 里调它是安全的：
  `logger()` 只读 `s.Log` 字段、不碰 `s.mu`，不会与 `s.release`（要拿 `s.mu`）形成锁顺序问题。
- **以后新增一个把运行时回调甩到 goroutine 上的地方**：照本计划的形状写——`defer s.release(key)` 先注册，recover 后注册
  （LIFO ⇒ 先恢复写日志、再释放 claim），日志走 `s.logger()`，消息前缀沿用子系统既有前缀（`cron: ` / `heartbeat: `）。
- **与 plan 479 的关系**：479 让「run 终态写不进去」等状态写失败留痕；本计划让「定时任务/心跳的运行时回调崩了」不致命且留日志。
  两者落地后，如果一条 `cron: fire panicked` 日志附近伴随 run 状态相关错误日志，说明 panic 发生在 run 已经建起来之后——那是排查入手点。
- **Part B 之后 `Start` 的外层 `ctx` 形参不被使用但刻意保留**（为了签名兼容与调用方不动）。将来若有人想从调用方 `ctx` 继承
  trace/tenant 等值，必须在构造 `loopCtx` 那一行（`events.go:551` 的 `context.WithCancel(context.Background())`）把所需值派生进去，
  而不能把首轮 `ReapOnce(loopCtx)` 改回 `ReapOnce(ctx)`——改回去会重新打断 `stop()` 对首轮的取消链路。

## Review notes

本文件由 advisor 刷新并做完整干跑验证；executor 不需要阅读本节也能执行上面所有步骤，但冷审查者应核对这些实测证据。

- **零 diff 基线核对（实测命令与结果）**：
  - `git diff 002ae1f2 b46f4aaf -- pkg/turn/scheduler.go pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go`：空。
  - `git diff 002ae1f2 80d33f90 -- <同4文件>`：空；`git log --oneline 002ae1f2..80d33f90 -- <同4文件>`：0 条提交。
  - `git diff 002ae1f2 b46f4aaf -- pkg/turn/deliverables.go`：同样为空（`deliverables.go` 在 `002ae1f2` 与 `b46f4aaf` 内容一致）。
  - `git diff 10a49b81 b46f4aaf -- <本计划4文件>` 虽然也是空，但**本计划任何地方都不用 `10a49b81` 做零 diff 判据**：原稿用 `10a49b81`
    对其它文件做的断言已因无关漂移失效或行号失真——例如 `deliverables.go` 的 `context.WithoutCancel(ctx), turnDeliverableTimeout`
    从原稿写的 `:259` 移到 `:366`、`turnDeliverableTimeout` 从 `:43` 移到 `:44`、recover 范例从 `:251-255` 移到 `:358-362`；
    `serve_run.go` 的 `.Start(ctx)` 从 `:212` 移到 `:218`；`notify.go` 从 `:1799` 移到 `:1934`；`run_control_test.go` 的 `startGatewayReaper`
    在 `:1615`（`ReapOnce(context.Background())` 在 `:1626`、`Start(context.Background())` 在 `:1627`）。正文与 Done 中的这些引用均已更新到当前源码实测值。
- **串行前置计划文件不相交核对**：567、568 已分别合入 `b46f4aaf` 与 `80d33f90`（`80d33f90` 即 568 的 `fix(gateway): refuse symlink targets on workspace file writes`），
  不碰本计划 4 文件；570（`pkg/channel`/`pkg/config/channels.go`）、573（刷新后 2 个 `controlplane*` 文件）、476（`pkg/run/subagent*`）、
  478（`pkg/tool/registry*`、`session_tools.go`、`pkg/run/runner.go`）、479（`pkg/run/supervisor*`、`subagent*`、`pkg/gateway/run_control.go`）
  的 In scope 清单逐一核对均不含本计划 4 文件，479 原文更明确把 `pkg/turn/events.go` 列为 out of scope。
- **原计划陈旧机制全部替换**：
  - 原稿 Step 1 写「`panic: the fire's runtime panicked [recovered]` 或裸的」二选一模糊预期——实测 `go1.26.9` 未恢复 panic 输出为裸的
    `panic: the fire's runtime panicked`（`[recovered]` 计数为 **0**），`go test` 命令退出码实测为 **1**（不是 2，`go test` 把测试二进制的 status 2
    映射为自己的 rc=1 并输出 `FAIL`），栈帧同时含 `scheduler_test.go` 与 `scheduler.go`。新 Step 1 Verify 把这些全部钉成精确等值断言，
    并加 `-timeout=60s` 与单测试独立 `go test` 调用。
  - 原稿 Part B 提示「需要 `sync` import（该文件若未引入则补上）」——实测 `events_test.go:6` **已经 import `"sync"`**，故 Part B 测试组
    只有 1 个纯追加块、零 import 改动；Part A 的 `scheduler_test.go` 则确实缺 `bytes` 与 `log/slog`，由 `s1-partA-test` 的 import 块一次补齐。
  - 原稿用共享 `/tmp/arch-before.txt` 与 `grep FAIL | diff` 做 `pkg/architecture` 判据——改为 Step 0(d) 与 Step 5(d) 直接断言整包 `rc=0`
    0 `--- FAIL:` 且有 `ok` 行（实测基线与改后都全绿 `ok`），零共享临时文件。
  - 原稿要求 `gofmt -l cmd pkg third_party plugins` 全仓扫描、`go vet ./...` 与全量 `pkg/gateway pkg/tui pkg/state` 测试（`pkg/tui` 约 236s）——
    收窄为 `gofmt -l` 精确 4 文件、`go vet -tags fts5 ./pkg/turn ./pkg/gateway ./pkg/tui`（覆盖两个 consumer 及 `run_control_test.go` 编译）、
    全量 `./pkg/turn`、全量 `./pkg/turn -race`、全量 `./pkg/architecture` 四个确定性套件。基线与改后全量 `-race` 实测都只有约 20s，
    故保留**全量** `-race` 而非聚焦子集。
  - 原稿 Done 的 `git diff 10a49b81` 和跨步骤保存基线文件全部去掉；本计划不依赖任何跨 shell 状态文件，每个临时 `GOTMPDIR`、`FOREBRAIN_HOME`
    与日志文件都由脚本内 `trap` 清理；`mktemp` 模板全部以 `XXXXXX` 结尾；`grep -c` 在命令替换里都带 `|| true`；所有 `go test` 带 `-tags fts5` 和 `-timeout`。
- **源码锚点与守卫核实**：
  - `s.logger()`（`scheduler.go:134`）返回 `*slog.Logger`，`log/slog` 已在 `scheduler.go:8` 引入，recover 片段照原稿用 `s.logger().Error(...)`。
  - `TestEngineLogsCarryContext` 的 `bareSlogCalls`（`pkg/architecture/cache_test.go:2249-2275`）只把 `selector.X` 为 `*ast.Ident` 且
    `Name == "slog"` 的包级调用列为违规；`s.logger().Error(...)` 的 `selector.X` 是 `CallExpr`，且 recover 闭包无 `context.Context` 形参——
    实测完整 `./pkg/architecture` `ok`，包含 `TestEngineLogsCarryContext` 与 `TestFanOutOnlyShrinks`。
  - `ReapOnce` 末尾还会调 `r.Recover(ctx)`（`events.go:520-522`），首轮换 `loopCtx` 后传入回调的确实是 `loopCtx`，但两个生产 `Recover` 回调都忽略传入参数并使用 `context.Background()`，故进行中的 `Recover` 仍须跑完、**不受** `stop()` 取消打断（本计划不改回调）；同理
    `CollectRunDeliverables` 的 `context.WithoutCancel`（`deliverables.go:366`）保证进行中的 deliverable 补齐不被半途取消。
- **Dry-run 逐字回放实测记录（针对本计划文件 `parse_plan` 解析结果回放，全部通过）**：
  在独立 detached worktree `/private/tmp/fb-dry-480`（起点 `b46f4aaff748f4a841d09f2608c4867157197ad1`，`go1.26.9 darwin/arm64`，
  `GOPROXY=off`）用 `/private/tmp/fb_plan_blocks.py` 的 `parse_plan` / `apply_blocks` / `bash_with` 回放本文件：
  18 个 `bash` 块 100% 通过 `/bin/sh -n` 且 **18/18 全部逐字实跑**（Bootstrap 额外跑了第 2 次验证幂等），7 个 `EDIT` 块
  （组分布 `s1-partA-test` 2、`s2-partA-impl` 3、`s3-partB-test` 1、`s4-partB-impl` 1）在应用时全部 `Find` 计数恰 1。整轮回放墙钟 **92.7s**，各块均远低于 170s：
  - 顺序与基线：Drift `DRIFT_OK`（`START_BASE=b46f4aaff748f4a841d09f2608c4867157197ad1`）→ Bootstrap 两次 `BOOTSTRAP_OK` →
    Step 0 四基线全绿且期间 4 文件对 `002ae1f2` 仍零 diff：`go vet` 3 包墙钟 1.01s；全量 `pkg/turn` `ok 4.916s`（墙钟 8.57s）；
    全量 `-race` `ok 8.779s`（墙钟 14.11s，0 `DATA RACE`）；全量 `architecture` `ok 3.700s`（墙钟 4.53s）。
  - Part A：`s1` 后确认生产两文件对 `HEAD` 零 diff，Step 1 红态 Verify exit 0（墙钟 2.52s），输出
    `PART_A_RED_OK go_test_rc=1 panic_cnt=1 recovered_cnt=0 top_pass=0 build_failed=0`，日志含裸 `panic: the fire's runtime panicked`
    与 `scheduler_test.go`/`scheduler.go` 栈帧；`s2` 后 `PART_A_GREEN_OK recover=3 release_first=3 top_pass=1 top_fail=0 ctrl_pass=1 gofmt_clean=1 vet_ok=1`（墙钟 6.04s）。
  - Part B：`s3` 后确认 `events.go` 对 `HEAD` 零 diff，Step 3 红态 Verify exit 0（墙钟 10.61s，其中测试内确定性 5s `t.Fatal`），输出
    `PART_B_RED_OK red_rc=1 red_fail=1 fail_msg=1 guard_pass=1 build_failed=0`（0 `test timed out`、0 `panic:`），精确失败文案
    `stop() waited on a first pass it should have been able to interrupt` 实测恰 1 次；`s4` 后
    `PART_B_GREEN_OK listed=4 top_pass=4 top_fail=0 without_cancel_untouched=1 vet_ok=1 gofmt_clean=1`（墙钟 5.55s，4 个 `TestAbandonedRunReaper*` 全部 PASS）。
  - Step 5 与 Done：5(a) `STEP5_FORMAT_VET_OK`（墙钟 1.01s）；5(b) 全量 `pkg/turn` `ok 4.794s`（墙钟 7.08s）；5(c) 全量 `-race` `ok 8.677s`（墙钟 11.59s）；
    5(d) 全量 `architecture` `ok 3.009s`（墙钟 4.02s）。D1/D2 在**提交前与提交后各跑一遍**均通过（D2 `top_pass=5 top_fail=0 vet_ok=1 gofmt_clean=1`）。
  - 提交与 Scope 正/反例：Step 6 一笔提交 `4 files changed, 134 insertions(+), 2 deletions(-)`（恰好 4 文件，`check-commit-message.sh`、
    `Signed-off-by` 1、`Executed-by` 1、`kmodel` 0 全过），输出 `COMMIT_OK`。D3 用字面 `BASE='b46f4aaff748f4a841d09f2608c4867157197ad1'`
    两次正向运行均 `rc=0` 且末行精确 `SCOPE_AND_COMMITS_OK`；**5 个反例全部 `rc=1` 被拦下**：①未替换的 `BASE` 占位符（原块逐字跑）→
    `STOP: BASE must be 40 lowercase hex`；②工作区有未跟踪文件 `fb480_untracked_probe.txt` → `STOP: git status --porcelain not clean`；
    ③多了一笔范围外文件提交 → `STOP: BASE..HEAD commit count != 1`；④单看「单笔提交但混入第 5 个文件」（另起干净 detached worktree 单独验证）→
    `STOP: committed diff files != exact 4 in-scope files:` 并列出多出的 `pkg/turn/zz_480_scope_probe.go`；⑤40 位合法 hex 但错误的 `BASE`
    → `STOP: BASE is not an ancestor of HEAD`。所有反例跑完恢复现场后再次正跑 D3 仍 `SCOPE_AND_COMMITS_OK`。
  - 清理：回放 `finally` 删除临时 worktree（`git worktree remove --force` + 目录确认不存在）与临时脚本目录，各块 `trap` 清理了全部
    `fb-480-gt.*` / `fb-480-hm.*` / 日志 / commit message 临时文件；主检出与 authoring worktree 源码未动、HEAD 未动、未 stage 未 commit。
- **Advisor 待办（executor 不做）**：`plans/README.md` 中 480 的表格摘要行与本计划文件顶部/Status 索引由 advisor 负责更新；executor 提交里
  严禁包含任何 `plans/` 文件（Done D3 已对 `$BASE..HEAD` 与 `plans/` diff 做了双重拦截）。

### 独立冷读评审与修订记录（advisor 记录）

- **第 1 个完整冷读轮次（全新独立 `subagent_type="plan"` 评审，未参与起草）**：`VERDICT: REVISE`，findings 为 **F1（MEDIUM）** 与 **F2（LOW）**。评审前后文件 sha256 均为 `6727366f3efeddcd2b8004c52bf288c2d344b21b57f254ef0d22498af2e7905c`、正文（自 `> **Executor instructions**` 起）sha256 均为 `b1a1e7521961749bd1656a15e1478e41d3cd723d1c1acc33ffb1f0b19ff3dd3b`，评审时 `EXEC_DIGEST` 首尾均为 `1ba409a197c90cd2f02fdc365e028a31b5dd272fefd56a15837518ccae555845`（作者值一致）。
- **评审除 F1/F2 外全部独立实测通过（一次性 clone `/private/tmp/fb-review480-*` 内链接 worktree 跑原块，已清理）**：
  - 块/结构：自写解析器与 `parse_plan` 一致（7 EDIT `s1=2,s2=3,s3=1,s4=1`、18 bash）；顺序 `Find` 全 1；累计文件集与各组边界精确；18/18 `/bin/sh -n`；44 个 `mktemp` 全 `/private/tmp/...XXXXXX`；无 `pipefail`/`<(`/`>`(/BRE `\|`/表格 `-run`；`rc=$?` 紧跟命令、`grep -c` 带 `|| true`、D3 字面 `BASE` 40 位小写 hex 校验、`"$BASE..HEAD"`、STOP 1–10 连续无悬空。Go 1.26.9 `-v` 口径实测 `=== RUN` 无缩进子测试（5 聚焦测试 `^=== RUN   Test[A-Za-z0-9_]*$` 与 `^--- PASS: ` 均为 5）。
  - 全链路原块实跑：Drift `DRIFT_OK`、Bootstrap 两次幂等 `BOOTSTRAP_OK`；Step 0 四基线全绿（vet 3 包、`pkg/turn` 全量、`-race` 全量 0 race、`pkg/architecture` 全量）；Part A 红 `PART_A_RED_OK go_test_rc=1 panic_cnt=1 recovered_cnt=0 top_pass=0 build_failed=0`（裸 panic 1、无 `[recovered]`，栈帧含 `scheduler_test.go`/`scheduler.go`；评审另跑原始 `go test` 核实真实 rc=1）与绿 `PART_A_GREEN_OK recover=3 release_first=3 top_pass=1 top_fail=0 ctrl_pass=1`；Part B 红 `PART_B_RED_OK red_rc=1 red_fail=1 fail_msg=1 guard_pass=1 build_failed=0`（~5.02s `t.Fatal`、0 `test timed out`/panic）与绿 `PART_B_GREEN_OK listed=4 top_pass=4 top_fail=0 without_cancel_untouched=1`；Step 5(a)–(d) 全绿（vet 3 包、全量 `pkg/turn`、全量 `-race`、全量 `pkg/architecture` `ok`）；Step 6 单提交（4 文件 `+134/−2`、signoff/Executed-by 各 1、无 `kmodel`）；D1/D2/D3 正向全过（D3 `SCOPE_AND_COMMITS_OK`）；D3 11 个反例全部 `rc=1` 无标记（含单笔 count=1 只改 `kmodel` footer 被块内 `kmodel` grep 拦下、`check-commit-message.sh` 单独跑放行 `kmodel` 实证）。Step 2 awk 顺序检查经错位 defer 样本实测能拒绝 recover 先于 release 或中间夹 defer 的错误形状。
  - 变异与覆盖边界实测（评审明确判为计划已诚实披露的非阻断边界、未开 finding）：Part A 行为 panic 单测直接覆盖 **schedule** 路径（测试名虽含 release，体确实断言 `s.running` 清空与同 job 再 fire + `cron: fire panicked` 计数）；删 `RunNow` manual 或 heartbeat recover 单跑行为测试不红，但完整 Step 2 绿块 B07 以 `recover()` 计数 !=3 拦下；LIFO 反序变异行为测试不红但 B07 awk 拦下——三处同构精确 `Replace` + D1 静态锚共同覆盖未单测两条路径（计划 lines 1266–1269 已披露）。Mut B（仅首轮 `r.ReapOnce(loopCtx)` 改回 `ctx`）使新 stop 测试 `rc=1` 精确文案失败，而 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 仍 PASS——证明新测试专钉首轮 ctx。日志守卫 `TestEngineLogsCarryContext` 源码核实只查包级 `slog.*` 标识符选择器，`s.logger().Error`（`selector.X` 为 `CallExpr`）与无参闭包按守卫明文规则合法通过；`s.logger()` nil 回退 `slog.Default()` 且不拿 `s.mu`，与 `s.release` 无锁环。Part B 测试 channel 门控无 sleep 竞态、`-race` 干净、红态泄漏 goroutine 只等 `settleCtx.Done()` 随独立单测进程退出。
  - 未跑项如实记录：未跑全量 `./pkg/gateway` 与 `./pkg/tui` 套件及真实 TUI/gateway 启动（计划门禁只对这些 consumer 跑 `go vet`，三包 vet 与独立 `go vet ./pkg/turn` 均已通过）。
- **F1（MEDIUM，D1 提交后用 `git diff HEAD` 造成已证实假绿）与修订（advisor 已落盘）**：
  - 证据：Done D1 原 line 1286 `git diff HEAD -- pkg/turn/scheduler.go pkg/turn/events.go` 与 line 1299 `git diff HEAD -- pkg/turn/deliverables.go` 在计划安排的 Step 6 提交后执行时，因工作树干净而恒空；评审在一次性 clone 内把 `defer s.release(j.ID)` 加注释改动 `--amend` 进同一笔提交（`gofmt` 干净），逐字跑 D1 与 D3 均 `rc=0` 假绿（D3 文件集合仍 4 文件）；把改动提交进 `deliverables.go` 时 D1 也 `rc=0`（只靠 D3 文件集拦）。
  - 修订：D1 开头新增 `test -z "$(git status --porcelain)"`（工作区未提交改动单独拒绝）；两处 `git diff HEAD --` 均改为**已提交两端 diff** `git diff 002ae1f2 HEAD --`（`deliverables.go` 错误文案改为 `deliverables.go committed diff not empty`）。选 `002ae1f2` 作 D1 基线端点依据：顶部 Drift 已断言 2 个生产文件相对 `002ae1f2` 提交 diff 与工作区 status 均空（且前序 573/476/478/479 均不碰 480 文件），`deliverables.go` 经评审核实在 `002ae1f2..dda7c965` 与当前 `dev` `25430b3a` 均零 diff、也不在任何前序串行计划 scope 内；因此 `002ae1f2..HEAD` 精确等于本计划提交改动，无需给 D1 增加第二个占位 `BASE` 替换点。D1 末行标记 `DONE_D1_OK ...` 不变；D3 字面 `START_BASE` 替换规则不变（散文 1275–1277 已同步说明 D1/D3 各自口径，删去“D1 不依赖提交状态”旧措辞）。Step 2 B07 与 Step 4 B09 中的 `git diff HEAD` 均在**提交前**运行、用于检查工作区未提交改动，评审确认合法，保持不动。
- **F2（LOW，散文误称 `Recover` 可被 `stop()` 取消打断）与修订（advisor 已落盘）**：
  - 证据：`events.go:520-522` 把 ctx 传给 `r.Recover(ctx)`，`done` 在其返回后才关；但两个生产 `Recover` 都忽略参数：`serve_run.go:212` `func(context.Context) { gw.recoverResolvedApprovalWaitsOnce() }`（`api_extra_approvals.go:44,49` 用 `context.Background()`）与 `pkg/tui/notify.go:1928`（`chat_session.go:1692,1696,1702` 全用 `context.Background()`），故首轮进入 `Recover` 后 `stop()` 仍须等它跑完。
  - 修订（纯散文，零块改动）：Current state Part B line 273–274 从可被 `stop()` 打断的例子中删去 `r.Recover(ctx)`，补明 `ReapOnce` 传 `loopCtx` 给 `Recover` 但两个生产 `Recover` 忽略参数用 `context.Background()` 的精确位置与「进行中 `Recover` 须跑完、本计划不改回调」边界；同批检查把 Maintenance 中另一处同型误述（原 line 1496“`Recover` 同样受 `stop()` 取消约束”）一并订正。lines 100（改前 BASE  caller ctx 时确实不受 `stop()` 控制）与 229–230（限定“尊重 ctx 的读写与回调”）经复核语义准确，保留。
- **advisor 修订后机械自检**：`parse_plan` 仍 7 EDIT（EDIT-only JSON sha256 `7d61b6982832d3e0f3bf6e9c406968725892f134af31b3edd598dd48c8235172`）与 18 bash，18 个 bash 全部 `/bin/sh -n` 通过；`DONE_D1_OK` 所在 D1 块内已无 `git diff HEAD`、含 `git diff 002ae1f2 HEAD`；修订后 `EXEC_DIGEST` 为 `60a2ce044ffd931828768a3b032c9fb6db28cab20f233d586e5cdf562951a847`（仅 D1 一个 bash 块变化，其余 17 个 bash 与全部 7 个 `EDIT` 未变）。
- **闭环状态（原审者 `subagent_continue` 聚焦复核，不计新完整轮）**：**`VERDICT: APPROVE`，`F1 | CLOSED`，`F2 | CLOSED`，`direct regressions: none`**。复核在全新 `git clone --no-hardlinks`（detached 当前 `dev` `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`，内部建 `.worktrees/exec480` 满足链接 worktree 守卫，预检确认 `002ae1f2` 到 `2be6d7c0` 在 4 个 scope 文件 + `deliverables.go` 共 5 文件上 diff 全空）中完成：
  - 密码学块差异证明：`EDIT_ONLY_SHA256` 首尾 `7d61b6982832d3e0f3bf6e9c406968725892f134af31b3edd598dd48c8235172`（7 个 `EDIT` 逐字节未变）；评审把索引 15 的 D1 块换回第 1 轮记录的原文后重算 `[blocks, bash_blocks]` canonical sha256，精确还原出第 1 轮 `EXEC_DIGEST` `1ba409a197c90cd2f02fdc365e028a31b5dd272fefd56a15837518ccae555845`——证明除 D1 外其余 17 个 bash 与全部 7 个 EDIT 零改动；D1 旧→新 diff 仅首行 `git status`、两处 `git diff 002ae1f2 HEAD`（含 `deliverables.go` 文案），末行 `DONE_D1_OK` 标记不变。复核前后 `EXEC_DIGEST` 均 `60a2ce044ffd931828768a3b032c9fb6db28cab20f233d586e5cdf562951a847`、文件 sha256 `336193cc7c53e9c038b82b01a145e3f26e061509b2bdc41fcc88566a470fa937`、正文 sha256 `4d5cfc24b74d906fd80ecbf4950ded82d2cc38a38ecd027211d12500b073304e`（本节追加后 `EXEC_DIGEST` 复核不变）。
  - 干净正向实跑（`2be6d7c0` 基线）：Drift `DRIFT_OK`、Bootstrap `BOOTSTRAP_OK`，四组按序应用（文件集 1→2→3→4 精确），额外实跑原 B07/B09 绿块通过，Step 6 单提交 `COMMIT_OK 3ad875d1...`（4 文件 `+134/−2`）；D1 `rc=0` `DONE_D1_OK recover=3 fire_panicked=3 release_first=3 reap_loopctx=2 owner_ruling=1 prod_imports_unchanged=1`、D2 `rc=0` `DONE_D2_OK top_pass=5 top_fail=0 vet_ok=1 gofmt_clean=1`、D3 字面 `BASE='2be6d7c0...'` `rc=0` 末行精确 `SCOPE_AND_COMMITS_OK`。
  - **对抗复测（全部真实 git/go/sh 原块）**：①Bypass 1（`defer s.release(j.ID)` 尾加注释后 `--amend`，仍 1 提交 4 文件、`gofmt` 干净）→ 新 D1 **`rc=1` 精确打印 `FAIL D1: release defer lines modified`、无 `DONE_D1_OK`**，而 D3 仍 `rc=0`（证明 D1 独立补上 D3 盲区）；恢复干净 C 后 D1+D3 复绿。②Bypass 2（`deliverables.go` 加注释保持 `WithoutCancel` 计数 1，amend 成含第 5 文件的单提交）→ 新 D1 **`rc=1` 精确打印 `FAIL D1: deliverables.go committed diff not empty`、无 `DONE_D1_OK`**（未依赖 D3 文件集检查）；恢复后复绿。③未提交 tracked 脏改 → 新 D1 **`rc=1` 精确 `FAIL D1: worktree not clean`**；清理后最终 D1+D2+D3 全 `rc=0`。
  - **F2 行号与全计划一致性核验**：在 `2be6d7c0` 用 `git show` 核对 `pkg/turn/events.go`：`if r.Recover != nil {` 在 `:520`、`r.Recover(ctx)` 在 `:521`、`}` 在 `:522`——F2 三处新引用的 **`events.go:520-522` 精确无误**，其余 `serve_run.go:212`、`api_extra_approvals.go:44,49`、`notify.go:1928`、`chat_session.go:1692,1696,1702` 全部命中。全计划 grep `Recover` + `取消`/`打断`/`stop()` 无残留矛盾断言（仅改前事实描述、限定“尊重 ctx”准确表述与 Review notes 标注为历史修订记录的文字）；line ~233 既有阅读参考 `:521-523`（`:521` 即调用行）属评审确认的非阻断旧参考写法，保留不改。
  - 临时 clone、内部 worktree、脚本与 scratch 已全清（`/private/tmp` 无 `fb-480-*`/`fb-review480-close-*` 残留，无引用残留进程），主检出全程只读、非 `plans/` status 为 0。
- **门禁状态（advisor）**：480 冷读门禁共 **1 个完整独立轮次**（REVISE，F1 MEDIUM + F2 LOW）+ **1 次同审者聚焦闭环**（APPROVE，F1/F2 均 CLOSED）→ **现已 APPROVE，具备执行条件**（按 owner 顺序排在 479 之后串行执行；D3 的 `BASE` 用开工 `START_BASE` 字面 40 hex，D1 用 `002ae1f2 HEAD` 无需额外替换）。


## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮 `APPROVE`（round 1 前曾有 REVISE 修订：F1 MEDIUM D1 `git diff HEAD` 恒空被 `--amend` 绕过、F2 LOW `Recover` ctx 散文误述，已由 advisor 修复 D1 为 `git diff 002ae1f2 HEAD` 并订正两处散文后原审者聚焦闭环 `APPROVE`；批准时 `EXEC_DIGEST` 即下述执行期 digest）。源码执行 0 修订轮（执行器首轮全绿，advisor 复核 `APPROVE` 后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-480-cron` / `exec-480-cron`（合并与复核完成后均已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。
- **BASE / commit**: `START_BASE = db48bb1706028b4e70937fbee2d03a213abdcba8`（含 476/478/479），唯一一笔提交 **`ef0a19a4930cc89f1d594c2679662339dda9e4b7`**（`fix(turn): recover panicking cron fires and cancel first reaper pass`），4 个范围内文件（`pkg/turn/scheduler.go` +15/0、`events.go` +7/−2、`scheduler_test.go` +58/0、`events_test.go` +54/0），合计 **4 files changed, 134 insertions(+), 2 deletions(-)**，`git status --porcelain` 提交后为空。
- **投递与计划一致性**：执行器从主检出只读计划文件按绝对路径读取块（计划 `EXEC_DIGEST` 首尾均 `60a2ce044ffd931828768a3b032c9fb6db28cab20f233d586e5cdf562951a847`），`edit_file` 按组序 `s1-partA-test`(2) → `s2-partA-impl`(3) → `s3-partB-test`(1) → `s4-partB-impl`(1) 应用 7 个 `EDIT`（`Find` 各 `count==1`），18 个无 slug bash 块按 Executor 派发对号表（Step 标题 + 首行）逐字运行。仅两处运行文本替换：bash #15 heredoc `Executed-by` 改为 `qoqo/Kimi-K3.2-Flash@high`（footer 展示名），bash #18 (`Done D3`) 第 1 行占位 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 换为字面 `START_BASE`（`db48bb17…`）；`002ae1f2` 固定比较基线未动。
- **advisor 独立复核（全部亲跑/亲自计算，非信报告自证）**：
  1. **EDIT 回放逐字节一致**：从 `BASE` git blob 顺序应用 7 个 `EDIT`（每块 `count(Find)==1`）所得 4 文件与提交 `ef0a19a4` 的 4 个 blob **逐字节相等**；`rev-list` 恰 1 提交、committed 文件集精确 4 文件、porcelain 空、保护文件（`deliverables.go`、`pkg/run/supervisor.go`、`pkg/gateway/run_control.go`、`plans/` 等）0 字节 diff、`scripts/check-commit-message.sh` 通过、`Signed-off-by` 精确 1/总 1、`Executed-by: qoqo/Kimi-K3.2-Flash@high` 1、`kmodel` 0。
  2. **Done 三块原样重跑（三块均自包含、不依赖保留目录，advisor 在 worktree 提交后直接重跑）**：D1 `rc=0` 输出 `DONE_D1_OK recover=3 fire_panicked=3 release_first=3 reap_loopctx=2 owner_ruling=1 prod_imports_unchanged=1`；D2 `rc=0` 输出 `DONE_D2_OK top_pass=5 top_fail=0 vet_ok=1 gofmt_clean=1`；D3（字面 `START_BASE`）`rc=0` 输出 `SCOPE_AND_COMMITS_OK`。
  3. **advisor 亲跑全量 `pkg/turn`**：提交后 worktree 内 `go test -tags fts5 ./pkg/turn -count=1 -timeout=120s` `rc=0`；合并后主检出（`dev` HEAD `ef0a19a4`）再跑全量 `go test -tags fts5 ./pkg/turn -count=1 -timeout=120s` 同样 `rc=0`（`POST_MERGE_480_SMOKE_OK`）。
  - **执行器报告的 18 块 marker 实测值**（advisor 已以字节回放与独立重跑交叉验证关键门禁）：`DRIFT_OK`、`BOOTSTRAP_OK`、`STEP0_VET_BASE_OK wall=15s`、`STEP0_TURN_BASE_OK wall=14s`、`STEP0_TURN_RACE_BASE_OK wall=24s`、`STEP0_ARCH_BASE_OK wall=4s`、`PART_A_RED_OK go_test_rc=1 panic_cnt=1 recovered_cnt=0 top_pass=0 build_failed=0 wall=7s`（裸 panic `the fire's runtime panicked` 恰 1 次）、`PART_A_GREEN_OK recover=3 release_first=3 top_pass=1 top_fail=0 ctrl_pass=1 gofmt_clean=1 vet_ok=1`、`PART_B_RED_OK red_rc=1 red_fail=1 fail_msg=1 guard_pass=1 build_failed=0 wall=15s`（失败文案精确为 `stop() waited on a first pass it should have been able to interrupt`）、`PART_B_GREEN_OK listed=4 top_pass=4 top_fail=0 without_cancel_untouched=1 vet_ok=1 gofmt_clean=1`、`STEP5_FORMAT_VET_OK`、`STEP5_TURN_FULL_OK`、`STEP5_TURN_RACE_OK`、`STEP5_ARCH_OK`（Step 5 各门全绿）、`COMMIT_OK ef0a19a4…` 及上述 D1/D2/D3。
- **Merge close-out**：主检出 `dev` 在 `db48bb17` 执行 `git merge --ff-only exec-480-cron` 快进到 `ef0a19a4930cc89f1d594c2679662339dda9e4b7`（无 lock 冲突），同批删 worktree、删分支、prune 完成，主检出非 `plans/` 与暂存区干净，`plans/` 保持未提交未 stage，从未 push。本项无 SQL/数据库改动，MySQL/PostgreSQL live 腿不适用。
- **Maintenance 披露与边界**：
  1. 三个 fire goroutine（`runDueJobs` schedule、`RunNow` manual、`runDueHeartbeats` heartbeat）都把 recover `defer` 注册在既有 `defer s.release(...)` **之后**（LIFO 先 `recover` 后 `release`），日志分别为 `"cron: fire panicked"`（带 `"job"`）与 `"heartbeat: fire panicked"`（带 `"session"`）；`s.logger()` 只读 `s.Log` 不取 `s.mu`，与 `s.release` 无锁序冲突。未抽 `goFire` helper、无新增生产顶层 `func`。
  2. 行为测试直接覆盖 schedule 路径（`TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim`）；manual 与 heartbeat 两处 recover 由静态计数（`recover()`=3、`fire panicked`=3、`defer s.release(`=3）、逐站点 `awk` 顺序检查与全量 `pkg/turn`/`-race` 承重（计划已披露、冷读接受）。Part B 由 `TestAbandonedRunReaperStopInterruptsItsFirstPass` 行为钉住（精确失败文案）及 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` owner 裁决守卫保护。
  3. 本计划只让首轮回收改用 `loopCtx` 使 `stop()` 能中断在途首轮 `ReapOnce`；**不**宣称 `stop()` 能取消在途 `Recover` 或交付物补写本身——两个生产 `Recover` 回调忽略传入 `ctx`（`serve_run.go:212`、`pkg/tui/notify.go:1928` 用 `context.Background()`），`CollectRunDeliverables` 仍用 `context.WithoutCancel(ctx), turnDeliverableTimeout`（`deliverables.go` 零 diff）。`Start` 保留原 `ctx` 形参且不加 `_ = ctx`（合法 Go，D1/D1 锚均过）。
