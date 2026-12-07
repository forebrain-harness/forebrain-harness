# Plan 460: TUI 账号页的额度读取不再阻塞界面

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch pkg/tui/setup.go` 成功后，
> `git diff --stat a55d086e -- pkg/tui/setup.go pkg/tui/setup_test.go` 与
> `git status --porcelain -- pkg/tui/setup.go pkg/tui/setup_test.go`；任一 in-scope 文件有未提交改动
> （plan 449 写就时本文件就是未提交改动），或与下文「Current state」摘录不一致即 STOP。

## Status

- **Priority**: P2
- **Effort**: M
- **Risk**: MED（TUI 里新增 goroutine 与共享 map）
- **Depends on**: plan 449（MiniMax M 计划登录）已提交到 dev；与 458/459 互不依赖
- **Category**: bug
- **Planned at**: commit `a55d086e`, 2026-12-07（含当时未提交的 plan 449 工作区改动）

## Why this matters

plan 449 在 `/connect` 的账号页下加了一行计划剩余额度（`5h 58% · wk ∞`）。读它的调用
（`reader.Usage(...)`，向厂商发一次 HTTP，5 秒超时）发生在 `pickAccount` **画出选择器之前**、TUI 自己的
goroutine 上。此前这页只做本地读取（probe/account 都是读文件或 DB），从不碰网络；现在只要本机存着
MiniMax 登录而厂商慢或不可达（断网、未走代理），`/connect` 进账号页就会整屏冻结最多 5 秒，Esc 也无响应。
额度是装饰：装饰不能挡住页面。

## Current state

- `pkg/tui/setup.go` — `/connect` 向导。`llmSetup.run()`（写就时 519 行起）是页面循环：
  `defer setSetupPage(...)`、`defer s.closeState()`，然后 `for { switch s.page { ... case setupPageAccount: forward, err = s.pickAccount() ... } }`。
  `closeState()`（2440 行）关闭 `s.db`；`s.ctx()`（2461 行）回 `s.cfg.Context` 或 `context.Background()`。
- `setup.go:474-483` 的缓存字段：

```go
	// usage is the plan meter this setup already read for a subscription, one
	// per id, and usageAsked marks the ids already read: a plan that answers no
	// meter (or answers badly) is not asked again on the next repaint of the
	// account page. A vendor call, unlike the account read, so it is cached.
	usage      map[string]string
	usageAsked map[string]bool
