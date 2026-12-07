# 451：读侧修复 —— 投影丢弃「检查点已经回答过」的 post-boundary 行

Status: TODO
Priority: P1
Depends on: 450（写入侧先修好，读侧规则才不会持续产生新目标）。
**例外：Step 0 是唯一可以先于 450 执行的步骤** —— 450 的 Step 2 断言依赖它。

## Why

450 修好写入侧之后，**已经**被写坏的会话仍然每轮一上来就压缩：它们的每个压缩边界
之后都多存了一份压缩前历史（事故会话 `cli-33546976-3e29-4048-842b-6dcc65fe916f`
在三个边界后分别多了 1009 / 1301 行重复行）。这些行在投影上下文里，模型会被重复
喂同一段工具调用与结果。

owner 2026-12-06 裁决：读侧**只按 tool_call_id 成对丢弃**，user 行与纯文本
assistant 行不动（宁可残留，不误删用户重复输入）。

## Current state（已核实）

`pkg/state/session_store.go` 的 `listProjectedMessageRows`：

- 先把边界行的 `ReplacementHistory` 展开成 `storedMessage`（`ID` 为**负数**，
  `-int64(len(meta.ReplacementHistory) - i)`），
- 再追加 `listStoredMessagesAfterRowID` 读到的边界之后的可见行，
- 只跳过两类：边界行本身（`ParseCompactBoundaryPart` 命中）与
  `IsCompactSummaryMessage` 命中的行。

`RepairDanglingToolResults` 走同一投影，但替换行的 `rowID <= 0` 被 `continue` 跳过，
所以它无法修复检查点内部的行；post-boundary 的重复 assistant/tool 行在它眼里是
「合法」的一对。

## Rule（owner 裁决，逐字实现）

设 `C` = 检查点 `ReplacementHistory` 中**既**被某 assistant 行以 tool call id 发出、
**又**被某 tool 行以同一 id 回答的 id 集合。

- post-boundary 的 **tool 行**：`tool_call_id ∈ C` → 丢弃。
- post-boundary 的 **assistant 行**：它发出的**全部** tool call id 都属于 `C` → 丢弃
  （必须成对：只丢结果会留下悬空调用，provider 会 400）。
- 其余一律保留：user 行、纯文本 assistant 行、只有部分 id 属于 `C` 的 assistant 行、
  以及「检查点里只有 assistant 发出该 id、没有 tool 行回答它」的 post-boundary 回答行
  （检查点截断了结果，post-boundary 的回答是唯一的答案）。

## Scope

In scope（只允许改这些）：
- `pkg/state/session_store.go`（`listProjectedMessageRows` 及其过滤 / 截断 / 边界读取）
- `pkg/state/message_sync.go`（`planTranscriptAppend` 的模糊 user 锚点；
  Step 0 的 `transcriptRowReachesModel`）
- `pkg/state/message_parts.go`（**仅当** Step 0 实测发现 `parseCompactionState` /
  `ParseMessage` 本身要改时才动；夹具必须带非空 `EncryptedContent`，正常不需要改）
- `pkg/state/*_test.go`（新增回归）

Out of scope（明确不动）：
- `pkg/run/**`（450）
- `fb_messages` 的数据本身：**不删行、不迁移**；审计 transcript
  （`ListAllMessages` / replay / UI）仍显示原样，只改模型上下文投影
- `pkg/tui/**`、`pkg/turn/**`、`pkg/gateway/**`

## Baseline 与 drift check

基线：dev `ae74023e`（450 落地后以其新尖为准）。执行前：

```bash
git log --oneline -1
git status --porcelain pkg/state
grep -n "func (s \*SessionStore) listProjectedMessageRows" -A 52 pkg/state/session_store.go
grep -n "func IsCompactSummaryMessage" -A 12 pkg/state/*.go
grep -n "func ParseMessageParts" -A 8 pkg/state/message_parts.go
grep -n "func (s \*SessionStore) RepairDanglingToolResults" pkg/state/session_store.go
```

