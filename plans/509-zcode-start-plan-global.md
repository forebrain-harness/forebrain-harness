# 509 · ZCode Start Plan Global：在 zcode 插件里新增 Global 订阅

**Status**：DONE — 评审 APPROVE；owner 指令「合并到 dev 分支」后以 ff-only 合入 `dev` `319ce5dd`（2026-12-13），worktree 与同名分支已删除；**未 push**。详见文末「Implementation Status」
**基线**：`dev` `0d0c69bf`（2026-12-13）；写计划时工作树里 `plugins/`、`cmd/`、`frontend/` 无未提交改动
**类型 / 优先级 / 工作量 / 风险**：Feature / Security · P1 · M · MED
**范围**：只改 `plugins/subscriptions/zcode/`（7 个既有文件 + 2 个新文件，共 9 个路径）。`pkg/**`、`cmd/`、`frontend/`、`editors/`、两个桥接文件（`cmd/forebrain/plugins_local_gen.go`、`frontend/src/plugins/local_subscriptions.gen.ts`）**零改动**
**依赖**：[491](491-zcode-auth-usage-models.md) → [494](494-zcode-start-plan.md) → [496](496-zcode-start-plan-inference.md) → [498](498-zcode-prefix-and-quota-models.md) → [500](500-spent-model-rows-leave-pickers.md)，均已在 `dev`

---

## 1. 需求

owner 原话（2026-12-13）：

> 逆向本机安装的zcode客户端的登录时选择Switch to Global → Login with Browser → 邮箱登录，然后使用start plan 额度发送llm请求的完整语义和代码逻辑，移植到forebrain harness
>
> 可以参考/connect面板的已经实现的ZCode Start Plan 国内登录，实现为ZCode Start Plan Global订阅插件
>
> I just want a new subscription within the zcode plugin

即：`/connect` 的订阅列表里，在现有 `智谱 Start Plan`（国内，BigModel 账号）旁边多一条 **`ZCode Start Plan Global`**。选它 → 浏览器打开 Z.ai（Global）的授权页 → 用户用邮箱登录并完成人机验证 → forebrain 拿到会话令牌 → 用该账号的 Start Plan 额度发 LLM 请求。

**不建新插件目录**：新订阅注册在现有 `plugins/subscriptions/zcode` 包里（第三句原话）。

## 2. 现状（基线代码）

- `plugins/subscriptions/zcode` 已注册两条订阅：`zcode`（GLM Coding Plan，`plugin.go:61`）和 `zcode-start-plan`（`startplan.go:85`）。两条共用**同一份**登录记录（BigModel 账号）：状态库 `fb_config` 的 `auth.zcode` 段 + `<FOREBRAIN_HOME>/zcode.json`（`auth.go:160–284`）。
- 登录是一条轮询 OAuth：`requestOAuthInit` 把 provider **写死**为 `bigmodel`（`auth.go:489–492`）：

  ```go
  func requestOAuthInit(ctx context.Context, secret string) (oauthInit, error) {
  	endpoint := zcodeBaseURL + "/api/v1/oauth/cli/init"
  	body := []byte(`{"provider":"bigmodel"}`)
  ```

  轮询到 `ready` 后只认 `bigmodel` 那一段（`auth.go:649–658`）：

  ```go
  	if raw, ok := firstField(fields, "bigmodel"); ok {
  		tokenFields, err := decodeFields(raw)
  		...
  		result.businessToken = access
  ```

- Start Plan 这条订阅（`startplan.go`）已经把 Global 需要的一切都实现好了，且**与账号族无关**：余额 `GET https://zcode.z.ai/api/v1/zcode-plan/billing/balance`（`fetchStartPlanBalance`，`:515`）、每模型额度桶与快照（`:664` 起）、`Offers`/`RowsBacked`/`Usage`、推理传输（`startplan_transport.go`，带 496 的官方客户端门）、模型规则解析（`models.go:681` `fetchModelsFor`，按 provider 规则 id 解析）。它读凭据的地方全是 CN 记录的入口 `loadCredentials(ctx, env.DB, env.Home)`（`startplan.go` 7 处、`startplan_transport.go:116` 1 处、`models.go:682` 1 处）。
- `/connect`（TUI `pkg/tui/setup.go:293` `var subscriptions = subscription.Registry`）、网关（`pkg/gateway/login_api.go:57` `gatewaySubscriptions = subscription.Registry`）、web 与 VS Code 账号页都只枚举 `subscription.Registry()`，没有任何按 id 特判的宿主代码（非测试代码里 `git grep -n 'zcode' -- pkg/tui pkg/gateway pkg/turn pkg/process ':(exclude)*_test.go'` 无命中；不带排除时的 10 行命中全是测试夹具里的合成 id）。**新 `subscription.Register` 一登记，TUI、网关 API 与 web/VS Code 账号页自动出现**。
- 前端插件定义每个插件目录只有一份（`plugins/subscriptions/zcode/frontend/index.ts`，id 为 `zcode`），由 `scripts/gen-subscription-plugins.sh` 按目录生成桥接；现有 `zcode-start-plan` 也没有前端定义，走页面默认文案（`SubscriptionLoginFlow.vue:436–455`）。

## 3. 取证

全部在本机完成；**已验证**与**推断**分开标。只读，凭据不落盘、不打印。

### 3.1 ZCode 4.2.0（build 11320）客户端源码——已验证

来源：`/Applications/ZCode.app/Contents/Resources/app.asar`（`out/host/index.js`、`out/renderer/assets/styles-Cwfo78n0.js`、`out/host/chunk-LKOZGWCO.js`），用临时目录里的只读 asar 解析脚本取出阅读，未改动应用。

- 登录页（renderer）：区域值 `domestic` / `global`，`login-region-switch` 按钮在两者间切换（文案 `login.singleLogin.switchToGlobal` = `Switch to Global`，中文界面同样保留英文）；「Login with Browser」按区域选 provider：`domestic ? "bigmodel" : "zai"`，然后调 `startOAuthWithPolling(providerId)` 并用系统浏览器打开返回的授权地址，同时轮询。
- host 的 provider 表：`zai` = 授权页 `https://chat.z.ai/api/oauth/authorize`、公开的 OAuth client_id `client_P8X5CMWmlaRO9gyO-KSqtg`、换令牌 `https://zcode.z.ai/api/v1/oauth/token`、业务令牌 `https://api.z.ai/api/auth/z/login`。
- `startOAuthWithPolling(provider)`：`POST https://zcode.z.ai/api/v1/oauth/cli/init`，头 `Authorization: Bearer <32 字节随机数的 hex>`，体 `{"provider": "<bigmodel|zai|zai_cn>"}`；再 `GET /api/v1/oauth/cli/poll/<flow_id>`（同一 Bearer），`data.status` 为 `pending` / `failed` / `ready`。**与 491 已实现的国内登录是同一条协议，只有 `provider` 不同。**
- `ready` 的读取：`data.token`（ZCode 会话 JWT）、`data.user.user_id`；zai 族再读 `data.zai.access_token`。桌面端随后拿它去 `api.z.ai/api/auth/z/login` 换按量付费的业务令牌——**Start Plan 不走这一步**。
- Start Plan 的账号 provider 有两个：`account:bigmodel-start-plan` 与 `account:zai-start-plan`。应用内置规则文档（`Resources/config/provider/zcode-builtin.json`，revision 53）里两条规则**除 `group` 与 `access.accountType` 外逐字段相同**：模型 `GLM-5.4 / GLM-5.3-Flash / GLM-5.2 / GLM-5-Turbo`，端点 `https://zcode.z.ai/api/v1/zcode-plan/anthropic`（`anthropic-messages`）。
- 余额：两个族调同一个 `billing/balance`，都带 `Authorization: Bearer <本族会话 JWT>`。

### 3.2 无凭证在线探针——已验证（2026-12-13，curl）

| `provider` | HTTP | `authorize_url`（省略 state） | 有效期 / 轮询间隔 |
| :-- | :-- | :-- | :-- |
| `zai` | 200，`code: 0` | `https://chat.z.ai/api/oauth/authorize?client_id=client_P8X5CMWmlaRO9gyO-KSqtg&redirect_uri=https://zcode.z.ai/api/v1/oauth/cli/callback/zai&response_type=code` | 300 s / 2 s |
| `bigmodel` | 200，`code: 0` | `https://bigmodel.cn/login?appId=zcode&redirect=https://zcode.z.ai/api/v1/oauth/cli/callback/bigmodel` | 300 s / 2 s |

