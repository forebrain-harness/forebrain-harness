# Plan 480: 定时任务的 fire goroutine 没有 panic 恢复——一次 panic 带走整个进程；回收器的首轮用错了 ctx

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/turn/scheduler.go
> pkg/turn/events.go pkg/turn/scheduler_test.go pkg/turn/events_test.go` 成功后，跑
> `git diff --stat 10a49b81 -- <这四个文件>` 与 `git status --porcelain -- <这四个文件>`。
> **期望：两条命令都无输出**（这四个文件自基线起没人动过，实测为空）。若第一条有输出而内容锚仍吻合，
> 继续（行号漂移不算）。再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c 'defer s.release(' pkg/turn/scheduler.go        # 期望 3（三个 fire goroutine 各一处：:235 / :278 / :524）
> grep -c 'recover()' pkg/turn/scheduler.go               # 期望 0
> grep -n 'r.ReapOnce(ctx)' pkg/turn/events.go            # 期望 1 处命中，在 Start 里
> ```

## Status

- **Priority**: P1（Part A）/ P2（Part B）。
  Part A：Go 里**任何** goroutine 的未恢复 panic 都会终止整个进程。
  `fire` 的 `StartFire` 直接调进 run 装配与 LLM 流水线——一个 nil 解引用就能让整个
  harness 消失，用户丢掉的是**所有**正在跑的会话，不只是那一个定时任务。
  Part B：`stop()` 无法打断首轮回收，且首轮与后续轮次的 ctx 生命周期不一致。
- **Effort**: S
- **Risk**: MED（Part A 只加 `defer`，但 defer 的**顺序**决定 claim 是否还会被释放；
  Part B 改的是既有 owner 裁决覆盖到的函数，必须保留裁决本身）
- **Depends on**: 无。与 plan 479 语义相邻（479 让「run 为什么被遗弃」可查，本计划让「谁来收拾」更可靠），
  但**不同包**（479 改 `pkg/run`/`pkg/gateway`，本计划改 `pkg/turn`），可并行。
- **Category**: correctness / 健壮性（turn）
- **Planned at**: commit `10a49b81`（dev），2026-12-10，源码零改动。下文行号均指该提交。

## Part A — 三个 fire goroutine 没有 panic 恢复

### Why this matters

`Scheduler` 把每一次 fire 都甩到一个新 goroutine 上，这样 tick 循环不会被一次执行拖住。
**三处**都是这个形状，且都没有 `recover`：

`runDueJobs`（`pkg/turn/scheduler.go:234-237`）——排程触发：

```go
		go func(j state.CronJob) {
			defer s.release(j.ID)
			s.fire(ctx, j, "schedule")
		}(job)
```

`RunNow`（`:277-280`）——用户在界面上点「立即运行」：

```go
	go func() {
		defer s.release(job.ID)
		s.fire(ctx, *job, "manual")
	}()
```

`runDueHeartbeats`（`:523-526`）——心跳：

```go
		go func(beat state.Heartbeat) {
			defer s.release("hb:" + beat.SessionID)
			s.fireHeartbeat(ctx, beat)
		}(hb)
```

`s.fire`（`:291-322`）里 `s.Deps.StartFire(ctx, CronFire{…})`（`:315`）是注入进来的运行时回调，
生产实现会走完整的 run 启动路径。它 panic 的后果是两层的：

1. **进程没了**。goroutine 的 panic 冒不到任何 `recover`，Go 运行时打印栈然后 `exit(2)`。
   一个后台定时任务的 bug 变成了整个 harness 的崩溃——所有正在跑的会话、
   所有未落盘的 UI 状态，一起消失。
2. **claim 会不会泄漏，取决于 defer 的注册顺序**。`s.claim(job.ID)`（`:205`）与 `s.release(job.ID)`
   是「同一个 job 不能并发 fire」的进程内互斥。`defer s.release` 在 panic 展开时**是会执行的**
   （defer 在 panic 传播期间照常运行），所以这一条今天其实没问题。
   加了 recover 之后也一样：Go 的 defer 是 LIFO，**无论 recover 注册在 release 之前还是之后，
   `s.release` 都会执行**（顺序只决定「先恢复还是先释放」）。Step 2 的测试钉住「claim 已释放」。

