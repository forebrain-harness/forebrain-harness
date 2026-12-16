# Plan 516: process 工具的 wait 不再因调用形状失败（先校验后启动 + 形状归一 + 纠错文案 + schema 示例）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat b4c02be3..HEAD -- pkg/tool/process_tool.go pkg/tool/process_tool_test.go`
> If any in-scope file changed since this plan was written, compare the
> "Current state" excerpts against the live code before proceeding; on a
> mismatch, treat it as a STOP condition.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug / dx（工具可用性）
- **Planned at**: commit `b4c02be3`, 2026-12-15

## Why this matters

owner 报告：TUI 端对话反复出现这样的工具调用失败（三次连续重试全失败）：

```
● Failed to wait for export JAVA_HOME=$(/usr/libexec/java_home -v 17); exec $JAVA_HOME/bin/java -cp "$(cat /tmp/app_cp.txt)" -Dserver.port=8081 -Dspring.quartz.auto-startup=false com.hundsun.ai.chatibs.agent.ChatibsAgentApplication to be ready
  └ wait "http://localhost:8081/audit_agent/actuator/health" is not tcp, http or log
  └ wait "tcp:localhost:8081" is not tcp, http or log
  └ wait "tcp://localhost:8081" is not tcp, http or log
```

根因不是 schema 管线 bug（已逐段核实，见 Current state 末节），而是三层叠加的工具可用性缺陷：

1. **语义 discoverability 不足**：`wait` 字段是探测**模式**枚举（`tcp`/`http`/`log`），探测**目标**要放在独立的 `address` 字段。但字段描述只有一句抽象的 "wait: how readiness is probed"，整个工具描述、字段描述、系统提示词里没有任何一处给出「mode 放 wait、target 放 address」的具体调用示例。模型按自然语义把整个 URL 塞进 `wait`。
2. **报错不纠错**：校验错误 `wait %q is not tcp, http or log` 只列合法值，不提 `address`，模型只能瞎猜形状（`tcp:host:port`、`tcp://host:port`），连错三回合。
3. **start 携带 wait 时先启动后校验（设计缺陷，放大损失）**：用户截图头部带 "to be ready" 后缀，对应 `header_parts.go` 的 **start-with-wait** 分支（见 Current state  excerpt）。`processStart` 先 `registry.reserve`（分配 id、建 log 文件）、再 `manager.StartCommand`（真实启动进程）、最后才在 `processReadiness` 里校验 wait 参数；校验失败返回 `("", err)`，**把已启动进程的 id/pid 整个吞掉**。于是每次重试都再启动一个占同一端口的服务进程 → 端口冲突（`address already in use`）、孤儿进程、模型拿不到 id 无法 kill。一次形状误解被放大成一串失败。

落地后：模型自然写出的复合形状（`wait:"http://…"`、`wait:"tcp://host:port"`、`wait:"host:port"`）直接成功；真正非法的值在**启动任何进程之前**被拒绝，且报错给出可照抄的正确调用形状；schema 描述里有具体示例。这类失败从「每次起服务必撞」变为基本消失。

## Current state

仓库：Go 后端（`pkg/`），模块名 `github.com/forebrain-harness/forebrain-harness`。process 工具让命令在调用返回后继续运行（起 dev server 等），五个 action：start/log/wait/kill/list。

### 涉及文件

- `pkg/tool/process_tool.go` — process 工具全部实现。**本计划唯一要改的产品代码文件。**
- `pkg/tool/process_tool_test.go` — 既有测试（约 1300 行），新测试加在这里。
- `pkg/tool/header_parts.go` — 卡片头部渲染（只读参考，**不改**）。
- `pkg/llm/schema_test.go` — 描述 tag 逗号截断守卫测试（只读参考，**不改**，必须保持绿）。

### 输入结构与描述（process_tool.go:31-45，逐字）

