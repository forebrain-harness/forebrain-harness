# Plan 409: 补齐 VS Code 插件的测试缺口——原生审批门、命令/交付物的纯决策、二进制发现、webview 入口接线

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告。完成后更新 `plans/README.md` 里本计划的状态行（评审派出且评审维护索引时不要改）。
>
> **Drift check（先跑）**：
> ```
> git diff --stat b9554901 -- editors/vscode/src editors/vscode/webview/src
> git status --porcelain -- editors/vscode/src editors/vscode/webview/src
> ```
> 必须为空。`frontend/`、`plans/` 下的改动是并行会话的，不是 drift。内容不符才是 STOP。

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: LOW（只加测试与窄接缝，不改用户可见行为）
- **Depends on**: none
- **Category**: tests
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters

审计确认四处「改了不会有任何测试报警」的缺口：

1. **`approvals.ts` 零测试**——原生审批通知（Approve/Deny/Open panel）、4 秒对账、接受/拒绝的 REST 路径全都没覆盖。对账坏掉会残留幽灵审批或漏掉新审批，这是高危路径。
2. **`commands.ts`/`deliverables.ts` 的决策没覆盖**——`BUSY_CODES` 的「另一端在跑」分支、交付通知的去重，都只有被间接依赖的 `sessionTarget`/`deliverableGate` 被测。
3. **二进制发现与 no-binary 分支零覆盖**——`findForebrainBinary` 的 PATH 扫描、`start()` 的 `unavailable/no-binary` 都没测（`appServer.test.ts` 唯一用例固定用 `process.execPath`）。
4. **webview 入口接线零覆盖**——`installWebviewTransport` 的 `window.addEventListener('message', …)` 掉线时所有 RPC 挂起、theme 不再应用，而 74 个测试全绿（`transport.test.ts` 用 `bindHostChannel` 手工泵帧，恰好绕过了这个监听）。

## Current state

- `approvals.ts` 直接 `import * as vscode`，通过 `vscode.l10n.t(...)` 与 `vscode.window.showWarningMessage/showInformationMessage/showErrorMessage` 工作；`ApprovalDeps` 已注入 http/session/notifications/focus/reconciled/log（:30-39）。
- `commands.ts:22-27` 的 `BUSY_CODES` 是模块私有 `Set`；`send()`（:135-169）用 `err instanceof TurnRefusedError && BUSY_CODES.has(err.code)` 分流。
- `deliverables.ts:43-48` 的去重逻辑内联在 `onRunEnd`：`if (!delivery || delivery === previous.lastDelivery || delivery.runId === this.announced) return;`。`SessionState.lastDelivery` 形状见 `sessionState.ts:61`（`{ runId, files } | null`）。
- `appServer.ts:75-89` `findForebrainBinary(binaryPath, env)` 已导出；`start()`（:122-130）在无二进制时 `setState({kind:'unavailable',reason:'no-binary',...})` 并 throw。
- `transport.ts:454-470` `installWebviewTransport()` 末行 `window.addEventListener('message', (event) => transport.onHostMessage(event.data))`；`onHostMessage` 对 `theme` 帧调用 `applyTheme`（写 `document.documentElement.classList`）。
- 测试样板：`src/webviewRpc.test.ts`（假 deps 注入）、`src/sessionTarget.test.ts`（纯函数）、`src/appServer.test.ts`（真实子进程 fixture `src/testing/appServerChild.cjs`）、`webview/src/transport.test.ts`（`installWebviewTransport` + `bindHostChannel`）。
- 基线（2026-11-30）：`cd editors/vscode && npm test` 94 例 93 pass/1 skip；`cd editors/vscode/webview && ./node_modules/.bin/vitest run` 74 pass；`npm run typecheck` / `vue-tsc --noEmit` 均 exit 0。

## Commands you will need

