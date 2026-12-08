# Plan 466: 同目录在线代理的实时同步——目录变更即重读，计数变化即落盘，不再轮询

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/process/peers.go
> pkg/process/one_shot.go pkg/process/peer_outbound.go pkg/tui/notify.go pkg/tui/chat_slash.go pkg/tui/chat_session.go
> pkg/gateway/server.go frontend/src/composables/useChatStream.ts frontend/src/lib/forebrainGatewayRuntime.ts`
> 成功后，跑 `git diff --stat 34a1c7c6 -- <这九个文件>` 与 `git status --porcelain -- <这九个文件>`。相对基线的差异必须
> 恰是 plan 467 与 464 已落入的那几处（467：`peers.go` 的 `SelfIdentity()`/`RemoveEndpoint`/`Prepare`；464：
> `peers.go` 的 `PeerSurface.SessionRoot`/`sessionRootLocked`/`buildRecordLocked(root)`/`renameLocked`、
> `peer_outbound.go` 的 `peerKindVSCode` 与 `view()` 的根、`server.go` 的 `CurrentBoundSession`/`PeerSurface`/`peerAgentRows`），
> 此外任一文件有未提交改动，或与下文「Current state」摘录不一致即 STOP（行号漂移不算，内容不一致才算）。

## Status

- **Priority**: P0（owner 2026-12-08：「5–6 秒内数字不同步太久了，是否可以改成实时同步？」→ 选 A 事件驱动）
- **Effort**: M
- **Risk**: MED（新增按平台分文件的目录监听——Windows 也要有真实现（owner 2026-12-08：三平台语义一致、不降级）；
  进程间可见性的时序从「最多 6 秒」变成「变更后约 0.2 秒」）
- **Depends on**: plan 467（Windows 上协议可用；本计划的监听在 Windows 上用 `ReadDirectoryChanges`）与 plan 464
  （`Server.CurrentBoundSession`、`sessionDisplayRoot` 对未知项目回 `/` 的语义——Step 5 的侧信道用到）。
  463（TUI 面板）与 465（VS Code chip）消费本计划的接口，排在本计划之后。执行顺序 467 → 464 → 466 → 463 → 465。
- **Category**: feature（peer / process / tui / gateway / frontend）
- **Planned at**: commit `34a1c7c6`，2026-12-08，工作树干净。下文行号均指该提交。

## Why this matters

footer 的 `⇄ N` 是 5 秒轮询读 rendezvous 目录得来的（plan 199 §3.5：「polled, not told」），而各进程的记录
每秒才重建一次。于是别的进程启动或退出后，本窗口最多 5–6 秒才改数字。owner 要实时。

做法是两件事，各只在「有变化」时做功，没有定时器兜底：

1. **计数变化的那一刻就落盘。** 进程启动与正常退出本来就是立即的（`enterModeLocked` 首次写、`stop()` 删文件）。
   还会改变别人看到的 N 的只有两件事：屏上会话出现/切换（记录从「不列任何代理」变成列一个）、子代理启停。
   这两处在引擎里都已有调用点，各加一句「立刻刷新记录」即可；记录的其余内容（状态词、任务文本）仍走每秒那一拍。
2. **目录一变就重读。** 读方监听 rendezvous 目录：macOS kqueue、Linux inotify（`golang.org/x/sys/unix`）、
   Windows `ReadDirectoryChanges`（`golang.org/x/sys/windows`）——`golang.org/x/sys` 已是直接依赖（`go.mod:45`），
   三个平台同一套对外语义：变更安静 150ms 后回调一次。

owner 问「为什么要那么多兜底，是否过度设计」——是。原稿里的两个兜底（读方保留 1 秒轮询、webview 保留 30 秒
REST 轮询）都删掉：唯一需要定期处理的是**被 kill -9 的进程**（没有退出动作、也没有目录事件），而这件事已有
机制在管——每个存活进程的 `cleanDeadRecordsLocked` 会删掉死记录（删文件本身就是一个目录事件，所有人随之重读）；
本计划只把它的节拍从每 60 拍改成每 5 拍，一个常量，不新增代码。监听自身也会结束（目录被删、内核丢弃它），
那时 `WatchDir` 通知一次并关闭 `ended`，服务在下一拍心跳里重挂——同样不是轮询读方。

## Current state

**写方**

- `pkg/process/peers.go:404-417` `tickLoop`：`select { case <-svc.ctx.Done(): return; case <-ticker.C: svc.tick() }`，
  `peerTickInterval = time.Second`（`:35`）；`:420-452` `tick()` 每拍 `refreshRecordLocked()`，
  `svc.ticks%peerCleanTicks == 0` 时 `cleanDeadRecordsLocked()`（`peerCleanTicks = 60`，`:42`）。
- `:501-543` `enterModeLocked` 首次 `writeRegistrationLocked`；`:712-730` `stop()` 删本 pid 的记录与 key；
  `:686-705` `cleanDeadRecordsLocked` 删死进程的记录。
- 子代理启停的引擎调用点：`pkg/process/one_shot.go:52-69`——`env.OnSubagentExecution.Starting(workerSessionID)`（`:55`）、
  `.Ended(end)`（`:69`），TUI（`pkg/tui/notify.go:1823-1840`）与网关（`pkg/gateway/serve_run.go:270`）各注册自己的钩子。
- TUI 的屏上会话：`pkg/tui/chat_session.go:1336-1342` `SetViewingSession(sessionID)` 写 `s.uiSessionID`；
  `:1346-1353` `currentSessionID()` 即 `PeerSurface.CurrentSession`（`notify.go:1803`）。
- 网关/app-server 的屏上会话：`pkg/gateway/server.go` 的 `runEvtSub.Bind(sid)`（`:1482`、`:1565`）、
  `BindBuffered(sid)`（`:1573`）、`Unbind()`（`:1576`、`:1598`）、`Close()`（`:1394`）。

**读方**

- TUI：`pkg/tui/notify.go:2994-3011`——`peerTreePollInterval = 5 * time.Second`，`watchPeerTreeCount` 每拍
  `queue.Push(PeerTreeCountMsg{Count: src.PeerWorkTreeCount(ctx)})`（走 `chat_slash.go:1244` →
  `WorkTreePeers(ctx, root)` → `peersUnder` → `peer.ReadRecords(dir)`，每次都是真读目录，不缓存）。
- VS Code webview：目前没有同目录计数（465 加）；webview 的 ws 客户端按 `op` 分发服务端消息，
  侧信道先例是 MCP 状态：`server.go:1688-1700` 在 socket 协程里把订阅到的快照写成
  `wsServerMsg{Op: "mcp_status_event", SessionID, Data}`；前端 `parseForebrainMcpStatusMessage`
  （`frontend/src/lib/forebrainGatewayRuntime.ts:517-540`），`useChatStream.ts:6734` 处理。

**平台**

- `pkg/peer` 已按平台分文件（`sys_darwin.go`、`sys_linux.go`、`sys_other.go`）；`golang.org/x/sys` 在
  `go.mod:45` 是直接依赖，`pkg/home/pathguard_unix.go`、`pkg/tui/platform_unix.go` 都在用 `golang.org/x/sys/unix`。
  `golang.org/x/sys/windows`（同模块）已包好 `ReadDirectoryChanges`、`CancelIoEx`、`GetOverlappedResult`、`CreateEvent`、
  `WaitForMultipleObjects`、`FILE_FLAG_BACKUP_SEMANTICS`、`FILE_NOTIFY_CHANGE_*`、`ERROR_IO_PENDING`。
- 仓库里没有任何目录监听代码，也没有 `fsnotify`（`grep -rn "fsnotify\|kqueue\|IN_MOVED_TO" --include=*.go pkg cmd` 为空）。
- `WriteRecord` 是「写临时文件 + rename」（`pkg/peer/record.go:172-200` `writeFileAtomic`），删除是 `os.Remove`：
  两者在目录上都是一次条目变更。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/peer/ ./pkg/process/ ./pkg/tui/ ./pkg/gateway/` | 无输出，exit 0 |
