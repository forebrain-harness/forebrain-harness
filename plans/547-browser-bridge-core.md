# Plan 547: 浏览器桥接核心——native-messaging host、harness 端点、安装器与三个 `browser` 工具

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

## Status

TODO（P1 / L / HIGH；基线 `dev` `545076c0`——首稿写于 `2cd03eca`，其间提交对 in-scope 路径只带来行号漂移（`pkg/run/capture.go:41` 多一个 `enum=` tag、`pkg/run/subagent.go` +25/−6、`pkg/safety/permission_types.go` +7/−4），不触及本计划任何摘录；`go test ./pkg/architecture` 在 HEAD 通过（run 14 / process 21 未变）；工作树对 in-scope 文件干净）

**漂移检查（任何一步之前）**：

```bash
git diff --stat 545076c0 -- pkg/run pkg/safety pkg/turn/approval.go pkg/config pkg/process pkg/architecture/cache_test.go pkg/home cmd/forebrain pkg/tui/overlays.go pkg/tui/overlays_test.go pkg/tui/notify.go pkg/tui/tool_header_test.go pkg/gateway/serve_run.go pkg/appserver/appserver.go pkg/tool/header_parts.go frontend/src/lib/approvalGates.ts editors/vscode/src/approvalText.ts go.mod
git status --porcelain -- pkg/browser
```

期望：第一条为空或只有行号漂移（内容不一致才是 STOP）；`pkg/browser` 目录在基线上不存在（`git status` 对它无输出）。

## Why

owner 要求 forebrain harness 具备**操作浏览器**的能力（2026-12-20：「参考 MiniMax Code 浏览器扩展（mcode.cn）、gemini-computer-use-extension、SawyerHood/computer-use-extension、fortil/zcode-for-chrome，forebrain harness 需要一个自己的 computer use 插件」；裁决：**不计工作量与成本，只看架构是否最优、性能与用户体验是否最优、能力是否最强**；`pkg/run` 的扇出上限可按设计需要提高）。

四个参考归为三种架构，只有一种适合 forebrain：

| 参考 | 大脑在哪 | 扩展↔大脑 | 结论 |
| --- | --- | --- | --- |
| MiniMax Code 扩展（本机 Chrome 已装 v0.8.7，ID `dikdibhbmegbieeigjacifcjdockofko`） | CLI | **native messaging** `com.minimax.mcode_browser` ↔ 本机 bridge；`chrome.debugger`（CDP）做可信输入与截图；DOM 快照 `[ref]` 寻址；每对话一个后台标签页组；登录墙交还用户 | **采用**（传输、CDP、快照、标签页组、handover） |
| fortil/zcode-for-chrome（`e7d9966`） | Node MCP server | 回环 WebSocket 127.0.0.1:8765–8785 轮询 + token；offscreen 文档保活；22 工具；`[eN]` ref（snapId 作用域，STALE_REF）；受保护页/blockedHosts/总开关 | **采用**其策略层与 ref 模型；传输不用（见下） |
| SawyerHood、OmkarSavant | 扩展内自带 agent 循环，直调 OpenAI/Gemini computer-use 专用模型 | 无 | 不适用：大脑必须在 harness 里、必须兼容任意模型（GLM/Kimi/DeepSeek/MiniMax 不擅长坐标点击） |

**传输选 native messaging 而非回环 WebSocket 的理由**（owner 口径：架构/安全/体验最优，不计工作量）：

1. 安全模型更强：Chrome 按 host manifest 的 `allowed_origins` 只放行本扩展，没有本机 TCP 端口、没有可泄露的 token；zcode 自己的 README 承认 WebSocket 方案「Origin 可被任何本机进程伪造，只能靠 token 封口」。
2. 体验更好：`forebrain browser install` 一次安装，之后 Chrome 自己拉起 host、自己重连；不用在 popup 粘 token，也不用每 2 秒探测整段端口。
3. 与 forebrain 既有架构同构：`pkg/peer`（`pkg/peer/doc.go`）已经是「本进程监听 Unix socket + 注册目录记录 + pid 存活判定 + 对端凭据」的本地 IPC 模型；浏览器 host 只是一个由 Chrome 拉起、把 stdio 接到在线 harness 端点上的薄中继。
4. 不触发 macOS 防火墙「接受传入连接」弹窗（TUI/gateway/app-server 进程不监听 TCP）。

Chrome 官方约束（已核实，developer.chrome.com/docs/extensions/develop/concepts/native-messaging，2026-09-16 版，原文：「The maximum size of a single message from the native messaging host is 1 MB, mainly to protect Chrome from misbehaving native applications. The maximum size of the message sent to the native messaging host is 64 MiB.」）：host→Chrome 单消息 ≤ **1 MB**、Chrome→host ≤ **64 MiB**（截图走 Chrome→host，不受 1 MB 限制）；`path` 在 macOS/Linux 必须绝对路径、Windows 可相对 manifest 目录；macOS 用户级 manifest 在 `~/Library/Application Support/Google/Chrome/NativeMessagingHosts/<name>.json`，Linux `~/.config/google-chrome/NativeMessagingHosts/`，Windows 注册表 `HKCU\Software\Google\Chrome\NativeMessagingHosts\<name>` 默认值＝manifest 路径；`connectNative` 的 host 进程随 port 存活，argv[1] 是调用方 origin；**host 由 Chrome 以 GUI 环境拉起，没有 shell 的 `FOREBRAIN_HOME`**（评审修正 B3）——所以安装器在 host link 旁写一个 home 标记文件，host 从它解析 home（见 Step 5）。

本计划交付 **Go 侧全部**（新包 `pkg/browser`、三个模型侧工具、审批接线、配置、CLI、三表面启动），用一个**假扩展**（讲同一协议的测试进程）验证；真扩展、打包与真机验收是 [550](550-browser-chrome-extension.md)。

## 架构定稿（两份计划共用）

```
harness 进程（TUI / gateway / app-server，经 pkg/process 启动）
  └─ pkg/browser.Service：监听 <$FOREBRAIN_HOME>/run/browser/<pid>.sock（0600，校验对端 uid；
     Windows 临时方案＝回环 TCP + 记录里的随机 token），写注册记录 <同目录>/<pid>.json
  └─ pkg/run 工具 browser / browser_act / browser_evaluate → Deps.Browser.Call(...)
Chrome（每个装了扩展的 profile）
  └─ 扩展 service worker：chrome.runtime.connectNative("com.forebrain_harness.browser")
       └─ Chrome 拉起 <home>/browser-extension/bin/forebrain-browser-host（指向本二进制的 symlink/硬链接；
          argv[0] 基名分发进 host 模式）—— 纯中继：每 2s 扫注册目录，连上每个在线 harness；
          request 按 id 路由回原 harness；hello 广播到所有 harness；stdout 只写协议帧
```

- **协议 v1**（NDJSON over Unix socket；host↔Chrome 用 native-messaging 长度前缀帧；两边同一 JSON）：
  - `host` hello（host→harness，连上即发）：`{"type":"host","protocol":1,"host":"forebrain-browser-host","version":"…","pid":N}`
  - `hello`（扩展→host→每个 harness）：`{"type":"hello","protocol":1,"extension":{"version":"0.1.0","chrome":"<userAgent>","profile":"default","id":"<扩展 id>"}}`
  - `hello_ack`（harness→host→扩展；每个扩展 hello 只转发第一个）：`{"type":"hello_ack","protocol":1,"harness":{"version":"…","pid":N,"cwd":"…","surface":"tui|gateway|app-server"}}`
  - `request`（harness→host→扩展）：`{"type":"request","id":"<uuid>","session":"<conversation id>","sessionTitle":"…","tool":"<扩展侧工具名>","args":{…},"timeoutMs":15000,"profile":"default"}`（`sessionTitle`/`profile` 可省）
  - `response`（扩展→host→harness）：`{"type":"response","id":"…","ok":true,"result":{…}}` 或 `{"type":"response","id":"…","ok":false,"error":{"code":"…","message":"…","hint":"…"}}`
  - `ping`/`pong`（harness↔host，30s 一次，仅保活）。
  - `bye`（host→harness，Chrome 侧 stdin 关闭时发一次；Service 收到后关闭该连接并让 pending 以 `NOT_CONNECTED` 失败；**从不**发给 Chrome）。
  - **信封与 args（评审修正 M9/M10）**：`session/sessionTitle/timeoutMs` 是信封字段，扩展从 `req.*` 读、不从 `args` 读；`args` 一律驼峰（完整「模型 JSON → 线上参数」表见 Step 8.2）。
  - 错误码：`NOT_CONNECTED EXT_NOT_CONNECTED EXT_DISABLED PROTECTED_PAGE BLOCKED_HOST HOST_CHANGED TAB_NOT_FOUND ELEMENT_NOT_FOUND STALE_REF TIMEOUT DEBUGGER_UNAVAILABLE EVAL_DISABLED INVALID_PARAMS CAPTURE_FAILED NO_HISTORY JS_DIALOG INTERNAL`。
- **模型侧工具面**（按风险类别切三刀；每条都进 cached prefix，但窄 schema 对弱模型更可靠——zcode 22 工具、MiniMax ~20 工具都证明细 schema 的价值；capture 工具的「一工具多 mode」约定保留在每个工具内部的 `action` 枚举上）：
  - `browser`（只读，**永不审批**）：`status | tabs | snapshot | locate | read_text | screenshot | wait_for | console_logs | network_log | page_health`
  - `browser_act`（改动，**按 `domain:<host>` 规则审批**，可「不再询问 <host>」——`accept_and_remember` 写入 local settings、持久；没有「本会话」选项）：`tab_open | tab_activate | tab_close | tab_adopt | navigate | click | hover | type | fill_form | press_key | scroll | upload | dialog | handover | done | clear_site_data`
  - `browser_evaluate`（页内 JS，**每次都问**、不能记忆规则；`agents.defaults.browser.allow_evaluate: false` 可整体关闭）
- **审批模型**（评审修正 B1/M5/M7/M9/M10——审批边界是 `pkg/run/permissions.go:46-128` 的**通用中间件**，不是工具内闸门；引擎对未登记 kind 一律 `default_ask`，`pkg/safety/engine.go:137-170`；所以三处必须同改，缺一处就是「只读工具每次都问 / never 无效 / 记忆规则永远匹配不到」）：
  - `browser`（只读）：登记进 `pkg/safety/engine.go:481 approvalFreeTools`（先例 `capture`/`peer_*`，提交 `bfea5cab`：操作员写的 deny/ask 规则仍先生效，其余任何预设下都不问）。
  - `browser_act`/`browser_evaluate`：登记进 `pkg/run/permissions.go:434-453 toolOwnsApprovalProtocol`（先例 write_file/edit_file/user_interaction：Allow/Deny 规则仍由中间件 `:58-100` 先判，之后由**工具自有闸门**发问——中间件看到的 payload 没有 url，不可能生成正确的 `domain:` 规则）。工具闸门在 `tab_info` 解析出目标 URL 后**重新评估规则**：`r.evaluateToolPermission(sessionID, "browser_act", {"url": url, "action": action})` → Deny 用 `formatPermissionDenyError`；Allow 直接放行不调 hook；其余才 `hook(ctx, "browser_act", {"action","url","tab_id","summary","rule_content":"domain:<host>"})`。`browser_evaluate` 同法用 `{"expression","url"}` 评估（操作员显式 allow 规则被尊重），默认总是问。
  - 「不再询问」的真实语义（评审修正 M5）：`accept_for_session` 对非 file/非 MCP kind 直接拒绝（`pkg/turn/approval.go:566-571`、`pkg/tool/permissions.go:531-537`）；本工具族唯一可记忆形式与 WebFetch 相同——`accept_and_remember` → `DestinationLocalSettings`（持久，`approval.go:573`、`rememberAvailable :653`），文案是「不再询问 <host>」而不是「本会话」。需要 `pkg/safety/permission_types.go:779 BuildApprovalDecisionOptions` 加 `case CanonicalToolName(…)== "BrowserAct" && PrefixRuleContent != ""` → `{Accept, AcceptAndRemember, Cancel}`，否则 TUI/web/VS Code 都不出现记忆按钮（选项完全由服务端 `AvailableDecisions` 决定，`pkg/tui/overlays.go:252-283`、`pkg/turn/approval.go:821`）。
  - 闸门集合（评审修正 M7）：`tab_open(有 url) | navigate(url) | tab_adopt | click | hover | type | fill_form | press_key | scroll | upload | dialog | clear_site_data`。目标 URL：`tab_open/navigate{url}` 用 `url`；`clear_site_data` 用 `"https://"+domain`；`navigate{back|forward|reload}` 与其余动作先 `tab_info{tabId}` 取 `{url,host}`。请求信封/args 带驼峰 `approvedHost`，扩展执行前校验 host 未变（变了回 `HOST_CHANGED`，工具报错让模型重试＝重新审批）。不问的：`tab_activate/tab_close/handover/done`、`tab_open` 无 url。
  - `approval: never`：`browser_act` 全部不问（只有 `toolOwnsApprovalProtocol` 登记后这条路才存在）；`browser_evaluate` 不看 `approval`，永远问（除非 `allow_evaluate:false` 整体拒绝）。登录/验证码墙由扩展识别并在结果文本里给出 `NEEDS_HUMAN` 指引，模型用 `handover` 把标签页切到前台。
