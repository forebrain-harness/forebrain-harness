# Plan 584: 会话记忆召回共享收集器与只读 API（补齐采集缺口，内部过滤伪造引用）

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat c69bd1e8 -- pkg/memory pkg/run/memory_llm.go pkg/run/runner.go pkg/run/orchestration_llm.go pkg/tool/session_tools.go pkg/tool/memory_citation.go pkg/tool/file_tools.go pkg/tool/semantic.go pkg/state pkg/gateway/api_routes.go pkg/gateway/api_extra_sessions.go pkg/turn`
> and `git status --porcelain` on the same paths (a path that does not exist at
> `c69bd1e8` is fine — it only means no drift on it). Content mismatch with
> "Current state" → STOP.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: `plans/583-structured-memory-citation-tool.md`（**DONE**，已落 dev `d21589fd`）；同批落地的 587（`pkg/memory/files.go` 共享文件服务）与 598（测试文件配对）不阻塞本计划
- **Category**: feature / correctness
- **Planned at**: commit `c69bd1e8`（dev，2026-12-27；583/587/588/598 已落地）

## Why this matters

The confirmed recall prototypes need one backend truth for each new session:
which memory entries actually entered the model context (recalled), which ones
the model actually cited/used, and the exact source lines for cited entries.
Today the codebase exposes only the existing `memory_citation` stream on
assistant messages and frozen memory-instruction text; it does not have a
shared collector that gathers injected entries, tool reads/searches, generic
file-tool reads of memory roots, subagent sessions, path normalization and
source snapshots into one response.

Owner rulings that this plan must encode:

- No old-session migration/backfill; design for new sessions only. Do not add a
  "recall history unavailable" UI state.
- Collection gaps must be fixed in this plan: injected summary/pending notes,
  `memories_read`, `memories_search`, generic `read_file`/`grep` reads of memory
  roots, subagent aggregation and path aliases all feed one recalled set.
- `memories_list` returns only paths and is not a recalled entry.
- Model citations that do not match the recalled set are invalid/fabricated:
  filter them internally, do not return them, and do not expose an error or
  "Cited, but not in this recall" branch.
- `truncated` is internal only: never expose a `partial`/truncated marker; a
  truncated entry still counts as recalled normally.
- Cited entries need exact source line windows from recall-time snapshots, not
  live file reads; if no position or snapshot is available, expose honest
  unavailable data for UI fallback (never fabricate a highlight).

## Current state

All anchors below are from `c69bd1e8` (dev after plans 583/587/588/598 landed).

- Memory instruction rendering/budgets: `pkg/memory/instruction.go` —
  `RenderTurnInstruction` (recall + pending notes + capture), budgets
  `ReadPathProjectTokenBudget=1900`, `ReadPathGlobalTokenBudget=600`,
  `PendingNotesTokenBudget=1200`, `maxPendingNotes=20`; `readSummary` and
  `renderPendingNotesSection` truncate via `MiddleTokens`. Since 583 the
  template `pkg/memory/templates/read_path.md` no longer carries the
  `<oai-mem-citation>` block; line 14 tells the model the injected summary is
  citable by the line numbers shown beside its lines, and the "call
  `report_memory_citations`" rule is rendered from `readPathToolGuidance`
  (`instruction.go:69`), only when memory tools are exposed.
- Frozen instruction persistence: `pkg/run/memory_llm.go` wraps the LLM client
  with `memoryInstructionLLM`; `instructionForSession` freezes the rendered
  instruction per session/variant in `fb_session_prompt_state`
  (`sessionPromptStateMemoryInstruction = "memory_instruction"`; the row is a
  single-key upsert `FreezeSessionPromptState`, `pkg/state/session_store.go:4128`,
  read by `SessionPromptState` `:4096`, table PK `(session_id, key)`,
  `schema.sql:279`); no structured manifest of injected entries exists today. The tag-era wrapper
  (`wrapMemoryCitationLLM`) is gone; `mergeCitationToolCalls`
  (`memory_llm.go:571`) now validates `report_memory_citations` arguments,
  merges them into the assistant message's `MemoryCitation` and calls
  `store.UpdateUsage` once; `pkg/run/orchestration_llm.go:1187` calls it right
  before `session = append(session, *res.Message)` (`:1188`) and the transcript
  flush (`:1193`), so the `memory_citation` part lands on the row that carries
  the tool call. `citationToolEndedTurn` (`:1245`) then ends the turn on a
  shallow copy of that message with `ToolCalls` cleared; because the
  citation turn's `agent.Result.Session` is non-empty, `pkg/turn/session.go:436`
  (the `len(in.Result.Session)==0` branch, `:408-437`) does **not** run, and the
  transcript writer appends only unwritten rows — so one turn persists the
  citation part on **one** assistant row (the tool-call row). The same
  `(path, range, note)` can still recur across turns or across main/subagent
  sessions; see Step 4.
- Memory tools: `pkg/tool/session_tools.go` `newDedicatedMemoryTools` registers
  `memories_list`, `memories_read`, `memories_search` and, since 583,
  `report_memory_citations` (`pkg/tool/memory_citation.go`, name constant
  `memory.MemoryCitationToolName` = `"report_memory_citations"`,
  `pkg/memory/citations.go:19`); `memories_read` returns `memory.ReadResponse`
  with `StartLineNumber`, `Content`, `Truncated`; `memories_list` returns paths
  and types only.
- Existing reader: `pkg/memory/backend.go` `NewScoped` routes project root plus
  `global/` mount; `SearchResponse` has `SearchMatch{Path, MatchLineNumber,
  ContentStartLineNumber, Content, MatchedQueries}`; `ReadResponse.Truncated`
  comes from line window/token truncation.
- Injection truncation today: `readSummary` (`instruction.go:198-205`) and
  `renderPendingNotesSection` (`:254-277`) cut through
  `truncateTextToTokenBudget` → `MiddleTokens` (`truncate.go:12-29`): a
  **byte** cut in the middle of the text (possibly mid-line) with a
  `…N tokens truncated…` marker; pending notes are concatenated into one string
  (`### <path>` header + body per note, `:270-276`) and cut once as a whole,
  and `pendingAdHocNotes` `TrimSpace`s each note first (`:340`).
