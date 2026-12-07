# 450：自动压缩提前触发的根因修复 —— 压缩后不再把压缩前 session 写回 transcript

Status: TODO
Priority: P0（owner 2026-12-06 报的真机事故根因；owner 裁决「同类问题本期一并修」）
Depends on: **451 的 Step 0 必须先落地**（`"compaction"` 行的身份键与对齐规则，改动在
`pkg/state/message_sync.go`，提交归 451；450 本次提交只含 `pkg/run`）。先跑 451 Step 0 的
`TestCompactionRowAnchorsTheReconciler`，绿了再开始 450；451 的其余步骤在 450 之后。

## Why

owner 2026-12-06：footer 显示 `58%/1M` 时触发了自动压缩，压缩卡写 `1.2M → 47.5k`。
两个数字各自都没算错，量的是**两次不同的请求**：

- footer 的 58% = gauge 读**上一次已完成请求**的真实用量。事故会话
  `cli-33546976-3e29-4048-842b-6dcc65fe916f`（`zhipuai/glm-5.4`，窗口 1,000,000，
  `compact.auto_compact_percent = 90` → 阈值 900,000）最后一次真实用量是
  `input 3,030 + cache_read 372,928 + output 1,002 = 376,960`，
  `(900000 − 376960) / 900000 = 58.1%`。
- 压缩卡的 1.2M = mid-turn 检查点量**即将发出的下一次请求**。用仓库自己的估算器
  （`llm.EstimatorFor("zhipuai","glm-5.4")` → `glm-5` tokenizer）量压缩边界 707165
  之后的投影上下文：1297 条消息 = **1,157,425 token**；同一段历史上一次真实请求只有
  **375,958**。
- 差额来自边界行 707165（19:26:36）之后 14 秒一次性写入的 **1009 行**
  （455 assistant / 509 tool / 45 user，全部是边界之前已有行的重复）。同一段 assistant
  文本在 701717 / 704659 / 707167 / 710207 各出现一次 —— 每个压缩边界后一份。
  21:59:02 又写 1301 行。

只读复现：

```bash
DB="file:$HOME/.forebrain/state/forebrain.state.sqlite?mode=ro"
SID='cli-33546976-3e29-4048-842b-6dcc65fe916f'
sqlite3 -readonly "$DB" "SELECT id, role, datetime(created_at,'unixepoch','localtime'), substr(content,1,40)
  FROM fb_messages WHERE session_id='$SID' AND content LIKE '已确认：缺失 output 的回退值封顶到 context%' ORDER BY id;"
sqlite3 -readonly "$DB" "SELECT datetime(created_at,'unixepoch','localtime') t, count(*)
  FROM fb_messages WHERE session_id='$SID' AND id > 707165 GROUP BY t ORDER BY count(*) DESC LIMIT 3;"
```

## 根因链（全部已在本仓代码上核实）

1. mid-turn 压缩在 `pkg/run/llm_middleware.go` 的 `recoverableLLM.Execute` 里调
   `applyRunScopedCompact` 换掉请求历史，再 `recordCompactionAdoption(ctx, messages)`
   把替换写进 `compactionAdoptionSink`（`pkg/run/compaction.go`）。
2. 编排循环 `pkg/run/orchestration_llm.go` 的 `toolOrchestrationLLM.Execute` 要等这次
   模型调用**返回**才 `adoptionSink.take()` 采用。
3. 调用还在流式时，下面这些写入点把**尚未采用**的 `session` 写盘：
   - `beforeStart`（流式工具执行器的闭包）：`provSession := session + reminders + prov`
     → `partialCapture.Set(provSession)` + `transcript.flush(ctx, provSession, …)`。
   - `publishSteerOnCommit` 的 `delivery.OnCommit`：在 stream goroutine 上
     `transcript.flush(…, *session, …)`，此时循环正停在模型调用里。
   - 取消分支（`exec.dispatched() && (ctx.Err() != nil || Canceled || refused)`）：
     append `prov` + results 后 flush 并 return，**从不 take**。
   - 错误返回分支（`if err != nil { … return res, err }`）：既不 take 也不更新 capture。
     写这份 capture 的两个消费方（都已核实写的是 **capture**，不是 `Result.Session`）：
     `pkg/process/run_executor.go` 的 `persistPartialTurn` 写 `capture.Snapshot()`；
     `pkg/turn/session.go` 的 `PersistCancelledTurn` 写 `in.Captured`。
     （`pkg/turn/session.go` 的 `appendAssistantRows` 写的是 `in.Result.Session` ——
     那是 adoption 之后的列表，**不是**症状写者。）
   - 审批门快照 `pkg/run/streaming_tools.go` 的 `snapshot()` 读
     `forkRuntimeSnapshotFromContext(callCtx)`，也就是 `beforeStart` 的 `provSession`；
     surface 用 `AppendMessageSequenceForRun` 持久化它（`pkg/tui/chat_session.go`、
     `pkg/gateway/server.go`、`pkg/gateway/run_control.go`）。
