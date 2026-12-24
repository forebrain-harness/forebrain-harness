# Plan 563: Rebuild web and VS Code message cards around one turn activity line

- **Generated and delivered by**: alibaba/deepseek-v4.1-flash-1017@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: work only in the assigned git worktree and commit
> there on its own branch; never push or merge. The placeholder work disclosed
> below is now committed as `cdfd77f4` and must remain intact. Run the drift
> check and baseline reproduction before editing. Implement the shared
> projection before changing either surface. If a STOP condition occurs, stop
> and report; do not replace the design with a local CSS patch.

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: none; placeholder work is committed as `cdfd77f4`
- **Category**: UI/UX redesign + bug fix
- **Planned at**: dev `93f9002183eb4b93cd26dcfcc006cf1059adf39e`, 2026-12-22

## Owner contract

1. Walk through, redesign and fix the VS Code chat message cards shown in the
   three supplied screenshots, not merely their red text.
2. Verbatim ruling: 「一轮对话中，除收尾的、汇报结果的最后一条助手消息和交付物卡片外，其他所有的消息卡都必须收进活动线里」.
3. Verbatim ruling: 「Web 端 必须与 vscode插件端对齐语义，同步改」.
4. One real user prompt therefore owns one activity fold. Thinking, intermediate
   assistant prose, tools, subagents, peer letters/receipts, process exits,
   compaction, goals, errors, plan/progress cards, notices and turn diffs are
   activity descendants. Only the settled turn's last assistant answer and its
   delivery group remain in the main column.
5. A running or awaiting turn has no promoted final answer yet. Running,
   awaiting and failed folds open automatically; a settled fold closes unless
   the reader explicitly opened it. Never hide a pending decision behind a
   closed fold.
6. Real user prompts (including heartbeat/cron prompts), page-level error
   banners, the composer, PlanApprovalDock, BtwPanel and the composer todo
   overview are not transcript activity cards. Unanchored live ApprovalCard
   remains an auto-visible pending-action surface at the thread tail; anchored
   approvals are activity steps. This is a usability boundary, not another
   historical message-card exception.

## Baseline and drift check

Planning started at `93f90021`; implementation starts after placeholder commit
`cdfd77f4` and the plan commit. Do not redo the color fix `8031c285`. The
placeholder work that was uncommitted during planning is now part of the
execution baseline:

- `editors/vscode/webview/src/App.vue`: `composerPlaceholder` appends
  `chat.placeholderNewlineHint` or `chat.placeholderEnterNewlineHint` according
  to `composerEnterBehavior`.
- `editors/vscode/webview/src/App.test.ts`: one two-state placeholder test.
- `frontend/src/locales/index.ts`: the two zh/en hint keys.

Run first:

```bash
git status --short
# expected in the fresh assigned worktree: no output
git diff 93f9002183eb4b93cd26dcfcc006cf1059adf39e -- \
  editors/vscode/webview/src/App.vue \
  editors/vscode/webview/src/App.test.ts \
  frontend/src/locales/index.ts
# expected before implementation: exactly the cdfd77f4 placeholder hunks
```

Expected: a clean worktree and the committed placeholder hunks above. In the
main checkout, `plans/561-vscode-composer-paste-image-prototype.html` and
`plans/562-vscode-message-card-ink-prototype.html` remain unrelated untracked
work and are absent from the executor's diff; leave them alone. Content drift
in a load-bearing excerpt, loss of the placeholder hunks, or another agent
resuming work in these files is STOP.

## Reproducible baseline gate (run before editing)

The plan-local driver is the reproduction, not an optional post-build screenshot
tool. It starts the existing webview Vite server, mounts the real `ThreadView`
in Chrome, captures closed/open screenshots, asserts the owner structure and
computed styles, writes `/tmp/forebrain-plan563/report.json`, and cleans up its
server/browser:

```bash
node plans/563-vscode-web-message-card-visual-driver.mjs
```

The unmodified baseline was run during planning and exited 1 with **no runtime
errors** and exactly these defect signatures:

```text
foldCount: 2 (expected 1)
answerTexts: ["中间汇报", "最终答复"] (expected only 最终答复 outside)
peerInside: false; diffInside: false
artifactLabel: /Users/example/workspace/forebrain-harness/.../App.vue
artifact action width / row width: 1 (wrapped action-only row)
dark diff RGB: [251,251,252]
closed folds without inert: 2
screenshots: /tmp/forebrain-plan563/thread-{closed,open}-dark.png
```

A stale-port self-test was also run with `python3 -m http.server 4174` already
serving HTTP 200. The driver failed before browser mount/product assertions
with `Vite exited code=1 … Port 4174 is already in use`; it did not print a
`foldCount` report (`STALE-PORT-GUARD-PASS`). Normal baseline reruns after the
child-ready guard still produce the same nine product failures.

