# Plan 479: run 状态写入失败不再无声无息——12 处被 `_ =` 吞掉的 RunRT 写入全部留痕

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: 严格按本文 Step 0 → Step 8 顺序执行，每一步的 Verify 代码块都必须打印出声明的成功标记后再进入下一步；触发「STOP conditions」中任一条时立即停止并报告证据，不要自行发挥。
> 机器修改一律用普通文件编辑工具（如 `edit_file`）完成：**只按 group 顺序 `s1` → `s2` → `s3` → `s4` → `s5` → `s6`、且每个 group 内按 `Find`/`Replace with` 块在文中的出现顺序应用**，应用每一块前检查 `Find` 在目标文件里 `strings.Count(content, Find) == 1`，再整体替换为 `Replace with`。你**不需要、也不允许**写 Python 脚本来应用这些块。
> 所有 `bash` 代码块都在**隔离 worktree 的根目录**执行（`$PWD` 即 worktree 根；后台基线块用 `basename "$PWD"` 给 `/private/tmp` 下的临时文件打标，禁止 `cd` 到别处再跑）。
> 两个轮询块（`step0-baseline-poll`、`step7-full-poll`）若退出码为 `2` 并打印 `POLL_PENDING`，只表示后台测试套件还在跑，**不是失败**：原样重跑同一个轮询块，直到打印 `STEP0_BASELINE_OK` / `FULL_AFTER_GATES_OK` 且退出码为 `0`。对应的 `*-start` 块**只能跑一次**（自带防重入检查，重复执行会拒绝）。
> `plans/README.md` 与本计划文件均由 advisor 维护：**不要改 `plans/` 下任何文件，也不要把它们加进提交**。若你收到的派发指令要求你更新状态行，以本段的 advisor-owned 约定为准并在报告里说明。
>
> **Trailer 与 `BASE` 字面量替换规则（只有以下两处允许按需替换）**：
> 1. 提交 trailer 预期为 `Executed-by: qoqo/Kimi-K3.2-Flash@max`。如果你的 UI footer 显示的 `Model@Effort` 与 `qoqo/Kimi-K3.2-Flash@max` 不同，把 **Step 8 提交块里 heredoc 的 `Executed-by:` 值、同块校验 grep 的 `qoqo/Kimi-K3.2-Flash@max` 字面量、以及 `done-scope` 块里 grep 的 `qoqo/Kimi-K3.2-Flash@max` 字面量**三处同步替换成你 footer 的精确值（含 provider 前缀与 `@Effort`）；若相同则一字不动。**永远不要写内部 model id `kmodel` 或 `qoqo/kmodel`**。
> 2. `done-scope` 顶部的 `BASE=` 默认字面量是 `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`。如果顶部 Drift 块打印的 `START_BASE` 与它不同，把 `done-scope` 里 `BASE=` 那一行的 40 位十六进制字面量替换成你记录的 `START_BASE`（40 位小写 hex），其余行不动。

## Drift check（最先执行）

在隔离 worktree 根目录运行下面这个顶层代码块。说明：

- 零漂移基准是 **`2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`**（`dev` 上已合入 plan 476 的提交，记作 `BASE_476`）。**不要**拿 `10a49b81` 或 `002ae1f2` 对 `subagent.go` 做零 diff 断言——`10a49b81` 之后这些文件已被多次提交改动，拿旧提交做零 diff 必然误报。
- `git merge-base --is-ancestor "$BASE_476" HEAD` 证明 476 已经在你的起点 `HEAD` 里；`git diff "$BASE_476" -- <6 个范围内文件>` 为空、`git status --porcelain -- <6 个范围内文件>` 为空，保证范围内文件从 476 合入后未被改动（已核查 plan 478 的 4 个范围内文件与本计划 6 个文件**完全不相交**，所以 owner 顺序 `476 → 478 → 479` 中 478 先落地也不会让这 6 个文件偏离 `2be6d7c0`）。
- 即使起点 `HEAD` 因后续无关提交前进而不是 `2be6d7c0`（只要这 6 个文件零 diff、内容锚全对），Drift 也会通过并打印真实的 `START_BASE=$(git rev-parse HEAD)` 与 `DRIFT_OK`；此时按上方规则把 `done-scope` 的 `BASE=` 字面量同步成该 `START_BASE`。
- 若 `git diff "$BASE_476"` 非空或任一内容锚计数不符：先核对 `Current state` 是否对得上；对不上则 **STOP #1**，不要强行套 `Find`。

```bash
# plan479: drift
set -eu
BASE_476=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
git merge-base --is-ancestor "$BASE_476" HEAD || { echo "STOP: HEAD does not contain plan 476 merge 2be6d7c0"; exit 1; }
FILES="pkg/gateway/run_control.go pkg/gateway/run_control_test.go pkg/run/subagent.go pkg/run/subagent_test.go pkg/run/supervisor.go pkg/run/supervisor_test.go"
git ls-files --error-unmatch $FILES >/dev/null
test -z "$(git diff "$BASE_476" -- $FILES)" || { echo "STOP: in-scope files differ from 2be6d7c0; check content anchors before proceeding"; git diff --stat "$BASE_476" -- $FILES; exit 1; }
test -z "$(git status --porcelain -- $FILES)" || { echo "STOP: uncommitted changes in in-scope files"; git status --porcelain -- $FILES; exit 1; }
test "$(grep -cF '_ = o.RunRT.' pkg/run/supervisor.go || true)" = "7"
test "$(grep -cE '_ = .*RunRT\.' pkg/run/subagent.go || true)" = "4"
test "$(grep -cF '_ = fac.Owner.RunRT.' pkg/run/subagent.go || true)" = "3"
test "$(grep -cF '_ = own.RunRT.' pkg/run/subagent.go || true)" = "1"
test "$(grep -cE '_ = s\.RunRT\.' pkg/gateway/run_control.go || true)" = "4"
test "$(grep -cF '_ = s.RunRT.SetStatus(ctx, runID, status)' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF '_ = fac.Owner.RunRT.ClearWait(bg, entry.RunID)' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF '_ = fac.Owner.RunRT.SetStatus(bg, entry.RunID, status)' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF '_ = own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF '_ = fac.Owner.RunRT.SetStatus(hostCtx, prep.record.RunID, state.RunStatusRunning)' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF 'slog.ErrorContext' pkg/run/supervisor.go || true)" = "0"
test "$(grep -cF 'that refusal is the mechanism working' pkg/gateway/run_control.go || true)" = "1"
for lit in '"clear run wait"' '"set run status"' '"cancel running descendants"' '"fail running descendants"'; do
  test "$(grep -cF "$lit" pkg/run/supervisor.go || true)" = "0"
done
for lit in '"clear subagent run wait"' '"set subagent run status"'; do
  test "$(grep -cF "$lit" pkg/run/subagent.go || true)" = "0"
done
test "$(grep -cF '"set run status"' pkg/gateway/run_control.go || true)" = "0"
START_BASE=$(git rev-parse HEAD)
case "$START_BASE" in *[!0-9a-f]*|"") exit 1;; esac
test "${#START_BASE}" = "40"
echo "START_BASE=$START_BASE"
echo "DRIFT_OK"
```

## Status

- **Priority**: P2（写入失败本身罕见；一旦发生，用户侧症状是会话持续报忙/卡住或子 run 状态永远停在 `running`，而运维在日志里查不到任何一条线索）
- **Effort**: S
- **Risk**: LOW（纯增量可观测性：12 处 `_ =` 改为带名字错误变量的 `if ...; errVar != nil { slog.ErrorContext(...) }`，不改控制流、不改返回值、不重试、不加定时器、不加 goroutine、不抽生产 helper、不改 `RunRT` 类型）
- **Depends on**: **plan 476**（已合入 `2be6d7c0`，两者共享的 `pkg/run/subagent.go` 与 `pkg/run/subagent_test.go` 前置合并已完成）。owner 顺序为 `476 → 478 → 479`：**plan 478 与本计划文件集不相交**。478 的精确范围内文件为 `pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/tool/registry_test.go`、`pkg/run/runner.go`，本计划范围内为下方 6 个文件（含 `supervisor.go`/`subagent.go`/`run_control.go` 及各自同名测试文件），交集为空。478 在 `pkg/run/runner.go` 只改 `loadLocked` 里工具注册调用的错误处理，不改 `Deps`/`Runner` 结构、不改 `RunRT` 字段类型，且把 `run_control.go` 明确列为 Out of scope，因此 479 在 478 之后运行 `git diff 2be6d7c0 -- <本计划 6 文件>` 依然为空。与 plan 480（被遗弃 run 回收器）语义相关但独立：480 管「事后谁收拾」，479 管「写入失败当场留痕」。
- **Category**: correctness / observability（`pkg/run` + `pkg/gateway`）
- **Planned at**: commit `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`（dev，已含 476 `2be6d7c0`），refresh 日期 2026-12-30。原稿 Planned at `10a49b81`（2026-12-10）。下文「改动前」行号均指 `2be6d7c0`。

## Why this matters

一个 run 结束或续跑时，要把 `fb_runs` 的状态、`fb_run_waits` 的等待行、以及子 run 树的状态写回状态库。这些写入在收尾路径上被 `_ =` 直接丢掉错误：

1. **主 run 终态写不进去**（`SetStatus(…, done/failed/cancelled)` 或 `ClearWait` 失败）：`fb_runs` 那一行仍停在 `running` 或 `waiting_action`。`CreateRun`（`pkg/state/runrt.go:880`）用 `livePrimaryRunConditionFor` 在同一谓词里拒绝第二个活 run，`SessionHasLiveRun`（`runrt.go` 中 `SetStatus` 下方紧邻的方法）是同一谓词的读侧。`waiting_action` 会**无条件**挡住同会话下一条消息；停在 `running` 的行在 owner lease 过期后会被回收器（plan 480 领域）接管，但要等一个租约周期。**用户看到 turn 已经结束（UI 走 `Controller` 收尾，不读这一行），下一条消息却被拒，而整个过程中日志里一条线索都没有**，`updated_at` 也停在故障前。
2. **子 run 收尾写失败**（`syncGeneralSubagentRunState` 的 `ClearWait`/`SetStatus`，以及 `settleRunError` 的 `CancelRunningDescendants`/`FailRunningDescendants`）：子 run 行永远停在 `running` 或挂着已终结 run 的 approval wait，按 run 树做的统计与清理都会漏掉它。
3. **子 agent 续跑 `SetStatus(running)` 失败**（`startSubagentContinuation` 与 `openSubagentContinuationRun`）：子 agent 继续跑，行却停在 `waiting_action`，租约归属与状态不一致，回收器或后续续跑判断可能误判一个**正在跑**的子 run。它与终态写入失败表现不同，但同样需要留痕。

本计划把这 12 处写入点的非 nil 错误用 `slog.ErrorContext` 落成字面量消息的错误日志，同时**保持吞错不致命的控制流不变**：该返回 run 自己错误的仍返回 run 的错误，该返回 `nil` 的仍返回 `nil`，后续收尾照常执行。

## Current state（已在 `2be6d7c0` 逐行核对）

### 1. `RunRT` 是具体类型 `*state.RunStore`，不是接口——不可注入假接口实现

- `pkg/run/supervisor.go:22`：`Options` 的字段是 `RunRT *state.RunStore`（接收者 `o Options`）。
- `pkg/run/runner.go:187`：`Deps` 的字段是 `RunRT *state.RunStore`；`Runner` 在 `runner.go:232-240` 内嵌 `*Deps` 并另有字段 `SubagentExecutor SubagentExecutor`（`runner.go:240`）。`subagent.go` 里 `fac.Owner.RunRT` 与 `own.RunRT`（`own := fac.Owner`）最终都是这个 `*state.RunStore` 字段。
- `pkg/gateway` 的 `Server` 上 `s.RunRT` 同为 `*state.RunStore`。
- `pkg/state/runrt.go:204-210`：`type RunStore struct { DB *sql.DB; Owner string }`，`DB` 与 `Owner` 都是导出字段；`OpenStateForTest(ctx, absPath)`（`pkg/state/db.go:288`）可打开真实临时 SQLite 库。

**因此**：测试不引入任何生产接口或新测试注入字段（改 `RunRT` 类型属于越界），而是用真实 SQLite `RunStore` 加 **SQLite `BEFORE` 触发器 `RAISE(FAIL, ...)`** 精确让某一条写入语句失败，其余 `SELECT` 和其它 SQL 写入全部正常。

### 2. `SetStatus` / `ClearWait` 的真实 SQL 语义——为什么只记 `err != nil` 不会误报良性拒绝

核对 `pkg/state/runrt.go`（行号基于 `2be6d7c0`）：

- `clearWaitSQL`（`runrt.go:704`）：SQLite 文本为 `DELETE FROM fb_run_waits WHERE run_id=?`；`ClearWait`（`:1764-1770`）先查 `if s == nil || s.DB == nil { return fmt.Errorf("nil db") }`，然后一次 `dbx.Exec` 直接返回 `err`。
- `setRunStatusRunningSQL`（`runrt.go:709`）：`UPDATE fb_runs SET status=?, owner=?, updated_at=? WHERE id=? AND status IN (?, ?)`；`SetStatus`（`runrt.go:1803` 起）的 `case RunStatusRunning` 分支（`dbx.Exec` 在 `:1811`）传入 `waiting_action`、`running` 作 `WHERE` 的两个当前状态匹配值。
- `setRunStatusTerminalSQL`（`runrt.go:717`）：`UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status IN (?, ?)`；`case RunStatusDone, RunStatusFailed, RunStatusCancelled` 分支（`dbx.Exec` 在 `:1816`）传入 `running`、`waiting_action` 作 `WHERE` 的两个当前状态匹配值。
- `setRunStatusWaitingSQL`（`runrt.go:725`）：`UPDATE fb_runs SET status=?, updated_at=? WHERE id=? AND status=?`；`case RunStatusWaitingAction:` 以 `running` 作 `WHERE` 的当前状态值（测试用它把新建 `running` 行干净地置成 `waiting_action` 而不建 wait 行）。

关键结论：**「run 已经终态、这次状态写入被拒绝」是通过 `WHERE` 匹配 0 行表达的**——`UPDATE` 成功执行、`RowsAffected() == 0`、`err == nil`，`SetStatus` 返回 **`nil`**。`ClearWait` 删 0 行同理返回 `nil`。所以：

- 只在 `errVar != nil` 时记日志，对「已终态 run 再写一次」「无 wait 行时 `ClearWait`」「无活子 run 时 descendants 写入」**产生零错误日志**；
- **绝不允许**检查或记录 `RowsAffected()`，也不允许把 `RowsAffected()==0` 当成错误；
- `_ =` 真正吞掉的是 SQL/连接/磁盘/约束/触发器故障与 `"nil db"` 这类真实写失败。

`finishRun` 里既有注释说的「一个已终结的 run 再写一次是无害的 no-op」解释的是「为什么不用检查状态真的变了」，**不是**「为什么可以丢掉 `err`」。我们保留它的判断并补清边界。

### 3. 站点盘点对账：原稿「11 处」→ 当前 **12 处**（原稿在 `10a49b81` 就漏了 `own.RunRT` 那 1 处）

用 `git show 10a49b81:pkg/run/subagent.go` 与 `git log` 核实的事实（这是对原稿与「`:3656` 分裂成两处」猜测的**实证修正**，行号仅供参考、内容锚为准）：

- `10a49b81` 时 `subagent.go` 实际有 **4 行** `_ = ...RunRT.` 写入，不是 3 行：
  1. `:2663` `_ = fac.Owner.RunRT.ClearWait(bg, entry.RunID)`（`syncGeneralSubagentRunState`）
  2. `:2665` `_ = fac.Owner.RunRT.SetStatus(bg, entry.RunID, status)`（`syncGeneralSubagentRunState`）
  3. `:3288` `_ = own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)`（`startSubagentContinuation`，`startSubagentContinuation` 在 `:3226` 已存在；该语句自 `25ed919e` 引入）
  4. `:3656` `_ = fac.Owner.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)`（`continueSubagentRecord` 内）
- 原稿 drift grep 写的是 `grep -c '_ = fac.Owner.RunRT\.' pkg/run/subagent.go # 期望 3`：**这个模式漏掉了以局部变量 `own` 接收的 `:3288`**（`:3288` 以 `_ = own.RunRT.` 开头，不匹配 `_ = fac.Owner.RunRT.`，所以前 3 行恰好只数到 `fac.Owner` 的 3 行，`:3288` 被漏数）。因此原稿 Scope/Steps 只写了 `:2663`/`:2665`/`:3656` 三处，`startSubagentContinuation` 那一处从原稿起就漏网。
- 当前 `2be6d7c0` 的精确谱系（**不是同一行后来裂成两行**）：
  - 原 `:2663` → 今 **`:2792`** `syncGeneralSubagentRunState` 内 `_ = fac.Owner.RunRT.ClearWait(bg, entry.RunID)`（写入用 `bg`）。
  - 原 `:2665` → 今 **`:2794`** `syncGeneralSubagentRunState` 内 `_ = fac.Owner.RunRT.SetStatus(bg, entry.RunID, status)`（写入用 `bg`）。
  - 原稿漏掉的 `10a49b81:3288` → 今 **`:3445`** `startSubagentContinuation` 内 `_ = own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)`——语句文本与 `10a49b81:3288` **逐字节相同**，同在 `startSubagentContinuation`（自动续跑 auto-continue 路径；该函数由 `:3238` 的 `go startSubagentContinuation(...)` 异步调用，但函数自身顺序执行到尾部）。它在 `if own.RunRT != nil && strings.TrimSpace(record.RunID) != "" {` 守卫内。
  - 原 `:3656`（`continueSubagentRecord`）→ 提交 `a9c4a476`（`fix(run): yield blocking waits to peer steers and prefer async dispatch`）把续跑主体抽成 `openSubagentContinuationRun`，diff 实证为 `- _ = fac.Owner.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)` 变为 `+ _ = fac.Owner.RunRT.SetStatus(hostCtx, prep.record.RunID, state.RunStatusRunning)` → 今 **`:3878`** `openSubagentContinuationRun` 内同一行（在 `if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(prep.record.RunID) != "" {` 守卫内，写入用 `hostCtx`）。这一处同时被 `continueSubagentRecord`（`:3896` 调用）与 `spawnBackgroundSubagentContinuation`（`:3910` 调用）两个上层入口共用。
- `supervisor.go` 7 处与原稿一一对应（函数 `settleRunError` 与 `finishSupervisedRun`，两者形参 ctx 名都是 `runCtx`，局部都有 `bg := context.Background()`）。
- `run_control.go` 原稿唯一范围内的 `:255` → 今 **`:256`** `finishRun` 内 `_ = s.RunRT.SetStatus(ctx, runID, status)`。当前 `run_control.go` 共有 4 行 `_ = s.RunRT.`，另外 3 行（`:1716`、`:1729`、`:1893`）的处置见 `Scope` 的 Out of scope。

**覆盖决策**：覆盖全部 12 处 = `supervisor.go` 7 + `subagent.go` 4 + `run_control.go` `finishRun` 1。其中原稿点名的 11 条谱系对应今天 11 个现存站点（7 + `syncGeneralSubagentRunState` 2 + 原 `:3656` 的 1 + `finishRun` 1 = 11），再加上原稿因 grep 模式漏掉同文件 `own.RunRT` 而漏掉的 `startSubagentContinuation` `:3445`（同属子 agent 续跑置 running 写入失败缺陷族，依据 owner「修一个交互缺陷穷举同类组件」一并覆盖，也避免 `subagent.go` 留半套吞错）。改完后 `subagent.go` 中 `_ = .*RunRT.` 从 **4 → 0**，`supervisor.go` 中 `_ = o.RunRT.` 从 **7 → 0**，`run_control.go` 中 `_ = s.RunRT.` 从 **4 → 3**（只剩明确保留在 Out of scope 的 3 行，见 Scope）。

### 4. 目标站点上下文与日志 ctx 选择

