# Plan 481: Notifier 退订真正移除订阅槽并删空键，chat socket 在所有退出路径兜底退订 `unsubWS`

- **Generated and delivered by**: qoqo/Kimi-K3.2-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. Do NOT update `plans/README.md` or this plan file:
> both are **advisor-owned** (a reviewer dispatched you and maintains the index).
>
> **执行顺序与机器块约定**：严格按 `drift` 代码块 → `bootstrap` 代码块 → Step 0（基线）→
> Step 1（`group=s1`）→ Step 2（`group=s2`）→ Step 3（`group=s3`）→ Step 4（提交前全套绿门）→
> Step 5（唯一一次提交）→ `## Done criteria`（提交后运行）执行。
> 文中的 `<!-- BEGIN EDIT ... -->` 是机器可读补丁块：每块给出 `Find:` 与 `Replace with:` 两段代码。
> 用普通文件编辑工具按 `group` 顺序（先组内顺序）应用即可，**不需要 Python**；
> 每次替换前核实目标文件中 `Find` 内容**恰好出现 1 次**（`strings.Count == 1`），
> 且只替换这一次、逐字替换为 `Replace with:` 代码块内容，再跑该组紧跟的 **Verify** 块。
> 所有 `Verify` 块以 ```` ```bash ```` 独立成段、都是自包含 POSIX `/bin/sh` 脚本（自带环境变量与临时目录清理），
> 可直接整段交给 `sh` 执行；期望输出以各块打印的 `*_OK` 行与退出码 `0` 为准。
>
> **重要纪律**：
> - Step 1 的两层预修复 RED 与 Step 2 的「event 已绿、gateway ws 测试仍红」都是**刻意的工作区中间态**。
>   在 Step 4 全部转绿之前**绝不 `git commit`**；绝不使用 `git stash`、`git reset`、`git checkout -- <file>`、
>   `git clean`、`go clean -cache`；绝不 `push`、不合并进用户分支。
> - 绝不动 `pkg/session/` 下任何文件（Locker 已由 plan 523 修好，owner 2026-12-30 裁决 Option 1 把 Locker 移出 481）。
> - 绝不新建 `*_test.go` 文件（架构测试 `TestTestFilesCorrespondToProductionFiles` 要求测试文件对应生产文件）；
>   绝不修改 `Notifier` 任何公开方法签名、`pending`/`Drain` 语义或给 `pending` 加上限。
>
> **Drift check (run first)**：先跑下面 `## Drift check` 一节的代码块。期望退出码 `0`、打印
> `START_BASE=<40 位小写 hex>` 与 `DRIFT_OK`。**记下这个 `START_BASE` 值**：提交后 Done 块顶部的
> `BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'` 要把它逐字粘贴进去替换占位符。

## Drift check

本块只跑 `git`/`grep`/`wc`（不跑 `go test`），必须在 `bootstrap` 之前、任何编辑之前执行。
`002ae1f2` 是本轮复核基线，`80d33f903105b9fcae969b0894229a4426fba302` 是刷新时 `dev` HEAD，
两者（以及 dry-run 基线 `b46f4aaff748f4a841d09f2608c4867157197ad1`）在本计划 4 个文件上的 blob 完全相同。
若你开工时 `dev` 已因更早的串行计划前进、但这 4 个文件自 `002ae1f2` 起仍未变，本块照样通过并打印你实际的 `START_BASE`。

```bash
# plan481: drift
set -eu
FILES="pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go"
git ls-files --error-unmatch $FILES >/dev/null
git merge-base --is-ancestor 002ae1f22d7a488e944b4d78c701adefac55974b HEAD
test -z "$(git diff 002ae1f22d7a488e944b4d78c701adefac55974b -- $FILES)"
test -z "$(git diff 002ae1f22d7a488e944b4d78c701adefac55974b 80d33f903105b9fcae969b0894229a4426fba302 -- $FILES)"
test -z "$(git status --porcelain -- $FILES)"
test "$(grep -c 'subs    map\[string\]\[\]NotifyHandler' pkg/event/notify.go || true)" = "1"
test "$(grep -c 'list\[idx\] = nil' pkg/event/notify.go || true)" = "1"
test "$(wc -l < pkg/event/notify.go | tr -d ' ')" = "95"
test "$(grep -c 'if unsubWS != nil {' pkg/gateway/server.go || true)" = "3"
test "$(grep -cF 'unsubWS()' pkg/gateway/server.go || true)" = "3"
test "$(grep -c '^func TestChatSocketUnsubscribesNotifierOnErrorExit' pkg/gateway/server_test.go || true)" = "0"
test "$(grep -c '^func TestUnsubscribe' pkg/event/notify_test.go || true)" = "0"
test "$(grep -c '^func Test' pkg/event/notify_test.go || true)" = "13"
test "$(grep -c '^func TestLocker' pkg/session/lock_test.go || true)" = "12"
test "$(grep -rn 'Notifier{' --include='*.go' . | wc -l | tr -d ' ')" = "1"
echo "START_BASE=$(git rev-parse HEAD)"
echo "DRIFT_OK"
```

## Status

- **Priority**: P2（不是立即崩溃，是长跑 gateway 的慢漏 + 丢事件：会话订阅切片只增不减；
  chat socket 异常退出后非 nil handler 挂在死队列上，后续事件既在死队列里无限堆积，又绕过 `pending` 导致重连 `Drain` 取不到）
- **Effort**: M（跨 `pkg/event` 与 `pkg/gateway` 共 4 个文件；`Notifier` 换内部表示 + chat socket 补一条生命周期 `defer` + 4 个新测试 + 全量/race/架构门禁）
- **Risk**: MED（`Notifier` 是 gateway 事件推送通道，改错的症状是「页面收不到通知」；
  靠 `pkg/event` 既有 13 个契约测试 + 全包 61 个顶层测试与 `-race`、`pkg/gateway` 全量、`pkg/architecture` 全量兜住）
- **Depends on**:
  - **代码前置**：`pkg/session` 的 Locker 修复已由 plan 523（`plans/523-session-locker-idle-eviction.md`，提交 `4e29c499` + `f73c232a`，`plans/README.md` 标 DONE/APPROVE）落地。owner 于 **2026-12-30 裁决 Option 1**：本计划只做 `Notifier` 订阅生命周期 + `serveChatSocket` 的 `unsubWS` `defer` 兜底（含各自测试），Locker 移出范围、`pkg/session` 零改动。对未完成的其它计划无代码依赖。
  - **批次串行位置**：排在串行批次的 `567`/`568`（已合入 dev `80d33f90`）以及 `570`、`573`、`476`、`478`、`479`、`480` 之后执行，**需冷评审门禁（cold review gate）**。已逐一核对这些前置计划的范围文件，与本计划 4 个文件全部不相交：
    - `570`：`pkg/channel/slack.go`、`pkg/channel/channel.go`、`pkg/config/channels.go`（及测试）；
    - `573`：`pkg/gateway/controlplane.go`/`controlplane_test.go`、`pkg/telemetry/redact.go`/`redact_test.go`（可选 `http_server.go` 测试配套）；
    - `476`：`pkg/run/subagent.go`、`pkg/run/subagent_report.go` 族；
    - `478`：`pkg/tool/registry.go`、`pkg/tool/session_tools.go`、`pkg/run/runner.go` 族；
    - `479`：`pkg/run/supervisor.go`、`pkg/run/subagent.go`、`pkg/gateway/run_control.go` 族（不是 `server.go`）；
    - `480`：`pkg/turn/scheduler.go`、`pkg/turn/events.go` 族。
- **Category**: bug（`Bugfix（event/gateway）`）
- **Planned at**: 原始基线 commit `10a49b81`（dev），2026-12-10。
- **Refreshed at**: commit `80d33f903105b9fcae969b0894229a4426fba302`（dev），2026-12-30（范围收窄与基线重核对日；下文外部行号均指 `002ae1f2`/`80d33f90`，已实测一致）。`Locker` 旧稿内容已于本次刷新全部移除。

## Why this matters

本计划修的是同一个订阅生命周期问题的两层缺陷（owner 2026-12-30 Option 1 裁决合并修）：

### 1. `pkg/event/notify.go`：退订只把槽位置 nil，不删槽也不删空 key

当前 `pkg/event/notify.go`（全 95 行）的 `Notifier`（`:9-13`）：

```go
type Notifier struct {
	mu      sync.RWMutex
	subs    map[string][]NotifyHandler
	pending map[string][]TaskEvent
}
```

`Subscribe`（`:22-39`）把 handler 直接 append 进切片并捕获下标 `idx`；返回的退订闭包只做 `list[idx] = nil`：

```go
func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func() {
	if n == nil || sessionID == "" || h == nil {
		return func() {}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.subs[sessionID] = append(n.subs[sessionID], h)
	idx := len(n.subs[sessionID]) - 1
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		list := n.subs[sessionID]
		if idx < len(list) {
			list[idx] = nil
			n.subs[sessionID] = list
		}
	}
}
```

每次 ws 绑定会话（`pkg/gateway/server.go:2078` 与 `:2443`）都 `Subscribe` 一次；每次换绑或正常断连退订只留一个 nil 槽，
切片长度与该 `sessionID` 的 map key 永远保留。100 次订阅/退订后 `len(n.subs["churn"])` 就是 100。
`Publish`（`:48`）每次拷贝整段切片（含全部 nil 再逐个判空），`PublishAll`（`:86-88`，由 `pkg/gateway/agents_api.go:246` 调用）遍历**所有历史会话 key 的所有 nil 槽**。

**为什么不能简单按下标删**：Go 的 `func` 值不可比较，不能靠 `h ==` 找回自己的槽；而捕获下标 `idx` 做 `list[:idx]`/`list[idx+1:]` 切片删除，
会让排在它后面的所有订阅闭包手里的旧 `idx` 失效（退订 B 时把已移位的 C 删掉）。所以给每次订阅一个可比较的指针身份 `*notifySub`：
`sub := &notifySub{h: h}` 每次 `Subscribe` 都是独立堆分配（结构体非零大小，指针必不相同），闭包按 `s == sub` 找到本次订阅的位置删除，
与同 handler 订阅多次（`TestConcurrentSubscribePublish` 订阅 100 次同一 handler）天然兼容，且不依赖失效下标。

### 2. `pkg/gateway/server.go`：`serveChatSocket` 漏了 `unsubWS` 的 `defer`，部分退出路径泄漏**非 nil** 订阅

`serveChatSocket`（`server.go:1443`）在 `:1484` 声明 `var unsubWS func()`。同函数里：

- `unsubMCPStatus` 有 nil-safe `defer`（`:1506-1510`），`unsubPeerTree` 也有（`:1547-1551`）；
- **唯独 `unsubWS` 没有 `defer`**，只有三处显式调用：`<-readErrors` 普通断连分支（`:1995-1997`）与两处换绑前（`:2074-2076`、`:2439-2441`）；
- 因此至少三条不调 `unsubWS()` 就直接 `return` 的退出路径会漏退订：
  - `bind_session` 背压 resync 关闭（`:2057` `return`，前提是本 socket 之前已订阅）；
  - `resume_connection` 背压 resync 关闭（`:2123` `return`，前提是 `unsubWS != nil`）；
  - **`start_run` 的 `resolveExplicitSkillSelection` 报错 `run_error` 退出（`:2478` 写 `run_error`、`:2479` `return`）**——单帧即可稳定触发，本计划测试就打这条。

漏退订的代价比 nil 槽严重：留下的 handler **非 nil**，闭包捕获这条死 socket 的 `notifQ`。
`serveChatSocket` 返回后 `notifCancel()`（`:1453` defer）停掉队列 pump，但 `event.Queue.Push`（`pkg/event/notifyq.go:50-58`）
仍然每次把事件 append 进 `q.buf` 且再无人消费——之后每个会话通知都在死队列里无限堆积，并被 `n.subs[sid]` 的闭包钉在内存里。
同时 `Publish` 见到非 nil handler 就判 `delivered = true`（`:50-56`），事件**不再进入 `pending`**：
重连客户端在 `:2087`/`:2447` 调 `Drain(sid)` 拿不到这些事件——尽管 `:2057`/`:2123` 刚用 `CloseTryAgainLater("reconnect with cursor")` 叫客户端重连。

只改 `Notifier`（Step 2）**治不了第 2 条**：非 nil handler 旧实现不会置 nil，新实现也只会等闭包被调才删；必须给 `server.go` 补 `defer`（Step 3）。
反过来只加 `server.go` 的 `defer` 也不做 Step 2 的话，`ws` 泄漏能好，但 nil 槽只增不减仍在。两层各自独立承重，测试编排会分别证明。

### 明确不在范围内：`Notifier.pending` 的无界增长（产品取舍）

`Publish` 在一个会话没有任何活跃订阅者时把事件堆进 `pending`（`:57-59`），只有 `Drain`（`:69-78`）删 key。
**本计划不给它加上限、不加 TTL、不改 `Drain` 语义**，因为无损是明确的产品取舍：

- `event.Queue.Push` 文档（`pkg/event/notifyq.go:50-51`）写明「never blocks on the consumer and never drops item」；
- `server.go:2079-2085` 的注释把 `Notifier.pending` 定位为这条无损推送链的兜底（丢掉 send 就永远丢事件、不再进 `pending`）。

见 Maintenance notes。`pending` 的每一行代码本计划都**逐字不动**（Done 有 `pending` 零 diff 行断言）。

## Current state（已逐行在 `002ae1f2` / `80d33f90` 核对）

### `pkg/event/notify.go` 既有契约与签名（全部不能变）

- 公开签名（**与 BASE 完全一致，本计划零签名改动**）：
  - `func NewNotifier() *Notifier`
  - `func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func()` —— **BASE 上已经返回 `func()`**，本计划不改签名，只改闭包内部实现，因此 `notify.go` 的 `^func ` 行 diff 必须为空（Done 断言）。
  - `func (n *Notifier) Publish(sessionID string, event TaskEvent)` —— **无返回值**（`delivered` 是函数内局部变量，不返回给调用方）。
  - `func (n *Notifier) Drain(sessionID string) []TaskEvent`
  - `func (n *Notifier) PublishAll(event TaskEvent)`
- `notify_test.go`（337 行，`package event`，imports 仅 `sync`、`testing`）既有 13 个测试的契约：

| 测试 | 行 | 钉住的性质 |
|---|---|---|
| `TestNewNotifier` | `:8-19` | `n.subs != nil`、`n.pending != nil` —— **字段名 `subs`/`pending` 不能改**，`NewNotifier` 两个 map 都初始化 |
| `TestSubscribeAndPublish` | `:21-68` | 订阅后收到；退订后不再收到 |
| `TestSubscribeNilHandler` | `:70-78` | nil handler 返回 no-op 闭包，调用不 panic、不进 `subs` |
| `TestSubscribeEmptySessionID` | `:80-86` | 空 sessionID 返回 no-op 闭包 |
| `TestPublishToNonExistentSession` | `:88-95` | 向无订阅者的会话 Publish 不 panic（进 `pending`） |
| `TestDrainPendingEvents` | `:97-127` | `pending` 保序；`Drain` 后清空 key，再 `Drain` 为空 |
| `TestDrainNonExistentSession` | `:129-135` | `Drain` 不存在的会话返回空 |
| `TestPublishDeliversToAllSubscribers` | `:137-168` | 同会话多订阅者都收到 |
| `TestPublishAll` | `:170-196` | 跨会话广播都收到 |
| `TestNilNotifierPublish` | `:198-204` | `(*Notifier)(nil)` 上方法不 panic |
| `TestMultipleSubscribeSameSession` | `:206-243` | **投递顺序 == 订阅顺序**（`:228` 断言 `len(order)==2` 且 `order[0]=="h1"`、`order[1]=="h2"`；先 `u1()` 再 `u2()` 都退干净） |
| `TestPendingThenSubscribe` | `:245-281` | 订阅前事件留 `pending`，`Subscribe` 本身不自动投递/清空 `pending`，订阅后新事件直投 |
| `TestConcurrentSubscribePublish` | `:283-320` | **同一 handler 订阅 100 次每次 Publish 投递 100 次**（100 个独立 `&notifySub{}` 指针，50 并发 Publish 共 5000 次） |

另有两个 Benchmark（`BenchmarkSubscribe` `:322-328`、`BenchmarkPublish` `:330-337`，默认测试运行不执行）保持逐字不动。
`pkg/event` 全包共有 **14 个 `_test.go` 文件、58 个既有顶层 `Test` 函数**（`notify_test.go` 13 个 + 其余 13 个文件 45 个），加本计划 3 个新测试后共 **61** 个顶层测试。

### 锁、回调可重入与「退订 vs 在途投递」契约（既有语义，必须保持）

- `Publish`（旧 `:45-66`）在 `n.mu.Lock()` 内拷贝快照，`:60` `n.mu.Unlock()` **之后**才逐个调 handler；`PublishAll` 同理（`RLock` 收集、`RUnlock` 后调用）。
  新实现保持**先解锁再调 handler**：handler 内部重入 `Subscribe`/`Publish`/`PublishAll`/`Drain`/自己的 `unsub()` 都不会死锁。
  绝不可为了「退订后立即停调」把 handler 调用挪进锁内（会死锁）。
- 由此带来既有契约：`unsub()` 返回**之后**，一个在 `unsub()` 拿锁前已拷贝完快照的在途 `Publish`/`PublishAll` 仍可能调用该 handler 一次。
  这不是本计划引入的变化；gateway 的 handler 只做 `notifQ.Push(evt)`（goroutine-safe 且不阻塞），对该语义安全。
- `Subscribe` 里把旧 `n.mu.Lock()` + `defer n.mu.Unlock()` 换成 `n.mu.Lock()` + append 后显式 `n.mu.Unlock()`：锁内只有一行 append、无 `return`、无用户代码，语义完全等价。
- `sync.Once` 的真实理由（纠正原稿错误说法）：
  1. 首次执行后，重复调用走 `sync.Once` 的原子快速路径，不再抢 `n.mu`、不再扫切片；
  2. 调用方同时 `defer unsub()` 与显式 `unsub()` 时无条件幂等——**本计划给 `server.go` 加 `defer` 后这就是真实路径**：
     `<-readErrors` 分支 `:1996` 显式调一次 `unsubWS()`，`return` 时 `defer` 又对同一闭包调一次。
  注意：「按指针查找 `s == sub` 找不到就不动切片」的代码即使没有 `once.Do`，第二次调用也不会误删邻居；
  `TestUnsubscribeIsIdempotent` 抓的是**朴素按捕获下标切片删除**的 bug（`unsubGone` 在下标 0，第二次按下标删会删掉补位到 0 的 `kept`）。测试注释如实写这一点。