A baseline run that instead fails to import/mount, starts no Vite server, or
reports runtime errors is a STOP/fixture failure, not a red product test. After
implementation the same unchanged command must exit 0 with the same fixture.
Add further scenarios to this driver rather than replacing these assertions.

## Evidence and root causes

The supplied screenshots are the real-application reproduction. A second real
render was performed during planning: the existing Vite config served the real
`editors/vscode/webview/src/components/ThreadView.vue` in Chrome at 460px, and
`/tmp/probe-vscode-thread.png` showed the same heavy fold handle, monospace
status copy, full-width rule and boxed inline code. This proves the browser
fixture path; it was not a static HTML prototype.

| Symptom | Causal chain in current source | Fix boundary |
|---|---|---|
| Peer cards and multiple `完成` slabs split one prompt's work | `useChatStream.conversationFromTranscript` closes an assistant accumulator at every user row (including peer/process rows); both surfaces then loop per `ChatMessage` and call `foldTurnSegments` per assistant message. Peer/delivery/process render before the block branch, so they can never enter that fold. | Shared conversation-turn projection, then shared turn renderer used by both surfaces. |
| Compaction/goal/error and turn diff escape | `blockOnActivityLine` excludes those lifecycle kinds; `turnDiffs` is a message field drawn after the segments. | Flatten them as typed activities before calling the existing grouping/folding functions. |
| Streaming prose is prematurely promoted | `foldTurnSegments` always lifts the last assistant block, even when its turn is live. | Pass answer rules based on the turn's settled state. |
| Closed fold reads as a heavy empty card | `ActivityFold.vue` always paints `--forebrain-bg-alt`, uses negative margins, and `RunWorkedLine` uses monospace labels plus a flexible rule. | Quiet closed row; surface only while open; UI font for status and no redundant rule on the handle. |
| Diff summary wraps in all caps and repeats the file row | `DiffView.vue` applies `uppercase tracking-wide`; `ThreadView` passes `turnDiffs[0].summary` even when it is only an absolute path/count. | Sentence-case semantic heading, omit redundant engine summary, keep one row per file. |
| Dark diff is a white panel with faint text | `DiffBlock.vue` hardcodes `#fbfbfc`, pale row washes and dark-only ink; `DiffView.vue` also hardcodes light status colors. | Named light/dark diff tokens using existing theme variables. |
| Deliverable actions occupy a separate tall row | `ArtifactCard.vue` `@media (max-width: 680px)` sets flex-wrap and makes `.a` width 100%; every normal VS Code sidebar hits it. | Keep actions on the row, shrink the path column, and use compact responsive metrics. |
| Project files show `/Users/...` | VS Code `deliverablesOf` calls `turnDiffTotals`, `turnDeliverables`, and `displayPathOf` with `undefined` root. | Pass the session project root through the shared projection; workspace-internal paths become relative. |
| Scroll button becomes a black disc | `ConversationScrollButton.vue` overrides the page-surface classes with `dark:bg-background dark:hover:bg-muted`. | One page-surface treatment in both themes, retaining the existing transition/reduced-motion behavior. |
| Markdown is visually noisy | Shared inline code has a bordered chip for every path/command; status copy is monospace. | Quieter inline-code treatment and a single readable type scale; code blocks remain mono. |

Competing explanations ruled out: the red prose was not a Markdown content bug;
commit `8031c285` fixed the naked `.dark` selector and is retained. The tall
artifact rows are not caused by file size text; the 680px wrap rule exactly
matches the screenshot geometry. The absolute paths are not missing browser
ellipsis support; the root argument is absent before CSS runs.

## Design direction

**The One Thing:** let a reader understand what the agent is doing without
letting process chrome bury the answer.

- **Palette:** keep the established product tokens (light `#FFFFFF/#F7F8FA`,
  dark `#13151A/#181B21`, primary text `#101828/#E8EBF0`, secondary
  `#475467/#B4BCC7`, navy accent and the new `.wv-app` fog-blue process ink).
  Add semantic diff surface/ink tokens only; no new brand or gradient.
- **Type:** system sans for UI, prose and status; mono only for code, paths and
  timing. The final answer is the strongest text; activity prose is quieter.
- **Layout:** left-aligned activity and answer, right-aligned user prompt. A
  settled turn reads as one quiet fold row, the answer, then compact delivered
  files. Opening the fold reveals one continuous rail, not nested card slabs.
- **Restraint:** remove duplicate icons, all-caps summaries, redundant absolute
  paths, closed-fold background, full-width handle rule, bordered inline-code
  chips and action-only artifact rows. Add no new setting or control.

```text
[ user prompt / attachment                                             ]

[F] 已工作 12s  14:26                                                 ›
    (opened) ├─ thinking / tools / subagent / peer / process / diff …

最后一条助手答复，使用本轮最强正文层级。

交付物  3 个文件
[icon] editors/vscode/webview/src/App.vue        +5 −1   [open] [save]
[icon] frontend/src/locales/index.ts            +2       [open] [save]
```

