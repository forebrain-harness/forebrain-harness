# Plan 467: 跨进程 peer 协议移植到 Windows——命名管道，三平台同一套语义

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/peer/server.go
> pkg/peer/client.go pkg/peer/paths.go pkg/peer/liveness.go pkg/peer/address.go pkg/peer/key.go
> pkg/peer/record.go pkg/process/peers.go pkg/process/peer_inbound.go pkg/process/peer_worktree.go
> .github/workflows/ci.yml` 成功后，跑 `git diff --stat 34a1c7c6 -- <这十一个文件>` 与
> `git status --porcelain -- <这十一个文件>`；任一文件有未提交改动，或与下文「Current state」摘录不一致即 STOP
> （行号漂移不算，内容不一致才算）。
>
> **本计划有一半只能在 Windows 上运行验证。** 本机（macOS/Linux）能证明的是：重构后 macOS/Linux 行为不变、
> Windows 目标能编译且 vet 干净。运行期证明来自 CI 的必过作业 `windows-peer-tests`（Step 5 建）——
> 执行者必须把该作业的结论贴进报告；推不了分支就 STOP 并如实写明。

## Status

- **Priority**: P0（owner 2026-12-08 常设规则：「本项目go代码必须保证兼容windows/macos/linux操作系统，必须保证同一套代码在三个平台语义和功能完全一致，不降级」）
- **Effort**: L
- **Risk**: HIGH（安全相关的本地传输：Windows 上必须保住「对端 pid 与用户由内核证明」「key 文件只有本人可读」「半关闭」三条语义；
  运行期只能靠 Windows CI 证明）
- **Depends on**: 无。排在本组计划最前（467 → 464 → 466 → 463 → 465）。
- **Category**: feature（peer / Windows）
- **Planned at**: commit `34a1c7c6`，2026-12-08，工作树干净。下文行号均指该提交。

## Why this matters

`pkg/peer` 的跨进程协议目前只有 darwin/linux 实现：`Enabled()` 在其它平台回 false（`pkg/peer/paths.go:57-69`），
`sys_other.go` 的每个平台钩子都回 `errUnsupported`。于是在 Windows 上：没有进程写 peer 记录、`Deps.Peers` 为 nil、
TUI footer 的 `⇄ N` 不出现、`GET /api/peers` 恒空、`peer_list`/`peer_send` 不可用。按 owner 的三平台规则，
这不允许；本计划把协议移植到 Windows，且不降低任何一条语义。

owner 2026-12-08 的两项裁决：

1. **forebrain ↔ forebrain 在 Windows 上必须完整可用**，用命名管道（Windows 的 AF_UNIX 套接字拿不到对端凭据，
   现有服务端会直接拒绝所有连接）。
2. **与 Claude Code 的互通（CC 模式）在 Windows 上先标为不可用**，另立 spike 去查 Claude Code Windows 版的本地传输。
   本计划据此让 `ClaudeCodeDetected()` 在 Windows 回 false（interop 开关因此不出现），并把理由写进代码注释。

## Current state

**协议对平台的要求（全部来自代码）**

| 要求 | 位置 | Unix 现状 |
|---|---|---|
| 服务端：凭内核证明对端 pid 与用户，否则整条连接不服务 | `pkg/peer/server.go:184-189`：凭据读不出、或用户不是本用户，就整条连接不服务 | `LOCAL_PEERCRED` + `LOCAL_PEERPID`（`sys_darwin.go:51-74`、`sys_linux.go:96`） |
| 服务端：`Inbound.PeerPID` 供 `gateRecord` 按 pid 匹配发送方记录 | `server.go:46-47`、`:222-227`；`pkg/process/peers.go:795-807` | 同上 |
| 客户端：`ExpectPID` 时校验对端是预期 pid 的同用户进程 | `pkg/peer/client.go:70-80` | 同上 |
| 客户端：写完半关闭、等对端关闭 | `client.go:100-117` `awaitPeerClose`（注释：半关闭让对端读得到发送方 pid） | `CloseWrite` + 读到 EOF |
| 客户端：`NoFollowSymlink` 拒绝对端是符号链接 | `client.go:55-61` | `os.Lstat` |
| 监听：目录 vetting、重名 sidecar、死 socket 重建 | `server.go:306-347` `Listen`；`paths.go:157-177` `vetSocketDir` | `net.Listen("unix")`、`EADDRINUSE`、`<name>-<8hex>.sock` |
| 活性：进程存在、启动时间、socket 探测（`EBUSY` 视为活着） | `liveness.go:118-152`、`sys_*.go`、`client.go:147-150` | `kill(pid,0)`、`sysctl`/`/proc`、拨号 |
| 回复地址白名单 | `address.go:95-118` `ReplyTargetAllowed(target, ownSocket, ownUID int, peerFeatures)`；三个调用点 `pkg/process/peer_inbound.go:770`、`:828`、`peers.go:775` 传 `os.Getuid()` | `.sock` + `/tmp/fb-socks-<uid>` 等目录规则 |
| key 文件 0600（只有本人可读） | `key.go:42-56` `WriteKey` → `writeFileAtomic(…, 0o600)` | 文件模式 |
| `Enabled()` / `PIDDomain()` | `paths.go:57-69` / `liveness.go:89-103` | darwin、linux |
| 端点命名与编码 | `paths.go:135-152` `SocketPath`（103 字节上限 → `/tmp` 短命名空间）、`address.go:16-31` `EncodeUDS`（非 `[A-Za-z0-9:_/.-]` 的字节写成 `%XX`）、`key.go:138-148` `canonicalSocketPath`（`Abs`+`Clean`） | 路径 |

**`golang.org/x/sys/windows`（v0.49.0，已在 `go.mod:45`，无需新依赖）已包装**：`CreateNamedPipe`、`ConnectNamedPipe`、
`DisconnectNamedPipe`、`GetNamedPipeClientProcessId`、`GetNamedPipeServerProcessId`、`ReadFile`、`WriteFile`、
`FlushFileBuffers`、`CancelIoEx`、`GetOverlappedResult`、`CreateEvent`、`SetEvent`、`WaitForSingleObject`、
`WaitForMultipleObjects`、`OpenProcess`、`GetExitCodeProcess`、`GetProcessTimes`、`OpenProcessToken`、
`OpenThreadToken`、`GetTokenInformation`、`Token.GetTokenUser`、`EqualSid`、`SID.String`、`RevertToSelf`、
`GetNamedSecurityInfo`、`SetNamedSecurityInfo`、`RegOpenKeyEx`、`RegQueryValueEx`、`SecurityAttributes`；
常量 `PIPE_ACCESS_DUPLEX`、`PIPE_TYPE_MESSAGE`、`PIPE_READMODE_MESSAGE`、`PIPE_WAIT`、`PIPE_REJECT_REMOTE_CLIENTS`、
`PIPE_UNLIMITED_INSTANCES`、`FILE_FLAG_OVERLAPPED`、`FILE_FLAG_FIRST_PIPE_INSTANCE`、`SECURITY_SQOS_PRESENT`、
`SECURITY_IDENTIFICATION`、`ERROR_PIPE_BUSY`、`ERROR_BROKEN_PIPE`、`ERROR_MORE_DATA`、`ERROR_IO_PENDING`、
`DACL_SECURITY_INFORMATION`、`PROTECTED_DACL_SECURITY_INFORMATION`。
**未包装、需 `windows.NewLazySystemDLL` 调**：`ImpersonateNamedPipeClient`、`WaitNamedPipe`、
`ConvertStringSecurityDescriptorToSecurityDescriptorW`（advapi32）；`STILL_ACTIVE`（259）自己定义。

**测试与 CI**

- `pkg/peer` 测试：`address_test.go`(4)、`client_test.go`(4，其中 `TestSendRefusesASymlinkWhenAsked` 用 `os.Symlink`)、
  `key_test.go`(3，断言 `Perm() == 0o600`)、`liveness_test.go`(3，`TestProcStartMatchesPS` 对 `ps`)、`paths_test.go`(7，
  `TestSocketPathFallsBackToTheShortNamespace`、`TestVetSocketDir` 造 0700 目录与符号链接)、`record_test.go`(4，断言 0644)、
  `server_test.go`(9，`net.Dial("unix", server.Path)`、`os.Lstat` 断言 socket 文件模式 0600)。
- `pkg/process` 测试用 `env.dirs.fbSock` 拼 socket 路径（`peer_outbound_test.go:111-115` `startPeerRemote`）。
- CI：`.github/workflows/ci.yml` 的 `windows-tests` 作业跑 `go test -tags fts5 ./... -count=1 -timeout 30m`，
  **`continue-on-error: true`**，注释「The full Windows suite is not green yet」；`windows` 作业（必过）只证明 CGO 构建。
- `scripts/package-graph.sh` 生成 `pkg/architecture/testdata/graph.json`（按包 LOC 与 import），CI 有
  `Verify package graph` 步骤；新增文件会改 LOC。

## Design（执行前先读完整节）

**A. 传输接缝（seam）。** `server.go`/`client.go`/`liveness.go` 不再出现 `*net.UnixConn`、`net.Listener`、
`net.Dial("unix")`；改为对下面两个接口编程，平台文件各给一份实现：

```go
// endpointConn is one connection to a peer over this machine's local
// transport: a Unix socket on darwin and linux, a named pipe on Windows. The
// server and the client are written against this, never against a platform
// type, so all three platforms run the same protocol code.
type endpointConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	// CloseWrite ends this side's output: the peer reads EOF and the
	// connection stays open until it closes its own side.
	CloseWrite() error
	// peerIdentity is who the kernel says is on the other end: its pid and
	// this machine's user identity for it ("<uid>" on darwin/linux, the user
	// SID on Windows).
	peerIdentity() (pid int, identity string, ok bool)
}

