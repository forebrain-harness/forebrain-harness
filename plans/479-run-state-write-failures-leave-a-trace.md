# Plan 479: run 的终态写不进去时无声无息——会话被一个「已经结束」的 run 永久卡住，日志里查不到原因

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/supervisor.go
> pkg/run/subagent.go pkg/run/subagent_test.go pkg/gateway/run_control.go pkg/run/supervisor_test.go`
> 成功后，跑 `git diff --stat 10a49b81 -- <这五个文件>` 与 `git status --porcelain -- <这五个文件>`。
> **已知漂移（预期，不是 STOP）**：`10a49b81` 之后 dev 上已有 11 个提交，`pkg/run/subagent.go`（+148/−33）
> 与 `pkg/run/subagent_test.go`（+204/−19）被改过，所以第一条命令**非空是正常的**；第二条必须为空。
> 计划里所有行号都指 `10a49b81`，`subagent.go` 一律按符号重新定位
> （`func syncGeneralSubagentRunState`、`func continueSubagentRecord`）。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c '_ = o.RunRT\.' pkg/run/supervisor.go                 # 期望 7
> grep -c '_ = fac.Owner.RunRT\.' pkg/run/subagent.go           # 期望 3
> grep -c '_ = s.RunRT.SetStatus' pkg/gateway/run_control.go    # 期望 1
> ```

## Status

- **Priority**: P2（写失败本身罕见；但一旦发生，症状是**用户侧的**——会话拒绝新消息，
  而运维手上没有任何一条线索）
- **Effort**: S
- **Risk**: LOW（纯增量：只加日志，不改控制流、不改返回值、不加重试、不加定时器）
- **Depends on**: **plan 476**（两者都改 `pkg/run/subagent.go` 与 `pkg/run/subagent_test.go`，必须 476 先落地）。
  与 plan 478 同包不同文件（478 改 `runner.go` 与 `pkg/tool`），可并行。
  与 plan 480（被遗弃 run 的回收）语义相关但独立：480 修的是「谁来收拾」，本计划修的是「收拾失败要留痕」。
- **Category**: correctness / 可观测性（run + gateway）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

一个 run 结束时，它的终态要写回 `fb_runs`。这条写入在**三个**地方发生，
每一处都把错误丢掉了：

**`pkg/run/supervisor.go`——主 run 的收尾（7 处）**

```go
func (o Options) settleRunError(runCtx context.Context, runID string, err error) error {
	bg := context.Background()
	var rae *tool.RequiresActionError
	if errors.As(err, &rae) {
		o.suspendRun(runID)
		return err
	}
	_ = o.RunRT.ClearWait(bg, runID)                                     // :74
	// A refusal without words ends the turn the way a user cancel does: the
	// refusal is already recorded on the parked call, and the run says
	// cancelled rather than failed (plan 129).
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {
		_ = o.RunRT.SetStatus(bg, runID, state.RunStatusCancelled)       // :79
		_ = o.RunRT.CancelRunningDescendants(bg, runID)                  // :80
		return err
	}
	_ = o.RunRT.SetStatus(bg, runID, state.RunStatusFailed)              // :83
	_ = o.RunRT.FailRunningDescendants(bg, runID)                        // :84
	return err
}
```

```go
	_ = o.RunRT.ClearWait(bg, runID)                                     // :120
	_ = o.RunRT.SetStatus(bg, runID, state.RunStatusDone)                // :121
	return res, pre, nil
```

**`pkg/run/subagent.go`——子 agent run 的收尾（3 处）**：`:2663`、`:2665`（`syncGeneralSubagentRunState`）、`:3656`（续跑置回 running）。

**`pkg/gateway/run_control.go`——网关侧的收尾（1 处）**：

```go
func (s *Server) finishRun(ctx context.Context, sessionID, runID string, status state.RunStatus) {
	if s.RunRT != nil {
		// A run the executor already settled is refused by the status rule
		// (a run ends once); that refusal is the mechanism working, not an
		// error to report.
		_ = s.RunRT.SetStatus(ctx, runID, status)                        // :255
	}
```

### 被丢掉的错误不是「预期的拒绝」

