# 457 — MiniMax M 计划订阅登录（TUI / 网页 / VS Code 三端自闭环）

- **状态**：DONE（dev 工作区未提交，基线 `a55d086e`）
- **日期**：2026-12-07
- **优先级/工作量**：P0 / L
- **来源**：owner 指令「分析 `/Users/doudou/workspace/unionj-cloud/cli` 与
  `/Users/doudou/workspace/unionj-cloud/minimax-code` 两个项目里 MiniMax M 计划订阅
  登录、以及用 M 计划额度调用 LLM 的全套源码，严格对齐协议和语义、伪造 minimax-code
  请求头，给 forebrain harness 新增 MiniMax M 计划订阅登录，并在 TUI `/connect`、web
  模型管理、VS Code 插件模型管理里新增登录入口与 UI/UX，作为产品功能自闭环」

## 1. 结论（做了什么）

一个订阅实现接入既有注册表，三端零分支获得入口：

- 新增 `pkg/llm/minimax`：两套 grant × 两个账号体系 = 四个 provider id 的设备码登录、
  凭据存储/刷新/撤销、伪造官方客户端身份的 Transport、模型列表、M 计划额度解析。
- 新增 `pkg/subscription/minimax.go`（+ `usage.go`）：四个登录行
  `minimax-mcode` / `minimax-mcode-cn` / `minimax-mplan` / `minimax-mplan-cn`，
  注册进 `Registry()`，与 ChatGPT / OpenCode / 火山方舟同构。
- `pkg/config` 四个登录型 provider 行；`pkg/run` 用 Anthropic Messages 客户端 +
  Transport 构建；`pkg/process` 把四个凭据存进 `fb_config`（`auth.<provider>`）。
- 额度：`subscription.UsageReader` 能力 + `GET /api/subscriptions/:id/usage` +
  TUI 账号页一行 + web 账号条一行 + VS Code 账号行一行（i18n zh/en）。

## 2. 协议取证（两个参考项目 + 线上探针）

### 2.1 两套 grant 的语义

| 项 | MiniMax Code（agent 产品） | CLI grant（第三方工具线路） |
| --- | --- | --- |
| client_id | `mcode-public` | `659cf4c1-615c-45f6-a5f6-4bf15eb476e5` |
| scope | `agent.default` | `openid profile coding_plan` |
| audience | `agent-backend` | 无 |
| 账号站（国际/国内） | `account.minimax.io` / `account.minimax.cn` | `account.minimax.io` / `account.minimaxi.com` |
| 推理根 | `agent.minimax.io/mavis/api/v1/llm` / `agent.minimax.cn/...` | `api.minimax.io/anthropic` / `api.minimax.cn/anthropic` |
| 额度 | `platform.minimax.io/v1/api/openplatform/coding_plan/remains`（国内 `www.minimaxi.com/...`） | `api.minimax.io/v1/token_plan/remains`（国内 `api.minimax.cn`） |

来源：
- `cli/src/auth/oauth.ts`（device code + PKCE、`expired_in` 绝对毫秒、`interval` 毫秒、state 回显）、
  `cli/src/auth/refresh.ts`（refresh 轮换、4xx 立即失败）、`cli/src/config/schema.ts`
  （`OAUTH_HOSTS`）、`cli/src/agent/configurator.ts:63-70`（`{host}/anthropic`）、
  `cli/src/client/endpoints.ts`（`/anthropic/v1/messages`、`/v1/token_plan/remains`）、
  `cli/src/utils/quota.ts`（`*_usage_count` 歧义的解释规则）、`cli/src/types/api.ts:415-436`。
- `minimax-code/packages/oauth-core/src/contracts.ts`（client/scope/audience）、
  `endpoint-config.ts`（两地区账号站）、`oauth-client.ts`（两种响应形态、
  `status` 轮询值 pending/slow_down/denied/expired、token 解析要求 bearer + scope）、
  `packages/config/src/config.ts:1668-1671`（推理根 `.../mavis/api/v1/llm/v1`）、
  `provider-auth-mode.ts`（managed host）、
  `packages/local-runtime-v2/.../model-resolver-helpers.ts`（伪造头：
  `User-Agent: MiniMaxAgent`、`X-Mavis-Session-Id/Agent-Id/Timezone-Offset`，
  managed 路线另加 `X-Mavis-Turn-Id/Turn-Phase`；`x-api-key` 占位 `sk-xxx` 来自
  `local-model-resolver.ts:94`）、`packages/shared/src/minimax-code-user-agent.ts`、
  `packages/tui/src/account/matrix-account-client.ts`（额度端点与
  `current_interval_*` / `current_weekly_*` / `status==3` 语义）。