| 聚焦测试 | 见下方代码块（`-run` 的交替不能写在表格里） | 见下方 |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/architecture/` | `ok` |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/peer/ ./pkg/process/ ./pkg/tui/ ./pkg/gateway/` | 四行 `ok`（`pkg/tui` 约 4 分钟） |
| 前端 | `cd frontend && pnpm typecheck && pnpm vitest run src/lib/forebrainGatewayRuntime.test.ts src/composables/useChatStream.test.ts` | 无错误，pass |
| 真机 | `run-forebrain` 技能（两个隔离 `FOREBRAIN_HOME` 的 fake-provider TUI，同一临时项目，peer 目录覆盖一致） | Step 6 的三个时延 |

聚焦测试必须照下面这样跑（`-run` 的交替用裸 `|`；写在表格里的 `\|` 到 shell 里是字面量，`go test` 会报
`[no tests to run]` 并 exit 0——评审实跑确认的假绿）：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -race -v \
  -run 'TestWatchDir|TestPeerServiceRefreshesAtOnce|TestSubscribePeerTree|TestPeerTreeWatch|TestPeerServiceStopsTheWatch|TestPeerServiceModeSwitch|TestPeerServiceCleansOnlyItsOwnDeadRecords|TestPeerTreeCount|TestBoundSocketIsTold|TestStartPeersGateway' \
  ./pkg/peer/ ./pkg/process/ ./pkg/tui/ ./pkg/gateway/ | tee /tmp/466-focus.log
grep -c 'no tests to run' /tmp/466-focus.log   # 必须为 0
grep -c '^--- FAIL' /tmp/466-focus.log         # 必须为 0
grep -c '^--- PASS' /tmp/466-focus.log         # 必须 ≥ 13（本计划新增用例数；报告里写实际数字）
```

## Scope

**In scope**
- 新建 `pkg/peer/watch.go`、`pkg/peer/watch_darwin.go`、`pkg/peer/watch_linux.go`、`pkg/peer/watch_windows.go`、
  `pkg/peer/watch_other.go`（三个发行平台之外的编译兜底）、`pkg/peer/watch_test.go`
- `pkg/process/peers.go`（监听的生命周期、立即刷新的入口、订阅入口、清理节拍）、`pkg/process/one_shot.go`（两句）
- `pkg/tui/notify.go`（`PeerTreeCountMsg` 带名单、`watchPeerTreeCount` 改为变更驱动）、`pkg/tui/chat_slash.go`（名单端口与变更源端口的 Session 实现）、`pkg/tui/chat_session.go`（屏上会话变化即刷新）
- `pkg/gateway/server.go`（bind/unbind 即刷新；bound 期间的 `peer_tree_event` 侧信道）
- `frontend/src/lib/forebrainGatewayRuntime.ts`、`frontend/src/composables/useChatStream.ts`（`peer_tree_event` 的解析与处理；
  `peerTreeLive(on)` 开关：打开时 bind 后读一次、收到事件即重读）
- 测试：`pkg/peer/watch_test.go`、`pkg/process/peers_test.go`、`pkg/tui/notify_test.go` 或 `reducer_test.go`、
  `pkg/gateway/server_test.go`、`frontend/src/lib/forebrainGatewayRuntime.test.ts`、`frontend/src/composables/useChatStream.test.ts`

**Out of scope**
- 任何轮询兜底（读方定时器、webview 的 REST 定时器）：本计划之后不存在同目录名单的轮询。
- 记录里状态词/任务文本的即时性（仍每秒一拍；它们不改变 N）。
- 网关注册（46022f7c）、TUI 面板（463）、VS Code 注册（464）与 chip（465）。

## Git workflow

- 在 `.worktrees/466-peer-tree-realtime` 隔离 worktree 里做（**从 plan 464 的提交建**——464 的改动是本计划的输入；
  或由 operator 先把 467、464 合进 dev 再从 dev HEAD 建）。
- 一个提交：`feat(peer): the same-tree roster follows the rendezvous directory as it changes`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。
- 463 的 worktree 从本计划的提交建。

## Steps

### Step 1: `pkg/peer`：目录监听（kqueue / inotify / ReadDirectoryChanges），变更安静后回调一次

`pkg/peer/watch.go`（平台无关的一半）：

```go
// watchQuiesce is how long a directory must stay quiet after a change before
// its readers are told: a process registering writes its record and its key,
// and one that leaves removes both, and each of those is an event of its own.
const watchQuiesce = 150 * time.Millisecond

// ErrWatchUnsupported is what a platform without a directory watch answers.
// A caller that gets it is simply not told about changes; there is no clock
// behind it to fall back to.
var ErrWatchUnsupported = errors.New("peer: directory watches are not implemented on this platform")