`settleRunError`（`supervisor.go:67-86`）与 `finishSupervisedRun`（`:91-123`）有意用 `bg := context.Background()` 做收尾写入，因为调用方传入的 `runCtx` 此刻可能已被取消。**写入继续用原来的 ctx 实参一个字不改**（`bg`、`ctx`、`hostCtx` 都保持原样）；日志用函数自己的 `context.Context` 形参传给 `slog.ErrorContext`：

- `supervisor.go` 7 处用 `slog.ErrorContext(runCtx, ...)`；
- `subagent.go` 4 处形参 ctx 名都是 `ctx`（`syncGeneralSubagentRunState(fac, ctx, ...)`、`startSubagentContinuation(ctx, ...)`、`openSubagentContinuationRun(ctx, ...)`），统一用 `slog.ErrorContext(ctx, ...)`；
- `run_control.go` `finishRun(ctx, ...)` 用 `slog.ErrorContext(ctx, ...)`。

`pkg/architecture` 的 `TestEngineLogsCarryContext`（`pkg/architecture/cache_test.go:2152`）规则：对 `engineLogPackages = {run, turn, assembly, llm, tool}` 中每个**自身形参列表含 `context.Context`** 的函数（含函数字面量），只要函数体内（跳过嵌套 FuncLit）出现 `slog.Debug/Info/Warn/Error` 裸调用就 FAIL；用 `slog.ErrorContext` 即合规。因此 `pkg/run` 的 **11 处**（7 + 4，不是原稿写的 10 处！）全部用 `slog.ErrorContext`，绝不能写裸 `slog.Error`；`pkg/gateway` 不在 `engineLogPackages`，本计划同样统一用 `slog.ErrorContext(ctx, ...)`。`slog` 即使 ctx 已取消也会同步调用 handler，不会因 `ctx.Err() != nil` 丢日志。

### 5. import 与命名约定

- `pkg/run/subagent.go:9` 与 `pkg/gateway/run_control.go:12` 已有标准库 `"log/slog"`，这两文件**不动 import 块**。
- `pkg/run/supervisor.go` 当前 stdlib import 组是 `context`、`errors`、`fmt`、`strings`、`time`，在 `"fmt"` 与 `"strings"` 之间插入 `"log/slog"`（字典序：`fmt` < `log/slog` < `strings`），保持 stdlib 一组、外部包一组（`TestImportsAreGroupedStdlibFirst`）。
- `log/slog` 是标准库，`TestFanOutOnlyShrinks` 只统计 `github.com/forebrain-harness/forebrain-harness/pkg/` 前缀的内部包边，`fanOutBudgets` 与 `pkg/architecture/testdata/graph.json` 均不变；`TestSQLiteStatementsUnchanged` 跳过 `_test.go` 且只收 `dbx.SQL` 字面量，测试里的 `CREATE TRIGGER` 字符串不进 SQL 快照（快照文件零改动）。
- 命名错误变量用 `clearErr`、`statusErr`、`cancelDescErr`、`failDescErr`，**绝不用 `err`** 做 `if err := ...` 短变量声明去遮蔽 `settleRunError(..., err error)` 的形参或覆盖 `finishSupervisedRun` 里的 `err`。
- 日志消息全部为**字面量动词短语**、`"run_id"` 下划线、`"err"` 放最后（`SetStatus` 站点额外带 `"status", string(...)`；`finishRun` 额外带 `"session_id"`），不抽 `noteRunStateWrite` 之类的生产 helper。

| 文件 | 当前行 | 所在函数 | 原 `_ =` 调用 | 写入 ctx（不变） | 日志写法 |
|---|---|---|---|---|---|
| `pkg/run/supervisor.go` | 74 | `settleRunError` | `ClearWait` | `bg` | `slog.ErrorContext(runCtx, "clear run wait", "run_id", runID, "err", clearErr)` |
| `pkg/run/supervisor.go` | 79 | `settleRunError` | `SetStatus` cancelled | `bg` | `slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusCancelled), "err", statusErr)` |
| `pkg/run/supervisor.go` | 80 | `settleRunError` | `CancelRunningDescendants` | `bg` | `slog.ErrorContext(runCtx, "cancel running descendants", "run_id", runID, "err", cancelDescErr)` |
| `pkg/run/supervisor.go` | 83 | `settleRunError` | `SetStatus` failed | `bg` | `slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusFailed), "err", statusErr)` |
| `pkg/run/supervisor.go` | 84 | `settleRunError` | `FailRunningDescendants` | `bg` | `slog.ErrorContext(runCtx, "fail running descendants", "run_id", runID, "err", failDescErr)` |
| `pkg/run/supervisor.go` | 120 | `finishSupervisedRun` | `ClearWait` | `bg` | `slog.ErrorContext(runCtx, "clear run wait", "run_id", runID, "err", clearErr)` |
| `pkg/run/supervisor.go` | 121 | `finishSupervisedRun` | `SetStatus` done | `bg` | `slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusDone), "err", statusErr)` |
| `pkg/run/subagent.go` | 2792 | `syncGeneralSubagentRunState` | `fac.Owner.RunRT.ClearWait` | `bg` | `slog.ErrorContext(ctx, "clear subagent run wait", "run_id", entry.RunID, "err", clearErr)`（缩进 2 层 tab） |
| `pkg/run/subagent.go` | 2794 | `syncGeneralSubagentRunState` | `fac.Owner.RunRT.SetStatus` | `bg` | `slog.ErrorContext(ctx, "set subagent run status", "run_id", entry.RunID, "status", string(status), "err", statusErr)` |
| `pkg/run/subagent.go` | 3445 | `startSubagentContinuation` | `own.RunRT.SetStatus` running | `ctx` | `slog.ErrorContext(ctx, "set subagent run status", "run_id", record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)` |
| `pkg/run/subagent.go` | 3878 | `openSubagentContinuationRun` | `fac.Owner.RunRT.SetStatus` running | `hostCtx` | `slog.ErrorContext(ctx, "set subagent run status", "run_id", prep.record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)` |
| `pkg/gateway/run_control.go` | 256 | `finishRun` | `s.RunRT.SetStatus` | `ctx` | `slog.ErrorContext(ctx, "set run status", "run_id", runID, "session_id", sessionID, "status", string(status), "err", statusErr)` |

消息计数锚（改前全部为 0，改后精确等于下列值）：

- `pkg/run/supervisor.go`：`slog.ErrorContext(runCtx, ` 共 **7** 次（其中 `"clear run wait"` 2 次、`"set run status"` 3 次、`"cancel running descendants"` 1 次、`"fail running descendants"` 1 次；该文件改前没有任何 `slog.` 调用）。
- `pkg/run/subagent.go`：`slog.ErrorContext(ctx, "set subagent run status"` **3** 次 + `slog.ErrorContext(ctx, "clear subagent run wait"` **1** 次 = **4** 处新日志（不是 `=3`！`subagent.go` 原有的 2 处 `slog.WarnContext` 与 1 处 `slog.Warn` 一行不动）。
- `pkg/gateway/run_control.go`：`slog.ErrorContext(ctx, "set run status"` **1** 次。

## Approach

把每一行 `_ = X(...)` 原位替换为 3 行（或对齐所在块缩进的 3 行）：

```text
if <op>Err := X(...); <op>Err != nil {
    slog.ErrorContext(<fn-ctx>, "<字面量动词短语>", "run_id", <id>, ..., "err", <op>Err)
}
```

三条硬约束：

1. **不改控制流、不改返回值、不重发写入**。`settleRunError` 仍返回它收到的形参 `err`；`finishSupervisedRun` 成功尾部仍 `return res, pre, nil`；`finishRun` 仍继续做 `Release` / `splitReleasedInputs` / `publishGatewayRunEvent`（仅有释放输入时）/ `stampRunEnd` / `Finish` / `startReleasedPeerTurns` / `runStartedAt.Delete`，**「The run's own lock is gone before the peer turns start」的顺序一行不动**；子 agent 函数尾部的 `finishSubagentExecution` / `syncGeneralSubagentRunState` / 通知发布照常执行。日志是旁路，不是新的失败面。
2. **不加重试、不加定时器、不加 goroutine、不抽生产 helper**。run 正在结束，没有第二次写入的生命周期载体，兜底是回收器（plan 480）；12 处各自内联 3 行，日志消息保持独立字面量，便于运维直接 grep。
3. **测试不碰生产类型、不靠 `nil DB` 捷径、不靠 `time.Sleep`**：全部用真实临时 SQLite `RunStore` + `BEFORE` 触发器 `RAISE(FAIL, ...)` 注入指定写语句失败。每个失败注入测试先做**牺牲性直接调用正控制**（断言触发器确实报错且数据库行/wait 行状态未变，证明触发器已装且目标语句的 `WHERE` 仍能匹配到行），再调目标函数，先断言**返回值与后续收尾的数据库副作用符合预期**（这些断言在 BASE 上就通过，证明函数确实走到了目标写入且继续往下跑），最后断言日志内容（这一步在 BASE 上因日志缺失而失败）。日志断言同步完成（目标写入与 `slog.ErrorContext` 都在被测函数同步调用栈内返回前完成；测试中直接同步调用函数本身，不通过外层 `go ...` 启动，因此**零 sleep、零轮询等待**）。

### `run_control.go` 的注释处理

保留原注释前三行判断（含 `that refusal is the mechanism working` 字样，保持全文件计数为 1），把句号后的边界补齐：`WHERE` 匹配 0 行返回 `nil` 不是错误；真正写不进去（`err != nil`）才会让行继续显示为 live、会话拒绝下一轮直到回收器认领——这才是要记日志的情况。日志写成 `slog.ErrorContext(ctx, "set run status", "run_id", runID, "session_id", sessionID, "status", string(status), "err", statusErr)`。`finishRun` 里这一小段以外的代码一行不动。

## Scope

**In scope**（只允许修改这 6 个文件，全部已存在于仓库，不新建任何文件；与 Drift `FILES`、`done-scope` 的 `want` 排序列表逐字节一致）：

- `pkg/gateway/run_control.go`
- `pkg/gateway/run_control_test.go`
- `pkg/run/subagent.go`
- `pkg/run/subagent_test.go`
- `pkg/run/supervisor.go`
- `pkg/run/supervisor_test.go`

测试文件直接放进上面 3 个既有同名 `_test.go`（与 3 个被改生产文件一一对应，满足 `TestTestFilesCorrespondToProductionFiles` 配对守卫），**不新建测试文件名**。

**Out of scope**（看着相关也**一个字符都不要改**）：

- **`pkg/gateway/run_control.go` 另外 3 行 `_ = s.RunRT.`**（明确保留不动，选择保持原稿函数边界的方案 + 硬锚钉死，并在此作为相邻事项上报）：
  - 当前 `:1716` `_ = s.RunRT.CancelRunningDescendants(ctx, runID)`、`:1729` `_ = s.RunRT.FailRunningDescendants(ctx, runID)`：都在 `runDetachedTurn`（`run_control.go:1656` 起）的 detached turn 取消/失败分支里，紧邻其后的 `s.finishRun(...)`。它们在 `10a49b81` 就已存在（当时行号 `:1685`/`:1698`）。原稿通篇未列这两处——原稿 Why 写明「这条写入在**三个**地方发生」并把 `run_control.go` 明确界定为「网关侧的收尾（1 处）」（只点名 `finishRun`），Approach 与 Done 也都写死「在 **11 个写入点**」「11 处各写 3 行」，是把本计划边界收在 `settleRunError`/`finishSupervisedRun`、子 agent 同步/续跑与 `finishRun` 这几个具名收尾函数上，而非整文件扫荡所有 `_ =`。
  - 当前 `:1893` `_ = s.RunRT.SetWaitingAction(ctx, runID, state.Wait{`：在 `parkDetachedRunOnApproval`（`:1887` 起）里，是把 run **停到审批门（`waiting_action`）** 的挂起写入，不是 run 终态/结束写入（旁边 `:1890` 还有 `_ = s.Sessions.AppendMessageSequenceForRun(...)` 也属于挂起路径）。原稿同样未纳入。
  - 为什么不动它们：遵守最小改动与原稿明示的函数级边界，避免未经评审把测试与行为面扩到 `runDetachedTurn`（需 `s.Core.Submit` 整条 turn 管线）和审批挂起链路。**相邻跟进建议（交给 advisor/owner 决定是否另立小计划）**：`:1716` 与 `:1729` 和本计划 `supervisor.go:80`/`:84` 的失败模式相同（detached turn 的子孙 run 取消/失败写不进去会留下停在 `running` 的子行且无日志），是最值得优先跟进的同类后续项；`:1893` `SetWaitingAction` 属挂起路径，需单独评估。
  - **硬锚钉死**：改前 `grep -cE '_ = s\.RunRT\.' pkg/gateway/run_control.go` = **4**，改后必须 = **3**（`finishRun` 那 1 行消失，另外 3 行逐字保留、各计 1 次，Steps 与 Done 同时校验这 3 行原文）。
- `pkg/run/supervisor.go` 里 `persistRunUsage` 的 2 行 `_ = rt.SetRunUsage(...)`（`:322`、`:340`，参数名是 `rt`）与 `PersistRunUsageFromError`：用量遥测写入不是 run 状态/等待/descendants 写入；用 `grep -cF '_ = rt.SetRunUsage' pkg/run/supervisor.go` = **2** 钉死不动。
- `pkg/run/subagent.go:2776` 的 `wait, _ := fac.Owner.RunRT.GetWaitForRun(bg, entry.RunID)` 与 `:2779`/`:2781` 的 `Actions.Cancel`/`Actions.Get` 忽略错误：原稿「不在范围内」**明确排除**了它们——`GetWaitForRun` 是读，`Cancel` 失败退回 `Get` 是有意的降级链，不是终态写入。本计划不改它们（注意：`syncGeneralSubagentRunState` 的 `ClearWait` 只在 `wait != nil` 分支内执行，所以测试必须先造出真实 wait 行，否则函数根本走不到 `ClearWait`）。
- `pkg/state/runrt.go` 及 `pkg/state` 下其它文件：`SetStatus` 0 行返回 `nil` 的语义是对的，本计划不改 SQL、不改存储层（SQL 快照零变化）。
- `pkg/turn/events.go` 回收器（plan 480）、任何 `Controller`/`Events` 调用、`Runner`/`Deps`/`RunRT` 类型与签名、任何生产 helper/接口/注入字段。
- `pkg/run/runner.go`、`pkg/tool/**`（plan 478 范围）、`plans/**`（含 `plans/README.md` 与本计划文件）、`pkg/architecture/**`（含 `graph.json` 与 `sqlite_sql_snapshot.json`，禁止跑生成脚本）、`third_party/silk`。
- 禁止 `go clean -cache`、禁止联网拉依赖（所有 `go` 命令带 `GOPROXY=off`）、禁止 `git push` / `git merge` / `git rebase` / `git stash` / `git commit --amend`、禁止把全量 `pkg/tui` 塞进门禁（本计划与 `pkg/tui` 零文件交集，全套 `pkg/tui` 不属于本改动风险面）。

## Commands you will need

所有测试/vet 代码块内已自包含导出 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`GOPROXY=off`、`FOREBRAIN_HOME`、`GOTMPDIR`（每次 `mktemp -d` 在 `/private/tmp` 下并由 `trap` 清理），无需跨块继承环境变量。含测试筛选正则的命令一律在下方各 Step 的 `bash` 代码块里，不放进表格。

| 用途 | 入口（见下方对应代码块） | 成功判据 |
|---|---|---|
| 环境 Bootstrap | `Git workflow` 的 `bootstrap` 块（可重复跑） | 打印 `BOOTSTRAP_OK`，`git status --porcelain` 为空 |
| Drift 与起点基线 | 顶部 `drift` 块、Step 0 的 `step0-baseline-start` / `step0-baseline-poll` | `DRIFT_OK` + `START_BASE=...`；`STEP0_BASELINE_OK` |
| 分包红→绿与竞态测试 | Step 1–6 各组后的 Verify 块 | 红块打印 `S*_RED_OK`（内部测试 `rc=1` 且无编译失败）；绿块打印 `S*_GREEN_OK`（含 `-race` 通过） |
| 静态检查与架构守卫 | `step7-static-arch-gates` 或各绿块内嵌检查 | `go vet -tags fts5 ./pkg/run ./pkg/gateway` rc=0；`gofmt -l` 6 文件无输出；`pkg/architecture` 全包 `ok` |
| 提交消息检查 | `scripts/check-commit-message.sh "$msg"` | 退出码 0 |
| 收工机器核验 | `Done criteria` 的 `done-gates`、`done-scope`、`done-cleanup` | 依次打印 `DONE_GATES_OK`、`DONE_SCOPE_OK`、`DONE_CLEANUP_OK` |

## Git workflow

- 在 dispatch 为你创建的隔离 worktree（`.worktrees/<name>`）中工作，分支名由 dispatch 给定。**不要在主检出改代码**，永不 push、永不 merge 进用户分支、永不 amend/rebase。
- 本计划只产生 **1 笔提交**（Step 8，在 Step 1–7 所有门禁全绿之后一次性提交 6 个范围内文件；任何红测试阶段都**不提交**）。Commit message 由 `scripts/check-commit-message.sh` 校验，并带恰好 1 个 `Signed-off-by`（`git commit -s` 自动生成）与恰好 1 个 `Executed-by`。
- `plans/README.md` 和本计划文件由 advisor 维护，**你不改也不提交** `plans/` 下任何文件。

### Bootstrap（首次跑任何 `go test` 前做一次；重复执行幂等）

`third_party/silk` 是 git tracked 源码目录，绝不动；`libtokenizers` 与 `pdfium` 必须是真实顶层目录 + 内部平台子目录 symlink（仅当 `$MAIN` 下对应平台子目录存在且本地不存在该子目录时链接）；`pkg/gateway/dist` 从主检出复制（`.gitkeep` 已被跟踪，复制内容被 gitignore 忽略，结尾断言 `git status --porcelain` 为空）。

```bash
# plan479: bootstrap
set -eu
ROOT=$(pwd -P)
MAIN=$(cd "$(git rev-parse --git-common-dir)/.." && pwd -P)
test "$MAIN" != "$ROOT" || { echo "STOP: run inside a linked worktree, not main checkout"; exit 1; }
test -d third_party/silk || { echo "STOP: tracked third_party/silk missing"; exit 1; }
test ! -L third_party/silk || { echo "STOP: third_party/silk is a symlink"; exit 1; }
for sub in libtokenizers pdfium; do
  if [ -L "third_party/$sub" ]; then
    rm -f "third_party/$sub"
  fi
  mkdir -p "third_party/$sub"
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ ! -e "third_party/$sub/$p" ] && [ -d "$MAIN/third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
  test -d "third_party/$sub"
  test ! -L "third_party/$sub"
done
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" || { echo "STOP: pdfium.pc missing"; exit 1; }
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -z "$(git status --porcelain)" || { echo "STOP: git status not clean after bootstrap"; git status --porcelain; exit 1; }
echo "BOOTSTRAP_OK"
```

## Steps

### Step 0 — 改动前全量基线（任何测试/生产编辑之前跑）

本步在任何 `Find` 块应用之前执行。它在后台串行跑完整 `./pkg/run` 然后完整 `./pkg/gateway`（包之间严格串行，每个后台脚本用独立 scratch `FOREBRAIN_HOME` 与 `GOTMPDIR`），日志和退出码写到按 worktree 目录名打标的 `/private/tmp/fb479-<worktree目录名>/`（记作 `$BDIR`）下，用 `.tmp` 写完再 `mv` 成 `.rc` 保证轮询不会读到半文件。

先跑启动块（只启动一次）：