- 删除元素时同时清底层数组尾槽：
  `copy(list[i:], list[i+1:])` → `list[len(list)-1] = nil` → `list = list[:len(list)-1]`。
  相比 `append(list[:i], list[i+1:]...)` 多 2 行，但不在底层数组 `newLen` 位置留下重复的 `*notifySub` 指针——
  即使某会话历史峰值并发订阅很高、当前只剩 1 个订阅，退掉的订阅闭包也不会残留在 backing array 尾部被引用。
  只用内建 `copy` 与切片操作，**不引入 `slices` 等新 import**（保持 `notify.go` 只 import `sync`）。
- 最后一个订阅被移除后 `if len(list) == 0 { delete(n.subs, sessionID); return }`：key 不再残留，`PublishAll` 不再遍历它，
  `Publish` 查不到 handler 时 `len(handlers) == 0` → 事件进 `pending`（与旧实现「全 nil → `delivered=false` → 进 `pending`」行为等价）。

### `Notifier` 构造与外部消费者核查（均已在当前树实跑）

- `grep -rn 'Notifier{' --include='*.go' .` **全仓只有 1 处命中**：`./pkg/event/notify.go:16`（`NewNotifier` 里的 `return &Notifier{...}`）。
  没有任何 `&Notifier{}` 字面量调用方（生产和测试都走 `NewNotifier()`），因此改 `subs` 元素类型**不存在 nil map 写入 panic 风险**，
  也不需要加「懒初始化 map」防御代码（owner 规则：不为不可达状态写防御代码）。
- 外部消费者全部在 `pkg/gateway`（`package event` 外的代码碰不到小写 `subs`/`pending` 字段）：
  - `pkg/gateway/server.go:63`（字段 `*event.Notifier`），`:2078`/`:2087` 与 `:2443`/`:2447`（`Subscribe`+`Drain`，外层有 `s.Notifier != nil` 守卫）；
  - `pkg/gateway/agents_api.go:246`（`PublishAll`，`:242` nil 守卫）；
  - `pkg/gateway/api_extra_skills.go:556`/`:587`/`:615`（`Publish`，各有 nil 守卫；plan 534 已从 `api_extra.go` 拆出）；
  - `pkg/gateway/serve_run.go:105`（`event.NewNotifier()` 接线）；
  - `pkg/gateway/server_test.go:254`（`event.NewNotifier()`）等测试。
  `pkg/tui`/`pkg/turn`/`pkg/process` 不消费 `event.Notifier`（原稿把它们列进消费者门禁全是因为旧 Part B `Locker`，收窄后不需要跑那三个大包）。

### `pkg/gateway/server.go` 现状与 `defer` LIFO 顺序证据

`serveChatSocket` 开头的 defer 注册顺序（行号已在当前 `server.go` 实测）：

1. `:1445` `defer c.Close()` —— **第 1 个注册 ⇒ LIFO 下最后一个执行**；
2. `:1453` `defer notifCancel()`；
3. `:1482` `defer runEvtSub.Close()`；
4. `:1483-1484` `var wsSid string` / `var unsubWS func()` —— 本计划新 `defer` 紧跟 `:1484` 插入（第 4 个 defer 注册）；
5. `:1506-1510` `defer func() { if unsubMCPStatus != nil { unsubMCPStatus() } }()`；
6. `:1547-1551` `defer func() { if unsubPeerTree != nil { unsubPeerTree() } }()`；
7. 后续还有 `:1603` `defer close(doneCh)`、`:1622-1626` 的 `runEventCancel` defer、以及非 stdio 时 `:1783` 的 `defer relay.stop()`。

**LIFO 结论（本测试无 sleep、无轮询的关键）**：新加的 `unsubWS` `defer` 比 `:1445` 的 `defer c.Close()` **后注册**，
所以函数返回时**先执行 `unsubWS()`、最后才执行 `c.Close()`**。
客户端在读到 `run_error` 后继续读直到拿到非 nil 读取错误（EOF / close / unexpected EOF，均由服务端关闭连接触发），
这一刻服务端 `c.Close()` 已经执行 ⇒ 排在前面的所有 defer（包括 `unsubWS()`）**已经全部执行完毕**。
因此客户端紧接着调 `s.Notifier.Publish` + `s.Notifier.Drain` 是 100% happens-before，不需要任何 `time.Sleep` 或条件轮询。

闭包写法 `defer func() { if unsubWS != nil { unsubWS() } }()` **在 return 时读取变量 `unsubWS` 的当前值**（不是注册 defer 那一刻的值），
所以换绑后变量被重新赋给新闭包，函数退出时退订的是**最新**绑定的那个订阅。这与同函数 `unsubMCPStatus`/`unsubPeerTree` 的 nil-safe `defer` 写法一致。
在 `<-readErrors` 正常断连路径（`:1996` 已显式 `unsubWS()`）上 defer 会第二次调用同一闭包：
新 `Notifier` 里 `sync.Once` 使第二次成为无锁快速路径 no-op；即便在**旧 `notify.go`** 上，第二次只是幂等地把同一个 nil 槽再写一次 nil，也安全。

### 测试触发的 `run_error` 出口为什么精确落在 `:2479`（不会提前从别的分支退出）

`TestChatSocketUnsubscribesNotifierOnErrorExit` 在 `httptest.NewServer` 里升级 websocket 后直接调用生产函数
`s.serveChatSocket(r.Context(), c, wsConnOptions{stdio: true})`：

- 选 `wsConnOptions{stdio: true}` 的原因：`stdio` 字段全生产代码只在 `server.go:1781` 的 `if !opts.stdio` 读一次（已 grep 核实），
  为 true 时只跳过 `newWSRelay`/`defer relay.stop()`；`opts.internal` 为 false 时 `:1775` 照常发 `connected` 首帧，`start_run` 照常允许。
  这样绕开 `HandleChatWS` 的 origin/token 检查与无关 relay 状态，不需要 LLM、fake provider 或 SQLite，直接用最小 `&Server{Home: t.TempDir(), Notifier: event.NewNotifier()}`。
- 客户端先读掉 `connected` 帧，然后只发一帧 `wsClientMsg`（字段名对照 `server.go:908-933`、`:935-953` 的 JSON struct tag：`op`、`request_id`、`session_id`、`message.content`、`message.skill_name`、`message.skill_path`）：
  `Op: "start_run"`、`RequestID: "run-1"`（`start_run` 在 `wsOpsRequireRequestID` 里，`ws_protocol.go:76-87`，必填）、
  `SessionID: sessionID`、`Message: wsClientMessage{Content: "hi", SkillName: "name-without-path"}`（`SkillPath` 省略即 `""`；
  JSON tag 在 `server.go:951` 是 `json:"skill_name,omitempty"`、`:952` 是 `json:"skill_path,omitempty"`）。
- 服务端路径逐环核对：
  - `validateWSClientMessage`（`ws_protocol.go:150`）：`ProtocolVersion` 留空按 legacy 放行（`:154-156`），`op`/`request_id`/`content` 全部合法；
  - `projectStore()`（`server.go:240`）在 `s.Env == nil` 时返回 nil，跳过 batch 分支；`s.Sessions == nil` 跳过 `:2370` 的 `Ensure`；
  - `parseSlashCommandWithOptions`（`:2395`）对非 `/` 开头文本走 `turn.ExecuteSlashCommand` → `executeSlash`（`pkg/turn/executor.go:41-45`）立即返回空 `Result{}`（`sc.Handled=false`、`sc.SkillName=""`、`sc.SkillPath=""`），不碰 LLM；
  - `:2436` 写出 `session_bound`（`canonicalRunEventsFromWS` 对 `session_bound` 返回 nil，不触发持久化）；`:2438` `sid != wsSid && s.Notifier != nil` 成立（`wsSid` 初始为 `""`），
    **在 `:2443` 完成 `s.Notifier.Subscribe` 并在 `:2447` `Drain`**；
  - `skillName`/`skillPath` 均为空进入 `:2472` 分支，`:2475` `m.Message.SkillName` 非空 → `:2476` 调 `resolveExplicitSkillSelection("name-without-path", "")`
    → `skills_download.go:603-608` 首行检查 `if name == "" || path == ""` 在 `:607` 立即返回 `errSkillSelectionIncomplete`
    （定义在 `:637`，`.Error()` 为 `"skill_name and skill_path must be given together"`，不触碰 `skillLifecycleService`）；
  - `:2478` 写出 `wsServerMsg{Op: "run_error", ..., Error: err.Error()}`，**:2479 `return`**（不是 `<-readErrors` 分支，不会走 `:1996` 的显式 `unsubWS()`）。
- 测试对 `run_error` 帧断言 `msg.Error == errSkillSelectionIncomplete.Error()`：若实现改动导致触发落到了别的退出路径，测试会在这一步直接失败并打印不匹配的错误文本，
  绝不会把「别的出口失败」误当成「本出口漏退订」的红。
- 之后测试调公开 API（不碰 `gateway` 包外不可见的 `n.subs`）：
  `s.Notifier.Publish(sessionID, event.TaskEvent{EventKind: event.EventStarted})` 再 `got := s.Notifier.Drain(sessionID)`：
  - **BASE（无 defer）**：泄漏的非 nil handler 仍在 `n.subs[sessionID]`，`Publish` 把事件推进死 `notifQ`（`delivered=true`），`pending` 为空 → `Drain` 返回 0 条 → `t.Fatalf` 报
    `event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1`。
  - **修复后**：`unsubWS` defer 已退订（旧 `notify.go` 置 nil、新 `notify.go` 删元素删 key），`Publish` 找不到活跃订阅者 → 事件进 `pending` → `Drain` 恰好返回这 1 条 `EventStarted`。

### 仓库约定与架构约束

- **不新增任何 import**（4 个文件都不改 import 块）：
  - `notify.go` 只用 `sync`（`sync.Once`、内建 `copy`）；
  - `notify_test.go` 只用已有的 `sync` 与 `testing`；
  - `server_test.go` 已 import `net/http`、`net/http/httptest`、`strings`、`testing`、`time`、`event`、`github.com/gorilla/websocket`、`github.com/stretchr/testify/require`（见 `:1-36`），新测试全部够用。
  因此 `event` 跨包 fan-out 不变（`fanOutBudgets["event"]` 为 `{current: 8, target: 8}`，`pkg/architecture/cache_test.go:198`），层规则不变（`event` Layer 2，不 import `state`/`tool`），
  `TestImportsAreGroupedStdlibFirst`（`cache_test.go:1409`）不受影响。
- **测试文件位置**：gateway 新测试必须放进已有的 `pkg/gateway/server_test.go`（`package gateway`），不能新建 `server_unsub_test.go`——
  `TestTestFilesCorrespondToProductionFiles`（`pkg/architecture/cache_test.go:1585`）强制测试文件与生产文件对应。另外 `grep '^func TestChatSocket'` 全包当前为 0，无重名。
- **不要跑 `scripts/package-graph.sh`**：它重写 `pkg/architecture/testdata/graph.json`。`TestGraphFixture`（`cache_test.go:1164`）只校验字段非负与边不重复、不对照实时 LOC，
  重生成只会引入无关 diff。也绝不跑 `make ui`（用主树已构建的 `pkg/gateway/dist` 拷贝）。

## Commands you will need

所有 `go` 命令都在 worktree 根目录、`bootstrap` 完成之后执行，并带 `PKG_CONFIG_PATH`、`CGO_ENABLED=1`、`-tags fts5` 与 scratch `FOREBRAIN_HOME`（各 `Verify` 代码块已自包含设置与清理，直接整块运行即可）。
含正则 `|` 或 shell 管道的命令刻意放在独立 `bash` 代码块里、不放进表格单元格。

| Purpose | Command | Expected on success |
|---------|---------|---------------------|
| 顶部 Drift 与内容锚 | 见 `## Drift check` 的 `# plan481: drift` 块 | exit 0，输出 `START_BASE=...` 与 `DRIFT_OK` |
| worktree cgo/embed 准备 | 见 Git workflow 的 `# plan481: bootstrap` 块 | exit 0，输出 `BOOTSTRAP_OK`，`git status --porcelain` 为空 |
| Step 0 干净基线 | 见 Step 0 四个 `# plan481: s0-*` 块 | 4 块均 exit 0，输出对应 `STEP0_*_BASELINE_OK` |
| 两层预修复 RED | 见 Step 1 Verify `# plan481: s1-red` 块 | exit 0，输出 `RED_VERIFY_OK ...`（两个 `go test` 各自 `rc=1` 行为红） |
| event 绿 + ws 仍红证明 | 见 Step 2 Verify 两个代码块 | `S2_EVENT_OK` 与 `S2_WS_STILL_RED_OK` |
| ws 转绿稳定 | 见 Step 3 Verify `# plan481: s3-ws-green` 块 | `S3_WS_GREEN_OK runs=5 pass=5 fail=0` |
| 提交前全套绿门 | 见 Step 4 六个 `# plan481: gate-*` 块 | 6 块全部 exit 0 并打印对应 `GATE_*_OK` |
| 单一提交 | 见 Step 5 `# plan481: commit` 块 | `scripts/check-commit-message.sh` 通过，输出 `COMMIT_OK` |
| 提交后 Done | 见 `## Done criteria` 四个代码块 | 填入 `BASE` 后全部 exit 0，打印 `DONE_STATIC_OK`、`DONE_TESTS_FAST_OK`、`DONE_TESTS_PACKAGES_OK ...`、`SCOPE_AND_COMMITS_OK` |

## Scope

**In scope**（只允许修改这四个文件）：

- `pkg/event/notify.go` —— `notifySub` 指针身份、`subs` 改为 `map[string][]*notifySub`、退订按指针查找压缩切片并清尾槽 + 删空 key + `sync.Once`、`Publish`/`PublishAll` 按 `s.h` 收集并在解锁后投递
- `pkg/event/notify_test.go` —— 文件末尾追加 3 个测试（既有 13 个测试与 2 个 benchmark 一行不改）
- `pkg/gateway/server.go` —— **仅在 `var unsubWS func()` 后插入一个 nil-safe `defer` 块**（共 +7/−0 行、恰好 1 个 hunk）
- `pkg/gateway/server_test.go` —— **仅在文件末尾追加 1 个测试函数** `TestChatSocketUnsubscribesNotifierOnErrorExit`（既有内容与 import 一行不改）

**Out of scope**（看着相关也一律不要碰，Done 会强制断言）：

- `pkg/session/lock.go`、`pkg/session/lock_test.go` 以及整个 `pkg/session/` 目录——Locker 已由 plan 523 修好（`map[string]*lockEntry` 引用计数、`releaseRef` 的 `l.locks[id] == entry` 守卫、12 个 `TestLocker` 测试）。
  把原 481 Part B 的旧 `lock.go`/`lock_test.go` 贴回去会删掉 `l.lock` 钩子和 `releaseRef`，直接导致现有测试编译失败并回退指针守卫。
- `Notifier.pending`、`Drain` 的任何行为，以及给 `pending` 加上限/TTL（产品取舍，见 Why 与 Maintenance notes）。
- `pkg/event/notifyq.go`（`Queue` 无损队列，另一组件另一契约）。
- 任何公开方法签名（`Subscribe`/`Publish`/`Drain`/`PublishAll`/`NewNotifier` 全部保持原签名）。
- 其它 `Notifier` 消费者文件：`pkg/gateway/agents_api.go`、`api_extra_skills.go`、`serve_run.go` 等一行不改。
- 新建任何 `*_test.go` 文件；修改 `pkg/architecture/` 下任何文件（含 `testdata/graph.json` 与 SQL 快照）。
- `plans/` 目录（含 `plans/README.md` 和本计划文件 `plans/481-notifier-subscriptions-and-locker-entries-are-forgotten.md`）与 `.git/` —— 由 advisor/reviewer 维护，executor 不修改、不 stage、不提交。

## Git workflow

- 在派发方为你创建的隔离 worktree 中工作（通常位于主 worktree 下的 `.worktrees/<short-kebab-name>`）；不要 push、不要合并进 `dev` 或用户分支、不要动主检出的未提交改动。
- **先 bootstrap worktree**（`third_party/libtokenizers`、`third_party/pdfium` 与 `pkg/gateway/dist` 的实际产物都被 gitignore，fresh worktree 里没有或只有 `.gitkeep`）：
  本块在主树 `MAIN` 下有真实平台目录的前提下建内层平台软链（只对 5 个指定平台名做 `[ ! -e ]` 守卫的 `ln -s`，绝不用 `ln -sfn` 盲链，绝不动 `third_party/silk`），并拷贝主树的 `dist` 产物。
  执行后 `git status --porcelain` 必须为空（所有软链与 dist 文件均被 gitignore，`.gitkeep` 内容一致）。
  **幂等**：本块可重复执行（第二次跑软链已存在被 `[ ! -e ]` 跳过，`dist` 重新拷贝后工作区仍干净）。

```bash
# plan481: bootstrap
set -eu
MAIN="/Users/doudou/workspace/unionj-cloud/forebrain-harness"
for sub in libtokenizers pdfium; do
  test -d "$MAIN/third_party/$sub"
  mkdir -p "third_party/$sub"
  for p in darwin_amd64 darwin_arm64 windows_amd64 linux_amd64 linux_arm64; do
    if [ -d "$MAIN/third_party/$sub/$p" ] && [ ! -e "third_party/$sub/$p" ]; then
      ln -s "$MAIN/third_party/$sub/$p" "third_party/$sub/$p"
    fi
  done
done
test -d third_party/silk
test -d "$MAIN/pkg/gateway/dist"
rm -rf pkg/gateway/dist
mkdir -p pkg/gateway/dist
cp -R "$MAIN/pkg/gateway/dist/." pkg/gateway/dist/
test -f pkg/gateway/dist/index.html
test -f "third_party/pdfium/$(go env GOOS)_$(go env GOARCH)/pdfium.pc"
test -f "third_party/libtokenizers/$(go env GOOS)_$(go env GOARCH)/libtokenizers.a"
test -d third_party/silk
test -z "$(git status --porcelain)"
echo "BOOTSTRAP_OK"
```

- **提交策略**：**整个计划只做 1 个提交，且放在 Step 4 全部绿门通过之后的 Step 5**。
  Step 1（s1）和 Step 2（s2）结束时工作区刻意带着失败测试，绝不在那里提交，避免把中间失败态写进提交历史或推入分支。
