# Plan 511: Switching the active primary agent through the conversation — the turn asks, the surface switches before the next turn

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划新增 `agent_switch` 内置工具并在三端轮次边界接线，违反「禁止额外新增任何内置工具」且属引擎改动。切换主代理今天已有：终端 `/agent`（`process.SwitchAgent`/`ApplyAgent`）与网关 `POST /api/agents/primary/switch`。重写后的 [495](495-forebrain-guide-skill.md) 经这两条现有路径切换，并警告这是安装级、影响所有会话；外部写 `state/primary-agent.json` 不会重绑运行时，禁止当作切换。不实施。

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
> [507](507-agent-tools.md)** (and through 507 on 506, 497, 499, 501, 502, 503,
> 505). Every **Find** block below is the text as it stands *after they have
> landed*. Step 0 refuses to start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 0d0c69bf..HEAD -- pkg/process/open.go pkg/process/detached_turn.go pkg/process/manage_agents.go pkg/process/manage_agents_test.go pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/tui/chat_session.go pkg/gateway/serve_run.go pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go`
> The lines may list the files those plans created or changed. Anything else means
> an in-scope file changed since this plan was written — run the signature checks in
> Step 0 and read "Current state" against the live code before proceeding; on a
> mismatch treat it as a STOP condition. An edit whose **Find** block does not occur
> exactly once is the same signal.
>
> **Do not widen this plan**: no switch made inside a turn, no new entry point for
> `/agent`, no change to what a switch rebinds, no `.ts` file.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：主代理做“列出 + 切换 + 增删改”
- **Effort**: M
- **Risk**: MEDIUM — 一个新的时刻被第一次用上：一轮结束之后、下一轮开始之前。三个界面各接一处
- **Depends on**: [508](508-detached-turns-engine.md)、[507](507-agent-tools.md)
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版里“切换”那一句
- **Category**: feature (agent capability)
- **Planned at**: commit `0d0c69bf`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按 497–510 的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加到 `0d0c69bf` 的构建上；主检出零写入）：按十一份文档依次回放：497–510 回放出它们的文件，再把本计划叠上去——21 处 Find / Replace 和 4 个新文件是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 15 个文件与测试所用副本逐字节相同。用 `go test -overlay` 把十一份计划的 Go 文件一起叠加到 `0d0c69bf` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state`、`./pkg/architecture`、`./pkg/turn`、`./pkg/appserver` 九个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到（挂的是 497–507 的四个工具）。7 条新测试逐条 PASS（引擎 3 条、工具 2 条、终端 1 条、网关 1 条）。反证做过三次：删掉 `apply` 里记下请求的那一行，`TestAgentSwitchIsRecordedForTheNextTurn` 变红；去掉终端里“定时任务还在跑就等一等”那半个条件，`TestASwitchAskedForThroughTheToolsWaitsForTheTurnBoundary` 变红（报 `the switch waits for the scheduled turn`）；让 `plan` 不再检查“没人看着”，`TestADetachedRunCannotSwitchTheActiveAgent` 变红；改回去三条都绿。干跑抓到并修掉了计划自身的两处毛病，都是测试：一条测试断言“切换到已经是活跃的那个代理”之后没有请求留下，而 `apply` 当时无条件记了请求——现在没有变化就不记；507 的一条测试拿 `agent_switch` 当“不存在的操作”的例子，这个操作现在存在了，例子换成一个永远不会有的名字（计划里明说的一处例外，505 对 501 做过同样的事）。**没有跑的**：`./...` 全量；一次真实的切换（干跑里的测试直接调轮次边界上的那两个函数，跑在临时 home 上，切换的是测试夹具里的主代理）；以及 Test plan 一节需要真人的六条。**本计划不做的**：在这一轮结束的时候立刻切换；在一轮中间切换；web 上别的对话正在跑时让切换等它们结束

## Why this matters

主代理的“列出”和“增删改”是 [507](507-agent-tools.md)。“切换”当时被留下，因为它和别的不一样：切换会重建一个正在运行的进程的运行时——运行器写库用的存储、它加载的工具、沙箱对各个工作区的看法。`process.ApplyAgent` 的注释写得很清楚，它调完之后不该接着服务这一轮。而工具调用恰好发生在一轮中间。

所以今天只能在两轮之间切换：`/agent`。用户在会话里说“切到 reviewer 那个主代理”，模型只能回答“请用 `/agent`”。

本计划之后，模型调 `forebrain_manage_write`（`op: agent_switch`），用户看到一张卡片——哪个主代理成为活跃的，从哪个切过去——批准之后：

- 这一轮**只记下**这个请求，别的什么都不动；模型读到“下一轮开始之前生效”。
- 界面在**下一轮开始之前**执行切换，走的就是 `/agent` 走的那个入口：终端是 `ChatSession.SwitchPrimaryAgent`，web 和 VS Code 是网关的 `Server.SwitchPrimaryAgent`。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| **切换发生在“下一轮开始之前”，不是“这一轮结束的时候”** | 三个界面都在每轮开始前做同一件事：采纳最新的配置（`turn.Service` 的 `configSync`）。那是唯一一个现成的、所有界面都有的、保证在两轮之间的时刻。“这一轮结束时”在终端和 web 里各有好几个收尾点，而且收尾还会写旧代理的转录——在那之前换掉运行器，写的就是新代理的库 |
| 请求记在环境上（`Environment.RequestAgentSwitch` / `TakeAgentSwitch`），**一个进程一条，后到的覆盖先到的，取一次就忘** | 活跃的主代理一个进程只有一个。两个界面同时到轮次边界，只有一个拿到它 |
| 卡片上写的是“下一轮开始之前生效”，不是“立即” | 卡片不能说谎。模型读到的也是这一句 |
| 请求之前就拒绝做不成的事：不存在的主代理、已经是活跃的那个（没有变化）、**没人看着的一轮**（定时任务、心跳、自动续跑） | 切换是改一个人的工作环境。没人看着的那一轮没有人能看卡片 |
| “没人看着”靠 508 的运行器在运行上下文上留的一个记号（`DetachedTurnTrigger`） | 工具调用的上下文是从运行的上下文派生的。不在上下文上留记号就得去查库，而记号是现成的、同步的 |
| 终端里，一个还在跑的定时任务**挡住**切换，等下一个轮次边界 | 定时任务跑在上一个代理的运行时上，切换会把它拆掉 |
| 切换失败：如实报告（终端在屏幕上说一行，网关写日志），**请求丢掉，不重试**，也不让用户的消息因为这一条而失败 | 下一条消息是用户发的，不该被一个之前同意过的切换拖垮 |
| 终端和 VS Code 都不用新入口：它们本来就有的那一个 | 切换要重绑什么（渠道、调度器、文件根目录、项目登记表……）是界面自己的事，一个字不改 |
| 网关里，切换时别的对话可能正在跑——这和今天从 web 页面用 `/agent` 是同一个情形 | 本计划没有让它更糟：多会话的网关本来就在任意时刻接受 `/agent`。写在这里，是为了让下一个人知道 |

