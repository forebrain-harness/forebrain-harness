# Plan 619: 阶段二整合在隔离工作区执行，杜绝重置后的孤儿写回（F12）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (round 1 REVISE → 修订 → 闭环评审 APPROVE)

> **Executor instructions**: 逐步执行本计划，每一步的 Verify 都要看到预期结果再进下一步。遇到 `STOP conditions` 任何一条立即停止，在报告里附上命令与完整输出，不得自行发挥、不得顺手改别的文件/别的符号。不要改 `plans/README.md` 与本计划文件（由 reviewer 维护状态）。不要 `git stash` / `git checkout --` / `git worktree` / `git push` / `git merge`。所有补丁都以「EDIT 块」的形式写在 Steps 里，逐块照抄执行（`replay.py` 可机械回放）。
>
> **Drift check (run first)**:
> `git status --porcelain -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go`
> 必须为空（干净 worktree；若派发简报说明主检出里有别的未提交修复，那些文件不在本清单里，属预期）。
> 再对照 `## Current state` 的逐段函数摘录（`func (...)` 签名 + 摘录文本）核对这四个文件；摘录内容（不是行号）对不上 → `STOP 1`。
> `Depends on: plans/611-memory-reset-extraction-watermark.md`：611 合入后应有 `syncGlobalPhase2InputsSince`（`pkg/memory/storage.go`）、`globalCandidatesChangedSince`（`pkg/memory/pipeline.go`）、`resetStage1`（`pkg/memory/store.go`）——这些是**预期状态**，Step 0 有逐条核对命令；缺失 → `STOP 2`。
> 从 `7d193fea` 切出的干净 worktree 不含主检出里未提交的「Recall 未引用 Excerpt 单行改多行」修复（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/...`）属**预期**；本计划 `Current state` 摘录不涉及 `excerptOf` 段，也不碰那三个文件。

## Status

- **Priority**: P0
- **Effort**: M
- **Risk**: MED（把 `runStage2` 整趟工作区从活根搬到隔离副本 + 新增一条「变更集发布」写路径（新增/修改/删除三类动作）+ 每条失败路径都要清理临时目录；**不改 SQL 字面量、不改 schema、不改 `jobs.go`/`store.go`**；回归面 = `pkg/memory` 全包（含不在 In scope 的 `instruction_test.go` 里 6 条 `runStage2` 用例与 `TestNotesCapturedDuringConsolidationStayPending`）、`pkg/run` 记忆用例、`pkg/gateway`/`pkg/tui` 的 `Memor` 用例）
- **Depends on**: `plans/611-memory-reset-extraction-watermark.md`
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/for-619`，= w1-src + 611 最终 9 块 + 611 Step 4 再生的 `pkg/architecture/testdata/sqlite_sql_snapshot.json`（298 语句），因此 `TestSQLiteStatementsUnchanged` 必须绿）

## Owner decisions

- **覆盖发现 F12**（审计本批 F12：「重置后在飞的阶段二把整合结果写回已清空的活根」）。定死契约，**不给执行器二选一**：
  1. **整趟阶段二在隔离副本里跑**：认领作业、选 stage-1 行、准备 git 基线、同步生成输入（`raw_memories.md` / `rollout_summaries/*` / `promotion_candidates.md`）、取工作区 diff、写 `phase2_workspace_diff.md`、测量 summary 预算、`RunMemoryConsolidation`（含修复轮）、`validateConsolidationArtifacts` ——**全部**发生在临时目录里的副本上；**活根在这段时间内一行不写**（唯一例外是 publish 前的 `os.MkdirAll(root.MemoryRoot)`，它只保证目录存在，不写内容）。
  2. **发布（publish）只在两个条件都成立之后**：产物校验通过，**且**在 publish 之前最后再确认一次仍持有本 scope 的 consolidation 作业所有权（既有代码里 `owned, err := p.Store.HeartbeatGlobalPhase2(ctx, scope, claim.OwnershipToken)` 那次确认，位置保持在 publish 之前）。publish 只应用「隔离副本相对它自己的 git 基线报告的变更集」：新增/修改按文件原子替换（`writeFileAtomic`），删除按文件删除（`os.Remove`，`IsNotExist` 忽略）。**不镜像删除活根**：副本里没有的活根文件一律不动（pass 期间用户在活根新写的 note 必须留下）。
  3. **失主/重置/取消/失败一律不发布**：心跳丢失、`HeartbeatGlobalPhase2` 返回 `owned=false`、`ctx` 取消、consolidator 报错、产物校验失败、summary 读取失败 —— 任一条都走既有 `fail(...)` 并丢弃副本，**活根保持重置后的空状态**。
  4. **临时目录**：`os.MkdirTemp("", "forebrain-memory-pass-")`（系统临时目录，不在任何 `memories/` 目录里 —— 那里会被 `Roots.ListProjectScopes` 当成一个项目 scope）。创建成功后**立刻** `defer workspace.discard()`（`os.RemoveAll`），成功/失败/失主/取消每条出口都清理；`RemoveAll` 失败只 `slog.Warn`，不得让 pass 失败（临时目录残留是可观测告警，不是用户负载的失败）。
  5. **字节相同的文件不重写**：publish 读目标文件，若内容与副本一致就跳过写入。这是「pass 期间写下的 note 仍待整合（pending）」的承重条件：重写会把它的 mtime 推到 snapshot 之后又换到当前时刻，且白写磁盘。
  6. **`phase2_workspace_diff.md` 绝不发布**（`path == phase2WorkspaceDiffFile` 的路径直接跳过）。它仍是副本里的提示文件，模型照旧读它。
  7. **不新增持久化状态、零 schema 迁移、零 SQL 字面量改动**；`pkg/memory/jobs.go` 与 `pkg/memory/store.go` **一行不改** —— 失主判定复用既有 `HeartbeatGlobalPhase2`（`status='running' AND ownership_token=?`，`jobs.go:836`）与 `MarkGlobalPhase2Succeeded` 的 ownership 守卫（`jobs.go:873`）。重置之所以让在飞的 pass 失主，靠的是 611 已落地的语义：`ResetScope(project)` 删掉该项目的 consolidate job 行（`store.go:774`），`ResetScope(global)` 把该行关成 `done` 并清掉 `ownership_token`（`store.go:780-785`）。
  8. **跳过路径（无输入 + 无 extension 输入 + 无既有产物）丢弃副本、不发布**：这带来的行为变化如实定死为契约（不是缺陷）：这种 pass 不再把 `raw_memories.md` / `promotion_candidates.md` 写进活根，也不再在活根清理过期的 `rollout_summaries/*.md` 与超过 7 天的 extension resource。理由：这两个文件是整合**输入**（`raw_memories.md` 逐字带着 stage-1 记忆正文），重置后它们在活根里出现就是孤儿写回；清理是 housekeeping，下一个真正发布的 pass 会在 `syncPhase2WorkspaceInputs` 里补做。
  9. **publish 之后 `MarkGlobalPhase2Succeeded` 返回 `owned=false` 时只告警**（`slog.Warn("memory consolidation published after its scope was reset", ...)`），不回滚、不清空活根。这是唯一残余窗口（从最后一次所有权确认到 publish 完成，毫秒级；模型跑了几分钟的那段已被隔离彻底封住），回滚只可能删掉用户刚写下的 note，绝不能做。
  10. **本计划的测试不依赖 `MarkGlobalPhase2Failed` 的落库结果**（见下一条发现）。失败 pass 的判据是「活根没被写 + 副本已删 + 作业行不是 `done`」。
- **相邻既有缺陷（不修，只报告）**：`MarkGlobalPhase2Failed`（`pkg/memory/jobs.go:911-933`）在所有方言上都执行失败 —— `memPhase2FailSQL` 的 SQL 已以 `ownership_token=?` 结尾（`jobs.go:257-264`），`ownershipClause` 又直接拼上 `ownership_token=?`，中间**缺 ` AND `**，SQLite 上实测报 `near "ownership_token": syntax error`（`allowUnowned=true` 时报 `near "(": syntax error`）。后果：失败的阶段二作业行永远停在 `running`（直到 1 小时租约过期），`last_error`/`retry_at`/`retry_remaining` 都不落库。该缺陷在 `7d193fea` 就存在（`jobs.go` 与基线逐字一致，不是 611 引入），`pkg/memory/jobs.go` 不在本计划 In scope，**按 STOP 3 不要顺手修**；本计划只保证失败的 pass 不写活根。

## Why this matters

记忆阶段二整合是一次模型 run，从几秒到几分钟。用户在这段时间里点了「清空记忆」（TUI `/memories reset`，或 Web/设置页的 reset）——重置把磁盘上的记忆根清空、把 store 里的行清掉——然后那段还在跑的整合照样把 `MEMORY.md` 与 `memory_summary.md` 写回**那个刚被清空的目录**：用户看到「清空成功」，下一次打开记忆面板/下一次回合召回里，刚被要求忘掉的内容原样回来了。更糟的是失败路径也一样：consolidator 报错或被取消后，它已经写了一半的文件留在活根里，下一次 pass 会在半截产物上继续整合。修后：整合在副本里跑，只有校验通过且仍持有该 scope 作业的 pass 才把变更发布回活根；重置、失主、取消、失败一律不发布，活根保持干净，副本任何出口都被删掉。

## Root cause and evidence

发现的编号：**F12**。**触发 → 中间函数 → 症状（逐环源码，均已在基线树核对；行号取自基线树，只作参考）**：

1. **触发入口**（两条，改动都在 Out of scope）：Web/REST `pkg/gateway/memories_api.go:131-136` 的 `clearScope` 先 `s.MemoryStore.ResetScope(r.Context(), target)` 再 `memory.Clear(roots.Scope(target))`；`"all"` 走 `Store.Reset`（`:155`）再逐 scope `Clear`（`:159-173`）。TUI `pkg/tui/chat_slash.go:1530-1577` 的 `ResetMemories` 同样 `ResetScope`（`:1548`、`:1553`）/`Reset`（`:1560`）+ `memory.Clear`。重置的「文件这一半」是 `pkg/memory/control.go:54-65` 的 `Clear` → `ClearRootContents(root.MemoryRoot)`（`control.go:10-35`，删掉根目录下**每个**条目）。
2. **重置的「store 这一半」让在飞 pass 失主**（611 的语义，不动）：`ResetScope(project)` 用 `memStage1JobDeleteSQL` 删掉该项目的 consolidate job 行（`pkg/memory/store.go:774`）；`ResetScope(global)` 重新 enqueue 并把全局行关成 `done`、清掉 `ownership_token`、把重置瞬间记进 `input_watermark`（`store.go:779-786`）。
3. **阶段二在活根上就地跑**：`runStage2`（`pkg/memory/pipeline.go:462-651`）在 `root := p.Roots.Scope(scope)` 上直接开工：`prepareMemoryWorkspace(ctx, root.MemoryRoot)`（`:475`，在活根里建 `.git` 基线）→ `syncPhase2WorkspaceInputs(root.MemoryRoot, rows)`（`:494`）/ `syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, ...)`（`:499`，把 `raw_memories.md` / `rollout_summaries/*` / `promotion_candidates.md` 写进活根）→ `memoryWorkspaceDiff(ctx, root.MemoryRoot)`（`:528`）→ `writeMemoryWorkspaceDiff(root.MemoryRoot, diff)`（`:539`）→ `SummaryPath(root)` 测量（`:555`）→ `RunMemoryConsolidation(agentCtx, root, prompt)`（`:598`）→ `validateConsolidationArtifacts(root.MemoryRoot)`（`:602`）→ 必要时修复轮（`:617`、`:621`）→ `resetMemoryWorkspaceBaseline(ctx, root.MemoryRoot, snapshot)`（`:643`）→ `MarkGlobalPhase2Succeeded`（`:649`）。
4. **consolidator 的全部文件系统就是那个活根**：`pkg/run/memory_llm.go:265-297`（Out of scope）`state := tool.NewState(root.MemoryRoot)` + `state.ConfineToRoot(root.MemoryRoot)` + `tool.AgentToolRuntime{WorkspaceRoot: root.MemoryRoot, YOLO: true}` —— 模型写的 `MEMORY.md` / `memory_summary.md` / note 逐字落在它被交给的 `root.MemoryRoot`。所以本轮 pass 的每一次写盘都是对**活根**的直接写。
5. **模型不认取消**：心跳协程（`pipeline.go:571-591`）每 90 秒 `HeartbeatGlobalPhase2` 一次，失主才 `cancel()` `agentCtx`；而一个已经在跑工具调用的模型回合不会因为 `ctx` 取消就停下它已经发出的写文件动作，最终仍可能返回 `nil`。即便它返回错误，也已经把半截文件写进了活根。
6. **症状（重置后孤儿写回）**：
   - `Clear` 把活根清空之后，`RunMemoryConsolidation` 仍往 `root.MemoryRoot` 写 `MEMORY.md` / `memory_summary.md` → **活根里刚被清掉的记忆又出现了**（内容就是本次整合的输出）。随后 `runStage2` 只是 `fail("failed_confirm_ownership", ...)` 或在 `MarkGlobalPhase2Succeeded` 上 `owned=false`，**都不回滚已经落盘的写**。
   - 校验失败（`:602`）、模型报错（`:598`）、`ctx` 取消 —— 副本的「变更集」概念根本不存在，模型写到哪就留在哪：本次写的东西全部留在活根，下一次 pass 在半截产物上继续整合。
7. **竞争窗口**：失主只在「心跳 tick」与「publish 之前那一次确认」被观测。把整趟写操作放在确认**之后**已经没有意义（本次要改的就是这个顺序）：隔离把「模型跑几分钟」这段占 99.9% 的时间从活根上拿掉，只剩「确认 → 发布变更集」这段毫秒级窗口（Owner decisions 第 9 条）。

**作者在基线树上的探针复现**（基线 = `/private/tmp/memory-plans-gen/base/for-619` 的副本树；探针就是本计划 Step 1 写的 6 条真实用例，生产代码还是基线行为）：

```
$ go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED"     # 只回放 Step 1 的 7 个块
exit=1   --- PASS: 0   --- FAIL: 6   (build failed 0, no tests to run 0)
--- FAIL: TestConsolidateWorkspaceIntegratesOnlyTheWorkspace (0.39s)
    pipeline_test.go:549: the pass consolidated the live global root
        ".../.gotmp/.../002/memories/global" in place, want an isolated workspace
--- FAIL: TestResetDuringConsolidationLeavesTheClearedRootEmpty (1.28s)
    pipeline_test.go:1861: the live memory root was written by a pass that published nothing: MEMORY.md =
        # Memory
        - the user prefers tabs LATE-WRITEBACK-MARKER
--- FAIL: TestConsolidationRunsInACopyAndPublishesAfterwards (0.64s)
    pipeline_test.go:1904: the pass consolidated the live memory root
        ".../.gotmp/.../002/memories/projects/-project" instead of an isolated workspace
--- FAIL: TestConsolidationFailurePublishesNothingIntoTheLiveRoot (0.36s)
    pipeline_test.go:1965: the live memory root was written by a pass that published nothing: MEMORY.md =
        # Memory
        - the user prefers tabs FAILED-PASS-MARKER
--- FAIL: TestConsolidationInvalidArtifactsPublishNothing (0.33s)
    pipeline_test.go:1988: the live memory root was written by a pass that published nothing: MEMORY.md =
        # Memory
        - the user prefers tabs FAILED-PASS-MARKER
--- FAIL: TestCancelledConsolidationPublishesNothing (0.40s)
    pipeline_test.go:2027: the live memory root was written by a pass that published nothing: MEMORY.md =
        # Memory
        - the user prefers tabs LATE-WRITEBACK-MARKER
```