4. `pkg/state/message_sync.go` 的 `AppendMessageSequenceForRun` → `planTranscriptAppend`
   假设「run 的列表是存储 transcript 的延伸」；压缩后存储侧是**检查点投影**
   （`pkg/state/session_store.go` 的 `listProjectedMessageRows`），尾部匹配落进检查点里的
   保留 user 消息，于是压缩前的整条尾巴被**再次追加到新边界之后**。边界行由
   `AppendCompactCheckpoint` 在流开始前单独提交，所以这些 flush 一定看得到新边界。
5. 投影上下文从此 = 检查点 + 压缩前历史 + 新行（约上一次真实请求的 3 倍）→
   mid-turn 检查点（量下一次请求）在 900k 触发，gauge（量上一次真实请求）仍是 58%；
   每次压缩再泄漏一次，之后每轮一上来就压缩。

### 同一处代码的附带缺陷

`pkg/run/llm_middleware.go` 的 `compactRunGuard`：`set` 记 `baseLen = len(compacted)`，
`get` 之后无条件 `combined = base + messages[baseLen:]`。调用方**没有采用**替换时
（错误返回分支、stop-hook 续跑、复用同一 run id 的 resume），这会把检查点头部重复拼进请求。

### 同类问题（owner 2026-12-06 裁决：本期一并修）

同一类（「持久化 / 重放 / 重发一份早于最新检查点的消息列表」）还有这些，全部已核实：

| # | 位置 | 机制 |
|---|---|---|
| A | `pkg/run/orchestration_llm.go` `consumeResumeSnapshot` | 审批门恢复时把 `tool.ToolApprovalResumeFromContext(ctx).Session`（持久化在 `fb_run_waits.session_snapshot_json`，`pkg/state/runrt.go`）**逐字重放**为模型上下文。快照若在 mid-turn 压缩之前拍下，就在检查点之后重放压缩前的行，且跨进程重启存活。 |
| B | `pkg/run/goal.go` `persistGoalRounds` | 每个 goal round 结束就把 `res.Session` 交给 `AppendMessageSequence`。**先核实**：`res.Session` 来自 `runner.Run` → 编排循环（已装 sink、已采用），若确认是 adoption 之后的列表则本条**删除**；只有当它能早于 adoption 时才按 Step 2 的同一原则处理。 |
| C | ~~fork continuation~~ | **已证伪，删除**：`AutoCompactSession` 在 `ts.history` 之前执行，`OnInitialMessages` 在 `RunFork` 里早于任何模型调用，两者之间落不下压缩。 |
| D | `pkg/run/orchestration_llm.go` stop-hook 续跑 | `applyStopHooks` 里 `w.inner.Execute(ctx, next, nil)` 走完整链路（含 `recoverableLLM`），ctx 里带着 adoption sink；这次调用若压缩，边界已提交、替换已 record，但 `endTurn` 直接 `resolved.Session = session + resolved.Message`，**从不 take**。 |
| E | `pkg/run/llm_middleware.go` 529 重试 | `forceCompact` 成功并 record 之后，重发若失败，`lastErr = err2` 落到 529 分支，循环重发的是**未压缩的** `messages`，把刚做好的检查点丢在一边。 |
| F | `pkg/run/orchestration_llm.go` `take()` 的守卫 | `if replaced, ok := adoptionSink.take(); ok && len(replaced) >= carried`：`take()` 无条件清空 sink，守卫不满足时替换被丢弃，而边界行已经提交 —— 会话留着压缩前的历史。 |
| G | `pkg/gateway/run_control.go`、`pkg/gateway/server.go` | 又两处持久化 `gate.SessionSnapshot` / `rae.SessionSnapshot`（与 `streaming_tools.go` 同一份列表）。源头修好即可，这两处不改。 |

