# Plan 583: 记忆引用改用可见的结构化工具与用户友好的消息卡

- **Generated and delivered by**: zhipuai/glm-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca -- pkg/memory/citations.go pkg/memory/citations_test.go pkg/memory/templates/read_path.md pkg/tool/session_tools.go pkg/tool/notification.go pkg/tool/format.go pkg/tool/display_header.go pkg/tool/header_parts.go pkg/tool/header_parts_test.go pkg/tool/card_facts.go pkg/tool/card_actions_test.go pkg/tool/testdata/header_actions.json pkg/tool/testdata/card_labels.json pkg/run/memory_llm.go pkg/run/memory_llm_test.go pkg/run/llm_middleware_test.go pkg/run/runner.go pkg/run/orchestration_llm.go pkg/run/orchestration_llm_test.go pkg/llm/blank_output.go pkg/llm/blank_output_test.go pkg/tui/reducer.go pkg/tui/reducer_test.go pkg/tui/render.go pkg/tui/render_test.go frontend/src/components/chat/ConversationTurn.vue frontend/src/components/chat/ConversationTurn.test.ts frontend/src/components/chat/ToolCallCard.vue frontend/src/components/chat/ToolCallCard.test.ts frontend/src/locales/toolHeader.ts frontend/src/locales/toolHeader.test.ts ai-elements-vue/packages/elements/src/tool/headerWords.ts editors/vscode/webview/src/components/ThreadView.vue`
> and `git status --porcelain` on the same paths. On any content mismatch
> against "Current state", STOP.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none
- **Category**: feature / architecture / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

Owner ruling 2026-12-27: the long-term citation channel is a **structured memory
citation tool** (not the fixed `<oai-mem-citation>` tag block in assistant free
text). The tag contract is a stringly-typed protocol; malformed tags or wrong
child tags lose citations. A tool schema lets the runtime validate structure
before the transcript uses it.

The tool is **visible to the user** — do not hide it. TUI, VS Code, and Web
must draw a user-friendly message card for it in the transcript (live and
replay). The card must speak plain user language, hide the internal tool
name/schema/JSON, and follow the existing card design language on each surface:
minimal, elegant, readable, and visually consistent. It should not look like a
raw developer/JSON payload or an implementation trace.

The card also naturally separates reasoning segments around the tool call; do
not add hidden-step coalescing for this tool.

Plans 584 (collector), 590 (prompt slimming) and 591 (pending notes) build on
this plan: 584 reads the persisted `memory_citation` part this plan keeps, and
590/591 must preserve the prompt rules this plan writes.

## Current state

All excerpts below are verbatim from `5a43e2ca`; the drift check compares the
working tree against that commit.

- `pkg/memory/templates/read_path.md` — the summary rule is on **line 14** and
  the tag contract on lines 32-47 (the file ends with the MEMORY_SUMMARY block,
  lines 49-53):
  ```
  14  - memory_summary.md - already provided below; do not open it again.
  ...
  32  <oai-mem-citation>
  ```
- `pkg/memory/citations.go` — tag parser/filter (`CitationStreamFilter`,
  `StripAndParseCitations`, `ParseMemoryCitation`) and the UUID helper
  `ValidMemoryCitationThreadIDs` (line 229). Nothing outside `pkg/run` reads the
  tag parser; persisted citations are parsed by
  `pkg/state/message_parts.go:420-446` (`ParseMemoryCitationPart`), not by it.
- `pkg/run/memory_llm.go:562-668` — `memoryCitationLLM` / `wrapMemoryCitationLLM`
  filter chunks, strip the tag, parse it, write `msg.MemoryCitation`, and are
  the **only production caller** of usage accounting (lines 614-620):
  ```go
  for _, id := range memory.ValidMemoryCitationThreadIDs(citation) {
      ... _ = w.store.UpdateUsage(ctx, sessionIDs, 0)
  ```
  `pkg/run/runner.go:1022` installs the wrapper:
  ```go
  llmClient = wrapMemoryCitationLLM(llmClient, r.Config(), r.MemoryStore)
  ```
- Tool execution and turn end live in `pkg/run/orchestration_llm.go`:
  `executeToolCalls(ctx, calls, toolMap)` (line 1914) is called at lines 516,
  1202 and 1652; after tool results the loop asks the model again unless
  `shouldStopAfterToolResult` (line 1359) is true, which only reads the
  test-only `stopAfterToolResultKey`. `isEmptyAssistantResult` (3156) treats a
  message with tool calls as non-empty; `citationOnlyAssistant` (3171) is the
  tag-era special case. `pkg/llm/blank_output.go:33-51` (`BlankResultError`)
  has the matching `res.Message.MemoryCitation != nil` clause.
- The final assistant message carries provenance unchanged:
  `pkg/agent/agent.go:292` (`MemoryCitation: cloneMemoryCitation(iterationResult.lastMessage.MemoryCitation)`)
  and `pkg/turn/session.go:436` (`assistant.MemoryCitation = in.Result.MemoryCitation`).
  `pkg/llm/llm.go:382-399` owns `MemoryCitation` / `MemoryCitationEntry`;
  `pkg/state/message_parts.go` serializes the `memory_citation` part.
- Memory tools are built in `pkg/tool/session_tools.go` (`newDedicatedMemoryTools`,
  line 1218). Tool metadata is a **by-name map** (lines 97-113); a tool missing
  from it is serialized by the scheduler and its body may fall back to raw
  output in `pkg/tool/format.go:3602-3613` (`toolBodyHasOwnReading`):
  ```go
  "memories_read": {"Use when reading a specific memory file", event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}},
  ```
- Card policies: `pkg/tool/notification.go:246` (`ToolStepUserVisible`),
  `pkg/tool/display_header.go:123` (`ToolStepHeadOnly`),
  `pkg/tool/header_parts.go:26` (`DisplayHeaderParts`) and `:794`
  (`HeaderActions`, a closed English action vocabulary), `pkg/tool/card_facts.go`
  (structured facts). The vocabulary is pinned by goldens
  `pkg/tool/testdata/header_actions.json`, `pkg/tool/testdata/card_labels.json`
  (`pkg/tool/header_parts_test.go:483-499`, `pkg/tool/card_actions_test.go:20-49`)
  and by `frontend/src/locales/toolHeader.test.ts`, which requires a Chinese
  word with no ASCII letters for every action in
  `ai-elements-vue/packages/elements/src/tool/headerWords.ts` (re-exported by
  `frontend/src/locales/toolHeader.ts`).
- Card facts already persist for replay through the generic tool step
  (`pkg/turn/session.go:565-570`, `pkg/state/message_parts.go:361-366`,
  `pkg/tui/reducer.go:612`); TUI draws tool cards with `FrameTool` in
  `pkg/tui/render.go`; Web/VS Code use shared `frontend/src/components/chat/ToolCallCard.vue`
  / `ConversationTurn.vue`.
- Architecture ratchets (`pkg/architecture/cache_test.go`): `agent` imports only
  `llm`; `tool` fan-out 9 and `run` fan-out 15 are at their ceilings; a new
  `X.go` needs `X_test.go` (`TestTestFilesCorrespondToProductionFiles`). None of
  the packages this plan edits may gain a new `pkg/...` import.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run ./pkg/llm ./pkg/tui` | exit 0 |