```bash
# plan479: step0-baseline-start
set -eu
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
mkdir -p "$BDIR"
test ! -e "$BDIR/base-suite.pid" || { echo "STOP: baseline job already started for $BDIR; do not start twice"; exit 1; }
cat > "$BDIR/base-suite.sh" <<'EOF'
ROOT=$1
BDIR=$2
cd "$ROOT" || exit 90
export PKG_CONFIG_PATH="$ROOT/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-base-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-base-gotmp.XXXXXX)
trap 'rm -rf "$GH" "$GT"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"
go test -tags fts5 ./pkg/run -count=1 -v > "$BDIR/run-base.log" 2>&1
rc=$?
echo "$rc" > "$BDIR/run-base.rc.tmp"
mv "$BDIR/run-base.rc.tmp" "$BDIR/run-base.rc"
go test -tags fts5 ./pkg/gateway -count=1 > "$BDIR/gw-base.log" 2>&1
rc=$?
echo "$rc" > "$BDIR/gw-base.rc.tmp"
mv "$BDIR/gw-base.rc.tmp" "$BDIR/gw-base.rc"
EOF
nohup /bin/sh "$BDIR/base-suite.sh" "$PWD" "$BDIR" </dev/null >"$BDIR/bg.out" 2>&1 &
echo $! > "$BDIR/base-suite.pid"
echo "BASELINE_STARTED pid=$(cat "$BDIR/base-suite.pid") dir=$BDIR"
```

再跑轮询块（退出码 `2` 且输出 `POLL_PENDING` 时**原样重跑本块**，不要重跑启动块）：


```bash
# plan479: step0-baseline-poll
set -eu
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
i=0
while { [ ! -f "$BDIR/run-base.rc" ] || [ ! -f "$BDIR/gw-base.rc" ]; } && [ "$i" -lt 30 ]; do
  sleep 5
  i=$((i + 1))
done
if [ ! -f "$BDIR/run-base.rc" ] || [ ! -f "$BDIR/gw-base.rc" ]; then
  echo "POLL_PENDING: baseline suites still running; re-run this exact poll block"
  exit 2
fi
gw_rc=$(cat "$BDIR/gw-base.rc")
gw_ok=$(grep -cE '^ok' "$BDIR/gw-base.log" || true)
gw_fail=$(grep -cE '^--- FAIL:' "$BDIR/gw-base.log" || true)
gw_race=$(grep -c 'DATA RACE' "$BDIR/gw-base.log" || true)
if [ "$gw_rc" != "0" ] || [ "$gw_ok" != "1" ] || [ "$gw_fail" != "0" ] || [ "$gw_race" != "0" ]; then
  echo "STOP: pkg/gateway baseline is not mode=clean (rc=$gw_rc ok=$gw_ok fail=$gw_fail race=$gw_race)"
  exit 1
fi
run_rc=$(cat "$BDIR/run-base.rc")
run_bf=$(grep -c 'build failed' "$BDIR/run-base.log" || true)
base_panic=$(grep -c 'panic:' "$BDIR/run-base.log" || true)
base_exit=$(grep -c 'exit status' "$BDIR/run-base.log" || true)
base_to=$(grep -c 'test timed out' "$BDIR/run-base.log" || true)
base_started=$(grep -cE '^=== RUN   [^/]+$' "$BDIR/run-base.log" || true)
base_completed=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$BDIR/run-base.log" || true)
base_fail_lines=$(grep -cE '^FAIL' "$BDIR/run-base.log" || true)
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-base.log" | LC_ALL=C sort > "$BDIR/run-base.fails.tmp"
run_nf=$(wc -l < "$BDIR/run-base.fails.tmp" | tr -d ' ')
base_no_summary=0
if [ "$run_rc" != "0" ] && [ "$base_fail_lines" = "0" ]; then base_no_summary=1; fi
if [ "$run_bf" != "0" ] || [ "$base_panic" != "0" ] || [ "$base_exit" != "0" ] || [ "$base_to" != "0" ] || [ "$base_started" != "$base_completed" ] || [ "$base_no_summary" != "0" ]; then
  echo "STOP: pkg/run baseline aborted or build failed (rc=$run_rc bf=$run_bf panic=$base_panic exit_status=$base_exit timeout=$base_to started=$base_started completed=$base_completed fail_lines=$base_fail_lines)"
  exit 1
fi
mv "$BDIR/run-base.fails.tmp" "$BDIR/run-base.fails"
echo "RUN_BASE_RC=$run_rc RUN_BASE_FAILS=$run_nf GW_BASE_MODE=clean"
echo "STEP0_BASELINE_OK"
```

预期与判据：

- 打印 `RUN_BASE_RC=<rc> RUN_BASE_FAILS=<n> GW_BASE_MODE=clean` 和 `STEP0_BASELINE_OK`（`RUN_BASE_RC` 在常见环境下为非 0，表示基线自身就有环境性失败，这正是要留基线做 SAME-SET 的原因；若你的机器上 `pkg/run` 基线恰好全绿 `RUN_BASE_RC=0` 也可以，只要 `build failed` 为 0 且无任何进程级中止痕迹——日志无 `panic:`/`exit status`/`test timed out`、顶层 `^=== RUN   ` 数等于列首 `^--- (PASS|FAIL|SKIP): ` 完成数、非零 `rc` 时至少有一行 `^FAIL` 汇总——后续 Step 7 与它严格相等即可。全量 `pkg/run` 用 `-v` 落日志就是为了能用「启动数 == 完成数」识别测试二进制中途 `os.Exit`/`panic` 导致的无声截断）。
- 全量 `pkg/gateway` 基线必须是 `mode=clean`（`rc=0`、`^ok` 恰 1、`^--- FAIL:` 为 0、`DATA RACE` 为 0）。若不满足，触发 **STOP #2**，不要继续。
- 作者在本机 `2be6d7c0` 实测到的 `pkg/run` 基线（`GOTMPDIR` 在 `/private/tmp` 下）有 5 个 `orchestration_llm_test.go` 内环境性失败：`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`。这个名单**只作参考，绝不硬编码进门禁**；门禁比较的是你自己 Step 0 现场记录的排序名单与 Step 7 改动后现场跑出的排序名单（严格 SAME-SET）。
- `$BDIR` 里的 `run-base.log`、`run-base.rc`、`run-base.fails` 以及后面 Step 7 生成的 `run-after.*`/`gw-after.*` 必须**一直保留到 `done-cleanup`**。在 `done-gates` 与 `done-scope` 通过之前绝不手工删除 `/private/tmp/fb479-*`。

### Step 1 — 先写 `pkg/run` supervisor 的红测试（group `s1`）

按文中顺序应用下面 2 个 EDIT 块（都在 `pkg/run/supervisor_test.go`）：先补 stdlib import（`bytes`、`log/slog`、`strings`、`sync`），再在文件末尾追加互斥保护的日志捕获器、SQLite fixture 辅助函数和 8 个测试函数。

`group` 内只有这些代码自包含使用 `s1` 新加的 4 个 import 与全部 helper，所以在 BASE 上应用 `s1` 后立刻编译通过、无 unused import/变量问题。`captureRunWriteLogs` 在 `t.Cleanup` 恢复 `slog` 默认 logger，buffer 带 `sync.Mutex`，所有测试**都不调用 `t.Parallel()`**。SQLite 触发器放在全新临时库里、按目标 `runID` 或 `parent_run_id` 过滤，因此各失败注入测试互不干扰。


<!-- BEGIN EDIT id=s1-sup-test-imports path=pkg/run/supervisor_test.go group=s1 -->
Find:
```go
import (
	"context"
	"errors"
	"path/filepath"
	"testing"
```
Replace with:
```go
import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-sup-test-body path=pkg/run/supervisor_test.go group=s1 -->
Find:
```go
	if len(reasoning) != 0 || len(deltas) != 0 {
		t.Fatalf("the hook's stream reached the dispatching turn's sink: reasoning=%v deltas=%v, want none", reasoning, deltas)
	}
}
```
Replace with:
```go
	if len(reasoning) != 0 || len(deltas) != 0 {
		t.Fatalf("the hook's stream reached the dispatching turn's sink: reasoning=%v deltas=%v, want none", reasoning, deltas)
	}
}

// runWriteLogBuffer is a mutex-guarded destination for slog's text handler so
// log-capturing tests stay race-free even when other code logs concurrently.
type runWriteLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *runWriteLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *runWriteLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *runWriteLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

// captureRunWriteLogs points the process default slog logger at a fresh buffer
// for one serial test and restores the previous logger on cleanup.
func captureRunWriteLogs(t *testing.T) *runWriteLogBuffer {
	t.Helper()
	buf := &runWriteLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func newRunWriteTestStore(t *testing.T) *state.RunStore {
	t.Helper()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(t.TempDir(), "state.sqlite"))
	if err != nil {
		t.Fatalf("OpenStateForTest: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &state.RunStore{DB: db, Owner: "plan479-test"}
}

func createPrimaryRunForWriteTest(t *testing.T, runs *state.RunStore, sid string) *state.Run {
	t.Helper()
	ctx := context.Background()
	if err := state.NewSessionStore(runs.DB, "main").Ensure(ctx, sid, sid); err != nil {
		t.Fatalf("Ensure session %s: %v", sid, err)
	}
	rr, err := runs.CreateRun(ctx, sid, "work")
	if err != nil {
		t.Fatalf("CreateRun(%s): %v", sid, err)
	}
	return rr
}

func parkRunForWriteTest(t *testing.T, runs *state.RunStore, runID, sid string) {
	t.Helper()
	ctx := context.Background()
	act, err := (&state.ActionService{DB: runs.DB}).CreatePending(ctx, sid, "tool_approval", map[string]any{})
	if err != nil {
		t.Fatalf("CreatePending action: %v", err)
	}
	if err := runs.SetWaitingAction(ctx, runID, state.Wait{RunID: runID, ActionID: act.ID, ToolName: "shell"}); err != nil {
		t.Fatalf("SetWaitingAction(%s): %v", runID, err)
	}
	w, err := runs.GetWaitForRun(ctx, runID)
	if err != nil || w == nil {
		t.Fatalf("expected durable wait row for %s, got w=%v err=%v", runID, w, err)
	}
	assertRunStatusForWriteTest(t, runs, runID, state.RunStatusWaitingAction)
}

func execRunWriteSQL(t *testing.T, runs *state.RunStore, query string) {
	t.Helper()
	if _, err := runs.DB.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("exec SQL failed: %v\nSQL: %s", err, query)
	}
}

func assertRunStatusForWriteTest(t *testing.T, runs *state.RunStore, runID string, want state.RunStatus) {
	t.Helper()
	got, err := runs.GetRun(context.Background(), runID)
	if err != nil {
		t.Fatalf("GetRun(%s): %v", runID, err)
	}
	if got.Status != want {
		t.Fatalf("run %s status = %q, want %q", runID, got.Status, want)
	}
}

func TestSettleRunErrorLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-clear-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-clear-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_clear_wait BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w == nil {
		t.Fatalf("positive control: failed ClearWait removed the wait row: w=%v err=%v", w, err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("turn boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want run's own error %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "clear run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one clear run wait line):\n%s", out)
	}
}

func TestSettleRunErrorLogsCancelledStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-cancel-status")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-cancel-status", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_cancel_status BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'cancelled' BEGIN SELECT RAISE(FAIL, 'injected cancel status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusCancelled); err == nil || !strings.Contains(err.Error(), "injected cancel status failure") {
		t.Fatalf("positive control: trigger did not reject cancelled SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusCancelled)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=cancelled") || !strings.Contains(out, "injected cancel status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status cancelled line):\n%s", out)
	}
}

func TestSettleRunErrorLogsCancelRunningDescendantsFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-cancel-desc")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-cancel-desc", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_cancel_desc BEFORE UPDATE ON fb_runs WHEN OLD.parent_run_id = '"+rr.ID+"' AND NEW.status = 'cancelled' BEGIN SELECT RAISE(FAIL, 'injected cancel descendants failure'); END")
	if err := runs.CancelRunningDescendants(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected cancel descendants failure") {
		t.Fatalf("positive control: trigger did not reject CancelRunningDescendants, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusCancelled)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)
	out := logs.String()
	if !strings.Contains(out, "cancel running descendants") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected cancel descendants failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one cancel running descendants line):\n%s", out)
	}
}

func TestSettleRunErrorLogsFailedStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fail-status")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-fail-status", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fail_status BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'failed' BEGIN SELECT RAISE(FAIL, 'injected fail status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusFailed); err == nil || !strings.Contains(err.Error(), "injected fail status failure") {
		t.Fatalf("positive control: trigger did not reject failed SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusRunning)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=failed") || !strings.Contains(out, "injected fail status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status failed line):\n%s", out)
	}
}

func TestSettleRunErrorLogsFailRunningDescendantsFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fail-desc")
	child, err := runs.CreateSubagentRun(ctx, rr.ID, "sid-sup-fail-desc", "child work")
	if err != nil {
		t.Fatalf("CreateSubagentRun: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fail_desc BEFORE UPDATE ON fb_runs WHEN OLD.parent_run_id = '"+rr.ID+"' AND NEW.status = 'failed' BEGIN SELECT RAISE(FAIL, 'injected fail descendants failure'); END")
	if err := runs.FailRunningDescendants(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected fail descendants failure") {
		t.Fatalf("positive control: trigger did not reject FailRunningDescendants, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	want := errors.New("boom")
	if got := (Options{RunRT: runs}).settleRunError(ctx, rr.ID, want); !errors.Is(got, want) {
		t.Fatalf("settleRunError returned %v, want %v", got, want)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	assertRunStatusForWriteTest(t, runs, child.ID, state.RunStatusRunning)
	out := logs.String()
	if !strings.Contains(out, "fail running descendants") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected fail descendants failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one fail running descendants line):\n%s", out)
	}
}

func TestFinishSupervisedRunLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fin-clear")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-fin-clear")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fin_clear BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected finish clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected finish clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	_, _, err := (Options{RunRT: runs}).finishSupervisedRun(ctx, rr.ID, "sid-sup-fin-clear", goalState{}, nil, hook.PreHookResult{}, nil)
	if err != nil {
		t.Fatalf("finishSupervisedRun returned %v, want nil on successful run", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusDone)
	out := logs.String()
	if !strings.Contains(out, "clear run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected finish clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one finish clear run wait line):\n%s", out)
	}
}

func TestFinishSupervisedRunLogsDoneStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sup-fin-done")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sup-fin-done")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_fin_done BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected done status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected done status failure") {
		t.Fatalf("positive control: trigger did not reject done SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	logs := captureRunWriteLogs(t)
	logs.Reset()
	_, _, err := (Options{RunRT: runs}).finishSupervisedRun(ctx, rr.ID, "sid-sup-fin-done", goalState{}, nil, hook.PreHookResult{}, nil)
	if err != nil {
		t.Fatalf("finishSupervisedRun returned %v, want nil on successful run", err)
	}
	if w, werr := runs.GetWaitForRun(ctx, rr.ID); werr != nil || w != nil {
		t.Fatalf("expected ClearWait to have removed wait row, got w=%v err=%v", w, werr)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected done status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set run status done line):\n%s", out)
	}
}

func TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	logs := captureRunWriteLogs(t)
	o := Options{RunRT: runs}

	r1 := createPrimaryRunForWriteTest(t, runs, "sid-sup-ok-1")
	want1 := errors.New("boom")
	if got := o.settleRunError(ctx, r1.ID, want1); !errors.Is(got, want1) {
		t.Fatalf("settleRunError returned %v, want %v", got, want1)
	}
	assertRunStatusForWriteTest(t, runs, r1.ID, state.RunStatusFailed)
	if out := logs.String(); out != "" {
		t.Fatalf("successful settleRunError logged an error:\n%s", out)
	}

	r2 := createPrimaryRunForWriteTest(t, runs, "sid-sup-ok-2")
	parkRunForWriteTest(t, runs, r2.ID, "sid-sup-ok-2")
	if got := o.settleRunError(ctx, r2.ID, context.Canceled); !errors.Is(got, context.Canceled) {
		t.Fatalf("settleRunError returned %v, want context.Canceled", got)
	}
	assertRunStatusForWriteTest(t, runs, r2.ID, state.RunStatusCancelled)
	if w, err := runs.GetWaitForRun(ctx, r2.ID); err != nil || w != nil {
		t.Fatalf("expected wait cleared on cancel settle, got w=%v err=%v", w, err)
	}
	if out := logs.String(); out != "" {
		t.Fatalf("successful cancel settleRunError logged an error:\n%s", out)
	}

	r3 := createPrimaryRunForWriteTest(t, runs, "sid-sup-terminal")
	if err := runs.SetStatus(ctx, r3.ID, state.RunStatusDone); err != nil {
		t.Fatalf("seed terminal status: %v", err)
	}
	logs.Reset()
	want3 := errors.New("late failure")
	if got := o.settleRunError(ctx, r3.ID, want3); !errors.Is(got, want3) {
		t.Fatalf("settleRunError on already-terminal run returned %v, want %v", got, want3)
	}
	if _, _, ferr := o.finishSupervisedRun(ctx, r3.ID, "sid-sup-terminal", goalState{}, nil, hook.PreHookResult{}, nil); ferr != nil {
		t.Fatalf("finishSupervisedRun on already-terminal run returned %v, want nil", ferr)
	}
	assertRunStatusForWriteTest(t, runs, r3.ID, state.RunStatusDone)
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal 0-row refusal must return nil and log nothing, got:\n%s", out)
	}
}
```
<!-- END EDIT -->


**Verify（红）**：期望脚本退出码 `0`、最后一行打印 `S1_RED_OK selected=8 red_fail=7 no_noise_pass=1 guard_pass=1`。块内断言了：用 `-list` 精确选中 8 个新测试；`go test` 红跑 `rc` 精确等于 `1`；`build failed`/`panic:`/`DATA RACE` 均为 0；7 个失败注入测试名排序后与预期 7 个完全一致；无噪声测试 `TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal` 在 BASE 上 `PASS`；`swallowed run state write left no error log` 标记恰好出现 7 次（证明 7 个红全部红在「缺错误日志」这一条断言上，而不是编译错误或前置正控制失败）；既有守卫 `TestRunReturnsTheSessionBusyRefusalAsItIs` 仍 `PASS`。若不符合，按 **STOP #4** 处理（禁止用 `git stash` 或注释代码制造红态）。


```bash
# plan479: s1-red-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^Test(SettleRunErrorLogsClearWaitFailure|SettleRunErrorLogsCancelledStatusFailure|SettleRunErrorLogsCancelRunningDescendantsFailure|SettleRunErrorLogsFailedStatusFailure|SettleRunErrorLogsFailRunningDescendantsFailure|FinishSupervisedRunLogsClearWaitFailure|FinishSupervisedRunLogsDoneStatusFailure|RunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/run -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "8"
rc=0
go test -tags fts5 ./pkg/run -run "$RE" -count=1 -v > "$VD/red.log" 2>&1 || rc=$?
test "$rc" = "1"
test "$(grep -c 'build failed' "$VD/red.log" || true)" = "0"
test "$(grep -c 'panic:' "$VD/red.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/red.log" || true)" = "0"
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$VD/red.log" | LC_ALL=C sort > "$VD/got.fails"
printf '%s\n' \
  TestFinishSupervisedRunLogsClearWaitFailure \
  TestFinishSupervisedRunLogsDoneStatusFailure \
  TestSettleRunErrorLogsCancelRunningDescendantsFailure \
  TestSettleRunErrorLogsCancelledStatusFailure \
  TestSettleRunErrorLogsClearWaitFailure \
  TestSettleRunErrorLogsFailRunningDescendantsFailure \
  TestSettleRunErrorLogsFailedStatusFailure \
  | LC_ALL=C sort > "$VD/want.fails"
