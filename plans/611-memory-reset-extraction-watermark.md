# Plan 611: 记忆重置保留抽取水位与游标，阻止旧会话全量重抽把已清空的记忆复活

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环 APPROVE；CR611-06/07 focused 复核 CLOSED)

> **Executor instructions**: 逐步执行本计划，每一步的 Verify 都要看到预期结果再进下一步。遇到 `STOP conditions` 任何一条立即停止并在报告里附上命令与完整输出，不得自行发挥、不得顺手改别的文件/别的符号。不要改 `plans/README.md` 与本计划文件（reviewer 维护状态）。不要 `git stash` / `git checkout --` / `git worktree` / `git push` / `git merge`。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/store.go pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json`
> 必须为空（干净 worktree；若派发简报说明主检出里有别的未提交修复，那些文件不在本清单里，属预期）。
> `pkg/memory/jobs.go` 只作只读参考（认领/关闭 SQL 的语义），**不在可写清单里**，不出现在上面的路径列表里。
> 再对照 `## Current state` 的逐段函数摘录（`func (...)` 签名 + 摘录文本）核对目标文件；摘录内容（不是行号）对不上 → `STOP 1`。
> 从 `7d193fea` 切出的干净 worktree 不含主检出里未提交的「Recall 未引用 Excerpt 单行改多行」修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/...`）属**预期**；本计划 `Current state` 摘录不涉及 `excerptOf` 段，也不碰那三个文件。
> 本计划 `Depends on: none`，没有前置计划契约符号要核对。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED（改 `Store.Reset` / `Store.ResetScope` 的库语义 + 全局 phase2 入口一处门控 + `syncGlobalPhase2Inputs` 一个带时间下限的变体 + 7 条新增三方言 SQL（含 1 条零载荷游标行的 INSERT）/ 1 条计数 SQL 改写 / 1 条 job 行查询加列 / 1 条 job 关闭 SQL 加下限参数 / 4 条旧字面量删除；**不改 schema、不加表/加列、不升 schema 版本**；回归面 = `pkg/memory` 全包、`pkg/architecture`（SQL 快照/三方言/表存在/命名门禁）、`pkg/run` 的记忆用例、`pkg/gateway`/`pkg/tui` 的 `Memor` 用例）
- **Depends on**: none
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/w1-src`）

## Owner decisions

- **覆盖发现 F11**（审计本批 F11：「重置后旧会话全量重抽复活记忆」）。定死契约：**重置忘掉的是已抽取的记忆，不是每个会话「已经读到哪儿」**。重置后：
  1. 空闲会话**不会被重新认领**做全量重抽；
  2. 重置后的**新消息仍然被增量抽取**（只读游标之后的消息，不重读重置前历史）；
  3. 全局重置**不会**用幸存项目磁盘上已有的 `global_candidates.md` 立即重整合回刚清空的全局记忆；**只有重置之后新写/改写的候选**（项目在重置后再整合一次写出来的）才进入下一次全局整合——这是「已存在的旧候选基线视为已消费、不再重复提交」的定死语义，不给执行器二选一；
  4. `"all"` 分支同样不复活旧项目记忆（它经 `Store.Reset` 保留水位，见下）。
- **owner 红线（零 schema 迁移）定死为：本计划不改状态库结构**——不新增/修改 `pkg/state/schema*.sql`（SQLite/MySQL/PostgreSQL 三方言），不新增迁移，不升 schema 版本，不加表/列。全部机制靠**保留并改写既有行**（`fb_memory_stage1_outputs` 的清零载荷行与补插的零载荷游标行；`fb_memory_jobs` 的 stage1 行与 `memory_consolidate_global` 行）实现；只为这些 `UPDATE/INSERT/SELECT` 增加/改写 `dbx.SQL` 三方言 arm，并**用官方脚本再生** SQLite 快照（Step 4）。经作者读码核对，零迁移路线**不违反**任何承重不变量（依据见 `## Current state`：阶段二输入 SQL 本来就过滤空载荷行；`Status` 的 `Stage1Count` 只被测试读；全局 job 的 `input_watermark` 此前恒为 0、无别的写者，`last_success_watermark` 在全局行上也无读者）。
- **`"all"` 与 `global` 之外的第三个入口不动**：`DeleteThreadMemory`（单线程忘记）仍删行删 job，不在 F11「重置」语义内（见 `## Maintenance notes` 的刻意延后项）。
- **兄弟计划 619（Wave 2）Depends on 611 并会继续改 `pkg/memory/storage.go`**：本计划只给 `syncGlobalPhase2Inputs` 加一个**带时间下限的变体**并让它保持 2 参数版本的行为不变（那 2 参数版本仍被不在本计划 In scope 的 `pkg/memory/instruction_test.go` 调用，**签名不许改**）；619 的执行环境隔离不在本计划设计范围内。
- **定死的路线（路线乙，不给二选一）**：`Reset`/`ResetScope(project)` **不删** `fb_memory_stage1_outputs` 行，改为把载荷列置空、把 `last_message_row_id` 游标推到 `max(旧游标, 会话当前最后一条 visible 消息的 id)`（**不是**只在 NULL 时补一次：重置前刚到、还没被抽取的消息同样属于「重置忘掉的历史」）、把 `source_updated_at` 推到会话当前 `updated_at`（`max(会话 updated_at, 旧值)`，永不回退）；**不删** `fb_memory_jobs` 的 stage1 行，改为关闭（`status=done`）并清掉 `ownership_token`/`lease_until`/`retry_at`，把 `last_success_watermark` 抬到 `max(旧值, input_watermark, 会话 updated_at)`（**会话当前** `updated_at`，不只是认领时的 `input_watermark`——认领后、重置前到来的消息否则读成未处理）；对「有 stage1 job 行但已经没有 stage1 行」的会话（无输出抽取 `MarkStage1SucceededNoOutput` 删了行）**补插一条零载荷 stage1 行**（载荷为空、`last_message_row_id = 会话可见 MAX(id)`、`source_updated_at = 会话 updated_at`），否则下一次认领 `hasPrevious=false` 从 row 0 全读。**只要一条 stage1 行的载荷被本 scope 清空，它所属的 stage1 job 就必须被关闭**——不得因为会话的 `cwd` 当前解析不出项目（或解析到别的项目）而跳过；反过来，**只属于别的项目的线程（它的 stage1 行 `project_key` 不是本 scope）不被本 scope 的重置波及**——`cwd` 现在解析到本 scope 不构成关它 job 的理由（那个豁免只给「没有 stage1 行」的无输出会话）。`ResetScope(global)` 改为**保留/写入** `memory_consolidate_global` 行并把**重置瞬间**记进它的 `input_watermark`（纪元，**纳秒**精度：`time.Now().UnixNano()`，`finished_at` 仍为秒级）；下一次全局 pass 用「候选文件 `ModTime().UnixNano()` 是否**严格晚于**纪元」判断有没有新候选，且 `syncGlobalPhase2Inputs` 的过滤变体只把**晚于纪元的那些** `global_candidates.md` 写进 `promotion_candidates.md`——不是只决定「要不要跑这一趟」，而是「只带新候选进这一趟」，否则纪元门放行一个项目后会把所有项目重置前的旧候选一起提升回全局记忆（违背决策 3）。
- **`Status().Stage1Count` 的口径定死**：统计**非空载荷**的 stage1 行（`TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>''`），管理面语义保持「0 条记忆」；这让不在本计划 In scope 的 `pkg/memory/instruction_test.go` 里 `TestStage1OutputsAndConsolidationAreTenantScoped`（`acme.Reset` 后 `Stage1Count==0 && JobCount==0`）**不改也保持绿**。
- **重置入口不改**：TUI 与 Web/REST 的 reset 都经 `Store.ResetScope` / `Store.Reset` + `memory.Clear`（见 `## Current state` 摘录），修在 `Store` 层一处同时治好两条入口，`pkg/gateway/memories_api.go`、`pkg/tui/chat_slash.go` 一个字都不动。

## Why this matters

用户在 TUI（`/memories reset`）或 Web/设置页点了「清空记忆」之后，下一次普通回合启动后台记忆流水线时，**上次清掉的偏好会整段重新出现在 `MEMORY.md` / `memory_summary.md` 里**（刚刚亲口说「忘掉这个仓库」的用户会看到记忆原样回来）。根因是重置删掉了「每个会话已经抽到第几条消息」的水位：空闲会话重新变成未认领候选，从头重读整段历史，再经同一轮 run 的 phase2 整合写回清空的项目目录；全局重置也类似——幸存的旧候选文件被立刻重新提升回全局记忆。修后：重置真正清空已抽取的记忆，而重置后新说的话仍会被增量抽取；用户不会再遇到「删了又回来」。

## Root cause and evidence

发现的编号：**F11**。

**触发 → 中间函数 → 症状（逐环源码，均已在基线树上核对）**：

1. **重置入口**：Web/REST `pkg/gateway/memories_api.go:131-136` `clearScope` 先 `s.MemoryStore.ResetScope(r.Context(), target)` 再 `memory.Clear(roots.Scope(target))`；`"all"` 走 `s.MemoryStore.Reset(r.Context())`（`:155`）+ 逐 scope `Clear`（`:159-173`）；TUI `pkg/tui/chat_slash.go:1530-1577` `ResetMemories` 同样调 `ResetScope`（`:1548`、`:1553`）/`Reset`（`:1560`）+ `memory.Clear`。两条入口只经同一个 `Store`。
2. **`Store.ResetScope`**（`pkg/memory/store.go:693-738`）项目分支：`memScopeThreadsSQL` 列出该项目所有 stage1 行线程 → `memScopeDeleteSQL`（`DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`）→ 逐个 `memStage1JobDeleteSQL` 删 stage1 job 行 → 删该项目 consolidate job 行；`Store.Reset`（`:666-686`）用 `memStage1AgentDeleteSQL` + `memJobKindsDeleteSQL` 删掉本 agent 全部 stage1 行与两类 job 行（含无输出会话只剩的 job 水位，和全局 consolidate 行）。
3. **认领闸门**：`TryClaimStage1Job`（`pkg/memory/jobs.go:484-502`）用 `memStage1SourceWatermarkSQL`（`fb_memory_stage1_outputs.source_updated_at`）与 `memJobSuccessWatermarkSQL`（`fb_memory_jobs.last_success_watermark`）两处水位判 `Stage1UpToDate`；两处随删除消失 → 认领成功。
4. **`runStage1`**（`pkg/memory/pipeline.go:238-261`）读 `Stage1OutputForThread` 得 `previous, hasPrevious`；重置后无行 → `incremental=false` → `ListMemoryTranscriptMessagesAfter(ctx, threadID, 0)`（`pipeline.go:248`，0 = 整段历史，见 `pkg/state/session_store.go:2436-2454`）。
5. **认领时机**：每次根交互 run 都会 `maybeLaunchMemoryStartup(o, sid)`（`pkg/run/supervisor.go:252`、`:296`）→ `Pipeline.LaunchAsync` → `Pipeline.Run`（`pipeline.go:75-100`）→ `ClaimStage1JobsForStartup`（`jobs.go:423-471`，`memStage1CandidatesSQL` 在 `jobs.go:85-101` 只按 agent/memory_mode/idle/age 过滤，**不按项目过滤**）→ 认领最近 `MaxRolloutAgeDays`（默认 10 天）内、空闲至少 `MinRolloutIdleHours`（默认 6 小时）的旧会话 → 抽完紧接 `runPhase2Scopes`（`pipeline.go:144-150`）→ `runStage2`（`pipeline.go:462-650`）→ `SelectStage1ForPhase2` → `syncPhase2WorkspaceInputs`（`pkg/memory/storage.go:28-40`）写 `raw_memories.md` → consolidator 重写 `MEMORY.md`/`memory_summary.md`。
6. **全局分支**：`TryClaimGlobalPhase2`（`jobs.go:788-799`）在 job 行不存在时**直接插入 running 行并立即 `Phase2Claimed`**（`:793-799`，绕过 `:811` 的 6 小时 cooldown）；`runStage2` 全局分支调 `syncGlobalPhase2Inputs(p.Roots, root.MemoryRoot)`（`pipeline.go:499`；`storage.go:51-85` 遍历每个幸存项目根的 `global_candidates.md` 拼 `promotion_candidates.md`）→ 全局目录被 `Clear` 清过、baseline 消失 → `memoryWorkspaceDiff` 见新文件 → consolidator 重写全局 `MEMORY.md`/`memory_summary.md`。
7. **另一个同族路径**：无输出会话（模型回空，`MarkStage1SucceededNoOutput`，`jobs.go:677-721`）只剩 stage1 job 行的 `last_success_watermark`（`memJobCloseStage1SQL`，`jobs.go:219-226`，`last_success_watermark=input_watermark`）；`Store.Reset` 的 `memJobKindsDeleteSQL` 把它删掉 → 该会话在下一次启动被认领并**全量**重读（无 stage1 行 → `hasPrevious=false`）。
8. **正在跑的重置边界**：`MarkStage1Succeeded`/`CompleteStage1WithEvidence`/`AdvanceStage1Watermark` 的关闭语句都带 `status='running' AND ownership_token=?`（`memJobCloseStage1SQL`）。`ResetScope(project)` 的项目分支只删「事前列出的（已有 stage1 行的）线程」的 job 行：一条**首次抽取**正在跑的会话还没有 stage1 行，它的 job 行不在删除名单里，完成后照样把结果写回并 enqueue 项目 phase2；`Reset` 则删掉本 agent 全部 job 行（写回会被 `rows affected = 0` 拒掉，但无输出会话的水位也一并丢失，见上一条）。
9. **同一支路上的另外两个复活口子（第 1 轮评审冷读发现，见 `## 评审记录`）**：
   - **游标滞后**：保留的 `last_message_row_id` 记的是**上一次抽取**读到的行。抽取之后、重置之前到来的消息（`fb_messages` 里 id 更大的行）从未被抽取，若重置只把游标原样留下，下一次增量抽取从旧游标读起，会把这条**重置前**的消息读进新抽取并写回已清空的记忆（`pipeline.go:246-247` 的 `ListMemoryTranscriptMessagesAfter(..., previous.LastMessageRowID.Int64)`）。修法：重置把游标推到 `max(旧游标, 会话可见 MAX(id))`（`fb_messages WHERE session_id=? AND visibility='visible'`，与 `session_store.go:2436-2454` 的读取过滤一致）。
   - **无输出会话没有行**：`MarkStage1SucceededNoOutput`（`jobs.go:677-721`）把 stage-1 行删掉、只留 job 行。重置后 `runStage1` 见 `hasPrevious=false` → `incremental=false` → `ListMemoryTranscriptMessagesAfter(ctx, threadID, 0)` 从 row 0 全读；而 job 行的 `last_success_watermark` 若只抬到认领时的 `input_watermark`（`t1`），一条在认领之后、重置之前到来的消息把会话 `updated_at` 推到 `t2>t1`，该会话在下一次启动就被重新认领并全读旧历史。修法：重置给这类会话**补插一条零载荷 stage1 游标行**（`last_message_row_id = 会话可见 MAX(id)`、`source_updated_at = 会话 updated_at`），并把它的 stage1 job `last_success_watermark` 抬到 `max(旧值, input_watermark, 会话 updated_at)`。
   - **`closeStage1Jobs` 按 cwd 过滤会漏**：若按 `memStage1JobRowsSQL` 的 `cwd` 调 `ProjectScopeForCwd(cwd)` 解析项目再决定关哪些 job，会话的 `cwd` 解析不出项目（或解析到别的项目）时它的 job 被跳过，而它的 stage-1 行**已经**被本 scope 清空载荷了，在飞抽取持旧 token 仍能写回（`memJobCloseStage1SQL` 的守卫还成立）。修法：**一条 stage-1 行的载荷被本 scope 清空，它的 job 就必须关闭**——关闭名单取自本轮载荷被清空的线程，不再只看 cwd 解析结果。反过来的方向同样要守住（第 2 轮评审 CR611-07）：`cwd` 解析到本 scope 的豁免只适用于**没有 stage-1 行**的无输出会话，stage-1 行属于另一个项目的线程，它的 job 归那个项目，不能因为会话 `cwd` 现在解析到本 scope 就被本 scope 的重置关成 `done`。
10. **全局门放行后仍旧候选混入 + 纪元秒截断（第 1 轮评审发现）**：(a) 旧设计让纪元只决定「这一趟跑不跑」，`syncGlobalPhase2Inputs`（`storage.go:51-85`）照样把**每个**幸存项目的 `global_candidates.md` 拼进 `promotion_candidates.md`——两个项目里只有 beta 在重置后重写候选时，全局 `MEMORY.md` 会同时带上 beta 的新标记与 alpha 的旧标记，违背 Owner 决策 3「旧候选基线视为已消费」；修法：纪元 > 0 时 `syncGlobalPhase2Inputs` 的过滤变体只把 mtime **严格晚于**纪元的候选写进 `promotion_candidates.md`。(b) 纪元存的是秒（`time.Now().Unix()`）却拿 `ModTime().After(time.Unix(epoch,0))` 的纳秒时刻比较，同一秒内早于重置瞬间写下的候选也会被当成「新候选」放行；修法：纪元存**纳秒**（`time.Now().UnixNano()`，`finished_at` 仍秒级），比较用 `ModTime().UnixNano() > epoch`。

**复现（调查员在真实 SQLite + 真实 `Pipeline.Run` 上；作者已在 `/tmp` 副本上独立复跑同构用例，见「评审记录」红态）**：

```
重置一个已抽取/已整合的项目（Store.ResetScope + memory.Clear）→ Pipeline.Run(ctx, "current")
  修复前：stage1 row back=true, transcript afterRowIDs=[0], consolidatedScopes=[project:-project],
          MEMORY.md exists=true 且含刚被清掉的旧偏好文本
  全局重置（Store.ResetScope(GlobalScope) + Clear）→ Pipeline.Run：
          memory_summary.md 被重新写回（来自幸存的 global_candidates.md）
重置前写入了一条未抽取消息的会话（游标滞后）→ 重置 → 重置后的新消息触发增量抽取：
  修复前：第二次读数 afterRowIDs=[0, 2] 且输入含重置前的 UNREAD-BEFORE-RESET-MARKER
无输出会话（MarkStage1SucceededNoOutput）→ 重置 → 重置后一条新消息 / 或重置前一条消息抬高 updated_at：
  修复前：source.cursors=[0,0] 从 row 0 全读；model.calls 1→2 且旧历史标记写回 MEMORY.md
两个项目 alpha/beta 各有 global_candidates.md → 全局重置 → 只重写 beta 的候选 → Pipeline.Run：
  修复前：promotion_candidates.md 与全局 MEMORY.md 同时含 alpha 旧标记与 beta 新标记
重置后把候选 mtime 设成纪元前 1 纳秒（同一秒内）→ Pipeline.Run：
  修复前：纪元存的是秒 → 候选被当成新候选放行（或全局 job 行已被删、纪元读不出来）
```

**作者红态实跑的关键输出**（复现命令/步骤见 Step 1 与「评审记录」；输出取自 `/tmp` 回放副本上的 `-v` 日志，按磁盘纪律验证完已删；行号是**块 1–4 回放后**的实测行号）：

```
--- FAIL: TestResetCancelsInFlightStageOneExtraction
    jobs_test.go:65: an extraction in flight completed after the reset: updated=true err=<nil>
--- FAIL: TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves
    jobs_test.go:124: the reset dropped the stage-one job row: sql: no rows in result set
--- FAIL: TestResetGlobalRecordsConsumptionEpoch
    jobs_test.go:185: the global reset dropped the consolidation job row: sql: no rows in result set
--- FAIL: TestProjectResetDoesNotResurrectExtractedMemory
    pipeline_test.go:933: the reset project's memory file was written again after the next startup:
        # Memory
        # Raw Memories
        the user always wants tabs OLD-PREFERENCE-MARKER
--- FAIL: TestResetProjectExtractsOnlyMessagesAddedAfterTheReset
    pipeline_test.go:1004: the pass after the reset re-read the forgotten history:
        ... "Text":"remember: OLD-PREFERENCE-MARKER" ...
--- FAIL: TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange
    pipeline_test.go:1090: the global reset's memory came back from the surviving candidates:
        # Promotion Candidates
        - always run tests before saying you are done OLD-CANDIDATE-MARKER
--- FAIL: TestAllScopesResetDoesNotResurrectProjectMemory
    pipeline_test.go:1177: the all-scope reset's forgotten memory came back after the next startup
--- FAIL: TestAllScopesResetKeepsNoOutputConversationUpToDate
    pipeline_test.go:1238: the reset conversation's history was extracted again after the reset:
--- FAIL: TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot
    pipeline_test.go:1319: the pass after the reset re-read history from before the reset:
        ... "Text":"remember: OLD-PREFERENCE-MARKER" ... "Text":"UNREAD-BEFORE-RESET-MARKER" ... "Text":"AFTER-RESET-MARKER" ...
--- FAIL: TestResetKeepsNoOutputConversationIncremental
    pipeline_test.go:1384: the pass after the reset re-read the forgotten history:
        ... "Text":"a one-off question about OLD-TRANSCRIPT-MARKER" ... "Text":"and now this: NEW-QUIET-MARKER" ...
--- FAIL: TestResetStampsANoOutputJobWatermarkAtTheSession
    pipeline_test.go:1446: the reset conversation was claimed for extraction again: model calls = 2, want the no-output pass only
--- FAIL: TestGlobalResetDropsCandidatesNotRewrittenAfterIt
    pipeline_test.go:1523: a candidate alpha never rewrote after the reset was gathered again:
        ## Project `-work-alpha`
        - always prefer tabs ALPHA-OLD-CAND-MARKER
        ## Project `-work-beta`
        - always run tests BETA-NEW-CAND-MARKER
--- FAIL: TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution
    pipeline_test.go:1582: the reset dropped the global job's row: sql: no rows in result set
--- FAIL: TestResetLeavesThreadsIntact
    store_test.go:314: stage-one rows keeping a transcript cursor=0, want the reset row to keep it
```

**被排除的竞争解释**：(a) 「阶段二输入 SQL 选了空载荷行」——不成立，`memStage1Phase2InputSQL`（`store.go:128-165`）本就带 `(TRIM(o.raw_memory)<>'' OR TRIM(o.rollout_summary)<>'')` 过滤，所以保留清零行与补插的零载荷行都不会被当成候选（修复依赖这条既有不变量）；(b) 「cooldown 应该挡住全局重整合」——不成立，`ResetScope(GlobalScope)` 把 job 行删了，`TryClaimGlobalPhase2` 的 insert 分支没有 cooldown（`jobs.go:793-799`）；(c) 「等待时间够长就不会重抽」——不成立，`memStage1CandidatesSQL` 10 天窗口 + 6 小时空闲窗口内每次 run 都会认领；(d) 「`memory.Clear` 的 mtime/文件残留导致 diff」——不成立，`ClearRootContents` 连同 `.git` 一起清空（`pkg/memory/control.go:10-35`），是重新 sync 出来的输入造成了 diff；(e) 「保留游标就够，不必推进」——不成立，红态 `TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot` 实测第二次抽取的输入里带着重置前未抽取的 `UNREAD-BEFORE-RESET-MARKER`；(f) 「只留 stage1 job 水位就够，不必补零载荷行」——不成立，红态 `TestResetKeepsNoOutputConversationIncremental` 实测 `source.cursors=[0,0]`（第二次仍从 row 0 全读）而 `TestResetStampsANoOutputJobWatermarkAtTheSession` 实测 `model calls = 2`；(g) 「纪元门只管跑不跑就够了」——不成立，红态 `TestGlobalResetDropsCandidatesNotRewrittenAfterIt` 实测 `promotion_candidates.md` 里出现 alpha 没重写过的旧标记；(h) 「纪元用秒级足够」——不成立，秒级纪元会把同一秒内早于重置瞬间写下的候选当成新候选放行（红态 `TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution` 在纪元读不出来时就先红）。

## Current state

### 目标文件角色