| 用途 | 命令 | 预期 |
|---|---|---|
| 宿主类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 宿主测试 | `cd editors/vscode && npm test` | 全 pass（基线 94，1 skip 正常） |
| webview 类型检查 | `cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` | exit 0 |
| webview 测试 | `cd editors/vscode/webview && ./node_modules/.bin/vitest run` | 全 pass（基线 74） |

## Scope

**In scope**：
- `editors/vscode/src/approvals.ts`（仅加注入接缝）、`editors/vscode/src/approvals.test.ts`（新建）
- `editors/vscode/src/extension.ts`（给 `Approvals` 传新接缝，其余不动）
- `editors/vscode/src/commands.ts`（只改 import/调用）、`editors/vscode/src/sessionSocket.ts`（加 `isBusyRefusal`）、`src/sessionSocket.test.ts`
- `editors/vscode/src/deliverables.ts`（只改 import/调用）、`editors/vscode/src/deliverableGate.ts`（加 `shouldAnnounceDelivery`）、`src/deliverableGate.test.ts`
- `editors/vscode/src/appServer.test.ts`
- `editors/vscode/webview/src/transport.test.ts`

**Out of scope**：
- 改动任何用户可见行为或字符串（`t` 的 key 与文案必须逐字不变）。
- `editors/vscode/webview/src/App.vue`、`components/**`（并行会话在改）。
- 给 `commands.ts`/`deliverables.ts` 引入完整 `vscode` 桩（见下「接缝」）。

## Git workflow

- 分支：`advisor/409-vscode-test-gaps`（或仓库惯例）。按步提交，消息风格见 `git log`。
- 不 push、不开 PR。隔离工作区派发时分支在 `.worktrees/<short-kebab-name>`。

## 接缝约定（重要）

`approvals.ts`/`commands.ts`/`deliverables.ts` 现在都直接 `import * as vscode`，而 `vscode` 被 esbuild externalize，`node --test` 无法解析——所以这些模块目前无法被单测。**不要**为此引入完整的 `vscode` 桩或 `Module._load` hack。按仓库既有做法（`webviewRpc.ts` 的 `WebviewRpcDeps`、`sessionSocket.ts` 的 `SessionSocketOptions`）：把要测的决策抽成**导出纯函数**，或把 `vscode` 的那一小片经 deps 注入。

## Steps

### Step 1: 给 `Approvals` 注入宿主 UI 接缝，并补测试

- `approvals.ts`：在 `ApprovalDeps`（:30-39）末尾加：
  ```ts
  /** 宿主 UI 接缝：本地化字符串与原生通知。字段名必须是 `l10n`（见下）。 */
  readonly l10n: { t: (source: string, ...args: unknown[]) => string };
  readonly notify: {
    readonly warning: (message: string, ...items: string[]) => Promise<string | undefined>;
    readonly information: (message: string, ...items: string[]) => Promise<string | undefined>;
    readonly error: (message: string) => Promise<void>;
  };
  ```
  把文件里所有 `vscode.l10n.t(X)` 换成 `this.deps.l10n.t(X)`（`:70-71`、`:73-74`、`:93-94`），`vscode.window.showWarningMessage/showInformationMessage/showErrorMessage` 换成 `this.deps.notify.*`（`:73-74`、`:91`）。`import * as vscode from 'vscode'` 若已无其它用途则删除。
- **为什么接缝必须叫 `l10n.t`**：`src/l10n.test.ts:38-52` 用正则 `/l10n\.t\(\s*(?:'…'|"…")/g` 扫 `src/*.ts`（非测试）里的字面量，逐个要求出现在 `l10n/bundle.l10n.zh-cn.json`。写成 `this.deps.l10n.t('Approve')` 时正则仍然命中，翻译完整性门禁继续管着这几条字面量；若把接缝命名成 `t`（`this.deps.t('Approve')`），这些字面量就从门禁视野里消失——**测试不会因此变红**（它只检查「找到的串有没有翻译」，`count > 0` 由别的文件保底），但译文会静默腐烂。
- `extension.ts`：`new Approvals({...})`（:78）处补：
  ```ts
  l10n: { t: (source, ...args) => vscode.l10n.t(source, ...args) },
  notify: {
    warning: (message, ...items) => vscode.window.showWarningMessage(message, ...items),
    information: (message, ...items) => vscode.window.showInformationMessage(message, ...items),
    error: (message) => vscode.window.showErrorMessage(message),
  },
  ```