// WatchDir calls onChange once after each burst of changes to dir's entries —
// files added, replaced or removed — once the burst has gone quiet for
// watchQuiesce, and once more when the watch itself ends because the
// directory went away: a directory that is gone holds nobody, and a reader
// that is told nothing would keep a stale answer (plan 466, review). The
// callback runs on the watcher's goroutine and must not block. ended is closed
// when the watcher stopped on its own — a caller that can re-arm watches it,
// because nothing in this package runs on a clock. stop ends the watch and
// waits for the watcher goroutine to leave; it is safe to call more than once
// and after the watcher has ended, and it never reports a change.
func WatchDir(dir string, onChange func()) (stop func(), ended <-chan struct{}, err error) {
	events, closeWatch, err := watchDirEvents(dir)
	if err != nil {
		return nil, nil, err
	}
	done := make(chan struct{})
	ended = make(chan struct{})
	var stopped atomic.Bool
	go func() {
		defer close(done)
		defer close(ended)
		timer := time.NewTimer(0)
		if !timer.Stop() {
			<-timer.C
		}
		pending := false
		for {
			select {
			case _, ok := <-events:
				if !ok {
					if !stopped.Load() {
						onChange() // the watch is over: whoever reads now finds another directory
					}
					return
				}
				pending = true
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(watchQuiesce)
			case <-timer.C:
				if pending {
					pending = false
					onChange()
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			select {
			case <-done:
				return // the watcher already ended and closed its descriptors
			default:
			}
			stopped.Store(true)
			closeWatch()
			<-done
		})
	}, ended, nil
}
```

平台层各暴露 `watchDirEvents(dir string) (<-chan struct{}, closeWatch func(), err error)`——events 在每次
内核报告变更时收到一个非阻塞写入（满则丢，去抖会合并）。停止一律用**唤醒信号**让阻塞的调用自己返回，再由监听协程关闭
所有描述符：在另一个协程里 close 一个正被 `Kevent`/`read` 阻塞的 fd，macOS 上不保证唤醒，Linux 上 `read` 根本不会醒。
**`closeWatch` 自己也必须安全**：平台层用一把互斥锁（或原子标志）保证「监听协程已关描述符」之后 `closeWatch` 什么也不做——
两边只有一方能碰描述符；否则监听结束后再 `stop()`，那个唤醒字节/`SetEvent` 会落到已被复用的 fd 号上（评审实核）。

- `watch_darwin.go`：`fd := unix.Open(dir, unix.O_RDONLY|unix.O_CLOEXEC, 0)`、`kq := unix.Kqueue()`，一次注册两件事：

```go
	changes := []unix.Kevent_t{
		{Ident: uint64(fd), Filter: unix.EVFILT_VNODE, Flags: unix.EV_ADD | unix.EV_CLEAR,
			Fflags: unix.NOTE_WRITE | unix.NOTE_DELETE | unix.NOTE_RENAME},
		{Ident: 1, Filter: unix.EVFILT_USER, Flags: unix.EV_ADD | unix.EV_CLEAR}, // the stop signal
	}
```

  循环 `n, err := unix.Kevent(kq, nil, events, nil)`（阻塞）；事件 `Filter == unix.EVFILT_USER` 即退出循环；
  `Filter == unix.EVFILT_VNODE` 且 `Fflags & unix.NOTE_DELETE != 0`（目录被删）或 `Kevent` 出错 → 关 events
  （监听结束，`ended` 关闭）；其余 VNODE 事件向 events 写一次。`closeWatch` 发一次 `NOTE_TRIGGER`
  （`unix.Kevent(kq, []unix.Kevent_t{{Ident: 1, Filter: unix.EVFILT_USER, Fflags: unix.NOTE_TRIGGER}}, nil, nil)`，不阻塞），
  且只在监听协程尚未关闭描述符时发（同一把锁判定）。监听协程退出时先在锁内置「已关闭」，再关 `kq` 与 `fd`，最后关 events。
- `watch_linux.go`：`infd := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)`、
  `unix.InotifyAddWatch(infd, dir, unix.IN_CREATE|unix.IN_MOVED_TO|unix.IN_DELETE|unix.IN_MODIFY|unix.IN_CLOSE_WRITE|
  unix.IN_DELETE_SELF|unix.IN_MOVE_SELF)`；`r, w := unix.Pipe2(unix.O_CLOEXEC)` 作停止信号。循环
  `unix.Select(maxFD+1, &set, nil, nil, nil)`（set 含 `infd` 与 `r`）：`r` 可读即退出；`infd` 可读即 `unix.Read(infd, buf[4 KiB])`
  （`EAGAIN` 忽略）后向 events 写一次；读到 `IN_DELETE_SELF`/`IN_MOVE_SELF`/`IN_IGNORED` 或 `read` 出错 → 关 events
  （监听结束，`ended` 关闭）。`closeWatch` 向 `w` 写一个字节（管道缓冲，不阻塞），且只在监听协程尚未关 `w` 时写（同一把锁判定）。
  监听协程退出时先在锁内置「已关闭」，再关 `infd`、`r`、`w`，最后关 events。
- `watch_windows.go`：`windows.CreateFile(dir, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|
  windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OVERLAPPED, 0)`；
  `event := windows.CreateEvent(nil, 1, 0, nil)`（手动复位）、`stop := windows.CreateEvent(nil, 1, 0, nil)`；循环里
  `windows.ReadDirectoryChanges(handle, &buf[0], len(buf), false, windows.FILE_NOTIFY_CHANGE_FILE_NAME|
  windows.FILE_NOTIFY_CHANGE_DIR_NAME|windows.FILE_NOTIFY_CHANGE_LAST_WRITE|windows.FILE_NOTIFY_CHANGE_SIZE, &n, &ov, 0)`
  （`ERROR_IO_PENDING` 是正常的等待中）→ `windows.WaitForMultipleObjects([]windows.Handle{event, stop}, false, windows.INFINITE)`：
  `stop` 先到就 `windows.CancelIoEx(handle, &ov)` + `windows.GetOverlappedResult(handle, &ov, &n, true)` 等取消落地后退出
  （**必须等**：内核可能还在写 `ov`，提前返回会让栈上的 `Overlapped` 被复用）；`event` 到就 `GetOverlappedResult` 取回字节数
  并向 events 写一次。`closeWatch` 是 `windows.SetEvent(stop)`（不阻塞），且只在监听协程尚未关句柄时发（同一把锁判定）。
  监听协程退出时先在锁内置「已关闭」，再关 `handle`、`event`、`stop`，最后关 events。
  缓冲区 64 KiB（`ReadDirectoryChanges` 的上限）；溢出（`ERROR_NOTIFY_ENUM_DIR`）按「有变更」处理；
  `GetOverlappedResult` 报 `ERROR_ACCESS_DENIED`/`ERROR_INVALID_PARAMETER`（目录被删）→ 关 events（监听结束，`ended` 关闭）。
- `watch_other.go`（`//go:build !darwin && !linux && !windows`）：回 `ErrWatchUnsupported`——只给三个发行平台之外的编译兜底；
  Windows 不走这里。
- `pkg/peer/doc.go` 的文件清单加一行 `watch*.go`。

用例（`watch_test.go`，三个平台都跑同一套；`watch_other.go` 的平台断言 `ErrWatchUnsupported`）：
- `TestWatchDirReportsABurstOnce`：临时目录起监听；连续 `WriteRecord` 两次、再 `os.Remove` 一次（间隔 10ms）→ 1 秒内
  `onChange` 恰被调 1 次；安静 300ms 后再写一次 → 再被调 1 次。