这一点是关键，也是最容易误判的地方。`RunStore.SetStatus`（`pkg/state/runrt.go:1577-1600`）
对终态走的是这条 SQL（`:577-584`）：

```go
	setRunStatusTerminalSQL = dbx.SQL{
		SQLite: `
UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status IN (?, ?)`,
```

```go
	case RunStatusDone, RunStatusFailed, RunStatusCancelled:
		_, err := dbx.Exec(ctx, s.DB, setRunStatusTerminalSQL.For(dbx.DialectOf(s.DB)),
			string(st), time.Now().Unix(), runID, string(RunStatusRunning), string(RunStatusWaitingAction))
		return err
```

「这个 run 已经结束过了」是通过 **WHERE 子句匹配 0 行**表达的——`dbx.Exec` 返回 `nil` 错误，
`SetStatus` 也返回 `nil`。**预期的拒绝根本不产生 error。**

所以 `run_control.go:252-254` 那段注释说的是对的（一个已终结的 run 再写一次是无害的 no-op），
但它解释的是「为什么不用检查状态是否真的变了」，**不是**「为什么可以丢掉 err」。
`_ =` 丢掉的是另一类东西：`nil db`（`:1578-1580`）、未知状态（`:1597-1598`）、
以及 SQL/连接/事务的真实故障。`ClearWait`（`:1538-1544`）、
`FailRunningDescendants`/`CancelRunningDescendants`（`:898-919`）同理。

### 后果

`SetStatus(…, RunStatusDone)` 失败 = `fb_runs` 里这一行仍然是 `running` 或 `waiting_action`。
`CreateRun`（`pkg/state/runrt.go:740-790`）用同一条谓词 `livePrimaryRunConditionFor`（`:228-239`）
在 `INSERT … WHERE NOT EXISTS` 里拒绝第二个活 run；`SessionHasLiveRun`（`:1604`）是同一谓词的读侧
（`pkg/process/cron_service.go:144`、`pkg/tui/commands.go:3390`、`pkg/turn/rewind.go:137` 用它）。
注意谓词本身（`:237-238` 与 `:760-761` 的注释）：**`waiting_action` 无条件挡人，停在 `running` 的行
只在 owner lease 仍新鲜时挡人**——所以下面第 2 条是有限成立的：lease 过期后先动它的是回收器，
不是下一条消息。于是：

1. 用户看到 turn 正常结束了（UI 走的是 `Controller.Release`/`Finish`，不读这一行）；
2. 下一条消息被拒——会话「卡在忙」；
3. 唯一能解开的是被遗弃 run 的回收器（`pkg/turn/events.go:484-523` 的 `ReapOnce`），
   它要等一个 owner lease 周期；
4. **整个过程中日志里一条记录都没有**——排查的人只能看到「用户说卡住了」，
   而 `fb_runs` 那行的 `updated_at` 也停在故障发生之前，看不出是被谁、什么时候、为什么留下的。

`FailRunningDescendants`/`CancelRunningDescendants` 失败的后果一样，只是落在子 run 上：
子 agent 的行永远停在 `running`，任何按 run 树做的统计和清理都会漏掉它。

## Current state（已逐行核对）

### 三个函数的完整上下文

`settleRunError`（`supervisor.go:67-86`）与 `finishSupervisedRun`（`:91-123`）都以
`bg := context.Background()` 起头——**这是有意的**：run 的 `runCtx` 此刻可能已经被取消，
用它会立刻失败。本计划不改这一点，日志必须用已经拿到的错误值，不要重新发起写入。

`finishSupervisedRun` 的成功尾部（`:120-122`）：

```go
	_ = o.RunRT.ClearWait(bg, runID)
	_ = o.RunRT.SetStatus(bg, runID, state.RunStatusDone)
	return res, pre, nil
```

三个 `settleRunError` 调用点（`:105`、`:111`、`:118`）都把它的返回值原样上抛，
两个 `finishSupervisedRun` 调用点（`:255`、`:299`）同样。**返回错误这条路已经通了**，
本计划只补「同时留下一条日志」。

`syncGeneralSubagentRunState`（`subagent.go:2631-2666`）开头有守卫：

