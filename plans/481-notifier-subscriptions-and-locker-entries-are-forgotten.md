# Plan 481: `Notifier` 的订阅槽与 `session.Locker` 的会话槽都只增不减——长跑进程为每一个曾经连过的页面、每一个曾经跑过的会话付账

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/event/notify.go
> pkg/event/notify_test.go pkg/session/lock.go pkg/session/lock_test.go` 成功后，跑
> `git diff --stat 10a49b81 -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'subs    map\[string\]\[\]NotifyHandler' pkg/event/notify.go   # 期望 1
> grep -c 'list\[idx\] = nil' pkg/event/notify.go                        # 期望 1
> grep -c 'locks map\[string\]chan struct{}' pkg/session/lock.go         # 期望 1
> wc -l pkg/event/notify.go pkg/session/lock.go                          # 期望 95 / 51（或 52，末尾空行）
> ```

## Status

- **Priority**: P2（不是崩溃，是**慢漏**：一个跑几天的 gateway 进程，
  内存与每次 `Publish` 的开销随「历史上连过的 ws 次数」线性增长）
- **Effort**: M（两个包各改一个几十行的文件；`Notifier` 要换内部表示，
  所以既有 13 个测试是主要的回归网）
- **Risk**: MED（`Notifier` 是 gateway/tui 事件推送的唯一通道；改错了症状是「页面收不到通知」，
  而这在单测里不容易被发现。靠 `pkg/gateway` 全套 + 手工核对投递顺序来兜）
- **Depends on**: 无。与 plan 479（`pkg/run`/`pkg/gateway` 的 run 状态日志）不同文件，可并行。
  与 plan 480 都在「长跑进程的资源生命周期」这条线上，但不同包。
- **Category**: correctness / 资源泄漏（event + session）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Why this matters

两个数据结构都是「按 key 建槽、槽永不回收」：

### 1. `Notifier`：退订只是把槽位置 nil

`pkg/event/notify.go`（全 95 行）：

```go
type Notifier struct {
	mu      sync.RWMutex
	subs    map[string][]NotifyHandler     // :11
	pending map[string][]TaskEvent         // :12
}

func (n *Notifier) Subscribe(sessionID string, h NotifyHandler) func() {
	if n == nil || sessionID == "" || h == nil {
		return func() {}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.subs[sessionID] = append(n.subs[sessionID], h)      // :28
	idx := len(n.subs[sessionID]) - 1                     // :29
	return func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		list := n.subs[sessionID]
		if idx < len(list) {
			list[idx] = nil                               // :35  ← 置 nil，不删除
			n.subs[sessionID] = list
		}
	}
}
```

切片**只增不减**：退订把 `list[idx]` 置成 nil，槽位永远留在切片里；
`sessionID` 这个 map key 也永远留着，即使它下面全是 nil。

代价有两层：

- **内存**：每次 ws 连接（`pkg/gateway/server.go:2063`、`:2428`）都 `Subscribe` 一次，
  断开时 `unsubWS()` 置一个 nil。一个页面每 30 秒重连一次、跑一周 = 两万个 nil 槽，
  每个会话一份。
- **CPU**：`Publish`（`:41-67`）每次事件都整段拷贝，包括所有 nil：

```go
	n.mu.Lock()
	var handlers []NotifyHandler
	if sessionID != "" {
		handlers = append([]NotifyHandler(nil), n.subs[sessionID]...)   // :48
	}
```

  `PublishAll`（`:80-95`）更糟，它把**所有会话**的切片拼起来：

```go
	n.mu.RLock()
	var all []NotifyHandler
	for _, list := range n.subs {
		all = append(all, list...)          // :87  含所有 nil
	}
	n.mu.RUnlock()
```

  `PublishAll` 由 `pkg/gateway/agents_api.go:246` 调用——那是 agent 列表变更的广播，
  与任何单个会话无关，却要遍历历史上每一个会话的每一个 nil 槽。

**为什么不能就地改成「按下标删除」**：Go 的函数值不可比较（`func` 类型没有 `==`），
拿着 `h` 去切片里找是找不到的；而按下标 `append(list[:idx], list[idx+1:]...)`
会让**所有**在后的订阅闭包捕获的 `idx` 失效——那会退订掉别人。
所以必须给每个订阅一个可比较的身份（一个指针，或一个 ID）。本计划用**指针**：
它天然可比较、天然唯一、不需要新增计数器字段和 ID 分配逻辑。

### 2. `session.Locker`：每个会话 ID 一个永不回收的 channel

`pkg/session/lock.go`（全 51 行）：

```go
type Locker struct {
	mu    sync.Mutex
	locks map[string]chan struct{}        // :16
}

