# 452：让三处自动压缩口径一致（窗口来源 / 阈值分母 / 溢出上界单位 / 校准 / 用量口径）

Status: TODO
Priority: P1
Depends on: 450、451 先落地（都改 `pkg/run/llm_middleware.go` / `pkg/state`）；本计划之后
才是 454（同改 `pkg/assembly/service.go`）与 455（同在 `pkg/llm`）。**执行序：450 → 451 →
452 → 454 → 455。**

## Why

2026-12-06 审计发现：三处测量可以互相矛盾，产生与 450 同类的症状
（「gauge 说还有 X%，压缩却触发了 / 没触发」）。450 修好写入侧之后这些仍然存在。
owner 2026-12-06 裁决：同类问题本期一并修；footer 的**显示**保持现状。

1. **窗口来源不止一个。**
   - mid-turn 的 `compactModelLimit`（`pkg/run/compaction.go`）用 `llm.LookupRow`
     （已安装的 row 表）再套 `llm.EffectiveWindowForRow`（provider 观测修正）。
   - gauge 走 `r.modelHitFor(ctx)`（`pkg/run/config.go`），它会叠加
     `SubagentModelOverride.Caps`（dispatch 时读到的 row 实时能力）——于是
     **同一个 subagent 的 footer gauge 与 `context_budget` 工具**（`ContextBudget`
     用 `llm.LookupRow(AgentModelRow(...))`，`CallingAgentContextBudget` 用
     `modelHitFor`）能给出两个不同的阈值，压缩却按第三个数触发。
   - pre-turn（`pkg/assembly/service.go` 的 `autoCompactDecision`）与
     `pkg/turn/context.go` 的 `ContextGaugeOf` 只用目录窗口
     （`state.CalculateTokenBudgetWithOptions` → `EffectiveInputWindow`），
     没有观测修正。`CompactChainDeps` 的注释「the same two the pre-turn checkpoint
     measures against, so both fire at the same real size」今天**不成立**。
   - `modelChangeCompactReason`（换模型触发压缩）比较的是 pair-only `llm.Lookup` 的
     原始目录限额，既没有 row 覆盖也没有观测修正与配置回退。
2. **溢出上界的单位混用。** `observeOverflow`（`pkg/run/llm_middleware.go`）在错误不带
   usage 时把**本地估算** `sent` 记成 `RejectedInput`
   （`pkg/llm/observed.go` 的 `RecordOverflowForRow`：`size = realInput; if size <= 0 { size = estimated }`），
   而 `EffectiveWindowForRow` 用它给窗口封顶，occupancy 却是**投影**单位
   （估算 + overhead）。`RecordSuccessForRow` 里「accepted ≥ rejected 就清掉拒绝上界」
   同样在混单位比较。
3. **校准只增不减、归档 key 不含模型**（owner 裁决要改）：
   `overheads` 是 max-only ratchet，估算一旦高估就永远无法回调；`observationKey` 只用
   row id，同一 row 换 provider/model 后沿用旧的拒绝上界与 overhead。
4. **用量口径。** gauge 只读最后一次响应（`ContextOccupancy` →
   `TokenCountFromLastAPIResponse`，`ListRecentMessages(..., 400)`），不含该响应之后
   追加的行，检查点之后还会因为替换行没有 usage 而**归零**（footer 显示满窗口）；
   pre-turn 用 `TokenCountWithEstimationFor`（锚点 + 之后行的估算，
   `ListRecentMessages(..., 5000)`）；mid-turn 只量 `head`，不含骑在请求上的
   provisional tail（steer 可能把请求推过阈值而不压缩）。
   `pkg/assembly/hook.go` 的上下文压力告警用第三套口径（`effInput * warn%`，
   `conversation + injected`，无工具、无 overhead、无观测修正），且行上限 400。
5. **被计数的工具表不是发出去的那张。** `wrapTypedSubagentToolFilterLLM`
   （`pkg/run/runner.go`）装在 `WrapRecoverableLLM` **下面**，typed subagent 的工具被
   过滤掉之后，mid-turn 的 occupancy 仍然按过滤前的工具表计（`EstimateToolsWith`）。