### 仓库既有的 recover 写法（照抄这两个）

同一个包里的 `pkg/turn/deliverables.go:251-255`：

```go
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "turn deliverable top-up panicked", "session", sid, "run_id", runID, "panic", r)
		}
	}()
```

`pkg/run/subagent.go:2595-2606`（子 agent 的异步 spawn，与本计划最像——同样是「甩到 goroutine 上跑一段运行时」）：

```go
		defer func() {
			if recovered := recover(); recovered != nil {
				telemetry.Log(fac.Home, "run.spawnAsyncSubagent", recovered)
				if !finished { finishSubagent(fac, d, prep, handle, "", fmt.Errorf("subagent panic: %v", recovered)) }
			}
		}()
```

本计划用 **`s.logger().Error(...)`**，不用 `telemetry.Log`：`scheduler.go` 里
所有既有错误路径都是 `s.logger().Error("cron: …", "job", job.ID, "err", err)`
（`:188`、`:199`、`:226`、`:304`、`:319`、`:345`、`:355`、`:367`、`:388`、`:396`），
`logger()`（`:134-139`）已经是这个结构体的日志出口。不引入新依赖，消息前缀沿用 `cron: ` / `heartbeat: `。

### 明确不做的事

- **不在 recover 里 settle 那条 fire 记录**。panic 可能发生在 `StartRun`（`:294`）之前、
  之后、或 `StartFire`（`:315`）内部，goroutine 这一层拿不到 `rec`。
  把 `fire` 拆成「带 rec 的内层 + recover 的外层」是为了一个 panic 路径引入新的函数边界，
  不值得。后果是：一次 panic 可能留下一条永远 open 的 `fb_cron_runs` 记录——
  但它不会卡住 job，因为 `fireAlive`（`:243-256`）读到 `run.Alive == false` 就放行下一次 fire，
  而 `SettleFires`（`:340-375`）对 `!run.Ended` 的记录只是 `continue`。见 Maintenance。
- **不给 tick 循环本身加 recover**（`:153-165`、`RunDue`）。
  tick 循环里跑的是 `SettleFires`/`Maintain`/`DueJobs`，全是本包自己的 DB 读写，
  且已经有完整的 `if err != nil { s.logger().Error(…); return }` 处理。
  在那里加 recover 会掩盖真 bug。
- **不改 `claim`/`release` 的实现**，不加超时、不加定时器。

## Part B — 回收器的首轮用的是调用方的 ctx

### Why this matters

`AbandonedRunReaper.Start`（`pkg/turn/events.go:550-574`）：

```go
func (r AbandonedRunReaper) Start(ctx context.Context) (stop func()) {
	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ReapOnce(ctx)                                  // :555  ← 调用方的 ctx
		ticker := time.NewTicker(state.RunOwnerLease)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				r.ReapOnce(loopCtx)                      // :563  ← 自己的 ctx
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}
```

首轮用 `ctx`，之后每一轮用 `loopCtx`。这两个 ctx 的**生命周期不属于同一个东西**：

- `loopCtx` 由 `stop()` 取消，寿命 == 回收器的寿命。
- `ctx` 是调用方的。两个生产调用点都是「surface 的 ctx」：
  `pkg/gateway/serve_run.go:212` `.Start(ctx)`（serve 的 ctx，`:213` `defer stopReaper()`）、
  `pkg/tui/notify.go:1799` `.Start(ctx)`（TUI 的 ctx）。

后果有两个：

1. **`stop()` 打不断首轮**。`stop()` 是 `cancel(); <-done`——它等着 goroutine 退出。
   而首轮 `ReapOnce(ctx)` 不看 `loopCtx`，所以 `cancel()` 对它毫无作用。
   `Start` 的契约（对照 `Scheduler.Start` 的注释 `scheduler.go:141-142`：
   "returns a stop function that waits for the loop to exit"）在首轮上是破的。