即：**重置之后**（`Store.ResetScope(project)` + `Clear`）在飞的 pass 仍然把 `# Memory / - the user prefers tabs LATE-WRITEBACK-MARKER` 写回活根（第 2 条 FAIL 的打印）；失败的 pass 也把 `FAILED-PASS-MARKER` 留在活根里（第 4、5 条）；consolidator 拿到的是活根路径本身（第 1、3 条）。竞争解释都已被排除：(a)「是不是 `Clear` 没删干净」—— 同一用例里 `Clear` 后 `os.Stat` 立刻 `IsNotExist`，文件是**之后**出现的；(b)「是不是 `MarkGlobalPhase2Succeeded` 自己把文件写回来」—— 它只 UPDATE 作业行（`jobs.go:873-908`），不碰文件系统；(c)「是不是 611 的纪元门没放行」—— 这几条都是 project scope（`ResetScope(project)` 直接删 job 行），全局 scope 的那条 `TestConsolidateWorkspaceIntegratesOnlyTheWorkspace` 是空 epoch 首趟，与纪元门无关；(d)「是不是测试竞态」—— 每条失败都是**确定性**的写回（探针用 `entered`/`resume` 通道把事件顺序钉死：先重置、再让 consolidator 收尾）。

**同族路径清点**：本包内 `runStage2` 是唯一调用 `RunMemoryConsolidation` 的生产点（`grep -rn 'RunMemoryConsolidation(' pkg/ | grep -v _test` = 4 处：接口定义 1 + 调用 2 + `pkg/run` 实现 1），所以隔离做在 `runStage2` 一处即覆盖 `Pipeline.Run`、`Pipeline.ConsolidateWorkspace`、`ConsolidateMemoriesNow`（`pkg/run`）三条入口；两条重置入口（TUI / Gateway）共用 `Store.ResetScope`+`Clear`，也都被覆盖。

## Current state

### 目标文件角色

- `pkg/memory/pipeline.go`：流水线编排。`runStage2` 是阶段二整趟（认领 → 输入同步 → diff → 模型 → 校验 → 基线提交 → 标记成功）；`ConsolidationRunner` 接口与 `Pipeline` 结构体也在本文件。
- `pkg/memory/storage.go`：工作区 I/O 与输入同步（`syncPhase2WorkspaceInputs` / `syncGlobalPhase2InputsSince` / `markConsolidationStart` / `writeFileAtomic`）。本计划把「隔离副本 + 发布 + 清理」加在这里。
- `pkg/memory/pipeline_test.go`：`runStage2` 的既有用例与 fake（`markerConsolidator`、`recordingConsolidator`、`stage1IncrementalSetup` 等）+ 重置用例（611 加的）。
- `pkg/memory/storage_test.go`：`storage.go` 的纯函数用例（当前 2 条 `Test...`：`TestPhase2WorkspaceInputsPreserveMetadataAndStableOrder`、`TestPruneOldExtensionResourcesUsesTimestampedMarkdownOnly`）。

### `pkg/memory/pipeline.go`（基线，本轮 In scope）

`runStage2` 的认领、失败闭包与活根准备（行号只作参考）：

```go
func (p *Pipeline) runStage2(ctx context.Context, scope Scope, settings appcfg.MemoriesConfig) error {
	claim, err := p.Store.TryClaimGlobalPhase2(ctx, scope)
	if err != nil || claim.Outcome != Phase2Claimed {
		return err
	}
	root := p.Roots.Scope(scope)
	fail := func(reason string, cause error) error {
		updated, _ := p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, false)
		if !updated {
			_, _ = p.Store.MarkGlobalPhase2Failed(ctx, scope, claim.OwnershipToken, reason, true)
		}
		return cause
	}
	if err := prepareMemoryWorkspace(ctx, root.MemoryRoot); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	var rows []Stage1Output
	watermark := claim.InputWatermark
	hasInput := false
	if scope.Kind == ScopeProject {
		rows, err = p.Store.SelectStage1ForPhase2(ctx, scope.Key, settings.MaxRawMemoriesForConsolidation, settings.MaxUnusedDays)
		if err != nil {
			return fail("failed_load_stage1_outputs", err)
		}
		for index := range rows {
			rows[index].RolloutPath = root.rolloutEvidencePath(rows[index].ThreadID, rows[index].SourceUpdatedAt)
		}
		for _, row := range rows {
			if row.SourceUpdatedAt > watermark {
				watermark = row.SourceUpdatedAt
			}
		}
		if err := syncPhase2WorkspaceInputs(root.MemoryRoot, rows); err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
		hasInput = len(rows) > 0
	} else if globalCandidatesChangedSince(p.Roots, claim.InputWatermark) {
		hasInput, err = syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, claim.InputWatermark)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
```

空输入跳过与 diff 快照段：

```go
	if !hasInput && !hasExtensionInput(root.MemoryRoot) && !consolidationArtifactsExist(root.MemoryRoot) {
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	snapshot := time.Now().Add(-time.Second)
	diff, changed, err := memoryWorkspaceDiff(ctx, root.MemoryRoot)
	if err != nil {
		return fail("failed_workspace_status", err)
	}
	if !changed && validateConsolidationArtifacts(root.MemoryRoot) == nil {
		if err := markConsolidationStart(root, snapshot); err != nil {
			slog.Warn("record memory consolidation marker", "error", err)
		}
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	if err := writeMemoryWorkspaceDiff(root.MemoryRoot, diff); err != nil {
		return fail("failed_workspace_diff_file", err)
	}
```

测量闭包、prompt、心跳、consolidator、校验（节选）：

```go
	measure := func() ([]SummaryViolation, error) {
		raw, err := os.ReadFile(SummaryPath(root))
		if err != nil {
			if os.IsNotExist(err) {
				return nil, nil
			}
			return nil, err
		}
		return summaryBudgetViolations(string(raw), scope.Kind), nil
	}
	before, err := measure()
	if err != nil {
		return fail("failed_read_summary", err)
	}
	prompt := buildConsolidationPrompt(root.MemoryRoot, scope, before)
	...
	if agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, root, prompt); agentErr != nil {
		stopHeartbeat()
		return fail("failed_agent", agentErr)
	}
	if err := validateConsolidationArtifacts(root.MemoryRoot); err != nil {
		stopHeartbeat()
		return fail("failed_invalid_artifacts", err)
	}
```

最后的所有权确认与提交（`:631-651`）：

```go
	heartbeatErr := stopHeartbeat()
	if heartbeatErr != nil {
		return fail("failed_confirm_ownership", heartbeatErr)
	}
	owned, err := p.Store.HeartbeatGlobalPhase2(ctx, scope, claim.OwnershipToken)
	if err != nil || !owned {
		if err == nil {
			err = fmt.Errorf("lost consolidation ownership")
		}
		return fail("failed_confirm_ownership", err)
	}
	logSummaryBudget(scope, before, final)
	if err := resetMemoryWorkspaceBaseline(ctx, root.MemoryRoot, snapshot); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := markConsolidationStart(root, snapshot); err != nil {
		slog.Warn("record memory consolidation marker", "error", err)
	}
	_, err = p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	return err
}
```

接口与结构体（`:27-46`）：

```go
type ConsolidationRunner interface {
	RunMemoryConsolidation(ctx context.Context, root Root, prompt ConsolidationPrompt) error
}

type Pipeline struct {
	Store *Store
	Roots Roots
	...
	Consolidator            ConsolidationRunner
	Stage1RolloutTokenLimit int
}
```

（`Prepare-scopes` 段 `pipeline.go:126-138` 里的 `os.MkdirAll(root.MemoryRoot, 0o755)` / `seedAdHocInstructions(root.MemoryRoot)` 在活根上建目录并播 `extensions/ad_hoc/instructions.md` —— 这是**输入播种**，本计划不动它。）

### `pkg/memory/storage.go`（基线，本轮 In scope）

```go
func syncPhase2WorkspaceInputs(root string, rows []Stage1Output) error {
	if err := os.MkdirAll(filepath.Join(root, rolloutSummariesDir), 0o755); err != nil {
		return err
	}
	if err := syncRolloutSummaries(root, rows); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(root, "raw_memories.md"), renderRawMemories(rows)); err != nil {
		return err
	}
	pruneOldExtensionResources(root, time.Now().UTC())
	return nil
}
```

```go
func syncGlobalPhase2InputsSince(roots Roots, globalRoot string, since int64) (bool, error) {
	...
	if err := writeFileAtomic(filepath.Join(globalRoot, promotionCandidatesFileName), body.String()); err != nil {
		return false, err
	}
	pruneOldExtensionResources(globalRoot, time.Now().UTC())
	return found, nil
}
```

```go
// markConsolidationStart records the instant a consolidation pass snapshotted
// its inputs. ...
func markConsolidationStart(root Root, at time.Time) error {
	return writeFileAtomic(root.consolidationMarkerPath(), at.UTC().Format(time.RFC3339Nano)+"
")
}

func writeFileAtomic(path, body string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".memory-write-*")
	...
	return os.Rename(tempPath, path)
}
```

`storage.go` 现有 import 块（本计划要加 `bytes`、`context`、`log/slog`）：

```go
import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)
```

### 相邻只读（Out of scope）但不变量依赖的文件

- `pkg/memory/workspace.go`（不动，全部复用）：`prepareMemoryWorkspace(ctx, root)`（建目录 + 删残留 diff + 保证 `.git` 基线，`:20-37`）、`memoryWorkspaceDiff(ctx, root)`（`git status --porcelain=v1 --untracked-files=all --no-renames` + 未跟踪文件逐条 `diff --no-index`，`:114-145`）、`writeMemoryWorkspaceDiff(root, body)`（`:196-198`）、`validateConsolidationArtifacts(root)`（要求 `MEMORY.md` 是常规文件、`memory_summary.md` 首行是 `v1`，`:200-218`）、`resetMemoryWorkspaceBaseline(ctx, root, snapshot)`（删 diff + 重立 git 基线，扩展输入 mtime 晚于 snapshot 的不进基线，`:220-225`）、`runGit(ctx, root, args...)`（`:235-243`，返回 `CombinedOutput` 字符串，本计划 publish 用它取 git 状态）。
- `pkg/memory/instruction.go:40-42`：`SummaryPath(root Root) string { return filepath.Join(root.MemoryRoot, "memory_summary.md") }` —— 传一个 `MemoryRoot` 指向副本的 `Root` 即可测副本的 summary。
- `pkg/memory/scope.go:113-154`：`type Root struct { MemoryRoot string; StateRoot string; scope Scope }`、`func (r Roots) Scope(scope Scope) Root`、`func (r Root) consolidationMarkerPath() string`（落在 `StateRoot/state/memories/<scope>/memory-consolidation`，**不在** memory root 里）、`func (r Root) rolloutEvidencePath(threadID string, sourceUpdatedAt int64) string`（落在 `StateRoot/.../memory-rollouts/`，本计划不改它指向，`raw_memories.md` 里的 `rollout_path:` 仍是活的状态根路径，模型被 confine 在副本里也读不到它，与今天一致）。
- `pkg/memory/jobs.go`（只读）：`TryClaimGlobalPhase2`（`:777-834`）、`HeartbeatGlobalPhase2`（`:836-865`，`status='running' AND ownership_token=?`）、`MarkGlobalPhase2Succeeded`（`:873-909`，返回 `(bool owned, error)`）、`MarkGlobalPhase2Failed`（`:911-933`，见 Owner decisions 第 2 条发现的拼写缺陷）、`phase2HeartbeatSeconds = 90`、`phase2CooldownSeconds = 6*60*60`、`JobKindConsolidate`、`jobStatusDone`/`jobStatusError`。
- `pkg/memory/store.go`（只读，611 已改）：`ResetScope`（`:757-787`）、`resetStage1`（`:812` 起）、`SelectStage1ForPhase2`（`:599`）、`UpsertStage1Output`（`:443`）、`AgentID()`（`:359`）。
- `pkg/memory/control.go:10-65`：`ClearRootContents` / `Clear`。
- `pkg/run/memory_llm.go:265-297`：真实 consolidator 的 `tool.NewState(root.MemoryRoot)` + `ConfineToRoot(root.MemoryRoot)`。
- `pkg/gateway/memories_api.go:96-175`、`pkg/tui/chat_slash.go:1530-1577`：两条重置入口。

### 受影响的既有测试（在 `pkg/memory` 内，实读）

- `pipeline_test.go`：`TestConsolidateWorkspaceIntegratesOnlyTheWorkspace`（断言 `consolidator.roots[0].MemoryRoot != globalRoot.MemoryRoot` 即失败 —— 它钉的是「consolidator 拿到活根」这个**旧**契约，本计划 Step 1 改成「拿到的是副本且副本里有全局 scope 那条迁移 note」）；`TestProjectResetDoesNotResurrectExtractedMemory`、`TestResetProjectExtractsOnlyMessagesAddedAfterTheReset`、`TestGlobalResetKeepsSurvivingCandidatesConsumedUntilTheyChange`、`TestGlobalResetDropsCandidatesNotRewrittenAfterIt`、`TestGlobalResetEpochComparesCandidateTimesAtNanosecondResolution`、`TestAllScopesResetDoesNotResurrectProjectMemory`、`TestAllScopesResetKeepsNoOutputConversationUpToDate` 等 611 用例（**不改也须绿**：它们经 `Pipeline.Run` 断言活根最终状态）。
- `instruction_test.go`（**不在 In scope，不许改**）：`TestRunStage2RequiresConsolidator`、`TestRunStage2ConsolidatesAndCommitsBaseline`、`TestStage2RepairsAnOverBudgetSummaryOnce`、`TestStage2RepairIsAttemptedOnce`、`TestGlobalConsolidationConsolidatesCandidatesFromEveryProject`、`TestNotesCapturedDuringConsolidationStayPending` 共 6 条直接调 `runStage2`。作者已核对它们在本计划落地后**不改也绿**：`TestNotesCapturedDuringConsolidationStayPending` 的 `capturingConsolidator` 用 `Backend{Root: root.MemoryRoot}.AddAdHocNote(...)` 往它拿到的副本里写 note，而 `AddAdHocNote` 返回的是**相对路径** `extensions/ad_hoc/notes/<filename>`（`backend.go:614` 的 `AdHocNotePath`）—— 发布把该 note 拷进活根（mtime=发布时刻，晚于 snapshot，被 `resetGitBaseline` 排除在基线外）后，活根 `memoryWorkspaceDiff` 的 Status 行与 `RenderTurnInstruction` 的绝对路径都包含这个相对路径，两处断言因此继续成立。

### 测试 helper 签名（实读，Step 1 直接用）

- `newTestStore(t *testing.T) *Store`（`store_test.go:26`）、`insertMemoryThread(t, store, id, mode, source string, updatedAt int64)`（`:41`）、`testProjectKey = ProjectKey(testCwd)`（`:24`，`testCwd = "/project"`）。
- `testRoots(t *testing.T) Roots`（`pipeline_test.go:64`，建在 `t.TempDir()` 下）。
- `appendStoredTurn(t *testing.T, store *Store, threadID, role, text string)`（`pipeline_test.go:1248`）。
- `markerConsolidator`（`pipeline_test.go:834-867`：`RunMemoryConsolidation` 读副本的 `raw_memories.md`/`promotion_candidates.md` 拼进 `MEMORY.md` 并写合规 summary；`callCount()`）。
- `recordingConsolidator`（`pipeline_test.go:469-485`：只记录 handed `Root`，`calls()`）。
- `ageGlobalConsolidationJob(t, store)`（`pipeline_test.go:873-881`：把全局 job 的 `finished_at` 拨到 cooldown 之外）。
- `phase2Pipeline(t, consolidator)`（`instruction_test.go:633-651`，Out of scope，只作参考：插一条 stage-1 行 + 入队 phase2）。
- `store.UpsertStage1Output(ctx, Stage1Output{...})`（`store.go:443`）：插一条阶段二输入行需要同时有 `fb_sessions` 行（`insertMemoryThread`）与 `project_key = testProjectKey`。

### 仓库约定

`gofmt` 必须干净；Conventional Commits（`fix(memory): ...`）+ `git commit -s` + footer `Executed-by: <模型显示名>@<effort>`；文案/注释不用中点 `·`、不暴露内部实现细节；本计划**不改任何 SQL 字面量**（因此**不要**跑 `go run ./scripts/sqlite-sql-snapshot`，也不要改 `pkg/architecture/testdata/sqlite_sql_snapshot.json`）；跨平台：所有路径用 `filepath.Join` / `filepath.FromSlash`，临时目录用 `os.MkdirTemp`（Windows/macOS/Linux 都可用），不写死 `/tmp` 或 `/Users/...`。

