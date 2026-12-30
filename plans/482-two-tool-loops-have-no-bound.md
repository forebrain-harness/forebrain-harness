# Plan 482: 给两层工具循环加上模型调用上界，让一直要工具的模型到顶即报错终止

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: 严格按本计划顺序执行。每一步的每个 Verify 代码块都要在**你自己被派发的 worktree 根目录**（`$PWD`）里用 POSIX `/bin/sh` 单独执行（每个 bash 代码块自包含，绝不依赖上一个 shell 的环境变量），确认打印出该块声明的成功标记与精确计数后再进入下一步。如果触发了 `STOP conditions` 中任何一条（正文以 `STOP #k` 引用对应编号），立即停止并汇报，不要即兴发挥。
> - **Shell 超时预算（重要）**：三个同步全量 `pkg/run` 块（`baseline-step0-run`、`step5-run-sameset`、`done-gates-run-sameset`）内层 `go test -timeout=300s`、暖缓存实测约 80–90s，全量 `pkg/tool`/`pkg/agent` 块内层 `-timeout=120s`。外层 `shell` 调用执行这些 bash 块时**显式设置 `timeout_ms` ≥ 420000（全量 `pkg/run` 三块）与 ≥ 240000（含全量 `pkg/tool`/`pkg/agent` 的块）**，或用 `nohup` + `.rc` 原子落盘的后台方式短轮询（每轮 ≤30s）；**绝不用默认 120s shell 超时跑它们**（共享机高负载下正常全量跑可超 120s 被外层误杀）。后台包装只影响运行方式，不改变块文本、退出码与 marker 判据。
>
> - **机器可读 EDIT 块怎么应用**：`<!-- BEGIN EDIT ... -->` 与 `<!-- END EDIT -->` 之间是 `Find:` 代码块与 `Replace with:` 代码块。用普通文件编辑工具（read/edit）在目标文件里查找 `Find` 内容，先确认它**恰好出现一次**（`strings.Count(content, find) == 1`），再替换为 `Replace with` 内容。按 Step 顺序逐组应用（`s1-partA-red-test` → `s2-partA-impl` → `s3-partB-red-test` → `s4-partB-impl`），组内按代码块在文档中出现的先后顺序应用。`Find` 不唯一或越界文件检查不过属于 `STOP #3`。**绝不需要也不允许运行 Python 或解析脚本**来改文件，也不要在块外手改任何文件。
> - **plans/ 与 Implementation Status 归 advisor 专有**：绝不修改、stage 或 commit `plans/` 下任何文件（含 `plans/README.md` 和本计划文件），也不要在报告或计划里补写 `## Implementation Status` 小节。状态行与 Implementation Status 由 advisor/reviewer 维护。
> - **环境与安全底线**：绝不 `cd` 到主 checkout 跑测试或提交；绝不 `git push` / `merge` / `rebase` / `reset` / `checkout` / `clean` / `restore`；绝不 `go clean -cache`；绝不联网（每个 go 块都 `export GOPROXY=off`）；绝不运行 `make ui`、`scripts/package-graph.sh` 或 SQL 快照生成器。所有 Go 测试包**串行**执行（一次 `go test` 只传一个包路径，不要 `./pkg/a ./pkg/b` 并行跑包）。只用 Go 自带的 `-timeout=...` 标志，macOS 没有 GNU `timeout` 命令，绝不调用 `timeout` 二进制。

> **Drift check (run first)**: 先运行下面这个代码块（`# plan482: drift-check`），期望退出码 0 且最后一行打印 `DRIFT_OK`。它同时记录 `START_BASE=<40hex>`（当前 HEAD）到 `/private/tmp` 供后续核对，并校验 7 个目标文件相对 `002ae1f2` 零 diff、18 个内容锚各出现 1 次、本计划新符号/新测试名在 BASE 上零命中。**如果 `git diff` 相对 `10a49b81` 非空不要 STOP**——`10a49b81` 是 2026-12-10 旧草稿基线，本计划**故意不用它**做 Drift（原因见 `Current state`）。

```bash
# plan482: drift-check
set -eu
git ls-files --error-unmatch \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go >/dev/null
if [ -n "$(git status --porcelain)" ]; then
  echo "worktree not clean before start" >&2
  git status --porcelain >&2
  exit 1
fi
START_BASE=$(git rev-parse HEAD)
echo "START_BASE=$START_BASE"
case "$START_BASE" in *[!0-9a-f]* | "") echo "START_BASE not hex: $START_BASE" >&2; exit 1 ;; esac
if [ "${#START_BASE}" -ne 40 ]; then echo "START_BASE length != 40" >&2; exit 1; fi
P=/private/tmp/fb482-$(basename "$PWD")
printf '%s\n' "$START_BASE" > "$P-start-base"
if ! git merge-base --is-ancestor 002ae1f22d7a488e944b4d78c701adefac55974b "$START_BASE"; then
  echo "002ae1f2 is not an ancestor of START_BASE=$START_BASE" >&2
  exit 1
fi
if ! git diff --quiet 002ae1f22d7a488e944b4d78c701adefac55974b -- \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go; then
  echo "in-scope 7 files differ from 002ae1f2" >&2
  git diff --stat 002ae1f22d7a488e944b4d78c701adefac55974b -- \
    pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
    pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
    pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go >&2
  exit 1
fi
expect_count() {
  n=$(grep -Fc "$2" "$3" || true)
  if [ "$n" != "$1" ]; then
    echo "anchor count mismatch: want=$1 got=$n file=$3 anchor=$2" >&2
    exit 1
  fi
}
expect_count 1 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go
expect_count 1 'transcript.beginAttempt()' pkg/run/orchestration_llm.go
expect_count 1 'callCtx, abandonCall := context.WithCancelCause(ctx)' pkg/run/orchestration_llm.go
expect_count 1 'endTurn := func(res *llm.Result, latestUsage *llm.Usage) (*llm.Result, error) {' pkg/run/orchestration_llm.go
expect_count 1 'var ErrTurnStoppedByRejection = errors.New("the user refused a tool call and stopped the turn")' pkg/run/orchestration_llm.go
expect_count 1 'func MaxToolConcurrencyFromEnv() int' pkg/tool/orchestration.go
expect_count 1 'const defaultToolConcurrency = 10' pkg/tool/orchestration.go
expect_count 1 'func TestMaxToolConcurrencyFromEnv(t *testing.T)' pkg/tool/orchestration_test.go
expect_count 1 'iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)' pkg/agent/agent.go
expect_count 1 'iteration++' pkg/agent/agent.go
expect_count 1 'a.tracer.Trace(AgentIterationEvent{' pkg/agent/agent.go
expect_count 1 'ErrSessionSaveFailed = errors.New("session save failed")' pkg/agent/errors.go
expect_count 1 'func TestRun_ToolCall_ToolErrors_AgentContinues(t *testing.T)' pkg/agent/agent_test.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/supervisor.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/goal.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_turn.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_session.go
expect_count 1 'if errors.Is(agentErr, context.Canceled) || errors.Is(agentErr, run.ErrTurnStoppedByRejection) {' pkg/gateway/server.go
for sym in MaxModelCallsPerTurnFromEnv ErrModelCallLimit ErrMaxIterations defaultMaxModelCallsPerTurn; do
  n=$( (grep -rnE "$sym" pkg --include='*.go' || true) | wc -l | tr -d ' ' )
  if [ "$n" != "0" ]; then
    echo "new symbol already present on BASE: $sym ($n matches)" >&2
    exit 1
  fi
done
n=$( ( { grep -rnE 'maxIterations' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
if [ "$n" != "0" ]; then
  echo "maxIterations already present in pkg/agent non-test files ($n matches)" >&2
  exit 1
fi
for sym in TestMaxModelCallsPerTurnFromEnv TestExecuteStopsATurnThatKeepsAskingTheModel TestExecuteLeavesABoundedTurnAlone TestExecuteModelCallLimitIsSentinel TestExecuteModelCallLimitReturnsUncommittedSteerToQueue TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations TestRun_MaxIterationsSentinel runawayToolLLM runawayThenAnswerLLM; do
  n=$( (grep -rnE "$sym" pkg --include='*.go' || true) | wc -l | tr -d ' ' )
  if [ "$n" != "0" ]; then
    echo "new test/fake identifier already present on BASE: $sym ($n matches)" >&2
    exit 1
  fi
done
n=$( ( { grep -rnE 'os\.(Getenv|LookupEnv)' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
if [ "$n" != "0" ]; then
  echo "pkg/agent non-test env read count is $n, want 0" >&2
  exit 1
fi
n=$( ( { grep -rnF 'forebrain-harness/pkg/tool' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
if [ "$n" != "0" ]; then
  echo "pkg/agent non-test pkg/tool import count is $n, want 0" >&2
  exit 1
fi
echo "DRIFT_OK start_base=$START_BASE drift_ref=002ae1f2"
```

## Status

- **Priority**: P1（唯一的「进程不崩、日志不报错、账单一直涨」失败模式：两层工具循环退出都只靠模型自己不再要工具）
- **Effort**: M（生产改动很小；工作量主要在 BASE 可编译、`<1s` 行为红且不超时的测试夹具与全量门禁基线核对）
- **Risk**: MED（改动在回合最热循环头部；上界 1000 远高于正常回合不会误伤，风险集中在已投递/未投递 steer 的结算时机——见 Approach 的 steer 讨论，不可简化）
- **Depends on**: 串行链中排在 482 之前的 `573`、`476`、`478`、`479`、`480`、`481`（它们与 482 的 7 个文件**零交集**，见下表；若调度方在包含它们的 HEAD 上派发，`002ae1f2` 对这 7 个文件的 Drift 依然为空）。`567`、`568`、`570` 已经合入 `dda7c965`，同样不改这 7 个文件。
- **Category**: bug / correctness（run + agent 失控循环）
- **Planned at**: commit `dda7c965f7b75f12c9511ffa59ea377e15d71117`（dev HEAD），2026-12-30；内容 Drift 基线 `002ae1f22d7a488e944b4d78c701adefac55974b`。下文 `file:line` 均指 `dda7c965` 实测位置（行号只是辅助定位，判据一律以内容锚与 `Find` 精确一次匹配为准）。

## Why this matters

仓库里有两层工具循环，两层都没有次数上界：

1. `pkg/run/orchestration_llm.go` 的 `(*toolOrchestrationLLM).Execute`：主工具循环是 `:644` 到 `:1288` 的 `for {}`。只要模型每次回答都带至少一个工具调用，循环就会一圈圈调 `:748` 的 `w.inner.Execute`（真实计费 provider 请求）并执行工具。中途压缩（`adoptPendingReplacement`）会把上下文长度限制解掉，所以它甚至不会靠上下文超长自然死掉。
2. `pkg/agent/agent.go` 的 `(*Agent).Run`：`:264` 到 `:296` 也是 `for {}`，`handleAgentIteration` 每次做一次 LLM 调用（`:333`），只有 `len(msg.Message.ToolCalls) == 0`（`:351`）才返回 `lastMessage` 结束循环。`iteration` 计数器（`:226`、`:265`）已经在数，但没有任何上界比较。

触发场景不需要模型「坏掉」：轮询文件永远不出现、工具反复回「再试一次」、skill 让模型陷入反复读文件，都会让无人盯着的 subagent / cron 回合一直烧 provider 费用，而现有止损几乎只有人按 Esc。修复后：Part A 给一次 `Execute` 编排回合设 env 可调（默认 1000）的模型调用上界，撞顶返回错误 `ErrModelCallLimit`；Part B 给 `Agent.Run` 设常量上界 `maxIterations = 1000`，撞顶返回 `ErrMaxIterations`。两者都是**明确失败**（错误卡 / failed 状态），不是用户取消，也不合成假答案。

## Current state

### 1. 为什么旧 Drift 基线 `10a49b81` 不能再用，而 `002ae1f2` 可以

在 `dda7c965` 实测：

- `git diff --numstat 10a49b81 dda7c965 -- <7 files>` 非空：`pkg/run/orchestration_llm.go` `+174/-30`、`pkg/run/orchestration_llm_test.go` `+1341/-100`（其余 5 个文件为 0），合计 21 个提交改过这 7 个文件（memory citation、multi-skill steer、网络重试、interrupt-to-send、card facts 等无关演进）。旧计划用 `git diff 10a49b81` 当 Drift，在干净的当前树上必然误 STOP。旧 Drift 里 `grep -c ...` 的期望本身没错，错的是拿 `10a49b81` 整文件 diff 当门。
- `git diff 002ae1f2 dda7c965 -- <7 files>` **完全为空**（7 个文件在 `002ae1f2` 与 `dda7c965` 内容逐字节相同）。`002ae1f2` 是 `dda7c965` 的祖先。
- `002ae1f2..dda7c965` 之间已有 5 个提交（`a4a7c0dc`、`f89faab6`、`b46f4aaf` 属 plan 567，`80d33f90` 属 plan 568，`dda7c965` 属 plan 570），共改 14 个文件，但都不在这 7 个文件里。**这正是 `002ae1f2` 只能用于「7 文件内容零漂移检查」、绝不能用于最终 `git diff "$BASE" HEAD` 全树提交范围检查的原因**：拿 `002ae1f2` 当最终 `BASE` 会把这 14 个已合并文件算进 diff。最终 `BASE` 用开工时记录的 `START_BASE`。

排在 482 之前的串行计划 in-scope 文件清单核对（读取各 plan 当前工作树 Scope 表与 `BEGIN EDIT path=` 集合，逐一比对 7 文件交集为空）：

| 前序计划 | 当前 in-scope 文件（不含 `plans/`） | 与 482 七文件交集 |
|---|---|---|
| `573`（gateway web hardening 刷新版） | `pkg/gateway/controlplane.go`、`pkg/gateway/controlplane_test.go` | 空 |
| `476`（fanout success ran_for） | `pkg/run/subagent.go`、`pkg/run/subagent_test.go` | 空 |
| `478`（tool registration errors） | `pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/run/runner.go`、`pkg/tool/registry_test.go` | 空（注意是 `registry*.go`/`session_tools.go`，不是 `orchestration*.go`） |
| `479`（run state write failures） | `pkg/run/supervisor.go`、`pkg/run/subagent.go`、`pkg/gateway/run_control.go`、`pkg/run/supervisor_test.go`、`pkg/run/subagent_test.go` | 空 |
| `480`（cron fire / reaper first pass） | `pkg/turn/scheduler.go`、`pkg/turn/events.go`、`pkg/turn/scheduler_test.go`、`pkg/turn/events_test.go` | 空 |
| `481`（notifier subscriptions + unsubWS） | `pkg/event/notify.go`、`pkg/event/notify_test.go`、`pkg/gateway/server.go`、`pkg/gateway/server_test.go` | 空（481 改的是 `gateway/server.go` 的 `unsubWS` defer，不是本计划排除的取消分支行 `:3062` 冲突面；`server.go` 本身也不在本计划 7 文件内） |

结论：这些计划先落或后落都不会改变本计划 7 个文件的基线内容，`git diff 002ae1f2 -- <7 files>` 为空在 482 执行时仍然成立。

### 2. 旧 STOP「`MaxIterations|maxIterations...` 必须为空」的实测与替换依据

在 `dda7c965` 实测运行旧原命令（BRE `\|`）：

- `grep -rn 'MaxIterations\|maxIterations\|iterationLimit\|ErrMaxIter' pkg/ | grep -v _test.go` 在 `pkg/` 下**实测也是 0 行命中**（`maxIterations`、`MaxIterations`、`iterationLimit`、`ErrMaxIter` 各自 `grep -rnE` 在 `pkg/` 非测试代码里也都是 0）。`maxIterations` 在仓库里的命中只出现在 `plans/`（例如 `plans/482-two-tool-loops-have-no-bound.md` 自己的示例与正文），一旦有人把 grep 路径写成仓库根目录或不排除 `plans/`，就会命中本计划自己的文字而自我触发。
- 所以旧条件的真正缺陷是**判据不精确而非在 `dda7c965` 恰好有某个冲突标识符**：① 它是一个宽泛的 4 词正则代理，未来任何无关模块加一个同名字段/错误都会 false-STOP，若有人在 `pkg/` 外实现或只做了 Part A（没起任何 `MaxIter*` 名字）又会 false-green；② 若 grep 路径离开 `pkg/`，计划文档自身就含 `maxIterations`（包括本段文字！），自触发。
- 本计划替换为**只查本计划新增标识符与精确新测试/fake 名**的 `grep -rnE`（每条都带 `|| true` 防 `set -e` 误杀）：`MaxModelCallsPerTurnFromEnv`、`ErrModelCallLimit`、`ErrMaxIterations`、`defaultMaxModelCallsPerTurn` 在 `pkg/**/*.go` 全为 0；`maxIterations` 在 `pkg/agent` 非测试 `.go` 里为 0（BASE 实测 `pkg/` 内 `maxIterations`/`MaxIterations` 非测试匹配数就是 **0**，因此不存在需要豁免的既有 `file:line` 冲突行；7 个新测试函数名与 `runawayToolLLM`/`runawayThenAnswerLLM` 两个 fake 类型名在 `pkg/` 也全部为 0，实测已跑过）。触发任一非 0 即 `STOP #2`。

### 3. `pkg/tool` env 读取先例与本计划零 import 变化

`pkg/tool/orchestration.go`（imports 已有 `os` `:8`、`strconv` `:10`、`strings` `:11`）：

```go
const defaultToolConcurrency = 10                                      // :19

func MaxToolConcurrencyFromEnv() int {                                 // :26-33
	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultToolConcurrency
	}
	return n
}
```

解析规则精确照抄 `MaxToolConcurrencyFromEnv`：`strings.TrimSpace` 去空白 → `strconv.Atoi` → `err != nil || n <= 0` 回退默认值，其余原样返回正整数。env 变量名严格用原计划的 **`FOREBRAIN_MAX_MODEL_CALLS_PER_TURN`**，默认常量严格用 **`defaultMaxModelCallsPerTurn = 1000`**。

对应测试在 `pkg/tool/orchestration_test.go:39-48`（`package tool` 内部包，`TestMaxToolConcurrencyFromEnv`）。本文件 `t.Parallel()` 当前总数为 **0**，新测试用 `t.Setenv` 且绝不加 `t.Parallel()`。

架构约束（`pkg/architecture/cache_test.go`）：

- `fanOutBudgets`：`"agent": {current: 1, target: 1}`（`:171`）、`"tool": {current: 9, target: 8}`（`:195`）、`"run": {current: 15, target: 12}`（`:225`）。
- `sameLayerEdges["agent"] = {"llm"}`（`:636`）与 `TestAgentFanOutIsLLMOnly`：`pkg/agent` 非测试代码只允许 stdlib + `llm`；当前 `pkg/agent` 非测试 `os.Getenv`/`os.LookupEnv` 为 **0**，`pkg/tool` import 为 **0**。Part B 用普通常量 `const maxIterations = 1000`，绝不加 `os.Getenv`、绝不 import `pkg/tool`、绝不给 `Agent` 加配置字段或 `SetMaxIterations`。
- `TestImportsAreGroupedStdlibFirst`（`pkg/architecture/cache_test.go:1409`）：本计划 7 个文件**没有一个新增或删除 import**（`orchestration_llm.go` 已有 `context` `:5`、`errors` `:9`、`tool` `:24`；`errors.go` 已有 `errors` `:18`；`orchestration_llm_test.go` 已有 `context/errors/fmt/strings/sync/testing/event/llm/toolpkg`；`agent_test.go` 已有 `context/errors/strings/testing/agent/llm`）。因此不跑 `scripts/package-graph.sh`、不动 `graph.json`、不碰 `fanOutBudgets`。

### 4. Part A 主循环：调用点、`continue` 真相、`CommitNow` 与检查点位置

当前 `w.inner` 字段类型是 `llm.LLM`（`orchestration_llm.go:28`），`pkg/llm/llm.go:565-567` 的 `llm.LLM` 接口**只有一个方法** `Execute(context.Context, []Message, []*Tool) (*Result, error)`。`wrapToolOrchestrationLLM(inner, st)`（`:85-87`）返回包装后的 `llm.LLM`，`Execute` 返回 `(*llm.Result, error)`，哨兵错误通过**第二个返回值**直接传出（如 `:1219` `return nil, ErrTurnStoppedByRejection`、`:1022` `return res, err`）。

`w.inner.Execute` 在整个文件共 4 处（已用 `awk` 逐行核实）：

- `:748` `res, err := w.inner.Execute(callCtx, session, tools)` —— 主循环内**唯一**模型调用点，`grep -Fc` 精确串为 1；
- `:1893`、`:1915` —— 都在 `applyStopHooks`（`:1852` 起）里，是回合结束钩子要求重问时的固定次数重发，不在主循环内，本计划不改；
- `:3296` —— 在 `codegraphPromptLLM.Execute`（`:3292-3297`）单次转发里，不在主循环内，本计划不改。

