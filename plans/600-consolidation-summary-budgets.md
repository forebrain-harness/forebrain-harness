# Plan 600: 根治摘要膨胀——consolidation 按预算写摘要，驱动侧实测违规、回灌、复测与一次修复

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat a7a84363 -- pkg/memory/pipeline.go pkg/memory/pipeline_test.go pkg/memory/workspace.go pkg/memory/prompts.go pkg/memory/prompts_test.go pkg/memory/templates/consolidation_project.md pkg/memory/templates/consolidation_global.md pkg/memory/instruction.go pkg/memory/instruction_test.go pkg/run/memory_llm.go`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MEDIUM（改的是 consolidation 的系统提示词与 pass 流程；不改模型每回合看到的指令）
- **Depends on**: 599（分节记账 + 真实实测，DONE `73800b91`）、592（Spike 与 owner 裁决）
- **Category**: fix（memory pipeline）
- **Planned at**: commit `a7a84363`（dev，2026-12-27；`73800b91..a7a84363` 只有两笔 peer 的 TUI 提交，本计划 in-scope 路径零漂移）

## Owner decisions（2026-12-27，本计划的契约）

1. **必须根治**（owner 原话）：Profile 变成会话日志是 consolidation 的缺陷，要在源头修，不能只靠渲染侧截断。
2. **摘要预算（甲）**：`## User Profile` 整节常驻最前，模板 ≤ 350 words、渲染防御上界 700 tok；`## User preferences` + `## General Tips` 合计 ≤ 1,200 tok（全局沿用 600）；`## What's in Memory` ≤ 400 tok 且 ≤ 60 条 topic、**只写标题 + 关键词**（不写 `desc:`/`learnings:`）。项目摘要合计 ≤ 2,300 tok。这套数字由本计划定义成常量，601（分层渲染）复用。
3. **存量摘要**：不做版本号升级、不全量重生成；每个作用域下一次 consolidation 运行时按实测违规清单重写，空闲项目在下次使用前由 601 的渲染预算兜底。
4. **不加任何记忆工具调用门禁，不设搜索载荷硬上限**（依靠 LLM 自主决策）；单次 `memories_read` ≤ 2,000 tok 的硬上限属于 601。
5. pending notes 不动。

## Why this matters

599 在 owner 真实摘要上实测（n=10 项目 + 1 全局）：本项目 `memory_summary.md` 全文 95.5k tok，其中 `## User Profile` 81 行 15.4k tok、索引 662 行 48.0k tok；全局摘要 93% 是偏好节（919 行 20.9k tok）。根因已查实：

- 本项目 Profile 节 = **37 个按日期的「会话波次」块**（`**[2026-MM-DD …]**`，11-17 → 12-20，`wc -w` 3,809 words，模板上限 350）；文件 mtime 2026-12-21 20:46 与 consolidation 标记 `2026-12-21T12:00:05Z` 同一次 pass，即 12-21 的 pass 把 12-20 的会话波次写成新块加在最前，而更早的 36 块原样保留。
- 模板 `templates/consolidation_project.md` 自 2026-09-28 导入起一直写「concise, faithful snapshot of the user … <= 350 words」，措辞从未要求写会话日志；但 ① 没有可度量的约束（偏好/技巧/索引连字数上限都没有），② pass 结束只校验 `v1` 头（`validateConsolidationArtifacts`），③ 增量模式的「read the existing summary first for continuity」「Minimize churn」把每次违规都保留下来 → 逐次累积。索引同理：178 条 topic 全带 `desc:`/`learnings:`（342 行）。

所以根治分两层：**模板**给出可度量的预算并明令禁止会话日志/详情行进入摘要；**驱动**在 pass 前把存量摘要的分节实测值与预算的差额写进 run context（模型只有 read/write/edit 三个工具，自己量不了），pass 后复测，仍违规则再跑一次修复，并把结果记日志。渲染侧（601）只作成本上界。

## Current state

全部摘录来自 `a7a84363`（与 `73800b91` 在这些路径上相同）。

