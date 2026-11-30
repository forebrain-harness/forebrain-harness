# Plan 406: 加固 VS Code 插件的应用服务器生命周期——子进程崩溃不拖垮 extension host、启动失败可重试、换二进制/重连不泄漏 socket

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告。完成后更新 `plans/README.md` 里本计划的状态行（评审派出且评审维护索引时不要改）。
>
> **Drift check（先跑）**：
> ```
> git diff --stat b9554901 -- editors/vscode/src editors/vscode/webview/src
> git status --porcelain -- editors/vscode/src editors/vscode/webview/src
> ```
> 必须为空。`frontend/`、`plans/`、`scripts/`、`.github/` 下的改动是并行会话的，不是 drift。内容不符才是 STOP。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改的是每窗一个子进程的生命周期与重连接线）
- **Depends on**: 建议先做 plans/405（整插件验证基线）；若 405 未落地，至少先跑基线命令确认现状为绿
- **Category**: bug / correctness
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters

插件每窗 spawn 一个 `forebrain app-server` 子进程，宿主与它之间是 stdio JSON-RPC；宿主还开一条自己的 chat socket。这条链上有四个已被证据确认的缺陷，都会让用户看到「插件/面板不可用」而不是一个错误提示：

1. **子进程崩溃会拖垮整个 extension host**：`AppServerLink.send()` 只检查 `child.stdin.destroyed` 就 `write`，且 `spawn` 只挂了 `child.on('error')`，没有 `child.stdin.on('error')`。子进程在一次 RPC 写出时死亡 → 未捕获 `EPIPE` → Node 20 默认 `--unhandled-rejections=throw`/未捕获异常退出。审计已用独立探针复现：`UNCAUGHT EPIPE`，进程退出码 7。
2. **首次启动失败后永久卡死**：`boot()` 在 `await server.start()` **之前**就把 `link = server`；`start()` 抛错时 catch 只 `setPanelState(unavailable)`，从不清 `link`。此后每次 `boot()` 都因 `if (link) return` 直接返回，面板永久 `unavailable`，只能改 `forebrain.binaryPath` 或重载窗口。
3. **切 `binaryPath` 泄漏旧 socket**：`onDidChangeConfiguration` 里 `socket = undefined` 直接丢弃引用，未 `await socket.close()`、未 `reset()`，旧 socket 的订阅仍挂在旧 link 上继续折帧。
4. **重连期可并存两个 socket**：`onConnectionState` 里 `void session.open().then(…)` 无代次守卫；状态在 open 未 resolve 时离开 ready 会再建一个 socket，旧 `.then` 仍可能 bind。

另有两处未处理拒绝：`SessionSocket.bind()`/`startRun()` 用 `void this.send(…)` 丢弃 promise，链路断开时 `send` 必 reject → 未处理拒绝。

## Current state

- `editors/vscode/src/appServer.ts`
  - `spawn()`（:207-233）：`child.stdout/stderr.on('data')`、`child.on('error'/'exit')`；**没有** `child.stdin.on('error')`。
  - `send()`（:244-257）：
    ```ts
    const child = this.child;
    if (!child || child.stdin.destroyed) return Promise.reject(new AppServerError('the app server is not running'));
    ...
    child.stdin.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
    ```
- `editors/vscode/src/extension.ts`
  - `boot()`（:332-346）：`link = server` 在 `await server.start()` 前；catch 不清 `link`。
  - `onConnectionState()`（:111-140）：`panelState.kind === 'ready' && !socket && link` 时 `void session.open().then(...)`；非 ready 时 `socket = undefined; void closing.close()`。
  - `onDidChangeConfiguration()`（:386-398）：`previous = link; link = undefined; socket = undefined; linkUp = false;` 然后 `await previous?.dispose(); await boot();`。
- `editors/vscode/src/sessionSocket.ts`
  - `bind()`（:118）与 `startRun()`（:132）：`void this.send({...})`；`send()`（:227-231）`await this.options.server.request(...)`，链路断开时 reject。