2. **首轮可能提前死掉**。调用方的 ctx 若在启动后立刻被取消（一个正在关闭的 surface
   把 reaper 起了又马上停），首轮 `ReapAbandonedRuns`（`:488`）直接失败，
   `slog.ErrorContext(ctx, "reap abandoned runs", …)`（`:490`）打的还是一个已取消的 ctx。
   那些死掉的 run 要等一个 `RunOwnerLease` 周期才被下一轮看见。

### owner 裁决必须保留

`:543-549` 的文档注释记录了一条 owner 裁决（2026-11-21）：

```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead).
```

裁决定的是**首轮在哪个 goroutine 上跑**（在 loop 里，不在 `Start` 的调用方goroutine 上），
由 `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（`pkg/turn/events_test.go:649-690`）钉住。
本计划**完全保留**这一点：首轮仍然在 loop goroutine 里、仍然在 ticker 建立之前。
只把它用的 ctx 从 `ctx` 换成 `loopCtx`。

### 换 ctx 不能让 `stop()` 变成「立刻返回」——这是有意的

`ReapOnce` 对每个被回收的主 run 调 `r.Settle(ctx, run.SessionID, run.ID)`（`:500`）。
两个生产 `Settle` 实现都转发给 `CollectRunDeliverables`
（`serve_run.go:207-211`、`notify.go:1794-1798`），而它开头就是
（`pkg/turn/deliverables.go:256-260`）：

```go
	// The top-up outlives the turn's own cancellation: a cancelled turn's
	// writes already landed and are still the user's to receive, and the
	// bound keeps the session lock this runs under from holding forever.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnDeliverableTimeout)
	defer cancel()
```

**`context.WithoutCancel`**——deliverable 的补齐刻意脱离取消，每个 run 最多 `turnDeliverableTimeout`
（`deliverables.go:43`，10 秒）。所以换成 `loopCtx` 之后，`stop()` 仍然会等
「正在进行的那一次 Settle」跑完（最多 10 秒），这是设计如此：
一个被取消的 turn 已经写下的文件仍然是用户该收到的。

换 ctx 真正买到的是：`ReapOnce` 里**其余**尊重 ctx 的部分（`ReapAbandonedRuns` 的 DB 读、
`r.Publish` 的事件写、`subagentSpawnFacts` 的事件读）能被 `stop()` 打断，而且首轮的行为与后续轮次一致。
（**Settle 调用不在其中**：两个生产实现都转发给 `CollectRunDeliverables`，它用
`context.WithoutCancel` 脱离取消，见上一段。）
**不要**为了让 `stop()` 更快而去动 `deliverables.go:259` 的 `WithoutCancel`。

## Files to change

| 文件 | 改动 | Part |
|---|---|---|
| `pkg/turn/scheduler.go` | `:234-237`、`:277-280`、`:523-526` 三处 goroutine 加 `defer` recover | A |
| `pkg/turn/events.go` | `:555` `r.ReapOnce(ctx)` → `r.ReapOnce(loopCtx)`；`:543-549` 注释补一句 | B |
| `pkg/turn/scheduler_test.go` | 新增 `TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim` | A |
| `pkg/turn/events_test.go` | 新增 `TestAbandonedRunReaperStopInterruptsItsFirstPass` | B |

**不在范围内**：`pkg/turn/deliverables.go`（`WithoutCancel` 是有意的）、
`pkg/state/runrt.go`、`pkg/gateway/serve_run.go`、`pkg/tui/notify.go`（两个调用点一行都不改）、
`s.claim`/`s.release` 的实现、`fire`/`fireHeartbeat`/`SettleFires` 的逻辑。

## Verification

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"

gofmt -l cmd pkg third_party plugins                        # 期望：无输出
CGO_ENABLED=1 go vet -tags fts5 ./...                       # 期望：无输出

FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/turn -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui -count=1
```

