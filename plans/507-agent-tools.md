# Plan 507: Primary agents through the conversation — list, add, change and remove, all through the engine's own writes

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划新增主代理 list/add/update/remove 内置工具，违反「禁止额外新增任何内置工具」。主代理增删改由重写后的 [495](495-forebrain-guide-skill.md) 承接：网关在线走现有 `/api/agents/primary` CRUD，离线走 `fbconfig.py set-section --section agents` 编辑 `definitions`（目录创建走 API；离线说明）。切换见 511 的裁决（已有 `/agent` 与 switch API）。不实施。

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
> [501](501-manage-kinds.md), [502](502-model-services.md), [503](503-hooks.md),
> [505](505-task-tools.md) and [506](506-primary-agents-engine.md).**
> Every **Find** block below is the text as it stands *after all seven have
> landed*. Step 0 refuses to start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/process/manage_kinds.go pkg/process/primary_agents.go pkg/process/primary_agents_test.go`
> The lines may list the files those seven created or changed. Anything else means
> an in-scope file changed since this plan was written — run the signature checks in
> Step 0 and read "Current state" against the live code before proceeding; on a
> mismatch treat it as a STOP condition. An edit whose **Find** block does not occur
> exactly once is the same signal.
>
> **Do not widen this plan**: no operation that switches the active primary agent,
> no subagent definition, no `.ts` file, no change to the three engine writes
> [506](506-primary-agents-engine.md) made.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：主代理做“列出 + 切换 + 增删改”
- **Effort**: M
- **Risk**: MEDIUM — 一处新机制：修改只列出会动的字段，所以工具要把留空的字段按原值交回引擎。写入全部走 506 下沉出来的三个方法，没有新写法
- **Depends on**: [506](506-primary-agents-engine.md)（以及 497、499、[501](501-manage-kinds.md)、[502](502-model-services.md)、[503](503-hooks.md)、[505](505-task-tools.md)）
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版“代操作”一节里主代理的那一半（除切换）
- **Category**: feature (agent capability)
- **Planned at**: commit `f0e9ae23`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按七份计划的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加到 `f0e9ae23` 的构建上；主检出零写入）：按八份文档依次回放：497、499、501、502、503、505、506 回放出它们的文件，再把本计划叠上去——18 处 Find / Replace 和 2 个新文件是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 6 个文件与测试所用副本逐字节相同。用 `go test -overlay` 把八份计划的 Go 文件一起叠加到 `f0e9ae23` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state` 六个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到；`go vet` 对 `./pkg/process`、`./pkg/run` 无输出；8 条新测试（引擎 5 条、工具 3 条）逐条 PASS；497、499、501、502、503、505、506 的测试在断言未改的前提下 PASS。干跑抓到并修掉了计划自身的一个真缺陷：引擎的修改是“给什么存什么”，工具只把要改的字段交给它，留空的描述就被清空了——而卡片上只写着改名字；现在工具在动手时把留空的字段按原值填回去，一条测试钉住它。反证做过：把补齐描述的那三行删掉，`TestAgentEditListsOnlyWhatMoves` 变红，报 `a field left out keeps its value`，放回去变绿。`./pkg/architecture` 在 overlay 下读的是真实目录，它的 `ok` 说明不了本计划的文件；能说明问题的是另一件事：`manage_agents.go` 只引用 `pkg/process` 早已引用的包，没有新的依赖边。**没有跑的**：`./...` 全量；以及 Test plan 一节需要真人的五条。**本计划不做的**：切换主代理

## Why this matters

裁定里的“列出 + 切换 + 增删改”，这一份计划做其中的四样。今天主代理只能在 web 的代理面板里建、改、删，在终端只能用 `/agent` 挑一个切过去；用户在会话里说“帮我建一个专门看代码变更的主代理”，模型只能说“请去网页的代理面板”。

本计划之后，模型调 `forebrain_manage`（`kind: agents`）列出主代理，调 `forebrain_manage_write`（`op: agent_add`、`agent_update`、`agent_remove`）改它们。用户看到一张卡片，写着哪个主代理会多出来、哪一行会变；批准之后落地的是 web 的路由一直在调的那三个方法，所以三个界面的检查和副作用完全一样。

**切换不在这一份计划里**，理由见“设计裁定”的最后一行和 Maintenance notes：它要重建一个正在运行的进程的运行器，不能在一轮对话中间做，需要三个界面各接一处。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 四个动作全部经引擎：`list` 读按“写下来的配置”建立的解析器；三个写入调 506 下沉出来的 `CreatePrimaryAgent`、`UpdatePrimaryAgent`、`DeletePrimaryAgent` | 这正是“必须下沉到底层引擎，三端共享”的下半句：工具不再写第二套检查 |
| 这一类的入参只有名称和描述；id 是 `name` 参数，建了就不动 | id 是租户的键——它决定状态库的行、工作区目录、技能状态的路径 |
| 只有主代理。子代理定义（`primary: false`）不在这一类里，入参里也没有 `primary` 字段 | 裁定说的是主代理。子代理定义是 web 的共享子代理页面的事，它带提示词、模型、工具列表，是另一套东西 |
| 询问之前就把做不成的事拒绝掉：重复的 id、不合法的 id、内建子代理类型的名字、不存在的主代理、删除活跃的主代理、删除 `main` | 卡片只问做得成的事。引擎的三个方法在写入时还会再查一遍——问过之后、动手之前可能已经变了 |
| 修改只列出会动的字段；留空的字段保持原值，卡片上没有这一行 | 和 `model_update`、`task_update` 一致。**引擎的修改是“给什么存什么”**，所以工具在动手时把留空的字段按原值填回去再交给引擎——不然卡片上只写着改名字，描述却悄悄被清空了（干跑的测试抓到的就是这个） |
| 一张卡片配一句话：添加之后“列表里有了它，它不会变成活跃的那个”；修改之后“列表显示新的名称或描述，别的都不变”；删除之后“它离开列表，它拥有的工作区和历史留在磁盘上” | 三句话说的都是读者在批准之前必须知道的那一件事。删除不清磁盘，是 506 搬过来时就有的行为 |
| **切换不是这一类的操作。** 不加 `agent_switch` | 切换会重新绑定运行器的会话库、重载它的工具状态（`process.ApplyAgent`）。在一轮对话的工具调用里做这件事，是在这一轮还在用这些东西的时候把它们换掉。它要由界面在“问它的那一轮结束之后”来做，单独一份计划 |

## Current state

### 506 留下的、本计划接上去的东西

