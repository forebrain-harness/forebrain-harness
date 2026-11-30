# Plan 402: 采纳的提醒必须落盘——根治共享提醒持久化缺口（所有提醒类型）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on.
> Touch only the files the plan lists as in scope. If any STOP condition
> occurs, stop immediately and report. Do not improvise around obstacles.
>
> **Drift check (run first)**:
> `git diff --stat f97c8b12 -- pkg/run/orchestration_llm.go pkg/run/transcript_progress.go pkg/run/streaming_tools.go pkg/run/config.go pkg/run/orchestration_llm_test.go pkg/run/transcript_progress_test.go`
> 和 `git status --porcelain -- <同路径>`。**基底＝400 分支尖 `f97c8b12`，
> 必须从它切干净 worktree**（见「验收基底」）。内容不符＝STOP；仅行号漂移＝
> grep 重定位符号后继续（锚点以 `git show f97c8b12:<path>` 为准，勿读脏副本）。

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: HIGH（共享持久化＋流式派发路径的行序手术）
- **Depends on**: plans/400（验收基底；代码改动与 400 无交集，但 config.go
  合并面相邻，见 scope）
- **Category**: bug
- **Planned at**: dev `05463324`，2026-11-30（v6：五轮冷读评审定稿；架构五轮独立读码成立，F-R5-1 heldAnswer 子路径固定位置移除＋回归用例 修入）

## 验收基底（承重）

- 清单中间件 `sessionTodoReminderLLM`（S1/S3 marker 来源）**只在 400 分支**
  `exec-400-session-todo`（committed 尖 `f97c8b12`，`git show f97c8b12:pkg/run/config.go`
  grep 计数 5）。dev 上没有。执行 worktree **从 `f97c8b12` 切干净副本**。
- **禁止用现有 `exec-400-session-todo` worktree 构建验收二进制**：它的
  config.go 有**未提交**的 `sessionTodoReminderLog`（按会话进程内缓存节流）
  ——正是 owner 否决的临时方案，会掩盖 S1/S3「不重投」断言。该脏改动属 400
  被停 REVISE 的废弃物，不在本计划基底内。
- 本计划生产改动（orchestration/transcript/streaming＋config.go 仅 sink peek）
  与 400 的 config.go 改动（sessionTodoReminderLLM 家族）区域不同但同文件，
  合并由 owner 排序，冲突风险已知。

## Why this matters

owner 裁决（2026-11-30）：「不搞临时方案，必须彻底修复」。

引擎注入的提醒（plan-mode/LSP/peer/400 清单）经 `recordReminderAdoption`
采纳进**进程内 live session**，持久化全靠 suffix-only 对账
（`planTranscriptAppend`）。多工具轮里**流式派发在调用期间先把 provisional
assistant 行（A_prov）落盘**，把「stored 尾↔canonical 最后匹配」锚定在提醒
R 的 canonical 位置之后 → R 被丢。后果：400 节奏裁决失守（下轮立即重投）、
plan-mode 同病（预存）、转写保真缺口。

## Root cause（已复现，两轮评审独立证实）

探针（隔离 home＋400 二进制 /tmp/fb400.oaGxyp/forebrain＋带 reasoning 的
fake provider）：turn1 [session_todo ip, done] 建关闭清单；turn2 换 [shell echo]
（多工具轮）；turn3 耗尽。实测 /tmp/fb400probe2.IwLPLD：turn2 请求带 marker、
轮末 DB 提醒 **0**；turn3 请求**重投**；turn3 单请求轮提醒落盘（row16）。
S4 真模型（meituan/LongCat-2.5）DB 全 home grep 0。

机制链（源码）：
1. orchestration 最外（runner.go:1452 wrapToolOrchestrationLLMWithProgress
   包提醒链），提醒 wrapper 内层。`session := append([]llm.Message(nil),
   messages...)`（orchestration_llm.go:299）**不含 R**。
2. **流式 provisional flush（锚定者）**：工具就绪即 `beforeStart`
   （orchestration_llm.go:580-601）在 inner.Execute **期间**构造
   `provSession := session + prov`（不含 R）并 `transcript.flush`（:598）落盘
   A_prov。streaming_tools.go:192 pump 调 beforeStart；canStartLocked
   （:99-118）不预检审批 → 单带门流式调用也触发。工具完成 goroutine 也调
   pump（:265）→ beforeStart 可与循环 goroutine 并发。