- **pass 流程** `pkg/memory/pipeline.go:462` `runStage2(ctx, scope, settings)`：`prepareMemoryWorkspace` → 同步输入 → `memoryWorkspaceDiff`；`:532` `if !changed && validateConsolidationArtifacts(root.MemoryRoot) == nil { …MarkGlobalPhase2Succeeded…; return }`（无变化且工件合法则不跑模型——保持不动，owner 裁决 ③）；`:541-544` `p.Consolidator == nil` 检查；`:545-567` 启动 heartbeat goroutine（每 `phase2HeartbeatSeconds = 90` 打点，失租即 `cancel()`）；`:568` `prompt := buildConsolidationPrompt(root.MemoryRoot, scope)`；`:569` `agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, root, prompt)`；`:570` `cancel()`、`:571` `heartbeatErr := <-heartbeatDone`（排干）；`:572-574` `failed_agent`；`:575-577` `failed_confirm_ownership`；`:578-580` `validateConsolidationArtifacts` → `failed_invalid_artifacts`；`:581-587` 所有权复查；`:588` `resetMemoryWorkspaceBaseline`（重建 .git 基线，修复 pass 写入的文件会被这次基线提交收进去，不会引起下轮重复 consolidation）；`:591` `markConsolidationStart`；`:594` `MarkGlobalPhase2Succeeded`。
- **prompt 组装** `pipeline.go:634` `type ConsolidationPrompt struct { Instruction string; Context string }`（注释：Instruction 每次每项目字节相同以吃 provider 前缀缓存；Context 是开场 user 消息，放变化内容）；`:639` `buildConsolidationPrompt(root string, scope Scope) ConsolidationPrompt`：`Instruction = renderTemplate(template, {"phase2_workspace_diff_file": …})`，`Context = "Run context:\n\n- $MEMORY_ROOT = " + root + "\n"` + 扩展目录说明。`pkg/run/memory_llm.go:265` `RunMemoryConsolidation`：建 agent（system = `prompt.Instruction`，工具 = file read/write/edit，confine 到 `root.MemoryRoot`），开场消息 = `strings.TrimSpace(prompt.Context) + "\n\n" + "Consolidate the changed memory workspace now."`，`worker.Run` 一次。runner 不改。
- **工件校验** `pkg/memory/workspace.go:200` `validateConsolidationArtifacts(root string) error`：只查 `MEMORY.md` 是常规文件、`memory_summary.md` 首行恰为 `v1`。保持不动（结构校验），预算校验是另一类。
- **分节切分（599 已落地）** `pkg/memory/instruction.go:379` `splitSummarySections(lines []string) []summarySection`（`summarySection{name, start int, lines []string}`，只有第 0 列 `## ` 开节，首个标题前归 `preamble`）；`:401` `sectionTokenAccounts(lines, headCount, tailStart) []ManifestSection`，传 `(len(lines), len(lines))` 即全文账；估算器 `approxTokens` = `(bytes+3)/4`（`truncate.go:53`）。`numberedLines(raw)`（`:227`）把整篇 `TrimSpace` 后按行切。
- **既有 stage-2 夹具** `pkg/memory/instruction_test.go:536` `globalArtifactConsolidator` / `:604` `artifactConsolidator`（`ConsolidationRunner` 桩，`RunMemoryConsolidation(_ ctx, root Root, prompt ConsolidationPrompt)`）、`:617` `phase2Pipeline(t, consolidator) (*Pipeline, *Store, Scope)`、`:636` `TestRunStage2RequiresConsolidator`、`:643` `TestRunStage2ConsolidatesAndCommitsBaseline`；`newTestStore` 在 `store_test.go:26`。`pkg/memory/pipeline_test.go:433` `TestConsolidationInstructionIsIdenticalAcrossProjects` 在 `:443-444` 两处调用 `buildConsolidationPrompt`，`:536` 附近的 `recordingConsolidator` 断言 `calls()==1`（它不写文件 → 首轮 `validateConsolidationArtifacts` 失败 → 不会进修复，断言保持）。
- **模板** `pkg/memory/prompts.go:23,26` `//go:embed templates/consolidation_project.md`（54,811 B）/ `consolidation_global.md`（7,466 B）。项目模板锚点：Profile 节 `:497-520`（`:520` 「This entire section is free-form, <= 350 words.」）；偏好 `:522-562`；技巧 `:563-585`；索引 `:586-703`——`:590` 「Treat it as a dense routing/index layer, not a mini-handbook:」，`:594-595` 「- keep topic descriptions brief; delete stale, duplicated, or low-signal topics even if they existed in the previous summary.」，`:607` 「Each topic bullet must include: topic, keywords, and a clear description.」，`:611` 「…include that handle in keywords or in the topic description…」，`:615` 「Use source-faithful topic labels and descriptions:」，`:640` 「…(better keywords, brief descriptions, and useful recent learnings)」，`:647` 「…mention the secondary scope in the description.」，`:648-649` 「Recent-day entries should be more informative than older-topic entries through stronger keywords and concise recent learnings/change notes, not longer prose.」，Recent-topic format `:653-657`（`:655` `- <topic>: <keyword1>, …`，`:656` `  - desc: …`，`:657` `  - learnings: …`），Older-topic format `:677-682`（`:681` topic 行，`:682` `  - desc: …`），Notes `:684-703`（`:691-693` Separation rule 讲 `learnings`；`:694-695` Coverage guardrail；`:696-697` 「Keep descriptions explicit but short…」；`:698-703` 「should not sound like a second-order executive summary」含 `:702` `desc:` 与 `:703` `learnings:` 两条）；增量模式 `:841-881`（`:859-860` 第 5 步「revisit `memory_summary.md` and remove or rewrite stale summary/index content…」，`:874-878` 「Minimize churn in incremental mode…」）；Final pass `:911-936`（`:913` 校验 `v1`，`:914-915` 「verify `memory_summary.md` is dense: brief high-level profile…」，`:930-934` 索引质量检查）。全局模板锚点：形状块 `:100-119`（`:105` Profile 「<= 150 words」），Rules `:121-136`（`:126` 「Keep it dense…」，`:128` 「Do not target a fixed bullet count…」），无索引节。
- **既有测试**：`grep -n "runStage2\|buildConsolidationPrompt\|validateConsolidationArtifacts" pkg/memory/*_test.go` 有 stage-2 与 prompt 的夹具（执行前自行定位并沿用其 fake Consolidator 写法）；`pkg/architecture` 守卫：新 `X.go` 必须配 `X_test.go`，文件名 ≤ 2 个下划线，`pkg/memory` 不得新增 `pkg/...` import。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run` | exit 0 |
| Focused tests | the `-run` command in the code block below the table | ok, and the new tests actually run |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -count=1` | ok |
| Architecture | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run 'SummaryBudget|Consolidat|Stage2' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`。）

## Scope

**In scope**:
- `pkg/memory/summary_budget.go`（新）+ `pkg/memory/summary_budget_test.go`（新）：预算常量与分节实测/违规清单
- `pkg/memory/pipeline.go`：`runStage2` 的 pass 前实测→run context、pass 后复测→一次修复→日志；`buildConsolidationPrompt` 增加违规清单入参（只进 `Context`）
- `pkg/memory/pipeline_test.go`：仅 `:443-444` 两处 `buildConsolidationPrompt` 调用补传 `nil`
- `pkg/memory/templates/consolidation_project.md`、`pkg/memory/templates/consolidation_global.md`：预算与禁令措辞
- `pkg/memory/instruction_test.go`：Step 2 的三个流程测试（既有 stage-2 夹具所在文件）
- `pkg/memory/prompts_test.go`（既有，与嵌入模板的 `prompts.go` 配对；架构守卫要求每个 `_test.go` 对应同名的生产文件，所以不新建 `templates_test.go`）：模板预算措辞钉死

**Out of scope**:
- 渲染侧（`readSummaryWithManifest`、`ReadPath*TokenBudget`、`read_path.md`）与 `memories_read` 上限——属于 601。
- `validateConsolidationArtifacts` 的结构校验语义、`!changed` 短路、consolidation 调度/冷却、`Consolidator` 端口签名、`pkg/run/memory_llm.go`。
- 任何 API wire shape、UI、pending notes、搜索/读工具的载荷与调用次数（owner 裁决 ④）。

## Steps

### Step 1: Budget constants and the measured violation report

新建 `pkg/memory/summary_budget.go`：

```go
// Summary section budgets: what consolidation writes to and what the
// read path (plan 601) may inject. The validator below measures a
// summary against them; nothing here edits a file.
const (
	// SummaryProfileTokenBudget bounds `## User Profile` (template: <= 350
	// words). It is a backstop: a profile written to the template's rule
	// stays well under it.
	SummaryProfileTokenBudget = 700
	// SummaryCoreTokenBudget bounds `## User preferences` + `## General
	// Tips` together in a project summary.
	SummaryCoreTokenBudget = 1_200
	// SummaryGlobalCoreTokenBudget is the global scope's core budget (the
	// former ReadPathGlobalTokenBudget).
	SummaryGlobalCoreTokenBudget = 600
	// SummaryIndexTokenBudget and SummaryIndexMaxTopicLines bound
	// `## What's in Memory`: topic lines (`- ` at column 0) only.
	SummaryIndexTokenBudget   = 400
	SummaryIndexMaxTopicLines = 60
)