- **扩展 ID 钉死**（manifest `key`，`allowed_origins` 依赖它）：公钥（base64 DER，单行）`MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA5AjAl/M5u57gyK3yF8ePZe4EKlhMkz/L+XCcip5T4Mw18J3I04gk6h6wbZC+ruIpM4eiXjtLn/rBkQBnK14aY141pHhk7hMMP6+NZuNKlm+nZmJ6yz2gvxOUGhkne6PY5FevJ6/vGfR/OyKEGg0DBJ2njZhsvURXKbNRExiXanh/YRub6axiQ0Mi5Hkc9gVFb4chBZI1RD4CmKhYAIpjeTrLgpu5A76fDl+jO8BhJHGtkwLo/0UeFlEB1ZTgl7xHSZLGz/M72uTilxg6+LmnYBU8fT7lbYYlrUlHDIBk/aO8xYv2D0HA4VSPDGYl/OD5Za5rcTd6DEIxFGHdWcZK7QIDAQAB`，对应扩展 ID **`offdaengnilonmdlhojbjjcbnkgigaji`**（算法：公钥 DER 的 sha256 前 16 字节，每个 hex 位映射 `0-9a-f → a-p`；本计划 Step 5 的 `ExtensionID` 用它做测试向量）。私钥不入库，owner 保管（本会话已放 `~/.forebrain/keys/forebrain-browser-extension.pem`）。**553 的前置裁决（owner「必须上架」）**：Chrome Web Store 的官方流程是上传 ZIP、由商店生成密钥，身份大概率不是这把自带密钥——553 Step 0 用草稿上传探明商店分配的 Item ID 后，若不同则把商店公钥回填到本段、manifest `key` 与 `TestExtensionIDMatchesPinnedKey` 的向量（553 Step 0.2 列出全部五处）；`ExtensionID` 默认值、`allowed_origins` 自动跟随。私钥 `~/.forebrain/keys/forebrain-browser-extension.pem`（PKCS#1）仅 553 Step 0.3 自带密钥路线需要（且须临时转 PKCS#8），商店密钥路线下它不是发布身份。

## Current state

执行器需要的全部事实（均已对基线 `545076c0` 逐行核实；个别行号因并行会话的提交漂移，以符号名定位、内容不一致才是 STOP）：

- **工具注册先例**：`pkg/run/capture.go:91-126` `RegisterCaptureTool(a tool.ToolAdder, st *tool.State, r *Runner) error`——`llm.NewTool(name, desc, func(ctx, in *Input) ([]llm.ContentPart, error))` → `st.Register(a, t)` → `st.RegisterToolMeta(event.ToolMeta{Name, Description, Category:"session", Destructive:true, InterruptBehavior:"interrupt", InputSchema})`；调用点 `pkg/run/runner.go:1359-1360`：
  ```go
  _ = RegisterSkillTool(a, r.tools)
  _ = RegisterCaptureTool(a, r.tools, r)
  ```
  文件头注释（`capture.go:4-9`）说明为何放 `pkg/run`：`pkg/tool` 生产文件数封顶（`pkg/run/capture_test.go:412-426` 钉死 **37**，多一个即 FAIL）。
- **图片回传**：`pkg/run/capture.go:194-217` `captureParts`——`st.ImageInputRefusal(ctx)` 非空即拒绝（模型无视觉），否则 `llm.ImagePartWithin(path, "image/png", data, 0)` 走产品图片预算，`tool.CaptureToolOutput(ctx, tool.ImageReadOutput(path, path, res))`，返回 `[]llm.ContentPart{llm.Text(note), part}`。截图落盘目录 `r.captureDir()`（`capture.go:131-133`）＝`<state root>/state/capture`。
- **审批接线**（`pkg/tool/web_tools.go`）：`WebFetchPermissionRuleContent(raw)` 返回 `"domain:"+host`（`:110-120`），`WebFetchPermissionPayload`（`:122-128`）返回 `{"url","rule_content"}`；门在 `:247-262`：
  ```go
  if hook := st.ActionHook(); hook != nil && gated {
      if ApprovedActionIDFromContext(ctx) == "" && !PolicyApprovedFromContext(ctx) {
          payload := WebFetchPermissionPayload(u.String())
          id, ok, err := hook(ctx, "web_fetch", payload)
          if err != nil { return "", err }
          if ok && id != "" {
              return "", &RequiresActionError{ActionID: id, ActionKind: "web_fetch", ToolName: "web_fetch", ToolInput: in}
          }
      }
  }
  ```
- **审批边界是通用中间件**（评审修正 B1，承重）：`pkg/run/permissions.go:46-128`——每个工具调用先 `GuardTool` → `evaluateToolPermission(sessionID, name, payload)`（payload＝模型原始参数 + 注入的 `category`）→ Deny 即拒；`ApprovedActionIDFromContext` 非空则带 `WithPolicyApproved` 放行；Allow 同样带 `WithPolicyApproved` 放行（`:93-100`）；其余（引擎对未登记 kind 的 `default_ask`，`pkg/safety/engine.go:137-170`）**通用地** `r.actionHook(ctx, name, payload)` 并抛 `RequiresActionError{ActionKind: name}`——除非 `toolOwnsApprovalProtocol(name)`（`:434-453`：只列 write_file/edit_file/user_interaction/enter_plan_mode/exit_plan_mode/skill_publish；**web_fetch 不在其中**，`web_tools.go:247` 的闸门在生产里是不可达的防御代码）。免问表 `approvalFreeTools`（`engine.go:481-485`：capture、list_usable_models、peer_list、peer_send）。评审探针实测：`browser{"action":"snapshot"}` 若不登记，中间件在工具体之前就返回 `approval required for "browser"`，且 `BuildApprovalDecisionOptions` 对未知 kind 只给 `[accept cancel]`。
- **「不再询问」的真实语义**（评审修正 M5）：`pkg/turn/approval.go:566-571` `accept_for_session` 对非 apply_patch/非 MCP/非文件工具直接报错；WebFetch 唯一可记忆形式是 `accept_and_remember` → `DestinationLocalSettings`（`:573`，`rememberAvailable :653-667` 只在这个分支生效）；TUI 文案 `pkg/tui/overlays.go:278-281`「Yes, and don't ask again for <host>」、web `frontend/src/locales/index.ts:2198`「不再询问 {host}」。可记忆选项由服务端决定：`pkg/safety/permission_types.go:779 BuildApprovalDecisionOptions`（WebFetch 走 `:807` 附近的 Prefix 分支），客户端只渲染 `AvailableDecisions`（`pkg/tui/overlays.go:252-283`、`pkg/turn/approval.go:821`）。
- **审批的规则侧**（按 kind 的三处映射，新 kind 必须同步，否则规则匹配不到、也无法记忆）：
  - `pkg/run/permissions.go:698-731` `permissionInput(kind, payload)`：`web_fetch` 取 `payload["url"]`、`web_search` 取 `payload["query"]`，其它 kind 落到 JSON 兜底；`permissionToolNameFor`（`:684-696`）→ `permissionToolName`（`:634-640`，只把 shell 映成 Bash）。
  - `pkg/safety/permission_rules.go:336-360` `canonicalToolAliases`（`"web_fetch": "WebFetch"` 等）；`:273-296` `WebFetchRuleMatches`（`domain:<host>` 与 `domain:*.host` 通配）；`:311-318` `isWebFetchTool`；**唯一的匹配入口** `pkg/safety/engine.go:337-338`：
    ```go
    if isWebFetchTool(toolName) {
        return WebFetchRuleMatches(content, input)
    }
    ```
  - `pkg/safety/runtime.go:603-612` `BuildToolApprovalSuggestion` 的 `WebFetch` 分支：`ExactRuleContent = u`、`PrefixRuleContent = "domain:"+host`；`:637-651` 默认分支把整个 JSON 当 exact。
  - `pkg/turn/approval.go:653-667` `rememberAvailable`：只有 `mcp__*`、`WebFetch`（有 Prefix）、`Bash` 允许「记住规则」，其它一律 `false`。
- **组合根注入先例**：`pkg/process/open.go:707` `env.Deps = &run.Deps{… PageCount: pdf.PageCount}`（`Environment` 的 home 字段名是 **`Root`**，`open.go:81`；`:424 root := opts.Home`）；`Deps` 的可选端口字段见 `pkg/run/runner.go:47-110`（`PageCount func(path string, data []byte) (int, error)` 的注释写明「pkg/run 扇出在上限，组合根注入」）。表面启动服务先例：`pkg/process/peers.go:318` `func (env *Environment) StartPeers(ctx, s PeerSurface) (stop func())`，三个调用点 `pkg/tui/notify.go:1898`、`pkg/gateway/serve_run.go:225`（`h` 是 `*process.Environment`）、`pkg/appserver/appserver.go:150`；项目 runner 在 `pkg/process/runner_pool.go:1022 buildEntryLocked` 构建时复制端口（`:1121` `ProcessExitNote: baseDeps.ProcessExitNote`、`:1143` `deps.Peers = baseDeps.Peers`）——所以 **StartBrowser 必须先于首次 pool 构建**（三处调用点当前都满足，Peers 的先例是在 `Open` 就装好、StartPeers 只覆盖）。**子代理 runner**（评审修正 M2）由 `pkg/run/factory.go:47` 的 `Deps{…}` 字面量逐字段构造，端口经 `peerDirectory()/peerDisplay()`（`:208`/`:220`，值接收者带 nil 守卫，先例提交 `b8661aa7`）这类访问器进入；子代理同样走 `loadLocked` 注册三个工具，`Browser==nil` 时每次都答「未连接」。`Environment.Close` 在 `open.go:270-310`（先停 exits，再停 peers，再关 Runner）。
- **架构守卫**（`pkg/architecture/cache_test.go`）：扇出表 `:170`（`"run": {current: 14, target: 12}` 在 `:220`，`"tool"` 在 `:190`，`"peer": {0,0}` 在 `:181`；**`"process": {current: 21, target: -1}` 在 `:241`，注释「may not grow again without the owner」——`target:-1` 只豁免「降了要下调」，`got > current` 照样 FAIL**，评审修正 B2）；分层表 `:398-414`（`"peer": 1`，`"tool"/"mcp"/"lsp": 2`，`"run": 3`，`"process": 4`）；文件名 ≤2 个下划线（`:1538`）、测试文件必须与生产文件同名（`:1563`）。评审实跑基线六项守卫 ok，并确认不 import `pkg/...` 的 Layer-1 `pkg/browser` 能过 `TestEveryPackageIsInTheLayerTable`、`TestLayerCeiling`、`TestSameLayerEdgesAreEnumerated`、`TestPackageShape`（≥2 生产文件）、`TestEveryPackageHasDocGo`、`TestEveryPackageHasAnImporter`；构建标签文件不要求配套测试。owner 本计划裁决：**`run` 与 `process` 的扇出上限按设计需要提高**（14→15、21→22）。
- **TUI 的两张枚举守卫**（评审修正 M6，新内置工具必触发）：`pkg/tui/overlays_test.go:6208 runRegisteredTools` 是硬编码的 pkg/run 工具清单（`lsp/capture/skill/…/peer_*/subagent_*/apply_patch`），`TestEveryBuiltInToolHasAnApprovalTitle`（`:6223`）要求每个名字在 `builtinApprovalTitles`（`overlays.go:~2075`）**且**在 `frontend/src/lib/approvalGates.ts` **且**在 `editors/vscode/src/approvalText.ts` 有表项（`:6245-6264` 用正则查 `^\s*(case\s+)?['"]?name['"]?\s*:`）；`pkg/tui/tool_header_test.go:55 TestEveryBuiltInToolCardHeadHasItsOwnWords` 要求 `tool.DisplayHeaderParts` 非兜底动词（实现在 `pkg/tool/header_parts.go:26` 的 per-tool case，先例 `:608-609`；`display_header.go:241 FailedActionPhrase` 只被 default 分支调用）。VS Code 侧文案还有 `editors/vscode/l10n/bundle.l10n.zh-cn.json` 与 `editors/vscode/src/approvalText.test.ts`（先例提交 `93846d19`）。
- **配置校验锚点**：`pkg/config/load.go:172 validateLoadedRoot`（先例 `:177` network_retry_max）——`Browser.Validate()` 在这里调用。
- **本地端点先例**：`pkg/peer/endpoint_unix.go:50-62` `net.Listen("unix", name)` + `os.Chmod(name, socketFileMode)`，Accept 后用 `peerCreds` 取对端 pid/uid——**`peerCreds` 在 `pkg/peer/sys_darwin.go:56-67` 与 `sys_linux.go:100-110`**（`sys_other.go:33` 兜底 false），照抄其系统调用序列、不要 import；`pkg/peer/paths.go:40` `maxSocketPath = 103`（`~/.forebrain/run/browser/<pid>.sock` 约 40 字节，安全）。回环 TCP 先例 `pkg/mcp/oauth_listener.go:26-30`。
- **home 布局**：`pkg/home/data.go:22-28` `layoutDirs`，`Root()` `:30-41`（`$FOREBRAIN_HOME`，否则 `~/.forebrain`）。
- **配置先例**：`pkg/config/agents.go:270-287` `AgentDefaults{… WebSearch WebSearchConfig; WebFetch WebFetchConfig …}`；`pkg/config/tools.go:56-66` `WebFetchConfig{Provider, DeepSeek, AllowPrivateIP}`。
- **CLI 先例**：`cmd/forebrain/assets.go:20-48`（`assets install|status`，`rootCmd.AddCommand`）；`cmd/forebrain/root.go:36-52` `Execute()`；`cmd/forebrain/root_test.go:20` 钉死可见命令 `["app-server","assets","gateway","lsp","resume"]`。
- **TUI 审批问题文案**：`pkg/tui/overlays.go:2075-2076` `"web_fetch": fixed("Fetch this page from the public web?")`。
- 环境：Go 1.26.2 darwin/arm64；`go test` 需 `CGO_ENABLED=1 -tags fts5`；直接调 `go` 编译 `pkg/pdf` 时需 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（Makefile 只在 make 内设置）。

## Commands you will need

