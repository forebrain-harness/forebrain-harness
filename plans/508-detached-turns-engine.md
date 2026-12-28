# Plan 508: A detached turn and a scheduled fire's conversation move into the engine — the ground every surface's standing work will run on

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划把 detached turn 与 fire 对话下沉引擎，是为三端宿主调度器（510）铺路的引擎重构。owner 硬性要求「完全基于技能、禁止新增内置工具」且不允许引擎改动；配置用例不需要它——网关已有私有 `startDetachedTurn` 跑 fire（`pkg/gateway/run_control.go:1556`），调度器仅网关宿主即可满足「替用户配置」。重写后的 [495](495-forebrain-guide-skill.md) 不依赖本计划。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan depends on no other plan.** It changes five files that no plan in
> flight touches, and calls only functions the repository has today. It lands
> before or after [497](497-settings-tools.md), [499](499-mcp-server-tools.md),
> [501](501-manage-kinds.md), [502](502-model-services.md), [503](503-hooks.md),
> [505](505-task-tools.md), [506](506-primary-agents-engine.md) and
> [507](507-agent-tools.md) equally well: the one block it replaces in
> `pkg/process/open.go` is the same text either way.
>
> **Drift check (run first)**:
> `git diff --stat 0d0c69bf..HEAD -- pkg/gateway/run_control.go pkg/gateway/wsevents.go pkg/turn/scheduler.go pkg/turn/scheduler_test.go pkg/process/cron_service.go pkg/process/open.go`
> The last file may carry the two port assignments 497 and 499 add; anything else
> means an in-scope file changed since this plan was written — run the signature
> checks in Step 0 and read "Current state" against the live code before
> proceeding; on a mismatch treat it as a STOP condition. An edit whose **Find**
> block does not occur exactly once is the same signal.
>
> **Do not widen this plan**: no change to what a web page sees — not a status, an
> event, a transcript row or a log line; no surface starts hosting the scheduler
> here; no `.ts` file. The terminal and the editor window host the scheduler in
> the next plan, which needs this one.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：“定时任务的能力也必须下沉到底层引擎，tui端、vscode插件端和web端共享”
- **Effort**: M
- **Risk**: MEDIUM — 搬动的是网关里最长的一条后台路径（110 行），并且第一次让“没有渠道的进程”参与调度。行为由网关现成的 764 条测试钉住，一条都不改
- **Depends on**: 无
- **Blocks**: 终端与 VS Code 承载调度器的那份计划（三端都调这里搬出来的运行器）
- **Category**: refactor
- **Planned at**: commit `0d0c69bf`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：用 `go test -overlay` 把本计划的十个文件叠到 `0d0c69bf` 的构建上，主检出零写入）：**不依赖任何别的计划，所以单独验证过一遍**：只把这 10 个文件叠加到 `0d0c69bf` 的构建上——`go vet` 对 `./pkg/gateway`、`./pkg/process`、`./pkg/turn`、`./pkg/appserver` 无输出；`./pkg/gateway` **整包**通过（764 条测试一条没改），`./pkg/turn`、`./pkg/appserver` 整包通过；10 条新引擎测试（后台一轮对话 6 条、一次触发的对话 3 条、关闭环境 1 条）和 2 条新调度器测试逐条 PASS。再叠在 497–507 七份计划之上跑：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state`、`./pkg/architecture`、`./pkg/turn`、`./pkg/appserver` 九个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到（挂的是 497–507 的四个工具）。第一次全量跑时机器上同时在编译，`./pkg/tui` 另挂了一条 `TestApprovalOverlayQueuesBehindBusyInput`；单独重跑 3 次、再在空闲机器上整包重跑 1 次都通过——它测的是审批浮层的输入队列，本计划没有改终端的任何文件；**没有**去确认它在基线上是否本来就会在负载下抖动。按组装后的文档回放：16 处 Find / Replace 和 4 个新文件原样抽出来依次落下去，每一处恰好命中一次，替换文本写出来就通过 `gofmt`；动到的 10 个文件与测试所用副本逐字节相同。反证做过两次：删掉 `runDueJobs` 里 `mayRun` 那三行，`TestAHostWithoutChannelsLeavesDeliveringJobsAlone` 变红（没有渠道的宿主把要投递的任务也触发了）；删掉 `runDetachedTurn` 里调 `Park` 的三行，`TestADetachedTurnStopsOnAnApprovalAndIsParked` 变红（停在审批上的那一轮没进等待队列）；改回去两条都绿。干跑抓到并修掉了计划自身的四处毛病，都在引擎的运行器里：取消函数的类型和宿主对不上；宿主不登记运行控制时 `go vet` 把永不调用的取消判成泄漏（现在只有登记了的宿主才有可取消的上下文）；网关文件里 `os` 和 `filepath` 两个包搬家之后还有别的用处，不能删。**没有跑的**：`./...` 全量；以及 Test plan 一节需要真人的四条。**本计划不做的**：任何进程开始承载调度器——VS Code 的开关和终端的那一套运行时是下一份计划

## Why this matters

今天“一轮没人盯着后台跑的对话”只存在于网关里：`startDetachedTurn` 和 `runDetachedTurn` 两个函数，放在 `pkg/gateway/run_control.go`。定时任务的一次触发、心跳、额度用完后的自动续跑，都从这里开始。它们能用，是因为网关把自己那一套簿记写在里面了——事件发到 web 的总线、答案边写边推给页面、审批停在网关自己的等待队列上。

所以只有网关能跑定时任务。终端从不构建网关的 `Server`，VS Code 的进程虽然构建了它、却把调度器关着。

本计划之后，“开始一轮后台对话”是引擎里的一个函数：`process.StartDetachedTurn`。它自己只做三件事——先把运行记录建好（建不起来就如实报错，不留下一轮没人看的运行）、把这一轮交给界面的 `turn.Service`、把这一轮的每一种结局报告给界面。界面做什么簿记是界面的事，通过 `DetachedTurnHost` 里的函数交进来；没交的不会被调用。一次触发要开的那场对话（`CronService.OpenFire`）也从网关搬到了引擎。

网关的处理函数缩成一份适配器，行为一个字不变。对 web 用户没有任何可见的变化：同样的事件、同样的状态、同样的转录行。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 运行器搬进引擎，界面通过 `DetachedTurnHost` 交进自己的簿记；**留空的函数不会被调用** | 骨架和 web 无关，web 特有的只是“发到哪、怎么呈现、结束时写什么”。留空不调用，终端才能只交它有的那几样 |
| 每一步的次序和网关原来的代码逐行一样：登记运行 → `turn_started` → 写提示词行 → 提交；结束时的次序也一样 | “行为没变”只能靠次序不变来保证。网关的测试认的就是这一次序 |
| `detachedTurn` 在网关里留一个别名（`type detachedTurn = process.DetachedTurn`） | 四个构造它的地方和两条测试不用改 |
| `startDetachedTurn`、`startHeartbeatTurn`、`startCronFire`、`admitDetachedBatchTurn` 四个网关方法**留着**，名字和签名不变 | 测试直接调它们（`run_control_test.go` 里有九处） |
| 没有登记运行控制的界面，运行上下文就是 `context.Background()`；只有交了 `Track` 的界面才有可取消的上下文 | 网关的行为不变；`go vet` 也不再把一个永不调用的 cancel 判成泄漏 |
| 答案没有被流式推送时才整段发布一次——和原来一样。没有 `PublishEvent` 的界面什么都不发布 | 原来这一句直接调 web 的总线 |
| **没有渠道的进程既不认领“要把结果投递到渠道”的任务，也不替它结算**（`SchedulerDeps.CanDeliver`）；`nil` 表示不限制 | 结算就是投递。终端或编辑器窗口抢先把一次触发结算掉，答案就被记成“投递失败”，而网关本来能把它发出去。任务留在“到期”状态，等有渠道的进程上线后一个周期内触发 |
| “能不能投递”只看**这个进程有没有承载渠道**，不看某一个渠道的机器人有没有起来 | 网关开着渠道时行为和原来一模一样：机器人没起来，照旧触发并记成投递失败。这是网关自己的事，已有测试钉着 |
| 任务在运行中被删掉了：任何进程都可以结算它这一次触发 | 没有地方可投递了；原来的行为不变 |
| **没有心跳启动函数的宿主不认领任何一次心跳** | 认领之后才发现自己跑不了，这一次心跳就被跳过了——本来能跑的进程也轮不到。规则改在认领之前 |
| `Environment.Close` 先停调度器 | “进程退出了自然就不跑”。今天网关只是进程一死协程跟着没了；现在关闭环境会真的停下来，测试也能断言 |
| 一次触发要开的对话（`OpenFire`）是 `CronService` 的方法，按**调度器绑定的那个代理**读项目 | 它和调度器服务的是同一个代理；终端没有网关的 `projectStore()` 可用 |

## Current state

### 本计划搬动的（`pkg/gateway/run_control.go`，`0d0c69bf`）

| 位置 | 是什么 | 去向 |
| --- | --- | --- |
| `:1487` `detachedTurn` | 后台一轮对话的形状 | 引擎的 `process.DetachedTurn`；网关留别名 |
| `:1518` `startDetachedTurn` | 建运行记录、登记到运行控制、起协程 | 缩成一行；正文是 `process.StartDetachedTurn`，簿记在 `detachedTurnHost` |
| `:1565` `admitDetachedBatchTurn` | 批量任务的准入 | **不动** |
| `:1623` `runDetachedTurn` | 跑这一轮、报告每一种结局（110 行） | 引擎的 `runDetachedTurn` |
| `:1761` `startCronFire` | 开一场新对话，然后开始这一轮 | 前一半是 `CronService.OpenFire`；后一半留着 |
| `pkg/gateway/wsevents.go:27` `newTurnErrorDetail` | 给失败分类，供界面用自己的话来说 | 引擎的 `process.TurnErrorDetail`；网关留一行转调 |

### 本计划接上去的东西

- `pkg/turn/scheduler.go`：`SchedulerDeps` 是调度器向运行时要的几个函数；`runDueJobs` 先用 CAS 认领再一次触发，`SettleFires` 用 CAS 关闭并投递——两个进程谁先到谁做。
- `pkg/process/cron_service.go:75` `Bind`：把调度器指向一个主代理并启动它；`Stop()`（`:113`）停下它，任务留在磁盘上。今天只有网关调 `Bind`（`pkg/gateway/server.go:903`、`agents_api.go:239`）。
- `pkg/process/open.go:251` `Close`：停审批清理、停对等节点、关运行器、注销租约、关语言服务器、关数据库。**不停调度器。**

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `process.AgentContextForProject(base, stateRoot, sid, projectKey, projectRoot)` | `pkg/process/session_context.go:35` | 把对话所属的项目放进运行上下文 |
| `(RunStore).CreateRun`、`CancelRunningDescendants`、`FailRunningDescendants` | `pkg/state/runrt.go` | 运行记录；`CreateRun` 是“这个会话现在能不能开一轮”的唯一原子回答 |
| `(Service).Submit(ctx, req, sink)` | `pkg/turn/submit.go:74` | 三个界面共用的那一轮；停在审批上时回答 `TurnWaitingApproval` 和续跑状态 |
| `turn.PersistUserTurn(ctx, store, in)` | `pkg/turn/session.go:298` | 写这一轮的提示词行 |
| `(ProjectStore).Get`、`BindSession`、`CreateTask`、`AddTaskExecution` | `pkg/state/project_store.go:710`、`:1070`、`pkg/state/task_store.go:287` | 一次触发的对话所属的项目、绑定、批量任务 |
| `(SessionStore).EnsureAt(ctx, id, title, birth)` | `pkg/state/session_store.go:969` | 按出生信息写会话行 |
| `llm.Explain(err)` | `pkg/llm` | 给一次失败分类；分不出来时 `TurnErrorDetail` 回答 `nil` |

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 调度器的新测试 | Step 1 的那一条 | 2 条，全部 `--- PASS` |
| 引擎侧的新测试 | Step 2 的那一条 | 10 条，全部 `--- PASS` |
| 行为网：网关、轮次引擎、app server 整包 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/turn ./pkg/appserver -count=1` | 三行 `ok`（网关 764 条测试，一条不改） |
| 七个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/turn pkg/gateway` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/turn ./pkg/gateway ./pkg/tui ./pkg/appserver ./pkg/state` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/detached_turn.go`、`pkg/process/detached_turn_test.go`（新建）
- `pkg/process/cron_fire.go`、`pkg/process/cron_fire_test.go`（新建）
- `pkg/gateway/run_control.go`、`pkg/gateway/wsevents.go`
- `pkg/turn/scheduler.go`、`pkg/turn/scheduler_test.go`
- `pkg/process/cron_service.go`（`Bind` 多一行，一处注释）
- `pkg/process/open.go`（`Close` 多一行）
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/gateway` 的任何测试：它们是这一份计划的尺子。
- `pkg/gateway/server.go:903` 和 `agents_api.go:239` 的 `bindSchedulerTo`、`EnableStandingWork`、`pkg/appserver/appserver.go:118` 的 `EnableStandingWork: false`：哪个进程承载调度器是下一份计划的事。
- 终端的任何文件：终端怎么承载调度器、一轮后台对话在终端里怎么呈现、审批怎么处理，都是下一份计划。
- `pkg/turn/submit.go`：本计划只调用 `Submit`。
- [505](505-task-tools.md) 里“何时触发”的那两句话：等调度器真的进了终端和编辑器再改，现在改就是让卡片说谎。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/508-detached-turns-engine`，从 `0d0c69bf` 或更新的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先改调度器自己的规则（Step 1，不依赖别的包），再写引擎（Step 2），最后才让网关调引擎（Step 3）——每一步做完，包都能编译。


### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 0d0c69bf..HEAD -- pkg/gateway/run_control.go pkg/gateway/wsevents.go pkg/turn/scheduler.go pkg/turn/scheduler_test.go pkg/process/cron_service.go pkg/process/open.go
ls pkg/process/detached_turn.go pkg/process/detached_turn_test.go pkg/process/cron_fire.go pkg/process/cron_fire_test.go
wc -l pkg/gateway/run_control.go pkg/gateway/wsevents.go pkg/turn/scheduler.go pkg/turn/scheduler_test.go
grep -c 'func (s \*Server) startDetachedTurn(t detachedTurn) (string, error) {' pkg/gateway/run_control.go
grep -c 'func (s \*Server) runDetachedTurn(' pkg/gateway/run_control.go
grep -c 'type detachedTurn struct {' pkg/gateway/run_control.go
grep -c 'func (s \*Server) startCronFire(' pkg/gateway/run_control.go
grep -c 'func (s \*Server) startHeartbeatTurn(' pkg/gateway/run_control.go
grep -c 'func (s \*Server) admitDetachedBatchTurn(' pkg/gateway/run_control.go
grep -c 'func newTurnErrorDetail(err error) \*event.TurnErrorDetail {' pkg/gateway/wsevents.go
grep -c 'func (s \*Scheduler) RunDue(ctx context.Context) {' pkg/turn/scheduler.go
grep -c 'func (c \*CronService) Bind(ctx context.Context, agentID string, turns ScheduledTurns) {' pkg/process/cron_service.go
grep -c 'func (env \*Environment) Close() {' pkg/process/open.go
grep -c 'CanDeliver' pkg/turn/scheduler.go
grep -c 'env.Cron().Stop()' pkg/process/open.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/turn ./pkg/appserver -count=1
```