3. 采纳（:869-876）调用返回后 `reminderSink.take` → insertPlanReminderMessage
   只改 live session（R 在 A_full 前），无显式落盘。
4. 对账（message_sync.go:254-271）suffix-only：stored=[user, A_prov] vs
   canonical=[user, R, A_full]，A_prov 经 call:ID 索引（:441）匹配 A_full →
   匹配点在 R 后 → R 丢。**reasoning 投影行不锚定**（ParseMessage reasoning→
   false，message_parts.go:404-406；transcriptRowReachesModel 滤，
   message_sync.go:212-221）；锚定的是 tool/assistant 行。单请求轮无 A_prov，
   stored 尾=user → R 在 suffix → 落盘（现状已对）。

## Current state（锚点以 f97c8b12 为准）

```go
// orchestration_llm.go
//  :299 session 初始化（不含 R）
//  :580-601 beforeStart：prov := AssistantMessage(collector.completedParts(), readyUpTo...)
//           provSession := session + prov; partialCapture.Set; transcript.flush(:598);
//           return withForkRuntimeSnapshot(..., provSession)(:600)
//  :691 steer 抢占 discard 分支 / :799 retracted discard 分支（截断 live session）
//  :705 抢占后 answer append；:719 抢占 flush；:220 steer-commit flush
//  :854-860 compaction 分支：session=replacement（recoverable 在提醒外层，
//           replacement 记录于注入前，不含本 call R）→ v4 改 discard 为采纳
//  :869-876 采纳：reminderSink.take → insertPlanReminderMessage(session, rec.message, rec.insertAt)
//  :884 exec.reconcile / :996 hold（采纳在其前——预存 session 读写 race，行级无害）
//  :969-975 无工具最终回答 flush(:973)；:895-899 incomplete text flush
//  :1003/:1028/:1054 工具批 flush；:1031-1036 门挂起（采纳后）
//  :1479-1484 sessionWithCompletedToolResults（门快照基于已采纳 session）
// config.go
//  :1482-1540 reminderAdoptionSink：record(:1495)/take(:1515)/discard(:1533)，mu；无 peek
//  :1507-1514 take 注释：各 wrapper insertAt 在不同坐标空间，必须按 record 序回放
//  :1562 recordReminderAdoption；:1569 planReminderMessage（IsMeta user、非 Ephemeral）
//  :1967-1972 clampPlanReminderIndex（越界→len）；:1974 insertPlanReminderMessage
//  清单 scanSessionTodoHistory :1866/:1918-1948；plan-mode analyzePlanReminders :825/:1164
// streaming_tools.go
//  :85 add→pump（流读 goroutine）；:265 工具完成也 pump；:99-118 canStartLocked 无审批预检
//  :123-132 readyUpTo 前缀增长；:223-228 snapshot 闭包 base=beforeStart provSession；
//  :272-284 appendResultsToSnapshot（:278-280 跳 RAE deferred，不拆调用/结果对）
// message_sync.go
//  :35 AppendMessageSequenceForRun（error only）；:62 flush；:121-172 appendMessage
//  :154 丢弃 appendRowInTx 的 id；:77 AppendNewMessages（error only）
//  :254-271 planTranscriptAppend suffix-only；:298-318 assistantRowNeedsCompletion
//  （:305 前缀分支原地 complete）；:351-376 messagesAlign；:388-389 后出现者胜；
//  :441 call:ID 索引；:57-62 UpdateMessageContentAndParts 原地改写
// transcript_progress.go
//  :18-22 transcriptProgressStore（AppendMessageSequenceForRun/AppendStructuredMessageForRun
//  返回 int64/DeleteRunMessageRow）；:45/:92 attemptRows（仅跟踪 reasoningDone）；
//  :98 beginAttempt/:110 dropFinishedReasoning
// session_store.go
//  :2931 AppendStructuredMessageForRun（返回 id）；:3045 appendRowInTx（返回 id）；
//  :3352 RepairDanglingToolResults；:3688 DeleteRunMessageRow（:3697-3699 runID=="" no-op）；
//  :2404-2413/:2620-2660 压缩投影展开（负 ID 合成行）
// turn/session.go:298 PersistUserTurn 轮首写 user 行；pkg/tui/chat_session.go:2266-2282
//  persistRequiresActionSnapshot（走对账，幂等）；pkg/state/compact_parts.go:38 ReplacementHistory
```

