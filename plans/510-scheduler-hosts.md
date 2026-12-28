# Plan 510: The terminal and the editor window host the scheduler — scheduled tasks run while the process is open, and a gate waits for the person

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审，本技能范围）**：本计划让终端/VS Code 宿主调度器并加 `/tasks`，是引擎＋表面改动。owner 本轮硬性要求「完全基于 forebrain-guide 技能、禁止新增内置工具」，纯技能方案不改引擎；今天调度器仅网关宿主（`pkg/process/cron_service.go:56-57`），配置用例由重写后的 [495](495-forebrain-guide-skill.md) 经网关 API 满足。**owner「终端会话和 VS Code 都要跑定时任务，进程在线就继续跑」的裁决仍然有效**，但那是独立的产品特性（需引擎改动），记为 deferred 产品工作，不由本技能交付；关卡挂起等人、`/tasks` 入口等裁决保留待该产品设计时复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan sits on top of [508](508-detached-turns-engine.md) and
> [505](505-task-tools.md)** (and through 505 on 497, 499, 501, 502, 503). Every
> **Find** block below is the text as it stands *after they have landed*. Step 0
> refuses to start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 0d0c69bf..HEAD -- pkg/process/run_executor.go pkg/process/cron_service.go pkg/process/manage_tasks.go pkg/appserver/appserver.go pkg/appserver/appserver_test.go pkg/gateway/serve_run.go pkg/gateway/server.go pkg/tui/chat_session.go pkg/tui/chat_surface.go pkg/tui/notify.go pkg/tui/chat_slash.go pkg/state/session_store.go pkg/state/session_store_test.go pkg/turn/model.go pkg/turn/slash.go pkg/turn/slash_test.go pkg/turn/executor.go pkg/turn/executor_test.go`
> The lines may list the files 505 and 508 created or changed. Anything else means
> an in-scope file changed since this plan was written — run the signature checks in
> Step 0 and read "Current state" against the live code before proceeding; on a
> mismatch treat it as a STOP condition. An edit whose **Find** block does not occur
> exactly once is the same signal.
>
> **Do not widen this plan**: no heartbeat in the terminal, no new kind of message
> on the terminal's screen, no way to answer a gate from somewhere other than its
> conversation, no argument to `/tasks`, no change to what `/resume` lists, no `.ts`
> file. Those are each a feature of their own.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：“终端会话和 VS Code 都要跑定时任务，如果终端会话和 VS Code 进程退出了，自然就不跑，进程启动了继续触发和跑定时任务即可，只要进程在线就继续跑定时任务”
- **Effort**: M
- **Risk**: MEDIUM — 终端第一次在它前台那一轮之外再跑一轮，也是第一次回答一个不是它自己停下的关卡。靠一套独立的运行时把前后台隔开；从库里重建等待记录这件事由终端原有的整包测试和新增的端到端测试一起守
- **Depends on**: [508](508-detached-turns-engine.md)、[505](505-task-tools.md)
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版里“定时任务在三个界面上都能用”这一句
- **Category**: feature (agent capability)
- **Planned at**: commit `0d0c69bf`, 2026-12-13
- **Revised 2026-12-13**: 第一版让终端里定时任务的关卡**一律被拒绝**。owner 否决了（“如果一律被拒绝，定时任务还怎么能执行下去实现用户的需求？”）。这一版改成和 web 一样：关卡停下来等人，用户打开那场对话时终端就问，回答之后接着跑。
- **Revised again 2026-12-13**：上一版让用户“用 `/resume` 打开那场对话”，这是错的。终端 `/resume` 读的三张列表都按设计（决策 D3）不列定时任务的对话——它们只从任务页的运行记录进入。照上一版落地，停在关卡上的定时任务在终端里没有入口可答，提示语指的路也不存在。这一版补上入口 `/tasks`（只列定时任务跑过的对话，最近的一场排在第一行，选中即打开），五句提示都改成说 `/tasks`。
- **Advisor dry run 2026-12-13**（全部在仓库之外：把 `319ce5dd` 导出到仓库之外的一份干净树上，按 497–508 的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加；主检出零写入）：**第三版重新干跑过，在一份干净的树上**。主检出里有别人未提交的改动，所以这次把 `319ce5dd` 用 `git archive` 导出到仓库之外（它的 `pkg/`、`frontend/`、`editors/` 与 `0d0c69bf` 相同），497–508 的九份文档依次回放出它们的文件，再把本计划叠上去：35 处 Find / Replace 和 6 个新文件是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 24 个文件与测试所用副本逐字节相同；再把 511 叠上来，它的 15 个文件也逐字节相同（511 不碰本版新增的任何文件）。`go vet` 六个包 exit 0。用 `go test -overlay` 把十一份计划的 Go 文件一起叠加：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state`、`./pkg/turn`、`./pkg/architecture`、`./pkg/appserver` 九个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到（挂的是 497 那份计划的四个工具）。**终端原有的测试一条没改、全部通过。** `/tasks` 的 4 条（两张列表各自的测试加命令表的两张）、引擎 2 条、终端 8 条、编辑器窗口改写的 1 条逐条 PASS。反证六次：`/tasks` 的两次是在这一版上做的——把 `Choose` 里的 `"tasks"` 删掉，`TestTasksOffersTheConversationsScheduledTasksRanIn` 变红；把列表读的用途改成别的，`TestListTaskSessionsRecentListsWhatTheOtherListsLeaveOut` 变红；改回去都绿。另外四次（关卡的交回、重建的记录、Esc 的转交、编辑器窗口的开关）是在上一版上做的，它们改的代码这一版一个字没动。**这一版修的是什么**：上一版让用户“用 `/resume` 打开那场对话”，而终端 `/resume` 读的三张列表按设计（决策 D3）都不列定时任务的对话——照上一版落地，停在关卡上的定时任务在终端里没有入口可答，提示语指的路也不存在。**没有跑的**：`./...` 全量；一次真实的定时触发；在真终端里输 `/tasks`、选中、进入那场对话并被问到——这条路上每一步都是现成的（`/subagents` 走的就是它），本计划只加了列表和命令，没有为它写端到端的自动化测试；以及 Test plan 一节需要真人的八条。**本计划不做的**：每个任务自己的“执行授权”开关（[512](512-scheduled-task-execution-access.md)）；从那一行提示一键打开那场对话；终端里跑心跳。

## Why this matters

[508](508-detached-turns-engine.md) 之后，“跑一轮后台对话”和“开一场定时任务的对话”是引擎的能力，但仍然只有网络网关去承载调度器。所以用户在终端里说“每天早上九点跑一次 `make test`”，任务建好了，到点却什么也不发生——除非网关正好作为服务在跑。

本计划之后：

- **终端**打开就开始承载当前主代理的定时任务：到点触发，开一场新的对话，跑完，把结果写进那场对话。关掉终端就不跑，再打开接着跑。
- **VS Code 的每个窗口**同样如此（它本来就在进程内构建网关那一套，只是把调度器关着）。
- **web** 不变。
- 一轮定时任务里遇到需要人批准的操作，**它停下来等**，不会自己猜，也不会被拒绝：屏幕上当前对话旁边出现一行提示，说哪个任务在等；用户打开那场对话，终端当场问，批准或拒绝之后这一轮从停下的地方接着跑。
- 终端里多一个命令 **`/tasks`**：列出定时任务跑过的对话，最近的在前，选中就打开。任务开始、结束、失败、被停、等审批，屏幕上那一行提示都说“`/tasks` 打开它的对话”。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| **终端用一套独立的运行时跑定时任务**：自己的 `turn.Service`、自己的运行控制器，不和前台共用任何回调 | 终端的前台是按“同一时刻只有一轮”设计的。它的运行控制器的 `Current()` 回答的是它持有的第一个运行（按运行号排序）；它的执行器把每个运行的开始报告给屏幕上那一轮；它的审批钩子在屏幕上的对话里提问。一轮定时任务走前台那套，就会应答到错的对话上 |
| 引擎的执行器多一个可选的 `Control`：留空就是环境自己的（今天的行为），终端的定时任务交自己的 | 运行器共用一个进程里的运行器池，这是对的；只有“登记在哪个控制器上”需要分开 |
| 终端调引擎的 `CronService.Start` / `Rebind`，不自己算活跃的主代理 | 终端就是它的运行器所命名的那个代理。网关照旧自己读配置然后调 `Bind`，行为不变 |
| **定时任务里的关卡停下来，不被拒绝，也不在别的对话里问**：运行上下文上的两道审批缝把关卡原样交回，这一轮随之停下；`park` 记下等待，屏幕上提示去哪回答 | 拒绝等于让任务只能做不需要批准的那部分。终端又只能在屏幕上的对话里提问，而定时的那一轮不是——所以既不能拒绝，也不能就地问 |
| 两道缝挂在运行的上下文上，而不是不挂 | 上下文上的钩子优先于工具注册表上的；基础运行器的注册表里装的是前台那一套。不挂，定时任务跑在基础运行器上时就会问到屏幕上的对话里 |
| **打开那场对话时终端就问**：`StartApprovalRecovery`（启动时、每次切换对话都会调）多一步 `askUnheldApproval` | 这是终端已有的“这场对话回到屏幕上”的时刻，`/tasks` 选中的那一场正是它 |
| **进那场对话的入口是一条新命令 `/tasks`**：引擎的命令表里加一条，只列当前主代理的定时任务对话（所有项目的，最近的在前），选中就走 `/subagents` 那条现成的路 | 终端 `/resume` 读的三张列表都按设计（决策 D3）不列定时任务的对话，让它们改列就是重开一个裁定。选择器、选中后的切换、切换时的 `StartApprovalRecovery` 都是现成的，终端一行不用改 |
| **终端不持有记录的关卡，从库里重建记录**（`rebuildParkedApproval`）：运行号、动作、工具名、会话快照、开始时间都在等待记录和运行记录里 | 终端回答一个关卡靠内存里的一条记录，续跑时从它读运行、调用和快照；以前只有“停下来的那一轮自己”会写这条记录。所以 web 停下的、重启前停下的、定时任务停下的，终端都答不了。等待记录本来就是为重建准备的 |
| 提问时握着这场对话的运行席位（和一次提交一样） | 用户在提问期间发消息，会等回答结束再进去，而不是同一个关卡被问两遍 |
| 一次提交结束后的提问循环挪成一个函数 `promptWaitingApprovals`，循环里先重建记录 | 行为不变（终端原有的测试一条不改），只是多了一步“没有记录就先重建”。终端自己的会话在重启之后也因此能答了 |
| 前台接手时，定时任务那套运行时放开这个运行（`release`） | 它登记在定时任务的控制器上；前台续跑时在自己的控制器上重新登记。不放开，这个控制器会一直数着一个已经不归它的运行 |
| Esc 照旧能停掉屏幕上那场对话的定时任务；停在一个关卡上的也能停 | 前台的取消在它自己的控制器里找不到这一轮。本计划让它找不到时交给定时任务那套运行时 |
| 一行系统提示（`MsgKindSystem`）：开始、结束、失败、停止、等待审批，各一句，**不写进任何转录** | 终端没有“与对话无关的浮层提示”这种消息。系统帧本来就是这个用途，`/agent` 的回复也走它 |
| **VS Code 打开 `EnableStandingWork`**；它没有渠道，所以 508 的规则让它不碰“要把结果投递到渠道”的任务 | 窗口一关，`CoreServer.Close` 关掉环境，508 让关环境停掉调度器 |
| 505 的两句话改成现在的实情：“任何一个承载定时任务的 Forebrain Harness 进程在运行时就触发——web 网关、编辑器窗口或终端会话” | 卡片不能说谎。`task_run` 在终端里现在能跑了，拒绝语也跟着改 |
| **明确不在这一版里的**：每个任务自己的“无人值守 / 不问”开关 | 两家参照产品都是这么解决可用性的（任务创建时选权限，默认不问）。那要改 `task_add` 的入参和任务的存储，默认值是 owner 的决定；见 Maintenance notes |

## Current state

### 508 和 505 留下的、本计划接上去的东西

- `pkg/process/detached_turn.go`：`process.StartDetachedTurn(ctx, host, turn)`；`DetachedTurnHost` 里留空的函数不会被调用；`Park` 是一轮停在关卡上时引擎的调用。
- `pkg/process/cron_fire.go`：`CronService.OpenFire`、`canDeliver`。
- `pkg/process/cron_service.go`：`Bind(ctx, agentID, turns)`、`Stop()`、`AgentID()`；`Bind` 把 `CanDeliver` 交给调度器。
- `pkg/process/open.go`：`Close` 先 `env.Cron().Stop()`。
- `pkg/turn/scheduler.go`：没有 `StartHeartbeat` 的宿主不认领心跳。
- `pkg/process/manage_tasks.go`：`taskEffect` 和 `task_run` 的拒绝语，说的还是“网关作为服务运行时”。

### 终端今天怎么回答一个关卡（都不改，只调用）