| Purpose | Command | Expected on success |
| --- | --- | --- |
| 格式 | `gofmt -l cmd pkg plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| 新包 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -count=1` | `ok` |
| 改动包聚焦 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/safety ./pkg/turn ./pkg/config ./pkg/process ./pkg/architecture ./cmd/forebrain -count=1` | 全部 `ok` |
| TUI 审批文案 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval' -count=1` | `ok` |
| 全量门禁（最后） | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 无 FAIL |

fresh worktree 提示（既往执行记录，执行时核实）：worktree 里要拷 gitignored 的 `pkg/gateway/dist`、symlink `third_party/*`；测试树用 `/private/tmp/...`。

## Scope

**In scope**（只能改/建这些）：

- 新建 `pkg/browser/`：`doc.go`、`protocol.go`、`protocol_test.go`、`nativemsg.go`、`nativemsg_test.go`、`record.go`、`record_test.go`、`sys_darwin.go`、`sys_linux.go`、`sys_windows.go`、`sys_other.go`、`endpoint.go`、`endpoint_unix.go`、`endpoint_test.go`、`endpoint_windows.go`、`service.go`、`service_test.go`、`host.go`、`host_test.go`、`install.go`、`install_test.go`（文件名都 ≤2 个下划线；评审二轮 N6：Scope 原漏 sys_* 四件）
- `pkg/run/runner.go`（`Deps.Browser` 字段 + `:1360` 后一行注册）、`pkg/run/factory.go`（`ownerBrowser()` 访问器 + Deps 字面量一项，评审修正 M2）、`pkg/run/browser.go` + `browser_test.go`（新）、`pkg/run/permissions.go`（`permissionInput` 两个 case + `toolOwnsApprovalProtocol` 两项）
- `pkg/safety/permission_rules.go`、`pkg/safety/engine.go`（`approvalFreeTools` 加 `browser`、`isBrowserActTool`）、`pkg/safety/runtime.go`、`pkg/safety/permission_types.go`（`BuildApprovalDecisionOptions` 加 BrowserAct 分支）+ 对应 `_test.go`
- `pkg/turn/approval.go`（`rememberAvailable` 加 BrowserAct）+ `approval_test.go`
- `pkg/config/agents.go`、`pkg/config/tools.go`、`pkg/config/load.go`（`validateLoadedRoot` 调 `Browser.Validate()`）、`pkg/config/agents_test.go`（或 `tools_test.go`，若无则新建）
- `pkg/process/browser.go` + `browser_test.go`（新）、`pkg/process/runner_pool.go`（一行）、`pkg/process/open.go`（`Close` 一段）
- `pkg/tui/notify.go`、`pkg/gateway/serve_run.go`、`pkg/appserver/appserver.go`（各一行启动 + stop 保存）、`pkg/tui/overlays.go`（三条文案 + 事实行）、`pkg/tui/overlays_test.go`（`runRegisteredTools` 加三个名字）
- `pkg/tool/header_parts.go`（**仅此文件**：`DisplayHeaderParts` 加三个 case，`TestEveryBuiltInToolCardHeadHasItsOwnWords` 要求；`pkg/tool` 生产文件数封顶 37，不新增文件）
- `frontend/src/lib/approvalGates.ts`、`editors/vscode/src/approvalText.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`、`editors/vscode/src/approvalText.test.ts`（三个工具名的最小审批文案表项，`TestEveryBuiltInToolHasAnApprovalTitle` 要求）
- `pkg/architecture/cache_test.go`（四条表项：browser 层级与扇出、run 15、process 22）
- `cmd/forebrain/browser.go` + `browser_test.go`（新）、`cmd/forebrain/root.go`、`cmd/forebrain/root_test.go`

**Out of scope**（不要碰）：

- `editors/chrome/**`、`Makefile`、`npm/**`——550。
- `pkg/tool/**` 中除 `header_parts.go` 之外的文件——生产文件数封顶 37，浏览器工具与 capture 同理放 `pkg/run`；卡片事实（`card_facts.go`）与 `pkg/cardview` 留 550。
- 子代理工具策略表（`pkg/agent/subagent_defs.go`）：浏览器工具对子代理与普通工具同等对待，本期不改。
- Windows 命名管道：`pkg/peer/endpoint_windows.go` 的手写 pipe 实现未导出，本期 Windows 用回环 TCP + token（`endpoint_windows.go`），命名管道留 v2（见 Maintenance notes）。
- Chrome Web Store 上架、CRX 打包：owner 决定。
- `pkg/gateway`/前端的浏览器状态面板：550 之后。

## Git workflow

- 分支 `exec-547-browser-bridge-core`，worktree `.worktrees/exec-547-browser-bridge-core`（从 `dev` HEAD 建）。
- 每步一个 commit，Conventional Commits + DCO（仓库惯例，例：`9a8c6801 fix(tui): shift+tab cycles plan/agent mode under --yolo` 带 `Signed-off-by`）：`feat(browser): protocol, framing and registry records`、`feat(browser): per-process endpoint and service`、`feat(browser): native-messaging host relay`、`feat(browser): install/status/uninstall`、`feat(config): agents.defaults.browser`、`feat(safety): browser_act domain rules`、`feat(run): browser, browser_act and browser_evaluate tools`、`feat(process): start the browser bridge on every surface`、`feat(cmd): forebrain browser`。
- 不 push、不合并；完成后由评审在 worktree 亲跑 Done 判据。

## Steps

### Step 1: `pkg/browser` 协议、两种帧、注册记录

**1a `doc.go`**：包文档——架构图（见上）、协议 v1 表、两条链路的帧格式、Layer 1 声明（不 import 任何 `pkg/...`）。

**1b `protocol.go`**：

```go
package browser

const ProtocolVersion = 1
const HostName = "com.forebrain_harness.browser"
const HostLinkName = "forebrain-browser-host"

type Error struct { Code, Message, Hint string }            // Error() = Code + ": " + Message；Hint 通过 Unwrap 之外的字段暴露
func (e *Error) Error() string
const (
    ErrNotConnected   = "NOT_CONNECTED"      // 没有扩展连到本进程
    ErrExtNotConnected = "EXT_NOT_CONNECTED" // 扩展收到了请求但 native port 断了
    ErrExtDisabled    = "EXT_DISABLED"
    ErrProtectedPage  = "PROTECTED_PAGE"
    ErrBlockedHost    = "BLOCKED_HOST"
    ErrHostChanged    = "HOST_CHANGED"
    ErrTabNotFound    = "TAB_NOT_FOUND"
    ErrElementNotFound = "ELEMENT_NOT_FOUND"
    ErrStaleRef       = "STALE_REF"
    ErrTimeout        = "TIMEOUT"
    ErrDebugger       = "DEBUGGER_UNAVAILABLE"
    ErrEvalDisabled   = "EVAL_DISABLED"
    ErrInvalidParams  = "INVALID_PARAMS"
    ErrCaptureFailed  = "CAPTURE_FAILED"
    ErrNoHistory      = "NO_HISTORY"
    ErrJSDialog       = "JS_DIALOG"
    ErrInternal       = "INTERNAL"
)

type ExtensionInfo struct { Version string `json:"version"`; Chrome string `json:"chrome"`; Profile string `json:"profile"`; ID string `json:"id"` }
type HarnessInfo struct { Version string `json:"version"`; PID int `json:"pid"`; CWD string `json:"cwd"`; Surface string `json:"surface"` }
type HostHello struct { Type string `json:"type"`; Protocol int `json:"protocol"`; Host string `json:"host"`; Version string `json:"version"`; PID int `json:"pid"` }
type Hello struct { Type string `json:"type"`; Protocol int `json:"protocol"`; Extension ExtensionInfo `json:"extension"` }
type HelloAck struct { Type string `json:"type"`; Protocol int `json:"protocol"`; Harness HarnessInfo `json:"harness"` }
type Request struct { Type string `json:"type"`; ID string `json:"id"`; Session string `json:"session"`; SessionTitle string `json:"sessionTitle,omitempty"`; Tool string `json:"tool"`; Args json.RawMessage `json:"args,omitempty"`; TimeoutMs int `json:"timeoutMs,omitempty"`; Profile string `json:"profile,omitempty"` /* harness 选连接用；扩展忽略 */ }
type Response struct { Type string `json:"type"`; ID string `json:"id"`; OK bool `json:"ok"`; Result json.RawMessage `json:"result,omitempty"`; Error *Error `json:"error,omitempty"` }
type Ping struct { Type string `json:"type"` }   // {"type":"ping"} / {"type":"pong"}

const MaxFrameBytes = 64 << 20   // harness<->host 与 Chrome->host 的上限
const MaxChromeFrameBytes = 1 << 20 // host->Chrome 的上限（Chrome 官方 1 MB）

// 链路 A 的 NDJSON：一行一个 JSON 对象，行尾 '\n'，UTF-8。
func Encode(w io.Writer, v any) error    // json.Marshal + 写入 + '\n'；超过 MaxFrameBytes 返回 ErrTooLarge
func Decode(r *bufio.Reader) (msg map[string]json.RawMessage, err error) // 读一行（上限 MaxFrameBytes），校验是 JSON 对象
var ErrTooLarge = errors.New("browser: frame too large")
```

**1c `nativemsg.go`**（链路 B）：`ReadNative(r io.Reader) ([]byte, error)`——读 4 字节 `binary.NativeEndian.Uint32` 长度，0 < n ≤ MaxFrameBytes，再读 n 字节（`io.ReadFull`）；`WriteNative(w io.Writer, b []byte) error`——len(b) > MaxChromeFrameBytes → `ErrTooLarge`，否则写长度 + 载荷。

**1d `record.go`**：`<home>/run/browser/`（0700）下的 `<pid>.json`：

```go
type Record struct {
    PID       int64  `json:"pid"`
    StartedAt int64  `json:"startedAt"`   // 进程启动时刻 UnixMilli（防 pid 复用）
    Endpoint  string `json:"endpoint"`    // unix: socket 路径；windows: "127.0.0.1:port"
    Token     string `json:"token,omitempty"` // 仅 windows
    Version   string `json:"version"`
    CWD       string `json:"cwd"`
    Surface   string `json:"surface"`
}
func RecordsDir(home string) string            // filepath.Join(home, "run", "browser")
func WriteRecord(dir string, rec Record) (path string, err error)   // 临时文件 + rename，0600
func ReadRecords(dir string) ([]Record, error) // 跳过坏文件；跳过 pid 不存活或 StartedAt 不符的记录（procStart(pid)）
func procStart(pid int) (int64, bool)          // sys_darwin.go: sysctl kern.proc.pid; sys_linux.go: /proc/<pid>/stat 第 22 字段starttime×(1000/HZ) 用 /proc/stat btime 推；sys_windows.go: 用 OpenProcess 的 creation time 或退化为 GetExitCodeProcess STILL_ACTIVE(2) 并返回 0（此时不比对 StartedAt）
```

新文件 `sys_darwin.go`、`sys_linux.go`、`sys_windows.go`、`sys_other.go`（各含 `procStart`；`sys_other.go` 返回 `(0,false)`）。参考实现思路见 `pkg/peer/liveness.go`（可读其实现但不要 import——`pkg/peer` 的类型全是 Claude Code 协议专用）。

**Verify**：`CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -count=1` → `ok`，且以下测试都在：`TestEncodeDecodeRoundTrip`、`TestDecodeRejectsOversizedLine`、`TestNativeRoundTrip`（含空载荷、含中文的多字节 UTF-8）、`TestNativeWriteRefusesOver1MiB`、`TestNativeReadRefusesOver64MiB`（用 4 字节头声明超限长度，不分配真实内存）、`TestNativeTruncatedFrame`、`TestRecordWriteRead`、`TestRecordSkipsDeadPID`（pid 2^22-1 之类必然不存在的）、`TestRecordSkipsStaleStart`。

### Step 2: 端点（harness 监听）

`endpoint.go`：

```go
type Listener interface {
    Accept() (net.Conn, error)   // 已通过对端校验的连接
    Addr() string                // 写进 Record.Endpoint
    Close() error
}
// Listen 在 dir 下为 pid 建端点：unix → dir/<pid>.sock（0600，Accept 时取 SO_PEERCRED/LOCAL_PEERCRED 校验 uid==自己，不同则关闭并继续）；
// windows → 127.0.0.1:0，首个 Decode 的消息必须是 {"type":"auth","token":…} 且等于 token，否则关闭。
func Listen(dir string, pid int, token string) (Listener, error)
```

`endpoint_unix.go`（`//go:build darwin || linux`）：`net.Listen("unix", path)` + `os.Chmod(path, 0o600)`；uid 校验用 `conn.(*net.UnixConn).SyscallConn()` + `syscall.GetsockoptInt(fd, SOL_SOCKET, SO_PEERCRED/LOCAL_PEERCRED…)`（darwin 用 `syscall.GetsockoptXucred`? —— 执行时以 `pkg/peer/sys_darwin.go`/`endpoint_unix.go` 的 `peerCreds` 实现为准照抄其系统调用序列，不 import）。路径长度超过 103 字节时返回错误并在 Message 里给出 `FOREBRAIN_HOME` 提示。

`endpoint_windows.go`：`net.Listen("tcp", "127.0.0.1:0")`；`Accept` 后设 5s 读超时读一行 `auth`，token 不符关闭；校验通过后清零超时。

**Verify**：`go test ./pkg/browser -run 'Endpoint' -count=1` → `ok`：`TestEndpointUnixPeerUID`（自己 dial 自己 → Accept 成功；`checkPeerUID` 对伪造的异 uid 返回 false）、`TestEndpointSocketMode0600`、`TestEndpointCloseRemovesSocket`（由 `Close` 删 socket 文件）、`TestEndpointWindowsAuth`（在 `_windows_test.go` 里，或放在 `endpoint_test.go` 用 `runtime.GOOS` 跳过）。

### Step 3: `Service`（每进程一个）

`service.go`：

