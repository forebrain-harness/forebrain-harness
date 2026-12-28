# Plan 597: VS Code 原生状态栏当前会话输出速率读数

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report — do not improvise.
>
> **Drift check (run first)**:
> `git diff --stat 5a43e2ca..HEAD -- editors/vscode/src editors/vscode/l10n` and
> `git status --porcelain -- editors/vscode/src editors/vscode/l10n`; content
> mismatch with "Current state" → STOP.
>
> **Reconciled by tech lead (2026-12-28, dev HEAD `6fc60418`)**: excerpts verified unchanged
> (only `bundle.l10n.zh-cn.json` shifted by +1 line; refreshed below). Independent of 595/596 and
> compiles/runs without 594's source (consumes only the `session_rate_updated` / snake_case
> `output_tokens_per_second` wire contract).

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW
- **Depends on**: `plans/594-engine-session-tps-projection-and-event.md` (durable `session_rate_updated` run event with snake_case payload `output_tokens_per_second`). Independent of plans 595/596.
- **Category**: feature / ux
- **Planned at**: commit `5a43e2ca`, 2026-12-27

## Why this matters

The confirmed prototype `plans/593-session-tps-vscode-prototype.html` (design
record `plans/593-session-tps-design-review.md`) shows the current session's
output rate in **two** places in VS Code:

1. The webview composer right chip row, before `ContextRing` — plan 596 mounts
   the shared `SessionRateReadout` there.
2. The native status bar item `Forebrain`, as `$(pulse) 18.4 tok/s` placed
   **before** the context warning `$(pie-chart) N%`. This plan implements (2)
   on the host side. **No tooltip line and no explanatory text is added**
   (owner 2026-12-28 ruling: 「用户知道 tok/s 表示什么意思，UI不需要加任何说明文案或提示说明」).

The host already folds raw socket `run_event` messages into one
`SessionState` via `reduceSessionMessage` (`editors/vscode/src/sessionState.ts`),
using raw snake_case payloads. The new durable event
`session_rate_updated` carries `output_tokens_per_second` (already rounded by
the engine). The host only stores and formats it — never computes a rate. With
no reading (no event yet, session reset, payload `<= 0`) the marker is empty:
no `0.0`, no placeholder. The marker is inside the existing status bar item's
text only — no change to `item.tooltip`, no new status bar item, no new command
or click target.

Owner rulings that apply: no tooltip or explanatory copy (2026-12-28), no middle
dot `·` separators, no implementation details in user-facing copy, old sessions
get nothing (no backfill). Because this plan adds no `vscode.l10n.t(...)` call,
no new l10n entry is needed and `l10n.test.ts` keeps passing unchanged.

## Current state

All excerpts verbatim at commit `5a43e2ca`.

### `editors/vscode/src/sessionState.ts`

`SessionState` interface `:62-71` and `EMPTY_SESSION_STATE` `:73-82`:

```ts
export interface SessionState {
  readonly runActive: boolean;
  readonly toolsInFlight: number;
  readonly subagents: number;
  readonly checklists: readonly Checklist[]; // primary first, then by agent key
  readonly pending: readonly PendingApproval[]; // by actionId, insertion order
  readonly lastDelivery: { readonly runId: string; readonly files: readonly DeliveredFile[] } | null;
  readonly lastRunEnd: RunEnd | null;
  readonly contextBudget: ContextBudget | null;
}

export const EMPTY_SESSION_STATE: SessionState = {
  runActive: false,
  toolsInFlight: 0,
  subagents: 0,
  checklists: [],
  pending: [],
  lastDelivery: null,
  lastRunEnd: null,
  contextBudget: null,
};
```

Helpers `asObject` (`:86`), `num` (`:98-100`: returns 0 unless a finite
number). `reduceRunEvent` `:130-176`; the `token_budget_updated` case
`:152-166` reads raw snake_case fields:

```ts
    case 'token_budget_updated': {
      // The primary agent's gauge; a subagent's budget is that subagent's own,
      // and this field (like the panel ring) tracks only the primary one.
      const payload = asObject(data.payload);
      if (str(payload.agent_id) !== '') return state;
      return {
        ...state,
        contextBudget: {
          percentLeft: num(payload.percent_left),
          tokenUsage: num(payload.token_usage),
          contextWindow: num(payload.context_window),
          autoCompactThreshold: num(payload.auto_compact_threshold),
        },
      };
    }
```

