# Plan 527: 渠道入站先验明调用方，再按发件人策略授权

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index. Do not commit, push or merge unless the owner explicitly
> asks. Never print a real channel credential; tests use invented placeholders.
>
> **Drift check (run first)**: 基线是
> `1cec849d1a090429140ddbbfad421dbda2182030`。先跑
> `git diff --stat 1cec849d -- <下文 Files to change 的既有文件>` 与
> `git status --porcelain -- <同一路径集合>`；有改动时逐项重读，保留别人的
> 工作，不得回滚。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'setDefault(&c.Feishu.GroupPolicy, "allowlist")' pkg/config/channels.go   # 实测 1
> grep -c 'setDefault(&c.Dingtalk.DmPolicy, "open")' pkg/config/channels.go        # 实测 1
> grep -c 'setDefault(&c.Dingtalk.GroupPolicy, "open")' pkg/config/channels.go     # 实测 1
> grep -c 'setDefault(&c.Weixin.DmPolicy, "open")' pkg/config/channels.go          # 实测 1
> grep -c 'DmPolicy\|GroupPolicy\|AllowFrom\|GroupAllowFrom' pkg/config/channels.go # 实测 17
> grep -c 'DmPolicy\|GroupPolicy\|AllowFrom\|GroupAllowFrom' pkg/channel/*.go       # 实测每个文件均 0
> grep -c '_ = t.bus.PublishInbound(ctx, Inbound{' pkg/channel/telegram.go          # 实测 1
> grep -c '_ = d.bus.PublishInbound(ctx, Inbound{' pkg/channel/discord.go           # 实测 1
> grep -c '_ = b.bus.PublishInbound(ctx, Inbound{' pkg/channel/ws_bridge.go         # 实测 1
> grep -c '_ = w.bus.PublishInbound(pubCtx, Inbound{' pkg/channel/weixin.go         # 实测 1
> grep -c '_ = e.bus.PublishInbound(r.Context(), Inbound{' pkg/channel/messaging.go # 实测 1
> grep -c '_ = s.bus.PublishInbound(r.Context(), Inbound{' pkg/channel/messaging.go # 实测 1
> grep -c 'if strings.TrimSpace(s.cfg.Secret) != "" && !verifySlackSignature' pkg/channel/slack.go # 实测 1
> grep -c 'return got == expect' pkg/channel/bluebubbles.go                          # 实测 1
> grep -c 'r.URL.Query().Get("secret")' pkg/channel/http_bridge.go                   # 实测 1
> grep -c 'wecomSignature(c.token, timestamp, nonce, encryptedBase64) != strings.TrimSpace(msgSignature)' pkg/channel/wecom.go # 实测 1
> grep -c 'secret != "" && !verifyWhatsAppSignature' pkg/channel/whatsapp.go         # 实测 1
> grep -c 'func senderAllowed\|func constantTimeEqual' pkg/channel/*.go               # 实测每个文件均 0
> grep -c 'WebhookSecret\|WebhookURL' pkg/config/channels.go pkg/channel/messaging.go # 实测两个文件均 0
> test ! -e pkg/channel/inbound_auth.go && test ! -e pkg/channel/inbound_auth_test.go # 实测成功
> ```
>
> 最后三项是本计划尚未实施的前提；若已出现同名实现，不要叠第二套，STOP 并汇报。
>
> 续写核验：2026-12-18 HEAD 已到 `ee897030e2ebdf3249cfcd46ee3435a6133cae5d`；
> `git diff --stat 1cec849d..HEAD -- <本任务相关源码>` 为空，工作树这些文件也无改动。
> 因此 Planned at 保持基线不变，上述实测计数没有被后续提交改变。

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH（同时改变外部消息准入与现有部署的默认行为；任何一个 payload 身份字段认错都会误拒或误放）
- **Depends on**: none
- **Category**: security（合并 2026-12-10 审计 F1+F2+F3）
- **Planned at**: commit `1cec849d`（dev），2026-12-18

## Why this matters

渠道消息会进入 `TurnService.Submit`，能驱动工具、消耗模型额度并写入会话。今天 Telegram/Discord 只认「消息来自厂商连接」，不认「是哪一个用户」；配置里已有的 `allow_from`、`dm_policy`、`group_policy` 甚至没有流入适配器。HTTP 入站侧又同时存在完全无鉴权、空 secret 全收、query 携带 secret 和普通 `==`/`!=` 比较，而这些 path 正因「端点自行鉴权」而豁免控制面鉴权。

完成后，每个本计划覆盖的入口都在 `PublishInbound` 之前作出明确拒绝；webhook 没有入站凭据就没有路由，带策略的适配器真正执行策略，所有共享密钥比较使用同一常数时间原语。

## Current state

### 策略字段存在，但适配器拿不到也从不读取

`pkg/config/channels.go:211-249` 的真实声明包括：

```go
type Feishu struct {
	// 其余字段略
	GroupPolicy    string   `yaml:"group_policy,omitempty" json:"group_policy,omitempty"`
	GroupAllowFrom []string `yaml:"group_allow_from,omitempty" json:"group_allow_from,omitempty"`
}

type Dingtalk struct {
	// 其余字段略
	DmPolicy       string   `yaml:"dm_policy,omitempty" json:"dm_policy,omitempty"`
	GroupPolicy    string   `yaml:"group_policy,omitempty" json:"group_policy,omitempty"`
	AllowFrom      []string `yaml:"allow_from,omitempty" json:"allow_from,omitempty"`
	GroupAllowFrom []string `yaml:"group_allow_from,omitempty" json:"group_allow_from,omitempty"`
}
```

同段 `QQ` 有 `AllowFrom`，`Weixin` 有 `DmPolicy` 与 `AllowFrom`。默认值并不统一：
`pkg/config/channels.go:80-83` 原文是：

```go
	setDefault(&c.Feishu.GroupPolicy, "allowlist")
	setDefault(&c.Dingtalk.DmPolicy, "open")
	setDefault(&c.Dingtalk.GroupPolicy, "open")
	setDefault(&c.Weixin.DmPolicy, "open")
```

但 `pkg/channel/channel.go:409-423` 的构造映射只传凭据/连接字段；例如：

```go
	case "feishu":
		return NewFeishu(FeishuConfig{
			Enabled: ch.Feishu.Enabled, AppID: ch.Feishu.AppID, AppSecret: ch.Feishu.AppSecret,
			Domain: ch.Feishu.Domain, ConnectionMode: ch.Feishu.ConnectionMode,
		})
	case "dingtalk":
		return NewDingTalk(DingTalkConfig{Enabled: ch.Dingtalk.Enabled, ClientID: ch.Dingtalk.ClientID, ClientSecret: ch.Dingtalk.ClientSecret})
	case "qq":
		return NewQQ(QQConfig{Enabled: ch.QQ.Enabled, AppID: ch.QQ.AppID, ClientSecret: ch.QQ.ClientSecret})
```

`FeishuConfig`、`DingTalkConfig`、`QQConfig`、`WeixinConfig` 本身也没有这些策略字段。对 `pkg/channel/*.go` 的策略字段 grep 实测全为 0。这是 finding 描述之外必须一起修的断链：只在 handler 里读一个不存在/未赋值的字段不可能生效。

### Telegram / Discord 在发布前没有发件人判定

`pkg/channel/telegram.go:122-158` 已解码 `Message.From.ID`，但 `pollOnce` 只用 `Chat.ID` 和 `MessageID` 组 session，随后直接发布：

```go
		text := strings.TrimSpace(upd.Message.Text)
		if text == "" || t.bus == nil {
			continue
		}
		sessionID := strconv.FormatInt(upd.Message.Chat.ID, 10) + ":" + strconv.FormatInt(upd.Message.MessageID, 10)
		_ = t.bus.PublishInbound(ctx, Inbound{
			ChannelID: "telegram",
			SessionID: sessionID,
			Text:      text,
		})
```

`pkg/channel/discord.go:231-261` 排除了 bot author，但没有读取 `author.id` 做授权；`channel_id` 是会话目标，不是发件人。`config.Telegram` / `config.Discord`（`pkg/config/channels.go:272-280`）目前也只有 `Enabled` 与 `BotToken`，因此本计划必须给这两类补齐策略配置，不能只「消费已有字段」。

Feishu、DingTalk、QQ 共用 `WSBridge`。`pkg/channel/ws_bridge.go:147-164` 在读到 payload 后仅做通用文本/session 解码便发布；没有授权回调。通用 `decodeInbound`（:194-208）不是厂商事件鉴权器，不能拿 `session_id` 冒充发件人。

### HTTP webhook 的鉴权姿态互不一致

- `pkg/channel/messaging.go:78-98`：Email 从方法检查直接走到 JSON 解码和 `PublishInbound`，没有任何调用方鉴权。
- `pkg/channel/messaging.go:252-267`：SMS `ParseForm` 后直接发布，没有验证 Twilio 签名。
- `pkg/channel/slack.go:47-58`：enabled 就挂载；:115 只有 `Secret != ""` 才验签，所以空 secret 全收。
- `pkg/channel/bluebubbles.go:130-145`：空预期 token 返回 true；接受 `?password=`，最后 `return got == expect`。
- `pkg/channel/http_bridge.go:102-108`：空 secret 跳过整段；非空时接受 header 或 `?secret=`，用 `!=` 比较。
- `pkg/channel/wecom.go:398-400`：签名 SHA1 hex 用 `!=` 比较。
- `pkg/channel/whatsapp.go:72-90` 已有「无 secret 不挂载」；但 :223 的 handler 仍保留 `secret != "" && !verify...` 分支，本计划把它也改成空 secret 必拒，避免直接调用与其它挂法形成例外。

已有的执行先例是已落地的 `plans/239-whatsapp-inbound-authenticates.md`：**鉴权豁免的 webhook 必须自己认证，否则不挂载入站路由**。镜像这个 seam，不在网关另加一套渠道白名单或第二个鉴权中间件。

### 不能把现有 `secret` 字段随意改作 webhook 密码

`pkg/channel/messaging.go:107-128` 证明 Email 的 `Token` 是 SMTP From 地址、`Secret` 是 SMTP password；:225-231 证明 SMS 的 `Secret` 是 Twilio 发件号码、`Token` 才是 Twilio auth token。复用 Email SMTP password 当 webhook secret 会把两个信任域合并，故 Email 新增独立 `webhook_secret`。SMS 使用既有 auth token 验证标准 Twilio 签名，并新增非秘密的 `webhook_url` 作为签名输入，避免相信请求自带的 Host 或 forwarded proto。

`pkg/config/secrets.go:93-118` 已把 `webhook_secret` 及 `_webhook_secret` 后缀判为秘密字段，因此新增该字段会自动进入现有遮罩逻辑，不需要修改 redactor。

## Approach

### A. 一个发件人判定函数，配置默认值按渠道明示

在 `pkg/channel/inbound_auth.go` 新建包内 helper：

```go
func senderAllowed(policy, senderID string, allowFrom []string) bool
func constantTimeEqual(got, expected string) bool
```

规则是：

- `open`：仍要求 `senderID` 非空，之后允许；
- `allowlist`：`senderID` 非空且与列表某一项 trim 后**完整、区分大小写相等**；空列表拒绝；
- 空 policy、未知 policy、空 sender、空/格式不识别的会话类型：拒绝；不得把未知类型当私聊而绕过 `group_policy`；
- 不支持 `*`、子串、正则或大小写折叠，不发明第三套策略词汇；
- `constantTimeEqual` 对空 expected 返回 false，其余统一 `subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1`。签名比较也使用同一原语；不得保留普通 `==`/`!=`。

在 `config.Telegram` / `config.Discord` 与对应内部 Config 增加 `DmPolicy`、`GroupPolicy`、`AllowFrom`、`GroupAllowFrom`，`NormalizeChannels` 给两者默认 `allowlist`/`allowlist`。在既有内部 Config 中补齐 Feishu/DingTalk/QQ/Weixin 策略字段，并在 `BuildProjectChannel` 逐项映射。直接调用构造函数时也要得到相同默认值，避免测试构造与生产构造语义不同。

| 渠道 | 私聊默认与名单 | 群聊默认与名单 | 身份/会话类型来源 |
|---|---|---|---|
| Telegram | `dm_policy=allowlist`，`allow_from` | `group_policy=allowlist`，`group_allow_from` | `message.from.id`；`message.chat.type=private` 为私聊，`group`/`supergroup` 为群聊 |
| Discord | 同上 | 同上 | `author.id`；非空 `guild_id` 为群聊，缺失为 DM；bot 仍先忽略 |
| Feishu | 没有 DM 策略；识别为 `p2p` 且有 sender 才保持放行 | 既有 `group_policy=allowlist`，`group_allow_from` | `event.sender.sender_id.open_id`；`event.message.chat_type` |
| DingTalk | 既有 `dm_policy=open`，`allow_from` | 既有 `group_policy=open`，`group_allow_from` | Stream 事件 `data` JSON 内的 `senderStaffId`（兼容既有 `senderId`）；`conversationType=1` 私聊、`=2` 群聊 |
| Weixin | 既有 `dm_policy=open`，`allow_from` | 无群聊入口 | `msg.FromUserID`，在 `dispatchInbound` 发布前判断 |
| QQ | 只有既有 `allow_from`：所有消息都要求 sender 在列表中，空列表全拒 | 同左，不新增 group policy | gateway `d.author.id`；仅在该厂商事件没有 `id` 时读 `user_openid`/`union_openid`，不拿 group/channel ID 代替 |

Feishu/DingTalk/QQ 在 `WSConfig` 增加 `Authorize func(payload []byte) bool`，`WSBridge.connectAndConsume` 在 `decodeInbound` 和 `PublishInbound` 之前调用；nil 只用于通用 WSBridge 自身，三个真实适配器必须都安装回调。每个适配器只负责把自己的原始事件规范化成 sender + conversation kind，再调用同一个 `senderAllowed`。解析失败、字段互相矛盾或身份缺失都拒绝，不能新增「解析失败就 open」的兜底。

### B. Webhook 统一 fail-closed，并镜像 plan 239 的挂载 seam

统一选择 **secret/必需签名参数未配置时拒绝挂载入站路由**，而不是把一个空密钥全收的 handler 挂在鉴权豁免 path 上。理由：路由表就是现有最小、集中且可测试的 enforcement seam；不挂载还能让后续 plan 529 处理「豁免 path 与实际路由不一致」的问题。health 路由不属于 agent 入站，可按现状保留。

handler 自身也必须在 expected credential 为空时拒绝，且无效凭据不得发布消息；这不是另一种部署策略，而是移除 `secret != ""` fail-open 分支后留下的单一请求不变量。拒绝响应用既有 401/403，不回显 secret、签名或解析细节。

| 适配器 | 必需入站凭据/配置 | 修复后的请求认证 |
|---|---|---|
| Slack | `Secret` | 既有 Slack HMAC 验签；空 secret 不挂 inbound，handler 空 secret 也拒绝 |
| WhatsApp | `Secret` | 保留 plan 239 的 raw-body HMAC；比较换统一常数时间原语，poll loop 不变 |
| BlueBubbles | `authToken()`（Token 优先、Secret 兼容） | 仅既有 password/guid **headers**；删除 inbound `?password=`；空 token 不挂路由；outbound API 的 password 参数不改 |
| HTTPBridge / Webhook | `Secret` | 仅 `X-Forebrain-Secret`；删除 `?secret=`；空 secret 不挂 inbound，health 保留 |
| Email | 新增独立 `WebhookSecret` | `X-Forebrain-Secret` + 常数时间比较；SMTP Token/Secret 用途不变 |
| SMS | 既有 Twilio `Token` + 新增 `WebhookURL` | 标准 `X-Twilio-Signature`：HMAC-SHA1(auth token, webhook URL + 按 key 排序拼接的 `r.PostForm` key/value)，Base64 解码后常数时间比较；任一配置缺失就不挂路由 |
| WeCom / WeComCallback | 既有 Token、EncodingAESKey、CorpID 三者都必需 | 任一缺失就不注册该 callback path 的 GET/POST，health 仍注册；齐全时保留既有加解密与签名流程，签名相等判断换为常数时间比较；错误仍不得发布 |

SMS 不能用请求的 Host 或 `X-Forwarded-*` 拼签名 URL；`WebhookURL` 必须是 operator 配置给 Twilio 的完整外部 callback URL。请求解析继续使用 `ParseForm`，但签名只覆盖 `PostForm`，不覆盖 query 参数。

### C. 行为变更清单（必须进入交付报告，告知 owner）

1. **Telegram/Discord 新默认双 allowlist**：未配置名单时不再接受任何用户；要恢复旧语义必须显式设置 `dm_policy: open` 与 `group_policy: open`。QQ 空 `allow_from` 也变为全拒。
2. Feishu 既有默认 `group_policy=allowlist` 首次真正生效，空 `group_allow_from` 的群消息会被拒；DingTalk/Weixin 既有 `open` 默认保持不变。
3. Slack/BlueBubbles/HTTP bridge/Email/SMS 在入站凭据不全时不再挂载入站路由；**WeCom/WeComCallback 缺 Token、EncodingAESKey、CorpID 中任一项时也不再挂载 callback path 的 GET/POST**。已有部署必须补齐对应配置。health（含 WeCom health）、outbound 与 WhatsApp poll 不因此停用。
4. BlueBubbles `?password=` 与 HTTP bridge `?secret=` 不再接受；调用方必须改既有 header。Email 不再能匿名 POST，必须配置独立 webhook secret。SMS 必须配置完整 webhook URL 并由 Twilio 签名。
5. 所有无法取得可信 sender/conversation 类型的受限消息都会丢弃且不发布。这是 fail-closed，不得为让旧 fixture 通过而改成 open；旧测试 fixture 应补身份与明确策略。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/config/channels.go` | Telegram/Discord 策略字段与默认值；Email `WebhookSecret`；SMS `WebhookURL`；trim/default |
| `pkg/config/channels_test.go` | 默认矩阵、字段 round-trip、表单字段覆盖 |
| `pkg/channel/inbound_auth.go`（新建） | 唯一 sender policy 与常数时间比较 helper |
| `pkg/channel/inbound_auth_test.go`（新建） | open/allowlist/未知值/空 sender/精确匹配测试 |
| `pkg/channel/channel.go` | `BuildProjectChannel` 完整策略与新 webhook 字段映射 |
| `pkg/channel/channel_test.go` | 构造映射测试，防止配置再次在边界丢失 |
| `pkg/channel/telegram.go`, `pkg/channel/telegram_test.go` | chat type、sender 授权、发布前拒绝 |
| `pkg/channel/discord.go`, `pkg/channel/discord_test.go` | author ID、DM/guild 分类、发布前拒绝 |
| `pkg/channel/ws_bridge.go`, `pkg/channel/ws_bridge_test.go` | `WSConfig.Authorize` 的唯一 WS enforcement seam |
| `pkg/channel/feishu.go`, `pkg/channel/feishu_test.go` | Feishu 原始事件身份解析与 group policy |
| `pkg/channel/dingtalk.go`, `pkg/channel/dingtalk_test.go` | DingTalk Stream `data` 身份解析与双策略 |
| `pkg/channel/qq.go`, `pkg/channel/qq_test.go` | QQ sender allowlist |
| `pkg/channel/weixin.go`, `pkg/channel/weixin_test.go` | `FromUserID` 的 DM policy |
| `pkg/channel/messaging.go`, `pkg/channel/homeassistant_test.go` | Email/SMS 鉴权、fail-closed 挂载；更新该文件中的既有 Email/SMS fixtures |
| `pkg/channel/slack.go`, `pkg/channel/slack_test.go` | 空 secret 不挂 inbound、handler fail-closed、常数时间签名比较 |
| `pkg/channel/whatsapp.go`, `pkg/channel/whatsapp_test.go` | 保留 239 挂载 seam，移除 handler 空 secret 放行并统一比较 |
| `pkg/channel/bluebubbles.go`, `pkg/channel/bluebubbles_test.go` | 去 query 入站凭据、常数时间比较、无 token 不挂载 |
| `pkg/channel/http_bridge.go`, `pkg/channel/http_bridge_test.go` | 去 query secret、常数时间比较、无 secret 不挂 inbound |
| `pkg/channel/wecom.go`, `pkg/channel/wecom_test.go` | 缺任一 callback 必需字段时不挂 GET/POST、保留 health；签名比较改常数时间，坏签名不发布 |

**不改**：`pkg/gateway/controlplane.go`、`pkg/config/gateway.go` 与任何 `inbound_path` 校验（属于后续 plan 529）；前端（渠道字段由 `ChannelKindFields` 反射生成）；其它无策略适配器；schema、go.mod、定时器、平台分支。不得修改或回滚工作树中其他 agent 的在途文件。

## Verification

改动前先存 architecture 失败名单；改后只允许逐行相同（本任务登记为 4 个预存 FAIL，判据是**无新增 FAIL**，不是要求全绿）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-527-before.txt

gofmt -l cmd pkg third_party plugins        # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/channel ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-527-before.txt -   # 必须无输出
```

本计划只新增标准库 import，不新增/删除 `pkg/...` 包间依赖，不重跑 `scripts/package-graph.sh`，不改 `pkg/architecture/testdata/graph.json`。若实际实现需要新增包间 import，STOP，不要顺手改图。

## Steps

### Step 1 — 先写策略与 webhook 红测，钉住当前缺陷

在 `inbound_auth_test.go` 写 `TestSenderAllowedPolicyMatrix`，当前因 helper 不存在而编译红。分别在 Telegram、Discord、Feishu、DingTalk、QQ、Weixin 测试文件写「未授权 sender 不发布」用例；在 Slack、BlueBubbles、HTTPBridge、Email、SMS 写「缺入站凭据不挂 inbound」和「坏凭据不发布」用例；在 `wecom_test.go` 写 `TestWeComWithoutRequiredCredentialsOmitsCallbacks`，当前 GET/POST 仍注册，必须先红。先只加测试，运行聚焦命令并保存红输出；`no tests to run` 不算红。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSenderAllowedPolicyMatrix|Test.*Unauthorized|Test.*Without.*' -count=1 -v`
→ 必须因缺少 helper/策略字段或旧行为仍放行而失败，输出里能看到新用例或编译错误；若全 PASS，STOP。

### Step 2 — 加共享 helper、配置字段和完整构造映射

实现 `inbound_auth.go` 的两个 helper；修改 `config/channels.go`、各内部 Config 与 `BuildProjectChannel`。默认值严格按上表，不用反射绕过显式映射。`channel_test.go` 新增逐 kind 测试，断言构造后的内部 cfg 带齐策略（测试在同包，可直接读取）。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/channel -run 'TestSenderAllowedPolicyMatrix|TestChannelKind|TestBuildProject' -count=1`
→ 新 helper/默认/映射用例 PASS。

### Step 3 — Telegram：按真实 sender 和 chat type 授权

给轮询消息的 `Chat` 增加 `Type string`，把 `From.ID` 转成十进制 sender；在组 session 之前判定。私聊用 `AllowFrom`，group/supergroup 用 `GroupAllowFrom`。测试覆盖默认拒绝、显式 open、名单命中/未命中、空 sender、未知 chat type，且每种拒绝都断言 bus 事件数不增。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'Telegram' -count=1` → `ok`。

### Step 4 — Discord：author.id 而不是 channel.id

在 `handleMessageCreate` 既有 bot 排除之后、发布之前读取 `author.id` 与 `guild_id`。DM/guild 分别走对应策略；缺 author.id 必须拒绝。既有测试 fixture 要显式选择 open 或填名单，不能删除新断言行。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'Discord' -count=1` → `ok`。

### Step 5 — WSBridge + Feishu：先装一次 seam，再接 group policy

在 `WSConfig` 加 `Authorize`，于 `connectAndConsume` 的 `decodeInbound` 之前执行；拒绝时继续读下一帧，不断连、不启动 goroutine。`ws_bridge_test.go` 用两个连续 payload 证明第一帧被拒、第二帧获准且只发布一次。Feishu 解析上表的实际嵌套事件，p2p 只在 sender 非空时放行，group 走既有默认 allowlist；未知 `chat_type` 拒绝。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'WS|Feishu' -count=1` → `ok`，新 WS 用例事件数恰为 1。

### Step 6 — DingTalk：保留 open 默认，但 allowlist 必须真实生效

解析 Stream 事件的 `data` JSON 字符串，按上表提取 sender 与 conversationType；安装 `Authorize`。测试分别证明 open/open 保持、dm allowlist 拒绝非名单、group allowlist 拒绝非名单、未知 conversationType/空 sender 拒绝。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'DingTalk|Dingtalk' -count=1` → `ok`。

### Step 7 — QQ 与 Weixin：各自入口消费已有名单/策略

QQ 安装 `Authorize`，所有厂商消息以 author sender 对 `AllowFrom` 精确匹配，空列表拒绝。Weixin 在 `dispatchInbound` 中、存储 context token 与发布之前执行 DM policy；拒绝消息不能借 context token 更新变成「部分接受」。两者都补未授权不发布及默认行为测试。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'QQ|Weixin' -count=1` → `ok`。

### Step 8 — Email：新增独立 webhook secret，不复用 SMTP password

贯通 `config.Email.WebhookSecret` → `EmailConfig.WebhookSecret`。`Start` 在 enabled 但 secret 空时记录不含秘密值的 warning 并不注册 inbound；handler 只接受 `X-Forebrain-Secret`，空/错值 401 或 403 且不发布。既有 `homeassistant_test.go` 的 Email 正例补独立 webhook 凭据，SMTP 测试不变。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'Email' -count=1` → `ok`。

### Step 9 — SMS：验证 Twilio 签名，配置完整外部 URL

贯通非秘密 `WebhookURL`；实现 Twilio 的 URL + 排序 POST 参数 HMAC-SHA1/Base64 验证。缺 Token 或 WebhookURL 不挂 inbound；坏签名、缺签名不发布。测试至少覆盖两个乱序 form key 仍得到同一合法签名、body 改动被拒、query 不参与 `PostForm` 签名、URL 改动被拒。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'SMS|Twilio' -count=1` → `ok`。

### Step 10 — Slack 与 WhatsApp：统一到同一 fail-closed/比较规则

Slack 缺 Secret 时只保留 health、不挂 inbound；handler 对空 secret 与坏签名都拒绝。WhatsApp 保留既有 MountRoutes 逻辑，把 handler 改为空 secret 必拒。两者 raw-body HMAC、时间窗和响应形状不改，签名比较换 `constantTimeEqual`。既有正例全部签名，不再用空 secret 绕过。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'Slack|WhatsApp' -count=1` → `ok`。

### Step 11 — BlueBubbles 与 HTTPBridge/Webhook：凭据只走 header

删除 inbound query 读取；BlueBubbles 保留既有 header 名称和 Token→Secret 优先级，HTTPBridge 只读 `X-Forebrain-Secret`。无凭据不挂 inbound，handler 空 expected 也拒绝；所有比较走 `constantTimeEqual`。把原 query 正例改为「query 即使含正确值也拒绝」，另写 header 正例。BlueBubbles outbound 的厂商 API 调用不改。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'BlueBubbles|HTTP|Webhook' -count=1` → `ok`。

### Step 12 — WeCom/WeComCallback：缺签名参数就不挂 callback，health 保留

先改 `WeCom.Start` 的注册逻辑，而不是只改比较：`w.bus = bus` 与 health GET 注册保持执行；仅当 `Token`、`EncodingAESKey`、`CorpID` trim 后都非空时，才注册 `w.cfg.CallbackPath` 的 GET `handleVerify` 与 POST `handleMsg`。任一字段为空时，两个 callback method 都不注册，记录一条不含凭据值的 warning 并返回 nil。这个判断同时覆盖 `wecom` 与 `wecom_callback` 两种 `ChannelID`；不要只跳过 POST 而留下同样验签的 GET。

在 `WXBizMsgCrypt.Decrypt` 用 `constantTimeEqual(strings.TrimSpace(msgSignature), wecomSignature(...))`；不得改签名算法、加密流程或把凭据写入错误。

`TestWeComWithoutRequiredCredentialsOmitsCallbacks` 在 `ChannelID=wecom` 与 `wecom_callback` 下各跑一遍，用表分别缺 Token、EncodingAESKey、CorpID，均设 Enabled=true，断言 callback path 的 GET/POST 键都不存在、health 键存在且回答 200。另设三者齐全的对照，断言 GET/POST 都存在。现有 `TestWeComNewIDStartStopAndRegister`（`wecom_test.go:27-64`）若在缺字段 fixture 上继续断言 custom GET/POST 存在，必须给该 fixture 补测试专用字段；disabled health=404、enabled health=200 的旧断言保持。签名测试再用一位不同的同长度签名证明拒绝且不发布，合法签名仍通过。

**Verify**：
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'WeCom|WXBiz' -count=1` → `ok`，且 `TestWeComWithoutRequiredCredentialsOmitsCallbacks` 的每个缺失字段子用例都 PASS。

### Step 13 — 全量门禁与范围核对

运行 `## Verification` 的全部命令，再运行 Test plan 中所有新测试的 `-v` 聚焦命令。报告行为变更清单逐项对应的测试证据，不把「没跑真厂商 callback」写成已验证。

**Verify**：所有命令达到 Verification 的期望；`git status --porcelain -- <Files to change>` 只列本计划文件，其它路径无本计划改动。

## Test plan

| 测试/测试组 | 文件 | 钉住什么 | 红→绿 |
|---|---|---|---|
| `TestSenderAllowedPolicyMatrix` | `inbound_auth_test.go` | open、allowlist、未知 policy、空 sender、精确且区分大小写匹配 | 是 |
| `TestBuildProjectChannelCarriesInboundPolicies` | `channel_test.go` | 每个内部 Config 收到配置值与默认值 | 是（字段当前不存在） |
| Telegram/Discord 授权表 | 各自 `_test.go` | 默认拒绝、open、DM/group 名单、空身份不发布 | 是 |
| `TestWSBridgeAuthorizesBeforePublishing` | `ws_bridge_test.go` | 拒绝帧不会发布，后续允许帧仍可处理 | 是 |
| Feishu/DingTalk/QQ payload 表 | 各自 `_test.go` | 厂商身份字段、会话类型、解析失败 fail-closed | 是 |
| Weixin DM 授权 | `weixin_test.go` | open 默认、allowlist、拒绝时不存 token/不发布 | 是 |
| Email webhook auth | `homeassistant_test.go` | 独立 secret、无 secret 无 route、错 header 不发布、SMTP 不受影响 | 是 |
| SMS Twilio signature | `homeassistant_test.go` | 排序 form、篡改、缺配置无 route、合法签名发布一次 | 是 |
| Slack/WhatsApp fail-closed | 各自 `_test.go` | 空 secret 无 inbound，handler 直调也不放行，合法签名不变 | 是 |
| BlueBubbles/HTTP query refusal | 各自 `_test.go` | 正确值放 query 也拒绝；header 才接受 | 是 |
| `TestWeComWithoutRequiredCredentialsOmitsCallbacks` | `wecom_test.go` | 两种 ChannelID 下缺 Token/EncodingAESKey/CorpID 任一项时 GET/POST 都不注册，health 保留；齐全对照注册两者 | 是，当前 callback 仍注册 |
| WeCom constant-time path | `wecom_test.go` | 同长度坏签名拒绝，合法签名保持 | 否（等安全原语替换；不伪称行为红→绿，旧 `!=` 由 Done 的静态检查消灭） |
| 既有 `pkg/config`/`pkg/channel`/`pkg/gateway` 全套 | — | 路由、redaction、渠道绑定无回归 | 回归护栏 |

每个新授权测试都必须同时断言 HTTP 状态/连接后续行为与 **bus 没有新增事件**；只测 helper 不算修复完成。至少对一个 Telegram 与一个 HTTP webhook 用例做反证：临时恢复旧的直接发布/空 secret 放行，新测试必须变红，恢复后再绿。

## Done criteria

```bash
# 1. 策略不再只停留在 config，共享 helper 唯一
grep -c 'func senderAllowed(policy, senderID string, allowFrom \[\]string) bool' pkg/channel/inbound_auth.go   # 1
grep -c 'func constantTimeEqual(got, expected string) bool' pkg/channel/inbound_auth.go                    # 1
grep -n 'DmPolicy\|GroupPolicy\|AllowFrom\|GroupAllowFrom' pkg/channel/telegram.go pkg/channel/discord.go pkg/channel/feishu.go pkg/channel/dingtalk.go pkg/channel/qq.go pkg/channel/weixin.go pkg/channel/channel.go  # 每个适配器与映射均有命中

# 2. 旧 fail-open 与 query 凭据路径消失
grep -n 'return got == expect' pkg/channel/bluebubbles.go                                                   # 空
grep -n 'r.URL.Query().Get("password")' pkg/channel/bluebubbles.go                                          # 空
grep -n 'r.URL.Query().Get("secret")' pkg/channel/http_bridge.go                                            # 空
grep -n 'secret != "" && !verifyWhatsAppSignature\|s.cfg.Secret) != "" && !verifySlackSignature' pkg/channel/whatsapp.go pkg/channel/slack.go # 空
grep -n 'wecomSignature(c.token, timestamp, nonce, encryptedBase64) !=' pkg/channel/wecom.go                  # 空

# 3. 新字段使用既有秘密词，且生产比较使用统一原语
grep -n 'WebhookSecret\|WebhookURL' pkg/config/channels.go pkg/channel/messaging.go pkg/channel/channel.go  # 均有预期命中
grep -n 'subtle.ConstantTimeCompare' pkg/channel/inbound_auth.go                                            # 1

# 4. 所有聚焦与包级测试确实执行
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/channel ./pkg/gateway -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSenderAllowedPolicyMatrix|TestBuildProjectChannelCarriesInboundPolicies|TestWSBridgeAuthorizesBeforePublishing' -count=1 -v
```

- [ ] 上述 grep 的数量/空结果符合注释；三条新测试均显示 `--- PASS`，不是 `[no tests to run]`。
- [ ] 所有七类 webhook 的缺凭据行为都有「无 inbound route」断言；坏凭据都有「不发布」断言。其中 WeCom/WeComCallback 必须分别断言缺 Token、EncodingAESKey、CorpID 时 callback GET/POST 均不存在，health 仍存在。
- [ ] 所有六个 sender-policy 适配器均有真实 payload 授权测试，默认矩阵与本计划一致。
- [ ] Verification 的 gofmt、vet、architecture 无新增 FAIL 全通过。
- [ ] 交付报告逐项复述「行为变更清单」，列出未做的真实厂商联调。
- [ ] 未改 out-of-scope 文件；未写 plans/README.md（若 reviewer 明确接管索引）。

## STOP conditions

1. Drift 内容锚不一致、同名 helper/字段已存在，或需要回滚别人的在途修改。
2. Step 1 的新测试没有先失败，或失败原因与「策略不存在/鉴权放行」无关。
3. Feishu/DingTalk/QQ 的真实原始事件无法提供表中 sender/conversation 字段。**不要**改用 session/chat/group ID 冒充 sender，也不要把未知类型当 DM；记录一份去掉秘密值的字段结构并 STOP。
4. 为支持某厂商而必须改 `Inbound` 公共结构、引入第二个 Bus 授权层、修改 gateway middleware 或新增包间依赖；本计划的 seam 不够时应重审设计。
5. SMS 厂商要求签名的 URL 不是配置的完整 `WebhookURL`，或必须信任未认证 Host/X-Forwarded-* 才能验证；STOP，不采用弱化解法。
6. 某现有文档明确承诺匿名 webhook 或 query secret 是长期公共契约；把文档路径交给 owner，不自行保留兼容分支。
7. 为使旧测试变绿而需要把空名单改成 open、把未知 policy 改成放行、新增平台分支/定时器/重试，或把秘密写进日志。
8. `pkg/architecture` 出现新的 FAIL，或同一验证在合理修正后仍连续失败两次。

## Maintenance

- 新渠道若加入 `config.WebhookInboundPaths`，就必须同时提供端点鉴权并遵守「无入站凭据无 inbound route」；review 时先找 `PublishInbound`，确认它位于认证和 sender 授权之后。
- `dm_policy`/`group_policy` 的默认值是安全契约。修改 `NormalizeChannels` 时必须同步构造函数默认值、Build 映射和本计划矩阵测试，不能只改 UI 默认值。
- `WSConfig.Authorize` 的三个真实适配器都必须安装；若将来增加 WS 适配器，nil 只能表示这个通用桥自身没有用户策略，不能成为真实渠道的便捷绕过。
- `group_allow_from` 在本计划里是**群消息发件人**名单，不是群 ID 名单；`channel_id`/`chat_id`/`group_openid` 永远不能代替 sender。需要「按群授权」是后续独立功能，不要复用字段偷换语义。
- Email `webhook_secret` 与 SMTP `secret`、SMS auth token 与发件号码必须保持不同语义。未来改 redaction 时保留 `webhook_secret` 的秘密分类。
- 本计划不联调真实厂商，也不处理 inbound path 与控制面冲突；后者由 plan 529 在 527 之后落地。部署前 owner 需按行为变更清单配置名单与 webhook 凭据，并分别做一次真实厂商 callback smoke。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；executor general-purpose）。**已按 owner 指令于 2026-12-19 ff-only 合入 dev `4d7e1813`（`1836a85a..4d7e1813`），worktree 与同名分支已删除，未 push**。Owner 已审阅并通过行为变更清单（2026-12-19）。

- **Worktree/分支**: `.worktrees/exec-527-channel-inbound-auth`，分支 `exec-527-channel-inbound-auth`，基线 `1836a85a`（dev）；已删除。
- **Commits**: `4d7e1813` fix(channel): authenticate channel callers before sender authorization（33 文件，+1613/−156）。
- **评审亲跑**: `gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` 退出 0 静默；`go test -tags fts5 ./pkg/config ./pkg/channel` ok（config 2.667s / channel 1.516s）；`./pkg/gateway` 仅 3 条基线既有失败（`TestParseSlashCommandNewSwitchesTuiSession`、`...NewDoesNotCopyPriorTranscriptIntoNewSession`、`...PassesThroughUnsupportedSlashDuringRun`，在主树基线 `1836a85a` 亲跑同样失败）；`./pkg/architecture` 在 worktree 仅 `TestWebBuildLoadsNoExternalAsset`（fresh worktree dist 只有 .gitkeep，before/after 相同，主树基线 0 FAIL）；Done criteria 全部 grep 命中/归零符合；新测试 `-v` PASS。独立反证：`go test -overlay` 去掉 Telegram 授权守卫 → 4 个未授权子用例 FAIL；HTTP bridge 改回恒放行 → `TestHTTPBridgeWithoutSecretOmitsInboundRoute` FAIL（code=200、事件发布），恢复后绿。合入后主树复跑 gofmt 空、`pkg/config`+`pkg/channel` ok。
- **偏差**: 计划 Files-to-change 外仅改 `pkg/gateway/channels_test.go` 1 行 seed fixture（给 webhook 配置补 `secret`，因 fail-closed 后原 fixture 不再挂载路由）；未改任何 gateway 生产代码，判定合理。
- **未做**: 未联调真实厂商 callback（本地 fixture/httptest 覆盖）；真实部署需按行为变更清单补齐名单与凭据。