STOP 条件：`listProjectedMessageRows` 的组成（替换历史 + 边界后可见行 + 两类跳过）
与上面描述不符；或 450 尚未落地（**Step 0 除外** —— Step 0 可以先做）。

## Steps

### Step 0 — 给 `"compaction"` 行身份键与对齐规则（450 的前置，可先于 450 执行）

冷读评审用 `pkg/state` 内探针实测（评审 worktree 里的临时测试，**主 checkout 没有**）：
`ParseMessage("compaction", …)` 返回的消息 **Role == ""**（行上的 `"compaction"` 角色
不被保留）、`Compaction.ID` 保留；`messageMatchKeys = nil`、`messagesAlign = false`、
`lastMatch = (0,false)` —— 这条行**永远不可能成为尾部锚点**。所以「不能往返 → 锚点前移
→ `start = 0`」这条旧说法不成立；真正的后果在 450：修好写入侧之后 canonical =
replacement + 新行，而 provider 侧压缩检查点（`pkg/llm/openai/responses_llm.go` 的
`retainedRemoteMessages` + 一条 `Compaction` 行）的 replacement 里有这条行，它永远对不齐
→ 450 的「这次 flush 只新增 1 行」会变成 2 行，压缩条目被再写一份到边界之后
（评审在 worktree 里按本修法实做：未修 `plan.start=1`、修后 `plan.start=2`，红绿成立）。

**测试落点**：探针与 `TestCompactionRowAnchorsTheReconciler` 一律**加进已存在的
`pkg/state/message_sync_test.go`**。不要新建 `pkg/state/message_sync_compaction_identity_test.go`
——`pkg/architecture` 的 `TestFileNamesHaveAtMostTwoUnderscores`（4 个下划线）与
`TestTestFilesCorrespondToProductionFiles`（旁边没有同名生产文件）会同时红，而本计划的
门禁包含 `./pkg/architecture`。

修法（`pkg/state/message_sync.go`，已在 In scope）—— **一律以 `Compaction != nil` 判定，
不要写 `case "compaction":`（Role 是空串，那样写是死代码）**：
- `messageMatchKeys`：在 role switch **之前**，`if msg.Compaction != nil { return []string{"compaction:" + msg.Compaction.ID} }`；
- `messagesAlign`：先特判 `stored.Compaction != nil && message.Compaction != nil` → 比
  `Compaction.ID`；其余路径不变。
- 夹具必须带**非空 `EncryptedContent`**（`parseCompactionState` 要求非空，否则
  `parse_ok=false`、行被 `transcriptRowReachesModel` 丢掉 —— 探针实测）。

Check：`TestCompactionRowAnchorsTheReconciler`（canonical = [replacement（含一条
`Compaction{Type, ID, EncryptedContent}` 行）, 一条新行]、存储侧 = 同一份 replacement
→ `plan.start == len(canonical) − 1`，即只追加那一条新行）。

### Step 1 — 纯函数过滤

在 `pkg/state` 加一个纯函数（建议放 `session_store.go` 或新文件
`projection_dedup.go`）：

```go
// dropRowsTheCheckpointAlreadyAnswers removes post-boundary rows the checkpoint
// already carries: a tool result whose call the checkpoint both issued and
// answered, and the assistant row that re-issues only such calls. The pair goes
// together — dropping the result alone leaves a call nothing answers.
func dropRowsTheCheckpointAlreadyAnswers(replacement []llm.Message, future []storedMessage) []storedMessage
```

`listProjectedMessageRows` 在把 `futureRows` 追加进 `out` 之前调用它。
`C` 的构造：遍历 `replacement`，收集 assistant 行的 `ToolCalls[].ID` 与 tool 行的
`ToolCallID`，取交集。

Check：新增单测（Step 2）先红。

### Step 2 — 回归测试

`pkg/state/session_store_test.go`（或同包新测试文件）：