```go
type Options struct {
    Home    string // <FOREBRAIN_HOME>
    Surface string // "tui" | "gateway" | "app-server"
    Version string
    // 没有 Profile（评审二轮 N6）：选路由工具层写进 req.Profile（调用参数，空则配置
    // agents.defaults.browser.profile），StartBrowser 不读配置，避免死配置。
}
type ConnInfo struct { ExtensionInfo; Since time.Time }
type Status struct { Listening bool `json:"listening"`; Endpoint string `json:"endpoint"`; PID int `json:"pid"`; Connections []ConnInfo `json:"connections"` }

type Service struct { /* listener, conns(map[string]*conn), pending(map[string]chan Response), mu, ctx, cancel, dir, rec */ }
func Start(ctx context.Context, opt Options) (*Service, error)   // Listen(dir, pid, token) → WriteRecord → go acceptLoop
func (s *Service) Status() Status
func (s *Service) Call(ctx context.Context, req Request) (json.RawMessage, error)
func (s *Service) Close() error   // 关 listener、关所有 conn、让 pending 全部以 NOT_CONNECTED 失败、删记录与 socket

// Call：按 req.Profile 选连接（空＝自动：恰一条连接时用它；0 条 → *Error{NOT_CONNECTED, 含安装指引}；
// >1 且 req.Profile 空 → *Error{NOT_CONNECTED, message 列出 profiles}；req.Profile 非空但无匹配 →
// *Error{NOT_CONNECTED, "profile %q is not connected", hint: profiles}）；
// req.ID = uuid；req.TimeoutMs 缺省 15000、上限 **180000**（评审修正 M4：handover 可等 170s）；写 Encode；等 pending chan / ctx.Done() / ctx 超时 → *Error{TIMEOUT}；ok=false → *Error（原样透传 code/message/hint）。
// conn 读循环：Decode 每行 → "host" 忽略（或记录 hostVersion）；"hello" → 更新 conns[id].ExtensionInfo（id = profile+extension id 相同即替换）
//   并**回 HelloAck{Protocol:1, Harness{Version: opt.Version, PID: os.Getpid(), CWD: cwd, Surface: opt.Surface}}**（评审修正 M3：host 与扩展的连接状态、550 的 `status` 都靠它）；
//   "response" → 投递 pending[id]；"pong" 忽略；"bye" → 关闭该 conn、pending 以 NOT_CONNECTED 失败。
// Start 时顺手清掉目录里 pid 已死/启动时刻不符的 <pid>.sock 与 <pid>.json（评审修正 m10：崩溃进程的遗留）。
// 保活：每 30s 向每条 conn 写 {"type":"ping"}，host 回 pong；pong 60s 未到 → 关闭该 conn。
```

NOT_CONNECTED 的 Message 固定为（工具层原样转给模型，golden 钉死）：
`browser extension not connected to this forebrain process: run \`forebrain browser install\`, load <home>/browser-extension in chrome://extensions (Developer mode → Load unpacked), then retry`

（评审三轮 MINOR：Message 对三种「选不到连接」的情形都固定为这一句；多 profile 未选/不匹配时 **Hint** 列出已连接 profiles 与「传 profile 或配置 agents.defaults.browser.profile」；只有 0 条连接时 Hint 才是安装指引。）`Service.Close` 必须幂等（`sync.Once` 守卫，先例 `peers.go:982`）——表面 stop 与 `Environment.Close` 兜底会各调一次。

**Verify**：`go test ./pkg/browser -run 'Service' -count=1` → `ok`：`TestServiceAcceptsHostAndTracksExtension`（测试内起 Service，`net.Dial` 其端点，写 `host` + `hello`，断言 `Status().Connections[0].Profile`）、`TestServiceRepliesHelloAck`（同一连接读到 `hello_ack`，`Harness.PID == os.Getpid()`）、`TestServiceCallRoundTrip`、`TestServiceCallTimeout`、`TestServiceCallFailsWhenConnCloses`、`TestServiceByeFailsPendingAsNotConnected`、`TestServiceMultipleProfilesNeedSelection`、`TestServiceCloseRemovesRecordAndSocket`、`TestServiceCleansStaleRecordsOnStart`。

### Step 4: host 中继

`host.go`：

```go
type HostOptions struct { Home string; Version string; Origin string /* argv[1] */ }
// ResolveHome（评审修正 B3）：Chrome 以 GUI 环境拉起 host，没有 shell 的 FOREBRAIN_HOME。
// 优先读 host link 所在目录的 forebrain-browser-home 标记文件（安装器写的绝对 home 路径，一行，0600）；
// 缺失/为空才退回 $FOREBRAIN_HOME，再退回 ~/.forebrain（与 pkg/home.Root 同一规则，本包不能 import pkg/home）。
func ResolveHome(linkPath string) (string, error)
func RunHost(ctx context.Context, stdin io.Reader, stdout io.Writer, opt HostOptions) error
```

- stdout **只写协议帧**（任何日志走 stderr 的 slog 文本 handler）；stdin EOF / ctx Done → 关闭所有 harness 连接，返回 nil。
- 扫描协程：每 2s `ReadRecords(RecordsDir(Home))`，对尚未连接的 endpoint `DialEndpoint(rec)`（unix `net.Dial`；windows dial 后先发 `{"type":"auth","token":…}`），连上即写 `host` hello，**若已缓存过扩展的 `hello`（最近一行），紧接着向这条新连接重放一次**（评审二轮 N2：Chrome 先开、TUI 后起是常见顺序；不重放则晚来的 harness 永不回 `hello_ack`、永不「连接」），再启动读循环。
- harness 连接读循环：`hello_ack` → 只向 Chrome 转发第一个（每个扩展 hello 周期一个）；`request` → `routes[id] = conn`，`WriteNative(stdout, line)`；载荷 > 1 MiB → 不转发，直接向该 conn 写 `Response{ID, OK:false, Error{INTERNAL, "request exceeds the native messaging 1 MiB limit"}}`；`ping` → 回 `pong`。
- Chrome 读循环：`ReadNative(stdin)` → `hello` → 记录 ExtensionInfo、**缓存这一行为 lastHello**、向**所有** harness 连接转发同一行；`response` → 查 `routes[id]`，`Encode(conn)`，删路由；未知 id → stderr 日志。
- Chrome 连接断开时通知 harness：向每个 harness 连接写一条 `{"type":"bye"}`（Service 收到后关闭该 conn 并让 pending 失败——Step 3 的 Service 读循环加这个 case）。

**Verify**：`go test ./pkg/browser -run 'Host' -count=1` → `ok`：`TestHostRelaysHelloToEveryHarness`（两个真实 `Service` + `io.Pipe` 假 Chrome）、`TestHostRoutesResponseToOrigin`（A 的 request 出现在 Chrome stdout；Chrome 回 response → 只有 A 的 Call 返回）、`TestHostForwardsOneHelloAck`、`TestHostRejectsOversizedRequest`（1 MiB+1 → A 收到 INTERNAL）、`TestHostExitClosesHarnessConnections`（stdin 关闭 → 两个 Service 都收到 `bye`、Status 都变 0 连接，pending 以 NOT_CONNECTED 失败）、`TestHostReadsHomeFromMarker`（临时目录里放 link 路径 + `forebrain-browser-home` 文件 → `ResolveHome` 返回文件里的路径；无文件 → 回退 `$FOREBRAIN_HOME`）、`TestHostPingsAnsweredWithPong`、`TestHostReplaysCachedHelloToLateHarness`（评审二轮 N2：假 Chrome 先发 hello → 起 harness A 收到；再起 harness B → B 的连接上依次读到 `host` 与重放的 `hello`，B 回的 `hello_ack` 不再转发给 Chrome）。

### Step 5: 安装器 + 扩展 ID

`install.go`：

```go
func ExtensionID(manifestKey string) (string, error)   // base64 → DER → sha256 → 前 16 字节 hex → 'a'+digit
type Browser struct { Name string; /* chrome, edge, chromium, brave, arc, vivaldi */ }
type InstallOptions struct {
    Home     string
    Exe      string   // os.Executable() 的绝对路径；空则调用方填
    From     string   // 扩展 dist 目录（含 manifest.json）
    Browsers []string // 空＝自动探测
    NoOpen   bool
}
type InstallResult struct {
    ExtensionDir string   // <home>/browser-extension
    HostLink     string   // <home>/browser-extension/bin/forebrain-browser-host[.exe]
    HomeMarker   string   // <home>/browser-extension/bin/forebrain-browser-home（评审修正 B3：host 从它解析 home）
    ExtensionID  string
    Version      string   // 读 dist/manifest.json 的 version
    Manifests    []ManifestPath{Path, Browser}
    Opened       []string
}
func Install(opt InstallOptions) (InstallResult, error)
func Status(home string) (InstallStatus, error)   // 扩展目录版本、host link 是否有效、每个浏览器 manifest 是否存在且指向有效路径
func Uninstall(home string) (removed []string, err error)  // 删 manifest、host link、native-host 目录；扩展目录默认保留（--purge 才删）
```

浏览器表（**用户级**；只写浏览器用户目录存在的那些；路径以官方文档为准，Edge/Brave/Chromium 已核对 Chrome 文档与各家文档一致，Arc/Vivaldi 标注「执行时若本机有该浏览器则以 chrome://version 的 Profile path 反推并核对」）：

| 浏览器 | macOS 用户目录 | Linux（`$XDG_CONFIG_HOME` 或 `~/.config`） | Windows 注册表（HKCU） |
| --- | --- | --- | --- |
| chrome | `~/Library/Application Support/Google/Chrome` | `google-chrome` | `Software\Google\Chrome\NativeMessagingHosts` |
| edge | `~/Library/Application Support/Microsoft Edge` | `microsoft-edge` | `Software\Microsoft\Edge\NativeMessagingHosts` |
| chromium | `~/Library/Application Support/Chromium` | `chromium` | `Software\Chromium\NativeMessagingHosts` |
| brave | `~/Library/Application Support/BraveSoftware/Brave-Browser` | `BraveSoftware/Brave-Browser` | `Software\BraveSoftware\Brave-Browser\NativeMessagingHosts` |
| arc | `~/Library/Application Support/Arc/User Data` | — | — |
| vivaldi | `~/Library/Application Support/Vivaldi` | `vivaldi` | `Software\Vivaldi\NativeMessagingHosts` |

manifest 内容（macOS/Linux：写到 `<用户目录>/NativeMessagingHosts/com.forebrain_harness.browser.json`；Windows：manifest 存 `<home>/browser-extension/native-host/com.forebrain_harness.browser.json`，注册表默认值指向它，`path` 用相对路径 `..\bin\forebrain-browser-host.exe`）：

```json
{"name":"com.forebrain_harness.browser","description":"Forebrain Harness browser bridge","path":"<绝对路径 host link>","type":"stdio","allowed_origins":["chrome-extension://<id>/"]}
```

host link：unix `os.Symlink(exe, link)`（已存在则先删）；windows 先 `os.Link`，失败则 `copy`（`io.Copy` + 0755）。**home 标记文件**（评审修正 B3）：紧挨 link 写 `<home>/browser-extension/bin/forebrain-browser-home`（0600，内容＝`filepath.Abs(home)` 一行），`cmd/forebrain` 的 `runBrowserHost` 调 `ResolveHome(linkPath)` 读它（linkPath 规则见 Step 10）；`Status` 校验它指向的目录含 `run/browser/` 可创建。安装末尾（非 `NoOpen`）：`open`/`xdg-open`/`explorer` 打开扩展目录，并尝试用系统默认浏览器打开 `chrome://extensions`（macOS：`open -a "Google Chrome" chrome://extensions`，Chrome 不存在则跳过；Linux：`xdg-open chrome://extensions` 可能不被接受，失败忽略；Windows：`start chrome chrome://extensions` 同理）——任何打开失败都只记日志、不失败。

**Verify**：`go test ./pkg/browser -run 'Install|Uninstall|ExtensionID|Status' -count=1` → `ok`（评审修正 m5：`-run` 大小写敏感，原模式漏掉 Uninstall/Status 用例）：`TestExtensionIDMatchesPinnedKey`（输入文首公钥 → `offdaengnilonmdlhojbjjcbnkgigaji`）、`TestInstallWritesManifestsOnlyForPresentBrowsers`（临时 HOME 下伪造 Chrome/Edge 用户目录 → 恰两份 manifest，内容逐字段相等，`path` 是绝对路径且指向 link）、`TestInstallHostLinkResolvesToExe`、`TestInstallWritesHomeMarker`（文件内容＝传入 home 的绝对路径）、`TestInstallIsIdempotent`、`TestUninstallRemovesManifestsAndLink`（含 home 标记）、`TestStatusReportsMissingPieces`。跨平台编译守卫（评审修正 m6：`_windows.go`/`_linux.go` 在 mac 上从不编译、仓库也没有交叉编译守卫）：`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./pkg/browser && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go vet ./pkg/browser` → exit 0。

### Step 6: 配置 + 架构表

`pkg/config/tools.go` 新增：

