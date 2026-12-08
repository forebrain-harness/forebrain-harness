# Plan 464: VS Code 的 app-server 注册为 peer——TUI ⇄ VS Code 互见互通；`/api/peers` 的同目录行按会话根目录读

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/process/peers.go
> pkg/process/peer_outbound.go pkg/gateway/api_extra.go pkg/gateway/wsevents.go
> pkg/gateway/serve_run.go pkg/appserver/appserver.go` 成功后，跑
> `git diff --stat 34a1c7c6 -- <这六个文件>` 与 `git status --porcelain -- <这六个文件>`。相对基线的差异必须恰是
> plan 467 已落入的那几处（`peers.go` 里 `os.Getuid()` → `peer.SelfIdentity()`、`os.Remove` → `peer.RemoveEndpoint`、
> `Layout.SocketDir` 语义注释），此外任一文件有未提交改动，或与下文「Current state」摘录不一致即 STOP
> （行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P0（owner 2026-12-08：「vscode插件端和tui端的peer注册必须打通」）
- **Effort**: L
- **Risk**: HIGH（第三个进程类型开始写 peer 记录并接收跨进程消息：注册、按会话根目录落记录、入站路由/放行/唤醒、
  一条 REST 语义变更；每一步都有用例钉住，末尾有真 VS Code 的集成检查）
- **Depends on**: plan 467（Windows 上协议可用；macOS/Linux 上不依赖它）。463 是 TUI 面板，465 是 VS Code webview 的入口；
  465 依赖本计划。执行顺序 467 → 464 → 466 → 463 → 465。
- **Category**: feature（process / gateway / appserver）
- **Planned at**: commit `34a1c7c6`，2026-12-08，工作树干净。下文行号均指该提交。

## Why this matters

TUI 进程启动时把自己登记到 rendezvous 目录（`~/Library/Caches/forebrain/peers/<pid>.json`，带 `forebrain`
扩展块列出屏上会话与在线子代理），其它进程据此列出同目录代理、发 `peer_send`。VS Code 插件的
`forebrain app-server` 从不登记（2026-12-08 实测：两个在跑的 app-server 在该目录都没有记录）。后果：

- TUI 的 `⇄ N`、`/peers`、`peer_list`、同目录守卫都看不到 VS Code 会话；
- VS Code 会话里 `peer_list`/`peer_send` 直接报 `Peer messaging is not available right now.`
  （`Deps.Peers` 端口在、服务没起，`List()` 回 `errPeerMessagingUnavailable`）；
- `GET /api/peers` 的 `same_tree` 在 app-server 下永远为空（同一原因），VS Code 面板拿不到同目录代理。

owner 裁决：注册为 peer，三端互相可见。网关（`forebrain serve`）维持 2026-11-29 commit `46022f7c` 的裁决
**不注册**（`StartPeers` 对 kind `gateway` 置 `Deps.Peers = nil` 并直接返回），本计划不碰它。
Windows 上 `peer.Enabled()` 由 plan 467 打开；在那之前 app-server 在 Windows 上注册失败只告警（`StartPeers` 不返回错），
`/api/peers` 的 `same_tree` 走 `WorkTreePeers` 的目录回落，行为与今天一致。

## Current state

**注册与记录（pkg/process）**

- `pkg/process/peers.go:56-72` `PeerSurface{Kind string; CurrentSession func() string; Publish func(ctx,
  sessionID, runID, typ string, payload any) error; Wake func(ctx, p PeerPrompt) error}`。
- `peers.go:280-341` `StartPeers`：kind 为 `gateway` 时 `Deps.Peers = nil` 并 `return stop`；否则
  `env.setPeerService(svc)`、`svc.start(ctx)`。**`:321` `svc.entrypoint = "forebrain-tui"` 写死**。
  `pkg/process/open.go:255-257`：`env.Close()` 调 `svc.stop()` 并清 `env.peers`（幂等，`stopOnce`）。
- `peers.go:501-543` `enterModeLocked`：名字来自 `svc.name = peer.DeriveName(svc.env.LaunchDir, svc.nameTakenLocked)`
  （`:524`、`:528`），`keepName` 时沿用。`:592-608` `refreshRecordLocked` 每拍（`peerTickInterval = time.Second`，
  `:35`）重建记录、内容变了才写。
- `peers.go:862-890` `buildRecordLocked`：`Cwd: svc.env.LaunchDir`；`:894-902` `sessionID()`：
  非 gateway 取 `svc.surface.CurrentSession()`；`:907-930` `statusAndAgentsLocked`：`sid == ""` →
  `StatusIdle, nil`（**没有会话的进程不列任何代理**），否则 `root := svc.env.LaunchDir`，主代理
  `Root: root`，再接 `subagentsFor`（`:965-1001`，根缺省回落到 `root`）。
- `pkg/process/peer_outbound.go:157-185` `view(sessionID)`：`view.launchDir = svc.env.LaunchDir`（`:176`）；
  `:215-277` `candidates()` 用 `sameWorkTree(rec.Cwd, v.launchDir)`（`:224`、`:265`）给每个候选打
  `sameTree`，`List()`（`:331-356`）据此分组。`peerListPlace`（`pkg/tui/render.go:3703-3712`）与 web 的
  `placeOf` 都把 `SameTree` 画成「same tree／同目录」。
- `peer_outbound.go:60-63`：`peerKindTerminal = "terminal"`、`peerKindGateway = "gateway conversation"`、
  `peerKindSubagent = "subagent in another process"`、`peerKindAgentSess = "agent session"`；
  `:280-288` `peerKindOf(surface string, agent peer.ExtAgent) string`：子代理 → subagent，`surface == "gateway"`
  → gateway，其余一律 terminal。
- `peer_outbound.go:499-533` `peersUnder`：服务没起时回落 `workTreePeersFromDirectory`（`:548-601`，只读目录、
  按传入的 `root` 过滤）。用例 `TestPeerWorkTreeDirectoryFallbackNeedsNoRegistration`
  （`peer_worktree_test.go:258-346`）钉住了这条路。
- 测试夹具：`peerTestEnvFor(t, "tui", func() string { return "cli-sess-default" })`、
  `env.StartPeers(ctx, PeerSurface{...})`、`waitFor(t, "the FB record", func() bool { return ownRecord(t, env.dirs.fbDir) != nil })`、
  `ownRecord(t, env.dirs.fbDir)`（`peers_test.go:171-232` `TestPeerServiceRegistersInFBModeByDefault`，
  它断言 `rec.Entrypoint == "forebrain-tui"`、`rec.Cwd == env.LaunchDir`、`Forebrain.Surface == "tui"`）。
  `peer.Enabled()` 在测试二进制里要求 `FOREBRAIN_PEERS_DIR` 与 `FOREBRAIN_PEER_SOCKET_DIR` 都设了
  （`pkg/peer/paths.go:57-69`）。

**网关与 app-server**

- `pkg/gateway/serve_run.go:212-225`：网关的 `PeerSurface` 在调用点手拼
  `{Kind: opts.PeerKind, Publish: gw.publishGatewayRunEvent, Wake: func(...) { return gw.wakePeerTurn(wakeCtx, p, opts.RunSurface) }}`，
  交给 `h.StartPeers`（`h` 是 `*process.Environment`）。两个钩子都是 `*gateway.Server` 的方法：
  `publishGatewayRunEvent`（`approval.go:160-186`，接受无 run id 的 peer 事件）、
  `wakePeerTurn`（`run_control.go:362-373`，`gw.Core == nil` 时回 `process.ErrPeerWakeUnavailable`，
  否则 `startDetachedTurn(detachedTurn{SessionID, Prompt, Trigger: "peer", Origin: {Surface, ChannelID: "peer"}, Unattended: true, PromptOrigin})`）。
- `pkg/appserver/appserver.go:102-127` `Build`：`BuildCoreServer(CoreOptions{..., PeerKind: opts.peerKind(), ...})`
  后 `AttachREST`；`:132-139` `Serve`：`Build` → `defer core.Close()` → `serveChannel`。**全程没有 `StartPeers`。**
  `opts.peerKind()` 缺省是 `memory.SessionSourceVSCode = "vscode"`（`pkg/memory/jobs.go:41`）。
- `pkg/gateway/api_extra.go:2822-2855` `peerAgentRows(ctx, sessionID, page, pageSize)`：`Deps.Peers == nil`
  或 `List()` 出错 → 三个空值；`SameTree` 的候选进 `sameTree`，其余分页进 `other`。调用点
  `handlePeersDirectory`（`:2659-2691`）。文件行用的根是 `s.sessionDisplayRoot(ctx, sessionID)`
  （`peerFileRows`，`:2730-2734`）；`sessionDisplayRoot`（`wsevents.go:790-807`）查不到项目时回 `"/"`。
- app-server 进程的 `env.LaunchDir` 是**空串**（`pkg/process/open.go:436-440`：`NoLaunchProject` 时不设）——
  会话根目录解析不到时记录的 `Cwd`/代理根为空，`sameWorkTree("", …)` 对谁都为假：没有项目的窗口不进任何人的同树。
- 一个 VS Code 窗口里有**两条** chat socket：扩展宿主自己的 `SessionSocket`（`editors/vscode/src/sessionSocket.ts:1-3`
  「the extension host as one more client」，`extension.ts:420-425` 跟随 chat view 绑定，异步后绑）与 webview 的那条。
  「最近绑定」通常就是屏上会话；宿主那条后绑到同一会话，不改变结论。
- 「屏上会话」在网关侧已有的事实：每个聊天 socket 一个 `runEventSubscription`（`wsevents.go:640-653`），
  `Bind(sid)`/`BindBuffered(sid)`（`:656-665`、`:682-692`）记 `sub.sessionID`，`Unbind`/`Close` 清；
  总线 `runEventBus.subs map[int64]*runEventSubscription`（`:526-550`），`Subscribe`（`:627-639`）。
  `Server.RunEvents()` 回 `*runEventBus`（`server.go:298-304`）。app-server 的 socket 走
  `ServeStdioChatSocket`（`server.go:1351-1353`）→ 同一个 `serveChatSocket`，所以绑定同样落在这些订阅上。
- `handleSessionPeersHeld`/`settlePeerHeld`（`api_extra.go:2860-2918`）只依赖 `s.Env`，app-server 下已可用。

**前端对 kind 的措辞**

- `frontend/src/lib/peerMark.ts:39-55` `peerKindLabel`：四个 kind → `chat.peerKindTerminal/Gateway/Subagent/AgentSession`
  （`frontend/src/locales/index.ts:1838-1841` zh、`:4541-4544` en），未知值原样返回。
- webview 已有 `PeerHeldBanner`（`editors/vscode/webview/src/components/ComposerBar.vue:15-21`）与
  `heldPeers/answerPeerHeld`（`App.vue:421`），`useChatStream.ts:3916` 在 `peer_message_held` 事件时调
  `refreshPeerDirectory()`。放行/拒绝走 `POST /api/peers/held/:msgID/release|deny`。

**VS Code 集成夹具**

- `editors/vscode/src/integration/runTests.ts`：把 `build/bin` 暂存到 `editors/vscode/vendor/<triple>/bin`，
  用本机 `/Applications/Visual Studio Code.app` 起一个真实窗口（scratch workspace、`--user-data-dir`、
  scratch home 经 `forebrain.home`），在扩展宿主里跑 `dist-test/suite.js`。`runTests({...})` **没有传
  `extensionTestsEnv`**，所以 app-server 继承 runner 的环境。
- `suite.ts:71-81` `pickReachesTheChatPage`：`api.openSession(picked)` 后等 `api.activeSession() == picked`——
  即页面已 bind 到该会话。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process/ ./pkg/gateway/ ./pkg/appserver/` | 无输出，exit 0 |