- `dispatchSurfaceContent`（`pkg/tui/chat_surface.go:100`）在一轮结束后循环：`surfaceNeedsToolApproval` → `buildSurfaceToolApprovalRequest`（从等待记录建请求）→ `sink.PromptToolApproval`（浮层）→ `completeSurfaceToolApprovalDecision`。循环里用的是内存里那条记录（`chatApprovalResume`）。
- 记录只有一个来源：`attachRunWaitForRequiresAction`（`pkg/tui/chat_session.go:2716`），也就是“停下来的那一轮自己”。`resumeAfterApproval`（`pkg/tui/chat_turn.go:854`）取不到记录就跳过续跑。
- `StartApprovalRecovery`（`pkg/tui/chat_session.go:1216`）在启动时和每次切换对话时被调（`pkg/tui/run.go:771`、`:2272`），今天只处理“别处已经答过”的等待。
- `cancelConversation`（`pkg/tui/chat_session.go:1679`）在前台的控制器里找这一轮。

### 定时任务的对话今天从哪里进入（都不改，只接上去）

- 终端 `/resume` 的选择器读三张列表：`ListSessionsRecentPaged`、`ListSessionsRecent`、按项目的 `ListSessionsForProject`（`pkg/tui/run.go:6457`、`pkg/tui/chat_surface.go:440`）。三张都**不列** `source = 'cron'` 的会话——决策 D3：定时任务的一次运行从它任务的运行记录进入，不从对话列表进入。
- 所以 web 是从任务页的运行记录进入的；终端里没有任务页，也就没有入口。`ListSessionsOfSource` 顶不上：它只列没有绑定项目的会话，而定时任务的对话绑定在任务的项目上（[508](508-detached-turns-engine.md) 的 `OpenFire`）。
- `/subagents` 是现成的模板：`execSubagents` 给出一个 `Picker`（`pkg/turn/executor.go:651`），终端的 `runSlashPicker` 把它画出来（`pkg/tui/run.go:5884`，光标落在第一行），选中后调 `Choose`（`:707`）→ `chooseSession`（`:676`）→ `switchStreamSession`（`pkg/tui/run.go:2183`），那里会调 `StartApprovalRecovery`。

### 本计划改动的位置（都是 505、508 落地之后的行号）

| 位置 | 是什么 | 本计划做什么 |
| --- | --- | --- |
| `pkg/process/run_executor.go:87` `RunExecutorOptions` | 执行器向界面要的选项 | 多一个可选的 `Control`；三处用它的地方改走 `control()` |
| `pkg/process/cron_service.go:30` `CronService` | 调度器服务 | 记住它是怎么被启动的（`turns`、`started`） |
| `pkg/state/session_store.go` | 会话的列表 | 多一张列表：定时任务跑过的对话（`listTaskSessionsSQL`、`ListTaskSessionsRecent`） |
| `pkg/turn/model.go` `SessionStore` | 命令引擎依赖的会话存储契约 | 多一个方法 `ListTaskSessionsRecent` |
| `pkg/turn/slash.go:83` `commands`、`:274` `defaultCategory` | 斜杠命令表 | 多一条 `/tasks`，归到会话一类 |
| `pkg/turn/executor.go:89`、`:649`、`:707` | 命令的分发、选择器、选中之后 | 多 `execTasks`；两处 `case` 各多一个名字 |
| `pkg/appserver/appserver.go:118` | VS Code 窗口的 `EnableStandingWork: false` | 改成 `true`；它上面那段注释跟着改 |
| `pkg/appserver/appserver_test.go:310` `TestBuildServesTheRESTAPIWithoutCron` | 钉着“窗口从不启动调度器” | 改写成钉着“窗口承载调度器、跟着切换走、关掉就停” |
| `pkg/gateway/serve_run.go:54`、`server.go:64` | 两处说“只有网络网关调度”的注释 | 改成实情 |
| `pkg/tui/chat_session.go:215` `peerEnv` 字段之后 | 会话的字段 | 多一个 `standing` |
| `pkg/tui/chat_session.go:1216` `StartApprovalRecovery` | 对话回到屏幕上时的收尾 | 多问一句没有人答的关卡 |
| `pkg/tui/chat_session.go:1719` `cancelConversation` 解锁之后 | 前台的取消 | 找不到自己的运行时，交给定时任务那套 |
| `pkg/tui/chat_surface.go:238` | 一轮结束后的提问循环 | 挪进 `promptWaitingApprovals` |
| `pkg/tui/notify.go:1849` `openProcessChatSession` 末尾 | 终端打开 | 承载调度器 |
| `pkg/tui/chat_slash.go:598` `SwitchPrimaryAgent` 末尾 | `/agent` 切换 | 重新绑定调度器 |

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `process.StartDetachedTurn`、`CronService.OpenFire` | `pkg/process/detached_turn.go`、`cron_fire.go` | 508 搬进引擎的那两样 |
| `(RunStore).CreateRun`、`SetWaitingAction`、`SetStatus`、`AppendSessionEventOnce`、`ListSessionEventsOfType`、`FirstPrimaryRunID`、`GetWaitForRun` | `pkg/state` | 运行记录、等待记录、对话的事件日志 |
| `turn.SubagentApprovalGateFromError`、`turn.ApprovalService.Decide` | `pkg/turn/subagent_approval.go:54`、`pkg/turn/approval.go` | 终端自己回答一个关卡时用的 |
| `tool.WithInlineApprovalHook`、`WithSubagentApprovalHook`、`WithStepHook` | `pkg/tool/state.go:2053–2096` | 运行上下文上的三道缝，优先于工具注册表上的 |
| `turn.CanonicalEventsFromStep(ctx, sessionID, runID, channel, step)` | `pkg/turn/events.go:179` | 一步工具调用的规范事件；终端自己的步骤钩子也用它 |
| `run.AbandonParkedRun(ctx, ctl, runs, runID)` | `pkg/run/abandon.go:20` | 了结一个停在关卡上的运行 |
| `turn.PersistAssistantTurn`、`turn.PersistCancelledTurn` | `pkg/turn/session.go:378`、`:168` | 写答案、写被截断的一轮留下的东西 |
| `run.PrimaryModelForSession(runner, store, sessionID)` | `pkg/run` | 转录里记下这场对话实际跑在哪个模型上 |
| `(ChatSession).surfaceNeedsToolApproval`、`buildSurfaceToolApprovalRequest`、`completeSurfaceToolApprovalDecision`、`setPendingApproval`、`pendingApprovalFor` | `pkg/tui/chat_surface.go:576`、`:638`、`:645`；`pkg/tui/chat_turn.go:78`、`:131` | 终端回答关卡的四步 |

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | Step 1 的那一条 | 2 条，全部 `--- PASS` |
| 编辑器窗口的那一条 | Step 2 的那一条 | `--- PASS` |
| 终端侧的新测试 | Step 3 的那一条 | 8 条，全部 `--- PASS` |
| `/tasks` 的四条 | Step 1 的第四条 | 4 条，全部 `--- PASS` |
| 行为网 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tool ./pkg/safety ./pkg/state ./pkg/turn ./pkg/appserver -count=1` | 八行 `ok` |
| 九个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1` | 全部 `ok` |
| 格式 | `gofmt -l pkg/process pkg/tui pkg/appserver pkg/gateway` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/tui ./pkg/appserver ./pkg/gateway` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/cron_host.go`、`pkg/process/cron_host_test.go`（新建）
- `pkg/tui/standing_work.go`、`pkg/tui/standing_work_test.go`（新建）
- `pkg/tui/parked_approval.go`、`pkg/tui/parked_approval_test.go`（新建）
- `pkg/process/run_executor.go`、`pkg/process/cron_service.go`、`pkg/process/manage_tasks.go`
- `pkg/state/session_store.go`、`pkg/state/session_store_test.go`
- `pkg/turn/model.go`、`pkg/turn/slash.go`、`pkg/turn/slash_test.go`、`pkg/turn/executor.go`、`pkg/turn/executor_test.go`
- `pkg/appserver/appserver.go`、`pkg/appserver/appserver_test.go`
- `pkg/gateway/serve_run.go`、`pkg/gateway/server.go`（各一处注释）
- `pkg/tui/chat_session.go`、`pkg/tui/chat_surface.go`、`pkg/tui/notify.go`、`pkg/tui/chat_slash.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- 心跳在终端里运行；终端里一种新的提示消息；从那场对话以外的地方回答它的关卡。各自是一个独立的功能。
- 每个任务自己的“无人值守”开关：见 Maintenance notes。
- 让 `/resume` 也列定时任务的对话，给 `/tasks` 加参数或筛选，`README.md` 的命令列表。第一个是重开决策 D3；后两个没有需求。
- `pkg/gateway/server.go:903` 的 `bindSchedulerTo` 和 `agents_api.go:239`：网关照旧自己绑定。
- `pkg/tui` 前台那一套里本计划没点名的函数：`DispatchSurfaceTurn` 的其余部分、`dispatchUserTurnContent`、`prepareTUIAgentBase`、`resolveInlineApproval`、`answerInPlaceApproval`，一个都不碰。
- [508](508-detached-turns-engine.md) 的文件：本计划只调用它们。
- `forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/510-scheduler-hosts`，从**已经合入 505 和 508** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先是引擎（Step 1，不依赖界面，进得去那场对话的入口 `/tasks`；然后是只要改一个开关的编辑器窗口（Step 2），最后是终端（Step 3）和 505 的两句话（Step 4）。终端的提示语要说 `/tasks`，所以 `/tasks` 先落地。每一步做完，包都能编译。


### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 0d0c69bf..HEAD -- pkg/process/run_executor.go pkg/process/cron_service.go pkg/process/manage_tasks.go pkg/appserver/appserver.go pkg/appserver/appserver_test.go pkg/gateway/serve_run.go pkg/gateway/server.go pkg/tui/chat_session.go pkg/tui/chat_surface.go pkg/tui/notify.go pkg/tui/chat_slash.go pkg/state/session_store.go pkg/state/session_store_test.go pkg/turn/model.go pkg/turn/slash.go pkg/turn/slash_test.go pkg/turn/executor.go pkg/turn/executor_test.go
ls pkg/process/cron_host.go pkg/process/cron_host_test.go pkg/tui/standing_work.go pkg/tui/standing_work_test.go pkg/tui/parked_approval.go pkg/tui/parked_approval_test.go
ls pkg/process/detached_turn.go pkg/process/cron_fire.go pkg/process/manage_tasks.go
wc -l pkg/process/run_executor.go pkg/process/cron_service.go pkg/process/manage_tasks.go pkg/appserver/appserver.go pkg/appserver/appserver_test.go pkg/tui/chat_session.go pkg/tui/chat_surface.go pkg/tui/notify.go pkg/tui/chat_slash.go
grep -c 'func (c \*CronService) OpenFire(' pkg/process/cron_fire.go
grep -c 'env.Cron().Stop()' pkg/process/open.go
grep -c 'FailOnRequiredMCP bool' pkg/process/run_executor.go
grep -c 'Control:                x.env.Control,' pkg/process/run_executor.go
grep -c 'func (env \*Environment) NewRunExecutor(surface string, opts RunExecutorOptions) turn.RunExecutor {' pkg/process/run_executor.go
grep -c 'lastSweep time.Time' pkg/process/cron_service.go
grep -c 'EnableStandingWork: false,' pkg/appserver/appserver.go
grep -c 'func TestBuildServesTheRESTAPIWithoutCron(t \*testing.T) {' pkg/appserver/appserver_test.go
grep -c 'func (s \*ChatSession) StartApprovalRecovery(sessionID string) {' pkg/tui/chat_session.go
grep -c 'func (s \*ChatSession) cancelConversation(sessionID string, scoped bool) bool {' pkg/tui/chat_session.go
grep -c 's.surfaceNeedsToolApproval(ctx, sessionID) {' pkg/tui/chat_surface.go
grep -c 'func (s \*ChatSession) SwitchPrimaryAgent(ctx context.Context, id string) (turn.PrimaryAgent, error) {' pkg/tui/chat_slash.go
grep -c 'It fires while the gateway is running as a service' pkg/process/manage_tasks.go
grep -c 'it starts from a conversation served by the gateway' pkg/process/manage_tasks.go
wc -l pkg/state/session_store.go pkg/state/session_store_test.go pkg/turn/model.go pkg/turn/slash.go pkg/turn/slash_test.go pkg/turn/executor.go pkg/turn/executor_test.go
grep -c 'Name: "tasks"' pkg/turn/slash.go
grep -c 'func (s \*SessionStore) ListTaskSessionsRecent(' pkg/state/session_store.go
grep -c 'case "subagents", "resume":' pkg/turn/executor.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tool ./pkg/safety ./pkg/state ./pkg/turn ./pkg/appserver -count=1
```

**Verify**：

- 第一条：`pkg/process/cron_service.go` 和 `pkg/process/manage_tasks.go` 可以带着 505、508 的改动出现，其它文件不该出现。多出来了，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条六行都是 `No such file or directory`。第三条三行都在——505、508 落地了。
- 第四条依次是 `504`、`589`、`362`、`323`、`516`、`3903`、`1758`、`3394`、`2356`。
- 第五到第十八每条都返回 `1`：508 的两个函数在本计划要接的位置上，本计划接上去的十一处文本、505 的两句话，一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的 **Find** 块来“适配”。

另外先看一眼入口的前提——终端 `/resume` 读的三张列表都不列定时任务的对话，这是本计划加 `/tasks` 的原因：

