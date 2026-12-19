# Plan 536: MCP 清单只在 run 的既有表面视图中拼装一次，TUI 与 gateway 保留各自路径来源

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: planned-at 基线是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先跑
> `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 -- pkg/tui/chat_slash.go pkg/gateway/slash_handlers.go pkg/turn/mcp_format.go pkg/run/runner.go pkg/architecture/cache_test.go`
> 与 `git status --porcelain -- pkg/mcp/inventory.go pkg/tui/chat_slash.go pkg/tui/run_test.go pkg/gateway/slash_handlers.go pkg/gateway/slash_handlers_test.go pkg/turn/mcp_format.go pkg/run/runner.go pkg/run/runner_test.go`。
> 规划收尾时另一代理正在修改 `pkg/tui/chat_slash.go` 与 `pkg/tui/chat_slash_test.go`；
> 因此 status 非空本身不是 STOP，执行前必须先由 reviewer 与在途代理串行协调，且不得回滚
> 其改动。本计划的 TUI 新测试特意放到 `pkg/tui/run_test.go`，不改对方正在写的测试文件。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> cd "$(git rev-parse --show-toplevel)"
> export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
> grep -c '^func (s \*ChatSession) mcpInventorySource() turn.MCPInventorySource' pkg/tui/chat_slash.go                              # 期望 1
> grep -c '^func (s \*Server) mcpInventorySource(r \*run.Runner, cfg \*appcfg.Root) turn.MCPInventorySource' pkg/gateway/slash_handlers.go # 期望 1
> grep -c '^func runnerMCPRuntime(r \*run.Runner) \*turn.MCPRuntimeView' pkg/tui/chat_slash.go                                   # 期望 1
> grep -c '^func mcpRuntimeView(r \*run.Runner) \*turn.MCPRuntimeView' pkg/gateway/slash_handlers.go                              # 期望 1
> grep -c '^type MCPInventorySource struct' pkg/turn/mcp_format.go                                                                  # 期望 1
> grep -c '^type MCPRuntimeView struct' pkg/turn/mcp_format.go                                                                      # 期望 1
> grep -c 'next, err := mcp.DisabledForNextSession(r.WorkspaceRoot)' pkg/tui/chat_slash.go                                          # 期望 1
> grep -c 'next, err := mcp.DisabledForNextSession(r.WorkspaceRoot)' pkg/gateway/slash_handlers.go                                  # 期望 1
> grep -c 'LogsDir:       filepath.Join(s.home(), home.LogsDir)' pkg/tui/chat_slash.go                                              # 期望 1
> grep -c 'LogsDir:       process.LogsDirPath(s.Home)' pkg/gateway/slash_handlers.go                                                # 期望 1
> grep -c '^func ProjectMCPSource(projectRoot string) string' pkg/turn/mcp_format.go                                                # 期望 1
> grep -c '^func GlobalMCPSource(cfg \*appcfg.Root) string' pkg/turn/mcp_format.go                                                  # 期望 1
> grep -c '^type MCPStartup struct' pkg/run/runner.go                                                                               # 期望 1
> grep -c '^func (v \*MCPStartup) Snapshot() MCPSnapshot' pkg/run/runner.go                                                          # 期望 1
> grep -c 'runnerMethods = 48' pkg/architecture/cache_test.go                                                                       # 期望 1
> grep -c '^func (v \*MCPStartup) InventorySource' pkg/run/runner.go || true                                                        # 期望 0：目标方法尚不存在
> grep -Rns --include='*.go' -E 'type (InventorySource|RuntimeView) struct' pkg/mcp | wc -l                                         # 期望 0
> test ! -e pkg/mcp/inventory.go                                                                                                    # 必须成功：目标文件尚不存在
> ```
>
> 若目标方法或共享 DTO 已存在，先读实现与调用点；已经覆盖本计划就 STOP 报告重复，
> 不要加第二个共享入口。

## Status

- **Priority**: P3（技术债；目前没有复现用户可见错误，但同一个模型在两面维护）
- **Effort**: M（DTO 下沉、一个共享拼装方法、两个薄包装与字段级测试）
- **Risk**: LOW（纯重构；`turn` 用 alias 保持既有 API 与渲染调用不变）
- **Depends on**: none
- **Category**: tech-debt（2026-12-10 审计 F25 的 MCP 清单剩余半）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

TUI 与 gateway 当前各自从 `run.Runner` 收集同一批 MCP 事实、读同一份 next-session
disable store、构造同一个 `turn.MCPInventorySource`，连 `MCPRuntimeView` 的投影函数也
各有一份。新增一个字段时，维护者必须记得改两处；编译器不会提醒漏掉另一面。本计划把
共同拼装收进 `run.MCPStartup` 这个既有表面视图，同时保留 terminal/gateway 各自选择
config 与 logs path 的职责，让两面只能共享共享语义、不能共享面特有状态。

证据修正：规划时逐字段核对后，**两面当前都是同一组 11 个字段，未复现“字段集已经
漂移”**；差异是 runtime helper 的名字、TUI 的 config 回退和 logs path 表达式。本计划
按这个真实现状立项，不声称修复一个当前不存在的字段缺失。F25 的时长格式另一半已由
`cb136fa8` 收口，本计划不再立、不碰任何 duration 代码。

## Current state

### 两份完整拼装

`pkg/tui/chat_slash.go:153-175`：

```go
func (s *ChatSession) mcpInventorySource() turn.MCPInventorySource {
	r := s.sessionRunner()
	scope := r.MCPProjectStatus()
	src := turn.MCPInventorySource{
		Servers:       r.MCPServers,
		Disabled:      r.MCPDisabled,
		Runtime:       runnerMCPRuntime(r),
		Scope:         scope,
		Tools:         r.MCPStartup().PublishedTools(),
		ProjectSource: turn.ProjectMCPSource(scope.ProjectRoot),
		GlobalSource:  turn.GlobalMCPSource(mcpConfigFromChatSession(s)),
		LogsDir:       filepath.Join(s.home(), home.LogsDir),
	}
	next, err := mcp.DisabledForNextSession(r.WorkspaceRoot)
	src.DisabledNext = next
	if err != nil {
		src.DisableStoreError = err.Error()
	}
	if reg := r.MCPRegistry(); reg != nil {
		src.ResourceServers = reg.LiveResourceServers()
	}
	return src
}
```

`pkg/gateway/slash_handlers.go:179-200`：

```go
func (s *Server) mcpInventorySource(r *run.Runner, cfg *appcfg.Root) turn.MCPInventorySource {
	scope := r.MCPProjectStatus()
	src := turn.MCPInventorySource{
		Servers:       r.MCPServers,
		Disabled:      r.MCPDisabled,
		Runtime:       mcpRuntimeView(r),
		Scope:         scope,
		Tools:         r.MCPStartup().PublishedTools(),
		ProjectSource: turn.ProjectMCPSource(scope.ProjectRoot),
		GlobalSource:  turn.GlobalMCPSource(cfg),
		LogsDir:       process.LogsDirPath(s.Home),
	}
	next, err := mcp.DisabledForNextSession(r.WorkspaceRoot)
	src.DisabledNext = next
	if err != nil {
		src.DisableStoreError = err.Error()
	}
	if reg := r.MCPRegistry(); reg != nil {
		src.ResourceServers = reg.LiveResourceServers()
	}
	return src
}
```

### 字段级 diff：共享九项，面特有选择两项

| 字段 | TUI | gateway | 归属决定 |
|---|---|---|---|
| `Servers` | `r.MCPServers` | 相同 | 共享 helper 填 |
| `Disabled` | `r.MCPDisabled` | 相同 | 共享 helper 填 |
| `DisabledNext` | `mcp.DisabledForNextSession(r.WorkspaceRoot)` | 相同 | 共享 helper 填，包括空 workspace 的既有行为 |
| `DisableStoreError` | `err.Error()` | 相同 | 共享 helper 填；不得吞错或改文案 |
| `Runtime` | `runnerMCPRuntime(r)` | `mcpRuntimeView(r)` | 共享 helper 填；两个函数同构 |
| `Scope` | `r.MCPProjectStatus()` | 相同 | 共享 helper 填 |
| `Tools` | `r.MCPStartup().PublishedTools()` | 相同 | 共享 helper 填；继续不等待 startup |
| `ResourceServers` | 非 nil registry 时 `LiveResourceServers()` | 相同 | 共享 helper 填；nil registry 仍保持 nil map |
| `ProjectSource` | `turn.ProjectMCPSource(scope.ProjectRoot)` | 相同 | 共享 helper 经下沉后的 `mcp.ProjectMCPSource` 填 |
| `GlobalSource` | `turn.GlobalMCPSource(mcpConfigFromChatSession(s))` | `turn.GlobalMCPSource(cfg)` | **面选择 cfg，共享 helper 只解释 cfg** |
| `LogsDir` | `filepath.Join(s.home(), home.LogsDir)` | `process.LogsDirPath(s.Home)` | **面特有**；作为参数传入，不统一表达式 |

两个 runtime 投影在 `pkg/tui/chat_slash.go:1465-1478` 与
`pkg/gateway/slash_handlers.go:362-375` 都是：nil runner → nil；取
`r.MCPStartup().Snapshot()`；`len(snapshot.Servers)==0` → nil；否则复制 `Servers`、
`Generation`、`Pending`。全仓调用核对表明它们只被各自 `mcpInventorySource` 使用，可以
删除，不会影响其他面板。

### DTO 与分层约束

`pkg/turn/mcp_format.go:24-32` 定义 `MCPRuntimeView`，:230-249 定义上述 11 字段的
`MCPInventorySource`。`ProjectMCPSource` 与 `GlobalMCPSource` 的现有实现位于同文件
:641-655：前者取 `mcp.ProjectMCPPaths(projectRoot)` 的第一项，后者取
`cfg.SourceFiles[0]`，空输入都返回空字符串。

`pkg/run/runner.go:3355-3369` 已有 `MCPStartup`：

```go
// MCPStartup is one Runner's MCP startup as a surface sees it: what the current
// generation looks like, the barrier in front of its first request, and the skip
// an interactive surface may offer.
//
// It is a view rather than a set of Runner methods because the Runner's own
// surface is ratcheted (pkg/architecture: adding a method there is a decision
// about the type's shape, not a convenience), and none of this is the Runner's
// business — it is the MCP half of it.
type MCPStartup struct {
	runner *Runner
}