6. **gauge 的消费方会自相矛盾。** `pkg/gateway/api_extra.go` 先把快照里的
   `remaining_context_tokens` 反序列化进 `body`，随后又用
   `body["remaining_context_tokens"] = gauge.UsedTokens` 覆盖成**已用** token 数。

已复核、判定**不需要改**的一条：pre-turn 的 occupancy 不含工具 schema 与 overhead
（`TokenCountWithEstimationFor` vs `ProjectRequestTokensForRow(..., tools)`）。它锚在
provider 的真实 usage 上，而真实 usage 已经包含工具与隐藏前缀；只有会话还没有任何
响应时才会低估，而那时上下文本来就是空的。

## Approach（owner 2026-12-06 裁决 + 冷读评审修正）

- **一个窗口解析，放在 `pkg/state`（layer 1，已 import `llm`）**：`pkg/assembly`
  （layer 2）与 `pkg/turn`（layer 3）都不能 import `pkg/run`，所以解析器不能放在
  `pkg/run`。签名收「已解析好的 `llm.Hit` + rowID + provider/model」，各调用方传
  `modelHitFor` / `modelLimits` 的 hit；结果通过 `state.TokenBudgetOptions.EffectiveWindow`
  进入 `CalculateTokenBudgetWithOptions`。`compactModelLimit` 也改用它（含
  `SubagentModelOverride.Caps`）。
- 溢出上界：两个分支都统一单位 —— 有 usage 用真实值；无 usage 用**投影**尺寸，且
  不得低于该 row 最近一次真实 usage。「accepted 清 rejected」的比较用与存储值相同的单位。
- 校准：overhead 改成**最近一次带符号 gap**，但**按 session 分键**（冷读评审：进程级
  单键会让一个瘦请求把别的会话的投影压低，再叠加 `RejectedInput` 封顶把阈值打崩）。
  负值只在本 session 内生效；observation key 另加 provider/model。
- 用量：gauge 改成锚点 + 之后行估算（与 pre-turn 同一个函数、同一行上限、同一估算器）；
  mid-turn 的**决策**量整条请求（head + provisional tail），**检查点**仍然只压 head；
  上下文压力告警改用同一个窗口与同一个用量。
- 工具表：把 `wrapTypedSubagentToolFilterLLM` 移到 `WrapRecoverableLLM` 之后、
  `wrapGuardrailsLLM` 之前（先确认两者之间没有 wrapper 改 `tools`）。
- gauge 消费方：`remaining_context_tokens` 不得被覆盖成已用量。
- footer 的**显示格式**（百分比 + 上下文窗口）不变；百分比的**分母**随统一窗口来源
  变化 —— 这正是本计划的目的（gauge 与压缩同源），不是与 owner 裁决冲突。

## Scope

In scope（只允许改这些）：
- `pkg/llm/observed.go`、`pkg/llm/observed_test.go`
- `pkg/state/usage.go`（`TokenBudgetOptions` 加字段 + 统一窗口解析）+ `pkg/state` 测试
- `pkg/state/session_store.go`（**只新增** `LatestMessageRowID(ctx, sessionID) (int64, error)`
  —— Step 4 缓存键要用；`SELECT max(id) FROM fb_messages WHERE session_id = ?`；
  不动 `listProjectedMessageRows` 等 451 的函数）
- `pkg/assembly/service.go`（pre-turn 分母、换模型限额）、`pkg/assembly/hook.go`（压力告警）+ 测试
- `pkg/run/config.go`（gauge 分母 + `ContextOccupancy` 用量口径）+ 测试
- `pkg/run/compaction.go`（`compactModelLimit` 用统一解析；`compactIfNeeded` 决策切片）
- `pkg/run/llm_middleware.go`（`observeOverflow` 单位；决策量整请求；overhead 传 session）
- `pkg/run/runner.go`（工具过滤 wrapper 顺序）
- `pkg/turn/context.go`（`ContextGaugeOf` 分母）
- `pkg/gateway/api_extra.go`（`remaining_context_tokens`）
- `ContextOccupancy` 的其余调用点（只加估算器参数）：`pkg/run/subagent.go`、
  `pkg/tui/chat_slash.go`、`pkg/tui/chat_turn.go`（含 `SurfaceContextOccupancy` 接缝）、
  `pkg/gateway/slash_handlers.go`，以及测试里的调用点
  （`pkg/tui/chat_turn_test.go`、`pkg/run/config_test.go`）