```bash
grep -n 'AND source NOT IN' pkg/state/session_store.go
grep -nE 'project_id IS NULL AND source = |project_id = .* AND source = ' pkg/state/session_store.go
```

- 第一条六行，行号依次是 `151`、`157`、`163`、`211`、`217`、`223`：`listSessionsRecentSQL` 和 `listSessionsRecentPagedSQL` 各三个方言。第二条六行，行号依次是 `171`、`177`、`183`、`191`、`197`、`203`：`listSessionsOfSourceSQL` 和 `listSessionsForProjectSQL` 各三个方言。对不上就停下上报：有人改过这些列表，`/tasks` 的理由要重新看。

- 最后一条八行 `ok`。

### Step 1: 引擎

`pkg/process/run_executor.go`，执行器多一个可选的控制器：

`pkg/process/run_executor.go`：

**Find**（恰好出现一次）：

```go
	FailOnRequiredMCP bool
}
```

**Replace with**：

```go
	FailOnRequiredMCP bool
	// Control is the controller the runs this executor starts register
	// with. Nil is the environment's, which a surface that runs one turn
	// at a time shares with everything else it runs: a surface that runs
	// turns beside its foreground — a terminal hosting scheduled tasks —
	// supplies its own, so its foreground still finds one run at a time.
	Control *run.Controller
}
```



两处用到它的地方：

**Find**（恰好出现一次）：

```go
		if x.env.Control != nil {
			x.env.Control.SessionQueue(sid).Close()
		}
```

**Replace with**：

```go
		if x.control() != nil {
			x.control().SessionQueue(sid).Close()
		}
```



**Find**（恰好出现一次）：

```go
		Control:                x.env.Control,
```

**Replace with**：

```go
		Control:                x.control(),
```



它是谁，由一个小函数回答：

**Find**（恰好出现一次）：

```go
func (env *Environment) NewRunExecutor(surface string, opts RunExecutorOptions) turn.RunExecutor {
	return &runExecutor{env: env, surface: strings.TrimSpace(surface), opts: opts}
}
```

**Replace with**：

```go
func (env *Environment) NewRunExecutor(surface string, opts RunExecutorOptions) turn.RunExecutor {
	return &runExecutor{env: env, surface: strings.TrimSpace(surface), opts: opts}
}

// control is the controller the runs this executor starts register with: the
// surface's own when it brought one, the environment's otherwise.
func (x *runExecutor) control() *run.Controller {
	if x == nil {
		return nil
	}
	if x.opts.Control != nil {
		return x.opts.Control
	}
	if x.env == nil {
		return nil
	}
	return x.env.Control
}
```



`pkg/process/cron_service.go`，调度器服务记住它是怎么被启动的：

`pkg/process/cron_service.go`：

**Find**（恰好出现一次）：

```go
	mu        sync.Mutex
	sched     *turn.Scheduler
	stop      func()
	agentID   string
	lastSweep time.Time
}
```

**Replace with**：

```go
	mu        sync.Mutex
	sched     *turn.Scheduler
	stop      func()
	agentID   string
	lastSweep time.Time
	// turns and started are what Start was last handed: a switch of the
	// active primary agent rebinds the scheduler with the same turns.
	turns   ScheduledTurns
	started bool
}
```



新建，写入：

<!-- BEGIN FILE: pkg/process/cron_host.go -->
```go
package process

// Hosting the scheduler, for a surface that has no summary of the active
// primary agent of its own (plan 510). The web gateway reads the active agent
// from the configuration and calls Bind itself; the terminal runs as exactly
// the agent its runner is named for, and asks the service to start and to
// follow a switch.

import (
	"context"
	"fmt"
	"strings"
)

// Start points the scheduler at the primary agent this process runs as and
// starts it, stopping whatever was bound before, and hands it the surface's
// way of running a scheduled beat or a fire as a turn of its conversation. The
// turns are kept for Rebind, so a switch of the active agent rebinds the
// scheduler with the same ones.
func (c *CronService) Start(ctx context.Context, turns ScheduledTurns) error {
	if c == nil || c.store() == nil {
		return fmt.Errorf("cron: no runtime is bound")
	}
	agentID := ""
	if c.env.Runner != nil {
		agentID = strings.TrimSpace(c.env.Runner.AgentName)
	}
	if agentID == "" {
		return fmt.Errorf("cron: no primary agent is running in this process")
	}
	c.mu.Lock()
	c.turns = turns
	c.started = true
	c.mu.Unlock()
	c.Bind(ctx, agentID, turns)
	return nil
}

// Rebind points the scheduler at the primary agent that is active now, with
// the turns Start was handed. Standing work is tenant data, so this is what
// keeps a switched-away agent's tasks from firing against a runtime that now
// belongs to a different agent. A scheduler nobody started stays stopped.
func (c *CronService) Rebind(ctx context.Context) error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	turns, started := c.turns, c.started
	c.mu.Unlock()
	if !started {
		return nil
	}
	return c.Start(ctx, turns)
}
```
<!-- END FILE: pkg/process/cron_host.go -->


新建，写入：

<!-- BEGIN FILE: pkg/process/cron_host_test.go -->
```go
package process

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// Start binds the scheduler to the agent the process runs as, Rebind follows
// that agent when it changes, and a process that never started one, or that
// runs as nobody, gets no scheduler.
func TestStartBindsTheRunningAgentAndRebindFollowsIt(t *testing.T) {
	ctx := context.Background()
	db, err := state.OpenStateForTest(ctx, filepath.Join(t.TempDir(), "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	env := &Environment{SQL: db, Runner: &run.Runner{Deps: &run.Deps{AgentName: "main"}}}
	c := env.Cron()

	require.NoError(t, c.Start(ctx, ScheduledTurns{}))
	require.Equal(t, "main", c.AgentID(), "the scheduler runs for the agent the process runs as")
	t.Cleanup(c.Stop)

	env.Runner.AgentName = "review"
	require.NoError(t, c.Rebind(ctx))
	require.Equal(t, "review", c.AgentID(), "after a switch the scheduler runs for the new agent")

	// A scheduler nobody started is not started by a switch.
	never := (&Environment{SQL: db}).Cron()
	require.NoError(t, never.Rebind(ctx))
	require.Equal(t, "", never.AgentID())

	require.EqualError(t, (&Environment{SQL: db}).Cron().Start(ctx, ScheduledTurns{}), "cron: no primary agent is running in this process")
	require.EqualError(t, (&Environment{}).Cron().Start(ctx, ScheduledTurns{}), "cron: no runtime is bound")
	require.NoError(t, (*CronService)(nil).Rebind(ctx))
}

// The executor's controller is the environment's unless the surface brings
// its own: a surface that runs turns beside its foreground keeps them apart.
func TestTheExecutorRegistersRunWithTheControllerItIsGiven(t *testing.T) {
	shared := run.NewController()
	own := run.NewController()
	require.Equal(t, shared, (&runExecutor{env: &Environment{Control: shared}}).control())
	require.Equal(t, own, (&runExecutor{env: &Environment{Control: shared}, opts: RunExecutorOptions{Control: own}}).control())
	require.Nil(t, (&runExecutor{env: &Environment{}}).control())
	require.Nil(t, (*runExecutor)(nil).control())
}
```
<!-- END FILE: pkg/process/cron_host_test.go -->


还是引擎，换两个包。`/resume` 不列定时任务的对话（见“现状”），所以进得去那场对话的入口是一条新命令 `/tasks`：只列定时任务跑过的对话，最近的在前，选中就打开。

`pkg/state/session_store.go`，两处。多一张列表，和读它的函数：

`pkg/state/session_store.go`：

**Find**（恰好出现一次）：