主循环 `:644`（`for {`）到 `:1288`（`}`）之间，`continue` **语句**（不含注释里出现的单词 `continue`）共 **5 条**（不是旧稿凭行号猜的模糊分布）：

- 外层循环 `continue` **4 条**：`:874`（`interruptedToSend` 分支）、`:971`（steer 撤回后有新 delivery）、`:982`（steer 撤回后普通继续）、`:1149`（无工具调用的答案被新 steer 重开）。**这 4 条全部位于 `:748` `w.inner.Execute` 之后**——也就是说，它们虽然由用户/steer 行为触发，但每一条发生前**本轮已经发出过一次真实模型请求**（被撤回/打断的请求同样花 token）！
- 内层 `for _, tc := range res.Message.ToolCalls`（`:1233-1239`）里的 `continue` **1 条**：`:1236`，只继续内层 `for`，根本不会回到外层循环头。

从循环头插入点（`:645` `ctx = w.state.ContextWithRuntimeSessionMode(ctx)` 之前）到 `:748` `w.inner.Execute` 之间：**没有任何 `Execute` 函数级的 `continue` / `return` / `break` / `goto`**（`:698`、`:725` 的 `return` 在 `beforeStart` 函数字面量内部，只退出该闭包，且执行时机在 `w.inner.Execute` 流式回调里，不在到达 `:748` 之前）。所以：

- 在循环外声明 `modelCalls := 0` 与 `modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()`，在 `for {` 第一行先判 `modelCalls >= modelCallLimit`、再 `modelCalls++`，**每自增一次就必定恰好执行一次 `:748` 的模型调用**，一次模型调用也绝不会漏计；`:1236` 内层 `continue` 不经过循环头，不会被误计成一次模型调用。
- 检查放在循环头而不是 `:720`（现在是 `:747` `transcript.beginAttempt()` 前）或工具轮尾：`:653` 会建 `callCtx, abandonCall := context.WithCancelCause(ctx)`，`:667` 会 `rt.bindCallAbort(...)`，这两者的清理只在 `:753` `abandonCall(nil)` 和 `:755` `rt.endCall()` 发生。放在 `:645` 之前（还在 `callCtx` 建立之前）时循环体里没有任何待清理的 call 状态；而放在工具轮尾会漏掉 `:874`/`:971`/`:982` 这些 post-call `continue` 回路对「下一圈是否真的该再发模型」的统一把关（循环头一处覆盖全部回边）。

steer 与 `CommitNow` 的当前代码事实（`pkg/run/turn_input.go` 与 `orchestration_llm.go`）：

- 循环里 `delivery.CommitNow()` 共 4 处：`:872`、`:970`、`:1148`、`:1286`（循环尾工具边界那处是 `:1286`，外面 `BeginSteerDelivery` 块是 `:1279-1287`）。`CommitNow()`（`turn_input.go:319-324`）只在 `d.sendNow` 为真时调 `Commit()`；普通排队的 steer（`sendNow=false`）在这里**不会提交**，仍是未结算 delivery。
- `Rollback()`（`turn_input.go:335-354`）在 `d.settled == true` 时**直接返回 `false` 且什么都不改**；只有未提交（`!d.settled`）时才置 `settled`、移出 `r.inflight`、把 entries 放回 `r.pending` 队首并返回 `true`。这就是「已提交的不可回滚、未提交的回队列」的现成原语。
- 所有 4 处给 `inFlightSteers` 赋非 nil delivery 的位置（`:869`、`:965`、`:1145`、`:1280`）都先把 `sessionBeforeSteers` 设为追加 steer 消息之前的 `len(session)`，再 `session = append(session, msgs...)`：其中 `:1142` 在追加 `*res.Message`（`:1139`）**之后**记录 `sessionBeforeSteers`，所以 `session[sessionBeforeSteers:]` 永远恰好只是这批 steer 消息。不变量：`inFlightSteers != nil` 在循环头成立时，`sessionBeforeSteers <= len(session)` 且 `session[sessionBeforeSteers:]` 就是该 delivery 的临时 steer 尾部。
- `Snapshot()`（`turn_input.go:658-680`）和 `DrainAll()`（`:602-633`）**只读 `r.pending`，不读 `r.inflight`**；`BeginSteerDelivery` 契约注释（`:244-250`）明确要求每个非 nil delivery 在结束前恰好结算一次 `Commit` 或 `Rollback`。如果循环头撞顶直接返回而不处理未提交的 `inFlightSteers`，这批消息既不在 `r.pending`（下一轮边界重投读不到）又没 `Commit`（`notifyDelivered` 没发），会被 stranded 在 `r.inflight` 里！而已经 `CommitNow()` 提交的 steer（`sendNow`）`Rollback()` 返回 `false`，必须留在 `session` 里并 flush 落库，否则 surface 已当作「已送达」展示、transcript 里却没有这条用户消息。
- 落库模板用循环内拒绝路径 `:1217-1219` 的形状：`partialCapture.Set(session)` + `transcript.flush(context.WithoutCancel(ctx), session, modelForTranscript(), nil)` + `return nil, ErrModelCallLimit`。`latestUsage` 在 `:1050` 声明于循环体内，循环头不在作用域，所以传 `nil`（既有先例 `:459`、`:557`、`:864`）。`transcript.flush` 只记 warn 不返回 error（`pkg/run/transcript_progress.go:59-69`），`partialCapture.Set` 无返回值（`pkg/run/controller.go:940-949`），二者都不会吞掉或替换随后返回的 `ErrModelCallLimit`。`partialCapture.Set` 与 `Rollback` 后的 `session` 一致，且 `partialCapture`/`transcript` 都是 nil-safe（裸 wrapper 没接 store 时是 no-op）。

新哨兵声明位置紧跟 `ErrTurnStoppedByRejection`（`:1642-1646`）之后，文本严格用原计划的 `"the turn stopped asking the model: it hit the per-turn model call limit"`。

### 5. Part B `pkg/agent` 循环、返回错误方式与测试包边界

`pkg/agent/agent.go` 实测：

- import 块 `:17-27` 结束于 `)`，下一行空行后 `:29` 是 `// Agent runs a chat loop using an llm.LLM and optional tools.`。`const maxIterations = 1000`（连同行上方三行注释）插在 import 块与该行注释之间。
- `Run`（`:206` 起，签名 `(result *Result, err error)`）：`iteration := 0` 在 `:226`；`defer` 在 `:228-262`（只有 `saveSession` 返回非 nil 才会 `errors.Join` 改 `err`，而 `saveSession` 在 `:317-319` 恒 `return nil`——所以 `return nil, ErrMaxIterations` 会原封不动成为调用方拿到的第二个返回值 `err`；defer 同时把 `Err: err` 写进 `AgentEndEvent` 与 `AgentRunSummaryEvent`）。
- 全文件 `for {` 只有 **1 处**（`:264`），`iteration++` 只有 **1 处**（`:265`），`a.tracer.Trace(AgentIterationEvent{` 只有 **1 处**（`:266`）。检查块放在 `iteration++` 之后、`Trace` 之前：`if iteration > maxIterations { return nil, ErrMaxIterations }`。
- 精确计数语义：第 1..1000 次循环 `iteration` 为 1..1000，`> 1000` 为假，正常 `Trace` 并调 `handleAgentIteration` → 恰好 **1000 次 LLM 调用**；第 1001 次进入循环 `iteration` 变 1001，`> 1000` 为真，在 `Trace` 与 `handleAgentIteration` 之前返回。所以测试断言 `inner.calls == 1000`（不是 1001），且不发一个空转的 `AgentIterationEvent`。（注意 `defer` 里 `stats.summary(iteration, ...)` 读到的 `iteration` 变量此时是 1001，`RunSummary.Iterations` 记的是循环进入次数口径；LLM 调用数与 `AgentIterationEvent` 数都是 1000，见 Maintenance。）
- `handleAgentIteration`（`:330-389`）每次只在 `:333` 调一次 `tracedLLM.Execute`（包装 `a.llm`），`len(msg.Message.ToolCalls) == 0` 时（`:351`）返回 `lastMessage`；执行工具时不对 `callID` 跨轮去重（`:355-388`），同一 `call-spin` ID 每轮重复使用安全。

`pkg/agent/errors.go`：`var (` 块在 `:22-31`，`ErrSessionSaveFailed = errors.New("session save failed")` 在 `:30`。新哨兵加在它后面，消息文本严格用原计划的 `"agent stopped: it hit the maximum iteration count"`。

`pkg/agent/agent_test.go` 是**外部测试包** `package agent_test`（`:15`），只能用导出符号：`agent.New`（经现有 helper `mustNew` 包装）、`a.AddTool`、`a.Run`、`agent.ErrMaxIterations`（在 `s4` 实现组的哨兵身份测试里用）。helper：`textResult` `:70`、`toolCallResult` `:81`、`mustNew` `:101`、`mustTool` `:110`。现有 `TestRun_LLMError`（`:228`）和 `TestRun_ToolCall_ToolErrors_AgentContinues`（`:272-299`）都证明错误经 `result, err := a.Run(...)` 的 `err` 返回。

**为什么不用现成 `stubLLM` 做单工具响应的红测试**：`stubLLM`（`:32-49`）耗尽后**永远重复最后一个响应**（`:44-46`），只放一个 tool-call 会真的永远跑下去，只能靠超时 panic 变红。本计划改用新的 `runawayThenAnswerLLM`：前 `toolCalls = limit + 20` 次返回 tool-call，第 `limit + 21` 次返回普通文本 `textResult("done")`（无 tool call）。它在 `handleAgentIteration` 里由 `Run` goroutine 串行调用，只递增普通 `int` 字段 `calls`，不需要 `sync`/`fmt`，**不需要新增任何 import**。

### 6. `pkg/run` 测试 fake、断言方式与已知环境失败基线

- `pkg/run/orchestration_llm_test.go` 是 `package run` 内部包（`:1`）。现有可复用类型：`noopLLM`（`:2522-2527`，实现 `llm.LLM` 的具体 fake，`runawayToolLLM` 嵌入它再覆写 `Execute`）、`scriptedRoundLLM`（`:2240-2255`，耗尽后返回 `"done"`，可用于正常回合回归测试）、`llmExecFunc`（`:168-172`，函数适配器，可直接包闭包当 `llm.LLM`）。`orchestration_llm_test.go` 现有 import 已覆盖新测试要用的全部包，**零 import 改动**。
- 红→绿行为测试**只引用 BASE 已有标识符**：错误匹配用 `strings.Contains(err.Error(), "字面量消息")`，不在 `s1`/`s3` 红测试里引用 `ErrModelCallLimit`/`agent.ErrMaxIterations`（否则 BASE 编译失败，变成 compile-red 而不是行为红）。`errors.Is` 哨兵身份断言放在**生产哨兵实现同组（`s2`/`s4`）追加的独立测试函数**里验证。
- `pkg/run` 全包在本机（macOS arm64，`dda7c965` 干净树，作者实测）有 **5 个已知环境失败**，且**全部住在本计划要修改的 `pkg/run/orchestration_llm_test.go` 里**：
  - `TestEditOutsideWorkspaceAppliesAfterApproval`（`orchestration_llm_test.go:1600`）
  - `TestEditInsideAnotherPrimaryWorkspaceStaysRefused`（`orchestration_llm_test.go:1672`）
  - `TestEditOutsideWorkspaceFromSubagentAsksForApproval`（`orchestration_llm_test.go:1777`）
  - `TestActionHookRecordsTheRequestingSubagentOnTheAction`（`orchestration_llm_test.go:9954`）
  - `TestAdoptedReminderCompactionUnique`（`orchestration_llm_test.go:13893`）

作者在同一干净 worktree（`dda7c965`、串行逐包、独立 scratch `FOREBRAIN_HOME`/`GOTMPDIR`、暖 Go build cache）实测的 Step 0 参考值（**仅供执行器对照，你的机器必须在 Step 0 自测落盘基线，不要把这 5 个名字硬编码成唯一合法基线**）：

```text
go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent : rc=0, wall=6.461s, output=0 bytes
full ./pkg/tool        : rc=0, ok, wall=53.324s (package time 47.471s), top fails=0, build failed=0, test timed out=0
full ./pkg/agent       : rc=0, ok, wall=1.558s  (package time 0.579s),  top fails=0, build failed=0, test timed out=0
full ./pkg/run         : rc=1, wall=87.955s (package time 80.134s), top fails=5 (上面那 5 个名字), build failed=0, test timed out=0
full ./pkg/architecture: rc=0, ok, wall=4.394s  (package time 3.699s), top fails=0
```

`pkg/run` 全包暖缓存约 80–90s（内层配 `-timeout=300s`），实测可超过默认 120s shell 超时：外层 `shell` 调用须显式给 `timeout_ms ≥ 420000`（或用 `nohup` + `.rc` 后台短轮询），切勿依赖默认 120s 超时；`-race` **不跑全包**，只对聚焦的新测试 + 既有循环/steer 测试跑（实测见 Step 5）。

## Scope

**In scope（只许修改、stage、commit 这 7 个既有文件，不新建任何源码/测试文件）：**

- `pkg/tool/orchestration.go` — 新增 `const defaultMaxModelCallsPerTurn = 1000` 与 `MaxModelCallsPerTurnFromEnv()`（复用已有 `os`/`strconv`/`strings` import）
- `pkg/tool/orchestration_test.go` — 新增 `TestMaxModelCallsPerTurnFromEnv`（`t.Setenv`，无 `t.Parallel`）
- `pkg/run/orchestration_llm.go` — 主循环外计数器与上界读取、`for {` 循环头检查块（含 steer 结算与 flush）、`ErrModelCallLimit` 哨兵（复用已有 `context`/`errors`/`tool` import）
- `pkg/run/orchestration_llm_test.go` — 新增 `runawayToolLLM`（嵌入现有 `noopLLM`）+ 1 个红→绿行为测试 + 3 个实现组测试（正常回合回归、`errors.Is` 哨兵身份、未提交 steer 回队列）（零 import 改动）
- `pkg/agent/agent.go` — 新增 `const maxIterations = 1000` 与循环内 `iteration > maxIterations` 检查（零 import 改动、零 env 读取）
- `pkg/agent/errors.go` — 在现有 `var (...)` 块新增 `ErrMaxIterations`（零 import 改动）
- `pkg/agent/agent_test.go` — 新增 `runawayThenAnswerLLM` + `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations`（`s3`）+ `TestRun_MaxIterationsSentinel`（`s4`）（零 import 改动）

**Out of scope（一个字都不要改、不要 stage）：**

- 取消/拒绝分类分支文件：`pkg/run/supervisor.go`（`:78`）、`pkg/run/goal.go`（`:265`）、`pkg/tui/chat_turn.go`（`:1477`）、`pkg/tui/chat_session.go`（`:3759`）、`pkg/gateway/server.go`（`:3062`）。撞上限是失控失败，**绝不**加进 `errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection)` 这类分支（触发即 `STOP #7`）。
- `applyStopHooks`（`orchestration_llm.go:1852` 起，尤其 `:1893`、`:1915`）的 `w.inner.Execute`、`codegraphPromptLLM.Execute`（`:3292-3297`）的 `:3296`：前者有固定次数且属于回合结束钩子，后者单次转发。
- `pkg/run/subagent.go`：subagent 回合走的就是 `toolOrchestrationLLM.Execute`，Part A 自动覆盖它，不需要单独改。
- `pkg/agent` 的非测试环境变量读取、`Agent` 新字段、`SetMaxIterations` 选项、`pkg/tool` import（`STOP #8`）。
- `pkg/architecture/`（含 `fanOutBudgets`、`graph.json`、SQL 快照）、`scripts/` 下所有脚本（除了允许执行 `scripts/check-commit-message.sh` 和调用现有 `go test`/`go vet`/`gofmt`——不修改 `scripts/` 任何文件）、`third_party/silk`（tracked 目录，保持原样）、`.git/`（含 `.git/info/exclude`）。
- `plans/` 下所有文件（含 `plans/README.md` 与本计划文件）——advisor 专有。
- 本计划不引入定时器/墙钟上界、不引入任何平台分支、不在撞顶时合成 `"done"` 之类的假正常答案。

## Approach

### Part A：`pkg/run` 模型调用上界（主路径，先做）

1. `pkg/tool/orchestration.go`：在 `const defaultToolConcurrency = 10` 下一行放单行常量 `const defaultMaxModelCallsPerTurn = 1000`（保持 `const defaultMaxModelCallsPerTurn = 1000` 这个完整单行文本出现 1 次，便于 grep 锚核对）；在 `MaxToolConcurrencyFromEnv` 之后、`PartitionToolCalls` 之前放 `MaxModelCallsPerTurnFromEnv()`，逐字照抄并发 env 读取的 `TrimSpace` + `Atoi` + `n <= 0` 回退形状。默认 **1000** 比正常几十次模型调用的真实回合高一个数量级以上，又不会让失控账单无界（不要调成 10000）。`TestMaxModelCallsPerTurnFromEnv` 紧跟 `TestMaxToolConcurrencyFromEnv`，覆盖空字符串默认、合法正整数、带空白正整数、`bad`/`0`/负数回退 1000。
2. `pkg/run/orchestration_llm.go`：
   - 循环外（`endTurn` 闭包 `}` 之后、`for {` 之前）声明 `modelCalls := 0` 与 `modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()`。env 只在一回合开始时读一次（`pkg/run` 已 import `pkg/tool`，`:692` 已在用 `tool.MaxToolConcurrencyFromEnv()`，不新增 import 边）。
   - `for {` 第一行、`:645` `ctx = w.state.ContextWithRuntimeSessionMode(ctx)` 之前检查 `if modelCalls >= modelCallLimit { ... }`，未撞顶才 `modelCalls++`。计数器语义证明见 `Current state` 第 4 节：检查点之后到 `:748` 之间没有任何函数级回边，因此 `modelCalls` 精确等于已发出的 `w.inner.Execute` 次数。
   - 撞顶分支内：先用 `if inFlightSteers != nil && inFlightSteers.Rollback() { session = session[:sessionBeforeSteers]; inFlightSteers = nil }` 把**未提交** steer 退回 `r.pending` 并从临时 session 尾部摘除（`Rollback` 对**已提交** steer 返回 `false`，所以已提交 steer 原样留在 `session`），再 `partialCapture.Set(session)`、`transcript.flush(context.WithoutCancel(ctx), session, modelForTranscript(), nil)`、`return nil, ErrModelCallLimit`。这样既不丢已提交消息，也不让未提交消息 stranded 在 `r.inflight`。
   - `ErrModelCallLimit` 声明紧跟 `ErrTurnStoppedByRejection` 之后，消息为 `"the turn stopped asking the model: it hit the per-turn model call limit"`，注释明确它表示 runaway 而非用户取消。

### Part B：`pkg/agent` 迭代上界

3. `pkg/agent/agent.go`：import 块 `)` 后、`// Agent runs a chat loop...` 前加 `const maxIterations = 1000`（三行英文注释照原稿）；循环里 `iteration++` 之后、`a.tracer.Trace(AgentIterationEvent{` 之前加 `if iteration > maxIterations { return nil, ErrMaxIterations }`。
4. `pkg/agent/errors.go`：`ErrSessionSaveFailed` 后加 `ErrMaxIterations = errors.New("agent stopped: it hit the maximum iteration count")`。不 flush 不落库（`pkg/agent` 没有 transcript 写入器，`saveSession` 恒 nil），既有 `defer` 会把 `Err` 和迭代数写进 `AgentEndEvent` 与 `AgentRunSummaryEvent`，失控在 telemetry 可见。

### 明确不做与分层保护

- **不合成假答案**：工具主动要求停（`shouldStopAfterToolResult`）返回 `"done"` 是工具语义；撞模型调用上限是失控，必须返回 sentinel error 让 run 失败并出错误卡，已产出的内容靠每轮 flush + 撞顶 flush 保留。
- **不碰取消分类**：不把 `ErrModelCallLimit`/`ErrMaxIterations` 加进任何 `context.Canceled` / `ErrTurnStoppedByRejection` 判断分支；静态门禁用 `grep -rlE` 断言全 `pkg/` 引用这两个标识符的文件集合恰好是预期的 5 个文件。
- **保持包边界**：`pkg/agent` 非测试零 env、零 `pkg/tool` import；`pkg/tool` env reader 只用 stdlib；7 个文件零 import 变化，`fanOutBudgets` 不动。

## Git workflow