// SummaryViolation is one measured overrun of a summary section.
type SummaryViolation struct {
	Section string // heading text without "## ", or "preamble"
	Tokens  int    // measured tokens of the section (full text)
	Lines   int    // measured lines
	Budget  int    // the budget it exceeds (tokens; lines for the topic-line cap; 0 for a shape violation)
	Detail  string // what is wrong, in numbers only (never file text)
}

// summaryBudgetViolations measures a summary's full text against the
// budgets. Lines come from numberedLines; sections from
// splitSummarySections (plan 599). It reports numbers only.
func summaryBudgetViolations(raw string, scope ScopeKind) []SummaryViolation
```

规则：
- `lines, _ := numberedLines(raw)`；`sections := splitSummarySections(lines)`。一个 `## ` 节都没有 → 返回一条 `{Section: "(whole file)", Detail: "no '## ' section headings: regenerate the summary"}`。
- 每节 token = `approxTokens(len(strings.Join(section.lines, "\n")))`（与 599 全文账同一口径）。
- `User Profile`：Tokens > `SummaryProfileTokenBudget` → 违规（`Detail` = `15381 tokens`）。
- 核心合计 = 除 `User Profile` 之外所有节的 token 之和——**项目 scope** 的 `What's in Memory` 除外（它有自己的预算），**全局 scope** 没有索引预算，该节（若长出来）计入核心合计，不留无上界的节；核心合计 > `SummaryCoreTokenBudget`（`scope == ScopeGlobal` 时用 `SummaryGlobalCoreTokenBudget`）→ 一条违规，`Section: "User preferences + General Tips"`，`Detail` = `32068 tokens`。
- `What's in Memory`（仅项目 scope）：Tokens > `SummaryIndexTokenBudget` → 违规（`Detail` = `48033 tokens`）；topic 行数（`strings.HasPrefix(line, "- ")`）> `SummaryIndexMaxTopicLines` → 违规（Budget = `SummaryIndexMaxTopicLines`，Lines = topic 行数，`Detail` = `178 topic lines`）；出现任何 `desc:`/`learnings:` 行（`strings.HasPrefix(strings.TrimLeft(line, " \t"), "- desc:")`，`learnings` 同）→ 一条违规（Budget 0，Lines = 行数，`Detail` = `342 desc:/learnings: lines`）。该节不存在不算违规。
- `Detail` 一律是「数字 + 单位」，不含节名、不含 `>` 或 `budget` 字样——预算由 Step 2 的排版统一追加。不打印、不复制任何正文。节名本身来自文件（标题行）——允许出现在违规清单里（它只进 consolidation 的 run context 与日志）。

