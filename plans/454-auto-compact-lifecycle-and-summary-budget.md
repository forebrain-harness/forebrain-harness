# 454：压缩生命周期与摘要请求的正确性（reactive 标注 / 并发检查点 / 清空与边界 / 降档摘要预算）

Status: DONE
Priority: P1
Depends on: 450（写入侧）、451（`pkg/state` 读侧）先落地；与 452 串行（都改 `pkg/assembly/service.go`）。

## Why

2026-12-06 审计（生命周期方向）发现的四件事，都会让「一次压缩」以用户或下一次请求
看得见的方式收错尾。owner 裁决：本期一并修。

1. **reactive 压缩被当成 proactive 宣布。** `pkg/assembly/service.go` 的
   `TryCompactOnMessages` 里 `s.beginCompaction(ctx, sessionID, "auto", before)` 把
   trigger 写死成 `"auto"`；`result.Reactive`（`compactLiveMessages` 填的）从不进
   `event.ContextCompactedPayload`，所以没有任何 surface 能区分「provider 拒绝后被迫
   压缩」和「 proactively 压缩」。`pkg/turn/context.go` 的 `compactionTriggerText`
   已经准备好读 `p.Reactive`，只是拿不到。
2. **同一 session 的两次压缩会各写一个检查点。** `persistCheckpoint`
   （`pkg/assembly/service.go`）先 `LatestCompactBoundary` 读上一个边界、算出
   `WindowNumber = previous + 1`，再 `AppendCompactCheckpoint` 单独提交 —— 读改写不在
   一个事务里。手动 `/compact`（`pkg/turn/compaction.go`）或 gateway 的显式压缩与一次
   mid-turn 压缩并发时，两次都读到同一个 previous，写出**相同 WindowNumber /
   PreviousWindowID** 的两个边界：时间线上两张卡、一个孤儿检查点行、以及一个
   `ReplacementHistory` 与 transcript 不再对应的边界。
3. **清空（context reset）之后落地的边界会把已清空的上下文复活。**
   `modelContextFloor`（`pkg/state/session_store.go`）用
   `useProjection = boundaryID > 0 && boundaryID > resetID`：一次正在进行的压缩在
   `/clear` 之后提交边界，`boundaryID > resetID` 成立，于是「总结了那段已清空历史」
   的检查点成了当前模型上下文。
4. **降档（换到更小窗口的模型）时，摘要请求按当前模型定量、却发给旧模型。**
   `compactSession` 传 `previousClient`，而 `localCompact` 用
   `s.summaryInputBudget(ctx, …)`，它读 `s.PrimaryModel(ctx)`。结果是摘要请求被按**新**
   （更小）窗口裁剪后发给**旧**模型，或按旧窗口定量而被新模型拒绝。

## Approach

- `ContextCompactedPayload` 增加 `Reactive bool`（或复用 `Trigger`），`beginCompaction`
  的 trigger 按 `reactive` 取 `"reactive"` / `"auto"`；surface 的卡与
  `compactionTriggerText` 读它。
- `AppendCompactCheckpoint` 变成**条件写**：带上「我看到的上一个边界 row id /
  WindowNumber」，在同一个事务里核对，不匹配就返回冲突错误；`persistCheckpoint`
  收到冲突就放弃这次压缩（不写边界、不发完成事件，报告一次）。
- 边界写之前核对 context reset：`persistCheckpoint` 读
  `sessionContextResetRowID`，若它不小于「本次压缩覆盖的最新消息行 id」，拒绝提交。
- `summaryInputBudget` 接受「摘要请求实际发往的 provider/model/row」，降档路径传
  `previousModel` 的那一套。

## Scope

In scope（只允许改这些）：
- `pkg/assembly/service.go`（`beginCompaction` trigger、`persistCheckpoint` 冲突与
  reset 核对、`summaryInputBudget` 的模型参数）
- `pkg/assembly/compact_lifecycle.go`、`pkg/event/compact_events.go`（payload 字段）
- `pkg/state/session_store.go`（`AppendCompactCheckpoint` 条件写；与 451 的投影改动
  不同函数）