- 新建 `src/approvals.test.ts`，用假 deps 覆盖：
  1. 新 pending 且面板不可见、通知开启 → 调 `onState` 后 `notify.warning` 被调用，参数含 `Approve`/`Deny`/`Open panel`；**`announce` 是 `void` 起的异步**（:54），断言前要等它落定（`await new Promise((r) => setTimeout(r, 0))` 或照 `appServer.test.ts:36-43` 的 `waitFor`）；
  2. 构造一个 `toolName` 为空的 `PendingApproval` → 走 `notify.information`，只给 `Open panel`（这是**该分支**的单元覆盖；真实的 `user_interaction` 目前带 `toolName: 'user_interaction'`，见 plans/415——415 落地后此分支的判据会从「toolName 为空」改成按 kind 判，届时这条用例要跟着改）；
  3. 面板可见或通知关闭 → 不通知；
  4. 已在 `previous.pending` 里的 id → 不重复通知；
  5. 选 `Open panel` → `focusPanel` 被调；选 `Deny` → `postJson('/api/actions/<id>/deny', { decision: 'deny' })`；
  6. `reconcile` 拿到列表 → `reconciled` 收到 id；`getJson` 抛错 → 记 log、不调 `reconciled`。`reconcile` 是私有方法、由 `setInterval`（`RECONCILE_MS = 4_000`，:18）驱动：用 `node:test` 的 mock timers 推进——`const clock = t.mock.timers; clock.enable({ apis: ['setInterval'] }); … clock.tick(4_000); await <flush>`，**不要**真等 4 秒；
  7. `dispose()`（:59-62）后再 `onState` 不排新 timer。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿（含新 `approvals.test.ts`，且总时长没有因 4 s/15 s 的真实等待跳增）。

### Step 2: `commands` / `deliverables` 的纯决策测试

**执行修订（2026-11-30，评审）**：原写法把纯函数放进 `commands.ts`/`deliverables.ts`，但这两个文件顶层 `import * as vscode`，而 `vscode` 被 esbuild externalize，`node --test` 无法解析——纯函数放这里根本不可测（执行器实测 `Cannot find module 'vscode'`）。仓库既有做法是把决策放进 vscode-free 模块（见 `commands.ts`/`deliverables.ts` 文件头注释：「Every decision lives elsewhere and is tested there」）。故：

- `sessionSocket.ts`（vscode-free，`TurnRefusedError` 所在）：把 `BUSY_CODES` 收成一个导出纯函数 `export function isBusyRefusal(code: string): boolean`；`commands.ts` 删掉本地 `BUSY_CODES` 并 import 它，`send()` 改用它。断言 4 个 busy 码为真、其余为假，加进既有 `src/sessionSocket.test.ts`。
- `deliverableGate.ts`（vscode-free，交付决策既有归属）：抽出导出纯函数
  ```ts
  export function shouldAnnounceDelivery(
    previous: { readonly runId: string } | null | undefined,
    next: { readonly runId: string } | null | undefined,
    announced: string,
  ): boolean
  ```
  语义与现状逐字一致（`!next` → false；`next === previous` → false；`next.runId === announced` → false；否则 true）。`deliverables.ts` 的 `onRunEnd` 改用它。覆盖这四条，加进既有 `src/deliverableGate.test.ts`。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 3: 二进制发现与 no-binary 分支