```go
	if fac.Owner == nil || fac.Owner.RunRT == nil || strings.TrimSpace(entry.RunID) == "" {
		return
	}
```

所以 `:2663`/`:2665` 处的 `fac.Owner.RunRT` 一定非 nil；`entry.RunID` 一定非空——日志里可以直接用它。

`subagent.go:3655-3657`：

```go
	if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(record.RunID) != "" {
		_ = fac.Owner.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)
	}
```

这一处写的是 **running**（子 agent 续跑时把行从 `waiting_action` 拨回 `running`，
见 `runrt.go:1582-1588` 的注释「Resuming past an approval re-stamps the driver」）。
它失败的后果与终态写入不同：run 会继续跑，但行上留的是 `waiting_action`，
于是租约（lease）归属对不上，回收器可能把一个**正在跑**的子 run 判成被遗弃的。同样需要留痕。

### 仓库既有的日志写法（照抄这两个）

`pkg/gateway/run_control.go:268-270`，就在本计划要改的 `finishRun` 里、下方 13 行：

```go
		if err := s.publishGatewayRunEvent(ctx, sessionID, runID, event.RunEventQueuedInputReleased, payload); err != nil {
			slog.Error("release queued input", "run_id", runID, "session_id", sessionID, "err", err)
		}
```

`pkg/run/config.go:2220`：

```go
		slog.Error("pinned primary model is no longer configured; the runner keeps serving it",
```

约定：**`slog.Error` / `slog.ErrorContext`**（不是 Warn——这是需要人看一眼的故障）、
**消息是一个动词短语**、**`run_id` 用下划线**、**`err` 放最后**。
在 `pkg/run` 里，凡形参带 `context.Context` 的函数必须用 `slog.ErrorContext(ctx, …)`
（`pkg/architecture` 的 `TestEngineLogsCarryContext` 钉住；`pkg/run/subagent.go` 既有的两处
日志就是 `slog.WarnContext`，`:3778`、`:5697`）。

### import 现状

- `pkg/run/subagent.go:9` 已有 `"log/slog"`。
- `pkg/gateway/run_control.go` 已有 `slog`（`:269` 在用）。
- `pkg/run/supervisor.go` 的 import 块（`:4-19`）**没有** `log/slog`，需要加。
  `pkg/run` 包内 `runner.go`/`config.go` 都在用 `slog`，所以这不是新的包依赖，
  `pkg/architecture/testdata/graph.json` 不会变（`scripts/graph.json` 不存在）。

## Approach

在 11 个写入点，把 `_ = X(...)` 换成

```go
	if <op>Err := X(...); <op>Err != nil {
		slog.ErrorContext(<ctx>, "<动词短语>", "run_id", <id>, …, "err", <op>Err)
	}
```

**`pkg/run` 的 10 处必须用 `slog.ErrorContext`，不能写裸 `slog.Error`**：`pkg/architecture` 的
`TestEngineLogsCarryContext`（`cache_test.go:2039`）对 `engineLogPackages = {run, turn, assembly, llm, tool}`
里的每个函数检查一条规则——**形参里有 `context.Context` 的函数必须走 `slog.<Level>Context`**。
这 10 处全在这样的函数里（`settleRunError(runCtx …)`、`finishSupervisedRun(runCtx …)`、
`syncGeneralSubagentRunState(fac, ctx, …)`、`continueSubagentRecord(ctx, …)`），
写成裸 `slog.Error` 会让 `pkg/architecture` **多一条 FAIL**，本计划自己的门禁立刻红。
`<ctx>` 用该函数自己的形参（`runCtx` / `ctx`）；写入仍然用 `bg`，日志不需要。
`pkg/gateway/run_control.go` 的那一处不在 `engineLogPackages` 里，`slog.Error` 保持不变。

三条硬约束：

1. **不改控制流**。`settleRunError` 仍然返回它收到的那个 `err`；
   `finishSupervisedRun` 仍然返回 `res, pre, nil`。日志是旁路，不是新的失败面。
   用带名字的 `<op>Err`（`clearErr`/`statusErr`/`descendantsErr`）而不是裸 `err`，
   就是为了在 `settleRunError` 这种形参本身叫 `err` 的函数里杜绝任何遮蔽歧义。