```go
// BrowserConfig holds operator-controlled settings for the browser tools
// (browser, browser_act, browser_evaluate), which drive the user's own
// Chrome through the Forebrain browser extension (plans 547/550).
type BrowserConfig struct {
    // Enabled turns the three tools off as a unit (they then refuse with a
    // message naming this key). Default true.
    Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`
    // Approval is "ask" (page-changing browser_act actions ask once per
    // site, remembered as domain:<host>) or "never" (MiniMax-style: the user
    // watches the tab group; browser_evaluate still asks). Default "ask".
    Approval string `yaml:"approval,omitempty" json:"approval"`
    // Profile picks one connected Chrome profile when several run the
    // extension. Empty = the only connection.
    Profile string `yaml:"profile,omitempty" json:"profile"`
    // BlockedHosts refuses these hosts before anything reaches the browser
    // (exact host or "*.example.com"). Rules in agents.defaults.browser.*.
    BlockedHosts []string `yaml:"blocked_hosts,omitempty" json:"blocked_hosts"`
    // AllowEvaluate false disables browser_evaluate. Default true.
    AllowEvaluate *bool `yaml:"allow_evaluate,omitempty" json:"allow_evaluate,omitempty"`
}
func (b BrowserConfig) EnabledOrDefault() bool     // nil → true
func (b BrowserConfig) AllowEvaluateOrDefault() bool // nil → true
func (b BrowserConfig) ApprovalOrDefault() string    // "" → "ask"
func (b BrowserConfig) Validate() error              // Approval ∈ {"","ask","never"}；BlockedHosts 每项是非空合法 host 模式
```

`pkg/config/agents.go` `AgentDefaults` 加一行：`Browser BrowserConfig \`yaml:"browser,omitempty" json:"browser"\``（紧跟 `WebFetch`）。加载校验（评审修正 m1：锚点直接给出）：`pkg/config/load.go:172 validateLoadedRoot` 里、`:177` network_retry_max 判定之后加 `if err := r.Agents.Defaults.Browser.Validate(); err != nil { return err }`，错误文案 `agents.defaults.browser.approval: must be ask or never`。

`pkg/architecture/cache_test.go`：`:181` 旁加 `"browser": {current: 0, target: 0},`；`:220` 改 `"run": {current: 15, target: 12}, // over by three（owner 2026-12-20：pkg/run 为浏览器桥接 import pkg/browser，上限按设计需要提高）`；**`:241` 改 `"process": {current: 22, target: -1}, // §3.7 sets no limit for the composition root；owner 2026-12-20：组合根是唯一能启动每进程端点的地方，为 import pkg/browser 从 21 提到 22`（评审修正 B2：`target:-1` 只豁免「降了要下调」，不改 current 必 FAIL）**；分层表 `:398` 的 `"peer": 1,` 旁加注释与 `"browser": 1,`（「pkg/browser 是浏览器桥接的本地 IPC 层：协议、端点、注册记录、host 中继与安装器，不 import 任何 pkg/... 包；pkg/process 与 pkg/run 直接 import」）。

**Verify**：`go test ./pkg/config ./pkg/architecture -count=1` → `ok`：`TestBrowserConfigDefaults`（全空 → Enabled/AllowEvaluate true、Approval "ask"）、`TestBrowserConfigRejectsBadApproval`（`approval: sometimes` 加载报错含 key 名）、`TestBrowserConfigRoundTrip`（YAML→JSON 字段名一致）。

### Step 7: 审批规则接线（safety / turn / run.permissions）

- `pkg/safety/permission_rules.go` `canonicalToolAliases` 加 `"browser_act": "BrowserAct", "browser_evaluate": "BrowserEvaluate"`；`isWebFetchTool` 旁加 `isBrowserActTool(toolName) bool`（`"browser_act"`、`"browseract"`）。
- `pkg/safety/engine.go`：`:337` 改为 `if isWebFetchTool(toolName) || isBrowserActTool(toolName) {`；**`:481 approvalFreeTools` 加 `"browser": {}`**（评审修正 B1：只读工具在任何预设下都不问；操作员的 deny/ask 规则仍先生效）。
- `pkg/safety/runtime.go` `BuildToolApprovalSuggestion` 在 `WebFetch` 分支后加：
  ```go
  case strings.EqualFold(canonical, "BrowserAct"):
      u := strings.TrimSpace(toolInputURL(toolInput))
      if u == "" { return ToolApprovalSuggestion{} }
      out := ToolApprovalSuggestion{PermissionToolName: "BrowserAct", PermissionInput: u, ExactRuleContent: u}
      if host := webFetchHost(u); host != "" { out.PrefixRuleContent = webFetchDomainPrefix + host }
      return out
  case strings.EqualFold(canonical, "BrowserEvaluate"):
      expr := strings.TrimSpace(toolInputStringField(toolInput, "expression"))
      return ToolApprovalSuggestion{PermissionToolName: "BrowserEvaluate", PermissionInput: expr} // 不给 Exact/Prefix：永远问
  ```
- **`pkg/safety/permission_types.go:779 BuildApprovalDecisionOptions`**（评审修正 B1 第 4 点）：在 WebFetch 的 Prefix 分支旁加 `case strings.EqualFold(CanonicalToolName(suggestion.PermissionToolName), "BrowserAct") && suggestion.PrefixRuleContent != "": return []ApprovalDecisionOption{{Decision: DecisionAccept}, {Decision: DecisionAcceptAndRemember}, {Decision: DecisionCancel}}`——不加则三端都没有「不再询问 <host>」按钮。
- `pkg/turn/approval.go`：`:653` `rememberAvailable` 加 `case "BrowserAct": return strings.TrimSpace(suggestion.PrefixRuleContent) != ""`；`:855 setApprovalDestinations` 加 `case strings.EqualFold(safety.CanonicalToolName(suggestion.PermissionToolName), "BrowserAct") && suggestion.PrefixRuleContent != "": req.DestinationOptions = []safety.PermissionDestination{safety.DestinationLocalSettings}; req.SuggestedDestination = safety.DestinationLocalSettings`（评审二轮 N5：今天不承重——服务端 `:572` 与 TUI `overlays.go:281` 都硬编码 LocalSettings——但请求里的 `destination_options` 否则为空）。
- `pkg/run/permissions.go`：`permissionInput` 加 `case strings.EqualFold(k, "browser_act"): payload["url"]`、`case strings.EqualFold(k, "browser_evaluate"): payload["expression"]`；**`toolOwnsApprovalProtocol`（`:434-453`）加 `case "browser_act", "browser_evaluate": return true`**（评审修正 B1 第 2 点：Allow/Deny 规则仍由中间件先判，之后由工具自有闸门发问；`approval: never` 只有在这条路上才可实现）。

**Verify**：`go test ./pkg/safety ./pkg/turn ./pkg/run -run 'Browser|Permission|Suggestion|Remember|ApprovalFree' -count=1` → `ok`，新增：`TestBrowserActRuleMatchesDomain`（`WebFetchRuleMatches("domain:*.github.com", "https://api.github.com/x")` 经 `Engine` 对 `browser_act` 生效：allow 规则命中）、`TestBrowserActSuggestionHasDomainPrefix`、`TestBrowserEvaluateSuggestionHasNoRuleContent`（`rememberAvailable` 为 false——在 `pkg/turn/approval_test.go` 用同一 payload 断言）、`TestPermissionInputForBrowserKinds`、`TestBrowserToolIsApprovalFree`（评审修正 B1：引擎对 `browser` 返回 `approval_free_default_allow`，而 `browser_act` 未登记规则时为 `default_ask`）、`TestBrowserActOffersRememberOption`（`BuildApprovalDecisionOptions("browser_act", "browser_act", {"url":"https://github.com/x"})` 恰为 `[accept, accept_and_remember, cancel]`；`browser_evaluate` 为 `[accept, cancel]`）、`TestBrowserKindsOwnApprovalProtocol`。

### Step 8: `pkg/run` 三个工具

`pkg/run/runner.go`：

- `Deps` 加字段（`PageCount` 之后）：
  ```go
  // Browser is this process's bridge to the Forebrain browser extension
  // (plans 547/550): nil on a Runner assembled without one, and every
  // browser tool then answers the not-connected error. Installed by the
  // composition root's StartBrowser, like Peers.
  Browser BrowserBridge
  ```
- `:1360` 后加 `_ = RegisterBrowserTools(a, r.tools, r)`。

`pkg/run/browser.go`（新，≈450 行；所有描述常量导出供 golden）：

```go
// BrowserBridge is the part of *browser.Service the tools use, so tests can
// stand in for the extension. *browser.Service implements it.
type BrowserBridge interface {
    Status() browser.Status
    Call(ctx context.Context, req browser.Request) (json.RawMessage, error)
}
```

三个输入结构（jsonschema 用仓库写法：`jsonschema:"description=..."` 与 `jsonschema_description:"..."`，见 `capture.go:40-48`）：

```go
type BrowserInput struct {  // tool "browser"
    Action     string `json:"action" jsonschema:"enum=status,enum=tabs,enum=snapshot,enum=locate,enum=read_text,enum=screenshot,enum=wait_for,enum=console_logs,enum=network_log,enum=page_health" jsonschema_description:"What to read (see the tool description for each)."`
    TabID      *int    `json:"tab_id,omitempty" jsonschema:"description=Tab to read; omit for this conversation's active tab."`
    Query      string `json:"query,omitempty" jsonschema:"description=locate: element text, role, placeholder or name."`
    Find       string `json:"find,omitempty" jsonschema:"description=read_text: return snippets around this text instead of the whole page."`
    Selector   string `json:"selector,omitempty" jsonschema:"description=wait_for: CSS selector to appear (or vanish with gone)."`
    Text       string `json:"text,omitempty" jsonschema:"description=wait_for: text to appear."`
    URLContains string `json:"url_contains,omitempty" jsonschema:"description=wait_for: substring the URL must contain."`
    Gone       bool   `json:"gone,omitempty" jsonschema:"description=wait_for: wait for the selector/text to disappear."`
    TimeoutMs  int    `json:"timeout_ms,omitempty" jsonschema:"description=wait_for: how long to wait, default 15000."`
    MaxChars   int    `json:"max_chars,omitempty" jsonschema:"description=snapshot/read_text: cap on returned text, default 25000/30000."`
    MaxWidth   int    `json:"max_width,omitempty" jsonschema:"description=screenshot: downscale to this CSS width, default 1280."`
    FullPage   bool   `json:"full_page,omitempty" jsonschema:"description=screenshot: the whole scrollable page instead of the viewport."`
    Regex      string `json:"regex,omitempty" jsonschema:"description=console_logs: only messages matching this regular expression."`
    ErrorsOnly bool   `json:"errors_only,omitempty" jsonschema:"description=console_logs: errors and exceptions only."`
    FailedOnly bool   `json:"failed_only,omitempty" jsonschema:"description=network_log: failed and 4xx/5xx requests only."`
    URLFilter  string `json:"url_filter,omitempty" jsonschema:"description=network_log: only requests whose URL contains this."`
    Limit      int    `json:"limit,omitempty" jsonschema:"description=console_logs/network_log/locate: at most this many lines, default 50."`
    Profile    string `json:"profile,omitempty" jsonschema:"description=Which connected Chrome profile to use when several run the extension."`
}
type BrowserActField struct { Ref string `json:"ref"`; Value string `json:"value"` }
type BrowserActInput struct {  // tool "browser_act"
    Action    string   `json:"action" jsonschema:"enum=tab_open,enum=tab_activate,enum=tab_close,enum=tab_adopt,enum=navigate,enum=click,enum=hover,enum=type,enum=fill_form,enum=press_key,enum=scroll,enum=upload,enum=dialog,enum=handover,enum=done,enum=clear_site_data" jsonschema_description:"What to do (see the tool description for each)."`
    TabID     *int     `json:"tab_id,omitempty" jsonschema:"description=Tab to act on; omit for this conversation's active tab."`
    URL       string   `json:"url,omitempty" jsonschema:"description=tab_open/navigate: the URL; navigate also accepts back, forward, reload."`
    Title     string   `json:"title,omitempty" jsonschema:"description=tab_open: a short task title for the conversation's tab group."`
    Ref       string   `json:"ref,omitempty" jsonschema:"description=Element ref from a snapshot, e.g. e12."`
    X         *int     `json:"x,omitempty" jsonschema:"description=CSS pixel x from a screenshot (click/hover without ref)."`
    Y         *int     `json:"y,omitempty"`
    Button    string   `json:"button,omitempty" jsonschema:"description=click: left | right | middle. Default left."`
    Double    bool     `json:"double,omitempty" jsonschema:"description=click: double click."`
    Force     bool     `json:"force,omitempty" jsonschema:"description=click: DOM click even when covered. Default false."`
    Text      string   `json:"text,omitempty" jsonschema:"description=type: the text to type."`
    Clear     bool     `json:"clear,omitempty" jsonschema:"description=type: select-all and delete first."`
    Submit    bool     `json:"submit,omitempty" jsonschema:"description=type: press Enter after typing."`
    Fields    []BrowserActField `json:"fields,omitempty" jsonschema:"description=fill_form: refs and values; each value is verified after typing."`
    Keys      string   `json:"keys,omitempty" jsonschema:"description=press_key: space-separated keys or combos, e.g. cmd+a Backspace, Tab Tab Enter."`
    Direction string   `json:"direction,omitempty" jsonschema:"description=scroll: up | down | left | right. Default down."`
    Amount    int      `json:"amount,omitempty" jsonschema:"description=scroll: steps of 100px, default 5; or scroll centers the ref element."`
    Paths     []string `json:"paths,omitempty" jsonschema:"description=upload: absolute file paths on this machine to attach to the ref file input."`
    Accept    *bool    `json:"accept,omitempty" jsonschema:"description=dialog: accept (default true) or dismiss the open JS confirm/prompt."`
    DialogText string  `json:"dialog_text,omitempty" jsonschema:"description=dialog: text for a prompt."`
    Kind      string   `json:"kind,omitempty" jsonschema:"description=handover: login | register | captcha | verify | other."`
    Reason    string   `json:"reason,omitempty" jsonschema:"description=handover: what the user has to do, e.g. which site to sign in to."`
    WaitSec   int      `json:"wait_sec,omitempty" jsonschema:"description=handover: wait up to this many seconds for the user (max 170); 0 = return at once."`
    Keep      bool     `json:"keep,omitempty" jsonschema:"description=done: keep the tab group for the user instead of closing it."`
    Domain    string   `json:"domain,omitempty" jsonschema:"description=clear_site_data: the site to log out, e.g. example.com."`
    Profile   string   `json:"profile,omitempty"`
}
type BrowserEvaluateInput struct {  // tool "browser_evaluate"
    TabID      *int   `json:"tab_id,omitempty"`
    Expression string `json:"expression" jsonschema:"description=A JavaScript expression evaluated in the page; keep it side-effect free when you plan to page through the result."`
    Offset     int    `json:"offset,omitempty" jsonschema:"description=Character offset to continue a truncated result."`
    MaxChars   int    `json:"max_chars,omitempty" jsonschema:"description=Cap on the returned text, default 20000 (max 60000)."`
    Profile    string `json:"profile,omitempty"`
}
```

