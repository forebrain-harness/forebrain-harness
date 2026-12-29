# Plan 626: 删除 api.ts 零调用记忆封装并清理过期记忆注释（F48 剩余部分）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读直接 APPROVE；4 条新增 MINOR 文档级清理已补)

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. 不改 `plans/README.md`，不改本计划文件（状态由 reviewer 维护）。本计划覆盖发现编号 **F48 的剩余部分**（F48 的 backend 侧部分由计划 609 的 Step 6 负责（尚未合入本基线），本计划不再碰 `pkg/memory/**`）。
>
> **Drift check (run first)**:
> `git status --porcelain -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/tool/session_tools_test.go pkg/run/memory_llm.go`
> 在从 `7d193fea` 切出的干净 worktree 里应为**空输出**（本计划的 `In scope` 四文件均不含主树那批未提交的「Recall 未引用 Excerpt」修复——那批只涉及 `pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts` 及各自测试，与本清单零交集）。对照 `Current state` 逐段核对四处注释摘录与 `api.ts` 两段要删的封装（允许行号移动，也允许**前置计划 610** 在 `resetMemories` 方法体内带来的换行；**不允许**摘录内容变化）。`Depends on` 的 610 已在本计划的基线树里回放，属于**预期状态**：`resetMemories(body?: ...)` 已是带判别联合的可选参数版本。本计划要改的摘录与 `Current state` 内容不符 → `STOP 1`。

## Status

- **Priority**: P3
- **Effort**: S
- **Risk**: LOW（只删三个零调用的前端封装与改四处 Go 注释文字；不改任何行为、不改 SQL、不改状态库、不改模型可见工具描述与错误文案）
- **Depends on**: `plans/610-memories-reset-and-file-write-api.md`（610 也改 `frontend/src/lib/api.ts` 的 `resetMemories` 与 `frontend/src/lib/api.test.ts`；610 已合入本计划的基线树）
- **Category**: tech-debt
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 610 前置补丁）

## Owner decisions

本批已定死的契约选择（逐字执行，不给执行器留二选一）：

1. **本计划是纯死代码删除 + 注释清理，无行为变更，因此没有「先红」的行为回归测试步**。理由：① 删掉的三个函数全仓零调用（`Root cause and evidence` 有 grep 计数），删除后不存在可观测的运行时差异——今天没有任何代码路径能执行到它们，写一个「导入/引用失败」的红态只会在改写文件前必然编译不过，证明不了任何缺陷；② 四处修改全是 Go 行注释（`// ...`），编译器与测试都不读注释内容，任何为「注释是否写对」写测试的做法只会把注释文本钉成 golden，禁止。改用的**机械可达性门**：删前 grep 证明零调用计数、删后 grep 证明符号计数 = 0、`api.ts` 经 `vue-tsc` 类型检查、`gofmt -l` 空、`go vet` 绿、受影响的既有测试全绿（`pkg/tool`、`pkg/run` 的记忆相关用例、`frontend/src/lib/api.test.ts`）。
2. **删除范围逐字定死**：只删 `frontend/src/lib/api.ts` 里的 `memorySettings()`、`updateMemorySettings(body)`、`memoryFilesList(query)` 三个封装及其间的空行；**保留**相邻现役封装 `resetMemories`、`memoryFilesPage`、`memoryFileRead`、`memoryFileWrite`、`memoryFilesDelete` 与类型导出 `MemorySettings`、`MemoryFilesResponse` 不动。
3. **`MemorySettings` 接口**：删除两个 `memorySettings` 封装后它在仓库里再无引用，但它是 `export interface`（公共类型导出），本计划**刻意保留不删**（`In scope` 只覆盖删死封装与清注释这一契约；删公共类型导出会牵动别的消费面且无必要）。留给后续清理计划，已写进 `Maintenance notes`。
4. **四处过期注释的新文本逐字定死**（英文、跟随文件周边既有风格；每处替换文本就是 `Steps` 里 Replace 围栏中的原文，执行器不得改写）：
   - `pkg/tool/session_tools.go` 的 `memoriesAddAdHocNoteDescription` 上方 3 行注释 → 读回规则的理由改成「返回的存储路径正是后续 `memories_read` 回报的路径」（不再声称「按裸文件名读回会失败」，因为 `adHocNoteFallbackPaths` + `retryMemoryPath` 已经让裸文件名读回成功）。
   - `pkg/tool/session_tools.go` 的 `memoryBackend` 里 BM25 索引注释 → 改成「检索是索引的职责；无索引时返回 `memory search index unavailable`，不再回退到子串匹配；列出与读取不需要索引」。
   - `pkg/run/memory_llm.go` 的 `buildMemoryPipeline` 注释 → 去掉已不存在的 `rate-limit guard`（`memoryRateLimitGuard` 与 `PipelineDeps.RateLimitGuard` 已于批量提交 `2a3f4b2f` 移除，全仓 0 处）。
   - `pkg/run/memory_llm.go` 的 `LaunchMemoryStartup` 注释 → 去掉不存在的「a pipeline pass is already running 时 no-op」（`LaunchMemoryStartup`/`LaunchAsync`/`Run` 都没有 in-flight 守卫），改说清真实机制：重叠启动各自起一次 pass，靠 store 的 claim（stage-1 job、一次一个 phase-2 scope）避免重复做同一份工作。