| 聚焦测试 | 见下方代码块（`-run` 的交替不能写在表格里） | 见下方 |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/architecture/` | `ok` |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/process/ ./pkg/gateway/ ./pkg/appserver/ ./pkg/tui/` | `ok` 四行（`pkg/tui` 约 4 分钟） |
| 前端 kind 措辞 | `cd frontend && pnpm vitest run src/lib/peerMark.test.ts` | pass |
| VS Code 集成 | `CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain && cd editors/vscode && npm run test:integration` | 真实 VS Code 起一次，套件全过（含新增的 `windowRegistersAsAPeer`） |

数据卷低于 1 GiB 时先 `df -h /System/Volumes/Data`；`pkg/tui`/`pkg/gateway` 的链接需要数 GiB 余量。

聚焦测试必须照下面这样跑（`-run` 的交替用裸 `|`；写在表格里的 `\|` 到 shell 里是字面量，`go test` 会报
`[no tests to run]` 并 exit 0——评审实跑确认的假绿）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -v \
  -run 'TestPeerService|TestPeerRecord|TestPeerList|TestStartPeers|TestPeersDirectory|TestCurrentBoundSession|TestServe' \
  ./pkg/process/ ./pkg/gateway/ ./pkg/appserver/ | tee /tmp/464-focus.log