// endpointListener accepts endpointConns until it is closed.
type endpointListener interface {
	Accept() (endpointConn, error)
	Close() error
}
```

平台函数（`endpoint_unix.go` `//go:build darwin || linux`、`endpoint_windows.go`、`endpoint_other.go`）：
`listenEndpoint(name string) (endpointListener, error)`、`dialEndpoint(ctx context.Context, name string) (endpointConn, error)`、
`endpointAlive(name string) bool`、`endpointIsSymlink(name string) bool`、`endpointInUse(err error) bool`、
`endpointGone(err error) bool`（ENOENT/ECONNREFUSED ↔ ERROR_FILE_NOT_FOUND）、`endpointBusy(err error) bool`
（EBUSY ↔ ERROR_PIPE_BUSY）、`removeEndpoint(name string)`、`canonicalEndpoint(name string) (string, bool)`、
`sidecarEndpoint(name string) (string, bool)`、`deadSidecars(name string) []string`、`endpointNamespace()`。

**B. 身份。** `selfUID() int` → `selfIdentity() string`（Unix：`strconv.Itoa(os.Getuid())`；Windows：当前进程 token 的用户 SID 字符串）。
`Inbound.PeerUID int` → `Inbound.PeerIdentity string`（只在 `server.go:223` 被赋值）。`ReplyTargetAllowed(target, ownSocket string,
ownIdentity string, peerFeatures []string) bool`；三个调用点改传 `peer.SelfIdentity()`（导出）。
**`Send` 在三个平台上一律先验对端身份**（`identity == selfIdentity()`，且 `ExpectPID > 0` 时 pid 相符），不再只在
`ExpectPID` 时验——Unix 上这是**行为收紧**（我们的 0700 目录里本来就只有同用户进程，可达性不变），Windows 上它替代
缺失的目录保护（管道命名空间是全局的，别的用户可以抢先建同名管道）。这是既有 Unix 路径的语义变更，单独成
**Step 1b**，带纯函数用例与回归用例。

