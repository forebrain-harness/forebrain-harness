# Plan 586: Web 与 VS Code composer 只读 memories chip 与共享 Memory recall 浮层

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat d084d910 -- frontend/src/views/ChatView.vue frontend/src/components/chat frontend/src/lib/api.ts frontend/src/locales/index.ts editors/vscode/webview/src/components/ComposerBar.vue editors/vscode/webview/src/App.vue` and `git status --porcelain` on the same paths. Content mismatch → STOP. (`d084d910` is the dev tip containing 584's landing; 584 touched no frontend file, so these paths are unchanged by it.)

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED
- **Depends on**: `plans/584-memory-recall-collector.md` (and `583` through it);
  `plans/588-web-vscode-memory-management.md` for the `Manage memory`
  destination (588 widens the settings page enum and provides the memory page;
  this plan only calls it)
- **Category**: feature / ux
- **Planned at**: commit `d084d910`（dev，2026-12-27；583/588/584 已落地）

## Why this matters

The confirmed Web and VS Code prototypes (`plans/581-memory-recall-web-prototype.html`,
`plans/581-memory-recall-vscode-prototype.html`) define a read-only composer
chip (`memories M/N`) and popover in both chat surfaces. Both surfaces share
the same frontend components/API layer; the popover must show recalled entries,
valid cited entries, citation ratio and precise source highlights without
exposing internal tool names/fields. Owner rulings that must be followed:

- Web and VS Code have the same data/UI; VS Code reuses frontend chat components
  and the same `forebrainApi` client.
- Popover is anchored **directly above the memories chip** (not above the whole
  composer), compact (about 5px gap), width constrained by composer/viewport,
  list scrolls inside; existing ModelChip/EffortChip popover pattern is the
  reference (`relative` wrapper + `bottom-full`).
- Remove `This session` subtitle; header `Memory recall` must be vertically
  centered with the close X button (use X icon, never `Esc` text).
- No `partial`/truncated marker, no fabricated citations/out-of-set section, no
  `Read only` copy, no middle dots, no formula/session token total.
- Web popover footer keeps `Project memory` / `Global memory` links; VS Code
  footer keeps `Manage memory` linking to the Forebrain Settings memory page
  (plan 588). TUI has no management link; this plan does not touch TUI.
- Cited detail shows exact source line window/highlight, multiple citation
  switching, honest unavailable fallback.
- No old-session fallback or “recall history unavailable” state.

## Current state

- Web chat composer: `frontend/src/views/ChatView.vue` around the
  `PromptInputFooter` with `ComposerPlusMenu`, `ContextRing`, `ModelChip`,
  `EffortChip`, `PromptInputSubmit`; chip popover examples:
  `frontend/src/components/chat/ModelChip.vue`,
  `frontend/src/components/chat/EffortChip.vue`,
  `frontend/src/components/chat/PeerTreeChip.vue` (all use a relative wrapper +
  absolute menu above the chip).
- VS Code composer: `editors/vscode/webview/src/components/ComposerBar.vue`
  reuses `@/components/chat/ModelChip.vue` and `EffortChip.vue` through the
  webview Vite alias `@` → `frontend/src`.
- API client: `frontend/src/lib/api.ts` already has generic `api.get`; memory
  file APIs live around lines 4070–4125. Plan 584 adds the session recall
  endpoint; add a typed `forebrainApi.chatSessionMemories(sessionId)` wrapper.
- Chat stream/timeline types are in `frontend/src/composables/useChatStream.ts`
  and existing reasoning components are `ThinkingCard.vue` /
  `ConversationTurn.vue`. VS Code `App.vue` handles transport/settings events.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Frontend focused | `cd frontend && pnpm typecheck && pnpm exec vitest run src/components/chat/MemoryRecallChip.test.ts src/components/chat/MemoryRecallPopover.test.ts` | exit 0, new tests pass |
| Frontend full affected | `cd frontend && pnpm typecheck && pnpm test && pnpm build` | all pass |
| Webview typecheck/tests | `cd editors/vscode/webview && pnpm typecheck && pnpm exec vitest run src/components/ComposerBar.test.ts && pnpm build` | all pass |
| Go API contract (only to confirm the wire shape once 584 has landed) | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -run 'SessionMemories' -count=1 -v` | ok with at least one `SessionMemories` test executed (visible in `-v`); before 584 lands this matches nothing — do not count that as a pass |

