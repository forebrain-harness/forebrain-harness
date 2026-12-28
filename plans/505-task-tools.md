# Plan 505: Scheduled tasks through the conversation — the tools, and the folder registered when it is not a project yet

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划新增 task_add/update/remove/run 内置工具，违反「禁止额外新增任何内置工具」。定时任务能力由重写后的 [495](495-forebrain-guide-skill.md) 承接：走现有 `/api/v1/projects/:id/cron/jobs`（含 run/preview）＋项目登记 `/api/v1/projects/`，**需网关在线**（调度器仅网关宿主）；离线给手动路径（web 任务页）。owner「定时任务三端都能用」的裁决属产品愿景，记为 deferred（见 510），非本技能范围。本计划核实的 `CronService` CRUD 与「目录非项目时自动登记」语义仍成立并被 495 复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan sits on top of [497](497-settings-tools.md), [499](499-mcp-server-tools.md),
> [501](501-manage-kinds.md), [502](502-model-services.md) and [503](503-hooks.md).**
> Every **Find** block below is the text as it stands *after all five have
> landed*. Step 0 refuses to start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/run/runner.go pkg/process/manage_kinds.go pkg/process/cron_service.go pkg/process/llm_models.go pkg/state/project_store.go pkg/turn/schedule.go pkg/turn/scheduler.go`
> The first lines may list the files 499, 501, 502 and 503 created or changed, and
> `pkg/process/llm_models.go` if another plan in flight landed. Anything else means
> an in-scope file changed since this plan was written — run the signature checks in
> Step 0 and read "Current state" against the live code before proceeding; on a
> mismatch treat it as a STOP condition. An edit whose **Find** block does not occur
> exactly once is the same signal.
>
> **Do not widen this plan**: no scheduler in any surface (that is the plan that
> sinks the scheduled-task capability into the engine), no change to how a fire
> runs, no heartbeat operations, no change to `CronService`'s methods.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：定时任务必须支持终端、VS Code 插件和 web 三端；会话的目录不是已登记项目时自动登记
- **Effort**: M
- **Risk**: MEDIUM — 两处新机制：会话的身份（属于哪个主代理、在哪个目录）第一次随操作进入引擎；添加任务会顺手登记一个项目。写入全走 web 页面用的同一个服务
- **Depends on**: [501](501-manage-kinds.md)（以及 497、499、[502](502-model-services.md)、[503](503-hooks.md)）
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版“代操作”一节里定时任务的那一半
- **Category**: feature (agent capability)
- **Planned at**: commit `4f3cee6c`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按 497、499、501、502、503 的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上；主检出零写入）：按 497、499、501、502、503、本计划六份文档依次回放：前五份回放出它们的文件，再把本计划叠上去——两个新文件和 34 处 Find / Replace 是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 8 个文件与测试所用副本逐字节相同。用 `go test -overlay` 把六份计划的 Go 文件一起叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state` 六个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到；`go vet` 对七个包无输出；8 条新测试（引擎 5 条、工具 3 条）逐条 PASS；499、501、502、503 的测试在断言未改的前提下 PASS（本计划明说的一处例外：501 的一条测试拿 `tasks` 当“还不存在的类别”，例子换成了一个永远不会有的名字）。干跑抓到并修掉了计划自身的两个真缺陷：自动登记把目录按规范拼写（解析过符号链接）入库，而查询用的是会话给出的原始写法，结果是“登记成功了，清单却是空的”——现在查询前先过登记表自己那条规范化规则；生成脚本重建“MCP 操作不接受别的类别的入参结构”这条检查时漏掉了钩子，503 的回归测试拦住了它。测试不绑定带触发函数的调度器，没有任何任务真的被触发。**没有跑的**：`./...` 全量；`pkg/architecture`（运行时读真实目录，overlay 覆盖不到）；以及 Test plan 一节需要真人的五条。**本计划不做的**：调度器在终端和 VS Code 进程里运行——“何时触发”那句话现在只说网关，因为今天只有网关在跑调度器；那是把定时任务能力下沉到引擎的那份计划

## Why this matters

今天定时任务只能在 web 上建：`CronService` 的创建、修改、删除接口只有网关的 HTTP 处理函数在调，终端没有任何创建入口。用户在会话里说“每天早上九点提醒我review昨天的提交”，模型只能说“请去网页的任务页添加”。

本计划之后，模型调 `forebrain_manage_write`（`op: task_add`），用户看到一张卡片，写着任务名、时间表、要执行的提示词；如果这个会话的目录还不是一个项目，卡片上还会多一行“将把这个目录登记为某个代理的项目”。批准之后任务入库，用户拒绝则什么都不留——包括那个项目。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 一个任务属于“某个主代理的某个项目”，这两样都来自发起请求的会话；运行器在注册工具时把它们交给工具，随每个操作进入引擎 | 工具调用的上下文里没有“当前是哪个主代理”这件事（`tool.HookAgentIDFromContext` 只对子代理设置过值）。让模型自己填等于让它冒充别的代理 |
| 端口多一条读取路径：`ConversationKindAdmin.ListKindOf(op)`，由 `kindAdmins` 转给引擎；属于安装的类别照旧 | 清单没有“操作”可以携带身份。引擎侧 `manageAdmin.ListKindOf` 把身份交给需要它的类别，其它类别照旧回答 |
| `RegisterManageTools` 保留原签名，内部调用新的 `RegisterManageToolsFor(…, Conversation{Agent, Dir, …})` | 调用方只传目录时，需要代理的类别自己说“够不着”，其它类别照常工作。已有调用点和测试一行不改 |
| 添加任务时目录不是项目就自动登记（owner 2026-12-13）；读取、修改、删除、运行都不登记 | 一个任务必须在一个项目里触发。登记是用户要的；但读一个清单、撤一个任务不该在项目列表里多出一行 |
| 登记只发生在批准之后 | 用户拒绝的那次添加不留任何痕迹，项目也不例外 |
| 卡片上写明“这次添加会登记这个目录” | 它是用户要批准的变更之一 |
| 查询项目时先用登记表自己的规范拼写（`state.CanonicalProjectRoot`） | 登记表存的是解析过符号链接的绝对路径；会话给的目录可能是另一种写法。不规范化就会出现“登记成功了，清单却是空的” |
| `task_run` 在没有调度器的进程里，在询问之前就拒绝 | `RunJobNow` 在这样的进程里只会报 `no scheduler is bound`。先问一个根本跑不起来的运行，是问了一句空话 |
| 时间表在询问之前先用引擎自己的解析器试一遍（`turn.ParseSchedule`） | 页面会拒绝的时间表，这里在出卡片之前就拒绝，给的是同一句话 |
| 修改只列出会变的字段；留空的字段保持原值 | 和 `UpdateJob` 的规则逐条一致 |
| 何时生效的那句话只说今天成立的事：**任务在网关作为服务运行时触发** | 终端和 VS Code 进程跑调度器是另一份计划（把定时任务能力下沉到引擎）；它落地时改这句话 |

## Current state

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `(env).Cron()` | `pkg/process/cron_service.go:41` | 常驻工作服务；按环境懒创建 |
| `CreateJob(ctx, agentID, in CronJobInput) (state.CronJob, error)` | `:398` | 校验顺序：提示词非空 → 必须有项目 → 项目必须属于这个代理 → 时间表能解析（`turn.ApplySchedule`） |
| `Job(ctx, agentID, jobID) (state.CronJob, error)` | `:438` | 别的代理的任务报 `cron job %q not found` |
| `UpdateJob(ctx, agentID, jobID, in CronJobInput)` | `:456` | 只应用非空字段；`Deliver` 只在 `DeliverSet` 时应用；`Enabled` 只在非 nil 时；每次都重算时间表 |
| `DeleteJob`、`RunJobNow`、`ListJobsForProject(ctx, agentID, projectID)` | `:501`、`:511`、`:387` | `RunJobNow` 在没有绑定调度器时返回 `no scheduler is bound` |
| `AgentID()` | `:129` | 当前绑定调度器的代理；没绑定时是空串 |
| `CronJobInput{Name, Schedule, Prompt, Deliver, DeliverSet, Enabled, RepeatLimit, ProjectID}` | `:372` | 创建和编辑的入参 |
| `state.CronJob` | `pkg/state/cron.go:25` | `ID`、`ProjectID`、`Name`、`Sched`、`Prompt`、`Deliver`、`Enabled`、`NextRunAt`、`LastRunAt`、`LastStatus`、`RunCount` 等 |
| `turn.ParseSchedule(expr, now) (Schedule, error)` | `pkg/turn/schedule.go:95` | 接受 `in 30m`、`every 2h`、`daily at 9:00`、`weekdays at 6pm`、cron 表达式、`2026-12-31 10:00`；错误就是解析器自己的那句话（`schedule is empty`、`unrecognised schedule "…"`、`… is faster than the 1m0s minimum`） |
| `(ProjectStore).FindOrCreateByRoot(ctx, root, defaults) (Project, created bool, error)` | `pkg/state/project_store.go:641` | 先规范化目录，再查找，没有就创建——本计划的“自动登记”就是它 |
| `(ProjectStore).GetByRoot(ctx, root) (Project, found bool, error)` | `:724` | **不规范化**：按传入的拼写原样查 |
| `canonicalProjectRoot(root)` | `:297` | 登记表的规范拼写：绝对路径、解析符号链接。目前未导出，本计划导出一个包装 |
| `tool.HookAgentIDFromContext` | `pkg/tool/state.go:1087` | 只在子代理的上下文里被设置（`pkg/run/subagent.go:1927, 2012, 2906, 4893`），主代理的一轮里是空的 |

### 503 留下的、本计划接上去的东西

