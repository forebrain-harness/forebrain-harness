# Plan 420: 投递回执与转发通知在 TUI/web/VS Code 三端一律显示人话，不再泄露 `<system-reminder>` 原始标签

> **Executor instructions**: 按步骤顺序执行本计划。每一步先跑验证命令、确认预期结果，再进入下一步。出现「STOP conditions」任一情形时停下并报告，不要即兴发挥。完成后更新 `plans/README.md` 中本计划的状态行（除非派发你的评审方声明由其维护索引）。
>
> **Drift check（第一步先跑）**:
> ```bash
> git diff --stat 27afd5d5 -- pkg/process/peer_outbound.go pkg/process/peer_outbound_test.go pkg/process/peer_inbound.go pkg/process/peer_inbound_test.go pkg/tui/commands.go pkg/tui/commands_test.go pkg/tui/render.go pkg/tui/render_test.go pkg/tui/chat_surface.go pkg/tui/chat_session_test.go pkg/tui/run.go pkg/gateway/run_control.go pkg/gateway/run_control_test.go pkg/gateway/serve_run.go pkg/gateway/api_extra.go pkg/event/run_events.go frontend/src/composables/useChatStream.ts frontend/src/composables/useChatStream.test.ts frontend/src/components/chat/PeerDeliveryCard.vue
> git status --porcelain -- pkg/process/peer_outbound.go pkg/process/peer_outbound_test.go pkg/process/peer_inbound.go pkg/process/peer_inbound_test.go pkg/tui/commands.go pkg/tui/commands_test.go pkg/tui/render.go pkg/tui/render_test.go pkg/tui/chat_surface.go pkg/tui/chat_session_test.go pkg/tui/run.go pkg/gateway/run_control.go pkg/gateway/run_control_test.go pkg/gateway/serve_run.go pkg/gateway/api_extra.go pkg/event/run_events.go frontend/src/composables/useChatStream.ts frontend/src/composables/useChatStream.test.ts frontend/src/components/chat/PeerDeliveryCard.vue
> ```
> 两条命令都必须输出为空（基线 `27afd5d5` 上这些文件干净）。若有改动，把下文「Current state」摘录与现码逐条对照；内容不符即 STOP（行号漂移 alone 不算不符）。
>
> **基线遗留物**：起草者在 `pkg/tui/zz_probe_delivery_test.go` 留了一个 untracked 复现探针（首行 "Throwaway reproduction probe … DELETE ME"）。它不在基线提交里，且会触发 `pkg/architecture` 额外红。**Step 0 删除它**。评审方另有一个隔离 worktree `.worktrees/plan-review-121378751/`（含其自己的探针与 Steps 1+3 试改）——**不属于本计划，不要碰、不要合并、不要删**。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: bug（显示/UX，三端）
- **Planned at**: commit `27afd5d5`（dev），2026-12-01
- **Status**: TODO（冷读＋deepseek-v4.1-flash 评审共三轮，终轮 approve；owner 三裁决已落：① 转发通知本期一并修 ② 未识别状态句显示引擎原句 ③ 转发卡 web「未知代理」标题接受）

## Why this matters（目标）

owner 报障：TUI 的 Delivery 消息卡与 message queue 队列直接显示带 `<system-reminder>` 标签的原始模型注入文本，对非技术用户体验极差；web 端与 VS Code 插件端同类问题必须一并修复。要求：消息卡说人话、队列不泄露传输层包装、三端语义一致。

引擎往会话注入两类 `<system-reminder>` 包装的人不可读文本：① **投递回执**（本进程发出的 peer 消息得到了什么答复：held/delivered/denied/expired/refused/dropped，`peerSummaryTemplate`）；② **转发通知**（发给已结束子代理的 peer 消息转给主代理时的说明，`peerForwardedToDispatcherNote`）。两者都是模型Facing 传输格式，任何面向人的表面（卡片、队列预览）都不应原样画它。web 投递卡早已有人话本地化文案（`chat.peerReceipt*`），但 TUI 卡片仍画模型散文、三端队列预览仍画原始包装、转发通知在所有表面都泄露包装，且两条「空闲唤醒」路径把回执 origin 错存成 `peer` 导致回放泄露。

## 根因（file:line 证据链 + 真机复现）

### 复现环境（已搭好，验收复用）

两个隔离 TUI 实例（fake provider 驱动，`run-forebrain` skill 的 driver）：

- home/项目：`$TMPDIR/fb-peer-a`（发送方 A，`FOREBRAIN_YOLO=1`）、`$TMPDIR/fb-peer-b`（接收方 B，on-request，空闲）；二进制 `$TMPDIR/fb-peer-a/forebrain`（dev `27afd5d5`+dirty，`-tags fts5`）。
- 隔离 peer 目录：`FOREBRAIN_PEERS_DIR=$TMPDIR/fb-peer-reg`、`FOREBRAIN_PEER_SOCKET_DIR=$TMPDIR/fb-peer-socks`（**必须内联在 tmux pane 命令里**——tmux server 不继承客户端环境）。
- B 的 peer 名 `proj-eb`（从 `$TMPDIR/fb-peer-reg/*.json` 读）。A 的 `fb_config` agents 段已 patch `enable_subagent:true`（peer 工具随 subagent 开关注册；配置持久化在 `fb_config`，yaml alone 不够）。
- provider：A 端口 8761（`tool` 模式脚本 `peer_send`→`proj-eb`），B 端口 8762（`hang`）。

```bash
A="${TMPDIR:-/tmp}/fb-peer-a"; T="${TMPDIR:-/tmp}"
tmux new-session -d -s fb-a -x 120 -y 40 -c "$A/proj" \
  "FOREBRAIN_YOLO=1 FOREBRAIN_PEERS_DIR=$T/fb-peer-reg FOREBRAIN_PEER_SOCKET_DIR=$T/fb-peer-socks FAKE_LLM_KEY=sk-local-fake FOREBRAIN_HOME=$A/home $A/forebrain 2>$A/tui.err; echo EXIT=\$?; exec bash"
# 答信任页（Down Enter）后 submit；B 持不同权限模式 → hold → A 收到 held 回执 → 注入 delivery note
```

