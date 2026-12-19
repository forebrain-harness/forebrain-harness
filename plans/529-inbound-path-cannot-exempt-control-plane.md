# Plan 529: inbound_path 永远不能变成控制面鉴权豁免

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index. Do not commit, push or merge unless the owner explicitly
> asks. 本计划依赖 527 已落地；527 对 `channels.go` 的预期新增不是 drift。
>
> **Drift check (run first)**: 基线完整 SHA 是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先对 Files to change 的既有文件跑
> `git diff --stat 1cec849d -- <路径>` 与 `git status --porcelain -- <路径>`；
> 逐项重读，保留别人的工作。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func WebhookInboundPaths(ch ChannelsSection) \[\]string' pkg/config/gateway.go # 实测 1
> grep -c 'if p == strings.TrimSpace(x) {' pkg/config/gateway.go                           # 实测 1
> grep -c 'NormalizeChannels(&sec)' pkg/config/channels.go                                  # 实测 2
> grep -c 'ExpandChannelEnvReferences(&sec)' pkg/config/channels.go                         # 实测 1
> grep -c 'if appcfg.GatewayControlPlaneAuthExemptPath(path, controlPlaneChannelSections(env)) {' pkg/gateway/controlplane.go # 实测 1
> grep -c 'withChannels := ControlPlaneHTTPMiddleware(env, gw, gw.channelHandler(inner))' pkg/gateway/controlplane.go            # 实测 1
> grep -c 'next.ServeHTTP(w, req)' pkg/channel/channel.go                                   # 实测 1
> grep -c 'raw, merr := json.Marshal(fields)' pkg/gateway/api_extra.go                       # 实测 1
> grep -c 'validateChannelInboundPaths\|controlPlaneReservedPath' pkg/config/channels.go pkg/config/gateway.go # 实测两个文件均 0
> ```
>
> 若豁免已经改成 map/prefix 匹配或已有同名 validator，STOP；不要叠加第二套。
>
> 续写核验：2026-12-18 HEAD 已到 `ee897030e2ebdf3249cfcd46ee3435a6133cae5d`；
> `git diff --stat 1cec849d..HEAD -- <本任务相关源码>` 为空，工作树这些文件也无改动。
> 因此 Planned at 保持基线不变，上述实测计数没有被后续提交改变。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（修改配置加载和安全谓词；误伤合法自定义 callback 会让现有渠道停止绑定）
- **Depends on**: plans/527-channel-inbound-authentication.md（527 的 fail-closed 会让「配置仍启用、实际 route 未挂载」成为正常状态，必须先有该契约再收严豁免）
- **Category**: security（2026-12-10 审计 F5）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

`inbound_path` 是项目渠道配置，却被直接用于决定哪些请求可以跳过控制面 token/cookie 鉴权。若把它设成 `/api/...`，而渠道 route 因缺 secret、启动失败或重新绑定而没有实际挂载，请求会穿过渠道 dispatcher 落到真正的控制面 handler；此时豁免已经发生，匿名调用方可能读写控制面。

527 会有意增加「enabled 但无入站凭据，不挂 inbound route」的情况，所以不能只修某一个 adapter。根因修复必须让冲突配置在读取时无效，并让安全谓词本身永不承认保留路径，无论配置来自新 PUT、旧数据库还是直接构造。

## Current state

### 配置 path 原样进入匿名豁免集合

`pkg/config/gateway.go:8-31`：

```go
// WebhookInboundPaths lists the inbound endpoints one channel section mounts.
// The control-plane middleware exempts these from its auth because the
// endpoints authenticate their caller themselves (signature, channel token).
func WebhookInboundPaths(ch ChannelsSection) []string {
	var out []string
	add := func(enabled bool, p string) {
		if !enabled {
			return
		}
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		out = append(out, p)
	}
	add(ch.Webhook.Enabled, ch.Webhook.InboundPath)
	// BlueBubbles / SMS / Slack / Email / WhatsApp / WeCom / WeComCallback 略
```

这里没有 path 合法性或保留命名空间检查。`GatewayControlPlaneAuthExemptPath`（同文件 :40-55）对请求 path 与集合项做**精确**比较：

```go
	for _, ch := range channels {
		for _, x := range WebhookInboundPaths(ch) {
			if p == strings.TrimSpace(x) {
				return true
			}
		}
	}
```

精确匹配是正确性质，本计划保留；问题不是 prefix 比较，而是集合里允许出现控制面自己的 path。

`pkg/config/channels.go:97-106` 的唯一 JSON 读取尾部是：

```go
	NormalizeChannels(&sec)
	ExpandChannelEnvReferences(&sec)
	return sec, nil
```

`ParseChannelKindJSON`（:112-118）复用它，gateway 绑定（`pkg/gateway/channels.go:47-71`）和控制面豁免读取（`pkg/gateway/controlplane.go:410-425`）也都复用它。后者已经 `perr != nil` 时不 append 该 section，所以让 parser 返回错误会让旧库冲突行**不挂载且不免除鉴权**，不是新的兜底分支。

复现时必须注意 tenant 过滤：`controlPlaneChannelSections` 用 `envAgentID(env)` 建 store，而 `envAgentID`（`controlplane.go:488-495`）在 Runner 为 nil 时返回空串，否则读 `env.Runner.AgentName`；`ProjectChannelStore.ListEnabledForAgent`（`pkg/state/project_channel_store.go:194-203`）用这个 agentID 过滤。既有 `twoAgentChannelServer` 的 Env 初始化（`pkg/gateway/channels_test.go:56-60`）没有 Runner，所以不补 Runner 的复现会在修复前也 401，不能证明漏洞。

### 中间件先豁免，渠道 dispatcher 再决定是否 fallthrough

`pkg/gateway/controlplane.go:366-403` 中，:376-379 在其它鉴权之前直接放行：

```go
		if appcfg.GatewayControlPlaneAuthExemptPath(path, controlPlaneChannelSections(env)) {
			inner.ServeHTTP(w, r)
			return
		}
```

`ServeHTTPChain` :428-435 把 channel dispatcher 包在这个 middleware 内层：

```go
	withChannels := ControlPlaneHTTPMiddleware(env, gw, gw.channelHandler(inner))
```

`pkg/channel/channel.go:476-486` 则只在 registry 里找到完全相同的 method+path 时调用渠道；否则调用 `next.ServeHTTP`：

```go
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if hf, ok := r.Route(req.Method, req.URL.Path); ok {
			hf(w, req)
			return
		}
		// nil 分支略
		next.ServeHTTP(w, req)
	})
