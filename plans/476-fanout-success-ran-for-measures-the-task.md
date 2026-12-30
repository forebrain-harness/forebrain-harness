# Plan 476: subagent_fanout 成功任务的 ran_for 从任务执行起点计时，修掉恒为 `<0.1s`

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Apply the
> `BEGIN EDIT` / `END EDIT` blocks with your normal file-edit tools (no Python
> needed): for each block, read `path`, verify `strings.Count(content, find) == 1`
> (`Find` occurs EXACTLY ONCE), and replace that single occurrence with
> `Replace with`. Apply **all** blocks of a `group` before running that group's
> Verify, and run groups in order `s1` (Step 1, test file only) → red Verify →
> `s2` (Step 2, production file only) → green Verify. Do not hand-retype code
> outside the blocks and do not apply extra edits on your own.
>
> Shell blocks are self-contained POSIX `/bin/sh`: paste/run each fenced `bash`
> block as a whole in `/bin/sh` from your assigned worktree root. Every block
> exports its own `PKG_CONFIG_PATH` / `CGO_ENABLED` / `FOREBRAIN_HOME` / `GOTMPDIR`;
> never assume variables from an earlier shell call survive. Never rewrite a
> background start + short-poll pair into one long foreground command — keep
> every foreground shell call under 3 minutes (poll blocks self-cap at ~150s).
> Go `-run` uses RE2: alternation is a bare `|` character (never `\|`); grep
> alternation uses `grep -E` (never BRE `\|`).
>
> Run every verification command and confirm its stated expected result before
> moving to the next step. If anything in "STOP conditions" occurs, stop and
> report — do not improvise, do not loosen assertions, do not expand scope.
> `plans/README.md` and this plan file (`plans/476-fanout-success-ran-for-measures-the-task.md`)
> are **advisor-owned**: the advisor maintains the index and status rows, so
> **never edit, stage, or commit either of them** (skip any boilerplate about
> updating the index yourself).
>
> **Drift check (run first, inside your assigned worktree, before any edit)**:
> Top Drift baseline is `002ae1f2` on the **exact 2 in-scope files**. Both git
> checks below must produce NO diff/status lines (`DRIFT_GIT_OK`, exit 0):
>
> ```bash
> test -z "$(git diff 002ae1f2 -- pkg/run/subagent.go pkg/run/subagent_test.go)" || { echo "DRIFT: in-scope files differ from 002ae1f2" >&2; exit 1; }
> test -z "$(git status --porcelain -- pkg/run/subagent.go pkg/run/subagent_test.go)" || { echo "DRIFT: in-scope files dirty" >&2; exit 1; }
> git ls-files --error-unmatch pkg/run/subagent.go pkg/run/subagent_test.go >/dev/null 2>&1 || { echo "in-scope files not tracked" >&2; exit 1; }
> echo "DRIFT_GIT_OK"
> ```
>
> Then run the pre-fix content-anchor block below (expected `DRIFT_ANCHORS_OK`,
> exit 0; line-number shifts alone are not a mismatch, content mismatch is STOP):
>
> ```bash
> test "$(grep -c 'taskStart := time.Now()' pkg/run/subagent.go || true)" = "1" || { echo "taskStart count != 1" >&2; exit 1; }
> test "$(grep -c 'RanFor:       formatRanFor(time.Since(taskStart))' pkg/run/subagent.go || true)" = "1" || { echo "RanFor formatRanFor count != 1" >&2; exit 1; }
> test "$(grep -c 'RanFor:   formatRanFor(failed.elapsed)' pkg/run/subagent.go || true)" = "1" || { echo "failed RanFor count != 1" >&2; exit 1; }
> test "$(grep -c 'func fanoutSummaryLine' pkg/run/subagent_report.go || true)" = "1" || { echo "fanoutSummaryLine count != 1" >&2; exit 1; }
> test "$(grep -c 'tool.ParseDuration(r.RanFor)' pkg/run/subagent_report.go || true)" = "1" || { echo "tool.ParseDuration(r.RanFor) count != 1" >&2; exit 1; }
> awk '/taskStart := time.Now\(\)/ { t = NR } /execRes, err := execGeneralSubagent\(/ { e = NR } END { exit !(t > e) }' pkg/run/subagent.go || { echo "taskStart is not after execGeneralSubagent before fix" >&2; exit 1; }
> test -z "$(gofmt -l pkg/run/subagent.go pkg/run/subagent_test.go)" || { echo "in-scope files not gofmt-clean at baseline" >&2; exit 1; }
> echo "DRIFT_ANCHORS_OK"
> ```

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（生产代码只移动 1 行 `taskStart` 赋值、订正 1 段注释；不改 `RanFor` 格式化表达式、不改失败/取消分支）
- **Depends on**: 代码前置依赖 none；**串行顺序约束**：必须先于 plan 479 执行（owner 串行顺序 **476 → 479**，`plans/479-run-state-write-failures-leave-a-trace.md` 的 `Depends on` 也明确写「必须 476 先落地」，因为 479 同改 `pkg/run/subagent.go` 与 `pkg/run/subagent_test.go`）。479 在 476 之后跑，所以 476 执行当刻 `002ae1f2` Top Drift 仍干净（已实测 `git diff 002ae1f2 b46f4aaf -- pkg/run/subagent.go pkg/run/subagent_test.go` 为空、当前 HEAD `b46f4aaf` 上两文件 `git status --porcelain` 为空）。479 与 476 函数级交集为零（479 目标是 `syncGeneralSubagentRunState` 与续跑 running 状态写入点，476 完全不碰；文本上 476 只让 `subagent.go` 在 `FanoutResult` 之后净 +1 行，按符号定位互不影响）。若发现 479 被违规提前落地导致 Top Drift 非空 → 按 STOP 报告 advisor，不要自行覆盖或改编计划。
  已逐一核对同批 567/568/570/573 的 `In scope` 均**不触碰**本计划 2 个文件：567（已合入 `b46f4aaf`：`a4a7c0dc`/`f89faab6`/`b46f4aaf`）改 `pkg/gateway/artifact_open*`、`pkg/tui/image_open*`、`editors/vscode/src/deliverableGate*`；568 改 `pkg/home/pathguard*`、`pkg/gateway/files_write*`；570 改 `pkg/channel/slack*`、`pkg/channel/channel.go`、`pkg/config/channels.go`；573 改 `pkg/gateway/controlplane*`、`pkg/telemetry/redact*`、必要时 `pkg/gateway/http_server.go`。
- **Category**: bug
- **Planned at**: commit `10a49b81`, 2026-12-10（原稿）
- **Refreshed at**: commit `b46f4aaff748f4a841d09f2608c4867157197ad1`（`b46f4aaf`，dev HEAD，2026-12-30）只读核对并干跑验证；Top Drift 基线 `002ae1f2`（这两个 in-scope 文件在 `002ae1f2..b46f4aaf` 之间零提交触碰）。
  **为什么严禁再用 `10a49b81` 当零 diff 锚**：原稿写于 `10a49b81`，此后 `cb136fa8` 把成功分支 `RanFor` 从 `tool.FormatDuration(...)` 改成 `formatRanFor(...)`、把 `fanoutSummaryLine` 的解析改成 `tool.ParseDuration`，`pkg/run/subagent_report.go` 自 `10a49b81` 已有 **`+4/−1`** 的已提交改动——拿 `10a49b81` 做零 diff 门在开工前就恒假。本计划 Top Drift 统一用 `002ae1f2`（仅限上述 2 个 in-scope 文件），提交后 scope 统一用你开工时记录的 `$BASE`。

## Why this matters

`subagent_fanout` 给派发方（模型）的报告里，每个任务一节，节头带 `ran_for=`。
**成功的任务报出来的 `ran_for` 永远是 `<0.1s`，不管这个子代理实际跑了一秒还是二十分钟。**

`pkg/run/subagent.go:4317-4324`（`registerFanoutTool` 内 fanout 的每任务 goroutine，成功分支，行号在 `b46f4aaf` 核对）：

```go
					taskStart := time.Now()
					results[i] = FanoutResult{
						Index:        i,
						Title:        title,
						Task:         task,
						SubagentType: subType,
						TaskID:       taskID,
						RanFor:       formatRanFor(time.Since(taskStart)),
```

`taskStart` 取在 `execGeneralSubagent(...)`（`subagent.go:4266`，整个子代理任务调用）**返回之后**，
所以 `time.Since(taskStart)` 量的只是「`execGeneralSubagent` 返回后到给 `RanFor` 赋值之间」相邻两条语句的间隔：
微秒级、远小于 100ms → `formatRanFor`（`subagent.go:4984-4989`，正值走 `tool.FormatDuration`，`FormatDuration` 对 `<100ms` 返回 `"<0.1s"`）拼出 `"<0.1s"`。

对照失败分支（`subagent.go:4303-4311`），它用的是子代理自己带出来的 `failed.elapsed`
（`RanFor:   formatRanFor(failed.elapsed)`，`:4307`）。`elapsed` 在 `dispatchSubagent`
（`subagent.go:5054`）里由 `:5074` 的 `started := time.Now()`（`startSubagent` 于 `:5068` 返回之后）
到 `:5093` 的 `time.Since(started)` 算出；fanout 走 `execGeneralSubagent` → `dispatchSubagent`
（`subagent.go:2575-2576`），不走续跑路径（续跑路径用 `r.prep.started`，在 `:3851`/`:4008`）。
所以**失败任务报的是真时长，成功任务报的是假的**。

后果有两层，都不只是「数字难看」：

1. **模型被喂了假事实。** 派发方靠这份报告决定下一步（哪个任务值得 `subagent_continue`、
   这批任务整体花了多久）。一个跑了 8 分钟的任务报 `<0.1s`，模型对成本的判断是错的。
2. **报告首行的「最慢任务时长」丢掉了所有成功任务。** `fanoutSummaryLine`
   （`pkg/run/subagent_report.go:184-211`，**本计划不改这个文件**，只在上下文和测试里引用）的 `:196-201` 是这样算 `longest` 的：

   ```go
   		// ran_for is the engine's own reading of a task's elapsed, which
   		// spells an hour as "8h 32m 48s"; the engine reads it back the one
   		// way it wrote it.
   		if d, ok := tool.ParseDuration(r.RanFor); ok && d > longest {
   			longest = d
   		}
   ```

   `tool.ParseDuration`（`pkg/tool/display_header.go:470-480`）去掉空格后走 `time.ParseDuration`，
   对 `"<0.1s"` 仍返回 `(0, false)`。于是成功任务的时长被这一行整个丢掉。今天首行
   `N tasks N ok N failed [<时长>]` 里的时长要么没有，要么来自某个失败任务——与「fanout 的时长＝
   最慢那个任务的时长」这条注释自陈的语义（`subagent_report.go:181-183`）相反。
   （注：`cb136fa8` 已把这里改成 `tool.ParseDuration`，`>=60s` 带空格的 `"8h 32m 48s"` 现在能读回，
   已有 `TestFanoutSummaryLineKeepsAnHourLongRanFor` 钉住；那部分不用动，剩下的就是成功路径计时点错位造成的 `<0.1s`。）

## Current state

以下行号均在当前 dev HEAD `b46f4aaff748f4a841d09f2608c4867157197ad1`（`002ae1f2..b46f4aaf` 未触碰 `subagent.go`/`subagent_test.go`/`subagent_report.go`/`display_header.go`）逐字核对。

**相关文件角色**：
- `pkg/run/subagent.go` — `FanoutResult` 定义、`registerFanoutTool`（含每任务 goroutine）、`formatRanFor`（**in scope**，仅改上述三处）。
- `pkg/run/subagent_test.go` — fanout 测试、`fixedSubagentExecutor` fake（**in scope**，仅改测试 fake 与新增两例测试）。
- `pkg/run/subagent_report.go` — 渲染节头 `fanoutSectionHeader` 与首行 `fanoutSummaryLine`（**NOT in scope，不改**；现有行为正确，被喂了错误数据）。

**`tool.FormatDuration` 的分档**（`pkg/tool/display_header.go:303-318`，逐字）：

```go
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < 100*time.Millisecond {
		return FormatDurationShortest
	}
	sec := d.Seconds()
	if sec >= 60 {
		return FormatWorkingElapsed(d)
	}
	if sec >= 10 {
		return fmt.Sprintf("%ds", int(sec))
	}
	return fmt.Sprintf("%.1fs", sec)
}
```

相关辅助（同文件及 `subagent.go`，只作上下文，不改）：
- `FormatDurationShortest = "<0.1s"`（`display_header.go:290`）。
- `FormatWorkingElapsed`（`display_header.go:496-509`）：`>=60s` 输出 `"1m 30s"`（`%dm %02ds`，`:504`）、`"8h 32m 48s"`（`%dh %02dm %02ds`，`:508`），**带空格**（90s 输出 `"1m 30s"`，不是 `"1m30s"`）。
- `tool.ParseDuration`（`display_header.go:470-480`）：先 `strings.TrimSpace`，再 `strings.ReplaceAll(..., " ", "")` 去掉所有空格，然后 `time.ParseDuration`；`""` 或解析失败返回 `(0, false)`。
- `formatRanFor`（`subagent.go:4984-4989`，逐字）：`tool.FormatDuration(elapsed)` 非空则原样返回，否则兜底 `tool.FormatDurationShortest`（`"<0.1s"`）——所以成功分支 `RanFor` 恒非空（极短或 `<=0` 时为 `"<0.1s"`）。

即对 `FormatDuration` 本身：`<=0` → `""`（`fanoutSummaryLine:207` 用它渲染 `longest`，`longest==0` 时首行不带时长）；`<100ms` → `"<0.1s"`（`tool.ParseDuration` **解不开**）；
其余形态（`"1.2s"`/`"12s"`/`"1m 30s"`/`"8h 32m 48s"`）`tool.ParseDuration` 都能解开。

**fanout 每任务 goroutine 顶部与并发边界**（`subagent.go:4246`、`:4261-4266`）：
父循环先在 `:4246` 拿 `sem`（`case sem <- struct{}{}:`），`:4261` `wg.Add(1)`，`:4262` `go func`；模型 pin 在进入循环前 `:4223-4230` 解析。
所以放在 goroutine 顶部的 `taskStart` **不含 fanout 自己的 `sem` 排队等待，也不是父调用起点时间**。
goroutine 开头逐字（`:4262-4266`）：

```go
				go func(i int, task, subType, title, worktree, taskID string) {
					defer wg.Done()
					defer func() { <-sem }()

					execRes, err := execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), fac, taskID, title, task, subType, worktree)
```

**节头只在非空时带 `ran_for=`，且 `ran_for=` 是节头最后一段**（`pkg/run/subagent_report.go:120-122`，前接 `task_id=` 在 `:117-119`）：

```go
	if ran := strings.TrimSpace(r.RanFor); ran != "" {
		head += " ran_for=" + ran
	}
```

**首行**（`pkg/run/subagent_report.go:203-210`）：基础串为 `fmt.Sprintf("%d tasks %d ok %d failed", len(results), ok, failed)`
（`:203`），仅当 `cancelled > 0` 时追加 `" %d cancelled"`（`:204-206`），最后 `tool.FormatDuration(longest)` 非空才追加 `" " + ran`
（`:207-209`）。`longest` 由 `:199` 的 `tool.ParseDuration` 累积；全 `"<0.1s"` 时首行恰好是 `"2 tasks 2 ok 0 failed"`（无尾随时长）。