- 测试设施：`editors/vscode/src/appServer.test.ts` + `src/testing/appServerChild.cjs`（模式 `ok`/`flap`/`hangup`）；`src/sessionSocket.test.ts` 用 `FakeServer`。
- 基线（2026-11-30）：`cd editors/vscode && npm test` → 94 例 93 pass/1 skip/0 fail；`npm run typecheck` → exit 0。

## Commands you will need

| 用途 | 命令 | 预期 |
|---|---|---|
| 类型检查 | `cd editors/vscode && npm run typecheck` | exit 0 |
| 测试 | `cd editors/vscode && npm test` | 全 pass（基线 94，1 skip 正常） |
| 单包验证（405 落地后） | `bash scripts/verify-vscode-ext.sh` | exit 0 |
| 打包（改完后） | `bash scripts/build-vscode-forebrain-ext.sh` | 产出 `editors/vscode/out/*.vsix` |

## Scope

**In scope**：
- `editors/vscode/src/appServer.ts`、`editors/vscode/src/appServer.test.ts`、`editors/vscode/src/testing/appServerChild.cjs`
- `editors/vscode/src/sessionSocket.ts`、`editors/vscode/src/sessionSocket.test.ts`
- `editors/vscode/src/extension.ts`

**Out of scope**：
- `editors/vscode/webview/**`（本计划不碰 webview）。
- `editors/vscode/src/webviewRpc.ts` 的 `pendingNotes` 无界增长（另议，不在本计划）。
- 任何 VS Code API 调用语义的改变（命令、菜单、视图）。

## Git workflow

- 分支：`advisor/406-vscode-lifecycle-hardening`（或仓库惯例）。按步提交，消息风格见 `git log --oneline -20`（形如 `fix(vscode): …`）。
- 不 push、不开 PR，除非操作者明说。隔离工作区派发时分支在 `.worktrees/<short-kebab-name>`。
- 项目规则禁止提交时，改动留工作区并报告。

## Steps

### Step 1: 给子进程 stdin 挂 error 监听，并把写失败转成 reject（修 F3）

**要点：真正修掉 F3 的是 `child.stdin.on('error', …)` 这一行监听，不是 try/catch。** 写往已关管道的 EPIPE 是**异步** `'error'` 事件（不是同步 throw），`try/catch` 抓不到；`destroyed` 守卫只覆盖「写之前已销毁」，覆盖不了「写进管道时对端刚死」。`try/catch` 只兜同步 throw，作为附带保险可以留。

在 `appServer.ts` 的 `spawn()`（:207-233）里，`child.on('error')`/`child.on('exit')`（:214-215）旁边给 `child.stdin` 挂 `error` 监听：监听内不抛出，直接交给既有失败路径（`onExit`/`failAll` 会把在途 RPC 全部 reject）或就地 `reject` 该 id 的 pending；`send()`（:244-257）里把 `child.stdin.write(...)` 包进 `try/catch`（同步 throw 时 `this.pending.delete(id)`、`clearTimeout(timer)`、`reject(...)` 并 return）。要求：

- 正常路径行为完全不变（就绪后写成功、在途 RPC 正常 settle）。
- stdin 的 `error` 事件不得再变成未捕获异常；在途 RPC 要么被该 error 监听 reject、要么被 `onExit` 的 `failAll` reject（两者都接受，但不得重复崩溃）。
- 若 `child.stdout`/`child.stderr` 也需要，可同样处理，但**不是必须**。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 2: 加 F3 的回归测试（fixture 在帧中途退出 ＝ 确定性红/绿）

**不要**用「fixture 应答 probe 后 `process.exit` + 测试随后 `request()`」——这条路径走不到 EPIPE：子进程干净退出后 `child.stdin.destroyed` 已为 `true`，既有守卫会直接 reject（本机实测：exit 之后 `write` 返回 `false`、无 `'error'` 事件），红态不出现，等于空转。

确定性的复现配方（本机已实测两臂）：**让子进程在「下一帧开始到达」的那一刻退出**，父进程正在写的那一帧（>64 KiB，大于管道缓冲、一 tick 写不完）随即 EPIPE。