func (r *Runner) MCPStartup() *MCPStartup {
	return &MCPStartup{runner: r}
}
```

这不是任意选择：`pkg/architecture/cache_test.go:1003-1034` 的
`TestRunnerOnlyShrinks` 把 `Runner` 导出方法数封顶在 48，新增
`Runner.MCPInventorySource` 会违反 ratchet。`cache_test.go:658-660` 又明确 Layer 3 的
`session` / `turn` / `run` 之间零 import edge。因此不能采用看似最短的
`run → turn` 返回现有 DTO，也不能让 `turn → run` 接收 `*run.Runner`。

## Approach

### 选择：现有 `run.MCPStartup` 视图 + 下沉既有 DTO，不新增 Runner 方法

1. 新建 `pkg/mcp/inventory.go`，把 `MCPRuntimeView` 与 `MCPInventorySource` 的字段
   **逐一原样**移成 `mcp.RuntimeView` 与 `mcp.InventorySource`。这里只改变包与类型名，
   不改字段名、字段类型、JSON 行为或语义注释。
2. 把 `ProjectMCPSource`、`GlobalMCPSource` 的函数体移到同一文件，保持原行为。
   `pkg/mcp` 是 L2，可以依赖 L1 `config` 与 L0 `llm`；它不 import `run`、`turn`、
   `tui`、`gateway`，更不 import `agent`。
3. `pkg/turn/mcp_format.go` 保留兼容别名与薄委托：
   ```go
   type MCPRuntimeView = mcp.RuntimeView
   type MCPInventorySource = mcp.InventorySource

   func ProjectMCPSource(projectRoot string) string { return mcp.ProjectMCPSource(projectRoot) }
   func GlobalMCPSource(cfg *appcfg.Root) string { return mcp.GlobalMCPSource(cfg) }
   ```
   `BuildMCPInventory` 及其他既有调用方继续写 `turn.MCPInventorySource`，不需要批量改
   `mcp_write_api.go`、OAuth、TUI panel 或既有测试。
4. 在 `run.MCPStartup` 上新增唯一拼装方法：
   ```go
   func (v *MCPStartup) InventorySource(cfg *appcfg.Root, logsDir string) mcp.InventorySource {
       r := v.runner
       scope := r.MCPProjectStatus()
       snapshot := v.Snapshot()
       src := mcp.InventorySource{
           Servers:       r.MCPServers,
           Disabled:      r.MCPDisabled,
           Scope:         scope,
           Tools:         v.PublishedTools(),
           ProjectSource: mcp.ProjectMCPSource(scope.ProjectRoot),
           GlobalSource:  mcp.GlobalMCPSource(cfg),
           LogsDir:       logsDir,
       }
       if len(snapshot.Servers) > 0 {
           src.Runtime = &mcp.RuntimeView{Servers: snapshot.Servers, Generation: snapshot.Generation, Pending: snapshot.Pending}
       }
       next, err := mcp.DisabledForNextSession(r.WorkspaceRoot)
       src.DisabledNext = next
       if err != nil {
           src.DisableStoreError = err.Error()
       }
       if reg := r.MCPRegistry(); reg != nil {
           src.ResourceServers = reg.LiveResourceServers()
       }
       return src
   }
   ```
   这里刻意不新增 nil 防御分支：`MCPStartup()` 永远返回视图，两个 surface 的现有
   runner 非 nil 前提保持不变。
5. 两个 surface 的 `mcpInventorySource` 保留为薄包装，各自只调用一次：
   - TUI：`s.sessionRunner().MCPStartup().InventorySource(mcpConfigFromChatSession(s), filepath.Join(s.home(), home.LogsDir))`
   - gateway：`r.MCPStartup().InventorySource(cfg, process.LogsDirPath(s.Home))`
   然后删除 `runnerMCPRuntime` / `mcpRuntimeView`。保留包装是因为它们还拥有 runner 选择、
   TUI config 回退和 logs path，不再保留任何字段拼装。

### 非功能约束

- **Latency / resources**：每次清单仍只取一次 `Snapshot`、一次 `PublishedTools`、一次
  disable-store 读取；不新增 goroutine、进程、网络调用、定时器或缓存。
- **Robustness**：沿用现有 `Snapshot`、`PublishedTools`、`MCPProjectStatus`、
  `MCPRegistry` 的锁边界，不在持有 load lock 时调用 registry。不得把 `PublishedTools`
  换成会等待 startup 的 `LoadedTools`。
- **Compatibility**：`turn` alias 保持现有 struct literal 与 `BuildMCPInventory` 调用
  编译；渲染结果与面特有 logs/global path 必须逐字不变。
- **Scope**：不重做 `pkg/gateway/mcp_write_api.go` 的预览 DTO，不统一其它 MCP 视图；
  它们不是这两个完整 inventory 拼装的第三份副本。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/mcp/inventory.go`（新建） | 承接现有 runtime/inventory DTO 与 project/global source helper |
