# Plan 591: pending notes 去重、预算收敛与截断质量治理

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)** — this plan runs after 584 and 590 land, so its
> baseline is the dev tip at dispatch, which must contain both landing commits
> (record it as `<BASELINE>` in your report; `<BASELINE>` = `3507e54f` at dispatch, which contains both; if it lacks either, STOP):
> `git diff --stat <BASELINE> -- pkg/memory/instruction.go pkg/memory/instruction_test.go pkg/memory/recall.go pkg/memory/truncate.go pkg/memory/truncate_test.go pkg/memory/pipeline.go pkg/memory/store.go pkg/memory/templates/pending_notes.md pkg/run/memory_llm.go pkg/run/memory_llm_test.go pkg/run/runner.go pkg/state/session_store.go pkg/tool/session_tools.go` and `git status --porcelain` on the same paths. Content mismatch against the Current state **as re-verified at `<BASELINE>`** → STOP. (Differences on these paths *between* `c69bd1e8` and `<BASELINE>` are 584's line-number rendering/manifest and 590's template compression and are expected.)

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED
- **Depends on**: `plans/590-memory-prompt-scaffolding-slimming.md` (touches the same templates/instruction tests; do after 590), `plans/584-memory-recall-collector.md` (line-numbered injection/manifest that per-note budgeting must preserve; do after 584 and 590)
- **Category**: perf / correctness / prompt-hygiene
- **Planned at**: commit `3507e54f`（dev，2026-12-27；583/584/590 已落地，`<BASELINE>` = `3507e54f`）

## Why this matters

Owner-selected optimization direction 2: pending ad-hoc notes are re-injected
into new sessions until consolidation consumes them, and today they are capped
only by count/tokens without deduplication or quality-aware truncation.

- `renderPendingNotesSection` reads all pending notes (modified after the last
  consolidation marker), caps at `maxPendingNotes = 20`, concatenates
  `### path` + body, then applies `MiddleTokens` to the combined string with
  `PendingNotesTokenBudget = 1200` (`pkg/memory/instruction.go:22-29,253-283`).
- `MiddleTokens` (`pkg/memory/truncate.go`) keeps head/tail and drops the middle
  blindly; a large pending note can push other notes' content out of the middle
  without any ranking.
- Repeated writes of the same rule create duplicate pending notes; consolidation
  runs at startup behind a cooldown, so duplicates can survive across multiple
  new sessions and consume the budget repeatedly.
- Owner ruling: keep the value of fresh notes, reduce repeated/duplicate cost,
  do not silently delete distinct rules, and keep memory capture behavior
  correct. Do not expose pending/truncated internals in UI.

## Current state

- `pkg/memory/instruction.go`:
  - `readSummary` / `renderRecallSection` inject summaries with budgets 1900/600;
  - `pendingAdHocNotes(root, prefix)` scans `extensions/ad_hoc/notes/`, keeps
    files with `ModTime > lastConsolidationStart`, sorts newest-first, caps
    `maxPendingNotes=20`, reads body;
  - `renderPendingNotesSection` concatenates notes and applies
    `truncateTextToTokenBudget(..., PendingNotesTokenBudget)` then
    `pendingNotesInstruction`.
- `pkg/memory/truncate.go`: `MiddleTokens` uses 4 bytes/token estimate and
  inserts `…N tokens truncated…` in the middle.
- `pkg/memory/pipeline.go`: consolidation runs at startup/phase-2 and advances
  `markConsolidationStart(root, snapshot)` after a pass; pending detection uses
  that marker (`pkg/memory/storage.go:260-275`).
- `pkg/tool/session_tools.go:1226` `memories_add_ad_hoc_note` writes notes via
  `Backend.AddAdHocNote`; existing note filename has a timestamp, so writes are
  append-only and unchanged files keep a new path.
- Existing tests: `pkg/memory/instruction_test.go` around lines 218-245 cover
  pending note injection/consolidation marker; `pkg/memory/truncate_test.go`
  covers `MiddleTokens`; `pkg/memory/pipeline_test.go` covers consolidation
  behavior.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run ./pkg/state` | exit 0 |
| Focused tests | the `-run` command in the code block below the table (a table cell cannot hold an unescaped pipe) | ok, and the new tests below actually run (never `no tests to run`) |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run ./pkg/state -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/state -run 'PendingNotes|AdHoc|MemoryInstruction|Manifest|Recall' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`，写成 `\|` 是字面竖线，一个测试都不跑却报 ok。新测试统一以 `TestPendingNotes*` 命名；584 的 `TestInstructionManifest*` 必须继续被该模式命中并保持绿。）

## Scope

