# Plan 470: 后台会话的跨进程可见可停——peer 记录发布 + 新增停止控制帧

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/peer/frame.go
> pkg/peer/record.go pkg/process/peers.go pkg/process/peer_outbound.go
> pkg/process/peer_inbound.go pkg/process/one_shot.go`
> 成功后，跑 `git diff --stat 065c27fb -- <这六个文件>` 与 `git status --porcelain -- <这六个文件>`。
> 两者都必须为空（468/469 都不碰这六个文件）。此外
> `grep -c 'ActionStopAgent' pkg/peer/frame.go` 必须是 0、
> `grep -c '"background"' pkg/peer/record.go` 必须是 0。任一不符即 STOP
> （行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P0
- **Effort**: L
- **Risk**: HIGH（新增协议帧；`peerProtocol 1` 与 Claude Code 互通面）
- **Depends on**: **plan 468**（`LiveRuns()` / `CancelSessionRun` 是发布与停止的数据源与落点）、
  **plan 469**（后台会话的语义与 TUI 侧可见可停；本计划把同一语义推到跨进程）。
- **Category**: feature（peer / process）
- **Planned at**: commit `065c27fb`（dev），2026-12-09，工作树干净。下文行号均指该提交。

## Why this matters

owner 裁决（2026-12-09）：跨进程停止用**新增 peer 控制帧**；后台会话对齐 Claude Code 的
background session 模型。

本进程内的后台会话由 plan 469 做到可见可停。但 peer 记录今天**只列当前屏幕会话的 agent**——
别的进程既看不到本进程的后台会话，也没有任何手段停掉它。

**缺口一：记录里没有后台会话。** `pkg/process/peers.go:1166-1188`：

```go
func (svc *peerService) statusAndAgentsLocked(root string) (string, []peer.ExtAgent) {
	...
	sid := svc.sessionID()
	if sid == "" {
		return peer.StatusIdle, nil
	}
	...
	return status, append([]peer.ExtAgent{primary}, svc.subagentsFor(ctx, sid, svc.name, root)...)
}
```

`svc.sessionID()`（`:1153-1161`）→ `PeerSurface.CurrentSession`（`pkg/tui/notify.go:1802`）→
`ChatSession.currentSessionID()`（`pkg/tui/chat_session.go:1355-1362`）→ `uiSessionID`。
全仓 `peer.ExtAgent{` 只有三处构造点（`peers.go:1176`、`:1187`、`:1245`），
**全部以「当前 sid」为键**。后台会话在记录里根本不存在。

**缺口二：没有停止原语。** `pkg/peer/frame.go:11-19` 是全部帧类型与动作：

```go
FrameTypeAuth    = "auth"
FrameTypeUser    = "user"
FrameTypeControl = "control"

ActionRename            = "rename"
ActionPeerMessageStatus = "peer_message_status"
ActionNotifyWhenIdle    = "notify_when_idle"
ActionPeerIdleNotice    = "peer_idle_notice"
```

`pkg/process/peer_inbound.go:789-802` `handleControlFrame` 只有四个 case，
其余落 `default: slog.Debug("peer control action ignored")`。
在 `pkg/peer` + `pkg/process` 全量 grep `ActionStop|ActionCancel|ActionInterrupt|"stop"|"cancel"|"interrupt"` **零命中**。

**已经就绪、可以复用的三件事**（不需要新机制）：

1. **入站已经能到达非当前会话。** `peer_inbound.go:406-420` `hostsSession` 认
   `env.Control.Find(sid)`；`deliverPrimary`（`:699-730`）完全按 sessionID 投递、与屏幕无关。
   `handleUserFrame:271-277` 的 raw `session_id` 静默丢弃**只作用于 user 帧**，控制帧不受限。
2. **控制帧的通道已经够用。** `frame.go:224-232` `immediate()`：除 `notify_when_idle` 外所有控制帧
   **到达时立刻处理**，绕过串行队列；控制帧**不走** `admission.Admit`（那只在 `handleUserFrame:283`）。
3. **出站已经能指名投递。** `peer_outbound.go:396` `ToAgent: target.agentID`；
   `candidates()`（`:252-271`）逐个展开 `rec.Forebrain.Agents`，新增行会自动带上。

## Current state

**记录与发布**

- `pkg/peer/record.go:35-67` `Record`；`:71-75` `Extension{V, Surface, Agents []ExtAgent}`；
  `:79-90` `ExtAgent{ID, Name, Kind, Parent, Root, Branch, Status, Task, Mode, Since}`。
  `Forebrain` 的注释（`:55-58`）："the extension block Claude Code ignores. It carries the agents
  this process hosts, which is how forebrain addresses an agent rather than a process."
  ——**Claude Code 忽略这个块**，所以在 `ExtAgent.Kind` 上加新取值对互通面是安全的。
- `pkg/process/peers.go:1123-1148` `buildRecordLocked(root)` → `statusAndAgentsLocked(root)`；
  `SessionID: svc.sessionID()`、`Cwd: root`、`Forebrain: &peer.Extension{V: 1, Surface: svc.surface.Kind, Agents: agents}`。
- `:813-840` `refreshRecordLocked`：root 变了重派生 name；序列化 → `clearUpdatedAt` → 与 `lastSig`
  相同则**不写盘**（`:831-833`）。触发点：心跳 `tick()`（`:629`，`peerTickInterval = time.Second`）、
  `refreshNow` 通道（`:527-535`）、`writeRegistrationLocked`（`:795-808`）。
- `:387-401` `RequestPeerRefresh()`：非阻塞投给 `svc.refreshNow`（cap 1，天然合并突发）。
  `pkg/tui/chat_session.go:1350` `SetViewingSession` 已调用。
- `pkg/process/one_shot.go:52-69` `env.OnSubagentExecution.Starting/Ended`：
  子代理启停已有刷新钩子（TUI `pkg/tui/notify.go:1823-1840`、网关 `pkg/gateway/serve_run.go:270` 各注册）。

**出站**

- `pkg/process/peer_outbound.go:219-281` `candidates()`：跳过自己与 `!peer.Alive(rec)`（`:224`）；
  无 `Forebrain` 块时只在 CC 模式产出一个 `agentID` 为空的候选（`:229-250`）；
  有块时逐个 `rec.Forebrain.Agents` 展开（`:252-271`），`agentID: strings.TrimSpace(agent.ID)`。
- `:284-295` `peerKindOf(surface, agent)`：`agent.Kind == "subagent"` → `peerKindSubagent`；
  否则按 surface 分 gateway / vscode / terminal。**没有后台这一类。**
- `:300-318` `peerAssignRefs`：归一化同名 ≥2 个时用 `peer.Ref(...)` 发 `[ref]`。
- `:489-535` `resolvePeerCandidate`：name/ref 分支要求候选存在，否则
  `No agent named %q. Run peer_list to see who is reachable.`；`uds:` 分支命中后**主动清空 agentID**（`:500`）。
- `:366-407` `Send`：`ToAgent: target.agentID`（`:396`）。

**入站**

- `pkg/process/peers.go:1001-1048` `HandleFrame`：socket 仍是当前模式（`:1010`）、类型必须 user|control（`:1014`）、
  来源门（FB 模式 `gateRecord` `:1053-1065`；CC 模式 `recordByPID` `:1019-1023`）。
- `peer_inbound.go:249-258` `handle` 分 user / control。
- `:263-306` `handleUserFrame`：空内容丢弃 → raw `session_id` 必须等于 `in.svc.sessionID()`（`:271-277`）→
  `envelopeFor` → `admission.Admit`（`:283-292`）→ `route`（`:294`）→ `hold`/`deliverTo`（`:303`）→ 拒绝走 `refuse`。
- `:373-384` `route`：`a.Frame.Forebrain.To` 非空走 `resolveAddressed`，否则落屏幕会话。
- `:389-402` `resolveAddressed`：`to` 切成 `sessionID[/agentKey]`；`hostsSession` 不过 → `"unknown agent"`。
- `:406-420` `hostsSession`；`:425-430` `primaryTarget`（batch 会话拒收）。
- `:627-632` `deliverTo`；`:638-668` `deliverToSubagent`；`:673-681` `deliverToPrimary`；`:699-730` `deliverPrimary`。
- `:756-759` `refuse` → `peer.RefusedStatus`（`frame.go:285-293`：`status=expired` + `status_detail=refused`），
  经 `:764-786` `sendReceipt`（`ReplyTargetAllowed` + `ExpectPID`）。
- `:789-802` `handleControlFrame`：`peer_message_status` → `handleReceipt`；`notify_when_idle` → `handleNotifyWhenIdle`；
  `peer_idle_notice` / `rename` → 忽略；`default` → `slog.Debug`。

**回执通道对控制帧可用（已核实）**：`sendReceipt(ctx, a peerArrival, status peer.PeerMessageStatus)` 只读
`a.Frame.From` / `a.Local` / `a.PeerPID`，**不检查帧类型**，因此控制帧可以直接调它回执。
**但 `pkg/peer/frame.go:285` 的 `RefusedStatus(reason, from, origMsgID)` 是唯一的状态构造器**
——没有「成功」状态的构造器。停止成功需要新增一个（见 Approach C.5）。

**帧编码**

- `pkg/peer/frame.go:125-130` `DecodeFrame`：**任意类型**都会解析 `forebrain` 键。
- `:150-185` `Encode`：**只在 `case FrameTypeUser` 里写 `forebrain` 扩展**（`:167-169`）；
  控制帧靠 `mergeControlPayload`（`:188-215`）+ 透传未建模的 `extra` 键（`:179-183`）。
  → **新增「指名控制帧」必须自己在 control 分支补 `put(body, "forebrain", ...)`。**

**停止落点（已有）**

- 主轮次：`pkg/run/controller.go:410` `Controller.Cancel(runID, cause)`（plan 468 新增 `CancelSessionRun`）。
- 子代理：`pkg/agent/subagent_registry.go:283-295` `Registry.Cancel(q Query)` / `Handle.Cancel()`（`:63`）。
  `pkg/run` **没有** `StopLiveSubagent` 之类的导出函数（只有 `SteerLiveSubagent`，`subagent.go:2876`）。

## Approach

**A. `ExtAgent.Kind` 新增 `"background"`。** `pkg/peer/record.go` 加常量；`ExtAgent` 结构不变。
后台会话的 primary 用 `Kind: "background"`、`ID: <会话 id>`、`Root: <该会话自己的 root>`、
`Status` 取 `LiveRuns()` 的 phase 映射（running→busy / waiting→waiting / 其它→idle），
其 subagents 仍用 `Kind: "subagent"`、`Parent: <会话 id>`。
**`peerKindOf` 新增一支**返回新的 `peerKindBackground`，使 `peer_list` 与 `/peers` 能与当前会话区分。

**B. `statusAndAgentsLocked` 追加后台会话。** 在现有「当前会话的 primary + subagents」之后，
用 plan 468 的 `LiveRuns()` 找出 `Kind == RunKindPrimary && SessionID != svc.sessionID()` 的行，
逐个产出 primary（`Kind: "background"`）与其 subagents（复用 `subagentsFor` 的逻辑，
但 root 用该会话自己的 `sessionRootLocked(sid)`，**不是**屏幕会话的 root）。

> **必须先排除网关面（owner 2026-12-09 裁决：本期不动网关）。**
> `svc.sessionID()` 对 gateway 返回 `svc.gatewayID`（一个 UUID，`peers.go:326`、`:1153-1161`），
> 而网关的 run 是按**会话 id** track 的（`pkg/gateway/server.go:2727`、`run_control.go:1555`），
> 所以 `SessionID != svc.sessionID()` 对**每一个**网关 run 都成立——不排除就会把网关全部 run
> 当后台会话发布。此外 `runController()`（`pkg/gateway/server.go:356-368`）在 `s.Env.Control == nil`
> 时返回**另一个** `run.NewController()`，那些 run 根本不在 `peers.go` 读的 `env.Control` 里。
> **实现：`statusAndAgentsLocked` 开头判 `svc.surface.Kind == "gateway"` 则走今天的路径，不追加。**

`Name` 派生：**用 `peerSlug(filepath.Base(root))`**，不要用 `peer.DeriveName`。
理由（已核实）：`peer.DeriveName`（`pkg/peer/names.go:27-53`）最多调 `taken()` 128 次，
而 `svc.nameTakenLocked`（`peers.go:1105-1118`）**每次都 `peer.ReadRecords(svc.layout.Dir)`**——
`statusAndAgentsLocked` 在**每一拍**（`tick()` `:629`，`peerTickInterval = time.Second` `:36`）都跑，
用它会让每个后台会话每秒最多扫解析目录 128 次。
（另注：`nameTakenLocked` 只排除 `rec.PID == os.Getpid()`，所以它**永远看不到**与 `svc.name` 的冲突——
原稿担心的「重派生」不可能发生，真正的代价是 I/O。）
顺序：当前会话在前，后台会话按 `SessionID` 升序。

Phase 映射**复用既有的 `svc.sessionStatus(sid)`**（`peers.go:1194-1209`，已在 `Control.Find(sid)` 上
实现 running→busy / waiting→waiting / 其它→idle），**不要另写一份映射**。

**C. 新增 `ActionStopAgent` 控制帧。** `pkg/peer/frame.go` 加常量；
`Encode` 的 control 分支补写 `forebrain` 扩展（携带 `to`）；
`pkg/process/peer_inbound.go` 的 `handleControlFrame` 加 case：

1. 读 `a.Frame.Forebrain.To` → `sessionID[/agentKey]`；空则拒（回 `refuse` 风格的回执）。
2. `hostsSession(sid)` 不过 → 回执「unknown agent」。
   **注意 `hostsSession`（`:406-420`）对任何有活 run 的会话都返回 true，包括子代理的 worker session**——
   所以一个指向 `workerSessionID` 的停止帧会过这道门，然后在第 3 步失败。用例要钉住这条。
3. agentKey 为空 → 停主轮次：**先按 `primaryTarget`（`:425-430`）的同一规则拒收 batch 会话**
   （消息路径已这么做，停止路径不能漏），再 `env.Control.Find(sid)` → `Control.Cancel(runID, context.Canceled)`；
   找不到活 run → 回执「not running」。
4. agentKey 非空 → 停子代理：`agent.RegistryFor(<该会话的 state root>).Cancel(agent.Query{TaskID: agentKey})`；
   失败 → 回执「subagent is gone」。
   **state root 必须按会话取**：`agent.RegistryFor` 是按 state root 分桶的
   （TUI 侧用 `s.stateRoot()`，`pkg/tui/chat_slash.go:851`），后台会话可能在别的树里，
   所以要用 `sessionRootLocked(sid)`（`peers.go:763-772`）派生，**不能用屏幕会话的 root**。
5. 成功 → 回执。`sendReceipt` 对控制帧可用（已核实，见 Current state）。
   **不需要新构造器**：`RefusedStatus`（`frame.go:285`）只是唯一**具名**构造器，
   而 drop 回执本来就是结构体字面量（`peer_inbound.go:284-290`），且 `peer.StatusDelivered`
   已存在（`frame.go:33`）。成功回执照同样的字面量写法即可，`orig_msg_id` 填停止帧的 `msg_id`，
   这样发送方的 `handleReceipt`（`:803-`）能按 `OrigMsgID` 认领。
6. **必须发回执**：控制帧是 `immediate()` 处理的，发送方需要知道结果。
   失败路径直接复用 `in.refuse(ctx, a, reason)`（它内部就是 `sendReceipt` + `RefusedStatus`）。

**D. 出站停止。** `pkg/process/peer_outbound.go` 新增 `Stop(ctx, from, to string) error`，
与 `Send` 并列：解析候选（复用 `resolvePeerCandidate`）→ 构造 `ActionStopAgent` 控制帧
（`forebrain.to = target.agentID`）→ `peer.Send`。`peer_list`/`peer_send` 的**工具面**不动
（本计划只加协议与进程层；工具面是否暴露由 owner 后续决定，见 Maintenance）。

**E. 刷新时机。** 后台会话出现/消失要触发 `RequestPeerRefresh`：
子代理启停已有钩子（`one_shot.go:52-69`）；主轮次结束**目前只靠每秒心跳**。
本计划在 `LiveRuns()` 的 phase 变化被记录签名捕获这一既有机制上**不新增定时器**——
心跳 1 秒已覆盖；若 plan 466 的实时化已给主轮次结束提供了钩子，接上；没有则接受 1 秒延迟并写进 Maintenance。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/peer/record.go` | `ExtAgent` 的 kind 常量加 `"background"`（及 `primary`/`subagent` 的显式常量，若尚无） |
| `pkg/peer/frame.go` | `ActionStopAgent` 常量；`Encode` 的 control 分支写 `forebrain` 扩展 |
| `pkg/process/peers.go` | `statusAndAgentsLocked` 追加后台会话；`buildRecordLocked` 不变 |
| `pkg/process/peer_outbound.go` | `peerKindOf` 新增 background 分支；新增 `Stop` |
| `pkg/process/peer_inbound.go` | `handleControlFrame` 新增 `ActionStopAgent` case + 回执 |
| `pkg/process/peers_test.go` / `peer_outbound_test.go` / `peer_inbound_test.go` | 新用例 |
| `pkg/peer/frame_test.go` | `Encode`/`DecodeFrame` 对控制帧 `forebrain` 扩展的往返用例 |

**不改**：`pkg/tui/*`、`pkg/turn/*`、`pkg/run/*`（除消费 468 的 API）、`pkg/peer/server.go`、
`pkg/peer/liveness.go`、`pkg/peer/record.go` 的 `Record` 字段布局。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins        # 必须无输出
CGO_ENABLED=1 go vet -tags fts5 ./...       # 必须无输出
CGO_ENABLED=1 go test -tags fts5 ./pkg/peer ./pkg/process -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1   # 只要求无新增失败
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/peer/... 2>&1 | head
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/peer/... 2>&1 | head
```

> `pkg/architecture` 本就 FAIL（README 记录：只要求无新增失败名）。跑它是为了确认没有违反
> 分层/文件名规则。
>
> **三平台（owner 2026-12-08 常设规则）**：本计划不新增平台分支。`pkg/peer` 已有
> `endpoint_windows.go`/`sys_windows.go`/`watch_windows.go`，`peer.PIDDomain()` 按 `runtime.GOOS` 分支
> （`liveness.go:86-94`）。Windows 运行期由既有 CI 作业 `windows-peer-tests` 证明（plan 467 建立）；
> 本机只交叉编译 `./pkg/peer/...`（`pkg/process` 经 cgo 依赖，交叉编译会失败，不为此改 build tag）。

## Steps

**Step 0 — 基线与负证。** 跑上面四条。再确认：

```bash
grep -c 'ActionStopAgent' pkg/peer/frame.go     # 期望 0
grep -c '"background"' pkg/peer/record.go       # 期望 0
grep -n 'case FrameTypeUser' pkg/peer/frame.go  # 确认 Encode 只在 user 分支写 forebrain
```

**Step 1 — kind 常量 + `Encode` control 分支。** `record.go` 加 `"background"`；
`frame.go` 加 `ActionStopAgent`，并在 control 分支 `put(body, "forebrain", ...)`。
验证：`DecodeFrame` 往返单测——控制帧带 `forebrain.to` 能读回来。

**Step 2 — `statusAndAgentsLocked` 追加后台会话。** 按 Approach B。
验证：单测——进程内两个会话各一个活 run、屏幕会话是 A，记录的 `Agents` 含 A 的 primary +
B 的 `Kind: "background"` primary；B 的 subagents `Parent` 是 B。

**Step 3 — `peerKindOf` + `candidates()` 复核。** 新增 background 分支；确认 `candidates()` 无需改动
即可带上新行。验证：单测——另一个进程 `List` 能看到 background 行且 kind 正确。

**Step 4 — 入站 `ActionStopAgent`。** 按 Approach C，含回执。
验证：单测——（a）停主轮次成功并回执；（b）unknown agent 被拒；（c）停子代理成功；（d）不存在的 run 回「not running」。

**Step 5 — 出站 `Stop`。** 按 Approach D。
验证：单测——两个 `process.Environment` 进程，一个 `Stop` 另一个的后台会话，另一个的 run 真的结束。

**Step 6 — 端到端真机。** 开两个 TUI：A 起一个长任务后 `/new`（A 的旧会话成为后台会话）；
在 B 里 `/peers` 应能看到 A 的后台会话；B 停掉它；回 A 确认它确实停了。
把观察结果贴进报告。

**Step 7 — 全量门禁。** 重跑 Verification 四条。

## Test plan

1. `frame`：`ActionStopAgent` 控制帧的 `Encode`/`DecodeFrame` 往返保留 `forebrain.to`。
2. `peers`：记录含后台会话的 primary（`Kind: "background"`、`Root` 是该会话自己的树）与其 subagents；
   屏幕会话仍是 `Kind: "primary"` 且排在最前。
3. `peer_outbound`：另一个进程能 `List` 到 background 行；`peerKindOf` 返回新 kind；同名时 `peerAssignRefs` 仍发 `[ref]`。
4. `peer_inbound`：停止成功/失败四条路径各有回执；控制帧**不**受 `handleUserFrame` 的
   `session_id` 门限制（这是本计划成立的前提，要有对应用例钉住）；
   **batch 会话被拒**（与 `primaryTarget` 同规则）；
   **指向 worker session 的停止帧过 `hostsSession` 但在主轮次查找处失败**（钉住该门的真实覆盖面）。
5. 端到端：跨进程停止真的让目标 run 结束。
6. 回归：`peer_send` 到当前会话、到 subagent、到别的进程的行为不变。
7. **网关面零变化**：`surface.Kind == "gateway"` 时记录的 `Agents` 与本计划前逐字相同。

## Done criteria

- `gofmt`/`vet` 空；`pkg/peer`、`pkg/process` 全绿；`pkg/architecture` 无新增失败名。
- `grep -c 'ActionStopAgent' pkg/peer/frame.go` 输出 `1`。
- 记录里后台会话的 `Kind` 是 `"background"` 且 `Root` 不是屏幕会话的 root。
- Step 6 的三条真机观察全部贴进报告。
- 只改「Files to change」列出的文件。

## STOP conditions

- Drift check 不通过。
- Step 2 的 `Name` 派生：已定 `peerSlug(filepath.Base(root))`（理由见 Approach B）。
  若实现时发现 `peerSlug` 不可用或产出空串——停下报告，**不要**改用 `peer.DeriveName`（每秒 128 次目录 I/O）。
- Step 2 发现无法按 `svc.surface.Kind` 排除网关（例如该字段在此处不可读）——停下报告。
- Step 4 发现控制帧**没有**回执通道可用——**已核实不成立**（`sendReceipt` 不检查帧类型，
  见 Current state）。但若成功回执需要改 `PeerMessageStatus` 的**字段布局**
  （而非照 drop 回执那样写字面量）——停下报告。
- Step 5 发现 `resolvePeerCandidate` 的 `uds:` 分支清空 `agentID`（`peer_outbound.go:500`）导致
  无法指名停止——停下报告，这需要改既有 `peer_send` 的直址语义。
- 需要改 `pkg/peer/record.go` 的 `Record` 字段布局（而非只在 `ExtAgent.Kind` 加取值）——停下报告。

## Maintenance

- `ExtAgent.Kind` 新增 `"background"` 是**协议扩展**，但落在 Claude Code 忽略的 `forebrain` 块里，
  互通面安全。`peerProtocol` 仍是 1；若将来 Claude Code 开始解析 `forebrain` 块，需要重新评估。
- **工具面未暴露**：`peer_list` / `peer_send` 的工具描述与 schema 本计划不动，
  模型还不能用 `peer_send` 语义去停别的进程的后台会话。是否给模型一个停止工具由 owner 决定。
- 主轮次结束目前只靠每秒心跳刷新记录（`peerTickInterval = time.Second`）。
  子代理启停有 `one_shot.go` 钩子。若 owner 要求主轮次结束也实时，另立计划。
- 停止控制帧是 `immediate()` 处理的（绕过串行队列），因此**不受 `admission` 限流保护**。
  若将来出现滥用，需要给控制帧加独立的限流。
- `pkg/run` 没有导出的 `StopLiveSubagent`；本计划经 `agent.Registry.Cancel` 停子代理。
  若 registry 与 channel 的生命周期出现分叉，这里会漏停——review 时重点看。

## Implementation Status

**VERDICT: APPROVE**（2026-12-09 实施完成；全部 done criteria 由我本人在 worktree 内独立复跑通过）

- **Worktree**：`.worktrees/470-peer-registry-stop-frame`，分支同名，基线 `b89e6c6c` → HEAD `cf566bd6`
  （单提交 `feat(peer): a conversation another process left behind is visible and stoppable`）。
  **未合并、未 push**；dev 仍 `b89e6c6c`（我复核）。
- **执行器**：`minimax-mcode/MiniMax-M3.1-Flash`（`llm-fdf39314-…`），reasoning_effort `max`。
- **改动范围**：9 文件 +832/−23，**全部在计划「Files to change」清单内，零越界**；
  `pkg/tui`/`pkg/turn`/`pkg/run` 的 `git diff --stat` **为空**（计划明令不改）；
  临时 harness `_harness/` 已删除、未进提交（我核实目录不存在）。

### 我本人复跑的验证（不采信执行器报告）

| 判据 | 我的实跑结果 |
|---|---|
| `gofmt -l cmd pkg third_party plugins` | **空** |
| `CGO_ENABLED=1 go vet -tags fts5 ./...` | **exit 0，无输出** |
| `go test -tags fts5 ./pkg/peer ./pkg/process -count=1` | **exit 0**：`ok pkg/peer 4.720s`、`ok pkg/process 233.076s` |
| `grep -c 'ActionStopAgent' pkg/peer/frame.go` | **1** |
| `grep -c '"background"' pkg/peer/record.go` | **1** |
| `Record` 字段布局 | `git diff` 确认**只加常量**、结构体零改动（STOP 条件要求） |
| `pkg/tui`/`pkg/turn`/`pkg/run` | `git diff --stat` **空** |
| 三平台 `go build ./pkg/peer/...` | **windows exit=0、linux exit=0**（本组最强的三平台证据；`pkg/peer` 不依赖 cgo） |
| 工作树 / dev | `git status --porcelain` **空**；dev 仍 `b89e6c6c` |

### 测试审计（读断言，非只看名字）

新增 14 个用例，覆盖计划的 7 条 test plan。关键几条我逐字读了断言：
- **前提用例**（Test plan 4 的核心）`TestPeerStopReachesAConversationOtherThanTheOneOnScreen`：
  帧里 `session_id` 是**屏幕会话** `cli-stop-screen`、而 `forebrain.to` 指向 `cli-stop-other`，
  断言回执 `StatusDelivered` **且**目标 run 的 `Context().Done()` 已关闭。
  若 user 帧的 `session_id` 门生效这帧会被丢弃——本计划的成立前提被真正钉住。
- `TestPeerStopRefusesAWorkerSession` 钉住 `hostsSession` 覆盖面（worker session 过门、主轮次查找处失败）。
- `TestPeerRecordLeavesTheGatewayFaceAlone` 钉住网关面零变化。
- `TestPeerStopEndsTheOtherProcessesBackgroundConversation`（Step 5）用真实 socket＋真实记录＋真实来源门。

### 已记录的偏差（三处，均判定接受；其中两处是计划的**事实错误**被纠正）

1. **子代理 registry 桶**：计划写 `agent.RegistryFor(sessionRootLocked(sid))`。**我核实这是错的**——
   `sessionRootLocked`（`peers.go:763-772`）返回的是会话**工作树**（TUI 下＝`env.LaunchDir`），
   而 registry 按**状态/工作区根**分桶：TUI 侧用的是 `s.stateRoot()`＝`appcfg.ActiveStateRoot(home,cfg)`，
   runner 侧是 `Runner.StateRoot()`＝`workspaceRoot()`（`<home>/workspace`）。
   照抄计划会永远命中空桶、子代理永远停不掉。执行器改用
   `BoundRunnerForSession(ctx,sid).StateRoot()`——仍是「按会话取」，且机械上正确。
2. **主轮次查找用 `LiveRuns()` 而非 `Control.Find`**：`Find` 不分 kind，会把 worker session 的
   子代理 run 当成「会话自己的 run」停掉。改后与计划自己的用例要求一致。
3. **停止帧在 `pkg/process` 构造**而非在 `pkg/peer` 加构造器：Done criteria 要求
   `grep -c 'ActionStopAgent' pkg/peer/frame.go` **恰为 1**，加构造器会出现第二行命中。

### STOP 条件命中但未越界（执行器报备）

**STOP 条件 4（`uds:` 直址）确实命中**：`resolvePeerCandidate` 的 `uds:` 分支清空 `agentID`
（`peer_outbound.go:500`），直址形式无法指名停止。执行器**没有改 `peer_send` 语义**（计划禁止），
而是对该形式明确报错「is not an agent this protocol can stop. Stop it by the name peer_list printed.」
并用 `TestPeerStopRefusesATargetItCannotName` 钉住；名字与 `名字 [ref]` 两种形式均可用。
若 owner 要求直址也能停，需另立计划改 `peer_send` 的直址语义。

### 真机（执行器报告，我未复跑）

执行器开两个真实 TUI（同一 home/peer 目录、假 provider）：A 起长任务后 `/new` → A 的记录多出
`background/busy` 行；B 的 `/peers` 显示该行（`background conversation` / `same tree`）；
发出停止帧后收到 `status=delivered reason=stopped` 回执；A 的 `fb_runs` 该行变 `cancelled`，
A 屏幕出现 `Worked for 2m 36s`，background 行消失。
**注意**：产品面没有任何停止入口（计划 Maintenance 明说工具面未暴露），所以停止帧是执行器用
临时 harness 按协议发出的；B 的 `/peers` 观察来自真实第二个 TUI。这部分我未独立复跑。

### 未做 / 遗留

- **工具面未暴露**：`peer_list`/`peer_send` 的描述与 schema 未动，模型还不能停别的进程的后台会话
  （计划既定；是否给模型停止工具由 owner 决定）。
- 主轮次结束仍只靠 1 秒心跳刷新记录，未加新定时器（计划既定）。
- `pkg/architecture` 失败名与基线相同（仅 `TestWebBuildLoadsNoExternalAsset`，因工作树无
  `pkg/gateway/dist` 产物），**无新增失败名**。
- 停止控制帧是 `immediate()` 处理、不受 `admission` 限流保护（计划 Maintenance 已记）。
