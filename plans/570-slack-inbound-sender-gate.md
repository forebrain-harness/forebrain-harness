# Plan 570: Slack 入站门槛：按发送者白名单放行，并对重投事件去重

- **Generated and delivered by**: qkey/kimi-k3.1-pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: security
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

Slack 入站只校验工作区签名，不校验**是谁**发的：`pkg/channel/slack.go:139-152` 把任何非 bot
的 `message` 事件直接 `PublishInbound`，而会话键是 `频道ID[:thread_ts]`
（`slack.go:148-150`）。频道里任何同事在机器人所在频道发一句话，就进入**操作者已有的会话**
（同一频道/线程的会话），能读它的历史、能继续指挥它。在本仓默认预设下 `read_file`/`code_search`
不问即跑，而沙箱允许读整个文件系统（owner 决定，见 plan 229），所以这是一条真实的
「旁人 → 读文件 → 把答案发回频道」链路。

同包另外六个适配器都用 `senderAllowed`（`pkg/channel/inbound_auth.go:16`）判发送者，
telegram/discord 的默认值是 `allowlist`（`pkg/config/channels.go:90,92`）；Slack 连字段都没有。

另外 Slack 会重投事件（超时/非 2xx 时按 `X-Slack-Retry-Num` 重发），`handleEvents` 不去重，
而 `PublishInbound` 是异步 goroutine（`pkg/gateway/server.go:687-704`），网关繁忙或重启就会让
同一句话开两个回合、跑两次工具。同包的企微/WhatsApp/mattermost 已经有 5 分钟窗口去重
（`pkg/channel/wecom.go:267-285`）。

## Current state

- `pkg/channel/slack.go:18-35`（配置与结构体，注意没有 allow 字段）：

```go
type SlackConfig struct {
	Enabled     bool
	InboundPath string
	OutboundURL string
	BotToken    string
	Secret      string
}

type Slack struct {
	cfg        SlackConfig
	bus        Bus
	httpClient *http.Client
}
```

- `pkg/channel/slack.go:113-160`（`handleEvents` 的核心）：

```go
	if !verifySlackSignature(r, body, s.cfg.Secret) {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	var envelope map[string]any
	if json.Unmarshal(body, &envelope) != nil {
		http.Error(rw, "bad payload", http.StatusBadRequest)
		return
	}
	if typ := strings.TrimSpace(slackString(envelope["type"])); typ == "url_verification" {
		...
	}
	event, _ := envelope["event"].(map[string]any)
	if event != nil && strings.TrimSpace(slackString(event["type"])) == "message" && !slackBool(event["bot_id"] != nil) {
		channelID := strings.TrimSpace(slackString(event["channel"]))
		text := strings.TrimSpace(slackString(event["text"]))
		threadTS := strings.TrimSpace(slackString(event["thread_ts"]))
		if threadTS == "" {
			threadTS = strings.TrimSpace(slackString(event["ts"]))
		}
		if channelID != "" && text != "" && s.bus != nil {
			sessionID := channelID
			if threadTS != "" {
				sessionID = channelID + ":" + threadTS
			}
			_ = s.bus.PublishInbound(r.Context(), Inbound{
				ChannelID: "slack",
				SessionID: sessionID,
				Text:      text,
				Raw:       envelope,
			})
		}
	}
```

- 复用点 `pkg/channel/inbound_auth.go:16`（`senderAllowed(policy, senderID string, allowFrom []string) bool`，
  文档写明「unknown policy refuses everything」，空名单=全拒）。
- 配置与装配：`pkg/config/channels.go:388-394`（`type Slack struct`）、
  `pkg/channel/channel.go:366-370`（`case "slack": return NewSlack(SlackConfig{...})`）。
- 去重先例 `pkg/channel/wecom.go:36-42`（`dedupMu sync.Mutex` / `seenMsg map[string]time.Time`）与
  `:267-285`（`acceptMessage(msgID)`：5 分钟窗口、剪枝、重复返回 false）。
- 现有测试 `pkg/channel/slack_test.go`（有 `verifySlackSignature` 辅助与 `slackBus` 捕获器，
  先读一遍确认名字再用）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel ./pkg/config` | exit 0 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSlack' -count=1` | ok |
| 配置测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1` | ok |

## Scope

**In scope**:
- `pkg/channel/slack.go`、`pkg/channel/slack_test.go`
- `pkg/channel/channel.go`（只改 `BuildProjectChannel` 的 slack 分支）
- `pkg/config/channels.go`（只改 `Slack` 结构体与它的 normalize/default）

**Out of scope**:
- 其他适配器（email / sms / whatsapp / bluebubbles / http_bridge / ws_bridge 同样没有发送者门槛）——
  本计划只落地 Slack；其余记进报告（见 STOP 条件的说明）。
- 会话键（`频道ID:线程`）不变：白名单落地后不需要按发送者分会话。
- Web 渠道设置页的字段文案与渲染（`Slack` 新字段在 yaml 配，前端表单如未覆盖，写进报告）。

## Git workflow

- Worktree: `.worktrees/570-slack-inbound-sender-gate`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: 配置字段（照 telegram 的 dmpolicy/allow_from 形状）

`pkg/config/channels.go` 的 `type Slack struct` 增加：

```go
	DmPolicy  string   `yaml:"dm_policy,omitempty" json:"dm_policy,omitempty"`
	AllowFrom []string `yaml:"allow_from,omitempty" json:"allow_from,omitempty"`
