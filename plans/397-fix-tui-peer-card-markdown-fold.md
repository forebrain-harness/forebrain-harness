# Plan 397: TUI peer 消息卡 output 按 Markdown 渲染、超 3 行折叠（peer_send 同类一并修）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat 46022f7c -- pkg/run/turn_input.go pkg/run/turn_input_test.go pkg/tui/render.go pkg/tui/reducer.go pkg/tui/tty_session.go pkg/tui/render_test.go pkg/tui/reducer_test.go pkg/tui/chat_session_test.go pkg/tui/commands_test.go pkg/gateway/run_control_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json`
> and `git status --porcelain -- <same paths>`. If any in-scope file has
> changed since this plan was written — committed or not — compare the
> "Current state" excerpts against the live code before proceeding; on a
> content mismatch, treat it as a STOP condition (moved line numbers alone
> are not drift; re-locate by symbol/full signature, never by bare prefix).
> 基线 `46022f7c` 已含并行会话 59 的 gateway 跨进程 peer 删除（只动
> process/peers.go、process/peer_inbound.go、state/session_store.go 及对应测试，
> 不触本计划 in-scope 生产文件）；该提交删了一条 SQLite statement 未重生成快照，
> 由本计划 Step 6 重生成（owner 裁决）。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `46022f7c` (dev), 2026-11-29
- **Landing name**: `plans/397-fix-tui-peer-card-markdown-fold.md`（批准后落盘并追加 README 索引行；本会话计划文件即本文）

## Owner 裁决（2026-11-29，user_interaction 四项均取推荐）

1. **body 前缀**：接受 peer 卡 output 归一为工具卡约定 `  └ `/续行 `    `（随附 └ glyph 视觉变化）。
2. **3 行预览**：接受固定 3 行预算；Markdown 块间空行占格可接受，验收截图直接给 owner 目视。
3. **sqlite 快照红**：本期重生成（`46022f7c` 删 statement 属刻意变更），门禁转绿。
4. **web 连带面**：在共享队列修根因；web live `PeerBody` 随之变多行（同类 bug 顺带修好）；
   更新钉压行的 gateway 测试断言+注释，回归集加 `./pkg/gateway`，行为矩阵补 web 行。

## Why this matters

owner 截图报障：TUI 主 conversation 收到 subagent 报告时，`↘ Received a message
from <sender>` 卡的 output 区域把整篇 Markdown 压成一大段（`# 标题`、`## 判定表`、
表格、列表全部变成内联字面量），且不像工具卡那样超 3 行折叠并画
`··· N more lines (click to expand)`。真机复现已证实（见 §Reproduction）：模型与
落库行都拿到正确的多行 Markdown（21 个换行），**只有显示副本被压行**；折叠则因
peer 卡所属的 FrameSystem 不在折叠白名单而从未发生。同族评审还发现 peer_send 卡
把模型写的 Markdown 消息纯文本展示并静默截断到 3 行（无披露）。owner 要求本期
一并修复所有同类问题（常设裁决：预存/相邻缺陷不另立计划，直接修）。

## Current state（根因链，file:line 均经实读与真机/overlay 复核）

角色一览：
- `pkg/run/turn_input.go` — 会话输入队列（steer/follow-up/rejected 三道）；**根因 1 所在**。
- `pkg/tui/run.go` — live 交付卡与 parked peer turn 的装配；读被压行的 `in.Text`。
- `pkg/tui/commands.go:351-378` — `peerOriginCard`：peer 族卡的唯一定义（正确，不改）。
- `pkg/tui/render.go` — `renderCompactFrame` 全量渲染；peer Markdown body 前缀与 peer_send body 形状。
- `pkg/tui/reducer.go` — 折叠（`foldBlockLines`/`toolBodyLines`）、点击（`toggleAtScreenRow`）、折叠头 marker（`statusMarker`）。
- `pkg/tui/tty_session.go:1358-1394` — `collapsibleKind`/`frameCollapsible`：折叠白名单；**根因 2 所在**。
- `pkg/gateway/run_control.go:442-446` — web live `InputDelivered.PeerBody` 由 `in.Text` 派生（F1 连带面）。

### 根因 1：队列把 peer 信的显示副本压成单行

`pkg/run/turn_input.go:1219`：
```go
func cleanInputText(in Input) string { return strings.Join(strings.Fields(in.Text), " ") }
```
`steer()` 对**所有** origin 应用它（`turn_input.go:861-869`）：
```go
func (q *InputQueue) steer(in Input, respectClosed bool) bool {
	if q == nil {
		return false
	}
	in = cloneInput(in)
	in.Text = cleanInputText(in)
	if in.Text == "" {
		in.Text = strings.Join(strings.Fields(llm.TextWithoutImageSourceNotes(in.Parts)), " ")
	}
```
`FollowUp()` 同（`turn_input.go:930-931`）。`strings.Fields` 把换行/缩进全部折叠成
单空格。peer 信（`Origin=state.MessageOriginPeer` / `MessageOriginPeerStatus`）是
别的 agent 写的 Markdown，不是人在终端敲的输入；模型读的是 `in.Parts`
（`steerParts`，`turn_input.go:912-921`，原样），所以**只有 `in.Text` 这份显示/兜底
副本被毁**。消费点因此出错：

1. live steer 卡：`pkg/tui/run.go:3370-3382 renderDeliveredInputCards` →
   `:3375 peerOriginCard(in.Origin, in.Text)` → 卡 Content 单行 →
   `render.go:2577-2589` 的 Markdown 渲染只剩内联 span（截图症状）。
2. queued peer 信（更重：**模型输入也被毁**）：`pkg/run/peer_tools.go:356-366
   peerSendToDispatcher` 的 `Input{Text, Parts, Origin}` **不带 Payload**；dispatcher
   idle 时 `rt==nil` → rejected lane（Text 已压行）→ 下一个 boundary
   `pkg/tui/run.go:4701-4707` → `parkQueuedPeerTurns`（`run.go:3293-3306`）：
   ```go
   if prompt, ok := in.Payload.(process.PeerPrompt); ok {
       s.setPeerDue(prompt)
       continue
   }
   if statepkg.IsPeerOrigin(in.Origin) {
       s.setPeerDue(process.PeerPrompt{SessionID: s.sessionID, Text: in.Text, Origin: in.Origin})
   }
   ```
   无 Payload 分支读压行的 `in.Text` → `executePeerTurn`（`run.go:4556-4592`）既画
   压行卡、又把压行 envelope 经 `DispatchPeerTurn` 交给模型。
   （带 Payload 的 `process.peerInput`，`pkg/process/peer_inbound.go:713`，不受此分支
   影响——但 live 卡仍读 `in.Text`，故根因 1 统一在队列修。）