- `pkg/turn/context.go`（`compactionTriggerText` 读 reactive）、`pkg/tui/reducer.go`
  （卡文案，仅在需要时）
- 上述包的测试

Out of scope（明确不动）：
- 阈值 / 用量 / 校准（452）、写入侧泄漏（450）、投影去重（451）
- `pkg/llm/**`（455）

## Baseline 与 drift check

基线：dev `ae74023e`（451 落地后以其新尖为准）。执行前：

```bash
git log --oneline -1
git status --porcelain pkg/assembly pkg/event pkg/state pkg/turn pkg/tui
grep -n "beginCompaction(ctx, sessionID" pkg/assembly/service.go
grep -n "func (s Service) persistCheckpoint" -A 55 pkg/assembly/service.go
grep -n "func (s Service) summaryInputBudget" -A 22 pkg/assembly/service.go
grep -n "func (s \*SessionStore) AppendCompactCheckpoint" -A 40 pkg/state/session_store.go
grep -n "func (s \*SessionStore) modelContextFloor\|func (s \*SessionStore) listProjectedMessageRows\|func (s \*SessionStore) sessionContextResetRowID" pkg/state/session_store.go
grep -n "Reactive" pkg/event/compact_events.go pkg/turn/context.go pkg/assembly/service.go
```

STOP 条件：任一符号语义与上面描述不符；或 451 尚未落地（两者都改
`pkg/state/session_store.go`，但不同函数：451 改 `listProjectedMessageRows` /
`loadStoredMessageByRowID`，454 改 `AppendCompactCheckpoint`；451 落地后必须重跑本计划
的 drift check，确认 `AppendCompactCheckpoint` 与 `modelContextFloor` 未被 451 顺手改过）。

## Steps

### Step 1 — reactive 压缩的 trigger 字符串

冷读评审核实：`ContextCompactedPayload.Reactive` **已经存在**（`pkg/event/compact_events.go`），
`CompactResultPayload` 已填（`pkg/assembly/payload.go`），完成事件走它
（`pkg/assembly/compact_lifecycle.go`），`compactionTriggerText` 已读
（`pkg/turn/context.go`），TUI 已有断言（`pkg/tui/run_test.go`），
`result.Reactive = reactive`（`pkg/assembly/service.go`）。**只剩**
`beginCompaction(ctx, sessionID, "auto", before)` 把 trigger 写死成 `"auto"`。

修法：`beginCompaction` 的 trigger 按 `reactive` 取 `"reactive"` / `"auto"`；payload 与
surface 不动。

Check：`TestReactiveCompactionCarriesTheReactiveTrigger`（provider 溢出 → 生命周期事件的
trigger 是 `"reactive"`，卡与 `/context` 的 compactions 段说是被迫压缩）。

### Step 2 — 同一 session 的检查点串行写

- `pkg/state/session_store.go` 的 `AppendCompactCheckpoint`（本身已在单事务里，
  `compact_boundary_message_id` 有现成 select）：签名加
  `expectPreviousBoundaryRowID int64`（0 = 期望没有边界）。在同一个事务里先读当前
  `compact_boundary_message_id`，与期望不符就返回 `ErrCompactBoundaryMoved`（新错误），
  不写任何行。**不需要 schema 变更。**
- `pkg/assembly/service.go` 的 `persistCheckpoint`：现在把读到的 row id 丢了
  （`_, previous, err := s.Sessions.LatestCompactBoundary(...)`），改成一起传下去；
  收到 `ErrCompactBoundaryMoved` 时返回错误、**不写边界**，`run.fail(err)` 一次。
  **代价写清楚**：输的那次摘要请求已经跑完（一次 LLM 调用白花），不重试 —— 并发压缩
  本身罕见，重试只会和赢家再撞一次。

Check：`TestConcurrentCompactionsWriteOneCheckpoint`（两个 goroutine 对同一 session
各跑一次 `persistCheckpoint`，断言只有一个边界行、`WindowNumber` 连续、另一个返回
冲突错误）；用 `-race` 再跑一遍。

### Step 3 — 清空之后不再复活已清空的上下文

