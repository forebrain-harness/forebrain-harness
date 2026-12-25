# Plan 569: 渠道出站长回复按平台上限分段发送，不再整条丢失或被按字面量截断

- **Generated and delivered by**: qkey/kimi-k3.1-pro@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/channel/telegram.go pkg/channel/discord.go pkg/channel/wecom.go pkg/channel/telegram_test.go pkg/channel/discord_test.go pkg/channel/wecom_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

三个渠道的出站把整段回答一次交给平台 API，没有任何长度切分：

- Telegram `sendMessage` 上限 4096 个 UTF-16 码元 —— 超长整条被拒，用户什么也收不到；
- Discord 发消息上限 2000 字符 —— 同上；
- 企微 `wecomTruncateUTF8(o.Text, 2048)` 按 **rune 数** 比较，而企微 `text.content` 的上限是
  **2048 字节**：中文约 682 字就会被接口拒收（整条丢失），即便没超也静默截断、不告诉用户。

发送失败在 `pkg/gateway/server.go:670-681` 只写一行 `slog.Error`，回合已经落盘，用户侧没有
任何回执，所以这条缺陷只能在服务端日志里看见。

修法：在 `pkg/channel` 加一个共享的按「单位权重」切分的小函数，三个适配器各自用自己的上限
逐段发送；企微从「按 rune 截断」改为「按字节切分逐段发送」。

## Current state

- `pkg/channel/telegram.go:85-98`：

```go
func (t *Telegram) DeliverOutbound(ctx context.Context, o Outbound) error {
	chatID, replyTo := parseTelegramSession(o.SessionID)
	if chatID == "" {
		return fmt.Errorf("telegram session_id invalid")
	}
	payload := map[string]any{
		"chat_id": chatID,
		"text":    strings.TrimSpace(o.Text),
	}
	if replyTo > 0 {
		payload["reply_to_message_id"] = replyTo
	}
	return t.callTelegramAPI(ctx, "sendMessage", payload, nil)
}
```

- `pkg/channel/discord.go:97-121`（节选）：

```go
	url := discordAPIBase + "/channels/" + channelID + "/messages"
	payload := map[string]any{"content": strings.TrimSpace(o.Text)}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	...
	return nil
```

- `pkg/channel/wecom.go:193-198` 与 `:354-362`：

```go
		"text": map[string]string{
			"content": wecomTruncateUTF8(o.Text, 2048),
		},
```

```go
func wecomTruncateUTF8(s string, max int) string {
	if max <= 0 {
		return ""
	}
	rs := []rune(strings.TrimSpace(s))
	if len(rs) <= max {
		return string(rs)
	}
	return string(rs[:max])
}
```

- 发送失败的处理（不改，只为理解影响面）`pkg/gateway/server.go:670-681`：`s.s.Channels.Deliver(...)`
  失败时只 `slog.Error("channel outbound", ...)`。
- 仓库约定：`pkg/channel` 是 Layer 1，`pkg/architecture` 会用「一个生产文件配一个测试文件」的规则
  检查新增文件，所以新增的 `pkg/channel/outbound_text.go` 必须配 `pkg/channel/outbound_text_test.go`。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel` | exit 0 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'Outbound\|Telegram\|Discord\|WeCom' -count=1` | ok |
| 架构守卫 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

（`pkg/channel` 的 `silk_cgo.go` 需要 CGO；本包不依赖 `pkg/pdf`，不需要 `PKG_CONFIG_PATH`。）

## Scope

**In scope**:
- `pkg/channel/outbound_text.go`（新建）
- `pkg/channel/outbound_text_test.go`（新建）
- `pkg/channel/telegram.go`、`pkg/channel/telegram_test.go`
- `pkg/channel/discord.go`、`pkg/channel/discord_test.go`
- `pkg/channel/wecom.go`、`pkg/channel/wecom_test.go`

**Out of scope**:
- `pkg/gateway/server.go` 的 `deliverOutbound` 失败处理（不加回执、不加重试）。
- 其他渠道适配器（whatsapp/signal/mattermost/matrix/feishu/…）：本次只修有明确证据的三个；
  若 Step 4 顺带发现别的适配器同样整段发送，写进报告，不要改。
- `Outbound` 结构（不加新字段）。

## Git workflow

- Worktree: `.worktrees/569-channel-outbound-length-limits`，从 `dev` HEAD 建。
- 每步一个提交；不要 push。

## Steps

### Step 1: 共享切分函数

新建 `pkg/channel/outbound_text.go`：

```go
// splitOutboundText cuts text into chunks that each weigh at most limit, where
// weight reports how much one rune costs in the platform's unit (a Telegram
// UTF-16 code unit, a Discord character, a WeCom byte). It prefers to cut at a
// newline near the end of a chunk so a sentence is not torn in half.
func splitOutboundText(text string, limit int, weight func(rune) int) []string
```