```

所以因果链是：**冲突配置进入豁免集合 → middleware 跳过鉴权 → route 未挂载时 Registry fallthrough → 静态 `/api/...` handler 匿名执行**。若 route 已挂载则会劫持该 path，也证明配置本就不应合法。

### 写路径当前没有统一预校验

`pkg/gateway/api_extra.go:6389-6403` 的 PUT 解码后直接调用 `saveProjectChannels`；后者 :6493-6538 逐 kind `json.Marshal(fields)` 并 `store.Upsert`。如果只在 Upsert 循环中临时加检查，map 顺序会让前面的 kind 已写入、后面的才失败。本计划会在 `handleChannels` 调用 save 之前对**整份提交**做一次解析/校验，保持数据库零写入，避免新增部分提交行为。

路由实现本身也核实过：`pkg/gateway/http_server.go:354-357` 注册 route，:417-440 按 match/score 调静态 handler；channel registry 在它之外且先执行。无需改路由器、注册顺序或新增 middleware。

## Approach

### A. 一个保留 path 判据，同时服务加载校验和安全谓词

在 `pkg/config/gateway.go` 增加包内 `controlPlaneReservedPath(path string) bool`，只在 path segment 边界匹配：

- `/api` 与所有 `/api/...`；
- `/v1` 与所有 `/v1/...`（`GatewayAllowsAnonymousGET` 同文件 :66 已把 `/v1` 视为 API 命名空间）；
- `/ws/chat`；
- `/internal` 与所有 `/internal/...`（实际内部端点是 `controlplane.go:269-271` 的 `/internal/v1/ws` 与 `/internal/v1/run-op`，config 不导入 gateway，保留整个命名空间）。

`/apiary`、`/v1beta`、`/ws/chatty` 不因字符串前缀被误拒；匹配区分大小写，因为 HTTP router 也区分。health 的既有公开语义不在本计划改变。

`GatewayControlPlaneAuthExemptPath` 在检查渠道集合之前，先对 trim 后的请求 path 调用此判据，保留 path 永远返回 false。这里是安全边界的根因约束，不是用 guard 掩盖坏配置；加载校验仍必须实施。渠道豁免继续逐项 `==`，不得改成 map 前缀、子串、`path.Clean` 后跨语义匹配或 method-blind 扩宽。

### B. 在配置展开之后验证所有已配置的入站 path

在 `pkg/config/channels.go` 新增 `validateChannelInboundPaths(*ChannelsSection) error`，逐一检查 `WebhookInboundPaths` 覆盖的八个配置字段：

- `webhook.inbound_path`
- `bluebubbles.inbound_path`
- `sms.inbound_path`
- `slack.inbound_path`
- `email.inbound_path`
- `whatsapp.inbound_path`
- `wecom.callback_path`
- `wecom_callback.callback_path`

所有非空值都校验，包括暂时 disabled 的 kind，避免「先存坏值、启用时才绕规则」。`ParseChannelsSectionJSON` 保持现有顺序：Normalize → Expand → Validate；这样 `${VAR}` 展开后的真实值才是判据。错误包含具体字段名和「reserved for control plane」，不包含 secret 或其它配置值。`ParseChannelKindJSON` 自动继承。

不在本计划发明 URL normalization：不要求 path 领先 `/`、不自动 clean、不删 trailing slash、不把 query 当 path。那些是独立配置校验；本计划只消除控制面冲突。

### C. PUT 在第一次数据库写入前拒绝整份配置

在 `handleChannels` 的 `case http.MethodPut` 中，成功 decode 后、`saveProjectChannels` 之前：

1. `json.Marshal(section)`；
2. 调 `config.ParseChannelsSectionJSON(string(raw))`，仅用于验证，不把展开后的 secret 写回；
3. 有错直接走现有 400 分支，不调用 save。

这样 redacted secret 仍由原 merge 逻辑处理，且多个 kind 中任何一个冲突都不会留下前半次写入。旧库中已经冲突的行由 B 在运行时拒绝；GET 仍可显示原始字段供 owner 修正，不需要迁移或删除用户数据。

### 行为变更清单

- 新 PUT 含保留 path 时返回 400，整份提交不写库；**即使该 kind `enabled:false` 也一样 400、零写入**，不能先存冲突值再靠 disabled 绕过校验。以前是落库后可能匿名豁免。
- 旧数据库里已有冲突行的渠道不再绑定，且对应 `/api` 等 path 不再豁免；owner 必须把 path 改为合法渠道地址后重新保存。
- 合法自定义 path、精确豁免语义、公开 health、控制面 sign-in/OPTIONS 规则均不变。
- 不自动迁移旧 path；静默改写外部厂商已登记的 callback 会让消息投递到别处。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/config/gateway.go` | 新增唯一 `controlPlaneReservedPath`；豁免谓词拒绝保留 path；保持精确匹配 |
| `pkg/config/channels.go` | 新增八字段 validator；Parse 在 env 展开后调用 |
| `pkg/config/channels_test.go` | 保留 path 表、合法边界、env 展开后校验、kind parser 继承 |
| `pkg/config/permission_profiles_test.go` | 扩展现有 gateway helper 测试：保留 path 不免除，普通 path 仍精确豁免 |
| `pkg/gateway/api_extra.go` | `handleChannels` PUT 在 save 前验证整份提交 |
| `pkg/gateway/api_extra_test.go` | PUT 400、零写入/无部分写入、合法 path 仍保存 |
| `pkg/gateway/channels_test.go` | 真实 middleware+registry fallthrough 红→绿；旧库冲突行不匿名进入控制面 |

