# Plan 601: 分层渲染——摘要按分节预算注入、索引路由到 search + 行区间读、单次读 ≤ 2,000 tok

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 4bda94c9 -- pkg/memory/instruction.go pkg/memory/instruction_test.go pkg/memory/recall.go pkg/memory/summary_budget.go pkg/memory/backend.go pkg/memory/templates/read_path.md pkg/tool/session_tools.go pkg/tool/session_tools_test.go`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MEDIUM（改的是每个会话冻结注入的记忆指令；回滚 = 回退提交，无数据迁移）
- **Depends on**: 600（预算常量 + 校验器，DONE `4bda94c9`）、599、592
- **Category**: perf（memory read path）
- **Planned at**: commit `4bda94c9`（dev，2026-12-27）

## Owner decisions（2026-12-27，本计划的契约）

1. 预算甲（600 定义的常量）：`## User Profile` 整节常驻最前、防御上界 700 tok；`## User preferences` + `## General Tips` 合计 ≤ 1,200 tok（全局 600）；`## What's in Memory` ≤ 400 tok。项目摘要合计 ≤ 2,300 tok。
2. 存量超标摘要在各作用域下一次 consolidation 时由 600 修复；在那之前由本计划的分节预算兜底成本——渲染是上界，不是根治。
3. **不加任何记忆工具调用门禁、不设搜索载荷硬上限**（owner：依靠 LLM 自主决策）。`read_path.md` 现有的「no more than 4-6 searches」措辞不动。
4. 单次 `memories_read` ≤ 2,000 tok 作硬上限（592 裁决 ④ 保留项）：逼模型按行区间读，而不是整读 `MEMORY.md`（592 实测整读 7,390 tok = 注入摘要的 3.9 倍）。
5. pending notes 不动。

## Why this matters

599 实测：本项目摘要全文 95.5k tok，今天 `middleLines` 的位置切让模型只看到 2,067 tok = Profile 头 9 行 + 索引尾 13 行，`User preferences` 与 `General Tips` 可见 0 行；全局 590 tok 里 229 来自 919 行偏好节的 13 行。位置切不认节，所以核心规则整节消失。本计划把 `readSummaryWithManifest` 改成按节选行：Profile 头部切（常驻最前）、核心节共享预算、节内中段切、索引头部切（模板规定最近窗口在前），隐藏区间仍记为 `ManifestGap`、可见行仍带绝对行号进 `Snapshot`、`Sections`（599）仍按可见行记账——收集器与三端展示零改动。再把 `read_path.md` 的「快查」一句指向索引用 `memories_search` 路由、命中后按行区间 `memories_read`，并给 `memories_read` 加 2,000 tok 硬上限。

## Current state

全部摘录来自 `4bda94c9`（600 没有改本节列出的任何一行）。