2. **不加重试、不加定时器、不加降级写入**。run 正在结束，没有第二次机会的载体；
   回收器（plan 480）已经是兜底。
3. **不新增 helper 函数**。11 处各写 3 行，照抄 `run_control.go:269` 的形状。
   抽一个 `noteRunStateWrite(op, runID, err)` 会把消息文本参数化，
   反而让「grep 日志找这条」变难——本仓库的日志消息都是字面量。

### `run_control.go` 那段注释怎么处理

保留它的判断，补上边界。改成：

```go
	if s.RunRT != nil {
		// A run the executor already settled is refused by the status rule
		// (a run ends once); that refusal is the mechanism working, not an
		// error to report — the WHERE clause matches no row and the write
		// returns nil. A write that could not be made at all is different:
		// the row keeps saying the run is live, and the session refuses the
		// next turn until the abandoned-run reaper claims it.
		if err := s.RunRT.SetStatus(ctx, runID, status); err != nil {
			slog.Error("set run status", "run_id", runID, "session_id", sessionID, "status", string(status), "err", err)
		}
	}
```

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/run/supervisor.go` | import 加 `"log/slog"`；`:74`、`:79`、`:80`、`:83`、`:84`、`:120`、`:121` 七处加日志 |
| `pkg/run/subagent.go` | `:2663`、`:2665`、`:3656` 三处加日志 |
| `pkg/gateway/run_control.go` | `:251-256` 加日志并补注释 |
| `pkg/run/supervisor_test.go` | 新增 `TestSettleRunErrorReportsAStatusWriteItCouldNotMake` |
| `pkg/run/subagent_test.go` | 新增 `TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake` |

**不在范围内**（看着相关但不要动）：

- `subagent.go:2647` `wait, _ := fac.Owner.RunRT.GetWaitForRun(bg, entry.RunID)`、
  `:2650` / `:2652` 的 `Actions.Cancel`/`Actions.Get`。它们是**读**和一条有意的降级链
  （Cancel 失败就退回 Get，`:2651-2653`），不是终态写入。见 Maintenance。
- `pkg/state/runrt.go` 本身。`SetStatus` 的返回语义是对的，本计划不改。
- `pkg/turn/events.go` 的回收器。那是 plan 480。
- 任何 `Controller`/`Events` 的调用。UI 侧的收尾不读 `fb_runs`，与本计划无关。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

gofmt -l cmd pkg third_party plugins                     # 期望：无输出
CGO_ENABLED=1 go vet -tags fts5 ./...                    # 期望：无输出

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/state -count=1
```

`pkg/architecture` 的既存 FAIL 名单必须不变（基线 `10a49b81` 实跑是
`TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条；判据是**名单不变**，不看个数）：

```bash
# 改动前
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
# 改动后（必须无输出）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

`supervisor.go` 新增的是 stdlib `log/slog`，不产生新的内部包边，
所以**不需要**重跑 `scripts/package-graph.sh`（它写的是 `pkg/architecture/testdata/graph.json`，
不是 `scripts/graph.json`——那个路径不存在）。

## Steps

### Step 1 — 写第一个红测试（`pkg/run/supervisor_test.go`）

`supervisor_test.go` 目前只有 56 行、一个测试
（`TestRunReturnsTheSessionBusyRefusalAsItIs`，`:17`）。在文件末尾追加。
先看 `:3-11` 的 import 块，按需补 `bytes`、`errors`、`log/slog`、`strings`、
`github.com/forebrain-harness/forebrain-harness/pkg/state`。

```go
// TestSettleRunErrorReportsAStatusWriteItCouldNotMake 钉住两件事：
// 一个写不进去的终态必须留下一条带 run_id 的错误日志；而 settleRunError
// 仍然原样返回 run 自己的错误——日志是旁路，不是新的失败面。
func TestSettleRunErrorReportsAStatusWriteItCouldNotMake(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// RunStore 的零值 DB 为 nil，于是每一次写入都返回 "nil db"——
	// 这是让写入失败可注入的最省事办法，不需要关掉一个真库。
	o := Options{RunRT: &state.RunStore{}}
	want := errors.New("the run's own error")
	if got := o.settleRunError(context.Background(), "run-1", want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want the run's own error unchanged (%v)", got, want)
	}
	out := logs.String()
	if !strings.Contains(out, "run_id=run-1") {
		t.Fatalf("a run-status write that could not be made left no trace:\n%s", out)
	}
	if !strings.Contains(out, "nil db") {
		t.Fatalf("the log line does not carry the write's own error:\n%s", out)
	}
}
```

