# Plan 487: 会话自己的回合已结束、子代理还在跑时，它们必须仍然可见、可停

> **Executor instructions**: 按步骤执行，每步的 `Verify` 命令跑过、结果与期望一致才进入下一步。命中「STOP 条件」就停下汇报，不要临场发挥。完成后更新 `plans/README.md` 里本计划的状态行——除非派发你的 reviewer 说明由他维护索引。
>
> **Drift check（先跑）**：`git ls-files --error-unmatch pkg/tui/chat_session.go pkg/process/peers.go pkg/process/peer_inbound.go` 成功后，跑 `git diff --stat 10a49b81 -- <上述文件>` 与 `git status --porcelain -- <上述文件>`。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'func (s \*ChatSession) BackgroundConversations(sessionID string) \[\]BackgroundConversation {' pkg/tui/chat_session.go      # 期望 1
> grep -c 'func (s \*ChatSession) cancelConversation(sessionID string, scoped bool) bool {' pkg/tui/chat_session.go                            # 期望 1
> grep -c 'func (s \*ChatSession) CancelSessionRun(sessionID string) bool {' pkg/tui/chat_session.go                                               # 期望 1
> grep -c 'func (svc \*peerService) backgroundSessions(current string) \[\]string {' pkg/process/peers.go                                    # 期望 1
> grep -c 'func (svc \*peerService) sessionStatus(sid string) string {' pkg/process/peers.go                                                     # 期望 1
> grep -c 'func (in \*peerInbox) stopPrimary(ctx context.Context, a peerArrival, sessionID string) {' pkg/process/peer_inbound.go            # 期望 1
> grep -c 'func (in \*peerInbox) primaryRunFor(sessionID string) (string, bool) {' pkg/process/peer_inbound.go                                     # 期望 1
> grep -c 'func (in \*peerInbox) hostsSession(ctx context.Context, sessionID string) bool {' pkg/process/peer_inbound.go                     # 期望 1
> test "$(grep -c 'RunKindSubagent' pkg/tui/chat_session.go)" -eq 0 && echo absent-tui   # 期望打印 absent-tui
> test "$(grep -c 'RunKindSubagent' pkg/process/peers.go)" -eq 0 && echo absent-peers   # 期望打印 absent-peers
> test "$(grep -c 'RunKindSubagent' pkg/process/peer_inbound.go)" -eq 0 && echo absent-inbox   # 期望打印 absent-inbox
> ```
>
> **执行顺序**：本计划与 plan 486 改同一批函数（`cancelConversation`、`stopPrimary`）且共享文件，**必须 486 先落地、再执行 487**。动手前跑这三条 seam 检查，任一不满足就 **STOP**（先把 486 做完）：`test -e pkg/run/abandon.go`（存在）、`grep -c 'parkedPhase(ctl, runID) == run.Waiting' pkg/tui/chat_session.go` = 1、`grep -c 'func (in \*peerInbox) publishStopped' pkg/process/peer_inbound.go` = 1。否则本计划给出的合并后代码会把 486 的修复覆盖掉。
>
> **工作树里已有一批不属于本计划的未提交改动**（以你**开始前**跑出的 `git status --porcelain` 为基线；2026-12-11 实测至少包括：`pkg/tui/notify.go`、`pkg/tui/reducer.go`、`pkg/tui/run.go`、`pkg/tui/run_test.go`、`pkg/tui/setup.go`、`pkg/tui/setup_test.go`——finding #3 的 `AgentRosterRow.fromReducer` 修复跨这几个文件；`pkg/state/schema_migrations.go` 与其测试；`pkg/architecture/cache_test.go` 与 `pkg/architecture/testdata/sqlite_sql_snapshot.json`；另有 Scope 之外的改动与未跟踪文件，例如 `plans/476-487`、`pkg/llm/input_modalities.go`）。它们都**不是**本计划的范围：**不要还原、不要 `git checkout`/`git stash`/`git restore`、不要提交、不要 `git add -A`**。`git status` 看见它们**不是** STOP。**特别重要**：Step 6 会跑整个 `./pkg/tui` 包，其中就带着 `run_test.go`/`setup_test.go` 的 WIP 改动；它们在本机基线是绿的，但不要把它们的失败算到本计划头上，也不要为了让它们变绿去改它们。结束时的判定方式是「与基线对照」而不是「与一份固定文件清单对照」。

## Status

- **Verdict**: DONE（2026-12-12 `execute` ＋ 评审 **APPROVE**；worktree `.worktrees/487-detached-subagents-visible`／同名分支，分支先 ff 到 486 的批准提交 `2e7d95c8`，再落本计划的 `099ba9e1`＋`f82b310b`；**已按 owner 指示 ff-only 落 dev `10a49b81..f82b310b`（含 486 的 3 提交，未 push）**）
- **Priority**: P1（一个会话自己的回合已经结束、它派发的子代理还在跑时，这些工作在 `/peers` 面板里**不显示**、peer 记录里**不显示**；对那个会话发 stop 会被回「未在运行」，`/exit` 也不会警告——用户既看不见也停不掉，只能等它自己跑完或退出进程）
- **Effort**: M（`pkg/tui` 一处列表 + 一处取消回退；`pkg/process` 一处列表 + 一处状态 + 一处停止回退 + 一道停止门；两包测试）
- **Risk**: MED（改了「后台会话」的枚举口径与 stop 帧的受理门；运行中主回合的取消路径与消息路由不动）
- **Depends on**: **plan 486 必须先落地**（同在 `cancelConversation`/`stopPrimary` 里改分支，见上）
- **Category**: bug（tui/process 的可见性与可停性）
- **Planned at**: commit `10a49b81`（dev），2026-12-11，源码零改动。下文行号均指该提交（486 落地后行号会漂，内容锚不变）。

## Why this matters

控制器里有两类 run（`pkg/run/controller.go:89-98`）：

- `RunKindPrimary`：会话自己的回合，`SessionID` 就是会话 id；
- `RunKindSubagent`：子代理的子 run，`SessionID` 是**worker 会话**（子代理自己的队列），`ParentSessionID` 是派发它的**会话 id**（生产写入点 `pkg/run/subagent.go:2171-2173`，父会话从 `tool.ConversationSessionIDFromContext` 读出，绝不是 worker id）。

今天的「后台会话」枚举只看 `RunKindPrimary`：

- TUI：`ChatSession.BackgroundConversations`（`pkg/tui/chat_session.go:1892-1933`）只收 `live.Kind == run.RunKindPrimary`；
- peer 记录：`peerService.backgroundSessions`（`pkg/process/peers.go:1246-1262`）同样只收 primary。

于是**主回合结束但子代理还在跑**的会话从两个列表里消失：

1. `/peers` 面板（`pkg/tui/commands.go:3156-3194` 由 `backgroundConversations` 派生）不再列它，用户看不到还有工作在跑，也没有「停止」入口；
2. peer 记录（`pkg/process/peers.go:1197-1240` 的 `backgroundAgents`）不再列它，别的进程看不到这份占用；
3. 更糟的是 `sessionStatus`（`pkg/process/peers.go:1267-1280`）只用 `Control.Find(sid)`——`Find` 按 `SessionID` 匹配，子 run 的 `SessionID` 是 worker 会话，所以即使列出来也会报 `idle`；
4. 对那个会话发 stop（`peer_inbound.go:816-841` → `stopPrimary` `:848-868`）在 `primaryRunFor` 里找不到 primary，回 `peerStopNotRunning`；而 `handleStopAgent` 的门 `hostsSession`（`:409-423`）也用 `Control.Find(sid)`，连门都过不去时直接回 `unknown agent`；
5. TUI 侧 `cancelConversation`（`pkg/tui/chat_session.go:1679-1733`）在 `runID == ""` 时只处理 plan review 与 user shells，**不会**取消会话的子 run；
6. `/exit` 的警告（`pkg/tui/commands.go:3019-3045`）读同一份后台列表，因此也不会提醒用户退出会杀掉这些子代理。

子代理的生命周期本身就是「可以比派发它的回合活得久」的（后台派发、continuation；plan 195/471 让子 run 与主 run 在同一个控制器表里、带 `ParentSessionID`）。本计划让枚举与停止口径承认这一点：**一个会话的剩余工作，不只有它自己的回合**。

## Current state（逐行核实过）

### 1) TUI 的后台列表只收 primary

`pkg/tui/chat_session.go:1892-1933`：

```go
func (s *ChatSession) BackgroundConversations(sessionID string) []BackgroundConversation {
	if s == nil {
		return nil
	}
	ctl := s.tuiController()
	if ctl == nil {
		return nil
	}
	current := strings.TrimSpace(sessionID)
	conversations := map[string]*BackgroundConversation{}
	var ids []string
	for _, live := range ctl.LiveRuns() {
		if live.Kind != run.RunKindPrimary {
			continue
		}
		sid := strings.TrimSpace(live.SessionID)
		if sid == "" || sid == current {
			continue
		}
		if _, seen := conversations[sid]; seen {
			continue
		}
		conversations[sid] = &BackgroundConversation{
			SessionID: sid,
			Title:     s.backgroundConversationTitle(sid),
			Phase:     backgroundPhaseFor(live.Phase),
			RunID:     live.RunID,
		}
		ids = append(ids, sid)
	}
	...
}
```

`BackgroundConversation`（`:1837-1850`）的 `RunID` 注释是「the conversation's own run」。子代理的行列来源是 `backgroundConversationSubagents`（`:1950-1968`，按会话 id 查 `agent.RegistryFor(s.stateRoot())`），它本身不关心主回合是否还在——只有调用它的列表把会话筛掉了。

### 2) TUI 的取消不会碰子 run

`pkg/tui/chat_session.go:1719-1733`（plan 486 落地后这一段外面多了一层停驻判断，`runID == ""` 的分支不变）：

```go
	s.tuiRunMu.Unlock()
	cancelled := false
	if runID != "" {
		cancelled = ctl.Cancel(runID, context.Canceled)
	}
	if reviewCancel != nil { ... }
	for _, cancel := range shellCancels { ... }
	return cancelled