func (l *Locker) Lock(ctx context.Context, id string) (func(), error) {
	…
	l.mu.Lock()
	ch := l.locks[id]
	if ch == nil {
		ch = make(chan struct{}, 1)       // :39
		ch <- struct{}{}                  // :40
		l.locks[id] = ch                  // :41
	}
	l.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-ch:
	}
	var once sync.Once
	return func() { once.Do(func() { ch <- struct{}{} }) }, nil      // :50
}
```

释放函数把令牌还回 channel，但 **`l.locks[id]` 这个 key 永远不删**。
`Locker` 是进程级单例（`pkg/process/open.go:636` `Foreground: session.NewLocker()`，
字段声明在 `:117`），key 是会话 ID，调用点是 `pkg/turn/submit.go:108`
和 `pkg/tui/chat_surface.go:222`——**每一个跑过 turn 的会话都留一条**。
一个长期运行的 gateway 服务成千上万个会话，map 就成千上万条，
每条一个 `chan struct{}`（含 hchan 分配）。

修法是引用计数：`Lock` 拿到槽时 `refs++`，释放或等待被取消时 `refs--`，
归零就把 key 删掉。归零意味着「没人在持有、也没人在等」，此时令牌一定在 channel 里，
删除是安全的；下一个 `Lock` 会新建一个等价的槽。

### 明确不在范围内：`pending` 的无界增长

`Publish` 在一个会话**没有任何订阅者**时把事件堆进 `pending`（`:57-59`），
只有 `Drain`（`:69-78`）会删这个 key，而 `Drain` 只在 ws 绑定到该会话时被调用
（`server.go:2072`、`:2432`）。所以一个没人打开过的会话，它的事件会一直堆着。

**本计划不给它加上限**，因为那是产品决定而不是 bug 修复：

- `event.Queue.Push`（`pkg/event/notifyq.go:50-51`）的文档写明
  「It never blocks on the consumer and never drops item」——推送链是刻意无损的。
- `server.go:2066-2069` 的注释把 `Notifier.pending` 明确定位成这条无损链的**兜底**：
  「a dropped send here loses the event permanently (it never enters
  Notifier.pending for Drain to recover)」。
- 给它加上限就等于宣布「一个很久没人看的会话，它早期的通知可以丢」——
  这个取舍属于 owner，不属于本计划。

见 Maintenance，那里写了如果 owner 决定要加，应该加在哪里、按什么口径。

## Current state（已逐行核对）

### `pkg/event/notify.go` 的既有契约（既有测试钉住的，改完必须仍然成立）

| 测试 | 行 | 钉住的性质 |
|---|---|---|
| `TestNewNotifier` | `:8-19` | `n.subs != nil`、`n.pending != nil`——**字段名 `subs`/`pending` 不能改** |
| `TestSubscribeAndPublish` | `:21-68` | 订阅后收到；退订后不再收到 |
| `TestSubscribeNilHandler` | `:70-78` | nil handler 返回 no-op 闭包，调用不 panic |
| `TestSubscribeEmptySessionID` | `:80-86` | 空 sessionID 返回 no-op 闭包 |
| `TestPublishToNonExistentSession` | `:88-95` | 向无订阅者的会话 Publish 不 panic（进 pending） |
| `TestDrainPendingEvents` | `:97-127` | pending 保序；Drain 后再 Drain 为空 |
| `TestDrainNonExistentSession` | `:129-135` | Drain 一个不存在的会话返回空 |
| `TestPublishDeliversToAllSubscribers` | `:137-168` | 同会话多订阅者都收到 |
| `TestPublishAll` | `:170-196` | 跨会话广播都收到 |
| `TestNilNotifierPublish` | `:198-204` | `(*Notifier)(nil)` 上三个方法都不 panic |
| `TestMultipleSubscribeSameSession` | `:206-243` | **投递顺序 == 订阅顺序**（h1 先于 h2） |
| `TestPendingThenSubscribe` | `:245-281` | 订阅前的事件留在 pending，订阅后的直接投递 |
| `TestConcurrentSubscribePublish` | `:283-320` | 同一 handler 订阅 100 次 → 每次 Publish 投递 100 次 |

最后两条是关键约束：

- **顺序**⇒ 内部表示必须仍是**有序切片**，不能换成 `map[uint64]NotifyHandler`。
- **同一个 handler 订阅 100 次要投递 100 次**⇒ 身份必须是「每一次订阅」而不是「每一个 handler」，
  所以不能用 handler 本身做 key（何况 func 不可比较）。`*notifySub` 指针正好满足。

### `pkg/event` 之外没有任何代码碰 `Notifier` 的内部字段

`subs`/`pending` 只在 `pkg/event` 包内可见（小写），外部消费者只有：
`pkg/gateway/server.go:61`（字段）、`:2063`/`:2072`/`:2428`/`:2432`（Subscribe + Drain）、
`pkg/gateway/agents_api.go:246`（PublishAll）、
`pkg/gateway/api_extra.go:5969`/`:6000`/`:6028`（Publish）、
`pkg/gateway/serve_run.go:99`（NewNotifier 接线）、
`pkg/gateway/server_test.go` 的 `notifier.Subscribe("default", …)` + `defer unsub()`（基线 `:257-262`；
该文件自基线起已漂移，按符号找）。
全部只用公开方法，**签名一个都不改**。

### `pkg/session/lock.go` 的既有契约

`lock_test.go` 只有两个测试：`TestLockerSerializesOneSession`（`:10-42`，
同 id 互斥、释放后第二个能进）与 `TestLockerAllowsDifferentSessionsConcurrently`（`:44-60`）。
`lock_test.go:1` 是 `package session`（同包测试），所以新测试可以直接读 `l.locks`。

`release` 的幂等性由 `sync.Once`（`:49-50`）保证，注释 `:24` 写明
「returns an idempotent release function」。**加了引用计数之后 `once` 变得更重要**：
一次 release 只能减一次引用，否则 refs 会变负、槽会被提前删掉。

`pkg/process/run_executor.go:36` 与 `pkg/tui/notify.go:1738` 的注释都把它描述成
「a per-id semaphore」/「a capacity-1 channel」——引用计数不改变这个语义。

## Approach

### Part A — `pkg/event/notify.go`

把 `subs` 的元素类型从 `NotifyHandler` 换成一个只含 handler 的**指针**结构：

```go
type notifySub struct {
	h NotifyHandler
}
```

- `Subscribe` 追加 `*notifySub`，返回的闭包**按指针身份**查找并 `append(list[:i], list[i+1:]...)` 删除；
  删空了就 `delete(n.subs, sessionID)`；闭包用 `sync.Once` 包住（幂等）。
- `Publish` / `PublishAll` 里的 nil 判断可以去掉（切片里不再有 nil），
  「有没有订阅者」的判据变成 `len(handlers) == 0`（Step 2 给出的代码就是这样；
  旧代码是「拷贝出来的 handlers 里有非 nil 的」，两者是同一个事实）。
- **`pending` 的行为一行都不动**——包括「无订阅者时进 pending」这个判断，
  改完之后 `len(handlers) == 0` 与今天的「全是 nil」是同一个事实。

顺序保持：`append(list[:i], list[i+1:]...)` 保序，`Subscribe` 尾插保序，
所以 `TestMultipleSubscribeSameSession` 的 h1→h2 顺序不变。

### Part B — `pkg/session/lock.go`

把 `locks` 的值类型从 `chan struct{}` 换成带引用计数的条目：

```go
type lockEntry struct {
	ch   chan struct{}
	refs int
}
```

- `Lock` 在 `l.mu` 下 get-or-create 条目并 `refs++`。
- 拿到令牌后返回的 release：`once.Do(func() { e.ch <- struct{}{}; l.drop(id, e) })`。
- `<-ctx.Done()` 分支：`l.drop(id, e)` 后返回 `context.Cause(ctx)`。
- `drop`：在 `l.mu` 下 `refs--`，归零则 `delete(l.locks, id)`。

正确性论证（写进代码注释）：`refs` 在 `l.mu` 下增减，每一个进入
「等令牌」或「持令牌」状态的调用者都持有一份引用。`refs == 0`
⇒ 没有人持有令牌、也没有人在等 ⇒ 令牌一定在容量 1 的 channel 里 ⇒
删除 key 是安全的，下一个 `Lock` 新建的槽与它等价。
`delete` 也不需要「确认 map 里还是同一个条目」的防御：一个条目的 `refs`
要归零必须经过持有它引用的那个调用者的 `drop`，而在它 `drop` 之前
`refs >= 1`，key 不可能已经被换成别的条目。

## Files to change

| 文件 | 改动 |
|---|---|
| `pkg/event/notify.go` | 新增 `notifySub` 类型；`subs` 值类型改为 `[]*notifySub`；`Subscribe` 改为按指针删除 + 删空 key + `sync.Once`；`Publish`/`PublishAll` 去掉 nil 判断 |
| `pkg/event/notify_test.go` | 新增 `TestUnsubscribeForgetsTheSubscription`、`TestUnsubscribeIsIdempotent`、`TestUnsubscribeKeepsTheOrderOfTheSurvivors` |
| `pkg/session/lock.go` | 新增 `lockEntry` 类型；`locks` 值类型改为 `*lockEntry`；`Lock` 加引用计数与两条 `drop`；新增 `drop` 方法 |
| `pkg/session/lock_test.go` | 新增 `TestLockerForgetsASessionNobodyIsUsing`、`TestLockerForgetsASessionWhoseOnlyWaiterGaveUp`、`TestLockerKeepsASessionSomebodyIsStillWaitingFor` |

**不在范围内**（看着相关但不要动）：

- `Notifier.pending` 与 `Drain`（无界增长是 owner 的产品取舍，见 Maintenance）。
- 任何公开方法的签名：`Subscribe(sessionID string, h NotifyHandler) func()`、
  `Publish(sessionID string, event TaskEvent)`、`Drain(sessionID string) []TaskEvent`、
  `PublishAll(event TaskEvent)`、`Lock(ctx context.Context, id string) (func(), error)`。
- `pkg/gateway/server.go`、`agents_api.go`、`api_extra.go`、`serve_run.go`、
  `pkg/tui/chat_surface.go`、`pkg/turn/submit.go`、`pkg/process/open.go`——
  所有消费者一行都不改。
- `pkg/event/notifyq.go`（`Queue`，无损推送链，与本文件无关）。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

gofmt -l cmd pkg third_party plugins                       # 期望：无输出
CGO_ENABLED=1 go vet -tags fts5 ./...                      # 期望：无输出

# 两个包自己
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/event ./pkg/session -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/event ./pkg/session -count=1

# 消费者
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/process -count=1
```

