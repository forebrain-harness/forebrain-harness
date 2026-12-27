# Plan 592: 自动记忆召回分层化设计/Spike（核心摘要 + 索引 + 按需读取）

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: This is a **design/spike plan**, not an
> implementation plan. Do not edit production source code. Produce the
> evidence and design decision requested below, fill the "Spike findings"
> section of this file, and stop. If anything in "STOP conditions" occurs,
> report instead of guessing.
>
> **Drift check (run first)**: the dependencies are expected to have changed
> these files, so this check verifies they landed rather than that nothing
> moved. Record the dev tip you run on as `<BASELINE>`. Each line must hold:
> `grep -n "PendingNotesTokenBudget = 800" pkg/memory/instruction.go` (plan 591);
> `grep -n "maxPendingNotes *= *12" pkg/memory/instruction.go` (plan 591; the alignment spaces around `=` changed when 591 landed — use the regex form);
> `grep -n "report_memory_citations" pkg/memory/instruction.go` (plan 583 — the
> tool-call rule lives in `readPathToolGuidance`, not in `read_path.md`);
> `grep -n "MemoryCitationToolName" pkg/memory/citations.go` (plan 583);
> `grep -n "ListSessionPromptStateByPrefix" pkg/state/session_store.go` (plan 584);
> `grep -c "json:" pkg/memory/recall.go` → ≥ 1 (plan 584, whose implementation
> file name is fixed; its tests are matched by name, not by file);
> `wc -c pkg/memory/templates/read_path.md pkg/memory/templates/capture.md pkg/memory/templates/pending_notes.md`
> → total < 6,989 (plan 590's compression landed; its byte guard is in
> `pkg/memory/instruction_test.go`); `git status --porcelain -- pkg/memory pkg/run/memory_llm.go pkg/state` → clean.
> Any failed line → STOP: the baseline would be measured on a tree that lacks a
> dependency (never record a baseline on such a tree).

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW/MED
- **Depends on**: `plans/583-structured-memory-citation-tool.md`,
  `plans/584-memory-recall-collector.md`,
  `plans/590-memory-prompt-scaffolding-slimming.md`,
  `plans/591-pending-notes-governance.md` (591 changes the pending-note budget
  constants this plan measures against; run 592 after 591, not beside it)
- **Category**: direction / design
- **Planned at**: commit `08def572`（dev，2026-12-27；583/584/590/591 已落地，`<BASELINE>` = `08def572`）

## Why this matters

Owner-selected optimization direction 3: current recall injection is
unconditional and fixed-budget regardless of task relevance:

- project `memory_summary.md` up to 1,900 tokens, global summary up to 600,
  pending notes up to 800 / 12 notes (plan 591's converged budget; 1,200 / 20
  before it) are injected into every eligible session/prefix
  (`pkg/memory/instruction.go:22-29`, `RenderTurnInstruction`);
- summary content is injected before the model knows whether the request is
  relevant;
- `MiddleTokens` blindly cuts the middle when over budget
  (`pkg/memory/truncate.go`), not by relevance.

The owner wants a design/spike first: keep a small always-on core, turn the
project summary into a compact index and fetch details via
`memories_search` / `memories_read`. This is the largest potential token saving
but changes consolidation output, prompt/citation rules, retrieval latency and
reliability, so no implementation should be written before the trade-offs and
measurements are settled.

## Current state

- `pkg/memory/instruction.go`: `RenderTurnInstruction` renders recall
  (`readSummary` project/global budgets) + `renderPendingNotesSection` (800
  tokens / 12 notes after plan 591; measure the constants in the tree you
  run on and record them) + `renderCaptureSection`; `readSummary` and pending notes
  use `MiddleTokens` (`pkg/memory/truncate.go`) for budget truncation.
- `pkg/run/memory_llm.go`: per-session instruction is frozen once for prefix
  caching (`instructionForSession` / `byVariant`), injected as a developer
  message; plan 583 replaces citation tags with a visible structured tool and
  plan 584 exposes actual recalled/cited usage via a collector/API.
- `pkg/memory/pipeline.go`: consolidation pass produces `memory_summary.md` /
  `MEMORY.md` and marks consolidation start; `pkg/memory/templates/*` hold the
  consolidation prompts (`consolidation_project.md` ~54KB,
  `consolidation_global.md` ~7.5KB).
- Memory tools `memories_read` / `memories_search` are in
  `pkg/tool/session_tools.go`; `pkg/memory/backend.go` implements scoped reads
  and FTS search; `memories_list` returns paths only and is not a recall entry.