提醒家族：plan-mode（injectAndRecordPlanReminder）、LSP（:1598）、peer
（:1634）、清单（仅 400 分支）。四者同走 recordReminderAdoption。

## Commands you will need

构建：`CGO_ENABLED=1 go build -tags fts5 ./pkg/run` → exit 0。

定点（fenced，裸竖线，-v 计数门）：

```bash
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestAdoptedReminder|TestTranscriptProgressReminderNilSafe' -count=1 -v 2>&1 | tee /tmp/402-run.log
grep -c '^--- PASS' /tmp/402-run.log   # 恰 11（Step 4 新用例 1-11；显式列名核对，不靠既有测试凑数）
CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestAdoptedReminder' -count=1 -race   # 含并发用例 9
```

对账基线恒绿：`CGO_ENABLED=1 go test -tags fts5 ./pkg/state -run 'TestAppendMessageSequence' -count=1`。
包级回归：`CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/turn ./pkg/state ./pkg/tui ./pkg/gateway -count=1`（tui/gateway 慢，timeout 30m）。
Lint/Vet：`gofmt -l pkg/run`（无输出）；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/run`（exit 0）。
架构：`CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1`（基线归因）。

直接 go 编译到 pkg/pdf 需
`export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"`。
fresh worktree 先 fetch native deps（github 不通从主树 third_party 拷贝核 pin）。

**预存红（owner 常设裁决本期一并修）**：先基线 A/B 归因。architecture 四守卫
（pkg/run 33>30 等）与 worktree 无 dist 的 TestWebBuildLoadsNoExternalAsset
为基线既有；清单外新红归因本改动＝STOP；可一行修的预存红本期修（单独提交、
报告）。**预存 session slice race（采纳 vs beforeStart）本期修**（设计 5：
采纳移到 reconcile/hold 后；owner 2026-11-28 常设裁决，-race 门确定）。

## Scope

**In scope**:
- `pkg/run/orchestration_llm.go` — beforeStart 搭乘；:691/:799 discard 分支
  按 clamp 位置采纳；采纳点语义（去多余 append）。
- `pkg/run/config.go` — **仅 reminderAdoptionSink 加 peek**（锁内返回副本，
  按 record 序）。不动 sessionTodoReminderLLM 家族（400 区域）。
- `pkg/run/transcript_progress.go` — 如需辅助（路径 A 默认无需 id 机制）。
- `pkg/run/streaming_tools.go` — 尽量不动（优先 orchestration 闭包内解决）。
- `pkg/run/orchestration_llm_test.go` / `pkg/run/transcript_progress_test.go`
  — 新测试（追加）。

**Out of scope**:
- `pkg/state/message_sync.go` 对账算法 — **冻结**（suffix 对账正确；改它＝STOP）。
- 四个 wrapper 注入/计数逻辑、sessionTodoReminderLLM 家族 — 不动。
- `pkg/turn/session.go` / TUI / gateway 持久化调用方 — 不动。
- plans/400 代码、被否决的 sessionTodoReminderLog WIP — 不动/不用。
- 任何按会话缓存临时方案 — owner 否决。

## 修复设计（v6 定稿，路径 A；五轮冷读评审承重核实）

**核心：提醒搭乘 provisional flush，与 A_prov 同序落盘。不做失败撤回
（前提错误：beforeStart 触发＝模型已产出 tool call＝已看到 R；失败后 R 留盘，
下轮历史含 R，dedup 计数它、5 轮后照常再投——非永久吞掉，撤回是可选卫生非
正确性必需）。不补 unary 落盘（现状已对）。**

1. **sink peek＋record 去重**（config.go）：
   - 新增 `peek() []reminderAdoption`，mu 锁内返回 pending 副本（**不 drain**），
     **仅供 beforeStart 搭乘**。
   - `record`（:1495）加**按文去重**：pending 已有 `planReminderMessagesEqual`
     （:874）相等者则跳过。transport/overflow retry 重跑 wrapper 会重注入同文
     R（recoverable 重发注入前 messages，llm_middleware.go:500/:472），sink
     每轮一次（orchestration:328 循环外）→ pending 累积 [R,R]；不去重则 take
     插两次、prov flush 双行（同 episode）。去重折叠 retry 为一条；跨 call
     合法重投时 sink 已 drain 不受影响；不同提醒文本不同不误折。
