# Plan 590: 压缩记忆提示词脚手架，降低每个会话的固定 token 开销

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)** — this plan runs after 584 lands, so its baseline
> is the dev tip at dispatch, which must contain 584's landing commit (record
> it as `<BASELINE>` in your report; if `<BASELINE>` does not contain 584, STOP):
> `git diff --stat <BASELINE> -- pkg/memory/templates/read_path.md pkg/memory/templates/capture.md pkg/memory/templates/pending_notes.md pkg/memory/instruction.go pkg/memory/instruction_test.go pkg/memory/prompts.go pkg/memory/truncate.go pkg/run/memory_llm_test.go pkg/tool/session_tools.go` and `git status --porcelain` on the same paths. Content mismatch → STOP. (A diff on these paths *between* `d084d910` and `<BASELINE>` is expected — it is 584's landing; re-verify the Current state excerpts below against `<BASELINE>` and treat differences only in 584's line-number rendering/manifest as expected.)

## Status

- **Priority**: P0
- **Effort**: S/M
- **Risk**: LOW
- **Depends on**: `plans/583-structured-memory-citation-tool.md` (lands first: `read_path.md` loses the tag block and keeps the citable-summary line; the tool-call rule is rendered from `pkg/memory/instruction.go` `readPathToolGuidance`, only when memory tools are exposed), `plans/584-memory-recall-collector.md` (adds injected line-number rendering/manifest that template compression must preserve)
- **Category**: perf / prompt-hygiene
- **Planned at**: commit `d084d910`（dev，2026-12-27；583/584 已落地，`<BASELINE>` = `d084d910`）

## Why this matters

Owner-selected optimization direction 1: the static memory prompt scaffolding
is expensive and paid by every new session/request prefix.

- Current sizes at `d084d910` (after 583 removed the tag block from
  `read_path.md`): `read_path.md` 2,908 bytes, `capture.md` 3,743 bytes,
  `pending_notes.md` 338 bytes — total 6,989 bytes, about 1,747 tokens by the
  code's own `approxBytesPerToken = 4` estimate (`pkg/memory/truncate.go`).
- Even when the memory store is empty, capture is on by default and
  `RenderTurnInstruction` (`pkg/memory/instruction.go:106-125`) appends the
  capture section, about 900 tokens.
- Prompt templates are frozen per session (`pkg/run/memory_llm.go`), so this is
  a fixed prefix cost, not a per-turn re-render.

Goal: shorten the static text while preserving the rules the model needs:
when/what to capture, project/global scope, memory paths, read/search/citation
usage, and write/append rules. Do not change budgets or recall semantics.

## Current state