- **预算常量** `pkg/memory/instruction.go:22-23` `ReadPathProjectTokenBudget = 1900` / `ReadPathGlobalTokenBudget = 600`（注释 `:15-21`：两作用域预算之和等于旧的单作用域预算）；600 新增 `pkg/memory/summary_budget.go`：`SummaryProfileTokenBudget = 700`、`SummaryCoreTokenBudget = 1_200`、`SummaryGlobalCoreTokenBudget = 600`、`SummaryIndexTokenBudget = 400`、`SummaryIndexMaxTopicLines = 60`。
- **渲染链** `instruction.go:167` `renderRecallSectionWithManifest(roots, projectKey, dedicatedTools, projectOnly)`：`:172` 对项目根调 `readSummaryWithManifest(*projectRoot, ScopeProject, ReadPathProjectTokenBudget)`，`:186` 对全局根调 `readSummaryWithManifest(globalRoot, ScopeGlobal, ReadPathGlobalTokenBudget)`（仅这两个调用点）；`:426` `readSummaryWithManifest(root Root, scope ScopeKind, budget int) (string, *ManifestEntry, error)`：读文件 → `numberedLines`（`:227`，整篇 `TrimSpace` 后按行切、返回绝对行号偏移）→ `middleLines`（`:244`，按预算在中段切，返回 `headCount, tailStart, marker`；head 侧允许最后一行越界）→ `renderInjectedLines`（`:286`，`NN| text` 前缀 + head/marker/tail 拼接，同时产出 `[]RecallSnapshotLine`）→ `summaryManifestEntry`（`:326`，`Tokens = approxTokens(join(可见行))`、`Snapshot`、单个 `Gaps{FromLine: lineOffset+headCount+1, ToLine: lineOffset+tailStart}`）→ `:448` `entry.Sections = sectionTokenAccounts(lines, headCount, tailStart)`（599：按 `i < headCount || i >= tailStart` 选可见行、按节累计 `approxTokens`/行数、无可见行的节省略）。`splitSummarySections`（`:379`）只有第 0 列 `## ` 开节、首个标题前归 `preamble`。`headLinesWithinTokens(lines, budget)`（`:583`）是 591 的严格头部切：放不下的那一行不计入。`tokenMarker(n)`（`truncate.go:57`）= `…N tokens truncated…`；`approxTokens = (bytes+3)/4`（`truncate.go:53`）。
- **工具指引** `instruction.go:72-75` `const readPathToolGuidance`（只在 `dedicatedTools` 时经 `{{ tool_guidance }}` 渲染进 `read_path.md:17`）。
- **模板** `pkg/memory/templates/read_path.md`（2,136 B）：`:12` 「- memory_summary.md - already provided below; do not open it again, but cite it by the line numbers shown beside its lines when you used it.」；`:18` 「Quick memory pass, no more than 4-6 searches: pick keywords from MEMORY_SUMMARY; search the project MEMORY.md ({{ base_path }}), the global scope only for a cross-project preference question; open the 1-2 most relevant rollout summaries or skills when MEMORY.md points to them; search `rollout_path` evidence only for exact commands or error text; with no hits, stop and continue normally. Redo the pass on repeated errors or confusing behavior.」。590 守卫 `instruction_test.go:192` `TestMemoryPromptTemplatesStayWithinTheirByteCeilings`：`templateCeiling = 4892`（`:195`；三模板今天合计 4,833 B，余量 59 B）、`:213` 断言 `readPathInstruction` 含 `already provided below` 与 `line numbers shown beside its lines`、不含 `oai-mem-citation`。
- **读工具** `pkg/memory/backend.go:21-30` 常量块（`MaxListResults = 2000`、`MaxSearchResults = 20`、`DefaultReadMaxTokens = 20_000`）；`Backend.Read` 在 `:432-437` 用 `MiddleTokens(selected, maxTokens)` 中段切并置 `Truncated`；唯一生产调用点 `pkg/tool/session_tools.go:1294` `backend.Read(memory.ReadRequest{Path: path, LineOffset: lineOffset, MaxLines: input.MaxLines, MaxTokens: memory.DefaultReadMaxTokens})`，`:1298` `recordMemoryToolCall("read", …, memoryTruncatedTag(response.Truncated, …))` 已上报截断。`memories_read` 的既有测试在 `pkg/tool/request_permissions_test.go:1430` `TestMemoriesReadAcceptsOwnScopePrefix`（驱动方式参照），`session_tools_test.go:78` 有 `&AgentToolRuntime{Cfg: &appcfg.Root{}, WorkspaceRoot: t.TempDir()}` 夹具。
- **既有测试**：`instruction_test.go:221` `TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets`（夹具**无标题** → 走本计划的回退路径，预算映射 `:275-278` 用 `ReadPath*TokenBudget`，`:274` `lineOvershoot = 64`）；`:2382` 599 的 `TestSummarySectionAccountingCountsVisibleHeadAndTail`（夹具有标题：preamble 2 / Profile 10 / prefs 10 / Tips 40 / index 20 / Appendix 60 行，断言基于今天的中段切：单缺口、`What's in Memory` 整节不可见）；`:1506`/`:1549` 584 的 manifest 测试（夹具无标题）；`pkg/run/memory_llm_test.go:144` `TestMemoryInstructionStaysByteStableWithinASession`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run ./pkg/tool` | exit 0 |
| Focused tests | the `-run` command in the code block below the table | ok, and the new tests actually run |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/tool -count=1` | ok |
| Architecture | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/tool -run 'TieredSummary|SummarySection|Manifest|MemoryInstruction|PromptTemplatesStayWithinTheirByteCeilings|FilledStoreWithSections|MemoriesReadCaps' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`。）

## Scope

**In scope**:
- `pkg/memory/instruction.go`：`readSummaryWithManifest` 分节渲染；`renderRecallSectionWithManifest` 的两个调用点；`readPathToolGuidance` 加索引路由句；`ReadPath*TokenBudget` 注释改为「无 `## ` 节的回退预算」
- `pkg/memory/instruction_test.go`：新测试 + 改 599 的 `TestSummarySectionAccountingCountsVisibleHeadAndTail` 期望 + 590 守卫加措辞断言
- `pkg/memory/templates/read_path.md`：`:18` 两处短语
- `pkg/memory/backend.go`：新增 `ToolReadMaxTokens = 2_000`
- `pkg/tool/session_tools.go:1294`：`MaxTokens: memory.ToolReadMaxTokens`；`pkg/tool/session_tools_test.go`：读上限测试
- 一次性测量程序（Step 4，不提交）