```go
	 ORDER BY updated_at DESC, id ASC
	 LIMIT $3`,
	}
	listSessionsForProjectSQL = dbx.SQL{
```

**Replace with**：

```go
	 ORDER BY updated_at DESC, id ASC
	 LIMIT $3`,
	}
	listTaskSessionsSQL = dbx.SQL{
		SQLite: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
 FROM fb_sessions
 WHERE agent_id = ? AND source = ?
   AND ` + conversationHoldsAMessage + `
 ORDER BY updated_at DESC, id ASC
 LIMIT ?`,
		MySQL: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
 FROM fb_sessions
 WHERE agent_id = ? AND source = ?
   AND ` + conversationHoldsAMessage + `
 ORDER BY updated_at DESC, id ASC
 LIMIT ?`,
		Postgres: `SELECT id, title, updated_at, source, COALESCE(project_id, '')
 FROM fb_sessions
 WHERE agent_id = $1 AND source = $2
   AND ` + conversationHoldsAMessage + `
 ORDER BY updated_at DESC, id ASC
 LIMIT $3`,
	}
	listSessionsForProjectSQL = dbx.SQL{
```



**Find**（恰好出现一次）：

```go
	return out, rows.Err()
}

// conversationsMaxPageSize is the page ceiling the conversation drawer asks
```

**Replace with**：

```go
	return out, rows.Err()
}

// ListTaskSessionsRecent returns the conversations scheduled tasks ran in,
// newest first. They are in no other list — /resume's and the drawer's leave
// them out by design (decision D3) — so the terminal's /tasks reads this one:
// a fire is reached from its task's run record on the web, and from a
// terminal that hosts the scheduler through here (plan 510). Every project's
// fires are listed, because the scheduler hosts an agent's tasks rather than
// one project's; another primary agent's are not. A session with no message is
// not a conversation and is never listed: see conversationHoldsAMessage.
func (s *SessionStore) ListTaskSessionsRecent(ctx context.Context, limit int) ([]SessionSummary, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, listTaskSessionsSQL.For(dbx.DialectOf(s.db)), s.AgentID(), SessionSourceCron, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionSummary, 0, limit)
	for rows.Next() {
		var r SessionSummary
		if err := rows.Scan(&r.ID, &r.Title, &r.UpdatedAt, &r.Source, &r.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// conversationsMaxPageSize is the page ceiling the conversation drawer asks
```



`pkg/state/session_store_test.go`，文件末尾追加一条测试：

`pkg/state/session_store_test.go`：

**Find**（恰好出现一次）：

```go
		t.Fatalf("healed projection = %d tokens, want at most a third of the leaked %d", healedTokens, leakedTokens)
	}
}
```

**Replace with**：

```go
		t.Fatalf("healed projection = %d tokens, want at most a third of the leaked %d", healedTokens, leakedTokens)
	}
}

// TestListTaskSessionsRecentListsWhatTheOtherListsLeaveOut pins the list the
// terminal's /tasks reads (plan 510). A scheduled task's conversations are in
// no other list — /resume's and the drawer's leave them out by design
// (decision D3) — so this one lists exactly those: from every project the
// agent's tasks fire in, newest first, and never another agent's.
func TestListTaskSessionsRecentListsWhatTheOtherListsLeaveOut(t *testing.T) {
	ctx := context.Background()
	db := openStateDB(t)
	store := NewSessionStore(db, "main")
	projects := NewProjectStore(db, "main")
	first, err := projects.Create(ctx, CreateProjectInput{Name: "first", Root: "/tmp/first"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := projects.Create(ctx, CreateProjectInput{Name: "second", Root: "/tmp/second"})
	if err != nil {
		t.Fatal(err)
	}
	touch := func(id string, at int64) {
		t.Helper()
		if _, err := db.Exec(dbx.Rebind(dbx.DialectOf(db), "UPDATE fb_sessions SET updated_at = ? WHERE id = ?"), at, id); err != nil {
			t.Fatal(err)
		}
	}
	// A conversation a scheduled task ran in: the task purpose, the project
	// the task fires in, a message, and the moment it was last active.
	fire := func(id, title string, project *Project, at int64) {
		t.Helper()
		if err := store.EnsureAt(ctx, id, title, SessionBirth{Source: SessionSourceCron, ProjectID: project.ID}); err != nil {
			t.Fatal(err)
		}
		if err := projects.BindSession(ctx, id, project.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Append(ctx, id, "user", "run the tests"); err != nil {
			t.Fatal(err)
		}
		touch(id, at)
	}
	fire("fire-old", "lint 09:00", &first, 100)
	fire("fire-middle", "deploy notes", &second, 200)
	fire("fire-new", "lint 10:00", &first, 300)
	// Left out, however new: an ordinary conversation of the same project, a
	// fire that never said anything, and another primary agent's fire.
	if err := store.Ensure(ctx, "talk", "an ordinary conversation"); err != nil {
		t.Fatal(err)
	}
	if err := projects.BindSession(ctx, "talk", first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(ctx, "talk", "user", "hello"); err != nil {
		t.Fatal(err)
	}
	touch("talk", 400)
	if err := store.EnsureAt(ctx, "quiet-fire", "quiet-fire", SessionBirth{Source: SessionSourceCron, ProjectID: first.ID}); err != nil {
		t.Fatal(err)
	}
	touch("quiet-fire", 500)
	theirs := NewSessionStore(db, "other")
	if err := theirs.EnsureAt(ctx, "their-fire", "their task", SessionBirth{Source: SessionSourceCron}); err != nil {
		t.Fatal(err)
	}
	if _, err := theirs.Append(ctx, "their-fire", "user", "hello"); err != nil {
		t.Fatal(err)
	}
	touch("their-fire", 600)

	fires, err := store.ListTaskSessionsRecent(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(fires))
	for _, row := range fires {
		if row.Source != SessionSourceCron {
			t.Fatalf("listed %q, which is not a scheduled task's conversation", row.ID)
		}
		ids = append(ids, row.ID)
	}
	if want := []string{"fire-new", "fire-middle", "fire-old"}; !slices.Equal(ids, want) {
		t.Fatalf("task conversations = %v, want %v, newest first", ids, want)
	}
	if fires[0].ProjectID != first.ID || fires[1].ProjectID != second.ID {
		t.Fatalf("a task's conversation lost its project: %q / %q", fires[0].ProjectID, fires[1].ProjectID)
	}

	// The limit is a row count on this list alone.
	short, err := store.ListTaskSessionsRecent(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(short) != 2 || short[0].ID != "fire-new" || short[1].ID != "fire-middle" {
		t.Fatalf("two task conversations = %+v", short)
	}

	// The reason this list exists: the ordinary list still leaves them out.
	recent, err := store.ListSessionsRecent(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 1 || recent[0].ID != "talk" {
		t.Fatalf("/resume's list = %+v, want only the ordinary conversation", recent)
	}
}
```



`pkg/turn/model.go`，命令引擎依赖的会话存储契约多一个方法：

`pkg/turn/model.go`：

**Find**（恰好出现一次）：

```go
	ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]state.SessionSummary, error)
```

**Replace with**：

```go
	ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]state.SessionSummary, error)
	// ListTaskSessionsRecent returns the conversations scheduled tasks ran
	// in, newest first — the ones every other list leaves out.
	ListTaskSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error)
```



`pkg/turn/slash.go`，命令表多一条，归到会话一类：

`pkg/turn/slash.go`：

**Find**（恰好出现一次）：

```go
	{Name: "subagents", Description: "open one of this chat's subagent sessions", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
```

**Replace with**：

```go
	{Name: "subagents", Description: "open one of this chat's subagent sessions", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewGlobal},
	{Name: "tasks", Description: "open the conversation a scheduled task ran in", AllowedSurfaces: []Surface{SurfaceTUI}, SupportsInlineArgs: false, Visibility: VisibilityPublic, SubagentView: SubagentViewHidden},
```



**Find**（恰好出现一次）：

```go
	case "new", "resume", "fork", "rename", "migrate", "exit", "rewind":
```

**Replace with**：

```go
	case "new", "resume", "fork", "rename", "migrate", "exit", "rewind", "tasks":
```



`pkg/turn/executor.go`，四处：

`pkg/turn/executor.go`：

**Find**（恰好出现一次）：

```go
	case "subagents":
		return execSubagents(ctx)
```

**Replace with**：

```go
	case "subagents":
		return execSubagents(ctx)
	case "tasks":
		return execTasks(ctx)
```



**Find**（恰好出现一次）：

```go
// sessionPickerItem is a conversation as a picker lists it: when it was last
```

**Replace with**：

```go
// execTasks is /tasks: the conversations scheduled tasks ran in, newest first,
// as a choice of which to open. They are in no other list — /resume leaves a
// scheduled task's conversations out by design — so this is the terminal's
// way in: to read what a task did, or to answer a gate it stopped on. The
// newest is the first row, and the picker opens on it: the conversation the
// notice beside the conversation on screen just spoke of.
func execTasks(ctx Context) Result {
	if ctx.Sessions == nil {
		return Result{Handled: true, Reply: "Scheduled tasks cannot be opened here."}
	}
	fires, err := ctx.Sessions.ListTaskSessionsRecent(ctx.commandContext(), 50)
	if err != nil {
		return Result{Handled: true, Reply: "Could not list the scheduled tasks' conversations: " + err.Error()}
	}
	if len(fires) == 0 {
		return Result{Handled: true, Reply: "No scheduled task has run yet."}
	}
	items := make([]PickerItem, len(fires))
	for i, fire := range fires {
		items[i] = sessionPickerItem(fire)
	}
	return Result{Handled: true, Picker: &Picker{Command: "tasks", Title: "Scheduled tasks", Hint: "Open one to read what it did", Items: items}}
}

// sessionPickerItem is a conversation as a picker lists it: when it was last
```



**Find**（恰好出现一次）：

```go
// chooseSession moves to the conversation picked from /resume or /subagents.
```

**Replace with**：

```go
// chooseSession moves to the conversation picked from /resume, /subagents or
// /tasks.
```



**Find**（恰好出现一次）：

```go
	case "subagents", "resume":
		return chooseSession(ctx, value)
```

**Replace with**：

```go
	case "subagents", "resume", "tasks":
		return chooseSession(ctx, value)
```



`pkg/turn/executor_test.go`，两处：

`pkg/turn/executor_test.go`：

**Find**（恰好出现一次）：

```go
func (f *fakeNewSessionStore) ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]state.SessionSummary, error) {
	return nil, nil
}
```

**Replace with**：

```go
func (f *fakeNewSessionStore) ListChildSessionsRecent(ctx context.Context, parentSessionID string, limit int) ([]state.SessionSummary, error) {
	return nil, nil
}

func (f *fakeNewSessionStore) ListTaskSessionsRecent(ctx context.Context, limit int) ([]state.SessionSummary, error) {
	return nil, nil
}
```



**Find**（恰好出现一次）：

```go
	own := Choose(ctx, SlashChoice{Command: "resume", Value: "mine"})
	require.True(t, own.SessionSwitched)
	require.Equal(t, "mine", own.SessionID)
}
```

**Replace with**：

```go
	own := Choose(ctx, SlashChoice{Command: "resume", Value: "mine"})
	require.True(t, own.SessionSwitched)
	require.Equal(t, "mine", own.SessionID)
}

// taskSessions is a session store with the conversations two scheduled tasks
// ran in, newest first, the way the store lists them.
type taskSessions struct{ fakeNewSessionStore }

func (taskSessions) ListTaskSessionsRecent(context.Context, int) ([]state.SessionSummary, error) {
	return []state.SessionSummary{
		{ID: "fire-new", Title: "lint 10:00", UpdatedAt: 300, Source: state.SessionSourceCron},
		{ID: "fire-old", Title: "lint 09:00", UpdatedAt: 100, Source: state.SessionSourceCron},
	}, nil
}

// /tasks offers the conversations scheduled tasks ran in — the ones /resume
// leaves out by design — and a pick opens one: the terminal's way to what a
// task did, and to a gate it stopped on (plan 510). The web reaches the same
// conversations from its task page, so /tasks is not a command there.
func TestTasksOffersTheConversationsScheduledTasksRanIn(t *testing.T) {
	ctx := Context{Surface: SurfaceTUI, SessionID: "here", Sessions: &taskSessions{}}
	res := Execute(ctx, "/tasks")
	require.True(t, res.Handled)
	require.NotNil(t, res.Picker)
	require.Equal(t, "tasks", res.Picker.Command)
	require.Len(t, res.Picker.Items, 2)
	require.Equal(t, "fire-new", res.Picker.Items[0].Value, "the newest fire is the row the picker opens on")
	require.Equal(t, "lint 10:00", res.Picker.Items[0].Label)

	moved := Choose(ctx, SlashChoice{Command: "tasks", Value: "fire-new"})
	require.True(t, moved.SessionSwitched)
	require.Equal(t, "fire-new", moved.SessionID)

	// An argument names no fire: the choice is the picker's.
	refused := Execute(ctx, "/tasks fire-old")
	require.Equal(t, "/tasks does not accept inline arguments. Type just /tasks.", refused.Reply)

	// Nothing has run: one sentence, and no picker.
	none := Execute(Context{Surface: SurfaceTUI, Sessions: &fakeNewSessionStore{}}, "/tasks")
	require.True(t, none.Handled)
	require.Nil(t, none.Picker)
	require.Equal(t, "No scheduled task has run yet.", none.Reply)

	web := Execute(Context{Surface: SurfaceWebChat, Sessions: &taskSessions{}}, "/tasks")
	require.False(t, web.Handled)
	require.Nil(t, web.Picker)
}
```



`pkg/turn/slash_test.go`，两处：

`pkg/turn/slash_test.go`：

**Find**（恰好出现一次）：

```go
		"agent":  SubagentViewHidden,
```

**Replace with**：

```go
		"agent":  SubagentViewHidden,
		"tasks":  SubagentViewHidden,
```



**Find**（恰好出现一次）：

```go
for _, hidden := range []string{"new", "resume", "fork", "rename", "init", "clear", "plan", "agent", "model", "goal", "compact"} {
```

**Replace with**：

```go
for _, hidden := range []string{"new", "resume", "fork", "rename", "init", "clear", "plan", "agent", "tasks", "model", "goal", "compact"} {
```



**Verify**：

```bash
gofmt -l pkg/process pkg/state pkg/turn
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process ./pkg/state ./pkg/turn
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestStartBindsTheRunningAgent|TestTheExecutorRegistersRunWithTheControllerItIsGiven' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn -count=1 -run 'TestListTaskSessionsRecent|TestTasksOffersTheConversations|TestEveryBuiltinCommandHasASubagentViewScope|TestSubagentViewHidesConversationCommands' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state ./pkg/turn -count=1
```

- 第一条无输出；第二条 exit 0；第三条 2 条 `--- PASS` 加一行 `ok`；第四条 4 条 `--- PASS` 加两行 `ok`；最后一条两行 `ok`。

### Step 2: 编辑器窗口承载调度器

`pkg/appserver/appserver.go`：

`pkg/appserver/appserver.go`：

**Find**（恰好出现一次）：

```go
// terminal replica kind (this process forwards nothing), and no standing work
// (no cron scheduler ever starts here).
```

**Replace with**：

```go
// terminal replica kind (this process forwards nothing), and standing work on
// (plan 510): the window hosts the active agent's scheduled tasks while it is
// open, and leaves to the network gateway a job that posts its answer to a
// channel, because a window hosts no channels.
```



**Find**（恰好出现一次）：

```go
		EnableStandingWork: false,
```

**Replace with**：

```go
		EnableStandingWork: true,
```



钉着旧行为的那条测试改写成钉着新行为，`pkg/appserver/appserver_test.go`，四处：

`pkg/appserver/appserver_test.go`：

**Find**（恰好出现一次）：

```go
// TestBuildServesTheRESTAPIWithoutCron is the assembly check: the same core the
// gateway builds serves projects here, registered as a terminal replica with no
// address, and never starts the cron scheduler.
func TestBuildServesTheRESTAPIWithoutCron(t *testing.T) {
```

**Replace with**：

```go
// TestBuildServesTheRESTAPIAndHostsTheScheduler is the assembly check: the same
// core the gateway builds serves projects here, registered as a terminal replica
// with no address, and runs the active agent's scheduled tasks while the window
// is open — following a switch, and stopping with the process (plan 510).
func TestBuildServesTheRESTAPIAndHostsTheScheduler(t *testing.T) {
```



**Find**（恰好出现一次）：

```go
	if got := core.Env.Cron().AgentID(); got != "" {
		t.Fatalf("cron agent = %q, want none bound", got)
	}
```

**Replace with**：

```go
	if got := core.Env.Cron().AgentID(); got != "main" {
		t.Fatalf("cron agent = %q, want main: the window hosts the active agent's scheduled tasks", got)
	}
```



**Find**（恰好出现一次）：

```go
	if got := core.Env.Cron().AgentID(); got != "" {
		t.Fatalf("cron agent after a switch = %q, want none bound", got)
	}
```

**Replace with**：

```go
	if got := core.Env.Cron().AgentID(); got != "review" {
		t.Fatalf("cron agent after a switch = %q, want review", got)
	}
```



**Find**（恰好出现一次）：

```go
	if kind != "tui" || addr != "" {
		t.Fatalf("replica kind=%q addr=%q, want tui and empty", kind, addr)
	}
}
```

**Replace with**：

```go
	if kind != "tui" || addr != "" {
		t.Fatalf("replica kind=%q addr=%q, want tui and empty", kind, addr)
	}
	// Closing the process is what stops it. The jobs stay on disk for the
	// next process that hosts them.
	core.Close()
	if got := core.Env.Cron().AgentID(); got != "" {
		t.Fatalf("cron agent after Close = %q, want none bound", got)
	}
}
```



网关里两处注释说的是过去，`pkg/gateway/serve_run.go` 和 `pkg/gateway/server.go`：

`pkg/gateway/serve_run.go`：

**Find**（恰好出现一次）：

```go
	// EnableStandingWork binds the cron/heartbeat scheduler at startup and
	// on a primary-agent switch. A per-window surface runs none.
```

**Replace with**：

```go
	// EnableStandingWork binds the cron/heartbeat scheduler at startup and
	// on a primary-agent switch. The network gateway and an editor window set
	// it; the terminal hosts the scheduler through the engine's CronService.
```



`pkg/gateway/server.go`：

**Find**（恰好出现一次）：

```go
	// enableStandingWork gates the cron/heartbeat scheduler binding at
	// startup (AttachREST) and on a primary-agent switch. The per-window app
	// server runs none; only the network gateway schedules standing work.
```

**Replace with**：

```go
	// enableStandingWork gates the cron/heartbeat scheduler binding at
	// startup (AttachREST) and on a primary-agent switch. The network gateway
	// and the per-window app server both set it (plan 510).
```



**Verify**：

```bash
gofmt -l pkg/appserver pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver -count=1 -run 'TestBuildServesTheRESTAPIAndHostsTheScheduler' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver ./pkg/gateway -count=1
```

- 第一条无输出；第二条一条 `--- PASS` 加一行 `ok`；第三行两行 `ok`。

### Step 3: 终端承载调度器

新建，写入：

<!-- BEGIN FILE: pkg/tui/standing_work.go -->
```go
package tui

// Standing work in the terminal: the scheduled tasks of the active primary
// agent, hosted by this process while it is open (plan 510).
//
// The scheduler and the turn a fire runs are the engine's (pkg/process:
// CronService, StartDetachedTurn). What the terminal adds is one thing — a
// turn runtime of its own for them. The foreground runtime is built for one
// turn at a time: its run controller answers "the current run" with the first
// live run it holds, its executor reports every run's start to whichever turn
// is on screen, and its approval hooks ask in the conversation on screen. A
// scheduled turn that went through it would answer to the wrong conversation.
// So scheduled turns run on a second turn service with a controller of its
// own, and the foreground hears of them only through the notices below.
//
// A scheduled turn here is nobody's to interrupt, so a gate it raises is not
// asked where it stands: the run parks, and the person is told where to
// answer. Opening the task's conversation asks (parked_approval.go rebuilds
// the gate from the store), and the answer resumes the turn there, as a
// resumed turn of any other conversation. That conversation is reached
// through /tasks and through nothing else in the terminal: /resume leaves a
// scheduled task's conversations out by design (decision D3). Heartbeats are
// not hosted here at all: a beat runs back into a conversation the person may
// be looking at.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/memory"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// standingWork is the terminal's second turn runtime, and what it says about
// the turns it runs.
type standingWork struct {
	session  *ChatSession
	core     *turn.Service
	control  *run.Controller
	runSvc   *state.RunStore
	sessions *state.SessionStore
}

// newStandingWork builds the runtime scheduled turns run on. Nothing starts
// here: it has no hook of the foreground's — nothing releases a turn input
// queue, nothing reports a run's start to the screen.
func newStandingWork(s *ChatSession) *standingWork {
	w := &standingWork{session: s, control: run.NewController(), runSvc: s.runSvc(), sessions: s.sessStore()}
	w.core = turn.New(
		turn.WithSessionStore(w.sessions),
		// The same adoption the foreground makes before each of its turns (plan 187).
		turn.WithConfigSync(s.Env.SyncConfigFromDB),
		turn.WithRunEventStore(w.runSvc),
		turn.WithSessionSource(memory.SessionSourceTUI),
		turn.WithRunExecutor(s.Env.NewRunExecutor(memory.SessionSourceTUI, process.RunExecutorOptions{
			PreviewMax: 4096,
			Control:    w.control,
		})),
		// A batch task's execution is admitted and settled by the engine, as it
		// is on every other door into a batch conversation. The terminal needs
		// no notification of its end.
		turn.WithBatchTasks(state.NewProjectStore(s.Env.SQL, s.Env.Deps.AgentName), w.sessions, nil),
	)
	return w
}

// hostStandingWork starts hosting the active primary agent's scheduled tasks.
// It is the terminal's share of "the process runs them while it is open":
// closing the environment stops the scheduler, and the jobs stay on disk for
// whichever process binds them next. A terminal that cannot host them is
// still a terminal, so a failure is reported and not returned.
func (s *ChatSession) hostStandingWork(ctx context.Context) {
	if s == nil || s.Env == nil {
		return
	}
	s.standing = newStandingWork(s)
	if err := s.Env.Cron().Start(ctx, process.ScheduledTurns{StartFire: s.standing.startFire}); err != nil {
		telemetry.Emit(ctx, slog.LevelWarn, "log", "scheduled tasks are not hosted in this terminal",
			slog.String("agent", strings.TrimSpace(s.Env.Deps.AgentName)), slog.Any("err", err))
	}
}

// rebindStandingWork follows the active primary agent after a switch: the
// previous agent's tasks stop before the new agent's start.
func (s *ChatSession) rebindStandingWork(ctx context.Context) {
	if s == nil || s.standing == nil || s.Env == nil {
		return
	}
	if err := s.Env.Cron().Rebind(ctx); err != nil {
		telemetry.Emit(ctx, slog.LevelWarn, "log", "scheduled tasks are not hosted after the switch",
			slog.String("agent", strings.TrimSpace(s.Env.Deps.AgentName)), slog.Any("err", err))
	}
}

// startFire opens one fire of a scheduled task as a conversation of its own
// and starts its turn. It returns once the run has started; how the fire ends
// is read back by the scheduler from the conversation's log.
func (w *standingWork) startFire(ctx context.Context, fire turn.CronFire) error {
	if w == nil {
		return fmt.Errorf("cron: no turn runtime")
	}
	if err := w.session.Env.Cron().OpenFire(ctx, fire); err != nil {
		return err
	}
	_, err := process.StartDetachedTurn(ctx, w.host(fire.Title), process.DetachedTurn{
		SessionID:    fire.SessionID,
		Prompt:       fire.Job.Prompt,
		Trigger:      "cron",
		Origin:       turn.Origin{Surface: turn.SurfaceChannel, ChannelID: "cron"},
		PromptOrigin: state.MessageOriginCron,
	})
	return err
}

// host is the terminal's bookkeeping around one scheduled turn: the
// conversation's own log, a park in place of every question, and a notice for
// the person beside the conversation on screen.
func (w *standingWork) host(title string) process.DetachedTurnHost {
	return process.DetachedTurnHost{
		Core:     w.core,
		RunRT:    w.runSvc,
		Sessions: w.sessions,
		// SurfaceChannel names the terminal in what a finished turn hands back.
		SurfaceChannel: "tui",
		Publish: func(ctx context.Context, sessionID, runID, eventType string, payload any) error {
			return w.publish(ctx, title, sessionID, runID, eventType, payload)
		},
		WithApprovalHooks: w.handedBack,
		Park: func(ctx context.Context, sessionID, runID string, gate *tool.RequiresActionError) {
			w.park(ctx, title, sessionID, runID, gate)
		},
		PersistCancelled: w.persistCancelled,
		FinishRun:        w.finishRun,
		FinishSuccessful: w.finishSuccessful,
	}
}

// publish records one lifecycle transition of a scheduled turn on its
// conversation's log — the log the web page and a later /tasks both read,
// and the one the scheduler settles the fire from — and tells the person what
// is going on beside the conversation on screen.
func (w *standingWork) publish(ctx context.Context, title, sessionID, runID, eventType string, payload any) error {
	s := w.session
	// Every way a run ends carries its checklist facts and the files it
	// delivered, as the terminal's own endings do.
	switch ending := payload.(type) {
	case event.TurnCompletedPayload:
		ending.RunPlanFacts = s.runPlanFacts(ctx, runID)
		ending.RunArtifacts = s.runArtifacts(ctx, runID)
		payload = ending
	case event.TurnCancelledPayload:
		ending.RunPlanFacts = s.runPlanFacts(ctx, runID)
		ending.RunArtifacts = s.runArtifacts(ctx, runID)
		payload = ending
	case event.TurnErrorPayload:
		ending.RunPlanFacts = s.runPlanFacts(ctx, runID)
		ending.RunArtifacts = s.runArtifacts(ctx, runID)
		payload = ending
	}
	evt := event.NewRunEvent("", runID, strings.TrimSpace(sessionID), eventType, payload, time.Now())
	if w.runSvc != nil {
		_, _, err := w.runSvc.AppendSessionEventOnce(ctx, state.SessionEvent{
			ID: evt.ID, RunID: evt.RunID, SessionID: evt.SessionID, Type: evt.Type,
			Payload: append(json.RawMessage(nil), evt.Payload...), CreatedAt: evt.CreatedAt,
		})
		// A conversation that has not started has no history for the event to
		// belong to; there is nothing to record it against.
		if err != nil && !errors.Is(err, state.ErrSessionNotStarted) {
			return err
		}
	}
	w.note(ctx, standingNotice(eventType, title))
	return nil
}

// standingName is how a notice names a scheduled turn's conversation.
func standingName(title string) string {
	name := "Scheduled task"
	if titled := strings.TrimSpace(title); titled != "" {
		name += " “" + titled + "”"
	}
	return name
}

// standingNotice is what the person is told about one transition of a
// scheduled turn, and each sentence says where its conversation is opened
// from. A transition that is not one of these four says nothing.
func standingNotice(eventType, title string) string {
	name := standingName(title)
	switch eventType {
	case event.RunEventTurnStarted:
		return name + " started. It runs in a conversation of its own, which /tasks opens."
	case event.RunEventTurnCompleted:
		return name + " finished. /tasks opens its conversation."
	case event.RunEventTurnError:
		return name + " failed. /tasks opens its conversation."
	case event.RunEventTurnCancelled:
		return name + " was stopped. /tasks opens its conversation."
	}
	return ""
}

// standingWaitingNotice is what the person is told when a scheduled turn
// stops on a gate.
func standingWaitingNotice(title string) string {
	return standingName(title) + " is waiting for your approval. /tasks opens its conversation and asks."
}

// note puts one line for the person beside whichever conversation is on
// screen. It is a system frame: shown, never written to a transcript.
func (w *standingWork) note(_ context.Context, text string) {
	if w == nil || strings.TrimSpace(text) == "" {
		return
	}
	w.session.notifyUI(NewMessageMsg{Msg: Message{
		Kind:      MsgKindSystem,
		Content:   text,
		Timestamp: time.Now(),
	}})
}

// handedBack replaces the foreground's approval seams for one scheduled turn
// with ones that hand every gate back, and records a tool step without
// drawing it into the conversation on screen.
//
// Handing a gate back is what parks the run: the turn unwinds on it and park
// records the wait. The seams ride on the run's context because they win over
// a registry's, and the base runner's registry holds the foreground's — the
// ones that ask in the conversation on screen.
func (w *standingWork) handedBack(ctx context.Context, _, _ string) context.Context {
	ctx = tool.WithInlineApprovalHook(ctx, handBack)
	ctx = tool.WithSubagentApprovalHook(ctx, handBack)
	ctx = tool.WithStepHook(ctx, w.recordStep)
	return ctx
}

// handBack gives a gate back unanswered, for the unwind that parks its run.
func handBack(_ context.Context, rae *tool.RequiresActionError) (context.Context, error) {
	return nil, rae
}

// recordStep files a tool step's canonical events on the conversation's log,
// so a resume and the web page draw the same cards for a scheduled turn as
// for any other. Nothing is drawn live: the conversation is not on screen.
func (w *standingWork) recordStep(ctx context.Context, step tool.StepEvent) {
	if w == nil || w.runSvc == nil {
		return
	}
	sessionID := strings.TrimSpace(tool.ConversationSessionIDFromContext(ctx))
	if sessionID == "" {
		return
	}
	for _, canonical := range turn.CanonicalEventsFromStep(ctx, sessionID, strings.TrimSpace(tool.RunIDFromContext(ctx)), "tui", step) {
		if event.IsPushOnlyStreamEvent(canonical.Type) {
			continue
		}
		_, _, _ = w.runSvc.AppendSessionEventOnce(ctx, state.SessionEvent{
			ID: canonical.ID, RunID: canonical.RunID, SessionID: canonical.SessionID, Type: canonical.Type,
			Payload: append(json.RawMessage(nil), canonical.Payload...), CreatedAt: canonical.CreatedAt,
		})
	}
}

// park leaves a scheduled turn that stopped on a gate waiting in its
// conversation, and says where to answer. Nothing is refused: the run is
// parked, not ended, and resumes when the person answers.
func (w *standingWork) park(ctx context.Context, title, sessionID, runID string, gate *tool.RequiresActionError) {
	if w == nil {
		return
	}
	if w.runSvc != nil {
		input, _ := json.Marshal(gate.ToolInput)
		_ = w.runSvc.SetWaitingAction(ctx, runID, state.Wait{
			RunID:           runID,
			ActionID:        gate.ActionID,
			ToolName:        gate.ToolName,
			ToolInputJSON:   string(input),
			SessionSnapshot: append([]llm.Message(nil), gate.SessionSnapshot...),
			AgentID:         gate.AgentID,
			SubagentType:    gate.SubagentType,
			SubagentRunID:   strings.TrimSpace(gate.RunID),
		})
	}
	// Parked, not running: nothing of the previous agent's is in use while it
	// waits, and the foreground takes the run over when it is answered.
	w.control.WaitApproval(runID)
	w.note(ctx, standingWaitingNotice(title))
}

// release lets go of a parked run. The foreground resumes it from here on,
// and a controller of this runtime's must not go on counting it.
func (w *standingWork) release(runID string) {
	if w == nil || w.control == nil {
		return
	}
	w.control.Finish(runID)
}

// persistCancelled writes what a stopped or failed scheduled turn completed,
// so it is not lost from the transcript.
func (w *standingWork) persistCancelled(sessionID, runID string, end turn.RunEnd, capture *run.PartialSessionCapture, _ *turn.StreamPartial) {
	var captured []llm.Message
	if capture != nil {
		captured = capture.Snapshot()
	}
	turn.PersistCancelledTurn(context.Background(), w.sessions, turn.CancelledTurn{
		SessionID: sessionID,
		RunID:     runID,
		End:       end,
		Captured:  captured,
		OnRepairError: func(err error) {
			telemetry.Emit(context.Background(), slog.LevelError, "log", "stopped scheduled turn: dangling tool_calls repair failed",
				slog.String("session", sessionID), slog.Any("err", err))
		},
	})
}

// finishRun closes the run with how it ended. A run the executor already
// settled is refused by the status rule; that refusal is the mechanism
// working.
func (w *standingWork) finishRun(ctx context.Context, _, runID string, status state.RunStatus) {
	if w.runSvc != nil {
		_ = w.runSvc.SetStatus(ctx, runID, status)
	}
}

// finishSuccessful files a scheduled turn's answer in its conversation, as
// the web files its own.
func (w *standingWork) finishSuccessful(ctx context.Context, end process.DetachedTurnEnd) {
	model := ""
	if runner := w.session.Env.RunnerForSession(ctx, end.SessionID); runner != nil {
		_, model = run.PrimaryModelForSession(runner, w.sessions, end.SessionID)
	}
	turn.PersistAssistantTurn(ctx, w.sessions, turn.AssistantTurn{
		SessionID: end.SessionID,
		RunID:     end.RunID,
		Result:    end.AssistantResult,
		Text:      end.AssistantText,
		Model:     model,
		End:       turn.RunEnd{StartedAt: end.RunStartedAt, FinishedAt: end.RunFinishedAt, Worked: time.Duration(end.WorkedMs) * time.Millisecond},
	})
}

// cancelConversation stops the scheduled turn of sessionID, running or
// waiting on a gate. The foreground's cancel finds nothing for it — the turn
// is registered with this runtime's controller, not the foreground's — so
// cancelConversation hands the conversation over here. A parked one has no
// executor: its ending is published here, because the turn that parked it
// has already returned, and the scheduler settles the fire from that ending.
func (w *standingWork) cancelConversation(ctx context.Context, sessionID string) bool {
	if w == nil || w.runSvc == nil {
		return false
	}
	runID, phase, ok := w.control.Find(sessionID)
	if !ok {
		return false
	}
	if phase != run.Waiting {
		return w.control.Cancel(runID, context.Canceled)
	}
	if !run.AbandonParkedRun(ctx, w.control, w.runSvc, runID) {
		return false
	}
	_ = w.publish(ctx, "", sessionID, runID, event.RunEventTurnCancelled, event.TurnCancelledPayload{Message: "cancelled"})
	return true
}
```
<!-- END FILE: pkg/tui/standing_work.go -->


新建，写入：

<!-- BEGIN FILE: pkg/tui/standing_work_test.go -->
```go
package tui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/process"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// standingSessionForTest is a terminal session over a store in a temporary
// home, with its scheduled-task runtime built and not started.
func standingSessionForTest(t *testing.T) (*ChatSession, *standingWork, *state.RunStore, *state.SessionStore) {
	t.Helper()
	home := t.TempDir()
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	runStore := &state.RunStore{DB: db, Owner: "tui-standing-test"}
	sessions := state.NewSessionStore(db, "main")
	env := &process.Environment{Root: home, SQL: db, Control: run.NewController(), Runner: &run.Runner{Deps: &run.Deps{AgentName: "main"}},
		Deps: &run.Deps{Home: home, AgentName: "main", SessionStore: sessions, RunRT: runStore, Actions: &state.ActionService{DB: db}}}
	s := &ChatSession{Env: env, tuiControl: env.Control}
	s.standing = newStandingWork(s)
	return s, s.standing, runStore, sessions
}

// The scheduled-task runtime keeps a controller of its own, starts for the
// agent the process runs as, and follows a switch of the active agent.
func TestStandingWorkRunsApartFromTheForegroundAndFollowsTheActiveAgent(t *testing.T) {
	ctx := context.Background()
	s, w, _, _ := standingSessionForTest(t)
	require.True(t, w.control != s.Env.Control, "the foreground's controller answers 'the current run' with the first live run it holds")

	s.hostStandingWork(ctx)
	c := s.Env.Cron()
	t.Cleanup(c.Stop)
	require.Equal(t, "main", c.AgentID(), "the scheduler runs for the agent the process runs as")
	require.True(t, s.standing.control != s.Env.Control)

	s.Env.Runner.AgentName = "review"
	s.rebindStandingWork(ctx)
	require.Equal(t, "review", c.AgentID(), "after a switch the scheduler runs for the new agent")

	// A terminal that never hosted standing work has nothing to rebind.
	(&ChatSession{Env: &process.Environment{}}).rebindStandingWork(ctx)
	require.Equal(t, "", (&process.Environment{}).Cron().AgentID())
}

// A fire the terminal cannot open starts nothing: no run is left behind for
// a fire that was refused.
func TestAFireTheTerminalCannotOpenStartsNothing(t *testing.T) {
	ctx := context.Background()
	s, w, runStore, _ := standingSessionForTest(t)
	s.hostStandingWork(ctx)
	t.Cleanup(s.Env.Cron().Stop)

	err := w.startFire(ctx, turn.CronFire{SessionID: "cron-1", Title: "lint", Job: state.CronJob{ID: "cron-a", Ag: "main", Prompt: "run make test"}})
	require.EqualError(t, err, "cron: job has no project")
	id, err := runStore.FirstPrimaryRunID(ctx, "cron-1")
	require.NoError(t, err)
	require.Equal(t, "", id)
	require.EqualError(t, (*standingWork)(nil).startFire(ctx, turn.CronFire{}), "cron: no turn runtime")
}

// A scheduled turn's life is written to its own conversation's log, and said
// once beside whichever conversation is on screen.
func TestAScheduledTurnIsRecordedAndAnnounced(t *testing.T) {
	ctx := context.Background()
	s, w, runStore, sessions := standingSessionForTest(t)
	require.NoError(t, sessions.Ensure(ctx, "cron-1", "lint 2026-12-13 09:00"))
	var mu sync.Mutex
	var shown []Message
	s.tuiMu.Lock()
	s.uiNotify = func(msg any) {
		if note, ok := msg.(NewMessageMsg); ok {
			mu.Lock()
			shown = append(shown, note.Msg)
			mu.Unlock()
		}
	}
	s.tuiMu.Unlock()
	t.Cleanup(s.stopUINotificationDispatcher)

	// A scheduled turn's run exists before its first transition is recorded.
	run, err := runStore.CreateRun(ctx, "cron-1", "run make test")
	require.NoError(t, err)
	require.NoError(t, w.host("lint 2026-12-13 09:00").Publish(ctx, "cron-1", run.ID, event.RunEventTurnStarted, event.TurnStartedPayload{}))
	recorded, err := runStore.ListSessionEventsOfType(ctx, "cron-1", event.RunEventTurnStarted, 10)
	require.NoError(t, err)
	require.Len(t, recorded, 1, "the transition belongs to the fire's own conversation")
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(shown) == 1 && shown[0].Kind == MsgKindSystem && strings.Contains(shown[0].Content, "Scheduled task “lint 2026-12-13 09:00” started")
	}, 5*time.Second, 10*time.Millisecond)

	// A transition that has no sentence is still recorded, and says nothing.
	mu.Lock()
	shown = nil
	mu.Unlock()
	require.Equal(t, "", standingNotice(event.RunEventToolStarted, "lint"))
	require.NoError(t, w.host("lint").Publish(ctx, "cron-1", run.ID, event.RunEventToolStarted, event.ToolCallStartedPayload{}))
	steps, err := runStore.ListSessionEventsOfType(ctx, "cron-1", event.RunEventToolStarted, 10)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, shown, "nothing is said for a transition that has no sentence")
}

// A gate in a scheduled turn is handed back, never asked in the conversation
// on screen: the turn unwinds on it, and what parks the run records the wait
// and says where to answer. Nothing is refused.
func TestAGateInAScheduledTurnParksAndSaysWhereToAnswer(t *testing.T) {
	ctx := context.Background()
	s, w, runStore, sessions := standingSessionForTest(t)
	require.NoError(t, sessions.Ensure(ctx, "cron-1", "lint 2026-12-13 09:00"))
	created, err := runStore.CreateRun(ctx, "cron-1", "run make test")
	require.NoError(t, err)
	pending, err := s.actionSvc().CreatePending(ctx, "cron-1", "Bash", map[string]any{"command": "make test"})
	require.NoError(t, err)
	shown := captureNotices(t, s)
	rae := &tool.RequiresActionError{ActionID: pending.ID, ToolName: "Bash", RunID: created.ID, ToolInput: map[string]any{"command": "make test"}}

	// The seams on the run's context hand a gate back; they never reach the foreground's.
	seams := w.handedBack(ctx, "cron-1", created.ID)
	handed, err := tool.InlineApprovalHookFromContext(seams, nil)(ctx, rae)
	require.Nil(t, handed)
	require.ErrorIs(t, err, rae)
	handed, err = tool.SubagentApprovalHookFromContext(seams, nil)(ctx, rae)
	require.Nil(t, handed)
	require.ErrorIs(t, err, rae)
	require.NotNil(t, tool.StepHookFromContext(seams, nil))

	_, err = w.control.Begin(ctx, created.ID, "cron-1")
	require.NoError(t, err)
	w.park(ctx, "lint 2026-12-13 09:00", "cron-1", created.ID, rae)

	wait, err := runStore.GetWaitForRun(ctx, created.ID)
	require.NoError(t, err)
	require.NotNil(t, wait, "the wait is what the person's answer resumes")
	require.Equal(t, pending.ID, wait.ActionID)
	require.Equal(t, "Bash", wait.ToolName)
	_, phase, held := w.control.Find("cron-1")
	require.True(t, held)
	require.Equal(t, run.Waiting, phase, "the run is parked, not running")
	resolved, err := s.actionSvc().Get(ctx, pending.ID)
	require.NoError(t, err)
	require.Equal(t, state.ActionPending, resolved.Status, "nothing is refused")
	require.Eventually(t, func() bool {
		for _, msg := range shown() {
			if strings.Contains(msg.Content, "Scheduled task “lint 2026-12-13 09:00” is waiting for your approval. /tasks opens its conversation and asks.") {
				return true
			}
		}
		return false
	}, 5*time.Second, 10*time.Millisecond, "the person is told where to answer: %v", shown())

	// Letting go is what the foreground asks for when it takes the run over.
	w.release(created.ID)
	_, _, held = w.control.Find("cron-1")
	require.False(t, held)
	(*standingWork)(nil).release(created.ID)
	require.Equal(t, "Scheduled task is waiting for your approval. /tasks opens its conversation and asks.", standingWaitingNotice(""))
}

// captureNotices collects the system frames the session shows, from here on.
func captureNotices(t *testing.T, s *ChatSession) func() []Message {
	t.Helper()
	var mu sync.Mutex
	var shown []Message
	s.tuiMu.Lock()
	s.uiNotify = func(msg any) {
		if note, ok := msg.(NewMessageMsg); ok {
			mu.Lock()
			shown = append(shown, note.Msg)
			mu.Unlock()
		}
	}
	s.tuiMu.Unlock()
	t.Cleanup(s.stopUINotificationDispatcher)
	return func() []Message {
		mu.Lock()
		defer mu.Unlock()
		return append([]Message(nil), shown...)
	}
}

// Esc stops the scheduled turn of the conversation on screen: the foreground
// finds no run of its own there and hands the conversation to the standing
// runtime. Another conversation's scheduled turn is not touched.
func TestEscStopsAScheduledTurnOfTheConversationOnScreen(t *testing.T) {
	ctx := context.Background()
	s, w, _, _ := standingSessionForTest(t)
	_, err := w.control.Begin(ctx, "run-1", "cron-1")
	require.NoError(t, err)

	require.False(t, s.cancelConversation("cron-2", true))
	require.True(t, s.cancelConversation("cron-1", true))
	_, phase, ok := w.control.Find("cron-1")
	require.True(t, ok, "the run is the standing runtime's until it finishes")
	require.Equal(t, run.Finishing, phase)
}
```
<!-- END FILE: pkg/tui/standing_work_test.go -->


新建，写入：

<!-- BEGIN FILE: pkg/tui/parked_approval.go -->
```go
package tui

// A gate this terminal holds no record of (plan 510).
//
// The terminal answers a gate from an in-memory record of the run it parked:
// the resume reads the record for the run, the call and the snapshot it
// replays from. Until now only the turn that raised a gate wrote that record,
// so a gate parked any other way — by a scheduled turn, by the web page, by
// this terminal before a restart — could be shown but not resumed. The wait
// row the runner writes when a gate is raised holds everything the record
// holds, so the record is rebuilt from there: opening the conversation is all
// it takes to be asked, and the answer resumes the turn.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// rebuildParkedApproval is the resume record of the gate parked in
// sessionID, rebuilt from the store and parked on the conversation. It answers
// nil when the conversation owes no answer, when its gate was already
// answered elsewhere, or when this terminal already holds the record.
func (s *ChatSession) rebuildParkedApproval(ctx context.Context, sessionID string) *chatApprovalResume {
	if s == nil || s.runSvc() == nil || s.actionSvc() == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || s.pendingApprovalFor(sessionID) != nil {
		return nil
	}
	runID, err := s.runSvc().FirstWaitingRunIDForSession(ctx, sessionID)
	if err != nil || strings.TrimSpace(runID) == "" {
		return nil
	}
	wait, err := s.runSvc().GetWaitForRun(ctx, runID)
	if err != nil || wait == nil || strings.TrimSpace(wait.ActionID) == "" {
		return nil
	}
	act, err := s.actionSvc().Get(ctx, wait.ActionID)
	if err != nil || act == nil || act.Status != state.ActionPending {
		// Answered elsewhere: resuming that is recoverResolvedApprovalWaitsOnce's.
		return nil
	}
	p := &chatApprovalResume{
		ActionID:        wait.ActionID,
		RunID:           runID,
		SubagentRunID:   strings.TrimSpace(wait.SubagentRunID),
		SessionID:       sessionID,
		Channel:         "tui",
		ToolStepID:      turn.PendingApprovalToolStepID(wait.SessionSnapshot, wait.ToolName),
		ToolName:        strings.TrimSpace(wait.ToolName),
		AgentID:         strings.TrimSpace(wait.AgentID),
		SubagentType:    strings.TrimSpace(wait.SubagentType),
		SessionSnapshot: wait.SessionSnapshot,
	}
	if run, rerr := s.runSvc().GetRun(ctx, runID); rerr == nil && run != nil {
		p.Input = run.InputText
		if run.CreatedAt > 0 {
			p.TurnStartedAt = time.Unix(run.CreatedAt, 0)
		}
	}
	s.setPendingApproval(p)
	// A scheduled turn's run was the standing runtime's while it ran. The
	// foreground resumes it from here.
	s.standing.release(runID)
	return p
}

// askUnheldApproval asks the person about a gate parked in sessionID that
// this terminal holds no record of. It runs when the conversation comes on
// screen — at startup, and on every switch — so opening it is all it takes to
// be asked.
func (s *ChatSession) askUnheldApproval(sessionID string) {
	if s == nil || s.toolApprovalSinkGet() == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The conversation's turn slot is held while the question stands, the way
	// a submitted turn holds it, so a message sent meanwhile waits for the
	// answer instead of asking the same gate twice.
	unlock := func() {}
	if s.Env != nil && s.Env.Foreground != nil {
		var err error
		if unlock, err = s.Env.Foreground.Lock(ctx, sessionID); err != nil {
			return
		}
	}
	defer unlock()
	if s.rebuildParkedApproval(ctx, sessionID) == nil {
		return
	}
	// The turn the answer resumes runs under the slot the question holds.
	s.surfaceSyncResume.Store(true)
	defer s.surfaceSyncResume.Store(false)
	_ = s.promptWaitingApprovals(ctx, sessionID)
}

// promptWaitingApprovals asks the person about every gate parked in sessionID
// and hands each answer to the run it parks. A gate this terminal holds no
// record of has its record rebuilt before it is asked, so the answer resumes
// it; one whose record is held, or whose gate no longer stands, ends the loop.
func (s *ChatSession) promptWaitingApprovals(ctx context.Context, sessionID string) error {
	sink := s.toolApprovalSinkGet()
	for s.surfaceNeedsToolApproval(ctx, sessionID) {
		s.rebuildParkedApproval(ctx, sessionID)
		req, err := s.buildSurfaceToolApprovalRequest(ctx, sessionID)
		if err != nil {
			return err
		}
		if req == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		if sink == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		decision, perr := sink.PromptToolApproval(ctx, *req)
		if perr != nil {
			return perr
		}
		if err := s.completeSurfaceToolApprovalDecision(ctx, req.ActionID, decision); err != nil {
			return err
		}
	}
	return nil
}
```
<!-- END FILE: pkg/tui/parked_approval.go -->


新建，写入：

<!-- BEGIN FILE: pkg/tui/parked_approval_test.go -->
```go
package tui

import (
	"context"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
	"github.com/stretchr/testify/require"
)

// parkedSessionForTest is a terminal session whose conversation "cron-1" has
// a run parked on a gate nobody answered — the way a scheduled turn leaves it
// — which the standing runtime still holds. It answers the action's id and
// the run's.
func parkedSessionForTest(t *testing.T) (*ChatSession, *standingWork, string, string) {
	t.Helper()
	ctx := context.Background()
	s, w, runStore, sessions := standingSessionForTest(t)
	require.NoError(t, sessions.Ensure(ctx, "cron-1", "lint 2026-12-13 09:00"))
	run, err := runStore.CreateRun(ctx, "cron-1", "run make test")
	require.NoError(t, err)
	pending, err := s.actionSvc().CreatePending(ctx, "cron-1", "Bash", map[string]any{"command": "make test"})
	require.NoError(t, err)
	require.NoError(t, runStore.SetWaitingAction(ctx, run.ID, state.Wait{
		RunID: run.ID, ActionID: pending.ID, ToolName: "Bash", ToolInputJSON: `{"command":"make test"}`,
		SessionSnapshot: []llm.Message{llm.UserMessage(llm.Text("run make test"))},
	}))
	_, err = w.control.Begin(ctx, run.ID, "cron-1")
	require.NoError(t, err)
	w.control.WaitApproval(run.ID)
	s.standing = w
	return s, w, pending.ID, run.ID
}

// approvalSinkFunc adapts a function to the decision sink the overlay implements.
type approvalSinkFunc func(context.Context, turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error)

func (f approvalSinkFunc) PromptToolApproval(ctx context.Context, req turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
	return f(ctx, req)
}

// A gate this terminal holds no record of is rebuilt from the store when its
// conversation comes on screen, the person is asked once, and the answer is
// the person's: an approval resolves the action and leaves the foreground to
// resume the run. The standing runtime lets go of the run at that point.
func TestAGateTheTerminalHoldsNoRecordOfIsAskedWhenItsConversationOpens(t *testing.T) {
	ctx := context.Background()
	s, w, actionID, _ := parkedSessionForTest(t)
	require.Nil(t, s.pendingApprovalFor("cron-1"), "nothing is held before the conversation is opened")

	asked := make(chan string, 2)
	heldWhenAsked := make(chan *chatApprovalResume, 2)
	s.SetToolApprovalSink(approvalSinkFunc(func(_ context.Context, req turn.ToolApprovalRequest) (turn.ToolApprovalDecision, error) {
		asked <- req.ActionID
		// What the resume reads must already be held while the question stands.
		heldWhenAsked <- s.pendingApprovalFor("cron-1")
		return turn.ToolApprovalDecision{Approved: true}, nil
	}))

	s.askUnheldApproval("cron-1")

	select {
	case got := <-asked:
		require.Equal(t, actionID, got, "the person is asked about the parked gate")
	default:
		t.Fatal("the person was not asked")
	}
	require.Equal(t, actionID, (<-heldWhenAsked).ActionID, "the record the resume reads is held when the person is asked")
	act, err := s.actionSvc().Get(ctx, actionID)
	require.NoError(t, err)
	require.Equal(t, state.ActionApproved, act.Status)
	require.Nil(t, s.pendingApprovalFor("cron-1"), "an answered gate is no longer held")
	_, _, held := w.control.Find("cron-1")
	require.False(t, held, "the standing runtime lets go of the run the foreground resumes")

	// Nothing is left to ask.
	s.askUnheldApproval("cron-1")
	select {
	case <-asked:
		t.Fatal("an answered gate must not be asked twice")
	default:
	}
}

// The record is rebuilt with what the resume needs — the run, the action,
// the call and the snapshot it replays from — and only for a gate nobody has
// answered.
func TestAParkedGateIsRebuiltOnlyWhenItIsOwed(t *testing.T) {
	ctx := context.Background()
	s, _, actionID, runID := parkedSessionForTest(t)

	p := s.rebuildParkedApproval(ctx, "cron-1")
	require.NotNil(t, p)
	require.Equal(t, actionID, p.ActionID)
	require.Equal(t, runID, p.RunID)
	require.Equal(t, "cron-1", p.SessionID)
	require.Equal(t, "Bash", p.ToolName)
	require.Equal(t, "run make test", p.Input)
	require.Len(t, p.SessionSnapshot, 1)
	require.Equal(t, p, s.pendingApprovalFor("cron-1"), "the rebuilt record is the one the resume reads")

	// Already held: not rebuilt again.
	require.Nil(t, s.rebuildParkedApproval(ctx, "cron-1"))
	// Another conversation owes nothing; neither does an unnamed one.
	require.Nil(t, s.rebuildParkedApproval(ctx, "cron-other"))
	require.Nil(t, s.rebuildParkedApproval(ctx, ""))
	// A gate answered elsewhere is recovery's, not a question.
	s.clearPendingApproval("cron-1")
	_, err := s.actionSvc().Deny(ctx, actionID, "answered on the web")
	require.NoError(t, err)
	require.Nil(t, s.rebuildParkedApproval(ctx, "cron-1"))
	(&ChatSession{}).rebuildParkedApproval(ctx, "cron-1")
}

// Without a surface to ask, nothing is asked.
func TestNothingIsAskedWithoutASurface(t *testing.T) {
	s, _, _, _ := parkedSessionForTest(t)
	s.askUnheldApproval("cron-1")
	require.Nil(t, s.pendingApprovalFor("cron-1"))
	(&ChatSession{}).askUnheldApproval("cron-1")
}
```
<!-- END FILE: pkg/tui/parked_approval_test.go -->


`pkg/tui/chat_session.go`，三处。会话记住这套运行时：

`pkg/tui/chat_session.go`：

**Find**（恰好出现一次）：

```go
	peerEnv *process.Environment
```

**Replace with**：

```go
	peerEnv *process.Environment
	// standing is the runtime scheduled tasks run on, once this process hosts
	// the scheduler; nil before that (standing_work.go).
	standing *standingWork
```



前台的取消在它自己的控制器里找不到这一轮时，交给定时任务那套运行时：

**Find**（恰好出现一次）：

```go
	s.tuiRunMu.Unlock()
	cancelled := false
	if runID != "" {
```

**Replace with**：

```go
	s.tuiRunMu.Unlock()
	// A scheduled turn of this conversation belongs to the standing runtime's
	// controller, which the foreground's lookup above knows nothing of: it is
	// the one that can stop it.
	if runID == "" && scoped && s.standing.cancelConversation(context.Background(), sessionID) {
		return true
	}
	cancelled := false
	if runID != "" {
```



一场对话回到屏幕上时，问一句没有人答、终端也不持有记录的关卡：

**Find**（恰好出现一次）：

```go
	go func() {
		s.recoverResolvedApprovalWaitsOnce(sid)
		timer := time.NewTimer(state.WaitResumeLease + 250*time.Millisecond)
```

**Replace with**：

```go
	go func() {
		s.recoverResolvedApprovalWaitsOnce(sid)
		// A gate of this conversation that nobody has answered, and that this
		// terminal holds no record of, is asked now that it is on screen.
		s.askUnheldApproval(sid)
		timer := time.NewTimer(state.WaitResumeLease + 250*time.Millisecond)
```



`pkg/tui/chat_surface.go`，一轮结束后的提问循环挪成一个函数：

`pkg/tui/chat_surface.go`：

**Find**（恰好出现一次）：

```go
	sink := s.toolApprovalSinkGet()
	for s.surfaceNeedsToolApproval(ctx, sessionID) {
		req, err := s.buildSurfaceToolApprovalRequest(ctx, sessionID)
		if err != nil {
			return err
		}
		if req == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		if sink == nil {
			return fmt.Errorf("%w", turn.ErrAwaitingToolApproval)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		decision, perr := sink.PromptToolApproval(ctx, *req)
		if perr != nil {
			return perr
		}
		if err := s.completeSurfaceToolApprovalDecision(ctx, req.ActionID, decision); err != nil {
			return err
		}
	}
	return nil
}
```

**Replace with**：

```go
	return s.promptWaitingApprovals(ctx, sessionID)
}
```



`pkg/tui/notify.go`，终端打开时承载调度器：

`pkg/tui/notify.go`：

**Find**（恰好出现一次）：

```go
	s.userHooks = newUserHooks(s, env)
	return s, nil
}
```

**Replace with**：

```go
	s.userHooks = newUserHooks(s, env)
	// The scheduled tasks of the active primary agent run while this terminal
	// is open (plan 510); closing the environment stops them.
	s.hostStandingWork(ctx)
	return s, nil
}
```



`pkg/tui/chat_slash.go`，`/agent` 切换之后调度器跟着换：

`pkg/tui/chat_slash.go`：

**Find**（恰好出现一次）：

```go
	s.WatchMCPStartup(sid)
	return turn.PrimaryAgent{ID: summary.ID, WorkspaceRoot: summary.WorkspaceRoot, Active: true}, nil
}
```

**Replace with**：

```go
	s.WatchMCPStartup(sid)
	// Standing work is the new agent's from here on: the previous agent's
	// scheduled tasks stop, and this agent's start.
	s.rebindStandingWork(ctx)
	return turn.PrimaryAgent{ID: summary.ID, WorkspaceRoot: summary.WorkspaceRoot, Active: true}, nil
}
```



**Verify**：

```bash
gofmt -l pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestStandingWork|TestAFireTheTerminal|TestAScheduledTurn|TestAGate|TestEscStopsAScheduled|TestAParkedGate|TestNothingIsAsked' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 2>&1 | grep -E '^(--- FAIL|FAIL|ok)'
```

- 第一条无输出；第二条 exit 0；第三条 8 条 `--- PASS` 加一行 `ok`。
- 最后一条只挂 `TestEveryBuiltInToolHasAnApprovalTitle`，报的是 `forebrain_settings`、`forebrain_settings_write`、`forebrain_manage`、`forebrain_manage_write` 四个工具在 TS 措辞表里没有名字——那两条措辞表是 497 那一份计划改的，本计划不碰任何 `.ts` 文件。**其它任何一条失败都按 STOP 处理。**

这些测试不触发任何任务，也不向任何模型发请求：它们直接调这套运行时的各个函数，跑在一个临时 home 的库上。

### Step 4: 505 的两句话

`pkg/process/manage_tasks.go`。卡片上“何时生效”的那一句：

`pkg/process/manage_tasks.go`：

**Find**（恰好出现一次）：

```go
	taskEffect       = "It fires while the gateway is running as a service (`forebrain gateway start`), each time in a new conversation of its project."
```

**Replace with**：

```go
	taskEffect       = "It fires while a Forebrain Harness process that hosts scheduled tasks is running — the web gateway, an editor window, or a terminal session — each time in a new conversation of its project."
```



`task_run` 在没有调度器的进程里的拒绝语：

**Find**（恰好出现一次）：

```go
			return run.KindPlan{}, errors.New("no scheduler is running in this process, so the run cannot start from here: it starts from a conversation served by the gateway")
```

**Replace with**：

```go
			return run.KindPlan{}, errors.New("no scheduler is running in this process, so the run cannot start from here: it starts from the web gateway, an editor window, or a terminal session")
```



**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run -count=1
```

- 第一条无输出；第二条两行 `ok`。505 的 `TestTaskRemoveAndRunSayWhatTheyDo` 在内。

### Step 5: 收尾验证

```bash
gofmt -l pkg/process pkg/state pkg/turn pkg/tui pkg/appserver pkg/gateway
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/state ./pkg/turn ./pkg/tui ./pkg/appserver ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做六次反证，证明新测试真的在量它们守着的东西。

第一次，在 `pkg/tui/standing_work.go` 里找到 `handBack` 的这两行（**整个文件里只有这一处**），把 `return nil, rae` 临时改成 `return context.Background(), nil`：

```go
func handBack(_ context.Context, rae *tool.RequiresActionError) (context.Context, error) {
	return nil, rae
}
```

跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestAGateInAScheduledTurnParksAndSaysWhereToAnswer'
```

应当 `FAIL`——一个没人能答的关卡被当成了同意。

第二次，在 `pkg/tui/parked_approval.go` 的 `rebuildParkedApproval` 里找到这一行（**以 `s.setPendingApproval(p)` 开头，整个文件里只有这一处**），把它临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestAGateTheTerminalHoldsNoRecordOfIsAskedWhenItsConversationOpens'
```

应当 `FAIL`——人被问了，可续跑要读的那条记录不在。

第三次，在 `pkg/tui/chat_session.go` 的 `cancelConversation` 里找到这三行（**以 `if runID == "" && scoped &&` 开头，整个文件里只有这一处**），把它们临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEscStopsAScheduledTurnOfTheConversationOnScreen'
```

应当 `FAIL`——Esc 够不到屏幕上那场对话的定时任务。

第四次，把 `pkg/appserver/appserver.go` 里的 `EnableStandingWork: true,` 临时改回 `false`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/appserver -count=1 -run 'TestBuildServesTheRESTAPIAndHostsTheScheduler'
```

应当 `FAIL`，报 `cron agent = "", want main`。

第五次，在 `pkg/turn/executor.go` 的 `Choose` 里找到这一行（**以 `case "subagents", "resume", "tasks":` 开头，整个文件里只有这一处**），把 `, "tasks"` 临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1 -run 'TestTasksOffersTheConversationsScheduledTasksRanIn'
```

应当 `FAIL`——列得出，打不开。

第六次，在 `pkg/state/session_store.go` 的 `ListTaskSessionsRecent` 里找到这一行（**以 `rows, err := s.db.QueryContext(ctx, listTaskSessionsSQL.For(` 开头，整个文件里只有这一处**），把其中的 `SessionSourceCron` 临时改成 `"workshop"`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/state -count=1 -run 'TestListTaskSessionsRecentListsWhatTheOtherListsLeaveOut'
```

应当 `FAIL`——一场定时任务的对话都列不出来。六处都改回去之后六条都 `ok`。把十二次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实安装上看一眼（本计划干跑没有覆盖）：

1. 在一个终端会话里说“两分钟后跑一次 `make test`，把失败的汇总给我”。卡片上“何时生效”那一句说的是“任何一个承载定时任务的进程在运行时”。批准。到点：屏幕上当前对话的旁边出现一行系统提示“Scheduled task … started”，稍后是“finished”。输 `/tasks`：最近的那场排在第一行，回车就进了那场对话，看得到答案；`/resume` 的列表里没有它。
2. 建一个任务，它要做的事里有一条需要批准才能跑的命令。触发后：**没有**弹到当前对话里的提问；当前对话旁边出现一行“Scheduled task … is waiting for your approval”。`/tasks` 选中那场对话的瞬间，终端弹出批准提示；批准之后这一轮从停下的地方接着跑，最后是“finished”。选拒绝也一样，那一轮带着拒绝的理由继续。
3. 终端开着、第 2 条的任务停在关卡上时退出终端，再打开：`/tasks` 进那场对话，终端照样问——记录是从库里重建的，不靠上一次进程的内存。
4. 把那个任务的时间改成每天，然后退出终端；过了那个时间再打开终端：半分钟之内触发一次。
5. 用 `/agent` 切到另一个主代理：原来那个代理的任务不再从这个终端触发，新代理的开始触发。web 的任务页两边都看得见。
6. 一个要把结果投递到 Telegram 的任务：只开着终端时它**不**触发（留在到期状态）；网关一启动，半分钟内触发并照常投递。
7. 定时任务还在跑的时候打开它那场对话，按 Esc：提示变成“was stopped”，任务下一次照常触发。
8. VS Code：开着一个窗口，webview 的任务页里能看到到点的任务在跑；关掉窗口后不再触发；再开一个窗口又接着触发。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/cron_host.go pkg/process/cron_host_test.go pkg/tui/standing_work.go pkg/tui/standing_work_test.go pkg/tui/parked_approval.go pkg/tui/parked_approval_test.go` 依次是 54、51、378、214、140、123（逐字节照抄所以是精确值）
- [ ] `grep -c 'Control \*run.Controller' pkg/process/run_executor.go` 返回 `1`
- [ ] `grep -c 'EnableStandingWork: true,' pkg/appserver/appserver.go` 返回 `1`
- [ ] `grep -c 'func TestBuildServesTheRESTAPIAndHostsTheScheduler(t \*testing.T) {' pkg/appserver/appserver_test.go` 返回 `1`
- [ ] `grep -c 's.hostStandingWork(ctx)' pkg/tui/notify.go` 返回 `1`
- [ ] `grep -c 's.rebindStandingWork(ctx)' pkg/tui/chat_slash.go` 返回 `1`
- [ ] `grep -c 's.standing.cancelConversation(context.Background(), sessionID)' pkg/tui/chat_session.go` 返回 `1`
- [ ] `grep -c 's.askUnheldApproval(sid)' pkg/tui/chat_session.go` 返回 `1`
- [ ] `grep -c 'return s.promptWaitingApprovals(ctx, sessionID)' pkg/tui/chat_surface.go` 返回 `1`
- [ ] `grep -c 'Name: "tasks",' pkg/turn/slash.go` 返回 `1`
- [ ] `grep -c 'func (s \*SessionStore) ListTaskSessionsRecent(' pkg/state/session_store.go` 返回 `1`
- [ ] `grep -c 'func TestTasksOffersTheConversationsScheduledTasksRanIn' pkg/turn/executor_test.go` 返回 `1`
- [ ] `grep -c 'func TestListTaskSessionsRecentListsWhatTheOtherListsLeaveOut' pkg/state/session_store_test.go` 返回 `1`
- [ ] `grep -c '/resume' pkg/tui/standing_work.go` 返回 `1`（只剩一句注释，说的是 `/resume` 不列它们）；`grep -c '/tasks' pkg/tui/standing_work.go` 返回 `7`
- [ ] `grep -c 'It fires while a Forebrain Harness process that hosts scheduled tasks is running' pkg/process/manage_tasks.go` 返回 `1`；`grep -c 'gateway is running as a service' pkg/process/manage_tasks.go` 返回 `0`
- [ ] Step 1 的 2 + 4 条、Step 3 的 8 条新测试全部 PASS；Step 2 改写的那一条 PASS
- [ ] 505、508 的测试在断言未改的前提下 PASS
- [ ] Step 5 的六次反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/state pkg/turn pkg/tui pkg/appserver pkg/gateway` 无输出
- [ ] `go vet` 对六个包 exit 0
- [ ] Step 5 第三条列出的九个包全量 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的十七个签名检查里任何一条不是预期值，改动之前那八个包不是全绿。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查在 505、508 自己的改动之外列出了别的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 3 之后 `pkg/tui` 原有的任何一条测试失败，**除了** `TestEveryBuiltInToolHasAnApprovalTitle`。**不要修改它们**。`StartApprovalRecovery` 和提交后的提问循环是终端每一轮的入口，它们坏了什么都坏了。
- `pkg/architecture` 报任何一条。`pkg/tui/standing_work.go` 和 `parked_approval.go` 只允许引用 `pkg/tui` 已经在引用的包。
- 你想让终端也跑心跳、想在当前对话里回答另一场对话的关卡、想加一种新的屏幕提示、想让前台那一套的任何函数调用这套运行时里的东西。那都是新的功能，各自要立计划。
- 你想让网关改用 `CronService.Start`。网关照旧自己读配置再 `Bind`，行为不变；改它是没有收益的风险。
- 你想让一个关卡被拒绝而不是等人。拒绝是第一版的做法，owner 已经否决。
- 你想让 `/resume` 也列定时任务的对话，或者想给 `/tasks` 加参数、加筛选。前者是重开决策 D3；后者没有需求。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **终端有两套运行时，别把它们接在一起。** 前台是 `s.Core` 加 `s.tuiControl`，按“同一时刻只有一轮”设计；定时任务是 `s.standing`，自己的 `turn.Service` 和控制器。一套要调另一套的任何回调之前，先想清楚“屏幕上那一轮”这回事。
- **定时任务的关卡只有一条路：交回 → 停下 → 打开那场对话时问 → 前台续跑。** `handedBack` 的两道缝负责交回；`park` 记等待并放开运行；`rebuildParkedApproval` 从等待记录重建续跑要读的那条记录。别在前台的那套钩子里加“如果是定时任务就……”的分支。
- **重建记录不只服务定时任务。** web 页面停下的、终端重启前停下的关卡，以前终端能问却续跑不了；现在一样能答。`pendingApprovalFor` 回答的是副本，比较内容，不要比指针。
- **提示只有五句**，都在 `standingNotice` 和 `standingWaitingNotice` 里。加一句就是加一个 `case`；别去动终端的消息类型。每一句都指 `/tasks`——那是终端里进一场定时任务对话的唯一入口。
- **进那场对话只有 `/tasks` 一条路。** 终端 `/resume` 读的三张列表（`ListSessionsRecentPaged`、`ListSessionsRecent`、`ListSessionsForProject`）按决策 D3 不列 `source = 'cron'` 的会话；web 从任务页的运行记录进入。要改入口就改 `execTasks` 和 `ListTaskSessionsRecent`，别去动那三张列表。
- **`CronService.Start` 认的是 `Runner.AgentName`。** 一个进程换活跃代理时改的就是它（`ApplyAgent`），所以 `Rebind` 读到的永远是现在的那个。没有运行器的进程 `Start` 会拒绝。
- **多个进程同时在线是常态。** 终端、编辑器窗口、网关可以同时承载同一个代理的调度器：认领和结算都是 CAS，谁先到谁做；只有有渠道的进程才碰要投递的任务。
- **明确推迟的后续项**：
  1. 每个任务自己的“无人值守 / 不问”开关（owner 2026-12-13 已裁定要做：默认开，开是完全访问，关是 workspace write）。
  2. 从那一行提示一键打开那场对话：现在要先输 `/tasks` 再选（最近的一场排在第一行，回车即入）。
  3. 终端里一种与对话无关的提示（现在借用系统帧）。
  4. 心跳在终端里运行——要先把“一场不在屏幕上的对话里的一轮”画到屏幕上这件事做对。

## Implementation Status

（执行者完成后填写：提交哈希、Step 5 六次反证的各两次结果、九个包的结果、`./...` 全量的结果。）
