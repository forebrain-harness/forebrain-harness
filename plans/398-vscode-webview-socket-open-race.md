# Plan 398: VS Code 插件「WebSocket connection failed」无法对话——webview 转发层丢失 open 前事件（并修宿主永久留存他人通知的泄漏、stdio chat socket 75s 静默必断）

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on.
> If anything in "STOP conditions" occurs, stop and report — do not improvise.
> When done, append one bullet to the top of the `## 最新审核信息` list in
> `plans/README.md` recording status, files and evidence (unless a reviewer
> dispatched you and said they maintain the index).
>
> **Drift check (run first)**:
> `git -C /Users/doudou/workspace/unionj-cloud/forebrain-harness diff --stat 48106f4e -- editors/vscode/webview/src/transport.ts editors/vscode/webview/src/transport.test.ts editors/vscode/webview/src/App.test.ts editors/vscode/src/webviewRpc.ts editors/vscode/src/webviewRpc.test.ts editors/vscode/package.json pkg/appserver/ws_socket.go pkg/appserver/ws_socket_test.go`
> plus `git status --porcelain -- <same paths>`.
> Compare the "Current state" excerpts below with the live code; a **content**
> mismatch is a STOP condition (moved line numbers alone are not drift —
> re-locate by symbol). One investigation artifact sits untracked in the tree,
> `editors/vscode/webview/src/repro-wsorder.test.ts`; Step 0 deletes it.

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改 app-server stdio duplex 的读超时语义 + 插件两端转发层）
- **Depends on**: none
- **Category**: bug
- **Planned at**: dev `48106f4e`, 2026-11-30（工作区另有未跟踪调查文件，见 Step 0）
- **Landing name**: `plans/398-vscode-webview-socket-open-race.md`

## Why this matters

Owner 本机装了 `forebrain.forebrain-vscode-0.2.1`（`editors/vscode/out/forebrain-vscode-0.2.1.vsix`，
2026-11-30 11:06 打包），在插件面板 composer 发消息，约 75 秒后弹出
`请求失败 / WebSocket connection failed`，**完全无法对话**。插件 HTTP 面正常（面板渲染、
会话列表、`GET/POST /api/…` 全 200/201），只有 chat socket 用不了。

本计划一次修三条根因（后两条是同一轮定位里实测出来的相邻缺陷，按 owner 常设裁决
「预存问题必须本期一并修复，不立计划」一并处理）：

1. **报障主路径**：webview 转发层在 `ws.open` 应答之前收到的 `wsState`/`wsFrame` 被静默丢弃
   → socket 在页面上永远 `CONNECTING`、`onopen` 不触发 → `start_run` 从不发出。
2. 宿主的 `WebviewRpc` 把**不属于自己**的 socket 通知（宿主自己那条 `SessionSocket` 的
   run 帧）无限留存；自己的 socket 关掉之后那条 `up:false` 也被留存 —— 两者都只进不出。
3. **stdio chat socket 只要 75 秒没有「客户端发来的数据」就必被关闭**，而设计上用来续期的
   `ws.pong` 根本续不了（`ReadMessage` 在进入时把 deadline 快照进 timer）。实测：每 20 秒
   回一次 pong 的 socket 仍在 **74.6 秒**收到 `ws.state{up:false,error:"closed"}`。
   → 任何超过 75 秒的回合都会中途断流，observer socket 每 75 秒空转一轮。

三条合起来正好解释 owner 看到的一切：发送 → socket 未开 → 静默 75 秒 → 服务端按读超时
关闭 → 页面 `onclose` 且 `opened === false` → `WebSocket connection failed`。

## Reproduction（先跑这一步，红）

调查期已写好一个跨端复现：**真实宿主 RPC（`WebviewRpc`）+ 真实 `forebrain app-server`
子进程（`AppServerLink`）+ 真实 webview 转发层（`WebviewTransport`）**，只把 Vue 应用换成
一个直接调 `transport.openSocket()` 的循环。文件（调查期在
`editors/vscode/webview/src/repro-wsorder.test.ts`，Step 0 删除；必要时按下面重建）：