- Generic file tools (verified at `c69bd1e8`): the read tool is
  `pkg/tool/file_tools.go` (`read_file`; its persisted tool-call arguments carry
  `file_path`/`offset`/`limit`, `message_parts.go:327-352`; its result renders
  absolute line numbers `NN| text` via `sliceWithLineNumbersFromReader`,
  `file_tools.go:981`). There is **no standalone grep tool**: grep runs through
  `shell`, whose output is post-processed by `FilterGrep`
  (`pkg/tool/semantic.go:232-300`) into one of two shapes — raw `file:line:text`
  lines (single file or few hits) or the grouped form `N matches in M files` /
  `file (k)` / `  line: text` — with sampling caps `grepFileSampleLimit = 20`
  per file and `grepTotalHitLimit = 300` overall (`:222-227`); paths are
  relative to the shell's working directory, which is **not** persisted per
  call: `ShellInput` (`shell_tool.go:79-94`) has only
  `command`/`timeout_ms`/`sandbox_permissions`/`additional_permissions`/`justification`/`prefix_rule`,
  and the `cwd` at `shell_tool.go:326` is the internal request's field resolved
  at call time from `WorkingDir(ctx)` (`state.go:721`: worktree → task
  workspace → the session's project root, `shell_tool.go:163-166`). The
  persisted base is the session row itself (`fb_sessions.cwd` / `project_id`,
  written at session birth from `state.SessionBirth{Cwd: p.Root}`, read with the
  session at `session_store.go:360`); the workspace root is the parent of
  `memories/` and must never be used as the base.
- Sessions and runs: `fb_sessions.parent_session_id` (`schema.sql:76`, index
  `:99`) links worker sessions to its parent and carries `cwd`/`project_id`
  (the persisted base for resolving relative shell-grep hits, Step 3);
  `fb_runs` carries the run → session relation. `SessionPromptState` reads one
  key at a time; no prefix listing exists yet.
- Citation storage (plan 583, landed): `llm.MemoryCitation{Entries, RolloutIDs}` /
  `MemoryCitationEntry{Path, LineStart, LineEnd, Note}` (`pkg/llm/llm.go:382-399`),
  produced by `memory.ValidateCitationToolArgs` (`pkg/memory/citations.go:46`,
  strict: 1-indexed inclusive ranges, note ≤ 200 bytes, invalid entries dropped),
  persisted as the `memory_citation` message part by `pkg/state/message_parts.go`
  (`ParseMemoryCitationPart`). Path forms the model may cite:
  `memory_summary.md`, `global/memory_summary.md`,
  `extensions/ad_hoc/notes/<stamp>-<slug>.md`, `global/extensions/ad_hoc/notes/...`,
  `MEMORY.md`, `rollout_summaries/...`, `skills/<name>/SKILL.md`.
- Memory file service (plan 587, landed): `pkg/memory/files.go` `FileService`
  (list/read/write/delete, path containment through `pkg/home`, core-file
  protection) serves the gateway and the TUI `/memories` panel. Its containment
  checks are not the recall path normalizer: containment asks "may this path be
  read here"; this plan's normalizer asks "which recalled entry does this alias
  name". Do not duplicate containment in the collector.
- Gateway session DTO already reads citations:
  `pkg/gateway/api_extra_sessions.go:896,1152` exposes optional
  `memory_citation` per assistant message. Existing session routes are in
  `pkg/gateway/api_routes.go` (`/api/chat/sessions` group); memory file
  endpoints in `pkg/gateway/memories_api.go` now delegate to `FileService`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/run ./pkg/state ./pkg/turn ./pkg/gateway` | exit 0 |
| Focused tests | the `-run` command in the code block below the table (a table cell cannot hold an unescaped pipe) | ok, and the new tests below actually run (never `no tests to run`) |
| Full affected packages | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/state ./pkg/turn ./pkg/gateway -count=1` | ok |
| Architecture | `CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | ok |

```
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/state ./pkg/turn ./pkg/gateway -run 'MemoryRecall|MemoryCitation|SessionMemories|Manifest|Normaliz' -count=1 -v
```

（`-run` 是 RE2：交替写未转义的 `|`，写成 `\|` 会一个测试都不跑。新测试统一以 `TestMemoryRecall*` / `TestSessionMemories*` / `TestInstructionManifest*` 命名，保证被该模式命中。）

## Scope

**In scope**:
- `pkg/memory/` (new recall types/collector/normalizer/snapshot helpers as
  needed; `instruction.go`, `backend.go`, tests)
- `pkg/run/memory_llm.go` / `runner.go` (manifest capture at instruction freeze)
- `pkg/tool/session_tools.go` only if a `memories_*` result needs an extra
  persisted field (none expected); generic `read_file`/shell-grep reads are
  identified from the persisted tool-call arguments and results (Step 3), so
  no change to `pkg/tool/file_tools.go`/`semantic.go` is expected — a missing
  field there is the STOP condition, not an edit
- `pkg/state`: the transactional freeze+manifest helper and the prefix-listing
  query (new code in `session_store.go` + tests; no schema change)
- `pkg/turn` / `pkg/state` (persist recall manifest/snapshot metadata; message
  citation read helpers; no schema backfill)
- `pkg/gateway/api_routes.go`, `pkg/gateway/api_extra_sessions.go` (new GET
  endpoint), tests

**Out of scope**:
- TUI/Web/VS Code rendering and prototypes (plans 585/586).
- Management file CRUD and TUI `/memories` (plans 587/588).
- Writing a new model prompt/citation tool (plan 583).
- Old-session migration, historical backfill and legacy recall synthesis.
- Changing memory injection budgets/optimization (not ruled for this batch).

## Steps

### Step 1: Define the collector contract and types

Add the shared Go types in **`pkg/memory/recall.go`** (the file name is fixed: plans 585/586 check `grep -n "json:\"" pkg/memory/recall.go`) for one session's recall view.
The JSON wire shape is fixed here because plans 585 (TUI, via the Go struct) and
586 (Web/VS Code, via JSON) are written against it — snake_case tags, the
repository's gateway convention (`api_extra_sessions.go`):

```
MemoryRecall   { recalled: RecalledEntry[], cited: CitationRecord[],
                 counts: { recalled, cited, cited_percent }, sessions: SessionRef[] }
RecalledEntry  { id, scope: "project"|"global", path, kind: "summary"|"note"|"file",
                 source: "injected"|"read"|"search",
                 first_seen: { at, session_id, agent }, tokens, excerpt?, snapshot? }
snapshot       { start_line, lines: [{ number, text }] }        // post-budget visible lines only
CitationRecord { recalled_id, path, line_start, line_end, note,
                 at, session_id, agent,
                 window?: { start_line, end_line, lines: [{ number, text }] },
                 available, unavailable_reason? }
SessionRef     { id, role: "main"|"subagent", name? }
```

Go field names are the CamelCase of these keys (`Recalled`, `Cited`, `Counts.Recalled`,
`FirstSeen.At`, `Snapshot.StartLine`, `UnavailableReason`, …) so the TUI reads the
same names. Rules: `tokens` is the entry's own estimate (never a session total);
`excerpt`/`snapshot`/`window` are omitted when empty; `available=false` carries
`unavailable_reason` and no `window`; there is no truncated/partial field and no
"cited but not recalled" field; `recalled[].id` is stable within one response and
is what `cited[].recalled_id` references; every time field (`first_seen.at`,
`at`) is an RFC3339 UTC string (the gateway's existing convention, e.g.
`run_started_at`); `counts.cited_percent` is an integer 0–100 (rounding rule in
Step 4).

- `RecalledEntry`: scope (`project`/`global`), normalized path, kind
  (`summary`/`note`/`file`), source (`injected`/`read`/`search`), first-seen
  time/agent/session, per-entry estimated `Tokens`, optional excerpt, and
  source-line snapshot (`StartLine`, `Lines []{Number, Text}`, available flag).
  Do not include a user-visible truncated flag/partial state.
- `CitationRecord`: normalized path, recall entry reference/id, line range,
  note, at time, agent and session (main/subagent), plus source window bounds
  and `Available` / `UnavailableReason` for the UI.
- Response shape must be JSON-serializable with the tags above; include no session
  token totals and no `cited but not recalled` field.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run TestMemoryRecallTypes -count=1 -v` (add the focused test) → ok, and the test asserts the exact JSON keys above by marshalling a fixture (`recalled`, `cited`, `counts.recalled`, `counts.cited`, `counts.cited_percent`, `sessions`, `recalled[].id/scope/path/kind/source/first_seen.at/first_seen.session_id/first_seen.agent/tokens/excerpt/snapshot.start_line/snapshot.lines[].number/snapshot.lines[].text`, `cited[].recalled_id/path/line_start/line_end/note/at/session_id/agent/window.start_line/window.end_line/window.lines[].number/window.lines[].text/available/unavailable_reason`).

### Step 2: Record injected-memory manifest at instruction freeze

At the point `RenderTurnInstruction` renders/`memoryInstructionLLM` freezes the
instruction for a session, build and persist a structured manifest for the
new session (no old-session backfill):

- One entry for each injected project/global summary and each pending note
  actually included after budgets/caps, with scope, path, kind, source,
  included token estimate, excerpt, and source-line snapshot taken from the
  same post-budget rendered content the model actually sees (not
  pre-truncation content): each rendered summary/pending-note line is
  prefixed with its original absolute file line number (e.g. `12| content`),
  the snapshot stores exactly those visible lines with their original absolute
  numbers (never renumbered), and a middle budget cut is recorded internally
  as a non-citable gap between visible line ranges. Do not expose a
  truncation/`partial` marker.
- Line-aware rendering semantics (this replaces the byte-level `MiddleTokens`
  cut on the injection path only):
  - Budgets keep their values and are computed on the **unprefixed** content
    exactly as today (1900/600 for summaries, 1200 for pending notes), so the
    selection algorithm is unchanged; the cut point then snaps to the nearest
    line boundary (the last line that starts within the budget), and the
    `NN| ` prefixes are added **after** the cut. The rendered prompt grows by
    the prefix bytes only — that growth, and only that, is the prompt change
    this plan allows.
  - Summaries: one file, lines numbered from the file's first line.
  - Pending notes: render each note separately with its own `### <path>`
    header (headers are not file lines and carry no number) and its body
    lines numbered from the note file's first line (`pendingAdHocNotes` must
    stop `TrimSpace`-ing the body before numbering, or number before trimming);
    the budget is applied across the sequence of notes so the set of included
    notes is the same one today's concatenation would keep (notes are ordered
    newest-first as today); a cut inside a note leaves a gap that belongs to
    that note, and notes dropped entirely are simply absent.
  - A middle cut is recorded in the manifest as a non-citable gap between the
    visible line ranges of that file; the `…N tokens truncated…` marker stays
    in the prompt where it is today (it is not a file line). Do not expose a
    truncation/`partial` marker in the API.