**Verify**：

- 第一条：`pkg/process/open.go` 可以带着 497、499 加的两处端口赋值出现；其它文件不该出现。多出来了，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条四行都是 `No such file or directory`。
- 第三条依次是 `2150`、`1107`、`646`、`981`。
- 第四到第十三条每条都返回 `1`：本计划替换的八个声明和接上去的两个函数签名一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的 **Find** 块来“适配”。
- 第十四、十五条都返回 `0`：调度器还不知道“能不能投递”，关闭环境也还不停调度器。
- 第十六条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 最后一条三行 `ok`——改动之前它们就是绿的。不是三行 `ok`，先弄清楚为什么再继续。

### Step 1: 调度器的两条规则

`pkg/turn/scheduler.go`。它向运行时多要一个回答：

`pkg/turn/scheduler.go`：

**Find**（恰好出现一次）：

```go
	// Maintain is the standing maintenance pass — today, deleting what the
	// retention has expired. Nil means the runtime has no maintenance to run.
	// It runs after settling, so what it reads has already been closed.
	Maintain func(ctx context.Context, now time.Time)
```

**Replace with**：

```go
	// Maintain is the standing maintenance pass — today, deleting what the
	// retention has expired. Nil means the runtime has no maintenance to run.
	// It runs after settling, so what it reads has already been closed.
	Maintain func(ctx context.Context, now time.Time)
	// CanDeliver reports whether this host can post a job's answer to its
	// channel. A job that delivers is left to a host that answers true: one
	// that answers false neither fires it nor closes its fire. Nil means
	// every job is this host's.
	CanDeliver func(channelID string) bool
```



到期的一次触发，认领之前先问这一句：

**Find**（恰好出现一次）：

```go
		if skip {
			continue
		}
		if !s.claim(job.ID) {
```

**Replace with**：

```go
		if skip {
			continue
		}
		if !s.mayRun(job) {
			continue
		}
		if !s.claim(job.ID) {
```



两条判断写在一起：

**Find**（恰好出现一次）：

```go
	return run.Alive, nil
}
```

**Replace with**：

```go
	return run.Alive, nil
}

// mayRun reports whether this scheduler fires the job: one that posts its
// answer to a channel is left to a host that can post there. Closing is
// mayClose's to judge, by the same rule.
func (s *Scheduler) mayRun(job state.CronJob) bool {
	return s.Deps.CanDeliver == nil || strings.TrimSpace(job.Deliver) == "" || s.Deps.CanDeliver(job.Deliver)
}

// mayClose reports whether this scheduler may close the fire: closing is what
// delivers the answer, so a fire whose job delivers is left to a host that
// can. A job deleted while its fire ran has nowhere to deliver, and is closed
// by whoever gets there first, as before.
func (s *Scheduler) mayClose(ctx context.Context, rec state.CronRun) bool {
	if s.Deps.CanDeliver == nil {
		return true
	}
	job, err := s.Store.GetJob(ctx, rec.JobID)
	if err != nil || job == nil {
		return true
	}
	return s.mayRun(*job)
}
```



结算时用同一个判断——结算就是投递：

**Find**（恰好出现一次）：

```go
		if rec.AgentID != s.AgentID {
			continue
		}
		run, err := s.Deps.FireRunState(ctx, rec.SessionID)
```

**Replace with**：

```go
		if rec.AgentID != s.AgentID {
			continue
		}
		if !s.mayClose(ctx, rec) {
			continue
		}
		run, err := s.Deps.FireRunState(ctx, rec.SessionID)
```



没有心跳启动函数的宿主，认领之前就让开：

**Find**（恰好出现一次）：

```go
		if hb.NextRunAt == nil {
			continue
		}
		if !s.claim("hb:" + hb.SessionID) {
```

**Replace with**：

```go
		if hb.NextRunAt == nil {
			continue
		}
		// A host with no way to start a heartbeat never claims one: a beat
		// claimed here and skipped would be lost to a host that can run it.
		if s.Deps.StartHeartbeat == nil {
			continue
		}
		if !s.claim("hb:" + hb.SessionID) {
```



追加在 `pkg/turn/scheduler_test.go` 的末尾：

`pkg/turn/scheduler_test.go`：

**Find**（恰好出现一次）：

```go
		t.Fatalf("order = %v, want settle then maintain", order)
	}
}
```

**Replace with**：

