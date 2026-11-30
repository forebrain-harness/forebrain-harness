# 411 设计：给代理一个隐藏 `ide` 能力——读诊断、开 diff

> 性质：设计文档（plan 411 的 Step 3 产物）。本文不做实现，只给落点取舍与边界，交 owner 裁决。
> 基线：`b9554901`（分支 `411-vscode-ide-mcp`）。
> Step 1 结论已触发 plan 的 STOP 条件（仓库内没有「内置 MCP server」的既有扩展点），因此**未做 Step 2 spike**，原因见文末。

## 1. 一句话结论

代理今天拿不到任何 IDE 状态：`pkg/mcp` 是**纯客户端**，扩展宿主与 app-server 子进程之间**没有子进程发起的请求通道**。
「内置 MCP server」在本仓库不是既有扩展点，而是一套新机制；但**让 IDE 状态进到 app-server 的数据通路**有贵贱两种走法，
便宜的那种（宿主推送）不需要新增协议方向。是否值得做、走哪条，由 owner 定。

## 2. 现状：证据（可 grep）

### 2.1 `pkg/mcp` 只有客户端

- `pkg/mcp/bridge.go:20` 导入 `github.com/modelcontextprotocol/go-sdk/mcp`；`bridge.go:544 func Start(...)` 按配置**启动一个外部 server**（stdio / streamable_http / sse / websocket），`bridge.go:530 func Connect(ctx, tr, roots)` 用 go-sdk 的 `mcp.NewClient` 包出 `*Session`。
- 全仓 `pkg/` 内 `mcp.NewServer` / `mcp.Server{}` **零命中**（`grep -rn "mcp.NewServer\|NewMCPServer\|server.NewServer\|mcp.Server{" pkg/ --include=*.go`）。go-sdk v1.8.0 自带 `mcp/server.go`（`NewServer`、`AddTool`、`NewInMemoryTransports`），但仓库从未使用——**不是新依赖，是未使用的 API**。
- server 装配在 `pkg/process/mcp.go:62 ResolveSessionMCP`（三道门：项目信任 / 逐条同意 / 审批夹紧），合并交给 `mcp.MergeSessionServers`（`pkg/mcp/project_config.go:274`）。
- 连接由 `pkg/run/runner.go:2825 mcp.Start(...)` 建立，`ListToolMetas` 取工具，交给 `pkg/mcp/registry.go` 的 `Registry`；`registry.go:96` 的 `StatusUpdate.Session` 是**具体类型 `*mcp.Session`**（bridge 客户端会话），不是接口。

### 2.2 内置工具注册是既有机制（落点 A 的入口）

- `pkg/tool/registry.go:97 RegisterDefaultTools(a, st, rt)` 是内置工具的唯一注册口（file/shell/web/lsp/present 等），每个工具用 `registerToolMeta`（`registry.go:84`）登记 `event.ToolMeta{ReadOnly, ConcurrencySafe, Destructive...}`。
- MCP 工具走的是另一条路（`mcp__<server>__<tool>` 委托工具，`pkg/run/runner.go:437 newMCPDelegatingTool`），审批由 `pkg/run/permissions.go:253 applyMCPToolApprovalPolicy` 处理。

### 2.3 宿主 ↔ app-server：单向通道，子进程不能发起请求

- 宿主侧 `editors/vscode/src/appServer.ts`：`request()`（:161）/`send()`（:244）向子进程写 `{jsonrpc,id,method,params}`；`onFrame()`（:301）只认两种帧——`id`+`result|error` 的**应答**（:308）与 `method` 的**通知**（:317）。
  - 一个子进程请求（同时带 `id` 与 `method`）会落进 :317 的通知分支：被当成通知派发，**永远不会被应答**。这就是「子进程无法向宿主发起请求」的代码依据。
- 子进程侧 `pkg/appserver/ws_socket.go`：`dispatch`（:281）只接 `ws.*` 与 `DispatchRPC`（`pkg/appserver/appserver.go:194`，当前仅 `http`）；`OnNotify: host.handleNotify`（:159）而 `handleNotify`（:362）**只处理 `$/cancelRequest`**。
- 子进程其实**有**反向发请求的底层能力：`pkg/lsp/jsonrpc.go:456 func (c *Conn) Call(...)`，且 `ws_socket.go:411 getConn()` 已把它暴露出来——但 `pkg/appserver`/`pkg/gateway` 里 `getConn()` 只用于 socket 泵（:234/:243），`Conn.Call` **从未被调用**。即：管道齐全，没接线。
- 宿主**没有**外发通知的 API：`appServer.ts` 只有 `request()` 与 `subscribe()`（入站通知），没有 `notify()`。

### 2.4 今天诊断只有一个消费点