- Store the manifest as a **sibling row** in `fb_session_prompt_state`: same
  table, `key = memory_instruction|<variantKey>|manifest` (the constant
  prefix of the instruction row's key followed by the variant key that
  `memoryInstructionVariantKey` produces, then the `|manifest` suffix),
  `value` = the manifest JSON. Add one `pkg/state` helper that upserts the
  instruction row and the manifest row in a **single transaction** and call it
  from the freeze instead of the single-key upsert; add a prefix-listing query
  (`ListSessionPromptStateByPrefix`) for the collector. Never write the manifest
  into the instruction row's `value` (prompt-cache byte stability) and make no
  schema change (no new column/table). Multiple sessions/subagents keep
  separate manifests because the variant key already encodes them.
- Plans 590/591 must preserve this line-number rendering when they compress
  templates and rework pending-note budgets.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/state -run 'Manifest|MemoryInstruction' -count=1 -v` → the new `TestInstructionManifest*` tests run and pass, asserting: one manifest entry per injected summary and per included pending note with stable fields; every visible summary/pending-note line in the rendered instruction carries its original absolute file line number; a note cut in the middle yields a gap recorded for that note and no visible line past the cut; snapshot lines equal the post-budget visible lines; the manifest row and the instruction row are written together (a failed manifest write fails the freeze).

### Step 3: Normalize all recall paths and collect tool reads

Implement one shared path normalizer used by instruction manifests, tool
results, snapshots and citation matching:

- Input forms to cover: project-relative paths, `global/...`, absolute paths
  under project/global memory roots, `./` and backslash forms, and existing
  `projects/<key>/...` aliases. Preserve `global/`, do not case-fold.
- Enumerate the session tree from the requested session with a BFS over
  `fb_sessions.parent_session_id` (same agent only — reuse the ownership check
  the session routes apply), then read each session's persisted messages and
  its manifest rows by prefix (`ListSessionPromptStateByPrefix("memory_instruction|")`
  → instruction rows; strip the prefix to get the variant keys; each manifest row is
  `memory_instruction|<variantKey>|manifest`, see Step 2).
  Attribution: `agent` is `"main"` for messages whose `session_id` is the
  requested session and `"subagent"` for any descendant in the BFS tree
  (message rows carry `session_id` + `run_id`, `message_sync.go:139`; `fb_runs`
  has no agent-name column, so no run-row lookup is needed). `SessionRef.name`
  is omitted unless a persisted source names the subagent.
- Collect from persisted session messages for main + all descendant subagent
  sessions:
  - `memories_read` results: path, returned content, `StartLineNumber` line
    anchors, line/snapshot range; count the read content as recalled.
  - `memories_search` matches: path, `ContentStartLineNumber` /
    `MatchLineNumber`, content excerpt; dedupe hits by normalized path; count
    the returned match content as recalled.
  - Generic `read_file` (persisted `file_path`/`offset`/`limit` arguments in
    the tool-call part; result lines already `NN| text` with absolute numbers):
    resolve the path through the normalizer; if it names a memory root, extract
    path/range/snapshot from the result lines and count as recalled.
  - Shell grep: only when the persisted shell arguments contain the command
    text; resolve relative hit paths against **the session's project
    directory**, taken from the persisted session row (`fb_sessions.cwd` /
    `project_id`, written at session birth by `state.SessionBirth`) — never
    the workspace root; a hit whose base
    cannot be obtained from persisted data is unresolvable and skipped, never
    guessed; parse **both**
    `FilterGrep` output shapes (raw `file:line:text`, and the grouped
    `N matches in M files` / `file (k)` / `  line: text` form); record only
    the hits actually shown (sampling caps 20/300 and the truncation tail mean
    the rest were never in context) and mark the entry as `source: "search"`;
    if a hit's path cannot be resolved to a memory root from persisted data
    alone, do not count it and do not guess. Covered by focused tests with
    fixtures of both shapes.
  - Explicitly exclude `memories_list` and directory listings.
- Merge/delist by normalized `(scope, path)`: first-seen time/agent/session,
  retain all contributing source records for detail; never count duplicate
  reads multiple times in the recalled total.
- Store only bounded snapshots/excerpts (limits in collector constants) and
  sanitize/escape text at UI boundaries; do not read live files at API request
  time.
- Name every new test `TestMemoryRecall*`, `TestSessionMemories*` or
  `TestInstructionManifest*` so the focused command in the table runs it.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run 'MemoryRecall' -count=1 -v` → `TestMemoryRecallNormalizer*` (every alias form), `TestMemoryRecallCollect*` (one case per source: `instruction`, `memories_read`, `memories_search`, `read_file`, shell grep both shapes, `memories_list` exclusion), `TestMemoryRecallSubagentTree*` (BFS over `parent_session_id`, attribution), `TestMemoryRecallDedupe*` and `TestMemoryRecallSnapshotLimits*` run and pass.