- `pkg/memory/store.go`：记忆表的所有 `dbx.SQL` 与 `Store` 方法（`Reset` / `ResetScope` / `Status` / `Stage1OutputForThread` / `SelectStage1ForPhase2` / `AdvanceStage1Watermark` 等）。
- `pkg/memory/storage.go`（**本轮加入 In scope**）：`syncPhase2WorkspaceInputs` 与 `syncGlobalPhase2Inputs`——全局 scope 的生成输入（`promotion_candidates.md`）就是它拼出来的，纪元过滤必须在这里做。
- `pkg/memory/jobs.go`（**只读参考，不改**）：job 表 SQL 与认领/关闭逻辑（`TryClaimStage1Job` / `MarkStage1Succeeded` / `MarkStage1SucceededNoOutput` / `TryClaimGlobalPhase2` / `MarkGlobalPhase2Succeeded` / `enqueueGlobalPhase2On`）。本计划的修复靠 `store.go` 调它既有的字面量完成，`jobs.go` 一行不动（所以它**不在**可写 In scope 清单里）。
- `pkg/memory/pipeline.go`：`Pipeline.Run`、`runStage1`、`runStage2` 等编排。
- 测试：`store_test.go`（SQL 级断言夹具 `newTestStore`/`insertMemoryThread`）、`jobs_test.go`（批量/租户认领）、`pipeline_test.go`（`staticTranscriptSource`/`recordingTranscriptSource`/`countingStructuredLLM`/`structuredTestLLM`/`recordingConsolidator`/`testRoots` 等真实 Pipeline 夹具）。

### `pkg/memory/storage.go`（基线 `7d193fea`，本轮 In scope）

`syncGlobalPhase2Inputs`（`:51-85`）的签名与它唯一的**测试**调用点（不在 In scope，**签名不许改**）：

```go
func syncGlobalPhase2Inputs(roots Roots, globalRoot string) (bool, error) {
	...
	for _, scope := range scopes {
		path := filepath.Join(roots.Scope(scope).MemoryRoot, globalCandidatesFileName)
		data, err := os.ReadFile(path)
```

```go
// pkg/memory/instruction_test.go:526（Out of scope，不能被改坏）
found, err := syncGlobalPhase2Inputs(roots, global.MemoryRoot)
```

生产调用点只有一处：`pipeline.go:499` `hasInput, err = syncGlobalPhase2Inputs(p.Roots, root.MemoryRoot)`（`grep -rn "syncGlobalPhase2Inputs" --include=*.go .` 回 4 处：定义注释 1、定义 1、`pipeline.go:499`、`instruction_test.go:526`）。所以本计划**保留** 2 参数版本（行为不变，`instruction_test.go` 不改也绿）并新增带纳秒下限的变体 `syncGlobalPhase2InputsSince(roots, globalRoot, since int64)`，由 `pipeline.go` 调用变体。

### `pkg/memory/store.go`（基线 `7d193fea`）

`Status` 三个计数（`:217-231`）：

```go
	memStage1CountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=$1`,
	}
```

阶段二候选查询本就过滤空载荷（`:128-165`，摘 SQLite arm 的 WHERE）：

```go
	WHERE o.agent_id=? AND s.agent_id=? AND o.project_key=?
	  AND s.memory_mode=? AND (TRIM(o.raw_memory)<>'' OR TRIM(o.rollout_summary)<>'')
	  AND COALESCE(o.last_usage, o.source_updated_at)>=?
```

将被删除的四个字面量（`memStage1AgentDeleteSQL` `:197`、`memJobKindsDeleteSQL` `:202`、`memScopeThreadsSQL` `:207`、`memScopeDeleteSQL` `:212`）与将被改写计数的 `memStage1CountSQL`（`:217`）原文见 Step 2 的 Find 块。

`Reset` / `ResetScope`（`:663-738`）：

```go
// Reset clears the memories of the owning primary agent only. Resetting one
// tenant must not disturb another's pipeline, so the deletes are scoped the
// same way every read is.
func (s *Store) Reset(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, memStage1AgentDeleteSQL.For(tx.Dialect()), agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memJobKindsDeleteSQL.For(tx.Dialect()), agentID, JobKindStage1, JobKindConsolidate); err != nil {
		return err
	}
	return tx.Commit()
}
```

```go
	if scope.Kind == ScopeProject {
		threadIDs, err := tx.QueryContext(ctx, memScopeThreadsSQL.For(tx.Dialect()), agentID, scope.Key)
		...
		if _, err := tx.ExecContext(ctx, memScopeDeleteSQL.For(tx.Dialect()), agentID, scope.Key); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindStage1, id, agentID); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
		return err
	}
	return tx.Commit()
```

`Stage1Output` 的游标字段与 `Stage1OutputForThread`（`:261-281`、`:461-482`）：`LastMessageRowID sql.NullInt64`；`memStage1OutputSQL` 读回整行。`AdvanceStage1Watermark`（`:491-520`）用 `memStage1WatermarkSQL` 只改 `source_updated_at` 与 `last_message_row_id`。`UpsertStage1Output` / `memStage1SuccessUpsertSQL`（`jobs.go:135-157`）带守卫 `WHERE excluded.source_updated_at>=fb_memory_stage1_outputs.source_updated_at AND ...agent_id`——**所以保留行的 `source_updated_at` 不能回退，否则下一次抽取结果会被丢弃**。

`Status`（`:740-759`）读 `memStage1CountSQL` / `memJobCountSQL` / `memSelectedCountSQL`。仓库内 `Status()` 只有测试调用（`grep -rn "Stage1Count\|\.Status(ctx" --include=*.go .` 只有 `store.go`、`pipeline_test.go:288`、`instruction_test.go:1392/1399/1444`）。

### `pkg/memory/jobs.go`（基线 `7d193fea`）

`TryClaimStage1Job` 的两处水位（`:484-502`）：

```go
		var source int64
		queryErr := tx.QueryRowContext(ctx, memStage1SourceWatermarkSQL.For(tx.Dialect()), threadID, agentID).Scan(&source)
		if queryErr == nil && source >= sourceUpdatedAt {
			outcome = Stage1UpToDate
			return nil
		}
		...
		var success sql.NullInt64
		queryErr = tx.QueryRowContext(ctx, memJobSuccessWatermarkSQL.For(tx.Dialect()), JobKindStage1, threadID, agentID).Scan(&success)
		if queryErr == nil && success.Valid && success.Int64 >= sourceUpdatedAt {
			outcome = Stage1UpToDate
			return nil
		}
```

`memJobCloseStage1SQL`（`:219-226`）：`... last_success_watermark=input_watermark WHERE kind=? AND job_key=? AND agent_id=? AND status=? AND ownership_token=?`。`MarkStage1SucceededNoOutput`（`:686-719`）：关闭 job 后 `memStage1DeleteSQL` 删行（无行时 `deleted==0` 返回 nil，`owned=true` 已置）。`markStage1SucceededOn`（`:606-639`）成功时 `memStage1SuccessUpsertSQL` 写行并 `enqueueGlobalPhase2On(... projectScope ...)`。

`TryClaimGlobalPhase2`（`:777-834`）关键段：

```go
		queryErr := tx.QueryRowContext(ctx, memJobDetailSQL.For(tx.Dialect()), JobKindConsolidate, jobKey, agentID).Scan(&status, &leaseUntil, &retryAt, &inputWatermark, &finishedAt, &lastError)
		if errors.Is(queryErr, sql.ErrNoRows) {
			_, insertErr := tx.ExecContext(ctx, memPhase2InsertSQL.For(tx.Dialect()), JobKindConsolidate, jobKey, agentID, jobStatusRunning, token, now, now+phase2LeaseSeconds, defaultRetryRemaining)
			if insertErr == nil {
				claim = Phase2Claim{Outcome: Phase2Claimed, OwnershipToken: token}
			}
			return insertErr
		}
		...
		claim.InputWatermark = inputWatermark.Int64
		switch {
		case retryAt.Valid && retryAt.Int64 > now:
			claim.Outcome = Phase2RetryUnavailable
			return nil
		case status == jobStatusRunning && leaseUntil.Valid && leaseUntil.Int64 > now:
			claim.Outcome = Phase2Running
			return nil
		case !lastError.Valid && finishedAt.Valid && finishedAt.Int64 > now-phase2CooldownSeconds:
			claim.Outcome = Phase2Cooldown
			return nil
		}
```

`memPhase2InsertSQL`（`:192-199`）固定写 `input_watermark=0, last_success_watermark=0`；`enqueueGlobalPhase2On`（`:759-775`）是唯一写 `input_watermark` 的地方，仓库里它的所有调用点都传**项目** scope（`grep -rn "enqueueGlobalPhase2On(" --include=*.go pkg/`：`jobs.go:452` `DeleteThreadMemory`、`jobs.go:635` `markStage1SucceededOn`、`jobs.go:718` `MarkStage1SucceededNoOutput`、`jobs.go:752` `EnqueueGlobalPhase2`）；**全局 scope 的 job 行此前没人 enqueue**，其 `input_watermark` 一直为 0。`MarkGlobalPhase2Succeeded`（`:873-909`）只写 `last_success_watermark=GREATEST(COALESCE(last_success_watermark,0),?)`，不改 `input_watermark`。`HeartbeatGlobalPhase2`（`:836-865`）带 `status=running AND ownership_token=?`，失配返回 `owned=false` → `runStage2` 的心跳 goroutine `cancel()`（`pipeline.go:571-591`）。

### `pkg/memory/pipeline.go`（基线 `7d193fea`）

`Run` 的编排（`:75-100`）：`prepareScopes` → `PruneStage1Outputs` → `ListStage1Versions`+`pruneRolloutEvidence` → `ClaimStage1JobsForStartup` → `runStage1Jobs` → `runPhase2Scopes`。

`runStage1` 的增量判定与空回包路径（`:238-261`、`:309-326`）：

```go
	previous, hasPrevious, err := p.Store.Stage1OutputForThread(ctx, claim.Thread.ThreadID)
	if err != nil {
		_, _ = p.Store.MarkStage1Failed(ctx, claim.Thread.ThreadID, claim.OwnershipToken, err.Error())
		return err
	}
	incremental := hasPrevious && previous.LastMessageRowID.Valid
	messages, lastRowID, err := p.Transcripts.ListMemoryTranscriptMessagesAfter(ctx, claim.Thread.ThreadID, previous.LastMessageRowID.Int64)
	if err != nil {
		...
	}
	if incremental && len(messages) == 0 {
		_, err = p.Store.AdvanceStage1Watermark(ctx, claim.Thread.ThreadID, claim.OwnershipToken, claim.Thread.UpdatedAt, lastRowID)
		return err
	}
```

```go
	if parsed.RawMemory == "" || parsed.RolloutSummary == "" {
		if incremental {
			_, err = p.Store.AdvanceStage1Watermark(ctx, claim.Thread.ThreadID, claim.OwnershipToken, claim.Thread.UpdatedAt, lastRowID)
			return err
		}
		var updated bool
		updated, err = p.Store.MarkStage1SucceededNoOutput(ctx, claim.Thread.ThreadID, claim.OwnershipToken)
		...
	}