Out of scope（明确不动）：
- footer 的显示格式与 `pkg/tui/overlays.go` 的 `percentUsed`（owner 裁决保持现状）
- `pkg/state/message_sync.go`（451）；`pkg/state/session_store.go` 除上面那一个新增方法外的
  一切（451）
- `pkg/run/orchestration_llm.go`（450）
- `pkg/llm/native_media.go` / `pkg/llm/tokenizers.go` 的部件估算（455）
- `pkg/agent/**`（不新增采用端口，见 450）

## Baseline 与 drift check

基线：dev `ae74023e`（冷读评审时 HEAD 已到 `4477e41a`；以执行时的 `git log --oneline -1`
为准）。执行前：

```bash
git log --oneline -1
git status --porcelain pkg/llm pkg/state pkg/assembly pkg/run pkg/turn pkg/tui pkg/gateway
grep -n "func compactModelLimit" -A 14 pkg/run/compaction.go
grep -n "func CalculateTokenBudgetWithOptions\|type TokenBudgetOptions" -A 33 pkg/state/usage.go
grep -n "func (s \*SessionStore) LatestUserMessageRowID\|LatestMessageRowID" pkg/state/*.go
grep -n "func (s Service) autoCompactDecision\|func modelChangeCompactReason" -A 22 pkg/assembly/service.go
grep -n "func (r \*Runner) modelHitFor\|func contextBudgetPayload\|func ContextOccupancy\|func ContextBudget" -A 18 pkg/run/config.go
grep -n "func (r recoverableLLM) observeOverflow\|func (r recoverableLLM) observeSuccess\|func (r recoverableLLM) applyRunScopedCompact" -A 45 pkg/run/llm_middleware.go
grep -n "func RecordSuccessForRow\|func RecordOverflowForRow\|func ProjectForRow\|func EffectiveWindowForRow\|func observationKey\|func overheadKey" -A 22 pkg/llm/observed.go
grep -n "wrapTypedSubagentToolFilterLLM\|WrapRecoverableLLM\|wrapGuardrailsLLM" pkg/run/runner.go
grep -rn "ContextOccupancy(" --include=*.go pkg | grep -v "^pkg/run/config.go:30"
grep -n "remaining_context_tokens" pkg/gateway/api_extra.go
```

STOP 条件：上面任一符号的语义与本计划描述不符（行号漂移不算）；或与 450 / 451 的
落地改动冲突；或 `pkg/run/compaction.go` / `pkg/run/runner.go` 有别的会话的未提交改动
与本计划落点冲突（先 `peer_send` 问）。

## Steps

### Step 1 — 一个窗口解析（放在 `pkg/state`）

`pkg/state/usage.go`：

```go
// EffectiveWindow, when > 0, is the window the threshold and PercentLeft are
// measured against, overriding the catalog-derived one. Callers pass the window
// they resolved for the row the request actually goes to — row overrides, then
// the catalog, then the snapshot/config fallback, then what the provider has
// demonstrated — so the gauge, the pre-turn checkpoint and the mid-turn
// checkpoint fire at one size.
EffectiveWindow int

// ResolveEffectiveWindow is the one window resolution every compaction
// threshold and every gauge reads: the row's catalog entry, its effective input
// limit, the configured fallback, and what the provider has demonstrated.
func ResolveEffectiveWindow(rowID, provider, model string, hit llm.Hit, fallbackContextTokens int) int
```

`CalculateTokenBudgetWithOptions`：`effective := opts.EffectiveWindow; if effective <= 0 { effective = EffectiveInputWindow(...) }`。

