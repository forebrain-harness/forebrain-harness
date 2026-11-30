# 403 — context_budget 与 footer 的百分比不同源（100% vs 85%）

- **Status**: DONE（2026-11-30 实施 + tech lead APPROVE；worktree `.worktrees/context-budget-gauge-source` 提交 `30f4af29` 待 owner 合并）
- **Priority / Effort / Risk**: P1 / S / HIGH（改的是全仓「上下文占用」读数的锚点语义，会连带移动回合前自动压缩的度量）
- **Planned at**: 工作区基线 `dev` **`d5abec7f`**（立项时 `05463324`；并行会话合并 400/402 到 `f7708889`、404 到 `25bfa0fb`、计划索引到 `d5abec7f`。三个锚点文件 + 两个 harness 脚本在 `f7708889..d5abec7f` 间 `git diff --stat` 为空，内容未变）；主树脏文件 `plans/400-…`、`plans/402-…`、`plans/404-…`、`plans/README.md` 为并行/他人产物，与本计划无关
- **Planned by**: `plan-gated-bugfix`（owner 报障：TUI 子代理视图里工具卡 `percent_left_before_auto_compact: 100` / `auto_compact_at_tokens: 900000`，同屏 footer 显示 `85%/1M`）
- **owner 裁决**：2026-11-28「预存问题必须本期一并修复，不立计划，直接修复」→ compat 非流式 `OnUsageSnapshot`/`OnUsage` 漏 cache 桶（§3.2）**本期一并修**（2026-11-30 本计划审批时确认）。
- **实施纪律**：批准前零源码改动；改动留工作区不 commit；不用 worktree。

---

## 1. 为什么做（Why this matters）

`context_budget` 是模型判断「还能干多少活」的唯一入口（`pkg/tool/context_budget.go:17` 的 description 明确要求「Never estimate context fullness from how long the conversation feels; query this tool for the actual numbers」）。它现在对一个已用掉 13.2 万 token 的会话回答「100% 剩余」，而同一屏 footer 回答 85%。模型据此会误判预算充足，直接跳过压缩/收尾。

同一根因还让 `/context`、`/status`、web `/context`、重开会话的 footer、每回合末的 `PublishContextBudget`、子代理执行末的 `publishSubagentContextBudget`、assembly 的上下文压力告警（`pkg/assembly/hook.go:131-141` 的 `ConversationTokens`）、以及**回合前自动压缩**与压缩卡数字全部读到一个不存在的测量值（0）或一个很久以前的锚点。

---

## 2. 根因（证据链，逐环可证伪）

### 2.1 两个数字各自的来源

| 数字 | 生产路径 | 代码 |
| :-- | :-- | :-- |
| 工具卡 `percent_left_before_auto_compact` | `rt.ContextGauge` → `CallingAgentContextBudget` → **读会话库** `ContextOccupancy` → `TokenCountFromLastAPIResponse` → `usageFromMessage` | `pkg/run/runner.go:1285-1288`、`pkg/run/config.go:2862-2877`、`pkg/run/config.go:2823-2832`、`pkg/state/usage.go:228-236`、`pkg/state/usage.go:310-331` |
| footer `85%/1M` | 每响应绝对用量 `OnUsageSnapshot` → `ContextBudget(…, in+out)` → `token_budget_updated` 事件 → `composerTokenStatsFromBudget` → `formatComposerTokenStats`（`"%d%%/%s"`） | `pkg/run/subagent.go:1497-1510`（子代理）、`pkg/tui/chat_turn.go:568-585`（主代理）、`pkg/tui/reducer.go:235-241`、`pkg/tui/render.go:4486-4502` |

两条路共用 `contextBudgetPayload`（`pkg/run/config.go:2882-2899`）与 `CalculateTokenBudgetWithOptions`（`pkg/state/usage.go:276-308`，`percent = round((threshold-usage)/threshold*100)`），窗口、阈值、公式完全一致——**不一致的只有分子 `usage`**。

### 2.2 分子为什么常常是 0：`usageFromMessage` 只认 assistant 行

```go
// pkg/state/usage.go:310
func usageFromMessage(msg Message) (TokenUsage, bool) {
	if !strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") {   // ← 罪魁
		return TokenUsage{}, false
	}
	...
	if strings.TrimSpace(msg.RunID) == "" {   // 迁移行仍应排除
		return TokenUsage{}, false
	}
```

而真实落库形状是 **usage 写在响应的新行上，通常是 tool 行**：

1. `usage_json` 由 `AppendMessageSequenceForRun(..., usageJSON)` 打到**本次 append 新写的每一行**（`pkg/state/message_sync.go:140-173`，`UsageJSON: strings.TrimSpace(usageJSON)`），与角色无关。
2. 流式响应的 assistant 行在**文本块/工具调用开始时**就以 `nil` usage 落库（`pkg/run/orchestration_llm.go:596-601` 的 `beforeStart` flush；另 `:220`、`:366`、`:460`、`:719`、`:765` 同样传 `nil`）。响应结束才知道用量。
3. 带 `latestUsage` 的那次 flush 因此通常只追加**工具结果行**（`pkg/run/orchestration_llm.go:878` 取用量、`:1046` 工具批次结束后 flush），usage 落到 tool 行。落在 **user 行**也真实存在（投递的 steer/输入行，现场 DB 行 638839：`role=user` 带 `usage_json`），所以锚点必须与 role 解耦——这正是修复方向。

于是 `TokenCountFromLastAPIResponse` 在最近 400 行里找 `role='assistant' AND usage_json<>'' AND run_id<>''`：正常会话里**没有这样一行**（或只剩很久以前的一行）→ 0 → `100%`；或一个远古大值 → 百分比乱跳。

### 2.3 现场证据（owner 本机真实库，`-readonly` 只读查询）

库：`~/.forebrain/state/forebrain.state.sqlite`。