`-race` 那一条是必须的：Part A 的 recover 里读 `s.logger()`，
Part B 之后首轮的 `ReapOnce` 跑在 loop goroutine 上而 `stop()` 在调用方 goroutine 上，
两条都需要竞态检查过一遍。

`pkg/architecture` 既存 FAIL 名单必须不变（基线 `10a49b81` 实跑是
`TestImportsAreGroupedStdlibFirst` 与 `TestSQLiteStatementsUnchanged` 两条；判据是**名单不变**，不看个数）：

```bash
# 改动前
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort > /tmp/arch-before.txt
# 改动后（必须无输出）
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -
```

本计划不新增生产文件的 import（`log/slog` 在 `scheduler.go` 已用于 `Log *slog.Logger` 字段，
`events.go` 已在 `:490`/`:531` 用 `slog.ErrorContext`；测试文件要补 `bytes`/`log/slog` 不影响包图），
所以**不需要**重跑 `scripts/package-graph.sh`（它写 `pkg/architecture/testdata/graph.json`，
不是 `scripts/graph.json`——那个路径不存在）。

## Steps

### Step 1 — Part A 的红测试

在 `pkg/turn/scheduler_test.go` 末尾追加。既有 fixture：`testStore(t)`（`:17-25`）、
`ApplySchedule`、`waitIdle(t, s)`（`:927-940`）。先看文件顶部 import 块，
按需补 `bytes`、`log/slog`、`strings`。

```go
// TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim 钉住两件事：
// 一次 panic 的 fire 不能带走进程（Go 里任何 goroutine 的未恢复 panic 都会终止它），
// 也不能带走这个 job 的 claim——否则那个 job 永远不能再 fire。
func TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	var logs bytes.Buffer
	now := time.Date(2026, 3, 15, 8, 0, 0, 0, time.UTC)
	clock := now // 可变：第二轮 fire 之前要把它推过 next_run_at（见下面第二段注释）
	job := state.CronJob{ID: "job-panic", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", Prompt: "x", Enabled: true}
	if err := ApplySchedule(&job, now.Add(-2*time.Hour)); err != nil {
		t.Fatalf("ApplySchedule: %v", err)
	}
	if err := store.InsertJob(ctx, job); err != nil {
		t.Fatalf("InsertJob: %v", err)
	}
	s := &Scheduler{
		Store:   store,
		AgentID: "main",
		Log:     slog.New(slog.NewTextHandler(&logs, nil)),
		Deps: SchedulerDeps{
			// StartFire 是注入进来的运行时回调，生产实现走完整的 run 启动
			// 路径；它 panic 就是本测试要模拟的事故。
			StartFire:    func(context.Context, CronFire) error { panic("the fire's runtime panicked") },
			FireRunState: func(context.Context, string) (FireRun, error) { return FireRun{}, nil },
			Now:          func() time.Time { return clock },
		},
	}

	s.RunDue(ctx)
	// waitIdle 等的是 s.running 清空；claim 没被释放的话它 2 秒后 Fatal。
	waitIdle(t, s)

	out := logs.String()
	if !strings.Contains(out, "cron: fire panicked") {
		t.Fatalf("a fire that panicked left no trace:\n%s", out)
	}
	if !strings.Contains(out, "job=job-panic") {
		t.Fatalf("the log line does not name the job:\n%s", out)
	}
	if !strings.Contains(out, "the fire's runtime panicked") {
		t.Fatalf("the log line does not carry the panic value:\n%s", out)
	}

	// claim 已经还回去了，所以同一个 job 下一轮还能被 fire 一次。
	// 第一次 fire 已经把 next_run_at 推到 now+1h（`nextFire` → `ParseSchedule("every 1h", now)`），
	// 而 `DueJobs` 只返回 `next_run_at <= now` 的行——**时钟停在 now，第二轮一条都不会 fire**。
	// 照既有 `TestSchedulerHoldsAJobWhileItsFireRuns`（`scheduler_test.go:753`）的写法把时钟推过下一轮。
	clock = now.Add(2 * time.Hour)
	s.RunDue(ctx)
	waitIdle(t, s)
	if got := strings.Count(logs.String(), "cron: fire panicked"); got != 2 {
		t.Fatalf("the job fired %d times after its first fire panicked, want 2:\n%s", got, logs.String())
	}
}
```

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn \
  -run TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim -count=1