- 在被派发的 worktree 根目录工作（不要 `cd` 到主 checkout 执行 git/test 命令）。分支由派发方创建（`advisor/482-...` 或 `.worktrees/<name>` detached/分支），本计划不负责建分支或 worktree，绝不 push、merge、rebase、reset、checkout、clean。
- **提交结构**：只做 **1 笔提交**，位置在 Step 5 所有全量门禁通过之后（Step 6），提交前没有任何中间红提交。提交用 `git commit -s -F "$msg"`（消息文件法 + `scripts/check-commit-message.sh` 预检）。
- **footer 规则**：消息里默认写 `Executed-by: qoqo/Kimi-K3.2-Flash@max`。**执行器若自己的 UI footer `Model@Effort` 与此不同，必须把 `qoqo/Kimi-K3.2-Flash@max` 替换成自己的真实 UI footer（`Model@Effort`，含 provider/大小写/effort），替换位置包括 heredoc 正文 AND 本计划中每一处检查它的 grep 字面量**（Step 6 与 `done-scope` 里的 `^Executed-by: qoqo/Kimi-K3.2-Flash@max$`）。绝不写 `kmodel`（内部名）。`Signed-off-by` 交给 `git commit -s` 自动生成，heredoc 里不要手写 `Signed-off-by`（避免重复）。
- **离线 Bootstrap（先跑）**：fresh worktree 缺 gitignored 的 libtokenizers/pdfium 平台目录和 `pkg/gateway/dist` 产物，`go:embed` 和 CGO 会失败。运行下面这个块（幂等，可重复运行）把 5 个指定平台子目录从 `$MAIN` symlink 过来（只链接 `$MAIN` 里真实存在的子目录，`[ ! -e ... ]` 守卫不覆盖已有项），拷贝 `dist/.`，绝不碰 tracked 的 `third_party/silk`（也绝不链接 `libtokenizers/libtokenizers` 自指 symlink 或 `.DS_Store`）：

```bash
# plan482: bootstrap
set -eu
MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
test -d "$MAIN/third_party/libtokenizers"
test -d "$MAIN/third_party/pdfium"
for sub in libtokenizers pdfium; do
  mkdir -p "third_party/$sub"
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ ! -e "third_party/$sub/$p" ] && [ -d "$MAIN/third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
test -d third_party/silk
git ls-files --error-unmatch third_party/silk/doc.go >/dev/null
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -f pkg/gateway/dist/.gitkeep
test -z "$(git status --porcelain)"
echo "BOOTSTRAP_OK"
```

## Commands you will need

所有含 `-run` 的具体命令都放在对应 Step / Done 的 fenced bash 代码块里（**不放进表格单元格**）。所有 go 命令都要求：`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`GOPROXY=off`、`-tags fts5`（仅 go test/vet）、每块私有的 scratch `FOREBRAIN_HOME` 与 `GOTMPDIR`（`/private/tmp` 下 `mktemp -d` 创建并以 `trap` 清理）。

| 用途 | 命令形态 | 成功期望 |
|---|---|---|
| 离线准备依赖与 dist | 见 Git workflow 的 `bootstrap` 代码块 | 退出 0，末行 `BOOTSTRAP_OK`，`git status` 干净 |
| 提交前基线捕获 | 见 Step 0 的三个 `baseline-step0-*` 代码块（按序执行） | 每块退出 0，最后一块末行 `STEP0_BASELINE_OK` |
| 各步聚焦测试（精确过滤条件见代码块） | 见对应 Step 的 Verify 代码块 | 红步内层 `go test` `rc=1` 且行为断言失败；绿步 `rc=0` 且 PASS 计数精确 |
| 全量包测试（逐包串行） | 见 Step 5 与 Done 的同名全量门禁代码块 | `pkg/tool`/`pkg/agent`/`pkg/architecture` 全 `ok`；`pkg/run` 失败集与 Step 0 `diff` 为空且 `rc` 相同 |
| 聚焦 race 检测 | 见 Step 5 / Done 的 `*-race-focused` 代码块 | 退出 0，`ok`，无 `DATA RACE` |
| 静态 vet 与格式 | 见 `*-arch-vet-fmt` 代码块 | `go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent` 退出 0；7 文件 `gofmt -l` 为空 |
| 提交消息检查 | `scripts/check-commit-message.sh "$msg"` | 退出 0 |

## Steps

### Step 0 — Bootstrap 与改动前全量基线（ pristine tree，任何 EDIT 之前）

1. 确认顶部 `# plan482: drift-check` 已运行并输出 `DRIFT_OK`（若因 `STOP #1` 或 `STOP #2` 失败，立即停止汇报，不要继续）。
2. 运行 Git workflow 一节的 `# plan482: bootstrap` 代码块，确认输出 `BOOTSTRAP_OK`。
3. 在**尚未应用任何 `s1` EDIT** 的原始树上**按下面顺序依次运行 3 个代码块**：`baseline-step0-tool` → `baseline-step0-agent` → `baseline-step0-run`（拆成三块是为了让每块最长约 80–90s，单块 shell 耗时远离 170s 上限；每块自包含，不依赖跨块环境变量）：
   - `baseline-step0-tool` 与 `baseline-step0-agent` 要求各自全包串行 `ok`（证明环境就绪；基线本来就红的话改完无法归因，触发 `STOP #6` 报告环境失败）。
   - `baseline-step0-run` 处理 `pkg/run` 已知环境失败（作者实测 5 个，全部在 `orchestration_llm_test.go`）。不硬编码必须等于那 5 个名字——而是把真实基线的 `--- FAIL:` 顶层测试名排序写入 `/private/tmp/fb482-$(basename "$PWD")-run-base.fails`，退出码写入 `.rc`，并断言 `rc ∈ {0,1}`、`build failed=0`、`test timed out=0`（防止把超时 panic 或编译失败当成「基线失败」——那种情况触发 `STOP #6`）。它会顺带复核前两块留下的 `.rc` 都是 `0`，打印汇总与 `.fails` 名单，末行输出 `STEP0_BASELINE_OK`。
   - 所有 `.log`/`.rc`/`.fails` 与 `-start-base` 文件都保存在 `/private/tmp` 下以 `$(basename "$PWD")` 区分 worktree 的文件名里，**跨 bash 块持久保留**直到 Done 最后的 `done-cleanup` 块删除（scratch `FOREBRAIN_HOME`/`GOTMPDIR` 才放在块内 `trap` 清理的目录里）。若发现自己在 Step 0 之前就改过代码（`git status --porcelain` 非空），三块都会直接拒绝并退出（`STOP #1`）。

```bash
# plan482: baseline-step0-tool
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s0tool.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
P=/private/tmp/fb482-$(basename "$PWD")
test -f "$P-start-base"
test "$(cat "$P-start-base")" = "$(git rev-parse HEAD)"
test -z "$(git status --porcelain)"
rm -f \
  "$P-tool-base.log" "$P-tool-base.rc" \
  "$P-agent-base.log" "$P-agent-base.rc" \
  "$P-run-base.log" "$P-run-base.rc" "$P-run-base.fails" \
  "$P-tool-step5.log" "$P-tool-step5.rc" \
  "$P-agent-step5.log" "$P-agent-step5.rc" \
  "$P-run-step5.log" "$P-run-step5.rc" "$P-run-step5.fails" \
  "$P-tool-after.log" "$P-tool-after.rc" \
  "$P-agent-after.log" "$P-agent-after.rc" \
  "$P-run-after.log" "$P-run-after.rc" "$P-run-after.fails"
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/tool -count=1 -timeout=120s > "$P-tool-base.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-tool-base.rc"
if [ "$rc" -ne 0 ]; then tail -60 "$P-tool-base.log" >&2; echo "baseline pkg/tool failed rc=$rc" >&2; exit 1; fi
test "$(grep -cE '^ok[[:space:]]' "$P-tool-base.log" || true)" = "1"
test "$(grep -c 'build failed' "$P-tool-base.log" || true)" = "0"
echo "STEP0_TOOL_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: baseline-step0-agent
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s0agent.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
P=/private/tmp/fb482-$(basename "$PWD")
test -f "$P-start-base"
test "$(cat "$P-start-base")" = "$(git rev-parse HEAD)"
test -z "$(git status --porcelain)"
test -f "$P-tool-base.rc"
test "$(cat "$P-tool-base.rc")" = "0"
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/agent -count=1 -timeout=120s > "$P-agent-base.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-agent-base.rc"
if [ "$rc" -ne 0 ]; then tail -60 "$P-agent-base.log" >&2; echo "baseline pkg/agent failed rc=$rc" >&2; exit 1; fi
test "$(grep -cE '^ok[[:space:]]' "$P-agent-base.log" || true)" = "1"
test "$(grep -c 'build failed' "$P-agent-base.log" || true)" = "0"
echo "STEP0_AGENT_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: baseline-step0-run
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s0run.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
P=/private/tmp/fb482-$(basename "$PWD")
test -f "$P-start-base"
test "$(cat "$P-start-base")" = "$(git rev-parse HEAD)"
test -z "$(git status --porcelain)"
test -f "$P-tool-base.rc"
test -f "$P-agent-base.rc"
test "$(cat "$P-tool-base.rc")" = "0"
test "$(cat "$P-agent-base.rc")" = "0"
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/run -count=1 -timeout=300s > "$P-run-base.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-run-base.rc"
awk '/^--- FAIL:/{print $3}' "$P-run-base.log" | LC_ALL=C sort > "$P-run-base.fails"
if [ "$rc" -ne 0 ] && [ "$rc" -ne 1 ]; then
  tail -60 "$P-run-base.log" >&2
  echo "unexpected baseline pkg/run rc=$rc (want 0 or 1)" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$P-run-base.log" || true)" = "0"
test "$(grep -c 'test timed out' "$P-run-base.log" || true)" = "0"
test "$(grep -c 'panic:' "$P-run-base.log" || true)" = "0"
for t in TestExecuteStopsATurnThatKeepsAskingTheModel TestExecuteLeavesABoundedTurnAlone TestExecuteModelCallLimitIsSentinel TestExecuteModelCallLimitReturnsUncommittedSteerToQueue; do
  if grep -q -x "$t" "$P-run-base.fails"; then
    echo "new 482 test name already in baseline fails: $t" >&2
    exit 1
  fi
done
echo "STEP0_TOOL_OK rc=$(cat "$P-tool-base.rc") (verified earlier block)"
echo "STEP0_AGENT_OK rc=$(cat "$P-agent-base.rc") (verified earlier block)"
echo "STEP0_RUN_BASELINE rc=$(cat "$P-run-base.rc") fails=$(wc -l < "$P-run-base.fails" | tr -d ' ') wall_s=$((t1 - t0))"
cat "$P-run-base.fails"
echo "STEP0_BASELINE_OK"
```

### Step 1 — Part A 红测试先行（group `s1-partA-red-test`，只改 1 个测试文件）

应用组 `s1-partA-red-test`（只有下面 1 个 EDIT 块，目标 `pkg/run/orchestration_llm_test.go`）。用普通文件编辑工具替换 `Find`（先确认 `count == 1`）。测试里嵌入现有具体 fake `noopLLM` 并只覆写 `Execute`，断言用 `strings.Contains` 字面量 `"the turn stopped asking the model: it hit the per-turn model call limit"`，**绝不引用** `ErrModelCallLimit` 或 `MaxModelCallsPerTurnFromEnv`（保证在 BASE 上编译通过）。fake 前 `limit+20 = 23` 次返回 `echo` 工具调用、第 24 次返回无工具调用的普通文本 `"final answer"`：在 BASE 无界循环里它会在第 24 次后自己 `endTurn` 正常收尾（`err == nil`、`model calls = 24`），因此 `<1s` 内通过普通断言失败，**不会超时、不需要注释任何生产代码**。若红签名不符，触发 `STOP #4`。

<!-- BEGIN EDIT id=a-red-runaway-test path=pkg/run/orchestration_llm_test.go group=s1-partA-red-test -->
Find:
```go
	if res.Usage == nil || res.Usage.InputTokens != 7000 {
		t.Fatalf("result usage = %+v, want the one request", res.Usage)
	}
}
```
Replace with:
```go
	if res.Usage == nil || res.Usage.InputTokens != 7000 {
		t.Fatalf("result usage = %+v, want the one request", res.Usage)
	}
}

// runawayToolLLM embeds noopLLM for llm.LLM satisfaction and overrides Execute.
// It asks for the tool on its first toolCalls calls and then returns a plain-text
// final answer, so an unbounded loop finishes on its own instead of hanging.
type runawayToolLLM struct {
	noopLLM
	mu        sync.Mutex
	calls     int
	toolCalls int
}

func (m *runawayToolLLM) Execute(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	if m.calls > m.toolCalls {
		msg := llm.AssistantMessage([]llm.ContentPart{llm.Text("final answer")})
		return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
	}
	msg := llm.AssistantMessage(nil, llm.ToolCall{
		ID: fmt.Sprintf("call-%d", m.calls), Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	return &llm.Result{Message: &msg, Usage: &llm.Usage{}}, nil
}

func (m *runawayToolLLM) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func TestExecuteStopsATurnThatKeepsAskingTheModel(t *testing.T) {
	const limit = 3
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	inner := &runawayToolLLM{toolCalls: limit + 20}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	const wantMsg = "the turn stopped asking the model: it hit the per-turn model call limit"
	if err == nil || !strings.Contains(err.Error(), wantMsg) {
		t.Fatalf("execute err = %v (model calls = %d), want error containing %q", err, inner.count(), wantMsg)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want exactly %d (never above limit)", got, limit)
	}
}
```
<!-- END EDIT -->

**Verify（预期行为红：内层 `go test` `rc=1`，Verify 块自身退出 0 并打印 `S1_RED_OK`）**：

期望精确结果：`go_test_rc=1`、`top_pass=0`、`top_fail=1`、`build failed` 计数 0、`test timed out` 计数 0、`panic:` 计数 0，失败行包含 `execute err = <nil> (model calls = 24), want error containing "the turn stopped asking the model: it hit the per-turn model call limit"`；`gofmt` 无输出；累计被改 tracked 文件恰好只有 `pkg/run/orchestration_llm_test.go` 且无未跟踪文件。任一不符触发 `STOP #4`。

```bash
# plan482: s1-partA-red
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s1.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l pkg/run/orchestration_llm_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
test "$(git diff --name-only | LC_ALL=C sort)" = "pkg/run/orchestration_llm_test.go"
test -z "$(git ls-files --others --exclude-standard)"
rc=0
go test -tags fts5 ./pkg/run -run '^TestExecuteStopsATurnThatKeepsAskingTheModel$' -count=1 -v -timeout=60s > "$D/test.log" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$D/test.log" || true)
top_fail=$(grep -cE '^--- FAIL:' "$D/test.log" || true)
if [ "$rc" -ne 1 ] || [ "$top_pass" != "0" ] || [ "$top_fail" != "1" ]; then
  tail -60 "$D/test.log" >&2
  echo "unexpected red signature rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/test.log" || true)" = "0"
test "$(grep -c 'panic:' "$D/test.log" || true)" = "0"
grep -Fq 'execute err = <nil> (model calls = 24), want error containing "the turn stopped asking the model: it hit the per-turn model call limit"' "$D/test.log"
grep -E '^--- FAIL: |^FAIL[[:space:]]' "$D/test.log"
grep -F 'execute err =' "$D/test.log"
echo "S1_RED_OK go_test_rc=$rc top_pass=$top_pass top_fail=$top_fail"
```

### Step 2 — Part A 生产实现与 env/回归测试（group `s2-partA-impl`）

应用组 `s2-partA-impl` 的全部 **5** 个 EDIT 块（按下列文档顺序）：
1. `pkg/tool/orchestration.go`：`const defaultMaxModelCallsPerTurn = 1000` + `MaxModelCallsPerTurnFromEnv()`；
2. `pkg/tool/orchestration_test.go`：`TestMaxModelCallsPerTurnFromEnv`（紧跟 `TestMaxToolConcurrencyFromEnv`）；
3. `pkg/run/orchestration_llm.go`：循环外 `modelCalls`/`modelCallLimit` 与循环头检查块（必须在 `ctx = w.state.ContextWithRuntimeSessionMode(ctx)` 与 `callCtx, abandonCall := context.WithCancelCause(ctx)` 之前，且包含未提交 steer `Rollback` 守卫——若 `Find` 无法落在这里，`STOP #5`）；
4. `pkg/run/orchestration_llm.go`：`ErrModelCallLimit` 声明（紧跟 `ErrTurnStoppedByRejection`）；
5. `pkg/run/orchestration_llm_test.go`：在 Step 1 新测试之后追加 3 个测试（正常回合不受上界影响、`errors.Is(err, ErrModelCallLimit)` 哨兵身份、未提交 steer 在撞顶时回到 `rt.Snapshot()` 队列而不 stranded）。

绝不把 `ErrModelCallLimit` 加进 `supervisor.go`/`goal.go`/`chat_turn.go`/`chat_session.go`/`server.go` 的取消分支（否则 `STOP #7`）。不要把检查移到 `callCtx` 之后（`STOP #5`）。

<!-- BEGIN EDIT id=a-tool-env-const-func path=pkg/tool/orchestration.go group=s2-partA-impl -->
Find:
```go
const defaultToolConcurrency = 10

type ToolCallPlan struct {
	ConcurrencySafe bool
	ToolNames       []string
}

func MaxToolConcurrencyFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultToolConcurrency
	}
	return n
}
```
Replace with:
```go
const defaultToolConcurrency = 10
const defaultMaxModelCallsPerTurn = 1000

type ToolCallPlan struct {
	ConcurrencySafe bool
	ToolNames       []string
}

func MaxToolConcurrencyFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultToolConcurrency
	}
	return n
}

// MaxModelCallsPerTurnFromEnv bounds how many provider requests one
// orchestration turn may make. A model that keeps asking for tools would
// otherwise loop forever: mid-turn compaction lifts the context-length limit
// that would eventually have stopped it, so the only remaining stop is a
// human pressing Esc — and a subagent has nobody watching it.
func MaxModelCallsPerTurnFromEnv() int {
	raw := strings.TrimSpace(os.Getenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN"))
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultMaxModelCallsPerTurn
	}
	return n
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=a-tool-env-test path=pkg/tool/orchestration_test.go group=s2-partA-impl -->
Find:
```go
func TestMaxToolConcurrencyFromEnv(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "4")
	if got := MaxToolConcurrencyFromEnv(); got != 4 {
		t.Fatalf("concurrency=%d", got)
	}
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "bad")
	if got := MaxToolConcurrencyFromEnv(); got != 10 {
		t.Fatalf("default concurrency=%d", got)
	}
}
```
Replace with:
```go
func TestMaxToolConcurrencyFromEnv(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "4")
	if got := MaxToolConcurrencyFromEnv(); got != 4 {
		t.Fatalf("concurrency=%d", got)
	}
	t.Setenv("FOREBRAIN_MAX_TOOL_USE_CONCURRENCY", "bad")
	if got := MaxToolConcurrencyFromEnv(); got != 10 {
		t.Fatalf("default concurrency=%d", got)
	}
}

func TestMaxModelCallsPerTurnFromEnv(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "")
	if got := MaxModelCallsPerTurnFromEnv(); got != 1000 {
		t.Fatalf("empty env limit = %d, want default 1000", got)
	}
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")
	if got := MaxModelCallsPerTurnFromEnv(); got != 3 {
		t.Fatalf("limit=%d, want 3", got)
	}
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", " 4 ")
	if got := MaxModelCallsPerTurnFromEnv(); got != 4 {
		t.Fatalf("trimmed limit=%d, want 4", got)
	}
	for _, raw := range []string{"bad", "0", "-2"} {
		t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", raw)
		if got := MaxModelCallsPerTurnFromEnv(); got != 1000 {
			t.Fatalf("raw=%q: limit=%d, want default 1000", raw, got)
		}
	}
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=a-run-loop-counter-check path=pkg/run/orchestration_llm.go group=s2-partA-impl -->
Find:
```go
		return resolved, nil
	}
	for {
		ctx = w.state.ContextWithRuntimeSessionMode(ctx)
```
Replace with:
```go
		return resolved, nil
	}
	// modelCalls counts the provider requests this turn has made. The loop
	// below only ends on its own when the model stops asking for tools, and a
	// mid-turn compaction lifts the context limit that would otherwise have
	// stopped a runaway — so the bound is what stands between a model that
	// keeps asking and an unbounded bill.
	modelCalls := 0
	modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()
	for {
		if modelCalls >= modelCallLimit {
			// A steer already committed (CommitNow makes Rollback a no-op) stays in
			// session and is flushed below so a delivered user message is never
			// missing from the transcript; an uncommitted delivery returns to the
			// queue for the next turn to resubmit and leaves the provisional
			// session tail, matching the failed-call unwind below. nil usage
			// because latestUsage is scoped to the loop body.
			if inFlightSteers != nil && inFlightSteers.Rollback() {
				session = session[:sessionBeforeSteers]
				inFlightSteers = nil
			}
			partialCapture.Set(session)
			transcript.flush(context.WithoutCancel(ctx), session, modelForTranscript(), nil)
			return nil, ErrModelCallLimit
		}
		modelCalls++
		ctx = w.state.ContextWithRuntimeSessionMode(ctx)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=a-run-sentinel path=pkg/run/orchestration_llm.go group=s2-partA-impl -->
Find:
```go
// ErrTurnStoppedByRejection is the resume outcome of a refusal without words:
// the refusal is recorded on the parked call and the turn ends there, waiting
// for the user to speak. Surfaces treat it as a user cancel — no error card,
// the run ends cancelled.
var ErrTurnStoppedByRejection = errors.New("the user refused a tool call and stopped the turn")
```
Replace with:
```go
// ErrTurnStoppedByRejection is the resume outcome of a refusal without words:
// the refusal is recorded on the parked call and the turn ends there, waiting
// for the user to speak. Surfaces treat it as a user cancel — no error card,
// the run ends cancelled.
var ErrTurnStoppedByRejection = errors.New("the user refused a tool call and stopped the turn")