冷读评审（2026-12-06）纠正了两处前提：fork / goal **不是**裸 agent loop —— 两者都经
`wrapToolOrchestrationLLMWithProgress`（`pkg/run/runner.go`）进 `toolOrchestrationLLM.Execute`，
sink 就装在那里；所以本计划**不**给 `pkg/agent` 加端口，Step 4 只保留「有 run id 却没有
采用者就不压缩」这条守卫。

## Approach

写入侧统一到「pending replacement」，并把「没有采用者就不压缩」变成硬约束：

- `compactionAdoptionSink` 加 `peek()`（只读，不改 `record`/`take` 语义）。
- 循环里加一个取基座的闭包（`checkpointBase()`）：sink 里有 pending replacement 就返回它
  （它已经含 provisional tail），否则返回 `session`。**所有在 take 之前写盘或进 capture
  的路径都用它**。reminder 的 `insertAt` 是内层 wrapper 在压缩**之后**的请求坐标里记的，
  所以基座换成 replacement 时 reminder 的位置也同时被修正。
- 取消分支、错误返回分支在写盘 / 返回前 `take()` 采用；stop-hook 续跑在 `endTurn`
  组装 `resolved.Session` 之前 `take()` 采用。
- guard 只在「请求的前 `baseLen` 条与缓存 base 逐条同一（identity）」时拼接；否则丢弃
  该条目。
- **没有采用者的调用不做压缩**：`applyRunScopedCompact` 与 `forceCompact` 在
  「ctx 带 run id（`historyKey(ctx) != ""`）却没有 adoption sink」时直接返回
  （reactive 也不做 —— 做了也没有人采用，边界会提交而会话留着旧历史）。没有 run id 的
  直接调用方（现有单测）行为不变。fork / goal 都经 `toolOrchestrationLLM.Execute`
  （sink 已装），**不**需要给 `pkg/agent` 加采用端口。
- 529 重试在 reactive 压缩成功之后重发 `compacted`，不是 `messages`。
- `take()` 的守卫不满足时不得清空 sink（改成 `peek` + 条件 `take`，或 `take` 返回
  是否消费）。

不改 `pkg/state` 的对账逻辑（451 负责读侧）、不改任何 surface 的写入调用点
（capture / 快照修好之后它们自然写到检查点）。

## Scope

In scope（只允许改这些）：
- `pkg/run/compaction.go`（`peek` + 无采用者不压缩）
- `pkg/run/orchestration_llm.go`
- `pkg/run/llm_middleware.go`（guard identity、529 重发、无采用者不压缩）
- `pkg/run/streaming_tools.go`（只读复核，预期无需改）
- `pkg/run/goal.go`（**仅当**同类问题 B 核实成立时才动）
- 测试：`pkg/run/compaction_test.go`、`pkg/run/orchestration_llm_test.go`、
  `pkg/run/llm_middleware_test.go`（+ `pkg/run/goal_test.go` 仅在 B 成立时）

Out of scope（明确不动）：
- `pkg/state/**`（451）、`pkg/tui/**`、`pkg/turn/**`、`pkg/process/**`、`pkg/gateway/**`
  的写入调用点（源头修好即可）、`pkg/assembly/**`、`pkg/agent/**`（不加采用端口）
- 阈值与估算逻辑（452）、部件估算（455）
- `conversationSummarizer` / `conversationModelSelection`（另一会话 42 的未提交改动，
  不得回滚、不得改语义）

## Baseline 与 drift check

基线：dev `ae74023e`（冷读评审时 HEAD 已前进到 `4477e41a`；执行时以
`git log --oneline -1` 为准并重跑下面全部 drift check）。工作树里另有**别的会话的未提交改动**
（`pkg/run/compaction.go`、`pkg/run/compaction_test.go` 已被 42 改过；42 已确认不再动
`compactionAdoptionSink` / `compactRunGuard` / `compactIfNeeded` /
`compactModelLimit` / `autoCompactPercent`，它的后续改动进 `pkg/run/suggestion.go`）。
执行前：