grep -c 'no tests to run' /tmp/464-focus.log   # 必须为 0
grep -c '^--- FAIL' /tmp/464-focus.log         # 必须为 0
grep -c '^--- PASS' /tmp/464-focus.log         # 必须 ≥ 12（本计划新增用例数；报告里写实际数字）
```

## Scope

**In scope**
- `pkg/process/peers.go`、`pkg/process/peer_outbound.go`（kind 常量与 `peerKindOf`、`view` 的根）
- `pkg/gateway/serve_run.go`（PeerSurface 的拼装收敛）、`pkg/gateway/server.go`（一个导出方法）、
  `pkg/gateway/api_extra.go`（`peerAgentRows`）、`pkg/gateway/wsevents.go`（绑定序）
- `pkg/appserver/appserver.go`（`Serve` 里启动注册）
- `frontend/src/lib/peerMark.ts`、`frontend/src/locales/index.ts`（一个 kind 的 zh/en 措辞）
- `editors/vscode/src/integration/runTests.ts`（peer 目录隔离）、`editors/vscode/src/integration/suite.ts`（一条检查）、
  `editors/vscode/README.md`（一段说明）
- 测试：`pkg/process/peers_test.go`、`pkg/process/peer_outbound_test.go`、`pkg/gateway/api_extra_test.go`、
  `pkg/gateway/wsevents_test.go`、`pkg/appserver/appserver_test.go`、`frontend/src/lib/peerMark.test.ts`

**Out of scope**
- `forebrain serve` 网关的注册（46022f7c 的裁决不变；`Deps.Peers = nil` 不动）。
- web 端 ChatView（owner 2026-12-08：「web端不做」）：`/api/peers` 在网关下 `same_tree` 仍为空。
- VS Code webview 的 `⇄ N` 入口（465）；TUI 面板（463）。
- 一个窗口里不在屏上、却在跑的会话不登记（对齐 TUI「屏上会话」的语义；见 Maintenance notes）。

## Git workflow

- 在 `.worktrees/464-vscode-app-server-peer` 隔离 worktree 里做（**从 plan 467 的提交建**；或由 operator 先把 467 合进 dev）。
- 一个提交：`feat(vscode): the app-server registers its window as a local peer`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。
- 466 → 463 → 465 的 worktree 依次从上一份的提交建（或由 operator 在两份之间把上一份合进 dev）。

## Steps

### Step 1: PeerSurface 说得出会话的根目录，记录跟着它走

1. `pkg/process/peers.go` `PeerSurface` 加一个可选钩子：

```go
	// SessionRoot is where the conversation CurrentSession names works, or ""
	// when that is the launch directory itself. A process that hosts
	// conversations in other directories — the app-server, one window per
	// project — answers here; the record's cwd, its agents' roots, its name
	// and its view of "same tree" all follow the conversation (plan 464).
	SessionRoot func(sessionID string) string
```

2. `peerService` 加两个字段与一个取值函数（持 `svc.mu` 调用）：

```go
	// namedRoot is the directory the current name was derived from: a name
	// follows the conversation's root when that changes under it.
	namedRoot string