## Commands you will need

所有 `go test` 都在 worktree 根执行；先在同一个 shell 里设好公共环境（见下方代码块）。

| Purpose | Command | Expected on success |
|---|---|---|
| 一次性 worktree 准备（缺件才做） | 见下方「worktree 准备」代码块 | `pkg/gateway/dist/index.html` 存在；`third_party/pdfium` / `third_party/libtokenizers` 是软链 |
| 7 条焦点用例（Step 3 之后与 Done criteria 用 `MEM619`） | 见下方代码块 `MEM619` | 退出码 0、`grep -c '^--- PASS:'` 恰为 7、`^--- FAIL:` 为 0、`no tests to run` 为 0 |
| Step 1 红态 6 条（块 1–7 之后用 `MEM619RED`） | 见下方代码块 `MEM619RED` | 退出码 1、`grep -c '^--- FAIL:'` 恰为 6、`^--- PASS:` 为 0、`no tests to run` 为 0、`build failed` 为 0 |
| Step 2 发布语义单元用例（块 8–11 之后） | 见下方代码块 `PUB` | 退出码 0、`^--- PASS:` 恰为 1 |
| `pkg/memory` 整包回归 | `go test -tags fts5 ./pkg/memory -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory` |
| `pkg/run` 记忆相关用例 | `go test -tags fts5 ./pkg/run -count=1 -run 'Mem'` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/run` |
| `pkg/gateway` 与 `pkg/tui` 的 `Memor` 用例（两条重置入口的调用方） | `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` | 两个包都 `ok` |
| 架构门禁整包（含 SQL 快照门） | `go test -tags fts5 ./pkg/architecture -count=1` | `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture`（**不带 skip**：`TestSQLiteStatementsUnchanged` 必须随整包一起绿） |
| gofmt 核对 | 见下方代码块 `gofmt` | 无输出 |
| vet | `go vet -tags fts5 ./pkg/memory` | 无输出、退出码 0 |
| 漂移/收尾 | `git status --porcelain -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go` | 只出现这 4 个文件（提交后为空） |

```bash
# worktree 准备（在派发方给的 worktree 根执行一次；MAIN_CHECKOUT 由派发简报给出，不要写死绝对路径）
export MAIN_CHECKOUT=<派发简报给出的主检出路径>
for dep in pdfium libtokenizers; do ln -sfn "$MAIN_CHECKOUT/third_party/$dep" "third_party/$dep"; done
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." "pkg/gateway/dist/"

# 公共环境前缀（每条 go 命令都在同一个 shell 里先设）
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1
export FOREBRAIN_HOME="$(mktemp -d)"

# 7 条焦点用例（Step 3 之后与 Done criteria）
export MEM619='^TestResetDuringConsolidationLeavesTheClearedRootEmpty$|^TestConsolidationRunsInACopyAndPublishesAfterwards$|^TestConsolidationFailurePublishesNothingIntoTheLiveRoot$|^TestConsolidationInvalidArtifactsPublishNothing$|^TestCancelledConsolidationPublishesNothing$|^TestConsolidateWorkspaceIntegratesOnlyTheWorkspace$|^TestIsolatedWorkspacePublishAppliesOnlyThePassChanges$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619" > /tmp/p619-focus.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p619-focus.log      # 绿态期望 7
grep -c '^--- FAIL:' /tmp/p619-focus.log      # 绿态期望 0
grep -q 'no tests to run' /tmp/p619-focus.log || echo "no-tests-to-run=absent"

# Step 1 红态 6 条（此时存储层用例还不存在，焦点集少一条）
export MEM619RED='^TestResetDuringConsolidationLeavesTheClearedRootEmpty$|^TestConsolidationRunsInACopyAndPublishesAfterwards$|^TestConsolidationFailurePublishesNothingIntoTheLiveRoot$|^TestConsolidationInvalidArtifactsPublishNothing$|^TestCancelledConsolidationPublishesNothing$|^TestConsolidateWorkspaceIntegratesOnlyTheWorkspace$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED" > /tmp/p619-red.log 2>&1; echo "exit=$?"   # 期望 1
grep -c '^--- FAIL:' /tmp/p619-red.log        # 期望 6
grep -c '^--- PASS:' /tmp/p619-red.log        # 期望 0
grep -c 'build failed' /tmp/p619-red.log      # 期望 0

# Step 2 之后的存储层发布语义用例
export PUB='^TestIsolatedWorkspacePublishAppliesOnlyThePassChanges$'
go test -tags fts5 ./pkg/memory -count=1 -v -run "$PUB" > /tmp/p619-pub.log 2>&1; echo "exit=$?"
grep -c '^--- PASS:' /tmp/p619-pub.log        # 期望 1

# gofmt 核对（4 个 In scope 的 .go 文件）
gofmt -l pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go
```

## Scope

**In scope**（只许修改这些文件，一个都不许多、一个都不许少）：

- `pkg/memory/pipeline.go`
- `pkg/memory/storage.go`
- `pkg/memory/pipeline_test.go`
- `pkg/memory/storage_test.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `pkg/memory/jobs.go`（只读参考：所有权语义与 611 的认领/关闭 SQL；**连 `MarkGlobalPhase2Failed` 的拼写缺陷都不要修**，它属于另一条发现，见 Owner decisions 第 2 条与 STOP 3）。
- `pkg/memory/store.go`（只读参考：611 的 `Reset`/`ResetScope`/`resetStage1`）、`pkg/memory/control.go`（`Clear`）。
- `pkg/memory/workspace.go`（`prepareMemoryWorkspace`/`memoryWorkspaceDiff`/`validateConsolidationArtifacts`/`resetMemoryWorkspaceBaseline`/`runGit` 全部按现状复用，一行不改）、`pkg/memory/instruction.go`、`pkg/memory/prompts.go`、`pkg/memory/scope.go`、`pkg/memory/backend.go`、`pkg/memory/files.go`。
- `pkg/run/memory_llm.go`（真实 consolidator：`tool.NewState(root.MemoryRoot)` + `ConfineToRoot(root.MemoryRoot)` 原样使用，隔离靠传给它一个 `MemoryRoot` 指向副本的 `Root` 实现）。
- `pkg/gateway/memories_api.go`、`pkg/tui/chat_slash.go`（两条重置入口不动）。
- `pkg/memory/instruction_test.go`（不在清单内，**不许改**：它的 6 条 `runStage2` 用例与 `TestNotesCapturedDuringConsolidationStayPending` 必须不改也绿）。
- `pkg/architecture/testdata/sqlite_sql_snapshot.json` 与任何 `pkg/state/schema*.sql`、迁移文件（本计划零 SQL、零 schema 变更；不要跑快照再生脚本）。
- 兄弟计划边界：**620**（`pkg/memory/store.go` 的 `SetThreadMemoryMode` 等）与 **627** 及本批其它计划负责的文件，一律不碰；本计划只做 F12（阶段二执行环境隔离 + 发布），不替 620/627 设计任何东西。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/<name>`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `fix(memory): run phase-two consolidation in an isolated workspace and publish only while the pass owns its job`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则）。**永不 push、永不 merge 到用户分支**。若派发简报要求留工作区不提交则按简报执行。本计划不改 SQL，提交里**不得**含 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git rev-parse --short HEAD                      # 按派发简报的基线（本计划 Planned at 7d193fea）
git status --porcelain -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go   # 期望空
# 位置锚点（内容锚点以 Current state 摘录为准；行号只作参考）
grep -c '^func (p \*Pipeline) runStage2(ctx context.Context, scope Scope, settings appcfg.MemoriesConfig) error {' pkg/memory/pipeline.go   # 期望 1
grep -c 'prepareMemoryWorkspace(ctx, root.MemoryRoot)' pkg/memory/pipeline.go       # 期望 1
grep -c 'RunMemoryConsolidation(agentCtx, root' pkg/memory/pipeline.go              # 期望 2（主轮 + 修复轮）
grep -c 'memoryWorkspaceDiff(ctx, root.MemoryRoot)' pkg/memory/pipeline.go          # 期望 1
grep -c 'validateConsolidationArtifacts(root.MemoryRoot)' pkg/memory/pipeline.go    # 期望 3（快路径 + 主轮 + 修复轮）
grep -c 'root.MemoryRoot' pkg/memory/pipeline.go                                    # 期望 14（基线态；落地后收敛到 5，由 Step 4 守）
grep -c 'isolatedMemoryWorkspace' pkg/memory/storage.go                             # 期望 0（本计划新增）
grep -c '^func writeFileAtomic' pkg/memory/storage.go                               # 期望 1
grep -c 'func syncPhase2WorkspaceInputs' pkg/memory/storage.go                      # 期望 1
grep -c 'func syncGlobalPhase2InputsSince' pkg/memory/storage.go                    # 期望 1（611 契约符号）
grep -c 'func globalCandidatesChangedSince' pkg/memory/pipeline.go                  # 期望 1（611 契约符号）
grep -c 'func (s \*Store) ResetScope(ctx context.Context, scope Scope) error {' pkg/memory/store.go   # 期望 1（611 契约符号）
grep -c 'func resetStage1' pkg/memory/store.go                                      # 期望 1（611 契约符号）
grep -c 'func (r \*recordingConsolidator) RunMemoryConsolidation' pkg/memory/pipeline_test.go   # 期望 1
grep -c 'consolidator.roots\[0\].MemoryRoot != globalRoot.MemoryRoot' pkg/memory/pipeline_test.go   # 期望 1（本计划要改的旧断言）
grep -c 'func (c \*markerConsolidator) callCount() int {' pkg/memory/pipeline_test.go            # 期望 1
grep -c 'func newStage2Fixture' pkg/memory/pipeline_test.go                         # 期望 0（本计划新增）
grep -c '^func Test' pkg/memory/storage_test.go                                     # 期望 2
grep -rn 'RunMemoryConsolidation(' --include=*.go pkg/ | grep -v _test | wc -l      # 期望 4（接口 1 + runStage2 调用 2 + pkg/run 实现 1）
```

期望输出就是上面每行 `# 期望` 的数字（作者已在基线树实跑核对）。任何一条不是期望值，或 `Current state` 摘录与文件内容不符 → `STOP 1`；上面三个 611 契约符号（`syncGlobalPhase2InputsSince`、`globalCandidatesChangedSince`、`resetStage1`）缺失 → `STOP 2`。

### Step 1: 新增回归测试并更新旧断言（此步不改生产代码，必须先红；本步结束后累计补丁块数 = 7）

本步 7 个补丁块全部只动 **`pkg/memory/pipeline_test.go`**：块 1 加 `errors` import；块 2、3 给 `markerConsolidator` 加「记录它拿到的 `Root`」(`roots` 字段 + `lastRoot()`)；块 4 给 `recordingConsolidator` 加 `probe`/`seen`（从它拿到的每个工作区里读一条指定的 memory-root 相对路径）；块 5、6 更新 `TestConsolidateWorkspaceIntegratesOnlyTheWorkspace` 的旧契约断言（它原来钉「consolidator 拿到活根」）；块 7 追加 4 个 fake（`gatedConsolidator` / `brokenConsolidator` / `phase2JobState` / `stage2Fixture`）与 5 条新用例。块 2/3 必须在块 7 之前（块 7 的用例调 `lastRoot()`）。此时生产代码仍是基线行为，**块 1–7 回放后 `MEM619RED` 的 6 条用例必须红**（断言失败，不是编译失败）。

块 1（`pkg/memory/pipeline_test.go` import 块加 `errors`）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
import (
	"context"
	"database/sql"
	"os"
```
Replace:
```go
import (
	"context"
	"database/sql"
	"errors"
	"os"
```

块 2（`markerConsolidator` 记录它拿到的 `Root`）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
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
```
Replace:
```go
type markerConsolidator struct {
	mu    sync.Mutex
	calls int
	roots []Root
}

func (c *markerConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	c.calls++
	c.roots = append(c.roots, root)
	c.mu.Unlock()
```

块 3（`markerConsolidator.lastRoot()`）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
func (c *markerConsolidator) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}
```
Replace:
```go
func (c *markerConsolidator) callCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// lastRoot reports the memory root the last pass was handed.
func (c *markerConsolidator) lastRoot() Root {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.roots) == 0 {
		return Root{}
	}
	return c.roots[len(c.roots)-1]
}
```

块 4（`recordingConsolidator` 加 `probe`/`seen`）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
type recordingConsolidator struct {
	mu    sync.Mutex
	roots []Root
}

func (r *recordingConsolidator) RunMemoryConsolidation(_ context.Context, root Root, _ ConsolidationPrompt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roots = append(r.roots, root)
	return nil
}
```
Replace:
```go
type recordingConsolidator struct {
	mu    sync.Mutex
	roots []Root
	// probe is a memory-root-relative path read out of every workspace the
	// pass is handed, so a test can see which scope's memory it actually read.
	probe string
	seen  []string
}

func (r *recordingConsolidator) RunMemoryConsolidation(_ context.Context, root Root, _ ConsolidationPrompt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.roots = append(r.roots, root)
	if r.probe != "" {
		body, _ := os.ReadFile(filepath.Join(root.MemoryRoot, r.probe))
		r.seen = append(r.seen, string(body))
	}
	return nil
}
```

块 5（`TestConsolidateWorkspaceIntegratesOnlyTheWorkspace` 的 consolidator 加上 probe）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
	roots := testRoots(t)
	consolidator := &recordingConsolidator{}
	pipeline := &Pipeline{
		Store: store, Roots: roots, ExtractLLM: extract, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: "",
	}
```
Replace:
```go
	roots := testRoots(t)
	consolidator := &recordingConsolidator{probe: filepath.Join("extensions", "ad_hoc", "notes", "2026-09-01T00-00-00-migrated.md")}
	pipeline := &Pipeline{
		Store: store, Roots: roots, ExtractLLM: extract, Consolidator: consolidator,
		Cfg: &appcfg.Root{}, SessionProjectKey: "",
	}
```

块 6（同一条用例：旧契约断言换成「拿到的是副本 + 副本里是全局 scope 的迁移 note」）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
	if consolidator.roots[0].MemoryRoot != globalRoot.MemoryRoot {
		t.Fatalf("consolidated %q, want the global scope", consolidator.roots[0].MemoryRoot)
	}
```
Replace:
```go
	if consolidator.roots[0].MemoryRoot == globalRoot.MemoryRoot {
		t.Fatalf("the pass consolidated the live global root %q in place, want an isolated workspace", consolidator.roots[0].MemoryRoot)
	}
	if len(consolidator.seen) != 1 || !strings.Contains(consolidator.seen[0], "a note the migration wrote") {
		t.Fatalf("the consolidated workspace held %q, want the global scope's migrated note", consolidator.seen)
	}
```

块 7（追加 4 个 fake 与 5 条新用例；插在文件末尾最后一条用例之后）：