**Out of scope**:
- `ManifestEntry`/`RecalledEntry` 形状、收集器、API、三端展示；pending notes；consolidation 模板与校验（600）；搜索工具与 TopK；任何调用次数门禁（owner 裁决 ③）；`DefaultReadMaxTokens`（backend 对 `MaxTokens == 0` 的默认值）与 `Backend.Read` 语义；`pkg/run` 生产代码。

## Steps

### Step 1: Render a summary by section budgets

`pkg/memory/instruction.go`：

1. 新类型与两个构造：
   ```go
   // summaryBudgets is what one summary is rendered under: the profile's own
   // cap, the cap the core sections share, and the index's. A zero index
   // budget (the global scope) hides an index section entirely.
   type summaryBudgets struct{ profile, core, index int }
   func projectSummaryBudgets() summaryBudgets { return summaryBudgets{SummaryProfileTokenBudget, SummaryCoreTokenBudget, SummaryIndexTokenBudget} }
   func globalSummaryBudgets() summaryBudgets  { return summaryBudgets{SummaryProfileTokenBudget, SummaryGlobalCoreTokenBudget, 0} }
   ```
   `readSummaryWithManifest(root Root, scope ScopeKind, budgets summaryBudgets)`；`:172` 传 `projectSummaryBudgets()`、`:186` 传 `globalSummaryBudgets()`。
2. **回退**：`splitSummarySections(lines)` 只有一节且名为 `preamble`（文件没有任何 `## ` 标题）→ 走今天的路径原样不动：`middleLines(lines, ReadPathProjectTokenBudget 或 ReadPathGlobalTokenBudget)` → `renderInjectedLines` → `summaryManifestEntry` → `sectionTokenAccounts`。渲染字节必须与今天完全相同（584 的两个 manifest 测试与 `TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets` 因此不改且绿）。`ReadPathProjectTokenBudget`/`ReadPathGlobalTokenBudget` 的注释改为「whole-file budget for a summary that has no `## ` sections (the fallback); sectioned summaries render under summaryBudgets」。
3. **分节选行**（有标题时），按文件顺序对每节决定可见行（`visible []bool`，长度 = `len(lines)`，下标 = 全文行下标 `section.start + offset`）：
   - `preamble`：全部可见（模板里它是 `v1` 头）。
   - `User Profile`：`n := headLinesWithinTokens(sec.lines, budgets.profile)`，前 n 行可见（严格头部切：放不下的那一行不计入）。
   - `What's in Memory`：`n := headLinesWithinTokens(sec.lines, budgets.index)`（预算 0 → 0 行，整节隐藏）。
   - 其余每节（`User preferences`、`General Tips`、任何未知名的 `## ` 节）都是核心节，共享 `budgets.core`，顺序分配（591 的规则）：`remaining := budgets.core`，对第 k 个核心节（共 m 个）`allowance := remaining / (m-k)`；`allowance <= 0` → 该节 0 行；否则 `head, tail, _ := middleLines(sec.lines, allowance)`，前 head 行与 `tail` 起的行可见；`remaining -= approxTokens(len(strings.Join(该节可见行, "\n")))`。