`-race` 是必须的：`Subscribe` 的删除闭包与 `Publish` 的拷贝在不同 goroutine 上，
`Locker.drop` 与 `Lock` 也是。`pkg/event` 已有 `TestConcurrentSubscribePublish`，
`-race` 下跑它才有意义。

`pkg/architecture` 既存 FAIL 名单必须不变（基线 `10a49b81` 实跑是
`TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条；判据是**名单不变**，不看个数）：

```bash
# 改动前
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
# 改动后（必须无输出）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

两个包都不新增 import（`pkg/event` 已 import `sync`；`pkg/session` 已 import `context`/`errors`/`strings`/`sync`），
所以**不需要**重跑 `scripts/package-graph.sh`（它写 `pkg/architecture/testdata/graph.json`，
不是 `scripts/graph.json`——那个路径不存在）。

## Steps

### Step 1 — Part A 的红测试（`pkg/event/notify_test.go`）

在文件末尾追加（`sync`、`testing` 已 import，`:3-6`）。同包测试，可直接读 `n.subs`。

```go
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

// TestUnsubscribeIsIdempotent 是新实现的守卫，不是红→绿测试：按身份删除之后，
// 重复调用同一个退订闭包会删掉别人，所以闭包必须用 sync.Once 包住。
// （旧的按下标置 nil 的实现对重复调用天然无害，这一条今天在旧代码上也通过。）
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

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/event \
  -run 'TestUnsubscribe' -count=1 -v
```