```go
		t.Fatalf("order = %v, want settle then maintain", order)
	}
}

// A host with no channels leaves a delivering job to a host that has them: it
// neither fires the job nor closes the fire a channel host started, so the
// answer is delivered rather than recorded as undeliverable. A job that
// delivers nowhere is every host's to run.
func TestAHostWithoutChannelsLeavesDeliveringJobsAlone(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 3, 15, 8, 0, 0, 0, time.UTC)
	delivering := state.CronJob{ID: "job-delivers", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", Prompt: "x", Deliver: "telegram", Enabled: true}
	_ = ApplySchedule(&delivering, now.Add(-2*time.Hour))
	_ = store.InsertJob(ctx, delivering)
	plain := state.CronJob{ID: "job-plain", Ag: "main", ProjectID: "prj-1", Sched: "every 1h", Prompt: "x", Enabled: true}
	_ = ApplySchedule(&plain, now.Add(-2*time.Hour))
	_ = store.InsertJob(ctx, plain)

	without := &fireStub{}
	deps := fireDeps(without, nil, func() time.Time { return now })
	deps.CanDeliver = func(string) bool { return false }
	s1 := &Scheduler{Store: store, AgentID: "main", Deps: deps}
	s1.RunDue(ctx)
	waitIdle(t, s1)
	if fires := without.fired(); len(fires) != 1 || fires[0].Job.ID != "job-plain" {
		t.Fatalf("a host without channels must fire the plain job alone: %#v", without.fired())
	}
	if saved, _ := store.GetJob(ctx, "job-delivers"); saved.RunCount != 0 {
		t.Fatalf("a host without channels fired the delivering job: %#v", saved)
	}

	with := &fireStub{}
	deps = fireDeps(with, nil, func() time.Time { return now })
	deps.CanDeliver = func(string) bool { return true }
	s2 := &Scheduler{Store: store, AgentID: "main", Deps: deps}
	s2.RunDue(ctx)
	waitIdle(t, s2)
	fires := with.fired()
	if len(fires) != 1 || fires[0].Job.ID != "job-delivers" {
		t.Fatalf("a host with channels must fire the delivering job: %#v", fires)
	}

	// The run ends. Closing the fire is what delivers, so the host without
	// channels leaves it open, and the host with them closes and delivers it.
	with.setRun(fires[0].SessionID, FireRun{Ended: true, Ending: FireEnding{Output: "the answer"}})
	s1.SettleFires(ctx)
	if runs, _ := store.ListRuns(ctx, "job-delivers", 10); len(runs) != 1 || runs[0].Status != state.CronStatusRunning {
		t.Fatalf("a host without channels closed the fire: %#v", runs)
	}
	rec := &recorder{}
	deps = fireDeps(with, rec.deliver, func() time.Time { return now })
	deps.CanDeliver = func(string) bool { return true }
	(&Scheduler{Store: store, AgentID: "main", Deps: deps}).SettleFires(ctx)
	if delivered := rec.deliveries(); len(delivered) != 1 || delivered[0] != "telegram:the answer" {
		t.Fatalf("delivered = %#v, want the single delivery by the host with channels", delivered)
	}
}

// A host with no way to start a heartbeat never claims one: the beat stays
// due for a host that can run it, instead of being skipped by one that cannot.
func TestAHostWithNoHeartbeatStarterClaimsNoBeat(t *testing.T) {
	ctx := context.Background()
	store := testStore(t)
	now := time.Date(2026, 3, 15, 8, 0, 0, 0, time.UTC)
	if err := state.NewSessionStore(store.DB, "main").Ensure(ctx, "s-1", "s-1"); err != nil {
		t.Fatalf("ensure session: %v", err)
	}
	hb := state.Heartbeat{SessionID: "s-1", IntervalSec: 300, Prompt: "anything new?"}
	if err := ApplyHeartbeatInterval(&hb, now.Add(-10*time.Minute), false); err != nil {
		t.Fatalf("ApplyHeartbeatInterval: %v", err)
	}
	_ = store.SaveHeartbeat(ctx, hb)
	due := hb.NextRunAt

	s := &Scheduler{Store: store, AgentID: "main", Deps: SchedulerDeps{Now: func() time.Time { return now }}}
	s.RunDue(ctx)
	waitIdle(t, s)
	after, _ := store.GetHeartbeat(ctx, "s-1")
	if after.NextRunAt == nil || *after.NextRunAt != *due {
		t.Fatalf("a host with no starter moved the beat: next run = %v, want the one still due %v", after.NextRunAt, due)
	}
	if after.LastFiredAt != nil {
		t.Fatal("a host with no starter must not record a beat as fired")
	}
}
```



**Verify**：

```bash
gofmt -l pkg/turn
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1 -run 'TestAHostWithoutChannelsLeavesDeliveringJobsAlone|TestAHostWithNoHeartbeatStarterClaimsNoBeat' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1
```

- 第一条无输出；第二条 2 条 `--- PASS` 加一行 `ok`；第三行 `ok`。此时还没有任何进程填这个新字段——`nil` 表示不限制，原有的行为一个字没变。

### Step 2: 引擎

新建，写入：

<!-- BEGIN FILE: pkg/process/detached_turn.go -->
```go
package process

// Detached turns: a turn the runtime starts with no page behind it — a
// continuation after a usage limit, a heartbeat, a fire of a scheduled task
// (plan 508).
//
// The runner was the gateway's until this file, written around the web page's
// own bookkeeping. It moved here so that every process that hosts standing
// work — the web gateway, an editor window, a terminal — starts a scheduled
// turn the same way: the run is created before the turn starts, so a failure
// to start is reported rather than swallowed into a run nobody watches; the
// turn is submitted through the surface's turn service; and every way it can
// end is reported to the surface.
//
// What differs from one surface to the next — where events go, how an approval
// is presented, what is written when a turn is cut short — is the host's. A
// surface supplies only the functions it has; one left out is not called.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// DetachedTurn is a turn the runtime starts with no page behind it: a
// continuation after a usage limit, a heartbeat, a fire of a scheduled task.
// Every page observing the session watches it through the event log; nothing
// owns it but the run.
type DetachedTurn struct {
	SessionID string
	Prompt    string
	// Trigger names the turn to hooks and telemetry.
	Trigger string
	// Origin is where the turn comes from. Its surface decides whether a
	// usage limit hit by this turn is continued by itself later.
	Origin turn.Origin
	// Unattended marks a turn nobody is watching: a usage limit ends it for
	// good — the next trigger comes on schedule or by a person, never by a
	// continuation timer. A heartbeat sets it; a continued web turn does
	// not, because the continuation itself must be able to continue again.
	Unattended bool
	// PromptOrigin marks the prompt row as written on the person's behalf
	// (state.MessageOrigin*); empty when the prompt is the runtime's own text.
	PromptOrigin string
	// Announce publishes, under the new run and before turn_started, what
	// began it. Nil when the engine has announced it already.
	Announce func(ctx context.Context, runID string)
	// OnParked is told when the turn stops on an approval, after the run is
	// parked for any page to resume. Nil when nobody needs telling: a fire
	// uses it to warn its job's delivery target that the answer is waiting.
	OnParked func(ctx context.Context, gate *tool.RequiresActionError)
	// BatchInput is the original task text a batch execution's turn carries,
	// before any surface prepared it. Nil for every ordinary turn.
	BatchInput *turn.BatchTurnInput
}

// DetachedTurnEnd is a detached turn that ran to its end: what the surface's
// own bookkeeping needs to file the answer.
type DetachedTurnEnd struct {
	SessionID       string
	ChannelID       string
	RunID           string
	AssistantText   string
	RunStartedAt    time.Time
	RunFinishedAt   time.Time
	WorkedMs        int64
	AssistantResult *agent.Result
}

// DetachedTurnHost is what a surface supplies to run a detached turn. Core is
// the surface's turn service; every function is a piece of the surface's own
// bookkeeping, and one left out is not called.
type DetachedTurnHost struct {
	// Core submits the turn. It is the one piece a host cannot do without.
	Core *turn.Service
	// RunRT is the run store; without one the turn runs under an id minted
	// here and no run row is written.
	RunRT *state.RunStore
	// Sessions is where the prompt row of the turn is written.
	Sessions *state.SessionStore
	// SurfaceChannel names the surface in the bookkeeping a turn's end
	// hands back; empty reads as the web's.
	SurfaceChannel string

	// AdmitBatch runs a batch execution's turn through the batch admission
	// before its run exists, and reports whether this was a batch turn.
	AdmitBatch func(ctx context.Context, sessionID string, t *DetachedTurn) (bool, error)
	// RunStarted records when the run started.
	RunStarted func(runID string, at time.Time)
	// Track registers the run with the surface's run control, with the way
	// to stop it.
	Track func(runID, sessionID string, cancel context.CancelFunc)
	// Queue is the run's queued input, watched from here on; nil for none.
	Queue func(runID, sessionID string) *run.TurnInputRuntime
	// Publish records one lifecycle transition of the turn on the
	// conversation's event log.
	Publish func(ctx context.Context, sessionID, runID, eventType string, payload any) error
	// PublishEvent publishes one event of the run as it stands.
	PublishEvent func(ctx context.Context, evt event.RunEvent) error
	// WithAnswerStream streams the answer as it is written, and collects it
	// so a cancelled turn keeps what was already shown.
	WithAnswerStream func(ctx context.Context, runID, sessionID string, streamed *bool, partial *turn.StreamPartial) context.Context
	// ForProject seeds the run's context with the conversation's project.
	ForProject func(agCtx context.Context, sessionID string) context.Context
	// WithApprovalHooks installs the surface's approval seams on the run's
	// context.
	WithApprovalHooks func(ctx context.Context, sessionID, runID string) context.Context
	// Park leaves the run waiting on an approval for a page to resume.
	Park func(ctx context.Context, sessionID, runID string, gate *tool.RequiresActionError)
	// PersistCancelled writes what a cancelled or failed turn completed, so
	// it is not lost from the transcript.
	PersistCancelled func(sessionID, runID string, end turn.RunEnd, capture *run.PartialSessionCapture, partial *turn.StreamPartial)
	// FinishRun closes the run with how it ended.
	FinishRun func(ctx context.Context, sessionID, runID string, status state.RunStatus)
	// FinishSuccessful files a turn that ran to its end.
	FinishSuccessful func(ctx context.Context, end DetachedTurnEnd)
}

// StartDetachedTurn starts t's turn as a detached run. It is detached for the
// same reason an approval resume is: the page — if there ever was one — that
// began what this turn continues may have been closed hours ago, and whichever
// pages are open now observe the session through the event bus rather than own
// the run.
//
// The run is created before returning so a failure to start is reported to the
// caller rather than swallowed into a run nobody watches; the turn itself
// runs on after it. Whether the session may start one is CreateRun's one
// atomic answer — every process and every entry point is held to it — so a
// turn that cannot start leaves no run and no row behind.
func StartDetachedTurn(ctx context.Context, host DetachedTurnHost, t DetachedTurn) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if host.Core == nil {
		return "", fmt.Errorf("detached turn: no turn runtime")
	}
	sid := strings.TrimSpace(t.SessionID)
	// A batch execution's turn is admitted before its run exists, so a refused
	// turn leaves no run and no row behind. The preview reads only: the
	// transition that starts the execution happens in Submit, under the
	// session lock.
	if host.AdmitBatch != nil {
		batch, err := host.AdmitBatch(ctx, sid, &t)
		if err != nil {
			return "", err
		}
		if batch {
			// Nobody is watching a scheduled or detached batch turn either.
			t.Unattended = true
		}
	}
	startedAt := time.Now()
	runID := "ws-" + fmt.Sprint(startedAt.UnixNano())
	if host.RunRT != nil {
		rr, err := host.RunRT.CreateRun(ctx, sid, t.Prompt)
		if err != nil {
			return "", err
		}
		runID = rr.ID
	}
	runCtx := context.Background()
	if host.RunStarted != nil {
		host.RunStarted(runID, startedAt)
	}
	if host.Track != nil {
		// Tracked like any web run, so the page's stop control and the steer
		// and queue inputs reach it by its run id. A host that tracks nothing
		// holds no way to stop the turn: it ends with the process.
		var cancelCause context.CancelCauseFunc
		runCtx, cancelCause = context.WithCancelCause(runCtx)
		host.Track(runID, sid, func() { cancelCause(context.Canceled) })
	}
	var inputRT *run.TurnInputRuntime
	if host.Queue != nil {
		inputRT = host.Queue(runID, sid)
	}
	go runDetachedTurn(host, runCtx, t, runID, startedAt, inputRT)
	return runID, nil
}

// runDetachedTurn runs the turn and reports every way it can end on the
// session's event log, the way the detached approval resume does.
func runDetachedTurn(host DetachedTurnHost, runCtx context.Context, t DetachedTurn, runID string, startedAt time.Time, inputRT *run.TurnInputRuntime) {
	sid := t.SessionID
	ctx := context.Background()
	if t.Announce != nil {
		t.Announce(ctx, runID)
	}
	publish := func(eventType string, payload any) {
		if host.Publish != nil {
			_ = host.Publish(ctx, sid, runID, eventType, payload)
		}
	}
	publish(event.RunEventTurnStarted, event.TurnStartedPayload{})
	if host.Sessions != nil {
		turn.PersistUserTurn(ctx, host.Sessions, turn.UserTurn{SessionID: sid, RunID: runID, ModelInput: t.Prompt, RawInput: t.Prompt, Origin: t.PromptOrigin})
	}
	agCtx := llm.WithAgentSessionID(runCtx, sid)
	agCtx = tool.WithConversationSessionID(agCtx, sid)
	agCtx = tool.WithRunID(agCtx, runID)
	capture := run.NewPartialSessionCapture()
	agCtx = run.WithPartialSessionCapture(agCtx, capture)
	var streamed bool
	partial := &turn.StreamPartial{}
	if host.WithAnswerStream != nil {
		agCtx = host.WithAnswerStream(agCtx, runID, sid, &streamed, partial)
	}
	if inputRT != nil {
		agCtx = run.WithTurnInputRuntime(agCtx, inputRT)
	}
	if host.ForProject != nil {
		agCtx = host.ForProject(agCtx, sid)
	}
	if host.WithApprovalHooks != nil {
		agCtx = host.WithApprovalHooks(agCtx, sid, runID)
	}

	outcome, err := host.Core.Submit(agCtx, turn.TurnRequest{
		SessionID:                sid,
		Origin:                   t.Origin,
		Trigger:                  t.Trigger,
		UserText:                 t.Prompt,
		RawInput:                 t.Prompt,
		ExistingRunID:            runID,
		Unattended:               t.Unattended,
		BatchInput:               t.BatchInput,
		AgentContextIsRunContext: true,
	}, nil)
	if outcome.Status == turn.TurnWaitingApproval && outcome.Resume != nil {
		err = &tool.RequiresActionError{
			RunID:           outcome.RunID,
			ActionID:        outcome.Resume.ActionID,
			ToolName:        outcome.Resume.ToolName,
			SessionSnapshot: outcome.Resume.SessionSnapshot,
		}
	}
	finishedAt := time.Now()
	elapsed := finishedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}

	var gate *tool.RequiresActionError
	switch {
	case errors.As(err, &gate):
		if host.Park != nil {
			host.Park(ctx, sid, runID, gate)
		}
		if t.OnParked != nil {
			t.OnParked(ctx, gate)
		}
		return
	case errors.Is(err, context.Canceled):
		if host.PersistCancelled != nil {
			host.PersistCancelled(sid, runID, turn.RunEnd{StartedAt: startedAt, FinishedAt: finishedAt, Worked: elapsed}, capture, partial)
		}
		if host.RunRT != nil {
			_ = host.RunRT.CancelRunningDescendants(ctx, runID)
		}
		if host.FinishRun != nil {
			host.FinishRun(ctx, sid, runID, state.RunStatusCancelled)
		}
		publish(event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"})
		return
	case err != nil:
		// What the turn did before it failed stays in the transcript, so a
		// further continuation — the engine arms one if this was the limit
		// again — picks up after it rather than before it.
		if host.PersistCancelled != nil {
			host.PersistCancelled(sid, runID, turn.RunEnd{StartedAt: startedAt, FinishedAt: finishedAt, Worked: elapsed}, capture, partial)
		}
		slog.Error("detached turn failed", "trigger", t.Trigger, "run_id", runID, "session_id", sid, "err", err)
		errText := llm.ExplainError(err)
		if host.RunRT != nil {
			_ = host.RunRT.FailRunningDescendants(ctx, runID)
		}
		if host.FinishRun != nil {
			host.FinishRun(ctx, sid, runID, state.RunStatusFailed)
		}
		publish(event.RunEventTurnError, event.TurnErrorPayload{Error: errText, Message: errText, Detail: TurnErrorDetail(err)})
		return
	}

	answer := ""
	if outcome.Result != nil {
		answer = outcome.Result.TextContent()
	}
	if strings.TrimSpace(answer) != "" && !streamed {
		// Not streamed — sent whole by the provider — so it reaches the page
		// once, as its stream would have.
		if host.PublishEvent != nil {
			_ = host.PublishEvent(ctx, event.NewRunEvent("", runID, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: answer}, time.Now()))
		}
	}
	channel := strings.TrimSpace(host.SurfaceChannel)
	if channel == "" {
		channel = "webchat"
	}
	if host.FinishSuccessful != nil {
		host.FinishSuccessful(ctx, DetachedTurnEnd{
			SessionID: sid, ChannelID: channel, RunID: runID, AssistantText: answer,
			RunStartedAt: startedAt, RunFinishedAt: finishedAt, WorkedMs: elapsed.Milliseconds(),
			AssistantResult: outcome.Result,
		})
	}
	if host.FinishRun != nil {
		host.FinishRun(ctx, sid, runID, state.RunStatusDone)
	}
	// No answer on the completion record: the run's words are in the transcript,
	// written as each block ends, and this durable event only says the run ended.
	publish(event.RunEventTurnCompleted, event.TurnCompletedPayload{
		ElapsedMS: elapsed.Milliseconds(),
	})
}

// TurnErrorDetail classifies a failed turn for the surfaces that write their
// own wording. It returns nil when the provider layer cannot classify the
// failure, which is exactly when the runtime's English sentence is all there is
// to show.
func TurnErrorDetail(err error) *event.TurnErrorDetail {
	explanation, ok := llm.Explain(err)
	if !ok {
		return nil
	}
	detail := &event.TurnErrorDetail{
		Code:            string(explanation.Code),
		Status:          explanation.Status,
		Plan:            explanation.Plan,
		ProviderMessage: explanation.ProviderMessage,
	}
	if !explanation.ResetAt.IsZero() {
		detail.ResetAt = explanation.ResetAt.UTC().Format(time.RFC3339)
	}
	if explanation.RetryAfter > 0 {
		detail.RetryAfterSeconds = int(explanation.RetryAfter.Round(time.Second) / time.Second)
	}
	return detail
}
```
<!-- END FILE: pkg/process/detached_turn.go -->