| Go focused tests | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run ./pkg/llm ./pkg/tui -run 'Citation|MemoryCitation|HeaderActions|CardFactsLabels|BlankResult' -count=1 -v` | ok, and the named tests below actually run (never `no tests to run`) |
| Go full affected | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/memory ./pkg/tool ./pkg/run ./pkg/llm ./pkg/tui ./pkg/architecture -count=1` | ok |
| Frontend | `cd frontend && pnpm typecheck && pnpm exec vitest run src/components/chat/ConversationTurn.test.ts src/components/chat/ToolCallCard.test.ts src/locales/toolHeader.test.ts && pnpm build` | exit 0, tests pass |
| VS Code webview | `cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run src/components/ThreadView.test.ts && pnpm build` | exit 0 |

**Regex note (P583-01):** Go's `-run` takes an RE2 pattern; `\|` is a literal
pipe, not alternation. Write the focused pattern with an unescaped `|`:
`-run 'Citation|MemoryCitation|HeaderActions|CardFactsLabels|BlankResult'`. Confirm
with `-v` that tests actually ran.

## Scope

**In scope**:
- `pkg/memory/citations.go`, `pkg/memory/citations_test.go`,
  `pkg/memory/templates/read_path.md`
- `pkg/tool/session_tools.go`, new `pkg/tool/memory_citation_tool.go` +
  `memory_citation_tool_test.go`, `pkg/tool/notification.go`,
  `pkg/tool/format.go`, `pkg/tool/display_header.go`,
  `pkg/tool/header_parts.go`, `pkg/tool/header_parts_test.go`,
  `pkg/tool/card_facts.go`, `pkg/tool/card_actions_test.go`,
  `pkg/tool/testdata/header_actions.json`, `pkg/tool/testdata/card_labels.json`