- `pkg/process/primary_agents.go`：`CreatePrimaryAgent(ctx, in PrimaryAgentWrite)`、`UpdatePrimaryAgent(ctx, id, in)`、`DeletePrimaryAgent(ctx, id)`，都回答 `(*appcfg.Resolver, error)`；自己的拒绝是 `*PrimaryAgentRefusal{Status, Msg}`，`Error()` 就是那句话。`configAsWritten(ctx, env)` 读写下来的配置（`primary_agents.go:326`）；`errNoEnvironment`（`:75`）。
- `pkg/process/primary_agents_test.go`：夹具 `primaryAgentEnvForTest(t)`——一个临时的 home，库里有一个带模型的主代理 `main`。本计划的测试直接用它。
- `pkg/process/manage_kinds.go`：`kindAdmins` 里有模型服务、钩子、定时任务三类；`manageAdmin.ListKindOf` 把身份交给属于会话的类别，其它类别照旧回答。

### 本计划改动的位置（都是七份计划落地之后的行号）

| 位置 | 是什么 | 本计划做什么 |
| --- | --- | --- |
| `pkg/run/manage_kinds.go:78` `kindOps`，`:100` `kindWords`，`:109` `kindTitle`，`:120` `kindSummaries` | 四张表 | 各加一类 |
| `:201` `TaskSpec`、`:211` `KindOperation` | 入参结构和操作结构 | 多一个 `PrimaryAgentSpec` 和指向它的字段 |
| `:236` `kindDescriptions`，`:267` `kindFields` | `describe` 的两张表 | 各加一类 |
| `:306` `kindOperationOf` | 参数变成操作 | 多一条“别的类别的入参结构”规则和一个分支 |
| `:404` `taskOperationOf` | 最后一个操作函数 | 后面多一个 `agentOperationOf` |
| `pkg/run/manage_tools.go:165` `ManageWriteInput` | 写工具的入参 | `Op` 的枚举多三项，多一个 `primary_agent` 字段；`:320` 那条“MCP 的操作不接受别的类别的入参结构”的检查多一项 |
| `:147` `manageKindsRead`、`:148` `manageKindsWrite` | 工具说明里点名各类别的两句 | 各重写一遍 |
| `pkg/process/manage_kinds.go:33` | 引擎的登记表 | 多一行 |

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `(env).CreatePrimaryAgent`、`UpdatePrimaryAgent`、`DeletePrimaryAgent` | `pkg/process/primary_agents.go:82`、`:202`、`:255` | 506 的三个写入；创建会建工作区目录，三个都会让运行中的进程采纳这次写入 |
| `appcfg.ValidPrimaryAgentID(id)` | `pkg/config/load.go:1105` | `^[a-z][a-z0-9_-]{0,62}$` |
| `appcfg.IsReservedDefinitionID(id)` | `:989` | 内建子代理类型的名字 |
| `appcfg.Summary{ID, Name, Description, WorkspaceRoot, Active}` | `pkg/config/primary_agent.go:15` | 一个主代理在解析器里的样子；`resolver.All()` 只有主代理 |
| `(Resolver).Switch(id)` | `pkg/config/primary_agent.go:179` | 界面切换时调的那一个：写下活跃状态。只有测试用它来摆出“另一个是活跃的” |

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | Step 5 的那一条 | 5 条，全部 `--- PASS` |
| 工具侧的新测试 | Step 6 的第一条 | 3 条，全部 `--- PASS` |
| 之前的测试照旧 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/gateway ./pkg/state -count=1` | 四行 `ok` |
| 七个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/state` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/manage_agents.go`（新建）
- `pkg/process/manage_agents_test.go`（新建）
- `pkg/process/manage_kinds.go`（登记表加一行）
- `pkg/run/manage_kinds.go`、`pkg/run/manage_tools.go`、`pkg/run/manage_kinds_test.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/process/primary_agents.go`：本计划只调用它的三个写入和 `configAsWritten`。
- 切换：`agent_switch`、`handlePrimaryAgentSwitch`、`SwitchPrimaryAgent`、`process.SwitchAgent`、`process.ApplyAgent`、`pkg/turn/executor.go` 的 `/agent`，一个都不碰。
- 子代理定义：`pkg/gateway/subagents_api.go`，以及 `PrimaryAgentWrite` 里的子代理那一半字段。
- 三个界面的措辞：卡片还是 501 那一张，本计划不改任何 `.ts` 文件。
- `forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/507-agent-tools`，从**已经合入 497、499、501、502、503、505、506** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先改工具里不依赖别的包的表和入参（Step 1、Step 2），每一步做完包都能编译；再让参数变成操作（Step 3）；最后是引擎（Step 4、Step 5）和工具侧的测试（Step 6）。


### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/process/manage_kinds.go pkg/process/primary_agents.go pkg/process/primary_agents_test.go
ls pkg/process/manage_agents.go pkg/process/manage_agents_test.go
wc -l pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/process/manage_kinds.go
grep -c 'ManageOpTaskRun    = "task_run"' pkg/run/manage_kinds.go
grep -c 'func taskOperationOf(' pkg/run/manage_kinds.go
grep -c 'if in.Task != nil && kind != KindTasks {' pkg/run/manage_kinds.go
grep -c 'case KindTasks:' pkg/run/manage_kinds.go
grep -c 'in.Skill != nil || in.Model != nil || in.Hook != nil || in.Task != nil {' pkg/run/manage_tools.go
grep -c 'enum=task_run"' pkg/run/manage_tools.go
grep -c 'run.KindTasks:  taskAdmin{}' pkg/process/manage_kinds.go
grep -c 'func (env \*Environment) CreatePrimaryAgent(ctx context.Context, in PrimaryAgentWrite) (\*appcfg.Resolver, error)' pkg/process/primary_agents.go
grep -c 'func (env \*Environment) UpdatePrimaryAgent(ctx context.Context, id string, in PrimaryAgentWrite) (\*appcfg.Resolver, error)' pkg/process/primary_agents.go
grep -c 'func (env \*Environment) DeletePrimaryAgent(ctx context.Context, id string) (\*appcfg.Resolver, error)' pkg/process/primary_agents.go
grep -c 'func configAsWritten(' pkg/process/primary_agents.go
grep -c 'func primaryAgentEnvForTest(' pkg/process/primary_agents_test.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestPrimaryAgent|TestAgentWriteHelpers' -v 2>&1 | grep -cE '^--- PASS'
```

**Verify**：

- 第一条只列出 497、499、501、502、503、505、506 自己创建或改动的文件。多出任何一个，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条两行都是 `No such file or directory`。
- 第三条依次是 `866`、`463`、`66`。
- 第四到第十五条每条都返回 `1`：本计划接上去的十二个位置一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的 **Find** 块来“适配”。
- 第十六条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 最后一条是 `6`——506 的六条测试在改动之前就是绿的。