**Verify**: `summary_budget_test.go` 四个测试：`TestSummaryBudgetWithinBudgetsReportsNothing`（四节都小 → 空）、`TestSummaryBudgetReportsEachOverrun`（Profile 超、核心超、索引超 + topic 超 + 含 desc/learnings → 恰好 5 条，`Section`/`Tokens`/`Lines`/`Budget`/`Detail` 逐一断言，token 用 `approxTokens` 复算）、`TestSummaryBudgetGlobalUsesTheGlobalCoreBudget`（核心 800 tok 且带一个索引节：项目只报索引之外的条目、全局把索引节计入核心并报核心超）、`TestSummaryBudgetHeadinglessFileAsksForRegeneration`（一条、`Section == "(whole file)"`、`Budget == 0`）。

### Step 2: Feed the measured violations into the pass, re-measure after, repair once

`pkg/memory/pipeline.go`。heartbeat goroutine 在 `:545-567` 启动之后，**每一个**出口都必须先 `cancel()` 再排干 `<-heartbeatDone`（今天的 `:570-571`）；把这两步收进一个闭包 `stopHeartbeat := func() error { cancel(); return <-heartbeatDone }`，新增与既有出口都经它退出。顺序写死如下：

1. `buildConsolidationPrompt(root string, scope Scope, violations []SummaryViolation)`：`Instruction` 不变；`Context` 在现有内容之后追加（仅当 `len(violations) > 0`）。排版由一个小函数 `formatSummaryViolations(violations []SummaryViolation) string` 产出，首两份 pass 共用：
   ```
   Existing memory_summary.md budget violations (measured before this pass; fixing every one of them is part of this pass):
   - ## User Profile: 15381 tokens, budget 700
   - ## User preferences + General Tips: 32068 tokens, budget 1200
   - ## What's in Memory: 48033 tokens, budget 400
   - ## What's in Memory: 178 topic lines, budget 60
   - ## What's in Memory: 342 desc:/learnings: lines, budget 0
   ```
   每行 `- ## <Section>: <Detail>, budget <Budget>`。排版规则只有一条：渲染时给每个 `Section` 前加 `## `（结构体里存的是不含 `## ` 的标题文本；`Section` 为 `User preferences + General Tips` 时也只加一个前缀，写成 `- ## User preferences + General Tips: 32068 tokens, budget 1200`），`(whole file)` 这条不加前缀、写成 `- (whole file): <Detail>, budget 0`。上面示例块是规范输出。pass 前清单与修复清单共用这一个函数。无违规时 `Context` 与今天字节相同。