**只读不改**：`pkg/gateway/controlplane.go`、`pkg/channel/channel.go`、`pkg/gateway/http_server.go`（中间件/路由顺序已经正确）；不改前端、state schema、go.mod、plans/README.md（reviewer 接管时）、527 的鉴权实现。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
# 改动前执行一次：
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-529-before.txt

gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/channel ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-529-before.txt -   # 必须无输出
```

本任务登记的 architecture 基线是 4 个预存 FAIL，判据为无新增 FAIL。只新增标准库/同包调用，不改 `pkg/...` import 图，因此不重跑 `scripts/package-graph.sh`。

## Steps

### Step 1 — 先复现「无 route 时匿名 fallthrough」

在 `pkg/gateway/channels_test.go` 新增 `TestInboundPathCannotExposeControlPlaneOnFallthrough`，按下面顺序搭出能真正复现的 fixture：

1. `s := twoAgentChannelServer(t, home)` 后，显式设置 `s.Env.Runner = &run.Runner{Deps: &run.Deps{AgentName: "main"}}`。`AgentName` 位于 `run.Deps`，不能直接写成 Runner 复合字面量的 promoted 字段。
2. 沿用 `seedProjectChannel` 的 ProjectStore.Create + ProjectChannelStore.Upsert 步骤，用独立 project root 在 **main** 下再种一个 enabled webhook，stored `inbound_path=/api/config`。不能用另一个 agent 的行，也不能让 Runner 留空。
3. 给 `s.Env.Deps.Config().Gateway.Auth.Token` 设非空测试 token。inner 被调用就返回 204；完整 handler 必须写成 **`ControlPlaneHTTPMiddleware(s.Env, s, s.channelHandler(inner))`**，不是只包 inner。
4. **不要 bind 渠道**，并用 `s.Channels.Route(http.MethodPost, "/api/config")` 先断言不存在，证明走的是 `Registry.HTTPHandler` 的 fallthrough，而不是渠道 handler。
5. 无凭据 POST `/api/config` 期望 401：当前 parser 接受冲突行，middleware 豁免，registry 无 route 后 fallthrough，实际应是 204，因此先红。若实际也是 401，先检查 Runner agent、冲突行所属 agent 和完整链，不得把假红当成复现。
6. 加一个合法控制面凭据对照：同一条完整链、同一无-route path，携带该测试 token 的 Bearer header 时仍应到 inner 并返回 204。它在修复后证明 401 来自控制面鉴权而不是 inner 消失或路由全局损坏。

另写 PUT 新测试期望 400，当前会保存，也应先红。保存输出，不能用直接调用 predicate 的单测替代这条真实链。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestInboundPathCannotExposeControlPlaneOnFallthrough|TestChannelsRejectControlPlanePathBeforeWriting' -count=1 -v`
→ 无凭据子用例先以「实际 204、期望 401」FAIL，合法 Bearer 对照为 204；PUT 用例当前非 400 或已写库而 FAIL。若前者修复前也是 401，STOP。