3. web live：`pkg/gateway/run_control.go:442-446` 以 `in.Text` 经
   `PeerEnvelopeDisplay` 派生 `PeerBody` → web live 同样单行（F1 顺带修好；
   `run_control_test.go:3306 TestRunQueueDeliveredAgentMessageCarriesTheLetterBody`
   :3332-3335 把压行钉成不变量，需随契约更新）。web replay
   （`api_extra.go:2481`）读 DB 原文（本就多行），F1 后 live/replay 一致。

对照正确实现（归一目标）：子代理视图 `pkg/run/subagent.go:1019-1065
publishInputDelivered` 读 `entry.Display` → `entry.Parts`，注释明言 "The text
travels as it was written, newlines kept"。主 conversation 路径偏离了它。

### 根因 2：peer 族卡不在折叠白名单，且折叠机器认不出它的 body

- `pkg/tui/tty_session.go:1363-1373 collapsibleKind` 只含
  `FrameThinking/FrameTool/FrameMemoryCompact/FrameDeliverables`；peer 族卡是
  `FrameSystem`（`commands.go:373/375`、`run.go:3377/4580`、`reducer.go:1916`），
  故 `frameCollapsible`（:1381-1394）恒 false → 永不折叠、无 hint。
- 即便加入白名单，`foldBlockLines` 的 body 提取 `toolBodyLines`
  （`reducer.go:3762-3770`）只认 `"  └ "` 开头的 body 行（注释："Every body a
  collapsible block draws opens on '  └ '"），而 peer Markdown body 的前缀是
  `"  "`（`render.go:2586 prefixLines(md, "  ", "  ")`）→ body 恒 nil → 不折叠。
- 折叠头 marker：`statusMarker`（`reducer.go:4071-4116`）不读 `f.Marker`（全量渲染
  在 `render.go:2201-2207` 读），折叠后 ↘ 会变 ●。
- 折叠头文案：`foldBlockLines:3624 headerSummary := ToolDisplayHeader(b.displayFrame(), cwd)`
  对非 tool 帧经 `displayFrameOf`（tool_header.go:16-21）清 Status 后落
  `tool.DisplayHeaderParts` default 分支（pkg/tool/header_parts.go:557-575）→
  `action="Called"`＋target=title → 折叠头变 `↘ Called Received a message from X`，
  与「收到」语义和全量头矛盾（独立评审 overlay 实证；须跳过，见 Step 3.5）。
- 点击展开：`toggleAtScreenRow` 的 `fullBodyClickable`（`reducer.go:3112-3114`）只含
  `FrameTool/FrameMemoryCompact/FrameThinking(final)` → peer 卡 hint 行点击无效。
- 折叠预算与 hint 文案现成：`toolFrameMaxLines`→`toolSpecificMaxLines`
  （`reducer.go:3441-3453`，默认 `toolOutputMaxLines=3`，`render.go:662`）；
  `truncationHint`（`reducer.go:4118-4126`）非 thinking 前缀 `"    "`，与工具 body
  续行前缀对齐。折叠头颜色 `headerColorForFrame` 默认 `"244"`
  （`reducer.go:4151-4165`）＝全量渲染 system 卡传入色（`reducer.go:3998`），无需改。

### 同类问题：peer_send 卡静默截断 + 不渲染 Markdown

- `render.go:3487-3527`：`peerSendBodyLines = 3`；`peerSendMessageLines` 把消息截到
  前 3 行（**无折叠披露，第 4 行起静默消失**）；`peerSendCardBody` 拼消息+footnote。
- 该 body 走通用 `formatToolOutputBlock`（`render.go:2569`）纯文本渲染——模型写的
  Markdown 消息不渲染（与接收卡同类）。
- `toolPreviewUsesRenderedBody`（`reducer.go:3480-3492`）不含 peer_send。
- `peer_list` 卡：机器生成的对齐 roster（非 Markdown），`toolSpecificMaxLines`
  给 10 行折叠（`reducer.go:3449`）——**无问题，不改**。
- Delivery 卡 / 子代理视图 peer 卡：Markdown 已渲染（`MarkdownBody:true`），随族
  获得折叠；`MarkdownBody` 的文档（`reducer.go:158-163`）明确它**只**设在 peer 信与
  delivery note 上——它就是 peer 族的判别字段，不新造概念。

### 既有测试里的现成 workaround（根因 1 的自证）

`pkg/tui/chat_session_test.go:10020 TestDeliveredPeerInputDrawsItsCardWithoutPanicking`
注释明言 "The queue folds whitespace in Text, so the envelope is carried by its
Parts and the surface's text is rebuilt from them"，并在断言前手工
`peer[i].Text = llm.TextContent(peer[i].Parts...)` 补回换行。修复后该 workaround
应删除并改为断言 Text 原样到达。

## Reproduction（已在本会话真机跑通；executor 按 Step 1/7 复跑）

scratch harness（不入库）：复制 `.claude/skills/run-forebrain/{driver.sh,fake_provider.py}`
到 `$TMPDIR/fb-peer-repro/`，driver 副本改两行：`REPO="<repo abs>"`、provider 路径指
副本；provider 副本加 `peer-report` 模式（代码见 Step 7）。场景 A（busy dispatcher，
即截图场景）：

```bash
export FOREBRAIN_RUN_WORK=$TMPDIR/fb-peer-repro/work FOREBRAIN_RUN_SESSION=fb-peer-repro FOREBRAIN_RUN_PORT=8763
ENABLE_SUBAGENT=1 FAKE_DUMP_DIR=$FOREBRAIN_RUN_WORK/dump $TMPDIR/fb-peer-repro/driver.sh start peer-report "$(cat report.md)"
$TMPDIR/fb-peer-repro/driver.sh submit 'dispatch the probe and keep working'
$TMPDIR/fb-peer-repro/driver.sh wait 'Received a message' 40
$TMPDIR/fb-peer-repro/driver.sh screen
```