```ts
import { describe, expect, it } from 'vitest'
import { mkdtempSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

import { AppServerLink } from '../../src/appServer'
import { WebviewRpc } from '../../src/webviewRpc'
import { installWebviewTransport, type WebviewTransport } from './transport'

const BINARY = '/Users/doudou/workspace/unionj-cloud/forebrain-harness/build/bin/forebrain'

describe('ws.open against the real app-server', () => {
  it('opens the socket the host says opened', async () => {
    const home = mkdtempSync(join(tmpdir(), 'fbrepro-'))
    const link = new AppServerLink(BINARY, () => undefined, { ...process.env, FOREBRAIN_HOME: home } as NodeJS.ProcessEnv)
    await link.start()

    let transport: WebviewTransport | null = null
    const rpc = new WebviewRpc({
      post: (message) => transport?.onHostMessage(message),
      server: () => link,
      log: () => undefined,
      workspaceRoots: () => [],
      workspaceTrusted: () => true,
      trustSet: async () => undefined,
      showWarningModal: async () => undefined,
      bindSession: async () => undefined,
      openChatSession: async () => undefined,
      reportActiveSession: async () => undefined,
      openDeliverable: async () => undefined,
      openPlanDoc: async () => undefined,
      openFileRange: async () => undefined,
      openWorkspaceFolder: async () => undefined,
    })
    ;(globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi = () => ({
      postMessage: (message: unknown) => rpc.onMessage(message),
    })
    transport = installWebviewTransport()

    const results: string[] = []
    for (let i = 0; i < 20; i++) {
      const ws = transport.openSocket()
      let opened = false
      let closed = false
      ws.onopen = () => { opened = true }
      ws.onclose = () => { closed = true }
      await new Promise((r) => setTimeout(r, 400))
      results.push(opened ? 'open' : closed ? 'closed' : 'stuck')
      ws.close()
      await new Promise((r) => setTimeout(r, 50))
    }
    console.log('RESULT', JSON.stringify(results))
    console.log('counts', results.filter((r) => r === 'open').length, '/', results.length)
    await link.dispose()
    expect(results.filter((r) => r === 'open').length).toBe(results.length)
  }, 120_000)
})
```

命令与实测（2026-11-30；`FOREBRAIN_HOME` 是临时目录，不碰真实 home）：

```bash
cd editors/vscode/webview && corepack pnpm exec vitest run src/repro-wsorder.test.ts
# RESULT ["open","stuck","stuck","open","stuck","stuck","open","stuck","stuck","open",
#         "stuck","stuck","open","stuck","stuck","stuck","stuck","open","stuck","stuck"]
# counts 6 / 20
# AssertionError: expected 6 to be 20
```

即 **14/20 的 socket 永远到不了 `onopen`**。修好之后同一命令应 20/20（Step 7 复跑）。

第三条根因的独立探针（stdlib 直连，约 80 秒）：

```bash
# ws.open 后每 20 秒发一次 {"method":"ws.pong","params":{"socket":0}}
# 实测输出：note: ws.ping ×3 → DOWN at 74.6 s: {'code': 1000, 'error': 'closed', 'socket': 0, 'up': False}
```

现场证据（owner 机器 `~/Library/Application Support/Code/logs/20261130T110741/window1/exthost/output_logging_20261130T110742/1-Forebrain.log`）：
`POST /api/chat/sessions -> 201` 之后**再没有任何 turn 事件**；两次尝试分别落在
`03:07:44`（面板挂载）与 `03:09:43`（建档发送），相隔约 2 分钟，与「75 秒后失败再试一次」
一致（日志只证明 HTTP 正常、turn 没起来，不证明「立刻报错」）。

## Root cause（file:line 均经实读 + 上面三个探针核对）

### 根因 1：转发层丢弃 `ws.open` 应答之前到达的 socket 事件

1. **webview 侧只认已注册 id**：`editors/vscode/webview/src/transport.ts:127-140`，
   `wsFrame`/`wsState` 查不到 target 就 `return`；注册只发生在 `ws.open` 应答的 `.then`：
   `transport.ts:266-280`（`this.sockets.set(...)` 全类唯一出现在 `:275`），
   `markOpen()` 唯一调用点 `:137`，`pump()` 唯一调用点 `:130`，`HostSocket` 无超时无重连
   → **没有任何其它路径能把丢掉的 `up:true` 补回来**。
2. **顺序是被宿主自己「造」出来的，不只是 pipe 的随机性**：服务端 `pkg/appserver/ws_socket.go:281`
   先 `emitState(true)`（进 `outbound`，由 `:196-218` 的 pump goroutine 写 stdout），
   `:287` 才返回应答（另一条写路径），两者无全序（直连打点：state 先到 5/30）。
   但更关键的是 `WebviewRpc` 的**同步分发 + 应答前重放**：一个 stdout chunk 里的帧被同步按序
   交给 `onServerNote`（`webviewRpc.ts:177-188`），未知 id 先被 hold（`:181-186`），
   而 `openSocket()` 在 `:298-303` 把 hold 的 state **先 post 出去**，`handleRpc:137` 之后才
   post 本应答。于是只要 state 与应答落在同一个 chunk（实测 12/20），webview **必然**先看到
   state、后看到应答 → 那一帧被丢。这就是「服务端 state 先行只占 1/6，页面却 70% 打不开」的落差来源。