// ErrModelCallLimit is what a turn ends on when it has asked the model as
// many times as MaxModelCallsPerTurnFromEnv allows and the model is still
// asking for tools. Unlike a refusal this is not the mechanism working — it
// is a runaway, so surfaces show it as an error and the run fails. Everything
// the turn produced is already in the transcript: the loop flushes after each
// block, and the bound flushes once more before it returns.
var ErrModelCallLimit = errors.New("the turn stopped asking the model: it hit the per-turn model call limit")
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=a-run-extra-tests path=pkg/run/orchestration_llm_test.go group=s2-partA-impl -->
Find:
```go
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want exactly %d (never above limit)", got, limit)
	}
}
```
Replace with:
```go
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want exactly %d (never above limit)", got, limit)
	}
}

func TestExecuteLeavesABoundedTurnAlone(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	batch := llm.AssistantMessage(nil, llm.ToolCall{
		ID: "call-1", Type: llm.ToolTypeFunction,
		Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
	})
	answer := llm.AssistantMessage([]llm.ContentPart{llm.Text("answer")})
	inner := &scriptedRoundLLM{results: []*llm.Result{{Message: &batch}, {Message: &answer}}}

	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res == nil || res.Message == nil || res.Message.TextContent() != "answer" {
		t.Fatalf("result = %+v, want the answer the model gave on the second call", res)
	}
}

func TestExecuteModelCallLimitIsSentinel(t *testing.T) {
	const limit = 3
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "3")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	inner := &runawayToolLLM{toolCalls: limit + 20}
	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		context.Background(), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if !errors.Is(err, ErrModelCallLimit) {
		t.Fatalf("execute err = %v, want errors.Is ErrModelCallLimit", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if got := inner.count(); got != limit {
		t.Fatalf("model calls = %d, want %d", got, limit)
	}
}

func TestExecuteModelCallLimitReturnsUncommittedSteerToQueue(t *testing.T) {
	t.Setenv("FOREBRAIN_MAX_MODEL_CALLS_PER_TURN", "1")

	st := toolpkg.NewState(t.TempDir())
	st.RegisterToolMeta(event.ToolMeta{Name: "echo", ReadOnly: true, ConcurrencySafe: true})
	echo, err := llm.NewTool("echo", "echoes its input", func(context.Context, *struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("echo tool: %v", err)
	}

	rt := NewTurnInputRuntime()
	calls := 0
	inner := llmExecFunc(func(context.Context, []llm.Message, []*llm.Tool) (*llm.Result, error) {
		calls++
		if calls == 1 {
			rt.Enqueue(TurnInputModeSteer, []llm.ContentPart{llm.Text("queued mid-turn")})
			msg := llm.AssistantMessage(nil, llm.ToolCall{
				ID: "call-1", Type: llm.ToolTypeFunction,
				Function: llm.FunctionCall{Name: "echo", Arguments: `{}`},
			})
			return &llm.Result{Message: &msg}, nil
		}
		return nil, errors.New("model called again after hitting the limit")
	})

	res, err := wrapToolOrchestrationLLM(inner, st).Execute(
		WithTurnInputRuntime(context.Background(), rt), []llm.Message{llm.UserMessage(llm.Text("go"))}, []*llm.Tool{echo},
	)
	if !errors.Is(err, ErrModelCallLimit) {
		t.Fatalf("execute err = %v, want ErrModelCallLimit", err)
	}
	if res != nil {
		t.Fatalf("result = %+v, want nil when the turn hit the bound", res)
	}
	if calls != 1 {
		t.Fatalf("model calls = %d, want 1", calls)
	}
	snap := rt.Snapshot()
	if len(snap) != 1 || llm.TextContent(snap[0].Parts...) != "queued mid-turn" {
		t.Fatalf("queue snapshot = %+v, want the uncommitted steer back in pending", snap)
	}
}
```
<!-- END EDIT -->

**Verify 2a（`pkg/tool` env 读取，串行单包）**：期望退出 0，末行 `S2_TOOL_GREEN_OK top_pass=2 top_fail=0`，`TestMaxModelCallsPerTurnFromEnv` 与 `TestMaxToolConcurrencyFromEnv` 各 `--- PASS` 1 次。失败触发 `STOP #6`。

```bash
# plan482: s2-partA-tool-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s2t.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l pkg/tool/orchestration.go pkg/tool/orchestration_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
want='pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go
pkg/tool/orchestration.go
pkg/tool/orchestration_test.go'
test "$(git diff --name-only | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
rc=0
go test -tags fts5 ./pkg/tool -run '^(TestMaxModelCallsPerTurnFromEnv|TestMaxToolConcurrencyFromEnv)$' -count=1 -v -timeout=60s > "$D/test.log" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$D/test.log" || true)
top_fail=$(grep -cE '^--- FAIL:' "$D/test.log" || true)
if [ "$rc" -ne 0 ] || [ "$top_pass" != "2" ] || [ "$top_fail" != "0" ]; then
  tail -60 "$D/test.log" >&2
  echo "S2 tool verify failed rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
test "$(grep -cE '^--- PASS: TestMaxModelCallsPerTurnFromEnv ' "$D/test.log" || true)" = "1"
test "$(grep -cE '^--- PASS: TestMaxToolConcurrencyFromEnv ' "$D/test.log" || true)" = "1"
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/test.log" || true)" = "0"
echo "S2_TOOL_GREEN_OK top_pass=$top_pass top_fail=$top_fail"
```

**Verify 2b（`pkg/run` Part A 新测试 4 个 + 既有循环/steer 回归 6 个，共 10 个顶层测试）**：期望退出 0，末行 `S2_RUN_GREEN_OK top_pass=10 top_fail=0`，4 个新测试各 `--- PASS` 1 次。若 `TestRetractedInFlightSteerIsResentWithoutIt` 或 `TestInterruptToSendStopsTheCallAndContinuesTheTurn` 挂掉，优先检查检查块是否误放进循环体中部（`STOP #5`/`STOP #6`）。

```bash
# plan482: s2-partA-run-verify
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s2r.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
rc=0
go test -tags fts5 ./pkg/run -run '^(TestExecuteStopsATurnThatKeepsAskingTheModel|TestExecuteLeavesABoundedTurnAlone|TestExecuteModelCallLimitIsSentinel|TestExecuteModelCallLimitReturnsUncommittedSteerToQueue|TestOrchestrationReportsTheSettledRequestAndBillsEveryCall|TestToolOrchestrationConsumesPendingSteerBeforeNextSampling|TestCommittedSteerIsNotReturnedByALaterFailure|TestToolOrchestrationConsumesPendingSteerWhenTurnHasNoToolCall|TestRetractedInFlightSteerIsResentWithoutIt|TestInterruptToSendStopsTheCallAndContinuesTheTurn)$' -count=1 -v -timeout=60s > "$D/test.log" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$D/test.log" || true)
top_fail=$(grep -cE '^--- FAIL:' "$D/test.log" || true)
if [ "$rc" -ne 0 ] || [ "$top_pass" != "10" ] || [ "$top_fail" != "0" ]; then
  tail -80 "$D/test.log" >&2
  echo "S2 run verify failed rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
for t in TestExecuteStopsATurnThatKeepsAskingTheModel TestExecuteLeavesABoundedTurnAlone TestExecuteModelCallLimitIsSentinel TestExecuteModelCallLimitReturnsUncommittedSteerToQueue; do
  test "$(grep -cE "^--- PASS: $t " "$D/test.log" || true)" = "1"
done
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/test.log" || true)" = "0"
test "$(grep -cE '^ok[[:space:]]' "$D/test.log" || true)" = "1"
echo "S2_RUN_GREEN_OK top_pass=$top_pass top_fail=$top_fail"
```

### Step 3 — Part B 红测试先行（group `s3-partB-red-test`，只改 `pkg/agent/agent_test.go`）

应用组 `s3-partB-red-test`（下面 1 个 EDIT 块）。测试在 `package agent_test` 里只用 BASE 导出符号（`mustNew`、`mustTool`、`a.AddTool`、`a.Run`、`textResult`、`toolCallResult`），`strings.Contains` 匹配字面量 `"agent stopped: it hit the maximum iteration count"`，**不引用** `agent.ErrMaxIterations` 或 `maxIterations`，零新增 import，因此在本组纯测试改动后能在当前树上编译。

fake 前 `1000+20 = 1020` 次返回工具调用，第 `1021` 次返回纯文本 `"done"`。在当前（Part B 尚无界）树上它会跑满 `1021` 次模型调用后以 `err == nil` 自行结束，`Run err = <nil> (model calls = 1021)` 断言立即失败（实测测试本身 `0.01s`）。`stubLLM` 只给单个 tool 响应会永久重复导致超时，这里刻意不用它。若红签名不符触发 `STOP #4`。

<!-- BEGIN EDIT id=b-red-runaway-test path=pkg/agent/agent_test.go group=s3-partB-red-test -->
Find:
```go
func TestRun_ToolCall_ToolErrors_AgentContinues(t *testing.T) {
	// A tool that errors produces an error message in the conversation rather
	// than terminating the agent loop.
	errTool := mustTool(t, "fail_tool", func(_ context.Context, _ *struct{}) (string, error) {
		return "", errors.New("tool broke")
	})

	stub := &stubLLM{
		responses: []*llm.Result{
			toolCallResult("fail_tool", "call-1", "{}"),
			textResult("recovered"),
		},
		errs: []error{nil, nil},
	}

	a := mustNew(t, stub, "agent", "desc")
	if err := a.AddTool(errTool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("break it"))
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.TextContent() != "recovered" {
		t.Fatalf("expected %q, got %q", "recovered", result.TextContent())
	}
}
```
Replace with:
```go
func TestRun_ToolCall_ToolErrors_AgentContinues(t *testing.T) {
	// A tool that errors produces an error message in the conversation rather
	// than terminating the agent loop.
	errTool := mustTool(t, "fail_tool", func(_ context.Context, _ *struct{}) (string, error) {
		return "", errors.New("tool broke")
	})

	stub := &stubLLM{
		responses: []*llm.Result{
			toolCallResult("fail_tool", "call-1", "{}"),
			textResult("recovered"),
		},
		errs: []error{nil, nil},
	}

	a := mustNew(t, stub, "agent", "desc")
	if err := a.AddTool(errTool); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("break it"))
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if result.TextContent() != "recovered" {
		t.Fatalf("expected %q, got %q", "recovered", result.TextContent())
	}
}

// runawayThenAnswerLLM asks for a tool on its first toolCalls calls and then
// answers in plain text. On an unbounded loop it finishes by itself after
// toolCalls+1 model calls (err == nil), so tests fail fast instead of hanging.
// Execute runs sequentially on the Run goroutine in handleAgentIteration.
type runawayThenAnswerLLM struct {
	calls     int
	toolCalls int
}

func (m *runawayThenAnswerLLM) Execute(_ context.Context, _ []llm.Message, _ []*llm.Tool) (*llm.Result, error) {
	m.calls++
	if m.calls <= m.toolCalls {
		return toolCallResult("spin", "call-spin", "{}"), nil
	}
	return textResult("done"), nil
}

func TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations(t *testing.T) {
	const limit = 1000
	spin := mustTool(t, "spin", func(_ context.Context, _ *struct{}) (string, error) {
		return "again", nil
	})

	inner := &runawayThenAnswerLLM{toolCalls: limit + 20}
	a := mustNew(t, inner, "agent", "desc")
	if err := a.AddTool(spin); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("spin"))
	const wantMsg = "agent stopped: it hit the maximum iteration count"
	if err == nil || !strings.Contains(err.Error(), wantMsg) {
		t.Fatalf("Run err = %v (model calls = %d), want error containing %q", err, inner.calls, wantMsg)
	}
	if result != nil {
		t.Fatalf("result = %+v, want nil when the loop hit the bound", result)
	}
	if got := inner.calls; got != limit {
		t.Fatalf("llm calls = %d, want exactly %d (check fires before the next call)", got, limit)
	}
}
```
<!-- END EDIT -->

**Verify 3a（预期行为红：`pkg/agent` 内层 `go test` `rc=1`，Verify 块自身退出 0）**：期望 `go_test_rc=1`、`top_pass=0`、`top_fail=1`、`build failed=0`、`test timed out=0`、`panic:` 计数 0，失败行含 `Run err = <nil> (model calls = 1021), want error containing "agent stopped: it hit the maximum iteration count"`；累计改动 tracked 文件恰好 5 个、无未跟踪文件。不符触发 `STOP #4`。

```bash
# plan482: s3-partB-red
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s3r.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l pkg/agent/agent_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
want='pkg/agent/agent_test.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go
pkg/tool/orchestration.go
pkg/tool/orchestration_test.go'
test "$(git diff --name-only | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
rc=0
go test -tags fts5 ./pkg/agent -run '^TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations$' -count=1 -v -timeout=60s > "$D/test.log" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$D/test.log" || true)
top_fail=$(grep -cE '^--- FAIL:' "$D/test.log" || true)
if [ "$rc" -ne 1 ] || [ "$top_pass" != "0" ] || [ "$top_fail" != "1" ]; then
  tail -60 "$D/test.log" >&2
  echo "unexpected Part B red signature rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/test.log" || true)" = "0"
test "$(grep -c 'panic:' "$D/test.log" || true)" = "0"
grep -Fq 'Run err = <nil> (model calls = 1021), want error containing "agent stopped: it hit the maximum iteration count"' "$D/test.log"
grep -E '^--- FAIL: |^FAIL[[:space:]]' "$D/test.log"
grep -F 'Run err =' "$D/test.log"
echo "S3_RED_OK go_test_rc=$rc top_pass=$top_pass top_fail=$top_fail"
```

**Verify 3b（红步期间复证 Part A 测试与 `pkg/agent` 既有工具测试仍全绿）**：两个包分开串行调用 `go test`。期望退出 0，末行 `S3_PARTA_STILL_GREEN_OK run_top_pass=4 run_top_fail=0 agent_existing_top_pass=2`。失败触发 `STOP #6`。

```bash
# plan482: s3-partA-still-green
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s3g.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
run_rc=0
go test -tags fts5 ./pkg/run -run '^(TestExecuteStopsATurnThatKeepsAskingTheModel|TestExecuteLeavesABoundedTurnAlone|TestExecuteModelCallLimitIsSentinel|TestExecuteModelCallLimitReturnsUncommittedSteerToQueue)$' -count=1 -v -timeout=60s > "$D/run.log" 2>&1 || run_rc=$?
run_top_pass=$(grep -cE '^--- PASS:' "$D/run.log" || true)
run_top_fail=$(grep -cE '^--- FAIL:' "$D/run.log" || true)
if [ "$run_rc" -ne 0 ] || [ "$run_top_pass" != "4" ] || [ "$run_top_fail" != "0" ]; then
  tail -60 "$D/run.log" >&2
  echo "Part A tests regressed during Step 3 rc=$run_rc" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$D/run.log" || true)" = "0"
agent_rc=0
go test -tags fts5 ./pkg/agent -run '^(TestRun_ToolCall_Success|TestRun_ToolCall_ToolErrors_AgentContinues)$' -count=1 -v -timeout=60s > "$D/agent.log" 2>&1 || agent_rc=$?
agent_top_pass=$(grep -cE '^--- PASS:' "$D/agent.log" || true)
agent_top_fail=$(grep -cE '^--- FAIL:' "$D/agent.log" || true)
if [ "$agent_rc" -ne 0 ] || [ "$agent_top_pass" != "2" ] || [ "$agent_top_fail" != "0" ]; then
  tail -60 "$D/agent.log" >&2
  echo "existing agent tool tests failed in Step 3 rc=$agent_rc" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$D/agent.log" || true)" = "0"
echo "S3_PARTA_STILL_GREEN_OK run_top_pass=$run_top_pass run_top_fail=$run_top_fail agent_existing_top_pass=$agent_top_pass"
```

### Step 4 — Part B 生产实现（group `s4-partB-impl`）

应用组 `s4-partB-impl` 的全部 **4** 个 EDIT 块（按文档顺序）：
1. `pkg/agent/agent.go`：import 块与 `// Agent runs...` 之间插入 `const maxIterations = 1000`；
2. `pkg/agent/agent.go`：`iteration++` 之后、`a.tracer.Trace(AgentIterationEvent{` 之前插入 `if iteration > maxIterations` 检查（位置偏离则 `STOP #5`）；
3. `pkg/agent/errors.go`：`var (...)` 块内 `ErrSessionSaveFailed` 后追加 `ErrMaxIterations`；
4. `pkg/agent/agent_test.go`：在 `s3` 测试后追加 `TestRun_MaxIterationsSentinel`（用导出符号 `agent.ErrMaxIterations` 做 `errors.Is` 哨兵身份断言，放在实现组所以编译不破坏 BASE 红测试）。

