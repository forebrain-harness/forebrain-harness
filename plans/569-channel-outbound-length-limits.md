# Plan 569: 渠道出站长回复按平台上限分段发送，不再整条丢失或被按字面量截断

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step, applying the
> `BEGIN NEWFILE` / `BEGIN EDIT` blocks in the exact Step order given below
> (within a Step, apply all blocks tagged with that Step's `group` before
> running the Step's Verify). For each `BEGIN EDIT` block, `Find` MUST occur
> EXACTLY ONCE in `path` (`strings.Count(content, find) == 1`); replace that one
> occurrence with `Replace with`. Do not hand-retype code outside the blocks.
> Run every verification command and confirm the expected result before moving
> to the next Step. If any STOP condition occurs, stop and report — do not
> improvise. The advisor maintains `plans/README.md` and this plan file; never
> edit them.
>
> **Drift check (run first, in your assigned worktree)**: run this first POSIX `/bin/sh` block — its two `git` commands must BOTH print nothing:
> ```bash
> git diff --stat 002ae1f2 -- pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go pkg/channel/telegram.go pkg/channel/telegram_test.go pkg/channel/discord.go pkg/channel/discord_test.go pkg/channel/wecom.go pkg/channel/wecom_test.go
> git status --porcelain -- pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go pkg/channel/telegram.go pkg/channel/telegram_test.go pkg/channel/discord.go pkg/channel/discord_test.go pkg/channel/wecom.go pkg/channel/wecom_test.go
> ```
> Then run this POSIX `/bin/sh` block:
> ```bash
> test ! -e pkg/channel/outbound_text.go &&
> test ! -e pkg/channel/outbound_text_test.go &&
> test "$(grep -c 'wecomTruncateUTF8(o.Text, 2048)' pkg/channel/wecom.go)" = "1" &&
> test -z "$(grep -rn 'func splitOutboundText' pkg/channel)" &&
> test -z "$(grep -rnE 'DeliverOutboundChunksLongText|DeliverOutboundChunksByByteBudget' pkg/channel)"
> ```
> Expected: exit 0. Also confirm every Step 1 `Find` string occurs exactly once in its target file
> before editing anything. Record `git rev-parse HEAD` at work start as your start base SHA and paste
> its full 40 lowercase hex characters literally into the Step 5 block where instructed.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW
- **Depends on**: none（排在用户给定顺序的最后；此前所有计划与本计划 8 个文件零交集）
- **Category**: bug
- **Planned at**: commit `002ae1f2`, 2026-12-30（原稿 `26983161`；刷新时 6 个既有 in-scope 文件相对 `26983161` 源码漂移为 0，`outbound_text*.go` 尚不存在）

## Why this matters

三个渠道的出站把整段回答一次交给平台 API，没有任何长度切分：

- Telegram `sendMessage` 上限 **4096 个 UTF-16 码元**（不是 rune 数，1 个 emoji 算 2 个码元）——超长整条被 400 拒收，用户什么都收不到；
- Discord `content` 上限 **2000 个 Unicode 字符（rune 计）**——超长整条被拒收；
- 企微 `text.content` 上限是 **2048 字节**，而现有 `wecomTruncateUTF8(s, max)` 把 `max` 当成 **rune 数**
  （`rs := []rune(strings.TrimSpace(s))`、超了截 `rs[:max]`）：
  - 900 个常用汉字 = 900 runes（`< 2048` rune 上限，不截）= 2700 字节（`> 2048` 字节上限）→ 被企微接口拒收（`errcode != 0`），用户收不到；
  - 4500 个 ASCII 字符 = 4500 runes → 被静默截成 2048 runes（2048 字节）返回 `err == nil`，后 2452 个字符**无声丢失**，用户只看到半截回答。

发送失败在 `pkg/gateway/server.go` 的出站路径只写一行 `slog.Error("channel outbound", ...)`，回合已经落盘，
用户侧没有失败回执。修法：在 `pkg/channel` 加一个纯函数 `splitOutboundText(text, limit, weight)` 按平台单位权重切分，
三个适配器按各自上限**顺序**逐段发送（保消息先后顺序，不重排）；企微从「按 rune 截断」改为「按 UTF-8 字节切分逐段全发」。

本刷新稿相对原稿修正的关键点（全部由源码与既有测试证实）：
1. 原稿三处 `-run 'A\|B'` 使用 RE2 字面量 `\|` 导致**零用例假绿**；Done 里 `go test` 漏 `-tags fts5`/`CGO_ENABLED=1`。本稿所有含竖线的 `go test -run` 只放在正代码块里给（Markdown 表格单元内不放正则竖线转义副本），所有 grep 或关系显式用 `grep -E`。
2. 原稿 `空串返回 nil` + 调用方直接 `for` 会跳过发送并返回 `nil`：既有 `TestWeComDeliverOutbound` 在空 `Text` 下
   依赖恰好一次 `wecomMarshalJSON` 调用（`wecom_test.go:258` 注入 marshal error）和一次 HTTP 请求（`:269` 设
   `wecomAPIBase = "://bad"` 期望请求错误）——空串必须切成**恰好 1 个空块 `[]string{""}`** 以保持既有行为。
3. 原稿「900 个汉字断言调用 >= 3 次」算数错误：900×3=2700 字节，`ceil(2700/2048)=2`，新实现只会切 2 块（首块 682 字=2046B）。
   要精确得 3 块应取 1400 个汉字（4200B，切为 2046B / 2046B / 108B 三块，块内 rune 数 682/682/36）。
4. 原稿 Step 3 把「一并改掉」误写成了「一并改坏」；真实引用 `wecomTruncateUTF8` 的只有 `wecom.go` 的 `DeliverOutbound`
   与 `wecom_test.go` 中 `TestWeComCryptoAndHelpers` 内的三行断言——删除函数时必须同步删这三行测试断言（其余断言保留），
   并放在 Step 4 与生产删除同批进行（Step 1 红测不动它，保证基线可编译）。
5. 换行软切窗口按**累计权重**定义；下文完整参考实现已在 180 万个随机性质用例上验证拼接恒等、非超重块严格不超预算、终止性。
6. 企微发送保留 `wecomMarshalJSON(payload)` 测试接缝，`token` 在循环外只取一次；每块用闭包包住发送使 `defer resp.Body.Close()`
   每块返回即执行（不跨块累积打开响应体）。Discord 同理用闭包包住 POST。不新增不可达状态的防御分支（保留 Discord 原有 `raw, _ := json.Marshal`）。
7. 三个 API base（`telegramAPIBase`/`discordAPIBase`/`wecomAPIBase`）都是包级可变 `var`：新测试**一律不加 `t.Parallel()`**，每子测试自起 server 并用 cleanup 恢复全局。

## Current state

已在 `002ae1f2` 逐字核对（Step 2/3/4 的 `Find` 块就是从这些原文逐字提取的）：

- `pkg/channel/telegram.go:85-98`：`DeliverOutbound` 构造含 `strings.TrimSpace(o.Text)` 的 payload 后直接 `return t.callTelegramAPI(ctx, "sendMessage", payload, nil)`。`strings` 已 import；`callTelegramAPI` 在非 2xx 时返回 `fmt.Errorf("telegram api status=%d body=%s", ...)`，对 `out == nil` 不解析响应体。
- `pkg/channel/discord.go:97-121`：`DeliverOutbound` 拼 `url := discordAPIBase + "/channels/" + channelID + "/messages"`，单发一次 POST，`discordAPIBase` 是 `var`，`bytes`/`json`/`http`/`io`/`strings`/`fmt` 均已 import。
- `pkg/channel/wecom.go`：import 段末尾（`:20-24`）为：
  ```go
  	"strings"
  	"sync"
  	"time"
  )

  type WeComConfig struct {
  ```
  `DeliverOutbound` 从 `token, err := w.getAccessToken(ctx)` 到函数尾的完整原文在 Step 4 的 `Find` 块中原样给出；待删 `wecomTruncateUTF8`（`:354-362`）与 `type WXBizMsgCrypt struct {` 相邻的原文也在 Step 4 `Find` 块中。

测试夹具事实：
- `testutil.NewLocalServer` 在 `telegram_test.go`、`discord_test.go`、`wecom_test.go` 均已 import；
  三个文件都已有 `context`、`encoding/json`、`net/http`、`strings`、`testing`；`telegram_test.go` 与 `discord_test.go` 还已有 `sync/atomic`（下文用 `atomic.Int32` 的那处只在 `discord_test.go` 用，另两处用 channel 传递无需 `sync`），`wecom_test.go` 不需要 `sync/atomic`。
- 插入锚点唯一性：`func TestPollOnce(t *testing.T) {`、`func TestConnectAndRead(t *testing.T) {`、`func TestWeComGetAccessToken(t *testing.T) {` 各自在对应测试文件中恰好出现 1 次。
- `resetWeComGlobals(t)`（`wecom_test.go:524`）重置 `wecomAPIBase`/`wecomMarshalJSON` 并自行注册 `t.Cleanup`，无需重复 cleanup。
- 架构规则 `pkg/architecture/cache_test.go:1585` `TestTestFilesCorrespondToProductionFiles` 检查「每个声明了 Test 入口的 `_test.go` 旁边必须有同名去 `_test` 的 `.go`」；下划线文件名合法（同包已有 `inbound_auth.go` / `inbound_auth_test.go`）。`outbound_text.go` 配对 `outbound_text_test.go` 满足规则，不存在「不允许下划线」的改名 fallback 需求。

## Commands you will need

每条 `go` 命令都自带环境前缀（shell 工具跨调用不保证保留 `export`）；`GOTMPDIR` 指到 worktree 外的私有目录，
`FOREBRAIN_HOME` 用新建 scratch 目录。Go `-run` 用 RE2，或关系写正则内竖线（如 `'^Test(A|B)$'`），**绝不写反斜杠加竖线**。
Shell 工具默认 `/bin/sh`：所有验证代码块只使用 POSIX `/bin/sh` 语法（无 `<(...)`、无跨调用变量依赖）。
`-v` 下核对行首 `--- PASS:`（顶层层级）数量，`^--- PASS: ` 只匹配行首无缩进的顶层 PASS。

| Purpose | Command（在 worktree 根目录执行） | Expected on success |
|---|---|---|
| gofmt | `gofmt -l pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go pkg/channel/telegram.go pkg/channel/telegram_test.go pkg/channel/discord.go pkg/channel/discord_test.go pkg/channel/wecom.go pkg/channel/wecom_test.go` | 无输出，exit 0 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/channel` | exit 0 |
| splitter 单测 | 见表下「splitter 单测命令」代码块 | 1 个顶层 `--- PASS: TestSplitOutboundText`（9 个子测试 PASS），0 FAIL，无 `no tests to run` |
| 三个适配器新回归测试 | 见表下「适配器新回归测试命令」代码块 | 修复前：3 个指定顶层 FAIL、0 顶层 PASS；修复后：3 个指定顶层 PASS、0 FAIL |
| 渠道聚焦回归 | 见表下「渠道聚焦回归命令」代码块 | 13 个行首 `--- PASS:`、0 行首 `--- FAIL:`，exit 0 |
| 全包测试 | 见表下「全包与 race 聚焦命令」代码块第 1 条 | `ok ... pkg/channel`，exit 0 |
| race 聚焦 | 见表下「全包与 race 聚焦命令」代码块第 2 条 | `ok ... pkg/channel`，exit 0 |
| 架构守卫 | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"; FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok ... pkg/architecture` |

下面所有代码块都是完整可直接复制到 `/bin/sh` 的独立片段（每条自带环境前缀，无跨块状态依赖）。

splitter 单测命令：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^TestSplitOutboundText$' -count=1 -v
```

适配器新回归测试命令（只选 3 个新顶层测试函数）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^Test(TelegramDeliverOutboundChunksLongText|DiscordDeliverOutboundChunksLongText|WeComDeliverOutboundChunksByByteBudget)$' -count=1 -v
```
Step 1（改任何生产代码前）期望：exit 1，行首 `--- FAIL:` 恰好 3 个
（`TestTelegramDeliverOutboundChunksLongText`、`TestDiscordDeliverOutboundChunksLongText`、`TestWeComDeliverOutboundChunksByByteBudget`），
行首 `--- PASS:` 为 **0**（顶层 0 PASS；子测试 PASS 有缩进，不计入行首 `^--- PASS: `），且失败原因是 `t.Fatalf` 断言而不是
`build failed`/`undefined:`/`cannot find`。建议落日志核对计数（下面代码块是完整模板，可整条执行并返回计数）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
log=$(mktemp /private/tmp/fb-569-red.XXXXXX)
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^Test(TelegramDeliverOutboundChunksLongText|DiscordDeliverOutboundChunksLongText|WeComDeliverOutboundChunksByByteBudget)$' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
cat "$log"
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
```
判据：Step 1 期望 `rc=1 top_pass=0 top_fail=3`；全部实现后同一命令期望 `rc=0 top_pass=3 top_fail=0`。

渠道聚焦回归命令（精确选 13 个既有+新增顶层测试，不选 Telegram/Discord 其他无关测试）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
log=$(mktemp /private/tmp/fb-569-focus.XXXXXX)
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^Test(TelegramDeliverOutbound|DiscordDeliverOutbound|WeCom|SplitOutboundText)' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
tail -n 5 "$log"
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "13" && test "$fail_n" = "0"
```
13 个顶层构成核对（advisor 已用 `grep -c '^func TestWeCom' pkg/channel/wecom_test.go` 核实既有 `TestWeCom` 函数恰为 7 个）：
WeCom 既有 7 + 新增 1 = 8，Telegram `TestTelegramDeliverOutbound` 前缀下既有 1 + 新增 1 = 2，Discord 同理 2，加 `TestSplitOutboundText` 1 → 共 13。若运行结果不是 13，STOP 检查是否正则误选了其他测试（不要改期望数字蒙混过关）。

全包与 race 聚焦命令（逐条执行，各自独立可用）：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -count=1
```
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 ./pkg/channel -run '^Test(TelegramDeliverOutbound|DiscordDeliverOutbound|WeCom|SplitOutboundText)' -count=1
```
两条都期望 exit 0、末尾 `ok ... pkg/channel`。

## Scope

**In scope**（只改/新建这 8 个文件）：
- `pkg/channel/outbound_text.go`（新建）
- `pkg/channel/outbound_text_test.go`（新建）
- `pkg/channel/telegram.go`
- `pkg/channel/telegram_test.go`
- `pkg/channel/discord.go`
- `pkg/channel/discord_test.go`
- `pkg/channel/wecom.go`
- `pkg/channel/wecom_test.go`

**Out of scope**（即使看起来相关也不改）：
- `pkg/gateway/server.go` 的出站失败处理（不加回执、不加重试、不改并发派发）。
- 其他渠道适配器（whatsapp/signal/mattermost/matrix/feishu/weixin/dingtalk 等）：Step 5 只 grep 列出仍整段发送者写进报告，不改代码。
- `Outbound` 结构（不加字段）；`callTelegramAPI`、`getAccessToken`、三个 `Start`/`poll` 逻辑；任何配置字段。
- `plans/`、`plans/README.md`、`.git/` 下任何文件（含 `.git/info/exclude`）以及架构 fan-out 预算文件（本改动不新增跨包 import，fan-out 不变）。

## Git workflow

- 你由 dispatch 放进 `.worktrees/569-channel-outbound-length-limits`、分支 `569-channel-outbound-length-limits`
  （以 dispatch 给出的实际 worktree/分支为准）；不要自己创建、重命名或切换 worktree/分支。
- **Bootstrap（在任何 `go test`/`go vet` 前执行）**：
  `.gitignore` 中 `third_party/libtokenizers/`、`third_party/pdfium/` 带尾斜杠，只忽略真实目录（fresh clone 里顶层 symlink 会变成 `??`）；
  `third_party/silk` 是 tracked 目录绝不能往里 symlink；主目录 `libtokenizers` 内还可能有遗留自指 symlink，只链明确平台子目录：

  ```bash
  MAIN=/Users/doudou/workspace/unionj-cloud/forebrain-harness
  mkdir -p third_party/libtokenizers third_party/pdfium pkg/gateway
  for sub in libtokenizers pdfium; do
    for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
      if [ -d "$MAIN/third_party/$sub/$p" ]; then ln -sfn "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"; fi
    done
  done
  test -d third_party/silk
  rm -rf pkg/gateway/dist && cp -R "$MAIN/pkg/gateway/dist" pkg/gateway/dist
  test -z "$(git status --porcelain)"
  ```
  期望整个代码块 exit 0（最后一条确认 gitignored 引导产物不污染 `git status`）。

- 建议 3–4 个逻辑提交（例如 Step 1 红测保留好运行证据后与实现分 3 个逻辑提交：切分函数+测试、Telegram/Discord、WeCom；顺序先跑完红测再改任何生产代码即可，提交边界可在红绿验证后按逻辑划分）。
  提交规则与 `CONTRIBUTING.md` / `scripts/check-commit-message.sh` 对齐：
  - 标题 conventional commit（type 限定 `fix` 等白名单、scope 小写、冒号后小写开头、≤100 字符、句尾无点），例如
    `fix(channel): split telegram and discord outbound messages within platform limits`、`fix(channel): send wecom outbound text in utf8 byte-budgeted chunks`。
  - `Executed-by:` 写**本次执行器自己 UI footer 的 `Model@Effort`**（禁止内部 model id 如 `kmodel`）。本次 advisor 派发记录的执行器显示模型为 `qoqo/Kimi-K3.2-Flash`、runtime effort 为 `max`（即 `Executed-by: qoqo/Kimi-K3.2-Flash@max`）；若你自身可见 UI footer 不同，以自身 UI footer 的 Model 与 Effort 原值为准。
  - `check-commit-message.sh` 不查 `Signed-off-by` 且本仓未安装 `commit-msg` hook。必须用同一份消息文件完成「校验 + 提交」，并提交后核对 signoff。每次提交用下面自包含 POSIX 模板（替换标题/正文/`git add` 显式路径；**只 add in-scope 文件，严禁 `git add -A`/`git add .`**）：

  ```bash
  msg=$(mktemp /private/tmp/fb-569-commit.XXXXXX)
  cat > "$msg" <<'EOF'
fix(channel): add shared weighted outbound text splitter

Add splitOutboundText with weight-budgeted hard and newline cuts and its unit
tests before wiring it into channel adapters.

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF
  scripts/check-commit-message.sh "$msg" || { rm -f "$msg"; exit 1; }
  git add pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go || { rm -f "$msg"; exit 1; }
  git commit -s -F "$msg" || { rm -f "$msg"; exit 1; }
  rm -f "$msg"
  body=$(git log -1 --format=%B)
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:')" = "1" &&
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:')" = "1" &&
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$')" = "1"
  ```
- 不要 push、不要 merge、不要 rebase，不要改 `plans/` 或 `.git/info/exclude`。每个前台 shell 调用控制在 3 分钟内。

## Steps

### Step 1: 先只加三个适配器级行为回归测试并跑出真红（不改任何生产代码）

应用下面 3 个 `group=s1` 的 `EDIT` 块（只改 3 个测试文件，使用它们已有的 import 与既有入口 `DeliverOutbound`，
在旧生产代码上完整编译通过；**绝不加 `t.Parallel()`**）。应用后可跑 `gofmt -l` 这三个测试文件确认无格式输出。

为什么这是行为红而非编译红/假绿：三个测试只调用基线已有的 `NewTelegram`/`NewDiscord`/`NewWeCom` 与 `DeliverOutbound`。
在基线上 Telegram 9000 字与 emoji 用例被 fake server 按平台规则 400 拒收而返回 error、Discord 超长被 fake 按 2000 rune 上限
拒绝而返回 error、WeCom 4200B 被拒收（且 4500 ASCII 会被静默截成 2048 字节 1 块），因此 3 个顶层测试全部因业务断言失败（exit 1），而非缺函数编译失败。

<!-- BEGIN EDIT id=s1-telegram-test path=pkg/channel/telegram_test.go group=s1 -->
Find:
```go
func TestPollOnce(t *testing.T) {
```
Replace with:
```go
func TestTelegramDeliverOutboundChunksLongText(t *testing.T) {
	utf16Units := func(s string) int {
		n := 0
		for _, r := range s {
			if r > 0xFFFF {
				n += 2
			} else {
				n++
			}
		}
		return n
	}
	cases := []struct {
		name      string
		input     string
		wantCount int
	}{
		{name: "9000 ascii becomes three posts", input: strings.Repeat("a", 9000), wantCount: 3},
		{name: "supplementary emoji counted as two utf16 units", input: strings.Repeat("🙂", 3000), wantCount: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := telegramAPIBase
			t.Cleanup(func() { telegramAPIBase = orig })
			payloads := make(chan map[string]any, 32)
			srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode body: %v", err)
					rw.WriteHeader(http.StatusBadRequest)
					return
				}
				payloads <- body
				text, _ := body["text"].(string)
				if utf16Units(text) > 4096 {
					rw.WriteHeader(http.StatusBadRequest)
					_, _ = rw.Write([]byte(`{"ok":false,"description":"message text is too long"}`))
					return
				}
				_, _ = rw.Write([]byte(`{"ok":true}`))
			}))
			defer srv.Close()
			telegramAPIBase = srv.URL + "/bot"

			err := NewTelegram(TelegramConfig{BotToken: "token"}).DeliverOutbound(context.Background(), Outbound{SessionID: " 123:456 ", Text: tc.input})
			if err != nil {
				t.Fatalf("DeliverOutbound returned error on valid long text: %v", err)
			}
			got := make([]map[string]any, 0, len(payloads))
			for range len(payloads) {
				got = append(got, <-payloads)
			}
			if len(got) != tc.wantCount {
				t.Fatalf("sendMessage calls = %d, want %d", len(got), tc.wantCount)
			}
			var sb strings.Builder
			for i, p := range got {
				txt, _ := p["text"].(string)
				if txt == "" || utf16Units(txt) > 4096 {
					t.Fatalf("chunk %d utf16 units = %d (empty=%v)", i, utf16Units(txt), txt == "")
				}
				sb.WriteString(txt)
				rid, hasReply := p["reply_to_message_id"]
				if i == 0 {
					if !hasReply || rid.(float64) != 456 {
						t.Fatalf("first chunk missing reply_to_message_id=456: %v", p)
					}
				} else if hasReply {
					t.Fatalf("chunk %d must not carry reply_to_message_id: %v", i, p)
				}
			}
			if sb.String() != tc.input {
				t.Fatalf("joined chunks differ from input: got %d runes, want %d", len([]rune(sb.String())), len([]rune(tc.input)))
			}
		})
	}
}

func TestPollOnce(t *testing.T) {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-discord-test path=pkg/channel/discord_test.go group=s1 -->
Find:
```go
func TestConnectAndRead(t *testing.T) {
```
Replace with:
```go
func TestDiscordDeliverOutboundChunksLongText(t *testing.T) {
	t.Run("4500 ascii runes become three posts", func(t *testing.T) {
		orig := discordAPIBase
		t.Cleanup(func() { discordAPIBase = orig })
		contents := make(chan string, 16)
		srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
				rw.WriteHeader(http.StatusBadRequest)
				return
			}
			content, _ := body["content"].(string)
			contents <- content
			if len([]rune(content)) > 2000 {
				http.Error(rw, "content too long", http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{}`))
		}))
		defer srv.Close()
		discordAPIBase = srv.URL

		input := strings.Repeat("a", 4500)
		if err := NewDiscord(DiscordConfig{BotToken: "token"}).DeliverOutbound(context.Background(), Outbound{SessionID: " C1 ", Text: input}); err != nil {
			t.Fatalf("DeliverOutbound error: %v", err)
		}
		got := make([]string, 0, len(contents))
		for range len(contents) {
			got = append(got, <-contents)
		}
		if len(got) != 3 || strings.Join(got, "") != input {
			t.Fatalf("chunks = %d, want 3 with exact join", len(got))
		}
		for i, c := range got {
			if n := len([]rune(c)); n == 0 || n > 2000 {
				t.Fatalf("chunk %d rune count = %d", i, n)
			}
		}
	})

	t.Run("cjk counted by runes not bytes", func(t *testing.T) {
		orig := discordAPIBase
		t.Cleanup(func() { discordAPIBase = orig })
		contents := make(chan string, 16)
		srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode body: %v", err)
				rw.WriteHeader(http.StatusBadRequest)
				return
			}
			content, _ := body["content"].(string)
			contents <- content
			if len([]rune(content)) > 2000 {
				http.Error(rw, "content too long", http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{}`))
		}))
		defer srv.Close()
		discordAPIBase = srv.URL

		input := strings.Repeat("汉", 2100)
		if err := NewDiscord(DiscordConfig{BotToken: "token"}).DeliverOutbound(context.Background(), Outbound{SessionID: "C1", Text: input}); err != nil {
			t.Fatalf("DeliverOutbound error: %v", err)
		}
		got := make([]string, 0, len(contents))
		for range len(contents) {
			got = append(got, <-contents)
		}
		if len(got) != 2 || strings.Join(got, "") != input {
			t.Fatalf("cjk chunks = %d, want 2 with exact join", len(got))
		}
	})

	t.Run("stops after first failed chunk", func(t *testing.T) {
		orig := discordAPIBase
		t.Cleanup(func() { discordAPIBase = orig })
		var calls atomic.Int32
		srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			n := calls.Add(1)
			content, _ := body["content"].(string)
			if n == 2 || len([]rune(content)) > 2000 {
				http.Error(rw, "boom", http.StatusBadGateway)
				return
			}
			rw.WriteHeader(http.StatusOK)
			_, _ = rw.Write([]byte(`{}`))
		}))
		defer srv.Close()
		discordAPIBase = srv.URL

		err := NewDiscord(DiscordConfig{BotToken: "token"}).DeliverOutbound(context.Background(), Outbound{SessionID: "C1", Text: strings.Repeat("a", 4500)})
		if err == nil || !strings.Contains(err.Error(), "discord send status=502") {
			t.Fatalf("expected discord send status=502 error, got %v", err)
		}
		if n := calls.Load(); n != 2 {
			t.Fatalf("POST calls = %d, want 2 (stop immediately after failed chunk 2)", n)
		}
	})
}