1. 报障那次调用就是这一行（会话 `main:cli-71154c7f-…:7ba3d60f-…:97952e35-…`，标题「二轮冷读 plan 402 v2」）：

   ```
   id     role  content                                                usage_json
   638497 tool  （上一个工具结果，4878 字节）                          {input 1834, output 1143, cache_read 131840}
   638498 tool  {"percent_left_before_auto_compact":100,
                 "auto_compact_at_tokens":900000}                      {同 638497 一模一样}
   ```

   该批用量 = 1834+1143+131840 = **134,817**；阈值 900,000（1M × 90%，与工具卡的 `900000`、footer 的 `1M` 同源）。
   `round((900000-134817)/900000*100) = round(85.02) = 85` —— **正是 footer 的 85%**。

   （调用发生时库里最新的实测锚点是上一批 638494 = 5640+973+126208 = 132,821 → 85.2%，同样四舍五入到 85；两个数都指向「有测量 vs 读到 0」的差别。）

2. 同会话按 role 统计：`assistant|14 行，usage 非空 1 行（id 638503，晚于 638498）`；`tool|34 行，usage 非空 34 行`；`message_id` 全为空。即调用发生时**没有任何 assistant 锚点** → usage=0 → 100%。

3. 反证（同路径偶然正确）：会话 `…:df3c4d9a-…` id 630182 返回 `26`，该行用量 21327+38+643456 = 664,821 → `26.1%`。它之所以对，是因为那会话里恰有 assistant 行带 usage（12/699）。这排除了「百分比公式错」「窗口取错」「读到别的 agent 的 gauge」三种竞争解释。

4. 形状普遍性（2026-11-30 17:1x 现场查询，主会话仍在增长，故为快照）：`assistant 312 行 / 带 usage 5 行`、`tool 360 行 / 355 行`、`user 17 行 / 5 行`。那 5 行 assistant 来自非累积 session 的 `AppendStructuredMessageForRun` 分支（`pkg/turn/session.go:418-433`）。**结论：assistant 行基本从不携 usage**。

### 2.4 残余边界（不改，但必须说清）

工具在本响应**流式过程中**就已启动（`OnToolCallReady` → `streamingToolExecutor.add`，`pkg/run/orchestration_llm.go:565-614`），而该响应的用量要等内层 `Execute` 返回后才拿到（`:878`）。所以**任何实现**（读库，或在 ctx 上挂活读数）在「本响应内」都只能给出**上一次已完成响应**的实测。本次修复把工具读数对齐到「最新已落库的实测响应」，与 footer 的差 = 至多一个响应；本响应尚未测到（run 的首个响应）时仍报 100%——这是「真的没测过」，作为**显式接受边界**记录在 §9 与验收 S3。

工具 description 里「this request's」的措辞因此不成立，本次一并对齐成「the most recent completed request's」（模型可见文案，仓库无 golden 断言）。

### 2.5 排除的竞争解释

| 竞争解释 | 证据 |
| :-- | :-- |
| footer 显示的是另一个 agent 的 gauge | 子代理视图 footer 读 `composerTokens.get(view)`（`pkg/tui/reducer.go:4528-4535`），view 无数据时是空串而不是别人的数 |
| 百分比公式或分母不同 | 两边同一 `contextBudgetPayload`/`CalculateTokenBudgetWithOptions` |
| 工具读错会话（读了主会话） | 子代理工具 ctx 绑定 worker 会话（`pkg/run/subagent.go:1688`），工具输出行也落在 worker 会话（2.3-1） |
| 模型/目录行不同导致窗口不同 | 同一 `qwen4-max-preview`，窗口 1M、阈值 900k，两侧一致 |

---

## 3. 修复设计（两个单点，两处各自同源）

### 3.1 主体（根因，一个文件）：`pkg/state/usage.go`

`usageFromMessage` 去掉 assistant role 闸门：

- 锚点的语义 ＝「这一行的 `usage_json` 是写它那一刻最近一次响应测到的**完整 prompt＋output**」，与行角色无关；`RunID` 非空守卫保留（迁移行仍排除，`pkg/state/usage.go:319-321`）。
- `TokenCountFromLastAPIResponse` 于是返回**最新已落库的实测**（= footer 的分子）。
- `TokenCountWithEstimationFor` 于是锚在最新实测、只估算其后的行。

**刻意不做锚点回退**：生产行 `message_id` 恒空（`appendMessage` 不填 MessageID，`message_sync.go:154-170`；现场 DB 已验证），`usage.go:252-266` 的同 `message_id` 回退在生产形状上是死代码。去闸门后锚点通常是**该批最后一条 tool 行**，其后为空 → 占用 = 该响应的 实测 prompt+output，**不含该批工具结果**（下一请求会带上它们）。这是「少算一个响应的尾巴」的有界误差（通常几百~几千 token，阈值 90 万时无感），换来语义单一；写回退等于把当前实现的偏差钉成契约，故不写。

**为什么不在 `Execute` 里挂活读数（曾考虑的方案 B，已否决）**：流式工具在用量到达前启动（§2.4），活读数只能给上一次响应——与修复后从库里读到的是**同一个数**；代价是新机制 + `pkg/run` 新增生产文件（当前 33，`maxProductionFilesPerPackage = 34`，`pkg/architecture/cache_test.go:1462-1490`）。收益为 0。

**为什么不把 usage 补写到 assistant 行**：要改 `AppendMessageSequenceForRun` 的 completion 分支（`pkg/state/message_sync.go:57-80`）去覆盖历史行，取消/重发/部分写入会让用量盖到别的响应行上，且同样无法让本响应内的工具看到它。归一到读侧是更小的面。

### 3.2 同源残余（owner 已裁决本期修）：`pkg/llm/openai/compat_llm.go`

非流式收尾把用量喂给 sink 时只传了 input 桶：

```go
// pkg/llm/openai/compat_llm.go:1387-1396（现状）
if sink.OnUsage != nil {
    billed := result.Billed()
    sink.OnUsage(billed.InputTokens, billed.OutputTokens)
}
if sink.OnUsageSnapshot != nil {
    sink.OnUsageSnapshot(result.Usage.InputTokens, result.Usage.OutputTokens)
}
```

而 `openAIUsage`（`pkg/llm/openai/responses_llm.go:346-364`）把 cached 从 `InputTokens` 减出去放进 `CacheReadInputTokens`，anthropic 适配器（`pkg/llm/anthropic/agent_llm.go:597-605`）则是 `totalInput = InputTokens + CacheCreationInputTokens + CacheReadInputTokens` 后再喂两个回调，并在 `:391-392` 注释里点明「只传 input_tokens 会让重缓存 prompt 看着几乎空」。compat 走「流式失败→非流式重发」（`pkg/llm/stream_retry.go:222-232` 的 `WithNonStreamingRequest`）时，footer 因此少算 cache_read → **两个数字又会不一致（方向相反）**。