- `TestProjectionDropsRowsTheCheckpointAlreadyAnswers`：真实 store（照
  `pkg/run/orchestration_llm_test.go` 的 `newProgressStore` 写法：
  `state.OpenStateForTest` + `state.NewSessionStore(db, "main")` + `Ensure`），
  写一段带 tool call 的历史 → `AppendCompactCheckpoint`（`ReplacementHistory`
  含同一对 assistant/tool）→ 再把同一对行 append 到边界之后 →
  `ListRecentMessages` / `ListTranscriptMessages` 读到的投影里**没有**重复
  `tool_call_id`，且 `ListAllMessages` 仍看得到全部行。
- `TestProjectionKeepsALegitimatelyRepeatedUserMessage`：边界之后写一条与检查点里
  文本相同的 user 行 → 投影里仍在。
- `TestProjectionKeepsAnAnswerTheCheckpointTruncated`：检查点只有 assistant 发出
  call X、没有 tool 行回答 X；边界之后写 X 的回答 → 投影里仍在。

Check：`CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestProjection' -count=1`。

### Step 3 — 替换行带上「压缩前的模型」

`listProjectedMessageRows` 展开 `ReplacementHistory` 时只填
`ID / Role / Content / PartsJSON / CreatedAt`。`pkg/assembly/service.go` 的
`lastAssistantModel(turns)` 从尾向前找第一条带 `Model` 的 assistant 行，替换行没有
`Model` → **检查点之后的第一轮**（边界之后还没有任何带 model 的 assistant 行时）
`previousModel == ""`，「换模型」压缩触发器整段被跳过；一行新 assistant 落库后即恢复。

修法：展开替换行时，从**边界之前最新的一行**读出 `Model`（以及 `RunID` / `MessageID`
如果存在），填到替换行上。一条按 `(session_id, id)` 走索引的查询即可。
（gauge 的锚点问题不在这里：`TokenCountFromLastAPIResponse` 在替换行里找不到 usage
就返回 0，由 452 的「锚点 + 估算」统一处理。）

Check：`TestProjectionCarriesTheModelTheCheckpointReplaced`（压缩后、边界之后还没有新
assistant 行时，`lastAssistantModel` 仍返回压缩前的模型）。

### Step 4 — 截断不得拆散 tool call 对，也不得丢掉检查点

`listProjectedMessageRows` 末尾 `if limit > 0 && len(out) > limit { out = out[len(out)-limit:] }`。
调用方传 400 / 50 / 20（`pkg/run/config.go`、`pkg/assembly/hook.go`、
`pkg/gateway/channels.go`、`pkg/process/peer_outbound.go`）。截断可能：
(a) `len(replacement) > limit` 时把整个检查点丢掉；
(b) 窗口从一条 tool 结果开始，而发出它的 assistant 行被切掉。

修法：截断点必须落在「assistant tool_calls 行与其全部结果之后」；检查点永远保留
（`len(replacement) > limit` 时返回完整替换历史 + 能放下的尾部行）。

Check：`TestProjectionTruncationKeepsToolCallPairs`、
`TestProjectionTruncationKeepsTheCheckpoint`。

### Step 5 — 边界行与尾部行在同一个事务里读

`listProjectedMessageRows` 用 `s.db` 读边界行（`loadStoredMessageByRowID`），
用 `q`（调用方的事务）读 `futureRows`；并发的 `AppendCompactCheckpoint` 会让投影
混成「旧边界 + 新尾巴」。修法：边界行也走 `q`（`loadStoredMessageByRowID` 加一个
`dbtx` 形参，或在事务内联）。

Check：`TestBoundaryRowIsReadThroughTheCallersTx`（**确定性**单测：在一个事务里改
`compact_boundary_message_id` 之后，用同一个 `q` 读投影，断言读到的是新边界；并发
双连接测试不可判定，不做）。

### Step 6 — 模糊 user 锚点不得吞掉未存储的行