4. **渲染**：沿全文顺序把可见行组成连续的 run；**每一段隐藏区间**各产出一条 `tokenMarker(approxTokens(len(strings.Join(隐藏行, "\n"))))`——包括夹在两个可见 run 之间的，也包括位于最后一个可见 run 之后（文件末尾）的；一段隐藏区间都没有就不出 marker。可见行仍用 `strconv.Itoa(number)+"| "+line`（number = `lineOffset + i + 1`）并同时产出 `RecallSnapshotLine`。**不重排**：节按文件顺序出现（模板已把 Profile 放在最前）。
5. **manifest**：新函数 `summaryManifestEntryFromRuns(scope ScopeKind, path string, visibleLines []string, gaps []ManifestGap, snapshot []RecallSnapshotLine) *ManifestEntry`（`Tokens = approxTokens(join(visibleLines))`、`Excerpt = excerptOf(visibleLines)`、`Snapshot = snapshotFromNumbered(snapshot)`、`Gaps = gaps`）；今天的 `summaryManifestEntry` 改为用它（自己算那一个 gap），回退路径行为不变。每个隐藏区间一条 `ManifestGap{FromLine: lineOffset + start + 1, ToLine: lineOffset + end}`（`start`/`end` 为全文下标的半开区间，`ToLine` 是最后一条隐藏行的绝对行号）。
6. **Sections**：新增 `sectionTokenAccountsSelected(lines []string, selected func(int) bool) []ManifestSection`，`sectionTokenAccounts(lines, headCount, tailStart)` 改为调用它并传 `i < headCount || i >= tailStart`（599 的拆节测试 `TestSummarySectionAccountingSplitsHeadingsAndPreamble` 不改且绿——它直接调 `sectionTokenAccounts(lines, len, len)`，委托后签名与结果都不变；记账测试只改期望，见下）；分节路径传 `visible[i]`。