2. **beforeStart 搭乘**（orchestration_llm.go:580-601）：构造 provSession 前
   `pending := reminderSink.peek()`，**按 record 序**对 session 副本逐个
   `insertPlanReminderMessage(copy, rec.message, rec.insertAt)`（clamp 保证
   R 在 prov 前；调用期间 session 不增长），再 append prov。flush 落盘
   [user, R, A_prov] 与 canonical 同序。多次 beforeStart 重 peek → 对账
   messagesAlign 匹配已存 R → 幂等。
3. **主采纳**（移到 :884 reconcile/hold 之后、:886 分支之前，见设计 5）：
   **take（drain）**＋按 record 序 live 插入；**不**额外 AppendNewMessages。
4. **三个 discard 分支统一 take 采纳（F1/F2.1，必修；消费方式承重）**：
   :691（steer 抢占）/:799（retracted）/:859（compaction）截断/替换 live
   session 后、answer append 前，**take（drain）sink pending** 按 record 序
   `insertPlanReminderMessage` 采纳（clamp）。**三分支一律 take，peek 只供
   beforeStart**（插但不 drain 会致 live 双 R→DB 双行）：
   - :691/:799 随后 continue/return（:729/:807/:817/:819），**不再经主采纳**
     → take 恰一次。
   - :859 落入主采纳时 sink 已被分支 take 空 → 主采纳空 → 恰一次。
   - **:859 不能保留 discard**（recoverable 在提醒外层 runner.go:1101，
     recordCompactionAdoption llm_middleware.go:437 记录于注入前，replacement
     不含本 call R）；保留 discard 会丢 live R→下轮重投→投影双行。改 take
     采纳恰补一次。旧 marker 折进 summary 失忆＋节奏重投＝合法新 episode 两
     marker（与主采纳同语义）。
   - steer :677 仅 Rollback 成功才截（beforeStart 触发⇒steers 已 Commit⇒
     不截、insertAt 有效）；retracted :789 恒截、clamp 兜底。
   - **heldAnswer 子路径（F-R5-1，第五轮评审阻塞洞，必修）**：retracted 的
     :809-817 子路径要「turn ends on held answer A exactly as no steer」。
     基线 :789 session[:sessionBeforeSteers]=[…A]，:815 `session[:len-1]`
     丢末位 A，:817 endTurn(A) 经 resolved.Session=copy(session)+A 重新 append
     → 单 A。**v5 take 把 R clamp 插到末位（insertAt>len）→ […A,R]，:815
     drop-last 误丢 R 而非 A → […A]→endTurn 再加 A＝[...A,A] 双份回答＋R 丢失
     →下轮重投（402 原症状）**。修法：heldAnswer 子路径按**固定位置**
     （sessionBeforeSteers-1，即 :956 append A 处）移除 A，**再** take 采纳 R
     （clamp 到 […R]），endTurn(A) 前**不再** drop-last → […R,A]（R 在 A 前、
     单 A）。**须同时处理 compaction＋heldAnswer**（:790 replacement 后 A 可能
     折进 summary，固定位置失效→按 held answer 身份定位或跳过 drop，执行者
     Step 1 实证该子路径行序）。steer :691→:705 append、compaction :859→主采纳
     空 均无 drop-last 交互，安全（评审核实）。
5. **采纳时序＋分支入口 hold（F3/洞 B，预存 race 本期修，owner 常设裁决）**：
   - 主采纳从 :869 移到 **:884 reconcile/hold 之后、:886 分支之前**（首次
     冻结后、所有响应 append :896/:973/:998 前；reconcile 只动
     res.Message.ToolCalls 不动 session→坐标不变、R 仍在 A_full 前）。
   - **v4 新增的分支 session 写在冻结前，与 beforeStart:596 读并发**→在
     compaction 分支入口（:854 前）与 steer 抢占截断前（:676 前）各加
     `if exec != nil { exec.hold() }`。hold 幂等（与后续 abort/reconcile
     兼容），wg.Wait 覆盖 in-flight beforeStart（streaming_tools.go:189
     wg.Add 先于 :192 beforeStart）→关窗。retracted :799 无 dispatch
     goroutine（beforeStart 返 nil→:202 Done 不 spawn）本就安全，可不加。