func TestConnectAndRead(t *testing.T) {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-wecom-test path=pkg/channel/wecom_test.go group=s1 -->
Find:
```go
func TestWeComGetAccessToken(t *testing.T) {
```
Replace with:
```go
func TestWeComDeliverOutboundChunksByByteBudget(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantCount int
	}{
		{name: "1400 CJK runes split into three byte-budgeted messages", input: strings.Repeat("汉", 1400), wantCount: 3},
		{name: "4500 ascii runes are not silently truncated", input: strings.Repeat("x", 4500), wantCount: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetWeComGlobals(t)
			contents := make(chan string, 32)
			srv := testutil.NewLocalServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/cgi-bin/message/send" || r.URL.Query().Get("access_token") != "tok" {
					t.Errorf("unexpected request path=%s rawQuery=%s", r.URL.Path, r.URL.RawQuery)
					rw.WriteHeader(http.StatusNotFound)
					return
				}
				var body struct {
					ToUser  string `json:"touser"`
					MsgType string `json:"msgtype"`
					AgentID int    `json:"agentid"`
					Text    struct {
						Content string `json:"content"`
					} `json:"text"`
					Safe int `json:"safe"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("decode send body: %v", err)
					_ = json.NewEncoder(rw).Encode(map[string]any{"errcode": 500, "errmsg": "bad json"})
					return
				}
				contents <- body.Text.Content
				if body.ToUser != "user" || body.MsgType != "text" || body.AgentID != 42 || body.Safe != 0 {
					t.Errorf("unexpected payload fields: %+v", body)
				}
				if len(body.Text.Content) > 2048 {
					_ = json.NewEncoder(rw).Encode(map[string]any{"errcode": 84007, "errmsg": "content too long"})
					return
				}
				_ = json.NewEncoder(rw).Encode(map[string]any{"errcode": 0})
			}))
			defer srv.Close()
			wecomAPIBase = srv.URL

			w := NewWeCom(WeComConfig{Enabled: true, CorpID: "corp", CorpSecret: "sec", AgentID: 42})
			w.accessToken = "tok"
			w.tokenExpires = time.Now().Add(time.Hour)
			if err := w.DeliverOutbound(context.Background(), Outbound{SessionID: "corp:user", Text: tc.input}); err != nil {
				t.Fatalf("DeliverOutbound returned error: %v", err)
			}
			got := make([]string, 0, len(contents))
			for range len(contents) {
				got = append(got, <-contents)
			}
			if len(got) != tc.wantCount || strings.Join(got, "") != tc.input {
				t.Fatalf("chunks = %d (want %d), joined runes = %d (want %d)", len(got), tc.wantCount, len([]rune(strings.Join(got, ""))), len([]rune(tc.input)))
			}
			for i, c := range got {
				if c == "" || len(c) > 2048 {
					t.Fatalf("chunk %d byte len = %d, want 1..2048", i, len(c))
				}
			}
		})
	}
}