**C. Windows 端点：命名管道，消息模式，自管 overlapped I/O。**

- 名字：`\\.\pipe\forebrain-<ns>-<pid>.sock`，`<ns>` 是命名空间：默认取 `sha256(selfIdentity)` 前 16 位十六进制；
  设了 `FOREBRAIN_PEER_SOCKET_DIR` 时取 `sha256(该值)` 前 16 位（测试隔离）。sidecar：`<base>-<8hex>.sock`。
  仍以 `.sock` 结尾、`EncodeUDS` 把 `\` 写成 `%5C`（`addressByteAllowed` 不含 `\`，`DecodeAddress` 用
  `url.PathUnescape` 还原，`addressPattern` 允许 `%`）。
- 建管道：`windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|
  windows.FILE_FLAG_FIRST_PIPE_INSTANCE, windows.PIPE_TYPE_MESSAGE|windows.PIPE_READMODE_MESSAGE|windows.PIPE_WAIT|
  windows.PIPE_REJECT_REMOTE_CLIENTS, windows.PIPE_UNLIMITED_INSTANCES, 64<<10, 64<<10, 0, &sa)`，
  `sa.SecurityDescriptor` 是只允许本用户 SID 的 DACL（SDDL `D:P(A;;GA;;;<SID>)`，经
  `ConvertStringSecurityDescriptorToSecurityDescriptorW`）。重名时 `ERROR_ACCESS_DENIED` → `endpointInUse`。
- 接受：`ConnectNamedPipe(h, &ov)`；`ERROR_PIPE_CONNECTED` 即连上；`ERROR_IO_PENDING` →
  `WaitForMultipleObjects([event, stopEvent])`；`stopEvent` 先到 → `CancelIoEx` + `GetOverlappedResult(…, true)` 等取消落地后退出。
  每连上一个就把句柄交给连接协程，再为下一次接受新建一个实例句柄。
- 连接 I/O（不经过 `os.File`，自己管事件与超时）：
  - `Read`：`ReadFile(h, buf, &n, &ov)`；`ERROR_IO_PENDING` → 等 `event`（带 deadline 剩余时间）；
    `WAIT_TIMEOUT` → `CancelIoEx` + `GetOverlappedResult(…, true)` → 返回 `os.ErrDeadlineExceeded`；
    `ERROR_MORE_DATA` → 当成功返回已读字节（bufio 会继续读）；**`n == 0` 且无错 = 对端发来的零长度消息 → 返回 `io.EOF`**。
  - `Write`：一帧一次 `WriteFile`（消息模式下一写一消息）。
  - `CloseWrite`：写一个**零长度消息**（`WriteFile(h, nil, 0, …)`）——管道没有半关闭，这是等价的「我写完了」信号。
  - `peerIdentity`：服务端 `GetNamedPipeClientProcessId`，客户端 `GetNamedPipeServerProcessId`；用户 SID：
    `runtime.LockOSThread()` → `ImpersonateNamedPipeClient(h)` → `OpenThreadToken(GetCurrentThread(), TOKEN_QUERY, true, &tok)`
    → `tok.GetTokenUser().User.Sid` → `RevertToSelf()` → `runtime.UnlockOSThread()`（**冒充是线程级的，两次调用必须在同一 OS 线程**）。
    客户端建句柄时带 `SECURITY_SQOS_PRESENT|SECURITY_IDENTIFICATION`（只要身份，不要对方的权限）。
- 目录 vetting：管道没有目录，`Listen` 在 Windows 不调 `vetSocketDir`；等价保护是 DACL + 身份校验。

**D. Windows 的活性、key、路径、域。**

- `processExists`：`OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid)` 成功且 `GetExitCodeProcess` 为 `STILL_ACTIVE`。
- `procStartSys`：同一句柄 `GetProcessTimes` 取 creation time，`time.Unix(0, int64(ft-116444736000000000)*100).UTC().Format(procStartLayout)`。
- `PIDDomain()`：`"windows:" + MachineGuid`（`HKLM\SOFTWARE\Microsoft\Cryptography`，`KEY_READ|KEY_WOW64_64KEY`）。
- key 文件：`writeFileAtomic` 写 key 时调平台钩子 `restrictToOwner(path)`——Windows 用
  `SetNamedSecurityInfo(path, SE_FILE_OBJECT, DACL_SECURITY_INFORMATION|PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)`
  换成只含本用户 SID 的 DACL；记录文件不动（Unix 上 0644 本就人人可读）。
- `Layout.SocketDir` 在 Windows 是**命名空间**而不是目录（空串表示默认命名空间）；`Prepare()` 只建 rendezvous 目录；
  `SocketPath(pid)` = `EndpointName(l.SocketDir, "<pid>.sock")`；103 字节上限与 `/tmp` 回退在 Windows 不适用。
- `canonicalEndpoint`：Windows 原样返回管道名（`filepath.Abs` 会给它加上当前盘符，不能用）。
- `ClaudeCodeDetected()` 在 Windows 回 false（owner 2026-12-08 裁决 + 注释）；`NewLayout(true)` 在 Windows 落回 FB。

**E. `pkg/process` 的两处。** `os.Getuid()` → `peer.SelfIdentity()`（三处）；`os.Remove(svc.socketPath)` →
`peer.RemoveEndpoint(...)`。同树判定在 Windows 上大小写不敏感：`pathUnderRoot`、`sameWorkTree`、`relativeToRoot`
（`peer_inbound.go:1140-1162`、`peer_worktree.go:265-275`、`:675-682`）经平台助手 `pathsEqual`/`pathWithin` 比较。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/peer/ ./pkg/process/` | 无输出，exit 0 |
| Windows 编译（纯 Go，可本机验） | `GOOS=windows GOARCH=amd64 go build ./pkg/peer/ && GOOS=windows GOARCH=amd64 go vet ./pkg/peer/` | 无输出，exit 0 |
| 另两平台编译 | `GOOS=darwin go build ./pkg/peer/ && GOOS=linux go build ./pkg/peer/` | exit 0 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -race ./pkg/peer/` | `ok`，无 `DATA RACE` |
| process 包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/process/` | `ok` |
| 架构门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/architecture/` | `ok` |
| 包图 | `scripts/package-graph.sh && git diff --stat -- pkg/architecture/testdata/graph.json` | 差异已提交 |
| Windows 运行期 | CI 作业 `windows-peer-tests`（Step 5 建，推分支后读结果） | `go test -tags fts5 -count=1 ./pkg/peer/ ./pkg/process/` 全过 |

## Scope

**In scope**
- `pkg/peer`：`server.go`、`client.go`、`liveness.go`、`address.go`、`key.go`、`record.go`（`writeFileAtomic` 的 key 钩子）、
  `paths.go`、`sys_darwin.go`、`sys_linux.go`、`sys_other.go`、`doc.go`；新建 `endpoint.go`、`endpoint_unix.go`、
  `endpoint_windows.go`、`endpoint_other.go`、`sys_windows.go`
- `pkg/process`：`peers.go`、`peer_inbound.go`、`peer_worktree.go`（`os.Getuid()`、端点删除、同树比较）
- 测试：`pkg/peer/*_test.go`（去平台化 + Windows 专属用例）、`pkg/process/peer_outbound_test.go`、`peer_worktree_test.go`、
  `peers_test.go`
- `.github/workflows/ci.yml`（新增必过作业 `windows-peer-tests`）
- `pkg/architecture/testdata/graph.json`（包图 LOC 变化）

**Out of scope**
- 与 Claude Code 的互通在 Windows 上的可用性（owner 裁决：先标不可用，另立 spike）。
- `forebrain serve` 网关注册（46022f7c）、464/466/463/465 的功能本身。
- 协议线上的帧格式、握手、token 机制（不变）。

## Git workflow

- 在 `.worktrees/467-peer-protocol-windows` 隔离 worktree 里做（从 dev HEAD 建）。
- 提交按步骤分三个：`refactor(peer): the server and the client talk to an endpoint, not a socket`（Step 1）、
  `feat(peer): named pipes carry the local peer protocol on Windows`（Steps 2–4）、
  `ci(windows): the peer and process packages must pass on Windows`（Step 5），DCO `git commit -s`。
- **不要** merge 进 dev。**允许把本计划的分支推到远端**（owner 2026-12-08 授权）：只为让 CI 的 `windows-peer-tests`
  跑起来；分支名 `467-peer-protocol-windows`，不推 dev、不推 main、不打 tag、不开 PR（除非 operator 要求）。

## Steps

### Step 0: 先在 Windows 上验三件 primitives（不通过就 STOP）

新建 `pkg/peer/endpoint_windows_test.go`（`//go:build windows`），三个用例，只依赖 `golang.org/x/sys/windows`：

1. `TestWindowsPipeProvesThePeerPIDAndUser`：服务端 `CreateNamedPipe`（消息模式 + overlapped + owner-only DACL），
   客户端 `CreateFile`（`SECURITY_SQOS_PRESENT|SECURITY_IDENTIFICATION`）；服务端 `GetNamedPipeClientProcessId` 拿到客户端 pid；
   两端各自经 `LockOSThread` + `ImpersonateNamedPipeClient` + `OpenThreadToken` 拿到对方 SID，且等于本进程 token 的用户 SID。
2. `TestWindowsPipeZeroLengthMessageIsEOF`：客户端写一条消息再写零长度消息；服务端读循环先读到那条消息，再读到 `io.EOF`；
   服务端关闭后客户端读到 `ERROR_BROKEN_PIPE`（映射为 `io.EOF`）。
3. `TestWindowsPipeDeadline`：服务端不写、客户端读，deadline 100ms 后返回 `os.ErrDeadlineExceeded`，且句柄仍可用（取消已落地）。

把分支推上去（owner 已授权，见 Git workflow），读 `windows-peer-tests` 的结果；只有 CI 不可用时，才请 operator 在
Windows 机器上跑 `go test ./pkg/peer/ -run TestWindowsPipe -v`。
**任一不通过即 STOP**，把失败输出原样写进报告——不要改用「字节模式 + 别的结束信号」之类的新协议。

验证：CI（或 Windows 机器）上三条用例通过。

### Step 1: 抽出接缝，纯重构，Unix 行为不变（macOS/Linux 可完整验证）

1. 新建 `pkg/peer/endpoint.go`：接口 `endpointConn`/`endpointListener` 与平台无关的常量（管道缓冲大小等放平台文件）。
2. `endpoint_unix.go`（`//go:build darwin || linux`）：用 `net.Listen("unix", path)` + `os.Chmod(path, socketFileMode)`、
   `net.Dialer.DialContext(ctx, "unix", path)` 包成两个接口；`peerIdentity` 调现有 `peerCreds`；
   `CloseWrite` 调 `(*net.UnixConn).CloseWrite`；`endpointAlive` = 现有 `socketAlive`；`endpointIsSymlink` = `os.Lstat`；
   `endpointInUse` = `errors.Is(err, syscall.EADDRINUSE)`；`endpointGone` = ENOENT/ECONNREFUSED；`endpointBusy` = EBUSY；
   `removeEndpoint` = `os.Remove`；`canonicalEndpoint` = 现有 `canonicalSocketPath`；`sidecarEndpoint`/`deadSidecars` = 现有
   `sidecarPath`/`cleanDeadSidecars` 的逻辑。
3. `endpoint_other.go`（其余 GOOS）：全部回 `errUnsupported`（`Enabled()` 在那里仍是 false）。
4. `server.go`：`listener net.Listener` → `endpointListener`；`conns map[*net.UnixConn]struct{}` → `map[endpointConn]struct{}`；
   `acceptLoop`/`track`/`untrack`/`serveConn`/`Close` 改用接口；`serveConn` 用 `conn.peerIdentity()` 与 `selfIdentity()` 比较；
   `Inbound.PeerUID int` → `PeerIdentity string`；`Listen` 改调 `listenEndpoint`/`sidecarEndpoint`/`deadSidecars`/`endpointAlive`/`removeEndpoint`。
5. `client.go`：`Send` 改调 `dialEndpoint`；身份校验**保持现状**（仅 `ExpectPID > 0` 时验 pid 与用户——一律验在 Step 1b），
   `NoFollowSymlink` 改调 `endpointIsSymlink`，`awaitPeerClose(conn endpointConn, deadline)` 用 `CloseWrite`；
   `classifySendError` 用 `endpointGone`/`endpointBusy`/`isTransient`。
6. `liveness.go`：`socketAlive` → `endpointAlive`；`PIDDomain()` 加 `case "windows"`（值见 Design D）。
7. `address.go`：`ReplyTargetAllowed(target, ownSocket, ownIdentity string, peerFeatures []string)`；Unix 分支把
   `replyDirUID` 的整数与 `ownIdentity` 的十进制比较（逻辑不变）；Windows 分支：target 必须匹配
   `^\\\\\.\\pipe\\forebrain-([0-9a-f]{16})-(\d+(?:-[0-9a-f]{8})?|[0-9a-f]{1,16})\.sock$` 且 `<ns>` 等于本进程命名空间哈希。
8. `key.go`：`canonicalSocketPath` → `canonicalEndpoint`；`WriteKey` 之后调 `restrictToOwner`（Unix 空实现）。
9. `paths.go`：`selfUID()` → `selfIdentity()`；`fbSocketDir`/`SocketPath`/`vetSocketDir` 的 Unix 行为不变，
   `Layout.SocketDir` 的注释改成「目录（Unix）/ 命名空间（Windows）」；`Enabled()` 加 `case "windows"`。
   **`vetSocketDir` 的属主比较照原样保留两条规则**（自己的 uid，或 root 的 0），只把取自身 uid 的方式换掉：

```go
	uid, ok := fileOwnerUID(info)
	if !ok {
		return errors.New("peer: cannot read the owner of socket directory " + dir)
	}
	// The identity is the decimal uid on darwin and linux; a directory this
	// user owns, or one root owns, is the only place to listen (unchanged).
	self, err := strconv.Atoi(selfIdentity())
	if err != nil || (uid != self && uid != 0) {
		return errors.New("peer: socket directory " + dir + " belongs to another user")
	}
```

   `TestVetSocketDir` 补一条「root 拥有的 0700 目录仍被接受」（`os.Geteuid() != 0` 时 `t.Skip`——开发机不是 root），
   防止执行器顺手丢掉 `uid != 0` 这条放行。
10. `sys_darwin.go`/`sys_linux.go`：`selfUID` → `selfIdentity`；`sys_other.go` 同步改名（仍回 `errUnsupported`/`""`）。
11. `pkg/process`：`peer_inbound.go:770`、`:828`、`peers.go:775` 的 `os.Getuid()` → `peer.SelfIdentity()`；
    `peers.go:553` `os.Remove` → `peer.RemoveEndpoint`。
12. 测试去平台化（不改断言语义）：`server_test.go` 的 `net.Dial("unix", server.Path)` → `dialEndpoint`；造端点名统一走
    `EndpointName(namespace, base)`（新导出：`filepath.Join` on Unix / 管道名 on Windows）；`TestListenRebindsADeadSocket`、
    `TestListenUsesASidecarForALiveSocket`、`TestListenRefusesAnOpenSocketDirectory` 的文件断言经平台助手
    （Unix 断言 socket 文件存在且 0600；Windows 断言 `endpointAlive`/`!endpointAlive`）。
    **本步不做任何行为变更**：既有 9+4+3+7 个用例在 macOS/Linux 上全绿。

验证：`gofmt -l pkg` 无输出；Vet 行命令 exit 0；`go test -race ./pkg/peer/` `ok`；`./pkg/process/` `ok`；
`GOOS=windows go build ./pkg/peer/` exit 0（此时 `endpoint_windows.go` 还没有，Windows 目标靠 `endpoint_other.go` 编译）。

### Step 1b: `Send` 一律验对端身份（Unix 上是行为收紧）

```go
// verifyPeerIdentity is the one rule every send applies to the peer the
// kernel names: it must be this user's process, and the pid the caller
// expected when it named one. Windows has no per-user socket directory to
// stand in for the first half — the pipe namespace is global — so it is
// checked on every platform, every send.
func verifyPeerIdentity(pid int, identity string, expectPID int) error {
	if identity != selfIdentity() {
		return fmt.Errorf("%w: the peer is not this user's process", ErrRefused)
	}
	if expectPID > 0 && pid != expectPID {
		return fmt.Errorf("%w: expected pid %d of this user, found pid %d", ErrRefused, expectPID, pid)
	}
	return nil
}
```

`Send`：`pid, identity, ok := peerIdentityOf(conn)`；`!ok` → `ErrRefused`；`verifyPeerIdentity(pid, identity, opt.ExpectPID)`
出错即返回、不写帧。`peerIdentityOf` 是包级变量（默认 `func(c endpointConn) (int, string, bool) { return c.peerIdentity() }`），
只为让用例能注入一个别的身份。`peer_send` 的调用点（`pkg/process/peer_outbound.go:391`）不带 `ExpectPID`，此前不验身份——
现在验；对同用户的对端行为不变。

用例（`pkg/peer/client_test.go`）：
- `TestVerifyPeerIdentity`（纯函数表）：同用户、不指定 pid → nil；同用户、pid 相符 → nil；同用户、pid 不符 → `ErrRefused`；
  别的用户（无论 pid）→ `ErrRefused`。
- `TestSendWithoutExpectPIDStillReachesASameUserPeer`（回归）：本进程起 `Server`，`Send(ctx, server.Path, frame,
  SendOptions{KeyDir: dir})` 不带 `ExpectPID` → 成功、服务端收到帧。
- `TestSendRefusesAPeerOfAnotherIdentity`：把 `peerIdentityOf` 临时换成返回别的 identity → `Send` 回 `ErrRefused`，
  服务端没收到帧（用 `t.Cleanup` 还原）。

验证：`go test -race -count=1 -v -run 'TestVerifyPeerIdentity|TestSend' ./pkg/peer/ | tee /tmp/467-identity.log`；
`grep -c 'no tests to run'` 为 0、`grep -c '^--- PASS'` ≥ 7（3 条新 + 既有 4 条 `TestSend*`）。

### Step 2: Windows 端点实现

`pkg/peer/endpoint_windows.go`（`//go:build windows`）按 Design C 实现：`pipeConn`（句柄 + 事件 + 停止事件 + 读写）、
`pipeListener`（接受循环、停止）、`listenEndpoint`/`dialEndpoint`/`endpointAlive`/`endpointIsSymlink`（恒 false：
管道没有文件；保护靠身份校验）/ `endpointInUse`（`ERROR_ACCESS_DENIED`）/ `endpointGone`（`ERROR_FILE_NOT_FOUND`）/
`endpointBusy`（`ERROR_PIPE_BUSY`）/ `removeEndpoint`（空操作）/ `canonicalEndpoint`（原样）/ `sidecarEndpoint` /
`deadSidecars`（空：管道不留文件）/ `restrictToOwner`（`SetNamedSecurityInfo`）/ `endpointNamespace`。
`sys_windows.go`（`//go:build windows`）：`selfIdentity`、`processExists`、`procStartSys`、`peerCreds` 不再需要
（身份在 `endpoint_windows.go`），`fileOwnerUID` 不再需要（不 vet 目录）。
`paths.go` 的 Windows 分支：`fbSocketDir()` 回 `("", true)`、`SocketPath` 用 `EndpointName`、`vetSocketDir` 不被调用、
`Prepare()` 在 `SocketDir == ""` 时不建目录、`ClaudeCodeDetected()` 回 false、`NewLayout(true)` 落回 FB。

`pkg/peer/doc.go` 的文件清单补上 `endpoint*.go`、`sys_windows.go`。

验证：`GOOS=windows GOARCH=amd64 go build ./pkg/peer/ && GOOS=windows GOARCH=amd64 go vet ./pkg/peer/` 无输出；
`GOOS=darwin go build ./pkg/peer/ && GOOS=linux go build ./pkg/peer/` exit 0；macOS/Linux 的 `go test -race ./pkg/peer/` 仍 `ok`。

### Step 3: `pkg/process` 的 Windows 适配

1. `peer_inbound.go` `sameWorkTree`、`peer_worktree.go` `pathUnderRoot`/`relativeToRoot`：比较经 `pathsEqual`/`pathWithin`
   （`pathcmp_windows.go` 用 `strings.EqualFold`；`pathcmp_other.go` 用 `==`/`strings.HasPrefix`）。
2. `peers.go:503-506` `layout.Prepare()` / `layout.SocketPath(os.Getpid())` 不改（`Layout` 自己处理 Windows）。
3. 用例：`TestSameWorkTreeIgnoresCaseOnWindows`（`//go:build windows`）：同一目录两种大小写拼法 → `sameWorkTree` 为真、
   `WorkTreePeers` 列得出来；`TestPeerTouchesRelativePathOnWindows`：`relativeToRoot` 不因大小写产出 `..`。

验证：`GOOS=windows go vet ./pkg/process/` 若因 cgo 依赖无法在本机运行，改由 CI 的 Windows 作业证明；
macOS/Linux 上 `./pkg/process/` `ok`。

### Step 4: 测试在 Windows 上变绿

1. `pkg/peer` 的 POSIX 断言改为平台助手：`key_test.go`/`record_test.go` 的 `Perm()` 断言 → `assertOwnerOnly(t, path)`
   （Unix：0600/0644；Windows：读 DACL，只有本用户 SID 有允许项）；`paths_test.go` 的 `TestVetSocketDir`、
   `TestSocketPathFallsBackToTheShortNamespace` 在 Windows 走等价断言（管道名匹配命名空间正则；`vetSocketDir` 只在 Unix 测）；
   `client_test.go` 的符号链接用例在 Windows 换成「身份不符即拒」用例（见下）。
2. Windows 专属用例（`endpoint_windows_test.go`，Step 0 的三条保留并扩成协议级）：
   - `TestWindowsSendRefusesAnotherUsersPipe` 做不到跨用户，就测 `ExpectPID` 不符（连到本进程的管道但传错 pid）→ `ErrRefused`；
   - `TestWindowsServerServesOnlyThisUsersPipe`：`peerIdentity` 的 SID 与 `selfIdentity()` 不等时 `serveConn` 直接断（用注入的
     identity 钩子模拟）；
   - `TestWindowsSidecarForALivePipe`、`TestWindowsDeadPipeNameIsRebound`、`TestWindowsFirstLineDeadline`、
     `TestWindowsOverlongLine`、`TestWindowsKeyFileIsOwnerOnly`、`TestWindowsAliveUsesPipeProbe`（`ERROR_PIPE_BUSY` 视为活着）。
3. `liveness_test.go` 的 `TestProcStartMatchesPS` 在 Windows 跳过 `ps` 对比，改断言「同一进程两次读一致、格式匹配
   `procStartLayout`」；`TestPIDDomain` 加 Windows 期望前缀。
4. `pkg/process` 测试里的 socket 路径经 `peer.EndpointName`；`peer_worktree_test.go` 的 `foreignAddress()` 用 `peer.EndpointName`。

验证：本机无法运行 Windows 用例——交由 Step 5 的 CI 作业。

### Step 5: CI 必过作业与包图

1. `.github/workflows/ci.yml` 新增作业（不加 `continue-on-error`）：

```yaml
  windows-peer-tests:
    name: Windows peer and process tests
    runs-on: windows-latest
    timeout-minutes: 30
    steps:
      # 与 windows-tests 相同的准备步骤（checkout、setup-go、tokenizers 缓存与下载、pkg-config、PDFium 与字体、
      # PKG_CONFIG_PATH），然后：
      - name: go test
        env:
          CGO_ENABLED: "1"
        run: go test -tags fts5 -count=1 -timeout 20m ./pkg/peer/ ./pkg/process/
```

   `windows-tests`（全量、非阻塞）保持原样。`needs`/分支保护由 operator 在仓库设置里把新作业设为必过（计划无法改分支保护，
   报告里要提醒）。
2. `scripts/package-graph.sh` → 若 `pkg/architecture/testdata/graph.json` 变化，提交它。
3. 推分支（owner 已授权），读 `windows-peer-tests` 的结果；把结论与失败项写进报告。

### Step 6: 收口

1. `gofmt -l cmd pkg third_party plugins` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./...` 无输出。
2. `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/peer/ ./pkg/process/ ./pkg/architecture/ ./pkg/tui/` → `ok`。
3. 文档：`pkg/peer/doc.go` 已更新；`FOREBRAIN.md` 无需改（不描述平台细节）。
4. 报告里写清：Windows 运行期证据来自哪个 CI 运行（URL/作业名）；本机只证明了什么。

## Test plan

- 既有（macOS/Linux 上必须保持绿）：`pkg/peer` 全部 46 个用例、`pkg/process` 的 peer 用例。
- 新：Step 0/4 的 Windows 专属用例；Step 3 的两个 Windows 同树用例。
- 竞态：`go test -race ./pkg/peer/`（Unix）；Windows 作业里同样加 `-race` 一次（可选，耗时翻倍时至少跑 `pkg/peer`）。
- Windows：`windows-peer-tests` 必过。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；`go vet -tags fts5 ./...` exit 0
- [ ] `go test -race ./pkg/peer/`、`./pkg/process/`、`./pkg/architecture/`、`./pkg/tui/` 均 `ok`
- [ ] `GOOS=windows go build ./pkg/peer/ && GOOS=windows go vet ./pkg/peer/` 无输出；`GOOS=darwin`、`GOOS=linux` 的 `go build ./pkg/peer/` exit 0
- [ ] 协议文件里没有平台符号：`grep -n 'net.UnixConn\|net.Listen\|net.Dial\|"unix"\|os.Getuid\|selfUID' pkg/peer/server.go pkg/peer/client.go pkg/peer/liveness.go pkg/peer/address.go pkg/peer/key.go pkg/peer/paths.go pkg/process/peers.go pkg/process/peer_inbound.go | grep -v _test.go` 无输出
  （`endpoint_unix.go` 本来就要写 `net.Listen("unix", …)`，`sys_darwin.go`/`sys_linux.go` 本来就要写 `os.Getuid()`——它们是平台文件，不在
  这一条的范围内）；平台符号只出现在平台文件里：`grep -l 'net.Listen\|net.Dial\|os.Getuid' pkg/peer/*.go | grep -v _test.go` 的每一行
  都以 `pkg/peer/endpoint_` 或 `pkg/peer/sys_` 开头
- [ ] `grep -n "case \"windows\"" pkg/peer/paths.go pkg/peer/liveness.go` 各至少 1 处
- [ ] `windows-peer-tests` 作业存在且**无** `continue-on-error`，并附一次全绿的运行链接（分支已推远端；未推则本条未完成）
- [ ] `grep -c "verifyPeerIdentity" pkg/peer/client.go` ≥ 1；`go test -race -count=1 -v -run 'TestVerifyPeerIdentity|TestSend' ./pkg/peer/` 的 `--- PASS` ≥ 7
- [ ] `git diff 34a1c7c6 -- pkg/architecture/testdata/graph.json` 的变化已提交
- [ ] `git status --porcelain` 只有 Scope 内的文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- Step 0 的三条 primitives 任一不成立（尤其「零长度消息被读成一次完成的零字节读」）：STOP，贴原始输出。
- 身份校验在 Windows 上拿不到对端 SID（`ImpersonateNamedPipeClient`/`OpenThreadToken` 失败）：STOP——这会让
  「别的用户抢注同名管道」无法防御，属于安全降级。
- 本机 `GOOS=windows go vet ./pkg/peer/` 报错且两轮修不好。
- 推不了分支、也没有 Windows 机器：完成 Step 1–4 的本机可验证部分，报告写明「Windows 运行期未验证」，不要声称完成。
- `pkg/architecture` 报 `pkg/peer` 引入了 `pkg/...` 依赖或文件名违规：STOP。
- 某步验证在合理修正后仍失败两次。

## Maintenance notes

- 评审重点：(1) 接缝是否让 server/client 完全不再依赖平台类型（三平台同一份协议逻辑）；(2) `Send` 一律验身份后，
  Unix 的既有行为是否仍全绿；(3) Windows 侧三处安全语义：对端 pid+SID、key 文件 DACL、管道 DACL；(4)
  `LockOSThread` 包裹冒充调用；(5) 取消路径（`CancelIoEx` + `GetOverlappedResult(…, true)`）不留悬挂的 OVERLAPPED；
  (6) `deadSidecars`/`removeEndpoint` 在 Windows 是空操作是否与「管道不留文件」的事实一致。
- 命名管道没有 103 字节上限；`/tmp` 短命名空间回退在 Windows 永不触发。
- 与 Claude Code 的互通在 Windows 上不可用是 owner 的裁决（2026-12-08），spike 结论出来前不要改
  `ClaudeCodeDetected()` 的 Windows 分支。
- 延后：Windows 上的 `forebrain serve` 网关注册（仍受 46022f7c 约束）；`windows-tests` 全量作业变绿（与本计划无关的
  POSIX 文件模式断言散落在其它包）。

## Implementation Status

- **Verdict**: **APPROVE**（实现完整、范围干净、我在 worktree 里亲跑的门全过）；**一处验收门未达成**：`windows-peer-tests`
  在 `./pkg/process/` 上链接失败，原因是**既有的** `libtokenizers.a`（windows-gnu）缺 `WaitOnAddress`/`WakeByAddressSingle`/
  `WakeByAddressAll`——dev 的 `Windows build test (CGO)` 与 `336f` 之前的每次运行都同样失败；修它要改 `pkg/llm/hftok` 的
  Windows LDFLAGS，不在本计划 scope。**本计划这条门是我写错的**（要求了一个不改范围外代码就永远绿不了的作业），不是执行者的错。
- **Worktree / branch**: `.worktrees/467-peer-protocol-windows` / `467-peer-protocol-windows`，从 dev `34a1c7c6` 起 14 个提交
  （`a78ffa81` primitives、`566f1551` CI dispatch、`c3da6f73` 接缝、`9de6565f` 身份矩阵、`d6ac904f` 一律验身份、`d1af68d7`
  命名管道端点、`811dab9c` pkg/process Windows、`45511855`/`76ef1844`/`27e6857c` 测试归位与平台化、`b19ecfff` 包图、
  `d4cd8dcb` CI 作业、`324a4abd` `WaitNamedPipeW`）。已推 origin，未合并。
- **执行者**: 先 `qodercn/MiniMax-M4`（配额 + 403 凭据失配中断两次，Step 0 与 Step 1 是它做的），后由 owner 换成
  `alibaba/deepseek-v4.1-flash-1017` 续跑到完成。
- **Windows 证据（我读的 CI 日志，不是转述）**: run `48039430613`（`9de6565f`）`Windows peer and process tests` = success，
  三条 primitives 全过；run `48047635642`（`27e6857c`）同一作业里 `ok … pkg/peer 1.690s`，随后 `pkg/process` 链接失败，
  `undefined reference to WaitOnAddress / WakeByAddressSingle / WakeByAddressAll`（libtokenizers.a）。
- **我亲跑的门（在 worktree 内）**: `gofmt -l cmd pkg third_party plugins` 空；`CGO_ENABLED=1 go vet -tags fts5 ./...` exit 0；
  `go test -race ./pkg/peer/` ok；`./pkg/process/` ok 235.8s；`./pkg/tui/` ok 234.4s；`./pkg/architecture/` ok 2.5s
  （先把 gitignore 的 `pkg/gateway/dist` 从主树 rsync 进来，否则 `TestWebBuildLoadsNoExternalAsset` 因缺构建产物失败——
  这是环境，不是代码：本分支对 `pkg/gateway`/`frontend` 零改动）；`GOOS=windows go build+vet ./pkg/peer/` 无输出；
  `GOOS=darwin`/`GOOS=linux` build exit 0；身份聚焦 `-run 'TestVerifyPeerIdentity|TestSend'` 7 PASS / 0 `no tests to run`；
  平台符号只出现在 `endpoint_unix.go`、`sys_darwin.go`、`sys_linux.go`；`case "windows"` 在 `paths.go`、`liveness.go` 各有；
  `git status --porcelain` 空。
- **接受的偏离（均有据）**: ① 客户端身份不走冒充（Windows 对客户端句柄恒回 `Incorrect function`），改 `GetNamedPipeServerProcessId`
  + 读该进程 token；服务端冒充需客户端 SQOS——两端各自的路线写进 `endpointConn.peerIdentity` 注释并有 CI 用例。
  ② `workflow_dispatch` 是新触发器（main 与 dev 无共同祖先，dev 分支既不能对 main 开 PR，push 也不触发 workflow），owner 同意。
  ③ `Send` 对空端点名回 `ErrPeerGone`（seam 去掉 `os.Lstat` 后 `pkg/process` 的既有用例真实失败）。④ `peerIdentityOf` 用
  `atomic.Pointer`（普通变量被 `-race` 抓到）。⑤ `WaitNamedPipeW` 导出名 + `Find()` 失败退化。
- **未达成 / 未验证**: `windows-peer-tests` 红（见上）；`pkg/process` 的 Windows 用例（`TestSameWorkTreeIgnoresCaseOnWindows`、
  `TestPeerTouchesRelativePathOnWindows`、`TestRelativeToRootOnWindows`）**从未在 Windows 上运行过**；Windows 上的
  `forebrain serve` 注册与 CC 互通按计划延后。
- **后续（需 owner 决定，不在本计划）**: 修 `pkg/llm/hftok` 的 Windows LDFLAGS 让 `pkg/process` 能在 Windows 链接（这是
  「三平台不降级」真正卡住的地方）；在仓库设置里把 `windows-peer-tests` 设为必过。