6. **unary/无工具路径**：现状已落盘（采纳后 :973/:899 flush，stored 无
   A_prov → R 在 suffix）。**不补写**。Step 3 枚举核验，test2 回归钉（基线即绿）。

采纳后 return 路径枚举（评审 Q3 核实，执行者 Step 3 复核）：

| 路径 | R 落盘 |
|---|---|
| 无工具最终 :969-975 | ✓ :973 flush |
| incomplete text≠∅ :895-899 | ✓ :899 |
| incomplete/output-limit/blank text=∅ :902/:935/:943 | 无 flush（答案也不落盘，R 不落盘一致，下轮重投正确） |
| steer continue :966/:1074 | session 含 R → 下 call beforeStart 搭乘 ✓ |
| 流式全 defer 门 :1003 | ✓ flush [user,R,A_full] |
| 工具批 :1003/:1028/:1054 | ✓ |
| 门挂起 :1031-1036 | ✓ :1003 已写；TUI 快照走对账幂等 |

**不变量（Done 机器查）**：
- 每 call ID 批在 DB **恰一条** assistant 行；**最终回答（无 call ID）在 DB
  恰一条**（heldAnswer/retracted 路径不得双份，F-R5-1）。对账原地 complete
  A_prov 不追加 A_full；RepairDanglingToolResults 会掩盖拆散对，故直接断言行数。
  transport retry 换 call ID 留旧 prov 孤儿行属**预期**（不同 call ID，不违反
  不变量，下轮修复）——勿误 STOP。
- 同文 R 在 DB **一次注入 episode／一个节流窗口内恰一行**（含 discard/steer/
  retry/压缩路径）；节奏重投（5 任务轮）合法产生跨窗口多行，不算违反。
- R 位置：其响应 assistant 行之前；失败调用后 R 恰一条且下轮历史可见。

## Steps

### Step 1: 根因＋顺序实证（先于改码）
探针复现丢失；实证 beforeStart 先于采纳落盘 A_prov（fake store 记调用序或
临时日志）。DB 序列/dump/调用序存 evidence/。复现不出或顺序不符＝STOP。

### Step 2: sink peek＋record 去重＋beforeStart 搭乘
config.go 加 peek（锁内副本、record 序、不 drain）＋record 按文去重
（planReminderMessagesEqual）；orchestration beforeStart 按设计 2 插入
provSession。
**Verify**: build exit 0；`grep -c 'func (s \*reminderAdoptionSink) peek' pkg/run/config.go` = 1。

### Step 3: 三分支 take 采纳＋heldAnswer 固定位置＋采纳时序移后＋分支入口 hold＋枚举核验
:691/:799/:859 按设计 4 **take** 采纳（:859 由 discard 改 take）；**retracted
heldAnswer 子路径按固定位置移除 A 再 take、去 drop-last（F-R5-1）**；主采纳按
设计 5 移到 :884 reconcile/hold 后、:886 分支前；compaction 入口（:854 前）/
steer 抢占截断前（:676 前）加 exec.hold()（设计 5 洞 B）；去多余 append；
复核 return 路径表。
**Verify**: build exit 0；grep 确认主采纳无 AppendNewMessages 直 append、
:859 无 reminderSink.discard、三分支用 take 非 peek。

### Step 4: 单元测试（真 store＋流式 sink，追加；范本 recordingProgressStore
内嵌 *SessionStore，orchestration_llm_test.go:6407；newProgressStore 真 store :9945）
1. `TestAdoptedReminderRidesProvisionalFlush` — 流式多工具轮：DB
   [user,R,A_prov(completed),tool…]，每 call ID 一条 assistant 行，R 在 A 前，
   无重复文本行。
2. `TestAdoptedReminderUnaryFinalAnswerPersisted` — 无工具最终回答 R 落盘
   （**回归钉，基线即绿**）。
3. `TestAdoptedReminderSteerPreemptNoDuplicate` — steer 抢占 discard 后
   同文 R 恰一行（F2.1）。