```

`runID` 来自 `tuiRunIDLocked`（`:1603-1617`）：`ctl.Find(sessionID)`，同样只按 `SessionID` 找——子 run 挂在 worker 会话下，`Find(会话 id)` 找不到，于是 `runID == ""`。`/peers` 面板的停止（`pkg/tui/commands.go:3000-3013`）随后会逐个 `CancelSubagent`（按 registry 条目），但：
- 列表修好之前它根本拿不到这一行；
- 一个已经脱离 registry 的子 run（registry 句柄先结束、run 尚未 `Finish`）只能靠控制器取消，`CancelSessionRun` 返回 `false` 会误报「没停掉」。

### 3) peer 记录的列表与状态都只看会话自己的 run

`pkg/process/peers.go:1246-1280`：

```go
func (svc *peerService) backgroundSessions(current string) []string {
	seen := map[string]bool{}
	var sessions []string
	for _, live := range svc.env.Control.LiveRuns() {
		if live.Kind != run.RunKindPrimary {
			continue
		}
		sid := strings.TrimSpace(live.SessionID)
		if sid == "" || sid == current || seen[sid] {
			continue
		}
		seen[sid] = true
		sessions = append(sessions, sid)
	}
	sort.Strings(sessions)
	return sessions
}

func (svc *peerService) sessionStatus(sid string) string {
	if svc.env.Control == nil {
		return peer.StatusIdle
	}
	if _, phase, ok := svc.env.Control.Find(sid); ok {
		switch phase {
		case run.Running:
			return peer.StatusBusy
		case run.Waiting:
			return peer.StatusWaiting
		}
	}
	return peer.StatusIdle
}
```

`backgroundAgents`（`:1207-1240`）先对 gateway surface 早退，然后对每个 sid 产出「会话自己的 agent + `subagentsFor`」。`subagentsFor`（`:1297-1333`）走 `BoundRunnerForSession` + `run.LiveSubagents`，与主回合是否存活无关——列表修好后它自然能列出子代理。

### 4) peer 的停止门与停止实现都找不到子 run

`pkg/process/peer_inbound.go:409-423`：

```go
func (in *peerInbox) hostsSession(ctx context.Context, sessionID string) bool {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return false
	}
	if sid == strings.TrimSpace(in.svc.sessionID()) {
		return true
	}
	if in.svc.env != nil && in.svc.env.Control != nil {
		if _, _, ok := in.svc.env.Control.Find(sid); ok {
			return true
		}
	}
	return false
}
```

`handleStopAgent`（`:816-841`）在 `:827` 用它做 stop 的受理门；`stopPrimary`（`:848-868`）再过 `primaryRunFor`（`:870-886`，只认 `RunKindPrimary`）。两处都按 `Find(会话 id)` 语义，子 run 的 `SessionID` 是 worker 会话，所以：
- 对「主回合已结束、子代理还在跑」的会话发 stop → 门不过（`hostsSession` false）→ `unknown agent`；若会话在屏幕上（`sessionID()` 命中）则过门、在 `primaryRunFor` 处回 `peerStopNotRunning`；
- 对 worker 会话发 stop 今天**必须继续被拒**（既有用例 `TestPeerStopRefusesAWorkerSession`，`pkg/process/peer_inbound_test.go:1601-1614`）——新逻辑只能认 `ParentSessionID`，绝不能认 worker 会话。

### 5) 既有测试给出了可复用的范式

- TUI：`TestBackgroundConversationsListsTheConversationsLeftBehind`（`pkg/tui/chat_session_test.go:34426-34488`）已经用 `ctl.TrackChild("run-sub", "worker-1", "conv-b", func(){})` 造子 run，并验证列表、相位、子代理（registry 条目）。`sessionEnv`（约 `:30598`）的 `.session()` 不接 RunRT 也能测列表。
- peer：`TestPeerRecordListsBackgroundConversations`（`pkg/process/peers_test.go:267-313`）用 `env.StartPeers` + `waitFor` 读记录；`TestPeerStopEndsTheConversationItNames`（`pkg/process/peer_inbound_test.go:1499-1524`）用 `startPeerTestService` + `stopFrame` + `receipt` 验证 stop 回执与 run 上下文结束。

## 你需要的命令

每个 shell 先导出（macOS 本机实测必需，缺 pdfium 的包会 `Library not loaded`）：

```bash
export PATH=/usr/local/go/bin:$PATH
export CGO_ENABLED=1
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/darwin_arm64"
export CGO_CFLAGS="-I$PWD/third_party/pdfium/darwin_arm64/include"
export CGO_LDFLAGS="-L$PWD/third_party/pdfium/darwin_arm64/lib -lpdfium -Wl,-rpath,$PWD/third_party/pdfium/darwin_arm64/lib"
```

| 目的 | 命令 | 成功时 |
|---|---|---|
| 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| 静态检查 | `go vet -tags fts5 ./pkg/tui ./pkg/process` | exit 0，无输出 |
| 定点测试 | `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/tui ./pkg/process -count=1` | `ok`（`pkg/tui` 约 230s，属正常） |
| 架构守卫 | `go test -tags fts5 ./pkg/architecture -count=1` | **无新增失败名**（见下） |

**架构守卫的读法**：`pkg/architecture` 的基线**以你动手前的一次实测为准**——先跑 `go test -tags fts5 ./pkg/architecture -count=1`，把输出里每个 `--- FAIL: <TestName>` 的名字记成一个集合（**可能是空集**；2026-12-11 本机在工作区既有改动下实跑就是 `ok`，不要把任何两条红当成固定基线）。改完再跑一次，**两个集合必须逐名相同（允许都为空）**。本计划不新增文件、不新增 import（`strings`/`sort`/`run`/`context` 在相关文件里都已 import），因此不应新增失败。**注意**：旧 README 引用的「每包生产文件上限 34」守卫在 `10a49b81` 上已不存在；现存相关规则是 `TestFileNamesHaveAtMostTwoUnderscores` 与 `TestTestFilesCorrespondToProductionFiles`（本计划不改文件名，不受影响）。

## Scope

**In scope**（只改这些）：

- `pkg/tui/chat_session.go`（`BackgroundConversations` 两遍扫描 + `strongestChildPhase`/`backgroundPhaseRank` + `cancelConversation` 的子 run 回退 + `BackgroundConversation.RunID` 注释一句）
- `pkg/tui/chat_session_test.go`（测试）
- `pkg/process/peers.go`（`backgroundSessions` 两遍扫描 + `sessionStatus` 子 run 回退 + `statusForPhase`/`childPhase`）
- `pkg/process/peers_test.go`（测试）
- `pkg/process/peer_inbound.go`（`hostsStopTarget` + `stopPrimary` 子 run 回退 + `stopChildRuns`）
- `pkg/process/peer_inbound_test.go`（测试）
- `plans/README.md`（状态行）

**Out of scope**（看起来相关，不许动）：

- `resolveAddressed`（`pkg/process/peer_inbound.go:392-405`）与 `hostsSession` 本体：**发给**一个主回合已结束的会话的 peer 消息继续保持被拒（没有回合可投递，消息只会无限期躺在队列里）；本计划只放宽 **stop** 的受理门。
- `subagentsFor` / `sessionTask` / `subagentTree` 的语义：子代理行的名字、树、任务不自造第二种口径。
- `pkg/run/controller.go` 的 `Find`/`Cancel`/`TrackChild`：只读、只调用；不新增「按 ParentSessionID 查 run」的控制器 API（两处消费方各自遍历一次 `LiveRuns()` 足够，且 `LiveRuns` 是有序快照）。
- plan 486 的停驻收尾（`run.AbandonParkedRun`、`abandonParkedConversation`、审批槽护栏）：本计划只在其外层加 `else if`。
- `pkg/tui/notify.go` 的未提交 `AgentRosterRow.fromReducer` 改动（别人的 finding #3 修复）。
- gateway surface（`backgroundAgents` 对 gateway 早退，保持）。
- `pkg/state` 的 SQL/迁移（不新增 SQL）。

## Git workflow

- 分支：沿用本仓惯例 `advisor/487-detached-subagents-visible`（或沿用执行分支），**不要自行 push/开 PR**，除非 owner 指示。
- 提交按步骤或按逻辑单元，message 风格对齐近期 `git log`（如 `fix(tui): …`、`fix(peer): …`）。
- 单文件 `git add`，不要 `git add -A`。

## Steps

### Step 1: TUI 的后台列表承认「主回合结束、子代理还在跑」

把 `pkg/tui/chat_session.go` 的 `BackgroundConversations`（`:1892-1933`）改成一遍取快照、两遍扫描。函数体（保留原有 doc 注释，并补一句子代理口径）：

```go
func (s *ChatSession) BackgroundConversations(sessionID string) []BackgroundConversation {
	if s == nil {
		return nil
	}
	ctl := s.tuiController()
	if ctl == nil {
		return nil
	}
	current := strings.TrimSpace(sessionID)
	live := ctl.LiveRuns()
	conversations := map[string]*BackgroundConversation{}
	var ids []string
	// Every conversation whose own turn is live.
	for _, r := range live {
		if r.Kind != run.RunKindPrimary {
			continue
		}
		sid := strings.TrimSpace(r.SessionID)
		if sid == "" || sid == current {
			continue
		}
		if _, seen := conversations[sid]; seen {
			continue
		}
		conversations[sid] = &BackgroundConversation{
			SessionID: sid,
			Title:     s.backgroundConversationTitle(sid),
			Phase:     backgroundPhaseFor(r.Phase),
			RunID:     r.RunID,
		}
		ids = append(ids, sid)
	}
	// A conversation whose own turn ended while the subagents it dispatched
	// still run. A child run is tagged with the conversation it serves
	// (ParentSessionID), never with the worker session it runs in, so the
	// conversation is still work this process is doing: it stays visible and
	// stoppable. RunID is empty - there is no turn of its own left to cancel.
	for _, r := range live {
		if r.Kind != run.RunKindSubagent {
			continue
		}
		sid := strings.TrimSpace(r.ParentSessionID)
		if sid == "" || sid == current {
			continue
		}
		if _, seen := conversations[sid]; seen {
			continue
		}
		conversations[sid] = &BackgroundConversation{
			SessionID: sid,
			Title:     s.backgroundConversationTitle(sid),
			Phase:     strongestChildPhase(live, sid),
			RunID:     "",
		}
		ids = append(ids, sid)
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Strings(ids)
	out := make([]BackgroundConversation, 0, len(ids))
	for _, sid := range ids {
		bg := conversations[sid]
		bg.Subagents = s.backgroundConversationSubagents(sid)
		out = append(out, *bg)
	}
	return out
}
```

在 `backgroundPhaseFor`（`:1869-1878`）之后新增两个 helper：

```go
// backgroundPhaseRank orders what a conversation's children are doing when
// they disagree: running beats waiting, and idle is the floor.
func backgroundPhaseRank(phase string) int {
	switch phase {
	case backgroundPhaseRunning:
		return 2
	case backgroundPhaseWaiting:
		return 1
	}
	return 0
}

// strongestChildPhase is what a conversation's still-running subagents are
// doing, as one phase: the strongest of their child runs.
func strongestChildPhase(live []run.LiveRun, conversationSessionID string) string {
	best := backgroundPhaseIdle
	for _, r := range live {
		if r.Kind != run.RunKindSubagent || strings.TrimSpace(r.ParentSessionID) != conversationSessionID {
			continue
		}
		if phase := backgroundPhaseFor(r.Phase); backgroundPhaseRank(phase) > backgroundPhaseRank(best) {
			best = phase
		}
	}
	return best
}
```

并给 `BackgroundConversation.RunID`（`:1845-1846`）的注释补一句：

```go
	// RunID is the conversation's own run; empty when that turn is over and
	// only the subagents it dispatched still run.
```

**为什么用一次快照**：两遍扫描之间控制器可能变化（子 run 恰好结束），一遍快照保证「primary 已结束 + 子 run 在快照里」这种自相矛盾的行不会出现，输出也稳定。

**Verify**: `gofmt -l pkg/tui/chat_session.go` → 无输出；`go build -tags fts5 ./pkg/tui` → exit 0。

### Step 2: TUI 的「停止会话」也停它剩下的子代理

486 落地后，`cancelConversation` 的取消段在 `if runID != "" { ... }` 处结束。**只做一处插入**：把这个 `if` 块的闭合 `}` 改成 `} else if scoped {`，并在其后接下面的循环。**不要**把 `s.tuiRunMu.Unlock()` 或 486 的整段代码重新粘一遍——那会二次解锁或覆盖 486 的停驻分支。

```go
	} else if scoped {
		// The conversation's own turn is over, but the subagents it dispatched
		// are still running: those child runs are its remaining work, and there
		// is no own run left for the branch above to cancel.
		for _, live := range ctl.LiveRuns() {
			if live.Kind != run.RunKindSubagent || strings.TrimSpace(live.ParentSessionID) != sessionID {
				continue
			}
			if live.Phase == run.Waiting {
				// A child parked on its gate has no executor, exactly like a
				// parked primary: plain Cancel would leave it Finishing forever.
				if run.AbandonParkedRun(context.Background(), ctl, s.runSvc(), live.RunID) {
					cancelled = true
				}
				continue
			}
			if ctl.Cancel(live.RunID, context.Canceled) {
				cancelled = true
			}
		}
	}