### 症状 1：队列预览画原始包装（TUI，真机已复现两次）

A 运行中收到 note，队列预览逐字画出 `<system-reminder>` / `Peer message delivery update:` / `- to proj-eb: held …`。因果链：`peerTracker.flush`（`pkg/process/peer_outbound.go:604-622`）→ `peerReceiptSummary` 用 `peerSummaryTemplate`（`peer_outbound.go:634`）→ `deliverNote`（`peer_inbound.go:664-670`，Origin=`peer_status`）→ `InputQueue.Steer` 保留 peer 原文换行（`pkg/run/turn_input.go:1226-1234`）→ TUI 预览 `formatComposerPendingInputPreview`（`render.go:5019/5032`）→ **`peerQueuedLine`（`render.go:5050-5055`）只解 peer 信封，note 不是信封 → 原样返回**。web/vscode 同型：`pkg/gateway/run_control.go:46-58` `peerQueuedLines` 同样只解信封 → `pending_input_updated` → `PendingInputQueuePopover.vue:151` `{{ item }}` 原样画。

### 症状 2：空闲唤醒后回放画原始标签（TUI，真机已复现）

A 空闲时收到 note → `Wake` → `executePeerTurn`（`run.go:4568-4604`）活体卡干净，但 dispatch 走 **`ChatSession.DispatchPeerTurn`（`chat_surface.go:70-88`）第 85 行硬编码 `row.Origin = state.MessageOriginPeer`** → 落库 origin=`peer`（复现库实证：`fb_messages` id 31 parts 尾 `"kind":"peer"`）。resume 回放：`peerOriginCard`（`commands.go:351-378`）peer 分支 → `PeerEnvelopeDisplay(note)` 失败（`pkg/peer/display.go:161` 只认 `envelopeTag`/`agent-message`）→ 画「↘ Received a message from another agent」+原始 note。真机逐字：

```
↘ Received a message from another agent
  └ <system-reminder>
    Peer message delivery update:
    - to proj-eb: held by the receiving session; it has not seen your message yet. Usually the two sessions run with dif
    ··· 1 more lines (click to expand)
```

gateway 同型两处硬编码：`serve_run.go:230`（Wake `PromptOrigin: state.MessageOriginPeer`）、`run_control.go:327`（`startReleasedPeerTurns`；输入已经 `splitReleasedInputs` 按 `IsPeerOrigin` 过滤，`in.Origin` 必为 `peer`/`peer_status`，`run_control.go:285-294`）。TUI 同因第二入口：运行结束释放的 peer 队列经 `parkQueuedPeerTurns`（`run.go:3293-3306`，保留 `in.Origin`）入 `peerDue` → 空闲循环 `executePeerTurn` → 同一硬编码。Step 4 在共享因果点修，两入口同修。

### 症状 3：web/vscode 活体投递卡空行（代码证实）

`watchRunQueue`（`run_control.go:426-451`）对 `peer_status` 只设 `payload.Origin`，不算回执行；前端 `input_delivered`（`useChatStream.ts:5832-5902`）插入消息无 `peerReceipts` → `PeerDeliveryCard.vue` 空列表（刷新后历史投影 `api_extra.go:2490-2506` 才有行）。vscode webview 与 web 共享 `useChatStream.ts`/`PeerDeliveryCard.vue`（`editors/vscode/webview/vite.config.ts:31` 别名 `@`→`frontend/src`），一处修两端生效。

### 症状 4：TUI 卡片文案是模型散文（UX）

即使走对路径，TUI 卡 body 仍是 `- to X: held by the receiving session; it has not seen your message yet. Usually …`。web 卡早已有人话文案（`locales/index.ts:4403-4414` 英 / `:1799-1810` 中）。TUI 全表面英文（无本地化基建），对齐 web 英文 locale 逐字。

### 症状 5：web/vscode 子代理队列预览泄露原始信封（预存同型，owner 裁决本期一并修）

`subagentInputPreview`（`api_extra.go:3488-3491`）直接返回 `run.SubagentInputPreview`（`pkg/run/subagent.go:2914-2920`），**不过 `peerQueuedLines`** → `publishSubagentPreview`（`api_extra.go:3472-3485`）→ web `SubagentTab.vue` → popover 原样画信封。note 不进子代理队列，此路径泄露的是信件信封。TUI 子代理视图无此问题（渲染期走 `peerQueuedLine`）。修法：三个 lane 各包 `peerQueuedLines`。

### 症状 6：转发通知卡/队列泄露包装（评审复现，owner 裁决本期一并修）

`peerForwardedToDispatcherNote`（`pkg/process/peer_inbound.go:66`）是第二条 `<system-reminder>` 包装通知：发给已结束子代理的 peer 消息经 `deliverToSubagent`（`peer_inbound.go:633-635`）→ `deliverToPrimary`（Origin=`peer`）转给主代理。`peerOriginCard(peer, note)` → 信封 reader 失败 → 信件卡 body=原始包装（活体+回放）；队列 `peerQueuedLine` 两 reader 都不认 → 原样；web `ChatView.vue:204-217` 在 `peerBody` 空时画 `content` → 原始包装。可达：peer 消息 addressed 给已 finished 的子代理。修法：`pkg/process` 新增 `PeerForwardedNoteDisplay`（从模板常量 `strings.Cut("%s")` 派生 head/tail，单源不重复字面量），插入与回执相同的五个显示点。

### 症状 7：压扁形态 note 的兜底仍可能泄露（评审探针复现 owner 截图形态）

owner 截图是「标签与散文同行」的压扁形态。现码无压扁路径（真实库 note 行全部多行规范，只读查询证实），但压扁 note 过形状闸门后 `ParsePeerReceiptSummary` 零行（无 `- to ` 行首），旧设计返回 false → 卡走 `peerDeliveryBody` 整行匹配失效、队列原样泄露。修法：`PeerReceiptDisplay` 闸门内零行分支用内部 `stripReceiptWrapper` 子串剥包装（去 `<system-reminder>`/`</system-reminder>`/`Peer message delivery update:` 子串、丢空行），cardBody 与 queueLine 均返回剥后文本、ok=true——**卡与队列都形状无关**（评审二轮 finding 6）。`peerDeliveryBody` 不改（压扁 note 已被派生接管）。不声称找到了现码压扁器（未找到），只把派生做成形状无关。