| `pkg/turn/mcp_format.go` | 两个类型改 alias，两个 path helper 改薄委托；builder 不动 |
| `pkg/run/runner.go` | 在既有 `MCPStartup` 上实现唯一 `InventorySource` 拼装 |
| `pkg/run/runner_test.go` | 字段完整、live snapshot、disable-store error 三组直接测试 |
| `pkg/tui/chat_slash.go` | 包装只传 TUI config 与 logs path；删除本地 runtime 投影 |
| `pkg/tui/run_test.go` | 固定 TUI config 回退及 `filepath.Join(s.home(), home.LogsDir)` 行为 |
| `pkg/gateway/slash_handlers.go` | 包装只传 gateway cfg 与 logs path；删除本地 runtime 投影及不再使用的 `mcp` import |
| `pkg/gateway/slash_handlers_test.go` | 固定 gateway `process.LogsDirPath(s.Home)` 与传入 cfg 的行为 |

**不改**：`pkg/turn/mcp_format_test.go` 的既有断言、`pkg/gateway/mcp_write_api.go`、
`pkg/gateway/mcp_oauth_api.go`、`pkg/tui/chat_session_test.go`、另一代理在写的
`pkg/tui/chat_slash_test.go`、时长格式代码、`pkg/architecture/cache_test.go` 的
48 方法硬墙、任何 schema/config 文件。