### 2.2 线上探针（无凭据，2026-12-07，走本机 7897 代理）

```
POST account.minimax.io/oauth2/device/code  (mcode-public/agent.default/agent-backend)
 → 200 {"device_code":"…","expires_in":300,"interval":3,"user_code":"…","verification_uri_complete":"…"}
POST account.minimax.cn/oauth2/device/code  → 200 同上
POST account.minimax.io/oauth2/device/code  (CLI client_id + coding_plan)
 → 200 {"base_resp":{…},"expired_in":1796621094989,"interval":3000,"state":"xyz","user_code":"…"}
POST account.minimaxi.com/oauth2/device/code (国内 CLI)  → 200 同上（expired_in 绝对毫秒）
POST account.minimax.io/oauth2/token (device_code grant) → 400 {"error":"authorization_pending"}
POST agent.minimax.io|cn/mavis/api/v1/llm/v1/messages → 401 {"code":401,"message":"token is required"}
GET  agent.minimax.io|cn/mavis/api/v1/llm/v1/models   → 401 同上（bogus bearer → "auth failed"）
GET  api.minimax.io|cn/v1/token_plan/remains          → 1004 "carry the API secret key in Authorization"
GET  platform.minimax.io / www.minimaxi.com  …/coding_plan/remains → 1004 "cookie is missing"
POST api.minimax.io/anthropic/v1/messages (无凭据)     → 401 "carry the API secret key in the 'X-Api-Key' field"
GET  api.minimax.io/anthropic/v1/models               → 401 同上
```

由此确定：两种 device-code 响应形态都由服务端按 client_id 决定（实现必须都读）；
两个推理根都真实存在；`x-api-key` 在 CLI grant 线路上是「API key 凭据」，所以登录
请求不能带占位值（否则会被当作坏 key）。

### 2.3 owner 裁决（AskUserQuestion，2026-12-07）

1. 登录链路：**两条都做**（MiniMax Code 身份 + CLI grant 身份）。
2. 地区：**两个入口**（国际站 / 国内）。
3. 模型清单：**实时列表 + 内置回落**。
4. 额度：**本期一并做**（5 小时/周剩余）。

## 3. 实现地图

| 文件 | 作用 |
| --- | --- |
| `pkg/llm/minimax/doc.go` | 协议说明（两套 grant、两种响应形态、伪造头的边界、Turn 头为何不发） |
| `pkg/llm/minimax/endpoints.go` | provider id 编解码、hosts、client/scope/audience、User-Agent、凭据文件名 |
| `pkg/llm/minimax/auth.go` | `Credentials`、进程内 store 端口、加载/保存/清除（0600 原子写） |
| `pkg/llm/minimax/login.go` | device-code 流程（两种形态、PKCE、state、轮询状态、两种过期字段）、refresh、revoke、JWT claims 取名 |
| `pkg/llm/minimax/transport.go` | Bearer + 身份头、按文件互斥的刷新、被轮换登录的接管 |
| `pkg/llm/minimax/models.go` | `GET {base}/v1/models`（`data[].id` 与 `models[]` 两种形态）、内置回落 id |
| `pkg/llm/minimax/usage.go` | `model_remains` 解析（百分比优先、遗留计数读法、unlimited、周倍率、视频额度跳过） |
| `pkg/subscription/minimax.go` | 四个登录行：Probe（本地）、Start、Offers（实时+回落）、Provision（登录即凭据 + `catalog_provider=minimax`）、Account、Logout（本地必成、撤销尽力）、Usage |
| `pkg/subscription/usage.go` | `UsageReader` 能力与三端渲染的窗口模型 |
| `pkg/subscription/registry.go` | 四个入口追加在三个内置订阅之后 |
| `pkg/config/provider_registry.go` | 四个登录型 provider 行（端点常量复制 + 注释） |
| `pkg/llm/catalog.go` | `LoginBackedProvider` 认这四个 id |
| `pkg/run/config.go` | `newMiniMaxLLM`：登录必存在，Messages 客户端 + Transport |
| `pkg/process/config_db.go` | `auth.<provider>` 四个凭据行（`minimax.SetCredentialsStore`） |
| `pkg/gateway/subscriptions_api.go` + `api_extra.go` | `GET /api/subscriptions/:id/usage` |
| `pkg/tui/setup.go` | 账号页额度行（每会话一次读取、失败不打印） |
| `frontend/src/{lib/api.ts,components/models/SubscriptionLoginFlow.vue,locales/index.ts}` | 账号条额度行 + 四个 i18n 键 |
| `editors/vscode/webview/src/components/settings/{AccountRow.vue,AccountSettingsPage.vue,settings.css}` | 账号行额度行 |
| `pkg/architecture/{cache_test.go,testdata/graph.json}` | `llm/minimax` 登记为允许的 provider adapter；包图重生成 |