5. **模型可见工具描述（非注释）不改，只上报**：`pkg/tool/session_tools.go` 里 `memoryMeta` 表的 `"memories_search": {"Use when searching memories for a substring", ...}` 仍是旧「子串」描述（现行查询是整词 + bm25 召回，见同文件 `memories_search` 的 `llm.NewTool` 描述）。它是 `registerToolMeta` 写进 `event.ToolMeta.Description` 的机器可消费文案（不是 Go 注释），改动属于「模型可见/产品文案逐字定稿 + 可能带 golden 断言」的另一类工作，**本计划不动它**，由主控决定归属（作者已在交付报告里点名）。
6. **`pkg/tool/session_tools_test.go` 预期不改**（在 In scope 里但零改动）：该文件不引用被删的 Go 文本、不断言这四处注释文字（实读确认：文件尾的 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens` 只断言 `memories_read` 的 token 上限与 `truncated`，与注释文字无关）。仍以一条只读回归命令覆盖它（`TestMemoriesReadCapsOneCallAtToolReadMaxTokens` + 另外四处 `pkg/tool` 记忆用例，见 `Commands you will need`）。若执行器发现该文件真的需要改 → `STOP 3`。

## Why this matters

- **死封装误导维护**：`frontend/src/lib/api.ts` 里 `memorySettings()` / `updateMemorySettings()` / `memoryFilesList()` 三个封装全仓零调用（3 处命中都在它们自己的定义行），并在 `MemorySwitchesTab.vue` 已经改走通用 settings 表单（`useSettingsForm.ts:148` / `SettingsTabForm.vue:148` 都走 `forebrainApi.saveSettings(...)`，字段路径 `features.memories`）、记忆文件表已经改走 `memoryFilesPage(query)` 的今天仍然存在。后来者读 `api.ts` 会以为「读/改记忆开关」和「拉记忆文件列表」有两条功能等价的路，随手调死的那条就会打到早已没人维护的 `/memories/settings`、`/memories/files?...` 手拼查询参数路径（后者还绕开了 `listParams` 的 snake_case 归一）。
- **过期注释把错的结论教给读者**：`session_tools.go` 的 `memoryBackend` 注释告诉读者「没有 BM25 索引时工具仍按精确子串、按路径顺序检索」——实现早已把检索完全交给索引，无索引时 `Backend.search` 直接回 `memory search index unavailable`（同一处过期说法在 `pkg/memory/backend.go` 的 `WithSearchIndex` 注释上由计划 609 的 Step 6 负责修掉（尚未合入本基线），本计划收掉 `pkg/tool` 这半边）；`memoriesAddAdHocNoteDescription` 上方注释还在解释「按裸文件名读回会失败」，而 `adHocNoteFallbackPaths`/`retryMemoryPath` 让裸文件名读回已经成功；`memory_llm.go` 的 `buildMemoryPipeline` 注释还在说本层从 provider 推导 `rate-limit guard`（该守卫 `2a3f4b2f` 已整段删除，`PipelineDeps` 里也没有这个字段），`LaunchMemoryStartup` 注释还在说「已有 pass 在跑时 no-op」（代码里没有任何 in-flight 守卫）。这些注释是把维护者引向错误并发/检索模型的来源。

## Root cause and evidence

全部在基线树（`/private/tmp/memory-plans-gen/base/for-626`，= `7d193fea` + 已回放的 610）实读实跑；行号作参考，锚点是符号与逐字摘录。

### 1. 三个死封装（W13 / F48 剩余部分）

1. 定义在 `frontend/src/lib/api.ts` 的 `forebrainApi` 对象里：`memorySettings()`（`:4143-4145`，`GET /memories/settings`）、`updateMemorySettings(body)`（`:4147-4149`，`POST /memories/settings`）、`memoryFilesList(query)`（`:4173-4191`，手拼 `URLSearchParams` 调 `GET /memories/files?...`）。
2. 全仓 grep（排除 `dist/`、`node_modules/`）命中 **3 行，全部是它们自己的定义行**：
   ```bash
   grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' \
     frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue'
   ```
   基线输出恰为：
   ```
   frontend/src/lib/api.ts:4143:  memorySettings() {
   frontend/src/lib/api.ts:4147:  updateMemorySettings(body: { featureEnabled?: boolean; threadId?: string }) {
   frontend/src/lib/api.ts:4173:  memoryFilesList(query: {
   ```
   `frontend/src/lib/api.test.ts`（含 610 新增的 `describe('memory reset requests')` 3 条）、`editors/vscode/webview/src/**`、`npm/**`、`pkg/**` 一处都没有；仓库里其余出现都在 `plans/*.md` 的历史记述里（`plans/071-web-list-foundation.md`、`plans/191-web-config-ui.md`、`plans/585-tui-memory-recall-surface.md`、`plans/587-tui-memories-management-panel.md`），不是可执行调用方。
3. 现役双轨已在别处：记忆开关走 `SettingsView.vue` 的 schema 表单（`MemorySwitchesTab.vue` 只渲染表单 + 调 `forebrainApi.resetMemories()`，见该文件 `:50-60` 与 `MemorySwitchesTab.test.ts:34,95,100`）；记忆文件列表走 `forebrainApi.memoryFilesPage(query)`（`frontend/src/views/MemoriesView.vue:120`、`frontend/src/components/project/ProjectMemory.vue:131`、`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue:255`，各自测试都 spy 在 `memoryFilesPage` 上）。死封装与现役路径并存 = 双轨。
4. 三个函数被删后，`postJson`（仍被 `resetMemories`/`memoryFilesDelete` 使用）、`MemoryFilesResponse`（仍被 `memoryFilesPage`/`memoryFileRead`/`memoryFileWrite` 使用）与 `MemorySettings`（保留，见 `Owner decisions` #3）都不产生未使用告警；`pnpm exec vue-tsc --noEmit --incremental false` 是这半边的判据。

### 2. `pkg/tool/session_tools.go` 的 `memoryBackend` 索引注释（子串回退，已与实现矛盾）

- 注释原文（`:1534-1537`）：
  ```go
  	// The BM25 index lives in the state database, which the session store owns
  	// the handle to. Without it the tools still search, by exact substring in
  	// path order; with it a query also recalls memories that merely share a
  	// term with it, and results come back most relevant first.
  ```
- 现行实现证据：`pkg/memory/backend.go:473-480` 的 `search`：
  ```go
  	// Recall is the index's job now that nothing matches by substring, so a
  	// backend without one cannot answer at all. Saying so is the only honest
  	// reply: returning no matches would read as "your memory holds nothing
  	// about this", which is a different and much more damaging claim.
  	if b.index == nil {
  		return SearchResponse{}, fmt.Errorf("memory search index unavailable")
  	}
  ```
  且 `pkg/memory/ftsindex.go:12-28` 的包头注释写明「Exact substring matching … 是旧的精确但不容错的那半边，现在整行由 FTS5 整词索引承担」；`pkg/memory/backend.go` 里 `b.index` 只出现在 `WithSearchIndex`（`:57`）、`route` 的 `target.index = b.index`（`:219`）、`search`（`:478,:577,:583`）与 `indexSignals`（`:1029-1034`）——`List`（`:292-313`）与 `Read`（`:385-400`）完全不碰索引，所以「列出与读取不需要索引」是当前事实。同一处过期说法在 `pkg/memory/backend.go:52-55` 由计划 609 的 Step 6 负责修掉（尚未合入本基线），本计划收掉 `pkg/tool` 这半边（`pkg/memory/**` 不在本计划 In scope）。

### 3. `pkg/tool/session_tools.go` 的 `memoriesAddAdHocNoteDescription` 上方注释（裸文件名读回会失败，已与实现矛盾）

- 注释原文（`:309-311`）：
  ```go
  // memoriesAddAdHocNoteDescription carries where a note lands: the tool
  // returns that path, and reading the note back by the bare filename it was
  // written with fails, so the read-back rule lives here with the tool.
  ```
- 现行实现证据：`adHocNoteFallbackPaths`（`:1408-1421`）把裸文件名映射成 `extensions/ad_hoc/notes/<name>` 与 `global/extensions/ad_hoc/notes/<name>` 两个候选，`retryMemoryPath`（`:1347-1374`）只在 `errors.Is(err, memory.ErrNotFound)` 时重试并返回命中的存储路径（`list`/`read`/`search` 三个工具都经 `retryMemoryPath`）。既有测试 `pkg/tool/request_permissions_test.go:1146-1192` 的 `TestAdHocNoteIsReadableAfterWrite` 逐字断言：`for _, path := range []string{added.Path, filename}` 两次 `memories_read` 都必须成功，且每次 `response.Path` 必须等于 `added.Path`（不等即 `t.Fatalf`）——即「按裸文件名读回成功，且回报的是存储路径」。
- 注意该常量**值**（模型可见描述 `constants`）不动：`request_permissions_test.go:1064-1070` 的 `TestAdHocNoteDescriptionSaysToReadBackByReturnedPath` 钉住它含 `extensions/ad_hoc/notes/`、`pass the returned path`、`verbatim to memories_read`；本计划只改它上方的 Go 注释。

### 4. `pkg/run/memory_llm.go` 的 `buildMemoryPipeline` 注释（rate-limit guard 已不存在）

- 注释原文（`:23-29`）：「`… and how to derive the rollout limit and rate-limit guard from the provider that model resolves to.`」
- 现行实现证据：`git show 2a3f4b2f -- pkg/run/memory_llm.go` 整段删除了 `memoryRateLimitGuard(...)`（连带 `net/http`、`io`、`pkg/llm/openai` 三个 import）与 `PipelineDeps` 的 `RateLimitGuard` 字段传入；本计划实跑 `grep -rn 'RateLimitGuard\|MinRateLimitRemainingPercent' pkg/ --include='*.go' | grep -v _test` → **0 行**；`pkg/memory/pipeline.go:749-762` 的 `PipelineDeps` 只有 `Store/Transcripts/Cfg/WorkspaceRoot/ProjectKey/ExtractLLM/ConsolidateRunner/Stage1RolloutTokenLimit` 七个字段，`buildMemoryPipeline`（`memory_llm.go:30-52`）也只传这七项。本层剩下的与 provider 有关的推导只有 `Stage1RolloutTokenLimit`（`memory_llm.go:233-259`）。

### 5. `pkg/run/memory_llm.go` 的 `LaunchMemoryStartup` 注释（「已有 pass 在跑则 no-op」没有对应实现）

- 注释原文（`:317-319`）：「`… It is a no-op when the memory feature is disabled, a pipeline cannot be built, or a pipeline pass is already running.`」
- 现行实现证据：`LaunchMemoryStartup`（`memory_llm.go:320-332`）只做两个前置判断（`memory.Enabled(r.Config())`、`p := r.memPipeline.Get(...) == nil`）然后调 `p.LaunchAsync(...)`；`Pipeline.LaunchAsync`（`pkg/memory/pipeline.go:59-73`）无条件 `go func(){ p.Run(...) }()`；`Pipeline` 结构（`pipeline.go:31-43`）没有任何 mutex/信号量/in-flight 标志，`PipelineHolder`（`pipeline.go:800-847`）缓存的只是 pipeline 实例而不是一次运行；`Run`（`pipeline.go:75-99`）每次都跑 `prepareScopes`（建目录 + 种子指令）、`PruneStage1Outputs`、`ListStage1Versions`+`pruneRolloutEvidence`，然后才靠 `ClaimStage1JobsForStartup`（`:92-93`）与每个 scope 的 `TryClaimGlobalPhase2`（`runStage2`，`:463-466`）在数据库层面认领工作。所以「一次重叠启动是一次 no-op」不成立：它确实会起第二个 pass，只是重复的 LLM 工作被 store 的 claim 挡住。

### 6. 明确排除、未改的相邻项（只上报，不改）

- `pkg/tool/session_tools.go:103` 的 `"memories_search": {"Use when searching memories for a substring", ...}`（`event.ToolMeta.Description`，非注释，见 `Owner decisions` #5）。
- `pkg/tool/session_tools.go:105-107` 的引用工具注释（`it never prompts and never serializes behind other reads`）与 `:95-96` 的「The three readers are pure reads over the memories store」：检索现在会刷新状态库里的 FTS 索引行（`pkg/memory/ftsindex.go:59-71` 的 INSERT、`:44-51` 的 DELETE，经 `Backend.indexSignals` `:1029-1034`），但「memories store」（磁盘记忆文件）本身仍只读，且这两处都不在本计划契约内（改元数据语义要动 `RegisterToolMeta` 的 flags，属行为变更）——保留原样，交主控判断。
- `pkg/run/memory_llm.go:233-236` 的 `memoryStage1RolloutTokenLimit` 注释里「a window-fraction budget (95% × 70%) is no longer allowed to size … call」与同函数 `:254` 仍在算 `window * 95 / 100 * 70 / 100` 再 `min(Stage1RolloutAbsoluteCap, limit)` 之间的措辞张力：与本计划的「检索/子串/并发」主题无关，不顺手重写，上报。

## Current state

目标文件角色一句：`frontend/src/lib/api.ts` 是 Web 端唯一 HTTP 封装（`forebrainApi` 对象，含现役记忆封装与三个待删死封装）；`pkg/tool/session_tools.go` 是专用记忆工具（`memories_add_ad_hoc_note` / `memories_list` / `memories_read` / `memories_search` / 引用工具）的注册与实现；`pkg/tool/session_tools_test.go` 是它的计划模式/session 工具测试文件（尾部唯一记忆用例是 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens`）；`pkg/run/memory_llm.go` 是记忆管线的 LLM 侧装配（后台 pass 客户端、前台静默等待、注入指令的冻结与引用记帐）。

以下摘录均在基线树 `/private/tmp/memory-plans-gen/base/for-626` 逐字实读：

- `frontend/src/lib/api.ts:4135-4151`（待删的两个封装及其上下文；`updateMemorySettings` 后紧跟现役 `resetMemories`）：
  ```ts
      return {
        records: Array.isArray(res.data?.records) ? res.data.records : [],
        status: Array.isArray(res.data?.status) ? res.data.status : [],
        providerBaseUrls,
      }
    },

    memorySettings() {
      return api.get<{ settings: MemorySettings }>('/memories/settings').then((res) => res.data.settings)
    },

    updateMemorySettings(body: { featureEnabled?: boolean; threadId?: string }) {
      return postJson<{ settings: MemorySettings }, typeof body>('/memories/settings', body).then((res) => res.settings)
    },

    resetMemories(
  ```
- `frontend/src/lib/api.ts:4167-4196`（`resetMemories` 的尾部 + 待删的 `memoryFilesList` + 现役 `memoryFilesPage` 的文档注释；`resetMemories` 的 body 是 610 落地后的判别联合版本）：
  ```ts
      return postJson<{ ok: boolean; scope?: string }, { scope: string; project_id?: string; session_id?: string }>(
        '/memories/reset',
        payload,
      )
    },

    memoryFilesList(query: {
      scope: 'global' | 'project'
      projectId?: string
      page?: number
      pageSize?: number
      sort?: 'created' | 'updated'
      order?: 'asc' | 'desc'
      q?: string
    }) {
      const params = new URLSearchParams()
      params.set('scope', query.scope)
      if (query.projectId) params.set('project_id', query.projectId)
      if (query.page) params.set('page', String(query.page))
      if (query.pageSize) params.set('page_size', String(query.pageSize))
      if (query.sort) params.set('sort', query.sort)
      if (query.order) params.set('order', query.order)
      if (query.q) params.set('q', query.q)
      return api.get<MemoryFilesResponse>(`/memories/files?${params.toString()}`).then((res) => res.data)
    },

    /** One page of the memory file table, in the shape every table's list takes
     * (plan 071/073): the search, the time column ordered by and the page are the
     * server's. `scope` — and `projectId` for a project scope — ride the query. */
    memoryFilesPage(query: ListQuery) {
  ```
- `frontend/src/lib/api.ts:460-464`（保留不动的类型导出）：
  ```ts
  // One switch covers reading stored memories, generating new ones, and the
  // memories_* tools (plan 205 §3.1).
  export interface MemorySettings {
    enabled: boolean
  }
  ```
- `pkg/tool/session_tools.go:309-312`（待改注释 + 保留不动的常量）：
  ```go
  // memoriesAddAdHocNoteDescription carries where a note lands: the tool
  // returns that path, and reading the note back by the bare filename it was
  // written with fails, so the read-back rule lives here with the tool.
  const memoriesAddAdHocNoteDescription = "Save one append-only memory note when the user asks to remember, forget or update something, or states a standing rule about how to work that outlives the current task. Decisions about what to build (product behavior, UI, prototype or plan content) are not memory; they belong to the artifact that records them. It is stored under " + memory.AdHocNotesDir + "/ in the chosen scope; pass the returned path verbatim to memories_read."
  ```
- `pkg/tool/session_tools.go:1534-1541`（待改注释与其函数体）：
  ```go
  	// The BM25 index lives in the state database, which the session store owns
  	// the handle to. Without it the tools still search, by exact substring in
  	// path order; with it a query also recalls memories that merely share a
  	// term with it, and results come back most relevant first.
  	if runtime.Sess != nil {
  		backend = backend.WithSearchIndex(runtime.Sess.DB())
  	}
  	return backend, nil
  }
  ```
- `pkg/tool/session_tools.go:95-108`（`memoryMeta` 表，**不动**，仅作 `Owner decisions` #5 的定位锚点）：
  ```go
  		// The three readers are pure reads over the memories store: without
  		// metadata the scheduler cannot see that and serializes every call.
  		memoryMeta := map[string]struct {
  			desc  string
  			flags event.ToolMeta
  		}{
  			"memories_list":            {"Use when listing what memory files exist", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
  			"memories_read":            {"Use when reading a specific memory file", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
  			"memories_search":          {"Use when searching memories for a substring", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
  ```
- `pkg/tool/session_tools_test.go:1931-1943`（文件尾既有记忆用例的锚点；本计划对它的期望是零改动）：
  ```go
  // TestMemoriesReadCapsOneCallAtToolReadMaxTokens pins plan 601's hard cap: one
  // memories_read call returns at most ToolReadMaxTokens tokens, so a whole
  // MEMORY.md comes back middle-cut with truncated=true, while a line range the
  // model asked for comes back whole — and still reports the rest of the file as
  // truncated.
  func TestMemoriesReadCapsOneCallAtToolReadMaxTokens(t *testing.T) {
  	home := t.TempDir()
  	root := testMemoryScopeRoot(t, home)
  ```
- `pkg/run/memory_llm.go:23-30`（待改注释 + 函数首行）：
  ```go
  // buildMemoryPipeline assembles this Runner's background memory pipeline.
  //
  // The assembly itself lives in pkg/memory (memory.NewPipeline); what stays here
  // is only what this layer knows: how to construct an LLM client for a model,
  // and how to derive the rollout limit and rate-limit guard from the provider
  // that model resolves to. pkg/memory cannot do that itself without importing
  // pkg/run, which would be a cycle.
  func (r *Runner) buildMemoryPipeline() *memory.Pipeline {
  ```
- `pkg/run/memory_llm.go:317-320`（待改注释 + 函数首行）：
  ```go
  // LaunchMemoryStartup starts the background memory pipeline for the given
  // session asynchronously. It is a no-op when the memory feature is disabled,
  // a pipeline cannot be built, or a pipeline pass is already running.
  func (r *Runner) LaunchMemoryStartup(sessionID string) {
  ```

测试片段会用到的真实 helper（只读回归用，均已实读）：

- `pkg/tool/request_permissions_test.go:1120` `func memoryToolHandlers(t *testing.T, home string) map[string]func(context.Context, string) (any, error)` —— 起一组专用记忆工具并按工具名返回 handler；`:1090` `func testMemoryScopeRoot(t *testing.T, home string) memory.Root` 建该测试的记忆根。既有记忆用例：`TestAdHocNoteIsReadableAfterWrite`（`:1146`）、`TestAdHocNoteFallbackOnlyRetriesMissingPaths`（`:1195`）、`TestMemoriesAddAdHocNoteStampsServerSideTimestamp`（`:1219`）、`TestAdHocNoteDescriptionSaysToReadBackByReturnedPath`（`:1064`）、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（`session_tools_test.go:1936`）。
- `pkg/run/memory_llm_test.go`：`TestMemoryInstructionStaysByteStableWithinASession`（`:144`）、`TestMaybeLaunchMemoryStartupGating`（`:332`）、`TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap`（`:489`）、`TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet`（`:528`）、`TestConsolidateMemoryWorkspaceMirrorsTheNowContract`（`:581`）等 16 个顶层用例，用 `foregroundFlight`、`instructionCaptureLLM` 等本文件 helper。
- `frontend/src/lib/api.test.ts`：文件尾是 610 新增的 `describe('memory reset requests', ...)`（3 条用例，`axios.defaults.adapter` 记录线缆请求）；当前 `grep -c '^describe('` = **13**、`grep -c '^  it('` = **44**（本计划不改它，只作回归门）。

项目约定：Go 用 gofmt（tab 缩进；注释行属 gofmt 管理范围，改完必须 `gofmt -l` 空）；提交用 Conventional Commits（如 `chore(memory): drop dead api wrappers and stale memory comments`）+ `git commit -s` + `Executed-by:` footer；前端注释风格是英文、句末无句号分句连贯；全仓文案禁止使用中点分隔符；三平台（Windows/macOS/Linux）语义一致（本计划只改注释与删死代码，无平台差异面）。

## Commands you will need

设 `WT` 为派发方给你的 worktree 根（如 `.worktrees/plan-626`），`MAIN_CHECKOUT` 为主检出路径（派发方告知；命令里不要写死 `/Users/...`）。

```bash
# worktree 准备（只在缺件时做一次）：Go 侧 go:embed 要 pkg/gateway/dist，third_party 是软链，前端 node_modules 是 gitignored
cd "$WT"
cp -R "$MAIN_CHECKOUT/pkg/gateway/dist/." pkg/gateway/dist/
for n in libtokenizers pdfium; do [ -e "third_party/$n" ] || ln -sfn "$MAIN_CHECKOUT/third_party/$n" "third_party/$n"; done
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
```

```bash
# Go 测试的公共环境前缀（每开一个新 shell 先跑这三行；下面表格与代码块都依赖它们）
export TREE="$WT"
export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
```

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `cd "$WT" && gofmt -l pkg/tool/session_tools.go pkg/run/memory_llm.go` | 无输出（exit 0） |
| vet | `cd "$WT" && go_env go vet -tags fts5 ./pkg/tool ./pkg/run` | exit 0，无输出（约 30–90s） |
| `pkg/tool` 记忆/记忆工具回归（5 个用例） | 下方代码块 A | exit 0；`grep -c '^--- PASS:'` 恰等于 **5**，`grep -c '^--- FAIL:'` = 0，`! grep -q 'no tests to run'` |
| `pkg/run` 记忆侧回归（16 个顶层用例） | 下方代码块 B | exit 0；`grep -c '^--- PASS:'` 恰等于 **16**，`grep -c '^--- FAIL:'` = 0，`! grep -q 'no tests to run'` |
| `pkg/tool` 整包回归 | `cd "$WT" && go_env go test -tags fts5 ./pkg/tool -count=1` | `ok`（本机实跑约 2–4 分钟；若超 3 分钟，改在后台并分两次读日志） |
| 前端类型检查 | `cd "$WT/frontend" && pnpm exec vue-tsc --noEmit --incremental false` | exit 0，输出里 `grep -c 'error TS'` = **0**（必须带 `--incremental false`：`frontend/tsconfig*.tsbuildinfo` 是 git 跟踪文件） |
| `api.ts` 单测 | `cd "$WT/frontend" && NO_COLOR=1 pnpm exec vitest run src/lib/api.test.ts` | `Test Files 1 passed (1)`、`Tests 44 passed (44)`（既有 44 条，本计划一条不增不减），exit 0 |
| 死符号消失（删后门） | 下方代码块 C | `0`（0 行命中，exit 0） |

```bash
# A：pkg/tool 记忆相关回归（5 个用例：session_tools_test 1 + request_permissions_test 4）
cd "$TREE" && go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$|^TestAdHocNoteIsReadableAfterWrite$|^TestAdHocNoteFallbackOnlyRetriesMissingPaths$|^TestAdHocNoteDescriptionSaysToReadBackByReturnedPath$|^TestMemoriesAddAdHocNoteStampsServerSideTimestamp$' \
  > /tmp/plan626-tool.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan626-tool.log; grep -c '^--- FAIL:' /tmp/plan626-tool.log; ! grep -q 'no tests to run' /tmp/plan626-tool.log

# B：pkg/run 记忆侧回归（16 个顶层用例；若整包出现与记忆无关的既有失败，不要修、按 STOP 6 上报即可，故只按名字锚定记忆用例）
cd "$TREE" && go_env go test -tags fts5 ./pkg/run -count=1 -v \
  -run '^TestCitationToolResultsMergeOntoAssistantMessage$|^TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds$|^TestMemoryInstructionInjectsCaptureRulesWithoutStoredMemory$|^TestMemoryInstructionStaysByteStableWithinASession$|^TestMemoryInstructionStaysByteStableWhenTheFreezeIsRefused$|^TestMemoryInstructionSkipsCaptureOffTheMainThread$|^TestMemoryInstructionFollowsSettings$|^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$|^TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap$|^TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet$|^TestBackgroundMemoryRequestGivesUpWaitingEventually$|^TestConsolidateMemoryWorkspaceMirrorsTheNowContract$|^TestInstructionManifestFreezesWithTheInstruction$|^TestInstructionManifestRefusedFreezeWritesNothing$|^TestInstructionManifestFreezesDedupedPendingBlock$' \
  > /tmp/plan626-run.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan626-run.log; grep -c '^--- FAIL:' /tmp/plan626-run.log; ! grep -q 'no tests to run' /tmp/plan626-run.log

# C：三个死封装在全仓可执行代码里 0 命中（删后门）
cd "$TREE" && grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue' | wc -l
```

说明：`-run` 正则只在上面 fenced code block 里出现（不放表格，避免 GFM 表格把 `|` 咬成转义）；判据必须包含 `--- PASS:` 计数与 `! grep -q 'no tests to run'`，不要只看 `ok`。作者已在隔离树 `/private/tmp/626-verify` 实跑过这两条命令并核对计数（见 `评审记录`）。

## Scope

**In scope**（只许修改这四个文件，硬边界）：

- `frontend/src/lib/api.ts`
- `pkg/tool/session_tools.go`
- `pkg/tool/session_tools_test.go`（**预期不改**：本计划实读确认它不断言这四处注释文字、也不引用被删的前端封装；只由 `Commands` 代码块 A 的那条只读回归命令覆盖。改它必须先在报告里说明理由，见 `STOP 3`）
- `pkg/run/memory_llm.go`

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（状态由 reviewer 维护）。
- `frontend/src/lib/api.test.ts`、`frontend/src/lib/api.ts` 的 `MemorySettings` 接口、`MemoryFilesResponse` 接口、现役 `memorySettings` 之外的所有记忆封装（`resetMemories`、`memoryFilesPage`、`memoryFileRead`、`memoryFileWrite`、`memoryFilesDelete`）。
- `frontend/src/components/**`、`frontend/src/views/**`、`frontend/src/locales/**`（**计划 628** 会改 `MemoriesView`/locales 与 `MemorySwitchesTab.vue`，与本计划零交集）、`editors/vscode/webview/**`。
- `pkg/tool/session_tools.go` 的 `memoryMeta` 表描述字符串（`Owner decisions` #5）与 `memoriesAddAdHocNoteDescription` 常量的**值**、任何工具描述/错误文案/Telemetry tag。
- `pkg/memory/**`（`backend.go` 的 `WithSearchIndex` 注释由计划 609 的 Step 6 负责（尚未合入本基线）；`backend.go:608` 的 `a bare filename does not resolve from the root` 在 Backend 层仍成立，一律不碰）、`pkg/memory/*_test.go`、`pkg/run/memory_llm_test.go`、`pkg/run/runner.go`、`pkg/tool/request_permissions_test.go`。
- 任何状态库 schema / SQL / `pkg/architecture/testdata/sqlite_sql_snapshot.json`（本计划不涉及 SQL 字面量）。

## Git workflow

在派发方提供的 worktree（形如 `.worktrees/plan-626`）内工作，**不要自己创建 worktree**。按逻辑单元提交（Conventional Commits，例如 `chore(memory): drop dead api wrappers and fix stale memory comments`），提交用 `git commit -s`（DCO）并带 footer `Executed-by: <你的 UI footer 模型显示名>@<effort>`（必须能过 `scripts/check-commit-message.sh`）。**永不 push、永不 merge 到用户分支**。本计划不涉及 SQL 字面量，**不需要**再生 `pkg/architecture/testdata/sqlite_sql_snapshot.json`。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
cd "$WT"
git status --porcelain -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/tool/session_tools_test.go pkg/run/memory_llm.go
grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue'
grep -cF 'memorySettings(' frontend/src/lib/api.ts
grep -cF 'updateMemorySettings(' frontend/src/lib/api.ts
grep -cF 'memoryFilesList(' frontend/src/lib/api.ts
grep -cF 'export interface MemorySettings' frontend/src/lib/api.ts
grep -cF 'memoryFilesPage(query: ListQuery)' frontend/src/lib/api.ts
grep -n 'resetMemories(' frontend/src/lib/api.ts
grep -cF 'still search, by exact substring' pkg/tool/session_tools.go
grep -cF 'reading the note back by the bare filename' pkg/tool/session_tools.go
grep -cF 'memory search index unavailable' pkg/tool/session_tools.go || true   # 期望 0；grep -c 零命中时退出码为 1，只看输出数字
grep -n 'Use when searching memories for a substring' pkg/tool/session_tools.go
grep -cF 'rate-limit guard' pkg/run/memory_llm.go
grep -cF 'a pipeline pass is already running' pkg/run/memory_llm.go
grep -c '^func Test' pkg/tool/session_tools_test.go
grep -c '^describe(' frontend/src/lib/api.test.ts
grep -c '^  it(' frontend/src/lib/api.test.ts
```

在基线树（`7d193fea` + 610，作者实跑核对）上的期望：

- 第一条：**空输出**（允许行号移动；若这三个文件里有别人的预存改动且摘录仍与 `Current state` 一致，照常继续，只上报不改别人的改动）。
- 第二条 `grep -rnE ...`：**恰 3 行**，全部在 `frontend/src/lib/api.ts`（`:4143` `memorySettings() {`、`:4147` `updateMemorySettings(body: …) {`、`:4173` `memoryFilesList(query: {`）。
- 三条 `grep -cF`（`memorySettings(` / `updateMemorySettings(` / `memoryFilesList(`）：各 **1**。
- `export interface MemorySettings`：**1**；`memoryFilesPage(query: ListQuery)`：**1**。
- `grep -n 'resetMemories('`：**1 行**（`api.ts:4151`，参数已是 610 后的可选判别联合；若仍是 610 之前的 `resetMemories(body?: { … })` 单行版本 → 前置计划未合入，`STOP 2`）。
- `still search, by exact substring`：**1**；`reading the note back by the bare filename`：**1**；`memory search index unavailable`（`pkg/tool/session_tools.go`）：**0**（`grep -c` 输出 0 时退出码为 1，属预期，判据只看输出数字）；`Use when searching memories for a substring`：**1 行**（本计划不动它，出现 0 行说明别人改过，上报即可，不阻止本计划）。
- `rate-limit guard`：**1**；`a pipeline pass is already running`：**1**。
- `^func Test`（`session_tools_test.go`）：**46**；`^describe(`（`api.test.ts`）：**13**；`^  it(`：**44**。

任何一条与上面不符（**内容**不符，不是行号移动）→ `STOP 1`。

### Step 1: 删除 `frontend/src/lib/api.ts` 三个零调用记忆封装（2 个 EDIT 块）

本步说明：这是**纯死代码删除**，没有「先红」的行为回归测试（理由见 `Owner decisions` #1）；本步的判据是「删前 3 命中 → 删后 0 命中 + 类型检查过 + `api.test.ts` 44 条全绿」。本步结束后累计补丁块数 = **K = 2**（`python3 /tmp/memory-plans-gen/replay.py --plan <本计划绝对路径> --tree <副本绝对路径> --upto-block 2` 机械验证：恰好只回放这两个 `api.ts` 块）。

**块 1** —— 删 `memorySettings()` 与 `updateMemorySettings(body)`（连它们之间的空行；`Find` 以上方 `getModels` 的返回块起头以避开围栏首尾空行，`Replace` 原样保留该返回块，结果是在 `getModels` 与现役 `resetMemories` 之间恰好留一个空行）：

<!-- EDIT frontend/src/lib/api.ts -->
Find:
```ts
    return {
      records: Array.isArray(res.data?.records) ? res.data.records : [],
      status: Array.isArray(res.data?.status) ? res.data.status : [],
      providerBaseUrls,
    }
  },

  memorySettings() {
    return api.get<{ settings: MemorySettings }>('/memories/settings').then((res) => res.data.settings)
  },

  updateMemorySettings(body: { featureEnabled?: boolean; threadId?: string }) {
    return postJson<{ settings: MemorySettings }, typeof body>('/memories/settings', body).then((res) => res.settings)
  },
```
Replace:
```ts
    return {
      records: Array.isArray(res.data?.records) ? res.data.records : [],
      status: Array.isArray(res.data?.status) ? res.data.status : [],
      providerBaseUrls,
    }
  },
```

**块 2** —— 删 `memoryFilesList(query)`（`Find` 以现役 `resetMemories` 的返回语句起头，`Replace` 原样保留它，结果是在 `resetMemories` 与 `memoryFilesPage` 的 JSDoc 之间恰好留一个空行）。注意本块必须用 610 之后的 `resetMemories` 返回语句（`postJson<{ ok: boolean; scope?: string }, …>` 的 4 行），它在此刻的文件里**只出现 1 次**：

<!-- EDIT frontend/src/lib/api.ts -->
Find:
```ts
    return postJson<{ ok: boolean; scope?: string }, { scope: string; project_id?: string; session_id?: string }>(
      '/memories/reset',
      payload,
    )
  },

  memoryFilesList(query: {
    scope: 'global' | 'project'
    projectId?: string
    page?: number
    pageSize?: number
    sort?: 'created' | 'updated'
    order?: 'asc' | 'desc'
    q?: string
  }) {
    const params = new URLSearchParams()
    params.set('scope', query.scope)
    if (query.projectId) params.set('project_id', query.projectId)
    if (query.page) params.set('page', String(query.page))
    if (query.pageSize) params.set('page_size', String(query.pageSize))
    if (query.sort) params.set('sort', query.sort)
    if (query.order) params.set('order', query.order)
    if (query.q) params.set('q', query.q)
    return api.get<MemoryFilesResponse>(`/memories/files?${params.toString()}`).then((res) => res.data)
  },
```
Replace:
```ts
    return postJson<{ ok: boolean; scope?: string }, { scope: string; project_id?: string; session_id?: string }>(
      '/memories/reset',
      payload,
    )
  },
```

**Verify**：

```bash
cd "$WT"
grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue' | wc -l          # → 0
grep -cF 'memorySettings(' frontend/src/lib/api.ts; grep -cF 'updateMemorySettings(' frontend/src/lib/api.ts; grep -cF 'memoryFilesList(' frontend/src/lib/api.ts   # → 0 0 0
grep -cF 'export interface MemorySettings' frontend/src/lib/api.ts       # → 1（刻意保留）
grep -cF 'memoryFilesPage(query: ListQuery)' frontend/src/lib/api.ts     # → 1（现役封装未动）
wc -l frontend/src/lib/api.ts                                             # → 5712（基线 5740，净删 28 行）
sed -n '/^  async getModels(/,/^  memoryFilesPage(/p' frontend/src/lib/api.ts | grep -n '^  [a-z][a-zA-Z]*(\|^  async \|^  /\*\*'   # → 4 行：getModels / resetMemories / memoryFilesPage 的 JSDoc / memoryFilesPage（说明中间只剩现役封装，且各隔一个空行）
cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan626-tsc1.log 2>&1; echo "exit=$?"; grep -c 'error TS' /tmp/plan626-tsc1.log   # → exit=0, 0
cd frontend && NO_COLOR=1 pnpm exec vitest run src/lib/api.test.ts > /tmp/plan626-api.log 2>&1; echo "exit=$?"; grep -E 'Test Files|Tests ' /tmp/plan626-api.log   # → Test Files  1 passed (1) / Tests  44 passed (44)
```

预期：三条符号计数全 **0**、`export interface MemorySettings` 仍 **1**、`memoryFilesPage(query: ListQuery)` 仍 **1**、`vue-tsc` exit 0 且 `error TS` 计数 0、`api.test.ts` 44 条全绿（`Tests  44 passed (44)`）。

### Step 2: 清理 `pkg/tool/session_tools.go` 的两处过期注释（2 个 EDIT 块，纯注释）

本步只改 `//` 注释行，不改任何可执行语句（`const memoriesAddAdHocNoteDescription` 的值与 `if runtime.Sess != nil` 分支一个字都不动）。本步结束后累计补丁块数 = **K = 4**。

**块 3** —— `memoriesAddAdHocNoteDescription` 上方 3 行注释（去掉「按裸文件名读回会失败」的过期理由，改成现行事实：返回的存储路径就是后续 `memories_read` 回报的路径）：

<!-- EDIT pkg/tool/session_tools.go -->
Find:
```go
// memoriesAddAdHocNoteDescription carries where a note lands: the tool
// returns that path, and reading the note back by the bare filename it was
// written with fails, so the read-back rule lives here with the tool.
```
Replace:
```go
// memoriesAddAdHocNoteDescription carries where a note lands: the tool
// returns that path, and a later memories_read of the note — by that path or
// by its bare filename — reports the same stored path, so the read-back rule
// lives here with the tool.
```

**块 4** —— `memoryBackend` 里的 BM25 索引注释（去掉「无索引仍按精确子串、按路径顺序检索」的过期说法）：

<!-- EDIT pkg/tool/session_tools.go -->
Find:
```go
	// The BM25 index lives in the state database, which the session store owns
	// the handle to. Without it the tools still search, by exact substring in
	// path order; with it a query also recalls memories that merely share a
	// term with it, and results come back most relevant first.
```
Replace:
```go
	// The BM25 index lives in the state database, which the session store owns
	// the handle to. Search is the index's job: a query recalls the memories
	// that share a term with it, most relevant first, and a backend given no
	// index answers a search with "memory search index unavailable" rather
	// than falling back to substring matching. Listing and reading need no
	// index.
```

**Verify**：

```bash
cd "$WT"
gofmt -l pkg/tool/session_tools.go                                   # → 无输出
grep -cF 'still search, by exact substring' pkg/tool/session_tools.go # → 0
grep -cF 'reading the note back by the bare filename' pkg/tool/session_tools.go # → 0
grep -cF 'memory search index unavailable' pkg/tool/session_tools.go   # → 1
grep -cF 'is the index' pkg/tool/session_tools.go                      # → 1（可省，仅作正向锚点）
grep -cF 'const memoriesAddAdHocNoteDescription = "Save one append-only memory note' pkg/tool/session_tools.go # → 1（模型可见描述未动）
grep -cF '"memories_search":          {"Use when searching memories for a substring"' pkg/tool/session_tools.go # → 1（本计划不改）
export TREE="$WT"; export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
go_env go test -tags fts5 ./pkg/tool -count=1 -v \
  -run '^TestMemoriesReadCapsOneCallAtToolReadMaxTokens$|^TestAdHocNoteIsReadableAfterWrite$|^TestAdHocNoteFallbackOnlyRetriesMissingPaths$|^TestAdHocNoteDescriptionSaysToReadBackByReturnedPath$|^TestMemoriesAddAdHocNoteStampsServerSideTimestamp$' \
  > /tmp/plan626-tool.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan626-tool.log; grep -c '^--- FAIL:' /tmp/plan626-tool.log; ! grep -q 'no tests to run' /tmp/plan626-tool.log
```

预期：`gofmt -l` 无输出；两个过期串计数 **0**、`memory search index unavailable` **1**；`const memoriesAddAdHocNoteDescription = "Save one append-only memory note` 仍 **1**、`memories_search` 描述串仍 **1**；`go test` exit 0、`--- PASS:` = **5**、`--- FAIL:` = 0、无 `no tests to run`。

### Step 3: 清理 `pkg/run/memory_llm.go` 的两处过期并发/装配注释（2 个 EDIT 块，纯注释）

本步只改两段 `//` 注释，不改任何可执行语句、不改任何常量（`memoryForegroundSettle/Poll/MaxWait`、`memoryStage1RolloutTokenLimit` 的算式一律不动）。本步结束后累计补丁块数 = **K = 6 = K_total**。

**块 5** —— `buildMemoryPipeline` 注释（去掉已于 `2a3f4b2f` 删除的 `rate-limit guard`，只留真实存在的 stage-1 rollout limit 推导）：

<!-- EDIT pkg/run/memory_llm.go -->
Find:
```go
// The assembly itself lives in pkg/memory (memory.NewPipeline); what stays here
// is only what this layer knows: how to construct an LLM client for a model,
// and how to derive the rollout limit and rate-limit guard from the provider
// that model resolves to. pkg/memory cannot do that itself without importing
// pkg/run, which would be a cycle.
```
Replace:
```go
// The assembly itself lives in pkg/memory (memory.NewPipeline); what stays here
// is only what this layer knows: how to construct an LLM client for a model,
// and how to derive the stage-1 rollout limit from the provider that model
// resolves to. pkg/memory cannot do that itself without importing pkg/run,
// which would be a cycle.
```

**块 6** —— `LaunchMemoryStartup` 注释（去掉不存在的「a pipeline pass is already running 时 no-op」，改说清真实机制：重叠启动各起一次 pass，重复的 LLM 工作由 store 的 claim 挡住）：

<!-- EDIT pkg/run/memory_llm.go -->
Find:
```go
// LaunchMemoryStartup starts the background memory pipeline for the given
// session asynchronously. It is a no-op when the memory feature is disabled,
// a pipeline cannot be built, or a pipeline pass is already running.
```
Replace:
```go
// LaunchMemoryStartup starts the background memory pipeline for the given
// session asynchronously. It is a no-op when the memory feature is disabled
// or a pipeline cannot be built. It keeps no in-flight guard of its own:
// overlapping launches each start a pass, and the store's claims (stage-1
// jobs, one phase-2 scope at a time) keep them from doing the same work twice.
```

**Verify**：

```bash
cd "$WT"
gofmt -l pkg/run/memory_llm.go                                   # → 无输出
grep -cF 'rate-limit guard' pkg/run/memory_llm.go                # → 0
grep -cF 'a pipeline pass is already running' pkg/run/memory_llm.go # → 0
grep -cF 'keeps no in-flight guard of its own' pkg/run/memory_llm.go # → 1
grep -cF 'stage-1 rollout limit' pkg/run/memory_llm.go           # → 1
grep -cF 'limit := window * 95 / 100 * 70 / 100' pkg/run/memory_llm.go # → 1（可执行语句未动）
export TREE="$WT"; export PKG_CONFIG_PATH="$TREE/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
go_env() { FOREBRAIN_HOME="$(mktemp -d)" GOTMPDIR="${TMPDIR:-/tmp}" CGO_ENABLED=1 "$@"; }
go_env go vet -tags fts5 ./pkg/run ./pkg/tool 2>&1 | tee /tmp/plan626-vet.log; echo "vet_exit=${PIPESTATUS[0]}"   # → 0，日志空
go_env go test -tags fts5 ./pkg/run -count=1 -v \
  -run '^TestCitationToolResultsMergeOntoAssistantMessage$|^TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds$|^TestMemoryInstructionInjectsCaptureRulesWithoutStoredMemory$|^TestMemoryInstructionStaysByteStableWithinASession$|^TestMemoryInstructionStaysByteStableWhenTheFreezeIsRefused$|^TestMemoryInstructionSkipsCaptureOffTheMainThread$|^TestMemoryInstructionFollowsSettings$|^TestMaybeLaunchMemoryStartupGating$|^TestMemPipelineHolderResetDropsTheCachedPipeline$|^TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap$|^TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet$|^TestBackgroundMemoryRequestGivesUpWaitingEventually$|^TestConsolidateMemoryWorkspaceMirrorsTheNowContract$|^TestInstructionManifestFreezesWithTheInstruction$|^TestInstructionManifestRefusedFreezeWritesNothing$|^TestInstructionManifestFreezesDedupedPendingBlock$' \
  > /tmp/plan626-run.log 2>&1; echo "exit=$?"; grep -c '^--- PASS:' /tmp/plan626-run.log; grep -c '^--- FAIL:' /tmp/plan626-run.log; ! grep -q 'no tests to run' /tmp/plan626-run.log
```

预期：`gofmt -l` 无输出；两个过期串计数 **0**、两条正向锚点各 **1**、`limit := window * 95 / 100 * 70 / 100` 仍 **1**；`go vet` exit 0 无输出；`go test` exit 0、`--- PASS:` = **16**、`--- FAIL:` = 0、无 `no tests to run`。（若 `./pkg/run` 整包出现与记忆无关的既有失败，不要为它们改代码、不要跑整包来判本计划，按 STOP 6 上报即可；若想核实基线同结果，只在基线树跑同一条 `-run` 命令对照。）

### Step 4: 收尾核对（不改代码）

```bash
cd "$WT"
gofmt -l pkg/tool/session_tools.go pkg/run/memory_llm.go
git status --porcelain
git diff --stat
git diff -U0 -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/run/memory_llm.go | grep -c '^[+-][^+-]'
git diff -U0 -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/run/memory_llm.go | grep '^-[^-]'
```

- `gofmt -l` 无输出。
- `git status --porcelain` 只有三个文件被改（`M frontend/src/lib/api.ts`、`M pkg/tool/session_tools.go`、`M pkg/run/memory_llm.go`；`pkg/tool/session_tools_test.go` **必须不出现**），没有 untracked 垃圾（`.vite`、`tsbuildinfo`、`*.log`）。
- 最后一条 `grep '^-[^-]'`：删行只允许是 `api.ts` 的 3 个死封装（`memorySettings` 3 行、`updateMemorySettings` 3 行、`memoryFilesList` 19 行，共 **25 行**代码；空行 3 行不出现在该输出里）与 Go 的 4 段旧注释（`session_tools.go` 5 行、`memory_llm.go` 5 行，共 **10 行**注释）；**不得**出现任何可执行 Go/TS 语句的删行（`resetMemories`、`memoryFilesPage`、`const memoriesAddAdHocNoteDescription`、`WithSearchIndex`、`window * 95 / 100 * 70 / 100`、`time.NewTimer`、`go func` 等）。
- 按 Git workflow 提交，提交信息带 `Executed-by:` footer。

## Test plan

本计划不新增测试（**纯死代码删除 + 注释清理**，无行为变更，无先红步；理由见 `Owner decisions` #1）。回归门逐条如下：

| 门 | 覆盖 | 判据 |
|---|---|---|
| 死符号消失（可达性门） | `memorySettings`/`updateMemorySettings`/`memoryFilesList` 删前 3 命中 → 删后 0 命中 | `grep -rnE '\b(memorySettings\|updateMemorySettings\|memoryFilesList)\(' frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue' \| wc -l` → `0`；三条 `grep -cF` 各 0；`export interface MemorySettings` 仍 1、`memoryFilesPage(query: ListQuery)` 仍 1 |
| 前端类型门 | 删三个方法后 `api.ts` 与全部消费方仍类型正确（含现役 `resetMemories`/`memoryFilesPage` 调用点） | `pnpm exec vue-tsc --noEmit --incremental false` exit 0、`error TS` 0 |
| 前端回归 | `frontend/src/lib/api.test.ts`（参照既有 `concurrent reads`/`memory reset requests` 的 transport 手法；本计划一条不改） | `Test Files 1 passed (1)`、`Tests 44 passed (44)` |
| `pkg/tool` 记忆工具回归（只读，覆盖 `session_tools_test.go` 与改注释的两个函数所服务的路径） | 参照 `TestAdHocNoteIsReadableAfterWrite`（裸文件名读回成功、回报存储路径，钉住块 3 的新注释为真）、`TestAdHocNoteFallbackOnlyRetriesMissingPaths`（非 ErrNotFound 不重试）、`TestAdHocNoteDescriptionSaysToReadBackByReturnedPath`（`memories_add_ad_hoc_note` 描述未动）、`TestMemoriesAddAdHocNoteStampsServerSideTimestamp`（写入服务端时间戳）、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（`session_tools_test.go` 唯一记忆用例，钉住 `memories_read` 的 2,000 token 上限与 `truncated`） | 代码块 A：exit 0、`--- PASS:` **5**、`--- FAIL:` 0、无 `no tests to run` |
| `pkg/run` 记忆侧回归（只读，覆盖块 5/6 所在文件的装配与并发等待） | 参照 `TestMemoryInstructionStaysByteStableWithinASession`、`TestInstructionManifestFreezesWithTheInstruction`、`TestMaybeLaunchMemoryStartupGating`、`TestMemPipelineHolderResetDropsTheCachedPipeline`、`TestMemoryStage1RolloutLimitIsBoundedByAbsoluteCap`、`TestBackgroundMemoryRequestWaitsForTheForegroundToGoQuiet`、`TestBackgroundMemoryRequestGivesUpWaitingEventually`、`TestConsolidateMemoryWorkspaceMirrorsTheNowContract` | 代码块 B：exit 0、`--- PASS:` **16**、`--- FAIL:` 0、无 `no tests to run` |
| 编译/静态门 | `pkg/tool`、`pkg/run` 编译与 vet 干净 | `go vet -tags fts5 ./pkg/tool ./pkg/run` exit 0 无输出；`gofmt -l` 无输出 |
| `pkg/tool` 整包 | 改注释不改语义的兜底回归 | `go test -tags fts5 ./pkg/tool -count=1` → `ok` |

预期：所有门全绿；没有任何测试需要新增或修改。

## Done criteria

- [ ] `git status --porcelain -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/tool/session_tools_test.go pkg/run/memory_llm.go` 恰为 **3 行**（`M frontend/src/lib/api.ts`、`M pkg/tool/session_tools.go`、`M pkg/run/memory_llm.go`；`pkg/tool/session_tools_test.go` 不出现在输出里）；`git diff --name-only` 不含这四个以外的任何路径。
- [ ] `grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' frontend/src editors/vscode/webview/src --include='*.ts' --include='*.vue' | wc -l` → **0**。
- [ ] `grep -cF 'memorySettings(' frontend/src/lib/api.ts` → **0**；`grep -cF 'updateMemorySettings(' frontend/src/lib/api.ts` → **0**；`grep -cF 'memoryFilesList(' frontend/src/lib/api.ts` → **0**。
- [ ] `grep -cF 'export interface MemorySettings' frontend/src/lib/api.ts` → **1**；`grep -cF 'memoryFilesPage(query: ListQuery)' frontend/src/lib/api.ts` → **1**；`grep -cF 'resetMemories(' frontend/src/lib/api.ts` → **1**；`grep -cF 'memoryFileRead(scope' frontend/src/lib/api.ts` → **1**。
- [ ] `grep -cF 'still search, by exact substring' pkg/tool/session_tools.go` → **0**；`grep -cF 'reading the note back by the bare filename' pkg/tool/session_tools.go` → **0**；`grep -cF 'memory search index unavailable' pkg/tool/session_tools.go` → **1**；`grep -cF 'const memoriesAddAdHocNoteDescription = "Save one append-only memory note' pkg/tool/session_tools.go` → **1**；`grep -cF 'Use when searching memories for a substring' pkg/tool/session_tools.go` → **1**（本计划只上报不改）。
- [ ] `grep -cF 'rate-limit guard' pkg/run/memory_llm.go` → **0**；`grep -cF 'a pipeline pass is already running' pkg/run/memory_llm.go` → **0**；`grep -cF 'how to derive the stage-1 rollout limit from the provider' pkg/run/memory_llm.go` → **1**；`grep -cF 'keeps no in-flight guard of its own' pkg/run/memory_llm.go` → **1**；`grep -cF 'limit := window * 95 / 100 * 70 / 100' pkg/run/memory_llm.go` → **1**。
- [ ] `grep -c '^func Test' pkg/tool/session_tools_test.go` → **46**（与 Step 0 相同：该文件零改动）；`git diff --name-only -- pkg/tool/session_tools_test.go` 空。
- [ ] `wc -l frontend/src/lib/api.ts` → **5712**（基线 5740，净删 28 行 = 25 行代码 + 3 行分隔空行）；`diff -u <基线>api.ts frontend/src/lib/api.ts` 里 `grep -c '^-[^-]'` = **25**、`grep -c '^+[^+]'` = **0**（纯删除，一行未改）。
- [ ] `gofmt -l pkg/tool/session_tools.go pkg/run/memory_llm.go` 无输出。
- [ ] `go vet -tags fts5 ./pkg/tool ./pkg/run` exit 0、无输出。
- [ ] 代码块 A（`pkg/tool` 5 个记忆用例）exit 0、`grep -c '^--- PASS:'` = **5**、`grep -c '^--- FAIL:'` = **0**、`! grep -q 'no tests to run'`。
- [ ] 代码块 B（`pkg/run` 16 个记忆侧用例）exit 0、`grep -c '^--- PASS:'` = **16**、`grep -c '^--- FAIL:'` = **0**、`! grep -q 'no tests to run'`。
- [ ] `go test -tags fts5 ./pkg/tool -count=1` → `ok`。
- [ ] `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且 `error TS` 计数 **0**；`git status --porcelain -- frontend/tsconfig.tsbuildinfo frontend/tsconfig.node.tsbuildinfo` 空。
- [ ] `cd frontend && NO_COLOR=1 pnpm exec vitest run src/lib/api.test.ts` → `Test Files 1 passed (1)`、`Tests 44 passed (44)`，exit 0。
- [ ] `git diff -U0 -- frontend/src/lib/api.ts pkg/tool/session_tools.go pkg/run/memory_llm.go` 的删行只落在三个死封装与四段旧注释（可执行 Go/TS 语句零删行：`grep '^-[^-]'` 的输出里不出现 `resetMemories(`、`memoryFilesPage`、`const memoriesAddAdHocNoteDescription`、`WithSearchIndex`、`window * 95 / 100 * 70 / 100`、`time.NewTimer`、`go func`）。
- [ ] 未触碰 `frontend/src/lib/api.test.ts`、`pkg/memory/**`、`pkg/run/runner.go`、`editors/vscode/webview/**`、`plans/README.md` 与本计划文件：`git diff --name-only` 只有上面三个路径。

## STOP conditions

1. Step 0 的锚点/摘录与 `Current state` 不符（**内容**不符，不是行号移动）：三条死封装符号的命中数不是 3、`export interface MemorySettings` 不是 1、`memoryFilesPage(query: ListQuery)` 不是 1、四条注释锚点串的计数与 Step 0 期望不符、`^func Test`（`session_tools_test.go`）不是 46。
2. 前置计划 610 的契约符号/状态缺失：`frontend/src/lib/api.ts` 的 `resetMemories` 仍是无判别联合的旧签名（说明 610 没合入本计划基线），或块 2 的 `Find` 在文件里匹配次数不是 1。
3. 完成本计划必须改 Out of scope 文件，或 `pkg/tool/session_tools_test.go` 真的需要改动（例如它断言了这四处注释文字或被删符号），或删死封装让 `frontend/src/lib/api.test.ts`/其它消费方引用失败——停下报告，不偷偷改。
4. 架构门禁（`fanOutBudgets`/分层/SQL 快照/schema 迁移）或任何仓库守卫要求超出本计划契约（本计划不涉及 SQL 与状态库结构；若为此要你改快照或加迁移，停下）。
5. 任一 Verify 命令按其预期判据第一次失败、修一次后第二次仍失败 → 停止并附两次完整输出。
6. 回归失败点落在非本计划改动的 peer 文件上（例如主树那批未提交修复涉及的 `pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts`，或 `./pkg/run` 整包里与记忆无关的既有失败）→ 原样上报，不修、不回退、不绕过。

## Maintenance notes

- **与计划 610 的文件重叠（已合入）**：610 与本计划都改 `frontend/src/lib/api.ts`，且都涉及 `resetMemories` 附近的区域——610 改 `resetMemories` 的方法体与注释，本计划删它**上方**的两个死封装与它**下方**的 `memoryFilesList`。610 已合入本计划的基线树，本计划的 `Find` 用的是 610 之后的文本（块 2 的 `Find` 含 610 之后那 4 行 `postJson<{ ok: boolean; … }, …>('/memories/reset', payload)`）。若两者顺序被调换（626 先于 610 落地），块 2 的 `Find` 会匹配 0 次 → `STOP 2`，不要让执行器自己改 `Find`。
- **`api.test.ts` 不在本计划 In scope**：三个函数全仓零调用（含 `api.test.ts` 里 610 新增的 3 条 reset 用例），删它们不会让 `api.test.ts` 引用失败——作者已 grep 确认（`grep -rnE '\b(memorySettings|updateMemorySettings|memoryFilesList)\(' frontend/src` 只回 3 行自引用）；若执行器仍看到它引用被删符号 → `STOP 3`。
- **628 与本计划零交集**：后续计划 628（Web 设置页清理）改 `MemoriesView.vue`/`MemorySwitchesTab.vue`/locales，与本计划的 4 个文件不重叠，也不会引入对被删三个封装的调用。
- **刻意留下、交接给后续**：
  - `MemorySettings` 接口删掉两个封装后在仓库里零引用，仍是 `export interface` → 本计划保留（`Owner decisions` #3）。删它没有任何调用方风险，但会牵动 `api.ts` 公共导出面，留给下一次 `api.ts` 死导出清理。
  - `pkg/tool/session_tools.go:103` 的 `"memories_search": {"Use when searching memories for a substring", …}` 是**非注释**的 `event.ToolMeta.Description` 文案，且与现行整词/bm25 召回不符（同文件 `llm.NewTool("memories_search", …)` 的描述已经写明 "not an exact phrase"）。它属于模型可见/产品文案逐字定稿范畴（可能带 golden 断言），本计划只上报（`Owner decisions` #5）。
  - `pkg/tool/session_tools.go:1305` 的 `memories_search` 工具描述写「Each hit shows three lines around the match」，而 `pkg/memory/backend.go:906` 的 `searchContextLines = 3` 是**每侧** 3 行（最多 7 行）——模型可见文案，同样只上报不改。
  - `pkg/tool/session_tools.go:95-96` 的「The three readers are pure reads over the memories store」：检索现在会刷新状态库里的 FTS 索引行（`pkg/memory/ftsindex.go` 的 INSERT/DELETE，经 `Backend.indexSignals`），但记忆文件本身仍只读，且改 `ReadOnly`/`ConcurrencySafe` flags 是调度行为变更 → 不碰、上报。
  - `pkg/run/memory_llm.go:233-236` 的 `memoryStage1RolloutTokenLimit` 注释措辞与 `:254` 仍按 `window * 95 / 100 * 70 / 100` 再 `min(Stage1RolloutAbsoluteCap, …)` 之间的张力（注释说 window-fraction 不再被允许 sizing）——与本计划「检索/子串/并发」主题无关，按最小改动原则未改，上报。
- **非功能面**：
  - 延迟/资源：零运行时变化。删掉的三个函数无调用方，删除只是减少 `api.ts` 的 28 行（25 行代码 + 3 行空行）与打包体积的极小量；四处注释不产生任何指令。
  - 并发/取消/超时：无变化——本计划不改任何锁、等待、超时、goroutine 与 claim 顺序；块 6 只是把 `LaunchMemoryStartup` 的真实并发语义（无 in-flight 守卫、靠 store claim 去重）写对。
  - 健壮性/数据：无变化——无存储写入、无 schema/SQL、无消息格式变更。
  - 跨平台（Windows/macOS/Linux）：无差异面（删 TS 方法 + 改 Go 注释）。
  - 可维护性：收益就是消除双轨与四处误导性结论；`api.ts` 的记忆区从此只剩现役的 5 个封装（reset / page / read / write / delete）。
- **reviewer 必查点**：
  - 块 2 的 `Find` 覆盖的是 610 之后的 `resetMemories` 返回块；若 reviewer 核对时发现它匹配 0 次，先确认 610 是否已合入。
  - 四处注释替换后不得夹带任何行为改动（`git diff -U0` 里 Go 的 `+`/`-` 行必须全部以 `//` 开头）。
  - `memoriesAddAdHocNoteDescription` 常量值与 `memoryMeta` 的五个 desc 串一行未改（模型可见文本零变更）。
- **回滚**：三文件同一提交，`git revert <sha>` 即回滚；无数据、无格式、无状态残留。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与副本**：基线 `/private/tmp/memory-plans-gen/base/for-626`（= `7d193fea` + 已回放的计划 610）；作者副本由 `python3 /tmp/memory-plans-gen/mktree.py /tmp/626-verify --from-tree /private/tmp/memory-plans-gen/base/for-626 --go --fe` 建于 `/private/tmp/626-verify`（跑完已删）。主检出只读，未在其上跑 `go test`/`vitest`/`gofmt -w`。
- **块序与总数**：`python3 /tmp/memory-plans-gen/replay.py --plan plans/626-memory-doc-and-dead-wrappers-cleanup.md --tree /tmp --list-blocks` → 6 块，顺序为
  `1: edit frontend/src/lib/api.ts`（memorySettings + updateMemorySettings），
  `2: edit frontend/src/lib/api.ts`（memoryFilesList），
  `3: edit pkg/tool/session_tools.go`（memoriesAddAdHocNoteDescription 上方注释），
  `4: edit pkg/tool/session_tools.go`（memoryBackend 索引注释），
  `5: edit pkg/run/memory_llm.go`（buildMemoryPipeline 注释），
  `6: edit pkg/run/memory_llm.go`（LaunchMemoryStartup 注释）。**K_total = 6，全部是 EDIT 块，无 NEW FILE 块。**
- **无红态说明**：本计划是纯死代码删除 + 纯注释清理，**没有**「先红」的行为回归测试步（理由见 `Owner decisions` #1，`STOP`/复现链见 `Root cause and evidence` 的 6 节逐环证据）。因此本节的验证是「基线 grep 计数 → 全量回放 → 删后 grep 计数 = 0 + 编译/vet/类型检查/既有测试全绿」的机械可达性门，而不是「红→绿」。红态只体现在**删除前的计数**：Step 0 里那三条 `grep -cF`（`memorySettings(` / `updateMemorySettings(` / `memoryFilesList(`）全为 1、四条过期注释锚点串全为 1，回放后全为 0（下方数据）。
- **全量回放**（干净副本）：
  - `python3 /tmp/memory-plans-gen/replay.py --plan <本计划> --tree /private/tmp/626-verify` → `OK 626-memory-doc-and-dead-wrappers-cleanup.md: edits=6 new_files=0 files=frontend/src/lib/api.ts,pkg/run/memory_llm.go,pkg/tool/session_tools.go`（6 块全部单次命中，无 `matched N times` 报错）。
  - `diff -u`（基线 vs 回放树）：`frontend/src/lib/api.ts` 5740 → **5712** 行，删 28 行（25 行代码 + 3 行分隔空行；`grep -c '^-[^-]'` = **25**、`grep -c '^-$'` = **3**、`grep -c '^+[^+]'` = **0**，纯删除）。`pkg/tool/session_tools.go` +8/−5、`pkg/run/memory_llm.go` +7/−5，两侧**非注释行删/增计数都是 0**（`diff -u … | grep '^-[^-]' | grep -vc '^-\s*//'` = 0、`… | grep '^+[^+]' | grep -vc '^+\s*//'` = 0），即 Go 侧只改注释文字。
- **回放后实跑结果**（全部在 `/private/tmp/626-verify` 内，主检出只读）：
  - `gofmt -l pkg/tool/session_tools.go pkg/run/memory_llm.go` → 无输出（exit 0）。
  - `go vet -tags fts5 ./pkg/tool ./pkg/run` → `vet_exit=0`，无输出。
  - `go test -tags fts5 ./pkg/tool -count=1`（整包）→ `ok github.com/forebrain-harness/forebrain-harness/pkg/tool 69.837s`，`tool_exit=0`。
  - 代码块 A（`pkg/tool` 5 个记忆用例）→ `exit=0`，`--- PASS:` **5**，`--- FAIL:` **0**，`no tests to run` 计数 **0**（日志尾 `ok …/pkg/tool 3.607s`）。
  - 代码块 B（`pkg/run` 16 个记忆侧用例）→ `exit=0`，`--- PASS:` **16**，`--- FAIL:` **0**，`no tests to run` 计数 **0**（日志尾 `ok …/pkg/run 3.068s`）。`./pkg/run` 整包若出现与记忆无关的既有失败，不要修、按 STOP 6 上报（本条按名跑记忆用例）；**基线对照**：`mktree.py /private/tmp/626-base --from-tree …/base/for-626 --go` 后跑同两条命令 → A `exit=0` / 5 PASS，B `exit=0` / 16 PASS，与回放树逐条一致（改前改后行为无差异）。
  - `cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/lib/api.test.ts` → `Test Files  1 passed (1)`、`Tests  44 passed (44)`，exit 0（`/tmp` 隔离树用 `vitest.scratch.mts` 让 cacheDir 落在树内；执行器的 worktree 用计划里那条 `pnpm exec vitest run src/lib/api.test.ts` 即可）。
  - `cd frontend && pnpm exec vue-tsc --noEmit --incremental false`：第一次（副本缺 `ai-elements-vue` 包级软链）→ exit 2、`error TS` **381**，全部落在 `../ai-elements-vue/**`（`Cannot find module '@vueuse/core' / 'shiki' / 'ai' …`），与 `api.ts` 无关；按计划「Commands you will need」的 worktree 准备片段补上 `ai-elements-vue/packages/elements/node_modules` 与 `ai-elements-vue/packages/shadcn-vue/node_modules` 两条软链后重跑 → **exit 0、`error TS` 计数 0**。
  - grep 前后计数（基线 → 回放树）：`memorySettings(` / `updateMemorySettings(` / `memoryFilesList(` = 1/1/1 → **0/0/0**；全仓（`frontend/src` + `editors/vscode/webview/src`，`*.ts`/`*.vue`）`\b(memorySettings|updateMemorySettings|memoryFilesList)\(` = **3 行 → 0 行**；`still search, by exact substring` = 1 → **0**；`reading the note back by the bare filename` = 1 → **0**；`memory search index unavailable`（`pkg/tool/session_tools.go`）= 0 → **1**；`rate-limit guard` = 1 → **0**；`a pipeline pass is already running` = 1 → **0**；`keeps no in-flight guard of its own` = 0 → **1**；`how to derive the stage-1 rollout limit from the provider` = 0 → **1**；`limit := window * 95 / 100 * 70 / 100` 恒 **1**；`const memoriesAddAdHocNoteDescription = "Save one append-only memory note` 恒 **1**；`Use when searching memories for a substring` 恒 **1**（本计划不改）；`export interface MemorySettings` 恒 **1**；`memoryFilesPage(query: ListQuery)` 恒 **1**；`^func Test`（`session_tools_test.go`）恒 **46**；`^describe(`（`api.test.ts`）恒 **13**、`^  it(` 恒 **44**。
- **反证（mutation）**：本计划**无新测试、无缺陷守卫**，因此不存在「把守卫改坏 → 预期那条测试变红」的反证，也没有可做的红态（这正是 `Owner decisions` #1 写明的理由）。能做的证伪只有两项，均已在回放树上实跑：① 反证「改动不是纯注释」——`diff -u` 统计 Go 两文件非注释行删/增 = **0/0**、`api.ts` 的 `+` 行 = **0**，任何夹带行为改动的写法都会在这里显形；② 反证「死符号删干净」——全仓正则计数 **0 行**，且 `vue-tsc` + `api.test.ts` 44 条全绿说明没有残留引用。
- **测试片段三问自检**：本计划不新增测试。三步自检针对「被改注释所描述的行为断言」：① helper 签名实读（`memoryToolHandlers(t, home)`、`testMemoryScopeRoot(t, home)`、`foregroundFlight`、`instructionCaptureLLM` 都逐字取自基线原文件，未臆造）；② 触发前置实读（`TestAdHocNoteIsReadableAfterWrite` 先用 `memories_add_ad_hoc_note` 写盘，再按 `added.Path` 与裸 `filename` 各读一次，正是块 3 新注释的直接证据；`Backend.search` 的 `if b.index == nil` 分支是块 4 新注释的直接证据）；③ 断言落在真实产物上（`ReadResponse.Path == added.Path`、`memory search index unavailable` 错误文本、`--- PASS:` 顶层计数），没有被 stub/fake 顶掉被测对象。
- **未跑及原因**：`go test ./...` 全仓全量（本机并发会话多，本计划零行为变更，按风险 LOW 只跑 `pkg/tool` 整包 + 两个包的记忆用例 + `go vet`）；`./pkg/architecture` 全量（本计划不涉及 SQL 快照、分层与 `fanOutBudgets`，不新增文件与依赖）；`editors/vscode/webview` 的 vitest/typecheck（该目录没有任何文件改动，全仓 grep 也确认它不引用被删符号，只由 `frontend` 的 `api.ts` 类型门覆盖）；Windows/macOS/Linux 真机（纯注释 + TS 死代码删除，无平台面）；真实模型会话（无运行时行为变化）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。评审在 /tmp 隔离树实跑：6 块回放成功、块粒度 `--upto-block 1`（树 5732 行 / `memoryFilesList(` 仍 1）→ 块 2 后 5712 行且与全量回放字节相同；死封装全仓（frontend/src、webview、e2e、scripts、npm、pkg）正则 3 行→0 行、无动态调用；`go vet ./pkg/tool ./pkg/run` exit 0；代码块 A（pkg/tool 记忆 5 例）5 PASS、代码块 B（pkg/run 记忆 16 例）16 PASS；`./pkg/tool` 整包 ok（59.8s）、`./pkg/run` 整包 ok（108.6s）；`api.test.ts` 44 passed；补软链后 `vue-tsc --noEmit --incremental false` exit 0、0 error；Done grep 判据全绿（`memory search index unavailable`=1、`rate-limit guard`=0、`a pipeline pass is already running`=0 等）；四处过期注释逐条查源码属实（`2a3f4b2f` 确删 RateLimitGuard、`backend.go` 无 index 返回 unavailable 等）；反证 3 组（贴回死封装→正则变 1；贴回旧注释→双向转红；新建调用已删方法的探针文件→`vue-tsc` TS2339 exit 2）。
- **评审新增 MINOR（CR626-01..04，文档级，已全部顺手修净）**：① CR626-01 worktree 准备循环 `third_party/*` 会把软链落进被跟踪的 `third_party/silk/` 目录产生 `third_party/silk/silk` → 改为只对取回件 `libtokenizers`/`pdfium` 做 `[ -e ] || ln -sfn`（610 计划里的同型片段也一并改死）；② CR626-02 三处「`backend.go` 的 `WithSearchIndex` 注释已由 609 修掉」措辞不准（609 尚未合入本基线，基线仍是旧文）→ 改为「由计划 609 的 Step 6 负责（尚未合入本基线）」；③ CR626-03「`./pkg/run` 整包另有 5 条既有失败」与本机实测（整包 exit 0）不符 → 改为条件式「若整包出现与记忆无关的既有失败，按 STOP 6 上报」；④ CR626-04 Step 0 `grep -cF 'memory search index unavailable' …` 期望 0 但零命中退出码 1 → 该行加 `|| true` 并注明只看输出数字。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；4 条文档级 MINOR 已随收口编辑修净（不改任何回放块、不改红绿计数）。未跑项：全仓 `go test ./...`、`./pkg/architecture` 全量、webview 套件、Windows/macOS/Linux 真机、真实模型会话（与作者未跑项一致；评审补跑了 `./pkg/run` 整包 ok）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。代码块 A 5 PASS、代码块 B 16 PASS（reviewer 首遍正则截到 14 条，补齐另 2 条后同样 PASS）、`./pkg/tool` 整包 `ok 38.248s`；前端 `vitest api.test.ts` 44 passed、`vue-tsc` 无输出；符号计数全中（三个死封装全仓 0、`MemorySettings` 接口 / `resetMemories` / `memoryFilesPage` / `memoryFileRead` 各留 1、`api.ts` 5740→5712 行、`^func Test` 仍 46）；逐行核实 `api.ts` 纯删除（`-` 25 行、`+` 0 行）、Go 删行全是 `//` 注释。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-626-dead-wrappers`，提交 `66d06b37`（`chore(memory): drop dead api wrappers and fix stale memory comments`）。
- **收口**：ff-only 落 dev `66d06b37`（未 push）；worktree/分支已删。