要求：
- `weight == nil` 或 `limit <= 0` 时按 rune 权 1 处理。
- 空串返回 `nil`；每个返回块非空，且「块内每个 rune 的权重之和 <= limit」成立（单个 rune 权重
  超过 limit 时也单独成块，避免死循环）。
- 切点：在区间 [limit*3/4, limit] 内找最后一个换行符；找到就在该换行符之后切（换行符留在前一块），
  否则硬切在 limit 处。

`pkg/channel/outbound_text_test.go` 至少覆盖：短文本原样一块；恰好等于 limit 一块；limit+1 切成两块；
三个权重函数（rune 权 1、UTF-16 权（rune > 0xFFFF 取 2）、UTF-8 字节权 `utf8.RuneLen`）各自的上限成立；
在换行处切分；单 rune 权重超过 limit 时不死循环。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestSplitOutboundText' -count=1` → ok

### Step 2: Telegram 与 Discord 逐段发送

- `pkg/channel/telegram.go`：`DeliverOutbound` 先取 `text := strings.TrimSpace(o.Text)`，用
  `splitOutboundText(text, 4096, func(r rune) int { if r > 0xFFFF { return 2 }; return 1 })` 得到块；
  对每块重建 payload 调 `t.callTelegramAPI(ctx, "sendMessage", payload, nil)`（`reply_to_message_id`
  只放第一块），任一块出错立刻 `return err`。
- `pkg/channel/discord.go`：`DeliverOutbound` 用
  `splitOutboundText(text, 2000, func(rune) int { return 1 })`，把现有 post 逻辑提成闭包逐块 POST，
  任一块非 2xx 立刻返回（错误文本形状保持 `discord send status=%d body=%s`）。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestTelegram\|TestDiscord' -count=1` → ok

### Step 3: 企微按字节切分逐段发送，删掉截断函数

- `pkg/channel/wecom.go`：`DeliverOutbound` 中把 `wecomTruncateUTF8(o.Text, 2048)` 换成
  `splitOutboundText(strings.TrimSpace(o.Text), 2048, func(r rune) int { return utf8.RuneLen(r) })`，
  对每块发一条 `msgtype: text` 消息（沿用现有 payload 字段与取 token 流程），任一块失败 `return err`。
- 删除 `wecomTruncateUTF8`（先 `grep -rn wecomTruncateUTF8 pkg` 确认没有别的调用方；有就一并改坏）。
- 需要 `unicode/utf8` 导入。

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run 'TestWeCom' -count=1` → ok

### Step 4: 全仓复查

**Verify**: `grep -rn 'wecomTruncateUTF8' pkg` → 无输出；
`grep -rn 'func (.*) DeliverOutbound' pkg/channel` → 列出全部适配器，人工确认哪些仍整段发送并写进报告（不要改）。

## Test plan

- `pkg/channel/outbound_text_test.go`（新建，配对的测试文件是架构守卫的要求）：见 Step 1 的用例表。
- `pkg/channel/telegram_test.go`：用现有 httptest 夹具，发 9000 字符文本 → 断言收到 3 次
  `sendMessage`（4096 / 4096 / 剩余），三段拼接后与原文一致。
- `pkg/channel/discord_test.go`：发 4500 字符 → 断言 3 次 POST、每块不超过 2000。
- `pkg/channel/wecom_test.go`：发 900 个汉字 → 断言每次发送的内容不超过 2048 字节且调用次数 >= 3
  （旧实现会按 rune 截断/被拒）。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel` exit 0
- [ ] `go test ./pkg/channel ./pkg/architecture -count=1` 全 ok，新用例 PASS
- [ ] `grep -rn 'wecomTruncateUTF8' pkg` 无输出
- [ ] `git status` 只有 scope 内文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- 三个适配器的 `DeliverOutbound` 形状与上面摘录不一致。
- `pkg/architecture` 的新文件配对规则因为文件名 `outbound_text.go` 报错（例如不允许下划线）：
  改名 `outboundtext.go` + `outboundtext_test.go`，并把错误原文写进报告。
- 发现某平台的上限与上文写的不一致（以平台文档为准），以现有限制为准并在报告里写明依据。
- 需要改 `Outbound` 结构或 `pkg/gateway/server.go` 才能完成。

## Maintenance notes

- 三个上限写在各自适配器里（4096 UTF-16 码元 / 2000 字符 / 2048 字节）；平台调整时只改这一处。
- 切分不保证 markdown 代码块完整：长代码块可能跨消息被切开，这是可接受的取舍。
- 失败时前面的块已发出、后面的没有 —— 没有回执与重试，本计划明确不做。