**Verify**: 新测试（`instruction_test.go`）：
- `TestTieredSummaryRenderKeepsProfileAndCutsCoreAndIndex`：夹具 `v1` + 空行 + `## User Profile` 3 行 + `## User preferences` 40 行（每行 ≈100 B）+ `## General Tips` 40 行 + `## What's in Memory` 30 行（≈100 B/行）；用 `projectSummaryBudgets()` 渲染。断言：Profile 节 `Lines == 4`（标题 + 3 行）且三行都在文本里；prefs 与 Tips 各 `0 < Lines < 41`（标题计入）且两节都有可见行；索引 `Lines == 16`（标题 + 15 行：15 × 101 B ≤ 1,600 B，16 行 > 1,600 B）；`entry.Sections` 顺序 = preamble, User Profile, User preferences, General Tips, What's in Memory；`Σ Lines == 可见行数 == len(entry.Snapshot.Lines)`；`entry.Tokens == approxTokens(join(可见行))`；`len(entry.Gaps) == 3`（prefs 中段、Tips 中段、索引尾），每条 `FromLine <= ToLine` 且落在对应节的绝对行号范围内；文本里 `tokenMarkerContents()` 出现 3 次；行号前缀单调递增。
- `TestTieredSummaryRenderCutsAnOversizedProfileByHead`：Profile 20 行 × 200 B（≈1,000 tok）→ `Lines == 14`（标题 + 13 行：13 × 201 B ≤ 2,800 B，14 行 > 2,800 B），其余节小、全部可见，`len(entry.Gaps) == 1` 且 `ToLine == FromLine + 6`。
- `TestTieredSummaryRenderGlobalCoreBudgetHidesAnIndex`：全局夹具带 `## What's in Memory` 节，且 `## User preferences` 与 `## General Tips` **各 > 300 tok（各 > 1,200 B，例如各 20 行 × 100 B）**——`globalSummaryBudgets()` 的 core=600，两节公平分配各 300 tok，两节都必须被 `middleLines` 切到 → 索引整节不在 `Sections`、其范围是一条 gap；核心两节各有可见行且 `0 < Lines < 全文`。
- `TestTieredSummaryRenderFallsBackForAHeadinglessSummary`：无标题夹具 → `readSummaryWithManifest(root, ScopeProject, projectSummaryBudgets())` 的文本与 `entry` 的 `Tokens`/`Gaps`/`Snapshot` 等于用 `middleLines` + `renderInjectedLines` + `summaryManifestEntry` 以 `ReadPathProjectTokenBudget` 现算的结果；`Sections` 恰一条、名为 `preamble`。
- `TestFilledStoreWithSectionsRendersEveryTierWithinBudgets`：`TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets` 的同款夹具**两侧都**加标题并扩到每节 ≥ 30 行（项目侧四个 `## ` 节、全局侧三个 `## ` 节，各节 ≥ 30 行 × ~110 B）→ 指令含 `## User Profile`、`## User preferences`、`## General Tips`、`## What's in Memory` 四行；项目摘要 `entry.Tokens <= SummaryProfileTokenBudget+SummaryCoreTokenBudget+SummaryIndexTokenBudget+lineOvershoot`（`lineOvershoot = 64`）、`>= 其一半`；全局 `<= SummaryProfileTokenBudget+SummaryGlobalCoreTokenBudget+lineOvershoot`。64 的来历：Profile 与索引用 `headLinesWithinTokens` 严格切、永不越界；只有核心节的 `middleLines` 头侧可越界且 < 一行（夹具行 ≈ 110 B ≈ 28 tok），公平分配又把已用 visible 记账扣掉，累计越界 ≈ 最后一节的一次越界 + 取整 → 64 有余量；不够时按实测调整并写明理由。
- 改 599 的 `TestSummarySectionAccountingCountsVisibleHeadAndTail` 期望（夹具不变）：六节全部出现在 `Sections`、顺序 = 文件顺序；preamble/Profile/prefs `Lines == 全文`；Tips/Appendix/`What's in Memory` 各 `0 < Lines < 全文`；`len(entry.Gaps) == 3`；`Σ Lines == headCount+tail` 的断言改为 `Σ Lines == len(entry.Snapshot.Lines)`。测试名与注释保留「按节记账」的意图。
- 584 的两个 manifest 测试、`TestMemoryPromptTemplatesStayWithinTheirByteCeilings`、`TestPendingNotesBudget*`、`TestMemoryInstructionStaysByteStableWithinASession` 不改且绿。

### Step 2: Route the quick pass through the index to line-ranged reads

1. `read_path.md:18` 两处短语替换（其余一字不动）：
   - 「pick keywords from MEMORY_SUMMARY;」→「pick keywords from MEMORY_SUMMARY and its `What's in Memory` index;」（+33 B）
   - 「open the 1-2 most relevant rollout summaries or skills when MEMORY.md points to them」→「read the 1-2 most relevant hits by line range, or the rollout summary or skill MEMORY.md points to」（+14 B）
   
   三模板合计 4,833 → 4,880 B，`templateCeiling = 4892` **不动**。「no more than 4-6 searches」保持原样（owner 裁决 ③）。
