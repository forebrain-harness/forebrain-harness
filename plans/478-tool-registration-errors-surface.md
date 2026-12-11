# Plan 478: 工具注册失败被静默吞掉——agent 带着残缺的工具表照常上线

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/run/runner.go
> pkg/tool/registry.go pkg/tool/session_tools.go pkg/tool/registry_test.go` 成功后，跑
> `git diff --stat 10a49b81 -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c '_ = st.Register(a, ' pkg/tool/registry.go pkg/tool/session_tools.go   # 期望 registry.go:10, session_tools.go:6
> grep -c '^	_ = Register\|^	_ = tool.Register\|^		_ = RegisterSkillPublishTool' pkg/run/runner.go  # 期望 5
> ```

## Status

- **Priority**: P1（失败后果是「会话照常开始，但模型手里没有 `read_file`/`write_file`/`shell`」——
  用户看到的是一个不会用工具的 agent，而不是一条错误）
- **Effort**: S（全部是把 `_ =` 换成 `if err != nil { return err }`，照抄同一批函数里已有的写法：
  `RegisterDefaultTools` 内部 11 处、`registerProductTools` 1 处、`session_tools.go` 6 处）
- **Risk**: LOW（不改任何签名、不改注册顺序、不新增工具；`add()` 的失败条件在生产里今天不发生，
  所以所有现有测试的行为不变——见「为什么不会让今天能跑的 load 开始失败」）
- **Depends on**: 无。与 plan 480（`pkg/turn` 的 cron fire）、plan 482（`pkg/run` 的工具循环上限）
  都碰 `pkg/run`，但**不同文件**（482 碰 `orchestration_llm.go`/`pkg/agent`，480 碰 `pkg/turn`），可并行。
- **Category**: correctness / 可观测性（run + tool）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

`Runner.loadLocked` 是主 agent 的装配点。它构造 `*agent.Agent`、拼系统提示、然后把工具挂上去。
挂载这一步的**五处**返回值被 `_ =` 丢掉（`pkg/run/runner.go`）：

```go
	if err := llm.Configure(tokenEstimateOptions(r.Home, r.Config())); err != nil {   // :1329
		return err                                                                  // :1330  ← 上一行就传播错误
	}
	_ = tool.RegisterDefaultTools(a, r.tools, rt)      // :1332
	_ = RegisterSkillTool(a, r.tools)                  // :1333
	_ = RegisterCaptureTool(a, r.tools, r)             // :1334
	_ = RegisterSubagentTool(a, r.subagentFactory())   // :1335
	…
	if r.ProjectType() != state.ProjectTypeBatch {                                   // :1394
		_ = RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled)            // :1395
	}
```

`:1329-1331` 就在正上方，是同一个函数里**已经存在的正确写法**：装配失败就 `return err`。
这五行偏离了它。

后果不是「少一个工具」这么轻。`tool.RegisterDefaultTools`（`pkg/tool/registry.go:97`）
在任何**一个** `New*Tool` 构造失败时立即 `return err`，而此时一个工具都还没挂上：

```go
	t1, err := NewFileReadTool(st)     // :125
	if err != nil {
		return err                     // :127
	}
```

`New*Tool` 的错误来自 `llm.NewTool`（`pkg/llm/tool.go:222`）的 JSON Schema 反射——
一个将来加进输入结构体的、`invopop/jsonschema` 反射不了的字段类型就会触发。
今天这条路的结果是：`loadLocked` 返回 `nil` → `r.mainCfg = cfg`（`:1398`）→ `r.main = a`（`:1401`）
→ `slog.Info("agent load", …)`（`:1403`）→ **会话正常开始，工具表是空的**，
模型每一次调用都只能回答「我没有这个工具」。日志里一个 error 都没有。

第二层问题：即使 `loadLocked` 开始检查 `RegisterDefaultTools` 的返回值，
`RegisterDefaultTools` **自己**也吞掉了 16 处 `st.Register` 的错误
（`registry.go:201-215`、`registry.go:435`、`session_tools.go:36/79/81/84/86/110`）：

```go
	for _, t := range []*llm.Tool{t1, t2, t3} {
		_ = st.Register(a, t)          // :201  read_file / write_file / edit_file
	}
	_ = st.Register(a, t7)             // :203  shell
	_ = st.Register(a, tRetrieve)      // :204
	_ = st.Register(a, tProcess)       // :205
	_ = st.Register(a, t16)            // :206  web_fetch
	_ = st.Register(a, t17)            // :207  web_search