在 `src/appServer.test.ts` 追加：
1. `findForebrainBinary('', { PATH: <临时目录> })` 命中目录里名为 `forebrain` 的普通文件 → 返回它（实现只判 `stat().isFile()`，不判可执行位，所以普通文件就够）；
2. `findForebrainBinary('', { PATH: '/nonexistent-dir' })` → `undefined`；
3. `findForebrainBinary('<一个存在的可执行文件>', ...)` → 返回该路径（引用既有 `process.execPath` 用法）；
4. `new AppServerLink('<不存在的路径>', log, process.env, ['app-server']).start()` reject，且 `currentState.kind === 'unavailable'`、`currentState.reason === 'no-binary'`、`currentState.detail` 非空——**逐字段断言，不要对整个对象 `deepEqual`**：状态里除 `reason` 外还有 `detail`（`appServer.ts:122-130`）。

**Verify**：`cd editors/vscode && npm test` → 全绿。

（附带一行：`findForebrainBinary` 的注释说「first `forebrain` on PATH that is executable」（`appServer.ts:70-73`），实现只判 `isFile()`。测试按实现写；把注释里「executable」改成「a plain file」即可，不改行为。）

### Step 4: webview 入口接线的真监听测试

在 `webview/src/transport.test.ts` 加一条：在 `beforeEach` 已有的 `installWebviewTransport()` 之后，**不经** `bindHostChannel`，直接
```ts
window.dispatchEvent(new MessageEvent('message', { data: { type: 'theme', dark: true } }))
```
断言 `document.documentElement.classList.contains('dark')`（`applyTheme` 的效果）。这证明 `window.addEventListener('message', …)` 真的接线；注释里「only a real mount proves it is wired」的缺口由此补上。（`beforeEach` 每次 `installWebviewTransport()` 都会再加一个 `message` 监听，本文件没有移除它们；多个监听对同一个 `transport` 应用同一帧，断言不受影响，`afterEach` 已经清掉 `dark` 类。）

**Verify**：`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit && ./node_modules/.bin/vitest run` → 全绿；把 `transport.ts:467` 的监听注释掉 → 新用例变红，再恢复。

## Test plan

- 新增文件：`src/approvals.test.ts`、`src/commands.test.ts`、`src/deliverables.test.ts`；扩充 `src/appServer.test.ts`、`webview/src/transport.test.ts`。
- 结构样板：分别照 `src/webviewRpc.test.ts`（假 deps）、`src/sessionTarget.test.ts`（纯函数）、`src/appServer.test.ts`（真实子进程）、`webview/src/transport.test.ts`（jsdom + `installWebviewTransport`）。
- 验证：`cd editors/vscode && npm test` 与 `cd editors/vscode/webview && ./node_modules/.bin/vitest run` 全 pass。

## Done criteria

- [ ] `cd editors/vscode && npm run typecheck` exit 0
- [ ] `cd editors/vscode && npm test` 全 pass，含 `approvals.test.ts`/`commands.test.ts`/`deliverables.test.ts` 与二进制发现用例
- [ ] `cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit && ./node_modules/.bin/vitest run` 全 pass，含 theme 监听用例
- [ ] `git status --porcelain` 只出现 in-scope 文件
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 基线命令在改动前就不绿。
- 给 `Approvals` 加接缝会改变用户可见文案或 `l10n` 键（不允许；文案逐字保留）。
- 为了测 `commands.ts`/`deliverables.ts` 而需要引入完整 `vscode` 桩（超出「纯函数接缝」范围）→ 停下报告，只保留纯决策用例。
- 某步验证失败两次后仍不绿。

## Maintenance notes

- 以后给宿主模块加逻辑，优先「导出纯函数 + 假 deps 注入」而不是直接 `import * as vscode`；这是仓库既有做法。
- 评审重点：`approvals.test.ts` 是否真的断言了 REST 路径与「面板可见不通知」；Step 4 是否真的走了 `window` 事件（而不是又用 `bindHostChannel`）。
- 明确推迟：`commands.ts`/`deliverables.ts` 的端到端（真 `vscode`）测试——需要 `vscode` 测试运行器，本计划用纯决策覆盖替代。