```bash
git log --oneline -1
git status --porcelain pkg/run pkg/agent pkg/state
grep -n "func (s \*compactionAdoptionSink)" pkg/run/compaction.go
grep -n "adoptionSink.take()\|transcript.flush(\|partialCapture.Set(\|publishSteerOnCommit\|consumeResumeSnapshot" pkg/run/orchestration_llm.go
grep -n "func (r recoverableLLM) applyRunScopedCompact\|func (r recoverableLLM) forceCompact\|isStatus529" -A 45 pkg/run/llm_middleware.go
grep -n "func (g \*compactRunGuard) \(get\|set\)" -A 22 pkg/run/llm_middleware.go
grep -n "func persistGoalRounds" -A 14 pkg/run/goal.go
grep -n "OnInitialMessages" pkg/run/subagent.go
```

STOP 条件：上面任一符号的语义与本计划描述不符（行号漂移不算）；或与 42 的未提交改动
冲突（先 `peer_send` 问，不要自行改它的区域）。

## Steps

### Step 1 — `compactionAdoptionSink.peek()`

`pkg/run/compaction.go`：在 `take()` 旁加

```go
// peek returns the recorded compacted history without consuming it, so a writer
// that runs while the model call is still in flight can build its rows on the
// checkpoint instead of the pre-compaction history the loop has not replaced yet.
func (s *compactionAdoptionSink) peek() ([]llm.Message, bool)
```

`take()` 的「exactly once」语义不变；`peek` 不得清空。

Check：`TestCompactionAdoptionSinkPeekDoesNotConsume`（record → peek 两次同一份 →
take 仍返回一次 → 再 take 为 false）。

### Step 2 — 循环里的 provisional / partial 写入改用 pending replacement

`pkg/run/orchestration_llm.go`：

1. 加 `checkpointBase()`（`adoptionSink` 安装之后、`beforeStart` 之前）。
2. `beforeStart`：`provSession` 从 `checkpointBase()` 起算（reminders 仍用
   `reminderSink.peek()` 插入，`prov` 仍追加在最后），`partialCapture.Set` 与
   `transcript.flush` 用它。
3. `publishSteerOnCommit`：`OnCommit` 里 flush `checkpointBase()` 而不是 `*session`。
4. 取消分支：flush 之前先采用 pending replacement（`take` + `adoptReminders()`），
   再 append `prov` + results、`partialCapture.Set`、`transcript.flush`。
5. 错误返回分支：**先**记 `steerCount := len(session) − sessionBeforeSteers`
   （回滚截断会把 `session` 截到 `sessionBeforeSteers`，之后再算恒为 0 —— 与
   interruptedToSend 分支的写法一致），再回滚 steer、采用 pending replacement
   （`replaced[:len(replaced)−steerCount]`），并 `partialCapture.Set(session)`。
6. `endTurn`：`applyStopHooks` 返回之后、组装 `resolved.Session` 之前 `take()` 采用。

Check（每条一个测试，全部先红后绿）：
`TestBeforeStartWritesTheCheckpointNotThePreCompactionSession`、
`TestSteerCommitFlushWritesTheCheckpoint`、
`TestCancelledCallAfterCompactionWritesTheCheckpoint`、
`TestFailedCallAfterCompactionCapturesTheCheckpoint`、
`TestStopHookReaskAdoptsTheCheckpoint`。

测试骨架（照 `pkg/run/orchestration_llm_test.go` 里 `newProgressStore` +
`wrapToolOrchestrationLLMWithProgress` +
`llm.WithStreamSink(llm.WithAgentSessionID(toolpkg.WithRunID(ctx, runID), sid), base)`
的既有写法）：fake inner 在第一次调用里 `recordCompactionAdoption(ctx, compacted)`
并 `sink.OnToolCallReady(call)` 触发 `beforeStart`；断言真实 `state.SessionStore`
里**没有任何一行**的 `tool_step_id` / assistant tool_call id 与压缩前历史重复，
且 `store.ListRecentMessages` 读到的投影 = 检查点 + 本轮新行。

两条**必须**的额外断言（冷读评审指出，否则修复可能只是把泄漏换了个形状）：