`contextBudgetMarker` `:303-312`:

```ts
export function contextBudgetMarker(state: SessionState): string {
  const view = contextBudgetView(state);
  if (!view || view.used < CONTEXT_WARN_PERCENT) return '';
  return `$(pie-chart) ${view.used}%`;
}
```

### `editors/vscode/src/statusBar.ts` (full file read; key lines)

Imports `:8`:

```ts
import { checklistProgress, contextBudgetMarker, contextBudgetView, type SessionState } from './sessionState';
```

`update(state, connected)` `:21-51`:

```ts
  update(state: SessionState, connected: boolean): void {
    let text = '$(debug-disconnect) Forebrain';
    if (connected) text = state.runActive ? '$(sync~spin) Forebrain' : '$(radio-tower) Forebrain';
    const progress = checklistProgress(state);
    if (progress) text += ` $(check-all) ${progress.done}/${progress.total}`;
    if (state.pending.length > 0) text += ` $(bell) ${state.pending.length}`;
    const marker = contextBudgetMarker(state);
    if (marker) text += ` ${marker}`;
    this.item.text = text;

    const lines = [connected ? vscode.l10n.t('Forebrain: connected') : vscode.l10n.t('Forebrain: not connected')];
    const session = this.session();
    if (session) lines.push(vscode.l10n.t('Session: {0}', session));
    if (state.runActive) lines.push(vscode.l10n.t('A turn is running'));
    if (state.toolsInFlight > 0) lines.push(vscode.l10n.t('Tools in flight: {0}', state.toolsInFlight));
    if (state.subagents > 0) lines.push(vscode.l10n.t('Subagents: {0}', state.subagents));
    if (progress) lines.push(vscode.l10n.t('Checklist: {0}/{1}', progress.done, progress.total));
    if (state.pending.length > 0) lines.push(vscode.l10n.t('Approvals waiting: {0}', state.pending.length));
    const view = contextBudgetView(state);
    if (view) {
      lines.push(vscode.l10n.t(
        'Context: {0}% used, {1} of {2} tokens, auto-compact at {3} tokens',
        view.used,
        view.budget.tokenUsage,
        view.budget.contextWindow,
        view.budget.autoCompactThreshold,
      ));
    }
    this.item.tooltip = lines.join('\n');
    this.item.show();
  }
```

### `editors/vscode/src/extension.ts` (wiring already present)

- `:95` `const state: { current: SessionState } = { current: EMPTY_SESSION_STATE };`
- `:112-121` `reflect` calls `statusBar.update(next, linkUp)` on every change.
- `:124-128` `reset()` sets `state.current = EMPTY_SESSION_STATE` then reflects —
  so a session reset clears the rate automatically once it is a state field.
- `:136-140` `listener` reduces every socket `ServerMessage` via
  `reduceSessionMessage(state.current, msg)` and reflects on change; the
  observer delivers `run_event` frames (`reduceSessionMessage` case
  `'run_event'`, `sessionState.ts:107-108`).
- No change is needed in `extension.ts` unless typecheck surfaces a literal
  `SessionState` missing the new field.

### Localization

- `editors/vscode/l10n/bundle.l10n.zh-cn.json` around `:82-90` holds the status
  bar tooltip strings (e.g. `"Context: {0}% used, ...": "上下文：..."` around `:91`).
- `editors/vscode/src/l10n.test.ts:38-52`: every `l10n.t('...')` source string
  in `editors/vscode/src/*.ts` (non-test) must exist as a key in
  `bundle.l10n.zh-cn.json`.

### Tests

`editors/vscode/src/sessionState.test.ts`: helpers `event(type, fields)` and
`fold(...messages)` at `:17-23`; `contextBudgetMarker` test at `:296-311`
pattern to follow. Test runner: `pnpm test` in `editors/vscode` runs
`pretest` (`node build.mjs --test`) then `node --test 'dist-test/*.test.js'`.

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Host tests | `cd editors/vscode && pnpm test` | exit 0 |
| Host typecheck | `cd editors/vscode && pnpm typecheck` | exit 0 |
| Webview tests (ensure plan 596 mount, if landed) | `cd editors/vscode/webview && pnpm test` | exit 0 |
| Webview typecheck | `cd editors/vscode/webview && pnpm typecheck` | exit 0 |