3. **下游症状（全部是既有代码，不改）**：`ws.onopen` 在
   `frontend/src/composables/useChatStream.ts:6640`，`start_run` 在 `:6656` 起——只有
   `onopen` 里才发；服务端 75 秒读超时（`pkg/gateway/server.go:1353`）后关 socket 并推
   `ws.state{up:false}`；此时页面 socket 已注册 → `onclose` 触发 → `opened === false` →
   `new Error('WebSocket connection failed')`（`useChatStream.ts:6683`），正是报障文案。
   用户可见面不止 chat：`switchMode` 的临时 socket 有 10 秒定时器（`:6296`），
   observer socket 每 75 秒被判死一次再重连（`:4098`）。
4. **爆炸半径**：webview 里开 chat socket 的四处全部走同一个 transport——
   `useChatStream.ts:4134`（observer）、`:6286`（切模式）、`:6609` 区段（发送）、
   `frontend/src/lib/batchRun.ts:49`（批量任务）。一处修好四处生效。

### 根因 2：宿主把不属于自己 / 已经关掉的 socket 通知永久留存

`editors/vscode/src/webviewRpc.ts:181-186` 对**任何**未知 id 都照收：

```ts
if (this.localIdOf(serverId) < 0 && note.method !== 'ws.ping') {
  const held = this.pendingNotes.get(serverId) ?? [];
  held.push({ method: note.method, params });
  this.pendingNotes.set(serverId, held);
  return
}
```

`pendingNotes` 只在**自己注册**该 id 时删除（`:300-302`）。两条只进不出的入口，都已核实：

- **别人的 socket**：`extension.ts:113` 为面板建的 `SessionSocket` 也在同一个
  `AppServerLink.subscribe` 上（`sessionSocket.ts:92`），它绑定的会话每个 run 事件都是
  `ws.frame`；每个视图（chat 两种容器 + Sessions 列表，`extension.ts:248`/`:294` 各建一个
  `WebviewRpc`）都把整段会话的帧存一份。同一根因的可见面：`routeServerNote` 的
  `case 'ws.ping'`（`webviewRpc.ts:219-225`）不看归属，替别人的 socket 回 `ws.pong`。
- **自己 socket 的收尾**：`closeSocket`（`webviewRpc.ts:315-324`）先 `sockets.delete(id)`，
  随后 app-server 的 `emitState(false, …, "closed")`（`ws_socket.go:174`）到达时又变成
  未知 id → 每关一条 socket 留一条，永不释放。

### 根因 3：stdio chat socket 的 75 秒读超时把 pong 续期做成了死代码

`pkg/appserver/ws_socket.go:62-91` 的 `ReadMessage` 在**进入时**把 `s.readDeadline` 快照成
一个 `time.NewTimer` 并阻塞；`SetReadDeadline`（`:138-146`）只改字段，改不动已经建好的
timer。于是 `pong` 处理器里的「续 75 秒」（`pkg/gateway/server.go:1354-1356`，
`webviewRpc.ts:219-221` 的注释也这么写）对 stdio 通道**不生效**：客户端只要 75 秒没发
数据，`serveChatSocket` 的读循环（`server.go:1758-1763`）就读到 `errWSIdle` 并退出 →
`defer c.Close()` 推 `up:false`。实测：回 pong 的 socket 74.6 秒关闭。
网络 WebSocket 没这个问题（gorilla 的 `SetReadDeadline` 会立刻打断阻塞读），
所以这是 plan 396 新增 stdio duplex 时带进来的语义落差——`WSDuplex` 的注释
（`server.go:970-973`）还写着「两种承载行为一致」。

## Fix design

### 修复 1（根因 1）：转发层「先收着、注册后按到达序重放」

在 `editors/vscode/webview/src/transport.ts` 复刻宿主已有的同一模式（`pendingNotes` 是既有先例，
不是新概念），但按 webview 的信封保存。**注意命名**：类里已有
`private readonly pending = new Map<number, Pending>()`（`transport.ts:45`，RPC 关联表），
新表必须叫别的名字，用 `pendingNotes`（与宿主同名，镜像关系一眼可见）。

```ts
/** Notes that raced the ws.open answer: the host id reaches the page before the
 *  socket registers, so its first link state and frames wait here and are
 *  replayed in arrival order — the webview's half of the race
 *  webviewRpc.pendingNotes already covers on the host's side. */
private readonly pendingNotes = new Map<number, Array<
  { type: 'wsState'; up: boolean; error?: string } |
  { type: 'wsFrame'; frames: string[] }>>()
```

- `onHostMessage` 的 `wsFrame`/`wsState` 分支：target 存在 → 走今天的
  `applyFrames`/`applyState`；不存在 → 追加进 `pendingNotes`（保持到达顺序）。