### Step 1: 工具的表里加上主代理

新建的操作常量：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
const (
	ManageOpTaskAdd    = "task_add"
	ManageOpTaskUpdate = "task_update"
	ManageOpTaskRemove = "task_remove"
	ManageOpTaskRun    = "task_run"
)
```

**Replace with**：

```go
const (
	ManageOpTaskAdd    = "task_add"
	ManageOpTaskUpdate = "task_update"
	ManageOpTaskRemove = "task_remove"
	ManageOpTaskRun    = "task_run"
)

// Primary agents (plan 507).
const (
	ManageOpAgentAdd    = "agent_add"
	ManageOpAgentUpdate = "agent_update"
	ManageOpAgentRemove = "agent_remove"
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
	ManageOpTaskAdd:         KindTasks,
	ManageOpTaskUpdate:      KindTasks,
	ManageOpTaskRemove:      KindTasks,
	ManageOpTaskRun:         KindTasks,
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
	ManageOpAgentAdd:        KindAgents,
	ManageOpAgentUpdate:     KindAgents,
	ManageOpAgentRemove:     KindAgents,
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
	KindTasks:  "scheduled task",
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
	KindAgents: "primary agent",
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
	KindTasks:  "Scheduled task change",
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
	KindAgents: "Primary agent change",
}
```



**Find**（恰好出现一次）：

```go
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
	KindHooks:  "the hooks that run on their own at lifecycle events: add one that runs a shell command, or remove one",
	KindTasks:  "the scheduled tasks of this conversation's project: add one, change it, remove it, or run it now",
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
	KindAgents: "the primary agents of this install: add one, change its name or description, or remove it",
}
```



入参结构 `PrimaryAgentSpec`，以及操作结构里指向它的那个字段：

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
	// Task is what a scheduled task's add or update names.
	Task *TaskSpec
	// Owner and Dir are the conversation that asks: the primary agent it
	// belongs to, and the directory it runs in. Only a kind that belongs to
	// a conversation reads them.
	Owner string
	Dir   string
}
```

**Replace with**：

```go
// PrimaryAgentSpec is what a primary agent's add or update names: how it is
// shown. The id is the name argument and never moves; on an update a field
// left out keeps its value.
type PrimaryAgentSpec struct {
	Name        string `json:"name,omitempty" jsonschema_description:"The name shown for the primary agent; optional"`
	Description string `json:"description,omitempty" jsonschema_description:"What the primary agent is for; optional"`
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
	// PrimaryAgent is what a primary agent's add or update names.
	PrimaryAgent *PrimaryAgentSpec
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
	KindTasks: {
		{"op": ManageOpTaskAdd, "needs": "name and task.schedule and task.prompt", "does": "adds a task that fires on that schedule; it registers this conversation's directory as a project when it is not one yet"},
		{"op": ManageOpTaskUpdate, "needs": "name (the task's id) and at least one field of task", "does": "changes the fields you send; an empty field keeps its value"},
		{"op": ManageOpTaskRemove, "needs": "name", "does": "removes the task"},
		{"op": ManageOpTaskRun, "needs": "name", "does": "starts one run now; stores nothing"},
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
	KindAgents: {
		{"op": ManageOpAgentAdd, "needs": "name (the new id); primary_agent.name and primary_agent.description optionally", "does": "adds a primary agent with a workspace of its own; it does not become the active one"},
		{"op": ManageOpAgentUpdate, "needs": "name and at least one of primary_agent.name, primary_agent.description", "does": "changes the fields you send; the id never moves"},
		{"op": ManageOpAgentRemove, "needs": "name", "does": "removes the primary agent; refused for the active one and for main"},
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
	KindTasks: {
		{"field": "name", "means": "with task_add, the task's name; with the others, the task's id as the list shows it"},
		{"field": "task.schedule", "means": "when it fires: in 30m, every 2h, daily at 9:00, weekdays at 6pm, 0 9 * * *, or 2026-12-31 10:00 for once; required when adding"},
		{"field": "task.prompt", "means": "what each fire is asked to do; required when adding"},
		{"field": "task.deliver", "means": "the channel the answer is posted to; empty for none"},
		{"field": "task.enabled", "means": "false pauses the task; leave it out to keep"},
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
	KindAgents: {
		{"field": "name", "means": "the primary agent's id as the list shows it; with agent_add, the id the new one gets: a lower-case letter, then lower-case letters, digits, _ or -, up to 63 characters"},
		{"field": "primary_agent.name", "means": "the name shown for it; optional"},
		{"field": "primary_agent.description", "means": "what it is for; optional"},
	},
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

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove,enum=task_add,enum=task_update,enum=task_remove,enum=task_run" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove,enum=task_add,enum=task_update,enum=task_remove,enum=task_run,enum=agent_add,enum=agent_update,enum=agent_remove" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	// Each spec is what one kind's operation names: a skill install, a model service's
	// add or update, a hook's add or removal, a scheduled task's add or update. An
	// operation takes the spec of its own kind and refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
	Hook  *HookSpec  `json:"hook,omitempty" jsonschema_description:"For hook_add and hook_remove only: the shell command the hook runs, and which calls it is for"`
	Task  *TaskSpec  `json:"task,omitempty" jsonschema_description:"For task_add and task_update only: the schedule, the prompt, and the task's other fields"`
```

**Replace with**：

```go
	// Each spec is what one kind's operation names: a skill install, a model service's
	// add or update, a hook's add or removal, a scheduled task's add or update, a
	// primary agent's add or update. An operation takes the spec of its own kind and
	// refuses any other.
	Skill        *SkillSpec        `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model        *ModelSpec        `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
	Hook         *HookSpec         `json:"hook,omitempty" jsonschema_description:"For hook_add and hook_remove only: the shell command the hook runs, and which calls it is for"`
	Task         *TaskSpec         `json:"task,omitempty" jsonschema_description:"For task_add and task_update only: the schedule, the prompt, and the task's other fields"`
	PrimaryAgent *PrimaryAgentSpec `json:"primary_agent,omitempty" jsonschema_description:"For agent_add and agent_update only: the name and the description the primary agent shows"`
```



MCP 的操作配上了别的类别的入参结构时照旧被拒绝，现在多一种：

**Find**（恰好出现一次）：

```go
	if in.Skill != nil || in.Model != nil || in.Hook != nil || in.Task != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no skill, model, hook or task: those belong to other kinds", in.Op)
	}
```

**Replace with**：

```go
	if in.Skill != nil || in.Model != nil || in.Hook != nil || in.Task != nil || in.PrimaryAgent != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no skill, model, hook, task or primary agent: those belong to other kinds", in.Op)
	}
```