4. `TestAdoptedReminderRetractedNoDuplicate` — retracted discard 后 R 恰一行。
5. `TestAdoptedReminderCompactionUnique` — 压缩后**重建上下文中 R 唯一**
   （断言唯一性，不钉机制）；**必含「首次注入＋同 call 压缩」构造**（F1：
   replacement 注入前无 R，:859 采纳恰补一次）＋「旧 marker 折进 summary
   致失忆＋节奏重投」构造（合法新 episode 两 marker）。先红后绿。
6. `TestAdoptedReminderRetrySingleRow` — transport/overflow retry 重注入同文
   R → record 去重折叠 → 同 episode R 恰一行（**修前红、修后绿**，第四轮
   retry 双记录洞的复现）。
7. `TestAdoptedReminderGateSnapshotCarriesReminder` — 门快照含 R；批准/拒绝/
   取消后每 call ID 一条 assistant 行、R 位置合法、无孤儿。
8. `TestAdoptedReminderFailedCallKeepsReminder` — beforeStart 落盘 R 后调用
   失败：R 恰一条留盘、下轮历史可见（路径 A：不撤回）。
9. `TestAdoptedReminderSinkPeekConcurrent` — 并发 peek/take `-race` 无 race；
   peek 不 drain、record 序。（命名命中 TestAdoptedReminder 前缀，确保被
   -run/-race 选中——F2。）
10. `TestTranscriptProgressReminderNilSafe` — nil store/空 no-op。
11. `TestAdoptedReminderRetractedHeldAnswerSingle` — **heldAnswer＋末尾注入
    提醒（checklist/LSP/peer）＋全 retract**（F-R5-1 复现）：DB **恰一条最终
    answer 行＋同 episode 同文 R 恰一行**，R 在 A 前；含 compaction＋heldAnswer
    变体。**修前红（双 A＋R 丢）、修后绿**。
12. 回归：既有编排/progress/对账测试全绿。

**Verify**: 定点 -v **恰 11 个新用例名全 PASS**（显式列名核对，不靠既有测试
凑数）；`-race` 绿（含并发用例 9）；`./pkg/state -run TestAppendMessageSequence` 恒绿。

### Step 5: 门禁
gofmt/vet；run/turn/state/tui/gateway 全量；architecture 基线归因。清单外
新红归因本改动＝STOP；可一行修预存红本期修（单独提交）。

### Step 6: 真机验收（干净基底含 400）
**S1 落盘＋节奏＋行序**（fake reasoning provider）：turn2 轮末 DB 提醒≥1、
每 call ID 一条 assistant 行、同文 R 恰一行；turn3 不重投（marker 来自转写）；
turn7（再 5 任务轮）重投恰一条。
**S2 plan-mode 节奏**：plan 模式工具密集会话提醒落盘＋5 轮节流。
**S3 真模型**（meituan/LongCat-2.5，400 S4 配方）：两期 phase two 不提工具名；
修复臂关闭后调用≥1 且 DB 提醒≥1；第三轮不立即重投。key 通道同 400
（mode=ro 读 env、0600、stop 删、绝不回显）。
**S4 门/取消行序**：批准/拒绝/取消后每 call ID 一条 assistant 行、R 合法、无孤儿。
收尾：tmux/provider 全清，隔离 home，不碰真实 ~/.forebrain（S3 只读 key）。

### Step 7: 收口
执行者提交即止（跳过 plans/）；reviewer 回填本文件/README，并在 400
Implementation Status 记录依赖解除、重验 400 节奏判据。

## Test plan
- 11 组用例（Step 4）＋回归；定点 -race。
- 回归：run/turn/state/tui/gateway＋对账基线恒绿。
- 真机 S1-S4。诚实边界：fake 证引擎落盘/行序/节奏；真模型合规由 S3 测量。

## Done criteria（机器可查）
- [ ] `grep -c 'func (s \*reminderAdoptionSink) peek' pkg/run/config.go` = 1
- [ ] Step 4 定点 -v 恰 11 个新用例名全 PASS（显式列名）；`-race` exit 0（含并发用例）
- [ ] `./pkg/run ./pkg/turn ./pkg/state` exit 0；`./pkg/state -run TestAppendMessageSequence` 恒绿
- [ ] tui/gateway 仅基线红；gofmt/vet 净；architecture 基线归因
- [ ] S1：turn2 DB 提醒≥1、每 call ID 一条 assistant 行、同文 R 恰一行、
      turn3 不重投、turn7 重投恰一条