func TestWeComGetAccessToken(t *testing.T) {
```
<!-- END EDIT -->

**Verify（红测）**：执行上方「适配器新回归测试命令」下面的**计数模板代码块**（含 `log=$(mktemp ...)`、`rc=$?` 和最后一行 `echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"`）→
期望最后打印 `rc=1 top_pass=0 top_fail=3`，输出无 `build failed` / `undefined:` / `cannot find`。若不满足，STOP 报告实际输出，不要改生产代码。

### Step 2: 新建纯切分函数与它的边界单测（尚未接适配器，包始终可编译）

应用下面 2 个 `group=s2` 的 `BEGIN NEWFILE` 块（创建两个新文件，内容逐字使用围栏内全文）。
设计保证：
- `text == ""` 返回 `[]string{""}`（保既有单次发送/报错行为）。
- `limit <= 0` 归一化为 `1`；`weight == nil` 或返回 `<=0` 的权重按 1 处理。
- 每个 chunk 非空；除「单个 rune 权重本身超过 limit」独立成块外，块内权重和恒 `<= limit`。
- 候选块 `[start, end)` 按贪心权重装满；在候选块内找累计权重达到 `(limit*3)/4` 之后的最后一个 `\n`，找到则在它之后切（`\n` 留在前一块），否则在 `end` 硬切。`strings.Join(chunks, "") == text` 恒成立。
- 时间 O(n)、额外 rune 切片 O(n)：每块两个扫描区间不重叠，所有块合计每 rune 只被扫常数次。

<!-- BEGIN NEWFILE path=pkg/channel/outbound_text.go group=s2 -->
```go
package channel

// splitOutboundText cuts text into chunks that each weigh at most limit, where
// weight reports how much one rune costs in the platform's unit (a Telegram
// UTF-16 code unit, a Discord character, a WeCom UTF-8 byte). It prefers to cut
// after a newline in the trailing quarter of a chunk's weight budget so a
// paragraph is not torn in half, while leaving the newline in the earlier chunk.
// Concatenating the returned chunks always reproduces text exactly. Empty text
// yields one empty chunk so callers preserve their single-send behavior.
func splitOutboundText(text string, limit int, weight func(rune) int) []string {
	if text == "" {
		return []string{""}
	}
	if limit <= 0 {
		limit = 1
	}
	if weight == nil {
		weight = func(rune) int { return 1 }
	}
	runes := []rune(text)
	var chunks []string
	for start := 0; start < len(runes); {
		end, total := start, 0
		for end < len(runes) {
			rw := weight(runes[end])
			if rw <= 0 {
				rw = 1
			}
			if end > start && total+rw > limit {
				break
			}
			total += rw
			end++
			if total >= limit {
				break
			}
		}
		cut := end
		softMin := (limit * 3) / 4
		prefixWeight := 0
		for k := start; k < end; k++ {
			rw := weight(runes[k])
			if rw <= 0 {
				rw = 1
			}
			prefixWeight += rw
			if runes[k] == '\n' && prefixWeight >= softMin {
				cut = k + 1
			}
		}
		chunks = append(chunks, string(runes[start:cut]))
		start = cut
	}
	return chunks
}
```
<!-- END NEWFILE -->

<!-- BEGIN NEWFILE path=pkg/channel/outbound_text_test.go group=s2 -->
```go
package channel

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitOutboundText(t *testing.T) {
	runeWeight := func(rune) int { return 1 }
	utf16Weight := func(r rune) int {
		if r > 0xFFFF {
			return 2
		}
		return 1
	}
	byteWeight := func(r rune) int { return utf8.RuneLen(r) }

	t.Run("empty yields one empty chunk", func(t *testing.T) {
		if got := splitOutboundText("", 10, runeWeight); !reflect.DeepEqual(got, []string{""}) {
			t.Fatalf("empty chunks = %#v, want []string{\"\"}", got)
		}
	})
	t.Run("short and exact limit stay one chunk", func(t *testing.T) {
		for _, s := range []string{"abcd", "abcde"} {
			if got := splitOutboundText(s, 5, runeWeight); !reflect.DeepEqual(got, []string{s}) {
				t.Fatalf("split(%q, 5) = %#v, want one chunk", s, got)
			}
		}
	})
	t.Run("limit plus one splits in two", func(t *testing.T) {
		if got := splitOutboundText("abcdef", 5, runeWeight); !reflect.DeepEqual(got, []string{"abcde", "f"}) {
			t.Fatalf("got %#v", got)
		}
	})
	t.Run("hard cut without newline", func(t *testing.T) {
		if got := splitOutboundText("abcdefghij", 4, runeWeight); !reflect.DeepEqual(got, []string{"abcd", "efgh", "ij"}) {
			t.Fatalf("got %#v", got)
		}
	})
	t.Run("utf16 weights", func(t *testing.T) {
		in := strings.Repeat("🙂", 5)
		got := splitOutboundText(in, 4, utf16Weight)
		if !reflect.DeepEqual(got, []string{"🙂🙂", "🙂🙂", "🙂"}) {
			t.Fatalf("utf16 chunks = %#v", got)
		}
	})
	t.Run("utf8 byte weights never split a rune", func(t *testing.T) {
		in := strings.Repeat("汉", 5)
		got := splitOutboundText(in, 8, byteWeight)
		if !reflect.DeepEqual(got, []string{"汉汉", "汉汉", "汉"}) {
			t.Fatalf("byte chunks = %#v", got)
		}
		for _, c := range got {
			if !utf8.ValidString(c) || len(c) > 8 {
				t.Fatalf("invalid or over-budget byte chunk %q (%d bytes)", c, len(c))
			}
		}
	})
	t.Run("newline in trailing quarter cuts after newline", func(t *testing.T) {
		if got := splitOutboundText("aaa\nbbbbbb", 6, runeWeight); !reflect.DeepEqual(got, []string{"aaa\n", "bbbbbb"}) {
			t.Fatalf("newline chunks = %#v", got)
		}
	})
	t.Run("overweight rune is alone and terminates", func(t *testing.T) {
		if got := splitOutboundText("a🙂b", 1, utf16Weight); !reflect.DeepEqual(got, []string{"a", "🙂", "b"}) {
			t.Fatalf("overweight chunks = %#v", got)
		}
	})
	t.Run("nil weight and nonpositive limit fall back safely", func(t *testing.T) {
		if got := splitOutboundText("汉🙂a", 2, nil); !reflect.DeepEqual(got, []string{"汉🙂", "a"}) {
			t.Fatalf("nil weight chunks = %#v", got)
		}
		if got := splitOutboundText("ab", 0, nil); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("zero limit chunks = %#v", got)
		}
	})
}
```
<!-- END NEWFILE -->

**Verify**：`gofmt -l pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go` → 无输出；再跑 `splitter 单测命令` 代码块 → 1 个行首 `--- PASS: TestSplitOutboundText`、0 行首 `--- FAIL:`（9 个子测试全 PASS）。

### Step 3: Telegram 与 Discord 改用 `splitOutboundText` 逐段顺序发送

应用 2 个 `group=s3` 的 `EDIT` 块。保持细节：Telegram `reply_to_message_id` 只放第 0 块、沿用 `callTelegramAPI`；
Discord 闭包内保留原 `raw, _ := json.Marshal(payload)`、`Authorization`/`Content-Type` 头、1024 字节错误体截断与
`discord send status=%d body=%s` 错误格式，`defer resp.Body.Close()` 在闭包内按块释放。

<!-- BEGIN EDIT id=s3-telegram path=pkg/channel/telegram.go group=s3 -->
Find:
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
Replace with:
```go
func (t *Telegram) DeliverOutbound(ctx context.Context, o Outbound) error {
	chatID, replyTo := parseTelegramSession(o.SessionID)
	if chatID == "" {
		return fmt.Errorf("telegram session_id invalid")
	}
	chunks := splitOutboundText(strings.TrimSpace(o.Text), 4096, func(r rune) int {
		if r > 0xFFFF {
			return 2
		}
		return 1
	})
	for i, chunk := range chunks {
		payload := map[string]any{
			"chat_id": chatID,
			"text":    chunk,
		}
		if i == 0 && replyTo > 0 {
			payload["reply_to_message_id"] = replyTo
		}
		if err := t.callTelegramAPI(ctx, "sendMessage", payload, nil); err != nil {
			return err
		}
	}
	return nil
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s3-discord path=pkg/channel/discord.go group=s3 -->
Find:
```go
func (d *Discord) DeliverOutbound(ctx context.Context, o Outbound) error {
	channelID := strings.TrimSpace(parseDiscordSession(o.SessionID))
	if channelID == "" {
		return fmt.Errorf("discord session_id invalid")
	}
	url := discordAPIBase + "/channels/" + channelID + "/messages"
	payload := map[string]any{"content": strings.TrimSpace(o.Text)}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+strings.TrimSpace(d.cfg.BotToken))
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("discord send status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
```
Replace with:
```go
func (d *Discord) DeliverOutbound(ctx context.Context, o Outbound) error {
	channelID := strings.TrimSpace(parseDiscordSession(o.SessionID))
	if channelID == "" {
		return fmt.Errorf("discord session_id invalid")
	}
	url := discordAPIBase + "/channels/" + channelID + "/messages"
	post := func(content string) error {
		payload := map[string]any{"content": content}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bot "+strings.TrimSpace(d.cfg.BotToken))
		req.Header.Set("Content-Type", "application/json")
		resp, err := d.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			return fmt.Errorf("discord send status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		return nil
	}
	chunks := splitOutboundText(strings.TrimSpace(o.Text), 2000, func(rune) int { return 1 })
	for _, chunk := range chunks {
		if err := post(chunk); err != nil {
			return err
		}
	}
	return nil
}
```
<!-- END EDIT -->

**Verify**：在 worktree 根目录执行下面自包含 POSIX 块：
```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" GOTMPDIR="$(mktemp -d /private/tmp/fb-gotmp-569.XXXXXX)"
log=$(mktemp /private/tmp/fb-569-s3.XXXXXX)
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/channel -run '^Test(TelegramDeliverOutbound|DiscordDeliverOutbound)' -count=1 -v > "$log" 2>&1
rc=$?
pass_n=$(grep -c '^--- PASS: ' "$log")
fail_n=$(grep -c '^--- FAIL: ' "$log")
rm -f "$log"
echo "rc=$rc top_pass=$pass_n top_fail=$fail_n"
test "$rc" = 0 && test "$pass_n" = "4" && test "$fail_n" = "0"
```
期望打印 `rc=0 top_pass=4 top_fail=0` 且 exit 0。

### Step 4: 企微按字节切分全发，删 `wecomTruncateUTF8` 并移除其专属测试断言

按下面顺序应用全部 4 个 `group=s4` 的 `EDIT` 块（同一个 Step 内全部应用完再跑 Verify）：
- `token` 在循环外只取一次；每块 `sendChunk` 闭包内继续调 `wecomMarshalJSON(payload)`（不换 `json.Marshal`）、原 endpoint 拼接、原 payload 字段、原 decode 与 `wecom send failed errcode=%d errmsg=%s` 错误文本；不新增非 2xx 特判；
- 删除整个 `wecomTruncateUTF8`（`Find` 已含相邻 `type WXBizMsgCrypt struct {` 锚点，替换后只留一个空行）；
- 只删 `TestWeComCryptoAndHelpers` 里那三行 `wecomTruncateUTF8` 断言（含其后一个空行，替换后不留双空行），不动其余断言。

<!-- BEGIN EDIT id=s4-wecom-import path=pkg/channel/wecom.go group=s4 -->
Find:
```go
	"strings"
	"sync"
	"time"
)

type WeComConfig struct {
```
Replace with:
```go
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type WeComConfig struct {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-wecom-body path=pkg/channel/wecom.go group=s4 -->
Find:
```go
	token, err := w.getAccessToken(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"touser":  touser,
		"msgtype": "text",
		"agentid": w.cfg.AgentID,
		"text": map[string]string{
			"content": wecomTruncateUTF8(o.Text, 2048),
		},
		"safe": 0,
	}
	raw, err := wecomMarshalJSON(payload)
	if err != nil {
		return err
	}
	endpoint := wecomAPIBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var sendResp struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sendResp); err != nil {
		return err
	}
	if sendResp.ErrCode != 0 {
		return fmt.Errorf("wecom send failed errcode=%d errmsg=%s", sendResp.ErrCode, strings.TrimSpace(sendResp.ErrMsg))
	}
	return nil
}
```
Replace with:
```go
	token, err := w.getAccessToken(ctx)
	if err != nil {
		return err
	}
	sendChunk := func(content string) error {
		payload := map[string]any{
			"touser":  touser,
			"msgtype": "text",
			"agentid": w.cfg.AgentID,
			"text": map[string]string{
				"content": content,
			},
			"safe": 0,
		}
		raw, err := wecomMarshalJSON(payload)
		if err != nil {
			return err
		}
		endpoint := wecomAPIBase + "/cgi-bin/message/send?access_token=" + url.QueryEscape(token)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := w.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		var sendResp struct {
			ErrCode int    `json:"errcode"`
			ErrMsg  string `json:"errmsg"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&sendResp); err != nil {
			return err
		}
		if sendResp.ErrCode != 0 {
			return fmt.Errorf("wecom send failed errcode=%d errmsg=%s", sendResp.ErrCode, strings.TrimSpace(sendResp.ErrMsg))
		}
		return nil
	}
	chunks := splitOutboundText(strings.TrimSpace(o.Text), 2048, func(r rune) int { return utf8.RuneLen(r) })
	for _, chunk := range chunks {
		if err := sendChunk(chunk); err != nil {
			return err
		}
	}
	return nil
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-wecom-delete-truncate path=pkg/channel/wecom.go group=s4 -->
Find:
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

type WXBizMsgCrypt struct {
```
Replace with:
```go
type WXBizMsgCrypt struct {
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s4-wecom-test-cleanup path=pkg/channel/wecom_test.go group=s4 -->
Find:
```go
	if wecomTruncateUTF8(" abc ", 0) != "" || wecomTruncateUTF8(" abc ", 10) != "abc" || wecomTruncateUTF8("こんにちはさようなら", 2) != "こん" {
		t.Fatal("wecomTruncateUTF8 mismatch")
	}

```
Replace with:
```go
```
<!-- END EDIT -->

**Verify**：依次运行：
1. `test -z "$(grep -rn 'wecomTruncateUTF8' pkg)"` → exit 0。
2. `gofmt -l pkg/channel/wecom.go pkg/channel/wecom_test.go` → 无输出（若你的编辑器插入引入空行差异，仅允许 `gofmt -w` 本计划 in-scope 文件后 diff 检查只有空行归一，再重跑 grep）。
3. 跑「适配器新回归测试命令」代码块 → exit 0、3 个行首 `--- PASS:`、0 `--- FAIL:`；跑「渠道聚焦回归命令」代码块 → `rc=0 top_pass=13 top_fail=0` 且末尾 `test` 通过。

### Step 5: 全量门禁、边界 grep 与 scope/提交核对

1. 运行：表格里的 `gofmt`、`vet`、`splitter 单测命令`、`渠道聚焦回归命令`、`全包与 race 聚焦命令` 的两条独立代码块、`架构守卫`。
2. `test -z "$(grep -rn 'wecomTruncateUTF8' pkg)"` → exit 0；`grep -rn 'DeliverOutboundChunks' pkg/channel` → 只出现在 in-scope 的三个测试文件里。
3. 只读列出其他实现 `DeliverOutbound` 的渠道（写进报告 NOTES，不改它们）：
   `grep -rn 'func (.*) DeliverOutbound' pkg/channel`。
4. 完成所有提交后，在**一次 shell 调用**里执行下面纯 POSIX `/bin/sh` 块（先把 `BASE` 单引号占位文字替换成你开工时记录的完整 40 位小写 hex SHA）：

```bash
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in *[!0-9a-f]* | "") echo "invalid BASE: set literal 40-hex SHA" >&2; exit 1 ;; esac
test "${#BASE}" = "40" || { echo "BASE must be 40 hex chars" >&2; exit 1; }
got=$(git diff --name-only "$BASE" HEAD | sort)
want=$(printf '%s\n' pkg/channel/discord.go pkg/channel/discord_test.go pkg/channel/outbound_text.go pkg/channel/outbound_text_test.go pkg/channel/telegram.go pkg/channel/telegram_test.go pkg/channel/wecom.go pkg/channel/wecom_test.go | sort)
test -z "$(git status --porcelain)" || { echo "worktree not clean:"; git status --porcelain; exit 1; }
test "$got" = "$want" || { echo "scope mismatch: got=[$got] want=[$want]" >&2; exit 1; }
for c in $(git rev-list "$BASE..HEAD"); do
  body=$(git log -1 --format=%B "$c") || exit 1
  printf '%s\n' "$body" | scripts/check-commit-message.sh - || exit 1
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by:')" = "1" || { echo "bad Signed-off-by count in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$')" = "1" || { echo "wrong signoff identity in $c" >&2; exit 1; }
  test "$(printf '%s\n' "$body" | grep -c '^Executed-by:')" = "1" || { echo "bad Executed-by count in $c" >&2; exit 1; }
done
echo "SCOPE_AND_COMMITS_OK $(git rev-list --count "$BASE..HEAD") commits"
```
→ 期望打印 `SCOPE_AND_COMMITS_OK <N> commits`（N≥1）且 exit 0。向 advisor 报告 `BASE` 值与各提交 SHA。

## Test plan

- `outbound_text_test.go` `TestSplitOutboundText`（9 个子测试）：空串 1 空块、短文本与恰等 limit 单块、limit+1 两块、无换行硬切、UTF-16 权重（emoji 权 2）、UTF-8 字节权重（汉字权 3 不切 rune 且 `utf8.ValidString`）、trailing-quarter 换行软切且换行留前块、单 rune 超预算独立成块不死循环、nil weight / `limit<=0` 回退。`outbound_text_test.go` 与 `outbound_text.go` 配对，满足生产文件配对守卫。
- `telegram_test.go` `TestTelegramDeliverOutboundChunksLongText`：9000 ASCII → 3 次 `sendMessage`、3000 emoji（6000 UTF-16 码元）→ 2 次；fake server 模拟平台 4096 UTF-16 上限拒收；每块非空且码元 `<=4096`、拼接与输入一致、`reply_to_message_id` 仅在首块。红前绿后。
- `discord_test.go` `TestDiscordDeliverOutboundChunksLongText`：4500 ASCII → 3 次 POST 且拼接一致；2100 汉字（6300 字节但 2100 runes）→ 恰好 2 块（钉住按 rune 而非字节切）；第 2 块注入 502 → 返回 `discord send status=502` 且总 POST 数恰为 2（首错即停）。红前绿后。
- `wecom_test.go` `TestWeComDeliverOutboundChunksByByteBudget`：1400 汉字（4200B）→ 恰好 3 块且每块 `<=2048` 字节、拼接一致（fake server 对 `>2048` 字节返回 `errcode=84007`）；4500 ASCII → 恰好 3 块、拼接完整不截断。钉住 `touser`/`msgtype`/`agentid`/`safe` 字段与 `access_token=tok` query。红前绿后。
- 既有回归断言原样保留：`TestTelegramDeliverOutbound`、`TestDiscordDeliverOutbound`、`TestWeComDeliverOutbound`（含空 `Text` 下 `wecomMarshalJSON` 错误注入与 `"://bad"` 请求错误等）在全套和 `-race` 下保持绿。所有新测试不加 `t.Parallel()`，handler 中用 `t.Errorf` 不用 `t.Fatalf`。

## Done criteria

Machine-checkable（executor 自跑；advisor 会在 worktree 独立重跑）：

- [ ] Step 1 计数模板在任何生产代码改动前输出 `rc=1 top_pass=0 top_fail=3`（无 `build failed`），实现后同测试选择器输出 `rc=0 top_pass=3 top_fail=0`。
- [ ] `gofmt -l` 8 个 in-scope 文件无输出；`go vet -tags fts5 ./pkg/channel`（带 `PKG_CONFIG_PATH`）exit 0。
- [ ] `TestSplitOutboundText` 1 顶层 PASS；「适配器新回归测试命令」3 个行首 `--- PASS:`、0 `--- FAIL:`。
- [ ] 「渠道聚焦回归命令」打印 `rc=0 top_pass=13 top_fail=0` 并 exit 0；全包 `go test -tags fts5 ./pkg/channel -count=1` `ok`；同 13 集合 `-race` `ok`。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` `ok`（含 `TestTestFilesCorrespondToProductionFiles`）。
- [ ] `grep -rn 'wecomTruncateUTF8' pkg` 无输出。
- [ ] Step 5 第 4 项单调用 POSIX 块 exit 0 打印 `SCOPE_AND_COMMITS_OK`：相对 40 位 hex `BASE` 恰好改 Scope 的 8 个文件，`git status --porcelain` 干净（Bootstrap 后无 `?? third_party/...`），所有提交过脚本且 `Signed-off-by` 与 `Executed-by` 各 1 行；未改 `pkg/gateway/server.go`、`plans/`、`.git/info/exclude` 或 `fanOutBudgets`。
- [ ] `plans/README.md` 与本文件状态由 advisor 维护（executor 跳过）。

## STOP conditions

触发任一条立即停止并报告（不要即兴修改设计或扩 scope）：

1. 任一 `Find` 块在对应文件中出现次数不是恰好 1 次，或 Drift check 的 grep/diff/status/存在性检查不满足（仅行号变化但 `Find` 原文仍唯一存在不算内容漂移）。
2. 磁盘上已存在 `pkg/channel/outbound_text.go` 或已存在 `splitOutboundText`（别人已做过；报告位置）。
3. Step 1 红测在改生产代码前未产生 `rc=1 top_pass=0 top_fail=3`（出现顶层 PASS、失败数不是 3、或出现 `build failed`/`undefined:` 等编译错误）——STOP 报告，不要把编译错当红。
4. 某步 Verify 在合理检查粘贴/命令拼写后仍连续失败两次（例如「渠道聚焦回归」计数不是 13 时先查正则误选，不要直接改期望数字）。
5. 需要改动 `Outbound` 结构、`pkg/gateway/server.go`、其他适配器或配置 schema 才能通过测试。
6. 平台真实上限规则与计划前提冲突且你能从仓库内既有权威注释/代码证明（不需要、也不得联网抓文档）：STOP 给出证据，不要自行改成另一套上限。

## Maintenance notes

- 三个上限常量目前写在各自 `DeliverOutbound` 调用点（Telegram `4096` UTF-16 码元、Discord `2000` rune、WeCom `2048` UTF-8 字节）；若平台调整上限，改调用点常量并同步对应测试 fake server 阈值与期望块数。
- 软切把换行保留在前一块尾部，所有块的拼接与 `strings.TrimSpace(o.Text)` 逐字节一致；多块按顺序串行发出以保证到达顺序（并行会乱序，不要改并发）。延迟代价是超长消息 ≈ 块数 × 单次 RTT，块数受文本长度/`limit` 约束；响应体在闭包返回时逐块关闭，无句柄累积。
- 失败时前面的块已发出、后面的没有，错误原样返回给现有 gateway 日志；部分送达无回执、不重试是明确取舍。
- 切分不解析 markdown：长代码块/长链接可能跨消息切开，是可接受的取舍。其他适配器是否也需要长度切分见 Step 5 的只读清单，另立后续。

## Review notes

- 2026-12-30 advisor 刷新要点（相对 2026-12-25 原稿）：
  ①修三处 `-run` RE2 字面量 `\|` 零用例假绿与 Done 缺 `fts5`/`CGO_ENABLED=1`；所有含 `|` 的 `-run` 正则仅置于代码块；
  ②纠正 `空串返回 nil`（会打红既有 `TestWeComDeliverOutbound` 在空 Text 下的 marshal-error 与 `://bad` 请求错误断言）为 `[]string{""}`；
  ③纠正「900 汉字 >=3 块」算数错误为 `1400 汉字=4200B → 恰好 3 块`，另加 `4500 ASCII` 防静默截断用例；
  ④给 `splitOutboundText` 完整 O(n) 参考实现（权重口径软切窗口，先经 180 万随机性质用例验证），消除按 rune/byte 下标歧义；
  ⑤修「一并改坏」错字，明确 `wecom_test.go` 三行断言清理与 `wecomMarshalJSON`/token 外提/闭包内逐块 `defer resp.Body.Close()` 保留；
  ⑥修原 STOP 虚构的「下划线文件名不允许」顾虑（`inbound_auth.go` 已证合法，架构守卫只核对测试文件配对）；
  ⑦测试改为先只加 3 个适配器级行为测试拿真红（无新符号编译红），纯函数单测在 Step 2 与实现同批落地；
  ⑧Bootstrap 用真实目录内平台子目录 symlink（兼容 `.gitignore` 尾斜杠与无本地 `.git/info/exclude` 的干净环境、不碰 tracked `silk` 和自指链接），提交块绑定 `check-commit-message.sh` 与 `git commit -s -F` 同一消息文件并自查 signoff/footer，Step 5 scope 块为纯 POSIX `/bin/sh`（无 `<(...)`、40 位 hex `BASE` 强校验）。
- **Advisor 全链路干跑（2026-12-30，发布文本实测，非草稿）**：解析器从本正式文件读出 11 个 `NEWFILE`/`EDIT` 块（`s1=3, s2=2, s3=2, s4=4`），
  在全新 detached git worktree（基线 `002ae1f2`）按 `s1 → s2 → s3 → s4` 顺序真放文件并用 `/bin/sh` 原样执行计划里的 Drift 块、Bootstrap 块、
  各 Step Verify 模板/代码块与 Step 5 提交模板、scope 块：
  - Drift 两个 git 命令输出为空（rc=0），Drift grep 锚块与 Bootstrap 块（含 Bootstrap 内 `test -z "$(git status --porcelain)"`）全部 rc=0；
  - `s1` 后三个测试文件 `gofmt -l` 无输出；Step 1 红测计数模板真实输出 **`rc=1 top_pass=0 top_fail=3`**，且无 `build failed`/`undefined:`；
  - `s2` 后两个新文件 `gofmt -l` 无输出，`TestSplitOutboundText` 单测 rc=0；`s3` 后 Step 3 模板真实输出 `rc=0 top_pass=4 top_fail=0`；
  - `s4` 后 `grep -rn 'wecomTruncateUTF8' pkg` 无命中（grep rc=1 符合预期）、`wecom.go`/`wecom_test.go` `gofmt -l` 无输出，
    「渠道聚焦回归」模板真实输出 `rc=0 top_pass=13 top_fail=0` 且末尾 `test` 通过；
  - 全量 `go test -tags fts5 ./pkg/channel -count=1`、`-race` 13 集合聚焦、`go vet -tags fts5 ./pkg/channel`、`go test -tags fts5 ./pkg/architecture -count=1` 全部 rc=0；
  - 用计划提交模板（`git commit -s -F` 同一消息文件）提交 8 文件后，Step 5 的 Step 5 scope 块原样经 `/bin/sh` 运行 rc=0，打印 `SCOPE_AND_COMMITS_OK 1 commits`。
  - 干跑中途抓出并修正了回放草稿的一处 git 语义错：把 `git rev-list "$BASE" HEAD` 与 `git rev-list --count "$BASE" HEAD`（两个正参数是可达提交并集、会枚举全部祖先）
    改成区间 `"$BASE..HEAD"`（`git diff --name-only "$BASE" HEAD` 保持 `git diff` 正确的双参数端点比较）。修正后全链路一次跑通 exit 0。临时 worktree 已删除。

### 独立冷读门禁结论（advisor 记录）

- **Reviewer / rounds**: 全新独立 `plan` 冷读评审（未参与起草）→ **1 个完整轮次直接 APPROVE，`FINDINGS: none`**；评审对象 SHA-256 `f210bd2912106125720f64d99c8dc986712d3563355f9ce3139602e79a3d325a`。评审后 advisor 仅做局部无契约改动：把 bash 块里 3 处 `mktemp` 日志模板后缀 `.XXXXXX.log` 改为末尾 `X`（`.XXXXXX`，11 个 NEWFILE/EDIT 代码块、其余 bash 块与判据全部未变），经原审者聚焦 delta 复核（反向重构逐字节还原 `f210bd29…` 实证无其他差异）再确认 **APPROVE**；advisor 另自测 11 块 `Find` 在当前 `dev` `b46f4aaf` 全部 `count==1`、32 并发 `mktemp` 末尾 `X` 模板生成 32 个互异随机名。
- **评审独立实测摘要**：从正式计划自写逐行解析器解析 11 个块（`s1=3, s2=2, s3=2, s4=4`），Find 全部 `count==1`、块路径集合 == Scope 8 文件 == Step 5 `want`；在无本地 exclude 扩展的 fresh clone 与临时 worktree 中重跑 Top Drift（两 git 命令无输出）、Bootstrap（含幂等重跑与 `test -z git status --porcelain`）；Step 1 红测模板实测 `rc=1 top_pass=0 top_fail=3` 且全是业务断言失败（Telegram 400、Discord 400/调用次数不符、WeCom 84007 与 2048 rune 截断）、0 编译失败、`t.Parallel` 0 处；Step 2 单测 1 顶层 + 9 子测试 PASS；Step 3 `4/0`；Step 4 `wecomTruncateUTF8` 零残留、13 集合 `13/0` 且 `go test -list` 实测恰 13 个顶层；全包 `pkg/channel`、聚焦与全包 `-race`、`go vet`、`pkg/architecture` 与两条指定守卫（文件配对、fan-out）全过；3 提交与 1 提交两种形态 Step 5 scope 块均打印对应 `SCOPE_AND_COMMITS_OK`，脏树/越界文件/缺 signoff/非法 `BASE` 反例全部非零退出。
- **附加独立验证与清理**：另用 `go test -overlay` 跑 50,000 组随机性质用例通过并实测 8 倍输入耗时比 4.61 无 O(n²)；复核 `[]string{""}` 对 `wecom_test.go` 与 `discord_test.go` 空 Text 报错断言的承重必要性；确认 14 份前序串行计划与 569 的 8 文件零交集（`002ae1f2` drift 判据在末位执行仍有效）。评审临时 clone/worktree/GOTMPDIR 均已清理。
## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 **1 个完整轮直接 `APPROVE`**（`FINDINGS: none`，计划评审 SHA-256 `f210bd2912106125720f64d99c8dc986712d3563355f9ce3139602e79a3d325a`）；评审后 advisor 仅做无契约局部润色（3 处 `mktemp` 日志模板尾缀 `.XXXXXX.log` 改为以 `X` 结尾的 `.XXXXXX`，其余块未变），经原审者聚焦 delta 复核（反向重构逐字节还原原评审哈希证明无其他差异）再确认 **`APPROVE`**。批准与执行前后 `EXEC_DIGEST` 均为 `107ec6588b100a0c9329a1f30f12dd41094c9bd01153b82832b54e0ec76c4354`（`9` EDIT + `2` NEWFILE = 11 机器块，`parse_plan` 12 个 bash）。源码执行 **0 修订轮、16 组运行首轮全过**（advisor 复核 `APPROVE` 后 `--ff-only` 合入）。执行模型 `zhipuai/glm-5.3-flash`（`high`），提交 footer `Executed-by: zhipuai/glm-5.3-flash@high`。
- **Worktree / branch**: `.worktrees/exec-569-outbound` / `exec-569-outbound`（复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出、`exec-*` 分支数为 0；未 push）。
- **BASE / commit**: `START_BASE = d380505caf5e09727c5b0698509b523fe4879639`（含全部前序 19 项串行计划），唯一一笔提交 **`a5690a069bd8fa6622273f799dc0c3a718b94670`**（`fix(channel): split channel outbound text within platform limits`），精确 8 文件 `numstat`：`24 15 pkg/channel/discord.go`、`107 0 pkg/channel/discord_test.go`、`55 0 pkg/channel/outbound_text.go`（新）、`79 0 pkg/channel/outbound_text_test.go`（新）、`18 7 pkg/channel/telegram.go`、`78 0 pkg/channel/telegram_test.go`、`42 43 pkg/channel/wecom.go`、`68 4 pkg/channel/wecom_test.go`（合计 **+471/−69**）。**单提交裁决说明**：plan line 213 写明提交边界可在红绿验证后灵活划分（「建议」3–4 个而非硬约束），Done criteria 与 Step 5 scope 块判据均为 `SCOPE_AND_COMMITS_OK <N> commits`（`N≥1`），且 Review notes 冷读/干跑已实测 1 笔提交形态输出 `SCOPE_AND_COMMITS_OK 1 commits`；advisor 在派单中明确指定 1 笔提交并由 advisor 生成显式 `git add` 8 路径的同模板提交脚本，避免多笔切分漏 stage 或共享脚本跨笔复用出错。提交后 `git status --porcelain` 完全为空；`pkg/gateway/server.go`、`graph.json`、`sqlite_sql_snapshot.json`、`plans/` 提交 diff 均 0 字节；`Outbound` 结构、配置 schema、其他渠道适配器均未改。trailer：`Signed-off-by` 精确 1/总 1（`wubin1989 <328454505@qq.com>`）、`Executed-by: zhipuai/glm-5.3-flash@high` 1、`kmodel` 0；`scripts/check-commit-message.sh` 通过。
- **执行与脚本/机器块纪律**：2 个 NEWFILE（`outbound_text.go`、`outbound_text_test.go`）在 `test ! -e` 预检后用 `write_file` 创建；9 个 EDIT 全部用 `edit_file` 按 `s1`(3 测试文件) → `s2` 后 Step 2 Verify → `s3`(2) → `s4`(4) 顺序应用（机器块实际应用顺序为 `s1` → `s2` → `s3` → `s4` 组间各自先 Verify 再下一组），每次 `Find` 只读断言 `count==1`；`s4-wecom-test-cleanup` 的 `Replace with` 为空块，事前 `EMPTY_REPL_CONFIRMED` 确认 `repl == ""` 后以 `new_string=""` 精确删除 3 行 `wecomTruncateUTF8` 断言与尾随空行（其余断言保留、无双空行）。零 Python 改源码、零 `gofmt -w`、新增 `t.Parallel()` 为 **0**（生产 4 文件 diff 已通读：O(n) 非重叠区间切分、空串 `[]string{""}`、超重 rune 独占一块、WeCom `token` 循环外取一次、`wecomMarshalJSON` seam 保留、闭包内逐块 `defer resp.Body.Close()`、Telegram `reply_to_message_id` 仅第 0 块）。
  - **advisor 脚本封装说明（透明披露）**：569 计划里 12 个 bash 块多为无 slug 标题下的参考命令片段（且含内联 `mktemp` 无 `trap` 清理的 `GOTMPDIR`/`FOREBRAIN_HOME`），advisor 用 `parse_plan` 取出原始 `go test`/`go vet` 命令与计数判据，生成 14 个 `.sh`（3 个计划块逐字 `drift-1`/`drift-2`/`bootstrap`；`done-scope` 仅换 `BASE=` 字面为 `START_BASE`；`commit-one` 按 bb9 模板逻辑生成单笔 8 文件提交；其余 9 个门禁包装脚本统一注入 `GOPROXY=off`、`CGO_ENABLED=1`、`PKG_CONFIG_PATH` 与私有 `/private/tmp` scratch 并 `trap` 清理，内部 `go test`/`go vet` 命令、`-tags fts5` 与 `-run` 正则与计划一致）。派单前 advisor 静态审计抓出并修掉自定义包装里 `echo "*_OK"` 覆盖前一条 `test` 非零退出码的假绿隐患，用 fake `go` 做了 **26 个离线正/负例**（错红形态、`build failed`、预期外全绿、`DATA RACE` 配 `rc=0`、少 1 子测试/顶层等全部非零退出且不印 `*_OK`、scratch 零泄漏）全部通过后才用于正式执行。执行器全程未改任何脚本（事后 sha256 对 `manifest.json` 14/14 一致）。
- **执行器 16 组 `out_tag` 运行结果（全部 `EXEC_RC=0`，advisor 已逐组核对磁盘 `.out`/`.rc` 恰 16 组无多余 tag）**：
  1. `drift-1`（rc=0，`.out` 0 字节，两 git 命令均无输出）与 `drift-2`（rc=0，`.out` 0 字节）；随后只读断言 s1 三个 `Find` 全 `count==1`（`S1_FIND_ALL_UNIQUE`），再跑 `bootstrap`（rc=0、porcelain 空）。
  2. `s1` 后 `step1-red`：`rc=1 top_pass=0 top_fail=3` + `STEP1_RED_OK`（3 个指定顶层测试因平台 400/截断业务断言失败，无 `build failed`/`undefined:`，事前仅 3 测试文件改脏、零生产改动）。
  3. `s2` 后 `step2-splitter`：`rc=0 top_pass=1 top_fail=0 sub_pass=9 bf=0` + `SPLITTER_OK`。
  4. `s3` 后 `step3-verify`：`rc=0 top_pass=4 top_fail=0` + `STEP3_VERIFY_OK`。
  5. `s4` 后先核 `grep -rn 'wecomTruncateUTF8' pkg` 为空、`gofmt -l` 为空，再 `step4-adapters-green`（`rc=0 top_pass=3 top_fail=0` + `ADAPTERS_GREEN_OK`）与 `step4-focus13`（`rc=0 top_pass=13 top_fail=0` + `FOCUS13_OK`）。
  6. Step 5 门禁 6 组：`step5-static-vet-gofmt`（`gofmt` 8 文件空 + `go vet` rc=0 + `wecomTruncateUTF8` 零残留 + `DeliverOutboundChunks` 只在 3 个 in-scope 测试文件 + 只读列出其它 `DeliverOutbound` 实现，`STATIC_VET_GOFMT_OK`）、`step5-splitter`（`SPLITTER_OK`）、`step5-focus13`（`13/0`）、`step5-full`（全量 `pkg/channel` `ok 1.585s`，`FULL_CHANNEL_OK`）、`step5-race`（13 集合 `-race` `ok`，`race=0`，`RACE_FOCUS_OK`）、`step5-arch`（全量 `pkg/architecture` `ok 2.944s`，`ARCH_OK`）。
  7. `commit-one`：`COMMIT_OK a5690a069bd8fa6622273f799dc0c3a718b94670`（1 提交 8 文件 porcelain 空）→ `done-scope` 最后跑：末行精确 `SCOPE_AND_COMMITS_OK 1 commits`。过程 NOTES：组内 `edit_file` 后的瞬时 gopls `unicode/utf8 imported and not used` / 迟到的 `undefined: wecomTruncateUTF8` 诊断属计算中过渡态，实际文件经 `grep`/`gofmt`/Verify 实测干净；执行器一次静态 vet 轮询 tail 只截到列表尾部，随后仅从既有 `.out` 用 `grep` 重新提取完整列表（未重跑脚本、未改文件）。
- **advisor 独立复核（全部亲自做）**：
  1. `EXEC_DIGEST` 复算匹配、分支/1 提交/精确 8 文件 scope/porcelain 空/暂存空/`check-commit-message.sh`/trailer 计数独立通过；4 个保护路径提交 diff 0 字节；全仓 `wecomTruncateUTF8` grep 为空；新增行 `t.Parallel` 计数 0。
  2. 从 `START_BASE` git blob 在一次性 `/private/tmp` 目录纯回放全部 **11 个机器块**（含 2 NEWFILE 和空 `repl` 删除），所得 8 文件与提交 `a5690a06` 的 8 个 blob **逐字节相等**（`REPLAY_BYTES_MATCH_OK machine_blocks=11 files=8`）。
  3. 14 个脚本 sha256 与 advisor `manifest.json` 全等未改；16 组磁盘 `.out`/`.rc` 核对全齐、`.rc` 全 `0`、前 3 组 drift/bootstrap `.out` 均为 0 字节、各 marker 与 `done-scope` 末行精确匹配。
  4. **advisor 自写独立串行门禁脚本亲跑**（从 `parse_plan` 提取计划原始 `go test` 命令行与 `bb11` `done-scope` 新块，不复用执行器脚本，统一 `GOPROXY=off` 与私有 scratch `trap` 清理，每步后断言 worktree porcelain 空）：首轮跑到 `race13` 时暴露的是 **advisor 临时脚本自身校验行笔误**（对无 `-v` 的 `-race` 命令传了空 `exp_pass` 却仍执行 `test "0" = ""`，而磁盘 `race13.log` 实证 `ok ... pkg/channel 1.311s` 且零 `FAIL`/`DATA RACE`）；修正该 `if [ -n "$exp_pass" ]` 条件后**从头完整重跑全部步骤**得到 `ADV_569_ALL_OK`：`ADV_GOFMT_OK`、`ADV_VET_OK`、`split` `rc=0 top_pass=1 sub_pass=9 fail=0 bf=0 ok=1`、`adapt` `rc=0 top_pass=3`（子 PASS 7）、`focus13` `rc=0 top_pass=13`（子 PASS 38）、`race13` `rc=0 fail=0 ok=1`（0 `DATA RACE`）、全量 `pkg/channel` `rc=0 ok=1`、全量 `pkg/architecture` `rc=0 ok=1`、`done-scope` `rc=0` 末行 `SCOPE_AND_COMMITS_OK 1 commits`，全程工作树干净。
  5. 复核后已清理全部执行器与 advisor 的 `/private/tmp/fb569-exec-*`、`fb569-scripts/`、`adv569/` 临时文件。
- **Merge close-out 与合并后主树终检 smoke**：主检出 `dev` 在 `d380505c` 确认非 `plans/` 干净、暂存空后 `git merge --ff-only exec-569-outbound` 快进到 **`a5690a069bd8fa6622273f799dc0c3a718b94670`**，同批 `git worktree remove --force` + `git branch -d` + `git worktree prune`（`git worktree list` 只剩主检出、`exec-*` 分支 0 个、非 `plans/` porcelain 与全量暂存均为 0）。合并后主检出串行亲跑（`GOPROXY=off`、私有 scratch `trap`）：全量 `go test -tags fts5 ./pkg/channel -count=1`（`ok ... 1.542s`）与全量 `go test -tags fts5 ./pkg/architecture -count=1`（`ok ... 3.658s`）均 `rc=0`（`MAIN_FINAL_SMOKE_569_OK`）。`dev` 相对 `origin/dev` 领先 26 笔提交（恰为本批 20 份计划的全部提交，从未 `git push`），`plans/` 全部保持未提交未 stage。本计划为纯渠道出站切分，无 MySQL/PostgreSQL live DB 腿适用。
- **Maintenance 披露与边界（随代码交付）**：
  1. **上限常量与同步点**：三处上限写在各自 `DeliverOutbound` 调用点（Telegram `4096` UTF-16 码元 `r > 0xFFFF` 权 2、Discord `2000` rune、WeCom `2048` UTF-8 字节 `utf8.RuneLen(r)`）；平台调上限时需同步改调用点常量、测试 fake server 阈值与期望块数。
  2. **切分不变式与既有空串行为**：换行软切窗口按累计权重定义（`(limit*3)/4` 之后的最后一个 `\n`，`\n` 留在前一块）；`strings.Join(chunks, "")` 恒等于适配器传入的 `strings.TrimSpace(o.Text)`（三适配器原先也都是 trim 后发送/截断，口径一致）；空串返回 `[]string{""}` 恰好 1 个空块，保住 `TestWeComDeliverOutbound` 空 `Text` 下 `wecomMarshalJSON` 错误注入与 `"://bad"` 请求错误断言（以及 Discord 原有单次 POST 行为）；`limit <= 0` 归一化为 `1`，`weight == nil` 或返回 `<=0` 的权重按 1 处理；单 rune 权重超预算时独占一块保证终止不死循环；超长消息耗时 ≈ 块数 × 单次 RTT，串行顺序发送保到达顺序。
  3. **部分送达、无回执不重试（明确取舍）**：前块已发出、后块遇错即停并原样返回错误给现有 gateway `slog.Error("channel outbound", ...)`——用户可能收到前半截消息而没有失败回执、不重试（相对原先「整条被拒/被静默截尾」已严格改善，但部分送达语义本身仍是明示取舍）。Telegram `reply_to_message_id` 只放第 0 块；Discord 闭包内保留 `raw, _ := json.Marshal`（不新增不可达防御分支）、1024 字节错误体截断、`discord send status=%d body=%s` 格式与逐块 `defer resp.Body.Close()`；WeCom 保留 `wecomMarshalJSON` 测试接缝、`token` 在循环外只取一次（`getAccessToken` 调用次数不变）、逐块闭包释放响应体与原 `wecom send failed errcode=%d errmsg=%s` 格式，且不新增非 2xx 特判。
  4. **复杂度、markdown 与未覆盖适配器**：切分为 O(n) 时间、O(n) rune 临时切片（各块内贪心装满区间与软切扫描区间非重叠推进，跨块总扫描量常数倍于 n；冷读已做 180 万随机性质用例 + `-overlay` 50,000 随机用例与 8 倍缩放验证无 O(n²)）；不解析 markdown，长代码块/长链接可能跨消息断开（可接受取舍）。其余仍整段发送的 16 处非本计划三渠道 `DeliverOutbound` 实现（Step 5 只读 grep 实列，本次**故意未改**，可作后续 finding）：`whatsapp.go:125`（WhatsApp）、`dingtalk.go:140`（Dingtalk）、`http_bridge.go:71`（HTTPBridge）与 `:274`（Webhook）、`matrix.go:85`（Matrix）、`homeassistant.go:100`（HomeAssistant）、`qq.go:108`（QQ）、`mattermost.go:101`（Mattermost）、`ws_bridge.go:78`（WSBridge）、`feishu.go:126`（Feishu）、`bluebubbles.go:62`（BlueBubbles）、`messaging.go:68`（Email）、`:241`（SMS）、`:426`（Signal）、`slack.go:134`（Slack）、`weixin.go:160`（Weixin）——另列表中 `discord.go`/`telegram.go`/`wecom.go` 三处是本计划已切分的实现，`homeassistant_test.go:642` 是测试 fake。