日志捕获用的是本仓库既有写法，范例：`pkg/run/orchestration_llm_test.go:12437-12438`、
`pkg/run/streaming_tools_test.go:769-770`（都是 `slog.SetDefault` + 恢复）。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run TestSettleRunErrorReportsAStatusWriteItCouldNotMake -count=1
```

期望**失败**，报 `left no trace`。若它直接通过，说明内容锚漂移，**STOP**。
注意 `errors.Is(got, want)` 那半今天就应该通过——它守的是不被后续步骤破坏的性质。

### Step 2 — `pkg/run/supervisor.go`

import 块加 `"log/slog"`（放在 `"fmt"` 与 `"strings"` 之间，保持字典序）。

`settleRunError`（`:67-86`）改为：

```go
func (o Options) settleRunError(runCtx context.Context, runID string, err error) error {
	bg := context.Background()
	var rae *tool.RequiresActionError
	if errors.As(err, &rae) {
		o.suspendRun(runID)
		return err
	}
	if clearErr := o.RunRT.ClearWait(bg, runID); clearErr != nil {
		slog.ErrorContext(runCtx, "clear run wait", "run_id", runID, "err", clearErr)
	}
	// A refusal without words ends the turn the way a user cancel does: the
	// refusal is already recorded on the parked call, and the run says
	// cancelled rather than failed (plan 129).
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {
		if statusErr := o.RunRT.SetStatus(bg, runID, state.RunStatusCancelled); statusErr != nil {
			slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusCancelled), "err", statusErr)
		}
		if descErr := o.RunRT.CancelRunningDescendants(bg, runID); descErr != nil {
			slog.ErrorContext(runCtx, "cancel running descendants", "run_id", runID, "err", descErr)
		}
		return err
	}
	if statusErr := o.RunRT.SetStatus(bg, runID, state.RunStatusFailed); statusErr != nil {
		slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusFailed), "err", statusErr)
	}
	if descErr := o.RunRT.FailRunningDescendants(bg, runID); descErr != nil {
		slog.ErrorContext(runCtx, "fail running descendants", "run_id", runID, "err", descErr)
	}
	return err
}
```

`finishSupervisedRun` 的尾部（`:120-122`）改为：

```go
	if clearErr := o.RunRT.ClearWait(bg, runID); clearErr != nil {
		slog.ErrorContext(runCtx, "clear run wait", "run_id", runID, "err", clearErr)
	}
	if statusErr := o.RunRT.SetStatus(bg, runID, state.RunStatusDone); statusErr != nil {
		slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusDone), "err", statusErr)
	}
	return res, pre, nil
