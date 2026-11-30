# Plan 396: forebrain VS Code 插件全面切换 Codex 模型（stdio app-server＋自绘 webview，弃 gateway+relay）

> **性质**：架构重写的设计＋分阶段计划。Phase 1 可执行 spike（含真命令/基线）；Phase 2–5 边界清晰、到达时细化。
> **零 commit**；批准前不动源码。前序 plan 395 留历史；其裁决与代码修正留痕在 Phase 4 继承（见「395 留痕」）。
> **Drift check（先跑）**: 基线 dev `8189b1e8`＋未提交 WIP（**保留不回退**）：
> `editors/vscode/webview/src/{App.vue,App.test.ts,components/ComposerBar.*,components/ThreadView.*}`、
> `frontend/src/components/chat/ProjectPopover.vue`、`frontend/src/views/ChatView.vue`、
> **`pkg/gateway/api_extra.go`(94+/17−)、`pkg/gateway/api_extra_test.go`、`pkg/state/project_store.go`**。
> 快照：`git diff -- editors/vscode frontend/src pkg/gateway/api_extra.go pkg/gateway/api_extra_test.go pkg/state/project_store.go > "$TMPDIR/plan396-wip.diff"`。
> 锚点以内容对照（行号漂移不算）。

## Status
- **Priority**: P1 · **Effort**: L（5 phase） · **Risk**: HIGH · **Depends on**: none · **Category**: direction/architecture
- **Planned at**: dev `8189b1e8`＋WIP，2026-11-29。三轮冷读折入；owner 裁决定稿（见 Context）。

## Context（owner 裁决汇总）

起点报障：窗口已打开项目但 pill 显示「选择项目」。调查暴露 forebrain 插件（gateway+relay+代理 Web UI）与
Codex 模型根本差异；owner **全面切 B**：spawn CLI/app-server stdio、自绘 webview、弃 gateway+relay。

- **信任＝Codex**：插件端任何项目不弹自绘信任框，依赖 VS Code Workspace Trust（受限不激活，supported:false 已在）。
- **生命周期**：Codex per-window `codex app-server`(stdio)，关窗 dispose kill＋stdin EOF 双保险。forebrain 现状
  spawn gateway `stdio:['ignore',…]`(gatewayProcess.ts:66) 无 EOF 耦合→崩溃孤儿；共享 gateway 跨编辑器「何时杀」无解。
  B＝per-window stdio app-server 随窗死；每编辑器/窗各自一个→跨编辑器无共享杀谁问题；network gateway 仅留 web/TUI（手动）。
- **接受每窗全运行时**（S4 资源论据证伪后裁决）：N 窗＝N 完整运行时（含各自 MCP 子进程），资源≈每窗 gateway−TCP；
  真实收益＝生命周期/无端口/跨编辑器独立，**不是省资源**。
- **接受跨窗 live 降级＋控制面降级**（S1）：owner 澄清 VS Code 同项目不开两窗；Codex 主列表 cwd-scoped（thread/list 带 cwd 实证）
  →B Sessions 列表按窗口项目 scoped，跨窗 pick 消解；余「窗＋Web UI/TUI」跨表面仅 durable replay（server.go:1466-1536）。
  **控制面**：app-server 取 `state.RunOwnerKindTerminal`(="tui", runrt.go:218)；跨进程转发门只认
  `Kind==RunOwnerKindGateway && InternalAddr!=""`(run_control.go:733、runrt.go:1904)→**Web UI/他副本不能
  steer/cancel/答审批窗口里的 run**（与今天 TUI run 一致）。owner 已接受；不建跨进程 live/控制同步。Phase 5 真机明示。
- **产品边界（owner 最新裁决，覆盖 S7 旧「显式提示」）**：插件不支持/没有的语义与功能＝**不显示任何入口任何 UI、
  当做不存在、用户无感**；**绝不提及 gateway、不引导用户使用 gateway**；插件与 gateway 视为**毫无关系的两个独立产品**。
  设置只原生化插件支持者；不支持者无入口（不做「需先启动 gateway」之类提示）。见「产品边界 purge 清单」。
- **插件＝独立于 TUI 和 web 的新 surface**（owner）：自有 surface 标识（SessionSource/turn.WithSessionSource="vscode"）、
  自定功能集（不支持＝无入口）；不是 web UI 的壳/代理，不继承 web-only 语义。