2. **pass 前**（放在 `:541-544` `p.Consolidator == nil` 检查之后、goroutine 启动之前——此时没有可取消的东西）：读 `memory_summary.md`（不存在 → `violations = nil`；其他读错 → `fail("failed_read_summary", err)`），`violations := summaryBudgetViolations(raw, scope.Kind)`，`prompt := buildConsolidationPrompt(root.MemoryRoot, scope, violations)`。
3. goroutine 启动后：
   - `agentErr := p.Consolidator.RunMemoryConsolidation(agentCtx, root, prompt)`；出错 → `stopHeartbeat(); return fail("failed_agent", agentErr)`。
   - `validateConsolidationArtifacts` 失败 → `stopHeartbeat(); return fail("failed_invalid_artifacts", err)`。
   - 复测：读文件出错 → `stopHeartbeat(); return fail("failed_read_summary", err)`；`remaining := summaryBudgetViolations(raw, scope.Kind)`；`var final []SummaryViolation`。
   - `len(remaining) > 0` → **恰好一次**修复：`repair := buildConsolidationPrompt(root.MemoryRoot, scope, nil)`，`repair.Context += "\nThe memory_summary.md written in the previous consolidation pass still violates its budgets (measured just now). Fix exactly these in this pass; keep everything else:\n" + formatSummaryViolations(remaining)`；`RunMemoryConsolidation(agentCtx, root, repair)` 出错 → `stopHeartbeat(); return fail("failed_agent_repair", err)`；`validateConsolidationArtifacts` 失败 → `stopHeartbeat(); return fail("failed_invalid_artifacts", err)`；再读文件（读错同 `failed_read_summary`）复测得 `final`。
   - 成功路径：`heartbeatErr := stopHeartbeat()`，接回今天的 `:575` 之后的逻辑（`heartbeatErr != nil` → `failed_confirm_ownership`；所有权复查；`resetMemoryWorkspaceBaseline`；`markConsolidationStart`；`MarkGlobalPhase2Succeeded`）。
4. 日志：`len(final) > 0` → `slog.Warn("memory summary over budget", "scope", scope.ID(), "before", len(violations), "after", len(final), "violations", <final 各条 Detail 组成的 []string>)`；全部合规 → `slog.Debug` 同字段。pass 仍按成功收尾（文件结构合法；预算是质量问题，由下一次 pass 的清单继续追）。
5. `Instruction` 必须保持「同 scope kind 每次每项目字节相同」：违规清单与修复说明只在 `Context`。
6. `pkg/memory/pipeline_test.go:443-444`（`TestConsolidationInstructionIsIdenticalAcrossProjects`）的两处 `buildConsolidationPrompt(...)` 调用补传 `nil`，断言不动。

**Verify**: 在 `pkg/memory/instruction_test.go`（既有 `TestRunStage2*` 旁，用 `phase2Pipeline` + 自写按调用次数产出不同文件的 `ConsolidationRunner` 桩）加三个测试：`TestConsolidationPromptKeepsViolationsOutOfTheInstruction`（有违规时 `Context` 含 `Existing memory_summary.md budget violations` 与各条目、`Instruction` 与无违规时字节相同；无违规时 `Context` 不含该串）、`TestStage2RepairsAnOverBudgetSummaryOnce`（桩第一次写出超预算的 v1 摘要、第二次写出合规摘要 → 桩被调 2 次、第二次 `Context` 含 `still violates its budgets`、`runStage2` 返回 nil）、`TestStage2RepairIsAttemptedOnce`（桩两次都超预算 → 恰好 2 次调用、`runStage2` 返回 nil）。既有 `TestRunStage2*` 与 `TestConsolidationInstructionIsIdenticalAcrossProjects` 全绿。

### Step 3: Rewrite the templates' budgets and prohibitions

`templates/consolidation_project.md`（保留 `v1` 头与四个 `## ` 节名、所有非摘要部分不动）：

1. Profile 节（`:497-520`）：在「This entire section is free-form, <= 350 words.」后追加：
   ```
   It describes the user, not what happened in sessions. Never write dated session, event or
   "wave" recaps, task histories, commit/plan logs, or `**[date] ...**` blocks here — that
   material belongs in `MEMORY.md` task groups and `rollout_summaries/`. A profile line must
   still be true a month later. Budget: <= 350 words (about 700 tokens, 20 short lines).
   ```