工具说明里点名各类别的两句：

**Find**（恰好出现一次）：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys, hooks for the hooks that run on their own at lifecycle events, tasks for the scheduled tasks of this conversation's project"
```

**Replace with**：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys, hooks for the hooks that run on their own at lifecycle events, tasks for the scheduled tasks of this conversation's project, agents for the primary agents of this install"
```



**Find**（恰好出现一次）：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test), a hook (hook_add, hook_remove) or a scheduled task (task_add, task_update, task_remove, task_run)"
```

**Replace with**：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test), a hook (hook_add, hook_remove), a scheduled task (task_add, task_update, task_remove, task_run) or a primary agent (agent_add, agent_update, agent_remove)"
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- 两条都无输出、exit 0。

### Step 3: 参数变成操作

`pkg/run/manage_kinds.go`，回到这个文件。别的类别的入参结构配在主代理的操作上时被拒绝：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
	if in.Task != nil && kind != KindTasks {
		return op, fmt.Errorf("%s is not an operation on a scheduled task and takes no task", op.Op)
	}
```

**Replace with**：

```go
	if in.Task != nil && kind != KindTasks {
		return op, fmt.Errorf("%s is not an operation on a scheduled task and takes no task", op.Op)
	}
	if in.PrimaryAgent != nil && kind != KindAgents {
		return op, fmt.Errorf("%s is not an operation on a primary agent and takes no primary_agent", op.Op)
	}
```



**Find**（恰好出现一次）：

```go
	case KindTasks:
		return taskOperationOf(op, in)
```

**Replace with**：

```go
	case KindTasks:
		return taskOperationOf(op, in)
	case KindAgents:
		return agentOperationOf(op, in)
```



**Find**（恰好出现一次）：

```go
		op.Task = &spec
	}
	return op, nil
}
```

**Replace with**：

```go
		op.Task = &spec
	}
	return op, nil
}

// agentOperationOf settles what a primary agent's operation names: the id is
// the name, an add takes what it is shown, and an update the fields it
// changes.
func agentOperationOf(op KindOperation, in ManageWriteInput) (KindOperation, error) {
	if in.PrimaryAgent == nil && op.Op == ManageOpAgentUpdate {
		return op, fmt.Errorf("%s needs at least one field of the primary agent: primary_agent.name or primary_agent.description", op.Op)
	}
	if in.PrimaryAgent != nil && op.Op == ManageOpAgentRemove {
		return op, fmt.Errorf("%s takes a name and nothing else", op.Op)
	}
	if in.PrimaryAgent != nil {
		spec := *in.PrimaryAgent
		spec.Name = strings.TrimSpace(spec.Name)
		spec.Description = strings.TrimSpace(spec.Description)
		op.PrimaryAgent = &spec
	}
	return op, nil
}
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 2>&1 | tail -3
```

- `gofmt -l` 无输出；第二条最后一行是 `ok`。此时 `forebrain_manage`（`kind: agents`）还说“没有叫 agents 的类别是这里管的”——引擎那边还没有登记，Step 4 补上。