## Scope

**In scope**:
- New shared components under `frontend/src/components/chat/` (suggested
  `MemoryRecallChip.vue` / `MemoryRecallPopover.vue` and tests) and any small
  helpers/types in `frontend/src/lib/`
- `frontend/src/views/ChatView.vue` (append chip to composer footer)
- `frontend/src/lib/api.ts` (typed endpoint wrapper)
- `editors/vscode/webview/src/components/ComposerBar.vue`,
  `editors/vscode/webview/src/App.vue` if needed to pass session/meta props and
  open management page
- Frontend/VS Code localization keys (follow existing locales file; add English
  + Chinese copy)

**Out of scope**:
- Collector endpoint implementation (plan 584).
- TUI surface (plan 585).
- Memory management pages/edit actions (plan 588).
- Changing existing ModelChip/EffortChip behavior.

## Steps

### Step 1: Add shared API/types and chip component

- Add `chatSessionMemories(sessionId)` to `forebrainApi` returning plan 584's
  `MemoryRecall` wire shape — snake_case keys, fixed by 584 Step 1 and repeated
  here so the executor does not invent names:

  ```
  MemoryRecall   { recalled: RecalledEntry[], cited: CitationRecord[],
                   counts: { recalled, cited, cited_percent }, sessions: SessionRef[] }
  RecalledEntry  { id, scope: "project"|"global", path, kind: "summary"|"note"|"file",
                   source: "injected"|"read"|"search",
                   first_seen: { at, session_id, agent }, tokens, excerpt?, snapshot? }
  snapshot       { start_line, lines: [{ number, text }] }
  CitationRecord { recalled_id, path, line_start, line_end, note, at, session_id, agent,
                   window?: { start_line, end_line, lines: [{ number, text }] },
                   available, unavailable_reason? }
  SessionRef     { id, role: "main"|"subagent", name? }
  ```

  Before writing the TS types, confirm them against the landed code:
  `grep -n "json:\"" pkg/memory/recall.go` must show exactly these tags; any
  missing or differently named key is the first STOP condition below. Handle
  request failure as an empty/no-chip state (no error surface in the read-only
  entry). Do not reuse `api.ts`'s existing `MemoryCitation` type (that is 583's
  per-message part, a different concept from `CitationRecord`).
- Create shared `MemoryRecallChip.vue`:
  - visible only when recalled count > 0; displays book icon + `memories` +
    `M/N` (same chip classes/dimensions as ModelChip/EffortChip).
  - `aria-haspopup="dialog"`, `aria-expanded`, controls popover id; clicking
    toggles; closes on outside click/Escape; returns focus to chip on close.
  - wrapper must be `position: relative` so the popover anchors to the chip,
    not the composer.
- Add the chip to Web composer footer right group (after effort chip, before
  send) and to `ComposerBar.vue` right group; ensure narrow layouts wrap
  without overflow.

**Verify**: frontend typecheck + new chip tests; webview `ComposerBar.test.ts`
passes.

### Step 2: Build shared read-only popover

Implement `MemoryRecallPopover.vue` with the confirmed prototype visuals:

- Header: `Memory recall` + X icon button; vertically centered (`align-items:
  center`, symmetric padding); no `This session` subtitle.
- Meter: `M cited / N recalled` + `P% cited` + thin proportional track; when no
  recalls, don't render chip/popover at all.
- Body: scrollable groups `Brought in automatically` / `Looked up by the
  model`; rows show scope tag, truncated short path, auto kind (`summary`/`note`
  only where appropriate), `cited` mark; no per-row `auto`/`looked up`, no
  partial marker; click opens detail.
- Footer links: Web shows `Project memory` and `Global memory`; VS Code shows
  `Manage memory`. (`manage` link events emit upward; VS Code host opens the
  Forebrain Settings memory page from plan 588; Web routes to project/global
  memory pages.)