## Verification

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp ./pkg/turn ./pkg/run ./pkg/tui ./pkg/gateway -count=1

# Step 1 已在改动前写入固定 scratch 文件；这里只比较名单，不要求既存红消失。
test -f /tmp/forebrain-536-architecture-before.txt
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL:' | sort > /tmp/forebrain-536-architecture-after.txt
diff -u /tmp/forebrain-536-architecture-before.txt /tmp/forebrain-536-architecture-after.txt # 必须无输出
```

写计划登记的 `pkg/architecture` 预存 FAIL 为 4 个；执行以开工时保存的实际名单为准，
判据始终是**无新增 FAIL**，不是全绿。这个改动虽然调整了文件内 import，但没有改变任何
包级依赖集合，因此不重跑 `scripts/package-graph.sh`。若执行时发现确实新增/删除包级
依赖，STOP，先评审 graph 变化，不得悄悄重生成。

## Steps

### Step 1 — 保存架构基线，先写两个面特有行为的 characterization tests

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export BASE="$(git rev-parse HEAD)"
test -n "$BASE"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 \
  | grep -E '^\s*--- FAIL:' | sort > /tmp/forebrain-536-architecture-before.txt
cat /tmp/forebrain-536-architecture-before.txt
```

在改生产代码之前，新增：