修复前屏幕（实测摘录，与 owner 截图同构）：
```
↘ Received a message from subagent-a70eb9ac-8465-432e-9bc7-91581ee5d323
  Your subagent subagent-a70eb9ac-… finished successfully. Its final report: # 395 锚点
  核验结果（基线 8189b1e8 == HEAD, 已确认） 核验方式：全部经 git show 8189b1e8:<path> / git grep … 读取。
  未改任何文件。 ## 判定表 | # | 锚点 | 判定 | … | MATCH | …
```
无 `··· N more lines (click to expand)`。同期证据：`fb_messages` 的 peer user 行
换行数=21；`FAKE_DUMP_DIR/request-0003.json` 中该 user 消息换行数=21（模型正确）。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| 定点测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSteerFromAgent|TestFollowUp' -count=1` | ok |
| 定点测试 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Peer' -count=1` | ok |
| 包级回归 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/turn ./pkg/state ./pkg/process ./pkg/gateway -count=1` | 全 ok（pkg/tui ~200s，超时给足） |
| 快照重生成 | `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` | 输出 `wrote 444 statements`＋exit 0；diff 恰 1 deletion（Step 6 守卫） |
| 结构门禁 | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | 重生成后仅预存红 `TestTestFilesCorrespondToProductionFiles`（`pkg/tui/deliverables_outcome_test.go` 无配对生产文件）；`TestSQLiteStatementsUnchanged` 转绿 |
| Lint | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./...` | exit 0 |
| 真机构建 | `CGO_ENABLED=1 go build -tags fts5 -o "$FOREBRAIN_RUN_WORK/forebrain" ./cmd/forebrain` | exit 0（**漏 fts5 会报 no such module: fts5，那是工具链错误不是产品 bug**） |

直接 `go` 命令编译到 `pkg/pdf` 时需 `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`（make 之外自带）。
测试用 scratch home：`FOREBRAIN_HOME="$(mktemp -d)"`；`process.Resolve()` 有进程级缓存，涉及时 `process.ResetResolve()`（t.Cleanup 同）。

## Scope

**In scope**（唯一可改）：
- `pkg/run/turn_input.go`、`pkg/run/turn_input_test.go`
- `pkg/tui/render.go`、`pkg/tui/reducer.go`、`pkg/tui/tty_session.go`
- `pkg/tui/render_test.go`、`pkg/tui/reducer_test.go`、`pkg/tui/chat_session_test.go`、`pkg/tui/commands_test.go`（仅当既有断言钉住被修订行为时更新）
- `pkg/gateway/run_control_test.go`（仅 :3306 测试的压行断言+:3332-3333 注释，随 F1 契约更新）
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（Step 6 重生成）
- 批准后：`plans/397-fix-tui-peer-card-markdown-fold.md`（本文落盘）＋ `plans/README.md` 追加一行索引

**Out of scope**（看似相关，明确不碰）：
- `pkg/tui/commands.go` 的 `peerOriginCard`/`peerDeliveryBody` —— 卡定义正确。
- `pkg/peer/display.go`、`pkg/process/peer_display.go`、`pkg/process/one_shot.go` —— envelope 构造/显示读取正确（换行保留）。
- `pkg/run/peer_tools.go`、`pkg/run/subagent.go` —— 投递语义正确；子代理视图已读 Parts。
- `pkg/gateway/run_control.go` 等 gateway **生产**文件、`frontend/**`、`editors/vscode/**` ——
  web live PeerBody 变多行是 F1 的连带修复（owner 裁决接受），不改 gateway 生产代码；
  并行会话 59 已落库 `46022f7c`（gateway 跨进程 peer 删除），b0 的 395 在 worktree
  `.worktrees/project-plans-unification`（tui 生产面 chat_session.go/chat_turn.go/chat_surface.go/overlays.go）。已 peer_send 互避确认零交集。
- `pkg/tui/chat_session.go`、`chat_turn.go`、`chat_surface.go`、`overlays.go` —— 395 的执行面。
- 图片卡永不折叠裁决（`frameCollapsible` image 分支）、审批浮层全量展示裁决 —— 不动。
- 不新增 FrameKind、不新增配置项。

**合并注意项（b0 互避回执）**：395 落主树时会迁改 `chat_session_test.go` :1573/:1622/:1623
三处 AgentContextForProject 接线断言；本计划对该文件的改动集中在 :10020 区域
（workaround 删除）与文件尾新增测试——区间不相交，owner 合并时按两侧各自区间取并集。

## Git workflow

owner 常设裁决（plan-gated-bugfix）：**直接在当前主树源码实施，不用 worktree、不用快照、不 commit**；改动留工作区由 owner 审阅。计划文件本身禁止 commit。并行会话的未提交改动（plans/395、plans/README.md 等）不得 revert/stash/覆盖。

## 行为变化矩阵

| 场景 | 旧行为 | 新行为 | 刻意修订？ |
|---|---|---|---|
| 主 conversation busy 收 peer 信（steer 卡） | body 压成单行，Markdown 只剩内联 | body 保留换行，块级 Markdown 正常渲染 | 是（bug 修复） |
| 同上，body 渲染行 >3 | 全量铺开、无 hint | 折叠 3 行 + `··· N more lines (click to expand)`，点击 body/hint 展开/收回 | 是（owner 要求） |
| 同上，body ≤3 行 | 全量 | 全量（不折叠、不可点击） | 否 |
| peer 卡 body 前缀 | `  `（2 空格） | `  └ ` / 续行 `    `（owner 裁决接受；归一可折叠卡约定） | 是 |
| 折叠态 peer 卡头 | （从未折叠） | `↘ Received a message from X`，与全量头逐字一致（statusMarker 读 f.Marker；foldBlockLines 对 FrameSystem 跳过 ToolDisplayHeader，否则 default 分支加 "Called"） | 是 |
| dispatcher idle 时 peer_send 信 queued → 下一 turn | 模型与卡都拿压行 envelope | 原样多行 | 是（bug 修复，模型输入止损） |
| Delivery 卡 / 子代理视图 peer 卡 | Markdown 全量、不折叠 | Markdown + 超 3 行折叠 | 是（同族） |
| peer_send 卡 body | 消息前 3 行纯文本 + footnote，第 4 行起静默丢弃 | 全量消息 Markdown + footnote；超 3 渲染行折叠带 hint（footnote 随 body 折叠，展开可见；头仍按现状显示动作/目标） | 是（同类修复） |
| denied 且 Content 非空的 peer_send 卡 | 前 3 行纯文本 | 全量消息 Markdown（denied 非 failed/canceled/pending，走成功渲染路径） | 随 F3 |
| web live InputDelivered.PeerBody | 单行（in.Text 压行） | 多行（F1 连带修复；gateway 测试断言随更新） | 是（owner 裁决接受） |
| web replay peer body | 多行（DB 原文） | 不变；F1 后 live/replay 一致 | 否 |
| peer_list 卡 | roster 对齐、10 行折叠 | 不变 | 否 |
| 人typed steer/follow-up 的 Text | 压行 | 不变（cleanInputText 原路径） | 否 |
| composer 队列预览 peer 行 | 压行单段 + 行数上限 | 多行 wrap + 既有行数上限（appendWrapped 现成） | 随 F1 |
| 非 peer 的 FrameSystem 卡（status/warning 等） | 纯文本全量 | 不变（MarkdownBody=false 不进新分支） | 否 |
| replay（resume）peer 卡 | Markdown 全量 | Markdown + 折叠（与 live 同帧同规则） | 是（live/replay 一致） |