- **这次 flush 只新增 1 行**（provisional assistant）。`planTranscriptAppend` 的存储侧
  经过 `storedTranscriptMessages` → `transcriptRowReachesModel`；`listProjectedMessageRows`
  把 `msg.Compaction != nil` 的替换行角色写成 `"compaction"`，而这条行今天**没有身份键**
  （`messageMatchKeys = nil`、`messagesAlign = false` —— 冷读评审的 `pkg/state` 探针实测），
  所以 provider 侧压缩检查点的 replacement 里若有它，对账永远对不齐：这次 flush 会写 2 行，
  压缩条目被再写一份到边界之后。**先跑 451 的 Step 0**（给 `"compaction"` 行身份键与
  对齐规则），再跑本步的断言 `TestBeforeStartWritesExactlyOneRow`。
  夹具里的 `Compaction` 必须带非空 `EncryptedContent`（`parseCompactionState` 要求非空）。
- **压缩前历史的行数在压缩前后不变**（`store.ListAllMessages` 的总数 = 压缩前 +
  本轮新增），防止「少写了但多写了别的」。

### Step 3 — guard 只拼已采用的 base

`pkg/run/llm_middleware.go` 的 `applyRunScopedCompact`：拿到 `(base, baseLen, ok)` 后，
先确认 `len(messages) >= baseLen` 且 `messages[:baseLen]` 与 `base` 逐条同一
（tool 行按 `ToolCallID`、assistant 行按首个 tool call id、其余按文本，与
`pkg/state/message_sync.go` 的 `messagesAlign` 同口径）；不满足则丢弃该条目
（给 `compactRunGuard` 加一个 `forget(key)`）并按未压缩处理。

Check：`TestRunGuardSplicesOnlyAnAdoptedBase`（第一次调用压缩但不采用，第二次同 history
key 的调用必须原样拿到自己的 messages）。

### Step 4 — 有 run id 却没有采用者就不压缩

`pkg/run/llm_middleware.go`：`applyRunScopedCompact` 与 `forceCompact` 在
`historyKey(ctx) != ""`（ctx 带 run id）**且** `compactionAdoptionSinkFromContext(ctx) == nil`
时直接返回：不压缩、不缓存 guard、不写边界。理由：这样的调用方没有采用者，压缩只会
提交一个没人采用的边界，而会话继续带着压缩前的历史（正是本计划要消灭的形态）。
`historyKey(ctx) == ""` 的直接调用方（现有约 20 处 `WrapRecoverableLLM` 单测）行为不变。

这条守卫在生产上几乎不会触发：全仓只有一处构造 `WrapRecoverableLLM`
（`pkg/run/runner.go:1101`），它的 client 只流向 `mainLLM` 与 `forkLLM`，两者都经
`wrapToolOrchestrationLLMWithProgress`（`pkg/run/runner.go:1453`）进
`toolOrchestrationLLM.Execute`，sink 就装在那里。守卫是给**将来**的调用方兜底，
并让「谁采用压缩结果」成为必须回答的问题。

不加 `pkg/agent` 端口：fork / goal 都经 `toolOrchestrationLLM.Execute`（sink 已装），
给裸 agent loop 再装一个采用者只会带来双重采用的风险。

Check：`TestNoAdopterMeansNoCompaction`（ctx 带 run id、无 sink：既不主动压缩也不
reactive 压缩，不写边界）；`TestAdopterlessCallStillCompactsWithoutARunID`（无 run id
的既有行为不变）。

### Step 5 — 审批门恢复不再重放早于检查点的快照

`pkg/run/orchestration_llm.go` 的 `consumeResumeSnapshot`：只有当快照与当前投影仍然
一致（快照的 pending assistant tool_calls 行就是投影的尾行，或投影是快照的前缀）时
才逐字重放；否则从 `currentSession`（投影）重建，再接上 pending 行与已完成结果。
注释里写清为什么：逐字重放是为了前缀缓存，但快照早于检查点时它会把压缩前的行带回来。

Check：`TestResumeAfterACompactionRebuildsFromTheProjection`。

### Step 6 — 529 重发用压缩后的列表；`take()` 守卫不吞掉替换

- `pkg/run/llm_middleware.go`：`forceCompact` 成功后 `compacted` 取代 `messages` 作为
  后续重试（529 / blank）发送的列表。