- `pkg/tui/run_test.go` 的
  `TestMCPInventorySourceKeepsTerminalConfigAndLogsDir`：放在既有
  `goldenStatusPanel`（`pkg/tui/run_test.go:5582-5617`）附近的 MCP 测试区；session 夹具
  参照 `TestHandleMCPSlashRendersInventory`
  （`pkg/tui/chat_session_test.go:2106-2130`），但不要修改那个文件。cfg 带一个可辨识的
  `SourceFiles` 路径；断言 source 的 `GlobalSource`、runner 的 Servers、以及
  `LogsDir == filepath.Join(s.home(), homepkg.LogsDir)`。`run_test.go` 已有
  `filepath` / `appcfg` / `runpkg` import，只需补 `homepkg`；不要改另一代理在写的
  `chat_slash_test.go`。
- `pkg/gateway/slash_handlers_test.go` 的
  `TestMCPInventorySourceKeepsGatewayConfigAndLogsDir`：参照
  `TestHandleMCPSlashSummary`（:108-141），直接调用现有
  `s.mcpInventorySource(r, cfg)`；断言 `GlobalSource == cfg.SourceFiles[0]`、Servers 来自
  该 runner、`LogsDir == process.LogsDirPath(s.Home)`。

**Verify**: 两个新测试在**重构前**通过，证明预期来自现状而非新实现：

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/gateway -count=1 \
  -run 'TestMCPInventorySourceKeepsTerminalConfigAndLogsDir|TestMCPInventorySourceKeepsGatewayConfigAndLogsDir'
