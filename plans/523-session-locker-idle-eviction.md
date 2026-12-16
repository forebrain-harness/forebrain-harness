# 523 — session.Locker 引用计数 eviction（最后一个持有者/等待者离开即删）

> **Executor instructions**：先提交 failing-first 测试，再改实现。必须完成 H/W/N 确定性交错与 race；不得用定时 sweeper、idle DB 谓词或生产计数 API 替代本设计。完成后由 reviewer 更新索引。

## Status

- **Priority**: P1 · **Effort**: S · **Risk**: MED
- **Category**: bug（长期在线内存增长）
- **Planned at**: dev `669681ee`，2026-12-16
- **Depends on**: 无
- **被依赖关系**: 522 若使用任何 session.Locker 实例会自动受益；522 的执行状态生命周期不属于本计划。
- **Worktree**: `.worktrees/exec-523-locker-eviction`，从执行时 dev tip 创建。

## Why / 已复现缺陷

当前 `pkg/session/lock.go`：

```go
type Locker struct {
    mu    sync.Mutex
    locks map[string]chan struct{}
}
```

`Lock` get-or-create 后返回 token，release 只执行 `ch <- struct{}{}`，全文没有 delete。临时 overlay failing test 在当前基线实测：

```text
released session lock retained: present=true entries=1
```

gateway、app-server/VS Code、TUI 共用该类型；长期 transient 会话会单调积累 map entry。目标是在最后持有者/等待者离开、refs=0 时立即删除，而不是定期清扫。

## Current semantics that must not change

- `Lock(ctx,id) (release func(), err error)` 公共签名不变。
- 同 session capacity-1 串行，不同 session 可并行。
- release 幂等；锁非重入。
- 等待时 ctx 可取消；取消路径不取得 token，也不留下引用。
- 不在锁内读 DB，不给 gateway/TUI/VS Code 增加 surface 接线。

## Design

将 map value 改为 `*lockEntry`：

```go
type lockEntry struct {
    ch   chan struct{} // capacity 1
    refs int           // 持有者 + 已注册等待者；只在 Locker.mu 内读写
}
```

公共 `Lock` 调用包内私有 `lock(ctx,id,beforeWait)`；`beforeWait` 仅供同包确定性测试，生产调用传 nil：

1. 校验 locker/id/context。
2. 持 `l.mu` get-or-create entry，**在解锁前 refs++**，保存 entry 指针。
3. 解锁后调用测试 hook（非 nil 时），再 `select <-entry.ch / <-ctx.Done()`。
4. ctx 取消：持 mu refs--；若 refs==0 且 map 当前仍指向该 entry，delete；返回 `context.Cause(ctx)`。
5. 成功取得 token：返回 `sync.Once` release。release 先归还该 entry 的 token，再持 mu refs--；refs==0 且 map 仍指向该 entry 时 delete。

`map[id]==entry` 检查确保旧 entry 的延迟清理不会误删新 entry。正常 delete 只可能发生在 refs==0，因此没有旧持有者/等待者仍指向已删 entry。

### 为什么 H/W/N 交错安全

- H 持有时 refs=1；W 在 receive 前已 refs++，所以 H release 后 refs 仍为 1，不能删 E。
- N 只能继续使用 E 并 refs++，或等 refs 真正归零后创建新 entry；不可能在 W 仍引用 E 时让 map 指向新 entry。
- W/N 都从同一 capacity-1 channel 取 token，临界区不重叠。
- ctx 取消只减少自己的 refs，不发送 token；release 的 once 防止重复归还。

## Scope

仅：

- `pkg/session/lock.go`
- `pkg/session/lock_test.go`
- `plans/README.md`（仅 reviewer）

不改：522 的 turn 状态、TUI/gateway Foreground 接线、runner pool、run queue、任何 sweeper/idle 谓词/生产观测接口。

## Commands

```bash
export PATH=/usr/local/go/bin:$PATH
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/session -run 'TestLocker' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/session -run 'TestLocker' -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/session ./pkg/gateway ./pkg/tui ./pkg/process ./pkg/architecture -count=1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/session ./pkg/gateway ./pkg/tui ./pkg/process
gofmt -l pkg/session
```

预期：新增测试通过后 exit 0；vet 含 copylocks 检查；gofmt 无输出。

## Steps

1. **Drift/基线**：从 dev tip 建 worktree；`git diff 669681ee -- pkg/session/lock.go pkg/session/lock_test.go`。若 current-state 摘录不匹配，STOP。跑基线 TestLocker。
2. **先写 eviction 红测**：
   - 单会话 Lock→release 后 map 不含该 id；N 个 transient 会话全部 release 后 `len(l.locks)==0`。
   - A 持有、B 等待：A release 不删，B 取得并 release 后删除；临界区不重叠。
   - 等待者 ctx 取消：必须由另一个 holder 先占住 token，再取消 waiter；断言 refs 回退、不取 token、最终删除。
   - 当前实现运行 eviction 测试必须 FAIL，记录输出后才进入实现。