```

`st.Register` → `add(a, t, s)`（`registry.go:290-307`），失败条件有三类，全是真错误：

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
	return a.AddTool(t)      // :306
}
```

其中 `a.AddTool` 是 `agent.Agent.AddTool`（`pkg/agent/agent.go:127-134`），
重名时返回 `&ToolAlreadyExistsError{Name: …}`。
**只修 runner 那一层是不够的**：`shell` 没挂上时 `RegisterDefaultTools` 今天返回 `nil`，
外层新增的检查永远不会为它触发。所以两层一起修。

## Current state（已逐行核对）

### 第一层：`pkg/run/runner.go`

所在函数（`:900`）：

```go
func (r *Runner) loadLocked(candidate *appcfg.AgentLLMProviderConfig, sessionOpen bool) error {
```

函数开头有 `errRunnerClosed`（`:898`）的关闭拒绝，说明**这个函数本来就是一条会返回错误的装配路径**，
不是 best-effort 的旁路。

发布点（`:1397-1403`）——`a` 是局部变量，只有走到这里才对外可见：

```go
	a.SetTracer(pickUserTracer(r.userTracer))
	r.mainCfg = cfg
	if pendingMCP == nil {
		// The segment was reused (or is empty), so this Load is complete.
		r.main = a
	}
	slog.Info("agent load", "skills", nSkill, "mcp_generation", mcpGenerationID(mcpSegmentFingerprint(r.MCPServers, r.mcpProjectDir())), "mcp_pending", pendingMCP != nil)
```

调用方（`pkg/run/config.go:2279-2297`）已经完整处理了 load 失败——**回滚 + 标记不健康**，
所以从 `loadLocked` 返回错误是有既定语义的，不是新增行为：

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

另外两个调用点 `config.go:2308` / `:2310`（`rebuildPreviousRuntimeLocked`）直接把错误上抛；
测试调用点 `pkg/run/runner_test.go:1492` 断言 `err == nil` 之外的情况——都已检查返回值。

### 第二层：`pkg/tool/registry.go` 与 `pkg/tool/session_tools.go`

`RegisterDefaultTools`（`:97-218`）里 11 处 `if err != nil { return err }`（构造函数）
夹着 9 处 `_ = st.Register(a, …)`。收尾是：

```go
	if tPresent != nil {
		_ = st.Register(a, tPresent)   // :215
	}
	return registerSessionAndMemoryTools(a, st, rt)   // :217
```

`registerProductTools`（`:421-437`）末尾：

```go
	registerToolMeta(st, t1, "Use when blocked on a decision only the user can make: asks structured questions via the action queue", "session", event.ToolMeta{ReadOnly: true})
	_ = st.Register(a, t1)             // :435
	return nil                         // :436
```

`registerSessionAndMemoryTools`（`session_tools.go:24-114`）6 处：

```go
		registerToolMeta(st, cb, contextBudgetMeta, "session", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true})
		_ = st.Register(a, cb)         // :36
		stateRoot := rt.StateRoot()
		if strings.TrimSpace(stateRoot) == "" {
			return registerProductTools(a, st, rt)   // :39
		}
		…
		_ = st.Register(a, t1)         // :79   session_todo
		if t3 != nil {
			_ = st.Register(a, t3)     // :81   enter_plan_mode
		}
		if t3b != nil {
			_ = st.Register(a, t3b)    // :84   exit_plan_mode
		}
		_ = st.Register(a, t12)        // :86   intermediate
		…
		for _, t := range tools {      // :106  memories_*
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			_ = st.Register(a, t)      // :110
		}
```

### 为什么不会让今天能跑的 load 开始失败

`add()` 的三类失败在生产里今天都不发生：

1. `a == nil` / `t == nil`：`RegisterDefaultTools` 开头已 `if a == nil || st == nil { return nil }`（`:98`），
   `t` 全部来自刚刚 `err` 检查过的构造函数。
