# Plan 599: 分层召回前置——摘要按分节记账并实测真实分节 token（owner 决策 ① 的测量步）

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 08def572 -- pkg/memory/instruction.go pkg/memory/instruction_test.go pkg/memory/recall.go pkg/memory/templates/read_path.md pkg/memory/templates/consolidation_project.md pkg/memory/templates/consolidation_global.md pkg/run/memory_llm.go pkg/run/memory_llm_test.go`
> and `git status --porcelain` on the same paths. Content mismatch → STOP.

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: 584（manifest 持久化，DONE `d084d910`）、590（模板压缩，DONE `dc46455b`）、591（pending notes 预算，DONE `08def572`）、592（Spike，DONE：推荐方案 A；owner 2026-12-27 裁决见下）
- **Category**: perf / measurement
- **Planned at**: commit `08def572`（dev，2026-12-27）

## Why this matters

592 的 Spike 推荐方案 A：常驻一小块核心规则 + 项目摘要的索引节，详情按需用 `memories_search` + 行区间 `memories_read`。它的收益取决于真实摘要里"核心规则 / 索引 / 详情"的 token 比例，而 Spike 只能用合成夹具（核心 943 / 索引 125 / 详情 957 tok）。owner 2026-12-27 对 5 个待决项的裁决：

1. **core cap：先测真实分节比例再定**（本计划就是这一步）。
2. `## User Profile` **保持常驻且不设上限**（后续实施计划按此渲染，排在核心节最前）。
3. consolidation **停写 `desc:`/`learnings:` 到摘要**，摘要只留核心规则 + 索引（后续实施计划改两份 consolidation 模板）。
4. **接受**记忆相关会话多一次工具往返，带调用预算门禁（每回合 ≤ 3 次记忆工具调用、搜索载荷 ≤ 400 tok、单次读 ≤ 2,000 tok）。
5. pending notes **本轮不动**。

本计划只做两件事，不改任何模型可见行为：(a) 让摘要渲染在 manifest 行里按分节记账 token（持久化形状新增一个字段，API 不变）；(b) 用一次性、不提交的程序在 owner 的真实摘要文件上实测分节 token，只输出数字、绝不输出内容。数字出来后 owner 定 cap，再立实施计划（600）。

## Current state

全部摘录来自 `08def572`。

- `pkg/memory/instruction.go:355` `readSummaryWithManifest(root Root, scope ScopeKind, budget int) (string, *ManifestEntry, error)`：读取 `memory_summary.md`，行号前缀渲染、按预算在行边界切、缺口记为 `ManifestGap`，返回一条 `ManifestEntry`。`:167` `renderRecallSectionWithManifest` 对项目/全局各调一次。
- `pkg/memory/recall.go:183` `type ManifestEntry struct { Scope, Path, Kind, Source string; Tokens int; Excerpt string; Snapshot *RecallSnapshot; Gaps []ManifestGap }`（带 `json:` 标签）；`:195` `ManifestGap{FromLine, ToLine int}`。收集器把 `ManifestEntry` 显式映射为 API 的 `RecalledEntry`，所以 manifest 新增字段不会出现在 API（`MemoryRecall` wire shape 由 584 Step 1 钉死，不得改动）。
- 摘要文件形态由 `pkg/memory/templates/consolidation_project.md:475-690` 规定：`v1` 头、`## User Profile`、`## User preferences`（含 `### <cwd / project scope>` 子节）、`## General Tips`、`## What's in Memory`（索引节：`### <cwd / project scope>` / `### Older Memory Topics`，每 topic 带 `desc:`/`learnings:`）。`consolidation_global.md` 同形（无项目子节）。
- 预算：`ReadPathProjectTokenBudget = 1900`、`ReadPathGlobalTokenBudget = 600`（`instruction.go:22-23`）；估算器 `approxTokens` = `(bytes+3)/4`（`pkg/memory/truncate.go:53`）。截断是**中段切**：`middleLines`（`instruction.go:243-279`）返回 `headCount` 与 `tailStart`，可见集 = `lines[:headCount] ∪ lines[tailStart:]`（先 head 后 tail，`renderInjectedLines` `:284-300`）；`numberedLines`（`:225-236`）只对整篇 `TrimSpace`，行内缩进原样保留，真实摘要的 `## ` 标题都在第 0 列。
- 584 的测试 `TestInstructionManifestSummariesCarryAbsoluteLineNumbers`（`instruction_test.go:1378`）/ `…SummaryCutRecordsGap` 钉住现有 manifest 行为（夹具无标题，全文归 preamble，不检查 `Sections`）；590 的 `TestMemoryPromptTemplatesStayWithinTheirByteCeilings` 钉模板字节。收集器 `collectManifests`（`recall.go:586-625`）逐字段构造 `RecalledEntry`，`TestMemoryRecallTypesJSONShape`（`recall_test.go:103`）只查键存在——manifest 新增字段不会出现在 API。
- 真实摘要位置（已核实）：owner 的主代理 workspace root 是 `~/.forebrain/workspace`（runner 的 `StateRoot()` 即 workspace root，`pkg/run/runner.go:3886`；TUI 的 `/memories` 与本会话都经 `memory.ResolveRootsForAgent(StateRoot())` 取根）。`Roots.Scope` 把记忆根放在 `<workspaceRoot>/memories/<projects/<key>|global>`（`pkg/memory/scope.go:83-88,149`）：全局摘要在 `~/.forebrain/workspace/memories/global/memory_summary.md`；项目摘要在 `~/.forebrain/workspace/memories/projects/<ProjectKey(repo)>/memory_summary.md`（本项目 key 为 `-Users-doudou-workspace-unionj-cloud-forebrain-harness`，文件存在；另有多个其他项目的摘要可作样本）。`ResolveRootsForAgent` 只做路径计算，不创建目录、不依赖 `FOREBRAIN_HOME`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run` | exit 0 |
| Focused tests | the `-run` command in the code block below the table | ok, and the new tests actually run |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -run 'SummarySection|Manifest|MemoryInstruction' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`。）