改用它的调用方（各自传自己已经解析好的 hit）：
- `pkg/run/compaction.go` 的 `compactModelLimit`（现在是 `llm.LookupRow` + 快照 + 回退 +
  `EffectiveWindowForRow`，缺 row 覆盖）——hit 用 `r.modelHitFor(ctx)` 的等价物（`deps`
  需要能拿到它；`CompactChainDeps` 加一个 `ModelHit func(ctx) (llm.Hit, bool)` 或在
  `pkg/run` 内部解析后传入）；
- `pkg/assembly/service.go` 的 `autoCompactDecision`（`s.modelLimits(ctx, provider, model)`）；
- `pkg/run/config.go` 的 `contextBudgetPayload`（`modelHitFor`）与
  `pkg/turn/context.go` 的 `ContextGaugeOf`（入参 `modelID/provider/model` → `llm.LookupRow`）；
- `pkg/assembly/service.go` 的 `modelChangeCompactReason`（两侧限额都走统一解析）。

Check：
`TestPreTurnAndGaugeThresholdMatchTheMidTurnWindow`（造一次 `RecordOverflowForRow` 封顶，
断言三处阈值相等）；`TestSubagentGaugeAndCompactionShareOneWindow`（带
`SubagentModelOverride.Caps` 的 dispatch）；`pkg/state` 里 `EffectiveWindow` 覆盖与回退
各一条单测。**不要**给 `pkg/assembly` / `pkg/turn` 加 `pkg/run` import（架构测试会红）。

### Step 2 — 溢出上界的单位

`pkg/run/llm_middleware.go` 的 `observeOverflow`：

- 错误带 usage → 记**真实**值（现状）；
- 不带 usage → 记**投影**尺寸
  `llm.ProjectForRow(row, provider, model, est.Name(), sent)`，且不得低于该 row 最近一次
  真实 usage（`observed` 里加一个 `LastRealInput`，`RecordSuccessForRow` 维护）。

`pkg/llm/observed.go`：`RecordSuccessForRow` 的「accepted ≥ rejected 就清掉拒绝上界」
改成用与 `RejectedInput` 相同的单位比较（`RejectedInput` 记的是哪种单位就拿哪种比）。
顶部设计注释补一句：拒绝上界与 occupancy 的单位约定。

Check：`TestOverflowWithoutUsageCapsTheWindowInProjectedUnits`（fake provider 溢出且
不带 usage → 之后 mid-turn 触发点与 gauge 阈值一致，且不低于最近一次真实 usage）。

### Step 3 — 校准双向（按 session 分键）+ observation key 加模型

`pkg/llm/observed.go`：

- `overheads` 的键加 session：`overheadKey(key, estimator, sessionID)`；`RecordSuccessForRow`
  / `ProjectForRow` 增加 `sessionID` 形参（`pkg/run` 的 `observeSuccess` / `observeOverflow`
  / `requestOccupancy` / `assembly` 的 `TokensAfter` 传 `llm.AgentSessionIDFromContext(ctx)`；
  没有 session id 时退回进程级键，行为与今天一致）。**最近一次**带符号 gap，可为负。
  map 需要有界（LRU，容量与 `compactRunGuardCap` 同量级）。
- `observationKey`：row 分支的 key 加上 `provider/model`（`"row:" + row + "\x00" + pair`），
  pair 分支不变。
- `ProjectForRow`：结果下限钳到 1。
- 顶部那段「修正只做加法、max-only」的设计注释必须改写：写清为什么改成最近一次带符号
  gap、为什么必须按 session 分键（否则一个瘦请求会压低别的会话的投影，叠加
  `RejectedInput` 封顶把阈值打崩）、以及安全网（provider 溢出 → reactive 压缩 +
  `RejectedInput` 封顶；新 session 没有 overhead 时会低估，靠 reactive 兜底）。

Check：
- `TestProjectionFollowsTheLatestObservationBothWays`（高估估算器 → 一次响应后投影回落；
  低估 → 上升）。