**`FanoutResult` 的字段注释已经过时**（`pkg/run/subagent.go:337-347`）：

```go
	// Status is "cancelled" for a task whose subagent the user stopped; empty
	// otherwise, when OK and Error tell the outcome.
	Status string `json:"status,omitempty"`
	// TaskID, RanFor, ResetsAt and Next are set when the task's subagent
	// started and then failed: the account subagent_run gives, so the
	// dispatching agent continues that subagent instead of starting over.
	// RanFor is the elapsed the engine's own reading spells ("8h 32m 48s").
	TaskID   string `json:"task_id,omitempty"`
	RanFor   string `json:"ran_for,omitempty"`
	ResetsAt string `json:"resets_at,omitempty"`
	Next     string `json:"next,omitempty"`
```

这段注释把 `TaskID`/`RanFor`/`ResetsAt`/`Next` 说成「started and then failed 时设」，在 `b46f4aaf` 与实际不符：
- `TaskID`：成功设（`:4323`）、`subagentFailure` 设（`:4306`）、`subagentStopped` 也设（`:4275`）；
  跳过（`:4241`/`:4248`/`:4256`）或未形成 `subagentFailure`/`subagentStopped` 的普通 `err`（`:4314`）不设。
- `RanFor`：成功设（`:4324`）与 `subagentFailure` 设（`:4307`）；**停止分支不设**（`:4271-4280`），普通 `err`（`:4314`）也不设。
- `ResetsAt`：只在 `subagentFailure` 设（`:4308`）；`Next`：`subagentFailure`（`:4309`）与停止分支（`:4276`，`subagentStoppedAdvice`）都设。

**失败路径的时长来源（不要动）**：`subagentFailure.elapsed`（结构体 `subagent.go:4938-4942`），经 `formatRanFor`
渲染在 `subagentFailureForModel`（`subagent.go:4996-5013`，`:5007` 为 `line("ran_for", formatRanFor(f.elapsed))`，空则整行省略）
与 fanout 失败分支（`:4307`）。这两处量的是任务真实起点之后的墙钟时长，**是正确的**。
取消分支 `subagentStopped`（`subagent.go:4902-4905`）只有 `record` 与 `err`，没有 `elapsed` 字段。

**既有测试覆盖与测试名锚**（均在 `pkg/run/subagent_test.go`，除特别注明外）：
- `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`（`:2570` 起）：`:2589` 断言失败账目含 `"\nran_for: "`。
- `TestFanoutTellsTheDispatcherHowEachSubagentFailed`（`:2662` 起，至 `:2696` 左右）：`:2684` 断言失败 fanout 报告含 `"ran_for="`。
  全文件 `grep -c 'ran_for'` = **2**（仅 `:2589` 与 `:2684` 两行），`grep -c 'ran_for='` = **1**。
- `TestFanoutSummaryLineKeepsAnHourLongRanFor`（`:12322-12330`）：钉住 `fanoutSummaryLine` 能读回并输出带空格的 `"8h 32m 48s"`。
  因此新特征化测试里 90s 必须断言 `"1m 30s"`（带空格），断言 `"1m30s"` 必红。
- **成功路径的 `ran_for` 全仓没有任何测试**（这也是这个 bug 活到今天的原因）。
- 取消用例 `TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped`（`:2447` 起，fanout 段约 `:2500-2538`）断言
  `"## [1/2] Stopped cancelled"`（`:2511`）、`"next: " + subagentStoppedAdvice`（`:2512`）与 `facts.Tasks[0].Status == "cancelled"`（`:2536`）；
  它**没有**断言取消节不带 `ran_for=`（取消节不带 `ran_for=` 由取消分支不设 `RanFor` 且本计划不改该分支保证）。
- 聚焦正则 `'^(TestFanout|TestSubagentFanout)'` 选中 **16 个既有顶层测试**（8 个 `TestFanout*` + 8 个 `TestSubagentFanout*`），已实测 `-list` 计数 16、`-v` `^--- PASS: ` 计数 16、exit 0；只写 `-run 'TestFanout'` 会漏掉全部 8 个 `TestSubagentFanout*`。

**整包 `./pkg/run` 的既有环境失败（绝不写「整包 exit 0 / 全绿」门禁）**：
`orchestration_llm_test.go` 里有 4–5 条本机环境相关失败会随环境波动（5 个候选名：`TestActionHookRecordsTheRequestingSubagentOnTheAction`、
`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、
`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`；
在 `b46f4aaf` 本机实测整包基线红 **4 条**，其中 `TestAdoptedReminderCompactionUnique` 本轮通过，故计数在 4–5 间波动属正常）。
因此整包门禁必须是 **SAME-SET**（改前未动源码时先测出 `base.fails`/`base.rc`，改后测出 `after.fails`/`after.rc`，判据是失败测试名集合 `diff` 为空、`after.rc == base.rc`、两份日志零 `build failed`），
且**基线必须在应用 `s1` 之前完整跑完并落盘**（`base.rc` 生成、`BASELINE_RECORDED` 打印后才允许改 `subagent_test.go`，否则后台 `go test` 会读到加了新测试的文件，SAME-SET 失效）。
上述 5 个候选名都不匹配 `'^(TestFanout|TestSubagentFanout)'` 也不在 4 个守卫名里，聚焦与 `-race` 门禁必须 exit 0、零 FAIL。

**测试脚手架**（写新用例直接用，`pkg/run/subagent_test.go`）：
- `newSubagentToolsFor(t, exec)`（`:2362-2387`）建 state DB（`t.TempDir()`）、parent run、`Runner{... SubagentExecutor: exec}`、`RegisterSubagentTool`，
  返回 `(*agent.Agent, Factory, context.Context)`；用 `"subagent_type":"general-purpose"`、不带 `model` 的 fanout 参数在这条路径上已被取消用例（`:2500` 附近）验证可跑通。
- `fixedSubagentExecutor`（`:2750-2763`）的 `RunSubagentExec`（`:2823-2839`，receiver 名是 **`h`**）**整段持 `h.mu`**（`:2824-2825`）；
  它实现了全部 4 个 `SubagentExecutor` 方法（接口在 `subagent.go:5880-5898`；本类型其余三个方法实现在 `subagent_test.go:5160`、`:5177-5178`），
  可直接作为 `exec` 传给 `newSubagentToolsFor`，不需要再包一层执行器。全仓约 63 处 `fixedSubagentExecutor{...}` 字面量都是 keyed 或 `{}`，新增 `delay` 字段不破坏任何既有字面量编译。
- `aToolByName` 在 `subagent_test.go:3842`；`pkg/tool` 在该文件 import 别名是 `toolpkg`（`:33`，写 `tool.` 会编译不过），`strings`（`:19`）、`time`（`:23`）、`testing` 均已 import；
  `subagent.go` 已 import `"time"`（`:15`）与 `tool`（`:25`）。**两文件都零新增 import**。
- `subagentsEnabledConfig()`（`:569-575`）只开 `EnableSubagent`，`MaxParallelSubagents` 默认取 `DefaultMaxParallelSubagents() = runtime.NumCPU() - 1`
  （`pkg/config/agents.go:596-602`）。`max_parallel: 2` 在 NumCPU=2 时会被压成 1（串行），但每任务 `ran_for` 量的是各自墙钟、首行 `longest` 取最大值（非求和），
  两任务串行后每节与首行时长仍 `>=150ms`（格式化后至少 `100ms`），断言不受影响；NumCPU=1 默认容量 0 会被 `guardSubagentTool`（`:685-690`）拒绝，见 STOP 条件。

## Approach

**把计时点上移到 fanout 任务 goroutine 开头、紧挨 `execGeneralSubagent` 上一行，其它生产行为一律不动。**

1. 在 fanout 每任务 goroutine 的**最开头**（两个 `defer` 与空行之后、`execGeneralSubagent` **紧挨着的上一行**，中间不插注释行，保证 `-A1`/`-A2` 判据直接成立）取 `taskStart := time.Now()`；删掉成功分支里的旧 `taskStart := time.Now()`（`:4317`）。
   成功分支的 `RanFor:       formatRanFor(time.Since(taskStart)),`（`:4324`）**保持不动**——不要改回 `tool.FormatDuration`（`formatRanFor` 是 `cb136fa8` 统一后的时长拼写，与失败分支 `:4307` 一致）。
   移动后 `RanFor` 量的是「fanout worker goroutine 开始执行到这个任务成功返回」的真实墙钟时长，不再是相邻两条语句的微秒间隔。
2. **不改失败/取消/普通 error 路径**：失败分支继续用 `failed.elapsed`；取消分支（`subagentStopped`）今天不带 `RanFor`，本计划**不给它加**；普通非 failure/stopped 的 `err` 分支（`:4314`）也不动。
3. **订正 `FanoutResult` 的字段注释**（`:340-343`，4 行 → 5 行）：改成 Current state 核对的事实——`TaskID` 在成功/subagentFailure/停止分支设（普通 `err` 不设），`RanFor` 成功与失败设（stopped 与普通 `err` 不设），`ResetsAt` 只在 failure 设，`Next` 在 failure 与 stop 都设，普通 `err`/跳过/未启动的任务四个都不设。
4. **不引入 `time.Duration` 字段、不改 `subagent_report.go` 或 `formatRanFor`**：`FanoutResult` 是 JSON 出口（`json:"ran_for,omitempty"`），`fanoutSummaryLine` 用 `tool.ParseDuration` 读回展示串是既有设计；改结构体形状会牵动卡片事实（`fanoutCardFacts`，`subagent_report.go:168-179`），收益不抵风险。真正 `<100ms` 的任务 `RanFor` 仍是 `"<0.1s"`、仍进不了 `longest`——可接受，理由与后续扩展边界见 `Maintenance notes`。

## Commands you will need

所有 `go` 命令都在 worktree 根目录执行，并带 `PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、`CGO_ENABLED=1`、`-tags fts5`、worktree 外的 `FOREBRAIN_HOME`（`mktemp -d`）与已存在的私有 `GOTMPDIR`（`mktemp -d`）。
下表单元格不内嵌任何含竖线的 `-run` 正则；所有正则与完整自包含命令都在下方对应 Step 的 fenced `bash` 代码块里，执行时**只跑对应代码块**（Verify 块自带重定向到 `mktemp` 日志、`rc=$?` 即时捕获、`grep -c` 计数与显式 `test` 断言，切勿自己加 `| tail` 或管道吞掉退出码）。

| Purpose | Command（见下方代码块） | Expected on success |
|---|---|---|
| Bootstrap | 见下方 Git workflow 的 Bootstrap 代码块 | exit 0（末行 `test -z` 通过、静默） |
| Top Drift | 见顶部 blockquote 两个代码块 | `DRIFT_GIT_OK` 与 `DRIFT_ANCHORS_OK`，exit 0 |
| Step 0 状态与基线锚 | 见下方 Step 0 第一个代码块 | `STEP0_STATE_OK START_BASE=<40hex>`，`ran_for` 仅 2 行 |
| Step 0 聚焦基线 | 见下方 Step 0「基线聚焦 fanout + 4 守卫 + vet」代码块 | fan `-list` 16、`-v` 16/0；4 守卫 `-list` 各 1、合计 `-v` 4/0；vet `rc=0`；`S0_FOCUSED_BASELINE_OK` |
| 整包基线（改前） | 见下方 Step 0 后台启动块 + 短轮询块 + 基线记录块 | `BASE_STARTED` → 重复轮询至 `POLL_DONE` → `BASELINE_RECORDED`（`base.fails`/`base.rc` 落盘，0 `build failed`） |
| Step 1 行为红 | 见下方 Step 1 Verify 代码块 | `rc=1 top_pass=17 top_fail=1 build_failed=0`，失败含 `ran_for=<0.1s`，特征化用例 PASS，结尾打印 `S1_RED_OK` |
| Step 2 fanout 绿 | 见下方 Step 2「fanout 聚焦绿态」代码块 | `rc=0 top_pass=18 top_fail=0 build_failed=0`，`-list` 18，打印 `GREEN_FANOUT_OK` |
| Step 2 4 守卫绿 | 见下方 Step 2「4 个命名守卫绿态」代码块 | `-list` 各 1、合计 4；`-v` `rc=0 top_pass=4 top_fail=0`，打印 `GREEN_GUARDS_OK` |
| Step 2 `-race` 绿 | 见下方 Step 2「race 聚焦绿态」代码块 | `rc=0 top_pass=18 top_fail=0`，0 `DATA RACE`，打印 `GREEN_RACE_OK` |
| gofmt / vet / 架构棘轮 / 锚点 | 见下方 Step 2「格式、vet、架构棘轮与锚点」代码块 | `gofmt -l` 空、`go vet` rc 0、`go test ./pkg/architecture` `ok` rc 0、import 块零变化、打印 `GREEN_STATIC_OK` |
| 提交与 scope | 见下方 Step 3 两个代码块 | 提交过 `check-commit-message.sh`、trailer 各 1 行，scope 块打印 `SCOPE_AND_COMMITS_OK` |
| 整包 after SAME-SET | 见下方 Step 4 后台启动块 + 短轮询块 + SAME-SET 与清理块 | `diff` 无输出、`after.rc == base.rc`、0 `build failed`、打印 `SAME_SET_OK`、state 目录已删 |

## Scope

**In scope**（只能修改这 **2** 个文件；机器可读 `BEGIN EDIT` 块也只写这两个文件）：
- `pkg/run/subagent.go` — ① fanout goroutine 顶部插入 `taskStart := time.Now()`、删成功分支旧 `taskStart`（净行数不变）；② `FanoutResult` 的 `TaskID`/`RanFor`/`ResetsAt`/`Next` 字段注释订正（4 行 → 5 行，其上方文件净 +1 行）。
- `pkg/run/subagent_test.go` — ① `fixedSubagentExecutor` 加 `delay time.Duration` 字段，`RunSubagentExec` 在 `h.mu.Lock()` **之前** sleep；② 在 `TestFanoutTellsTheDispatcherHowEachSubagentFailed` 之后、`mapKeys` 之前插入两例新测试。

**Out of scope**（即使看起来相关也绝不修改、不 stage、不提交）：
- `pkg/run/subagent_report.go` — 渲染与 `tool.ParseDuration`（`:199`）/ `tool.FormatDuration`（`:207`）本身是对的；它自 `10a49b81` 已有他人提交的 `+4/−1` 改动，**绝不**把它纳入 diff 基线误报。本计划只在上下文与测试里引用它。
- `pkg/tool/display_header.go`（`FormatDuration`/`FormatWorkingElapsed`/`ParseDuration`/`FormatDurationShortest`）、`subagent.go` 的 `formatRanFor` 函数体与 `subagentFailureForModel`、失败分支 `failed.elapsed` 与取消分支 `subagentStopped`。
- 成功分支的 `RanFor:       formatRanFor(time.Since(taskStart))` 表达式（保持原样）、`FanoutResult` 的字段集合与 json tag、`fanoutCardFacts`（`subagent_report.go:168-179`）的键集合。
- `pkg/architecture/`（含 `cache_test.go` 的 `fanOutBudgets`：`"run": {current: 15, target: 12}`，`cache_test.go:225`，本计划不新增 import，预算 15 不动）、`scripts/package-graph.sh` 或任何 `scripts/` 文件。
- `plans/` 下所有文件（含 `plans/README.md` 与本计划文件的状态）、`.git/` 下所有文件（含 `.git/info/exclude`）、前端 / VS Code / webview 代码、任何其他文件。
- **不新增任何 import**（两文件现有 import 已覆盖全部所需包）；不跑 `make ui`；不新增平台分支（遵守三平台常设规则，owner 2026-12-08）。