```

`runCtx` 形参现在**只用于日志**（`slog.ErrorContext(runCtx, …)`），写入仍然用 `bg`——
`bg` 是刻意的，run 的 ctx 此刻可能已取消；日志用 `runCtx` 只是为了满足
`pkg/architecture` 的 `TestEngineLogsCarryContext`，不需要它还活着。

**Verify**：

```bash
grep -c '_ = o.RunRT\.' pkg/run/supervisor.go     # 期望 0
gofmt -l pkg/run                                   # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run          # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run TestSettleRunErrorReportsAStatusWriteItCouldNotMake -count=1     # 期望 PASS
```

### Step 3 — 第二个红→绿测试（`pkg/run/subagent_test.go`）

在 `pkg/run/subagent_test.go` 末尾追加（`log/slog` 已在 `subagent.go:9` 使用，
测试文件按需补 `bytes`、`log/slog`、`strings`）：

```go
// TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake 钉住：
// 子 agent 的终态写不进去时也要留痕。它失败的后果比主 run 更隐蔽——
// 子 run 的行永远停在 running，按 run 树做的统计和清理都会漏掉它。
func TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake(t *testing.T) {
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	// Runner 通过内嵌的 *Deps（runner.go:213）暴露 RunRT。
	fac := Factory{Owner: &Runner{Deps: &Deps{RunRT: &state.RunStore{}}}}
	syncGeneralSubagentRunState(fac, context.Background(), agent.HistoryEntry{
		RunID:  "run-child",
		Status: agent.StatusOK,
	})
	out := logs.String()
	if !strings.Contains(out, "run_id=run-child") {
		t.Fatalf("a subagent run-status write that could not be made left no trace:\n%s", out)
	}
	if !strings.Contains(out, string(state.RunStatusDone)) {
		t.Fatalf("the log line does not say which status it was writing:\n%s", out)
	}
}
```

`syncGeneralSubagentRunState` 会先调 `GetWaitForRun`（`:2647`），
它在 nil DB 下返回 `(nil, "nil db")`，于是 `wait == nil`、`ClearWait` 分支被跳过——
测试只验 `SetStatus` 那条日志，这是有意的：`GetWaitForRun` 的丢弃不在本计划范围内。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake -count=1
```

**必须先红**：本步排在 Step 4 的改动之前，所以现在跑这个测试必须是**红的**（报 `left no trace`）。
如果它已经绿了，说明内容锚漂移（`subagent.go` 那三处已被别人改成会记日志），**STOP**。
**不要**用 `git stash` 去制造红态——这个树里可能还有别人的未提交改动。

### Step 4 — `pkg/run/subagent.go`

`:2663-2665`（`syncGeneralSubagentRunState` 尾部）改为：

```go
			if clearErr := fac.Owner.RunRT.ClearWait(bg, entry.RunID); clearErr != nil {
				slog.ErrorContext(ctx, "clear subagent run wait", "run_id", entry.RunID, "err", clearErr)
			}
		}
		if statusErr := fac.Owner.RunRT.SetStatus(bg, entry.RunID, status); statusErr != nil {
			slog.ErrorContext(ctx, "set subagent run status", "run_id", entry.RunID, "status", string(status), "err", statusErr)
		}
	}
```

（注意第一处的缩进：它在 `if wait != nil { … }` 块内。日志用本函数自己的 `ctx` 形参，
写入仍用 `bg`；写成裸 `slog.Error` 会让 `pkg/architecture` 多一条 FAIL，见 Approach。）

`:3655-3657` 改为：

```go
		if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(record.RunID) != "" {
			if statusErr := fac.Owner.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning); statusErr != nil {
				slog.ErrorContext(ctx, "set subagent run status", "run_id", record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)
			}
		}
```

这一处用的本来就是 `ctx`（它在 run 开头，ctx 还活着）。

**Verify**：

```bash
grep -c '_ = fac.Owner.RunRT\.' pkg/run/subagent.go    # 期望 0
gofmt -l pkg/run                                        # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run               # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake -count=1   # 期望 PASS
```

### Step 5 — `pkg/gateway/run_control.go`

按「Approach」一节给出的形状改 `:251-256`：保留原注释的前三行，追加说明，
并加 `slog.Error("set run status", "run_id", runID, "session_id", sessionID, "status", string(status), "err", err)`。

`finishRun` 的其余部分（`Release`/`splitReleasedInputs`/`publishGatewayRunEvent`/
`stampRunEnd`/`Finish`/`startReleasedPeerTurns`）**一行都不要动**——
尤其是顺序：注释 `:274-275` 写明「The run's own lock is gone before the peer turns start」。

**Verify**：

```bash
grep -c '_ = s.RunRT.SetStatus' pkg/gateway/run_control.go   # 期望 0
grep -c 'that refusal is the mechanism working' pkg/gateway/run_control.go   # 期望 1（原判断保留）
gofmt -l pkg/gateway                                          # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
```