```

**`incremental=true` + `previous` 全空（清零行）在既有语义里就是合法状态**：`renderStageOneIncrementalInput` 传 `renderStageOnePreviousExtraction(previous)` 得到 `{"raw_memory":"","rollout_summary":"","rollout_slug":null}`（`:415-424`），并且 `pipeline_test.go:788` `TestStageOneIncrementalInputCarriesAnEmptyPreviousResult` 已钉死「没有更早结果时请求仍带空的 previous-extraction 块」；空回包走 `AdvanceStage1Watermark`（保留行、只推游标）而不是删行。

`runStage2` 的项目/全局分支（`:478-519`）：

```go
	var rows []Stage1Output
	watermark := claim.InputWatermark
	hasInput := false
	if scope.Kind == ScopeProject {
		rows, err = p.Store.SelectStage1ForPhase2(ctx, scope.Key, settings.MaxRawMemoriesForConsolidation, settings.MaxUnusedDays)
		if err != nil {
			return fail("failed_load_stage1_outputs", err)
		}
		...
		if err := syncPhase2WorkspaceInputs(root.MemoryRoot, rows); err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
		hasInput = len(rows) > 0
	} else {
		hasInput, err = syncGlobalPhase2Inputs(p.Roots, root.MemoryRoot)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
	if !hasInput && !hasExtensionInput(root.MemoryRoot) && !consolidationArtifactsExist(root.MemoryRoot) {
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
```

`runStage2` 末尾（`:649-651`）：`_, err = p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows); return err`，之后紧跟 `func seedAdHocInstructions(root string) error {`（`:653`）。`pipeline.go` 已 import `os`、`path/filepath`、`time`（`:9-13`），本计划不新增 import。

`runStage2` 的全局分支是本计划在 `pipeline.go` 的**唯一**改动面：`claim.InputWatermark` 来自 `TryClaimGlobalPhase2` 读到的全局 job 行 `input_watermark`（`jobs.go` 中 `claim.InputWatermark = inputWatermark.Int64`，job 行不存在走 insert 分支时它保持 0）。全局 job 的 `input_watermark` 此前恒为 0（`memPhase2InsertSQL` 写死 0，`enqueueGlobalPhase2On` 的既有调用点全都传项目 scope），`MarkGlobalPhase2Succeeded` 的 `memPhase2SucceedSQL` 只写 `last_success_watermark=MAX(...)` 不动它，`last_success_watermark` 在全局行上也没有读者（`memJobSuccessWatermarkSQL` 只被 `TryClaimStage1Job` 按 `kind=stage1` 读）——所以把纪元（纳秒）放进 `input_watermark` 不会与任何既有语义冲突，`finished_at` 仍是秒级。

### 触发方与重置入口（只读引用；均不在 In scope）

- `pkg/run/supervisor.go:252`、`:296`：`maybeLaunchMemoryStartup(o, sid)`（每次根交互 run）。
- `pkg/gateway/memories_api.go:131-136` `clearScope`、`:154-173` `"all"`、`:174-178` `"global"`、`:179-200` `"project"`。
- `pkg/tui/chat_slash.go:1530-1577` `ResetMemories`：`memoryScopeProject` → `ResetScope(ctx, target)` + `memory.Clear(roots.Scope(target))`；`memoryScopeGlobal` → `ResetScope(ctx, memory.GlobalScope())` + `memory.Clear(...)`；`"all"` → `Reset(ctx)` + `Clear(global)` + 逐项目 `Clear`。

### 相邻只读（Out of scope）但不变量依赖的文件

- `pkg/memory/control.go:54-65` `Clear(root Root)`：清 `MemoryRoot` 全部内容（含 `.git`）+ 删 scope state 目录。
- `pkg/memory/workspace.go:20-37` `prepareMemoryWorkspace` / `:114-145` `memoryWorkspaceDiff`：workspace 是 git 仓库，diff 相对上次 baseline。
- `pkg/state/schema.sql:475-520`（SQLite；MySQL/PostgreSQL 同结构）：`fb_memory_stage1_outputs(thread_id, agent_id, project_key, source_updated_at, raw_memory, rollout_summary, rollout_slug, generated_at, usage_count, last_usage, selected_for_phase2, selected_for_phase2_source_updated_at, last_message_row_id)`、`fb_memory_jobs(kind, job_key, agent_id, status, ownership_token, started_at, finished_at, lease_until, retry_at, retry_remaining, last_error, input_watermark, last_success_watermark)`。**本计划不动这三份 schema**，只用既有列。
- `pkg/state/session_store.go:2436-2454` `ListMemoryTranscriptMessagesAfter`：`afterRowID` 是 `fb_messages.id`（`WHERE m.id > ? AND m.visibility = 'visible'`），返回 `lastRowID`。
- `fb_memory_stage1_outputs` 的约束（决定补插的零载荷行怎么写）：`project_key NOT NULL CHECK (TRIM(project_key) <> '')`、`raw_memory TEXT NOT NULL`、`rollout_summary TEXT NOT NULL`、`generated_at INTEGER NOT NULL`、`last_message_row_id INTEGER` 可空，且 `FOREIGN KEY (thread_id, agent_id) REFERENCES fb_sessions(id, agent_id) ON DELETE CASCADE`——所以零载荷行只对**会话还在、`cwd` 解析得出项目**的线程插入（`memStage1JobRowsSQL` 的 `LEFT JOIN` 给不出会话时 `cwd=''`、`updated_at=0`，`ProjectScopeForCwd('')` 返回 `ok=false`，跳过不插）。

### 受影响的既有测试（实读）

- `pkg/memory/store_test.go:279` `TestResetLeavesThreadsIntact`：`Reset(ctx)` 后按原始 SQL 断言 `fb_memory_stage1_outputs` 行数 == 0 与 `fb_memory_jobs` 行数 == 0。本计划必须更新（在 Step 1 内改）：保留的游标行是新语义（该测试的 `thread` 有 stage1 行、没有 stage1 job 行、也没有 `fb_messages` 行 → 游标被写成 `max(NULL→0, 0)=0` 且仍非 NULL），`job` 行数仍为 0（只有一条 project consolidate 行被删）。
- `pkg/memory/instruction_test.go:1354` `TestStage1OutputsAndConsolidationAreTenantScoped`（**不在 In scope**）：`acme.Reset(ctx)` 后断言 `acmeStatus.Stage1Count==0 && acmeStatus.JobCount==0`、`globexStatus.Stage1Count==1`。靠 `memStage1CountSQL` 改统计非空载荷行 + `Reset` 仍删 consolidate 行保持绿（acme 无 stage1 job 行 → 不会补插零载荷行；已在绿树实跑整包 `ok`）。
- `pkg/memory/pipeline_test.go:272` `TestRunStage1EmptyFieldMeansNoOutput`：无输出后 `status.Stage1Count==0`（行被删）→ 新计数语义仍为 0。
- `pkg/memory/instruction_test.go:582` `TestGlobalConsolidationConsolidatesCandidatesFromEveryProject`：空 store 上 `runStage2(GlobalScope())` → `memPhase2InsertSQL` 写 `input_watermark=0` → 纪元为 0 → 门户必须放行（`epoch <= 0 → true`）；它**直接调用 2 参数** `syncGlobalPhase2Inputs(roots, global.MemoryRoot)`（`:526`）→ 那个签名与行为（不带时间下限，所有项目都收）必须原样保留。
- `pkg/gateway/memories_api_test.go:436` `TestMemoriesResetGlobalAndProjectScopes`、`pkg/tui/memory_panel_test.go:501` `TestChatSessionResetMemoriesScopesNeverCross`：只断言文件层 `ReadDir`/`ReadFile`，不断言 job 行；`ResetScope(global)` 留一行 job 不影响它们。
- **测试夹具的关键事实**（决定新回归测试怎么写）：`pipeline_test.go` 的 `recordingTranscriptSource`/`staticTranscriptSource` 是**假** transcript（第 i 条消息的行号 = `i+1`，`lastRowID = len(messages)`），它**不写** `fb_messages`；而重置推进游标读的是真实 SQL `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`。所以凡是要断言游标推进的重置用例，都必须同时把消息行写进测试库（新 helper `appendStoredTurn(t, store, threadID, role, text)`，纯 SQL 插 `fb_messages(session_id,role,content,created_at)`，`visibility` 走默认 `'visible'`），并让假 transcript 的消息列表与之一一对应。`insertMemoryThread` 把 `cwd` 写成 `testCwd="/project"`（`testProjectKey = ProjectKey(testCwd)`），所以测试线程的 `ProjectScopeForCwd` 默认解析回 `testProjectKey`。

### 仓库约定

Go 代码 `gofmt` 干净（Step 5 核对）；提交用 Conventional Commits（`fix(memory): ...`）+ `git commit -s` + footer `Executed-by: <UI footer 模型显示名>@<effort>`；文案规则：不暴露内部字段/表名、不使用中点 `·`（本计划不改任何用户可见文案与 locale 文案）；跨平台：新增 SQL 三方言齐备（`TestStatementsHaveDialectArms` / `TestEveryDBXSQLArmIsFilled`），路径处理走 `filepath`（`globalCandidatesChangedSince`），候选时间的比较用纳秒整数（`ModTime().UnixNano()` 对 `input_watermark` 纪元，Windows/macOS/Linux 一致）；SQLite 字面量改动必须同步再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（Step 4）。

## Commands you will need

所有 `go test` 都在 worktree 根执行；每条命令前先在同一个 shell 里设好公共环境。

| Purpose | Command | Expected on success |
|---|---|---|
| 一次性 worktree 准备（缺件才做） | 见下方代码块「worktree 准备」 | `pkg/gateway/dist/index.html` 等文件存在；`third_party/pdfium` / `third_party/libtokenizers` 是软链 |
| 14 条焦点用例（Step 1 红态与最终绿态都用它） | 见下方代码块 `MEM14` 那条 | 退出码按步骤（Step 1 红态 = 1；Step 3 之后 = 0）且 `grep -c '^--- PASS:'` 恰为 14、`! grep -q 'no tests to run'` |
| `pkg/memory` 整包回归 | `go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory` |
| SQLite 快照再生（Step 4） | `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` | `wrote 298 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json` |
| SQL 快照守卫（Step 4） | `go test -tags fts5 ./pkg/architecture -count=1 -run '^TestSQLiteStatementsUnchanged$' -v` | `--- PASS: TestSQLiteStatementsUnchanged`（恰 1 条） |
| 架构门禁整包（Step 4） | `go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture` |
| `pkg/run` 记忆相关 14 条 | 见下方代码块 `MEMRUN` 那条 | `grep -c '^--- PASS:'` 恰为 14、退出码 0 |
| `pkg/gateway` 与 `pkg/tui` 的 `Memor` 用例（重置入口的真实调用方） | `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` | 两个包都 `ok`（0 条 FAIL） |
| `pkg/run` 整包（很慢，约 110s） | `go test -tags fts5 ./pkg/run -count=1` | 见 Maintenance notes 与 STOP 6：基线树本身就有 5 条与记忆无关的既有失败（本机 root/沙箱环境下），其余全绿 |
| gofmt 核对 | 见下方代码块 | 无输出 |
| vet | `go vet -tags fts5 ./pkg/memory` | 无输出、退出码 0 |
| 漂移/收尾 | `git status --porcelain -- pkg/memory/store.go pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json` | 只出现 In scope 的文件（提交后为空） |

```bash
# worktree 准备（在派发方给的 worktree 根执行一次；MAIN_CHECKOUT 由派发简报给出，不要写死绝对路径）
export MAIN_CHECKOUT=<派发简报给出的主检出路径>
for dep in pdfium libtokenizers; do ln -sfn "$MAIN_CHECKOUT/third_party/$dep" "third_party/$dep"; done
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." "pkg/gateway/dist/"

# 公共环境前缀（每条 go 命令都在同一个 shell 里先设）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"

# 14 条焦点用例（Step 1 红态 / Step 3 之后绿态共用）
export MEM14='^TestResetLeavesThreadsIntact$|^TestResetCancelsInFlightStageOneExtraction$|^TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves$|^TestResetGlobalRecordsConsumptionEpoch$|^TestProjectResetDoesNotResurrectExtractedMemory$|^TestResetProjectExtractsOnlyMessagesAddedAfterTheReset$|^TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot$|^TestResetKeepsNoOutputConversationIncremental$|^TestResetStampsANoOutputJobWatermarkAtTheSession$|^TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange$|^TestGlobalResetDropsCandidatesNotRewrittenAfterIt$|^TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution$|^TestAllScopesResetDoesNotResurrectProjectMemory$|^TestAllScopesResetKeepsNoOutputConversationUpToDate$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14" > /tmp/p611-mem14.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p611-mem14.log        # 绿态期望 14
grep -q 'no tests to run' /tmp/p611-mem14.log || echo "no-tests-to-run=absent"

# pkg/run 记忆相关 14 条
export MEMRUN='^TestCitationToolResultsMergeOntoAssistantMessage$|^TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds$|^TestMemoryInstructionInjectsCaptureRulesWithoutStoredMemory$|^TestMemoryInstructionStaysByteStableWithinASession$|^TestMemoryInstructionStaysByteStableWhenTheFreezeIsRefused$|^TestMemoryInstructionSkipsCaptureOffTheMainThread$|^TestMemoryInstructionFollowsSettings$|^TestIsRootInteractiveSource$|^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$|^TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap$|^TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet$|^TestBackgroundMemoryRequestGivesUpWaitingEventually$|^TestConsolidateMemoryWorkspaceMirrorsTheNowContract$'
go test -tags fts5 ./pkg/run -count=1 -v -run "$MEMRUN" > /tmp/p611-run-memory.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p611-run-memory.log  # 期望 14

# gofmt 核对（6 个 In scope 的 .go 文件）
gofmt -l pkg/memory/store.go pkg/memory/storage.go pkg/memory/pipeline.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go
```

## Scope

**In scope**（只许修改这些文件，一个都不许多、一个都不许少）：

- `pkg/memory/store.go`
- `pkg/memory/storage.go`
- `pkg/memory/pipeline.go`
- `pkg/memory/store_test.go`
- `pkg/memory/jobs_test.go`
- `pkg/memory/pipeline_test.go`
- `pkg/architecture/testdata/sqlite_sql_snapshot.json`（**脚本再生，无回放块**：只在 Step 4 用官方脚本 `go run ./scripts/sqlite-sql-snapshot -out ...` 再生，不手改）

> 注：本计划改齐这 6 个 `.go` 文件 + 再生 1 个快照文件（回放块见 Step 1–Step 3：测试块 1–4、生产块 5–9）。`pkg/memory/jobs.go` 在派发清单里，但本计划**不需要改它**（认领/关闭 SQL 的语义靠 `store.go` 调它既有字面量完成）——所以它**不在**可写 In scope 清单里、Drift check 也不包含它；谁改它谁越界。
> `pkg/memory/storage.go` 是本轮评审后**加入** In scope 的（CR611-03 要求纪元 > 0 时只把晚于纪元的 `global_candidates.md` 写进 `promotion_candidates.md`，那只在 `syncGlobalPhase2Inputs` 里做得到）。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/memory/jobs.go`（只读参考，一行不动）。
- **兄弟计划 619（Wave 2）Depends on 611 并会继续改 `pkg/memory/storage.go`**：619 负责 `runStage2` 的执行环境隔离、`RunMemoryConsolidation` 的执行隔离——本计划**只**在 `storage.go` 加一个带纳秒下限的变体 `syncGlobalPhase2InputsSince`（2 参数版本原样保留、行为不变）并在 `pipeline.go` 的 `else` 分支用它 + 一个纯函数 `globalCandidatesChangedSince`；**不替 619 设计**，也不碰 `runStage2` 的工作区准备/心跳/consolidator 调用/`RunMemoryConsolidation` 相关任何代码。
- **兄弟计划 620**（本计划之后）：`pkg/memory/store.go` 的 `SetThreadMemoryMode`（一行不动，本计划只改包级 SQL 字面量 / `Reset` / `ResetScope` / 新增的 `resetStage1`）与 `pkg/gateway/memories_api.go`。
- `pkg/gateway/memories_api.go`、`pkg/tui/chat_slash.go`（两条 reset 入口只在 `Current state` 里作为只读依据引用；修在 `Store` 层一处同时治好它们）。
- `pkg/memory/control.go`（`Clear`）、`pkg/memory/workspace.go`、`pkg/memory/evidence.go`、`pkg/memory/scope.go`——一律不改。
- `pkg/state/schema.sql`、`pkg/state/schema_mysql.sql`、`pkg/state/schema_postgres.sql`、任何迁移/schema 版本文件——**零 schema 变更**（owner 红线；若你发现做不到零 schema 变更，按 STOP 4 停下来报告，绝不私自加未迁移的列/表）。
- `pkg/memory/instruction_test.go`（不在清单内）：它里面的 `TestStage1OutputsAndConsolidationAreTenantScoped` / `TestGlobalConsolidationConsolidatesCandidatesFromEveryProject` 必须**不改也绿**（Step 3、Step 5 会跑整包验证），它的 `syncGlobalPhase2Inputs(roots, global.MemoryRoot)` 2 参数调用点因此**不许被改签名**。
- 任何前端/VS Code 文件。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(memory): keep extraction watermarks across memory reset so forgotten memories stay forgotten`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。本计划改了 SQLite 字面量，**必须**在同一提交里带上 Step 4 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git rev-parse --short HEAD        # 期望 7d193fea（按派发简报的基线）
git status --porcelain -- pkg/memory/store.go pkg/memory/storage.go pkg/memory/pipeline.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json   # 期望空
# 位置锚点（内容锚点以 Current state 的摘录为准；行号只作参考）
grep -c '^func (s \*Store) Reset(ctx context.Context) error {' pkg/memory/store.go                  # 期望 1
grep -c '^func (s \*Store) ResetScope(ctx context.Context, scope Scope) error {' pkg/memory/store.go  # 期望 1
grep -c '^func (p \*Pipeline) runStage2' pkg/memory/pipeline.go                                        # 期望 1
grep -c 'syncGlobalPhase2Inputs(p.Roots, root.MemoryRoot)' pkg/memory/pipeline.go                      # 期望 1
grep -c '^func syncGlobalPhase2Inputs' pkg/memory/storage.go                                           # 期望 1
grep -rn 'syncGlobalPhase2Inputs' --include=*.go . | wc -l                                             # 期望 4（storage.go 注释 1 + 定义 1 + pipeline.go:499 + instruction_test.go:526）
grep -c 'memStage1CountSQL = dbx.SQL{' pkg/memory/store.go                                             # 期望 1
grep -c 'memScopeThreadsSQL' pkg/memory/store.go                                                       # 期望 2（声明 1 + 使用 1）
grep -rn 'ResetScope(' --include=*.go pkg/ | grep -v _test | wc -l                                     # 期望 4（定义 store.go:693 + tui:1548、tui:1553、gateway:132）
grep -rn '\.Reset(ctx)' --include=*.go pkg/ | grep -v _test | wc -l                                    # 期望 1（tui:1560；gateway 的 s.MemoryStore.Reset(ctx) 在 :155）
grep -c 'maybeLaunchMemoryStartup' pkg/run/supervisor.go                                               # 期望 4（调用 :252、:296 + 注释 1 + 定义 :400）
grep -c 'memScopeThreadsSQL\|memScopeDeleteSQL\|memStage1AgentDeleteSQL\|memJobKindsDeleteSQL' pkg/memory/store.go   # 期望 8（4 个各声明 1 + 使用 1）
```

期望输出就是上面每行 `# 期望` 的数字（作者已在基线树实跑核对）。任何一条不是期望值，或 `Current state` 摘录与文件内容不符 → `STOP 1`。

### Step 1: 新增回归测试并更新旧断言（此步不改生产代码，必须先红；本步结束后累计补丁块数 = 4）

本步四个补丁块（块 1 `store_test.go` 旧断言更新、块 2 `jobs_test.go` 三条新测试、块 3 `pipeline_test.go` 五个新测试 + 两个测试夹具、块 4 `pipeline_test.go` 再补五个新测试 + 一个消息行 helper）**只动测试**，生产代码仍是基线行为，所以新增/更新的 14 条用例在本步结束时**必须红**（断言失败，不是编译失败）。块 4 必须排在块 3 之后（它锚在块 3 最后一个测试的结尾上）。

块 1：`store_test.go` 的 `TestResetLeavesThreadsIntact` 把「stage1 行数必须为 0」换成新语义的两条断言（非空载荷行为 0、保留游标行 1）——这是**同步新契约的断言更新**，不是放宽缺陷断言：它仍然钉「重置后没有已抽取载荷、没有 consolidate job 行、会话原封不动」并额外钉「游标行留着」。

<!-- EDIT pkg/memory/store_test.go -->
Find:
```go
	var threadCount, outputCount, jobCount int
	for query, destination := range map[string]*int{
		`SELECT COUNT(*) FROM fb_sessions WHERE id='thread'`: &threadCount,
		`SELECT COUNT(*) FROM fb_memory_stage1_outputs`:      &outputCount,
		`SELECT COUNT(*) FROM fb_memory_jobs`:                &jobCount,
	} {
		if err := store.DB.QueryRowContext(ctx, query).Scan(destination); err != nil {
			t.Fatal(err)
		}
	}
	if threadCount != 1 || outputCount != 0 || jobCount != 0 {
		t.Fatalf("threads=%d outputs=%d jobs=%d", threadCount, outputCount, jobCount)
	}
```
Replace:
```go
	count := func(query string) int {
		var n int
		if err := store.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if threads := count(`SELECT COUNT(*) FROM fb_sessions WHERE id='thread'`); threads != 1 {
		t.Fatalf("threads=%d, want the session left intact", threads)
	}
	if payloads := count(`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>''`); payloads != 0 {
		t.Fatalf("stage-one rows with extracted payload=%d, want none left", payloads)
	}
	if jobs := count(`SELECT COUNT(*) FROM fb_memory_jobs`); jobs != 0 {
		t.Fatalf("memory jobs=%d, want none left", jobs)
	}
	if cursors := count(`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND last_message_row_id IS NOT NULL`); cursors != 1 {
		t.Fatalf("stage-one rows keeping a transcript cursor=%d, want the reset row to keep it", cursors)
	}
```

块 2：`jobs_test.go` 追加三条新测试（`TestResetCancelsInFlightStageOneExtraction`、`TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`、`TestResetGlobalRecordsConsumptionEpoch`），不新增 import（`context`/`time`/`testing` 已在文件里；断言一律用裸 SQL 扫进 `string`/`int64`，不引入 `database/sql`）。

> `TestResetCancelsInFlightStageOneExtraction` 的最后一条断言钉「重置后没有**已抽取载荷**」而不是「没有行」：新契约下重置给「有 job 行、没有 stage1 行」的会话补插一条**零载荷**游标行，所以行数可以是 1，但载荷必须为空。这是按新事实更正既有断言（同一批里 `TestResetLeavesThreadsIntact` 同理），不是放宽缺陷断言——它在红态仍然红在更前面的「在飞抽取写回了」那条上。

<!-- EDIT pkg/memory/jobs_test.go -->
Find:
```go
	if len(claims) != 1 || claims[0].Thread.ThreadID != "coding-thread" {
		t.Fatalf("claims = %#v, want only the ordinary conversation", claims)
	}
}
```
Replace:
```go
	if len(claims) != 1 || claims[0].Thread.ThreadID != "coding-thread" {
		t.Fatalf("claims = %#v, want only the ordinary conversation", claims)
	}
}

// TestResetCancelsInFlightStageOneExtraction pins the reset boundary against an
// extraction that was already running when the reset landed (F11): clearing
// the job's ownership token is what makes the completion that arrives after
// the reset write nothing, and the job's watermark keeps the conversation
// consumed up to the reset instead of handing it back as a fresh full
// extraction.
func TestResetCancelsInFlightStageOneExtraction(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	outcome, token, err := store.TryClaimStage1Job(ctx, "thread", now-8*3600, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	if err := store.ResetScope(ctx, Scope{Kind: ScopeProject, Key: testProjectKey}); err != nil {
		t.Fatal(err)
	}
	updated, err := store.MarkStage1Succeeded(ctx, "thread", testProjectKey, token, now-8*3600, "raw", "summary", nil, 1)
	if err != nil || updated {
		t.Fatalf("an extraction in flight completed after the reset: updated=%v err=%v", updated, err)
	}
	outcome, _, err = store.TryClaimStage1Job(ctx, "thread", now-8*3600, 3600, 2)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != Stage1UpToDate {
		t.Fatalf("claim after the reset = %q, want up to date", outcome)
	}
	var payloads int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 0 {
		t.Fatalf("the cancelled extraction wrote extracted memory after the reset: %d rows", payloads)
	}
}

// TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves pins the other half of
// that boundary: a stage-1 row names the project it belongs to, so the job that
// extracted it is closed together with the row the reset empties — even when
// the conversation's cwd no longer resolves to that project. Leaving the job
// owned would let an extraction still in flight write the forgotten memory
// back after the reset. The conversation whose stage-1 row belongs to another
// project is left alone: its cwd now resolving to the project being reset is
// not a reason to close another project's job.
func TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	now := time.Now().Unix()
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	// This conversation's cwd is the test project's, but its stage-1 row was
	// extracted under another project.
	insertMemoryThread(t, store, "other-project-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 8*3600, RawMemory: "raw", RolloutSummary: "summary"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertStage1Output(ctx, Stage1Output{ThreadID: "other-project-thread", ProjectKey: ProjectKey("/work/other"), SourceUpdatedAt: now - 8*3600, RawMemory: "other raw", RolloutSummary: "other summary"}); err != nil {
		t.Fatal(err)
	}
	outcome, token, err := store.TryClaimStage1Job(ctx, "thread", now-8*3600+1, 3600, 2)
	if err != nil || outcome != Stage1Claimed {
		t.Fatalf("claim=%q err=%v", outcome, err)
	}
	otherOutcome, otherToken, err := store.TryClaimStage1Job(ctx, "other-project-thread", now-8*3600+1, 3600, 2)
	if err != nil || otherOutcome != Stage1Claimed {
		t.Fatalf("other project claim=%q err=%v", otherOutcome, err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET cwd='' WHERE id='thread'`); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, Scope{Kind: ScopeProject, Key: testProjectKey}); err != nil {
		t.Fatal(err)
	}
	var status, ownership string
	var leaseUntil int64
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status, COALESCE(ownership_token,''), COALESCE(lease_until,0) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindStage1, "thread", store.AgentID()).Scan(&status, &ownership, &leaseUntil); err != nil {
		t.Fatalf("the reset dropped the stage-one job row: %v", err)
	}
	if status != jobStatusDone || ownership != "" || leaseUntil != 0 {
		t.Fatalf("stage-one job after reset = status=%q ownership=%q lease_until=%d, want a closed, unowned row", status, ownership, leaseUntil)
	}
	updated, err := store.MarkStage1Succeeded(ctx, "thread", testProjectKey, token, now-8*3600+1, "raw again", "summary", nil, 2)
	if err != nil || updated {
		t.Fatalf("an extraction in flight completed after the reset: updated=%v err=%v", updated, err)
	}
	var payloads int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 0 {
		t.Fatalf("the reset left extracted payload on the stage-one row: %d rows", payloads)
	}
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status, COALESCE(ownership_token,'') FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindStage1, "other-project-thread", store.AgentID()).Scan(&status, &ownership); err != nil {
		t.Fatalf("the reset dropped another project's stage-one job row: %v", err)
	}
	if status != jobStatusRunning || ownership != otherToken {
		t.Fatalf("another project's stage-one job after the reset = status=%q ownership=%q, want the running row left alone", status, ownership)
	}
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE thread_id='other-project-thread' AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`).Scan(&payloads); err != nil {
		t.Fatal(err)
	}
	if payloads != 1 {
		t.Fatalf("the reset emptied another project's stage-one payload: %d rows", payloads)
	}
}

// TestResetGlobalRecordsConsumptionEpoch pins where a global reset records when
// it happened (F11): the global scope's own job row, closed and stamped with
// the reset instant as its input watermark, so the next global pass has a
// baseline to compare the projects' surviving candidates against. Deleting the
// row instead is what let the next startup resubmit them. The instant is
// recorded in nanoseconds — the resolution the candidates' modification times
// are compared at — while the row's own finish time stays in seconds.
func TestResetGlobalRecordsConsumptionEpoch(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	claim, err := store.TryClaimGlobalPhase2(ctx, GlobalScope())
	if err != nil || claim.Outcome != Phase2Claimed {
		t.Fatalf("setup claim=%#v err=%v", claim, err)
	}
	if updated, err := store.MarkGlobalPhase2Succeeded(ctx, GlobalScope(), claim.OwnershipToken, 0, nil); err != nil || !updated {
		t.Fatalf("setup success updated=%v err=%v", updated, err)
	}
	before, beforeNanos := time.Now().Unix(), time.Now().UnixNano()
	if err := store.ResetScope(ctx, GlobalScope()); err != nil {
		t.Fatal(err)
	}
	var status string
	var inputWatermark, finishedAt, leaseUntil int64
	var ownership string
	if err := store.DB.QueryRowContext(ctx,
		`SELECT status,COALESCE(input_watermark,0),COALESCE(finished_at,0),COALESCE(lease_until,0),COALESCE(ownership_token,'')
		FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(store.AgentID(), GlobalScope()), store.AgentID()).
		Scan(&status, &inputWatermark, &finishedAt, &leaseUntil, &ownership); err != nil {
		t.Fatalf("the global reset dropped the consolidation job row: %v", err)
	}
	now, nowNanos := time.Now().Unix(), time.Now().UnixNano()
	if status != jobStatusDone || inputWatermark < beforeNanos || inputWatermark > nowNanos {
		t.Fatalf("global job after reset = status=%q input_watermark=%d, want a done row stamped with the reset instant in nanoseconds (%d..%d)", status, inputWatermark, beforeNanos, nowNanos)
	}
	if finishedAt < before || finishedAt > now || leaseUntil != 0 || ownership != "" {
		t.Fatalf("global job after reset = finished_at=%d lease_until=%d ownership=%q, want a closed, unowned row", finishedAt, leaseUntil, ownership)
	}
}
```

块 3：`pipeline_test.go` 追加测试夹具（`markerConsolidator`、`ageGlobalConsolidationJob`）与五条真实 `Pipeline.Run` 回归测试（`TestProjectResetDoesNotResurrectExtractedMemory`、`TestResetProjectExtractsOnlyMessagesAddedAfterTheReset`、`TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange`、`TestAllScopesResetDoesNotResurrectProjectMemory`、`TestAllScopesResetKeepsNoOutputConversationUpToDate`），不新增 import（`os`/`path/filepath`/`strings`/`sync`/`context`/`time`/`appcfg`/`llm` 已在文件里）。

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
	row := setup.stage1Row(t)
	if row.RawMemory != "kept raw" || row.RolloutSummary != "kept summary" {
		t.Fatalf("an empty merge result replaced the accumulated row: %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("cursor after the empty merge = %#v, want 2", row.LastMessageRowID)
	}
}
```
Replace:
```go
	row := setup.stage1Row(t)
	if row.RawMemory != "kept raw" || row.RolloutSummary != "kept summary" {
		t.Fatalf("an empty merge result replaced the accumulated row: %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("cursor after the empty merge = %#v, want 2", row.LastMessageRowID)
	}
}

// markerConsolidator writes a scope's consolidated artifacts the way a real
// pass does: MEMORY.md carries the body of whatever generated input the pass
// was handed (raw_memories.md for a project scope, promotion_candidates.md for
// the global one), so any pass over stale input leaves that input's marker
// text in the scope's stored memory.
type markerConsolidator struct {
	mu    sync.Mutex
	calls int
}

func (c *markerConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	body := "# Memory\n\n"
	for _, name := range []string{"raw_memories.md", promotionCandidatesFileName} {
		data, err := os.ReadFile(filepath.Join(root.MemoryRoot, name))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		body += string(data)
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte(body), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User Profile\n\n- consolidated\n"), 0o644)
}

func (c *markerConsolidator) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// ageGlobalConsolidationJob moves the global consolidation job's finish into
// the past, beyond the cooldown a claim enforces, so the next pass is genuinely
// claimable: what has to hold a reset's old candidates back is the reset's
// baseline, not the cooldown.
func ageGlobalConsolidationJob(t *testing.T, store *Store) {
	t.Helper()
	agentID := store.AgentID()
	if _, err := store.DB.ExecContext(context.Background(),
		`UPDATE fb_memory_jobs SET finished_at=? WHERE kind=? AND job_key=? AND agent_id=?`,
		time.Now().Unix()-phase2CooldownSeconds-60, JobKindConsolidate, consolidateJobKey(agentID, GlobalScope()), agentID); err != nil {
		t.Fatal(err)
	}
}

// TestProjectResetDoesNotResurrectExtractedMemory is the F11 regression: a
// project reset must forget the project's memory for good. The conversations
// it had already extracted are not handed back to the next startup as fresh
// candidates whose whole history is read again — which wrote the deleted
// memory straight back through the same run's consolidation pass.
func TestProjectResetDoesNotResurrectExtractedMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: this user always wants tabs OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user always wants tabs OLD-PREFERENCE-MARKER","rollout_summary":"summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)
	memoryPath := filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("setup: the first pass did not store the extracted memory: %v %q", err, data)
	}
	if model.calls != 1 || consolidator.callCount() != 1 {
		t.Fatalf("setup: extraction calls=%d consolidation calls=%d, want one of each", model.calls, consolidator.callCount())
	}

	// The reset pair every surface runs: the store rows first, then the
	// scope's memory folder.
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the reset left the memory file behind: %v", err)
	}

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the reset project's memory file was written again after the next startup:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset project's conversation was claimed for extraction again: model calls = %d, want the first pass only", model.calls)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the reset project was consolidated again: consolidator calls = %d, want the first pass only", consolidator.callCount())
	}
	row, found, err := store.Stage1OutputForThread(ctx, "old-thread")
	if err != nil || !found {
		t.Fatalf("stage-one row found=%v err=%v", found, err)
	}
	if row.RawMemory != "" || row.RolloutSummary != "" {
		t.Fatalf("the reset kept extracted payload: %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("the reset lost the transcript cursor: %#v", row.LastMessageRowID)
	}
}

// TestResetProjectExtractsOnlyMessagesAddedAfterTheReset pins the positive
// half of the same boundary: the reset forgets what was said before it, not
// the conversation itself. A message added after the reset is extracted from
// the cursor the reset kept, so the request carries nothing from the dropped
// history.
func TestResetProjectExtractsOnlyMessagesAddedAfterTheReset(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"OLD-PREFERENCE-MARKER","rollout_summary":"old summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	// The user says something new in the reset conversation, seven hours ago:
	// newer than the cursor the reset kept, and idle long enough to be claimed
	// again.
	source.messages = append(source.messages, llm.UserMessage(llm.Text("actually I now prefer NEW-PREFERENCE-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user now prefers NEW-PREFERENCE-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the first pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset re-read the forgotten history:\n%s", second)
	}
	if !strings.Contains(second, "NEW-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 2 {
		t.Fatalf("read cursors = %v, want a full first read then one after row 2", got)
	}
	row, found, err := store.Stage1OutputForThread(ctx, "old-thread")
	if err != nil || !found {
		t.Fatalf("stage-one row found=%v err=%v", found, err)
	}
	if !strings.Contains(row.RawMemory, "NEW-PREFERENCE-MARKER") || strings.Contains(row.RawMemory, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("stage-one row after the reset's next pass = %#v", row)
	}
	if !row.LastMessageRowID.Valid || row.LastMessageRowID.Int64 != 3 {
		t.Fatalf("cursor after the reset's next pass = %#v, want 3", row.LastMessageRowID)
	}
	memory, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md"))
	if err != nil {
		t.Fatalf("the new memory was not consolidated: %v", err)
	}
	if !strings.Contains(string(memory), "NEW-PREFERENCE-MARKER") || strings.Contains(string(memory), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("consolidated memory after the reset =\n%s", memory)
	}
}

// TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange pins the
// global reset boundary: the candidates the surviving projects still assert
// were on disk when the reset landed and must not rebuild the global memory
// that was just cleared. Only a candidate written after the reset is new input
// for the next global pass.
func TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	if err := os.MkdirAll(alpha.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	candidatesPath := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- always run tests before saying you are done OLD-CANDIDATE-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(candidatesPath, old, old); err != nil {
		t.Fatal(err)
	}
	consolidator := &markerConsolidator{}
	// SessionProjectKey is empty: this pipeline consolidates the agent's global
	// scope only.
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalScope := GlobalScope()
	globalRoot := roots.Scope(globalScope)
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	// Before any reset the candidate is real input: the global pass folds it
	// into the scope's artifacts.
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("setup: global consolidator calls = %d, want the pass over the project's candidate", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-CANDIDATE-MARKER") {
		t.Fatalf("setup: the global pass did not store the candidate: %v %q", err, data)
	}

	// The global reset pair: the store rows first, then the global memory
	// folder.
	if err := store.ResetScope(ctx, globalScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the global reset left the memory file behind: %v", err)
	}
	ageGlobalConsolidationJob(t, store)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the global reset's memory came back from the surviving candidates:\n%s", data)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the surviving candidates were consolidated again: calls = %d, want the pass before the reset only", consolidator.callCount())
	}
	// The epoch gate is what keeps this pass away from the sync entirely.
	// syncGlobalPhase2InputsSince writes promotion_candidates.md (an explicit
	// "No project currently asserts a cross-project candidate." body) whether
	// or not it found anything, so a pass that gate had let through would leave
	// the file behind even with nothing new to promote.
	if _, err := os.Stat(filepath.Join(globalRoot.MemoryRoot, promotionCandidatesFileName)); !os.IsNotExist(err) {
		t.Fatalf("a global pass with no new candidate still wrote %s: stat err=%v", promotionCandidatesFileName, err)
	}

	// A project consolidating after the reset writes its candidates again:
	// that is new input, and the next global pass folds it in.
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- answer in Chinese NEW-CANDIDATE-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := time.Now().Add(time.Minute)
	if err := os.Chtimes(candidatesPath, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("a candidate written after the global reset did not trigger consolidation: calls = %d, want 2", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "NEW-CANDIDATE-MARKER") {
		t.Fatalf("the new candidate did not reach the global memory: %v %q", err, data)
	}
}

// TestAllScopesResetDoesNotResurrectProjectMemory runs the same reset across
// every scope the way the "all" entry points do: the agent's store rows, then
// every scope's memory folder. No conversation is extracted again and no
// scope's memory is rewritten from what the reset dropped.
func TestAllScopesResetDoesNotResurrectProjectMemory(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user always wants tabs OLD-PREFERENCE-MARKER","rollout_summary":"summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	memoryPath := filepath.Join(roots.Scope(Scope{Kind: ScopeProject, Key: testProjectKey}).MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "OLD-PREFERENCE-MARKER") {
		t.Fatalf("setup: the first pass did not store the extracted memory: %v %q", err, data)
	}

	if err := store.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Clear(roots.Scope(GlobalScope())); err != nil {
		t.Fatal(err)
	}
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range scopes {
		if err := Clear(roots.Scope(scope)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(memoryPath); !os.IsNotExist(err) {
		t.Fatalf("setup: the all-scope reset left the memory file behind: %v", err)
	}

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the all-scope reset's forgotten memory came back after the next startup:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the all-scope reset's conversation was claimed for extraction again: model calls = %d, want the first pass only", model.calls)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("the all-scope reset was consolidated again: consolidator calls = %d, want the first pass only", consolidator.callCount())
	}
}

// TestAllScopesResetKeepsNoOutputConversationUpToDate pins the other half of
// the consumed watermark (F11): a conversation whose extraction produced no
// stage-1 row at all is held only by its stage-1 job's watermark. The
// all-scope reset must keep that row — deleting it handed the conversation
// back to the next startup, which read its whole history again and produced
// the memory the reset had just cleared.
func TestAllScopesResetKeepsNoOutputConversationUpToDate(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-8*3600)
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("setup: extraction calls = %d, want the pass that produced no output", model.calls)
	}
	if _, found, err := store.Stage1OutputForThread(ctx, "quiet-thread"); err != nil || found {
		t.Fatalf("setup: a no-output pass left a stage-one row: found=%v err=%v", found, err)
	}

	if err := store.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if err := Clear(roots.Scope(GlobalScope())); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	// A re-claim would now produce a memory, which is what makes the claim
	// visible in the project's files.
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"QUIET-REVIVED-MARKER","rollout_summary":"revived summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
}
```