## Git workflow

- 你由 dispatch 放进隔离 worktree（分支名以 dispatch 实际给你的为准）；不要自己创建/重命名 worktree 或分支，不要 push、不要 merge、不要 rebase 到别的分支。
- **提交时机**：全计划只做 **Step 3 的一次提交**（`git commit -s`）。Step 1 故意只放测试并处于行为红状态，**不要在 Step 1 或 Step 2 中途提交**；Step 0/1/2 都不要运行任何 `git add`/`git commit`/`git reset`/`git checkout`/`git stash`。
- **Bootstrap（在任何 `go` 命令前执行一次；幂等，重跑安全）**：
  `.gitignore` 写的是带尾斜杠的 `third_party/libtokenizers/`、`third_party/pdfium/`，所以必须在 worktree 内建**真实目录**、只链接里面明确命名的平台子目录（绝不盲链 `*`，主仓 `libtokenizers` 内有历史自指 symlink）；`third_party/silk` 是 tracked 目录，**绝不往它里面链接或覆盖它**；不跑 `make ui`，不动 `.git/info/exclude`。末尾 `test -z "$(git status --porcelain)"` 必须 exit 0（无输出即成功）：

  ```bash
  MAIN="/Users/doudou/workspace/unionj-cloud/forebrain-harness"
  mkdir -p third_party/libtokenizers third_party/pdfium
  for sub in libtokenizers pdfium; do
    for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
      if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ]; then
        ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
      fi
    done
  done
  test -d third_party/silk || { echo "tracked third_party/silk missing" >&2; exit 1; }
  mkdir -p pkg/gateway/dist; cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
  test -z "$(git status --porcelain)"
  ```

- **提交信息规则**（对齐 `scripts/check-commit-message.sh` 与仓库惯例）：
  - 标题 conventional commit：`type(scope): subject`，本计划用 `fix(run): measure fanout task elapsed from the start of the task`（62 字符、冒号后小写、句尾无句号、≤100 字符）。
  - `Executed-by:` 必须写**你自己 UI footer 的 `Model@Effort`**（含 provider 前缀的展示模型名@effort）。本次派发预期是 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；**若你自身可见的 UI footer 与此不同，把模板里这一行改成你自己 footer 的 `Model@Effort` 原值**。绝不写内部 model id（如 `kmodel`），正文里也不要再出现第二行以 `Executed-by:` 开头的文字。
  - `scripts/check-commit-message.sh` 只校验标题与 `Executed-by`，不校验 `Signed-off-by`。模板先校验消息文件 `$msg`，再用**同一个** `$msg` 执行 `git commit -s -F "$msg"`（`-s` 自动追加 `Signed-off-by: wubin1989 <328454505@qq.com>`），提交后显式核对 `Signed-off-by` 与 `Executed-by` 各恰好 1 行、`kmodel` 为 0，并对提交后的 message 再跑一次脚本。
  - Step 3 的 scope 块必须在**单次 shell 调用**里整段执行，并把 `BASE='...'` 的单引号占位文字替换成你 Step 0 记录下来的开工 `git rev-parse HEAD` 完整 40 位小写 hex（**字面量粘贴**，不要在提交后再用 `HEAD` 当 `BASE`，也不要写成 `$(cat ...)` 动态读取）。

## Steps

### Step 0: 改前环境、基线（聚焦绿 + 整包 SAME-SET 基线）与负证（任何编辑之前完成）

**本步全部代码块必须在 `s1` 任何一行落到 `subagent_test.go` 之前跑完。**
特别注意：Step 0 第 4–6 小段（整包后台基线）必须跑到 `base.rc` 生成且基线记录块打印 `BASELINE_RECORDED` 之后，才允许进入 Step 1——绝不能让基线 `go test` 还在后台编译/运行时去改测试文件。

0.1 先跑 `Git workflow` 里的 Bootstrap 代码块（若已引导过可重跑，幂等），然后跑下面状态与基线锚代码块（在 `$STATE` 记录开工 `$BASE` 与序列号）：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
mkdir -p "$STATE"
BASE=$(git rev-parse HEAD) || exit 1
printf '%s\n' "$BASE" > "$STATE/start_head"
printf '%s\n' "0" > "$STATE/seq"
test -z "$(git status --porcelain)" || { echo "worktree must be clean before Step 0" >&2; git status --porcelain; exit 1; }
test "$(grep -c 'taskStart := time.Now()' pkg/run/subagent.go || true)" = "1" || exit 1
test "$(grep -c 'ran_for' pkg/run/subagent_test.go || true)" = "2" || exit 1
grep -n 'taskStart := time.Now()' pkg/run/subagent.go
grep -n 'ran_for' pkg/run/subagent_test.go
echo "STEP0_STATE_OK START_BASE=$BASE STATE=$STATE"
```

期望打印 `taskStart` 一行（修复前在 `subagent.go:4317` 成功分支内、`execGeneralSubagent` 之后）与 `ran_for` 恰好两行（`subagent_test.go:2589` 的 `"\nran_for: "` 与 `:2684` 的 `"ran_for="`），最后 `STEP0_STATE_OK START_BASE=...` 且 exit 0。
**把输出的 `START_BASE=` 后面那串 40 位 hex 抄下来**（Step 3 scope 块要字面粘贴）。

0.2 基线聚焦 fanout（16/0）+ 4 个命名守卫（`-list` 各 1、合计 `-v` 4/0）+ `go vet` 基线：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s0.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s0.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

log=$(mktemp /private/tmp/fb-476-s0-fanlist.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -list '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
rc=$?
n=$(grep -c '^Test' "$log" || true)
echo "s0 fan -list: rc=$rc count=$n"
if [ "$rc" != "0" ] || [ "$n" != "16" ]; then cat "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s0-fanpre.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -v -run '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
echo "s0 fan pre: rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$bf"
if [ "$rc" != "0" ] || [ "$top_pass" != "16" ] || [ "$top_fail" != "0" ] || [ "$bf" != "0" ]; then tail -n 60 "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
rm -f "$log"

for g in \
  '^TestFanoutTellsTheDispatcherHowEachSubagentFailed$' \
  '^TestSubagentRunTellsTheDispatcherHowItsSubagentFailed$' \
  '^TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped$' \
  '^TestFanoutSummaryLineKeepsAnHourLongRanFor$'
do
  log=$(mktemp /private/tmp/fb-476-s0-glist.XXXXXX) || exit 1
  go test -tags fts5 ./pkg/run -list "$g" > "$log" 2>&1
  rc=$?
  n=$(grep -c '^Test' "$log" || true)
  echo "s0 guard -list $g: rc=$rc count=$n"
  if [ "$rc" != "0" ] || [ "$n" != "1" ]; then cat "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
  rm -f "$log"
done

log=$(mktemp /private/tmp/fb-476-s0-guard.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -v -run '^(TestFanoutTellsTheDispatcherHowEachSubagentFailed|TestSubagentRunTellsTheDispatcherHowItsSubagentFailed|TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped|TestFanoutSummaryLineKeepsAnHourLongRanFor)$' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
echo "s0 guards pre: rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$bf"
if [ "$rc" != "0" ] || [ "$top_pass" != "4" ] || [ "$top_fail" != "0" ] || [ "$bf" != "0" ]; then tail -n 60 "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s0-vet.XXXXXX) || exit 1
go vet -tags fts5 ./pkg/run > "$log" 2>&1
rc=$?
echo "s0 go vet ./pkg/run rc=$rc"
if [ "$rc" != "0" ]; then cat "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
rm -f "$log"
rm -rf "$FH" "$GT"
test -z "$(git status --porcelain)" || { git status --porcelain; exit 1; }
echo "S0_FOCUSED_BASELINE_OK"
```

期望依次打印 `s0 fan -list: rc=0 count=16`、`s0 fan pre: rc=0 top_pass=16 top_fail=0 build_failed=0`、4 行 `s0 guard -list ... rc=0 count=1`、
`s0 guards pre: rc=0 top_pass=4 top_fail=0 build_failed=0`、`s0 go vet ./pkg/run rc=0`，最后 `S0_FOCUSED_BASELINE_OK` 且 exit 0。
（`^--- PASS: ` 与 `^--- FAIL: ` 顶格锚定只数顶层测试，子测试行有缩进不计入；`grep -c` 在无匹配时返回 1，故用 `$(grep -c ... || true)` 取值。）

0.3 整包 `./pkg/run` **后台启动块**（在未改动的 pristine 源码上启动；工作树非完全干净则拒绝启动）：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
mkdir -p "$STATE" || exit 1
test -z "$(git status --porcelain)" || { echo "refusing baseline: worktree not pristine" >&2; git status --porcelain; exit 1; }
seq=$(cat "$STATE/seq" 2>/dev/null || echo 0)
seq=$((seq + 1))
printf '%s\n' "$seq" > "$STATE/seq"
printf '%s\n' "$seq" > "$STATE/base.seq"
rm -f "$STATE/base.rc" "$STATE/base.rc.tmp" "$STATE/base.log" "$STATE/base.fails"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-base.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-base.XXXXXX) || exit 1
(
  FOREBRAIN_HOME="$FH" GOTMPDIR="$GT" go test -tags fts5 ./pkg/run -count=1 > "$STATE/base.log" 2>&1
  rc=$?
  printf '%s\n' "$rc" > "$STATE/base.rc.tmp" && mv "$STATE/base.rc.tmp" "$STATE/base.rc"
  rm -rf "$FH" "$GT"
) </dev/null >"$STATE/base.launch.log" 2>&1 &
echo "BASE_STARTED pid=$! seq=$seq"
```

期望立刻（<1s）打印 `BASE_STARTED pid=... seq=...` 且 exit 0（后台子 shell 已重定向 stdin/stdout/stderr，不会卡住当前 shell 调用）。`.rc` 用 `.tmp` + `mv` 原子落盘。

0.4 整包基线**短轮询块**（每次最多 15×10s = 150s，低于 3 分钟前台上限）：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
i=0
while [ ! -s "$STATE/base.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -s "$STATE/base.rc" ]; then
  echo "POLL_DONE kind=base rc=$(cat "$STATE/base.rc") polls=$i"
else
  echo "POLL_CONTINUE kind=base waited_s=$((i * 10)) — re-run this same poll block until POLL_DONE"
fi
```

- 若输出以 `POLL_CONTINUE` 开头：**原样重复运行本短轮询块**，不要改跑前台 `go test`，直到看到 `POLL_DONE kind=base rc=...`。
- 看到 `POLL_DONE` 后（`rc` 是基线 `go test` 的真实退出码，本机因环境失败通常为 `1`）运行下面的基线记录块：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
test -s "$STATE/base.rc" || { echo "base.rc missing — baseline not finished" >&2; exit 1; }
base_rc=$(cat "$STATE/base.rc")
awk '/^--- FAIL: / {print $3}' "$STATE/base.log" | sort -u > "$STATE/base.fails"
bf=$(grep -c 'build failed' "$STATE/base.log" || true)
nfail=$(wc -l < "$STATE/base.fails" | tr -d ' ')
echo "base_rc=$base_rc base_fail_count=$nfail build_failed_lines=$bf"
cat "$STATE/base.fails"
test "$bf" = "0" || { echo "baseline has build failed" >&2; exit 1; }
if [ "$nfail" != "0" ]; then
  test "$base_rc" -ne 0 || { echo "base.fails non-empty but base.rc=0" >&2; exit 1; }
else
  test "$base_rc" = "0" || { echo "base.fails empty but base.rc nonzero" >&2; exit 1; }