### Step 4: 引擎侧的回答

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_agents.go -->
```go
package process

// Primary agents: the tenants of an install, answered for the management tools
// (plan 507).
//
// A primary agent is one definition in the agents section of the state
// database, with a workspace of its own. The list is the web page's own read,
// and a change is made through the engine's three writes
// (pkg/process/primary_agents.go); this file only settles what a change would
// do, so it can be asked about, and then makes it.
//
// Only the presentation moves here — the name and the description — because
// the id is the tenant key and never moves. Making another agent the active
// one is not an operation of this kind: it rebuilds the runtime of a running
// process, which is not done from inside a turn.

import (
	"context"
	"errors"
	"fmt"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// The sentences an answer to the approval turns on, and a result repeats.
const (
	agentAddEffect    = "The list of primary agents has it from now on. It does not become the active one."
	agentUpdateEffect = "The list shows the new name or description from now on. Nothing else about it changes."
	agentRemoveEffect = "It leaves the list of primary agents. The workspace and the history it owns stay on disk."
)

// agentAdmin answers for the install's primary agents.
type agentAdmin struct{}

// agentResolver is the primary agents over the configuration as stored.
func agentResolver(ctx context.Context, env *Environment) (*appcfg.Resolver, error) {
	if env == nil {
		return nil, errNoEnvironment
	}
	cfg, err := configAsWritten(ctx, env)
	if err != nil {
		return nil, err
	}
	return appcfg.NewResolver(env.Root, &cfg)
}

// agentSummary is the one primary agent an id names, among the resolver's.
func agentSummary(resolver *appcfg.Resolver, id string) (appcfg.Summary, bool) {
	for _, summary := range resolver.All() {
		if summary.ID == id {
			return summary, true
		}
	}
	return appcfg.Summary{}, false
}

// agentWords names a primary agent on a card: its id, and the name it shows
// when it has one of its own.
func agentWords(summary appcfg.Summary) string {
	if name := strings.TrimSpace(summary.Name); name != "" && name != summary.ID {
		return summary.ID + " (" + name + ")"
	}
	return summary.ID
}

// agentEdited is the lines an edit moves: a field left out keeps its value,
// and one that already holds what was sent is not a change.
func agentEdited(id string, stored appcfg.Summary, spec *run.PrimaryAgentSpec) []run.SettingsChange {
	if spec == nil {
		return nil
	}
	var changes []run.SettingsChange
	if name := strings.TrimSpace(spec.Name); name != "" && name != stored.Name {
		changes = append(changes, run.SettingsChange{Path: "agent:" + id + " name", Before: stored.Name, After: name})
	}
	if description := strings.TrimSpace(spec.Description); description != "" && description != stored.Description {
		changes = append(changes, run.SettingsChange{Path: "agent:" + id + " description", Before: stored.Description, After: description})
	}
	return changes
}

// agentRemovable refuses the two primary agents that stay: the active one, and
// main. The engine's own removal refuses them too; refusing here means the
// question is never asked about a change that cannot be made.
func agentRemovable(stored appcfg.Summary) error {
	if stored.Active {
		return fmt.Errorf("%s is the active primary agent and cannot be removed: make another one active first", stored.ID)
	}
	if stored.ID == "main" {
		return errors.New("main is the default primary agent and cannot be removed")
	}
	return nil
}

func (agentAdmin) list(ctx context.Context, env *Environment) (map[string]any, error) {
	resolver, err := agentResolver(ctx, env)
	if err != nil {
		return nil, err
	}
	agents := make([]map[string]any, 0)
	for _, summary := range resolver.All() {
		agents = append(agents, map[string]any{
			"id": summary.ID, "name": summary.Name, "description": summary.Description,
			"active": summary.Active, "workspace_root": summary.WorkspaceRoot,
		})
	}
	return map[string]any{"agents": agents}, nil
}

func (a agentAdmin) plan(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	id := strings.TrimSpace(op.Name)
	if op.Op == run.ManageOpAgentAdd && !appcfg.ValidPrimaryAgentID(id) {
		return run.KindPlan{}, fmt.Errorf("%q is not a primary agent id: a lower-case letter, then lower-case letters, digits, _ or -, up to 63 characters", op.Name)
	}
	// A key naming a built-in subagent type is that type's install-wide default
	// definition, not a primary agent; the write refuses it, so the question
	// is never asked.
	if op.Op == run.ManageOpAgentAdd && appcfg.IsReservedDefinitionID(id) {
		return run.KindPlan{}, fmt.Errorf("%q names a built-in subagent type; choose a different id", id)
	}
	resolver, err := agentResolver(ctx, env)
	if err != nil {
		return run.KindPlan{}, err
	}
	stored, found := agentSummary(resolver, id)
	switch op.Op {
	case run.ManageOpAgentAdd:
		if found {
			return run.KindPlan{}, fmt.Errorf("the primary agent %s already exists; agent_update changes it", id)
		}
		changes := []run.SettingsChange{{Path: "agent:" + id, After: "add"}}
		if op.PrimaryAgent != nil {
			if name := strings.TrimSpace(op.PrimaryAgent.Name); name != "" {
				changes = append(changes, run.SettingsChange{Path: "agent:" + id + " name", After: name})
			}
			if description := strings.TrimSpace(op.PrimaryAgent.Description); description != "" {
				changes = append(changes, run.SettingsChange{Path: "agent:" + id + " description", After: description})
			}
		}
		return run.KindPlan{Changes: changes, Effect: agentAddEffect}, nil
	case run.ManageOpAgentUpdate:
		if !found {
			return run.KindPlan{}, fmt.Errorf("no primary agent named %q: forebrain_manage (action list, kind agents) has every one", id)
		}
		if changes := agentEdited(id, stored, op.PrimaryAgent); len(changes) > 0 {
			return run.KindPlan{Changes: changes, Effect: agentUpdateEffect}, nil
		}
		return run.KindPlan{Changes: []run.SettingsChange{{Path: "agent:" + id, Before: id, After: id, Unchanged: true}}}, nil
	case run.ManageOpAgentRemove:
		if !found {
			return run.KindPlan{}, fmt.Errorf("no primary agent named %q: forebrain_manage (action list, kind agents) has every one", id)
		}
		if err := agentRemovable(stored); err != nil {
			return run.KindPlan{}, err
		}
		return run.KindPlan{Changes: []run.SettingsChange{{Path: "agent:" + id, Before: agentWords(stored)}}, Effect: agentRemoveEffect}, nil
	default:
		return run.KindPlan{}, fmt.Errorf("no operation %q for primary agents", op.Op)
	}
}

func (a agentAdmin) apply(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	// Settled again against what is stored now, as every kind is.
	plan, err := a.plan(ctx, env, op)
	if err != nil {
		return run.KindOutcome{}, err
	}
	in := PrimaryAgentWrite{ID: strings.TrimSpace(op.Name)}
	if op.PrimaryAgent != nil {
		in.Name = strings.TrimSpace(op.PrimaryAgent.Name)
		in.Description = strings.TrimSpace(op.PrimaryAgent.Description)
	}
	if op.Op == run.ManageOpAgentUpdate {
		// The engine's edit stores the presentation it is handed. A field the
		// operation left out is handed back as it stands, so it keeps its value
		// — which is what the card said, since it listed only what moves.
		resolver, err := agentResolver(ctx, env)
		if err != nil {
			return run.KindOutcome{}, err
		}
		stored, found := agentSummary(resolver, in.ID)
		if !found {
			return run.KindOutcome{}, fmt.Errorf("no primary agent named %q: forebrain_manage (action list, kind agents) has every one", in.ID)
		}
		if in.Name == "" {
			in.Name = stored.Name
		}
		if in.Description == "" {
			in.Description = stored.Description
		}
	}
	resolver, err := agentWrite(ctx, env, op, in)
	if err != nil {
		// A refusal comes back as the sentence the web's routes answer with.
		return run.KindOutcome{}, err
	}
	entry := map[string]any{"id": in.ID}
	if summary, found := agentSummary(resolver, in.ID); found {
		entry = map[string]any{
			"id": summary.ID, "name": summary.Name, "description": summary.Description, "active": summary.Active,
		}
	} else if op.Op == run.ManageOpAgentRemove {
		entry["removed"] = true
	}
	return run.KindOutcome{Effect: plan.Effect, Entry: entry}, nil
}

// agentWrite is the engine's own write for the operation: the same three
// methods the web's routes call, so every surface makes the same change
// through the same checks.
func agentWrite(ctx context.Context, env *Environment, op run.KindOperation, in PrimaryAgentWrite) (*appcfg.Resolver, error) {
	switch op.Op {
	case run.ManageOpAgentAdd:
		return env.CreatePrimaryAgent(ctx, in)
	case run.ManageOpAgentUpdate:
		return env.UpdatePrimaryAgent(ctx, in.ID, in)
	default:
		return env.DeletePrimaryAgent(ctx, in.ID)
	}
}
```
<!-- END FILE: pkg/process/manage_agents.go -->


把它登记进引擎的表（整张表重写一遍，因为新条目让对齐变了）：

`pkg/process/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
	run.KindHooks:  hookAdmin{},
	run.KindTasks:  taskAdmin{},
}
```

**Replace with**：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
	run.KindHooks:  hookAdmin{},
	run.KindTasks:  taskAdmin{},
	run.KindAgents: agentAdmin{},
}
```



**Verify**：

```bash
gofmt -l pkg/process pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process ./pkg/run
```

- 两条都无输出、exit 0。

### Step 5: 引擎侧的测试

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_agents_test.go -->
```go
package process

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

// agentFixture is the primary-agent kind over an environment that holds main
// — the active one — and one more primary agent, helper.
type agentFixture struct {
	env *Environment
}

func newAgentFixture(t *testing.T) *agentFixture {
	t.Helper()
	f := &agentFixture{env: primaryAgentEnvForTest(t)}
	_, err := f.env.CreatePrimaryAgent(context.Background(), PrimaryAgentWrite{ID: "helper", Name: "Helper", Description: "extra hands"})
	require.NoError(t, err)
	return f
}

