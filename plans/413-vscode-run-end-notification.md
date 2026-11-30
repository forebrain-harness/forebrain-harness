# Plan 413（方向→小实现）: 面板不可见时，原生通知「这一轮失败/被取消」

> **Drift check（先跑）**：`git status --porcelain -- editors/vscode/src`；有并行会话未提交改动时避让并记一行。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW（纯增量通知，不碰状态机）
- **Depends on**: none
- **Category**: direction / feature
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters（产品价值）

用户离开面板时，一轮失败或被取消完全无感——状态栏从「转圈」变回「收音机」看不出是完成还是出错，只能回面板才发现。`SessionState.lastRunEnd` 是**已经算好、却被丢弃**的事实。

## 证据（仓库内）

- `editors/vscode/src/sessionState.ts:159-172`：`endRun` 把 `run_error`/`turn_error`/`turn_cancelled` 归约成 `lastRunEnd: { op, error, planDone, planTotal }`（`RunEnd` 类型见 `:48-53`）。**注意 `RunEnd` 里今天没有 `runId`**——`endRun` 的形参有，归约时被丢掉了，本计划 Step 1 把它补上。
- 全仓 grep `lastRunEnd`：只有 `sessionState.ts` 自己与它的单测命中（`:62`/`:72`/`:124`/`:169` 与 `sessionState.test.ts` 的六处断言），**没有任何原生表面消费它**。
- `editors/vscode/src/statusBar.ts:20-42` 只画 runActive/清单/审批；`deliverables.ts:43-48` 只在有交付物时通知。

## 设计要点

- **只在 `run_error`/`run_cancelled`（以及 `turn_error` 归约成的 `run_error`）时通知**；`run_completed` 不通知，避免噪声。
- 文案用引擎自己的 `error` 句；通知项一个「打开面板」，点击 `focusPanel`。
- **去重**：同一 `runId` 只通知一次（ reconnect/回放不重复弹）。
- 与 `approvals` 通知分开，互不干扰。

## Steps

### Step 1: 先给 `RunEnd` 补 `runId`，再抽出纯决策

去重必须有键，而 `RunEnd`（`sessionState.ts:48-53`）今天只有 `op/error/planDone/planTotal`。同一个 run 结束会**到两次**（观察者路径的 `turn_*` 事件 + 发起者路径的 `run_completed|cancelled|error` op，见 `endRun` 上方注释 :153-158），所以按 runId 去重是这个计划的前提，不是可选项。

1. `RunEnd` 加 `readonly runId: string`；`endRun()`（:159-172）里改成 `lastRunEnd: { runId, op, error: str(source.error), planDone: num(source.plan_done), planTotal: num(source.plan_total) }`——`runId` 已经是它的第一个形参，`reduceSessionMessage` 与 `reduceRunEvent` 两条调用都传了值。
2. 同步 `src/sessionState.test.ts` 里六处整对象断言（`:41`、`:45`、`:48`、`:51`、`:185`、`:193`，都是 `assert.deepEqual(…, { op, error, planDone, planTotal })` 或构造字面量）——不改这六处，`npm test` 立刻红。
3. 然后在 `sessionState.ts`（或新 `src/runEnd.ts`）导出纯函数：

```ts
export function shouldNotifyRunEnd(previous: SessionState, next: SessionState, notifiedRunId: string): boolean
```

语义：`next.lastRunEnd` 非空、`next.lastRunEnd.op !== 'run_completed'`、`next.lastRunEnd.runId !== notifiedRunId`。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 2: 接线 + 通知

在 `extension.ts` 加一个小的 `RunEnds`（或直接在 `reflect` 里），持有一个 `notifiedRunId`，用 `shouldNotifyRunEnd` 判定后 `vscode.window.showWarningMessage(...)`，点击 `focusChat()`。参照 `deliverables.ts` 的 `onRunEnd` 形状与 `approvals.ts` 的通知写法。

**Verify**：`cd editors/vscode && npm test` → 全绿。

### Step 3: 单测 + 真机

- `src/sessionState.test.ts` 加纯函数用例（完成不通知、失败通知、同一 run 不重复、回放不重复）。
- 真机：面板不可见时让一轮失败（例如让代理跑一个必然失败的命令）→ 收到通知；点通知进面板。

**Verify**：`cd editors/vscode && npm test` 全 pass；真机现象写进报告。

## Commands

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass |

## Scope

**In scope**：`editors/vscode/src/sessionState.ts`（或新 `src/runEnd.ts`）、`src/runEnd.test.ts`（若新建）、`src/sessionState.test.ts`、`src/extension.ts`。
**Out of scope**：状态栏文案改动、审批通知、webview 侧。

## Done criteria

- [ ] 纯决策函数有单测（完成/失败/去重/回放四态）
- [ ] `npm run typecheck && npm test` 全绿
- [ ] 真机失败一轮有通知、点按进面板
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- Step 1 给 `RunEnd` 加字段后需要改动的调用点超出 `sessionState.ts` 与 `sessionState.test.ts`（例如 `extension.ts` 里已有别的地方逐字段读 `lastRunEnd`）→ 停下报告。
- 通知会与审批通知互相覆盖 → 停下报告。

## Maintenance notes

- 与 plans/415（QuickPick）共用「面板不可见也能推进」的触发链路，落地上可一起设计。
- 明确推迟：失败通知里直接重试的按钮。