fi
test -z "$(grep -E '^Test(Fanout|SubagentFanout)' "$STATE/base.fails" || true)" || { echo "fanout tests failed in full baseline" >&2; exit 1; }
printf 'done\n' > "$STATE/base.done"
echo "BASELINE_RECORDED"
```

期望打印 `base_rc=... base_fail_count=... build_failed_lines=0`、失败测试名列表（本机 4–5 条 `orchestration_llm_test.go` 环境失败名，按测试名列出、剥离了每次会变的 `(0.00s)` 时间后缀）与最后的 `BASELINE_RECORDED`，exit 0。
若 `build failed` 非 0 或 fanout 测试出现在基线失败里 → STOP（说明环境/基线本身不满足计划前提，原样保留 `$STATE/base.log` 报告 advisor）。

### Step 1: 先写会行为红的新回归测试（只改 `pkg/run/subagent_test.go`，`group=s1`）

前置自检：Step 0 的 `BASELINE_RECORDED` 已打印、`$STATE/base.done` 与 `$STATE/base.rc` 已存在，`pkg/run/subagent.go` 尚未有任何改动。
用正常文件编辑工具**依次**应用下面 3 个 `group=s1` 的 EDIT 块（每个 `Find` 在 `pkg/run/subagent_test.go` 必须 `strings.Count == 1`；三个块全部应用完后再跑本步 Verify，**不要**动 `subagent.go`）：

1. 给测试 fake `fixedSubagentExecutor` 加 `delay time.Duration` 字段（只在构造字面量赋值、之后只读，不加锁也无 `-race` 竞争）：

<!-- BEGIN EDIT id=s1-delay-field path=pkg/run/subagent_test.go group=s1 -->
Find:
```go
type fixedSubagentExecutor struct {
	mu              sync.Mutex
	output          string
	task            string
	superviseID     string
	parentRunID     string
	sessionID       string
	workerSessionID string
	subagentType    string
	model           string
	pinnedModel     string
	forkChild       bool
	hookAgentID     string
}
```
Replace with:
```go
type fixedSubagentExecutor struct {
	mu              sync.Mutex
	output          string
	task            string
	superviseID     string
	parentRunID     string
	sessionID       string
	workerSessionID string
	subagentType    string
	model           string
	pinnedModel     string
	forkChild       bool
	hookAgentID     string
	delay           time.Duration
}
```
<!-- END EDIT -->

2. 在 `RunSubagentExec` 取 `h.mu` **之前** sleep（receiver 名是 `h`，写 `h.delay`，**不要**写成 `exec.delay`；也**不要**在持锁期间 sleep——`RunSubagentExec` 整段持 `h.mu` 并读写 `h.task`/`h.sessionID` 等字段，持锁睡会阻塞并发断言）。`h.delay == 0` 时完全跳过 sleep，其余约 63 处既有 `fixedSubagentExecutor{...}` 调用行为不变：

<!-- BEGIN EDIT id=s1-delay-sleep path=pkg/run/subagent_test.go group=s1 -->
Find:
```go
func (h *fixedSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
```
Replace with:
```go
func (h *fixedSubagentExecutor) RunSubagentExec(ctx context.Context, req SubagentExecRequest) (string, error) {
	if h.delay > 0 {
		time.Sleep(h.delay)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
```
<!-- END EDIT -->

3. 插入两例新测试（插在 `TestFanoutTellsTheDispatcherHowEachSubagentFailed` 尾部与 `mapKeys` 之间）：

<!-- BEGIN EDIT id=s1-tests path=pkg/run/subagent_test.go group=s1 -->
Find:
```go
	if err == nil || !strings.Contains(err.Error(), subagentFailedLead) {
		t.Fatalf("fail_fast error = %v, want the failed task's account", err)
	}
}

func mapKeys(m map[string]any) []string {
```
Replace with:
```go
	if err == nil || !strings.Contains(err.Error(), subagentFailedLead) {
		t.Fatalf("fail_fast error = %v, want the failed task's account", err)
	}
}

// A successful fanout task reports the time it actually ran, not the few
// microseconds between execGeneralSubagent returning and RanFor being read.
func TestFanoutReportsHowLongASuccessfulTaskRan(t *testing.T) {
	exec := &fixedSubagentExecutor{output: "probe answered", delay: 150 * time.Millisecond}
	a, _, callCtx := newSubagentToolsFor(t, exec)
	fanTool, ok := aToolByName(a, "subagent_fanout")
	if !ok {
		t.Fatal("subagent_fanout not registered")
	}
	args := `{"tasks":[{"title":"Probe","prompt":"answer briefly","subagent_type":"general-purpose"},{"title":"Second","prompt":"answer briefly","subagent_type":"general-purpose"}],"max_parallel":2}`
	out, err := fanTool.Handle(callCtx, args)
	if err != nil {
		t.Fatalf("subagent_fanout: %v", err)
	}
	report, ok := out.(string)
	if !ok {
		t.Fatalf("subagent_fanout output = %T, want string", out)
	}
	for _, prefix := range []string{"## [1/2] Probe ok", "## [2/2] Second ok"} {
		found := false
		for _, line := range strings.Split(report, "\n") {
			if !strings.HasPrefix(line, prefix) {
				continue
			}
			found = true
			_, ran, hasRan := strings.Cut(line, " ran_for=")
			if !hasRan {
				t.Fatalf("successful task section has no ran_for: %q", line)
			}
			d, parsed := toolpkg.ParseDuration(ran)
			if !parsed || d < 100*time.Millisecond {
				t.Fatalf("successful task has ran_for=%s, want a duration >= 100ms (parsed %v, ok=%v)", ran, d, parsed)
			}
		}
		if !found {
			t.Fatalf("report missing section %q:\n%s", prefix, report)
		}
	}
	summary := strings.SplitN(report, "\n", 2)[0]
	const summaryPrefix = "2 tasks 2 ok 0 failed "
	rest := strings.TrimPrefix(summary, summaryPrefix)
	if rest == summary {
		t.Fatalf("fanout summary line = %q, want prefix %q plus a duration", summary, summaryPrefix)
	}
	d, parsed := toolpkg.ParseDuration(rest)
	if !parsed || d < 100*time.Millisecond {
		t.Fatalf("fanout summary duration = %q, want a duration >= 100ms (parsed %v, ok=%v)", rest, d, parsed)
	}
}

// fanoutSummaryLine takes the longest parseable task duration and spells it
// the engine's own way ("1m 30s"); "<0.1s" never enters longest.
func TestFanoutSummaryLineTakesTheLongestTask(t *testing.T) {
	line := fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "1m30s"}, {OK: true, RanFor: "12s"}, {OK: false, RanFor: "<0.1s"}})
	if !strings.Contains(line, "1m 30s") {
		t.Fatalf("fanoutSummaryLine = %q, want it to contain the longest task's 1m 30s", line)
	}
	short := fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "<0.1s"}})
	if strings.Contains(short, "0.1s") {
		t.Fatalf("fanoutSummaryLine = %q, want no duration when every task reports <0.1s", short)
	}
	if toolpkg.FormatDuration(0) != "" {
		t.Fatalf("toolpkg.FormatDuration(0) = %q, want empty string", toolpkg.FormatDuration(0))
	}
}

func mapKeys(m map[string]any) []string {
```
<!-- END EDIT -->

**为什么这三处写法是承重的（不要「顺手优化」）**：
- 只用既有符号（`fanoutSummaryLine`、`FanoutResult`、`newSubagentToolsFor`、`aToolByName`、`toolpkg.ParseDuration`、`toolpkg.FormatDuration`）和测试文件内的 `delay` 字段，**零新增生产符号、零新增 import** → 在未改生产代码的 BASE 上直接编译通过，红是纯行为断言失败而非 `undefined` 编译红。
- `delay = 150ms` 但断言 `>= 100ms` 而非 `>= 150ms`：`tool.FormatDuration` 在 100ms–10s 用 `%.1fs`，150ms 可能四舍五入成 `"0.1s"`（解析回 100ms）；`>=100ms` 已足够区分旧 bug 的微秒级 `<0.1s`。**不写时长上界**：CI 高负载或 `-race` 只会拉长墙钟，加上界只制造 flaky。
- 解析器用 `toolpkg.ParseDuration`（与 `fanoutSummaryLine` 同一个解析器），并用 `strings.Cut(line, " ran_for=")` 取节尾整段：若极端卡顿导致任务墙钟超过 60s，拼写会是带空格的 `"1m 05s"`，`toolpkg.ParseDuration` 能去空格读回，而裸 `time.ParseDuration` 或正则 `\S+` 会误报。
- 节头断言在前、首行断言在后：修复前第一轮会在第一节 `ran_for=<0.1s` 处 `t.Fatalf`，同轮不会执行到首行断言（首行断言在修复后转绿，这是预期顺序，不是漏测）。
- 第 2 例输入 `"1m30s"` 能被 `tool.ParseDuration` 读回 90s，`fanoutSummaryLine` 输出经 `FormatDuration` → `FormatWorkingElapsed` 拼成带空格的 `"1m 30s"`，故断言 `"1m 30s"`（**带空格**，写 `"1m30s"` 会修复前后都红）。第 2 例是修复前即绿的特征化用例。

**Verify（红态门禁，必须全部断言成立才进入 Step 2）**：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
test -f "$STATE/base.done" && test -s "$STATE/base.rc" || { echo "run Step 0 baseline before Step 1" >&2; exit 1; }
test -z "$(git status --porcelain -- pkg/run/subagent.go)" || { echo "subagent.go must be untouched in Step 1" >&2; exit 1; }
test -z "$(gofmt -l pkg/run/subagent_test.go)" || { echo "subagent_test.go is not gofmt-formatted" >&2; gofmt -l pkg/run/subagent_test.go; exit 1; }

export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s1.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s1.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

log=$(mktemp /private/tmp/fb-476-s1-list.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -list '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
lrc=$?
ln=$(grep -c '^Test' "$log" || true)
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s1-red.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -v -run '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
target_fail=$(grep -c '^--- FAIL: TestFanoutReportsHowLongASuccessfulTaskRan ' "$log" || true)
char_pass=$(grep -c '^--- PASS: TestFanoutSummaryLineTakesTheLongestTask ' "$log" || true)
symptom=$(grep -c 'ran_for=<0.1s' "$log" || true)
echo "S1_RED_COUNTS list_rc=$lrc list_count=$ln rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$bf target_fail=$target_fail char_pass=$char_pass symptom_lines=$symptom"
grep 'successful task has ran_for=' "$log" || true
rm -f "$log"
rm -rf "$FH" "$GT"

test "$lrc" = "0" || { echo "go test -list failed rc=$lrc" >&2; exit 1; }
test "$ln" = "18" || { echo "expected -list count 18, got $ln" >&2; exit 1; }
test "$rc" = "1" || { echo "expected red rc=1, got $rc (rc=0 means test unexpectedly green -> STOP)" >&2; exit 1; }
test "$top_pass" = "17" || { echo "expected top_pass=17 (16 existing + characterization), got $top_pass" >&2; exit 1; }
test "$top_fail" = "1" || { echo "expected top_fail=1, got $top_fail" >&2; exit 1; }
test "$bf" = "0" || { echo "unexpected build failed lines: $bf" >&2; exit 1; }
test "$target_fail" = "1" || { echo "expected TestFanoutReportsHowLongASuccessfulTaskRan to be the failing test" >&2; exit 1; }
test "$char_pass" = "1" || { echo "expected TestFanoutSummaryLineTakesTheLongestTask to PASS before fix" >&2; exit 1; }
test "$symptom" -ge 1 || { echo "expected failure output to contain ran_for=<0.1s" >&2; exit 1; }
echo "S1_RED_OK"
```

期望打印 `S1_RED_COUNTS list_rc=0 list_count=18 rc=1 top_pass=17 top_fail=1 build_failed=0 target_fail=1 char_pass=1 symptom_lines=...`（`symptom_lines >= 1`），
随后一行 `... successful task has ran_for=<0.1s, want a duration >= 100ms (parsed 0s, ok=false)`（把该行原文贴进最终报告），最后 `S1_RED_OK` 且 exit 0。
**若报 `undefined` 或 `build failed`**：说明测试代码抄错或 `s1` 块没应用全（绝不要在生产代码里新建 helper 去让它编译过），回查 3 个 `s1` 块是否全部应用，仍不行则 STOP。
**若 `rc=0`（第 1 例修复前提前绿）**：STOP 报告实测输出，不要放宽断言（见 STOP conditions）。

### Step 2: 修生产计时点与字段注释（只改 `pkg/run/subagent.go`，`group=s2`）

把 Step 1 的测试留着不动，用正常文件编辑工具**依次**应用下面 3 个 `group=s2` 的 EDIT 块（目标全部是 `pkg/run/subagent.go`，每个 `Find` 计数必须 `==1`；**三个块全部应用完之后**再跑本步 Verify）：

1. 在 fanout goroutine 最开头、两个 defer 之后、`execGeneralSubagent` **紧挨着的上一行**插入 `taskStart := time.Now()`（不插多余注释行，保证相邻判据直接成立）：

<!-- BEGIN EDIT id=s2-taskstart-begin path=pkg/run/subagent.go group=s2 -->
Find:
```go
				go func(i int, task, subType, title, worktree, taskID string) {
					defer wg.Done()
					defer func() { <-sem }()

					execRes, err := execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), fac, taskID, title, task, subType, worktree)
```
Replace with:
```go
				go func(i int, task, subType, title, worktree, taskID string) {
					defer wg.Done()
					defer func() { <-sem }()

					taskStart := time.Now()
					execRes, err := execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), fac, taskID, title, task, subType, worktree)
```
<!-- END EDIT -->

2. 删掉成功分支里 `execGeneralSubagent` 返回之后的旧 `taskStart := time.Now()`（`RanFor:       formatRanFor(time.Since(taskStart)),` 表达式原样保留）：

<!-- BEGIN EDIT id=s2-taskstart-remove-old path=pkg/run/subagent.go group=s2 -->
Find:
```go
						results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: err.Error(), OK: false}
						return
					}
					taskStart := time.Now()
					results[i] = FanoutResult{
```
Replace with:
```go
						results[i] = FanoutResult{Index: i, Title: title, Task: task, SubagentType: subType, Worktree: worktree, Error: err.Error(), OK: false}
						return
					}
					results[i] = FanoutResult{
```
<!-- END EDIT -->

3. 订正 `FanoutResult` 的 `TaskID`/`RanFor`/`ResetsAt`/`Next` 字段注释（4 行 → 5 行；字段集合与 json tag 不动）：

<!-- BEGIN EDIT id=s2-ranfor-comment path=pkg/run/subagent.go group=s2 -->
Find:
```go
	// TaskID, RanFor, ResetsAt and Next are set when the task's subagent
	// started and then failed: the account subagent_run gives, so the
	// dispatching agent continues that subagent instead of starting over.
	// RanFor is the elapsed the engine's own reading spells ("8h 32m 48s").
```
Replace with:
```go
	// TaskID is set on success, subagent failure and stop; RanFor — the
	// elapsed the engine's own reading spells ("8h 32m 48s") — is set when it
	// succeeded or failed (a stopped task gets no RanFor). ResetsAt is set on
	// failure; Next is set on failure (how to continue) or on a stop (stop
	// advice). Plain-error, skipped or never-started tasks set none of these.
```
<!-- END EDIT -->

**Verify（绿态门禁，四个代码块依次运行，全部 exit 0）**：

① fanout 聚焦绿态（既有 16 + 新增 2 = 18 个顶层用例）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s2f.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s2f.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

log=$(mktemp /private/tmp/fb-476-s2-flist.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -list '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
lrc=$?
ln=$(grep -c '^Test' "$log" || true)
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s2-fan.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -v -run '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
echo "S2_FANOUT list_rc=$lrc list_count=$ln rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$bf"
if [ "$lrc" != "0" ] || [ "$ln" != "18" ] || [ "$rc" != "0" ] || [ "$top_pass" != "18" ] || [ "$top_fail" != "0" ] || [ "$bf" != "0" ]; then tail -n 60 "$log"; fi
rm -f "$log"
rm -rf "$FH" "$GT"

test "$lrc" = "0" && test "$ln" = "18" || { echo "fanout -list mismatch" >&2; exit 1; }
test "$rc" = "0" && test "$top_pass" = "18" && test "$top_fail" = "0" && test "$bf" = "0" || { echo "fanout green gate failed" >&2; exit 1; }
echo "GREEN_FANOUT_OK"
```

② 4 个命名守卫（其中 `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed` 与 `TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped` 不被 fanout 正则覆盖，必须显式跑）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s2g.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s2g.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

for g in \
  '^TestFanoutTellsTheDispatcherHowEachSubagentFailed$' \
  '^TestSubagentRunTellsTheDispatcherHowItsSubagentFailed$' \
  '^TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped$' \
  '^TestFanoutSummaryLineKeepsAnHourLongRanFor$'
do
  log=$(mktemp /private/tmp/fb-476-s2-glist1.XXXXXX) || exit 1
  go test -tags fts5 ./pkg/run -list "$g" > "$log" 2>&1
  rc=$?
  n=$(grep -c '^Test' "$log" || true)
  echo "guard -list $g: rc=$rc count=$n"
  if [ "$rc" != "0" ] || [ "$n" != "1" ]; then cat "$log"; rm -f "$log"; rm -rf "$FH" "$GT"; exit 1; fi
  rm -f "$log"
done

log=$(mktemp /private/tmp/fb-476-s2-glistall.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -list '^(TestFanoutTellsTheDispatcherHowEachSubagentFailed|TestSubagentRunTellsTheDispatcherHowItsSubagentFailed|TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped|TestFanoutSummaryLineKeepsAnHourLongRanFor)$' > "$log" 2>&1
lrc=$?
ln=$(grep -c '^Test' "$log" || true)
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s2-guard.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -v -run '^(TestFanoutTellsTheDispatcherHowEachSubagentFailed|TestSubagentRunTellsTheDispatcherHowItsSubagentFailed|TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped|TestFanoutSummaryLineKeepsAnHourLongRanFor)$' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
echo "S2_GUARDS list_rc=$lrc list_count=$ln rc=$rc top_pass=$top_pass top_fail=$top_fail build_failed=$bf"
if [ "$lrc" != "0" ] || [ "$ln" != "4" ] || [ "$rc" != "0" ] || [ "$top_pass" != "4" ] || [ "$top_fail" != "0" ] || [ "$bf" != "0" ]; then tail -n 60 "$log"; fi
rm -f "$log"
rm -rf "$FH" "$GT"

test "$lrc" = "0" && test "$ln" = "4" || { echo "combined guard -list mismatch" >&2; exit 1; }
test "$rc" = "0" && test "$top_pass" = "4" && test "$top_fail" = "0" && test "$bf" = "0" || { echo "guard green gate failed" >&2; exit 1; }
echo "GREEN_GUARDS_OK"
```

③ `-race` 聚焦 fanout（含共用 `fixedSubagentExecutor` 的并发 sleep）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s2r.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s2r.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

log=$(mktemp /private/tmp/fb-476-s2-race.XXXXXX) || exit 1
go test -tags fts5 ./pkg/run -count=1 -race -v -run '^(TestFanout|TestSubagentFanout)' > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
races=$(grep -c 'DATA RACE' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
echo "S2_RACE rc=$rc top_pass=$top_pass top_fail=$top_fail data_race_lines=$races build_failed=$bf"
if [ "$rc" != "0" ] || [ "$top_pass" != "18" ] || [ "$top_fail" != "0" ] || [ "$races" != "0" ] || [ "$bf" != "0" ]; then tail -n 80 "$log"; fi
rm -f "$log"
rm -rf "$FH" "$GT"

test "$rc" = "0" && test "$top_pass" = "18" && test "$top_fail" = "0" || { echo "race fanout tests failed" >&2; exit 1; }
test "$races" = "0" || { echo "DATA RACE detected" >&2; exit 1; }
test "$bf" = "0" || { echo "race run had build failed" >&2; exit 1; }
echo "GREEN_RACE_OK"
```

④ 格式、`go vet`、`pkg/architecture` 全包（含 `fanOutBudgets` 棘轮）、import 零变化、计时点与测试锚：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-s2v.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-s2v.XXXXXX) || exit 1
export FOREBRAIN_HOME="$FH" GOTMPDIR="$GT"

fmt_out=$(gofmt -l pkg/run/subagent.go pkg/run/subagent_test.go)
echo "gofmt_out=[$fmt_out]"

log=$(mktemp /private/tmp/fb-476-s2-vet.XXXXXX) || exit 1
go vet -tags fts5 ./pkg/run > "$log" 2>&1
vrc=$?
if [ "$vrc" != "0" ]; then cat "$log"; fi
rm -f "$log"

log=$(mktemp /private/tmp/fb-476-s2-arch.XXXXXX) || exit 1
go test -tags fts5 ./pkg/architecture -count=1 > "$log" 2>&1
arc=$?
arch_ok=$(grep -c '^ok' "$log" || true)
arch_fail=$(grep -c '^FAIL' "$log" || true)
grep '^ok' "$log" || true
if [ "$arc" != "0" ] || [ "$arch_fail" != "0" ]; then cat "$log"; fi
rm -f "$log"
rm -rf "$FH" "$GT"

echo "vet_rc=$vrc arch_rc=$arc arch_ok=$arch_ok arch_fail=$arch_fail"
test -z "$fmt_out" || { echo "gofmt non-empty: $fmt_out" >&2; exit 1; }
test "$vrc" = "0" || { echo "go vet ./pkg/run failed" >&2; exit 1; }
test "$arc" = "0" && test "$arch_ok" -ge 1 && test "$arch_fail" = "0" || { echo "pkg/architecture failed" >&2; exit 1; }

test -z "$(git diff HEAD -- pkg/architecture)" || { echo "pkg/architecture must not be touched" >&2; exit 1; }
test "$(grep -c 'current: 15, target: 12' pkg/architecture/cache_test.go || true)" = "1" || { echo "fanOutBudgets run budget changed" >&2; exit 1; }
test -z "$(git diff HEAD -- pkg/run/subagent_report.go pkg/tool/display_header.go)" || { echo "out-of-scope renderer/format files modified" >&2; exit 1; }

for f in pkg/run/subagent.go pkg/run/subagent_test.go; do
  cur=$(mktemp /private/tmp/fb-476-impcur.XXXXXX) || exit 1
  base=$(mktemp /private/tmp/fb-476-impbase.XXXXXX) || exit 1
  sed -n '/^import (/,/^)/p' "$f" > "$cur"
  git show "HEAD:$f" | sed -n '/^import (/,/^)/p' > "$base"
  diff -u "$base" "$cur"
  drc=$?
  rm -f "$cur" "$base"
  test "$drc" = "0" || { echo "import block changed in $f" >&2; exit 1; }
done

test "$(grep -c 'taskStart := time.Now()' pkg/run/subagent.go || true)" = "1" || { echo "taskStart count != 1" >&2; exit 1; }
test "$(grep -cF 'execRes, err := execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), fac, taskID, title, task, subType, worktree)' pkg/run/subagent.go || true)" = "1" || { echo "fanout execGeneralSubagent call site count != 1" >&2; exit 1; }
grep -n -A2 'taskStart := time.Now()' pkg/run/subagent.go
awk '/taskStart := time.Now\(\)/ { t = NR } /execRes, err := execGeneralSubagent\(/ { e = NR } END { exit !(t > 0 && e == t + 1) }' pkg/run/subagent.go || { echo "taskStart is not immediately above execGeneralSubagent" >&2; exit 1; }
test "$(grep -c 'RanFor:       formatRanFor(time.Since(taskStart))' pkg/run/subagent.go || true)" = "1" || { echo "success RanFor expression changed" >&2; exit 1; }
test "$(grep -c 'RanFor:   formatRanFor(failed.elapsed)' pkg/run/subagent.go || true)" = "1" || { echo "failure RanFor expression changed" >&2; exit 1; }

fn_ran=$(sed -n '/^func TestFanoutReportsHowLongASuccessfulTaskRan/,/^}/p' pkg/run/subagent_test.go | grep -c 'ran_for=' || true)
echo "new test ran_for= count=$fn_ran"
test "$fn_ran" -ge 1 || { echo "new test does not assert ran_for=" >&2; exit 1; }
test "$(grep -c '^func TestFanoutSummaryLineTakesTheLongestTask(' pkg/run/subagent_test.go || true)" = "1" || { echo "characterization test func missing" >&2; exit 1; }
test "$(grep -c 'time.Sleep(h.delay)' pkg/run/subagent_test.go || true)" = "1" || { echo "h.delay sleep count != 1" >&2; exit 1; }
awk '/^func \(h \*fixedSubagentExecutor\) RunSubagentExec/ { infn=1 } infn && /time.Sleep\(h.delay\)/ { s=NR } infn && /h.mu.Lock\(\)/ { l=NR } infn && /^}/ { exit !(s > 0 && l > s) }' pkg/run/subagent_test.go || { echo "sleep must be before h.mu.Lock inside RunSubagentExec" >&2; exit 1; }

echo "GREEN_STATIC_OK"
```

期望四块分别打印 `GREEN_FANOUT_OK`、`GREEN_GUARDS_OK`、`GREEN_RACE_OK`、`GREEN_STATIC_OK` 且全部 exit 0。
聚焦 `go test` 已证明 `pkg/run` 生产代码与测试编译通过，无需再单独 `go build`。

### Step 3: 提交并核对提交消息与 scope（相对字面量 `BASE`）

前置：Step 2 四个绿态 Verify 代码块全部 exit 0；本步**不做** `gofmt -w` 以外的任何源码改动（前面 Verify 已确认 `gofmt -l` 为空，所以正常情况零额外改动）。
确认你自己 UI footer 的 `Model@Effort`：若与模板中 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 不同，先把下一行 heredoc 里那一行改成你自己 footer 的原值（绝不写 `kmodel`）。
然后在**一次 shell 调用**里运行下面的提交模板块：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
test -f "$STATE/base.done" || { echo "missing baseline record" >&2; exit 1; }
test "$(git rev-parse HEAD)" = "$(cat "$STATE/start_head")" || { echo "HEAD moved before Step 3 — unexpected commit" >&2; exit 1; }
test -z "$(gofmt -l pkg/run/subagent.go pkg/run/subagent_test.go)" || { echo "gofmt not clean" >&2; exit 1; }
want_status=$(printf ' M pkg/run/subagent.go\n M pkg/run/subagent_test.go')
got_status=$(git status --porcelain)
test "$got_status" = "$want_status" || { echo "unexpected worktree state before commit: [$got_status]" >&2; exit 1; }

msg=$(mktemp /private/tmp/fb-476-commit.XXXXXX) || exit 1
cat > "$msg" <<'EOF'
fix(run): measure fanout task elapsed from the start of the task

Start each fanout task clock immediately before execGeneralSubagent runs
instead of after it returns, and describe RanFor/TaskID/ResetsAt/Next
accurately on FanoutResult. Failure and stop paths are unchanged.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { rm -f "$msg"; exit 1; }
git add pkg/run/subagent.go pkg/run/subagent_test.go || { rm -f "$msg"; exit 1; }
git commit -s -F "$msg" || { rm -f "$msg"; exit 1; }
rm -f "$msg"

chk=$(mktemp /private/tmp/fb-476-cmsg.XXXXXX) || exit 1
git log -1 --format=%B > "$chk" || { rm -f "$chk"; exit 1; }
scripts/check-commit-message.sh "$chk"
crc=$?
body=$(cat "$chk")
rm -f "$chk"

so_total=$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)
so_id=$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)
eb_total=$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)
kmodel_n=$(printf '%s\n' "$body" | grep -c 'kmodel' || true)
echo "COMMIT_CHECK crc=$crc so_total=$so_total so_id=$so_id eb_total=$eb_total kmodel=$kmodel_n"