- `openSocket()` 的 `.then`：**先** `socket.hostId = answer.socket`，**再**
  `this.sockets.set(...)`，**再**按序重放并 `delete` 该 id。
  `hostId` 必须在重放**之前**赋值：重放会同步触发页面的 `onopen`，而
  `onopen` 里立刻 `ws.send(...)`，`HostSocket.send` 要求
  `readyState === OPEN && hostId !== null`（`transport.ts:385-388`）。
- 把今天的 `markOpen()/markClosed()/pump()` 三处调用抽成 `applyState/applyFrames` 两个私有方法，
  注册后与重放共用一份实现（一处语义一个实现）。
- 不给 `markOpen` 加幂等判断：`emitState(true)` 全仓只有一个调用点（`ws_socket.go:281`），
  一条 socket 只会 up 一次，双 `onopen` 不可达。

**承重前提（写进代码注释）**：重放是安全的，只因为所有调用方都在 `openForebrainChatSocket()`
返回后**同步**挂 `onopen`/`onmessage`（`useChatStream.ts:4134`、`:6286`、`:6640` 区段、
`batchRun.ts:49`），而注册发生在应答的微任务里，永远晚于这些同步赋值。

### 修复 2（根因 2）：只在自己有 `ws.open` 在飞时收着

不需要协议字段、不需要给 socket 打标签：**一条未知 id 的通知只可能属于「本 dispatcher 刚发出、
尚未拿到应答」的 open**；没有在飞的 open 时，它一定不是我们的（是本进程里宿主
`SessionSocket` 的，或自己已关掉的那条）。

`editors/vscode/src/webviewRpc.ts`：

- 新增 `private opensInFlight = 0`。
- `onServerNote`：**三类通知（`ws.frame`/`ws.state`/`ws.ping`）先统一过归属判定**——
  未知 id 且 `opensInFlight === 0` → 直接 `return`（`ws.ping` 也不再替别人的 socket 回 pong）；
  未知 id 且在飞 → `ws.frame`/`ws.state` 照今天的 hold；`ws.ping` 仍**即时**回
  `ws.pong`（窗口只有毫秒级，回一条自己马上要认领的 ping 无害，且不把控制帧塞进重放队列）。
  已注册 id → 照今天路由。
- `openSocket()`：请求前后 `opensInFlight += 1` / `finally { opensInFlight -= 1 }`；
  在 finally 里当计数归零时 `this.pendingNotes.clear()`——到那一刻还没被任何应答认领的 id
  一定不是我们的，留着就是泄漏。
- 自己 socket 关闭的收尾：`closeSocket` 已经 `sockets.delete(id)`，随后到达的 `up:false`
  落在上面同一条判据上（此时无在飞 open）→ 丢弃，不再留存。

**评估过、不采用的替代**（复核者与我都核过，写在这里免得下一个人再走一遍）：

- **只在宿主侧改 3 行**（把 `openSocket` 的重放推迟到应答 post 之后）：能消掉本次观察到的顺序，
  但把不变式押在另一个文件里的一处时序上，webview 侧「浏览器替身」的契约仍然破着
  （任何未来在注册前推帧的写法都会复发）。修在最窄的拥有者＝转发层。
- **给 socket 加 tag、服务端原样回带**：能精确归属，但要改 Go 协议 + 两个客户端 + 兼容分支
  （旧二进制不带 tag），而且修不掉「自己 socket 关闭后的收尾」那一半泄漏。开窗判据更小且两半都盖。

### 修复 3（根因 3）：stdio 的读 deadline 必须能在阻塞中移动

改 `pkg/appserver/ws_socket.go` 的 `stdioSocket`：让 `ReadMessage` 在 deadline 变化时重新起算，
而不是进入时快照一次。

```go
// 字段
deadlineMoved chan struct{}   // 容量 1；SetReadDeadline 非阻塞投递

func (s *stdioSocket) ReadMessage() (int, []byte, error) {
	for {
		s.readMu.Lock()
		deadline, limit := s.readDeadline, s.readLimit
		s.readMu.Unlock()
		var timer *time.Timer
		var expired <-chan time.Time
		if !deadline.IsZero() {
			wait := time.Until(deadline)
			if wait <= 0 { return 0, nil, errWSIdle }
			timer = time.NewTimer(wait)
			expired = timer.C
		}
		select {
		case data := <-s.inbound:
			stopTimer(timer)
			if limit > 0 && int64(len(data)) > limit { return 0, nil, fmt.Errorf(...) }
			return len(data), data, nil
		case <-expired:
			return 0, nil, errWSIdle
		case <-s.deadlineMoved:
			stopTimer(timer)   // 重新按新 deadline 起算
		case <-s.done:
			stopTimer(timer)
			return 0, nil, io.EOF
		}
	}
}
```