块 4：`pipeline_test.go` 再接在块 3 最后一个测试（`TestAllScopesResetKeepsNoOutputConversationUpToDate`）的结尾上，追加消息行 helper `appendStoredTurn` 与五条新回归测试：`TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot`（游标滞后）、`TestResetKeepsNoOutputConversationIncremental`（无输出会话缺行）、`TestResetStampsANoOutputJobWatermarkAtTheSession`（无输出会话水位只抬到认领水位）、`TestGlobalResetDropsCandidatesNotRewrittenAfterIt`（全局纪元放行后仍混入旧候选）、`TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution`（纪元秒截断）。同样不新增 import。

> `appendStoredTurn` 是纯 SQL 插 `fb_messages` 行：重置推进游标读的是真实 SQL（`COALESCE(MAX(id),0) ... visibility='visible'`），而 `recordingTranscriptSource` 是假 transcript 不写库，所以凡断言游标的用例都要把消息行同步写进测试库（假 transcript 的消息顺序与之一一对应，第 i 条消息的行号 = `i+1`）。

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
}
```
Replace:
```go
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
}

// appendStoredTurn writes one transcript row for a thread the pipeline reads, so
// the reset's cursor query sees the ids a real conversation has: the test's
// transcript source serves the messages, the state database holds their rows.
func appendStoredTurn(t *testing.T, store *Store, threadID, role, text string) {
	t.Helper()
	if _, err := store.DB.ExecContext(context.Background(),
		`INSERT INTO fb_messages(session_id,role,content,created_at) VALUES(?,?,?,?)`,
		threadID, role, text, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
}

// TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot pins the edge of the
// kept cursor: a message that arrived after the extraction last read the
// transcript but before the reset is part of the history the reset forgets, so
// the row the reset keeps must move its cursor past it. A cursor left where the
// last extraction stopped hands that message to the next pass, which writes it
// back into the memory the reset just cleared.
func TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "old-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "old-thread", "user", "remember: OLD-PREFERENCE-MARKER")
	appendStoredTurn(t, store, "old-thread", "assistant", "noted")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("remember: OLD-PREFERENCE-MARKER")),
		llm.AssistantMessage([]llm.ContentPart{llm.Text("noted")}),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"OLD-PREFERENCE-MARKER","rollout_summary":"old summary","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if row, found, err := store.Stage1OutputForThread(ctx, "old-thread"); err != nil || !found || row.LastMessageRowID.Int64 != 2 {
		t.Fatalf("setup: stage-one row found=%v cursor=%#v err=%v, want a read up to row 2", found, row.LastMessageRowID, err)
	}

	// A turn the extraction had not read yet, and then the reset.
	appendStoredTurn(t, store, "old-thread", "user", "UNREAD-BEFORE-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("UNREAD-BEFORE-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-8*3600); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	appendStoredTurn(t, store, "old-thread", "user", "AFTER-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("AFTER-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='old-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user now prefers AFTER-RESET-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the first pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "UNREAD-BEFORE-RESET-MARKER") || strings.Contains(second, "OLD-PREFERENCE-MARKER") {
		t.Fatalf("the pass after the reset re-read history from before the reset:\n%s", second)
	}
	if !strings.Contains(second, "AFTER-RESET-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 3 {
		t.Fatalf("read cursors = %v, want a full first read then one after the reset cursor of row 3", got)
	}
}

// TestResetKeepsNoOutputConversationIncremental pins the conversation whose
// extraction produced nothing at all: MarkStage1SucceededNoOutput deletes its
// stage-1 row and leaves the job row as its only watermark. The reset must give
// it the same cursor row it keeps for the others — without one the next claim
// sees no cursor and reads the whole forgotten history.
func TestResetKeepsNoOutputConversationIncremental(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "quiet-thread", "user", "a one-off question about OLD-TRANSCRIPT-MARKER")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := store.Stage1OutputForThread(ctx, "quiet-thread"); err != nil || found {
		t.Fatalf("setup: a no-output pass left a stage-one row: found=%v err=%v", found, err)
	}

	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}

	// One message after the reset: the pass it triggers must read that message
	// and nothing from the history the reset forgot.
	appendStoredTurn(t, store, "quiet-thread", "user", "and now this: NEW-QUIET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("and now this: NEW-QUIET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='quiet-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"the user said NEW-QUIET-MARKER","rollout_summary":"new summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if len(model.inputs) != 2 {
		t.Fatalf("extraction inputs = %d, want the no-output pass and the one after the reset", len(model.inputs))
	}
	second := model.inputs[1]
	if strings.Contains(second, "OLD-TRANSCRIPT-MARKER") {
		t.Fatalf("the pass after the reset re-read the forgotten history:\n%s", second)
	}
	if !strings.Contains(second, "NEW-QUIET-MARKER") {
		t.Fatalf("the pass after the reset did not read the new message:\n%s", second)
	}
	if got := source.cursors; len(got) != 2 || got[1] != 1 {
		t.Fatalf("read cursors = %v, want a full first read then one after the reset cursor of row 1", got)
	}
}

// TestResetStampsANoOutputJobWatermarkAtTheSession pins the other half of that
// conversation's watermark: what a reset raises is the session's current
// updated_at, not the watermark the pass was claimed at. A turn that arrived
// after the claim would otherwise read as unread work and the conversation
// would be extracted again — whole — right after the reset.
func TestResetStampsANoOutputJobWatermarkAtTheSession(t *testing.T) {
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "quiet-thread", ThreadMemoryEnabled, SessionSourceTUI, now-9*3600)
	appendStoredTurn(t, store, "quiet-thread", "user", "a one-off question about OLD-TRANSCRIPT-MARKER")
	source := &recordingTranscriptSource{messages: []llm.Message{
		llm.UserMessage(llm.Text("a one-off question about OLD-TRANSCRIPT-MARKER")),
	}}
	model := &countingStructuredLLM{message: llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"","rollout_summary":"","rollout_slug":null}`)})}
	consolidator := &markerConsolidator{}
	roots := testRoots(t)
	pipeline := &Pipeline{Store: store, Roots: roots, Transcripts: source, ExtractLLM: model, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: testProjectKey}
	projectScope := Scope{Kind: ScopeProject, Key: testProjectKey}
	projectRoot := roots.Scope(projectScope)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("setup: extraction calls = %d, want the pass that produced no output", model.calls)
	}

	// A turn arrived after that pass, before the reset: the conversation's
	// updated_at is now ahead of every watermark the pass left behind.
	appendStoredTurn(t, store, "quiet-thread", "user", "ANOTHER-BEFORE-THE-RESET-MARKER")
	source.messages = append(source.messages, llm.UserMessage(llm.Text("ANOTHER-BEFORE-THE-RESET-MARKER")))
	if _, err := store.DB.ExecContext(ctx, `UPDATE fb_sessions SET updated_at=? WHERE id='quiet-thread'`, now-7*3600); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetScope(ctx, projectScope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(projectRoot); err != nil {
		t.Fatal(err)
	}
	// A re-claim would now produce a memory, which is what makes the claim
	// visible in the project's files.
	model.message = llm.AssistantMessage([]llm.ContentPart{llm.Text(
		`{"raw_memory":"QUIET-REVIVED-MARKER","rollout_summary":"revived summary","rollout_slug":null}`)})

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if model.calls != 1 {
		t.Fatalf("the reset conversation was claimed for extraction again: model calls = %d, want the no-output pass only", model.calls)
	}
	if data, err := os.ReadFile(filepath.Join(projectRoot.MemoryRoot, "MEMORY.md")); err == nil {
		t.Fatalf("the reset conversation's history was extracted again after the reset:\n%s", data)
	}
}

// TestGlobalResetDropsCandidatesNotRewrittenAfterIt pins the same boundary
// across two projects: the pass a reset epoch lets through must still not pull
// in a project that has not asserted its candidates since the reset. That
// project's candidate was part of what the reset consumed, and folding it back
// in would rebuild the global memory the reset cleared.
func TestGlobalResetDropsCandidatesNotRewrittenAfterIt(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	beta := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-beta"})
	for _, root := range []Root{alpha, beta} {
		if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeCandidates := func(path, marker string, mod time.Time) {
		t.Helper()
		if err := os.WriteFile(path, []byte("v1\n\n## Candidates\n\n- "+marker+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	alphaCandidates := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	betaCandidates := filepath.Join(beta.MemoryRoot, globalCandidatesFileName)
	written := time.Now().Add(-2 * time.Hour)
	writeCandidates(alphaCandidates, "always prefer tabs ALPHA-OLD-CAND-MARKER", written)
	writeCandidates(betaCandidates, "always run tests BETA-OLD-CAND-MARKER", written)

	consolidator := &markerConsolidator{}
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalRoot := roots.Scope(GlobalScope())
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(memoryPath); err != nil ||
		!strings.Contains(string(data), "ALPHA-OLD-CAND-MARKER") || !strings.Contains(string(data), "BETA-OLD-CAND-MARKER") {
		t.Fatalf("setup: the first global pass did not promote both projects' candidates: %v %q", err, data)
	}

	if err := store.ResetScope(ctx, GlobalScope()); err != nil {
		t.Fatal(err)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}
	// Only beta asserts a candidate again after the reset. Alpha's file is
	// still on disk, untouched, and was already part of what the reset
	// consumed.
	writeCandidates(betaCandidates, "always run tests BETA-NEW-CAND-MARKER", time.Now().Add(time.Minute))
	ageGlobalConsolidationJob(t, store)

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("global consolidator calls = %d, want the pass over the candidates rewritten after the reset", consolidator.callCount())
	}
	promoted, err := os.ReadFile(filepath.Join(globalRoot.MemoryRoot, promotionCandidatesFileName))
	if err != nil {
		t.Fatalf("the global pass did not gather its input: %v", err)
	}
	if !strings.Contains(string(promoted), "BETA-NEW-CAND-MARKER") {
		t.Fatalf("the candidates rewritten after the reset are missing:\n%s", promoted)
	}
	if strings.Contains(string(promoted), "ALPHA-OLD-CAND-MARKER") {
		t.Fatalf("a candidate alpha never rewrote after the reset was gathered again:\n%s", promoted)
	}
	data, err := os.ReadFile(memoryPath)
	if err != nil {
		t.Fatalf("the global memory was not rewritten: %v", err)
	}
	if !strings.Contains(string(data), "BETA-NEW-CAND-MARKER") {
		t.Fatalf("the candidates rewritten after the reset did not reach the global memory:\n%s", data)
	}
	if strings.Contains(string(data), "ALPHA-OLD-CAND-MARKER") {
		t.Fatalf("the candidate alpha never rewrote came back into the global memory:\n%s", data)
	}
}

// TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution pins the
// resolution of the reset's epoch: a candidate file written in the same second
// as the reset but before it is still part of what the reset consumed. An epoch
// stored in whole seconds cannot tell the two apart — every candidate of that
// second looks newer — and the reset's cleared memory is rebuilt from them.
func TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	roots := testRoots(t)
	alpha := roots.Scope(Scope{Kind: ScopeProject, Key: "-work-alpha"})
	if err := os.MkdirAll(alpha.MemoryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	candidatesPath := filepath.Join(alpha.MemoryRoot, globalCandidatesFileName)
	if err := os.WriteFile(candidatesPath,
		[]byte("v1\n\n## Candidates\n\n- always prefer tabs SAME-SECOND-CAND-MARKER\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(candidatesPath, old, old); err != nil {
		t.Fatal(err)
	}
	consolidator := &markerConsolidator{}
	pipeline := &Pipeline{Store: store, Roots: roots, Consolidator: consolidator, Cfg: &appcfg.Root{}}
	globalRoot := roots.Scope(GlobalScope())
	memoryPath := filepath.Join(globalRoot.MemoryRoot, "MEMORY.md")

	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("setup: global consolidator calls = %d, want the pass over the project's candidate", consolidator.callCount())
	}

	// The reset instant is what the global job records. A reset landing exactly
	// on a second boundary cannot tell a second from a nanosecond apart, so
	// take the next instant that carries a fraction.
	var epoch int64
	for attempt := 0; attempt < 8; attempt++ {
		if err := store.ResetScope(ctx, GlobalScope()); err != nil {
			t.Fatal(err)
		}
		if err := store.DB.QueryRowContext(ctx,
			`SELECT COALESCE(input_watermark,0) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
			JobKindConsolidate, consolidateJobKey(store.AgentID(), GlobalScope()), store.AgentID()).Scan(&epoch); err != nil {
			t.Fatalf("the reset dropped the global job's row: %v", err)
		}
		if epoch%int64(time.Second) != 0 {
			break
		}
	}
	nowNanos := time.Now().UnixNano()
	if epoch < nowNanos-int64(time.Minute) || epoch > nowNanos {
		t.Fatalf("the reset recorded input_watermark=%d, want the instant it happened at in nanoseconds (%d)", epoch, nowNanos)
	}
	if epoch%int64(time.Second) == 0 {
		t.Fatalf("the reset instant landed on a second boundary, so the two resolutions cannot be told apart: epoch=%d", epoch)
	}
	if err := Clear(globalRoot); err != nil {
		t.Fatal(err)
	}

	// One nanosecond before the reset: consumed, so the pass must not run.
	stale := time.Unix(0, epoch-1)
	if err := os.Chtimes(candidatesPath, stale, stale); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("a candidate written one nanosecond before the reset was treated as new input: calls = %d, want the pass before the reset only", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err == nil {
		t.Fatalf("the global memory was rebuilt from a candidate written before the reset:\n%s", data)
	}

	// One nanosecond after it: new input.
	fresh := time.Unix(0, epoch+1)
	if err := os.Chtimes(candidatesPath, fresh, fresh); err != nil {
		t.Fatal(err)
	}
	ageGlobalConsolidationJob(t, store)
	if err := pipeline.Run(ctx, "current"); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 2 {
		t.Fatalf("a candidate written one nanosecond after the reset was not new input: calls = %d, want 2", consolidator.callCount())
	}
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "SAME-SECOND-CAND-MARKER") {
		t.Fatalf("the candidate written after the reset did not reach the global memory: %v %q", err, data)
	}
}
```

**Verify（本步结束时必须红）**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 FOREBRAIN_HOME="$(mktemp -d)"
export MEM14='^TestResetLeavesThreadsIntact$|^TestResetCancelsInFlightStageOneExtraction$|^TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves$|^TestResetGlobalRecordsConsumptionEpoch$|^TestProjectResetDoesNotResurrectExtractedMemory$|^TestResetProjectExtractsOnlyMessagesAddedAfterTheReset$|^TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot$|^TestResetKeepsNoOutputConversationIncremental$|^TestResetStampsANoOutputJobWatermarkAtTheSession$|^TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange$|^TestGlobalResetDropsCandidatesNotRewrittenAfterIt$|^TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution$|^TestAllScopesResetDoesNotResurrectProjectMemory$|^TestAllScopesResetKeepsNoOutputConversationUpToDate$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14" > /tmp/p611-step1-red.log 2>&1; echo "exit=$?"
grep -c '^--- FAIL:' /tmp/p611-step1-red.log   # 期望 14
grep -c '^--- PASS:' /tmp/p611-step1-red.log   # 期望 0
```

预期：`exit=1`；`grep -c '^--- FAIL:' /tmp/p611-step1-red.log` 恰为 **14**（14 条全红、0 条 PASS）；`! grep -q 'build failed' /tmp/p611-step1-red.log`；`! grep -q 'no tests to run' /tmp/p611-step1-red.log`。逐条失败断言（作者在 `--upto-block 4` 回放副本上实跑原文）：

```
--- FAIL: TestResetCancelsInFlightStageOneExtraction
    jobs_test.go:65: an extraction in flight completed after the reset: updated=true err=<nil>
--- FAIL: TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves
    jobs_test.go:124: the reset dropped the stage-one job row: sql: no rows in result set
--- FAIL: TestResetGlobalRecordsConsumptionEpoch
    jobs_test.go:185: the global reset dropped the consolidation job row: sql: no rows in result set
--- FAIL: TestProjectResetDoesNotResurrectExtractedMemory
    pipeline_test.go:933: the reset project's memory file was written again after the next startup:
--- FAIL: TestResetProjectExtractsOnlyMessagesAddedAfterTheReset
    pipeline_test.go:1004: the pass after the reset re-read the forgotten history:
--- FAIL: TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange
    pipeline_test.go:1090: the global reset's memory came back from the surviving candidates:
--- FAIL: TestAllScopesResetDoesNotResurrectProjectMemory
    pipeline_test.go:1177: the all-scope reset's forgotten memory came back after the next startup:
--- FAIL: TestAllScopesResetKeepsNoOutputConversationUpToDate
    pipeline_test.go:1238: the reset conversation's history was extracted again after the reset:
--- FAIL: TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot
    pipeline_test.go:1319: the pass after the reset re-read history from before the reset:
--- FAIL: TestResetKeepsNoOutputConversationIncremental
    pipeline_test.go:1384: the pass after the reset re-read the forgotten history:
--- FAIL: TestResetStampsANoOutputJobWatermarkAtTheSession
    pipeline_test.go:1446: the reset conversation was claimed for extraction again: model calls = 2, want the no-output pass only
--- FAIL: TestGlobalResetDropsCandidatesNotRewrittenAfterIt
    pipeline_test.go:1523: a candidate alpha never rewrote after the reset was gathered again:
--- FAIL: TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution
    pipeline_test.go:1582: the reset dropped the global job's row: sql: no rows in result set
--- FAIL: TestResetLeavesThreadsIntact
    store_test.go:314: stage-one rows keeping a transcript cursor=0, want the reset row to keep it
```

任何一条**不是**上述断言红（例如编译失败、某条 PASS、少了某条 FAIL）→ `STOP 5`。

### Step 2: `store.go` 新增/替换重置换用的三方言 SQL 与 `Status` 计数口径（补丁块 5；只回放到本块时编译不过，属预期）

块 5（`pkg/memory/store.go`，包级 SQL 字面量区）一次完成：删除 4 个将被替代的字面量（`memStage1AgentDeleteSQL`、`memJobKindsDeleteSQL`、`memScopeThreadsSQL`、`memScopeDeleteSQL`），新增 7 个三方言 `dbx.SQL`（`memAgentConsolidateDeleteSQL`、`memStage1ResetRowsSQL`、`memStage1ResetRowSQL`、`memStage1ZeroRowSQL`、`memThreadLastMessageRowIDSQL`、`memStage1JobRowsSQL`、`memResetJobSQL`），并改写 `memStage1CountSQL`。

- `memAgentConsolidateDeleteSQL`：`Reset` 只删 consolidate 行（stage1 job 行保留为水位）。
- `memStage1ResetRowsSQL`：取本 agent 全部 stage1 行的游标 + 会话当前 `updated_at`（`LEFT JOIN fb_sessions`，无会话时退回行自己的 `source_updated_at`）。
- `memStage1ResetRowSQL`：清载荷列（`raw_memory=''`、`rollout_summary=''`、`rollout_slug=NULL`、`usage_count=0`、`last_usage=NULL`、`selected_for_phase2=0`、`selected_for_phase2_source_updated_at=NULL`），写回 `source_updated_at` 与 `last_message_row_id`。
- `memStage1ZeroRowSQL`：给「有 stage1 job 行、没有 stage1 行」的会话补插一条**零载荷游标行**（列清单与 `memStage1SuccessUpsertSQL` 的插入列一致：`thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id`；零载荷 `'', ''`、`rollout_slug NULL`、`generated_at=?`、`last_message_row_id=?`）。这条行**必然尚不存在**（同一 IMMEDIATE 事务里刚读过本 agent 全部 stage1 行），所以是裸 `INSERT`，不写冲突子句（三方言一致）。
- `memThreadLastMessageRowIDSQL`：`COALESCE(MAX(id),0)` 取会话当前最后一条 visible 消息（与 `session_store.go:2436-2454` 的读取过滤 `visibility='visible'` 一致）。**无论老行有没有游标都用它**，Go 侧取 `max(旧游标, 这个值)`。
- `memStage1JobRowsSQL`：列本 agent 的 stage1 job 行，连 `fb_sessions.cwd`（Go 侧按 `ProjectScopeForCwd` 解析项目）**和 `fb_sessions.updated_at`**（抬 job 水位用，会话不存在时为 0）。
- `memResetJobSQL`：关闭一条 job 行（`status=?`、`finished_at=?`、清 `lease_until`/`ownership_token`/`retry_at`/`last_error`）、把 `last_success_watermark` 抬到 `MAX/GREATEST(COALESCE(last_success_watermark,0), COALESCE(input_watermark,0), COALESCE(?,0))`（第三个参数是**会话当前 `updated_at` 下限**，stage1 job 传它、全局 job 传 0）、并写 `input_watermark=COALESCE(?,input_watermark)`（stage1 job 传 nil 保持原值；全局 job 传重置纪元）。注意 MySQL 赋值从左到右，本语句里 `last_success_watermark` 写在 `input_watermark` 之前，两侧读到的都是旧行值（SQLite/PostgreSQL 整句读旧行，语义相同）。
- `memStage1CountSQL`：加 `AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`（三方言同步），让补插的零载荷行不计入 `Status().Stage1Count`。