## Shared architecture

### Preserve structural turn boundaries in `useChatStream.ts`

Origin alone is not a turn boundary. The source proves two process paths:

- `process_exit_fired` (`applyProcessExitFiredEvent`, ~4097–4138) wakes an idle
  conversation and is the first row of a **new** run.
- `input_delivered` (~6188–6247) delivers peer/process input to the **current**
  run and splits its assistant accumulator.

Add optional UI-projection field `ChatMessage.beginsConversationTurn?: boolean`;
it is not persisted and is not inferred from prose.

- `applyProcessExitFiredEvent`: retain `evt.runId` on the process card and set
  `beginsConversationTurn: true`. This also makes the card live before its
  assistant host arrives.
- `input_delivered` peer/peer_status/process cards: do **not** unconditionally
  set false. Continue only when the event's runId owns the current open
  accumulator/visible work or a current prompt/send-owned run; an idle peer that
  opens a new run sets `beginsConversationTurn: true`. Retain the existing
  runId. The same decision must hold before the first assistant token, not only
  after visible prose.
- Web `releasePeerMessage` (~3007–3022): its optimistic landing card reads the
  existing `contextSignals.activeRunId`/current send state. Release into that
  active run writes runId + false; an idle release writes true (the later
  canonical event keeps the same boundary). Add the Web optimistic path and the
  VS Code pure-event path to the same regression matrix so neither retracts the
  previous answer or creates a second landing card.
- `conversationFromTranscript`: before its existing `closeTurn()`, compare the
  user row's runId with the open assistant accumulator. Same run (or a legacy
  runless row with an open accumulator) continues; a different run starts a new
  implicit turn. A runless process row after a worked/closed accumulator also
  starts one; a runless peer receipt remains with its preceding context. Set the
  field only for peer/peer_status/process rows. Real user/heartbeat/cron rows
  remain ordinary prompt boundaries.

Add live and replay tests for: same-run peer/process, process wake after a
settled answer, idle peer wake, observer turn, auto-continue/new run under one
prompt, error/cancel and legacy runless rows. The previous settled answer must
never be retracted when a process wake arrives.

### `frontend/src/lib/conversationTurns.ts` (new)

Export `createConversationTurnProjector()`, a cached, surface-neutral
projection; do not duplicate it in either view.

- `project(messages, { isStreaming, activeRunId, planPending })` emits prompt
  entries and turn entries. A non-activity user row starts a new prompt/turn;
  an activity user row starts a new implicit turn only when its structural
  `beginsConversationTurn` is true. Leading activity forms an implicit turn.
- `planPendingForTurn` is true only on the latest structural turn containing
  the current exit-plan gate/last assistant owner; every historical turn is
  explicitly false. It is stored on the projected turn, not broadcast as a
  global boolean to every `ConversationTurn`. Only that owner uses it for live
  and awaiting state. Test two historical turns plus one pending exit plan:
  exactly one fold opens and PlanApprovalDock remains visible without a second
  approval card.
- Only the latest entry can be live. It is live when its `planPendingForTurn`,
  local `isStreaming`, or its latest runId equals `activeRunId` and has no terminal
  `runFinishedAt`/`completedNormally`. Thus observer/process turns do not
  depend on the send-only `isStreaming` flag, while an unfinished older history
  page is not perpetually live. A process card carrying the active runId is
  live even before its assistant host exists.
- A turn has a stable key based on its rightmost durable runId; without one use
  its prompt row/id, then its rightmost durable message row/id. Rightmost
  identity survives prepending an earlier page. Index is the last legacy-only
  fallback. Test prepend-from-mid-turn and verify fold, ArtifactList and
  DiffView state do not remount.
- A turn stores source messages and typed activities wrapping the original
  `TimelineBlock` plus `peer`, `peer-delivery`, `process-exit`, `notice`,
  `image-refusal`, `turn-diff`, `plan-update`, and `execution-plan`; each keeps
  its source message for gates, timing and events.
- Preserve message/block order. Filter only the existing cardless/stopped tool
  cases. Add the latest plan update per source assistant message, execution
  plans through the current `getPlanBlocks` fallback rule, and turn diffs after
  that message's other blocks. When blocks contain assistant prose, do not also
  append `message.content`; otherwise a successful content-only message gets
  one assistant block. For `completedNormally === false` with no assistant
  block, content fallback (including `withCancelledTurn`'s localized Cancelled
  placeholder) is a quiet lifecycle notice activity, never assistant answer
  text. Actual prose already present in blocks stays an activity.
- Reuse `groupActivityRuns` and `foldTurnSegments`; all typed activities are
  on-line. `canPromoteAnswer` requires a settled turn whose latest source run
  completed normally. Live, failed and cancelled turns promote nothing, even
  when earlier/intermediate assistant prose exists. For an eligible settled
  turn the default last-assistant answer rule applies; for every other turn
  `isAnswer` returns false. This keeps failure-after-prose and cancelled-no-
  prose cases on the activity line with their error/lifecycle card.