描述常量（provider-facing，golden 全等值钉死）：

```go
const BrowserToolDescription = "Read the browser through the Forebrain browser extension: the user's own Chrome with their logins. `action` picks one: `status` (is the extension connected), `tabs` (open tabs), `snapshot` (the page's interactive elements as `[eN] role \"name\"` lines — the refs that click, type and fill address; refs expire when the page navigates, so snapshot again), `locate` (elements by text, role or placeholder), `read_text` (the visible page text, or snippets around `find`), `screenshot` (the pixels, for layout-dependent steps; comes back like capture), `wait_for` (text, a selector or a URL change), `console_logs`, `network_log`, `page_health` (for debugging a site). Read-only, never asks for approval. Not connected: run `forebrain browser install`, load the extension in chrome://extensions, retry. Loop: snapshot → act (browser_act) → snapshot; call `done` in browser_act when the browser part is over."
const BrowserActToolDescription = "Act in the user's browser through the Forebrain browser extension: `tab_open` (in this conversation's tab group), `navigate` (a URL, or back / forward / reload), `click` (by `ref` from a snapshot, or `x`,`y` CSS pixels from a screenshot), `hover`, `type` (into a field; `clear`, `submit`), `fill_form` (several fields, each value verified after typing), `press_key` (\"cmd+a Backspace\", \"Enter\"), `scroll`, `upload` (files from this machine), `dialog` (answer an open JS confirm/prompt), `handover` (bring the tab to the front for the user — logins, captchas, payments — and optionally wait), `done` (close the conversation's tab group, or `keep` it), `clear_site_data`, `tab_activate` / `tab_close` / `tab_adopt`. Works in the user's signed-in sessions: page-changing actions ask for approval once per site (remember domain:<host> to stop being asked for that site). Never type passwords or verification codes: call `handover` and tell the user. A NEEDS_HUMAN notice in a result means stop automating that step."
const BrowserEvaluateToolDescription = "Run a JavaScript expression in the page — the user's signed-in session — through the browser extension, and return the result as text (JSON for objects, truncated at max_chars; continue with offset). Asks for approval every time: the expression can read anything the page can, cookies and session data included. Prefer browser snapshot / read_text when they already answer the question."
```

执行流程（`browser_act` 的闸门是承重件）：

1. `st.GuardTool(ctx, <tool>)`；配置 `Browser.EnabledOrDefault()==false` → `fmt.Errorf("browser tools are disabled by agents.defaults.browser.enabled")`；**`r.Deps == nil ||`** `r.Deps.Browser == nil`（评审修正 m3：Deps 可能为 nil，先例 `pkg/run/attachment_estimate.go:14-18` 的 `pageCount()`）或 `len(Status().Connections)==0`（评审二轮 N6：`Listening` 在 Start 后恒为 true，不是「已连接」谓词）→ 返回 `browser.ErrNotConnected` 的固定文案。
2. 解析 action → 扩展侧工具名与 args。**模型 JSON → 线上参数（评审修正 M9：线上一律驼峰，snake_case 原样透传会让扩展读不到 `tabId`、静默作用于错误标签页）**：

   | 模型字段 | 线上参数 | | 模型字段 | 线上参数 |
   | --- | --- | --- | --- | --- |
   | `tab_id` | `tabId` | | `timeout_ms`（wait_for） | `timeoutMs`（args） |
   | `url` | `url` | | `max_chars` | `maxChars` |
   | `query` / `find` / `selector` / `text` / `url_contains` / `gone` | 同名驼峰（`url_contains` → `urlContains`） | | `max_width` / `full_page` | `maxWidth` / `fullPage` |
   | `regex` / `errors_only` / `failed_only` / `limit` | `regex` / `errorsOnly` / `failedOnly` / `limit` | | `url_filter`（network_log） | `urlContains` |
   | `x` / `y` / `button` / `double` / `force` / `ref` | 同名 | | `profile` | 不进 args：放信封 `Request.Profile`（Step 1b 加 `Profile string \`json:"profile,omitempty"\``），Service 按它选连接，扩展忽略；工具层 `req.Profile = in.Profile`，空则取配置 `Browser.Profile`（评审二轮 N6） |
   | `title` / `direction` / `amount` / `kind` / `reason` / `wait_sec` | `title` / `direction` / `amount` / `kind` / `reason` / `waitSec` | | `domain` / `keep` | 同名 |
   | `text` / `clear` / `submit`（type） | `text` / `clear` / `submit` | | `keys`（press_key） | `keys` |
   | `fields`（`[{ref,value}]`） | `fields` | | `paths`（upload） | `paths` |
   | `accept` / `dialog_text`（dialog） | `accept` / `text` | | `expression` / `offset` | 同名 |

   `session = tool.ConversationSessionIDFromContext(ctx)`、`sessionTitle`、`timeoutMs` 放**信封**（评审修正 M10）；`sessionTitle` 取本会话 `tab_open{title}` 记住的标题（评审修正 m11：用包级 `sync.Map` 按 session id 存，子代理的 `tab_open` 才看得到主代理写的标题；空则省略；`done` 成功后删除该 session 的条目——评审二轮 N6）。
3. 审批（仅 `browser_act`；闸门集合与 URL 解析见文首「审批模型」）：
   - 目标 URL 解析后先查 `blocked_hosts`（`safety.WebFetchRuleMatches("domain:"+pattern, url)` 复用匹配器）→ `fmt.Errorf("browser_act %s: %s is blocked by agents.defaults.browser.blocked_hosts", action, host)`。
   - **重新评估规则**（评审修正 B1 第 3 点）：`decision := r.evaluateToolPermission(sessionID, "browser_act", map[string]any{"url": url, "action": action})` → `BehaviorDeny` → `formatPermissionDenyError(decision, "browser_act", payload)`；`BehaviorAllow` → 直接执行不调 hook；其余 → `ApprovalOrDefault() == "never"` 时执行，否则问。
   - 问：`hook := st.ActionHook()`；`hook != nil && ApprovedActionIDFromContext(ctx) == "" && !PolicyApprovedFromContext(ctx)` → `payload := map[string]any{"action": action, "url": url, "tab_id": tabId, "summary": <人读摘要：action + ref/x,y/text 前 40 字>, "rule_content": "domain:"+host}`；`id, ok, err := hook(ctx, "browser_act", payload)`；`ok && id != ""` → `&tool.RequiresActionError{ActionID: id, ActionKind: "browser_act", ToolName: "browser_act", ToolInput: payload}`——**`ToolInput` 必须是 payload 这个 map，不是模型原始入参 `in`**（评审二轮 N1：`rae.ToolInput` 是承重字段，`pkg/process/run_executor.go:298`、`pkg/gateway/approval.go:204/332/430` 都用它调 `turn.BuildToolApprovalRequest` 建 suggestion；click/type 的 `BrowserActInput` 没有 url → `PermissionToolName==""` → `BuildApprovalDecisionOptions` 返回 nil → VS Code/web/子代理路径没有记忆选项。先例 `pkg/tool/file_tools.go:1123` `ToolInput: payload`）。
   - 执行前 args 加 `approvedHost: host`（host 为空——如 `about:blank`——则不闸不传，评审二轮 N6）。**重放竞态**（评审二轮 N6，三轮 MAJOR-1 更正）：ctx 里只有 `ApprovedActionIDFromContext`（`pkg/tool/state.go:330`），但 hook 的 payload 已由 `r.Actions.CreatePending` 持久化（`pkg/state/action_service.go:140-163`，`Action.PayloadJSON :602`），**复核只在 `ApprovedActionIDFromContext(ctx) != ""` 时做**（评审四轮 N2）：规则 Allow 命中（无 action id）直接执行，不走 `Actions.Get`。重放时按先例 `approvedExitPlanAction`（`pkg/run/runner.go:890-914`）取回：`action, err := r.Actions.Get(ctx, id)`；`ErrActionNotFound`/`action.Status != state.ActionApproved`/`action.Kind != "browser_act"`/`PayloadJSON` 解不出 `url` → 报错「the approval no longer matches this call; ask again」让模型重试（重试即重新问）；否则取原审批 `url` 的 host 与本次 `tab_info` 重新解析的 host 比对，不同 → 按 `HOST_CHANGED` 报错让模型重试。不要引入 Runner 级 `sync.Map`（进程重启后的恢复路径落在新建 Runner 上，`gateway/api_extra_approvals.go:1075-1077`、`turn/subagent_approval.go:160`）。`browser_evaluate` 同法。
4. `browser_evaluate`：`AllowEvaluateOrDefault()==false` → 拒绝文案；闸门**不看** `approval`：目标 URL 经 `tab_info` 解析后同样 `evaluateToolPermission(sessionID, "browser_evaluate", {"expression", "url"})`（显式 allow/deny 规则被尊重），其余总是问：`payload := {"expression", "url", "tab_id"}`；`hook(ctx, "browser_evaluate", payload)` → `RequiresActionError{ActionKind:"browser_evaluate", ToolName:"browser_evaluate", ToolInput: payload}`（评审二轮 N1：`ToolInput` 同样必须是 payload map）；通过后 args `{expression, offset, maxChars, approvedHost}`。
5. 超时缺省：`navigate/tab_open` 45s、`screenshot/evaluate` 20s、`wait_for` = timeoutMs+5s、`handover` = waitSec+5s（上限 180s）、其余 15s。
6. 结果：`ok` → `result` 是 `{"text": "...", "image": {"mime": "image/jpeg", "data": "<base64>"}?}`：有 image → 写 `filepath.Join(r.captureDir(), fmt.Sprintf("browser-%d.jpeg", time.Now().UnixNano()))`（目录 0700、文件 0600），`st.ImageInputRefusal(ctx)` 非空 → 报错（同 capture 文案），否则 `llm.ImagePartWithin(path, mime, data, 0)` → `[]llm.ContentPart{llm.Text(text), part}` + `tool.CaptureToolOutput(ctx, tool.ImageReadOutput(path, path, res))`；无 image → `[]llm.ContentPart{llm.Text(text)}`。`*browser.Error` → `fmt.Errorf("%s: %s%s", code, message, hint)`（`NEEDS_HUMAN` 不是 error，是 result.text 里的段落）。
7. `ToolMeta`：`browser` → `Category:"session", ReadOnly:true, ConcurrencySafe:true, InterruptBehavior:"interrupt"`；`browser_act` → `Category:"session", Destructive:true, InterruptBehavior:"interrupt"`；`browser_evaluate` → `Category:"session", Destructive:true, InterruptBehavior:"interrupt"`。

**Verify**：`go test ./pkg/run -run 'Browser' -count=1` → `ok`，新增 `TestBrowserToolDescriptionsAreTheStableText`（三条全等值）、`TestBrowserToolsRegisteredWithSchemas`（三个名字在注册表；`action` 字段在 schema 里）、`TestBrowserToolsRefuseWhenNotConnected`（nil bridge；文案含 `forebrain browser install`）、`TestBrowserActNavigateAsksOncePerDomain`（假 bridge 记录 Call；hook 收到 `kind=browser_act`、`rule_content=domain:github.com`、`url`；返回 `RequiresActionError{ActionKind:"browser_act"}`；在 `r.Actions` 预置一条 `Status: approved`、`Kind: browser_act`、`PayloadJSON` 含该 url 的动作行后，带 `ApprovedActionID` 的 ctx 再调 → Call 的 args 含 `approvedHost: github.com`；预置行的 url 换成别的 host → 返回 `HOST_CHANGED`；预置行缺失 → 报错让模型重试）；再预置一条 `BrowserAct` allow 规则 `domain:github.com` → hook 零调用）、`TestBrowserActClickResolvesTabURLBeforeAsking`（先 `tab_info` 后 `click`，规则按解析出的 host 评估）、`TestBrowserReadOnlyNeverAsks`（status/tabs/snapshot/read_text/screenshot：hook 零调用）、`TestBrowserActNeverApprovalSkipsHook`、`TestBrowserEvaluateAlwaysAsks`（含 `approval: never`）、`TestBrowserBlockedHostsRefuses`、`TestBrowserArgsUseCamelCaseOnTheWire`（假 bridge 断言收到的 args 键名：`tabId`、`maxChars`、`urlContains`、`waitSec`…）、`TestBrowserScreenshotBecomesImagePart`（假 bridge 回 1×1 JPEG base64 → 文件落在 state/capture，parts[1] 是 image）、`TestBrowserScreenshotRefusedWithoutVision`、`TestBrowserDisabledByConfig`。**评审修正 B1 第 5 点（承重）**：审批矩阵里的每条测试都必须经 `newToolPermissionMiddleware` 驱动（范本 `pkg/run/orchestration_llm_test.go` 的 `TestToolPermissionMiddlewareUsesMCPApprovalAnnotations`（约 `:9122-9160`；该文件并行会话在改，按测试名定位，评审四轮）），直接调工具闭包会「测试过、生产仍问」；另加 `TestBrowserToolsThroughMiddleware`：未登记规则时 `browser{snapshot}` 零审批直达工具、`browser_act{click}` 经中间件到达工具闸门后才可能问、`browser_evaluate` 同。**评审二轮 N1**：在 `pkg/turn/approval_test.go` 加 `TestBrowserActApprovalRequestOffersRemember`——用闸门抛出的 `RequiresActionError.ToolInput`（payload map）走 `BuildToolApprovalRequest(ApprovalSource{ToolName:"browser_act", ActionKind:"browser_act", ToolInput: payload})`，断言 `AvailableDecisions` 恰为 `[accept, accept_and_remember, cancel]`、`PrefixRuleContent == "domain:github.com"`；`browser_evaluate` 的 payload 得到 `[accept, cancel]`（这是 VS Code/web/子代理路径看到的选项；`pkg/run` 是 Layer 3 不能 import `pkg/turn`，所以测试放 turn 侧）。