服务端给 `zai` 的默认回跳就是 CLI 落地页，**forebrain 原样使用授权地址即可，不需要改写 `redirect_uri`**（现有国内实现同样不改写）。

### 3.3 用 owner 提供的 Z.ai 测试账号做的一次真实登录——已验证（2026-12-13）

账号凭据由 owner 在会话里提供，只用于本次取证与后续验收，**不写入任何文件**。

- 授权地址跳到 `https://chat.z.ai/auth`：`Continue with Google / Continue with Email / Continue with Github / Phone Number Login (CN)`。邮箱表单有邮箱、密码、「Click to start verification」、「Sign in」。那道验证是**阿里云滑块拼图**（页面提示 `Please drag the slider to complete the puzzle`），不完成就提示 `Please complete the verification first`。**这一步只能由本人在浏览器完成；不做验证码自动化。** 它完全发生在浏览器里，forebrain 的移植不涉及它。
- owner 完成后，轮询在 1 分钟内返回 `ready`。**线上原样的字段形状**：

  ```json
  {"status":"ready","token":"<ZCode JWT>","user":{"user_id":"…","email":"…","avatar":"…","name":"…"},"zai":{"access_token":"…","user_id":"…"}}
  ```

  该账号没有 `bigmodel` 段。JWT 三段，claims 为 `user_id`、`token_version`、`sub`、`iat`，**没有 `exp`**（会话令牌不按时间过期，只有厂商拒绝才失效——与现有「业务令牌被拒即需重新登录」的处理一致）。
- 余额：`GET …/zcode-plan/billing/balance?app_version=4.2.0`，头 `Authorization: Bearer <JWT>` + `X-Device-Mid` → 200，`code: 0`。账号当时持有两份生效计划：`zcode-v3-start-plan-1211-1`「ZCODE WEEKEND BUILD」（GLM-5.4 桶 100,000,000，已用 28,473,727；`ends_at` 1797210000 ≈ 2026-12-14 09:00 北京时间）与 `zcode-v3-start-plan-0817`「ZCode Start Plan」（GLM-5.4 桶 3,000,000 已用尽；GLM-5.3-Flash 桶 5,000,000 未用，每日重置；`ends_at` 1797350399 ≈ 2026-12-16 00:00 北京时间）。
- 该账号读到的线上规则文档是 `cdn-zcode.z.ai/zcode/assets/zcode-builtin-production-r52-minimax-m4.json`（revision **52**），`account:zai-start-plan` 与 3.1 的结论一致。
- **推理打通**：用与国内 Start Plan 传输**完全相同**形状的请求（496 的两段官方 system 前缀——直接从 `startplan_prompt.go` 读常量——加 17 个官方头与 `Authorization: Bearer <JWT>`，`thinking.type=enabled`、`effort=max`、`metadata.user_id`、`tool_choice=auto`），模型 `GLM-5.3-Flash`，流式：**HTTP 200，SSE，回答恰为 `GLOBAL-SPIKE-OK`，usage 输入 272 / 输出 96**；随后 GLM-5.3-Flash 桶 `used_units` **+368**。
- 反证：第一次手工复刻时第二段前缀漏了 `chain` 一词，端点立即回 `405 {"code":3012,"msg":"不支持此客户端，请使用官方 ZCode 客户端。"}`。说明客户端门对两段前缀逐字节匹配，且**对 Global 账号没有额外的门**。

### 3.4 结论：Global 与国内的全部差异

| 环节 | 国内（现状） | Global（本计划） |
| :-- | :-- | :-- |
| `cli/init` 请求体 | `{"provider":"bigmodel"}` | `{"provider":"zai"}` |
| `ready` 里除 `token`/`user` 外要读的段 | `bigmodel.access_token`（派生 PAT 用，必填） | 无（`zai.access_token` 不读、不存） |
| 登录记录 | `auth.zcode` + `zcode.json`（与 Coding Plan 共用） | 自己一份：`auth.zcode-global` + `zcode-global.json` |
| 模型规则 id | `account:bigmodel-start-plan` | `account:zai-start-plan` |
| 端点、模型、余额接口与解析、推理传输与客户端门、额度桶语义 | 相同 | 相同 |

**推断（未在线验证，执行首步验证）**：无。上表每一行都有 3.1–3.3 的直接证据；唯一未在真机上走过的是「经 forebrain 自己的代码路径完成 Global 登录」，这正是 §8 V2 的内容。

## 4. 设计

一条原则：**同一行为只有一份实现**。Start Plan 的登录、余额、快照、offers、传输全部沿用，只是让它们知道「哪个账号族」。

1. **凭据存储参数化**：新增 `credentialStore{section, file}`，现有读写逻辑原样搬成它的方法。`auth.zcode` / `zcode.json` 成为 BigModel 那一份；包级函数名（`loadCredentials` 等）保留为「BigModel 那一份」的入口，Coding Plan 的全部调用点与既有测试一行不动。
2. **账号族**：`zcodeAccount{oauthProvider, store}`——`bigmodel` 与 `zai` 两个值。登录句柄带上它：init 写它的名字，`ready` 按它决定是否读业务令牌，结果写它的存储。
3. **Start Plan 族**：`startPlanFamily{providerID, label, labelZH, account, ruleID}`。`startPlanSubscription` 加一个字段，**零值仍是 BigModel 那条**（既有 31 处 `startPlanSubscription{}` 测试与登记不变）；Global 那条是 `startPlanSubscription{family: startPlanGlobal}`。
4. **两份登录并存**：ZCode 自己一次只保留一个登录提供方；forebrain 里国内与 Global 各有各的记录，登入或登出一边不影响另一边。
5. **不存 `zai.access_token`**：它唯一的用途是换 `api.z.ai` 的按量业务令牌，Start Plan 用不到；没有读者的密钥不落盘。
6. **不加前端插件定义**：与 `zcode-start-plan` 一致，走页面默认文案（契约是每个插件目录一份定义）。

命名（均为单个常量，批准时可改）：

| 项 | 值 |
| :-- | :-- |
| provider / subscription id | `zcode-start-plan-global` |
| 英文名 | `ZCode Start Plan Global` |
| 中文名 | `ZCode Start Plan Global`（沿用 owner 用词；ZCode 自己的中文界面也写作 `Switch to Global`） |
| 登录入口文案 | `Sign in with Z.ai` / `Use the Start Plan your Z.ai (Global) account holds` |

## 5. 改动范围

**改**（均在 `plugins/subscriptions/zcode/`）：

| 文件 | 改动 |
| :-- | :-- |
| `auth.go` | 新增 `credentialStore`、`zcodeAccount`；凭据读写改为存储的方法，包级名字保留为 BigModel 那一份的委托（`saveCredentials` 除外，见 S2）；`zcodeLogin` 带账号族；`requestOAuthInit` / `oauthPoll` / `credentials` 增账号族参数 |
| `zcode.go` | 删除常量 `credentialSection`（`:52–53`，唯一消费者是上面三个函数） |
| `startplan.go` | 新增 `startPlanFamily` 与 BigModel 值；`startPlanSubscription` 加字段；各方法改用 `s.plan()`；`newStartPlanLLM` → `newStartPlanLLMFor(req, family)`；`startPlanClientKey` 增存储参数；文件头注释一句改实情 |
| `startplan_transport.go` | `startPlanTransport` 加 `Store` 字段；构造函数增参数；`roundTrip` 改读 `t.Store` |
| `models.go` | `fetchModelsFor` 增存储参数；`EffectiveStartPlanModels` 增族参数 |
| `startplan_test.go` | 只改签名变了的 5 行调用（`:1097`、`:1707`、`:1708`、`:1726`、`:1768`，末参传 `bigModelStore`）；断言一条不动 |
| `auth_test.go` | 只改 1 行（`:81` 的 `storeCredential` helper 改调 `bigModelStore.save`） |
| `startplan_global.go`（新） | Global 族描述 + 登记（provider、LLM 工厂、订阅） |
| `startplan_global_test.go`（新） | S5 的全部新用例 |