新建，写入：

<!-- BEGIN FILE: pkg/process/detached_turn_test.go -->
```go
package process

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/agent"
	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// Detached turns are recorded in the order the engine asks a surface for its
// bookkeeping, so the runner's report of a turn is one list a test can read.
type detachedHostFake struct {
	host     DetachedTurnHost
	executor *detachedExecutorFake
	mu       sync.Mutex
	calls    []string
	parked   *tool.RequiresActionError
	ended    *DetachedTurnEnd
	cancel   context.CancelFunc
}

// detachedExecutorFake is the turn service's run executor: it remembers the
// turn and the context the engine handed it, and answers what the test chose.
type detachedExecutorFake struct {
	seen turn.TurnRequest
	ctx  context.Context
	run  func() (*agent.Result, error)
}

func (f *detachedExecutorFake) Run(ctx context.Context, req turn.TurnRequest, started func(string)) (*agent.Result, error) {
	f.seen, f.ctx = req, ctx
	started(req.ExistingRunID)
	return f.run()
}

// The two seams a host wraps a run's context with, so a test can tell which
// ones the engine went through.
type detachedProjectMark struct{}
type detachedApprovalMark struct{}

func (f *detachedHostFake) note(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *detachedHostFake) snapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// settled waits until the turn reported last to the host, and answers every
// call in order.
func (f *detachedHostFake) settled(t *testing.T, last string) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		calls := f.snapshot()
		if len(calls) > 0 && calls[len(calls)-1] == last {
			return calls
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the turn never reported %q: %v", last, f.snapshot())
	return nil
}

// newDetachedHostFake is a surface with every piece of bookkeeping a detached
// turn can ask for, over a turn service whose executor answers as chosen.
func newDetachedHostFake(answer func() (*agent.Result, error)) *detachedHostFake {
	f := &detachedHostFake{}
	f.executor = &detachedExecutorFake{run: answer}
	f.host = DetachedTurnHost{
		Core: turn.New(turn.WithRunExecutor(f.executor)),
		AdmitBatch: func(context.Context, string, *DetachedTurn) (bool, error) {
			f.note("admit")
			return false, nil
		},
		RunStarted: func(string, time.Time) { f.note("run_started") },
		Track: func(_, _ string, cancel context.CancelFunc) {
			f.note("track")
			f.cancel = cancel
		},
		Queue: func(_, _ string) *run.TurnInputRuntime {
			f.note("queue")
			return nil
		},
		Publish: func(_ context.Context, _, _, eventType string, _ any) error {
			f.note("publish " + eventType)
			return nil
		},
		PublishEvent: func(_ context.Context, evt event.RunEvent) error {
			f.note("event " + evt.Type)
			return nil
		},
		WithAnswerStream: func(ctx context.Context, _, _ string, _ *bool, _ *turn.StreamPartial) context.Context {
			f.note("stream")
			return ctx
		},
		ForProject: func(ctx context.Context, _ string) context.Context {
			f.note("project")
			return context.WithValue(ctx, detachedProjectMark{}, true)
		},
		WithApprovalHooks: func(ctx context.Context, _, _ string) context.Context {
			f.note("approval_hooks")
			return context.WithValue(ctx, detachedApprovalMark{}, true)
		},
		Park: func(_ context.Context, _, _ string, gate *tool.RequiresActionError) {
			f.note("park")
			f.parked = gate
		},
		PersistCancelled: func(_, _ string, _ turn.RunEnd, _ *run.PartialSessionCapture, _ *turn.StreamPartial) {
			f.note("persist_cancelled")
		},
		FinishRun: func(_ context.Context, _, _ string, status state.RunStatus) {
			f.note("finish " + string(status))
		},
		FinishSuccessful: func(_ context.Context, end DetachedTurnEnd) {
			f.note("finish_successful")
			f.ended = &end
		},
	}
	return f
}

// The run's context, the project seam and the approval seam are what every
// detached turn goes through before it is submitted.
var detachedTurnOpening = []string{
	"admit", "run_started", "track", "queue", "publish " + event.RunEventTurnStarted,
	"stream", "project", "approval_hooks",
}

// The answer the fake turn service gives.
func threeCallers() (*agent.Result, error) {
	return &agent.Result{Parts: []llm.ContentPart{llm.Text("three callers")}}, nil
}

// A detached turn that runs to its end is reported to the surface in order:
// the run is registered, the turn starts, the answer is filed, and the run
// closes as done.
func TestADetachedTurnReportsItsEndToTheHost(t *testing.T) {
	f := newDetachedHostFake(threeCallers)
	parked := 0
	asked := DetachedTurn{
		SessionID: "cron-1", Prompt: "check the queue", Trigger: "cron",
		Origin:       turn.Origin{Surface: turn.SurfaceChannel, ChannelID: "cron"},
		PromptOrigin: state.MessageOriginCron,
		OnParked:     func(context.Context, *tool.RequiresActionError) { f.note("on_parked"); parked++ },
	}
	runID, err := StartDetachedTurn(context.Background(), f.host, asked)
	require.NoError(t, err)

	calls := f.settled(t, "publish "+event.RunEventTurnCompleted)
	want := append(append([]string(nil), detachedTurnOpening...),
		"event "+event.RunEventAssistantDelta, "finish_successful", "finish "+string(state.RunStatusDone), "publish "+event.RunEventTurnCompleted)
	require.Equal(t, want, calls)

	// What the turn service was asked to run: the turn itself, under the run
	// the engine created.
	require.True(t, strings.HasPrefix(runID, "ws-"), runID)
	seen := f.executor.seen
	require.Equal(t, "cron-1", seen.SessionID)
	require.Equal(t, "check the queue", seen.UserText)
	require.Equal(t, "check the queue", seen.RawInput)
	require.Equal(t, "cron", seen.Trigger)
	require.Equal(t, turn.Origin{Surface: turn.SurfaceChannel, ChannelID: "cron"}, seen.Origin)
	require.Equal(t, runID, seen.ExistingRunID)
	require.False(t, seen.Unattended)
	require.True(t, seen.AgentContextIsRunContext)

	// The run's context names the run and the conversation, carries the
	// capture, and went through both of the host's seams.
	ctx := f.executor.ctx
	require.Equal(t, runID, tool.RunIDFromContext(ctx))
	require.Equal(t, "cron-1", tool.ConversationSessionIDFromContext(ctx))
	require.NotNil(t, run.PartialSessionCaptureFromContext(ctx))
	require.Equal(t, true, ctx.Value(detachedProjectMark{}))
	require.Equal(t, true, ctx.Value(detachedApprovalMark{}))

	require.NotNil(t, f.ended)
	require.Equal(t, "cron-1", f.ended.SessionID)
	require.Equal(t, runID, f.ended.RunID)
	require.Equal(t, "three callers", f.ended.AssistantText)
	require.Equal(t, "three callers", f.ended.AssistantResult.TextContent())
	require.Equal(t, "webchat", f.ended.ChannelID, "a host that names no surface reads as the web's")
	require.NotNil(t, f.cancel, "the host was handed the way to stop the run")
	require.Equal(t, 0, parked)
}

// A turn that stops on an approval is parked for a page to resume — the host
// is asked first, the turn's own listener after — and nothing is filed: the
// run has not ended.
func TestADetachedTurnStopsOnAnApprovalAndIsParked(t *testing.T) {
	f := newDetachedHostFake(func() (*agent.Result, error) {
		return nil, &turn.WaitingError{
			Request: &turn.ToolApprovalRequest{ActionID: "act-1", ToolName: "Bash"},
			Resume:  &turn.ApprovalResumeState{ActionID: "act-1", ToolName: "Bash"},
			Cause:   errors.New("gate"),
		}
	})
	var gate *tool.RequiresActionError
	_, err := StartDetachedTurn(context.Background(), f.host, DetachedTurn{
		SessionID: "cron-1", Prompt: "run make test",
		OnParked: func(_ context.Context, stopped *tool.RequiresActionError) { f.note("on_parked"); gate = stopped },
	})
	require.NoError(t, err)

	want := append(append([]string(nil), detachedTurnOpening...), "park", "on_parked")
	require.Equal(t, want, f.settled(t, "on_parked"))
	require.NotNil(t, f.parked)
	require.Equal(t, "act-1", f.parked.ActionID)
	require.Equal(t, "Bash", f.parked.ToolName)
	require.Equal(t, "act-1", gate.ActionID, "the turn's own listener hears of the gate")
	require.Nil(t, f.ended, "a parked turn has not ended")
}

// A failed turn and a cancelled one each keep what they completed and close
// their run with how they ended, each on its own event.
func TestADetachedTurnReportsAFailureAndACancellation(t *testing.T) {
	failed := newDetachedHostFake(func() (*agent.Result, error) { return nil, errors.New("provider refused") })
	_, err := StartDetachedTurn(context.Background(), failed.host, DetachedTurn{SessionID: "cron-1", Prompt: "x"})
	require.NoError(t, err)
	want := append(append([]string(nil), detachedTurnOpening...),
		"persist_cancelled", "finish "+string(state.RunStatusFailed), "publish "+event.RunEventTurnError)
	require.Equal(t, want, failed.settled(t, "publish "+event.RunEventTurnError))

	cancelled := newDetachedHostFake(func() (*agent.Result, error) { return nil, context.Canceled })
	_, err = StartDetachedTurn(context.Background(), cancelled.host, DetachedTurn{SessionID: "cron-1", Prompt: "x", Unattended: true})
	require.NoError(t, err)
	want = append(append([]string(nil), detachedTurnOpening...),
		"persist_cancelled", "finish "+string(state.RunStatusCancelled), "publish "+event.RunEventTurnCancelled)
	require.Equal(t, want, cancelled.settled(t, "publish "+event.RunEventTurnCancelled))
	require.True(t, cancelled.executor.seen.Unattended)
}

// A batch turn is unattended; a refused one leaves nothing behind; a host
// with no turn runtime starts nothing; and a host with only a turn service —
// nothing to tell — still runs its turn.
func TestADetachedTurnRefusedBeforeItsRunLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()

	batch := newDetachedHostFake(threeCallers)
	batch.host.AdmitBatch = func(context.Context, string, *DetachedTurn) (bool, error) { return true, nil }
	_, err := StartDetachedTurn(ctx, batch.host, DetachedTurn{SessionID: "exec-1", Prompt: "count the rows"})
	require.NoError(t, err)
	batch.settled(t, "publish "+event.RunEventTurnCompleted)
	require.True(t, batch.executor.seen.Unattended, "nobody watches a batch turn")

	refused := newDetachedHostFake(threeCallers)
	refused.host.AdmitBatch = func(context.Context, string, *DetachedTurn) (bool, error) {
		return false, errors.New("the execution already runs")
	}
	_, err = StartDetachedTurn(ctx, refused.host, DetachedTurn{SessionID: "exec-2", Prompt: "count the rows"})
	require.EqualError(t, err, "the execution already runs")
	require.Empty(t, refused.snapshot(), "a refused turn asks the host for nothing")

	_, err = StartDetachedTurn(ctx, DetachedTurnHost{}, DetachedTurn{SessionID: "cron-1"})
	require.EqualError(t, err, "detached turn: no turn runtime")

	ran := make(chan struct{}, 1)
	bare := DetachedTurnHost{Core: turn.New(turn.WithRunExecutor(&detachedExecutorFake{run: func() (*agent.Result, error) {
		ran <- struct{}{}
		return threeCallers()
	}}))}
	_, err = StartDetachedTurn(ctx, bare, DetachedTurn{SessionID: "cron-1", Prompt: "x"})
	require.NoError(t, err)
	select {
	case <-ran:
	case <-time.After(5 * time.Second):
		t.Fatal("a host with nothing to tell still runs its turn")
	}
}

// The surface's channel is what a finished turn hands back.
func TestADetachedTurnHandsBackTheHostsChannel(t *testing.T) {
	f := newDetachedHostFake(threeCallers)
	f.host.SurfaceChannel = "tui"
	_, err := StartDetachedTurn(context.Background(), f.host, DetachedTurn{SessionID: "cron-1", Prompt: "x"})
	require.NoError(t, err)
	f.settled(t, "publish "+event.RunEventTurnCompleted)
	require.Equal(t, "tui", f.ended.ChannelID)
}

// A failure the provider layer cannot classify carries no detail: the
// runtime's English sentence is all there is to show.
func TestTurnErrorDetailClassifiesOnlyWhatTheProviderLayerKnows(t *testing.T) {
	require.Nil(t, TurnErrorDetail(errors.New("user prompt hook failed")))
	require.Nil(t, TurnErrorDetail(nil))
}
```
<!-- END FILE: pkg/process/detached_turn_test.go -->