### Step 2 — 加载校验拒绝冲突值，合法 segment 边界不误伤

实现 `controlPlaneReservedPath` 与 `validateChannelInboundPaths`，接入 Parse。`channels_test.go` 用表覆盖八个字段、每种保留前缀、`/apiary`/`/v1beta`/`/ws/chatty` 合法、普通 `/channels/...` 合法，以及 path 由环境变量展开为 `/api/...` 时仍拒绝。冲突表对八个字段都分别包含 `Enabled:true` 与 **`Enabled:false`** 两行；false 行也必须返回含该字段名的错误，证明校验不看启用状态。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -run 'Test.*InboundPath|TestParseChannelsSectionJSON' -count=1` → `ok`；Step 1 的 fallthrough 测试此时应变绿，因为 `controlPlaneChannelSections` 已跳过冲突行。

### Step 3 — 安全谓词自身也永不豁免保留 path

在 `GatewayControlPlaneAuthExemptPath` 加保留判据，不依赖 parser 作为唯一防线。扩展 `permission_profiles_test.go`：直接构造一个带冲突 path 的 `ChannelsSection`，请求同 path 仍 false；普通渠道 path true，prefix/suffix 变体 false。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/gateway -run 'Test.*Gateway|TestControlPlaneExemption|TestInboundPathCannotExpose' -count=1` → `ok`。