```

期望**整个测试二进制崩溃**，输出里有 `panic: the fire's runtime panicked [recovered]`
或裸的 `panic: the fire's runtime panicked` 加一段 goroutine 栈，退出码非 0。
这就是红。如果它反而 PASS 了，说明内容锚漂移（已有人加了 recover），**STOP**。

### Step 2 — Part A：给三个 goroutine 加 recover

`runDueJobs`（`:234-237`）：

```go
		go func(j state.CronJob) {
			defer s.release(j.ID)
			defer func() {
				if recovered := recover(); recovered != nil {
					s.logger().Error("cron: fire panicked", "job", j.ID, "panic", recovered)
				}
			}()
			s.fire(ctx, j, "schedule")
		}(job)
```

`RunNow`（`:277-280`）：

```go
	go func() {
		defer s.release(job.ID)
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger().Error("cron: fire panicked", "job", job.ID, "panic", recovered)
			}
		}()
		s.fire(ctx, *job, "manual")
	}()
```

`runDueHeartbeats`（`:523-526`）：

```go
		go func(beat state.Heartbeat) {
			defer s.release("hb:" + beat.SessionID)
			defer func() {
				if recovered := recover(); recovered != nil {
					s.logger().Error("heartbeat: fire panicked", "session", beat.SessionID, "panic", recovered)
				}
			}()
			s.fireHeartbeat(ctx, beat)
		}(hb)
```

**defer 的顺序是关键**：Go 的 defer 是 LIFO，所以写在**后面**的 recover 先执行、
先把 panic 吃掉，然后 `s.release(...)` 才运行。如果顺序写反（recover 在 release 之前注册），
recover 会在 release **之后**才跑——那样其实也还行，但一旦有人在 recover 里做别的事就会踩坑。
按上面给的顺序写，语义是明确的：**先恢复，再释放**。

**Verify**：

```bash
grep -c 'recover()' pkg/turn/scheduler.go        # 期望 3
grep -c 'fire panicked' pkg/turn/scheduler.go    # 期望 3
gofmt -l pkg/turn                                 # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn        # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn \
  -run TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim -count=1     # 期望 PASS
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1 # 期望全绿
```

### Step 3 — Part B 的红测试

在 `pkg/turn/events_test.go` 末尾追加。fixture 直接抄
`TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（`:649-690`）的前半段。
按需补 import（`context`、`path/filepath`、`time`、`state`、`require` 都已在该文件里）。

```go
// TestAbandonedRunReaperStopInterruptsItsFirstPass 钉住 stop() 的契约：
// 它取消的是回收器自己的 loopCtx，所以首轮也必须跑在那个 ctx 上——
// 否则一次 stop() 要等一个它管不着的调用方 ctx 才能返回。
//
// 注意这里断言的不是「stop() 立刻返回」：Settle 转发到的
// CollectRunDeliverables 用 context.WithoutCancel 刻意脱离取消
// （deliverables.go:259），一个被取消的 turn 已经写下的文件仍然是用户该收到的。
// 本测试的 Settle 自己尊重 ctx，所以它验的是 ReapOnce 把哪个 ctx 交了下来。
func TestAbandonedRunReaperStopInterruptsItsFirstPass(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, state.NewSessionStore(db, "main").Ensure(ctx, "s1", "s1"))
	dead := &state.RunStore{DB: db, Owner: "owner-dead"}
	stopLease, err := dead.HoldOwnerLease(ctx)
	require.NoError(t, err)
	_, err = dead.CreateRun(ctx, "s1", "a turn the process never finished")
	require.NoError(t, err)
	stopLease()

	settling := make(chan struct{})
	var once sync.Once
	reaper := AbandonedRunReaper{
		Runs: dead,
		Settle: func(settleCtx context.Context, _, _ string) {
			once.Do(func() { close(settling) })
			// 尊重交下来的 ctx：这正是本测试要观察的那个 ctx。
			<-settleCtx.Done()
		},
		Publish: func(context.Context, string, string, string, any) error { return nil },
	}

	// Start 的调用方 ctx 永远不会被取消（Background），所以只有 loopCtx
	// 能让 Settle 返回。
	stop := reaper.Start(ctx)
	select {
	case <-settling:
	case <-time.After(5 * time.Second):
		t.Fatal("the first pass never reached Settle")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop() waited on a first pass it should have been able to interrupt")
	}
}
```

需要 `sync` import（该文件若未引入则补上）。

**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn \
  -run TestAbandonedRunReaperStopInterruptsItsFirstPass -count=1 -timeout 60s
```