2. `readPathToolGuidance`（`instruction.go:72-75`）末尾加一句（只在有专用工具时渲染，不进模板字节守卫）：
   ```
   The summary's `## What's in Memory` index routes: `memories_search` a topic's keywords, then read the hit's lines with `line_offset`/`max_lines`; one read returns at most 2,000 tokens, so read by line range, never a whole file.
   ```
3. 590 守卫加断言：`readPathInstruction` 含 "`What's in Memory` index" 与 "by line range"；`readPathToolGuidance` 含 "index routes" 与 "`line_offset`/`max_lines`"。

**Verify**: `TestMemoryPromptTemplatesStayWithinTheirByteCeilings` PASS（total 4,880 ≤ 4,892）；`go test ./pkg/memory -run 'PromptTemplatesStayWithinTheirByteCeilings|MemoryInstruction' -count=1 -v` 全 PASS。

### Step 3: Cap one `memories_read` at 2,000 tokens

1. `pkg/memory/backend.go` 常量块加：
   ```go
   // ToolReadMaxTokens is the most one memories_read call returns. A whole
   // MEMORY.md costs several times the injected summary (plan 592), so the
   // read path is line-ranged: the model asks for a range, and a request for
   // more than this comes back middle-cut with truncated=true.
   ToolReadMaxTokens = 2_000
   ```
2. `pkg/tool/session_tools.go:1294`：`MaxTokens: memory.DefaultReadMaxTokens` → `MaxTokens: memory.ToolReadMaxTokens`（`DefaultReadMaxTokens` 与 `Backend.Read` 不动）。
3. 工具描述 `:1279` 末尾加「 At most 2,000 tokens come back per call; narrow with line_offset/max_lines.」

**Verify**: `pkg/tool/session_tools_test.go` 新测试 `TestMemoriesReadCapsOneCallAtToolReadMaxTokens`（复用同包 `request_permissions_test.go` 的 `testMemoryScopeRoot(t, home)` 与 `memoryToolHandlers(t, home)`——`handlers["memories_read"](ctx, json)` 返回 `memory.ReadResponse`；在 `root.MemoryRoot` 下写一个 ≥ 11 行、全文 > 2,000 tok 但**前 10 行合计 ≤ 8,000 B** 的 `MEMORY.md`（例如 30 行 × 300 B ≈ 2,250 tok），不带 `max_lines` 调用）→ `Truncated == true`、`Content` 含 `tokens truncated`、按 `(len(Content)+3)/4` 估算 `<= 2000 + 64`；同一文件带 `"max_lines":10` → `Truncated == true`（文件还有剩余）且内容恰为前 10 行。`go test ./pkg/tool -run 'MemoriesReadCaps' -count=1 -v` → PASS。

### Step 4: Measure the new visible account on the owner's real summaries (numbers only, nothing committed)