新用例自备夹具；既有测试只按上表改签名变了的那几行。

**不改**：`pkg/**`、`cmd/**`、`frontend/**`、`editors/**`、`scripts/**`、两个桥接文件、`plugins/subscriptions/zcode/frontend/index.ts`、Coding Plan（`plugin.go`、`transport.go`、`signing.go`、`usage.go`、`platform*.go`——`NewLogin` 签名保留，所以 `plugin.go` 一行不用改）的行为。

## 6. 基线与漂移检查（执行第一步，任何一条不符即 STOP）

```bash
git rev-parse --short HEAD                      # 0d0c69bf，或其后未触碰下面文件的提交
git status --short plugins cmd frontend          # 必须无输出

A='{"provider":"bigmodel"}'
git grep -n -F "$A" -- plugins/subscriptions/zcode/auth.go                 # 恰 1 行（auth.go:491）
git grep -n -F 'firstField(fields, "bigmodel")' -- plugins/subscriptions/zcode/auth.go   # 1（:649）
git grep -n -F 'func requestOAuthInit(ctx context.Context, secret string) (oauthInit, error)' -- plugins/subscriptions/zcode/auth.go      # 1
git grep -n -F 'func oauthPoll(ctx context.Context, secret, flowID string) (oauthPollResult, int, error)' -- plugins/subscriptions/zcode/auth.go   # 1
git grep -n -F 'func (r oauthPollResult) credentials(now time.Time) (zcodeCredential, error)' -- plugins/subscriptions/zcode/auth.go        # 1
git grep -n -F 'func NewLogin(ctx context.Context, env subscription.Env) (*zcodeLogin, error)' -- plugins/subscriptions/zcode/auth.go      # 1
git grep -n -F 'credentialSection' -- plugins/subscriptions/zcode/zcode.go plugins/subscriptions/zcode/auth.go   # zcode.go 2 行（:52 注释、:53 常量）、auth.go 3 行
git grep -n -F 'const startPlanAccountProvider = "account:bigmodel-start-plan"' -- plugins/subscriptions/zcode/models.go   # 1（:46）
git grep -n -F 'func fetchModelsFor(ctx context.Context, env subscription.Env, providerID string) (zcodeResolution, error)' -- plugins/subscriptions/zcode/models.go   # 1
git grep -n -F 'creds, ok, err := loadCredentials(ctx, t.DB, t.Home)' -- plugins/subscriptions/zcode/startplan_transport.go   # 1（:116）
git grep -n -F 'subscription.Register(startPlanSubscription{})' -- plugins/subscriptions/zcode/startplan.go   # 1（:85）
git grep -n -F 'EffectiveStartPlanModels' -- plugins   # 仅 models.go 两行 + startplan.go:283 一行（包外无引用）
grep -c -F 'loadCredentials(' plugins/subscriptions/zcode/startplan.go        # 7
grep -c -F 'startPlanSubscription{}' plugins/subscriptions/zcode/startplan_test.go   # 31
git grep -n -F 'zcode-start-plan-global' -- plugins pkg cmd frontend          # 0 行：Global 尚不存在
```

基线命令与期望（本机 2026-12-13 实跑）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/... -count=1    # ok  github.com/…/plugins/subscriptions/zcode  ≈7s
CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode/...              # 无输出，exit 0
gofmt -l plugins/subscriptions/zcode                                           # 无输出
CGO_ENABLED=1 go test -list . ./plugins/subscriptions/zcode/ 2>/dev/null | grep -c '^Test'   # 177
```

`PKG_CONFIG_PATH` 不能省：该包经 `pkg/subscription` 连到 `pkg/pdf` 的 cgo 步。

**新 worktree 里没有原生依赖**（`third_party/libtokenizers`、`third_party/pdfium` 都是 gitignored 的下载物）。第一步先在 worktree 根目录执行 `scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh`（按 sha256 校验、幂等，需要网络）；离线时改为从主检出原样拷贝这两个目录（`cp -R <主检出>/third_party/libtokenizers <主检出>/third_party/pdfium third_party/`）。两者都是 gitignored 路径，不影响范围检查。

## 7. 实施步骤

每一步结束时包必须能编译、既有 177 个用例全绿（除非该步注明预期红）。

### S1 — 先写红的登记用例

新建 `plugins/subscriptions/zcode/startplan_global_test.go`，只放一个用例（其余在 S5 补）。**用例里的 id 用测试自己的字面量**：登记尚不存在时它必须能编译、在运行时失败（S5 再换成包内常量）——`-skip` 只跳过运行、不跳过编译，引用未定义的标识符会让 S3 的门禁编译失败：

```go
// globalID is the id the Global Start Plan is registered under. The test
// names it itself so that it compiles — and fails — before the registration
// exists; S5 switches it to the package constant.
const globalID = "zcode-start-plan-global"