- `pkg/run/manage_kinds.go`：四张表里已有 MCP、语言服务器、技能、模型服务、钩子五类；`KindOperation{…, Skill, Agent, Model, Hook}`；`kindOperationOf` 里有三条“别的类别的入参结构”规则；最后一个操作函数是 `hookOperationOf`；`kindAdmins` 是工具用的 `KindAdmin`（`env` 端口 + 运行器自己的两类）；`manageKindList`、`manageKindWrite` 的签名里还没有会话。
- `pkg/run/manage_tools.go`：`RegisterManageTools(a, st, admin, lsp, skills, dir, fullAccess)`；`manageRead(ctx, in, admin, kinds)`；`manageWrite(ctx, in, admin, kinds, st, dir, fullAccess)`。
- `pkg/run/runner.go`：`_ = RegisterManageTools(a, r.tools, r.Deps.Manage, r.Deps.CodeIntelControl, svc, manageWorkDir(r.Deps), r.fullAccessEnabled)`。`r.AgentName` 是 `Deps` 的字段（`pkg/run/runner.go:64`），切换主代理时 `ApplyAgent` 会改写它（`pkg/process/agent_switch.go:80`）。
- `pkg/process/manage_kinds.go`：`kindAdmins` 里有模型服务和钩子；`manageAdmin.ListKind/PlanKind/ApplyKind` 按类别分派。
- `pkg/run/manage_kinds_test.go` 末尾是 `TestHookOperationsRefuseWhatTheyCannotName`；501 的 `TestManageReadListsLanguageServersAndSkills` 把 `tasks` 当作“还不存在的类别”的例子。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTask' -v` | 5 条，全部 `--- PASS` |
| 工具侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestTasks?' -v` | 3 条，全部 `--- PASS` |
| 之前的测试照旧 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/state -count=1` | 三行 `ok` |
| 七个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run pkg/state` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/state` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/manage_tasks.go`（新建）
- `pkg/process/manage_tasks_test.go`（新建）
- `pkg/process/manage_kinds.go`（登记表加一个条目）
- `pkg/state/project_store.go`（导出一个已有的规范化函数，三行）
- `pkg/run/manage_kinds.go`、`pkg/run/manage_tools.go`、`pkg/run/manage_kinds_test.go`、`pkg/run/runner.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/process/cron_service.go`、`pkg/turn/scheduler.go`、`pkg/turn/schedule.go`、`pkg/gateway` 里定时任务的处理函数：本计划只调用它们导出的函数。
- 调度器在终端和 VS Code 进程里的绑定，以及一次触发怎样作成一轮对话：那是把定时任务能力下沉到引擎的那份计划。
- 心跳（heartbeat）：它是另一套设置，没有进这次的范围。
- 主代理：另一份计划。
- 三个界面的措辞：卡片还是 501 那一张，本计划不改任何 `.ts` 文件。
- `forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/505-task-tools`，从**已经合入 497、499、501、502、503** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先改工具的表和入参（不依赖引擎），再让会话的身份进入工具，最后写引擎的文件（它用到工具那边新加的常量、入参结构和身份字段）。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/process/manage_kinds.go pkg/state/project_store.go pkg/process/cron_service.go pkg/turn/schedule.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c 'func RegisterManageToolsFor' pkg/run/manage_tools.go
grep -c 'run.KindHooks:  hookAdmin{}' pkg/process/manage_kinds.go
grep -c 'func (c \*CronService) CreateJob(ctx context.Context, agentID string, in CronJobInput) (state.CronJob, error)' pkg/process/cron_service.go
grep -c 'func (c \*CronService) UpdateJob(ctx context.Context, agentID, jobID string, in CronJobInput) (state.CronJob, error)' pkg/process/cron_service.go
grep -c 'func (c \*CronService) Job(ctx context.Context, agentID, jobID string) (state.CronJob, error)' pkg/process/cron_service.go
grep -c 'func (c \*CronService) RunJobNow(ctx context.Context, agentID, jobID string) error' pkg/process/cron_service.go
grep -c 'func (c \*CronService) AgentID() string' pkg/process/cron_service.go
grep -c 'func ParseSchedule(expr string, now time.Time) (Schedule, error)' pkg/turn/schedule.go
grep -c 'func (s \*ProjectStore) FindOrCreateByRoot(ctx context.Context, root string, defaults CreateProjectInput) (Project, bool, error)' pkg/state/project_store.go
grep -c 'func canonicalProjectRoot(root string) (string, error)' pkg/state/project_store.go
grep -c 'func CanonicalProjectRoot' pkg/state/project_store.go
ls pkg/process/manage_tasks.go pkg/process/manage_tasks_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/state -count=1
```

**Verify**：

- 第一条只列出 499、501、502、503 自己创建或改动的文件。多出任何一个，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 第三条返回 `0`——会话的身份还没有进入工具。返回 `1` 就停下上报。
- 第四条返回 `1`——钩子已登记、定时任务还没有。
- 第五到第十二条每条都返回 `1`：本计划调用的七个函数签名一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的内联代码来“适配”。
- 第十三条返回 `0`（规范拼写函数还没有导出）。
- 第十四条两行都是 `No such file or directory`。
- 最后一条三行 `ok`。

### Step 1: 工具的表里加上定时任务

新建的操作常量：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
const (
	ManageOpHookAdd    = "hook_add"
	ManageOpHookRemove = "hook_remove"
)
```

**Replace with**：

```go
const (
	ManageOpHookAdd    = "hook_add"
	ManageOpHookRemove = "hook_remove"
)

// Scheduled tasks (plan 505).
const (
	ManageOpTaskAdd    = "task_add"
	ManageOpTaskUpdate = "task_update"
	ManageOpTaskRemove = "task_remove"
	ManageOpTaskRun    = "task_run"
)
```



每个操作属于哪一类（整个表重写一遍，因为新条目让上面几行的对齐变了）：

**Find**（恰好出现一次）：

```go
var kindOps = map[string]string{
	ManageOpLSPEnable:       KindLSP,
	ManageOpLSPDisable:      KindLSP,
	ManageOpLSPRestart:      KindLSP,
	ManageOpSkillInstall:    KindSkills,
	ManageOpSkillEnable:     KindSkills,
	ManageOpSkillDisable:    KindSkills,
	ManageOpModelAdd:        KindModels,
	ManageOpModelUpdate:     KindModels,
	ManageOpModelRemove:     KindModels,
	ManageOpModelSetDefault: KindModels,
	ManageOpModelTest:       KindModels,
	ManageOpHookAdd:         KindHooks,
	ManageOpHookRemove:      KindHooks,
}
```

**Replace with**：

```go
var kindOps = map[string]string{
	ManageOpLSPEnable:       KindLSP,
	ManageOpLSPDisable:      KindLSP,
	ManageOpLSPRestart:      KindLSP,
	ManageOpSkillInstall:    KindSkills,
	ManageOpSkillEnable:     KindSkills,
	ManageOpSkillDisable:    KindSkills,
	ManageOpModelAdd:        KindModels,
	ManageOpModelUpdate:     KindModels,
	ManageOpModelRemove:     KindModels,
	ManageOpModelSetDefault: KindModels,
	ManageOpModelTest:       KindModels,
	ManageOpHookAdd:         KindHooks,
	ManageOpHookRemove:      KindHooks,
	ManageOpTaskAdd:         KindTasks,
	ManageOpTaskUpdate:      KindTasks,
	ManageOpTaskRemove:      KindTasks,
	ManageOpTaskRun:         KindTasks,
}
```



句子里、卡片上、一句话简介里怎么称呼这一类：

**Find**（恰好出现一次）：

```go
var kindWords = map[string]string{
	KindMCP:    "MCP server",
	KindLSP:    "language server",
	KindSkills: "skill",
	KindModels: "model service",
	KindHooks:  "hook",
}
```

**Replace with**：

```go
var kindWords = map[string]string{
	KindMCP:    "MCP server",
	KindLSP:    "language server",
	KindSkills: "skill",
	KindModels: "model service",
	KindHooks:  "hook",
	KindTasks:  "scheduled task",
}
```



**Find**（恰好出现一次）：

```go
var kindTitle = map[string]string{
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
	KindModels: "Model service change",
	KindHooks:  "Hook change",
}
```

**Replace with**：

```go
var kindTitle = map[string]string{
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
	KindModels: "Model service change",
	KindHooks:  "Hook change",
	KindTasks:  "Scheduled task change",
}
```



**Find**（恰好出现一次）：

```go
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
	KindHooks:  "the hooks that run on their own at lifecycle events: add one that runs a shell command, or remove one",
}
```

**Replace with**：

```go
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
	KindHooks:  "the hooks that run on their own at lifecycle events: add one that runs a shell command, or remove one",
	KindTasks:  "the scheduled tasks of this conversation's project: add one, change it, remove it, or run it now",
}
```



入参结构 `TaskSpec`。这一次的操作结构还多两个字段——`Owner` 和 `Dir`，也就是发起请求的会话的身份；只有属于会话的类别才读它们：

**Find**（恰好出现一次）：

```go
// KindOperation is one change to one entry of a kind other than MCP servers.
// The spec of at most one kind is set — the operation's own.
type KindOperation struct {
	Op   string
	Kind string
	// Name is the entry's name, or id, as the list shows it. A skill install
	// may leave it empty, which takes every skill the source holds, and so
	// may a model service's add: its id is minted when the row is stored.
	Name  string
	Skill *SkillSpec
	// Agent is the primary agent an operation names: the one whose default
	// model model_set_default changes. Empty means main.
	Agent string
	Model *ModelSpec
	// Hook is what a hook's add or removal names.
	Hook *HookSpec
}
```

**Replace with**：

```go
// TaskSpec is what a scheduled task's add or update names. On an update a
// field left empty keeps its value.
type TaskSpec struct {
	Schedule string  `json:"schedule,omitempty" jsonschema_description:"When it fires: in 30m, every 2h, daily at 9:00, weekdays at 6pm, 0 9 * * *, or 2026-12-31 10:00 for once. Required when adding"`
	Prompt   string  `json:"prompt,omitempty" jsonschema_description:"What each fire is asked to do, in a new conversation of the project. Required when adding"`
	Name     string  `json:"name,omitempty" jsonschema_description:"A new name, on an update"`
	Deliver  *string `json:"deliver,omitempty" jsonschema_description:"The channel the answer is posted to; empty for none"`
	Enabled  *bool   `json:"enabled,omitempty" jsonschema_description:"false pauses the task; leave it out to keep"`
}

// KindOperation is one change to one entry of a kind other than MCP servers.
// The spec of at most one kind is set — the operation's own.
type KindOperation struct {
	Op   string
	Kind string
	// Name is the entry's name, or id, as the list shows it. A skill install
	// may leave it empty, which takes every skill the source holds, and so
	// may a model service's add: its id is minted when the row is stored.
	Name  string
	Skill *SkillSpec
	// Agent is the primary agent an operation names: the one whose default
	// model model_set_default changes. Empty means main.
	Agent string
	Model *ModelSpec
	// Hook is what a hook's add or removal names.
	Hook *HookSpec
	// Task is what a scheduled task's add or update names.
	Task *TaskSpec
	// Owner and Dir are the conversation that asks: the primary agent it
	// belongs to, and the directory it runs in. Only a kind that belongs to
	// a conversation reads them.
	Owner string
	Dir   string
}
```