## Current state

### 507、508、510 留下的、本计划接上去的东西

- `pkg/process/manage_agents.go`（507）：`agentAdmin` 的 `list` / `plan` / `apply`；`plan` 对 `agent_add` / `agent_update` / `agent_remove` 三种操作各有一支。它的文件头注释写着“切换不是这一类的操作”——本计划改的就是这一句。
- `pkg/process/primary_agents.go`（506）：三个写入和 `configAsWritten`。
- `pkg/process/detached_turn.go`（508）：`runDetachedTurn` 组装运行上下文 `agCtx`。
- `pkg/tui/standing_work.go`（510）：`standingWork` 和它的 `control`；`ChatSession.standing`。
- `/agent`：`pkg/turn/model.go:373` 的 `AgentSlashHandler`，终端在 `pkg/tui/chat_slash.go:581`，网关在 `pkg/gateway/slash_handlers.go:327`。本计划只调用它们。
- 507 的一条测试（`TestAgentAddIsSettledBeforeItIsAskedAbout`）拿 `agent_switch` 当“不存在的操作”的例子。**本计划明说的一处例外**：例子换成一个永远不会有的名字（`agent_teleport`）。505 对 501 做过同样的事。

### 本计划改动的位置（都是 507–510 落地之后的行号）

| 位置 | 是什么 | 本计划做什么 |
| --- | --- | --- |
| `pkg/process/open.go:168` `OnSubagentExecution` 之后 | `Environment` 的字段 | 多一条等待中的请求和它的锁 |
| `pkg/process/detached_turn.go` `runDetachedTurn` 装完审批的缝之后 | 运行上下文 | 留一个“没人看着”的记号 |
| `pkg/process/manage_agents.go:12` 文件头、`:28` 那一组句子、`:151` `plan` 的分支、`:164` `apply` | 主代理这一类 | 多一个操作 |
| `pkg/run/manage_kinds.go:77` 常量、`:103` `kindOps`、`:138` `kindSummaries`、`:287` `kindDescriptions`、`:320` `kindFields`、`:468` `agentOperationOf` | 工具的表 | 各加上这一种操作 |
| `pkg/run/manage_tools.go:166` `Op` 的枚举、`:148` `manageKindsWrite` | 写工具的入参和说明 | 多一项 |
| `pkg/tui/chat_session.go:997` `syncConfigAtBoundary` | 终端每轮开始前做的事 | 先执行一个等待中的切换 |
| `pkg/gateway/serve_run.go:113` `WithConfigSync` | 网关每轮开始前做的事 | 同上 |
| `pkg/gateway/agents_api.go:261` `agentSwitchDeps` 之前 | 网关切换的代码 | 多一个在轮次边界调用的函数 |

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `(ChatSession).SwitchPrimaryAgent(ctx, id)` | `pkg/tui/chat_slash.go:581` | `/agent` 在终端的入口：`process.SwitchAgent` 加终端自己的两步 |
| `(Server).SwitchPrimaryAgent(ctx, id)` | `pkg/gateway/slash_handlers.go:327` | `/agent` 在网关的入口：`resolver.Switch` 加 `applyPrimaryAgent`（它重绑渠道、调度器，并发出“主代理已切换”的通知） |
| `(Resolver).Active()` | `pkg/config/primary_agent.go` | 现在是活跃的那个 |
| `(run.Controller).Active()` | `pkg/run/controller.go:469` | 这个控制器里还有几个运行 |

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 工具侧的新测试 | Step 1 的那一条 | 2 条，全部 `--- PASS` |
| 引擎侧的新测试 | Step 2 的那一条 | 3 条，全部 `--- PASS` |
| 终端与网关的新测试 | Step 3、Step 4 的那两条 | 各一条 `--- PASS` |
| 八个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tool ./pkg/safety ./pkg/state ./pkg/turn ./pkg/appserver -count=1` | 八行 `ok` |
| 九个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1` | 全部 `ok` |
| 格式 | `gofmt -l pkg/process pkg/run pkg/tui pkg/gateway` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/tui ./pkg/gateway` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/agent_switch_request.go`、`pkg/process/agent_switch_request_test.go`（新建）
- `pkg/tui/agent_switch.go`、`pkg/tui/agent_switch_test.go`（新建）
- `pkg/process/open.go`、`pkg/process/detached_turn.go`、`pkg/process/manage_agents.go`
- `pkg/process/manage_agents_test.go`（**只改一行**：那个例子的名字）
- `pkg/run/manage_kinds.go`、`pkg/run/manage_tools.go`、`pkg/run/manage_kinds_test.go`
- `pkg/tui/chat_session.go`、`pkg/gateway/serve_run.go`、`pkg/gateway/agents_api.go`、`pkg/gateway/agents_api_test.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `process.ApplyAgent`、`process.SwitchAgent`（`pkg/process/agent_switch.go`）、两个 `SwitchPrimaryAgent`、`applyPrimaryAgent`：切换本身一个字不改。
- `pkg/turn/submit.go`：本计划用的 `configSync` 是它已有的。
- `pkg/tui/standing_work.go`、`pkg/tui/chat_slash.go`：只调用它们已有的东西。
- 心跳的操作、子代理定义的增删改。
- 三个界面的任何 `.ts` 文件、`forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/511-agent-switch`，从**已经合入 507、508** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先是工具里的表和入参（Step 1，不依赖别的包），再是引擎（Step 2，它用到 Step 1 新加的常量），最后是两个界面（Step 3、Step 4）。每一步做完，包都能编译。


### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 0d0c69bf..HEAD -- pkg/process/open.go pkg/process/detached_turn.go pkg/process/manage_agents.go pkg/process/manage_agents_test.go pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/tui/chat_session.go pkg/gateway/serve_run.go pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go
ls pkg/process/agent_switch_request.go pkg/process/agent_switch_request_test.go pkg/tui/agent_switch.go pkg/tui/agent_switch_test.go
ls pkg/process/manage_agents.go pkg/process/detached_turn.go pkg/tui/standing_work.go
wc -l pkg/process/manage_agents.go pkg/process/manage_agents_test.go pkg/process/detached_turn.go pkg/process/open.go pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/tui/chat_session.go pkg/gateway/serve_run.go pkg/gateway/agents_api.go pkg/gateway/agents_api_test.go
grep -c 'OnSubagentExecution \*SubagentExecutionHooks' pkg/process/open.go
grep -c 'WithApprovalHooks(agCtx, sid, runID)' pkg/process/detached_turn.go
grep -c 'in := PrimaryAgentWrite{ID: strings.TrimSpace(op.Name)}' pkg/process/manage_agents.go
grep -c 'ManageOpAgentRemove = "agent_remove"' pkg/run/manage_kinds.go
grep -c 'ManageOpAgentRemove:     KindAgents,' pkg/run/manage_kinds.go
grep -c 'enum=agent_add,enum=agent_update,enum=agent_remove"' pkg/run/manage_tools.go
grep -c 'func (s \*ChatSession) syncConfigAtBoundary(ctx context.Context) error {' pkg/tui/chat_session.go
grep -c 'turn.WithConfigSync(h.SyncConfigFromDB),' pkg/gateway/serve_run.go
grep -c 'agentSwitchDeps binds the gateway' pkg/gateway/agents_api.go
grep -c 'agent_switch' pkg/run/manage_kinds.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tool ./pkg/safety ./pkg/state ./pkg/turn ./pkg/appserver -count=1
```

