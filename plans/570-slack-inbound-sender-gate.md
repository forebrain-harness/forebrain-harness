# Plan 570: Slack 入站按 DM/Group 策略放行发送者并对 event_id 去重

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Apply the
> `BEGIN EDIT` blocks in exact group order using normal file-edit tools (no
> Python needed): first all `group=s1` blocks (6 blocks) then Step 1 Verify;
> then `group=s2` (1 block) then Step 2 red Verify; then `group=s3` (8 blocks)
> then Step 3 and Step 4 Verifies. For every `BEGIN EDIT` block, `Find` MUST
> occur EXACTLY ONCE in `path` (`strings.Count(content, find) == 1`); replace
> that one occurrence with `Replace with` verbatim (both fences' contents,
> excluding the fence lines). The blocks are already `gofmt`-formatted.
> Run every verification command and confirm the expected result before moving
> on. Do NOT commit `s1` or `s2` (`s2` is an intentional red test state); make
> exactly ONE commit in Step 5 after all green gates pass, using the Step 5a
> commit template. If anything in "STOP conditions" occurs, stop and report —
> do not improvise. The advisor maintains `plans/README.md` and this plan file;
> never edit either or anything else under `plans/`.
>
> Record `git rev-parse HEAD` in your assigned worktree before editing anything;
> keep it as your start `BASE` and paste its literal 40 lowercase hex characters
> into Step 5b where instructed. Never push, merge, rebase, run `make ui`, run
> `go clean -cache`, access the network (`go get`, `go mod download`, `curl`,
> web fetches), or use `git add -A` / `git add .`. Run Go test packages SERIALLY
> (one package per `go test` invocation, never parallel package arguments).
> Keep every foreground shell call under 3 minutes. Never edit `.git/` (including
> `.git/info/exclude`).

Drift check（开工第一件事，在 Bootstrap 和任何编辑之前执行下面这个唯一 canonical POSIX `/bin/sh` 块）：

```bash
diff_out=$(git diff 002ae1f2 -- pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go)
test -z "$diff_out" || { echo "drift diff vs 002ae1f2:"; printf '%s\n' "$diff_out"; exit 1; }
status_out=$(git status --porcelain -- pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go)
test -z "$status_out" || { echo "drift status:"; printf '%s\n' "$status_out"; exit 1; }
test "$(grep -cF 'senderAllowed(' pkg/channel/slack.go || true)" = "0" || { echo "senderAllowed already in slack.go" >&2; exit 1; }
test "$(grep -cF 'dedupMu' pkg/channel/slack.go || true)" = "0" || { echo "dedupMu already in slack.go" >&2; exit 1; }
test "$(grep -cF 'c.Slack.DmPolicy' pkg/config/channels.go || true)" = "0" || { echo "Slack.DmPolicy already in channels.go" >&2; exit 1; }
test "$(grep -cF 'ch.Slack.DmPolicy' pkg/channel/channel.go || true)" = "0" || { echo "DmPolicy already wired in channel.go" >&2; exit 1; }
test "$(grep -cE 'TestSlackInbound|postSlackEvent|slackMsgBody' pkg/channel/slack_test.go || true)" = "0" || { echo "new slack tests/helpers already present" >&2; exit 1; }
echo "DRIFT_OK"
```

期望 exit 0、打印 `DRIFT_OK`，且前两个 `git` 命令输出均为空。`002ae1f2` 已含 645（Mattermost/Matrix
发送者门槛），不包含本计划改动；`002ae1f2` 到当前 `dev`（`b46f4aaf`）只合入了 567 的 Windows 启动器改动
（`artifact_open*`、`image_open*`、`deliverableGate*`），串行在前的 567 与 568（`pathguard*`/`files_write*`）
都不触碰本计划 4 个文件。若 Drift 失败且内容锚点与 Current state 不符，STOP（仅行号移动不算内容漂移）。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（fail-closed 默认改变存量 Slack 入站行为，属 owner 明确裁决的安全收紧）
- **Depends on**: none（645 已合入 `002ae1f2`；按 owner 顺序排在 567、568 之后串行执行，文件零交集）
- **Category**: security
- **Planned at**: commit `002ae1f2`, 2026-12-30（原稿 `26983161`；刷新核对 `002ae1f2` 与 `b46f4aaf` 在本计划 4 个文件上 diff 为空、逐字节一致）

## Why this matters

Slack 的 Events API 入站目前只校验工作区 HMAC 签名，不校验**是谁**发的：`pkg/channel/slack.go:137-157`
把所有 `type == "message"` 且不带 `bot_id` 的事件直接 `PublishInbound`，会话键是 `channelID` 或
`channelID + ":" + threadTS`（`slack.go:145-149`）。Slack 的同一个 `handleEvents` webhook 同时接收私聊
（`channel_type: "im"`，频道 ID 以 `D` 开头）和公共/私有频道及多人会话（`channel_type` 为 `"channel"`、
`"group"`、`"mpim"`）：机器人所在频道里任何同事发一句话，就进入**操作者已有的会话**，能读历史、继续指挥它。
在本仓默认预设下 `read_file`/`code_search` 不问即跑，而沙箱允许读整个文件系统（owner 决定，见 plan 229），
构成真实的「旁人 → 读文件 → 把答案发回频道」链路。

同包已有 8 个适配器使用共享 `senderAllowed`（`pkg/channel/inbound_auth.go:16-34`）：telegram/discord/dingtalk
按会话类型拆分 `DmPolicy`/`AllowFrom` 与 `GroupPolicy`/`GroupAllowFrom`；645 刚给 Mattermost/Matrix 加了默认
`"allowlist"` 的 `GroupPolicy`/`GroupAllowFrom`。`senderAllowed` 的真实规则（已逐行核对 `inbound_auth.go:16-34`）：
`strings.TrimSpace(senderID)` 为空**一律返回 false（即使 `policy == "open"`）**；`"open"` 放行任意非空 sender；
`"allowlist"` 做两侧 trim 后的大小写敏感精确匹配（空名单全拒）；空 policy 或未知 policy 走 `default` **全拒**。

**Owner 裁决（Option A，已定稿不可更改）**：Slack 必须同时有 4 个字段 `DmPolicy`/`AllowFrom` 与
`GroupPolicy`/`GroupAllowFrom`（DB JSON/YAML tag 为 `dm_policy`/`allow_from`/`group_policy`/`group_allow_from`），
两个 policy 默认都是 `allowlist`。不能只用 `dm_policy` 管全部消息——那会让运维设 `dm_policy: open`（本意只放私聊）
误把公共频道一起放开。按 `channel_type` 分流：`"im"` 走 DM；`"channel"`/`"group"`/`"mpim"` 走 Group；
`""` 回退按 `strings.HasPrefix(strings.TrimSpace(channelID), "D")` 判 DM/Group；其他非空未知 `channel_type` 拒绝。

另外 Slack 在超时/未收到 2xx 时会重投同一 `event_id`（带 `X-Slack-Retry-Num` 头，envelope 外层 `event_id` 不变），
而 `handleEvents` 不去重，且网关侧 `PublishInbound` 是异步 goroutine（`pkg/gateway/server.go:687` 起 `:691` `go func()`），
网关繁忙响应慢就会让同一句话开两个回合、跑两次工具。本计划按已合入的 `matrix.go:141-162` `acceptEvent` 做
5 分钟窗口的**进程内**去重：能挡住同一存活进程窗口内的重投，**挡不住进程重启后的重投**（内存 map 随进程消失）。

## Current state

以下摘录均在 `002ae1f2`（与 `b46f4aaf` 相同 blob）逐字核对；所有 `BEGIN EDIT` 的 `Find` 直接取自这些原文。

### `pkg/channel/slack.go`

- imports（`:3-18`）：stdlib 单组，已有 `log/slog`、`strings`、`time`，**没有 `sync`**。新增 `"sync"` 必须放在
  `"strconv"`、`"strings"` 之后、`"time"` 之前（字母序 `"strconv" < "strings" < "sync" < "time"`），仍在同一个 stdlib 组。
- 配置、结构体与构造函数（`:20-44`，逐字）：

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

var (
	slackPostMessageURL = "https://slack.com/api/chat.postMessage"
	slackNow            = time.Now
)

func NewSlack(cfg SlackConfig) *Slack {
	return &Slack{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 12 * time.Second},
	}
}
```

- `handleEvents`（`:113-160`）前置顺序：`!s.cfg.Enabled` → 404 `"disabled"`；`io.ReadAll(io.LimitReader(r.Body, 2<<20))`
  出错 → 400 `"bad body"`；`!verifySlackSignature(...)` → 403 `"forbidden"`；`json.Unmarshal` 失败 → 400 `"bad payload"`；
  `envelope["type"] == "url_verification"` → 直接回写 `body` 并 `return`（`:132-136`）。这些**全部保持在 gate 与 dedup 之前不动**。
  其后 `:137-159` 逐字为：

```go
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
	rw.Header().Set("Content-Type", "application/json")
	_, _ = rw.Write([]byte(`{"ok":true}`))
```

Slack 没有 socket-mode 循环，入站只有这一个 HTTP webhook（`Start` `:48-71` 挂载路由）。`grep -rn '&Slack{' pkg/channel`
只有 `slack.go:40`（`NewSlack` 内）一处命中；即便如此，`acceptEvent` 仍在 `dedupMu` 锁内对 `s.seenMsg == nil` 做惰性初始化，
使 `&Slack{}` 字面量也安全。`NewSlack` 在 `s3` 中初始化 `seenMsg` 但**不回填 policy**（与 645 `NewMattermost`/`NewMatrix`
一致；空 policy 由 `senderAllowed` fail-closed 拒绝）。

### `pkg/config/channels.go` 与 `pkg/channel/channel.go`

- `NormalizeChannels`（`channels.go:44-99`）：`TrimSpace` 组在 `:48-74`（`c.Slack.InboundPath` 在 `:50`，
  `c.Telegram.DmPolicy`/`GroupPolicy` 在 `:64-65`）；`setDefault` 组在 `:76-99`（telegram `allowlist` 默认在 `:94-95`）。
- `type Slack struct`（`:392-398`，逐字）：

```go
type Slack struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	InboundPath string `yaml:"inbound_path,omitempty" json:"inbound_path,omitempty"`
	OutboundURL string `yaml:"outbound_url,omitempty" json:"outbound_url,omitempty"`
	BotToken    string `yaml:"bot_token,omitempty" json:"bot_token,omitempty"`
	Secret      string `yaml:"secret,omitempty" json:"secret,omitempty"`
}
```

- **没有环境变量登记表**：`ExpandChannelEnvReferences`（`channels.go:306-311`）调 `expandStringEnvReferences`
  用反射遍历 struct 字段（含 slice 内 string 元素，`pkg/config/load.go:309-336`）自动展开 `${VAR}`。
  `:136-148` 的 `paths` 切片属于 `validateChannelInboundPaths`（`:132`），是「入站 URL 路径不得撞控制面保留路径」
  的校验表，**绝不是 env 表**，严禁往里面加 policy/list 字段。
- 渠道配置存放位置：`channels.go:11-18` 注释与 `marshal_test.go` 明确——`ChannelsSection` 是每个项目的
  state DB JSON，刻意**不在 `forebrain.yaml`** 输出。运维在渠道设置（DB JSON，经界面或 JSON API）里配置这些字段。
- `ChannelKindFields`（`channels.go:258-282`）用反射暴露 struct 所有带 `json` tag 字段，`dm_policy`/`group_policy`
  经 `NormalizeChannels` 有默认值后自动进入 `ChannelKindFields("slack")`，`allow_from`/`group_allow_from` 零值为 `[]any{}`。
- `pkg/channel/channel.go:366-370` 的 slack 分支（逐字；`BuildProjectChannel` 在 `:352`，本身**不调用** `NormalizeChannels`）：

```go
	case "slack":
		return NewSlack(SlackConfig{
			Enabled: ch.Slack.Enabled, InboundPath: ch.Slack.InboundPath,
			OutboundURL: ch.Slack.OutboundURL, BotToken: ch.Slack.BotToken, Secret: ch.Slack.Secret,
		})