- [ ] S2：plan-mode 落盘＋5 轮节流
- [ ] S3：真模型修复臂调用≥1 且 DB 提醒≥1、第三轮不立即重投
- [ ] S4：门/取消后每 call ID 一条 assistant 行、R 合法、无孤儿
- [ ] `git status` 改动⊆Scope；提交在干净 worktree 自身分支（基底 f97c8b12）

## STOP conditions
- Step 1 复现不出或 beforeStart 顺序不符 → 停。
- 需要改 planTranscriptAppend 对账算法或 wrapper 注入逻辑 → 停（超设计）。
- 任一验证两次修复尝试仍失败 → 停。
- 同 call ID 多条 assistant 行，或**最终回答双份**（heldAnswer/retracted），
  或**同一注入 episode 内**同文 R 多行（含 discard/steer/retry/压缩；跨节流
  窗口合法重投除外）→ 停（行序手术失败，不得靠 RepairDanglingToolResults 掩盖）。
- 用了被否决的 sessionTodoReminderLog WIP 或脏 worktree 构建验收 → 停。
- tui/gateway 归因本改动新红 → 停。
- meituan key 缺失/真模型持续失败 → 停（不偷换模型）。

## Maintenance notes
- 提醒落盘搭乘 provisional flush（beforeStart **peek** 不 drain）；三个
  discard 分支（steer/retracted/compaction）与主采纳一律 **take**（drain＋
  插入），peek/take 分配是承重——分支 peek 会致 live 双 R。replacement 记录于
  注入前不含本 call R，:859 take 采纳恰补一次。sink.record 按文去重折叠 retry
  重注入。主采纳在 reconcile/hold 后；compaction/steer 分支入口 exec.hold()
  关 beforeStart 并发窗。无失败撤回（模型已看到 R，留盘正确）。未来新增提醒走
  recordReminderAdoption 即受益；新增「只改 live、指望对账」注入会重新引入丢失。
- 对账算法（suffix-only）冻结；它丢中间注入是设计如此（DB 行序＝插入序），
  注入必须产生时与响应同序落盘。
- 每 call ID 一条 assistant 行、同文 R 恰一行是硬不变量；RepairDanglingToolResults
  掩盖拆散对，回归直接断言行数。retry 换 call ID 的孤儿 prov 属预期。
- plan-mode 节奏随本计划修正（预存）；400 节奏判据本计划落地后达标，400 无需改码。
- retracted heldAnswer 子路径按固定位置（sessionBeforeSteers-1）移除 held
  answer 再 take R、去 drop-last（F-R5-1：clamp 末尾插 R 会被 drop-last 误丢→
  双 A＋R 丢）；compaction＋heldAnswer 变体须实证。最终回答恰一条是硬不变量
  （无 call ID，call-ID 不变量抓不到）。
- 预存 session slice race 本期已修（主采纳移 reconcile/hold 后＋compaction/
  steer 分支入口 hold）；-race 门覆盖流式用例与并发 peek/take。
- 若 owner 将来要失败撤回卫生：走 AppendStructuredMessageForRun 预写拿 id
  （接口已有），write-once/retry/runID≠""/双事务窗口四约束——本期不做（非正确性必需）。
## Implementation Status

**VERDICT: APPROVE（2026-11-30，tech lead 亲跑复核）**

- **Worktree/分支**：`.worktrees/exec-402-persist-reminders` ／
  `exec-402-persist-reminders`，基底 `f97c8b12`（400 分支尖，含清单中间件）。
  提交：`35798095`（搭乘 prov flush）＋`8090009a`（各分支采纳）＋
  `e472e665`（各路径持久化测试）。未 push/merge；合并由 owner 决定。
- **执行者**：alibaba/deepseek-v4.1-flash-1017（owner 批准）。五轮冷读评审
  （qwen4-max-preview）定稿 v6 后派发，一次 COMPLETE。

### Tech lead 亲跑判据（worktree 内，全部自跑）
- scope：`git diff --stat f97c8b12..HEAD` 恰 3 文件（config.go +45/−13、
  orchestration_llm.go +156、orchestration_llm_test.go +1088），全 in-scope；
  streaming_tools.go/transcript_progress.go 未动（计划优选闭包内解决）✓