2. **重名**：MCP 工具的名字是 `mcp__<server>__<tool>`（见 `pkg/safety/engine.go:363-373`、
   `pkg/safety/runtime.go:816`、`pkg/turn/mcp_format.go:267`），带命名空间前缀，
   不可能与 `read_file`/`shell`/`skill`/`capture`/`subagent_run`/`skill_publish` 撞上。
   而且 MCP 段在 `runner.go:1381` 才启动，晚于 `:1332-1335`。
3. **名字不匹配 `providerToolNamePattern`**：全是源码里的字面量。

所以这一改动在行为上是**纯增量**：把一条今天不可达、但一旦可达就会静默的错误路径接通。

### 明确不改的东西

- `runner.go:1348` `slog.Warn("skill discovery incomplete", "err", skillErr)` 与
  `:1389` `slog.Warn("skill refresh", "err", err)`——这两处是**刻意的 best-effort**：
  技能目录少一个条目不该让会话起不来。它们不在本计划范围内，**不要**顺手改成 `return err`。
- `pkg/gateway/run_control.go:250-256` 的 `_ = s.RunRT.SetStatus(ctx, runID, status)`——
  那里的注释写明「a refusal is the mechanism working, not an error to report」，
  属于 plan 479 的范围，且语义相反。不要碰。
- 任何 `Register*` 函数的签名、注册顺序、`registerToolMeta` 的调用位置。
  **注册顺序是提示缓存的字节可见部分**：工具数组的形状/顺序变了就会重新计费整段前缀。
  本计划只把 `_ =` 换成错误检查，一行位置都不动。
- 不新增 helper 函数。这两个文件里已经有 18 处一模一样的
  `if err != nil { return err }`（registry.go 12 + session_tools.go 6），照抄它就是本仓库的风格；
  引入 `registerAll(a, st, tools...)` 反而会让「顺序不变」这件事变得需要额外论证。

## Approach

两步，从内到外：

- **Part B（先做）**：把 `pkg/tool` 里 16 处 `_ = st.Register(a, x)` 改成
  `if err := st.Register(a, x); err != nil { return err }`。
  三个函数（`RegisterDefaultTools`、`registerProductTools`、`registerSessionAndMemoryTools`）
  都已经返回 `error`，**不需要改任何签名**。
- **Part A（后做）**：把 `pkg/run/runner.go` 的五处 `_ = Register…` 改成错误检查并 `return err`，
  照抄同函数 `:1329-1331` 的 `llm.Configure` 写法。

先做 Part B 的原因：Part A 的检查只有在 Part B 落地后才对默认工具家族生效；
反过来 Part B 独立成立（它的调用方本来就检查返回值）。

## Files to change

| 文件 | 改动 | 说明 |
|---|---|---|
| `pkg/tool/registry.go` | 10 处 `_ = st.Register` → 错误检查（`:201`、`:203-207`、`:209`、`:212`、`:215`、`:435`） | `RegisterDefaultTools` 与 `registerProductTools`，均已返回 `error` |
| `pkg/tool/session_tools.go` | 6 处 `_ = st.Register` → 错误检查（`:36`、`:79`、`:81`、`:84`、`:86`、`:110`） | `registerSessionAndMemoryTools`，已返回 `error` |
| `pkg/run/runner.go` | 5 处 `_ = Register…` → 错误检查（`:1332-1335`、`:1395`） | `loadLocked`，已返回 `error` |
| `pkg/tool/registry_test.go` | 新增 `refusingToolAdder` 与 `TestRegisterDefaultToolsReportsAnAgentThatRefusesATool` | 红→绿测试 |

**不在范围内**（看着相关但不要动）：`pkg/run/skills.go`、`pkg/run/capture.go`、`pkg/run/subagent.go`
里 `Register*` 函数**自身**的实现（它们已经正确返回错误）；`pkg/agent/agent.go`；
`pkg/llm/tool.go`；`runner.go:1348/:1389` 两处 `slog.Warn`。

## Verification

仓库统一门禁（每一步之后都跑对应的那一条；全绿收工前跑全套）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

# 格式
gofmt -l cmd pkg third_party plugins            # 期望：无输出

# 静态检查
CGO_ENABLED=1 go vet -tags fts5 ./...           # 期望：无输出

# Part B
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1

