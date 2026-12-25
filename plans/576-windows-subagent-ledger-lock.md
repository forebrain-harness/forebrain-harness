# Plan 576: Windows 也拿得到子代理账本锁，账本在同一平台语义下照常压缩

- **Generated and delivered by**: qkey/kmodel_latest
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving on. If
> anything in "STOP conditions" occurs, stop and report. When done, update this
> plan's status row in `plans/README.md` unless your reviewer maintains it.
>
> **Drift check (run first)**: `git diff --stat 26983161 -- pkg/agent/history_lock_windows.go pkg/agent/history_lock_unix.go pkg/agent/subagent_history.go pkg/agent/subagent_history_test.go`
> and `git status --porcelain -- <same paths>`; on content mismatch, STOP.

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED
- **Depends on**: none
- **Category**: migration
- **Planned at**: commit `26983161`, 2026-12-25

## Why this matters

本仓有一条常设硬规则：**Windows / macOS / Linux 必须同时支持且语义一致**。子代理账本
（`subagent-history.jsonl`）的压缩依赖一把跨进程锁：

- Unix（`pkg/agent/history_lock_unix.go:21-48`）：`flock` + 有界等待；
- Windows（`pkg/agent/history_lock_windows.go:13-15`）：直接返回 `errHistoryLockUnsupported`。

后果在 `pkg/agent/subagent_history.go:243-247`：`CompactHistory` 一见锁错误就 `return err`，
于是 `maybeCompactHistory`（`:220` 调用并丢弃返回值）在 Windows 上每次都失败 —— 账本只增不减，
正好是 16 MB 阈值与截断扫描（`:196-222`）要避免的成本。`pkg/agent/subagent_history_test.go`
里 7 处 `runtime.GOOS == "windows"` 的 `t.Skip` 也把这段行为留成了无人验证的死角。

`golang.org/x/sys/windows` 已经是依赖（`go.mod:44`，`pkg/gateway/login_lock_windows.go` 在用），
Windows 侧用 `LockFileEx` 实现同一份契约即可。

## Current state

- `pkg/agent/history_lock_windows.go`（全文）：

```go
//go:build windows

package agent

// Windows takes no ledger lock here, so it never compacts: ...
func acquireHistoryLock(workspaceRoot string) (release func(), err error) {
	return nil, errHistoryLockUnsupported
}
```

- 契约（照 Unix 实现抄，`pkg/agent/history_lock_unix.go:21-48`）：锁文件在
  `historyPath(workspaceRoot)+".lock"`；等待有界（`historyLockWait` / `historyLockPoll`，见同包常量）；
  等待超时返回 `errHistoryLockBusy`（不是 unsupported）；成功的 `release` 释放锁并关文件；
  锁是咨询式的，进程死亡后内核自动释放。
- `pkg/agent/subagent_history.go:116-118` 定义了 `errHistoryLockUnsupported`（Windows 实现改完后
  它可能变成无人使用 —— 见 Step 3）。