- Anchor positioning: popover inside chip wrapper with small gap (≈4–5px) above
  chip; `width:min(420px, available); max-height:min(64vh,460px)`; body scrolls
  internally; ensure it does not clip in narrow VS Code webview/composer.
- No edit/delete/toggle/clear controls in this component.

**Verify**: frontend/VS Code unit tests assert:
- chip hidden when N=0; shown `3/6` when 3 cited / 6 recalled;
- popover author/source groups, cited marks, no `partial`, no `Read only`;
- header has no `This session`, title centered style/class, close X button;
- chip wrapper relative/positioning CSS in component style test or snapshot.

### Step 3: Detail view with exact source highlighting

- On row click, render detail within same popover: back button, full path,
  scope/source/single-entry token count/first seen/agent (no session total);
  cited entry shows source window with absolute line numbers, context lines and
  exact cited range highlight; below show all citation records (time, agent,
  range, note), switch by click/←→ when multiple, keeping highlight synced.
- If citation has no position/snapshot, show honest `Location not recorded` /
  `No highlight available.` fallback; do not invent lines.
- Uncited entry shows snapshot/result excerpt and `Not cited in this session.
  It may be unused — or simply not reported.` — the Web/VS Code variant, exactly
  as in both confirmed prototypes (web `:476`, vscode `:446`; the TUI prototype
  and plan 585 use the shorter `Not cited.` variant — do not copy that here).
- Ensure popover height/position remains anchored to chip in detail view.

**Verify**: add component tests in frontend (and webview if shared rendering
needs host assertions) for detail switching/fallback; run full frontend test +
build.

### Step 4: Wire data refresh and Web/VS host behavior

- Fetch recall data when the session loads, after a run finishes, and when the
  popover opens; do not add a new websocket event type. Keep previous snapshot
  while reloading if needed; current session only.
- Web `ChatView.vue` passes session id and routes footer links to
  `/projects/:id/memory` / `/memories` (project link only when a project id is
  known; otherwise omit or use global link as prototype requires).
- VS Code `ComposerBar.vue` emits a `manage-memory` event from the footer link
  (there is no such emit today); `App.vue` handles it by calling the existing
  `transport.openSettingsTab('memory')`. Do not widen the settings page enum or
  edit `transport.ts`/`webviewRpc.ts` here — plan 588 owns that (if `'memory'`
  is not yet a known page on the transport when you get here, STOP). Pass the
  active session id; if no project/session, chip hidden; do not create a
  second webview.
- In the components you create, none of these strings may appear: a `This session`
  subtitle, `Read only`, `partial`, a middle-dot separator, a tool name or JSON
  key; existing components keep their copy.

**Verify**: `cd frontend && pnpm typecheck && pnpm test && pnpm build`;
`cd editors/vscode/webview && pnpm typecheck && pnpm test && pnpm build`.

## Test plan

- Component tests for chip states, popover list/detail, citation switching,
  unavailable source fallback, outside-click/Escape/focus behavior, no
  management actions.
- `ChatView`/`ComposerBar` integration tests for chip insertion and host events.
- Existing tests to follow as patterns (all real files): frontend
  `src/components/chat/ModelChip.test.ts` and `PeerTreeChip.test.ts` (chip +
  popover above the chip), frontend `src/components/chat/ComposerBar.test.ts`
  (chip composition; the file keeps a historical name), and webview
  `src/components/ComposerBar.test.ts` (panel integration); add localization
  assertions for every new key.
- Manual/Chromium check if available: open popover and assert measured gap
  ~5px from chip top, header title vertically centered, width fits narrow
  viewport; record evidence in plan status if run.

## Done criteria

- [ ] Web and VS Code show readonly `memories M/N` chip in composer footer only
      when N>0, anchored popover directly above chip with compact gap.
- [ ] Header `Memory recall` has no `This session`, is vertically centered, and
      closes with X icon.
- [ ] Popover list/detail matches confirmed prototypes: ratio, groups, cited
      marks, exact source highlight, multiple citations, honest fallback
      (`Location not recorded` / `No highlight available.`), the uncited copy
      `Not cited in this session. It may be unused — or simply not reported.`
      asserted literally in both the Web and webview tests, no
      partial/truncated, no read-only label, no fabricated citation branch.