期望：`TestUnsubscribeForgetsTheSubscription` **失败**（报 `left 100 slot(s) behind`）；
`TestUnsubscribeIsIdempotent` 与 `TestUnsubscribeKeepsTheOrderOfTheSurvivors` 今天**通过**
（守卫，不是红测试：旧实现把 `list[idx]` 置 nil、`Publish` 跳过 nil handler，
所以退订 middle 之后投递的仍是 `[first last]`、长度 2）。

如果 `TestUnsubscribeForgetsTheSubscription` 今天就通过了，内容锚已漂移，**STOP**。

### Step 2 — Part A：改 `pkg/event/notify.go`

整份文件改成下面这样（`pending`/`Drain` 部分逐字保留原样）：

```go
package event

import (
	"sync"
)

type NotifyHandler func(event TaskEvent)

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
	// Once, because the unsubscribe is handed to callers that defer it and may
	// also call it on a disconnect path: a second removal would take out a
	// subscription that is not this one.
	var once sync.Once
	return func() {
		once.Do(func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			list := n.subs[sessionID]
			for i, s := range list {
				if s == sub {
					list = append(list[:i], list[i+1:]...)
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

func (n *Notifier) Publish(sessionID string, event TaskEvent) {
	if n == nil {
		return
	}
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
}

func (n *Notifier) Drain(sessionID string) []TaskEvent {
	if n == nil || sessionID == "" {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	evts := n.pending[sessionID]
	delete(n.pending, sessionID)
	return evts
}

func (n *Notifier) PublishAll(event TaskEvent) {
	if n == nil {
		return
	}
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
}
```

三处语义等价性，逐条核对（Step 3 的测试会验）：

1. **`delivered` 判据**：旧代码是「拷贝出来的 handlers 里有非 nil 的」；
   新代码是 `len(handlers) == 0`。因为新切片里不可能有 nil（`Subscribe` 拒绝 nil handler，
   退订直接删除元素），两者是同一个事实。
2. **投递时机**：仍然是在 `n.mu` **释放之后**调 handler。保持这一点很重要——
   handler 里再 `Subscribe`/退订不会死锁。