```

并在同一文件里照 `Slack.InboundPath` 的写法做三处：
- `strings.TrimSpace(c.Slack.DmPolicy)` 归一化（同 `:62-72` 那一组）；
- `setDefault(&c.Slack.DmPolicy, "allowlist")`（同 `:87-92` 一组）；
- 若该文件里有一张「环境变量/来源」登记表（`:139` 附近），按同样形状补两行（照 `DmPolicy` 的既有行写）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1` → ok

### Step 2: 装配与入站门槛

- `pkg/channel/slack.go`：`SlackConfig` 增加 `DmPolicy string` 与 `AllowFrom []string`；
  `NewSlack` 原样保存。
- `pkg/channel/channel.go:366-370` 的 slack 分支补
  `DmPolicy: ch.Slack.DmPolicy, AllowFrom: ch.Slack.AllowFrom`。
- `handleEvents` 里，在 `PublishInbound` 之前取发送者：

```go
		user := strings.TrimSpace(slackString(event["user"]))
		if !senderAllowed(s.cfg.DmPolicy, user, s.cfg.AllowFrom) {
			slog.Warn("slack inbound from a sender the allowlist refuses", "user", user, "channel", channelID)
		} else if channelID != "" && text != "" && s.bus != nil {
			... 原来的 PublishInbound 分支 ...
		}
```

注意：未放行的事件**仍然回 `200 {"ok":true}`**（Slack 对非 2xx 会重投，拒绝不等于报错）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSlack' -count=1` → ok（既有用例可能因为新默认值需要显式给 `DmPolicy`，按 Step 4 统一改）

### Step 3: 事件去重（照 wecom 的 acceptMessage）

- `Slack` 结构体加 `dedupMu sync.Mutex` 与 `seenMsg map[string]time.Time`（`NewSlack` 初始化 map）。
- 新增方法 `acceptEvent(eventID string) bool`，逐字照 `pkg/channel/wecom.go:267-285` 的
  `acceptMessage`（5 分钟窗口、先剪枝、见过返回 false）。事件键取 `envelope["event_id"]`（字符串），
  为空时返回 true（不拦）。
- `handleEvents` 在 `event != nil` 判断之后调用一次 `if !s.acceptEvent(eventID) { 200; return }`。

**Verify**: 同上 → ok

### Step 4: 测试

在 `pkg/channel/slack_test.go` 新增（结构照现有 Slack 入站用例，用 `verifySlackSignature` 造签名头）：

1. 白名单含发送者 → 事件进入 bus（`len(bus.inbound) == 1`）。
2. 白名单不含发送者 → bus 为空，HTTP 仍 200。
3. 同一 `event_id` 发两次 → bus 只有 1 条。
4. `DmPolicy: "open"` → 任何发送者都放行（保留运维显式打开的能力）。
5. 既有用例补齐：凡是构造 `SlackConfig{Enabled: true, ...}` 且期望收到事件的用例，显式带上
   `DmPolicy: "allowlist", AllowFrom: []string{"U1"}` 并在事件里写 `"user": "U1"`。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSlack' -count=1` → ok，新用例 4 条 PASS

## Test plan

见 Step 4。回归点：`url_verification` 握手仍然回显 challenge；签名不对仍 403。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel ./pkg/config` exit 0
- [ ] `go test ./pkg/channel ./pkg/config -count=1` 全 ok，新用例 4 条 PASS
- [ ] `grep -n "senderAllowed(s.cfg.DmPolicy" pkg/channel/slack.go` 命中 1 处
- [ ] `git status` 只有 scope 内 4 个文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- `handleEvents` / `Slack` 结构体 / `BuildProjectChannel` 的 slack 分支与摘录不一致。
- `pkg/config/channels.go` 里没有 `setDefault` 那组归一化写法（结构变了），先报告。
- 既有 Slack 入站用例在新默认值下全红且需要改的用例超过 3 个（说明测试形态与预期不同）。
- 发现 Web 渠道设置页要求每个 yaml 字段都必须有表单映射，缺字段会导致页面报错 —— 报告，不要自建 UI。

## Maintenance notes

- **行为变化（必须写进交付报告）**：Slack 默认改为 `dm_policy: allowlist` 且 `allow_from` 为空 ⇒
  升级后现有 Slack 安装**任何**消息都不再进会话，直到运维在 yaml 里填 `allow_from`（或显式设
  `dm_policy: open`）。这与 telegram/discord 的默认一致，日志里有一条 `slack inbound from a sender
  the allowlist refuses` 提示原因。
- 其余没有发送者门槛的适配器（email/sms/whatsapp/bluebubbles/http_bridge/ws_bridge）是本发现的
  同类问题，按 owner「同类问题一并修」的原则应另立计划，本计划不含。
- 评审重点：未放行的事件是否仍回 200；`event_id` 为空时是否不拦（否则模块事件会被误留）。