cmp -s "$VD/want.fails" "$VD/got.fails" || { echo "unexpected red FAIL set:"; cat "$VD/got.fails"; exit 1; }
test "$(grep -cE '^--- PASS: ' "$VD/red.log" || true)" = "1"
grep -q '^--- PASS: TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal ' "$VD/red.log"
test "$(grep -c 'swallowed run state write left no error log' "$VD/red.log" || true)" = "7"
go test -tags fts5 ./pkg/run -run '^TestRunReturnsTheSessionBusyRefusalAsItIs$' -count=1 -v > "$VD/guard.log" 2>&1
grep -q '^--- PASS: TestRunReturnsTheSessionBusyRefusalAsItIs ' "$VD/guard.log"
test "$(grep -cE '^--- FAIL:' "$VD/guard.log" || true)" = "0"
echo "S1_RED_OK selected=8 red_fail=7 no_noise_pass=1 guard_pass=1"
```

### Step 2 — 实现 `pkg/run/supervisor.go` 的 7 处留痕（group `s2`）

按顺序应用下面 3 个 EDIT 块：stdlib import 加 `"log/slog"`；`settleRunError` 的 5 处 `_ =` 换成带 `clearErr`/`statusErr`/`cancelDescErr`/`failDescErr` 的 `if` 日志（返回值仍 `return err`，`bg` 写入不改）；`finishSupervisedRun` 成功尾部的 2 处换成同样写法（仍 `return res, pre, nil`）。其余函数、`persistRunUsage` 与 `Run`/`runExistingSupervised` 一行不动。


<!-- BEGIN EDIT id=s2-sup-import path=pkg/run/supervisor.go group=s2 -->
Find:
```go
	"fmt"
	"strings"
	"time"
```
Replace with:
```go
	"fmt"
	"log/slog"
	"strings"
	"time"
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-sup-settle path=pkg/run/supervisor.go group=s2 -->
Find:
```go
func (o Options) settleRunError(runCtx context.Context, runID string, err error) error {
	bg := context.Background()
	var rae *tool.RequiresActionError
	if errors.As(err, &rae) {
		o.suspendRun(runID)
		return err
	}
	_ = o.RunRT.ClearWait(bg, runID)
	// A refusal without words ends the turn the way a user cancel does: the
	// refusal is already recorded on the parked call, and the run says
	// cancelled rather than failed (plan 129).
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {
		_ = o.RunRT.SetStatus(bg, runID, state.RunStatusCancelled)
		_ = o.RunRT.CancelRunningDescendants(bg, runID)
		return err
	}
	_ = o.RunRT.SetStatus(bg, runID, state.RunStatusFailed)
	_ = o.RunRT.FailRunningDescendants(bg, runID)
	return err
}
```
Replace with:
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
		if cancelDescErr := o.RunRT.CancelRunningDescendants(bg, runID); cancelDescErr != nil {
			slog.ErrorContext(runCtx, "cancel running descendants", "run_id", runID, "err", cancelDescErr)
		}
		return err
	}
	if statusErr := o.RunRT.SetStatus(bg, runID, state.RunStatusFailed); statusErr != nil {
		slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusFailed), "err", statusErr)
	}
	if failDescErr := o.RunRT.FailRunningDescendants(bg, runID); failDescErr != nil {
		slog.ErrorContext(runCtx, "fail running descendants", "run_id", runID, "err", failDescErr)
	}
	return err
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-sup-finish-tail path=pkg/run/supervisor.go group=s2 -->
Find:
```go
	_ = o.RunRT.ClearWait(bg, runID)
	_ = o.RunRT.SetStatus(bg, runID, state.RunStatusDone)
	return res, pre, nil
```
Replace with:
```go
	if clearErr := o.RunRT.ClearWait(bg, runID); clearErr != nil {
		slog.ErrorContext(runCtx, "clear run wait", "run_id", runID, "err", clearErr)
	}
	if statusErr := o.RunRT.SetStatus(bg, runID, state.RunStatusDone); statusErr != nil {
		slog.ErrorContext(runCtx, "set run status", "run_id", runID, "status", string(state.RunStatusDone), "err", statusErr)
	}
	return res, pre, nil
```
<!-- END EDIT -->


**Verify（绿）**：期望退出码 `0` 并打印 `S2_GREEN_OK pass=8 race_pass=8 sup_slog_context=7 arch_engine_guard=PASS`。含 8 个新测试普通跑全 PASS、`-race` 跑全 PASS 且 0 `DATA RACE`、静态计数（`_ = o.RunRT.` 为 0、`_ = rt.SetRunUsage` 保持 2、`slog.ErrorContext(runCtx, ` 为 7、无裸 `slog.Error(`）、`gofmt -l` 两文件为空、`go vet -tags fts5 ./pkg/run` 通过、聚焦 `TestEngineLogsCarryContext` `-v` PASS。若失败触发 **STOP #5** 或 **STOP #6**。


```bash
# plan479: s2-green-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^Test(SettleRunErrorLogsClearWaitFailure|SettleRunErrorLogsCancelledStatusFailure|SettleRunErrorLogsCancelRunningDescendantsFailure|SettleRunErrorLogsFailedStatusFailure|SettleRunErrorLogsFailRunningDescendantsFailure|FinishSupervisedRunLogsClearWaitFailure|FinishSupervisedRunLogsDoneStatusFailure|RunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/run -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "8"
go test -tags fts5 ./pkg/run -run "$RE" -count=1 -v > "$VD/green.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/green.log" || true)" = "8"
test "$(grep -cE '^--- FAIL:' "$VD/green.log" || true)" = "0"
grep -q '^ok' "$VD/green.log"
go test -tags fts5 -race ./pkg/run -run "$RE" -count=1 -v > "$VD/race.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/race.log" || true)" = "8"
test "$(grep -cE '^--- FAIL:' "$VD/race.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/race.log" || true)" = "0"
grep -q '^ok' "$VD/race.log"
test "$(grep -cF '_ = o.RunRT.' pkg/run/supervisor.go || true)" = "0"
test "$(grep -cF '_ = rt.SetRunUsage' pkg/run/supervisor.go || true)" = "2"
test "$(grep -cF 'slog.ErrorContext(runCtx, ' pkg/run/supervisor.go || true)" = "7"
test "$(grep -cF 'slog.Error(' pkg/run/supervisor.go || true)" = "0"
test -z "$(gofmt -l pkg/run/supervisor.go pkg/run/supervisor_test.go)"
go vet -tags fts5 ./pkg/run > "$VD/vet.log" 2>&1
go test -tags fts5 ./pkg/architecture -run '^TestEngineLogsCarryContext$' -count=1 -v > "$VD/eng.log" 2>&1
grep -q '^--- PASS: TestEngineLogsCarryContext ' "$VD/eng.log"
echo "S2_GREEN_OK pass=8 race_pass=8 sup_slog_context=7 arch_engine_guard=PASS"
```

### Step 3 — 写 `pkg/run` subagent 的红测试（group `s3`，必须先红）

在 `s2` 已绿的基础上，应用下面 **1 个** EDIT 块（`pkg/run/subagent_test.go` 末尾追加 5 个测试函数）。它**不需要改 `subagent_test.go` 的 import 块**：只用该文件已有的 `context`、`errors`、`filepath`、`strings`、`testing` 与 `agent`、`state` 包，加上 `s1` 已在 `supervisor_test.go` 定义并验证过的测试辅助函数，以及 `subagent_test.go` 既有的 `noopSubagentExecutor`（在 `subagent_test.go:2109` 已定义）。`s3` 这组代码**不新增任何 import，也不新增任何 helper 函数**（只声明 5 个 `Test*` 顶层测试函数）。

这 5 个测试直接**同步**调用 `syncGeneralSubagentRunState`、`startSubagentContinuation`、`openSubagentContinuationRun`（外层调用方虽然有用 `go` 启动的，测试里不用 `go`，所以日志在函数返回时已同步写入，断言零 sleep）：

- `startSubagentContinuation` 测试把 `record.Worktree` 指到不存在的目录，让 `subagentWorktreeMissing` 返回错误、跳过真实 `runSubagentExecution`（不发任何 LLM 请求），随后函数尾部 `syncGeneralSubagentRunState` 仍会把这次失败执行结算成 `failed`——测试断言最终 DB 状态为 `failed`，同时断言 `status=running` 的错误日志恰好 1 行（尾部 `SetStatus(failed)` 成功不记日志）。`Model`/`ModelID`/`ReasoningEffort` 设非空值使 `AgentModel`/`AgentModelRow` 走纯字段分支，不读模型目录。
- `openSubagentContinuationRun` 测试直接调用它拿到 `*subagentContinuationRun`（不调用其 `.run()`，故不跑 LLM），并用 `defer` 调 `cr.cancelRun` 与 `cr.handle.Finish` 释放注册表句柄；断言行保持 `waiting_action`（证明 `SetStatus(running)` 被触发器拒绝、而非 guard 提前跳过）且日志带 `injected open continuation running failure`。


<!-- BEGIN EDIT id=s3-sub-test-body path=pkg/run/subagent_test.go group=s3 -->
Find:
```go
	if _, got := mergeSteers(single); len(got) != 1 || got[0].Name != "audit" {
		t.Fatalf("single-pair mergeSteers skills = %#v", got)
	}
}
```
Replace with:
```go
	if _, got := mergeSteers(single); len(got) != 1 || got[0].Name != "audit" {
		t.Fatalf("single-pair mergeSteers skills = %#v", got)
	}
}

func TestSyncGeneralSubagentRunStateLogsClearWaitFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-clear-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sub-clear-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_sub_clear BEFORE DELETE ON fb_run_waits WHEN OLD.run_id = '"+rr.ID+"' BEGIN SELECT RAISE(FAIL, 'injected subagent clear wait failure'); END")
	if err := runs.ClearWait(ctx, rr.ID); err == nil || !strings.Contains(err.Error(), "injected subagent clear wait failure") {
		t.Fatalf("positive control: trigger did not reject ClearWait, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	fac := Factory{Owner: &Runner{Deps: &Deps{RunRT: runs}}}
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: rr.ID, SessionID: "sid-sub-clear-fail", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusDone)
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w == nil {
		t.Fatalf("failed ClearWait should leave wait row present: w=%v err=%v", w, err)
	}
	out := logs.String()
	if !strings.Contains(out, "clear subagent run wait") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "injected subagent clear wait failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one clear subagent run wait line):\n%s", out)
	}
}

func TestSyncGeneralSubagentRunStateLogsSetStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-set-fail")
	parkRunForWriteTest(t, runs, rr.ID, "sid-sub-set-fail")
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_sub_done BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected subagent done status failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected subagent done status failure") {
		t.Fatalf("positive control: trigger did not reject done SetStatus, got %v", err)
	}

	logs := captureRunWriteLogs(t)
	logs.Reset()
	fac := Factory{Owner: &Runner{Deps: &Deps{RunRT: runs}}}
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: rr.ID, SessionID: "sid-sub-set-fail", Status: agent.StatusOK})
	if w, err := runs.GetWaitForRun(ctx, rr.ID); err != nil || w != nil {
		t.Fatalf("expected ClearWait before SetStatus to have removed wait row, got w=%v err=%v", w, err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected subagent done status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one set subagent run status done line):\n%s", out)
	}
}

func TestStartSubagentContinuationLogsRunningStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-start-cont")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_start_run BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'running' BEGIN SELECT RAISE(FAIL, 'injected start continuation running failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusRunning); err == nil || !strings.Contains(err.Error(), "injected start continuation running failure") {
		t.Fatalf("positive control: trigger did not reject running SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	record := agent.HistoryEntry{
		RunID: rr.ID, SessionID: "sid-sub-start-cont", TaskID: "task-start-cont",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
		ModelProvider: "test-prov", ReasoningEffort: "medium",
		Worktree: filepath.Join(t.TempDir(), "missing-worktree"),
	}
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}, SubagentExecutor: noopSubagentExecutor{}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}
	logs := captureRunWriteLogs(t)
	logs.Reset()
	startSubagentContinuation(ctx, fac, &subagentChannel{}, record, Input{Text: "continue"})
	// Tail syncGeneralSubagentRunState settles the failed execution to failed after
	// the running write failed, proving control flow continued past SetStatus.
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusFailed)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=running") || !strings.Contains(out, "injected start continuation running failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one start continuation set subagent run status running line):\n%s", out)
	}
}

func TestOpenSubagentContinuationRunLogsRunningStatusFailure(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	rr := createPrimaryRunForWriteTest(t, runs, "sid-sub-open-cont")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action: %v", err)
	}
	execRunWriteSQL(t, runs, "CREATE TRIGGER trg_plan479_open_run BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'running' BEGIN SELECT RAISE(FAIL, 'injected open continuation running failure'); END")
	if err := runs.SetStatus(ctx, rr.ID, state.RunStatusRunning); err == nil || !strings.Contains(err.Error(), "injected open continuation running failure") {
		t.Fatalf("positive control: trigger did not reject running SetStatus, got %v", err)
	}
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)

	record := agent.HistoryEntry{
		RunID: rr.ID, SessionID: "sid-sub-open-cont", TaskID: "task-open-cont",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
	}
	prep := subagentContinuation{record: record, lifecycle: record}
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}
	logs := captureRunWriteLogs(t)
	logs.Reset()
	cr := openSubagentContinuationRun(ctx, fac, prep, nil)
	defer func() {
		cr.cancelRun(context.Canceled)
		cr.handle.Finish(record)
	}()
	assertRunStatusForWriteTest(t, runs, rr.ID, state.RunStatusWaitingAction)
	out := logs.String()
	if !strings.Contains(out, "set subagent run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "status=running") || !strings.Contains(out, "injected open continuation running failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("swallowed run state write left no error log (want one open continuation set subagent run status running line):\n%s", out)
	}
}

func TestSubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	runs := newRunWriteTestStore(t)
	logs := captureRunWriteLogs(t)
	fac := Factory{
		Owner:         &Runner{Deps: &Deps{RunRT: runs}, SubagentExecutor: noopSubagentExecutor{}},
		WorkspaceRoot: t.TempDir(),
		Home:          t.TempDir(),
	}

	r1 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-sync")
	parkRunForWriteTest(t, runs, r1.ID, "sid-sub-ok-sync")
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: r1.ID, SessionID: "sid-sub-ok-sync", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, r1.ID, state.RunStatusDone)
	if w, err := runs.GetWaitForRun(ctx, r1.ID); err != nil || w != nil {
		t.Fatalf("expected wait cleared, got w=%v err=%v", w, err)
	}
	if out := logs.String(); out != "" {
		t.Fatalf("successful syncGeneralSubagentRunState logged an error:\n%s", out)
	}

	r2 := createPrimaryRunForWriteTest(t, runs, "sid-sub-terminal")
	if err := runs.SetStatus(ctx, r2.ID, state.RunStatusDone); err != nil {
		t.Fatalf("seed done: %v", err)
	}
	logs.Reset()
	syncGeneralSubagentRunState(fac, ctx, agent.HistoryEntry{RunID: r2.ID, SessionID: "sid-sub-terminal", Status: agent.StatusOK})
	assertRunStatusForWriteTest(t, runs, r2.ID, state.RunStatusDone)
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal subagent SetStatus 0-row write logged an error:\n%s", out)
	}

	r3 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-open")
	if err := runs.SetStatus(ctx, r3.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action for open: %v", err)
	}
	rec3 := agent.HistoryEntry{RunID: r3.ID, SessionID: "sid-sub-ok-open", TaskID: "task-ok-open", Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id"}
	logs.Reset()
	cr := openSubagentContinuationRun(ctx, fac, subagentContinuation{record: rec3, lifecycle: rec3}, nil)
	cr.cancelRun(context.Canceled)
	cr.handle.Finish(rec3)
	assertRunStatusForWriteTest(t, runs, r3.ID, state.RunStatusRunning)
	if out := logs.String(); out != "" {
		t.Fatalf("successful openSubagentContinuationRun SetStatus logged an error:\n%s", out)
	}

	r4 := createPrimaryRunForWriteTest(t, runs, "sid-sub-ok-start")
	if err := runs.SetStatus(ctx, r4.ID, state.RunStatusWaitingAction); err != nil {
		t.Fatalf("seed waiting_action for start: %v", err)
	}
	rec4 := agent.HistoryEntry{
		RunID: r4.ID, SessionID: "sid-sub-ok-start", TaskID: "task-ok-start",
		Status: agent.StatusRunning, Model: "test-model", ModelID: "test-model-id",
		ModelProvider: "test-prov", ReasoningEffort: "medium",
		Worktree: filepath.Join(t.TempDir(), "missing-worktree"),
	}
	logs.Reset()
	startSubagentContinuation(ctx, fac, &subagentChannel{}, rec4, Input{Text: "continue"})
	assertRunStatusForWriteTest(t, runs, r4.ID, state.RunStatusFailed)
	if out := logs.String(); out != "" {
		t.Fatalf("successful startSubagentContinuation writes logged an error:\n%s", out)
	}
}
```
<!-- END EDIT -->


**Verify（红）**：必须在 Step 4 改 `subagent.go` **之前**跑。期望退出码 `0` 并打印 `S3_RED_OK selected=5 red_fail=4 no_noise_pass=1 guard_pass=1`。块内断言 `-list` 选中 5 个、红跑 `rc=1`、`build failed`/`panic:`/`DATA RACE` 全 0、失败名单精确等于 4 个失败注入测试、无噪声测试在 BASE 上 `PASS`、`swallowed run state write left no error log` 恰好 4 次、既有 `TestSubagentToolsRejectWhenCoordinatedExecutionCapacityZero` 仍 `PASS`。若它意外已经绿了（比如有人已给 `subagent.go` 加过同样日志），触发 **STOP #4**，不要伪造红。


```bash
# plan479: s3-red-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^Test(SyncGeneralSubagentRunStateLogsClearWaitFailure|SyncGeneralSubagentRunStateLogsSetStatusFailure|StartSubagentContinuationLogsRunningStatusFailure|OpenSubagentContinuationRunLogsRunningStatusFailure|SubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/run -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "5"
rc=0
go test -tags fts5 ./pkg/run -run "$RE" -count=1 -v > "$VD/red.log" 2>&1 || rc=$?
test "$rc" = "1"
test "$(grep -c 'build failed' "$VD/red.log" || true)" = "0"
test "$(grep -c 'panic:' "$VD/red.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/red.log" || true)" = "0"
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$VD/red.log" | LC_ALL=C sort > "$VD/got.fails"
printf '%s\n' \
  TestOpenSubagentContinuationRunLogsRunningStatusFailure \
  TestStartSubagentContinuationLogsRunningStatusFailure \
  TestSyncGeneralSubagentRunStateLogsClearWaitFailure \
  TestSyncGeneralSubagentRunStateLogsSetStatusFailure \
  | LC_ALL=C sort > "$VD/want.fails"
cmp -s "$VD/want.fails" "$VD/got.fails" || { echo "unexpected red FAIL set:"; cat "$VD/got.fails"; exit 1; }
test "$(grep -cE '^--- PASS: ' "$VD/red.log" || true)" = "1"
grep -q '^--- PASS: TestSubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal ' "$VD/red.log"
test "$(grep -c 'swallowed run state write left no error log' "$VD/red.log" || true)" = "4"
go test -tags fts5 ./pkg/run -run '^TestSubagentToolsRejectWhenCoordinatedExecutionCapacityZero$' -count=1 -v > "$VD/guard.log" 2>&1
grep -q '^--- PASS: TestSubagentToolsRejectWhenCoordinatedExecutionCapacityZero ' "$VD/guard.log"
test "$(grep -cE '^--- FAIL:' "$VD/guard.log" || true)" = "0"
echo "S3_RED_OK selected=5 red_fail=4 no_noise_pass=1 guard_pass=1"
```

### Step 4 — 实现 `pkg/run/subagent.go` 的 4 处留痕（group `s4`）

按顺序应用下面 3 个 EDIT 块（共覆盖 4 个站点）：`s4-sub-sync` 一次替换 `syncGeneralSubagentRunState` 里相邻的 `ClearWait`（在 `if wait != nil` 内、2 层 tab 缩进）与 `SetStatus`（1 层 tab 缩进）两行；`s4-sub-start-cont` 替换 `startSubagentContinuation` 的 `own.RunRT.SetStatus` running；`s4-sub-open-cont` 替换 `openSubagentContinuationRun` 的 `fac.Owner.RunRT.SetStatus` running（写入仍传 `hostCtx`，日志传函数形参 `ctx`）。不改 `log/slog` import（已有），不动 `:2776` `GetWaitForRun` 与 `Actions` 行。