新建，写入：

<!-- BEGIN FILE: pkg/process/cron_fire.go -->
```go
package process

// Opening a scheduled fire, and who may run one (plan 508).
//
// A fire is a conversation of its own, born in the job's project. Opening that
// conversation was the gateway's until this file. It moved here, beside the
// scheduler it serves, so that every process that hosts standing work opens a
// fire the same way — and so that a process with no channels leaves to a
// process that has them the one job it cannot finish: one that posts its
// answer to a channel.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// OpenFire opens one fire of a scheduled task as a conversation of its own:
// the session is born a cron session — in the job's project — and bound to
// that project, so the conversation runs with the project's tools and
// instructions from its first turn. A fire of a batch project is a task of its
// own: one more thing to run, not another execution of an old one.
//
// A fire always runs in its job's project, and a project's directory must
// still exist: a fire whose root is gone is refused with that reason rather
// than running somewhere it does not belong. It answers for the agent the
// service is bound to; a service bound to nobody opens nothing.
func (c *CronService) OpenFire(ctx context.Context, fire turn.CronFire) error {
	if c == nil || c.env == nil || c.env.SQL == nil {
		return fmt.Errorf("cron: no runtime is bound")
	}
	c.mu.Lock()
	agentID := c.agentID
	c.mu.Unlock()
	if strings.TrimSpace(agentID) == "" {
		return fmt.Errorf("cron: no runtime is bound")
	}
	store := state.NewProjectStore(c.env.SQL, agentID)
	pid := strings.TrimSpace(fire.Job.ProjectID)
	if pid == "" {
		return fmt.Errorf("cron: job has no project")
	}
	p, err := store.Get(ctx, pid)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(p.Root); statErr != nil || !info.IsDir() {
		return fmt.Errorf("project directory no longer exists: %s", p.Root)
	}
	birth := state.SessionBirth{
		Source:    state.SessionSourceCron,
		Cwd:       p.Root,
		GitBranch: memory.GitBranch(p.Root),
		ProjectID: p.ID,
	}
	if err := c.env.deps().SessionStore.EnsureAt(ctx, fire.SessionID, fire.Title, birth); err != nil {
		return err
	}
	// The project store's binding lists the conversation under the project,
	// and the runner pool's decides which pooled runner serves it, so the
	// fire's conversation runs with the project's tools from its first turn.
	// Pre-building the runner here means the first message in the session
	// does not pay for it. A failure is not fatal: the first turn resolves
	// lazily instead.
	if err := store.BindSession(ctx, fire.SessionID, p.ID); err != nil {
		return err
	}
	c.env.EnsureRunnerPool()
	if pool := c.env.RunnerPool(); pool != nil {
		_ = pool.BindSession(ctx, fire.SessionID, p.ID)
	}
	if p.ProjectType == state.ProjectTypeBatch {
		// Its input is fixed by the first turn Submit runs, atomically, so
		// nothing is recorded here.
		task, taskErr := store.CreateTask(ctx, state.Task{
			ProjectID: p.ID,
			Title:     fire.Title,
			Origin:    state.TaskOriginCron,
			OriginRef: fire.Job.ID,
		})
		if taskErr != nil {
			return taskErr
		}
		exec, execErr := store.AddTaskExecution(ctx, task.ID, fire.SessionID, p.Root)
		if execErr != nil {
			return execErr
		}
		for _, dir := range []string{"inputs", "outputs", ".work"} {
			if mkErr := os.MkdirAll(filepath.Join(exec.Workspace, dir), 0o755); mkErr != nil {
				return mkErr
			}
		}
	}
	return nil
}

// canDeliver reports whether this process can post a scheduled task's answer
// to a channel. Only a process that hosts channels answers true: one that
// hosts none — an editor window, a terminal — neither claims a job that
// delivers nor closes its fire, so the answer is delivered by a process that
// can rather than recorded as undeliverable by one that cannot. The channel's
// own id is not judged: a bot that failed to start is the channel host's
// news to report, as it always was.
func (c *CronService) canDeliver(string) bool {
	return c != nil && c.env != nil && c.env.Channels != nil
}
```
<!-- END FILE: pkg/process/cron_fire.go -->