- **每窗后台服务**：app-server `EnableChannels:false`＋`EnableTelemetry:false`＋**EnableStandingWork:false（不 Bind cron）**；
  **插件完全没有 cron 功能、不显示任何 cron 入口、对用户透明无感**（owner 裁决；webview 隐藏全部 cron UI，Phase 4a）；
  IM 渠道入站、telemetry、cron/standing-work 调度均归手动 network gateway；reaper/sweeper CAS 安全则每窗、否则 DB lease 单 owner（Phase 1 核实）。
- **statusbar 保留**（B11）；**B2 customEditor＋B6 reviewDelivery 本期做**（Phase 4/5）。

## 产品边界 purge 清单（插件⊥gateway；不支持＝无入口无 UI；绝不提 gateway/不引导）

**contributes（editors/vscode/package.json）**：
- 删命令 `forebrain.openWebUiInBrowser`、`forebrain.enterGatewayToken`、`forebrain.reconnect`（**定一条：删命令，
  改宿主自动有界重启，无用户面入口**）；`forebrain.openPanel` 保留。
- 删设置 `forebrain.gatewayUrl`、`forebrain.autoStartGateway`；`forebrain.binaryPath` 保留但 description 重写为
  app-server 二进制路径（不提 gateway）；selectionTarget/includeDiagnostics/approvalNotifications 保留。
- 命令/设置/视图的 title/description（含 l10n）一律不出现 gateway 或引导语。

**宿主（Phase 3）**：删 `openWebUiAt`/`transport.openWebUi`/`webviewRpc` openWebUi case＋一切「在浏览器打开 Web UI/设置」UI；
删 token 梯子/enterToken（stdio 无 token）；connection-state/loading/错误/状态栏文案中性（插件/app-server），**不提 gateway**。

**webview（Phase 4a）**：不支持功能**无入口**——cron、batch 任务页、未原生化设置、跨窗 peer、任何 gateway-only 能力；
**cron/batch 会话本就不在列表**：`conversationsWhere`(session_store.go:1745-1750) `source IN ('','workshop')`＋
`project_type<>'batch'` 已排除；`handleChatSessions` source 参数白名单 ''/workshop(api_extra.go:1675-1681)、返回行**无 source 字段**
→**不做客户端 cron 过滤（死代码）**；Phase 4a 补回归「列表不含 cron/batch 会话」；cron 徽标(ThreadView originLabel)不可达归因于此；
**batchGate prop 驱动**：`showActions=false` 删 new-task/view-tasks CTA＋body 文案由插件 prop 传入（不提「任务页/gateway」，
如「后台跑批项目：这里不能发起对话。」），**不新增 locale key**（locales/index.ts 是 WIP 脏文件）；gate 本体保留；设置只原生化支持者。

**验收**：grep 插件产物（package.json/l10n/webview bundle/文案）无 gateway 引导；不支持功能零入口；真机用户无感。

## 目标架构

**app-server＝无服务监听、stdio 驱动的进程内 gateway router**。core 与传输壳分离：RunServeBlocking
(serve_run.go:37-272 全段)；TUI 共享 process.Open＋turn.New(notify.go:1686-1761，组装 ChatSession 非 gateway.Server)。
REST handler 是 core 薄壳（send→Core.Submit server.go:2711；sessions→SessionStore api_extra.go:1670；
projects→projectStore:7174；approval→ApprovalService.Decide server.go:333；steer/cancel→Controller run_control.go:117/372）。
Router 自定义(http_server.go:321-456)、ServeHTTP:417 只读 Path/Method、params context:438；**无 per-route 中间件**——
auth/rate-limit/access-log/WS/internal/channel 全在外层 ServeHTTPChain(controlplane.go:428-476)。
**stdio 直走 router.ServeHTTP 天然绕过 auth**；但绕过 chain 也丢 `/ws/chat`(Phase 2 独立 method)、`/internal/ws`＋
`/internal/run-op`(`state.RunOwnerKindTerminal` 不需要)、`gw.channelHandler`(→EnableChannels:false，渠道归手动 gateway)。