```

同时确认 `/tmp/forebrain-536-architecture-before.txt` 的 `cat` 输出已记录（空名单也允许）；
后续固定路径 before/after diff 判新增 FAIL，不依赖任何 shell 变量。

### Step 2 — 下沉 DTO 与 source path helper，`turn` 保留 alias

按 Approach 新建 `pkg/mcp/inventory.go` 并修改 `pkg/turn/mcp_format.go`。移动注释时把
类型名改为新名字，不复制出两份字段定义。`BuildMCPInventory`、`buildMCPServerEntry`、
`StatusSource` 等函数签名保持写 `MCPInventorySource`，alias 会解析到新类型。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l pkg/mcp/inventory.go pkg/turn/mcp_format.go       # 期望空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/mcp -count=1
```

期望全 PASS；既有 `mcp_format_test.go` 不需要机械改名，正说明 alias 兼容成立。

### Step 3 — 在 `MCPStartup` 实现共享拼装并直接测试全部字段

在 `pkg/run/runner.go` 的 `MCPStartup.Snapshot` 附近添加 `InventorySource`。函数体以
现有两份 surface 的并集为准，正确函数名是 `mcp.DisabledForNextSession`。不得增加
`Runner` 导出方法，不得 import `turn`。

在 `pkg/run/runner_test.go` 新增：

1. `TestMCPStartupInventorySourceAssemblesRunnerFacts`
   - 构造带 `WorkspaceRoot`、running/disabled server、`MCPDiagnostics` 的 Runner；
   - 用现有 `mcp.SetServerDisabled` 标记 running server，断言 `DisabledNext` 对它 true、
     对未标记项 false；
   - cfg 带 `SourceFiles`，传入独立 logsDir；逐项断言 Servers、Disabled、Scope、
     ProjectSource、GlobalSource、LogsDir；空 startup 下 Runtime 为 nil，PublishedTools
     为空，nil registry 时 ResourceServers 保持 nil。
2. `TestMCPStartupInventorySourceUsesLiveSnapshotWithoutWaiting`
   - 复用 `mcpLoadTestRunner`（`pkg/run/runner_test.go:725-733`）、
     `fakeAgentForMCPReplay`（:484-491）与 registry `Apply` 范式（:519-525）；
   - 播种一个 connected record、`mcpSeg.generation`，并给 fake agent 注册一个
     `mcp__docs__search` 工具；调用后断言 Runtime 的 Servers/Generation/Pending，Tools 含
     该工具，ResourceServers 与 registry 的 live view 一致；
   - 不启动真实 MCP 进程，不新增 `time.After` 或 sleep；本测试只读已播种快照。
3. `TestMCPStartupInventorySourceReportsDisableStoreError`
   - 在 temp workspace 的 `state/mcp/disabled.json` 写 malformed JSON；
   - 断言 `DisableStoreError` 非空且包含该路径，`DisabledNext` 对 server 返回 false；
   - 其它 runner 字段仍完整，不把错误替换成空 store 后假装成功。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l pkg/run/runner.go pkg/run/runner_test.go          # 期望空
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 \
  -run 'TestMCPStartupInventorySourceAssemblesRunnerFacts|TestMCPStartupInventorySourceUsesLiveSnapshotWithoutWaiting|TestMCPStartupInventorySourceReportsDisableStoreError' -v
```

期望三个 PASS，且没有真实 MCP 子进程。若必须新增 Runner 方法或增加等待才能测试，
STOP；这说明实现偏离了现有 view 设计。

### Step 4 — 两个 surface 改成一次调用，删除重复 runtime 投影

将两个 `mcpInventorySource` 改成 Approach 的一行返回。保留函数签名，因此
`statusSource`、`HandleMCPSlash`、TUI panel 和 gateway MCP write preview 的调用点全部不动。
删除仅被它们使用的 `runnerMCPRuntime` / `mcpRuntimeView`。

手动清理 import：gateway 文件里唯一 `mcp.` 是即将移走的
`DisabledForNextSession`，所以删除 `pkg/mcp` import；`process` 仍有其它使用，保留。
TUI 文件还有多处 `mcp.`、`filepath.`、`home.` 使用，不机械删除。不要对未改代码做
gofmt 以外的重排。

**Verify**:

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
grep -c '^func runnerMCPRuntime' pkg/tui/chat_slash.go || true       # 期望 0
grep -c '^func mcpRuntimeView' pkg/gateway/slash_handlers.go || true # 期望 0
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui ./pkg/gateway -count=1 \
  -run 'TestMCPInventorySourceKeepsTerminalConfigAndLogsDir|TestMCPInventorySourceKeepsGatewayConfigAndLogsDir|TestHandleMCPSlashSummary|TestHandleMCPSlashRendersInventory'
```