期望**失败**，报 `stop() waited on a first pass it should have been able to interrupt`。
（`Settle` 卡在 `<-settleCtx.Done()` 上，而 `settleCtx` 是 `context.Background()`，永不 Done。）

### Step 4 — Part B：改一行 ctx

`pkg/turn/events.go:555`：

```go
		r.ReapOnce(ctx)
```
→
```go
		r.ReapOnce(loopCtx)
```

同时把 `:543-549` 的文档注释**追加**一句（不删原有的 owner 裁决记录）：

```go
// Start then reaps every state.RunOwnerLease, until stop. The interval matches
// the lease: a dead process's runs become readable as abandoned exactly one
// cycle after its last heartbeat expires. The first reap runs in the loop's own
// goroutine rather than before it: settling a dead run's deliverables can take
// up to turnDeliverableTimeout each, and a process must not hold its startup
// for the runs another one left behind (owner, 2026-11-21 — the frame is a
// cycle late instead). Every pass, the first included, runs on the loop's own
// context, so stop reaches the pass in flight; the caller's context decides
// when the reaper was built, not how long a pass may run. A Settle already in
// progress still runs to its own bound: CollectRunDeliverables detaches from
// cancellation on purpose, because a cancelled turn's writes are still the
// user's to receive.
```

改完之后 `Start` 的 `ctx` 形参**不再被使用**。这是预期的：
`go vet` 不会报未使用的函数形参，`gofmt` 也不会。
**不要**把形参删掉——两个生产调用点（`serve_run.go:212`、`notify.go:1799`）
和两个测试（`events_test.go:676`、`run_control_test.go:1625`）都在传它，
删掉是签名变更，超出本计划范围。也**不要**为了消掉「未使用」而加 `_ = ctx`。

**Verify**：

```bash
grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go       # 期望 0
grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go   # 期望 2
grep -c 'owner, 2026-11-21' pkg/turn/events.go     # 期望 1（裁决记录仍在）
gofmt -l pkg/turn                                   # 无输出
CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn          # 无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn \
  -run 'TestAbandonedRunReaper' -count=1 -v
```

最后一条必须**四个都 PASS**：新测试，加上既有的三个
`TestAbandonedRunReaperReportsEachEndingOnce`（`:190`）、
`TestAbandonedRunReaperSettlesDeliverablesBeforeTheEnding`（`:541`）、
`TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（`:649`，owner 裁决守卫）。
如果最后一个挂了，说明你动了首轮的位置（把它挪出 loop goroutine 了），改回去。

### Step 5 — 全套门禁

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
gofmt -l cmd pkg third_party plugins
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/turn -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/state -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1 2>&1 | grep -E '^\s*--- FAIL' | sort | diff /tmp/arch-before.txt -   # 期望：无输出
```

`pkg/gateway` 与 `pkg/tui` 在范围内，因为它们是 `AbandonedRunReaper.Start` 的两个生产调用点
（`serve_run.go:203-213`、`notify.go:1790-1799`），
且 `pkg/gateway/run_control_test.go:1611-1626` 的 `startGatewayReaper`
刻意按生产方式接线（它先手动 `ReapOnce(context.Background())` 再 `Start`，
所以本改动不影响它的断言）。