<!-- EDIT pkg/memory/store.go -->
Find:
```go
	memStage1AgentDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		MySQL:    `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		Postgres: `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=$1`,
	}
	memJobKindsDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)`,
		MySQL:    `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)`,
		Postgres: `DELETE FROM fb_memory_jobs WHERE agent_id=$1 AND kind IN ($2,$3)`,
	}
	memScopeThreadsSQL = dbx.SQL{
		SQLite:   `SELECT thread_id FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`,
		MySQL:    `SELECT thread_id FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`,
		Postgres: `SELECT thread_id FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND project_key=$2`,
	}
	memScopeDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`,
		MySQL:    `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`,
		Postgres: `DELETE FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND project_key=$2`,
	}
	memStage1CountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=$1`,
	}
```
Replace:
```go
	memAgentConsolidateDeleteSQL = dbx.SQL{
		SQLite:   `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`,
		MySQL:    `DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`,
		Postgres: `DELETE FROM fb_memory_jobs WHERE agent_id=$1 AND kind=$2`,
	}
	memStage1ResetRowsSQL = dbx.SQL{
		SQLite: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=?`,
		MySQL: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=?`,
		Postgres: `SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at)
	FROM fb_memory_stage1_outputs AS o
	LEFT JOIN fb_sessions AS s ON s.id=o.thread_id AND s.agent_id=o.agent_id
	WHERE o.agent_id=$1`,
	}
	memStage1ResetRowSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=?
	WHERE thread_id=? AND agent_id=?`,
		MySQL: `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=?
	WHERE thread_id=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_stage1_outputs SET source_updated_at=$1, raw_memory='', rollout_summary='', rollout_slug=NULL,
		usage_count=0, last_usage=NULL, selected_for_phase2=0, selected_for_phase2_source_updated_at=NULL, last_message_row_id=$2
	WHERE thread_id=$3 AND agent_id=$4`,
	}
	memStage1ZeroRowSQL = dbx.SQL{
		SQLite: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES(?,?,?,?,'','',NULL,?,?)`,
		MySQL: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES(?,?,?,?,'','',NULL,?,?)`,
		Postgres: `INSERT INTO fb_memory_stage1_outputs(thread_id,agent_id,project_key,source_updated_at,raw_memory,rollout_summary,rollout_slug,generated_at,last_message_row_id)
	VALUES($1,$2,$3,$4,'','',NULL,$5,$6)`,
	}
	memThreadLastMessageRowIDSQL = dbx.SQL{
		SQLite:   `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`,
		MySQL:    `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`,
		Postgres: `SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=$1 AND visibility='visible'`,
	}
	memStage1JobRowsSQL = dbx.SQL{
		SQLite: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=? AND j.kind=?`,
		MySQL: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=? AND j.kind=?`,
		Postgres: `SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) FROM fb_memory_jobs AS j
	LEFT JOIN fb_sessions AS s ON s.id=j.job_key AND s.agent_id=j.agent_id
	WHERE j.agent_id=$1 AND j.kind=$2`,
	}
	memResetJobSQL = dbx.SQL{
		SQLite: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=MAX(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE(?,0)),input_watermark=COALESCE(?,input_watermark)
	WHERE kind=? AND job_key=? AND agent_id=?`,
		MySQL: `UPDATE fb_memory_jobs SET status=?,finished_at=?,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=GREATEST(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE(?,0)),input_watermark=COALESCE(?,input_watermark)
	WHERE kind=? AND job_key=? AND agent_id=?`,
		Postgres: `UPDATE fb_memory_jobs SET status=$1,finished_at=$2,lease_until=NULL,ownership_token=NULL,retry_at=NULL,last_error=NULL,
	last_success_watermark=GREATEST(COALESCE(last_success_watermark,0),COALESCE(input_watermark,0),COALESCE($3,0)),input_watermark=COALESCE($4,input_watermark)
	WHERE kind=$5 AND job_key=$6 AND agent_id=$7`,
	}
	memStage1CountSQL = dbx.SQL{
		SQLite:   `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
		MySQL:    `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
		Postgres: `SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=$1 AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`,
	}
```

**Verify**（本步**还不可测**：新字面量还没被调用、`Reset`/`ResetScope` 仍引用被删的 4 个字面量里的 3 个 → 本块之后**会编译失败**，所以本步不做 `go test`，`python3 /tmp/memory-plans-gen/replay.py --upto-block 5` 到这里也必然编译不过（预期）；只做语法/格式核对，把 Step 3 的块 6–9 一起做完再跑测试——这是计划刻意选择的顺序，因为块 5 与块 6 都在 `store.go` 且必须成对才编译得过）：

```bash
gofmt -l pkg/memory/store.go        # 期望无输出
grep -c 'memStage1ResetRowsSQL\|memStage1ResetRowSQL\|memStage1ZeroRowSQL\|memThreadLastMessageRowIDSQL\|memStage1JobRowsSQL\|memResetJobSQL\|memAgentConsolidateDeleteSQL' pkg/memory/store.go   # 期望 7（声明各 1；调用点在块 6 与 Step 3 的 pipeline 块里才出现）
grep -c 'memStage1JobRowsSQL = dbx.SQL{' pkg/memory/store.go   # 期望 1
grep -c 'COALESCE(?,0)),input_watermark=COALESCE(?,input_watermark)' pkg/memory/store.go   # 期望 2（SQLite + MySQL arm；PG arm 写成 $3/$4）
```

> 注：块 5 与块 6 之间工作树不可编译，**不要在中间态提交**；Step 3 四个块做完后统一验证（Step 3 的 Verify）。

### Step 3: `store.go` 重写 `Reset` / `ResetScope`，`storage.go` 加纪元下限变体，`pipeline.go` 按纪元门控（补丁块 6–9）

本步四个补丁块合起来才让 14 条焦点用例转绿，所以**在块 9 之后统一 Verify**（旧版把 `pipeline.go` 的两个块放在下一步，导致上一步的 Verify 要求全局纪元用例通过而代码还没就位——CR611-01 已改）：

- 块 6（`pkg/memory/store.go`）：把 `Reset`（原 `:663-686`）与 `ResetScope`（原 `:688-738`）连同注释一起替换，并新增 `stage1ResetRow` 与**一个** helper `resetStage1(ctx, tx, agentID, scope)`（旧版的 `clearStage1Payload` + `closeStage1Jobs` 合并成它：两半共用「本轮载荷被清空的线程」这一事实，拆开就无法把「载荷被清空的线程的 job 也必须关」表达出来）：
  - `Reset`：`resetStage1(ctx, tx, agentID, nil)` → `memAgentConsolidateDeleteSQL`（只删 consolidate 行；stage1 job 行保留为水位）。`stage1` 行**不再删除**。
  - `ResetScope(project)`：`resetStage1(..., &scope)` → 仍删该项目自己的 consolidate 行（`memStage1JobDeleteSQL`，行已存在，不动）。
  - `ResetScope(global)`：`now := time.Now()` → `enqueueGlobalPhase2On(ctx, tx, agentID, scope, now.UnixNano())`（保证行存在并把 `input_watermark` 抬到纪元；只复用既有字面量 `memPhase2EnqueueSQL`）→ `memResetJobSQL(jobStatusDone, now.Unix(), 0, now.UnixNano(), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID)`：`status=done`、`finished_at` 是**秒级**的 `now.Unix()`、`last_success_watermark` 下限传 0、`input_watermark` 精确定值为**纳秒**纪元。正在跑的全局 consolidator 下一次心跳（`HeartbeatGlobalPhase2`，`pipeline.go:571-591`）读不到 `running+token` → `cancel()` 掉 agentCtx。
  - `resetStage1` 第一半（清载荷）：按 `memStage1ResetRowsSQL(agentID)` 取本 agent 全部 stage1 行（记下 `withRow[threadID]`）；`scope != nil` 时按 `row.projectKey != scope.Key` 跳过；**对每一行**都用 `memThreadLastMessageRowIDSQL(threadID)` 取会话当前可见 `MAX(id)`，`cursor := max64(row.lastMessageRowID.Int64, lastRowID)`（老行没有游标时 `sql.NullInt64.Int64` 就是 0，所以永远不后退、也不留 NULL）；`source := max64(row.sessionUpdatedAt, row.sourceUpdatedAt)`（永不回退，保住 `memStage1SuccessUpsertSQL` 的守卫）；执行 `memStage1ResetRowSQL(source, cursor, threadID, agentID)`；记下 `cleared[threadID]`。
  - `resetStage1` 第二半（job 行）：按 `memStage1JobRowsSQL(agentID, JobKindStage1)` 取 `(job_key, cwd, sessionUpdatedAt)`；**跳过条件只有一种**——`scope != nil` 且该线程既不在 `cleared` 里、又不满足「没有 stage1 行、且 `ProjectScopeForCwd(cwd)` 解析到本 scope」（即 `scope != nil && !cleared[jobKey] && !(resolvable && resolved.Key == scope.Key && !withRow[jobKey])`）。也就是：**载荷被本 scope 清空的线程，它的 job 一定要关，cwd 解析不了一律不构成跳过理由**（CR611-02c）；而「`cwd` 解析到本 scope」这个豁免**只适用于没有 stage1 行的无输出会话**——stage1 行属于别的项目的线程，它的 job 属于那个项目，本 scope 的重置不碰它（CR611-07）。对每条要处理的 job：若 `!withRow[jobKey] && resolvable`（有 job 行却没有 stage1 行的无输出会话，且会话还在、`cwd` 解析得出项目）先用 `memThreadLastMessageRowIDSQL(jobKey)` 取游标，执行 `memStage1ZeroRowSQL(jobKey, agentID, resolved.Key, sessionUpdatedAt, now, cursor)` 补插零载荷游标行；然后执行 `memResetJobSQL(jobStatusDone, now, job.sessionUpdatedAt, nil, JobKindStage1, job.jobKey, agentID)`（关闭、清 token/lease/retry/error，`last_success_watermark` 抬到 `max(旧值, input_watermark, 会话当前 updated_at)`，`input_watermark` 保持原值）。
- 块 7（`pkg/memory/storage.go`）：`syncGlobalPhase2Inputs` 变成一行委托（**2 参数签名不变**，`instruction_test.go:526` 照旧编译照旧绿），新增 `syncGlobalPhase2InputsSince(roots Roots, globalRoot string, since int64) (bool, error)`：`since > 0` 时用 `os.Stat` 取每个项目根的 `global_candidates.md` 并**跳过 `ModTime().UnixNano() <= since` 的**（`os.IsNotExist` 仍跳过、其它 stat 错误照旧返回），其余逻辑与原函数逐行一致。
- 块 8（`pkg/memory/pipeline.go`，`runStage2` 的 `else` 分支）：只有 `globalCandidatesChangedSince(p.Roots, claim.InputWatermark)` 为真时才 `syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, claim.InputWatermark)`；门不通过时 `hasInput` 保持 `false`，随后由既有的 `if !hasInput && !hasExtensionInput(...) && !consolidationArtifactsExist(...)` 短路成 `MarkGlobalPhase2Succeeded`（不调 consolidator、也不把旧候选拼进 `promotion_candidates.md`）。后续工作区 diff/心跳/consolidator/`MarkGlobalPhase2Succeeded` 代码一行不动。
- 块 9（`pkg/memory/pipeline.go`，`runStage2` 之后、`func seedAdHocInstructions` 之前插入纯函数 `globalCandidatesChangedSince`）：`epoch <= 0` → `true`（首次全局 pass，或从未重置过，全部候选都算新输入）；否则遍历 `roots.ListProjectScopes()`，任何项目根的 `global_candidates.md` 的 `info.ModTime().UnixNano() > epoch` → `true`；`ListProjectScopes` 出错或 `Stat` 非 `IsNotExist` 错误 → `true`（fail-open：宁可多整合一次旧候选，也不静默丢新候选）；没有候选胜过纪元 → `false`。`os`/`path/filepath`/`time` 已在 `pipeline.go` import（`:9-13`），不新增 import。

<!-- EDIT pkg/memory/store.go -->
Find:
```go
// Reset clears the memories of the owning primary agent only. Resetting one
// tenant must not disturb another's pipeline, so the deletes are scoped the
// same way every read is.
func (s *Store) Reset(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, memStage1AgentDeleteSQL.For(tx.Dialect()), agentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memJobKindsDeleteSQL.For(tx.Dialect()), agentID, JobKindStage1, JobKindConsolidate); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetScope clears one scope's memory rows only: for a project scope, its
// stage-1 outputs (and the stage-1 jobs that produced them) plus its
// consolidation job; for the global scope, just its consolidation job, since
// the global scope has no stage-1 outputs of its own — its input is the
// project scopes' promotion candidates, not raw session transcripts.
func (s *Store) ResetScope(ctx context.Context, scope Scope) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if scope.Kind == ScopeProject {
		threadIDs, err := tx.QueryContext(ctx, memScopeThreadsSQL.For(tx.Dialect()), agentID, scope.Key)
		if err != nil {
			return err
		}
		var ids []string
		for threadIDs.Next() {
			var id string
			if err := threadIDs.Scan(&id); err != nil {
				threadIDs.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := threadIDs.Err(); err != nil {
			threadIDs.Close()
			return err
		}
		threadIDs.Close()
		if _, err := tx.ExecContext(ctx, memScopeDeleteSQL.For(tx.Dialect()), agentID, scope.Key); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindStage1, id, agentID); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
		return err
	}
	return tx.Commit()
}
```
Replace:
```go
// Reset clears the memories of the owning primary agent only. Resetting one
// tenant must not disturb another's pipeline, so the deletes are scoped the
// same way every read is.
//
// What a reset forgets is the extracted memory, never how far each
// conversation's extraction had already read. The stage-1 rows lose their
// payload while keeping their transcript cursor and moving their source
// timestamp to the conversation's current updated_at, and the stage-1 job rows
// stay as the consumed watermark of conversations whose extraction produced no
// output at all. Without that, the next startup finds every idle conversation
// unclaimed and reads its whole history again — writing the memory the reset
// just deleted straight back.
func (s *Store) Reset(ctx context.Context) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := resetStage1(ctx, tx, agentID, nil); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memAgentConsolidateDeleteSQL.For(tx.Dialect()), agentID, JobKindConsolidate); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetScope clears one scope's memory rows only: for a project scope, the
// payload of its stage-1 outputs, the stage-1 jobs that produced them, and its
// consolidation job; for the global scope, just its consolidation job, since
// the global scope has no stage-1 outputs of its own — its input is the
// project scopes' promotion candidates, not raw session transcripts.
//
// A project's stage-1 rows keep their transcript cursors and its stage-1 jobs
// keep their watermarks (see Reset), so a reset conversation is extracted
// again only from what it says after the reset. The global scope has no rows
// to keep: what a global reset must not hand back to the next pass is the
// candidates the surviving projects still assert, so the reset instant is
// recorded as that job's input watermark, in nanoseconds — a candidate file
// must have been written after that instant to be new input again — and any
// pass in flight is closed, which its heartbeat reads as lost ownership and
// cancels.
func (s *Store) ResetScope(ctx context.Context, scope Scope) error {
	if s == nil || s.DB == nil {
		return nil
	}
	agentID, err := s.agent()
	if err != nil {
		return err
	}
	tx, err := dbx.BeginTx(ctx, s.DB, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if scope.Kind == ScopeProject {
		if err := resetStage1(ctx, tx, agentID, &scope); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, memStage1JobDeleteSQL.For(tx.Dialect()), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
			return err
		}
		return tx.Commit()
	}
	now := time.Now()
	if err := enqueueGlobalPhase2On(ctx, tx, agentID, scope, now.UnixNano()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, memResetJobSQL.For(tx.Dialect()), jobStatusDone, now.Unix(), 0, now.UnixNano(), JobKindConsolidate, consolidateJobKey(agentID, scope), agentID); err != nil {
		return err
	}
	return tx.Commit()
}

// stage1ResetRow is one stage-1 output row a reset is about to empty, with the
// conversation's current updated_at alongside its own cursors.
type stage1ResetRow struct {
	threadID         string
	projectKey       string
	sourceUpdatedAt  int64
	lastMessageRowID sql.NullInt64
	sessionUpdatedAt int64
}

// resetStage1 forgets the extracted memory of every conversation of one
// project scope — or of the whole agent when scope is nil — while keeping how
// far each conversation's extraction had read. The transcript cursor is what
// makes the next pass read only the messages added after the reset, and
// source_updated_at moves to the conversation's current updated_at so the
// claim gate treats it as consumed up to this moment instead of claiming it
// for a fresh full extraction.
//
// A conversation whose extraction produced no stage-1 row at all (an empty
// model answer deletes it, leaving the job row as its only watermark) gets the
// row back, empty, so it too is read from the reset onwards and not from row
// zero; and every job row it keeps is closed, unowned, with its watermark at
// the conversation's current updated_at.
func resetStage1(ctx context.Context, tx *dbx.Tx, agentID string, scope *Scope) error {
	now := time.Now().Unix()
	rows, err := tx.QueryContext(ctx, memStage1ResetRowsSQL.For(tx.Dialect()), agentID)
	if err != nil {
		return err
	}
	var collected []stage1ResetRow
	withRow := map[string]bool{}
	for rows.Next() {
		var row stage1ResetRow
		if err := rows.Scan(&row.threadID, &row.projectKey, &row.sourceUpdatedAt, &row.lastMessageRowID, &row.sessionUpdatedAt); err != nil {
			rows.Close()
			return err
		}
		collected = append(collected, row)
		withRow[row.threadID] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	cleared := map[string]bool{}
	for _, row := range collected {
		if scope != nil && row.projectKey != scope.Key {
			continue
		}
		// The cursor only moves forward: a message that arrived after the last
		// extraction but before the reset is as forgotten as the extracted
		// ones, so the next pass must not read it back. A row written before
		// the cursor existed has none, and sql.NullInt64.Int64 is then 0.
		var lastRowID int64
		if err := tx.QueryRowContext(ctx, memThreadLastMessageRowIDSQL.For(tx.Dialect()), row.threadID).Scan(&lastRowID); err != nil {
			return err
		}
		cursor := max64(row.lastMessageRowID.Int64, lastRowID)
		// The timestamp never moves backwards: the success upsert only replaces
		// a row whose new source_updated_at is not older than the stored one, so
		// a backwards step here would drop the next extraction.
		source := max64(row.sessionUpdatedAt, row.sourceUpdatedAt)
		if _, err := tx.ExecContext(ctx, memStage1ResetRowSQL.For(tx.Dialect()), source, cursor, row.threadID, agentID); err != nil {
			return err
		}
		cleared[row.threadID] = true
	}

	type stage1JobRow struct {
		jobKey           string
		cwd              string
		sessionUpdatedAt int64
	}
	jobs, err := tx.QueryContext(ctx, memStage1JobRowsSQL.For(tx.Dialect()), agentID, JobKindStage1)
	if err != nil {
		return err
	}
	var stage1Jobs []stage1JobRow
	for jobs.Next() {
		var job stage1JobRow
		if err := jobs.Scan(&job.jobKey, &job.cwd, &job.sessionUpdatedAt); err != nil {
			jobs.Close()
			return err
		}
		stage1Jobs = append(stage1Jobs, job)
	}
	if err := jobs.Err(); err != nil {
		jobs.Close()
		return err
	}
	jobs.Close()
	for _, job := range stage1Jobs {
		resolved, resolvable := ProjectScopeForCwd(job.cwd)
		// A conversation whose stage-1 payload this reset emptied is closed
		// whether or not its current cwd still resolves to the project: the row
		// that was emptied carries the project, and leaving its job owned would
		// let an extraction still in flight write the forgotten memory back.
		// The cwd exemption is only for a conversation with no stage-1 row at
		// all (an empty-answer extraction keeps just its job row); a row that
		// belongs to another project keeps that project's job untouched, even
		// when the conversation's cwd now resolves to the project being reset.
		if scope != nil && !cleared[job.jobKey] && !(resolvable && resolved.Key == scope.Key && !withRow[job.jobKey]) {
			continue
		}
		if !withRow[job.jobKey] && resolvable {
			var cursor int64
			if err := tx.QueryRowContext(ctx, memThreadLastMessageRowIDSQL.For(tx.Dialect()), job.jobKey).Scan(&cursor); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, memStage1ZeroRowSQL.For(tx.Dialect()), job.jobKey, agentID, resolved.Key, job.sessionUpdatedAt, now, cursor); err != nil {
				return err
			}
		}
		// The job row stays, closed and unowned: its watermarks are the only
		// record that the conversation was consumed, and clearing the ownership
		// token is what stops an extraction still in flight when the reset
		// landed from writing its result back. The watermark is raised to the
		// conversation's current updated_at, not just to the claim-time input
		// watermark, so a message that arrived after the claim does not read as
		// unread work.
		if _, err := tx.ExecContext(ctx, memResetJobSQL.For(tx.Dialect()), jobStatusDone, now, job.sessionUpdatedAt, nil, JobKindStage1, job.jobKey, agentID); err != nil {
			return err
		}
	}
	return nil
}
```

块 7（`pkg/memory/storage.go`）：`syncGlobalPhase2Inputs` 收成一行委托（**2 参数签名与行为都不变**，`instruction_test.go:526` 照旧编译、照旧收全部项目的候选），新增 `syncGlobalPhase2InputsSince(roots Roots, globalRoot string, since int64) (bool, error)`：`since > 0` 时先 `os.Stat` 每个项目根的 `global_candidates.md`，`info.ModTime().UnixNano() <= since` 就 `continue`（跳过：重置纪元已把它消费掉），`os.IsNotExist` 照旧 `continue`、其它 stat 错误照旧返回；其余逐行与原函数一致（`sort.Slice`、`# Promotion Candidates` 头、空候选时的兜底行、`writeFileAtomic`、`pruneOldExtensionResources`）。

<!-- EDIT pkg/memory/storage.go -->
Find:
```go
func syncGlobalPhase2Inputs(roots Roots, globalRoot string) (bool, error) {
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		return false, err
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Key < scopes[j].Key })
	var body strings.Builder
	body.WriteString("# Promotion Candidates\n\n")
	body.WriteString("Generated input for global consolidation: every project's own global_candidates.md.\n")
	found := false
	for _, scope := range scopes {
		path := filepath.Join(roots.Scope(scope).MemoryRoot, globalCandidatesFileName)
		data, err := os.ReadFile(path)
```
Replace:
```go
func syncGlobalPhase2Inputs(roots Roots, globalRoot string) (bool, error) {
	return syncGlobalPhase2InputsSince(roots, globalRoot, 0)
}

// syncGlobalPhase2InputsSince is syncGlobalPhase2Inputs restricted to the
// candidates written after since, a nanosecond instant (0 keeps every one). A
// global reset records its own instant in the global job's input watermark, and
// what was already on disk then is consumed: the reset cleared what those
// candidates had been promoted into, and rebuilding it from the same input
// would undo the reset. Only a project that asserted its candidates again after
// the reset is new input for the next global pass.
func syncGlobalPhase2InputsSince(roots Roots, globalRoot string, since int64) (bool, error) {
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		return false, err
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i].Key < scopes[j].Key })
	var body strings.Builder
	body.WriteString("# Promotion Candidates\n\n")
	body.WriteString("Generated input for global consolidation: every project's own global_candidates.md.\n")
	found := false
	for _, scope := range scopes {
		path := filepath.Join(roots.Scope(scope).MemoryRoot, globalCandidatesFileName)
		if since > 0 {
			info, statErr := os.Stat(path)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					continue
				}
				return false, statErr
			}
			if info.ModTime().UnixNano() <= since {
				continue
			}
		}
		data, err := os.ReadFile(path)
```

块 8（`pkg/memory/pipeline.go`，`runStage2` 的 `else` 分支）：全局分支改成「仅当 `globalCandidatesChangedSince(p.Roots, claim.InputWatermark)` 为真时才把候选拼进 `promotion_candidates.md`，并且只拼晚于纪元的那些」；门不通过时 `hasInput` 保持 `false`，随后由既有的 `if !hasInput && !hasExtensionInput(...) && !consolidationArtifactsExist(...)` 短路成 `MarkGlobalPhase2Succeeded`（不调 consolidator、也不写 `promotion_candidates.md`）。后续工作区 diff/心跳/consolidator/`MarkGlobalPhase2Succeeded` 代码一行不动。

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
		hasInput = len(rows) > 0
	} else {
		hasInput, err = syncGlobalPhase2Inputs(p.Roots, root.MemoryRoot)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
```
Replace:
```go
		hasInput = len(rows) > 0
	} else if globalCandidatesChangedSince(p.Roots, claim.InputWatermark) {
		hasInput, err = syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, claim.InputWatermark)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