- `pkg/state/session_store.go`：`sessionContextResetRowID` 未导出且要 `dbtx`
  （`pkg/assembly` 拿不到）→ 加一个导出读（例如 `SessionContextResetRowID(ctx) (int64, error)`）。
- `pkg/assembly/service.go`：**在压缩开始时**抓「本次压缩覆盖的最新消息行 id」
  （`LatestTranscriptRowID` 或等价读法；提交时再读会拿到 reset 之后的新行，判据永远
  不触发），`persistCheckpoint` 提交边界之前读 reset cursor；若
  `resetID >= 覆盖的最新行 id`，返回错误、**不写边界**。

Check：`TestCompactionDoesNotResurrectAClearedContext`（压缩进行中插入一次 context
reset → 不写边界，投影仍从 reset cursor 起）。

### Step 4 — 降档摘要按它实际发往的模型定量

`pkg/assembly/service.go`：`summaryInputBudget` 加 `provider, model, row string` 形参
（不再读 `s.PrimaryModel(ctx)`）；`localCompact` / `compactSession` 在降档路径上传
`previousClient` 对应的 provider/model。**row 传 `""`**：`CompactLLMForModel(model string)`
只收 model，旧模型的 row 明确不可知（`pkg/assembly/service.go` 注释），传当前 row 会把
新 row 的拒绝上界套到旧模型上；provider 从 `s.ModelProvider(previousModel)` 取。

Check：`TestDownshiftSummaryIsSizedForTheModelItIsSentTo`（旧模型 1M、新模型 200k：
摘要请求按 1M 定量并发给旧模型）。

### Step 5 — 门禁

**构建前置（否则会把环境失败当成自己的改动坏了）**：`pkg/run` / `pkg/turn` /
`pkg/assembly` / `pkg/state` / `pkg/tui` 的门禁需要 `third_party/pdfium` 与
`third_party/libtokenizers`（新 worktree 里从主 checkout 复制，或跑 `scripts/fetch-*.sh`）
以及 Makefile 里那段 `PKG_CONFIG_PATH` / `CGO_LDFLAGS`
（`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`）。
跑门禁前先 `df -h /System/Volumes/Data`（数据卷满会让链接失败、sqlite 连接卡死）；
空间不足时 `go clean -cache`（评审实测回收 ~6 GB）。

```bash
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./pkg/assembly/... ./pkg/event/... ./pkg/state/... ./pkg/turn/... ./pkg/tui/...
CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly ./pkg/event ./pkg/state ./pkg/turn ./pkg/tui -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Verification

- 四条各有先红后绿的单测（执行记录贴红态输出）。
- 端到端：一次真机或 fake provider 的 overflow → 卡上写「forced by the provider…」。
- 并发：Step 2 的测试用 `-race` 再跑一遍（`CGO_ENABLED=1 go test -race -tags fts5 ./pkg/state -run TestConcurrentCompactions -count=1`）。

## Done criteria

- reactive 压缩在卡、`/context`、事件 payload 上都如实标注。
- 同一 session 的并发压缩只落一个边界（单测 + `-race`）。
- reset 之后不会因为在飞的压缩而复活旧上下文（单测）。
- 降档摘要按目标模型定量（单测）。
- 门禁全绿；改动只在 In scope。

## STOP conditions

- 需要改 450 / 451 / 452 的范围（阈值、写入侧、投影去重）。
- Step 2 的条件写需要改 `fb_sessions` 的 schema（应当只需要一次事务内的读 + 比较）。
- 与别的会话在 `pkg/assembly/service.go` 的未提交改动冲突。

## Maintenance

- 「谁在写检查点」以后只有 `AppendCompactCheckpoint` 一条路；新增压缩入口必须走它，
  不要自己 `UPDATE fb_sessions SET compact_boundary_message_id`。
- `ContextCompactedPayload` 的 `Reactive` 是 surface 唯一区分被迫压缩的字段，新增
  surface 必须读它，不要再从 trigger 字符串猜。

## Implementation Status

**APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`custom/minimax-m4`（effort max）。worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/454-compaction-lifecycle`
  （分支 `454-compaction-lifecycle`，基点 `599c6f9e` = 450/451/452 已落地），提交
  `397a42bd` `fix(compaction): end a compaction the way it actually ended`。dev 未前进，
  按 owner 指令由我 `--ff-only` 合并；随后单独提交 `6df64094`
  （`chore(architecture): regenerate the package graph for the compaction lifecycle fix`）。
  worktree 与分支已删，未 push。