```go
type ProcessInput struct {
	Action       string `json:"action" jsonschema_description:"start a command in the background, read its log, wait for it to be ready, kill it, or list what is running."`
	ID           int    `json:"id,omitempty" jsonschema_description:"The id start returned; required by log, wait and kill."`
	Reason       string `json:"reason,omitempty" jsonschema:"description=kill: one line saying why the process is being stopped."`
	Command      string `json:"command,omitempty" jsonschema:"description=start: the command to run."`
	WorkDir      string `json:"work_dir,omitempty" jsonschema:"description=start: the directory to run it in. Defaults to the session's project directory."`
	TimeoutMs    int    `json:"timeout_ms,omitempty" jsonschema:"description=start with wait: give up on readiness after this long. wait: give up after this long. Default 120000."`
	Wait         string `json:"wait,omitempty" jsonschema:"enum=tcp,enum=http,enum=log,description=start: optionally wait for readiness before returning. wait: how readiness is probed."`
	Address      string `json:"address,omitempty" jsonschema:"description=wait tcp: host:port. wait http: a URL."`
	ExpectStatus int    `json:"expect_status,omitempty" jsonschema:"description=wait http: the status that means ready. Default 200."`
	Pattern      string `json:"pattern,omitempty" jsonschema:"description=wait log: a regex in the output that means ready."`
	Tail         int    `json:"tail,omitempty" jsonschema:"description=log: last N lines. Default 200."`
}
```

`processToolDescription`（process_tool.go:45）是一段长描述，其中与 wait 相关的只有：
"`wait` blocks until a port, an HTTP status or a log line says it is ready" 和
"A failed `wait` returns the log tail - read it first…"。**没有任何调用形状示例。**

### 校验逻辑（process_tool.go:735-756，逐字）

```go
func processReadiness(ctx context.Context, rec *processRecord, in *ProcessInput) (map[string]any, error) {
	mode := strings.ToLower(strings.TrimSpace(in.Wait))
	switch mode {
	case "tcp", "http", "log":
	case "":
		return nil, fmt.Errorf("wait is required for a readiness poll: tcp, http or log")
	default:
		return nil, fmt.Errorf("wait %q is not tcp, http or log", in.Wait)
	}
	address := strings.TrimSpace(in.Address)
	pattern := strings.TrimSpace(in.Pattern)
	if mode != "log" && address == "" {
		return nil, fmt.Errorf("address is required for wait %s", mode)
	}
	if mode == "log" {
		if pattern == "" {
			return nil, fmt.Errorf("pattern is required for wait log")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, fmt.Errorf("pattern: %w", err)
		}
	}
```

其后（757-811）是轮询循环：`expected` 默认 200、`budget` 默认 120s、`probeTCP`/`probeHTTP`/`probeLog` 三个探针。**轮询循环不改。**

### start 的操作顺序（process_tool.go，关键行逐字）

```go
// 351-355
func processStart(ctx context.Context, st *State, rt *AgentToolRuntime, in *ProcessInput) error {
	command := strings.TrimSpace(in.Command)
	if command == "" {
		return "", fmt.Errorf("command is required for action start")
	}
```

（实际签名返回 `(string, error)`，上面只为展示顺序；以 live code 为准。）

```go
// 376-380：先分配 id、创建 log 文件
	dir := processStateDir(st.stateRootForProcess())
	registry := st.processRegistryFor()
	id, logFile, logPath, err := registry.reserve(dir)
	if err != nil {
		return "", err
	}
// 456-460：再真实启动进程
	handle, err := manager.StartCommand(ctx, cfg, req)
	if err != nil {
		registry.abandon(id)
		return "", err
	}
// 480-493：最后才校验 wait；校验失败把 id/pid payload 整个丢掉
	payload := map[string]any{"id": id, "pid": handle.PID(), "log": logPath, "command": command, "running": !handle.Exited()}
	if strings.TrimSpace(in.Wait) == "" {
		return marshalProcessResult(payload)
	}
	readiness, err := processReadiness(ctx, rec, in)
	if err != nil {
		return "", err
	}
```