- **Conventional Commits 与 trailer 规则**（脚本 `scripts/check-commit-message.sh` 是单一事实源）：
  - scope 正则只接受 `[a-z0-9._/-]+`，**不允许逗号**，所以标题 scope 用单个 `gateway`（不写 `event,gateway`）；
  - 标题 ≤100 字符、冒号后小写字母开头、结尾无句点；
  - `Executed-by:` 必须填**你自己 UI footer 显示的 `Model@Effort` 原样**（本次派发预期是 `qoqo/Kimi-K3.2-Flash@max`，若你实际 footer 不同，把下面 heredoc 里那一行换成你 footer 的 `Model@Effort` 值；**绝不写内部名 `kmodel`**）。下面 Step 5 块同时接受默认行（脚本校验格式与计数，另断言无 `kmodel`）；
  - `git commit -s` 自动带 `Signed-off-by: wubin1989 <328454505@qq.com>`。

## Steps

严格按 Step 0 → Step 1（`s1`）→ Step 2（`s2`）→ Step 3（`s3`）→ Step 4 → Step 5 顺序执行。
每步先应用该组全部 `BEGIN EDIT` 块（用文件编辑工具，每次替换前确认 `Find` 在目标文件中恰好出现 1 次），再运行该步的 **Verify** 代码块并核对预期 `*_OK` 输出。

### Step 0: 改动前干净基线核对（任何编辑之前，4 块全绿才允许往下走）

在干净的基线 worktree 上依次串行运行下面 4 个独立块（每块单独一个 shell 调用，包内/块内不并发跑测试包）。
实测基线参考耗时（本机已跑通）：`pkg/event` <1s、12 个 Locker 测试 ~3s、`pkg/architecture` ~3s、`pkg/gateway` 全量 ~20s，每块都远低于 170s。
任何一块失败都说明基线或环境本身有问题：**STOP 并贴出日志**，不要去改生产代码或测试代码凑绿。

基线 1（`pkg/event` 全量 + 确认基线没有 `TestUnsubscribe*` 前缀测试）：

```bash
# plan481: s0-event
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

list_log=$(mktemp "$LOGDIR/list.XXXXXX")
rc_l=0
go test -tags fts5 ./pkg/event -list '^TestUnsubscribe' -count=1 -timeout=60s > "$list_log" 2>&1 || rc_l=$?
cat "$list_log"
test "$rc_l" -eq 0
test "$(grep -c '^Test' "$list_log" || true)" = "0"

log=$(mktemp "$LOGDIR/run.XXXXXX")
rc=0
go test -tags fts5 ./pkg/event -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
echo "STEP0_EVENT_BASELINE_OK"
```

基线 2（`pkg/session` 的 12 个既有 Locker 测试绿、文件零改动）：

```bash
# plan481: s0-locker
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test "$(grep -c '^func TestLocker' pkg/session/lock_test.go || true)" = "12"
git diff --quiet HEAD -- pkg/session
test -z "$(git status --porcelain -- pkg/session)"

log=$(mktemp "$LOGDIR/run.XXXXXX")
rc=0
go test -tags fts5 ./pkg/session -run '^TestLocker' -count=1 -v -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
test "$(grep -c '^--- PASS: TestLocker' "$log" || true)" = "12"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
echo "STEP0_LOCKER_BASELINE_OK"
```

基线 3（`pkg/architecture` 全量绿）：

```bash
# plan481: s0-arch
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

log=$(mktemp "$LOGDIR/run.XXXXXX")
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
echo "STEP0_ARCH_BASELINE_OK"
```

基线 4（`pkg/gateway` 全量 + 记录既有 `^TestHandleChatWS` 数量为 22）：

全量 `pkg/gateway` 门禁口径（Step 0 基线 4、门 4.5、Done D3 三处完全一致——**严格 clean-only，零重试、零隔离豁免**）：
- **唯一放行条件**：`go test -tags fts5 ./pkg/gateway -count=1 -timeout=120s` 必须**一次整包**满足 `rc=0`、列首 `^ok` 行数恰为 `1`、列首 `^--- FAIL:` 为 `0`、`DATA RACE` 为 `0`、`build failed`/`[setup failed]`/`undefined:`/`^panic:` 全为 `0`。全过才分别打印 `STEP0_GATEWAY_BASELINE_OK mode=clean`、`GATE_GATEWAY_FULL_OK mode=clean` 与 `DONE_TESTS_PACKAGES_OK gw_mode=clean`。
- **严禁隔离重跑放行（冷读 F1 后收紧为硬规则）**：整包任何一次失败，块都**立即非零退出并进入 STOP**，**绝不**执行 `-run` 挑出失败测试 `-count=3` 隔离重跑来豁免。根因：隔离 `-run` 会把未失败的并发测试排除在外，从而消除跨测试共享状态污染/时序干扰本身——而本计划改的正是 Notifier 订阅/快照/pending 与 chat socket 退订生命周期，最危险的回归恰恰是全包并发下失败、隔离单跑变绿。任何 `mode` 其它值或 `isolated-recheck` 都不是 Done 可接受状态。
- 我们自己的回归测试——`TestChatSocketUnsubscribesNotifierOnErrorExit`（`-count=5` 与 `-race`）、`TestHandleChatWS*` 22 个、`pkg/event` 全量与 `-race`、12 个 Locker 测试——**全部是零重试硬门**，必须一次全绿。
- 若干净基线上 `pkg/gateway` 整包偶发失败，按 STOP #3（基线）或 STOP #10（改后绿门/Done）**一次即停**报告完整日志与失败测试名清单，由 advisor 裁决；executor 绝不自行白名单、隔离重跑或整包重跑凑绿，也绝不把非 clean 的全量跑写成 `ok` 提交验证项（提交块只在门 4.5 已 `mode=clean` 通过后运行，因此提交消息 `go test -tags fts5 ./pkg/gateway -count=1 (ok)` 恒为真）。

```bash
# plan481: s0-gateway
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

list_log=$(mktemp "$LOGDIR/list.XXXXXX")
rc_l=0
go test -tags fts5 ./pkg/gateway -list '^TestHandleChatWS' -count=1 -timeout=60s > "$list_log" 2>&1 || rc_l=$?
cat "$list_log"
test "$rc_l" -eq 0
test "$(grep -c '^Test' "$list_log" || true)" = "22"

MARK="STEP0_GATEWAY_BASELINE_OK"
log=$(mktemp "$LOGDIR/gw.XXXXXX")
rc=0
go test -tags fts5 ./pkg/gateway -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0 || { echo "full pkg/gateway baseline failed rc=$rc — clean-only gate, no recheck" >&2; exit 1; }
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$log" || true)" = "0"
test "$(grep -cE 'build failed|\[setup failed\]|undefined:|^panic:' "$log" || true)" = "0"
echo "$MARK mode=clean"
```

### Step 1: `group=s1` —— 只加测试（event 3 个 + gateway 1 个），跑出两层预修复行为 RED

用文件编辑工具依次应用下面两个 `group=s1` 补丁块（不改任何生产代码、不改 import）。
两个测试文件原有的 13 个测试、2 个 benchmark 与全部既有函数/import 都保持逐字不动，只在其后追加新测试。

<!-- BEGIN EDIT id=s1-event-unsub-tests path=pkg/event/notify_test.go group=s1 -->
Find:
```go
func BenchmarkPublish(b *testing.B) {
	n := NewNotifier()
	n.Subscribe("bench", func(event TaskEvent) {})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n.Publish("bench", TaskEvent{EventKind: EventProgress})
	}
}
```
Replace with:
```go
func BenchmarkPublish(b *testing.B) {
	n := NewNotifier()
	n.Subscribe("bench", func(event TaskEvent) {})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n.Publish("bench", TaskEvent{EventKind: EventProgress})
	}
}

// TestUnsubscribeForgetsTheSubscription 钉住退订之后的状态：槽位被真正移除，
// 而且一个没有订阅者的会话不再占着 map 的 key。今天的实现把 list[idx] 置成
// nil，于是每次 ws 重连都在切片上留一个永久的洞，Publish/PublishAll 每次都要
// 把它们整段拷贝一遍。
func TestUnsubscribeForgetsTheSubscription(t *testing.T) {
	n := NewNotifier()
	for i := 0; i < 100; i++ {
		unsub := n.Subscribe("churn", func(TaskEvent) {})
		unsub()
	}
	n.mu.RLock()
	slots := len(n.subs["churn"])
	_, keyed := n.subs["churn"]
	n.mu.RUnlock()
	if slots != 0 {
		t.Fatalf("100 subscribe/unsubscribe pairs left %d slot(s) behind, want 0", slots)
	}
	if keyed {
		t.Fatal("a session with no subscribers still holds a map key")
	}
}

// TestUnsubscribeIsIdempotent 是退订幂等守卫，不是红→绿测试：若实现按捕获下标直接切片，
// 第二次调用会删掉移位补位的邻居（unsubGone 在下标 0，会误删后面的 kept）；
// 按指针身份查找或置 nil 的实现重复调用都安全，今天旧实现也通过。
func TestUnsubscribeIsIdempotent(t *testing.T) {
	n := NewNotifier()
	var mu sync.Mutex
	var gone, kept int
	unsubGone := n.Subscribe("pair", func(TaskEvent) {
		mu.Lock()
		gone++
		mu.Unlock()
	})
	n.Subscribe("pair", func(TaskEvent) {
		mu.Lock()
		kept++
		mu.Unlock()
	})

	unsubGone()
	unsubGone()
	unsubGone()

	n.Publish("pair", TaskEvent{EventKind: EventStarted})
	mu.Lock()
	defer mu.Unlock()
	if gone != 0 {
		t.Fatalf("an unsubscribed handler was called %d time(s)", gone)
	}
	if kept != 1 {
		t.Fatalf("the surviving subscription was called %d time(s), want exactly 1", kept)
	}
}

// TestUnsubscribeKeepsTheOrderOfTheSurvivors 钉住：删掉中间一个订阅之后，
// 剩下的仍然按订阅顺序投递。这是把「按下标删除」写错时最容易破的性质。
func TestUnsubscribeKeepsTheOrderOfTheSurvivors(t *testing.T) {
	n := NewNotifier()
	var mu sync.Mutex
	var order []string
	record := func(name string) func(TaskEvent) {
		return func(TaskEvent) {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
		}
	}
	n.Subscribe("three", record("first"))
	unsubMiddle := n.Subscribe("three", record("middle"))
	n.Subscribe("three", record("last"))

	unsubMiddle()
	n.Publish("three", TaskEvent{EventKind: EventStarted})

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != "first" || order[1] != "last" {
		t.Fatalf("delivery order after removing the middle = %v, want [first last]", order)
	}
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s1-chat-socket-unsub-test path=pkg/gateway/server_test.go group=s1 -->
Find:
```go
// TestBoundSocketIsNotToldAboutAnotherSessionsTree pins the scoping: two sockets
// showing two conversations in different trees hear about their own tree only.
func TestBoundSocketIsNotToldAboutAnotherSessionsTree(t *testing.T) {
	fbDir, _ := gatewayPeerDirs(t)
	mine := t.TempDir()
	theirs := t.TempDir()
	s, ids := gatewayTreeServer(t, mine, theirs)
	_, mineMsgs := bindChatSocket(t, s, ids[0])
	_, theirsMsgs := bindChatSocket(t, s, ids[1])

	writeTreeNeighbour(t, fbDir, mine, "peer-in-mine")
	event := waitForChatOp(t, mineMsgs, "peer_tree_event", 5*time.Second)
	require.Equal(t, ids[0], event.SessionID)
	expectNoChatOp(t, theirsMsgs, "peer_tree_event", 700*time.Millisecond)
}
```
Replace with:
```go
// TestBoundSocketIsNotToldAboutAnotherSessionsTree pins the scoping: two sockets
// showing two conversations in different trees hear about their own tree only.
func TestBoundSocketIsNotToldAboutAnotherSessionsTree(t *testing.T) {
	fbDir, _ := gatewayPeerDirs(t)
	mine := t.TempDir()
	theirs := t.TempDir()
	s, ids := gatewayTreeServer(t, mine, theirs)
	_, mineMsgs := bindChatSocket(t, s, ids[0])
	_, theirsMsgs := bindChatSocket(t, s, ids[1])

	writeTreeNeighbour(t, fbDir, mine, "peer-in-mine")
	event := waitForChatOp(t, mineMsgs, "peer_tree_event", 5*time.Second)
	require.Equal(t, ids[0], event.SessionID)
	expectNoChatOp(t, theirsMsgs, "peer_tree_event", 700*time.Millisecond)
}

// TestChatSocketUnsubscribesNotifierOnErrorExit pins that a chat socket exiting
// through a run_error return (not the readErrors disconnect branch) drops its
// Notifier subscription. A leaked non-nil handler keeps accepting Publish into
// the dead socket's queue, which marks the event delivered so pending never
// sees it and Drain returns nothing.
func TestChatSocketUnsubscribesNotifierOnErrorExit(t *testing.T) {
	s := &Server{Home: t.TempDir(), Notifier: event.NewNotifier()}
	up := websocket.Upgrader{}
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		s.serveChatSocket(r.Context(), c, wsConnOptions{stdio: true})
	}))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))

	const sessionID = "ws-unsub-error-exit"
	var connected wsServerMsg
	require.NoError(t, conn.ReadJSON(&connected))
	require.Equal(t, "connected", connected.Op)

	// Half a skill selection fails resolveExplicitSkillSelection after start_run
	// has subscribed, returning through the run_error exit path.
	require.NoError(t, conn.WriteJSON(wsClientMsg{
		Op:        "start_run",
		RequestID: "run-1",
		SessionID: sessionID,
		Message:   wsClientMessage{Content: "hi", SkillName: "name-without-path"},
	}))
	sawRunError := false
	for {
		var msg wsServerMsg
		readErr := conn.ReadJSON(&msg)
		if readErr != nil {
			require.True(t, sawRunError, "socket closed before run_error: %v", readErr)
			break
		}
		if msg.Op == "run_error" && msg.RequestID == "run-1" {
			require.Equal(t, errSkillSelectionIncomplete.Error(), msg.Error)
			sawRunError = true
		}
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("chat socket handler did not return")
	}

	s.Notifier.Publish(sessionID, event.TaskEvent{EventKind: event.EventStarted})
	got := s.Notifier.Drain(sessionID)
	if len(got) != 1 {
		t.Fatalf("event went to a dead socket subscription instead of pending after socket exit: drained %d event(s), want 1", len(got))
	}
	require.Equal(t, event.EventStarted, got[0].EventKind)
}
```
<!-- END EDIT -->

**Verify（红→绿证明的红半段；两组 `go test` 串行执行，本块本身应 exit 0）**：

本块先确认两个新测试在 BASE 上**编译通过**且 `-list` 数量精确（event 3 个、gateway 1 个），再串行跑两次 `go test`：
1. `./pkg/event -run '^TestUnsubscribe'`：基线上没有既有 `TestUnsubscribe*`，所以只选中 3 个新测试——
   期望 `rc=1`、恰好 `2` 个顶层 `--- PASS`、`1` 个顶层 `--- FAIL`、0 编译失败；
   唯一失败的是 `TestUnsubscribeForgetsTheSubscription`，精确报
   `100 subscribe/unsubscribe pairs left 100 slot(s) behind, want 0`（它只用 `len(n.subs[...])` 和 `_, ok := n.subs[...]`，对新旧两种 map 元素类型都能编译，是**真·行为红**）；
   另外两个守卫测试 `TestUnsubscribeIsIdempotent`、`TestUnsubscribeKeepsTheOrderOfTheSurvivors` 在基线上 PASS（如实分类，不冒充红测试）。
2. `./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$'`：期望 `rc=1`、`0` 顶层 PASS、`1` 顶层 FAIL、0 编译失败，
   并含精确行为失败文本 `event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1`
   （同时证明测试已成功通过 `errSkillSelectionIncomplete` 校验走到了 `:2479` 漏退订出口，并在 `Publish`+`Drain` 断言上失败，而不是 setup 失败；基线实测测试本体 `0.00s`、含编译约 0.7–7s，远低于 `-timeout=60s` 兜底）。

跑完本块后**不要提交、不要回滚、不要 `git stash`**，保留工作区测试改动直接进入 Step 2。

```bash
# plan481: s1-red
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test -z "$(gofmt -l pkg/event/notify_test.go pkg/gateway/server_test.go)"

list_ev=$(mktemp "$LOGDIR/list-ev.XXXXXX")
rc_le=0
go test -tags fts5 ./pkg/event -list '^TestUnsubscribe' -count=1 -timeout=60s > "$list_ev" 2>&1 || rc_le=$?
cat "$list_ev"
test "$rc_le" -eq 0
test "$(grep -c '^Test' "$list_ev" || true)" = "3"

list_gw=$(mktemp "$LOGDIR/list-gw.XXXXXX")
rc_lg=0
go test -tags fts5 ./pkg/gateway -list '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=1 -timeout=60s > "$list_gw" 2>&1 || rc_lg=$?
cat "$list_gw"
test "$rc_lg" -eq 0
test "$(grep -c '^Test' "$list_gw" || true)" = "1"

log1=$(mktemp "$LOGDIR/event.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/event -run '^TestUnsubscribe' -count=1 -v -timeout=60s > "$log1" 2>&1 || rc1=$?
cat "$log1"

log2=$(mktemp "$LOGDIR/gateway.XXXXXX")
rc2=0
go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=1 -v -timeout=60s > "$log2" 2>&1 || rc2=$?
cat "$log2"

p1=$(grep -c '^--- PASS: ' "$log1" || true)
f1=$(grep -c '^--- FAIL: ' "$log1" || true)
r1=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log1" || true)
b1=$(grep -Ec 'build failed|\[setup failed\]|undefined:' "$log1" || true)
test "$rc1" -eq 1
test "$r1" -eq 3
test "$p1" -eq 2
test "$f1" -eq 1
test "$b1" -eq 0
grep -Fq '100 subscribe/unsubscribe pairs left 100 slot(s) behind, want 0' "$log1"
grep -q '^--- FAIL: TestUnsubscribeForgetsTheSubscription ' "$log1"
grep -q '^--- PASS: TestUnsubscribeIsIdempotent ' "$log1"
grep -q '^--- PASS: TestUnsubscribeKeepsTheOrderOfTheSurvivors ' "$log1"

p2=$(grep -c '^--- PASS: ' "$log2" || true)
f2=$(grep -c '^--- FAIL: ' "$log2" || true)
r2=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log2" || true)
b2=$(grep -Ec 'build failed|\[setup failed\]|undefined:' "$log2" || true)
test "$rc2" -eq 1
test "$r2" -eq 1
test "$p2" -eq 0
test "$f2" -eq 1
test "$b2" -eq 0
grep -Fq 'event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1' "$log2"
grep -q '^--- FAIL: TestChatSocketUnsubscribesNotifierOnErrorExit ' "$log2"

echo "RED_VERIFY_OK event_rc=$rc1 event_pass=$p1 event_fail=$f1 ws_rc=$rc2 ws_pass=$p2 ws_fail=$f2"
```