修法：两条回调都改成三桶相加（与 anthropic 同一口径）：

```go
totalIn := result.Usage.InputTokens + result.Usage.CacheCreationInputTokens + result.Usage.CacheReadInputTokens
sink.OnUsage(billed.InputTokens+billed.CacheCreationInputTokens+billed.CacheReadInputTokens, billed.OutputTokens)
sink.OnUsageSnapshot(totalIn, result.Usage.OutputTokens)
```

刻意后果：compat 非流式路径的 in/out 计数会变大。该数字**没有任何界面绘制或汇总它**：唯一消费者是 TUI 的每回合 tracker（`pkg/tui/notify.go:978-981`、`pkg/tui/commands.go:1561-1566` → `TokenUsageDeltaMsg`），而那份 in/out 已明确「tracked but no longer painted」（`pkg/tui/run.go:5143-5148`）。

### 3.3 顺带修掉的验收工具死开关（owner 2026-11-30 裁决本期修）

`.claude/skills/run-forebrain/driver.sh:102-106` 与 `scripts/acceptance/live_subagent.sh:98-100` 的 `COMPACT_LIMIT` 写的是 `compact.model_auto_compact_token_limit`——该键已在 `pkg/state/schema_migrations.go:1256` 退休（`retireFieldsV28`），而 `CompactSection` 只有 `prompt` 与 `auto_compact_percent`（`pkg/config/config.go:60-70`，值域 50–90、默认 90：`pkg/config/config.go:55-58`）。所以那个开关静默无效，而 `.claude/skills/run-forebrain/SKILL.md:82`、`:95` 还把它当有效用（`:82` 那句「a threshold placed between the two (COMPACT_LIMIT) is not crossed」就是被这条死开关喂出来的结论）。

修法：新增受支持的 **`COMPACT_PERCENT`**（写 `compact:\n  auto_compact_percent: <50..90>`），**删掉**两处写退休键的分支，同步 SKILL.md 两处提及与 `scripts/acceptance/live_subagent.sh:31`、`:190` 的用法说明。**不**把 `COMPACT_LIMIT` 原地改语义——一个 token 数被当成百分比会让 `clampPercent`（`pkg/config/load.go:677-683`，`min(max(p,50),90)`）把它抬到 90%，那是新坑。

### 行为变化矩阵

| 场景 | 现状 | 修复后 | 备注 |
| :-- | :-- | :-- | :-- |
| 工具在某个响应的工具批次里调用 | 0 → `100%`，或远古锚点 → 乱跳 | 最新已落库实测（报障场景 = 85%，与 footer 同数） | 3.1 |
| 工具在「上一个响应已落库」之后调用 | 同上 | 上一响应的实测 | 差 ≤ 一个响应（§2.4） |
| run 的首个响应内调用工具 | 100% | 100% | 真的没测过；显式接受边界 |
| `/context`、`/status`、web `/context`、重开会话 footer、回合末 `PublishContextBudget`、子代理执行末发布、`ConversationTokens` | 0/远古，且 `usage<=0` 时**根本不发布**事件 | 最新实测，事件恢复发布 | 同一函数，一处生效 |
| 回合前压缩判定（`pkg/assembly/service.go:250-267`、`:645-660`） | 无锚点 → 退化为「整条会话 messages 的本地估算」（`pkg/state/usage.go:269`），**不含 system prompt / 工具 schema / 缓存读** | 实测的完整 prompt + 其后的尾巴估算，通常**更大** → 压缩**更早**触发 | 方向必须由 T2 实测记录（§5 Step 3） |
| 回合内 checkpoint（mid-turn） | 内存 messages 走 `llm.ProjectRequestTokensForRow`（`pkg/run/compaction.go:121,136,152`），**不读库** | 不变 | 两个 checkpoint 的基准差会缩小 |
| compat 非流式重发路径的 footer 百分比 | 少算 cache_read（偏乐观） | 与工具/落库一致 | 3.2 |
| 迁移进来的行（`run_id IS NULL`） | 忽略 | 忽略 | 不变 |
| 全新会话、一个响应都没有 | 100% | 不变 | 真的没测过 |

---

## 4. Scope

**In scope（只这些）**

1. `pkg/state/usage.go` — `usageFromMessage` 去 role 闸门 + 注释写清锚点语义与尾巴边界。
2. `pkg/state/usage_test.go` — T1、T4。
3. `pkg/assembly/service_test.go` — T2（回合前压缩按实测决策）。
4. `pkg/run/config_test.go` — T3（`CallingAgentContextBudget` 在引擎真实写形状下给出 134817/85%）。
5. `pkg/tool/context_budget.go` — description 一句措辞对齐（「this request's」→「the most recent completed request's」），无行为变化。
6. `pkg/llm/openai/compat_llm.go` — 3.2 的两条回调（三桶相加）。
7. `pkg/llm/openai/compat_llm_test.go` — T6（非流式路径两个回调都含 cache；照 `TestNonStreamingLengthContinueReportsTheBillToTheCounters`（`pkg/llm/openai/compat_llm_test.go:1234`）的形状，给它加 `prompt_tokens_details.cached_tokens`）。
8. `.claude/skills/run-forebrain/fake_provider.py` — **验收工具**：`tool` 模式的脚本响应可带用量（`FAKE_TOOL_USAGE=<prompt>[:<completion>]`，默认不设 = 行为与今天逐字节相同）。
9. `.claude/skills/run-forebrain/driver.sh` — 死开关改受支持的 `COMPACT_PERCENT`（§3.3）。
10. `scripts/acceptance/live_subagent.sh` — 同上（同一死键，另加 `:31`、`:190` 的用法说明）。
11. `.claude/skills/run-forebrain/SKILL.md` — 同步 `:82`、`:95` 两处对 `COMPACT_LIMIT` 的描述（改成 `COMPACT_PERCENT`）。
12. `plans/403-…`（本文件）+ `plans/README.md` 顶部一行索引（已与 forebrain-harness-97 / -60 peer 协商：只改我自己那行）。

**Out of scope（明确不碰）**