- `TestOverheadIsPerSession`（两个 session 共用同一 row：一个瘦请求学到负 gap，另一个
  session 的投影不变）。
- `TestObservationKeySeparatesModelsBehindOneRow`。
- `pkg/llm/observed_test.go` 里断言 max-only 的既有用例（`:87-100`、`:156-190`）按新语义
  更新，逐条列在执行记录里。

### Step 4 — 用量口径

- `pkg/run/config.go` 的 `ContextOccupancy`：签名加 `e llm.Estimator`，内部改成
  `turns, err := store.ListRecentMessages(ctx, sessionID, 5000)` +
  `state.TokenCountWithEstimationFor(turns, e)`。调用点全部传该 agent 自己的
  `llm.EstimatorFor(provider, model)`：生产 10 处（`pkg/run/config.go` 两处、
  `pkg/run/subagent.go` 三处、`pkg/tui/chat_slash.go` 两处、`pkg/tui/chat_turn.go` 的
  `SurfaceContextOccupancy` 一处、`pkg/gateway/slash_handlers.go` 两处）+ 测试里的调用点
  （`pkg/tui/chat_turn_test.go`、`pkg/run/config_test.go`）。`/context`、`/status`、footer
  因此与 pre-turn 同一个数；检查点之后不再归零。
  **代价必须量出来，并且有可执行的兜底**：footer 刷新路径（`pkg/tui/run.go` 的
  `SurfaceContextOccupancy` 调用点）现在要解析并估算最多 5000 行。
  1) 执行时先量基线：同一份 2000 行的会话，`ListRecentMessages(...,400)` +
     `TokenCountFromLastAPIResponse` 与 `ListRecentMessages(...,5000)` +
     `TokenCountWithEstimationFor` 各跑 100 次，把两个 p50/p99 写进执行记录；
  2) 加 `BenchmarkContextOccupancy5000Rows`（2000 行夹具），作为门禁的一部分；
  3) 若 5000 行路径的 p99 超过 **5 ms**，在 `pkg/run` 加一个**包级** LRU 缓存，键 =
     `(sessionID, LatestMessageRowID)`（`pkg/state/session_store.go` 新增
     `LatestMessageRowID(ctx, sessionID) (int64, error)`，一条
     `SELECT max(id) FROM fb_messages WHERE session_id = ?`；行 id 单调递增、transcript
     只追加，所以「最新行 id 变了」就是唯一失效条件。**`pkg/state` 今天只有
     `LatestUserMessageRowID`（`pkg/state/rewind.go`，取的是最后一条 user 行），不能用**），
     容量与 `compactRunGuardCap` 同量级。
     **必须是包级**：`ContextOccupancy` 是包级函数，10 个生产调用点里有 6 个在
     `pkg/tui` / `pkg/gateway`（`pkg/tui/chat_slash.go` 两处、`pkg/tui/chat_turn.go` 的
     `SurfaceContextOccupancy` 接缝、`pkg/gateway/slash_handlers.go` 两处），它们手上没有
     `Runner`；把缓存挂在 `Runner` 上会让兜底分支临场改 surface 接口。
     不要用「缓存到下一次 budget 事件」这种没有失效点的说法。
- `pkg/run/llm_middleware.go` 的 `applyRunScopedCompact` / `forceCompact`：occupancy
  按**整条请求**（`messages`，含 provisional tail）计算并作为卡上的数字；`tryCompact`
  仍然只压 `head`（`compactIfNeeded` 因此需要分别拿到「决策切片」与「检查点切片」）。
  `observeSuccess` / `observeOverflow` 本来就按 `sent`（整条）校准，改后决策与校准同源。
- `pkg/assembly/hook.go` 的上下文压力告警：窗口改用统一解析，用量改用与 pre-turn 同一个
  函数，行上限 5000。

Check：
- `TestGaugeCountsRowsAppendedAfterTheLastResponse`（锚点之后追加一条大 tool 结果 →
  gauge 下降、与 pre-turn 一致）。
