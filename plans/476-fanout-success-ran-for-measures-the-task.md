# Plan 476: `subagent_fanout` 成功任务的 `ran_for` 量错了位置——它永远是 `<0.1s`

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/subagent.go
> pkg/run/subagent_report.go pkg/run/subagent_test.go` 成功后，跑
> `git diff --stat 10a49b81 -- <这三个文件>` 与 `git status --porcelain -- <这三个文件>`。
> **已知漂移（预期，不是 STOP）**：`10a49b81` 之后 dev 上已有 11 个提交，`pkg/run/subagent.go`（+148/−33）
> 与 `pkg/run/subagent_test.go`（+204/−19）被改过，所以第一条命令**非空是正常的**；第二条必须为空。
> 计划里所有行号都指 `10a49b81`，一律按符号重新定位（`taskStart := time.Now()`、
> `func fanoutSummaryLine`、`newSubagentToolsFor`、`fixedSubagentExecutor`、`aToolByName`）。
> 再确认三条内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'taskStart := time.Now()' pkg/run/subagent.go            # 期望 1
> grep -c 'RanFor:       tool.FormatDuration(time.Since(taskStart))' pkg/run/subagent.go   # 期望 1
> grep -c 'func fanoutSummaryLine' pkg/run/subagent_report.go      # 期望 1
> ```

## Status

- **Priority**: P2（用户/模型可见的错误事实，不影响功能正确性，也不烧 token）
- **Effort**: S
- **Risk**: LOW（改动是把一行计时点上移；唯一需要小心的是不要顺手改失败路径的既有语义）
- **Depends on**: 与 plan 479 **同改** `pkg/run/subagent.go` 与 `pkg/run/subagent_test.go`，**必须串行**（`plans/README.md` 的推荐顺序是 476 → 479）；若 479 已先落地，行号会漂，按符号定位。与 478/480/481/482/483/484/485 不同文件。
- **Category**: bugfix（run）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

`subagent_fanout` 给派发方（模型）的报告里，每个任务一节，节头带 `ran_for=`。
**成功的任务报出来的 `ran_for` 永远是 `<0.1s`，不管这个子代理实际跑了一秒还是二十分钟。**

`pkg/run/subagent.go:4018-4025`（fanout 的每任务 goroutine，成功分支）：

```go
					taskStart := time.Now()
					results[i] = FanoutResult{
						Index:        i,
						Title:        title,
						Task:         task,
						SubagentType: subType,
						TaskID:       taskID,
						RanFor:       tool.FormatDuration(time.Since(taskStart)),
```

`taskStart` 取在 `execGeneralSubagent(...)`（`:3967`，整个子代理任务）**返回之后**，
所以 `time.Since(taskStart)` 量的只是「相邻两条语句之间」的间隔：>0 但远小于 100ms。

对照失败分支（`:4002-4012`），它用的是子代理自己带出来的 `failed.elapsed`
（在 `:4681` 由 `dispatchSubagent` 在 `:4662` 取下的任务真正起点算出；`:3719` 是续跑路径
`continueSubagentRecord` 的那一处，fanout 到不了），所以**失败任务报的是真时长，成功任务报的是假的**。

后果有两层，都不只是「数字难看」：

1. **模型被喂了假事实。** 派发方靠这份报告决定下一步（哪个任务值得 `subagent_continue`、
   这批任务整体花了多久）。一个跑了 8 分钟的任务报 `<0.1s`，模型对成本的判断是错的。
2. **报告首行的「最慢任务时长」只由失败任务贡献。** `fanoutSummaryLine`
   （`pkg/run/subagent_report.go:184-208`）是这样算 `longest` 的：

   ```go
   		if d, err := time.ParseDuration(strings.TrimSpace(r.RanFor)); err == nil && d > longest {
   			longest = d
   		}
   ```

   而 `tool.FormatDuration` 对 <100ms 返回的是字符串 `"<0.1s"`
   （`pkg/tool/display_header.go:299-316`），`time.ParseDuration("<0.1s")` **报错**，
   于是成功任务的时长被这一行整个丢掉。今天首行 `N tasks N ok N failed <时长>` 里的时长
   要么没有，要么来自某个失败任务——与「fanout 的时长＝最慢那个任务的时长」这条注释自陈的语义相反。