<!-- BEGIN EDIT id=b-agent-const path=pkg/agent/agent.go group=s4-partB-impl -->
Find:
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// Agent runs a chat loop using an llm.LLM and optional tools.
```
Replace with:
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
)

// maxIterations bounds one Run. handleAgentIteration makes exactly one LLM
// call, and Run only stops on its own when that call comes back without tool
// calls, so a model that keeps asking for tools loops forever without it.
const maxIterations = 1000

// Agent runs a chat loop using an llm.LLM and optional tools.
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=b-agent-check path=pkg/agent/agent.go group=s4-partB-impl -->
Find:
```go
	for {
		iteration++
		a.tracer.Trace(AgentIterationEvent{
```
Replace with:
```go
	for {
		iteration++
		if iteration > maxIterations {
			return nil, ErrMaxIterations
		}
		a.tracer.Trace(AgentIterationEvent{
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=b-errors-sentinel path=pkg/agent/errors.go group=s4-partB-impl -->
Find:
```go
	// ErrSessionSaveFailed is returned when the memory save after a successful run fails.
	ErrSessionSaveFailed = errors.New("session save failed")
)
```
Replace with:
```go
	// ErrSessionSaveFailed is returned when the memory save after a successful run fails.
	ErrSessionSaveFailed = errors.New("session save failed")
	// ErrMaxIterations is returned when the agent loop hits maxIterations
	// without the model ever answering without tool calls.
	ErrMaxIterations = errors.New("agent stopped: it hit the maximum iteration count")
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=b-sentinel-test path=pkg/agent/agent_test.go group=s4-partB-impl -->
Find:
```go
	if got := inner.calls; got != limit {
		t.Fatalf("llm calls = %d, want exactly %d (check fires before the next call)", got, limit)
	}
}
```
Replace with:
```go
	if got := inner.calls; got != limit {
		t.Fatalf("llm calls = %d, want exactly %d (check fires before the next call)", got, limit)
	}
}

func TestRun_MaxIterationsSentinel(t *testing.T) {
	const limit = 1000
	spin := mustTool(t, "spin", func(_ context.Context, _ *struct{}) (string, error) {
		return "again", nil
	})

	inner := &runawayThenAnswerLLM{toolCalls: limit + 20}
	a := mustNew(t, inner, "agent", "desc")
	if err := a.AddTool(spin); err != nil {
		t.Fatalf("AddTool: %v", err)
	}

	result, err := a.Run(context.Background(), llm.Text("spin"))
	if !errors.Is(err, agent.ErrMaxIterations) {
		t.Fatalf("Run err = %v, want agent.ErrMaxIterations", err)
	}
	if result != nil {
		t.Fatalf("result = %+v, want nil when the loop hit the bound", result)
	}
	if got := inner.calls; got != limit {
		t.Fatalf("llm calls = %d, want %d", got, limit)
	}
}
```
<!-- END EDIT -->

**Verify 4a（`pkg/agent` 全部 `TestRun_*` 聚焦测试）**：现有 8 个 `TestRun_*` + 新增 2 个 = 恰好 **10** 个顶层测试全 PASS。期望退出 0，末行 `S4_AGENT_RUN_GREEN_OK top_pass=10 top_fail=0`，累计修改 tracked 文件恰好 7 个且无未跟踪文件（7 文件 `gofmt -l` 为空）。失败触发 `STOP #6`。

```bash
# plan482: s4-partB-focused
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s4f.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
want='pkg/agent/agent.go
pkg/agent/agent_test.go
pkg/agent/errors.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go
pkg/tool/orchestration.go
pkg/tool/orchestration_test.go'
test "$(git diff --name-only | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
rc=0
go test -tags fts5 ./pkg/agent -run '^TestRun_' -count=1 -v -timeout=60s > "$D/test.log" 2>&1 || rc=$?
top_pass=$(grep -cE '^--- PASS:' "$D/test.log" || true)
top_fail=$(grep -cE '^--- FAIL:' "$D/test.log" || true)
if [ "$rc" -ne 0 ] || [ "$top_pass" != "10" ] || [ "$top_fail" != "0" ]; then
  tail -80 "$D/test.log" >&2
  echo "S4 focused TestRun verify failed rc=$rc top_pass=$top_pass top_fail=$top_fail" >&2
  exit 1
fi
test "$(grep -cE '^--- PASS: TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations ' "$D/test.log" || true)" = "1"
test "$(grep -cE '^--- PASS: TestRun_MaxIterationsSentinel ' "$D/test.log" || true)" = "1"
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/test.log" || true)" = "0"
test "$(grep -cE '^ok[[:space:]]' "$D/test.log" || true)" = "1"
echo "S4_AGENT_RUN_GREEN_OK top_pass=$top_pass top_fail=$top_fail"
```

**Verify 4b（`pkg/agent` 全包 `ok`）**：期望退出 0，`^ok` 行 1 条、顶层 `--- FAIL` 0 条，末行 `S4_AGENT_FULL_OK`。失败触发 `STOP #6`。

```bash
# plan482: s4-partB-full-pkg
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s4p.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/agent -count=1 -timeout=120s > "$D/test.log" 2>&1 || rc=$?
t1=$(date +%s)
if [ "$rc" -ne 0 ]; then
  tail -80 "$D/test.log" >&2
  echo "pkg/agent full package failed rc=$rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$D/test.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$D/test.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/test.log" || true)" = "0"
test "$(grep -cF 'const maxIterations = 1000' pkg/agent/agent.go || true)" = "1"
test "$(grep -cF 'return nil, ErrMaxIterations' pkg/agent/agent.go || true)" = "1"
test "$(grep -cF 'ErrMaxIterations = errors.New' pkg/agent/errors.go || true)" = "1"
echo "S4_AGENT_FULL_OK wall_s=$((t1 - t0))"
```

### Step 5 — 提交前全量门禁（全部在提交前跑绿，串行逐包）

只有下面 **6** 个代码块全部退出 0 且各自成功标记齐全，才允许进入 Step 6 提交（任何一块失败触发 `STOP #6`，绝不先提交再修）：

1. `step5-run-sameset`：`pkg/run` 全包结果与 Step 0 的 `$P-run-base.fails` / `.rc` 做 SAME-SET 比较（`diff` 为空、`rc` 相等、`build failed=0`、`test timed out=0`、4 个新 `pkg/run` 测试名不在两边 `.fails` 里）。产物写 `$P-run-step5.{log,rc,fails}`。
2. `step5-tool-full`：`pkg/tool` 全包串行 `ok`。若且唯若全包只因 `TestShellLedgerCancelledCommandStillRecorded` 或 `TestStandaloneShellDiffBudgetOnManyFiles` 计时敏感测试失败，可先把这两个名字单独 `-run` 用 `-count=3` 复跑诊断并记录，但本块判据仍是**随后一次串行全包 `./pkg/tool` 退出 0 且 `^ok`**（重新执行本块即可覆盖写干净 `.log`/`.rc`），不通过绝不放行。
3. `step5-agent-full`：`pkg/agent` 全包串行 `ok`。
4. `step5-race-focused`：`./pkg/run -race` 跑 10 个聚焦新测试 + 既有循环/steer 测试（不跑全包 race，避免 5 个环境失败与过长时间）；并串行加跑 `./pkg/agent -race` 的 2 个新测试（验证 `runawayThenAnswerLLM.calls` 计数在 race 下干净）。
5. `step5-arch-vet-fmt`：`pkg/architecture` **全包 `ok`**（不需要 `/tmp/arch-before.txt` 或任何 FAIL 名单比对——`dda7c965` 基线实测全 `ok`）、`go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent` 退出 0、7 文件 `gofmt -l` 输出为空。
6. `step5-static-checks`：精确内容锚计数、检查点行号先后关系、5 个取消分支行原样保留且全 `pkg/` 引用新哨兵的文件恰好是那 5 个实现/测试文件、`pkg/agent` 非测试零 env 读取零 `pkg/tool` import、3 个测试文件未新增 `t.Parallel()`（`orchestration_test.go`/`agent_test.go` 仍为 0，`orchestration_llm_test.go` 仍为基线 2）。

```bash
# plan482: step5-run-sameset
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s5run.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
test -f "$P-run-base.fails"
test -f "$P-run-base.rc"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/run -count=1 -timeout=300s > "$P-run-step5.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-run-step5.rc"
awk '/^--- FAIL:/{print $3}' "$P-run-step5.log" | LC_ALL=C sort > "$P-run-step5.fails"
base_rc=$(cat "$P-run-base.rc")
if [ "$rc" != "$base_rc" ]; then
  echo "pkg/run rc changed vs baseline: base=$base_rc after=$rc" >&2
  exit 1
fi
if ! diff -u "$P-run-base.fails" "$P-run-step5.fails"; then
  echo "pkg/run failing test set changed vs Step 0 baseline" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$P-run-step5.log" || true)" = "0"
test "$(grep -c 'test timed out' "$P-run-step5.log" || true)" = "0"
test "$(grep -c 'panic:' "$P-run-step5.log" || true)" = "0"
test "$(grep -c 'panic:' "$P-run-base.log" || true)" = "0"
for t in TestExecuteStopsATurnThatKeepsAskingTheModel TestExecuteLeavesABoundedTurnAlone TestExecuteModelCallLimitIsSentinel TestExecuteModelCallLimitReturnsUncommittedSteerToQueue; do
  if grep -q -x "$t" "$P-run-step5.fails"; then echo "new 482 test failing: $t" >&2; exit 1; fi
  if grep -q -x "$t" "$P-run-base.fails"; then echo "new 482 test name in baseline fails: $t" >&2; exit 1; fi
done
echo "STEP5_RUN_SAMESET_OK rc=$rc base_rc=$base_rc fails=$(wc -l < "$P-run-step5.fails" | tr -d ' ') wall_s=$((t1 - t0))"
```

```bash
# plan482: step5-tool-full
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s5t.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/tool -count=1 -timeout=120s > "$P-tool-step5.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-tool-step5.rc"
if [ "$rc" -ne 0 ]; then
  grep -E '^--- FAIL:' "$P-tool-step5.log" >&2 || true
  tail -60 "$P-tool-step5.log" >&2
  echo "full pkg/tool failed rc=$rc (see Step 5 item 2 timing-only rule before rerunning)" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$P-tool-step5.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$P-tool-step5.log" || true)" = "0"
test "$(grep -c 'build failed' "$P-tool-step5.log" || true)" = "0"
echo "STEP5_TOOL_FULL_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: step5-agent-full
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s5a.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/agent -count=1 -timeout=120s > "$P-agent-step5.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-agent-step5.rc"
if [ "$rc" -ne 0 ]; then
  tail -60 "$P-agent-step5.log" >&2
  echo "full pkg/agent failed rc=$rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$P-agent-step5.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$P-agent-step5.log" || true)" = "0"
test "$(grep -c 'build failed' "$P-agent-step5.log" || true)" = "0"
echo "STEP5_AGENT_FULL_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: step5-race-focused
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s5race.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
run_rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/run -race -run '^(TestExecuteStopsATurnThatKeepsAskingTheModel|TestExecuteLeavesABoundedTurnAlone|TestExecuteModelCallLimitIsSentinel|TestExecuteModelCallLimitReturnsUncommittedSteerToQueue|TestOrchestrationReportsTheSettledRequestAndBillsEveryCall|TestToolOrchestrationConsumesPendingSteerBeforeNextSampling|TestCommittedSteerIsNotReturnedByALaterFailure|TestToolOrchestrationConsumesPendingSteerWhenTurnHasNoToolCall|TestRetractedInFlightSteerIsResentWithoutIt|TestInterruptToSendStopsTheCallAndContinuesTheTurn)$' -count=1 -v -timeout=120s > "$D/run.log" 2>&1 || run_rc=$?
t1=$(date +%s)
run_pass=$(grep -cE '^--- PASS:' "$D/run.log" || true)
run_fail=$(grep -cE '^--- FAIL:' "$D/run.log" || true)
if [ "$run_rc" -ne 0 ] || [ "$run_pass" != "10" ] || [ "$run_fail" != "0" ]; then
  tail -80 "$D/run.log" >&2
  echo "pkg/run focused -race failed rc=$run_rc pass=$run_pass fail=$run_fail" >&2
  exit 1
fi
test "$(grep -c 'DATA RACE' "$D/run.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/run.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/run.log" || true)" = "0"
agent_rc=0
go test -tags fts5 ./pkg/agent -race -run '^(TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations|TestRun_MaxIterationsSentinel)$' -count=1 -v -timeout=60s > "$D/agent.log" 2>&1 || agent_rc=$?
t2=$(date +%s)
agent_pass=$(grep -cE '^--- PASS:' "$D/agent.log" || true)
agent_fail=$(grep -cE '^--- FAIL:' "$D/agent.log" || true)
if [ "$agent_rc" -ne 0 ] || [ "$agent_pass" != "2" ] || [ "$agent_fail" != "0" ]; then
  tail -60 "$D/agent.log" >&2
  echo "pkg/agent focused -race failed rc=$agent_rc pass=$agent_pass fail=$agent_fail" >&2
  exit 1
fi
test "$(grep -c 'DATA RACE' "$D/agent.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/agent.log" || true)" = "0"
echo "STEP5_RACE_OK run_race_pass=$run_pass run_race_wall_s=$((t1 - t0)) agent_race_pass=$agent_pass agent_race_wall_s=$((t2 - t1))"
```

```bash
# plan482: step5-arch-vet-fmt
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-s5av.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
vet_rc=0
go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent > "$D/vet.log" 2>&1 || vet_rc=$?
if [ "$vet_rc" -ne 0 ]; then
  cat "$D/vet.log" >&2
  echo "go vet failed rc=$vet_rc" >&2
  exit 1
fi
arch_rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s > "$D/arch.log" 2>&1 || arch_rc=$?
t1=$(date +%s)
if [ "$arch_rc" -ne 0 ]; then
  tail -80 "$D/arch.log" >&2
  echo "full pkg/architecture failed rc=$arch_rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$D/arch.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$D/arch.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/arch.log" || true)" = "0"
echo "STEP5_ARCH_VET_FMT_OK vet_rc=$vet_rc arch_ok=1 arch_wall_s=$((t1 - t0))"
```

```bash
# plan482: step5-static-checks
set -eu
expect_count() {
  n=$(grep -Fc "$2" "$3" || true)
  if [ "$n" != "$1" ]; then
    echo "static count mismatch: want=$1 got=$n file=$3 anchor=$2" >&2
    exit 1
  fi
}
expect_count 1 'const defaultMaxModelCallsPerTurn = 1000' pkg/tool/orchestration.go
expect_count 1 'func MaxModelCallsPerTurnFromEnv() int' pkg/tool/orchestration.go
expect_count 1 'FOREBRAIN_MAX_MODEL_CALLS_PER_TURN' pkg/tool/orchestration.go
expect_count 1 'modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()' pkg/run/orchestration_llm.go
expect_count 1 'modelCalls >= modelCallLimit' pkg/run/orchestration_llm.go
expect_count 1 'modelCalls++' pkg/run/orchestration_llm.go
expect_count 1 'return nil, ErrModelCallLimit' pkg/run/orchestration_llm.go
expect_count 1 'var ErrModelCallLimit = errors.New("the turn stopped asking the model: it hit the per-turn model call limit")' pkg/run/orchestration_llm.go
expect_count 1 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go
expect_count 1 'transcript.beginAttempt()' pkg/run/orchestration_llm.go
expect_count 1 'const maxIterations = 1000' pkg/agent/agent.go
expect_count 1 'return nil, ErrMaxIterations' pkg/agent/agent.go
expect_count 1 'ErrMaxIterations = errors.New("agent stopped: it hit the maximum iteration count")' pkg/agent/errors.go
expect_count 1 'iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)' pkg/agent/agent.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/supervisor.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/goal.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_turn.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_session.go
expect_count 1 'if errors.Is(agentErr, context.Canceled) || errors.Is(agentErr, run.ErrTurnStoppedByRejection) {' pkg/gateway/server.go
expect_count 1 'func TestMaxModelCallsPerTurnFromEnv(t *testing.T)' pkg/tool/orchestration_test.go
expect_count 1 'func TestExecuteStopsATurnThatKeepsAskingTheModel(t *testing.T)' pkg/run/orchestration_llm_test.go
expect_count 1 'func TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations(t *testing.T)' pkg/agent/agent_test.go
expect_count 0 't.Parallel()' pkg/tool/orchestration_test.go
expect_count 0 't.Parallel()' pkg/agent/agent_test.go
expect_count 2 't.Parallel()' pkg/run/orchestration_llm_test.go
sentinel_files=$(grep -rlE 'ErrModelCallLimit|ErrMaxIterations' pkg --include='*.go' | LC_ALL=C sort)
want_sentinel_files='pkg/agent/agent.go
pkg/agent/agent_test.go
pkg/agent/errors.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go'
if [ "$sentinel_files" != "$want_sentinel_files" ]; then
  echo "sentinel references outside expected 5 files:" >&2
  echo "$sentinel_files" >&2
  exit 1
fi
l_check=$(grep -nF 'if modelCalls >= modelCallLimit {' pkg/run/orchestration_llm.go | cut -d: -f1)
l_callctx=$(grep -nF 'callCtx, abandonCall := context.WithCancelCause(ctx)' pkg/run/orchestration_llm.go | cut -d: -f1)
test "$l_check" -lt "$l_callctx"
l_inc=$(grep -nF 'iteration++' pkg/agent/agent.go | cut -d: -f1)
l_bchk=$(grep -nF 'if iteration > maxIterations {' pkg/agent/agent.go | cut -d: -f1)
l_trace=$(grep -nF 'a.tracer.Trace(AgentIterationEvent{' pkg/agent/agent.go | cut -d: -f1)
test "$l_inc" -lt "$l_bchk"
test "$l_bchk" -lt "$l_trace"
n=$( ( { grep -rnE 'os\.(Getenv|LookupEnv)' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
test "$n" = "0"
n=$( ( { grep -rnF 'forebrain-harness/pkg/tool' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
test "$n" = "0"
echo "STEP5_STATIC_OK partA_check_line=$l_check partB_check_line=$l_bchk"
```

### Step 6 — 单笔提交（仅在 Step 5 六块全绿后执行）

先读一遍 `Git workflow` 的 footer 规则：如果你的 UI footer `Model@Effort` 不是 `qoqo/Kimi-K3.2-Flash@max`，把下面 heredoc 里 AND 本步末尾 grep 字面量（以及 Done `done-scope` 里的同名 grep 字面量）中的 `qoqo/Kimi-K3.2-Flash@max` **一并替换**成你的 `Model@Effort`。不要手写 `Signed-off-by`（`git commit -s` 会自动加）。本块预检 staged 区为空、工作区恰好只有 7 个目标文件改动且无未跟踪文件，再显式 `git add` 这 7 个路径提交，然后核对提交消息签名计数。提交后必须 `git status --porcelain` 完全为空（`plans/README.md` 不许碰）。失败触发 `STOP #9`。

```bash
# plan482: commit-all
set -eu
test -z "$(git diff --cached --name-only)"
want='pkg/agent/agent.go
pkg/agent/agent_test.go
pkg/agent/errors.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go
pkg/tool/orchestration.go
pkg/tool/orchestration_test.go'
test "$(git diff --name-only | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
msg=$(mktemp /private/tmp/fb-482-msg.XXXXXX)
D=$(mktemp -d /private/tmp/fb482-commit.XXXXXX)
trap 'rm -f "$msg"; rm -rf "$D"' EXIT HUP INT TERM
cat > "$msg" <<'EOF'
fix(run): bound model calls in orchestration and agent tool loops

A model that keeps requesting tools never ends either loop on its own, and
mid-turn compaction lifts the context-length stop, so an unattended subagent
can keep billing provider requests until someone presses Esc.

Part A reads FOREBRAIN_MAX_MODEL_CALLS_PER_TURN (default 1000; invalid or <=0
values fall back to the default) via tool.MaxModelCallsPerTurnFromEnv and
checks the counter at the top of toolOrchestrationLLM.Execute before call
cancellation state is bound. At the bound it rolls back uncommitted steers to
the queue, flushes the settled session with context.WithoutCancel, and
returns ErrModelCallLimit. Part B bounds Agent.Run at maxIterations = 1000
and returns ErrMaxIterations before tracing or sampling the refused
iteration. Neither sentinel is classified as user cancellation.

Verified with pre-fix behavioral red tests on BASE (string-literal matching,
no new symbol references), env parsing cases, focused loop/steer tests, race
detector on focused tests, full pkg/tool and pkg/agent ok, full pkg/run
SAME-SET failure set against Step 0 baseline, full pkg/architecture ok, and
go vet.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg"
git add \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go
test "$(git diff --cached --name-only | LC_ALL=C sort)" = "$want"
git commit -s -F "$msg"
git log -1 --format=%B > "$D/body"
test "$(grep -cE '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$D/body" || true)" = "1"
test "$(grep -cE '^Signed-off-by:' "$D/body" || true)" = "1"
test "$(grep -cE '^Executed-by:' "$D/body" || true)" = "1"
test "$(grep -cE '^Executed-by: qoqo/Kimi-K3.2-Flash@max$' "$D/body" || true)" = "1"
test "$(grep -c 'kmodel' "$D/body" || true)" = "0"
test -z "$(git status --porcelain)"
echo "COMMIT_OK sha=$(git rev-parse HEAD)"
```

## Test plan

新增 **7 个顶层测试函数**（分布在 3 个测试文件），全部用 `-tags fts5`、串行单包运行（具体 `-run` 命令见各 Step 代码块，不写在表格里）：

| 测试 | 文件 | 引入组 | 覆盖点与断言 |
|---|---|---|---|
| `TestExecuteStopsATurnThatKeepsAskingTheModel` | `pkg/run/orchestration_llm_test.go` | `s1-partA-red-test` | `limit=3`（`t.Setenv`），fake 前 23 次要工具、第 24 次回纯文本。BASE 上 `err == nil`、calls=24 → `strings.Contains` 字面量断言行为红；修好后 `err` 含确切哨兵文案、`res == nil`、calls 恰好 3（`<= limit` 且不多调一次） |
| `TestMaxModelCallsPerTurnFromEnv` | `pkg/tool/orchestration_test.go` | `s2-partA-impl` | `""`→1000；`"3"`→3；`" 4 "`→4；`"bad"`/`"0"`/`"-2"`→1000。`t.Setenv` 且无 `t.Parallel` |
| `TestExecuteLeavesABoundedTurnAlone` | `pkg/run/orchestration_llm_test.go` | `s2-partA-impl` | 正常回合（1 批工具 + 第 2 次给 `"answer"`）在上界 3 下照常 `err == nil` 并返回 `"answer"` |
| `TestExecuteModelCallLimitIsSentinel` | `pkg/run/orchestration_llm_test.go` | `s2-partA-impl` | `errors.Is(err, ErrModelCallLimit)` 哨兵身份 + `res == nil` + calls==3（放在哨兵声明同组，不参与 BASE 红编译） |
| `TestExecuteModelCallLimitReturnsUncommittedSteerToQueue` | `pkg/run/orchestration_llm_test.go` | `s2-partA-impl` | `limit=1`，第一次模型调用期间排入普通 steer（非 `sendNow`），工具边界取出但未提交（Execute 的 ctx 用 `WithTurnInputRuntime` 注入 `rt`，确保 steer 进入在途 `inFlight` 而非仅留 `pending`），循环头撞顶：断言 `ErrModelCallLimit`、`calls == 1`、steer 经 `Rollback` 回到 `rt.Snapshot()`（`len==1` 且文本完整） |
| `TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` | `pkg/agent/agent_test.go` | `s3-partB-red-test` | `limit=1000`，fake 前 1020 次要工具、第 1021 次回纯文本。BASE 上 `err == nil`、calls=1021 → 字面量断言行为红；修好后 `err` 含 `"agent stopped: it hit the maximum iteration count"`、`result == nil`、calls 恰好 1000 |
| `TestRun_MaxIterationsSentinel` | `pkg/agent/agent_test.go` | `s4-partB-impl` | 外部包用导出符号断言 `errors.Is(err, agent.ErrMaxIterations)`、`result == nil`、calls==1000 |

既有回归网（已并入上方聚焦 Verify 与 `-race` 代码块，不修改这些测试一行）：`TestMaxToolConcurrencyFromEnv`、`TestOrchestrationReportsTheSettledRequestAndBillsEveryCall`、`TestToolOrchestrationConsumesPendingSteerBeforeNextSampling`、`TestCommittedSteerIsNotReturnedByALaterFailure`、`TestToolOrchestrationConsumesPendingSteerWhenTurnHasNoToolCall`、`TestRetractedInFlightSteerIsResentWithoutIt`、`TestInterruptToSendStopsTheCallAndContinuesTheTurn`、既有 8 个 `TestRun_*`。

全量与结构回归：全 `pkg/tool`、全 `pkg/agent`、全 `pkg/architecture` 必须 `ok`；全 `pkg/run` 与 Step 0 失败集合和退出码 SAME-SET（在作者机器上即恰好仍是那 5 个环境失败，不新增、不减少）；不跑全 `pkg/tui`（约 236s 且与本改动无关），由 `go vet` 与 `pkg/architecture` 覆盖跨包编译/边界。

## Done criteria

全部满足才算完成（每条都由下方机器代码块断言，不靠肉眼估计）：

- [ ] 在已提交的干净 worktree 上跑完下方全部 `done-gates-*` 块：全 `pkg/tool` `ok`、全 `pkg/agent` `ok`、全 `pkg/architecture` `ok`（无 `/tmp/arch-before.txt`）、全 `pkg/run` SAME-SET（与 Step 0 基线 `.fails` `diff` 为空、`.rc` 相等、`build failed=0`、三处 SAME-SET 日志 `panic:` 计数均为 0、新 482 测试名不在 `.fails` 中）、`pkg/run` 与 `pkg/agent` 聚焦 `-race` `ok` 无 `DATA RACE`、`go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent` 退出 0、7 文件 `gofmt -l` 为空、静态锚/取消分类/`pkg/agent` Layer 0 边界全过。
- [ ] `done-scope` 退出 0 并打印 `DONE_SCOPE_OK`：先检查第 2 行 `BASE=...` 是否为顶部 `# plan482: drift-check` 打印的真实 `START_BASE`。
  - **literal `BASE` 替换规则**：下面 `done-scope` 块第 1 行是注释 `# plan482: done-scope`，第 2 行默认写 `BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117`。如果顶部 Drift 打印的 `START_BASE` 与这个默认值**不同**（例如本计划在后续串行链提交之上启动），必须先执行前把第 2 行改成 `BASE=<顶部打印的START_BASE>` 再跑；如果相同则原样运行。绝不把 `BASE` 填成 `002ae1f2` 或 `10a49b81`（它们早于前序链提交，会把不属于 482 的已提交文件算进 `git diff "$BASE" HEAD`）。
  - 同理，若你按 `Git workflow` 规则替换过 `Executed-by` 为自己 UI footer，本块与 Step 6 里的 `^Executed-by: qoqo/Kimi-K3.2-Flash@max$` grep 字面量也必须同步替换成你的真实 footer。
- [ ] 在以上 SAME-SET 检查**全部通过之后**，最后单独运行一次 `done-cleanup` 块清理 Step 0 / Step 5 / Done 留在 `/private/tmp` 的基线与门禁日志文件（清理前它会再复核一次 SAME-SET，绝不提前毁灭证据）。
- [ ] `plans/README.md`、本计划文件与 `plans/` 下所有内容一行未动（`done-scope` 断言 `git status --porcelain` 完全为空、`plans/` 在 `$BASE..HEAD` 零 diff）；不要写 `## Implementation Status`，交给 advisor/reviewer。

### Done 全绿门禁（在 Step 6 提交完成后依次执行 6 个 `done-gates-*` 块）

每个块自包含，单独用 `/bin/sh` 运行；`done-gates-run-sameset` 暖缓存约 80–90s（内层 `-timeout=300s`）、`done-gates-tool-full` 约 40–55s（内层 `-timeout=120s`）、`done-gates-race-focused` 约 5–30s。**外层 `shell` 调用必须显式给足 `timeout_ms`（`done-gates-run-sameset` 与 Step 0/Step 5 全量 `pkg/run` 块给 ≥ 420000 ms，含全量 `pkg/tool`/`pkg/agent` 的块给 ≥ 240000 ms），切勿用默认 120s 超时截杀合法测试**。失败触发 `STOP #6`。

```bash
# plan482: done-gates-run-sameset
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-drun.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
test -f "$P-run-base.fails"
test -f "$P-run-base.rc"
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/run -count=1 -timeout=300s > "$P-run-after.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-run-after.rc"
awk '/^--- FAIL:/{print $3}' "$P-run-after.log" | LC_ALL=C sort > "$P-run-after.fails"
base_rc=$(cat "$P-run-base.rc")
if [ "$rc" != "$base_rc" ]; then
  echo "pkg/run rc changed vs baseline: base=$base_rc after=$rc" >&2
  exit 1
fi
if ! diff -u "$P-run-base.fails" "$P-run-after.fails"; then
  echo "pkg/run failing test set changed vs Step 0 baseline" >&2
  exit 1
fi
test "$(grep -c 'build failed' "$P-run-after.log" || true)" = "0"
test "$(grep -c 'test timed out' "$P-run-after.log" || true)" = "0"
test "$(grep -c 'panic:' "$P-run-after.log" || true)" = "0"
test "$(grep -c 'panic:' "$P-run-base.log" || true)" = "0"
for t in TestExecuteStopsATurnThatKeepsAskingTheModel TestExecuteLeavesABoundedTurnAlone TestExecuteModelCallLimitIsSentinel TestExecuteModelCallLimitReturnsUncommittedSteerToQueue; do
  if grep -q -x "$t" "$P-run-after.fails"; then echo "new 482 test failing: $t" >&2; exit 1; fi
  if grep -q -x "$t" "$P-run-base.fails"; then echo "new 482 test name in baseline fails: $t" >&2; exit 1; fi
done
echo "DONE_RUN_SAMESET_OK rc=$rc base_rc=$base_rc fails=$(wc -l < "$P-run-after.fails" | tr -d ' ') wall_s=$((t1 - t0))"
```

```bash
# plan482: done-gates-tool-full
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-dtool.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/tool -count=1 -timeout=120s > "$P-tool-after.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-tool-after.rc"
if [ "$rc" -ne 0 ]; then
  grep -E '^--- FAIL:' "$P-tool-after.log" >&2 || true
  tail -60 "$P-tool-after.log" >&2
  echo "full pkg/tool failed in Done rc=$rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$P-tool-after.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$P-tool-after.log" || true)" = "0"
test "$(grep -c 'build failed' "$P-tool-after.log" || true)" = "0"
echo "DONE_TOOL_FULL_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: done-gates-agent-full
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-dagent.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
P=/private/tmp/fb482-$(basename "$PWD")
rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/agent -count=1 -timeout=120s > "$P-agent-after.log" 2>&1 || rc=$?
t1=$(date +%s)
printf '%s\n' "$rc" > "$P-agent-after.rc"
if [ "$rc" -ne 0 ]; then
  tail -60 "$P-agent-after.log" >&2
  echo "full pkg/agent failed in Done rc=$rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$P-agent-after.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$P-agent-after.log" || true)" = "0"
test "$(grep -c 'build failed' "$P-agent-after.log" || true)" = "0"
echo "DONE_AGENT_FULL_OK rc=$rc wall_s=$((t1 - t0))"
```

```bash
# plan482: done-gates-race-focused
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-drace.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
run_rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/run -race -run '^(TestExecuteStopsATurnThatKeepsAskingTheModel|TestExecuteLeavesABoundedTurnAlone|TestExecuteModelCallLimitIsSentinel|TestExecuteModelCallLimitReturnsUncommittedSteerToQueue|TestOrchestrationReportsTheSettledRequestAndBillsEveryCall|TestToolOrchestrationConsumesPendingSteerBeforeNextSampling|TestCommittedSteerIsNotReturnedByALaterFailure|TestToolOrchestrationConsumesPendingSteerWhenTurnHasNoToolCall|TestRetractedInFlightSteerIsResentWithoutIt|TestInterruptToSendStopsTheCallAndContinuesTheTurn)$' -count=1 -v -timeout=120s > "$D/run.log" 2>&1 || run_rc=$?
t1=$(date +%s)
run_pass=$(grep -cE '^--- PASS:' "$D/run.log" || true)
run_fail=$(grep -cE '^--- FAIL:' "$D/run.log" || true)
if [ "$run_rc" -ne 0 ] || [ "$run_pass" != "10" ] || [ "$run_fail" != "0" ]; then
  tail -80 "$D/run.log" >&2
  echo "Done pkg/run focused -race failed rc=$run_rc pass=$run_pass fail=$run_fail" >&2
  exit 1
fi
test "$(grep -c 'DATA RACE' "$D/run.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/run.log" || true)" = "0"
test "$(grep -c 'test timed out' "$D/run.log" || true)" = "0"
agent_rc=0
go test -tags fts5 ./pkg/agent -race -run '^(TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations|TestRun_MaxIterationsSentinel)$' -count=1 -v -timeout=60s > "$D/agent.log" 2>&1 || agent_rc=$?
t2=$(date +%s)
agent_pass=$(grep -cE '^--- PASS:' "$D/agent.log" || true)
agent_fail=$(grep -cE '^--- FAIL:' "$D/agent.log" || true)
if [ "$agent_rc" -ne 0 ] || [ "$agent_pass" != "2" ] || [ "$agent_fail" != "0" ]; then
  tail -60 "$D/agent.log" >&2
  echo "Done pkg/agent focused -race failed rc=$agent_rc pass=$agent_pass fail=$agent_fail" >&2
  exit 1
fi
test "$(grep -c 'DATA RACE' "$D/agent.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/agent.log" || true)" = "0"
echo "DONE_RACE_OK run_race_pass=$run_pass run_race_wall_s=$((t1 - t0)) agent_race_pass=$agent_pass agent_race_wall_s=$((t2 - t1))"
```

```bash
# plan482: done-gates-static-checks
set -eu
expect_count() {
  n=$(grep -Fc "$2" "$3" || true)
  if [ "$n" != "$1" ]; then
    echo "static count mismatch: want=$1 got=$n file=$3 anchor=$2" >&2
    exit 1
  fi
}
expect_count 1 'const defaultMaxModelCallsPerTurn = 1000' pkg/tool/orchestration.go
expect_count 1 'func MaxModelCallsPerTurnFromEnv() int' pkg/tool/orchestration.go
expect_count 1 'FOREBRAIN_MAX_MODEL_CALLS_PER_TURN' pkg/tool/orchestration.go
expect_count 1 'modelCallLimit := tool.MaxModelCallsPerTurnFromEnv()' pkg/run/orchestration_llm.go
expect_count 1 'modelCalls >= modelCallLimit' pkg/run/orchestration_llm.go
expect_count 1 'modelCalls++' pkg/run/orchestration_llm.go
expect_count 1 'return nil, ErrModelCallLimit' pkg/run/orchestration_llm.go
expect_count 1 'var ErrModelCallLimit = errors.New("the turn stopped asking the model: it hit the per-turn model call limit")' pkg/run/orchestration_llm.go
expect_count 1 'res, err := w.inner.Execute(callCtx, session, tools)' pkg/run/orchestration_llm.go
expect_count 1 'transcript.beginAttempt()' pkg/run/orchestration_llm.go
expect_count 1 'const maxIterations = 1000' pkg/agent/agent.go
expect_count 1 'return nil, ErrMaxIterations' pkg/agent/agent.go
expect_count 1 'ErrMaxIterations = errors.New("agent stopped: it hit the maximum iteration count")' pkg/agent/errors.go
expect_count 1 'iterationResult, err := a.handleAgentIteration(iterCtx, session, iteration, stats)' pkg/agent/agent.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/supervisor.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, ErrTurnStoppedByRejection) {' pkg/run/goal.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_turn.go
expect_count 1 'if errors.Is(err, context.Canceled) || errors.Is(err, run.ErrTurnStoppedByRejection) {' pkg/tui/chat_session.go
expect_count 1 'if errors.Is(agentErr, context.Canceled) || errors.Is(agentErr, run.ErrTurnStoppedByRejection) {' pkg/gateway/server.go
expect_count 1 'func TestMaxModelCallsPerTurnFromEnv(t *testing.T)' pkg/tool/orchestration_test.go
expect_count 1 'func TestExecuteStopsATurnThatKeepsAskingTheModel(t *testing.T)' pkg/run/orchestration_llm_test.go
expect_count 1 'func TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations(t *testing.T)' pkg/agent/agent_test.go
expect_count 0 't.Parallel()' pkg/tool/orchestration_test.go
expect_count 0 't.Parallel()' pkg/agent/agent_test.go
expect_count 2 't.Parallel()' pkg/run/orchestration_llm_test.go
sentinel_files=$(grep -rlE 'ErrModelCallLimit|ErrMaxIterations' pkg --include='*.go' | LC_ALL=C sort)
want_sentinel_files='pkg/agent/agent.go
pkg/agent/agent_test.go
pkg/agent/errors.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go'
if [ "$sentinel_files" != "$want_sentinel_files" ]; then
  echo "sentinel references outside expected 5 files:" >&2
  echo "$sentinel_files" >&2
  exit 1
fi
l_check=$(grep -nF 'if modelCalls >= modelCallLimit {' pkg/run/orchestration_llm.go | cut -d: -f1)
l_callctx=$(grep -nF 'callCtx, abandonCall := context.WithCancelCause(ctx)' pkg/run/orchestration_llm.go | cut -d: -f1)
test "$l_check" -lt "$l_callctx"
l_inc=$(grep -nF 'iteration++' pkg/agent/agent.go | cut -d: -f1)
l_bchk=$(grep -nF 'if iteration > maxIterations {' pkg/agent/agent.go | cut -d: -f1)
l_trace=$(grep -nF 'a.tracer.Trace(AgentIterationEvent{' pkg/agent/agent.go | cut -d: -f1)
test "$l_inc" -lt "$l_bchk"
test "$l_bchk" -lt "$l_trace"
n=$( ( { grep -rnE 'os\.(Getenv|LookupEnv)' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
test "$n" = "0"
n=$( ( { grep -rnF 'forebrain-harness/pkg/tool' pkg/agent --include='*.go' | grep -v '_test.go'; } || true ) | wc -l | tr -d ' ' )
test "$n" = "0"
echo "DONE_STATIC_OK partA_check_line=$l_check partB_check_line=$l_bchk"
```

```bash
# plan482: done-gates-arch-vet-fmt
set -eu
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1 GOPROXY=off
D=$(mktemp -d /private/tmp/fb482-dav.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
export FOREBRAIN_HOME="$D/home" GOTMPDIR="$D/gotmp"
mkdir -p "$FOREBRAIN_HOME" "$GOTMPDIR"
gofmt -l \
  pkg/tool/orchestration.go pkg/tool/orchestration_test.go \
  pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go \
  pkg/agent/agent.go pkg/agent/errors.go pkg/agent/agent_test.go > "$D/fmt.txt"
test ! -s "$D/fmt.txt"
vet_rc=0
go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/agent > "$D/vet.log" 2>&1 || vet_rc=$?
if [ "$vet_rc" -ne 0 ]; then
  cat "$D/vet.log" >&2
  echo "Done go vet failed rc=$vet_rc" >&2
  exit 1
fi
arch_rc=0
t0=$(date +%s)
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s > "$D/arch.log" 2>&1 || arch_rc=$?
t1=$(date +%s)
if [ "$arch_rc" -ne 0 ]; then
  tail -80 "$D/arch.log" >&2
  echo "Done full pkg/architecture failed rc=$arch_rc" >&2
  exit 1
fi
test "$(grep -cE '^ok[[:space:]]' "$D/arch.log" || true)" = "1"
test "$(grep -cE '^--- FAIL:' "$D/arch.log" || true)" = "0"
test "$(grep -c 'build failed' "$D/arch.log" || true)" = "0"
echo "DONE_ARCH_VET_FMT_OK vet_rc=$vet_rc arch_ok=1 arch_wall_s=$((t1 - t0))"
```

### Done 提交范围、提交消息与计划文件零改动检查（`done-scope`）

在 6 个 `done-gates-*` 全部通过后运行下面这个单块。再次提醒按顶部规则检查第 2 行 `BASE=` 是否已替换为真实 `START_BASE`（默认 `dda7c965f7b75f12c9511ffa59ea377e15d71117`）。期望退出 0 且只打印一行成功标记 `DONE_SCOPE_OK base=<40hex> commits=1`（若 `scripts/check-commit-message.sh` 静默通过则无其它输出；它不输出内容）。失败触发 `STOP #9`。

```bash
# plan482: done-scope
set -eu
BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: $BASE" >&2; exit 1 ;; esac
if [ "${#BASE}" -ne 40 ]; then
  echo "BASE must be 40 hex chars: $BASE" >&2
  exit 1
fi
if ! git merge-base --is-ancestor "$BASE" HEAD >/dev/null 2>&1; then
  echo "BASE is not an ancestor of HEAD (or does not exist): $BASE" >&2
  exit 1
fi
got=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
want='pkg/agent/agent.go
pkg/agent/agent_test.go
pkg/agent/errors.go
pkg/run/orchestration_llm.go
pkg/run/orchestration_llm_test.go
pkg/tool/orchestration.go
pkg/tool/orchestration_test.go'
if [ "$got" != "$want" ]; then
  echo "committed diff files do not equal the exact 7 in-scope files:" >&2
  echo "$got" >&2
  exit 1
fi
if [ -n "$(git diff --name-only "$BASE" HEAD -- plans/)" ]; then
  echo "plans/ must not be touched in commits" >&2
  exit 1
fi
if [ -n "$(git status --porcelain)" ]; then
  echo "worktree must be completely clean (no modified or untracked files)" >&2
  git status --porcelain >&2
  exit 1
fi
count=$(git rev-list --count "$BASE..HEAD")
if [ "$count" != "1" ]; then
  echo "expected exactly 1 commit in BASE..HEAD, got $count" >&2
  exit 1
fi
D=$(mktemp -d /private/tmp/fb482-scope.XXXXXX)
trap 'rm -rf "$D"' EXIT HUP INT TERM
i=0
for sha in $(git rev-list "$BASE..HEAD"); do
  i=$((i + 1))
  mf="$D/msg-$i"
  git log -1 --format=%B "$sha" > "$mf"
  scripts/check-commit-message.sh "$mf"
  test "$(grep -cE '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$mf" || true)" = "1"
  test "$(grep -cE '^Signed-off-by:' "$mf" || true)" = "1"
  test "$(grep -cE '^Executed-by:' "$mf" || true)" = "1"
  test "$(grep -cE '^Executed-by: qoqo/Kimi-K3.2-Flash@max$' "$mf" || true)" = "1"
  test "$(grep -c 'kmodel' "$mf" || true)" = "0"
done
test "$i" -eq 1
echo "DONE_SCOPE_OK base=$BASE commits=$i"
```

### 最后清理临时基线与日志（`done-cleanup`，必须在所有 SAME-SET 比对通过之后单独最后跑）

本块先复核 Step 5 与 Done 两份 `.fails` 相对 Step 0 基线的 `diff` 为空、`.rc` 相等且工作区干净，然后一次性删除计划创建的 24 个 `/private/tmp/fb482-<worktree>-*` 基线/日志/`start-base` 文件。期望退出 0 并打印 `DONE_CLEANUP_OK`。执行完本块后不要再重跑依赖基线的 SAME-SET 块（如需重跑门禁先重跑 Step 0 会改动工作区状态，故不要重跑）。失败触发 `STOP #9`。

```bash
# plan482: done-cleanup
set -eu
P=/private/tmp/fb482-$(basename "$PWD")
if [ -n "$(git status --porcelain)" ]; then
  echo "worktree not clean at cleanup time" >&2
  exit 1
fi
diff "$P-run-base.fails" "$P-run-step5.fails"
diff "$P-run-base.fails" "$P-run-after.fails"
test "$(cat "$P-run-base.rc")" = "$(cat "$P-run-step5.rc")"
test "$(cat "$P-run-base.rc")" = "$(cat "$P-run-after.rc")"
rm -f \
  "$P-start-base" \
  "$P-tool-base.log" "$P-tool-base.rc" \
  "$P-agent-base.log" "$P-agent-base.rc" \
  "$P-run-base.log" "$P-run-base.rc" "$P-run-base.fails" \
  "$P-tool-step5.log" "$P-tool-step5.rc" \
  "$P-agent-step5.log" "$P-agent-step5.rc" \
  "$P-run-step5.log" "$P-run-step5.rc" "$P-run-step5.fails" \
  "$P-tool-after.log" "$P-tool-after.rc" \
  "$P-agent-after.log" "$P-agent-after.rc" \
  "$P-run-after.log" "$P-run-after.rc" "$P-run-after.fails"
echo "DONE_CLEANUP_OK"
```

## STOP conditions

出现以下任一情况，**立即停止并汇报**（保留现场证据与失败日志尾部；绝不靠改测试断言迁就、绝不手工注释生产代码造红、绝不越界改文件、绝不绕过 git hook 或强行提交）：

1. **开工 Drift 基线或内容锚不符**：开工 `git status --porcelain` 非空；`002ae1f22d7a488e944b4d78c701adefac55974b` 不是 `START_BASE` 的祖先；`git diff 002ae1f2 -- <7 files>` 非空；`START_BASE` 不是 40 位 hex；或顶部 Drift 的 18 个 `expect_count` 调用（13 个循环/env/测试内容锚 + 5 个取消分支行原样锚）任一 `grep -Fc` 计数不等于 1。这是内容/结构漂移，不是行号漂移——不要自行改写 `Find` 去凑。
2. **新符号、新测试或新 fake 在 BASE 已存在**：`MaxModelCallsPerTurnFromEnv`、`ErrModelCallLimit`、`ErrMaxIterations`、`defaultMaxModelCallsPerTurn` 在 `pkg/**/*.go` 任一计数非 0；`maxIterations` 在 `pkg/agent` 非测试 `.go` 计数非 0；7 个新测试函数名或 `runawayToolLLM`/`runawayThenAnswerLLM` 任一计数非 0。说明别人可能已经实现过或留下半成品——用 `grep -rnE` 汇报命中位置，**不要叠加第二套上界**。（本判据刻意不用宽泛的 `MaxIterations` 正则，也不搜 `plans/`，避免误伤无关同名概念或命中本计划文本自触发。）
3. **`Find` 不唯一、块外改动或出现越界文件**：任何 `BEGIN EDIT` 的 `Find` 在目标文件里 `strings.Count != 1`（此时不要强行替换，先核对是不是前面漏应用了同组前序块——例如 `a-run-extra-tests` 依赖 `s1` 先落、`b-sentinel-test` 依赖 `s3` 先落；确认顺序无误仍非 1 则 STOP）；或各 Step Verify 里的累计 `git diff --name-only` 集合不等于该步规定的 4/5/7 个文件集合、出现任何未跟踪文件（`git ls-files --others --exclude-standard` 非空）。
4. **行为红步骤没有给出精确的红签名**：`s1`（Step 1）或 `s3`（Step 3）内层 `go test` 的捕获 `rc != 1`，或 `top_pass != 0`、`top_fail != 1`，或日志含 `build failed` / `test timed out` / `panic:`，或失败行不含规定的 `execute err = <nil> (model calls = 24)` / `Run err = <nil> (model calls = 1021)` 与对应字面量消息。说明 fake 提前报错、提前收尾或生产循环结构已变——**不要**用 GNU `timeout`、调短 `-timeout` 求 panic 或临时注释生产 `if` 来制造红色。
5. **检查点位置或循环内模型调用唯一性前提被破坏**：Part A 检查无法落在 `for {` 第一行、`ctx = w.state.ContextWithRuntimeSessionMode(ctx)` 与 `callCtx, abandonCall := context.WithCancelCause(ctx)` 之前（含 `abandonCall` 已建立后才返回会漏掉 `abandonCall(nil)`/`rt.endCall()` 清理）；`res, err := w.inner.Execute(callCtx, session, tools)` 或 `transcript.beginAttempt()` 计数不再为 1；或 Part B 检查无法落在 `iteration++` 之后、`a.tracer.Trace(AgentIterationEvent{` 之前。汇报当前循环代码片段，不要退而求其次改放到工具轮尾或 `callCtx` 之后。
6. **Step 0 基线环境或任何测试/全量门禁/静态门禁失败**：Step 0 的 `pkg/tool` 或 `pkg/agent` 基线不是全包 `ok`，或 `pkg/run` 基线 `rc` 不在 `{0,1}` / 含 `build failed`、`test timed out` 或 `panic:`；或者 Step 2/3/4/5/Done 的任何测试 Verify、`pkg/tool`/`pkg/agent`/`pkg/architecture` 全包 `ok` 门、`pkg/run` SAME-SET（`diff` 非空、`.rc` 不等、新 482 测试出现在 `.fails`）、聚焦 `-race`、`go vet`、7 文件 `gofmt`、静态锚/哨兵引用文件集合/`t.Parallel` 计数检查任一失败。（`pkg/tool` 的 `TestShellLedgerCancelledCommandStillRecorded`/`TestStandaloneShellDiffBudgetOnManyFiles` 计时抖动只按 Step 5 第 2 条写明的方式诊断，最终仍须串行全包 `ok`，绝不放宽。）
7. **你打算或已经让新哨兵被当成「用户取消」处理**：准备修改 `pkg/run/supervisor.go`、`pkg/run/goal.go`、`pkg/tui/chat_turn.go`、`pkg/tui/chat_session.go`、`pkg/gateway/server.go` 中的 `context.Canceled` / `ErrTurnStoppedByRejection` 分支把 `ErrModelCallLimit` 或 `ErrMaxIterations` 塞进去（或在 `pkg/agent` 把它当成正常结束返回非 nil result）。那会把失控记成 cancelled、吞掉错误卡，属于 owner 产品决定而非执行细节——不要加，汇报并等待裁决。
8. **修复看起来需要越界改文件、改架构预算、读 env 或联网**：认为必须改 7 个文件以外的任何源码/测试/配置文件（含 `fanOutBudgets`、`graph.json`、SQL 快照、`package-graph.sh`、`third_party/silk`、`scripts/`、`plans/`），或需要给 `pkg/agent` 非测试代码加 `os.Getenv`/`pkg/tool` import/`SetMaxIterations` 字段，或 `GOPROXY=off` 下报缺 module/工具链缓存。绝不关闭 `GOPROXY=off` 去拉网，绝不 `make ui`——汇报具体缺失的缓存依赖与报错。
9. **提交或 Done 范围/消息/清理校验失败**：`scripts/check-commit-message.sh` 拒绝消息；`git commit -s` 后 `^Signed-off-by: wubin1989 <328454505@qq.com>$` / `^Signed-off-by:` / `^Executed-by:` / footer 字面量计数不为 1 或 `kmodel` 计数不为 0；提交后 `git status --porcelain` 非空；`done-scope` 任一条件失败（含 `BASE` 忘替换、`BASE` 错填成 `002ae1f2`、范围文件不是精确 7 个、`plans/` 有 diff、提交数不是 1、多出的 commit 含 `kmodel`）；或 `done-cleanup` 的 SAME-SET 复核失败。保留现场汇报，绝不使用 `--no-verify`、`git reset --hard` 或删除别人文件来强行过关。

## Maintenance notes

- **撞到上界怎么排查（给运维/后续开发者）**：`ErrModelCallLimit` 文案是 `the turn stopped asking the model: it hit the per-turn model call limit`；`ErrMaxIterations` 文案是 `agent stopped: it hit the maximum iteration count`。先查 transcript 末尾几十条 `tool_result` 找反复出现的工具（典型是轮询 shell 或永远返回「还没好」的工具）。真正的修复在那个工具的提示词/返回文案/业务条件上，**不要**靠把 `FOREBRAIN_MAX_MODEL_CALLS_PER_TURN` 调大来「治」失控。
- **两个常量故意独立、不共享包**：`defaultMaxModelCallsPerTurn = 1000`（`pkg/tool/orchestration.go`，Part A 默认经 env reader 暴露给 `pkg/run`）与 `maxIterations = 1000`（`pkg/agent/agent.go`，Layer 0 普通常量）。改任一个值都要同步更新对应测试的期望值：`TestMaxModelCallsPerTurnFromEnv`、`TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations`、`TestRun_MaxIterationsSentinel` 里硬编码的 `1000`；Part A 测试用 `t.Setenv` 显式设 `3`/`1`，不随默认值变化。
- **撞顶时的指标口径**：Part B 在第 1001 次循环进入时（`iteration++` 后、`AgentIterationEvent` trace 前）返回，所以实际 LLM 调用数与 `AgentIterationEvent` 数均为 **1000**，而 `Run` 的 `defer` 读取的 `iteration` 局部变量为 **1001**（`RunSummary.Iterations` / `AgentEndEvent.Iterations` 记的是循环进入次数）。这是沿用原设计锚点的已知口径差异；若未来想统一成「已完成迭代数」，需单独计划改 `iteration` 自增位置并同步所有 `Iterations` 断言，不在本计划顺手改。
- **未来若要给 subagent 单独设不同上界**：subagent 回合已经走 `toolOrchestrationLLM.Execute` 并被 Part A 覆盖；届时在 Part A 计数器读取处按 `ctx` 中的 subagent/agent ID（如 `tool.AgentIDFromContext` 一类现有上下文标识，先核实现有函数签名）区分默认值即可，不需要另起一套循环计数。
- **Reviewer 重点看三处**：① 循环头检查块相对 `WithCancelCause`/`rt.bindCallAbort` 的位置与 `modelCalls++` 计数不变量（`Current state` 第 4 节已证明零函数级回边跳过 `:748`）；② 撞顶分支对未提交 `inFlightSteers` 的 `Rollback()` + `session[:sessionBeforeSteers]` 与已提交 steer 的 flush 是否都成立（`TestExecuteModelCallLimitReturnsUncommittedSteerToQueue` 注入 `WithTurnInputRuntime` 使 steer 真正进入未提交在途态，专门钉住未提交回滚路径（禁用 `Rollback` 守卫会变红））；③ 全 `pkg/` 哨兵引用文件集合恰好 5 个文件、5 个取消分支原样未动。

## Review notes

本刷新稿已在独立新建的 detached worktree（`dda7c965f7b75f12c9511ffa59ea377e15d71117`，主仓库 `.worktrees/` 内）完整 dry-run 通过；dry worktree、临时脚本、24 个基线/门禁文件与 scratch 目录均已清理（`leaked_scratch=[]`）。所有 bash 块均由 `parse_plan` 解析后经 `bash_with` 唯一命中（27 个 `# plan482:` 首行注释全唯一、27/27 全部实际执行），用 `subprocess.run(['/bin/sh', script_path], cwd=dry_wt, ...)` 执行，子进程 `timeout=170`，单块实测最大 wall 为 `86.348s`（远离 170s 上限），包测试全部串行单包运行。

- **块规模与 digest**：`EDIT` 共 **11** 个（`s1-partA-red-test`=1、`s2-partA-impl`=5、`s3-partB-red-test`=1、`s4-partB-impl`=4），`NEWFILE`=0，`bash` 块 **27** 个。`EXEC_DIGEST`（`sha256(json.dumps([blocks, bash_blocks], sort_keys=True, ensure_ascii=False, separators=(',', ':')).encode())`）为 `3cbaf338017e96468e19c59a42f64d3ec50b37e179c7cbdb61fe8275e4174409`。
- **EDIT 顺序与唯一性**：`apply_blocks` 按组顺序应用返回的 ID 列表与文档顺序完全一致；额外用 `apply_blocks` 对 7 个文件从 BASE blob 一次性按文档顺序应用全部 11 块，产物字节与按组逐组应用到 dry worktree 的结果**逐字节相同**（`blob_vs_group_bytes_identical=True`）。各组实际触及文件精确为：`s1` 1 个（`orchestration_llm_test.go`）、`s2` 组内 4 个（累计 4 个）、`s3` 组内 1 个（`agent_test.go`，累计 5 个）、`s4` 组内 3 个（`agent.go`、`errors.go`、`agent_test.go`，累计精确 7 个），全程无越界改动、无未跟踪文件。
- **机器块执行实测（`block_rc` 为 `/bin/sh` 块自身退出码；红步块内捕获的内层 `go test` `rc` 单独标明）**：

```text
drift-check                block_rc=0 wall=2.506s   START_BASE=dda7c965f7b75f12c9511ffa59ea377e15d71117
                                                     DRIFT_OK start_base=dda7c965f7b75f12c9511ffa59ea377e15d71117 drift_ref=002ae1f2
bootstrap (第1次/第2次)     block_rc=0/0 wall=0.312s/0.161s  BOOTSTRAP_OK / BOOTSTRAP_OK（两次幂等、git status 干净、libtokenizers/pdfium 只含存在的平台 symlink、silk 零改动）
baseline-step0-tool        block_rc=0 wall=41.744s  STEP0_TOOL_OK rc=0 wall_s=41（pkg/tool 全包 ok）
baseline-step0-agent       block_rc=0 wall=1.504s   STEP0_AGENT_OK rc=0 wall_s=1（pkg/agent 全包 ok）
baseline-step0-run         block_rc=0 wall=86.348s  STEP0_RUN_BASELINE rc=1 fails=5 wall_s=86 / STEP0_BASELINE_OK（pkg/run 基线 .rc=1，5 个失败名见下）
s1-partA-red               block_rc=0 wall=8.271s   内层 go test rc=1, top_pass=0, top_fail=1, build failed=0, test timed out=0, panic:=0
                                                     --- FAIL: TestExecuteStopsATurnThatKeepsAskingTheModel (0.00s)（包时间 0.555s）
                                                     execute err = <nil> (model calls = 24), want error containing "the turn stopped asking the model: it hit the per-turn model call limit"
                                                     S1_RED_OK go_test_rc=1 top_pass=0 top_fail=1
s2-partA-tool-verify       block_rc=0 wall=3.296s   S2_TOOL_GREEN_OK top_pass=2 top_fail=0
s2-partA-run-verify        block_rc=0 wall=6.513s   S2_RUN_GREEN_OK top_pass=10 top_fail=0
s3-partB-red               block_rc=0 wall=0.949s   内层 go test rc=1, top_pass=0, top_fail=1, build failed=0, test timed out=0, panic:=0
                                                     --- FAIL: TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations (0.00s)（包时间 0.287s）
                                                     Run err = <nil> (model calls = 1021), want error containing "agent stopped: it hit the maximum iteration count"
                                                     S3_RED_OK go_test_rc=1 top_pass=0 top_fail=1
s3-partA-still-green       block_rc=0 wall=3.439s   S3_PARTA_STILL_GREEN_OK run_top_pass=4 run_top_fail=0 agent_existing_top_pass=2
s4-partB-focused           block_rc=0 wall=1.186s   S4_AGENT_RUN_GREEN_OK top_pass=10 top_fail=0
s4-partB-full-pkg          block_rc=0 wall=0.936s   S4_AGENT_FULL_OK wall_s=1（pkg/agent 全包 ok）
step5-run-sameset          block_rc=0 wall=84.724s  STEP5_RUN_SAMESET_OK rc=1 base_rc=1 fails=5 wall_s=85（.fails diff 为空）
step5-tool-full            block_rc=0 wall=39.215s  STEP5_TOOL_FULL_OK rc=0 wall_s=39（全包 ok）
step5-agent-full           block_rc=0 wall=1.230s   STEP5_AGENT_FULL_OK rc=0 wall_s=1（全包 ok）
step5-race-focused         block_rc=0 wall=22.688s  STEP5_RACE_OK run_race_pass=10 run_race_wall_s=21 agent_race_pass=2 agent_race_wall_s=2（无 DATA RACE）
step5-arch-vet-fmt         block_rc=0 wall=5.092s   STEP5_ARCH_VET_FMT_OK vet_rc=0 arch_ok=1 arch_wall_s=4（pkg/architecture 全包 ok，gofmt 空，vet 退出 0）
step5-static-checks        block_rc=0 wall=0.523s   STEP5_STATIC_OK partA_check_line=652 partB_check_line=271
commit-all                 block_rc=0 wall=0.634s   7 files changed, 307 insertions(+)；COMMIT_OK（git rev-list --count START_BASE..HEAD = 1，git status 完全干净）
done-gates-run-sameset     block_rc=0 wall=80.428s  DONE_RUN_SAMESET_OK rc=1 base_rc=1 fails=5 wall_s=80（.fails diff 为空）
done-gates-tool-full       block_rc=0 wall=42.355s  DONE_TOOL_FULL_OK rc=0 wall_s=43（全包 ok）
done-gates-agent-full      block_rc=0 wall=0.993s   DONE_AGENT_FULL_OK rc=0 wall_s=1（全包 ok）
done-gates-race-focused    block_rc=0 wall=9.141s   DONE_RACE_OK run_race_pass=10 run_race_wall_s=7 agent_race_pass=2 agent_race_wall_s=2
done-gates-static-checks   block_rc=0 wall=0.699s   DONE_STATIC_OK partA_check_line=652 partB_check_line=271
done-gates-arch-vet-fmt    block_rc=0 wall=4.169s   DONE_ARCH_VET_FMT_OK vet_rc=0 arch_ok=1 arch_wall_s=4
done-scope（正向，2 次）    block_rc=0            stdout 精确等于 DONE_SCOPE_OK base=dda7c965f7b75f12c9511ffa59ea377e15d71117 commits=1（含负例恢复后复跑一次）
done-cleanup               block_rc=0 wall=0.047s   stdout 精确等于 DONE_CLEANUP_OK；脚本外用 Python 复核 24 个 $P 基线/日志文件全部不存在
```

- **Step 0 `pkg/run` 基线实测**：`.rc` 为 `1`，`.fails` 共 **5** 行（已排序，4 个新 482 run 测试名均不在基线 `.fails` 中，`build failed=0`、`test timed out=0`）：`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`（全部位于 `pkg/run/orchestration_llm_test.go`）。Step 5 与 Done 的 SAME-SET 比对后失败集与基线逐行相同。
- **3 个生产变异测试（保留测试，只改生产代码，逐个恢复并核对 7 文件 SHA256 与实现后完全一致）**：
  - (a) Part A 检查条件改为 `if false && modelCalls >= modelCallLimit`：`go test` `rc=1`（wall 5.705s），`build failed=0`，`TestExecuteStopsATurnThatKeepsAskingTheModel` FAIL（`execute err = <nil> (model calls = 24)...`）。
  - (b) Part B 检查条件改为 `if false && iteration > maxIterations`：`go test` `rc=1`（wall 1.059s），`build failed=0`，`TestRun_ToolCall_NeverAnswers_StopsAtMaxIterations` FAIL（`Run err = <nil> (model calls = 1021)...`）。
  - (c) `MaxModelCallsPerTurnFromEnv` 回退值改为 `return defaultMaxModelCallsPerTurn + 1`：`go test` `rc=1`（wall 4.427s），`build failed=0`，`TestMaxModelCallsPerTurnFromEnv` FAIL。
- **`done-scope` 9 组负例（全部实测块退出码 `rc=1`、stdout 为空、`DONE_SCOPE_OK` 在 stdout/stderr 中均不出现；测完恢复 `good_head` 并复核 `done-scope` 正向通过后再跑 `done-cleanup`）**：
  - `BASE=002ae1f2`（短 SHA）：`rc=1`，报 `BASE must be 40 hex chars: 002ae1f2`。
  - `BASE=002ae1f22d7a488e944b4d78c701adefac55974b`（全 40 hex 但早于 5 个前序合并提交）：`rc=1`，在 `want` 七文件比对处拒绝（diff 里多出 `editors/vscode/src/deliverableGate.test.ts` 等前序文件）。
  - `BASE=<START_BASE^>`（模拟真实 `START_BASE` 不同却未替换默认 `BASE`）：`rc=1`，`want` 七文件比对拒绝。
  - `BASE=0000000000000000000000000000000000000000`（不存在的 40 hex）：`rc=1`，祖先检查拦截（未因 git 128 退出码跑偏）。
  - `BASE=zzzz...`（非法 hex 字符）：`rc=1`，`case` 格式检查拦截。
  - 脏未跟踪文件（`zz-fb482-dirty-untracked.txt`）：`rc=1`，`git status --porcelain` 检查拦截（测后文件已删）。
  - 越界已提交新文件（额外 commit 加入 `zz-fb482-out-of-scope.txt`）：`rc=1`，`want` 七文件比对拦截（测后 ref/index/文件恢复干净）。
  - 额外空 commit 且 footer 为 `Executed-by: qoqo/kmodel@max`（`BASE..HEAD` 提交数变 2）：`rc=1`，提交数检查拦截（`expected exactly 1 commit in BASE..HEAD, got 2`）。
  - 额外补测——把唯一 1 笔提交 amend 成 `Executed-by: qoqo/kmodel@max`（保持提交数 1、七文件 diff 不变、`git status` 干净）：`scripts/check-commit-message.sh` 格式检查**通过**（不拦 `kmodel`），随后循环内的 `^Executed-by: qoqo/Kimi-K3.2-Flash@max$` 计数与 `kmodel` 计数 grep 断言将其拦下：`rc=1`、无 `DONE_SCOPE_OK`。证明提交消息循环本身承重，而不只是提交数检查在起作用。


## Review notes — Round 1 独立冷读与闭环记录（2026-12-30）

- **Round 1（fresh `plan` reviewer，`zhipuai/glm-5.3-flash` @ `high`）：`VERDICT: REVISE`，3 条 finding（F1 HIGH、F2 MEDIUM、F3 LOW）**，评审起止 `EXEC_DIGEST = 3cbaf338017e96468e19c59a42f64d3ec50b37e179c7cbdb61fe8275e4174409`（正文 sha `216dbb24…` 首尾不变，`dev` 起止 `80d0dd95`）。评审在独立 `git clone`（`80d0dd95`）完整跑通 27 个块主链（`DRIFT_OK`/`BOOTSTRAP_OK`×2/Step 0 tool 43.5s·agent 2.0s·run 88s `STEP0_RUN_BASELINE rc=1 fails=5` 5 环境失败/S1 红 `model calls = 24`/S2 绿 2+10/S3 红 `model calls = 1021`/S4 绿 10+全包/S5 六块全过，静态块只断言先后关系不硬编码行号），单笔提交 `commit-all`、6 个 `done-gates-*` 全绿（run-sameset 82s）、替换 `BASE` 后 `done-scope` `DONE_SCOPE_OK base=… commits=1`，9 组 `done-scope` 负例全 `rc=1` 无 OK marker（含未替换 `dda7c965`、40 零祖先检查干净报错、隔离 `kmodel` 由 footer grep 拦——官方脚本单独跑放行 `kmodel` 实证 `done-scope` 守卫承重）。变异：(a) Part A 禁用红、(b) Part B 禁用红、(d) 哨兵换同文案 `fmt.Errorf` 被 `TestExecuteModelCallLimitIsSentinel`（`errors.Is`）与两个静态块三层抓红而字面量断言绿（设计如此）；哨兵文件集合与取消分支锚、env 名/默认值与原稿 `002ae1f2` 一致、4 个 `inFlightSteers` 赋值点 `sessionBeforeSteers` 无越界风险均核实通过。
- **Advisor vet & 修复（三条均亲核源码成立并采纳最小修法）**：
  - **F1（HIGH，未提交 steer 测试未注入 runtime 导致守卫从未执行）**：亲核 `turn_input.go:728` `WithTurnInputRuntime(ctx, rt *TurnInputRuntime) context.Context` 存在、测试在 `package run` 内且已有 `rt := NewTurnInputRuntime()`。未注入时 `TurnInputRuntimeFromContext` 返回 nil、`BeginSteerDelivery` 返回 nil，steer 只留在 `pending`，`inFlightSteers` 恒 nil，评审禁用守卫后测试仍绿实证了该假覆盖。最小修复（只改 `s2` 组 `a-run-extra-tests` 的 `Replace with` 内这一处）：该测试 `Execute` 首参由 `context.Background()` 改为 `WithTurnInputRuntime(context.Background(), rt)`；`Find` 未动、其余断言与全部测试函数计数（7 新测试、`list=10`/`-race` 10 等）零变化；因该测试在 `s2` 组，`s1` BASE 红测试零新符号引用完全不受影响。不添加评审标为「可选」的额外 `sendNow` 测试函数以保持零计数变更（评审已在临时探针里实测已提交 steer 路径好代码 `-race` PASS，作为佐证记录）。
  - **F2（MEDIUM，SAME-SET 三块缺 `panic:` 单查导致后台 panic 假绿/基线投毒）**：在 `baseline-step0-run` 加 `test "$(grep -c 'panic:' "$P-run-base.log" || true)" = "0"`；`step5-run-sameset` 与 `done-gates-run-sameset` 各加对目标日志与 base 日志的 `panic:` 计数 == 0 两行检查（OK 成功标记字符串 `STEP5_RUN_SAMESET_OK` / `DONE_RUN_SAMESET_OK` / `STEP0_BASELINE_OK` 全部逐字不变）。同步 Done checklist SAME-SET 项与 STOP #6 文本（补 `panic:` 条件）。
  - **F3（LOW，同步全量 `pkg/run` 块缺外层 shell 超时预算说明）**：在 Executor instructions 顶部新增「Shell 超时预算（重要）」条目，订正原 244 行与 Done 1622 行「远低于 170s shell 调用上限」表述：写明三块内层 `-timeout=300s`、暖缓存 80–90s 但共享机可超默认 120s shell 超时，外层须显式给 `timeout_ms ≥ 420000`（全量 `pkg/run` 三块）与 `≥ 240000`（含全量 `pkg/tool`/`pkg/agent` 块），或用 `nohup` + `.rc` 原子落盘后台短轮询（每轮 ≤30s）。
  - 同步 Test plan 中 steer 测试行（写明 `WithTurnInputRuntime` 注入）与 Maintenance `Reviewer 重点看三处` ②（写明禁用 `Rollback` 守卫会变红）。

- **Advisor 亲跑验证（2026-12-30，临时链接 worktree，均已删除且主仓 `git worktree list` 未新增）**：①真实编译与测试：`s1-partA-red` 原块 `S1_RED_OK go_test_rc=1 top_pass=0 top_fail=1`；应用 `s2` 后原块 `s2-partA-tool-verify`（`S2_TOOL_GREEN_OK top_pass=2`）与 `s2-partA-run-verify`（`S2_RUN_GREEN_OK top_pass=10`）全过；单独跑 `^TestExecuteModelCallLimitReturnsUncommittedSteerToQueue$` 在好代码上 `go_rc=0 top_pass=1 top_fail=0`；只把 `modelCalls >= modelCallLimit` 分支内的那一处 `if inFlightSteers != nil && inFlightSteers.Rollback() {` 改为 `if false && ...`（编译有效 `bf=0`、文件里另一处非上界路径的 `Rollback` 不动）后单跑该测试立即 `go_rc=1 top_pass=0 top_fail=1`——计划自带测试现在直接抓住守卫失效。②F2 用临时 `PATH` 上 `go` wrapper（对块内 `test` 命令 `cat` 指定日志到 stdout 并 `exit` 指定 `rc`，块脚本字节未改）：干净失败日志对三块全部 `rc=0` 并出 `STEP0_BASELINE_OK`/`STEP5_RUN_SAMESET_OK`/`DONE_RUN_SAMESET_OK`；带 `panic:` 的目标日志对三块全部 `rc != 0` 且无 OK marker；`step5`/`done` 仅把 `$P-run-base.log` 污染为含 `panic:`（`.fails`/`.rc` 不动）也全部 `rc != 0` 拒止。③7 个修改的 Go 文件在内存回放全部 EDIT 后经 `gofmt` 标准输入比对逐字节相等；追加本节散文后 `EXEC_DIGEST` 仍为 `27c8d4ca9bc757f8bec79aa268832dba7c4d15d59dc5e074390f7cee0b761ff1`。


- **Round 1 聚焦闭环（2026-12-30，原审者 `subagent_continue`）：`APPROVE`，`F1 CLOSED`、`F2 CLOSED`、`F3 CLOSED`，无本次修订直接引入的新回归**。闭环保持 `glm-5.3-flash` @ `high`，首尾 `EXEC_DIGEST` 均 `27c8d4ca9bc757f8bec79aa268832dba7c4d15d59dc5e074390f7cee0b761ff1`（文件 sha256 起止 `e3783b53…` 未变，`dev` 起止 `80d0dd95`）。逆向撤销（仅还原 `a-run-extra-tests` 那唯一 1 行 `WithTurnInputRuntime` 改动并删除三块新增的 5 行 `panic:` `test` 行）重算 sha256 精确等于旧 `3cbaf338017e96468e19c59a42f64d3ec50b37e179c7cbdb61fe8275e4174409`——数学证明其余 10 个机器块与 24 个 bash 块逐字节未变。独立克隆实跑：`s1-partA-red` `S1_RED_OK go_test_rc=1 top_pass=0 top_fail=1` 不受影响；`s2-partA-run-verify` `S2_RUN_GREEN_OK top_pass=10`；仅禁用上界分支守卫（全文件 `if false && inFlightSteers` 恰 1 处，另一处失败回退守卫未动）后单跑该 steer 测试 `go_test_rc=1`、`--- FAIL: TestExecuteModelCallLimitReturnsUncommittedSteerToQueue`、失败行精确为 `queue snapshot = [], want the uncommitted steer back in pending`（证明断言抓住 steer 滞留 `inFlight` 而非空泛失败）；恢复后字节一致。`WithTurnInputRuntime` 在代码内仅出现 1 处。F2 用 PATH 假 `go` shim 对字节未改的三块跑 9 次：干净 5 失败日志全出 OK marker；目标 `panic:` 日志三块全 `block_rc=1` 无 OK；仅基线日志污染 `panic:`（`.fails`/`.rc` 不动）时 step5 与 done 也全 `block_rc=1` 拒止；OK `echo` 行逐字未改，STOP #6 与 Done checklist 已覆盖 `panic:`。F3 三处指导性 `timeout_ms ≥ 420000`/`≥ 240000` 数值一致且大于内层 `-timeout` 加余量（「170s」仅剩两处历史记录引用，非指导残留）。所有临时克隆与 `$P` 文件已清理（余量 0），主仓 `worktree list` 未变、计划文件未动。

**Cold-read convergence 汇总**：独立完整冷读 1 轮（round 1 `REVISE`：F1 HIGH steer 测试未注入 runtime 空防、F2 MEDIUM SAME-SET 缺 `panic:` 单查假绿、F3 LOW 全量 `pkg/run` shell 超时预算散文不足）→ advisor vet 并就地最小修复 → 原审者聚焦闭环 1 次 `APPROVE`（闭环不计新完整轮）。最终结论：**APPROVE（可执行）**，批准执行时 `EXEC_DIGEST = 27c8d4ca9bc757f8bec79aa268832dba7c4d15d59dc5e074390f7cee0b761ff1`。



## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮（round 1 `REVISE`：F1 HIGH steer 回滚测试未注入 runtime 致守卫空防、F2 MEDIUM 三块 `pkg/run` SAME-SET 缺 `panic:` 单查假绿、F3 LOW 全量 `pkg/run` 同步块缺 shell 超时预算散文）→ advisor vet 就地最小修复（`WithTurnInputRuntime` 注入、三块补 `panic:`==0 检查、外层 `timeout_ms ≥ 420000`/`≥ 240000` 预算散文）→ 原审者（GLM-5.3-Flash）聚焦闭环 `APPROVE`（F1/F2/F3 全 CLOSED，逆向撤销精确还原旧哈希，闭环不计新完整轮）。批准执行时 `EXEC_DIGEST = 27c8d4ca9bc757f8bec79aa268832dba7c4d15d59dc5e074390f7cee0b761ff1`（首尾一致）。源码执行 **0 修订轮**（执行器首轮 11 `EDIT` + 27 块全过，advisor 复核后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-482-limits` / `exec-482-limits`（复核合并完成后已 `git worktree remove --force`、`git branch -d`、`git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。
- **BASE / commit**: `START_BASE = 80d0dd9548120d05782fbe1ea3054eab0371a440`（含 476/478/479/480/481），唯一一笔提交 **`2c027d0ef91812a396e30e924ada8f3513b31512`**（`fix(run): bound model calls in orchestration and agent tool loops`），精确 7 个既有文件全部纯插入（0 删除）合计 **307 insertions / 0 deletions**：`pkg/agent/agent.go` +8、`pkg/agent/agent_test.go` +66、`pkg/agent/errors.go` +3、`pkg/run/orchestration_llm.go` +31、`pkg/run/orchestration_llm_test.go` +163、`pkg/tool/orchestration.go` +15、`pkg/tool/orchestration_test.go` +21；import 行零改动、`plans/` 零 diff、提交后 `git status --porcelain` 空。trailer：`Signed-off-by` 精确 1/总 1、`Executed-by: qoqo/Kimi-K3.2-Flash@high` 1、`kmodel` 0，官方 `scripts/check-commit-message.sh` 通过。
- **执行与字面替换**：11 个 `EDIT` 经 `edit_file` 按 `s1-partA-red-test`(1) → `s2-partA-impl`(5) → `s3-partB-red-test`(1) → `s4-partB-impl`(4) 应用；27 个 bash 从只读主计划提取到 `/private/tmp/fb482-exec-<slug>.sh` 逐块运行，仅用 3 处许可脚本副本替换（`commit-all` 2 处 `qoqo/Kimi-K3.2-Flash@max`→`@high`；`done-scope` 1 处 grep 字面量同步替换 + `BASE=` 整行替换为字面 `START_BASE` `80d0dd95…`）。红阶段未提交，Step 5 六门全过后 Step 6 单笔提交，随后 6 个 `done-gates-*` → `done-scope` → 最后 `done-cleanup`（`done-cleanup` 前 `$P` 22 个基线/门禁文件完好保留，清理后 `$P` 残留为 0）。
  - 执行器透明披露的脚本准备小插曲：首轮导出脚本时 `done-scope` 替换断言把 `BASE=` 误当 `lines[1]`（实为第 3 行），中断导致 `done-cleanup.sh` 未写出；补写 `done-scope` 后漏补 `done-cleanup`，首次调用 `/bin/sh` 因文件不存在返回 `rc=127`（**块本身未执行、零副作用**，原始报错留档在 `.not-executed.out`），随后按 `parse_plan` 原样补写 `done-cleanup` 脚本并**首次真正执行该块**即一次 `DONE_CLEANUP_OK`。其余 26 块均一次通过、无测试/门禁重跑。advisor 已核对 `.not-executed.out` 确为 `No such file or directory` 证据、`done-cleanup` 正式 `.out` 含 `DONE_CLEANUP_OK`（27 个规范 `.out` 全部核验含 `_OK` marker 后，advisor 已清理全部 54 个 `.sh`/`.out`、`.not-executed.out` 与 2 个辅助临时文件）。
- **advisor 独立复核（全部亲跑/亲自核对，非信报告自证）**：
  1. 从 `START_BASE` blob 顺序回放 11 个 `EDIT`（每块 `count(Find)==1`），所得 7 文件与提交 `2c027d0e` 的 7 个 blob **逐字节相等**；`numstat` 精确 7 行（各文件删除列全 0）、`rev-list` 恰 1、porcelain 空、`plans/` 零 diff、提交消息脚本独立通过。
  2. 核对磁盘上全部 27 个执行器保留 `.out` 文件均含声明 OK marker 与 `partA_check_line=652 partB_check_line=271`（与静态预期一致）；Step 0 `.out` 提取到 5 个基线失败名（`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`），Step 5 与 Done 日志 `STEP5_RUN_SAMESET_OK rc=1 base_rc=1 fails=5`、`DONE_RUN_SAMESET_OK rc=1 base_rc=1 fails=5` 均在盘实证严格 SAME-SET（`diff=0`）。
  3. advisor 亲跑重跑（`done-cleanup` 删 `$P` 之后，故只重跑不读 `$P-run-base` 的原块；复跑临时产生的 `$P-*after*` 已由 advisor 当场清掉）：`done-scope`（字面 `START_BASE` 与 `@high`）`rc=0` 输出精确 `DONE_SCOPE_OK base=80d0dd95… commits=1`；`done-gates-tool-full`（`rc=0`）、`done-gates-agent-full`（`rc=0`）、`done-gates-race-focused`（`run_race_pass=10 agent_race_pass=2`）、`done-gates-static-checks`（`DONE_STATIC_OK`）、`done-gates-arch-vet-fmt`（`vet_rc=0 arch_ok=1`）全部 `rc=0`。
  - **advisor 额外全量 `pkg/run` 及预存 flake 根因实证（重要披露，非本改动回归）**：advisor 在提交后额外亲跑的一次全量 `pkg/run` 得到 `rc=1`、`fails=4`（`bf=0`、`test timed out=0`、`panic:=0`）——恰好少了基线 5 个失败中的 `TestAdoptedReminderCompactionUnique`（即失败集合是基线的子集、零新增失败，少的是它偶发未失败）。advisor 据此做了两项实证追查：①该测试函数体相对 `BASE` **逐字节未变**（本提交 `orchestration_llm_test.go` 为 +163/−0 纯插入），单独 `-count=5 -v` 聚焦跑它 **5/5 PASS**（每次 0.01–0.02s）；②在**完全未改任何代码的纯净 `BASE`（`80d0dd95`）临时 detached worktree 跑一次全量 `pkg/run`**，实测 **同样 `fails_n=4`、同样 `TestAdoptedReminderCompactionUnique` PASS**（其余 4 个失败名与上述完全一致）。这直接证明 `TestAdoptedReminderCompactionUnique` 的 PASS/FAIL 翻转是 `pkg/run` 套件内**预存的跨测试/时序 flake**，与本计划 482 的改动无因果关系（482 自身 Step 5 与 Done 两次均严格命中基线 5=5 SAME-SET）。报告为预存 flake 证据，不在本项 scope 内改它。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `80d0dd95` 执行 `git merge --ff-only exec-482-limits` 快进到 `2c027d0ef91812a396e30e924ada8f3513b31512`（无 lock 冲突），同批删 worktree/分支/prune，主树临时探针脚本/日志也已清理。合并后主检出亲跑 smoke：全量 `./pkg/agent`（`go test -tags fts5 ./pkg/agent -count=1`）、4 个 `pkg/run` 聚焦新测试、2 个 `pkg/tool` env reader 测试（`TestMaxModelCallsPerTurnFromEnv|TestMaxToolConcurrencyFromEnv`）全部 `rc=0`（`POST_MERGE_482_SMOKE_OK`）。`plans/` 未提交未 stage，从未 push。本项不改 SQL（`pkg/run`/`pkg/agent`/`pkg/tool` 编排循环），无 MySQL/PostgreSQL live DB 腿适用。
- **Maintenance 披露与边界（随代码交付）**：
  1. **两个上界独立不共享**：Part A `defaultMaxModelCallsPerTurn = 1000`（`pkg/tool` 常量 + `MaxModelCallsPerTurnFromEnv()` 读 env `FOREBRAIN_MAX_MODEL_CALLS_PER_TURN`，空/非数字/`<=0`/溢出回退 1000）与 Part B `maxIterations = 1000`（`pkg/agent` 包内常量、不读 env 不引 `pkg/tool`）互不耦合；改常量须同步对应测试硬编码值。
  2. **撞顶指标口径差异（计划披露并已冷读接受）**：Part B 在第 1001 次循环进入时（`iteration++` 后、`AgentIterationEvent` 与 LLM 调用前）返回 `ErrMaxIterations`——真实 LLM 调用数和 `AgentIterationEvent` 数为 **1000**，而 deferred `RunSummary.Iterations`/`AgentEndEvent.Iterations` 读到局部 `iteration` 记为 **1001**（循环进入次数口径）。
  3. **steer 回滚边界**：撞顶前 `if inFlightSteers != nil && inFlightSteers.Rollback()` 只把**未提交**在途 steer 退回 `r.pending` 并截掉 `session[:sessionBeforeSteers]` 临时尾部（由注入 `WithTurnInputRuntime` 的 `TestExecuteModelCallLimitReturnsUncommittedSteerToQueue` 行为钉住，禁用守卫即红）；已 `CommitNow` 提交的 steer 不回退（`Rollback` 返回 false），保留在 `session` 并随 `transcript.flush(context.WithoutCancel(...))` 落盘（冷读临时探针 `-race` 实测已提交路径不重复结算/不 panic，无独立新增 `sendNow` 测试函数）。
  4. **哨兵刻意不归为用户取消**：`ErrModelCallLimit`/`ErrMaxIterations` 代表模型失控而非用户 Esc/拒绝工具，5 个 `context.Canceled`/`ErrTurnStoppedByRejection` 分类文件（`supervisor.go`、`goal.go`、`chat_turn.go`、`chat_session.go`、`server.go`）原样未动，哨兵引用文件集合静态门钉为 5 个文件；`errors.Is` 身份由 `TestExecuteModelCallLimitIsSentinel` 与 `TestRun_MaxIterationsSentinel` 钉住。subagent 回合走 `toolOrchestrationLLM.Execute` 天然受 Part A 约束；排障先查 transcript 尾部重复 `tool_result` 根因，勿靠调大 env 掩盖失控。
  5. **预存 flake 观察上报 owner（只报告未改）**：`TestAdoptedReminderCompactionUnique` 在 `pkg/run` 全量跑中存在预存 PASS/FAIL 翻转（纯净 BASE 也会时而 5 个基线失败时而 4 个），严格 SAME-SET 门在偶发基线与改后翻转不一致的一侧会按 STOP #6 要求停下交 advisor（fail-closed 设计如此，不加白名单掩盖）。另测试里硬编码行号检查块 `partA_check_line=652`/`partB_check_line=271` 输出经冷读核实为相对顺序断言（非硬编码绝对行号比对），与实际位置自洽。