test "$crc" = "0" || { echo "committed message failed check-commit-message.sh" >&2; exit 1; }
test "$so_total" = "1" && test "$so_id" = "1" || { echo "Signed-off-by count/identity mismatch" >&2; exit 1; }
test "$eb_total" = "1" || { echo "Executed-by count != 1" >&2; exit 1; }
test "$kmodel_n" = "0" || { echo "internal kmodel id present in message" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "worktree not clean after commit" >&2; git status --porcelain; exit 1; }
echo "COMMIT_TEMPLATE_OK $(git rev-parse HEAD)"
```

期望打印 `COMMIT_CHECK crc=0 so_total=1 so_id=1 eb_total=1 kmodel=0` 与 `COMMIT_TEMPLATE_OK <40hex>`，exit 0。
把 `COMMIT_TEMPLATE_OK` 后面的提交 SHA 报给 advisor。

接着在**一次 shell 调用**里运行下面的 scope/提交核对块：先把第一行 `BASE='...'` 里的占位文字**替换为你 Step 0 记录的 `START_BASE` 那串 40 位小写 hex 字面量**（**不要**用 `HEAD` 或 `$(git rev-parse HEAD)` 替换——提交后再读 `HEAD` 当 `BASE` 会让范围恒空、门变假绿）：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: paste literal 40-hex start HEAD" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "BASE must be 40 hex chars" >&2; exit 1; }
commits=$(git rev-list "$BASE..HEAD") || exit 1
test -n "$commits" || { echo "no commits in $BASE..HEAD" >&2; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | sort)
want=$(printf '%s\n' pkg/run/subagent.go pkg/run/subagent_test.go | sort)
test -z "$(git status --porcelain)" || { echo "worktree not clean:" >&2; git status --porcelain; exit 1; }
test "$got" = "$want" || { echo "scope mismatch: got=[$got] want=[$want]" >&2; exit 1; }
for c in $commits; do
  bfile=$(mktemp /private/tmp/fb-476-scopemsg.XXXXXX) || exit 1
  git log -1 --format=%B "$c" > "$bfile" || { rm -f "$bfile"; exit 1; }
  scripts/check-commit-message.sh "$bfile" || { rm -f "$bfile"; exit 1; }
  body=$(cat "$bfile")
  rm -f "$bfile"
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1" || { echo "bad Signed-off-by count in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "wrong signoff identity in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" || { echo "bad Executed-by count in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c 'kmodel' || true)" = "0" || { echo "kmodel leaked in $c" >&2; exit 1; }
done
echo "SCOPE_AND_COMMITS_OK"
```

期望输出恰好一行 `SCOPE_AND_COMMITS_OK` 且 exit 0。

### Step 4: 整包 `./pkg/run` 修后 SAME-SET 与基线状态清理（提交后跑，不改任何文件）

提交已完成（`git status --porcelain` 为空），`go test` 只写 gitignored 路径与 worktree 外临时目录。
本步仍用后台启动 + 短轮询，跑完后做 SAME-SET 判据，通过后删除本 worktree 的 `$STATE` 目录（若 SAME-SET 失败则保留 `$STATE` 现场供 STOP 排查，不要删日志）。

4.1 后台启动块（确认 `$STATE/base.fails`/`base.rc` 仍在且工作树干净后才启动）：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
mkdir -p "$STATE" || exit 1
test -f "$STATE/base.fails" && test -s "$STATE/base.rc" || { echo "missing baseline files — do not run Step 4 before Step 0 baseline" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "worktree must be clean at Step 4 (committed in Step 3)" >&2; exit 1; }
seq=$(cat "$STATE/seq" 2>/dev/null || echo 0)
seq=$((seq + 1))
printf '%s\n' "$seq" > "$STATE/seq"
printf '%s\n' "$seq" > "$STATE/after.seq"
rm -f "$STATE/after.rc" "$STATE/after.rc.tmp" "$STATE/after.log" "$STATE/after.fails"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
FH=$(mktemp -d /private/tmp/fb-476-fh-after.XXXXXX) || exit 1
GT=$(mktemp -d /private/tmp/fb-476-gt-after.XXXXXX) || exit 1
(
  FOREBRAIN_HOME="$FH" GOTMPDIR="$GT" go test -tags fts5 ./pkg/run -count=1 > "$STATE/after.log" 2>&1
  rc=$?
  printf '%s\n' "$rc" > "$STATE/after.rc.tmp" && mv "$STATE/after.rc.tmp" "$STATE/after.rc"
  rm -rf "$FH" "$GT"
) </dev/null >"$STATE/after.launch.log" 2>&1 &
echo "AFTER_STARTED pid=$! seq=$seq"
```

期望立刻打印 `AFTER_STARTED pid=... seq=...` 且 exit 0。

4.2 短轮询块（最多 15×10s = 150s；若 `POLL_CONTINUE` 则原样重跑本块直到 `POLL_DONE`）：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
i=0
while [ ! -s "$STATE/after.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -s "$STATE/after.rc" ]; then
  echo "POLL_DONE kind=after rc=$(cat "$STATE/after.rc") polls=$i"
else
  echo "POLL_CONTINUE kind=after waited_s=$((i * 10)) — re-run this same poll block until POLL_DONE"
fi
```

4.3 看到 `POLL_DONE kind=after rc=...` 后，运行下面的 SAME-SET 判据与状态目录清理块：