`describe` 对这一类回答什么：

**Find**（恰好出现一次）：

```go
var kindDescriptions = map[string][]map[string]string{
	KindLSP: {
		{"op": ManageOpLSPEnable, "needs": "name", "does": "turns a language server on; it starts with the next edit in this project"},
		{"op": ManageOpLSPDisable, "needs": "name", "does": "turns a language server off; its instances in this project stop"},
		{"op": ManageOpLSPRestart, "needs": "name", "does": "restarts a language server in this project now; stores nothing"},
	},
	KindSkills: {
		{"op": ManageOpSkillInstall, "needs": "skill.source", "does": "downloads a skill; it becomes usable in a new session"},
		{"op": ManageOpSkillEnable, "needs": "name", "does": "turns an installed skill on; it takes effect in a new session"},
		{"op": ManageOpSkillDisable, "needs": "name", "does": "turns an installed skill off; it stays installed"},
	},
	KindModels: {
		{"op": ManageOpModelAdd, "needs": "model: provider, model, base URL and API key", "does": "adds a model service; it can be chosen from the next turn on, and the key is checked once"},
		{"op": ManageOpModelUpdate, "needs": "name and at least one field of model", "does": "changes the fields you send, and checks the key once"},
		{"op": ManageOpModelRemove, "needs": "name", "does": "removes the model service; refused while an agent's default or a pinned setting names it"},
		{"op": ManageOpModelSetDefault, "needs": "name; agent optionally", "does": "makes it the default model of that agent's new conversations"},
		{"op": ManageOpModelTest, "needs": "name", "does": "sends one short message to check that the key works; writes nothing"},
	},
	KindHooks: {
		{"op": ManageOpHookAdd, "needs": "name (the event) and hook.command", "does": "adds a hook that runs a shell command at that event, from the next turn on"},
		{"op": ManageOpHookRemove, "needs": "name (the event) and hook.command", "does": "removes the hook on that event that runs that command"},
	},
}
```

**Replace with**：

```go
var kindDescriptions = map[string][]map[string]string{
	KindLSP: {
		{"op": ManageOpLSPEnable, "needs": "name", "does": "turns a language server on; it starts with the next edit in this project"},
		{"op": ManageOpLSPDisable, "needs": "name", "does": "turns a language server off; its instances in this project stop"},
		{"op": ManageOpLSPRestart, "needs": "name", "does": "restarts a language server in this project now; stores nothing"},
	},
	KindSkills: {
		{"op": ManageOpSkillInstall, "needs": "skill.source", "does": "downloads a skill; it becomes usable in a new session"},
		{"op": ManageOpSkillEnable, "needs": "name", "does": "turns an installed skill on; it takes effect in a new session"},
		{"op": ManageOpSkillDisable, "needs": "name", "does": "turns an installed skill off; it stays installed"},
	},
	KindModels: {
		{"op": ManageOpModelAdd, "needs": "model: provider, model, base URL and API key", "does": "adds a model service; it can be chosen from the next turn on, and the key is checked once"},
		{"op": ManageOpModelUpdate, "needs": "name and at least one field of model", "does": "changes the fields you send, and checks the key once"},
		{"op": ManageOpModelRemove, "needs": "name", "does": "removes the model service; refused while an agent's default or a pinned setting names it"},
		{"op": ManageOpModelSetDefault, "needs": "name; agent optionally", "does": "makes it the default model of that agent's new conversations"},
		{"op": ManageOpModelTest, "needs": "name", "does": "sends one short message to check that the key works; writes nothing"},
	},
	KindHooks: {
		{"op": ManageOpHookAdd, "needs": "name (the event) and hook.command", "does": "adds a hook that runs a shell command at that event, from the next turn on"},
		{"op": ManageOpHookRemove, "needs": "name (the event) and hook.command", "does": "removes the hook on that event that runs that command"},
	},
	KindTasks: {
		{"op": ManageOpTaskAdd, "needs": "name and task.schedule and task.prompt", "does": "adds a task that fires on that schedule; it registers this conversation's directory as a project when it is not one yet"},
		{"op": ManageOpTaskUpdate, "needs": "name (the task's id) and at least one field of task", "does": "changes the fields you send; an empty field keeps its value"},
		{"op": ManageOpTaskRemove, "needs": "name", "does": "removes the task"},
		{"op": ManageOpTaskRun, "needs": "name", "does": "starts one run now; stores nothing"},
	},
}
```



**Find**（恰好出现一次）：

```go
var kindFields = map[string][]map[string]string{
	KindSkills: {
		{"field": "skill.source", "means": "an owner/repo pair on GitHub, or a git URL"},
		{"field": "skill.scope", "means": "shared, the default, or project"},
		{"field": "name", "means": "with skill_install, optional: one skill of a package that holds several"},
	},
	KindModels: {
		{"field": "model.provider, model.model, model.base_url", "means": "required when adding"},
		{"field": "model.api_key", "means": "required when adding; on an update, leave it out to keep the stored one"},
		{"field": "model.api_path", "means": "optional: the protocol's path, the provider's default when left out"},
		{"field": "model.subagent_allowed", "means": "whether the agent may pick this model for a subagent on its own"},
	},
	KindHooks: {
		{"field": "name", "means": "the event: PreToolUse, PostToolUse, PostToolUseFailure, PermissionRequest, UserPromptSubmit, SessionStart, PreCompact, PostCompact, Stop or SubagentStop"},
		{"field": "hook.command", "means": "the shell command; required, and shown to the user as it will run"},
		{"field": "hook.matcher", "means": "a tool name, or names joined with |; empty means every call"},
		{"field": "hook.timeout", "means": "seconds the command may take; optional"},
	},
}
```

**Replace with**：

```go
var kindFields = map[string][]map[string]string{
	KindSkills: {
		{"field": "skill.source", "means": "an owner/repo pair on GitHub, or a git URL"},
		{"field": "skill.scope", "means": "shared, the default, or project"},
		{"field": "name", "means": "with skill_install, optional: one skill of a package that holds several"},
	},
	KindModels: {
		{"field": "model.provider, model.model, model.base_url", "means": "required when adding"},
		{"field": "model.api_key", "means": "required when adding; on an update, leave it out to keep the stored one"},
		{"field": "model.api_path", "means": "optional: the protocol's path, the provider's default when left out"},
		{"field": "model.subagent_allowed", "means": "whether the agent may pick this model for a subagent on its own"},
	},
	KindHooks: {
		{"field": "name", "means": "the event: PreToolUse, PostToolUse, PostToolUseFailure, PermissionRequest, UserPromptSubmit, SessionStart, PreCompact, PostCompact, Stop or SubagentStop"},
		{"field": "hook.command", "means": "the shell command; required, and shown to the user as it will run"},
		{"field": "hook.matcher", "means": "a tool name, or names joined with |; empty means every call"},
		{"field": "hook.timeout", "means": "seconds the command may take; optional"},
	},
	KindTasks: {
		{"field": "name", "means": "with task_add, the task's name; with the others, the task's id as the list shows it"},
		{"field": "task.schedule", "means": "when it fires: in 30m, every 2h, daily at 9:00, weekdays at 6pm, 0 9 * * *, or 2026-12-31 10:00 for once; required when adding"},
		{"field": "task.prompt", "means": "what each fire is asked to do; required when adding"},
		{"field": "task.deliver", "means": "the channel the answer is posted to; empty for none"},
		{"field": "task.enabled", "means": "false pauses the task; leave it out to keep"},
	},
}
```



参数怎么变成操作：

**Find**（恰好出现一次）：

```go
	if in.Skill != nil && kind != KindSkills {
		return op, fmt.Errorf("%s is not a skill operation and takes no skill", op.Op)
	}
```

**Replace with**：

```go
	if in.Skill != nil && kind != KindSkills {
		return op, fmt.Errorf("%s is not a skill operation and takes no skill", op.Op)
	}
	if in.Task != nil && kind != KindTasks {
		return op, fmt.Errorf("%s is not an operation on a scheduled task and takes no task", op.Op)
	}
```



**Find**（恰好出现一次）：

```go
	case KindHooks:
		return hookOperationOf(op, in)
```

**Replace with**：

```go
	case KindHooks:
		return hookOperationOf(op, in)
	case KindTasks:
		return taskOperationOf(op, in)
```



**Find**（恰好出现一次）：

```go
	op.Hook = &spec
	return op, nil
}
```

**Replace with**：

```go
	op.Hook = &spec
	return op, nil
}

// taskOperationOf settles what a scheduled task's operation names: the task's
// name for an add, its id for everything else, and the schedule and prompt
// an add must carry.
func taskOperationOf(op KindOperation, in ManageWriteInput) (KindOperation, error) {
	if in.Task == nil && op.Op == ManageOpTaskAdd {
		return op, fmt.Errorf("%s needs task.schedule and task.prompt", op.Op)
	}
	if in.Task == nil && op.Op == ManageOpTaskUpdate {
		return op, fmt.Errorf("%s needs at least one field of the task", op.Op)
	}
	if in.Task != nil && (op.Op == ManageOpTaskRemove || op.Op == ManageOpTaskRun) {
		return op, fmt.Errorf("%s takes a name and nothing else", op.Op)
	}
	if in.Task != nil {
		spec := *in.Task
		spec.Schedule = strings.TrimSpace(spec.Schedule)
		spec.Prompt = strings.TrimSpace(spec.Prompt)
		op.Task = &spec
	}
	return op, nil
}
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- 两条都无输出、exit 0。

### Step 2: 工具的入参

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove,enum=task_add,enum=task_update,enum=task_remove,enum=task_run" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	// Each spec is what one kind's operation names: a skill install, a model service's
	// add or update, a hook's add or removal. An operation takes the spec of its own
	// kind and refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
	Hook  *HookSpec  `json:"hook,omitempty" jsonschema_description:"For hook_add and hook_remove only: the shell command the hook runs, and which calls it is for"`
```

**Replace with**：

```go
	// Each spec is what one kind's operation names: a skill install, a model service's
	// add or update, a hook's add or removal, a scheduled task's add or update. An
	// operation takes the spec of its own kind and refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
	Hook  *HookSpec  `json:"hook,omitempty" jsonschema_description:"For hook_add and hook_remove only: the shell command the hook runs, and which calls it is for"`
	Task  *TaskSpec  `json:"task,omitempty" jsonschema_description:"For task_add and task_update only: the schedule, the prompt, and the task's other fields"`
```