`pkg/state/message_sync.go` 的 `planTranscriptAppend` / `newCanonicalMessageIndex` /
`fuzzyUserMatch`：一条很短的存储 user 行会匹配到 canonical 里**最后一条**包含它的
消息，把 `start` 推到后面，中间那些存储里没有的行就被静默丢掉。

修法：模糊匹配只在「canonical 侧只有一个候选」时成立；否则退回精确身份
（tool 行按 `ToolCallID`、assistant 按首个 tool call id、user 按文本相等）。

Check：`TestFuzzyUserAnchorDoesNotSkipUnstoredRows`（存储侧一条短 user 行；canonical
= [包含它的长 user A, 一条存储里没有的 assistant X, 包含它的长 user B, 一条新行] →
X 与新行都必须被追加。canonical 只有一个候选时 `lastMatch` 本来就能命中，所以用例
必须至少两个候选，否则是空转）。

### Step 7 — 门禁

**构建前置（否则会把环境失败当成自己的改动坏了）**：`pkg/run` / `pkg/turn` /
`pkg/assembly` / `pkg/state` 的门禁需要 `third_party/pdfium` 与
`third_party/libtokenizers`（新 worktree 里从主 checkout 复制，或跑 `scripts/fetch-*.sh`）
以及 Makefile 里那段 `PKG_CONFIG_PATH` / `CGO_LDFLAGS`
（`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`）。
跑门禁前先 `df -h /System/Volumes/Data`（数据卷满会让链接失败、sqlite 连接卡死）；
空间不足时 `go clean -cache`（评审实测回收 ~6 GB）。

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./pkg/state/...
CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/run ./pkg/assembly -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Verification

- 单测红→绿（把 `dropRowsTheCheckpointAlreadyAnswers` 换成恒等函数必须红）。
- 事故会话只读复核（规则命中量）：把规则用 SQL 近似跑一遍，确认边界 707165 之后
  「`tool_step_id` 已在边界之前出现过」的 tool 行数量与 1009 行泄漏块同量级：

```bash
DB="file:$HOME/.forebrain/state/forebrain.state.sqlite?mode=ro"
SID='cli-33546976-3e29-4048-842b-6dcc65fe916f'
sqlite3 -readonly "$DB" "SELECT count(*) FROM fb_messages f WHERE f.session_id='$SID' AND f.id > 707165
  AND f.role='tool' AND EXISTS (SELECT 1 FROM fb_messages p WHERE p.session_id='$SID' AND p.id < 707165
  AND p.role='tool' AND p.tool_step_id = f.tool_step_id AND f.tool_step_id <> '');"
```

- 残留：user 行与纯文本 assistant 行按裁决保留（事故批次里 45 条 user 行），它们会在
  下一次自动压缩时被新检查点整体替换掉。**因此验收不能只数 tool 行**：加一条
  `TestProjectionAfterHealingIsBackToCheckpointPlusNewRows` —— 构造「检查点 + 泄漏块
  （含 user 行）+ 两条新行」，断言投影的估算 token 量 ≤ 检查点 + 新行 + 残留 user 行
  的量，且远小于泄漏前（给出具体倍数，例如 ≤ 泄漏前的 1/3）。这条断言才是
  「每轮一上来就压缩」这个用户可见症状的验收。

## Done criteria

- 投影里不存在「检查点已回答过」的 tool_call_id（单测 + 事故会话 SQL 复核）。
- `TestProjectionAfterHealingIsBackToCheckpointPlusNewRows` 绿（投影 token 量回到
  检查点 + 新行 + 残留 user 行的量级，≤ 泄漏前的 1/3）。
- 合法重复的 user 消息与「检查点截断了结果」的回答行都还在（两条负向单测绿）。
- `ListAllMessages`（审计 / replay）行为未变。
- **Step 0 可以单独提交**（它只改 `pkg/state/message_sync.go` + 在**已存在的**
  `pkg/state/message_sync_test.go` 里加两个测试，**不新建测试文件**），不必等 450；
  450 的 Step 2 断言依赖它先落地。