## Current state

**`tool.FormatDuration` 的分档**（`pkg/tool/display_header.go:299-316`，逐字）：

```go
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	if d < 100*time.Millisecond {
		return "<0.1s"
	}
	sec := d.Seconds()
	if sec >= 60 {
		m := int(sec) / 60
		s := int(sec) % 60
		return fmt.Sprintf("%dm%ds", m, s)
	}
	if sec >= 10 {
		return fmt.Sprintf("%ds", int(sec))
	}
	return fmt.Sprintf("%.1fs", sec)
}
```

即：`<=0` → 空串（节头整个不带 `ran_for=`）；`<100ms` → `"<0.1s"`（**`ParseDuration` 解不开**）；
其余都是 `ParseDuration` 能解开的形态（`"1.2s"`/`"12s"`/`"1m30s"`）。

**节头只在非空时带 `ran_for=`**（`pkg/run/subagent_report.go:120-122`）：

```go
	if ran := strings.TrimSpace(r.RanFor); ran != "" {
		head += " ran_for=" + ran
	}
```

**首行**（`pkg/run/subagent_report.go:196-206`）：`longest` 经上面那段 `ParseDuration` 累积，
最后再 `tool.FormatDuration(longest)` 一次；空则不带时长。

**`FanoutResult` 的字段注释已经过时**（`pkg/run/subagent.go:329-335`）：

```go
	// TaskID, RanFor, ResetsAt and Next are set when the task's subagent
	// started and then failed: the account subagent_run gives, so the
	// dispatching agent continues that subagent instead of starting over.
	TaskID   string `json:"task_id,omitempty"`
	RanFor   string `json:"ran_for,omitempty"`
```

`TaskID` 与 `RanFor` **成功路径也设**（`:4024-4025`），所以「只在失败时设」的说法是错的。

**失败路径的时长来源（不要动）**：`subagentFailure.elapsed`，渲染在
`subagentFailureForModel`（`pkg/run/subagent.go:4580-4601`，`line("ran_for", tool.FormatDuration(f.elapsed))`，空则整行省略）
与 fanout 失败分支（`:4008`）。这两处量的是任务真实起点，**是正确的**。

**既有测试覆盖**：`pkg/run/subagent_test.go:2129` 断言失败任务的报告里有 `"ran_for="`；
`:2067` 断言 `subagent_run` 失败账目里有 `"\nran_for: "`。
**成功路径的 `ran_for` 全仓没有任何测试**（这也是这个 bug 活到今天的原因）。

**测试脚手架**（写新用例直接用）：`newSubagentToolsFor(t, exec)`（`pkg/run/subagent_test.go:1840-1865`）
建 state DB、parent run、`Runner{SubagentExecutor: exec}`、`RegisterSubagentTool`，
返回 `(agent, Factory, ctx)`；`newFailingSubagentTools(t)`（`:1830`）是它的一个包装。
`fixedSubagentExecutor`（`:2195-2208`）的 `RunSubagentExec`（`:2268-2284`）**整段持 `h.mu`**。

## Approach

**把计时点上移到任务开始之前，其它一律不动。**

1. 在 fanout 每任务 goroutine 的**最开头**（两个 `defer` 之后、`execGeneralSubagent` 之前）
   取 `taskStart := time.Now()`；删掉成功分支里的 `taskStart := time.Now()`（`:4018`）。
   成功分支的 `RanFor: tool.FormatDuration(time.Since(taskStart))` 保持不动——
   它现在量的是「这个任务从开始到成功返回」的真实墙钟时长，与失败路径 `failed.elapsed` 同义。