**Verify**：

- 第一条只列出 497–510 自己创建或改动的文件。多出任何一个，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条四行都是 `No such file or directory`。第三条三行都在——507、508、510 落地了。
- 第四条依次是 `222`、`194`、`349`、`1002`、`923`、`465`、`1110`、`3915`、`433`、`649`、`633`。
- 第五到第十三每条都返回 `1`：本计划接上去的九处文本一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的 **Find** 块来“适配”。
- 第十四条返回 `0`——工具的表里还没有这个操作。
- 第十七条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 最后一条八行 `ok`。

### Step 1: 工具的表和入参

`pkg/run/manage_kinds.go`：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
	ManageOpAgentRemove = "agent_remove"
)
```

**Replace with**：

```go
	ManageOpAgentRemove = "agent_remove"
	ManageOpAgentSwitch = "agent_switch"
)
```



**Find**（恰好出现一次）：

```go
	ManageOpAgentRemove:     KindAgents,
}
```

**Replace with**：

```go
	ManageOpAgentRemove:     KindAgents,
	ManageOpAgentSwitch:     KindAgents,
}
```



**Find**（恰好出现一次）：

```go
	KindAgents: "the primary agents of this install: add one, change its name or description, or remove it",
```

**Replace with**：

```go
	KindAgents: "the primary agents of this install: add one, change its name or description, remove it, or make another one the active one",
```



**Find**（恰好出现一次）：

```go
		{"op": ManageOpAgentRemove, "needs": "name", "does": "removes the primary agent; refused for the active one and for main"},
	},
```

**Replace with**：

```go
		{"op": ManageOpAgentRemove, "needs": "name", "does": "removes the primary agent; refused for the active one and for main"},
		{"op": ManageOpAgentSwitch, "needs": "name (the id)", "does": "makes that primary agent the active one before the next turn starts; refused in a scheduled run"},
	},
```



**Find**（恰好出现一次）：

```go
		{"field": "name", "means": "the primary agent's id as the list shows it; with agent_add, the id the new one gets: a lower-case letter, then lower-case letters, digits, _ or -, up to 63 characters"},
```

**Replace with**：

```go
		{"field": "name", "means": "the primary agent's id as the list shows it; with agent_add, the id the new one gets: a lower-case letter, then lower-case letters, digits, _ or -, up to 63 characters; with agent_switch, the one to make the active one"},