## Scope

**In scope**:
- `editors/vscode/src/sessionState.ts`, `editors/vscode/src/sessionState.test.ts`
- `editors/vscode/src/statusBar.ts` (text marker only; `lines` / tooltip untouched)

**Out of scope**:
- `editors/vscode/l10n/**` (`bundle.l10n.zh-cn.json` and all other l10n files are NOT modified).
- Any tooltip line, hover hint, or explanatory copy about the rate (owner 2026-12-28 ruling).
- Webview composer (`editors/vscode/webview/**`) — plan 596 mounts the shared
  `SessionRateReadout`.
- Engine (`pkg/`) — plan 594; TUI — plan 595; Web — plan 596.
- `extension.ts` wiring (already reflects on change and resets to
  `EMPTY_SESSION_STATE`); only touch it if a typecheck error requires an
  updated literal.
- Any new status bar item, command, notification, or click target.
- Old-session backfill/recomputation.

## Steps

### Step 1: Fold the event into `SessionState` (`sessionState.ts`)

1. Add a field to `SessionState` (`:62-71`), after `contextBudget`:

```ts
  /** The session run tree's output rate in tok/s as the engine rounded it; null until one arrives. */
  readonly sessionOutputRate: number | null;
```

2. Add `sessionOutputRate: null,` to `EMPTY_SESSION_STATE` (`:73-82`).

3. Add a case in `reduceRunEvent` (`:130-176`), next to `token_budget_updated`:

```ts
    case 'session_rate_updated': {
      // The engine's rounded rate for the session run tree (raw snake_case
      // payload on the host socket). A payload without a positive finite
      // number leaves the last reading in place.
      const rate = num(asObject(data.payload).output_tokens_per_second);
      if (!(rate > 0)) return state;
      return { ...state, sessionOutputRate: rate };
    }
```

4. Export the marker next to `contextBudgetMarker` (`:303-312`):

```ts
/**
 * The status bar's marker for the session's output rate: the engine-rounded
 * reading once one has arrived. Empty when there is no reading.
 */
export function sessionOutputRateMarker(state: SessionState): string {
  const rate = state.sessionOutputRate;
  if (rate == null || !(rate > 0)) return '';
  return `$(pulse) ${rate.toFixed(1)} tok/s`;
}
```

**Verify**: `cd editors/vscode && pnpm typecheck` (after Step 2/3 edits, since
statusBar import is added there; typecheck at the end of Step 2).

### Step 2: Status bar marker and tooltip (`statusBar.ts`)

1. Extend the import (`:8`):

```ts
import { checklistProgress, contextBudgetMarker, contextBudgetView, sessionOutputRateMarker, type SessionState } from './sessionState';
```

2. In `update`, before the context marker (`:27-28`):

```ts
    const rateMarker = sessionOutputRateMarker(state);
    if (rateMarker) text += ` ${rateMarker}`;
    const marker = contextBudgetMarker(state);
    if (marker) text += ` ${marker}`;
```

   Order in the text is `Forebrain → checklist → bell → $(pulse) rate →
   $(pie-chart) context%` (rate before context, per prototype).

3. Do **not** touch the tooltip: leave `lines`, `contextBudgetView`, and
   `this.item.tooltip = lines.join('\n')` exactly as they are. Add no rate line
   to the tooltip (owner 2026-12-28 ruling: no explanation or hint copy).

### Step 3: No l10n / no tooltip change (`l10n/bundle.l10n.zh-cn.json` untouched)