2. **不改失败/取消路径**：它们已经有自己的时长来源（`failed.elapsed`）；
   取消分支（`:3972-3981`，`subagentStopped`）今天不带 `RanFor`，
   本计划**不给它加**——`subagentStopped.record` 没有 elapsed 字段，为它新增一个属于另一件事
   （见 STOP conditions）。
3. **更新 `FanoutResult` 的字段注释**，把「只在失败时设」改成事实：
   `TaskID`/`RanFor` 任务跑过就设（成功与失败都设），`ResetsAt`/`Next` 只在失败时设。
4. **不引入 `time.Duration` 字段**：`FanoutResult` 是 JSON 出口（`json:"ran_for,omitempty"`），
   首行那个 `ParseDuration` 的有损往返是既有设计，改成携带 duration 会动到结构体形状与卡片事实
   （`fanoutCardFacts`，`:168-179`），收益不抵风险。`<0.1s` 仍然进不了首行的 `longest`——
   这是可接受的：一个 <100ms 的任务不可能是「最慢的那个」，除非全部任务都 <100ms，
   那种情况下首行不带时长与带 `<0.1s` 等价。把这一条写进 Maintenance。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/run/subagent.go` | fanout goroutine 的 `taskStart` 上移；`FanoutResult` 的 `TaskID/RanFor` 字段注释订正 |
| `pkg/run/subagent_test.go` | 新增成功路径的 `ran_for` 用例（先看红）＋首行时长的纯函数用例 |

**不改**：`pkg/run/subagent_report.go`（渲染逻辑本身是对的，喂给它的数据是错的）、
`pkg/tool/display_header.go`、失败与取消分支、`subagentFailureForModel`、
`fanoutCardFacts`、`FanoutResult` 的字段集合与 json tag、任何前端/webview 代码。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestFanout'
```

> 本计划不改 import，所以 `pkg/architecture` 与 `scripts/package-graph.sh` 不需要跑。
> 三平台（owner 2026-12-08 常设规则）：不新增平台分支，无平台相关代码。

## Steps

**Step 0 — 基线与负证。** 跑上面五条，确认全绿。再确认锚点：

```bash
grep -n 'taskStart := time.Now()' pkg/run/subagent.go      # 期望一行，在成功分支内
grep -n 'ran_for' pkg/run/subagent_test.go                 # 期望只有失败路径的两处
```

**Step 1 — 先写会红的测试。** 在 `pkg/run/subagent_test.go` 追加两例（放在
`TestFanoutTellsTheDispatcherHowEachSubagentFailed`（`:2107`）之后，与之并列）：