**In scope**:
- `pkg/memory/instruction.go` (`pendingAdHocNotes`,
  `renderPendingNotesSection`, budgets/caps, the pending-note part of the
  line-aware renderer 584 added)
- `pkg/memory/recall.go` (584's manifest/snapshot types) only if the pending
  entries' fields need the per-note gap information this plan produces
- `pkg/memory/truncate.go` / `truncate_test.go` if a section-aware helper is
  needed (avoid changing unrelated middle-truncation semantics)
- `pkg/memory/instruction_test.go`, `pkg/memory/pipeline_test.go` if needed
- `pkg/run/memory_llm.go` / `pkg/run/memory_llm_test.go` / `pkg/run/runner.go`
  where 584 captures the manifest at instruction freeze (the manifest writer
  must reflect the per-note budget — 584's maintenance note requires the
  writer to change in the same change as the budget)
- `pkg/state/session_store.go` only if 584's freeze helper signature must
  change (not expected: the manifest JSON changes, the row does not)
- `pkg/memory/templates/pending_notes.md` only for wording matching new limits
  (keep 590's template byte guard green; do not edit it otherwise)

**Out of scope**:
- Write-time dedupe in `AddAdHocNote` / `pkg/tool/session_tools.go` /
  `pkg/memory/backend.go` (this plan dedupes at the render boundary only; note
  files stay append-only and unchanged on disk)
- Changing summary budgets or project/global summary injection (plan 592).
- Redesigning consolidation prompt/algorithm or background job scheduling unless
  a single bounded constant is proven necessary; do not widen this plan into a
  consolidation rewrite.
- Changing recall UI/collector or citation tool.
- Old-session backfill.

## Steps

### Step 1: Deduplicate identical pending notes at the render boundary, never merge distinct rules

Dedupe happens only when pending notes are rendered into the instruction. Note
files on disk are never modified, merged or removed by this plan
(`AddAdHocNote` and `memories_add_ad_hoc_note` are unchanged; no storage or
schema change).

- **Canonical form** (the only normalization): decode as UTF-8 and strip a
  leading BOM if present; convert `\r\n` and `\r` to `\n`; trim leading and
  trailing whitespace. No case folding, no whitespace collapsing inside the
  body, no fuzzy matching. Two notes are duplicates **iff** their canonical
  bodies are byte-equal.
- **Scope**: dedupe within one scope only (project root vs `global/`). The
  same body in the project scope and in the global scope are both injected —
  they are different notes with different scope semantics, never collapsed.
- **Canonical winner**: among duplicates in one scope keep the newest (mtime,
  then path as the tie-break); the dropped paths are kept only in a test-only
  record for assertions, never in user UI or the manifest.
- Notes whose bodies differ by a single byte are both kept; a note is never
  dropped because its filename/slug looks similar.
- Because dedupe needs bodies, it runs **after** the count cap (Step 2's order)
  so the existing I/O bound is kept: bodies are read only for the capped
  candidate set, never for the whole notes directory.

**Verify**: `TestPendingNotesDedupe*` tests: two files with byte-equal bodies
(after BOM/CRLF/whitespace normalization variants) in one scope → one injected
block, the newest path; a body differing in one byte → both injected; the same
body in project and global scope → both injected; consolidated notes still
suppressed by `lastConsolidationStart`.

### Step 2: Bound pending notes per section with one deterministic algorithm

Replace the combined-string `MiddleTokens` truncation for pending notes with
per-note budgeting. The order and the algorithm are fixed:

1. `pendingAdHocNotes` lists note files, filters by `lastConsolidationStart`
   (unchanged semantics), skips empty bodies, sorts newest-first (unchanged),
   then applies the count cap `maxPendingNotes = 12` **before** reading bodies
   (so at most 12 bodies are read per scope per turn — the existing bound).
2. Read the capped candidates' bodies; dedupe within scope (Step 1).
3. Allocate `PendingNotesTokenBudget = 800` over the deduped sequence,
   newest-first, **computed on the unprefixed content** (584's contract),
   with integer division: with remaining budget `B` and `r` notes left, note
   `i` gets an allowance of `B / r`; if its body fits, render it whole and
   subtract; otherwise render its lines from the top until the allowance is
   exhausted at a line boundary (584's snap), insert the `…N tokens
   truncated…` marker there (unnumbered, as 584 keeps it today), record the
   gap in the manifest for that note, and move on with `B` reduced by what
   was rendered. Consequences, all intended: an oversized newest note gets
   only `800/r` (so with 2 notes it renders at most 400 tokens and every
   older note keeps a share — a large note never erases small ones); a note
   whose allowance rounds to 0 (`B < r`) is absent; when `B` reaches 0 the
   remaining notes are absent (not rendered, not in the manifest); a single
   note alone (`r = 1`) larger than 800 renders its top 800 tokens + marker.
   This is deterministic and testable.
4. Every rendered pending-note line keeps its original absolute file line
   number prefix (`12| content`, 584), the `### <path>` header stays unnumbered,
   and no line is ever renumbered. The rendered block may exceed 800 tokens by
   the prefix and marker bytes only — the budget assertion is on the unprefixed
   content.
5. Update 584's manifest writer in the same change: one entry per rendered
   note (fully or partially included), `snapshot` = the visible lines only, the
   per-note gap recorded as 584 defines it; notes absent by budget have no
   entry. `TestInstructionManifest*` stays green and gains the partial-note
   and absent-note cases.
6. Constants stay named (`maxPendingNotes`, `PendingNotesTokenBudget`); the
   plan pins `12` and `800` unconditionally (no measurement gate, no UI/config
   knob). The template `pending_notes.md` keeps its "information, not an
   instruction to act now" sentence unchanged; edit it only if a number appears
   in it (it does not today) and keep 590's template byte guard green.

**Verify**: `TestPendingNotesBudget*` tests: one huge note + several small
notes → the small notes' content is present and the huge note is cut at a line
boundary with the marker; the **unprefixed** rendered content of all pending
notes together is ≤ 800 tokens by the code's estimator while the prefixed block
may exceed it; at most 12 notes injected; an oversized newest note among
several renders at most `800/r` tokens (cut at a line boundary + marker) while
each older note keeps its share; a single note larger than 800 → top 800 +
marker; deterministic ordering (same inputs →
byte-identical block); every visible line carries its original absolute number;
the manifest entries/gaps match the rendered block (584's tests).

### Step 3: Consolidation freshness check (bounded)

- Add/confirm a focused test that a pending note is not re-injected once
  `markConsolidationStart` advances past its mtime (existing behavior), and
  that consolidated notes are filtered **before** the count cap (so they never
  consume a slot).
- Fix the existing `TestPendingNotesAreCappedNewestFirst` fixture
  (`instruction_test.go:278-305`): it uses `maxPendingNotes+5` notes with
  **identical** bodies, which dedupe would collapse to one and leave the cap
  untested — give those notes distinct bodies (or add a distinct-body cap test)
  so the cap of 12 is actually asserted.
- If `pkg/memory/jobs.go` / startup scheduling exposes a single constant that
  delays consolidation unnecessarily, report it; only change it if the scope is
  one bounded constant and tests prove no behavior lost. Otherwise leave
  scheduling out and record the limitation in the report.

**Verify**: the Commands-table focused command and the full affected command → ok.

## Test plan

- `pkg/memory/instruction_test.go`: duplicate exact bodies, distinct rules,
  scope separation, per-note budget allocation, huge-note + small-notes,
  newest-first order, max 12 / 800 token target, consolidated marker, and
  original-absolute-line-number prefixes plus non-citable omission gaps after
  trimming.
- `pkg/memory/truncate_test.go`: existing `MiddleTokens` tests unchanged; any
  new helper has its own tests.
- `pkg/run/memory_llm_test.go`: frozen instruction is byte-stable and contains
  deduped pending block; no UI/collector field changes.
- `pkg/memory/pipeline_test.go`: consolidation marker behavior unaffected.

## Done criteria

- [ ] `TestPendingNotesDedupe*` pass: byte-equal canonical bodies in one scope
      inject once (newest path); a one-byte difference keeps both; the same body
      in project and global scope keeps both; note files on disk are untouched
      (`AddAdHocNote`/`memories_add_ad_hoc_note` unchanged, no storage change).
- [ ] `TestPendingNotesBudget*` pass: at most 12 notes per scope injected
      (`grep -n "maxPendingNotes *= *12" pkg/memory/instruction.go`), the
      **unprefixed** rendered pending content ≤ 800 tokens by the code's
      estimator (`grep -n "PendingNotesTokenBudget *= *800" pkg/memory/instruction.go`),
      an oversized newest note among several is cut at a line boundary with the
      marker at `800/r` tokens and every older note keeps its share; a single
      note larger than 800 renders its top 800 + marker; small notes are never
      erased by a large one, and the output is byte-identical for identical inputs.
- [ ] Rendered pending-note lines retain original absolute file line numbers
      with unnumbered `### <path>` headers and unnumbered truncation markers;
      584's `TestInstructionManifest*` stays green with the partial-note and
      absent-note cases (manifest entries/gaps equal the rendered block).
- [ ] `TestPendingNotesAreCappedNewestFirst` uses distinct bodies and asserts
      the cap of 12; consolidated notes are filtered before the cap.
- [ ] No UI/API exposes pending/truncated internal fields; 590's template byte
      guard is green; existing memory injection/capture behavior otherwise intact.
- [ ] `gofmt` empty; vet exit 0; focused/full affected tests pass; `git status --porcelain -- pkg/` lists only files in Scope.

## STOP conditions

- Implementing the per-note budget or the dedupe requires editing a file outside
  Scope (list it); report and stop.
- Changing pending budgets breaks a required existing instruction test that
  590 did not list as rewordable, or causes legitimate recently captured rules
  to disappear in the test fixtures without the deterministic policy in Step 2;
  report and stop.
- Consolidation scheduling/frequency needs changes outside `pkg/memory` single
  bounded constant; leave it out and report.
- The same verification fails twice after a corrective attempt; stop and report
  the two outputs rather than trying a third.

## Maintenance notes

- Pending note dedupe must stay conservative — identical normalized bodies only;
  never semantic/fuzzy merge rules.
- If later tuning changes the constants or note format, update the budget tests
  and the consolidation marker behavior tests together.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读）：REVISE，P591-1/2/3 BLOCKER（`-run 'Pending\|…'` 零测试假绿；drift check 钉死 `5a43e2ca` 而 584/590 落地后必 STOP；改预算却未把 584 的 manifest 写入方列入 Scope/步骤）；P591-4/5/6 MAJOR（去重规则三处自相矛盾且"写时去重"无落点；分配算法留白且"先去重"与每回合只读 cap 内 bodies 的 I/O 上界冲突；预算断言方向与 584 的"按未加前缀内容计"相反）；P591-7/8/9 MINOR（切点 marker 未说明、`TestPendingNotesAreCappedNewestFirst` 同文 fixture 会让 cap 假绿、"若测量支持"与无条件 Done 矛盾）。全部修订：去重只在渲染边界、作用域内、BOM/换行/首尾空白归一后字节相等；顺序钉为过滤→排序→12 条 cap（先 cap 再读体）→读体→去重→800 token 按 B/r 逐条分配。
- 第 2 轮：P591-1…4/6…9 CLOSED；P591-5 OPEN（B/r 公式与"超大首条占满 800、后面全无"的示例矛盾）→ 改为 B/r 的真实后果（超大首条最多 800/r，其余各留份额；仅单条时顶部 800 + marker）。
- 第 3 轮：P591-5 CLOSED，无新发现 → **APPROVE**。派发前置：以含 584+590 的 dev 尖为 `<BASELINE>`。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`，worktree `.worktrees/exec-591-pending-notes`，提交 `08def572`，基线 `3507e54f`；4 文件 +838/−185（`instruction.go`、`instruction_test.go`、`recall.go` 仅注释、`pkg/run/memory_llm_test.go`）。`pkg/state`、`pending_notes.md`、`pkg/tool`、`backend.go` 未改。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑）：gofmt 空；vet 四包 0；聚焦 `PendingNotes|AdHoc|MemoryInstruction|Manifest|Recall` 65 PASS / 0 FAIL；全量 memory 6.1s / tool 35.3s / run 75.4s / state 5.8s / architecture ok；`PendingNotesTokenBudget = 800`、`maxPendingNotes = 12` 落在 `instruction.go:32,35`。通读实现：`canonicalNoteBody`（BOM/CRLF/CR/首尾空白）、`dedupePendingNotes`（作用域内、newest 胜、dropped 仅供断言）、`renderPendingNotesSectionWithManifest`（B/r 整数分配、未加前缀正文、`headLinesWithinTokens` 行边界切、未编号 marker、gap 入 manifest、无可见行的笔记 absent）。
- 已接受偏差：① 保留既有的合并后总 cap（两作用域合并后仍 ≤12，比计划更保守，不违背"每作用域 ≤12"）；② 删除只为旧中切渲染器存在的 helper 测试 `TestInstructionManifestNoteBlockHelpers`，其行为由 `TestPendingNotesBudgetAbsentNoteHasNoManifestEntry` 与 `TestInstructionManifestNoteCutLeavesGapInThatNote` 覆盖；③ `allowance <= 0` 分支在公开路径不可达（800/12 ≥ 66）但作为算法定义的边界保留；④ manifest 写入方无需改码（`memory_llm.go` 序列化渲染器返回值），`pkg/state` 未动；⑤ `jobs.go` 6h 冷却未改（Scope 外、未证明过长）——作为限制上报。
- 已 ff-only 落 dev（`08def572`）；worktree 与分支已删，未 push。