<!-- BEGIN EDIT id=s4-sub-sync path=pkg/run/subagent.go group=s4 -->
Find:
```go
		_ = fac.Owner.RunRT.ClearWait(bg, entry.RunID)
	}
	_ = fac.Owner.RunRT.SetStatus(bg, entry.RunID, status)
}
```
Replace with:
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
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-sub-start-cont path=pkg/run/subagent.go group=s4 -->
Find:
```go
	if own.RunRT != nil && strings.TrimSpace(record.RunID) != "" {
		_ = own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning)
	}
```
Replace with:
```go
	if own.RunRT != nil && strings.TrimSpace(record.RunID) != "" {
		if statusErr := own.RunRT.SetStatus(ctx, record.RunID, state.RunStatusRunning); statusErr != nil {
			slog.ErrorContext(ctx, "set subagent run status", "run_id", record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)
		}
	}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-sub-open-cont path=pkg/run/subagent.go group=s4 -->
Find:
```go
	if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(prep.record.RunID) != "" {
		_ = fac.Owner.RunRT.SetStatus(hostCtx, prep.record.RunID, state.RunStatusRunning)
	}
```
Replace with:
```go
	if fac.Owner != nil && fac.Owner.RunRT != nil && strings.TrimSpace(prep.record.RunID) != "" {
		if statusErr := fac.Owner.RunRT.SetStatus(hostCtx, prep.record.RunID, state.RunStatusRunning); statusErr != nil {
			slog.ErrorContext(ctx, "set subagent run status", "run_id", prep.record.RunID, "status", string(state.RunStatusRunning), "err", statusErr)
		}
	}
```
<!-- END EDIT -->


**Verify（绿）**：期望退出码 `0` 并打印 `S4_GREEN_OK pass=5 race_pass=5 combined_pkg_run_pass=13 subagent_runrt_swallow=0 subagent_log_sites=4`。除本组 5 个测试普通与 `-race` 全 PASS 外，还把 `s1` + `s3` 共 **13 个** `pkg/run` 新测试放在同一次 `go test` 里跑并断言 `^--- PASS: ` 恰 13 个、0 失败（验证两组测试共享 helper 与 `slog.SetDefault` 捕获互不干扰）；并断言 `subagent.go` 中 `_ = .*RunRT\.` 从 4 变 **0**、`"set subagent run status"` 日志 **3** 条、`"clear subagent run wait"` 日志 **1** 条。失败触发 **STOP #5** 或 **STOP #6**。


```bash
# plan479: s4-green-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^Test(SyncGeneralSubagentRunStateLogsClearWaitFailure|SyncGeneralSubagentRunStateLogsSetStatusFailure|StartSubagentContinuationLogsRunningStatusFailure|OpenSubagentContinuationRunLogsRunningStatusFailure|SubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/run -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "5"
go test -tags fts5 ./pkg/run -run "$RE" -count=1 -v > "$VD/green.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/green.log" || true)" = "5"
test "$(grep -cE '^--- FAIL:' "$VD/green.log" || true)" = "0"
grep -q '^ok' "$VD/green.log"
go test -tags fts5 -race ./pkg/run -run "$RE" -count=1 -v > "$VD/race.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/race.log" || true)" = "5"
test "$(grep -cE '^--- FAIL:' "$VD/race.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/race.log" || true)" = "0"
grep -q '^ok' "$VD/race.log"
go test -tags fts5 ./pkg/run -run '^Test(SettleRunErrorLogsClearWaitFailure|SettleRunErrorLogsCancelledStatusFailure|SettleRunErrorLogsCancelRunningDescendantsFailure|SettleRunErrorLogsFailedStatusFailure|SettleRunErrorLogsFailRunningDescendantsFailure|FinishSupervisedRunLogsClearWaitFailure|FinishSupervisedRunLogsDoneStatusFailure|RunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal|SyncGeneralSubagentRunStateLogsClearWaitFailure|SyncGeneralSubagentRunStateLogsSetStatusFailure|StartSubagentContinuationLogsRunningStatusFailure|OpenSubagentContinuationRunLogsRunningStatusFailure|SubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)$' -count=1 -v > "$VD/all13.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/all13.log" || true)" = "13"
test "$(grep -cE '^--- FAIL:' "$VD/all13.log" || true)" = "0"
test "$(grep -cE '_ = .*RunRT\.' pkg/run/subagent.go || true)" = "0"
test "$(grep -cF 'slog.ErrorContext(ctx, "set subagent run status"' pkg/run/subagent.go || true)" = "3"
test "$(grep -cF 'slog.ErrorContext(ctx, "clear subagent run wait"' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF 'slog.Error(' pkg/run/subagent.go || true)" = "0"
test -z "$(gofmt -l pkg/run/subagent.go pkg/run/subagent_test.go pkg/run/supervisor.go pkg/run/supervisor_test.go)"
go vet -tags fts5 ./pkg/run > "$VD/vet.log" 2>&1
go test -tags fts5 ./pkg/architecture -run '^TestEngineLogsCarryContext$' -count=1 -v > "$VD/eng.log" 2>&1
grep -q '^--- PASS: TestEngineLogsCarryContext ' "$VD/eng.log"
echo "S4_GREEN_OK pass=5 race_pass=5 combined_pkg_run_pass=13 subagent_runrt_swallow=0 subagent_log_sites=4"
```

### Step 5 — 写 `pkg/gateway` `finishRun` 的红测试（group `s5`，必须先红）

按顺序应用下面 2 个 EDIT 块（`pkg/gateway/run_control_test.go`）：stdlib import 加 `"bytes"` 与 `"log/slog"`（`strings`、`sync`、`context`、`testing`、`state` 与 `require` 该文件已 import）；文件末尾追加互斥保护的 `gatewayRunWriteLogBuffer`、捕获函数和 2 个测试。测试复用同文件既有的 `newRunInputTestServer(t)`（`run_control_test.go:895`），在 `finishRun` 前先用 `s.runController().Track` 跟踪 run：调用后断言控制器里该 run 已被 `Finish` 移除（证明 `SetStatus` 失败后 `finishRun` 的后续释放与收尾照常跑完），且 DB 里行仍是 `running`（证明是注入故障挡住了 `UPDATE`，不是提前跳过或 0 行）。


<!-- BEGIN EDIT id=s5-gw-test-imports path=pkg/gateway/run_control_test.go group=s5 -->
Find:
```go
import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
```
Replace with:
```go
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s5-gw-test-body path=pkg/gateway/run_control_test.go group=s5 -->
Find:
```go
	require.Contains(t, delivered[0].Text, "Background process 9 exited", "the model's own copy is the note it read")
}
```
Replace with:
```go
	require.Contains(t, delivered[0].Text, "Background process 9 exited", "the model's own copy is the note it read")
}

type gatewayRunWriteLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *gatewayRunWriteLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *gatewayRunWriteLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *gatewayRunWriteLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func captureGatewayRunWriteLogs(t *testing.T) *gatewayRunWriteLogBuffer {
	t.Helper()
	buf := &gatewayRunWriteLogBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return buf
}

func TestFinishRunLogsStatusWriteFailure(t *testing.T) {
	ctx := context.Background()
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	_, err = s.RunRT.DB.ExecContext(ctx, "CREATE TRIGGER trg_plan479_gw_finish BEFORE UPDATE ON fb_runs WHEN OLD.id = '"+rr.ID+"' AND NEW.status = 'done' BEGIN SELECT RAISE(FAIL, 'injected gateway finish status failure'); END")
	require.NoError(t, err)
	if err := s.RunRT.SetStatus(ctx, rr.ID, state.RunStatusDone); err == nil || !strings.Contains(err.Error(), "injected gateway finish status failure") {
		t.Fatalf("positive control: trigger did not reject SetStatus, got %v", err)
	}
	gotBefore, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, gotBefore.Status)
	require.True(t, s.runController().Track(rr.ID, "sid", func() {}))

	logs := captureGatewayRunWriteLogs(t)
	logs.Reset()
	s.finishRun(ctx, "sid", rr.ID, state.RunStatusDone)

	_, tracked := s.runController().Get(rr.ID)
	require.False(t, tracked, "finishRun must still release and finish the run after a failed SetStatus")
	gotAfter, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusRunning, gotAfter.Status, "injected failure must have blocked the status UPDATE")
	out := logs.String()
	if !strings.Contains(out, "set run status") || !strings.Contains(out, "run_id="+rr.ID) || !strings.Contains(out, "session_id=sid") || !strings.Contains(out, "status=done") || !strings.Contains(out, "injected gateway finish status failure") || strings.Count(out, "level=ERROR") != 1 {
		t.Fatalf("finishRun swallowed SetStatus error without error log (want one set run status line):\n%s", out)
	}
}

func TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal(t *testing.T) {
	ctx := context.Background()
	s := newRunInputTestServer(t)
	rr, err := s.RunRT.CreateRun(ctx, "sid", "work")
	require.NoError(t, err)
	logs := captureGatewayRunWriteLogs(t)
	logs.Reset()

	s.finishRun(ctx, "sid", rr.ID, state.RunStatusDone)
	got, err := s.RunRT.GetRun(ctx, rr.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusDone, got.Status)
	if out := logs.String(); out != "" {
		t.Fatalf("successful finishRun SetStatus logged an error:\n%s", out)
	}

	rr2, err := s.RunRT.CreateRun(ctx, "sid", "second turn")
	require.NoError(t, err)
	require.NoError(t, s.RunRT.SetStatus(ctx, rr2.ID, state.RunStatusDone))
	logs.Reset()
	s.finishRun(ctx, "sid", rr2.ID, state.RunStatusCancelled)
	got2, err := s.RunRT.GetRun(ctx, rr2.ID)
	require.NoError(t, err)
	require.Equal(t, state.RunStatusDone, got2.Status, "run ends once: 0-row refusal leaves terminal status alone")
	if out := logs.String(); out != "" {
		t.Fatalf("already-terminal 0-row SetStatus refusal must not log an error:\n%s", out)
	}
}
```
<!-- END EDIT -->


**Verify（红）**：必须在 Step 6 改 `run_control.go` **之前**跑。期望退出码 `0` 并打印 `S5_RED_OK selected=2 red_fail=1 no_noise_pass=1 guard_pass=2`。块内断言 `-list` 选中 2 个、红跑 `rc=1` 且无 `build failed`/`panic:`/`DATA RACE`，唯一 FAIL 为 `TestFinishRunLogsStatusWriteFailure` 且 `finishRun swallowed SetStatus error without error log` 标记恰 1 次，`TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal` 在 BASE 上 `PASS`，既有 `TestHandleRunCancelLeavesARunningRunToItsDriver` 与 `TestHandleRunCancelFinishesARunParkedOnApproval` 两个测试仍 `PASS`。异常则触发 **STOP #4**。


```bash
# plan479: s5-red-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^TestFinishRun(LogsStatusWriteFailure|DoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/gateway -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "2"
rc=0
go test -tags fts5 ./pkg/gateway -run "$RE" -count=1 -v > "$VD/red.log" 2>&1 || rc=$?
test "$rc" = "1"
test "$(grep -c 'build failed' "$VD/red.log" || true)" = "0"
test "$(grep -c 'panic:' "$VD/red.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/red.log" || true)" = "0"
test "$(grep -cE '^--- FAIL: ' "$VD/red.log" || true)" = "1"
grep -q '^--- FAIL: TestFinishRunLogsStatusWriteFailure ' "$VD/red.log"
test "$(grep -cE '^--- PASS: ' "$VD/red.log" || true)" = "1"
grep -q '^--- PASS: TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal ' "$VD/red.log"
test "$(grep -c 'finishRun swallowed SetStatus error without error log' "$VD/red.log" || true)" = "1"
go test -tags fts5 ./pkg/gateway -run '^TestHandleRunCancel(LeavesARunningRunToItsDriver|FinishesARunParkedOnApproval)$' -count=1 -v > "$VD/guard.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/guard.log" || true)" = "2"
test "$(grep -cE '^--- FAIL:' "$VD/guard.log" || true)" = "0"
echo "S5_RED_OK selected=2 red_fail=1 no_noise_pass=1 guard_pass=2"
```

### Step 6 — 实现 `pkg/gateway/run_control.go` 的 `finishRun` 留痕（group `s6`）

只应用下面 **1 个** EDIT 块：替换 `finishRun` 开头的 `if s.RunRT != nil { ... }` 块。保留原注释前三行并补齐 `WHERE` 0 行返回 `nil` 的边界说明，把 `_ =` 改成 `if statusErr := ...; statusErr != nil { slog.ErrorContext(ctx, ...) }`。`finishRun` 其余部分（`Release`、`splitReleasedInputs`、`publishGatewayRunEvent`、`stampRunEnd`、`Finish`、`startReleasedPeerTurns` 及「The run's own lock is gone before the peer turns start」注释顺序）一行不动；`runDetachedTurn` 的 `:1716`/`:1729` 与 `parkDetachedRunOnApproval` 的 `:1893` 三行 `_ =` 绝对不动。


<!-- BEGIN EDIT id=s6-gw-finish path=pkg/gateway/run_control.go group=s6 -->
Find:
```go
	if s.RunRT != nil {
		// A run the executor already settled is refused by the status rule
		// (a run ends once); that refusal is the mechanism working, not an
		// error to report.
		_ = s.RunRT.SetStatus(ctx, runID, status)
	}
```
Replace with:
```go
	if s.RunRT != nil {
		// A run the executor already settled is refused by the status rule
		// (a run ends once); that refusal is the mechanism working, not an
		// error to report — the WHERE clause matches no row and the write
		// returns nil. A write that could not be made at all is different:
		// the row keeps saying the run is live, and the session refuses the
		// next turn until the abandoned-run reaper claims it.
		if statusErr := s.RunRT.SetStatus(ctx, runID, status); statusErr != nil {
			slog.ErrorContext(ctx, "set run status", "run_id", runID, "session_id", sessionID, "status", string(status), "err", statusErr)
		}
	}
```
<!-- END EDIT -->


**Verify（绿）**：期望退出码 `0` 并打印 `S6_GREEN_OK pass=2 race_pass=2 guard_pass=2 gw_runrt_remaining_out_of_scope=3`。断言 2 个新测试普通与 `-race` 全 PASS、2 个既有取消测试仍 PASS、`_ = s.RunRT.SetStatus` 为 0、全文件 `_ = s\.RunRT\.` 精确剩 **3** 且 3 行 Out of scope 原文各计 1、`that refusal is the mechanism working` 为 1、`gofmt` 与 `go vet -tags fts5 ./pkg/gateway` 干净。失败触发 **STOP #5**。


```bash
# plan479: s6-green-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

RE='^TestFinishRun(LogsStatusWriteFailure|DoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal)$'
go test -tags fts5 ./pkg/gateway -run "$RE" -list "$RE" > "$VD/list.out" 2>&1
test "$(grep -cE '^Test' "$VD/list.out" || true)" = "2"
go test -tags fts5 ./pkg/gateway -run "$RE" -count=1 -v > "$VD/green.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/green.log" || true)" = "2"
test "$(grep -cE '^--- FAIL:' "$VD/green.log" || true)" = "0"
grep -q '^ok' "$VD/green.log"
go test -tags fts5 -race ./pkg/gateway -run "$RE" -count=1 -v > "$VD/race.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/race.log" || true)" = "2"
test "$(grep -cE '^--- FAIL:' "$VD/race.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$VD/race.log" || true)" = "0"
grep -q '^ok' "$VD/race.log"
go test -tags fts5 ./pkg/gateway -run '^TestHandleRunCancel(LeavesARunningRunToItsDriver|FinishesARunParkedOnApproval)$' -count=1 -v > "$VD/guard.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/guard.log" || true)" = "2"
test "$(grep -cF '_ = s.RunRT.SetStatus' pkg/gateway/run_control.go || true)" = "0"
test "$(grep -cE '_ = s\.RunRT\.' pkg/gateway/run_control.go || true)" = "3"
test "$(grep -cF '_ = s.RunRT.CancelRunningDescendants(ctx, runID)' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF '_ = s.RunRT.FailRunningDescendants(ctx, runID)' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF '_ = s.RunRT.SetWaitingAction(ctx, runID, state.Wait{' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF 'that refusal is the mechanism working' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF 'slog.ErrorContext(ctx, "set run status"' pkg/gateway/run_control.go || true)" = "1"
test -z "$(gofmt -l pkg/gateway/run_control.go pkg/gateway/run_control_test.go)"
go vet -tags fts5 ./pkg/gateway > "$VD/vet.log" 2>&1
echo "S6_GREEN_OK pass=2 race_pass=2 guard_pass=2 gw_runrt_remaining_out_of_scope=3"
```

### Step 7 — 全套门禁（提交前全部跑绿）

先跑静态与架构守卫块（`gofmt` 精确检查 6 个范围内文件；`go vet -tags fts5 ./pkg/run ./pkg/gateway`；`pkg/architecture` **全包** `go test -tags fts5 ./pkg/architecture -count=1` 必须 `ok` 且 0 FAIL；再聚焦跑 `TestEngineLogsCarryContext`、`TestFanOutOnlyShrinks`、`TestImportsAreGroupedStdlibFirst`、`TestTestFilesCorrespondToProductionFiles` 四个守卫 `-v` 断言 4 个 `--- PASS`）。这里 `pkg/architecture` 要求**整包干净 `ok`**（`2be6d7c0` 基线实测全包 `ok`），不做「只比 FAIL 名单变没变」的宽松处理，也不跑任何 SQL/graph 快照生成脚本。


```bash
# plan479: step7-static-arch-gates
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

test -z "$(gofmt -l pkg/gateway/run_control.go pkg/gateway/run_control_test.go pkg/run/subagent.go pkg/run/subagent_test.go pkg/run/supervisor.go pkg/run/supervisor_test.go)"
go vet -tags fts5 ./pkg/run ./pkg/gateway > "$VD/vet.log" 2>&1
go test -tags fts5 ./pkg/architecture -count=1 > "$VD/arch.log" 2>&1
test "$(grep -cE '^ok' "$VD/arch.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$VD/arch.log" || true)" = "0"
go test -tags fts5 ./pkg/architecture -run '^(TestEngineLogsCarryContext|TestFanOutOnlyShrinks|TestImportsAreGroupedStdlibFirst|TestTestFilesCorrespondToProductionFiles)$' -count=1 -v > "$VD/guards.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/guards.log" || true)" = "4"
test "$(grep -cE '^--- FAIL:' "$VD/guards.log" || true)" = "0"
test -z "$(git status --porcelain -- pkg/architecture)"
echo "STATIC_ARCH_GATES_OK gofmt=clean vet=ok arch_full=ok arch_guards=4"
```


然后后台串行启动全量 `pkg/run` 与全量 `pkg/gateway`（只启动一次）：


```bash
# plan479: step7-full-start
set -eu
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
test -f "$BDIR/run-base.fails" && test -f "$BDIR/run-base.rc" && test -f "$BDIR/run-base.log" || { echo "STOP: Step 0 baseline files missing in $BDIR"; exit 1; }
test ! -e "$BDIR/after-suite.pid" || { echo "STOP: full after job already started; run step7-full-poll instead"; exit 1; }
cat > "$BDIR/after-suite.sh" <<'EOF'
ROOT=$1
BDIR=$2
cd "$ROOT" || exit 90
export PKG_CONFIG_PATH="$ROOT/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-after-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-after-gotmp.XXXXXX)
trap 'rm -rf "$GH" "$GT"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"
go test -tags fts5 ./pkg/run -count=1 -v > "$BDIR/run-after.log" 2>&1
rc=$?
echo "$rc" > "$BDIR/run-after.rc.tmp"
mv "$BDIR/run-after.rc.tmp" "$BDIR/run-after.rc"
go test -tags fts5 ./pkg/gateway -count=1 > "$BDIR/gw-after.log" 2>&1
rc=$?
echo "$rc" > "$BDIR/gw-after.rc.tmp"
mv "$BDIR/gw-after.rc.tmp" "$BDIR/gw-after.rc"
EOF
nohup /bin/sh "$BDIR/after-suite.sh" "$PWD" "$BDIR" </dev/null >"$BDIR/after-bg.out" 2>&1 &
echo $! > "$BDIR/after-suite.pid"
echo "FULL_AFTER_STARTED pid=$(cat "$BDIR/after-suite.pid") dir=$BDIR"
```