一次性、不提交、同一次 shell 调用里创建→运行→删除：`pkg/memory/zz_tiered_measure_test.go`（首行 `//go:build spike601`；存在期间不得运行 `./pkg/architecture` 或全量测试）。对 `~/.forebrain/workspace/memories/global/memory_summary.md` 与 `projects/*/memory_summary.md`（经 `ResolveRootsForAgent("/Users/doudou/.forebrain/workspace")`，不存在则 `t.Skip`）分别用 `globalSummaryBudgets()` / `projectSummaryBudgets()` 调 `readSummaryWithManifest`，**只打印**每份文件的全文 tok、可见 tok、每个 `Sections` 条目的 `Name/Lines/Tokens`、gap 数与 marker 数；本项目（key 含 `unionj-cloud-forebrain-harness`）多打一行「偏好与技巧可见行数」。运行命令：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5,spike601 ./pkg/memory -run 'TestMeasureRealTieredRender' -count=1 -v`。输出原样记入报告。

**Verify**: 报告含每份存在摘要（当前 11 份）的可见账；`ls pkg/memory/zz_tiered_measure_test.go` → No such file；`grep -rn "spike601" pkg/memory/ | wc -l` → 0。

## Test plan

- Step 1 五个新测试 + 改写的 599 测试；回退路径字节等价由 584/591/填充夹具测试共同钉住。Step 2 模板字节守卫与措辞断言。Step 3 读上限工具测试。Step 4 真实数据只出数字。
- 回归：`./pkg/memory ./pkg/run ./pkg/tool` 全量、`./pkg/architecture`。

## Done criteria

- [ ] 焦点命令 → `TestTieredSummary*` ×4、`TestFilledStoreWithSectionsRendersEveryTierWithinBudgets`、`TestSummarySectionAccountingCountsVisibleHeadAndTail`（改写后）、`TestMemoriesReadCapsOneCallAtToolReadMaxTokens`、`TestMemoryPromptTemplatesStayWithinTheirByteCeilings`、`TestInstructionManifest*`、`TestMemoryInstructionStaysByteStableWithinASession` 全 PASS；`grep -n "ToolReadMaxTokens = 2_000" pkg/memory/backend.go` → 1 命中，`grep -n "memory.ToolReadMaxTokens" pkg/tool/session_tools.go` → 1 命中。
- [ ] `python3 -c "import os;print(sum(os.path.getsize('pkg/memory/templates/'+f) for f in ['read_path.md','capture.md','pending_notes.md']))"` → 4880；`git diff 4bda94c9 --stat -- pkg/memory/templates` 只有 `read_path.md`；`grep -n "templateCeiling = 4892" pkg/memory/instruction_test.go` → 1 命中（上限未动）；`grep -c "no more than 4-6 searches" pkg/memory/templates/read_path.md` → 1。
- [ ] Step 4 报告含每份存在摘要的可见账（数字），`grep -rn "spike601" pkg/memory/ | wc -l` → 0；`git status --porcelain -- pkg/memory pkg/tool` 只列出本计划的文件（`instruction.go`、`instruction_test.go`、`backend.go`、`templates/read_path.md`、`session_tools.go`、`session_tools_test.go`）。
- [ ] gofmt 空；vet 0；`./pkg/memory ./pkg/run ./pkg/tool` 全量 ok；测量文件删除后 `./pkg/architecture` → ok。

## STOP conditions

- 分节渲染需要改 `ManifestEntry`/`RecalledEntry` 形状、收集器、`pkg/run` 生产代码或 pending notes 的渲染：停止——本计划不允许。
- 回退路径（无标题文件）的渲染字节与今天不同，或 584 的两个 manifest 测试需要改：停止——回退必须字节等价。
- `read_path.md` 改动让三模板合计超过 4,892 B：停止，不要抬高 `templateCeiling`。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。
- 全量回归失败但失败点不在本计划的六个文件里（基线自带或他人 WIP）：原样上报失败输出，不修、不回退、不绕过。

## Maintenance notes

- 预算常量在 600 的 `summary_budget.go`；改预算 = 改常量 + 600 的模板措辞 + 本计划 Step 1 测试里的数字。
- 存量摘要的下一次 consolidation 会按 600 的清单重写；本计划的可见账（Step 4 的测量、manifest 行的 `Sections`）是验证修复是否生效的对照。
- 回滚 = 回退本提交：`memory_summary.md` 不变、无数据迁移、已冻结的会话不受影响（指令按会话冻结）。

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `4bda94c9`）：REVISE。P601-01 MAJOR（渲染规则只写了「相邻 run 之间」的 marker，而测试 1 数到 3 个 marker，第 3 个是索引尾段——位于最后一个可见 run 之后）→ 明写每段隐藏区间都出 marker、含尾段；P601-02 MAJOR（Done 的 `grep ToolReadMaxTokens` 在 backend.go 会命中注释 + 常量 2 行）→ 改为精确 grep；P601-03 MAJOR（全局测试夹具只要求核心合计 > 600，两节各 300 tok 的公平分配可能让一节整体可见）→ 夹具改为两节各 > 300 tok；P601-04/05/06/07 MINOR（「599 两个测试不改」与改写记账测试矛盾、填充夹具全局侧行数不够、读上限夹具未写明前 10 行 ≤ 8,000 B、`lineOvershoot = 64` 缺推导）→ 全部修订。评审手工演算确认：599 夹具下六节全可见、gaps=3；测试 1 索引 16 行、测试 2 Profile 14 行/隐藏 7 行均可达；回退路径字节恒等；read_path.md +47 B → 4,880 ≤ 4,892；`ToolReadMaxTokens` 不存在、`:1294` 唯一传点、同包夹具可用、无既有测试读 > 8 KB。
- 第 2 轮（同一冷读者复核修订稿，基线 `4bda94c9`）：P601-01…07 全部 CLOSED（含 gofmt 探针证实 `ToolReadMaxTokens = 2_000` 单空格在 gofmt 后存活、`TestSummarySectionAccountingSplitsHeadingsAndPreamble` 在 `:2310`/`:2363` 直接调 `sectionTokenAccounts(lines, len, len)`）；新增 P601-08 MINOR（全量回归若在非本计划文件处红需明示「上报不修」）→ 已加入 STOP 条件 → **APPROVE**。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`，worktree `.worktrees/exec-601-tiered-render`，基线 `4bda94c9`（drift 判据全中）；提交 `8234e675`（6 文件 +655/−46），dev 未被推进 → 直接 **ff-only 落 dev**，worktree/分支已删，未 push。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑全部 Done 判据，不采信执行器报告）：`ToolReadMaxTokens = 2_000` 与 `memory.ToolReadMaxTokens` 各 1 命中；三模板 4,880 B、模板 diff 只有 `read_path.md`、`templateCeiling = 4892` 未动、「no more than 4-6 searches」仍在；`spike601` 0 残留；gofmt 空、vet 0；焦点命令 24 项 PASS；`./pkg/memory ./pkg/run ./pkg/tool` 全量 ok（5.0s / 74.1s / 33.2s）、`./pkg/architecture` ok。diff 审读：`readSummaryWithManifest` 无标题 → 原路径原样（字节等价，由 `TestTieredSummaryRenderFallsBackForAHeadinglessSummary` 与 584/591/填充夹具测试共同钉住）；有标题 → `tieredSummarySelection`（preamble 全可见、Profile/索引 `headLinesWithinTokens` 严格头部切、核心节 591 式公平分配 + `middleLines`）→ `renderTieredSummaryLines`（每个隐藏区间一条 marker + 一条 `ManifestGap`，含尾段）；`summaryManifestEntry`/`sectionTokenAccounts` 改为委托新函数，签名不变；节名匹配复用 600 的 `summaryProfileSection`/`summaryIndexSection` 常量。
- 文档化判断（已接受）：「有标题」判定写成 `len(sections) == 1 && sections[0].name == "preamble"`（与 600 的 `hasSummarySectionHeading` 对所有输入等价）；夹具数字与计划预测逐一相符（索引 16 行、Profile 14 行/隐藏 7 行、4,880 B），`lineOvershoot = 64` 未调整。
- **Step 4 实测（11 份真实摘要的新可见账，只出数字）**：本项目 95,483 tok → 可见 1,950 tok（Profile 6 行 620 / 偏好 11 行 609 / 技巧 8 行 682 / 索引 4 行 39；偏好+技巧可见 19 行，今天为 0 行）；全局 22,392 → 682（偏好 16 行 299 + 技巧 16 行 301）；另一个大项目 31,773 → 1,748（四层全可见）；其余 8 个项目可见 590–1,851 tok、四层全可见。
- **已知限制（未处理，供后续裁决）**：本项目索引节只可见 4 行 39 tok——索引头几行很短、第 5 行单行超过 1,600 B，严格头部切在此停住，所以在 600 的 consolidation 重写索引（标题+关键词、≤60 条）之前，本项目的索引层对本计划的路由几乎没有贡献；存量修复后自然消失。若要现在就改善，需要让头部切跳过放不下的单行（可见集不再是前缀），属于新范围。
- **后续**：观察 `memory summary over budget` 日志（600）与各会话 manifest 行 `Sections` 的可见账，验证下一次 consolidation 是否把存量压回预算。