<!-- EDIT pkg/memory/pipeline_test.go -->
Find:
```go
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "SAME-SECOND-CAND-MARKER") {
		t.Fatalf("the candidate written after the reset did not reach the global memory: %v %q", err, data)
	}
}
```
Replace:
```go
	if data, err := os.ReadFile(memoryPath); err != nil || !strings.Contains(string(data), "SAME-SECOND-CAND-MARKER") {
		t.Fatalf("the candidate written after the reset did not reach the global memory: %v %q", err, data)
	}
}

// gatedConsolidator holds a consolidation pass inside the consolidator until
// the test releases it, and then writes the artifacts a real pass writes into
// the root it was handed — still writing after the pass's context was
// cancelled, the way a model that does not notice a cancelled context finishes
// its turn. It records the root it was handed and whether the live root
// already held the artifacts while it ran, which is how a test tells an
// isolated workspace from the live root.
type gatedConsolidator struct {
	liveRoot string
	entered  chan struct{}
	resume   chan struct{}
	mu       sync.Mutex
	root     Root
	handed   int
	liveSaw  bool
}

func newGatedConsolidator(liveRoot string) *gatedConsolidator {
	return &gatedConsolidator{liveRoot: liveRoot, entered: make(chan struct{}), resume: make(chan struct{})}
}

func (c *gatedConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	first := c.handed == 0
	c.root = root
	c.handed++
	c.mu.Unlock()
	if first {
		close(c.entered)
	}
	<-c.resume
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\n- the user prefers tabs LATE-WRITEBACK-MARKER\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte("v1\n\n## User Profile\n\n- the user prefers tabs LATE-WRITEBACK-MARKER\n"), 0o644); err != nil {
		return err
	}
	_, statErr := os.Stat(filepath.Join(c.liveRoot, "MEMORY.md"))
	c.mu.Lock()
	if statErr == nil {
		c.liveSaw = true
	}
	c.mu.Unlock()
	return nil
}

// handedRoot reports the memory root the consolidator was handed and how many
// times it was called.
func (c *gatedConsolidator) handedRoot() (Root, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.root, c.handed
}

// sawLiveRootArtifacts reports whether the live root already held the pass's
// artifacts while the pass was still inside the consolidator.
func (c *gatedConsolidator) sawLiveRootArtifacts() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.liveSaw
}

// brokenConsolidator writes the artifacts a pass writes and then fails, or
// writes artifacts that do not validate, so a test can tell a pass that did
// not succeed from one that did: neither may publish anything into the live
// root.
type brokenConsolidator struct {
	summary  string
	agentErr error
	mu       sync.Mutex
	roots    []Root
}

func (c *brokenConsolidator) RunMemoryConsolidation(_ context.Context, root Root, prompt ConsolidationPrompt) error {
	if prompt.Instruction == "" {
		return os.ErrInvalid
	}
	c.mu.Lock()
	c.roots = append(c.roots, root)
	c.mu.Unlock()
	if c.summary != "" {
		if err := os.WriteFile(filepath.Join(root.MemoryRoot, "MEMORY.md"), []byte("# Memory\n\n- the user prefers tabs FAILED-PASS-MARKER\n"), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(root.MemoryRoot, "memory_summary.md"), []byte(c.summary), 0o644); err != nil {
			return err
		}
	}
	return c.agentErr
}

// lastRoot reports the memory root the pass was handed.
func (c *brokenConsolidator) lastRoot() Root {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.roots) == 0 {
		return Root{}
	}
	return c.roots[len(c.roots)-1]
}

// phase2JobState reads the scope's consolidation job row: its status, and the
// reason it last failed with when it has one.
func phase2JobState(t *testing.T, store *Store, scope Scope) (string, sql.NullString) {
	t.Helper()
	var status string
	var lastError sql.NullString
	if err := store.DB.QueryRowContext(context.Background(),
		`SELECT status,last_error FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(store.AgentID(), scope), store.AgentID()).Scan(&status, &lastError); err != nil {
		t.Fatalf("read consolidation job: %v", err)
	}
	return status, lastError
}

// stage2Fixture is one project scope with a single stage-1 output to
// consolidate: the live root a pass must leave alone for as long as it runs,
// and a pipeline wired to a store that already holds that input.
type stage2Fixture struct {
	store  *Store
	scope  Scope
	roots  Roots
	live   Root
	marker string
}

func newStage2Fixture(t *testing.T, marker string) *stage2Fixture {
	t.Helper()
	ctx := context.Background()
	now := time.Now().Unix()
	store := newTestStore(t)
	insertMemoryThread(t, store, "thread", ThreadMemoryEnabled, SessionSourceTUI, now-100)
	if err := store.UpsertStage1Output(ctx, Stage1Output{
		ThreadID: "thread", ProjectKey: testProjectKey, SourceUpdatedAt: now - 100,
		RawMemory: "the user prefers tabs " + marker, RolloutSummary: "summary",
	}); err != nil {
		t.Fatal(err)
	}
	roots := testRoots(t)
	scope := Scope{Kind: ScopeProject, Key: testProjectKey}
	return &stage2Fixture{store: store, scope: scope, roots: roots, live: roots.Scope(scope), marker: marker}
}

func (f *stage2Fixture) pipeline(consolidator ConsolidationRunner) *Pipeline {
	return &Pipeline{Store: f.store, Roots: f.roots, SessionProjectKey: testProjectKey, Consolidator: consolidator}
}

func (f *stage2Fixture) settings() appcfg.MemoriesConfig {
	return appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}
}

// assertLiveRootEmpty checks that a pass which published nothing left no
// artifact of its own in the live root.
func (f *stage2Fixture) assertLiveRootEmpty(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if data, err := os.ReadFile(filepath.Join(f.live.MemoryRoot, name)); err == nil {
			t.Fatalf("the live memory root was written by a pass that published nothing: %s =\n%s", name, data)
		}
	}
}

// TestResetDuringConsolidationLeavesTheClearedRootEmpty is the F12 regression:
// a memory reset that lands while a consolidation pass is in flight must leave
// the scope empty. The pass works in an isolated copy of the memory root and
// publishes it only while it still owns the scope's consolidation job; a reset
// removes that ownership, so a pass that ignores the cancellation and reports
// success afterwards has nothing left to write back into the root the reset
// just cleared — and it leaves no copy behind either.
func TestResetDuringConsolidationLeavesTheClearedRootEmpty(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "LATE-WRITEBACK-MARKER")
	consolidator := newGatedConsolidator(fixture.live.MemoryRoot)
	pipeline := fixture.pipeline(consolidator)
	done := make(chan error, 1)
	go func() {
		done <- pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	}()
	select {
	case <-consolidator.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass never reached the consolidator")
	}

	// The reset pair every surface runs, while the pass is inside the model.
	if err := fixture.store.ResetScope(ctx, fixture.scope); err != nil {
		t.Fatal(err)
	}
	if err := Clear(fixture.live); err != nil {
		t.Fatal(err)
	}
	close(consolidator.resume)
	var passErr error
	select {
	case passErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass did not finish after the reset")
	}
	if passErr == nil || !strings.Contains(passErr.Error(), "ownership") {
		t.Fatalf("the pass the reset interrupted returned %v, want a lost-ownership error", passErr)
	}

	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	workspace, calls := consolidator.handedRoot()
	if calls != 1 {
		t.Fatalf("consolidator calls = %d, want the one pass the reset interrupted", calls)
	}
	if workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the pass consolidated the live memory root %q instead of an isolated workspace", workspace.MemoryRoot)
	}
	if _, err := os.Stat(workspace.MemoryRoot); !os.IsNotExist(err) {
		t.Fatalf("the pass left its workspace behind at %q: %v", workspace.MemoryRoot, err)
	}
	if consolidator.sawLiveRootArtifacts() {
		t.Fatal("the live root already held the pass's artifacts while the pass was still running")
	}
	var jobs int
	if err := fixture.store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM fb_memory_jobs WHERE kind=? AND job_key=? AND agent_id=?`,
		JobKindConsolidate, consolidateJobKey(fixture.store.AgentID(), fixture.scope), fixture.store.AgentID()).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("the reset's consolidation job row came back: %d rows", jobs)
	}
}

// TestConsolidationRunsInACopyAndPublishesAfterwards pins the other half of
// the contract: the pass reads and writes a copy of the scope's memory root,
// and what that copy changed — the rewitten artifacts and the generated inputs
// alike — reaches the live root once the pass still owns its job and its
// artifacts validate, leaving the baseline the next pass diffs against clean.
func TestConsolidationRunsInACopyAndPublishesAfterwards(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "PUBLISHED-MARKER")
	consolidator := &markerConsolidator{}
	pipeline := fixture.pipeline(consolidator)
	if err := pipeline.runStage2(ctx, fixture.scope, fixture.settings()); err != nil {
		t.Fatal(err)
	}
	if consolidator.callCount() != 1 {
		t.Fatalf("consolidator calls = %d, want the one pass", consolidator.callCount())
	}
	workspace := consolidator.lastRoot()
	if workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the pass consolidated the live memory root %q instead of an isolated workspace", workspace.MemoryRoot)
	}
	if _, err := os.Stat(workspace.MemoryRoot); !os.IsNotExist(err) {
		t.Fatalf("the pass left its workspace behind at %q: %v", workspace.MemoryRoot, err)
	}
	memory, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "MEMORY.md"))
	if err != nil {
		t.Fatalf("the pass's result was not published: %v", err)
	}
	if !strings.Contains(string(memory), fixture.marker) {
		t.Fatalf("published MEMORY.md =\n%s", memory)
	}
	summary, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "memory_summary.md"))
	if err != nil || !strings.HasPrefix(string(summary), "v1\n") {
		t.Fatalf("published memory_summary.md = %q err=%v", summary, err)
	}
	raw, err := os.ReadFile(filepath.Join(fixture.live.MemoryRoot, "raw_memories.md"))
	if err != nil || !strings.Contains(string(raw), fixture.marker) {
		t.Fatalf("published raw_memories.md = %q err=%v", raw, err)
	}
	if _, changed, err := memoryWorkspaceDiff(ctx, fixture.live.MemoryRoot); err != nil || changed {
		t.Fatalf("the published pass left uncommitted changes behind: changed=%v err=%v", changed, err)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status != jobStatusDone {
		t.Fatalf("consolidation job status = %q, want %q", status, jobStatusDone)
	}

	// A second pass over the published root has nothing to do: the copy it
	// works on inherits the baseline the first pass committed, so the same
	// input is not folded in twice and no model call is spent.
	if _, err := fixture.store.DB.ExecContext(ctx,
		`UPDATE fb_memory_jobs SET finished_at=? WHERE kind=? AND job_key=? AND agent_id=?`,
		time.Now().Unix()-phase2CooldownSeconds-60, JobKindConsolidate,
		consolidateJobKey(fixture.store.AgentID(), fixture.scope), fixture.store.AgentID()); err != nil {
		t.Fatal(err)
	}
	second := &markerConsolidator{}
	if err := fixture.pipeline(second).runStage2(ctx, fixture.scope, fixture.settings()); err != nil {
		t.Fatal(err)
	}
	if second.callCount() != 0 {
		t.Fatalf("a second pass over the unchanged workspace ran the model: calls = %d", second.callCount())
	}
}

// TestConsolidationFailurePublishesNothingIntoTheLiveRoot pins the failure
// path: a consolidator that writes its artifacts and then fails publishes
// nothing, so a failed pass cannot leave a half-consolidated memory behind —
// and its workspace is removed.
func TestConsolidationFailurePublishesNothingIntoTheLiveRoot(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "FAILED-PASS-MARKER")
	consolidator := &brokenConsolidator{
		summary:  "v1\n\n## User Profile\n\n- the user prefers tabs FAILED-PASS-MARKER\n",
		agentErr: errors.New("consolidation model exploded"),
	}
	pipeline := fixture.pipeline(consolidator)
	err := pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	if err == nil || !strings.Contains(err.Error(), "consolidation model exploded") {
		t.Fatalf("failed pass returned %v, want the consolidator's error", err)
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md", "raw_memories.md")
	if workspace := consolidator.lastRoot(); workspace.MemoryRoot == "" || workspace.MemoryRoot == fixture.live.MemoryRoot {
		t.Fatalf("the failed pass handed the consolidator %q, want an isolated workspace", workspace.MemoryRoot)
	}
	if _, statErr := os.Stat(consolidator.lastRoot().MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the failed pass left its workspace behind: %v", statErr)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status == jobStatusDone {
		t.Fatalf("a pass that published nothing recorded its job as %q", status)
	}
}

// TestConsolidationInvalidArtifactsPublishNothing pins the validation failure:
// a pass whose artifacts do not validate is a failed pass, so nothing it wrote
// reaches the live root and its workspace is removed.
func TestConsolidationInvalidArtifactsPublishNothing(t *testing.T) {
	ctx := context.Background()
	fixture := newStage2Fixture(t, "FAILED-PASS-MARKER")
	consolidator := &brokenConsolidator{summary: "no version header\n"}
	pipeline := fixture.pipeline(consolidator)
	if err := pipeline.runStage2(ctx, fixture.scope, fixture.settings()); err == nil {
		t.Fatal("a pass with an invalid summary succeeded")
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	if _, statErr := os.Stat(consolidator.lastRoot().MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the failed pass left its workspace behind: %v", statErr)
	}
	if status, _ := phase2JobState(t, fixture.store, fixture.scope); status == jobStatusDone {
		t.Fatalf("a pass with invalid artifacts recorded its job as %q", status)
	}
}

// TestCancelledConsolidationPublishesNothing pins cancellation: a pass whose
// context was cancelled keeps its result out of the live root, and still
// removes its workspace. The consolidator here finishes writing after the
// cancellation, which is the case a reset cannot rely on the model to handle.
func TestCancelledConsolidationPublishesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fixture := newStage2Fixture(t, "LATE-WRITEBACK-MARKER")
	consolidator := newGatedConsolidator(fixture.live.MemoryRoot)
	pipeline := fixture.pipeline(consolidator)
	done := make(chan error, 1)
	go func() {
		done <- pipeline.runStage2(ctx, fixture.scope, fixture.settings())
	}()
	select {
	case <-consolidator.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the consolidation pass never reached the consolidator")
	}
	cancel()
	close(consolidator.resume)
	var passErr error
	select {
	case passErr = <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the cancelled consolidation pass did not finish")
	}
	if passErr == nil {
		t.Fatal("a cancelled consolidation pass reported success")
	}
	fixture.assertLiveRootEmpty(t, "MEMORY.md", "memory_summary.md")
	workspace, _ := consolidator.handedRoot()
	if _, statErr := os.Stat(workspace.MemoryRoot); !os.IsNotExist(statErr) {
		t.Fatalf("the cancelled pass left its workspace behind at %q: %v", workspace.MemoryRoot, statErr)
	}
}
```

**Verify**（Step 1 红态，缺省即失败）：

```bash
# 本步结束后累计补丁块数 = 7。机械验证：回放到第 7 块
# python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree <副本> --upto-block 7
gofmt -l pkg/memory/pipeline_test.go          # 期望无输出
go vet -tags fts5 ./pkg/memory                 # 期望无输出（证明编译通过，红是断言红）
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED" > /tmp/p619-red.log 2>&1; echo "exit=$?"   # 期望 1
grep -c '^--- FAIL:' /tmp/p619-red.log         # 期望 6
grep -c '^--- PASS:' /tmp/p619-red.log         # 期望 0
grep -c 'build failed' /tmp/p619-red.log       # 期望 0
grep -q 'no tests to run' /tmp/p619-red.log && echo "BUG: no tests ran" || echo "no-tests-to-run=absent"
```

预期失败测试名与关键字（作者实跑原文，见 `## 评审记录`）：`TestResetDuringConsolidationLeavesTheClearedRootEmpty`（`the live memory root was written by a pass that published nothing: MEMORY.md = ... LATE-WRITEBACK-MARKER`）、`TestConsolidationRunsInACopyAndPublishesAfterwards`（`the pass consolidated the live memory root ... instead of an isolated workspace`）、`TestConsolidationFailurePublishesNothingIntoTheLiveRoot`（`... MEMORY.md = ... FAILED-PASS-MARKER`）、`TestConsolidationInvalidArtifactsPublishNothing`（同上）、`TestCancelledConsolidationPublishesNothing`（`... LATE-WRITEBACK-MARKER`）、`TestConsolidateWorkspaceIntegratesOnlyTheWorkspace`（`the pass consolidated the live global root ... in place, want an isolated workspace`）。任一条是 PASS、或红态出现编译失败/`no tests to run` → `STOP 5`。

### Step 2: `storage.go` 加隔离工作区（副本 / 发布 / 清理），并补它的发布语义单元用例（补丁块 8–11）

块 8（`storage.go` import 加 `bytes` / `context` / `log/slog`）：

<!-- EDIT pkg/memory/storage.go -->
Find:
```go
import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)
```
Replace:
```go
import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)
```