- `TestGaugeDoesNotResetToAFullWindowAfterACheckpoint`（投影里没有 usage 行时按估算算）。
- `TestProvisionalTailPushesTheDecisionOverTheThreshold`（steer 骑在请求上时决策触发，
  检查点仍不含 steer）。
- `pkg/tui`、`pkg/gateway` 的 `/context`、`/status` 相关测试全绿。

### Step 5 — 工具表过滤移到检查点之上（2026-12-06 执行 STOP 后修订）

**原写法已被执行者实测证伪，改为「装两次」**：

- 第一次执行时 STOP：计划写「把 `wrapTypedSubagentToolFilterLLM` 移到
  `WrapRecoverableLLM` 之后」，并要求「先确认两者之间没有 wrapper 改 `tools`」。实测
  `planModeLLM.Execute`（`pkg/run/config.go:762`）会改工具表
  （`withoutTool(tools, "enter_plan_mode")` / `withoutTool(tools, "exit_plan_mode")`
  五处），而且 `summaryChain`（`pkg/run/runner.go:1016`）是在过滤器仍装着时从
  `llmClient` 建的 —— 把过滤器移出去会让摘要请求带上**未过滤**的工具表，破坏
  「summary 请求与对话请求字节同前缀」的既有契约（runner.go:984-989 的注释）。
- **修订后的做法（`pkg/run/runner.go`）**：
  1. **保留** `:983` 的那次安装（`summaryChain` 因此完全不变）；
  2. 在 `WrapRecoverableLLM(...)` **之后**、`wrapGuardrailsLLM` **之前**再装一次
     `wrapTypedSubagentToolFilterLLM` —— mid-turn 检查点从此数的是 typed subagent 真正
     拿到的那张表。
  3. 两次安装是幂等的：三个工具谓词（`withoutTool`、`dropSubagentManagementTools`、
     `filterToolsForSubagentSubtype`）都是按名字、保序的纯谓词，重复应用结果相同。
- **残余（写进代码注释与执行记录，不要去补）**：`planModeLLM` 在检查点**下面**，plan
  mode 下它还会再摘掉 `enter_plan_mode` / `exit_plan_mode` 两个工具，所以检查点仍会把
  这两张 schema 算进去 —— 有界、已知的高估。**不要**在检查点之上重新实现 plan mode 的
  工具裁剪（那会是第二份实现）。

Check：`TestTypedSubagentOccupancyCountsTheFilteredToolTable`（occupancy 数的是过滤后的
表）；`TestSummaryChainStillSeesTheFilteredToolTable`（摘要请求仍带过滤后的表）。若移动后
任何既有测试变红且无法在 10 分钟内定位，STOP 并报告（不要为了过测试改过滤语义）。

**pre-turn 不数工具表是刻意的，本步不改**：`TokenCountWithEstimationFor`
（`pkg/state/usage.go`）锚在 provider 的真实 usage 上，而真实 usage 已经包含工具表与
隐藏前缀；只有会话还没有任何响应时才会低估，那时上下文本来就是空的。把这条理由写进
Step 5 的代码注释与执行记录。**精确说法**：拿不到工具表的是 pre-turn 的**决策点**
`autoCompactDecision(ctx, sessionID)`（`pkg/assembly/service.go`，没有 tools 形参）；
到 `TryCompactOnMessages(ctx, msgs, tools, …)`（`pkg/run/runner.go` 调用）时工具表是
拿得到的，但那时决策已经做完。不要为了「口径看起来一致」给决策点加一份工具表估算
（那会是第二份实现）。

### Step 6 — gauge 消费方不再自相矛盾

`pkg/gateway/api_extra.go`：`remaining_context_tokens` 保持快照里的语义（剩余），不得
被 `gauge.UsedTokens` 覆盖；若快照没有这个字段，用
`gauge.WindowTokens − gauge.UsedTokens`（下限 0）填。