**webview/前端零改动限定 Phase 1–2**（transport.ts:139-236 通用管道；宿主白名单 12 方法 webviewRpc.ts:172-200）；
**Phase 3 只删传输缝入口**（transport.openWebUi/webviewRpc openWebUi case/宿主 openWebUiAt）；
**Phase 4a 起** webview UI/文案 purge＋scoped 列表（列表本身已排除 cron/batch，见 purge 清单）＋设置原生化＋batchGate 等改动。API 面＝api.ts REST verb 调用 **69–75**（取样模式 `api\.(get|post|put|patch|delete)<`=69；含 head/链式变体=75；
内联全算 144）＋sendJSON/raw URL 另计＋6 WS 入站 op＋run_event/13 legacy 出站；webview 实际调用子集未逐条核。
宿主只换 http/ws 后端；app-server 复用全部 handler。
**生命周期**：spawn 于 activate（stdio 全 pipe）；deactivate kill＋stdin EOF 自退(jsonrpc readLoop:216-222→shutdown:504-517)；
**宿主侧子进程死亡处理**（Phase 3）：child exit/crash→面板 connection-state 文档＋有界自动重启＋在途 RPC reject。
弃 gateway spawn/relay/connection/token 梯子（stdio 父子 pipe 无监听→弃 token 无越权；peer unix socket peer/server.go:350）。

## Commands you will need（真命令，冷读补）