# Part A
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1

# 收工前
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway -count=1
```

`pkg/architecture` **永远不可能全绿**（基线 `10a49b81` 实跑就有两条既存 FAIL：
`TestImportsAreGroupedStdlibFirst`、`TestSQLiteStatementsUnchanged`），所以它不进「全绿」那一行，
判定标准是**没有新增失败**：

```bash
# 改动前先跑一次，把 FAIL 名单存下来
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
# 改动后再跑一次并 diff，必须无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

本计划**只在 `pkg/tool/registry_test.go` 的 import 块里加 stdlib `errors`**（Step 1），
生产文件一个 import 都不动；`scripts/package-graph.sh` 只读 `go list` 的 `.Imports` 并只数非测试文件，
包图不会变，所以**不需要**跑它（真要核，看的是 `pkg/architecture/testdata/graph.json`，
不是 `scripts/graph.json`——那个路径不存在）。

## Steps

### Step 1 — 写红测试（Part B）

在 `pkg/tool/registry_test.go` 末尾追加。基线的 import 块是
`context` / `strings` / `testing` / `agent` / `appcfg` / `llm` / `state`——**没有 `errors`**，
必须补上（加在 stdlib 那一组，按字母序放在 `"context"` 之后）。

```go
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

模仿的既有范例是 `TestLSPToolRegisteredOnlyWhenFrozenOn`（`registry_test.go:132-181`）：
同样 `NewState(t.TempDir())` + `RegisterDefaultTools(a, st, rt)` + `if err != nil { t.Fatalf }`。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool \
  -run TestRegisterDefaultToolsReportsAnAgentThatRefusesATool -count=1
```

期望**失败**，报 `RegisterDefaultTools err = <nil>, want agent refused the tool`。
如果它直接通过，说明内容锚已漂移（`_ = st.Register` 已被别人改过），**STOP**。

### Step 2 — `pkg/tool/registry.go`：`RegisterDefaultTools` 的 9 处

把 `:200-216` 这一段：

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

改成：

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

`registerProductTools`（`:435-436`）：

```go
	_ = st.Register(a, t1)
	return nil
```

改成：

```go
	return st.Register(a, t1)
```

**Verify**：`grep -c '_ = st.Register(a, ' pkg/tool/registry.go` 期望 `0`；
`gofmt -l pkg/tool` 无输出；`CGO_ENABLED=1 go build -tags fts5 ./pkg/tool` 成功。

### Step 3 — `pkg/tool/session_tools.go`：6 处

`:36`：

```go
		_ = st.Register(a, cb)
```
→
```go
		if err := st.Register(a, cb); err != nil {
			return err
		}
```

`:79-86`：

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
→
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

`:106-111` 的 memory 循环：

```go
		for _, t := range tools {
			if meta, ok := memoryMeta[t.Name()]; ok {
				registerToolMeta(st, t, meta.desc, "memory", meta.flags)
			}
			_ = st.Register(a, t)
		}
```
→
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

**Verify**：

```bash
grep -c '_ = st.Register(a, ' pkg/tool/session_tools.go   # 期望 0
gofmt -l pkg/tool                                          # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tool                 # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1
```

期望 `pkg/tool` **全绿**，且 Step 1 的新测试**由红转绿**。
`TestLSPToolRegistrationOrder`（`registry_test.go:183+`）与
`TestLSPToolRegisteredOnlyWhenFrozenOn` 是注册顺序的既有守卫，必须继续通过——
它们通过就说明本步没有动顺序。

### Step 4 — `pkg/run/runner.go`：5 处

`:1332-1335`：

```go
	_ = tool.RegisterDefaultTools(a, r.tools, rt)
	_ = RegisterSkillTool(a, r.tools)
	_ = RegisterCaptureTool(a, r.tools, r)
	_ = RegisterSubagentTool(a, r.subagentFactory())
```
→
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
	if err := RegisterSubagentTool(a, r.subagentFactory()); err != nil {
		return err
	}
```

`:1394-1396`：

```go
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled)
	}
```
→
```go
	if r.ProjectType() != state.ProjectTypeBatch {
		if err := RegisterSkillPublishTool(a, r.tools, svc, r.fullAccessEnabled); err != nil {
			return err
		}
	}