- `TestWatchDirSeesAnAtomicReplace`：`writeFileAtomic` 的 rename 路径（直接调 `WriteRecord`）触发回调。
- `TestWatchDirStopEndsIt`：目录静止时 `stop()` 1 秒内返回（阻塞的 `Kevent`/`Select` 被唤醒信号叫醒）；之后
  再改目录不再回调；`stop()` 可重复调用；`stop()` 自己**不**触发 `onChange`。
- `TestWatchDirReportsAGoneDirectoryOnce`：`os.RemoveAll(dir)` → 1 秒内 `onChange` 恰被调 1 次且 `ended` 已关闭；
  之后先开 64 个文件不关（让 fd 号被复用），再连调三次 `stop()` → 不 panic、返回、`onChange` 不再被调、那 64 个文件内容不变
  （监听结束后 `stop()` 不得碰已关闭的描述符）。

验证：`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -race -run 'TestWatchDir' ./pkg/peer/` → `ok`。

### Step 2: 监听归服务管、停止永远在锁外；`Environment` 开三个口子

**锁的纪律（评审 BLOCKER）**：`WatchDir` 的 stop 会等监听协程退出，而监听回调可能正等着 `svc.mu`
（任何经 `o.view()` 读名单的调用都要它）。所以：**停止监听一律在 `svc.mu` 之外**——锁内只把句柄取走并置空；
**监听回调只送信号**，不读目录、不碰 `svc.mu`（TUI 入队、网关入队，读名单都在各自的消费协程上）。

1. `pkg/process/peers.go` `peerService` 加 `stopWatch func()`（当前监听的停止句柄）、`watchEnded <-chan struct{}`
   （监听自行结束的信号）与 `refreshNow chan struct{}`（`StartPeers` 里 `make(chan struct{}, 1)`）。

2. 监听随模式起、随模式换、随停止结束：

```go
// watchPeerTreeDir starts watching a rendezvous directory for this process's
// surfaces. A directory that cannot be watched (not created yet, not this
// platform) is not an error: the surfaces simply are not told.
func (svc *peerService) watchPeerTreeDir(dir string) {
	if svc.env == nil || dir == "" {
		return
	}
	stop, ended, err := peer.WatchDir(dir, svc.env.notifyPeerTreeChanged)
	if err != nil {
		if !errors.Is(err, peer.ErrWatchUnsupported) {
			slog.Debug("peer directory watch unavailable", "dir", dir, "err", err)
		}
		return
	}
	svc.stopWatch, svc.watchEnded = stop, ended
}
```

   - `start()`（`:377-402`）：算出 `target` 之后、`enterModeLocked` **之前**调
     `svc.watchPeerTreeDir(peer.NewLayout(target).Dir)`——首次注册失败（`vetSocketDir` 拒绝、socket 起不来）时
     监听也已经在了，读方的回落路径（`workTreePeersFromDirectory`）同样能被告知。
   - `enterModeLocked`：`svc.layout = layout` 之后，仅当 `svc.stopWatch == nil`（重试路径、或目录此前不存在）才调
     `svc.watchPeerTreeDir(layout.Dir)`。
   - `tick()`（`:420-452`）改为显式解锁，模式切换与清理两件事都把耗时部分放到锁外：

```go
func (svc *peerService) tick() {
	switchOn := svc.env.peersConfigSnapshot().enabled()
	target := svc.targetMode(switchOn)
	svc.inbox.tick(svc.ctx)

	svc.mu.Lock()
	if !svc.running {
		svc.mu.Unlock()
		return
	}
	if !svc.modeEntered {
		svc.enterPendingModeLocked(target)
		svc.mu.Unlock()
		return
	}
	svc.ticks++
	if target != svc.ccMode {
		// The watch follows the mode. Its stop waits for the watcher goroutine
		// to leave, so the handle is taken out under the lock and called after
		// it: a listener waiting on svc.mu must never be the one this tick is
		// waiting for (plan 466).
		watch := svc.stopWatch
		svc.stopWatch = nil
		err := svc.switchModeLocked(target)
		svc.mu.Unlock()
		if watch != nil {
			watch()
		}
		if err != nil {
			slog.Warn("peer registration mode switch failed; retrying next tick", "err", err, "target_cc", target)
		}
		return
	}
	switch {
	case svc.watchEnded == nil:
		// No watch: none was ever started, or the last re-arm failed while
		// the directory was still missing. The surfaces are told, never
		// polled, so nothing else would notice — the heartbeat tries again,
		// once a second, until a watch holds (review: a single attempt would
		// leave the footer frozen for good).
		svc.watchPeerTreeDir(svc.layout.Dir)
	default:
		select {
		case <-svc.watchEnded:
			// The watch ended on its own (the directory was removed, or the
			// kernel dropped it): re-arm now, and again on later ticks if the
			// directory is not back yet.
			svc.watchEnded, svc.stopWatch = nil, nil
			svc.watchPeerTreeDir(svc.layout.Dir)
		default:
		}
	}
	svc.refreshRecordLocked()
	if svc.ticks%peerCheckTicks == 0 {
		svc.checkRegistrationLocked()
	}
	dir := svc.layout.Dir
	sweep := svc.ticks%peerCleanTicks == 0
	svc.mu.Unlock()
	if sweep {
		svc.sweepDeadRecords(dir)
	}
}
```

   - `stop()`（`:712-730`）：`defer svc.mu.Unlock()` 改为显式解锁——锁内 `watch := svc.stopWatch; svc.stopWatch = nil`，
     做完 `teardownSocketLocked()`、`removeOwnFiles(dir)` 后解锁，再 `if watch != nil { watch() }`。
     `env.Close()` 走同一个 `stop()`，所以进程退出后监听一定结束。

3. 清理的死记录探测放到锁外（`peer.Alive` 对每条 forebrain 记录拨一次 socket，超时 `aliveDialTimeout = 250ms`，
   `pkg/peer/liveness.go:24`、`:136-138`；节拍从 60 拍变 5 拍后频率是原来的 12 倍，不能在 `svc.mu` 里做）：

```go
// sweepDeadRecords removes the dead forebrain records from dir. Probing runs
// outside svc.mu — it dials every record's socket — and only the removal takes
// the lock.
func (svc *peerService) sweepDeadRecords(dir string) {
	var dead []peer.Record
	for _, rec := range peer.ReadRecords(dir) {
		if rec.Forebrain != nil && !peer.Alive(rec) {
			dead = append(dead, rec)
		}
	}
	if len(dead) == 0 {
		return
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if !svc.running || svc.layout.Dir != dir {
		return // the mode moved while the probe ran
	}
	svc.removeDeadRecordsLocked(dir, dead) // cleanDeadRecordsLocked 的删除半部
}
```

   `cleanDeadRecordsLocked` 拆成「探测」（上面的循环）与 `removeDeadRecordsLocked`（删 `<pid>.json` 与该 pid 的 key，
   末尾 `svc.resetDirCache()`）；Claude Code 自己的记录仍然不动。