// add is "add a primary agent called id, shown as name".
func (f *agentFixture) add(id, name, description string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpAgentAdd, Kind: run.KindAgents, Name: id,
		PrimaryAgent: &run.PrimaryAgentSpec{Name: name, Description: description}}
}

// edit is "change the primary agent id's presentation".
func (f *agentFixture) edit(id, name, description string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpAgentUpdate, Kind: run.KindAgents, Name: id,
		PrimaryAgent: &run.PrimaryAgentSpec{Name: name, Description: description}}
}

// remove is "remove the primary agent id".
func (f *agentFixture) remove(id string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpAgentRemove, Kind: run.KindAgents, Name: id}
}

func (f *agentFixture) plan(t *testing.T, op run.KindOperation) run.KindPlan {
	t.Helper()
	plan, err := agentAdmin{}.plan(context.Background(), f.env, op)
	require.NoError(t, err)
	return plan
}

func (f *agentFixture) refused(t *testing.T, op run.KindOperation, words string) {
	t.Helper()
	_, err := agentAdmin{}.plan(context.Background(), f.env, op)
	require.ErrorContains(t, err, words)
}

func (f *agentFixture) apply(t *testing.T, op run.KindOperation) run.KindOutcome {
	t.Helper()
	outcome, err := agentAdmin{}.apply(context.Background(), f.env, op)
	require.NoError(t, err)
	return outcome
}

// shown is how a primary agent is stored: its name and its description.
func (f *agentFixture) shown(t *testing.T, id string) (string, string) {
	t.Helper()
	stored, err := f.env.ComposedPersistedConfig(context.Background())
	require.NoError(t, err)
	definition, found := stored.Agents.Definitions[id]
	require.True(t, found, "the primary agent %s is not stored", id)
	return definition.DisplayName, definition.Description
}

// activate makes id the active primary agent the way a surface's switch does.
func (f *agentFixture) activate(t *testing.T, id string) {
	t.Helper()
	resolver, err := agentResolver(context.Background(), f.env)
	require.NoError(t, err)
	_, err = resolver.Switch(id)
	require.NoError(t, err)
}

// The list is the primary agents with the active one marked; a subagent
// definition is no primary agent and is not in it.
func TestPrimaryAgentsAreListedWithTheActiveOneMarked(t *testing.T) {
	ctx := context.Background()
	f := newAgentFixture(t)
	subagent := false
	_, err := f.env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "auditor", Primary: &subagent, SystemPrompt: "You audit."})
	require.NoError(t, err)

	listed, err := agentAdmin{}.list(ctx, f.env)
	require.NoError(t, err)
	agents, ok := listed["agents"].([]map[string]any)
	require.True(t, ok, "%v", listed)
	require.Len(t, agents, 2)
	require.Equal(t, map[string]any{
		"id": "main", "name": "", "description": "", "active": true, "workspace_root": filepath.Join(f.env.Root, "workspace"),
	}, agents[0])
	require.Equal(t, "helper", agents[1]["id"])
	require.Equal(t, "Helper", agents[1]["name"])
	require.Equal(t, false, agents[1]["active"])

	_, err = agentAdmin{}.list(ctx, nil)
	require.EqualError(t, err, "no environment is bound")
}

// Everything an add may get wrong is refused before anyone is asked, and an
// add that is asked about is only a question: nothing is stored yet.
func TestAgentAddIsSettledBeforeItIsAskedAbout(t *testing.T) {
	f := newAgentFixture(t)
	f.refused(t, f.add("helper", "Again", ""), "the primary agent helper already exists; agent_update changes it")
	f.refused(t, f.add("Bad ID", "", ""), `"Bad ID" is not a primary agent id`)
	f.refused(t, f.add("explore", "", ""), `"explore" names a built-in subagent type; choose a different id`)
	f.refused(t, run.KindOperation{Op: "agent_switch", Kind: run.KindAgents, Name: "helper"}, `no operation "agent_switch" for primary agents`)

	plan := f.plan(t, f.add(" reviewer ", " Reviewer ", " reads changes "))
	require.Equal(t, []run.SettingsChange{
		{Path: "agent:reviewer", After: "add"},
		{Path: "agent:reviewer name", After: "Reviewer"},
		{Path: "agent:reviewer description", After: "reads changes"},
	}, plan.Changes)
	require.Equal(t, agentAddEffect, plan.Effect)
	stored, err := f.env.ComposedPersistedConfig(context.Background())
	require.NoError(t, err)
	_, found := stored.Agents.Definitions["reviewer"]
	require.False(t, found, "planning must not store the primary agent")
	require.NoDirExists(t, filepath.Join(f.env.Root, "workspaces", "reviewer"))
}

// An approved add goes through the engine's own write: the definition is
// stored, the workspace is there, the active agent did not move, and the
// answer says so.
func TestAgentAddStoresThroughTheEnginesWrite(t *testing.T) {
	f := newAgentFixture(t)
	op := f.add("reviewer", "Reviewer", "reads changes")

	outcome := f.apply(t, op)
	name, description := f.shown(t, "reviewer")
	require.Equal(t, "Reviewer", name)
	require.Equal(t, "reads changes", description)
	require.DirExists(t, filepath.Join(f.env.Root, "workspaces", "reviewer", "skills"))
	require.Equal(t, agentAddEffect, outcome.Effect)
	require.Equal(t, map[string]any{"id": "reviewer", "name": "Reviewer", "description": "reads changes", "active": false}, outcome.Entry)

	// Between the question and the answer the write may have become
	// impossible: the apply settles it again and refuses.
	_, err := agentAdmin{}.apply(context.Background(), f.env, f.add("reviewer", "Again", ""))
	require.ErrorContains(t, err, "the primary agent reviewer already exists; agent_update changes it")
}

// An edit lists only the fields that move, refuses to ask about an edit that
// changes nothing, and stores what it listed.
func TestAgentEditListsOnlyWhatMoves(t *testing.T) {
	f := newAgentFixture(t)
	f.refused(t, f.edit("never-created", "x", ""), `no primary agent named "never-created"`)

	same := f.plan(t, f.edit("helper", "Helper", "extra hands"))
	require.Equal(t, []run.SettingsChange{{Path: "agent:helper", Before: "helper", After: "helper", Unchanged: true}}, same.Changes)

	moved := f.plan(t, f.edit("helper", "", "reads changes"))
	require.Equal(t, []run.SettingsChange{{Path: "agent:helper description", Before: "extra hands", After: "reads changes"}}, moved.Changes)
	require.Equal(t, agentUpdateEffect, moved.Effect)

	outcome := f.apply(t, f.edit("helper", "Extra hands", ""))
	name, description := f.shown(t, "helper")
	require.Equal(t, "Extra hands", name)
	require.Equal(t, "extra hands", description, "a field left out keeps its value")
	require.Equal(t, agentUpdateEffect, outcome.Effect)
	require.Equal(t, "Extra hands", outcome.Entry["name"])
}