期望全部 PASS；Step 1 的两个 characterization tests 必须原样通过。

### Step 5 — 全套验证、架构门禁与范围核对

执行 `## Verification` 的全部命令，再跑：

```bash
cd "$(git rev-parse --show-toplevel)"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export BASE="$(git rev-parse HEAD)"
test -n "$BASE"
grep -c '^type InventorySource struct' pkg/mcp/inventory.go                         # 期望 1
grep -c '^type RuntimeView struct' pkg/mcp/inventory.go                            # 期望 1
grep -c '^type MCPInventorySource = mcp.InventorySource' pkg/turn/mcp_format.go    # 期望 1
grep -c '^type MCPRuntimeView = mcp.RuntimeView' pkg/turn/mcp_format.go            # 期望 1
grep -c '^func (v \*MCPStartup) InventorySource' pkg/run/runner.go                 # 期望 1
grep -c 'return s.sessionRunner().MCPStartup().InventorySource' pkg/tui/chat_slash.go       # 期望 1
grep -c 'return r.MCPStartup().InventorySource' pkg/gateway/slash_handlers.go                # 期望 1
grep -c 'src := turn.MCPInventorySource{' pkg/tui/chat_slash.go || true             # 期望 0
grep -c 'src := turn.MCPInventorySource{' pkg/gateway/slash_handlers.go || true     # 期望 0
git diff --name-only "$BASE" -- pkg/
git status --porcelain -- pkg/
```