新建，写入：

<!-- BEGIN FILE: pkg/process/cron_fire_test.go -->
```go
package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/channel"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// fireFixture is a bound standing-work service over a store in a temporary
// home, with one project of main's whose directory exists.
type fireFixture struct {
	env     *Environment
	store   *state.ProjectStore
	project state.Project
}

func newFireFixture(t *testing.T) *fireFixture {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	db, err := state.OpenStateForTest(ctx, filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	env := &Environment{Root: home, SQL: db, Deps: &run.Deps{Home: home, AgentName: "main", SessionStore: state.NewSessionStore(db, "main")}}
	c := env.Cron()
	c.Bind(ctx, "main", ScheduledTurns{})
	t.Cleanup(c.Stop)
	f := &fireFixture{env: env, store: state.NewProjectStore(db, "main")}
	root := filepath.Join(home, "project")
	require.NoError(t, os.MkdirAll(root, 0o755))
	f.project, err = f.store.Create(ctx, state.CreateProjectInput{Name: "p", Root: root})
	require.NoError(t, err)
	return f
}

// fire is one fire of a job in the fixture's project.
func (f *fireFixture) fire(sessionID string) turn.CronFire {
	return turn.CronFire{SessionID: sessionID, Title: "lint 2026-12-13 09:00",
		Job: state.CronJob{ID: "cron-a", Ag: "main", ProjectID: f.project.ID, Prompt: "run make test"}}
}

// session is the conversation row a fire was born as.
func (f *fireFixture) session(t *testing.T, sessionID string) (title, source, cwd string, projectID string) {
	t.Helper()
	row := f.env.SQL.QueryRow("SELECT title, source, cwd, project_id FROM fb_sessions WHERE id = ?", sessionID)
	require.NoError(t, row.Scan(&title, &source, &cwd, &projectID))
	return title, source, cwd, projectID
}

// A fire opens as a conversation of its own in the job's project: born a cron
// session with the project's directory, titled for the job and the moment,
// and listed under the project.
func TestOpenFireBornsTheConversationInTheJobsProject(t *testing.T) {
	ctx := context.Background()
	f := newFireFixture(t)

	require.NoError(t, f.env.Cron().OpenFire(ctx, f.fire("cron-a-1")))

	title, source, cwd, projectID := f.session(t, "cron-a-1")
	require.Equal(t, "lint 2026-12-13 09:00", title)
	require.Equal(t, state.SessionSourceCron, source)
	require.Equal(t, f.project.Root, cwd)
	require.Equal(t, f.project.ID, projectID)
	bound, found, err := f.store.ProjectForSession(ctx, "cron-a-1")
	require.NoError(t, err)
	require.True(t, found, "the fire's conversation is listed under its project")
	require.Equal(t, f.project.ID, bound.ID)
}

// Everything a fire may get wrong is refused with its reason, and nothing is
// opened: a job with no project, one of another agent's, a project whose
// directory is gone, and a service bound to nobody.
func TestOpenFireRefusesWhatItCannotRunIn(t *testing.T) {
	ctx := context.Background()
	f := newFireFixture(t)
	c := f.env.Cron()

	noProject := f.fire("cron-none")
	noProject.Job.ProjectID = ""
	require.EqualError(t, c.OpenFire(ctx, noProject), "cron: job has no project")

	foreign := f.fire("cron-foreign")
	foreign.Job.ProjectID = "prj-other-agent"
	require.ErrorIs(t, c.OpenFire(ctx, foreign), state.ErrProjectNotFound)

	gone := f.fire("cron-gone")
	require.NoError(t, os.RemoveAll(f.project.Root))
	require.EqualError(t, c.OpenFire(ctx, gone), "project directory no longer exists: "+f.project.Root)

	require.EqualError(t, (*CronService)(nil).OpenFire(ctx, f.fire("cron-nobody")), "cron: no runtime is bound")
	unbound := (&Environment{SQL: f.env.SQL}).Cron()
	require.EqualError(t, unbound.OpenFire(ctx, f.fire("cron-unbound")), "cron: no runtime is bound")

	for _, sessionID := range []string{"cron-none", "cron-foreign", "cron-gone", "cron-nobody", "cron-unbound"} {
		var count int
		require.NoError(t, f.env.SQL.QueryRow("SELECT COUNT(*) FROM fb_sessions WHERE id = ?", sessionID).Scan(&count))
		require.Equal(t, 0, count, "a refused fire opens no conversation: %s", sessionID)
	}
}

// Only a process that hosts channels can post a job's answer to one.
func TestOnlyAProcessWithChannelsCanDeliver(t *testing.T) {
	require.False(t, (&CronService{env: &Environment{}}).canDeliver("telegram"))
	require.False(t, (*CronService)(nil).canDeliver("telegram"))
	require.True(t, (&CronService{env: &Environment{Channels: channel.NewRegistry()}}).canDeliver("telegram"))
}

// Closing the environment stops the scheduler: the jobs stay on disk, and
// nothing fires until a process binds them again.
func TestClosingTheEnvironmentStopsTheScheduler(t *testing.T) {
	f := newFireFixture(t)
	c := f.env.Cron()
	require.Equal(t, "main", c.AgentID())

	f.env.Close()

	require.Equal(t, "", c.AgentID(), "a closed process hosts no scheduler")
}
```
<!-- END FILE: pkg/process/cron_fire_test.go -->


`pkg/process/cron_service.go` 里，绑定调度器时把这个回答交给它：

`pkg/process/cron_service.go`：

**Find**（恰好出现一次）：

```go
			StartHeartbeat: turns.StartHeartbeat,
			Maintain:       c.Maintain,
		},
```

**Replace with**：

```go
			StartHeartbeat: turns.StartHeartbeat,
			Maintain:       c.Maintain,
			CanDeliver:     c.canDeliver,
		},
```



同一个文件里，那句“只有网关承载调度器”的注释说的是今天，改成本计划之后成立的规则：

**Find**（恰好出现一次）：

```go
// ScheduledTurns is how the surface hosting the scheduler runs scheduled
// work as turns of a conversation. Only the gateway hosts one.
```

**Replace with**：

```go
// ScheduledTurns is how the surface hosting the scheduler runs scheduled
// work as turns of a conversation. A host with no way to start a heartbeat
// leaves every beat to one that has: it never claims one.
```



`pkg/process/open.go` 里，关闭环境先停调度器：

`pkg/process/open.go`：

**Find**（恰好出现一次）：

```go
	if env.approvalSweepStop != nil {
		env.approvalSweepStop()
	}
```

**Replace with**：

```go
	if env.approvalSweepStop != nil {
		env.approvalSweepStop()
	}
	// The scheduler goes first: a fire it starts reads everything closed
	// below, and the jobs stay on disk for whichever process binds it next.
	env.Cron().Stop()
```



**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestADetachedTurn|TestTurnErrorDetail|TestOpenFire|TestOnlyAProcessWithChannels|TestClosingTheEnvironment' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条 exit 0；第三条 10 条 `--- PASS` 加一行 `ok`。这些测试用假的轮次执行器，不向任何模型发请求，也不启动任何运行器；`TestClosingTheEnvironmentStopsTheScheduler` 关的是一个临时 home 里的库。

### Step 3: 网关调引擎

`pkg/gateway/run_control.go`，五个替换，按这里的次序做：

`pkg/gateway/run_control.go`：

**Find**（恰好出现一次）：

```go
// detachedTurn is a turn the runtime starts with no page behind it: a
// continuation after a usage limit, a heartbeat. Every page observing the
// session watches it through the event log; nothing owns it but the run.
type detachedTurn struct {
	SessionID string
	Prompt    string
	// Trigger names the turn to hooks and telemetry.
	Trigger string
	// Origin is where the turn comes from. Its surface decides whether a
	// usage limit hit by this turn is continued by itself later.
	Origin turn.Origin
	// Unattended marks a turn nobody is watching: a usage limit ends it for
	// good — the next trigger comes on schedule or by a person, never by a
	// continuation timer. A heartbeat sets it; a continued web turn does
	// not, because the continuation itself must be able to continue again.
	Unattended bool
	// PromptOrigin marks the prompt row as written on the person's behalf
	// (state.MessageOrigin*); empty when the prompt is the runtime's own text.
	PromptOrigin string
	// Announce publishes, under the new run and before turn_started, what
	// began it. Nil when the engine has announced it already.
	Announce func(ctx context.Context, runID string)
	// OnParked is told when the turn stops on an approval, after the run is
	// parked for any page to resume. Nil when nobody needs telling: a fire
	// uses it to warn its job's delivery target that the answer is waiting.
	OnParked func(ctx context.Context, gate *tool.RequiresActionError)
	// BatchInput is the original task text a batch execution's turn carries,
	// before any surface prepared it. Nil for every ordinary turn.
	BatchInput *turn.BatchTurnInput
}
```

**Replace with**：

```go
// DetachedTurn is the engine's shape for a turn the runtime starts with no
// page behind it (pkg/process/detached_turn.go); the gateway keeps its own
// name for the turns it starts.
type detachedTurn = process.DetachedTurn
```



**Find**（恰好出现一次）：