```

```go
// sessionRootLocked is where sid works: the surface's own answer, else the
// launch directory. Caller holds svc.mu.
func (svc *peerService) sessionRootLocked(sid string) string {
	if sid != "" && svc.surface.SessionRoot != nil {
		if root := strings.TrimSpace(svc.surface.SessionRoot(sid)); root != "" {
			return filepath.Clean(root)
		}
	}
	return svc.env.LaunchDir
}
```

3. `buildRecordLocked()` → `buildRecordLocked(root string)`：`Cwd: root`；
   `statusAndAgentsLocked()` → `statusAndAgentsLocked(root string)`：删掉 `root := svc.env.LaunchDir`。
   三个调用点各算一次根：`writeRegistrationLocked`、`refreshRecordLocked`、`checkRegistrationLocked`（后两个
   经 `refreshRecordLocked` 一处即可）：`root := svc.sessionRootLocked(svc.sessionID())`。
4. 名字随根：`enterModeLocked` 两处派生名字的地方（`:524`、`:528`）改成调 `svc.renameLocked()`，
   `switchModeLocked` 的 keepName 分支不动；`refreshRecordLocked` 开头加

```go
	// The window switched to a conversation in another tree: the name is the
	// tree's, so it is derived again, exactly as a collision derives it. A root
	// that is unknown (no conversation on screen, or one without a project)
	// keeps the last name: a record that flips to DeriveName("")'s "forebrain"
	// fallback and back would leave every peer_send addressed to it
	// undeliverable (plan 464, review).
	if root := svc.sessionRootLocked(svc.sessionID()); root != "" && root != svc.namedRoot {
		svc.namedRoot = root
		svc.renameLocked()
	}
```

   `enterModeLocked` 首次派生时根可能是空串（app-server 启动、还没有会话）：`peer.DeriveName("")` 落到 `"forebrain-xx"`；
   这段时间记录不列任何代理，没人会看到这个名字；第一个会话绑定后 `refreshRecordLocked` 把它换成项目名。

```go
// renameLocked derives a fresh name from the root the record now describes.
// Caller holds svc.mu.
func (svc *peerService) renameLocked() {
	svc.name = peer.DeriveName(svc.namedRoot, svc.nameTakenLocked)
	svc.nameSource = "derived"
	svc.nameSince = time.Now().UnixMilli()
}
```

   `enterModeLocked` 里先把 `svc.namedRoot = svc.sessionRootLocked(svc.sessionID())` 再调 `renameLocked()`
   （keepName 且名字非空时只在重名时派生，保持原逻辑：`case svc.nameTakenLocked(...)` 分支里也走 `renameLocked()`）。
   TUI 不传 `SessionRoot`，根恒等于 `LaunchDir`，`namedRoot` 永不变化 → 名字跨拍不变（用例钉住）。
5. `StartPeers` `:321`：`svc.entrypoint = "forebrain-" + strings.TrimSpace(s.Kind)`。TUI 的值不变
   （`"forebrain-tui"`），VS Code 是 `"forebrain-vscode"`。
6. `pkg/process/peer_outbound.go`：常量区加 `peerKindVSCode = "vscode conversation"`；`peerKindOf` 在
   gateway 分支旁加 `if strings.EqualFold(strings.TrimSpace(surface), "vscode") { return peerKindVSCode }`。
   `view(sessionID)` 的 `:176` 改为 `view.launchDir = svc.sessionRootLocked(sessionID)`（在持 `svc.mu` 的
   那一段里），这样 `List()` 的 `SameTree` 也是相对会话根目录，与 `WorkTreePeers(root)` 同一个定义。

7. 用例（`pkg/process/peers_test.go`、`peer_outbound_test.go`）：
   - `TestPeerServiceRecordFollowsTheConversationsRoot`：`peerTestEnvFor(t, "vscode", ...)`，
     `StartPeers` 带 `SessionRoot: func(string) string { return projectA }`、`CurrentSession` 回 `"cli-a"` →
     记录 `Cwd == projectA`、`Forebrain.Surface == "vscode"`、`Entrypoint == "forebrain-vscode"`、
     `Agents[0].Root == projectA`、`Name` 是从 `projectA` 派生的（与 `peer.DeriveName(projectA, nil)` 的前缀一致、
     且不等于从 `env.LaunchDir` 派生的名字）。然后把闭包改成回 `projectB`、手动 `svc.tick()`（照
     `TestPeerServiceStatusFollowsRuns`，`peers_test.go:527`）→ `Cwd`、`Agents[0].Root`、`Name` 都换到 `projectB`。
   - `TestPeerServiceNameHoldsWhileTheRootHolds`：不传 `SessionRoot`（TUI 形态）连拍三次 `tick()`，名字与
     `NameSince` 不变。
   - `TestPeerServiceWithNoConversationListsNobody`：`CurrentSession` 回空 → 记录在、`Forebrain.Agents` 为空、
     `Cwd == env.LaunchDir`（一个没打开会话的窗口不是任何人的同目录代理）。
   - `TestPeerKindOfNamesAVSCodeConversation`：`peerKindOf("vscode", peer.ExtAgent{Kind: "primary"}) == peerKindVSCode`；
     terminal/gateway/subagent 三个旧值不变。
   - `TestPeerListMarksSameTreeAgainstTheConversationsRoot`：`startPeerOutbound(t, "cli-root", configure)`，在
     `configure` 里把 `env.LaunchDir` 之外的项目目录作为 `SessionRoot`（经 `env.StartPeers` 重新起一个带钩子的
     服务，或直接给已有服务的 `surface.SessionRoot` 赋值后 `tick()`），种一条 cwd 在该项目下的邻居记录
     （`writePeerRecord` + `terminalPeer`，`peer_worktree_test.go:413-447` 的写法）→ `List()` 里它 `SameTree == true`；
     `env.LaunchDir` 下的邻居反而是 `false`。
   - 既有 `TestPeerServiceRegistersInFBModeByDefault` 不改即绿（entrypoint、cwd、surface 的断言都还成立）。

验证：`gofmt -l pkg/process` 无输出；聚焦测试（process 行）`ok`。

### Step 2: 网关说得出「屏上是哪个会话」，并给出自己的 PeerSurface

1. `pkg/gateway/wsevents.go`：`runEventSubscription` 加 `boundAt time.Time`；`Bind` 与 `BindBuffered`
   在写 `sub.sessionID` 的地方同时写 `sub.boundAt = time.Now()`；`Unbind` 清零。总线加：

```go
// boundSessions lists the sessions live subscriptions are bound to, the most
// recently bound first. It is how a process that serves one page per window
// answers "which conversation is on screen" without being told (plan 464).
// The subscriptions are snapshotted under the bus lock and read outside it,
// the way deliver does, so no path holds both locks at once.
func (b *runEventBus) boundSessions() []string {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	subs := make([]*runEventSubscription, 0, len(b.subs))
	for _, sub := range b.subs {
		subs = append(subs, sub)
	}
	b.mu.RUnlock()
	type bound struct {
		session string
		at      time.Time
	}
	live := make([]bound, 0, len(subs))
	for _, sub := range subs {
		sub.mu.RLock()
		if sub.sessionID != "" {
			live = append(live, bound{session: sub.sessionID, at: sub.boundAt})
		}
		sub.mu.RUnlock()
	}
	sort.SliceStable(live, func(i, j int) bool { return live[i].at.After(live[j].at) })
	out := make([]string, 0, len(live))
	for _, entry := range live {
		if len(out) == 0 || out[len(out)-1] != entry.session {
			out = append(out, entry.session)
		}
	}
	return out
}
```

   （快照再读的写法照 `deliver`，`wsevents.go:603-616`：总线锁下只拷订阅指针，读订阅字段在锁外。）

2. `pkg/gateway/server.go` 在 `RunEvents()` 旁加两个导出方法：

```go
// CurrentBoundSession is the conversation a page of this process is bound to
// right now, the most recently bound one — the app-server's "conversation on
// screen" — or "" when no page is bound.
func (s *Server) CurrentBoundSession() string {
	if s == nil {
		return ""
	}
	sessions := s.RunEvents().boundSessions()
	if len(sessions) == 0 {
		return ""
	}
	return sessions[0]
}