```

**不要**在 `:1348` 和 `:1389` 两处 `slog.Warn` 上做任何事。

**Verify**：

```bash
grep -c '	_ = Register\|	_ = tool.Register\|		_ = RegisterSkillPublishTool' pkg/run/runner.go   # 期望 0
grep -c 'slog.Warn("skill discovery incomplete"' pkg/run/runner.go    # 期望 1（仍在）
grep -c 'slog.Warn("skill refresh"' pkg/run/runner.go                 # 期望 1（仍在）
gofmt -l pkg/run                                                       # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run                              # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
```

`pkg/run` 全绿就说明：正常的 load 路径不受影响（`loadLocked` 仍返回 `nil`，
`r.main` 仍被发布），且 `runner_test.go:1492` 的关闭拒绝仍成立。

### Step 5 — 全套门禁

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

最后一条必须**无输出**（FAIL 名单与改动前逐行相同；基线上是
`TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条）。

`pkg/tui` 在范围内，因为 `pkg/tui/overlays_test.go:6198` 直接调用
`tool.RegisterDefaultTools`，是本改动的下游消费者。
`pkg/gateway` 在范围内，因为它是 `loadLocked` → `config.go` 失败路径的最终展示层。

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestRegisterDefaultToolsReportsAnAgentThatRefusesATool`（新） | `pkg/tool/registry_test.go` | 红→绿 | `RegisterDefaultTools` 在 `AddTool` 失败时返回**同一个**错误（`errors.Is`） |
| `TestLSPToolRegistrationOrder`（既有） | `pkg/tool/registry_test.go:183` | 回归守卫 | 工具数组顺序逐名相同 |
| `TestLSPToolRegisteredOnlyWhenFrozenOn`（既有） | `pkg/tool/registry_test.go:132` | 回归守卫 | 条件注册的门控不变 |
| `pkg/tool/session_tools_test.go:78/566/596`（既有） | — | 回归守卫 | 会话/记忆工具仍按项目类型出现 |
| `pkg/run/runner_test.go:1492`（既有） | — | 回归守卫 | 关闭的 Runner 仍拒绝新 load |

**关于 runner 那一层没有红→绿测试——这是诚实的验证边界，不要试图绕过它。**
`loadLocked` 内部用 `agent.New(mainLLM, name, desc)`（`runner.go:1273`）构造真实 agent，
`a` 是局部变量，测试无法把它换成会失败的 `ToolAdder`；
`r.tools` 是 `*tool.State`，同样不可替换。
要让 `:1332-1335`/`:1395` 真的返回错误，就得给 `Runner` 加一个只为测试存在的注入点，
那是本计划明确不做的事（见 STOP 条件）。

Step 1 的测试钉住的是**内层**契约；外层的正确性由两点保证，都可以机械检查：
（a）`loadLocked` 已经是一条会返回错误的路径（`:898` 的 `errRunnerClosed`、
`:1329-1331` 的 `llm.Configure`），（b）调用方 `config.go:2279-2290` 已经实现了回滚+标记不健康。
外层新增的五处检查因此是**接通**既有语义，不是发明新语义。

## Done criteria

```bash
# 1. 两层都不再吞注册错误
[ "$(grep -c '_ = st.Register(a, ' pkg/tool/registry.go pkg/tool/session_tools.go | awk -F: '{s+=$2} END{print s}')" = "0" ]
grep -c '	_ = Register\|	_ = tool.Register\|		_ = RegisterSkillPublishTool' pkg/run/runner.go   # 0

# 2. 两处刻意的 best-effort 警告没被动
grep -c 'slog.Warn("skill discovery incomplete"' pkg/run/runner.go   # 1
grep -c 'slog.Warn("skill refresh"' pkg/run/runner.go                # 1

# 3. 没有新增 helper、没有改签名
git diff 10a49b81 -- pkg/tool/registry.go pkg/tool/session_tools.go pkg/run/runner.go \
  | grep -E '^\+func ' | grep -v '_test.go'                          # 期望：无输出

# 4. 注册顺序没变（工具数组是提示缓存的字节可见部分）
git diff 10a49b81 -- pkg/tool/registry.go pkg/tool/session_tools.go \
  | grep -E '^[+-].*registerToolMeta'                                # 期望：无输出