再跑全量结果轮询块（退出码 `2` 并输出 `POLL_PENDING` 时**原样重跑本块**直到打印 `FULL_AFTER_GATES_OK`）：


```bash
# plan479: step7-full-poll
set -eu
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
i=0
while { [ ! -f "$BDIR/run-after.rc" ] || [ ! -f "$BDIR/gw-after.rc" ]; } && [ "$i" -lt 30 ]; do
  sleep 5
  i=$((i + 1))
done
if [ ! -f "$BDIR/run-after.rc" ] || [ ! -f "$BDIR/gw-after.rc" ]; then
  echo "POLL_PENDING: full after suites still running; re-run this exact poll block"
  exit 2
fi
run_base_rc=$(cat "$BDIR/run-base.rc")
run_after_rc=$(cat "$BDIR/run-after.rc")
base_bf=$(grep -c 'build failed' "$BDIR/run-base.log" || true)
after_bf=$(grep -c 'build failed' "$BDIR/run-after.log" || true)
base_panic=$(grep -c 'panic:' "$BDIR/run-base.log" || true)
after_panic=$(grep -c 'panic:' "$BDIR/run-after.log" || true)
base_exit=$(grep -c 'exit status' "$BDIR/run-base.log" || true)
after_exit=$(grep -c 'exit status' "$BDIR/run-after.log" || true)
base_to=$(grep -c 'test timed out' "$BDIR/run-base.log" || true)
after_to=$(grep -c 'test timed out' "$BDIR/run-after.log" || true)
base_started=$(grep -cE '^=== RUN   [^/]+$' "$BDIR/run-base.log" || true)
after_started=$(grep -cE '^=== RUN   [^/]+$' "$BDIR/run-after.log" || true)
base_completed=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$BDIR/run-base.log" || true)
after_completed=$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$BDIR/run-after.log" || true)
base_fail_lines=$(grep -cE '^FAIL' "$BDIR/run-base.log" || true)
after_fail_lines=$(grep -cE '^FAIL' "$BDIR/run-after.log" || true)
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-base.log" | LC_ALL=C sort > "$BDIR/run-base.fails.re"
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-after.log" | LC_ALL=C sort > "$BDIR/run-after.fails.re"
base_no_summary=0
if [ "$run_base_rc" != "0" ] && [ "$base_fail_lines" = "0" ]; then base_no_summary=1; fi
after_no_summary=0
if [ "$run_after_rc" != "0" ] && [ "$after_fail_lines" = "0" ]; then after_no_summary=1; fi
if [ "$run_after_rc" != "$run_base_rc" ] || [ "$base_bf" != "0" ] || [ "$after_bf" != "0" ] || [ "$base_panic" != "0" ] || [ "$after_panic" != "0" ] || [ "$base_exit" != "0" ] || [ "$after_exit" != "0" ] || [ "$base_to" != "0" ] || [ "$after_to" != "0" ] || [ "$base_started" != "$base_completed" ] || [ "$after_started" != "$after_completed" ] || [ "$base_fail_lines" != "$after_fail_lines" ] || [ "$base_no_summary" != "0" ] || [ "$after_no_summary" != "0" ] || ! cmp -s "$BDIR/run-base.fails.re" "$BDIR/run-base.fails" || ! cmp -s "$BDIR/run-base.fails.re" "$BDIR/run-after.fails.re"; then
  echo "STOP: pkg/run after full run differs from Step 0 baseline or aborted (base_rc=$run_base_rc after_rc=$run_after_rc bf=$base_bf/$after_bf panic=$base_panic/$after_panic exit_status=$base_exit/$after_exit timeout=$base_to/$after_to started=$base_started/$after_started completed=$base_completed/$after_completed fail_lines=$base_fail_lines/$after_fail_lines)"
  diff -u "$BDIR/run-base.fails" "$BDIR/run-after.fails.re" || true
  exit 1
fi
mv "$BDIR/run-after.fails.re" "$BDIR/run-after.fails"
rm -f "$BDIR/run-base.fails.re"
gw_rc=$(cat "$BDIR/gw-after.rc")
gw_ok=$(grep -cE '^ok' "$BDIR/gw-after.log" || true)
gw_fail=$(grep -cE '^--- FAIL:' "$BDIR/gw-after.log" || true)
gw_race=$(grep -c 'DATA RACE' "$BDIR/gw-after.log" || true)
if [ "$gw_rc" != "0" ] || [ "$gw_ok" != "1" ] || [ "$gw_fail" != "0" ] || [ "$gw_race" != "0" ]; then
  echo "STOP: pkg/gateway full after run is not clean ok (rc=$gw_rc ok=$gw_ok fail=$gw_fail race=$gw_race); NO isolated retry allowed"
  exit 1
fi
run_nf=$(wc -l < "$BDIR/run-after.fails" | tr -d ' ')
echo "RUN_AFTER_SAME_SET_OK rc=$run_after_rc fails=$run_nf GW_AFTER_MODE=clean"
echo "FULL_AFTER_GATES_OK"
```


判据与红线：

- `pkg/run` 改动后全量结果必须与 Step 0 基线满足**严格 SAME-SET 且无进程级中止**：`run-after.rc` 等于 `run-base.rc`；两份日志的 `build failed`、`panic:`、`exit status`、`test timed out` 计数全部为 0；每份日志顶层 `^=== RUN   [^/]+$` 计数等于列首 `^--- (PASS|FAIL|SKIP): ` 计数（`os.Exit` 或测试中途崩溃会让完成数少于启动数，哪怕一个失败测试名都没新增）；两份日志 `^FAIL` 汇总行计数相等（非零 `rc` 时不得为 0）；从两份 `.log` **现场重算**的排序 `^--- FAIL: <测试名>` 名单彼此 `cmp -s` 相同且都与 Step 0 的 `run-base.fails` 相同（`run-after.fails` 只在全部通过后原子落盘）。任一不符触发 **STOP #7**，脚本会打印 `diff -u`；**禁止添加 retry 白名单、禁止隔离重跑几次挑一次全绿来掩盖差集**。
- `pkg/gateway` 改动后全量结果必须 **clean-only 严格 `ok`**（`rc=0`、`^ok` 恰 1、`^--- FAIL:` 为 0、`DATA RACE` 为 0；`rc=0` 本身排除 panic/非零退出中止）。任一不符触发 **STOP #8**，**禁止用隔离重跑（isolated recheck）兜底**——隔离重跑通过不能证明全套件无跨测试干扰。
- `$BDIR` 下两组基线与改动后日志、`.rc`、`.fails` 继续保留到 `done-cleanup`（`done-gates` 与 `done-cleanup` 都会从原始 `.log` **现场重算**并复查上述中止指标，绝不只信预存 `.fails`）。

### Step 8 — 一笔提交（所有门禁绿了之后只做这一次提交）

确认你遵守了顶部 trailer 规则（footer 若与 `qoqo/Kimi-K3.2-Flash@max` 不同，已同步替换本块 heredoc `Executed-by:` 值、本块下方 grep 字面量和 `done-scope` 的 grep 字面量三处；`kmodel` 永不出现）。然后执行：


```bash
# plan479: step8-commit
set -eu
got_pre=$(git status --porcelain | LC_ALL=C sort)
want_pre=$(printf '%s\n' \
  ' M pkg/gateway/run_control.go' \
  ' M pkg/gateway/run_control_test.go' \
  ' M pkg/run/subagent.go' \
  ' M pkg/run/subagent_test.go' \
  ' M pkg/run/supervisor.go' \
  ' M pkg/run/supervisor_test.go')
test "$got_pre" = "$want_pre" || { echo "STOP: pre-commit worktree changes are not exactly the 6 in-scope files"; printf '%s\n' "$got_pre"; exit 1; }
msg=$(mktemp /private/tmp/fb-479-msg.XXXXXX)
trap 'rm -f "$msg"' EXIT
cat > "$msg" <<'EOF'
fix(run): log run state write failures instead of swallowing them

Why: 12 run-state write sites across supervisor, subagent sync/continuation,
and gateway finishRun discarded RunRT errors with `_ =`, leaving stuck live
run rows and orphaned child runs with no log trace while runs still settle.

What: log each failed ClearWait, SetStatus, and descendant status write via
slog.ErrorContext with run_id and err (and status where written), keep the
return values and control flow unchanged, and add SQLite trigger-injected
failure tests plus no-noise guards for successful and 0-row writes.

Verification: focused pkg/run and pkg/gateway tests (plus -race) pass;
full pkg/gateway passes; full pkg/run failure set matches pre-edit baseline;
go vet, gofmt, and full pkg/architecture pass.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg"
git add pkg/run/supervisor.go pkg/run/supervisor_test.go pkg/run/subagent.go pkg/run/subagent_test.go pkg/gateway/run_control.go pkg/gateway/run_control_test.go
git commit -s -F "$msg"
body=$(git log -1 --format=%B HEAD)
test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1"
test "$(printf '%s\n' "$body" | grep -cF 'Signed-off-by: wubin1989 <328454505@qq.com>' || true)" = "1"
test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1"
test "$(printf '%s\n' "$body" | grep -cF 'Executed-by: qoqo/Kimi-K3.2-Flash@max' || true)" = "1"
test "$(printf '%s\n' "$body" | grep -cF 'kmodel' || true)" = "0"
echo "COMMIT_OK sha=$(git rev-parse HEAD)"
```


期望末尾打印 `COMMIT_OK sha=<40位hex>`，退出码 `0`。若未打印或报错，触发 **STOP #13**（不要 amend 或强行修补历史，停下报告）。

## Test plan

| 测试函数 | 文件 | 类型 | 核心断言 |
|---|---|---|---|
| `TestSettleRunErrorLogsClearWaitFailure` | `pkg/run/supervisor_test.go` | 红→绿 | `ClearWait` 触发器拒绝时报 `"clear run wait"`、`run_id`、注入错误且 `level=ERROR` 恰 1 行；仍返回 run 原错误、行仍落 `failed` |
| `TestSettleRunErrorLogsCancelledStatusFailure` | `pkg/run/supervisor_test.go` | 红→绿 | 取消分支 `SetStatus(cancelled)` 失败记 1 行 `status=cancelled`；`CancelRunningDescendants` 仍把子 run 置 `cancelled`；返回值仍 `context.Canceled` |
| `TestSettleRunErrorLogsCancelRunningDescendantsFailure` | `pkg/run/supervisor_test.go` | 红→绿 | `CancelRunningDescendants` 失败记 `"cancel running descendants"` 1 行；主 run 仍置 `cancelled`、子行仍 `running` |
| `TestSettleRunErrorLogsFailedStatusFailure` | `pkg/run/supervisor_test.go` | 红→绿 | `SetStatus(failed)` 失败记 `"set run status"` + `status=failed` 1 行；子 run 仍落 `failed`；返回 run 自己的 `err` |
| `TestSettleRunErrorLogsFailRunningDescendantsFailure` | `pkg/run/supervisor_test.go` | 红→绿 | `FailRunningDescendants` 失败记 `"fail running descendants"` 1 行；主 run 仍落 `failed`、子行仍 `running` |
| `TestFinishSupervisedRunLogsClearWaitFailure` | `pkg/run/supervisor_test.go` | 红→绿 | 成功尾部 `ClearWait` 失败记 1 行；函数仍返回 `nil` error、行仍落 `done` |
| `TestFinishSupervisedRunLogsDoneStatusFailure` | `pkg/run/supervisor_test.go` | 红→绿 | 成功尾部 `SetStatus(done)` 失败记 `status=done` 1 行；函数仍返回 `nil`、wait 行已被 `ClearWait` 删掉 |
| `TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal` | `pkg/run/supervisor_test.go` | 双绿无噪声守卫 | 健康 failed/cancelled 收尾、已 `done` 行上的重复收尾（0 行 `nil`）全部零日志；行状态符合 run-ends-once |
| `TestSyncGeneralSubagentRunStateLogsClearWaitFailure` | `pkg/run/subagent_test.go` | 红→绿 | 存在真实 wait 行时 `ClearWait` 失败记 `"clear subagent run wait"` 1 行；后续 `SetStatus` 仍执行落 `done`，失败 delete 未删 wait 行 |
| `TestSyncGeneralSubagentRunStateLogsSetStatusFailure` | `pkg/run/subagent_test.go` | 红→绿 | `SetStatus` 失败记 `"set subagent run status"` + `status=done` 1 行；前置 `ClearWait` 已删 wait 行（证明走到尾部且未提前返回） |
| `TestStartSubagentContinuationLogsRunningStatusFailure` | `pkg/run/subagent_test.go` | 红→绿 | `startSubagentContinuation` 的 `SetStatus(running)` 失败记 `status=running` 1 行；尾部 `syncGeneralSubagentRunState` 仍把行结算为 `failed` |
| `TestOpenSubagentContinuationRunLogsRunningStatusFailure` | `pkg/run/subagent_test.go` | 红→绿 | `openSubagentContinuationRun` 的 `SetStatus(running)` 失败记 `status=running` 与专属注入错误 1 行；行保持 `waiting_action`（覆盖与手动续跑/后台续跑共用站点） |
| `TestSubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal` | `pkg/run/subagent_test.go` | 双绿无噪声守卫 | 4 个子 agent 站点在成功写入或已终态 0 行拒绝下全部零日志 |
| `TestFinishRunLogsStatusWriteFailure` | `pkg/gateway/run_control_test.go` | 红→绿 | `finishRun` 的 `SetStatus` 失败记含 `run_id`/`session_id`/`status=done`/注入错误的 1 行；`runController().Finish` 仍执行（控制器不再持有该 run） |
| `TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal` | `pkg/gateway/run_control_test.go` | 双绿无噪声守卫 | 成功写与已 `done` 0 行拒绝均零日志，且已 `done` 状态不被后续 `cancelled` 覆盖（run ends once） |

既有回归守卫（均在对应 Verify 或全量门禁里实际执行）：

- `pkg/run`：`TestRunReturnsTheSessionBusyRefusalAsItIs`（`supervisor_test.go`）、`TestSubagentToolsRejectWhenCoordinatedExecutionCapacityZero`（`subagent_test.go`），以及改动前后全量 `./pkg/run` 严格 SAME-SET（新测试在全量中也全绿，且基线环境失败名单不增不减）。
- `pkg/gateway`：`TestHandleRunCancelLeavesARunningRunToItsDriver`、`TestHandleRunCancelFinishesARunParkedOnApproval`，以及全量 `./pkg/gateway` 严格 clean-only `ok`（覆盖 `finishRun` 队列释放/对等 turn/锁顺序全套既有用例）。
- `pkg/architecture`：全包 `ok`，外加聚焦 `TestEngineLogsCarryContext`、`TestFanOutOnlyShrinks`、`TestImportsAreGroupedStdlibFirst`、`TestTestFilesCorrespondToProductionFiles` 显式 PASS。`TestSQLiteStatementsUnchanged` 由全包 `ok` 覆盖，`pkg/architecture` 与 `pkg/state` 的 git diff 为 0。

## Done criteria

以下三个块在 Step 8 提交完成后按 **`done-gates` → `done-scope` → `done-cleanup`** 顺序执行（都在 worktree 根目录跑）。

执行前最后核对顶部「Trailer 与 `BASE` 字面量替换规则」：`done-scope` 里 `BASE=` 默认是 `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`；若你 Drift 块记录的 `START_BASE` 不是它，只把 `done-scope` 第一处 `BASE=` 的 40 位 hex 字面量换成你的 `START_BASE`。若你改过 footer，确认 `done-scope` 里的 `Executed-by` grep 字面量与你提交实际写入的值一致（且不含 `kmodel`）。

- [ ] `done-gates` 退出码 0 并打印 `DONE_GATES_OK ...`：静态锚计数全对（12 处全部留痕、`subagent.go` 零 `RunRT` `_ =`、`supervisor.go` 零 `o.RunRT` `_ =`、`run_control.go` 恰好剩 3 行 Out of scope `_ =` 且 `finishRun` 判断注释保留）；`HEAD~1 HEAD` 生产 diff 中删除的 `RunRT` `_ =` 行恰 12 行、新增 `_ =` 行 0、改动 `return` 行 0、新增 `func` 0、新增定时器/`time.Sleep` 0；15 个新测试函数名各存在 1 次；`pkg/run` 13 个新测试普通与 `-race` 全 PASS（各 13 PASS、0 FAIL、0 `DATA RACE`），`pkg/gateway` 2 个新测试普通与 `-race` 全 PASS（各 2 PASS、0 `DATA RACE`）；`gofmt -l` 6 文件空、`go vet` rc=0、`pkg/architecture` 全包 `ok` 且聚焦 `TestEngineLogsCarryContext` PASS；Step 0/Step 7 保留的 `pkg/run` SAME-SET（从 `.log` 现场重算且与 `.fails` 一致、两份日志无 `build failed`/`panic:`/`exit status`/`test timed out`、顶层启动数==完成数、`^FAIL` 行数相等）与 `pkg/gateway` clean 日志复核通过。
- [ ] `done-scope` 退出码 0 并打印 `DONE_SCOPE_OK`：`BASE` 是合法 40 位小写 hex 且是 `HEAD` 祖先；`git rev-list --count "$BASE..HEAD"` 恰为 `1`；`git diff --name-only "$BASE" HEAD | LC_ALL=C sort` 与 6 个范围内文件排序列表完全相等；`git status --porcelain` 完全为空（含零 untracked）；`plans/`、`pkg/architecture`、`pkg/state` 零提交 diff；该提交通过 `scripts/check-commit-message.sh`，`Signed-off-by` 总计 1 且 `Signed-off-by: wubin1989 <328454505@qq.com>` 计 1，`Executed-by` 总计 1 且字面量值计 1，`kmodel` 计 0。
- [ ] `done-cleanup` 退出码 0 并打印 `DONE_CLEANUP_OK`：在从 `$BDIR` 原始 `.log` 现场重算并再次确认基线与改动后 SAME-SET 一致（且与预存 `.fails` 一致）、rc 一致、两份日志零崩溃/超时/构建失败标记且顶层启动数==完成数、`^FAIL` 行数相等、工作区完全干净后才删除 `/private/tmp/fb479-<worktree目录名>` 并断言目录已不存在。`plans/README.md` 不在你的 Done 修改项里（advisor 专属维护）。