1. `src/testing/appServerChild.cjs` 加模式 `exit-on-frame`：应答完 probe（`answered = true`）之后，`stdin` 再收到任何 `data` 就 `process.exit(4)`——**不解析、不等整帧**。文件顶部那段模式注释一并补一行。
2. `src/appServer.test.ts` 加一条：

```ts
test('a write that lands on a dying child never escapes as an uncaught error', async () => {
  const { server } = link('exit-on-frame');
  await server.start();
  // A frame far larger than the 64 KiB pipe buffer: it cannot flush in one tick,
  // so the child dies with the rest of it still in flight.
  const huge = { method: 'GET', path: '/api/v1/projects', blob: 'a'.repeat(1 << 20) };
  const outcome = await server.request('http', huge, 15_000).catch((err: Error) => err);
  assert.match((outcome as Error).message, /app server exited \(code 4\)/);
  await server.dispose();
});
```

**为什么用 `exit(4)` 而不是 `process.kill(pid, 'SIGKILL')`**：signal 退出后 `child.exitCode` 是 `null`，`dispose()`（:187-198）会落到 `stopChild`，而它等的 `child.once('exit')` 已经发生过——要等 `stopChild` 的 5 s kill 计时器才返回，用例白慢 5 秒。`exit(4)` 让 `exitCode === 4`，`dispose()` 立即返回。

**Verify**：`cd editors/vscode && npm test` → 新用例 pass（在途 RPC 由 `onExit` 的 `failAll` reject，消息是 `the app server exited (code 4)`）。把 Step 1 的 `stdin` 监听临时去掉（`-overlay` 或就地还原）→ 该测试进程以 `Error: write EPIPE` / `Unhandled 'error' event` 崩溃（本机探针实测 `rc=1`；挂监听后 `rc=0` 并打印 `handled: EPIPE`），恢复后转绿。

### Step 3: 修 `void this.send` 的未处理拒绝（修 F17）

`sessionSocket.ts` 的 `bind()`（:118）与 `startRun()`（:132）把丢弃的 promise 接回各自的等待表，**不要只 `.catch(log)`**——只 log 的话调用方的 `bound`/`started` 会一直挂到 `REQUEST_TIMEOUT_MS`（15 s，`expect()` :245-252）才 reject，面板的 bind 白等 15 秒：

```ts
void this.send({ /* …原样… */ }).catch((err: unknown) =>
  this.fail(this.binds, requestId, err instanceof Error ? err : new Error(String(err))));
// startRun 里同样写 this.fail(this.runs, requestId, …)
```

`fail()`（:263-265）会 `take()` 出该 waiter 并 reject，15 s 的计时器一并清掉。要求：`bind`/`startRun` 自身的返回语义（`session_bound`/`run_started`/`turn_refused` 拒绝码）不变；发送失败时报的是那条 send 错误。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 4: 加 F17 的回归测试

在 `sessionSocket.test.ts` 加一条：给 `FakeServer` 加 `failSends` 开关（`request('ws.send', …)` 时 reject），断言 `bind()` 以**那条 send 错误**拒绝（不是 15 s 后的 `did not answer in time`），且测试进程不产生未处理拒绝。参考既有 `FakeServer`/`makeHarness()`（:4-66）。

**Verify**：`cd editors/vscode && npm test` → 新用例 pass 且秒级返回（不是 15 s）；还原 Step 3 → 用例因未处理拒绝使 `node --test` 报错。

### Step 5: 修 `boot()` 的 link 残留（修 F4）

`extension.ts` 的 `boot()`（:332-346）：**不要**把 `link = server` 挪到 `await server.start()` 之后——那行同时是「已有一次 boot 在跑」的守卫，挪走之后并发的两次 `boot()`（例如连续两次改配置）会各 spawn 一个子进程。保持现在的顺序（`link = server` 在 `start()` 之前），只在 catch 里清掉它：

```ts
const boot = async (): Promise<void> => {
  if (link) return;                       // still the in-flight guard
  let server: AppServerLink | undefined;  // declared outside try so the catch can see it
  try {
    const config = readAppServerConfig();
    server = new AppServerLink(config.binaryPath, log);
    link = server;
    server.onState(setPanelState);
    await server.start();
  } catch (err) {
    if (link === server) link = undefined;   // 半死的链接不能留下，否则下一次 boot 直接 return
    log(`startup failed: …`);
    setPanelState({ kind: 'unavailable', reason: 'error', detail: … });
  }
};
```