- 门禁全绿；改动只在 In scope。

## STOP conditions

- 需要改 `fb_messages` 数据或写迁移（owner 裁决是读侧修复，不是数据迁移）。
- 规则需要扩大到 user / 纯文本行才能让事故会话的投影回到正常量级：报告残留量，
  不要自行扩大规则。
- 450 尚未落地（**Step 0 除外**）。

## Maintenance

- 这条规则是 450 那类泄漏的**读侧兜底**，不是通用去重：它只认「检查点里已经成对
  存在」的 tool call id。将来若出现新的 pre-checkpoint 写入点，先修写入侧。
- 若将来给检查点换了存储形状（`ReplacementHistory` 之外的来源），`C` 的构造必须
  跟着改，否则规则会静默失效。

## Implementation Status

**Step 0 — APPROVE（2026-12-06，tech lead 复核）**

- 执行者：`custom/minimax-m4`（effort max），worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/451-heal-duplicated-rows`，
  分支 `451-heal-duplicated-rows`，基点 `eb068bea`，提交 `272fb9fa`
  （`fix(state): a compaction checkpoint row is its own identity`），未 push、未合并。
- 落地内容：`pkg/state/message_sync.go` +13（`messagesAlign` 首部特判两侧
  `Compaction != nil` → 比 `Compaction.ID`；`messageMatchKeys` 在 role switch 之前返回
  `compaction:<id>`）；`pkg/state/message_sync_test.go` +64（`TestCompactionRowIdentityIsItsCheckpointID`、
  `TestCompactionRowAnchorsTheReconciler`，加进既有文件，未新建）。
- 范围：`git diff --stat eb068bea..HEAD` = 2 文件 / +77 −0，全在 In scope；工作树干净。
- **我亲自复跑**（worktree 内，PKG_CONFIG_PATH + CGO_CFLAGS/CGO_LDFLAGS 带 rpath）：
  - 绿：`go test -tags fts5 ./pkg/state -run 'TestCompactionRow' -count=1` → `ok 0.314s`
  - 红（把 `message_sync.go` 临时换回 `eb068bea` 版）：两条都 FAIL，
    `match keys = [], want the checkpoint id alone` /
    `plan.start = 1, want 2: only the row after the checkpoint is new` —— 与计划预判逐字一致
  - 门禁：`gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./pkg/state/...` 净；
    `go test -tags fts5 ./pkg/state ./pkg/run ./pkg/assembly -count=1` → `ok 5.606s` /
    `ok 46.557s` / `ok 2.288s`；`go test -tags fts5 ./pkg/architecture -count=1` → `ok 2.330s`
    （`TestFileNamesHaveAtMostTwoUnderscores` 与 `TestTestFilesCorrespondToProductionFiles` 均过）。
- 偏差：无。执行者按计划逐字实现，未加空 `Compaction.ID` 守卫（计划未要求；已记为观察）。
- 环境备注（下一个执行者会撞上）：worktree 里需从主 checkout 复制 gitignored 的
  `third_party/libtokenizers/<triple>`、`third_party/pdfium/<triple>` 与 `pkg/gateway/dist`
  （否则 `pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 因空构建产物红）；只设
  `PKG_CONFIG_PATH` 不够，全局 `CGO_LDFLAGS` 会把 `-lpdfium` 塞进每个 cgo 二进制，需要
  `-Wl,-rpath,$PDFIUM/lib`（`scripts/multi-replica-test.sh` 的写法）。