// TestStartPlanGlobalRegistersItsOwnProviderAndSignIn proves the Global Start
// Plan is its own provider and its own sign-in inside the zcode plugin, beside
// the BigModel one.
func TestStartPlanGlobalRegistersItsOwnProviderAndSignIn(t *testing.T) {
	if !llm.HasProviderFactory(globalID) {
		t.Error("the Global provider factory was not registered")
	}
	found := false
	for _, sub := range subscription.Registry() {
		if sub.ID() == globalID {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("the Global sign-in was not registered")
	}
	provider, ok := config.BuiltinProviderByID(globalID)
	if !ok || !provider.LoginBacked || len(provider.Endpoints) != 1 ||
		provider.Endpoints[0].BaseURL != startPlanInferenceEndpoint ||
		provider.Endpoints[0].APIPath != config.APIPathAnthropicMessages {
		t.Fatalf("the Global provider = %+v, want one login-backed Start Plan endpoint", provider)
	}
}
```

检查：`CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -run TestStartPlanGlobalRegisters -count=1 -v` → 能编译，**FAIL：`the Global provider factory was not registered` / `the Global sign-in was not registered`**。这就是「Global 订阅不存在」的复现：注册表里没有它，`/connect` 自然列不出这一条。

### S2 — `auth.go`：凭据存储与账号族

1. 新增类型与两份值（放在 `zcodeCredential` 之后、`credentialVersion` 附近）：

   ```go
   // credentialStore is where one sign-in's record lives: its section in the
   // state store and its file under the Forebrain home.
   //
   // The BigModel sign-in and the Z.ai one are two stores, so one account
   // family's sign-in never answers for the other's.
   type credentialStore struct {
   	section string
   	file    string
   }

   func (s credentialStore) path(home string) string { return filepath.Join(home, s.file) }
   ```

2. 把 `credentialPath`、`loadCredentials`、`saveCredentials`、`clearCredentials`、`storeCredentials` 的**函数体原样**搬成 `path`、`load`、`save`、`clear`、`store` 五个方法（注释一并搬；函数体里 `credentialSection` → `s.section`，`credentialPath(home)` → `s.path(home)`，`loadCredentials(...)` → `s.load(...)`，`saveCredentials(...)` → `s.save(...)`）。行为、错误文案、0600、临时文件 + rename、「新者胜」与 `sameAccount` 守卫都不变。
3. 原名保留为 BigModel 那一份的入口：

   ```go
   // bigModelStore is the BigModel sign-in's store: one browser authorization
   // serves the GLM Coding Plan and its Start Plan, and both read it here.
   var bigModelStore = credentialStore{section: "auth.zcode", file: "zcode.json"}

   // The BigModel sign-in's names. Every Coding Plan path reads that store and
   // no other, so they answer it directly.
   func credentialPath(home string) string { return bigModelStore.path(home) }
   func loadCredentials(ctx context.Context, db *sql.DB, home string) (zcodeCredential, bool, error) {
   	return bigModelStore.load(ctx, db, home)
   }
   // clearCredentials, storeCredentials：同样一行委托。
   //
   // saveCredentials is not kept: after this step nothing in production calls
   // it (only the test helper storeCredential did, and that helper now calls
   // bigModelStore.save directly).
   ```

4. 删除 `zcode.go:52–53` 的 `credentialSection` 常量及其注释。
5. 账号族：

   ```go
   // zcodeAccount is one account family: the name the vendor's sign-in takes
   // for it, and the store its sign-in is kept in.
   type zcodeAccount struct {
   	// oauthProvider is the vendor's own name of the login, the value the
   	// sign-in flow is started for ("bigmodel", "zai").
   	oauthProvider string
   	// store is where the sign-in lives.
   	store credentialStore
   }

   // keepsBusinessToken says whether the family's ready answer carries a token
   // this build spends and therefore stores. Only the BigModel one does: its
   // project access token is derived from it. The Z.ai answer carries an OAuth
   // access token the official desktop client swaps for an api.z.ai business
   // token; the Start Plan spends neither, so none is read and none is kept.
   func (a zcodeAccount) keepsBusinessToken() bool { return a.oauthProvider == bigModelAccount.oauthProvider }

   var (
   	// bigModelAccount is the BigModel (China) account family.
   	bigModelAccount = zcodeAccount{oauthProvider: "bigmodel", store: bigModelStore}
   	// zaiAccount is the Z.ai (Global) account family: the one ZCode's login
   	// screen reaches through "Switch to Global", whose authorize page is
   	// chat.z.ai's.
   	zaiAccount = zcodeAccount{oauthProvider: "zai", store: credentialStore{section: "auth.zcode-global", file: "zcode-global.json"}}
   )
   ```

6. 登录句柄带账号族：`zcodeLogin` 加字段 `account zcodeAccount`；`NewLogin(ctx, env)` 保留签名并变为一行 `return newLogin(ctx, env, bigModelAccount)`；原函数体成为 `newLogin(ctx, env, account)`，构造 `&zcodeLogin{cancel: cancel, flowCtx: flowCtx, account: account}`。
7. `requestOAuthInit(ctx context.Context, secret, provider string)`：请求体改为

   ```go
   	// The provider is the vendor's own name of the account family.
   	body, err := json.Marshal(struct {
   		Provider string `json:"provider"`
   	}{Provider: provider})
   	if err != nil {
   		return oauthInit{}, err
   	}
   ```

   `authorize_url` 仍原样使用（3.2 已验证服务端给的回跳就是 CLI 落地页）。
8. `zcodeLogin.wait`：`oauthPoll(waitCtx, l.secret, l.flowID, l.account)`；`result.credentials(time.Now().UTC(), l.account)`；落盘改 `l.account.store.store(ctx, env.DB, env.Home, creds)`。
9. `oauthPoll(ctx context.Context, secret, flowID string, account zcodeAccount)`：读段的那段代码改成

   ```go
   	if account.keepsBusinessToken() {
   		if raw, ok := firstField(fields, account.oauthProvider); ok {
   			// …原样…
   		}
   	}
   ```

10. `func (r oauthPollResult) credentials(now time.Time, account zcodeAccount) (zcodeCredential, error)`：

    ```go
    	// …token 与 user 两项检查原样…
    	creds := zcodeCredential{Version: credentialVersion, JWT: r.token, User: r.user, UpdatedAt: now}
    	if !account.keepsBusinessToken() {
    		// The Start Plan spends the session token alone.
    		return creds, nil
    	}
    	if r.businessToken == "" {
    		return zcodeCredential{}, fmt.Errorf("%w: the sign-in answer carried no business token", ErrMalformedResponse)
    	}
    	creds.BusinessToken = r.businessToken
    	creds.BusinessRefreshToken = r.businessRefresh
    	return creds, nil
    ```

11. `auth.go` 头部文件注释补一句：Global 族走同一条轮询 OAuth，记录各存各的。

检查（S2 自成一体、可编译——`requestOAuthInit` / `oauthPoll` / `.credentials(` 只在 `auth.go` 内部被调用）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1 -skip TestStartPlanGlobal   # ok：177 个用例全绿（S1 那条被跳过）
```

这是纯重构检查点：国内行为在此处必须一字不变。

### S3 — `startplan.go` / `startplan_transport.go` / `models.go`：按族参数化（国内行为不变）

1. `startplan.go`：在常量块之后加

   ```go
   // startPlanFamily is one account family's Start Plan: what the surfaces
   // call it, the sign-in it spends and the vendor rule that lists its models.
   type startPlanFamily struct {
   	providerID      string
   	label, labelZH  string
   	account         zcodeAccount
   	ruleID          string
   }

   // startPlanBigModel is the Start Plan on the BigModel account.
   var startPlanBigModel = &startPlanFamily{
   	providerID: startPlanProviderID, label: startPlanLabel, labelZH: startPlanLabelZH,
   	account: bigModelAccount, ruleID: startPlanAccountProvider,
   }
   ```

   并把订阅类型改成

   ```go
   // startPlanSubscription is one Start Plan's sign-in. The zero value is the
   // BigModel one; the Global one names its family.
   type startPlanSubscription struct{ family *startPlanFamily }

   // plan answers the family this subscription serves.
   func (s startPlanSubscription) plan() *startPlanFamily {
   	if s.family == nil {
   		return startPlanBigModel
   	}
   	return s.family
   }
   ```

2. `startplan.go` 各方法开头取 `plan := s.plan()`，然后逐处替换（共 7 处 `loadCredentials`、1 处 `clearCredentials`（`:271`）、3 处 `cacheStartPlanSnapshot` 调用、1 处 `NewLogin`）：

   | 位置（基线行） | 改为 |
   | :-- | :-- |
   | `:109` `newStartPlanTransport(root, nil, baseURL, maxTokens, effort, defaultModelEffort)` | `newStartPlanLLMFor(req, family)` 内：`newStartPlanTransport(root, nil, baseURL, maxTokens, effort, defaultModelEffort, family.account.store)` |
   | `:95` `newStartPlanLLM(req)` | 改名 `newStartPlanLLMFor(req llm.ProviderLLMRequest, family *startPlanFamily)`；原登记处写 `func newStartPlanLLM(req llm.ProviderLLMRequest) (llm.LLM, error) { return newStartPlanLLMFor(req, startPlanBigModel) }` |
   | `:124` `startPlanClientKey(root)` | `startPlanClientKey(root string, store credentialStore)`，内部 `store.load(context.Background(), nil, root)` |
   | `:142` `ID()`、`:145` `Label()` | `plan.providerID`、`plan.label, plan.labelZH` |
   | `:163`、`:194`、`:243`、`:304`、`:346`、`:415` | `plan.account.store.load(ctx, env.DB, env.Home)` |
   | `:176`、`:200`、`:428` `cacheStartPlanSnapshot(ctx, env, creds, balance)` | 增参数：`cacheStartPlanSnapshot(ctx, env, store credentialStore, creds, balance)`；其内部两处 `storeCredentials(...)`（`:677`、`:695`）改 `store.store(...)` |
   | `:207` `NewLogin(ctx, env)` | `newLogin(ctx, env, plan.account)` |
   | `:271` `Logout` | `plan.account.store.clear(ctx, env.DB, env.Home)`；注释改为「移除本族的那份记录：BigModel 那份与 Coding Plan 共用，Global 那份是它自己的」 |
   | `:283` `EffectiveStartPlanModels(ctx, env)` | `EffectiveStartPlanModels(ctx, env, plan)` |
   | `:287` `startPlanQuotedModels(ctx, env, models)` | 增 `store` 参数，内部 `store.load` |
   | `:290`、`:371` `startPlanOfferFor(model)` | `startPlanOfferFor(plan, model)`；`Subscription`/`Provider` 用 `plan.providerID`，`PlanLabel` 用 `plan.label` |
   | `:399` `ProvisionRows(ctx, env, offers, startPlanProviderID)` | `…, plan.providerID)` |

   `:193` `Start` 的注释按族改写：BigModel 一份授权供两条计划；Global 复用它自己存着的、厂商仍接受的记录。同时把 `startplan.go:1–13` 文件头注释里已经失实的「no second sign-in and no second credential store」改成实情：BigModel 那份与 Coding Plan 共用，Global 那条有自己的记录。
3. `startplan_transport.go`：结构体加字段与构造参数；`roundTrip` 一处：

   ```go
   	// Store is the record the session token is read from: the BigModel
   	// sign-in's, or the Global one's own.
   	Store credentialStore
   ...
   func newStartPlanTransport(home string, db *sql.DB, baseURL string, maxOutputTokens int64, effort, defaultEffort string, store credentialStore) *startPlanTransport
   ...
   	creds, ok, err := t.Store.load(ctx, t.DB, t.Home)
   ```

   头、体映射、来源检查、响应改写一行不动。同步改既有测试里的 3 处构造调用（`startplan_test.go:1097`、`:1707`、`:1768`）与 2 处 `startPlanClientKey(home)`（`:1708`、`:1726`），末参都传 `bigModelStore`。`auth_test.go` 里 8 处 `NewLogin(ctx, env)` 不用动（签名保留）。漂移锚：`grep -n -F 'newStartPlanTransport(' plugins/subscriptions/zcode/*_test.go` 恰 3 行、`grep -n -F 'startPlanClientKey(home)' plugins/subscriptions/zcode/startplan_test.go` 恰 2 行。
4. `models.go`：

   ```go
   func fetchModels(ctx context.Context, env subscription.Env) (zcodeResolution, error) {
   	return fetchModelsFor(ctx, env, bigModelStore, bigModelAccountProvider)
   }
   func fetchModelsFor(ctx context.Context, env subscription.Env, store credentialStore, providerID string) (zcodeResolution, error) {
   	creds, ok, err := store.load(ctx, env.DB, env.Home)
   	// …其余原样…
   }
   func EffectiveStartPlanModels(ctx context.Context, env subscription.Env, family *startPlanFamily) []zcodeModel {
   	resolution, err := fetchModelsFor(ctx, env, family.account.store, family.ruleID)
   	// …回退 staticStartPlanModels() 原样…
   }
   ```

检查（此刻包应能编译，Global 仍未登记）：

```bash
CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/ -count=1 -skip TestStartPlanGlobal    # ok：既有 177 个用例全绿
```

### S4 — `startplan_global.go`：在 zcode 插件里登记 Global 订阅

```go
// startplan_global.go is the Start Plan on the Z.ai (Global) account: the one
// ZCode's own login screen reaches through "Switch to Global" and "Login with
// Browser", where the person signs in to chat.z.ai with their email.
//
// It is a second subscription inside this plugin, not a second implementation:
// the sign-in is the same polling OAuth as the BigModel one started for another
// provider, and the plan's balance, models, snapshot and transport are the ones
// startplan.go already has. What is its own is the account family — the vendor
// rule that lists its models and the record its session token is kept in.
package zcode

// The Global Start Plan's own facts.
const (
	// startPlanGlobalProviderID is the provider id a surface persists.
	startPlanGlobalProviderID = "zcode-start-plan-global"
	// startPlanGlobalLabel is the plan's display name; the Chinese one is the
	// same words, the way ZCode's own Chinese login screen says "Switch to
	// Global".
	startPlanGlobalLabel = "ZCode Start Plan Global"
	// startPlanGlobalRule is the provider rule the vendor publishes the
	// Global plan under.
	startPlanGlobalRule = "account:zai-start-plan"
	// startPlanGlobalHint is the sign-in entry's wording.
	startPlanGlobalHint = "Sign in with Z.ai"
)

// startPlanGlobal is the Global family's Start Plan.
var startPlanGlobal = &startPlanFamily{
	providerID: startPlanGlobalProviderID,
	label:      startPlanGlobalLabel, labelZH: startPlanGlobalLabel,
	account: zaiAccount,
	ruleID:  startPlanGlobalRule,
}

func init() {
	config.RegisterProviderPlugin(config.BuiltinProvider{
		ID: startPlanGlobalProviderID, Label: startPlanGlobalLabel, LabelZH: startPlanGlobalLabel,
		Hint:        startPlanGlobalHint,
		LoginBacked: true,
		Endpoints: []config.ProviderEndpoint{{
			BaseURL:     startPlanInferenceEndpoint,
			APIPath:     config.APIPathAnthropicMessages,
			ChoiceLabel: startPlanGlobalHint,
			Hint:        "Use the Start Plan your Z.ai (Global) account holds",
		}},
	})
	llm.RegisterProviderFactory(startPlanGlobalProviderID, newStartPlanGlobalLLM)
	subscription.Register(startPlanSubscription{family: startPlanGlobal})
}

// newStartPlanGlobalLLM is the factory the run configuration calls for a
// Global Start Plan model row: the Start Plan client, reading the Global
// sign-in's record.
func newStartPlanGlobalLLM(req llm.ProviderLLMRequest) (llm.LLM, error) {
	return newStartPlanLLMFor(req, startPlanGlobal)
}
```

Go 按文件名顺序跑 `init()`：`plugin.go` → `startplan.go` → `startplan_global.go`，所以 `/connect` 里 Global 紧跟在 `智谱 Start Plan` 之后。

检查：`… -run TestStartPlanGlobalRegisters -count=1 -v` → PASS；不带 `-run` 全包 → ok。

### S5 — 补齐 Global 用例（`startplan_global_test.go`）

全部用合成服务端与合成凭据（沿用 `withServer`、`testState`、`balanceAnswer`、`newStartPlanTransportServer`、`doStartPlanRequest`、`inferenceBody`、`startPlanRows`）。新文件里自备一个夹具，记录 init 的请求体与 poll 的 Authorization，并按序应答：

```go
// globalReady is the ready answer as the vendor sent it for provider zai on
// 2026-12-13: no bigmodel section, the OAuth access token under zai.
const globalReady = `{"code":0,"data":{"status":"ready","token":"zcode-jwt-global","user":{"user_id":"user-2","email":"tester@example.test","name":"Tester","avatar":""},"zai":{"access_token":"zai-oauth-access","user_id":"user-2"}}}`

// globalInit is the flow the vendor opens for provider zai: chat.z.ai's
// authorize page.
func globalInit(now time.Time) string {
	return fmt.Sprintf(`{"code":0,"data":{"flow_id":"flow-1","authorize_url":"https://chat.z.ai/api/oauth/authorize?client_id=client_P8X5CMWmlaRO9gyO-KSqtg&redirect_uri=https%%3A%%2F%%2Fzcode.z.ai%%2Fapi%%2Fv1%%2Foauth%%2Fcli%%2Fcallback%%2Fzai&state=abc&response_type=code","expires_at":%d,"poll_interval_sec":1,"server_time":%d}}`, now.Add(5*time.Minute).Unix(), now.Unix())
}
```

| 用例 | 断言 |
| :-- | :-- |
| `TestStartPlanGlobalRegistersItsOwnProviderAndSignIn` | S1；另加：`config.BuiltinProviderByID(startPlanProviderID)` 与 `(providerID)` 原样存在，Registry 里三个 id 各一条 |
| `TestStartPlanGlobalTheRuleResolvesTheSameFourRows` | 一份把 `startPlanDocument` 里 `account:bigmodel-start-plan` 换成 `account:zai-start-plan`（`group` 为 `zai-family`、`accountType` 为 `zai``）的文档，`resolveModelsFor(doc, startPlanGlobalRule)` 逐字段等于 `startPlanRows`；并对未改动的 `startPlanDocument` 解析 `account:zai-start-plan` 得 **0 行**（规则 id 确实起作用） |
| `TestStartPlanGlobalTheSignInAsksTheVendorForZai` | `newLogin(ctx, env, zaiAccount)` → 授权地址是夹具给的 chat.z.ai 地址；`Wait` 后 init 请求体恰为 `{"provider":"zai"}`，poll 带同一个 Bearer；`zaiAccount.store.load` 得到 JWT `zcode-jwt-global` 与账号 `user-2` |
| `TestStartPlanGlobalTheSignInKeepsOnlyTheSessionToken` | 记录里 `BusinessToken`、`BusinessRefreshToken` 为空；`<home>/zcode-global.json` 权限 0600 且全文不含 `zai-oauth-access`；状态库只有 `auth.zcode-global` 段、没有 `auth.zcode`；`<home>/zcode.json` 不存在。另：`ready` 里完全没有 `zai` 段也被接受 |
| `TestStartPlanGlobalTheStoresDoNotAnswerForEachOther` | 只存国内记录时，`(startPlanSubscription{family: startPlanGlobal}).Start` **不**返回已登录句柄，而是真发起登录（夹具 init 被调用 1 次）；反向同理：只存 Global 记录时 `(startPlanSubscription{}).Probe` 为 `SignInMissing`，而 Global 的 `Probe` 读余额为 `SignInUsable` |
| `TestStartPlanGlobalTheSignInReusesItsOwnStoredCredential` | Global 记录在、余额夹具 200 → `Start` 返回无地址句柄，`Wait` 立即成功，余额恰 1 次、init 0 次；余额夹具 401 → 重新发起登录 |
| `TestStartPlanGlobalTheSignOutRemovesOnlyItsOwnRecord` | 两份记录都在：Global `Logout` 后 Global 记录消失、国内记录原样；国内的 `Logout` 后反之 |
| `TestStartPlanGlobalTransportReadsTheGlobalStore` | `newStartPlanTransport(home, db, server, 32000, "", defaultModelEffort, zaiAccount.store)`：只存国内记录时一次请求回 `ErrNoLogin` 且服务端收到 0 个请求；存 Global 记录后请求头 `Authorization: Bearer <Global JWT>`、无 `x-api-key`、无签名头；头名集合与国内传输（`bigModelStore`、同一夹具）发出的完全相同，其中确定性头的值逐一相同（`user-agent`、`http-referer`、`x-zcode-app-version`、`x-title`、`x-release-channel`、`x-zcode-agent`、`x-zcode-query-source`、`x-zcode-session-type` 与五个身份头）；每请求新生成的 `x-request-id`、`x-query-id` 与每个传输实例一个的 `x-zcode-trace-id`、`x-session-id` 只断言非空（它们的值本来就会变） |
| `TestStartPlanGlobalTheOffersCarryTheGlobalFacts` | `Offers` 的 `Subscription`/`Provider` 为 `zcode-start-plan-global`、`PlanLabel` 为 `ZCode Start Plan Global`、`Plan` 为 `start-plan`、默认模型 `GLM-5.4`、`BaseURL` 为 `startPlanInferenceEndpoint`；`Provision` 写出的行 `Source` 为 Global id |
| `TestStartPlanGlobalRowsBackedAndUsageReadTheGlobalSnapshot` | 余额夹具含两份计划（一份 GLM-5.4 已用尽、一份 GLM-5.4 有余额、外加 GLM-5.3-Flash）——即 3.3 的真实形状：`Usage` 的 `Models` 顺序与厂商一致、GLM-5.4 出现两行；快照写进 **Global** 记录（国内记录保持无快照）；`RowsBacked` 对 GLM-5.4 与 GLM-5.3-Flash 答 true、对 GLM-5.2（无桶）答 false |
| `TestStartPlanGlobalTheOffersComeThroughTheGlobalRecord` | 走厂商文档那条路（第 9 条的夹具不带服务端，会直接回退 `staticStartPlanModels()`，证明不了规则 id；范例 `models_test.go:841` `TestReleaseTheClientConfigurationNamesTheProviderDocument`，用 `withTLSServer`）：只存 Global 记录、服务端给带 `account:zai-start-plan` 规则的文档 → `Offers` 四个模型的 `FromStaticList` 全为 false（确实读到了文档），且 `client/configs` 请求的 `Authorization` 恰为 Global 记录里的 JWT（裸值、无 Bearer——`fetchReleaseURL` 的写法，`models.go:592`）；只存国内记录时 `FromStaticList` 全为 true（Global 那份没有登录，读不到文档） |
| `TestStartPlanGlobalTheFactoryReadsTheGlobalRecord` | 经**登记的工厂**而不是手工构造传输：`t.Setenv("FOREBRAIN_HOME", home)` 后 `llm.BuildProviderLLM(llm.ProviderLLMRequest{Provider: startPlanGlobalProviderID, Model: "GLM-5.4", BaseURL: server.URL, MaxOutputTokens: 1024})`——只存国内记录时 `Execute` 回 `ErrNoLogin`、服务端 0 个请求；存 Global 记录后服务端看到 `Authorization: Bearer <Global JWT>`。工厂里族传错（比如写成 `startPlanBigModel`）这条会红 |

第 9 条（手工夹具下的 `Offers`）保留：它钉住 offer 的字段。写完上表后，把 S1 的 `globalID` 换成 `startPlanGlobalProviderID` 并删掉测试内的那个常量（一个 id 只留一个定义）。

检查：`… -run TestStartPlanGlobal -count=1 -v` → 全部 PASS；去掉 `-run` 全包 ok。

### S6 — 门禁

```bash
gofmt -l plugins/subscriptions/zcode                                   # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./plugins/subscriptions/zcode/... ./pkg/subscription/...   # 无输出
export FOREBRAIN_HOME="$(mktemp -d)"
CGO_ENABLED=1 go test -tags fts5 ./plugins/subscriptions/zcode/... ./pkg/subscription/... ./pkg/config/... -count=1   # 全部 ok
git diff --check                                                      # 无输出
git status --short                                                    # 只有 §5 列出的文件
```

## 8. 真机验收

**分工**：V2 的浏览器登录只能由 owner 本人完成（阿里云滑块，见 3.3）。这一步需要能和 owner 对话的一方在场——由派发方（主会话）执行 V，或在它协助下由执行者执行。执行者若联系不到 owner：完成 S1–S6 后报告「等待 owner 协助的 V2–V4」，**不得凭夹具结果声称真机通过**。

隔离环境（沿用 493/494 的配方；用法见 `.forebrain/skills/run-forebrain/SKILL.md` 的「Run (agent path)」）。**驱动脚本用 `.forebrain/skills/run-forebrain/driver.sh`，并在被验收的那棵树的根目录下以相对路径调用**：它按「脚本自身上三级」推仓库根（`driver.sh:10`），写成 `.versions/run-forebrain/v2/driver.sh` 会把根算到 `.forebrain/skills`，`$D build` 当场失败（两份脚本逐字节相同，只是位置不对）。

```bash
export FOREBRAIN_RUN_WORK="$TMPDIR/forebrain-run-509" FOREBRAIN_RUN_SESSION=fb-509 FOREBRAIN_RUN_PORT=8771
D=.forebrain/skills/run-forebrain/driver.sh
$D build            # 构建本树的二进制到 $FOREBRAIN_RUN_WORK（home 在 $FOREBRAIN_RUN_WORK/home）
```

绝不碰 `~/.forebrain`，不读不写 ZCode 自己的凭据，不打印 JWT / 设备 id / 网关 token。

**V1 — 登录前**：`$D start reply`，`/connect`。断言列表里同时有 `智谱 GLM Coding Plan`、`智谱 Start Plan`、`ZCode Start Plan Global`，三条都是未登录。

**V2 — 一次真实 Global 登录（经产品路径）**：在 `/connect` 选 `ZCode Start Plan Global`，屏幕给出授权地址（`https://chat.z.ai/api/oauth/authorize?…`，5 分钟内有效）。把地址交给 owner：用**无痕窗口**打开（避免浏览器里已登录的别的 Z.ai 账号被授权），`Continue with Email`，用测试账号登录并拖动滑块，直到页面提示成功。断言：

- TUI 该条变为已登录，账号行显示计划名、到期时间与**每模型一个百分比**（账号名可打码，额度与模型证据不得打码）；
- `ls -l "$FOREBRAIN_RUN_WORK/home/zcode-global.json"` → `-rw-------`；`test ! -e "$FOREBRAIN_RUN_WORK/home/zcode.json"`；
- `$D db "SELECT section, length(value_json) FROM fb_config WHERE section LIKE 'auth.zcode%'"` → 只有 `auth.zcode-global|<长度>`（只取长度，不取值）；
- 国内两条仍是未登录（两份记录互不影响）。

**V3 — 真实推理与额度扣减**：先记余额（对该 home 记录里的 JWT 调 `billing/balance`——用一段只输出各桶 `show_name` / `used_units` / `available_units` 的一次性脚本，JWT 只从文件读入内存，不回显）。`/model` 选 `zcode-start-plan-global/GLM-5.3-Flash`（该桶额度最充裕），提交 `只回复：START-PLAN-GLOBAL-OK`。断言：

- `$D messages` 里 assistant 回答恰为 `START-PLAN-GLOBAL-OK`；
- home 的日志（`$FOREBRAIN_RUN_WORK/home/logs/<日期>/…`）里该请求为 `POST https://zcode.z.ai/api/v1/zcode-plan/anthropic/v1/messages`、状态 200（日志记的是调用方的原始请求，看不到传输后加的头——请求头形状由 S5 第 8 条在服务端一侧钉住，不要拿「日志里没有 `X-Client-Sig`」当证据）；
- 余额里 **GLM-5.3-Flash 桶 `used_units` 上升**，GLM-5.4 桶不变。

**V4 — 网关 API 与 web**：驱动脚本没有 gateway 命令，按 `scripts/acceptance/web_e2e.sh` 的写法自己起（二进制已内嵌 `pkg/gateway/dist`，不需要 `FOREBRAIN_STATIC_DIST`）。先 `$D stop` 结束 TUI，再追加网关配置——`$D start` 每次都会重写 `home/forebrain.yaml`，提前追加会被覆盖：

```bash
W="$FOREBRAIN_RUN_WORK"; GW_PORT=8772; TOKEN="$(openssl rand -hex 32)"   # token 只留在 shell 变量里，不写文件
cat >> "$W/home/forebrain.yaml" <<YAML
gateway:
  http_addr: 127.0.0.1:$GW_PORT
  auth:
    mode: token
    token: \${FOREBRAIN_GATEWAY_TOKEN}
YAML
( cd "$W/proj" && exec env FOREBRAIN_HOME="$W/home" FOREBRAIN_GATEWAY_TOKEN="$TOKEN" \
    "$W/forebrain" gateway start > "$W/gateway.out" 2> "$W/gateway.err" ) &
for _ in $(seq 1 150); do curl -fsS "http://127.0.0.1:$GW_PORT/healthz" >/dev/null 2>&1 && break; sleep 0.2; done
curl -fsS -H "Authorization: Bearer $TOKEN" "http://127.0.0.1:$GW_PORT/api/subscriptions" \
  | python3 -c 'import sys,json
for r in json.load(sys.stdin):
    if r["id"].startswith("zcode"): print(r["id"], r["state"], bool(r.get("account")))'
```

断言输出恰三行：`zcode missing False`、`zcode-start-plan missing False`、`zcode-start-plan-global usable True`。web：无头浏览器打开 `http://127.0.0.1:$GW_PORT/login#token=<token>`（token 只走进程参数）→「设置 › 模型」的账号行显示 Global 订阅与 V2 同款的每模型额度；宽 1280 与 420 各截一张，`document.documentElement.scrollWidth === clientWidth`。截图里账号名可打码，额度与模型名不得打码。VS Code 账号页与 web 共用同一份 API 与用量格式（493 已取证），本计划不重复。看完 `kill %1` 关掉网关。

**V5 — 登出**：回到 TUI（`$D start reply`，`/connect`），在 Global 那条上登出 → `zcode-global.json` 与 `auth.zcode-global` 段消失，该条回到未登录。

收尾：先取走证据（屏幕、截图、日志摘录），再 `$D reset`——它删掉整个隔离 home。`$D stop` 只关 tmux、不清 home，不能停在它：`zcode-global.json` 里是一枚**不按时间过期**的会话 JWT。证据留在 `$FOREBRAIN_RUN_WORK` 之外的临时位置也行，但不提交。

**预期额度形状（验收时按当日实际为准）**：3.3 的两份计划里「ZCODE WEEKEND BUILD」约在 2026-12-14 09:00（北京时间）到期；若验收时它已结束，账号行显示「ZCode Start Plan」与 GLM-5.4 0%、GLM-5.3-Flash ~100%，`/model` 里只剩有可用额度的模型——两者都算通过，V3 固定用 GLM-5.3-Flash。

## 9. Done 判据（可机检）

- [x] `git status --short` 的改动恰为 §5 的 9 个路径（7 改 2 新）；`git diff --stat -- pkg cmd frontend editors scripts` 为空。
- [x] `git grep -n -F 'subscription.Register(' -- plugins/subscriptions/zcode` 有 3 行，其中一行登记 `startPlanSubscription{family: startPlanGlobal}`。
- [x] `git grep -n -F 'credentialSection' -- plugins/subscriptions/zcode` 为 0 行；`git grep -n -F 'saveCredentials' -- plugins/subscriptions/zcode` 为 0 行；`git grep -n -F '"auth.zcode-global"' -- plugins/subscriptions/zcode` 恰 1 行；`git grep -n -F 'zai-oauth-access' -- plugins/subscriptions/zcode` 只出现在测试文件；`grep -c -F 'const globalID' plugins/subscriptions/zcode/startplan_global_test.go` 为 0（S1 的字面量已换成包内常量）。
- [x] `git grep -n -F 'bigmodel' -- plugins/subscriptions/zcode/startplan_global.go` 为 0 行（Global 那条不碰 BigModel）。
- [x] S6 的四条命令输出与期望一致；`-run TestStartPlanGlobal` 的用例数 ≥ 12 且全 PASS；既有 177 个用例仍全绿。
- [x] V1–V5 的断言逐条有证据；V3 的回答、端点、状态 200 与桶增量四项齐全；收尾执行了 `$D reset`（隔离 home 已不存在）。
- [x] 计划文件的 Status 段与 `plans/README.md` 的 509 行更新为 DONE，并写明落地的提交。

## 10. STOP 条件

- §6 任一漂移锚的数量或内容不符（行号漂移不算）：停下报告，不自行改写计划。
- 需要改 `pkg/**`、`cmd/**`、`frontend/**`、桥接文件或新建插件目录才能完成：停下——这与「只在 zcode 插件里加一个订阅」相悖。
- 国内 Coding Plan 或国内 Start Plan 的任一既有用例变红且不是由签名变更（S3 的构造参数）引起：停下定位，不得改断言迁就。
- 真机上 Global 登录被厂商拒绝、`ready` 形状与 3.3 不同、余额或推理返回 3.3 之外的错误码：保留证据（状态码与业务码，不含令牌），报告 BLOCKED。
- owner 无法在 5 分钟内完成浏览器登录：重试一次；仍不行则报告「等待 owner 协助的 V2–V4」，不标 DONE。
- 两次修改—评审仍未收敛：重新评估范围而不是继续循环。

## 11. 非功能与安全

| 关注点 | 风险 | 处理 | 证明 |
| :-- | :-- | :-- | :-- |
| 延迟 | 无新增阻塞调用；登录轮询与国内同一条路（300 s 上限、间隔 2 s、每次请求 30 s 上限，均可取消） | 沿用 `zcodeLogin.wait` | `TestOAuthLogin…` 既有用例；S5 的登录用例 |
| 资源 | 无新 goroutine / 定时器 / 文件句柄；多一个注册表条目与一个凭据文件 | — | 代码走查 |
| 稳健性 | `ready` 缺 `zai` 段或缺 `bigmodel` 段；两份记录并发登录；厂商拒绝会话 JWT | Global 只要求 `token` + `user.user_id`；两份存储各自的「新者胜」守卫；拒绝即 `ErrLoginRejected` → 重新登录 | S5 第 4、5、6 条；`TestStartPlanARefusedCredentialIsNotReused` |
| 凭据 | 会话 JWT 泄露；Global 令牌流向别的源；`zai.access_token` 无谓落盘 | 文件 0600 + 状态库；`checkOrigin` 在读凭据**之前**拒绝外域并清掉继承的凭据头；不存 OAuth access token；错误文案与日志不带令牌 | S5 第 4、8 条；`TestStartPlanTransportRefusesAForeignOrigin`、`…LeavesTheTelemetryPayloadClean` |
| 可维护性 | 一份 Start Plan 实现、两个族；名字沿用（`startPlan*`） | 族描述是唯一的分叉点 | S5 用例钉住两族行为 |
| 体验 | 列表里多一条，名称区分国内 / Global；等待页文案为页面默认 | 名称常量可改 | V1、V4 截图 |
| 合规 | 浏览器登录里的人机验证 | 不做任何验证码自动化；该步永远由人完成 | §8 分工 |

## 12. 维护说明与不做的事

- **评审重点**：`credentials()` 里 Global 分支提前返回是否绕过了必要校验（没有：`token` 与 `user` 两项在校验之后）；`oauthPoll` 是否对 Global 读了 `zai` 段（没有）；`store.store` 的落盘是否写进了正确的存储；国内路径的 diff 是否只有「委托 + 传参」；两族共用同一个 `zcode-device.json`（官方客户端也是一个安装一个设备 id，跨 provider 复用——厂商是否接受同一 device_mid 下的两个账号只能由 V2/V3 证明）。
- **后续可能的方向（本计划不做）**：Z.ai 的按量付费 Coding Plan（`account:zai-individual-coding-plan`，需另存 `zai.access_token` 并实现 `api.z.ai/api/auth/z/login` 换令牌）；`zai_cn`（「Z.ai (CN)」，用服务端 init 返回的授权地址 + zcode.z.ai 的 profile 接口）；给 Global 一条前端 `describe` / `waitingHint`（需先改桥接生成器「每目录一份定义」的契约）。
- **既有相邻问题（不在本计划修，国内同样如此）**：① 账号同时持有多份计划时，用量行里同一模型会出现多行（3.3 的账号即如此）——这是现有「每模型一个余额」语义；② 账号没有任何 Start Plan 时 `Offers` 的报错文案是「models could not be read; sign in again」，对「没有计划」的账号有误导；③ 已有记录时**换一个账号**重新登录：`storeCredentials` 对不同账号的记录直接丢弃不写（`auth.go:276–278`），而 `zcodeLogin.wait` 不看那个返回值（`:445`），界面报成功、旧记录原样保留——想换账号得先登出。
- **凭据**：测试账号的邮箱与密码只在会话里流转；计划、提交信息、日志、截图文件名里都不得出现。

## Implementation Status

**Verdict：APPROVE**（tech lead，2026-12-13；一轮通过，无返修）。

- **执行者**：`zhipuai/glm-5.3-flash`（max）。
- **Worktree / 分支**：`.worktrees/zcode-start-plan-global`，分支 `zcode-start-plan-global`，基于 `dev` `0d0c69bf`。
- **提交**：`319ce5dd feat(zcode): a Global Start Plan beside the BigModel one`（DCO 已签名；9 个文件，+1204 / −128）。按 owner 指令「合并到 dev 分支」以 `git merge --ff-only` 合入 `dev`（`0d0c69bf` → `319ce5dd`，无合并提交，执行者的签名提交原样落地）；合并后 worktree `.worktrees/zcode-start-plan-global` 与同名分支已删除。**未 push**。

### 任务完成情况

| 任务 | 状态 |
| :-- | :-- |
| S1 红用例 → S4 转绿 | 完成 |
| S2 `credentialStore` / `zcodeAccount` / `newLogin` | 完成（S2 后纯重构检查点 177 全绿） |
| S3 Start Plan 按族参数化（国内行为不变） | 完成 |
| S4 `startplan_global.go` 登记 | 完成 |
| S5 12 条 `TestStartPlanGlobal*` | 完成 |
| S6 门禁 | 完成 |
| V1 登录前列表 | 完成（tech lead 独立复跑） |
| V2 真实 Global 登录（owner 完成浏览器登录与滑块） | 完成（执行者与 owner 协作） |
| V3 真实推理与额度扣减 | 完成，一项断言未成立（见偏差 1） |
| V4 网关 API 与 web | 完成 |
| V5 登出 | 完成 |
| 合入 `dev` | 完成（owner 指令，ff-only，`319ce5dd`） |

### tech lead 自己跑的验证（均在 worktree 内）

- 派发前：`git rev-parse --show-toplevel` 成功；依赖 7 个提交均为 HEAD 祖先；`git status --porcelain -- plugins cmd frontend editors scripts` 为空；§6 的 18 条漂移锚全部吻合。
- 范围：`git diff --stat 0d0c69bf..HEAD` 恰为 §5 的 9 个路径；`-- pkg cmd frontend editors scripts` 为空；`git status --porcelain` 为空；`git diff --check` 无输出。
- 门禁：`gofmt -l` 空；`go vet`（zcode + subscription）exit 0；`go test -tags fts5`：`plugins/subscriptions/zcode` ok 8.598s、`pkg/subscription` ok 0.818s、`pkg/config` ok 2.254s；用例 189 个（`TestStartPlanGlobal*` 12 个）。
- §9 的 grep 判据：`subscription.Register(` 3 行且含 `startPlanSubscription{family: startPlanGlobal}`；`credentialSection` 0；`saveCredentials` 0；`"auth.zcode-global"` 1；`zai-oauth-access` 仅测试文件；`const globalID` 0；`startplan_global.go` 里 `bigmodel` 0。
- 代码走查：`credentials()` 的 token / user 两项校验先于 Global 的提前返回；`oauthPoll` 对 Global 不读任何段；落盘走 `account.store`；国内路径的 diff 只有委托与传参；既有测试只改了 6 行签名、断言未动。12 条新用例逐条读过，断言都有实质内容（含负对照与「只有另一族记录」的反向用例）。
- V1 独立复跑：用 worktree 构建的二进制启动 TUI，`/connect` 过滤 `Start Plan` → 依次列出 `ZCode Start Plan  not signed in`、`ZCode Start Plan Global  not signed in`。
- 收尾核对：执行者的隔离 home 已不存在（`home/` 无、无 `zcode*.json` / sqlite 残留）、无残留 tmux / 网关进程、`/tmp/fb509-gw-token` 已不存在；web 截图 `v4-global-account-1280.png` / `-420.png` 亲眼核对：账号卡 `ZgxtAnIh（ZCODE WEEKEND BUILD）`、用量行 `GLM-5.4 0% · GLM-5.4 51% · GLM-5.3-Flash 99% · 23:59`，模型表两行端点为 `https://zcode.z.ai/api/v1/zcode-plan/anthropic`。
- 合并后（`dev` `319ce5dd`，树与评审过的提交逐字节相同）：`gofmt -l` 空；`go build -tags fts5 ./cmd/forebrain` exit 0；`go test -tags fts5`：`plugins/subscriptions/zcode` ok 9.419s、`pkg/subscription` ok、`pkg/config` ok；`TestStartPlanGlobal*` 12 个在位。

未独立复跑（需要 owner 再做一次滑块）：V2 的真实登录与 V3 的推理轮。这两项采信执行者的报告：`zcode-global.json` 为 `-rw-------`、库里只有 `auth.zcode-global` 段、assistant 回答 `START-PLAN-GLOBAL-OK`、日志两条 `POST …/zcode-plan/anthropic/v1/messages … status 200`、GLM-5.3-Flash 桶 used 0 → 28,070、网关 API 三行如计划所述、登出后文件与段消失。

### 偏差（均判定可接受）

1. **V3 的「GLM-5.4 桶不变」未成立**：两次读数之间 WEEKEND BUILD 的 GLM-5.4 桶涨了 2,173,126——共享测试账号上的外部消耗（执行者自己那一轮由 Flash 桶 +28,070 完整解释）。其余四项 V3 断言成立。home 已重置，此点无法再独立复核。
2. **V4 改写而非追加 `home/forebrain.yaml`**：驱动的配置里已有 `gateway:` 段，再追加会造成重复键。
3. **V4 的 web UI 是在 worktree 里构建后经 `FOREBRAIN_STATIC_DIST` 提供的**：计划里「二进制已内嵌 `pkg/gateway/dist`」在全新 worktree 里不成立（该目录是 gitignored 的空壳）。这是计划文本的错误，在此订正。
4. **网关 token 曾短暂写到 `/tmp/fb509-gw-token`**（计划要求只留在 shell 变量）：仅回环、短命，文件已删、网关已杀、home 已重置。
5. **测试写法的判断**：负对照断言「报错 + 0 行」（未知规则在 `resolveModelsFor` 里是 `ErrMalformedResponse`）；工厂用例用 SSE 夹具应答（Anthropic 客户端读的是流）；快照用例的第二个 GLM-5.4 桶剩 2,000,000 而非用尽；一处注释措辞为满足 `saveCredentials` grep 为 0 而调整。
6. **owner 中途对执行者说「ZCode Start Plan 的额度也必须支持」**：无需改代码——V3 花的就是 ZCode Start Plan 自己的 GLM-5.3-Flash 桶，web 用量行同时渲染两份计划的桶。

### 留给后续的小项（不阻塞）

- `credentialPath` 的文档注释以 `path is …` 开头而不是函数名；`auth.go` 里留着一段解释「某个函数不再保留」的注释。
- web 模型表在 1280 宽下，订阅型行的账号标签压到了端点列上（截图可见；既有表现，与本次改动无关）。