```

（`reviewCancel` 与 `shellCancels` 两段原样保留在后面，不并入上面的分支。）

**为什么 `Waiting` 要走 `AbandonParkedRun`**：子 run 的相位可以是 `Waiting`——进程重启后用户恢复一个停在**子代理**审批门上的会话时，`tuiWait`（`pkg/tui/chat_session.go:1645-1652`）停驻的是恢复所针对的那个 run（`chat_turn.go:1142-1146` 的 `runID` 可能是子 run；`Controller.ClaimResume` 会为缺失的条目重建它）。这样的子 run 与 486 的停驻主 run 同病：没有执行器，`Cancel` 把相位推到 `Finishing` 就没人收尾——面板永远 idle、`LiveRuns` 永远列着它、之后也再没人能「停止」它（`Cancel` 对 `Finishing` 返回 `false`）。`AbandonParkedRun`（486 已交付）会 `Cancel` + durable 收尾 + `Finish`。运行态的子 run 仍走普通 `Cancel`，留给它自己的执行器收尾。

**语义边界**：只对 `scoped` 生效；`scoped=false`（没有记录会话的单会话 surface）维持现状——`tuiRunIDLocked` 会给它 `Current()`，不在这里扩大含义。这里取消的是**子 run**；子代理的 registry 句柄由 `/peers` 面板后续的 `CancelSubagent`（`pkg/tui/commands.go:3007-3012`）收尾，两条路径互不依赖、重复调用无副作用（`Controller.Cancel` 幂等）。子 run 的取消**不**在这里写 `turn_cancelled`、也不做会话 transcript 修复：它的对话（worker 会话）与已结束的会话回合都不归这个 surface 的视图；durable 状态由 `AbandonParkedRun` 置为 `cancelled`，这就是它的记录。

**Verify**: `gofmt -l pkg/tui/chat_session.go` → 无输出；`go build -tags fts5 ./pkg/tui` → exit 0。

### Step 3: peer 记录承认脱离的会话，并给出正确状态

把 `pkg/process/peers.go` 的 `backgroundSessions`（`:1246-1262`）改成：

```go
func (svc *peerService) backgroundSessions(current string) []string {
	if svc.env == nil || svc.env.Control == nil {
		return nil
	}
	current = strings.TrimSpace(current)
	live := svc.env.Control.LiveRuns()
	seen := map[string]bool{}
	var sessions []string
	// Every conversation whose own turn is live.
	for _, r := range live {
		if r.Kind != run.RunKindPrimary {
			continue
		}
		sid := strings.TrimSpace(r.SessionID)
		if sid == "" || sid == current || seen[sid] {
			continue
		}
		seen[sid] = true
		sessions = append(sessions, sid)
	}
	// A conversation whose own turn ended while the subagents it dispatched
	// still run: their child runs are tagged with the conversation they serve.
	for _, r := range live {
		if r.Kind != run.RunKindSubagent {
			continue
		}
		sid := strings.TrimSpace(r.ParentSessionID)
		if sid == "" || sid == current || seen[sid] {
			continue
		}
		seen[sid] = true
		sessions = append(sessions, sid)
	}
	sort.Strings(sessions)
	return sessions
}
```

把 `sessionStatus`（`:1264-1280`）改成子 run 感知，并新增两个 helper：

```go
// sessionStatus is one session's status as the record reports it: busy while
// its run is live, waiting while it is parked on an approval, idle otherwise.
// A conversation whose own turn is over can still be busy: its subagents' child
// runs are live under their worker sessions, tagged with the conversation they
// serve.
func (svc *peerService) sessionStatus(sid string) string {
	if svc.env == nil || svc.env.Control == nil {
		return peer.StatusIdle
	}
	if _, phase, ok := svc.env.Control.Find(sid); ok {
		return statusForPhase(phase)
	}
	if phase, ok := svc.childPhase(sid); ok {
		return statusForPhase(phase)
	}
	return peer.StatusIdle
}