3. **`Publish` 拷贝的是 handler 值而不是 `*notifySub` 切片**：
   旧代码 `append([]NotifyHandler(nil), n.subs[sessionID]...)` 也是拷一份值出来，
   所以「在锁外调用一份快照」这个性质没变。

**Verify**：

```bash
gofmt -l pkg/event                                            # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/event                   # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/event -count=1 -v
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/event -count=1
```

`pkg/event` **全部**测试（既有 13 个 + 新 3 个 + 2 个 benchmark 不参与）必须 PASS，
包括 `TestMultipleSubscribeSameSession`（顺序）与 `TestConcurrentSubscribePublish`（100 次同 handler 订阅）。

### Step 3 — Part B 的红测试（`pkg/session/lock_test.go`）

在文件末尾追加（`context`、`sync`、`testing`、`time` 已 import，`:3-8`）。
**本步只写前两个测试**；第三个 `TestLockerKeepsASessionSomebodyIsStillWaitingFor`（下面代码块里的最后一个）
读 `lockEntry.refs`——那是 Step 4 才引入的字段，**留到 Step 5 再写**，否则本步编译不过、拿不到红。

```go
// TestLockerForgetsASessionNobodyIsUsing 钉住：一个释放干净的会话不再占着
// map 的 key。Locker 是进程级单例（pkg/process/open.go:636），key 是会话 ID，
// 所以不回收就等于按「进程这一生跑过的会话数」计费。
func TestLockerForgetsASessionNobodyIsUsing(t *testing.T) {
	l := NewLocker()
	release, err := l.Lock(context.Background(), "gone")
	if err != nil {
		t.Fatal(err)
	}
	release()
	release() // 幂等：第二次调用不能把引用计数减两遍

	l.mu.Lock()
	n := len(l.locks)
	l.mu.Unlock()
	if n != 0 {
		t.Fatalf("the locker still holds %d session(s) nobody is using", n)
	}
}

// TestLockerForgetsASessionWhoseOnlyWaiterGaveUp 钉住取消路径也减引用：
// 一个等待者放弃之后，如果持有者随后释放，这个 key 就该消失。
func TestLockerForgetsASessionWhoseOnlyWaiterGaveUp(t *testing.T) {
	l := NewLocker()
	release, err := l.Lock(context.Background(), "busy")
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	waitErr := make(chan error, 1)
	go func() {
		_, err := l.Lock(ctx, "busy")
		waitErr <- err
	}()
	// 给等待者时间进入 select，否则它可能在 cancel 之前就拿到令牌。
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-waitErr; err == nil {
		t.Fatal("a cancelled waiter acquired the lock")
	}

	release()
	l.mu.Lock()
	n := len(l.locks)
	l.mu.Unlock()
	if n != 0 {
		t.Fatalf("the locker still holds %d session(s) after the holder released and the waiter gave up", n)
	}
}

// TestLockerKeepsASessionSomebodyIsStillWaitingFor 是引用计数的反向守卫：
// 有人还在等的时候，槽不能被回收——否则等待者会在一个已经从 map 上摘掉的
// channel 上等，而新来的 Lock 会拿到另一个槽，互斥就没了。
func TestLockerKeepsASessionSomebodyIsStillWaitingFor(t *testing.T) {
	l := NewLocker()
	first, err := l.Lock(context.Background(), "shared")
	if err != nil {
		t.Fatal(err)
	}

	acquired := make(chan struct{})
	go func() {
		second, err := l.Lock(context.Background(), "shared")
		if err != nil {
			close(acquired)
			return
		}
		close(acquired)
		second()
	}()
	// 等到等待者真的把引用计到 2（而不是 sleep 一个固定时间）：只看 `len(l.locks)`
	// 在第一个 Lock 返回时就已经是 1，等待者还没被调度时这条断言会**因为错误的原因通过**，
	// 随后的 `first()` 会把条目删掉、迟到的等待者新建一个槽直接拿到锁——互斥根本没被验到。
	for i := 0; i < 400; i++ {
		l.mu.Lock()
		e := l.locks["shared"]
		l.mu.Unlock()
		if e != nil && e.refs == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	l.mu.Lock()
	e := l.locks["shared"]
	n := len(l.locks)
	refs := -1
	if e != nil {
		refs = e.refs
	}
	l.mu.Unlock()
	if n != 1 || refs != 2 {
		t.Fatalf("the locker holds %d entry/entries (refs=%d) while a waiter is parked, want 1 entry with refs=2", n, refs)
	}

	first()
	select {
	case <-acquired:
	case <-time.After(time.Second):
		t.Fatal("the parked waiter never got the lock")
	}
}
```

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/session -run TestLocker -count=1 -v
```

期望：`TestLockerForgetsASessionNobodyIsUsing` 与
`TestLockerForgetsASessionWhoseOnlyWaiterGaveUp` **失败**（`n == 1`）；既有两个测试通过。
如果前两个今天就通过，内容锚漂移，**STOP**。
（第三个测试在 Step 5 写，见那一节。）

### Step 4 — Part B：改 `pkg/session/lock.go`

整份文件改成：

```go
package session