## Steps

### Step 1: 先写红测试（复现即回归钉）

新增（结构仿照既有测试，见 Test plan）：
1. `pkg/run/turn_input_test.go`：`TestSteerFromAgentKeepsPeerLetterNewlines` ——
   `q := NewInputQueue()`＋`Attach(NewTurnInputRuntime())`；
   `q.SteerFromAgent(Input{Text: "<agent-message from=\"x\">line one\n\nline two\n</agent-message>", Parts: []llm.ContentPart{llm.Text(同文)}, Origin: state.MessageOriginPeer})`；
   `Runtime().DrainSteers()` 后 `TakeDelivered()[0].Text` 必须含 `"\n\nline two"`。
   同测试子例：`FollowUp` 同断言；人 origin（`Origin:""`）多行 Text 仍被压行（旧语义钉死）。
2. `pkg/tui/chat_session_test.go`：`TestDeliveredPeerCardKeepsLetterNewlines` ——
   仿 `TestDeliveredPeerInputDrawsItsCardWithoutPanicking` 但**不做** Text 重建：
   steer 多行 envelope → drain → `takeDeliveredSteersForDisplay` → 断言
   `peer[0].Text` 含换行；`renderDeliveredInputCards(renderer, peer)` 后帧 Content 含换行。
3. `pkg/tui/render_test.go`：`TestPeerLetterCardFoldsBeyondThreeLines` ——
   `vm := viewModel{}`；`block := vm.append(Frame{Kind: FrameSystem, Title: "Received a message from b", Content: 多行 Markdown(>3 渲染行), MarkdownBody: true, Marker: "↘", Final: true})`；
   断言 `block.collapsible`；`full, _ := renderFrameLinesWithAgents(block.displayFrame(), 80, DiffThemeDark, 0)`；
   `folded, headerLocal := foldBlockLines(block, full, 80, 0, "")`；断言 headerLocal==0、
   folded 末行含 `more lines (click to expand)`、folded 行数==3+header+1；
   **折叠头文本断言：`stripANSI(folded[0]) == stripANSI(full[0])`**（不得出现 `Called`，见 Step 3.5）；
   `block.expanded = true` 再 fold → 全量行数＋无 hint。
4. `pkg/tui/render_test.go`：`TestPeerLetterFoldClickExpands` —— 同上 vm；
   折叠态构造 viewportRender 后对 hint 行调 `toggleAtScreenRow` 返回 true 且
   `block.expanded` 翻转；装配范例：`pkg/tui/chat_session_test.go:28370` 一带
   （`vm.toggleAtScreenRow(vr, row)` 的既有点击测试，照搬其 viewportRender 装配）。
5. `pkg/tui/render_test.go`：`TestPeerSendCardRendersMessageMarkdownAndFolds` ——
   仿 `TestPeerSendCardBodyRendersMessageAndResult` 的 evt 构造，message 含
   `"# head\n\n- one\n- two\n- three\n- four"`＋footnote；断言渲染无字面量 `# head`
   行（Markdown 已渲染）、含 four 的内容、foldBlockLines 折叠带 hint 且预览行是
   渲染后的 Markdown 行（含 `  └ ` 前缀）。
6. `pkg/tui/reducer_test.go`：`TestPeerLetterKeepsArrowWhenFolded` ——
   `statusMarker(Frame{Kind: FrameSystem, Marker: "↘", Final: true}, 0) == "↘"`；
   无 Marker 的 FrameSystem 仍 `●`（toolComplete）。
7. `pkg/tui/chat_session_test.go`：`TestParkedQueuedPeerTurnKeepsNewlines` ——
   **必须走队列**（压行发生在 turn_input.go:866，直接构造 Input 调 parkQueuedPeerTurns
   会修前就绿）：`q.SteerFromAgent(多行 envelope Input)` 且**不 Attach runtime** →
   rejected lane → `send, _ := q.Next(run.BoundaryCompleted)` →
   `state.parkQueuedPeerTurns(send)` → 读回 peer due prompt Text 含换行。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run TestSteerFromAgentKeepsPeerLetterNewlines -count=1` 与
`CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestPeerLetterCardFoldsBeyondThreeLines|TestPeerSendCardRendersMessageMarkdownAndFolds|TestDeliveredPeerCardKeepsLetterNewlines|TestParkedQueuedPeerTurnKeepsNewlines' -count=1`
→ **FAIL**（红即复现）。把失败输出留作证据。若某条不红，STOP 报告（前提证伪）。

### Step 2: F1 —— 队列对 peer origin 保留原文

`pkg/run/turn_input.go`：新增唯一 helper（放在 `cleanInputText` 旁）：
```go
// queuedInputText is the text copy the queue keeps for display and for the
// parts-less fallback: human terminal input collapses to one line, while a
// peer letter is another agent's Markdown and keeps its newlines — the model
// reads Parts verbatim, and the letter card / a parked peer turn read this
// copy (the subagent view's publishInputDelivered reads the same source).
func queuedInputText(in Input) string {
	if state.IsPeerOrigin(in.Origin) {
		if t := strings.TrimSpace(in.Text); t != "" {
			return t
		}
		return strings.TrimSpace(llm.TextWithoutImageSourceNotes(in.Parts))
	}
	return cleanInputText(in)
}
```
`steer()`：`in.Text = cleanInputText(in)` 换为 `in.Text = queuedInputText(in)`，
**其后的空兜底 `if in.Text == "" { …Fields(Parts)… }` 原样保留**（人路径逐字节不变；
peer 空 Text+有 Parts 时 helper 已给原样 Parts，兜底不会命中）。
`FollowUp()`：`in.Text = cleanInputText(in)` 换为 `in.Text = queuedInputText(in)`
（人路径不变——FollowUp 原本就没有 Parts 兜底，不得新增）。各自后续空判拒收逻辑不动。
`state` 包已 import（`state.IsPeerOrigin` 在 :980 在用）。
同步更新 `chat_session_test.go:10020` 既有测试：删除手工 Text 重建循环与两段
"queue folds whitespace" 注释，改断言 `peer[i].Text` 原样含 envelope 换行。