func statusForPhase(phase run.Phase) string {
	switch phase {
	case run.Running:
		return peer.StatusBusy
	case run.Waiting:
		return peer.StatusWaiting
	}
	return peer.StatusIdle
}

// childPhase is the strongest phase among the live child runs a conversation
// dispatched: running beats waiting, and a conversation with no child run has
// none.
func (svc *peerService) childPhase(conversationSessionID string) (run.Phase, bool) {
	conv := strings.TrimSpace(conversationSessionID)
	if conv == "" || svc.env == nil || svc.env.Control == nil {
		return run.Finished, false
	}
	phase := run.Finished
	found := false
	for _, r := range svc.env.Control.LiveRuns() {
		if r.Kind != run.RunKindSubagent || strings.TrimSpace(r.ParentSessionID) != conv {
			continue
		}
		if !found || childPhaseRank(r.Phase) > childPhaseRank(phase) {
			phase = r.Phase
		}
		found = true
	}
	return phase, found
}

// childPhaseRank orders a conversation's children by what they are doing.
func childPhaseRank(phase run.Phase) int {
	switch phase {
	case run.Running:
		return 2
	case run.Waiting:
		return 1
	}
	return 0
}
```

**注意**：`backgroundAgents`（`:1207-1240`）不需要改——它按 sid 组装「会话 agent + `subagentsFor`」，列表修好后自然生效；`sessionTask` 对一个没有主回合的会话会返回空串（`LivePrimaryInput` 无线索），这是可接受的口径（记录不为此编造任务），不要顺手改它。

**Verify**: `gofmt -l pkg/process/peers.go` → 无输出；`go build -tags fts5 ./pkg/process` → exit 0。

### Step 4: peer 的 stop 受理门与停止实现

在 `pkg/process/peer_inbound.go` 的 `hostsSession`（`:409-423`）之后新增：

```go
// hostsStopTarget reports whether this process can carry out a stop for the
// name. It is hostsSession plus the conversations whose own turn has ended
// while the subagents they dispatched still run: those have no run of their own
// for Find to answer with, but their child runs are still work this process is
// doing. It is the stop path only - a message to a conversation with no turn to
// deliver to stays refused (resolveAddressed keeps using hostsSession).
func (in *peerInbox) hostsStopTarget(ctx context.Context, sessionID string) bool {
	if in.hostsSession(ctx, sessionID) {
		return true
	}
	sid := strings.TrimSpace(sessionID)
	if sid == "" || in.svc.env == nil || in.svc.env.Control == nil {
		return false
	}
	for _, r := range in.svc.env.Control.LiveRuns() {
		if r.Kind == run.RunKindSubagent && strings.TrimSpace(r.ParentSessionID) == sid {
			return true
		}
	}
	return false
}
```

把 `handleStopAgent`（`:816-841`）里**唯一**那一处 stop 门（`:827`）从 `in.hostsSession(ctx, sessionID)` 换成 `in.hostsStopTarget(ctx, sessionID)`。**不要**改 `resolveAddressed`（`:394`）里的 `hostsSession`。

把 `stopPrimary`（`:848-868`）改成下面的合并形状。**如果 plan 486 已落地**（drift check 要求如此），保留它的 `AbandonParkedRun`/`publishStopped` 分支，只在「没有 primary run」处加子 run 回退：

```go
func (in *peerInbox) stopPrimary(ctx context.Context, a peerArrival, sessionID string) {
	if in.batchSession(ctx, sessionID) {
		in.refuse(ctx, a, peerRefusedBatch)
		return
	}
	if in.svc.env == nil || in.svc.env.Control == nil {
		in.refuse(ctx, a, peerRefusedInboxNotAttached)
		return
	}
	if runID, ok := in.primaryRunFor(sessionID); ok {
		var runs *state.RunStore
		if d := in.svc.env.deps(); d != nil {
			runs = d.RunRT
		}
		if run.AbandonParkedRun(ctx, in.svc.env.Control, runs, runID) {
			in.publishStopped(ctx, sessionID, runID)
			in.answerStop(ctx, a)
			slog.Debug("peer stopped a parked conversation", "session_id", sessionID, "run_id", runID, "from", a.Frame.From)
			return
		}
		if !in.svc.env.Control.Cancel(runID, context.Canceled) {
			in.refuse(ctx, a, peerStopNotRunning)
			return
		}
		in.answerStop(ctx, a)
		slog.Debug("peer stopped a conversation", "session_id", sessionID, "run_id", runID, "from", a.Frame.From)
		return
	}
	// The conversation's own turn is over, but the subagents it dispatched are
	// still running: they are the work left behind, and this is what stops it.
	if in.stopChildRuns(sessionID) {
		in.answerStop(ctx, a)
		slog.Debug("peer stopped a detached conversation's subagents", "session_id", sessionID, "from", a.Frame.From)
		return
	}
	in.refuse(ctx, a, peerStopNotRunning)
}
```

在同文件新增：

```go
// stopChildRuns cancels every live child run tagged with the conversation and
// reports whether any was left to cancel. The runs are keyed off the child's
// ParentSessionID, never its worker SessionID: a stop addressed to a worker
// session must still find nothing.
func (in *peerInbox) stopChildRuns(conversationSessionID string) bool {
	if in.svc.env == nil || in.svc.env.Control == nil {
		return false
	}
	conv := strings.TrimSpace(conversationSessionID)
	if conv == "" {
		return false
	}
	var runs *state.RunStore
	if d := in.svc.env.deps(); d != nil {
		runs = d.RunRT
	}
	cancelled := false
	for _, r := range in.svc.env.Control.LiveRuns() {
		if r.Kind != run.RunKindSubagent || strings.TrimSpace(r.ParentSessionID) != conv {
			continue
		}
		if r.Phase == run.Waiting {
			// A child parked on its gate has no executor: Cancel alone would
			// leave it Finishing forever, exactly the bug 486 fixes for a
			// park-primary. AbandonParkedRun also settles its durable wait.
			if run.AbandonParkedRun(context.Background(), in.svc.env.Control, runs, r.RunID) {
				cancelled = true
			}
			continue
		}
		if in.svc.env.Control.Cancel(r.RunID, context.Canceled) {
			cancelled = true
		}
	}
	return cancelled
}
```

**子 run 不写 `turn_cancelled`**：486 的 `publishStopped` 只为**会话自己的主 run** 写事件（那是这个 surface 关掉的回合）。子 run 的事件属于 worker 会话，且这里的会话回合早已结束、没有可关的 turn；`AbandonParkedRun` 置的 durable `cancelled` 就是它的记录。不要顺手在循环里调 `publishStopped`。

**既有拒绝必须保持**：`TestPeerStopRefusesAWorkerSession`（`:1601-1614`）里子 run 的 `ParentSessionID` 是 `"cli-stop-5"`，对 `"cli-worker-1"` 的 stop 在 `hostsStopTarget` 里凭 `hostsSession`（`Find` 命中 worker 的 `SessionID`）过门，随后 `primaryRunFor` 找不到 primary、`stopChildRuns("cli-worker-1")` 找不到孩子，仍回 `peerStopNotRunning`——语义不变，不许改这个用例。

**Verify**: `gofmt -l pkg/process/peer_inbound.go` → 无输出；`go build -tags fts5 ./pkg/process` → exit 0。

### Step 5: 测试

**`pkg/tui/chat_session_test.go`**（照 `TestBackgroundConversationsListsTheConversationsLeftBehind`（`:34426-34488`）的写法）：

- `TestBackgroundConversationsListsADetachedConversationsSubagents`：
  - `Ensure` `"conv-b"`、`"conv-cur"`；`cs := sessionEnv{Home: home, SessStore: sessions}.session()`。
  - **只** `ctl.TrackChild("run-sub", "worker-1", "conv-b", func(){})`（不给 conv-b 建 primary）。
  - `agent.RegistryFor(cs.stateRoot()).Start(agent.HistoryEntry{SessionID: "conv-b", TaskID: "task-1", RunID: "sub-run-1", Title: "Do the thing"}, func(){})`。
  - `cs.BackgroundConversations("conv-cur")` 恰有一条，`SessionID == "conv-b"`，`Phase == "running"`，`RunID == ""`，`Subagents` 里有 `task-1`/`sub-run-1`。
  - 再补一个子 run 并 `ctl.WaitApproval("run-sub-2")`（`TrackChild("run-sub-2", "worker-2", "conv-b", ...)` 后挂起）：列表仍只有一条，`Phase == "running"`（running 胜过 waiting）。
  - 反向：`BackgroundConversations("conv-b")` 不含 `conv-b`（屏幕上的会话不当后台）。
- `TestCancelSessionRunStopsADetachedConversationsSubagents`：
  - 建 conv-b、conv-cur；`cs.SetViewingSession("conv-cur")`。
  - `cancelled := make(chan struct{})`；`ctl.TrackChild("run-sub", "worker-1", "conv-b", func(){ close(cancelled) })`。
  - `cs.CancelSessionRun("conv-b")` 返回 `true`；`select` 等 `cancelled` 关闭（2s 超时失败）。
  - `ctl.LiveRuns()` 里 `run-sub` 的 `Phase == run.Finishing`（`Controller.Cancel` 只翻相位；`Finish` 是子代理执行收尾的事）。
- `TestCancelSessionRunFinalizesAParkedChildRun`（覆盖本轮审查发现的停驻子 run）：
  - `db := state.OpenStateForTest(...)`；`sessions := state.NewSessionStore(db, "main")`；`Ensure("conv-b")`、`Ensure("conv-cur")`；`runs := &state.RunStore{DB: db}`。
  - `parent, _ := runs.CreateRun(ctx, "conv-b", "work")`；`child, _ := runs.CreateSubagentRun(ctx, parent.ID, "conv-b", "child")`。
  - `cs := sessionEnv{Home: home, SessStore: sessions, RunSvc: runs}.session()`；`cs.SetViewingSession("conv-cur")`。
  - `ctl := cs.tuiController()`；`ctl.TrackChild(child.ID, "worker-1", "conv-b", func(){})`；`ctl.WaitApproval(child.ID)`（把子 run 停驻，模拟恢复时 `tuiWait` 停在子 run 上）。
  - `cs.CancelSessionRun("conv-b")` 返回 `true`；`ctl.Get(child.ID)` 第二个返回值为 `false`；`runs.GetRun(ctx, child.ID).Status == state.RunStatusCancelled`（`AbandonParkedRun` 的 durable 收尾；不加它，子 run 会永久停在 `Finishing`）。

**`pkg/process/peers_test.go`**（照 `TestPeerRecordListsBackgroundConversations`（`:267-313`）的写法）：

- `TestPeerRecordListsAConversationWhoseOwnTurnEnded`：
  - `env := peerTestEnvFor(t, "tui", func() string { return "sess-a" })`；`StartPeers`；`waitFor` 自己的记录。
  - `env.Control.Begin(ctx, "run-a", "sess-a")`（屏幕会话）。
  - `env.Control.TrackChild("run-sub", "worker-9", "sess-b", func(){})`（sess-b 只有子 run）。
  - `waitFor` 记录里 `len(Agents) == 2`；`agents[1].Kind == peer.AgentKindBackground`、`agents[1].ID == "sess-b"`、`agents[1].Status == peer.StatusBusy`。
  - 反向：记录里没有以 `"worker-9"` 为 id 的 agent（子 run 不冒充会话）。

**`pkg/process/peer_inbound_test.go`**（照 `TestPeerStopEndsTheConversationItNames`（`:1499-1524`）+ `TestPeerStopRefusesAWorkerSession`（`:1601-1614`））：

- `TestPeerStopEndsADetachedConversationsSubagents`：
  - `startPeerTestService(t, "tui", "cli-stop-9", view, func(env *peerTestEnv){ env.Control.TrackChild("run-detached", "worker-9", "cli-detached", func(){ close(cancelled) }) })`（`cancelled` 在闭包外声明）。
  - `svc.sendControl(t, stopFrame("cli-detached"))`；回执 `StatusDelivered`；`cancelled` 关闭。
- `TestPeerStopFinalizesADetachedConversationsParkedChild`（覆盖停驻子 run）：
  - `configure` 里：`store := openPeerSessions(t, env)`（`:396`，建库并设 `env.SQL`/`env.deps().SessionStore`）；`runs := &state.RunStore{DB: store.DB()}`；`env.deps().RunRT = runs`；`store.Ensure(ctx, "cli-detached", "cli-detached")`（外键）；`parent, _ := runs.CreateRun(ctx, "cli-detached", "work")`；`child, _ := runs.CreateSubagentRun(ctx, parent.ID, "cli-detached", "child")`；`env.Control.TrackChild(child.ID, "worker-10", "cli-detached", func(){})`；`env.Control.WaitApproval(child.ID)`。**变量名不要叫 `run`**（会遮蔽 `run` 包）。
  - `svc.sendControl(t, stopFrame("cli-detached"))`；回执 `StatusDelivered`；`env.Control.Get(child.ID)` 第二个返回值为 `false`；`runs.GetRun(ctx, child.ID).Status == state.RunStatusCancelled`。这证明 `stopChildRuns` 的 `Waiting` 分支走了 `AbandonParkedRun`，而不是把子 run 留在 `Finishing`。
- 回归保持绿：`TestPeerStopRefusesAWorkerSession`、`TestPeerStopRefusesAConversationThatIsNotRunning`、`TestPeerStopRefusesAnAgentThisProcessDoesNotHost`、`TestPeerStopRefusesABatchConversation`、`TestPeerStopEndsTheConversationItNames`。

**Verify**: `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/process -count=1` → `ok`；`go test -tags fts5 ./pkg/tui -run 'TestBackgroundConversationsListsADetachedConversationsSubagents|TestCancelSessionRunStopsADetachedConversationsSubagents|TestCancelSessionRunFinalizesAParkedChildRun' -count=1 -v` → 全 PASS。

### Step 6: 完整门禁

- `gofmt -l cmd pkg third_party plugins` → 空。
- `go vet -tags fts5 ./pkg/tui ./pkg/process` → 静默。
- `FOREBRAIN_HOME=$(mktemp -d) go test -tags fts5 ./pkg/tui ./pkg/process -count=1` → 两包 `ok`。
- `go test -tags fts5 ./pkg/architecture -count=1` → `--- FAIL:` 名称集合与**你动手前实测的集合**逐名相同（允许两边都为空）。
- `git status --porcelain` → 与动手前的基线逐条对照：新增条目只允许是本计划 Scope 列出的文件，其余必须与基线相同。

## Test plan

- 新增 TUI 三例：脱离会话的列表（含 running 胜过 waiting、屏幕会话不出现在自己的后台列表）；`CancelSessionRun` 取消运行态子 run；`CancelSessionRun` 收尾停驻（`Waiting`）子 run（durable `cancelled`、控制器条目消失）。
- 新增 peer 三例：记录列出主回合已结束的会话且状态 busy；stop 该会话会取消它的运行态子 run 并回 Delivered；stop 会收尾停驻子 run（走 `AbandonParkedRun`）。
- 回归：worker 会话的 stop 继续被拒；无 run 的会话 stop 仍回 `not running`；不存在的 agent 仍回 `unknown agent`；批次会话仍被拒；运行中会话的 stop 路径不变。
- 结构范式：`TestBackgroundConversationsListsTheConversationsLeftBehind`、`TestPeerRecordListsBackgroundConversations`、`TestPeerStopEndsTheConversationItNames`。

## Done criteria

全部成立才算完成：

- [ ] `grep -c 'func (in \*peerInbox) hostsStopTarget(ctx context.Context, sessionID string) bool {' pkg/process/peer_inbound.go` = 1。
- [ ] `grep -c 'in.hostsStopTarget(ctx, sessionID)' pkg/process/peer_inbound.go` = 1（门只剩 stop 路径换了）。
- [ ] `grep -c 'func (in \*peerInbox) stopChildRuns(conversationSessionID string) bool {' pkg/process/peer_inbound.go` = 1。
- [ ] `grep -c 'func strongestChildPhase(live \[\]run.LiveRun, conversationSessionID string) string {' pkg/tui/chat_session.go` = 1。
- [ ] `grep -c 'func (svc \*peerService) childPhase(conversationSessionID string) (run.Phase, bool) {' pkg/process/peers.go` = 1。
- [ ] `grep -c 'run.RunKindSubagent' pkg/tui/chat_session.go` = 3（第二遍扫描 1 + `strongestChildPhase` 1 + `cancelConversation` 回退 1）。
- [ ] `grep -c 'func (s \*ChatSession) cancelConversation(sessionID string, scoped bool) bool {' pkg/tui/chat_session.go` 仍为 1（没复制函数）。
- [ ] `grep -c 'run.AbandonParkedRun(' pkg/tui/chat_session.go` = 1（子 run 回退的停驻分支）；`grep -c 'run.AbandonParkedRun(' pkg/process/peer_inbound.go` = 2（486 的 `stopPrimary` + 本计划的 `stopChildRuns`）。
- [ ] 新增测试全绿，既有 peer 拒绝用例全绿；`gofmt` 空、`go vet` 静默、两包 `ok`、`pkg/architecture` 失败集合与动手前实测集合相同。
- [ ] `git status` 与动手前的基线逐条对照后，新增条目只有 Scope 列出的文件。
- [ ] `plans/README.md` 本计划状态行已更新。

## STOP conditions

- Drift check 的任一内容锚不符，或三条 486 seam 检查（`pkg/run/abandon.go` 存在、`parkedPhase(ctl, runID) == run.Waiting` = 1、`publishStopped` = 1）有一条不满足：说明 486 未落地，先执行 486。
- 发现 `TrackChild` 写进 `LiveRun` 的 `ParentSessionID` 不是会话 id（例如被填成 worker 会话）：本计划的两遍扫描与停止回退都建立在这个语义上，停下汇报，不要改成按 worker 匹配。
- `Controller.LiveRuns()` 不包含 `Kind`/`ParentSessionID`；或某个 live 子 run 的相位是 `Waiting` 而你无法用 `run.AbandonParkedRun` 收尾（例如它拒绝非 primary）：那会把子 run 永久留在 `Finishing`，停下汇报，不要只交付一半。
- 为了让 `TestPeerStopRefusesAWorkerSession` 保持绿而必须改动该用例或 `hostsSession` 对 worker 会话的命中：不许改用例，停下汇报。
- 需要改动 `resolveAddressed` 或让 peer 消息投递到没有回合的会话：那是另一个决定，停在本计划边界内汇报。
- `pkg/tui`/`pkg/process` 整包测试出现与本计划无关的新失败，且两次合理修复后仍红（先确认它是否在基线上已红，再决定）。

## Maintenance notes

- **未来会碰这里的东西**：任何给「后台会话」增加新的工作形态（批处理派发、排队的 follow-up）的改动，都要回答「它算谁的剩余工作」并接到这两处枚举上；`Controller.Find` 的 `SessionID` 语义（子 run 归 worker 会话）是本计划所有回退的根据，改它会同时影响 TUI、peer 与 gateway。
- **reviewer 该盯的**：两遍扫描必须用同一个 `LiveRuns()` 快照；`stopChildRuns`/`cancelConversation` 的子 run 回退必须按 `ParentSessionID` 匹配，绝不允许匹配 worker 的 `SessionID`；`hostsSession` 本体不动（消息路由仍拒绝无回合的会话）；两处子 run 取消里的 `Waiting` 分支必须走 `run.AbandonParkedRun`，不能退化成普通 `Cancel`（那会把停驻子 run 永久留在 `Finishing`）。
- **停驻子 run 的来历**：子 run 在控制器里通常是 `Running`（它的执行器还挂在派发它的调用上），但进程重启后恢复一个停在子代理审批门上的会话时，恢复所针对的 run 可能是子 run，`tuiWait` 会把它停驻成 `Waiting`。本计划的 `Waiting` 分支就是为这种条目准备的；它和 486 的停驻主 run 是同一个 bug 类的两个实例。
- **已知且接受的口径**：一个主回合已结束的会话在记录里 `Task` 为空（`LivePrimaryInput` 没有线索）；发给它的 peer 消息仍被拒（没有回合可投递）。要改这两点属于新决定，不在本期。修复前已经卡在 `Finishing` 的子 run 条目不会因为本计划落地而消失（控制器是内存态），只能随进程重启清掉——不要加扫描清理，那会误删正在正常收尾的条目。
- **明确 deferred**：把「按 `ParentSessionID` 查子 run」下沉成控制器 API（当前两处消费方各自遍历，`LiveRuns` 已是有序快照，够用）；`backgroundConversationSubagents` 依赖 registry 在 `s.stateRoot()` 下有条目——registry 句柄先结束而 run 尚未 `Finish` 的窗口里，面板的「子代理」行会暂时缺失，但停止仍由 `cancelConversation` 的子 run 回退兜住。

## Execution record（2026-12-12）

**Verdict**: APPROVE。执行由独立 executor subagent 在 `.worktrees/487-detached-subagents-visible`（同名分支）完成：分支先 `git merge --ff-only 486-parked-stop-finalizes` 快进到 486 的批准提交 `2e7d95c8`（三条 seam 检查全过），再落本计划的 `099ba9e1`（tui）／`f82b310b`（peer），6 文件 +540/−31，`git status --porcelain` 干净。**未合并、未 push**。

**评审自跑证据**：

- `gofmt -l cmd pkg third_party plugins` → 无输出；`go vet -tags fts5 ./pkg/tui ./pkg/process` → 静默。
- 定点用例 12 个逐个 PASS：TUI `TestBackgroundConversationsListsADetachedConversationsSubagents`／`TestCancelSessionRunStopsADetachedConversationsSubagents`／`TestCancelSessionRunFinalizesAParkedChildRun`；peer `TestPeerRecordListsAConversationWhoseOwnTurnEnded`／`TestPeerStopEndsADetachedConversationsSubagents`／`TestPeerStopFinalizesADetachedConversationsParkedChild` ＋ 既有回归 `TestPeerStopRefusesAWorkerSession`／`…NotRunning`／`…DoesNotHost`／`…Batch`／`TestPeerStopEndsTheConversationItNames`／`TestPeerRecordListsBackgroundConversations`。
- `go test -tags fts5 ./pkg/tui ./pkg/process -count=1` → `pkg/process` ok(238.3s)；`pkg/tui` **FAIL，仅 2 条**（同 486：`TestConnectPanelReportsBusyInputInsteadOfPrinting`、`TestModalTakesTheTerminalWhileTheReaderWaits`，基线即红）。
- `go test -tags fts5 ./pkg/architecture -count=1` → `--- FAIL:` 名集合与基线逐名相同（3 条既有）。
- done criteria 的 grep 全部命中（`hostsStopTarget` 定义 1／调用 1、`stopChildRuns` 1、`strongestChildPhase` 1、`childPhase` 1、`run.RunKindSubagent` 3、`cancelConversation` 仍 1、`run.AbandonParkedRun(`：tui 1／peer 2）。
- 486 的成果未被覆盖：`pkg/run/abandon.go` 在、`parkedPhase(ctl, runID) == run.Waiting` 1、`publishStopped` 1；`resolveAddressed` 与 `hostsSession` 本体未动。
- 三平台一致性：新增代码无 `//go:build`、无平台相关系统调用，Windows/macOS/Linux 语义一致。

**偏差与裁决**：

1. **派发文本里 Step 3 的代码块中段丢失**（派发侧事故，已核销）：评审内联给执行者的计划文本在 `backgroundSessions` 第二遍扫描与 `sessionStatus`／`statusForPhase`／`childPhase` 一段被压掉（计划文件本身完整）。执行者按计划声明的口径与 Step 1 的同构写法补回；评审随后**逐行比对计划文件原文**（`plans/487-…md` 第 396–467 行）确认与计划一致，唯一差别在 `sessionStatus`：计划在 `Find` 命中主 run 时直接 `return statusForPhase(phase)`，实现改为「相位非 Running/Waiting 时继续看子 run」。这让「主回合已 `Finishing`、子代理还在跑」的会话报 busy——正是计划自述语义（「its own turn has ended … is not idle」），故接受。
2. **无其他偏差**：`plans/README.md` 状态行由评审维护（执行者按派发说明跳过）。

**未做（计划明确 deferred，非遗留缺口）**：「按 `ParentSessionID` 查子 run」下沉成控制器 API；registry 句柄先结束而 run 尚未 `Finish` 的窗口里面板「子代理」行暂时缺失（停止仍由 `cancelConversation` 的子 run 回退兜住）。

**合并记录（2026-12-12）**：owner 指示「合并回 dev」→ 本分支 ff-only 落 dev（分支已含 486 的 3 个提交）：`10a49b81..f82b310b`，10 文件 +1096/−23，**未 push**。落 dev 后门禁复跑：`gofmt` 无输出／`go vet -tags fts5 ./pkg/tui ./pkg/process` 静默／`pkg/process` ok(234.8s)、`pkg/run` ok(54.0s)／`pkg/architecture` **ok**／`pkg/tui` 仍只有那 2 条既有红（基线即红）／本计划 6 个新用例与既有 peer 拒绝用例逐个 PASS。worktree 与分支按 owner 保留未清理。