2. 偏好节末（`:562` 后）与技巧节末（`:585` 后）各加一行：偏好「Budget: `## User preferences` and `## General Tips` together stay under 1,200 tokens (about 60 short bullet lines). When over, merge bullets or move detail into `MEMORY.md`.」；技巧「Shares the 1,200-token budget with `## User preferences`: durable, cross-task guidance only.」
3. 索引节：
   - `:590` 「Treat it as a dense routing/index layer, not a mini-handbook:」之后加「Budget: at most 60 topic lines and 400 tokens in total. Every topic is ONE line: `- <topic>: <keyword1>, <keyword2>, ...`. Do not write `desc:` or `learnings:` lines — descriptions and takeaways live in `MEMORY.md`; choose keywords that grep there.」
   - `:594-595` 改为「- keep topic labels short; delete stale, duplicated, or low-signal topics even if they existed in the previous summary.」；`:607` 改为「Each topic bullet must include: topic and keywords.」；`:611` 「…include that handle in keywords or in the topic label…」；`:615` 「Use source-faithful topic labels:」；`:640` 「…(better keywords)」；`:647` 「…mention the secondary scope in the label or keywords.」；`:648-649` 「Recent-day entries should be more informative than older-topic entries through stronger keywords, not longer prose.」
   - Recent-topic format：`:656-657` 两行删除，只留 `:655` 的 `- <topic>: <keyword1>, <keyword2>, <keyword3>, ...`；Older-topic format：`:682` 删除，只留 `:681` 的 topic 行。
   - Notes：删 `:691-693` Separation rule 与 `:702-703` 两条；`:696-697` 「Keep descriptions explicit but short…」改为「Keep topic labels explicit but short: enough for a future agent to choose the right topic/keyword cluster, not enough to replace opening `MEMORY.md`.」（Coverage guardrail `:694-695` 保留。）
4. 增量模式：第 5 步（`:859-860`）追加「and fix every budget violation the run context lists for the existing summary: compress `## User Profile` to durable user signal, move still-useful task detail into `MEMORY.md`, drop `desc:`/`learnings:` lines, merge index topics down to 60.」；「Minimize churn」段（`:874-878`）末追加「A budget violation is a real problem: content that exceeds a budget is rewritten even when its evidence is unchanged.」
5. Final pass（`:914-915` 后）追加「- verify the budgets by counting what you wrote: `## User Profile` <= 20 lines / 350 words; `## User preferences` + `## General Tips` <= 60 bullet lines together; `## What's in Memory` <= 60 topic lines with no `desc:`/`learnings:` lines. Cut before finishing.」；`:930-934` 的索引质量检查加「- no `desc:`/`learnings:` lines and at most 60 topic bullets」。

`templates/consolidation_global.md`：形状块 `:105` 保留「<= 150 words」并加「It describes the user, not what happened in sessions: no dated recaps or task histories.」；Rules（`:128` 之后）加「Budget: `## User preferences` + `## General Tips` together stay under 600 tokens (about 30 short bullet lines); the run context lists any overrun measured in the existing summary, and fixing it is part of this pass.」

**Verify**: 在既有的 `pkg/memory/prompts_test.go` 加 `TestConsolidationTemplatesStateTheSummaryBudgets`——`consolidationProjectInstruction` 含 `at most 60 topic lines and 400 tokens`、`1,200 tokens`、`<= 350 words`、`Never write dated session`，且**不含** `  - desc: <` 与 `  - learnings: <`；`consolidationGlobalInstruction` 含 `under 600 tokens`。`go test ./pkg/memory -run 'ConsolidationTemplates' -count=1 -v` → PASS。

### Step 4: Prove it on the owner's real summary without touching it