### Step 2: `group=s2` —— 改 `pkg/event/notify.go` 内部表示（event 全绿 + race 全绿，gateway ws 测试仍红）

保留 Step 1 已加好的测试不动，应用下面 3 个 `group=s2` 的 `notify.go` 补丁块（按列出的先后顺序应用）。
`pending` 字段、`NewNotifier` 里 `pending` 的 `make` 行、`Publish` 里 `n.pending[sessionID] = append(...)` 行以及整个 `Drain` 函数均逐字保留（在 `git diff` 中只作为空格前缀上下文出现，绝不出现在 `+`/`-` 行里）。

设计要点核对：
- `subs` 字段改为 `map[string][]*notifySub`，字段名 `subs`、`pending` 不变，`NewNotifier` 初始化两个 map；
- `Subscribe` 签名不变（仍返回 `func()`），创建独立 `sub := &notifySub{h: h}` 追加后解锁；
- 退订闭包由 `sync.Once` 包住：锁内按 `s == sub` 指针身份定位，`copy` 前移 + 清尾槽 `list[len(list)-1] = nil` + 缩短切片，`len(list) == 0` 时 `delete(n.subs, sessionID)`；
- `Publish`/`PublishAll` 收集非 nil 的 `s.h`（新表示下 `s` 不会为 nil、`s.h` 构造时非 nil），`len(handlers) == 0` 时进 `pending`，**解锁后**再调 handler。

<!-- BEGIN EDIT id=s2-notify-subscribe-and-subtype path=pkg/event/notify.go group=s2 -->
Find:
```go
type Notifier struct {
	mu      sync.RWMutex
	subs    map[string][]NotifyHandler
	pending map[string][]TaskEvent
}

func NewNotifier() *Notifier {
	return &Notifier{
		subs:    make(map[string][]NotifyHandler),
		pending: make(map[string][]TaskEvent),
	}
}

func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func() {
	if n == nil || sessionID == "" || h == nil {
		return func() {}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.subs[sessionID] = append(n.subs[sessionID], h)
	idx := len(n.subs[sessionID]) - 1
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		list := n.subs[sessionID]
		if idx < len(list) {
			list[idx] = nil
			n.subs[sessionID] = list
		}
	}
}
```
Replace with:
```go
// notifySub is one subscription. A handler cannot identify its own slot —
// Go func values are not comparable — and removing a slot by index would
// invalidate the index every later subscription's closure captured. So the
// slot is a pointer: comparable, unique per Subscribe call, and stable when
// a neighbour goes away.
type notifySub struct {
	h NotifyHandler
}

type Notifier struct {
	mu      sync.RWMutex
	subs    map[string][]*notifySub
	pending map[string][]TaskEvent
}

func NewNotifier() *Notifier {
	return &Notifier{
		subs:    make(map[string][]*notifySub),
		pending: make(map[string][]TaskEvent),
	}
}

func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func() {
	if n == nil || sessionID == "" || h == nil {
		return func() {}
	}
	sub := &notifySub{h: h}
	n.mu.Lock()
	n.subs[sessionID] = append(n.subs[sessionID], sub)
	n.mu.Unlock()
	// Once short-circuits repeat calls before taking n.mu or scanning list, and
	// keeps the closure idempotent even if a caller both defers it and invokes
	// it explicitly on a teardown path.
	var once sync.Once
	return func() {
		once.Do(func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			list := n.subs[sessionID]
			for i, s := range list {
				if s == sub {
					copy(list[i:], list[i+1:])
					list[len(list)-1] = nil
					list = list[:len(list)-1]
					break
				}
			}
			if len(list) == 0 {
				// The session is not a thing the Notifier owns; a key with no
				// subscriptions left would keep the session's name — and an
				// empty slice — alive for the life of the process, and
				// PublishAll walks every key.
				delete(n.subs, sessionID)
				return
			}
			n.subs[sessionID] = list
		})
	}
}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-notify-publish path=pkg/event/notify.go group=s2 -->
Find:
```go
	n.mu.Lock()
	var handlers []NotifyHandler
	if sessionID != "" {
		handlers = append([]NotifyHandler(nil), n.subs[sessionID]...)
	}
	delivered := false
	for _, h := range handlers {
		if h != nil {
			delivered = true
			break
		}
	}
	if !delivered && sessionID != "" {
		n.pending[sessionID] = append(n.pending[sessionID], event)
	}
	n.mu.Unlock()

	for _, h := range handlers {
		if h != nil {
			h(event)
		}
	}
```
Replace with:
```go
	n.mu.Lock()
	var handlers []NotifyHandler
	if sessionID != "" {
		for _, s := range n.subs[sessionID] {
			handlers = append(handlers, s.h)
		}
	}
	if len(handlers) == 0 && sessionID != "" {
		n.pending[sessionID] = append(n.pending[sessionID], event)
	}
	n.mu.Unlock()

	for _, h := range handlers {
		h(event)
	}
```
<!-- END EDIT -->

<!-- BEGIN EDIT id=s2-notify-publishall path=pkg/event/notify.go group=s2 -->
Find:
```go
	n.mu.RLock()
	var all []NotifyHandler
	for _, list := range n.subs {
		all = append(all, list...)
	}
	n.mu.RUnlock()
	for _, h := range all {
		if h != nil {
			h(event)
		}
	}
```
Replace with:
```go
	n.mu.RLock()
	var all []NotifyHandler
	for _, list := range n.subs {
		for _, s := range list {
			all = append(all, s.h)
		}
	}
	n.mu.RUnlock()
	for _, h := range all {
		h(event)
	}
```
<!-- END EDIT -->

**Verify 2A（`pkg/event` 普通全量 + `-race` 全量 + 3 个 `TestUnsubscribe*` 全绿）**：

`pkg/event` 全包 61 个顶层测试（58 既有 + 3 新）必须全部 PASS，普通与 `-race` 都是 `ok` 且 `rc=0`；
3 个 `TestUnsubscribe*` 全 PASS（3 个 `--- PASS`、0 个 `--- FAIL`）。实测两块总耗时约 5s。

```bash
# plan481: s2-event
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test -z "$(gofmt -l pkg/event/notify.go pkg/event/notify_test.go)"

log1=$(mktemp "$LOGDIR/normal.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/event -count=1 -timeout=120s > "$log1" 2>&1 || rc1=$?
cat "$log1"
test "$rc1" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log1" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log1" || true)" = "0"

log2=$(mktemp "$LOGDIR/race.XXXXXX")
rc2=0
go test -tags fts5 -race ./pkg/event -count=1 -timeout=120s > "$log2" 2>&1 || rc2=$?
cat "$log2"
test "$rc2" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log2" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log2" || true)" = "0"

log3=$(mktemp "$LOGDIR/unsub.XXXXXX")
rc3=0
go test -tags fts5 ./pkg/event -run '^TestUnsubscribe' -count=1 -v -timeout=60s > "$log3" 2>&1 || rc3=$?
cat "$log3"
test "$rc3" -eq 0
test "$(grep -c '^--- PASS: TestUnsubscribe' "$log3" || true)" = "3"
test "$(grep -c '^--- FAIL:' "$log3" || true)" = "0"

echo "S2_EVENT_OK"
```

**Verify 2B（关键承重证明：此时 `server.go` 还没加 `defer`，gateway ws 测试必须仍然行为 RED）**：

这一步是刻意要求的「仍红」断言，不是故障。它证明 `TestChatSocketUnsubscribesNotifierOnErrorExit` 没有被 `notify.go` 的新实现意外「顺带治好」——
也就是说 **`server.go` 的 `unsubWS` `defer` 独立承重**：即便退订闭包本身已经完全修好，只要非 `readErrors` 出口根本不调用它，泄漏的非 nil 订阅就还在。
期望 `go test` `rc=1`、`0` 个顶层 PASS、`1` 个顶层 FAIL、0 编译失败、精确失败文本仍是死队列吞事件（而不是编译或 setup 错）；本 Verify 块断言这一切后 exit 0 打印 `S2_WS_STILL_RED_OK`。

```bash
# plan481: s2-ws-still-red
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

log=$(mktemp "$LOGDIR/ws.XXXXXX")
rc=0
go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=1 -v -timeout=60s > "$log" 2>&1 || rc=$?
cat "$log"

p=$(grep -c '^--- PASS: ' "$log" || true)
f=$(grep -c '^--- FAIL: ' "$log" || true)
r=$(grep -Ec '^=== RUN   Test[A-Za-z0-9_]*$' "$log" || true)
b=$(grep -Ec 'build failed|\[setup failed\]|undefined:' "$log" || true)
test "$rc" -eq 1
test "$r" -eq 1
test "$p" -eq 0
test "$f" -eq 1
test "$b" -eq 0
grep -Fq 'event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1' "$log"
grep -q '^--- FAIL: TestChatSocketUnsubscribesNotifierOnErrorExit ' "$log"

echo "S2_WS_STILL_RED_OK ws_rc=$rc ws_pass=$p ws_fail=$f"
```

跑完 Step 2 仍然**不要提交**，继续 Step 3。

### Step 3: `group=s3` —— 给 `serveChatSocket` 加 `unsubWS` 兜底 `defer`，ws 测试转绿并连跑 5 次稳定

只改 `pkg/gateway/server.go`：在 `var unsubWS func()`（`:1484`）紧后方插入下面这一个 nil-safe `defer` 块（净增 7 行、删除 0 行、只有 1 个 hunk），
不碰 `server.go` 任何其它行、不改 `DeliverOutbound` 或显式 `unsubWS()` 调用点。

<!-- BEGIN EDIT id=s3-server-unsubws-defer path=pkg/gateway/server.go group=s3 -->
Find:
```go
	var wsSid string
	var unsubWS func()
```
Replace with:
```go
	var wsSid string
	var unsubWS func()
	// Unsubscribe on every exit path, not just the readErrors branch; the
	// subscription closure is idempotent and is re-pointed on rebind.
	defer func() {
		if unsubWS != nil {
			unsubWS()
		}
	}()
```
<!-- END EDIT -->

**Verify（预提交工作区核对 + 焦点测试 `-count=5` 全绿）**：

这里 `HEAD` 仍是开工时的 `START_BASE`（因为尚未做任何提交），所以预提交阶段用 `git diff HEAD` 检查工作区恰好只有 4 个 in-scope 文件被改、`server.go` 只有 `7 0` numstat 与 1 个 hunk。
随后跑 `-count=5` 稳定性测试：期望 `rc=0`、恰好 **5** 个顶层 `--- PASS: TestChatSocketUnsubscribesNotifierOnErrorExit`、0 `--- FAIL`，打印 `S3_WS_GREEN_OK`。（提交后 Done 用字面量 `$BASE` 与 `HEAD` 复核，绝不用提交后的裸 `git diff HEAD`。）

```bash
# plan481: s3-ws-green
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test -z "$(gofmt -l pkg/gateway/server.go pkg/gateway/server_test.go)"
want=$(printf '%s\n' pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go | LC_ALL=C sort)
changed=$( { git diff --name-only HEAD; git ls-files --others --exclude-standard; } | LC_ALL=C sort -u )
test "$changed" = "$want"

numstat=$(git diff --numstat HEAD -- pkg/gateway/server.go)
expected_numstat=$(printf '7\t0\tpkg/gateway/server.go')
test "$numstat" = "$expected_numstat"
test "$(git diff HEAD -- pkg/gateway/server.go | grep -c '^@@' || true)" = "1"
test "$(grep -c 'if unsubWS != nil {' pkg/gateway/server.go || true)" = "4"

log=$(mktemp "$LOGDIR/ws.XXXXXX")
rc=0
go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=5 -v -timeout=60s > "$log" 2>&1 || rc=$?
cat "$log"

p=$(grep -c '^--- PASS: TestChatSocketUnsubscribesNotifierOnErrorExit ' "$log" || true)
f=$(grep -c '^--- FAIL: ' "$log" || true)
test "$rc" -eq 0
test "$p" -eq 5
test "$f" -eq 0

echo "S3_WS_GREEN_OK runs=5 pass=$p fail=$f"
```

### Step 4: 提交前全套绿门（6 块全部 exit 0 后才允许进 Step 5 提交）

每块自包含环境、串行跑包、各自远低于 170s 墙钟（gateway 全量实测约 19s，`TestHandleChatWS` 22 个既有测试实测约 7s，race 首次链接也已留足余量）。
每块内部先打印 `go test`/`go vet` 日志再做断言，任何一块非零退出都按 STOP 处理（不要 `git stash` 或改白名单）。

门 4.1（`gofmt` 精确 4 文件无输出 + `go vet` 三包 exit 0）：

```bash
# plan481: gate-vet-gofmt
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

fmt_out=$(gofmt -l pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go)
test -z "$fmt_out"

log=$(mktemp "$LOGDIR/vet.XXXXXX")
rc=0
go vet -tags fts5 ./pkg/event ./pkg/gateway ./pkg/session > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
echo "GATE_VET_GOFMT_OK"
```

门 4.2（`pkg/event` 普通全量与 `-race` 全量 `ok` + 3 个新 `TestUnsubscribe*` 全过）：

```bash
# plan481: gate-event
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

log1=$(mktemp "$LOGDIR/normal.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/event -count=1 -timeout=120s > "$log1" 2>&1 || rc1=$?
cat "$log1"
test "$rc1" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log1" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log1" || true)" = "0"

log2=$(mktemp "$LOGDIR/race.XXXXXX")
rc2=0
go test -tags fts5 -race ./pkg/event -count=1 -timeout=120s > "$log2" 2>&1 || rc2=$?
cat "$log2"
test "$rc2" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log2" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log2" || true)" = "0"

log3=$(mktemp "$LOGDIR/unsub.XXXXXX")
rc3=0
go test -tags fts5 ./pkg/event -run '^TestUnsubscribe' -count=1 -v -timeout=60s > "$log3" 2>&1 || rc3=$?
cat "$log3"
test "$rc3" -eq 0
test "$(grep -c '^--- PASS: TestUnsubscribe' "$log3" || true)" = "3"
test "$(grep -c '^--- FAIL:' "$log3" || true)" = "0"
echo "GATE_EVENT_OK"
```

门 4.3（gateway 焦点测试稳定性 + `-race` 焦点 + 22 个既有 `TestHandleChatWS*` 回归网）：

`-run '^TestHandleChatWS'` 在 Step 0 已核实选中 **22** 个既有测试；这里要求 22 个顶层 `--- PASS`、0 `--- FAIL`、退出码 `0`，证明 ws 的订阅/投递/`Drain` 回归网无损。

```bash
# plan481: gate-chat-ws
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

log1=$(mktemp "$LOGDIR/ws5.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=5 -timeout=60s > "$log1" 2>&1 || rc1=$?
cat "$log1"
test "$rc1" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log1" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log1" || true)" = "0"

log2=$(mktemp "$LOGDIR/wsrace.XXXXXX")
rc2=0
go test -tags fts5 -race ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=1 -timeout=120s > "$log2" 2>&1 || rc2=$?
cat "$log2"
test "$rc2" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log2" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log2" || true)" = "0"

log3=$(mktemp "$LOGDIR/chatws.XXXXXX")
rc3=0
go test -tags fts5 ./pkg/gateway -run '^TestHandleChatWS' -count=1 -v -timeout=120s > "$log3" 2>&1 || rc3=$?
cat "$log3"
test "$rc3" -eq 0
test "$(grep -c '^--- PASS: ' "$log3" || true)" = "22"
test "$(grep -c '^--- FAIL: ' "$log3" || true)" = "0"
echo "GATE_CHAT_WS_OK"
```

门 4.4（`pkg/session` 的 12 个 Locker 测试绿且 `pkg/session` 零改动）：

```bash
# plan481: gate-locker
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test "$(grep -c '^func TestLocker' pkg/session/lock_test.go || true)" = "12"
git diff --quiet HEAD -- pkg/session
test -z "$(git status --porcelain -- pkg/session)"

log=$(mktemp "$LOGDIR/locker.XXXXXX")
rc=0
go test -tags fts5 ./pkg/session -run '^TestLocker' -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
echo "GATE_LOCKER_OK"
```

门 4.5（`pkg/gateway` 全量）：

**严格 clean-only 硬门（与 Step 0 基线 4 同一规则，零重试、零隔离豁免）**：一次整包 `go test -tags fts5 ./pkg/gateway -count=1 -timeout=120s` 必须 `rc=0`、`^ok` 恰 1、`^--- FAIL:` 0、`DATA RACE` 0、编译/panic 标记 0，输出 `GATE_GATEWAY_FULL_OK mode=clean` 且 exit 0。任何一次非 clean 立即非零退出并按 STOP #10 报告完整日志与失败测试名——**绝不**用 `-count=3` 隔离重跑或整包重跑豁免。

```bash
# plan481: gate-gateway-full
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

MARK="GATE_GATEWAY_FULL_OK"
log=$(mktemp "$LOGDIR/gw.XXXXXX")
rc=0
go test -tags fts5 ./pkg/gateway -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0 || { echo "full pkg/gateway gate failed rc=$rc — clean-only gate, no recheck" >&2; exit 1; }
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
test "$(grep -c 'DATA RACE' "$log" || true)" = "0"
test "$(grep -cE 'build failed|\[setup failed\]|undefined:|^panic:' "$log" || true)" = "0"
echo "$MARK mode=clean"
```

门 4.6（`pkg/architecture` 全量 `ok`——fan-out/层规则/测试文件配对/import 分组全部直接绿）：

基线 `pkg/architecture` 全量已实测全绿（`ok`），本计划直接要求全量 `ok`，不用 `/tmp/arch-before.txt` 之类的共享文件。

```bash
# plan481: gate-arch
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

git diff --quiet HEAD -- pkg/architecture
test -z "$(git status --porcelain -- pkg/architecture)"