```

- `setup.go:1080-1128` 的读取（阻塞所在）：

```go
const usageReadTimeout = 5 * time.Second
...
func (s *llmSetup) usageLine(sub subscription.Subscription) string {
	reader, ok := sub.(subscription.UsageReader)
	if !ok {
		return ""
	}
	if s.usageAsked[sub.ID()] {
		return s.usage[sub.ID()]
	}
	if s.usage == nil {
		s.usage = make(map[string]string, len(subscriptions()))
	}
	if s.usageAsked == nil {
		s.usageAsked = make(map[string]bool, len(subscriptions()))
	}
	s.usageAsked[sub.ID()] = true
	usageCtx, cancel := context.WithTimeout(context.Background(), usageReadTimeout)
	defer cancel()
	usage, found, err := reader.Usage(usageCtx, s.signInEnv())
	if err != nil || !found {
		return ""
	}
	parts := make([]string, 0, len(usage.Windows))
	for _, window := range usage.Windows {
		label := "5h"
		if window.Kind == subscription.UsageWeekly {
			label = "wk"
		}
		switch {
		case window.Unlimited:
			parts = append(parts, label+" ∞")
		case window.RemainingPercent != nil:
			parts = append(parts, fmt.Sprintf("%s %d%%", label, *window.RemainingPercent))
		}
	}
	line := strings.Join(parts, " · ")
	if line != "" {
		s.usage[sub.ID()] = line
	}
	return line
}
```

- 调用点 `setup.go:1747-1749`，在 `pickAccount` 的 `for` 循环里、`items` 与 `SelectRich` 之前：
  `if usage := s.usageLine(sub); usage != "" { title += "\n" + usage }`。
- `setup.go:1134-1141` `forgetSubscription(id)`（退出登录后调用）删 `s.usage[id]`、`s.usageAsked[id]`。
- `s.signInEnv()`（2408 行）→ `subscriptionEnv()` → `s.stateDB()` **惰性打开 `s.db`**——只能在 UI goroutine 上调用，
  不能放进新 goroutine（会和 UI 侧的 `s.db` 读写竞争）。
- `subscription.UsageReader` 接口（`pkg/subscription/usage.go:48-50`）：
  `Usage(ctx context.Context, env Env) (usage Usage, found bool, err error)`；MiniMax 实现内部先本地读登录、
  再以 20 秒超时打厂商（`pkg/subscription/minimax.go:293-321`）。`ctx` 取消会让 HTTP 立即返回。
- 订阅注册表在 `pkg/tui` 里是包级函数值 `subscriptions`（测试用 `withSubscriptions` 替换，`setup_test.go:631-636`）。
- 测试缝：`fakeSubscription`（`setup_test.go:407-430`，已实现 `Usage`，回 `usage/usageFound/usageErr`）；
  `runAccountPageSetup(t, cfg, sub)`（1025-1032 行）直接把 `setup.page` 设成账号页再 `run()`；
  `fakeSelector` 记录每次 `SelectRich` 的标题到 `selectLabels`；既有用例
  `TestAccountPageShowsThePlanMeter`（1057 行起）断言第一次画出的标题就含 `5h 58% · wk ∞`。
- 仓库惯例（`CONTRIBUTING.md` Ground rules / `FOREBRAIN.md`）：行为共享的放引擎，surface 只画；
  TUI 现有的后台等待都「启动一次、ctx 取消、返回前 join」（见 `setup.go:1600-1628` 登录等待的写法）。注释英文写「为什么」。
- 真机：项目有 `run-forebrain` 技能（fake-provider 驱动、隔离 `FOREBRAIN_HOME`、发键、截图）。

## Commands you will need

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

| Purpose | Command | Expected on success |
|---|---|---|
| Format | `gofmt -l pkg/tui` | 无输出 |
| Vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui/` | 无输出，exit 0 |
| 聚焦测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 -run 'TestAccountPage' ./pkg/tui/` | `ok` |
| 竞态 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -race -tags fts5 -count=1 -run 'TestAccountPage' ./pkg/tui/` | `ok`，无 `DATA RACE` |
| 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/tui/` | `ok`（写就时约 234 秒） |

## Scope

**In scope**：
- `pkg/tui/setup.go`
- `pkg/tui/setup_test.go`

**Out of scope**：
- `SetupSelector` 接口与任何 selector 实现（不给选择器加「实时重绘」能力——那要改三端选择器契约，另立计划）。
- `pkg/subscription`、`pkg/llm/minimax`（超时值、缓存策略都在 surface 侧解决）。
- 网页与 VS Code 的额度行（459）。

## Git workflow

- 在 `.worktrees/460-tui-usage-prefetch` 隔离 worktree 里做（从 dev HEAD 建）。
- 一个提交：`fix(tui): read the plan meter off the UI goroutine`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。

## Steps

### Step 1: 缓存加锁，读取拆成「发起」与「取值」

`pkg/tui/setup.go`：

1. 字段：保留 `usage`/`usageAsked`，新增
   ```go
   	// usageMu guards usage and usageAsked: the meter is read off the UI
   	// goroutine (startUsagePrefetch) and painted on it (usageLine).
   	usageMu sync.Mutex
   	usageWG sync.WaitGroup
   ```
2. 把 `usageLine` 里从 `usageCtx, cancel := ...` 到 `return line` 的部分抽成纯函数
   `usageMeterLine(usage subscription.Usage) string`（返回 `""` 表示没有可画的），便于测试与复用。
3. 新方法：

```go
// askUsage starts the meter read for sub once per setup run and returns at
// once: the vendor call runs beside the page, and the line is painted from
// s.usage whenever a repaint finds it. env is resolved here, on the UI
// goroutine, because the state database is opened lazily and is not safe to
// touch from the reader.
func (s *llmSetup) askUsage(ctx context.Context, sub subscription.Subscription) {
	reader, ok := sub.(subscription.UsageReader)
	if !ok {
		return
	}
	s.usageMu.Lock()
	if s.usageAsked == nil {
		s.usageAsked = make(map[string]bool, len(subscriptions()))
		s.usage = make(map[string]string, len(subscriptions()))
	}
	if s.usageAsked[sub.ID()] {
		s.usageMu.Unlock()
		return
	}
	s.usageAsked[sub.ID()] = true
	s.usageMu.Unlock()
	env := s.signInEnv()
	s.usageWG.Add(1)
	go func() {
		defer s.usageWG.Done()
		readCtx, cancel := context.WithTimeout(ctx, usageReadTimeout)
		defer cancel()
		usage, found, err := reader.Usage(readCtx, env)
		if err != nil {
			return
		}
		s.usageMu.Lock()
		defer s.usageMu.Unlock()
		// A sign-out while the read was in flight forgets the id; its late
		// answer must not bring the meter back.
		if !s.usageAsked[sub.ID()] {
			return
		}
		if found {
			s.usage[sub.ID()] = usageMeterLine(usage)
		}
	}()
}