```bash
# plan479: done-gates
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export GOPROXY=off
GH=$(mktemp -d /private/tmp/fb479-home.XXXXXX)
GT=$(mktemp -d /private/tmp/fb479-gotmp.XXXXXX)
VD=$(mktemp -d /private/tmp/fb479-vfy.XXXXXX)
trap 'rm -rf "$GH" "$GT" "$VD"' EXIT
export FOREBRAIN_HOME="$GH"
export GOTMPDIR="$GT"

test "$(grep -cF '_ = o.RunRT.' pkg/run/supervisor.go || true)" = "0"
test "$(grep -cE '_ = .*RunRT\.' pkg/run/subagent.go || true)" = "0"
test "$(grep -cF '_ = s.RunRT.SetStatus' pkg/gateway/run_control.go || true)" = "0"
test "$(grep -cE '_ = s\.RunRT\.' pkg/gateway/run_control.go || true)" = "3"
test "$(grep -cF 'slog.ErrorContext(runCtx, ' pkg/run/supervisor.go || true)" = "7"
test "$(grep -cF 'slog.ErrorContext(ctx, "set subagent run status"' pkg/run/subagent.go || true)" = "3"
test "$(grep -cF 'slog.ErrorContext(ctx, "clear subagent run wait"' pkg/run/subagent.go || true)" = "1"
test "$(grep -cF 'slog.ErrorContext(ctx, "set run status"' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF 'that refusal is the mechanism working' pkg/gateway/run_control.go || true)" = "1"
test "$(grep -cF '_ = rt.SetRunUsage' pkg/run/supervisor.go || true)" = "2"
git diff HEAD~1 HEAD -- pkg/gateway/run_control.go pkg/run/subagent.go pkg/run/supervisor.go > "$VD/prod.diff"
test "$(grep -cE '^-.*_ = .*RunRT\.' "$VD/prod.diff" || true)" = "12"
test "$(grep -cE '^\+.*_ = ' "$VD/prod.diff" || true)" = "0"
test "$(grep -cE '^[+-][[:space:]]*return([[:space:]]|$)' "$VD/prod.diff" || true)" = "0"
test "$(grep -cE '^func (TestSettleRunErrorLogsClearWaitFailure|TestSettleRunErrorLogsCancelledStatusFailure|TestSettleRunErrorLogsCancelRunningDescendantsFailure|TestSettleRunErrorLogsFailedStatusFailure|TestSettleRunErrorLogsFailRunningDescendantsFailure|TestFinishSupervisedRunLogsClearWaitFailure|TestFinishSupervisedRunLogsDoneStatusFailure|TestRunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal)' pkg/run/supervisor_test.go || true)" = "8"
test "$(grep -cE '^func (TestSyncGeneralSubagentRunStateLogsClearWaitFailure|TestSyncGeneralSubagentRunStateLogsSetStatusFailure|TestStartSubagentContinuationLogsRunningStatusFailure|TestOpenSubagentContinuationRunLogsRunningStatusFailure|TestSubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)' pkg/run/subagent_test.go || true)" = "5"
test "$(grep -cE '^func (TestFinishRunLogsStatusWriteFailure|TestFinishRunDoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal)' pkg/gateway/run_control_test.go || true)" = "2"
test "$(grep -cE '^\+func ' "$VD/prod.diff" || true)" = "0"
test "$(grep -cE '^\+.*(time\.After|time\.NewTimer|time\.NewTicker|time\.Sleep)' "$VD/prod.diff" || true)" = "0"
go test -tags fts5 ./pkg/run -run '^Test(SettleRunErrorLogsClearWaitFailure|SettleRunErrorLogsCancelledStatusFailure|SettleRunErrorLogsCancelRunningDescendantsFailure|SettleRunErrorLogsFailedStatusFailure|SettleRunErrorLogsFailRunningDescendantsFailure|FinishSupervisedRunLogsClearWaitFailure|FinishSupervisedRunLogsDoneStatusFailure|RunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal|SyncGeneralSubagentRunStateLogsClearWaitFailure|SyncGeneralSubagentRunStateLogsSetStatusFailure|StartSubagentContinuationLogsRunningStatusFailure|OpenSubagentContinuationRunLogsRunningStatusFailure|SubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)$' -count=1 -v > "$VD/run13.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/run13.log" || true)" = "13"
test "$(grep -cE '^--- FAIL:' "$VD/run13.log" || true)" = "0"
go test -tags fts5 -race ./pkg/run -run '^Test(SettleRunErrorLogsClearWaitFailure|SettleRunErrorLogsCancelledStatusFailure|SettleRunErrorLogsCancelRunningDescendantsFailure|SettleRunErrorLogsFailedStatusFailure|SettleRunErrorLogsFailRunningDescendantsFailure|FinishSupervisedRunLogsClearWaitFailure|FinishSupervisedRunLogsDoneStatusFailure|RunStateWritesDoNotLogWhenWritesSucceedOrAlreadyTerminal|SyncGeneralSubagentRunStateLogsClearWaitFailure|SyncGeneralSubagentRunStateLogsSetStatusFailure|StartSubagentContinuationLogsRunningStatusFailure|OpenSubagentContinuationRunLogsRunningStatusFailure|SubagentRunStateWritesDoNotLogWhenSucceedOrAlreadyTerminal)$' -count=1 -v > "$VD/run13race.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/run13race.log" || true)" = "13"
test "$(grep -c 'DATA RACE' "$VD/run13race.log" || true)" = "0"
go test -tags fts5 ./pkg/gateway -run '^TestFinishRun(LogsStatusWriteFailure|DoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal)$' -count=1 -v > "$VD/gw2.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/gw2.log" || true)" = "2"
test "$(grep -cE '^--- FAIL:' "$VD/gw2.log" || true)" = "0"
go test -tags fts5 -race ./pkg/gateway -run '^TestFinishRun(LogsStatusWriteFailure|DoesNotLogWhenStatusWriteSucceedsOrAlreadyTerminal)$' -count=1 -v > "$VD/gw2race.log" 2>&1
test "$(grep -cE '^--- PASS: ' "$VD/gw2race.log" || true)" = "2"
test "$(grep -c 'DATA RACE' "$VD/gw2race.log" || true)" = "0"
test -z "$(gofmt -l pkg/gateway/run_control.go pkg/gateway/run_control_test.go pkg/run/subagent.go pkg/run/subagent_test.go pkg/run/supervisor.go pkg/run/supervisor_test.go)"
go vet -tags fts5 ./pkg/run ./pkg/gateway > "$VD/vet.log" 2>&1
go test -tags fts5 ./pkg/architecture -count=1 > "$VD/arch.log" 2>&1
test "$(grep -cE '^ok' "$VD/arch.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$VD/arch.log" || true)" = "0"
go test -tags fts5 ./pkg/architecture -run '^TestEngineLogsCarryContext$' -count=1 -v > "$VD/eng.log" 2>&1
grep -q '^--- PASS: TestEngineLogsCarryContext ' "$VD/eng.log"
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
test -f "$BDIR/run-after.log" && test -f "$BDIR/run-base.log" && test -f "$BDIR/run-after.fails" && test -f "$BDIR/run-base.fails" || { echo "STOP: retained Step 0/Step 7 baseline files missing; do not delete them before done-cleanup"; exit 1; }
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-base.log" | LC_ALL=C sort > "$VD/base.fails.re"
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-after.log" | LC_ALL=C sort > "$VD/after.fails.re"
cmp -s "$VD/base.fails.re" "$VD/after.fails.re" || { echo "STOP: recomputed full pkg/run SAME-SET mismatch"; exit 1; }
{ cmp -s "$VD/base.fails.re" "$BDIR/run-base.fails" && cmp -s "$VD/after.fails.re" "$BDIR/run-after.fails"; } || { echo "STOP: stored .fails differ from .log recomputation"; exit 1; }
run_base_rc=$(cat "$BDIR/run-base.rc")
test "$(cat "$BDIR/run-after.rc")" = "$run_base_rc" || { echo "STOP: retained rc files differ"; exit 1; }
for f in "$BDIR/run-base.log" "$BDIR/run-after.log"; do
  test "$(grep -c 'build failed' "$f" || true)" = "0" || { echo "STOP: build failed marker in $f"; exit 1; }
  test "$(grep -c 'panic:' "$f" || true)" = "0" || { echo "STOP: panic marker in $f"; exit 1; }
  test "$(grep -c 'exit status' "$f" || true)" = "0" || { echo "STOP: exit status marker in $f"; exit 1; }
  test "$(grep -c 'test timed out' "$f" || true)" = "0" || { echo "STOP: test timed out marker in $f"; exit 1; }
  test "$(grep -cE '^=== RUN   [^/]+$' "$f" || true)" = "$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$f" || true)" || { echo "STOP: started != completed top-level tests in $f (aborted run?)"; exit 1; }
  test "$(grep -cE '^FAIL' "$f" || true)" = "$(grep -cE '^FAIL' "$BDIR/run-base.log" || true)" || { echo "STOP: ^FAIL summary line count differs in $f"; exit 1; }
  if [ "$run_base_rc" != "0" ]; then
    test "$(grep -cE '^FAIL' "$f" || true)" != "0" || { echo "STOP: nonzero rc without ^FAIL summary in $f"; exit 1; }
  fi
done
gw_after_rc=$(cat "$BDIR/gw-after.rc")
test "$gw_after_rc" = "0"
test "$(grep -cE '^ok' "$BDIR/gw-after.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$BDIR/gw-after.log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$BDIR/gw-after.log" || true)" = "0"
echo "DONE_GATES_OK new_run_tests=13 new_gw_tests=2 race=clean vet=ok gofmt=clean arch_full=ok full_same_set=ok"
```

```bash
# plan479: done-scope
set -eu
BASE=2be6d7c0db1226537f21f7fd8b8f8cfd22f92536
case "$BASE" in *[!0123456789abcdef]*|"") echo "STOP: BASE must be 40 lowercase hex chars"; exit 1;; esac
test "${#BASE}" = "40"
git merge-base --is-ancestor "$BASE" HEAD || { echo "STOP: BASE is not an ancestor of HEAD"; exit 1; }
test "$(git rev-list --count "$BASE..HEAD")" = "1" || { echo "STOP: expected exactly 1 commit since BASE"; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
want=$(printf '%s\n' \
  pkg/gateway/run_control.go \
  pkg/gateway/run_control_test.go \
  pkg/run/subagent.go \
  pkg/run/subagent_test.go \
  pkg/run/supervisor.go \
  pkg/run/supervisor_test.go \
  | LC_ALL=C sort)
test "$got" = "$want" || { echo "STOP: committed file set mismatch"; printf 'got:\n%s\nwant:\n%s\n' "$got" "$want"; exit 1; }
test -z "$(git status --porcelain)" || { echo "STOP: worktree not completely clean"; git status --porcelain; exit 1; }
git diff --quiet "$BASE" HEAD -- plans/ pkg/architecture pkg/state || { echo "STOP: plans/, pkg/architecture or pkg/state changed"; exit 1; }
tmpmsg=$(mktemp /private/tmp/fb479-cmsg.XXXXXX)
trap 'rm -f "$tmpmsg"' EXIT
for c in $(git rev-list "$BASE..HEAD"); do
  git log -1 --format=%B "$c" > "$tmpmsg"
  scripts/check-commit-message.sh "$tmpmsg"
  body=$(cat "$tmpmsg")
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1"
  test "$(printf '%s\n' "$body" | grep -cF 'Signed-off-by: wubin1989 <328454505@qq.com>' || true)" = "1"
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1"
  test "$(printf '%s\n' "$body" | grep -cF 'Executed-by: qoqo/Kimi-K3.2-Flash@max' || true)" = "1"
  test "$(printf '%s\n' "$body" | grep -cF 'kmodel' || true)" = "0"
done
echo "DONE_SCOPE_OK"
```

```bash
# plan479: done-cleanup
set -eu
TAG=$(basename "$PWD" | tr -cd 'A-Za-z0-9._-')
BDIR="/private/tmp/fb479-${TAG}"
test -d "$BDIR" || { echo "DONE_CLEANUP_OK already_absent=1"; exit 0; }
VD=$(mktemp -d /private/tmp/fb479-cleanchk.XXXXXX)
trap 'rm -rf "$VD"' EXIT
test -f "$BDIR/run-base.fails" && test -f "$BDIR/run-after.fails" && test -f "$BDIR/run-base.log" && test -f "$BDIR/run-after.log" || { echo "STOP: baseline files/logs missing; refusing cleanup"; exit 1; }
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-base.log" | LC_ALL=C sort > "$VD/base.fails"
sed -n 's/^--- FAIL: \([^ ]*\).*/\1/p' "$BDIR/run-after.log" | LC_ALL=C sort > "$VD/after.fails"
cmp -s "$VD/base.fails" "$VD/after.fails" || { echo "STOP: recomputed SAME-SET files differ; refusing cleanup"; exit 1; }
{ cmp -s "$VD/base.fails" "$BDIR/run-base.fails" && cmp -s "$VD/after.fails" "$BDIR/run-after.fails"; } || { echo "STOP: stored .fails differ from .log recomputation; refusing cleanup"; exit 1; }
run_base_rc=$(cat "$BDIR/run-base.rc")
test "$(cat "$BDIR/run-after.rc")" = "$run_base_rc" || { echo "STOP: rc files differ; refusing cleanup"; exit 1; }
for f in "$BDIR/run-base.log" "$BDIR/run-after.log"; do
  test "$(grep -c 'build failed' "$f" || true)" = "0" && test "$(grep -c 'panic:' "$f" || true)" = "0" && test "$(grep -c 'exit status' "$f" || true)" = "0" && test "$(grep -c 'test timed out' "$f" || true)" = "0" || { echo "STOP: build-fail/crash/timeout marker in $f; refusing cleanup"; exit 1; }
  test "$(grep -cE '^=== RUN   [^/]+$' "$f" || true)" = "$(grep -cE '^--- (PASS|FAIL|SKIP): ' "$f" || true)" || { echo "STOP: started != completed top-level tests in $f; refusing cleanup"; exit 1; }
  test "$(grep -cE '^FAIL' "$f" || true)" = "$(grep -cE '^FAIL' "$BDIR/run-base.log" || true)" || { echo "STOP: ^FAIL summary line count differs in $f; refusing cleanup"; exit 1; }
  if [ "$run_base_rc" != "0" ]; then
    test "$(grep -cE '^FAIL' "$f" || true)" != "0" || { echo "STOP: nonzero rc without ^FAIL summary in $f; refusing cleanup"; exit 1; }
  fi
done
test -z "$(git status --porcelain)" || { echo "STOP: worktree dirty; refusing cleanup"; exit 1; }
rm -rf "$BDIR"
test ! -e "$BDIR"
echo "DONE_CLEANUP_OK"
```


## STOP conditions

出现以下任一情况立即停止并报告证据（日志路径、失败测试名、命令输出），不要自行变通或扩大范围：

1. **Drift 不通过**：`git merge-base --is-ancestor 2be6d7c0db1226537f21f7fd8b8f8cfd22f92536 HEAD` 失败（476 未在起点里）、6 个范围内文件相对 `2be6d7c0` 的 `git diff` 非空、工作区范围内文件有未提交改动，或任一 `_ =` 内容锚/日志字面量前置计数不符。
2. **基线不干净或不可比**：Step 0 里 `pkg/gateway` 基线不是 `mode=clean`（非 0 rc / 非 1 个 `ok` / 有 `--- FAIL` / 有 `DATA RACE`），或 `pkg/run` 基线出现 `build failed`、`panic:`、`exit status`、`test timed out`、顶层 `^=== RUN` 数与列首完成 verdict 数不等、非零 rc 却无 `^FAIL` 汇总行（进程级中止）。报告基线日志，不要用隔离重跑去把基线「刷绿」。
3. **EDIT 块锚点不唯一**：任何一块按顺序应用时 `Find` 在目标文件中的 `strings.Count` 不等于 1（包括为 0 或大于 1）。不要模糊匹配、不要手工改写 `Find` 硬套。
4. **红测试没有按预期变红**：`s1`/`s3`/`s5` 红块内 `go test` 的 `rc` 不是 `1`，或出现 `build failed`、`panic:`、`DATA RACE`，或失败测试名单与预期集合不一致，或无噪声守卫测试在 BASE 上就 FAIL，或日志缺失标记计数不等于 7/4/1。禁止用 `git stash`、注释源码或提前应用下一组 EDIT 块来伪造红态。
5. **绿测试失败**：`s2`/`s4`/`s6` 绿块或 `done-gates` 中任一聚焦测试失败、`-race` 报 `DATA RACE`、或静态计数（含 `_ =` 剩余数、日志条数、`return` 零改动、`func` 零新增）不符。确认 EDIT 块都按序落在正确位置后仍失败则 STOP；绝不去改范围外测试或放宽断言凑绿。
6. **架构守卫或 vet/gofmt 变红**：`pkg/architecture` 全包非 `ok`（包括 `TestEngineLogsCarryContext`、`TestFanOutOnlyShrinks`、`TestImportsAreGroupedStdlibFirst`、`TestTestFilesCorrespondToProductionFiles` 或 `TestSQLiteStatementsUnchanged` 任一失败），或 `go vet` 非 0、`gofmt -l` 有输出且问题文件在范围内改动中。
7. **全量 `pkg/run` 严格 SAME-SET 不一致或进程中止**：Step 7 `step7-full-poll` 报 `run-after` 与 `run-base` 的 `rc` 不等、任一 `build failed`/`panic:`/`exit status`/`test timed out` 非 0、任一日志顶层启动测试数不等于完成 verdict 数、`^FAIL` 汇总行计数不等（或非零 rc 无 `^FAIL`），或从 `.log` 重算的排序 `^--- FAIL:` 测试名集合有 `diff`（例如多出基线没有的失败、偶发测试在改动后才红、或测试二进制被后台 goroutine panic/`os.Exit` 提前终止）。把两份名单和 diff 原样报告；**不要**加 retry 白名单，也不要靠重复重跑挑一次名单相同来掩盖。
8. **全量 `pkg/gateway` 非 clean `ok`**：Step 7 或 `done-gates` 发现 `pkg/gateway` `rc != 0`、`^ok` 计数不为 1、出现 `^--- FAIL:` 或出现 `DATA RACE`。报告失败测试名与日志上下文；**严禁用隔离重跑（isolated recheck）兜底**宣称通过。
9. **被要求改变控制流或加重试/新生产结构**：发现若想达标就必须把 DB 写入错误 `return` 给调用方、改变 `settleRunError`/`finishSupervisedRun`/`finishRun` 返回值或 `finishRun` 内部顺序、加退避重试/定时器/补偿 goroutine、抽生产 helper/接口或把 `RunRT` 从 `*state.RunStore` 改成接口。这些都违背 owner 契约，STOP 并说明原因。
10. **想动 Out of scope 行或文件**：想顺手给 `run_control.go` 的 `CancelRunningDescendants`/`FailRunningDescendants`/`SetWaitingAction` 那 3 行 `_ =`（或 `AppendMessageSequenceForRun`）、`SetRunUsage`（`rt.SetRunUsage`）、`GetWaitForRun`/`Actions` 加日志，或改动 `pkg/state/runrt.go`、`pkg/run/runner.go`、`pkg/tool/**`、`plans/**`、`pkg/architecture/**`、`third_party/silk`。相邻项已写进 Scope 与 Maintenance，交给 advisor 另立后续。
11. **发现前提与存储层事实矛盾**：例如 `SetStatus` 对已终态 run 实际返回了非 nil 哨兵错误而非 0 行 `nil`，导致路径出现你判断为良性的非 nil 错误——不要自行给日志加 `errors.Is` 分级或加 `RowsAffected` 判断，STOP 报告实测证据。
12. **想「修正」写入用的 `bg` context**：把 `settleRunError`、`finishSupervisedRun`、`syncGeneralSubagentRunState` 里写库的 `bg` 改成 `runCtx`/`ctx` 会让已取消 run 的收尾写入立刻失败。写入 ctx 必须保持原样，只有日志走 `ErrorContext`。若你认为非改不可，STOP 报告。
13. **提交步失败**：`step8-commit` 的 pre-commit 工作区检查不是精确 6 个修改文件、`scripts/check-commit-message.sh` 返回非 0、`Signed-off-by` 或 `Executed-by` 计数不等于预期、或检测到 `kmodel`。不要 `git commit --amend`、不要绕过 hook，STOP 并附上 `git status --porcelain` 与 `git log -1 --format=%B` 输出。
14. **Done 三块任一未通过**：`done-gates`、`done-scope` 或 `done-cleanup` 未打印各自的 `*_OK` 标记（包括 `BASE` 格式/祖先/commit 数校验失败、提交文件集不符、`git status --porcelain` 非空、`$BDIR` 保留文件缺失、或 `done-gates`/`done-cleanup` 从 `.log` 现场重算发现 SAME-SET 不一致、`.fails` 与 `.log` 不符、rc 不一致、存在崩溃/超时/构建失败标记、启动数≠完成数或 `^FAIL` 行数不等而拒绝通过/拒绝清理）。报告完整命令输出；绝不手工删除 `/private/tmp/fb479-*` 来绕过校验。

## Maintenance notes