MCP 的操作配上了别的类别的入参结构时照旧被拒绝，现在多一种：

**Find**（恰好出现一次）：

```go
	if in.Skill != nil || in.Model != nil || in.Hook != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no skill, model or hook: those belong to other kinds", in.Op)
	}
```

**Replace with**：

```go
	if in.Skill != nil || in.Model != nil || in.Hook != nil || in.Task != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no skill, model, hook or task: those belong to other kinds", in.Op)
	}
```



工具说明里点名各类别的两句：

**Find**（恰好出现一次）：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys, hooks for the hooks that run on their own at lifecycle events"
```

**Replace with**：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys, hooks for the hooks that run on their own at lifecycle events, tasks for the scheduled tasks of this conversation's project"
```



**Find**（恰好出现一次）：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test) or a hook (hook_add, hook_remove)"
```

**Replace with**：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test), a hook (hook_add, hook_remove) or a scheduled task (task_add, task_update, task_remove, task_run)"
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
```

- `gofmt -l` 无输出。第二条里**恰好一条**失败是预期的：`TestManageReadListsLanguageServersAndSkills`——它拿 `tasks` 当“还不存在的类别”的例子，Step 6 会换掉它。别的都必须通过，尤其是 `TestHookOperationsRefuseWhatTheyCannotName`：它守着上一步重写的那条检查；它失败说明检查丢了钩子，按 STOP 处理。

### Step 3: 会话的身份进入工具

`pkg/run/manage_kinds.go` 里，身份的类型和带身份的读取路径：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
// KindPlan is what an operation would do: the card's lines, and the one fact
```

**Replace with**：

```go
// Conversation is the identity of the conversation that asks: the primary
// agent it belongs to, and the directory it runs in. The runner hands it to
// the tools when it registers them; the model has no say in it.
type Conversation struct {
	Agent string
	Dir   string
}

// ConversationKindAdmin is a KindAdmin that can be asked about one
// conversation: a kind that belongs to it — a scheduled task is one project's,
// of one agent — is listed with the conversation's own identity, because a
// list has no operation to carry it.
type ConversationKindAdmin interface {
	KindAdmin
	ListKindOf(ctx context.Context, op KindOperation) (map[string]any, error)
}

// KindPlan is what an operation would do: the card's lines, and the one fact
```



工具用的那个 `KindAdmin` 把身份转给引擎；运行器自己的两类（语言服务器、技能）照旧：

**Find**（恰好出现一次）：

```go
func (k kindAdmins) ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error) {
	return k.admin(op.Kind).ApplyKind(ctx, op)
}
```

**Replace with**：

```go
func (k kindAdmins) ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error) {
	return k.admin(op.Kind).ApplyKind(ctx, op)
}