### Step 4 — PUT 整份预检，证明没有部分写入

在 `handleChannels` 加整份 marshal+Parse 验证。`TestChannelsRejectControlPlanePathBeforeWriting` 至少分两个独立子用例：

- enabled 冲突：提交两个 kind，一个合法、一个 enabled 且冲突，并预置一行旧配置；响应必须 400，预置行逐字节不变，合法 kind 也没有新增；
- **disabled 冲突**：提交唯一 `enabled:false` 且 path 为 `/api/config` 的 kind；响应同样必须 400，数据库保持零行/既有行逐字节不变，不得因 disabled 跳过 Parse 错误。

再提交全合法配置证明 200/正常 rebind 路径未被阻断。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestChannelsRejectControlPlanePathBeforeWriting|TestChannelsAllowCustomInboundPath' -count=1 -v` → 两条 `--- PASS`。

### Step 5 — 全量门禁与反证

运行 Verification。对 Step 1 测试做一次反证：临时移除 Parse 的 validator 调用与 predicate 保留判据，旧库冲突测试必须重新出现 204；恢复后 401。不要 stash/reset 别人的改动，只在本计划文件内做可回退的局部反证并立即恢复。

**Verify**：反证时目标测试 FAIL，恢复后 PASS；architecture 失败名单 diff 为空；scope 只含 Files to change。

## Test plan