log=$(mktemp "$LOGDIR/arch.XXXXXX")
rc=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s > "$log" 2>&1 || rc=$?
cat "$log"
test "$rc" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log" || true)" = "0"
echo "GATE_ARCH_OK"
```

### Step 5: 单一提交（只 stage 四个 in-scope 文件）

只有 Step 4 的 6 个绿门块全部通过后才执行本块，且门 4.5 必须在本轮以 `GATE_GATEWAY_FULL_OK mode=clean` 通过（未通过或发生过非 clean 已触发 STOP #10，绝不允许提交）。本块提交消息中的 `go test -tags fts5 ./pkg/gateway -count=1 (ok)` 因此对应真实一次整包 `ok`。
**提醒**：若你的 UI footer `Model@Effort` 与下面 heredoc 中的 `qoqo/Kimi-K3.2-Flash@max` 不同，先把 heredoc 中 `Executed-by:` 那一行改成你自己 footer 的原样值再执行本块（绝不能出现 `kmodel`）。

```bash
# plan481: commit
set -eu
want=$(printf '%s\n' pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go | LC_ALL=C sort)
test "$(git diff --name-only HEAD | LC_ALL=C sort)" = "$want"
test -z "$(git ls-files --others --exclude-standard)"
test -z "$(gofmt -l pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go)"

msg=$(mktemp /private/tmp/fb-481-commit.XXXXXX)
body=$(mktemp /private/tmp/fb-481-body.XXXXXX)
trap 'rm -f "$msg" "$body"' EXIT
cat > "$msg" <<'EOF'
fix(gateway): unsubscribe chat socket notifier and allow notifier unsubscribe

Why: Notifier unsubscribe only nil-ed a slot without removing it or deleting the empty session key, and serveChatSocket only unsubscribed from its readErrors branch and rebind sites, so run_error and backpressure exits leaked a non-nil handler into a dead queue and starved pending.

What: store []*notifySub in Notifier.subs and unsubscribe by pointer identity (compacting the slice and clearing the tail slot) with sync.Once and empty-key deletion, keeping handler invocation after unlocking and leaving pending untouched; defer a nil-safe unsubWS() right after var unsubWS so every serveChatSocket exit path drops the latest subscription; add three Notifier unsubscribe tests and TestChatSocketUnsubscribesNotifierOnErrorExit. session.Locker is already fixed by plan 523 and is untouched.

Verification:
  - go test -tags fts5 ./pkg/event -count=1 (ok)
  - go test -tags fts5 -race ./pkg/event -count=1 (ok)
  - go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=5 -v (5 top PASS)
  - go test -tags fts5 ./pkg/gateway -count=1 (ok)
  - go test -tags fts5 ./pkg/session -run '^TestLocker' -count=1 (ok, 12 Locker tests)
  - go test -tags fts5 ./pkg/architecture -count=1 (ok)
  - go vet -tags fts5 ./pkg/event ./pkg/gateway ./pkg/session (exit 0)

Executed-by: qoqo/Kimi-K3.2-Flash@max
EOF

scripts/check-commit-message.sh "$msg"
git add pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go
git commit -s -F "$msg"

git log -1 --format=%B > "$body"
scripts/check-commit-message.sh "$body"
s1=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$body" || true)
sall=$(grep -c '^Signed-off-by:' "$body" || true)
eall=$(grep -c '^Executed-by:' "$body" || true)
km=$(grep -c 'kmodel' "$body" || true)
test "$s1" -eq 1
test "$sall" -eq 1
test "$eall" -eq 1
test "$km" -eq 0
test -z "$(git status --porcelain)"