- `pkg/run/memory_llm.go`, `pkg/run/memory_llm_test.go`,
  `pkg/run/llm_middleware_test.go`, `pkg/run/runner.go`,
  `pkg/run/orchestration_llm.go`, `pkg/run/orchestration_llm_test.go`
- `pkg/llm/blank_output.go`, `pkg/llm/blank_output_test.go`
- `pkg/tui/reducer.go`, `pkg/tui/render.go` and their existing test files
  `pkg/tui/render_test.go` / `pkg/tui/reducer_test.go` (a new `X_test.go`
  without a paired `X.go` fails `pkg/architecture`'s
  `TestTestFilesCorrespondToProductionFiles`)
- `frontend/src/components/chat/ToolCallCard.vue`, `ConversationTurn.vue`,
  their tests; `frontend/src/locales/toolHeader.ts`,
  `frontend/src/locales/toolHeader.test.ts`,
  `ai-elements-vue/packages/elements/src/tool/headerWords.ts`;
  `editors/vscode/webview/src/components/ThreadView.vue` only if the shared
  component needs a host wiring change

**Reference only — do not modify**: `pkg/llm/llm.go`, `pkg/agent/agent.go`,
`pkg/turn/session.go`, `pkg/state/message_parts.go`,
`pkg/gateway/api_extra_sessions.go`, `frontend/src/lib/api.ts` (they already
carry `MemoryCitation` from the final assistant message; this plan keeps that
path intact).

**Out of scope**:
- Recall collector/API and read-only recall UI (plans 584–586).
- Line-number rendering of injected summaries/pending notes (plans 584/590/591).
- `present_files` card/behavior — keep exactly as-is; no changes.
- Old-session backfill or migration of previously stored citations.

## Steps

### Step 1: Define one visible structured citation tool

Make the citation tool the single new-turn channel, replacing the tag block.
Internal name: `report_memory_citations` (the name is never shown in the card).
Export the name as a constant in `pkg/memory` (`MemoryCitationToolName`) so
`pkg/tool` and `pkg/run` share one spelling without a new import edge.

- Input schema (strict JSON, additional properties rejected):
  - `entries`: array of `{path, line_start, line_end, note}`; `path` is a
    model-visible memory path (`memory_summary.md`, `global/memory_summary.md`,
    `extensions/ad_hoc/notes/...`, `global/extensions/ad_hoc/notes/...`,
    `MEMORY.md`, `rollout_summaries/...`, `skills/.../SKILL.md`); `line_start`
    and `line_end` are integers, 1-indexed, inclusive, `line_end >= line_start`,
    referring to original file line numbers; `note` is a short string (≤ 200
    bytes after trim).
  - `rollout_ids`: optional array of UUID strings.
- Add one pure validator in `pkg/memory/citations.go`:
  `ValidateCitationToolArgs(args json.RawMessage) (valid []llm.MemoryCitationEntry, rolloutIDs []string, dropped int)`.
  It parses strictly, drops entries with a missing/blank path, non-integer or
  `< 1` line numbers, `line_end < line_start`, a note over 200 bytes, or an
  unknown field, and canonicalizes UUIDs through the existing
  `ValidMemoryCitationThreadIDs` logic. Both the tool handler and the run loop
  call this one function.
- Register the tool in `newDedicatedMemoryTools` next to the `memories_*` tools
  (same gate: memory enabled and not a batch project), with a description that
  tells the model to call it **when it actually used a memory file in the
  answer**, once per answer, and never to echo its arguments in prose. Add it to
  the by-name metadata map with
  `event.ToolMeta{ReadOnly: true, ConcurrencySafe: true}` and category `memory`
  so it never prompts for approval and is not serialized behind other reads
  (the usage-counter write it triggers is bookkeeping, not a user-visible
  mutation).
- Tool handler (new `pkg/tool/memory_citation_tool.go`): validate with the
  shared validator; return a fixed model-facing text — `Recorded N memory citation(s).`
  with N = valid entries, or `No valid memory citation recorded.` — and never
  echo the entries. Build the card facts (Step 2) from the **valid** entries and
  persist them on the tool step through the existing facts mechanism.