| 测试 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestInboundPathCannotExposeControlPlaneOnFallthrough` | `gateway/channels_test.go` | main Runner + main 冲突行；真实 middleware → channelHandler/registry fallthrough；无凭据 401，合法 Bearer 仍到 inner 204 | 是，无凭据用例当前 204 |
| `TestParseChannelsSectionJSONRejectsControlPlaneInboundPaths` | `config/channels_test.go` | 八字段、所有保留命名空间、每字段 enabled/disabled 冲突都拒绝、错误含字段名 | 是 |
| `TestInboundPathValidationChecksSegmentBoundaries` | `config/channels_test.go` | `/apiary` 等合法，普通 path 不误伤 | 否（新安全边界回归） |
| `TestInboundPathValidationRunsAfterEnvExpansion` | `config/channels_test.go` | `${VAR}` 的真实值不能绕过 | 是 |
| `TestGatewayExemptionNeverIncludesControlPlane` | `config/permission_profiles_test.go` | 即使绕过 parser 直接构造 section，安全谓词也拒绝 | 是 |
| `TestGatewayChannelExemptionRemainsExact` | 同上 | 合法 path 精确放行，前缀/后缀不扩大 | 回归护栏 |
| `TestChannelsRejectControlPlanePathBeforeWriting` | `gateway/api_extra_test.go` | enabled 与 disabled 冲突均 400；旧行不变、其它 kind 零写入 | 是 |
| `TestChannelsAllowCustomInboundPath` | 同上 | 合法自定义 path 保存/rebind 不变 | 回归护栏 |

## Done criteria

```bash
grep -c 'func controlPlaneReservedPath(path string) bool' pkg/config/gateway.go                 # 1
grep -c 'func validateChannelInboundPaths(c \*ChannelsSection) error' pkg/config/channels.go    # 1
grep -n -A4 'ExpandChannelEnvReferences(&sec)' pkg/config/channels.go                            # 下一行区域必须含 Validate
grep -n 'if p == strings.TrimSpace(x)' pkg/config/gateway.go                                     # 精确匹配仍在
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestInboundPathCannotExposeControlPlaneOnFallthrough|TestChannelsRejectControlPlanePathBeforeWriting|TestChannelsAllowCustomInboundPath' -count=1 -v
```

- [ ] 三个 gateway 新测试均显示 `--- PASS`；fallthrough 用例有 main Runner + main 冲突行、空目标 route、改前匿名 204 → 改后 401 的证据，合法 Bearer 对照仍 204。
- [ ] 八个入站 path 字段都有 enabled 与 disabled 冲突用例；env 展开、直接构造 predicate、segment 边界均有断言。
- [ ] enabled 与 disabled 的 PUT 冲突都返回 400，既无目标行更新也无其它 kind 部分写入。
- [ ] 豁免仍按精确 path，未新增 prefix/map 扩宽；路由器与 middleware 顺序未改。
- [ ] Verification 全过，architecture 无新增 FAIL。
- [ ] 无自动迁移、无平台分支、无定时器、无防御性「无效就放行」分支；只有本计划文件被改动。

## STOP conditions

1. 527 尚未落地，或 owner 改变了「无凭据无 route」的契约；先解决依赖，不在本计划重新实现 527。
2. Step 1 的真实链没有先返回 204，或红测来自 fixture/编译问题而非匿名豁免；当前因果链被证伪时 STOP。
3. 必须改路由器注册顺序、新增 middleware、修改 `pkg/state` 或做数据库迁移才能修复；说明本计划的单一配置 seam 不足，STOP。
4. 发现另一个不经过 `ParseChannelKindJSON` 的运行时豁免读取路径；先报告调用链，不复制 validator 到各处。
5. 合法现有部署使用 `/api`/`/v1`/`/ws/chat`/`/internal` 作为外部厂商 callback；不要保留例外，报告 owner 做迁移决策。
6. 为满足测试而引入 prefix 豁免、自动 path 重写、未知配置放行或新增平台/定时器逻辑。
7. architecture 出现新 FAIL，或同一验证合理修正后连续失败两次。

## Maintenance

- 新 webhook kind 加入 `WebhookInboundPaths` 时，必须把对应配置字段加入 `validateChannelInboundPaths` 和八字段表测试；否则它不会获得加载期校验。
- 新控制面命名空间出现时，要同时更新 `controlPlaneReservedPath`、segment 边界测试和 fallthrough 集成测试；不能只注册 handler 而忘掉豁免冲突。
- `GatewayControlPlaneAuthExemptPath` 的精确匹配与保留 path 拒绝是安全契约。review 不接受为「兼容旧配置」而添加例外。
- 旧冲突配置不自动迁移是有意行为：外部厂商登记的 URL 不能由程序猜一个替代值。owner 改 path 后需在厂商侧同步并做真实 callback smoke。
- 后续若把渠道配置存储/读取搬出 `ParseChannelKindJSON`，新读取层必须复用同一 validator；本计划的直接构造 predicate 测试仍保留，作为最后的安全边界证明。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19）。**已 ff-only 合入 dev `37a7092d`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-529-inbound-path-control-plane`，分支 `exec-529-inbound-path-control-plane`，基线 `c6391092`；已删除。
- **Commit**: `37a7092d` fix(channels): an inbound path can never exempt the control plane（7 文件，+326）。
- **评审亲跑**: gofmt 空、vet 静默、`pkg/config`/`pkg/channel` ok、`pkg/gateway` 仅 3 条基线既有 `TestParseSlashCommand*` 失败。红→绿：匿名 POST `/api/config` 原 204/新 401；PUT 冲突 enabled/disabled 原 200 写库/新 400 零写入；反证移除 validator+predicate 后 fallthrough 回 204。偏差/遗留（不在范围）：`saveProjectChannels` 把 enabled 存列而 `projectChannelBindings` 仅解析 ConfigJSON，UI 保存的 webhook 绑定会 `Enabled=false`（既有问题，未动）。**2026-12-19 已修复（`f22000e7`）**：新增 `config.ParseChannelKindRowJSON` 把行上的 `Enabled` 写回对应 kind，`projectChannelBindings` 与 `controlPlaneChannelSections` 共用，并补 UI 保存→路由挂载+控制面豁免红→绿测试 `TestUIEnabledProjectChannelMountsAndIsExemptFromControlPlaneAuth`。