## Scope

**In scope**:
- `pkg/memory/instruction.go`：`readSummaryWithManifest` 填充分节记账；新增 `ManifestSection` 类型与切分函数
- `pkg/memory/recall.go`：`ManifestEntry` 新增 `Sections []ManifestSection` 字段（仅 manifest 行；API 不变）
- `pkg/memory/instruction_test.go`：分节记账测试
- 一次性测量程序：放在 `pkg/memory/zz_section_measure_test.go`（带 `//go:build spike592` 构建标签，**运行后删除，不提交**）

**Out of scope**:
- 任何模型可见行为：提示词文本、预算数值、渲染顺序、API wire shape、UI。
- consolidation 模板措辞、`desc:`/`learnings:` 停写、索引路由、调用预算门禁、User Profile 常驻规则——全部属于后续实施计划 600。
- pending notes。

## Steps

### Step 1: Split a summary into sections and account tokens per section

- 在 `pkg/memory/instruction.go` 新增：
  ```go
  // ManifestSection is one summary section's token account: heading text
  // without the leading "## ", estimated tokens of its lines as rendered
  // (unprefixed), and how many of its lines the budget kept.
  type ManifestSection struct { Name string; Tokens int; Lines int }
  func splitSummarySections(lines []string) []summarySection // heading → body lines
  ```
  规则：输入行取自 `numberedLines` 的输出（整篇首尾已裁剪、行内缩进原样——**不要**对每行再 TrimSpace，只有第 0 列的 `## ` 才是节标题）；以 `## ` 开头的行开启新节（节名 = 去掉 `## ` 并 `TrimSpace`）；第一个 `## ` 之前的所有行归入名为 `preamble` 的节；`### ` 子节与正文行都归属当前 `## ` 节；节名保留原文大小写；**标题行本身计入该节**的行数与 token。
- `readSummaryWithManifest` 在按预算切**之前**对全文各行做分节；然后只对**可见行**（head 与 tail 的并集）累计每节的 `approxTokens`（按未加前缀的行文本）与可见行数；把结果写入 `ManifestEntry.Sections`（顺序 = 文件顺序；`Lines` = 该节可见行数，**标题行计入本节**；没有任何可见行的节不出现在切片里）。`Sections` 保持 manifest 的语义——"模型实际看到的"——所以它记的是可见行；整份摘要的三层切分由 Step 2 的测量程序用同一个切分函数对全文计算。分节记账不改变渲染文本、行号、缺口与 `Tokens`（`Tokens` 仍是整条可见内容的估算）。
- `ManifestEntry` 新增 `Sections []ManifestSection \`json:"sections,omitempty"\``；不新增其他字段；收集器的 `RecalledEntry` 映射不动（API 不变）。