4. `tickLoop` 的 `select` 加一臂：

```go
		case <-svc.refreshNow:
			// Something that changes what others see — a conversation appeared,
			// a subagent started or ended — asked for the record to be written
			// now instead of on the next heartbeat.
			svc.mu.Lock()
			if svc.running && svc.modeEntered {
				svc.refreshRecordLocked()
			}
			svc.mu.Unlock()
```

5. `Environment` 加（`reloadMu` 旁另开一把 `peerTreeMu sync.Mutex` 与 `peerTreeListeners []func()`）：

```go
// RequestPeerRefresh writes this process's peer record now, without waiting
// for the heartbeat, coalescing every request that arrives while one is being
// served. For the facts other processes count — a conversation appearing on
// screen, a subagent starting or ending (plan 466). A process without a
// registration, or one whose first attempt is still being retried, has nothing
// to write yet; the heartbeat picks the change up.
func (env *Environment) RequestPeerRefresh() { ... select { case svc.refreshNow <- struct{}{}: default: } }

// SubscribePeerTree calls fn whenever the rendezvous directory changes — a
// process arriving, leaving, or rewriting its record — after the burst has
// gone quiet. fn runs on the watcher's goroutine: it must not block and must
// not take the peer registration's lock (a listener that reads the roster
// would deadlock a mode switch or a stop). cancel removes it. A listener
// registered before the registration exists is kept: the watch starts with
// StartPeers whether or not the first attempt succeeds.
func (env *Environment) SubscribePeerTree(fn func()) (cancel func()) { ... }

// notifyPeerTreeChanged is what the directory watch calls: a copy of the
// listeners under the tree lock, each called outside it.
func (env *Environment) notifyPeerTreeChanged() { ... }
```

   nil `env` 与 nil `fn` 直接返回；`cancel` 幂等。
6. `peers.go:42` `peerCleanTicks = 60` → `5`（注释：a process killed outright leaves its record behind and
   announces nothing; whoever notices first removes it, which is itself a directory event）。

`pkg/process/one_shot.go:51-70`：`SubagentExecutionStarting` 与 `SubagentExecutionEnded` 在 `env == nil` 守卫之后各加一句
`env.RequestPeerRefresh()`（放在「没有装钩子就返回」之前——`Starting` 没钩子时直接 return，而子代理出现这件事与有没有
surface 钩子无关）。

用例（`peers_test.go`）：
- `TestPeerServiceRefreshesAtOnceWhenAsked`：`peerTickInterval = time.Hour`（`startPeerOutbound` 已置）；
  改 `CurrentSession` 闭包回的新会话 id 后 `env.RequestPeerRefresh()` → 1 秒内 `ownRecord(...).SessionID` 是新值
  （不等一拍）。没注册（`env.peers == nil`）时调用不 panic、不阻塞。
- `TestSubscribePeerTreeSeesANeighbourArrive`：`startPeerOutbound(t, "cli-watch", nil)`，
  `env.SubscribePeerTree` 记录调用；向 `env.dirs.fbDir` `WriteRecord` 一条邻居记录并 `WriteKey` → 1 秒内被调；
  `cancel()` 后再写一条 → 不再被调。
- `TestPeerTreeWatchSurvivesAFailedRegistration`：让首次 `enterModeLocked` 失败（`FOREBRAIN_PEER_SOCKET_DIR` 指向一个
  普通文件——`vetSocketDir` 拒绝），`StartPeers` 照常返回；订阅者仍在目录里出现新记录时被调用；`env.Close()` 后不再被调。
- `TestPeerServiceStopsTheWatchOutsideItsLock`：订阅者回调里故意 `svc.mu.Lock()` 睡 50ms 再解锁（模拟一个
  慢的、要锁的监听者——生产代码不允许，但测试用它证明停止不持锁）；并发跑 `stop()` 与「写一条记录」各 20 次
  （`-race`）→ 1 秒内全部返回，无死锁、无 `DATA RACE`。
- `TestPeerTreeWatchEndsWithTheDirectoryAndReArms`：`startPeerOutbound(t, "cli-watch", func(*peerTestEnv) {
  peerTickInterval = 20 * time.Millisecond })` + `t.Cleanup(func() { peerTickInterval = time.Hour })` + 订阅
  （**心跳指 `peerTickInterval`**：`startPeerOutbound` 默认把它设成一小时——`peer_outbound_test.go:58`——而 `svc.interval`
  在 `start()` 时冻结，不给本用例设小就没有一拍心跳）；`os.RemoveAll(env.dirs.fbDir)` → 1 秒内订阅者被调一次
  （目录没了，名单该变空）且 `svc.watchEnded` 已关闭；**再等 300ms**（十几拍重挂都失败，断言此时 `svc.stopWatch == nil`）；
  `os.MkdirAll(env.dirs.fbDir, 0o700)` 后 `WriteRecord` 一条邻居记录 → 2 秒内（心跳重挂 + 去抖）订阅者再被调一次。
- `TestPeerServiceModeSwitchMovesTheWatch`：把 `peers.claude_code` 打开并建好 CC 目录（照
  `TestPeerServiceFollowsTheCCDirectory`，`peers_test.go:352`）→ 切过去之后向 CC 目录写记录能触发订阅者，
  向旧 FB 目录写不再触发。
- 既有 `TestPeerServiceCleansOnlyItsOwnDeadRecords`（`:570`）：夹具记录用 `PID=os.Getppid()`、`ProcStart` 空，
  `peer.Alive` 为真，节拍改 5 不影响它；加一句「第 5 拍即清」的断言（死记录在第 5 拍被删）。

验证：聚焦测试（peer、process 两行）`ok`，`-race` 下 `TestPeerServiceStopsTheWatchOutsideItsLock` 通过。

### Step 3: 计数变化的两个时刻立刻落盘

1. TUI：`pkg/tui/notify.go:1800` 起的那段在 `s.stopPeers = env.StartPeers(...)` 旁记下 `s.peerEnv = env`
   （`ChatSession` 加字段，`chat_session.go:196-199` 旁，注释同 `stopPeers`）；`chat_session.go:1336-1342`
   `SetViewingSession` 写完 `uiSessionID` 并解锁后调 `s.peerEnv.RequestPeerRefresh()`。