- In `pkg/memory/templates/read_path.md`: delete the `<oai-mem-citation>`
  block (lines 32-47) and replace it with two sentences: call
  `report_memory_citations` once with every memory file you actually used; cite
  an injected summary or pending note by the line numbers shown beside its
  lines (if none are shown, do not guess — cite only what you read with
  `memories_read`). Rewrite line 14 so the summary is not described as
  non-citable, e.g.
  `- memory_summary.md - already provided below; do not open it again, but cite it by the line numbers shown beside its lines when you used it.`

**Verify**: `go test ./pkg/memory -run 'Citation' -count=1 -v` runs
`TestValidateCitationToolArgs*` (new) and `TestValidMemoryCitationThreadIDs*`;
`go test ./pkg/tool -run 'MemoryCitationTool' -count=1 -v` runs
`TestMemoryCitationToolSchemaIsStrict`, `TestMemoryCitationToolDropsInvalidEntries`,
`TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`; `read_path.md` has no
`<oai-mem-citation>`.

### Step 2: Produce user-friendly structured card facts

The structured tool call renders as a clean, calm card on all three surfaces —
never a raw JSON dump, the internal tool name, or internal field names.

- Head (identical words on TUI, Web, VS Code): one **fixed** action word
  `Used memory`; target = the single entry's short path with the existing
  suffix convention (`line N` / `lines N-M`), or for several entries the first
  entry's short path followed by ` +N` (N = remaining entries, e.g.
  `memory_summary.md +1`). Counts are never part of the action word: actions
  are translation keys (`HEADER_ACTION_ZH`), so `Used 2 memories` cannot be
  worded. Add `Used memory` to `HeaderActions()`, to both goldens, and its
  Chinese word `已使用记忆` to `headerWords.ts` (and `frontend/src/locales/toolHeader.ts`
  if it does not re-export that table).
- Body rows: one row per valid entry — short path, `line N` / `lines N-M`, and
  the note only when it reads naturally; no raw JSON, no
  `report_memory_citations`, no schema keys (`entries`, `line_start`,
  `line_end`, `rollout_ids`), no middle-dot separators; long content wraps or
  ellipsizes using existing card conventions. Empty body when nothing is valid.
- Policies: `ToolStepUserVisible` → true, `ToolStepHeadOnly` → false (it has
  rows), `toolBodyHasOwnReading` → true so `format.go` never falls back to the
  raw tool output. Use the existing `card_facts.go` structure so the facts
  persist on the step (`FactsJSON`/`ToolDisplay`) and replay draws the same card.
- Invalid entries never reach the card; zero valid entries still render the
  head with an empty body (the model-facing result says nothing was recorded).
- Design bar: existing tool card components and typography (`FrameTool`
  renderer; `ToolCallCard.vue`/`ConversationTurn.vue`), calm spacing, subtle
  borders/colors already in the design system, readable row rhythm, consistent
  expanded/collapsed behavior where the surface has one. No second card
  framework, no debug-console look. Read-only: no edit, delete, approve or
  toggle actions.

**Verify**: `go test ./pkg/tool -run 'HeaderActions|CardFactsLabels|MemoryCitationTool' -count=1 -v`
→ `TestHeaderActionsGolden` and `TestCardFactsLabelsGolden` (`card_actions_test.go:34`)
pass with the new word, `TestMemoryCitationToolCardFacts*` asserts one/multiple/empty cases and
that `report_memory_citations`, `entries`, `line_start`, `rollout_ids` never
appear in the rendered head/rows; frontend
`pnpm exec vitest run src/locales/toolHeader.test.ts src/components/chat/ToolCallCard.test.ts src/components/chat/ConversationTurn.test.ts`
passes with new cases rendering the same head/rows in Web; webview
`ThreadView.test.ts` passes with the same card; TUI
`TestMemoryCitationCardRendersHeadAndRows` and `TestMemoryCitationCardReplayDrawsSameCard`
pass.

### Step 3: Attach validated tool arguments to the assistant message that carries the call

Keep the existing `llm.MemoryCitation` / `MemoryCitationEntry` shape and the
`memory_citation` message part so plan 584's collector keeps one data model.