```go
// startDetachedTurn starts t's turn as a detached run. It is detached for the
// same reason an approval resume is: the page — if there ever was one — that
// began what this turn continues may have been closed hours ago, and whichever
// pages are open now observe the session through the event bus rather than own
// the run.
//
// The run is created before returning so a failure to start is reported to
// the caller rather than swallowed into a run nobody watches; the turn itself
// runs on after it. Whether the session may start one is CreateRun's one
// atomic answer — every process and every entry point is held to it — so a
// turn that cannot start leaves no run and no row behind.
func (s *Server) startDetachedTurn(t detachedTurn) (string, error) {
	sid := strings.TrimSpace(t.SessionID)
	ctx := context.Background()
	// A batch execution's turn is admitted before its run exists, so a refused
	// turn leaves no run and no row behind. The preview reads only: the
	// transition that starts the execution happens in Submit, under the
	// session lock.
	if batch, err := s.admitDetachedBatchTurn(ctx, sid, &t); err != nil {
		return "", err
	} else if batch {
		// Nobody is watching a scheduled or detached batch turn either.
		t.Unattended = true
	}
	startedAt := time.Now()
	runID := "ws-" + fmt.Sprint(startedAt.UnixNano())
	if s.RunRT != nil {
		rr, err := s.RunRT.CreateRun(ctx, sid, t.Prompt)
		if err != nil {
			return "", err
		}
		runID = rr.ID
	}
	runCtx, cancelCause := context.WithCancelCause(context.Background())
	s.runStartedAt.Store(runID, startedAt)
	// Tracked like any web run, so the page's stop control and the steer and
	// queue inputs reach it by its run id.
	s.runController().Track(runID, sid, func() { cancelCause(context.Canceled) })
	var inputRT *run.TurnInputRuntime
	if q, _, ok := s.runController().Queue(runID); ok {
		s.watchRunQueue(q, runID, sid)
		inputRT = q.Runtime()
	}
	go s.runDetachedTurn(runCtx, t, runID, startedAt, inputRT)
	return runID, nil
}
```

**Replace with**：

```go
// startDetachedTurn starts t's turn as a detached run. The runner is the
// engine's (plan 508); the gateway supplies the web's own bookkeeping around
// it — its run events, its answer stream, its approval presentation — through
// detachedTurnHost.
func (s *Server) startDetachedTurn(t detachedTurn) (string, error) {
	return process.StartDetachedTurn(context.Background(), s.detachedTurnHost(), t)
}

// detachedTurnHost is the gateway's half of a detached turn: what the run
// control and every page watching the conversation need to hear about a turn
// no page started.
func (s *Server) detachedTurnHost() process.DetachedTurnHost {
	return process.DetachedTurnHost{
		Core:       s.Core,
		RunRT:      s.RunRT,
		Sessions:   s.Sessions,
		AdmitBatch: s.admitDetachedBatchTurn,
		RunStarted: func(runID string, at time.Time) { s.runStartedAt.Store(runID, at) },
		Track: func(runID, sessionID string, cancel context.CancelFunc) {
			s.runController().Track(runID, sessionID, cancel)
		},
		Queue:   s.detachedTurnInput,
		Publish: s.publishGatewayRunEvent,
		PublishEvent: func(ctx context.Context, evt event.RunEvent) error {
			return s.RunEvents().Publish(ctx, evt)
		},
		WithAnswerStream:  s.withAnswerStream,
		ForProject:        s.detachedTurnProjectContext,
		WithApprovalHooks: s.withDetachedGatewayApprovalHooks,
		Park:              s.parkDetachedRunOnApproval,
		PersistCancelled:  s.persistCancelledGatewayTurn,
		FinishRun:         s.finishRun,
		FinishSuccessful:  s.finishDetachedTurn,
	}
}

// detachedTurnInput is the run's queued input: the queue is watched from
// here on, and its runtime is what the turn's steers are delivered through.
func (s *Server) detachedTurnInput(runID, sessionID string) *run.TurnInputRuntime {
	q, _, ok := s.runController().Queue(runID)
	if !ok {
		return nil
	}
	s.watchRunQueue(q, runID, sessionID)
	return q.Runtime()
}

// detachedTurnProjectContext seeds the run's context with the conversation's
// project: its key and root decide where its plans and memories live.
func (s *Server) detachedTurnProjectContext(agCtx context.Context, sessionID string) context.Context {
	return process.AgentContextForProject(agCtx, s.stateRoot(), sessionID, s.sessionProjectKey(agCtx, sessionID), s.sessionProjectRoot(agCtx, sessionID))
}

// finishDetachedTurn is a detached turn that ran to its end: its answer joins
// the transcript.
func (s *Server) finishDetachedTurn(ctx context.Context, end process.DetachedTurnEnd) {
	s.finishSuccessfulTurn(ctx, gatewayPostTurnOptions{
		SessionID:       end.SessionID,
		ChannelID:       end.ChannelID,
		RunID:           end.RunID,
		AssistantText:   end.AssistantText,
		RunStartedAt:    end.RunStartedAt,
		RunFinishedAt:   end.RunFinishedAt,
		WorkedMs:        end.WorkedMs,
		AssistantResult: end.AssistantResult,
		AppendAssistant: true,
	})
}
```



整个 `runDetachedTurn` 搬走了，什么都不留：

**Find**（恰好出现一次）：

```go
// runDetachedTurn runs the turn and reports every way it can end on the
// session's event log, the way the detached approval resume does.
func (s *Server) runDetachedTurn(runCtx context.Context, t detachedTurn, runID string, startedAt time.Time, inputRT *run.TurnInputRuntime) {
	sid := t.SessionID
	ctx := context.Background()
	if t.Announce != nil {
		t.Announce(ctx, runID)
	}
	_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnStarted, event.TurnStartedPayload{})
	if s.Sessions != nil {
		turn.PersistUserTurn(ctx, s.Sessions, turn.UserTurn{SessionID: sid, RunID: runID, ModelInput: t.Prompt, RawInput: t.Prompt, Origin: t.PromptOrigin})
	}
	agCtx := llm.WithAgentSessionID(runCtx, sid)
	agCtx = tool.WithConversationSessionID(agCtx, sid)
	agCtx = tool.WithRunID(agCtx, runID)
	capture := run.NewPartialSessionCapture()
	agCtx = run.WithPartialSessionCapture(agCtx, capture)
	var streamed bool
	partial := &turn.StreamPartial{}
	agCtx = s.withAnswerStream(agCtx, runID, sid, &streamed, partial)
	if inputRT != nil {
		agCtx = run.WithTurnInputRuntime(agCtx, inputRT)
	}
	agCtx = process.AgentContextForProject(agCtx, s.stateRoot(), sid, s.sessionProjectKey(agCtx, sid), s.sessionProjectRoot(agCtx, sid))
	agCtx = s.withDetachedGatewayApprovalHooks(agCtx, sid, runID)

	outcome, err := s.Core.Submit(agCtx, turn.TurnRequest{
		SessionID:                sid,
		Origin:                   t.Origin,
		Trigger:                  t.Trigger,
		UserText:                 t.Prompt,
		RawInput:                 t.Prompt,
		ExistingRunID:            runID,
		Unattended:               t.Unattended,
		BatchInput:               t.BatchInput,
		AgentContextIsRunContext: true,
	}, nil)
	if outcome.Status == turn.TurnWaitingApproval && outcome.Resume != nil {
		err = &tool.RequiresActionError{
			RunID:           outcome.RunID,
			ActionID:        outcome.Resume.ActionID,
			ToolName:        outcome.Resume.ToolName,
			SessionSnapshot: outcome.Resume.SessionSnapshot,
		}
	}
	finishedAt := time.Now()
	elapsed := finishedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}

	var gate *tool.RequiresActionError
	switch {
	case errors.As(err, &gate):
		s.parkDetachedRunOnApproval(ctx, sid, runID, gate)
		if t.OnParked != nil {
			t.OnParked(ctx, gate)
		}
		return
	case errors.Is(err, context.Canceled):
		s.persistCancelledGatewayTurn(sid, runID, turn.RunEnd{StartedAt: startedAt, FinishedAt: finishedAt, Worked: elapsed}, capture, partial)
		if s.RunRT != nil {
			_ = s.RunRT.CancelRunningDescendants(ctx, runID)
		}
		s.finishRun(ctx, sid, runID, state.RunStatusCancelled)
		_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"})
		return
	case err != nil:
		// What the turn did before it failed stays in the transcript, so a
		// further continuation — the engine arms one if this was the limit
		// again — picks up after it rather than before it.
		s.persistCancelledGatewayTurn(sid, runID, turn.RunEnd{StartedAt: startedAt, FinishedAt: finishedAt, Worked: elapsed}, capture, partial)
		slog.Error("detached turn failed", "trigger", t.Trigger, "run_id", runID, "session_id", sid, "err", err)
		errText := llm.ExplainError(err)
		if s.RunRT != nil {
			_ = s.RunRT.FailRunningDescendants(ctx, runID)
		}
		s.finishRun(ctx, sid, runID, state.RunStatusFailed)
		_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnError, event.TurnErrorPayload{Error: errText, Message: errText, Detail: newTurnErrorDetail(err)})
		return
	}

	answer := ""
	if outcome.Result != nil {
		answer = outcome.Result.TextContent()
	}
	if strings.TrimSpace(answer) != "" && !streamed {
		// Not streamed — sent whole by the provider — so it reaches the page
		// once, as its stream would have.
		_ = s.RunEvents().Publish(ctx, event.NewRunEvent("", runID, sid, event.RunEventAssistantDelta, event.AssistantDeltaPayload{Text: answer}, time.Now()))
	}
	s.finishSuccessfulTurn(ctx, gatewayPostTurnOptions{
		SessionID:       sid,
		ChannelID:       "webchat",
		RunID:           runID,
		AssistantText:   answer,
		RunStartedAt:    startedAt,
		RunFinishedAt:   finishedAt,
		WorkedMs:        elapsed.Milliseconds(),
		AssistantResult: outcome.Result,
		AppendAssistant: true,
	})
	s.finishRun(ctx, sid, runID, state.RunStatusDone)
	// No answer on the completion record: the run's words are in the transcript,
	// written as each block ends, and this durable event only says the run ended.
	_ = s.publishGatewayRunEvent(ctx, sid, runID, event.RunEventTurnCompleted, event.TurnCompletedPayload{
		ElapsedMS: elapsed.Milliseconds(),
	})
}

```

**Replace with**：什么也不留——把 Find 那一整段删掉。



一次触发要开的那场对话是引擎开的：

**Find**（恰好出现一次）：