**Verify**: 新增 `TestSummarySectionAccountingSplitsHeadingsAndPreamble`（含 preamble、四个 `## ` 节、`### ` 子节归属、大小写保留、标题行计入本节）、`TestSummarySectionAccountingCountsVisibleHeadAndTail`（预算切在第三节中间：前两节 `Lines` 等于各自全文行数；缺口所在节 `Lines` < 全文；**最后一节经 tail 也可见，`0 < Lines` < 全文**；并断言 `Σ Lines == headCount + (len(lines) - tailStart)`）、`TestManifestSectionsFieldStaysOutOfTheAPI`（`Collect` 返回的 `MemoryRecall` 序列化后不含 `"sections"` 键；该测试写在 `pkg/memory/instruction_test.go`，复用同包夹具 `newRecallFixture`/`freezeManifest`（`recall_test.go:20-79`，同包跨文件可见），不改 `recall_test.go`）；既有 `TestInstructionManifestSummariesCarryAbsoluteLineNumbers`、`…SummaryCutRecordsGap` 与 `TestMemoryRecallTypesJSONShape` 不改且绿。

### Step 2: Measure the owner's real summaries (numbers only, nothing committed)

- 新建 `pkg/memory/zz_section_measure_test.go`，首行 `//go:build spike592`，一个测试 `TestMeasureRealSummarySections`（文件与 `pkg/memory` 同包，调用**不带** `memory.` 前缀）：`roots, err := ResolveRootsForAgent("/Users/doudou/.forebrain/workspace")`（owner 的主代理 workspace root，见 Current state；若该目录不存在，取环境变量 `FOREBRAIN_MEASURE_WORKSPACE`，两者都没有则 `t.Skip` 并报告）；全局根 = `roots.Scope(GlobalScope())`；本项目根：`scope, ok := ProjectScope(ProjectKey("/Users/doudou/workspace/unionj-cloud/forebrain-harness")); if !ok { t.Fatal(...) }; root := roots.Scope(scope)`（`ProjectScope` 返回两个值，`scope.go:56-62`）；此外再遍历 `<workspace>/memories/projects/*/memory_summary.md` 把 owner 其他项目的摘要也作为样本。对每个文件做两张账：**(A) 全文账**——对全部行调用 Step 1 的切分函数并累计每节行数/token（这才是 592 要的核心/索引/详情三层切分）；**(B) 可见账**——取 `readSummaryWithManifest` 返回的 `Sections`（当前预算下模型实际看到的）。**只打印**：每个文件的字节数、总行数、每节 `Name / full lines / full tokens / visible lines / visible tokens`、head/tail 行数与缺口区间，以及全部项目样本的汇总——**先报样本量 n、每个文件的字节数与总 token，再报 min / p50 / p90 / max 四个分位**（核心节合计 token、索引节 token、全文总 token 各一组；**全局摘要没有 `## What's in Memory`，索引节记为 0 行/0 token，属正常**）。注意：真实摘要远大于合成夹具（本项目摘要约 382 KB；冷读复算其全文账约为 User Profile 15.4k / User preferences 17.9k / General Tips 14.2k / What's in Memory 48.0k tok），所以报告必须同时给出"按文件"的明细与分位，并注明样本量小（当前约 n=10 个项目摘要）、仅作量级参考。程序不得打印、复制或写出任何摘要正文、文件内容或用户数据——错误信息也不得引用文件行（解析失败只打印行号，不带文本）；测试断言仅为"全局摘要与至少一个项目摘要存在且可解析"。
- **该文件存在期间不得运行 `./pkg/architecture` 或任何全量测试**（文件名 3 个下划线且无配对生产文件，会让架构守卫误红）。创建→运行→删除在**同一次 shell 调用**里完成（`cat > … && go test … ; rm -f …`），运行命令：
  ```
  FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5,spike592 ./pkg/memory -run 'TestMeasureRealSummarySections' -count=1 -v
  ```
  把输出原样记入报告（数字表格）。`FOREBRAIN_HOME` 的 scratch 值不影响 `ResolveRootsForAgent`（它只做路径计算）。