`SetReadDeadline` 写完字段后非阻塞 `select { case s.deadlineMoved <- struct{}{}: default: }`。
timer 必须每条分支都 `Stop()`（不能靠 `time.After`，否则每条读都漏一个 timer）。

**承重前提（照抄不改即静默失效）**：`deadlineMoved` 必须在**创建点**初始化——
`dispatchWS` 的 `ws_socket.go:266-272` `&stdioSocket{…}` 字面量里加
`deadlineMoved: make(chan struct{}, 1)`；nil channel 下 `SetReadDeadline` 的 send 落 `default`、
`ReadMessage` 的 `case <-s.deadlineMoved` 永不触发，生产 socket 会「修了等于没修」，
而自带初始化通道的测试却全绿。凡是测试里手写字面量构造 `stdioSocket`
（如 `ws_socket_test.go:282` 的 `TestStdioSocketControlAndReadMapping` 模式）也必须补这一行。

`WSDuplex` 的注释（`server.go:970-973`）补一句：stdio 承载同样遵守 75 秒读超时，pong 经
`SetReadDeadline` 续期——修完这句才重新成立，不需要改注释内容；若执行中发现该注释必须先改语义才能自洽，
按 STOP 5 处理。

### 行为变化矩阵

| 场景 | 旧行为 | 新行为 | 备注 |
| --- | --- | --- | --- |
| `wsState up:true` 先于 `ws.open` 应答 | 丢弃 → 永远 CONNECTING，75s 后 `WebSocket connection failed` | 注册时按到达序重放 → `onopen` 恰好一次 | 报障主路径 |
| 首帧（`connected` hello）先于应答 | 丢弃 | 重放给 `onmessage` | 同一条丢失路径 |
| `wsState up:false` 先于应答 | 丢弃 → `onclose` 不触发 | 重放：先 open 再 close（浏览器语义） | 无调用方依赖 |
| 应答先于状态（现状 6/20 绿样本） | 正常 | 不变（`pendingNotes` 为空） | 回归线 |
| `ws.open` 被拒 | `onerror`+`onclose` | 不变 | 真断线仍报同一文案 |
| 宿主自己 socket 的 `ws.frame` 到达 `WebviewRpc` | 永久留存、还回 pong | 无在飞 open → 丢弃；不 pong | 根因 2 |
| 自己 socket `close` 之后的 `up:false` | 永久留存 | 无在飞 open → 丢弃 | 根因 2 |
| 客户端 75s 不发数据（回合较长 / observer 空闲） | socket 被关，流中断 | pong 每 ~20s 续期，socket 存活 | 根因 3 |
| 宿主事件循环卡死、不再回 pong | 75s 关 | 75s 关（不变） | 探活语义保留 |

## Scope

**In scope**

- `editors/vscode/webview/src/transport.ts`、`editors/vscode/webview/src/transport.test.ts`
- `editors/vscode/webview/src/App.test.ts`（**必须改**：`:49-57` 的夹具用 `setTimeout` 把 state
  推到应答之后，注释原文承认「a state frame that lands before that registration would be
  dropped」——它一直在绕开本 bug，必须翻转成「先 state、后应答」，作为 app 级红→绿）
- `editors/vscode/src/webviewRpc.ts`、`editors/vscode/src/webviewRpc.test.ts`
- `pkg/appserver/ws_socket.go`、`pkg/appserver/ws_socket_test.go`
- `editors/vscode/package.json`（仅 `version` 0.2.1 → 0.2.2，见 Step 8）
- `plans/398-vscode-webview-socket-open-race.md` 与 `plans/README.md` 索引行

**Out of scope（明确不碰）**

- `editors/vscode/src/sessionSocket.ts`（它早已按 socketId 过滤，见 `:95`/`:98`；不需要新判据
  ——上一版计划里的 tag 过滤在这是重复实现，已删除）
- `editors/vscode/src/appServer.ts`（RPC 超时、重启预算）
- `pkg/gateway/server.go` 的 chat socket 语义（75 秒超时本身保留，只让续期真正生效）
- `frontend/src/composables/useChatStream.ts` 与前端任何一行（它按浏览器语义写得对，
  缺的是 shim 的语义）
- `editors/vscode/src/extension.ts` 的 `SessionSocket` 生命周期

## Steps

**Step 0 — 清掉调查残留**
删除未跟踪文件 `editors/vscode/webview/src/repro-wsorder.test.ts`（内容已记在 §Reproduction，
Step 7 会临时重建）。
验证：`git status --porcelain -- editors/vscode/webview/src` 不含该文件。