- A successful plain prompt→answer with no other activity has **no fold** and
  no standalone worked line: just the final answer and any deliverables. Any
  real activity (including a lifecycle notice or plan update) creates one fold.
  Update the old worked-line-only test deliberately; do not manufacture an
  empty activity card merely to keep it.
- The fold handle uses the latest assistant message's own worked line when
  settled. While live, no fallback to an earlier run's duration: an unworked
  latest run shows the running/awaiting state instead.
- Export `deliverablesForConversationTurn(messages, context)` (not the existing
  helper's name) to collect presented/plan/frame/fallback sources across the
  turn, call existing `turnDeliverables` once, and decorate with
  `turnDiffTotals/displayPathOf` using the real project root/type. Each
  `completedNormally === false` source run contributes no delivery or counts;
  earlier successful runs remain delivered, preserving current per-run
  semantics. Test multi-run success/failure combinations and runId isolation.
- Parents build `artifactsByRun` once. The projector uses a `WeakMap` for
  per-message activity projections and a bounded current-turn cache keyed by
  stable turn key plus source-message identity/live flag. Unchanged turns return
  the same object reference; prune keys no longer present. Each streaming delta
  rebuilds only its affected message/turn, not every historical fold. No timer,
  observer, network request or deep clone is added.

### `frontend/src/components/chat/ConversationTurn.vue` (new)

The single renderer used by Web `ChatView` and VS Code `ThreadView`. Parents
continue to draw prompt entries with their existing user bubble, attachments,
copy and rewind UI.

Props are exactly: `turn`, `live`, `sessionId`, `scope`, `projectRoot`,
`projectType`, precomputed `deliverables`, `subagentCallTasks`, `now`,
`activeAgentId`, and `canSwitchModel`. Emits are `choose(message,value)`,
`open-doc(DocTab)`, `open-agent(agentId)`, `open-deliverable(artifact)`, and
`switch-model`. Web passes `canSwitchModel=true` and handles `switch-model` with
its existing `modelChipRef.openMenu()`; VS Code passes false and has no dead
button/emit path. Both explicitly pass all existing open handlers; the fold
reads only `turn.planPendingForTurn`, never a page-wide pending boolean.

- Inject the existing pending-actions and peer-directory stores. Fold state is
  awaiting (anchored gate, plan gate or unanswered picker) > error > running >
  done. Add an `error` FoldState so failure opens without pretending to await.
  `imageRefusal.kind` unsupported/remembered is error-open in live and history;
  rejected/continued follows the run state. The Web model-switch action remains
  visible and usable, never behind a closed fold.
- Render every typed activity on `ActivityLine`; final answer only from the
  settled answer segment. Render turn diff inside the fold with `chat.turnDiffs`
  as its quiet heading and no redundant raw summary. Deliverables alone stay
  after the answer.
- Move Web's existing execution Plan/Task markup into `ExecutionPlanCard.vue`
  unchanged in behavior, now on the activity line. Notices and image refusal
  stay interactive and preserve their picked/refusal data attributes.
- Move `.msg-blocks`, `.al-say`, `.turn-answer` and notice typography into this
  component's own scoped styles. Parent scoped CSS cannot style moved child
  nodes. Thread padding/user-bubble styles stay in the parents; delete only the
  dead copied activity styles. Computed-style checks cover this migration.
- Preserve peer landing markers, gate anchoring, subagent/document/deliverable
  events and file-line links. No raw JSON fallback or new network calls.

### Shared activity event steps

Extract the proven `SubagentConversation` peer/process step geometry into
`ActivityPeerStep.vue` and `ActivityProcessStep.vue`; use them in
`ConversationTurn` and reuse both in `SubagentConversation`. Each owns one node
and hides the card's duplicate node/margins. Peer delivery has only one consumer
and stays as a compact step directly inside `ConversationTurn` rather than a
single-use abstraction.

Subagent execution grouping, live answer promotion and lifecycle boundaries stay
unchanged in this plan; only its duplicated peer/process geometry is converged.
A future change to the drawer's own execution semantics needs its own
live/error/awaiting matrix and is not silently bundled here.

## Visual fixes in existing shared components

- `ActivityFold.vue`: closed = transparent, no negative margins or card padding;
  open = restrained alt surface and padding. Hide the handle's redundant rule,
  use UI rather than monospace status, right-align the chevron. Preserve focus,
  reader-open state, transitions and reduced motion; add error styling/state.
  Keep content mounted, but bind `inert` and `aria-hidden` while closed and
  remove both while open. Add real browser Tab-order coverage: no closed-fold
  picker/button/link can receive focus; awaiting/error folds are never inert.
- `DiffView.vue` / `DiffBlock.vue`: sentence-case header, root-relative path
  display, existing directory ellipsis with filename preserved, semantic
  light/dark surfaces and diff row colors, bounded internal scroll unchanged.
- `ArtifactList.vue` / `ArtifactCard.vue`: no 680px action wrap; compact rows,
  fixed action hit targets, path tail/filename preserved, full path in title,
  group aligns with the answer instead of losing another 32px. Existing fold at
  three rows, preview/download conditions and counts stay unchanged.
- `ConversationScrollButton.vue`: remove dark background overrides; retain the
  page background, border, shadow, accessible label and motion contract. This
  shared fix also touches SubagentTab/Workshop consumers, so run their existing
  focused tests and inspect one shared-button render in each.
- `frontend/src/assets/main.css`: add the diff tokens in existing light/dark
  sections. Scope the background-only, wrapping-friendly inline-code override
  to `.conversation-turn .stream-markdown`; do not restyle PlanDoc,
  ArtifactPreview or Workshop markdown globally. Keep code blocks and the new
  `.wv-app` fog-blue tokens intact.

## Scope

**New files**

- `frontend/src/lib/conversationTurns.ts`
- `frontend/src/lib/conversationTurns.test.ts`
- `frontend/src/components/chat/ConversationTurn.vue`
- `frontend/src/components/chat/ConversationTurn.test.ts`
- `frontend/src/components/chat/ExecutionPlanCard.vue`
- `frontend/src/components/chat/ActivityPeerStep.vue`
- `frontend/src/components/chat/ActivityProcessStep.vue`
- `plans/563-vscode-web-message-card-visual-driver.mjs` (already created and
  run red on the baseline; extend scenarios without weakening its assertions)

**Modified files**

- `frontend/src/composables/useChatStream.ts`, `useChatStream.test.ts`
  (structural activity-turn boundary metadata and live/replay tests only)
- `frontend/src/views/ChatView.vue`, `frontend/src/views/ChatView.test.ts`
- `editors/vscode/webview/src/components/ThreadView.vue`, `ThreadView.test.ts`
- `editors/vscode/webview/src/App.vue`, `App.test.ts` (pass project root/type;
  preserve the placeholder hunks)
- `frontend/src/components/chat/SubagentConversation.vue` and `.test.ts`
- `frontend/src/components/chat/ActivityFold.vue` and `.test.ts`
- `frontend/src/components/DiffView.vue`, `DiffView.test.ts`
- `frontend/src/components/chat/DiffBlock.vue`, `DiffBlock.test.ts`
- `frontend/src/components/chat/ArtifactList.vue`, `ArtifactCard.vue`,
  `ArtifactCard.test.ts`
- `ai-elements-vue/packages/elements/src/conversation/ConversationScrollButton.vue`
- `frontend/src/components/chat/ConversationScrollButton.test.ts`
- Existing focused SubagentTab/Workshop scroll-button consumers' tests only if
  a selector/copy assertion requires it; do not redesign those surfaces.
- `frontend/src/assets/main.css`
- `frontend/e2e/message-cards.spec.ts`, `frontend/e2e/artifacts.spec.ts`
  (only the named missing structure/four-file visual cases)
- `plans/README.md` only for this plan's status/result

**Out of scope**

- Engine/event/transcript schemas, Go code, tool wording, provider behavior.
- TUI layout, composer, settings, sessions panel and attachment upload logic.
- Changing `frontend/src/locales/index.ts` (no new copy keys are required).
- Removing or relocating TodoPanel, PlanApprovalDock, BtwPanel or page alerts.
- Reverting or rewriting the completed mist-blue color fix.
- A production visual-test entry, dependency or Vite config change. The
  reproducible driver is plan-local and mounts the real existing components.
- Redesigning SubagentConversation execution grouping; only shared peer/process
  step geometry is extracted there.

## Verification commands

Run from the repository root unless shown otherwise. Use the real pnpm filters;
`pnpm test -- <file>` is not the single-file runner.

```bash
# Shared focused tests
cd frontend
corepack pnpm exec vitest run \
  src/composables/useChatStream.test.ts \
  src/lib/conversationTurns.test.ts \
  src/components/chat/ConversationTurn.test.ts \
  src/components/chat/ActivityFold.test.ts \
  src/components/chat/SubagentConversation.test.ts \
  src/components/chat/DiffBlock.test.ts \
  src/components/DiffView.test.ts \
  src/components/chat/ArtifactCard.test.ts \
  src/components/chat/ConversationScrollButton.test.ts \
  src/views/ChatView.test.ts
corepack pnpm typecheck

# VS Code webview focused tests and gates
corepack pnpm --filter @forebrain/vscode-webview exec vitest run \
  src/components/ThreadView.test.ts src/App.test.ts
corepack pnpm --filter @forebrain/vscode-webview typecheck
corepack pnpm --filter @forebrain/vscode-webview build

# Shared frontend full unit regression, then production build
corepack pnpm test
corepack pnpm build

# Real VS Code host wiring (after the webview build)
cd ../editors/vscode
npm run typecheck && npm test && npm run compile && npm run test:integration
```

Expected: exit 0, no Vue/TS diagnostics, no missing injection or compile error,
and all named tests actually run. If a failure is in the disclosed placeholder
WIP, preserve it and report rather than reverting.

### Real rendered verification

1. Before editing and after implementation run the exact reproducible gate:

   ```bash
   node plans/563-vscode-web-message-card-visual-driver.mjs
   ```

   It contains the Vite startup/cleanup, spawned-child exit/port-owner guard,
   `acquireVsCodeApi` stub, dynamic Vue and real `ThreadView.vue` mount,
   fixture, DOM/computed-style assertions and screenshot paths. Its primary
   same-run fixture consistently uses r1 for both assistant fragments, the
   peer, turn diff and artifact; A1 is unfinished and A2 settles that run. A
   different-run wake is tested separately, never hand-labelled as same-run.
   Baseline red output is recorded above; final expected exit is 0.
   `/tmp/probe-vscode-thread.mjs` was only the initial feasibility probe and is
   not part of the acceptance contract.
2. Extend the same driver with separate (not one conflated) scenarios for:
   same-run peer/process; process wake after settled answer; observer live run;
   multiple assistant messages/auto-continue; unanswered picker; anchored and
   unanchored approvals; unsupported/remembered/rejected image refusal; error;
   four deliverables; long paths/diff/lists; pagination prepend; and closed-fold
   keyboard focus. At least one driver scenario must generate its messages via
   the real exported `conversationFromTranscript` (and one via the live
   `input_delivered`/optimistic release tests) instead of hand-writing
   `beginsConversationTurn`, so the renderer fixture cannot drift from metadata
   production. Run dark/light at 320/360/460px and the shared Web turn at 760px. Fixtures must name `TodoPanel`, `PlanApprovalDock` and `BtwPanel` in
   parent tests to prove they are neither duplicated nor hidden.
3. Assert and inspect: one fold per structural turn; every named non-final card
   is a descendant of `.activity-fold .activity-line`; only the settled final
   `.turn-answer` and `[data-testid=artifact-list]` are outside; a live turn has
   no outside answer; process wake never retracts the previous answer;
   running/awaiting/error folds are open; settled folds are closed until clicked.
4. Inspect computed styles and pixels: no white dark-diff panel, no all-caps raw
   summary, no absolute in-project path, no wrapped action-only artifact row,
   no duplicate peer/process node, no black scroll-button override, no
   horizontal overflow at 320/360/460px. Four delivered files show three rows
   plus the existing unfold control. Click fold, file rows, picker, subagent,
   deliverable and scroll-to-latest; verify the same events as before. Tab
   through a closed fold and prove its controls are skipped.
5. Verify the projector cache with 300 settled turns plus one live turn: after
   the initial projection, 60 immutable deltas to the live message must reuse
   every settled turn object reference and rebuild only the live turn. Record
   browser scripting time before/after for the same 60-delta trace in the
   driver; no historical fold remount and no >100ms long task are acceptance
   requirements, while the raw timings are evidence rather than a fragile
   fixed-microsecond threshold.
6. Run the existing real Web E2E specs, and add the missing four-file/fold and
   turn-containment cases to `frontend/e2e/message-cards.spec.ts` or
   `frontend/e2e/artifacts.spec.ts` (these files are in scope):

   ```bash
   FOREBRAIN_E2E_SPEC="e2e/message-cards.spec.ts e2e/subagent-cards.spec.ts e2e/artifacts.spec.ts" \
     E2E_BROWSER_CHANNEL=chrome bash scripts/acceptance/web_e2e.sh
   ```

   Expected PASS with screenshots in `${TMPDIR:-/tmp}/forebrain-web-e2e/shots/`.
7. `npm run test:integration` proves the real VS Code host still loads the
   production webview. Browser mounting proves real shared/Vue card rendering;
   do not claim it is a VS Code GUI screenshot. If isolated VS Code CDP capture
   cannot be established within the 15-minute run timebox, report that limit
   explicitly and leave a final owner reload/visual check.

## Ordered tasks

1. **Run the baseline gate and lock red structural coverage.** Run the
   plan-local driver before editing and compare its failures to the recorded
   output. Add the owner matrix to the **existing** ThreadView/ChatView tests
   first (two folds, peer/diff outside, two answers, process/idle-peer wake,
   refusal action, tail approval non-duplication, cancelled-no-prose,
   failed-after-intermediate-prose and plain Q→A); these tests must fail because
   the old DOM/behavior is wrong, not because a future component is missing.
2. **Preserve turn boundaries in useChatStream.** Add the optional projection
   metadata/runId and live/replay boundary tests. Then implement the cached
   pure projector and `deliverablesForConversationTurn`. Run its unit tests.
   Expected: process wake does not retract an answer, same-run activity does
   not split, observer live does not promote, prepend keys stay stable,
   unchanged turn references survive deltas, and multi-run deliveries/counts
   follow the explicit per-run exclusion matrix.
3. **Implement shared activity event steps and `ConversationTurn`; move the
   execution-plan markup and scoped activity styles.** Run focused renderer
   tests. Expected: the inclusion/exclusion matrix passes in one component,
   including live, awaiting, error, image-refusal and keyboard-inert states.
4. **Wire ChatView and ThreadView to the same entries/renderer.** Parents keep
   prompt rendering. Remove their now-dead per-message fold/deliverable helpers
   and scoped activity styles. Pass root/type plus activeRunId and the single
   owner-scoped plan-pending input, and wire every listed event; Web handles
   switch-model, VS Code disables it. Run ThreadView, ChatView, useChatStream
   and App focused tests plus both typechecks.
5. **Apply the shared visual fixes.** Run ActivityFold, DiffBlock/View,
   ArtifactCard/List, scroll-button and unchanged-behavior SubagentConversation
   tests. Expected: no behavior changes beyond the specified layout/theme and
   shared step extraction; closed content is mounted but inert.
6. **Extend and run the real rendered driver and Web E2E coverage.** Include the
   full state matrix, four files, prepend, keyboard and 300-turn delta cache
   measurement. Inspect screenshots before declaring design done. Make one
   subtraction pass if anything still reads as nested chrome, then repeat the
   key computed-style/overflow/focus assertions.
7. **Run the full listed frontend/webview/host gates and E2E specs.** Inspect
   the final diff for scope and confirm the committed `cdfd77f4` placeholder
   behavior and test remain intact.

## Done criteria

- Web and VS Code use the same pure turn projection and `ConversationTurn`.
- One structural turn with activity has one activity fold; all named
  historical/process cards and turn diffs are inside it. Only an eligible
  settled last assistant answer and one delivery group are outside. A
  successful plain Q→A has no empty fold or worked-line tail. Live/observer,
  failed and cancelled turns promote no answer; process/idle-peer wake starts a
  new implicit turn without retracting the previous answer.
- Running/awaiting/error folds open; user-open state, stable prepend keys and
  reduced motion survive. Closed content stays mounted but is inert and skipped
  by keyboard/assistive navigation.
- Unsupported/remembered image refusal remains open and its Web switch-model
  action works; VS Code exposes no dead action. Anchored gates work and the tail
  pending-action surface is neither duplicated nor hidden. TodoPanel,
  PlanApprovalDock and BtwPanel keep their existing behavior.
- Peer/process/delivery have one node and no standalone user bubble.
- Workspace-internal delivered/diff paths are relative; external paths remain
  absolute. No raw redundant all-caps summary.
- Dark/light diff rows are readable; 320–460px layouts have no horizontal
  overflow or action-only artifact row; four-plus artifacts still fold.
- Final answer and code typography match the design; scroll button uses the
  page surface in both themes.
- All focused/full unit, typecheck, build, VS Code host integration and named
  Web E2E checks pass; real rendered screenshots and interaction checks are
  recorded. Four-file folding, pagination state, keyboard inertness and the
  300-turn delta cache/long-task budget are proven. Any unavailable real VS Code
  GUI capture is named as a limitation.
- No engine/TUI/composer/settings changes, no unrelated cleanup, commits only
  on the assigned worktree branch, no push/merge, and committed placeholder
  work `cdfd77f4` remains intact.

## STOP conditions

- Baseline content differs materially, or another agent resumes editing the
  in-scope files.
- The new structural tests do not fail on the old design for the stated cause.
- Grouping would require changing persisted transcript/run schemas or guessing
  turn ownership from prose; stop and re-examine the projection inputs.
- A pending approval/error would become hidden, or preserving live state needs
  an unbounded watcher/timer.
- A needed change reaches Go/engine/TUI/composer/settings or removes the
  existing placeholder WIP.
- Two visual edit/review cycles still produce overflow, hidden actions or
  duplicate content; stop and report the concrete evidence instead of adding
  more overrides.

## Maintenance notes

- Future card kinds must be added to the typed turn activity union and shared
  renderer, with a descendant test; otherwise they will not have a defined
  place under the owner contract.
- Keep turn keys stable and artifact lookup parent-computed. A per-turn scan of
  all session artifacts or a per-keystroke deep clone of the whole transcript
  is a performance regression.
- Reviewers should focus on live-to-settled answer promotion, peer/process rows
  between assistant messages, gate visibility, stable fold state and delivery
  merging across multiple run ids.
- The tail pending-action surface remains deliberately visible. If a future
  request wants it attached to a historical turn, the action store needs a
  reliable turn/run association first; do not infer one from adjacent text.

## Implementation Status

- **Verdict**: APPROVE. All seven ordered tasks and the owner's additional
  filename-suffix/type icon requirement are complete.
- **Worktree / branch**: formerly `.worktrees/exec-563-message-card-turns`,
  `exec-563-message-card-turns`; base `08d9a3af`; rebased final `a6691066`,
  fast-forwarded into dev and removed. The branch and worktree are gone; dev is
  not pushed.
- **Commits (rebased)**: `e52aa6d0`, `64cfe78e`, `0ad613e3`, `68be2026`,
  `802bfb89`, `a6691066`. Final diff: 35 files, +3807/−1195; no file overlap
  with subsequent dev changes.
- **Review reproduction**: the old real ThreadView failed the baseline with two
  folds/two outside answers, escaped peer+diff, absolute path, wrapped actions,
  white dark diff and missing inert. The revised real-observer test failed with
  `expected false to be true`, Web observer release lacked runId, and 14 icon
  assertions failed before their fixes. Each passed after the fix.
- **Reviewer-run visual evidence**: final driver 26 scenarios, zero failures;
  state directory `state/verify/cli-247eda8c-a087-49b9-b295-11bd6f957591/review-final/`.
  It covers live/history, peer/process, approvals/refusals/errors, dark/light ×
  320/360/460, prepend, keyboard inertness, four-file folding, Web 760px and ten
  distinct deliverable glyphs. Cache evidence: 18000/18000 settled-turn reference
  reuse over 60 deltas, only live rebuilds, same 301 fold DOM nodes, maximum
  observed long task 71ms in the final idle run.
- **Reviewer-run gates**: focused frontend 418 passed with no unhandled errors;
  full frontend 218 files / 2080 tests; webview 13 files / 205 tests; both
  typechecks and production builds; VS Code host 180 passed / 1 skipped plus
  compile; real VS Code integration exit 0; Web E2E message-cards/subagent-cards/
  artifacts 15 passed.
- **Scope decisions**: `RunWorkedLine.vue` only adds the two class hooks used by
  ActivityFold. `editors/vscode/src/integration/runTests.ts` schema 0→1 corrects
  a pre-existing baseline mismatch (`pkg/state` was already v1). The new owner
  icon ruling adds `frontend/src/lib/artifacts.ts` and its tests. Executor's
  unauthorized plans/README change is reverted in the rebased `a6691066`;
  reviewer owns the final index update.
- **Execution-channel deviation**: after the executor's first delivery, three
  `subagent_continue` calls returned cached reports and a same-model revision
  dispatch twice received no task body. With the owner's explicit approval, the
  reviewer implemented only the two peer-boundary fixes, icon mapping and test
  cleanup in the same worktree, then independently reran the gates above.
- **Test robustness**: `ConversationTurn.test.ts` now keeps its detached
  Markdown owners mounted until Shiki's dynamic imports settle, then unmounts
  them together; this removes the reproduced `loadLanguage` null rejection
  without production changes or per-test timeouts.
- **Post-rebase gates**: after rebasing onto dev `1bdc0567`, the real driver
  again passed all 26 scenarios; full frontend 218 files / 2080 tests and
  webview 13 files / 205 tests passed, and both typechecks/production builds
  passed. The worktree was then fast-forward merged into dev `a6691066` and
  removed together with its branch.
- **Remaining limit**: real VS Code host integration passed, but no isolated VS
  Code GUI screenshot was captured. Pixel evidence is the real Vue ThreadView in
  Chrome plus real Web E2E; after merging/installing, the owner should do the
  final VS Code sidebar visual pass.

### Follow-up 2026-12-24: the turn diff card is gone (owner decision)

The owner's later question — whether the 「本轮变更」 card still earned its place
— was answered by removing it, and this section supersedes every step above
that puts a diff card inside the fold (`Ordered tasks` step 5/§306, the
`DiffView.vue` scope item, and the pain-point rows about its header and dark
styling). The card repeated what two other surfaces already carry: the delivery
group's rows hold the same `+added/−deleted` counts, and the workbench changes
page holds the session-level rewind ledger.

What the removal kept: `turnDiffTotals` still aggregates `message.turnDiffs`
inside `deliverablesForConversationTurn`, so the delivered rows keep their
counts and the ledger is untouched; only the fold card, its renderer, its
locale string and the `projectRoot` prop it alone fed are gone. Both surfaces
still draw a turn through the one shared `ConversationTurn`, so no VS Code-only
switch was added.

Landed as dev `d9fa617d` (11 files, +6/−431, not pushed). Gates: frontend
typecheck plus 219 files / 2098 tests and a production build; webview typecheck
plus 13 files / 211 tests (one fewer than the 212 recorded above, the deleted
diff-view case) and a production build. Not done: a real browser or VS Code
session carrying turn diffs, so the card's absence rests on the mounted render
trees rather than on eye.