# 5. 新测试存在且是红的→绿的
grep -c '^func TestRegisterDefaultToolsReportsAnAgentThatRefusesATool' pkg/tool/registry_test.go   # 1（不带 `^func` 会数到 doc 注释里的那一行 = 2）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool \
  -run TestRegisterDefaultToolsReportsAnAgentThatRefusesATool -count=1                        # PASS

# 6. 全套门禁
gofmt -l cmd pkg third_party plugins                                                          # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                                         # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tool ./pkg/run ./pkg/tui ./pkg/gateway -count=1   # ok
```

## STOP conditions

出现以下任一情况，**停下并报告**，不要自行发挥：

1. **需要给 `Runner` 加注入点才能测外层**——比如你想加一个 `r.toolAdderForTest` 字段、
   把 `agent.New` 换成可替换的工厂、或者为了测试把 `loadLocked` 拆成两半。不要加。
   本计划接受「外层只有 grep 级验证」这个边界。
2. **Step 1 的红测试直接就绿了**——说明 `_ = st.Register` 已被别人改掉，内容锚失效。
3. **`pkg/tool` 或 `pkg/run` 出现新的失败**，而且失败点看起来与注册顺序、工具数量、
   项目类型门控有关。这可能是注册顺序被无意改动了（提示缓存会因此重新计费整段前缀）。
   不要改测试去迁就，先 `git diff` 核对第 4 条 Done criterion。
4. **发现 MCP 工具名不是 `mcp__` 前缀命名空间**（与 `pkg/safety/engine.go:363-373` 矛盾）。
   那样 `:1395` 的 `skill_publish` 就可能与一个 MCP 工具重名，
   本改动会把今天静默降级的场景变成 load 失败——需要重新评估。
5. **`pkg/architecture` 的 FAIL 名单变长**（与 `/tmp/arch-before.txt` diff 非空），
   或 `pkg/architecture/testdata/graph.json` 出现 diff（说明你动了生产文件的 import——本计划不该动）。
6. **想把 `runner.go:1348`/`:1389` 的 `slog.Warn` 一并改成 `return err`**——不要。
   技能目录不完整和技能刷新失败是刻意的 best-effort，让会话起不来的代价远大于少一个技能。
7. **想顺手修 `pkg/gateway/run_control.go:250-256` 的 `_ = s.RunRT.SetStatus`**——不要，
   那是 plan 479 的范围，而且那里的丢弃是**有意的**（注释写明「a refusal is the mechanism
   working, not an error to report」），与本计划语义相反。

## Maintenance

- **将来新增一个默认工具时**：照 `RegisterDefaultTools` 现在的样子写——
  构造函数 `if err != nil { return err }`，`registerToolMeta`，然后
  `if err := st.Register(a, tX); err != nil { return err }`。
  新工具**追加在数组末尾**，不要插进中间：工具数组的形状和顺序是提示缓存前缀的一部分，
  插入会让每个已缓存的前缀重新计费。
- **本改动让 `loadLocked` 的失败面变宽了一点点**（多五条 `return err`）。
  任何在 `loadLocked` 之后新增装配步骤的人要记住：失败会走 `config.go:2279-2290` 的
  回滚路径——`agentChanged` 时标记 `primaryState.unhealthy` 并包成 `runtimeUncertainError`，
  否则 `rebuildPreviousRuntimeLocked(snap)`。新增的装配步骤如果放在 `r.main = a`（`:1401`）之后，
  就**不在**这个保护网里，得自己考虑部分装配的后果。
- **`add()` 的三类失败里，重名是最可能在将来真发生的一类**（有人给内置工具起了个和 MCP
  服务器同名的名字，或者把两个内置工具重命名到了一起）。它现在会表现为 load 失败 +
  `runtimeUncertainError`，而不是「某个工具神秘消失」。排查时先看错误里的
  `ToolAlreadyExistsError{Name: …}`。
- 与 plan 479（run 状态写入失败的日志）相邻但方向不同：479 处理的是
  「这个失败是机制在正常工作，只需要记下来」，本计划处理的是
  「这个失败让系统进入了一个用户看不见的坏状态，必须报出去」。
  两者不要互相套用结论。
