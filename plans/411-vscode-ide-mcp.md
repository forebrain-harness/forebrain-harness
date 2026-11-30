# Plan 411（方向/spike）: 给代理一个隐藏 `ide` MCP——读诊断、开 diff

> **性质**：设计/spike 计划。产物＝最小 MCP 工具集的设计 ＋（若可行）一个 spike。是否落地由 owner 定。
>
> **Drift check（先跑）**：`git status --porcelain -- pkg editors/vscode`；有并行会话未提交改动时避让并记一行。

## Status

- **Priority**: P3（方向）
- **Effort**: L
- **Risk**: HIGH（给代理新增 IDE 状态读取能力，属新增能力面）
- **Depends on**: none
- **Category**: direction
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

代理被问「这个报错怎么修」时，今天只能靠用户把诊断贴进来；审批与修改也无法闭环。一个只读的 `ide` MCP 让代理自己看 diagnostics、改完自己开 diff 对照，是 Claude Code 体验的核心差距，也直接提升审批质量。

## 证据（仓库内）

- `plans/379-vscode-native-integration.md:789` 明文留白：「类 Claude Code 的隐藏 `ide` MCP 服务（让代理取诊断／开 diff）」。
- `pkg/mcp` 是**纯客户端**：`pkg/mcp/bridge.go:544 func Start(ctx, home, vars, workspaceDir, srv appcfg.MCPServerConfig)` 启动一个**被配置的**外部 server；`pkg/process/mcp.go` 只把会话/项目里的 server 配置并进工具表。`pkg/` 全树**没有**在进程内托管 MCP server 的机制，也没有 `ide` server。
- 今天只有扩展宿主自己读诊断：`editors/vscode/src/commands.ts:130-133`（`diagnosticsOf(vscode.languages.getDiagnostics(uri))`）；代理侧拿不到。
- 宿主 ↔ app-server 的既有通道是**单向的**：宿主用 stdio JSON-RPC 向子进程发 `request()`，子进程只能回响应或发 `notification`（`editors/vscode/src/appServer.ts` 的 `request()` 与 `onFrame()`——后者只认 `message.id` 的应答和 `message.method` 的通知）。**子进程无法向宿主发起请求**，所以「代理要诊断」今天没有任何回程。

## 这个方向必须先决定的一件事

「新增一个内置 MCP server」在本仓库是**新机制**，不是既有扩展点。可选的落点各有代价，Spike 的产出应该是这三者的取舍而不是直接开工：

| 落点 | 现有支撑 | 代价 |
|---|---|---|
| A. `pkg/tool` 内置工具（非 MCP） | 工具注册是既有机制（`pkg/tool` registry） | 工具必须能拿到数据 → 仍需回程通道 |
| B. 宿主 ↔ 子进程加一条子进程发起请求的通道 | 现有 JSON-RPC 双端解析（`appServer.ts` 只处理 `message.id` 的响应与 `method` 通知） | 协议方向新增，`appServer.ts`/app-server 两侧都要改 |
| C. 随 harness 发行一个独立 MCP server 进程并像普通 server 一样注册 | `pkg/mcp` 客户端已完整 | 多一个进程；它怎么拿到 VS Code 的诊断（仍然要回程） |

## 开放问题

1. **最小工具集**：只读诊断？读文件内容？开 diff？哪些**绝不**给（写文件、执行）？
2. **传输**：MCP over app-server（每窗子进程）还是 VS Code 侧桥（扩展宿主转发）？与「每窗一个 app-server」生命周期的关系。
3. **作用域**：只读当前工作区？是否受 workspace trust 约束？
4. **安全**：诊断里可能含文件路径/内容，是否要过滤；与沙箱/权限模型如何共存。
5. **是否值得**：与 DIRECTION-03（每轮附带选区）重叠——是否可以合并成一个「editor bridge」设计。

## Steps

### Step 1: 调研——先回答「有没有回程通道」

读 `pkg/mcp/bridge.go`（`Start` 与 session 的收发）、`pkg/process/mcp.go`（server 装配）、`pkg/tool`（内置工具注册），以及宿主侧 `editors/vscode/src/appServer.ts` 的帧处理。要写进报告的是：**子进程能不能向宿主发请求**（今天的答案是「不能」，见上）、以及上表 A/B/C 三个落点各自要动的文件与符号。

**Verify**：报告里写下确切文件与符号（可 grep），并对 A/B/C 各给一句「代价」。

### Step 2: spike（可选，若 Step 1 找到便宜落点）

实现一个最小只读工具（例如「读当前工作区某文件的诊断」），让代理在一次真实回合里调到它。目的：验证传输与工具注册可行、延迟可接受。

**Verify**：真机一次回合里代理调用该工具并拿到诊断（报告里留证据）。

### Step 3: 设计文档

落进 `plans/411-ide-mcp-design.md`：最小工具集、传输、作用域、安全边界、与 DIRECTION-03 的关系、开放问题、成本估计。

**Verify**：文档存在，引用可 grep。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 核心测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/mcp/... ./pkg/tool/... -count=1` | 全 pass |
| 插件类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |

## Scope

**In scope**：调研、spike（若做）、设计文档。
**Out of scope**：完整实现；未经 owner 批准的代理新能力面。

## Done criteria

- [ ] 既有 MCP 扩展点已定位并记录
- [ ] 设计文档存在（工具集/传输/安全/成本）
- [ ] 若做了 spike：真机证据已留；若未做：写明原因
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- Step 1 确认「内置 MCP server」在本仓库没有既有扩展点（现状如此）→ 不要就地新造机制；把 A/B/C 三个落点的代价写进报告，交 owner 裁决后停。
- spike 需要扩大代理能力面超出「只读诊断/diff」→ 停下报告，等 owner 裁决。
- 安全边界给不出一个自洽方案 → 停下报告。

## Maintenance notes

- 与 DIRECTION-03 高度重叠，落地前应先决定是否合并成一个 editor bridge。
- 明确推迟：写文件/执行类工具（不在本方向内）。