3. **实现 lockEntry/refs**：公共 API 不变；跑步骤 2 转绿。
4. **H/W/N 确定性反证**：用 `beforeWait` 固定顺序：H 持有 E → W refs++ 后暂停 → H release（不得删除）→ N 对同 id Lock 并持有 → 放行 W → 断言 W/N 临界区不重叠 → 全部 release 后 map 删除。分别验证正确实现绿、把 refs++ 移到 mu 解锁后时红。
5. **压力与回归**：并发多 session Lock/release/cancel，`-race`；跑完整 Commands。不得新增生产计数/日志钩子来读取私有 map。
6. **红/绿检查**：release 去掉 refs--/delete 时步骤 2 红；refs++ 移出 mu 时步骤 4 红；恢复全绿。

## Done criteria

- [ ] Commands 全部 exit 0，TestLocker race 通过。
- [ ] eviction 测试在当前基线红、实现后绿；N-session 回收有断言。
- [ ] H/W/N 测试覆盖“若旧 entry 被提前删则 W/N 双持”的真实 mutant，不靠 sleep。
- [ ] refs 只在 mu 内读写；ctx-cancel、release once、map pointer guard 均有测试。
- [ ] 公共 Lock 签名/语义不变；无 sweeper、DB idle 谓词、surface 接线或生产计数 API。
- [ ] diff 仅 `pkg/session/lock.go` 与 `lock_test.go`（索引由 reviewer 维护）。

## STOP conditions

- 需要改公共签名、允许重入或改变跨 session 并发才能通过。
- H/W/N 无法用私有 hook 确定性构造，或 race 暴露当前设计无法修正的双持。
- gateway/TUI 既有 Foreground 测试回归；不得放宽旧断言。

## Maintenance

- 本计划只回收 Locker entry，不负责 522 的 turnStates、input runtime、planReviewCancel 或 tuiTurnRunID；这些必须由各自生命周期清理。
- 不为“真机看 l.locks”新增导出字段；包内回收测试 + gateway/TUI 集成回归就是验收证据。
- 将来若改用其它锁实现，保留 H/W/N、取消与 N-session 测试作为兼容合同。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-16；零修订轮；评审方在 worktree 复跑全部 done 判据并读完整个 diff 与新增测试）。
- **Worktree**：`.worktrees/exec-523-locker-eviction`，分支 `exec-523-locker-eviction`，基线 `421b1c5e`（`git diff 669681ee -- pkg/session/lock.go pkg/session/lock_test.go` 为空，in-scope 内容相对 planned-at 零漂移），提交 `4e29c499`（failing-first 红测）与 `f73c232a`（`lockEntry{ch,refs}` + `releaseRef` 实现与测试），**未 push**。
- **范围**：仅 `pkg/session/lock.go`（+56/−9）与 `pkg/session/lock_test.go`（+445），`git status --porcelain` 空（worktree 的 `third_party/` 软链与 `pkg/gateway/dist` 产物是 gitignored 接线）。
- **评审方复跑的 done 判据（worktree 内，HEAD `f73c232a`）**：
  - `go test -tags fts5 ./pkg/session -run 'TestLocker' -count=1` → ok（0.544s）。
  - `go test -tags fts5 -race ./pkg/session -run 'TestLocker' -count=1` → ok（1.585s）。
  - `go test -tags fts5 ./pkg/session ./pkg/gateway ./pkg/tui ./pkg/process ./pkg/architecture -count=1` → 五包全 ok（gateway 12s、tui 233s、process 239s、architecture 3s）。
  - `go vet -tags fts5 ./pkg/session ./pkg/gateway ./pkg/tui ./pkg/process` → exit 0；`gofmt -l pkg/session` 空。
  - 红/绿独立复核：把 `lock.go` 换回基线 `421b1c5e`（保留新测试）→ 因新测试引用包内 `lockEntry`/`refs`/`releaseRef` 编译失败（FAIL）；恢复后全绿。执行器记录的红测断言输出（`released session lock retained: present=true entries=1`、`entries=64`/`32` 等 5 条）与实现后绿一致。
- **测试审计**：新增覆盖单会话释放即删、64 个 transient 会话、32 并发 transient、A 持有 B 等待（释放前不删/临界区不重叠）、holder 占 token 时 ctx 取消（refs 回退到 1、不取 token、最终删除）、`beforeWait` 确定性 H/W/N 交错（H release 不删 E、N 复用同一 E、W 排队不与 N 重叠、全释放后 map 空）、release 幂等、`map[id]==entry` 指针守卫、16×8 并发压力 `-race`。`refs` 读写全部在 `l.mu` 内；公共 `Lock` 签名未变；无 sweeper/DB 谓词/生产观测 API。
- **合并**：`git merge --ff-only exec-523-locker-eviction` 落 dev `f73c232a`（`421b1c5e..f73c232a`，2 文件 +492/−9）；worktree 与同名分支删除，未 push。