// A removal is refused for the active agent and for main before anyone is
// asked; the others go, and what they own stays on disk.
func TestAgentRemovalKeepsTheActiveAndTheDefault(t *testing.T) {
	f := newAgentFixture(t)
	f.refused(t, f.remove("main"), "main is the active primary agent and cannot be removed: make another one active first")
	f.refused(t, f.remove("never-created"), `no primary agent named "never-created"`)

	plan := f.plan(t, f.remove("helper"))
	require.Equal(t, []run.SettingsChange{{Path: "agent:helper", Before: "helper (Helper)"}}, plan.Changes)
	require.Equal(t, agentRemoveEffect, plan.Effect)

	outcome := f.apply(t, f.remove("helper"))
	require.Equal(t, map[string]any{"id": "helper", "removed": true}, outcome.Entry)
	_, err := os.Stat(filepath.Join(f.env.Root, "workspaces", "helper"))
	require.NoError(t, err, "the workspace a removed agent owned stays on disk")

	// main is kept even once it is no longer the active one.
	_, err = f.env.CreatePrimaryAgent(context.Background(), PrimaryAgentWrite{ID: "reviewer"})
	require.NoError(t, err)
	f.activate(t, "reviewer")
	f.refused(t, f.remove("main"), "main is the default primary agent and cannot be removed")
}
```
<!-- END FILE: pkg/process/manage_agents_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestPrimaryAgentsAreListed|TestAgentAdd|TestAgentEdit|TestAgentRemoval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 5 条 `--- PASS`，最后一行 `ok`。这些测试不启动任何运行器，也不切换任何界面：`TestAgentRemovalKeepsTheActiveAndTheDefault` 用解析器的 `Switch` 摆出“另一个主代理是活跃的”，写的只是临时 home 里的一个状态文件。

### Step 6: 工具侧的测试

追加在 `pkg/run/manage_kinds_test.go` 的末尾：

`pkg/run/manage_kinds_test.go`：

**Find**（恰好出现一次）：

```go
		t.Fatal("RegisterManageTools no longer registers both tools")
	}
}
```

**Replace with**：

```go
		t.Fatal("RegisterManageTools no longer registers both tools")
	}
}

// agentsPortFake is the composition root's part of the port for the primary
// agents: it answers the listing the engine would.
type agentsPortFake struct {
	kindPortFake
}

func (f *agentsPortFake) ListKind(_ context.Context, kind string) (map[string]any, error) {
	if kind != KindAgents {
		return nil, errors.New("the fake knows no kind named " + kind)
	}
	return map[string]any{"agents": []map[string]any{{"id": "main", "active": true}, {"id": "helper", "name": "Helper"}}}, nil
}