// startUsagePrefetch asks the meter of every sign-in this machine already
// holds, so the account page usually finds it read by the time the person
// reaches it.
func (s *llmSetup) startUsagePrefetch(ctx context.Context) {
	for _, sub := range subscriptions() {
		if _, ok := sub.(subscription.UsageReader); !ok {
			continue
		}
		if s.probeSubscription(sub).State != turn.SignInUsable {
			continue
		}
		s.askUsage(ctx, sub)
	}
}

// waitUsagePrefetch returns when every meter read started so far has ended.
func (s *llmSetup) waitUsagePrefetch() { s.usageWG.Wait() }
```

4. `usageLine(sub)` 变成只读缓存（并在尚未发起时发起一次）：

```go
func (s *llmSetup) usageLine(sub subscription.Subscription) string {
	if _, ok := sub.(subscription.UsageReader); !ok {
		return ""
	}
	s.askUsage(s.ctx(), sub)
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	return s.usage[sub.ID()]
}
```

5. `forgetSubscription`：两处 `delete` 放进 `s.usageMu.Lock()/Unlock()`。
6. `run()`：在 `defer s.closeState()` **之后**注册 `defer s.stopUsagePrefetch()`（defer 后注册先执行，
   所以先停读取再关库），并在循环之前调用 `s.startUsagePrefetch(s.ctx())`：

```go
func (s *llmSetup) stopUsagePrefetch() {
	// ctx cancellation is what makes a read in flight return at once; the
	// wait after it is short by construction.
	<取消 startUsagePrefetch 所用的 ctx>
	s.usageWG.Wait()
}
```

   为此 `startUsagePrefetch` 用的是 `run()` 里新建的 `prefetchCtx, prefetchCancel := context.WithCancel(s.ctx())`，
   `stopUsagePrefetch` 调 `prefetchCancel()` 再 `Wait()`（把 cancel 存在 `llmSetup` 字段里，或让 `run()` 自己
   `defer func() { prefetchCancel(); s.usageWG.Wait() }()`——二选一，别两套）。

**Verify**: `gofmt -l pkg/tui` 无输出；`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui/` exit 0。

### Step 2: 既有用例适配——先等预读落地再画页

`runAccountPageSetup` 直接从账号页起跑，生产里由 `run()` 开头发起的预读在这里不会发生；既有用例
`TestAccountPageShowsThePlanMeter` 断言首次标题就含额度，所以测试夹具要显式预读并等它落地。
`setup_test.go` 的 `runAccountPageSetup` 改为：

```go
	setup := newLLMSetup(cfg)
	setup.setChoice(subscriptionChoice(sub))
	setup.startUsagePrefetch(context.Background())
	setup.waitUsagePrefetch()
	setup.page = setupPageAccount
	return setup.run()