- `pkg/tui/**`、`pkg/gateway/**`、`pkg/turn/**`：显示端与 `/context` 报告文本；它们读同一个 payload。
- `pkg/run/**` 的**全部**生产文件（403 早先考虑过的「`Execute` 挂活读数」已否决，故 `orchestration_llm.go`/`transcript_progress.go`/`streaming_tools.go` 都不动；它们已在并行会话 402 合并的 `f7708889` 里落 dev）。
- `pkg/state/message_sync.go`（写入端）、`pkg/tool/context_budget.go` 的输出契约（仍只有两个字段）。
- 其它适配器的用量口径（anthropic/google/responses 已是三桶相加）；`OnUsage` 的 billing 语义除 3.2 外不动。

---

## 5. 步骤（每步带验证与预期）

### Step 0 — 基线与红态（改代码之前）

```bash
git rev-parse HEAD                       # d5abec7f（若再次前进：重跑下面两条 sed 即可，验收以内容为准）
git diff --stat d5abec7f -- pkg/state/usage.go pkg/llm/openai/compat_llm.go pkg/tool/context_budget.go
git status --porcelain                   # plans/400、plans/402、plans/404、plans/README.md（他人产物）
sed -n '310,331p' pkg/state/usage.go     # 必须与 §2.2 摘录逐字一致
sed -n '245,270p' pkg/state/usage.go     # TokenCountWithEstimationFor（含 :269 的全量估算回落）
sed -n '1385,1398p' pkg/llm/openai/compat_llm.go   # §3.2 现状
sed -n '100,108p' .claude/skills/run-forebrain/driver.sh   # §3.3 的死开关
```

**STOP**：实际内容与摘录不符（并行会话改到同一文件）→ 停，重新锚定；行号漂移不算 STOP，内容不符才算。

写 T1–T4、T6 后先跑，**必须全红**：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestOccupancyAnchorsOnTheNewestMeasuredRow|TestOccupancyAfterAToolBatchEndsTheTurn' -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run TestPreTurnCompactionCountsTheMeasuredPrompt -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run TestCallingAgentContextBudgetReadsTheStoredShape -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -run TestNonStreamingUsageSnapshotCountsTheCacheBuckets -count=1
```

预期：`got 0 want 134817`、`Should=false want true`、`PercentLeft=100 want 85`、`snapshot in=… want <input+cached>`。

### Step 1 — 改 `usageFromMessage`（3.1）

删 role 闸门，注释改成锚点语义（并写明「锚点之后的行才是尾巴估算；该批工具结果因此不计入」）。重跑 Step 0 前三条 → **全绿**。

### Step 2 — description 措辞对齐

`pkg/tool/context_budget.go:17`：「Reports how much of this request's auto-compaction budget is left」→「Reports how much of the auto-compaction budget was left at the most recent completed request」。跑 `go test -tags fts5 ./pkg/tool` 全绿。

### Step 3 — 实测压缩方向（结论必须来自测量）

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/assembly -run 'TestPreTurnCompaction' -v -count=1
```

记录两个量级（修复前 = 全量 messages 本地估算；修复后 = 实测 134,817）与 `Should` 翻转窗口，**把这两个数字写进 §10**。方向判据：小会话的本地估算不含 system prompt/工具 schema，修复后通常更大 → 压缩更早；若实测反而是「更晚」且解释不通 → STOP 4。把合成会话的比例（评审用探针得 896 → 165800，纯人工比例）与真机会话的量级分开记录，不得把合成比值当结论。

### Step 4 — 改 compat 非流式回调（3.2）

按 §3.2 改两条回调（三桶相加），跑 T6 与整包：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/llm/openai -count=1
```
预期 ok；`TestNonStreamingLengthContinueReportsTheBillToTheCounters`（`pkg/llm/openai/compat_llm_test.go:1234`，其 usage 无 `cached_tokens`）保持全绿。

### Step 4b — 修验收 harness 死开关（3.3）

`driver.sh` 与 `scripts/acceptance/live_subagent.sh`：把 `COMPACT_LIMIT` 分支换成

```bash
  # COMPACT_PERCENT raises the pressure on the auto-compaction threshold (the
  # share of the window the supported config accepts, 50-90): the way to watch a
  # pre-turn or mid-turn compaction without a huge prompt.
  if [ -n "${COMPACT_PERCENT:-}" ]; then
    printf 'compact:\n  auto_compact_percent: %s\n' "$COMPACT_PERCENT" >> "$HOME_DIR/forebrain.yaml"
  fi
```

同步 `SKILL.md:82`、`:95` 的措辞与示例（`:95` 的 `COMPACT_LIMIT=300` → `COMPACT_PERCENT=50`；`:82` 那句改成「阈值由 `COMPACT_PERCENT` 或实测用量越过」）。验证：

```bash
grep -rn "model_auto_compact_token_limit" .claude/skills/run-forebrain scripts/acceptance   # 零命中
bash -n .claude/skills/run-forebrain/driver.sh && bash -n scripts/acceptance/live_subagent.sh
```

真机自检（Step 6 的 S4b 一并做）：`COMPACT_PERCENT=50` + `FAKE_LC_PROMPT_1/2=600000` → 第二回合出现压缩卡；同一用量 `COMPACT_PERCENT=90` → 无压缩卡。

### Step 5 — 定点与包级回归

```bash
CGO_ENABLED=1 go build -tags fts5 ./...
CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/assembly ./pkg/run ./pkg/tool ./pkg/llm/openai -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/process ./pkg/architecture -count=1
gofmt -l cmd pkg third_party plugins      # 空
CGO_ENABLED=1 go vet -tags fts5 ./...     # 0
```

预期与已知预存红：

- `pkg/architecture` **必跑**，且在 `d5abec7f` 基线就有 **4 条**失败（`TestTestFilesCorrespondToProductionFiles` 的 4 个无配对测试文件：gateway `login_lock_test.go`/`serve_core_test.go`、lsp `jsonrpc_limit_test.go`、tui `deliverables_outcome_test.go`；另有 `TestPackagesStayUnderThirtyProductionFiles`（gateway 36 文件 / cap 34）、`TestPackageShape`（pkg 36 包 / cap 35）、`TestEveryPackageHasDocGo`（appserver 缺 doc.go））。**不许**新增任何一条。
- `pkg/process` 有既有 flake：`TestRunExecutorFailsBeforeTheModelWhenARequiredServerDidNotStart` 在负载下偶发（基线同样偶发）。失败时先孤立重跑，仍红才算回归。

### Step 6 — 真机 A/B（tmux，隔离 home）

6.1 `fake_provider.py` 的 `serve_tool_script` 在 `FAKE_TOOL_USAGE` 存在时把用量写进该响应的 `final` 事件（`final["usage"] = {"prompt_tokens": P, "completion_tokens": C, "total_tokens": P+C}`），模式说明补一句；默认不设 → 逐字节同今天。

6.2 两条臂各自的 work 目录（`driver.sh` 的 `BIN="$WORK/forebrain"`、`driver.sh:17`，**没有**二进制路径覆盖，所以必须构建到该 work 目录里的 `forebrain`，否则跑的还是旧/新二臂里的同一个）：

```bash
export FOREBRAIN_RUN_WORK=$TMPDIR/fb403-after
D=.claude/skills/run-forebrain/driver.sh
$D build                                  # 工作区（修复后）构建 + dict/models.json