```bash
STATE="/private/tmp/fb-476-state-$(basename "$PWD")"
test -s "$STATE/after.rc" || { echo "after.rc missing — run/poll Step 4 background run first" >&2; exit 1; }
test -f "$STATE/base.fails" && test -s "$STATE/base.rc" || { echo "baseline files missing" >&2; exit 1; }
base_rc=$(cat "$STATE/base.rc")
after_rc=$(cat "$STATE/after.rc")
awk '/^--- FAIL: / {print $3}' "$STATE/after.log" | sort -u > "$STATE/after.fails"
base_bf=$(grep -c 'build failed' "$STATE/base.log" || true)
after_bf=$(grep -c 'build failed' "$STATE/after.log" || true)
nb=$(wc -l < "$STATE/base.fails" | tr -d ' ')
na=$(wc -l < "$STATE/after.fails" | tr -d ' ')
echo "SAME_SET_SUMMARY base_rc=$base_rc after_rc=$after_rc base_fails=$nb after_fails=$na base_bf=$base_bf after_bf=$after_bf"
echo "--- base.fails ---"
cat "$STATE/base.fails"
echo "--- after.fails ---"
cat "$STATE/after.fails"
diff -u "$STATE/base.fails" "$STATE/after.fails"
drc=$?
if [ "$after_bf" != "0" ] || [ "$base_bf" != "0" ]; then
  echo "build failed lines found in full pkg/run logs (base=$base_bf after=$after_bf)" >&2
  exit 1
fi
test "$drc" = "0" || { echo "SAME-SET FAIL SET DIFF NON-EMPTY (state dir kept at $STATE)" >&2; exit 1; }
test "$after_rc" = "$base_rc" || { echo "rc mismatch base_rc=$base_rc after_rc=$after_rc" >&2; exit 1; }
if [ -s "$STATE/after.fails" ]; then
  test "$after_rc" -ne 0 || { echo "after.fails non-empty but after.rc=0" >&2; exit 1; }
else
  test "$after_rc" = "0" || { echo "after.fails empty but after.rc nonzero" >&2; exit 1; }
fi
echo "SAME_SET_OK"
rm -rf "$STATE"
test ! -e "$STATE" || exit 1
test -z "$(git status --porcelain)" || { git status --porcelain; exit 1; }
```

期望 `diff -u` 段**没有任何 diff 输出**、`drc=0`、`after_rc == base_rc`、两份日志 `bf` 均为 0，打印 `SAME_SET_OK` 后删除 `$STATE`，最后 `git status --porcelain` 为空、exit 0。
（把 `SAME_SET_SUMMARY` 行、`base.fails` 与 `after.fails` 的测试名列表一并贴进最终报告。）

## Test plan

1. **成功任务的 `ran_for` 是真时长**（`TestFanoutReportsHowLongASuccessfulTaskRan` 节头断言，**承重行为红用例**）：
   两个任务各睡 150ms（sleep 在 `h.mu` 之外），`## [1/2] Probe ok` 与 `## [2/2] Second ok` 两节都必须有 `ran_for=`，且 `toolpkg.ParseDuration` 解析成功（排除 `<0.1s`）并 **`>= 100ms`**（不写 `>=150ms` 防 `%.1f` 舍入；不写上限抗 CI 负载）。
   修复前红在该测试第一节报 `ran_for=<0.1s`。
2. **首行时长来自最慢任务**（同一测试函数内节头之后的断言，修复后转绿）：`strings.SplitN(report, "\n", 2)[0]` 以 `"2 tasks 2 ok 0 failed "` 开头，尾随部分 `toolpkg.ParseDuration` 可解且 `>= 100ms`。
   如实说明：修复前第 1 条先 `t.Fatalf`，所以红日志里打印的是第 1 节的 `ran_for=<0.1s`，不会同轮打印首行失败；首行断言由修复后绿态（`GREEN_FANOUT_OK`）验证。
   全 `<0.1s` 时首行不带时长由第 3 条钉住。
3. **`fanoutSummaryLine` 取最长且按引擎格式拼写**（`TestFanoutSummaryLineTakesTheLongestTask`，纯函数特征化，**修复前即绿**，不依赖任何新生产符号）：
   输入 `RanFor` 为 `"1m30s"`、`"12s"`、`"<0.1s"`，输出含 **`"1m 30s"`**（带空格）；全 `"<0.1s"` 的一批不含 `"0.1s"`；`toolpkg.FormatDuration(0) == ""`。
   与既有 `TestFanoutSummaryLineKeepsAnHourLongRanFor`（`"8h 32m 48s"`）互补。结构参照同文件既有 `fanoutSummaryLine` 纯函数测试（如 `TestFanoutSummaryLineKeepsAnHourLongRanFor`）直接构造 `[]FanoutResult` 字面量。
4. **失败路径不变**：既有 `TestFanoutTellsTheDispatcherHowEachSubagentFailed`（`subagent_test.go:2662`）与 `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`（`:2570`）在 4 守卫与 fanout 套件中均绿（证明没把失败路径时长或 `subagent_run` 失败账目改掉）。
5. **取消路径不变**：既有 `TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped`（`:2447`）仍绿——钉住 `"## [1/2] Stopped cancelled"`、`"next: " + subagentStoppedAdvice` 与 `facts.Tasks[0].Status == "cancelled"`。
   覆盖边界如实写明：该既有用例未直接断言取消节不带 `ran_for=`；取消节不带 `ran_for=` 由取消分支代码（`subagent.go:4271-4280` 不设 `RanFor`）与本计划不改该分支保证，不为它扩大生产改动。
6. **验证命令与计数汇总**（全部命令见 Step 0/1/2/4 对应 fenced 代码块，均带 `PKG_CONFIG_PATH`/`CGO_ENABLED=1`/`-tags fts5`/scratch `FOREBRAIN_HOME`/`GOTMPDIR`）：
   - `'^(TestFanout|TestSubagentFanout)'`：改前 `-list` 16、`-v` 16/0 → `s1` 后 `-list` 18、`-v` **17 pass / 1 fail**（红）→ `s2` 后 `-v` **18/0**、`-race` **18/0** 零 `DATA RACE`。
   - 4 个命名守卫：`go test -list` 单个 `^Name$` 正则各选 **1** 个、合并正则选 **4** 个；`-v` 运行 `^--- PASS: ` **4**、`^--- FAIL: ` **0**（改前与改后均绿，基线在 `s1` 前采集）。
   - `gofmt -l`（两 in-scope 文件）空、`go vet -tags fts5 ./pkg/run` exit 0、`go test -tags fts5 ./pkg/architecture -count=1` 全包 `ok`（`fanOutBudgets["run"]` 15 不动）、两文件 import 块与 `HEAD` 逐字节相同。
   - 整包 `./pkg/run`（非 `-race`）在 `s1` 前 pristine 基线与 Step 4 各跑一次后台 + 短轮询，按失败测试名排序集合做 SAME-SET（`diff` 空、`after.rc == base.rc`、零 `build failed`）。

## Done criteria

Machine-checkable，以下全部成立（`plans/README.md` 与本计划文件状态由 advisor 维护，executor 从不修改/提交它们）：

- [ ] 顶部 Drift 在改动前跑出 `DRIFT_GIT_OK` 与 `DRIFT_ANCHORS_OK`（相对 `002ae1f2` 两 in-scope 文件 diff/status 均空，5 条内容锚与 pre-fix `taskStart` 在 `execGeneralSubagent` 之后成立）；未使用 `10a49b81` 作为任何零 diff 判据。
- [ ] Step 0 在任何编辑前完成并记录：起始 `START_BASE` 40 hex 与 `$STATE/start_head` 一致；`STEP0_STATE_OK`（`taskStart` 1 处、`ran_for` 2 行）；聚焦基线 `s0 fan -list: rc=0 count=16`、`s0 fan pre: rc=0 top_pass=16 top_fail=0 build_failed=0`、4 守卫各自 `-list` `count=1` 与 `s0 guards pre: rc=0 top_pass=4 top_fail=0 build_failed=0`、`s0 go vet ./pkg/run rc=0`、`S0_FOCUSED_BASELINE_OK`；整包基线在 `s1` 前完整跑完并打印 `BASELINE_RECORDED`（`build_failed_lines=0`，`base.fails`/`base.rc` 落盘，fanout 测试不在基线失败里）。
- [ ] Step 1 只改 `pkg/run/subagent_test.go`（`pkg/run/subagent.go` `git status --porcelain` 为空），`s1` 三个块全部应用，`gofmt -l pkg/run/subagent_test.go` 为空；Step 1 Verify 打印 `S1_RED_COUNTS` 满足 `list_rc=0 list_count=18 rc=1 top_pass=17 top_fail=1 build_failed=0 target_fail=1 char_pass=1 symptom_lines>=1`、失败行含 `ran_for=<0.1s`，末尾 `S1_RED_OK` exit 0（无 `undefined`、无 `build failed`）。
- [ ] Step 2 `s2` 三个块全部应用在 `pkg/run/subagent.go` 后，四个绿态块依次 exit 0：
  - `GREEN_FANOUT_OK`：`list_rc=0 list_count=18 rc=0 top_pass=18 top_fail=0 build_failed=0`；
  - `GREEN_GUARDS_OK`：4 个单守卫 `-list` 各 `count=1`、合并 `list_count=4`、`rc=0 top_pass=4 top_fail=0 build_failed=0`；
  - `GREEN_RACE_OK`：`rc=0 top_pass=18 top_fail=0 data_race_lines=0 build_failed=0`；
  - `GREEN_STATIC_OK`：`gofmt -l` 两文件空、`vet_rc=0`、`go test -tags fts5 ./pkg/architecture -count=1` `arc=0` 且 `ok` 行 ≥1 且无 `FAIL` 行、`pkg/architecture` 与 `subagent_report.go`/`display_header.go` 相对 `HEAD` 零 diff、`fanOutBudgets` 的 `current: 15, target: 12` 仍在且计数 1、两文件 import 块与 `HEAD` `diff` 为空（零新 import）。
- [ ] Step 2 锚点断言全过：`grep -c 'taskStart := time.Now()'` = 1 且 fanout 完整 `execGeneralSubagent(WithSubagentModelOverride(...))` 调用行 `grep -cF` 计数 1 且恰在 `taskStart` 下一行（`awk` 行差 `e == t + 1`）；成功 `RanFor:       formatRanFor(time.Since(taskStart))` 与失败 `RanFor:   formatRanFor(failed.elapsed)` 各计数 1；`TestFanoutReportsHowLongASuccessfulTaskRan` 函数体内 `ran_for=` 计数 ≥1；`^func TestFanoutSummaryLineTakesTheLongestTask(` 计数 1；`time.Sleep(h.delay)` 全文件计数 1 且在 `RunSubagentExec` 内行号小于 `h.mu.Lock()`。
- [ ] Step 3 提交模板块 exit 0 并打印 `COMMIT_CHECK crc=0 so_total=1 so_id=1 eb_total=1 kmodel=0` 与 `COMMIT_TEMPLATE_OK <sha>`；只 `git add` 了两个 in-scope 文件并 `git commit -s`；字面量 `BASE` scope 块在单次 `/bin/sh` 调用里 exit 0 打印 `SCOPE_AND_COMMITS_OK`（40 hex 校验通过、`git rev-list "$BASE..HEAD"` 非空、`git diff --name-only "$BASE" HEAD` 排序后恰好是 `pkg/run/subagent.go` 与 `pkg/run/subagent_test.go` 两行、所有提交过 `scripts/check-commit-message.sh` 且 `Signed-off-by: wubin1989 <328454505@qq.com>` 与 `Executed-by` 各 1 行、`kmodel` 为 0、`git status --porcelain` 完全为空）。
- [ ] Step 4 SAME-SET 通过：`diff -u "$STATE/base.fails" "$STATE/after.fails"` 无输出且 `drc=0`、`after_rc == base_rc`、两日志 `build failed` 行数均为 0，打印 `SAME_SET_OK`，随后 `$STATE` 目录被删除（`test ! -e "$STATE"` 成立）且 `git status --porcelain` 仍为空。
- [ ] 最终报告包含：字面 `START_BASE`、提交 SHA、Step 1 红态失败原文（含 `ran_for=<0.1s`）与计数 `17/1`、Step 2 绿态计数（fanout 18/0、守卫 4/0、`-race` 18/0、`vet`/`gofmt`/`architecture` 结果）、Step 4 `base_rc`/`after_rc` 与基线/修后失败测试名集合（证明 SAME-SET diff 为空）。`plans/README.md` 与本计划文件未被 executor 修改（包含在上述 `git diff --name-only "$BASE" HEAD` 恰好 2 文件与 `git status --porcelain` 为空之内）。

## STOP conditions

触发下面任意一条立即停止并报告（保留现场日志与实测输出，不要即兴改设计、放宽断言或扩大 scope）：

1. 顶部 Top Drift 两 git 命令任一非空（例如 479 被违规提前执行，或他人已在 `subagent.go`/`subagent_test.go` 留有未提交改动），或五条内容锚/`gofmt` 基线任一不成立（行号漂移不算，内容不一致算）。
2. 修复前 `taskStart := time.Now()` 已经位于 `execGeneralSubagent` 调用之前（`awk` 判据失败，说明该计时点已被别人修过）——STOP 报告，不重复改。
3. Bootstrap 块末尾 `test -z "$(git status --porcelain)"` 非空、或 `third_party/silk` 缺失/被改动——STOP 报告环境差异，不要动 `.git/info/exclude` 或 `silk`。
4. Step 0 基线聚焦套件不是 `rc=0`（fan 16/0 或守卫 4/0），或 `go vet` 基线非 0，或基线整包日志出现 `build failed`、fanout 测试出现在基线失败集合里——STOP 报告基线实测输出。
5. Step 0 整包后台基线在 900s（90 次短轮询）后仍未产出 `base.rc`——STOP 报告并附上 `$STATE/base.log` 尾部，不要在前台无限等或直接跳到 Step 1 改文件。
6. Step 1 编译失败（`undefined`、import 错误、`build failed` 计数非 0）——说明 `s1` 块未全部正确应用或测试抄写偏离；只检查并修正 `s1` 块应用本身，绝不在 `subagent.go` 新建生产 helper 来凑编译，若核对后仍失败则 STOP。
7. Step 1 第 1 例（`TestFanoutReportsHowLongASuccessfulTaskRan`）在修复前就是绿的（`rc` 非 1 或 `target_fail` 非 1，例如两行之间恰好发生 >100ms GC/调度停顿或 `FormatDuration` 分档已变）——STOP 报告实测输出，**不要放宽断言**，也不要为造红去改 `subagent.go`。
8. Step 1 第 2 例（`TestFanoutSummaryLineTakesTheLongestTask` 特征化用例）在修复前没绿（`char_pass != 1`）——说明 `fanoutSummaryLine`/`FormatDuration`/`ParseDuration` 分档或拼写已漂移；STOP，不要改断言去凑。
9. 本机 `runtime.NumCPU() == 1` 导致 `subagentsEnabledConfig()` 默认并发容量为 0、`subagent_fanout` 返回 `subagent capacity is 0`——STOP 报告实测环境（不要在生产代码里绕过容量门）。
10. 发现取消路径（`subagentStopped`）也需要时长，或需要改 `FanoutResult` 字段集合/json tag、`fanoutCardFacts` 键集合、`pkg/run/subagent_report.go`、`pkg/tool/display_header.go`、`formatRanFor` 函数体或 `fanOutBudgets` 才能修成功——STOP 报告，另立计划，**不要**给 `subagentStopped` 或其 `record` 加 `elapsed` 字段。
11. 既有失败路径用例（`TestFanoutTellsTheDispatcherHowEachSubagentFailed`、`TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`）或取消用例（`TestAwaitedSubagentStoppedByTheUserIsAnsweredAsStopped`）转红，或 `-race` 出现 `DATA RACE`——STOP 报告失败原文（说明改到了失败/取消语义或引入了竞争），不要继续提交。
12. Step 3 提交/scope 块非零退出（如 `git status --porcelain` 非空、`BASE` 非法、出现第 3 个改动文件、缺 `Signed-off-by`/`Executed-by` 或含 `kmodel`），或 Step 4 SAME-SET `diff` 非空、`after.rc != base.rc`、日志含 `build failed`（Step 4 失败时 `$STATE` 已被刻意保留）——STOP 报告完整差异与失败测试名，不要把新出现的失败归因给环境就直接放行。