- 落地内容（11 文件 +541 −56）：
  - `pkg/state/session_store.go`：`ErrCompactBoundaryMoved`；
    `AppendCompactCheckpoint(…, expectPreviousBoundaryRowID)` 在同一个事务里读
    `compact_boundary_message_id` 并比对，不匹配就什么都不写；导出读
    `SessionContextResetRowID`。
  - `pkg/assembly/service.go`：`beginCompaction` 的 trigger 按 `reactive` 取
    `"reactive"` / `"auto"`；`compactSession` 与 `compactLiveMessages` 在**压缩开始时**抓
    `LastTranscriptRowID` 作为 `coveredRowID`，`persistCheckpoint(…, coveredRowID)` 在提交
    边界前核对 reset cursor（`resetRowID > 0 && resetRowID >= coveredRowID` → 拒绝、不写
    边界、不发完成事件）；`summaryRequestModel` + `currentSummaryModel` /
    `previousSummaryModel`，`summaryInputBudget(…, provider, model, row)`（降档路径 row 传 `""`）。
  - 测试：`TestReactiveCompactionCarriesTheReactiveTrigger`、
    `TestConcurrentCompactionsWriteOneCheckpoint`、`TestConcurrentCompactionsPersistOneBoundary`、
    `TestCompactionDoesNotResurrectAClearedContext`、
    `TestDownshiftSummaryIsSizedForTheModelItIsSentTo`、
    `TestContextReportSaysAReactiveCompactionWasForced`。
- **我亲自复跑**（worktree 内）：
  - `gofmt -l cmd pkg third_party plugins` 空；6 条新测试 `ok`（assembly 1.299s /
    state 0.511s / turn 0.521s）；`-race` 并发测试 `ok`（state 4.154s / assembly 4.460s）；
    门禁 `assembly` `ok 3.313s`、`event` `ok 0.767s`、`state` `ok 5.707s`、
    `turn` `ok 5.075s`、`architecture` `ok 2.190s`。
  - 合并后在主 checkout：architecture `ok 2.365s`、6 条新测试 `ok`（assembly 0.783s /
    state 0.673s / turn 0.442s）。
  - 未由我复跑：`pkg/tui`（本阶段没有改任何 tui 文件；执行者跑过 `ok 231.316s`）。
- 偏差与判断（均判为可接受）：
  1. 两个 In-scope 之外的**测试**文件因 `AppendCompactCheckpoint` 签名变化必须改：
     `pkg/run/orchestration_llm_test.go`（2 处调用）与 `pkg/gateway/api_extra_test.go`
     （它的 checkpoint 夹具现在读 `LatestCompactBoundary` 再传）。无生产文件越界。
  2. Step 2 的 assembly 并发测试靠「先拿 SQLite 写锁 300 ms」逼出交错；交错没撞上时会
     **响亮地失败**（不会假绿），可接受但属时序依赖。
  3. Step 3 按计划设计仍留一个窗口：reset 落在「读 reset cursor」与「边界事务提交」之间时
     挡不住（TOCTOU），已在执行记录里写明。
  4. Step 4 需要计划字面之外的一个决定：`summaryInputBudget` 不能再走 `s.modelLimits`
     （它按会话配置的 row 回答），新增 `summaryModelLimits` 在「被命名的模型不同于
     `PrimaryModel`」时按 provider/model pair 回答。
  5. 计划的 Verification 里「卡上写 forced by the provider…」这一条没有落点：TUI 压缩卡只渲染
     token 与时长，措辞在 `/context`（`compactionTriggerText`）与事件 payload；两者分别由
     `pkg/turn` 与 `pkg/assembly` 的新测试钉住。
- 既有、未动：`persistCheckpoint` 对还没有存储行的 session 会在 `EnsureInitialWindowID`
  报 `sql: no rows in result set`。
- 未做：真机 `zhipuai/glm-5.4` 复核。