**Verify**: Step 1 的 run 级测试转绿；`CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1` ok；
`grep -c "cleanInputText(in)" pkg/run/turn_input.go` == 1（仅 helper 内）。

### Step 3: F2 —— peer 族卡进入折叠机器

1. `pkg/tui/render.go:2586`：`prefixLines(md, "  ", "  ")` → `prefixLines(md, "  └ ", "    ")`
   （与 :2523 等 Markdown 工具卡同约定；注释更新：body 遵循可折叠卡 `  └ ` 约定）。
2. `pkg/tui/tty_session.go frameCollapsible`：在 deliverables 分支后加
   ```go
   // A peer letter and its delivery note are another session's Markdown: they
   // fold like a tool output (owner 2026-11-29), unlike other system reports.
   if f.Kind == FrameSystem && f.MarkdownBody {
       return true
   }
   ```
   并更新 `collapsibleKind`/`frameCollapsible` 注释中 "system reports always full"
   的表述为 "除 peer 族（MarkdownBody）外"。
3. `pkg/tui/reducer.go statusMarker`：thinking 分支后加
   ```go
   // A card that names its own mark keeps it folded too, the same rule the
   // full render applies (renderCompactFrame): a peer letter's ↘ is what the
   // card is. Tool state glyphs below are a tool card's business.
   if f.Kind != FrameTool {
       if m := strings.TrimSpace(f.Marker); m != "" {
           return m
       }
   }
   ```
4. `pkg/tui/reducer.go toggleAtScreenRow`：`fullBodyClickable` 加
   `(kind == FrameSystem && b.frame.MarkdownBody)`。
5. `pkg/tui/reducer.go foldBlockLines`（:3624 一带）：**折叠头不得走工具头文案**。
   改为：
   ```go
   headerSummary := ""
   if b.frame.Kind != FrameSystem {
       headerSummary = ToolDisplayHeader(b.displayFrame(), cwd)
   }
   ```
   让 :3625-3643 既有 title fallback 生效（折叠头＝marker＋title，与全量头逐字一致）。
   通用折叠分支只可能被 FrameTool/FrameMemoryCompact/FrameSystem(peer) 走到
   （Thinking/Deliverables 前置分支已返回），故此守卫精确。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestPeerLetter|TestPeerCardBodyRendersMarkdown|TestPeerDeliveryCardRendersMarkdown|TestPeerSendCardKeepsItsMarkerWhenFolded|TestDeliverablesFoldByFile|TestImageCard' -count=1` ok
（Delivery 续行缩进断言若红，按 Step 5 更新）。

### Step 4: F3 —— peer_send 卡 Markdown + 披露式折叠

1. `pkg/tui/render.go`：`peerSendMessageLines` 去掉 `peerSendBodyLines` 截断（保留
   TrimSpace/`\r\n` 归一/split）；删除 `peerSendBodyLines` 常量**连同其 doc 注释
   （render.go:3487-3489，否则 Done 的零命中 grep 会撞注释残留）**；更新
   `peerSendCardBody` 注释（全量消息＋footnote，折叠由卡披露负责）。
2. `pkg/tui/render.go isMarkdownBodyTool`：switch 加 `"peer_send"`。
3. `pkg/tui/reducer.go toolPreviewUsesRenderedBody`：加
   `strings.EqualFold(title, "peer_send")`。（通用折叠分支与 rendered-body 分支逻辑
   相同，此项为**与其他 Markdown 工具约定一致、非承重**；承重的是 1+2。）