## Maintenance notes

- **与 479 的串行契约（给后续维护者/advisor）**：owner 串行顺序为 **476 → 479**。476 只改 `FanoutResult` 类型注释（`subagent.go:340-343`，4 行 → 5 行，使 `subagent.go` 其后所有行**净 +1 行**）与 `registerFanoutTool` 内 goroutine 顶部/成功分支各一行移动（净 0 行），外加 `subagent_test.go` 中段与 `fixedSubagentExecutor`；479 的 `syncGeneralSubagentRunState`（当前 `:2759` 起）与续跑 running 状态写入点（当前在 `startSubagentContinuation`/`openSubagentContinuationRun` 附近）与 476 零函数交集，476 合并后这些符号仅因注释 +1 行而后移 1 行（479 定位必须按符号，不要硬编码旧行号）。若 479 被排到 476 前面执行，476 的 `002ae1f2` Top Drift 会非空并触发 STOP，届时应由 advisor 重新核对刷新 476，而不是执行器现场绕过。
- **展示串的有损往返**：`FanoutResult.RanFor` 是展示串，`fanoutSummaryLine`（`subagent_report.go:199`）用 `tool.ParseDuration` 读回时长。`>=60s` 带空格的 `"1m 30s"`/`"8h 32m 48s"` 已能去空格读回；真正 `<100ms` 的 `"<0.1s"` 仍解不开。今天可接受（真正 <100ms 的任务不可能是最慢的那个；若一批全 <100ms，首行不带时长与写 `<0.1s` 等价）。若将来要求全 `<100ms` 批次也精确，正确做法是给 `FanoutResult` 加一个不导出的 `time.Duration` 字段（`subagent_report.go` 与 `subagent.go` 同在 package `run`，可直接读）或改 JSON 形状，**而不是**改全仓共用展示契约 `tool.FormatDuration` 的分档。
- **计时语义（墙钟，边界如实）**：成功 `ran_for` 起点在 fanout worker goroutine 顶部（fanout 自己的 `sem` 槽在 `:4246` 已拿到、`go func` 在 `:4262` 启动之后），终点在 `execGeneralSubagent` 成功返回后：
  - **不含** fanout `sem` 排队等待和父循环前的模型 pin 解析（`:4223-4230`），也不等于父调用起点时间；
  - **含** `execGeneralSubagent` 内的启动准备（`prepareSubagentExecutionResolved`/`startSubagent`）、`ch.exec` 槽与进程级 `flight` 信号量等待（`executeSubagent` 的 `getSubagentFlight`，`subagent.go:705`）、子代理运行本身（含等审批、`awaitUserMessage` 阻塞在 `ch.wake` 上，`subagent.go:1357`）与收尾。
  失败路径 `failed.elapsed`（`subagent.go:5074`–`:5093`）从 `startSubagent` 返回后才起算：两边都是任务墙钟量级、可比较，但起点边界差这一段准备/等待（新起点并非与 `failed.elapsed` 逐字节同起点）。不要把它改成「模型请求累计时长」（那是 `persistRunUsage` 一侧的另一个量）。
- **非功能与扩展点**：热路径只把原本就有的 1 次 `time.Now()` 提前到 goroutine 开头，零新增系统调用/分配/import；`h.delay` 仅在测试构造时写入、运行期只读且 `0` 时跳过 `time.Sleep`，`h.mu` 外 sleep 不串行化并发任务、不引入 `-race` 竞争；新测试只睡 150ms（NumCPU=2 串行时约 300ms），对套件耗时影响可忽略。新增 fanout 终止分支时，若该分支要带 `ran_for`，必须复用 goroutine 开头这同一个 `taskStart`，不要在分支里再取一次 `time.Now()`——那正是本 bug 的形状。
- **测试 fake 维护**：`fixedSubagentExecutor` 新增 `delay` 字段后，后续维护者如需给某个用例设置 sleep，仍必须保持 sleep 在 `h.mu.Lock()` 之前；把 `delay` 改为运行期动态修改而不加同步会引入数据竞争（当前约定是构造时赋值后只读）。

## Review notes

- **本次刷新相对原稿（`10a49b81` 版）与只读 explorer 报告的取舍（author 记录）**：
  - 保留 explorer R1–R12 核定的根因、两文件 scope、6 处 `old`/`new` 精确替换语义（此处落成 `s1` 3 个 EDIT 块于 `pkg/run/subagent_test.go`、`s2` 3 个 EDIT 块于 `pkg/run/subagent.go`；`s2` 把计时点 2 块与 `FanoutResult` 注释块合在同一生产组，一次应用完后跑绿态门禁）。`subagent_report.go` 不改，只在上下文/测试里引用；成功 `RanFor` 保持 `formatRanFor(time.Since(taskStart))`。
  - 修正原稿三处必坏点：`"1m30s"` → `"1m 30s"`（带空格）；Test plan `>=150ms` 与 Step 1 `>=100ms` 矛盾统一为 `>=100ms`（无上限）；`exec.delay` → `h.delay` 且在 `h.mu.Lock()` 之前。解析用 `toolpkg.ParseDuration`、`strings.Cut(line, " ran_for=")` 取节尾。
  - Top Drift 改为相对 `002ae1f2` 的**精确 2 个 in-scope 文件**（已核实 `git diff 002ae1f2 b46f4aaf` 在这 2 文件为空、`b46f4aaf` porcelain 为空）；删除一切拿 `10a49b81` 做零 diff 的判据（`subagent_report.go` 自 `10a49b81` 已有 `+4/−1`）。
  - 串行契约写实：567/568/570/573 逐一核对 `In scope` 均不碰这 2 文件；479 同改两文件但按 owner 顺序在 476 之后跑（`479` `Depends on` 亦要求 476 先落地），故 476 执行时 `002ae1f2` Top Drift 干净，已在 `Status`/`Depends on` 与 `Maintenance notes` 显式说明。
  - 去掉 explorer 草稿的固定 `/tmp/476-env.sh`、`set -o pipefail` 和跨调用共享 `/tmp` 文件名：改为每个 bash 块自包含 POSIX `/bin/sh`（块内导出 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`FOREBRAIN_HOME`/`GOTMPDIR` 的 `mktemp -d` 目录，模板全部以 `X` 结尾）；基线状态只存于按 worktree 区分的 `/private/tmp/fb-476-state-$(basename "$PWD")`（Step 0 先 `mkdir -p` 再写，Step 4 最后 SAME-SET 通过后删除）。整包基线与 after 跑用后台子 shell（`stdin`/`stdout`/`stderr` 全部重定向，`.rc` 经 `.tmp`+`mv` 原子写，子 shell 内自清 `FH`/`GT`）+ 每次 ≤150s 的短轮询块（`POLL_CONTINUE` 时重跑同块），无 `pipefail`、无 `<(...)`、无 `go test | tail`、无 BRE `\|`、无 RE2 `\|`。
  - **SAME-SET 时序加固**：强制整包基线在 pristine 源码上跑完并打印 `BASELINE_RECORDED` 后才允许应用 `s1`（防止后台 `go test` 编译时读到已加红测试的文件）；4 个守卫在 `s1` 前既跑 `go test -list`（单正则各 1、合并 4）也跑 `-v`（`^--- PASS: ` 4/0）。
  - 聚焦正则统一 `'^(TestFanout|TestSubagentFanout)'`（含 8 个 `TestSubagentFanout*`，避免原稿 `-race -run 'TestFanout'` 漏一半 fanout 测试）；`go vet` 收敛到 `./pkg/run` exit 0（避免 `go vet ./...` 被无关包干扰）；`pkg/architecture` 全包实跑门禁 + `fanOutBudgets` 15 文件零 diff + 两文件 import 块与 `HEAD` 逐字节 `diff`。
  - 提交模板与 scope 块分离：`BASE` 在 Step 3 scope 块顶用字面量 `'...'` 粘贴并做 `case` 非 hex + 40 长度校验，`git rev-list "$BASE..HEAD"` 区间、`git diff --name-only "$BASE" HEAD` 恰好 2 排序文件、`git status --porcelain` 完全为空、逐提交过 `scripts/check-commit-message.sh` 与 trailer 计数。`plans/README.md` 与本文件状态明确 advisor-owned（executor 不改）。STOP 条件连续编号 `1`–`12` 无重号无陈旧引用。
  - 独立冷读评审（`audit` skill 的 `plan`/`verification` reviewer 门禁）由派发本 author 的 advisor 在合并本刷新稿后主持；本 author 不冒充独立冷读者，以下记录的是 author 自己的全量干跑实证。

### Author dry-run 实测记录

以下全部为 author 在**本计划正式文本**上实跑的真实结果（非估计值）。干跑驱动用 `/private/tmp/fb_plan_blocks.py` 的 `parse_plan` 解析本文件，在全新 detached worktree `/private/tmp/fb-dry-476`（基线 `b46f4aaff748f4a841d09f2608c4867157197ad1`）上按顺序执行：所有 18 个 `bash` 块全部以 `/bin/sh` 代码文件原样回放（`subprocess.run(['/bin/sh', path], cwd=dry_wt, timeout=170)`，后台启动/轮询块用 `Popen` 并轮询到 `.rc` 原子落盘；除 scope 块按要求把 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 替换为真实开工 `START_BASE` 外**零文字改动**）；`s1`、`s2` 用 `apply_blocks` 逐块断言 `Find` 计数 `==1` 后应用（等价于执行器的精确单次字符串替换）。测试包严格串行执行。

- **可执行块一致性锚**：填入本节前后，`parse_plan` 读出的 `blocks` 与 `bash_blocks` 完全未变（其规范化 JSON 的 SHA-256 恒为 `dfa80ea6dd2e095282b3dd2a722bc69d6ac2b16221e9c79cf2d1327b3ea51a56`）。
- **Top Drift 与 Bootstrap**：`DRIFT_GIT_OK`（`git diff 002ae1f2` 两文件为空、`git status --porcelain` 为空）、`DRIFT_ANCHORS_OK` 均 exit 0；Bootstrap 连续跑 **2 次**均 exit 0（幂等），`git status --porcelain` 完全为空，`third_party/silk` 未动。补充核对：本机主仓 dev 在干跑期间由其他并行会话前进到 `80d33f90`，`git diff 002ae1f2 80d33f90 -- pkg/run/subagent.go pkg/run/subagent_test.go` 仍为空（两文件自 `002ae1f2` 起零提交改动）。
- **Step 0 改前聚焦基线（在 `s1` 前完成）**：`s0 fan -list: rc=0 count=16`、`s0 fan pre: rc=0 top_pass=16 top_fail=0 build_failed=0`；4 个单守卫 `-list` 各 `count=1`（`rc=0`）、合并 `-v` `rc=0 top_pass=4 top_fail=0 build_failed=0`；`s0 go vet ./pkg/run rc=0`；打印 `S0_FOCUSED_BASELINE_OK`。基线时 `taskStart := time.Now()` 在 `subagent.go:4317`（`execGeneralSubagent` `:4266` 之后），`ran_for` 恰好 `:2589` 与 `:2684` 两行。
- **Step 0 整包 `./pkg/run` 基线（后台 + 短轮询，未改源码）**：启动块 ~0.04s 返回（Python `Popen` 测量含启动 ~2s，无管道阻塞），后台约 **80.2s** 完成，第 1 次短轮询块即 `POLL_DONE kind=base rc=1`（单次轮询调用 80.2s < 170s 上限）；`base_rc=1 base_fail_count=4 build_failed_lines=0`，打印 `BASELINE_RECORDED` 后才应用 `s1`。基线失败名（4 个，排序后）：
  - `TestActionHookRecordsTheRequestingSubagentOnTheAction`
  - `TestEditInsideAnotherPrimaryWorkspaceStaysRefused`
  - `TestEditOutsideWorkspaceAppliesAfterApproval`
  - `TestEditOutsideWorkspaceFromSubagentAsksForApproval`
  （`TestAdoptedReminderCompactionUnique` 本轮基线通过——印证 4–5 条波动，必须 SAME-SET 不能写死 5 个名字。）
- **Step 1 `s1` 行为红（只改 `subagent_test.go`）**：`apply_blocks` 依次应用 `s1-delay-field`、`s1-delay-sleep`、`s1-tests`，`git status --porcelain` 仅 `M pkg/run/subagent_test.go`（`subagent.go` 零改动）。Step 1 Verify 原样块 exit 0 并打印：
  - `S1_RED_COUNTS list_rc=0 list_count=18 rc=1 top_pass=17 top_fail=1 build_failed=0 target_fail=1 char_pass=1 symptom_lines=1`
  - 实测失败原文：`subagent_test.go:2729: successful task has ran_for=<0.1s, want a duration >= 100ms (parsed 0s, ok=false)`
  - `S1_RED_OK`（`TestFanoutSummaryLineTakesTheLongestTask` 修复前 PASS，`TestFanoutReportsHowLongASuccessfulTaskRan` 行为红）。
- **Step 2 `s2` 绿态（`subagent.go` + `subagent_test.go`）**：四个绿态块依次 exit 0：
  - fanout：`S2_FANOUT list_rc=0 list_count=18 rc=0 top_pass=18 top_fail=0 build_failed=0`（`GREEN_FANOUT_OK`，~6.9s）；
  - 4 守卫：4 个单 `-list` 各 `rc=0 count=1`，`S2_GUARDS list_rc=0 list_count=4 rc=0 top_pass=4 top_fail=0 build_failed=0`（`GREEN_GUARDS_OK`）；
  - `-race`：`S2_RACE rc=0 top_pass=18 top_fail=0 data_race_lines=0 build_failed=0`（`GREEN_RACE_OK`，~8–13s）；
  - 静态/架构/锚点：`gofmt_out=[]`、`vet_rc=0 arch_rc=0 arch_ok=1 arch_fail=0`（`ok ... pkg/architecture`，约 2.7–3.1s）、修复后 `taskStart` 在 `subagent.go:4267` 紧挨 `execGeneralSubagent`（`:4268`）上一行、`new test ran_for= count=2`、两文件 import 块与 `HEAD` 逐字节相同、`pkg/architecture`（`fanOutBudgets` 15）与 `subagent_report.go`/`display_header.go` 相对 `HEAD` 零 diff（`GREEN_STATIC_OK`）。