// ListKindOf carries the conversation's identity to the kinds the engine
// answers for; the two the conversation owns take no notice of it.
func (k kindAdmins) ListKindOf(ctx context.Context, op KindOperation) (map[string]any, error) {
	if scoped, ok := k.env.(ConversationKindAdmin); ok && op.Kind != KindLSP && op.Kind != KindSkills {
		return scoped.ListKindOf(ctx, op)
	}
	return k.admin(op.Kind).ListKind(ctx, op.Kind)
}
```



清单和写入都把身份带上：

**Find**（恰好出现一次）：

```go
func manageKindList(ctx context.Context, kind string, kinds KindAdmin) (string, error) {
	if _, known := kindWords[kind]; !known || kind == KindMCP {
		return "", fmt.Errorf("no kind named %q: %s", kind, kindNames())
	}
	entries, err := kinds.ListKind(ctx, kind)
	if err != nil {
		return "", err
	}
	return settingsJSON(entries)
}
```

**Replace with**：

```go
func manageKindList(ctx context.Context, kind string, kinds KindAdmin, conversation Conversation) (string, error) {
	if _, known := kindWords[kind]; !known || kind == KindMCP {
		return "", fmt.Errorf("no kind named %q: %s", kind, kindNames())
	}
	// Every kind is asked with the conversation's identity beside it: a kind
	// that belongs to the conversation reads it, and one that belongs to the
	// install does not.
	scoped, ok := kinds.(ConversationKindAdmin)
	if !ok {
		return "", fmt.Errorf("the kind %s cannot be listed: this port cannot be asked about a conversation", kind)
	}
	entries, err := scoped.ListKindOf(ctx, KindOperation{Kind: kind, Owner: conversation.Agent, Dir: conversation.Dir})
	if err != nil {
		return "", err
	}
	return settingsJSON(entries)
}
```



**Find**（恰好出现一次）：

```go
func manageKindWrite(ctx context.Context, in ManageWriteInput, kind string, kinds KindAdmin, st *tool.State, fullAccess func(string) bool) (string, error) {
	op, err := kindOperationOf(in, kind)
	if err != nil {
		return "", err
	}
```

**Replace with**：

```go
func manageKindWrite(ctx context.Context, in ManageWriteInput, kind string, kinds KindAdmin, st *tool.State, conversation Conversation, fullAccess func(string) bool) (string, error) {
	op, err := kindOperationOf(in, kind)
	if err != nil {
		return "", err
	}
	// Who is asking is the runner's to say, never the model's: it rides with
	// the operation, beside the arguments the model gave.
	op.Owner, op.Dir = conversation.Agent, conversation.Dir
```



`pkg/run/manage_tools.go` 里，注册函数多出一个说出会话身份的版本，原签名保留：

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
func RegisterManageTools(a tool.ToolAdder, st *tool.State, admin ManageAdmin, lsp tool.CodeIntelControl, skills *skill.Service, dir string, fullAccess func(string) bool) error {
```

**Replace with**：

```go
func RegisterManageTools(a tool.ToolAdder, st *tool.State, admin ManageAdmin, lsp tool.CodeIntelControl, skills *skill.Service, dir string, fullAccess func(string) bool) error {
	return RegisterManageToolsFor(a, st, admin, lsp, skills, Conversation{Dir: dir}, fullAccess)
}

// RegisterManageToolsFor is RegisterManageTools for a conversation that says
// which primary agent it belongs to. A kind that belongs to the conversation —
// a scheduled task is one project's, of one agent — is asked with both facts;
// a kind that belongs to the install never reads them.
func RegisterManageToolsFor(a tool.ToolAdder, st *tool.State, admin ManageAdmin, lsp tool.CodeIntelControl, skills *skill.Service, conversation Conversation, fullAccess func(string) bool) error {
```



两个处理函数和两个内部函数把会话一路传下去：

**Find**（恰好出现一次）：

```go
		return manageRead(ctx, in, admin, kinds)
```

**Replace with**：

```go
		return manageRead(ctx, in, admin, kinds, conversation)
```



**Find**（恰好出现一次）：

```go
		return manageWrite(ctx, in, admin, kinds, st, dir, fullAccess)
```

**Replace with**：

```go
		return manageWrite(ctx, in, admin, kinds, st, conversation, fullAccess)
```



**Find**（恰好出现一次）：

```go
func manageRead(ctx context.Context, in ManageReadInput, admin ManageAdmin, kinds KindAdmin) (string, error) {
```

**Replace with**：

```go
func manageRead(ctx context.Context, in ManageReadInput, admin ManageAdmin, kinds KindAdmin, conversation Conversation) (string, error) {
```



**Find**（恰好出现一次）：

```go
		return manageKindList(ctx, kind, kinds)
```

**Replace with**：

```go
		return manageKindList(ctx, kind, kinds, conversation)
```



**Find**（恰好出现一次）：

```go
func manageWrite(ctx context.Context, in ManageWriteInput, admin ManageAdmin, kinds KindAdmin, st *tool.State, dir string, fullAccess func(string) bool) (string, error) {
```

**Replace with**：

```go
func manageWrite(ctx context.Context, in ManageWriteInput, admin ManageAdmin, kinds KindAdmin, st *tool.State, conversation Conversation, fullAccess func(string) bool) (string, error) {
```



**Find**（恰好出现一次）：

```go
		return manageKindWrite(ctx, in, kind, kinds, st, fullAccess)
```

**Replace with**：

```go
		return manageKindWrite(ctx, in, kind, kinds, st, conversation, fullAccess)
```



MCP 的两条路径原来拿的是目录，现在从会话里取：

**Find**（恰好出现一次）：

```go
		return manageTry(ctx, op, admin, st, dir, fullAccess)
```

**Replace with**：

```go
		return manageTry(ctx, op, admin, st, conversation.Dir, fullAccess)
```



**Find**（恰好出现一次）：

```go
	if op.Op == ManageOpUpdate {
		verb = "Changed"
	}
	report, err := admin.MCPTest(ctx, op, dir)
```

**Replace with**：

```go
	if op.Op == ManageOpUpdate {
		verb = "Changed"
	}
	report, err := admin.MCPTest(ctx, op, conversation.Dir)
```



`pkg/run/runner.go` 说出这个会话属于哪个代理、在哪个目录：

`pkg/run/runner.go`：

**Find**（恰好出现一次）：

```go
	// The MCP servers ride the same kind of port and the same gate (plan 499);
	// a stdio server would run from the conversation's own directory. The
	// language servers and the skills are the conversation's own (plan 501).
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterManageTools(a, r.tools, r.Deps.Manage, r.Deps.CodeIntelControl, svc, manageWorkDir(r.Deps), r.fullAccessEnabled)
```

**Replace with**：

```go
	// The MCP servers ride the same kind of port and the same gate (plan 499);
	// a stdio server would run from the conversation's own directory. The
	// language servers and the skills are the conversation's own (plan 501),
	// and so are its scheduled tasks, which belong to its agent and to its
	// directory: the runner says both when it registers the tools.
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterManageToolsFor(a, r.tools, r.Deps.Manage, r.Deps.CodeIntelControl, svc, Conversation{Agent: r.AgentName, Dir: manageWorkDir(r.Deps)}, r.fullAccessEnabled)
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- 两条都无输出、exit 0。此时包能编译，但 `forebrain_manage`（`kind: tasks`）会说“这个端口没法按会话回答”——引擎那边还没有。

### Step 4: 引擎侧的回答

登记表按一种规范拼写存项目的根目录。把那条规则导出来，查询之前用同一条：

`pkg/state/project_store.go`：

**Find**（恰好出现一次）：

```go
func canonicalProjectRoot(root string) (string, error) {
```

**Replace with**：

```go
// CanonicalProjectRoot is the spelling a project's root is stored and looked
// up by. A surface that holds a directory of its own canonicalizes it with
// this before asking whether it is a project, so it looks a registered root up
// by the spelling the registry stored.
func CanonicalProjectRoot(root string) (string, error) {
	return canonicalProjectRoot(root)
}

func canonicalProjectRoot(root string) (string, error) {
```



新建，写入：

<!-- BEGIN FILE: pkg/process/manage_tasks.go -->
```go
package process

// Scheduled tasks: the jobs that fire a prompt on a schedule, answered for the
// management tools (plan 505).
//
// A job always belongs to one project of one primary agent, and it fires in a
// new conversation of that project. Both come from the conversation that asks:
// the agent it belongs to, and the directory it runs in — which the runner
// passes with every operation, because nothing in a tool call's context says
// which primary agent is talking. This file adds, edits, removes and runs jobs
// through the standing-work service the web page uses, so a job the agent
// creates is the job the page would have created.
//
// A conversation whose directory is not a project yet gets one when it adds a
// task (owner 2026-12-13); a read never registers anything.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// The sentences an answer to the approval turns on, and a result repeats.
const (
	taskEffect       = "It fires while the gateway is running as a service (`forebrain gateway start`), each time in a new conversation of its project."
	taskRemoveEffect = "It will not fire again."
	taskRunEffect    = "It starts one run now, in a new conversation of its project. Nothing is stored."
)

// errNoTaskScope is a conversation that cannot reach any scheduled tasks: it
// said no agent, or it has no directory. A list answers it as a note, because
// a conversation like that simply has none.
var errNoTaskScope = errors.New("this conversation cannot reach scheduled tasks")

// taskAdmin answers for the scheduled tasks of the conversation's own agent.
type taskAdmin struct{}

// taskProject is the project the conversation's directory names. With
// register, a directory that is no project yet becomes one; without, it is
// only looked up, and found says whether it was there.
func taskProject(ctx context.Context, env *Environment, op run.KindOperation, register bool) (project state.Project, found bool, err error) {
	agent, dir := strings.TrimSpace(op.Owner), strings.TrimSpace(op.Dir)
	if agent == "" {
		return state.Project{}, false, fmt.Errorf("%w: it did not say which primary agent it belongs to", errNoTaskScope)
	}
	if dir == "" {
		return state.Project{}, false, fmt.Errorf("%w: it has no directory", errNoTaskScope)
	}
	// The registry stores a root in one spelling — absolute, symlinks
	// resolved — so the directory is asked for in that spelling: a directory
	// given as it was typed must find the project it registered a moment ago.
	if canonical, err := state.CanonicalProjectRoot(dir); err == nil {
		dir = canonical
	}
	store := state.NewProjectStore(env.SQL, agent)
	if register {
		project, found, err = store.FindOrCreateByRoot(ctx, dir, state.CreateProjectInput{})
		return project, found, err
	}
	return store.GetByRoot(ctx, dir)
}

// taskEntry is a job as the model reads it.
func taskEntry(job state.CronJob) map[string]any {
	return map[string]any{
		"id": job.ID, "name": strings.TrimSpace(job.Name), "schedule": job.Sched, "prompt": job.Prompt,
		"enabled": job.Enabled, "deliver": job.Deliver, "project_id": job.ProjectID,
		"next_run_at": job.NextRunAt, "last_run_at": job.LastRunAt, "last_status": job.LastStatus,
		"run_count": job.RunCount,
	}
}

// taskAddInput is what an add names, settled: the service's own rules, asked
// before anyone is, so a task the page would refuse is refused here too.
func taskAddInput(op run.KindOperation) (CronJobInput, error) {
	spec := op.Task
	if spec == nil {
		return CronJobInput{}, errors.New("task_add needs the task's schedule and prompt")
	}
	in := CronJobInput{Name: op.Name, Schedule: strings.TrimSpace(spec.Schedule), Prompt: strings.TrimSpace(spec.Prompt)}
	if spec.Deliver != nil {
		in.Deliver, in.DeliverSet = strings.TrimSpace(*spec.Deliver), true
	}
	in.Enabled = spec.Enabled
	if in.Prompt == "" {
		return CronJobInput{}, errors.New("a scheduled task needs the prompt it runs")
	}
	if _, err := turn.ParseSchedule(in.Schedule, time.Now()); err != nil {
		return CronJobInput{}, err
	}
	return in, nil
}

// taskUpdated is the job an edit would leave — the service's own rules, read
// ahead so the card can list only what would move. A field the edit leaves
// empty keeps its value; a delivery target is named or not named at all.
func taskUpdated(job state.CronJob, spec *run.TaskSpec) state.CronJob {
	after := job
	if spec == nil {
		return after
	}
	if v := strings.TrimSpace(spec.Name); v != "" {
		after.Name = v
	}
	if v := strings.TrimSpace(spec.Schedule); v != "" {
		after.Sched = v
	}
	if v := strings.TrimSpace(spec.Prompt); v != "" {
		after.Prompt = v
	}
	if spec.Deliver != nil {
		after.Deliver = strings.TrimSpace(*spec.Deliver)
	}
	if spec.Enabled != nil {
		after.Enabled = *spec.Enabled
	}
	return after
}

// taskEditInput is what the edit hands the service for the job as it stands.
func taskEditInput(job state.CronJob, spec *run.TaskSpec) CronJobInput {
	in := CronJobInput{ProjectID: job.ProjectID}
	if spec == nil {
		return in
	}
	in.Name, in.Schedule, in.Prompt = spec.Name, spec.Schedule, spec.Prompt
	if spec.Deliver != nil {
		in.Deliver, in.DeliverSet = *spec.Deliver, true
	}
	in.Enabled = spec.Enabled
	return in
}

// taskChanges lists what an edit would move on one job.
func taskChanges(job, after state.CronJob) []run.SettingsChange {
	prefix := "task:" + job.ID + " "
	var out []run.SettingsChange
	if job.Name != after.Name {
		out = append(out, run.SettingsChange{Path: prefix + "name", Before: job.Name, After: after.Name})
	}
	if job.Sched != after.Sched {
		out = append(out, run.SettingsChange{Path: prefix + "schedule", Before: job.Sched, After: after.Sched})
	}
	if job.Prompt != after.Prompt {
		out = append(out, run.SettingsChange{Path: prefix + "prompt", Before: job.Prompt, After: after.Prompt})
	}
	if job.Deliver != after.Deliver {
		out = append(out, run.SettingsChange{Path: prefix + "deliver", Before: job.Deliver, After: after.Deliver})
	}
	if job.Enabled != after.Enabled {
		out = append(out, run.SettingsChange{Path: prefix + "enabled", Before: job.Enabled, After: after.Enabled})
	}
	return out
}

// list is the ask without a conversation. A scheduled task belongs to one, so
// there is nothing to answer; the tools reach this kind through ListKindOf,
// which carries the conversation's identity.
func (a taskAdmin) list(context.Context, *Environment) (map[string]any, error) {
	return map[string]any{"tasks": []map[string]any{}, "note": "this conversation cannot reach scheduled tasks: it did not say which primary agent it belongs to"}, nil
}

// listOf answers the conversation's tasks. A conversation with no project has
// none, and a read says so rather than registering one.
func (a taskAdmin) listOf(ctx context.Context, env *Environment, op run.KindOperation) (map[string]any, error) {
	project, found, err := taskProject(ctx, env, op, false)
	if errors.Is(err, errNoTaskScope) {
		return map[string]any{"tasks": []map[string]any{}, "note": err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	if !found {
		return map[string]any{"tasks": []map[string]any{}, "note": fmt.Sprintf(
			"%s is not a project yet, so it has no scheduled tasks; adding one registers it", strings.TrimSpace(op.Dir))}, nil
	}
	jobs, err := env.Cron().ListJobsForProject(ctx, strings.TrimSpace(op.Owner), project.ID)
	if err != nil {
		return nil, err
	}
	tasks := make([]map[string]any, 0, len(jobs))
	for _, job := range jobs {
		tasks = append(tasks, taskEntry(job))
	}
	return map[string]any{"project": project.Name, "tasks": tasks}, nil
}

func (a taskAdmin) plan(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	switch op.Op {
	case run.ManageOpTaskAdd:
		return a.planAdd(ctx, env, op)
	case run.ManageOpTaskUpdate:
		job, after, err := taskEdited(ctx, env, op)
		if err != nil {
			return run.KindPlan{}, err
		}
		changes := taskChanges(job, after)
		if len(changes) == 0 {
			changes = []run.SettingsChange{{Path: "task:" + job.ID, Before: job.ID, After: job.ID, Unchanged: true}}
		}
		return run.KindPlan{Changes: changes, Effect: taskEffect}, nil
	case run.ManageOpTaskRemove:
		job, err := env.Cron().Job(ctx, strings.TrimSpace(op.Owner), op.Name)
		if err != nil {
			return run.KindPlan{}, err
		}
		return run.KindPlan{Changes: []run.SettingsChange{{
			Path: "task:" + job.ID, Before: taskWords(job),
		}}, Effect: taskRemoveEffect}, nil
	case run.ManageOpTaskRun:
		job, err := env.Cron().Job(ctx, strings.TrimSpace(op.Owner), op.Name)
		if err != nil {
			return run.KindPlan{}, err
		}
		// A run is started by the scheduler of the process that is asked: in
		// a process that runs none there is nothing to start it, and saying
		// so here keeps a question from being asked about it.
		if env.Cron().AgentID() == "" {
			return run.KindPlan{}, errors.New("no scheduler is running in this process, so the run cannot start from here: it starts from a conversation served by the gateway")
		}
		return run.KindPlan{Changes: []run.SettingsChange{{
			Path: "task:" + job.ID, After: "run now",
		}}, Effect: taskRunEffect}, nil
	default:
		return run.KindPlan{}, fmt.Errorf("no operation %q for scheduled tasks", op.Op)
	}
}

// taskWords names a job on a card: its name when it has one, and its schedule.
func taskWords(job state.CronJob) string {
	if name := strings.TrimSpace(job.Name); name != "" {
		return name + " (" + job.Sched + ")"
	}
	return job.Sched
}

// conversationKindAdmin is a kind whose entries depend on which conversation
// asks.
type conversationKindAdmin interface {
	kindAdmin
	listOf(ctx context.Context, env *Environment, op run.KindOperation) (map[string]any, error)
}

// ListKindOf answers for a kind that belongs to the conversation with the
// identity the runner sent; a kind that belongs to the install answers the
// same as it does to any other read.
func (a manageAdmin) ListKindOf(ctx context.Context, op run.KindOperation) (map[string]any, error) {
	admin, err := kindAdminFor(op.Kind)
	if err != nil {
		return nil, err
	}
	if scoped, ok := admin.(conversationKindAdmin); ok {
		return scoped.listOf(ctx, a.env, op)
	}
	return admin.list(ctx, a.env)
}

func (a taskAdmin) planAdd(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	in, err := taskAddInput(op)
	if err != nil {
		return run.KindPlan{}, err
	}
	// Looked up, not registered: whether this add registers the directory is
	// one of the things the card has to say.
	_, found, err := taskProject(ctx, env, op, false)
	if err != nil {
		return run.KindPlan{}, err
	}
	prefix := "task:" + op.Name + " "
	changes := []run.SettingsChange{
		{Path: prefix + "schedule", After: in.Schedule},
		{Path: prefix + "prompt", After: in.Prompt},
	}
	if in.DeliverSet {
		changes = append(changes, run.SettingsChange{Path: prefix + "deliver", After: in.Deliver})
	}
	if in.Enabled != nil {
		changes = append(changes, run.SettingsChange{Path: prefix + "enabled", After: *in.Enabled})
	}
	if !found {
		changes = append(changes, run.SettingsChange{
			Path: "project", After: "register " + strings.TrimSpace(op.Dir) + " as a project of " + strings.TrimSpace(op.Owner)})
	}
	return run.KindPlan{Changes: changes, Effect: taskEffect}, nil
}

// taskEdited is the job an edit names, beside the job it would leave.
func taskEdited(ctx context.Context, env *Environment, op run.KindOperation) (before, after state.CronJob, err error) {
	if op.Task == nil {
		return before, after, errors.New("task_update needs at least one field of the task")
	}
	before, err = env.Cron().Job(ctx, strings.TrimSpace(op.Owner), op.Name)
	if err != nil {
		return before, after, err
	}
	if v := strings.TrimSpace(op.Task.Schedule); v != "" {
		if _, err := turn.ParseSchedule(v, time.Now()); err != nil {
			return before, after, err
		}
	}
	return before, taskUpdated(before, op.Task), nil
}

func (a taskAdmin) apply(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	agent := strings.TrimSpace(op.Owner)
	switch op.Op {
	case run.ManageOpTaskAdd:
		in, err := taskAddInput(op)
		if err != nil {
			return run.KindOutcome{}, err
		}
		// The directory becomes a project here, and only here: an add the
		// user refused leaves nothing behind, a project included.
		project, _, err := taskProject(ctx, env, op, true)
		if err != nil {
			return run.KindOutcome{}, err
		}
		in.ProjectID = project.ID
		job, err := env.Cron().CreateJob(ctx, agent, in)
		if err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: taskEffect, Entry: taskEntry(job)}, nil
	case run.ManageOpTaskUpdate:
		before, after, err := taskEdited(ctx, env, op)
		if err != nil {
			return run.KindOutcome{}, err
		}
		if len(taskChanges(before, after)) > 0 {
			job, err := env.Cron().UpdateJob(ctx, agent, before.ID, taskEditInput(before, op.Task))
			if err != nil {
				return run.KindOutcome{}, err
			}
			after = job
		}
		return run.KindOutcome{Effect: taskEffect, Entry: taskEntry(after)}, nil
	case run.ManageOpTaskRemove:
		if _, err := env.Cron().Job(ctx, agent, op.Name); err != nil {
			return run.KindOutcome{}, err
		}
		if err := env.Cron().DeleteJob(ctx, agent, op.Name); err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: taskRemoveEffect, Entry: map[string]any{"removed": strings.TrimSpace(op.Name)}}, nil
	case run.ManageOpTaskRun:
		if _, err := a.plan(ctx, env, op); err != nil {
			return run.KindOutcome{}, err
		}
		if err := env.Cron().RunJobNow(ctx, agent, op.Name); err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: taskRunEffect, Entry: map[string]any{"id": strings.TrimSpace(op.Name), "started": true}}, nil
	default:
		return run.KindOutcome{}, fmt.Errorf("no operation %q for scheduled tasks", op.Op)
	}
}
```
<!-- END FILE: pkg/process/manage_tasks.go -->


把它登记进引擎的表：

`pkg/process/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
	run.KindHooks:  hookAdmin{},
}
```

**Replace with**：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
	run.KindHooks:  hookAdmin{},
	run.KindTasks:  taskAdmin{},
}
```



**Verify**：

```bash
gofmt -l pkg/process pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process ./pkg/state
```

- 两条都无输出、exit 0。

### Step 5: 引擎侧的测试

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_tasks_test.go -->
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

// taskFixture is the task kind over a store in a temporary home, asked as a
// conversation of the "main" agent in one directory.
type taskFixture struct {
	env *Environment
	dir string
}

func newTaskFixture(t *testing.T) *taskFixture {
	return &taskFixture{env: settingsAdminForTest(t).env, dir: t.TempDir()}
}

// op is an operation asked by the fixture's conversation.
func (f *taskFixture) op(operation, name string, spec *run.TaskSpec) run.KindOperation {
	return run.KindOperation{Op: operation, Kind: run.KindTasks, Name: name, Task: spec, Owner: "main", Dir: f.dir}
}

// add is "add a task called name that runs prompt on schedule".
func (f *taskFixture) add(name, schedule, prompt string) run.KindOperation {
	return f.op(run.ManageOpTaskAdd, name, &run.TaskSpec{Schedule: schedule, Prompt: prompt})
}

func (f *taskFixture) plan(t *testing.T, op run.KindOperation) run.KindPlan {
	t.Helper()
	plan, err := taskAdmin{}.plan(context.Background(), f.env, op)
	require.NoError(t, err)
	return plan
}

func (f *taskFixture) refused(t *testing.T, op run.KindOperation, words string) {
	t.Helper()
	_, err := taskAdmin{}.plan(context.Background(), f.env, op)
	require.ErrorContains(t, err, words)
}

func (f *taskFixture) apply(t *testing.T, op run.KindOperation) run.KindOutcome {
	t.Helper()
	outcome, err := taskAdmin{}.apply(context.Background(), f.env, op)
	require.NoError(t, err)
	return outcome
}

// project is the fixture directory's project; found says whether it is one.
func (f *taskFixture) project(t *testing.T) (state.Project, bool) {
	t.Helper()
	dir, err := state.CanonicalProjectRoot(f.dir)
	require.NoError(t, err)
	project, found, err := state.NewProjectStore(f.env.SQL, "main").GetByRoot(context.Background(), dir)
	require.NoError(t, err)
	return project, found
}

// jobs are main's scheduled tasks in the fixture directory's project.
func (f *taskFixture) jobs(t *testing.T) []state.CronJob {
	t.Helper()
	project, found := f.project(t)
	require.True(t, found, "the directory is not a project")
	jobs, err := f.env.Cron().ListJobsForProject(context.Background(), "main", project.ID)
	require.NoError(t, err)
	return jobs
}

// A read never registers the directory: a conversation that is no project yet
// has no tasks, and the list says so.
func TestTaskListNeverRegistersTheDirectory(t *testing.T) {
	f := newTaskFixture(t)
	entries, err := taskAdmin{}.listOf(context.Background(), f.env, f.op(run.ManageOpTaskAdd, "", nil))
	require.NoError(t, err)
	require.Equal(t, []map[string]any{}, entries["tasks"])
	require.Contains(t, entries["note"], "is not a project yet, so it has no scheduled tasks")
	_, found := f.project(t)
	require.False(t, found, "a list must not register the directory")

	// A conversation that said no agent, or has no directory, has none at all.
	for name, op := range map[string]run.KindOperation{
		"no agent": {Op: run.ManageOpTaskAdd, Kind: run.KindTasks, Dir: f.dir},
		"no dir":   {Op: run.ManageOpTaskAdd, Kind: run.KindTasks, Owner: "main"},
	} {
		entries, err := taskAdmin{}.listOf(context.Background(), f.env, op)
		require.NoError(t, err, name)
		require.Contains(t, entries["note"], "this conversation cannot reach scheduled tasks", name)
	}
}

// An add is settled before anyone is asked: the card carries the schedule and
// the prompt, and says when the add will register the directory as a project.
func TestTaskAddIsSettledBeforeItIsAskedAbout(t *testing.T) {
	f := newTaskFixture(t)

	plan := f.plan(t, f.add("lint", "daily at 9:00", "Run make lint and summarize the failures"))
	require.Equal(t, []run.SettingsChange{
		{Path: "task:lint schedule", After: "daily at 9:00"},
		{Path: "task:lint prompt", After: "Run make lint and summarize the failures"},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
	}, plan.Changes)
	require.Equal(t, taskEffect, plan.Effect)
	_, found := f.project(t)
	require.False(t, found, "planning must not register the directory")

	// A delivery target and a paused switch are on the card when they are sent.
	off, channel := false, "telegram"
	plan = f.plan(t, f.op(run.ManageOpTaskAdd, "report", &run.TaskSpec{
		Schedule: "weekdays at 6pm", Prompt: "Summarize today's commits", Deliver: &channel, Enabled: &off}))
	require.Equal(t, []run.SettingsChange{
		{Path: "task:report schedule", After: "weekdays at 6pm"},
		{Path: "task:report prompt", After: "Summarize today's commits"},
		{Path: "task:report deliver", After: "telegram"},
		{Path: "task:report enabled", After: false},
		{Path: "project", After: "register " + f.dir + " as a project of main"},
	}, plan.Changes)

	for _, tc := range map[string]struct {
		op    run.KindOperation
		words string
	}{
		"no spec":        {f.op(run.ManageOpTaskAdd, "lint", nil), "needs the task's schedule and prompt"},
		"no prompt":      {f.add("lint", "daily at 9:00", "  "), "needs the prompt it runs"},
		"no schedule":    {f.add("lint", "", "x"), "schedule is empty"},
		"not a schedule": {f.add("lint", "banana", "x"), `unrecognised schedule "banana"`},
		"too frequent":   {f.add("lint", "30s", "x"), "faster than the"},
		"no agent":       {run.KindOperation{Op: run.ManageOpTaskAdd, Kind: run.KindTasks, Name: "lint", Task: &run.TaskSpec{Schedule: "1h", Prompt: "x"}, Dir: f.dir}, "did not say which primary agent"},
	} {
		f.refused(t, tc.op, tc.words)
	}
	_, found = f.project(t)
	require.False(t, found, "a refused add must leave no project behind")
}

// An approved add registers the directory, stores the job through the service
// the web page uses, and the card of the next add no longer mentions a project.
func TestTaskApplyAddRegistersTheDirectoryAndStoresTheJob(t *testing.T) {
	f := newTaskFixture(t)

	outcome := f.apply(t, f.add("lint", "daily at 9:00", "Run make lint and summarize the failures"))
	require.Equal(t, taskEffect, outcome.Effect)
	_, found := f.project(t)
	require.True(t, found, "the add registers the directory")
	jobs := f.jobs(t)
	require.Len(t, jobs, 1)
	require.Equal(t, "lint", jobs[0].Name)
	require.Equal(t, "daily at 9:00", jobs[0].Sched)
	require.True(t, jobs[0].Enabled)
	require.NotNil(t, jobs[0].NextRunAt, "the schedule says when it fires next")
	entry := outcome.Entry
	require.Equal(t, jobs[0].ID, entry["id"])
	require.Equal(t, "Run make lint and summarize the failures", entry["prompt"])

	plan := f.plan(t, f.add("report", "weekdays at 6pm", "Summarize today's commits"))
	for _, change := range plan.Changes {
		require.NotEqual(t, "project", change.Path, "a directory that is a project is not registered twice")
	}

	// A directory is asked for in the spelling the registry stored it: a
	// conversation that gives its directory another way still finds the
	// project, and the task in it.
	otherWay := f.add("lint", "daily at 9:00", "x")
	otherWay.Dir = filepath.Join(f.dir, "..", filepath.Base(f.dir))
	entries, err := taskAdmin{}.listOf(context.Background(), f.env, run.KindOperation{Kind: run.KindTasks, Owner: "main", Dir: otherWay.Dir})
	require.NoError(t, err)
	require.Len(t, entries["tasks"], 1, "the project is found by a directory given in another spelling")

	// The tasks are the agent's own: another agent's conversation does not see them.
	other := f.add("lint", "daily at 9:00", "x")
	other.Owner = "reviewer"
	entries, err = taskAdmin{}.listOf(context.Background(), f.env, run.KindOperation{Kind: run.KindTasks, Owner: "reviewer", Dir: f.dir})
	require.NoError(t, err)
	require.Empty(t, entries["tasks"], "another agent's conversation lists none of main's tasks")
}

// An edit lists only what would move, is refused for a task that is not there
// or a schedule that does not parse, and lands through the same service.
func TestTaskEditListsOnlyWhatMoves(t *testing.T) {
	f := newTaskFixture(t)
	f.apply(t, f.add("lint", "daily at 9:00", "Run make lint"))
	id := f.jobs(t)[0].ID

	plan := f.plan(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{Prompt: "Run make lint"}))
	require.True(t, plan.Changes[0].Unchanged, "the same prompt moves nothing: %+v", plan.Changes)

	off, channel := false, "telegram"
	plan = f.plan(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{
		Name: "nightly lint", Schedule: "0 2 * * *", Deliver: &channel, Enabled: &off}))
	require.Equal(t, []run.SettingsChange{
		{Path: "task:" + id + " name", Before: "lint", After: "nightly lint"},
		{Path: "task:" + id + " schedule", Before: "daily at 9:00", After: "0 2 * * *"},
		{Path: "task:" + id + " deliver", Before: "", After: "telegram"},
		{Path: "task:" + id + " enabled", Before: true, After: false},
	}, plan.Changes)

	f.refused(t, f.op(run.ManageOpTaskUpdate, "cron-nope", &run.TaskSpec{Prompt: "x"}), `cron job "cron-nope" not found`)
	f.refused(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{Schedule: "banana"}), `unrecognised schedule "banana"`)
	f.refused(t, f.op(run.ManageOpTaskUpdate, id, nil), "needs at least one field of the task")

	outcome := f.apply(t, f.op(run.ManageOpTaskUpdate, id, &run.TaskSpec{
		Name: "nightly lint", Schedule: "0 2 * * *", Deliver: &channel, Enabled: &off}))
	require.Equal(t, taskEffect, outcome.Effect)
	job := f.jobs(t)[0]
	require.Equal(t, "nightly lint", job.Name)
	require.Equal(t, "0 2 * * *", job.Sched)
	require.Equal(t, "telegram", job.Deliver)
	require.False(t, job.Enabled)
	require.Nil(t, job.NextRunAt, "a paused task fires at no time")
	require.Equal(t, "Run make lint", job.Prompt, "a field the edit left empty keeps its value")
}