### 竞争解释排除

- 「TUI 活体卡也泄露标签」：真机证伪——steer 与空闲唤醒活体卡都干净；泄露在回放（origin 错存）、队列（未解包装）、转发通知（症状 6）。
- 「历史遗留 origin=peer 的 note 行需医治」：owner 真实库 `content LIKE '%Peer message delivery update%' AND parts LIKE '%"kind":"peer"%'` 零命中——不写医治代码（仓库裁决：不为不可达状态写防御）。

## 行为变化矩阵

| 场景 | 旧行为 | 新行为 | 刻意修订？ |
|---|---|---|---|
| TUI 队列中的 delivery note（主+子代理视图） | 原始包装+标题+列表 | 一行 `Delivery update: <name> (<Status>), …` | 是 |
| web/vscode 队列中的 delivery note | 原始包装 | 同上一行（引擎派生英文） | 是 |
| web/vscode 子代理队列中的 peer 信件（预存） | 原始信封 | sender 正文 | 是 |
| TUI Delivery 卡 body（活体/回放） | 模型散文 | 人话列表 `- X: Waiting for release (The other side has not seen it yet)` | 是 |
| TUI/gateway 空闲唤醒 note 落库 origin | `peer`（错） | `peer_status` | 是（根因） |
| web/vscode 活体 Delivery 卡 | 空列表 | 活体即有行 | 是 |
| 转发通知卡/队列（三端） | 原始包装 | 人话「A peer message for <name> arrived after that subagent finished; it was delivered to you.」/队列紧凑行 | 是（owner 裁决） |
| 未识别状态句（parser default 归 Expired） | TUI 原句 / web「Expired with no answer」 | 两端均显示引擎原句作 reason（owner 裁决） | 是 |
| 压扁形态 note（零行） | 卡/队列均泄露包装 | **TUI** 卡与队列经 `PeerReceiptDisplay` 闸门内子串剥包装→无标签；web 历史投影仍 0 行→空投递卡（预存，无标签泄露，见 Maintenance） | 是 |
| 人自己输入的队列消息含 `- to X:` 行 | 原样 | **原样**（派生先认 note 自身形状，不过匹配） | 否（保住） |
| 信件信封队列行（含引用 note 的信件） | sender 正文 | **sender 正文**（队列信封 reader 优先于 note 派生） | 否（保住） |
| peer 信件卡 | sender+正文 | 不变 | 否 |
| 转发通知 web 卡标题 | —（原泄露包装） | 「未知代理」+人话正文（owner 接受；无发送者名，随后紧跟真信件卡） | 是（owner 裁决） |
| 非 note 非信封队列文本 | 原样 | 原样 | 否 |
| web 投递卡 held/delivered/denied 文案 | 本地化人话 | 不变 | 否 |

## Current state（承重摘录，逐字）

`pkg/tui/chat_surface.go:83-87`：

```go
	parts := []llm.ContentPart{llm.Text(text)}
	row := llm.UserMessage(parts...)
	row.IsMeta = true
	row.Origin = state.MessageOriginPeer
	return s.dispatchUserTurnContent(ctx, strings.TrimSpace(sessionID), "peer", text, text, text, parts,
```

`pkg/tui/run.go:4559-4561` 接口 + `:4600-4602` 唯一调用点：

```go
type peerTurnDispatcher interface {
	DispatchPeerTurn(ctx context.Context, sessionID, envelope string) error
}
```
```go
	dispatch := func(ctx context.Context, session Session) error {
		return dispatcher.DispatchPeerTurn(ctx, sessionID, envelope)
	}
```

`pkg/tui/render.go:5050-5055`：

```go
func peerQueuedLine(text string) string {
	if _, body, ok := process.PeerEnvelopeDisplay(text); ok {
		return body
	}
	return text
}
```

`pkg/tui/commands.go:374-376` 卡片分支 + `:384-401` 兜底（按整行精确匹配剥 `<system-reminder>`/`</system-reminder>`/`Peer message delivery update:`，零行时返回原文）。

`pkg/gateway/run_control.go:46-58` `peerQueuedLines`（只解信封）；`:440-447` watchRunQueue peer 分支（只设 Origin+信封字段）；`:321-328` startReleasedPeerTurns（`PromptOrigin: state.MessageOriginPeer`）。

`pkg/gateway/serve_run.go:222-232` Wake（`PromptOrigin: state.MessageOriginPeer`）。

`pkg/gateway/api_extra.go:3488-3491`：

```go
func subagentInputPreview(r *run.Runner, sid, agentKey string) turn.PendingInputPreview {
	p := run.SubagentInputPreview(r, sid, agentKey)
	return turn.PendingInputPreview{PendingSteers: p.Steers, RejectedSteers: p.Rejected, QueuedMessages: p.FollowUp}
}
```

`pkg/gateway/api_extra.go:2486-2489` 历史 peer 分支（信封 reader 成功才设 PeerBody）：

```go
			if fromName, body, ok := process.PeerEnvelopeDisplay(m.Content); ok {
				m.PeerFromName = fromName
				m.PeerBody = body
				m.PeerMark, m.PeerTone = process.PeerMark(fromName, "")
			}
```

`pkg/process/peer_inbound.go:66` 转发通知模板（`%s`=子代理名）+ `:633-635` 发送点（`deliverToPrimary`，Origin=peer）。

`pkg/process/peer_outbound.go:698-742`：`ParsePeerReceiptSummary` 按行认 `- to ` 前缀（**无包装闸门**——人文本含该行会被误认）；`parsePeerReceiptRow` 归类六状态，未识别句归 Expired 且 Reason=原句；`PeerReceiptRow{Name, Status, Reason}`。

`pkg/event/run_events.go` `InputDeliveredPayload`（Text/Attachments/MentionImages/Origin/FromName/PeerMark/PeerTone/PeerBody，snake_case）。