一次性、不提交、在同一次 shell 调用里创建→运行→删除的程序（文件名 `pkg/memory/zz_budget_measure_test.go`，首行 `//go:build spike600`；该文件存在期间不得运行 `./pkg/architecture` 或全量测试）：对 `~/.forebrain/workspace/memories/global/memory_summary.md` 与 `projects/*/memory_summary.md` 调用 `summaryBudgetViolations`，**只打印**每个文件的违规条数与每条的 `Section / Tokens / Lines / Budget / Detail`（函数本身只出数字），以及本项目（key 含 `unionj-cloud-forebrain-harness`）那一份的清单原文——这就是下一次 pass 会看到的 run context 内容。运行命令：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5,spike600 ./pkg/memory -run 'TestMeasureRealSummaryBudgetViolations' -count=1 -v`。把输出原样记入报告。

**Verify**: 报告含每份存在的 `memory_summary.md`（global + `projects/*`，当前 11 份；项目目录增删会变）的违规清单；`ls pkg/memory/zz_budget_measure_test.go` → No such file；`grep -rn "spike600" pkg/memory/ | wc -l` → 0。

## Test plan

- Step 1 四个单元测试（预算判定与数字）；Step 2 三个流程测试（清单只进 Context、修复恰好一次、修复失败不影响成功收尾）+ 既有 stage-2 测试；Step 3 模板措辞钉死；Step 4 真实数据只出数字。
- 回归：`./pkg/memory ./pkg/run` 全量、`./pkg/architecture`；`TestMemoryInstructionStaysByteStableWithinASession` 与 590/591 的字节守卫不受影响（本计划不改注入指令）。

## Done criteria

- [ ] `ls pkg/memory/summary_budget.go pkg/memory/summary_budget_test.go` 两者都存在；`grep -n "TestConsolidationTemplatesStateTheSummaryBudgets" pkg/memory/prompts_test.go` → 1 命中；`grep -n "SummaryProfileTokenBudget = 700\|SummaryCoreTokenBudget = 1_200\|SummaryGlobalCoreTokenBudget = 600\|SummaryIndexTokenBudget *= *400\|SummaryIndexMaxTopicLines *= *60" pkg/memory/summary_budget.go` → 5 命中。
- [ ] 焦点命令 → `TestSummaryBudget*` ×4、`TestConsolidationPromptKeepsViolationsOutOfTheInstruction`、`TestStage2RepairsAnOverBudgetSummaryOnce`、`TestStage2RepairIsAttemptedOnce`、`TestConsolidationTemplatesStateTheSummaryBudgets` 全 PASS，既有 stage-2/consolidation 测试全 PASS。
- [ ] `grep -c "  - desc: <\|  - learnings: <" pkg/memory/templates/consolidation_project.md` → 0，且 `grep -c "recent learnings\|topic descriptions brief" pkg/memory/templates/consolidation_project.md` → 0；`git diff a7a84363 --stat -- pkg/memory/templates` 只有两份 consolidation 模板；`git diff a7a84363 -- pkg/memory/templates/read_path.md pkg/memory/templates/capture.md pkg/memory/templates/pending_notes.md` → 空。
- [ ] Step 4 报告含每份存在摘要（当前 11 份）的违规清单（数字），`grep -rn "spike600" pkg/memory/ | wc -l` → 0；`git status --porcelain -- pkg/memory` 只列出本计划的文件（`summary_budget.go`、`summary_budget_test.go`、`pipeline.go`、`pipeline_test.go`、`instruction_test.go`、`prompts_test.go`、`templates/consolidation_project.md`、`templates/consolidation_global.md`）。
- [ ] gofmt 空；vet 0；`./pkg/memory ./pkg/run` 全量 ok；测量文件删除后 `./pkg/architecture` → ok。

## STOP conditions

- 修复 pass 需要改 `Consolidator` 端口签名、`pkg/run/memory_llm.go` 的开场消息或 `validateConsolidationArtifacts` 的结构语义：停止——本计划不允许。
- 违规清单或日志会包含摘要正文（而非节名 + 数字）：停止，改为只出数字。
- 既有 stage-2 测试因 `buildConsolidationPrompt` 签名变化需要改写超过其调用行：只改调用行与断言，不重写测试意图；做不到就停止上报。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。

## Maintenance notes

- 预算常量是模板、校验器与 601 渲染器的唯一来源；改预算先改这里，再同步模板措辞与 601 的渲染测试。
- 存量摘要在各作用域下一次 pass 时修复（owner 裁决 ③）；修复是否生效看 `memory summary over budget` 日志的 `before/after`，以及 601 落地后 manifest 行 `Sections` 的可见账。
- 模板是 provider 前缀缓存键：改一次模板 = 所有 scope 的下一次 pass 冷启动一次，这是预期的一次性成本。

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `73800b91`→评审中发现 dev 尖已到 `a7a84363`，in-scope 零漂移，计划基线随之更新）：REVISE。P600-01 BLOCKER（`pipeline_test.go:443-444` 也调用 `buildConsolidationPrompt`，签名变更会让 Scope 外文件编译失败）→ 该文件入 Scope、只补传 `nil`；P600-02 BLOCKER（新建 `templates_test.go` 触发「每个 `_test.go` 对应同名生产文件」守卫）→ 模板措辞测试放进既有 `prompts_test.go`；P600-03 MAJOR（修复 pass 与 `cancel()`/排干的先后未写死，原位会把已取消的 ctx 交给修复、新出口会漏排干 heartbeat）→ Step 2 改为显式出口顺序 + `stopHeartbeat` 闭包；P600-04 MAJOR（模板 `:648-649`「concise recent learnings」与 `:594-595`「topic descriptions brief」仍在教模型写被禁内容）→ 补进编辑清单并加 Done grep；P600-05 MAJOR（「无 Scope 外文件」未限定路径，主树里有其他 agent 的改动必误报）→ 改为 `-- pkg/memory pkg/run pkg/tool`；P600-06/07/08/09/10 MINOR（`Detail` 格式自相矛盾、复测/修复后读错与校验失败无出口、全局 scope 的索引节无上界、「11 份」写死、三处区间端点不准）→ 全部修订。
- 第 2 轮（同一冷读者复核修订稿，基线 `a7a84363`）：P600-01…10 全部 CLOSED；新增 P600-11/12 MINOR（Done 判据 4 的 `git status` 把 `pkg/run`/`pkg/tool` 纳入而计划不碰它们、`formatSummaryViolations` 排版措辞三处含糊）→ 已修订（判据改为只列本计划 8 个文件；排版规则改为「每个 Section 前加一个 `## `，`(whole file)` 不加，示例块即规范输出」）→ **APPROVE**。评审备注：主树里 peer 此刻持有 `pkg/run/orchestration_llm.go(+test)`、`pkg/tool/*` 的未提交改动——执行器在隔离 worktree 从 HEAD 起步，不受影响。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`，worktree `.worktrees/exec-600-summary-budgets`，基线 `a7a84363`（drift 判据全中）；执行器提交 `511135f4`，落地前因 peer 推进 dev（`037d03a6`，与本计划零文件交集）rebase 为 **`4bda94c9`**，rebase 树上 gofmt 空、vet 0、焦点 22 PASS/0 FAIL、`./pkg/memory ./pkg/run` 全量 ok、`./pkg/architecture` ok → **ff-only 落 dev**，worktree/分支已删，未 push。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑全部 Done 判据，不采信执行器报告）：两份新文件存在、5 个常量 grep 命中、`TestConsolidationTemplatesStateTheSummaryBudgets` 在 `prompts_test.go`；两条模板 grep → 0/0，模板 diff 只有两份 consolidation（+40/−19），read_path/capture/pending_notes 零改动；`spike600` 0 残留；`git status --porcelain -- pkg/memory` 提交后干净。diff 审读：`runStage2` 的出口顺序与计划逐行一致（pass 前实测在 goroutine 启动前；每个出口经 `stopHeartbeat`；validate→复测→恰好一次修复→再 validate→终测；`heartbeatErr` 与所有权复查保留；`logSummaryBudget` 在所有权复查之后），`Instruction` 字节稳定由 `TestConsolidationPromptKeepsViolationsOutOfTheInstruction` 与既有 `TestConsolidationInstructionIsIdenticalAcrossProjects` 钉住；校验器只出节名 + 数字。
- 文档化偏差（已接受）：`instruction_test.go` 的 `artifactConsolidator` 夹具原写无标题的 `v1\n\nDurable summary.`，在新校验下会被判「需重生成」并触发一次修复，桩第二次运行撞上 `ad-hoc note already exists` 让 `TestNotesCapturedDuringConsolidationStayPending` 失败 → 给夹具摘要补了 `## User Profile` 标题并加注释，测试意图与断言未动。`SummaryViolation.Tokens` 对索引的三条违规都带索引节 token 数（实测单位），`Lines` 对核心条目是贡献节的总行数——与计划「数字 + 单位」一致。
- **Step 4 实测（11 份真实摘要，只出数字）**：本项目 5 条违规——Profile 15,381 tok（预算 700）、核心 32,069 tok（1,200）、索引 48,033 tok（400）/ 178 topic 行（60）/ 342 desc:/learnings: 行（0）；全局 1 条——核心 22,310 tok（600）；另一个大项目 5 条（Profile 1,044 / 核心 10,122 / 索引 20,607 / 103 topic / 170 详情行）；其余 8 个项目各 1–3 条（全是索引或核心小幅超限，或仅 2–26 行 desc/learnings）。这份清单就是各作用域下一次 pass 的 run context 内容。
- **后续**：存量修复在各作用域下一次 consolidation 运行时发生（`!changed` 短路保持：工作区无变化的 pass 不跑模型）；观察 `memory summary over budget` 日志的 `before/after`。渲染侧兜底由 601 实施（基线 `4bda94c9`）。
