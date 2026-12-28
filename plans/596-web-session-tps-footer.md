# Plan 596: Web 与 VS Code webview composer 的当前会话输出速率读数

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca..HEAD -- frontend/src editors/vscode/webview/src` and
> `git status --porcelain -- frontend/src editors/vscode/webview/src`; content
> mismatch with "Current state" → STOP.
>
> **Reconciled by tech lead (2026-12-28, dev HEAD `6fc60418`)**: excerpts verified against current
> code; right-cluster wrapper class (`flex flex-wrap items-center gap-2` in both `ChatView.vue`
> and `ComposerBar.vue`) and drifted line anchors refreshed below. The webview `@` alias resolving
> to `frontend/src` is confirmed (`editors/vscode/webview/vite.config.ts:38`, `tsconfig.json:6`).
> Anchor edits by symbol/code excerpt, not line number; semantic mismatch → STOP, line movement →
> proceed.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW/MED
- **Depends on**: `plans/594-engine-session-tps-projection-and-event.md` (`session_rate_updated` durable run event; payload snake_case on the wire)
- **Category**: feature / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

The confirmed prototypes (`plans/593-session-tps-web-prototype.html`,
`plans/593-session-tps-vscode-prototype.html`) and design record
(`plans/593-session-tps-design-review.md`) place a non-interactive
`18.4 tok/s` readout in the composer's right chip row, **before** the
`ContextRing`:

- Web: `frontend/src/views/ChatView.vue` right cluster.
- VS Code webview: `editors/vscode/webview/src/components/ComposerBar.vue`
  right cluster (same component, same position).

The number comes from the engine's durable `session_rate_updated` event,
already rounded to one decimal — the frontend never times or rounds a rate
beyond `toFixed(1)` display formatting. Both the live event stream and the
history replay/reattach path write the same ref inside `useChatStream`, so a
reloaded page or a reattached VS Code webview shows the last reading from the
event log. No reading (`null`, non-finite, `<= 0`) renders nothing: no `0.0`,
no placeholder. No click target, no menu, no new button.

Copy (owner ruling: minimal, no implementation details, no middle dot;
**2026-12-28 owner ruling**: 「用户知道 tok/s 表示什么意思，UI不需要加任何说明文案或提示说明」):
- value: `{rate} tok/s` — reuse existing key `chat.benchUsageRateValue`
  (`zh: '{rate} tok/s'`, `en: '{rate} tok/s'`). This is the ONLY text the readout renders.
- tooltip / hint / explanation: **NONE**. Do NOT add `v-tip`, `title`, `aria-label`, or any
  hover/focus tip. Do NOT add any locale key and do NOT edit `frontend/src/locales/index.ts`.

## Current state

All excerpts verbatim at commit `5a43e2ca`.

### Event type union — `frontend/src/lib/forebrainGatewayRuntime.ts`

`:23-61`:

```ts
export type ForebrainRunEventType =
  | 'turn_started'
  ...
  | 'token_budget_updated'
  | 'plan_updated'
  ...
  | 'transport_retry'
  | 'response_notice'