- `editors/vscode/src/commands.ts:130-133`：`diagnosticsOf(vscode.languages.getDiagnostics(uri))`，仅由「Ask About Selection / Ask About File」两条命令在**用户主动触发**时拼进 prompt。
- 形状定义在 `editors/vscode/src/promptBuilder.ts`：`DiagnosticLine{line,severity,source,message}`（:24）、`diagnosticsOf`（:100）、`FILE_CONTEXT_LIMIT`（:39）。
- webview ↔ 宿主是 `postMessage` RPC（`editors/vscode/webview/src/transport.ts`），宿主再转 app-server（`editors/vscode/src/webviewRpc.ts`）——宿主是所有编辑状态的唯一持有者。

## 3. 落点取舍（A/B/C + 调研发现的 D）

| 落点 | 要动的文件 / 符号 | 代价 | 给出什么 |
|---|---|---|---|
| **A. `pkg/tool` 内置工具（非 MCP）** | 新增工具 + `pkg/tool/registry.go:97` 注册；但工具跑在 app-server 进程里，**本身拿不到编辑器状态** → 必须再配一条数据通路（B 或 D） | 注册便宜；数据通路另计 | 一个 `ReadOnly` 内置工具，复用既有 `ToolMeta`/审批语义，无 MCP 协议开销 |
| **B. 子进程 → 宿主反向请求** | 宿主 `appServer.ts:301 onFrame` 增加「请求」分支 + 处理器注册表 + 向 `child.stdin` 写应答帧；子进程 `pkg/appserver/ws_socket.go:281 dispatch` 增加 `ide.*`，经 `getConn().Call`（`pkg/lsp/jsonrpc.go:456`，已存在）发起 | 协议方向新增，两端 + 测试；**不新增进程、不新增工具机制**；延迟＝一次本地 stdio 往返 | Claude Code 式拉取：代理按需要最新诊断／开 diff |
| **C. 独立 MCP server 进程** | 随包发行一个可执行体，像普通 server 一样进配置（`pkg/config/agents.go:648 MCPServerConfig`）+ 同意/审批作用域；但它**仍要拿编辑器状态**（还是得 B 或 D） | 最贵：多一个进程与生命周期、一份配置/同意/审批面，且没解决根本的数据通路 | 与现有 MCP 面板／审批完全一致的用户可见性 |
| **D.（调研新增）宿主 → 子进程推送，复用既有 request 管道** | 宿主给 `appServer.ts` 加一个 `notify()/push()`（写 `method` 无 `id` 的帧，或复用 `request()` 忽略应答）；子进程 `dispatch` 增加 `ide.*` 落库；A 的工具读库 | **零协议方向变更**（宿主→子进程请求已通），但要设计推送触发点、按窗口/项目的作用域与陈旧语义 | 最便宜的数据通路；诊断在代理调用时已在本地 |

补充：字面的「进程内 MCP server」（go-sdk `NewServer` + `NewInMemoryTransports` + `AddTool`）技术上可行，但 `pkg/mcp` 没有「已连接会话」的构造器（`bridge.go:530 Connect` 只从 `mcp.Transport` 建），且 `pkg/mcp/registry.go:96` 耦合具体 `*Session`。所以它是**新机制**，不是扩展点——与 STOP 条件的判断一致。

## 4. 最小工具集

**给（只读）**：
- `ide.get_diagnostics(uri?)` → 返回 `promptBuilder.ts:24` 的 `DiagnosticLine[]`（severity 用 `SEVERITY` 词表，行号 1-based）。可加 severity 过滤与条数上限。
- `ide.open_diff(uri)` / `ide.reveal_range(uri, range)` → 打开差异／定位到行。**对文件是只读**，但会动用户编辑器（抢焦点），属 UI 副作用，需 owner 单独批准。

**不给**：写文件、执行、任意路径读取。诊断之外的正文读取已有 `read_file`/`grep`，不重复造。

**命名**：若走 MCP 路由是 `mcp__ide__*`；若走内置工具是 `ide_*`。一个语义一个名字，别两条路各起一套。

## 5. 传输与作用域

- **传输**：B（拉）语义最正、无陈旧问题，代价是协议双向化；D（推）最便宜，但诊断在代理调用时可能已过期，需要 `onDidChangeDiagnostics`／active editor 变化的推送与按窗口缓存。C 不解决数据通路，只在 A/B/D 之上加一层进程与配置。
- **生命周期**：一个窗口一个 app-server（`pkg/appserver/appserver.go:106 Build`，`NoLaunchProject: true`），窗口关则进程亡。无论 B/D，IDE 能力都应**随窗口生灭**，不要做成跨窗口的全局服务；若走 MCP server，应 per-window（而非 per-chat）。
- **作用域**：`NoLaunchProject: true` 意味着一个窗口服务多个项目，**不能假设单一 root**。按「文件所在 workspace folder」解析，并复用既有信任门（`editors/vscode/src/webviewRpc.ts` 的 `workspaceTrusted` / `trustSet` → `POST /api/host/trust`）。未受信任的工作区不出数据。