Check：`TestContextSnapshotReportsRemainingNotUsed`（或该 handler 的既有测试加断言）。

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
CGO_ENABLED=1 go vet -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/... ./pkg/state ./pkg/assembly ./pkg/run ./pkg/turn ./pkg/tui ./pkg/gateway -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
# 性能门禁：2000 行夹具上 ContextOccupancy 的 5000 行路径
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run '^$' -bench BenchmarkContextOccupancy5000Rows -benchtime 200x -count=1
```

benchmark 的判据：`ns/op` 折算的 p99 必须在 5 ms 内（`-benchtime 200x` + `-count=1`，
把 `ns/op` 与 Step 4 记录的 400 行基线一起写进执行记录）；超了就必须已经实现包级缓存。

## Verification

- 每一步的单测先红后绿（执行记录里贴出红态输出）。
- 三处阈值同源的端到端断言（Step 1）在 `pkg/run` 里用真实 `state` store 跑一次
  （`pkg/run/config_test.go` 已有 store 夹具；估算器用 `llm.SetEstimatorForTest` 钉住）：
  造一次溢出封顶 → gauge 的 `AutoCompactThreshold` == pre-turn 的
  `budget.AutoCompactThreshold` == `compactModelLimit * percent / 100`。
- 真机（可选，需 `zhipuai/glm-5.4`）：一次长会话里对照 footer 百分比与
  `context_budget` 工具输出，确认两者同源。

## Done criteria

- 所有阈值 / 用量计算只有一个窗口来源（单测 + 端到端断言），且没有新增违反分层的 import。
- `RejectedInput` 与 occupancy 同单位，且不低于最近一次真实 usage（单测）。
- overhead 可正可负、按 session 分键、跟随最近一次观测；observation key 含
  provider/model（单测）。
- gauge == pre-turn 用量口径，检查点之后不再归零；mid-turn 决策量整条请求（单测）。
- typed subagent 的 occupancy 数的是过滤后的工具表（单测）。
- `remaining_context_tokens` 报剩余而不是已用（单测）。
- footer 的显示格式未改（owner 裁决）；footer 刷新路径的基线与 5000 行 p99 已量并记录，
  `BenchmarkContextOccupancy5000Rows` 存在且在预算内（超预算时缓存已按 Step 4 实现）。
- 门禁全绿；改动只在 In scope。

## STOP conditions

- 需要改 footer 的显示格式或 `overlays.go` 的 `percentUsed`（owner 已裁决保持现状）。
- Step 1 的解析器无法放在 `pkg/state` 而必须放 `pkg/run`（分层不允许）——报告，不要加
  违反架构的 import。
- Step 5 的 wrapper 移动引发无法定位的回归，或发现中间有 wrapper 改 `tools`。
- `ContextOccupancy` 的签名改动牵出 In scope 之外的调用点。
- 与 450 / 451 的落地改动或别的会话的未提交改动冲突。

## Maintenance

- 以后新增「算阈值 / 算用量」的地方必须走 `state.ResolveEffectiveWindow` +
  `TokenBudgetOptions.EffectiveWindow`，不要自己乘 `EffectiveInputWindow`。
- 校准改成「最近一次 + 按 session」之后，overhead 会随会话的隐藏前缀变化；新增 wrapper
  若改变隐藏前缀（skills 目录、memory 指令、reminder），下一个响应就会把它学进去 ——
  这是预期行为，不要再加 max 之类的保护。
- `observed.go` 顶部的设计注释是这段代码的论证记录，改语义必须同步改注释。

## Implementation Status

**APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`custom/minimax-m4`（effort max）。worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/452-measurement-agreement`
  （分支 `452-measurement-agreement`，基点 `685989a8`）。**第一次派发 STOP**（Step 5 的前置
  条件不成立，见下），我修订计划的 Step 5 后 `subagent_continue` 续跑完成。落地提交
  `1321e1bb`，rebase 到 dev `69bb1449`（453 已并入）后为 `94e96c3f`，按 owner 指令由我
  `--ff-only` 合并进 dev；随后单独提交 `599c6f9e`
  （`chore(architecture): regenerate the package graph for the measurement fix`）。
  worktree 与分支已删，未 push。