块 9（`storage.go` 末尾追加 `isolatedMemoryWorkspace` + `newIsolatedMemoryWorkspace` + `discard` + `publish` + `copyMemoryRoot`）：

<!-- EDIT pkg/memory/storage.go -->
Find:
```go
	return os.Rename(tempPath, path)
}
```
Replace:
```go
	return os.Rename(tempPath, path)
}

// isolatedMemoryWorkspace is one consolidation pass's scratch copy of a
// scope's live memory root: everything the pass reads its inputs from and
// writes its artifacts into lives here, so the live root stays exactly as the
// user's reset left it for as long as the model runs — seconds to minutes.
// The pipeline publishes the copy's changes back only after it re-confirmed
// the pass still owns the scope's consolidation job; a reset drops that
// ownership, so a pass that outlives the reset has nothing left to write back
// into the root the reset just cleared.
type isolatedMemoryWorkspace struct {
	liveRoot string
	dir      string
}

// newIsolatedMemoryWorkspace copies liveRoot into a fresh temporary directory,
// git baseline included, so the pass diffs exactly what the live root's own
// baseline says changed. The live root is only read.
func newIsolatedMemoryWorkspace(liveRoot string) (*isolatedMemoryWorkspace, error) {
	dir, err := os.MkdirTemp("", "forebrain-memory-pass-")
	if err != nil {
		return nil, fmt.Errorf("create isolated memory workspace: %w", err)
	}
	workspace := &isolatedMemoryWorkspace{liveRoot: liveRoot, dir: dir}
	if err := copyMemoryRoot(liveRoot, dir); err != nil {
		workspace.discard()
		return nil, fmt.Errorf("copy memory workspace: %w", err)
	}
	return workspace, nil
}

// discard removes the scratch copy. Every way out of a pass runs it — success,
// model failure, lost ownership, cancellation — so a pass leaks no temporary
// directory. A removal that fails is logged rather than returned: it is a
// leftover directory, never a reason to fail the scope's pass.
func (w *isolatedMemoryWorkspace) discard() {
	if err := os.RemoveAll(w.dir); err != nil {
		slog.Warn("remove isolated memory workspace", "path", w.dir, "error", err)
	}
}

// publish writes the pass's changes from the scratch copy back to the live
// root: every file the copy added or rewrote is replaced atomically, every file
// it deleted is removed. Only the paths the copy's own baseline reports as
// changed are touched, so a note a turn captured in the live root while the
// pass ran is left alone rather than mirrored away, and a file whose bytes
// already match the copy is not rewritten, so the modification time that keeps
// a pending note pending does not move. The pass's own diff file is never
// published.
//
// It is not a transaction: a failure part way through leaves the files already
// published in place, each of them whole. The live baseline is reset only
// after a complete publish, so the next pass's diff still covers whatever did
// not land.
func (w *isolatedMemoryWorkspace) publish(ctx context.Context) error {
	status, err := runGit(ctx, w.dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return err
	}
	for _, entry := range strings.Split(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		code, path := entry[:2], entry[3:]
		if path == phase2WorkspaceDiffFile {
			continue
		}
		target := filepath.Join(w.liveRoot, filepath.FromSlash(path))
		if strings.Contains(code, "D") {
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("publish removed %s: %w", path, err)
			}
			continue
		}
		body, err := os.ReadFile(filepath.Join(w.dir, filepath.FromSlash(path)))
		if err != nil {
			return fmt.Errorf("publish read %s: %w", path, err)
		}
		if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, body) {
			continue
		}
		if err := writeFileAtomic(target, string(body)); err != nil {
			return fmt.Errorf("publish wrote %s: %w", path, err)
		}
	}
	return nil
}

// copyMemoryRoot copies the regular files and directories of source into
// destination. Symlinks and every other irregular entry are left out: the copy
// is the whole filesystem the pass may address, and anything reachable only by
// following a link out of its own tree is not memory it consolidates.
func copyMemoryRoot(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, relative)
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, 0o755)
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(target, body, info.Mode().Perm())
		default:
			return nil
		}
	})
}
```

> 说明（照抄即可，别改）：副本用 `os.MkdirTemp("", "forebrain-memory-pass-")`；`publish` 用 `runGit(ctx, w.dir, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")` 取副本相对它自己基线的变更集，`-z` 避免 git 对含空格/引号的文件名加引号；删除动作看状态码里有没有 `D`；内容一致就跳过写入；`phase2WorkspaceDiffFile` 永不发布。
>
> 本步的存储层单元用例（块 10、11）**只能在块 9 的 helper 落地后才存在**，所以它跟生产块同一步 —— F12 的缺陷红态由 Step 1 的 6 条流水线用例证明（它们不引用任何新符号，因此块 1–7 之后能编译且是断言红）。

块 10（`storage_test.go` import 加 `context`）：

<!-- EDIT pkg/memory/storage_test.go -->
Find:
```go
import (
	"database/sql"
	"os"
```
Replace:
```go
import (
	"context"
	"database/sql"
	"os"
```

块 11（`storage_test.go` 末尾追加发布语义单元用例）：

<!-- EDIT pkg/memory/storage_test.go -->
Find:
```go
	for _, name := range []string{"2026-01-10T00-00-01-new.md", "untimestamped.md", "2026-01-01T00-00-00-old.txt"} {
		if _, err := os.Stat(filepath.Join(resources, name)); err != nil {
			t.Fatalf("resource %s was removed: %v", name, err)
		}
	}
}
```
Replace:
```go
	for _, name := range []string{"2026-01-10T00-00-01-new.md", "untimestamped.md", "2026-01-01T00-00-00-old.txt"} {
		if _, err := os.Stat(filepath.Join(resources, name)); err != nil {
			t.Fatalf("resource %s was removed: %v", name, err)
		}
	}
}

// TestIsolatedWorkspacePublishAppliesOnlyThePassChanges pins the publish
// contract: only the paths the copy's own baseline reports as changed are
// written back, no file the pass never touched is deleted or rewritten, a note
// captured in the live root after the copy was taken is neither removed nor
// rewritten, the pass's own diff file never lands in the live root, and a file
// whose bytes already match is left with its modification time alone — which
// is what keeps a note captured during the pass pending for the next one.
func TestIsolatedWorkspacePublishAppliesOnlyThePassChanges(t *testing.T) {
	ctx := context.Background()
	live := t.TempDir()
	writeFile := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	readFile := func(path string) string {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(body)
	}
	notes := filepath.Join(live, "notes")
	writeFile(filepath.Join(live, "MEMORY.md"), "# Memory\n\nold\n")
	writeFile(filepath.Join(notes, "old.md"), "old note\n")
	writeFile(filepath.Join(notes, "keep.md"), "kept note\n")
	if err := prepareMemoryWorkspace(ctx, live); err != nil {
		t.Fatal(err)
	}
	// A note captured after the baseline was taken: untracked in the pass's
	// copy, so the copy reports it as a change although the pass left it
	// exactly as it found it.
	pending := filepath.Join(live, AdHocNotesDir, "2026-12-28T00-00-00-pending.md")
	writeFile(pending, "# note\n\ncaptured while the pass ran\n")
	pendingBefore, err := os.Stat(pending)
	if err != nil {
		t.Fatal(err)
	}
	keptBefore, err := os.Stat(filepath.Join(notes, "keep.md"))
	if err != nil {
		t.Fatal(err)
	}

	workspace, err := newIsolatedMemoryWorkspace(live)
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.discard()
	if err := prepareMemoryWorkspace(ctx, workspace.dir); err != nil {
		t.Fatal(err)
	}
	// A note a turn captures in the live root while the pass is running: the
	// copy never saw it, so it appears in no change set — publishing must
	// leave it alone instead of mirroring the copy's file list onto the live
	// root.
	late := filepath.Join(live, AdHocNotesDir, "2026-12-29T00-00-00-late.md")
	writeFile(late, "# note\n\ncaptured after the copy was taken\n")
	lateBefore, err := os.Stat(late)
	if err != nil {
		t.Fatal(err)
	}
	// The pass's own edits, all of them inside the copy.
	writeFile(filepath.Join(workspace.dir, "MEMORY.md"), "# Memory\n\nnew\n")
	writeFile(filepath.Join(workspace.dir, "notes", "new.md"), "new note\n")
	if err := os.Remove(filepath.Join(workspace.dir, "notes", "old.md")); err != nil {
		t.Fatal(err)
	}
	if err := writeMemoryWorkspaceDiff(workspace.dir, "# Memory Workspace Diff\n\n"); err != nil {
		t.Fatal(err)
	}
	if err := workspace.publish(ctx); err != nil {
		t.Fatal(err)
	}

	if got := readFile(filepath.Join(live, "MEMORY.md")); got != "# Memory\n\nnew\n" {
		t.Fatalf("published MEMORY.md = %q", got)
	}
	if got := readFile(filepath.Join(notes, "new.md")); got != "new note\n" {
		t.Fatalf("published notes/new.md = %q", got)
	}
	if _, err := os.Stat(filepath.Join(notes, "old.md")); !os.IsNotExist(err) {
		t.Fatalf("the file the pass deleted is still in the live root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(live, phase2WorkspaceDiffFile)); !os.IsNotExist(err) {
		t.Fatalf("the pass's own diff file was published into the live root: %v", err)
	}
	pendingAfter, err := os.Stat(pending)
	if err != nil {
		t.Fatalf("the note captured while the pass ran was removed or rewritten: %v", err)
	}
	if !pendingAfter.ModTime().Equal(pendingBefore.ModTime()) || readFile(pending) != "# note\n\ncaptured while the pass ran\n" {
		t.Fatalf("publish rewrote a note the pass never changed: mtime %v -> %v", pendingBefore.ModTime(), pendingAfter.ModTime())
	}
	keptAfter, err := os.Stat(filepath.Join(notes, "keep.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !keptAfter.ModTime().Equal(keptBefore.ModTime()) {
		t.Fatalf("publish rewrote a file the pass never touched: mtime %v -> %v", keptBefore.ModTime(), keptAfter.ModTime())
	}
	lateAfter, err := os.Stat(late)
	if err != nil {
		t.Fatalf("publish removed a note the pass never saw: %v", err)
	}
	if !lateAfter.ModTime().Equal(lateBefore.ModTime()) || readFile(late) != "# note\n\ncaptured after the copy was taken\n" {
		t.Fatalf("publish rewrote a note the pass never saw: mtime %v -> %v", lateBefore.ModTime(), lateAfter.ModTime())
	}
}
```

**Verify**（本步结束时：存储层新用例绿；Step 1 的 6 条焦点用例**仍红**，属预期 —— 修复接线在 Step 3）：

```bash
# 本步结束后累计补丁块数 = 11
gofmt -l pkg/memory/storage.go pkg/memory/storage_test.go     # 期望无输出
go vet -tags fts5 ./pkg/memory                                 # 期望无输出
go test -tags fts5 ./pkg/memory -count=1 -v -run "$PUB" > /tmp/p619-pub.log 2>&1; echo "exit=$?"   # 期望 0
grep -c '^--- PASS:' /tmp/p619-pub.log                         # 期望 1
grep -c '^--- FAIL:' /tmp/p619-pub.log                         # 期望 0
# 此时 MEM619RED 仍然是 6 条红（预期；若变成绿 → STOP 5，说明修复不是 Step 3 做的）
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED" > /tmp/p619-still-red.log 2>&1; echo "exit=$?"   # 期望 1
grep -c '^--- FAIL:' /tmp/p619-still-red.log                   # 期望 6
```

### Step 3: `pipeline.go` 让 `runStage2` 整趟跑在隔离副本上、成功后发布（补丁块 12–22）

块 12（`runStage2` 头部：活根只 `MkdirAll`，建副本 + `defer discard()`，`prepareMemoryWorkspace` 与输入同步都改到副本，构造 `isolated` 这个交给模型的 `Root`）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	if err := prepareMemoryWorkspace(ctx, root.MemoryRoot); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	var rows []Stage1Output
	watermark := claim.InputWatermark
	hasInput := false
	if scope.Kind == ScopeProject {
		rows, err = p.Store.SelectStage1ForPhase2(ctx, scope.Key, settings.MaxRawMemoriesForConsolidation, settings.MaxUnusedDays)
		if err != nil {
			return fail("failed_load_stage1_outputs", err)
		}
		for index := range rows {
			rows[index].RolloutPath = root.rolloutEvidencePath(rows[index].ThreadID, rows[index].SourceUpdatedAt)
		}
		for _, row := range rows {
			if row.SourceUpdatedAt > watermark {
				watermark = row.SourceUpdatedAt
			}
		}
		if err := syncPhase2WorkspaceInputs(root.MemoryRoot, rows); err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
		hasInput = len(rows) > 0
	} else if globalCandidatesChangedSince(p.Roots, claim.InputWatermark) {
		hasInput, err = syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, claim.InputWatermark)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
```
Replace:
```go
	if err := os.MkdirAll(root.MemoryRoot, 0o755); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	var rows []Stage1Output
	watermark := claim.InputWatermark
	hasInput := false
	if scope.Kind == ScopeProject {
		rows, err = p.Store.SelectStage1ForPhase2(ctx, scope.Key, settings.MaxRawMemoriesForConsolidation, settings.MaxUnusedDays)
		if err != nil {
			return fail("failed_load_stage1_outputs", err)
		}
		for index := range rows {
			rows[index].RolloutPath = root.rolloutEvidencePath(rows[index].ThreadID, rows[index].SourceUpdatedAt)
		}
		for _, row := range rows {
			if row.SourceUpdatedAt > watermark {
				watermark = row.SourceUpdatedAt
			}
		}
	}
	// The whole pass runs in an isolated copy of the scope's memory root: the
	// workspace it prepares, the inputs it syncs, the diff it hands the model
	// and every file the model writes stay inside that copy. The live root is
	// written only by publish, which happens once the pass re-confirmed that
	// it still owns this scope's consolidation job — a memory reset removes
	// that ownership, so a pass that outlives a reset has nothing left to
	// write back into the root the reset just cleared.
	workspace, err := newIsolatedMemoryWorkspace(root.MemoryRoot)
	if err != nil {
		return fail("failed_prepare_workspace", err)
	}
	defer workspace.discard()
	if err := prepareMemoryWorkspace(ctx, workspace.dir); err != nil {
		return fail("failed_prepare_workspace", err)
	}
	// isolated is the root the model addresses: the same scope and state
	// roots, with the memory root pointing at the pass's own copy.
	isolated := root
	isolated.MemoryRoot = workspace.dir
	if scope.Kind == ScopeProject {
		if err := syncPhase2WorkspaceInputs(workspace.dir, rows); err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
		hasInput = len(rows) > 0
	} else if globalCandidatesChangedSince(p.Roots, claim.InputWatermark) {
		hasInput, err = syncGlobalPhase2InputsSince(p.Roots, workspace.dir, claim.InputWatermark)
		if err != nil {
			return fail("failed_sync_workspace_inputs", err)
		}
	}
```

块 13（空输入跳过判断读副本）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	if !hasInput && !hasExtensionInput(root.MemoryRoot) && !consolidationArtifactsExist(root.MemoryRoot) {
```
Replace:
```go
	if !hasInput && !hasExtensionInput(workspace.dir) && !consolidationArtifactsExist(workspace.dir) {
```