- **Step 3 提交与 scope**：提交模板输出 `2 files changed, 76 insertions(+), 5 deletions(-)`、`COMMIT_CHECK crc=0 so_total=1 so_id=1 eb_total=1 kmodel=0` 与 `COMMIT_TEMPLATE_OK <40hex>`（本轮提交 `608593e852d02a7a3c027bf1d5d16971b23add8a`）；`scripts/check-commit-message.sh` 在提交文件与提交后消息上均 exit 0，`Signed-off-by: wubin1989 <328454505@qq.com>` 恰 1 行、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 恰 1 行。字面 `BASE='b46f4aaff748f4a841d09f2608c4867157197ad1'` scope 块 exit 0，输出恰好 `SCOPE_AND_COMMITS_OK`。
- **Step 4 修后整包 SAME-SET 与清理**：后台约 **80.2s** 完成，`SAME_SET_SUMMARY base_rc=1 after_rc=1 base_fails=4 after_fails=4 base_bf=0 after_bf=0`，`diff -u base.fails after.fails` **无输出**（`drc=0`），after 失败名与上面 4 个基线名逐个相同，打印 `SAME_SET_OK`，随后 `$STATE` 目录被块内 `rm -rf` 删除且 `test ! -e "$STATE"` 通过、提交后 `git status --porcelain` 仍为空。
- **scope / 提交门禁正反例矩阵（在独立临时 worktree `/private/tmp/fb-dry-476-neg` 实测后已删）**：
  - 正向：字面 `BASE` 正确、干净树 → exit 0 打印 `SCOPE_AND_COMMITS_OK`（清理脏文件后复跑也 exit 0）。
  - 负向全部非零退出（本轮实测 `rc=1`）：① 未替换占位符 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>`；② 39 位 hex `BASE`（`BASE must be 40 hex chars`）；③ 40 位非 hex `BASE`（`invalid BASE`）；④ worktree 有未跟踪脏文件 `zz_dirty_probe.txt`（`worktree not clean`）；⑤ 额外提交第 3 个文件 `zz_extra_scope_file.txt`（`scope mismatch`）；⑥ `--allow-empty` 提交带 `Executed-by: kmodel/k3@max`（`check-commit-message.sh` 正则放行，被 scope 的 `kmodel` 断言拦下：`kmodel leaked`）；⑦ `--allow-empty` 提交缺 `Signed-off-by`（`check-commit-message.sh` 放行，被 scope 的 signoff 计数拦下：`bad Signed-off-by count`）。
- **干跑中抓到并已修掉的草稿缺陷（诚实记账）**：
  - 第 1 轮干跑在 Step 2 静态锚块发现：短串 `execRes, err := execGeneralSubagent(` 在 `subagent.go` 全文件有 2 处（`:463` 非 fanout 调用与 fanout 调用），硬编码 `grep -c = 1` 误报；已改为 `grep -cF` 匹配 fanout 完整的 `execGeneralSubagent(WithSubagentModelOverride(withSubagentTaskIndex(fanoutCtx, i), taskPins[i]), ...)` 调用行（实测计数恰 1）并保留 `awk` 相邻行判据，同步更新了 Step 2 代码块与 Done criteria。
  - 第 2 轮干跑全部计划内步骤（18 个 bash 块）已全通，但 author 驱动脚本里 N6 负例同时多提交了一个第 3 文件，导致先撞 `scope mismatch` 没走到 `kmodel` 分支断言；只把驱动脚本 N6 改成 `--allow-empty` 隔离测 `kmodel` 消息门（**计划文本第 2、3 轮逐字节未变**，干跑计划 sha256 均为 `277c4797da03107d6aeb4c7584f42d879568dd89176097e70b01b0e5910779fa`），第 3 轮完整跑出 `DRY_RUN_ALL_ASSERTIONS_PASSED` 与 `CLEANUP_OK`。
- **清理核验**：两个临时 worktree（`/private/tmp/fb-dry-476`、`/private/tmp/fb-dry-476-neg`）均已 `git worktree remove --force` 并 `rmtree`，`git worktree list` 无残留；`/private/tmp/fb-476-state-fb-dry-476*`、驱动生成的临时 `.sh` 与测试用 `mktemp` 目录全部已清理；author worktree `git status --porcelain` 全程只有 ` M plans/476-fanout-success-ran-for-measures-the-task.md`（未做任何 `git add`/`git commit`/`git reset`/`git checkout`）。
- **未做 / 留给 advisor 的门禁**：独立冷读评审（`plan` / `verification` reviewer）未由本 author 自评（按规则 author 不自证 APPROVE）；真机 TUI/web 非本计划范围（纯引擎报告时长修复，引擎级测试与 `-race` 已实证）。`plans/README.md` 第 2504 行摘要与状态列未由 author 修改，留给 advisor 更新（正确摘要见 author 最终报告 `README_SUGGESTED_ROW_DESCRIPTION`）。

### 独立冷读门禁结论（advisor 记录）

- **Reviewer / rounds**: 全新独立 `plan` 冷读评审（未参与起草；评审者首轮收尾误把「提交前登记记忆来源」过程句作为最终输出，经 advisor `subagent_continue` 要求不再调工具后直接输出正式报告文本，该纯文本输出环节不计新完整评审轮）→ **`VERDICT: APPROVE`**。评审时计划文件 SHA-256 首尾均为 `f1708327f0857a8272e0215ed79b469640e3c60b1469e359f28a2c43e7c2775f`（`80d33f90` 基线实测）。
- **F1（唯一 finding，LOW 非阻断注释/散文文案）及闭环**：评审发现 `s2-ranfor-comment` 新注释与 Approach item 3 写「`TaskID` 在任务跑过（ok/failed/stopped）时设、仅跳过/未启动四个都不设」，漏了 `subagent.go:4314` 普通 `err` 分支（可达于子代理内部 panic `panicErr` 或非用户 context 取消，该分支只赋 Index/Title/Task/SubagentType/Worktree/Error/OK、四个字段都不设）。评审者明确标注 `LOW (non-blocking; comment/approach wording only, zero execution or test impact)` 并给出**可选 advisor 润色、无需再评审轮**的最小修改文本。advisor 已逐字按其 minimal fix 落盘：注释第 1 行改 `TaskID is set on success, subagent failure and stop`、末行改 `Plain-error, skipped or never-started tasks set none of these`（仍为 5 行 `//` 注释、文件净 `+1` 行不变），Approach item 3 散文同步补明普通 `err` 不设。**F1 CLOSED（按评审者预设方式闭环）**。
- **评审独立实测摘要（全部通过）**：双解析器一致（6 EDIT `s1=3,s2=3`、18 bash 块），顺序 `Find` `count==1` 且文件级隔离；`DRIFT_GIT_OK` 与 `DRIFT_ANCHORS_OK` 在 detached worktree 与 fresh clone（`.git/info/exclude` 无第三方条目）均 exit 0；awk 两处匹配取最后 fanout 行 pre-fix `t=4317>e=4266`、post-fix `t=4267,e=4268=t+1` 均成立；Bootstrap 两次幂等干净；Step 0 在 `s1` 前完整落盘：fanout `-list` 16 与 `16/0`、4 守卫 `-list` 各 1 与 `4/0`、vet 0、整包 `./pkg/run` 基线 `base_rc=1 base_fail_count=4 build_failed=0`（4 条环境失败名实测）；`s1` 后红块精确 `rc=1 top_pass=17 top_fail=1 build_failed=0 target_fail=1 char_pass=1`，失败原文 `successful task has ran_for=<0.1s, want a duration >= 100ms (parsed 0s, ok=false)`；`s2` 后 `18/0` fanout、4 守卫 `4/0`、`-race` `18/0` 零 DATA RACE、静态/架构/零 import 变化 `GREEN_STATIC_OK`；评审额外自加 `-count=5` 与 `GOMAXPROCS=2 -cpu 1,2` 稳定性全过；单笔提交 `2 files +76/−5`、字面 `BASE` scope `SCOPE_AND_COMMITS_OK` 及 5 个独立 worktree 反例（未替换 `BASE`、脏树、越界提交、`kmodel` 提交、缺 signoff）全拦；Step 4 整包 `SAME_SET_SUMMARY base_rc=1 after_rc=1 base_fails=4 after_fails=4` diff 空、`$STATE` 自删。根因链（`taskStart` 在 `execGeneralSubagent` 返回后只量微秒、`formatRanFor`→`tool.FormatDuration` `<0.1s`、`tool.ParseDuration` 解不开 `<0.1s` 导致成功任务进不了 `longest`）逐行核实，全仓无第二条同型 `RanFor` 路径。评审临时 worktree/clone/`$STATE`/脚本全部清理，主 checkout 未动。
- **执行前置复核（advisor）**：本计划排 owner 串行第 4 位（`570 → 573 → 476`）；前置 570（`slack*`/`channel.go`/`channels.go`）与 573（`controlplane*`）均不碰本计划 2 文件，479 在后（`Depends on` 要求 476 先落地），`002ae1f2` Top Drift 在 476 执行时点保持干净。正文代码块变更仅上述评审者授权的 F1 注释文案润色（行数与逻辑零变化，advisor 派单前再跑一次临时回放 `gofmt -l` 核对）。

## Implementation Status

- **Verdict**: **APPROVE**（执行 **0 修订轮**；独立冷读门禁：1 完整轮 `APPROVE` + 1 条 LOW 非阻断 F1 注释润色由 advisor 按评审者给定文本落盘闭环 CLOSED；F1 后派单前机械回放 6 EDIT 顺序 `count==1` 且 `gofmt` 干净）。
- **Worktree / branch**: `.worktrees/476-fanout-ran-for` / `476-fanout-ran-for`（合并与复核完成后均已删除；未 push）。
- **BASE / commit**: `START_BASE=25430b3ace756152b3645c13e1a84dd438b9dbce`（573 合入后的 `dev` HEAD），单提交 **`2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`**（`fix(run): measure fanout task elapsed from the start of the task`），2 文件 `pkg/run/subagent.go`、`pkg/run/subagent_test.go`，`+76/−5`。
- **Merge close-out**: 2026-12-30 在主检出 `dev` 执行 `git merge --ff-only 476-fanout-ran-for`（`25430b3a` → **`2be6d7c0`**），随后 `git worktree remove --force`、`git branch -d` 与 `git worktree prune`；未 push，`plans/` 保持未提交。
- **执行方式与块级证明**：两段逐字内联投递 + 执行器从只读主树计划文件提取精确块文本。advisor 发送后对两段实际收到的拼接文本重跑 `parse_plan`，证实 **6 个 EDIT 块与 18 个 bash 块与磁盘计划 100% 一致**（仅 Review notes 非执行散文 1 字「与/和」差异与文件尾空行差异，零执行影响；当前含 F1 的块 `EXEC_DIGEST` 为 `b5fef3d7c86796c2598bb42bfdf9223223aadfaf32d061a482b182f1f09346c9`——Review notes line 1184 的 `dfa80ea6...` 是 F1 前作者干跑记录的历史值）。advisor 独立从 `BASE` blob 顺序应用 6 个 EDIT 块，与执行器提交的 2 个文件**逐字节相等（`BLOCK_BYTE_IDENTITY_OK`）**；`subagent.go` 非注释 diff 行**只有** `+\t\t\t\t\ttaskStart := time.Now()` 与 `-\t\t\t\t\ttaskStart := time.Now()` 各一行（纯一行移动）。
- **advisor 独立复核（亲跑）**：
  1. Scope / 提交：恰好 1 提交、恰好 2 个排序文件、提交时工作区干净、`check-commit-message.sh` rc=0、`Signed-off-by: wubin1989 <328454505@qq.com>` 1、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 1、`kmodel` 0。
  2. 在提交后的 worktree 亲跑 Step 2 四个绿态块原块：全部 exit 0——`GREEN_FANOUT_OK`（`list_count=18 rc=0 top_pass=18 top_fail=0 build_failed=0`）、`GREEN_GUARDS_OK`（4 守卫 `-list` 各 1、`list_count=4 top_pass=4 top_fail=0`）、`GREEN_RACE_OK`（`18/0`、`data_race_lines=0`）、`GREEN_STATIC_OK`（`gofmt` 空、`vet_rc=0`、`pkg/architecture` 全包 `ok`、`fanOutBudgets` 15 不动、零新 import、`taskStart` 紧挨 `execGeneralSubagent` 上一行等全部锚点通过）。原样 scope 块替换字面 `BASE` 后 `SCOPE_AND_COMMITS_OK`。
  3. 独立生产变异红测（临时 detached worktree `.worktrees/review-476-mut`，测后 `git worktree remove --force` 清理）：在提交代码上**精确反向移动 `taskStart` 一行**回 `execGeneralSubagent` 返回之后（保留全部新测试与注释，gofmt 干净）→ 跑两例新测试 `go test rc=1 top_pass=1 top_fail=1 target_fail=1 char_pass=1 bf=0`，失败原文精确为 `successful task has ran_for=<0.1s, want a duration >= 100ms (parsed 0s, ok=false)`，`TestFanoutSummaryLineTakesTheLongestTask` 仍 PASS——直接证明「把 `taskStart` 从返回后移到调用前一行」是使测试转绿的唯一承重生产改动。
  4. Step 0 基线 / 红态 / Step 4 SAME-SET（执行器实跑并与作者、冷读评审三次独立一致）：Step 0 在 `s1` 前完整跑完打印 `BASELINE_RECORDED`（`base_rc=1`、`base_fail_count=4`、`build_failed_lines=0`）；`s1` 后 `S1_RED_COUNTS ... rc=1 top_pass=17 top_fail=1 build_failed=0 target_fail=1 char_pass=1 symptom_lines=1` 与 `S1_RED_OK`；Step 4 提交后 `SAME_SET_SUMMARY base_rc=1 after_rc=1 base_fails=4 after_fails=4 base_bf=0 after_bf=0`、`diff` 为空、`SAME_SET_OK`，`$STATE` 由块内自删且确认不存在。4 个基线/修后共同环境失败名：`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`（`TestAdoptedReminderCompactionUnique` 本轮两侧均 PASS——印证 4–5 波动故用 SAME-SET）。
  5. 合入后 `dev` 主树 smoke：`go test -tags fts5 ./pkg/run -run '^(TestFanout|TestSubagentFanout)' -count=1` `ok`（1.168s）；主树 `plans/` 外 `git status --porcelain` 为空。
- **执行器 NOTES / Maintenance 披露（交 owner）**：
  - **计时边界（墙钟）**：成功 `ran_for` 起点在 fanout worker goroutine 顶部（已拿到 fanout `sem`、已起 `go func`，紧挨 `execGeneralSubagent` 前），不含 fanout `sem` 排队与循环前模型 pin 解析；含 `execGeneralSubagent` 内启动准备、`ch.exec`/`flight` 信号量等待、子代理运行（含等审批/消息）与收尾。与失败 `failed.elapsed`（`startSubagent` 返回后起算）起点略有差异（量级同为任务墙钟）；也不是模型请求累计用量时长。
  - **`<0.1s` 展示往返限制（刻意保留）**：`tool.ParseDuration` 解不开 `<0.1s`，真正 `<100ms` 的任务不进 `longest`，全批 `<100ms` 时首行仍无尾随时长——符合预期（真 `<100ms` 不可能是混批最慢任务）。若未来要求全 `<100ms` 批次也精确，扩展路径是给 `FanoutResult` 加同包未导出 `time.Duration` 字段，不改 `tool.FormatDuration` 分档。
  - **取消与普通 `err` 不变**：取消分支（`subagentStopped`）与普通 `err` 分支均不设 `RanFor`（既有取消用例钉 `Status`/`next`/标题，取消节无 `ran_for=` 由未改分支保证），失败路径 `failed.elapsed` 未动（2 个失败守卫全绿）。`fanOutBudgets["run"]` 仍 `{15,12}`，零新增 import、热路径只移动原有 `time.Now()` 零新增调用。后续 fanout 新终止分支若需 `ran_for` 必须复用 goroutine 顶部这同一个 `taskStart`。