1. `TestFanoutReportsHowLongASuccessfulTaskRan`：
   - 给 `fixedSubagentExecutor` 加一个 `delay time.Duration` 字段，并在 `RunSubagentExec`
     **取 `h.mu` 之前** `time.Sleep(exec.delay)`。
     **不要在持锁期间 sleep**：`RunSubagentExec` 整段持 `h.mu`，
     持锁睡会把并发读 `h.task`/`h.sessionID` 的断言一起阻塞（fanout 是多 goroutine 的）。
     **不要**改成「在 `newSubagentToolsFor` 之外再包一层执行器」：`SubagentExecutor` 有四个方法
     （`RunSubagentExec` / `PersistSubagentTurn` / `SubagentExecutionStarting` /
     `SubagentExecutionEnded`，`subagent.go:5468-5486`），包一层就得实现全部四个。
   - `delay = 150 * time.Millisecond`，用 `newSubagentToolsFor(t, exec)` 起一个
     `subagent_fanout`，两个任务、`max_parallel: 2`，参数形如
     `` `{"tasks":[{"title":"Probe","prompt":"answer briefly","subagent_type":"general-purpose"},{"title":"Second","prompt":"answer briefly","subagent_type":"general-purpose"}],"max_parallel":2}` ``。
     调用方式照 `TestFanoutTellsTheDispatcherHowEachSubagentFailed`（`:2107`）：
     `fanTool, ok := aToolByName(a, "subagent_fanout")` → `out, err := fanTool.Handle(callCtx, args)` →
     `report := out.(string)`；`newSubagentToolsFor` 的第二个返回值（`Factory`）本例用不到，用 `_` 接。
   - 断言：报告里 `## [1/2] Probe ok` 与 `## [2/2] Second ok` 两节都带 `ran_for=`
     （节头形状见 `subagent_report.go:114-122`）；用正则 `ran_for=(\S+)` 抓出每个值，
     `time.ParseDuration` **必须成功**（这就是「不是 `<0.1s`」），且 `d >= 100*time.Millisecond`。
     **不要写 `d >= 150*time.Millisecond`**：`RanFor` 是 `tool.FormatDuration` 的展示串，
     100ms–10s 之间只保留一位小数，150ms 的睡眠可能落成 `"0.1s"`（解析回来是 100ms），
     断言会被四舍五入卡住；`>= 100ms` 已经排除了 `<0.1s`。
   - 断言首行：`strings.SplitN(report, "\n", 2)[0]` 形如 `2 tasks 2 ok 0 failed <时长>`
     （`fanoutSummaryLine`，`subagent_report.go:184-208`），末尾那个时长同样能 `ParseDuration`
     且 `>= 100ms`。
2. `TestFanoutSummaryLineTakesTheLongestTask`（纯函数，钉住既有渲染语义）：
   `fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "1m30s"}, {OK: true, RanFor: "12s"}, {OK: false, RanFor: "<0.1s"}})`
   必须包含 `1m30s`；再断言全 `<0.1s` 的一批**不带**时长
   （`!strings.Contains(fanoutSummaryLine([]FanoutResult{{OK: true, RanFor: "<0.1s"}}), "0.1s")`，
   并顺带断言 `toolpkg.FormatDuration(0) == ""`——`subagent_test.go` 里 `pkg/tool` 的 import 别名是
   `toolpkg`，写 `tool.FormatDuration` 编译不过）。

跑 `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -v -run 'TestFanoutReportsHowLongASuccessfulTaskRan'`，**必须红**，
失败信息是 `ran_for=<0.1s`（把实际输出贴进报告）。第 2 例应当已经绿（它是特征化测试，不是回归测试）。

**Step 2 — 修。** 按 Approach 第 1 条把 `taskStart` 上移。
验证：`go build -tags fts5 ./pkg/run` 通过；Step 1 的第 1 例转绿。

**Step 3 — 订正字段注释。** 按 Approach 第 3 条改 `pkg/run/subagent.go:329-331` 那段注释。
验证：`gofmt -l pkg/run` 空。