**Step 1 — 红测试（根因 1，app 级优先）**
先把 `editors/vscode/webview/src/App.test.ts:49-57` 的夹具翻转成先投递 `wsState`、再投递
`ws.open` 的应答（保留它原有的语义，只改顺序）。
命令：`cd editors/vscode/webview && corepack pnpm exec vitest run src/App.test.ts`
预期：**FAIL**（socket 打不开，依赖该夹具的用例红）。

**Step 2 — 红测试（根因 1，单元级）**
在 `transport.test.ts` 的 `describe('the chat socket')` 末尾追加：

```ts
it('holds the link state and the frames that arrive before the ws.open answer', async () => {
  const ws = openForebrainChatSocket()
  const opened = vi.fn()
  const events: string[] = []
  ws.onopen = opened
  ws.onmessage = (event) => events.push(event.data)
  const openCall = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.open') as { rpc: number }
  // The app-server announces the socket before the host can post its answer.
  deliver({ type: 'wsState', socket: 7, up: true })
  deliver({ type: 'wsFrame', socket: 7, frames: ['{"op":"connected"}'] })
  deliver({ type: 'rpc', rpc: openCall.rpc, ok: true, result: { socket: 7 } })
  await tick()
  expect(opened).toHaveBeenCalledTimes(1)
  expect(events).toEqual(['{"op":"connected"}'])
  ws.send('{"op":"bind_session"}')
  const sent = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.send') as { params: { socket: number } }
  expect(sent.params.socket).toBe(7)
})
```

命令：`corepack pnpm exec vitest run src/transport.test.ts`
预期：**FAIL**（`onopen` 0 次、`events` 为空）。该文件现有 **16** 例，全部属于本计划回归线。

**Step 3 — 红测试（根因 2，宿主归属）**
在 `editors/vscode/src/webviewRpc.test.ts` 追加两例（照该文件 `FakeServer` 夹具）：

```ts
test('keeps nothing for a socket this dispatcher never opened', async () => {
  const { rpc, server, posted } = makeHarness()
  server.notify('ws.frame', { socket: 99, data: '{"op":"run_event"}' })
  server.notify('ws.state', { socket: 99, up: false, error: 'closed' })
  server.notify('ws.ping', { socket: 99 })
  await new Promise((r) => setImmediate(r))
  // 这张表的增长就是泄漏本身：没有公开面能观测它。
  assert.equal((rpc as unknown as { pendingNotes: Map<number, unknown[]> }).pendingNotes.size, 0)
  assert.equal(server.requests.filter((e) => e.method === 'ws.pong').length, 0)
  assert.equal(posted.length, 0)
})

test('drops the close notice of a socket this dispatcher already closed', async () => {
  const { rpc, server } = makeHarness()
  await rpc.handleRpc(1, 'ws.open', undefined)
  await rpc.handleRpc(2, 'ws.close', { socket: 1 })
  server.notify('ws.state', { socket: 1, up: false, error: 'closed' })
  await new Promise((r) => setImmediate(r))
  assert.equal((rpc as unknown as { pendingNotes: Map<number, unknown[]> }).pendingNotes.size, 0)
})
```

命令：`cd editors/vscode && npm run pretest && node --test 'dist-test/webviewRpc.test.js'`
预期：两例 **FAIL**（第一例 `pendingNotes.size` 为 2、`ws.pong` 1 次；第二例 size 为 1）。
同批再加一条并发回归（复核者建议）：两个 `ws.open` 在飞时，第三方的帧被收着；两个应答都到齐、计数归零后
表必须为空（钉住「归零清表」而不只是单 open 路径）。

**Step 4 — 红测试（根因 3，stdio 读超时）**
在 `pkg/appserver/ws_socket_test.go` 追加：一条 `stdioSocket` 阻塞在 `ReadMessage`，
0.1s 后 `SetReadDeadline(now+2s)`（模拟 pong 续期），断言 0.5s 内不返回；随后把 deadline
设成已过期，断言返回 `errWSIdle`。测试里手写的 `stdioSocket` 字面量**必须**带
`deadlineMoved: make(chan struct{}, 1)`（见 §修复 3 的承重前提，漏了修后仍是红的）。
命令：`CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver -run 'TestStdioSocket' -count=1 -v`
预期：**FAIL**（旧实现在第一次 deadline 到期就返回，续期无效）。

**Step 5 — 实施修复 1**
按 §修复 1 改 `transport.ts`。
验证：Step 1、Step 2 **PASS**；`corepack pnpm exec vitest run src/transport.test.ts src/App.test.ts` 全绿。