块 14（diff 快照、快路径与 diff 文件都改到副本；`markConsolidationStart(root, ...)` 仍写活根的状态根标记）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	snapshot := time.Now().Add(-time.Second)
	diff, changed, err := memoryWorkspaceDiff(ctx, root.MemoryRoot)
	if err != nil {
		return fail("failed_workspace_status", err)
	}
	if !changed && validateConsolidationArtifacts(root.MemoryRoot) == nil {
		if err := markConsolidationStart(root, snapshot); err != nil {
			slog.Warn("record memory consolidation marker", "error", err)
		}
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	if err := writeMemoryWorkspaceDiff(root.MemoryRoot, diff); err != nil {
		return fail("failed_workspace_diff_file", err)
	}
```
Replace:
```go
	snapshot := time.Now().Add(-time.Second)
	diff, changed, err := memoryWorkspaceDiff(ctx, workspace.dir)
	if err != nil {
		return fail("failed_workspace_status", err)
	}
	if !changed && validateConsolidationArtifacts(workspace.dir) == nil {
		if err := markConsolidationStart(root, snapshot); err != nil {
			slog.Warn("record memory consolidation marker", "error", err)
		}
		_, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
		return err
	}
	if err := writeMemoryWorkspaceDiff(workspace.dir, diff); err != nil {
		return fail("failed_workspace_diff_file", err)
	}
```

块 15（summary 测量读副本：`SummaryPath(isolated)`）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
		raw, err := os.ReadFile(SummaryPath(root))
```
Replace:
```go
		raw, err := os.ReadFile(SummaryPath(isolated))
```

块 16（consolidation prompt 的 `$MEMORY_ROOT` 指向副本）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	prompt := buildConsolidationPrompt(root.MemoryRoot, scope, before)
```
Replace:
```go
	prompt := buildConsolidationPrompt(workspace.dir, scope, before)
```

块 17（主轮 consolidator 拿到 `isolated`）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	if agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, root, prompt); agentErr != nil {
```
Replace:
```go
	if agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, isolated, prompt); agentErr != nil {
```

块 18（主轮产物校验读副本）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	if err := validateConsolidationArtifacts(root.MemoryRoot); err != nil {
		stopHeartbeat()
		return fail("failed_invalid_artifacts", err)
	}
	final, err := measure()
```
Replace:
```go
	if err := validateConsolidationArtifacts(workspace.dir); err != nil {
		stopHeartbeat()
		return fail("failed_invalid_artifacts", err)
	}
	final, err := measure()
```

块 19（修复轮 prompt 指向副本）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
		repair := buildConsolidationPrompt(root.MemoryRoot, scope, nil)
```
Replace:
```go
		repair := buildConsolidationPrompt(workspace.dir, scope, nil)
```

块 20（修复轮 consolidator 拿到 `isolated`）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
		if err := p.Consolidator.RunMemoryConsolidation(agentCtx, root, repair); err != nil {
```
Replace:
```go
		if err := p.Consolidator.RunMemoryConsolidation(agentCtx, isolated, repair); err != nil {
```

块 21（修复轮产物校验读副本）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
		if err := validateConsolidationArtifacts(root.MemoryRoot); err != nil {
			stopHeartbeat()
			return fail("failed_invalid_artifacts", err)
		}
		final, err = measure()
```
Replace:
```go
		if err := validateConsolidationArtifacts(workspace.dir); err != nil {
			stopHeartbeat()
			return fail("failed_invalid_artifacts", err)
		}
		final, err = measure()
```

块 22（收尾：publish → 活根重立基线 → 写 marker → 标记成功，`owned=false` 只告警）：

<!-- EDIT pkg/memory/pipeline.go -->
Find:
```go
	logSummaryBudget(scope, before, final)
	if err := resetMemoryWorkspaceBaseline(ctx, root.MemoryRoot, snapshot); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := markConsolidationStart(root, snapshot); err != nil {
		slog.Warn("record memory consolidation marker", "error", err)
	}
	_, err = p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	return err
}
```
Replace:
```go
	logSummaryBudget(scope, before, final)
	// The pass still owns this scope's consolidation job, so its result may
	// land. A reset that got in between the ownership check above and this
	// publish is the one window left: it is as short as the copy of the
	// changed files, never the minutes the model ran.
	if err := workspace.publish(ctx); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := resetMemoryWorkspaceBaseline(ctx, root.MemoryRoot, snapshot); err != nil {
		return fail("failed_workspace_commit", err)
	}
	if err := markConsolidationStart(root, snapshot); err != nil {
		slog.Warn("record memory consolidation marker", "error", err)
	}
	succeeded, err := p.Store.MarkGlobalPhase2Succeeded(ctx, scope, claim.OwnershipToken, watermark, rows)
	if err != nil {
		return err
	}
	if !succeeded {
		slog.Warn("memory consolidation published after its scope was reset", "scope", scope.ID())
	}
	return nil
}
```

**Verify**（全绿）：

```bash
# 本步结束后累计补丁块数 = 22（全部补丁块）
gofmt -l pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go   # 期望无输出
go vet -tags fts5 ./pkg/memory                                 # 期望无输出
go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619" > /tmp/p619-focus.log 2>&1; echo "exit=$?"   # 期望 0
grep -c '^--- PASS:' /tmp/p619-focus.log                        # 期望 7
grep -c '^--- FAIL:' /tmp/p619-focus.log                        # 期望 0
grep -q 'no tests to run' /tmp/p619-focus.log && echo "BUG: no tests ran" || echo "no-tests-to-run=absent"
go test -tags fts5 ./pkg/memory -count=1                        # 期望 ok（含 instruction_test.go 的 6 条 runStage2 用例与 611 的重置用例）
go test -tags fts5 ./pkg/run -count=1 -run 'Mem'                # 期望 ok
```

### Step 4: 收尾核对（不改代码）

```bash
git diff --name-only -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go   # 4 个文件
git status --porcelain -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go  # 提交后为空
# 生产守卫锚点（作者在最终树上实跑计数）
grep -c 'newIsolatedMemoryWorkspace(root.MemoryRoot)' pkg/memory/pipeline.go        # 期望 1
grep -c 'defer workspace.discard()' pkg/memory/pipeline.go                          # 期望 1
grep -c 'workspace.publish(ctx)' pkg/memory/pipeline.go                             # 期望 1
grep -c 'RunMemoryConsolidation(agentCtx, isolated' pkg/memory/pipeline.go          # 期望 2
grep -c 'RunMemoryConsolidation(agentCtx, root' pkg/memory/pipeline.go              # 期望 0
grep -c 'SummaryPath(isolated)' pkg/memory/pipeline.go                             # 期望 1
grep -c 'validateConsolidationArtifacts(workspace.dir)' pkg/memory/pipeline.go      # 期望 3
grep -c 'memoryWorkspaceDiff(ctx, workspace.dir)' pkg/memory/pipeline.go            # 期望 1
grep -c 'root.MemoryRoot' pkg/memory/pipeline.go                                   # 期望 5（prepareScopes 2 + runStage2 的 MkdirAll / 副本来源 / 基线重立 3）
grep -c 'func newIsolatedMemoryWorkspace' pkg/memory/storage.go                     # 期望 1
grep -c 'func (w \*isolatedMemoryWorkspace) publish(ctx context.Context) error' pkg/memory/storage.go   # 期望 1
grep -c 'func copyMemoryRoot' pkg/memory/storage.go                                 # 期望 1
grep -c 'dbx.SQL{' pkg/memory/storage.go pkg/memory/pipeline.go                     # 期望两个文件都是 0（本计划零 SQL 字面量）
```

## Test plan

新增/更新的 7 条用例全部在 `pkg/memory`，用真实 SQLite（`newTestStore` → `state.OpenStateForTest`）、真实 `Store`、真实 `runStage2`、真实文件系统 `Roots`（`testRoots` → `t.TempDir()`）与既有 fake（`markerConsolidator`，本计划给它加了 `lastRoot()`）。参照的既有模式：`phase2Pipeline`（`instruction_test.go:633`，插 stage-1 行 + `EnqueueGlobalPhase2`）、`TestRunStage2ConsolidatesAndCommitsBaseline`（`instruction_test.go:651`）、`TestProjectResetDoesNotResurrectExtractedMemory`（`pipeline_test.go:888`，重置对 = `ResetScope` + `Clear`）、`ageGlobalConsolidationJob`（把 job 的 `finished_at` 拨出 cooldown）。

1. `TestResetDuringConsolidationLeavesTheClearedRootEmpty`（`pipeline_test.go`）——**F12 缺陷回归（主路径 + 并发边界）**：项目 scope 有一条 stage-1 输入行；`gatedConsolidator` 进入 consolidator 后停住（`entered` 通道）→ 测试按入口相同顺序做重置对 `Store.ResetScope(project)` + `Clear(liveRoot)` → 放行 consolidator（它**忽略 ctx 取消**、往它被交给的 root 写合法 `MEMORY.md`/`memory_summary.md` 并返回 `nil`）→ 断言：`runStage2` 返回非 nil 且错误含 `ownership`；活根**没有** `MEMORY.md`/`memory_summary.md`（红态就是这两个文件被写回，见 `Root cause and evidence`）；consolidator 调用数恰 1；它拿到的 root **不是**活根；该副本目录在 pass 结束后**不存在**（`os.IsNotExist`）；活根在 pass 运行期间就没出现过产物（`sawLiveRootArtifacts()` 为假）；重置删掉的作业行**没有**被失败的 pass 复活（`fb_memory_jobs` 该 job_key 行数 = 0）。
2. `TestConsolidationRunsInACopyAndPublishesAfterwards`（`pipeline_test.go`）——**正常路径 + 隔离 + 发布 + 基线干净**：`markerConsolidator` 成功跑一趟 → 断言：consolidator 调用数 1；它拿到的 root 不是活根，且该目录 pass 后已删除；活根有了 `MEMORY.md`（含 `PUBLISHED-MARKER`）、`memory_summary.md`（`v1` 开头）、`raw_memories.md`（含 `PUBLISHED-MARKER`，证明生成输入也被发布）；活根 `memoryWorkspaceDiff` 干净（`changed=false`，证明 publish 之后重立了基线）；作业行 `status=done`；**第二趟**：把 job 的 `finished_at` 拨出 cooldown 再跑一趟 → 新 consolidator 调用数 **0**（副本继承了活根基线，同一份输入不会被重复整合，证明隔离不会造成「每趟都像有变更」的模型消耗）。
3. `TestConsolidationFailurePublishesNothingIntoTheLiveRoot`（`pipeline_test.go`）——**失败路径（模型报错）**：`brokenConsolidator` 写完合法产物后返回错 → 断言 `runStage2` 返回含该错误的 error；活根**没有** `MEMORY.md`/`memory_summary.md`/`raw_memories.md`；它拿到的 root 不是活根且已删除；作业行**不是** `done`（不谎报成功；注意**不要**断言 `status=error`/`last_error`，见 Owner decisions 第 2 条发现）。
4. `TestConsolidationInvalidArtifactsPublishNothing`（`pipeline_test.go`）——**失败路径（校验失败）**：`brokenConsolidator` 写出不合规 summary（无 `v1` 头）但返回 `nil` → 断言 `runStage2` 非 nil；活根没有 `MEMORY.md`/`memory_summary.md`；副本已删除；作业行不是 `done`。
5. `TestCancelledConsolidationPublishesNothing`（`pipeline_test.go`）——**失败路径（ctx 取消）**：`gatedConsolidator` 进入后 `cancel()` 再放行（consolidator 照样写完并返回 `nil`）→ 断言 `runStage2` 非 nil；活根没有 `MEMORY.md`/`memory_summary.md`；副本已删除。
6. `TestConsolidateWorkspaceIntegratesOnlyTheWorkspace`（`pipeline_test.go`，**既有用例更新**）——把「consolidator 拿到的是活根」换成「拿到的是副本，且副本里读得到全局 scope 那条迁移 note（`probe` 读出 `a note the migration wrote`）」，其余断言（未认领原生 rollout、未 prune stage-1 输出、scope 仍被 prepareScopes 播种 `extensions/ad_hoc/instructions.md`）保持不变。
7. `TestIsolatedWorkspacePublishAppliesOnlyThePassChanges`（`storage_test.go`）——**发布语义单元（边界 + 失败防护）**：活根先放 `MEMORY.md`、`notes/old.md`、`notes/keep.md` 并 `prepareMemoryWorkspace` 立基线；再写一条基线之后的 pending note（`extensions/ad_hoc/notes/...-pending.md`，在副本里是未跟踪文件）；建副本（`newIsolatedMemoryWorkspace`）+ `prepareMemoryWorkspace(workspace.dir)`；**副本建好之后**再往活根写一条 pass 根本看不见的 note（`extensions/ad_hoc/notes/2026-12-29T00-00-00-late.md`）；然后在副本里改 `MEMORY.md`、加 `notes/new.md`、删 `notes/old.md`、写 `phase2_workspace_diff.md`；`publish(ctx)` → 断言：`MEMORY.md` 与 `notes/new.md` 的新内容在活根；`notes/old.md` 被删；`phase2_workspace_diff.md` **不在**活根；pending note 仍在且**mtime 未变**（字节相同不重写 —— 这是「pass 期间写下的 note 仍 pending」的承重条件）；`notes/keep.md` 的 mtime 未变（没被碰过的文件一个都不重写）；**那条副本里根本没有的 late note 仍在活根、内容与 mtime 都没变**（钉住「publish 不做镜像删除」，把副本的文件清单盖到活根上就会把它删掉）。

回归包与预期：

- `go test -tags fts5 ./pkg/memory -count=1` → `ok`（含不在 In scope 的 `instruction_test.go` 全部用例：6 条 `runStage2` 用例与 `TestNotesCapturedDuringConsolidationStayPending`）。
- `go test -tags fts5 ./pkg/run -count=1 -run 'Mem'` → `ok`（`TestConsolidateMemoryWorkspaceMirrorsTheNowContract` 等）。
- `go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` → 两个包 `ok`（两条重置入口的调用方用例）。
- `go test -tags fts5 ./pkg/architecture -count=1`（**不带 skip**）→ `ok`（含 `TestSQLiteStatementsUnchanged` 与 `TestTestFilesCorrespondToProductionFiles`、`TestFileNamesHaveAtMostTwoUnderscores`、分层/fan-out 门禁等）。**`TestSQLiteStatementsUnchanged` 必须绿**：本计划不改任何 SQL 字面量，基线树已含 611 Step 4 再生的快照（298 语句）；若它红就是**真漂移**（worktree 的 SQL 基线没对齐），按 `STOP 6` 原样上报，**不要**自己跑快照再生脚本。

## Done criteria

- [ ] `git diff --name-only -- pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go` 恰是这 4 个文件；`git status --porcelain -- <同样 4 个路径>` 提交后为空；`git diff --name-only 7d193fea -- pkg/architecture/testdata/sqlite_sql_snapshot.json pkg/state/schema.sql pkg/state/schema_mysql.sql pkg/state/schema_postgres.sql pkg/memory/jobs.go pkg/memory/store.go pkg/memory/workspace.go pkg/memory/instruction_test.go | wc -l` == 0（零 SQL/快照/schema/Out of scope 改动）。
- [ ] 7 条焦点用例：`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619"` 退出码 0、`grep -c '^--- PASS:'` 恰为 7、`grep -c '^--- FAIL:'` 为 0、`no tests to run` 为 0。
- [ ] `go test -tags fts5 ./pkg/memory -count=1` → `ok`。
- [ ] `grep -c '^func TestResetDuringConsolidationLeavesTheClearedRootEmpty' pkg/memory/pipeline_test.go` == 1；`grep -c '^func TestConsolidationRunsInACopyAndPublishesAfterwards' pkg/memory/pipeline_test.go` == 1；`grep -c '^func TestConsolidationFailurePublishesNothingIntoTheLiveRoot' pkg/memory/pipeline_test.go` == 1；`grep -c '^func TestConsolidationInvalidArtifactsPublishNothing' pkg/memory/pipeline_test.go` == 1；`grep -c '^func TestCancelledConsolidationPublishesNothing' pkg/memory/pipeline_test.go` == 1；`grep -c '^func TestIsolatedWorkspacePublishAppliesOnlyThePassChanges' pkg/memory/storage_test.go` == 1。
- [ ] 生产守卫锚点（Step 4 的 grep 块）：`newIsolatedMemoryWorkspace(root.MemoryRoot)` = 1、`defer workspace.discard()` = 1、`workspace.publish(ctx)` = 1、`RunMemoryConsolidation(agentCtx, isolated` = 2、`RunMemoryConsolidation(agentCtx, root` = 0、`SummaryPath(isolated)` = 1、`validateConsolidationArtifacts(workspace.dir)` = 3、`memoryWorkspaceDiff(ctx, workspace.dir)` = 1、`root.MemoryRoot` = 5、`func newIsolatedMemoryWorkspace` = 1、`func copyMemoryRoot` = 1、`dbx.SQL{` 在 `storage.go`/`pipeline.go` 都是 0。
- [ ] `go test -tags fts5 ./pkg/run -count=1 -run 'Mem'` → `ok`；`go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` 两个包 `ok`；`go test -tags fts5 ./pkg/architecture -count=1`（**不带 skip**，含 `TestSQLiteStatementsUnchanged`）→ `ok`。
- [ ] `gofmt -l pkg/memory/pipeline.go pkg/memory/storage.go pkg/memory/pipeline_test.go pkg/memory/storage_test.go` 无输出；`go vet -tags fts5 ./pkg/memory` 无输出、退出码 0。
- [ ] 零 schema 迁移、零新表/新列、零新持久化状态文件（publish 只写既有记忆文件，副本在系统临时目录且 pass 结束即删）。
- [ ] 提交（若派发简报要求提交）：Conventional Commits、`git commit -s`、footer `Executed-by: <模型显示名>@<effort>`，只含这 4 个文件；未 push、未 merge。

## STOP conditions

1. Step 0 的 `Current state` 锚点摘录与目标文件内容不符（内容漂移，不是行号移动），或 `git rev-parse --short HEAD` 不是派发简报给的基线，或 `git status --porcelain -- <4 个 In scope 路径>` 不干净（有别人的未提交改动）。
2. 前置计划 611 的契约符号缺失：`pkg/memory/storage.go` 的 `syncGlobalPhase2InputsSince`、`pkg/memory/pipeline.go` 的 `globalCandidatesChangedSince`、`pkg/memory/store.go` 的 `resetStage1` 任一 `grep -c 'func ...'` 不是 1（说明 611 没合入这个 worktree）。
3. 实现过程中需要修改任何 Out of scope 文件才能让测试变绿 —— 尤其 `pkg/memory/jobs.go`（连 `MarkGlobalPhase2Failed` 的 SQL 拼接缺陷都不要在这里修）、`pkg/memory/store.go`、`pkg/memory/workspace.go`（`prepareMemoryWorkspace`/`memoryWorkspaceDiff`/`validateConsolidationArtifacts`/`resetMemoryWorkspaceBaseline`/`runGit` 必须按现状复用）、`pkg/memory/instruction_test.go`、`pkg/run/memory_llm.go`、`pkg/gateway/memories_api.go`、`pkg/tui/chat_slash.go`。**发现必须改它们 → 停下来报告，不要越界**。
4. 需要状态库结构变更（加表/加列/改列型/升 schema 版本/加迁移）、需要修改任何 SQL 字面量或再生 `sqlite_sql_snapshot.json`，或架构门禁（`TestSQLiteStatementsUnchanged`、`TestStatementsHaveDialectArms`、`TestEveryDBXSQLArmIsFilled`、`TestStateTablesExistInEveryDialectSchema`、`fanOutBudgets`/分层门禁）要求超出本计划契约；**绝不**私自加列/表或再生快照。
5. 同一处 Verify 修一次后第二次仍失败；或 Step 1 红态不是 6 条断言红（出现编译失败、某条 PASS、红态缺条、或 `no tests to run`）；或 Step 2 结束时那 6 条就已经绿（说明修复接线没落在 Step 3）。
6. 回归失败点落在本计划没改动的文件/其它计划负责的文件上 —— 例如 `./pkg/memory` 出现 `instruction_test.go` 的失败（尤其 `TestNotesCapturedDuringConsolidationStayPending`、6 条 `runStage2` 用例）、`./pkg/run` 出现记忆用例之外的失败；以及 `./pkg/architecture` 的 `TestSQLiteStatementsUnchanged` 红 —— 本计划零 SQL 改动、基线树快照已是 298 语句，它红就是**真漂移**（worktree 的 SQL 基线没对齐），原样上报完整输出，不修、不回退、不绕过、不自己再生快照。
7. 隔离副本泄漏或写错位置：`os.MkdirTemp` 被改成建在 `memories/` 目录或 `projects/` 下（会被 `Roots.ListProjectScopes` 当成一个项目 scope）、或临时目录在任一出口没被删（用例 1/2/3/4/5 的 `os.Stat(workspace.MemoryRoot)` 断言就是这一条的门）、或 `publish` 开始做「镜像删除」（删掉副本里没有的活根文件；用例 7 那条 `late` note 断言就是这条的门）。任一条出现 → 停止并报告，不要改测试放宽断言。
8. 用例 2 的第二趟断言变红（同一份输入被重复整合，`second.callCount() != 0`）且不是 cooldown 造成的（`TryClaimGlobalPhase2` 看到 `Phase2Cooldown` 时用例会因别的断言缺证据而不成立）—— 说明副本继承的基线与活根不一致，停下来报告。

## Maintenance notes

- **延迟/资源（本改动的核心权衡）**：每个阶段二 pass 多一次「把该 scope 的记忆根拷进系统临时目录」+ 一次「把变更集拷回活根」的磁盘 I/O。实测一个项目根 124K–216K（本机 `~/.forebrain/workspace/memories` 共 16M/2234 个文件，最大单项目 ~216K），相对一趟几秒到几分钟的模型 run 可忽略；磁盘峰值 = 一个 scope 根的副本（百 KB 级），`defer workspace.discard()` 在任何出口删除（Step 2 的 `discard` 失败只 `slog.Warn`）。**copy 也包含 `.git`**（基线只有一两个 commit，几十 KB）：这是模型看到的工作区与 diff 必须与活根一致的代价。跳过路径（无输入无产物）现在也建一次副本再丢弃 —— 多了上述拷贝，换掉的是这次 pass 原本会做的活根写（`raw_memories.md` 等），净磁盘写更少。
- **与 611 的交互（reviewer 必查）**：611 的全局纪元门（`globalCandidatesChangedSince`，纳秒）+ 全局重置把重置瞬间记进全局 job 的 `input_watermark` 全部原样保留；本计划把 `syncGlobalPhase2InputsSince(p.Roots, root.MemoryRoot, ...)` 的目标从活根换成副本，**读**项目 scope 候选文件仍是活根（只读），纪元比较一纳秒都没动。全局 `ResetScope` 之后的在飞 pass：job 行被关成 `done` 且 `ownership_token` 清空 → `HeartbeatGlobalPhase2` 返回 `false` → 本计划在 publish 之前的确认把它挡掉，副本丢弃，活根（已被 `Clear`）保持空。项目的 `ResetScope` 直接删行，同理。Stage-1 的游标/水位/`resetStage1` 一行不改。
- **行为变化（诚实记录，Owner decisions 第 8 条）**：跳过路径（`!hasInput && !hasExtensionInput && !artifacts`）不再把 `raw_memories.md` / `promotion_candidates.md` 写进活根，也不在活根 prune 过期 `rollout_summaries/*.md` 与 >7 天的 extension resource。这些文件是生成输入/housekeeping，不是用户记忆；下一个真正发布的 pass 会用 `syncPhase2WorkspaceInputs` 补做清理。用户可读的 `MEMORY.md`/`memory_summary.md`/note 不受影响。另一处同类变化：`prepareMemoryWorkspace(ctx, root.MemoryRoot)` 换成 `os.MkdirAll` 之后，它在活根上顺带 `removeWorkspaceDiff(root)` 的动作不再发生在每趟开场，所以升级前某次失败 pass 遗留在活根的 `phase2_workspace_diff.md` 会一直留到下一次**成功发布**的 pass（`resetMemoryWorkspaceBaseline` 里 `removeWorkspaceDiff`）才被清掉；它是个隐藏的生成文件、而且被 `memoryWorkspaceDiff` 明确排除（不进 Status/Diff，也不进本 pass 的变更集），影响只是活根里多一个不可见文件，不碰也不藏用户记忆。
- **残余窗口**：所有权确认 → publish 之间（毫秒级）落地的重置仍可能被写回，随后 `MarkGlobalPhase2Succeeded` 返回 `owned=false`，本计划只 `slog.Warn("memory consolidation published after its scope was reset", ...)`。不做回滚：此时无法区分「重置的 `Clear` 在我的 publish 之前还是之后」，回滚式删除会误删用户刚写下的 note。彻底关闭这个窗口需要 `Clear` 与 publish 之间的一把锁（跨进程/跨 surface，`pkg/memory/control.go` + `pkg/gateway` + `pkg/tui` 都要改），**刻意延后**。
- **publish 不是事务**：中途失败时已发布的文件留在活根（每个文件都是原子替换，不会半截）；活根基线只在 publish 完整成功后才重立，所以下一趟的 diff 仍覆盖没落地的部分，模型会再整合一次。失败原因走既有 `fail("failed_workspace_commit", err)`（与今天 `resetMemoryWorkspaceBaseline` 失败同一个 reason）。**已发布的输入文件**（`raw_memories.md` 等）与模型未认的 `rollout_path:`（仍指向活的状态根）与今天一致。
- **并发**：pass 期间用户在活根新写的 note 不在副本的变更集里 → publish 不碰它（`memoryWorkspaceDiff` 的活根 diff 仍会看到它，下一趟整合）；副本里被模型改写的 note 的 mtime 会变成发布时刻（晚于 snapshot），因此下一趟仍 pending（与今天模型直接写活根的行为一致）。`publish` 只读副本的 git 状态、只写活根变更的文件，不加锁；两个 scope 的 pass 并行互不影响（各自副本 + 各自根）。
- **跨平台**：临时目录 `os.MkdirTemp("", ...)`（Windows/macOS/Linux 一致；不建在 `memories/` 里）；publish 用 git 的状态列表 `--porcelain=v1 -z`（`-z` 免了含空格/引号文件名的转义），路径经 `filepath.FromSlash` 转成各平台分隔符；`filepath.WalkDir` 复制时跳过符号链接等非常规条目（不让模型经链接读到副本之外，也不把链接写回活根）；不写死 `/tmp`、`/Users/...`。
- **内存/句柄**：没有常驻 goroutine 或打开句柄（`copyMemoryRoot` 与 `publish` 都是同步逐个文件读写，`os.ReadFile`/`writeFileAtomic` 即开即关）；心跳协程的启动/停止路径一字未改（仍是 `stopHeartbeat` 先取消再 drain）。
- **reviewer 必查点**：(1) 成功路径的发布发生在最后一个所有权确认**之后**（不能在确认之前）；(2) 每条失败出口都不碰活根；(3) `defer workspace.discard()` 在 `newIsolatedMemoryWorkspace` 成功之后立刻注册；(4) publish 不做镜像删除、不发布 diff 文件、字节相同不重写；(5) `instruction_test.go` 与 611 的 7 条重置用例不改也绿；(6) `grep -c 'RunMemoryConsolidation(agentCtx, root'` == 0（漏改一处就是活根写）；(7) 副本的 baseline 继承（用例 2 第二趟 0 次模型调用）。
- **刻意延后**：`MarkGlobalPhase2Failed` 的 SQL 拼接缺陷（`pkg/memory/jobs.go`，缺 ` AND `）应当另开一份计划修（同时要修它的 `dbx.Placeholder(d, 9)` 序号与三方言 arm），本计划只把它记进 Owner decisions 并从断言里剔除；`Clear` 与 publish 的互斥锁（见上「残余窗口」）；`pkg/memory/workspace.go` 里 `runGit` 的 `CombinedOutput` 把 stderr 混进 stdout 的问题（`publish` 用 `-z` 解析，本计划不依赖它的 stderr 干净，但这是相邻的粗糙处）；`pkg/memory/control.go` 的 `Clear` 不区分「正在跑的 pass」（要靠 620/后续计划）。
- **回滚**：单提交回滚即可 —— 删 `isolatedMemoryWorkspace`/`newIsolatedMemoryWorkspace`/`discard`/`publish`/`copyMemoryRoot`，`runStage2` 恢复在活根上跑（撤 11 个 `pipeline.go` 块），撤 `storage.go` 新增 import，测试块同步回退；无数据迁移、无库结构变更、无快照改动，回滚后旧行为立即生效（旧行为就是 F12 缺陷本身）。

## 评审记录

### 起草 dry-run 自验（作者实跑，第 0 轮）

> 本节是**第 0 轮定稿**时的实跑记录。第 1 轮评审后的修订（基线树已再生 SQLite 快照 298 语句、`TestSQLiteStatementsUnchanged` 必须随整包绿、Step 0 的 `root.MemoryRoot` 期望值改成 14、用例 7 补 `late` note 断言）以紧随其后的 `### 修订记录（第 1 轮评审后）` 为准 —— 本节里「基线树不含 611 快照 / 架构门带 `-skip` / 用例 7 缺镜像删除断言」的叙述已被取代。

- **基线树与副本**：基线 `/private/tmp/memory-plans-gen/base/for-619`（= w1-src + 611 最终 9 块，`git` 元数据干净）。作者在副本 `/private/tmp/memory-plans-gen/mech-619`（`python3 /tmp/memory-plans-gen/mktree.py /tmp/memory-plans-gen/mech-619 --from-tree /private/tmp/memory-plans-gen/base/for-619 --go`）上先写探针（= Step 1 的 6 条用例）实跑红态，再写生产代码实跑绿态，最后用**计划定稿的 22 个补丁块**在干净副本上做机械回放复验（红态副本 + 绿态副本 + mutation 副本；全部在 `/tmp/memory-plans-gen/` 下，按磁盘纪律验证完已删；下文行号是**回放副本**上的实测值）。
- **完整回放命令**：`python3 /tmp/memory-plans-gen/replay.py --plan plans/619-memory-reset-phase2-isolation.md --tree <副本> --list-blocks` → 22 块（1–7 `pipeline_test.go`、8–9 `storage.go`、10–11 `storage_test.go`、12–22 `pipeline.go`）；`--upto-block 7` 红态、全量绿态见下。另外作者用脚本从基线树按这 22 块逐块重建，结果与自己实写的 4 个文件**逐字节一致**（`ok reconstruct` 4 行）。
- **红态验证（`--upto-block 7`，只回放 7 个测试块）**：`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED"` → **退出码 1；`^--- FAIL:` = 6、`^--- PASS:` = 0；`build failed` 0；`no tests to run` 0**。失败测试名与断言原文：
  - `TestConsolidateWorkspaceIntegratesOnlyTheWorkspace`：`the pass consolidated the live global root "/private/tmp/.../memories/global" in place, want an isolated workspace`
  - `TestResetDuringConsolidationLeavesTheClearedRootEmpty`：`the live memory root was written by a pass that published nothing: MEMORY.md = # Memory / - the user prefers tabs LATE-WRITEBACK-MARKER`
  - `TestConsolidationRunsInACopyAndPublishesAfterwards`：`the pass consolidated the live memory root "/private/tmp/.../memories/projects/-project" instead of an isolated workspace`
  - `TestConsolidationFailurePublishesNothingIntoTheLiveRoot`：`the live memory root was written by a pass that published nothing: MEMORY.md = # Memory / - the user prefers tabs FAILED-PASS-MARKER`
  - `TestConsolidationInvalidArtifactsPublishNothing`：同上（`FAILED-PASS-MARKER`）
  - `TestCancelledConsolidationPublishesNothing`：`the live memory root was written by a pass that published nothing: MEMORY.md = # Memory / - the user prefers tabs LATE-WRITEBACK-MARKER`
- **绿态验证（全量回放 22 块）**：
  - 焦点 7 条：`-v -run "$MEM619"` → 退出码 0、`^--- PASS:` = **7**、`^--- FAIL:` = 0、`no tests to run` = 0（含 Step 2 才出现的 `TestIsolatedWorkspacePublishAppliesOnlyThePassChanges`）。
  - `go test -tags fts5 ./pkg/memory -count=1` → `ok  github.com/forebrain-harness/forebrain-harness/pkg/memory`（回放副本上 14.8s；含 **未改** 的 `instruction_test.go` 6 条 `runStage2` 用例与 `TestNotesCapturedDuringConsolidationStayPending`、611 的 7 条重置用例）。
  - `go test -tags fts5 ./pkg/run -count=1 -run 'Mem'` → `ok  .../pkg/run`（2.3s）；`go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1 -run 'Memor'` → 两个包都 `ok`（1.4s / 3.0s，两条重置入口的调用方用例）。
  - `go test -tags fts5 ./pkg/architecture -count=1 -skip '^TestSQLiteStatementsUnchanged$'` → `ok  .../pkg/architecture`（4.5s）。**（已作废，见修订记录 CR619-03：现在是整包不带 `-skip`，`TestSQLiteStatementsUnchanged` 必须绿）** `TestSQLiteStatementsUnchanged` 当时在作者副本上红：`295 snapshotted, 298 found`，缺失语句全是 611 的记忆 SQL（`DELETE FROM fb_memory_jobs WHERE agent_id=? AND kind=?`、`INSERT INTO fb_memory_stage1_outputs(...) VALUES(?,?,?,?,'','',NULL,?,?)`、`SELECT COALESCE(MAX(id),0) FROM fb_messages ...`、stage1 计数/重置列表等）—— 原因是当时基线树 `for-619` 由 611 的回放块构成、**不含** 611 Step 4 用脚本再生的快照文件；`go run ./scripts/sqlite-sql-snapshot -out /tmp/...` 实测写 `298 statements`，与本计划改动无关（本计划未增删任何 SQL 字面量）。
  - `gofmt -l` 四个文件无输出；`go vet -tags fts5 ./pkg/memory` 无输出、退出码 0。
- **反证（mutation，在 `/tmp` 副本上逐个改坏再恢复）**：
  1. 删掉 publish 之前那次所有权确认（`owned, err := p.Store.HeartbeatGlobalPhase2(ctx, scope, claim.OwnershipToken)` 那 7 行）→ `TestResetDuringConsolidationLeavesTheClearedRootEmpty` 变红：`the pass the reset interrupted returned <nil>, want a lost-ownership error`（同一条用例里随后的活根断言也会红，先撞上这条）。证明「确认在 publish 之前」是承重守卫。
  2. 把 `isolated.MemoryRoot = workspace.dir` 改回 `isolated.MemoryRoot = root.MemoryRoot`（模型又拿到活根）→ 红：`TestResetDuringConsolidationLeavesTheClearedRootEmpty` 与 `TestConsolidationRunsInACopyAndPublishesAfterwards` 均失败（`validate MEMORY.md: stat /var/folders/.../T/forebrain-memory-pass-.../MEMORY.md: no such file or directory`）。证明隔离指针是承重守卫。
  3. 删掉 `publish` 里 `if path == phase2WorkspaceDiffFile { continue }` 两行 → `TestIsolatedWorkspacePublishAppliesOnlyThePassChanges` 变红：`the pass's own diff file was published into the live root: <nil>`。证明 diff 文件的排除是承重守卫。
- **测试片段三问自检**：
  - helper 签名实读：`newTestStore`/`insertMemoryThread`/`testRoots`/`UpsertStage1Output(Stage1Output{...})`/`markerConsolidator`/`recordingConsolidator`/`phase2CooldownSeconds`/`JobKindConsolidate`/`jobStatusDone` 全部是 `pkg/memory` 包内既有符号（作者逐条读过签名）；`appcfg.MemoriesConfig{MaxRawMemoriesForConsolidation: 256, MaxUnusedDays: 30}` 与 `instruction_test.go` 既有用法一致。
  - fake/触发前置真实：`stage2Fixture` 经 `UpsertStage1Output` 插一条非空载荷行（`memStage1Phase2InputSQL` 要求 `memory_mode=ThreadMemoryEnabled` + `TRIM(raw_memory)<>''`）+ 会话行，`SelectStage1ForPhase2` 因此能选到它（用例 2 断言 `markerConsolidator` 被调用 1 次即为证）；`Clear` 后根目录仍在（`ClearRootContents` 会 `MkdirAll`），所以红态里模型的 `os.WriteFile` 真能落到活根（实测写出 `LATE-WRITEBACK-MARKER`）。
  - 默认值不顶掉被测对象：用例 1/5 用通道（`entered`/`resume`）把「重置发生在 consolidator 之内」钉死，不靠 sleep；用例 2 第二趟刻意把 job 的 `finished_at` 拨出 6 小时 cooldown 再跑，确保第二趟**真的**被认领（否则 0 次调用是 cooldown 造成的假绿）；用例 3/4 不断言 `status=error`/`last_error`（`MarkGlobalPhase2Failed` 的既有 SQL 缺陷会让它永远停在 `running`，作者已用探针确认 `updated=false err=near "ownership_token": syntax error`）。
- **未跑项及原因**：`./pkg/memory` 之外的全仓 `./...` 全量（耗时与磁盘纪律；本计划只碰 `pkg/memory`，已跑 `./pkg/run -run Mem`、`./pkg/gateway ./pkg/tui -run Memor`、`./pkg/architecture`）；`TestSQLiteStatementsUnchanged` 的正向绿态（第 0 轮时基线树缺 611 的时刻快照 —— 第 1 轮修订时基线树已再生 298 语句，整包架构门已在 `### 修订记录（第 1 轮评审后）` 实跑绿）；Windows/真实 macOS 图形界面的真机重置交互（本计划全在 `pkg/memory` 内，无 UI 改动，接口只有 Go 层）；真实模型会话（consolidator 全部用 fake；真实 `RunMemoryConsolidation` 只读 `root.MemoryRoot` 做 confine，行为由 `pkg/run` 既有用例与本次 `-run Mem` 覆盖）。

### 修订记录（第 1 轮评审后）

评审结论：**REVISE（1 MAJOR + 3 MINOR）**。四条逐条修法与实测如下（全部在新 `/tmp` 树 `/private/tmp/memory-plans-gen/r619`（+ 红态副本 `r619-red`，`mktree.py --from-tree base/for-619 --go`）上复验，验证完已删；基线树 `base/for-619` 此时已由主控再生 `sqlite_sql_snapshot.json` = 298 语句）。

- **CR619-01（MAJOR，Step 0 期望值写错）**：Step 0 的 `grep -c 'root.MemoryRoot' pkg/memory/pipeline.go` 期望值从 `5` 改成 **`14`**（基线态实测 14，命中 `pipeline.go` 的 130,133,475,494,499,516,528,532,539,568,602,615,621,643），并在注释里写明「落地后收敛到 5，由 Step 4 守」；Step 4 与 Done criteria 的最终态 `root.MemoryRoot` = 5 **不动**（作者在 22 块回放树上复测 = 5）。作者在新基线上把 Step 0 的 19 条 grep 全部重跑，实测依次为 **1, 1, 2, 1, 3, 14, 0, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 2, 4** —— 与改后的期望逐条一致（第 6 条就是本项；其余 18 条与第 0 轮一致）。
- **CR619-02（MINOR，publish「不镜像删除」契约无测试钉住）**：块 11 的 `TestIsolatedWorkspacePublishAppliesOnlyThePassChanges` 补一条**副本建好之后才落到活根**的 note（`extensions/ad_hoc/notes/2026-12-29T00-00-00-late.md`，副本里根本没有它），publish 后断言它**仍在活根、内容与 mtime 都没变**（`publish removed a note the pass never saw` / `publish rewrote a note the pass never saw`）；原有的 `...-pending.md`（副本内有、字节相同）继续钉「相同字节不重写」，`notes/keep.md` 继续钉「没碰过的文件不重写」。同步改了：该测试的 doc comment、Test plan 第 7 条、STOP 7 的「镜像删除」子句（指向这条 `late` note 断言）。**测试函数数不变**：`storage_test.go` 的 `^func Test` 仍是 3（2 既有 + 块 11 那 1 条），`MEM619` 仍 7 条。在回放树上实跑镜像删除 mutation（`publish` 末尾加「把副本里没有的活根文件删掉」的 `filepath.WalkDir`）→ 该用例红：`storage_test.go:182: publish removed a note the pass never saw: stat /private/tmp/.../extensions/ad_hoc/notes/2026-12-29T00-00-00-late.md: no such file or directory`；恢复后 `--- PASS: TestIsolatedWorkspacePublishAppliesOnlyThePassChanges`。
- **CR619-03（MINOR，快照可绿但计划仍 skip SQL 门）**：基线树快照已是 298 语句，全文改成「`TestSQLiteStatementsUnchanged` 必须绿、红就是真漂移」：(1) Status 的 `Planned at` 叙述改为「基线树已含 611 Step 4 再生的 `sqlite_sql_snapshot.json`（298 语句），因此 `TestSQLiteStatementsUnchanged` 必须绿」；(2) `## Commands you will need` 表格那行改成「架构门禁整包（含 SQL 快照门）`go test -tags fts5 ./pkg/architecture -count=1`」，去掉 `-skip`；(3) Test plan 与 Done criteria 的同一条命令同步去 `-skip`，并把「取决于 611 Step 4 是否已再生」改为「若它红就是真漂移 → `STOP 6`」；(4) `STOP 6` 的「611 未再生快照」子句改写为「本计划零 SQL 改动、快照已是 298 语句，它红就是真漂移」，编号与全文 STOP 引用保持闭合（引用仍为 1/2/3/5/6）。`### 起草 dry-run 自验（作者实跑，第 0 轮）` 开头加了一行取代说明（第 0 轮那段「295 snapshotted, 298 found」是当时的记录）。实测：22 块回放树上 `go test -tags fts5 ./pkg/architecture -count=1`（**不带 skip**）→ `ok  github.com/forebrain-harness/forebrain-harness/pkg/architecture 2.817s`。
- **CR619-04（MINOR，行为变化说明）**：`## Maintenance notes` 的「行为变化」条目补一句：`prepareMemoryWorkspace(ctx, root.MemoryRoot)` 换成 `os.MkdirAll` 之后，它在活根上顺带 `removeWorkspaceDiff(root)` 的动作不再发生在每趟开场 —— 升级前某次失败 pass 遗留在活根的 `phase2_workspace_diff.md` 会留到下一次**成功发布**的 pass（`resetMemoryWorkspaceBaseline` 里的 `removeWorkspaceDiff`）才清；该文件被 `memoryWorkspaceDiff` 明确排除（不进 Status/Diff、不进变更集），影响只是活根里多一个不可见文件。不改代码。

修订后的机械复验（全部在 `/tmp` 回放副本上实跑）：

- **块清单**：`replay.py --list-blocks` = **22 块**（1–7 `pipeline_test.go`、8–9 `storage.go`、10–11 `storage_test.go`、12–22 `pipeline.go`），目标 ⊆ 4 个 In scope 文件；`K_red = 7`、`K_total = 22` 未变；块序未动，仅块 11 的 `Replace` 内容加了 `late` note 与两条断言（其它 21 块逐字未改）。
- **红态（干净树 `--upto-block 7`）**：`go test -tags fts5 ./pkg/memory -count=1 -v -run "$MEM619RED"` → **exit 1、`^--- FAIL:` = 6、`^--- PASS:` = 0、`build failed` 0、`no tests to run` 0**；失败者仍是 `TestConsolidateWorkspaceIntegratesOnlyTheWorkspace`、`TestResetDuringConsolidationLeavesTheClearedRootEmpty`、`TestConsolidationRunsInACopyAndPublishesAfterwards`、`TestConsolidationFailurePublishesNothingIntoTheLiveRoot`、`TestConsolidationInvalidArtifactsPublishNothing`、`TestCancelledConsolidationPublishesNothing`。
- **绿态（全量 22 块）**：`MEM619` → exit 0、`^--- PASS:` = **7**、`^--- FAIL:` = 0、`no tests to run` = 0；`go test -tags fts5 ./pkg/memory -count=1` → `ok  .../pkg/memory`（8.9s）；`go test -tags fts5 ./pkg/architecture -count=1`（含 SQL 门）→ `ok  .../pkg/architecture`（2.8s）；`gofmt -l` 四个文件无输出；`go vet -tags fts5 ./pkg/memory` 无输出、退出码 0。
- **mutation 复验（2 条）**：(1) 镜像删除（见 CR619-02）→ 用例 7 红，恢复后绿；(2) 抽回归得旧 mutation 一条：删掉 publish 前那次所有权确认 → `pipeline_test.go:1858: the pass the reset interrupted returned <nil>, want a lost-ownership error`（`TestResetDuringConsolidationLeavesTheClearedRootEmpty` 红），恢复后 `cmp` 逐字节一致、焦点 7 条重新 7 PASS。
- **Done criteria 计数复核（回放树上实跑）**：`root.MemoryRoot` = 5、`validateConsolidationArtifacts(workspace.dir)` = 3、`RunMemoryConsolidation(agentCtx, isolated` = 2、`RunMemoryConsolidation(agentCtx, root` = 0、`newIsolatedMemoryWorkspace(root.MemoryRoot)` = 1、`defer workspace.discard()` = 1、`workspace.publish(ctx)` = 1、`SummaryPath(isolated)` = 1、`memoryWorkspaceDiff(ctx, workspace.dir)` = 1；`storage_test.go` 的 `^func Test` = 3、`late.md` = 1。

（后续冷读评审记录 / 闭环复核由 reviewer/advisor 追加）
- **第 1 轮评审闭环（同一评审员）**：`VERDICT: APPROVE`，**CR619-01..04 全部 CLOSED**。实跑：Step 0 19 条 grep `1,1,2,1,3,14,0,1,1,1,1,1,1,1,1,1,0,2,4` 全中（`root.MemoryRoot` 基线 14、落地 5）；块 11 `late.md` 断言生效（镜像删除 mutation → `storage_test.go:182 publish removed a note the pass never saw` 红，恢复后 7 PASS）；`--upto-block 7` 红 6 FAIL/0 PASS、全量 22 块绿 `MEM619` 7 PASS、`./pkg/memory` ok(10.0s)、`./pkg/architecture` 整包（不带 skip，含 `TestSQLiteStatementsUnchanged`）ok(3.2s)、`gofmt` 空、`go vet` exit 0；删发布前所有权确认 mutation → `pipeline_test.go:1858 the pass the reset interrupted returned <nil>, want a lost-ownership error` 红；Done 计数（`root.MemoryRoot`=5、`RunMemoryConsolidation(agentCtx, isolated`=2、`validateConsolidationArtifacts(workspace.dir)`=3、`memoryWorkspaceDiff(ctx, workspace.dir)`=1 等）全对；仅 4 个 In scope 文件变更；STOP 1–8 闭合、无 `/Users/` 硬编码执行命令。未跑项：`./pkg/run -run Mem`、`./pkg/gateway ./pkg/tui -run Memor`、Step 2 中间态复跑（上一轮已过、块 8–11 未变）、Windows/Linux 真机、真实模型会话。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。7 条焦点 7 PASS、`pkg/memory` `ok 11.106s`、`pkg/architecture` `ok 2.967s`（整包，含 `TestSQLiteStatementsUnchanged`）、`pkg/run -run Mem` `ok 2.519s`、`pkg/gateway` / `pkg/tui -run Memor` ok；生产守卫锚点全中（`newIsolatedMemoryWorkspace(root.MemoryRoot)` 1、`defer workspace.discard()` 1、`workspace.publish(ctx)` 1、`RunMemoryConsolidation(agentCtx, isolated` 2、`…(agentCtx, root` 0、`SummaryPath(isolated)` 1、`validateConsolidationArtifacts(workspace.dir)` 3、`memoryWorkspaceDiff(ctx, workspace.dir)` 1、`root.MemoryRoot` 5、`dbx.SQL{` 两文件均 0）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-619-reset-phase2-isolation`，提交 `8f0cdfd4`（`fix(memory): consolidate in an isolated workspace and publish only while the pass owns its job`）。
- **收口**：ff-only 落 dev `8f0cdfd4`（未 push）；worktree/分支已删。
- **已上报未修（另立 634）**：`pkg/memory/jobs.go` 的 `MarkGlobalPhase2Failed` SQL 缺 ` AND `，按计划 STOP 3 保留原样。
- **快照**：计划正文的「298 语句」在派发时按当前 303 条重新界定为「只看 `TestSQLiteStatementsUnchanged` 绿、不自行再生」。