```

（`fakeSubscription.Usage` 立即返回，所以这里不会等；`context` 已在该测试文件导入——没有就加。）

**Verify**: 聚焦测试命令 → `ok`（`TestAccountPageShowsThePlanMeter`、`TestAccountPageWithoutAPlanMeterShowsTheAccountAlone` 等照旧通过）。

### Step 3: 新用例——页面不等厂商

`fakeSubscription` 加两个字段：`usageGate chan struct{}`（非 nil 时 `Usage` 先等它或 `ctx.Done()`）、
`usageCalls atomic.Int32`（`Usage` 入口自增；`sync/atomic` 没导入就加）。`Usage` 改为：

```go
func (s *fakeSubscription) Usage(ctx context.Context, _ subscription.Env) (subscription.Usage, bool, error) {
	s.usageCalls.Add(1)
	if s.usageGate != nil {
		select {
		case <-s.usageGate:
		case <-ctx.Done():
			return subscription.Usage{}, false, ctx.Err()
		}
	}
	return s.usage, s.usageFound, s.usageErr
}
```

新用例（放在 `TestAccountPageShowsThePlanMeter` 之后）：

```go
// The account page is drawn while the vendor is still thinking: the meter is
// read beside the page, never in front of it, and a read still in flight when
// the page leaves is cancelled and joined.
func TestAccountPageNeverWaitsForThePlanMeter(t *testing.T) {
	sub := chatGPTLike()
	sub.check = turn.SignInCheck{State: turn.SignInUsable}
	sub.hasAccount = true
	sub.account = subscription.Account{Name: "dev@example.test"}
	percent := 58
	sub.usageFound = true
	sub.usage = subscription.Usage{Windows: []subscription.UsageWindow{{Kind: subscription.UsageInterval, RemainingPercent: &percent}}}
	sub.usageGate = make(chan struct{})
	selector := &fakeSelector{selects: []string{accountContinue, "gpt-future", subagentsNo}}
	done := make(chan error, 1)
	go func() {
		_, _, err := runAccountPageSetup(t, setupTestConfig(t, selector), sub)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the account page waited for the plan meter")
	}
	if sub.usageCalls.Load() != 1 {
		t.Fatalf("usage reads = %d, want exactly 1 (asked beside the page)", sub.usageCalls.Load())
	}
	if strings.Contains(selector.selectLabels[0], "58%") {
		t.Fatalf("account page title = %q, want no meter before the vendor answered", selector.selectLabels[0])
	}
	if !strings.Contains(selector.selectLabels[0], "Signed in as dev@example.test") {
		t.Fatalf("account page title = %q, want the account line", selector.selectLabels[0])
	}
}
```

注意：`runAccountPageSetup` 里的 `waitUsagePrefetch()` 在这个用例里会阻塞到 5 秒超时——所以 Step 2 的夹具改动
必须可关：给 `runAccountPageSetup` 加一个变体 `runAccountPageSetupAwaiting(t, cfg, sub, await bool)`，原函数
等价于 `await=true`，本用例用 `await=false`（只发起预读、不等）。

**Verify**: 聚焦测试命令 → `ok`；把 Step 1 的 `askUsage` 临时改回同步读取（直接调用 `reader.Usage`）再跑，
新用例必须 **FAIL**（超时）；恢复后必须通过。竞态命令 → `ok` 且输出里没有 `DATA RACE`。

### Step 4: 整包与真机

**Verify**: 整包命令 → `ok`。

真机（用项目 `run-forebrain` 技能，先加载它）：
1. 按技能的 fake-provider 流程起一个隔离 `FOREBRAIN_HOME` 的 TUI；首次启动后找到状态库文件
   （`ls "$FOREBRAIN_HOME"/*.db "$FOREBRAIN_HOME"/*.sqlite* 2>/dev/null`）。
2. 播种一条 MiniMax 登录（store 装上后 `Load` 只读 DB，文件回落不会被看到）：
   ```bash
   sqlite3 "$DB" "INSERT INTO fb_config(section,value_json,updated_at_ms) VALUES('auth.minimax-mcode','{\"access_token\":\"seed\",\"refresh_token\":\"seed\",\"expires_at\":\"2099-01-01T00:00:00Z\",\"identity\":\"mcode\",\"region\":\"global\"}',0)"
   ```
   （表与列名来自 `pkg/state/config_store.go:50-53` 的 upsert SQL；section 名来自 `pkg/process/config_db.go`
   的 `minimaxCredentialSection`。）
3. `/connect` → 选「MiniMax Code (Global)」→ **1 秒内**截图：账号选择器已经画出、账号行在、无额度行
   （播种的令牌会被真实额度端点拒绝，属预期）。
4. 离开页面无卡顿；无 goroutine 泄漏告警。
若技能 harness 播种不了登录（找不到库文件 / sqlite3 不可用），该步记 **BLOCKED**，报告里写下失败的命令与原文报错，不要改代码绕过。

## Test plan

- `TestAccountPageShowsThePlanMeter`（既有，夹具改为显式预读＋等待）：读到了就画。
- `TestAccountPageNeverWaitsForThePlanMeter`（新）：厂商不答时页面照画、读取只在旁边发生一次。
- `TestAccountPageWithoutAPlanMeterShowsTheAccountAlone`（既有）：读失败不画。
- 竞态：`-race` 跑账号页用例。
- Verification：整包命令 → `ok`。

## Done criteria

- [ ] `gofmt -l pkg/tui` 无输出；Vet 行命令 exit 0
- [ ] 聚焦测试与竞态命令均 `ok`；`go test ... ./pkg/tui/` 整包 `ok`
- [ ] `grep -n "reader.Usage(" pkg/tui/setup.go` 只有一处，且在 `askUsage` 启动的 goroutine 内
- [ ] `grep -n "usageMu" pkg/tui/setup.go` 在 `usageLine`/`askUsage`/`forgetSubscription` 三处都有加锁
- [ ] 真机步完成，或报告里写明 BLOCKED 的命令与报错
- [ ] `git status --porcelain` 只有 Scope 内 2 个文件
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `git ls-files --error-unmatch pkg/tui/setup.go` 失败，或文件里没有 `func (s *llmSetup) usageLine(`（plan 449 这部分已被改写）。
- `subscription.Env` 的 `DB` 字段被 `Usage` 实现用于查询（那样新 goroutine 会碰 `s.db`，需要改成先在 UI goroutine 解析 env——本计划已这么写；若仍不够，停下报告）。
- 某步验证在合理修正后仍失败两次。
- 真机步发现问题不是「阻塞」而是别的（例如选择器根本画不出来）：记录现象并 STOP，不要顺手修。

## Maintenance notes

- 评审重点：goroutine 的生命周期（ctx 取消 → 返回前 join）、`signInEnv()` 是否只在 UI goroutine 调用、
  `forgetSubscription` 后迟到的读是否被丢弃、`run()` 的 defer 顺序（先停读取再关库）。
- 以后若选择器契约加了「实时重绘」能力（像登录面板的 live line），可把预读结果推给选择器而不是等下次重绘；本计划的缓存与锁可直接复用。
- 首次进账号页时若预读尚未返回，这一帧没有额度行，下次重绘才有——这是刻意的取舍（不阻塞优先于首帧齐全），写在了 `askUsage` 的注释里。
- 延后：网页端 `loadOffers` 的迟到响应覆盖（与 offers 同模式）不在本计划内。

## Implementation Status

- **Verdict**: APPROVE（2026-12-07 `execute`，advisor 复核执行器 `general-purpose`）。
- **Worktree**: `.worktrees/460-tui-usage-prefetch`／分支同名，起点 dev `f5ef76f4`；提交 `fd36841e`（`pkg/tui/setup.go` +129/−30、`pkg/tui/setup_test.go` +69/−3）。已 `--no-ff` 并入 dev（合并提交 `56468100`），未 push。
- **advisor 亲跑**: `gofmt -l pkg/tui` 无输出；`go vet -tags fts5 ./pkg/tui/` 静默；`-run TestAccountPage` `ok`；`-race -run TestAccountPage` `ok` 且无 `DATA RACE`；整包 `./pkg/tui/` `ok` 229.9s；`grep -n "reader.Usage(" pkg/tui/setup.go` 仅 1 处（`setup.go:1176`，`askUsage` 的 goroutine 内）；`usageMu` 覆盖 `usageLine`/`askUsage`/`usageReads`/`stopUsagePrefetch`/`forgetSubscription`；负证亲跑——`-overlay` 把 `go func()` 改成同步调用后 `TestAccountPageNeverWaitsForThePlanMeter` 5.00s 超时 FAIL（`the account page waited for the plan meter`），不带 overlay 即 `ok`。
- **执行器报告（advisor 未复跑）**: 真机＝隔离 `FOREBRAIN_HOME` 的 fake-provider TUI，向状态库播种 `auth.minimax-mcode` 后 `/connect` → MiniMax Code (Global)：账号页 0.026s（第二次 0.065s）画屏、无额度行，Esc 退出 0.084s；`run-forebrain` 的 `REPO` 在 worktree 布局下少一层，靠预建 `$WORK/forebrain` 绕过，未改 harness。
- **偏差（已接受）**: 采用计划允许的第二种做法——cancel 存到 `llmSetup` 字段（`usageCtx`/`usageCancel`，由第一次 `askUsage` 建立、`stopUsagePrefetch` 取消并清空）。原因：`runAccountPageSetupAwaiting(await=false)` 是在 `run()` 之外发起的预读，run 局部的 ctx 取消不到它，新用例会与自己的 5s 截止赛跑。`startUsagePrefetch` 对每个订阅做的 `probeSubscription` 与 provider 页同款、只读本地登录，未新增网络调用。