### Step 6 — 全套门禁

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/gateway ./pkg/turn ./pkg/state -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出
```

（`pkg/tui` 不在收工门里：它与本计划零文件交集，而 dev 上 `pkg/tui` 有两条与本计划无关的既存红
——`TestConnectPanelReportsBusyInputInsteadOfPrinting`、`TestModalTakesTheTerminalWhileTheReaderWaits`，
见 `plans/README.md` 的 486 执行记录。`scripts/graph.json` 不存在，不要去 diff 它。）

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestSettleRunErrorReportsAStatusWriteItCouldNotMake`（新） | `pkg/run/supervisor_test.go` | 红→绿 + 非回归 | 日志里有 `run_id=run-1` 与 `nil db`；返回值仍是 run 自己的错误 |
| `TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake`（新） | `pkg/run/subagent_test.go` | 红→绿 | 日志里有 `run_id=run-child` 与目标状态 |
| `TestRunReturnsTheSessionBusyRefusalAsItIs`（既有） | `pkg/run/supervisor_test.go:17` | 回归守卫 | 会话忙的拒绝仍原样返回 |
| `pkg/gateway` 全套（既有） | — | 回归守卫 | `finishRun` 的队列释放/对等 turn 顺序不变 |

**关于 `finishSupervisedRun` 成功尾部（`:120-121`）与 `run_control.go:255` 没有专门的测试**——
这是诚实的验证边界。前者要跑完整条 supervised 流水线（`hook.PreHookResult`、`agent.Result`、
`runGoalContinuation`），后者要起一个 `Server`；两者都远超「加三行日志」应有的测试成本。
它们的正确性由两条机械检查保证：`grep -c '_ = o.RunRT\.' pkg/run/supervisor.go` 为 0，
以及 `pkg/gateway` 全套继续绿。
**不要为了让它们可测而重构 `finishSupervisedRun` 或 `finishRun`。**

## Done criteria

```bash
# 1. 11 处写入点全部留痕
grep -c '_ = o.RunRT\.' pkg/run/supervisor.go                 # 0
grep -c '_ = fac.Owner.RunRT\.' pkg/run/subagent.go           # 0
grep -c '_ = s.RunRT.SetStatus' pkg/gateway/run_control.go    # 0
[ "$(grep -c 'slog.ErrorContext(' pkg/run/supervisor.go)" -ge 7 ]
[ "$(grep -c 'slog.ErrorContext("set subagent run status"\|slog.ErrorContext("clear subagent run wait"' pkg/run/subagent.go)" = "3" ]
# （`pkg/run` 的 10 处必须带 Context：裸 `slog.Error` 会让 pkg/architecture 的
#   TestEngineLogsCarryContext 多一条 FAIL，本计划自己的门禁立刻红。）

# 2. 控制流没变：返回值一行都没动
#    （不能拿 10a49b81 当基线：subagent.go 自基线起已有他人改动，diff 里会带上别人的 return 行。）
#    用你开工时的 HEAD（先 `git rev-parse HEAD` 记下来，下面写作 $BASE）：
git diff $BASE -- pkg/run/supervisor.go pkg/run/subagent.go pkg/gateway/run_control.go \
  | grep -E '^[+-]\s*return ' | sort | uniq -c       # 期望：无输出

# 3. 没有新增 helper、没有新增定时器、没有重试
git diff $BASE -- pkg/run/supervisor.go pkg/run/subagent.go pkg/gateway/run_control.go | grep -E '^\+' \
  | grep -E 'func |time\.(After|NewTimer|NewTicker|Sleep)|for .*retry'    # 期望：无输出

# 4. 注释里那条 owner 判断还在
grep -c 'that refusal is the mechanism working' pkg/gateway/run_control.go   # 1

# 5. 两个新测试存在且通过
grep -c '^func TestSettleRunErrorReportsAStatusWriteItCouldNotMake' pkg/run/supervisor_test.go             # 1
grep -c '^func TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake' pkg/run/subagent_test.go  # 1（不带 `^func` 会数到 doc 注释里的那一行 = 2）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run \
  -run 'TestSettleRunErrorReportsAStatusWriteItCouldNotMake|TestSyncGeneralSubagentRunStateReportsAStatusWriteItCouldNotMake' \
  -count=1 -v                                                                                         # 两个 PASS

# 6. 全套门禁
gofmt -l cmd pkg third_party plugins                                                                  # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                                                 # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/gateway ./pkg/turn ./pkg/state -count=1   # ok
```