```

### 去重先例 `pkg/channel/matrix.go:141-162`（`acceptEvent` 逐字镜像对象）

```go
func (m *Matrix) acceptEvent(eventID string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return true
	}
	now := time.Now()
	cutoff := now.Add(-5 * time.Minute)
	m.dedupMu.Lock()
	defer m.dedupMu.Unlock()
	for k, ts := range m.seenMsg {
		if ts.Before(cutoff) {
			delete(m.seenMsg, k)
		}
	}
	if _, ok := m.seenMsg[eventID]; ok {
		return false
	}
	m.seenMsg[eventID] = now
	return true
}
```

锁内只做 map 遍历/删旧/查重/插入，返回后才在调用方进入 `inboundAllowed` 与 `PublishInbound`——锁绝不跨
`PublishInbound` 或任何网络 I/O 持有，也不与其他锁嵌套。

### 现有测试与真实辅助（`pkg/channel/slack_test.go`）

- 造签名头用 **`signSlackBody(t *testing.T, body, secret string, ts time.Time) map[string]string`**（`:298-308`）；
  `verifySlackSignature`（`slack.go:162`）是**校验器**（返回 bool），不能用来签名。
- 必须配合 **`withSlackNow(t, time.Unix(1000, 0), fn)`**（`:314-321`）冻结 `slackNow`——`verifySlackSignature`
  （`slack.go:176`）检查 `slackNow().Sub(ts) > 5*time.Minute`，不冻结时钟用 `time.Unix(1000, 0)` 必过期回 **403**。
- 捕获 bus 是 **`&slackBus{}`**（`:323-331`），切片字段是 **`bus.events`**（`[]Inbound`，**没有 `bus.inbound` 字段**）；
  `PublishInbound`（`:328-331`）同步 append，`handleEvents` 同步调用它，`len(bus.events)` 立即可读、无需 sleep。
  `slackBus` 非线程安全：测试**一律不加 `t.Parallel()`**，也不要并发调用共享一个 `slackBus`。
- 文件末尾（`:333-337`）是 `slackErrReader`；文件已 import `net/http`、`net/http/httptest`、`strings`、`testing`、`time`，
  第二 import 组已有 `github.com/forebrain-harness/forebrain-harness/pkg/testutil`（`s1` 在其上方加 `appcfg` 到同组，
  不新增 import 组）。`pkg/channel` 非测试代码本就 import `pkg/config`，且 `TestFanOutOnlyShrinks` 只统计非 `_test.go`
  文件（`pkg/architecture/cache_test.go:276`），fan-out 不变。
- 现有 `^TestSlack` 顶层函数恰好 **6** 个：`TestSlackNewIDStartStopAndRegister`、`TestSlackWithoutSecretOmitsInboundRoute`、
  `TestSlackDeliverOutbound`、`TestSlackHandleEvents`、`TestSlackVerifySlackSignature`、`TestSlackHelpers`。
- `TestSlackHandleEvents`（`:168-240`）在 gate 落地时**必须同组（`s3`）更新 3 行夹具**，否则 2 个期望收事件的子测试必红：
  - `:171` `body`：补 `"channel_type":"channel"` 与 `"user":"U1"`；
  - `:177` `threadBody`：补 `"channel_type":"channel"` 与 `"user":"U1"`；
  - `:181` `valid`：补 `DmPolicy: "allowlist", GroupPolicy: "allowlist", AllowFrom: []string{"U1"}, GroupAllowFrom: []string{"U1"}`。
  - 这两个 fixture **故意不带 `event_id`**，顺带持续覆盖「空 `event_id` 不去重」。期望收事件的既有子测试恰好 2 个
    （`:199` `"message"`、`:200` `"thread message"`）。其余子测试不受影响：`"disabled"` 404、`"read error"` 400、
    `"empty secret rejected"`/`"bad signature"` 403、`"bad json"` 400、`"url verification"` 均在 gate 之前返回；
    `"bot ignored"` 被前置 `bot_id` 条件拦掉仍 200/0 events；`"missing bus ignored"` 因保留 `s.bus != nil` 判断仍 200/0 events。
  - `TestSlackWithoutSecretOmitsInboundRoute`（`:68-105`）直接调 `handleEvents` 期望 403，在签名处已拒，不受影响。
  - `pkg/channel/homeassistant_test.go:577-600` 的 `TestBuildProjectChannelsUsesTheProjectsConfiguration` 只检查
    路由挂载与非 nil，不投递入站消息，不受 gate 影响（Step 4a 全包测试会覆盖验证）。

## Commands you will need

每条 `go` 命令都必须自带以下环境（各 Step Verify 的 fenced `bash` 块已逐块自含写好，直接整块复制到 `/bin/sh` 执行即可）：
`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`、私有 worktree 外
`GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)`、scratch `FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)`、
`CGO_ENABLED=1`、`-tags fts5`。Shell 是 POSIX `/bin/sh`：无进程替换、无跨块变量依赖、`mktemp` 模板一律以 `XXXXXX` 结尾。
Go `-run` 用 RE2，alternation 写裸 `|`（绝不写 `\|`），且所有带 `|` 的 `-run` 只放在下方 fenced `bash` 代码块里，
不进 Markdown 表格单元格。所有 `go test` 都重定向到日志文件后立即 `rc=$?` 读取退出码（不套管道），
`grep -c` 计 0 时一律加 `|| true`。`-v` 下 `^--- PASS: ` 只匹配行首无缩进的顶层 PASS（子测试是 `    --- PASS: `）。

| Purpose | Exact command 位置 | Expected on success |
|---|---|---|
| Drift 前置检查 | 顶部 Drift `bash` 块 | exit 0，两个 git 命令无输出，打印 `DRIFT_OK` |
| Worktree Bootstrap | Git workflow 的 Bootstrap `bash` 块 | exit 0，末尾 `test -z "$(git status --porcelain)"` 通过 |
| Step 0 基线 | Step 0 Verify `bash` 块 | `^TestSlack` `-list` 6 个，运行 `rc=0 top_pass=6 top_fail=0 bf=0`，打印 `STEP0_BASELINE_OK` |
| `s1` 配置与字段 | Step 1 Verify `bash` 块 | `gofmt` 空；全包 `./pkg/config` ok；`^TestSlack` `rc=0 top_pass=6 top_fail=0`；打印 `S1_VERIFY_OK` |
| `s2` 修复前行为红 | Step 2 red Verify `bash` 块 | 内层 `go test` `rc=1`，精确 `top_pass=0 top_fail=4 sub_pass=11 bf=0`，正例对照子测试 PASS，末尾断言通过打印 `RED_VERIFY_OK` |
| `s3` 门槛后聚焦绿 | Step 3 Verify `bash` 块 | `^TestSlackInbound` `4/0` 且 `-list` 4 个；`^TestSlack` `10/0` 且 `-list` 10 个；grep 锚点全中；打印 `S3_VERIFY_OK` |
| 全包回归 | Step 4a Verify `bash` 块 | `./pkg/channel`、`./pkg/config` 串行全包各自 exit 0，打印 `STEP4A_PKGS_OK` |
| race/vet/架构 | Step 4b Verify `bash` 块 | `-race` 聚焦 `^TestSlack` ok、两包 `go vet` exit 0、`./pkg/architecture` 全包 ok（含 `TestFanOutOnlyShrinks`），打印 `STEP4B_GATES_OK` |
| 单次提交 | Step 5a commit 模板 `bash` 块 | `check-commit-message.sh` 通过、`git commit -s -F` 成功、signoff/footer 各 1，打印 `COMMIT_TEMPLATE_OK` |
| 提交后 scope | Step 5b scope `bash` 块（先填字面 `BASE`） | exit 0，打印 `SCOPE_AND_COMMITS_OK 1 commits`，`git status --porcelain` 全空 |

## Scope

**In scope**（只允许修改这 4 个文件，最终提交也必须恰好是这 4 个文件）：

- `pkg/channel/slack.go`（`SlackConfig` 4 字段、`Slack` 的 `dedupMu`/`seenMsg`、`NewSlack` 初始化 `seenMsg`、`inboundAllowed`、`acceptEvent`、`handleEvents` 接线、`"sync"` stdlib import）
- `pkg/channel/slack_test.go`（`s1` 加 `appcfg` import 与 3 个测试辅助；`s2` 只加 4 个新顶层测试函数；`s3` 更新 `TestSlackHandleEvents` 的 `body`、`threadBody`、`valid` 3 行）
- `pkg/channel/channel.go`（只改 `BuildProjectChannel` 的 `case "slack":` 分支透传 4 个字段）
- `pkg/config/channels.go`（只改 `type Slack struct` 4 个字段与 `NormalizeChannels` 的 2 行 `TrimSpace`、2 行 `setDefault`）

**Out of scope**（即使看起来相关也绝不修改，也不得因此 STOP）：

- `pkg/config/channels_test.go`——**绝不修改**；靠 `pkg/config` 全包原样跑绿验证兼容。
- `validateChannelInboundPaths`（`channels.go:132-155`）及其 `paths` 切片——那是 URL 路径撞车校验表，不是 env 表；env 展开是 `ExpandChannelEnvReferences` 反射机制，无需登记。
- `forebrain.yaml` / `pkg/config` 的 YAML marshal 行为——渠道配置存在项目 state DB JSON，不在 agent YAML。
- Web 前端（含 `frontend/src/components/project/ChannelEditDialog.vue`），也不运行 `make ui`。已知相邻残余（只写进交付报告，**不修、不 STOP**）：`ChannelKindFields` 反射会自动让表单出现 4 个新键，但 `ChannelEditDialog.vue:82`（`String(props.row.fields[key] ?? '')`）与 `:100`（`fields[key] = typed`）把 `[]string` 名单字段当字符串 draft 存回，导致经该弹窗保存后下次 `ParseChannelsSectionJSON` 报 `cannot unmarshal string into ... []string`（645 已记录的既有缺陷，Telegram/Discord 等 `[]string` 名单同型）。直接写 JSON API/DB JSON 数组配置不受影响。
- 其他未接 `senderAllowed` 的入站适配器（与 645 对齐的清单：`bluebubbles`、`http_bridge`、`ws_bridge`、`whatsapp`、`homeassistant`、`wecom`、`signal`、`email`、`sms`）——只在交付报告里列出，不改代码。
- 会话键格式（`channelID` 或 `channelID:threadTS`）不变；不按 sender 分会话；不引入跨进程/落盘去重存储。
- `plans/` 下任何文件（含 `plans/README.md` 与本计划文件，全部由 advisor 维护）、`.git/`（含 `.git/info/exclude`）、架构 `fanOutBudgets`、`third_party/` 任何 tracked 文件（含 `third_party/silk`）。

## Git workflow

- 你由 dispatch 放进隔离 worktree（计划约定路径 `.worktrees/570-slack-inbound-sender-gate`、分支 `570-slack-inbound-sender-gate`，以 dispatch 实际分配为准）；不要自己创建、重命名或切换 worktree/分支，不要 push、merge、rebase。
- **Bootstrap（在任何 `go test`/`go vet` 前执行一次）**：`.gitignore` 对 `third_party/libtokenizers/`、`third_party/pdfium/` 带尾斜杠，只忽略真实目录；因此必须建真实父目录、只 symlink 内部明确平台子目录（不能 symlink 顶层目录，避免 `git status` 出现 `??`）。`third_party/silk` 是 tracked 目录，**禁止**往里链接。主目录 `libtokenizers` 内可能存在历史遗留自指 symlink，所以只遍历写死的 5 个平台名并用 `[ ! -e ... ]` 守卫。

Bootstrap：

```bash
MAIN="/Users/doudou/workspace/unionj-cloud/forebrain-harness"
mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway/dist
for sub in libtokenizers pdfium; do
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ] && [ ! -L "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
test -d third_party/silk
test -d "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
test -d "third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)"
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -z "$(git status --porcelain)"
```

期望整个块 exit 0（最后一行确认 gitignored 引导产物不污染 `git status`，`git status --porcelain` 完全为空）。

- **提交纪律**：本计划只在 Step 5 做 **1 次提交**（`s1`、`s2`、`s3` 及 Step 4 全部门禁跑绿之前一律不 `git commit`；Step 2 是预期失败的红测态，绝不能把红测提交进分支）。标题用 conventional commit（≤100 字符、冒号后小写、句尾无点），模板标题为 `fix(channel): gate slack inbound senders and dedup events`。
- `Executed-by:` 写**你自己 UI footer 上的 `Model@Effort`**（含 provider、大小写与 effort；本次派发预期显示为 `qoqo/Kimi-K3.2-Flash`、effort `max`，即 `Executed-by: qoqo/Kimi-K3.2-Flash@max`；若你自身可见 UI footer 不同，以自身 UI footer 原值为准替换模板里那一行，但**绝不写内部 model id `kmodel`**）。`scripts/check-commit-message.sh` 不检查 `Signed-off-by`，必须由 `git commit -s` 生成一行精确的 `Signed-off-by: wubin1989 <328454505@qq.com>` 并在提交后核对。

## Steps

### Step 0: 改动前基线检查（Bootstrap 后、应用任何 `s1` 块之前执行）

确认工作树干净（`git status --porcelain` 为空）、顶部 Drift 块已打印 `DRIFT_OK`，然后运行：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
test -z "$(git status --porcelain)" || { echo "worktree not clean before Step 0"; git status --porcelain; exit 1; }
list_out=$(CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -list '^TestSlack' -count=1 2>&1)
list_rc=$?
listed=$(printf '%s\n' "$list_out" | grep -c '^TestSlack' || true)
log=$(mktemp /private/tmp/fb-570-step0.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlack' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log" || true)
fail_n=$(grep -c '^--- FAIL: ' "$log" || true)
bf=$(grep -c 'build failed' "$log" || true)
rm -f "$log"
echo "list_rc=$list_rc listed=$listed rc=$rc top_pass=$pass_n top_fail=$fail_n bf=$bf"
test "$list_rc" = "0" && test "$listed" = "6" && test "$rc" = "0" && test "$pass_n" = "6" && test "$fail_n" = "0" && test "$bf" = "0" &&
echo "STEP0_BASELINE_OK rc=$rc top_pass=$pass_n top_fail=$fail_n"
```

**Verify**：上面整块在 `/bin/sh` 下 exit 0，最后一行输出 `STEP0_BASELINE_OK rc=0 top_pass=6 top_fail=0`。
若不满足，说明基线本身或本机 cgo/pdfium/tokenizer 环境异常，按 STOP 2 报告，不要改代码去追。

### Step 1（group `s1`，6 个 EDIT 块）: 只加配置字段、默认值、`SlackConfig` 字段与测试辅助（不改入站行为）

按顺序应用下面 6 个 `group=s1` 块：

1. `pkg/config/channels.go`：`type Slack struct` 加 4 个字段（`yaml`/`json` tag 均为 snake_case 带 `,omitempty`；`enabled` 保持原样不动）；
   `NormalizeChannels` 加 `c.Slack.DmPolicy`/`c.Slack.GroupPolicy` 的 `strings.TrimSpace` 与两者 `setDefault(..., "allowlist")`。
   **不碰** `validateChannelInboundPaths`。
2. `pkg/channel/slack.go`：`SlackConfig` 加同名同类型的 4 个无 tag 字段。本组不改 `Slack` 结构体、`NewSlack` 或 `handleEvents`。
3. `pkg/channel/slack_test.go`：在第二 import 组加 `appcfg`（`pkg/config`），并在文件末尾加三个测试辅助
   `postSlackEvent` / `slackMsgBody` / `slackPolicySection`。前两个只用基线已有的符号（`NewSlack`、`handleEvents`、`signSlackBody`、
   `withSlackNow`、`slackBus.events`）；`slackPolicySection` 返回 `appcfg.ChannelsSection`（此时 `Slack` 配置 4 字段已由 `s1` 前 1 块加好），
   既让 `appcfg` import 在 `s1` 就有实际引用（Go 不允许未使用 import，即使在 `_test.go` 中），又供 `s2` 的 `BuildProjectChannel`
   子测试直接复用。这样 Step 2 的 `s2` 就可以**只新增 4 个测试函数**而不再碰 import 或 helper。

<!-- BEGIN EDIT id=s1-config-struct path=pkg/config/channels.go group=s1 -->
Find:
```go
type Slack struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	InboundPath string `yaml:"inbound_path,omitempty" json:"inbound_path,omitempty"`
	OutboundURL string `yaml:"outbound_url,omitempty" json:"outbound_url,omitempty"`
	BotToken    string `yaml:"bot_token,omitempty" json:"bot_token,omitempty"`
	Secret      string `yaml:"secret,omitempty" json:"secret,omitempty"`
}
```
Replace with:
```go
type Slack struct {
	Enabled        bool     `yaml:"enabled" json:"enabled"`
	InboundPath    string   `yaml:"inbound_path,omitempty" json:"inbound_path,omitempty"`
	OutboundURL    string   `yaml:"outbound_url,omitempty" json:"outbound_url,omitempty"`
	BotToken       string   `yaml:"bot_token,omitempty" json:"bot_token,omitempty"`
	Secret         string   `yaml:"secret,omitempty" json:"secret,omitempty"`
	DmPolicy       string   `yaml:"dm_policy,omitempty" json:"dm_policy,omitempty"`
	GroupPolicy    string   `yaml:"group_policy,omitempty" json:"group_policy,omitempty"`
	AllowFrom      []string `yaml:"allow_from,omitempty" json:"allow_from,omitempty"`
	GroupAllowFrom []string `yaml:"group_allow_from,omitempty" json:"group_allow_from,omitempty"`
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-config-trim path=pkg/config/channels.go group=s1 -->
Find:
```go
	c.Telegram.DmPolicy = strings.TrimSpace(c.Telegram.DmPolicy)
	c.Telegram.GroupPolicy = strings.TrimSpace(c.Telegram.GroupPolicy)
```
Replace with:
```go
	c.Telegram.DmPolicy = strings.TrimSpace(c.Telegram.DmPolicy)
	c.Telegram.GroupPolicy = strings.TrimSpace(c.Telegram.GroupPolicy)
	c.Slack.DmPolicy = strings.TrimSpace(c.Slack.DmPolicy)
	c.Slack.GroupPolicy = strings.TrimSpace(c.Slack.GroupPolicy)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-config-default path=pkg/config/channels.go group=s1 -->
Find:
```go
	setDefault(&c.Telegram.DmPolicy, "allowlist")
	setDefault(&c.Telegram.GroupPolicy, "allowlist")
```
Replace with:
```go
	setDefault(&c.Telegram.DmPolicy, "allowlist")
	setDefault(&c.Telegram.GroupPolicy, "allowlist")
	setDefault(&c.Slack.DmPolicy, "allowlist")
	setDefault(&c.Slack.GroupPolicy, "allowlist")
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-slackconfig-fields path=pkg/channel/slack.go group=s1 -->
Find:
```go
type SlackConfig struct {
	Enabled     bool
	InboundPath string
	OutboundURL string
	BotToken    string
	Secret      string
}
```
Replace with:
```go
type SlackConfig struct {
	Enabled        bool
	InboundPath    string
	OutboundURL    string
	BotToken       string
	Secret         string
	DmPolicy       string
	GroupPolicy    string
	AllowFrom      []string
	GroupAllowFrom []string
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-test-imports path=pkg/channel/slack_test.go group=s1 -->
Find:
```go
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)
```
Replace with:
```go
	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/testutil"
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-test-helpers path=pkg/channel/slack_test.go group=s1 -->
Find:
```go
type slackErrReader struct{}

func (slackErrReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}
```
Replace with:
```go
type slackErrReader struct{}

func (slackErrReader) Read([]byte) (int, error) {
	return 0, errors.New("read failed")
}

func postSlackEvent(t *testing.T, s *Slack, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/slack", strings.NewReader(body))
	for k, v := range signSlackBody(t, body, "secret", time.Unix(1000, 0)) {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	withSlackNow(t, time.Unix(1000, 0), func() {
		s.handleEvents(rr, req)
	})
	return rr
}

func slackMsgBody(eventID, channel, channelType, user, extra string) string {
	ev := `{"type":"message","channel":"` + channel + `","text":"hi","ts":"111.1"`
	if channelType != "" {
		ev += `,"channel_type":"` + channelType + `"`
	}
	if user != "" {
		ev += `,"user":"` + user + `"`
	}
	if extra != "" {
		ev += extra
	}
	env := `{"event":` + ev + `}`
	if eventID != "" {
		env += `,"event_id":"` + eventID + `"`
	}
	return env + `}`
}

func slackPolicySection() appcfg.ChannelsSection {
	return appcfg.ChannelsSection{Slack: appcfg.Slack{
		Enabled: true, Secret: "secret",
		DmPolicy: "open", GroupPolicy: "allowlist",
		AllowFrom: []string{"U9"}, GroupAllowFrom: []string{"U2"},
	}}
}
```
<!-- END EDIT -->

**Verify（`s1` 后必须全绿、行为未变；串行分包运行）**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
unfmt=$(gofmt -l pkg/channel/slack.go pkg/channel/slack_test.go pkg/config/channels.go)
test -z "$unfmt" || { echo "gofmt needed:"; printf '%s\n' "$unfmt"; exit 1; }
log_cfg=$(mktemp /private/tmp/fb-570-s1cfg.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1 > "$log_cfg" 2>&1
rc_cfg=$?
bf_cfg=$(grep -c 'build failed' "$log_cfg" || true)
log_sl=$(mktemp /private/tmp/fb-570-s1sl.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlack' -count=1 -v > "$log_sl" 2>&1
rc_sl=$?
pass_sl=$(grep -c '^--- PASS: ' "$log_sl" || true)
fail_sl=$(grep -c '^--- FAIL: ' "$log_sl" || true)
if [ "$rc_cfg" != "0" ] || [ "$bf_cfg" != "0" ] || [ "$rc_sl" != "0" ] || [ "$pass_sl" != "6" ] || [ "$fail_sl" != "0" ]; then
  echo "s1 verify failed: rc_cfg=$rc_cfg rc_sl=$rc_sl pass_sl=$pass_sl fail_sl=$fail_sl" >&2
  tail -40 "$log_cfg" >&2
  tail -60 "$log_sl" >&2
  rm -f "$log_cfg" "$log_sl"
  exit 1
fi
rm -f "$log_cfg" "$log_sl"
echo "S1_VERIFY_OK cfg_rc=$rc_cfg slack_rc=$rc_sl top_pass=$pass_sl top_fail=$fail_sl"
```

期望 exit 0、打印 `S1_VERIFY_OK cfg_rc=0 slack_rc=0 top_pass=6 top_fail=0`（全量 `pkg/config` 含
`TestNormalizeChannelsSenderPolicyDefaults`、`TestChannelsSectionInboundAuthFieldsRoundTrip`、
`TestChannelKindFieldsCarryInboundAuthFields` 原样全绿）。**本步不要 `git commit`**，直接进 Step 2。

### Step 2（group `s2`，1 个 EDIT 块）: 只新增 4 个顶层测试函数并在未改 gate 前拿精确行为红

应用下面唯一一个 `group=s2` 块（只在 `slack_test.go` 末尾追加 4 个 `TestSlackInbound...` 顶层函数，
不新增/修改任何生产代码、不新增 import、不加 `t.Parallel()`）。

<!-- BEGIN EDIT id=s2-four-new-tests path=pkg/channel/slack_test.go group=s2 -->
Find:
```go
	if eventID != "" {
		env += `,"event_id":"` + eventID + `"`
	}
	return env + `}`
}
```
Replace with:
```go
	if eventID != "" {
		env += `,"event_id":"` + eventID + `"`
	}
	return env + `}`
}

func TestSlackInboundPolicyAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  SlackConfig
		body string
		want int
	}{
		{
			name: "listed group sender admitted",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", GroupPolicy: "allowlist", GroupAllowFrom: []string{"U1"}},
			body: slackMsgBody("EvA1", "C1", "channel", "U1", ""), want: 1,
		},
		{
			name: "listed dm sender admitted",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", DmPolicy: "allowlist", AllowFrom: []string{"U1"}},
			body: slackMsgBody("EvA2", "D1", "im", "U1", ""), want: 1,
		},
		{
			name: "unlisted group sender refused with 200",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", GroupPolicy: "allowlist", GroupAllowFrom: []string{"U1"}},
			body: slackMsgBody("EvA3", "C1", "channel", "U2", ""), want: 0,
		},
		{
			name: "unlisted dm sender refused with 200",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", DmPolicy: "allowlist", AllowFrom: []string{"U1"}},
			body: slackMsgBody("EvA4", "D1", "im", "U2", ""), want: 0,
		},
		{
			name: "empty allowlist refuses everyone",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", DmPolicy: "allowlist", GroupPolicy: "allowlist"},
			body: slackMsgBody("EvA5", "C1", "channel", "U1", ""), want: 0,
		},
		{
			name: "empty policy refuses even with allowlist",
			cfg:  SlackConfig{Enabled: true, Secret: "secret", GroupAllowFrom: []string{"U1"}},
			body: slackMsgBody("EvA6", "C1", "channel", "U1", ""), want: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := &slackBus{}
			s := NewSlack(tc.cfg)
			s.bus = bus
			rr := postSlackEvent(t, s, tc.body)
			if rr.Code != http.StatusOK || rr.Body.String() != `{"ok":true}` || len(bus.events) != tc.want {
				t.Fatalf("code=%d body=%q events=%d, want 200 {\"ok\":true} events=%d", rr.Code, rr.Body.String(), len(bus.events), tc.want)
			}
		})
	}

	t.Run("normalize defaults and slack fields", func(t *testing.T) {
		var sec appcfg.ChannelsSection
		appcfg.NormalizeChannels(&sec)
		if sec.Slack.DmPolicy != "allowlist" || sec.Slack.GroupPolicy != "allowlist" {
			t.Fatalf("default slack policies=%q/%q, want allowlist/allowlist", sec.Slack.DmPolicy, sec.Slack.GroupPolicy)
		}
		explicit := appcfg.ChannelsSection{Slack: appcfg.Slack{DmPolicy: " open ", GroupPolicy: " allowlist "}}
		appcfg.NormalizeChannels(&explicit)
		if explicit.Slack.DmPolicy != "open" || explicit.Slack.GroupPolicy != "allowlist" {
			t.Fatalf("trimmed explicit slack policies=%q/%q", explicit.Slack.DmPolicy, explicit.Slack.GroupPolicy)
		}
		fields := appcfg.ChannelKindFields("slack")
		for _, key := range []string{"dm_policy", "group_policy", "allow_from", "group_allow_from"} {
			if _, ok := fields[key]; !ok {
				t.Fatalf("ChannelKindFields(slack) missing %q: %#v", key, fields)
			}
		}
		t.Setenv("FOREBRAIN_TEST_570_SLACK_GROUP_POLICY", "allowlist")
		parsed, err := appcfg.ParseChannelsSectionJSON(`{"slack":{"enabled":true,"group_policy":"${FOREBRAIN_TEST_570_SLACK_GROUP_POLICY}","allow_from":["U1"],"group_allow_from":["U2"]}}`)
		if err != nil {
			t.Fatalf("parse slack json: %v", err)
		}
		if parsed.Slack.DmPolicy != "allowlist" || parsed.Slack.GroupPolicy != "allowlist" ||
			len(parsed.Slack.AllowFrom) != 1 || parsed.Slack.AllowFrom[0] != "U1" ||
			len(parsed.Slack.GroupAllowFrom) != 1 || parsed.Slack.GroupAllowFrom[0] != "U2" {
			t.Fatalf("parsed slack config=%+v", parsed.Slack)
		}
	})
}

func TestSlackInboundPolicyOpenAndEmptySender(t *testing.T) {
	t.Run("open admits identified senders", func(t *testing.T) {
		bus := &slackBus{}
		s := NewSlack(SlackConfig{Enabled: true, Secret: "secret", DmPolicy: "open", GroupPolicy: "open"})
		s.bus = bus
		for _, body := range []string{
			slackMsgBody("EvOpen1", "C1", "channel", "U2", ""),
			slackMsgBody("EvOpen2", "D1", "im", "U9", ""),
		} {
			if rr := postSlackEvent(t, s, body); rr.Code != http.StatusOK || rr.Body.String() != `{"ok":true}` {
				t.Fatalf("open ack code=%d body=%q", rr.Code, rr.Body.String())
			}
		}
		if len(bus.events) != 2 {
			t.Fatalf("open published %d events, want 2", len(bus.events))
		}
	})

	t.Run("empty or whitespace sender refused under open", func(t *testing.T) {
		bus := &slackBus{}
		s := NewSlack(SlackConfig{Enabled: true, Secret: "secret", DmPolicy: "open", GroupPolicy: "open"})
		s.bus = bus
		for _, body := range []string{
			slackMsgBody("EvOpen3", "C1", "channel", "", ""),
			slackMsgBody("EvOpen4", "D1", "im", "   ", ""),
		} {
			if rr := postSlackEvent(t, s, body); rr.Code != http.StatusOK || rr.Body.String() != `{"ok":true}` {
				t.Fatalf("empty sender ack code=%d body=%q", rr.Code, rr.Body.String())
			}
		}
		if len(bus.events) != 0 {
			t.Fatalf("empty sender published %d events, want 0: %+v", len(bus.events), bus.events)
		}
	})
}

func TestSlackInboundDedup(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bodies []string
		want   int
	}{
		{
			name: "same event_id twice publishes once",
			bodies: []string{
				slackMsgBody("EvDup", "C1", "channel", "U1", ""),
				slackMsgBody("EvDup", "C1", "channel", "U1", ""),
			},
			want: 1,
		},
		{
			name: "empty event_id not deduplicated",
			bodies: []string{
				slackMsgBody("", "C1", "channel", "U1", ""),
				slackMsgBody("", "C1", "channel", "U1", ""),
			},
			want: 2,
		},
		{
			name: "distinct event_ids both publish",
			bodies: []string{
				slackMsgBody("EvDedupA", "C1", "channel", "U1", ""),
				slackMsgBody("EvDedupB", "C1", "channel", "U1", ""),
			},
			want: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := &slackBus{}
			s := NewSlack(SlackConfig{
				Enabled: true, Secret: "secret",
				GroupPolicy: "allowlist", GroupAllowFrom: []string{"U1"},
			})
			s.bus = bus
			for _, body := range tc.bodies {
				rr := postSlackEvent(t, s, body)
				if rr.Code != http.StatusOK || rr.Body.String() != `{"ok":true}` {
					t.Fatalf("dedup ack code=%d body=%q, want 200 {\"ok\":true}", rr.Code, rr.Body.String())
				}
			}
			if len(bus.events) != tc.want {
				t.Fatalf("published %d events, want %d: %+v", len(bus.events), tc.want, bus.events)
			}
		})
	}
}

func TestSlackInboundPolicyScopeAndSubtypes(t *testing.T) {
	base := SlackConfig{
		Enabled: true, Secret: "secret",
		DmPolicy: "open", GroupPolicy: "allowlist",
		GroupAllowFrom: []string{"U2"},
	}
	for _, tc := range []struct {
		name string
		mut  func(*SlackConfig)
		body string
		want int
	}{
		{
			name: "dm_policy open does not open public channel",
			body: slackMsgBody("EvS1", "C1", "channel", "U1", ""), want: 0,
		},
		{
			name: "dm_policy open admits im channel_type",
			body: slackMsgBody("EvS2", "D1", "im", "U1", ""), want: 1,
		},
		{
			name: "empty channel_type D-prefix uses dm policy",
			body: slackMsgBody("EvS3", "D123", "", "U1", ""), want: 1,
		},
		{
			name: "empty channel_type non-D uses group policy",
			body: slackMsgBody("EvS4", "C123", "", "U1", ""), want: 0,
		},
		{
			name: "group channel_type uses group allowlist",
			body: slackMsgBody("EvS5", "G1", "group", "U2", ""), want: 1,
		},
		{
			name: "mpim channel_type uses group allowlist",
			body: slackMsgBody("EvS6", "G2", "mpim", "U1", ""), want: 0,
		},
		{
			name: "group_policy open admits channel sender",
			mut:  func(c *SlackConfig) { c.GroupPolicy = "open" },
			body: slackMsgBody("EvS7", "C1", "channel", "U1", ""), want: 1,
		},
		{
			name: "unknown channel_type weird refused under open",
			mut:  func(c *SlackConfig) { c.GroupPolicy = "open" },
			body: slackMsgBody("EvS8", "C1", "weird", "U1", ""), want: 0,
		},
		{
			name: "subtype channel_join skipped for allowed user",
			mut:  func(c *SlackConfig) { c.GroupPolicy = "open" },
			body: slackMsgBody("EvS9", "C1", "channel", "U1", `,"subtype":"channel_join"`), want: 0,
		},
		{
			name: "subtype file_share skipped",
			mut:  func(c *SlackConfig) { c.GroupPolicy = "open" },
			body: slackMsgBody("EvS10", "C1", "channel", "U1", `,"subtype":"file_share"`), want: 0,
		},
		{
			name: "bot_id still skipped",
			mut:  func(c *SlackConfig) { c.GroupPolicy = "open" },
			body: slackMsgBody("EvS11", "C1", "channel", "U1", `,"bot_id":"B1"`), want: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			if tc.mut != nil {
				tc.mut(&cfg)
			}
			bus := &slackBus{}
			s := NewSlack(cfg)
			s.bus = bus
			rr := postSlackEvent(t, s, tc.body)
			if rr.Code != http.StatusOK || rr.Body.String() != `{"ok":true}` || len(bus.events) != tc.want {
				t.Fatalf("code=%d body=%q events=%d, want 200 {\"ok\":true} events=%d", rr.Code, rr.Body.String(), len(bus.events), tc.want)
			}
		})
	}

	t.Run("build project channel wires slack policies", func(t *testing.T) {
		sec := slackPolicySection()
		handler := BuildProjectChannel("slack", sec, t.TempDir())
		built, ok := handler.(*Slack)
		if !ok || built == nil {
			t.Fatalf("BuildProjectChannel(slack) returned %T, want *Slack", handler)
		}
		if built.cfg.DmPolicy != "open" || built.cfg.GroupPolicy != "allowlist" ||
			len(built.cfg.AllowFrom) != 1 || built.cfg.AllowFrom[0] != "U9" ||
			len(built.cfg.GroupAllowFrom) != 1 || built.cfg.GroupAllowFrom[0] != "U2" {
			t.Fatalf("built SlackConfig policies/lists not wired: %+v", built.cfg)
		}
	})
}
```
<!-- END EDIT -->

**为什么此刻是确定性的行为红而不是编译红/签名假红**：
- 4 个新测试只用 `s1` 已定义的 `SlackConfig` 4 字段、基线已有的 `BuildProjectChannel`/`NewSlack`/`handleEvents`
  与 HTTP 驱动断言（`rr.Code`、`rr.Body.String()`、`bus.events`），不调用尚未存在的 `acceptEvent`/`inboundAllowed`，所以**编译通过**。
- `postSlackEvent` 用 `signSlackBody` + `withSlackNow(time.Unix(1000, 0))` 签名并冻结时钟，`Secret: "secret"`，
  请求全部通过签名校验返回 200（不会出现全 403 假红）。
- 修复前 `handleEvents` 不做 sender gate、不做 dedup、不看 subtype/channel_type、不透传 `channel.go` 的 4 字段，因此：
  - 4 个顶层函数各自都含至少一个拒收/去重/接线失败子测试 → 顶层全部 FAIL（`top_fail=4`），顶层 PASS 为 **0**（`top_pass=0`），`go test` 退出码 **`rc=1`**。
  - 24 个子测试中恰有 **11** 个正例/既有行为对照子测试 PASS（`sub_pass=11`）：allowlist 命中放行（2 个）、`NormalizeChannels`/`ChannelKindFields`/DB JSON env 默认值与反射展开（1 个，s1 已落地）、
    `open` 放行有 sender 者（1 个）、空 `event_id` 两次都放行与不同 `event_id` 放行（2 个）、`im` 的 `dm_policy: open` 放行（1 个）、
    `D` 前缀空 `channel_type` 放行（1 个）、`group` 名单内放行（1 个）、`group_policy: open` 放行（1 个）、`bot_id` 仍跳过（1 个）。
  - 去红子测试失败断言包含 `published 2 events, want 1`（2 次相同 `event_id` 投递修复前发布 2 条而非期望 1 条）。

**Red Verify（在 `s2` 之后、`s3` 之前原样执行）**：注意 `go test` 自身必须 `rc=1`；下面代码块末尾的 `test` 断言在精确匹配该红态时通过并使整块 **exit 0**、打印 `RED_VERIFY_OK ...`：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
test -z "$(gofmt -l pkg/channel/slack_test.go)" || { echo "s2 gofmt not clean" >&2; exit 1; }
log=$(mktemp /private/tmp/fb-570-red.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlackInbound' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log" || true)
fail_n=$(grep -c '^--- FAIL: ' "$log" || true)
sub_pass=$(grep -c '^    --- PASS: ' "$log" || true)
bf=$(grep -cE 'build failed|undefined:|unknown field|syntax error|no tests to run' "$log" || true)
dedup_red=$(grep -c 'published 2 events, want 1' "$log" || true)
pos_allow=$(grep -cE '^    --- PASS: TestSlackInboundPolicyAllowlist/listed_group_sender_admitted \(' "$log" || true)
pos_open=$(grep -cE '^    --- PASS: TestSlackInboundPolicyOpenAndEmptySender/open_admits_identified_senders \(' "$log" || true)
pos_dedup=$(grep -cE '^    --- PASS: TestSlackInboundDedup/distinct_event_ids_both_publish \(' "$log" || true)
pos_dm=$(grep -cE '^    --- PASS: TestSlackInboundPolicyScopeAndSubtypes/dm_policy_open_admits_im_channel_type \(' "$log" || true)
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n sub_pass=$sub_pass bf=$bf dedup_red=$dedup_red pos=$pos_allow,$pos_open,$pos_dedup,$pos_dm"
if [ "$rc" != "1" ] || [ "$pass_n" != "0" ] || [ "$fail_n" != "4" ] || [ "$sub_pass" != "11" ] || [ "$bf" != "0" ] ||
   [ "$pos_allow" != "1" ] || [ "$pos_open" != "1" ] || [ "$pos_dedup" != "1" ] || [ "$pos_dm" != "1" ] || [ "$dedup_red" -lt 1 ]; then
  echo "unexpected red shape; full test log follows:" >&2
  cat "$log" >&2
  rm -f "$log"
  exit 1
fi
grep -E '^--- FAIL: |published 2 events, want 1' "$log"
rm -f "$log"
echo "RED_VERIFY_OK rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0"
```

期望整块 **exit 0**，汇总行为 `rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0 dedup_red=1 pos=1,1,1,1`（`dedup_red` 为 `>=1` 的整数即可），末行 `RED_VERIFY_OK rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0`。注意 `go test -v` 的 PASS 行尾带 ` (0.00s)` 耗时，所以 `pos_*` 用测试名后的空格加 `(` 匹配而不锚 `$`。
若 `rc` 或计数不符、出现编译错误、或任一 `pos_*` 为 0（说明签名/链路出问题或测试没跑起来），STOP（STOP 3），
**不要修改测试期望去凑数字，不要提交，也不要跳过这一步直接改生产代码**。

### Step 3（group `s3`，8 个 EDIT 块）: 落地 sender gate、event_id 去重、`channel.go` 透传与同组既有夹具更新

按顺序应用下面 8 个 `group=s3` 块。要点（均已在块内给出完整可编译代码，照抄即可）：

- `slack.go` stdlib 组加 `"sync"`（在 `"strings"` 之后、`"time"` 之前）；`Slack` 加 `dedupMu sync.Mutex` 与 `seenMsg map[string]time.Time`。
- `NewSlack` 初始化 `seenMsg: map[string]time.Time{}`，但**不回填 policy**（空 policy 交给 `senderAllowed` fail-closed）。
- `inboundAllowed(channelType, channelID, sender string) bool`：先 trim `channelType`；`"im"` 选 `(s.cfg.DmPolicy, s.cfg.AllowFrom)`；
  `"channel"`/`"group"`/`"mpim"` 选 `(s.cfg.GroupPolicy, s.cfg.GroupAllowFrom)`；`""` 按 `strings.HasPrefix(strings.TrimSpace(channelID), "D")`
  选 DM 或 Group；未知非空 `default: return false`；最后**唯一一次** `return senderAllowed(policy, sender, allow)`。
- `acceptEvent(eventID string) bool` 镜像 `matrix.go:141-162`：trim 后空 id 直接 `true`；5 分钟窗口（`cutoff := now.Add(-5 * time.Minute)`）；
  `dedupMu.Lock()` + `defer Unlock()` 内先对 `s.seenMsg == nil` 惰性初始化（`&Slack{}` 也安全），再删过期键、查重返回 false、未见过则记录 `now` 返回 true。
  锁不嵌套、不跨 `PublishInbound` 或网络 I/O 持有。
- `handleEvents` 中 `url_verification`、签名、JSON、enabled 分支均不动；只把 `event` 段外层条件收紧为
  `type == "message"` 且 `!bot_id` 且 `strings.TrimSpace(slackString(event["subtype"])) == ""`（`subtype` 非空如 `channel_join`、
  `file_share` 直接略过），内部先检查 `channelID != "" && text != ""` 再 `s.acceptEvent(eventID)` 再 `s.inboundAllowed(...)`；
  被策略拒绝时打一条固定文案 `slog.Warn("slack inbound from a sender the allowlist refuses", "user", sender, "channel", channelID)`；
  放行且 `s.bus != nil` 才按原 `sessionID` 逻辑 `PublishInbound`。所有拒绝/重复/跳过路径都不提前写错误码，统一落到函数末尾原有的
  `rw.Header().Set("Content-Type", "application/json")` 与 `{"ok":true}`（HTTP 200），避免 Slack 重投风暴。
- `channel.go` slack 分支透传 4 个新字段；`slack_test.go` **同组**更新 `TestSlackHandleEvents` 的 `body`、`threadBody`、`valid` 3 行，
  保证 `^TestSlack` 在 gate 接入后立即保持全绿。

<!-- BEGIN EDIT id=s3-slack-imports path=pkg/channel/slack.go group=s3 -->
Find:
```go
	"strconv"
	"strings"
	"time"
)
```
Replace with:
```go
	"strconv"
	"strings"
	"sync"
	"time"
)
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-slack-struct path=pkg/channel/slack.go group=s3 -->
Find:
```go
type Slack struct {
	cfg        SlackConfig
	bus        Bus
	httpClient *http.Client
}
```
Replace with:
```go
type Slack struct {
	cfg        SlackConfig
	bus        Bus
	httpClient *http.Client
	dedupMu    sync.Mutex
	seenMsg    map[string]time.Time
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-new-slack-and-methods path=pkg/channel/slack.go group=s3 -->
Find:
```go
func NewSlack(cfg SlackConfig) *Slack {
	return &Slack{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 12 * time.Second},
	}
}
```
Replace with:
```go
func NewSlack(cfg SlackConfig) *Slack {
	return &Slack{
		cfg:        cfg,
		httpClient: &http.Client{Timeout: 12 * time.Second},
		seenMsg:    map[string]time.Time{},
	}
}