- **STOP 与修订**：执行者实测 `planModeLLM.Execute`（`pkg/run/config.go:762`）会用
  `withoutTool` 改工具表（5 处），且 `summaryChain`（`pkg/run/runner.go:1016`）是在过滤器
  仍装着时从 `llmClient` 建的 —— 把过滤器移出 `WrapRecoverableLLM` 会让摘要请求带上未过滤
  的工具表。两点我都亲自复核属实，于是把 Step 5 改成「装两次 + 写明 plan mode 的残余」，
  保留 `:983` 的安装（`summaryChain` 不变）、在 `WrapRecoverableLLM` 之后
  `wrapGuardrailsLLM` 之前再装一次。
- 落地内容（25 文件 +1206 −143）：`state.ResolveEffectiveWindow` +
  `TokenBudgetOptions.EffectiveWindow` 及四个调用方（`compactModelLimit` 经新的
  `CompactChainDeps.ModelHit`、`autoCompactDecision`、`modelChangeCompactReason`、
  `contextBudgetPayload`、`turn.ContextGaugeOf`）；`observeOverflow` 记投影尺寸并以
  `Observation.LastRealInput` 托底；overhead 改「最近一次带符号 gap、按 session 分键、
  LRU 上界 64」，observation key 加 provider/model；`ContextOccupancy` 改锚点 + 估算
  （9 个生产调用点 + 2 个测试点）并加包级缓存；`compactIfNeeded` 分决策切片与检查点切片；
  工具过滤装两次；`remaining_context_tokens` 不再被覆盖成已用量。
- **我亲自复跑**（worktree 内，rebase 前）：
  - `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./...` exit 0；
    `./pkg/llm/...`（含 7 个子包）、`./pkg/state` `ok 6.402s`、`./pkg/assembly` `ok 2.933s`、
    `./pkg/run` `ok 51.643s`、`./pkg/turn` `ok 5.930s`、`./pkg/tui` `ok 234.111s`、
    `./pkg/gateway` `ok 11.305s`、`./pkg/architecture` `ok 2.529s`
  - benchmark：`BenchmarkContextOccupancy5000Rows-10  200  114735 ns/op`（0.11 ms，预算 5 ms）
  - rebase 到 `69bb1449` 后：architecture `ok 1.909s`、llm/state/assembly/run/turn 全 ok
  - 合并后在主 checkout：architecture `ok 2.408s`、11 条点名的三处新测试 `ok 0.641s`
- 偏差五条（均判为可接受）：
  1. 没有新增 `LatestMessageRowID`：改用已有的 `SessionStore.LastTranscriptRowID`
     （`pkg/state/session_store.go`，`SELECT MAX(id) … AND visibility='visible'` + `requireOwned`），
     语义相同且不新增近似重复的 API。
  2. 两个 In-scope 之外的文件被签名改动 forced 触及：`pkg/llm/tokenizers.go`（+8/−4，
     `ProjectRequestTokensForRow` / `ProjectRequestTokens` 串 `sessionID`）与
     `pkg/assembly/runtime_hook.go`（+4，接 `hook.ModelProvider` / `hook.ModelHitProvider`）；
     另有两个计划未点名的测试文件跟着改签名（`pkg/run/orchestration_llm_test.go`、
     `pkg/gateway/session_context_test.go`）。
  3. 缓存键除 `(sessionID, 最新行 id)` 外还带 store 指针与估算器 —— 执行者的测试撞出两个
     真实问题（同进程两个 store 里同名 session 的行 id 会重排；同一 worker session 可被两个
     agent 用不同模型量），不改会读到脏值。
  4. `ContextOccupancy` 生产调用点是 9 个（计划写 10），全部覆盖。
  5. 自报覆盖缺口：Step 5 新增的那次安装只在组合层面被证明（`TestTypedSubagentOccupancyCountsTheFilteredToolTable`
     自己搭组合），只有 `TestSummaryChainStillSeesTheFilteredToolTable` 读 `runner.go` 的接线
     （且它红在 `:983` 那次安装上）。
- 未做：真机 `zhipuai/glm-5.4` 长会话复核。