### Step 4: Collect and filter citations

Reuse the structured citation data persisted by plan 583 (landed):

- Walk main + descendant subagent assistant messages and read the persisted
  `memory_citation` parts (`ParseMemoryCitationPart`, `pkg/state/message_parts.go`);
  never parse tags, never read live tool arguments.
- One turn persists the citation part on one assistant row (the row that
  carries the `report_memory_citations` call); the same `(path, range, note)`
  can recur across turns or across main/subagent sessions. Keep one
  `CitationRecord` per distinct `(normalized path, line_start, line_end, note)`
  per citing session, carrying the first `at` and the citing agent/session;
  identical re-citations later do not add records or change counts.
- For each citation entry:
  - normalize path with the same normalizer and match against recalled entries;
    if it does not match, drop it internally without adding any response field
    or error;
  - validate/clamp line range only against the recalled snapshot/source rows;
    if no valid range or snapshot exists, retain the citation record with
    position unavailable (`Available=false` + `UnavailableReason`) — do not
    fabricate a highlight;
  - fill agent/session/time and source window (`window_start/window_end`,
    lines with absolute numbers, `Available`).
- A recalled entry is `cited` iff it has at least one valid
  citation (records deduped per citing session as above). Compute
  `counts.cited` / `counts.recalled` / `counts.cited_percent` (integer 0–100,
  `round(100·cited/recalled)` with half-away-from-zero rounding, `0` when
  `recalled` is 0); exclude
  fabricated/out-of-set citations from both lists and counts.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory -run 'MemoryRecall' -count=1 -v` → `TestMemoryRecallCitation*` cases run and pass: valid citation matched, normalized alias match, fabricated path dropped with no output field, invalid range → `available=false` + `unavailable_reason`, multiple citations on one entry, subagent citation attribution, re-citation across turns deduped, 0-cited case.

### Step 5: Add gateway endpoint and collector wiring

Add an authenticated session endpoint on the existing session route group in
`pkg/gateway/api_routes.go`:

- `GET /api/chat/sessions/:id/memories` (match the actual existing router group
  prefix rather than hardcoding if it differs; use the existing session
  ownership/auth middleware).
- Returns `MemoryRecall` JSON for the session (new sessions have manifest;
  missing/empty recall returns empty list/counts without an old-session
  unavailable state).
- Ensure TUI can call the same Go collector directly without HTTP. The
  collector lives in **`pkg/memory/recall.go`** (the normalizer, snapshot
  helpers and the aggregation over state rows): `pkg/memory` already imports
  `pkg/state` and `pkg/llm` (fan-out 5 of 8), so it needs no new `pkg/...`
  import; `pkg/gateway` and `pkg/tui` already import `pkg/memory` (both at
  their fan-out ceilings, 19 and 20 — they may not gain any new `pkg/...`
  import), and `pkg/run`/`pkg/state`/`pkg/turn`/`pkg/tool` are at theirs too.
  The gateway handler and the TUI both call `memory.NewRecallCollector(store,
  roots).Collect(ctx, sessionID)` (name is a suggestion); no aggregation logic
  in `gateway` or `tui`.
- Add gateway handler tests in `pkg/gateway` (`TestSessionMemories*`) and run
  `./pkg/architecture`.

**Verify**: `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/run ./pkg/state ./pkg/turn ./pkg/gateway -count=1` → ok; `go test ./pkg/architecture -count=1` → ok.

## Test plan

- New unit tests in `pkg/memory` for normalizer, snapshots, manifest merge,
  dedupe, citation filtering and counts.
- Integration tests in `pkg/state`/`pkg/run` with temp memory root and stored
  session messages: injected summaries/pending notes (with original absolute
  line numbers and post-budget visible-line snapshots), tool reads/search,
  generic file read, subagent, fabricated citation.
- Gateway route test for auth + response shape + empty/new-session behavior.
- Preserve existing `pkg/memory/backend_test.go`, `instruction_test.go`,
  `pkg/gateway/api_extra_sessions` tests.

## Done criteria

- [ ] Injected summaries/pending notes render with original absolute file line
      numbers; manifest snapshots store only post-budget visible lines (no
      pre-truncation content, no exposed truncation marker).
- [ ] One shared collector computes recalled entries, cited entries, counts and
      source windows for a session tree; TUI can call it directly and gateway
      exposes `GET` session memories API.
- [ ] Injected summaries/pending notes, `memories_read`, `memories_search`,
      generic memory-root reads and subagents all enter recalled set;
      `memories_list` does not.
- [ ] Path normalization shared across manifests/tools/citations; dedupe works.
- [ ] Out-of-set/hallucinated citations are dropped internally; no error field
      or UI branch emitted; unavailable positions produce honest fallback data.
- [ ] No `truncated`/`partial` field or marker exposed by API; truncated
      entries remain counted as recalled.
- [ ] `gofmt -l` empty; vet exit 0; affected package suites and `pkg/architecture`
      pass; no files outside scope modified.

## STOP conditions

- Existing memory instruction freeze has no persistence seam that can store a
  manifest without breaking prompt-cache byte stability or requiring an
  old-session migration.
- Generic `read_file` results stop carrying absolute line numbers, or a
  shell-grep fixture cannot be resolved from persisted data even with the
  session-project-directory rule in Step 3; report the exact tool result shape and
  stop. (Individual unresolvable grep hits are skipped, not a STOP.)
- The collector would require importing `pkg/tui` into `gateway` or vice versa
  (violates architecture rules); report and stop.
- A cited entry cannot be matched to a stored source snapshot without reading
  files live; report the snapshot gap rather than adding a live-read fallback.

## Maintenance notes

- The recall collector must remain the single source for TUI/Web/VS Code and
  for future auto-injection optimization; do not duplicate metric logic in
  surfaces.
- When memory injection budgets or pending-note cleanup change, update the
  manifest writer in the same change and preserve the original-absolute-file
  line-number rendering of injected summaries/pending notes; otherwise recalls
  will drift. Plans 590/591 rely on this rendering remaining intact.
- Plan 583 supplies structured citations; plan 584 must not re-parse the old
  `<oai-mem-citation>` tag format for new sessions.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `c69bd1e8`）：REVISE，P584-1/2 MAJOR（`MiddleTokens` 按字节中切、pending notes 整体截断，“逐行原文件行号”必须行感知重写且与“包含内容不变”自相矛盾；仓库没有独立 grep 工具——grep 走 `shell`→`FilterGrep` 两种输出形态，`files_read.go`/`files_grep.go` 不存在）；P584-3…8 MINOR（“两行 citation”不实、持久化 seam 未钉、收集器承载包未定、聚焦模式漏新测试、子代理枚举/归属来源未指名、Step 3/4 Verify 无命令）。
- 第 2 轮：原 8 条全部 CLOSED；新增 P584-9 MAJOR（`ShellInput` 根本没有 `cwd` 参数，真实 cwd 是调用期 `WorkingDir(ctx)`，我写的 workspace-root 兜底会把项目本地 `memories/…` 误记为召回）；P584-10…13 MINOR（manifest key 无公共前缀、`fb_runs` 无 agent 列、v1 去重残句、百分比/时间格式未钉）。
- 第 3 轮：P584-9/11/12/13 CLOSED；P584-10 OPEN（一处编辑未落地：Step 2 key 行仍旧格式）+ P584-14/15 MINOR（STOP 与 Current state 残句）。
- 第 4 轮：P584-10/14/15 CLOSED，无新发现 → **APPROVE**。wire shape（snake_case，Step 1）已同步钉进 585/586。

## Implementation Status（2026-12-27，execute）

- 执行器 `zhipuai/glm-5.3-flash@max`，worktree `.worktrees/exec-584-recall-collector`，提交 `55f57289`（主体，13 文件 +3169/−47）+ `d084d910`（修订：网关测试归位），基线 `c69bd1e8`。
- 评审 **APPROVE**（一轮修订后；tech lead 在 worktree 亲跑）：gofmt 空；vet 五包 0；聚焦 `MemoryRecall|MemoryCitation|SessionMemories|Manifest|Normaliz` 47 PASS / 0 FAIL；全量 memory 8.5s / state 9.9s / turn 6.9s / gateway 21.3s / run 77.2s ok；architecture ok；wire tags 与 Step 1 逐键一致；manifest key = instruction key + `|manifest`；`FreezeSessionPromptStateWithManifest`（单事务）/ `ListSessionPromptStateByPrefix` 落在 `pkg/state/session_store.go`；伪造引用丢弃、unseen 诚实不可用、重引用去重、shell-grep 非 memory 路径跳过均有断言。
- 已接受偏差：① `pkg/run/skills.go` 的 `sessionPromptStateMemoryInstruction` 改为引用 `memory.MemoryInstructionStateKey`（单一拼写）；② `pkg/architecture/testdata/sqlite_sql_snapshot.json` +3 条 SELECT（查询快照非 schema）；③ 截断 marker 的 token 数改为反映行吸附后实际隐藏的字节；④ 同一文件多次到达保留最早到达的 kind/source/tokens；⑤ `TestSessionMemories*` 原落在 `memories_api_test.go`，修订轮按架构规则（文件名 ≤2 下划线，`api_extra_sessions_test.go` 不可建）移到既有同类归宿 `api_routes_test.go`（该文件已承载 `api_extra_sessions.go` 的 handler 测试），`memories_api_test.go` 恢复为基线字节。
- 已 ff-only 落 dev（`d084d910`）；worktree 与分支已删，未 push。584 落地后的收集器签名：`memory.NewRecallCollector(store, roots) (*RecallCollector, error)` / `Collect(ctx, sessionID) (*MemoryRecall, error)`。