- **以后改这些收尾函数时，别碰写入用的 `bg`**：`settleRunError`、`finishSupervisedRun`、`syncGeneralSubagentRunState` 用 `context.Background()`（局部变量名 `bg`）写库是为了在 `runCtx` 已取消时仍能把终态落库。本计划里日志用 `runCtx`/`ctx` 是为了让 slog 记录带上调用方的会话/run 上下文属性并满足 `TestEngineLogsCarryContext`；把写库也改成 `runCtx` 会引入真实的收尾回归。
- **如果存储层将来改了「已终结拒绝」的表达方式**：当前契约是 `WHERE` 谓词匹配 0 行、`err == nil`（`RunStore.SetStatus` 注释明确写「a transition the rule refuses simply changes nothing」）。若未来改成返回哨兵 error，届时应审查的是「哪些错误属于机制正常拒绝」，而不是在本计划日志上加 `RowsAffected` 判断。
- **后续明确延后的相邻项**（均未在本计划改动，留给 advisor/owner 排期）：
  - `run_control.go` `runDetachedTurn` 的 `CancelRunningDescendants` / `FailRunningDescendants` 吞错：与 `supervisor.go` 已修的 descendants 写入同属「子 run 状态写失败留孤儿行且无日志」缺陷族，建议优先立一个聚焦 detached turn 收尾的小计划（连 `AppendMessageSequenceForRun`/`SetWaitingAction` 挂起链是否纳入一起评审）。
  - `syncGeneralSubagentRunState` 里 `GetWaitForRun` 与 `Actions.Cancel`/`Actions.Get` 的错误忽略、`persistRunUsage`/`PersistRunUsageFromError` 的用量写失败忽略：语义分别是读与有意降级链、用量统计，需在各自契约下单独判断，不混进 run 状态写入日志。
- **Review 这份改动时重点看**：
  - `settleRunError` 形参仍叫 `err`，新代码里 5 个 `if` 的初始化变量是 `clearErr`/`statusErr`/`cancelDescErr`/`failDescErr`，没有任何 `err` 遮蔽；`settleRunError` 仍 `return err`，`finishSupervisedRun` 仍 `return res, pre, nil`。
  - `pkg/run` 的 11 处新日志全部是 `slog.ErrorContext`（无一处裸 `slog.Error`），`supervisor.go` 只多了 stdlib `log/slog` 一个 import，`subagent.go` 与 `run_control.go` import 块零改动。
  - `subagent.go` 是 4 处而不是旧稿的 3 处（`own.RunRT` 那处已一并覆盖），`openSubagentContinuationRun` 一处覆盖两个续跑调用入口；`run_control.go` 除 `finishRun` 外恰好还剩 3 行未动。
  - 测试通过 SQLite 触发器 + 牺牲性调用正控制证明了注入确实打中目标 SQL 且行仍可被目标 `WHERE` 匹配，测试不依赖 `nil DB`、不依赖固定 `time.Sleep`、不并行（无 `t.Parallel()`），`-race` 干净；未改任何生产 SQL 字面量，SQL 快照与 `pkg/architecture` 目录零 diff。

## Review notes

- **Refresh cold-read round 1（2026-12-30，fresh `plan` reviewer）**：`REVISE`，1 条 HIGH finding（F1），其余项全部通过。F1：`pkg/run` 全量门禁只比 `run-base.rc == run-after.rc`、`build failed == 0` 与排序 `^--- FAIL:` 名单，且 `done-gates`/`done-cleanup` 只读预存 `.fails`/`.rc`——评审用后台 goroutine `panic` 在完整 `go test -tags fts5 ./pkg/run`（109.86s）实测复现：测试二进制进程级中止后外层 rc 仍为 1、无新增 `--- FAIL:` 行、基线 5 个失败名单不变，原样 `step7-full-poll`（打印 `FULL_AFTER_GATES_OK`）、`done-gates`（打印 `DONE_GATES_OK ... full_same_set=ok`）与 `done-cleanup`（删证据目录）三假绿通过。评审同时确认：12 站点与原稿 11 具名谱系映射及 `own.RunRT` 漏检实证成立、gateway 3 处排除锚一致、12 个红测只红在缺日志且触发器正控制全过、`-race -count=10` 全干净、`done-scope` 14 个负例全拒、7 个独立生产变异全部被对应行为测试抓红。
- **Advisor vet & 修复（round 1 后）**：亲核 F1 成立，并用独立小 Go 模块探针进一步证实：**仅查 `panic:` 不够**——后台 `os.Exit(1)` 同样 rc=1、不打印 `panic:`/`exit status`、不新增 `--- FAIL:`，而 `go test` 正常结束时打印 3 行 `^FAIL`（`FAIL` / `FAIL\tpkg\tdur` / `FAIL`），进程中止时只打印 2 行且完成 verdict 行数少于 `=== RUN` 启动数。最小修复（不改任何 EDIT 块、不改任何既有 `*_OK` 标记字符串）：①`step0-baseline-start` 与 `step7-full-start` 的 `pkg/run` 全量加 `-v`；②`step0-baseline-poll` 增加基线日志无 `build failed`/`panic:`/`exit status`/`test timed out`、顶层 `^=== RUN   [^/]+$` 数 == 列首 `^--- (PASS|FAIL|SKIP): ` 完成数、非零 rc 必有 `^FAIL` 汇总检查，先写 `.tmp` 再 `mv` 成 `run-base.fails`；③`step7-full-poll` 与 `done-gates`/`done-cleanup` 改为从 `run-base.log`/`run-after.log` **现场重算**排序失败名单并互比且与 `.fails` 比，同时断言两份日志 `build failed`/`panic:`/`exit status`/`test timed out` 全 0、各自 `started == completed`、`^FAIL` 行数相等且非零 rc 时非 0；`done-cleanup` 保留全部证据直到所有复核通过后才 `rm -rf`；④同步更新 Step 0/Step 7 散文、Done checklist 与 STOP #2/#7/#14 含义说明，并把 `done-scope` hex 字符类改为 locale 安全的 `[!0123456789abcdef]`（消除评审附带观察的 UTF-8 `[!0-9a-f]` 放行大写 `A` 才落到 `merge-base` 的小瑕疵）。机械核验：12 个 EDIT 在 `2be6d7c0` blob 顺序应用全部 `count(Find)==1`；17 个 bash 全部 `/bin/sh -n` 通过且 `# plan479:` 标记唯一。修复后 `EXEC_DIGEST = fdc2d709b0aecd99cdfd8e948c0456693fe5599602bc0ad9edd93107ff5655e8`。
- **Advisor 亲跑验证（2026-12-30，链接 worktree `.worktrees/adv-479-verify` at `72ee4016`，测完已删 worktree 与 `$BDIR`）**：原块顺序跑 `drift`（`DRIFT_OK`）→ `bootstrap` ×2（`BOOTSTRAP_OK`、porcelain 空）→ `step0-baseline-start`/`step0-baseline-poll`（`RUN_BASE_RC=1 RUN_BASE_FAILS=5 GW_BASE_MODE=clean` / `STEP0_BASELINE_OK`，真实日志 `started=1222 completed=1222 fail_lines=3`；往基线日志追加 `panic:` 后原块 `rc=1` 拒绝并输出 STOP 行，恢复后重跑通过）→ 未改源码跑 `step7-full-start`/`step7-full-poll`（`RUN_AFTER_SAME_SET_OK rc=1 fails=5 GW_AFTER_MODE=clean` / `FULL_AFTER_GATES_OK`）→ `done-gates` 中 `$BDIR` 复核段逐字抽出执行正例通过。负例：把 `run-after.log` 截到第 5 个基线 `--- FAIL:` 后第 2 行制造真实截断形状并补 `FAIL\tpkg\t110s\nFAIL`（`os.Exit` 形状，`panic:`=0、`started=1222/591 completed=1222/589`、`fail_lines=3/2`，同时**故意保留预存 `run-after.fails` 与基线一致**），`step7-full-poll`、`done-gates` 复核段、`done-cleanup` 三块全部 `rc=1` 拒绝且 `done-cleanup` 未删 `$BDIR`；`bg_panic` 形状同样三块全拒。另篡改 `run-after.fails`（`.log` 保持干净），`done-gates`/`done-cleanup` 现场重算均以 `stored .fails differ from .log recomputation` 拒绝，`step7-full-poll` 从 `.log` 重新生成正确 `.fails`。全部恢复后正向 `done-cleanup` 最后执行 `DONE_CLEANUP_OK` 且 `$BDIR` 消失。追加本记录后复算 `EXEC_DIGEST` 仍为 `fdc2d709b0aecd99cdfd8e948c0456693fe5599602bc0ad9edd93107ff5655e8`。
- **Round 1 聚焦闭环（2026-12-30，原审者 `subagent_continue`）：`APPROVE`，`F1 CLOSED`，无本次修订直接引入的新缺陷或回归**。评审用只读状态库还原第一轮 10 个 `read_file` 窗口的 1853 行原文（重算旧 `EXEC_DIGEST` 精确等于 `4d69fa81…`）与当前文件逐字节比对：12 个 EDIT 与 10 个 bash 块逐字节未变，bash 变化精确为声明的 7 块；首尾 `EXEC_DIGEST` 均 `fdc2d709b0aecd99cdfd8e948c0456693fe5599602bc0ad9edd93107ff5655e8`。实测要点：真实后台 `os.Exit(1)` 日志为 `rc=1`、`panic:`=0、`exit status`=0、`started=6 completed=5`、`^FAIL`=2 且保留 5 个基线失败名（证实必须 `started==completed` 与 `^FAIL` 计数联手才能抓）；`t.Log("FAIL...")` 有缩进不匹配列首 `^FAIL`，`fmt.Println("FAIL...")` 顶格输出时 base/after 同源计数相等（`^FAIL=4/4` parity 正例三块全过不误杀）；`step0-baseline-poll` 8 场景 9 次、`step7-full-poll` 14 场景 16 次、`done-cleanup` 16 次、完整原样 `done-gates`（每次真实跑完 13 普通 + 13 `-race` + gateway 测试 + vet + gofmt + arch）共 12 次全部符合预期——其中 4 个真实进程级中止日志与 3 个 `.fails`/`.rc` 篡改负例在完整 `done-gates` 上全部 `rc=1` 拒绝且 `$BDIR` 逐字节不动，正例（含全绿 `rc=0` 与 `^FAIL` parity）全过。极末端残余窗口诚实结论：`m.Run()` 已全部跑完并返回正确结果后同结果 `os.Exit(1)`（仅 `TestMain` 改码或纳秒级巧合可达）日志等价于正常跑完，三个门按设计通过属良性同结果而非 false-green；凡结果或 rc 与 `m.Run()` 不一致的极末端退出（PASS 后误退 1、FAIL 后误退 0）三块全部实测拦下。`done-scope` `A`*40 在三种 locale 下 `case` 直接 `rc=1`（stderr 空、未进 git）。所有临时克隆/内层 worktree/`$BDIR`/`fb479-*` 已清零，主仓 `worktree list` 仅主检出、未改计划与主检出文件。

**Cold-read convergence 汇总**：独立完整冷读 1 轮（round 1 `REVISE`，F1 HIGH）→ advisor vet 并就地最小修复 → 原审者聚焦闭环 1 次 `APPROVE`（闭环不计新完整轮）。最终结论：**APPROVE（可执行）**，验证时 `EXEC_DIGEST = fdc2d709b0aecd99cdfd8e948c0456693fe5599602bc0ad9edd93107ff5655e8`。



## Implementation Status

- **Verdict**: **DONE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮（round 1 `REVISE`，F1 HIGH）→ advisor vet 就地最小修复 → 原审者聚焦闭环 `APPROVE`（`F1 CLOSED`，闭环不计新完整轮）；源码执行 0 修订轮（执行器首轮完整执行全绿，advisor 复核 `APPROVE` 后 `--ff-only` 合入）。执行时计划 `EXEC_DIGEST = fdc2d709b0aecd99cdfd8e948c0456693fe5599602bc0ad9edd93107ff5655e8`（首尾一致）。
- **Worktree / Branch / BASE / Merge close-out**：
  - 执行 worktree `.worktrees/exec-479-runrt`（分支 `exec-479-runrt`），`START_BASE = 72ee4016884b2bf79e0e4f43104d917aac544477`（含 476、478）。执行器只改 6 个范围内文件，Step 8 产生 1 笔提交 **`db48bb1706028b4e70937fbee2d03a213abdcba8`**（`fix(run): log run state write failures instead of swallowing them`），`rev-list --count "$BASE..HEAD" = 1`，numstat 合计 **+650 / −13**（6 files changed，与计划预期一致），提交时 `git status --porcelain` 为空。
  - `Executed-by: qoqo/Kimi-K3.2-Flash@high`（执行器 footer 展示名，按计划第 14 行规则在 `step8-commit` 两处与 `done-scope` 一处同步替换，官方 `scripts/check-commit-message.sh` 通过，`Signed-off-by: wubin1989 <328454505@qq.com>` 恰 1、总 `Signed-off-by` 恰 1、`Executed-by` 恰 1、`kmodel` = 0）；`done-scope` 的 `BASE=` 字面行替换为实际 `START_BASE`。
  - 合并方式：`dev` 仍在 `START_BASE`（`72ee4016`）时执行 `git merge --ff-only exec-479-runrt`，`dev` HEAD 快进到 `db48bb17`（首试遇到一枚 62 分钟前留下的 0 字节陈旧 `.git/index.lock` 残留锁且无活 git 进程持有，确认陈旧后删除完成 ff-only）。合并后同批 `git worktree remove --force .worktrees/exec-479-runrt` + `git branch -d exec-479-runrt` + `git worktree prune`：`git worktree list` 只剩主检出、`exec-479*` 分支不存在、主检出非 `plans/` 状态与暂存区全空、`/private/tmp` 无 `fb479-*`/`fb-479-*` 残留。从未 `git push`。
- **advisor 亲跑验证证据（合并前后独立核验，非复述执行器自报）**：
  1. **EDIT 字节级回放比对**：从 `START_BASE`（`72ee4016`）git blob 出发，用 Python 内存按组序 `s1`→`s6` 与文序应用 12 个 `Find`/`Replace`（每块断言 `count(Find)==1`），得到的 6 个文件内容与提交 `db48bb17` 的 6 个文件 **逐字节完全相等**（证明执行器没有任何块外手改）。
  2. **独立重跑 `done-scope` 与负例**：在 worktree 根对不依赖 `$BDIR` 的原 `done-scope`（仅同步 `BASE` 与实际 `Executed-by` grep 字面）重跑 → `rc=0` 输出 `DONE_SCOPE_OK`；另在独立临时 clone 中重跑正例 `rc=0` 及 2 个负例（未跟踪脏文件、`BASE==HEAD`）均 `rc != 0` 且无 `DONE_SCOPE_OK`（clone 用后已删）。
  3. **独立测试门**：在提交后 worktree 亲跑 `go vet -tags fts5 ./pkg/run ./pkg/gateway`（`rc=0`）、13 个新 `pkg/run` 测试（`rc=0`、13 顶层 PASS / 0 FAIL）、同 13 测试 `-race`（`rc=0`、13 PASS / 0 FAIL / 0 `DATA RACE`）、2 个 gateway 新测试（`rc=0`、2 PASS / 0 FAIL）、全量 `pkg/architecture`（`rc=0` `ok`）。
  4. **合并后主树 smoke**：在 `dev` 新 HEAD `db48bb17` 主检出亲跑上述 13 个 `pkg/run` 测试、2 个 gateway 测试与全量 `pkg/architecture` 三项 `go test` 全部 `rc=0`（`POST_MERGE_SMOKE_OK`）。
  - **执行器报告的块级标记**（advisor 已核其提交内容与 EDIT 回放字节相等、独立测试全绿；以下全量 SAME-SET/轮询块由执行器按计划原块跑出）：`drift` `DRIFT_OK`（`START_BASE=72ee4016…`）、`bootstrap` ×2 `BOOTSTRAP_OK`、Step 0 `STEP0_BASELINE_OK`（`RUN_BASE_RC=1 RUN_BASE_FAILS=5 GW_BASE_MODE=clean`，基线 5 个失败为 5 个已知 `orchestration_llm_test.go` 环境用例，墙钟约 124s，`POLL_PENDING` 0 次）、`S1_RED_OK selected=8 red_fail=7 no_noise_pass=1 guard_pass=1`、`S2_GREEN_OK pass=8 race_pass=8 sup_slog_context=7 arch_engine_guard=PASS`、`S3_RED_OK selected=5 red_fail=4 no_noise_pass=1 guard_pass=1`、`S4_GREEN_OK pass=5 race_pass=5 combined_pkg_run_pass=13 subagent_runrt_swallow=0 subagent_log_sites=4`、`S5_RED_OK selected=2 red_fail=1 no_noise_pass=1 guard_pass=2`、`S6_GREEN_OK pass=2 race_pass=2 guard_pass=2 gw_runrt_remaining_out_of_scope=3`、`STATIC_ARCH_GATES_OK gofmt=clean vet=ok arch_full=ok arch_guards=4`、Step 7 `FULL_AFTER_GATES_OK`（`RUN_AFTER_SAME_SET_OK rc=1 fails=5 GW_AFTER_MODE=clean` 与基线严格 SAME-SET，墙钟约 113s）、`COMMIT_OK sha=db48bb17…`、`done-gates` `DONE_GATES_OK new_run_tests=13 new_gw_tests=2 race=clean vet=ok gofmt=clean arch_full=ok full_same_set=ok`（墙钟 42s）、`done-scope` `DONE_SCOPE_OK`、最后 `done-cleanup` `DONE_CLEANUP_OK`（`$BDIR` 已删除，所以 advisor 复核未盲目重跑依赖 `$BDIR` 的 `done-gates`）。MySQL/PostgreSQL live DB 不适用（未改任何 SQL 与存储接口，本计划无 `done-live-db` 腿）。
- **Maintenance 披露与边界（随代码一并交付，供后续维护与 owner 知悉）**：
  1. `pkg/gateway/run_control.go` 另外 3 行非 `finishRun` 的 `_ = s.RunRT.`（`runDetachedTurn` 中 `:1716` `CancelRunningDescendants`、`:1729` `FailRunningDescendants` 与 `parkDetachedRunOnApproval` 中 `:1893` `SetWaitingAction`）**按范围契约保留未动**（计数精确为 3）；其中 `runDetachedTurn` 两行 descendants 写入与 `supervisor.go` 已修站点属同一缺陷族，已在 Maintenance 建议另立聚焦 detached turn 收尾的小计划。
  2. `_ = rt.SetRunUsage`（计数仍 2）、`GetWaitForRun` 与 `Actions.Cancel`/`Actions.Get` 错误忽略（读与有意降级链/用量统计）均未改动；未改 `RunRT` 类型或任何生产签名/接口，无新增生产 helper、无重试/定时器/goroutine，生产 diff 中 `return` 行增删为 0，返回值与收尾控制流完全不变（日志只是非致命旁路留痕）。
  3. DB 写入 context 全部保持原样（`bg` 局部 `context.Background()` 未改为 `runCtx`/`ctx`，`hostCtx`/`ctx` 写库参数未动），只有 `slog.ErrorContext` 日志携带 `runCtx`/`ctx`；已终态 0 行更新返回 `nil` 不记日志（无噪声守卫钉住）。
  4. 故障注入全部在测试内用真实临时 SQLite 的 `BEFORE` 触发器 `RAISE(FAIL)` 完成（带牺牲性正控制证明触发器命中且行状态未变），`pkg/state/runrt.go` 与生产 SQL 零改动，`sqlite_sql_snapshot.json` 与 `graph.json` 零 diff；新测试无 `time.Sleep`、无 `t.Parallel()`，日志捕获器 `t.Cleanup` 恢复 `slog` 默认 logger。覆盖范围：`startSubagentContinuation` 测试借不存在 worktree 提前短路不触发 LLM，`openSubagentContinuationRun` 同步调用不调 `.run()` 并释放 handle。