- `pkg/run/orchestration_llm.go`：`len(replaced) >= carried` 不满足时不得清空 sink
  （用 `peek` 判断、再 `take`）。替换已含 provisional tail（`applyRunScopedCompact` /
  `forceCompact` 都 `joinProvisionalTail`），所以这个守卫今天应当恒成立；万一不成立，
  **兜底是仍然采用**（边界已经提交，丢弃替换只会让会话与投影分叉），并记一条 warn 日志。

Check：`TestReactiveCompactionResendsTheCheckpointOn529`、
`TestTakeGuardDoesNotDropTheReplacement`。

### Step 7 — 门禁

**构建前置（否则会把环境失败当成自己的改动坏了）**：`pkg/run` / `pkg/turn` /
`pkg/assembly` / `pkg/state` 的门禁需要 `third_party/pdfium` 与
`third_party/libtokenizers`（新 worktree 里从主 checkout 复制，或跑 `scripts/fetch-*.sh`）
以及 Makefile 里那段 `PKG_CONFIG_PATH` / `CGO_LDFLAGS`
（`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`）。
跑门禁前先 `df -h /System/Volumes/Data`（数据卷满会让链接失败、sqlite 连接卡死）；
空间不足时 `go clean -cache`（评审实测回收 ~6 GB）。