**Verify**: 固定计数如上；`pkg/architecture` 的 before/after FAIL 名单 diff 为空；
`pkg/` 状态只列 Files to change 的八个文件。`TestRunnerOnlyShrinks` 不得因新增 Runner
方法而失败，也不允许通过把 `runnerMethods = 48` 调大来“修复”。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestMCPInventorySourceKeepsTerminalConfigAndLogsDir` | `pkg/tui/run_test.go` | TUI 的 config 回退与 logs path 不被共享化吞掉 | 重构前先 PASS，重构后原样 PASS |
| `TestMCPInventorySourceKeepsGatewayConfigAndLogsDir` | `pkg/gateway/slash_handlers_test.go` | gateway 使用调用方 cfg 与 `process.LogsDirPath` | 重构前先 PASS，重构后原样 PASS |
| `TestMCPStartupInventorySourceAssemblesRunnerFacts` | `pkg/run/runner_test.go` | 11 字段的共享来源、disable 标记、空 runtime/registry 语义 | 新增实现后 PASS |
| `TestMCPStartupInventorySourceUsesLiveSnapshotWithoutWaiting` | 同上 | live records、generation、pending、tools、resource view；不等待 | 新增实现后 PASS |
| `TestMCPStartupInventorySourceReportsDisableStoreError` | 同上 | store 错误仍展示，不能静默当空 store | 新增实现后 PASS |
| 既有 `TestBuildMCPInventory*` / `TestHandleMCPSlash*` | `pkg/turn`、`pkg/tui`、`pkg/gateway` | alias 与渲染兼容，清单文本不回归 | 既有护栏 |
| `TestRunnerOnlyShrinks` 与全量 `pkg/architecture` | `pkg/architecture` | Runner 表面不增长、无 L3 横向 import、无新增架构 FAIL | 名单与开工基线相同 |

这是纯重构，不要求故意制造失败测试。两个 surface characterization tests 必须先于生产
改动通过；若它们只能在改完后通过，就无法证明面特有行为被保留。

## Done criteria

- [ ] `turn.MCPInventorySource` 的 11 个字段在 `mcp.InventorySource` 中各出现一次，无第二份结构定义。
- [ ] `run.MCPStartup.InventorySource` 是唯一共同拼装入口；TUI/gateway 包装各调用一次且不再逐字段赋值。
- [ ] 两份本地 runtime 投影函数已删除；空 records → nil Runtime 的语义保留。
- [ ] TUI config 回退、两种 LogsDir 表达式与 disable-store 错误文案均有测试且保持不变。
- [ ] 既有 turn alias、MCP builder、TUI/gateway `/mcp` 与 `/status` 调用方无需改写。
- [ ] `gofmt` 空、`go vet -tags fts5 ./...` 静默，五个涉及包测试无新增 FAIL。
- [ ] `pkg/architecture` 与开工名单 diff 为空；`TestRunnerOnlyShrinks` 仍受 48 硬墙约束。
- [ ] 没有新增 `run ↔ turn` import、没有 tool → agent import、没有新增平台分支或定时器。
- [ ] 相对 `$BASE` 只修改 Files to change 的八个文件；不改 duration、不动另一代理的 TUI 测试大文件。
- [ ] 若非 reviewer 派发，`plans/README.md` 状态已更新；否则由 reviewer 维护。

## STOP conditions

1. 任一 drift 固定锚不符，或共享 DTO / `InventorySource` 已经存在。
2. 字段级核对与 Current state 表不一致，特别是一面已经新增另一面没有的字段；先报告真实 diff，不盲目覆盖。
3. 方案需要新增 `Runner` 导出方法、提高 `runnerMethods = 48`，或新增 `run ↔ turn` import。
4. 必须改 `BuildMCPInventory` 语义、外部响应形状、TUI/gateway logs path 或 config 选择才能编译。
5. 共享实现需要 `LoadedTools`、等待 startup、启动进程或新增锁才能完成；这些都会改变现有非阻塞表面语义。
6. Step 1 的 characterization tests 在重构前不通过；先修正计划证据，不得改写预期迎合重构。
7. `pkg/architecture` 出现任何新增 FAIL，或测试只通过调大 ratchet / 重生成 graph 来掩盖依赖变化。
8. 需要修改 `pkg/gateway/mcp_write_api.go`、`mcp_oauth_api.go` 或其它 MCP 预览面才能保住 alias 兼容。
9. 发现第三份完整 inventory 拼装；不要顺手扩大范围，记录位置并报告。

## Maintenance

- 未来给清单加字段时，只改 `mcp.InventorySource`、`MCPStartup.InventorySource` 和 run 的
  字段测试；若又在一个 surface 单独赋值，reviewer 应视为本计划回归。
- `turn` alias 是给现有核心调用方的稳定入口；不要在后续清理中同时改包名、字段名和
  渲染语义。若最终要删除 alias，另立机械迁移计划。
- 若 runner 选择规则或全局配置来源改变，改对应 surface 的薄包装；共同 helper 不应反向
  了解 `ChatSession` / gateway `Server`。
- 新增 runtime 信息时优先扩展一次 `Snapshot`，不要恢复 surface 自己的
  `Snapshot → RuntimeView` 投影。任何等待、重试或轮询都必须单独评审，本计划刻意没有。
- reviewer 重点检查锁是否在调用 registry 前释放、nil/empty runtime 是否保持旧语义、以及
  两个 characterization tests 是否真的在重构前后各跑一次。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 rebase 后 ff-only 合入 dev `c6391092`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-536-mcp-inventory`，分支 `exec-536-mcp-inventory`，基线 `23e77e20`；已删除。
- **Commit**: `c6391092` refactor(mcp): assemble the MCP inventory once in run.MCPStartup（8 文件，+373/−136；新 `pkg/mcp/inventory.go`）。
- **评审亲跑**: gofmt 空、vet 静默；`pkg/mcp`/`pkg/turn`/`pkg/run`/`pkg/tui` 全 ok（tui 232.2s），`pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败；DTO/source helper 归 `pkg/mcp`，`MCPStartup.InventorySource` 唯一拼装，TUI/gateway 仅保留各自 config 与 logs dir；无新增包间依赖。