- 运行后文件已删除；`git status --porcelain -- pkg/` 只列 Step 1 的三个文件。

**Verify**: 测试输出包含全局摘要与全部项目摘要的两张账与汇总；`ls pkg/memory/zz_section_measure_test.go` → No such file；`grep -rn "spike592" pkg/memory/ | wc -l` → 0。

### Step 3: Report and stop

报告里给出：全部文件的全文账与可见账两张表、以及项目样本汇总；**用全文账**计算核心节（`User Profile` + `User preferences` + `General Tips` + `preamble`）合计 token 的 min/p50/p90/max（带样本量 n）、索引节（`What's in Memory`）token 的 min/p50/p90/max、全文总 token 分布、详情行占比，并明确标注样本量小、仅作量级参考，并给出"若把 cap 定为 X 会保留多少"的三档换算（X = 核心合计 p90、400、核心合计 p50 的 60%）；可见账只作为"今天模型实际看到多少"的对照列。**不要**在本计划里实施 cap 或改提示词——那是 600。

## Test plan

- Step 1 的三个新测试 + 既有 manifest/JSON 形状测试不改且绿。
- Step 2 的测量程序只打印数字；创建→运行→删除在同一次 shell 调用内完成，期间不跑 `./pkg/architecture` 或全量测试。

## Done criteria

- [ ] `grep -n "Sections \[\]ManifestSection" pkg/memory/recall.go` → 1 命中；`go test ./pkg/memory -run 'SummarySection|Manifest' -count=1 -v` → 三个新测试与既有 manifest 测试全 PASS；`TestMemoryRecallTypesJSONShape` 不变且绿。
- [ ] 报告含全局摘要与全部项目摘要的全文账/可见账两张表与汇总（数字），且 `ls pkg/memory/zz_section_measure_test.go` → 不存在；`grep -rn "spike592" pkg/memory/ | wc -l` → 0；`git status --porcelain -- pkg/` 只列 `instruction.go`、`recall.go`、`instruction_test.go`。
- [ ] 模型可见文本未变：`git diff 08def572 -- pkg/memory/templates` → 空；`TestMemoryInstructionStaysByteStableWithinASession`、590 的字节守卫、591 的 `TestPendingNotesBudget*` 全绿。
- [ ] `gofmt` 空；`go vet` exit 0；`./pkg/memory ./pkg/run` 全量 ok（测量文件删除后，再跑一次 `./pkg/architecture` → ok）；`git status --porcelain` 无 Scope 外文件。

## STOP conditions

- 全局摘要或任何项目摘要的文件不存在：跳过该文件并报告；所有文件都无法按第 0 列的 `## ` 分节（一个标题都没有）：报告文件字节与行数后停止，不要猜分节。某一份摘要没有 `## What's in Memory` 不是 STOP（全局摘要本就没有该节）。
- 任何测量步骤会打印或复制摘要正文、其他文件内容或用户数据：停止，改为只报数字。
- 分节记账需要改动 API wire shape（`MemoryRecall`/`RecalledEntry`）或渲染文本：停止——本计划不允许。
- 同一验证在修正一次后第二次仍失败：停止并上报两次输出。

## Maintenance notes