import (
	"context"
	"errors"
	"strings"
	"sync"
)

var ErrID = errors.New("session: empty session ID")

// lockEntry is one session's slot. refs counts everyone who is holding the
// token or waiting for it; the entry is forgotten when that reaches zero, so
// the map grows with the sessions in use rather than with every session the
// process ever ran.
type lockEntry struct {
	ch   chan struct{}
	refs int
}

// Locker serializes foreground work per session. Different sessions never
// share a lock and can proceed concurrently.
type Locker struct {
	mu    sync.Mutex
	locks map[string]*lockEntry
}

// NewLocker creates an empty per-session lock set.
func NewLocker() *Locker {
	return &Locker{locks: make(map[string]*lockEntry{})}
}

// Lock waits for a session slot and returns an idempotent release function.
func (l *Locker) Lock(ctx context.Context, id string) (func(), error) {
	if l == nil {
		return nil, errors.New("session: nil locker")
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrID
	}
	if ctx == nil {
		ctx = context.Background()
	}
	l.mu.Lock()
	e := l.locks[id]
	if e == nil {
		e = &lockEntry{ch: make(chan struct{}, 1)}
		e.ch <- struct{}{}
		l.locks[id] = e
	}
	e.refs++
	l.mu.Unlock()
	select {
	case <-ctx.Done():
		l.drop(id, e)
		return nil, context.Cause(ctx)
	case <-e.ch:
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			e.ch <- struct{}{}
			l.drop(id, e)
		})
	}, nil
}

// drop gives up one reference to e and forgets the session once nobody is
// holding or waiting for it. Zero references means the token is back in the
// capacity-1 channel and nobody is parked on it, so the next Lock builds an
// equivalent entry from scratch.
func (l *Locker) drop(id string, e *lockEntry) {
	l.mu.Lock()
	e.refs--
	if e.refs == 0 {
		delete(l.locks, id)
	}
	l.mu.Unlock()
}
```

**顺序要点**：release 里先 `e.ch <- struct{}{}` 再 `l.drop(...)`。
反过来（先 drop 后还令牌）会打开一个窗口：`refs` 归零、key 被删、
一个新建的条目被别的 goroutine 拿走，而旧令牌还没还——虽然旧 channel 已经没人引用，
但语义上「释放」应该在「遗忘」之前完成。按给出的顺序写。

**Verify**：

```bash
grep -c 'func (l \*Locker) drop(' pkg/session/lock.go     # 期望 1
gofmt -l pkg/session                                       # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/session              # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/session -count=1 -v
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/session -count=1
```

`pkg/session` 全套（既有 2 个 + 本步之前写下的 2 个新测试）必须 PASS，`-race` 下同样。
第三个新测试在 Step 5 写。

### Step 5 — 第三个测试（`pkg/session/lock_test.go`）

把 Step 3 代码块里的最后一个函数 `TestLockerKeepsASessionSomebodyIsStillWaitingFor`
（原样，含那段「等到 `refs == 2`」的轮询）追加到 `lock_test.go` 末尾。它是引用计数的反向守卫：
有人还在等的时候槽不能被回收——否则等待者会在一个已经从 map 上摘掉的 channel 上等，
而新来的 `Lock` 会拿到另一个槽，互斥就没了。它现在必须**绿**。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/session -run TestLocker -count=1 -v
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/session -count=1
```

期望五个全 PASS（既有 2 个 + 新 3 个）。若 `refs == 2` 那条轮询超时（等了 2 秒还没到 2），
说明 `Lock` 没有在 `l.mu` 下 `refs++`，回到 Step 4 核对。