### Step 9: `pkg/process` 启动 + 三表面 + runner pool

`pkg/process/browser.go`（新）：

```go
// StartBrowser runs this process's end of the browser bridge (plan 547):
// it listens on the home's run/browser endpoint and registers a record the
// native-messaging host dials. The port is installed before the listener
// answers, exactly like StartPeers: the tool table sits in the prompt prefix,
// so a call made while the service is still starting answers not-connected.
func (env *Environment) StartBrowser(ctx context.Context, surface string) (stop func()) {
    if env == nil { return func() {} }
    svc, err := browser.Start(ctx, browser.Options{Home: env.Root, Surface: surface, Version: home.Version})
    if err != nil { slog.Warn("browser bridge not started", "err", err); return func() {} }
    env.deps().Browser = svc
    env.browser = svc
    // The port stays installed after stop, exactly like StartPeers
    // (peers.go:319-324): a closed Service answers NOT_CONNECTED, and
    // clearing the field here would race ownerBrowser()/pool builds that
    // read it without a lock. Environment.Close clears env.browser.
    return func() { _ = svc.Close() }
}
```

（评审修正 M1：`Environment` 的 home 字段是 `Root`（`pkg/process/open.go:81`），不是 `Home`；`home.Version` 是 `cmd/forebrain/root.go:34` 用的同一变量；`Environment` 加字段 `browser *browser.Service`（评审二轮 N6）。）

- `pkg/process/open.go` `Close`（`:270`）加兜底：`closeProcessExits()` 之后、peers 之前加 `if env.browser != nil { _ = env.browser.Close(); env.browser = nil }`（与 StartPeers 的 stop 对称；正常路径由表面的 stop 函数先调，Close 只兜底崩溃/漏调）。
- `pkg/process/runner_pool.go:1121` 加 `Browser: baseDeps.Browser,`（评审修正 m9：项目 runner 在 `buildEntryLocked` 构建时复制端口，所以三处 `StartBrowser` 必须先于首次 pool 构建——当前调用点都满足，在 `StartBrowser` 的注释里写明）。
- **子代理**（评审修正 M2，二轮 N4 更正）：`pkg/run/factory.go` 加值接收者访问器，照 `:208 peerDirectory()` / `:220 peerDisplay()` 的写法与 nil 守卫——`func (f Factory) ownerBrowser() BrowserBridge { if f.Owner != nil && f.Owner.Deps != nil && f.Owner.Browser != nil { return f.Owner.Browser }; return nil }`（`Runner` 内嵌 `*Deps`（`runner.go:219-220`），没有 `deps()`；先例名是 `peerDirectory()/peerDisplay()`，不存在 `ownerPeers()`），并在 `:47` 的 `Deps{…}` 字面量里加 `Browser: f.ownerBrowser()`；加 `TestIsolatedRunnerInheritsBrowserPort`。
- 三表面各加一行（与 `StartPeers` 并排，`stop` 存到各自的 stop 字段/局部并在退出时调用）：`pkg/tui/notify.go:1898` 旁 `s.stopBrowser = env.StartBrowser(ctx, "tui")`（若 TUI 的 session 结构体没有该字段则新增并在其 Close 路径调用）；`pkg/gateway/serve_run.go:225` 旁 `stopBrowser := h.StartBrowser(ctx, "gateway")` 并在 `defer`/同处的 stop 调用序列里调用；`pkg/appserver/appserver.go:150` 旁 `stopBrowser := core.Env.StartBrowser(ctx, "app-server")`。
- **注意**：`pkg/tui`、`pkg/gateway` 有并行会话在改（会话锚点 UI 等）。编辑前 `peer_send` 通报文件与范围；只加一行启动、不改其它逻辑。

**Verify**：`go test ./pkg/process -run 'Browser' -count=1` → `ok`（`TestStartBrowserInstallsPortAndRecord`：`StartBrowser` 后 `deps().Browser != nil`、`Status().Listening`、记录文件存在；stop 后记录与 socket 消失、`Call` 返回 NOT_CONNECTED（端口字段保留——评审三轮 MINOR，与 StartPeers 同约定）、再 stop 一次不 panic（幂等）；`Environment.Close` 后 `env.browser == nil`；`TestRunnerPoolCopiesBrowserPort`）；`go test ./pkg/run -run 'TestIsolatedRunnerInheritsBrowserPort' -count=1` → `ok`；`go build ./...` exit 0；`go test ./pkg/tui ./pkg/gateway ./pkg/appserver -run 'Browser|StartPeers' -count=1` → `ok`（若无既有 StartPeers 测试，只要求编译通过＋包级 `go vet` 干净）。

### Step 10: CLI `forebrain browser` + host 分发

`cmd/forebrain/root.go` `Execute()` 开头（`rootCmd.Version` 之前）加：

```go
// Chrome launches the native-messaging host by the link forebrain browser
// install created (plan 547): argv[0] is that link's name, argv[1] the
// calling extension's origin. Host mode speaks only protocol frames on
// stdout, so it must run before cobra touches anything.
if hostMode(os.Args[0]) {
    os.Exit(runBrowserHost(os.Args[1:]))
}

// hostMode（评审修正 m4：Windows 的链接名带 .exe）
func hostMode(argv0 string) bool {
    return strings.TrimSuffix(filepath.Base(argv0), ".exe") == browser.HostLinkName
}
```

`cmd/forebrain/browser.go`（新）：`forebrain browser install [--from DIR] [--home DIR] [--browsers chrome,edge,…] [--no-open]`（`--from` 缺省＝`<可执行文件目录>/browser-extension`，不存在则报错并提示 `make chrome`／550）、`forebrain browser status [--home DIR]`、`forebrain browser uninstall [--home DIR] [--purge]`；`runBrowserHost(args []string, stdin io.Reader, stdout io.Writer) int`（评审二轮 N6：可注入才能测；`origin` 取 `len(args) > 0` 时的 `args[0]`）：`linkPath`：unix 用 `os.Args[0]`（manifest `path` 必为绝对路径＝link 本身；评审三轮 MINOR：Linux 上 `os.Executable()` 经 `/proc/self/exe` 解析到真实二进制，那个目录里没有 marker），Windows 用 `os.Executable()`（Chrome 以相对 manifest 的路径启动，`os.Args[0]` 的目录不一定是 marker 目录；硬链接/复制与 marker 同在 `bin/`）；`home, err := browser.ResolveHome(linkPath)`（评审修正 B3：Chrome 以 GUI 环境拉起 host，不能靠 `FOREBRAIN_HOME`），`browser.RunHost(ctx, stdin, stdout, HostOptions{Home, Version: home.Version, Origin: origin})`，错误打 stderr 返回 1。`cmd/forebrain/root_test.go:20` 期望改为 `[]string{"app-server", "assets", "browser", "gateway", "lsp", "resume"}`。

**Verify**：`go test ./cmd/forebrain -count=1` → `ok`（`TestBrowserInstallCreatesExpectedTree`（临时 `--home` + 临时 `--from` 含最小 manifest.json；`--no-open`）、`TestBrowserStatusPrintsPieces`、`TestHostModeDetectsLinkName`（`forebrain-browser-host`/`…-host.exe` → true；`forebrain` → false）、`TestRunBrowserHostExitsOnStdinEOF`（先 `t.Setenv("FOREBRAIN_HOME", t.TempDir())`——评审四轮 N3：否则 host 会去扫真实 `~/.forebrain/run/browser/`；再直接调 `runBrowserHost(nil, strings.NewReader(""), &out)` → 返回 0、`out.Len() == 0`——评审修正 M8：`Execute()` 会 `os.Exit`，不能在进程内测；无 harness 记录时 host 只扫描、stdin EOF 即返回））；`gofmt -l cmd` 空。

### Step 11: 三端审批文案、工具清单守卫与卡片标题（评审修正 M6）

- `pkg/tui/overlays.go:2075` 的 map 加三条：`"browser": fixed("Read the browser?")`（只读工具在操作员写了 ask 规则时才会用到）、`"browser_act": fixed("Let the agent do this in your browser?")`、`"browser_evaluate": fixed("Run this JavaScript in the page?")`；在该 overlay 的 web_fetch 事实行附近（`:935`）为 `browser_act` 写事实行 `Action: <action>`、`Site: <url>`（取 payload `action`/`url`）。
- `pkg/tui/overlays_test.go:6208 runRegisteredTools` 加 `"browser", "browser_act", "browser_evaluate"`（否则 `TestEveryBuiltInToolHasAnApprovalTitle` 不检查它们；加了之后它要求三处表项都存在）。
- `frontend/src/lib/approvalGates.ts`：三个名字各加最小表项（照 `web_fetch` 条目的形状：question/accept/remember/decline 四条文案；`browser_act` 的 remember 文案「不再询问 {host}」）。
- `editors/vscode/src/approvalText.ts` + `editors/vscode/l10n/bundle.l10n.zh-cn.json` + `editors/vscode/src/approvalText.test.ts`：三个名字各加最小表项（照 `web_fetch` 条目；先例提交 `93846d19`）。
- 卡片标题守卫的实现是 **`pkg/tool/header_parts.go`**（评审二轮 N3 更正：`DisplayHeaderParts` `:26` 的 `switch`，先例 `:608-609` `case lower == "subagent_send": action = headerStateAction(isFailed, isRunning || isPending, "Started background subagent", "Starting background subagent", "Failed to start background subagent")`；`default` `:667-687` 才产出 Called/Calling/Failed to call 兜底动词；`headerStateAction(isFailed, isPending, done, progressive, failed)` `:748` 要三个短语——评审三轮 MINOR）：加三个 case——`case lower == "browser": headerStateAction(isFailed, isRunning || isPending, "Read the browser", "Reading the browser", "Failed to read the browser")`、`case lower == "browser_act": …, "Acted in the browser", "Acting in the browser", "Failed to act in the browser"`、`case lower == "browser_evaluate": …, "Evaluated in the page", "Evaluating in the page", "Failed to evaluate in the page"`。`display_header.go` 的 `FailedActionPhrase` 只被 default 分支调用，**不改**（评审三轮：Scope 相应收窄为只改 header_parts.go）。550 Step 9 只补卡片事实（`card_facts.go`）与 `cardview/render.go:121` 的 body 开关，标题不动。

**Verify**：`go test ./pkg/tui -run 'Approval|ToolHeader|CardHead' -count=1` → `ok`（含 `TestEveryBuiltInToolHasAnApprovalTitle`、`TestEveryBuiltInToolCardHeadHasItsOwnWords`，新增 `TestApprovalQuestionForBrowserKinds`）；`cd frontend && pnpm typecheck && pnpm exec vitest run src/lib/approvalGates.test.ts`（若该测试文件不存在则只跑 typecheck）；`cd editors/vscode && npm run typecheck && npm test` → 通过。

### Step 12: 全量门禁

**Verify**：`gofmt -l cmd pkg plugins` 空；`go vet -tags fts5 ./...` exit 0；`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` 无 FAIL；`go test ./pkg/architecture -count=1` → `ok`。

## Test plan

- 新测试文件：`pkg/browser/{protocol,nativemsg,record,endpoint,service,host,install}_test.go`、`pkg/run/browser_test.go`、`pkg/process/browser_test.go`、`cmd/forebrain/browser_test.go`；扩展：`pkg/safety/permission_rules_test.go`、`pkg/safety/runtime_test.go`、`pkg/turn/approval_test.go`、`pkg/run/permissions_test.go`、`pkg/config/agents_test.go`、`pkg/tui/overlays_test.go`。
- 结构范本：工具 golden 测试照 `pkg/run/capture_test.go` 与 545 的 `TestPeerToolDescriptionsAreTheStableText`（全等值）；审批矩阵照 `pkg/tool/request_permissions_test.go` 的假 `State`/hook 写法。
- 覆盖路径：正常（request/response、图片、三工具）；失败（未连接、超时、连接断开、EXT_DISABLED、HOST_CHANGED 透传、blocked_hosts、无视觉模型、禁用）；审批（ask/never/evaluate 永远问/记忆规则前缀/无 host 的 about:blank 不问）；安装（只写存在的浏览器、幂等、卸载）。

## Done criteria

- [ ] `gofmt -l cmd pkg plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0；`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./pkg/browser` 与 `GOOS=linux` 同款 exit 0
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` 无 FAIL；`./pkg/browser` 全部测试存在并通过
- [ ] `grep -n '"browser": 1' pkg/architecture/cache_test.go` 命中；`grep -n '"run":     {current: 15' pkg/architecture/cache_test.go` 命中；`grep -n '"process": {current: 22' pkg/architecture/cache_test.go` 命中；`go test ./pkg/architecture` ok
- [ ] `grep -n 'RegisterBrowserTools' pkg/run/runner.go` 恰 1 行；`grep -ci 'browser_act' pkg/safety/permission_rules.go pkg/run/permissions.go pkg/turn/approval.go` 每文件 ≥1；`grep -ci 'browseract' pkg/safety/engine.go pkg/safety/runtime.go pkg/safety/permission_types.go pkg/turn/approval.go` 每文件 ≥1（评审二轮 N6：这几个文件里只会出现驼峰 `BrowserAct`）；`grep -n '"browser":' pkg/safety/engine.go` 命中（approvalFreeTools）；`grep -n '"browser_act", "browser_evaluate"' pkg/run/permissions.go` 命中（toolOwnsApprovalProtocol）
- [ ] `grep -n 'StartBrowser' pkg/tui/notify.go pkg/gateway/serve_run.go pkg/appserver/appserver.go` 每文件恰 1 行；`grep -n 'ownerBrowser' pkg/run/factory.go` ≥2 行
- [ ] `grep -n 'browser' pkg/tui/overlays_test.go frontend/src/lib/approvalGates.ts editors/vscode/src/approvalText.ts pkg/tool/header_parts.go` 每文件 ≥1 行；`git diff --stat 39d89faf -- pkg/tool/display_header.go` 为空（不改它）
- [ ] `go test ./cmd/forebrain -run 'Browser|HostMode|Visible' -count=1` ok（含更新后的可见命令列表）
- [ ] `git status --porcelain` 只含 in-scope 文件（`pkg/browser/` 新目录、上列文件）
- [ ] `plans/README.md` 547 状态行更新