- `grep -c 'func (s \*reminderAdoptionSink) peek' pkg/run/config.go` = 1 ✓
- `grep -c AppendNewMessages pkg/run/orchestration_llm.go` = 0；生产无 .discard() ✓
- 定点 `-run 'TestAdoptedReminder|TestTranscriptProgressReminderNilSafe' -v`：
  **恰 11 PASS**，列名与计划 1-11 逐一对应 ✓
- `-race`（TestAdoptedReminder，含并发用例 9）：ok ✓
- 对账基线 `./pkg/state -run TestAppendMessageSequence`：ok（算法未动）✓
- 五包回归 run/turn/state/tui/gateway：全 ok（47.6/5.7/5.8/211.5/13.7s）✓
- gofmt -l pkg/run 空；vet exit 0 ✓
- architecture：恰 5 基线红（TestPackageShape/TestEveryPackageHasDocGo/
  TestPackagesStayUnderThirtyProductionFiles/TestTestFilesCorrespondToProductionFiles
  /TestWebBuildLoadsNoExternalAsset worktree 无 dist），无新红 ✓
- 生产 diff 逐条吻合 v6 设计：beforeStart peek 搭乘、三分支＋主采纳 take、
  :859 discard→采纳、主采纳移 reconcile/hold 后、compaction/steer 入口 hold、
  heldAnswer 身份定位移除、record 按文去重 ✓
- 关键测试断言硬不变量（真实 store＋流式 sink）：stored reminders=1、每 call ID
  一条 assistant 行、R 在响应行前、episode 内无重复文本 ✓

### 执行者真机证据（S1-S4，隔离 home，报告存档）
- S1 fake reasoning provider：turn2 提醒落盘（row7 在 assistant row8 前）、
  每 call ID 一条 assistant 行、turns3-6 不重投、turn7（第 5 任务轮）重投恰一次。
- S2 plan-mode 6 工具轮：提醒 row3（轮1）/row24（轮6），轮2-5 无；5 轮节流成立。
- S3 真模型 meituan/LongCat-2.5（key mode=ro 读入、stdin 播种、绝不回显、teardown 删）：
  turn2 提醒落盘（row8 在 assistant row9 前）、修复臂≥1 调用、turn3 不重投。
- S4 门快照 [user, user(reminder), assistant(call)]；批准/拒绝/取消后每 call ID
  一条 assistant 行、单提醒、无孤儿。

### 已接受偏差（评审判定合理，最小/有解释/服务不变量/in-scope）
- **discard 删除**（scope 原写 config.go「仅 peek」）：无生产调用方（各分支改
  take），其注释断言被 F1 证伪的前提；删死代码＋record 去重（设计 1 本就含）。
- **sessionCarriesReminder 新增**：late-diagnostics/peer wrapper 在调用成功前
  反复重报同文，被弃调用后会再报；采纳处去重防同 episode 双 R（硬不变量）。
- **heldAnswer 身份定位**（sameAssistantAnswer at tail）替代固定位置：正确处理
  compaction 折进 summary 无可丢的情形；服务「单回答＋R 保留」不变量。
- **test5 收窄**：第二构造（旧 marker 折进 summary＋节流重投两 marker）需真实
  store 喂第二轮（手喂 res.Session 非真实重建路径，message_sync 冻结）；test5
  钉承重 F1 构造（单 call 压缩，基线 stored=0）。
- 4/11 为回归钉（unary/gate 基线即绿）；红→绿实证：仅回退生产文件 7/11 红。

### 依赖解除
400 节奏判据由本计划达标（S1 turn3 不重投/turn7 重投、S3 真模型 turn3 不重投）；
400 无需改码，BLOCK-pending-402 解除，两 worktree 待 owner 排序合并。

### 合并落地（2026-11-30，owner 授权）
rebase dev（05463324）后 ff-only 落 dev `f7708889`（rebased 提交
85fc2da4＋6c875646＋f7708889，携带 400 的 0fc82c1a＋6003a248）。主树合并后
门禁亲跑：build OK、400+402 测试合跑 ok、gofmt 净。worktree
exec-402-persist-reminders 与同名分支已清理。未 push。