```

块 9（`pkg/memory/pipeline.go`，`runStage2` 之后、`func seedAdHocInstructions` 之前插入纯函数 `globalCandidatesChangedSince`）：`epoch <= 0` → `true`（首次全局 pass，或从未重置过，全部候选都算新输入）；否则遍历 `roots.ListProjectScopes()`，任何项目根的 `global_candidates.md` 的 `info.ModTime().UnixNano() > epoch` → `true`（**纳秒对纳秒**，与重置写入的纪元同精度：同一秒内早于重置瞬间写下的候选仍算已消费）；`ListProjectScopes` 出错或 `Stat` 非 `IsNotExist` 错误 → `true`（fail-open：宁可多整合一次旧候选，也不静默丢新候选）；没有候选胜过纪元 → `false`。`os`/`path/filepath`/`time` 已在 `pipeline.go` import（`:9-13`），不新增 import。

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	_, err = p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	return err
}

func seedAdHocInstructions(root string) error {
```
Replace:
```go
	_, err = p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	return err
}

// globalCandidatesChangedSince reports whether any project scope asserts a
// promotion candidate (global_candidates.md) written after the instant a global
// reset recorded in its job's input watermark. A zero epoch is "no reset
// recorded" — the first global pass — and every candidate counts.
//
// A global reset cannot remove the projects' own candidate files, so what was
// on disk when the reset landed must not re-enter global memory on its own:
// the reset cleared what those candidates had been promoted into, and
// rebuilding it from the same input would undo the reset. Only a candidate
// written after the reset — a project that consolidated again — is new input.
// The comparison is nanosecond against nanosecond, the resolution the reset
// records: a candidate written earlier in the same second is still part of
// what the reset consumed. A scope listing or stat failure counts as changed:
// consolidating a stale candidate is recoverable, silently dropping a new one
// is not.
func globalCandidatesChangedSince(roots Roots, epoch int64) bool {
	if epoch <= 0 {
		return true
	}
	scopes, err := roots.ListProjectScopes()
	if err != nil {
		return true
	}
	for _, scope := range scopes {
		info, err := os.Stat(filepath.Join(roots.Scope(scope).MemoryRoot, globalCandidatesFileName))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return true
		}
		if info.ModTime().UnixNano() > epoch {
			return true
		}
	}
	return false
}

func seedAdHocInstructions(root string) error {
```

**Verify（本步完成后，14 条焦点用例必须全绿；机械验证的前缀到此为 `--upto-block 9`）**：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 FOREBRAIN_HOME="$(mktemp -d)"
gofmt -l pkg/memory/store.go pkg/memory/storage.go pkg/memory/pipeline.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go   # 期望无输出
export MEM14='^TestResetLeavesThreadsIntact$|^TestResetCancelsInFlightStageOneExtraction$|^TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves$|^TestResetGlobalRecordsConsumptionEpoch$|^TestProjectResetDoesNotResurrectExtractedMemory$|^TestResetProjectExtractsOnlyMessagesAddedAfterTheReset$|^TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot$|^TestResetKeepsNoOutputConversationIncremental$|^TestResetStampsANoOutputJobWatermarkAtTheSession$|^TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange$|^TestGlobalResetDropsCandidatesNotRewrittenAfterIt$|^TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution$|^TestAllScopesResetDoesNotResurrectProjectMemory$|^TestAllScopesResetKeepsNoOutputConversationUpToDate$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14" > /tmp/p611-step3.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p611-step3.log   # 期望 14
grep -c '^--- FAIL:' /tmp/p611-step3.log   # 期望 0
grep -q 'no tests to run' /tmp/p611-step3.log && echo BAD || echo "no-tests-to-run=absent"
go vet -tags fts5 ./pkg/memory             # 期望无输出、退出码 0
go test -tags fts5 ./pkg/memory -count=1   # 期望 ok（整包，含 instruction_test.go）
```

预期：`exit=0`、`--- PASS` 计数 **14**、`--- FAIL` 计数 **0**、无 `no tests to run`、`go vet` 无输出退出码 0、`./pkg/memory` 整包 `ok`（作者实测整包 13.2s）。焦点用例未达 14 PASS 或整包有 FAIL → 按 STOP 5 停下来附完整输出。

> 注：`python3 /tmp/memory-plans-gen/replay.py --plan <计划> --tree <副本> --upto-block 9` 到此正好是「测试块 1–4 + 生产块 5–9」全部应用完的前缀 → 应当编译通过、14 条焦点用例全绿；`--upto-block 4` 是红态前缀（14 FAIL）；`--upto-block 5` 是刻意的不可编译中间态（块 5 删旧字面量、块 6 才换调用点）。

### Step 4: 再生 SQLite SQL 快照并跑架构门禁（不改块）

SQLite 字面量有增加/删除/改写（块 5 的 7 个新 SQL + `memStage1CountSQL` 改写 + 4 个删除），必须用官方脚本再生快照（**不许手改 JSON**），再跑快照守卫与架构整包。

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 FOREBRAIN_HOME="$(mktemp -d)"
go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json
# 期望：wrote 298 statements to pkg/architecture/testdata/sqlite_sql_snapshot.json（基线 295 → 298，+3）
git diff --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json
# 期望：1 file changed, 8 insertions(+), 5 deletions(-)（作者实测 8 增 5 删、合计 13 行，无无关 SQL 漂移）
# 注：上面这条裸 git diff 只在**提交前**成立；若你已经提交，改用带基线的那条：
#   git diff 7d193fea --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json      # 同为 1 file changed, 8 insertions(+), 5 deletions(-)
#   git diff 7d193fea -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^[+-][^+-]'   # 期望 13
go test -tags fts5 ./pkg/architecture -count=1 -run '^TestSQLiteStatementsUnchanged$' -v > /tmp/p611-step4-sql.log 2>&1; echo "exit=$?"   # 期望 0
grep -c '^--- PASS: TestSQLiteStatementsUnchanged' /tmp/p611-step4-sql.log   # 期望 1
go test -tags fts5 ./pkg/architecture -count=1 > /tmp/p611-step4-arch.log 2>&1; echo "exit=$?"   # 期望 0
tail -1 /tmp/p611-step4-arch.log   # 期望 ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture
```

预期：快照 diff 只含本计划改的 SQLite 语句（`git diff -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^[+-][^+-]'` 等于 13：删 5 条旧语句、加 8 条新语句）；`TestSQLiteStatementsUnchanged` 与 `./pkg/architecture` 整包均 `ok`。若脚本报错、或 diff 里出现与本计划无关的语句、或 `UnexplainedEmptyArms`/`TestStatementsHaveDialectArms` 失败 → `STOP 4`。

### Step 5: 收尾核对（不改代码）

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)" CGO_ENABLED=1 FOREBRAIN_HOME="$(mktemp -d)"
export MEM14='^TestResetLeavesThreadsIntact$|^TestResetCancelsInFlightStageOneExtraction$|^TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves$|^TestResetGlobalRecordsConsumptionEpoch$|^TestProjectResetDoesNotResurrectExtractedMemory$|^TestResetProjectExtractsOnlyMessagesAddedAfterTheReset$|^TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot$|^TestResetKeepsNoOutputConversationIncremental$|^TestResetStampsANoOutputJobWatermarkAtTheSession$|^TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange$|^TestGlobalResetDropsCandidatesNotRewrittenAfterIt$|^TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution$|^TestAllScopesResetDoesNotResurrectProjectMemory$|^TestAllScopesResetKeepsNoOutputConversationUpToDate$'
export MEMRUN='^TestCitationToolResultsMergeOntoAssistantMessage$|^TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds$|^TestMemoryInstructionInjectsCaptureRulesWithoutStoredMemory$|^TestMemoryInstructionStaysByteStableWithinASession$|^TestMemoryInstructionStaysByteStableWhenTheFreezeIsRefused$|^TestMemoryInstructionSkipsCaptureOffTheMainThread$|^TestMemoryInstructionFollowsSettings$|^TestIsRootInteractiveSource$|^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$|^TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap$|^TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet$|^TestBackgroundMemoryRequestGivesUpWaitingEventually$|^TestConsolidateMemoryWorkspaceMirrorsTheNowContract$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14" > /tmp/p611-final.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p611-final.log   # 期望 14；grep -c '^--- FAIL:' 期望 0
go test -tags fts5 ./pkg/memory -count=1   # 期望 ok
go vet -tags fts5 ./pkg/memory             # 期望无输出、退出码 0
go test -tags fts5 ./pkg/run -count=1 -v -run "$MEMRUN" > /tmp/p611-final-run.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p611-final-run.log   # 期望 14
go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'   # 期望两个包都 ok（重置入口的两个真实调用方）
gofmt -l pkg/memory/store.go pkg/memory/storage.go pkg/memory/pipeline.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go   # 期望无输出
# 全仓改动只限 In scope（与基线 commit 7d193fea 比；已提交或未提交都适用）
git diff --name-only 7d193fea -- . | grep -v -E '^(pkg/memory/(store|storage|pipeline)(_test)?\.go|pkg/memory/jobs_test\.go|pkg/architecture/testdata/sqlite_sql_snapshot\.json)$' | wc -l   # 期望 0
# 零 schema 变更的证据（必须为空）
git diff --name-only 7d193fea -- pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/schema_migrations.go pkg/state/schema_migrations_test.go | wc -l   # 期望 0
```

预期全部符合；任何不符 → 对应 STOP 条。

## Test plan

新增/更新的 14 条用例（全在 `pkg/memory`，真实 SQLite `state.OpenStateForTest` + 真实 `Store` + 真实 `Pipeline.Run` / `runStage2` + 真实文件系统 `Roots`；参考模式来自既有 `pipeline_test.go`：`newTestStore` / `insertMemoryThread` / `testRoots` / `recordingTranscriptSource` / `countingStructuredLLM` 与 `instruction_test.go` 的 `phase2Pipeline`）：

1. `TestProjectResetDoesNotResurrectExtractedMemory`（`pipeline_test.go`）——**缺陷回归（F11 主路径）**：旧会话（idle 8h 在窗口内）先被 `Pipeline.Run` 抽取并整合出含 `OLD-PREFERENCE-MARKER` 的 `MEMORY.md`；随后按入口相同顺序做 `Store.ResetScope(project)` + `Clear(projectRoot)`；再跑 `Pipeline.Run` → 断言 `MEMORY.md` 不再存在（失败时打印被写回的内容）、提取模型调用数仍 1、consolidator 调用数仍 1、保留行载荷为空且游标仍为 2。
2. `TestResetProjectExtractsOnlyMessagesAddedAfterTheReset`（`pipeline_test.go`）——**正常路径/边界（保证不是永久停掉抽取）**：同前置后向重置的会话追加一条含 `NEW-PREFERENCE-MARKER` 的新消息并把会话 `updated_at` 推到 `now-7h`（仍 ≥ 6h 空闲、且晚于保留游标）；再跑 `Pipeline.Run` → 断言提取请求只含新标记、不含 `OLD-PREFERENCE-MARKER`；`recordingTranscriptSource.cursors` 为 `[0, 2]`（第二次从游标 2 读起）；stage1 行载荷是新标记且游标 3；项目 `MEMORY.md` 只含新标记。
3. `TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot`（`pipeline_test.go`）——**缺陷回归（CR611-02a 游标滞后）**：首抽读到 row 2 后，重置**前**又写入一条未抽取消息（真实 `fb_messages` row 3，`UNREAD-BEFORE-RESET-MARKER`）并把会话 `updated_at` 推到 `now-8h`；`ResetScope(project)` + `Clear` 后写入 row 4（`AFTER-RESET-MARKER`）并把 `updated_at` 推到 `now-7h`；再 `Run` → 断言第二次抽取输入**不含** `UNREAD-BEFORE-RESET-MARKER`/`OLD-PREFERENCE-MARKER`、**含** `AFTER-RESET-MARKER`，且 `cursors == [0, 3]`（重置把游标推到了 row 3，而不是停在 2）。
4. `TestResetKeepsNoOutputConversationIncremental`（`pipeline_test.go`）——**缺陷回归（CR611-02b 无输出会话缺行）**：无输出抽取（`MarkStage1SucceededNoOutput` 删行、只留 job 行）→ `ResetScope(project)` + `Clear` → 追加一条新消息并把 `updated_at` 推到 `now-7h`、把假模型换成会产出 `NEW-QUIET-MARKER` 的回包 → 再 `Run` → 断言第二次输入**不含** `OLD-TRANSCRIPT-MARKER`、**含** `NEW-QUIET-MARKER`，且 `cursors == [0, 1]`（重置补插的零载荷游标行让第二趟是增量而不是从 row 0 全读）。
5. `TestResetStampsANoOutputJobWatermarkAtTheSession`（`pipeline_test.go`）——**缺陷回归（CR611-02b job 水位只抬到认领水位）**：无输出抽取后、重置**前**又来一条消息把会话 `updated_at` 推到 `now-7h`（> 认领水位 `now-9h`）；`ResetScope(project)` + `Clear` 后把假模型换成会产出 `QUIET-REVIVED-MARKER` 的回包 → 再 `Run` → 断言**模型调用数仍为 1**（会话没有被重新认领）、项目 `MEMORY.md` 不存在。
6. `TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange`（`pipeline_test.go`）——**缺陷回归 + 正例**：项目 `-work-alpha` 根写 `global_candidates.md`（`OLD-CANDIDATE-MARKER`，mtime `now-2h`）；`Pipeline{SessionProjectKey:""}`（只跑全局 scope）`Run` 一次确认候选真的会被提升进全局 `MEMORY.md`；然后 `Store.ResetScope(GlobalScope())` + `Clear(globalRoot)`；`ageGlobalConsolidationJob` 把 job 的 `finished_at` 拨到 cooldown 之外（让下一次认领**真的成功**，证明挡住重整合的不是 cooldown 而是纪元门）；再 `Run` → 断言全局 `MEMORY.md` 不存在、consolidator 调用数仍 1、且全局目录里**没有** `promotion_candidates.md`（`os.Stat` + `os.IsNotExist`：纪元门让这一趟根本走不到 `syncGlobalPhase2InputsSince`，而那个函数不管 `found` 真假都会 `writeFileAtomic` 写这个文件，所以它是门的可观测载荷——CR611-06）；随后改写候选为 `NEW-CANDIDATE-MARKER` 并把 mtime 设为 `now+1m`（晚于纪元）、再 aging 一次、再 `Run` → 断言 consolidator 调用数 2 且全局 `MEMORY.md` 含 `NEW-CANDIDATE-MARKER`。
7. `TestGlobalResetDropsCandidatesNotRewrittenAfterIt`（`pipeline_test.go`）——**缺陷回归（CR611-03① 旧候选混入）**：两个项目 `-work-alpha`/`-work-beta` 各写 `global_candidates.md`（`ALPHA-OLD-CAND-MARKER` / `BETA-OLD-CAND-MARKER`，mtime `now-2h`）→ 全局 `Run` 一次确认两个候选都被提升；`ResetScope(GlobalScope())` + `Clear(globalRoot)`；**只**重写 beta 的候选为 `BETA-NEW-CAND-MARKER`（mtime `now+1m`）；aging 一次 → `Run` → 断言 consolidator 调用数 2、`promotion_candidates.md` 含 beta 新标记且**不含** alpha 旧标记、全局 `MEMORY.md` 含 beta 新标记且**不含** alpha 旧标记。
8. `TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution`（`pipeline_test.go`）——**缺陷回归（CR611-03② 纪元秒截断）**：一个项目有 `global_candidates.md` → 全局 `Run` 一次；然后 `ResetScope(GlobalScope())`（必要时重试，直到记录的纪元不落在整秒边界），从全局 job 行读出 `input_watermark` 纪元 → 断言它是**纳秒**量级（落在 `[now-1min, now]` 的纳秒区间）；`Clear(globalRoot)` 后把候选文件的 mtime 设成 `time.Unix(0, epoch-1)`（同一秒内、比纪元早 1 纳秒）→ aging → `Run` → 断言 consolidator 调用数仍 1、全局 `MEMORY.md` 不存在；再把 mtime 设成 `epoch+1` → aging → `Run` → 断言调用数 2 且 `MEMORY.md` 含该标记。
9. `TestAllScopesResetDoesNotResurrectProjectMemory`（`pipeline_test.go`）——**缺陷回归（"all" 分支）**：前置同 1；按 `"all"` 入口顺序 `Store.Reset` + `Clear(global)` + 逐 `ListProjectScopes()` `Clear`；再 `Run` → 断言项目 `MEMORY.md` 不存在、模型调用 1、consolidator 调用 1。
10. `TestAllScopesResetKeepsNoOutputConversationUpToDate`（`pipeline_test.go`）——**缺陷回归（无输出会话水位）**：会话抽一次返回空 → `MarkStage1SucceededNoOutput`（行删、job 行留水位）；把假模型换成会产出 `QUIET-REVIVED-MARKER` 的回包；`Store.Reset` + `Clear(global)` + `Clear(project)`；再 `Run` → 断言 `MEMORY.md` 不存在、模型调用仍 1。
11. `TestResetCancelsInFlightStageOneExtraction`（`jobs_test.go`）——**失败路径/并发边界**：`TryClaimStage1Job` 认领后立刻 `ResetScope(project)` → 持旧 token 的 `MarkStage1Succeeded` 必须返回 `updated=false`、重置后该线程的 stage1 行**没有已抽取载荷**（可以是那条零载荷游标行）；同 `updated_at` 再 `TryClaimStage1Job` 必须 `Stage1UpToDate`。
12. `TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`（`jobs_test.go`）——**失败路径（CR611-02c）**：线程有 stage1 行（`project_key = testProjectKey`）且有一条 running 的 stage1 job（持 token），然后会话 `cwd` 被清空（`ProjectScopeForCwd('')` 解析不出项目）；`ResetScope(project)` 后断言该 job 行**仍在**且 `status=done`、`ownership_token=''`、`lease_until=0`，持旧 token 的 `MarkStage1Succeeded` 返回 `updated=false`，该线程的 stage1 行没有非空载荷。同一条用例里还有第二个线程 `other-project-thread`（**跨项目边界，CR611-07**）：它的 `cwd` 仍是 `testCwd`（解析到 `testProjectKey`），但它的 stage1 行 `project_key = ProjectKey("/work/other")`、持有一条 running 的 stage1 job——`ResetScope(testProjectKey)` 后断言该 job 行**仍是** `status=running` 且 `ownership_token` 仍是它自己的 token、它的 stage1 行**仍**保留非空载荷（1 行），即本 scope 的重置不波及另一个项目的 job。
13. `TestResetGlobalRecordsConsumptionEpoch`（`jobs_test.go`）——**契约/存储层**：全局认领并 `MarkGlobalPhase2Succeeded` 后 `ResetScope(GlobalScope())` → 全局 job 行**仍在**，`status=done`、`input_watermark` 落在 `[beforeNanos, nowNanos]`（重置瞬间的**纳秒**纪元）、`finished_at` 落在秒级 `[before, now]`、`lease_until=0`、`ownership_token=''`。
14. `TestResetLeavesThreadsIntact`（`store_test.go`，既有用例更新）——**旧断言兼容**：`Reset(ctx)` 后会话行原样保留；`fb_memory_stage1_outputs` 中非空载荷行数 0；`fb_memory_jobs` 行数 0（该测试无 stage1 job 行，只有一条 project consolidate 行被删）；线程的 stage1 行**保留**且 `last_message_row_id IS NOT NULL`（重置把游标写成 `max(NULL→0, 会话可见 MAX(id)=0)=0`）。

回归包与预期：

- `go test -tags fts5 ./pkg/memory -count=1` → `ok`（含不改的 `instruction_test.go` 两条关键用例）。
- `go test -tags fts5 ./pkg/architecture -count=1` → `ok`（含 `TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`、`TestStateTablesExistInEveryDialectSchema`、`TestTestFilesCorrespondToProductionFiles`、`TestFileNamesHaveAtMostTwoUnderscores`）。
- `go test -tags fts5 ./pkg/run -count=1 -v -run "$MEMRUN"` → 14 条 PASS。
- `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` → 两个包 `ok`（重置入口的两个真实调用方：`TestMemoriesResetGlobalAndProjectScopes`、`TestChatSessionResetMemoriesScopesNeverCross` 等）。
- `./pkg/run` 整包：作者实测本机与基线树都有 5 条**与本计划无关**的既有失败（`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`、`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`，未改动的基线树同样红），其余全绿；执行器若看到**别的**失败或 `pkg/memory` 之外的失败点出现在本计划没碰的文件上 → 按 STOP 6 原样上报。

## Done criteria

- [ ] `git diff --name-only 7d193fea -- .` 只含 In scope 的 7 个文件（`pkg/memory/store.go`、`pkg/memory/storage.go`、`pkg/memory/pipeline.go`、`pkg/memory/store_test.go`、`pkg/memory/jobs_test.go`、`pkg/memory/pipeline_test.go`、`pkg/architecture/testdata/sqlite_sql_snapshot.json`），且 `pkg/memory/jobs.go` **不在** diff 里（它不在可写清单里）；`git status --porcelain -- pkg/memory/store.go pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go pkg/architecture/testdata/sqlite_sql_snapshot.json` 只剩你尚未提交的改动（提交后为空）。
- [ ] `git diff --name-only 7d193fea -- pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/state/schema_migrations.go pkg/state/schema_migrations_test.go | wc -l` == 0（零 schema 变更）。
- [ ] 14 条焦点用例：`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14"` 退出码 0、`grep -c '^--- PASS:'` 恰为 14、`--- FAIL:` 为 0、`no tests to run` 为 0。
- [ ] `go test -tags fts5 ./pkg/memory -count=1` → `ok`。
- [ ] `go test -tags fts5 ./pkg/architecture -count=1` → `ok`，且 `-run '^TestSQLiteStatementsUnchanged$' -v` 恰有 1 条 `--- PASS`。
- [ ] `git diff 7d193fea --stat -- pkg/architecture/testdata/sqlite_sql_snapshot.json` 为 `1 file changed, 8 insertions(+), 5 deletions(-)`，且 `git diff 7d193fea -- pkg/architecture/testdata/sqlite_sql_snapshot.json | grep -c '^[+-][^+-]'` == 13（**带基线 `7d193fea`**：提交后裸 `git diff` 为空，会假红）。
- [ ] `go test -tags fts5 ./pkg/run -count=1 -v -run "$MEMRUN"` 退出码 0、`grep -c '^--- PASS:'` 恰为 14。
- [ ] `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` 两个包都 `ok`。
- [ ] `gofmt -l pkg/memory/store.go pkg/memory/storage.go pkg/memory/pipeline.go pkg/memory/store_test.go pkg/memory/jobs_test.go pkg/memory/pipeline_test.go` 无输出；`go vet -tags fts5 ./pkg/memory` 无输出、退出码 0。
- [ ] 源码断言：`grep -c 'func globalCandidatesChangedSince' pkg/memory/pipeline.go` == 1；`grep -c 'func resetStage1\|func clearStage1Payload\|func closeStage1Jobs' pkg/memory/store.go` == 1（只有 `resetStage1`）；`grep -c 'func syncGlobalPhase2InputsSince' pkg/memory/storage.go` == 1 且 `grep -c 'func syncGlobalPhase2Inputs(roots Roots, globalRoot string)' pkg/memory/storage.go` == 1（2 参数版本保留）；`grep -c 'DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?' pkg/memory/store.go` == 0；`grep -c 'ModTime().After' pkg/memory/pipeline.go` == 0（改成纳秒整数比较）。
- [ ] 提交（若派发简报要求提交）：Conventional Commits、`git commit -s`、footer `Executed-by: <模型显示名>@<effort>`，含快照文件；未 push、未 merge。

## STOP conditions