```

`:63-72` `ForebrainRunEvent` has `type: ForebrainRunEventType | string`
(so the union is typing-only; the runtime accepts any string) and
`payload?: Record<string, unknown>`. WS frames go through
`parseForebrainRunEventMessage` (`:453-473`), which camelCases payload keys;
REST responses go through the shared axios camelCase interceptor
(`frontend/src/lib/api.test.ts:403` documents: "Every JSON response goes
through the client's camel-case interceptor"). So in the frontend the payload
field is `outputTokensPerSecond` on **both** live WS events and
`forebrainApi.sessionEvents` replay rows.

### `useChatStream` — `frontend/src/composables/useChatStream.ts`

Refs: `const contextSignals = ref<ContextRuntimeSignals>({ compactVersion: 0, budgetVersion: 0 })`
(around `:3463`; locate by that exact line).

`applySessionReset` reset block ends with the exact line
`    contextSignals.value = emptyContextRuntimeSignals()` (around `:4744`; unique in the file).

`applyObservedEvent(evt, historical)` routes both live and replay events into
`handleRunEvent(...)`; the historical transcript-backed filter
(`transcriptBackedEventTypes` set around `:4033`, filter `.has(String(evt.type))`
around `:4458`) only skips `transcriptBackedEventTypes` (a new event type is not
in it, so replay reaches `handleRunEvent`). History replay loop in `loadMessages`
calls `applyObservedEvent(evt, true)` inside `for (const evt of ordered)` (around `:7664`).

`handleRunEvent` starts around `:5901` (`function handleRunEvent(`). Inside it:
an `eventID` dedup + `sessionEventCursor` advance block, then
`    const payload = evt.payload ?? {}` (around `:5917` — NOTE: several other functions
also contain `const payload = evt.payload ?? {}` around lines 3833/3941/4873; edit ONLY the
occurrence inside `handleRunEvent`, the one immediately followed by
`assistantMessageId = answerTarget(state, assistantMessageId)`). Special early cases after it
include `approval_requested`/`approval_resolved`, `plan_review_started`/`plan_reviewed`,
`image_rejected` and `subagent_spawned`. Add the rate case right after `const payload` so it is
handled for live and historical events identically and never falls into the subagent routing.

The returned API object has `contextSignals,` (around `:7867`; locate the
returned object literal's `contextSignals,` property).

### Web composer — `frontend/src/views/ChatView.vue`

Right cluster (`<div class="flex flex-wrap items-center gap-2">` around `:407`, `<ContextRing` at `:408`):

```html
                  <div class="flex flex-wrap items-center gap-2">
                    <ContextRing
                      v-if="contextUsedPercent != null"
                      :percent="contextUsedPercent"
                      @open="workbench.openOn('context')"
                    />
                    <ModelChip
                      ...
                    />
                    <EffortChip ... />
                    <PromptInputSubmit ... />
                  </div>
```

Imports in `ChatView.vue` (`import ContextRing from '@/components/chat/ContextRing.vue'` around `:697`):
`ModelChip`, `EffortChip`, `ContextRing` imported from `@/components/chat/*.vue`; add the
`SessionRateReadout` import right next to the `ContextRing` import line.

`useChatStream` destructure in `ChatView.vue` contains `contextSignals,` around `:1522`
(add `sessionOutputRate,` right next to it; do not assume other neighbors).

### Web component pattern — `frontend/src/components/chat/ContextRing.vue`

Uses `<script setup lang="ts">`, `useI18n()` from `@/locales`, `v-tip:top`,
`data-testid`, and a scoped `.forebrain-*` class (see the full file; the tip
directive is `@/directives/tip`, registered globally in `frontend/src/main.ts`
and `editors/vscode/webview/src/main.ts`).

### Locales — `frontend/src/locales/index.ts`

zh: `'chat.ctxRingTitle'` around `:2283`, `'chat.benchUsageRateValue': '{rate} tok/s'` around `:2364`.
en: `'chat.ctxRingTitle'` around `:5109`, `'chat.benchUsageRateValue': '{rate} tok/s'` around `:5190`.

### VS Code webview

`editors/vscode/webview/src/App.vue`:

- `const stream = useChatStream({ sideQuestions: true })` around `:486`, destructured
  around `:487-499` (contains `sessionArtifacts,` around `:499` — add `sessionOutputRate,` inside
  that destructure block, located by `const {` right after line 486).
- `<ComposerBar` usage in template starts around `:178`: passes
  `:context-used-percent="contextUsedPercent"` around `:198`.
- `contextUsedPercent` computed around `:1124`.

`editors/vscode/webview/src/components/ComposerBar.vue`:

- Right cluster around `:102-131` (`<ContextRing` at `:103`):

```html
            <div class="flex flex-wrap items-center gap-2">
              <ContextRing v-if="contextUsedPercent != null" :percent="contextUsedPercent ?? 0" @open="emit('open-context')" />
```
(The sibling chips `ModelChip`/`EffortChip`/etc. follow unchanged — do not reorder them.)

- Imports: `import ContextRing from '@/components/chat/ContextRing.vue'` around `:177`
  (`@` alias resolves to `frontend/src` — confirmed in `vite.config.ts:38` and `tsconfig.json:6`).
- `const props = withDefaults(defineProps<{` around `:192`: `contextUsedPercent: number | null`
  around `:209`; `withDefaults` defaults object right after `}>(), {` with
  `autoContinue: null,` / `heldPeer: null,` / ... / `compact: false,` (around `:233-241`). Add
  `sessionOutputRate: null,` to that defaults object.

`editors/vscode/webview/src/components/ComposerBar.test.ts`: `baseProps()` (starts around `:18`)
includes `contextUsedPercent: null as number | null` around `:36`; `bar()` mounts with
`props: { ...baseProps(), ...overrides }`.

### Test patterns

- Component test: `frontend/src/components/chat/ModelChip.test.ts:1-53`
  (`config.global.directives = { tip }`, `setLocale('zh')` in `beforeAll`,
  `mount(Component, { props })`).
- ChatView test: `frontend/src/views/ChatView.test.ts:55-154` — the
  `useChatStream` mock returns an object built from a fixture object `f`
  (`f.contextSignals = ref(...)` at `:70`, returned as `contextSignals: f.contextSignals`
  at `:116`).
- useChatStream live event tests: `FakeChatWebSocket` (see
  `useChatStream.test.ts:742-780` for the setup/teardown shape) or replay via
  `vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId, events: [...], ... })`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Web focused tests | `cd frontend && pnpm vitest run src/components/chat/SessionRateReadout.test.ts src/components/chat/ModelChip.test.ts` | exit 0 |
| Web view / composable tests | `cd frontend && pnpm vitest run src/views/ChatView.test.ts src/composables/useChatStream.test.ts` | exit 0 |
| Web typecheck | `cd frontend && pnpm typecheck` | exit 0 |
| Web full test | `cd frontend && pnpm test` | exit 0 |
| Web build | `cd frontend && pnpm build` | exit 0 |
| Webview tests | `cd editors/vscode/webview && pnpm vitest run src/components/ComposerBar.test.ts` | exit 0 |
| Webview typecheck | `cd editors/vscode/webview && pnpm typecheck` | exit 0 |
| Webview build | `cd editors/vscode/webview && pnpm build` | exit 0 |

(If `pnpm vitest` is not on PATH in this repo's pnpm setup, use
`pnpm exec vitest run <files>`.)

## Scope

**In scope**:
- `frontend/src/lib/forebrainGatewayRuntime.ts` (union type only) + `frontend/src/lib/forebrainGatewayRuntime.test.ts` (one parser case in Step 6.3)
- `frontend/src/composables/useChatStream.ts` (+ tests)
- `frontend/src/components/chat/SessionRateReadout.vue` (new) + `.test.ts` (new)
- `frontend/src/views/ChatView.vue` (+ `ChatView.test.ts` mock/tests)
- `editors/vscode/webview/src/App.vue`, `editors/vscode/webview/src/components/ComposerBar.vue` (+ `ComposerBar.test.ts`)

**Out of scope**:
- `frontend/src/locales/index.ts` — NO new locale key; `chat.sessionRateTitle` is NOT created.
- Any tooltip / hover tip / hint / `title` / `aria-label` / explanatory copy on the readout (owner 2026-12-28 ruling).
- Engine (`pkg/`) — plan 594; VS Code host/status bar/l10n — plan 597.
- TUI — plan 595.
- The workbench Overview card (`OverviewTab.vue`) — it already shows the rate
  via the session cost API.
- Any click/interaction on the readout, any change to `ContextRing`,
  `ModelChip`, `EffortChip`, `PromptInputSubmit`, `PeerTreeChip`, or chip ordering.
- Old-session backfill/recomputation.

## Steps

### Step 1: Union type (`forebrainGatewayRuntime.ts`)

Add `| 'session_rate_updated'` to `ForebrainRunEventType` (`:23-61`), next to
`'token_budget_updated'` (`:48`).

**Verify**: `cd frontend && pnpm typecheck` → exit 0.

### Step 2: `useChatStream` ref and event handling

1. Declare the ref next to the `contextSignals` ref (around `:3463`):

```ts
  // The current session's output rate in tok/s as the engine rounded it.
  // null until a session_rate_updated event arrives; reset on session reset.
  const sessionOutputRate = ref<number | null>(null)
```

2. In `applySessionReset`, after `contextSignals.value = emptyContextRuntimeSignals()`
   (around `:4744`):

```ts
    sessionOutputRate.value = null
```

3. In `handleRunEvent` (`function handleRunEvent(` around `:5901`), right after the
   `const payload = evt.payload ?? {}` inside `handleRunEvent` (around `:5917`, immediately
   followed by `assistantMessageId = answerTarget(state, assistantMessageId)` — NOT any of the
   other `const payload` lines earlier in the file) and before `answerTarget` / the
   `approval_requested`/`image_rejected` special cases, add:

```ts
    if (evt.type === 'session_rate_updated') {
      // The engine's rounded output rate for the session run tree. A payload
      // without a positive finite number is ignored: the last reading stands.
      const rate = Number(payload.outputTokensPerSecond)
      if (Number.isFinite(rate) && rate > 0) sessionOutputRate.value = rate
      return
    }
```

   Returning early keeps the event out of every other handler (subagent
   routing, answer targeting, transcript rows). Both live WS events and
   history replay (`applyObservedEvent` → `handleRunEvent`) hit this line.

4. Return `sessionOutputRate,` in the returned object next to `contextSignals,`
   (around `:7867`).

**Verify**: `cd frontend && pnpm typecheck` → exit 0.

### Step 3: `SessionRateReadout.vue`

Create `frontend/src/components/chat/SessionRateReadout.vue` following
`ContextRing.vue` conventions (script setup + `useI18n` + `data-testid` +
scoped `.forebrain-*` class). It is a **plain `<span>`**, not a button, with no
click handler, no tabindex, and **no tooltip / `v-tip` / `title` / `aria-label`**
(owner 2026-12-28 ruling: no explanatory copy or hints):

```vue
<template>
  <!-- The current session's output rate: a readout, not a control. The
       engine rounds it; a session with no reading renders nothing. -->
  <span
    v-if="shown"
    class="forebrain-session-rate"
    data-testid="session-rate"
  >{{ t('chat.benchUsageRateValue', { rate: formatted }) }}</span>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from '@/locales'

const props = defineProps<{ rate?: number | null }>()

const { t } = useI18n()

const shown = computed(() => typeof props.rate === 'number' && Number.isFinite(props.rate) && props.rate > 0)
const formatted = computed(() => (props.rate as number).toFixed(1))
</script>

<style scoped>
.forebrain-session-rate {
  display: inline-flex;
  align-items: center;
  padding: 0 2px;
  font-size: 11.5px;
  font-weight: 500;
  line-height: 1;
  color: var(--forebrain-text-2);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  user-select: none;
}
</style>
```

**Verify**: `cd frontend && pnpm vitest run src/components/chat/SessionRateReadout.test.ts`
(create the test now — see Step 6) → exit 0.

### Step 4: No locale change, no tooltip (owner 2026-12-28 ruling — intentional no-op)

Do **not** edit `frontend/src/locales/index.ts` and do **not** create `chat.sessionRateTitle`.
Reuse only the existing `chat.benchUsageRateValue` (`'{rate} tok/s'`). Do not add any
`v-tip`, `title`, `aria-label`, or other hint/explanatory text anywhere in the readout
or on its wrapper.

**Verify**:
`grep -rn "sessionRateTitle" frontend/src editors/vscode/webview/src` → no output;
`git status --porcelain -- frontend/src/locales/index.ts` → no output;
`cd frontend && pnpm typecheck` → exit 0.

### Step 5: Mount in Web `ChatView.vue` and VS Code webview

1. `frontend/src/views/ChatView.vue`:
   - Add import next to the `import ContextRing from '@/components/chat/ContextRing.vue'` line (around `:697`):
     `import SessionRateReadout from '@/components/chat/SessionRateReadout.vue'`
   - Add `sessionOutputRate,` to the `useChatStream` destructure (next to
     `contextSignals,`, around `:1522`).
   - In the right cluster (`<div class="flex flex-wrap items-center gap-2">` around `:407`), insert **before** `<ContextRing` (`:408`):

     ```html
                    <SessionRateReadout :rate="sessionOutputRate" />
     ```

2. `editors/vscode/webview/src/App.vue`:
   - Add `sessionOutputRate,` to the `stream` destructure (the block starting around `:487` after `const stream = useChatStream({ sideQuestions: true })` at `:486`).
   - On `<ComposerBar ...>` (starts around `:178`), next to
     `:context-used-percent="contextUsedPercent"` (around `:198`), add
     `:session-output-rate="sessionOutputRate"`.

3. `editors/vscode/webview/src/components/ComposerBar.vue`:
   - Import next to `ContextRing` (around `:177`):
     `import SessionRateReadout from '@/components/chat/SessionRateReadout.vue'`
   - Add `sessionOutputRate?: number | null` to the props type (`defineProps<{...}>()` around `:192`, next
     to `contextUsedPercent` around `:209`) and `sessionOutputRate: null` to the
     `withDefaults` defaults object (`}>(), {` around `:233`).
   - In the right cluster (around `:102-103`), insert **before** `<ContextRing`:

     ```html
              <SessionRateReadout :rate="sessionOutputRate" />
     ```

**Verify**: `cd frontend && pnpm typecheck` and `cd editors/vscode/webview && pnpm typecheck` → both exit 0.

### Step 6: Tests

1. New `frontend/src/components/chat/SessionRateReadout.test.ts` (pattern:
   `ModelChip.test.ts:1-53`):
   - Register a spy `tip` directive (`const tipSpy = vi.fn()` via a directive
     object with `mounted: tipSpy, updated: tipSpy` in `config.global.directives`)
     so that if someone re-adds `v-tip` the test catches it. `setLocale('zh')` in
     `beforeAll`, restore `setLocale('en')` in `afterAll`.
   - `<SessionRateReadout :rate="18.4" />`: renders `[data-testid="session-rate"]`
     with text `18.4 tok/s`; root `element.tagName` is `SPAN`; has no click
     listener/button role/`tabindex`; `attributes()` has no `title` and no
     `aria-label`; `tipSpy` is NOT called (`expect(tipSpy).not.toHaveBeenCalled()`);
     `wrapper.find('[role="tooltip"]').exists()` is false and rendered text contains
     no `·` and no explanatory Chinese sentence.
   - `null` / `undefined` / `0` / `-1` / `NaN` → element absent. The guard is
     just `> 0`: the engine never publishes a reading that rounds to 0, so no
     tiny-positive special case is needed.
   - English locale (`setLocale('en')` inside that test, restore after): text is
     still `18.4 tok/s` and still has no tooltip/title attributes.

2. `frontend/src/views/ChatView.test.ts`:
   - In the mock fixture setup (`:56-86`) add `f.sessionOutputRate = ref(null)`.
   - In the returned mock object (`:89-152`) add
     `sessionOutputRate: f.sessionOutputRate`.
   - Add a case: set `f.sessionOutputRate.value = 18.4`, mount the view, assert
     `[data-testid="session-rate"]` shows `18.4 tok/s` and appears **before**
     `[data-testid="context-ring"]` in DOM order when a budget exists (set the
     message budget the way existing context-ring tests do; look them up with
     grep `context-ring` in `ChatView.test.ts`); with `null` it is absent.

3. `frontend/src/composables/useChatStream.test.ts`:
   - Live event: using the `FakeChatWebSocket` setup shape, deliver a
     `session_rate_updated` run event whose payload (already camelCased by the
     parser) carries `outputTokensPerSecond: 18.4`; assert
     `stream.sessionOutputRate.value === 18.4`. Deliver one with `0` → stays
     `18.4`.
   - Reset: `stream.switchToSession('other')` (or `resetForNewChat()`) →
     `sessionOutputRate.value === null`.
   - Replay: `vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId, events: [{ type: 'session_rate_updated', payload: { outputTokensPerSecond: 18.4 }, sequence: 1, ... }], nextCursor: 0, highWater: 1, hasMore: false, schemaVersion: 1 })`
     and load messages for that session (copy the smallest replay test in the
     file that already mocks `sessionEvents`, e.g. around `:1430-1520`) →
     `sessionOutputRate.value === 18.4` after load. Note: replay rows are
     camelCased by the axios interceptor, and mocks return camelCase directly,
     so the payload key in the mock is `outputTokensPerSecond`.
   - Also add a `parseForebrainRunEventMessage` test in
     `frontend/src/lib/forebrainGatewayRuntime.test.ts` (pattern `:102` budget
     test) asserting `session_rate_updated` with snake_case
     `output_tokens_per_second` parses to `payload.outputTokensPerSecond`.

4. `editors/vscode/webview/src/components/ComposerBar.test.ts`:
   - Add `sessionOutputRate: null` to `baseProps()` (next to `contextUsedPercent`, around `:36`).
   - Case: `bar({ sessionOutputRate: 18.4, contextUsedPercent: 40 })` → shows
     `[data-testid="session-rate"]` with `18.4 tok/s`, and it precedes
     `[data-testid="context-ring"]` in DOM order; `bar()` default (null) →
     absent.

**Verify** (final):
```
cd frontend && pnpm vitest run src/components/chat/SessionRateReadout.test.ts src/components/chat/ModelChip.test.ts src/views/ChatView.test.ts src/composables/useChatStream.test.ts src/lib/forebrainGatewayRuntime.test.ts
cd frontend && pnpm typecheck
cd frontend && pnpm test
cd frontend && pnpm build
cd editors/vscode/webview && pnpm vitest run src/components/ComposerBar.test.ts
cd editors/vscode/webview && pnpm typecheck
cd editors/vscode/webview && pnpm build
```
All exit 0.

## Test plan

See Step 6. The key pins: component is a non-interactive span that hides on
no reading; position before `ContextRing` in both composers; live + replay
both set `sessionOutputRate`; session reset clears it; non-positive payload
ignored; wire parser camelCases the snake_case payload.

## Done criteria

- [ ] `ForebrainRunEventType` includes `'session_rate_updated'`.
- [ ] `useChatStream` exposes `sessionOutputRate: Ref<number | null>`; set by
      `session_rate_updated` (live and replay) when
      `payload.outputTokensPerSecond` is finite and > 0; cleared on session
      reset; ignored otherwise.
- [ ] `SessionRateReadout.vue` is a non-clickable `<span>` with **no tooltip /
      `v-tip` / `title` / `aria-label`** and no hint copy, value
      `chat.benchUsageRateValue` with `toFixed(1)`, hidden when no reading; styled 11.5px, weight 500,
      `--forebrain-text-2`, tabular-nums, no fixed height (the readout sits in
      the 26px VS Code webview chip row without changing its height).
- [ ] Mounted before `ContextRing` in `ChatView.vue` and webview
      `ComposerBar.vue`; `App.vue` passes `sessionOutputRate`.
- [ ] NO new locale key (`chat.sessionRateTitle` does not exist), `frontend/src/locales/index.ts`
      untouched; no middle dot `·` anywhere in new copy.
- [ ] All commands above pass; no files outside Scope modified.

## STOP conditions

- The axios camelCase interceptor turns out NOT to camelCase REST
  `sessionEvents` payload keys in the current codebase → STOP and report; the
  replay payload key would differ from the live one.
- `transcriptBackedEventTypes` (or another filter in `applyObservedEvent` /
  `loadMessages`) drops `session_rate_updated` before `handleRunEvent` →
  report the file:line instead of loosening an unrelated filter.
- `ChatView.test.ts` or `ComposerBar.test.ts` fails because `useChatStream`
  mock lacks a newly destructured return value — add the mock entry for
  `sessionOutputRate` as described; STOP only if the mock shape differs from
  this plan.
- The webview does not resolve the `@` alias to `frontend/src` for a new
  component file → STOP and report the alias config.

## Maintenance notes

- Webview shares `useChatStream` and `SessionRateReadout` with the Web build;
  do not fork the component into `editors/vscode/webview`.
- VS Code's native status bar rate is plan 597 and folds the same event from
  the host side (raw snake_case payload); keep both payload key names in sync
  with `event.SessionRatePayload` in `pkg/event/session_rate.go`.
- The readout deliberately stays non-interactive; if a future usage
  workbench entry is wanted, that is a separate design decision.

## Implementation Status

- **最终落地状态：DONE（已合入 dev）**：owner 授权后 rebase 到 `66f78989` 的两提交 **`424ee277be6395dc962a2f16a738a064fb6d863d`** + **`1b531e34d562f8c899cbfe4bb2028ff4f6aa827a`** 已 `git merge --ff-only` 落 dev，未 push。worktree `session-tps-596` 与 branch `session-tps-596` 均已删除。合并树门禁全绿（前端全量 224 文件 / 2158 用例、typecheck 通过）。

- **Verdict**: APPROVE（2026-12-28 tech lead 在 worktree 亲跑复核，经 **1 轮 REVISE** 后通过；未合入 dev — 合入与否由 owner 决定）
- **Worktree / branch**: `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/session-tps-596` / `session-tps-596`
- **Base / commits**: `BASE = 6fc60418fdcee88003ad31fe6a995c81fe713958`；commits `0e2d71622d75939c2f97b3bee3ca081e660ead1a`（主体）+ `37da0a4e311ff54eaa3918b5f926e1879d8d0661`（REVISE 1 修复），均含 `Executed-by` 与 `Signed-off-by`，未 push。
- **Files changed**（共 11 个，全部在 In scope，`git status --porcelain` 干净，lockfiles 与 `locales/index.ts` 零改动）：
  - `frontend/src/lib/forebrainGatewayRuntime.ts`（联合类型加 `'session_rate_updated'`）+ `forebrainGatewayRuntime.test.ts`
  - `frontend/src/composables/useChatStream.ts`（`sessionOutputRate` ref、`applySessionReset` 清 null、`handleRunEvent` 内 `session_rate_updated` 早返回分支、`eventProjection` 顶部 10 行无副作用 scratch 早返回、return 导出）+ `useChatStream.test.ts`
  - 新增 `frontend/src/components/chat/SessionRateReadout.vue`（非按钮 `<span>`，复用 `chat.benchUsageRateValue`，无 tooltip/`v-tip`/`title`/`aria-label`，11.5px/500/`--forebrain-text-2`/tabular-nums/无固定高度）+ `SessionRateReadout.test.ts`（带 `tip` spy 断言从未调用）
  - `frontend/src/views/ChatView.vue`（`ContextRing` 前挂载）+ `ChatView.test.ts`（DOM 顺序与 null 隐藏断言）
  - `editors/vscode/webview/src/App.vue`（透传 `:session-output-rate`）、`ComposerBar.vue`（prop 默认 null + `ContextRing` 前挂载）+ `ComposerBar.test.ts`
- **REVISE round 1（tech lead 评审发现并已根治）**：
  - 首轮（`0e2d7162`）为避开 `eventProjection` 给未知事件凭空造空 assistant 气泡的问题，在 `applyObservedEvent` 与请求 socket 两处外围加了拦截调 `handleRunEvent`，其中 `applyObservedEvent` 的拦截位于 `bufferedSessionEvents` 缓冲之前 → 历史加载期间到达的实时新速率（seq 5, 22.0）会立即写入，随后被 REST 历史回放的旧速率（seq 2, 10.0，event id 不同不被去重）**乱序覆盖回退**。
  - 修订（`37da0a4e`）：删掉两处外围拦截，改在 `eventProjection` 顶部为 `session_rate_updated` 返回不写 `messages`、不进 `eventProjectionByRun` 缓存的 scratch 分支（与既有 `childOnly` 同一机制），事件全部走正常 `applyObservedEvent` 会话过滤 → `bufferedSessionEvents` 排序缓冲 → `handleRunEvent`（去重+游标推进）路径。新增回归测试先实测 RED（在 `0e2d7162` 逻辑下 `expected 10 to be 22`），修订后 GREEN（22.0、无 `assistant-run-events-*` 气泡）。
  - `grep -n "session_rate_updated" useChatStream.ts` 仅 3 处（注释 1 + `eventProjection` + `handleRunEvent`）；`grep -rn sessionRateTitle frontend/src editors/vscode/webview/src` 零命中；`SessionRateReadout.vue` 无 `v-tip`。
- **Tech lead 亲跑结果（在 worktree 内，带 `PNPM_CONFIG_VERIFY_DEPS_BEFORE_RUN=false`）**：
  - 聚焦 5 文件 vitest：5 files / 389 tests 全 PASS（exit 0）。
  - 具名 `-t 'session_rate_updated' --reporter=verbose`：3 个新增用例逐一确认执行 PASS（live+reset、replay、ordering regression）。
  - `cd frontend && pnpm typecheck` → exit 0；`pnpm test` 全量 → **224 test files passed (224)**（exit 0）；`pnpm build` → exit 0。
  - `cd editors/vscode/webview && pnpm exec vitest run src/components/ComposerBar.test.ts src/App.test.ts` → 2 files / **70 tests** PASS（`App.test.ts` 未改动仍全过）；webview `pnpm typecheck` 与 `pnpm build` 均 exit 0。
  - 跑完后 `git status --porcelain` 为空（无生成 lockfile、无越界产物）。
- **Accepted environment note**：同 597，使用 `PNPM_CONFIG_VERIFY_DEPS_BEFORE_RUN=false` 规避本机 pnpm 12 `verify-deps-before-run` 自动安装生成 `pnpm-lock.yaml`/改写 `node_modules` 的行为；测试脚本、断言与构建本身不变。另执行器 bootstrap 时额外 APFS clone 了 `ai-elements-vue/packages/{elements,shadcn-vue}/node_modules`（gitignored 包内依赖），未改任何 tracked 文件。