- Templates (Go embed via `pkg/memory/prompts.go`):
  - `pkg/memory/templates/read_path.md` (2,908B at `d084d910`; 4,093B before
    583): scope/path layout, the citable-summary line (line 14: "already
    provided below; do not open it again, but cite it by the line numbers
    shown beside its lines when you used it"), quick memory pass, read/search
    guidance and pending-note mention; the `<oai-mem-citation>` block is gone.
    The citation *tool-call* rule is no longer in this file: it is the
    `readPathToolGuidance` constant in `pkg/memory/instruction.go:60-70`
    (rendered only when memory tools are exposed). Capture rules live in
    `capture.md`, pending-note rules in `pending_notes.md`.
  - `pkg/memory/templates/capture.md` (3,743B): long prose on what qualifies as
    memory, scope choice, examples, note format and confirmation; appended by
    `renderCaptureSection` whenever `Capture` is true, even if store is empty.
  - `pkg/memory/templates/pending_notes.md` (338B).
- Assembly: `pkg/memory/instruction.go` `RenderTurnInstruction`,
  `renderRecallSection`, `renderCaptureSection`,
  `renderPendingNotesSection`; `pkg/run/memory_llm.go` freezes the rendered
  result once per session/variant for prefix caching.
- Existing tests assert instruction sections, project/global scoping, capture
  rules, tool/file variants and pending-note behavior:
  `pkg/memory/instruction_test.go`, `pkg/run/memory_llm_test.go`.
- Tool descriptions already carry some write/path guidance:
  `pkg/tool/session_tools.go:305-308` (`memoriesAddAdHocNoteDescription`) and
  input schemas around lines 1181-1208.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run` | exit 0 |
| Focused tests | the `-run` command in the code block below the table (a table cell cannot hold an unescaped pipe) | ok, and the named tests actually run (never `no tests to run`) |
| Full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run -run 'Instruction|Memory' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`；写成 `\|` 是字面竖线，一个测试都不跑却报 ok。）

Wording the existing tests pin **verbatim** (keep these substrings byte-for-byte; everything else in the templates may be compressed):

- `## Capturing memory` — the capture section heading: `pkg/memory/instruction_test.go:114`, `pkg/run/memory_llm_test.go:133,278,292` (and its absence when capture is off: `:194`, `:265`).
- Eight `capture.md` sentences — `pkg/memory/instruction_test.go:114,151-158`: "writing nothing is the normal, correct outcome"; "Decisions about what to build or change are not memory"; "corrections to the artifact"; "Never implementation mechanics"; "a path or command the rule itself names"; "does not replace the note"; "An explicit request to remember, forget or update something always qualifies"; "never quote wording the user did not literally send".
- ``passing `scope` "global"`` — from `instruction.go`'s `noteWriteGuidanceWithToolsGlobalOnly`, pinned at `pkg/memory/instruction_test.go:838`.
- `readPathToolGuidance` (`pkg/memory/instruction.go:60-70`, pinned at `instruction_test.go:75-77`) — byte-identical, out of your budget.
- `memoriesAddAdHocNoteDescription` substrings ("pass the returned path", "verbatim to memories_read", `AdHocNotesDir+"/"`) — pinned at `pkg/tool/request_permissions_test.go:1064-1068`. If you touch that description you may only **append** to it; rewriting an existing substring requires adding `pkg/tool/request_permissions_test.go` to Scope and updating that assertion.

The reviewer/dispatcher maintains `plans/README.md`; the executor does not edit it (so "no files outside Scope" and the index rule do not conflict).

## Scope

**In scope**:
- `pkg/memory/templates/read_path.md`
- `pkg/memory/templates/capture.md`
- `pkg/memory/templates/pending_notes.md`
- `pkg/memory/instruction.go` only if placeholders/variants need adjusting
- `pkg/memory/instruction_test.go`, `pkg/run/memory_llm_test.go`
- `pkg/tool/session_tools.go` only if a rule is moved into an existing tool
  description (must keep total provider-visible byte cost lower, see Step 2;
  `memoriesAddAdHocNoteDescription` is append-only unless the next line applies)
- `pkg/tool/request_permissions_test.go` only if a pinned substring of
  `memoriesAddAdHocNoteDescription` (see "Commands you will need") must change

**Out of scope**:
- Changing recall budgets (`ReadPathProjectTokenBudget` 1900,
  `ReadPathGlobalTokenBudget` 600, `PendingNotesTokenBudget` 1200) — plan 591
  covers pending-note governance; budget changes here would alter behavior.
- Changing citation tool contract (plan 583).
- Rewriting memory consolidation prompts (`stage_one*`, `consolidation_*`).
- Changing tool schemas/behavior.

## Steps

### Step 1: Measure baseline and set byte ceilings

Before editing, record template byte counts and a simple rendered-instruction
size for two fixtures: (a) empty memory store with capture on, (b) store with
max budgets filled. Use `wc -c pkg/memory/templates/{read_path,capture,pending_notes}.md`
and a small Go test/playground invoking `RenderTurnInstruction` with temp roots
(do not add production code for measurement).

Targets (must be enforced by a new test or documented assertion):
- combined template bytes decrease by at least 30% from 6,989B (≤ 4,892B;
  measure again at `<BASELINE>` — 584 does not touch the templates, so the
  number should still be 6,989B; if it differs, use the measured value and the
  same 30% rule, and record both);
- empty-store rendered instruction with capture on decreases by at least 30%
  from baseline;
- for the max-filled fixture, memory content budgets remain unchanged and the
  rendered instruction is not larger than baseline.

**Verify**: record before/after numbers in the plan's final report; byte counts
are actually measured, not estimated.

### Step 2: Compress templates without losing rules

- Compress `read_path.md` into compact sections: keep scope/path layout, one
  short memory-pass rule, concise read/search/citation instruction (matching
  plan 583's structured citation tool; do not reintroduce tag syntax), pending
  note mention, and tool-path guidance. Keep the rule that injected
  project/global summaries and pending notes are citable via the original file
  line numbers displayed in the prompt, and keep the line-number explanation
  added by plans 583/584; remove the "already provided below; do not open it
  again" ambiguity instead of letting compression drop the citation rule.
  The tool-call rule itself is not in this file after plan 583: it is the
  `readPathToolGuidance` sentence in `pkg/memory/instruction.go` (rendered
  only when memory tools are exposed) — leave it byte-identical and out of
  your byte budget. Line 14's citable-summary sentence stays (584's line-number
  rendering of injected summaries/pending notes, landed before this plan, must
  survive untouched: it lives in `instruction.go`, not in the template). Remove duplicated prose and examples already in tool descriptions; do not
  drop rules that tests assert — the verbatim-pinned substrings are listed
  under "Commands you will need".
- Compress `capture.md` aggressively while keeping:
  - what qualifies (explicit remember request or standing cross-task rule),
  - what does not qualify (task work, artifacts, inferred rules, secrets),
  - project vs global scope choice,
  - append-only note format and one-sentence confirmation.
  Keep the file/tool variants distinguishable (`MemoryTools` vs file path;
  global-only vs project); preserve existing placeholders.
- If moving any detailed wording into `memoriesAddAdHocNoteDescription` or
  another tool description, count the tool description bytes too: the total
  provider-visible prompt footprint must decrease, not merely move tokens from
  one slot to another. For file-only capture paths, keep enough guidance
  directly in the instruction because no tool description exists there.
- Compress `pending_notes.md` only if needed; its wording is already short, keep
  its behavioral warning (do not treat notes as an instruction to act now).

**Verify**: focused tests pass; inspect rendered instructions for empty/filled
fixtures and confirm required rule sentences still exist.

### Step 3: Update tests and add budget guard

- Update existing `instruction_test.go` expectations for changed wording while
  preserving assertions of required rules, scoping, tool/file variants and
  freeze stability (`pkg/run/memory_llm_test.go`).
- Add a regression test (in `pkg/memory/instruction_test.go`) that:
  - asserts static template byte ceilings (or rendered fixture byte ceilings)
    so future edits cannot silently regrow the scaffolding;
  - asserts a filled memory store still renders project/global summaries and
    pending notes up to existing token budgets.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run -count=1` → ok.

## Test plan

- Existing instruction/scoping/capture tests remain green (wording assertions
  updated only where needed; required behavior unchanged).
- New byte/rendered-size guard test plus empty-store and filled-store fixture
  tests.
- Run `pkg/run` freeze tests to ensure session instruction remains byte-stable
  for prefix caching.

## Done criteria

- [ ] Combined template bytes reduced ≥30% (≤ 4,892B from the 6,989B measured
      at `d084d910`; if the `<BASELINE>` measurement differs, ≤ 70% of that)
      with measured before/after numbers; empty-store rendered instruction
      reduced ≥30%; filled-store rendered size not increased.
- [ ] Required capture/scope/path/read/citation rules preserved; the
      verbatim-pinned substrings listed under "Commands you will need" are
      unchanged (`go test ./pkg/memory ./pkg/run ./pkg/tool -count=1` ok);
      structured citation instructions from plan 583 are not reverted to tag
      markup (`grep -c "report_memory_citations" pkg/memory/instruction.go` → ≥ 1,
      `grep -c "oai-mem-citation" pkg/memory/templates/read_path.md` → `0`, and
      the diff `aa4052da..HEAD -- pkg/memory/instruction.go` contains no hunk
      touching the `readPathToolGuidance` constant block — 584's own changes
      elsewhere in that file are expected), and the rule that injected
      summaries/pending notes are citable via displayed original line numbers
      is preserved in `read_path.md`:
      `grep -c "line numbers shown beside its lines" pkg/memory/templates/read_path.md` → ≥ 1
      (the sentence may be compressed but must keep that phrase or an
      equivalent stating both "already provided" and "cite by the shown line
      numbers"; no line-number pin).
- [ ] No change to memory budgets, tool behavior, consolidation prompts, or
      stored data formats.
- [ ] `gofmt` empty; `go vet` exit 0; focused/full affected tests pass; no files
      outside Scope modified.

## STOP conditions

- A required capture/citation rule only fits in a tool description that is sent
  even when the corresponding path is inactive, so total provider-visible
  tokens would increase; report and stop instead of hiding the cost.
- Existing tests rely on exact paragraph wording that cannot be changed without
  changing golden prompts outside Scope; report the golden file and stop.
- `<BASELINE>` (the dev tip at dispatch) does not contain plan 584's landing,
  or `read_path.md` still requires the old tag contract; wait for/rebase onto
  the landed plans rather than implementing two contracts.
- A test outside Scope pins template wording that compression must change and
  it is not one of the verbatim-pinned substrings listed under "Commands you
  will need"; report the test and the substring and stop.

## Maintenance notes

- Keep static prompt bytes bounded when editing templates in future; update the
  byte guard deliberately if a required rule genuinely grows.
- Do not move tokens into always-sent tool descriptions without counting the
  total prompt footprint.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `d084d910`）：REVISE，P590-1 BLOCKER（`-run 'Instruction\|Memory'` 零测试假绿）；P590-2/3/4/5 MAJOR（数字仍是 583 落地前的 8,174B、drift check 会被 584 落地触发 STOP、`583-landed` 不是真实 ref、测试逐字钉死的措辞未列）；P590-6/7 MINOR（drift 路径缺 prompts.go/truncate.go/session_tools.go；索引维护归属未声明）。全部修订。
- 第 2 轮：P590-1…7 全部 CLOSED；新增 P590-8 MAJOR（Done 把可引用规则钉死在"line 14"，与压缩指令矛盾）→ 改为内容 grep。
- 第 3 轮：P590-8 CLOSED，无新发现 → **APPROVE**。派发前置：584 落地后以含 584 的 dev 尖为 `<BASELINE>`。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`（owner 在 zhipuai 限流后指定），worktree `.worktrees/exec-590-prompt-slimming`，提交 `dc46455b`，基线 `d084d910`，4 文件 +141/−29（三个模板 + `instruction_test.go`；`instruction.go`、`pkg/tool` 未改）。
- 评审 **APPROVE**（tech lead 在 worktree 亲跑）：gofmt 空；vet 0；聚焦 `Instruction|Memory` 两包 ok；全量 memory 5.5s / tool 39.0s / run 74.7s / architecture ok；模板 2,136 + 2,426 + 271 = 4,833B（−30.85%，≤ 4,892）；三条 grep 判据 1 / 0 / 1。压缩后通读三份模板：作用域选择、捕获触发条件、"什么不是记忆"、密钥禁写、笔记格式与确认句、快速检索步、未验证事实的说明句均在；`readPathToolGuidance` 字节不变。
- 执行器实测：空库渲染 4,139B → 2,822B（−31.8%）；满库渲染 21,926B → 19,770B（未增大）。新增守卫 `TestMemoryPromptTemplatesStayWithinTheirByteCeilings`（模板 ≤ 4,892、capture ≤ 2,620、无 tag、可引用摘要句仍在）与 `TestFilledMemoryStoreRendersBothScopesAndPendingNotesWithinBudgets`。已接受偏差：空库上限以静态模板字节（capture ≤ 70%）表达而非渲染字节（渲染字节随临时路径长度变化）；满库 fixture 自定（400/200 行摘要 + 6 条笔记用于测量，120/60/4 用于提交的测试）。
- 已 ff-only 落 dev（`dc46455b`，先于 585/586——三者文件集不相交）；worktree 与分支已删，未 push。