1. Step 0 的 `Current state` 锚点摘录与目标文件内容不符（内容漂移，不是行号移动），或 `git rev-parse --short HEAD` 不是简报给的基线、或 `git status --porcelain -- <In scope>` 不干净（有别人的未提交改动）。
2. 前置计划契约符号缺失（本计划 `Depends on: none`；若派发简报实际要求叠加前置计划而 `globalCandidatesChangedSince` / `syncGlobalPhase2InputsSince` / `resetStage1` / `memStage1ResetRowsSQL` 的同名符号已在文件里存在，先停）。
3. 实现过程中需要修改任何 Out of scope 文件（尤其 `pkg/memory/jobs.go`、`pkg/memory/control.go`、`pkg/gateway/memories_api.go`、`pkg/tui/chat_slash.go`、`pkg/state/schema*.sql`、`pkg/memory/instruction_test.go`）才能让测试变绿，或发现必须改 `syncGlobalPhase2Inputs` 的 2 参数签名（那会破 `instruction_test.go`）。注意 `pkg/memory/storage.go` **在**本计划的 In scope 内（块 7），不是 STOP 项。
4. 需要状态库结构变更（加表/加列/改列型/升 schema 版本/加迁移），或架构门禁（`TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`、`TestStateTablesExistInEveryDialectSchema`、`fanOutBudgets`/分层门禁）要求超出本计划契约；**绝不**私自加未迁移的列/表，停下来报告。
5. 同一处 Verify 修一次后第二次仍失败；或 Step 1 红态不是 14 条断言红（出现编译失败、某条 PASS、或红态缺失某条 FAIL）。
6. 回归失败点落在本计划没改动的文件/其它计划负责的文件上（例如 `./pkg/run` 出现除上述 5 条既有失败之外的失败、`./pkg/memory` 出现 `instruction_test.go` 的失败）——原样上报完整输出，不修、不回退、不绕过。
7. 快照再生的 diff 出现与本计划无关的 SQLite 语句（别的字面量漂移），或 `go run ./scripts/sqlite-sql-snapshot` 失败/写出被截断、或语句数不是 298。

## Maintenance notes

- **行为权衡（已定死，reviewer 必查）**：
  1. 重置后的项目会话**不会**被重新抽取；它在重置后第一次被提取时走的是**增量**路径（`incremental=true`，`previous` 为清零行或补插的零载荷行 → `previous_extraction` 是空 JSON，既有 `TestStageOneIncrementalInputCarriesAnEmptyPreviousResult` 已钉该形状）。这样空回包走 `AdvanceStage1Watermark` 保留行与游标；若把它改成「无 previous 的首次抽取」，空回包会走 `MarkStage1SucceededNoOutput` 删行并丢游标，下一次新消息又会全量重读——所以**必须**保持 `incremental=true`，不要「顺手」把清零行/零载荷行当无行处理。
  2. 重置把游标推到**会话可见 `MAX(id)`**，所以「抽取之后、重置之前」到来的消息和别的一样被忘掉（不读回）。这是决策「重置忘掉的是历史、不是水位」的直接推论：重置之后的新消息仍从新游标增量读起。
  3. 重置后新消息的认领依赖 `fb_sessions.updated_at` 的秒级粒度：与重置**同一秒**内到达的新消息可能被 `source >= sourceUpdatedAt` 判成 `UpToDate` 而推迟到下一次 updated_at 变化（全流水线本就以秒级 updated_at 为水位，非本计划引入）。**注意这只有秒级碰撞才有问题**：重置把 `source_updated_at` 与 job 的 `last_success_watermark` 抬到会话当前 `updated_at`，一条更晚的 `updated_at` 立刻就能被认领。
  4. 全局重置后全局 scope 的下一次整合受既有 6 小时 cooldown 约束（重置把 job 行关成 `done` 并盖 `finished_at=now` 秒级）：这与稳态全局 pass 的节奏一致；换来的是一条稳定的「纪元」基线：只有**严格晚于**纪元的 `global_candidates.md` 才算新候选，纪元门放行那一趟也只把这些候选拼进 `promotion_candidates.md`。**`"all"` 重置不写纪元**（它把 consolidate 行删掉，`TestResetLeavesThreadsIntact` 与不在 scope 的 `TestStage1OutputsAndConsolidationAreTenantScoped` 都钉 `JobCount==0`），它靠调用方同一步里 `Clear` 掉全部项目根（两条入口都这么做）保证无幸存候选；若将来有调用方只调 `Store.Reset` 而不清目录，那不属于本计划的契约。
  5. 纪元是**纳秒**（`time.Now().UnixNano()` 存进全局 job 的 `input_watermark`），比较也是纳秒（`ModTime().UnixNano() > epoch`）：同一秒内早于重置瞬间写下的候选算已消费。`finished_at` 仍是秒级、`last_success_watermark` 在全局行上无读者（`MarkGlobalPhase2Succeeded` 会把它写成 `MAX(旧值, claim.InputWatermark)`，即纳秒量级，无人读所以无副作用）。项目在重置后**重写**候选文件（即使文本没变）会触发一次全局整合——保守方向；读目录/stat 失败同样 fail-open。
  6. 保留的 stage1 行（含补插的零载荷行）寿命与普通行一致：`PruneStage1Outputs` 以 `COALESCE(last_usage, source_updated_at)` 为龄期在 `MaxUnusedDays`（默认 30 天）后清理；而候选年龄窗口 `MaxRolloutAgeDays` 默认 10 天（配置上限 90 / 365 亦可能交叉，极端配置下保留行被清后旧会话仍可能被认领——与既有「行被 prune 后重抽」同一行为，非本计划引入）。`Status().Stage1Count` 只数非空载荷行，所以零载荷行不会让管理面显示「有记忆」。
  7. 重置不再删 stage1 job 行（`fb_memory_jobs` 里 stage1 行会留一条关闭态行）：它们随会话/项目删除被 `pkg/state/project_store.go:498` 清掉；`Status().JobCount` 在真实入口里无人读（只有测试读），且测试形态未变（相关测试里无 stage1 job 行）。
  8. 补插的零载荷行只对**会话还在、`cwd` 解析得出项目**的线程插入（`fb_memory_stage1_outputs` 的 `project_key` 是 `NOT NULL CHECK <> ''` 且对 `fb_sessions` 有复合外键）；`ProjectScopeForCwd` 解析不出的线程只关 job、不插行（这类会话本来也不会被 `memStage1CandidatesSQL` 选中）。同理，`ResetScope(project)` 只处理「stage-1 行 `project_key` 等于本 scope」（清载荷）或「没有 stage-1 行、`cwd` 解析到本 scope」（关 job + 补零载荷行）的线程：stage-1 行属于**另一个项目**的线程，本 scope 的重置一行都不碰它的 job（CR611-07），那个项目的 job 由那个项目自己的重置/正常生命周期负责。
- **延迟/资源**：`Reset`/`ResetScope(project)` 的 SQL 次数从「1 条 DELETE + 每线程 1 条 DELETE」变为「1 条 SELECT + 每行 1 条 UPDATE + 每行 1 条 MAX 查询 + 1 条 SELECT + 每 job 0–1 条 INSERT + 每 job 1 条 UPDATE」，数量级相同、全在一次事务里；`ResetScope(global)` 由 1 条 DELETE 变成 2 条语句。全局 pass 的新增成本：`globalCandidatesChangedSince` 只在 `epoch > 0` 时跑（每次全局 pass 一次 `os.ReadDir` + 每个项目一次 `os.Stat`，项目数级），`syncGlobalPhase2InputsSince` 在 `since > 0` 时每个项目多一次 `os.Stat`，无网络/无模型调用。
- **并发/取消**：重置会清掉 stage1 job 与全局 job 的 `ownership_token` 并要求 `status='running'`——正在跑的 stage1 抽取完成时写入被拒（行数为 0 → `owned=false`），正在跑的全局 consolidator 在下一次心跳（90s）看到 `owned=false` 后 `cancel()` 掉 `agentCtx`。重置事务与认领事务都写同一批行（SQLite 上 `BeginTx` 的事务遇并发写升级返回 BUSY 而不是交叉写入），两次重置幂等。
- **跨平台**：新增 7 条 SQL 与改写的计数 SQL 全部三方言（SQLite `MAX(a,b)` / MySQL·PG `GREATEST(a,b)`、`COALESCE(?,…)` 占位符按方言写 `$n`）；候选时间的比较用纳秒整数（`UnixNano`），Windows/macOS/Linux 一致（NTFS 100ns 精度不影响方向）；不涉路径分隔符拼接（`filepath.Join`）。
- **回滚**：单提交回滚即可（恢复 `Reset`/`ResetScope` 旧实现、删三组新 SQL 与 `memStage1ZeroRowSQL`、撤 `Status` 计数改动、`storage.go` 回退到原 `syncGlobalPhase2Inputs`、删 `globalCandidatesChangedSince` 与它的调用、随快照一起回退），无数据迁移、无库结构变更，回滚后旧行为立即生效（但保留的占位行与补插的零载荷行会在旧代码下被当成普通空载荷行：旧代码阶段二查询已过滤空载荷，且旧代码的认领闸门在 `source_updated_at == updated_at` 时也判 UpToDate——回滚安全）。
- **刻意延后**：`DeleteThreadMemory`（单线程「忘记这个线程」）仍删行删 job（之后该线程新消息会全量重读）——这不在 F11「重置」语义内，留待后续计划；`pkg/memory/store.go` 的 `SetThreadMemoryMode` 由兄弟计划 620 改；`runStage2` 执行环境隔离与 `pkg/memory/storage.go` 的后续改动由兄弟计划 619（Wave 2）负责——**619 Depends on 611**。

## 评审记录

### 起草 dry-run 自验（作者实跑，第 0 轮）

> 本节是**第 0 轮定稿**时的实跑记录（7 个块 / 8 条用例 / 297 条语句 / `clearStage1Payload`+`closeStage1Jobs` 两个 helper）。第 1 轮评审后的修订以紧随其后的 `### 修订记录（第 1 轮评审后）` 为准；本节中的块号、行号、语句数与两个 helper 名都已被新编号取代（两个 helper 已合并成 `resetStage1`）。

- **基线树与副本**：公共基线 `/private/tmp/memory-plans-gen/base/w1-src`（= `7d193fea`）。作者先在自己的副本 `/private/tmp/memory-plans-gen/scratch/a611`（`python3 /tmp/memory-plans-gen/mktree.py <dir> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`）上实写实跑；随后以**计划定稿的 EDIT 块**做机械回放（`replay.py`）在干净副本上复验：红态副本 `a611-replay`（`--upto-block 3`），绿态副本 `a611-green-tree`（全量回放），mutation 副本 `a611-replay-mut`（都在 `/tmp/memory-plans-gen/scratch/` 下，**按磁盘纪律验证完已删**，下文提到的日志文件同样已删）。下文行号与计数都是**回放副本**上的实测值（行号以回放后的文件为准）。副本 `pkg/gateway/dist` 起初只有 `.gitkeep`，按主控 2026-12-28 通知从主检出 `cp -R <主检出>/pkg/gateway/dist/. "$TREE/pkg/gateway/dist/"` 补齐后 `./pkg/architecture` 才全绿（这是副本准备，不是计划缺陷；执行器用 `Commands you will need` 的 worktree 准备块）。
- **完整回放命令**：
  `python3 /tmp/memory-plans-gen/replay.py --plan plans/611-memory-reset-extraction-watermark.md --tree <副本>` → `OK 611-memory-reset-extraction-watermark.md: edits=7 new_files=0 files=pkg/memory/jobs_test.go,pkg/memory/pipeline.go,pkg/memory/pipeline_test.go,pkg/memory/store.go,pkg/memory/store_test.go`；`--list-blocks` 确认 7 个块（1 store_test、2 jobs_test、3 pipeline_test、4 store SQL、5 store Reset、6 pipeline 分支、7 pipeline 函数）。
- **红态验证（`--upto-block 3`，只回放 3 个测试块）**：回放输出 `edits=3 new_files=0 files=pkg/memory/jobs_test.go,pkg/memory/pipeline_test.go,pkg/memory/store_test.go`。跑 `go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM8"` → **退出码 1；`^--- FAIL:` 计数 = 8，`^--- PASS:` 计数 = 0；`build failed` 0 次；`no tests to run` 0 次**。8 条断言失败原文：
  - `jobs_test.go:65: an extraction in flight completed after the reset: updated=true err=<nil>`
  - `jobs_test.go:110: the global reset dropped the consolidation job row: sql: no rows in result set`
  - `pipeline_test.go:933: the reset project's memory file was written again after the next startup:`（随后打印被写回的 `MEMORY.md`，含 `# Raw Memories` / `the user always wants tabs OLD-PREFERENCE-MARKER`）
  - `pipeline_test.go:1004: the pass after the reset re-read the forgotten history:`（随后打印给模型的历史渲染，含 `"Text":"remember: OLD-PREFERENCE-MARKER"`）
  - `pipeline_test.go:1090: the global reset's memory came back from the surviving candidates:`（随后打印 `# Promotion Candidates` / `- always run tests before saying you are done OLD-CANDIDATE-MARKER`）
  - `pipeline_test.go:1169: the all-scope reset's forgotten memory came back after the next startup:`
  - `pipeline_test.go:1230: the reset conversation's history was extracted again after the reset:`
  - `store_test.go:314: stage-one rows keeping a transcript cursor=0, want the reset row to keep it`
- **绿态验证（全量回放 7 块）**：
  - 8 条焦点用例：`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM8"` → 退出码 0、`^--- PASS:` = **8**、`^--- FAIL:` = 0、`no tests to run` = 0。
  - `go test -tags fts5 ./pkg/memory -count=1` → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（31.0s，含不改的 `instruction_test.go`）。
  - 快照与架构：`go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` → `wrote 297 statements`（基线 295 → 297，+2）；`TestSQLiteStatementsUnchanged` → `--- PASS` ×1、退出码 0；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`（9.7s，全包）。
  - `pkg/run` 记忆相关 14 条：`-v -run "$MEMRUN"` → 退出码 0、`^--- PASS:` = **14**。
  - `go vet -tags fts5 ./pkg/memory` → 无输出、退出码 0；`gofmt -l` 5 个改动 `.go` 文件（`store.go`、`pipeline.go`、`store_test.go`、`jobs_test.go`、`pipeline_test.go`）无输出。
  - 回放副本与基线的文件差异：`diff -rq` 只有 6 个文件（上面 5 个 `.go` + `sqlite_sql_snapshot.json`）——`pkg/memory/jobs.go` 未改（清单内、预期）。
  - `./pkg/run` 整包（在作者副本 `a611` 上跑，耗时 112s）：**5 条与本计划无关的既有失败**（`TestEditOutsideWorkspaceAppliesAfterApproval`、`TestEditInsideAnotherPrimaryWorkspaceStaysRefused`、`TestEditOutsideWorkspaceFromSubagentAsksForApproval`、`TestActionHookRecordsTheRequestingSubagentOnTheAction`、`TestAdoptedReminderCompactionUnique`），在**未改动的基线副本** `a611-base` 上跑同样 5 条红、其余全绿 → 环境性既有失败，不是本计划引入（见 STOP 6）。
- **快照 diff 大小**：JSON 文本行级 diff = **+7 / −5（合计 12 行）**，语句计数 295 → 297（+2）。逐条：
  - 删 5 条：`DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind IN (?,?)`、`DELETE FROM fb_memory_stage1_outputs WHERE agent_id=?`、`DELETE FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`、`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=?`（旧计数 SQL）、`SELECT thread_id FROM fb_memory_stage1_outputs WHERE agent_id=? AND project_key=?`；
  - 加 7 条：`DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`、`SELECT COALESCE(MAX(id),0) FROM fb_messages WHERE session_id=? AND visibility='visible'`、`SELECT COUNT(*) FROM fb_memory_stage1_outputs WHERE agent_id=? AND (TRIM(raw_memory)<>'' OR TRIM(rollout_summary)<>'')`（新计数 SQL）、`SELECT j.job_key, COALESCE(s.cwd,'') FROM fb_memory_jobs AS j LEFT JOIN fb_sessions AS s ...`、`SELECT o.thread_id, o.project_key, o.source_updated_at, o.last_message_row_id, COALESCE(s.updated_at, o.source_updated_at) FROM fb_memory_stage1_outputs AS o LEFT JOIN fb_sessions AS s ...`、`UPDATE fb_memory_jobs SET status=?,finished_at=?,... last_success_watermark=MAX(...),input_watermark=COALESCE(?,input_watermark) ...`、`UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', ...`。
  - 无任何与本计划无关的语句漂移。
- **零 schema 变更核实**：回放副本与基线 `diff -q` 三份 `pkg/state/schema*.sql` 全字节相同；`diff -rq pkg/state <基线>/pkg/state` 无差异（`schema_migrations.go` / `schema_migrations_test.go` 未动）；全仓文件差异只有上面 6 个 In scope 文件。**未加表、未加列、未升 schema 版本、未加迁移**。
- **反证（mutation，均在回放绿态副本的一份副本上做，随后从绿态副本还原被改的文件）**：
  1. **恢复修复前的「删游标/删水位」行为**：`clearStage1Payload` 里把 `memStage1ResetRowSQL` 调用换成 `DELETE FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`，`closeStage1Jobs` 里把 `memResetJobSQL` 换成 `DELETE FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?` → 4 条「重置后复活」用例全红：`TestProjectResetDoesNotResurrectExtractedMemory`（`pipeline_test.go:933`）、`TestResetProjectExtractsOnlyMessagesAddedAfterTheReset`（`:1004`）、`TestAllScopesResetDoesNotResurrectProjectMemory`（`:1169`）、`TestAllScopesResetKeepsNoOutputConversationUpToDate`（`:1230`）。
  2. **只删游标行、保留 job 水位**：仅把 `clearStage1Payload` 的 UPDATE 换成 DELETE → `TestProjectResetDoesNotResurrectExtractedMemory` 红在 `pipeline_test.go:943: stage-one row found=false err=<nil>`、`TestResetProjectExtractsOnlyMessagesAddedAfterTheReset` 红在 `:1004`、`TestResetLeavesThreadsIntact` 红在 `store_test.go:314`——说明「游标行」和「stage1 job 水位」是**两道独立护栏**，缺一不可。
  3. **关掉全局纪元门**（⚠️ 本条已被第 1 轮 mutation 7 推翻：第 1 轮修订后关掉纪元门曾一度仍绿；**第 2 轮 CR611-06 补了「这一趟不写 `promotion_candidates.md`」的断言之后，去门又变红**，见下文 `### 闭环复核与 CR611-06/07 清理`）：`globalCandidatesChangedSince` 首行改 `if epoch <= 0 || true { return true }` → `TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange` 红在 `pipeline_test.go:1090`（全局 `MEMORY.md` 从幸存旧候选重建，含 `OLD-CANDIDATE-MARKER`）。
- **测试片段三问自检**：① helper 签名实读——`newTestStore(t) *Store`、`insertMemoryThread(t, store, id, mode, source, updatedAt)`、`testRoots(t) Roots`、`recordingTranscriptSource{messages}`（每次读把 `afterRowID` 记进 `cursors`，消息 i 的行号 = i+1）、`countingStructuredLLM{message, calls, inputs}`（每次调用才追加 `inputs`）、`Clear(root Root) error`、常量 `phase2CooldownSeconds`；`store_test.go` 用闭包 `count(query string) int` 写三条断言，`jobs_test.go` 用裸 SQL（测试库是 SQLite，与既有测试同写法）；**三个测试文件都不新增 import**（用到的 `os`/`path/filepath`/`strings`/`sync`/`time`/`context`/`appcfg`/`llm` 都已 import）。② fake/触发前置——`Pipeline{Store, Roots, Transcripts, ExtractLLM, Consolidator, Cfg: &appcfg.Root{}, SessionProjectKey}` 满足 `Enabled(Cfg)`（`EffectiveFeatures().Memories` 默认 true）与 `EffectiveMemories()` 默认值（MaxRolloutAgeDays 10 / MinRolloutIdleHours 6 / MaxRolloutsPerStartup 2 / MaxUnusedDays 30）；旧会话 `updated_at = now-8h` 落在候选窗口；测试 2 把会话 `updated_at` 推到 `now-7h`（仍空 6h 以上、且比保留游标行旧值新）以确保被认领；测试 3 用 `SessionProjectKey: ""` 让 `phase2Scopes` 只含全局 scope（`ProjectScope("")` 返回 ok=false）且 store 里没有会话（`ClaimStage1JobsForStartup` 不产生认领）；`ageGlobalConsolidationJob` 只改测试库把 `finished_at` 拨到 cooldown 之外，排除「是 cooldown 挡住」的假绿。③ stub 默认值——`markerConsolidator` 写的 `memory_summary.md` 以 `v1` 开头、正文含 `## User Profile` 小节（`validateConsolidationArtifacts` 与 `summaryBudgetViolations` 均通过，不会触发 repair 多计一次 calls，也不写 `global_candidates.md`）；`countingStructuredLLM` 的 `inputs` 只在 `len(messages)>1` 时追加，`len(inputs)==2` 即两次抽取；`recordingTranscriptSource` 与 `staticTranscriptSource` 的游标语义一致。
- **未跑及原因**：`go test ./...` 全仓全量（单条会超 3 分钟上限，按规则只跑受影响包 `pkg/memory` / `pkg/architecture` + `pkg/run` 记忆用例与整包一次）；MySQL / PostgreSQL 真库（新增 SQL 只经 SQLite 实跑；MySQL/PostgreSQL arm 的正确性由 `TestStatementsHaveDialectArms`/`TestEveryDBXSQLArmIsFilled` 门禁与逐句对照保证，`MAX`↔`GREATEST`、`?`↔`$n` 按既有 arm 惯例书写，且 `memResetJobSQL` 把 `last_success_watermark` 赋值写在 `input_watermark` 之前以避开 MySQL 从左到右赋值读到新值的差异）；Windows/Linux 真机；真实模型会话（改动是库/流水的状态语义，确定性 fake LLM 与 fake consolidator 已覆盖断言）。

### 修订记录（第 1 轮评审后）

第 1 轮冷读评审 5 条 finding，逐条改净并同步全计划。**块数 9（测试块 1–4，生产块 5–9）**，`K_red = 4`，`K_total = 9`；In scope 从 7 项（含 `jobs.go`）变为 7 项（**去掉 `pkg/memory/jobs.go`、加入 `pkg/memory/storage.go`**），可写文件 = 6 个 `.go` + 1 个脚本再生的快照。全部实测都在 `/tmp` 独立副本上做（`python3 /tmp/memory-plans-gen/mktree.py <dir> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`），测完已删。

- **CR611-01（BLOCKER，Step Verify 必红中断）——已修**：原 Step 3 的 Verify 要求 8 条焦点用例全绿（含全局纪元用例），但 `pipeline.go` 的两个块在 Step 4，`--upto-block 5` 实测 `exit=1 / PASS=7 / FAIL=1`，执行器必按 STOP 5 停在 Step 3。现在把 `pipeline.go` 的两个块（新块 8、9）与 `storage.go` 的新块 7 全并入 **Step 3（块 6–9）**，只在块 9 之后统一 Verify；Step 2 仍只回放到块 5、仍是「刻意的不可编译中间态」并保留原说明。步骤编号与全部交叉引用已同步（Step 4 = 再生快照、Step 5 = 收尾核对）。机械验证前缀：`--upto-block 4` = 红态、`--upto-block 5` = 不可编译中间态、`--upto-block 9` = 绿态（实测 `exit=0 / PASS=14 / FAIL=0`、`./pkg/memory` 整包 `ok`）。
- **CR611-02（BLOCKER，F11 仍有复活缺口）——已修，三处**：
  - **(a) 保留行游标滞后**：`resetStage1` 对**每一行**都跑 `memThreadLastMessageRowIDSQL`（会话可见 `MAX(id)`）并 `cursor := max64(row.lastMessageRowID.Int64, lastRowID)`（不再只在 `IS NULL` 时补；`NullInt64.Int64` 为 0 保证既不回退也不留 NULL）；`source := max64(row.sessionUpdatedAt, row.sourceUpdatedAt)` 不回退。新回归 `TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot`（块 4）：重置前写入真实 `fb_messages` row 3（`UNREAD-BEFORE-RESET-MARKER`）→ 重置后 `cursors == [0, 3]`（`[0, 2]` 即红，实测红态 `pipeline_test.go:1311`）。
  - **(b) 无输出会话缺行 / job 水位只抬到认领水位**：`resetStage1` 第二半对「有 stage1 job 行、没有 stage1 行」的会话补插零载荷游标行（新字面量 `memStage1ZeroRowSQL`，列清单与 `memStage1SuccessUpsertSQL` 一致：`raw_memory=''`、`rollout_summary=''`、`rollout_slug=NULL`、`last_message_row_id = 可见 MAX(id)`、`source_updated_at = 会话 updated_at`、`generated_at = now`；**零 schema 变更**），并把 job 的 `last_success_watermark` 抬到 `max(旧值, input_watermark, 会话当前 updated_at)`（`memResetJobSQL` 新增一个下限参数，第三参）。`memStage1JobRowsSQL` 因此多取一列 `COALESCE(s.updated_at,0)`；`memStage1CountSQL` 仍只数非空载荷行（不在 scope 的 `instruction_test.go:1354` 不改也绿，整包实测 `ok`）。两条新回归：`TestResetKeepsNoOutputConversationIncremental`（块 4，重置后只来一条新消息 → `cursors == [0,1]`、输入不含旧标记）与 `TestResetStampsANoOutputJobWatermarkAtTheSession`（块 4，重置前 `updated_at` 推到 `now-7h` → `model.calls` 仍为 1）。
  - **(c) `closeStage1Jobs` 按 cwd 跳过**：两个 helper 合并成 `resetStage1`，关闭条件只跳过「`scope != nil` 且既不在本轮 `cleared` 里、`ProjectScopeForCwd(cwd)` 又解析不出本 scope」的 job——**载荷被本 scope 清空的线程一定关**，cwd 解析失败不再是跳过理由。新回归 `TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`（块 2：有 stage1 行 + running job，`UPDATE fb_sessions SET cwd=''` 后 `ResetScope(project)` → job 行仍在且 `status=done / ownership_token='' / lease_until=0`，持旧 token 的 `MarkStage1Succeeded` 返回 `updated=false`）。