（`formatToolContentWithInput` 的 peer_send 直通 :2978 与 `summaryToolBody` 的
peer_send 分支 :3464 已在位，不动。failed/pending/canceled 状态路径不受影响：
failed 走 :2486 纯文本分支、pending/canceled 的 summaryToolBody 返回 ""。）

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'TestPeerSendCardRendersMessageMarkdownAndFolds|TestPeerSendCardKeepsItsMarkerWhenFolded|TestPeerSendCardHeaderPointsOut' -count=1` ok。
**预期红（Step 5 才修）**：`TestSummaryToolBodyPeerSend` 与
`TestPeerSendCardBodyRendersMessageAndResult` 此时必红（钉旧 3 行截断），属计划内。

### Step 5: 更新钉住旧行为的既有断言（随契约修订，注明理由）

- `render_test.go TestPeerSendCardBodyRendersMessageAndResult`：fourth line 现在
  **必须**出现（全量）；保留 footnote/无 raw JSON 断言；注释注明 plan 397 去静默截断。
  **断言用 `strings.Contains`（内容出现），不得写成「fourth line 独立成行」**——无空行的
  逐行消息经 Markdown soft-break 会并成一段（与接收卡同语义），独立成行断言必假红。
- `render_test.go TestSummaryToolBodyPeerSend`（:1055，子测试 "message and cross-process
  result" :1076 一带）：summaryToolBody 层的同源负断言（fourth line 不出现）同样反转；
  保留 footnote/无 raw JSON 断言。
- `render_test.go TestPeerDeliveryCardRendersMarkdown`：续行缩进断言
  `"\n    person at that terminal."` 按新前缀（`  └ `/`    `＋列表自身悬挂）重算后更新。
- `gateway/run_control_test.go TestRunQueueDeliveredAgentMessageCarriesTheLetterBody`
  （:3306）：:3335 的 `require.Equal(..., "Your subagent finished successfully. Its final
  report: probe report")` 改为含 `\n\n` 的多行原文；:3332-3333 那句 "The queue flattens
  every steer's text to one line … (cleanInputText)" 注释改为 "peer 信保留换行（plan 397）"；
  保留 FromName/Origin/NotContains `<agent-message`/Text 含 envelope 断言。
- `commands_test.go` 的 replay peer 卡测试（:1311-1438）：若断言 body 前缀/缩进，按
  新前缀更新；否则不动。
- 已核存活、**不需要改**（整包 overlay 实证无 out-of-scope 红）：
  `pkg/tui/run_test.go:6552/6598`（park/recall 用单行单空格 envelope，TrimSpace≡Fields-join）、
  `pkg/tui/chat_surface_test.go:1860`（只断言全量头）。
- 其余 Peer 测试应全绿；任何非预期红 → 先诊断，属本修复引起才改断言。

**Verify**: `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run 'Peer' -count=1` 全 ok；
`CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run TestRunQueueDeliveredAgentMessageCarriesTheLetterBody -count=1` ok。

### Step 6: 快照重生成 + 包级回归 + 门禁

1. 重生成 SQLite 快照（owner 裁决；`46022f7c` 删 statement 属刻意变更）：
   `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json`。
   **防漂移守卫（主树有并行会话在改 SQL，快照按 AST 全仓抽取会静默吸收别人的漂移）**：
   重生成后 `git diff --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json`
   必须恰为 `1 deletion`，且被删行是 `46022f7c` 移除的 `recentlyActiveSessionsSQL`
   （`9cfe24ad:pkg/state/session_store.go:131`）那条 SQLite 字面量，逐字为：
   `SELECT id, COALESCE(cwd, ''), updated_at\n FROM fb_sessions\n WHERE agent_id = ? AND updated_at >= ? AND project_type <> 'batch'\n ORDER BY updated_at DESC, id ASC\n LIMIT ?`
   （该符号 HEAD 已无，已核）。**把被删行原文抄进验收记录**，owner 复核不用再推。
   多于一条删除/改动 → STOP（同期别人改了 SQL，先 peer_send 协调，不得把别人的漂移写进快照）。
2. 回归与门禁。

**Verify**:
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/turn ./pkg/state ./pkg/process ./pkg/gateway -count=1` 全 ok（timeout ≥600s）。
- `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` 仅预存红
  `TestTestFilesCorrespondToProductionFiles`；`TestSQLiteStatementsUnchanged` 绿。
- `gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0。
- `git status --porcelain` 改动 ⊆ In scope（plans/ 除外）。

### Step 7: tmux 真机验收（必做）

harness 搭建（scratch，不入库）：
```bash
R=$TMPDIR/fb-peer-repro; mkdir -p $R
cp .claude/skills/run-forebrain/driver.sh .claude/skills/run-forebrain/fake_provider.py $R/
# driver 副本：REPO 行改绝对仓库路径；fake_provider.py 调用路径改 $R/fake_provider.py
```
provider 副本加模式（dispatch 处加 `if MODE == "peer-report": self.serve_peer_report(body); return`；
计数器 `PEER_REPORT_MAIN = itertools.count()`；方法体）：
```python
    def serve_peer_report(self, body):
        system, _ = _system_and_last_user(body)
        if SUBAGENT_SYSTEM_MARK in system:
            delay = float(os.environ.get("PEER_REPORT_SUB_DELAY", "0"))
            if delay > 0:
                time.sleep(delay)
            self.answer_text(TEXT)
            return
        if not _is_turn_request(body):
            self.serve_background(body)
            return
        nth = next(PEER_REPORT_MAIN)
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        if nth == 0:
            calls = [{"index": 0, "id": "call_pr_0", "type": "function",
                      "function": {"name": "subagent_send", "arguments": SUBAGENT_NET_PROBE_ARGS}}]
            if not os.environ.get("PEER_REPORT_IDLE"):
                calls.append({"index": 1, "id": "call_pr_1", "type": "function",
                              "function": {"name": "shell", "arguments": json.dumps(
                                  {"command": "sleep 12", "description": "keep the dispatcher busy"})}})
            self.write_event(chunk(delta={"role": "assistant", "content": "delegating the probe", "tool_calls": calls}))
            self.write_event(chunk(finish="tool_calls"))
        else:
            self.write_event(chunk(delta={"role": "assistant", "content": "primary done"}))
            self.write_event(chunk(finish="stop"))
        self.write_raw(b"data: [DONE]\n\n")
        self.write_raw(b"")
```
`report.md` 用含 `# 标题`/`## 判定表`/表格/列表/`code span`/`**bold**` 的多行 Markdown（>3 渲染行）。
构建：`CGO_ENABLED=1 go build -tags fts5 -o $FOREBRAIN_RUN_WORK/forebrain ./cmd/forebrain`（**先 build 再 start**）。

- **S1 复现→修复（busy）**：场景 A 命令同 §Reproduction。断言屏幕：标题行 ↘；body
  出现渲染后的标题/表格行（非 `# `/`|---|` 字面量连排）；`··· N more lines (click to expand)`
  在屏；`driver.sh click <col> <row>` 点 hint 行 → 全量展开（再点收回）；折叠头==全量头
  （无 `Called`）。**3 行预览截图直接交 owner 目视**（空行占格已裁决接受）。
  `driver.sh db "SELECT (length(content)-length(replace(content,char(10),''))) FROM fb_messages WHERE content LIKE '%<agent-message%';"` >0；
  dump 请求换行数与 DB 一致。
- **S2 idle 直达**：`PEER_REPORT_IDLE=1 PEER_REPORT_SUB_DELAY=4` 重启场景 → 报告在
  idle 时到达（executePeerTurn 路径）→ 卡同样 Markdown＋折叠＋点击展开。
- **S3 回归**：人 typed steer（`driver.sh submit` 后运行中再 submit 一条多行消息）
  显示与队列预览不变；**排队的 peer 信预览为 3 行内多行 wrap＋`…`**（appendWrapped
  按 `\n` 切再逐行 wrap，上限 composerPendingInputPreviewLineLimit=3，render.go:4889/5261）；
  `peer_list` 卡 roster 不变；图片卡不折叠裁决不变（既有测试已钉）。
- **S4 非 TTY 不变**：`forebrain gateway start </dev/null` 仍报诊断不挂起（隔离 home）。
- 收尾：`driver.sh stop`、`tmux kill-session`、删 scratch。逐屏 capture 留证据。

### Step 8: 收口

- 本文落盘 `plans/397-fix-tui-peer-card-markdown-fold.md`；`plans/README.md` **追加**
  索引行，按该表 7 列格式（表头：链接|描述|Category|Status|Priority|Effort|Risk，无 depends 列）：
  `| [397-fix-tui-peer-card-markdown-fold](397-fix-tui-peer-card-markdown-fold.md) | TUI peer 消息卡 Markdown 渲染+超3行折叠（peer_send 同类） | Bug Fix | DONE | **P1** | M | MED |`
  （b0 已确认其 README 编辑定稿，用内容 grep 定位追加点，不改其它行）。
- 计划回填「验收记录」（场景→证据，含工具链坑）；状态行改已实施并真机验收通过（日期）。
- 改动留工作区不 commit；报告根因链、最小改动清单、验证证据、遗留限制。

## Test plan

- 新测试 7 条（Step 1 列明），结构范例：
  - 队列级：`pkg/run/turn_input_test.go:138 TestInputQueueSteerFromAgentPassesTheClosedGate`。
  - 折叠/点击：`pkg/tui/reducer_test.go:6868 TestDeliverablesFoldByFile`（vm.append →
    renderFrameLinesWithAgents → foldBlockLines → 展开/收回）；点击装配另见
    `pkg/tui/chat_session_test.go:28370` 一带（`vm.toggleAtScreenRow(vr, row)`）。
  - live 卡：`pkg/tui/chat_session_test.go:10020`（fakeSession＋SurfaceInputQueue＋DrainSteers）。
  - peer_send body：`pkg/tui/render_test.go:1113`（tool.StepEvent → FormatToolStepResult → BuildToolMeta）。
- 既有断言更新清单见 Step 5；每条注明 plan 397 契约修订理由。
- 回归面：`-run Peer` 全族＋图片卡＋deliverables 折叠＋人 steer 显示＋gateway letter body。

## Done criteria（机器可查，全须成立）

- [ ] Step 1 七条新测试存在且绿；Step 1 红态证据留档；折叠头==全量头断言在 Step 1.3 内。
- [ ] `grep -c "cleanInputText(in)" pkg/run/turn_input.go` == 1。
- [ ] `grep -rn "peerSendBodyLines" pkg/tui/` 零命中。
- [ ] `grep -n 'prefixLines(md, "  ", "  ")' pkg/tui/render.go` 零命中。
- [ ] `CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/tui ./pkg/turn ./pkg/state ./pkg/process ./pkg/gateway -count=1` 全 ok。
- [ ] `pkg/architecture` 仅预存红 deliverables_outcome；`TestSQLiteStatementsUnchanged` 绿；快照 diff 恰 1 deletion（recentlyActiveSessionsSQL）；`gofmt -l` 净；`go vet -tags fts5 ./...` exit 0。
- [ ] S1/S2 屏幕含渲染后 Markdown 块与 `more lines (click to expand)`，点击展开取证，折叠头无 `Called`；S3/S4 不变；3 行预览截图交 owner。
- [ ] `git status --porcelain` 源码改动 ⊆ In scope；未 commit。
- [ ] `plans/397-…md` 落盘＋README 索引行追加（7 列格式）＋验收记录回填。

## STOP conditions

- drift check 内容不符（符号/摘录对不上），或 `peerOriginCard`/`MarkdownBody` 语义已被并行改动改变。
- Step 1 任一红测试不红（前提证伪），或修复后仍红且两次合理尝试未收敛。
- 折叠 hint 点击在真机两次无效（toggle 接线前提错）。
- 折叠头与全量头文本不一致（出现 `Called` 等工具头动词）。
- 需要改 Out of scope 文件（尤其 gateway 生产/web 前端/395 的执行面）才能完成修复。
- `pkg/architecture` 出现**新**红（非预存 deliverables_outcome 配对缺；快照红应已被 Step 6 重生成消除）。
- 快照重生成 diff 不是恰 1 deletion（被删行非 recentlyActiveSessionsSQL 那条）——同期并行会话改了 SQL，先协调，不得吸收别人漂移。
- 并行会话在主树落了与 in-scope 文件冲突的改动（先 peer_send 协调，不擅自合并/覆盖）。

## Maintenance notes

- `MarkdownBody` 仍是 peer 族唯一判别字段（reducer.go:158-163 文档）：今后任何新系统卡
  不得设它，除非正文确为另一会话写的 Markdown；折叠白名单例外随之生效。
- peer 卡 body 前缀已归一 `  └ `/`    `：今后改折叠 body 提取（toolBodyLines）或前缀约定
  时，peer 族与工具卡必须同改，否则 peer 卡静默不折叠（本 bug 的机制）。
- 折叠头对 FrameSystem 跳过 ToolDisplayHeader：今后若给 system 卡加折叠，头文案走
  title fallback，不得落工具 default 分支的 "Called"。
- tradeoff：peer_send 折叠态 footnote（Sent to X (status).）随 body 隐藏，展开可见；
  折叠头已带 ↗＋收件人承载投递结果。若 owner 要求折叠态常驻 delivery 结果，另裁。
- 3 行预览会被 Markdown 块间空行占格（预览可能只见标题+空行+二级标题）。owner 已裁决
  接受 3 行；memory query 因同因拿 10 行预算（reducer.go:3434-3436），若日后目视觉得
  peer 预览太短，另裁预算。
- 折叠头标题色为 system 的 244（全量渲染标题为默认白）：与既有非工具折叠卡同规则；
  若 owner 要求折叠/全量标题同色，另裁。
- web live PeerBody 已随 F1 变多行（gateway 生产未改，仅测试断言更新）；web replay 读 DB
  原文本就多行，live/replay 一致。59 已删 gateway 跨进程 peer（46022f7c），web 侧 peer
  语义以其落地为准。
- 评审重点：queuedInputText 的人/peer 分叉是否漏掉第三类 origin（白名单收尾：
  IsPeerOrigin 覆盖 peer+peer_status，其余走旧路径）；statusMarker 的 Marker 分支
  不得影响 FrameTool 状态 glyph（peer_send ↗/既有测试钉死）。
- 合并注意：395 落主树时 chat_session_test.go 的 :1573/:1622/:1623 接线断言迁改与
  本计划 :10020 区域改动区间不相交，取并集即可（b0 互避回执已记）。

## Implementation Status

- **Verdict**: APPROVE（tech lead 独立复跑，2026-11-30）。
- **Worktree / branch**: `.worktrees/fix-tui-peer-card-markdown-fold` / `fix-tui-peer-card-markdown-fold`；提交 `fb29e594`（基线 `46022f7c`，10 文件 +351/−47）＋改号 comment-only `f5505f7b`（未 push／未合并——合并是 owner 的决定）。
- **编号**: 原 396；因并行会话 83 已落 dev 的 `396-vscode-codex-model-rewrite.md` 撞号，改取 **397**（2026-11-30，peer_send 互避确认；计划文件/README 索引行/worktree 代码注释交叉引用三处同步）。
- **Executor**: alibaba/deepseek-v4.1-flash-1017（owner 指定），STATUS: COMPLETE。
- **Tasks**: Step 1–7 done；Step 8（plans/ 落盘＋README 索引）由 reviewer 维护，executor 按派发跳过。
- **Deviations（均披露、判接受）**:
  1. Git workflow 被派发覆盖：plan 原文「主树／不 commit」改为 worktree＋自有分支 commit（owner 选 agent hand-off）。
  2. Step 7 S4 计划命令有误：`forebrain gateway start </dev/null` 实际照常起服务（TTY 诊断只在首次 setup 分支）；真正报 `stdin/stdout must be a terminal` 的是 TUI 入口 `cmd/forebrain/interactive.go:74`。executor 改用 TUI 入口在隔离 home 取证（exit 1、不挂起），符合「非 TTY 不挂起」意图。**计划文本该句应订正为 TUI 入口**。
  3. executor 一次越界失误（已披露）：首跑 S4 未设隔离 home，`gateway start` 用真实 `~/.forebrain` 在 6060 服务约 4s（无配置写入、token 仅本次运行、进程已 kill）；其后 S4 全用隔离 home。无 lasting 影响，留 owner 知悉。
  4. 主树 `pkg/gateway/dist` 为 git 跟踪目录（仅 .gitkeep），worktree 内逐项软链 index.html/favicon.svg/assets（非整目录 ln -s），git status 干净。
  5. 撞号改取 397（见上「编号」）：worktree 内 `plan 396` 注释交叉引用同步改 397，comment-only 提交 `f5505f7b`；改号后定点复跑全绿。
- **Verification 环境注记**: 83 清理其 worktree 后，go 构建缓存残留指向 `.worktrees/vscode-codex-model-rewrite/third_party/pdfium` 的 cgo `-L`，致一度 `ld: library 'pdfium' not found`（**链接环境问题，非产品/改号回归**）。以 `CGO_LDFLAGS="-L<主树>/third_party/pdfium/darwin_arm64/lib"` bust 缓存后定点复跑全绿；`.pc` 现解析主树有效路径。
- **Verification（tech lead 亲跑，worktree 内）**:
  - scope：`git diff --stat 46022f7c..HEAD` 恰 10 个 in-scope 文件；`git status --porcelain` 干净。
  - `grep -c cleanInputText(in) pkg/run/turn_input.go`=1；`grep -rn peerSendBodyLines pkg/tui/`=0；`grep -n 'prefixLines(md, "  ", "  ")' pkg/tui/render.go`=0。
  - 快照 diff 恰 1 deletion，被删行＝recentlyActiveSessionsSQL 的 `SELECT id, COALESCE(cwd, ''), updated_at … project_type <> 'batch' … LIMIT ?`。
  - 定点：`./pkg/run -run TestSteerFromAgentKeepsPeerLetterNewlines` ok；`./pkg/tui -run Peer` ok；`./pkg/gateway -run TestRunQueueDeliveredAgentMessageCarriesTheLetterBody` ok。
  - 回归：`./pkg/run ./pkg/tui ./pkg/turn ./pkg/state ./pkg/process ./pkg/gateway -count=1` 全 ok（47/212/5/7/224/14s）。
  - `./pkg/architecture`：仅预存红 TestTestFilesCorrespondToProductionFiles；TestSQLiteStatementsUnchanged PASS。
  - `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./...` exit 0。
  - 真机取证（executor 留档 `$TMPDIR/fb-peer-repro/captures/`，tech lead 读核）：s1-folded＝`↘ Received a message from subagent-74383add…`＋`└ Your subagent…`／`Its final report:`／`··· 20 more lines (click to expand)`，头无 Called；s1b-expanded＝块级 Markdown（标题去 #、对齐判定表、列表、bold）；s1d-refolded 收回；s2 idle 同款；s3d-preview＝peer 预览 3 行内多行 wrap＋`…`、人 steer `↳ alpha line beta line` 压行；s4-tui-out＝TTY 诊断 exit 1 不挂起。DB 与 dump 换行数各 21 一致。
- **Not done / left to owner**: 3 行预览空行占格与 └ 前缀已 owner 裁决接受，截图留档供目视。**dev 尖预存架构门禁债（非本计划引入，合并前即存在，留 owner 裁决）**：`TestPackageShape`（36 包>35，第 36 包＝396 新增 `appserver`）、`TestEveryPackageHasDocGo`（`appserver` 缺 doc.go）、`TestPackagesStayUnderThirtyProductionFiles`（pkg/gateway 36>34）、`TestTestFilesCorrespondToProductionFiles`（login_lock/serve_core/jsonrpc_limit/deliverables_outcome 测试无配对生产文件）。修需抬 ratchet 上限（FOREBRAIN.md 禁止 ceiling 增长）或拆包/改测试名，属 395/396 的结构债，非合并冲突，未擅自改。
- **合并与清理（2026-11-30，owner 指令）**：rebase 到 dev 尖 `698f5c7d`（唯一冲突 `pkg/tui/chat_session_test.go` 尾部＝395 的 TestPlanSeams 与本计划两条新测试各自追加，按互避回执取并集解）→ ff-only 落 dev `698f5c7d..c3710ced`（未 push）→ 合并后主树门禁复跑：build/vet 0、`./pkg/run ./pkg/tui` ok、gateway ok、frontend typecheck 0＋200 文件/1667、vscode compile/test 0、gofmt 净；架构仅上述 4 条预存红（SQLite 红已被本计划快照重生成消除）。worktree `.worktrees/fix-tui-peer-card-markdown-fold` 与同名分支已删（删前核实干净＋tip 已并入 dev）。主树工作区另含 2f 遗留未提交 WIP（api_extra.go/ComposerBar/frontend/删 session_sandbox_test），owner 明示无人接手、与 dev 无编译/测试冲突，留未提交未动。