### Step 6 — 消费者与全套门禁

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/event ./pkg/session -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/event ./pkg/session -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/process -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出
```

消费者那一条的期望：`pkg/gateway` / `pkg/turn` / `pkg/process` 全 ok；`pkg/tui` **允许两条与本计划
无关的既存红**（`TestConnectPanelReportsBusyInputInsteadOfPrinting`、
`TestModalTakesTheTerminalWhileTheReaderWaits`，见 `plans/README.md` 的 486 执行记录）。

`pkg/gateway` 里 `server_test.go` 的 `Subscribe` + `defer unsub()` 是 Part A 的直接下游；
`pkg/process/run_executor_test.go:293` 调 `Foreground.Lock`，是 Part B 的直接下游；
`pkg/tui/chat_surface_test.go:49` 只是把 `env.Foreground` 装成 `session.NewLocker()`，并不调 `Lock`。

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestUnsubscribeForgetsTheSubscription`（新） | `pkg/event/notify_test.go` | 红→绿 | 100 次订阅+退订后 `len(n.subs["churn"]) == 0` 且 key 已删 |
| `TestUnsubscribeIsIdempotent`（新） | 同上 | 守卫 | 退订闭包调三次只删一个订阅，幸存者仍收到恰好 1 次 |
| `TestUnsubscribeKeepsTheOrderOfTheSurvivors`（新） | 同上 | 守卫 | 删掉中间订阅后投递顺序仍是 `[first last]` |
| `pkg/event` 既有 13 个（`notify_test.go:8-320`） | 同上 | 回归网 | 顺序、pending、nil receiver、并发 100×50 投递 |
| `TestLockerForgetsASessionNobodyIsUsing`（新） | `pkg/session/lock_test.go` | 红→绿 | 释放（两次）后 `len(l.locks) == 0` |
| `TestLockerForgetsASessionWhoseOnlyWaiterGaveUp`（新） | 同上 | 红→绿 | 取消的等待者也减引用，持有者释放后 map 为空 |
| `TestLockerKeepsASessionSomebodyIsStillWaitingFor`（新） | 同上 | 守卫（今天即通过） | 有人等待时条目仍在，且等待者最终拿到锁 |
| `pkg/session` 既有 2 个（`lock_test.go:10-60`） | 同上 | 回归网 | 同 id 互斥、异 id 并发 |
| `pkg/gateway` / `pkg/tui` / `pkg/turn` / `pkg/process` 全套（既有） | — | 回归网 | 消费者行为不变 |

**没有端到端的「ws 重连一万次看 RSS」测试**——那是 benchmark/压测，
不是本仓库单测的形状。泄漏的收敛由 `TestUnsubscribeForgetsTheSubscription`
与 `TestLockerForgetsASessionNobodyIsUsing` 这两条**直接读内部 map 长度**的断言钉住。
`pkg/event` 已有的 `BenchmarkSubscribe`（`:322-328`）/`BenchmarkPublish`（`:330-337`）
可以拿来对比改动前后，但**不要**把基准数字写进断言。

## Done criteria

