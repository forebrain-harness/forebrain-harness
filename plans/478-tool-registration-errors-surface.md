# Plan 478: 工具注册失败改为上抛错误，不再被静默吞掉

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. The advisor maintains the `plans/README.md` index
> row and this plan file; do NOT edit anything under `plans/`.
>
> **执行顺序（严格按此顺序，不得跳步或调换）**：
> Git workflow 的 Bootstrap（一次）→ 下方 Drift check → Step 0（改动前基线与快照，必须在 `s1` 之前完成）→
> Step 1（`s1` 红测试）→ Step 2（`s2`，Part B `registry.go`）→ Step 3（`s3`，Part B `session_tools.go` + Part B 边界门禁 + Commit 1）→
> Step 4（`s4`，Part A `runner.go`）→ Step 5（全量套件串行门禁）→ Done criteria D1–D6 全部通过 →
> Commit 2 → Final scope and commit gate（`SCOPE_AND_COMMITS_OK`）→ `STATE_DIR` 清理块（最后一步）。
>
> **代码修改块怎么落地**：正文中的修改以机器可读块给出，形如
> `<!-- BEGIN EDIT id=... path=... group=... -->`，随后是 `Find:` 围栏代码块和 `Replace with:` 围栏代码块，最后以
> `<!-- END EDIT -->` 结束。你**用普通文件编辑工具**（`edit_file` / `str_replace` 等）按 `group` 顺序执行：
> 组顺序固定为 `s1` → `s2` → `s3` → `s4`；同一组内按块出现顺序逐个应用。每次替换前必须确认 `Find` 代码块内容在目标文件里
> **恰好出现 1 次**（等价于 `strings.Count(content, find) == 1`），替换后包含块里给出的完整新内容（含末尾换行）。
> 你**不需要 Python，也不需要运行任何解析脚本**；reviewer 可用脚本按同样规则核对。禁止按行号定位（每展开一个 `if` 块，
> 下方物理行号都会后移），禁止模糊匹配、禁止顺手改写上下文里的其它语句。
>
> **Shell 规则**：所有 ```bash 块都是自包含的 POSIX `/bin/sh` 脚本（在 worktree 根目录执行）。不要加 `set -o pipefail` 或
> `set -euo pipefail`，不要依赖上一个 shell 调用留下的任何环境变量或 shell 变量。每个块的预期结果是 **exit 0** 且打印块尾给出的
> `*_OK` / `*_CONFIRMED` 标记；任何一行打印 `STOP:` 并 exit 1 都表示必须停止并报告，不要绕过。
>
> **Drift check (run first)**（Bootstrap 之后、`s1` 之前执行；以下均为改动前 `002ae1f2` 实测值）：

```bash
FILES="pkg/run/runner.go pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go"
git ls-files --error-unmatch $FILES >/dev/null || { echo "STOP: in-scope file not tracked"; exit 1; }
[ -z "$(git diff 002ae1f2 -- $FILES)" ] || { echo "STOP: in-scope files differ from 002ae1f2"; git diff --stat 002ae1f2 -- $FILES; exit 1; }
[ -z "$(git status --porcelain -- $FILES)" ] || { echo "STOP: in-scope files dirty"; git status --porcelain -- $FILES; exit 1; }
[ "$(grep -cE '_ = st\.Register' pkg/tool/registry.go || true)" = "10" ] || { echo "STOP: registry.go _ = st.Register != 10"; exit 1; }
[ "$(grep -cE '_ = st\.Register' pkg/tool/session_tools.go || true)" = "6" ] || { echo "STOP: session_tools.go _ = st.Register != 6"; exit 1; }
[ "$(grep -cE '_ = Register' pkg/run/runner.go || true)" = "5" ] || { echo "STOP: runner.go _ = Register != 5"; exit 1; }
[ "$(grep -cE '_ = tool\.Register' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: runner.go _ = tool.Register != 1"; exit 1; }
[ "$(grep -cE '_ = (tool\.)?Register' pkg/run/runner.go || true)" = "6" ] || { echo "STOP: runner.go _ = (tool.)?Register != 6"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/run/runner.go || true)" = "6" ] || { echo "STOP: runner.go _ = .*Register != 6"; exit 1; }
[ "$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/registry.go || true)" = "0" ] || { echo "STOP: registry.go already propagated"; exit 1; }
[ "$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/session_tools.go || true)" = "0" ] || { echo "STOP: session_tools.go already propagated"; exit 1; }
[ "$(grep -cE '^[[:space:]]*if err := (tool\.)?Register' pkg/run/runner.go || true)" = "0" ] || { echo "STOP: runner.go already propagated"; exit 1; }
[ "$(grep -cF '"errors"' pkg/tool/registry_test.go || true)" = "0" ] || { echo "STOP: registry_test.go already imports errors"; exit 1; }
[ "$(grep -c '^func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool' pkg/tool/registry_test.go || true)" = "0" ] || { echo "STOP: red test already exists"; exit 1; }
[ "$(grep -cF 'slog.Warn("skill discovery incomplete"' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: skill discovery warn anchor"; exit 1; }
[ "$(grep -cF 'slog.Warn("skill refresh"' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: skill refresh warn anchor"; exit 1; }
[ "$(grep -cF 'if r.tools.Register(a, tt) != nil {' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: MCP != nil branch anchor"; exit 1; }
[ "$(grep -cF 'if r.tools.Register(a, tt) == nil {' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: MCP == nil branch anchor"; exit 1; }
echo "DRIFT_OK"
```

## Status

- **Priority**: P1（失败后果是「会话照常上线，但模型手里缺了一整族默认工具或某个内层工具」，而不是一条 load 错误）
- **Effort**: S（22 处机械替换 + 1 个红→绿测试 + 1 行 stdlib import；不抽 helper、不改签名、不动注册顺序）
- **Risk**: LOW（`add()` 的失败条件在今天正常生产 load 中不触发；所有改动函数签名与返回类型早已是 `error`，调用方早已检查 `error`）
- **Depends on**: 无代码前置依赖。与 plan 567 / 568 / 570 / 573 改的文件不相交；与 plan 476（fanout `ran_for`，只改
  `pkg/run/subagent.go` / `pkg/run/subagent_test.go`）文件也不相交，按批次顺序安排在 476 之后执行时 `002ae1f2` Drift 仍干净。
- **Category**: bug
- **Planned at**: commit `002ae1f2`（完整 SHA `002ae1f22d7a488e944b4d78c701adefac55974b`）起草，2026-12-30 刷新并在
  dev HEAD `b46f4aaff748f4a841d09f2608c4867157197ad1` 上实测核对（`002ae1f2..b46f4aaf` 对这 4 个文件 diff 为空）。
  下文所有 `:行号` 均为**改动前 `002ae1f2`** 的定位参考，**禁止按行号做 Edit**。

## Why this matters

`Runner.loadLocked`（`pkg/run/runner.go:940`）是主 agent 的装配点：构造局部 `*agent.Agent`、拼提示词、挂工具，最后才把 `a` 发布出去。
挂载工具这一步有 **6 处**返回值被 `_ =` 丢掉：

```go
	if err := llm.Configure(tokenEstimateOptions(r.Home, r.Config())); err != nil {   // :1395
		return err                                                                  // :1396
	}
	_ = tool.RegisterDefaultTools(a, r.tools, rt)      // :1398
	_ = RegisterSkillTool(a, r.tools)                  // :1399
	_ = RegisterCaptureTool(a, r.tools, r)             // :1400
	_ = RegisterBrowserTools(a, r.tools, r)            // :1401（5eaba303 新增，同一缺陷族，必须一并修）
	_ = RegisterSubagentTool(a, r.subagentFactory())   // :1402
	…
	if r.ProjectType() != state.ProjectTypeBatch {     // :1461
		_ = RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled)   // :1462
	}