**Step 6 — 实施修复 2**
按 §修复 2 改 `webviewRpc.ts`。
验证：Step 3 三例 **PASS**；`npm run compile && npm run typecheck && npm test`
（宿主既有 `test()` 91 例 + 新增 3 例 = **93 pass / 0 fail**；既有夹具不带判据照旧通过）。

**Step 7 — 实施修复 3 + 全门禁**

```bash
cd /Users/doudou/workspace/unionj-cloud/forebrain-harness
CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver ./pkg/gateway -count=1      # ok
gofmt -l pkg/appserver                                                      # 空
cd editors/vscode/webview && corepack pnpm exec vitest run                  # 73 + 新增全绿
cd ../../frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck   # 0
```

再用 §Reproduction 的脚本临时重建到 `editors/vscode/webview/src/repro-wsorder.test.ts` 复跑，
预期 `counts 20 / 20`；跑完删掉该文件。
另外重跑一次 75 秒探针（Step 4 引用的 stdlib 探针脚本），预期：回了 pong 的 socket
**95 秒后仍存活**（不再 74.6 秒关闭）。

**Step 8 — 真机验收（必做，测试绿 ≠ 插件可用）**
1. `editors/vscode/package.json` 的 `version` 改 `0.2.2`（同版本 VSIX 覆盖安装会被
   `code --install-extension` 当作已安装；升 patch 让 owner 一眼确认装的是新包）。
2. `bash scripts/build-vscode-forebrain-ext.sh`（脚本自带 webview 构建 + 宿主 `npm test` +
   `vsce` 打包 → `editors/vscode/out/forebrain-vscode-0.2.2.vsix`）。
3. `code --install-extension editors/vscode/out/forebrain-vscode-0.2.2.vsix --force`
   （VS Code 1.147 成功文案是小写 `was successfully installed`）。
4. VS Code 里 **Developer: Reload Window** → 打开 Forebrain 面板 → 发一条短消息。
5. 取证：`capture screen` 证明出现流式回答而不是红色错误卡；并在报告里记录
   **从按下发送到出现回答/错误的真实秒数**；再发第二条（距第一条 > 80 秒）确认仍正常。
6. 日志取证：`…/logs/<新时间戳>/window1/exthost/output_logging_*/1-Forebrain.log` 里
   `POST /api/chat/sessions -> 201` 之后有 `agent load` / `agent tools` / turn 事件。
7. 若本机无法驱动 VS Code 窗口（无窗口控制权限），按 STOP 4 处理。

## Done criteria

1. `git diff --name-only 48106f4e` ⊆ Scope 列表（`plans/` 除外），
   `git status --porcelain` 无未跟踪的 `repro-wsorder.test.ts`。
2. Step 1–4 的新用例/翻转夹具在基线代码上红、修复后绿（红态输出留在报告里）。
3. `cd editors/vscode && npm run compile && npm run typecheck && npm test` → 0 fail。
4. `cd editors/vscode/webview && corepack pnpm exec vitest run` → 全绿；typecheck 0。
5. `CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver ./pkg/gateway -count=1` → ok；
   `gofmt -l pkg/appserver` 空。
6. 跨端复跑 `counts 20 / 20`；75 秒探针从「74.6s 关闭」变成「95s 仍存活」。
7. 真机：0.2.2 装机成功，两条消息（间隔 > 80 秒）都拿到回答，日志有对应 turn 事件。
8. `plans/README.md` 顶部追加本计划索引行（DONE + 验收日期），计划文件回填验收记录。

## STOP conditions

1. Step 1/2 在基线代码上**不红**，或跨端复跑在修复前就 20/20 —— 根因判断错了，停下报告，
   不要为了「让它红」改测试。
2. Step 3 的 `pendingNotes` 在基线代码上不增长 —— 根因 2 前提证伪，停下报告并从本计划剔除修复 2。
3. Step 4 的读超时用例在基线代码上**已通过** —— 根因 3 前提证伪，停下报告并剔除修复 3。
4. Step 8 无法安装/驱动 VS Code —— 停下，把真机项标「留 owner 目视」，其余判据照常交付。
5. 修复 3 需要改 `pkg/gateway/server.go` 的 socket 语义（例如「stdio 不该有读超时」）才能自洽 ——
   超出本计划设计，停下报告等 owner 裁决，不要顺手改协议语义。
6. 任何一处需要改 `useChatStream.ts`、`appServer.ts`、`sessionSocket.ts` 才能过门 ——
   超出 Scope，停下报告。

## Maintenance notes

- **不变式**：转发层必须像浏览器 socket 一样「注册前不丢任何事件」。以后新增任何
  host→webview 的 socket 信封都要走同一张 `pendingNotes` 表，否则同一个 bug 换个名字复发。