## 4. 取舍（写进代码注释的边界）

- **Probe 只读本地**：provider 页一次要列 7 个订阅，四个网络探测会让设置页变慢；
  登录失效会在第一次请求时报「login expired; run /connect again」。
- **Offer 不写窗口/输入/档位**：这些由行上的 `catalog_provider=minimax` 从
  `assets/models.json` 取（单一口径），实时列表只提供 id 与显示名。
- **Turn 标签头不发**：`X-Mavis-Turn-Id/Turn-Phase`（initial/iteration/compaction）是
  网关的度量标签，本客户端一轮一次调用无从判断；缺标签只影响诊断，不影响鉴权。
- **Logout 的撤销是尽力**：本机登录必须删掉，账号站不可达时仍算退出成功（否则离线
  就退不出去）；这是「静默失败」的刻意例外，语义是「退出 = 删本机登录」。

### 4.1 三端文案（owner 2026-12-07 追加裁决）

「必须使用 frontend-design 技能，且禁止在 TUI/web/VS Code 添加任何说明文案，严格极简」。
额度因此只画数字与两个窗口标签，不写句子：
`5h 58% · wk 12%`（TUI/英文）、`5h 58% · 周 12%`（中文）、不限量写 `5h ∞`。
没有新增图标、边框、底色或标题；字号与位置沿用账号副行（web 12px、VS Code 11.5px、
TUI 面板正文），颜色用既有 muted token。i18n 只留 `models.usageInterval` 与
`models.usageWeek` 两个标签键。

## 5. 验证（本机亲跑）

| 门禁 | 结果 |
| --- | --- |
| `go build ./pkg/llm/minimax ./pkg/subscription ./pkg/config ./pkg/run ./pkg/process ./pkg/gateway ./pkg/tui` | 通过 |
| `gofmt -l pkg cmd third_party plugins` | 空 |
| `go vet ./pkg/{llm/minimax,subscription,config,run,process,gateway,tui,architecture}` | 静默 |
| `go test ./pkg/llm/minimax ./pkg/subscription ./pkg/config` | ok（新增 20+ 例） |
| `go test ./pkg/run ./pkg/gateway ./pkg/process` | ok |
| `go test ./pkg/tui` | ok（234s） |
| `go test ./pkg/architecture` | ok（含 `TestPackageShape` 新登记） |
| `frontend: vue-tsc --noEmit` | 0 错 |
| `frontend: vitest run` | 1766 passed |
| `webview: vue-tsc --noEmit` + `vitest run` | 0 错 / 177 passed |
| 真机探针（`go run` 调用本包，两个 grant 各一次） | mcode/global 与 mplan/cn 都返回 `requesting_code → waiting_authorization`、真实预填授权 URL 与用户码；mcode 走标准形态（`expires_in` 300s），mplan 走账号站形态（`expired_in` 绝对毫秒、`interval` 3000ms、state 回显） |

## 6. 遗留（需 real 账号才能闭环的部分）

1. **没有跑过真登录**：设备码流程按官方两份实现与线上探针实现，但没有 owner 账号完成
   一次授权，因此「M 计划额度是否对该 client_id 的 token 在 `agent.minimax.*/mavis/...`
   上放行」只能在首次真实登录时确认。若该后端拒绝，备用线路是 CLI grant 的
   `api.minimax.*/anthropic`（同一份代码里已实现，切 provider id 即可）。
2. **实时模型列表的响应体**只按 Anthropic/OpenAI 兼容形态（`data[].id`）解析并有
   `models[]` 兜底，无凭据时只能确认端点存在（401）；拉不到时回落内置表并标
   `from_static_list`。
3. **额度端点**同理：路径与字段来自两份官方源码，无凭据时只验证到 1004 拒绝；
   读失败时三端都不画额度行（不阻塞登录与对话）。
4. 未做：套餐档位（`token_plan_tier`）与积分余额需要 matrix membership/workspace 接口，
   本期只做两个用量窗口。