`frontend/src/composables/useChatStream.ts:5852-5871` input_delivered 插入消息（无 peerReceipts）；历史映射先例 `:1292-1298`；`PeerReceipt` `:163-170` `{name,status,reason?,mark,tone}`。

`frontend/src/components/chat/PeerDeliveryCard.vue:66-80` `reasonLabel`：held/delivered/denied/expired 用 locale 句（**expired 忽略 reason**），default 用 reason。

web 英文人话词（`locales/index.ts:4403-4414`，引擎派生逐字对齐）：`Waiting for release / Delivered / Declined / Refused / Not delivered / Expired`；why：`The other side has not seen it yet / Released by the other side's user / Declined by the other side's user / Expired with no answer`。

仓库约定：显示派生单点归 `pkg/process`（`api_extra.go:2477-2480` 注释「one derivation every surface shares」）；不新增生产文件、不新增跨层 import（`pkg/architecture` 门禁）；注释解释「为什么」跟随所在文件；**UI 文案不用 em dash**。

## Commands you will need

| Purpose | Command | Expected |
|---|---|---|
| Go 定点 process | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go test -tags fts5 ./pkg/process -run 'TestPeerReceiptDisplay\|TestPeerForwardedNoteDisplay' -count=1` | ok |
| Go 定点 tui | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestReplayDrawsAPeerDeliveryNoteAsItsCard\|TestPeerDeliveryCardRendersMarkdown\|TestPeerQueuedLineShowsDeliveryNotePlain\|TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin\|TestPeerOriginCardForwardedNote' -count=1` | ok |
| Go 定点 gateway | `CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'TestWatchRunQueuePublishesDeliveryNoteReceipts\|TestPeerQueuedLinesShowsDeliveryNotePlain\|TestSubagentInputPreviewUnwrapsPeerLetter\|TestStartReleasedPeerTurnsKeepsNoteOrigin\|TestPeerWakeKeepsTheNoteOrigin' -count=1` | ok |
| Go 包级回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/tui ./pkg/gateway ./pkg/turn ./pkg/run ./pkg/event -count=1` | 全 ok（tui ~210s、process ~230s，timeout 给足） |
| 前端 | `cd frontend && pnpm test && pnpm typecheck` | 全 pass / exit 0 |
| webview 回归 | `cd editors/vscode/webview && pnpm test && pnpm typecheck` | 全 pass / exit 0 |
| vet/gofmt | `CGO_ENABLED=1 go vet -tags fts5 ./...`；`gofmt -l cmd pkg third_party plugins` | exit 0；无输出 |
| 真机构建 | `CGO_ENABLED=1 go build -tags fts5 -o "$TMPDIR/fb-peer-a/forebrain" ./cmd/forebrain` | exit 0（**必须 -tags fts5**） |

## Scope

**In scope**：

- `pkg/process/peer_outbound.go`(+`_test.go`) — `PeerReceiptDisplay`（带形状闸门）+ `peerReceiptWords`
- `pkg/process/peer_inbound.go`(+`_test.go`) — `PeerForwardedNoteDisplay`（模板单源派生）
- `pkg/event/run_events.go` — `InputDeliveredPayload.PeerReceipts` + `InputDeliveredReceipt`
- `pkg/tui/commands.go` — peer_status 分支用新派生；peer 分支信封失败后认转发通知（`peerDeliveryBody` 不改）
- `pkg/tui/render.go` — `peerQueuedLine` 认 note/转发通知
- `pkg/tui/chat_surface.go`、`pkg/tui/run.go` — `DispatchPeerTurn` origin 透传
- `pkg/tui/commands_test.go`、`render_test.go`、`chat_session_test.go` — 断言更新+新回归
- `pkg/gateway/run_control.go` — `peerQueuedLines`、watchRunQueue 回执行+转发 peerBody、startReleasedPeerTurns origin
- `pkg/gateway/serve_run.go` — Wake origin
- `pkg/gateway/api_extra.go` — **仅** `subagentInputPreview` 与历史 peer 分支（转发通知 peerBody）
- `pkg/gateway/run_control_test.go` — 新测试
- `frontend/src/composables/useChatStream.ts`(+`.test.ts`) — input_delivered 读回执行
- `frontend/src/components/chat/PeerDeliveryCard.vue` — `reasonLabel` expired 一行：有 reason 显示 reason；**新建** `PeerDeliveryCard.test.ts`
- `plans/README.md` — 索引行
- **删除** `pkg/tui/zz_probe_delivery_test.go`（Step 0）

**Out of scope**：

- `peerSummaryTemplate`/`peerReceiptLine`/`ParsePeerReceiptSummary` 解析逻辑、`peerForwardedToDispatcherNote` 模板字面量 — 模型Facing 契约不动（`peer_outbound_test.go:397` 钉住）。
- `frontend/src/locales/index.ts` — 文案已人话，不动。
- `editors/vscode/**` — webview 别名共享前端代码，零改动生效。
- `pkg/run/turn_input.go`、`pkg/peer/display.go` — 队列存原文与信封 reader 不动。
- 子代理 `SubagentInputDeliveredPayload` — note/转发通知都不发子代理。
- 历史错 origin 行医治 — owner 库零命中。
- `.worktrees/plan-review-121378751/` — 评审方隔离试改，不碰。
- `pkg/channel`、held overlay//peers — 信件专用，无 note 泄露（评审核实）。

## Git workflow

owner 常设裁决：**直接在当前主树源码实施，不用 worktree、不 commit**；改动留工作区由 owner 审阅。计划文件禁止 commit。不 push、不合并。并行 agent forebrain-harness-a7 的 plans/421 零 Go 改动、与本计划零文件交集（已 peer 互避）。

## Steps

### Step 0: 删除起草者遗留探针

`rm pkg/tui/zz_probe_delivery_test.go`（untracked，标注 DELETE ME，非基线文件）。

**Verify**: `test ! -e pkg/tui/zz_probe_delivery_test.go` exit 0。

### Step 1: 引擎单点显示派生（pkg/process）

**1a. `PeerReceiptDisplay`（peer_outbound.go，ParsePeerReceiptSummary 旁）**：

```go
func PeerReceiptDisplay(content string) (cardBody, queueLine string, ok bool)
```

**先闸门**：`strings.Contains(content, "<system-reminder>") && strings.Contains(content, "Peer message delivery update:")` 不满足 → `"","",false`（保住人自己输入的含 `- to X:` 行文本，评审 finding 2）。再 `ParsePeerReceiptSummary`：**rows>0** → 每行经 `peerReceiptWords(row) (status, why string)`：held→`"Waiting for release","The other side has not seen it yet"`；delivered→`"Delivered","Released by the other side's user"`；denied→`"Declined","Declined by the other side's user"`；refused→`"Refused",row.Reason`；dropped→`"Not delivered",row.Reason`；default（expired/未识别）→`"Expired", row.Reason 非空 ? row.Reason : "Expired with no answer"`（owner 裁决：未识别句显示引擎原句）；cardBody 行 `- <Name>: <status> (<why>)` 以 `\n` 连，queueLine `"Delivery update: "` + 各 `<Name> (<status>)` 以 `", "` 连。**rows==0（压扁形态，闸门过但无 `- to ` 行）→ 内部 `stripReceiptWrapper(content)` 子串剥包装**（`ReplaceAll` 去 `<system-reminder>`/`</system-reminder>`/`Peer message delivery update:`，逐行 TrimSpace 丢空行 join）：cardBody=剥后文本，queueLine=`"Delivery update: "`+剥后文本折叠单行（`strings.Join(strings.Fields(…)," ")`），**ok=true**——卡与队列均无标签（评审二轮 finding 6：队列也要形状无关）。不用 em dash。`stripReceiptWrapper` 为 process 内部 helper，仅此处用；TUI `peerDeliveryBody` 保持原样作闸门失败兜底（压扁 note 已被本派生 ok=true 接管，不再落到它）。

**1b. `PeerForwardedNoteDisplay`（peer_inbound.go，模板常量旁）**：

```go
func PeerForwardedNoteDisplay(content string) (body, queueLine string, ok bool)
```

从 `peerForwardedToDispatcherNote` 用 `strings.Cut(…,"%s")` 取 head/tail（单源，不重复字面量）；`strings.HasPrefix(s,head) && strings.HasSuffix(s,tail)` 且中段非空无换行 → name=中段。body=`"A peer message for "+name+" arrived after that subagent finished; it was delivered to you."`；queueLine=`"Message for "+name+" forwarded to you"`。否则 false。

**Verify**: `TestPeerReceiptDisplay`（含人文本不过匹配用例）+ `TestPeerForwardedNoteDisplay` → 定点 ok。

### Step 2: 事件载荷携带回执行（pkg/event）

`InputDeliveredPayload` 增 `PeerReceipts []InputDeliveredReceipt json:"peer_receipts,omitempty"`；新类型 `InputDeliveredReceipt` 字段/json 逐字镜像 `peerReceiptRow`（`api_extra.go:2550-2556`）：name/status/reason(omitempty)/mark/tone。

**Verify**: `go build -tags fts5 ./pkg/event ./pkg/gateway ./pkg/tui` exit 0。

### Step 3: TUI 卡片与队列行

- `commands.go` peer_status 分支：`PeerReceiptDisplay` ok → 用 cardBody；否则 `peerDeliveryBody` 兜底（闸门失败的非 note 形状）。
- `commands.go` peer 分支：信封 reader 失败后 `PeerForwardedNoteDisplay` ok → `Message{Kind:MsgKindSystem, Title:"Forwarded message", Content:body, MarkdownBody:true}`；否则原信件逻辑。
- `render.go` `peerQueuedLine`：**信封优先**——`PeerEnvelopeDisplay` ok → sender 正文；否则 note（`PeerReceiptDisplay` queueLine）→ 转发通知（`PeerForwardedNoteDisplay` queueLine）→ 原样。信封优先保住「信件引用 note」形状（评审二轮 finding 1：note/转发通知都不是信封，信封优先对它们无副作用；note 派生在前会把引用 note 的信件误改写）。
- `peerDeliveryBody` **不改**（压扁 note 已由 `PeerReceiptDisplay` 闸门内剥包装接管）。

**Verify**: 更新 `TestReplayDrawsAPeerDeliveryNoteAsItsCard`/`TestPeerDeliveryCardRendersMarkdown` + 新 `TestPeerQueuedLineShowsDeliveryNotePlain`/`TestPeerOriginCardForwardedNote`/压扁兜底用例 → 定点 ok。

### Step 4: TUI 空闲唤醒 origin 透传（根因修）

- `run.go` 接口改 `DispatchPeerTurn(ctx, sessionID, envelope, origin string) error`；调用点传 `prompt.Origin`。
- `chat_surface.go` 增 `origin string` 参数，`row.Origin = origin`；doc 注释改「the prompt's own origin」。

**红态证明**（评审 finding 5：签名变 arity，测试先写会编译红而非断言红）：先改签名+测试，再用 `-overlay` 把 `row.Origin = origin` 换回 `row.Origin = state.MessageOriginPeer`（保持新签名，可编译）→ `TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin` 断言红；恢复后绿。overlay 写法：把基线版 `chat_surface.go`（仅该行换回硬编码、其余同新码）存到 `$TMPDIR/overlay_chat_surface.go`，写映射 `{"Replace": {"<repo绝对路径>/pkg/tui/chat_surface.go": "<TMPDIR绝对路径>/overlay_chat_surface.go"}}` 到 `$TMPDIR/overlay.json`，跑 `CGO_ENABLED=1 go test -tags fts5 -overlay "$TMPDIR/overlay.json" ./pkg/tui -run TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin -count=1`。真机 S3 基线红态已取证。

**Verify**: 定点 ok；`go build -tags fts5 ./pkg/tui` exit 0。

### Step 5: gateway 五处

- `peerQueuedLines`：**信封优先** → note → 转发通知 → 原样（与 TUI 同序，评审二轮 finding 1）。
- `watchRunQueue` peer 分支：`peer_status` → 填 `payload.PeerReceipts`（逐行 `PeerMark`）；否则信封分支；信封失败再 `PeerForwardedNoteDisplay` → `payload.PeerBody=body`。
- `serve_run.go` Wake：`PromptOrigin: p.Origin`。
- `startReleasedPeerTurns`：`PromptOrigin: in.Origin`。
- `api_extra.go`：`subagentInputPreview` 三 lane 包 `peerQueuedLines`；历史 peer 分支信封失败后 `PeerForwardedNoteDisplay` → `m.PeerBody=body`。

**Verify**: 新 gateway 测试 → 定点 ok。

### Step 6: 前端（web+vscode 共享）

- `useChatStream.ts` input_delivered：读 `payload.peerReceipts ?? payload.peer_receipts`（数组才认），**逐行强转** `PeerReceipt`（`String(name/status/mark)`、`Number(tone)||0`、reason 非空才带；payload 是 `Record<string,unknown>`，不得 spread），非空时插入消息带 `peerReceipts`（镜像 `:1298`）。
- `PeerDeliveryCard.vue` `reasonLabel`：`case 'expired': return reason || t('chat.peerReceiptExpiredWhy')`（owner 裁决，与引擎词表对齐）。**新增 `PeerDeliveryCard.test.ts`**（仿 `PeerMessageCard.test.ts`）：expired 带 reason → 显示 reason；expired 无 reason → locale 句（评审二轮 finding 3）。

**Verify**: 新 vitest 用例 → `pnpm test`/`typecheck` 全 pass；webview `pnpm test`/`typecheck` 全 pass。

### Step 7: 包级回归 + 门禁

跑 Commands 包级回归、vet、gofmt。`pkg/architecture` 预存红＝`TestTestFilesCorrespondToProductionFiles` 报**四条**孤儿测试（`pkg/gateway/login_lock_test.go`、`pkg/gateway/serve_core_test.go`、`pkg/lsp/jsonrpc_limit_test.go`、`pkg/tui/deliverables_outcome_test.go`，基线即红，Step 0 删探针后不再多第五条）——其余全绿。

**Verify**: 全 ok（除上述预存红）；gofmt 空；vet 0。

### Step 8: 真机验收（tmux，复用复现环境）

重建二进制到 fb-peer-a 并复制到 fb-peer-b。重启 B（hang）/A（按场景）。peer env 内联 pane 命令。逐场景 capture-pane 取证：

- **S1 队列人话**：A 脚本 `[peer_send, shell sleep 15]`，submit ~6s 截屏：队列行 `↳ Delivery update: proj-eb (Waiting for release)`，无 `<system-reminder>`/标题。
- **S2 活体卡人话**：sleep 结束截屏：`● Delivery` body `└ - proj-eb: Waiting for release (The other side has not seen it yet)`，无标签。
- **S3 空闲唤醒+回放（根因回归）**：A 单 `peer_send` 无 delay，turn ~1s 结束、note 唤醒；活体卡干净后 kill，`resume <sid>` 重启；回放必须 `● Delivery` 人话卡，不得「Received a message from another agent」+标签；sqlite3 断言 note 行 parts 含 `"kind":"peer_status"`。
- **S4 信件回归**：peer_send 卡 `↗ Sent a message to proj-eb` 不变；信封队列回归在 `TestPeerQueuedLineShowsDeliveryNotePlain`/`TestPeerQueuedLinesShowsDeliveryNotePlain` 信封态。
- **S5 gateway 载荷探针**：A home 起 gateway（隔离 peer 目录、另选端口），ws bind 后触发 note steer，断言 `input_delivered` 含 `origin:"peer_status"`+非空 `peer_receipts`，`pending_input_updated` 队列串 `Delivery update: …` 无标签。成本过高则退化为 run_control_test 载荷断言+前端用例，报告注明 web 真机留 owner 目视。
- **S6 转发通知**：单测覆盖（`TestPeerForwardedNoteDisplay`/`TestPeerOriginCardForwardedNote`/gateway peerBody）；真机需「peer 消息发给已结束子代理」，fake provider 驱动成本高，留 owner 手工自验（路径：dispatch 子代理→等其结束→peer_send 到该子代理名）。

清理：kill fb-a/fb-b、杀 provider；隔离 home 默认保留供复核，报告路径。

## Test plan

新测试：

1. `pkg/process/peer_outbound_test.go` `TestPeerReceiptDisplay`：规范单/多 recipient → cardBody/queueLine 人话、无包装词；refused/dropped 保留 reason；**未识别句 → reason=原句**；非 note → false；空串 → false；**人文本 `please reword:\n- to builder: nothing delivered\n- to docs-site: ping` → false（不过匹配，评审 finding 2）**。
2. `pkg/process/peer_inbound_test.go` `TestPeerForwardedNoteDisplay`：规范模板（fmt.Sprintf 名）→ name+人话 body/queueLine；非 note/信封 → false。
3. `pkg/tui/render_test.go` `TestPeerQueuedLineShowsDeliveryNotePlain`：note→紧凑行；转发通知→紧凑行；信封→sender 正文；普通文本→原样。
4. `pkg/tui/commands_test.go` `TestPeerOriginCardForwardedNote`：origin=peer+转发通知 → 系统卡「Forwarded message」人话 body（活体+replayTurnsToRenderer 回放）。
5. `pkg/tui/chat_session_test.go` `TestDispatchPeerTurnKeepsTheDeliveryNoteOrigin`：`newCharacterizationSession(t, scriptedLLM{…})`（先例 `:6268`）+Ensure，调 `DispatchPeerTurn(ctx,sid,note,peer_status)`，落库行 origin==peer_status；第二例信件保持 peer。红态用 Step 4 overlay 法。
6. `pkg/tui` 压扁用例：压扁 note（`strings.Fields` join）经 `PeerReceiptDisplay` → ok=true、cardBody 与 queueLine 均无 `<system-reminder>`/标题；`peerQueuedLine(压扁note)` 无包装（评审二轮 finding 6：队列也形状无关）。
7. `pkg/tui/render_test.go` 信件引用 note 用例：信封 body 内含 `<system-reminder>\nPeer message delivery update:\n- to me: held …` → `peerQueuedLine` 返回 sender 正文（信封优先），**不**被改写成 Delivery update（评审二轮 finding 1）。
8. `pkg/gateway/run_control_test.go`：`TestPeerQueuedLinesShowsDeliveryNotePlain`（note/转发/信封/普通四态＋信封引用 note 态）；`TestWatchRunQueuePublishesDeliveryNoteReceipts`（先例 `:3450`）；`TestSubagentInputPreviewUnwrapsPeerLetter`；`TestStartReleasedPeerTurnsKeepsNoteOrigin`/`TestPeerWakeKeepsTheNoteOrigin`（夹具参照 `approval_test.go:1237` `&Server{Actions,RunRT,Runner,Core:turn.New(),Sessions}`+LLM override；PersistUserTurn 在协程内，轮询等待落库，不得同步断言）。
9. `frontend/src/composables/useChatStream.test.ts`：input_delivered 带 origin peer_status+peer_receipts → 消息 peerReceipts 非空（先例 `:3370`）；旧事件无 receipts → 无 peerReceipts。
10. `frontend/src/components/chat/PeerDeliveryCard.test.ts`（新建，仿 `PeerMessageCard.test.ts`）：expired 带 reason → 显示 reason；expired 无 reason → locale 句。

既有断言更新：

- `commands_test.go:1455` Content 改 `- builder: Delivered (Released by the other side's user)`；无包装断言保留。
- `render_test.go:1718` fixture 改新人话；**续行悬挂用真超宽行**（长 refused reason，如 `- to docs-site: refused (the receiving session declined this message because its operator is away)`），旧未识别句 fixture 归 Expired 行短不换行。
- `chat_session_test.go:10062` note 换行保留断言不变。
- `api_extra_test.go:10566`、`peer_outbound_test.go:397` 模板/历史契约不变。

## Done criteria（全须成立）

- [ ] Drift check 开工为空（或按 STOP 处理）。
- [ ] 六包回归全 ok；前端+webview test/typecheck exit 0；vet 0；gofmt 空。
- [ ] `grep -n "row.Origin = state.MessageOriginPeer" pkg/tui/chat_surface.go` 零；`grep -n "PromptOrigin: state.MessageOriginPeer" pkg/gateway/serve_run.go pkg/gateway/run_control.go` 零。
- [ ] `grep -n "PeerReceiptDisplay" pkg/tui/commands.go pkg/tui/render.go pkg/gateway/run_control.go` 各 ≥1；`grep -n "PeerForwardedNoteDisplay" pkg/tui/commands.go pkg/tui/render.go pkg/gateway/run_control.go pkg/gateway/api_extra.go` 各 ≥1。
- [ ] `grep -n 'Contains(content, "<system-reminder>")' pkg/process/peer_outbound.go` ≥1（形状闸门）。
- [ ] `test ! -e pkg/tui/zz_probe_delivery_test.go` exit 0。
- [ ] `grep -n "peerQueuedLines(p.Steers)" pkg/gateway/api_extra.go` ≥1。
- [ ] 真机 S1/S2/S3 截屏：队列/卡无 `<system-reminder>`；S3 origin=peer_status。
- [ ] `git status --porcelain` 改动 ⊆ In scope（plans/ 除外）；零 commit。
- [ ] `plans/README.md` 状态行更新。

## STOP conditions

- Current state 摘录与现码不符。
- 验证两次合理修复后仍失败。
- 需改 Out of scope 文件（尤其模板字面量/解析器/locale）。
- 「note/转发通知只走 deliverPrimary、origin 必非空」被证伪（第三硬编码 origin 路径）——停下报告并入。
- 真机 `no such module: fts5`：构建漏 tag，修命令。
- S5/S6 真机驱动成本过高：按退化路径执行并如实报告。

## Maintenance notes

- **词表同步**：`peerReceiptWords` 英文词与 `locales/index.ts` `chat.peerReceipt*` 逐字一致；`reasonLabel` expired「有 reason 显示 reason」规则两端镜像。改一处须同步。新状态须进 `parsePeerReceiptRow`/`peerReceiptWords`/web locale 三处。
- 转发通知人话文案从模板常量 `Cut("%s")` 单源派生；改模板字面量须同步 `PeerForwardedNoteDisplay` 的 head/tail 匹配（同文件，编译器不咬，reviewer 盯）。
- 队列显示顺序**信封优先**于 note/转发派生：note/转发通知都不是信封，信封优先对它们无副作用，但保住「信件引用 note」形状不被误改写。改顺序须重跑信件引用用例。
- 转发通知 web 卡标题「未知代理」（owner 接受）：无发送者名，复用信件卡；正文三端一致，随后紧跟真信件卡。若将来要独立卡形状需事件载荷新字段＋前端分支，另立计划。
- 队列行引擎派生英文：web 中文界面队列该行英文（与信件队列显示 sender 原文同例）；投递卡本体本地化。队列本地化需结构化 `PendingInputPreview`——另立计划。
- 历史错 origin 行不医治（owner 库零命中）。
- `peerDeliveryBody` 对真实 peer_status 行已不可达（`PeerReceiptDisplay` 闸门过即接管：rows>0 人话 / 零行剥包装），仅服务无包装的内容（闸门失败兜底）。保留是刻意，勿误以为它仍是主路径。
- web 压扁 note 空卡：历史投影（`api_extra.go:2490`）直调 `ParsePeerReceiptSummary`，压扁形态 0 行→`PeerDeliveryCard` 空列表（无标签泄露）。现码无压扁路径、真实库零命中，故本期只文档化；要 web 也显示剥后文本需事件/历史载荷新字段，另立计划。
- `DispatchPeerTurn` 增 origin 参数；将来需更多 prompt 字段考虑改传 `process.PeerPrompt`。
- 复现/验收配方（tmux 内联 env、fb_config patch、隔离 peer 目录）值得固化进 run-forebrain skill——本期不改 skill。
## Implementation Status

**VERDICT: APPROVE**（tech lead 独立复核，2026-12-01）。执行器 alibaba/deepseek-v4.1-flash-1017，worktree `.worktrees/peer-delivery-note-plain-display`／分支同名，提交 `baca3d88`（父 `1275ff9e`）。**已按 owner 指令 ff-only 落 dev（`1275ff9e..baca3d88`，2026-12-01，未 push）；worktree 与同名分支已清理。** 落 dev 门禁复跑：`go build -tags fts5 ./cmd/forebrain` exit 0＋process/tui/gateway 定点全 ok。主树 a7 plan 421 的未提交 WIP（skills 迁移）与 plans/ 改动原样保留，未触碰。

**基线说明**：派发时主树 HEAD 已从计划基线 `27afd5d5` 前移到 `1275ff9e`（并行 agent a7 的 plan 421「run-forebrain harness peer 隔离」在派发窗口内落 dev）。worktree 从 `1275ff9e` 起；该提交只动 `.claude/.forebrain` skills harness 文件，**不触碰本计划任何源码文件**，故计划漂移检查仍有效。scope 复核以 `1275ff9e..HEAD` 为准。

**复核亲跑（不采信执行器报告）**：
- 六包回归 `go test -tags fts5 ./pkg/process ./pkg/tui ./pkg/gateway ./pkg/turn ./pkg/run ./pkg/event -count=1` → 全 ok（process 236.6s／tui 212.6s／gateway 13.2s／turn 6.4s／run 48.5s／event 1.8s）。
- `frontend pnpm test` → 201 文件／1685 用例全 pass；`pnpm typecheck` exit 0。`editors/vscode/webview pnpm test` → 8 文件／92 用例全 pass；`typecheck` exit 0。
- `go vet -tags fts5`（四改动包）exit 0；`gofmt -l` 空。
- grep 判据全中：三处硬编码 origin 零命中；`PeerReceiptDisplay`/`PeerForwardedNoteDisplay` 各显示点 ≥1；形状闸门 ≥1；`peerQueuedLines(p.Steers)` ≥1；探针文件不存在。
- **scope**：`git diff --stat 1275ff9e..HEAD` = 20 文件，全在 In scope；无新增生产文件（`wakePeerTurn` 是既有文件内的方法）；plans/ 与计划文件执行器未动（由 reviewer 维护）。
- **architecture**：worktree 红＝TestPackageShape(36>35)／TestEveryPackageHasDocGo／TestPackagesStayUnderThirtyProductionFiles(gateway 36>34)／TestTestFilesCorrespondToProductionFiles(4 孤儿)／TestWebBuildLoadsNoExternalAsset(fresh worktree 无 dist)。逐条与主树基线 `1275ff9e` 对照：前四条基线即红（**执行器零新增**），dist 条为 fresh-worktree 产物。主树另有的 TestFileNamesHaveAtMostTwoUnderscores 红仅因起草者探针（已删）。
- **真机 S3 独立复跑**：以 worktree 提交码重建二进制，resume 执行器会话 `cli-86c23d76`（其 note 行 id=50 parts 尾 `"kind":"peer_status"`），回放逐字 `● Delivery └ - proj-61: Waiting for release (The other side has not seen it yet)`——**不再是「↘ Received a message from another agent」+`<system-reminder>` 包装**（owner 报障形态）。同屏 `↗ Sent a message to proj-61` 信件卡不变（S4）。S1/S2 执行器已取证（队列 `↳ Delivery update: proj-61 (Waiting for release)`、活体卡同 S3 文案）；S5/S6 按计划退化由单测覆盖。
- **测试审计**：新测试均断言实义——process 九态逐字卡/队列文案+无包装词+人文本不过闸门+压扁形态；forwarded 单源派生+非 note 拒认；TUI origin 回归查真库（note→peer_status、letter→peer）+活体/回放一致；gateway 真 RunStore 事件反解 receipts/转发 body+子代理队列解信封+两 origin 门（异步轮询落库）；前端 receipts 有/无两态+PeerDeliveryCard expired 带/不带 reason。执行器另以 `-overlay` 证红态（origin 换回硬编码→断言红）。

**有据偏差（均接受）**：
1. `serve_run.go` Wake 内联闭包抽成 `(*Server).wakePeerTurn(ctx, p, surface)`（逐字等价，闭包仅委派）——为让 Wake origin 可单测。in scope、最小、服务于计划意图。
2. S5/S6 真机退化：web/vscode 活体载荷由 `TestWatchRunQueuePublishesDeliveryNoteReceipts`（真 RunStore）+前端两例覆盖；转发通知 web/vscode 真机显示留 owner 目视（路径：dispatch 子代理→等结束→peer_send 到该子代理名）。理由：驱动隔离 gateway+ws 客户端成本高、fresh worktree 无 dist。计划已声明此退化。
3. 计划 Step 7 低估了预存 architecture 红（只列 4 孤儿；基线另有 36 包/doc.go/gateway 36 文件三条）。执行器如实全报，复核证实零新增——计划文本瑕疵，非执行器过。

**执行器环境维护（不影响源码）**：中途数据卷写满，按 macos-disk-reclaim skill 只清可再生缓存（UDisplayLog/qoder-updater/gopls 缓存、六天历史日志、brew cleanup），未动 go-build/JetBrains/状态库；webview `pnpm install` catalog 报错经 frontend link 绕过（test/typecheck 仍过）；frontend 首跑 4 个既有 vitest teardown 抖动，重跑全绿。

**未完成/留 owner**：S5/S6 web/vscode 真机目视；合并 worktree 分支到 dev（owner 决定）；主树有 a7 plan 421 的未提交 WIP（`.claude/skills/run-forebrain` 删除/迁 `.forebrain`），合并时需注意——**不属本计划，未触碰**。

**清理**：复核用 tmux fb-a/fb-b 与 provider 已 kill；起草者主树探针 `pkg/tui/zz_probe_delivery_test.go` 已删；隔离 home `$TMPDIR/fb-peer-{a,b,reg,socks}` 保留供 owner 复核。