```



切换只收一个名字，不收这一类的入参结构：

**Find**（恰好出现一次）：

```go
	if in.PrimaryAgent != nil && op.Op == ManageOpAgentRemove {
```

**Replace with**：

```go
	if in.PrimaryAgent != nil && (op.Op == ManageOpAgentRemove || op.Op == ManageOpAgentSwitch) {
```



`pkg/run/manage_tools.go`：

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove,enum=task_add,enum=task_update,enum=task_remove,enum=task_run,enum=agent_add,enum=agent_update,enum=agent_remove" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove,enum=task_add,enum=task_update,enum=task_remove,enum=task_run,enum=agent_add,enum=agent_update,enum=agent_remove,enum=agent_switch" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test), a hook (hook_add, hook_remove), a scheduled task (task_add, task_update, task_remove, task_run) or a primary agent (agent_add, agent_update, agent_remove)"
```

**Replace with**：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test), a hook (hook_add, hook_remove), a scheduled task (task_add, task_update, task_remove, task_run) or a primary agent (agent_add, agent_update, agent_remove, agent_switch)"
```



追加在 `pkg/run/manage_kinds_test.go` 的末尾：

`pkg/run/manage_kinds_test.go`：

**Find**（恰好出现一次）：

```go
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

**Replace with**：

```go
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

// A switch is asked about on the engine's own line — which agent becomes the
// active one, from which — and handed to the engine once it is approved; the
// id is the name and the spec of the kind is not taken.
func TestAgentSwitchAsksThenHandsTheSwitchToTheEngine(t *testing.T) {
	const effect = "It takes effect before the next turn starts."
	admin := &agentsPortFake{kindPortFake: kindPortFake{kind: KindAgents,
		plan:    KindPlan{Changes: []SettingsChange{{Path: "active primary agent", Before: "main", After: "helper"}}, Effect: effect},
		outcome: KindOutcome{Effect: effect, Entry: map[string]any{"id": "helper", "when": "before the next turn starts"}}}}
	hook := &approvalRaisingHook{}
	_, write := registerKindPortToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"op":"agent_switch","name":" helper "}`

	var rae *tool.RequiresActionError
	if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if len(admin.planned) != 1 || len(admin.applied) != 0 {
		t.Fatalf("planned %+v, applied %+v; asking must plan and not apply", admin.planned, admin.applied)
	}
	planned := admin.planned[0]
	if planned.Op != ManageOpAgentSwitch || planned.Kind != KindAgents || planned.Name != "helper" || planned.PrimaryAgent != nil {
		t.Fatalf("the engine was asked to plan %+v", planned)
	}
	if stringFromTestAny(hook.last["title"]) != "Primary agent change" || stringFromTestAny(hook.last["justification"]) != effect ||
		len(settingsChangesOf(hook.last["changes"])) != 1 {
		t.Fatalf("the question must carry the engine's line, the kind's title and its sentence: %v", hook.last)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || hook.called() != 1 || !strings.Contains(exec.Result.(string), `"when":"before the next turn starts"`) {
		t.Fatalf("applied %+v, asked %d times, result %s; want one apply, one question, the engine's entry", admin.applied, hook.called(), exec.Result)
	}
}

// A switch without an id names nothing, and one that carries the kind's spec
// takes more than a switch takes: both are refused before the engine is
// consulted, and the tool's description names the operation.
func TestAgentSwitchRefusesWhatItCannotName(t *testing.T) {
	asked := 0
	counting := func(context.Context, string, any) (string, bool, error) { asked++; return "a", true, nil }
	admin := &agentsPortFake{kindPortFake: kindPortFake{kind: KindAgents}}
	read, write := registerKindPortToolsForTest(t, admin, counting, nil)
	for name, arguments := range map[string]string{
		"no id":       `{"op":"agent_switch"}`,
		"with a spec": `{"op":"agent_switch","name":"helper","primary_agent":{"name":"x"}}`,
		"with a hook": `{"op":"agent_switch","name":"helper","hook":{"command":"npm test"}}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if asked != 0 || len(admin.planned) != 0 {
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, admin.planned)
	}
	exec, err := read.Execute(context.Background(), `{"action":"describe","kind":"agents"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	for _, wanted := range []string{ManageOpAgentSwitch, "before the next turn starts", "scheduled run"} {
		if !strings.Contains(exec.Result.(string), wanted) {
			t.Fatalf("describe does not carry %s:\n%s", wanted, exec.Result)
		}
	}
}
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestAgentSwitch|TestAgentOperationsRefuseWhatTheyCannotName|TestPrimaryAgentsAreListedAndDescribed' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条 2 条新的加 507 的两条，全部 `--- PASS`，最后一行 `ok`。此时引擎还不认识这个操作——`forebrain_manage_write`（`op: agent_switch`）走到引擎会被拒绝，Step 2 补上。

### Step 2: 引擎

新建，写入：

<!-- BEGIN FILE: pkg/process/agent_switch_request.go -->
```go
package process

// A switch of the active primary agent that a conversation asks for through
// the management tools (plan 511).
//
// Switching rebuilds a running process's runtime — the stores its runner
// writes through, the tools it loaded, the sandbox's view of the workspaces —
// so it happens between turns and never inside one. The turn that asked for
// it records the request here, and each surface makes the switch at its next
// turn boundary through the entry /agent uses. A run nobody is watching — a
// fire of a scheduled task, a heartbeat — is refused the request outright: a
// switch is a change to the person's working environment, and nobody is there
// to see the card.

import (
	"context"
	"strings"
)

// pendingAgentSwitch is one recorded request.
type pendingAgentSwitch struct {
	Agent string
}

// RequestAgentSwitch records that the active primary agent should become
// agentID before the next turn starts. The latest request wins: there is one
// active agent, and the last one a person agreed to is the one that happens.
func (env *Environment) RequestAgentSwitch(agentID string) {
	if env == nil {
		return
	}
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return
	}
	env.switchMu.Lock()
	defer env.switchMu.Unlock()
	env.pendingSwitch = &pendingAgentSwitch{Agent: agentID}
}

// TakeAgentSwitch is the switch a turn asked for, if one is waiting, and
// forgets it: a request is answered once.
func (env *Environment) TakeAgentSwitch() (string, bool) {
	if env == nil {
		return "", false
	}
	env.switchMu.Lock()
	defer env.switchMu.Unlock()
	if env.pendingSwitch == nil {
		return "", false
	}
	agent := env.pendingSwitch.Agent
	env.pendingSwitch = nil
	return agent, true
}

// detachedTurnKey carries the trigger of a turn nobody is watching.
type detachedTurnKey struct{}

// withDetachedTurn marks the context of a detached turn with what began it.
func withDetachedTurn(ctx context.Context, trigger string) context.Context {
	return context.WithValue(ctx, detachedTurnKey{}, strings.TrimSpace(trigger))
}

// DetachedTurnTrigger names what began the turn this context belongs to when
// nobody is watching it — a heartbeat, a fire of a scheduled task, a
// continuation after a usage limit — and answers "" for a conversation's own
// turn. A tool refuses, in a detached turn, what needs a person who is there.
func DetachedTurnTrigger(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	trigger, _ := ctx.Value(detachedTurnKey{}).(string)
	return trigger
}
```
<!-- END FILE: pkg/process/agent_switch_request.go -->


新建，写入：

<!-- BEGIN FILE: pkg/process/agent_switch_request_test.go -->
```go
package process

import (
	"context"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

// switchTo is "make the primary agent id the active one".
func (f *agentFixture) switchTo(id string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpAgentSwitch, Kind: run.KindAgents, Name: id}
}

// The switch is asked about on the card — which agent becomes active, from
// which — and an agent that already is active is nothing to change.
func TestAgentSwitchIsSettledBeforeItIsAskedAbout(t *testing.T) {
	f := newAgentFixture(t)
	f.refused(t, f.switchTo("never-created"), `no primary agent named "never-created"`)

	same := f.plan(t, f.switchTo("main"))
	require.Equal(t, []run.SettingsChange{{Path: "active primary agent", Before: "main", After: "main", Unchanged: true}}, same.Changes)

	plan := f.plan(t, f.switchTo("helper"))
	require.Equal(t, []run.SettingsChange{{Path: "active primary agent", Before: "main", After: "helper"}}, plan.Changes)
	require.Equal(t, agentSwitchEffect, plan.Effect)
	_, asked := f.env.TakeAgentSwitch()
	require.False(t, asked, "planning must not ask for a switch")
}

// A run nobody is watching cannot switch the active agent: the refusal names
// why, and comes before anyone is asked.
func TestADetachedRunCannotSwitchTheActiveAgent(t *testing.T) {
	f := newAgentFixture(t)
	_, err := agentAdmin{}.plan(withDetachedTurn(context.Background(), "cron"), f.env, f.switchTo("helper"))
	require.EqualError(t, err, "a run nobody is watching cannot switch the active primary agent: ask from a conversation")

	require.Equal(t, "cron", DetachedTurnTrigger(withDetachedTurn(context.Background(), "cron")))
	require.Equal(t, "", DetachedTurnTrigger(context.Background()))
	require.Equal(t, "", DetachedTurnTrigger(nil))
}

// An approved switch is recorded for the next turn boundary and answered
// once; nothing moves until then.
func TestAgentSwitchIsRecordedForTheNextTurn(t *testing.T) {
	ctx := context.Background()
	f := newAgentFixture(t)

	outcome := f.apply(t, f.switchTo("helper"))
	require.Equal(t, agentSwitchEffect, outcome.Effect)
	require.Equal(t, map[string]any{"id": "helper", "when": "before the next turn starts"}, outcome.Entry)
	target, asked := f.env.TakeAgentSwitch()
	require.True(t, asked)
	require.Equal(t, "helper", target)
	_, asked = f.env.TakeAgentSwitch()
	require.False(t, asked, "a request is answered once")

	listed, err := agentAdmin{}.list(ctx, f.env)
	require.NoError(t, err)
	require.Equal(t, true, listed["agents"].([]map[string]any)[0]["active"], "main is still the active agent until the switch happens")

	// An agent that is already active asks for nothing.
	f.apply(t, f.switchTo("main"))
	_, asked = f.env.TakeAgentSwitch()
	require.False(t, asked)

	(*Environment)(nil).RequestAgentSwitch("helper")
	_, asked = (*Environment)(nil).TakeAgentSwitch()
	require.False(t, asked)
	f.env.RequestAgentSwitch("  ")
	_, asked = f.env.TakeAgentSwitch()
	require.False(t, asked, "no agent named, nothing asked")
}
```
<!-- END FILE: pkg/process/agent_switch_request_test.go -->


`pkg/process/open.go`，环境记住一条等待中的请求：

`pkg/process/open.go`：

**Find**（恰好出现一次）：

```go
	OnSubagentExecution *SubagentExecutionHooks
	telShutdown         func(context.Context) error
	approvalSweepStop   func()
```

**Replace with**：

```go
	OnSubagentExecution *SubagentExecutionHooks
	// pendingSwitch is the switch a turn asked for through the tools, waiting
	// for the next turn boundary; switchMu guards it (plan 511).
	switchMu      sync.Mutex
	pendingSwitch *pendingAgentSwitch

	telShutdown       func(context.Context) error
	approvalSweepStop func()
```



`pkg/process/detached_turn.go`，没人看着的那一轮在它的运行上下文上留一个记号：

`pkg/process/detached_turn.go`：

**Find**（恰好出现一次）：

```go
	if host.WithApprovalHooks != nil {
		agCtx = host.WithApprovalHooks(agCtx, sid, runID)
	}
```

**Replace with**：

```go
	if host.WithApprovalHooks != nil {
		agCtx = host.WithApprovalHooks(agCtx, sid, runID)
	}
	// The turn's tools can tell that nobody is watching it: a switch of the
	// active primary agent is refused there.
	agCtx = withDetachedTurn(agCtx, t.Trigger)
```



`pkg/process/manage_agents.go`，四处。文件头那一段说的是过去：

`pkg/process/manage_agents.go`：

**Find**（恰好出现一次）：

```go
// the id is the tenant key and never moves. Making another agent the active
// one is not an operation of this kind: it rebuilds the runtime of a running
// process, which is not done from inside a turn.
```

**Replace with**：

```go
// the id is the tenant key and never moves. A switch is asked about here too
// (plan 511), but never made from inside a turn: it rebuilds the runtime of a
// running process, so the turn only records the request
// (agent_switch_request.go), and the surface makes the switch between turns.
```



卡片上的那一句：

**Find**（恰好出现一次）：

```go
	agentRemoveEffect = "It leaves the list of primary agents. The workspace and the history it owns stay on disk."
```

**Replace with**：

```go
	agentRemoveEffect = "It leaves the list of primary agents. The workspace and the history it owns stay on disk."
	agentSwitchEffect = "It takes effect before the next turn starts: from then on this process works as that primary agent, in its own workspace. What the previous one owns stays where it is."
```



`plan` 多一支：

**Find**（恰好出现一次）：

```go
		return run.KindPlan{Changes: []run.SettingsChange{{Path: "agent:" + id, Before: agentWords(stored)}}, Effect: agentRemoveEffect}, nil
	default:
```

**Replace with**：

```go
		return run.KindPlan{Changes: []run.SettingsChange{{Path: "agent:" + id, Before: agentWords(stored)}}, Effect: agentRemoveEffect}, nil
	case run.ManageOpAgentSwitch:
		if DetachedTurnTrigger(ctx) != "" {
			return run.KindPlan{}, fmt.Errorf("a run nobody is watching cannot switch the active primary agent: ask from a conversation")
		}
		if !found {
			return run.KindPlan{}, fmt.Errorf("no primary agent named %q: forebrain_manage (action list, kind agents) has every one", id)
		}
		if stored.Active {
			return run.KindPlan{Changes: []run.SettingsChange{{Path: "active primary agent", Before: stored.ID, After: stored.ID, Unchanged: true}}, Effect: agentSwitchEffect}, nil
		}
		active, err := resolver.Active()
		if err != nil {
			return run.KindPlan{}, err
		}
		return run.KindPlan{Changes: []run.SettingsChange{{Path: "active primary agent", Before: active.ID, After: stored.ID}}, Effect: agentSwitchEffect}, nil
	default:
```



`apply` 只记下请求，不动任何东西：

**Find**（恰好出现一次）：

```go
	in := PrimaryAgentWrite{ID: strings.TrimSpace(op.Name)}
```

**Replace with**：

```go
	if op.Op == run.ManageOpAgentSwitch {
		// Nothing moves here: the switch is made at the turn boundary.
		if plan.Changes[0].Unchanged {
			return run.KindOutcome{Effect: plan.Effect, Entry: map[string]any{"id": strings.TrimSpace(op.Name), "active": true}}, nil
		}
		env.RequestAgentSwitch(op.Name)
		return run.KindOutcome{Effect: plan.Effect, Entry: map[string]any{"id": strings.TrimSpace(op.Name), "when": "before the next turn starts"}}, nil
	}
	in := PrimaryAgentWrite{ID: strings.TrimSpace(op.Name)}
```



507 的一条测试拿 `agent_switch` 当“不存在的操作”的例子，`pkg/process/manage_agents_test.go`——**这是本计划明说的唯一一处改已有测试的断言**：

`pkg/process/manage_agents_test.go`：

**Find**（恰好出现一次）：

```go
	f.refused(t, run.KindOperation{Op: "agent_switch", Kind: run.KindAgents, Name: "helper"}, `no operation "agent_switch" for primary agents`)
```

**Replace with**：

```go
	f.refused(t, run.KindOperation{Op: "agent_teleport", Kind: run.KindAgents, Name: "helper"}, `no operation "agent_teleport" for primary agents`)
```



**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestAgentSwitch|TestADetachedRunCannotSwitch' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1
```

- 第一条无输出；第二条 exit 0；第三条 3 条 `--- PASS` 加一行 `ok`；第四行 `ok`。这些测试不切换任何界面，也不动任何运行器：它们断言的是“记下了”和“还没动”。

### Step 3: 终端

新建，写入：

<!-- BEGIN FILE: pkg/tui/agent_switch.go -->
```go
package tui

// A switch of the active primary agent that a turn asked for through the
// tools (plan 511): the request is the engine's to record
// (process.Environment.RequestAgentSwitch), and this surface makes the switch
// at its turn boundary, through the entry /agent uses. It happens there and
// only there — the runtime is rebuilt between turns, never while one runs.

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/forebrain-harness/forebrain-harness/pkg/telemetry"
)

// switchRequestedAgent makes the primary agent a turn asked for the active
// one. It runs at the turn boundary, before the configuration is adopted: the
// next turn is the new agent's from its first moment.
//
// A scheduled turn that is still running holds the switch back — it is
// running on the previous agent's runtime, and a switch tears that down —
// and the next boundary asks again. A switch that fails is reported beside
// the conversation on screen and forgotten: the person's message is not
// failed by it, and nothing is retried behind their back.
func (s *ChatSession) switchRequestedAgent(ctx context.Context) {
	if s == nil || s.Env == nil || s.standing.hasLiveRun() {
		return
	}
	target, asked := s.Env.TakeAgentSwitch()
	if !asked {
		return
	}
	if _, err := s.SwitchPrimaryAgent(ctx, target); err != nil {
		err = fmt.Errorf("switch to primary agent %s: %w", target, err)
		telemetry.Emit(ctx, slog.LevelError, "log", "a switch asked for through the tools failed", slog.String("agent", target), slog.Any("err", err))
		s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindSystem, Content: "Could not switch to primary agent " + target + ": " + err.Error(), Timestamp: time.Now()}})
		return
	}
	s.notifyUI(NewMessageMsg{Msg: Message{Kind: MsgKindSystem, Content: "Switched to primary agent " + target + ".", Timestamp: time.Now()}})
}