（`server` 必须在 `try` 之前用 `let` 声明：`try` 块里的 `const` 在 `catch` 里不可见。）

`server.onState(setPanelState)` 仍需在 `start()` 之前挂上，以观察 `connecting`/`unavailable`。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 6: 修换二进制的 socket 泄漏与重连竞态（修 F12、F13）

- `onDidChangeConfiguration`（:386-398）：在 `socket = undefined` 之前 `const previousSocket = socket`，并在 async 块里 `await previousSocket?.close()`；`link` 赋值/清理顺序保持「先关旧、再启新」。
- `onConnectionState`（:111-140）：引入模块级 `socketGeneration` 计数，`open` 前 `const generation = ++socketGeneration`，`.then` 回调开头 `if (generation !== socketGeneration || socket !== session) return;`；非 ready 分支 `++socketGeneration` 后再 `socket = undefined`。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿。

### Step 7: 真机验收（owner 目视，项目接受的真机闸门）

本目录没有 run skill，`extension.ts` 的接线无法用 `node --test` 直接驱动（`vscode` 被 esbuild externalize）。执行器把以下三步写进报告，由 owner 在装了插件的 VS Code 里目视：

1. **F4**：把 `forebrain.binaryPath` 指向一个不存在的路径 → 面板显示「could not start」；改回正确路径（触发 `onDidChangeConfiguration`）→ 面板恢复 connected。修复前：改回后仍卡在 unavailable。
2. **F3**：在面板里连续对话时，从外部杀掉该窗的 app-server 子进程 → extension host 不崩（VS Code 不弹「扩展宿主已终止」），面板显示 unavailable 或在有界重启后恢复。
3. **F12/F13**：对话中切换 `binaryPath` → 旧会话的状态栏计数不再更新，新连接正常；快速关开面板不出双份状态。

**Verify**：owner 目视确认；执行器把三步的实测现象写进 `plans/README.md` 本计划条目。

## Test plan

- 新增用例：Step 2（F3）、Step 4（F17）。位置：`src/appServer.test.ts`、`src/sessionSocket.test.ts`；Step 2 给 `src/testing/appServerChild.cjs` 加 `exit-on-frame` 模式（Step 4 只用既有 `FakeServer`）。
- 结构样板：`src/appServer.test.ts` 的 `linkWith`/`waitFor`；`src/sessionSocket.test.ts` 的 `FakeServer`/`makeHarness`。
- 验证：`cd editors/vscode && npm test` → 全 pass，含 2 条新用例；`npm run typecheck` → exit 0。

## Done criteria

- [ ] `cd editors/vscode && npm run typecheck` exit 0
- [ ] `cd editors/vscode && npm test` exit 0，含 F3/F17 两条新回归用例
- [ ] 两条新用例在修复前变红（overlay 或临时还原）
- [ ] `git status --porcelain` 只出现 in-scope 文件
- [ ] 真机三步现象写进报告（或明确记录因环境不足未跑）
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 基线 `npm test`/`npm run typecheck` 在改动前就不绿。
- Step 1 的修复需要改变 JSON-RPC 协议或 `request`/`send` 的对外契约。
- Step 5/6 需要改动 `extension.ts` 之外的文件（如 panel.ts、webviewRpc.ts）才能编译。
- 某步验证失败两次后仍不绿。
- 真机验收环境不可得：记录为未验，不要伪造现象，也不要因此改动 out-of-scope 代码。

## Maintenance notes

- 以后给 app-server 链路加重试/退避，注意别把 stdin 的 `error` 监听吃掉；未捕获异常必须继续为零。
- 评审重点：Step 1 的 error 监听是否会与 `onExit` 的 `failAll` 双重 settle；Step 6 的代次守卫是否覆盖 `open()` 拒绝与 `close()` 两条路径。
- 明确推迟：`webviewRpc.ts` 的 `pendingNotes` 无界增长、`approvals.ts` 的并发/跨会话对账（另立计划）。