// PeerSurface is this server's half of a process.PeerSurface for a surface
// that registers: the conversation a page is bound to, where it works, the
// run-event funnel a held peer message is published through, and the detached
// turn a peer prompt wakes (plan 464). The gateway itself never registers —
// StartPeers returns before using any of it for kind "gateway" — so the one
// construction serves both callers.
func (s *Server) PeerSurface(kind string, surface turn.Surface) process.PeerSurface {
	return process.PeerSurface{
		Kind:           kind,
		CurrentSession: s.CurrentBoundSession,
		SessionRoot: func(sessionID string) string {
			// sessionDisplayRoot answers "/" for a session whose project it
			// cannot name; that is "unknown", not a tree that holds everyone.
			if root := s.sessionDisplayRoot(context.Background(), sessionID); root != string(filepath.Separator) {
				return root
			}
			return ""
		},
		Publish: s.publishGatewayRunEvent,
		Wake: func(ctx context.Context, p process.PeerPrompt) error {
			return s.wakePeerTurn(ctx, p, surface)
		},
	}
}
```

   （`CurrentBoundSession` 取 `boundSessions()` 的首个；`RunEvents()` 对 nil server 回 nil bus，`boundSessions` 对 nil 回 nil。）
3. `pkg/gateway/serve_run.go:219-225` 的手拼改为 `h.StartPeers(ctx, gw.PeerSurface(opts.PeerKind, opts.RunSurface))`。
   kind 为 `gateway` 时 `StartPeers` 仍先返回，行为不变。
4. 用例：
   - `TestCurrentBoundSessionFollowsTheLatestBind`（`server_test.go`）：`s := &Server{}`，经 `s.RunEvents()` 取总线，
     两个订阅 A `Bind("s-a")`、B `BindBuffered("s-b")` → `s.CurrentBoundSession() == "s-b"`；B `Unbind()` → `"s-a"`；
     A `Close()` → `""`（不要直接拿 `newRunEventBus()` 调 `Server` 的方法）。
   - `TestStartPeersGatewayKeepsOnlyInProcessPeer`（既有，`peers_test.go:146`）不动即绿；
     `pkg/gateway` 里若有断言网关 `PeerSurface` 字段的用例，按新构造改断言。

验证：聚焦测试（gateway 行）`ok`。

### Step 3: `/api/peers` 的 `same_tree` 按「这个会话的根目录」读，不靠注册

`pkg/gateway/api_extra.go` `peerAgentRows` 改为：

```go
// peerAgentRows lists the agents other processes host, split by whether they
// work in this conversation's directory tree. The first half is read the way
// the terminal's footer reads it — WorkTreePeers under the conversation's own
// root, which answers with or without a running registration — so the count a
// surface shows and the rows it lists cannot disagree; it is not paged,
// because a directory tree holds few agents. The second half is the rest of
// what a running registration can reach, paged, minus the names already above.
func (s *Server) peerAgentRows(ctx context.Context, sessionID string, page, pageSize int) (sameTree, other []peerAgentRow, otherTotal int) {
	if s == nil || s.Env == nil || s.Env.Deps.Peers == nil {
		return nil, nil, 0
	}
	root := s.sessionDisplayRoot(ctx, sessionID)
	if root != string(filepath.Separator) {
		for _, peer := range s.Env.Deps.Peers.WorkTreePeers(ctx, root) {
			mark, tone := process.PeerMark(peer.Name, "")
			sameTree = append(sameTree, peerAgentRow{Name: peer.Name, Kind: peer.Kind, Status: peer.Status, Task: peer.Task, Mark: mark, Tone: tone})
		}
	}
	listing, err := s.Env.Deps.Peers.List(ctx, run.PeerCaller{SessionID: sessionID})
	if err != nil {
		return sameTree, nil, 0
	}
	listed := make(map[string]bool, len(sameTree))
	for _, row := range sameTree {
		listed[row.Name] = true
	}
	for _, peer := range listing.Peers {
		if peer.SameTree || listed[peer.Name] {
			continue
		}
		...原有 other 的构造与分页...
	}
	return sameTree, other, otherTotal
}
```

   `handlePeersDirectory` 不动。网关下 `Deps.Peers == nil` 仍三个空值（web 不变）。

用例（`pkg/gateway/api_extra_test.go`，沿用 `peerDirectoryDouble`，`:10504`）：
- `TestPeersDirectorySameTreeIsReadUnderTheConversationsRoot`：double 的 `WorkTreePeers` 回两行（名字 A、B），
  `List` 回三行（A、B 标 `SameTree`，C 不标）→ 响应 `same_tree` 恰 A、B（带 `mark`/`tone`），`other` 恰 C。
- `TestPeersDirectorySameTreeWithoutARegistration`：double 的 `List` 回错 → `same_tree` 仍是 A、B，`other` 空。
- `TestPeersDirectoryWithNoKnownRootListsNobody`：会话查不到项目（根为 `/`）→ `same_tree` 空，且 double 的
  `WorkTreePeers` 没被调用（记录调用参数）。

验证：聚焦测试（gateway 行）`ok`。

### Step 4: app-server 启动时注册，退出时注销

`pkg/appserver/appserver.go` `Serve`：

```go
func Serve(ctx context.Context, in io.Reader, out io.Writer, opts Options) error {
	core, handler, err := Build(ctx, opts)
	if err != nil {
		return err
	}
	defer core.Close()
	// The window registers as a local peer (owner 2026-12-08: the VS Code
	// extension and the terminal must see each other): its record names the
	// conversation the page is bound to, so a terminal in the same tree lists
	// it and peer_send reaches it; before any conversation is bound the record
	// lists nobody. Close stops the service again, idempotently.
	stopPeers := core.Env.StartPeers(ctx, core.Server.PeerSurface(opts.peerKind(), turn.SurfaceVSCode))
	defer stopPeers()
	return serveChannel(ctx, in, out, handler, core.Server, opts)
}
```

用例（`pkg/appserver/appserver_test.go`，照 `TestServeHandlerExitsOnEOFWithAQuietStdout` `:78` 用 `io.Pipe`
驱动、照 `TestBuildServesTheRESTAPIWithoutCron` `:308` 准备 scratch `FOREBRAIN_HOME`）：
- `TestServeRegistersTheWindowAsAPeer`：`t.Setenv` 两个 peer 目录到临时目录；`Serve(ctx, inRead, out, Options{})`
  在 goroutine 里跑；等 `<pid>.json` 出现在 `peer.NewLayout(false).Dir`；断言 `Forebrain.Surface == "vscode"`、
  `Entrypoint == "forebrain-vscode"`、`Forebrain.Agents` 为空；关闭输入让 `Serve` 返回；断言记录与 `.key` 都没了。
- `TestServeStillServesWhenRegistrationFails`：把 `FOREBRAIN_PEER_SOCKET_DIR` 指向一个不可写的路径（`StartPeers`
  只告警不返回错），`Serve` 照常应答一条 `http` RPC（照 `TestDispatchHTTPRPCAnswersWithTheRouterReply` 的请求）。

VS Code 集成夹具（两处）：
- `runTests.ts`：`runTests({ ..., extensionTestsEnv: { ...process.env, FOREBRAIN_PEERS_DIR: peersDir, FOREBRAIN_PEER_SOCKET_DIR: socksDir } })`
  （两个 scratch 目录，`finally` 里删）——否则真实 VS Code 里起的 app-server 会登记进开发者的真实 rendezvous 目录。
- `suite.ts` 加 `windowRegistersAsAPeer(api)`：在 `pickReachesTheChatPage` 之后，等 `FOREBRAIN_PEERS_DIR`
  下出现 surface 为 `vscode` 的记录，断言 `forebrain.agents[0].id == api.activeSession()`，**并断言
  `forebrain.agents[0].root` 等于 scratch workspace**（`realpath` 后比较——`/var` 在 macOS 上是 `/private/var` 的链接）；
  这一条才测得到 STOP 条件 2（根解析不到）；并入 `run()`。若集成里的会话没挂到项目上（`fb_sessions.project_id` 为空），
  记录 SQL 证据并 STOP——那是 464 的 STOP 条件，不要把断言改松。
- `pkg/process` 加 `TestPeerServiceWithNoKnownRootKeepsItsName`：根从 `projectA` 变成空串后再 `tick()`，名字与
  `namedRoot` 不变。

`editors/vscode/README.md` 架构图下加一句：app-server 把本窗口登记为本地 peer（记录 `surface` 为 `vscode`，
列出页面正绑定的会话），同目录的 TUI 能列出它、`peer_send` 能到达它；没打开会话的窗口不列任何代理。

验证：`gofmt -l pkg/appserver` 无输出；聚焦测试（appserver 行）`ok`；`cd editors/vscode && npm run compile && npm test`（宿主单测全过）。

### Step 5: kind 的措辞、整包、集成

1. `frontend/src/lib/peerMark.ts` `peerKindLabel` 加 `case 'vscode conversation': return t('chat.peerKindVSCode')`；
   `frontend/src/locales/index.ts` zh 块 `:1841` 后加 `'chat.peerKindVSCode': 'VS Code 会话',`，en 块 `:4544` 后加
   `'chat.peerKindVSCode': 'VS Code session',`（`en` 的类型强制两块同键）。
   新建 `frontend/src/lib/peerMark.test.ts`：`peerKindLabel('vscode conversation', t)` 在 zh 下是「VS Code 会话」、
   en 下是「VS Code session」；四个旧 kind 各一句。
2. 整包：四包 `ok`；架构门禁 `ok`（`pkg/appserver` 已 import `gateway`/`process`/`turn`，`pkg/gateway` 新增对
  `filepath`/`sort` 的使用不涉及层级）。
3. 集成：`CGO_ENABLED=1 go build -tags fts5 -o ./build/bin/forebrain ./cmd/forebrain`，`cd editors/vscode && npm run test:integration`
   → 真实 VS Code 起一次、套件全过、输出里含 `windowRegistersAsAPeer` 的那一行；跑完后
   `grep -l '"surface":"vscode"' ~/Library/Caches/forebrain/peers/*.json` 无输出（隔离生效，真实目录里没多出记录）。
4. 真机互通（需要一台开着 VS Code 的机器；做不了就写 BLOCKED 并列出下列步骤）：
   - `build/bin/forebrain` 起一个 TUI 在仓库根（隔离 `FOREBRAIN_HOME`），再在 VS Code（`forebrain.binaryPath`
     指向同一二进制，scratch home）里对同一仓库开一个会话并发一轮。
   - TUI：`/peers` 里出现一条 kind 为 `vscode conversation` 的代理，footer 的 `⇄ N` 把它算进去；
     `ls ~/Library/Caches/forebrain/peers/<app-server pid>.json` 的 `forebrain.agents[0].root` 是仓库根。
   - TUI 会话里 `peer_send` 给它（bypass 模式的 VS Code 会话）→ VS Code 的线程里多出一轮，提示词是那条消息；
     把 VS Code 会话切到「先问再放行」的预设再发一次 → VS Code composer 上方出现等用户放行的横幅，
     Release 后才起轮，Deny 后 TUI 收到回执。
   - 反向：VS Code 会话里 `peer_list` 能列出 TUI（不再是 `Peer messaging is not available`），`peer_send` 到达 TUI。
   - 关掉 VS Code 窗口：≤ 6 秒内 TUI 的 `⇄ N` 减一，`<pid>.json` 消失。

## Test plan

- 既有不动即绿：`TestPeerServiceRegistersInFBModeByDefault`、`TestStartPeersGatewayKeepsOnlyInProcessPeer`、
  `TestPeerWorkTreeDirectoryFallbackNeedsNoRegistration`、网关 `/api/peers` 的既有用例（若其 double 的 `List`
  同时被当作 `same_tree` 来源，按 Step 3 的新语义改断言，并在报告里列出改了哪些）。
- 新：Step 1 的 5 条、Step 2 的 1 条、Step 3 的 3 条、Step 4 的 1 条、前端的 1 个文件、集成的 1 条检查。
- 真机：Step 5 第 4 条的五项观察。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；Vet 行命令 exit 0
- [ ] 四包整包 `ok`；`./pkg/architecture/` `ok`；`pnpm vitest run src/lib/peerMark.test.ts` pass
- [ ] `grep -n '"forebrain-tui"' pkg/process/*.go | grep -v _test.go` 无输出（entrypoint 不再写死；`peers_test.go` 里对 TUI 值的断言保留）
- [ ] `grep -n "StartPeers" pkg/appserver/appserver.go` 恰 1 处，且在 `Serve` 内、`serveChannel` 之前
- [ ] `grep -n "extensionTestsEnv" editors/vscode/src/integration/runTests.ts` 恰 1 处
- [ ] `npm run test:integration` 全过且含 `windowRegistersAsAPeer`；跑完后真实 rendezvous 目录里没有新增的 vscode 记录
- [ ] 真机五项观察完成，或报告写明 BLOCKED 与已跑到的步骤
- [ ] `git status --porcelain` 只有 Scope 内的文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `PeerSurface`、`peerAgentRows`、`runEventSubscription` 的定义或调用点与「Current state」不一致（有人并行改了
  peer 管线或 `/api/peers`）。
- `sessionDisplayRoot` 在 app-server 下对已 bind 的会话仍回 `/`（`fb_projects`/`fb_sessions.project_id` 没把 VS Code
  会话挂到项目上）：那会让 `same_tree` 永远为空、记录的根回落到进程目录——记录现象与 SQL 证据并 STOP，不要用
  `LaunchDir` 顶替。
- 集成夹具里 app-server 在真实 rendezvous 目录留下了记录：先修隔离（`extensionTestsEnv`）再继续。
- 某步验证在合理修正后仍失败两次。

## Maintenance notes

- 评审重点：(1) `sessionRootLocked`/`renameLocked` 都在 `svc.mu` 内，`SessionRoot` 闭包会查一次项目库
  （`ProjectForSession`），每秒一拍、每拍一次，别让它进 UI 路径；(2) `boundSessions` 在总线锁下只拷指针、
  锁外读订阅（照 `deliver`），不得同时持有两把锁；
  (3) `CurrentBoundSession` 是「最近绑定的会话」，一个窗口同时开两个会话时只登记屏上的那个——对齐 TUI「屏上会话」，
  不在屏上却在跑的会话不登记（后续若要，扩展 `PeerSurface` 让它列多个会话）；(4) 多根工作区里切换会话会让记录的
  名字跟着项目换（`nameSince` 随之更新），这是刻意的。
- 入站消息的路由、放行、回执都在引擎（`peer_inbound.go`），app-server 只提供了 `Wake`（经既有的 `startDetachedTurn`）
  与 `Publish`；webview 的放行横幅与 REST 早已在位。这部分没有新代码，只有新的调用方——评审时重点看真机第 3、4 项。
- `peerKindVSCode` 的 wire 值进了 `peerKindLabel`；TUI 的 `peer_list` 卡直接印这个英文值。
- 延后：网关注册（46022f7c 反向）；一个窗口多个在跑会话的登记；`same_tree` 之外的 `other` 在 app-server 下
  依赖注册后的 `List()`，未注册的进程（网关）仍为空。

## Implementation Status

- **Verdict**: **APPROVE**（我在 worktree 里亲跑了全部 done criteria，含一次真 VS Code 集成运行）；**一项按计划本身允许写
  BLOCKED**：Step 5 第 4 条的真机互通（人在两个窗口间发消息、放行/拒绝）需要人驱动，执行者与我都没有做。
- **Worktree / branch**: `.worktrees/464-vscode-app-server-peer` / `464-vscode-app-server-peer`，一个提交 `3d3ac240`
  （`feat(vscode): the app-server registers its window as a local peer`，DCO），从 `928b3768`（已含 467）起，未 push。
- **执行者**: `alibaba/deepseek-v4.1-flash-1017`（原定 `qodercn/MiniMax-M4` 被 403 挡死，owner 换的模型）。
- **我亲跑的门**: `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./pkg/{process,gateway,appserver}` exit 0；
  计划里那段聚焦块 `no tests to run` 0 / `--- FAIL` 0 / `--- PASS` **30**；`./pkg/process/` ok 229.7s、`./pkg/gateway/` ok 12.4s、
  `./pkg/appserver/` ok 2.8s、`./pkg/architecture/` ok 2.0s、`./pkg/tui/` ok 231.9s；`pnpm vitest run src/lib/peerMark.test.ts`
  3 passed；`grep '"forebrain-tui"' pkg/process/*.go`（去测试）0 处；`StartPeers` 在 `appserver.go` 恰 1 处（`:143`，`Serve` 内、
  `serveChannel` 之前）；`extensionTestsEnv` 恰 1 处；`npm run test:integration` **exit 0**，日志含
  「… pickReachesTheChatPage, windowRegistersAsAPeer and homeIsTheSetting are live in a real VS Code」；跑完
  `~/Library/Caches/forebrain/peers` 里 `"surface":"vscode"` 记录 0 条（隔离成立）；`git status --porcelain` 空。
- **Scope**: 19 个文件，全部在 Scope 内或被计划点名；两处测试文件的额外改动见下。
- **接受的偏离**: ① 集成检查改由扩展自己的 `/review` 命令生出一个真会话再断言（第一版用 `pickReachesTheChatPage` 的合成
  id，引擎不认那个会话 → 记录 `sessionId` 为空；**断言没放松**，反而补了 `agents[0].id == activeSession` 与
  `realpath(root) == realpath(workspace)`）。② `collision` 名字来源保留（`renameLocked()` 之后回写 `nameSource = "collision"`）。
  ③ `TestHandlePeersDirectoryPagesOtherDirectories` 的 double 改喂 `WorkTreePeers`（计划的 Test plan 明确允许），
  `other`/`other_total` 断言不变。④ `ws_socket_test.go` 抽出 `seedHome`（测试助手，行为不变）。
  ⑤ 本地跑门时把 `pkg/gateway/dist`、`node_modules`、`webview/dist` 从主树拷进 worktree（gitignore 的构建产物），
  与代码无关。
- **未达成 / 未验证**: Step 5 第 4 条的五项真机观察（BLOCKED，需要人）：TUI `/peers` 出现 `vscode conversation` 且 `⇄ N` 计入、
  `peer_send` 到 bypass 会话落成一轮、到「先问再放行」会话出现横幅并 Release/Deny、反向 `peer_list`/`peer_send`、
  关窗 6 秒内 `⇄ N` 减一。Windows 上的这一路（`pkg/process` 链接）仍受 467 记录的既有缺陷限制。
- **后续**: 无新增；466 的 `peer_tree_event` 与本计划的 `CurrentBoundSession` 是同一份事实的两个消费者。