Do **not** edit `editors/vscode/l10n/bundle.l10n.zh-cn.json` (or any file under
`editors/vscode/l10n/`), and do **not** add any `vscode.l10n.t(...)` call. The
step is intentionally a no-op guard so step numbering and cross-references stay
stable. (Earlier drafts added a tooltip line `Output rate: {0} tok/s`; that was
revoked by the owner's 2026-12-28 ruling above.)

**Verify**:
`git status --porcelain -- editors/vscode/l10n` → no output; `grep -n "Output rate" editors/vscode/src/statusBar.ts` → no output.

### Step 4: Tests (`sessionState.test.ts`)

Use the existing `event` / `fold` helpers (`:17-23`):

```ts
test('a session rate lands, non-positive payloads are ignored, and the marker formats one decimal', () => {
  assert.equal(sessionOutputRateMarker(EMPTY_SESSION_STATE), '');

  const rated = fold(event('session_rate_updated', {
    payload: { output_tokens_per_second: 18.4, completion_tokens: 92, llm_ms: 5000 },
  }));
  assert.equal(rated.sessionOutputRate, 18.4);
  assert.equal(sessionOutputRateMarker(rated), '$(pulse) 18.4 tok/s');

  for (const bad of [0, -3, 'nope', undefined]) {
    const unchanged = reduceSessionMessage(rated, event('session_rate_updated', {
      payload: { output_tokens_per_second: bad },
    }));
    assert.equal(unchanged, rated, 'a non-positive or malformed rate leaves the last reading');
  }
  assert.doesNotThrow(() => reduceSessionMessage(rated, event('session_rate_updated')));

  // A full session reset returns to the empty state, so the rate clears.
  assert.equal(EMPTY_SESSION_STATE.sessionOutputRate, null);
});
```

Optionally add a `statusBar` text test if an existing host test stubs
`vscode.window.createStatusBarItem` (assert marker present and tooltip contains
no rate line); if none exists, do not add a new vscode mock harness — the
marker function test above plus `pnpm typecheck` covers the logic.

**Verify** (final):
```
cd editors/vscode && pnpm test
cd editors/vscode && pnpm typecheck
cd editors/vscode/webview && pnpm typecheck
```
All exit 0. (`l10n.test.ts` runs inside `pnpm test` and passes with zero l10n edits.)

## Test plan

See Step 4. Pins: snake_case payload key read; `> 0` guard with last reading
kept on bad payloads; marker string `$(pulse) N.N tok/s`; empty state null;
l10n test passes with zero l10n edits (no new l10n.t strings). Webview composer placement is plan 596's
test (`ComposerBar.test.ts`).

## Done criteria

- [ ] `SessionState.sessionOutputRate: number | null` in the interface and
      `EMPTY_SESSION_STATE` (`null`); session reset clears it via the existing
      `reset()` path.
- [ ] `reduceRunEvent` folds `session_rate_updated` from raw snake_case
      `output_tokens_per_second`, ignoring non-positive/non-finite values.
- [ ] `sessionOutputRateMarker` returns `$(pulse) N.N tok/s` or `''`.
- [ ] Status bar text places the rate marker before `$(pie-chart)` context;
      tooltip (`this.item.tooltip`, `lines`) is byte-identical to before (no rate line).
- [ ] `bundle.l10n.zh-cn.json` and all files under `editors/vscode/l10n/` are untouched;
      no new `vscode.l10n.t(...)` call added; no explanation/hint copy of any kind.
- [ ] No middle dot `·` in new user-facing copy.
- [ ] `cd editors/vscode && pnpm test` and `pnpm typecheck` pass; no files
      outside Scope modified (except a literal fix in `extension.ts` if
      typecheck demands it).

## STOP conditions

- `SessionState` is constructed as an object literal somewhere outside
  `sessionState.ts` without going through `EMPTY_SESSION_STATE` or a spread of
  it → typecheck will point at it; add the field there only if it is a test or
  wiring literal in this repo, otherwise STOP and report the location.
- The host socket does not forward `run_event` messages of unknown types to
  `reduceSessionMessage` (i.e. something filters by event type before the
  listener) → STOP and report the filter's file:line; do not change the
  filter.
- `l10n.test.ts` fails even though this plan adds no `l10n.t` call and touches no
  l10n file → report the failure (likely pre-existing or caused by another
  branch); do not edit `editors/vscode/l10n/` to make it pass.
- Webview composer files from plan 596 are not present → that is fine; this
  plan does not depend on them. Do not add the webview mount here.

## Maintenance notes

- The payload key `output_tokens_per_second` must stay in sync with
  `event.SessionRatePayload` in `pkg/event/session_rate.go` (plan 594). By owner
  ruling (2026-12-28) neither the status bar tooltip nor the webview readout adds
  any tooltip/explanatory copy — do not reintroduce one.
- The host folds only the observer's raw socket events; a session with no
  `session_rate_updated` (old sessions, by design) shows no rate marker.
- If a new status bar segment is added later, keep the order: rate marker
  before the context marker.

## Implementation Status

- **最终落地状态：DONE（已合入 dev）**：owner 授权后 rebase 到 `1b531e34` 的提交 **`d86206921cb92f833107d57d319a1e42a35fbb09`** 已 `git merge --ff-only` 落 dev（成为 `dev` tip），未 push。worktree `session-tps-597` 与 branch `session-tps-597` 均已删除。

- **Verdict**: APPROVE（2026-12-28 tech lead 在 worktree 亲跑复核，未合入 dev — 合入与否由 owner 决定）
- **Worktree / branch**: `/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/session-tps-597` / `session-tps-597`
- **Base / commit**: `BASE = 6fc60418fdcee88003ad31fe6a995c81fe713958`；commit `3442b859022f4d06b38b3c2938dd7b77a12e6ec8`（含 `Executed-by: qoqo/Kimi-K3.2-Flash@xhigh` 与 `Signed-off-by`），执行器未 push。
- **Files changed**（`git diff --stat BASE..HEAD` 仅 3 文件，`git status --porcelain` 干净）：
  - `editors/vscode/src/sessionState.ts`（+21）：`sessionOutputRate: number | null`、`EMPTY_SESSION_STATE` 初值 null、`reduceRunEvent` `'session_rate_updated'` 读 `output_tokens_per_second`、`sessionOutputRateMarker`。
  - `editors/vscode/src/sessionState.test.ts`（+22）：新增具名测试覆盖 18.4 落地与格式化、0/-3/'nope'/undefined/NaN/Infinity 保持原引用不变、缺 payload 不抛、空态为 null。
  - `editors/vscode/src/statusBar.ts`（+4/-1）：`sessionOutputRateMarker` 放在 `contextBudgetMarker` 之前；`lines`/`item.tooltip` diff 为空；`Output rate` 与 `sessionRateTitle` grep 零命中；`editors/vscode/l10n/**` 零改动。
- **Tech lead 亲跑结果（非采信自报，均在 worktree 内执行，带 `PNPM_CONFIG_VERIFY_DEPS_BEFORE_RUN=false`）**：
  - `cd editors/vscode && pnpm test` → exit 0（190 tests / 189 pass / 0 fail / 1 pre-existing skip in `appServer` start-cap；含新测试 `ok 151 - a session rate lands...` 与 `l10n.test.js` 全过）。
  - `node --test --test-name-pattern="session rate" dist-test/sessionState.test.js` → pass 1 / fail 0（具名执行确认非零测试假绿）。
  - `cd editors/vscode && pnpm typecheck` → exit 0。
  - `cd editors/vscode/webview && pnpm typecheck` → exit 0（复查后 `git status --porcelain` 仍为空）。
  - 审查时数据卷可用一度降到 3.0Gi，tech lead 执行 `go clean -cache` 后回升至 5.2Gi（未触碰任何进程数据）。
- **Accepted documented deviation**：
  - pnpm 12.25.1 的裸 `pnpm typecheck`/`pnpm test` 会触发 pre-run `verify-deps-before-run` 自动安装（在 `editors/vscode` 撞 `ERR_PNPM_IGNORED_BUILDS` 与 `ERR_PNPM_CATALOG_ENTRY_NOT_FOUND_FOR_SPEC` 并生成 untracked `editors/vscode/pnpm-lock.yaml`）。执行器删除了生成的 `pnpm-lock.yaml`、从主树重新 APFS clone 干净 `node_modules`（补 `ai-elements-vue` 子包 `node_modules`），以 `PNPM_CONFIG_VERIFY_DEPS_BEFORE_RUN=false` 运行完全相同的脚本（`package-lock.json` 零改动、无 tracked 文件漂移）。评审认可：跳过的是有破坏性的自动安装钩子，不是测试或类型检查本身。
  - 可选项 statusBar 文本测试未新增：仓库不存在既有 `statusBar.test.ts` 或 `createStatusBarItem` mock 夹具，按计划不新建 mock harness（marker 单测 + typecheck + diff 审读覆盖）。
  - STOP 条件核查：`SessionState` 其余字面构造仅 `extension.ts`（用 `EMPTY_SESSION_STATE`）与测试 spread，`pnpm typecheck` 证实无需额外改字面量。