2. 网关/app-server：`pkg/gateway/server.go` 的 `runEvtSub.Bind(sid)`/`BindBuffered(sid)`/`Unbind()` 六处
   （`:1482`、`:1565`、`:1573`、`:1576`、`:1598`；`Close` 处 `:1394` 不必）之后各加 `s.Env.RequestPeerRefresh()`
   ——屏上会话变了，记录里的代理随之变。抽一个小助手 `s.bindRunEvents(runEvtSub, sid string, buffered bool)`
   把「绑定 + 请求刷新」收成一处也可以，但不要改既有返回值语义。

验证：`gofmt -l pkg/tui pkg/gateway` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui/ ./pkg/gateway/` 无输出。

### Step 4: TUI 的 footer 改为变更驱动，消息带名单，不再有 5 秒定时器

1. `pkg/tui/chat_slash.go:1234-1253`：端口改为回名单，计数由长度得出（463 的面板与 footer 用同一份名单）。

```go
// peerWorkTreeSource is the optional half of Session that lists the other
// agents working in this conversation's directory tree, for the footer's ⇄
// segment and the panel it opens (plan 199 §3.5, plan 463). Same-tree work is
// what the guard asks about, so the list comes from the same port.
type peerWorkTreeSource interface {
	PeerWorkTreePeers(ctx context.Context) []tool.WorkTreePeer
}

// PeerWorkTreePeers lists the other live agents whose directory overlaps this
// conversation's project root. A machine with no peer port has nobody to
// list, which is empty rather than an error.
func (s *ChatSession) PeerWorkTreePeers(ctx context.Context) []tool.WorkTreePeer {
	deps := s.deps()
	if deps == nil || deps.Peers == nil || s == nil {
		return nil
	}
	root := strings.TrimSpace(s.WorkingDir)
	if root == "" {
		return nil
	}
	return deps.Peers.WorkTreePeers(ctx, root)
}
```

   删除 `PeerWorkTreeCount`（唯一调用点在 `notify.go` 的 `watchPeerTreeCount`，本步一并改）。

2. `pkg/tui/notify.go:2338-2342`：

```go
// PeerTreeCountMsg tells the event loop which other agents are working in
// this conversation's directory tree — the footer's ⇄ count is its length,
// and the panel the count opens is its rows (plan 463). It arrives once at
// start and again whenever the rendezvous directory changes (plan 466).
type PeerTreeCountMsg struct {
	Peers []tool.WorkTreePeer
}
```

   `handlePeerTreeCountNotification`（`:2974-2990`）：`renderer.SetPeerCount(len(msg.Peers))`；
   `state != nil` 时 `state.peerTree = msg.Peers`（`streamState` 加字段，注释：the roster the last change
   delivered — what the footer counts and what its panel lists, so the two cannot disagree）。其余分支不动。

3. `notify.go` 加变更源端口与变更驱动的读：

```go
// peerTreeChangeSource is the optional half of Session that says when the
// set of agents in this conversation's directory tree may have changed: a
// neighbour arrived, left, or rewrote its record. The read still happens off
// the main loop; only its result is applied there.
type peerTreeChangeSource interface {
	SubscribePeerTree(ctx context.Context) (<-chan struct{}, func())
}
```

`chat_slash.go` 加实现：`notify := make(chan struct{}, 1)`，`cancel := s.peerEnv.SubscribePeerTree(func() { select {
case notify <- struct{}{}: default: } })`，回 `notify, cancel`（`s.peerEnv == nil` 时回一个永不触发的通道与空函数）。

```go
// watchPeerTreeCount keeps the footer's ⇄ count and its panel's roster current
// until ctx ends: the roster is read once, then again whenever the rendezvous
// directory changes (plan 199 §3.5's poll, made immediate by plan 466). There
// is no clock here: a process killed outright has its record removed by
// whichever process notices first, and that removal is itself a change.
func watchPeerTreeCount(ctx context.Context, session Session, queue *event.Queue[any]) {
	src, ok := session.(peerWorkTreeSource)
	if !ok || queue == nil {
		return
	}
	push := func() { queue.Push(PeerTreeCountMsg{Peers: src.PeerWorkTreePeers(ctx)}) }
	push()
	changes, ok := session.(peerTreeChangeSource)
	if !ok {
		return
	}
	notify, cancel := changes.SubscribePeerTree(ctx)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			return
		case <-notify:
			push()
		}
	}
}
```

   删除 `peerTreePollInterval`（`grep -n "peerTreePollInterval" pkg/tui` 无输出）。

4. 既有用例 `TestPeerTreeCountNotificationPaintsTheFooter`（`reducer_test.go:6593-6608`）：
   `PeerTreeCountMsg{Count: 3}` → `PeerTreeCountMsg{Peers: make([]tool.WorkTreePeer, 3)}`，加一句断言 `state.peerTree` 长度为 3。

用例：`TestPeerTreeCountFollowsTheDirectory`（`reducer_test.go`，挨着上一条）：一个同时实现 `peerWorkTreeSource`
与 `peerTreeChangeSource` 的假 session（各回 2 行名单、一个可发送的通道），通道里送两次信号 → 队列里收到 3 条
`PeerTreeCountMsg`、每条 `Peers` 长度为 2；ctx 取消后 500ms 内协程退出（用 `atomic` 计数或 `WaitGroup` 等待）。

验证：`grep -n "PeerWorkTreeCount\b" pkg/tui` 无输出；聚焦测试（tui 行）`ok`。

### Step 5: bound 的 socket 收到 `peer_tree_event`；webview 收到即重读

1. `pkg/gateway/server.go` `serveChatSocket`：照 MCP 状态那条侧信道的写法（`:1411-1417` 的 `event.New` 队列 +
   `Start(notifCtx)` + `:1693-1700` 的写协程），加一条同目录名单的：

```go
	// The footer's ⇄ N on a page follows the directory the way the terminal's
	// does. The watcher only signals — it runs on the directory's goroutine and
	// must not read the roster, which takes the registration's lock — and this
	// loop reads the roster for the session this socket is bound to and writes
	// the op when it changed. Like MCP status it is an outbound op, never a
	// session-log event. The queue dies with the connection, so the writer
	// goroutine does not outlive the socket.
	peerTreeQ := event.New[struct{}]()
	peerTreeCh := peerTreeQ.Start(notifCtx)
	var unsubPeerTree func()
	if s.Env != nil && s.Env.Deps.Peers != nil {
		unsubPeerTree = s.Env.SubscribePeerTree(func() { peerTreeQ.Push(struct{}{}) })
	}
	defer func() {
		if unsubPeerTree != nil {
			unsubPeerTree()
		}
	}()
	// The session this socket shows, readable from the writer goroutine: wsSid
	// itself is written by this loop.
	var peerTreeSid atomic.Value
	peerTreeSid.Store("")
	peerTreeLast := ""
	go func() {
		for range peerTreeCh {
			sid, _ := peerTreeSid.Load().(string)
			if sid == "" {
				continue
			}
			peers := []tool.WorkTreePeer(nil)
			if root := s.sessionDisplayRoot(context.Background(), sid); root != string(filepath.Separator) {
				peers = s.Env.Deps.Peers.WorkTreePeers(context.Background(), root)
			}
			fingerprint := peerTreeFingerprint(peers) // name + status + task per row
			if fingerprint == "" || fingerprint == peerTreeLast {
				continue // nobody in the tree, or nothing a page would draw differently
			}
			peerTreeLast = fingerprint
			writeMsg(wsServerMsg{Op: "peer_tree_event", SessionID: sid})
		}
	}()