**Step 4 — 回归。** 跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -race -run 'TestFanout'
```

必须全绿。**特别确认既有两例仍绿**：
`TestFanoutTellsTheDispatcherHowEachSubagentFailed`（失败路径 `ran_for=` 不变）与
`TestSubagentRunTellsTheDispatcherHowItsSubagentFailed`（`subagent_run` 的账目不变）——
它们证明本计划没有把失败路径的时长一起改掉。

**Step 5 — 全量门禁。** 重跑 Verification 五条。

## Test plan

1. **成功任务的 `ran_for` 是真时长**（承重用例，修复前红）：两个任务各睡 150ms，
   两节都带可解析且 `>=150ms` 的 `ran_for=`。
2. **首行的时长来自最慢的任务**（修复前红）：同上，首行末尾时长可解析且 `>=150ms`。
3. **`fanoutSummaryLine` 取最长**（纯函数特征化，修复前即绿）：`1m30s` > `12s`，`<0.1s` 不参与。
4. **失败路径不变**：既有 `TestFanoutTellsTheDispatcherHowEachSubagentFailed` 与
   `TestSubagentRunTellsTheDispatcherHowItsSubagentFailed` 仍绿。
5. **取消路径不变**：既有 fanout 取消用例（`pkg/run/subagent_test.go:2014` 断言
   `facts.Tasks[0].Status == "cancelled"`）仍绿，且该节**不带** `ran_for=`。
6. `-race` 下并发 fanout 不炸（Step 4 第二条）。

## Done criteria

- `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./...` 静默。
- `go test -tags fts5 ./pkg/run -count=1` 全绿；`-race -run TestFanout` 全绿。
- `grep -c 'taskStart := time.Now()' pkg/run/subagent.go` 输出 `1`，且
  `grep -n -A2 'taskStart := time.Now()' pkg/run/subagent.go` 的输出里，`taskStart` 那一行的
  **后两行内**出现 `execGeneralSubagent(`（`grep -B2` 只打印匹配行**之前**的两行，证明不了
  「在 `execGeneralSubagent(` 之前」）。
- `sed -n '/^func TestFanoutReportsHowLongASuccessfulTaskRan/,/^}/p' pkg/run/subagent_test.go | grep -c 'ran_for='` ≥ 1
  （新增用例真的断言了它；全文件计数在改动前就已经是 1，不能当判据）。
- 只改「Files to change」列出的两个文件：`git diff --stat 10a49b81 -- pkg/run/subagent_report.go pkg/tool/display_header.go` 为空，
  且 `git status --porcelain -- pkg/run/subagent.go pkg/run/subagent_test.go` 只列出这两个文件。
  （不要用 `git diff -- pkg/tool/`：478 与 482 也改 `pkg/tool`，同批并行时那条会误红；
  不带提交参数的 `git diff` 在你提交之后恒空。）
- 报告里贴出：Step 1 的红（含 `ran_for=<0.1s` 实际输出）与 Step 4 的绿。

## STOP conditions

- Drift check 的三条内容锚任一不成立（有人已经动过这段）。
- Step 1 的第 1 例在**修复前就是绿的**——说明本机跑不出 150ms 的差，或 `FormatDuration` 的分档已变；
  停下报告实测输出，不要放宽断言。
- 发现取消路径（`subagentStopped`）也需要时长：**不要**在本计划里给 `subagentStopped.record`
  加 elapsed 字段（它会牵动 `pkg/agent` 的 ledger 形状）；停下报告，另立计划。
- 需要改 `FanoutResult` 的字段集合、json tag，或 `fanoutCardFacts` 的键集合——停下报告。
- 既有失败路径用例转红——说明改到了 `failed.elapsed` 一侧，回滚并报告。

## Maintenance

- `FanoutResult.RanFor` 是**展示串**，`fanoutSummaryLine` 又把它 `ParseDuration` 回时长：
  这是一次有损往返，`"<0.1s"` 解不开。今天可接受（<100ms 的任务不可能是最慢的那个）；
  若将来要让首行精确，正确做法是给 `FanoutResult` 加一个不导出的 `time.Duration`（或改 JSON 形状），
  而不是去改 `FormatDuration` 的分档——那个函数是全仓共用的展示契约
  （`pkg/tool/display_header.go`，工具卡头也在用）。
- 计时的语义是**墙钟**，包含子代理等审批、等用户消息的时间（`awaitUserMessage` 会阻塞在
  `ch.wake` 上）。这与失败路径的 `failed.elapsed` 同义，所以两边可比；
  不要把它改成「模型请求累计时长」——那是另一个量（`persistRunUsage` 一侧）。
- 新增 fanout 分支（例如新的终止状态）时，若它要带 `ran_for`，
  计时点必须是 goroutine 开头这一个 `taskStart`，不要在分支里再取一次 `time.Now()`——
  那正是本计划修的 bug 的形状。
- `fixedSubagentExecutor` 因本计划新增了 `delay` 字段：sleep 必须在 `h.mu` 之外。
  这个执行器被多个 fanout goroutine 共用，持锁睡会让并发断言互相阻塞（表现为测试超时而非失败）。