- **CR611-03（MAJOR，全局门放行后旧候选混入 + 纪元秒截断）——已修，三处**：① `storage.go` 新增 `syncGlobalPhase2InputsSince(roots, globalRoot, since int64)`（`since > 0` 时跳过 `ModTime().UnixNano() <= since` 的候选），2 参数的 `syncGlobalPhase2Inputs` 收成一行委托（`instruction_test.go:526` 的调用点不变、签名不变 → 未扩到 `storage_test.go`），`pipeline.go` 改调变体 ⇒ `pkg/memory/storage.go` **加入 In scope**、从 Out of scope 与 STOP 3 里移除；② 纪元改**纳秒**（`ResetScope(global)` 存 `now.UnixNano()`、`finished_at` 仍 `now.Unix()`；`globalCandidatesChangedSince` 与 `syncGlobalPhase2InputsSince` 都比 `UnixNano()`），`MarkGlobalPhase2Succeeded` 只写 `last_success_watermark`（全局行无读者，无副作用）；③ 两条新回归：`TestGlobalResetDropsCandidatesNotRewrittenAfterIt`（块 4，alpha 旧候选不动、只有 beta 重写 → `promotion_candidates.md` 与全局 `MEMORY.md` 含 beta 新标记、不含 alpha 旧标记）与 `TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution`（块 4，纪元必须是纳秒量级；候选 mtime 设在 `epoch-1ns`（同一秒内）不得触发整合，`epoch+1ns` 必须触发）。计划里注明「**619（Wave 2）Depends on 611 并会继续改 `storage.go`**」，未替 619 设计。
- **CR611-04（MAJOR，Done 裸 `git diff` 提交后假红）——已修**：Done 的两条快照判据都带基线 `7d193fea`（`git diff 7d193fea --stat -- ...` 与 `git diff 7d193fea -- ... | grep -c '^[+-][^+-]'`），数字改为修订后实测：`1 file changed, 8 insertions(+), 5 deletions(-)`、内容行 **13**、语句数 **295 → 298（+3）**（由官方脚本 `go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` 在绿树再生后实测）；Step 4 的裸 `git diff --stat` 保留并注明「提交前跑」。
- **CR611-05（MINOR，`jobs.go` 列在 In scope 却没改）——已修**：`pkg/memory/jobs.go` 从可写 In scope 移出（保留「只读参考」一节），Drift check / Step 0 / Step 5 / Done criteria 的路径清单同步；`sqlite_sql_snapshot.json` 在 In scope 注明「**脚本再生，无回放块**」。

**红态实测（`--upto-block 4` 回放副本）**：`replay.py --upto-block 4` → `OK ... edits=4 files=pkg/memory/jobs_test.go,pkg/memory/pipeline_test.go,pkg/memory/store_test.go`；`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14"` → **exit=1、`^--- PASS:` = 0、`^--- FAIL:` = 14、`build failed` = 0、`no tests to run` = 0**。14 条失败断言原文（行号即块 1–4 回放后的行号，Step 1 与 Root cause 两处同表）：`jobs_test.go:65 / :124 / :185`、`pipeline_test.go:933 / :1004 / :1090 / :1177 / :1238 / :1319 / :1384 / :1446 / :1523 / :1582`、`store_test.go:314`（逐条消息见 Step 1「逐条失败断言」）。

**绿态实测（全量回放 9 块，副本 `rev611-verify`）**：`replay.py` → `OK 611-memory-reset-extraction-watermark.md: edits=9 new_files=0 files=pkg/memory/jobs_test.go,pkg/memory/pipeline.go,pkg/memory/pipeline_test.go,pkg/memory/storage.go,pkg/memory/store.go,pkg/memory/store_test.go`。

- 14 条焦点用例：**exit=0、`^--- PASS:` = 14、`^--- FAIL:` = 0、`no tests to run` = 0**。
- `go test -tags fts5 ./pkg/memory -count=1` → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（19.9s，含不改的 `instruction_test.go` 两条关键用例）。
- `go vet -tags fts5 ./pkg/memory` → 无输出、exit 0；`gofmt -l` 6 个 `.go` 文件无输出。
- 快照与架构：`go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` → **`wrote 298 statements`**（基线 295 → 298）；与基线 `diff` = **8 增 / 5 删 = 13 行**（删 5 条旧语句、加 8 条：`DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`、`INSERT INTO fb_memory_stage1_outputs(...) VALUES(?,?,?,?,'','',NULL,?,?)`、`SELECT COALESCE(MAX(id),0) FROM fb_messages ...`、新 `SELECT COUNT(*) ... TRIM(...)`、`SELECT j.job_key, COALESCE(s.cwd,''), COALESCE(s.updated_at,0) ...`、`SELECT o.thread_id, o.project_key, ... COALESCE(s.updated_at, o.source_updated_at) ...`、新 `UPDATE fb_memory_jobs SET status=?,... MAX(COALESCE(...),COALESCE(?,0)) ...`、新 `UPDATE fb_memory_stage1_outputs SET source_updated_at=?, raw_memory='', ...`；无无关语句漂移）；`-run '^TestSQLiteStatementsUnchanged$' -v` → `--- PASS` ×1、exit 0；`go test -tags fts5 ./pkg/architecture -count=1` → `ok`（6.1s）。
- `pkg/run` 记忆相关 14 条：`-v -run "$MEMRUN"` → **exit 0、`^--- PASS:` = 14**。
- `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` → **两个包都 `ok`**（`pkg/gateway` 1.9s、`pkg/tui` 4.2s）。
- 未跑：`./pkg/run` 整包（第 0 轮已在未改动基线上核实那 5 条环境性既有失败；本轮改动只在 `pkg/memory` 与新 `storage.go` 变体，`pkg/run` 的记忆 14 条已绿）、`go test ./...` 全仓（单条超 3 分钟上限）、MySQL/PostgreSQL 真库、Windows/Linux 真机、真实模型会话。

**反证（mutation，全部在绿态副本上做、每次跑完立即从备份还原；`gofmt` 与还原后复跑确认无残留）**：

1. `store.go` 里 `cursor := max64(row.lastMessageRowID.Int64, lastRowID)` 改成 `cursor := row.lastMessageRowID.Int64`（+`_ = lastRowID`）→ `TestResetAdvancesTheKeptCursorPastMessagesTheResetForgot` 红在 `pipeline_test.go:1311`（重置前未抽取的消息被读回）。**证明 (a) 的推进是承重的**。
2. `store.go` 里补插零载荷行的 `if !withRow[job.jobKey] && resolvable {` 改成 `if false && ...` → `TestResetKeepsNoOutputConversationIncremental` 红在 `pipeline_test.go:1376`。**证明 (b) 的零载荷游标行承重**。
3. `store.go` 里关闭条件去掉 `!cleared[job.jobKey] &&`（只按 cwd 解析）→ `TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves` 红在 `jobs_test.go:115: stage-one job after reset = status="running" ownership="8caf37ac-…" lease_until=…, want a closed, unowned row`。**证明 (c) 的 `cleared` 条件是承重的**。
4. `storage.go` 里 `if since > 0 {` 改成 `if false && since > 0 {` → `TestGlobalResetDropsCandidatesNotRewrittenAfterIt` 红在 `pipeline_test.go:1515`（alpha 的旧候选被重新收进 `promotion_candidates.md`）。**证明过滤变体（CR611-03①）承重**。
5. `store.go` 里把 `ResetScope(global)` 的 `now.UnixNano()` 两处改回 `now.Unix()` → `TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution` 红在 `pipeline_test.go:1582: the reset recorded input_watermark=1798450123, want the instant it happened at in nanoseconds (…)`。**证明纪元精度（CR611-03②）被测试钉住**。
6. `store.go` 里把 `memStage1ResetRowSQL` 的 UPDATE 换成 `DELETE FROM fb_memory_stage1_outputs WHERE thread_id=? AND agent_id=?`（第 0 轮的缺陷形状）→ `TestProjectResetDoesNotResurrectExtractedMemory` 红在 `pipeline_test.go:943: stage-one row found=false err=<nil>`、`TestResetLeavesThreadsIntact` 红在 `store_test.go:314`。**证明「清载荷保留行」不能退回「删行」**。
7. **一条曾经不承重的守卫（第 2 轮 CR611-06 清理后已重新承重）**：第 1 轮这棵树上，`globalCandidatesChangedSince` 首行改成 `if epoch <= 0 || true {`（把纪元门整个关掉）后 `TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange` **当时仍然绿**（exit 0）——因为修订后真正挡住旧候选的是 `syncGlobalPhase2InputsSince` 的纪元下限（mutation 4 证明它承重），门只是短路：门不通过时不写 `promotion_candidates.md`、不跑那次 sync。第 0 轮的记录「关掉门就红」在第 1 轮修订后不成立，按实测更正。**第 2 轮（CR611-06）在重置后那一趟补了「全局目录里没有 `promotion_candidates.md`」这条断言**（`syncGlobalPhase2InputsSince` 无论 `found` 真假都会 `writeFileAtomic` 写它），于是同一条 mutation 现在**红**在新增断言上：`pipeline_test.go:1101: a global pass with no new candidate still wrote promotion_candidates.md: stat err=<nil>`（该轮三局实测 FAIL=1 PASS=2，另两条全局用例仍绿）。**纪元门由该断言钉住**。

**测试片段三问自检（第 1 轮新增部分）**：① helper 签名实读——`appendStoredTurn(t, store, threadID, role, text)` 纯 SQL 插 `fb_messages(session_id,role,content,created_at)`（`visibility` 走默认 `'visible'`，与 `memThreadLastMessageRowIDSQL` 的过滤一致），假 transcript 的消息顺序与之一一对应（消息 i 的行号 = `i+1`）；`jobs_test.go` 的新断言用裸 SQL 扫 `string`/`int64`，**不引入 `database/sql`**；新增用例同样**不新增 import**（`pipeline_test.go` 已有 `os`/`path/filepath`/`strings`/`sync`/`context`/`time`/`appcfg`/`llm`）。② fake/触发前置——零载荷行只在「有 job 行、没有 stage1 行、会话还在且 cwd 解析得出项目」时插入（`insertMemoryThread` 的 `cwd=testCwd` 解析回 `testProjectKey`）；`TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves` 的 `TryClaimStage1Job(..., now-8*3600+1, ...)` 用比行 `source_updated_at` 大 1 的值触认真认领（否则会被 `source >= sourceUpdatedAt` 判 `UpToDate`）；`ageGlobalConsolidationJob` 在每次全局 `Run` 前都调用，排除「是 cooldown 挡住」；两条全局用例都先用第一趟 pass 建立 `MEMORY.md` 基线，证明「真的提升过」。③ stub 默认值——`markerConsolidator` 把 `raw_memories.md` 与 `promotion_candidates.md` 正文写进 `MEMORY.md`，所以断言既能看 alpha 旧标记也能看 beta 新标记；`TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution` 的纪元重试循环（最多 8 次）只为避开「重置瞬间正好落在整秒」这一 1e-9 情况，实测第一次即取得带小数的纪元。

### 闭环复核与 CR611-06/07 清理（第 2 轮，作者实跑）

闭环评审已给 **APPROVE**（CR611-01..05 全部 CLOSED；要点：Step Verify 顺序已无必红中断、F11 三处复活口子全部堵住并各有红→绿证据、全局纪元改为纳秒精度且过滤变体只带新候选、Done 判据带基线 `7d193fea`、`jobs.go` 已移出 In scope）。闭环同时提出 2 条新 MINOR（CR611-06 / CR611-07），本轮**只清这两条**：**块数仍 9（测试块 1–4，生产块 5–9），`K_red = 4`、`K_total = 9`，焦点测试仍 14 条（两处修法都落在既有测试函数内，没有新增测试函数）**，In scope 不变（`pkg/memory/{store,storage,pipeline}.go` + `store_test.go`/`jobs_test.go`/`pipeline_test.go` + 脚本再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）。全部实测都在 `/tmp` 独立副本上做（`python3 /tmp/memory-plans-gen/mktree.py <dir> --from-tree /private/tmp/memory-plans-gen/base/w1-src --go`），测完已删；跑的是**本轮最终计划文本**。

- **CR611-06（MINOR，纪元门 `globalCandidatesChangedSince` 无测试钉住 + 评审记录旧 mutation 说法矛盾）——已修**：把门对旧候选的短路做成**可观测**——`syncGlobalPhase2InputsSince` 无论 `found` 真假都会 `writeFileAtomic` 写 `promotion_candidates.md`（`storage.go:80`），门拦住则那一趟根本不进 `else if` 分支。做法：在块 3 的 `TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange` 重置后那一趟（`consolidator.callCount() != 1` 断言之后、改写候选之前）加
  `if _, err := os.Stat(filepath.Join(globalRoot.MemoryRoot, promotionCandidatesFileName)); !os.IsNotExist(err) { t.Fatalf("a global pass with no new candidate still wrote %s: stat err=%v", promotionCandidatesFileName, err) }`
  （用包级常量 `promotionCandidatesFileName` 与测试里已有的 `globalRoot.MemoryRoot`；**不新增测试函数、不新增 import**，14 条计数与红态 14 FAIL 不变）。评审记录里两处矛盾说法已按实测更正：第 0 轮 mutation 3 前注明「已被第 1 轮 mutation 7 推翻，第 2 轮补断言后重新承重」；第 1 轮 mutation 7 更新为「补断言后去门会红」并写上实测输出。
- **CR611-07（MINOR，块 6 `resetStage1` 关闭条件会把别的项目的 stage1 job 也关掉）——已修**：块 6 跳过条件加 `!withRow[job.jobKey]`，即
  `if scope != nil && !cleared[job.jobKey] && !(resolvable && resolved.Key == scope.Key && !withRow[job.jobKey]) { continue }`
  ——「`cwd` 解析到本 scope」的豁免**只适用于没有 stage-1 行的无输出会话**；stage-1 行属于另一个项目的线程（`cleared`=false 且 `withRow`=true），本 scope 的重置不再关它的 job、也不抬它的 `last_success_watermark`（不丢数据，但此前确实波及 B 项目的 job；注释同步说明）。计划正文同步改：`## Owner decisions` 定死路线、`## Root cause and evidence` 第 9 条第 3 个 bullet、Step 3 的块 6 说明、`## Test plan` 第 12 条、`## Maintenance notes` 第 8 条。测试落在**既有** `TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`（块 2）里：再加一个线程 `other-project-thread`（`cwd = testCwd` → 解析到 `testProjectKey`，但 stage-1 行 `project_key = ProjectKey("/work/other")`、持一条 running 的 stage-1 job），`ResetScope(testProjectKey)` 后断言该 job 行**仍** `status=running` 且 `ownership_token` 仍是它自己的 token、它的 stage-1 行仍有非空载荷（1 行）。不新增测试函数 → 14 条计数不变。

**实测（最终计划文本，`/tmp` 副本）**：

- 块清单：`replay.py --list-blocks` → **9 块**，目标文件 `pkg/memory/store_test.go`、`jobs_test.go`、`pipeline_test.go`、`store.go`、`storage.go`、`pipeline.go` ⊆ In scope。
- 红态（`--upto-block 4`）：replay `OK ... edits=4`；`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM14"` → **exit=1、`^--- FAIL:` = 14、`^--- PASS:` = 0、`build failed` = 0、`no tests to run` = 0**。本轮新增的断言使 `jobs_test.go` 与 `pipeline_test.go` 后半段行号后移，Root cause 与 Step 1 两处逐条失败表的行号已同步为本轮实测：`jobs_test.go:65 / :124 / :185`、`pipeline_test.go:933 / :1004 / :1090 / :1177 / :1238 / :1319 / :1384 / :1446 / :1523 / :1582`、`store_test.go:314`（**上文第 0 / 第 1 轮记录里的行号是本轮加断言之前的旧行号**：`jobs_test.go` +12 / +26，`pipeline_test.go` 自 `TestAllScopesResetDoesNotResurrectProjectMemory` 起 +8）。
- 绿态（全量回放 9 块）：replay `OK ... edits=9`；MEM14 → **exit=0、`^--- PASS:` = 14、`^--- FAIL:` = 0、`no tests to run` = 0**；`go test -tags fts5 ./pkg/memory -count=1` → `ok`（28.9s，含不改的 `instruction_test.go`）；`go vet -tags fts5 ./pkg/memory` → 无输出、exit 0；`gofmt -l` 6 个改动 `.go` 文件无输出。
- 快照与架构（绿树）：`go run ./scripts/sqlite-sql-snapshot -out pkg/architecture/testdata/sqlite_sql_snapshot.json` → **`wrote 298 statements`**（基线 295 → 298）；与基线 diff = **8 增 / 5 删 = 13 行**（与 CR611-04 记录一致，本轮未改任何 SQL 字面量）；`go test -tags fts5 ./pkg/architecture -count=1 -run '^TestSQLiteStatementsUnchanged$' -v` → `--- PASS` ×1、exit 0。
- **反证（mutation，在绿树的一份副本上做，做完即删）**：
  1. **CR611-06**：`pkg/memory/pipeline.go:669` 的 `if epoch <= 0 {` 改成 `if epoch <= 0 || true {` → **`--- FAIL: TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange`**，`pipeline_test.go:1101: a global pass with no new candidate still wrote promotion_candidates.md: stat err=<nil>`；同轮另两条全局用例（`TestGlobalResetDropsCandidatesNotRewrittenAfterIt`、`TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution`）仍 PASS（exit=1、FAIL=1、PASS=2）。**证明纪元门现在被新断言钉住**（上一轮同一条 mutation 曾仍绿）。
  2. **CR611-07**：`pkg/memory/store.go:891` 的条件改回旧版 `... && !(resolvable && resolved.Key == scope.Key) {`（去掉 `!withRow[job.jobKey]`）→ **`--- FAIL: TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`**，`jobs_test.go:146: another project's stage-one job after the reset = status="done" ownership="", want the running row left alone`（exit=1、FAIL=1、PASS=1，`TestResetCancelsInFlightStageOneExtraction` 仍绿）。**证明「重置 A 不波及 B 项目的 job」被测试钉住**。
- **本轮新增断言的测试片段三问自检**：① 符号实读——`promotionCandidatesFileName` 是 `pkg/memory/storage.go:25` 的包级常量、`globalRoot.MemoryRoot` 是块 3 测试里已有的 `Root` 字段、`withRow` 是 `resetStage1` 第一半已收集的 map、`jobStatusRunning` 定义在 `jobs.go:21`、`ProjectKey("/work/other")` 与 `instruction_test.go:960` 的 `ProjectKey("/work/beta")` 同写法；两处都**不新增 import、不新增测试函数**。② fake/触发前置——新断言放在 `Clear(globalRoot)` 之后、`ageGlobalConsolidationJob(t, store)` 让认领真可达之后：门放行则 `syncGlobalPhase2InputsSince` 必写 `promotion_candidates.md`（`found=false` 也写），门拦住则整条 `else if` 不进；`other-project-thread` 的 claim 用 `now-8*3600+1`（比行 `source_updated_at` 大 1，否则被判 `UpToDate`），`maxRunning=2` 让两条 claim 都成功（`memJobClaimSQL` 的 `COUNT(*) < maxRunning`）。③ stub 默认值——`markerConsolidator` 只写 `MEMORY.md`/`memory_summary.md`，不写 `promotion_candidates.md`，新断言不会被 stub 自身污染。
- **未跑及原因**：`./pkg/run` 记忆用例、`./pkg/gateway`/`./pkg/tui` 的 `Memor` 用例（本轮只加两处测试断言与一处跳过条件，语义见上；第 1 轮已在同一 9 块绿树上跑过并全绿）、`go test ./...` 全仓（单条超 3 分钟上限）、MySQL/PostgreSQL 真库、Windows/Linux 真机、真实模型会话。

（后续冷读评审记录由 reviewer/advisor 追加）
- **CR611-06 / CR611-07 focused 闭环（同一评审员）**：`VERDICT: APPROVE`，两条均 `CLOSED`。实跑：块 3 新断言在回放树测试体内（`pipeline_test.go:1101`），mutation `epoch <= 0 || true` → 唯一失败 `TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange`（14 条中 FAIL=1/PASS=13），恢复后 14/14；块 6 条件 `!withRow[job.jobKey]` 在 `store.go:891`，mutation 去掉它 → 唯一失败 `TestResetClosesTheJobOfARowWhoseCwdNoLongerResolves`（`jobs_test.go:146` `status="done" ownership=""`），原有 `cleared`/同 scope 关闭路径仍绿；`--list-blocks` 9 块/K_red=4、红 `--upto-block 4` 14 FAIL、绿 `MEM14` 14 PASS、`./pkg/memory` ok(35.0s)、`gofmt` 空、`go vet` exit 0、快照 `wrote 298 statements`（8 增/5 删/13 行）与 `TestSQLiteStatementsUnchanged` PASS×1；测试函数计数 +13 新函数 +1 既有 = 仍 14 条；正文条件文本 5 处与代码块一致；无 `/Users/`、STOP 1–7 无悬空。未跑项：`--upto-block 5` 编译失败态（上一轮已核实、块 5 未改）、`./pkg/run` MEMRUN 与 gateway/tui Memor（上一轮同一 9 块树已绿）、整包 `./pkg/run`、MySQL/PG 真库、全仓 `./...`。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。`$MEM14` 14 PASS、`$MEMRUN` 14 PASS、`pkg/memory` `ok 12.841s`、`pkg/architecture` `ok 5.324s`（含 `TestSQLiteStatementsUnchanged`）、`pkg/gateway` / `pkg/tui -run Memor` ok；源码断言全中（`globalCandidatesChangedSince` = 1、`resetStage1` 单一 helper = 1、`syncGlobalPhase2InputsSince` = 1 且 2 参版保留 = 1、已删的死 SQL = 0、`ModTime().After` = 0）；schema 五文件零改动。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-611-reset-watermark`，提交 `ecc47ee7`（`fix(memory): keep extraction watermarks across memory reset so forgotten memories stay forgotten`）。
- **收口**：ff-only 落 dev `ecc47ee7`（未 push）；worktree/分支已删。
- **快照裁决（STOP 7）**：计划写「语句数不是 298 即 STOP」，实测基线 295（`7d193fea`）、本批基线 `4c498d68` 已是 300（早于本批的 `3d6939ce`/`6909bc3a` 加了 5 条），本计划 diff 恰 `+8/−5`（13 内容行且都是自己的 SQL）→ `300+3=303` 成立，判**不触发**，按计划 intent 放行。