## STOP conditions

1. **想让写入可重试**——比如加一次退避重试、加一个后台补偿 goroutine、加一个定时器。不要。
   run 正在结束，没有承载重试的生命周期；兜底是回收器（plan 480）。
2. **想改成 `return err`**（把写入失败上抛给调用方）。不要。`settleRunError` 的契约是
   「返回 run 自己的错误」（`:64-66` 的注释写明 `and returns err`）；
   把 DB 故障替换掉 run 的真实失败原因会让用户看到错的错误。
3. **发现某处 `_ = …RunRT.` 的错误其实是预期的 no-op**（即返回的不是 nil 而是一个
   「已被终结」的哨兵错误）。这与本计划的前提矛盾（`runrt.go:1589-1592` 显示 no-op 返回 nil），
   停下报告，不要给日志加分级判断。
4. **`pkg/architecture` FAIL 名单变长**（与 `/tmp/arch-before.txt` diff 非空）。
5. **`pkg/gateway` 出现与 `finishRun` 顺序有关的新失败**（队列释放、对等 turn、run 锁）。
   那说明你动了不该动的行。
6. **想顺手把 `subagent.go:2647` 的 `wait, _ :=` 或 `:2650`/`:2652` 的 Action 错误也加上日志**。
   不要——它们是读和有意的降级链，不是终态写入。见 Maintenance。
7. **`slog.SetDefault` 的测试互相干扰**（同包并行测试抢全局默认 logger）。
   本仓库测试里 `slog.SetDefault` 有 23 处（12 个文件；`pkg/run` 内是 `orchestration_llm_test.go`
   与 `streaming_tools_test.go` 各 2 处），没有一处与 `t.Parallel()` 同函数；
   **不要给新测试加 `t.Parallel()`**。
   如果仍然观察到串扰，停下报告，不要改成注入 logger 的方案（那要给 `Options` 加字段）。

## Maintenance

- **新增 run 状态写入点时**：照本计划的形状写——`if <op>Err := …; <op>Err != nil { slog.ErrorContext(<ctx>, …) }`
  （`pkg/run` 里形参带 `context.Context` 的函数必须用 Context 形式，否则 `pkg/architecture` 会红；
  `pkg/gateway` 不在 `engineLogPackages` 里，用 `slog.Error`），
  消息带动词短语，键带 `run_id`，`err` 放最后。不要用 `_ =`。
  判据很简单：**写入失败会让 `fb_runs` 停留在一个与事实不符的状态吗？**
  会 → 记日志；不会（纯读、或已有降级链）→ 按现状处理。
- **`GetWaitForRun`（`subagent.go:2647`）是下一个候选**：它失败时 `wait` 为 nil，
  整个「取消子 agent 遗留审批 + 清 wait 行」的块被静默跳过，
  于是一个已经结束的子 run 会把一条 pending 审批留在队列里。
  本计划刻意没碰它，因为它的后果落在 `Actions` 而不是 `fb_runs`，
  且需要单独判断「读失败」与「确实没有 wait」这两种 nil 的区分方式
  （今天它们不可区分）。要做的话是一个独立的小计划。
- **`slog` 是进程全局的**，这是本仓库日志的既定形态。如果将来引入按 agent/按会话分域的日志，
  这 11 处要一起迁移；届时 `run_id` 这个键名是它们唯一的共同契约，别改。
- **与 plan 478 的分工**：478 处理「装配失败必须让 load 失败」，
  本计划处理「收尾失败不能让收尾失败，但必须留痕」。
  两者方向相反，因为时机不同：装配时还有得选（回滚到上一个 runtime，
  见 `config.go:2286`），收尾时没有——run 已经跑完了，用户已经看到结果了。
- **与 plan 480 的分工**：480 让被遗弃的 run 有人收拾（回收器的首轮用 loop ctx、
  cron fire 加 panic 恢复）。本计划让「为什么会有 run 被遗弃」可查。
  两个都落地之后，一条 `set run status … err=…` 日志后面应该会跟着一条回收记录；
  如果只有前者没有后者，那是 480 的问题。