- Plan 590 reduces static scaffolding; plan 591 dedupes/bounds pending notes;
  this spike measures what remains after those.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Measure template sizes | `wc -c pkg/memory/templates/read_path.md pkg/memory/templates/capture.md pkg/memory/templates/pending_notes.md` | baseline recorded |
| Run focused memory/run tests if needed | the `-run` command in the code block below the table (a table cell cannot hold an unescaped pipe) | ok with at least one test actually run (read-only evidence; do not change code) |
| Check production paths untouched | `git status --porcelain -- pkg cmd frontend editors ai-elements-vue third_party` | empty |
| Check this plan is the only plans/ change you made | `git status --porcelain -- plans/592-tiered-auto-memory-recall-design.md` | this file only (other pre-existing `plans/` changes are not yours; do not touch them) |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -run 'Instruction|Pipeline' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`，写成 `\|` 是字面竖线，一个测试都不跑却报 ok。）

## Scope

**In scope**:
- Read-only analysis of the files above, consolidation prompt outputs and tests.
- Using temporary/scratch fixtures outside the repo (or read-only in `/tmp`) for
  token-size and retrieval-latency estimates; do not commit scratch files.
- Filling the `## Spike findings` section at the bottom of this plan with a
  concrete recommendation and implementation outline.

**Out of scope**:
- Production source edits, new migrations, or running implementation changes in
  this spike.