// inboundAllowed splits Slack channel_type into DM (dm_policy/allow_from) and
// multi-member group/channel contexts (group_policy/group_allow_from). A missing
// channel_type falls back to Slack's D-prefix DM channel id; unknown non-empty
// types refuse. Policy checks delegate once to the shared allow helper.
func (s *Slack) inboundAllowed(channelType, channelID, sender string) bool {
	policy := ""
	var allow []string
	switch strings.TrimSpace(channelType) {
	case "im":
		policy, allow = s.cfg.DmPolicy, s.cfg.AllowFrom
	case "channel", "group", "mpim":
		policy, allow = s.cfg.GroupPolicy, s.cfg.GroupAllowFrom
	case "":
		if strings.HasPrefix(strings.TrimSpace(channelID), "D") {
			policy, allow = s.cfg.DmPolicy, s.cfg.AllowFrom
		} else {
			policy, allow = s.cfg.GroupPolicy, s.cfg.GroupAllowFrom
		}
	default:
		return false
	}
	return senderAllowed(policy, sender, allow)
}

func (s *Slack) acceptEvent(eventID string) bool {
	eventID = strings.TrimSpace(eventID)
	if eventID == "" {
		return true
	}
	now := time.Now()
	cutoff := now.Add(-5 * time.Minute)
	s.dedupMu.Lock()
	defer s.dedupMu.Unlock()
	if s.seenMsg == nil {
		s.seenMsg = map[string]time.Time{}
	}
	for k, ts := range s.seenMsg {
		if ts.Before(cutoff) {
			delete(s.seenMsg, k)
		}
	}
	if _, ok := s.seenMsg[eventID]; ok {
		return false
	}
	s.seenMsg[eventID] = now
	return true
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-handle-events-gate path=pkg/channel/slack.go group=s3 -->
Find:
```go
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
Replace with:
```go
	event, _ := envelope["event"].(map[string]any)
	if event != nil && strings.TrimSpace(slackString(event["type"])) == "message" &&
		!slackBool(event["bot_id"] != nil) && strings.TrimSpace(slackString(event["subtype"])) == "" {
		channelID := strings.TrimSpace(slackString(event["channel"]))
		text := strings.TrimSpace(slackString(event["text"]))
		threadTS := strings.TrimSpace(slackString(event["thread_ts"]))
		if threadTS == "" {
			threadTS = strings.TrimSpace(slackString(event["ts"]))
		}
		eventID := strings.TrimSpace(slackString(envelope["event_id"]))
		sender := strings.TrimSpace(slackString(event["user"]))
		if channelID != "" && text != "" && s.acceptEvent(eventID) {
			if !s.inboundAllowed(slackString(event["channel_type"]), channelID, sender) {
				slog.Warn("slack inbound from a sender the allowlist refuses", "user", sender, "channel", channelID)
			} else if s.bus != nil {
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
	}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-channel-wiring path=pkg/channel/channel.go group=s3 -->
Find:
```go
	case "slack":
		return NewSlack(SlackConfig{
			Enabled: ch.Slack.Enabled, InboundPath: ch.Slack.InboundPath,
			OutboundURL: ch.Slack.OutboundURL, BotToken: ch.Slack.BotToken, Secret: ch.Slack.Secret,
		})
```
Replace with:
```go
	case "slack":
		return NewSlack(SlackConfig{
			Enabled: ch.Slack.Enabled, InboundPath: ch.Slack.InboundPath,
			OutboundURL: ch.Slack.OutboundURL, BotToken: ch.Slack.BotToken, Secret: ch.Slack.Secret,
			DmPolicy: ch.Slack.DmPolicy, GroupPolicy: ch.Slack.GroupPolicy,
			AllowFrom: ch.Slack.AllowFrom, GroupAllowFrom: ch.Slack.GroupAllowFrom,
		})
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-existing-body path=pkg/channel/slack_test.go group=s3 -->
Find:
```go
	body := `{"event":{"type":"message","channel":"C1","text":" hi ","ts":"111.1"}}`
```
Replace with:
```go
	body := `{"event":{"type":"message","channel":"C1","channel_type":"channel","text":" hi ","ts":"111.1","user":"U1"}}`
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-existing-thread-body path=pkg/channel/slack_test.go group=s3 -->
Find:
```go
	threadBody := `{"event":{"type":"message","channel":"C1","text":"hi","thread_ts":"222.2"}}`
```
Replace with:
```go
	threadBody := `{"event":{"type":"message","channel":"C1","channel_type":"channel","text":"hi","thread_ts":"222.2","user":"U1"}}`
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-existing-valid-cfg path=pkg/channel/slack_test.go group=s3 -->
Find:
```go
	valid := SlackConfig{Enabled: true, Secret: secret}
```
Replace with:
```go
	valid := SlackConfig{Enabled: true, Secret: secret, DmPolicy: "allowlist", GroupPolicy: "allowlist", AllowFrom: []string{"U1"}, GroupAllowFrom: []string{"U1"}}
```
<!-- END EDIT -->

**Verify（`s3` 后聚焦测试、`-list` 计数与源码锚点必须全绿；仍不要提交）**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
unfmt=$(gofmt -l pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go)
test -z "$unfmt" || { echo "gofmt not clean: $unfmt" >&2; exit 1; }
test "$(grep -cF 'senderAllowed(' pkg/channel/slack.go || true)" = "1" || { echo "senderAllowed count != 1" >&2; exit 1; }
test "$(grep -cF 's.acceptEvent(' pkg/channel/slack.go || true)" = "1" || { echo "s.acceptEvent count != 1" >&2; exit 1; }
test "$(grep -cF 'func (s *Slack) inboundAllowed(' pkg/channel/slack.go || true)" = "1" || { echo "inboundAllowed def != 1" >&2; exit 1; }
test "$(grep -cF 'func (s *Slack) acceptEvent(' pkg/channel/slack.go || true)" = "1" || { echo "acceptEvent def != 1" >&2; exit 1; }
test "$(grep -cF 'slack inbound from a sender the allowlist refuses' pkg/channel/slack.go || true)" = "1" || { echo "warn message count != 1" >&2; exit 1; }
test "$(grep -cF 'DmPolicy: ch.Slack.DmPolicy' pkg/channel/channel.go || true)" = "1" || { echo "DmPolicy wiring != 1" >&2; exit 1; }
test "$(grep -cF 'GroupPolicy: ch.Slack.GroupPolicy' pkg/channel/channel.go || true)" = "1" || { echo "GroupPolicy wiring != 1" >&2; exit 1; }
test "$(grep -cF 'AllowFrom: ch.Slack.AllowFrom' pkg/channel/channel.go || true)" = "1" || { echo "AllowFrom wiring != 1" >&2; exit 1; }
test "$(grep -cF 'GroupAllowFrom: ch.Slack.GroupAllowFrom' pkg/channel/channel.go || true)" = "1" || { echo "GroupAllowFrom wiring != 1" >&2; exit 1; }
list_new=$(CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -list '^TestSlackInbound' -count=1 2>&1)
lrc_new=$?
ln_new=$(printf '%s\n' "$list_new" | grep -c '^TestSlackInbound' || true)
list_all=$(CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -list '^TestSlack' -count=1 2>&1)
lrc_all=$?
ln_all=$(printf '%s\n' "$list_all" | grep -c '^TestSlack' || true)
log_new=$(mktemp /private/tmp/fb-570-s3new.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlackInbound' -count=1 -v > "$log_new" 2>&1
rc_new=$?
p_new=$(grep -c '^--- PASS: ' "$log_new" || true)
f_new=$(grep -c '^--- FAIL: ' "$log_new" || true)
log_all=$(mktemp /private/tmp/fb-570-s3all.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlack' -count=1 -v > "$log_all" 2>&1
rc_all=$?
p_all=$(grep -c '^--- PASS: ' "$log_all" || true)
f_all=$(grep -c '^--- FAIL: ' "$log_all" || true)
echo "list_new_rc=$lrc_new listed_new=$ln_new list_all_rc=$lrc_all listed_all=$ln_all new=($rc_new,$p_new,$f_new) all=($rc_all,$p_all,$f_all)"
if [ "$lrc_new" != "0" ] || [ "$ln_new" != "4" ] || [ "$lrc_all" != "0" ] || [ "$ln_all" != "10" ] ||
   [ "$rc_new" != "0" ] || [ "$p_new" != "4" ] || [ "$f_new" != "0" ] ||
   [ "$rc_all" != "0" ] || [ "$p_all" != "10" ] || [ "$f_all" != "0" ]; then
  echo "s3 verify failed; new log:" >&2
  cat "$log_new" >&2
  echo "all log:" >&2
  cat "$log_all" >&2
  rm -f "$log_new" "$log_all"
  exit 1
fi
rm -f "$log_new" "$log_all"
echo "S3_VERIFY_OK new_pass=4 new_fail=0 slack_pass=10 slack_fail=0"
```

期望 exit 0、打印 `S3_VERIFY_OK new_pass=4 new_fail=0 slack_pass=10 slack_fail=0`。若失败按 STOP 5 处理（先核对粘贴是否完整、
不要直接改期望数字；既有期望收事件的子测试只应需要计划给出的 3 行夹具更新）。

### Step 4: 全量包回归、race、go vet 与架构守卫（不改任何新文件，跑绿后才允许提交）

4a. 串行跑 `./pkg/channel` 与 `./pkg/config` **全包**（两个独立 `go test` 调用，不并行包）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
unfmt=$(gofmt -l pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go)
test -z "$unfmt" || { echo "gofmt not clean: $unfmt" >&2; exit 1; }
log_ch=$(mktemp /private/tmp/fb-570-fullch.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -count=1 > "$log_ch" 2>&1
rc_ch=$?
log_cfg=$(mktemp /private/tmp/fb-570-fullcfg.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/config -count=1 > "$log_cfg" 2>&1
rc_cfg=$?
echo "pkg/channel rc=$rc_ch pkg/config rc=$rc_cfg"
if [ "$rc_ch" != "0" ] || [ "$rc_cfg" != "0" ]; then
  echo "channel log tail:" >&2
  tail -60 "$log_ch" >&2
  echo "config log tail:" >&2
  tail -60 "$log_cfg" >&2
  rm -f "$log_ch" "$log_cfg"
  exit 1
fi
grep -E '^ok' "$log_ch" "$log_cfg"
rm -f "$log_ch" "$log_cfg"
echo "STEP4A_PKGS_OK channel_rc=0 config_rc=0"
```

4b. 聚焦 `-race`（`slackBus` 非线程安全，测试保持串行故 race 干净）、两包 `go vet`（各自串行）、`./pkg/architecture` 全包（确认含 `TestFanOutOnlyShrinks` 与 `TestImportsAreGroupedStdlibFirst`）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
log_race=$(mktemp /private/tmp/fb-570-race.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 -race ./pkg/channel -run '^TestSlack' -count=1 > "$log_race" 2>&1
rc_race=$?
log_vch=$(mktemp /private/tmp/fb-570-vetch.XXXXXX)
CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel > "$log_vch" 2>&1
rc_vch=$?
log_vcfg=$(mktemp /private/tmp/fb-570-vetcfg.XXXXXX)
CGO_ENABLED=1 go vet -tags fts5 ./pkg/config > "$log_vcfg" 2>&1
rc_vcfg=$?
log_arch=$(mktemp /private/tmp/fb-570-arch.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 -v > "$log_arch" 2>&1
rc_arch=$?
arch_fan=$(grep -c '^--- PASS: TestFanOutOnlyShrinks ' "$log_arch" || true)
arch_imp=$(grep -c '^--- PASS: TestImportsAreGroupedStdlibFirst ' "$log_arch" || true)
echo "race_rc=$rc_race vet_ch=$rc_vch vet_cfg=$rc_vcfg arch_rc=$rc_arch fanout_pass=$arch_fan imports_pass=$arch_imp"
if [ "$rc_race" != "0" ] || [ "$rc_vch" != "0" ] || [ "$rc_vcfg" != "0" ] || [ "$rc_arch" != "0" ] ||
   [ "$arch_fan" != "1" ] || [ "$arch_imp" != "1" ]; then
  echo "step4b failure logs:" >&2
  tail -50 "$log_race" >&2
  tail -30 "$log_vch" >&2
  tail -30 "$log_vcfg" >&2
  grep -E '^--- FAIL:|FAIL' "$log_arch" >&2 || true
  rm -f "$log_race" "$log_vch" "$log_vcfg" "$log_arch"
  exit 1
fi
grep -E '^ok' "$log_race" "$log_arch"
rm -f "$log_race" "$log_vch" "$log_vcfg" "$log_arch"
echo "STEP4B_GATES_OK race=ok vet=ok arch=ok"
```

**Verify**：4a 块 exit 0 打印 `STEP4A_PKGS_OK channel_rc=0 config_rc=0`；4b 块 exit 0 打印
`STEP4B_GATES_OK race=ok vet=ok arch=ok`。两块都必须原样执行通过，不得跳过。

### Step 5: 单次提交与提交后 scope 核对

5a. 确认工作树中只有本计划 4 个 in-scope 文件被修改（`git status --porcelain` 只列出这 4 个路径），然后执行下面的提交模板。
若你自身 UI footer 的 `Model@Effort` 不是 `qoqo/Kimi-K3.2-Flash@max`，只替换 heredoc 里 `Executed-by:` 那一行为你 UI footer 的
原值（严禁 `kmodel`），其余不动：

```bash
msg=$(mktemp /private/tmp/fb-570-commit.XXXXXX)
cat > "$msg" <<'EOF'
fix(channel): gate slack inbound senders and dedup events

Add dm_policy/allow_from and group_policy/group_allow_from defaulting to
allowlist, route by channel_type with D-prefix fallback, skip bot and subtype
events, and dedup event_id in a 5-minute in-memory window. Refused, duplicate
and skipped events still return HTTP 200 {"ok":true}; existing Slack installs
refuse all inbound until allowlists or open policies are configured.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
scripts/check-commit-message.sh "$msg" || { rm -f "$msg"; exit 1; }
git add pkg/channel/channel.go pkg/channel/slack.go pkg/channel/slack_test.go pkg/config/channels.go || { rm -f "$msg"; exit 1; }
git commit -s -F "$msg" || { rm -f "$msg"; exit 1; }
body=$(git log -1 --format=%B)
test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1" || { rm -f "$msg"; echo "bad signoff count" >&2; exit 1; }
test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { rm -f "$msg"; echo "bad signoff identity" >&2; exit 1; }
test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" || { rm -f "$msg"; echo "bad Executed-by count" >&2; exit 1; }
rm -f "$msg"
echo "COMMIT_TEMPLATE_OK $(git rev-parse HEAD)"
```

5b. 提交完成后，在**一次 shell 调用**里执行下面纯 POSIX `/bin/sh` 块：把第一行 `BASE` 的单引号内占位文字替换为你开工时
记录的 `git rev-parse HEAD` 完整 40 位小写 hex SHA（**必须是 40 位字面十六进制值**，不能留占位符、不能写命令替换）：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: set literal 40-hex SHA" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "BASE must be 40 hex chars" >&2; exit 1; }
ncommits=$(git rev-list --count "$BASE..HEAD")
test "$ncommits" -ge 1 || { echo "no commits in $BASE..HEAD" >&2; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | sort)
want=$(printf '%s\n' pkg/channel/channel.go pkg/channel/slack.go pkg/channel/slack_test.go pkg/config/channels.go | sort)
test "$got" = "$want" || { echo "scope mismatch: got=[$got] want=[$want]" >&2; exit 1; }
test -z "$(git status --porcelain)" || { echo "worktree not clean:"; git status --porcelain; exit 1; }
for c in $(git rev-list "$BASE..HEAD"); do
  body=$(git log -1 --format=%B "$c") || exit 1
  printf '%s\n' "$body" | scripts/check-commit-message.sh - || exit 1
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:' || true)" = "1" || { echo "bad Signed-off-by count in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' || true)" = "1" || { echo "wrong signoff identity in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:' || true)" = "1" || { echo "bad Executed-by count in $c" >&2; exit 1; }
  if printf '%s\n' "$body" | grep '^Executed-by:' | grep -q 'kmodel'; then
    echo "internal model id kmodel forbidden in Executed-by of $c" >&2
    exit 1
  fi
done
echo "SCOPE_AND_COMMITS_OK $(git rev-list --count "$BASE..HEAD") commits"
```

**Verify**：5a 打印 `COMMIT_TEMPLATE_OK <40hex>` 且 exit 0；5b 打印 `SCOPE_AND_COMMITS_OK 1 commits`（按计划单次提交）且 exit 0，
`git status --porcelain` 完全为空（不允许残留 `plans/` 或任何未提交改动）。向 advisor 报告 `BASE` 与提交 SHA、红绿实测计数、
Maintenance notes 要求的行为变化/已知残余/同类未修清单（写进交付报告文本，不写入 `plans/` 文件）。

## Test plan

- 结构模式：复用 `slack_test.go` 现有 `TestSlackHandleEvents`（`:168`）的 `httptest.NewRequest` + `signSlackBody` +
  `withSlackNow(t, time.Unix(1000, 0), fn)` 直调 `s.handleEvents` 模式，捕获用 `&slackBus{}` 的 `bus.events`。
  所有测试串行（不加 `t.Parallel()`，避免共享全局 `slackNow` 与非线程安全 `slackBus` 在 `-race` 下冲突）。
- 新增 4 个顶层测试（`s2` 先加、未改 gate 时行为红；`s3` 后全绿）：
  1. `TestSlackInboundPolicyAllowlist`（7 个子测试）：
     - 正例：`listed group sender admitted`（`channel` + 名单内 `U1` → 200 `{"ok":true}`、1 事件）、
       `listed dm sender admitted`（`im` + 名单内 `U1` → 1 事件）——修复前也 PASS；
     - 红→绿拒收：`unlisted group sender refused with 200`（`U2`）、`unlisted dm sender refused with 200`（DM `U2`）、
       `empty allowlist refuses everyone`（`allowlist` + nil 名单全拒）、`empty policy refuses even with allowlist`
       （`GroupPolicy` 空但给了 `GroupAllowFrom` 仍全拒，钉住 `NewSlack` 不回填 policy 与 `senderAllowed` fail-closed）——修复前均因实得 1 事件而 FAIL，修后 200/0 events；
     - 配置契约正例：`normalize defaults and slack fields`（`NormalizeChannels` 两 policy 默认 `allowlist`、显式 policy 两侧 trim 保留、
       `ChannelKindFields("slack")` 含 4 个新 key、`ParseChannelsSectionJSON` 对 DB JSON 数组 roundtrip 且 `group_policy` 的 `${VAR}`
       由反射 env 展开生效、`dm_policy` 缺省回 `allowlist`）——`s1` 后始终 PASS。
  2. `TestSlackInboundPolicyOpenAndEmptySender`（2 个子测试）：`open admits identified senders`（`channel` 与 `im` 在双 `open` 下各放行 1 条，
     修复前即 PASS 作正例对照）；`empty or whitespace sender refused under open`（缺 `user` 与 `"   "` 空白 `user` 在 `open` 下仍回 200 但 0 发布——
     修复前发 2 条而红，修后因 `senderAllowed` 空 sender 恒拒而绿）。
  3. `TestSlackInboundDedup`（3 个子测试）：`same event_id twice publishes once`（同一 `EvDup` 发两次，两次都 200 `{"ok":true}`、
     `bus.events` 恰为 1；修复前发布 2 条触发 `published 2 events, want 1` 红）；`empty event_id not deduplicated`（不带 `event_id` 两次都放行 2 条，
     正例对照）；`distinct event_ids both publish`（`EvDedupA`/`EvDedupB` 各放行，正例对照）。
  4. `TestSlackInboundPolicyScopeAndSubtypes`（12 个子测试）：
     - `dm_policy: open` + `group_policy: allowlist`（`GroupAllowFrom: ["U2"]`）基准下：`dm_policy open does not open public channel`（`channel` 的 `U1` 拒）与
       `dm_policy open admits im channel_type`（`im` 的 `U1` 放行，正例对照）证明 DM/Group 隔离；
     - 空 `channel_type` 回退：`D123` 走 DM 放行（正例对照），`C123` 走 Group 被名单拒（红→绿）；
     - `"group"` 的名单内 `U2` 放行（正例对照）与 `"mpim"` 的名单外 `U1` 拒（红→绿），覆盖多成员会话归 Group；
     - `group_policy: open` 下 `channel` 放行（正例对照），但 `channel_type: "weird"` 未知类型在 `open` 下仍拒（红→绿）；
     - `subtype: "channel_join"` 与 `subtype: "file_share"` 即便 sender 允许/`group_policy: open` 也跳过（红→绿）；
       `bot_id` 仍跳过（修复前即 PASS 对照）；
     - `build project channel wires slack policies`：`BuildProjectChannel("slack", sec, t.TempDir())` 返回的 `*Slack` 其 `cfg` 完整携带
       `ch.Slack` 的 4 个字段（修复前 `channel.go` 未透传 → `DmPolicy` 为空而 FAIL；修后 PASS）。
- 既有回归保护（`s3` 同组更新 3 行夹具后）：
  - `^TestSlack` 共 **10** 个顶层全 PASS（6 既有 + 4 新增）；`TestSlackHandleEvents` 的 `url verification` 仍回显 challenge 且不占用 dedup map、
    `bad signature`/`empty secret rejected` 仍 403、`bad json` 仍 400、`disabled` 仍 404、`bot ignored` 与 `missing bus ignored` 仍 200/0 events。
  - 全量 `./pkg/channel` 与 `./pkg/config` 包测试全绿（不改 `channels_test.go`）；`-race` 聚焦 `^TestSlack` 全绿；
    `./pkg/architecture` 全包 `ok`（`TestFanOutOnlyShrinks` 保持 `channel` fan-out 8 不增，`TestImportsAreGroupedStdlibFirst` 确认 import 分组合法）。

## Done criteria

Machine-checkable（executor 自跑，advisor 会在隔离 worktree 独立重跑；以下编号块指上方 Steps 中原样给定的 fenced `bash` 块）：

- [ ] 顶部 Drift `bash` 块 exit 0 输出 `DRIFT_OK`（`git diff 002ae1f2` 与 `git status --porcelain` 对这 4 个文件均为空，pre-gate grep 锚点全 0）。
- [ ] Step 0 Verify 块输出 `STEP0_BASELINE_OK rc=0 top_pass=6 top_fail=0`；Step 1 Verify 块输出 `S1_VERIFY_OK cfg_rc=0 slack_rc=0 top_pass=6 top_fail=0`（含 `s1` 后全量 `./pkg/config` exit 0）。
- [ ] Step 2 red Verify 块在任何 `s3` 生产代码改动前运行，块内 `go test` 实测 `rc=1` 且 `top_pass=0`、`top_fail=4`、`sub_pass=11`、`bf=0`、4 个正例对照 `pos_*` 全为 `1`，块末尾 `test` 断言通过并输出 `RED_VERIFY_OK rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0`（0 编译失败、去重失败断言 `published 2 events, want 1` 存在）。
- [ ] Step 3 Verify 块输出 `S3_VERIFY_OK new_pass=4 new_fail=0 slack_pass=10 slack_fail=0`（`grep -c 'senderAllowed(' pkg/channel/slack.go` == 1、`s.acceptEvent(` == 1、`DmPolicy: ch.Slack.DmPolicy`/`GroupPolicy: ch.Slack.GroupPolicy`/`AllowFrom: ch.Slack.AllowFrom`/`GroupAllowFrom: ch.Slack.GroupAllowFrom` 各 == 1）。
- [ ] Step 4a Verify 块输出 `STEP4A_PKGS_OK channel_rc=0 config_rc=0`（全包 `./pkg/channel` 与 `./pkg/config` 各自 exit 0，未改 `pkg/config/channels_test.go`）。
- [ ] Step 4b Verify 块输出 `STEP4B_GATES_OK race=ok vet=ok arch=ok`（`-race` `^TestSlack` ok、两包 `go vet` exit 0、`./pkg/architecture` 全包 `ok` 且 `TestFanOutOnlyShrinks`/`TestImportsAreGroupedStdlibFirst` PASS）。
- [ ] Step 5a 提交模板 exit 0 输出 `COMMIT_TEMPLATE_OK <sha>`；Step 5b 字面 40-hex `BASE` 的 scope 块 exit 0 输出 `SCOPE_AND_COMMITS_OK 1 commits`，`git status --porcelain` 完全为空，`want` 排序后恰好是 `pkg/channel/channel.go`、`pkg/channel/slack.go`、`pkg/channel/slack_test.go`、`pkg/config/channels.go` 4 个文件，每个新提交 `Signed-off-by: wubin1989 <328454505@qq.com>` 与 `Executed-by:` 各 1 行且过 `check-commit-message.sh`（无 `kmodel`）。
- [ ] 下面这个提交后快速复核 `bash` 块原样执行 exit 0、末行打印 `DONE_FAST_OK`（补齐与上方 Verify 相同的即时检查）：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
GOTMPDIR=$(mktemp -d /private/tmp/fb-570-gotmp.XXXXXX)
FOREBRAIN_HOME=$(mktemp -d /private/tmp/fb-570-home.XXXXXX)
export GOTMPDIR FOREBRAIN_HOME
trap 'rm -rf "$GOTMPDIR" "$FOREBRAIN_HOME"' 0
test -z "$(gofmt -l pkg/channel/slack.go pkg/channel/slack_test.go pkg/channel/channel.go pkg/config/channels.go)" || { echo "gofmt dirty" >&2; exit 1; }
test "$(grep -cF 'senderAllowed(' pkg/channel/slack.go || true)" = "1"
test "$(grep -cF 's.acceptEvent(' pkg/channel/slack.go || true)" = "1"
log1=$(mktemp /private/tmp/fb-570-done1.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlackInbound' -count=1 -v > "$log1" 2>&1
rc1=$?
p1=$(grep -c '^--- PASS: ' "$log1" || true)
f1=$(grep -c '^--- FAIL: ' "$log1" || true)
log2=$(mktemp /private/tmp/fb-570-done2.XXXXXX)
CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSlack' -count=1 -v > "$log2" 2>&1
rc2=$?
p2=$(grep -c '^--- PASS: ' "$log2" || true)
f2=$(grep -c '^--- FAIL: ' "$log2" || true)
rm -f "$log1" "$log2"
echo "inbound rc=$rc1 pass=$p1 fail=$f1 slack rc=$rc2 pass=$p2 fail=$f2"
test "$rc1" = "0" && test "$p1" = "4" && test "$f1" = "0" && test "$rc2" = "0" && test "$p2" = "10" && test "$f2" = "0" &&
test -z "$(git status --porcelain)" &&
echo "DONE_FAST_OK"
```

- [ ] `plans/README.md` 状态行与本计划文件（含顶部状态元数据与本 Review notes）由 advisor 维护，executor 完全未改（executor 跳过自改状态）。

## STOP conditions

触发任一编号条件立即停止并报告（附实际命令输出/日志摘要），不要即兴改设计、扩 scope 或伪造判据：

1. 任一 `BEGIN EDIT` 的 `Find` 在目标文件中出现次数不是恰好 1（例如重复应用了某个 group 的块），或顶部 Drift 块未打印 `DRIFT_OK` 且 `Current state` 摘录与实际源码内容不一致（仅行号偏移且 `Find` 原文仍唯一存在不算内容漂移）。
2. Step 0 基线失败（`git status` 在 Bootstrap 后非空、`-list '^TestSlack'` 不是 6 个、或基线 `^TestSlack` 不是 `rc=0 top_pass=6 top_fail=0`）——说明环境或上游基线异常，不要先改代码。
3. Step 2 红测不是精确的行为红形状（`go test` `rc=1`、块断言 `top_pass=0 top_fail=4 sub_pass=11 bf=0`、4 个 `pos_*` 各为 1、`published 2 events, want 1` 出现），出现编译错误、`build failed`、签名 403 假红，或红测数量不符——STOP 报告实际日志，**不要把编译错当红、不要改测试期望数字凑通过、不要提交红测态**。
4. Step 1 `s1` 后全量 `./pkg/config` 或既有 `^TestSlack` 变红（说明存在依赖 Slack 默认 policy 为空的既有测试断言；`channels_test.go` 在本计划 Out of scope，不要改它硬凑）——STOP 报告失败测试名。
5. Step 3 `s3` 后或 Step 4 门禁在核对粘贴完整性与命令拼写后仍连续失败两次：尤其 `^TestSlack` 顶层数不是 10、既有测试除已给 3 行夹具外还有因旧行为假设变红、全包 `./pkg/channel`/`./pkg/config` 出现新失败、`-race` 报警、`go vet` 失败或 `pkg/architecture` 报 fan-out/import 分组违例。
6. 完成修复或通过这些测试需要改动精确 4 个 in-scope 文件之外的任何文件（包括 `pkg/config/channels_test.go`、`validateChannelInboundPaths`、前端 `ChannelEditDialog.vue`、其他适配器、`fanOutBudgets`、`.git/info/exclude`），或需要运行 `make ui`、联网、`go clean -cache`、push/merge/rebase。
7. 提交模板中 `scripts/check-commit-message.sh` 失败、signoff 身份不是 `wubin1989 <328454505@qq.com>` 或出现次数不为 1、`Executed-by` 不唯一/含 `kmodel`、或 Step 5b scope 块返回非零（`got` 不等于 4 个排序文件、`git status --porcelain` 非空、`BASE` 非 40 位小写 hex、`"$BASE..HEAD"` 无提交）。不要改 git config 全局身份或往 `.git/info/exclude` 塞忽略规则来掩盖脏树。

**明确不触发 STOP 的事项**（照常完成计划，只把现象写进交付报告）：
- Web `ChannelEditDialog.vue` 把 `allow_from`/`group_allow_from` 存成字符串的既有前端问题；
- 其他未接 `senderAllowed` 的适配器清单；
- `subtype: "file_share"` 消息本计划同样被略过；
- 进程内 `seenMsg` 去重不覆盖进程重启后的 Slack 重投。

## Maintenance notes

- **存量行为变化（必须写进交付报告与 commit body）**：`NormalizeChannels` 给 Slack 默认填 `dm_policy: "allowlist"` 与 `group_policy: "allowlist"`，
  两个名单默认空 → 升级后存量 Slack 安装**所有** DM 和频道/多人会话入站默认都不再进入 agent 会话（HTTP 仍回 200 `{"ok":true}`，
  被策略拒绝时写一条 `slog.Warn("slack inbound from a sender the allowlist refuses", "user", ..., "channel", ...)`），直到运维在
  **渠道设置（项目 state DB JSON）**里配置 `allow_from`/`group_allow_from`（或把对应 policy 设为 `open`）——**优先通过 JSON API 或直接写 state DB JSON 数组**配置名单（渠道编辑弹窗存在上述既有 `[]string` 字符串化缺陷，弹窗侧只建议改字符串 policy 字段）。
  **不要写去改 `forebrain.yaml`**——`channels.go:11-18` 明确规定渠道配置按项目存 state DB JSON，不写入 agent YAML。
  这与 telegram/discord 的双 `allowlist` 默认及 645 的 fail-closed 默认一致。
- **DM/Group 分流边界（Option A）**：`channel_type == "im"` 只看 `dm_policy`/`allow_from`；`"channel"`、`"group"` 和 `"mpim"`（多人私聊/群组会话）
  都只看 `group_policy`/`group_allow_from`；`channel_type` 缺失/空白时按 `channel` ID trim 后是否以 `D` 开头回退 DM/Group；其他非空未知 `channel_type`
  一律拒绝（即使 policy 是 `open`）。因此 `dm_policy: open` **不会**放开公共/私有频道，`group_policy: open` 也不会放开 `im` 私聊——这是刻意的安全隔离。
  `NewSlack` 与 `BuildProjectChannel` 都不自行调用 `NormalizeChannels` 也不回填 policy：不经 `ParseChannelsSectionJSON`/`ParseChannelKindJSON`
  而直接构造 `SlackConfig` 时，空 policy 由 `senderAllowed` fail-closed 全拒。
- **200 确认与错误码边界**：签名失败仍 403、未启用仍 404、body/JSON 错误仍 400，全部在 gate/dedup 之前；`url_verification` 在 gate/dedup 之前
  原样回显请求体（不进 `seenMsg`）。签名与 JSON 通过后的所有拒绝（策略拒收、重复 `event_id`、非空 `subtype`、`bot_id`、空 `channel`/`text`、`s.bus == nil`）
  都落到函数末尾唯一的 `200 {"ok":true}`。**不要为了拒收改回 4xx**，否则 Slack 会把业务拒收当成投递失败而重投。
- **去重键、锁与资源边界**：键取外层 envelope 的 `event_id`（不是 `event.ts`），trim 后为空不记录直接放行（兼容手工/缺字段负载与既有 fixture）。
  `acceptEvent` 在 `dedupMu` 内先剪枝 `now - 5*time.Minute` 之前的条目再 check-and-record；`NewSlack` 初始化 `seenMsg` 且 `acceptEvent` 锁内对
  nil map 惰性初始化，`&Slack{}` 字面量也安全。锁只在 map 操作期间持有，绝不嵌套其他锁，绝不跨 `inboundAllowed`/`PublishInbound`/网络 I/O 持有
  （调用方 `s.acceptEvent(...)` 返回到 `if` body 前锁已由 `defer` 释放）。`seenMsg` 大小上界为最近 5 分钟通过 HMAC 签名、非 bot、无 subtype、
  带非空 `event_id` 且 `channel`/`text` 非空的消息去重键数量（每次非空 id 调用顺带清过期项），与 `matrix.go` 先例同阶。
  **纯内存去重只防同一进程 5 分钟窗口内的重投，不防进程重启后的重投**。
- **subtype 取舍**：本计划只放行 `subtype == ""` 的普通文本消息。`channel_join`/`group_join` 等系统提示消息和 **`file_share` 文件分享子类型一并被略过**
  （即使 sender 在白名单内也不会注入文件分享文本）；若后续业务需要接收 `file_share`，应另立小计划明确放行子类型名单与文件字段处理。
- **Web 前端已知相邻问题（只报告、不修、不 STOP）**：`ChannelKindFields` 反射让 4 个新字段自动出现在渠道编辑弹窗里，但
  `frontend/src/components/project/ChannelEditDialog.vue:82,100` 会把 `allow_from`/`group_allow_from`（`[]string`）当字符串保存，
  下次读取时 JSON 反序列化报错（645 对 Mattermost/Matrix 已记录的同款既有问题，Telegram/Discord 等早已存在）。通过 JSON API 或直接写 state DB JSON 的
  数组值（`["U..."]`）以及字符串 policy 字段（JSON API 传字符串）均正常；修复前端 `[]string` 表单编辑属于独立前端计划范围。
- **其余未接 `senderAllowed` 的适配器**：`bluebubbles`、`http_bridge`、`ws_bridge`、`whatsapp`、`homeassistant`、`wecom`、`signal`、`email`、`sms`
  属同类暴露面，按 owner「同类问题一并修」原则另立计划处理，不在本计划 4 文件内扩改；交付报告里如实列出清单供 owner 排期。

## Review notes

- 2026-12-30 刷新要点（原稿 `26983161` → 基线 `002ae1f2`；`002ae1f2` 与 `b46f4aaf` 在 4 个 in-scope 文件上 blob 完全一致）：
  ①按 owner 最终裁决锁定 **Option A**（4 字段 `dm_policy`/`allow_from`/`group_policy`/`group_allow_from`，两个 policy 默认 `allowlist`），剔除 explorer 的 Option B（`F-570-B`）切换块；
  ②修正原稿/顾问笔记中的四处硬错误：用真实签名辅助 `signSlackBody` + `withSlackNow`（不是校验器 `verifySlackSignature`）、捕获字段用 `bus.events`（不是不存在的 `bus.inbound`）、删掉「往 `validateChannelInboundPaths` 的 `paths` 切片登记 env 变量」的危险误指（env 展开是 `ExpandChannelEnvReferences` 反射机制）、配置位置从「改 `forebrain.yaml`」更正为「项目渠道设置 / state DB JSON」；
  ③采用 explorer 的 Option A 代码主体但按规则收紧：`inboundAllowed` 局部 `(policy, allow)` 选择后单次调用 `senderAllowed`（全文件 `senderAllowed(` 计数恰为 1）；`acceptEvent` 镜像 `matrix.go:141-162` 并在 `dedupMu` 锁内对 nil `seenMsg` 惰性初始化（`NewSlack` 也初始化；`&Slack{}` 字面量安全）；`inboundAllowed` 回退分支显式 `strings.TrimSpace(channelID)`；`"sync"` import 按字母序放在 `"strings"` 之后、`"time"` 之前；日志文案固定为 `slack inbound from a sender the allowlist refuses`；
  ④把 `subtype != ""` 跳过（含 `channel_join` 与 `file_share`）纳入 gate 同组并写测试与 Maintenance；未知 `channel_type` 测试按 owner 口径使用 `"weird"`；补充 `group`/`mpim`、空 `channel_type` 非 `D` 回退、`channel.go` `BuildProjectChannel` 透传、空 policy fail-closed、`NormalizeChannels`/`ChannelKindFields`/反射 env 展开断言；
  ⑤测试与分组重排为严格的三组 `s1`（6 块：config 字段/TrimSpace/default + `SlackConfig` 字段 + `slack_test.go` 的 `appcfg` import 和 3 个测试辅助——其中 `slackPolicySection` 引用 `appcfg`，避免 `s1` 单独编译时出现 unused import）→ `s2`（1 块：**只加 4 个 `TestSlackInbound*` 顶层测试函数**，测试夹具 `appcfg` import 在 `s1` 已由 `slackPolicySection` 引用）→ `s3`（8 块：gate/dedup/`inboundAllowed`/`channel.go` 接线 + `TestSlackHandleEvents` 3 行夹具同组更新），消除 explorer 把 2a 红测与 2b 绿实现放在同一 Step 2 且要求「每步提交」会把预期红态提交进分支的矛盾；改为全程绿门禁后单次提交；
  ⑥把 Web `ChannelEditDialog.vue` 的 `[]string` 字符串化问题从原稿错误的 STOP #4 移到 Out of scope 与 Maintenance（只报告、不改前端、不跑 `make ui`、不 STOP）；同类未接 `senderAllowed` 适配器清单更新为与 645 一致的 9 项；`Plans/README.md` 与本文件明确 advisor-owned；
  ⑦所有 `bash` 块置于行首顶格（无列表缩进、无 blockquote `> ` 前缀），方便 `/private/tmp/fb_plan_blocks.py` 原样提取回放；每个 Verify 块自带 `PKG_CONFIG_PATH`、`GOTMPDIR`、scratch `FOREBRAIN_HOME`、`CGO_ENABLED=1`、`-tags fts5` 与 `trap` 清理，日志重定向后立刻取 `rc=$?`、0 计数 `grep -c` 加 `|| true`，测试包串行调用；Bootstrap 用真实目录内平台子目录 symlink（`[ ! -e ]` 守卫、不碰 tracked `silk`、以 `test -z "$(git status --porcelain)"` 收尾）；Step 5b 为纯 POSIX `/bin/sh` 单调用块，强校验 40 位小写 hex `BASE`、`git rev-list "$BASE..HEAD"`、`git diff --name-only "$BASE" HEAD`、完全干净的 `git status --porcelain` 与每提交 trailer 计数（禁 `kmodel`）。
- **Author 全链路干跑实测（2026-12-30，最终保存文本解析回放）**：使用 `/private/tmp/fb_plan_blocks.py` 的 `parse_plan`/`apply_blocks`/`bash_with` 从本正式文件解析出 **15 个 `EDIT` 块（`s1=6`、`s2=1`、`s3=8`）** 与 **11 个顶格 `bash` 块**（每个唯一 marker 经 `bash_with` 恰好命中 1 次且全部通过 `/bin/sh -n`；所有 `mktemp` 模板均以 `XXXXXX` 结尾；Markdown 表格行无 `-run` 正则）。回放驱动 `/private/tmp/fb_dry_570.py`（结果 JSON `/private/tmp/fb_dry_570_result.json` 记录 `ok=True`）在全新 detached git worktree `/private/tmp/fb-dry-570`（起点 `BASE = b46f4aaff748f4a841d09f2608c4867157197ad1`）、`GOPROXY=off`（禁止模块联网）、共享默认 GOCACHE 下，用 `subprocess.run(['/bin/sh', script_path], cwd=dry_wt, timeout=170)` 原样执行计划各 `bash` 块并逐组真放文件：
  - **Drift / Bootstrap / Step 0**：Drift 原块 rc=0 输出 `DRIFT_OK`（两个 git 命令输出均空）；Bootstrap 原块连跑两次均 rc=0（幂等，`third_party/silk` 未动，末尾 `test -z "$(git status --porcelain)"` 通过）；`002ae1f2` 与 `b46f4aaf` 在本计划 4 文件上 `git diff` 为空已断言。Step 0 原块输出 `STEP0_BASELINE_OK rc=0 top_pass=6 top_fail=0`（`-list '^TestSlack'` 恰 6 个，`bf=0`）。
  - **`s1` 后**：净修改文件恰为 `pkg/config/channels.go`、`pkg/channel/slack.go`、`pkg/channel/slack_test.go` 3 个，`gofmt -l` 无输出；Step 1 原块输出 `S1_VERIFY_OK cfg_rc=0 slack_rc=0 top_pass=6 top_fail=0`（其中全量 `./pkg/config` 原样未改 `channels_test.go` 绿，`-run '^TestSlack'` 6/0）。
  - **`s2` 后（`s3` 生产代码零改动）**：净 diff 只在 `slack_test.go` 追加 4 个顶层测试函数（`Slack` 私有字段零引用，编译通过）。Step 2 red Verify 原块 exit 0，内部 `go test` 实测并断言精确输出 **`rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0 dedup_red=1 pos=1,1,1,1`**，末行 `RED_VERIFY_OK rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0`；4 个失败顶层恰为 `TestSlackInboundPolicyAllowlist`、`TestSlackInboundPolicyOpenAndEmptySender`、`TestSlackInboundDedup`、`TestSlackInboundPolicyScopeAndSubtypes`。驱动另起一次独立原始 `go test -v -run '^TestSlackInbound'` 复核：原始 `go_test_rc=1`、`top_pass=0`、`top_fail=4`、`sub_pass=11`、`build_failed_count=0`；去重失败实测日志为 `published 2 events, want 1`（2 次相同 `event_id:EvDup` 投递实发 2 条、期望 1 条），4 个 `pos_*` 正例子测试各 PASS 1 次（签名/200/准入链路正常，非 403 或编译假红）。
  - **`s3` 后聚焦绿**：Step 3 Verify 原块输出 `S3_VERIFY_OK new_pass=4 new_fail=0 slack_pass=10 slack_fail=0`；块内与驱动独立 `-list` 双重核对：`-list '^TestSlackInbound'` 恰 4 个（上述 4 个名字），`-list '^TestSlack'` 恰 10 个（6 既有 + 4 新增）；grep 锚点（`senderAllowed(` 1、`s.acceptEvent(` 1、两个方法定义各 1、warn 文案 1、`channel.go` 4 行透传各 1）全部成立，`gofmt -l` 4 文件为空。未提交前 `git status --porcelain` 改动路径恰为排序后的 4 个 in-scope 文件（`channel.go` 仅 `s3` 起被改，`channels_test.go`、`validateChannelInboundPaths`、`plans/` 零改动）。
  - **Step 4a/4b 全量与横切门禁**：4a 原块输出 `STEP4A_PKGS_OK channel_rc=0 config_rc=0`（串行全包 `./pkg/channel` `ok ... 1.623s`、`./pkg/config` `ok ... 1.403s`）。4b 原块输出 `STEP4B_GATES_OK race=ok vet=ok arch=ok`（`go test -tags fts5 -race ./pkg/channel -run '^TestSlack'` `ok ... 2.353s` rc=0；`go vet` `./pkg/channel` 与 `./pkg/config` 各自 rc=0；`./pkg/architecture` 全包 `ok ... 2.881s` rc=0 且 `TestFanOutOnlyShrinks` PASS 计数 1、`TestImportsAreGroupedStdlibFirst` PASS 计数 1——证明 fan-out 未涨、import 分组正确）。
  - **提交与 scope 正反例**：Step 5a 提交模板原样执行成功（`check-commit-message.sh` 通过，`git commit -s -F` 生成单次提交 `67ba4817f22ef2dd01822dc7b21e30aaa94260e9`，`4 files changed, 395 insertions(+), 24 deletions(-)`；实测消息含 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 与唯一一行 `Signed-off-by: wubin1989 <328454505@qq.com>`，末尾 `COMMIT_TEMPLATE_OK` 输出且提交后 `git status --porcelain` 为空）。Step 5b 将字面占位 `BASE` 替换为真实起点 `b46f4aaff748f4a841d09f2608c4867157197ad1` 后原样 `/bin/sh` 执行 **rc=0、输出 `SCOPE_AND_COMMITS_OK 1 commits`**；Done 的快速复核原块也 exit 0 输出 `DONE_FAST_OK`（`inbound rc=0 pass=4 fail=0 slack rc=0 pass=10 fail=0`）。8 个 scope 反例全部 **rc=1 非零失败**：未替换占位 `BASE`、非 hex `BASE`、39 位短 `BASE`、`BASE==HEAD` 空提交区间、未跟踪脏文件（`?? zz-570-dirty-untracked.txt`）、改脏 scope 外 tracked 文件（` M pkg/config/channels_test.go`）、干净工作树但额外提交越界文件 `docs/zz-570-extra.md`（命中 `scope mismatch`）、额外空提交把 `Executed-by` 写成 `qoqo/kmodel@max`（命中 `internal model id kmodel forbidden`，且 `check-commit-message.sh` 本身不拦 `kmodel`、证明本块额外 `kmodel` 守卫承重）。
  - **干跑过程中抓出并已根治的两类草稿缺陷（均在全新 worktree 从零重放验证）**：①首版把 `appcfg` import 放在 `s1` 而 `s1` 辅助未引用它，触发 Go `imported as appcfg and not used`（`[build failed]`）；改为 `s1` 增加返回 `appcfg.ChannelsSection` 的 `slackPolicySection()`（同时让 `s2` 的 `BuildProjectChannel` 子测试复用），保证 `s1` 编译与既有测试全绿、`s2` 严格只加 4 个测试函数。②`go test -v` 的 `--- PASS:` 行尾带 ` (0.00s)` 耗时后缀，首版 `pos_*` 与 `arch_fan`/`arch_imp` 用 `$` 锚导致计数为 0（实测 `race_rc=0 vet_ch=0 vet_cfg=0 arch_rc=0` 全绿仅 grep 计 0）；改为匹配测试名后的空格边界（`pos_*` 用 ` \(`、arch 用尾随空格）后，从全新 worktree 完整重跑以上全链路一次通过。结束后临时 detached worktree 经 `git worktree remove --force` 移除（`worktree_remove_rc=0`）、残留目录与脚本目录 `shutil.rmtree` 清除，`git worktree list` 不再含 `fb-dry-570`，GOTMPDIR/FOREBRAIN_HOME/日志临时文件全部清理；主 checkout 工作树 `git status --porcelain` 前后逐字节一致（零触碰），authoring worktree 除本计划文件外零改动、零 git 提交。
- **独立冷读评审结论（advisor 记录）**：全新独立 `plan` 冷读评审（未参与起草；在未参与 draft 的 fresh `git clone --no-hardlinks` detached `80d33f90`、`.git/info/exclude` 有效规则 0 行环境中全程 `GOPROXY=off` 回放）→ **第 1 个完整轮次直接 `VERDICT: APPROVE`，`FINDINGS: none`**。评审时磁盘文件 SHA-256 `188c7fbf6a438a153a5361f8696b6938f69d5c9447e9a53d96ca26c729ac8e15`（首尾未变）。
  - 评审独立实测要点：自写状态机解析与 `fb_plan_blocks` 交叉一致（15 EDIT `s1=6,s2=1,s3=8`、11 顶格 bash 块）；顺序应用 `count(Find)==1` 15/15（独立证实 `s2` Find 在 pristine BASE 上为 0、必须先 `s1`）；Top Drift `DRIFT_OK`、Bootstrap 两次幂等（并用新 clone 顶层 symlink 负对照实测出现 `?? third_party/pdfium`，证明尾斜杠 gitignore 真被检验而非主仓 exclude 掩盖）；Step 0 `6/0`；`s1` 后全 `pkg/config` 与 `^TestSlack` 6/0 绿；`s2` 红块实测 `rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0 dedup_red=1 pos=1,1,1,1`（原始 `go test` 独立复核 `top_pass=0/top_fail=4/sub_pass=11/sub_fail=13` 合计 24 子测试，0 个 403、0 编译错，13 条失败全为真实策略/去重/接线断言）；`s3` 后 `4/0` 与 `10/0`、grep 锚与 `"sync"` 字母序全中；Step 4a 全 `pkg/channel`/`pkg/config`、4b `-race`/vet/全 `pkg/architecture`（`fanout_pass=1 imports_pass=1`）全绿；Step 5a 单次提交与 5b `SCOPE_AND_COMMITS_OK 1 commits` 通过，6 组 scope 反例（含 `kmodel` 独立隔离提交）全被拦下，并确认多提交时块打印实际计数 `N commits` 且与期望 `1 commits` 文案不符（非假绿）。配置生产链 `ParseChannelKindRowJSON` → `ParseChannelKindJSON` → `ParseChannelsSectionJSON`（先 `NormalizeChannels` 再反射 env 展开）已核实，凡挂载 Slack 入站路由均默认 `allowlist` fail-closed，`s.bus==nil` 在生产接线不可达。
  - 非阻断观察与 advisor 处置：评审附 4 条非阻断文字观察（line 47 `dev` 括号版本小标签、`Plans/README.md` 大小写、Step 2「末尾追加」实为末尾辅助函数前纯插入、`Maintenance` 配置路径建议优先 JSON API/DB JSON 数组而非有 `[]string` 缺陷的弹窗）。advisor 仅采纳第 4 条把 Maintenance 配置方式一句润色为「优先通过 JSON API 或直接写 state DB JSON 数组」（纯散文，零代码块/bash 块/判据变化，改后 `EXEC_DIGEST` 经 advisor 重算仍为 `cb1138fdbe5fff5d5029867519277d7a859d91a5f8ebd4558669a7184ab698cc` 不变）；其余 3 条措辞小瑕疵不影响执行，保留原文记录。
- **执行前置复核（advisor）**：`dev` HEAD `80d33f903105b9fcae969b0894229a4426fba302`，4 个 in-scope 文件 `git diff 002ae1f2` 与 `git status --porcelain` 均为空，`plans/` 外无未提交改动；按 owner 串行顺序在 568 之后派单（>65KB 计划采用两段逐字全文投递执行器，不删一字）。

## Implementation Status

- **Verdict**: **APPROVE**（执行 **0 修订轮**；独立冷读门禁：第 1 个完整轮次直接 **APPROVE**、`FINDINGS: none`）。
- **Worktree / branch**: `.worktrees/570-slack-inbound-sender-gate` / `570-slack-inbound-sender-gate`（合并与复核完成后均已删除；未 push）。
- **BASE / commit**: `BASE=80d33f903105b9fcae969b0894229a4426fba302`，单提交 **`dda7c965f7b75f12c9511ffa59ea377e15d71117`**（`fix(channel): gate slack inbound senders and dedup events`），4 文件 `pkg/channel/channel.go`、`pkg/channel/slack.go`、`pkg/channel/slack_test.go`、`pkg/config/channels.go`，`+395/−24`。
- **Merge close-out**: 2026-12-30 在主检出 `dev` 执行 `git merge --ff-only 570-slack-inbound-sender-gate`（`80d33f90` → **`dda7c965`**），随后 `git worktree remove --force` 与 `git branch -d` 完成清理；未 push，`plans/` 保持未提交。
- **advisor 独立复核（全部亲跑，非信报告自证）**：
  1. **块级逐字节一致**：从 `BASE` blob 顺序应用全部 15 个 `EDIT` 块，与执行器 worktree 的 4 个文件逐字节相等；`git diff --stat 80d33f90..HEAD` 恰好 4 个 in-scope 文件，`git status --porcelain` 为空，`check-commit-message.sh` rc=0，`Signed-off-by: wubin1989 <328454505@qq.com>` 与 `Executed-by: qoqo/Kimi-K3.2-Flash@max` 各 1 行、无 `kmodel`。
  2. **Done 判据全亲跑通过**：Step 3 Verify `S3_VERIFY_OK new_pass=4 new_fail=0 slack_pass=10 slack_fail=0`；Step 4a `STEP4A_PKGS_OK channel_rc=0 config_rc=0`；Step 4b `-race` + vet + 全 `pkg/architecture` `STEP4B_GATES_OK`（`fanout_pass=1 imports_pass=1`）；Step 5b 字面 `BASE` scope 块 `SCOPE_AND_COMMITS_OK 1 commits`；Done `DONE_FAST_OK`；额外 `go vet ./pkg/gateway` 通过、`^TestSlackInbound -count=5` 20/20 顶层 PASS。
  3. **独立 fresh `BASE` 红态复现**：临时 detached worktree 先回放 `s1` → `S1_VERIFY_OK`，再回放 `s2` → `RED_VERIFY_OK rc=1 top_pass=0 top_fail=4 sub_pass=11 bf=0`（0 编译错、0 签名 403、11 正例子测试 PASS、含 `published 2 events, want 1`）。临时 worktree 已清理。
  4. **三组独立生产变异红测（均仍能编译 `bf=0`、临时 worktree 已清理）**：①只回退 `handleEvents` gate 块 → 4 个新测试全红（`new_top_fail=4`），既有 `TestSlackHandleEvents` 仍 PASS；②只关 dedup（`len(eventID) >= 0` 保变量引用）→ `Dedup` 红而 3 个 Policy 测试全绿（`prun=3 pp=3`）；③只回退 `channel.go` slack 透传块 → `build_project_channel_wires_slack_policies` 子测试红而 `Dedup` 仍绿。三层（gate、dedup、`BuildProjectChannel` 透传）各自独立承重证实。
  5. **合入后 `dev` 主树 smoke**：`go test -tags fts5 ./pkg/channel`（`ok` 2.514s）与 `./pkg/config`（`ok` 1.385s）全绿；`plans/` 外工作区干净。
- **运维与 Maintenance 披露（执行器 NOTES 与计划一致）**：
  - 存量 Slack 安装升级后默认 `dm_policy`/`group_policy` 均为 `allowlist` 且名单为空 → DM 与频道入站默认全拒（返回 HTTP 200 `{"ok":true}` 不引发 Slack 重投，写 `slack inbound from a sender the allowlist refuses` warn 日志）；需配置名单或显式 `open`。
  - 渠道配置在 state DB JSON（`ParseChannelsSectionJSON` → `NormalizeChannels` → env 展开），不在 `forebrain.yaml`；名单优先通过 JSON API 或直接写 state DB JSON 数组配置（勿用有 `[]string` 字符串化缺陷的 Web 弹窗）。
  - 路由：`im`→DM、`channel`/`group`/`mpim`→Group，空 `channel_type` 按 trim 后 `D` 前缀兜底、未知非空拒；非空 `subtype`（含 `file_share`）与 `bot_id` 跳过；空 sender 恒拒；空 policy 由 `senderAllowed` fail-closed。
  - `seenMsg` 为进程内最近 5 分钟 HMAC 通过且进入 gate 的 `event_id` 去重窗口，不防进程重启后的重投、不跨进程共享；锁不跨 `PublishInbound`。
  - 只报告未修相邻项：Web `ChannelEditDialog.vue:82,100` 把 `[]string` 存成字符串的既有缺陷；其余 9 个未接 `senderAllowed` 的入站适配器（`bluebubbles`、`http_bridge`、`ws_bridge`、`whatsapp`、`homeassistant`、`wecom`、`signal`、`email`、`sms`）。