| Purpose | Command | Expected |
|---|---|---|
| Go Step 1 | `PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/lsp -count=1` | ok（**Step 1 不含 pkg/appserver——Step 2 才创建**；pkg/gateway 经 pkg/pdf cgo，PKG_CONFIG_PATH＋fts5 **带上更稳**，缺 pdfium 机器实测不带亦 ok） |
| Go Step 2+ | 同上＋`./pkg/appserver` | ok |
| Go lint | `gofmt -l cmd pkg`（须空）＋`PKG_CONFIG_PATH=… CGO_ENABLED=1 go vet -tags fts5 ./pkg/gateway ./pkg/lsp ./cmd/forebrain`（Step 2+ 加 `./pkg/appserver`） | exit 0 |
| Go build | `PKG_CONFIG_PATH=… CGO_ENABLED=1 go build -tags fts5 ./cmd/forebrain` | exit 0 |
| 宿主门禁 | `cd editors/vscode && npm run typecheck && npm run compile && npm test` | 全绿（基线以实跑为准，不硬编码） |
| webview 门禁 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck && … test && … build` | 全绿 |
| web 门禁 | `cd frontend && corepack pnpm typecheck && corepack pnpm test` | 全绿；基线 **1664**＋新 |
| relay 冻结 | `shasum -a 256 editors/vscode/src/relay.ts` | `1f53fde3ec48eadc28d8059e5ad2f2b555feee1ab9ff683f9fff160fd0600939`（Phase 3 删需 owner 解冻） |

**预存 flake**：frontend 偶发 `SubagentConversation.test.ts` shiki mounted-hook 非零；单跑 11/11 绿＝预存，隔离复绿放行，不越界修。

## 评审发现处置表（自包含；B/S/N 编号集中定义）

| 编号 | 发现 | 处置 |
|---|---|---|
| B1 | lsp MaxMessageBytes=64MiB 常量 vs 50MiB 上传 base64≈66.7MiB 断整连接 | **选「参数化 lsp」路**：ConnOptions 加 MaxMessageBytes＋WriteStallTimeout（默认=现常量，lsp 行为不变）；appserver 传 128MiB＋stall off/大；>上限 body 分块/二进制侧信道。Scope 含 lsp 最小改 |
| S1 | 跨窗 live＋控制面丢 | owner 接受显示＋控制面降级（terminal kind，与 TUI 今天一致）＋Sessions scoped（Phase 4a） |
| S2 | replica 假地址/peer kind | app-server ReplicaKind=`state.RunOwnerKindTerminal`(="tui", runrt.go:218；replica.go:24-35 地址恒空)＋PeerSurface.Kind per-window |
| S3 | WS 抽象不足/dispatch 位置/auth | 抽象 duplex 含 WriteJSON/WriteControl(ping)/SetReadLimit/Deadline/PongHandler/Close(code)；/ws/chat 独立 method；auth 绕过第三 opts；泵在 handleChatWS(writeMsg:1426-1454) 非 wsevents |
| S4 | 资源论据证伪 | owner 接受每窗全运行时（Context） |
| S5 | Phase1 Verify 无靶 | 改现有 handler 回归(http_server_test/server_test)＋新组装等价测试 |
| S6 | WS op 保序/cancel | per-socket 串行队列＋独立 dispatch goroutine；rpcCancel→stdio cancel 通知→per-request ctx cancel（自接 OnNotify） |
| S7 | openWebUi 出口断 | **产品边界裁决**：删 openWebUi/一切 gateway 入口与引导；不支持＝无入口无 UI；设置只原生化支持者（Phase 3/4a，见 purge 清单） |
| S8 | 登录 1455/1457 跨窗抢 | 跨进程锁（DB/文件）；「无服务监听」措辞（login loopback 仍在） |
| N1 | TUI 引用不准 | 共享=process.Open+turn.New（非 gateway.Server） |
| N2 | relay 已死代码 | Phase 3 整体删（owner 解冻） |
| N3 | stdout 纯度 | appserver 不打 banner(opts.Out)；slog→stderr；宿主持续 drain 二进制 stdout |
| N4 | 验证数硬编码 | 改「全绿」 |
| N5 | 复用 lsp 论据 | B1 选参数化后重估：仍复用 tested Conn，仅加两选项 |
| 新3 | per-window 后台配置 | EnableChannels/Telemetry:false；**EnableStandingWork:false gate 落点＝server.go:820 AttachREST bindSchedulerTo＋agents_api.go:217 applyPrimaryAgent**（cron 无 nil 守卫，必须 gate；cron_service.go:101 Bind→Start）；**插件无 cron 功能/入口（webview 隐藏，Phase 4a）**；NoLaunchProject:true；SessionSource/ReplicaKind/PeerKind 显式；reaper/sweeper CAS 核实否则 DB lease |
| 新7 | 启动代价未度量 | Phase 1 记 **spawn→首 RPC** p50/p95（进程级）；Phase 3 补 **activate→首 RPC**（含扩展 spawn/握手）＋loading/connection-state 文案＋超时上限 |
| 新8 | cron「跳过 Bind」无落点/CRUD 收窄 | gate 见新3；插件无 cron 入口故 RunNow/「立即运行」不涉及（owner：插件不支持 cron） |
| 新5 | 宿主子进程死亡处理 | Phase 3：connection-state＋有界重启＋在途 RPC reject |
| 新6 | writeStall 30s 杀连接 | ConnOptions.WriteStallTimeout 参数化（appserver off/大）＋宿主 drain＋stall/exit 当可重启故障 |

## 395 留痕（Phase 4 继承，防重犯）

- **P-A**：folder 分支缺失目录归一 `session_directory_missing`（哨兵 ErrProjectRootMissing＋errors.Is 映射 409）。
  **排除理由**：其余 ValidateProjectRoot 策略拒绝（required/must-be-dir/home 哨兵）无共享词汇，通用裸消息通道是既定路径，
  新造码＋locale 超范围，不做。
- **P-B**：projectTarget basename split(/[\\/]/)（Windows）。
- **三代码修正**（399 细化时必须带）：① 绑定失败 fallback `targetFromFolder(root)` 保「locked⇒target 有值」（防 projectLocked 死锁）；
  ② `batchGate=isFreshChat&&batchTarget`、ComposerBar `v-show="!exitPlanPending && !batchGate"`（防藏已打开 batch 会话输入框）；
  ③ workspaceBindingRoot 按形状选 `path.win32`（含\无/）使 Windows 用例跨平台绿。
- 绑定/信任 Codex/多根单项目(root=workspace 文件目录、单根惰性/多根 eager)/batchGate/空窗 forceReuseWindow（已真机核实）。

## 分阶段 backlog

| Phase | 子计划 | 内容 | 依赖 |
|---|---|---|---|
| 1 | 396 spike | app-server stdio：core-server 抽取＋router dispatch＋B1 帧/大 body＋per-window 配置＋生命周期＋ReplicaKind | — |
| 2 | 397 | WS-over-stdio：抽象 duplex＋per-socket 串行＋cancel；6 op＋run_event/legacy；宿主 ws.* 改道 | 1 |
| 3 | 398 | 宿主后端全 swap；弃 gateway spawn/relay(解冻)/connection/token；原生集成改道；**子进程死亡处理**；跨窗降级；登录跨进程锁 | 2 |
| 4a | 399a | webview 395 留痕全继承（含三代码修正）＋Sessions scoped（**回归验证不含 cron/batch**）＋设置原生化＋**purge gateway 入口与文案**＋对齐 P4 小项 | 3 |
| 4b | 399b | **B2 customEditor（会话开编辑器 tab）＋B6 reviewDelivery**＋对齐 P4 大件（B1 原生 chatSessions、B10 sandbox 面等） | 4a |
| 5 | 400 | 全门禁＋真机（泄漏/绑定/多根/batch/跨窗/控制面降级/设置/customEditor/review）＋清理＋文档＋对齐 P5 项 | 4b |

## Phase 1（可执行 spike）

### Scope
- `cmd/forebrain/app_server.go`(新)＋root 注册；`pkg/gateway` 抽 core-server 构建（serve_run.go:37-272 全段，RunServeBlocking 改调，行为不变）；
  **显式配置**：EnableChannels:false、EnableTelemetry:false、NoLaunchProject:true、
  **ReplicaKind=`state.RunOwnerKindTerminal`(="tui", runrt.go:218，勿新造 kind)**、PeerSurface.Kind per-window、
  SessionSource="vscode"＋`turn.WithSessionSource("vscode")`（**插件＝独立于 TUI/web 的第三 surface**）。接缝点名：
  `turn.Surface` 加 `SurfaceVSCode="vscode"`(pkg/turn/model.go:142-144)＋`memory.SessionSourceVSCode`(jobs.go:36-37)；
  **"vscode" 是 surface 标识，绝非 chat-session-create 请求 `source` 字段**（该字段白名单 ""/workshop，
  api_extra.go:1492-1499，传 "vscode" 会 400）。**已核实事实**：`WithSessionSource` 只影响会话 ID 前缀
  (service.go:242-243→session.go:53-59 `state.NewID`, id.go:68-71 sanitizePrefix)，**不写** fb_sessions.source；
  `OpenOptions.SessionSource` 现无读者(open.go:118/:629)＝惰性标识；插件会话 source='' 故对 conversationsWhere 可见。
  **EnableStandingWork:false gate**：`pkg/gateway/server.go:820`(AttachREST bindSchedulerTo)＋
  `pkg/gateway/agents_api.go:217`(applyPrimaryAgent rebind) 两处按 builder 选项跳过（cron 无 nil 守卫）；
  reaper/sweeper CAS 核实（否则 DB lease 单 owner）。**Scope 含 server.go/agents_api.go（改前 peer_send 协调并行 agent）**。
- `pkg/lsp/jsonrpc.go` **最小改**：ConnOptions 加 MaxMessageBytes＋WriteStallTimeout；**ReadMessage 包级写死
  MaxMessageBytes(:16/:85-109)→改 `readMessage(r,limit)`/conn 方法**使 per-conn 上限生效；
  WriteStallTimeout 默认**仍读包变量 writeStallTimeout**（测试会改它，jsonrpc_test.go:439-441），lsp 行为/测试不变。
- `pkg/appserver`(新)：stdio dispatch（router.ServeHTTP 合成 Request＋Recorder）；传 128MiB＋stall off/大；
  >上限 body 分块/侧信道；stdout 仅协议帧；stdin EOF→exit；SIGTERM→exit。
- 测试：dispatch(GET /api/v1/projects)、50MiB multipart/下载不炸、EOF/SIGTERM、组装等价＋现有 handler 回归、lsp 选项默认不变回归。
- **Out**: WS(2)、宿主 swap(3)、webview(4)、network gateway 行为(不变)。

### Steps
1. 抽 core-server＋显式配置＋ReplicaKind/PeerKind；RunServeBlocking 改调。
   **Verify**: **Go Step 1 命令**（`./pkg/gateway ./pkg/lsp`，不含 appserver）ok（gateway 回归＋新组装等价）；gofmt/vet 净。
2. lsp ConnOptions 两选项（默认不变）＋appserver 帧/大 body＋stdout 纯度。
   **Verify**: `go test -tags fts5 ./pkg/lsp ./pkg/appserver` ok（lsp 默认回归＋50MiB 不炸＋stdout 纯）。
3. cmd 注册＋spawn 契约（stdio 全 pipe）。**Verify**: build；echo 请求|app-server 回响应。
4. 生命周期单测（父死 EOF→exit；SIGTERM→exit；reaper/sweeper CAS 或 lease）。**Verify**: 定点 ok。

### Phase 1 Done
- [ ] **脚本化 e2e**（spawn app-server→send 请求→assert 响应→kill，机器可判定）绿；50MiB 不炸；EOF/SIGTERM 绿；gateway/lsp 回归绿；stdout 纯；gofmt/vet 净。
- [ ] **启动代价度量**：记录 **spawn→首个 RPC 成功** p50/p95（进程级：process.Open DB/migrations/组装＋MCP spawn；Phase 1 宿主未 swap，无 activate 可测），留痕作 Phase 3 超时上限依据。
- [ ] **cron 不启动断言**：app-server 进程 `fb_cron` tick/调度器不启动（EnableStandingWork:false gate 生效，含切 agent 路径）。

## Phase 2–5（设计级，到达时细化）
- **397 WS**：抽象 duplex(ReadMessage/WriteMessage/WriteJSON/WriteControl(ping)/SetReadLimit/Deadline/PongHandler/Close(code))；
  network 裹 gorilla、stdio 映射 ping/deadline/close-code；/ws/chat 独立 method；auth 绕过 opts 变体；per-socket 串行＋cancel 映射。
- **398 宿主 swap**：webviewRpc http/ws→stdio；删 gatewayProcess/connection/relay(解冻)/token；sessionSocket/approvals/deliverables/gateway.ts 改道；
  **子进程死亡处理**（connection-state＋有界重启＋在途 RPC reject）；**启动窗口期 loading/connection-state 文案＋超时上限**＋
  **activate→首 RPC 度量**（含扩展 spawn/握手，补 Phase 1 进程级数据）；跨窗降级落实；登录跨进程锁。
- **399a webview 基础**：395 留痕全继承（含三代码修正，**batchGate 删 openWebUi CTA＋plugin 文案不提任务页/gateway**）＋
  Sessions scoped＋设置原生化（不支持者无入口）＋**purge gateway 入口/文案**＋
  **cron 全无感：无入口＋回归验证列表不含 cron/batch（SQL 已排除，非客户端过滤）**＋
  对齐 P4 小项（B4 followUpQueueMode、B5 composerEnterBehavior、B7 openOnStartup、B8 localeOverride、B12 减 native 模态、
  B14 newChat 键位、B15 menus、B17 命名）。
- **399b webview 大件**：**B2 customEditor（会话开编辑器 tab）＋B6 reviewDelivery**＋B1 原生 chatSessions provider＋
  B10 sandbox 三档面。owner 裁决本期做；399a 先、399b 后。
- **400 收口**：全门禁＋真机泄漏/绑定/多根/batch/跨窗/控制面降级/设置/customEditor/review 取证＋
  **purge 验收（grep 插件产物 package.json/l10n/webview bundle/文案无 gateway 引导；不支持功能零入口）**＋
  relay 解冻删＋docs＋README＋对齐 P5 项（B3 CodeLens、B9 NUX）。

## Codex 语义对齐清单（剩余差异；contributes＋bundle 实证）

已裁决/在计划：A1 stdio per-window；A2 信任 Codex；A3 Sessions scoped。
| # | 点 | Codex 证据 | forebrain 现状 | 归属 |
|---|---|---|---|---|
| B1 | 原生 chatSessions provider | registerChatSessionItemProvider＋contributes.chatSessions | 自绘 sessionsList | P4 |
| B2 | 会话开编辑器 tab | customEditor chatgpt.conversationEditor/openai-codex:/** | 仅侧栏 | **P4 本期** |
| B3 | TODO CodeLens implement | commentCodeLensEnabled＋implementTodo | 无 | P5 |
| B4 | followUpQueueMode＋键位 | 设置 queue vs steer | webview disposition | P4 |
| B5 | composerEnterBehavior | 设置 | 固定 | P4 |
| B6 | reviewDelivery | /review inline vs 独立 | 无 | **P4 本期** |
| B7 | openOnStartup | 设置 | 无 | P4 |
| B8 | localeOverride | 设置 | navigator | P4 |
| B9 | NUX onboarding | nux(43)＋dump/reset | 无 | P5 |
| B10 | sandbox 三档面 | read-only/workspace-write/danger-full-access | profiles/preset | P4 |
| B11 | statusbar | Codex 无 | 有 | **保留（owner）** |
| B12 | 减 native 模态 | 仅 1 warning | approvalNotifications native | P4 |
| B13 | 弃 SecretStorage | 不用(CLI owns) | token 梯子 | P3 自然对齐 |
| B14 | newChat 键位 | ctrl+n | 无 | P4 |
| B15 | menus | editor/title＋webview/context＋chatSessions/newSession | editor/explorer/context | P4 |
| B16 | theme 机制 | 无 onDidChangeActiveColorTheme | push(已验证) | 低/保留 |
| B17 | selection 命名 | addToThread/addFileToThread | askAbout* | P4 |
| B18 | grammars/languages | contributes **codex-rules**（语言/grammar，非输出高亮，bundle 实证） | shiki | 低/可选 |
| B19 | WSL/remote | deprecated→WSL ext | 待察 | 低 |

## 验证留痕（reviewer「未能验证」项已由执行者本轮核实）

- **Phase 2–5 锚点**：notify.go:1687-1761＝TUI process.Open(LaunchDir/ExactLaunchRoot/SessionSource=memory.SessionSourceTUI/
  **ReplicaKind=state.RunOwnerKindTerminal**)＋turn.New＋env.NewRunExecutor——**app-server 配置的直接先例**；
  login_api.go:60-63＝loopback 1455/1457 固定资源＋errAuthLoginInProgress 进程内互斥；peer/server.go:349-350＝net.Listen("unix")；
  wsevents.go:56-75＝legacy op→canonical event 转换（live op 跳过），**非出站泵**；server.go:1466-1480＝run-event binding/
  sessionOwned（durable replay 区）。
- **Codex B 项（读装机 bundle/package.json 实证）**：registerCodeLensProvider({scheme:"file"}) gated commentCodeLensEnabled(默认 true)；
  openOnStartup gated；grammars/languages＝codex-rules；chatSessions provider/customEditor/sandbox 三档/无 statusbar/无 SecretStorage
  前轮已实证。B1–B19 证据均执行者自读，非沿用 reviewer。
- **forceReuseWindow**：执行者真机探针已验证（installed 探针＋唯一目录、空窗原地变文件夹窗计数 +1；探针已卸载、窗口恢复），
  **非沿用 reviewer 未验证结论**；复跑配方见 Maintenance/真机证据。
- **REST 口径**：api.ts verb 调用 69–75（模式 `api\.(get|post|put|patch|delete)<`=69、含 head/链式=75、内联全算 144；
  替掉 explore ≈90 估算，取样模式写明）。

## STOP conditions
- core/router 无法分离；WS 无法抽象；network-only 污染渗入 router；**B1 帧/大 body 未解不固化帧**；EOF 不退出；stdout 杂散。
- reaper/sweeper 非 CAS 且无 lease→STOP；S2 replica kind 未定；S1 降级被推翻。
- 门禁红在未触碰文件→peer 协调；relay 解冻需 owner。
- **并行协调**：forebrain-harness-59/78d3 正删 gateway 跨进程/跨会话 peer 与 replica 转发（仅留同进程同会话主子代理 peer）。
  396 的 terminal-kind/无转发/EnableChannels:false 与其同向；Phase 1 动 serve_run/replica/peer 前先 peer_send 协调、
  reconcile 其落地（若 LiveReplicaPeers/internal 转发已删，396 引用随之简化）；冲突→STOP。

## Maintenance notes
- 395 gateway 修复若已实施，Phase 3 退场；裁决语义 399 继承（含三代码修正）。
- relay 已死代码 Phase 3 删（解冻）。跨编辑器各插件同 stdio 契约各自 spawn。
- 每窗全运行时＋渠道/telemetry/cron 调度归 network gateway（owner）；statusbar 保留；B2/B6 本期。
- **产品边界**：插件⊥gateway⊥TUI/web（独立第三 surface，SessionSource="vscode"）；不支持＝无入口无 UI；
  插件产物（contributes/l10n/文案/bundle）零 gateway 提及/引导；cron 无入口；batchGate 无浏览器 CTA。
- 评审重点：router/listener 分离回归、WS 抽象、stdio 帧/大 body/写停顿、EOF＋宿主死亡处理、network-only 隔离、
  replica/peer kind、弃 token 安全、登录跨进程锁、设置原生化、customEditor/review。

## Implementation Status

- **Verdict: APPROVE（全阶段 Phase 1–5 完成）**。tech lead 逐阶段亲跑复核；修订轮：P1 rev1（出站 outbox）、P2 rev1（预存跨日 flake）、4a rev1（forceReuseWindow+P4 小项）、4b rev1+rev2（B10 UI／B1 实证不可行）。
- **Worktree/branch**: `.worktrees/vscode-codex-model-rewrite` / 同名（保留，未删）。
- **Executor**: meituan/LongCat-2.5。commits：`fb7d8566`(P1) `ced64568`(P1rev) `a09564d2`(P2) `5be15aae`(P2rev/flake) `4469c172`(P3) `a643c806`(4a) `38afc5c5`(4arev) `23d6612d`(4b) `4fda6e10`(4brev1) `9bbb83c6`(4brev2) `c8d3ca2d`(P5)。父 `9cfe24ad`（tech lead 按 owner 授权提交的 WIP）。
- **落地（owner 授权「收口和落地完整计划」）**：`git merge --no-ff` 入 dev ＝ **`2d7c6f14`**（与 dev 新提交 `3d3ee872` 零重叠；主树他人 3 个脏文件保留）。post-merge 主树亲跑：`go build -tags fts5 ./...`＋vet（含 pkg/tui）ok、宿主 91/90/0fail、webview 73/73、frontend typecheck ok。未 push。
- **任务状态**：Phase 1/2/3/4a/4b/5 全 **done**。B2 customEditor、B6 reviewDelivery、B10 三档 sandbox、P4 小项（B4/5/7/8/12/14/15/17）均落。**B1＝平台不可行**（公共 @types/vscode ≤1.146 无 registerChatSessionItemProvider/chatSessions API；Codex 走 proposed/internal）→ owner 裁决删死 contributes＋探测，已删。
- **亲跑验证（逐阶段，worktree＋post-merge 主树）**：Go 八包 test ok（gateway/lsp/appserver/config/turn/run/state/cmd）；50MiB 入站/出站 round-trip；EOF/SIGTERM/dispose 无孤儿（pid ESRCH）；**真机 SIGKILL 扩展宿主→app-server 子进程 2s 内退出**（stdin EOF 耦合）；WS op 保序/run_event 流式/cancel；race ok；cron 不启动（含切 agent）；登录跨进程锁；宿主/webview/frontend 门禁全绿；purge grep 插件产物零 gateway。
- **启动代价**：进程级 spawn→首 RPC p50≈40.5/p95≈61.3ms（冷启 862ms）；activate→首 RPC p50=64/p95=1171ms；START_TIMEOUT_MS=30s 余量充足。
- **已记录偏差**：分块/侧信道未做（参数化 128MiB 上界，>128MiB 断连留后续）；WriteStallTimeout=10min「大」非 off（rationale 注释＋测试）；stdio 裸 router 绕过 chain 限流/日志/CleanSlash（设计如此）；B1 平台不可行删声明；customEditor 用 readonly provider（会话非文件）。
- **遗留／需 owner 目视**（本环境为避免捕获他人窗口未截屏）：pill 锁定／多根单项目／batch gate／空窗自动开文件夹／customEditor 页签／review inline+separate／沙箱三档／reload 有界重启 的 UI 目视确认。进程级泄漏已真机取证。另观察：SIGKILL 扩展宿主后该窗扩展不自动重激活（onStartupFinished 不重放），reload/重开恢复——VS Code 行为，已记录。
- **并行协调**：59/78d3 删 gateway 跨进程 peer（pkg/process+state，与本计划零重叠）；b0 修 fake_provider harness（scripts/acceptance，零重叠）；均 peer_send 通告。