```bash
gofmt -l cmd pkg third_party plugins          # 必须空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/run/... ./pkg/state/...
CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/state ./pkg/assembly -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

## Verification（证明修的是根因）

- 修前：Step 2 的五个测试里至少 `TestBeforeStartWritesTheCheckpointNotThePreCompactionSession`
  必须红（把 `checkpointBase()` 换回 `session` 即红）。执行者必须先跑出红再改。
- 修后：全部新测试绿，`pkg/run` 全量绿。
- 真机：无法对已压缩完的事故会话做 A/B；用 Step 2 的真实 store 测试代替，并在一台
  有 `zhipuai/glm-5.4` 的机器上跑一次长会话（跨过一次自动压缩）后用上面的 SQL 确认
  边界之后**没有**成批重复行。

## Done criteria

- `pkg/run` 里没有任何路径在 adoption 之前把 pre-checkpoint session 交给
  `transcript.flush` / `partialCapture.Set` / 审批门快照 / 恢复重放（grep 复核）。
- 有 run id 却没有采用者的调用不压缩（单测）；无 run id 的既有行为不变（单测）。
- 529 重发、take 守卫、guard 拼接、恢复重放各有单测，且每个都能在去掉对应修复后变红。
- Step 2 的两条额外断言绿：`TestBeforeStartWritesExactlyOneRow`（flush 只新增 1 行；
  **它只有在 451 的 Step 0 落地后才可能绿**，红时先确认那一步是否已做）与
  「压缩前后总行数只多本轮新增」。
- 门禁全绿；改动只在 In scope（`pkg/run`；`pkg/state` 的那处改动属于 451 的提交）；
  没有回滚 / 提交别人的改动。

## STOP conditions

- 需要改 `pkg/state` 的对账或投影（那是 451）。
- 需要给 `pkg/agent` 加端口或改 layer 归属。
- 与 42 在 `pkg/run/compaction.go` 的未提交改动冲突。
- 发现新的 pre-adoption 写入点：报告并停下来，不要顺手扩大范围。

## Maintenance

- 以后新增「在模型调用返回前写盘」的路径，必须用 `checkpointBase()`，不能用 `session`。
- 新增 LLM 调用方时必须回答「谁采用压缩结果」；装不上采用者就不要走
  `recoverableLLM` 的压缩（或接受「不压缩」）。
- `compactRunGuard` 的语义从此是「只服务已采用的替换」。它的 identity 判定与
  `pkg/state/message_sync.go` 的 `messagesAlign` **有意不同**：guard 用严格身份
  （tool 行按 `ToolCallID`、assistant 按首个 tool call id、其余按文本相等），**不做**
  user 行的模糊包含匹配 —— 模糊匹配在这里会把「用户重打了一遍」误判成「已采用」。
- 451 的读侧修复只针对**已经**被写坏的会话；本计划修好之后新会话不会再产生那种行。

## Implementation Status

**APPROVE（2026-12-06，tech lead 复核），已合并进 dev**

- 执行者：`custom/minimax-m4`（effort max）。worktree
  `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/450-checkpoint-leak`
  （分支 `450-checkpoint-leak`，基点 `272fb9fa` = 451 Step 0），提交 `8a1dcf5f`
  `fix(run): stop writing the pre-checkpoint session after a compaction`。
  中途一次 HTTP 529（服务集群过载）中断，`subagent_continue` 续跑完成；529 不是 STOP。
  按 owner 指令「你来合并回主树 dev 分支」由我 `--ff-only` 合并：dev `272fb9fa` →
  `8a1dcf5f`（6 文件 +1028 −35），worktree 与分支已删，未 push。
- 落地内容（全部 `pkg/run`，全在 In scope）：
  - `compaction.go` +15：`compactionAdoptionSink.peek()`（不清空）。
  - `llm_middleware.go` +122：`compactRunGuard.forget`、`guardBaseIsAdopted`、
    `sameHistoryMessage`（严格身份，含 `Compaction`）；guard 只在请求以缓存 base 开头时
    拼接，否则 `forget`；`resend` 取代 `messages` 作为 529 / blank 重试的列表；
    `applyRunScopedCompact` 与 `forceCompact` 在「有 run id 却无 adoption sink」时直接返回
    并 warn。
  - `orchestration_llm.go` +174：`checkpointBase()`（peek）、`adoptPendingReplacement(carried)`
    （peek → take → `trimCarriedSteers`，替换过短时整份采用 + warn，不再丢替换）、
    `publishSteerOnCommit` 改为提交时读 base、`beforeStart` / 取消分支 / 错误分支 /
    `endTurn` 全部采用 pending replacement；`consumeResumeSnapshot` 的重建规则。
- **我亲自复跑**（worktree 内）：
  - 红（把 `orchestration_llm.go` 换回 `272fb9fa`）：
    `TestBeforeStartWritesTheCheckpointNotThePreCompactionSession` FAIL
    （`the pre-compaction assistant:call-old row appears 2 times`）、
    `TestBeforeStartWritesExactlyOneRow` FAIL（`the provisional flush added 4 rows, want exactly the 1 provisional assistant row`）
  - 绿：13 个新测试全 `--- PASS`；`gofmt -l cmd pkg third_party plugins` 空；
    `go vet -tags fts5 ./pkg/run/... ./pkg/state/...` 净；
    `go test -tags fts5 ./pkg/run ./pkg/state ./pkg/assembly -count=1` →
    `ok 49.876s` / `ok 6.146s` / `ok 2.684s`；`./pkg/architecture` → `ok 2.732s`
  - 合并后在主 checkout 复跑：6 文件 gofmt 净、13 个新测试 `ok 1.203s`。
- 偏差两条（均判为可接受，已在此记录）：
  1. 计划说「现有约 20 处直接 `WrapRecoverableLLM` 的单测都没有 run id」——实测其中 6 个
     有（`shared-run`、`steered-run`、`run-reactive`、`run-overflow`、`run-1`/`run-2`、
     `run-fail`），新规则让它们不再压缩；执行者给这 6 个测试装上
     `withCompactionAdoptionSink(ctx, &compactionAdoptionSink{})`（生产形状），守卫本身未改。
  2. Step 5 的字面规则会打断三个既有恢复测试（clear-context resume、cancelled-denied
     resume、adopted-reminder gate snapshot）；实现改为「两份列表不一致**且**投影带压缩
     检查点（`msg.Compaction != nil` 或 `state.IsCompactSummaryMessage`）时才从投影重建」，
     clear-context resume 保持逐字重放。为此给 `orchestration_llm.go` 加了 `pkg/state`
     import（分层合法，架构门禁绿）。
- 同类问题 B（`pkg/run/goal.go` 的 `persistGoalRounds`）核实**不成立**：`agent.Result.Session`
  只由 `toolOrchestrationLLM` 的 `endTurn` / `shouldStopAfterToolResult` 产出，都在采用之后；
  `goal.go` 未动。
- 观察（不阻塞，建议后续单独看）：stop-hook 续跑路径在生产上不可达 ——
  `tool.HookTranscriptPathFromContext` 全仓没有 setter，`applyStopHooks` 总在 re-ask 之前返回。
  Step 2.6 的修复与 `TestStopHookReaskAdoptsTheCheckpoint`（用 reflect/unsafe 触达该路径）
  因此守的是一条死路径。
- 未做：真机 `zhipuai/glm-5.4` 长会话复核；已损坏会话的读侧修复属于 451。