export FOREBRAIN_RUN_WORK=$TMPDIR/fb403-before
$D build                                  # 先按工作区构建，再用 overlay 换回基线三文件
mkdir -p $TMPDIR/fb403-overlay
for f in pkg/state/usage.go pkg/tool/context_budget.go pkg/llm/openai/compat_llm.go; do
  git show d5abec7f:$f > "$TMPDIR/fb403-overlay/$(echo $f | tr / _)"
done
python3 - "$PWD" "$TMPDIR/fb403-overlay" > $TMPDIR/fb403-overlay.json <<'PY'
import json, os, sys
repo, snap = sys.argv[1], sys.argv[2]
rel = ["pkg/state/usage.go", "pkg/tool/context_budget.go", "pkg/llm/openai/compat_llm.go"]
print(json.dumps({"Replace": {os.path.join(repo, r): os.path.join(snap, r.replace("/", "_")) for r in rel}}))
PY
CGO_ENABLED=1 go build -tags fts5 -overlay $TMPDIR/fb403-overlay.json \
  -o "$FOREBRAIN_RUN_WORK/forebrain" ./cmd/forebrain
"$REPO/scripts/install-assets.sh" "$FOREBRAIN_RUN_WORK"   # 与 cmd_build 一致：models.json 要在二进制旁边
```

（`REPO=$(git rev-parse --show-toplevel)`。）

两臂各自的 home 互不干扰（也算隔离验证）。

6.3 S1（报障形状，两臂各跑一次；**每一步都显式 export 臂**，别依赖上一步的 `FOREBRAIN_RUN_WORK`）：

```bash
D=.claude/skills/run-forebrain/driver.sh
export FOREBRAIN_RUN_WORK=$TMPDIR/fb403-before        # 先前臂，再换成 -after 同样跑一遍
FAKE_TOOL_USAGE=700000 $D reset
FAKE_TOOL_USAGE=700000 $D start tool '[
  {"name":"read_file","arguments":{"file_path":"README.md"}},
  {"name":"context_budget","arguments":{}}]'