// hasLiveRun reports whether a scheduled turn is running or waiting in this
// runtime.
func (w *standingWork) hasLiveRun() bool {
	return w != nil && w.control != nil && w.control.Active() > 0
}
```
<!-- END FILE: pkg/tui/agent_switch.go -->


新建，写入：

<!-- BEGIN FILE: pkg/tui/agent_switch_test.go -->
```go
package tui

import (
	"context"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

// A switch a turn asked for through the tools happens at the terminal's turn
// boundary, the way /agent does, once; while a scheduled turn is still
// running it waits for the next boundary.
func TestASwitchAskedForThroughTheToolsWaitsForTheTurnBoundary(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	cfg := appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-1"},
	}
	runner := &run.Runner{Deps: (&run.Deps{Home: home}).WithConfig(&cfg)}
	s := sessionEnv{Home: home, Config: cfg, Runner: runner}.session()
	before, err := s.PrimaryAgents()
	require.NoError(t, err)
	require.Equal(t, "main", before[0].ID)
	require.True(t, before[0].Active, "main is the active agent")

	s.switchRequestedAgent(ctx)
	after, err := s.PrimaryAgents()
	require.NoError(t, err)
	require.True(t, after[0].Active, "nobody asked, so main is still the active agent")

	s.Env.RequestAgentSwitch("review")
	s.switchRequestedAgent(ctx)
	require.Equal(t, "review", s.runner().AgentName)
	_, asked := s.Env.TakeAgentSwitch()
	require.False(t, asked, "answered once")

	// A scheduled turn that is running holds the switch back.
	s.standing = &standingWork{session: s, control: run.NewController()}
	_, err = s.standing.control.Begin(ctx, "cron-run", "cron-1")
	require.NoError(t, err)
	s.Env.RequestAgentSwitch("main")
	s.switchRequestedAgent(ctx)
	require.Equal(t, "review", s.runner().AgentName, "the switch waits for the scheduled turn")
	s.standing.control.Finish("cron-run")
	s.switchRequestedAgent(ctx)
	require.Equal(t, "main", s.runner().AgentName, "the next boundary makes the switch")

	// One that cannot be made is dropped, not retried.
	s.Env.RequestAgentSwitch("nobody")
	s.switchRequestedAgent(ctx)
	_, asked = s.Env.TakeAgentSwitch()
	require.False(t, asked)
	require.Equal(t, "main", s.runner().AgentName)
	(&ChatSession{}).switchRequestedAgent(ctx)
	require.False(t, (*standingWork)(nil).hasLiveRun())
}
```
<!-- END FILE: pkg/tui/agent_switch_test.go -->


`pkg/tui/chat_session.go`，每轮开始前先看有没有等待中的切换：

`pkg/tui/chat_session.go`：

**Find**（恰好出现一次）：

```go
func (s *ChatSession) syncConfigAtBoundary(ctx context.Context) error {
	if err := s.Env.SyncConfigFromDB(ctx); err != nil {
```

**Replace with**：

```go
func (s *ChatSession) syncConfigAtBoundary(ctx context.Context) error {
	// A switch of the active primary agent that a turn asked for through the
	// tools happens here, between turns (plan 511): the runtime is rebuilt
	// before this turn starts, never while one runs.
	s.switchRequestedAgent(ctx)
	if err := s.Env.SyncConfigFromDB(ctx); err != nil {
```



**Verify**：

```bash
gofmt -l pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestASwitchAskedForThroughTheToolsWaitsForTheTurnBoundary|TestPrimaryAgentOptionsAndSwitchUseResolver' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条两条 `--- PASS` 加一行 `ok`。

### Step 4: 网关

`pkg/gateway/agents_api.go`，`/agent` 用的那些函数旁边多一个在轮次边界调用的：

`pkg/gateway/agents_api.go`：

**Find**（恰好出现一次）：

```go
// agentSwitchDeps binds the gateway's runtime to the shared switch routine.
```

**Replace with**：

```go
// switchRequestedAgent makes the primary agent a turn asked for the active
// one, the way /agent does (plan 511). The turn's engine calls it at the
// turn boundary, so the switch happens between turns and the next one is the
// new agent's from its first moment; applyPrimaryAgent rebinds what follows
// the active agent in the gateway. A switch that fails is reported and
// forgotten: nothing is retried behind the person's back.
func (s *Server) switchRequestedAgent(ctx context.Context) {
	if s == nil || s.Env == nil {
		return
	}
	target, asked := s.Env.TakeAgentSwitch()
	if !asked {
		return
	}
	if _, err := s.SwitchPrimaryAgent(ctx, target); err != nil {
		slog.Error("a switch asked for through the tools failed", "agent", target, "err", err)
	}
}

// agentSwitchDeps binds the gateway's runtime to the shared switch routine.
```



**Find**（恰好出现一次）：

```go
	"log"
```

**Replace with**：

```go
	"log"
	"log/slog"
```



`pkg/gateway/serve_run.go`，网关每轮开始前也看一眼：

`pkg/gateway/serve_run.go`：

**Find**（恰好出现一次）：

```go
		turn.WithConfigSync(h.SyncConfigFromDB),
```

**Replace with**：

```go
		turn.WithConfigSync(func(syncCtx context.Context) error {
			// A switch of the active primary agent that a turn asked for through
			// the tools happens here, between turns (plan 511).
			gw.switchRequestedAgent(syncCtx)
			return h.SyncConfigFromDB(syncCtx)
		}),
```



追加在 `pkg/gateway/agents_api_test.go` 的末尾：

`pkg/gateway/agents_api_test.go`：

**Find**（恰好出现一次）：

```go
	require.True(t, found, "the created agent is missing from the running configuration")
}
```

**Replace with**：

```go
	require.True(t, found, "the created agent is missing from the running configuration")
}

// A switch a turn asked for through the tools happens at the gateway's turn
// boundary, the way the switcher does, once; one that cannot be made is
// dropped and not retried.
func TestASwitchAskedForThroughTheToolsHappensAtTheTurnBoundary(t *testing.T) {
	home := t.TempDir()
	cfg := &appcfg.Root{LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
		Provider: "openai",
		Model:    "gpt-5",
		APIKey:   "test-key",
		BaseURL:  "http://127.0.0.1:9/v1",
	})}
	cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{
		"main":   {DefaultModel: "llm-1"},
		"review": {Primary: true, DefaultModel: "llm-1"},
	}
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	seedConfigRoot(t, db, *cfg)
	runner := &run.Runner{Deps: (&run.Deps{Home: home, AgentName: "main", WorkspaceRoot: filepath.Join(home, "workspace")}).WithConfig(cfg)}
	env := (&process.Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(cfg)
	env.ConfigPath = filepath.Join(home, "forebrain.yaml")
	require.NoError(t, os.WriteFile(env.ConfigPath, []byte("agents:\n  definitions:\n    main:\n      primary: true\n"), 0o600))
	s := &Server{Home: home, Env: env, Runner: runner}
	ctx := context.Background()

	s.switchRequestedAgent(ctx)
	require.Equal(t, "main", runner.AgentName, "nobody asked")

	s.Env.RequestAgentSwitch("review")
	s.switchRequestedAgent(ctx)
	require.Equal(t, "review", runner.AgentName)
	_, asked := s.Env.TakeAgentSwitch()
	require.False(t, asked, "answered once")

	s.Env.RequestAgentSwitch("nobody")
	s.switchRequestedAgent(ctx)
	_, asked = s.Env.TakeAgentSwitch()
	require.False(t, asked, "a failed switch is not retried")
	require.Equal(t, "review", runner.AgentName)
	(&Server{}).switchRequestedAgent(ctx)
}
```



**Verify**：

```bash
gofmt -l pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway ./pkg/appserver
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestASwitchAskedForThroughTheToolsHappensAtTheTurnBoundary|TestPrimaryAgentsAPIListsAndSwitches' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 第一条无输出；第二条 exit 0；第三条两条 `--- PASS` 加一行 `ok`。

### Step 5: 收尾验证

```bash
gofmt -l pkg/process pkg/run pkg/tui pkg/gateway
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/tui ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture ./pkg/appserver -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做两次反证，证明新测试真的在量它们守着的东西。

第一次，在 `pkg/process/manage_agents.go` 的 `apply` 里找到这一行（**整个文件里只有这一处**），把它临时删掉：

```go
		env.RequestAgentSwitch(op.Name)
```

跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestAgentSwitchIsRecordedForTheNextTurn'
```

应当 `FAIL`——批准之后什么也没记下。

第二次，在 `pkg/tui/agent_switch.go` 里把 `if s == nil || s.Env == nil || s.standing.hasLiveRun() {` 临时改成 `if s == nil || s.Env == nil {`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestASwitchAskedForThroughTheToolsWaitsForTheTurnBoundary'
```

应当 `FAIL`，报 `the switch waits for the scheduled turn`——还在跑的定时任务被切换拆掉了。

还有一次可选的：把 `plan` 里的 `if DetachedTurnTrigger(ctx) != "" {` 临时改成 `if false && DetachedTurnTrigger(ctx) != "" {`，`TestADetachedRunCannotSwitchTheActiveAgent` 应当 `FAIL`。改回去之后三条都 `ok`。把结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实安装上看一眼（本计划干跑没有覆盖）：

1. web 会话里说“切到 reviewer 那个主代理”。卡片上是 `active primary agent  main → reviewer`，那一句是“下一轮开始之前生效”。批准后这一轮照常结束，界面上还没变。再发任意一条消息（哪个对话都行）：发送之前进程切过去，顶部的主代理指示变成 reviewer，这一轮已经是 reviewer 的。
2. 同样的话在终端里说：批准后这一轮结束；下一条消息发送之前，屏幕上出现一行“Switched to primary agent reviewer.”，这一轮跑在 reviewer 的工作区里。
3. 说“切到现在这个主代理”：没有卡片，直接说没有要改的。
4. 建一个定时任务，提示词里写“切到另一个主代理再干活”：触发后那一场对话里这次调用被拒绝，理由是“没人看着的这一轮不能切换活跃的主代理”，进程没有切换。
5. 终端里让一个定时任务跑着的时候请求切换：等它跑完、下一条消息发送之前才切。
6. web 上别的对话正在跑的时候切换：和今天在 web 页面上用 `/agent` 一样。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/agent_switch_request.go pkg/process/agent_switch_request_test.go pkg/tui/agent_switch.go pkg/tui/agent_switch_test.go` 依次是 75、74、48、65（逐字节照抄所以是精确值）
- [ ] `grep -c 'ManageOpAgentSwitch = "agent_switch"' pkg/run/manage_kinds.go` 返回 `1`
- [ ] `grep -c 'func (env \*Environment) RequestAgentSwitch(' pkg/process/agent_switch_request.go` 返回 `1`
- [ ] `grep -c 'env.RequestAgentSwitch(op.Name)' pkg/process/manage_agents.go` 返回 `1`
- [ ] `grep -c 's.switchRequestedAgent(ctx)' pkg/tui/chat_session.go` 返回 `1`
- [ ] `grep -c 'gw.switchRequestedAgent(syncCtx)' pkg/gateway/serve_run.go` 返回 `1`
- [ ] `grep -c 'agent_teleport' pkg/process/manage_agents_test.go` 返回 `1`
- [ ] Step 1 的 2 条、Step 2 的 3 条、Step 3 和 Step 4 的各一条新测试全部 PASS
- [ ] 506、507、508、510 的测试在断言未改的前提下 PASS（例外只有 Step 2 明说的那一处）
- [ ] Step 5 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run pkg/tui pkg/gateway` 无输出
- [ ] `go vet` 对四个包 exit 0
- [ ] 九个包的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的九个签名检查里任何一条不是 `1`，改动之前那八个包不是全绿。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查在 497–510 自己的改动之外列出了别的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 2 之后 506、507、508、510 的任何一条测试失败，**除了** Step 2 明说的那一处。不要修改它们的断言。
- Step 3 之后 `pkg/tui` 原有的任何一条测试失败。`syncConfigAtBoundary` 是终端每一轮的入口，它坏了什么都坏了。
- `pkg/architecture` 报任何一条。
- 你想让切换在这一轮结束的时候立刻发生、想在一轮中间调 `process.ApplyAgent`、想改 `/agent` 的入口、想让失败的切换自动重试。前三样会把一个正在跑的进程的运行时在它用着的时候换掉；后一样是在用户背后反复尝试他们没看到结果的切换。
- 你想给 `agent_switch` 加一个“立即”的选项。那和上一条是同一件事。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **请求和执行是分开的，这是有意的。** `RequestAgentSwitch` 只在引擎里记一条；`TakeAgentSwitch` 只在两个轮次边界的函数里被调（`ChatSession.syncConfigAtBoundary`、网关的 `WithConfigSync` 回调）。别在别的地方调后者。
- **“没人看着”是 508 的运行器留的记号。** `process.DetachedTurnTrigger(ctx)` 非空就表示这一轮是后台跑的。再加一种“需要人在场”的工具操作时，用它。
- **一个进程一条请求。** web 上两个对话同时到轮次边界，只有一个拿到。终端里正在跑的定时任务把请求留住，下一个边界再问。
- **切换失败不重试。** 用户看到一行（终端）或日志里一行（网关）。想让用户知道得更多，改那两处，别加自动重试。
- **web 页面上的指示**靠的是 `applyPrimaryAgent` 本来就发出的那个通知；页面下一次加载也会读到新的活跃代理。没有新增任何通知。
- **明确推迟的后续项**：
  1. 多会话的网关里，切换时别的对话正在跑——今天从 web 页面用 `/agent` 也是这样。要让它严谨，得让切换等所有正在跑的对话结束，或者把活跃代理从“一个进程一个”改成“一个会话一个”。
  2. 心跳的操作；子代理定义的增删改。
  3. [495](495-forebrain-guide-skill.md) 里“切换”那一句的措辞。

## Implementation Status

（执行者完成后填写：提交哈希、Step 5 反证的各两次结果、九个包的结果、`./...` 全量的结果。）