- Changing memory budgets/consolidation prompts/tool behavior directly.
- Old-session migration/backfill.
- Building the actual tiered implementation plan (follow-up after owner approves
  this spike's recommendation).

## Steps

### Step 1: Establish measured baseline

The starting point is the tree after plans 583, 584, 590 and 591 have all
landed (they are dependencies, not options; record the commit you measured):

1. Compute the static scaffolding size and the max content budget:
   read_path/capture/pending templates + project 1900 + global 600 + pending
   800 (the measured `PendingNotesTokenBudget`); report exact measured bytes
   and approximate tokens (4 bytes/token).
2. Build two synthetic temp memory stores (no real memory content):
   - empty store with capture on;
   - max-ish store: 1900-token project summary, 600-token global summary,
     pending notes filled to the measured `PendingNotesTokenBudget` (800) across
     `maxPendingNotes` (12) notes.
   Invoke `RenderTurnInstruction` from a throwaway test file placed
   **inside `pkg/memory`** (a bare file under `/tmp` cannot resolve the module's
   packages) and delete it before you stop; build the fixtures the way
   `pkg/memory/instruction_test.go:23-57` does (`newInstructionRoots` /
   `writeSummary` / `writeNote`: summaries at `MemoryRoot/memory_summary.md`,
   notes written through the note path under `extensions/ad_hoc/notes` with an
   mtime later than `lastConsolidationStart`), so two executors measure the same
   store layout; do not commit production code. Record rendered bytes/tokens and
   the section breakdown.
3. Identify how much of the filled content is likely high-signal vs
   reference detail (summary headings vs examples/rollout details) using only
   synthetic data; do not inspect user's real memory content.

**Output**: a table with empty/filled baseline bytes, estimated tokens and
component budgets.

### Step 2: Define and compare 3 candidate designs

Describe and compare at least these options, using the planned structured
citation tool (583) and collector (584) as the measurement/behavior baseline:

- **Option A — Core + project index + on-demand details**:
  - always-on: tiny global preference block (prefix capped, e.g. ≤600 tokens)
    + project core rules (short bullets, target cap) + short pending-note list;
  - project detail becomes compact index/headings (paths/section titles) in the
    injected block; model calls `memories_search` / `memories_read` for details;
  - define who produces the core/index (consolidation prompt output new file or
    section of `memory_summary.md`), format/limits, how citations remain
    precise, and how pending notes interact.
- **Option B — Section-aware compressed summary**:
  - keep summary injection but compress/prune by sections/importance and lower
    budgets; no mandatory retrieval call; easiest rollout.
  - define ranking/format changes and why it does/doesn't reduce waste enough.
- **Option C — Hybrid/adaptive**:
  - keep small core+index always-on; optionally inject a fuller summary only for
    task types that need it, or let session/config choose;
  - assess false-negative risk, extra mode/config complexity and when it is
    worth it.

For each option estimate:
- tokens saved per empty/normal/max session (use Step 1 math and state
  assumptions);
- retrieval latency/tool-call cost and risk of missing relevant memory;
- consolidation changes and migration/backward-compatibility implications for
  existing memory files/sessions (remember owner ruling: no old-session
  migration for recall history; state what this means for summary format
  changes);
- UI impact (recall entry/tool card/reference highlighting) and implementation
  effort (S/M/L) with exact file areas likely touched.

### Step 3: Define evaluation gates for a future implementation

Specify measurable acceptance criteria for whichever option is recommended:
- per-source/per-entry token & citation metrics from plan 584 collector (e.g.
  overall and `Brought in automatically` cited ratio; do not put session totals
  in the UI);
- token budget ceilings for empty/filled fixtures;
- retrieval latency and max tool-call count per memory pass;
- fallback behavior when memory index/search misses or provider lacks caching;
- rollback/switch strategy (config flag or code revert) and what data format
  must remain readable.

### Step 4: Fill Spike findings and stop

Append the measured baseline, option comparison, recommendation (one option),
open decisions requiring owner input, and a brief follow-up implementation-plan
outline to `## Spike findings` below. Do not implement production changes.
If the evidence cannot support a recommendation, say so and list the exact
additional measurements needed.

## Test plan

- No production tests required for this spike.
- Commands used for measurement must be read-only/scratch and reproducible in
  `/tmp`; do not add production test files unless they are deleted before
  stopping.
- Do not modify real memory files or session databases.

## Done criteria

- [ ] Baseline table recorded with measured bytes/tokens for empty and filled
      synthetic stores.
- [ ] Options A/B/C compared with token savings, latency/recall risk,
      consolidation/format impact, UI impact and effort.
- [ ] Evaluation gates and recommendation written under `## Spike findings`.
- [ ] `git status --porcelain -- pkg cmd frontend editors ai-elements-vue third_party` → empty (no production source changes, no scratch files); `git status --porcelain -- plans/592-tiered-auto-memory-recall-design.md` → this plan file only.

## STOP conditions

- Any drift-check line fails (583/584/590/591 artefact missing): STOP; never
  record a baseline on a tree that lacks a dependency.
- A candidate design requires changing consolidation output in a way that cannot
  be described without designing a new schema/migration; document the blocker
  and stop.
- Any measurement would require reading real user memory content or writing real
  state; stop and use synthetic fixtures only.

## Spike findings

_(Executor fills this section. Keep it concise: baseline table, option
comparison, recommendation, open owner decisions, follow-up plan outline.)_

### Measured baseline (`08def572`; synthetic fixtures in `pkg/memory`, harness deleted; ~4 B/token)

Drift check: all 8 lines held (591 `PendingNotesTokenBudget = 800` @instruction.go:32 and `maxPendingNotes = 12` @:35; 583 `report_memory_citations` in `readPathToolGuidance` @:74 and `MemoryCitationToolName` @citations.go:19; 584 `ListSessionPromptStateByPrefix` @session_store.go:4234 and `json:` ×62 in `recall.go`; 590 templates 2,136+2,426+271 = 4,833 B). Focused run
`go test ./pkg/memory ./pkg/run -run 'Instruction|Pipeline'` → 52 RUN/PASS lines, no failure.

Fixtures (both use `newInstructionRoots`/`writeSummary`/`writeNote`; project memory root only):
**empty** = no summary, no notes, `Recall+Capture+MemoryTools`. **filled** = project `memory_summary.md` 8,098 B written in the consolidation template's own shape (`v1` / `## User Profile` / `## User preferences` / `## General Tips` / `## What's in Memory` with `#### day` + topic `desc:`/`learnings:`), global `memory_summary.md` 2,347 B, 12 pending notes via `AddAdHocNote` with mtimes after the consolidation stamp.

| Component (rendered instruction) | bytes | ~tokens |
|---|---:|---:|
| `templates/read_path.md` / `capture.md` / `pending_notes.md` | 2,136 / 2,426 / 271 | 534 / 607 / 68 |
| budgets in the tree: project / global / pending / notes | — | 1900 / 600 / 800 / 12 |
| **EMPTY** store, recall+capture+tools (whole instruction) | 2,812 | 703 |
| EMPTY store without dedicated memory tools | 3,036 | 759 |
| **FILLED** instruction total | 20,805 | 5,202 |
| ├ capture section | 2,812 | 703 |
| ├ read_path scaffolding + `### Project memory` / `### Global preferences` headers | 3,149 | 788 |
| ├ injected project summary (budget 1900, 89 lines, 1 gap) | 7,982 | 1,902 |
| ├ injected global summary (budget 600, 31 lines, 0 gaps) | 2,461 | 587 |
| └ pending-notes section (12 notes) | 4,408 | 1,102 |
| pending-notes bodies vs their headers (`### <path>` ×12 + section intro) | 3,132 / 1,276 | 783 / 319 |
| `RenderTurnInstructionWithManifest`, filled store | — | 239 µs/op (n=300) |

Injected blocks carry the `NN| ` line prefix (glue overhead measured: the global block is *larger* than its 2,347 B file at 2,461 B).

**Tier split of the filled synthetic summary** (modelled fixture, not real content): core rule bullets 3,769 B / 943 tok (47%), `## What's in Memory` topic titles 500 B / 125 tok (6%), `desc:`/`learnings:` detail 3,829 B / 957 tok (47%). Overflow fixture (60 topics, raw 29,448 B): injected 7,981 B — 27% kept, tiers core 943 / titles 750 / detail 5,670.

**Budget sweep, same project file, today's `MiddleTokens` line-boundary cut** (Option B is just this): 1900→1,902 tok / 89 lines; 1500→1,501 / 64; 1200→1,176 / 50; 900→885 / 39; 600→606 / 29. Global: 600→587 / 31; 400→395 / 23; 300→299 / 19. The cut is positional, never by section or relevance.

**Retrieval cost** (35-file / 102,726 B synthetic corpus: 29,560 B `MEMORY.md` with 20 task groups, 20 rollout summaries, 1 skill, summary, 12 notes):

| Operation | payload | tokens | latency |
|---|---:|---:|---:|
| `Backend.Search` TopK=5 (default `memorySearchDefaultTopK=5`) | 1,342 B | 336 (≈67/hit) | 1.01 ms median, p90 1.19, max 1.21 (n=30, warm); 4.97 ms cold incl. index sync |
| `Backend.Read` whole `MEMORY.md` (`DefaultReadMaxTokens=20,000`) | 29,560 B | 7,390 | 24 µs |
| `Backend.Read` 25 lines from an offset | 1,477 B | 370 | 18 µs |
| index of the 20 `# Task Group:` headings | 440 B | 110 | — |

Local I/O is free; the real consult cost is tokens (336 search-only, ~706 search+line-read, 7,390 for a whole-file read) plus one extra model round trip per tool call (not measured — estimate: hundreds of ms to seconds, a few hundred tokens of model output).

### Option comparison (per-session cost of the frozen instruction; savings are per session and recur per turn as cached prefix)

| Option | empty | filled (synthetic) | Δ | retrieval risk / cost | consolidation & compat | UI | effort |
|---|---:|---:|---:|---|---|---|---|
| **today** | 703 | 5,202 | — | n/a | n/a | n/a | — |
| **A** core+index injected, detail on demand (core = today's non-index sections 1,068 tok) | 703 | 4,278 | −923 tok (−17.7%) | search 336/consult; +1 round trip; the index must keep routing keywords or recall silently drops | `memory_summary.md` keeps `v1` + the same 4 sections; render-side section split only → **no schema change, no migration**; existing files/sessions render and freeze unchanged | none: injected entry still `kind=summary` (one manifest entry per path, gaps for skipped sections); read/search details already land as `kind=file`, `source=read|search` and the surfaces group by `source` (`pkg/tui/recall_panel.go:332`, `MemoryRecallPopover.vue:226`) | M |
| **A-tight** same, core capped at 400 tok | 703 | 3,733 | −1,469 tok (−28%) | same, higher miss risk | same | same | M |
| **A index-only** (index 125 + 100-tok rule block) | 703 | 3,433 | −1,769 tok (−34%) | highest miss risk | same | same | M |
| **B** section-aware compression, no retrieval: budgets 1200/400 | 703 | 4,245 | −957 tok (−18%) | none added; nothing new to miss (dropped lines stay searchable) | prompt guidance only | none | S |
| **B** budgets 900/300 | 703 | 3,844 | −1,358 tok (−26%) | same | same | same | S |
| **C** adaptive (A always, fuller summary per task type/config) | 703 | A…B range | ≤−1,769 | adds a false-negative mode + a config surface to test; no evidence yet that task type predicts need | adds config plumbing (`pkg/config` memories block) | a new mode indicator if exposed | L |

Math: bytes are measured, totals are sums of the measured components; the tier split comes from the synthetic fixture, so A's numbers inherit that assumption. Net per session ≈ saving − (sessions consulting) × (calls per consult) × consult cost: A-tight with one search per consulting session is positive even at p=1 (+1,133 tok); A (untightened) is +587 at p=1,k=1 search-only, and goes negative at k=2 search+read. **A whole-file `MEMORY.md` read (7,390 tok) costs 4× the entire injected project summary** — the design must route to line-ranged reads, never "read MEMORY.md".

### Recommendation

**Option A, staged, with B's section budgets as the mechanism (one code change).** The consolidation template already asks for exactly this split (`## User Profile`/`## User preferences`/`## General Tips` as the actionable payload, `## What's in Memory` as "a dense routing/index layer" pointing into `MEMORY.md`), so no new file, schema or migration is needed: render the summary by section in `pkg/memory/instruction.go`, cap the core sections and the index separately, and let the index bullets route to `memories_search` / line-ranged `memories_read` whose results already arrive as recalled+cited `kind=file` entries.

Why not B alone: it saves a similar amount today but by blind line cuts (1,176 tok at budget 1200 drops 39 of 89 lines with one gap) and cannot shrink further without deleting content the model may need. Why not C yet: it adds a config mode and a new false-negative path before A's miss rate is even measurable.

Honest limits of this spike: the tier split is my synthetic fixture. If real summaries are mostly core rules and little detail, A buys ≈5% and B is the right call; that question is settled by measuring per-section tokens on real sessions, not by guessing.

### Evaluation gates for the follow-up implementation

1. **Token ceilings (fixtures, measured today as the baseline).** Empty store ≤ 2,812 B / 703 tok (never regrows; `captureCeiling=2620`, `templateCeiling=4892` in `TestMemoryPromptTemplatesStayWithinTheirByteCeilings` stay). Filled synthetic ≤ 15,200 B / 3,800 tok (A-tight). Pending-notes header overhead ≤ 400 tok (today 319). `TestMemoryInstructionStaysByteStableWithinASession` stays green (the instruction is still frozen once per session).
2. **Manifest/collector.** One manifest entry per summary path (the collector merges on `scope|path`, `mergeRecalled` in `recall.go:512`), so the section split must express skipped sections as additional `ManifestGap`s, not as extra entries. Proof: a unit test asserting a section-capped summary renders with ≥1 gap, one entry for `memory_summary.md`, and manifest `Tokens` equal to the visible lines.
3. **Cited-ratio gate (584 collector).** Capture per-source cited ratio before/after on the same session set: `source=injected` cited % must not fall by more than the token saving justifies, and the combined injected+read cited share must not fall below baseline. Ratios only — no session totals in any surface.
4. **Retrieval budget.** ≤ 3 memory tool calls per turn (1 search + ≤ 2 line-ranged reads); search payload ≤ 400 tok (measured 336 for TopK=5); no single `memories_read` above 2,000 tok (forces line-ranged reads); warm search ≤ 10 ms and cold ≤ 100 ms on a ~100 KB store (measured 1.0 / 5.0 ms).
5. **Fallback.** A store with no summary renders no recall section today — the change must keep that (empty instruction = capture only, 703 tok). A store with a summary but no `## What's in Memory` section, or an FS without the FTS index (`memories_search` returns "memory search index unavailable"), must still inject the core sections and must never fail the render; missing index ⇒ fall back to today's whole-summary render.
6. **Rollback.** Render-side only, so rollback is one config flag in `pkg/config`'s memories block (or reverting the section-budget constants) — no data change, no migration: `memory_summary.md` stays `v1` and byte-identical, so old and new builds both read it and frozen sessions are untouched.

### Open owner decisions

1. **Core cap.** 943 tok (today's whole non-index content) → −923 tok/session; 400 tok → −1,469; index-only → −1,769. Needs the real per-section split first (measure, via the manifest, the per-section tokens of existing summaries — read-only, no content inspection by an agent).
2. **Does `## User Profile` stay always-on?** It is the largest free-form section (template: ≤350 words) and the most task-independent — arguably the worst candidate for retrieval, but the biggest token slice after the index.
3. **Should the consolidation prompt stop writing `desc:`/`learnings:` into the summary** (keep them only in `MEMORY.md`)? That is the single biggest lever (47% of a filled synthetic summary, 77% of the overflow case) and it is a prompt-wording change, not a schema change.
4. **Accept one extra tool round trip on memory-relevant sessions?** (LLM latency/cost not measured here; local I/O is negligible.)
5. **Pending notes** stay as they are in this design (measured 1,102 tok: 783 bodies + 319 headers); the same tiering question applies later, not in this plan.

### Follow-up implementation-plan outline (after the owner picks the core cap)

1. `pkg/memory/instruction.go`: split `readSummaryWithManifest` into section-aware rendering (core sections → index section), per-section budget constants next to `ReadPathProjectTokenBudget`/`ReadPathGlobalTokenBudget`, one manifest entry per path with gap list, `Tokens` = visible total. Keep `MiddleTokens` behaviour inside a section.
2. `pkg/memory/templates/read_path.md`: replace "already provided below" with the index rule (the index routes; open blocks with `memories_search`, then a line-ranged `memories_read`; cite lines from what was read). Stay under the existing byte ceilings.
3. `pkg/memory/templates/consolidation_project.md` (+ `consolidation_global.md`): state the per-section caps the renderer enforces so consolidation stops writing detail into the summary; `v1` and the four sections unchanged.
4. `pkg/memory/instruction_test.go`: section caps, gaps, single-entry-per-path manifest, byte ceilings; extend `TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets` with a section order/cap assertion.
5. Verification: the fixture ceilings above, the focused `./pkg/memory ./pkg/run` suites, and one real TUI/web session run to confirm the recall popover groups the injected index apart from the read/search detail entries.


## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `c69bd1e8`）：REVISE，P592-1 BLOCKER（drift check 去 `read_path.md` 找 `report_memory_citations`，而 583 恰恰把它移出模板——健康树上必假红）；P592-2/3/4/5 MAJOR（只验 591 不验 584/590、`-run 'Instruction\|Pipeline'` 零测试假绿、STOP-1 允许在缺依赖的树上记基线且与 Step 1 矛盾、全树 `git status` 判据在真实工作区不可满足）；P592-6 MINOR（夹具构建方法与 /tmp 裸测试不可解析模块包）。全部修订。
- 第 2 轮：P592-1…6 CLOSED；新增 P592-7 MAJOR（584 工件 grep 指向 584 未钉死的 `recall_test.go`）→ 改为 `grep -c "json:" pkg/memory/recall.go`。
- 第 3 轮：P592-7 CLOSED，无新发现 → **APPROVE**。派发前置：583/584/590/591 全部落地后，以该 dev 尖为 `<BASELINE>`；本计划不改生产代码。

## Implementation Status（2026-12-27，execute — spike）

- 执行器 `deepseek/DeepSeek-Flash@max`，worktree `.worktrees/exec-592-tiered-recall-spike`，基线 `08def572`（8 条 drift 判据全中）；无提交、无生产代码改动（worktree 生产路径 `git status` 为空，一次性测量测试文件已删），产物=本文件新增的 `## Spike findings`（+88 行，主检出文件已同步；`plans/` 按惯例不提交）。
- 评审 **APPROVE**（tech lead 核对）：基线表逐项标注实测/合成；A/B/C 对比按实测组件求和并写明假设；推荐有据（整读 `MEMORY.md` 7,390 tok 是注入摘要的 3.9 倍，故必须走 search + 行区间读；A 不收紧 core 只省 923 tok，收益取决于真实分节比例——已诚实标注为合成夹具的限制）；6 条门禁可机械判定；5 条待 owner 决策清晰。
- 派发前修正一处 drift 判据：591 落地后 `maxPendingNotes = 12` 的 gofmt 对齐改变，原 9 空格字面 grep 必败 → 改为 `maxPendingNotes *= *12`（执行器确认主检出已是修订版）。
- **后续**：owner 选定 core cap（943 / 400 / 仅索引）并裁决 desc/learnings 是否停写摘要后，另立实施计划（大纲见 findings 末节）；在那之前不进入开发。

## Owner decisions（2026-12-27）

1. **core cap：先测真实分节比例再定** → 立项 599（摘要按分节记账 + 在真实摘要上实测，只出数字）；数字出来后 owner 定 cap，再立实施计划 600。
2. **`## User Profile` 保持常驻且不设上限**（600 按此渲染，排在核心节最前）。
3. **consolidation 停写 `desc:`/`learnings:` 到摘要**，摘要只留核心规则 + 索引（600 改两份 consolidation 模板措辞，不动 schema）。
4. **接受记忆相关会话多一次工具往返**，带门禁：每回合 ≤ 3 次记忆工具调用、搜索载荷 ≤ 400 tok、单次读 ≤ 2,000 tok。
5. **pending notes 本轮不动**。