`processWait`（706-731）：`processRecordFor` → 进程已退出则立即返回退出信息 → `startProcessLiveTail` → `processReadiness`。wait action 的校验也走 `processReadiness`。

### 用户截图对应 start-with-wait（header_parts.go:162-180，逐字节选）

```go
		case "start":
			target = InputString(meta, "command")
			...
			if waitMode := strings.TrimSpace(InputString(meta, "wait")); waitMode != "" {
				if isFailed {
					action = "Failed to wait for"
				} else if isRunning || isPending {
					action = "Waiting for"
				} else {
					action = "Waited for"
				}
				suffix = "to be ready"
			}
```

"Failed to wait for <完整命令> **to be ready**" 只能来自这个分支（`case "wait"` 分支没有 "to be ready" 后缀，target 是进程序号/命令）。**结论：三次失败调用都是 `start` 携带 wait，每次都真实启动了一个 Java 进程。**

### 探针（process_tool.go:813-839，只读参考）

`probeTCP(address)` 直接 `net.DialTimeout("tcp", address, …)`；`probeHTTP` 对不含 `://` 的 address 自动补 `http://` 前缀。两者都只吃 address，不吃 wait。

### 测试基建（process_tool_test.go，逐字节选）

```go
// 26-45：danger-full-access 的临时 state，专测工具本身
func newProcessToolForTest(t *testing.T) (*State, *llm.Tool, *AgentToolRuntime, string) {
	t.Helper()
	root := t.TempDir()
	workspace := filepath.Join(root, "workspace")
	...
	rt := &AgentToolRuntime{Home: root, WorkspaceRoot: workspace, Cfg: &appcfg.Root{SandboxMode: appcfg.SandboxModeDangerFullAccess}}
	st := NewState(projectDir)
	t.Cleanup(st.KillProcesses)
	tl, err := NewProcessTool(st, rt)
	...
	return st, tl, rt, projectDir
}

// 51-67：把 ProcessInput marshal 成 JSON 走真实工具入口
func callProcess(t *testing.T, tl *llm.Tool, ctx context.Context, in ProcessInput) (map[string]any, error) { ... }
```

结构范例测试 `TestProcessWaitTCPReportsReadyWhileRunning`（136-170）：`net.Listen("tcp", "127.0.0.1:0")` 起一个真实监听 → start `sleep 30` → wait tcp 指向 listener 地址 → 断言 `ready==true`，defer kill 清理。**新测试照这个形状写。** `processList` 返回 `{"processes":[…], "count":N}`（process_tool.go:569-587），可用来断言「被拒绝的 start 没有留下任何进程」。

### 已核实不是 bug 的部分（不要动）

- **enum 确实到达模型**：invopop/jsonschema v0.14.0 的 `stringKeywords` 把多个 `enum=` 累积成 `Enum:["tcp","http","log"]`（模块缓存 `reflect.go:796-797`）；`pkg/llm/schema.go` 的归一化不删 enum；OpenAI/Anthropic/Google 适配器原样透传 `InputSchema()`。
- **描述没有被逗号截断**：现有 Wait/Address/Pattern 描述不含逗号。守卫测试 `TestJSONSchemaDescriptionTagsSurviveReflection`（pkg/llm/schema_test.go:27）全模块扫描含未转义逗号的 `jsonschema:"description=…"` tag。
- **一个执行陷阱（invopop reflect.go:612-616）**：`jsonschema_description` 先被读取，随后 `jsonschema` tag 里的 `description=` 会**覆盖**它。所以把描述挪到 `jsonschema_description` 时，必须同时从 `jsonschema` tag 里删掉 `description=`（只保留 `enum=` 等）。现有 `Action`/`ID` 字段就是纯 `jsonschema_description` 的范例。
- 没有任何测试断言旧报错文案（已 grep 全 `pkg/`：`is not tcp` / `wait is required for a readiness poll` / `address is required for wait` 只出现在 process_tool.go 本体）。改文案不会打破现有测试。