## Test plan

| 测试 | 文件 | 类型 | 断言 |
|---|---|---|---|
| `TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim`（新） | `pkg/turn/scheduler_test.go` | 红（进程崩溃）→绿 | 日志里有 `cron: fire panicked` + `job=` + panic 值；claim 已释放，同一 job 能再 fire 一次 |
| `TestAbandonedRunReaperStopInterruptsItsFirstPass`（新） | `pkg/turn/events_test.go` | 红→绿 | `stop()` 在 5 秒内返回 |
| `TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass`（既有，`:649`） | `pkg/turn/events_test.go` | owner 裁决守卫 | `Start` 不阻塞调用方；首轮在后台跑 |
| `pkg/turn/scheduler_test.go` 全套（既有） | — | 回归守卫 | claim/release、settle CAS、投递状态机不变 |
| `pkg/gateway/run_control_test.go` 的 reaper 相关（既有） | — | 回归守卫 | 生产接线下的回收行为不变 |

`RunNow` 与 `runDueHeartbeats` 两条路径**没有各自的 panic 测试**——
这是诚实的验证边界：三处的 recover 是同一个三行形状，
为它写三份 fixture（心跳要 `Store.DueHeartbeats` 的行、`RunNow` 要一个已存在的 job）
换来的只是重复。它们由 Done criteria 的 grep（`recover()` 计数为 3）
加 `pkg/turn` 全套继续绿来保证。
**不要**为了能测而把三处抽成一个共用的 `goFire(...)` helper——那会改变
`s.release` 的 key 形状（`j.ID` vs `"hb:"+beat.SessionID`），风险大于收益。

## Done criteria

```bash
# 1. 三个 fire goroutine 都有 recover，且都在 release 之后注册
grep -c 'recover()' pkg/turn/scheduler.go                                    # 3
grep -c 'fire panicked' pkg/turn/scheduler.go                                # 3
# release 仍然是每个 goroutine 的第一个 defer
git diff 10a49b81 -- pkg/turn/scheduler.go | grep -E '^\+.*defer s\.release'  # 期望：无输出（一行都没动）

# 2. 首轮跑在 loopCtx 上
grep -c 'r.ReapOnce(ctx)' pkg/turn/events.go                                 # 0
grep -c 'r.ReapOnce(loopCtx)' pkg/turn/events.go                             # 2

# 3. owner 裁决的记录与守卫都还在
grep -c 'owner, 2026-11-21' pkg/turn/events.go                               # 1
grep -c '^func TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass' pkg/turn/events_test.go   # 1（不带 `^func` 会数到 doc 注释里的那一行 = 2）

# 4. 没有顺手改到刻意脱离取消的那一行
grep -c 'context.WithoutCancel(ctx), turnDeliverableTimeout' pkg/turn/deliverables.go     # 1
git diff --stat 10a49b81 -- pkg/turn/deliverables.go                         # 期望：无输出

# 5. 没有新增 helper、没有新增定时器、没有改签名
git diff 10a49b81 -- pkg/turn/scheduler.go pkg/turn/events.go \
  | grep -E '^\+func |^\+.*time\.(After|NewTimer|Sleep)'                     # 期望：无输出
git status --porcelain -- pkg/gateway/serve_run.go pkg/tui/notify.go          # 期望：无输出
# （不能拿 10a49b81 当基线：pkg/tui/notify.go 自基线起已有无关漂移（f0c7c160 的 roster 改动，+6 行），
#   基线 diff 永远非空。判据是「本计划没有动这两个文件」。）

# 6. 两个新测试通过
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1 -timeout 300s \
  -run 'TestSchedulerAFireThatPanicsKeepsTheProcessAndReleasesItsClaim|TestAbandonedRunReaper'   # 全 PASS

# 7. 全套门禁 + race
gofmt -l cmd pkg third_party plugins                                          # 空
CGO_ENABLED=1 go vet -tags fts5 ./...                                         # 静默
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/turn -count=1   # ok
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/tui ./pkg/state -count=1   # ok
```