```

`:1395-1397` 的 `llm.Configure` 就在正上方，是同一函数里**已经存在的正确写法**：装配失败就 `return err`。这 6 行偏离了它。
其中 `RegisterSkillTool`（`pkg/run/skills.go:173`）、`RegisterCaptureTool`（`pkg/run/capture.go:91`）、
`RegisterBrowserTools`（`pkg/run/browser.go:155`）、`RegisterSubagentTool`（`pkg/run/subagent.go:415`）、
`RegisterSkillPublishTool`（`pkg/run/skills.go:275`）自身**已经把构造和注册错误 `return err` 出来**，外层 `_ =` 把这些错误直接扔掉。

`RegisterDefaultTools`（`pkg/tool/registry.go:97`）还多一层问题：它自己的调用链也吞掉了 **16 处** `st.Register` 的错误
（自身 9 处 + 尾调 `registerSessionAndMemoryTools` 6 处 + 后者尾调 `registerProductTools` 1 处）。
内层合计 **16 + 6 = 22 处** `_ =` 吞错（`registry.go` 10 + `session_tools.go` 6 + `runner.go` 6）。

两层后果叠加的实际代价：

1. 若 `RegisterDefaultTools` 在构造阶段（11 个 `New*Tool` / `newPresentFilesTool` 任一失败）返回 `err`，此时注册循环（`:200`）还没开始，
   一个默认工具都没挂上。今天 `_ = tool.RegisterDefaultTools(...)`（`:1398`）把错误吞掉，`loadLocked` 继续把后面的
   `skill` / `capture` / `browser*` / subagent / `skill_publish` 挂上，执行到 `r.mainCfg = cfg`（`:1465`），在 `pendingMCP == nil` 时
   立即 `r.main = a`（`:1468`；否则由 MCP load 完成时发布），打 `slog.Info("agent load", …)`（`:1470`）并 `return nil`（`:1474`）。
   **会话正常上线，但工具表缺掉整个默认工具家族**（而 `registerToolMeta` 早已写入的 meta 还留着），日志里一个 error 都没有。
2. 就算只把外层改成 `if err := ...`，内层 `st.Register` 失败（`shell` 或 `read_file` 没挂上）今天仍让 `RegisterDefaultTools` 返回 `nil`，
   外层新增的检查永远不会触发。**只修一层不够，必须两层一起修。**

`st.Register`（`registry.go:314-316`）→ `add(a, t, s)`（`registry.go:290-307`），失败条件有三类，全是真错误：

```go
func add(a ToolAdder, t *llm.Tool, providers ...MiddlewareProvider) error {
	if a == nil {
		return fmt.Errorf("nil agent")
	}
	if t == nil {
		return fmt.Errorf("nil tool")
	}
	if name := t.Name(); !providerToolNamePattern.MatchString(name) {
		return fmt.Errorf("invalid tool name %q: must match %s", name, providerToolNamePattern)
	}
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		t.Use(provider.ToolMiddlewares()...)
	}
	return a.AddTool(t)
}
```

其中 `a.AddTool` 是 `agent.Agent.AddTool`（`pkg/agent/agent.go:127-134`），重名时返回 `&ToolAlreadyExistsError{Name: …}`。

## Current state

### 第一层：`pkg/run/runner.go`（`loadLocked`）

`loadLocked` 签名（`:940`）与 `errRunnerClosed` 早退（`:941-943`）：

```go
func (r *Runner) loadLocked(candidate *appcfg.AgentLLMProviderConfig, sessionOpen bool) error {
```

`:1395-1397` 的 `llm.Configure` 失败已经在 `return err`——这个函数本来就是一条会返回错误的装配路径，不是 best-effort 旁路。
发布点（`:1464-1474`）——`a` 是局部变量（`agent.New` 在 `:1332` 构造），走到这里才对外可见：

```go
	a.SetTracer(pickUserTracer(r.userTracer))
	r.mainCfg = cfg
	if pendingMCP == nil {
		// The segment was reused (or is empty), so this Load is complete.
		r.main = a
	}
	slog.Info("agent load", "skills", nSkill, "mcp_generation", mcpGenerationID(mcpSegmentFingerprint(r.MCPServers, r.mcpProjectDir())), "mcp_pending", pendingMCP != nil)
```

`Runner.Load()`（`runner.go:486-497`）经 `loadWithIntentLocked`（`pkg/run/config.go:2255`）调用 `loadLocked`。
调用方（`pkg/run/config.go:2296-2308`）已经完整处理 load 失败（回滚 + 标不健康）：

```go
	if err := r.loadLocked(&candidate, sessionOpen); err != nil {
		if agentChanged {
			// Same rule as above: the old agent's snapshot must not be
			// rebuilt on top of the new agent's tenant stores.
			r.primaryState.unhealthy.Store(true)
			return &runtimeUncertainError{original: err}
		}
		if rollbackErr := r.rebuildPreviousRuntimeLocked(snap); rollbackErr != nil {
			r.primaryState.unhealthy.Store(true)
			return &runtimeUncertainError{original: err, rollback: rollbackErr}
		}
		return err
	}
```

另外两个调用点在 `rebuildPreviousRuntimeLocked`（`config.go:2323-2328`）的 `:2325` / `:2327`，直接 `return r.loadLocked(...)` 上抛；
测试直接调用点只有 `pkg/run/runner_test.go:1679`（`TestMCPStartupCancellationIsBoundedAndReleasesChildren`），断言关闭后的
`loadLocked` 返回非 nil error——全部已检查返回值。`Runner.Load()` 出口经 `addModelSetupHint`，而工具注册错误不属于
`IsModelSetupIncomplete`（缺 model/key 配置），会原样返回给调用方，不会被伪装成配置引导。

### 第二层：`pkg/tool/registry.go` 与 `pkg/tool/session_tools.go`

三个目标函数都已返回 `error`（均不改签名）：

- `RegisterDefaultTools(a ToolAdder, st *State, rt *AgentToolRuntime) error`（`registry.go:97-218`）：
  11 处构造函数 `if err != nil { return err }` 夹着 9 处 `_ = st.Register(a, …)`，收尾为：

  ```go
  	if tPresent != nil {
  		_ = st.Register(a, tPresent)   // :215
  	}
  	return registerSessionAndMemoryTools(a, st, rt)   // :217
  ```

- `registerProductTools`（`registry.go:428-444`）末尾：

  ```go
  	registerToolMeta(st, t1, "Use when blocked on a decision only the user can make: asks structured questions via the action queue", "session", event.ToolMeta{ReadOnly: true})
  	_ = st.Register(a, t1)             // :442
  	return nil                         // :443
  ```

  `registerProductTools` 有两条到达路径：`registerSessionAndMemoryTools` 空 `stateRoot` 早退（`session_tools.go:39`）和正常收尾（`:117`）。

- `registerSessionAndMemoryTools`（`session_tools.go:24-118`）6 处：`:36` `cb`、`:79` `t1`（`session_todo`）、
  `:81` `t3`（`enter_plan_mode`）、`:84` `t3b`（`exit_plan_mode`）、`:86` `t12`、`:114` memory 循环里的 `t`
  （含 `memories_*` 与 `report_memory_citations`）。

### 为什么不会让今天能跑的 load 开始失败

`add()` 的三类失败在生产正常路径都不发生：

1. `a == nil` / `t == nil`：`RegisterDefaultTools` 开头有 `if a == nil || st == nil { return nil }`（`registry.go:98`），
   `registerSessionAndMemoryTools`（`session_tools.go:25`）与 `registerProductTools`（`registry.go:429`）也有 `a`/`st` 非空保护；
   16 处内层 `t` 全部来自刚检查过 `err` 的构造函数（或 `newDedicatedMemoryTools` 成功返回的非 nil 切片元素）。
2. **重名**：内置工具名字全是源码固定字面量，今天已经能一起注册到同一个真实 `*agent.Agent` 上而不重名；
   本计划不新增、不删除、不改名、不重排任何工具。MCP 工具（含 discovery 工具）名字全部由 `mcp.BuildToolName` 生成
   `"mcp__<normServer>__<normTool>"`（`pkg/mcp/semantics.go:216-217`；调用点 `pkg/run/runner.go:3166` 与 `pkg/run/telemetry.go:85`），
   必然带 `mcp__` 前缀，不可能与无此前缀的内置工具名相撞。时序上 `startOrReplayMCPSegmentLocked` 在 `runner.go:1448` 被调用
   （晚于 `:1398-1402`、早于 `:1462` 的 `skill_publish`；replay 分支同步重放，fresh 分支后台 goroutine 注册），两种时序都不会撞内置名。
3. **名字不匹配 `providerToolNamePattern`**（`registry.go:288`，`^[a-zA-Z0-9_-]+$`）：全是源码里的合法字面量。

### 明确不改的东西与顺序约束

- `runner.go:1415` 的 `slog.Warn("skill discovery incomplete", "err", skillErr)` 与
  `runner.go:1456` 的 `slog.Warn("skill refresh", "err", err)`——刻意的 best-effort（技能目录少一条或刷新失败不该让会话起不来），**不要改成 `return err`**。
- `runner.go:3181` 的 `if r.tools.Register(a, tt) != nil { continue }`（`buildMCPSegmentServer`）与
  `runner.go:3222` 的 `if r.tools.Register(a, tt) == nil { ... }`（`registerMCPSegmentServer`）——外部 MCP server 单工具失败跳过的
  **隔离语义**，不是 `_ =` 吞错，**保持原样**。
- `pkg/gateway/run_control.go:251-257` 的 `_ = s.RunRT.SetStatus(ctx, runID, status)`——注释写明拒绝是机制正常工作，属 plan 479 范围，不碰。
- `pkg/run/browser.go` / `skills.go` / `capture.go` / `subagent.go` 里 `Register*` 函数自身的实现（它们已正确返回 `error`）。
- **不抽 `registerAll` helper**：三个文件里已有大量一模一样的 `if err != nil { return err }` 块（`registry.go` 12 处 + `session_tools.go` 6 处），
  照抄同文件既有风格即可；抽 helper 会重排 `registerToolMeta` 与条件分支的交错位置。
- **注册顺序与 meta 调用位置是提示缓存的字节可见面**：工具数组的形状与顺序变了会让整段已缓存前缀重新计费。本计划只把
  `_ = X(...)` 原地展开为 `if err := X(...); err != nil { return err }`（`registerProductTools` 末尾用 `return st.Register(a, t1)`），
  不移动、不增删任何 `Register` / `registerToolMeta` / `registerMeta` 调用。
- **生产文件 import 块一个字不动**：本计划只在 `registry_test.go` 的 stdlib 组加 `"errors"`。`pkg/tool` 的 fan-out 上限是 **9**
  （`pkg/architecture/cache_test.go:195` `fanOutBudgets["tool"] = {current: 9, target: 8}`，`TestFanOutOnlyShrinks` `:263` 只统计非测试文件 import）；
  生产 import 块不变保证 fan-out 不增不减，`"errors"` 只在测试文件且属 stdlib。不要运行 `scripts/package-graph.sh`
  （它会覆写 `pkg/architecture/testdata/graph.json` 里的 `loc` 行数，污染非 in-scope 文件）。

## Commands you will need

所有表格里写「见代码块」的命令都放在对应 Step 的 ```bash 代码块中（避免正则竖线出现在表格单元格内）。所有 `go` 命令块内均已导出
`PKG_CONFIG_PATH`、`CGO_ENABLED=1`、scratch `FOREBRAIN_HOME` 与 worktree 外的私有 `GOTMPDIR`。

| Purpose | Command | Expected on success |
|---|---|---|
| Worktree bootstrap | 见 Git workflow 的 Bootstrap 代码块 | exit 0，输出 `BOOTSTRAP_OK` |
| Drift check | 见顶部 Drift check 代码块 | exit 0，输出 `DRIFT_OK` |
| 改动前基线（`run` / `tool` / `architecture` / TUI 定点） | 见 Step 0 各代码块 | 基线落盘成功，`STEP0_BASELINES_OK` |
| `s1` 红测试 | 见 Step 1 Verify 代码块 | exit 0（脚本断言测试本身 `rc=1` 行为变红），`STEP1_RED_CONFIRMED` |
| Part B 焦点测试与 vet | 见 Step 2 / Step 3 Verify 代码块 | `top_pass=4`（Step 2）/ `top_pass=6`（Step 3），0 FAIL |
| Part A 焦点测试与 vet | 见 Step 4 Verify 代码块 | `top_pass=2`，0 FAIL，`STEP4_OK` |
| 全量 `./pkg/tool` / `./pkg/run` / `./pkg/architecture` | 见 Step 5 后台启动 + 轮询 + 判定代码块 | `tool` 全绿；`run` SAME-SET；`architecture` 全绿 |
| `gofmt` 与 `go vet` | `gofmt -l` 限 4 个 in-scope 文件；`go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway`（见 Step 5(a)） | `gofmt` 无输出，`vet` exit 0 无输出 |

## Scope

**In scope**（你唯一允许修改的 4 个文件，多一个都不行）：

| 文件 | 改动 | 位置（改动前 `002ae1f2` 参考） |
|---|---|---|
| `pkg/tool/registry.go` | 10 处 `_ = st.Register` → 错误检查（9 处 `if err :=` + 末尾 1 处 `return st.Register`） | `RegisterDefaultTools` `:201`/`:203-207`/`:209`/`:212`/`:215`；`registerProductTools` `:442-443` |
| `pkg/tool/session_tools.go` | 6 处 `_ = st.Register` → `if err :=` 错误检查 | `registerSessionAndMemoryTools` `:36`/`:79`/`:81`/`:84`/`:86`/`:114` |
| `pkg/run/runner.go` | **6 处** `_ =` 注册调用 → `if err :=` 错误检查（含新增的 `RegisterBrowserTools`） | `loadLocked` `:1398-1402` 共 5 行 + `:1462` `RegisterSkillPublishTool` |
| `pkg/tool/registry_test.go` | stdlib import 组加 `"errors"`（紧跟 `"context"` 后）；文件末尾追加 `refusingToolAdder` 与 `TestRegisterDefaultToolsReportsAnAgentThatRefusesATool` | import 块（`:3-12`）与文件末尾（`:261-271` 锚点之后） |

**Out of scope**（一个字符都不要改）：

- `plans/README.md`、`plans/478-tool-registration-errors-surface.md` 以及任何 `plans/` 下文件（advisor 专属维护）。
- 上述「明确不改的东西与顺序约束」列出的两处 `slog.Warn`、两处 MCP `r.tools.Register` 分支、`run_control.go`、各 `Register*` 实现文件。
- `pkg/tool` / `pkg/run` / `pkg/tui` 下的**其它测试文件**（例如 `session_tools_test.go`、`memory_citation_test.go`、`runner_test.go`、
  `orchestration_llm_test.go`）：若它们因本改动失败，**STOP 并在报告里写明失败测试名与证据**，绝不修改这些文件去迁就。
- `pkg/architecture/testdata/graph.json`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`（禁止跑 `scripts/package-graph.sh` 或 SQL 快照生成器）。
- `third_party/silk`（git tracked 源码目录，保持原样）；`third_party/libtokenizers` 与 `third_party/pdfium` 顶层目录（只允许建真实目录 + 内部平台子目录 symlink）。
- 禁止新增任何 `Runner` 测试注入字段、禁止改任何函数签名、禁止 `go clean -cache`、禁止联网拉依赖、禁止 `git push` / `git merge` / `git rebase`。

## Git workflow

- 在 dispatch 创建的隔离 worktree 中工作（分支名由 dispatch 给定；若需自建，用 `git worktree add .worktrees/478-tool-registration-errors-surface -b plan/478-tool-registration-errors-surface`）。
  不要在主检出直接改。永不 push，永不 merge 进用户分支，永不 amend 已有提交。
- 本计划产生 **2 笔提交**（都在本地 worktree 分支上）：
  - **Commit 1（Part B 完成后，Step 3 末尾）**：`pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/tool/registry_test.go` 三个文件。
  - **Commit 2（Step 5 与 Done D1–D6 全部通过后）**：`pkg/run/runner.go`。
- Commit message 必须带 `Executed-by: <provider>/<ModelName>@<effort>`：取值规则是**照抄你自己 UI footer 的 Model@Effort**（含 provider 前缀的
  完整 footer 形如 `Executed-by: <provider>/<Model>@<Effort>`）。本次派发预期为 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；若你的 UI footer
  显示的 Model@Effort 不同，改成你自己 footer 的精确值；**永远不要写内部 model id `kmodel` 或 `qoqo/kmodel`**。下面模板里先写预期值，
  只有当你自己 UI footer 不同时才替换那一行 `Executed-by:` 的值（其余正文不动）。
- `plans/README.md` 和本计划文件由 advisor 维护，executor 不更新状态行、不改 `plans/`。

### Bootstrap（首次跑门禁前做一次）

`third_party/silk` 是 tracked 目录；`libtokenizers` 与 `pdfium` 必须是**真实目录 + 内部平台子目录 symlink**（禁止顶层目录 symlink）。
`pkg/gateway/dist` 复制主检出内容（`go:embed all:dist` 与 `TestWebBuildLoadsNoExternalAsset` 需要真实文档，`.gitkeep` 仍在原处所以 `git status` 干净）：

```bash
ROOT=$(pwd -P)
MAIN=$(cd "$(git rev-parse --git-common-dir)/.." && pwd -P)
[ "$MAIN" != "$ROOT" ] || { echo "STOP: run inside a linked worktree, not main checkout"; exit 1; }
test -d third_party/silk/internal || { echo "STOP: tracked third_party/silk missing"; exit 1; }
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
  test -d "third_party/$sub" || { echo "STOP: $sub is not a dir"; exit 1; }
  test ! -L "third_party/$sub" || { echo "STOP: $sub is a symlink"; exit 1; }
done
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc" || { echo "STOP: pdfium.pc missing"; exit 1; }
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -z "$(git status --porcelain)" || { echo "STOP: git status not clean after bootstrap"; git status --porcelain; exit 1; }
echo "BOOTSTRAP_OK"
```

## Steps

通用规则：文中所有 `:行号` 都是**改动前 `002ae1f2`** 的定位参考。每个 `EDIT` 块都必须用 `Find:` 围栏里的完整内容做逐字匹配
（`strings.Count == 1`），禁止拿行号跳行替换。整包测试套件**严格串行**：绝不同时启动两个后台测试任务；下一组启动前，前一组必须已轮询到
`.rc` 文件并跑完落盘判定块。

### Step 0 — 改动前快照与全量基线（必须在 `s1` 之前完成）

#### Step 0(a) 记录起始 HEAD 与顺序 / 签名 / import 快照

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
mkdir -p "$STATE_DIR"
FILES="pkg/run/runner.go pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go"
[ -z "$(git status --porcelain)" ] || { echo "STOP: worktree not clean at Step 0"; git status --porcelain; exit 1; }
[ -z "$(git diff 002ae1f2 -- $FILES)" ] || { echo "STOP: in-scope files differ from 002ae1f2 at Step 0"; exit 1; }
git rev-parse HEAD > "$STATE_DIR/base"
BASE_SHA=$(cat "$STATE_DIR/base")
[ "${#BASE_SHA}" = "40" ] || { echo "STOP: bad HEAD sha"; exit 1; }
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/tool/registry.go > "$STATE_DIR/seq.registry.pre"
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/tool/session_tools.go > "$STATE_DIR/seq.session.pre"
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/run/runner.go > "$STATE_DIR/seq.runner.pre"
[ "$(wc -l < "$STATE_DIR/seq.registry.pre" | tr -d ' ')" = "23" ] || { echo "STOP: registry seq.pre != 23"; exit 1; }
[ "$(wc -l < "$STATE_DIR/seq.session.pre" | tr -d ' ')" = "12" ] || { echo "STOP: session seq.pre != 12"; exit 1; }
[ "$(wc -l < "$STATE_DIR/seq.runner.pre" | tr -d ' ')" = "6" ] || { echo "STOP: runner seq.pre != 6"; exit 1; }
grep '^func ' pkg/tool/registry.go > "$STATE_DIR/funcs.registry.pre"
grep '^func ' pkg/tool/session_tools.go > "$STATE_DIR/funcs.session.pre"
grep '^func ' pkg/run/runner.go > "$STATE_DIR/funcs.runner.pre"
grep '^func ' pkg/tool/registry_test.go > "$STATE_DIR/funcs.test.pre"
[ "$(wc -l < "$STATE_DIR/funcs.registry.pre" | tr -d ' ')" = "21" ] || { echo "STOP: registry funcs.pre != 21"; exit 1; }
[ "$(wc -l < "$STATE_DIR/funcs.session.pre" | tr -d ' ')" = "38" ] || { echo "STOP: session funcs.pre != 38"; exit 1; }
[ "$(wc -l < "$STATE_DIR/funcs.runner.pre" | tr -d ' ')" = "121" ] || { echo "STOP: runner funcs.pre != 121"; exit 1; }
[ "$(wc -l < "$STATE_DIR/funcs.test.pre" | tr -d ' ')" = "12" ] || { echo "STOP: test funcs.pre != 12"; exit 1; }
sed -n '/^import (/,/^)/p' pkg/tool/registry.go > "$STATE_DIR/imp.registry.pre"
sed -n '/^import (/,/^)/p' pkg/tool/session_tools.go > "$STATE_DIR/imp.session.pre"
sed -n '/^import (/,/^)/p' pkg/run/runner.go > "$STATE_DIR/imp.runner.pre"
sed -n '/^import (/,/^)/p' pkg/tool/registry_test.go > "$STATE_DIR/imp.test.pre"
grep -F 'r.tools.Register(' pkg/run/runner.go > "$STATE_DIR/mcp.pre"
[ "$(wc -l < "$STATE_DIR/mcp.pre" | tr -d ' ')" = "2" ] || { echo "STOP: mcp.pre != 2 lines"; exit 1; }
echo "STEP0_SNAPSHOTS_OK START_HEAD=$BASE_SHA"
```

记下输出的 `START_HEAD=<40位hex>`（同时保存在 `$STATE_DIR/base`），最后 Final scope and commit gate 的 `BASE` 要填它。

#### Step 0(b) 基线 `./pkg/run` 全量（允许本机既有环境失败，如实记录集合与 rc）

先启动后台任务（立即返回）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
mkdir -p "$STATE_DIR"
test -f "$STATE_DIR/base" || { echo "STOP: Step 0(a) not done"; exit 1; }
log=$(mktemp /private/tmp/fb-478-run-base.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/run.base.logpath"
rm -f "$STATE_DIR/run.base.rc" "$STATE_DIR/run.base.rc.tmp" "$STATE_DIR/run.base.clean"
( go test -tags fts5 ./pkg/run -count=1 > "$log" 2>&1; rc=$?; echo "$rc" > "$STATE_DIR/run.base.rc.tmp"; mv "$STATE_DIR/run.base.rc.tmp" "$STATE_DIR/run.base.rc" ) </dev/null >/dev/null 2>&1 &
echo "started run-base pid=$! log=$log"
echo "RUN_BASE_STARTED"
```

轮询（每次一个前台短调用；若输出 `still running` 就**重复执行这一条轮询块**，不要重复启动测试，直到输出 `done rc=...`）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
i=0
while [ ! -f "$STATE_DIR/run.base.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -f "$STATE_DIR/run.base.rc" ]; then
  echo "done rc=$(cat "$STATE_DIR/run.base.rc")"
else
  log=$(cat "$STATE_DIR/run.base.logpath")
  echo "still running (rerun this poll block; do NOT restart tests)"
  tail -n 5 "$log" 2>/dev/null || true
fi
```

落盘基线（`run.base` 已跑完才执行）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
[ -f "$STATE_DIR/run.base.rc" ] || { echo "STOP: run.base still running"; exit 1; }
log=$(cat "$STATE_DIR/run.base.logpath")
rc=$(cat "$STATE_DIR/run.base.rc")
[ "$rc" = "0" ] || [ "$rc" = "1" ] || { echo "STOP: unexpected run.base rc=$rc"; tail -n 30 "$log"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in run.base"; exit 1; }
grep -qE '^(ok|FAIL)[[:space:]]' "$log" || { echo "STOP: no package result line in run.base"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/run.base.fails" || true
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
if [ "$rc" = "0" ]; then
  [ "$top_fail" = "0" ] || { echo "STOP: rc=0 but FAIL lines exist in run.base"; exit 1; }
else
  [ "$top_fail" -ge 1 ] || { echo "STOP: rc=1 but 0 top-level FAIL in run.base"; exit 1; }
fi
echo "RUN_BASE_RECORDED fails=$(wc -l < "$STATE_DIR/run.base.fails" | tr -d ' ') top_fail=$top_fail rc=$rc"
cat "$STATE_DIR/run.base.fails"
```

基线清洁检查（确认 `run.base` 不含已知 `t.TempDir` 清理竞态 flake）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.base.fails" || { echo "STOP: missing run.base.fails"; exit 1; }
if [ "$(grep -cF -e '--- FAIL: TestSubagentToolResultsKeepTheirShape' "$STATE_DIR/run.base.fails" || true)" != "0" ]; then
  echo "STOP-CONDITIONAL: run.base caught TestSubagentToolResultsKeepTheirShape cleanup flake; run RUN_EXTRA_FLAKE_ISOLATED block below, then rerun Step 0(b) once"
  exit 2
fi
touch "$STATE_DIR/run.base.clean"
echo "STEP0_RUN_BASE_CLEAN_OK"
```

**若上面基线清洁检查 exit 2（且仅因此 exit 2）**：`TestSubagentToolResultsKeepTheirShape`（`pkg/run/subagent_test.go:2228`）在测试体内用结构体字面量直接构造 `&Runner{Deps: …}`、**根本不调用 `loadLocked`**；仓内已有明确记录（plan 368 执行记录、`plans/README.md` 2026-11-23 条目）它在 macOS 上偶发 `t.TempDir` 清理竞态（`TempDir RemoveAll cleanup: unlinkat …: directory not empty`，无断言失败）。允许的有界处理：
先用下面共享块做隔离 `-count=10` 复验（必须 10 PASS / 0 FAIL），再**串行重跑一次 Step 0(b) 启动 + 轮询 + 落盘 + 基线清洁检查**（最多重跑一次；重跑后仍非清洁则 STOP 5）。除此之外基线里的既有失败一条都不要动：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
log=$(mktemp /private/tmp/fb-478-run-flake10.XXXXXX)
go test -tags fts5 ./pkg/run -run '^TestSubagentToolResultsKeepTheirShape$' -count=10 -v > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "flake isolated -count=10 top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "10" ] && [ "$top_fail" = "0" ] || { tail -n 40 "$log"; echo "STOP: isolated -count=10 did not pass 10/10"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in flake recheck"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: no tests to run in flake recheck"; exit 1; }
echo "RUN_EXTRA_FLAKE_ISOLATED_OK top_pass=$top_pass top_fail=$top_fail"
```

#### Step 0(c) 基线 `./pkg/tool` 全量（基线必须 0 FAIL、rc=0）

先启动后台任务（确认上一组 `run.base` 已落盘后再启动）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.base.fails" && test -f "$STATE_DIR/run.base.clean" || { echo "STOP: run.base baseline not recorded/clean yet (serial rule)"; exit 1; }
log=$(mktemp /private/tmp/fb-478-tool-base.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/tool.base.logpath"
rm -f "$STATE_DIR/tool.base.rc" "$STATE_DIR/tool.base.rc.tmp"
( go test -tags fts5 ./pkg/tool -count=1 > "$log" 2>&1; rc=$?; echo "$rc" > "$STATE_DIR/tool.base.rc.tmp"; mv "$STATE_DIR/tool.base.rc.tmp" "$STATE_DIR/tool.base.rc" ) </dev/null >/dev/null 2>&1 &
echo "started tool-base pid=$! log=$log"
echo "TOOL_BASE_STARTED"
```

轮询（`still running` 就重发本块，直到 `done rc=...`）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
i=0
while [ ! -f "$STATE_DIR/tool.base.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -f "$STATE_DIR/tool.base.rc" ]; then
  echo "done rc=$(cat "$STATE_DIR/tool.base.rc")"
else
  log=$(cat "$STATE_DIR/tool.base.logpath")
  echo "still running (rerun this poll block; do NOT restart tests)"
  tail -n 5 "$log" 2>/dev/null || true
fi
```

落盘基线（基线要求 0 FAIL）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
[ -f "$STATE_DIR/tool.base.rc" ] || { echo "STOP: tool.base still running"; exit 1; }
log=$(cat "$STATE_DIR/tool.base.logpath")
rc=$(cat "$STATE_DIR/tool.base.rc")
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in tool.base"; exit 1; }
grep -qE '^ok[[:space:]]' "$log" || { echo "STOP: no ok package line in tool.base"; tail -n 20 "$log"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/tool.base.fails" || true
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
[ "$rc" = "0" ] && [ "$top_fail" = "0" ] && [ ! -s "$STATE_DIR/tool.base.fails" ] || { echo "STOP: baseline pkg/tool not green (see timing-flake rule below)"; cat "$STATE_DIR/tool.base.fails"; exit 1; }
echo "TOOL_BASE_RECORDED fails=0 rc=$rc"
```

**计时抖动处理规则（仅适用于 `./pkg/tool`，基线与改后通用）**：整包串行跑时若失败集合里**只有**
`TestShellLedgerCancelledCommandStillRecorded` 和/或 `TestStandaloneShellDiffBudgetOnManyFiles` 这两条已知计时敏感用例
（500ms 等硬编码预算在高负载下偶发抖动），先用下面代码块单独复验这 2 条（预期 `-count=3` 下 `top_pass=6`、`top_fail=0`），
通过后**重跑一次该阶段的整包启动块 + 轮询块 + 落盘块**（启动块会生成新的 `mktemp` 日志并清掉旧 `.rc`），取干净整包结果再往下走；
其它任何测试失败、或复验 / 重跑后仍失败，直接 STOP 3 / STOP 6，绝不改测试：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
log=$(mktemp /private/tmp/fb-478-tool-timing.XXXXXX)
rc=0
go test -tags fts5 ./pkg/tool -run '^TestShellLedgerCancelledCommandStillRecorded$|^TestStandaloneShellDiffBudgetOnManyFiles$' -count=3 -v > "$log" 2>&1
rc=$?
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "timing recheck top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "6" ] && [ "$top_fail" = "0" ] || { tail -n 40 "$log"; exit 1; }
echo "TIMING_FLAKE_RECHECK_OK"
```

#### Step 0(d) 基线 `./pkg/architecture` 全量与 TUI 两个直接消费测试（前台串行）

`./pkg/architecture` 在当前基线应整包 `ok`（`rc=0`、0 FAIL；含 `TestImportsAreGroupedStdlibFirst`、`TestFanOutOnlyShrinks`、
`TestSQLiteStatementsUnchanged` 和依赖 `dist` 的 `TestWebBuildLoadsNoExternalAsset`）。若基线不绿说明环境/bootstrap 有问题，直接 STOP：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/tool.base.fails" || { echo "STOP: tool.base baseline not recorded yet"; exit 1; }
test -f "$STATE_DIR/run.base.fails" || { echo "STOP: run.base baseline not recorded yet"; exit 1; }
log=$(mktemp /private/tmp/fb-478-arch-base.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/arch.base.logpath"
go test -tags fts5 ./pkg/architecture -count=1 > "$log" 2>&1
rc=$?
echo "$rc" > "$STATE_DIR/arch.base.rc"
[ "$rc" = "0" ] || { echo "STOP: baseline pkg/architecture not green rc=$rc"; tail -n 40 "$log"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in arch.base"; exit 1; }
[ "$(grep -c '^--- FAIL: ' "$log" || true)" = "0" ] || { echo "STOP: arch.base has FAIL lines"; exit 1; }
grep -qE '^ok[[:space:]]' "$log" || { echo "STOP: no ok line in arch.base"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/arch.base.fails" || true
test ! -s "$STATE_DIR/arch.base.fails" || { echo "STOP: arch.base.fails non-empty"; exit 1; }
export FOREBRAIN_HOME="$(mktemp -d /private/tmp/fb-home-478.XXXXXX)"
log=$(mktemp /private/tmp/fb-478-tui-base.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/tui.base.logpath"
go test -tags fts5 ./pkg/tui -run '^TestEveryBuiltInToolHasAnApprovalTitle$|^TestEveryBuiltInToolCardHeadHasItsOwnWords$' -count=1 -v > "$log" 2>&1
rc=$?
echo "$rc" > "$STATE_DIR/tui.base.rc"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
[ "$rc" = "0" ] && [ "$top_pass" = "2" ] && [ "$top_fail" = "0" ] || { echo "STOP: tui base tests failed"; cat "$log"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: tui base matched 0 tests"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: tui base build failed"; exit 1; }
echo "STEP0_BASELINES_OK arch_rc=0 tui_top_pass=$top_pass"
```

### Step 1 — `s1`：新增红测试（只改 `pkg/tool/registry_test.go`，不动任何生产代码）

先用普通文件编辑工具按顺序应用下面 2 个 `group="s1"` 的 EDIT 块。此时 3 个生产 `.go` 文件必须仍保持原样。

<!-- BEGIN EDIT id=s1-import-errors path=pkg/tool/registry_test.go group=s1 -->
Find:
```go
import (
	"context"
	"strings"
	"testing"
```
Replace with:
```go
import (
	"context"
	"errors"
	"strings"
	"testing"
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-refusing-adder-test path=pkg/tool/registry_test.go group=s1 -->
Find:
```go
	coding := &AgentToolRuntime{Cfg: memoryToolsConfig(t), WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding}
	names = batchToolNames(t, coding)
	for _, required := range []string{
		"user_interaction", "enter_plan_mode", "exit_plan_mode",
		"memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note",
	} {
		if !names[required] {
			t.Fatalf("a coding conversation is missing %s, so the batch assertion proves nothing", required)
		}
	}
}
```
Replace with:
```go
	coding := &AgentToolRuntime{Cfg: memoryToolsConfig(t), WorkspaceRoot: t.TempDir(), ProjectType: state.ProjectTypeCoding}
	names = batchToolNames(t, coding)
	for _, required := range []string{
		"user_interaction", "enter_plan_mode", "exit_plan_mode",
		"memories_list", "memories_read", "memories_search", "memories_add_ad_hoc_note",
	} {
		if !names[required] {
			t.Fatalf("a coding conversation is missing %s, so the batch assertion proves nothing", required)
		}
	}
}

// refusingToolAdder 是一个 AddTool 永远失败的 ToolAdder。它存在的唯一理由是
// 让注册错误可注入：*agent.Agent 在 loadLocked 内部构造，测试无法替换。
type refusingToolAdder struct{ err error }

func (r refusingToolAdder) AddTool(*llm.Tool) error { return r.err }

// TestRegisterDefaultToolsReportsAnAgentThatRefusesATool 钉住的是：
// 一个工具挂不上去时，装配失败必须被报出来，而不是让调用方拿着残缺的
// 工具表继续上线。
func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool(t *testing.T) {
	st := NewState(t.TempDir())
	want := errors.New("agent refused the tool")
	err := RegisterDefaultTools(refusingToolAdder{err: want}, st, &AgentToolRuntime{Cfg: &appcfg.Root{}})
	if !errors.Is(err, want) {
		t.Fatalf("RegisterDefaultTools err = %v, want %v", err, want)
	}
}
```
<!-- END EDIT -->

模仿的既有范例是 `TestLSPToolRegisteredOnlyWhenFrozenOn`（`registry_test.go:132`）：同样 `NewState(t.TempDir())` +
`RegisterDefaultTools(a, st, rt)` + 检查返回 `error`。`refusingToolAdder` 只用 `registry_test.go` 包内已有的类型与符号
（`llm` 与 `appcfg` 原本就已 import），所以在未改生产代码的 BASE 上能正常编译，并按行为失败（`AddTool` 返回的 `want` 被 `_ =` 吞掉，
`RegisterDefaultTools` 返回 `nil`）。

**Verify**（此刻必须行为性变红：`rc=1`、`top_pass=0`、`top_fail=1`、0 `build failed`、精确失败文案 1 次）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.base.fails" && test -f "$STATE_DIR/tool.base.fails" || { echo "STOP: Step 0 baselines must be recorded BEFORE s1"; exit 1; }
[ "$(grep -cE '_ = st\.Register' pkg/tool/registry.go || true)" = "10" ] || { echo "STOP: production registry.go modified before s1 red"; exit 1; }
[ "$(grep -cE '_ = st\.Register' pkg/tool/session_tools.go || true)" = "6" ] || { echo "STOP: production session_tools.go modified before s1 red"; exit 1; }
[ "$(grep -cE '_ = (tool\.)?Register' pkg/run/runner.go || true)" = "6" ] || { echo "STOP: production runner.go modified before s1 red"; exit 1; }
test -z "$(gofmt -l pkg/tool/registry_test.go)" || { echo "STOP: gofmt not clean on registry_test.go"; gofmt -d pkg/tool/registry_test.go; exit 1; }
log=$(mktemp /private/tmp/fb-478-s1-red.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/s1.red.logpath"
go test -tags fts5 ./pkg/tool -run '^TestRegisterDefaultToolsReportsAnAgentThatRefusesATool$' -count=1 -v > "$log" 2>&1
rc=$?
cat "$log"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "1" ] || { echo "STOP: expected test-failure exit 1, got $rc"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: s1 failed to compile (build failed)"; exit 1; }
[ "$top_pass" = "0" ] && [ "$top_fail" = "1" ] || { echo "STOP: expected top_pass=0 top_fail=1"; exit 1; }
[ "$(grep -c '^--- FAIL: TestRegisterDefaultToolsReportsAnAgentThatRefusesATool' "$log" || true)" = "1" ] || { echo "STOP: target test did not fail once"; exit 1; }
[ "$(grep -cF 'RegisterDefaultTools err = <nil>, want agent refused the tool' "$log" || true)" = "1" ] || { echo "STOP: unexpected failure text (not behavioral nil-vs-want)"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: no tests to run"; exit 1; }
echo "STEP1_RED_CONFIRMED top_pass=$top_pass top_fail=$top_fail"
```

若这一步直接 PASS、编译失败或报错文本不是 `<nil>` vs `agent refused the tool`，**STOP 2 / STOP 3**，不要往下改生产代码。

### Step 2 — `s2`（Part B 前半）：`pkg/tool/registry.go` 10 处

按顺序应用下面 2 个 `group="s2"` 的 EDIT 块（第一块展开后第二块物理行号会后移，仍按 `Find` 内容匹配）。

<!-- BEGIN EDIT id=s2-register-default-loop path=pkg/tool/registry.go group=s2 -->
Find:
```go
	for _, t := range []*llm.Tool{t1, t2, t3} {
		_ = st.Register(a, t)
	}
	_ = st.Register(a, t7)
	_ = st.Register(a, tRetrieve)
	_ = st.Register(a, tProcess)
	_ = st.Register(a, t16)
	_ = st.Register(a, t17)
	if t21 != nil {
		_ = st.Register(a, t21)
	}
	if tLSP != nil {
		_ = st.Register(a, tLSP)
	}
	if tPresent != nil {
		_ = st.Register(a, tPresent)
	}
	return registerSessionAndMemoryTools(a, st, rt)
```
Replace with:
```go
	for _, t := range []*llm.Tool{t1, t2, t3} {
		if err := st.Register(a, t); err != nil {
			return err
		}
	}
	if err := st.Register(a, t7); err != nil {
		return err
	}
	if err := st.Register(a, tRetrieve); err != nil {
		return err
	}
	if err := st.Register(a, tProcess); err != nil {
		return err
	}
	if err := st.Register(a, t16); err != nil {
		return err
	}
	if err := st.Register(a, t17); err != nil {
		return err
	}
	if t21 != nil {
		if err := st.Register(a, t21); err != nil {
			return err
		}
	}
	if tLSP != nil {
		if err := st.Register(a, tLSP); err != nil {
			return err
		}
	}
	if tPresent != nil {
		if err := st.Register(a, tPresent); err != nil {
			return err
		}
	}
	return registerSessionAndMemoryTools(a, st, rt)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-product-tail path=pkg/tool/registry.go group=s2 -->
Find:
```go
	_ = st.Register(a, t1)
	return nil
```
Replace with:
```go
	return st.Register(a, t1)
```
<!-- END EDIT -->

**Verify**（本组边界 `pkg/tool` 可编译、`go vet` 干净；新测试在第一个 `st.Register` 就返回错误，此时已由 `s2` 转绿，焦点 4 个测试全 PASS）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
[ "$(grep -cE '_ = st\.Register' pkg/tool/registry.go || true)" = "0" ] || { echo "STOP: registry.go still has _ = st.Register"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/tool/registry.go || true)" = "0" ] || { echo "STOP: registry.go still has _ = .*Register"; exit 1; }
[ "$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/registry.go || true)" = "9" ] || { echo "STOP: registry.go if err st.Register != 9"; exit 1; }
[ "$(grep -cE 'return st\.Register\(a, t1\)' pkg/tool/registry.go || true)" = "1" ] || { echo "STOP: registry.go return st.Register != 1"; exit 1; }
test -z "$(gofmt -l pkg/tool/registry.go)" || { echo "STOP: gofmt registry.go"; gofmt -d pkg/tool/registry.go; exit 1; }
go vet -tags fts5 ./pkg/tool || { echo "STOP: go vet ./pkg/tool failed after s2"; exit 1; }
log=$(mktemp /private/tmp/fb-478-s2-focus.XXXXXX)
go test -tags fts5 ./pkg/tool -run '^TestRegisterDefaultToolsReportsAnAgentThatRefusesATool$|^TestLSPToolRegistrationOrder$|^TestLSPToolRegisteredOnlyWhenFrozenOn$|^TestBatchToolSetHasNoHumanInTheLoop$' -count=1 -v > "$log" 2>&1
rc=$?
cat "$log"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "4" ] && [ "$top_fail" = "0" ] || { echo "STOP: s2 focused tests failed"; exit 1; }
for t in TestRegisterDefaultToolsReportsAnAgentThatRefusesATool TestLSPToolRegistrationOrder TestLSPToolRegisteredOnlyWhenFrozenOn TestBatchToolSetHasNoHumanInTheLoop; do
  [ "$(grep -c "^--- PASS: $t " "$log" || true)" = "1" ] || { echo "STOP: missing PASS for $t"; exit 1; }
done
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in s2 verify"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: no tests to run in s2 verify"; exit 1; }
echo "STEP2_OK top_pass=$top_pass top_fail=$top_fail"
```

### Step 3 — `s3`（Part B 后半）：`pkg/tool/session_tools.go` 6 处 + Part B 边界门禁 + Commit 1

按顺序应用下面 3 个 `group="s3"` 的 EDIT 块（只用完整 `Find` 内容匹配，禁止按展开后的行号跳行）。

<!-- BEGIN EDIT id=s3-cb path=pkg/tool/session_tools.go group=s3 -->
Find:
```go
		registerToolMeta(st, cb, contextBudgetMeta, "session", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true})
		_ = st.Register(a, cb)
		stateRoot := rt.StateRoot()
```
Replace with:
```go
		registerToolMeta(st, cb, contextBudgetMeta, "session", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true})
		if err := st.Register(a, cb); err != nil {
			return err
		}
		stateRoot := rt.StateRoot()
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-session-todo path=pkg/tool/session_tools.go group=s3 -->
Find:
```go
		_ = st.Register(a, t1)
		if t3 != nil {
			_ = st.Register(a, t3)
		}
		if t3b != nil {
			_ = st.Register(a, t3b)
		}
		_ = st.Register(a, t12)
```
Replace with:
```go
		if err := st.Register(a, t1); err != nil {
			return err
		}
		if t3 != nil {
			if err := st.Register(a, t3); err != nil {
				return err
			}
		}
		if t3b != nil {
			if err := st.Register(a, t3b); err != nil {
				return err
			}
		}
		if err := st.Register(a, t12); err != nil {
			return err
		}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-memory-loop path=pkg/tool/session_tools.go group=s3 -->
Find:
```go
		for _, t := range tools {
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			_ = st.Register(a, t)
		}
```
Replace with:
```go
		for _, t := range tools {
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			if err := st.Register(a, t); err != nil {
				return err
			}
		}
```
<!-- END EDIT -->

**Verify**（Part B 完成边界：`pkg/tool` 16 处内层点全部改完；`pkg/tool` 与下游 `pkg/run` 均能编译并通过焦点测试）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
[ "$(grep -cE '_ = st\.Register' pkg/tool/session_tools.go || true)" = "0" ] || { echo "STOP: session_tools.go still has _ = st.Register"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/tool/session_tools.go || true)" = "0" ] || { echo "STOP: session_tools.go still has _ = .*Register"; exit 1; }
[ "$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/session_tools.go || true)" = "6" ] || { echo "STOP: session_tools.go if err st.Register != 6"; exit 1; }
n1=$(grep -cE '_ = st\.Register' pkg/tool/registry.go || true)
n2=$(grep -cE '_ = st\.Register' pkg/tool/session_tools.go || true)
[ "$((n1 + n2))" = "0" ] || { echo "STOP: inner _ = st.Register sum != 0"; exit 1; }
[ "$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/registry.go || true)" = "9" ] || { echo "STOP: registry.go if err count changed"; exit 1; }
test -z "$(gofmt -l pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go)" || { echo "STOP: gofmt pkg/tool files"; exit 1; }
go vet -tags fts5 ./pkg/tool || { echo "STOP: go vet ./pkg/tool failed after s3"; exit 1; }
log=$(mktemp /private/tmp/fb-478-s3-tool.XXXXXX)
go test -tags fts5 ./pkg/tool -run '^TestRegisterDefaultToolsReportsAnAgentThatRefusesATool$|^TestLSPToolRegistrationOrder$|^TestLSPToolRegisteredOnlyWhenFrozenOn$|^TestBatchToolSetHasNoHumanInTheLoop$|^TestOfficeRuntimeRegistersNoEnterPlanMode$|^TestMemoryCitationToolRegisteredUnderMemoryGate$' -count=1 -v > "$log" 2>&1
rc=$?
cat "$log"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "tool boundary top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "6" ] && [ "$top_fail" = "0" ] || { echo "STOP: s3 tool focused tests failed"; exit 1; }
for t in TestRegisterDefaultToolsReportsAnAgentThatRefusesATool TestLSPToolRegistrationOrder TestLSPToolRegisteredOnlyWhenFrozenOn TestBatchToolSetHasNoHumanInTheLoop TestOfficeRuntimeRegistersNoEnterPlanMode TestMemoryCitationToolRegisteredUnderMemoryGate; do
  [ "$(grep -c "^--- PASS: $t " "$log" || true)" = "1" ] || { echo "STOP: missing PASS for $t"; exit 1; }
done
export FOREBRAIN_HOME="$(mktemp -d /private/tmp/fb-home-478.XXXXXX)"
log2=$(mktemp /private/tmp/fb-478-s3-run.XXXXXX)
go test -tags fts5 ./pkg/run -run '^TestMCPStartupCancellationIsBoundedAndReleasesChildren$' -count=1 -v > "$log2" 2>&1
rc2=$?
top_pass2=$(grep -c '^--- PASS: ' "$log2" || true)
top_fail2=$(grep -c '^--- FAIL: ' "$log2" || true)
echo "run compile boundary top_pass=$top_pass2 top_fail=$top_fail2 rc=$rc2"
[ "$rc2" = "0" ] && [ "$top_pass2" = "1" ] && [ "$top_fail2" = "0" ] || { cat "$log2"; echo "STOP: pkg/run boundary compile/test failed after Part B"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] && [ "$(grep -c 'build failed' "$log2" || true)" = "0" ] || { echo "STOP: build failed at s3 boundary"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] && [ "$(grep -c 'no tests to run' "$log2" || true)" = "0" ] || { echo "STOP: no tests to run at s3"; exit 1; }
echo "STEP3_OK top_pass=$top_pass top_fail=$top_fail run_boundary_pass=$top_pass2"
```

**Commit 1（只在 `STEP3_OK` 之后执行；只提交 Part B 的 3 个文件）**：

```bash
expected=$(printf '%s\n' pkg/tool/registry.go pkg/tool/registry_test.go pkg/tool/session_tools.go | LC_ALL=C sort)
changed=$(git diff --name-only HEAD | LC_ALL=C sort)
[ "$changed" = "$expected" ] || { echo "STOP: dirty tracked files before Commit 1 are not the 3 Part B files:"; echo "$changed"; exit 1; }
[ -z "$(git ls-files --others --exclude-standard)" ] || { echo "STOP: unexpected untracked files before Commit 1"; git ls-files --others --exclude-standard; exit 1; }
msg=$(mktemp /private/tmp/fb-478-commit.XXXXXX)
cat > "$msg" <<'EOF'
fix(tool): propagate inner tool registration errors to callers

Report st.Register failures from RegisterDefaultTools, registerSessionAndMemoryTools, and registerProductTools instead of dropping them with blank assignments, and add a regression test proving AddTool refusal is returned to the caller.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { echo "STOP: Commit 1 message failed check-commit-message.sh"; exit 1; }
git add pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go || { echo "STOP: git add Commit 1 failed"; exit 1; }
git commit -s -F "$msg" || { echo "STOP: git commit 1 failed"; exit 1; }
rm -f "$msg"
body=$(git log -1 --format=%B)
[ "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>' || true)" = "1" ] || { echo "STOP: Commit 1 Signed-off-by != 1"; exit 1; }
[ "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" ] || { echo "STOP: Commit 1 Executed-by count != 1"; exit 1; }
[ "$(printf '%s\n' "$body" | grep -ci 'kmodel' || true)" = "0" ] || { echo "STOP: Commit 1 contains internal model id kmodel"; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "STOP: git status not clean after Commit 1"; git status --porcelain; exit 1; }
echo "COMMIT1_OK $(git rev-parse HEAD)"
```

### Step 4 — `s4`（Part A）：`pkg/run/runner.go` 6 处（含 `RegisterBrowserTools`）

按顺序应用下面 2 个 `group="s4"` 的 EDIT 块。不要动 `slog.Warn("skill discovery incomplete"` 和 `slog.Warn("skill refresh"`，
也不要动 `:3181` / `:3222` 附近的 MCP `r.tools.Register` 分支。

<!-- BEGIN EDIT id=s4-main-registrations path=pkg/run/runner.go group=s4 -->
Find:
```go
	_ = tool.RegisterDefaultTools(a, r.tools, rt)
	_ = RegisterSkillTool(a, r.tools)
	_ = RegisterCaptureTool(a, r.tools, r)
	_ = RegisterBrowserTools(a, r.tools, r)
	_ = RegisterSubagentTool(a, r.subagentFactory())
```
Replace with:
```go
	if err := tool.RegisterDefaultTools(a, r.tools, rt); err != nil {
		return err
	}
	if err := RegisterSkillTool(a, r.tools); err != nil {
		return err
	}
	if err := RegisterCaptureTool(a, r.tools, r); err != nil {
		return err
	}
	if err := RegisterBrowserTools(a, r.tools, r); err != nil {
		return err
	}
	if err := RegisterSubagentTool(a, r.subagentFactory()); err != nil {
		return err
	}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-skill-publish path=pkg/run/runner.go group=s4 -->
Find:
```go
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled)
	}
```
Replace with:
```go
	if r.ProjectType() != state.ProjectTypeBatch {
		if err := RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled); err != nil {
			return err
		}
	}
```
<!-- END EDIT -->

**Verify**（定向 `_ =` 计数归零、正向计数 6、2 个 `slog.Warn` 各 1、MCP 隔离分支各 1、`gofmt`/`vet` 干净、`loadLocked` 焦点测试 2 PASS）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
[ "$(grep -cE '_ = Register' pkg/run/runner.go || true)" = "0" ] || { echo "STOP: runner.go _ = Register != 0"; exit 1; }
[ "$(grep -cE '_ = tool\.Register' pkg/run/runner.go || true)" = "0" ] || { echo "STOP: runner.go _ = tool.Register != 0"; exit 1; }
[ "$(grep -cE '_ = (tool\.)?Register' pkg/run/runner.go || true)" = "0" ] || { echo "STOP: runner.go _ = (tool.)?Register != 0"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/run/runner.go || true)" = "0" ] || { echo "STOP: runner.go _ = .*Register != 0"; exit 1; }
[ "$(grep -cE '^[[:space:]]*if err := (tool\.)?Register' pkg/run/runner.go || true)" = "6" ] || { echo "STOP: runner.go if err Register != 6"; exit 1; }
[ "$(grep -cF 'slog.Warn("skill discovery incomplete"' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: skill discovery warn changed"; exit 1; }
[ "$(grep -cF 'slog.Warn("skill refresh"' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: skill refresh warn changed"; exit 1; }
[ "$(grep -cF 'if r.tools.Register(a, tt) != nil {' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: MCP != nil branch changed"; exit 1; }
[ "$(grep -cF 'if r.tools.Register(a, tt) == nil {' pkg/run/runner.go || true)" = "1" ] || { echo "STOP: MCP == nil branch changed"; exit 1; }
test -z "$(gofmt -l pkg/run/runner.go)" || { echo "STOP: gofmt runner.go"; gofmt -d pkg/run/runner.go; exit 1; }
go vet -tags fts5 ./pkg/run || { echo "STOP: go vet ./pkg/run failed after s4"; exit 1; }
log=$(mktemp /private/tmp/fb-478-s4-focus.XXXXXX)
go test -tags fts5 ./pkg/run -run '^TestMCPStartupCancellationIsBoundedAndReleasesChildren$|^TestSetPrimaryModelRollsBackOnLoadFailure$' -count=1 -v > "$log" 2>&1
rc=$?
cat "$log"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "2" ] && [ "$top_fail" = "0" ] || { echo "STOP: s4 focused tests failed"; exit 1; }
for t in TestMCPStartupCancellationIsBoundedAndReleasesChildren TestSetPrimaryModelRollsBackOnLoadFailure; do
  [ "$(grep -c "^--- PASS: $t " "$log" || true)" = "1" ] || { echo "STOP: missing PASS for $t"; exit 1; }
done
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in s4 verify"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: no tests to run in s4 verify"; exit 1; }
echo "STEP4_OK top_pass=$top_pass top_fail=$top_fail"
```

### Step 5 — 全量套件与静态门禁（严格串行，与 Step 0 基线对照）

#### Step 5(a) `gofmt` 与四个相关包的 `go vet`（前台）

`go vet` 覆盖 `tool`/`run`（改动包）和 `tui`/`gateway`（下游消费包，保证公共签名类型完全兼容）。不要跑 `go vet ./...`（会把无关包和全仓环境噪音拖进来）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
FILES="pkg/run/runner.go pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go"
out=$(gofmt -l $FILES)
[ -z "$out" ] || { echo "STOP: gofmt -l non-empty:"; echo "$out"; exit 1; }
go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway || { echo "STOP: go vet failed"; exit 1; }
echo "GOFMT_VET_OK"
```

#### Step 5(b) 改后 `./pkg/tool` 全量（必须 0 FAIL、rc=0，且与 `tool.base` 失败集合 diff 为空）

确认 5(a) 已通过、没有任何后台测试还在跑，再启动后台任务：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/tool.base.fails" || { echo "STOP: missing tool.base.fails"; exit 1; }
log=$(mktemp /private/tmp/fb-478-tool-after.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/tool.after.logpath"
rm -f "$STATE_DIR/tool.after.rc" "$STATE_DIR/tool.after.rc.tmp"
( go test -tags fts5 ./pkg/tool -count=1 > "$log" 2>&1; rc=$?; echo "$rc" > "$STATE_DIR/tool.after.rc.tmp"; mv "$STATE_DIR/tool.after.rc.tmp" "$STATE_DIR/tool.after.rc" ) </dev/null >/dev/null 2>&1 &
echo "started tool-after pid=$! log=$log"
echo "TOOL_AFTER_STARTED"
```

轮询（`still running` 就重发本块，直到 `done rc=...`）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
i=0
while [ ! -f "$STATE_DIR/tool.after.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -f "$STATE_DIR/tool.after.rc" ]; then
  echo "done rc=$(cat "$STATE_DIR/tool.after.rc")"
else
  log=$(cat "$STATE_DIR/tool.after.logpath")
  echo "still running (rerun this poll block; do NOT restart tests)"
  tail -n 5 "$log" 2>/dev/null || true
fi
```

落盘与基线比对（若只因 Step 0(c) 点名的 2 条计时用例红，按计时抖动规则跑 `TIMING_FLAKE_RECHECK` 并串行重跑本组 3 块一次；仍失败则 STOP 6）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
[ -f "$STATE_DIR/tool.after.rc" ] || { echo "STOP: tool.after still running"; exit 1; }
log=$(cat "$STATE_DIR/tool.after.logpath")
rc=$(cat "$STATE_DIR/tool.after.rc")
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in tool.after"; exit 1; }
grep -qE '^ok[[:space:]]' "$log" || { echo "STOP: no ok package line in tool.after"; tail -n 30 "$log"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/tool.after.fails" || true
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
diff -u "$STATE_DIR/tool.base.fails" "$STATE_DIR/tool.after.fails" || { echo "STOP: pkg/tool failure set changed"; exit 1; }
[ "$rc" = "0" ] && [ "$top_fail" = "0" ] && [ ! -s "$STATE_DIR/tool.after.fails" ] || { echo "STOP: pkg/tool after not green rc=$rc top_fail=$top_fail"; cat "$STATE_DIR/tool.after.fails"; exit 1; }
echo "TOOL_FULL_OK top_fail=$top_fail rc=$rc"
```

#### Step 5(c) 改后 `./pkg/run` 全量 SAME-SET（先确认 5(b) 已结束）

启动后台任务：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.base.fails" && test -f "$STATE_DIR/tool.after.fails" || { echo "STOP: baseline or tool.after missing (serial rule)"; exit 1; }
log=$(mktemp /private/tmp/fb-478-run-after.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/run.after.logpath"
rm -f "$STATE_DIR/run.after.rc" "$STATE_DIR/run.after.rc.tmp"
( go test -tags fts5 ./pkg/run -count=1 > "$log" 2>&1; rc=$?; echo "$rc" > "$STATE_DIR/run.after.rc.tmp"; mv "$STATE_DIR/run.after.rc.tmp" "$STATE_DIR/run.after.rc" ) </dev/null >/dev/null 2>&1 &
echo "started run-after pid=$! log=$log"
echo "RUN_AFTER_STARTED"
```

轮询（`still running` 就重发本块，直到 `done rc=...`）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
i=0
while [ ! -f "$STATE_DIR/run.after.rc" ] && [ "$i" -lt 15 ]; do
  sleep 10
  i=$((i + 1))
done
if [ -f "$STATE_DIR/run.after.rc" ]; then
  echo "done rc=$(cat "$STATE_DIR/run.after.rc")"
else
  log=$(cat "$STATE_DIR/run.after.logpath")
  echo "still running (rerun this poll block; do NOT restart tests)"
  tail -n 5 "$log" 2>/dev/null || true
fi
```

SAME-SET 判定（失败名字集合 `diff` 为空、`after.rc == base.rc`、0 `build failed`、包结果行存在、rc 与 FAIL 行数一致）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
[ -f "$STATE_DIR/run.after.rc" ] || { echo "STOP: run.after still running"; exit 1; }
[ -f "$STATE_DIR/run.base.rc" ] && [ -f "$STATE_DIR/run.base.fails" ] || { echo "STOP: run.base baseline files missing"; exit 1; }
log=$(cat "$STATE_DIR/run.after.logpath")
rc=$(cat "$STATE_DIR/run.after.rc")
base_rc=$(cat "$STATE_DIR/run.base.rc")
[ "$rc" = "0" ] || [ "$rc" = "1" ] || { echo "STOP: unexpected run.after rc=$rc"; tail -n 40 "$log"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in run.after"; exit 1; }
grep -qE '^(ok|FAIL)[[:space:]]' "$log" || { echo "STOP: no package result line in run.after"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/run.after.fails" || true
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
if [ "$rc" = "0" ]; then
  [ "$top_fail" = "0" ] || { echo "STOP: run.after rc=0 but FAIL lines exist"; exit 1; }
else
  [ "$top_fail" -ge 1 ] || { echo "STOP: run.after rc=1 but 0 top-level FAIL lines"; exit 1; }
fi
diff -u "$STATE_DIR/run.base.fails" "$STATE_DIR/run.after.fails" || { echo "STOP: pkg/run failure set changed from baseline"; exit 1; }
[ "$rc" = "$base_rc" ] || { echo "STOP: pkg/run rc changed base_rc=$base_rc after_rc=$rc"; exit 1; }
echo "RUN_SAME_SET_OK base_rc=$base_rc after_rc=$rc baseline_fails=$(wc -l < "$STATE_DIR/run.after.fails" | tr -d ' ')"
cat "$STATE_DIR/run.after.fails"
```

**条件分支（若且唯若上面 `RUN_SAME_SET_OK` 判定块 exit 1 时才执行；若它已 exit 0，完全跳过下面这个块直接去 Step 5(d)）**：

已知 `TestSubagentToolResultsKeepTheirShape` 在 macOS 上有 `t.TempDir` 清理竞态（`TempDir RemoveAll cleanup: unlinkat …: directory not empty`，见 Step 0(b) 证据说明）。
只允许在「**基线失败一条没少、改后只多出 `TestSubagentToolResultsKeepTheirShape` 这一条、`run.after` 退出码恰为 `1`（普通测试失败而非 panic/构建崩溃），且该测试从 `=== RUN` 到 `--- FAIL:` 的完整块内确实含 `TempDir RemoveAll cleanup:` + `unlinkat` + `directory not empty` 清理竞态**」时走一次有界重试。
注意 Go 的 `-v` 输出中 `t.Cleanup` 报错行打印在 `--- FAIL:` 行**之前**（advisor 已用最小 `go test` 实测验证），所以 `awk` 必须从 `=== RUN   TestSubagentToolResultsKeepTheirShape` 行起截取、到该测试自己的 `--- FAIL:` 行（含）结束，而不能从 `--- FAIL:` 才开始截。
下面块验证这些条件；通过后按下方说明接着运行 Step 0(b) 的 `RUN_EXTRA_FLAKE_ISOLATED_OK` 共享块做隔离 `-count=10` 复验（预期 10 PASS），再**重跑一次且仅一次 Step 5(c) 的启动 + 轮询 + `RUN_SAME_SET_OK` 判定三块**（第二次判定仍是严格 `diff` 为空 + `after.rc == base.rc`，绝不含糊放过）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.base.fails" && test -f "$STATE_DIR/run.after.fails" || { echo "STOP: missing fails files for retry gate"; exit 1; }
[ "$(cat "$STATE_DIR/run.after.rc")" = "1" ] || { echo "STOP 6: run.after rc is not 1 (ordinary test failure expected): $(cat "$STATE_DIR/run.after.rc")"; exit 1; }
comm -23 "$STATE_DIR/run.base.fails" "$STATE_DIR/run.after.fails" > "$STATE_DIR/run.missing.fails"
[ ! -s "$STATE_DIR/run.missing.fails" ] || { echo "STOP 6: baseline failures disappeared from run.after:"; cat "$STATE_DIR/run.missing.fails"; exit 1; }
comm -13 "$STATE_DIR/run.base.fails" "$STATE_DIR/run.after.fails" > "$STATE_DIR/run.extra.fails"
extra_n=$(wc -l < "$STATE_DIR/run.extra.fails" | tr -d ' ')
[ "$extra_n" = "1" ] || { echo "STOP 6: run.after extra failure count != 1:"; cat "$STATE_DIR/run.extra.fails"; exit 1; }
[ "$(cat "$STATE_DIR/run.extra.fails")" = "--- FAIL: TestSubagentToolResultsKeepTheirShape" ] || { echo "STOP 6: extra failure is not the documented TempDir flake:"; cat "$STATE_DIR/run.extra.fails"; exit 1; }
log=$(cat "$STATE_DIR/run.after.logpath")
awk '$0 == "=== RUN   TestSubagentToolResultsKeepTheirShape" {p=1} p==1 { if (seen && $0 ~ /^(=== RUN|--- |FAIL)/) exit; print; if ($0 ~ /^--- FAIL: TestSubagentToolResultsKeepTheirShape /) seen=1 }' "$log" > "$STATE_DIR/run.after.flake.txt"
test -s "$STATE_DIR/run.after.flake.txt" || { echo "STOP 6: could not extract flake block from run.after log"; exit 1; }
grep -q '^--- FAIL: TestSubagentToolResultsKeepTheirShape ' "$STATE_DIR/run.after.flake.txt" || { echo "STOP 6: extracted block lacks target --- FAIL line"; cat "$STATE_DIR/run.after.flake.txt"; exit 1; }
grep -qF 'TempDir RemoveAll cleanup:' "$STATE_DIR/run.after.flake.txt" || { echo "STOP 6: flake block has no TempDir RemoveAll cleanup line (not TempDir cleanup race)"; cat "$STATE_DIR/run.after.flake.txt"; exit 1; }
grep -q 'unlinkat' "$STATE_DIR/run.after.flake.txt" || { echo "STOP 6: flake block has no unlinkat line (not TempDir cleanup race)"; cat "$STATE_DIR/run.after.flake.txt"; exit 1; }
grep -q 'directory not empty' "$STATE_DIR/run.after.flake.txt" || { echo "STOP 6: flake block has no directory not empty line"; cat "$STATE_DIR/run.after.flake.txt"; exit 1; }
echo "RUN_EXTRA_DIFF_GATE_OK only_extra_is_TempDir_cleanup_flake=1"
```

上面 `RUN_EXTRA_DIFF_GATE_OK` 通过后，运行 Step 0(b) 的 `RUN_EXTRA_FLAKE_ISOLATED_OK` 共享块（隔离 `-count=10` 必须 10 PASS / 0 FAIL），
然后串行重跑 Step 5(c) 的启动块 + 轮询块 + `RUN_SAME_SET_OK` 判定块一次。第二次 `RUN_SAME_SET_OK` 若仍 exit 1，直接 STOP 6，不得再次重试。

#### Step 5(d) 改后 `./pkg/architecture` 全量必须通过 + TUI 两个直接消费测试（前台串行，先确认 5(c) 已结束）

`./pkg/architecture` 要求**整包通过**（不是只要求不新增 FAIL）：`rc=0`、0 `--- FAIL: `、有 `^ok` 行，且与 `arch.base` 失败集合 diff 为空。
`./pkg/tui` 只跑两个直接调用 `tool.RegisterDefaultTools` 的既有测试（不跑 `pkg/tui` 整包以免引入无关 UI 计时/环境红）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
test -f "$STATE_DIR/run.after.fails" || { echo "STOP: run.after not finished yet (serial rule)"; exit 1; }
log=$(mktemp /private/tmp/fb-478-arch-after.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/arch.after.logpath"
go test -tags fts5 ./pkg/architecture -count=1 > "$log" 2>&1
rc=$?
echo "$rc" > "$STATE_DIR/arch.after.rc"
[ "$rc" = "0" ] || { echo "STOP: pkg/architecture after not green rc=$rc"; tail -n 40 "$log"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "STOP: build failed in arch.after"; exit 1; }
[ "$(grep -c '^--- FAIL: ' "$log" || true)" = "0" ] || { echo "STOP: arch.after has FAIL lines"; tail -n 40 "$log"; exit 1; }
grep -qE '^ok[[:space:]]' "$log" || { echo "STOP: no ok line in arch.after"; exit 1; }
grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/arch.after.fails" || true
diff -u "$STATE_DIR/arch.base.fails" "$STATE_DIR/arch.after.fails" || { echo "STOP: arch failure set changed"; exit 1; }
export FOREBRAIN_HOME="$(mktemp -d /private/tmp/fb-home-478.XXXXXX)"
log=$(mktemp /private/tmp/fb-478-tui-after.XXXXXX)
printf '%s\n' "$log" > "$STATE_DIR/tui.after.logpath"
go test -tags fts5 ./pkg/tui -run '^TestEveryBuiltInToolHasAnApprovalTitle$|^TestEveryBuiltInToolCardHeadHasItsOwnWords$' -count=1 -v > "$log" 2>&1
rc=$?
echo "$rc" > "$STATE_DIR/tui.after.rc"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
echo "arch rc=0; tui after top_pass=$top_pass top_fail=$top_fail rc=$rc"
[ "$rc" = "0" ] && [ "$top_pass" = "2" ] && [ "$top_fail" = "0" ] || { echo "STOP: tui after tests failed"; cat "$log"; exit 1; }
for t in TestEveryBuiltInToolHasAnApprovalTitle TestEveryBuiltInToolCardHeadHasItsOwnWords; do
  [ "$(grep -c "^--- PASS: $t " "$log" || true)" = "1" ] || { echo "STOP: missing tui PASS for $t"; exit 1; }
done
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "STOP: no tests to run in tui after"; exit 1; }
echo "STEP5_ARCH_TUI_OK arch_ok=1 tui_top_pass=$top_pass"
```

## Test plan

| 测试 | 文件与位置（改动前 `002ae1f2` 参考） | 类型 | 断言 / 守卫内容 |
|---|---|---|---|
| `TestRegisterDefaultToolsReportsAnAgentThatRefusesATool`（本计划新增） | `pkg/tool/registry_test.go` 末尾 | 红→绿 | `refusingToolAdder.AddTool` 返回 `want` 时，`RegisterDefaultTools` 返回同一错误（`errors.Is(err, want)`）；BASE 上 `rc=1` 且报 `err = <nil>`，修复后 `PASS` |
| `TestLSPToolRegistrationOrder`（既有） | `pkg/tool/registry_test.go:183` | 回归守卫 | `lsp` 紧跟在 `request_permissions` 后一位（条件注册相对位置守卫，见 Step 2/3 代码块） |
| `TestLSPToolRegisteredOnlyWhenFrozenOn`（既有） | `pkg/tool/registry_test.go:132` | 回归守卫 | `lsp` 的 `CodeIntelTool` 冻结门控与 `ToolMeta` flags/desc 不变（见 Step 2/3 代码块） |
| `TestBatchToolSetHasNoHumanInTheLoop`（既有） | `pkg/tool/registry_test.go:241` | 回归守卫 | batch 项目类型排除人机交互类工具与 `memories_*`、保留 `session_todo`/`shell` 等；coding 对照组全保留（见 Step 2/3 代码块） |
| `TestOfficeRuntimeRegistersNoEnterPlanMode`（既有） | `pkg/tool/session_tools_test.go:673` | 回归守卫 | office 项目类型不注册 `enter_plan_mode`、保留 `exit_plan_mode`（见 Step 3 代码块，只跑不修改该测试文件） |
| `TestMemoryCitationToolRegisteredUnderMemoryGate`（既有） | `pkg/tool/memory_citation_test.go:259` | 回归守卫 | `report_memory_citations` 只在 memory 开启且非 batch 时注册（直接走 `registerSessionAndMemoryTools`，见 Step 3 代码块，只跑不改） |
| `TestMCPStartupCancellationIsBoundedAndReleasesChildren`（既有） | `pkg/run/runner_test.go:1638`（`:1679` 断言） | 回归守卫 | 关闭后的 Runner 调 `loadLocked(nil, false)` 返回非 nil error（Step 3/4 焦点 + `./pkg/run` 全量） |
| `TestSetPrimaryModelRollsBackOnLoadFailure`（既有） | `pkg/run/runner_test.go:2362` | 回归守卫 | load 失败返回非 nil error、回滚后 runtime 健康、前一模型选择与被发布 agent 保持（Step 4 焦点 + `./pkg/run` 全量 SAME-SET） |
| `TestEveryBuiltInToolHasAnApprovalTitle` / `TestEveryBuiltInToolCardHeadHasItsOwnWords`（既有） | `pkg/tui/overlays_test.go:6538` / `pkg/tui/tool_header_test.go:54` | 下游消费守卫 | 两者都经 `tool.RegisterDefaultTools` 构造默认工具表，工具名集合与卡片标题不变（Step 0(d)/5(d) 各跑一次，`top_pass=2`） |
| `./pkg/tool` 全量 / `./pkg/run` 全量 / `./pkg/architecture` 全量 | 对应包 | 全量门禁 | `tool` 与 `architecture` 0 FAIL `rc=0`；`run` 失败名集合与 `.rc` 同 Step 0 基线完全一致（SAME-SET）；`TestFanOutOnlyShrinks` 与 `TestImportsAreGroupedStdlibFirst` 通过 |

### 红→绿覆盖边界（诚实记账，不夸大也不绕过去加测试钩子）

1. **新测试直接覆盖的是内层 16 处中的第 1 个站点**：`refusingToolAdder` 拒绝所有 `AddTool`，修复后的 `RegisterDefaultTools`
   在第一个 `st.Register`（`registry.go:201` 循环里的 `read_file`）就 `return err`。因此本测试钉住的是「`RegisterDefaultTools` 在
   `ToolAdder.AddTool` 拒绝时把错误原样返回给调用方」这一内层边界；它**走不到** `RegisterDefaultTools` 其余 8 处、
   `registerSessionAndMemoryTools` 的 6 处和 `registerProductTools` 的 1 处，也**不会走到外层 `runner.go`**。
2. **其余 15 个内层站点与外层 6 个站点靠什么证明**：
   - 22 处全部是同一机械变换，由 Done D1 的负向计数（`_ = st.Register` / `_ = Register` / `_ = tool.Register` 等全部归零）与
     正向计数（9 / 1 / 6 / 6）以及裸调用反绕过断言共同锁死，漏改一处或改成裸调用吞错都会立刻红；
   - Done D3 / D4 证明所有 `func ` 签名序列、生产 import 块与归一化注册/meta 调用**顺序序列**与改动前逐字节一致（`diff` 为空）；
   - 全量 `./pkg/tool` 0 FAIL（覆盖不同项目类型与门控下的既有注册测试）与全量 `./pkg/run` SAME-SET 证明正常路径行为不变。
3. **外层 `loadLocked` 新增的 6 个 `return err` 分支没有注入式红→绿单测，这是刻意接受的边界**：
   `loadLocked` 内的 `a` 是局部真实 `*agent.Agent`（`agent.New` 于 `runner.go:1332` 构造），`r.tools` 是具体类型 `*tool.State`；
   真实 `AddTool` 只在重名时失败。不给 `Runner` 加测试专用注入字段或拆 `loadLocked`，就无法从测试让外层 6 处之一失败而内层不先失败，
   而这两件事都被本计划禁止（STOP 10）。外层接通由以下事实与门禁保证：`loadLocked` 本就是会返回错误的装配路径
   （`errRunnerClosed`、`llm.Configure` 等已在 `return err`）；调用方 `config.go:2296-2308` 已实现回滚 + `unhealthy` + `runtimeUncertainError`，
   `rebuildPreviousRuntimeLocked`（`config.go:2323-2328`）直接上抛；既有回滚与关闭拒绝测试在 `./pkg/run` 全量中 SAME-SET 保持通过；
   D1/D3/D4 机械证明 6 处只做了 `_ = X(...)` → `if err := X(...); err != nil { return err }`。

## Done criteria

以下 D1–D6 **全部 exit 0** 才算完成。每个块都是自包含 POSIX `/bin/sh`，可在独立 shell 调用里直接跑。
D1–D6 读取 `$STATE_DIR` 里 Step 0 保存的快照与 Step 0/5 的原始测试日志，**必须在最后的 `STATE_DIR` 清理块之前全部跑完**；
D1–D6 在 Commit 2 之前（Commit 1 已提交、`runner.go` 未提交）与 Commit 2 之后都成立。

### Done D1 — 22 处 `_ =` 吞错归零 + 正向传播计数 + 裸调用反绕过

```bash
[ "$(grep -cE '_ = st\.Register' pkg/tool/registry.go || true)" = "0" ] || { echo "FAIL D1: registry _ = st.Register"; exit 1; }
[ "$(grep -cE '_ = st\.Register' pkg/tool/session_tools.go || true)" = "0" ] || { echo "FAIL D1: session _ = st.Register"; exit 1; }
[ "$(grep -cE '_ = Register' pkg/run/runner.go || true)" = "0" ] || { echo "FAIL D1: runner _ = Register"; exit 1; }
[ "$(grep -cE '_ = tool\.Register' pkg/run/runner.go || true)" = "0" ] || { echo "FAIL D1: runner _ = tool.Register"; exit 1; }
[ "$(grep -cE '_ = (tool\.)?Register' pkg/run/runner.go || true)" = "0" ] || { echo "FAIL D1: runner _ = (tool.)?Register"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/tool/registry.go || true)" = "0" ] || { echo "FAIL D1: registry _ = .*Register"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/tool/session_tools.go || true)" = "0" ] || { echo "FAIL D1: session _ = .*Register"; exit 1; }
[ "$(grep -cE '_ = .*Register' pkg/run/runner.go || true)" = "0" ] || { echo "FAIL D1: runner _ = .*Register"; exit 1; }
r_if=$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/registry.go || true)
r_ret=$(grep -cE 'return st\.Register\(a, t1\)' pkg/tool/registry.go || true)
s_if=$(grep -cE 'if err := st\.Register\(a, ' pkg/tool/session_tools.go || true)
u_if=$(grep -cE '^[[:space:]]*if err := (tool\.)?Register' pkg/run/runner.go || true)
[ "$r_if" = "9" ] && [ "$r_ret" = "1" ] && [ "$s_if" = "6" ] && [ "$u_if" = "6" ] || { echo "FAIL D1: positive counts r_if=$r_if r_ret=$r_ret s_if=$s_if u_if=$u_if"; exit 1; }
[ "$(grep -cE '^[[:space:]]*st\.Register\(' pkg/tool/registry.go || true)" = "0" ] || { echo "FAIL D1: bare st.Register in registry.go"; exit 1; }
[ "$(grep -cE '^[[:space:]]*st\.Register\(' pkg/tool/session_tools.go || true)" = "0" ] || { echo "FAIL D1: bare st.Register in session_tools.go"; exit 1; }
[ "$(grep -cE '^[[:space:]]*(tool\.)?Register[A-Z]' pkg/run/runner.go || true)" = "0" ] || { echo "FAIL D1: bare Register in runner.go"; exit 1; }
echo "DONE1_OK inner_swallow=0 outer_swallow=0 inner_propagated=$((r_if + r_ret + s_if)) outer_propagated=$u_if total_propagated=$((r_if + r_ret + s_if + u_if))"
```

### Done D2 — 两处 best-effort `slog.Warn` 未动 + MCP 隔离分支原样未动

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
BASE_SHA=$(cat "$STATE_DIR/base")
[ "$(grep -cF 'slog.Warn("skill discovery incomplete"' pkg/run/runner.go || true)" = "1" ] || { echo "FAIL D2: skill discovery warn count"; exit 1; }
[ "$(grep -cF 'slog.Warn("skill refresh"' pkg/run/runner.go || true)" = "1" ] || { echo "FAIL D2: skill refresh warn count"; exit 1; }
if git diff "$BASE_SHA" -- pkg/run/runner.go | grep -E '^[+-].*slog\.Warn'; then
  echo "FAIL D2: slog.Warn lines were touched"; exit 1
fi
[ "$(grep -cF 'if r.tools.Register(a, tt) != nil {' pkg/run/runner.go || true)" = "1" ] || { echo "FAIL D2: MCP != nil count"; exit 1; }
[ "$(grep -cF 'if r.tools.Register(a, tt) == nil {' pkg/run/runner.go || true)" = "1" ] || { echo "FAIL D2: MCP == nil count"; exit 1; }
grep -F 'r.tools.Register(' pkg/run/runner.go > "$STATE_DIR/mcp.after"
diff -u "$STATE_DIR/mcp.pre" "$STATE_DIR/mcp.after" || { echo "FAIL D2: MCP r.tools.Register lines changed"; exit 1; }
echo "DONE2_OK warn_discovery=1 warn_refresh=1 mcp_branches_unchanged=1"
```

### Done D3 — 签名序列不变、无新增 helper、import 边界正确、生成文件未动

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
BASE_SHA=$(cat "$STATE_DIR/base")
for tag in registry session runner; do
  case "$tag" in
    registry) f=pkg/tool/registry.go ;;
    session) f=pkg/tool/session_tools.go ;;
    runner) f=pkg/run/runner.go ;;
  esac
  grep '^func ' "$f" > "$STATE_DIR/funcs.$tag.after"
  diff -u "$STATE_DIR/funcs.$tag.pre" "$STATE_DIR/funcs.$tag.after" || { echo "FAIL D3: func signature sequence changed in $f"; exit 1; }
  sed -n '/^import (/,/^)/p' "$f" > "$STATE_DIR/imp.$tag.after"
  diff -u "$STATE_DIR/imp.$tag.pre" "$STATE_DIR/imp.$tag.after" || { echo "FAIL D3: production import block changed in $f"; exit 1; }
done
grep '^func ' pkg/tool/registry_test.go > "$STATE_DIR/funcs.test.after"
sed -e '/^func (r refusingToolAdder) AddTool(\*llm\.Tool) error { return r\.err }$/d' -e '/^func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool(t \*testing\.T) {$/d' "$STATE_DIR/funcs.test.after" > "$STATE_DIR/funcs.test.after.existing"
diff -u "$STATE_DIR/funcs.test.pre" "$STATE_DIR/funcs.test.after.existing" || { echo "FAIL D3: pre-existing func signatures in registry_test.go changed"; exit 1; }
pre_n=$(wc -l < "$STATE_DIR/funcs.test.pre" | tr -d ' ')
after_n=$(wc -l < "$STATE_DIR/funcs.test.after" | tr -d ' ')
[ "$after_n" = "$((pre_n + 2))" ] || { echo "FAIL D3: registry_test.go func count delta != 2"; exit 1; }
[ "$(grep -c '^func (r refusingToolAdder) AddTool(' pkg/tool/registry_test.go || true)" = "1" ] || { echo "FAIL D3: AddTool signature mismatch"; exit 1; }
[ "$(grep -c '^func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool(' pkg/tool/registry_test.go || true)" = "1" ] || { echo "FAIL D3: test func signature mismatch"; exit 1; }
sed -n '/^import (/,/^)/p' pkg/tool/registry_test.go > "$STATE_DIR/imp.test.after"
sed '/^\t"errors"$/d' "$STATE_DIR/imp.test.after" > "$STATE_DIR/imp.test.after.noerrors"
diff -u "$STATE_DIR/imp.test.pre" "$STATE_DIR/imp.test.after.noerrors" || { echo "FAIL D3: test import block changed beyond adding errors"; exit 1; }
[ "$(grep -cF '"errors"' pkg/tool/registry_test.go || true)" = "1" ] || { echo "FAIL D3: errors import count != 1"; exit 1; }
git diff --quiet "$BASE_SHA" -- pkg/architecture/testdata/graph.json pkg/architecture/testdata/sqlite_sql_snapshot.json || { echo "FAIL D3: graph.json or sqlite_sql_snapshot.json modified"; exit 1; }
git diff --quiet "$BASE_SHA" -- third_party/silk || { echo "FAIL D3: third_party/silk modified"; exit 1; }
[ -z "$(git status --porcelain -- third_party/silk)" ] || { echo "FAIL D3: third_party/silk dirty"; exit 1; }
echo "DONE3_OK func_seq_unchanged=1 prod_imports_unchanged=1 test_import_only_errors=1 fixtures_clean=1"
```

### Done D4 — 注册与 meta 调用顺序序列逐项一致（提示缓存字节面不变）

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/tool/registry.go > "$STATE_DIR/seq.registry.after"
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/tool/session_tools.go > "$STATE_DIR/seq.session.after"
sed -nE 's/^[[:space:]]+//; s/[[:space:]]+$//
/^\/\//d; /^func /d
/^(_ = |if err := |return )?(st\.Register\(|(tool\.)?Register[A-Z]|registerToolMeta\(|registerMeta\()/ {
  s/^(_ = |if err := |return )//
  s/; err != nil \{$//
  p
}' pkg/run/runner.go > "$STATE_DIR/seq.runner.after"
[ "$(wc -l < "$STATE_DIR/seq.registry.after" | tr -d ' ')" = "23" ] || { echo "FAIL D4: registry seq count != 23"; exit 1; }
[ "$(wc -l < "$STATE_DIR/seq.session.after" | tr -d ' ')" = "12" ] || { echo "FAIL D4: session seq count != 12"; exit 1; }
[ "$(wc -l < "$STATE_DIR/seq.runner.after" | tr -d ' ')" = "6" ] || { echo "FAIL D4: runner seq count != 6"; exit 1; }
diff -u "$STATE_DIR/seq.registry.pre" "$STATE_DIR/seq.registry.after" || { echo "FAIL D4: registry call order/content changed"; exit 1; }
diff -u "$STATE_DIR/seq.session.pre" "$STATE_DIR/seq.session.after" || { echo "FAIL D4: session call order/content changed"; exit 1; }
diff -u "$STATE_DIR/seq.runner.pre" "$STATE_DIR/seq.runner.after" || { echo "FAIL D4: runner call order/content changed"; exit 1; }
echo "DONE4_OK seq_registry=23 seq_session=12 seq_runner=6 diff_empty=1"
```

### Done D5 — 红→绿测试存在且转绿、`gofmt` / `go vet` 全过

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
GOTMPDIR=$(mktemp -d /private/tmp/fb-gotmp-478.XXXXXX)
export GOTMPDIR
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-home-478.XXXXXX)
export FOREBRAIN_HOME
FILES="pkg/run/runner.go pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go"
[ -z "$(gofmt -l $FILES)" ] || { echo "FAIL D5: gofmt not clean"; gofmt -d $FILES; exit 1; }
go vet -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway || { echo "FAIL D5: go vet failed"; exit 1; }
[ "$(grep -c '^func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool' pkg/tool/registry_test.go || true)" = "1" ] || { echo "FAIL D5: test func missing"; exit 1; }
[ "$(grep -c '^type refusingToolAdder' pkg/tool/registry_test.go || true)" = "1" ] || { echo "FAIL D5: refusingToolAdder missing"; exit 1; }
log=$(mktemp /private/tmp/fb-478-d5-test.XXXXXX)
go test -tags fts5 ./pkg/tool -run '^TestRegisterDefaultToolsReportsAnAgentThatRefusesATool$' -count=1 -v > "$log" 2>&1
rc=$?
cat "$log"
top_pass=$(grep -c '^--- PASS: ' "$log" || true)
top_fail=$(grep -c '^--- FAIL: ' "$log" || true)
[ "$rc" = "0" ] && [ "$top_pass" = "1" ] && [ "$top_fail" = "0" ] || { echo "FAIL D5: test not green"; exit 1; }
[ "$(grep -c '^--- PASS: TestRegisterDefaultToolsReportsAnAgentThatRefusesATool ' "$log" || true)" = "1" ] || { echo "FAIL D5: named PASS missing"; exit 1; }
[ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "FAIL D5: build failed"; exit 1; }
[ "$(grep -c 'no tests to run' "$log" || true)" = "0" ] || { echo "FAIL D5: no tests to run"; exit 1; }
echo "DONE5_OK top_pass=$top_pass top_fail=$top_fail gofmt_clean=1 vet_ok=1"
```

### Done D6 — Step 0 / Step 5 原始日志与 `.rc` 复核 + 4 文件改动面核对

不轻信落盘的 `.fails`：直接从保存的原始 `go test` 日志重新提取失败集合与 `build failed` / `^ok` 标志比对，防止空 `.fails` 假 SAME-SET。

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
BASE_SHA=$(cat "$STATE_DIR/base")
for f in base run.base.rc run.base.fails run.base.logpath run.after.rc run.after.fails run.after.logpath tool.base.rc tool.base.fails tool.base.logpath tool.after.rc tool.after.fails tool.after.logpath arch.base.rc arch.base.logpath arch.after.rc arch.after.logpath tui.base.logpath tui.after.logpath; do
  test -f "$STATE_DIR/$f" || { echo "FAIL D6: missing artifact $f (run Step 0 before s1 and Step 5 on final code)"; exit 1; }
done
for tag in tool.base tool.after; do
  log=$(cat "$STATE_DIR/$tag.logpath")
  test -f "$log" || { echo "FAIL D6: log file gone for $tag"; exit 1; }
  [ "$(cat "$STATE_DIR/$tag.rc")" = "0" ] || { echo "FAIL D6: $tag rc != 0"; exit 1; }
  [ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "FAIL D6: build failed in $tag"; exit 1; }
  [ "$(grep -c '^--- FAIL: ' "$log" || true)" = "0" ] || { echo "FAIL D6: FAIL lines in $tag"; exit 1; }
  grep -qE '^ok[[:space:]]' "$log" || { echo "FAIL D6: no ok line in $tag"; exit 1; }
done
for tag in run.base run.after; do
  log=$(cat "$STATE_DIR/$tag.logpath")
  test -f "$log" || { echo "FAIL D6: log file gone for $tag"; exit 1; }
  r=$(cat "$STATE_DIR/$tag.rc")
  [ "$r" = "0" ] || [ "$r" = "1" ] || { echo "FAIL D6: bad rc in $tag"; exit 1; }
  [ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "FAIL D6: build failed in $tag"; exit 1; }
  grep -qE '^(ok|FAIL)[[:space:]]' "$log" || { echo "FAIL D6: no package result line in $tag"; exit 1; }
  grep -E '^--- FAIL: ' "$log" | sed -E 's/ \([0-9.]+s\)$//' | LC_ALL=C sort -u > "$STATE_DIR/$tag.recheck.fails" || true
  diff -u "$STATE_DIR/$tag.fails" "$STATE_DIR/$tag.recheck.fails" || { echo "FAIL D6: stored $tag.fails differs from log"; exit 1; }
done
[ "$(cat "$STATE_DIR/run.base.rc")" = "$(cat "$STATE_DIR/run.after.rc")" ] || { echo "FAIL D6: run rc base != after"; exit 1; }
diff -u "$STATE_DIR/run.base.recheck.fails" "$STATE_DIR/run.after.recheck.fails" || { echo "FAIL D6: run failure set from logs differs"; exit 1; }
for tag in arch.base arch.after; do
  log=$(cat "$STATE_DIR/$tag.logpath")
  test -f "$log" || { echo "FAIL D6: log file gone for $tag"; exit 1; }
  [ "$(cat "$STATE_DIR/$tag.rc")" = "0" ] || { echo "FAIL D6: $tag rc != 0"; exit 1; }
  [ "$(grep -c 'build failed' "$log" || true)" = "0" ] || { echo "FAIL D6: build failed in $tag"; exit 1; }
  [ "$(grep -c '^--- FAIL: ' "$log" || true)" = "0" ] || { echo "FAIL D6: FAIL lines in $tag"; exit 1; }
  grep -qE '^ok[[:space:]]' "$log" || { echo "FAIL D6: no ok line in $tag"; exit 1; }
done
tlog=$(cat "$STATE_DIR/tui.after.logpath")
[ "$(grep -c '^--- PASS: ' "$tlog" || true)" = "2" ] && [ "$(grep -c '^--- FAIL: ' "$tlog" || true)" = "0" ] || { echo "FAIL D6: tui after pass count wrong"; exit 1; }
changed=$(git diff --name-only "$BASE_SHA" | LC_ALL=C sort)
expected=$(printf '%s\n' pkg/run/runner.go pkg/tool/registry.go pkg/tool/registry_test.go pkg/tool/session_tools.go | LC_ALL=C sort)
[ "$changed" = "$expected" ] || { echo "FAIL D6: changed files vs BASE differ from exact 4 in-scope files:"; echo "$changed"; exit 1; }
[ -z "$(git ls-files --others --exclude-standard)" ] || { echo "FAIL D6: untracked non-ignored files present"; git ls-files --others --exclude-standard; exit 1; }
echo "DONE6_OK run_base_fails=$(wc -l < "$STATE_DIR/run.base.fails" | tr -d ' ') run_after_fails=$(wc -l < "$STATE_DIR/run.after.fails" | tr -d ' ') same_set=1 files=4"
```

## Final commit and scope gate

只有在 **Step 5 全部通过且 Done D1–D6 全部 exit 0** 之后才执行本节。先提交 Commit 2（Part A），再跑最终范围与提交门禁，
**最后**跑 `STATE_DIR` 清理块（清理在所有最终比较完成之后）。

### Commit 2 — 提交 Part A（只提交 `pkg/run/runner.go`）

如果你的 UI footer Model@Effort 与预期 `qoqo/Kimi-K3.2-Flash@max` 不同，把 heredoc 里 `Executed-by:` 那一行改成你自己 footer 的精确值
（绝不能写 `kmodel`）：

```bash
expected="pkg/run/runner.go"
changed=$(git diff --name-only HEAD | LC_ALL=C sort)
[ "$changed" = "$expected" ] || { echo "STOP: dirty tracked files before Commit 2 != pkg/run/runner.go:"; echo "$changed"; exit 1; }
[ -z "$(git ls-files --others --exclude-standard)" ] || { echo "STOP: untracked files before Commit 2"; git ls-files --others --exclude-standard; exit 1; }
msg=$(mktemp /private/tmp/fb-478-commit.XXXXXX)
cat > "$msg" <<'EOF'
fix(run): propagate outer registration errors in loadLocked

Return errors from the six Register* calls in Runner.loadLocked (including RegisterBrowserTools) instead of discarding them with blank assignments, so a failed registration rolls back or reports load failure through the existing loadWithIntentLocked error path rather than publishing an incomplete agent. Keep the best-effort skill warnings and MCP per-tool skip isolation unchanged.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { echo "STOP: Commit 2 message failed check-commit-message.sh"; exit 1; }
git add pkg/run/runner.go || { echo "STOP: git add Commit 2 failed"; exit 1; }
git commit -s -F "$msg" || { echo "STOP: git commit 2 failed"; exit 1; }
rm -f "$msg"
body=$(git log -1 --format=%B)
[ "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>' || true)" = "1" ] || { echo "STOP: Commit 2 Signed-off-by != 1"; exit 1; }
[ "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" ] || { echo "STOP: Commit 2 Executed-by count != 1"; exit 1; }
[ "$(printf '%s\n' "$body" | grep -ci 'kmodel' || true)" = "0" ] || { echo "STOP: Commit 2 contains internal model id kmodel"; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "STOP: git status not clean after Commit 2"; git status --porcelain; exit 1; }
echo "COMMIT2_OK $(git rev-parse HEAD)"
```

### Final scope and commit gate（单块自包含 POSIX `/bin/sh`）

把下面第一行单引号里的占位符 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 替换为你 Step 0(a) 打印的 `START_HEAD`（或 Commit 1/2 前后
`git rev-parse` 起点记录的那个 40 位小写十六进制提交；也可读 `/private/tmp/fb-478-state-$(basename "$PWD")/base` 查看，**但本块本身不依赖任何 shell 外部变量**）。
除替换第一行 `BASE='...'` 的值之外不要改本块其它内容：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "STOP: BASE must be 40 lowercase hex"; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "STOP: BASE length != 40"; exit 1; }
git merge-base --is-ancestor "$BASE" HEAD || { echo "STOP: BASE is not an ancestor of HEAD"; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "STOP: git status --porcelain not clean"; git status --porcelain; exit 1; }
commits=$(git rev-list "$BASE..HEAD")
[ -n "$commits" ] || { echo "STOP: no commits in BASE..HEAD"; exit 1; }
n=$(printf '%s\n' "$commits" | wc -l | tr -d ' ')
for c in $commits; do
  for f in $(git diff-tree --no-commit-id --name-only -r "$c"); do
    case "$f" in
      pkg/run/runner.go|pkg/tool/registry.go|pkg/tool/registry_test.go|pkg/tool/session_tools.go) ;;
      *) echo "STOP: commit $c touches out-of-scope file $f"; exit 1 ;;
    esac
  done
  m=$(mktemp /private/tmp/fb-478-verifymsg.XXXXXX)
  git log -1 --format=%B "$c" > "$m"
  scripts/check-commit-message.sh "$m" || { echo "STOP: commit $c failed check-commit-message.sh"; rm -f "$m"; exit 1; }
  rm -f "$m"
  b=$(git log -1 --format=%B "$c")
  [ "$(printf '%s\n' "$b" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>' || true)" = "1" ] || { echo "STOP: commit $c Signed-off-by count != 1"; exit 1; }
  [ "$(printf '%s\n' "$b" | grep -c '^Executed-by:' || true)" = "1" ] || { echo "STOP: commit $c Executed-by count != 1"; exit 1; }
  [ "$(printf '%s\n' "$b" | grep -ci 'kmodel' || true)" = "0" ] || { echo "STOP: commit $c contains kmodel"; exit 1; }
done
changed=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
expected=$(printf '%s\n' pkg/run/runner.go pkg/tool/registry.go pkg/tool/registry_test.go pkg/tool/session_tools.go | LC_ALL=C sort)
[ "$changed" = "$expected" ] || { echo "STOP: aggregate committed diff files != exact 4 in-scope files:"; echo "$changed"; exit 1; }
[ -z "$(git status --porcelain)" ] || { echo "STOP: final git status --porcelain not clean"; exit 1; }
echo "SCOPE_AND_COMMITS_OK commits=$n"
```

### 最终清理 `STATE_DIR`（仅在上面 `SCOPE_AND_COMMITS_OK` 输出之后执行一次）

`STATE_DIR` 在 `/private/tmp` 下、worktree 之外，删除它不影响 git 状态；执行后不要再回头重跑依赖 `.pre` 快照的 D2/D3/D4/D6
（那些判据已经在上面全部通过）：

```bash
STATE_DIR="/private/tmp/fb-478-state-$(basename "$PWD")"
case "$STATE_DIR" in
  /private/tmp/fb-478-state-*) rm -rf "$STATE_DIR" ;;
  *) echo "STOP: unexpected STATE_DIR"; exit 1 ;;
esac
test ! -e "$STATE_DIR" || { echo "STOP: STATE_DIR still exists"; exit 1; }
echo "STATE_DIR_CLEANUP_OK"
```

## STOP conditions

出现以下任一情况，**立即停止并报告**（写明触发的编号、命令输出与失败测试/文件清单），不要自行发挥、不要放宽判据：

1. **Drift check 不通过**：`git diff 002ae1f2` 对 4 个 in-scope 文件非空、开工前 in-scope 文件脏，或 Drift 中任何计数不等于预期
   （`10` / `6` / `5+1=6`，正向计数 `0`，`errors` import 0，新测试函数 0）。不要改成「忽略 diff 只看计数」硬闯。
2. **任一 EDIT 块的 `Find` 匹配次数不是恰好 1 次**（0 次或多次），或发现需要改动 4 个 in-scope 文件之外的文件才能完成修改。
   不要模糊匹配、不要跳行手改、不要扩大 `Find` 上下文到改动逻辑本身。
3. **Step 1 红态不符合预期**：`s1` 后测试直接 PASS、`rc != 1`、日志出现 `build failed` 或其它编译错误、`top_pass != 0`、
   `top_fail != 1`、出现 `no tests to run`，或失败文案不是 `RegisterDefaultTools err = <nil>, want agent refused the tool`；
   或者 `s1` 执行时 Step 0 的 `run.base` / `tool.base` 基线还没落盘。
4. **Bootstrap 环境不满足**：`third_party/silk` 缺失或不是真实 tracked 目录、`pdfium.pc` 缺失、当前在主检出而非 linked worktree、
   或 Bootstrap 后 `git status --porcelain` 非空。禁止把 `third_party/silk` 或 `libtokenizers`/`pdfium` 做成顶层 symlink，禁止联网下载依赖。
5. **Step 0 基线异常**：`tool.base` 非全绿（按计时抖动规则复验 + 串行重跑整包后仍非绿也算）；`run.base` 的 rc 不在 `{0,1}`、
   出现 `build failed`、缺 `ok`/`FAIL` 包结果行、或 rc 与 `--- FAIL: ` 行数矛盾；`arch.base` 不是整包 `rc=0` 0 FAIL；
   TUI 两个基线测试不是恰好 2 PASS。`./pkg/run` 基线里已有的环境失败要原样记录，**不要顺手修它们**。
   唯一的基线 flake 例外是 `TestSubagentToolResultsKeepTheirShape` 的 `t.TempDir` 清理竞态：只有按 Step 0(b) 流程隔离 `-count=10` 全绿并串行重跑一次基线后，
   `run.base.clean` 才能落盘；重跑后基线仍带它则 STOP 5。
6. **改后回归集合偏离基线或全量门禁不过**：`tool.after` 有 FAIL（除计时规则允许的一次串行重跑外）；`run.after` 的
   `diff run.base.fails run.after.fails` 非空、`after.rc != base.rc`、出现 `build failed` 或缺包结果行；`arch.after` 不是整包 `rc=0` 0 FAIL；
   TUI 两个改后测试不是 2 PASS；或 Step 5(a)/D5 的 `gofmt -l` 非空、`go vet` 非零。
   改后 `pkg/run` 唯一允许的有界重试是 Step 5(c) 条件分支：基线失败零减少、仅多出 `TestSubagentToolResultsKeepTheirShape` 一条且其日志块同时含
   `unlinkat` 与 `directory not empty`、隔离 `-count=10` 10/10 PASS、串行重跑整包恰好一次后 `RUN_SAME_SET_OK` 严格通过；其它任何新增/消失失败或第二次仍不一致都 STOP 6。
7. **修复既有测试失败需要碰范围外测试文件**：若 `pkg/tool` 或 `pkg/run` 中某个既有测试因错误传播而失败，且让它通过需要改
   `session_tools_test.go`、`memory_citation_test.go`、`runner_test.go`、`orchestration_llm_test.go` 或其它任何非 4 文件清单内的测试文件——
   **STOP 并在报告里写清失败测试名与根因分析**，绝不修改那些文件，也绝不把错误传播改回 `_ =` 来掩盖失败。
8. **Done D1–D4 的任一防绕过断言失败**：残留 `_ =` 或裸 `st.Register`/`Register*` 调用、正向计数不是 `9/1/6/6`、
   `slog.Warn` 被改、`mcp.pre` 与 `mcp.after` 的 `diff` 非空、`func ` 签名序列或生产 import 块 `diff` 非空、
   注册/meta 顺序序列 `seq.*` `diff` 非空、`graph.json`/`sqlite_sql_snapshot.json` 出现 diff。不要修改 Done 脚本或 `.pre` 快照来凑过。
9. **提交门禁或 Scope 门禁失败**：`check-commit-message.sh` 非零、`Signed-off-by: wubin1989 <328454505@qq.com>` 计数不是 1、
   `Executed-by:` 计数不是 1 或含 `kmodel`、提交里混入第 5 个文件、`git diff --name-only "$BASE" HEAD` 不等于 4 个文件、
   提交后 `git status --porcelain` 非空、`BASE` 不是 40 位小写 hex 或不是 HEAD 祖先。禁止 `--no-verify`、禁止 amend 基线已有提交、禁止 push/merge。
10. **觉得需要下列任一手动作才能让测试或代码成立**：给 `Runner` 加测试注入字段/接口、替换 `agent.New` 为可替换工厂、拆分 `loadLocked`、
    抽 `registerAll` 或类似 helper、改任何现有函数签名、给生产 `.go` 文件加新 import、跑 `scripts/package-graph.sh` 或 SQL 快照生成器、
    跑 `go clean -cache`、把两处 best-effort `slog.Warn` 或两处 MCP `r.tools.Register` 分支改成 `return err`、或去改 `plans/README.md`。
    这些都超出本计划契约，一律 STOP 并报告，不要实施。

## Maintenance notes

- **以后新增一个默认工具时**：照 `RegisterDefaultTools` 现在的样子写——构造函数 `if err != nil { return err }`，按需
  `registerToolMeta`/`registerMeta`，然后 `if err := st.Register(a, tX); err != nil { return err }`。**新工具追加在数组末尾**，不要插进中间：
  工具数组的形状和顺序是提示缓存前缀的一部分，插入中间会让已缓存前缀重新计费。新增外层注册函数到 `loadLocked` 时同样检查 `err` 并
  `return err`，不要写 `_ =`。
- **本改动让 `loadLocked` 的失败面增加了 6 条 `return err`（`:1398-1402` 五处 + `:1462` 一处）**。这些失败发生在 `a` 仍是局部变量、
  `r.main` 尚未发布之前，会走 `loadWithIntentLocked`（`config.go:2296-2308`）的回滚或 `runtimeUncertainError` 路径。
  如果以后把装配步骤移到 `r.main = a`（`:1468`，注意它只在 `pendingMCP == nil` 时执行，否则由 MCP load settle 发布）之后，
  就不再受同一层「未发布失败可丢弃局部 `a`」保护，需要单独考虑部分装配后果。
- **`add()` 的失败里最可能在将来真发生的是重名**：内置工具重名现在会表现为 `loadLocked` 失败并走调用方回滚/报错路径，
  而不是某个工具悄悄消失。外部 MCP 工具的注册仍走 `runner.go:3181` / `:3222` 的单工具跳过/隔离逻辑，不受本改动影响。
  排查时先看错误里的 `ToolAlreadyExistsError{Name: …}`。
- **测试注入粒度**：`TestRegisterDefaultToolsReportsAnAgentThatRefusesATool` 的 `refusingToolAdder` 拒绝第一个 `AddTool`，
  只证明「首个失败原样返回」。将来若要证明后面的特定工具（例如 `session_todo` 或某个 `memories_*`）失败也原样返回，
  可在 `pkg/tool/registry_test.go` 内让 fake `ToolAdder` 按调用序号或 `t.Name()` 定向拒绝（仍只在 `pkg/tool` 包内测，不动 `Runner`）。
- 与 plan 479 的边界：479 处理「失败是机制正常工作、只需记录日志」（如 `SetStatus` 被拒），本计划处理「失败会让系统进入用户看不见的坏状态、
  必须向上传播」。两者语义不同，不要互相套用结论。

## Review notes

- **本次刷新依据**：原计划起草于 `10a49b81`，explorer 在 `002ae1f2` 复核发现 `runner.go` 自原稿后新增了第 6 处 `_ =`：
  `5eaba303` 加入的 `_ = RegisterBrowserTools(a, r.tools, r)`（现 `runner.go:1401`），位于 `loadLocked` 内原 5 处注册调用正中间，
  同属一个缺陷族、同一函数、返回值已是 `error`，故纳入 Part A。内层 `_ = st.Register` 实测 `registry.go:10`、`session_tools.go:6`（共 **16**），
  外层实测 **6**（其中 `_ = Register` 5 行、`_ = tool.Register` 1 行），总计 **16 + 6 = 22**。
  `git diff 002ae1f2 b46f4aaf -- <4 files>` 实测为空，plan 476（fanout `ran_for`）只碰 `subagent.go`/`subagent_test.go`，与 478 不相交。
- **原稿过期门禁已全部替换**：
  - 原稿对 `10a49b81` 做 `git diff` 数 `^+func` 与 `registerToolMeta` 会永远红（上游新增 `MCPStartup.InventorySource` 等函数）——
    改为 Step 0 在编辑前捕获 `seq.*.pre`、`funcs.*.pre`、`imp.*.pre`、`mcp.pre` 快照文件，改后用 `diff -u` 直接比较文件（顺序序列不排序、保持原序）。
  - 原稿要求 `./pkg/run` 与 `./pkg/architecture`「全绿 ok」假设立不住：`./pkg/run` 在本机有 4–5 条 `orchestration_llm_test.go` 相关环境性既有失败，
    改为 Step 0 实测 `run.base.fails` 与 `run.base.rc` 后做严格 SAME-SET（`diff` 空 + `after.rc == base.rc` + 0 `build failed` + 有包结果行 + rc/FAIL 行数一致，
    D6 再从原始日志独立重算一遍防假 SAME-SET）；`./pkg/architecture` 在自举 `pkg/gateway/dist` 后应整包全绿，故要求 `rc=0` 0 FAIL。
  - 原稿只查 `_ =` 归零可被「裸 `st.Register(...)` 表达式语句」绕过——补了 `9/1/6/6` 正向计数、裸调用 `^[[:space:]]*st.Register(` 归零断言与完整调用序列 `diff`。
  - 原稿未保护 `runner.go:3181` / `:3222` MCP 隔离分支与两处 best-effort `slog.Warn`——补了 `grep -cF` 字面计数与 `mcp.pre`/`mcp.after` `diff` 及 `slog.Warn` diff 行检查。
  - 原稿 Step 0(c) 在 explorer 草稿里带了一个标「不要使用」的占位 bash 块（含未定义 `rc_unused` 与 `pipefail`）——本计划已彻底删除该占位块，
    所有 bash 块统一为自包含 POSIX `/bin/sh`（无 `pipefail`、无跨调用变量、`mktemp` 模板均以 `X` 结尾、`grep -E` 交替、Go `-run` 裸 `|` 且不放进表格）。
  - `third_party` 自举改为真实目录 + 内部平台子目录 symlink（不存在的平台目录跳过，避免悬空 symlink），不碰 tracked `third_party/silk`，结尾 `git status --porcelain` 为空。
- **关于 `TestSubagentToolResultsKeepTheirShape` 的有界 flake 分支（Step 0(b) / Step 5(c)）**：该测试在 `subagent_test.go:2228` 用 `&Runner{}` 字面量直接构造、
  不经过 `loadLocked`，仓内 plan 368 与 `README.md` 历史条目已记录其 macOS `t.TempDir` 清理竞态。首次 dry run 全量 `run.after` 曾遇到它比基线多出这一条；
  随后连续两次完整基线实测都只有固定 5 条环境失败、最终一轮完整 dry run 基线与改后首轮即严格 SAME-SET（`retries=0`）。计划仍保守保留有界分支：
  只有「基线失败零减少 + 仅多出这一条 + 该测试 `--- FAIL:` 后日志块同时含 `unlinkat` 与 `directory not empty` + 隔离 `-count=10` 10/10 PASS」才允许串行重跑整包一次，
  且重跑后最终判据仍是严格 `diff` 空 + `after.rc == base.rc`。该分支的正/反 5 组日志样本已单独实跑验证（正样本 rc=0，4 个反样本全部 rc=1）；
  `RUN_EXTRA_FLAKE_ISOLATED_OK` 共享块亦在真实运行中实测 `top_pass=10 top_fail=0 rc=0`。
- **Advisor 待办（executor 不做）**：`plans/README.md` 表格中 478 行（用 `grep -nF '(478-tool-registration-errors-surface.md)' plans/README.md` 定位，
  当前约 `:2506`）仍写 `16` 处内层 + `5` 处外层与旧行号 `:1332-1335`/`:1395`/`:1348`/`:1389`，由 advisor 按 `README_SUGGESTED_ROW_DESCRIPTION`
  把该行摘要格更新为 `16 + 6 = 22`（含 `RegisterBrowserTools`）与顺序/签名守护说明；历史日志行不要改。
- **Dry-run 实测记录（本计划文件解析回放，全部通过）**：在 `/private/tmp/fb-dry-478` detached worktree（起点 `b46f4aaff748f4a841d09f2608c4867157197ad1`）
  用 `/private/tmp/fb_plan_blocks.py` 解析本文件后按顺序回放，全部 exit 0（总耗时 296.8s）：
  36 个 bash 块全过 `/bin/sh -n`；Drift `DRIFT_OK`、Bootstrap `BOOTSTRAP_OK`（顶层真实目录 + 内部平台 symlink + `silk` 原样）；
  Step 0 在 `s1` 前完成：基线失败 0 FAIL rc=0（`ok 33.937s`），`./pkg/run` 基线 `rc=1` 且恰 5 条环境失败（`TestActionHookRecordsTheRequestingSubagentOnTheAction`、
  `TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、
  `TestEditOutsideWorkspaceFromSubagentAsksForApproval`，`FAIL 77.514s`），`./pkg/architecture` 基线 rc=0（`ok 2.653s`），TUI 基线 `top_pass=2`；
  `s1` 红态实测 `rc=1`、`top_pass=0`、`top_fail=1`、`build failed=0`、文案 `RegisterDefaultTools err = <nil>, want agent refused the tool` 恰 1 次；
  `s2` 焦点 `top_pass=4`，`s3` `pkg/tool` 焦点 `top_pass=6` 且 `pkg/run` 编译边界 `top_pass=1`，Commit 1 只含 3 个 Part B 文件；
  `s4` 焦点 `top_pass=2`；`gofmt`/`go vet` 四包全净；改后 `./pkg/tool` 全量 0 FAIL rc=0（`ok 33.603s`），改后 `./pkg/run` 首轮即 `rc=1` 与基线 5 条完全相同
  （`FAIL 74.160s`，`diff` 空、SAME-SET），改后 `./pkg/architecture` 整包 rc=0 0 FAIL（`ok 2.777s`），TUI 改后 `top_pass=2`；
  D1–D6 在 Commit 2 前后各跑一遍全过；Commit 1 + Commit 2 两笔提交（`Signed-off-by` 与 `Executed-by` 各 1、`kmodel` 0）后字面 `BASE` Scope 块输出
  `SCOPE_AND_COMMITS_OK commits=2`；反例全被拦下（脏树 rc=1、额外 out-of-scope 提交 rc=1、非法 `BASE` rc=1；裸 `st.Register` 绕过变异使 D1 变红 rc=1、
  注册顺序交换变异使 D4 变红 rc=1、篡改 `slog.Warn` 变异使 D2 变红 rc=1）；最后 `STATE_DIR_CLEANUP_OK` 删除 `STATE_DIR`，dry worktree 已移除，author worktree 仅本文件 `M`。

### Advisor pre-review mechanical fix（Step 5(c) 条件 flake 重试块）

- **起因（advisor 用最小 Go 实测证明）**：在 `go test -v` 中，`t.Cleanup` 的报错行（`file_test.go:N: TempDir RemoveAll cleanup: unlinkat ...: directory not empty`）打印在 `--- FAIL: TestName (...)` 行**之前**（advisor 用 `t.Cleanup(func(){ t.Errorf("CLEANUP_BOOM unlinkat: directory not empty") })` 实跑验证顺序为 `CLEANUP_BOOM` 行 → `--- FAIL:` 行）。作者原 `awk` 从 `^--- FAIL: TestSubagentToolResultsKeepTheirShape ` 才置 `p=1`，导致真发生清理竞态时截取的 `run.after.flake.txt` 永远不含前面的 `unlinkat` 行，条件重试门在真实 flake 场景下 100% 误拒（主 `RUN_SAME_SET_OK` 路径本身正确，仅兜底分支失效）。
- **修正（仅改该条件重试块与其紧邻说明散文，其余 9 个 EDIT 块与所有主路径 Verify/Done 块不变）**：
  1. `awk` 改为从精确行 `=== RUN   TestSubagentToolResultsKeepTheirShape` 起开始打印，直到本测试自己的 `^--- FAIL: TestSubagentToolResultsKeepTheirShape ` 行（含）后、遇到下一个列首 `=== RUN`/`--- `/`FAIL` 行即 `exit`——完整覆盖打印在 `--- FAIL:` 之前的 `t.TempDir` 清理报错，且绝不混入下一个测试的输出。
  2. 新增 `run.after.rc == "1"` 断言（只准普通测试失败的退出码，panic/崩溃非 1 一律拒）与提取块必须含目标 `^--- FAIL: TestSubagentToolResultsKeepTheirShape ` 行断言。
  3. 在原有 `unlinkat` 与 `directory not empty` 检查之外，加 `grep -qF 'TempDir RemoveAll cleanup:'`（防止测试体内自己跑 `RemoveAll` 产生的 `unlinkat directory not empty` 业务错误冒充 `t.TempDir` 清理竞态）。
  4. 紧邻散文同步说明 `t.Cleanup` 输出顺序事实与 `TempDir RemoveAll cleanup:` 条件；后续隔离 `-count=10` 共享块与「重跑一次且仅一次后严格 `RUN_SAME_SET_OK`」流程未变。
- **advisor 样本实测（2026-12-30）**：从正式主计划解析出该条件块原样经 `/bin/sh` 跑 6 组带真实子测试缩进行与包级 `FAIL` 尾行的日志样本：正样本（清理报错在 `--- FAIL:` 前、基线失败集合含 2 个环境失败且改后全部保留、仅多这 1 条、`rc=1`）→ 块 `rc=0` 输出 `RUN_EXTRA_DIFF_GATE_OK`；5 个反样本（缺 `unlinkat`、测试体自删无 `TempDir RemoveAll cleanup:` 前缀、`rc=2`、多第 2 个新增失败测试、基线失败少 1 条）全部 `rc=1` 在对应守卫处拒绝。临时 `STATE_DIR`/脚本/GOTMPDIR 已全部清理。此条件块仍交独立冷读评审独立复核。

### 独立冷读评审结论（advisor 记录）

- **Reviewer / rounds**：全新独立 `subagent_type="plan"` 冷读评审（未参与起草，独立 `git clone --no-hardlinks` 至 `/private/tmp/fb-review478-cold1` detached `dda7c965`、内部建 `.worktrees/478-review` 满足 Bootstrap 链接 worktree 守卫）→ **第 1 个完整轮次 `VERDICT: APPROVE`，`FINDINGS: none`**。评审前后计划文件 sha256 均为 `f8bcad5d2ddc385e72c119b9bd656720a577aaef2c3874bb1164f20a7dc62c94`、正文（自 `> **Executor instructions**` 起）sha256 均为 `f0dc8da6b17a8820758c7027c2e30456ee690b58c6be02216c81a2e992a7d0b1`。
- **评审独立实测要点**：
  - 块与解析：`parse_plan` 与评审自写解析器结果逐字节一致（9 EDIT `s1=2,s2=2,s3=3,s4=2`、36 bash）；顺序回放 `Find` 计数全 1；块路径集 == Scope 4 文件 == Done D6 `expected` 排序集；36 个 bash `/bin/sh -n` 全过；机械卫生扫描全过；573/476 scope 与 478 的 4 文件零交集核实。
  - 全链路干跑（全部原样 `/bin/sh` 跑块，`GOPROXY=off`、每次 `timeout<=170`、包串行）：Bootstrap/`DRIFT_OK`/`STEP0_SNAPSHOTS_OK`；`run.base` 基线恰 5 个 `orchestration_llm_test.go` 环境失败（`RUN_BASE_RECORDED fails=5 top_fail=5 rc=1`）、`tool.base`/`arch.base`/TUI 基线全绿；`s1` 红 `STEP1_RED_CONFIRMED top_pass=0 top_fail=1`（精确文案 `RegisterDefaultTools err = <nil>, want agent refused the tool`，0 编译错）；`s2` `STEP2_OK top_pass=4`；`s3` `STEP3_OK top_pass=6 run_boundary_pass=1`；Commit 1（3 个 tool 文件）`COMMIT1_OK`；`s4` `STEP4_OK top_pass=2`；Step 5(a)–(d) 全绿（`TOOL_FULL_OK`、`RUN_SAME_SET_OK base_rc=1 after_rc=1 baseline_fails=5` 一次通过、`STEP5_ARCH_TUI_OK`），评审用 Python 独立重算原始 `run.base`/`run.after` 日志失败集一致。D1–D6 在 Commit 2 前后各过一遍（`inner_propagated=16 outer_propagated=6 total_propagated=22`），Commit 2 后字面 `BASE` Final scope 输出 `SCOPE_AND_COMMITS_OK commits=2`。
  - 承重反测：3 组生产变异（一处改回 `_ = st.Register` → D1 红；交换 `t7`/`tRetrieve` 顺序 → D1 绿而 D4 红；篡改 `slog.Warn` payload → D2 红）各自精确命中；Final scope 8 类反例（含 `kmodel` 提交——`check-commit-message.sh` 单独跑放行而 Final 块 `kmodel` 守卫拦下）全 `rc=1`。
  - Step 5(c) 修正块专项复核：1 个真实格式正样本（含缩进子测试行、`TempDir RemoveAll cleanup:` 在 `--- FAIL:` 之前、`=== NAME` 与下一个 `=== RUN` 哨兵）原块 `rc=0` 输出 `RUN_EXTRA_DIFF_GATE_OK`；9 个反样本全部 `rc=1` 在预期守卫拒绝；隔离 `-count=10` 块真实执行 `top_pass=10 top_fail=0`（确认列首 `--- PASS:` 为 10 而非 `10*n`）。对完整「B25 → B07 → 重跑一次 → B24/D6」链做控制流测试（只对 `go` 二进制的隔离与重跑腿打桩）证明：持久失败在隔离 10/10 处被拦、重跑后仍不一致在 B24 与 D6 双双被拦——真实执行下没有任何分支能把真实回归变绿。
  - 未触发项如实记录：真实全量 `pkg/run` 未发生 TempDir 清理 flake 或两条 timing-flake 复测路径，故条件分支通过上述合成/打桩腿验证，B07 隔离块本身真实跑过 10/10。评审全部临时 clone、`STATE_DIR`、14 个 `fb-gotmp-478.*`、17 个 `fb-home-478.*` 与日志已清理；主 checkout 未动。
- **advisor 注记**：本节仅追加评审记录散文，不改动任何 `EDIT` 或 `bash` 块；追加后 `EXEC_DIGEST` 保持 `8a00ca559334369f4470c9cfdf16174e194b8bd9c1397f929138296776bb7087` 不变。478 已具备执行条件，按 owner 顺序排在 573 与 476 之后串行执行（执行时 `BASE` 与 `done-scope` 字面 `BASE` 用开工 `START_BASE`，不用默认旧 SHA——计划内已要求校验祖先与精确 diff）。

## Implementation Status

- **Verdict**: **APPROVE**（执行 **0 修订轮**；独立冷读门禁：1 个完整独立轮次 `VERDICT: APPROVE`、`FINDINGS: none`）。
- **Worktree / branch**: `.worktrees/478-tool-registration-errors-surface` / `478-tool-registration-errors-surface`（合并与复核完成后均已删除；未 push）。
- **BASE / commits**: `START_HEAD`（`$STATE_DIR/base`）= `2be6d7c0db1226537f21f7fd8b8f8cfd22f92536`，**2 笔提交**按序为：
  1. Commit 1 **`9939dbb6ac596beb6e9751bd04a4dff9c8aaca27`**（`fix(tool): propagate inner tool registration errors to callers`，3 个 `pkg/tool` 文件 `registry.go`/`session_tools.go`/`registry_test.go`）
  2. Commit 2 **`72ee4016884b2bf79e0e4f43104d917aac544477`**（`fix(run): propagate outer registration errors in loadLocked`，仅 `pkg/run/runner.go`）
  合计 4 文件 `+83/−23`（22 处 `_ =` 吞错 → 16 内层传播（9 `if err :=` + 1 `return st.Register` + 6 `if err :=`）+ 6 外层 `if err :=` + 1 行测试 `"errors"` stdlib import + 新测试与 `refusingToolAdder`）。
- **Merge close-out**: 2026-12-30 在主检出 `dev` 执行 `git merge --ff-only 478-tool-registration-errors-surface`（`2be6d7c0` → **`72ee4016`**），随后 `git worktree remove --force`、`git branch -d` 与 `git worktree prune`；未 push，`plans/` 保持未提交。
- **投递与块级一致性证明**：
  - 两段全文内联投递；advisor 对两段实际收到的拼接文本重跑 `parse_plan`，证实**全部 9 个 `EDIT` 块与 36 个 `bash` 块与磁盘批准计划 100% 逐字节一致**（`EXEC_DIGEST` `8a00ca559334369f4470c9cfdf16174e194b8bd9c1397f929138296776bb7087`；Part 1 唯一差异是 Step 0(d) 散文两行 Markdown 软换行并成一行，不在任何围栏块内，且执行器全程从只读权威计划文件提取块文本）。
  - 执行器所有 36 个 bash 块原样运行（仅 Final scope 块按要求把第 1 行占位替换为字面 `2be6d7c0...`），全程显式 `cd` 到分配 worktree 并核对 `pwd -P`，`GOPROXY=off`、未动 `GOSUMDB`。
- **advisor 独立复核（全部亲跑/亲自计算，非信报告自证）**：
  1. **双提交边界块级逐字节回放**：从 `BASE` blob 顺序应用 `s1`+`s2`+`s3`（7 块）所得 4 文件内容与 Commit 1 提交的 blob **逐字节相等**（且 `runner.go` 在 Commit 1 与 `BASE` 逐字节相同、未提前改动）；再应用 `s4`（2 块）后与 HEAD 提交的 4 个文件**逐字节相等**（`COMMIT_BOUNDARY_BLOCK_BYTE_IDENTITY_OK`）。`git rev-list` 区间计数恰 2、每提交 diff 文件集分别精确为 3 个 `pkg/tool` 与单 `runner.go`；两提交均过 `check-commit-message.sh`、`Signed-off-by: wubin1989 <328454505@qq.com>` 各 1、`Executed-by: qoqo/Kimi-K3.2-Flash@max` 各 1、`kmodel` 0，最终 `git status --porcelain` 完全为空。
  2. **不依赖已删 `$STATE_DIR` 的 Done 判据亲跑**：执行器按计划最后一步正确执行了 `STATE_DIR_CLEANUP_OK`（清理后不能盲目重跑依赖 `.pre` 的块，否则 `cat` 缺文件）。advisor 亲跑不依赖 `$STATE_DIR` 的原块 **D1**（`DONE1_OK inner_swallow=0 outer_swallow=0 inner_propagated=16 outer_propagated=6 total_propagated=22`）与 **D5**（`DONE5_OK top_pass=1 top_fail=0 gofmt_clean=1 vet_ok=1`）均 exit 0；并**直接从 `BASE` git blob 与 worktree 文件**独立重算 D2/D3/D4 全部等价判据（归一化 `sed` 序列 `23/12/6` 逐行相等、`grep '^func '` 签名序列相等、3 生产 import 块不变、`registry_test.go` 仅 `"errors"` 与 2 个新函数、`slog.Warn` 零 diff 行、2 行 MCP `r.tools.Register` 逐行相等、`pkg/architecture`/`plans/`/`third_party/silk` 零 diff）全部通过。另将 Final scope 块原样（仅字面 `BASE` 替换）在干净提交树上重跑 → `SCOPE_AND_COMMITS_OK commits=2` exit 0。计划 D4 原块逻辑用 advisor 从 `BASE` 计算的 `.pre` 快照放入 advisor 自有临时目录运行也通过 `DONE4_OK`。
  3. **四组互补生产/绕过变异（临时 detached worktree `.worktrees/review-478-mut`，每组间 `git checkout` 恢复、最终干净并清理，临时目录已删）**：
     - **Mut A（行为测试承重面）**：仅把内层 `registry.go` 与 `session_tools.go` 恢复到 `BASE` 吞错版本（保留新测试与外层 `runner.go`）→ 新测试 `go test` 真实 `rc=1`，精确失败文案 `RegisterDefaultTools err = <nil>, want agent refused the tool` 恰 1 次，`build failed` 0——证明内层错误传播是让行为测试转绿的直接原因。
     - **Mut B（单站内层漏改：单测覆盖边界 vs D1 互补）**：只把 `t7` 一处改回 `_ = st.Register(a, t7)` → 新单测 `go_rc=0`（`refusingToolAdder` 对每个 `AddTool` 都拒，后续被传播的 `tRetrieve` 仍把 `want` 返回出来——实测印证计划诚实披露的单测试覆盖边界），但 **D1 原块逻辑 `script_rc=1` 精确报 `FAIL D1: registry _ = st.Register`** 拦下！
     - **Mut C（顺序篡改：D4 独立承重）**：交换 `t7` 与 `tRetrieve` 两个 `if err :=` 块顺序（正向计数不变）→ **D1 `script_rc=0` 仍绿**，而 **D4 `script_rc=1` 精确报 `FAIL D4: registry call order/content changed`** 拦下——提示缓存调用顺序由 D4 独立钉住。
     - **Mut D（外层单站漏改：D1 独立承重）**：只把 `runner.go` 外层 `RegisterSkillTool` 一处改回 `_ =` → **D1 `script_rc=1` 精确报 `FAIL D1: runner _ = Register`** 拦下——外层无注入单测的 6 站由 D1 机械计数与防绕过断言可靠兜底。
  4. **基线 / 红态 / 全量 SAME-SET（执行器实跑，与冷读评审独立实测一致）**：
     - Step 0 全在 `s1` 前严格串行完成：`run.base` `RUN_BASE_RECORDED fails=5 top_fail=5 rc=1` 且 `STEP0_RUN_BASE_CLEAN_OK`（0 `build failed`，5 条失败全在 `orchestration_llm_test.go`：`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`）；`tool.base` `TOOL_BASE_RECORDED fails=0 rc=0`；`STEP0_BASELINES_OK arch_rc=0 tui_top_pass=2`。
     - `s1` 红 `STEP1_RED_CONFIRMED top_pass=0 top_fail=1`（精确 `<nil>` vs `agent refused the tool`，`bf=0`）；`s2` `STEP2_OK top_pass=4`；`s3` `STEP3_OK top_pass=6 run_boundary_pass=1`；`s4` `STEP4_OK top_pass=2`。
     - Step 5 首轮即过：`GOFMT_VET_OK`、`TOOL_FULL_OK top_fail=0 rc=0`、`RUN_SAME_SET_OK base_rc=1 after_rc=1 baseline_fails=5`（5 个环境失败名与基线完全相同，首轮 `diff` 空——条件 flake 重试块按规则完全跳过未跑）、`STEP5_ARCH_TUI_OK arch_ok=1 tui_top_pass=2`。冷读评审在批准阶段已独立验证该条件块 1 正样本 + 9 反样本和全链防假绿，本轮未触发属正常。
  5. **合入后 `dev` 主树 smoke**：全量 `go test -tags fts5 ./pkg/tool` `ok`（35.397s）、全量 `./pkg/architecture` `ok`（2.890s）、外层 `loadLocked` 焦点 `TestMCPStartupCancellationIsBoundedAndReleasesChildren`+`TestSetPrimaryModelRollsBackOnLoadFailure` `ok`（0.985s）；主树 `plans/` 外 `git status --porcelain` 为空。执行器留下的 14 个 `fb-gotmp-478.*`、17 个 `fb-home-478.*` 与 16 个临时日志已由 advisor 全部清理（0 残留，`fb-478-state-*` 原本就 0 残留）。
- **执行器 NOTES / Maintenance 披露（交 owner 知悉）**：
  - **覆盖边界如实**：新测试直接证明 `RegisterDefaultTools` 在首个 `ToolAdder.AddTool` 拒绝时原样返回错误；其余 15 个内层站与 6 个外层站由 D1（`_ =`/裸调用归零 + `9/1/6/6` 正向计数）与 D3/D4（签名、生产 import、归一化调用顺序序列 `diff` 为空）+ 全量 `pkg/tool` 绿 + 全量 `pkg/run` SAME-SET 保证（advisor 的 Mut B/C/D 已实证各道门互补承重、无假绿重叠）。外层 `loadLocked` 6 处注入测试刻意不加 `Runner` 测试字段/工厂 seam（STOP 10 禁止）。
  - **未发布前失败走既有回滚**：外层 6 条新 `return err` 发生在局部 `a` 发布到 `r.main`（仅 `pendingMCP == nil` 时同步发布，否则由 MCP settle 发布）之前，走 `loadWithIntentLocked` 既有回滚 / `unhealthy` / `runtimeUncertainError` 路径；`addModelSetupHint` 不会把工具注册错误伪装成模型配置引导。内置工具重名（`ToolAlreadyExistsError`）今后会让 load 明确失败而非静默丢工具。
  - **刻意保留的 best-effort 与隔离语义未动**：`"skill discovery incomplete"` 与 `"skill refresh"` 两处 `slog.Warn`、MCP `r.tools.Register` 两处单工具跳过/隔离分支、`run_control.go`（归 479）均零改动（D2 钉住）。新工具今后应**追加在数组末尾**并 `if err := st.Register(...)` 上抛，避免插入中间使提示缓存前缀重新计费。生产 import 零变化，`tool` fan-out 预算 9 不变；`"errors"` 只在测试 stdlib 组。
  - 与 479 的语义分界保持清晰：478 修「失败让会话进入不可见坏状态、必须向上传播」；479 处理「状态写失败需留痕/部分拒绝是机制正常工作」，按 owner 顺序在 478 之后执行。