```bash
# 1. 两个内部表示都换了
grep -c 'subs    map\[string\]\[\]\*notifySub' pkg/event/notify.go    # 1
grep -c 'type notifySub struct' pkg/event/notify.go                    # 1
grep -c 'locks map\[string\]\*lockEntry' pkg/session/lock.go           # 1
grep -c 'type lockEntry struct' pkg/session/lock.go                    # 1

# 2. 旧的「置 nil」写法没了
grep -c 'list\[idx\] = nil' pkg/event/notify.go                        # 0
grep -c 'subs    map\[string\]\[\]NotifyHandler' pkg/event/notify.go         # 0（subs 字段已换成 []*notifySub）
#   （不能用 `\[\]NotifyHandler$`：Step 2 的新代码里 `var handlers []NotifyHandler` 与
#     `var all []NotifyHandler` 两行也以它结尾，正确实现下计数是 2，判据恒假。）

# 3. 退订闭包幂等
grep -c 'once.Do' pkg/event/notify.go                                  # 1
grep -c 'once.Do' pkg/session/lock.go                                  # 1

# 4. pending 的行为一行没动
git diff 10a49b81 -- pkg/event/notify.go | grep -E '^[+-].*pending' | grep -v '^[+-][+-]'
#   期望：只有 NewNotifier 里 make(...) 那一行可能出现在上下文里，
#   没有任何 `+`/`-` 行改变 pending 的 append 或 delete

# 5. 公开签名一个都没改
git diff 10a49b81 -- pkg/event/notify.go pkg/session/lock.go \
  | grep -E '^[+-]func \(' | sort
#   期望：只有 `+func (l *Locker) drop(` 与 `+`/`-` 成对出现的同签名行
#   （Subscribe/Publish/Drain/PublishAll/Lock/NewNotifier/NewLocker 的签名必须逐字相同）

# 6. 五个新测试都在，且全绿
grep -c '^func TestUnsubscribeForgetsTheSubscription\|^func TestUnsubscribeIsIdempotent\|^func TestUnsubscribeKeepsTheOrderOfTheSurvivors' pkg/event/notify_test.go   # 3（不带 `^func` 会把 doc 注释里的那一行也数进去 = 6）
grep -c '^func TestLockerForgetsASessionNobodyIsUsing\|^func TestLockerForgetsASessionWhoseOnlyWaiterGaveUp\|^func TestLockerKeepsASessionSomebodyIsStillWaitingFor' pkg/session/lock_test.go   # 3（同上）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/event ./pkg/session -count=1   # ok

# 7. 消费者与全套门禁
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/process -count=1
#   期望：`pkg/gateway` / `pkg/turn` / `pkg/process` 全 ok；`pkg/tui` **允许两条与本计划无关的既存红**
#   （`TestConnectPanelReportsBusyInputInsteadOfPrinting`、`TestModalTakesTheTerminalWhileTheReaderWaits`，
#    见 `plans/README.md` 的 486 执行记录；评审在 `10a49b81` 干净树上复跑同样是这两条）。除此之外零 FAIL。
gofmt -l cmd pkg third_party plugins                                              # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                             # 静默
```

## STOP conditions

1. **想给 `pending` 加上限、加 TTL、或在 `Drain` 之外删除 key**。不要。
   `event.Queue.Push` 的文档写明无损（`notifyq.go:50-51`），
   `server.go:2066-2069` 把 `pending` 定位成那条无损链的兜底。
   加上限是产品取舍，需要 owner 裁决。见 Maintenance。
2. **想把 `subs` 换成 `map[uint64]NotifyHandler` 或 `map[sessionID]map[id]handler`**。不要——
   `TestMultipleSubscribeSameSession`（`notify_test.go:228`）钉住了投递顺序 == 订阅顺序，
   map 遍历顺序是随机的。
3. **想改任何公开方法的签名**（比如让 `Subscribe` 返回一个 ID、让 `Lock` 返回一个对象）。不要，
   那会牵动 `pkg/gateway`/`pkg/tui`/`pkg/turn`/`pkg/process` 的所有调用点。
4. **`pkg/gateway` 出现与 ws 通知有关的新失败**（`server_test.go` 的 `Subscribe`+`Drain` 路径、
   `agents_api` 的 `PublishAll`）。先确认不是既存失败（在**改动前**跑一次
   `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1` 把结果存下来对比；
   **不要用 `git stash`**——这个树里可能还有别人的未提交改动）；
   如果是本计划引入的，停下报告——症状「页面收不到通知」在生产里很难被发现，不要赌。
5. **`-race` 报出竞态**。`Publish` 必须在 `n.mu` 释放**之后**才调 handler；
   `drop` 必须整个在 `l.mu` 之内。如果按给出的代码写仍有竞态，停下报告，不要加锁盖掉。
6. **`TestLockerKeepsASessionSomebodyIsStillWaitingFor` 挂了**——
   说明 `refs` 的增减点漏了一个（最可能是 `<-ctx.Done()` 分支忘了 `drop`，
   或者 release 里 `once` 的位置不对）。这会导致槽被提前回收、**互斥失效**，
   是本计划最严重的失败模式。停下报告。
7. **`pkg/architecture` FAIL 名单变长**（与 `/tmp/arch-before.txt` diff 非空）。
8. **想顺手把 `notifyq.go` 的 `Queue` 也改成有界**。不要，那是另一个组件、另一套契约。

## Maintenance

- **`pending` 的无界增长是本计划刻意留下的已知问题。**
  如果 owner 决定要收敛它，正确的做法不是加一个魔法上限，而是：
  （a）给 `Notifier` 一个「会话已被删除」的信号（今天没有），在 `Drain` 之外也能删 key；
  （b）若要加上限，按 `pkg/event` 的既有口径命名常量、在 `Publish` 的 `:57-59` 那一处
  从头部丢弃（保序、丢最旧），并在丢弃时记一条 `slog.Warn`——
  注意 `pkg/event` 今天不 import `log/slog`，那会是一条新的包边，要过 `pkg/architecture` 的扇出门禁。
  先量一量真实规模（一个跑一周的 gateway 里 `len(n.pending)` 的分布）再决定。
- **`notifySub` 是一个只有一个字段的结构体**，看起来多余——它存在的唯一理由是
  「提供一个可比较的身份」。如果将来 `Subscribe` 需要携带别的每订阅状态
  （优先级、过滤器、订阅时间），加在这个结构体上，不要加平行切片。
- **`lockEntry.refs` 的不变式**：`refs == ` 持有者数（0 或 1）` + ` 等待者数。
  任何新增的提前返回路径（例如将来给 `Lock` 加一个「已被取消就不建条目」的快速路径）
  都必须配对一次 `drop`，否则 key 永远不删。加路径时照着 `<-ctx.Done()` 分支写。
- **`Locker` 的语义没有变**：仍然是「每会话一个容量 1 的信号量」，
  `pkg/process/run_executor.go:36` 与 `pkg/tui/notify.go:1738` 那两处注释仍然准确，不要改。
- **与 plan 480 的关系**：两者都是「长跑进程的资源生命周期」。
  480 处理 goroutine 与 ctx，本计划处理 map 条目。
  如果将来做一次统一的「进程内注册表审计」，这两处加上
  `pkg/gateway` 的 `runStartedAt`/`wsRequestCache` 是同一类东西。