## 6. 安全边界

- 诊断的 `message`/`source` 可能带路径与源码片段（编译器错误常引用代码）。这些仍是**工作区派生数据**，代理本就能读工作区文件，因此不新增暴露类别；但一次转储会聚合多个文件，需设上限（severity 过滤 + 单文件条数 + 总量上限，风格对齐 `FILE_CONTEXT_LIMIT`）。
- 工具在 app-server 进程内执行，**不得**退化成「读任意路径」：URI 必须经宿主的 workspace folder 与信任门解析，越界即拒。
- 审批：`ide.get_diagnostics` 是 `ReadOnly`，走 `event.ToolMeta{ReadOnly:true, ConcurrencySafe:true}`（内置）或 MCP 注解（`pkg/run/runner.go:342 mcpToolRequiresApproval`），不需批准。`open_diff` 是 UI 动作——是否弹确认、是否加设置项，交 owner。
- 沙箱：工具不是 shell，不涉及沙箱后端；既有 `safety` 决策对只读工具放行。

## 7. 与 DIRECTION-03 的关系

DIRECTION-03（每轮自动附带选区上下文）与本方向**共享同一条宿主→子进程编辑状态通路**与同一套信任/作用域边界。建议合并为一个 **editor bridge** 设计：一条通道、一个作用域门、一族 `ide.*` 能力，两个消费方（每轮上下文注入 + 按需诊断/diff）。这样避免两套推送/缓存/信任逻辑。
（注：仓库内没有 `DIRECTION-03` 字面文档，`grep -rn "DIRECTION" --include=*.md` 零命中；此对应关系来自 plan 411 的指向与 `plans/379-vscode-native-integration.md:789` 的留白。）

## 8. 开放问题（含 plan 原列 + 调研新增）

1. 最小工具集最终清单；`open_diff` 是否算「只读」能力面（会抢焦点）。
2. 传输选 B 还是 D（或先 D 后 B）。
3. 作用域是否只限当前工作区；多 folder 窗口如何选。
4. 诊断是否需要过滤/脱敏；与审批、沙箱如何共存（本文给了一版自洽方案，仍需 owner 认可）。
5. 是否与 DIRECTION-03 合并（本文建议合并）。
6. 推送触发点与陈旧上限（D 专属）：`onDidChangeDiagnostics` 全量推还是 active editor 增量推。

## 9. 成本估计（相对，非实测）

- A+D（内置工具 + 宿主推送）：最小。宿主一个推送方法 + 子进程一个 `ide.*` 落库 + 一个内置工具 + 作用域/信任接线。约 2–4 人日（含测试）。
- A+B（内置工具 + 反向请求）：中等。协议双向化（宿主请求分支 + 应答帧 + 子进程 `Conn.Call` 接线）+ 同上。约 4–7 人日。
- C（独立 MCP server）：最大。进程/打包/配置/同意/审批 + 仍需 B 或 D。约 1–2 周。
- 进程内 MCP server（字面方案）：中等偏上，且动 `pkg/mcp` 核心（新构造器 + registry 接口化）。不建议作为第一步。

## 10. 推荐与请求裁决

**推荐 A+D**：最便宜、不新增协议方向、不新增进程；先解决「代理能拿到诊断」这一核心差距，`open_diff` 作为第二步。
**请求 owner 裁决**：① 走 A+D / A+B / C 哪条；② 是否与 DIRECTION-03 合并为 editor bridge；③ `open_diff` 是否纳入首期能力面。

## 11. Step 2 未做的原因（STOP）

plan 411 的 STOP 条件写明：「Step 1 确认『内置 MCP server』在本仓库没有既有扩展点 → 不要就地新造机制；把 A/B/C 三个落点的代价写进报告，交 owner 裁决后停。」
本文 Step 1 已确认该前提（§2.1：`mcp.NewServer` 在 `pkg/` 零命中；`pkg/mcp` 纯客户端）。因此未实现 spike，未新增任何代理能力面；A/B/C（+本文补充的 D）的代价与推荐已交 owner。

## 12. 基线验证

| 命令 | 结果 |
|---|---|
| `CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp/... ./pkg/tool/... -count=1` | `ok pkg/mcp 17.715s`、`ok pkg/tool 21.691s`，exit 0（基线，未改 Go 代码） |
| `cd editors/vscode && npm run typecheck` | exit 0（`tsc --noEmit` 干净） |