- **不变式**：`WebviewRpc` 只在 `opensInFlight > 0` 时收未知 id 的通知；计数归零即清表。
  这是「谁是这条 socket 的主人」的唯一判据，不要再用 id 猜测或加协议字段。
- **顺序不是协议承诺**：`ws.state{up:true}` 与 `ws.open` 应答由两个 goroutine 写出，没有全序，
  任何新客户端都不能假设顺序。
- **stdio duplex 与网络 WebSocket 的语义差异**：gorilla 的 `SetReadDeadline` 能打断阻塞读，
  自己写的 duplex 必须显式实现「deadline 可在阻塞中移动」，否则所有依赖 pong 续期的代码
  （`webviewRpc.ts:219-221`、`server.go:1354-1356`）都是死代码。这一类改写要连带核对注释。
- **遗留（不在本计划）**：`AppServerLink` 的 60s RPC 超时若先于 `ws.open` 应答触发，webview
  侧会留一条该 id 的 `pendingNotes` 条目（无对象可关联、无法删除）；有界于失败的打开次数，
  记录在此不修。
- 复核者要盯：重放是否保持到达顺序、`hostId` 是否先于重放赋值、`onopen` 是否仍恰好一次、
  `opensInFlight` 归零时确实清表、以及 stdio 读 timer 的每条分支都 Stop。
## Implementation Status

**Status**: 已实施，复核 **APPROVE**（真机界面验收未做，按 STOP 4 留 owner 目视）
**Date**: 2026-11-30
**Worktree**: `.worktrees/vscode-ws-open-race`，分支 `vscode-ws-open-race`，提交 `d1c96611`
（父 `48106f4e`），未 push、未合并 —— 合并由 owner 决定。

### 复核（tech lead 亲跑，不采信执行器报告）

| 判据 | 结果 |
| --- | --- |
| Scope：`git diff --name-only 48106f4e..HEAD` | 恰 8 文件，全在 in-scope；`git status --porcelain` 干净 |
| 红态：基线 `transport.ts` + 新测试 | 6 failed / 33 passed（1 例 unit + App 夹具翻转的 5 例） |
| 红态：基线 `webviewRpc.ts` + 新测试 | `# tests 12 / pass 9 / fail 3` |
| webview 全量 | 6 files / **74 passed** |
| 宿主 | `compile` + `typecheck` 0，`# tests 94 / pass 93 / skip 1 / fail 0` |
| Go | `./pkg/appserver` ok（含新 `TestStdioSocketReadDeadlineMovesWhileBlocked`）、`./pkg/gateway` ok、`gofmt -l pkg/appserver` 空 |
| 跨端复现（真 `WebviewRpc` + 真 `AppServerLink` + 真 transport，修复后二进制） | **20/20 open**（基线同脚本 6/20） |
| 75 秒探针 A/B（每 20s 回 pong 的请求） | 基线二进制 **DOWN at 74.6s**；修复后二进制 **95s 仍存活** |

### 偏差（均为已核实的事实订正，非设计偏离）

1. `ws.frame` 与 `ws.state` 用同一个 socket id 作键，基线红态是 `pendingNotes.size == 1`（存 2 条），
   计划写「为 2」不准确；断言仍钉「修复后为 0」。
2. Step 4 的红态分两段取得：先在不带 `deadlineMoved` 字段的用例上跑出 `errWSIdle` 红
   （基线可编译），实施修复时再把字段初始化补进用例与既有夹具字面量。
3. 探针坑（写进维护知识）：`ws.pong` 必须以**带 id 的请求**发送；当通知发会被 `handleNotify`
   丢弃（只认 `$/cancelRequest`），得到假红。
4. 新 worktree 缺 gitignored 构建物，`third_party/libtokenizers`、`third_party/pdfium` 从主树只读复制
   （未入库）；`build/bin/forebrain` 在工作区内重建供探针使用（未入库）。

### 未完成

- Step 8.4–8.6 真机界面验收（Reload Window → 面板发消息 → 截图/日志）：STOP 4，
  本环境无法向 VS Code 窗口输入，按计划留 owner 目视。
- 执行器已按 Step 8.2/8.3 打出 `editors/vscode/out/forebrain-vscode-0.2.2.vsix` 并
  `code --install-extension --force` 装进本机 `~/.vscode/extensions/forebrain.forebrain-vscode-0.2.2`。
  **owner 侧剩余两步**：① VS Code `Developer: Reload Window` 后用面板发一条消息；
  ② 修复 3 在 Go 侧，插件从 PATH 找 `forebrain`（本机是 npm 启动器 → 仓库 `build/bin/forebrain`），
  需 `make build` 重建该二进制后修复 3 才在真机生效；不重建时修复 1/2 已随 VSIX 生效。