## Commands you will need

Go 不在默认 PATH 里，位于 `/usr/local/go/bin/go`。每个 shell 会话先：

```sh
export PATH=/usr/local/go/bin:$PATH
```

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| 基线（改动前跑一次） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` | `ok …/pkg/tool`（ advisor 实测 9.2s；链接期 ld warning 属正常噪音） |
| 新测试 + 回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` | ok，含全部新测试 |
| 整包回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` | ok |
| 描述 tag 守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm -run TestJSONSchemaDescriptionTagsSurviveReflection -count=1` | ok |
| vet | `go vet -tags fts5 ./pkg/tool` | exit 0 |
| 竞态（可选但推荐） | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -race -count=1` | ok |

不要跑 `make test`（全仓库套件，超出本计划需要）。测试写入 `t.TempDir()`，无仓库副作用。

## Scope

**In scope**（唯一允许修改的文件）:
- `pkg/tool/process_tool.go`
- `pkg/tool/process_tool_test.go`

**Out of scope**（看起来相关，禁止碰）:
- `pkg/tool/header_parts.go` 及任何卡片/locales 渲染 —— 归一化后 `in.Wait` 变成合法 mode，现有头部逻辑自然正确，无需改。
- `pkg/llm/**`（schema 管线、argrepair、适配器）—— 已核实无 bug。
- `probeTCP`/`probeHTTP`/`probeLog` 与轮询循环（process_tool.go:757-851）—— 行为不变。
- 其它工具（shell 等）、frontend、TUI reducer。
- `ProcessInput` 的字段增删、JSON 字段名、`processToolDescription` 以外的注册元数据。

## Git workflow

- 从 `dev` 切分支：`advisor/516-process-wait-shape`（若在隔离 worktree 执行则用 worktree 分支）。
- Conventional commits，带正文与 `Refs:` 尾注，DCO 签名（仓库 hooks 强制）。范例（git log 实测）：
  ```
  fix(tool): process wait accepts the target shapes models actually send

  Refs: plans/516-process-wait-shape.md
  Signed-off-by: <name> <email>
  ```
  用 `git commit -s` 自动签名。一个逻辑单元一个 commit（建议：归一+fail-fast+文案一个，schema 描述一个，测试随各自步骤）。
- **不要 push、不要开 PR、不要合并回 dev**，除非 operator 明确指示。

## Steps

### Step 1: 加 `normalizeReadiness` 归一化 helper，并让 `processReadiness` 走它

在 `process_tool.go` 的 `processReadiness` 上方新增两个函数（目标形状如下，注释风格照文件现有短句注释）：

```go
// normalizeReadiness resolves the probe a wait carries into mode + target.
// Models routinely put the target itself in wait ("http://host/health",
// "tcp://host:port", "host:port") instead of the mode; those shapes are split
// here so the call is not lost to a validation error. It rewrites in.Wait and
// in.Address in place and is idempotent.
func normalizeReadiness(in *ProcessInput) error {
	raw := strings.TrimSpace(in.Wait)
	mode := strings.ToLower(raw)
	switch mode {
	case "tcp", "http", "log":
		in.Wait = mode
		return validateReadinessTarget(in, mode)
	case "":
		return nil
	}
	if strings.TrimSpace(in.Address) != "" {
		return fmt.Errorf("wait %q carries a target but address is already set; pass the mode alone in wait (tcp, http or log) and the target in address", in.Wait)
	}
	switch {
	case strings.HasPrefix(mode, "http://"), strings.HasPrefix(mode, "https://"):
		in.Wait, in.Address = "http", raw
	case strings.HasPrefix(mode, "tcp://"):
		in.Wait, in.Address = "tcp", strings.TrimSpace(raw[len("tcp://"):])
	case strings.HasPrefix(mode, "tcp:"):
		in.Wait, in.Address = "tcp", strings.TrimSpace(raw[len("tcp:"):])
	case processHostPort.MatchString(raw):
		in.Wait, in.Address = "tcp", raw
	default:
		return fmt.Errorf("wait %q is not a probe mode (tcp, http or log); pass the mode in wait and the target in address, e.g. {\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"} or {\"wait\":\"tcp\",\"address\":\"localhost:8081\"}", in.Wait)
	}
	return validateReadinessTarget(in, in.Wait)
}

// processHostPort matches a bare host:port (localhost:8081, 127.0.0.1:8081,
// [::1]:8081): no scheme, no path, numeric port.
var processHostPort = regexp.MustCompile(`^[^/\s]+:\d{1,5}$`)

func validateReadinessTarget(in *ProcessInput, mode string) error {
	switch mode {
	case "tcp", "http":
		if strings.TrimSpace(in.Address) == "" {
			return fmt.Errorf("address is required for wait %s (tcp: host:port, http: a URL)", mode)
		}
	case "log":
		pattern := strings.TrimSpace(in.Pattern)
		if pattern == "" {
			return fmt.Errorf("pattern is required for wait log")
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return fmt.Errorf("pattern: %w", err)
		}
	}
	return nil
}
```

要点（承重，别改）：
- **address 保留原始大小写**：mode 用小写判断，但赋给 `in.Address` 的是 `raw`（URL path 大小写敏感）。
- 复合形状与显式 `address` 同时出现 → 报冲突错，不静默覆盖。
- 空 wait 返回 nil（start 不带 wait 合法；wait action 缺 wait 的报错留在 `processReadiness`）。
- 归一化是幂等的：合法 mode 走第一个 switch 分支直接返回。

然后把 `processReadiness` 开头（Current state 摘录的 735-756 段）替换为：

```go
func processReadiness(ctx context.Context, rec *processRecord, in *ProcessInput) (map[string]any, error) {
	if err := normalizeReadiness(in); err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(in.Wait))
	if mode == "" {
		return nil, fmt.Errorf("wait is required for a readiness poll: tcp, http or log")
	}
	address := strings.TrimSpace(in.Address)
	pattern := strings.TrimSpace(in.Pattern)
```

其后 `expected := in.ExpectStatus` 起的轮询循环**一字不动**。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` → ok（既有测试全绿，行为未变）。

### Step 2: start 先校验后启动（fail-fast）

在 `processStart` 的 command 校验之后（`if command == "" { … }` 块之后、workDir 解析之前）插入：

```go
	// A malformed wait must fail before a process exists: the old order started
	// the command, then dropped the id/pid payload on a validation error, leaving
	// an orphan the model could not name and a port the retry would collide with.
	if strings.TrimSpace(in.Wait) != "" {
		if err := normalizeReadiness(in); err != nil {
			return "", err
		}
	}
```

这样非法 wait 在 `registry.reserve`（分配 id/建 log）与 `manager.StartCommand` 之前就被拒绝；合法复合形状被就地归一，后续 `processReadiness` 幂等重跑。start 的 live-tail emitter（process_tool.go:399-401）每次 delta 读 `in.Wait`，归一后卡片自然显示合法 mode。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` → ok。

### Step 3: schema 描述给出具体示例（防再犯）

改 `ProcessInput` 三个字段（**陷阱：`jsonschema_description` 会被 `jsonschema` tag 里的 `description=` 覆盖，所以必须把 `description=` 从 `jsonschema` tag 里删掉**；`Wait` 的 `enum=` 保留）：

```go
	Wait         string `json:"wait,omitempty" jsonschema:"enum=tcp,enum=http,enum=log" jsonschema_description:"Readiness probe mode: tcp, http or log. The target goes in address, not here: {\"wait\":\"tcp\",\"address\":\"localhost:8081\"} or {\"wait\":\"http\",\"address\":\"http://localhost:8081/health\"}. start: optionally wait for readiness before returning."`
	Address      string `json:"address,omitempty" jsonschema_description:"The readiness target. wait tcp: host:port (localhost:8081). wait http: a URL (http://localhost:8081/health). Unused by wait log."`
	Pattern      string `json:"pattern,omitempty" jsonschema_description:"wait log: a regex in the process output that means ready (e.g. \"Started Server\")."`
```

（`jsonschema_description` 的内容按原样读取，逗号安全；反引号 tag 内的双引号无需转义，上面 Go 源码里的 `\"` 是 JSON 示例字符串的一部分，照抄即可。）

再给 `processToolDescription`（process_tool.go:45）追加一句（放在 "A failed `wait` returns the log tail…" 句之前，保持其余文字不动）：

```
Readiness takes the probe mode in `wait` (tcp/http/log) and the target in `address`: {"action":"wait","id":1,"wait":"http","address":"http://localhost:8081/health"}; `wait log` takes a `pattern` instead.
```

注意该常量是双引号 Go 字符串，内嵌双引号要写成 `\"`。

**Verify**:
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm -run TestJSONSchemaDescriptionTagsSurviveReflection -count=1` → ok（新描述无未转义逗号问题）。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` → ok。

### Step 4: 新测试（写进 process_tool_test.go，照 TestProcessWaitTCPReportsReadyWhileRunning 的形状）

新增 import：`net/http/httptest`（HTTP 探针测试用）。每个测试用 `newProcessToolForTest` + `processTestContext`，活进程一律 defer `kill`（Reason: "test cleanup"）。建议命名与覆盖：

1. `TestProcessStartRejectsInvalidWaitBeforeStarting` — start `sleep 30` 带 `Wait:"bogus"`：断言 err 非 nil 且含 `"address"`；再调 `ProcessInput{Action:"list"}` 断言 `count==0`（没有进程被启动）；并断言 `filepath.Join(rt.StateRoot(),"state","process")` 下没有 `*.log`（id 未被消耗；目录可能不存在，`os.ReadDir` 返回 not-exist 也算通过）。
2. `TestProcessStartSplitsTCPURLWait` — `net.Listen("tcp","127.0.0.1:0")`；start `sleep 30` 带 `Wait:"tcp://"+listener.Addr().String()`、`TimeoutMs:5000`：err nil，payload `ready==true` 且有 `id`。
3. `TestProcessStartSplitsTCPColonWait` — 同上但 `Wait:"tcp:"+addr`。
4. `TestProcessStartSplitsBareHostPortWait` — 同上但 `Wait:addr`（裸 host:port）。
5. `TestProcessStartSplitsHTTPURLWait` — `httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))`，defer Close；start `sleep 30` 带 `Wait:server.URL`、`TimeoutMs:5000`：`ready==true`。（探针从工具进程内直接拨号，与既有 TCP 测试同理，不依赖被启动命令自身的网络。）
6. `TestProcessWaitActionSplitsCompoundWait` — 先普通 start `sleep 30`，再 `Action:"wait"` 带 `Wait:"tcp://"+addr`：`ready==true`。
7. `TestProcessWaitRejectsTargetAndAddressTogether` — wait action 带 `Wait:"tcp://"+addr` 且 `Address:"127.0.0.1:1"`：err 非 nil 且含 `"address is already set"`。
8. `TestProcessWaitLogStillRequiresPattern` — wait action 带 `Wait:"log"` 无 pattern：err 含 `"pattern is required"`（守住 log 分支未被归一化破坏）。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1 -v 2>&1 | grep -c '^--- PASS'` → 数量 ≥ 既有 PASS 数 + 8；整条命令 exit 0。

### Step 5: 全量门禁

**Verify**（全部必须过）:
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` → ok
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm -run TestJSONSchemaDescriptionTagsSurviveReflection -count=1` → ok
- `go vet -tags fts5 ./pkg/tool` → exit 0
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -race -count=1` → ok
- `git status --porcelain` → 只有 `pkg/tool/process_tool.go`、`pkg/tool/process_tool_test.go`（及本计划/索引若由你更新）

## Test plan

见 Step 4 的 8 个测试：回归（既有 TestProcess* 全绿）+ 本 bug 的精确复现（非法 wait 不再启动进程）+ 归一化各形状（tcp://、tcp:、裸 host:port、http URL、wait action）+ 冲突与 log 分支守卫。结构范例：`TestProcessWaitTCPReportsReadyWhileRunning`（process_tool_test.go:136-170）。

## Done criteria

ALL must hold:

- [ ] Step 5 五条命令全部通过
- [ ] `grep -n 'is not tcp, http or log' pkg/tool/process_tool.go` 无匹配（旧文案已被纠正文案取代）
- [ ] `grep -n 'normalizeReadiness' pkg/tool/process_tool.go` 至少 3 处（定义 + processStart + processReadiness）
- [ ] `git status --porcelain` 只含 in-scope 两个文件（+ plans/ 若更新索引）
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

Stop and report back (do not improvise) if:

- Drift check 显示 in-scope 文件已变，且 Current state 摘录与 live code 对不上（尤其 `processReadiness` 开头、`processStart` 的 reserve/StartCommand 顺序）。
- 任一验证命令合理修复后仍两次失败。
- 发现需要改 out-of-scope 文件（例如认为必须动 header_parts.go 或 pkg/llm）才能完成。
- 关键假设被证伪：「现有测试没有断言旧报错文案」——若跑出因文案断言失败的既有测试，停下报告，不要顺手改那些测试。
- 归一化与某个既有测试的语义冲突（例如某测试故意用复合形状断言报错）。

## Maintenance notes

- 归一化只覆盖「target 塞进 wait」这一类形状错误。若将来给 wait 增加新 mode（如 `https` 独立模式、`grpc`），`normalizeReadiness` 的第一个 switch 与 `processHostPort` 的兜底分支要同步审视。
- 报错文案现在是模型自我纠正的唯一线索，改文案时保留「mode 放 wait、target 放 address + 可照抄示例」三要素。
- `jsonschema_description` 与 `jsonschema:"description="` 的覆盖关系（invopop reflect.go:612-616）是隐蔽陷阱：任何字段描述改动后都要跑 Step 3 的守卫测试；若升级 invopop 版本，重读 `structKeywordsFromTags` 确认顺序未变。
- 评审重点：① fail-fast 插入点确实在 reserve 之前；② address 保留原始大小写；③ 冲突分支不静默覆盖显式 address；④ 轮询循环与探针零改动。
- **架构裁决（owner 2026-12-15）：维持工具内归一，不在通用 argrepair 层做。** 已评估并否决的替代方案：在 `pkg/llm/argrepair.go` 加 enum 感知钩子 + 按工具注册 coercer。否决理由：通用「跨字段猜意图」自愈可能把调用修成「成功但语义错」，比清晰报错更糟；wait 拆分的安全前提是语法无歧义（URL 必然是 http 目标），这层领域知识属于工具。现有 `repairToolArguments`（tool.go:133 每次调用前跑）只管 JSON **类型**强制（string→array/number/bool/object），不看 enum、不碰跨字段语义——保持现状，本计划不改 pkg/llm。除非将来 enum 形状错误跨多个工具反复出现，再考虑共享钩子（YAGNI）。
- 明确延期：不做「wait 缺省推断」（如 wait 为空时按 address 猜 mode）——空 wait 的 start 是合法的立即返回，语义不能动。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-15；评审方在 worktree 复跑全部 done 判据、读完整个 diff 与 8 条新测试、并独立做红/绿对照；零修订轮）。
- **Worktree**：`.worktrees/exec-516-process-wait-shape`，分支 `exec-516-process-wait-shape`，基线 `9cb554c3`（in-scope 文件相对 planned-at `b4c02be3` 零漂移），提交 `996c31b5`（2 文件 +253/−18，DCO `Signed-off-by`，`Refs: plans/516-process-wait-shape.md`），**未 push**。
- **合并（2026-12-15，owner 令「合并回主树dev分支，删除worktree和同名分支」）**：主检出 `git merge --ff-only exec-516-process-wait-shape` 进 `dev`（`9cb554c3..996c31b5`，2 文件 +253/−18）；删 worktree 后按 known landmine 执行 `go clean -cache` 并复跑主检出门禁全绿：`go test -tags fts5 ./pkg/tool -count=1` ok（20.4s）／`pkg/llm` 描述守卫 ok／`go vet -tags fts5 ./pkg/tool` exit 0／`gofmt -l` 空；worktree 与分支 `exec-516-process-wait-shape` 已删，**未 push**。
- **范围**：`pkg/tool/process_tool.go`（+73/−18）与 `pkg/tool/process_tool_test.go`（+180），无其他文件（worktree 内的 `third_party/` 依赖接线在 gitignored 路径，`git status` 空）。
- **偏差（已判合理）**：`normalizeReadiness` 的合法 mode 分支改为仅当 `in.Wait != mode` 时写回（计划原样为无条件 `in.Wait = mode`）。原因：Step 5 的 `-race` 门禁跑出真实数据竞争——`processStart` 的 live-tail 回调（process_tool.go:407 每次 delta 读 `in.Wait`）与 `processReadiness` 里幂等重跑的 `normalizeReadiness` 写 `in.Wait` 并发。守卫不改变语义（复合形状的写回仍发生在启动进程之前），`-race` 套件复跑通过。

### 评审方复跑的 done 判据（worktree 内，HEAD `996c31b5`）

- 红/绿对照：把 `process_tool.go` 换回基线 `9cb554c3` 版本（保留新测试）→ 8 条新测试 7 条 FAIL（仅 `TestProcessWaitLogStillRequiresPattern` 守卫测试两边都过，符合预期），恢复后全绿——bug 复现成立。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1 -v` → exit 0，`--- PASS` 29 条（既有 21 + 新 8）。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -count=1` → ok（19.4s）。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/llm -run TestJSONSchemaDescriptionTagsSurviveReflection -count=1` → ok。
- `go vet -tags fts5 ./pkg/tool` → exit 0。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -race -count=1` → ok（8.3s）。
- `grep -n 'is not tcp, http or log' pkg/tool/process_tool.go` → 0 命中；`grep -n 'normalizeReadiness' pkg/tool/process_tool.go` → 4 处（注释、定义、`processStart`、`processReadiness`）；`gofmt -l` 空；`git status --porcelain` 空；`git diff --stat 9cb554c3..HEAD` 仅两个 in-scope 文件。
- 测试审计：8 条新测试均为承重断言（非法 wait 的 start 报错含 address + list count 0 + 状态目录无 `*.log`、`tcp://`/`tcp:`/裸 `host:port`/http URL 四种形状 `ready==true` 且 cleanup kill、wait action 同样接受复合形状、复合形状 + 显式 address 报冲突、`wait log` 无 pattern 仍报错）；`StateRoot()` 经 `NewProcessTool` 写入 `processStateRoot`，日志目录断言指向真实目录。
- 评审重点核对：fail-fast 在 `registry.reserve` 之前；`address` 在 http 与裸 host:port 分支保留 `raw` 原始大小写；冲突分支不覆盖显式 address；轮询循环与探针零改动（diff 仅 4 个 hunk）。

### 2026-12-16 计划集复核

- 保持 **APPROVE / DONE**，方案与已合并实现均不重开。本轮复跑 `CGO_ENABLED=1 go test -tags fts5 ./pkg/tool -run 'TestProcess' -count=1` → `ok ... 9.102s`。
- 本轮仅追加复核记录；未修改产品代码，既有红/绿、`-race` 与合并证据仍以以上 Implementation Status 为准。