- [ ] Web footer project/global links and VS Code Manage memory link point to
      plan-588 management pages; no management controls inside popover.
- [ ] Frontend + webview typecheck/tests/build pass; gofmt/vet unaffected; no
      files outside Scope modified.

## STOP conditions

- Plan 584's landed JSON tags differ from the keys inlined in Step 1, or a
  field the confirmed prototype needs is missing; report and stop instead of
  duplicating collector logic in frontend or guessing a key.
- VS Code webview cannot resolve current session/project id through existing
  App/transport props without changing extension host protocol; report the
  missing prop path and stop.
- Popover cannot stay inside narrow VS Code composer while anchored to chip
  without clipping; report measurements/component structure and stop.
- `transport.openSettingsTab` does not accept `'memory'` (588 landed it on this
  base; this is a defensive check only); report and stop instead of widening
  the enum here.

## Maintenance notes

- Keep this component read-only; management CRUD belongs to plan 588.
- If future composer chips change layout, keep the chip-relative popover wrapper
  so distance/anchoring behavior stays stable.

## 评审记录（execute 前独立冷读门禁，2026-12-27；文件头 Review rounds 由写入钩子维护，以本节为准）

- 第 1 轮（zhipuai/glm-5.3-flash 冷读，基线 `d084d910`）：REVISE，P586-1/2 MAJOR（未引用文案误用 TUI 变体；584 wire shape 未内联、JSON 命名未钉）；P586-3…7 MINOR（drift 缺 locales、不存在的 EffortChip.test.ts、STOP 陈旧括注、Go 命令空跑假绿、开放式文案清理）。全部修订；wire shape 同时钉进 584 Step 1（snake_case）。
- 第 2 轮：P586-1…7 全部 CLOSED，无新发现 → **APPROVE**。派发前置：584 落地后以含 584 的 dev 尖为 `<BASELINE>`，并先 `grep -n "json:\"" pkg/memory/recall.go` 对照 Step 1 字段。

## Implementation Status（2026-12-27，execute）

- 执行器 `deepseek/DeepSeek-Flash@max`（owner 在 zhipuai 限流后指定），worktree `.worktrees/exec-586-web-recall-chip`，提交 `c31f6e69`（主体）+ `5a666dea`（修订），基线 `d084d910`；13 文件 +1849/−4（新 `MemoryRecallChip.vue`/`MemoryRecallPopover.vue`/`memoryRecall.ts` + 测试；`api.ts`、locales、`ChatView.vue`、webview `ComposerBar.vue`/`App.vue` + 测试）。
- 评审 **APPROVE**（一轮修订后；tech lead 在 worktree 亲跑）：前端 typecheck + 聚焦 3 文件 106 用例 + 全量 223 文件/2150 用例 + build；webview typecheck + 聚焦 2 文件 69 用例 + 全量 14 文件/231 用例 + build；Go 契约 `TestSessionMemories*` 3 PASS；新组件无禁用串；未引用文案 `Not cited in this session. …` 在 Web 与 webview 两侧字面断言。
- 修订原因：首版在 chip 里加了 `readRecall()` 形状守卫（服务端不可能产生的载荷；owner 规则不写"不可能情况"的防御代码）→ 删除，`catch` → 无 chip 保留；触发它的既有 webview 测试改为诚实 fixture（App 假宿主按精确 recall 路由回放空召回；`ComposerBar.test.ts` 外层 `beforeEach` mock reject）。
- 已接受偏差：TS 类型为 camelCase（`api.ts` 对所有响应 `toCamelCase`）；复用既有 `memories.scopeProject/Global`、`projectServersScopeId`；新增 29 个 `chat.memoryRecall*` 键（zh+en）；锚定/宽度/高度/居中以源码级样式断言钉住，未做真浏览器测量（本机无运行中的 gateway/VS Code）；`calc(100vw - 3rem)` 收窄避免裁切。
- 已 rebase 到 dev（590 之后）并 ff-only 落 dev（`69b81df1`）；rebase 树上 typecheck/build 复跑 ok；worktree 与分支已删，未 push。