// A removal names the task and takes it away; a run is asked about with what
// it does, and is refused up front in a process that runs no scheduler.
func TestTaskRemoveAndRunSayWhatTheyDo(t *testing.T) {
	f := newTaskFixture(t)
	f.apply(t, f.add("lint", "daily at 9:00", "Run make lint"))
	id := f.jobs(t)[0].ID

	ctx := context.Background()
	// In a process that runs no scheduler a run is refused before anyone is
	// asked: there is nothing there to start it, and a question about a run
	// that cannot start would be a question about nothing.
	f.refused(t, f.op(run.ManageOpTaskRun, id, nil), "no scheduler is running in this process")
	_, err := taskAdmin{}.apply(ctx, f.env, f.op(run.ManageOpTaskRun, id, nil))
	require.ErrorContains(t, err, "no scheduler is running in this process")
	require.Len(t, f.jobs(t), 1, "a refused run removes nothing")

	// With a scheduler bound, the run is asked about with what it does. The
	// run itself is not started here: that is the scheduler's, not this kind's.
	f.env.Cron().Bind(ctx, "main", ScheduledTurns{})
	t.Cleanup(f.env.Cron().Stop)
	plan := f.plan(t, f.op(run.ManageOpTaskRun, id, nil))
	require.Equal(t, []run.SettingsChange{{Path: "task:" + id, After: "run now"}}, plan.Changes)
	require.Equal(t, taskRunEffect, plan.Effect)
	f.env.Cron().Stop()

	plan = f.plan(t, f.op(run.ManageOpTaskRemove, id, nil))
	require.Equal(t, []run.SettingsChange{{Path: "task:" + id, Before: "lint (daily at 9:00)"}}, plan.Changes)
	require.Equal(t, taskRemoveEffect, plan.Effect)

	outcome := f.apply(t, f.op(run.ManageOpTaskRemove, id, nil))
	require.Equal(t, taskRemoveEffect, outcome.Effect)
	require.Empty(t, f.jobs(t))
	f.refused(t, f.op(run.ManageOpTaskRemove, id, nil), `cron job "`+id+`" not found`)
}
```
<!-- END FILE: pkg/process/manage_tasks_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTask' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 5 条 `--- PASS`，最后一行 `ok`。这些测试不绑定带触发函数的调度器，所以没有任何任务真的被触发。

### Step 6: 工具侧的测试

追加在 `pkg/run/manage_kinds_test.go` 的末尾：

`pkg/run/manage_kinds_test.go`：

**Find**（恰好出现一次）：

```go
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, admin.planned)
	}
}
```

**Replace with**：

```go
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, admin.planned)
	}
}