git show --stat --format='%h %s' HEAD
echo "COMMIT_OK $(git rev-parse HEAD)"
```

## Test plan

| 测试 | 文件 | 分类 | 断言内容 |
|---|---|---|---|
| `TestUnsubscribeForgetsTheSubscription`（新） | `pkg/event/notify_test.go` | **真·行为红→绿**（BASE 编译通过、FAIL；`s2` 后 PASS） | 100 次订阅+退订后 `len(n.subs["churn"]) == 0` 且 `n.subs` 中 `"churn"` key 不存在；不引用新类型 `notifySub`，只用对两种 map 都编译的 `len` 与双值索引 |
| `TestUnsubscribeIsIdempotent`（新） | `pkg/event/notify_test.go` | 守卫（BASE 与改后均 PASS，如实不计红） | 退订闭包连调三次后 `gone == 0` 且幸存订阅 `kept == 1`（抓按下标重复切片误删补位邻居的实现） |
| `TestUnsubscribeKeepsTheOrderOfTheSurvivors`（新） | `pkg/event/notify_test.go` | 守卫（BASE 与改后均 PASS，如实不计红） | 退订中间订阅后投递顺序严格为 `first`、`last`（长度 2） |
| `TestChatSocketUnsubscribesNotifierOnErrorExit`（新） | `pkg/gateway/server_test.go` | **真·行为红→绿**（BASE 编译通过、行为 FAIL；`s2` 后**仍 FAIL**（证明 `server.go` defer 独立承重）；`s3` 后 PASS，`-count=5` 与 `-race` 均过） | 走到 `errSkillSelectionIncomplete` 的 `run_error` 出口（精确断言错误文本），等服务端关闭连接与 handler 返回后（零 sleep），公开 `Publish`+`Drain` 必须能取回该 1 条 `EventStarted` 事件，证明订阅已退、事件回到了 `pending` 而非死 `notifQ` |
| `notify_test.go` 既有 13 个测试 + 其余 13 个测试文件 45 个（共 58 个既有顶层 `Test`） | `pkg/event/*_test.go` | 回归网（`pkg/event` 全包改后 61 个顶层测试） | 投递顺序 == 订阅顺序、同 handler 订阅 100 次并发投递、pending/Drain 语义、nil receiver、map 初始化 |
| `TestHandleChatWS*` 22 个既有测试 + `pkg/gateway` 全量 | `pkg/gateway/*_test.go` | 消费者回归网 | ws 绑定/换绑/`Subscribe`/`Drain`/`Publish`/`PublishAll` 全链路行为不变；全量 `ok` |
| `TestLocker*` 12 个既有测试 + `pkg/session` 零 diff | `pkg/session/lock_test.go` | 防越界守卫 | 证明 Locker 保持 plan 523 落地后的引用计数实现，未被旧 481 Part B 覆盖或破坏 |

为什么不需要「ws 重连一万次看 RSS」压测断言：`subs` 槽位与 key 回收由 `TestUnsubscribeForgetsTheSubscription` 直接读内部切片长度与 map key 钉住；
死 socket 非 nil 订阅吞事件由 `TestChatSocketUnsubscribesNotifierOnErrorExit` 经公开 API 端到端钉住。既有 `BenchmarkSubscribe`/`BenchmarkPublish` 可用于人工观察对比，但**绝不把 benchmark 数字写进断言**。

## Done criteria

以下四个代码块在 **Step 5 提交完成之后**运行。
先把每个块顶部的 `BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'` 中的占位符 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 替换为你开工时 Drift 块打印的 `START_BASE`（40 位小写 hex，例如 `80d33f90...` 的完整 SHA）。
每块都会自校验 `BASE` 是合法 40 位 hex、`$BASE` 是 `HEAD` 的祖先；占位符未替换或非 hex 会直接非零退出。全部 diff 都用 `git diff "$BASE" HEAD` 或工作区 `git status --porcelain`，**绝不使用提交后恒为空的裸 `git diff HEAD`**。

- **D1 `# plan481: done-static`（输出 `DONE_STATIC_OK`）**：静态锚点、精确 `numstat` 与 hunk、`server.go` 精确 7 行新增内容、`notify.go` 精确 116 行、`pending`/`^func `/import 零 diff 行、两个测试文件**纯追加零删除**、`pkg/session` 零 diff 与 12 个 Locker 测试函数、工作区与 `plans/` 干净。

```bash
# plan481: done-static
set -eu
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in
  *[!0-9a-f]* | "") echo "BAD_BASE: $BASE" >&2; exit 1 ;;
esac
test "${#BASE}" = "40"
git cat-file -e "$BASE^{commit}"
git merge-base --is-ancestor "$BASE" HEAD

LOGDIR=$(mktemp -d /private/tmp/fb481-dstatic.XXXXXX)
trap 'rm -rf "$LOGDIR"' EXIT

git diff --quiet "$BASE" HEAD -- pkg/session
test -z "$(git diff --name-only "$BASE" -- pkg/session)"
test -z "$(git status --porcelain -- pkg/session)"
test "$(grep -c '^func TestLocker' pkg/session/lock_test.go || true)" = "12"

test "$(grep -c 'type notifySub struct' pkg/event/notify.go || true)" = "1"
test "$(grep -c 'subs    map\[string\]\[\]NotifyHandler' pkg/event/notify.go || true)" = "0"
test "$(grep -c 'subs    map\[string\]\[\]\*notifySub' pkg/event/notify.go || true)" = "1"
test "$(grep -cF 'map[string][]*notifySub' pkg/event/notify.go || true)" = "2"
test "$(grep -cF 'map[string][]NotifyHandler' pkg/event/notify.go || true)" = "0"
test "$(grep -c 'list\[idx\] = nil' pkg/event/notify.go || true)" = "0"
test "$(grep -c 'once.Do' pkg/event/notify.go || true)" = "1"
test "$(grep -cF 'copy(list[i:], list[i+1:])' pkg/event/notify.go || true)" = "1"
test "$(grep -cF 'list[len(list)-1] = nil' pkg/event/notify.go || true)" = "1"
test "$(wc -l < pkg/event/notify.go | tr -d ' ')" = "116"
test "$(grep -cF '&Notifier{' pkg/event/notify.go || true)" = "1"

test -z "$(git diff "$BASE" HEAD -- pkg/event/notify.go | grep -E '^[+-].*pending' | grep -vE '^(\+\+\+|---)' || true)"
test -z "$(git diff "$BASE" HEAD -- pkg/event/notify.go | grep -E '^[+-]func ' || true)"
git show "$BASE:pkg/event/notify.go" | grep '^func ' > "$LOGDIR/func-base.txt"
git show "HEAD:pkg/event/notify.go" | grep '^func ' > "$LOGDIR/func-head.txt"
diff "$LOGDIR/func-base.txt" "$LOGDIR/func-head.txt"
test -z "$(git diff "$BASE" HEAD -- pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go | grep -E '^[+-][[:space:]]*"' || true)"

test "$(grep -c 'if unsubWS != nil {' pkg/gateway/server.go || true)" = "4"
test "$(grep -cF 'unsubWS()' pkg/gateway/server.go || true)" = "4"
expected_numstat=$(printf '7\t0\tpkg/gateway/server.go')
test "$(git diff --numstat "$BASE" HEAD -- pkg/gateway/server.go)" = "$expected_numstat"
test "$(git diff "$BASE" HEAD -- pkg/gateway/server.go | grep -c '^@@' || true)" = "1"
expected_add=$( {
  printf '+\t// Unsubscribe on every exit path, not just the readErrors branch; the\n'
  printf '+\t// subscription closure is idempotent and is re-pointed on rebind.\n'
  printf '+\tdefer func() {\n'
  printf '+\t\tif unsubWS != nil {\n'
  printf '+\t\t\tunsubWS()\n'
  printf '+\t\t}\n'
  printf '+\t}()\n'
} )
got_add=$(git diff "$BASE" HEAD -- pkg/gateway/server.go | grep -E '^[+]' | grep -vE '^[+][+][+]' || true)
test "$got_add" = "$expected_add"

test -z "$(git diff "$BASE" HEAD -- pkg/event/notify_test.go | grep -E '^-' | grep -vE '^---' || true)"
test -z "$(git diff "$BASE" HEAD -- pkg/gateway/server_test.go | grep -E '^-' | grep -vE '^---' || true)"
test "$(grep -cE '^func Test(UnsubscribeForgetsTheSubscription|UnsubscribeIsIdempotent|UnsubscribeKeepsTheOrderOfTheSurvivors)\(' pkg/event/notify_test.go || true)" = "3"
test "$(grep -c '^func Test' pkg/event/notify_test.go || true)" = "16"
test "$(grep -c '^func TestChatSocketUnsubscribesNotifierOnErrorExit(' pkg/gateway/server_test.go || true)" = "1"

test -z "$(git diff --name-only "$BASE" HEAD -- plans/)"
test -z "$(git status --porcelain)"
echo "DONE_STATIC_OK"
```

- **D2 `# plan481: done-tests-fast`（输出 `DONE_TESTS_FAST_OK`）**：`gofmt`、`go vet` 三包、`pkg/event` 全量与 `-race` 全量与 3 个 `TestUnsubscribe`、Locker 测试、`TestChatSocketUnsubscribesNotifierOnErrorExit` `-count=5` 全绿。

```bash
# plan481: done-tests-fast
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

test -z "$(gofmt -l pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go)"

log0=$(mktemp "$LOGDIR/vet.XXXXXX")
rc0=0
go vet -tags fts5 ./pkg/event ./pkg/gateway ./pkg/session > "$log0" 2>&1 || rc0=$?
cat "$log0"
test "$rc0" -eq 0

log1=$(mktemp "$LOGDIR/ev.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/event -count=1 -timeout=120s > "$log1" 2>&1 || rc1=$?
cat "$log1"
test "$rc1" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log1" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log1" || true)" = "0"

log2=$(mktemp "$LOGDIR/evrace.XXXXXX")
rc2=0
go test -tags fts5 -race ./pkg/event -count=1 -timeout=120s > "$log2" 2>&1 || rc2=$?
cat "$log2"
test "$rc2" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log2" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log2" || true)" = "0"

log3=$(mktemp "$LOGDIR/unsub.XXXXXX")
rc3=0
go test -tags fts5 ./pkg/event -run '^TestUnsubscribe' -count=1 -v -timeout=60s > "$log3" 2>&1 || rc3=$?
cat "$log3"
test "$rc3" -eq 0
test "$(grep -c '^--- PASS: TestUnsubscribe' "$log3" || true)" = "3"
test "$(grep -c '^--- FAIL:' "$log3" || true)" = "0"

log4=$(mktemp "$LOGDIR/locker.XXXXXX")
rc4=0
go test -tags fts5 ./pkg/session -run '^TestLocker' -count=1 -timeout=120s > "$log4" 2>&1 || rc4=$?
cat "$log4"
test "$rc4" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log4" || true)" = "1"

log5=$(mktemp "$LOGDIR/ws5.XXXXXX")
rc5=0
go test -tags fts5 ./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=5 -v -timeout=60s > "$log5" 2>&1 || rc5=$?
cat "$log5"
test "$rc5" -eq 0
test "$(grep -c '^--- PASS: TestChatSocketUnsubscribesNotifierOnErrorExit ' "$log5" || true)" = "5"
test "$(grep -c '^--- FAIL:' "$log5" || true)" = "0"

echo "DONE_TESTS_FAST_OK"
```

- **D3 `# plan481: done-tests-packages`（精确输出 `DONE_TESTS_PACKAGES_OK gw_mode=clean`）**：`pkg/gateway` 全量严格一次整包 `ok`（`mode=clean` 硬口径同 Step 0 基线 4 与门 4.5：零重试、零隔离豁免，非 clean 立即非零退出并按 STOP #10 报告）与 `pkg/architecture` 全量直接 `ok`（块内串行，总计约 25s，远低于 170s）。

```bash
# plan481: done-tests-packages
set -eu
GTMP=$(mktemp -d /private/tmp/fb481-gotmp.XXXXXX)
FH=$(mktemp -d /private/tmp/fb481-home.XXXXXX)
LOGDIR=$(mktemp -d /private/tmp/fb481-logs.XXXXXX)
trap 'rm -rf "$GTMP" "$FH" "$LOGDIR"' EXIT
export GOTMPDIR="$GTMP"
export FOREBRAIN_HOME="$FH"
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
export CGO_ENABLED=1

log1=$(mktemp "$LOGDIR/gw.XXXXXX")
rc1=0
go test -tags fts5 ./pkg/gateway -count=1 -timeout=120s > "$log1" 2>&1 || rc1=$?
cat "$log1"
test "$rc1" -eq 0 || { echo "full pkg/gateway Done gate failed rc1=$rc1 — clean-only gate, no recheck" >&2; exit 1; }
test "$(grep -cE '^ok[[:space:]]' "$log1" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log1" || true)" = "0"
test "$(grep -c 'DATA RACE' "$log1" || true)" = "0"
test "$(grep -cE 'build failed|\[setup failed\]|undefined:|^panic:' "$log1" || true)" = "0"

log2=$(mktemp "$LOGDIR/arch.XXXXXX")
rc2=0
go test -tags fts5 ./pkg/architecture -count=1 -timeout=120s > "$log2" 2>&1 || rc2=$?
cat "$log2"
test "$rc2" -eq 0
test "$(grep -cE '^ok[[:space:]]' "$log2" || true)" = "1"
test "$(grep -c '^--- FAIL:' "$log2" || true)" = "0"

echo "DONE_TESTS_PACKAGES_OK gw_mode=clean"
```

- **D4 `# plan481: done-scope`（输出 `SCOPE_AND_COMMITS_OK`）**：相对 `$BASE` 的提交差异恰好是排序后的 4 个文件、`"$BASE..HEAD"` 恰好 1 个提交、每个提交都过 `check-commit-message.sh` 且有且仅有 1 条 `Signed-off-by: wubin1989 <328454505@qq.com>`、1 条 `Executed-by:`、0 处 `kmodel`、单提交 diff-tree 也恰好是这 4 个文件；`pkg/session`、`pkg/architecture`、`plans/` 零提交改动且工作区完全干净。

```bash
# plan481: done-scope
set -eu
BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'
case "$BASE" in
  *[!0-9a-f]* | "") echo "BAD_BASE: $BASE" >&2; exit 1 ;;
esac
test "${#BASE}" = "40"
git cat-file -e "$BASE^{commit}"
git merge-base --is-ancestor "$BASE" HEAD

WORK_TMP=$(mktemp -d /private/tmp/fb481-dscope.XXXXXX)
trap 'rm -rf "$WORK_TMP"' EXIT

want=$(printf '%s\n' pkg/event/notify.go pkg/event/notify_test.go pkg/gateway/server.go pkg/gateway/server_test.go | LC_ALL=C sort)
committed=$(git diff --name-only "$BASE" HEAD | LC_ALL=C sort)
test "$committed" = "$want"
test -z "$(git status --porcelain)"
test -z "$(git diff --name-only HEAD --)"
test -z "$(git diff --cached --name-only)"
git diff --quiet "$BASE" HEAD -- pkg/session
test -z "$(git status --porcelain -- pkg/session)"
test -z "$(git diff --name-only "$BASE" HEAD -- plans/)"
test -z "$(git diff --name-only "$BASE" HEAD -- pkg/architecture)"

test "$(git rev-list --count "$BASE..HEAD")" = "1"
for sha in $(git rev-list "$BASE..HEAD"); do
  git log -1 --format=%B "$sha" > "$WORK_TMP/msg.txt"
  scripts/check-commit-message.sh "$WORK_TMP/msg.txt"
  s1=$(grep -c '^Signed-off-by: wubin1989 <328454505@qq.com>$' "$WORK_TMP/msg.txt" || true)
  sall=$(grep -c '^Signed-off-by:' "$WORK_TMP/msg.txt" || true)
  eall=$(grep -c '^Executed-by:' "$WORK_TMP/msg.txt" || true)
  km=$(grep -c 'kmodel' "$WORK_TMP/msg.txt" || true)
  test "$s1" -eq 1
  test "$sall" -eq 1
  test "$eall" -eq 1
  test "$km" -eq 0
  files=$(git diff-tree --no-commit-id --name-only -r "$sha" | LC_ALL=C sort)
  test "$files" = "$want"
done

echo "SCOPE_AND_COMMITS_OK"
```

机器核对清单（全部满足才算 Done）：

- [ ] 开工前 `DRIFT_OK`、紧随其后的 `BOOTSTRAP_OK`（工作区干净）与 Step 0 四个 `STEP0_*_BASELINE_OK` 均通过（其中基线 4 必须精确输出 `STEP0_GATEWAY_BASELINE_OK mode=clean`，无任何重跑豁免），`START_BASE` 已记录。
- [ ] Step 1 的 `RED_VERIFY_OK` 通过：`TestUnsubscribeForgetsTheSubscription` 与 `TestChatSocketUnsubscribesNotifierOnErrorExit` 在 BASE 上是**行为红**（精确文本匹配、0 编译失败），两个 `TestUnsubscribe` 守卫在 BASE 上 PASS。
- [ ] Step 2 的 `S2_EVENT_OK` 与 `S2_WS_STILL_RED_OK` 均通过：证明 Notifier 修复后 event 全绿（含 `-race`），而 gateway ws 测试仍因缺 `server.go` defer 而行为红。
- [ ] Step 3 的 `S3_WS_GREEN_OK`（`-count=5` 5 PASS 0 FAIL）与 Step 4 全部 6 个 `GATE_*_OK` 在**提交前**通过（其中门 4.5 必须精确输出 `GATE_GATEWAY_FULL_OK mode=clean`）；在全部转绿前没有任何 `git commit`。
- [ ] Step 5 只产生 1 个提交，显式 stage 了精确 4 个文件，`COMMIT_OK` 打印且 `check-commit-message.sh` 通过；未 push、未合并用户分支（提交消息中 `go test -tags fts5 ./pkg/gateway -count=1 (ok)` 对应门 4.5 真实一次整包 `ok`）。
- [ ] 填入真实 40-hex `START_BASE` 后，`DONE_STATIC_OK`、`DONE_TESTS_FAST_OK`、`DONE_TESTS_PACKAGES_OK gw_mode=clean`、`SCOPE_AND_COMMITS_OK` 四块全部 exit 0；D3 必须精确输出 `gw_mode=clean`（**严禁**任何 `isolated-recheck` 或非 clean 的 `gw_mode` 放行）。
- [ ] `pkg/session/lock.go` 与 `pkg/session/lock_test.go` 100% 未动（12 个 `TestLocker` 绿），`plans/README.md` 与本计划文件未由 executor 修改或提交（advisor 收口时更新索引行与状态）。

## STOP conditions

出现以下任一情况，立即停下并报告（贴出相关代码块输出与 `git status`），不要自行发挥绕过：

1. **Drift 不吻合**：`# plan481: drift` 非零退出（`git diff 002ae1f2 --` 或 `git status --porcelain` 在这 4 个文件上非空，或 `notify.go` 行数/字段/`unsubWS` 计数锚不符、`pkg/session` 的 `TestLocker` 函数数不是 12）。
2. **Bootstrap 失败**：`# plan481: bootstrap` 非零退出（如主树 `third_party` 平台目录或 `dist` 缺失，或跑完 `git status --porcelain` 非空）。不要改用 `make ui`、`scripts/package-graph.sh`、`ln -sfn` 或联网拉取来绕，也不要动 `third_party/silk`。
3. **基线本身不绿（`pkg/gateway` 整包一次非 clean 即停）**：Step 0 任一 `STEP0_*_BASELINE_OK` 失败。干净基线上 `pkg/event`、`pkg/architecture`、12 个 Locker 测试必须全绿；`s0-gateway` 若 `rc != 0`、出现 `^--- FAIL:` 或 `DATA RACE` 或未输出 `STEP0_GATEWAY_BASELINE_OK mode=clean`，**第一次失败就立即命中本条 STOP**——不做任何 `-run` 隔离重跑、不做白名单、也不做整包重跑凑绿。报告完整基线日志与失败测试名清单（这属于环境或既有基线问题还是真实缺陷由 advisor 判定，不要改测试或放宽门禁）。
4. **Step 1 红态不符合精确预期**：`s1` 后编译失败、`-list` 数量不是 3 和 1、`TestUnsubscribeForgetsTheSubscription` 在基线上就 PASS、`TestChatSocketUnsubscribesNotifierOnErrorExit` 在基线上 PASS、两个守卫测试在基线上 FAIL、或失败文本不是计划写明的两句精确文本（例如 `msg.Error` 不等于 `errSkillSelectionIncomplete.Error()`，说明触发走到了别的提前返回出口）。绝不拿编译失败充当行为红。
5. **Step 2 的承重证明反转**：`s2` 后 `pkg/event` 全量或 `-race` 失败、出现 `-race` 竞态报告、或 `S2_WS_STILL_RED` 里的 gateway ws 测试在尚未加 `server.go` defer 时就提前变绿了（说明对中间态的理解有误）。停下报告，不要跳过错位直接改 `server.go`。
6. **`server.go` 改动越界或 `s3` 不稳**：`server.go` 的 `numstat` 不是 `7 0`、hunk 数不是 1、或新增行与给定 `defer` 块不完全一致；或者 `-count=5` 未做到 5 PASS 0 FAIL（出现任何一次抖动/超时都说明时序同步有未理解的缺陷，不要加 `time.Sleep` 糊住）。
7. **想动契约或越界文件**：想改任何公开方法签名（`Subscribe`/`Publish`/`Drain`/`PublishAll`/`NewNotifier`），想给 `pending` 或 `Queue` 加上限/TTL，想把 `subs` 改成无序 `map`（破坏 `TestMultipleSubscribeSameSession` 的订阅顺序投递），想新建 `*_test.go` 文件（违反 `TestTestFilesCorrespondToProductionFiles`），或需要改 4 个 in-scope 文件以外的任何文件（含 `pkg/session/**`、`plans/`、`pkg/architecture/**`、`notifyq.go`）。若发现确实需要越界文件，停下说明原因交 advisor 裁决。
8. **Locker 诱惑**：发现 `pkg/session` 或想「顺手同步」原稿 Part B 的 `drop`/`lockEntry` 代码。绝对禁止——Locker 已由 plan 523 以更强的 `releaseRef` 指针守卫实现修好，本计划对 `pkg/session` 的任何改动都是错误。
9. **锁内调 handler 或 `-race` 报警**：如果你为了「退订返回后绝不再调 handler」把 `h(event)` 挪进 `n.mu` 内，或任何测试报 data race——停下改正回「锁内只拷贝快照、解锁后调 handler」，不要靠加锁/加 sleep 掩盖竞态。
10. **`pkg/gateway` 整包门一次失败即停 / 其余绿门或提交判据连续两次失败**：Step 4 门 4.5（`gate-gateway-full`）或 Done D3（`done-tests-packages`）中 `pkg/gateway` 全量只要**一次**非 `mode=clean`（`rc != 0`、`^--- FAIL:`、`DATA RACE` 或非 clean 输出），**立即命中本条 STOP**——不适用“两次失败”宽限，绝不重跑整包或隔离 `-run` 重跑凑绿（若后续 STOP #10 报告已发出则由 advisor 决定是否重跑，executor 不得自行重跑后继续提交），也绝不删改提交消息里的 `(ok)` 掩盖。Step 4 其余 `GATE_*_OK`、Step 5 提交钩子/脚本检查、或 Done D1/D2/D4 在合理核对后仍连续两次失败亦命中本条 STOP。不要 `git reset --hard`/`git checkout --` 清空他人工作、不要 `git stash`、不要 `git commit --no-verify`、不要修改 `check-commit-message.sh`，如实报告失败日志与当前 HEAD。

## Maintenance notes

- **`Notifier.pending` 无界增长是刻意保留的产品取舍**：`event.Queue.Push`（`notifyq.go:50-51`）承诺不丢不阻塞，`server.go:2079-2085` 把 `pending` 定位为无损链兜底。
  若 owner 未来决定收敛它，正确的切入点是先给 `Notifier` 增加「会话已销毁/过期」生命周期信号（当前只有 `Drain` 删 key，而 `Drain` 只在 ws 绑定时调用），
  或在 `Publish` 进 `pending` 那一处定义可观测的丢弃指标/日志——丢弃最旧事件涉及「页面能不能丢早期通知」的产品决定，必须先经 owner 确认，不能由维护者顺手塞魔法上限。
- **退订不是「回调绝不再触发」的同步屏障**：`Publish`/`PublishAll` 在 `n.mu` 下取快照、解锁后调用，所以 `unsub()` 返回时，已拷贝完快照的在途 `Publish`/`PublishAll` 仍可能调该 handler。
  这与改动前语义一致；调用方若需更强屏障须在回调侧自己加原子开关。`server.go` 的 handler 只调 `notifQ.Push`（goroutine-safe），无需额外改动。
  维护 `Publish`/`PublishAll` 时永远保持「锁内只拷贝 handler 列表、锁外调用」，防止 handler 重入 `Publish`/`Subscribe`/`unsub()` 自锁。
- **`server.go` 里 `defer` 与显式 `unsubWS()` 如何共存**：
  1. `defer func() { if unsubWS != nil { unsubWS() } }()` 读取变量 `unsubWS` 在 **return 时刻**的值——所以退出时退订的是**最新**绑定会话的订阅；
  2. 换绑处的显式 `if unsubWS != nil { unsubWS() }`（`:2074`、`:2439`）**不能删**！defer 只在函数退出时跑一次，换绑时必须先把**旧**会话的订阅退掉再重新赋 `unsubWS = s.Notifier.Subscribe(...)`，否则旧会话订阅会一直挂着直到 socket 退出；
  3. `<-readErrors` 分支 `:1996` 的显式 `unsubWS()` 可保留也可后续精简（保留时 `sync.Once` 保证 defer 的第二次调用是原子快速路径 no-op），本计划为最小 diff 不改它。
- **删除切片元素已清尾槽**：`copy` + `list[len(list)-1] = nil` + 截断长度保证底层数组尾部不残留旧 `*notifySub` 指针，避免「历史峰值并发高、当前只剩少量订阅」时死闭包仍被 backing array 引用。将来给 `notifySub` 加字段（如过滤器、优先级）时保持这个清理顺序。
- **串行批次邻居**：本计划与排在其前的 `570`、`573`、`476`、`478`、`479`、`480`（以及已合入的 `567`/`568`）文件均不相交（见 Status `Depends on` 清单），后续若插入改动 `pkg/event/notify*` 或 `pkg/gateway/server.go`/`server_test.go` 的新计划，须重跑顶部 Drift。
- **索引与文档归属**：`plans/README.md` 的 481 行和本文件状态行由 **advisor 在收口时更新**（`plans/README.md` 可能被并行会话整文件重写，advisor 写入后需回读核对）。

## Review notes

- **Owner 裁决记录（binding，不得重开）**：2026-12-30 owner 选择 **Option 1**：本计划范围精确为 `Notifier`（`pkg/event/notify.go` + `pkg/event/notify_test.go`）加 `serveChatSocket` 的 `unsubWS` `defer`（`pkg/gateway/server.go`）及其公开行为测试（`pkg/gateway/server_test.go`）；原 Part B `session.Locker` **整体移出范围**（已由 plan 523 于 `4e29c499` + `f73c232a` 修好并在 `plans/README.md` 标 DONE/APPROVE）。`pending` 无界增长维持原稿排除边界。
- **文件名保留**：文件名仍为 `plans/481-notifier-subscriptions-and-locker-entries-are-forgotten.md`（保证 README 链接稳定）；H1 标题与正文已全部改为 Notifier + chat socket `unsubWS` 语义，正文不含任何 Part B Locker 代码或编辑。
- **刷新基线**：2026-12-30 刷新，`dev` HEAD `80d33f903105b9fcae969b0894229a4426fba302`；已实测 `git diff` 在 4 个 in-scope 文件上对 `002ae1f2` ↔ `b46f4aaff748f4a841d09f2608c4867157197ad1` ↔ `80d33f90` 全为空。`grep -rn 'Notifier{' --include='*.go' .` 实测仅 `NewNotifier` 内 1 处命中；`Subscribe` 在 BASE 已返回 `func()`；`Publish` 无返回值。

### 作者 dry-run 实证记录（2026-12-30，全部在 `/private/tmp/fb-dry-481` 真跑，非静态推演）

- **方法与环境**：在 `b46f4aaff748f4a841d09f2608c4867157197ad1` 新建 detached worktree `/private/tmp/fb-dry-481`（跑完在 `finally` 中 `git worktree remove --force` 删除；已断言 `002ae1f2`、`b46f4aaf`、`80d33f90` 三者在这 4 个文件上的 diff 全为空）。用 `fb_plan_blocks` 的 `parse_plan`/`apply_blocks`/`bash_with` 从**保存后的最终计划文件**读取块并回放；所有 21 个 bash 块先过 `/bin/sh -n` 再由 `/bin/sh <script_path>` 执行（不嵌套 `sh -c`、不开 `pipefail`、每个 `subprocess.run` `timeout=170`），全程 `GOPROXY=off` 离线通过（未联网）。共 40 项正/负检查记录全部 PASS。
- **Drift 与 Bootstrap**：`drift` 打印 `START_BASE=b46f4aaff748f4a841d09f2608c4867157197ad1` 与 `DRIFT_OK`；`bootstrap` 连跑两次均 `BOOTSTRAP_OK`（第二次幂等），内部 `git status --porcelain` 断言均为空。
- **Step 0 干净基线（全部在 `s1` 之前）**：`STEP0_EVENT_BASELINE_OK`（`-list '^TestUnsubscribe'` 为 0，全量 `ok`）、`STEP0_LOCKER_BASELINE_OK`（12 个 `TestLocker` 全 PASS、`pkg/session` 零 diff）、`STEP0_ARCH_BASELINE_OK`（`ok`）、`STEP0_GATEWAY_BASELINE_OK mode=clean`（`-list '^TestHandleChatWS'` 实测 22 个，全量 `ok` 0 FAIL）。
- **Step 1（`s1`）精确预修复 RED**（Verify 块本身 exit 0，打印 `RED_VERIFY_OK event_rc=1 event_pass=2 event_fail=1 ws_rc=1 ws_pass=0 ws_fail=1`；`-list` 先证明两测试包在 BASE 编译通过、选中数恰为 3 和 1）：
  - `./pkg/event -run '^TestUnsubscribe' -count=1 -v`：内部 `go test` `rc=1`，3 个 `=== RUN`，`top_pass=2`、`top_fail=1`，0 个 `build failed`/`[setup failed]`/`undefined:`。精确失败行 `100 subscribe/unsubscribe pairs left 100 slot(s) behind, want 0`（来自 `TestUnsubscribeForgetsTheSubscription`）；`TestUnsubscribeIsIdempotent` 与 `TestUnsubscribeKeepsTheOrderOfTheSurvivors` 在 BASE 上 PASS（守卫，未冒充红）。
  - `./pkg/gateway -run '^TestChatSocketUnsubscribesNotifierOnErrorExit$' -count=1 -v -timeout=60s`：内部 `go test` `rc=1`，`top_pass=0`、`top_fail=1`，0 编译错误，精确失败行 `event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1`（测试本体 `0.00s` 内确定性失败，无 sleep；已通过 `errSkillSelectionIncomplete.Error()` 断言证明到达 `:2479` 出口）。
  - `s1` 结束时 `HEAD` 仍等于 `START_BASE`（未提交）。
- **Step 2（`s2`）Notifier 绿 + gateway 仍红的双层证明**：`s2-event` 通过（`S2_EVENT_OK`：全量 `ok` 与 `-race` 全量 `ok`、3 个 `TestUnsubscribe` 3 PASS 0 FAIL）；`s2-ws-still-red` 通过（`S2_WS_STILL_RED_OK ws_rc=1 ws_pass=0 ws_fail=1`，仍是同一行死队列吞事件失败文本，证明缺 `server.go` defer 时 `notify.go` 修复不会顺带治好 socket 泄漏）。`HEAD` 仍未动。
- **Step 3（`s3`）转绿与稳定性**：`s3-ws-green` 通过（`S3_WS_GREEN_OK runs=5 pass=5 fail=0`，`-count=5 -v` 恰好 5 个顶层 PASS、0 FAIL），内部预提交工作区 `numstat`=`7 0`、hunk=1、4 文件范围断言通过；`gate-chat-ws` 另验证 `-race` 焦点测试绿与 22 个既有 `TestHandleChatWS` 22 PASS 0 FAIL。
- **提交前 6 个 Step 4 全绿门（串行、全部一次绿）**：`GATE_VET_GOFMT_OK`（`go vet` 三包 exit 0、`gofmt -l` 4 文件空）、`GATE_EVENT_OK`（`pkg/event` 普通与 `-race` 全量 `ok`）、`GATE_CHAT_WS_OK`、 `GATE_LOCKER_OK`（12 个 Locker 绿、`pkg/session` 零 diff）、`GATE_GATEWAY_FULL_OK mode=clean`（全量直接 `ok`）、`GATE_ARCH_OK`（全量直接 `ok`，无共享基线文件）。
- **交叉矩阵与变异反证（在独立一次性 worktree 中真跑）**：
  - 矩阵：`OLD notify.go`（`$BASE` 原版）+ `NEW server.go`（只加 `unsubWS` defer）-> `TestChatSocketUnsubscribesNotifierOnErrorExit` **PASS**（`rc=0`）。证明 `server.go` defer 单独存在时既安全又足以修好 socket 泄漏（旧置 nil 退订同样幂等）。
  - 最终树变异：在已完成 `s1`+`s2`+`s3` 的最终树上**只删掉 `server.go` 的 `unsubWS` defer 块**，焦点测试立即 **FAIL**（内部 `go test rc=1` 与死队列失败文本均被断言命中）——再次独立确认该 defer 承重且测试能抓住它的缺失。
- **提交与 Done（正例全 `rc=0`）**：`# plan481: commit` 打印 `COMMIT_OK`，`scripts/check-commit-message.sh` 对提交前后 message 均 exit 0；`git diff --numstat "$BASE" HEAD` 精确为：
  - `47	26	pkg/event/notify.go`（95 + 21 = 116 行）
  - `82	0	pkg/event/notify_test.go`（纯追加）
  - `7	0	pkg/gateway/server.go`（hunk=1）
  - `65	0	pkg/gateway/server_test.go`（纯追加）
  合计 `4 files changed, 201 insertions(+), 26 deletions(-)`。填真实 40-hex `BASE` 后：`DONE_STATIC_OK`、`DONE_TESTS_FAST_OK`、`DONE_TESTS_PACKAGES_OK gw_mode=clean`、`SCOPE_AND_COMMITS_OK` 全部 exit 0；`rev-list --count "$BASE..HEAD"` 恰为 1。
- **Done/Scope 反证（13 个负例全部按预期非零退出，均实测 `rc=1`）**：
  - `done-scope` 与 `done-static` 未替换 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` 占位符（各 1 项，共 2 项）；
  - `pkg/event/notify.go` 未提交脏改（scope/static 各 1，共 2 项）；未提交在 `pkg/session/lock.go` 末尾加换行（scope/static 各 1，共 2 项）；
  - 用 `git commit --amend` 把 `pkg/session/lock.go` 改动合进那唯一提交（`rev-list` 数仍为 1，scope/static 各 1，共 2 项——证明文件级与 `pkg/session` diff 检查独立承重，不是靠提交数拦截）；
  - 用 `git commit --amend` 把额外 `plans/999-fb481-negative-dummy.md` 合进那唯一提交（`rev-list` 数仍为 1，scope/static 各 1，共 2 项——`git diff --name-only "$BASE" HEAD -- plans/` 与 `diff-tree` 检查承重）；另加 1 个第 2 提交（`rev-list --count` 变 2）负例 1 项；
  - 去掉 `Signed-off-by` 的提交 1 项（已实测 `check-commit-message.sh` 单独对该 message 返回 0——缺 signoff 是由本计划的 `Signed-off-by` 计数断言抓到的，不是靠外部脚本）；
  - `Executed-by: qoqo/kmodel@max` 提交 1 项（已实测 `check-commit-message.sh` 单独对该 message 返回 0——脚本正则本身允许字面 `kmodel`，是由本计划 `km == 0` 断言抓到的，证明该断言不可省）。
- **全量 `pkg/gateway` 隔离重跑分支自测（用计划块自身的 `if/fi` 原文 + 合成日志验证）**：正例合成 2 个真实可通过的 gateway 测试名 -> `GATE_GATEWAY_FULL_OK mode=isolated-recheck n=2 count=3` 通过（`passn == 3*n` 精确匹配）；负例合成不存在的测试名 `TestDoesNotExistXYZ` -> `go test -run` 零匹配返回 0 但 `passn=0 != 3` 被拦住（块 `rc=1`）；负例含 `panic:` 日志 -> 直接非零退出不进 recheck。实测干净基线整包 `pkg/gateway` 在本机多负载并发下 11 次中 10 次 `mode=clean`、1 次撞既有负载 flake（另做 8 次连续基线压测 8/8 全绿），`plans/README.md` 也记载过 `pkg/gateway` 整包满载下的 `TempDir` 清理与限流偶发 flake，因此采用「clean 优先 + 严格非白名单隔离复跑 + 强制报告 `names`」口径；核心回归测试仍全部零重试硬门。
- **清理与作者树卫生**：所有 dry/neg worktree 与临时脚本目录均已删除，计划块 `trap` 自清的 scratch `GOTMPDIR`/`FOREBRAIN_HOME`/log 目录零残留（已 `glob` 核实 `/private/tmp/fb481-*` 无计划块残留）。作者 worktree 全程未跑 `git add`/`git commit`/`git reset`/`git checkout`，`git status --porcelain` 恰为单行 ` M plans/481-notifier-subscriptions-and-locker-entries-are-forgotten.md`。

### 与 explorer 报告 / 原稿的偏差及理由（均为实测后落定）

1. **`notify.go` 用 3 段定点 `BEGIN EDIT` 替换整文件覆盖，并清尾槽使行数为 116 而非 114**：
   `s2-notify-subscribe-and-subtype`（struct + `NewNotifier` + `Subscribe`）、`s2-notify-publish`、`s2-notify-publishall` 三段精确 `Find` 各 1 次命中，比 95 行整文件替换小得多、不易脆断。删除循环处用
   `copy(list[i:], list[i+1:])` / `list[len(list)-1] = nil` / `list = list[:len(list)-1]`（3 行）替代 explorer 原稿 1 行的 `list = append(list[:i], list[i+1:]...)`：
   只用内建 `copy`（保持 `import ("sync")` 不变），且**真正清空底层数组尾部槽位**（explorer 2.5 自己指出 `append` 版会在 `newLen` 处留一个重复指针，峰值并发高时会残留死 `*notifySub` 引用）。
   结果是 **116 行**（114 + 2），`pending` 行、`^func ` 行、import 行 diff 实测全为空；Done 的 `wc -l` 断言写实测值 `116` 并加了两行 `copy`/清尾锚点计数（各 1）。
2. **`server.go` defer 注释去掉 explorer 的「Part A / nil-slot」内部行话，按 sibling 风格写成 7 行（`+7/−0`）**：
   explorer 5C 的 `new_string` 带 4 行注释且注释里写「Part A wraps it in sync.Once」「nil-slot unsubscribe」，把计划内部代号写进生产代码不妥；本计划改为 2 行直接说明语义的注释 + 与 `unsubMCPStatus`/`unsubPeerTree` 同构的 5 行 nil-safe `defer func()`，合计 **7 行新增、0 删除、1 hunk**（`numstat` 精确 `7	0	pkg/gateway/server.go`，Done 还逐行比对全部 7 行 `+` 内容）。因此没有照搬 `~+3` 的粗略估计，而是按实测 `7` 断言。`if unsubWS != nil {` 计数从基线 3 变 **4**，`unsubWS()` 计数从基线 3 变 **4**，均已断言。
3. **`Subscribe` 签名在 BASE 上已经返回 `func()`，本计划零签名变化（不是新增返回值）**：实测 BASE `Subscribe(sessionID string, h NotifyHandler) func()` 已返回退订闭包，新实现返回同类型闭包，所以 `notify.go` 的 `^func ` 行 `diff` 为空（Done 同时断言 `+/-func ` 行为空与 `git show "$BASE:..."` 的 `^func ` 列表 `diff` 无差异），未盲写“有签名变化”。
   同理 `Publish` 在 BASE 上**无返回值**（`delivered` 是局部变量），因此 gateway 测试用 `Drain` 的长度（`len(got) == 1`）与 `EventKind` 断言，未写成对 `Publish` 返回 bool 的断言。
4. **`map[string][]*notifySub` 出现次数是 2 不是 1**：一处在 `Notifier.subs` 字段类型（`subs    map[string][]*notifySub` 计数 1），另一处在 `NewNotifier` 的 `make(map[string][]*notifySub)`。Done 同时精确断言 `subs` 字段串计数 `1` 与 `map[string][]*notifySub` 字符串计数 `2`，避免把 2 误断成 1 造成假红。
5. **gateway 测试代码细节按真实源码落定**（explorer 报告到 866 行止，5C.4 给的是设计要点而非整段 Go 函数体）：
   - 用 `httptest.NewServer` 本地升级 websocket 后直接调 `s.serveChatSocket(r.Context(), c, wsConnOptions{stdio: true})`；已 grep 核实 `stdio` 全生产代码只在 `:1781` 读一次（仅跳过 `newWSRelay`/`defer relay.stop()`），`opts.internal` 为 false 仍发 `connected` 首帧，`HandleChatWS` 的 origin/token 检查不干扰，也不需要 DB/LLM fixture；
   - 只发一帧 `start_run`（`Content: "hi"`, `SkillName: "name-without-path"`, `SkillPath` 缺省 `""`），不再先发 `bind_session`：`start_run` 在 `:2443` 自己先 `Subscribe` 再在 `:2479` 失败返回；若先发 `bind_session` 还会多依赖 `writeSessionEventSnapshot` 的帧（`:1680` 发的是 `Message: "subscribed"` 而缓存项才是 `"bound"`），单帧更简更稳；
   - JSON 字段名按 `wsClientMsg`/`wsClientMessage` 真实 struct tag（`op`、`request_id`、`session_id`、`message.content`、`message.skill_name`）；Go 测试用同包 `wsClientMsg` 结构体序列化，字段名由编译器保证；
   - 断言 `msg.Error == errSkillSelectionIncomplete.Error()` 钉住确实走到 `resolveExplicitSkillSelection` 半选择报错出口（`:2475-2479`）；然后继续读到非 nil 读错误（由 `:1445` 最后执行的 `defer c.Close()` 触发），再做 5s 上限的 `<-done` 非阻塞通过检查（正常立即通过、零 `time.Sleep`），最后公开 `Publish` + `Drain`。
6. **Done 基线与 shell 陷阱清理**：
   - explorer 5B 的 `git diff HEAD`（提交后恒空 = 假绿）和跨块共享 `/tmp/arch-before.txt` 全部去掉：Done 的提交差异全部用字面量 40-hex `BASE`（占位符 `<PASTE_YOUR_40_HEX_START_HEAD_HERE>` + `case` 非 hex 拒绝 + `${#BASE} = 40` + `git cat-file -e` + `git merge-base --is-ancestor`），配 `git diff "$BASE" HEAD` 与干净 `git status --porcelain`；`git diff --name-only HEAD --` 仅用于查「工作区无未提交 tracked 改动」（与提交差异 `$BASE..HEAD` 检查分开，不承担范围证明）。
   - 所有 `grep -c` 在 `$()` 内带 `|| true`；正则用 `grep -E`、Go `-run` 用 RE2 裸 `|`（无 `\|`）；Markdown 表格单元格内零 `|` 正则命令。
   - `grep '^func '` 提取走 `diff` 前已先 `git cat-file -e "$BASE^{commit}"` 验过提交存在。
7. **提交标题 scope 与 footer 规则**：
   - 实测 `scripts/check-commit-message.sh` 的 scope 正则是 `([a-z0-9._/-]+)`，**不接受逗号**，故 `fix(event,gateway): ...` 会被拒；采用 `fix(gateway): unsubscribe chat socket notifier and allow notifier unsubscribe`（75 字符，实测脚本 exit 0）。
   - **单次提交放在 Step 4 全绿之后**（Step 1 刻意 event/ws 双红、Step 2 刻意 gateway ws 仍红，均不提交）。
   - `Executed-by:` 默认 `qoqo/Kimi-K3.2-Flash@max`（按本次派发），正文明确规则：执行器自身 UI footer 的 `Model@Effort` 若不同则逐字替换为自身值，绝不写 `kmodel`；提交后与 scope 块断言 `Executed-by:` 计数为 1、`kmodel` 计数为 0 并由 `check-commit-message.sh` 校验 `<provider>/<Model>@<effort>` 格式（不把固定字符串写死成唯一合法值，以免执行器真实 footer 不同时误伤）。
8. **注释纠错已按 explorer 2.2 折入**：`notify.go` 的 `sync.Once` 注释与 `TestUnsubscribeIsIdempotent` 的 doc 注释都已改成真实理由（原子快速路径 + `server.go` 显式调用与 defer 双调场景），删掉原稿「按指针身份删除第二次调用会删别人」的错误说法；`TestUnsubscribeForgetsTheSubscription` 保持 `%d` 格式化占位（作者用 `parse_plan` 提取块与源码片段逐字节比对过，防手抄 typo）。
9. **串行批次顺序**：Status `Depends on` 写明排在 `567`/`568`（已合入）与 `570`、`573`、`476`、`478`、`479`、`480` 之后，逐项核对各自 `Scope`/README 范围文件均不碰本计划 4 文件，并标注需冷评审门禁。`plans/README.md` 与本计划文件全程 advisor-owned。

- **README 481 行建议摘要单元格（`README_SUGGESTED_ROW_DESCRIPTION`，供 advisor 收口替换第 2 列）**：

  `**Notifier 订阅与 chat socket 退订收敛（两层生命周期各修一处）**：①pkg/event/notify.go 的 subs 由 map[string][]NotifyHandler 改为 map[string][]*notifySub，退订闭包由 sync.Once 包住、按指针身份定位压缩切片并清尾槽、len(list)==0 时删 map key，Publish/PublishAll 仍先解锁再调 handler；②pkg/gateway/server.go 的 serveChatSocket 在 var unsubWS func() 后补 nil-safe defer（LIFO 先于 c.Close() 执行），覆盖 :2057/:2123/:2479 等原先漏调 unsubWS() 的 return 路径，消除非 nil handler 往死 notifQ 无限堆积且事件绕过 pending 的泄漏。新增 4 个测试（notify_test.go 3 个，其中 1 个真行为红到绿；server_test.go 1 个公开 Publish/Drain 行为红到绿，且独立证明 server.go defer 承重）。原 Part B Locker 已由 plan 523（f73c232a）修好，经 owner 2026-12-30 Option 1 裁决移出，pkg/session 零改动（12 个 Locker 测试原样绿）；Notifier.pending 无界增长为保留的无损产品取舍，明确不改。`
  同行建议 `Category` 改为 `Bugfix（event/gateway）`，`Priority` 保持 `P2`，`Effort` 改为 `M`（与本文件 Status 的 `M` 一致），`Risk` 保持 `MED`，链接列文件名不动。

- **README 收口建议（advisor 专用，executor 不改 `plans/README.md`）**：
  `plans/README.md` 表格列为 `| Plan | Title | Category | Status | Priority | Effort | Risk |`（7 列），文件名链接列 `[481-notifier-subscriptions-and-locker-entries-are-forgotten](481-notifier-subscriptions-and-locker-entries-are-forgotten.md)` 保持不变。
  建议更新：`Category` 改为 `Bugfix（event/gateway）`，`Priority` 保持 `P2`，`Effort` 改为 `M`，`Risk` 保持 `MED`，`Status` 按执行/评审结果更新（如 `DONE`），`Title` 摘要单元格替换为下文报告给出的 `README_SUGGESTED_ROW_DESCRIPTION`（Notifier 指针身份退订删空键 + chat socket `unsubWS` `defer`，写明 Locker 移出范围/523 已 DONE 与 4 个新测试、`pending` 边界不变）。

### 独立冷读评审与修订记录（advisor 记录）

- **第 1 个完整冷读轮次（全新独立 `subagent_type="plan"` 评审，未参与起草）**：`VERDICT: REVISE`，唯一 finding **F1（HIGH）**；计划文件 sha256 首尾 `53c482cf8f4bafb339f240c7f73b3830b5c99f5deea035942e4a105e314c06c8`、正文 sha256 `7d7bbe8367feaeac342a333d4377e8913b080b4d451e19c67b60d30b109541c7`、评审时 `EXEC_DIGEST` `f91d3f29315f8d21029baa2034ecc1fb23d512fb923faec198c7598de92fc66d`（首尾不变）。
  - 评审除 F1 外全部独立实测通过：双解析器 6 EDIT（`s1=2,s2=3,s3=1`）/21 bash 逐字节一致、21 `/bin/sh -n`、顺序 `Find` 全 1、路径集 == Scope == D4 `want`；BASE 因果链核实（BASE `unsubscribe` 只 `list[idx] = nil`，slice 长度与 map key 永留 → 100 对后 `len(n.subs["churn"])==100` 槽位红；`Publish`/`PublishAll` 锁内快照、解锁后调 handler；全仓 `Notifier{` 仅 1 处）；`server.go` `defer c.Close()` 在 `:1445` 最先注册最后执行 → 新 `unsubWS` defer 在 `c.Close()` 前执行（客户端观察到关闭即 happens-after 退订），换绑 `:2074`/`:2439` 与 `<-readErrors` `:1996` 显式调用靠指针查找 + `sync.Once` 双调安全；反向矩阵 `OLD notify.go + NEW server.go` 实测 ws 测试 5/5 PASS（解释了为何 defer 单改也消 ws 症状）与 `s2` `NEW notify.go + OLD server.go` ws 仍红互证。
  - 评审全链路原块干跑：`DRIFT_OK`、Bootstrap 两次 `BOOTSTRAP_OK`、Step 0 基线（`mode=clean`、Locker 12、`pkg/architecture` ok）、`s1` 双红精确文案（event `100 subscribe/unsubscribe pairs left 100 slot(s) behind, want 0`、ws `drained 0 event(s), want 1`）、`s2` `S2_EVENT_OK` + `S2_WS_STILL_RED_OK`、`s3` `S3_WS_GREEN_OK`（5/5）、Step 4 六门全绿（`numstat` `47 26`/`82 0`/`7 0`/`65 0`、`notify.go` 116 行、测试 0 删除、import 0 diff）、Step 5 单提交 `51241d56`（+201/−26）与 D1–D4 全绿；31 次 Done 负例运行全部 `rc=1` 无成功标记（含隔离证明 `kmodel` 与缺 signoff 守卫承重、仅 2 提交合法内容仍被 `rev-list count==1` 拦下）。
  - 评审额外实测（临时探针测后删）：`-race -count=20` ws 测试 20/20 PASS 0 DATA RACE（墙钟 24.54s）；重入测试（handler 同步自退订 + 重入 `Publish`/`PublishAll`，含 16 goroutine churn）`-race` 15/15 PASS 无死锁；goroutine 泄漏检查通过；变异 Mut 1a/1b 证明「删空 key」与「截断赋值」各自被断言独立承重；Mut 3（`server.go` 回 BASE 保留新 `notify.go` 与新测试）ws 测试 `rc=1` 精确红而 `pkg/event` 61 顶层全绿（defer 独立承重再证）。非阻断事实记录：尾部 `= nil` 清尾槽与 `sync.Once` 未被行为单测单独区分，但分别被 D1 精确 grep 锚（`list[len(list)-1] = nil`、`once.Do`）静态钉住，且代码本身为标准正确写法（评审据此未开 finding）。
- **F1 内容与评审实证（HIGH，真实 Go 端到端证明可掩盖跨测试干扰）**：`s0-gateway`（Step 0 基线 4）、`gate-gateway-full`（门 4.5）与 `done-tests-packages`（Done D3）三个全量 `pkg/gateway` 块允许**任意** `1<=n<=10` 个非固定白名单失败测试在 `-run '^(names)$' -count=3` 隔离重跑全过后以 `mode=isolated-recheck` / `gw_mode=isolated-recheck(...)` 放行；Done 勾选清单与 D3 明确接受非 clean `gw_mode`；块内无 `DATA RACE` 检查；提交消息第 1402 行无条件写 `go test ... ./pkg/gateway -count=1 (ok)`。评审用**真实 `go test`（零打桩）**在临时提交 `58837178`（仅测试纯追加两个并行测试：culprit C 与 victim V 并发时 C 污染共享状态使 V 在全包失败，V 被单独 `-run` 时 C 不在场故 3 连 PASS）证明：内层全量 `./pkg/gateway` 明确 `FAIL`，但原 `gate-gateway-full` exit 0（`mode=isolated-recheck n=1 ...`），且**四个 Done 块全部 exit 0**（D3 打印 `DONE_TESTS_PACKAGES_OK gw_mode=isolated-recheck(...)`）。机制直接命中 481：隔离 `-run` 排除了并发干扰源/订阅发布者本身，会掩盖 Notifier 与 socket 生命周期改动引起的跨测试干扰（而其它 `Publish`/`PublishAll` 消费者如 `agents_api_test.go`、`api_extra_skills_test.go` 不在 22 个 `TestHandleChatWS` 零重试硬门内）。评审同轮全量真实跑 3/3 都是 `mode=clean`，证明无需兜底即可落地。
- **F1 修订（advisor 已落盘，接受 F1 并加严到一次即停）**：
  1. 三个 bash 块（`s0-gateway`、`gate-gateway-full`、`done-tests-packages`）**整体删除 `else` 隔离重跑分支**：改为硬性要求内层全量 `rc`/`rc1` `= 0`（否则打印错误说明并 `exit 1`）、`^ok[[:space:]]` 计数 1、`^--- FAIL:` 0、**新增 `DATA RACE` 计数 0**、`build failed`/`[setup failed]`/`undefined:`/`^panic:` 0；只输出 `STEP0_GATEWAY_BASELINE_OK mode=clean` / `GATE_GATEWAY_FULL_OK mode=clean` / 字面 `echo "DONE_TESTS_PACKAGES_OK gw_mode=clean"`。
  2. 同步散文与判据：Step 0 门禁口径段（改为严格 clean-only 契约并写明跨测试干扰机理与禁止整包/隔离重跑凑绿）、门 4.5 前散文、D3 标题与说明（精确 `DONE_TESTS_PACKAGES_OK gw_mode=clean`）、机器清单第 1/4/5/6 条（明确要求三个 `mode=clean`/`gw_mode=clean` 精确输出且禁止任何 `isolated-recheck`）、Step 5 提交前散文（明确门 4.5 必须 `GATE_GATEWAY_FULL_OK mode=clean` 通过才允许提交，保证 line 1402 `(ok)` 恒真）。
  3. STOP 收紧防「重跑一次变绿就提交」：STOP #3 改为基线 `pkg/gateway` **一次非 clean 立即 STOP**（不隔离重跑、不白名单、不整包重跑）；STOP #10 改为门 4.5 与 Done D3 的 `pkg/gateway` 全量**一次非 clean 立即 STOP**（明确不适用“两次失败”宽限、executor 不得自行整包重跑后继续提交、不得改提交消息 `(ok)`），其余绿门/提交检查/其余 Done 项仍保留合理核对后连续两次失败 STOP 规则；STOP 编号仍为 1–10 连续无悬空。
  4. 未改任何 `EDIT` 代码块（6 个 `EDIT` 与原批准内容逐字不动），未改零重试聚焦/`-race`/22 `TestHandleChatWS`/Locker/`pkg/architecture` 门。上方「作者 dry-run 实证记录」里关于旧 `isolated-recheck` 分支合成自测的行（作者记录段 line ~1756）是**修订前草稿的历史记录**，保留作历史如实记账，已被本节修订取代，executor 以 Steps/Done 现行块为准。
  5. **advisor 修订后机械自检（已实跑通过）**：`parse_plan` 仍 6 EDIT + 21 bash，21 个标记唯一且全部 `/bin/sh -n` 通过；全部 21 个 bash 块内 `isolated-recheck`/`recheck.XXXXXX`/`passn` 均为 0；用 PATH 前置 `go` 桩对 3 个修改块各跑 `clean` / `one-fail` / `race-text`（含 `DATA RACE` 文本但 `rc=0`）共 9 例：clean 三例精确输出对应 `mode=clean`/`gw_mode=clean` 且 `rc=0`；6 个失败/竞态例全部非零退出、无 OK 标记、**`-run` 调用次数为 0**，`go test` 调用数精确符合「一次整包失败即停（不继续跑后续 arch/recheck）」预期。
- **F1 聚焦闭环结论（原审者 `subagent_continue` 复核，不计新完整轮）**：**`VERDICT: APPROVE`，`F1 | CLOSED`，直接由本次修订引起的回归 finding 为 `none`**。复核前后文件 sha256 均为 `1909818b1b3feea73b34c679e48422738d3bc4e748d39930ac01aca49275bd00`、正文（自 `> **Executor instructions**` 起）sha256 均为 `316a4a20b78574ef38035426755bda42b4fae89847cd62c91218a404a7b4f34b`、`EXEC_DIGEST` 均为 `8b82cc92c2697fd2db5dcd2f781165925849e44644ebecab218ba1125c33a01d`、`EDIT_ONLY_SHA256` 均为 `f02dcaaee3ac10dda617bdaf87790ecd436d6f3dceb1bd847dbdf854ad8d0f16`（证明 6 个 `EDIT` 与批准代码逐字节未变）。本节追加闭环记录后 `EXEC_DIGEST` 复核不变。
  - 闭环独立实测（全新 `git clone --no-hardlinks` 两处临时 clone，真实 `go test` 零打桩，`GOPROXY=off` 且不动 `GOSUMDB`）：
    - 干净落地全链：`DRIFT_OK`/`BOOTSTRAP_OK`、`s0-gateway` 在干净 clone `STEP0_GATEWAY_BASELINE_OK mode=clean`（内层全量 `ok` 20.232s、`DATA RACE` 0）；按 `s1`/`s2`/`s3` 应用后 `S3_WS_GREEN_OK` 与 Step 4 六门原块全过（`GATE_GATEWAY_FULL_OK mode=clean`，内层全量 `ok` 20.305s），Step 5 单提交 `COMMIT_OK`，D1–D4 全过（D3 精确唯一 OK 标记 `DONE_TESTS_PACKAGES_OK gw_mode=clean`，D4 `SCOPE_AND_COMMITS_OK`）——新加的 `DATA RACE` grep 在真实干净日志上零误伤。
    - **原跨测试干扰反例复测（同一真实并发 culprit/victim 场景，无打桩）**：把纯测试追加的 culprit/victim 两个并行测试 amend 进单提交后（恰好 4 个 scope 文件、签核齐全），更新后的 `gate-gateway-full` 原块 **exit `rc=1`、0 个 `GATE_GATEWAY_FULL_OK`、0 个 `isolated-recheck`、列首 `--- PASS:` 为 0（完全没跑任何隔离重跑）**，日志只有 1 次内层整包 `FAIL`；Done 序列中 D1/D2/D4 照常过（scope 未变）而 **D3 单独拦住 Done**（`rc=1`、无 `DONE_TESTS_PACKAGES_OK`、列首 `--- PASS:` 为 0、且在网关检查处即停、输出中 `pkg/architecture` 行数为 0）。移除干扰测试恢复干净后 `gate-gateway-full` 与 D3 再次精确输出 `mode=clean`/`gw_mode=clean` 并 `rc=0`，最终 D4 复核 `SCOPE_AND_COMMITS_OK`。
    - **顺带捕获并如实拦截一次既有基线负载 flake（非本修订缺陷）**：第一个干净 clone 未改任何代码的 pristine BASE 上，`s0-gateway` 首次全量跑撞上 1 条既有负载 flake `TestInternalChatWSServesOnlyItsOwnSession`（`t.TempDir` 清理 `unlinkat ...: directory not empty`，`plans/README.md` 已记载为 `pkg/gateway` 全包负载偶发 `TempDir RemoveAll cleanup` 预存 flake，当时机器 load average 18.25），块按预期**一次即 `rc=1` 拒绝、无重跑无 OK 标记**（同时构成 `s0-gateway` 的真实 Go fail-closed 负例实证）；第二个干净 clone pristine 基线一次 `mode=clean`。非干扰全量跑统计：干净全量 7 次 `mode=clean` + 1 次上述预存 TempDir 负载 flake 被正确拦截；3 次人为干扰全量全部被确定性 `rc=1` 拦截。
  - **执行期运维提示（advisor 知悉并执行）**：本计划 `s0-gateway`（STOP #3）与门 4.5 / D3（STOP #10）严格执行「一次非 clean 即停、executor 绝不重跑」。若 481 源码执行时撞上上述已记载的 `pkg/gateway` `TempDir RemoveAll cleanup:` 负载 flake 而触发 STOP #3 或 STOP #10，属**设计内 fail-closed 交 advisor 裁决**，不是执行器改计划或自行重跑的理由；届时由 advisor 核原始日志确认仅含该已知 `t.TempDir` 清理签名且 0 断言失败、确认无越界后，决定是否授权一次有监督的原块重跑（并尽量错开高负载时段）。两个闭环 clone、脚本与临时日志已全部删除（`/private/tmp` 无 `fb481-*`/`fb-review481-close-*` 残留），所有后台 PID 已退出，主 checkout 未动。
- **门禁状态（advisor）**：481 冷读门禁共 **1 个完整独立轮次**（REVISE，F1 HIGH）+ **1 次同审者聚焦闭环**（APPROVE，F1 CLOSED，无新增 finding）→ **现已 APPROVE，具备执行条件**（按 owner 顺序排在 479 与 480 之后串行执行；执行时 `done-scope` 占位 `BASE` 用开工 `START_BASE` 字面 40 hex）。


## Implementation Status

- **Verdict**: **APPROVE（已合并 `dev`，未 push）**。独立冷读 1 个完整轮 APPROVE（round 1 `REVISE` F1 HIGH：全量 `pkg/gateway` 隔离重跑兜底可把真实跨测试干扰放成 `isolated-recheck` 假绿；advisor 在 `s0-gateway`/`gate-gateway-full`/`done-tests-packages` 删除全部重跑分支改严格 clean-only 并加 `DATA RACE` 检查，原审者真实 Go 反例聚焦闭环 `APPROVE`、F1 CLOSED）。源码执行 0 修订轮（执行器首轮 21 块全过、三次全量 `pkg/gateway` 均一次 `mode=clean` 零重跑；advisor 复核 `APPROVE` 后 `--ff-only` 合入）。
- **Worktree / branch**: `.worktrees/exec-481-notifier` / `exec-481-notifier`（合并与复核完成后已 `git worktree remove --force` / `git branch -d` / `git worktree prune` 删除；`git worktree list` 只剩主检出；未 push）。
- **BASE / commit**: `START_BASE = ef0a19a4930cc89f1d594c2679662339dda9e4b7`（含 476/478/479/480），唯一一笔提交 **`80d0dd9548120d05782fbe1ea3054eab0371a440`**（`fix(gateway): unsubscribe chat socket notifier and allow notifier unsubscribe`），精确 4 文件 `numstat`（与计划/作者干跑完全一致）：`47 26 pkg/event/notify.go`、`82 0 pkg/event/notify_test.go`、`7 0 pkg/gateway/server.go`、`65 0 pkg/gateway/server_test.go`（+201/−26），提交后 `git status --porcelain` 空、`pkg/session` 与 `pkg/architecture` 和 `plans/` 零 diff。trailer：`Signed-off-by` 精确 1/总 1、`Executed-by: qoqo/Kimi-K3.2-Flash@high` 1、`kmodel` 0，官方 `scripts/check-commit-message.sh` 通过。
- **执行与字面替换**：计划 `EXEC_DIGEST` 首尾均 `8b82cc92c2697fd2db5dcd2f781165925849e44644ebecab218ba1125c33a01d`；6 个 `EDIT` 由 `edit_file` 按 `s1`(2) → `s2`(3) → `s3`(1) 应用；21 个 `# plan481:` bash 从只读主计划提取为 `/private/tmp` 脚本以 `/bin/sh` 逐块执行（每条命令 `cd` 到分配 worktree）。仅在运行脚本副本做 3 处许可替换：`commit` heredoc `Executed-by` 改 `@high`（1 处）、`done-static`（D1）与 `done-scope`（D4）块内第 3 行 `BASE='<PASTE_YOUR_40_HEX_START_HEAD_HERE>'` 换字面 `START_BASE`。红测试阶段未提交，Step 4 六门全绿后才在 Step 5 提交 1 笔，随后按 Done 散文 D1→D4 跑 Done。
- **advisor 独立复核（全部亲跑/亲自核对）**：
  1. 从 `START_BASE` git blob 顺序回放 6 个 `EDIT`（每块 `count(Find)==1`），所得 4 文件与提交 `80d0dd95` 的 4 个 blob **逐字节相等**；`rev-list` 恰 1 提交、numstat 四行精确匹配、porcelain 空、`pkg/session`/`pkg/architecture`/`plans` 零 diff。
  2. 逐一读取执行器保留的 21 个 `/private/tmp/fb481-exec-<slug>.out` 真实输出文件，核对全部 21 个声明成功 marker（含 `STEP0_GATEWAY_BASELINE_OK mode=clean`、`GATE_GATEWAY_FULL_OK mode=clean`、`DONE_TESTS_PACKAGES_OK gw_mode=clean` 及 `S2_WS_STILL_RED_OK` 精确中间红态）全部真实在日志中；核完后已由 advisor 清理这 42 个临时 `.sh`/`.out` 文件（执行器 block 自带 `trap` 清内部临时目录，无 `fb481-*` trap 残留）。
  3. **advisor 亲跑重跑 4 个 Done 原块**（均自包含不依赖保留状态目录，在提交后的 worktree 根目录跑，D1/D4 仅运行文本替换字面 `START_BASE`）：`done-static` `rc=0`（`DONE_STATIC_OK`）、`done-tests-fast` `rc=0`（`DONE_TESTS_FAST_OK`）、`done-tests-packages` `rc=0`（`DONE_TESTS_PACKAGES_OK gw_mode=clean`）、`done-scope` `rc=0`（`SCOPE_AND_COMMITS_OK`）。
  - **执行器报告的红绿因果 marker**（advisor 已核对 `.out` 文件真实存在这些行，并以字节回放与独立 Done 重跑交叉验证）：`STEP0_EVENT_BASELINE_OK`、`STEP0_LOCKER_BASELINE_OK`、`STEP0_ARCH_BASELINE_OK`、`STEP0_GATEWAY_BASELINE_OK mode=clean`；`s1` 后 `RED_VERIFY_OK event_rc=1 event_pass=2 event_fail=1 ws_rc=1 ws_pass=0 ws_fail=1`（精确红文本 `100 subscribe/unsubscribe pairs left 100 slot(s) behind, want 0` 与 `event went to a dead socket subscription instead of pending after socket exit: drained 0 event(s), want 1`）；`s2` 后 `S2_EVENT_OK` 且 `S2_WS_STILL_RED_OK ws_rc=1 ws_pass=0 ws_fail=1`（证明 event 先绿而 gateway ws 单独仍红，分组因果真实）；`s3` 后 `S3_WS_GREEN_OK runs=5 pass=5 fail=0`；Step 4 `GATE_VET_GOFMT_OK`/`GATE_EVENT_OK`/`GATE_CHAT_WS_OK`/`GATE_LOCKER_OK`/`GATE_GATEWAY_FULL_OK mode=clean`/`GATE_ARCH_OK`。三次全量 `pkg/gateway` 全部一次 clean，未发生 flake 重跑。
- **Merge close-out 与合并后 smoke**：主检出 `dev` 在 `ef0a19a4` 执行 `git merge --ff-only exec-481-notifier` 快进到 `80d0dd95`（无 lock 冲突），同批删 worktree/分支/prune。合并后主检出亲跑 smoke：全量 `./pkg/event`（`go test -tags fts5 ./pkg/event -count=1`）、聚焦 `^TestChatSocketUnsubscribesNotifierOnErrorExit$`、聚焦 `^TestLocker` 三项全部 `rc=0`（`POST_MERGE_481_SMOKE_OK`）。`plans/` 未提交未 stage，从未 push。本项不改 SQL（`Notifier` 为进程内内存订阅结构），无 MySQL/PostgreSQL live DB 腿适用。
- **Maintenance 披露与边界**：
  1. **`Notifier.pending` 无界保留**（owner/计划刻意取舍：`event.Queue.Push` 承诺 never blocks / never drops，仅在 `Drain` 时删 key；收敛需要先有「会话销毁/过期」生命周期信号，不由本计划加魔法上限）。
  2. **退订不是在途回调同步屏障**：`Publish`/`PublishAll` 锁内拷贝快照、解锁后调用 handler（防重入自锁），`unsub()` 返回时已取快照的在途投递仍可能调用该 handler（与旧语义一致；gateway handler 只调 goroutine-safe `notifQ.Push`）。
  3. **`sync.Once` 重复退订快速路径 + 指针身份幂等查找**：重复调用在拿锁/扫切片前短路（`<-readErrors` 既有显式 `unsubWS()` 与新增 `defer` 双调安全）；换绑处显式 `unsubWS()` 保留（换绑必须先退旧会话订阅）。`sync.Once` 由 D1 静态锚钉住。
  4. **尾槽清空与空键删除**：`copy` 前移 + `list[len(list)-1] = nil` + 截断 + 空列表 `delete(n.subs, sessionID)`，防底层数组高水位后残留死 `*notifySub` 闭包引用；清尾行由 D1 静态 grep 锚钉住（行为单测未单独区分清尾本身，计划已披露）。删除锁内切片变动、`Publish` 在解锁后迭代快照不改变原有锁序。
  5. **`serveChatSocket` 单点 nil-safe `defer`**：紧跟 `var unsubWS func()` 后插入 7 行 `defer func() { if unsubWS != nil { unsubWS() } }()`（单 hunk `+7/−0`），读取 return 时刻的 `unsubWS` 变量值，覆盖 setup 后全部退出路径（含背压 resync 与 `run_error` 分支）；LIFO 保证先于 `defer c.Close()` 执行退订。`server.go` 的 `if unsubWS != nil {` 计数为 4（含原有 3 处），退订 handler 指向最新换绑后的订阅。
  6. **严格 clean-only 全量 `pkg/gateway` 门**：已彻底去掉 `isolated-recheck` 重跑兜底——以后全量网关偶发负载 flake 会一次即停（STOP #3 基线 / STOP #10 门禁/Done）交 advisor 核对原始日志裁决，不以隔离重跑掩盖跨测试干扰。`pkg/session`/Locker 不在本项范围（523 已修，12 个 `TestLocker` 绿）。