$D submit 'read the readme, then check the budget'
$D wait 'Checked context budget' 40
$D screen
$D db "SELECT id, role, substr(usage_json,1,80), substr(content,1,80) FROM fb_messages WHERE role IN ('tool','assistant','user') ORDER BY id;"
```

期望（用公式算，不抄屏幕）：`round((900000-700000)/900000*100) = 22`。

| 臂 | 工具卡 | footer |
| :-- | :-- | :-- |
| 前（基线） | `100` | `22%` |
| 后（修复） | `22` | `22%` |

6.4 S2（`/context` 与 footer 同数）：在**后臂**同一会话里键入 `/context` + Enter，截图；断言 `/context` 报的百分比 == 同屏 footer 的 `%`（`$D screen | grep -E '[0-9]+%'`），且事件行 ≥ 1：

```bash
$D db "SELECT count(*) FROM fb_session_events WHERE event_type='token_budget_updated';"
```

（列名是 `event_type`，不是 `kind`——`pkg/state/session_events.go:46`。修复前 `usage<=0` 时该事件根本不发，计数为 0。）

6.5 S3（接受边界）：`$D reset && $D start tool '[{"name":"context_budget","arguments":{}}]'`（**不设** `FAKE_TOOL_USAGE`）→ 卡 `100`、footer 无百分比（无 gauge）。两臂相同，作为已接受边界记录。

6.6 S4（压缩后果，两臂各跑一次）：**必须用「最后一条带 usage 的行是 tool 行」的形状**，不能用无工具的 `lengthcontinue`——无工具回合的收尾 flush 会让 assistant 行拿到 usage（`pkg/run/orchestration_llm.go:1043` 的 `transcript.flush(…, append(session, *res.Message), …, latestUsage)`），前臂也会锚上，前臂不压缩就不成立。用 `tool` 模式的一发脚本 + 大用量：

```bash
export FOREBRAIN_RUN_WORK=$TMPDIR/fb403-after      # 先跑后臂，再整段换成 -before 跑前臂
FAKE_TOOL_USAGE=950000 $D reset
FAKE_TOOL_USAGE=950000 $D start tool '[{"name":"read_file","arguments":{"file_path":"README.md"}}]'
$D submit 'read the readme'
$D wait 'Worked for' 40 ; $D screen          # 等回合结束（read_file 卡标题不是 "Checked"）
$D db "SELECT id, role, substr(usage_json,1,60) FROM fb_messages ORDER BY id;"
```

`serve_tool_script` 对脚本耗尽后的文本响应写 `finish="stop"` 且**不带 usage**（`fake_provider.py:1338-1346`），所以落库形状是「user / assistant（无 usage）/ tool（950000）/ assistant（无 usage）」——正是报障形状。第一回合结束后再提交第二条消息，让回合前判定读到占用：

```bash
$D submit 'second'
$D wait 'Context compacted' 40 && echo COMPACTED-after    # 注意标题是 "Context compacted"（小写 c 的 "Compacting context" 不匹配）
```

判据：**后臂** `COMPACTED-after` 出现（实测 950k ≥ 默认阈值 900k）；**前臂**不出现（`usageFromMessage` 只认 assistant 行 → 0 → 本地估算只有几行，远低于阈值）。这把「回合前压缩由实测驱动」钉在真机上；若前臂也压缩了 → STOP 3（说明验收没打中形状）。

6.7 S4b（新开关自检，`COMPACT_PERCENT` 生效性，只在后臂）：改用无工具的 `lengthcontinue` + 受控用量，两跑对照：

```bash
FAKE_LC_PROMPT_1=600000 FAKE_LC_PROMPT_2=600000 $D reset
FAKE_LC_PROMPT_1=600000 FAKE_LC_PROMPT_2=600000 $D start lengthcontinue
$D submit 'first' ; $D wait 'Worked for' 40
$D submit 'second' ; $D wait 'Context compacted' 40 || echo NOCOMPACT-default90   # 600k < 900k → 不压缩
# 再跑一次，加 COMPACT_PERCENT=50（阈值 500k）→ 应压缩
FAKE_LC_PROMPT_1=600000 FAKE_LC_PROMPT_2=600000 COMPACT_PERCENT=50 $D reset
FAKE_LC_PROMPT_1=600000 FAKE_LC_PROMPT_2=600000 COMPACT_PERCENT=50 $D start lengthcontinue
$D submit 'first' ; $D wait 'Worked for' 40
$D submit 'second' ; $D wait 'Context compacted' 40 && echo COMPACTED-percent50
```

判据：默认跑 `NOCOMPACT-default90`、`COMPACT_PERCENT=50` 跑 `COMPACTED-percent50`。两相对照即证明新开关真的落到 `compact.auto_compact_percent`。

取证：逐屏 `tmux capture-pane` 存档、DB 查询输出，回填 §10。

### Step 7 — 收口

- 回填本计划 Status / §10；同步 `plans/README.md` 顶部行。
- 报告：根因链、改动清单与行数、红→绿证据、残余边界（§2.4、§3.1 尾巴边界）、已知预存红与 flake。
- 清理 tmux 会话、provider 进程、临时 overlay 文件；**不 commit**。

---

## 6. 测试清单

| 编号 | 位置 | 内容 | 红态（当前实现） |
| :-- | :-- | :-- | :-- |
| T1 | `pkg/state/usage_test.go` | `TestOccupancyAnchorsOnTheNewestMeasuredRow`：真实形状 `[user, assistant(无 usage), toolA(134817), toolB(134817)]` → `TokenCountFromLastAPIResponse == 134817`；再追加 `[assistant(无 usage, 长文本)]` → `TokenCountWithEstimation > 134817`；`RunID==""` 的同形状行仍返回 0；`role=user` 带 usage 的行同样可作锚点 | FAIL（0） |
| T2 | `pkg/assembly/service_test.go` | `TestPreTurnCompactionCountsTheMeasuredPrompt`：同一真实形状，窗口 200k（阈值 180k > 134,817）→ `Should=false`；窗口 100k（阈值 90k < 134,817）→ `Should=true`。当前实现走 messages 全量估算（个位数量级）→ 两档都 false | FAIL |
| T3 | `pkg/run/config_test.go` | `TestCallingAgentContextBudgetReadsTheStoredShape`：用 `AppendMessageSequenceForRun` 先写 assistant（无 usage），再带 usage 写 tool 行（**引擎真实形状**）→ `TokenUsage 134817 / PercentLeft 85 / ContextWindow 1000000`，且等于 `ContextBudget(r, sid, nil, 134817)`。**放在现有 `TestCallingAgentContextBudgetMatchesContextBudget` 旁边**：该文件尾部已被并行会话 402 追加了 11 个用例，别在文件尾盲插 | FAIL（0/100） |
| T4 | `pkg/state/usage_test.go` | `TestOccupancyAfterAToolBatchEndsTheTurn`：拒绝/取消收尾形状（最后是带 usage 的 tool 行，`orchestration_llm.go:1028` 的写法）→ 占用 = 该实测值，不是 0 | FAIL |
| T5 | 既有 | `pkg/run` 的 `TestCallingAgentContextBudgetMatchesContextBudget`、`pkg/tui` 的 `TestChatSessionSurfaceContextOccupancyReadsTheStoredUsage`、`pkg/state` 两条既有锚点测试仍绿。**说明**：它们是回归网，不是本修复的证明——全仓没有测试把 usage 挂在 tool 行上，这正是该 bug 活到现在的原因 | 绿→绿 |
| T6 | `pkg/llm/openai/compat_llm_test.go` | `TestNonStreamingUsageSnapshotCountsTheCacheBuckets`：非流式响应带 `prompt_tokens_details.cached_tokens` → `OnUsageSnapshot` / `OnUsage` 都收到 `input+cached` 总量（照 `TestNonStreamingLengthContinueReportsTheBillToTheCounters`（`:1234`）的 httptest 夹具） | FAIL（只传 input） |

---

## 7. Done criteria（机器可查）

1. `grep -c 'EqualFold(strings.TrimSpace(msg.Role), "assistant")' pkg/state/usage.go` → `0`。
2. `grep -n 'OnUsageSnapshot(result.Usage.InputTokens' pkg/llm/openai/compat_llm.go` → 零命中（三桶相加）。
3. `go test -tags fts5 ./pkg/state ./pkg/assembly ./pkg/run ./pkg/tool ./pkg/llm/openai -count=1` 全 ok，T1–T4/T6 在册且全绿。
4. 红态留档：`-overlay` 换回基线对应文件 → T1/T2/T3/T4 与 T6 全 FAIL（输出写进 §10）。
5. `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./...` 0；`./pkg/turn ./pkg/tui ./pkg/gateway ./pkg/process ./pkg/architecture` 只允许 §5-Step 5 列出的既有红（architecture 4 条、process 偶发 flake 需孤立重跑）。
6. `grep -rn "model_auto_compact_token_limit\|COMPACT_LIMIT" .claude/skills/run-forebrain scripts/acceptance` → 零命中；`bash -n` 两个脚本通过；`driver.sh`/`live_subagent.sh` 只在 `COMPACT_PERCENT` 非空时写 `compact:\n  auto_compact_percent:`。
7. 真机：S1 后臂工具卡百分比 == 同屏 footer（都 = 22）且前臂复现「卡 100 / footer 22」；S2 同数且 `SELECT count(*) FROM fb_session_events WHERE event_type='token_budget_updated'` ≥ 1；S3 两臂 100/无 gauge；S4 后臂出现 `Context compacted`、前臂不出现；S4b 默认 90% 不压缩、`COMPACT_PERCENT=50` 压缩。
8. `git status --porcelain` 的改动只落在 §4 In scope 的 12 项（他人产物不动）。

---

## 8. STOP conditions

1. §5-Step 0 的锚点内容与摘录不符，或 `pkg/state/usage.go` / `pkg/llm/openai/compat_llm.go` 被并行会话改到 → 停，重新锚定；不猜行号、不吞并别人的改动。
2. 修好后真机 S1 仍出现「卡 100 / footer 22」且**不能**由「该 run 还没有任何实测落库」解释 → 停，重查链（尤其工具 ctx 的 `AgentSessionIDFromContext` 是否真绑到该会话），不许改阈值/百分比公式绕开。
3. 前臂 S1 复现不出「卡 100 / footer 22」，或前臂 S4 也压缩了 → 停：验收没打中形状（多为脚本时序、用量没写进响应，或该形状的 assistant 行拿到了 usage），先修验收，不许把「后臂看起来对」当证据。
4. `pkg/assembly` 出现「压缩不再触发」，或实测方向与 §3 矩阵相反且解释不通 → 停，先量化再继续。
5. 任何一步想把显示端（`pkg/tui`、`pkg/gateway`、`pkg/turn`）或写入端（`pkg/state/message_sync.go`）一起改 → 停，报告并请 owner 裁决。
6. 同一验证连续两轮无收敛 → 停，缩范围并报告。

---

## 9. Maintenance notes

- **`usage_json` 的语义 ＝「写这一行时最近一次响应测到的完整 prompt＋output」**，不是「这一行自己的用量」。锚点因此与 role 无关（tool 行常见，user 行也真实存在）。任何「只在 assistant 行写/读 usage」的改动都会重新打断 §2 的链条。
- **生产写入顺序是契约**：assistant 行先以 nil usage 落库（`orchestration_llm.go` 的 beforeStart flush），响应用量随其后新写的行（多为工具结果行）落地（`:1046`）。改这个顺序会移动锚点位置，必须同时看 T1/T4。
- **锚点之后的尾巴才被估算**：该批工具结果不计入占用（§3.1 的有界误差）。要让它们计入需要「响应起点」标记（`message_id` 生产不写），那是另一件事，别在 `usageFromMessage` 里加猜边界的回退。
- **回合前压缩会更早触发**（从「messages 本地估算」变成「实测完整 prompt」），回合内 checkpoint 不受影响（内存投影）。`pkg/state/usage.go:20-29` 明确警告过压缩频次对缓存命中率的影响，所以这条改动上线后要盯压缩次数（T2 + 真机 S4）。
- **工具读数与 footer 的差 ≤ 一个响应**：流式工具在本响应用量到达前就启动（§2.4）。这是协议边界，不是 bug；不要用它去换「活读数」机制（会与库里的同一个数重复，§3.1 已否决）。
- **run 的首个响应内调用工具报 100%** 是显式接受的边界（S3）。要精确到当前响应，唯一正路是给工具一个「已知 prompt 规模」的入口（引擎在发请求前就能用 `llm.ProjectRequestTokensForRow` 算），而不是改百分比公式。
- **所有适配器喂 sink 的口径必须一致**：`OnUsageSnapshot` 的 in 是「完整 prompt」（input+cache_creation+cache_read），`OnUsage` 是「计费增量」。compat 非流式路径本次已对齐（§3.2）；新增适配器照 anthropic（`agent_llm.go:597-605`）的形状写。
- 验收开关 `FAKE_TOOL_USAGE`、`COMPACT_PERCENT` 都是**测试工具开关**（前者只影响 `fake_provider.py` 的脚本响应，后者只往隔离 home 的 yaml 写受支持的 `compact.auto_compact_percent`），默认关闭、不参与产品行为；不得扩成产品配置项。

---

## 10. 验收记录（2026-11-30 实施并复核）

实施者 alibaba/deepseek-v4.1-flash-1017，隔离 worktree `.worktrees/context-budget-gauge-source`／分支同名，单提交 `30f4af29`（12 文件 +291/−24）。以下数字全部由 tech lead 在自己的运行里复核，不采信执行器报告。

### 10.1 红态（基线 `d5abec7f` 的生产源码 + 新测试）

`-overlay` 把 `pkg/state/usage.go`、`pkg/llm/openai/compat_llm.go` 换回基线后：

- `TestOccupancyAnchorsOnTheNewestMeasuredRow` → `TokenCountFromLastAPIResponse = 0, want the measured 134817`
- `TestOccupancyAfterAToolBatchEndsTheTurn` → `occupancy after a tool batch = 0, want the measured 134817`
- `TestPreTurnCompactionCountsTheMeasuredPrompt` → `100k window: should=false usage=21; the measured 134817 crosses the 90k threshold`
- `TestCallingAgentContextBudgetReadsTheStoredShape` → `TokenUsage:0 PercentLeft:100 ContextWindow:1000000 … want 134817 … 85%`
- `TestNonStreamingUsageSnapshotCountsTheCacheBuckets` → `snapshot = [100 40], want [1000 40]`

### 10.2 绿态

同五条去掉 `-overlay` 全 PASS；`./pkg/state ./pkg/assembly ./pkg/run ./pkg/tool ./pkg/llm/openai` 全 ok（8.3s / 2.4s / 47.9s / 23.3s / 5.3s）；`./pkg/turn ./pkg/gateway ./pkg/process` ok（4.99s / 13.6s / 240.9s）；`go vet -tags fts5 ./...` exit 0；`gofmt -l cmd pkg third_party plugins` 空。

### 10.3 真机 A/B（tech lead 亲跑；`FOREBRAIN_RUN_WORK=$TMPDIR/fb403-{before,after}`）

S1 —— 同一脚本：`tool` 模式发 `read_file(file_path=README.md)` → `context_budget`，`FAKE_TOOL_USAGE=700000`：

| 臂 | 工具卡 | footer | `token_budget_updated` |
| :-- | :-- | :-- | :-- |
| 前（`-overlay` 换回基线三文件构建） | `Percent left before auto compact: 100` | `22%/1M` | 0 |
| 后（工作区构建） | `Percent left before auto compact: 22` | `22%/1M` | 1 |

后臂落库形状：`1 user / 2 user / 3 assistant / 4 tool{input 700000} / 5 assistant / 6 tool{input 700000} / 7 assistant` —— assistant 行无 usage、tool 行有，正是报障形状。

S2 —— 后臂同会话 `/context`：执行器报 `22% left 700k of 1M`，与 footer 一致；`SELECT count(*) … event_type='token_budget_updated'` = 1。

S3 —— 不设 `FAKE_TOOL_USAGE`：卡 `100`，footer `100%/1M`（不是「无 gauge」：用量 0 时 payload 仍报已知窗口。属计划措辞需订正，不是行为差异）。

S4b —— `COMPACT_PERCENT` 自检（tech lead 两跑）：`FAKE_LC_PROMPT_1/2=600000` + 默认 90% → 无 `Context compacted`；同用量加 `COMPACT_PERCENT=50` → `context_compacting` 1 次、`context_compacted` 1 次。新开关确实落到受支持的 `compact.auto_compact_percent`。

### 10.4 S4 为什么作废（执行器 STOP 3 的原因，已逐环复核）

`FAKE_TOOL_USAGE=950000` 会让**回合内** checkpoint 先压缩，两臂都压：`recoverableLLM.observeSuccess`（`pkg/run/llm_middleware.go:589-601`）把响应的真实 input（三桶相加）记成「provider 实测 − 本地估算 = overhead」（`llm.RecordSuccessForRow`），下一请求的 `requestOccupancy`（`pkg/run/compaction.go:151-153` → `llm.ProjectRequestTokensForRow` → `ProjectForRow`，`pkg/llm/observed.go:247-262`）即「估算 + 950000 级 overhead」→ 越过阈值。执行器实测两臂 `context_compacting tokens_before:950034` 都发生在第一回合内。

判决：**一旦某响应的实测 ≥ 阈值，回合内 checkpoint 必然先于回合前 checkpoint 触发**（它掌握同一份实测，还多一份本地估算），所以「用超大用量让前臂不压、后臂压」在真机上不可实现——这是我设计 S4 时的错误，与修复无关。该路径的证据改由三处承担：S1（工具卡 100 → 22）、S2（`/context` 读到实测 700k）、T2（回合前判定按 `134817` 决策，`Should` 翻转窗口 = 窗口 ≤ 149,796 从 false 变 true；修复前同一历史只读 `usage=21`）。

### 10.5 已知预存红（基线实测，非本改动）

`pkg/architecture` 在 `d5abec7f`（主树与本 worktree 同结果）有 **4 条**失败，而 §5-Step 5 只列了其中 1 条：

- `TestTestFilesCorrespondToProductionFiles`：4 个测试文件无配对生产文件（gateway `login_lock_test.go` / `serve_core_test.go`、lsp `jsonrpc_limit_test.go`、tui `deliverables_outcome_test.go`）。
- `TestPackagesStayUnderThirtyProductionFiles`：`pkg/gateway` 有 36 个生产文件（cap 34）。
- `TestPackageShape`：`pkg` 有 36 个包（cap 35）。
- `TestEveryPackageHasDocGo`：`pkg/appserver` 无 `doc.go`。

`git ls-tree d5abec7f` 复核：36 个 gateway 生产文件与 appserver 缺 doc.go 都在基线；本提交在 `pkg/` 下零新增文件。`pkg/process` 本轮一次通过（无 flake）。

---

## Implementation Status

- **Verdict**: **APPROVE**（tech lead 亲跑全部 done criteria，2026-11-30）
- **Worktree**: `.worktrees/context-budget-gauge-source`，分支 `context-budget-gauge-source`，单提交 `30f4af29`（base `d5abec7f`，12 文件 +291/−24，**未 push、未合并——合并由 owner 决定**）
- **Tasks**: Step 0–5 完成；Step 6.1–6.4 完成；Step 6.5 完成（措辞订正见 §10.3）；**Step 6.6（S4）作废**（计划设计在真机不可隔离，证据见 §10.4，等价证据由 S1/S2/T2 承担）；Step 6.7（S4b）完成（tech lead 跑，§10.3）；Step 7 的清理完成（tmux / provider / overlay scratch 已收），计划与 README 由 tech lead 维护。
- **改动清单**：`pkg/state/usage.go`（去 role 闸门 + 锚点注释）、`pkg/state/usage_test.go`（T1/T4）、`pkg/assembly/service_test.go`（T2）、`pkg/run/config_test.go`（T3）、`pkg/tool/context_budget.go`（description 一句）、`pkg/llm/openai/compat_llm.go`（两条回调三桶相加）、`pkg/llm/openai/compat_llm_test.go`（T6）、`.claude/skills/run-forebrain/fake_provider.py`（`FAKE_TOOL_USAGE`，默认关）、`.claude/skills/run-forebrain/driver.sh` 与 `scripts/acceptance/live_subagent.sh`（`COMPACT_LIMIT` → `COMPACT_PERCENT`）、`.claude/skills/run-forebrain/SKILL.md`（两处提及）。
- **Deviation（已接受）**: `scripts/acceptance/web_e2e.sh` 不在 §4 清单内——它两处 yaml heredoc 也写退休键 `compact.model_auto_compact_token_limit: 200000`（同样无效果），而 done criterion 6 要求 `scripts/acceptance` 全目录零命中，故删掉两处 `compact:` 块（−4 行）。同一死键、同一裁决，判为可接受。
- **未按原措辞执行的一处**: §7 criterion 4 的 `-overlay` 红态，执行器用「改动前的同五条失败」代替；tech lead 已用 `-overlay` 独立复跑确认（§10.1），criterion 实质满足。
- **Observed but out of scope**: §10.5 的另外 3 条 `pkg/architecture` 预存红（`pkg/gateway` 36 文件、`pkg` 36 包、`pkg/appserver` 缺 doc.go），基线即存在，未修、不在本计划范围。
- **Residual boundaries**（不变，见 §2.4/§9）：工具读数与 footer 的差 ≤ 一个响应；run 首个响应内调工具仍是 100%；openai-compat 非流式路径的 cache 桶已随 §3.2 对齐，流式路径本就一致。