```

   `wsSid` 被赋值的每一处（`:1641`、`:1930`）旁边加 `peerTreeSid.Store(wsSid)`。`peerTreeFingerprint` 是本文件的一个小函数。
   `writeMsg` 是 socket 自己的写函数（带 `writeMu`），从写协程调用与 MCP 状态的用法相同。
   `s.Env.Deps.Peers == nil`（网关）时不订阅，行为不变。

2. 前端：`forebrainGatewayRuntime.ts` 加 `parseForebrainPeerTreeMessage(raw): { sessionId: string } | null`
   （`op === 'peer_tree_event'`，读 `session_id`/`sessionId`，照 `parseForebrainMcpStatusMessage` 的写法）；
   `useChatStream.ts`：
   - 加 `peerTreeLive = false` 与导出的 `setPeerTreeLive(on: boolean)`（webview 打开；web 不开，请求不变）。
   - **首读挂在 `session_bound` 的处理里**（`:6422` `if (op === 'session_bound')`）：每次 bind（含观察 socket
     重连后的重新 bind）后，`peerTreeLive` 为真且 `sid` 非空就 `void refreshPeerDirectory()`——事件只在名单
     变了才发，重连的页面不读一次就会一直拿旧名单。
   - `:6734` 一带的 `mcp_status_event` 处理旁：解析到 `peer_tree_event` 且 `peerTreeLive` 且 `sessionId` 与
     `sessionId.value` 相同 → `void refreshPeerDirectory()`。
3. 用例：`forebrainGatewayRuntime.test.ts`——`peer_tree_event` 解析出 `sessionId`，别的 op 回 `null`；
   `useChatStream.test.ts`——`setPeerTreeLive(true)` 后每次 `session_bound` 读一次、收到 `peer_tree_event` 再读一次、
   没打开时两者都不读、`sessionId` 不匹配的事件不读；
   网关侧 `TestBoundSocketIsToldWhenTheTreeChanges`（照既有的 ws 用例起 `httptest` 服务端与真实 ws 客户端）：
   bind 后向 peers 目录写一条记录 → 1 秒内收到 `op == "peer_tree_event"`；名单没变的记录改写不产生第二条；
   **socket 关闭后协程数回落**（`runtime.NumGoroutine()` 在关闭前后各取一次，差值 ≤ 2，给 1 秒）。
   再加 `TestBoundSocketIsNotToldAboutAnotherSessionsTree`：两条 socket 绑不同会话，只有绑定到该树的那条收到。

验证：`cd frontend && pnpm typecheck && pnpm vitest run src/lib/forebrainGatewayRuntime.test.ts src/composables/useChatStream.test.ts`；
聚焦测试（gateway 行）`ok`。

### Step 6: 整包、架构门禁、真机时延

1. 四包整包 `ok`；`./pkg/architecture/` `ok`（`pkg/peer` 仍不 import 任何 `pkg/...`：`watch*.go` 只用标准库与 `golang.org/x/sys/unix`）。
2. 真机（`run-forebrain`；A、B 两个隔离 home 的 TUI，同一临时项目，peer 目录覆盖一致）：用 harness 每 100ms 抓一次 A 的屏幕，
   记录 `⇄ 1` 首次出现的时刻，与 B 的记录文件的 mtime 相减：
   - B 启动：差值 < 0.5 秒（目标约 0.2 秒）。
   - B 正常退出（Ctrl+C）：A 的 `⇄ 1` 消失，差值 < 0.5 秒。
   - B 被 `kill -9`：A 的 `⇄ 1` 在 5 秒内消失（某个存活进程的清理删掉了死记录）。
   - B 发起一轮（busy）再结束：A 的面板/数字不变（状态词不改变 N），记录文件的 mtime 在 1 秒内更新。

## Test plan

- 新：Step 1 的 4 条、Step 2 的 6 条、Step 4 的 1 条、Step 5 的前端 2 个文件与网关 2 条（合计 13）。
- 改动（不是「不动即绿」）：`TestPeerTreeCountNotificationPaintsTheFooter`（夹具改成名单，见 Step 4.4）、
  `TestPeerServiceCleansOnlyItsOwnDeadRecords`（补「第 5 拍即清」断言）。
- 既有不动即绿：`TestPeerServiceRegistersInFBModeByDefault`、`TestStartPeersGatewayKeepsOnlyInProcessPeer`、
  `TestPeerWorkTreeDirectoryFallbackNeedsNoRegistration`、`TestPlanDrawerProgressTokenIsTheEntry`。
- 竞态：`-race` 跑全部新用例（监听协程与回调）。
- 真机：Step 6 的四个时延。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；Vet 行命令 exit 0
- [ ] 四包整包 `ok`；`./pkg/architecture/` `ok`；前端两条命令通过
- [ ] `grep -n "peerTreePollInterval\|time.NewTicker(peerTree" pkg/tui/*.go` 无输出
- [ ] `grep -n "peerCleanTicks *=" pkg/process/peers.go` 为 `5`
- [ ] `grep -rn "setInterval" frontend/src/composables/useChatStream.ts | grep -i peer` 无输出（没有同目录名单的定时器）
- [ ] `go list -deps ./pkg/peer | grep "forebrain-harness/pkg/" | grep -vc "/pkg/peer$"` 为 0（`pkg/peer` 仍自包含；`-deps` 会把包自身也列出）
- [ ] 三平台都编译：`GOOS=darwin go build ./pkg/peer/`、`GOOS=linux go build ./pkg/peer/`、`GOOS=windows go build ./pkg/peer/` 均 exit 0；
  `GOOS=windows go vet ./pkg/peer/` 无输出（`pkg/peer` 是纯 Go，可以在本机交叉验证；`pkg/process` 的 Windows 构建由 CI 的必过作业证明）
- [ ] `grep -n "ErrWatchUnsupported" pkg/peer/watch_windows.go` 无输出（Windows 不是降级路径）
- [ ] 真机四个时延完成，或报告写明 BLOCKED
- [ ] `git status --porcelain` 只有 Scope 内的文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `golang.org/x/sys` 在任一平台缺少上列符号（不应发生：`go.mod:45` 已是直接依赖）：记录并 STOP，不要引入 `fsnotify`。
- `GOOS=windows go build ./pkg/peer/` 失败：STOP（Windows 的监听必须能编译）。
- `runEvtSub` 的绑定/解绑调用点与「Current state」列的六处不一致（有人并行改了 `serveChatSocket`）。
- `pkg/peer` 需要为监听 import 任何 `pkg/...` 包：STOP（该包的自包含是架构测试钉住的）。
- 真机里 B 正常退出后 A 的数字不消失：先查 `stop()` 是否删了记录、监听是否随 `enterModeLocked` 起在正确的目录上；
  不是本计划的缺陷就记录并 STOP。
- 某步验证在合理修正后仍失败两次。

## Maintenance notes

- 评审重点：(1) **停止监听永远在 `svc.mu` 之外**，回调只送信号（TUI 入队、网关入队）；(2) `RequestPeerRefresh` 的非阻塞入队
  即合并，没有定时器；(3) 监听在 `start()` 里就起（首次注册失败也在）、随模式切换换、随 `stop()` 结束；(4) 死记录探测在锁外
  （每条记录一次 250ms 拨号，5 拍一次）；(5) 写协程随 socket 的 `notifCtx` 结束；(6) `watch_test.go` 在 CI 的 Linux 与开发机
  macOS 上都跑；(7) 监听结束（目录被删）时通知一次、`ended` 关闭、心跳重挂；`stop()` 不触发通知。
- 时延构成：触发 → 记录落盘（下一拍 select，毫秒级）→ 目录事件 → 安静 150ms → 重读。约 0.2 秒。
- 每次重读（`WorkTreePeers` → `candidates` → `peer.Alive`）会对每条记录的 socket 拨一次（250ms 上限）；变更很少，所以总量很低，
  但一个卡住不接的 socket 会让每次重读多等 250ms——这是既有的活性判定，不是本计划引入的。
- 延后：状态词/任务文本的即时性（仍每秒）；被 kill -9 的进程靠清理节拍（5 秒）——若要更快，把 `peerCleanTicks`
  再调小即可，不需要轮询读方。
- 运行中 rendezvous 目录被删：既有行为是本进程不再写记录、直到重启（`checkRegistrationLocked` 在目录缺失时直接返回，
  不重建目录）。本计划只保证读方被通知一次、目录回来后监听由心跳重挂；不改变「不重建目录」这一既有行为。
- `watchPeerTreeDir` 失败只打 `slog.Debug`（目录缺失期间每秒一次），不打 warn。
- 463 把 `PeerTreeCountMsg` 改成带名单、465 让 webview 的 chip 消费 `setPeerTreeLive(true)` 与 `peer_tree_event`。

## Implementation Status

- **Verdict**: **APPROVE**（实现完整、范围干净、全部 done criteria 在我自己的运行里通过，含真机四个时延）。
- **Worktree / branch**: `.worktrees/466-peer-tree-realtime` / `466-peer-tree-realtime`，一个提交 `c2be92d2`
  （`feat(peer): the same-tree roster follows the rendezvous directory as it changes`，DCO），从 `8cd7cf51`（已含 467、464）起，未 push。
- **执行者**: `alibaba/deepseek-v4.1-flash-1017`（原定 `qodercn/MiniMax-M4` 被 403 挡死，owner 换的模型）。
- **我亲跑的门**: `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./pkg/{peer,process,tui,gateway}` exit 0；
  计划那段聚焦块（`-race`）`no tests to run` 0 / `--- FAIL` 0 / `DATA RACE` 0 / `--- PASS` **16**；整包 `./pkg/peer/` ok 2.0s、
  `./pkg/process/` ok 238.3s、`./pkg/gateway/` ok 15.0s、`./pkg/tui/` ok 231.8s、`./pkg/architecture/` ok 2.3s；
  `pnpm typecheck` 无错误、`pnpm vitest run src/lib/forebrainGatewayRuntime.test.ts src/composables/useChatStream.test.ts`
  2 文件 244 tests passed；`peerTreePollInterval|time.NewTicker(peerTree` 0 处；`peerCleanTicks = 5`；
  `setInterval` + peer 0 处；`go list -deps ./pkg/peer` 里外部 pkg/... 依赖 0；三平台 `go build ./pkg/peer/` 全过、
  `GOOS=windows go vet ./pkg/peer/` 干净；`ErrWatchUnsupported` 不在 `watch_windows.go`；`git status --porcelain` 空。
- **真机（执行者跑，我未复跑）**: 两个隔离 home 的 TUI 共用一个 rendezvous 目录，A 每 20–30ms 抓屏：B 启动后 **175ms** 出现 `⇄ 1`；
  B Ctrl+C 后 **135ms** 消失；B 被 `kill -9` 后 **4.75s** 消失（5 拍清理在 4.605s 删记录，footer 147ms 后跟上）；
  B 跑一轮 busy→idle 时 A 的 `⇄ 1` 全程不变、记录仍按 1 秒那一拍改写。这四个数字与「约 0.2 秒 / kill -9 靠 5 拍」的设计一致。
- **接受的偏离（每条都有用例或事实作依据）**: ① `!modeEntered` 分支也重挂监听（否则首次注册一直失败的进程永远听不到）；
  ② 从心跳成功挂上监听后在解锁后通知一次（否则「重挂前到达的变更」永不送达，`TestPeerTreeWatchEndsWithTheDirectoryAndReArms`
  会半随机失败）；③ `watchPeerTreeCount` 先订阅后首读（关掉 read→subscribe 之间的空窗）；④ `peerTreeSid` 存在「绑定被决定」的两处
  （`bindRunEvents`、`writeSessionEventSnapshot`）而不是每个 `wsSid` 赋值处——`wsSid` 只在有 Notifier 时才动，没有它的 socket 就永远不会报；
  ⑤ `pkg/tui/run.go` 改动（`streamState.peerTree` 字段 + 一处过期注释），计划文件清单漏了它；⑥ 本地跑前端时把 `node_modules`
  与 `@repo/*` 指向主树（gitignore 的东西，仓库零改动）。
- **未达成 / 未验证**: 无代码项。执行者报告里提到一个**既有** flake（`TestConnectPanelRejectionKeepsTheFieldAndHidesTheError`
  在整包 `pkg/tui` 里偶尔失败、单独跑与复跑都过），与本次改动无关，我没有复现也没有修；我的两次整包运行都绿。
- **后续**: 463 消费 `PeerTreeCountMsg{Peers}` 与 `state.peerTree`、465 消费 `setPeerTreeLive` 与 `peer_tree_event`。