## Commands you will need

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| gofmt | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent` | exit 0 |
| 本机测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -run 'History\|Ledger' -count=1` | ok |
| Windows 交叉编译 | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/agent` | 见 STOP 条件 3（可能因无关依赖失败） |

## Scope

**In scope**:
- `pkg/agent/history_lock_windows.go`
- `pkg/agent/subagent_history_test.go`（去掉因「Windows 无锁」而加的那些 skip）

**Out of scope**:
- `pkg/agent/history_lock_unix.go`（不改）。
- `pkg/agent/subagent_history.go` 的压缩算法本身。
- 其它平台的锁（`pkg/gateway/login_lock_*`、`pkg/state` 的 busy_timeout 等）。

## Git workflow

- Worktree: `.worktrees/576-windows-subagent-ledger-lock`，从 `dev` HEAD 建。
- 一个提交；不要 push。

## Steps

### Step 1: 用 `LockFileEx` 实现 `acquireHistoryLock`

在 `pkg/agent/history_lock_windows.go` 里：

- `os.OpenFile(historyPath(workspaceRoot)+".lock", os.O_CREATE|os.O_RDWR, 0o644)`（与 Unix 同名同权限）。
- 循环尝试 `windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})`：
  - 成功 → 返回 `release` 闭包：`windows.UnlockFileEx(...)` 后 `file.Close()`；
  - 失败且错误是锁冲突（`errors.Is(err, windows.ERROR_LOCK_VIOLATION)` 或
    `windows.ERROR_IO_PENDING` 一类；先看 `windows` 包里的错误常量名）→ 若已过 `historyLockWait` 的
    截止时间返回 `errHistoryLockBusy`，否则 `time.Sleep(historyLockPoll)` 重试；
  - 其它错误 → 关文件并返回该错误。
- 文件头注释改写成 Unix 那份的含义（跨进程咨询锁、有界等待、进程死亡即释放），删掉「Windows 不压缩」的旧说明。

**Verify**: `gofmt -l cmd pkg third_party plugins` → 无输出；`git diff` 人工复读一遍（本机无法编译 Windows 文件，见 STOP 3）

### Step 2: 去掉只为「Windows 无锁」而存在的跳过

`pkg/agent/subagent_history_test.go` 里 7 处 `if runtime.GOOS == "windows" { t.Skip(...) }`
（行号约 463/523/591/633/673/743/786）逐条看 `t.Skip` 的理由：

- 理由是「no ledger lock on windows / compaction unsupported」的 → 删掉这个 skip（测试在 Windows 上就该跑）。
- 理由是别的（例如 POSIX 文件权限、链接）→ **保留**，并在报告里列出保留了哪几处。

**Verify**: `grep -n 'runtime.GOOS == "windows"' pkg/agent/subagent_history_test.go` → 只剩理由与锁无关的那几处

### Step 3: 处理 `errHistoryLockUnsupported`

改完后 `errHistoryLockUnsupported` 已无引用：先 `grep -rn errHistoryLockUnsupported pkg`。
若无引用，删除它（在 `pkg/agent/subagent_history.go:116-118`）；若还有引用（例如某处测试断言），
保留不动并在报告里写明。

**Verify**: `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent` → exit 0

## Test plan

- 本机（darwin/linux）：`go test ./pkg/agent -count=1` 全包 ok，证明 Unix 侧未被影响。
- Windows 侧无法在本机跑：由 CI 的 Windows 任务验证（`.github/workflows/ci.yml` 的 `windows-peer-tests`
  只跑 peer/process，`windows-tests` 是 continue-on-error）。这正是 Step 4 要写进报告的事实。
- 不新增测试文件；Windows 行为靠 Step 2 解掉的既有用例覆盖。

### Step 4: 记录平台验证缺口

在报告里写明：本机为 darwin/arm64，`pkg/agent` 的 Windows 行为只能由 Windows 机器或 CI 验证；
给出在 Windows 上要跑的那条命令：`go test -tags fts5 ./pkg/agent -run 'History\|Ledger' -count=1`。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出
- [ ] `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent` exit 0
- [ ] `go test ./pkg/agent -count=1` 全 ok
- [ ] `grep -n 'errHistoryLockUnsupported' pkg/agent/*.go | grep -v _test` 为空（或只剩有理由的引用，写进报告）
- [ ] `grep -n 'return nil, errHistoryLockUnsupported' pkg/agent/history_lock_windows.go` 无输出
- [ ] `git status` 只有 scope 内文件
- [ ] `plans/README.md` 状态行更新

## STOP conditions

Stop and report if:

- Unix 实现的常量名（`historyLockWait` / `historyLockPoll`）与预期不同，或它们只定义在 Unix 文件里
  （那样 Windows 文件拿不到，需要把它们挪到公共文件 —— 那是 scope 外，先报告）。
- `windows` 包里找不到对应的错误常量或 `LockFileEx` 签名与预期不符。
- `GOOS=windows CGO_ENABLED=0 go build ./pkg/agent` 因无关依赖失败（源文件注释里已记录过这一现象）：
  照实写进报告，改为「只做 gofmt + 人工逐行复读」，**不要**为此改依赖或加构建标签。
- 发现 Windows 上还有别的账本路径依赖「不压缩」这个事实（例如有注释或测试断言账本永不压缩）。

## Maintenance notes

- Windows 上 `LockFileEx` 是强制锁（不像 flock 是咨询锁），同进程内重复开同一锁文件会自锁 ——
  `acquireHistoryLock` 因此不能在同一进程里嵌套调用；若将来 `AppendHistory` 与 `CompactHistory`
  在同一路径上嵌套，必须先拆开。
- 评审重点：`release` 是否同时解锁与关文件；超时返回的是 `errHistoryLockBusy` 而不是 unsupported。
- 未验证：Windows 真机跑通前的状态仍以 CI 为准（本次改动会进 `windows-tests` 的非阻塞任务）。

## Implementation record

- **Verdict**: APPROVE, zero revision rounds (advisor review, 2026-12-25).
- **Executor**: `qkey/kmodel_latest@default`, isolated worktree
  `.worktrees/576-windows-subagent-ledger-lock`, branch
  `576-windows-subagent-ledger-lock` from `26983161`, one commit `c5a35f7c`;
  3 files, +43/−55. Landed on `dev` by `git merge --ff-only`
  (`26983161..c5a35f7c`); worktree and branch removed; not pushed.
- **Checks re-run by the reviewer in the worktree**: `gofmt -l cmd pkg third_party plugins`
  no output · `CGO_ENABLED=1 go vet -tags fts5 ./pkg/agent` exit 0 ·
  `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/agent -count=1`
  ok · `grep -rn errHistoryLockUnsupported pkg` no output ·
  `grep -n 'runtime.GOOS == "windows"' pkg/agent/subagent_history_test.go` no output ·
  `golang.org/x/sys@v0.49.0/windows` carries `ERROR_LOCK_VIOLATION` (33),
  `ERROR_IO_PENDING` (997), `LockFileEx` and `UnlockFileEx` with the signatures
  this file calls. Re-run on the main tree after the merge: gofmt/vet/pkg/agent ok.
- **Documented deviation, accepted**: `pkg/agent/subagent_history.go` was edited
  (the `errHistoryLockUnsupported` var and its comment deleted) although the
  Scope block lists that file as out of scope — Step 3 and the Done criteria
  explicitly require the removal there, and the out-of-scope line is about the
  compaction algorithm, which is untouched.
- **Windows verification gap (as planned)**: this machine is darwin/arm64.
  `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./pkg/agent` fails on the
  unrelated `github.com/daulet/tokenizers` dependency (STOP 3), so the new file
  was compiler-verified in a throwaway module outside the repo against the real
  `x/sys/windows` tag. On a Windows host run
  `go test -tags fts5 ./pkg/agent -run 'History|Ledger' -count=1`.
- **Judgment call**: `ERROR_IO_PENDING` is accepted alongside
  `ERROR_LOCK_VIOLATION` as the conflict error, mirroring the Unix side's
  `EWOULDBLOCK`/`EAGAIN` pair.