Facts the design rests on (all in `pkg/run/orchestration_llm.go` at `5a43e2ca`):
the provider response is appended to the session by value at `:1184`
(`session = append(session, *res.Message)`) and flushed to the transcript at
`:1189` **before** `executeToolCalls` runs at `:1202`; the test-only
`shouldStopAfterToolResult` branch (`:1241-1249`) returns a synthetic
`llm.AssistantMessage(llm.Text("done"))` as the turn's final message, and
`pkg/agent/agent.go:351` takes the `lastMessage` path (`:289-292` copy
`Parts`/`MemoryCitation`, `:352` `lastMessage: msg.Message`) **only when the
returned message has no tool calls** — one that still has them is re-executed
by the agent's own `handleToolCall` (`:357-368`) and followed by another model
call. So the merge must happen before `:1184`, the turn must not end through
the synthetic-`done` branch, and the returned message must carry no tool calls.

- Add one helper in `pkg/run/memory_llm.go`:
  `mergeCitationToolCalls(ctx context.Context, msg *llm.Message, calls []llm.ToolCall, store *memory.Store)`.
  It runs the shared validator over every `report_memory_citations` call's
  arguments, merges valid entries into `msg.MemoryCitation` (dedupe identical
  `path+range+note`, keep order), and when the store is non-nil calls
  `store.UpdateUsage(ctx, rolloutIDs, 0)` once with the canonical rollout ids —
  this replaces the usage accounting the removed wrapper did at
  `memory_llm.go:614-620`, which the memory selection order depends on
  (`pkg/memory/store.go:137,149,161`).
- Merge point: in the tool-call branch, right after the dispatched-executor
  `reconcile` (`:1181-1183`) and **before** `session = append(session, *res.Message)`
  (`:1184`), call the helper with `res.Message` and `res.Message.ToolCalls`.
  The appended copy and the flushed row (`:1189`) then both carry the
  `memory_citation` part on the row that holds the citation tool call — which is
  where plan 584's collector and the gateway's per-message DTO
  (`pkg/gateway/api_extra_sessions.go:1152-1154`) read it. Accounting happens
  exactly once per response; the two replay sites (`:516`, `:1652`) re-execute
  persisted calls after a resume and must **not** merge or account again (the
  old wrapper never saw a replay either).