## STOP conditions

- 漂移检查发现 in-scope 文件内容与「Current state」摘录不一致（行号漂移不算）。
- `pkg/architecture` 在加入 `"browser": 1`、`run: 15`、`process: 22` 后仍有其它守卫失败（例如对 Layer 1 包或 `target: -1` 项另有硬性要求），两次合理修复仍不过。
- `pkg/peer` 的对端凭据系统调用序列在 darwin 上无法照抄通过（编译或行为不符），且 `pkg/peer` 自身测试同样依赖未文档化行为。
- Chrome 官方文档的 Edge/Brave/Chromium/Arc/Vivaldi manifest 位置与本机实际不符（以本机 `chrome://version` 的 Profile path 反推为准；仍不确定则只写 Chrome 并在报告里说明）。
- 任一步验证两次失败；需要改 out-of-scope 文件。
- 并行会话正在改 `pkg/tui/notify.go`、`pkg/gateway/serve_run.go`、`pkg/appserver/appserver.go`、`pkg/tui/overlays.go`：`peer_send` 协调后仍被要求回避 → 停下报告，不合并/不回滚他人改动。

## Maintenance notes

- **协议是两份计划的契约**：550 的扩展按文首「协议 v1」实现；任何字段变更两处同改并在 `protocol_test.go` 钉死。
- **Windows 命名管道留 v2**：本期 `endpoint_windows.go` 用回环 TCP + token（token 只在用户目录 0600 记录里），下一期把 `pkg/peer` 的手写 named pipe 抽成可复用的内部包后替换。
- **多 Chrome profile**：每个 profile 的扩展各拉起一个 host，都连到每个 harness；`Status().Connections` 列出它们，`agents.defaults.browser.profile` 或工具参数 `profile` 选路。
- **子代理**：浏览器工具对子代理与普通工具同等；若将来要禁止 explore 子代理用 `browser_act`，改 `pkg/agent/subagent_defs.go` 的策略表，不改工具。
- **评审重点**：① 审批边界的三处登记（`approvalFreeTools`/`toolOwnsApprovalProtocol`/`BuildApprovalDecisionOptions`）与工具闸门内的规则重评估（记忆的 `domain:<host>` 只在这条路上匹配）；② host 的 stdout 纪律（任何调试输出都不得进 stdout）与 home 标记文件；③ `Call` 的超时与连接关闭竞态（pending 全部有出口，含 `bye`）；④ 安装器只写存在的浏览器目录、幂等、卸载不误删用户文件。
- **既有相邻问题（评审发现，不在本计划范围，留 owner 决定是否立项）**：`web_fetch` 的工具内闸门（`pkg/tool/web_tools.go:247-262`）在生产里**不可达**——通用中间件先于它用模型原始参数发问；因其 `domain:` 前缀由 `BuildToolApprovalSuggestion` 的 WebFetch 分支从 payload `url` 推出，记忆规则仍然可用，但 `gated`/`webFetchPreapprovedHosts`（`:130`）预批准列表实际不生效（公共文档站仍会被问）。
- **刻意不做**：Chrome Web Store 上架与 CRX——**已由 owner 裁决「必须上架」并立项 [553](553-browser-web-store.md)**（本计划的安装器 `--from` 是开发路径，553 把它改名 `--unpacked`、默认模式改为商店分发：macOS 用户级/Windows 注册表外部扩展登记 + 打开商店页，native host manifest 不变；553 Step 0 还可能把本计划钉死的扩展公钥/ID 回填为商店分配的身份）；`chrome://`、Web Store 等受保护页由扩展侧硬拒（550）；TUI/web 的浏览器连接状态面板（550 之后）。**2026-12-21 更新**：owner 改裁决不上架商店，553 转 REJECTED；分发走 npm 平台包随带 `browser-extension/` ＋ `forebrain browser install`（见 README 顶部裁决条），扩展公钥/ID 保持钉死值，无回填。

## 评审记录（独立 plan 评审子代理零上下文冷读；文件头的 Review rounds 由写入钩子维护，只记官方 `/review-plan` 门的轮次，这里是实际记录）

- **一轮**（基线 `2cd03eca` 实核＋探针复现）→ NEEDS-REWORK：B1 审批边界是通用中间件（`permissions.go:46-128`、`engine.go:137-170`）而非工具内闸门，须登记 `approvalFreeTools`/`toolOwnsApprovalProtocol`/`BuildApprovalDecisionOptions` 三处并在闸门内重评估规则；B2 `process` 扇出 21→22（`target:-1` 不豁免增长）；B3 host 无 `FOREBRAIN_HOME`，需 home 标记文件；M1 `env.Root`；M2 子代理 Deps 字面量；M3 Service 回 `hello_ack`；M4 超时上限 180s；M5「不再询问」是 `accept_and_remember`→local settings；M6 三端枚举守卫；M7 闸门集合；M8 `Execute()` 不可测；M9 驼峰映射表；M10 信封字段；m1–m11 引用/边界修正。全部折入。
- **二轮** → NEEDS-REWORK：N1 `RequiresActionError.ToolInput` 须为 payload map（VS Code/web/子代理路径建 suggestion 用它）；N2 host 向晚加入的 harness 重放缓存的 `hello`；N3 卡头守卫在 `header_parts.go`；N4 访问器命名；N5 `setApprovalDestinations`；N6 十处（about:blank、Profile 路由、sessionTitle 清理、Done grep、Scope sys_*、Close 兜底等）。全部折入。
- **三轮** → NEEDS-REWORK：MAJOR-1 重放竞态改用 `r.Actions.Get`（先例 `approvedExitPlanAction`）而非 `sync.Map`；MINOR：stop 闭包保留端口、Close 幂等、`os.Args[0]`/`os.Executable` 平台规则、`headerStateAction` 三短语、引用行号、NOT_CONNECTED Message/Hint。全部折入。
- **四轮** → **SOUND**；派发前小修三条已折入：基线重钉 `545076c0`、`Actions.Get` 仅在带 ApprovedActionID 时做、`TestRunBrowserHostExitsOnStdinEOF` 设临时 `FOREBRAIN_HOME`；`@types/chrome` 自带 `chrome.debugger` 类型。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核；0 修订轮）
- **Worktree / branch**: `.worktrees/exec-547-browser-bridge-core` / `exec-547-browser-bridge-core`
- **Base commit**: `8bde2304`（派发时 dev HEAD，含 plan 552）
- **Executor commits**: 12 笔 `da1fe585`…`fc0c98fa`（每步一笔 + 全量门禁发现的两笔 fix `3dc635b9`、`fc0c98fa`），60 文件 +7516/−8，DCO；最新 `fc0c98fa`
- **Merge**: 已按 owner 常设规则 ff-only 合入 dev `8bde2304..fc0c98fa`（未 push）；worktree 与分支 `exec-547-browser-bridge-core` 已删除
- **Tasks**: Steps 1–12 全部完成（协议/帧/记录 → 端点 → Service → host 中继 → 安装器+ExtensionID → 配置+架构表 → 审批接线 → 三个 `pkg/run` 工具 → `pkg/process` 启动+三表面+pool+factory → CLI+host 分发 → 三端审批文案+卡头 → 全量门禁）
- **Deviations**（均已 agent 说明并接受）:
  - Scope 外两处必要文件：`frontend/src/locales/index.ts`（+6 行：`chat.browserQuestion`/`chat.browserActQuestion`/`chat.browserEvaluateQuestion` 中英，`approvalGates.ts` 的 `t()` 键必须有文案）；`pkg/process/config_defaults.go`（+7 行：`Browser.Enabled/AllowEvaluate/Approval` 显式默认值，既有守卫 `TestStoredConfigDefaultsCoverEveryField` 要求新字段有 stored default）
  - `pkg/tui/chat_session.go` 加 `stopBrowser` 字段并在 `Close` 调用（Step 9 括注允许）；`pkg/run/permissions_test.go`、`pkg/safety/permission_rules_test.go` 等测试文件符合 Test plan 的「扩展」清单
  - 命名：安装器 `Status(home)` 与 Service 状态类型冲突 → Service 的返回类型名 `browser.ServiceStatus`；`browser.NotConnectedMessage(home)` 抽成一处供 service 与工具层共用
  - `ReadNative` 接受 0 长度载荷（计划测试要求空载荷 round-trip）
  - `BuildToolApprovalSuggestion` 对空 URL 的 `browser_act` 仍返回 `PermissionToolName: "BrowserAct"`（无 exact/prefix），保留卡片的 accept/cancel 选项（计划摘录为返回空 suggestion）
  - 安装器平台函数放在 `sys_*.go` 而非新增 `install_windows.go` 等超出 Scope 文件表的文件
  - `forebrain browser … --home DIR` 复用 root 持久 `--home` flag（写 `FOREBRAIN_HOME`）；`hostMode` 同时识别 `/` 与 `\`
  - 全量门禁首轮抓到两个真实失败并修：`pkg/process` 新字段缺 stored default、`pkg/run/browser.go` 的 `jsonschema:"description=…"` 逗号截断（改用 `jsonschema_description`）
  - 前端环境：`pnpm typecheck` 在 worktree **基线即失败**（vue-tsc 于多处无关文件报 TS7006），故前端证据为 `vitest src/lib/approvalGates.test.ts` 20/20 + VS Code `npm run typecheck` 与 `npm test` 通过；web 端 `accept_and_remember` 按钮文案走既有 `usePendingActions.ts` 通用 `chat.approvalScopeAlways`（不在 Scope）
  - 未做：真实 Chrome/扩展联调（550 范围）、Windows 真机注册表（仅交叉编译 vet）
- **Verification run by tech lead (in worktree)**:
  - Scope: `git diff --stat 8bde2304..HEAD` = 60 文件（全部在 Scope 或上列已记偏差），worktree `git status --porcelain` 空；diff 全文审阅，新测试断言有效。
  - Done 判据 greps 全过：`"browser": 1`（:412）、`"run": {current: 15`（:225）、`"process": {current: 22`（:249）、`RegisterBrowserTools` 于 runner.go 恰 1 行（:1366）、`browser_act`/`browseract` 在各表各 ≥1、`"browser":` 于 engine.go:484、`"browser_act", "browser_evaluate"` 于 permissions.go:455、`StartBrowser` 三表面各恰 1 行（notify:1907 / serve_run:230 / appserver:154）、`ownerBrowser` factory.go ≥2 行、四端表项 ≥1、`git diff --stat 39d89faf -- pkg/tool/display_header.go` 空。
  - `gofmt -l cmd pkg plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0；`CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go vet ./pkg/browser` 与 `GOOS=linux` exit 0。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/browser -count=1` → ok（1.658s）。
  - 聚焦包全 ok：run 57.9s / safety 10.2s / turn 5.3s / config 2.4s / process 62.9s / architecture 3.6s / cmd/forebrain 21.8s。
  - `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Approval|ToolHeader|CardHead' -count=1` → ok（26.3s）。
  - 前端 `pnpm exec vitest run src/lib/approvalGates.test.ts` → 20 passed；`editors/vscode` `npm run typecheck` ok、`npm test` → 179 pass / 1 skipped / 0 fail。
  - 全量门禁：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` → exit 0，全部包 `ok`（pkg/tui 234.6s、pkg/run 57.6s、pkg/process 63.5s、pkg/browser 3.7s、pkg/architecture 4.0s，无 FAIL）。
- **TUI 真机后续（owner 2026-12-21 要求）**: 真机 TUI 走查（run-forebrain driver + 真 Chrome 159）验证了 TUI 端 `browser`/`browser_act`/`browser_evaluate` 闭环（审批卡、记住站点规则、只读免问、截图 image chip、done 关组、HOST_CHANGED 重放保护），并发现 3 处审批卡呈现缺陷 → 立 [555](555-tui-browser-approval-card.md) 修复并真机复验通过（详见 [550](550-browser-chrome-extension.md) Implementation Status）。
- **2026-12-21 收尾复核（dev `e9a0b735`）**: Done 判据 greps 全过（architecture 三预算、`RegisterBrowserTools` 恰 1 行、`browser_act`/`BrowserAct` 各表、approvalFreeTools/toolOwnsApprovalProtocol、三表面 `StartBrowser` 各恰 1 行、`ownerBrowser` ≥2、四端文案表项、`display_header.go` 相对 39d89faf 无变更）；`gofmt -l cmd pkg plugins` 空、`go test -tags fts5 ./pkg/browser ./pkg/architecture` ok、`go test -tags fts5 ./cmd/forebrain -run 'Browser|HostMode|Visible'` ok、`go vet` darwin（fts5）/windows/amd64/linux/amd64 三平台 exit 0。**限制（非阻塞）**：Windows 真机注册表写入仍未实测（本机 macOS，无 Windows 机器）——Windows 路径目前仅交叉编译 vet ＋ 单测覆盖，留待有 Windows 机器时补验。