**Steps 1–7 — APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`custom/minimax-m4`（effort max），worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/451-heal-rows`
  （分支 `451-heal-rows`，基点 `8a1dcf5f` = 450 已落地）。中途一次 HTTP 429（token plan
  额度耗尽）中断，`subagent_continue` 续跑完成；429 不是 STOP。落地提交 `70c23805`，
  rebase 到 dev `3a24a4f8`（446 已并入）后为 `c6087031`，按 owner 指令由我 `--ff-only`
  合并进 dev；随后按 446 的先例单独提交 `685989a8`
  （`chore(architecture): regenerate the package graph for the projection fix`，
  `scripts/package-graph.sh` 因 `pkg/state` 行数变化改写 `graph.json`）。worktree 与分支已删，未 push。
- 落地内容（4 文件，全在 In scope）：
  - `session_store.go` +208 −10：`dropRowsTheCheckpointAlreadyAnswers` +
    `checkpointAnsweredCallIDs`（C = assistant 发出 ∩ tool 回答）+ `everyToolCallIDIn`；
    `truncateProjection` + `projectionWindowStart`（截断不进检查点、窗口不从无主 tool
    结果开始）；`loadStoredMessageByRowID` 加 `dbtx` 形参、两个调用点都传 `q`；
    `preBoundaryRowIdentity` 让替换行继承 `RunID / MessageID / Model`。
  - `message_sync.go` +15 −10：`lastMatch` 的模糊 user 回退改为「canonical 侧恰好一个
    候选才成立」。
  - 测试 +521（全部加进既有 `session_store_test.go` / `message_sync_test.go`，未新建文件）：
    计划点名的 8 条 + `TestProjectionAfterHealingIsBackToCheckpointPlusNewRows`。
- **我亲自复跑**（worktree 内，rebase 前）：
  - 绿：9 个新测试 `ok 0.519s`；`gofmt` 空、`go vet -tags fts5 ./pkg/state/...` 净；
    `go test -tags fts5 ./pkg/state ./pkg/run ./pkg/assembly -count=1` →
    `ok 5.446s` / `ok 48.032s` / `ok 2.546s`；`./pkg/architecture` → `ok 2.409s`
  - 红（把 `session_store.go` + `message_sync.go` 换回基点）：9 条里 7 条 FAIL
    （`TestProjectionDropsRowsTheCheckpointAlreadyAnswers`、
    `TestProjectionCarriesTheModelTheCheckpointReplaced`、
    `TestProjectionTruncationKeepsToolCallPairs`、`TestProjectionTruncationKeepsTheCheckpoint`、
    `TestBoundaryRowIsReadThroughTheCallersTx`、`TestFuzzyUserAnchorDoesNotSkipUnstoredRows`、
    `TestProjectionAfterHealingIsBackToCheckpointPlusNewRows`）；两条负向单测按设计恒绿。
  - 事故会话只读 SQL：边界 707165 之后「`tool_step_id` 已在边界之前出现过」的 tool 行
    = **1017**（与 1009 行泄漏块同量级）。
  - rebase 到 `3a24a4f8` 后：`./pkg/architecture` 绿；`scripts/package-graph.sh` 会改写
    `graph.json`（已按先例单独提交）。
  - 合并后在主 checkout 复跑：9 个新测试 `ok 0.418s`、`./pkg/architecture` `ok 2.568s`、
    4 个文件 gofmt 净。
- 偏差三条（均判为可接受）：
  1. Step 3 的测试落在 `pkg/state`：它断言的是 `lastAssistantModel` 读取的那个事实
     （投影里最新一条带 model 的 assistant 行），因为 `lastAssistantModel` 是
     `pkg/assembly` 的未导出函数而 `pkg/assembly` 不在 In scope。
  2. Step 5 同时把 `modelContextFloor` 的边界读取改成走 `q`（不一起改的话，事务内刚设的
     边界行看不见，投影会静默退回整份 transcript）；两处都在 `session_store.go`。
  3. `graph.json` 的重新生成不在 In scope，按 446 的先例作为 dev 上的独立提交落地。
- 残留（按 owner 裁决保留，未自行扩大规则）：事故批次里的 user 行与纯文本 assistant 行
  仍在投影里，会在下一次自动压缩时被新检查点整体替换。
- 未做：真机 `zhipuai/glm-5.4` 长会话复核。