```go
	// A fire always runs in its job's project, and a project's directory must
	// still exist: a fire whose root is gone is recorded as failed with that
	// reason rather than running somewhere it does not belong.
	pid := strings.TrimSpace(fire.Job.ProjectID)
	if pid == "" {
		return fmt.Errorf("cron: job has no project")
	}
	p, err := s.projectStore().Get(ctx, pid)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(p.Root); statErr != nil || !info.IsDir() {
		return fmt.Errorf("project directory no longer exists: %s", p.Root)
	}
	birth := state.SessionBirth{
		Source:    state.SessionSourceCron,
		Cwd:       p.Root,
		GitBranch: memory.GitBranch(p.Root),
		ProjectID: p.ID,
	}
	if err := s.Sessions.EnsureAt(ctx, fire.SessionID, fire.Title, birth); err != nil {
		return err
	}
	if err := s.bindSessionToProject(ctx, fire.SessionID, p); err != nil {
		return err
	}
	if p.ProjectType == state.ProjectTypeBatch {
		// A fire of a batch project is a task of its own: one more thing to
		// run, not another execution of an old one. Its input is fixed by the
		// first turn Submit runs, atomically, so nothing is recorded here.
		task, taskErr := s.projectStore().CreateTask(ctx, state.Task{
			ProjectID: p.ID,
			Title:     fire.Title,
			Origin:    state.TaskOriginCron,
			OriginRef: fire.Job.ID,
		})
		if taskErr != nil {
			return taskErr
		}
		exec, execErr := s.projectStore().AddTaskExecution(ctx, task.ID, fire.SessionID, p.Root)
		if execErr != nil {
			return execErr
		}
		for _, dir := range []string{"inputs", "outputs", ".work"} {
			if mkErr := os.MkdirAll(filepath.Join(exec.Workspace, dir), 0o755); mkErr != nil {
				return mkErr
			}
		}
	}
	_, err = s.startDetachedTurn(detachedTurn{
		SessionID:    fire.SessionID,
		Prompt:       fire.Job.Prompt,
		Trigger:      cronTrigger,
		Origin:       turn.Origin{Surface: turn.SurfaceChannel, ChannelID: cronTrigger},
		PromptOrigin: state.MessageOriginCron,
		OnParked: func(ctx context.Context, gate *tool.RequiresActionError) {
			s.cron().FireParked(ctx, fire.SessionID, approvalNoticeText(gate.ToolName))
		},
	})
```

**Replace with**：

```go
	// The conversation is the engine's to open (plan 508): the session is
	// born a cron session in the job's project and bound to it, and a batch
	// project's fire is a task of its own.
	if err := s.cron().OpenFire(ctx, fire); err != nil {
		return err
	}
	_, err := s.startDetachedTurn(detachedTurn{
		SessionID:    fire.SessionID,
		Prompt:       fire.Job.Prompt,
		Trigger:      cronTrigger,
		Origin:       turn.Origin{Surface: turn.SurfaceChannel, ChannelID: cronTrigger},
		PromptOrigin: state.MessageOriginCron,
		OnParked: func(ctx context.Context, gate *tool.RequiresActionError) {
			s.cron().FireParked(ctx, fire.SessionID, approvalNoticeText(gate.ToolName))
		},
	})
```



`memory` 这个包在这个文件里再没有别的用处：

**Find**（恰好出现一次）：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
```

**Replace with**：什么也不留——把 Find 那一整段删掉。



`pkg/gateway/wsevents.go`：

`pkg/gateway/wsevents.go`：

**Find**（恰好出现一次）：

```go
func newTurnErrorDetail(err error) *event.TurnErrorDetail {
	explanation, ok := llm.Explain(err)
	if !ok {
		return nil
	}
	detail := &event.TurnErrorDetail{
		Code:            string(explanation.Code),
		Status:          explanation.Status,
		Plan:            explanation.Plan,
		ProviderMessage: explanation.ProviderMessage,
	}
	if !explanation.ResetAt.IsZero() {
		detail.ResetAt = explanation.ResetAt.UTC().Format(time.RFC3339)
	}
	if explanation.RetryAfter > 0 {
		detail.RetryAfterSeconds = int(explanation.RetryAfter.Round(time.Second) / time.Second)
	}
	return detail
}
```

**Replace with**：

```go
func newTurnErrorDetail(err error) *event.TurnErrorDetail {
	return process.TurnErrorDetail(err)
}
```



**Find**（恰好出现一次）：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
```

**Replace with**：什么也不留——把 Find 那一整段删掉。



**Verify**：

```bash
gofmt -l pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
wc -l pkg/gateway/run_control.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/turn ./pkg/appserver -count=1
```

- 第一条无输出；第二条 exit 0；第三条是 `1992`。
- 最后一条三行 `ok`。**网关那 764 条测试一条没有改**；任何一条失败都按 STOP 处理——那是引擎的回答和原来不一样了，要修的是引擎文件或适配器，不是测试。

### Step 4: 收尾验证

```bash
gofmt -l pkg/process pkg/turn pkg/gateway
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/turn ./pkg/gateway ./pkg/tui ./pkg/appserver ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/turn ./pkg/appserver -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做两次反证，证明新测试真的在量它们守着的东西。

第一次，在 `pkg/turn/scheduler.go` 的 `runDueJobs` 里找到这三行（**以 `if !s.mayRun(job) {` 开头，整个文件里只有这一处**）：

```go
		if !s.mayRun(job) {
			continue
		}
```

把它们临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1 -run 'TestAHostWithoutChannelsLeavesDeliveringJobsAlone'
```

应当 `FAIL`，报 `a host without channels must fire the plain job alone`——没有渠道的宿主把要投递的任务也触发掉了。

第二次，在 `pkg/process/detached_turn.go` 的 `runDetachedTurn` 里找到这三行（**以 `if host.Park != nil {` 开头，整个文件里只有这一处**）：

```go
		if host.Park != nil {
			host.Park(ctx, sid, runID, gate)
		}
```

把它们临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestADetachedTurnStopsOnAnApprovalAndIsParked'
```

应当 `FAIL`：期望的次序里有 `park`，实际的没有——停在审批上的那一轮没有进等待队列。两处都改回去之后两条都 `ok`。把四次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实安装上看一眼（本计划干跑没有覆盖）：

1. web 上建一个每天九点的任务，投递到一个 Telegram 渠道。到点触发：会话列表里出现它的新对话，Telegram 收到答案，任务历史里这一次是成功的。
2. 把那个渠道的机器人 token 改坏再触发：和以前一样，任务照旧触发，历史里这一次记成“投递失败”，而不是不触发。
3. 一个会话停在审批上：web 页面上照旧能批准并续跑；页面上的工具卡片、答案流、取消按钮都和以前一样。
4. 网关进程退出：`ps` 里不再有它的调度协程（进程都没了，这一条只要重启后任务照常触发即可）。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/detached_turn.go pkg/process/detached_turn_test.go pkg/process/cron_fire.go pkg/process/cron_fire_test.go` 依次是 349、301、112、125（逐字节照抄所以是精确值）
- [ ] `wc -l pkg/gateway/run_control.go` 是 `1992`
- [ ] `grep -c 'func (s \*Server) runDetachedTurn(' pkg/gateway/run_control.go` 返回 `0`
- [ ] `grep -c 'func (s \*Server) detachedTurnHost() process.DetachedTurnHost {' pkg/gateway/run_control.go` 返回 `1`
- [ ] `grep -c 'type detachedTurn = process.DetachedTurn' pkg/gateway/run_control.go` 返回 `1`
- [ ] `grep -c 'func StartDetachedTurn(' pkg/process/detached_turn.go` 返回 `1`
- [ ] `grep -c 'func (c \*CronService) OpenFire(' pkg/process/cron_fire.go` 返回 `1`
- [ ] `grep -c 'env.Cron().Stop()' pkg/process/open.go` 返回 `1`
- [ ] `grep -c 'CanDeliver:     c.canDeliver,' pkg/process/cron_service.go` 返回 `1`
- [ ] Step 1 的 2 条、Step 2 的 10 条新测试全部 PASS
- [ ] 网关 764 条测试一条没有改，全部 PASS；`./pkg/turn`、`./pkg/appserver` 整包 PASS
- [ ] Step 4 的两次反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/turn pkg/gateway` 无输出
- [ ] `go vet` 对六个包 exit 0
- [ ] Step 4 第三条列出的十个包全量 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的十个签名检查里任何一条不是 `1`，或者改动之前网关、轮次引擎、app server 的整包测试不是全绿。这是需要重新计划的信号，不是改 **Find** 块来适配的信号。
- 漂移检查在 `pkg/process/open.go` 的两处端口赋值之外列出了别的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 3 之后网关任何一条测试失败。**不要修改它们**。
- `pkg/architecture` 报任何一条。`pkg/process/detached_turn.go` 和 `cron_fire.go` 只允许引用 `pkg/process` 已经在引用的包。
- 你想改一次事件的类型、一个状态的次序、一句日志，或者想让网关以外的任何进程现在就绑定调度器。前者不是搬家，后者是下一份计划。
- 你想在 `DetachedTurnHost` 里再加一个回调“以备将来”。下一份计划需要什么，由它自己加。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **“开始一轮后台对话”只有一个入口。** 新的界面要跑定时任务、心跳或自动续跑，交一份 `DetachedTurnHost` 给 `process.StartDetachedTurn`；不要照着骨架再写一遍。界面的簿记变复杂了，改界面那一份适配器，骨架不动。
- **留空就是不做。** 骨架对每一个回调都先判空。想让某个回调成为必需的，把它从函数改成字段（像 `Core` 那样），别在骨架里加“必须存在”的断言。
- **没有 `Track` 的界面没有“停”这一说。** 它的后台一轮随进程结束。终端或编辑器需要一个能停的后台运行时时，交一个 `Track`，把取消函数接到它自己的运行控制上。
- **两条调度规则对着的是“多个进程同时在线”这件事。** 认领靠 CAS，谁先到谁触发；结算也靠 CAS，谁先到谁投递。所以“能不能投递”必须在认领和结算**之前**判断，不是在投递失败之后补救。改这两处时保住这个次序。
- **`CanDeliver` 的 `nil` 是“不限制”。** 直接构造 `turn.Scheduler` 的测试和嵌入方不受影响；只有经 `CronService.Bind` 绑定的调度器才带这条规则。
- **明确推迟的后续项**：
  1. 终端和 VS Code 承载调度器：VS Code 打开 `EnableStandingWork`；终端用一套独立的无界面运行时（自己的 `turn.Service`、自己的运行控制器——终端的前台那一套按“同一时刻只有一轮”设计）。
  2. [505](505-task-tools.md) 里 `taskEffect` 和 `task_run` 拒绝语说的都是“网关作为服务运行时”。上一条落地时改。
  3. 网关的 `bindSchedulerTo`、审批呈现（`withDetachedGatewayApprovalHooks`、`parkDetachedRunOnApproval`）和收尾（`finishSuccessfulTurn`、`finishRun`）仍然是网关的——它们是 web 的簿记，本来就该是。

## Implementation Status

（执行者完成后填写：提交哈希、Step 4 两次反证的各两次结果、整包测试的结果、`./...` 全量的结果。）