- Turn end: add a predicate `citationToolEndedTurn(results)` — true when the
  batch's executed calls are only `report_memory_citations` (a mixed batch
  continues the loop normally; its citation result is already recorded). Right
  after the tool-result flush (`:1240`), when the predicate is true, return a
  result built like the existing stop-after branch but with the **real
  answer**: `Message` = a shallow copy of `res.Message` with `ToolCalls` set to
  nil (text and the merged `MemoryCitation` stay on the copy), `StopReason:
  res.StopReason`, `attachBilledUsage(&billedUsage, resolved)`, and
  `Session = append([]llm.Message(nil), session...)` **without appending the
  message again** (the original, with its tool call, is already in `session`
  from `:1184`, followed by its tool results). The `ToolCalls` must be cleared:
  `pkg/agent/agent.go:351` returns `lastMessage` only when the message carries
  no tool calls — a returned message that still has them is re-executed by the
  agent's own `handleToolCall` (`:357-368`) and followed by one more model
  call, which would run the citation tool twice, duplicate its tool result and
  leave `Result.MemoryCitation` nil. Every existing orchestrator return path
  already returns a message without tool calls; keep that contract. Do not
  touch `shouldStopAfterToolResult`, `agent.go` or `turn/session.go`:
  `agent.go:292` then reports `MemoryCitation` and the real answer text, and
  `turn/session.go:436` attaches it to the persisted final assistant message
  (the transcript's append-only writer skips rows already flushed).
  `isEmptyAssistantResult` (`:3156`, only called at `:1116` on the tool-call-free
  provider response) never sees the returned copy; the citation part is already
  on the `:1189` row, so a text-less citation answer needs no extra guard.
- Delete `citationOnlyAssistant` (`orchestration_llm.go:3171`) and its four
  uses, which were the tag-era "a citation-only message is invisible" guards:
  at `:634` (append the resolved message to the session), `:1135` (append
  before steer delivery) and `:1156` (append to the transcript flush) drop the
  `!citationOnlyAssistant(...)` condition and always append — a message that
  carries the citation tool call is a real visible step and must land in the
  session and transcript; at `:3160` (`isEmptyAssistantResult`) drop the
  `|| citationOnlyAssistant(res.Message)` clause outright (the copy never
  reaches this check and no middleware sets `MemoryCitation` on a provider
  response once the tag wrapper is gone). Also delete the `res.Message.MemoryCitation != nil`
  clause in `pkg/llm/blank_output.go:37` and rewrite the table case
  `TestBlankResultErrorLeavesMemoryCitationOnlyAlone`
  (`pkg/llm/blank_output_test.go:95`) accordingly: that middleware sees the raw
  provider response, where a message with tool calls already returns early.
  Rewrite `TestCitationOnlyAssistantAfterToolResultEndsTurnCleanly`
  (`orchestration_llm_test.go:15094-15110`) as `TestCitationToolResultEndsTurnCleanly`
  on the new path: one provider call; the returned `Result.Message` is a
  shallow copy **without `ToolCalls`** carrying the answer text and the merged
  `MemoryCitation` (so `agent.go:351` takes the `lastMessage` path and nothing
  re-executes the call); `Result.Session` contains the original message with
  its tool call exactly once, followed by the tool result; the transcript
  holds that row.

**Verify**: `go test ./pkg/run -run 'CitationTool|MemoryCitation' -count=1 -v`
→ `TestCitationToolResultsMergeOntoAssistantMessage` (valid + invalid mix: only
valid entries on `msg.MemoryCitation`, duplicates collapsed),
`TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds` (one
`UpdateUsage` per response; a replayed batch does not account),
`TestCitationToolResultEndsTurnCleanly` (no extra provider call; the returned
copy has no `ToolCalls` and carries the citation; a mixed batch continues the
loop), and the merge
sits before the `:1184` append; `go test ./pkg/llm -run 'BlankResult' -count=1`
passes with the clause removed.

### Step 4: Remove the tag contract from new turns

- Remove the `<oai-mem-citation>` instructions from `read_path.md` (Step 1).
- Remove `wrapMemoryCitationLLM` from `runner.go:1022` and delete
  `memoryCitationLLM` / `wrapMemoryCitationLLM` together with their two
  tag-era helpers `stripMessageCitations` (`memory_llm.go:626`, the only
  caller of `memory.StripAndParseCitations`) and `mergeMessageCitation`
  (`memory_llm.go:645`, orphaned once the wrapper goes) from
  `pkg/run/memory_llm.go`; keep `mergeCitationToolCalls` (Step 3) in that file.
- In `pkg/memory/citations.go` delete `CitationStreamFilter`,
  `StripAndParseCitations`, `ParseMemoryCitation` and the tag constants; keep
  `ValidMemoryCitationThreadIDs` and add `ValidateCitationToolArgs` (Step 1).
  The file keeps its name so `citations_test.go` still pairs with it; rewrite
  that test file for the two survivors. No legacy data needs the tag parser:
  stored citations are parsed by `pkg/state/message_parts.go`.
- Update `pkg/run/memory_llm_test.go` and `pkg/run/llm_middleware_test.go`:
  delete the wrapper/stream-filter tests and the `citationTestConfig` /
  `citationOnlyAttempt` / `citationOnlyMarkup` helpers; keep the chain-order
  test minus the wrapper line. Keep `newCitationTestStore` if the new merge
  tests use it.
- `MemoryCitation` structured part stays the source for plan 584's collector.

**Verify**: `grep -Rn "oai-mem-citation" pkg/memory/templates pkg/llm pkg/run pkg/tool pkg/agent pkg/turn --include='*.go' --include='*.md'`
→ no matches; `grep -Rn "wrapMemoryCitationLLM\|memoryCitationLLM\|stripMessageCitations\|mergeMessageCitation\|StripAndParseCitations\|CitationStreamFilter\|citationOnlyAssistant" pkg --include='*.go'`
→ no matches; `grep -Rn "ValidMemoryCitationThreadIDs\|ValidateCitationToolArgs" pkg --include='*.go' | grep -v _test`
→ only `pkg/memory/citations.go`, `pkg/tool/memory_citation_tool.go` and
`pkg/run/memory_llm.go` (the validator's two callers).

## Test plan

- `pkg/memory`: validator cases (strict fields, line ranges, note cap, UUID
  canonicalization, unknown field rejection); `ValidMemoryCitationThreadIDs` kept.
- `pkg/tool`: `TestMemoryCitationToolSchemaIsStrict`,
  `TestMemoryCitationToolDropsInvalidEntries`,
  `TestMemoryCitationToolMetaIsReadOnlyAndConcurrencySafe`,
  `TestMemoryCitationToolResultNeverEchoesEntries`,
  `TestMemoryCitationToolCardFactsOneEntry` / `...MultipleEntries` / `...NoValidEntry`,
  `TestMemoryCitationToolCardTextHasNoInternalNames`, updated
  `TestHeaderActionsGolden` and card-labels golden.
- `pkg/run`: `TestCitationToolResultsMergeOntoAssistantMessage`,
  `TestCitationToolUsageAccountingUpdatesOnlyValidRolloutIds`,
  `TestCitationToolResultEndsTurnCleanly`, plus the existing
  `TestMemoryInstruction*` chain-order tests without the wrapper.
- `pkg/llm`: `BlankResultError` table without the `MemoryCitation` clause.
- `pkg/tui` (`render_test.go` / `reducer_test.go`): head/rows rendering, no raw JSON
  or tool name, replay draws the same card, visible card separates thinking
  blocks (no coalescing).
- Frontend `ToolCallCard.test.ts` / `ConversationTurn.test.ts`,
  `toolHeader.test.ts` (the new action has a Chinese word), webview
  `ThreadView.test.ts`.

## Done criteria

- [ ] `go test ./pkg/tool -run 'MemoryCitationTool' -count=1 -v` lists and passes
      the tool schema/meta/facts tests; the tool is registered under the same
      gate as `memories_*` and its meta is `ReadOnly: true, ConcurrencySafe: true`.
- [ ] `grep -n "Used memory" pkg/tool/header_parts.go pkg/tool/testdata/header_actions.json ai-elements-vue/packages/elements/src/tool/headerWords.ts`
      → one hit per file; `pnpm exec vitest run src/locales/toolHeader.test.ts` passes.
- [ ] Card tests on TUI, Web and VS Code assert the head `Used memory` + target,
      one row per entry, and that `report_memory_citations`, `entries`,
      `line_start`, `line_end`, `rollout_ids` do not appear in rendered text.
- [ ] `read_path.md` line 14 no longer describes the summary as non-citable and
      the file contains no `<oai-mem-citation>`:
      `grep -c "oai-mem-citation" pkg/memory/templates/read_path.md` → `0`.
- [ ] `go test ./pkg/run -run 'CitationTool' -count=1 -v` passes the three
      named tests; `grep -n "UpdateUsage" pkg/run/memory_llm.go` → exactly one
      call site inside `mergeCitationToolCalls`.
- [ ] `grep -Rn "wrapMemoryCitationLLM\|memoryCitationLLM\|stripMessageCitations\|mergeMessageCitation\|StripAndParseCitations\|CitationStreamFilter\|citationOnlyAssistant" pkg --include='*.go'`
      → no matches; `go test ./pkg/memory ./pkg/tool ./pkg/run ./pkg/llm ./pkg/tui ./pkg/architecture -count=1` → ok.
- [ ] `gofmt -l cmd pkg third_party plugins` → empty; `go vet` on the five packages → exit 0;
      frontend and webview typecheck/tests/build pass; `git status --porcelain`
      lists only files in Scope.

## STOP conditions

- Merging citations requires editing `pkg/agent/agent.go`, `pkg/turn/session.go`
  or `pkg/state/message_parts.go` (the final-message path does not carry
  `MemoryCitation` as the excerpts show); report the exact mismatch.
- Any change would add a `pkg/...` import to `pkg/run`, `pkg/tool`, `pkg/llm`
  or `pkg/tui`, or `go test ./pkg/architecture` fails for a reason this plan
  did not name (fan-out ceiling, layer edge, test-file pairing).
- The card pipeline cannot render the facts on one surface without a second
  card framework; report the exact path and stop.
- Removing the tag filter breaks persisted transcript replay in a way that
  needs an old-session migration (owner ruled no old-session migration).
- A card change would require touching `present_files` behavior; stop — that
  behavior is explicitly frozen.

## Maintenance notes

- Keep card facts/header mapping in the shared tool card pipeline so TUI, Web
  and VS Code display the same words; do not implement per-surface ad-hoc
  rendering.
- Keep the `MemoryCitation` JSON shape compatible with `pkg/state/message_parts.go`
  and gateway session DTOs; plan 584 reads it.
- Do not add hidden-tool behavior or reasoning coalescing for this tool; it is
  intentionally visible.
- Plans 590/591 rewrite `read_path.md` and injection rendering; they must keep
  the tool-call rule and the citable-summary sentence this plan writes.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（minimax-m4 冷读）：REVISE，P583-01…11（4 BLOCKER：`-run` 正则假绿、`orchestration_llm_test.go` 越界、`UpdateUsage` 唯一调用点将丢失、引用合并 owner 写错包；3 MAJOR：回合收口与工具结果未定义、动作词闭集/goldens/locale 不在 Scope、tag 解析器去留自相矛盾；4 MINOR）。按发现重写。
- 第 2 轮（zhipuai/glm-5.3-flash 闭环复审）：P583-01…11 全部 CLOSED；新增 P583-12…20（2 BLOCKER：`shouldStopAfterToolResult` 分支返回合成 `done`、新 TUI 测试文件无配对生产文件；2 MAJOR：merge 点在 append/flush 之后、`citationOnlyAssistant` 四处调用点；5 MINOR）。已修订。
- 第 3 轮：P583-12…20 全部 CLOSED；新增 P583-21 BLOCKER（`agent.go:351` 对带 `ToolCalls` 的返回消息会重执行并再调模型）→ 收口改为返回清空 `ToolCalls` 的浅拷贝。第 4 轮：P583-21 CLOSED，P583-22 MINOR（`:3160` 子句理由不成立）→ 直接删项 → **APPROVE**，可派发执行器。

## Implementation Status（2026-12-27，execute）

- 执行器 `zhipuai/glm-5.3-flash@max`，worktree `.worktrees/exec-583-citation-tool`，分支 `exec-583-citation-tool`，提交 `aa4052da`（主体）+ `d21589fd`（修订：宿主 zh-cn 翻译），基线 `5a43e2ca`，37 + 1 文件。
- 评审 **APPROVE**（一轮修订后；tech lead 在 worktree 亲跑）：gofmt 空；vet 五包 0；聚焦 `Citation|MemoryCitation|HeaderActions|CardFactsLabels|BlankResult` 五包 ok；全量 memory 6.5s / tool 57.6s / run 81.3s / llm 14.4s / tui 235.5s ok；前端 typecheck + 聚焦 63 用例 + 全量 219 文件/2115 用例 + build；webview typecheck + 聚焦 25 + 全量 13 文件/213 用例 + build；扩展宿主 typecheck + 189 用例（188 过、1 既有 skip、0 失败）；四条 grep 判据达成（tag 0、旧符号 0、`UpdateUsage` 唯一调用点、`Used memory` 三处）。`./pkg/architecture` 仅 `TestTestFilesCorrespondToProductionFiles` 红，为基线 `5a43e2ca` 预存缺陷（`pkg/llm/{anthropic,google,openai}/max_tokens_test.go` 无配对生产文件），与本计划无关。
- 已接受偏差（均为注册新内置工具的机械后果，逐 hunk 核过为最小改动）：① 新文件命名 `pkg/tool/memory_citation{,_test}.go`（计划名含两个下划线，触发架构文件名棘轮）；② 工具调用句渲染自 `pkg/memory/instruction.go` `readPathToolGuidance`（仅暴露记忆工具时；`read_path.md` 保留可引用摘要句、无 tag）——590/581 已同步；③ 三端审批标题封闭枚举各加一项（`pkg/tui/overlays.go`、`frontend/src/lib/approvalGates.ts`、`frontend/src/locales/index.ts`、`editors/vscode/src/approvalText.ts` + zh-cn bundle）；④ `pkg/run/capture_test.go` 文件数 pin 37→38、`pkg/tool/request_permissions_test.go` 字段枚举；⑤ 单行范围文案 `lines N`（沿用既有后缀表）。
- 修订轮：宿主 l10n 测试红（`approvalText.ts` 新句无 zh-cn 翻译）→ `d21589fd` 补翻译，宿主套件 0 失败。
- 注意：`editors/vscode/pnpm-lock.yaml` 会被 pnpm 预运行安装回退重新生成（未跟踪产物），合并前忽略。583 与 587 都改了 `pkg/tui/overlays.go`（583 仅审批标题表一项）与 `pkg/tui/render.go`（不同区域），合并时注意。**已于 2026-12-27 按 owner 裁决 ff-only 落 dev（`d21589fd`），worktree 与分支已删，未 push。**