// The read lists the primary agents with the active one marked, and describes
// what a change to one may name — the three operations among them.
func TestPrimaryAgentsAreListedAndDescribed(t *testing.T) {
	read, _ := registerKindPortToolsForTest(t, &agentsPortFake{}, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"agents"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	agents := kindListedForTest(t, exec.Result.(string), "agents")
	if len(agents) != 2 || agents[0]["id"] != "main" || agents[0]["active"] != true || agents[1]["name"] != "Helper" {
		t.Fatalf("agents = %v", agents)
	}
	exec, err = read.Execute(context.Background(), `{"action":"describe","kind":"agents"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	for _, wanted := range []string{`"kind":"agents"`, ManageOpAgentAdd, ManageOpAgentUpdate, ManageOpAgentRemove, "primary_agent.name", "primary_agent.description"} {
		if !strings.Contains(exec.Result.(string), wanted) {
			t.Fatalf("describe does not carry %s:\n%s", wanted, exec.Result)
		}
	}
}

// An add is asked about on the engine's own lines and stored through the port
// once it is approved. The id is the name, and the spec is trimmed on the way.
func TestAgentAddAsksThenStoresThroughThePort(t *testing.T) {
	const effect = "The list of primary agents has it from now on. It does not become the active one."
	admin := &agentsPortFake{kindPortFake: kindPortFake{kind: KindAgents,
		plan:    KindPlan{Changes: []SettingsChange{{Path: "agent:reviewer", After: "add"}, {Path: "agent:reviewer name", After: "Reviewer"}}, Effect: effect},
		outcome: KindOutcome{Effect: effect, Entry: map[string]any{"id": "reviewer", "name": "Reviewer"}}}}
	hook := &approvalRaisingHook{}
	_, write := registerKindPortToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"op":"agent_add","name":" reviewer ","primary_agent":{"name":" Reviewer "}}`

	var rae *tool.RequiresActionError
	if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if len(admin.planned) != 1 || len(admin.applied) != 0 {
		t.Fatalf("planned %+v, applied %+v; asking must plan and not apply", admin.planned, admin.applied)
	}
	planned := admin.planned[0]
	if planned.Op != ManageOpAgentAdd || planned.Kind != KindAgents || planned.Name != "reviewer" ||
		planned.PrimaryAgent == nil || planned.PrimaryAgent.Name != "Reviewer" {
		t.Fatalf("the engine was asked to plan %+v", planned)
	}
	if stringFromTestAny(hook.last["title"]) != "Primary agent change" || stringFromTestAny(hook.last["justification"]) != effect ||
		len(settingsChangesOf(hook.last["changes"])) != 2 {
		t.Fatalf("the question must carry the engine's lines, the kind's title and its sentence: %v", hook.last)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || hook.called() != 1 || !strings.Contains(exec.Result.(string), `"id":"reviewer"`) {
		t.Fatalf("applied %+v, asked %d times, result %s; want one apply, one question, the engine's entry", admin.applied, hook.called(), exec.Result)
	}
}

// An agent operation without an id names nothing, an update with no field
// changes nothing; and a spec of another kind, or a primary agent's spec on
// another kind's operation, is refused before the engine is consulted.
func TestAgentOperationsRefuseWhatTheyCannotName(t *testing.T) {
	asked := 0
	counting := func(context.Context, string, any) (string, bool, error) { asked++; return "a", true, nil }
	admin := &agentsPortFake{kindPortFake: kindPortFake{kind: KindAgents}}
	_, write := registerKindPortToolsForTest(t, admin, counting, nil)
	for name, arguments := range map[string]string{
		"no id":                          `{"op":"agent_add","primary_agent":{"name":"Reviewer"}}`,
		"an update with no field":        `{"op":"agent_update","name":"helper"}`,
		"a removal with a spec":          `{"op":"agent_remove","name":"helper","primary_agent":{"name":"x"}}`,
		"an MCP op with a primary agent": `{"op":"mcp_remove","name":"web","primary_agent":{"name":"x"}}`,
		"a hook op with a primary agent": `{"op":"hook_add","name":"PreToolUse","hook":{"command":"npm test"},"primary_agent":{"name":"x"}}`,
		"an agent op with a task":        `{"op":"agent_add","name":"reviewer","task":{"schedule":"daily at 9:00","prompt":"x"}}`,
		"an agent op with a model":       `{"op":"agent_remove","name":"helper","model":{"model":"gpt"}}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if asked != 0 || len(admin.planned) != 0 {
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, admin.planned)
	}
}
```



**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestPrimaryAgentsAreListedAndDescribed|TestAgentAddAsksThenStoresThroughThePort|TestAgentOperationsRefuseWhatTheyCannotName' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 2>&1 | grep -E '^(--- FAIL|FAIL|ok)'
```

- 第一条是 3 条 `--- PASS` 加一行 `ok`。
- 第二条无输出。
- 第三条没有 `--- FAIL`，最后一行 `ok`。503 的 `TestHookOperationsRefuseWhatTheyCannotName` 和 505 的 `TestTaskOperationsRefuseWhatTheyCannotName` 都在内——Step 2 重写了它们守着的那条检查。

### Step 7: 收尾验证

```bash
gofmt -l pkg/process pkg/run
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做一次反证。在 `pkg/process/manage_agents.go` 的 `apply` 里找到这三行（**以 `if in.Description == "" {` 开头，整个文件里只有这一处**）：

```go
		if in.Description == "" {
			in.Description = stored.Description
		}
```

把它们临时删掉，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestAgentEditListsOnlyWhatMoves'
```

应当 `FAIL`，报 `a field left out keeps its value`——只改名字的一次修改把描述清空了，而卡片上并没有这一行；把三行放回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. 在任何一端说“帮我建一个叫 reviewer 的主代理，名字叫 Reviewer，专门看代码变更”。模型先调 `forebrain_manage`（`kind: agents`），再调 `forebrain_manage_write`（`op: agent_add`）。卡片上是 `agent:reviewer  (unset) → add`、`agent:reviewer name  (unset) → Reviewer`、`agent:reviewer description  (unset) → 专门看代码变更` 和“列表里有了它，它不会变成活跃的那个”。批准之后 web 的代理面板里能看到它，`<home>/workspaces/reviewer/skills` 存在，当前的主代理没有变。
2. 说“把 reviewer 的描述改成只看 Go 的变更”：卡片上只有 `description` 那一行；批准之后它的名字还在。
3. 说“把 reviewer 删掉”：卡片上一行，句子说它的工作区和历史留在磁盘上。批准之后列表里没有它，目录还在。
4. 说“把现在这个主代理删掉”、“把 main 删掉”、“再建一个叫 explore 的”：都没有卡片，直接被拒绝，各有一句说得清的理由。
5. 让同一个会话在 web 页面上先删掉 reviewer，再说“把 reviewer 改个名字”：被拒绝，说找不到这个主代理。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/manage_agents.go pkg/process/manage_agents_test.go` 依次是 222、194（逐字节照抄所以是精确值）
- [ ] `grep -c 'run.KindAgents: agentAdmin{}' pkg/process/manage_kinds.go` 返回 `1`
- [ ] `grep -c 'in.Task != nil || in.PrimaryAgent != nil {' pkg/run/manage_tools.go` 返回 `1`
- [ ] `grep -c 'func agentOperationOf(' pkg/run/manage_kinds.go` 返回 `1`
- [ ] Step 5 的 5 条、Step 6 的 3 条新测试全部 PASS
- [ ] 506 的六条、503 和 505 各自那条“拒绝说不清的操作”的测试，在断言未改的前提下 PASS
- [ ] Step 7 的反证做过：删掉之后红，放回去之后绿
- [ ] `gofmt -l pkg/process pkg/run` 无输出
- [ ] `go vet` 对五个包 exit 0
- [ ] 七个包的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的十二个签名检查里任何一条不是 `1`，或者改动之前 506 的六条测试不是全绿。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查列出了 Scope 和签名检查所列文件之外的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 6 之后 497、499、501、502、503、505、506 的任何一条测试失败。**不要修改它们的断言**。
- `pkg/architecture` 报任何一条。`pkg/process/manage_agents.go` 只允许引用 `pkg/process` 已经在引用的包。
- 你想加一个切换主代理的操作、想让工具也能建子代理定义、想让一次修改把某个字段清空，或者想改一条拒绝语、卡片上的某一句话。那都是行为变化，要另立计划。
- 你想在 `pkg/process/primary_agents.go` 里改那三个写入。本计划只调用它们。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **引擎的修改是“给什么存什么”，工具负责补齐**。`agentAdmin.apply` 在修改时把留空的字段按原值填回去再交给 `UpdatePrimaryAgent`，因为卡片只列了会动的字段。要给主代理多加一个能改的字段，有三处要一起动：`PrimaryAgentSpec`（工具的入参）、`agentEdited`（卡片的行）、`apply` 里的补齐。
- **工具清不掉一个字段**。发空字符串等于“不改”。要清空名称或描述，去 web 的代理面板。
- **两个拒绝的地方**。`plan` 在询问之前拒绝，让卡片只问做得成的事；引擎的三个方法在动手时还会拒绝一次（比如问过之后别处正好建了同名的）。后者的句子原样回到模型手里。
- **明确推迟的后续项**：
  1. **切换**。已经想清楚的形状：工具在一轮里只**记下**“这一轮结束后切到 X”，由界面在那一轮结束时调它自己的 `SwitchPrimaryAgent`——`/agent` 走的同一个入口（`pkg/turn` 的 `AgentSlashHandler`：终端是 `ChatSession.SwitchPrimaryAgent`，web 和 VS Code 是网关的 `Server.SwitchPrimaryAgent`）。落点和 `turn.Service` 的 `configSync` 是同一类（`pkg/turn/service.go:93`，每一轮开始前的那一个钩子）：需要的是“每一轮结束之后”的那一个。**不能**在工具调用里直接调 `process.ApplyAgent`——它重新绑定会话库、重载运行器的工具状态，而这一轮还在用它们。
  2. **子代理定义**的增删改。
  3. 终端卡片上给这些行配中文标签——与 497 的推迟项是同一件事。

## Implementation Status

（执行者完成后填写：提交哈希、Step 7 反证的两次结果、七个包的结果、`./...` 全量的结果。）