## STOP conditions

1. **想把三处 recover 抽成一个共用 helper**（例如 `func (s *Scheduler) goFire(key string, fn func())`）。
   不要——`release` 的 key 形状不同（`j.ID` / `job.ID` / `"hb:"+beat.SessionID`），
   抽象会把一个纯增量的改动变成一次重构。
2. **想在 recover 里 settle 那条 fire 记录**（比如加一个 `ErrCode: "fire_panicked"` 的 settle）。
   这需要把 `fire` 拆开才能拿到 `rec`，超出本计划范围。见 Maintenance。
3. **想删掉 `Start(ctx)` 的 `ctx` 形参**（它在 Part B 之后不再被使用）。不要，那是签名变更，
   会牵动两个生产调用点和两个测试。
4. **`TestAbandonedRunReaperStartDoesNotWaitForItsFirstPass` 挂了**。
   那说明首轮被挪出了 loop goroutine，违反了 owner 2026-11-21 的裁决。改回去。
5. **想让 `stop()` 立刻返回**，因而去动 `deliverables.go:259` 的 `context.WithoutCancel`
   或 `turnDeliverableTimeout`。不要——那一行的注释写明了理由：
   一个被取消的 turn 已经写下的文件仍然是用户该收到的。
6. **`-race` 报出新的竞态**。先确认它不是既存的（在**改动前**跑一次
   `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -race ./pkg/turn -count=1` 把结果存下来对比；
   **不要用 `git stash`**——这个树里可能还有别人的未提交改动）；
   如果是本计划引入的，停下报告，不要用 `sync.Mutex` 随手盖掉。
7. **`pkg/architecture` FAIL 名单变长**（与 `/tmp/arch-before.txt` diff 非空）。
8. **Step 1 的红测试没有崩溃而是 PASS 了**——内容锚漂移，停下报告。

## Maintenance

- **一次 panic 的 fire 会留下一条 open 的 `fb_cron_runs` 记录**（`StartRun` 成功、
  `StartFire` panic 的情况）。它不会卡住 job：`fireAlive`（`:243-256`）读
  `LatestOpenFire` 后问 `FireRunState`，拿到的 `run.Alive` 是 false 就放行；
  `SettleFires`（`:359-374`）对 `!run.Ended` 的记录只是 `continue`，所以它一直躺在
  `OpenFires` 的结果里被跳过。要彻底清理需要一个「open 但从未起过 run 的 fire」的
  回收规则，那是一个独立的小计划。**现在有了 `cron: fire panicked` 这条日志，
  至少能查出这些记录是怎么来的。**
- **`s.logger()` 的 `Log` 字段可能为 nil**，`logger()`（`:134-139`）会退回 `slog.Default()`。
  recover 里调它是安全的：`logger()` 只读 `s.Log` 这个字段，不碰 `s.mu`，
  所以不会与 `s.release`（要拿 `s.mu`）形成任何顺序问题。
- **新增一个把运行时回调甩到 goroutine 上的地方时**，照本计划的形状写：
  `defer s.release(key)` 先注册，recover 后注册（LIFO ⇒ 先恢复后释放），
  日志走 `s.logger()`，消息前缀沿用该子系统的既有前缀（`cron: ` / `heartbeat: `）。
- **与 plan 479 的关系**：479 让「run 的终态写不进去」留痕，本计划让
  「run 根本没被起来 / 起来时崩了」留痕且不致命。两者落地后，一条
  `cron: fire panicked` 日志后面如果跟着一条 `set run status … err=…`，
  说明 panic 发生在 run 已经建起来之后——那是排查的入手点。
- **Part B 之后 `Start` 的 `ctx` 形参是死的**。将来若有人要给它加用途
  （比如从 ctx 里取 trace/tenant），要记住首轮与后续轮次现在共用 `loopCtx`，
  任何从 `ctx` 派生的值都得在 `loopCtx` 构造时（`:551`）就接进去。