- `Sections` 是 manifest 行的内部记账字段，供 600 的 cap 调参与后续审计使用；不要把它加进 API。
- 测量数字只反映测量当天 owner 的真实摘要；后续 consolidation 改模板后需重测。

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（deepseek/DeepSeek-Flash 冷读，基线 `08def572`）：REVISE，P599-01/02 BLOCKER（真实摘要根在 `~/.forebrain/workspace` 而非仓库路径——派发前已先行修正；`middleLines` 是中段切，只记可见行量不出整份摘要的三层比例）；P599-03/04 MAJOR（最后一节经 tail 必可见、原断言不可能通过；测量文件名触发架构守卫）；P599-05…09 MINOR（STOP 口径、切分行处理、测试放置与夹具、grep 形式、行号锚点）。全部修订：测量改为全文账 + 可见账两列，Step 3 用全文账。
- 第 2 轮：P599-01…09 CLOSED；新增 P599-10/11 MINOR（同包调用勿带 `memory.` 前缀且 `ProjectScope` 为双返回值；样本量 n≈10 须报 n 与四个分位）→ 已修订 → **APPROVE**。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`，worktree `.worktrees/exec-599-section-accounting`，基线 `08def572`（drift 判据全中）；提交 `73800b91`（3 文件 +293/−9），**ff-only 落 dev**，worktree/分支已删，未 push。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑全部 Done 判据，不采信执行器报告）：`grep "Sections \[\]ManifestSection" recall.go` → 1；三个新测试与既有 manifest/JSON 形状/590 字节守卫/591 pending 预算/会话字节稳定测试全 PASS；`./pkg/memory ./pkg/run` 全量 ok（4.6s / 74.0s）、`./pkg/architecture` ok；gofmt 空、vet 0；`git diff 08def572 -- pkg/memory/templates` 空；测量文件不存在、`spike592` 0 命中；scope 仅 `instruction.go`/`recall.go`/`instruction_test.go`。主树落地后门禁：build ok、vet 0、memory/run/architecture ok。
- 文档化偏差（已接受）：`ManifestSection` 带 `json:"name"/"tokens"/"lines"`（与同文件 `ManifestGap` 一致）；`summarySection` 带 `start` 索引——可见行按原始下标归属，避免"标题落在缺口里"的节被误归上一节（10 个样本中 7 个存在这种切口）。

### 实测结果（2026-12-27；n=1 全局 + 10 份项目摘要，另 16 个项目目录无摘要已跳过；样本量小，仅作量级参考）

全文账（tok ≈ bytes/4）与今天模型实际看到的可见账（项目预算 1900 / 全局 600）：

| 摘要 | 全文 tok | 可见 tok | User Profile | User preferences | General Tips | What's in Memory |
|---|---:|---:|---|---|---|---|
| global | 22,392 | 590 | 82（7 行） | **20,857（919 行，93.1%）** | 1,452（70 行） | 无此节 |
| this-project | 95,483 | 2,067 | **15,381（81 行）** | 17,904（161 行） | 14,164（84 行） | 48,033（662 行） |
| projects[10] | 31,773 | 1,944 | 1,044 | 4,852 | 5,269 | 20,607 |
| 其余 8 份 | 590–4,355 | 590–1,957 | 131–291 | 96–790 | 117–973 | 229–2,477 |

项目样本分位（全文账，n=10，nearest-rank）：核心合计（preamble+Profile+prefs+Tips）min 362 / **p50 1,210** / p90 11,166 / max 47,450；索引 min 229 / **p50 945** / p90 20,607 / max 48,033；全文 590 / 2,155 / 31,773 / 95,483。

事实（供 600）：

1. **今天的可见账对本项目几乎无用**：2,067 tok = User Profile 头 9 行（1,117）+ 索引尾 13 行（949），`User preferences` 与 `General Tips` 可见 **0 行**；全局可见 590 tok 中 229 来自 919 行偏好节的 13 行。
2. **没有独立的"详情"节**：11 份摘要只有模板那几个 `## ` 节，详情（`desc:`/`learnings:`）全部写在 `## What's in Memory` 内——本项目索引 662 行中 342 行是详情行（27.7k tok），仅标题行仍有 320 行 / 20.3k tok（tech lead 以 awk 复核，只出数字）。决策 ③ 停写后索引仍是万级 token，600 的模板改动需同时给索引体量约束。
3. 全局摘要 93% 是 `## User preferences`；本项目 `User Profile` 81 行 15.4k tok 远超模板「≤350 words」——是 consolidation 写入质量问题，渲染侧只能封顶，根治靠模板。
4. 真实 `MEMORY.md` 的 7 行搜索命中窗口（`searchContextLines=3`，tech lead awk 实测 10 个项目）：p50 130–235 tok、p90 190–520 tok、最大 1,397 tok → TopK=5 的一次搜索实际 ≈ 750–1,350 tok，是 592 合成夹具 336 tok 的 2–3 倍；决策 ④ 的「搜索载荷 ≤ 400 tok」需按真实数据落实为按预算丢排名最低的命中。