// tasksPortFake is the composition root's part of the port for a kind that
// belongs to the conversation: it records the identity each ask carried.
type tasksPortFake struct {
	kindPortFake
	listed []KindOperation
}

func (f *tasksPortFake) ListKindOf(_ context.Context, op KindOperation) (map[string]any, error) {
	f.listed = append(f.listed, op)
	return map[string]any{"tasks": []map[string]any{{"id": "cron-1", "name": "lint"}}}, nil
}

// registerConversationToolsForTest registers both tools for a conversation with
// the identity a test chooses, over one kind's port fake.
func registerConversationToolsForTest(t *testing.T, admin ManageAdmin, conversation Conversation, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool) {
	t.Helper()
	st := tool.NewState()
	if hook != nil {
		st.SetActionHook(hook)
	}
	collector := &toolCollector{}
	if err := RegisterManageToolsFor(collector, st, admin, nil, nil, conversation, fullAccess); err != nil {
		t.Fatalf("RegisterManageToolsFor: %v", err)
	}
	return collector.byName(manageToolName), collector.byName(manageWriteToolName)
}

// A kind that belongs to the conversation is listed with the conversation's
// own identity: the agent it belongs to, and the directory it runs in.
func TestTasksAreListedWithTheConversationsIdentity(t *testing.T) {
	admin := &tasksPortFake{kindPortFake: kindPortFake{kind: KindTasks}}
	read, _ := registerConversationToolsForTest(t, admin, Conversation{Agent: "main", Dir: "/project/dir"}, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"tasks"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	tasks := kindListedForTest(t, exec.Result.(string), "tasks")
	if len(tasks) != 1 || tasks[0]["id"] != "cron-1" {
		t.Fatalf("tasks = %v", tasks)
	}
	if len(admin.listed) != 1 || admin.listed[0].Kind != KindTasks || admin.listed[0].Owner != "main" || admin.listed[0].Dir != "/project/dir" {
		t.Fatalf("the engine was asked to list %+v, want the task kind with the conversation's identity", admin.listed)
	}

	// A conversation that said no agent still lists; the engine says it has none.
	plain := &tasksPortFake{kindPortFake: kindPortFake{kind: KindTasks}}
	read, _ = registerConversationToolsForTest(t, plain, Conversation{Dir: "/project/dir"}, nil, nil)
	if _, err := read.Execute(context.Background(), `{"action":"list","kind":"tasks"}`); err != nil {
		t.Fatalf("list without an agent: %v", err)
	}
	if len(plain.listed) != 1 || plain.listed[0].Owner != "" {
		t.Fatalf("the engine was asked to list %+v", plain.listed)
	}

	// Every kind reaches the engine with the identity beside it; a kind that
	// belongs to the install ignores it there.
	models := &tasksPortFake{kindPortFake: kindPortFake{kind: KindModels}}
	read, _ = registerConversationToolsForTest(t, models, Conversation{Agent: "main", Dir: "/project/dir"}, nil, nil)
	if _, err := read.Execute(context.Background(), `{"action":"list","kind":"models"}`); err != nil {
		t.Fatalf("list models: %v", err)
	}
	if len(models.listed) != 1 || models.listed[0].Kind != KindModels || models.listed[0].Owner != "main" {
		t.Fatalf("the engine was asked to list %+v, want the model kind with the identity beside it", models.listed)
	}
}

// A task's add is asked about on the engine's own lines and stored through the
// port once it is approved; the engine is handed the conversation's identity
// with the operation, never with the model's arguments.
func TestTaskAddAsksThenStoresWithTheConversationsIdentity(t *testing.T) {
	const effect = "It fires while a process of this install is running the scheduler."
	admin := &tasksPortFake{kindPortFake: kindPortFake{
		kind:    KindTasks,
		plan:    KindPlan{Changes: []SettingsChange{{Path: "task:lint schedule", After: "daily at 9:00"}}, Effect: effect},
		outcome: KindOutcome{Effect: effect, Entry: map[string]any{"id": "cron-1", "name": "lint"}},
	}}
	hook := &approvalRaisingHook{}
	_, write := registerConversationToolsForTest(t, admin, Conversation{Agent: "main", Dir: "/project/dir"}, hook.hook, nil)
	arguments := `{"op":"task_add","name":"lint","task":{"schedule":"daily at 9:00","prompt":"Run make lint"}}`

	var rae *tool.RequiresActionError
	if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if len(admin.planned) != 1 || len(admin.applied) != 0 {
		t.Fatalf("planned %+v, applied %+v; asking must plan and not apply", admin.planned, admin.applied)
	}
	planned := admin.planned[0]
	if planned.Op != ManageOpTaskAdd || planned.Kind != KindTasks || planned.Name != "lint" ||
		planned.Owner != "main" || planned.Dir != "/project/dir" ||
		planned.Task == nil || planned.Task.Schedule != "daily at 9:00" {
		t.Fatalf("the engine was asked to plan %+v", planned)
	}
	if stringFromTestAny(hook.last["title"]) != "Scheduled task change" || stringFromTestAny(hook.last["justification"]) != effect ||
		len(settingsChangesOf(hook.last["changes"])) != 1 {
		t.Fatalf("the question must carry the engine's lines, the kind's title and its sentence: %v", hook.last)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || admin.applied[0].Owner != "main" || hook.called() != 1 ||
		!strings.Contains(exec.Result.(string), `"id":"cron-1"`) {
		t.Fatalf("applied %+v, asked %d times, result %s; want one apply carrying the identity, one question", admin.applied, hook.called(), exec.Result)
	}
}

// A task operation names its task; an add carries a schedule and a prompt, an
// edit a field, and a removal or a run nothing else.
func TestTaskOperationsRefuseWhatTheyCannotName(t *testing.T) {
	asked := 0
	counting := func(context.Context, string, any) (string, bool, error) { asked++; return "a", true, nil }
	admin := &tasksPortFake{kindPortFake: kindPortFake{kind: KindTasks}}
	_, write := registerConversationToolsForTest(t, admin, Conversation{Agent: "main", Dir: "/project/dir"}, counting, nil)
	for name, arguments := range map[string]string{
		"an add with no spec":   `{"op":"task_add","name":"lint"}`,
		"an add with no name":   `{"op":"task_add","task":{"schedule":"1h","prompt":"x"}}`,
		"an edit with no field": `{"op":"task_update","name":"cron-1"}`,
		"a removal with a spec": `{"op":"task_remove","name":"cron-1","task":{"prompt":"x"}}`,
		"a run with a spec":     `{"op":"task_run","name":"cron-1","task":{"prompt":"x"}}`,
		"a run with no name":    `{"op":"task_run"}`,
		"an MCP op with a task": `{"op":"mcp_remove","name":"web","task":{"prompt":"x"}}`,
		"a hook op with a task": `{"op":"hook_remove","name":"Stop","hook":{"command":"x"},"task":{"prompt":"x"}}`,
		"a task op with a hook": `{"op":"task_add","name":"lint","task":{"schedule":"1h","prompt":"x"},"hook":{"command":"x"}}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if asked != 0 || len(admin.planned) != 0 {
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, admin.planned)
	}

	// RegisterManageTools, which is handed a directory and no agent, registers
	// the same two tools: a kind that needs the agent then says so itself.
	plain := &tasksPortFake{kindPortFake: kindPortFake{kind: KindTasks}}
	st := tool.NewState()
	collector := &toolCollector{}
	if err := RegisterManageTools(collector, st, plain, nil, nil, "/project/dir", nil); err != nil {
		t.Fatalf("RegisterManageTools: %v", err)
	}
	if collector.byName(manageToolName) == nil || collector.byName(manageWriteToolName) == nil {
		t.Fatal("RegisterManageTools no longer registers both tools")
	}
}
```



501 的一条测试用 `tasks` 当“还不存在的类别”的例子；它现在存在了，例子换成一个永远不会有的名字：

**Find**（恰好出现一次）：

```go
		"no kind":        {`{"action":"list"}`, "list needs a kind"},
		"another kind":   {`{"action":"list","kind":"models"}`, "no kind named"},
		"mcp is a kind":  {`{"action":"describe","kind":"tasks"}`, "no kind named"},
		"no such action": {`{"action":"toggle"}`, "action must be list or describe"},
```

**Replace with**：

```go
		"no kind":             {`{"action":"list"}`, "list needs a kind"},
		"a kind there is not": {`{"action":"list","kind":"widgets"}`, "no kind named"},
		"the same, described": {`{"action":"describe","kind":"widgets"}`, "no kind named"},
		"no such action":      {`{"action":"toggle"}`, "action must be list or describe"},
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -v 2>&1 | grep -E '^(--- FAIL|FAIL|ok)'
```

- `gofmt -l` 无输出；第二条没有 `--- FAIL`，最后一行 `ok`。

### Step 7: 收尾验证

```bash
gofmt -l pkg/process pkg/run pkg/state
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做一次反证：在 `pkg/process/manage_tasks.go` 的 `planAdd` 里找到 `_, found, err := taskProject(ctx, env, op, false)` 这一行（**以 `_, found` 开头，整个文件里只有这一处**），把行尾的 `false` 临时改成 `true`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestTaskAddIsSettledBeforeItIsAskedAbout'
```

应当 `FAIL`，报 `planning must not register the directory`（还没问用户就把目录登记成了项目）；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. 在一个已经是项目的目录里说“每天早上九点跑一次 `make test`，把失败的汇总给我”。模型先调 `forebrain_manage`（`kind: tasks`），再调 `forebrain_manage_write`（`op: task_add`）。卡片上是 `task:… schedule: (unset) → daily at 9:00`、`task:… prompt: (unset) → …` 和“网关作为服务运行时触发”。批准之后 web 的任务页里能看到它。
2. 在一个**不是**项目的目录里说同样的话：卡片上多一行 `project: (unset) → register <目录> as a project of main`。选“否”：项目和任务都没有留下。选“是”：两者都有。
3. 说“把那个任务改成工作日下午六点，先暂停”：卡片上只有 `schedule` 和 `enabled` 两行。
4. 说“现在就跑一次”：在 web 会话里出现一张卡片，批准后开始一次运行；在终端会话里被拒绝，并说明这个进程没有调度器。
5. 让一个属于别的代理的会话去改这个任务：被拒绝，说找不到。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/manage_tasks.go pkg/process/manage_tasks_test.go` 依次是 362、250（逐字节照抄所以是精确值）
- [ ] `grep -c 'run.KindTasks:  taskAdmin{}' pkg/process/manage_kinds.go` 返回 `1`
- [ ] `grep -c 'func CanonicalProjectRoot' pkg/state/project_store.go` 返回 `1`
- [ ] `grep -c 'RegisterManageToolsFor(a, r.tools' pkg/run/runner.go` 返回 `1`
- [ ] `grep -c 'in.Skill != nil || in.Model != nil || in.Hook != nil || in.Task != nil' pkg/run/manage_tools.go` 返回 `1`
- [ ] Step 5 的 5 条、Step 6 的 3 条新测试全部 PASS；`TestHookOperationsRefuseWhatTheyCannotName` 和 `TestManageReadListsLanguageServersAndSkills` 在内
- [ ] Step 7 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run pkg/state` 无输出
- [ ] `go vet` 对五个包 exit 0
- [ ] 七个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的七个签名检查里任何一条不是 `1`。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查列出了 Scope 和签名检查所列文件之外的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 2 之后 `TestHookOperationsRefuseWhatTheyCannotName` 失败。它守着“MCP 操作不接受钩子的入参结构”这条检查；本计划重写了那条检查，丢了其中任何一类都是缺陷。
- Step 6 之后 499、501、502、503 的任何一条测试失败。**不要修改它们的断言**（Step 6 的那一处是本计划明说的例外）。
- `pkg/architecture` 报任何一条。`pkg/process/manage_tasks.go` 只允许引用 `pkg/process` 已经在引用的包。
- `pkg/process` 的任务测试触发了一次真实的任务运行。`task_run` 在没有调度器的进程里被拒绝，正是为了让测试不运行任何东西。
- 你想在终端或 VS Code 进程里绑定调度器、改变一次触发的运行方式、加上心跳的操作，或者现在就把“何时触发”那句话改成“任何进程在线时”。那是把定时任务能力下沉到引擎的那份计划。
- 你想让读取、修改、删除或运行也登记项目；想让登记发生在用户批准之前。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **属于会话的类别多了一步**。引擎的 `kindAdmin` 接口没变：`list(ctx, env)` 照旧；需要会话身份的类别再实现 `listOf(ctx, env, op)`，由 `manageAdmin.ListKindOf` 转过去。再加一个这样的类别照做即可。
- **身份只来自运行器**。`KindOperation.Owner` 和 `Dir` 在 `manageKindWrite` 里由 `conversation` 填上，模型给的参数里没有、也不可能有这两个字段。别把它们加进 `ManageWriteInput`。
- **规范拼写是查得到的前提**。`taskProject` 先过 `state.CanonicalProjectRoot`。登记表怎么存，这里就怎么查；哪天登记表换了存法，改 `canonicalProjectRoot` 一处。
- **何时触发那句话会变**。现在只有网关作为服务时触发，所以 `taskEffect` 和 `task_run` 的拒绝语说的都是网关。调度器进了终端和 VS Code 进程之后，这两句要跟着改，卡片才不说谎。
- **明确推迟的后续项**：
  1. 调度器在终端和 VS Code 进程里运行——把定时任务能力下沉到引擎的那份计划。
  2. 心跳的操作。
  3. 终端卡片上给这些行配中文标签——与 497 的推迟项是同一件事。

## Implementation Status

（执行者完成后填写：提交哈希、Step 7 反证的两次结果、七个包加 `pkg/architecture` 的结果、`./...` 全量的结果。）
