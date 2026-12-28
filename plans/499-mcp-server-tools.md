# Plan 499: Let the agent set up MCP servers — the write path moves to the engine, behind two tools

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划新增 `forebrain_manage` / `forebrain_manage_write` 内置工具，违反「禁止额外新增任何内置工具」。MCP 配置能力由重写后的 [495](495-forebrain-guide-skill.md) 承接：网关在线走现有 `/api/v1/mcp/servers`（含 test/consent），离线走 `fbconfig.py set-section --section agents`（共享列表）或项目文件 `<project>/.forebrain/mcp_servers.yaml`。本计划核实的写入口规则（只收 `stdio`/`streamable_http`、SSE 走文件、三层合并、项目 consent）仍成立并被 495 的 from-a-document/configuration 复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan sits on top of [497](497-settings-tools.md).** Every **Find** block
> below is the text as it stands *after* 497 has landed: 497 introduces the
> configuration-change card, the `Deps.Settings` port and
> `askForSettingsChange`, and this plan extends each of them to a second tool.
> Step 0 refuses to start when 497 has not landed.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/gateway/mcp_write_api.go pkg/process/open.go pkg/process/runner_pool.go pkg/process/config_db.go pkg/run/runner.go pkg/run/permissions.go pkg/run/settings_tools.go pkg/run/skills_test.go pkg/tool/artifacts.go pkg/safety/engine.go pkg/tui/overlays.go pkg/tui/channels.go pkg/tui/overlays_test.go pkg/mcp/test_connection.go pkg/mcp/command_line.go pkg/config/agents.go frontend/src/lib/approvalGates.ts frontend/src/lib/approvalGates.test.ts frontend/src/locales/index.ts editors/vscode/src/approvalText.ts editors/vscode/src/approvalText.test.ts editors/vscode/l10n/bundle.l10n.zh-cn.json`
> If any in-scope file changed since this plan was written — other than by 497
> itself — compare the "Current state" excerpts against the live code before
> proceeding; on a mismatch, treat it as a STOP condition. An edit whose **Find**
> block does not occur exactly once is the same signal.
>
> **Do not widen this plan**: no new transport, no change to what the web page's
> MCP editor sends or receives, no project-layer write, no enable or disable
> operation. The gateway's existing MCP tests must pass **unedited**.

## Status

- **Priority**: P1 — owner 点名的用例：“用户发来一份 MCP 服务器的说明文档（一个链接），agent 按文档主动替用户配好”。[495](495-forebrain-guide-skill.md) 修订版的“照文档配置”一节要调用这两个工具
- **Effort**: L
- **Risk**: MEDIUM — 搬的是 web 页面正在用的 MCP 写路径（320 行）。行为靠网关现有的测试原样钉住；新增的是一道确认关卡和两个工具
- **Depends on**: [497](497-settings-tools.md)（硬依赖：卡片、端口模式、`askForSettingsChange` 都在那里）
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版对 MCP 的那一半
- **Category**: feature (agent capability) / architecture
- **Planned at**: commit `4f3cee6c`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：先按 497 的文档回放出它的 23 个文件，再把本计划的改动叠在上面，用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上；web 和 VS Code 在 `/tmp` 下的副本里跑；主检出零写入）：先按 [497](497-settings-tools.md) 的文档回放出它的 23 个文件，再把本计划的改动叠在上面：五个新文件和 Step 3 的脚本是从**组装后的这份文档**里原样抽出来的，脚本在临时目录里真跑（输出 `moved 13 declarations (320 lines)`），其后 37 处 Find / Replace 按文档顺序施加，每一处都恰好命中一次，且每一处替换文本写出来就通过 `gofmt`。用 `go test -overlay` 把两份计划的 Go 文件一起叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety` 五个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 `approvalGates.ts` 和 `approvalText.ts`，overlay 覆盖不到，报的正是 Step 9、Step 10 要补的表项；`go vet` 对六个包无输出；21 条新测试（引擎侧 7 条、工具侧 14 条）逐条 PASS；**网关原有的测试一行断言未改、全量通过**，这是“搬走 320 行之后 web 页面的 MCP 行为不变”的证据。web 在 `/tmp` 下的前端副本里跑 `approvalGates.test.ts`，22 条通过（497 之后是 21 条）；VS Code 扩展在同类副本里 `node --test`，172 条通过、1 条跳过、1 条失败——失败的那一条读的是副本里没有的 `npm/bin/forebrain.js`，与本计划无关。干跑抓到并已修掉计划自身的四处问题：只换密钥的一次更新在卡片上前后都显示“已设置”，会被判成“无需修改”而什么都不写（现在对比存储值、显示相同时标 `changed`）；空的环境变量表被列成 `[]` 而不是省略；工具没有裁掉地址两端的空白；`pkg/safety` 那一行替换文本的对齐不符合 `gofmt`。**没有跑的**：`./...` 全量；`pkg/architecture`（运行时读真实目录）；完整的 `vue-tsc` 类型检查；以及 Test plan 一节需要真人的六条——其中第一条还要等 [495](495-forebrain-guide-skill.md) 修订版落地

## Why this matters

今天用户在会话里说“把这个 MCP 服务器装上”，并发来一份文档，模型只能复述页面上的步骤。那些步骤是写给别的客户端的：`claude mcp add …`、改某个客户端的配置文件。forebrain 自己的 MCP 配置只有一个写入口——web 页面调用的三个 HTTP 接口——而终端会话的进程里根本没有那个 HTTP 服务。

本计划给模型两个工具：

- `forebrain_manage`（读）：列出每个已配置的 MCP 服务器——名字、所在层、传输方式、地址或命令，以及请求头和环境变量的**名字**；或者说明一次改动可以写什么（操作、层、传输、字段）。不问任何人。
- `forebrain_manage_write`（写）：添加、修改、删除一个服务器，或者对它做一次连接测试。它先把变更算出来交一张确认卡片，用户答“是”才写；拒绝或无人可问就什么都不写。添加或修改之后会连一次服务器，结果里写明它应答了没有。

这样用户发来文档链接之后，模型读页面、按 [495](495-forebrain-guide-skill.md) 的对照把字段翻成 forebrain 的写法、调用这两个工具，用户在卡片上看到“要添加 web-search-prime，streamable_http，地址是……，带一个 Authorization 请求头（已设置）”，点一下就配好了。

只做 MCP 服务器这一类，是因为它是 owner 点名的用例，而且它的写路径需要先从网关搬进引擎——这一步值得单独验证。模型服务、钩子、语言服务器、主代理、定时任务、技能沿用本计划立下的模式（同一个端口、同一张卡片、同一个同意流程），另立计划。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 写路径从网关搬进 `pkg/process`，而不是让网关来实现端口 | 只有 VS Code 的 app server 和网络网关进程在进程内构建 `gateway.Server`（`pkg/appserver/appserver.go:104`、`pkg/gateway/serve_run.go:304`）；终端会话没有。端口在引擎里实现，三个界面才都能用 |
| 搬的是“翻译”，不搬 HTTP：两个入参类型和十一个函数原样搬走，解码、读取侧、层解析、处理函数和项目层留在网关 | 被搬的代码里没有一行依赖 `*Server`。网关的处理函数改成调用引擎，行为逐条不变 |
| 网关的错误状态码原样保留：引擎用 `MCPWriteError{Status, Msg}`，`failMCPWrite` 多认一种错误 | 页面读的是同一句话、同一个状态码 |
| 工具只写共享层和某个主代理自己的层；项目层不写 | 项目层是仓库里的文件，带明文密钥扫描和信任门禁，密钥必须走 `${NAME}` 变量——那是另一套机制。技能文本对工具做不到的事写了退路 |
| 确认卡片复用 497 的那张：载荷同样是 `changes`，每项是 `path`、`before`、`after` | 三个界面已经会画它。`path` 写成 `mcp:<名字> <事实>`，一行一个事实（传输、地址、每个请求头、每个变量），不会因为一行太长被截掉 |
| 请求头和环境变量里像凭据的，卡片上只显示 `set`；连一次只改密钥的更新也显示成 `changed` | 两个密钥在卡片上读起来一样，不标出来就像“没有变化”，工具会因此什么都不写 |
| 模型在 `list` 里看不到任何值，只看到名字 | 值可能是明文密钥，而工具结果会进入模型上下文。更新时“没提到的字段保持不变”，所以模型不需要值 |
| 地址里的查询串、命令里像密钥的参数不显示 | 有文档把 key 拼在 URL 里（SSE 变体）；卡片会入库 |
| 添加或修改之后自动连一次；单独的 `mcp_test` 也要经确认 | 存进去却连不上的服务器不算配好。连接测试会把存着的凭据发给那台服务器，所以它和写入一样要用户点头；写入的那张卡片上写明了保存后会连一次 |
| 只接受 `stdio` 和 `streamable_http` | 这是写入口现有的规则（`applyMCPServerWrite`、`validateMCPServerWrite`）。别家文档里的 `http`、`streamableHttp`、`remote` 都是后者的别种拼法，由技能负责翻译；只有 SSE 是真的另一种 |
| 层默认是 `shared`；`agent` 层必须给出已存在的主代理 id | 工具配置用户已有的东西，不发明新的 |
| 其余边界与 497 相同：读工具不问；写工具自己负责提问、仅主代理可用；批量会话两个工具都不注册；完全访问下直接写 | 同 497 的理由。写工具的参数里有明文凭据，所以卡片必须是引擎的描述，绝不能是调用参数本身 |

## Current state

### MCP 的写路径现在在哪

全在 `pkg/gateway/mcp_write_api.go`（1218 行）一个文件里。行号含每个声明上方的注释：

| 行 | 内容 | 本计划 |
| --- | --- | --- |
| `:83-97` | `mcpOAuthWrite` | 搬 |
| `:99-137` | `mcpServerWrite`（客户端提交的一条：没发的字段保持不变） | 搬 |
| `:139-150` | `decodeMCPServerWrite`（HTTP 解码） | 留，类型名改 |
| `:151-202` | `readMCPServerWrite`、`readMCPOAuthWrite`、`maskedMCPSecret`（读取侧） | 留 |
| `:204-214` | `mcpCredentialHeader`：`authorization`、`proxy-authorization`、`x-api-key`、`api-key` | 搬，导出 |
| `:216-256` | `redactedMCPSecretMap`、`mcpSecretFacts`、`plaintextMCPSecretMap`（读取侧） | 留 |
| `:259-280` | `writeTransport`、`mcpWriteTarget` | 搬，导出 |
| `:282-345` | `applyMCPServerWrite`：把提交的一条应用到存储的一条上 | 搬，导出 |
| `:347-400` | `applyMCPTarget`、`validateMCPHTTPURL` | 搬 |
| `:402-464` | `mergeMCPSecretMap`、`applyMCPOAuthWrite`、`applyMCPSecretValue` | 搬 |
| `:466-500` | `validateMCPServerWrite` | 搬，导出 |
| `:502-510` | `findMCPServerIndex` | 搬，导出 |
| `:512-622` | `mcpWriteLayer` 和三个层的解析（用到 `s.configPath()`、`s.persistedConfig`） | 留 |
| `:624-698` | `saveMCPLayer`：项目层写文件；共享层和主代理层是 `agents` 段的一次读改写 | 项目层留，其余交给引擎 |
| `:700-710` | `rebindAgentRunners` | 留（项目层还在用） |
| `:712-940` | 三个写接口的处理函数、连接测试 | 留，只改调用名 |
| `:941-1218` | 列表 | 留，只改调用名 |

被搬的十三个声明全仓只在 `pkg/gateway/mcp_write_api.go` 里被引用（其它网关文件零命中），**没有任何测试直接引用它们**——网关的测试全部走 HTTP。所以这次搬迁不需要动任何测试文件，而“行为不变”由网关现有测试原样证明。

`saveMCPLayer` 里共享层和主代理层那一段现在是：

```go
	var reported appcfg.MCPServerConfig
	err := s.withConfigSection(ctx, "agents", func(cfg *appcfg.Root) error {
		…
		next, out, err := apply(append([]appcfg.MCPServerConfig(nil), cur...))
		…
		appcfg.NormalizeMCPServers(next)
		if err := appcfg.ValidateMCPServers(layer.source, next); err != nil {
			return mcpBadRequest("%v", err)
		}
		…
	})
	if err != nil {
		return reported, err
	}
	s.rebindAgentRunners()
	return reported, nil
```

`s.withConfigSection` 就是 `s.Env.UpdateRootSection`（`pkg/gateway/api_extra.go:6150`），`s.rebindAgentRunners` 就是 `pool.RebindAgent(s.Runner.AgentName)`。引擎两样都有。

### 要用到、但不改的现成函数

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `mcp.TestConnection(ctx, home, vars, dir, srv) (TestConnectionResult, error)` | `pkg/mcp/test_connection.go:46` | 启动一条、列出工具、再关掉；`OK`、`Tools`、`Error`、`ElapsedMS`。返回 `error` 只表示这条根本没能变成一次连接尝试 |
| `mcp.StartupTimeoutFor(srv)` | `pkg/mcp/semantics.go:49` | 连接测试的超时（再加 5 秒，与网关一致） |
| `mcp.FormatStdioTarget`、`mcp.SplitStdioTarget` | `pkg/mcp/command_line.go:27, 41` | 命令和参数合成的单行目标，与它的反向解析 |
| `turn.SanitizeEndpoint` | `pkg/turn/model.go:1058` | 去掉 URL 里的 userinfo、查询串和片段 |
| `state.EnvVarStore{DB}.Map(ctx)` | `pkg/gateway/variables_api.go:120` 一带的用法 | `${NAME}` 引用所解析的变量表 |
| `appcfg.NormalizeMCPServers`、`appcfg.ValidateMCPServers`、`appcfg.ServerEnabled` | `pkg/config/agents.go` | 加载器自己的规则 |

`pkg/process` 已经引用 `config`、`mcp`、`run`、`state`、`turn`，所以新文件不新增任何依赖。`pkg/run` 的 `manage_tools.go` 只引用它已经在引用的 `event`、`llm`、`tool`。

### 497 留下的、本计划要接上去的东西

- `pkg/run/settings_tools.go`：`askForSettingsChange(ctx, st, fullAccess, payload)`——同意流程，目前把工具名写死成 `forebrain_settings_write`。本计划给它加一个 `toolName` 参数。
- `SettingsChange{Path, Secret, Before, After, Unchanged}`：卡片的每一行。`Before` 为 `nil` 时终端画 `(unset)`，web 画“（空）”。
- `pkg/tui/overlays.go`：`isSettingsChangeApproval` 只认 `forebrain_settings_write`；面板标题写死 `Settings change`；全屏卡片写死 `It takes effect on the next turn, not this one.`
- `frontend/src/lib/approvalGates.ts`：`builtin_tool` 一族的卡片从载荷的 `changes` 生成事实行——本计划的工具只要进 `builtinQuestions` 就自动有卡片。
- `settingsAdminForTest`（`pkg/process/settings_registry_test.go`）：临时 home、状态库和段校验器。本计划的测试复用它。

### 架构守卫

`pkg/architecture/cache_test.go`，与 497 同样的三条，结论不变：不给任何包增加新的被引用包；`Runner` 不加字段、不加导出方法（端口字段加在 `Deps`，`manageWorkDir` 是包内函数）；两个新测试文件各对应一个同名的生产文件；文件名下划线数合规。

### 三端的措辞表

与 497 相同的关卡（`TestEveryBuiltInToolHasAnApprovalTitle`）：新工具名要出现在 `builtinApprovalTitles`、`approvalGates.ts` 的 `builtinQuestions`、`approvalText.ts`，以及三份手维护的名单里。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`；前端与 VS Code 扩展各装一次依赖。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 497 已落地 | `grep -c 'func askForSettingsChange' pkg/run/settings_tools.go` | `1` |
| 引擎侧新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestListMCPServers|TestPlanMCPServers|TestManageAdmin' -v` | 7 条，全部 `--- PASS` |
| 工具侧新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManage' -v` | 14 条，全部 `--- PASS` |
| 网关行为保持 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1` | `ok` |
| 标题关卡 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEveryBuiltInToolHasAnApprovalTitle|TestManageChangeApproval|TestSettingsChangeApproval' -v` | 3 条 PASS |
| 六个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety` | exit 0 |
| web | `cd frontend && npm run test -- approvalGates && npm run typecheck` | 通过，exit 0 |
| VS Code 扩展 | `cd editors/vscode && npm test && npm run typecheck` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/mcp_servers.go`（新建：Step 2 的头部 + Step 3 的脚本搬进来的代码）
- `pkg/process/mcp_servers_test.go`（新建）
- `pkg/run/manage_tools.go`（新建）
- `pkg/run/manage_tools_test.go`（新建）
- `pkg/gateway/mcp_write_api.go`（脚本搬走十三个声明；之后两处替换）
- `pkg/run/runner.go`、`pkg/run/permissions.go`、`pkg/run/settings_tools.go`
- `pkg/tool/artifacts.go`、`pkg/safety/engine.go`
- `pkg/process/open.go`、`pkg/process/runner_pool.go`
- `pkg/tui/overlays.go`、`pkg/tui/channels.go`、`pkg/tui/overlays_test.go`
- `frontend/src/lib/approvalGates.ts`、`frontend/src/lib/approvalGates.test.ts`、`frontend/src/locales/index.ts`
- `editors/vscode/src/approvalText.ts`、`editors/vscode/src/approvalText.test.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`
- `lift_mcp_write.py`（仓库根目录下的临时脚本，Step 3 用完即删）
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- 项目层的 MCP 服务器（`<project>/.forebrain/mcp_servers.yaml`）：文件写入、明文密钥扫描和同意门禁都不碰。
- 启用和禁用：`/mcp` 用的是每个工作区的禁用存储（`turn.SetMCPServerDisabled`），web 用的是条目自己的 `enabled` 字段，两者是不同的机制。统一它们再另立计划。
- `sse`、`websocket` 两种传输；OAuth 登录（`/connect`）。
- 模型服务、钩子、语言服务器、主代理、定时任务、技能。
- 登记表、`forebrain_settings` 两个工具的任何行为（只把 `askForSettingsChange` 泛化出一个参数）。
- 既有确认卡片的措辞；`skill_publish` 的行为。
- `forebrain-guide` 技能文本：[495](495-forebrain-guide-skill.md) 修订版已经写好，这里不碰。
- 文档站、`README.md`、`FOREBRAIN.md`、`CHANGELOG.md`。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/499-mcp-server-tools`，从**已经合入 497** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。例外只有 `pkg/process/mcp_servers.go`：Step 2 写入它的头部，其余部分由 Step 3 的脚本从网关文件里原样搬过来——那是 320 行已经在跑的代码，手抄比脚本更容易走样。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/gateway/mcp_write_api.go pkg/mcp/test_connection.go pkg/mcp/command_line.go pkg/config/agents.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c 'func askForSettingsChange' pkg/run/settings_tools.go
grep -c 'func isSettingsChangeApproval' pkg/tui/overlays.go
grep -rn 'forebrain_manage' pkg frontend/src editors/vscode/src editors/vscode/l10n
grep -c 'func applyMCPServerWrite\|func applyMCPTarget\|func validateMCPHTTPURL\|func mergeMCPSecretMap\|func applyMCPOAuthWrite\|func applyMCPSecretValue\|func findMCPServerIndex\|func writeTransport\|func mcpWriteTarget\|func mcpCredentialHeader\|func validateMCPServerWrite\|^type mcpServerWrite\|^type mcpOAuthWrite' pkg/gateway/mcp_write_api.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1
```

**Verify**：

- 第一条输出为空（它列的路径里没有 497 改过的文件）。不为空就按“现状”一节逐行比对，对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 第三、四条都返回 `1`——497 已经落地。返回 `0` 就停下上报：这份计划的 **Find** 块是对着 497 之后的文本写的，没有它一步都对不上。
- 第五条无输出（退出码 1）——两个工具名还没被占用。
- 第六条返回 `13`——要搬的声明都在。不是 13 说明这段代码在计划写就之后变过：按 STOP 处理（Step 3 的脚本会按同一组计数把门）。
- 最后一条 `ok`。搬完之后它还必须是 `ok`，而且一行测试都不改（Step 4）。

### Step 1: 建 `pkg/run/manage_tools.go`

新建，写入：

<!-- BEGIN FILE: pkg/run/manage_tools.go -->
```go
package run

// Forebrain Harness's own MCP servers, read and changed by the model on the
// user's behalf (plan 499). The engine that owns the configuration is the
// composition root, which this package may not import, so the tools reach it
// through ManageAdmin — a port pkg/process fills in, the way SettingsAdmin is
// filled. pkg/process/mcp_servers.go holds the write path, shared with the web
// surface's MCP routes.
//
// A change rides the configuration-change card the settings tools introduced:
// the payload's changes are the engine's own account of what would be stored,
// with a credential as "set" and never as itself.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// The layers and the operations the management tools name.
const (
	ManageLayerShared = "shared"
	ManageLayerAgent  = "agent"

	ManageOpAdd    = "mcp_add"
	ManageOpUpdate = "mcp_update"
	ManageOpRemove = "mcp_remove"
	ManageOpTest   = "mcp_test"
)

// manageWorkDir is the directory a stdio server would run from: the
// conversation's project when it has one, else its workspace. It is the same
// directory the session's own startup would use.
func manageWorkDir(deps *Deps) string {
	if deps == nil {
		return ""
	}
	if dir := strings.TrimSpace(deps.ProjectRoot); dir != "" {
		return dir
	}
	return strings.TrimSpace(deps.WorkspaceRoot)
}

// MCPServerEntry is one configured MCP server as the tools list it: names,
// transport, target, and the names of its headers and variables — never their
// values.
type MCPServerEntry struct {
	Name      string   `json:"name"`
	Layer     string   `json:"layer"`
	Agent     string   `json:"agent,omitempty"`
	Transport string   `json:"transport"`
	Target    string   `json:"target"`
	Enabled   bool     `json:"enabled"`
	Headers   []string `json:"headers,omitempty"`
	Env       []string `json:"env,omitempty"`
}

// MCPServerSpec is one entry as a write names it. A field left out is left as
// it is, so an update sends only what it changes.
type MCPServerSpec struct {
	// URL is a streamable_http server's address; Command and Args are a stdio
	// server's. The engine composes whichever the transport needs, taking a
	// command an update leaves out from the entry as it stands.
	URL            *string           `json:"url,omitempty"`
	Command        *string           `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	StartupTimeout *float64          `json:"startup_timeout,omitempty"`
	RequestTimeout *float64          `json:"request_timeout,omitempty"`
	// Transport is empty when the write does not change it.
	Transport string `json:"transport,omitempty"`
}

// NamesAnything reports whether the write names at least one field.
func (s MCPServerSpec) NamesAnything() bool {
	return s.Transport != "" || s.URL != nil || s.Command != nil || s.Args != nil ||
		len(s.Headers) > 0 || len(s.Env) > 0 || s.StartupTimeout != nil || s.RequestTimeout != nil
}

// ManageOperation is one change to one MCP server.
type ManageOperation struct {
	Op    string
	Name  string
	Layer string
	Agent string
	Spec  MCPServerSpec
}

// MCPTestReport is what one connection attempt found. A server that refuses to
// connect is a report, not an error.
type MCPTestReport struct {
	OK        bool     `json:"ok"`
	Tools     []string `json:"tools,omitempty"`
	Error     string   `json:"error,omitempty"`
	ElapsedMS int64    `json:"elapsed_ms"`
}

// ManageAdmin is the part of the composition root the management tools work
// through: what is configured, what a change would store, and the one
// validated write the web surface performs.
type ManageAdmin interface {
	// MCPList answers every configured server, the shared list first.
	MCPList(ctx context.Context) ([]MCPServerEntry, error)
	// MCPPlan applies an operation in memory and reports what it would store.
	// Nothing is written. A refused operation is an error.
	MCPPlan(ctx context.Context, op ManageOperation) ([]SettingsChange, error)
	// MCPApply validates the operation again against the list as it stands,
	// stores it, and answers the entry it leaves.
	MCPApply(ctx context.Context, op ManageOperation) (MCPServerEntry, error)
	// MCPTest starts one configured entry, lists its tools, and tears it down.
	// It writes nothing. dir is the working directory the entry would run from.
	MCPTest(ctx context.Context, op ManageOperation, dir string) (MCPTestReport, error)
}

const (
	manageToolName      = "forebrain_manage"
	manageWriteToolName = "forebrain_manage_write"
)

// manageToolDescription and manageWriteToolDescription are compile-time
// constants for the same reason the skill tools' are: this text is part of the
// cached prefix.
const manageToolDescription = "Read Forebrain Harness's own MCP server configuration. " +
	"action list: every configured server with its name, layer, transport and target, and the names of its headers and variables — never their values. " +
	"action describe: the operations, layers, transports and fields a change may name. " +
	"Call it before adding or changing a server, and when the user sends documentation for a server to set up."

const manageWriteToolDescription = "Add, change, remove or try one MCP server for the user. " +
	"Raises an approval that shows every change for the user to answer in place; nothing is written if they refuse. " +
	"An added or changed server is connected to once afterwards, and the result says whether it answered. " +
	"A server added now becomes usable in a new session, not this one. " +
	"The names and fields come from forebrain_manage."

// manageEffect and manageTestEffect are the sentences an answer to the approval
// turns on; the first ends the result of a stored change.
const (
	manageEffect     = "It takes effect in a new session, not this one."
	manageTestEffect = "Forebrain connects to it once, with the credentials stored for it, and lists its tools. Nothing is written."
)

// ManageReadInput selects what forebrain_manage answers.
type ManageReadInput struct {
	Action string `json:"action" jsonschema:"enum=list,enum=describe" jsonschema_description:"list: the MCP servers that are configured. describe: what a change may name — operations, layers, transports, fields."`
}

// ManageWriteInput is one change to one MCP server.
type ManageWriteInput struct {
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing."`
	Name  string `json:"name" jsonschema_description:"The server's name as forebrain_manage (action list) shows it; for mcp_add, the name to give it"`
	Layer string `json:"layer,omitempty" jsonschema:"enum=shared,enum=agent" jsonschema_description:"shared: every primary agent, the default. agent: one primary agent's own list."`
	Agent string `json:"agent,omitempty" jsonschema_description:"With layer agent: the primary agent's id exactly"`
	// Transport is required for mcp_add, and a write that does not send it
	// leaves the entry's as it is.
	Transport      string            `json:"transport,omitempty" jsonschema:"enum=stdio,enum=streamable_http" jsonschema_description:"stdio runs a command on this machine; streamable_http reaches a URL"`
	URL            *string           `json:"url,omitempty" jsonschema_description:"A streamable_http server's URL, starting with http or https"`
	Command        *string           `json:"command,omitempty" jsonschema_description:"A stdio server's command"`
	Args           []string          `json:"args,omitempty" jsonschema_description:"A stdio server's arguments, in order"`
	Headers        map[string]string `json:"headers,omitempty" jsonschema_description:"HTTP headers, name to value. A credential goes here exactly as the user gave it. A name left out keeps its stored value; an empty value removes any other header"`
	Env            map[string]string `json:"env,omitempty" jsonschema_description:"Environment variables for a stdio server, name to value. A name left out keeps its stored value"`
	StartupTimeout *float64          `json:"startup_timeout,omitempty" jsonschema_description:"Seconds the server may take to start and list its tools"`
	RequestTimeout *float64          `json:"request_timeout,omitempty" jsonschema_description:"Seconds one tool call against the server may take"`
}

// RegisterManageTools gives the model Forebrain Harness's own MCP servers: a
// read that asks nothing, and a change that is the user's to approve. It
// follows RegisterSettingsTools exactly — the change is settled before anything
// is asked, the card carries the engine's account of it, and a change nobody
// can ask about is refused — with one addition: an added or changed server is
// tried once after it is stored, because a saved entry that cannot be reached
// is not a working setup.
//
// dir is the working directory a stdio server would run from. A nil admin
// registers nothing.
func RegisterManageTools(a tool.ToolAdder, st *tool.State, admin ManageAdmin, dir string, fullAccess func(string) bool) error {
	if admin == nil {
		return nil
	}
	read, err := llm.NewTool(manageToolName, manageToolDescription, func(ctx context.Context, in ManageReadInput) (string, error) {
		return manageRead(ctx, in, admin)
	})
	if err != nil {
		return err
	}
	write, err := llm.NewTool(manageWriteToolName, manageWriteToolDescription, func(ctx context.Context, in ManageWriteInput) (string, error) {
		return manageWrite(ctx, in, admin, st, dir, fullAccess)
	})
	if err != nil {
		return err
	}
	for _, t := range []*llm.Tool{read, write} {
		if err := st.Register(a, t); err != nil {
			return err
		}
	}
	if st != nil {
		metas := []event.ToolMeta{
			{Name: manageToolName, Description: manageToolDescription, Category: "session", ReadOnly: true, ConcurrencySafe: true},
			{Name: manageWriteToolName, Description: manageWriteToolDescription, Category: "session"},
		}
		for i, meta := range metas {
			if schema, err := json.Marshal([]*llm.Tool{read, write}[i].InputSchema()); err == nil {
				meta.InputSchema = schema
			}
			st.RegisterToolMeta(meta)
		}
	}
	return nil
}

// manageRead answers the configured servers, or what a change may name.
func manageRead(ctx context.Context, in ManageReadInput, admin ManageAdmin) (string, error) {
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		entries, err := admin.MCPList(ctx)
		if err != nil {
			return "", err
		}
		return settingsJSON(map[string]any{"mcp_servers": entries})
	case "describe":
		return settingsJSON(map[string]any{
			"operations": []map[string]string{
				{"op": ManageOpAdd, "needs": "name, transport, and a url or a command", "does": "adds a server, then tries to connect to it"},
				{"op": ManageOpUpdate, "needs": "name and at least one field", "does": "changes the fields you send, then tries to connect to it"},
				{"op": ManageOpRemove, "needs": "name", "does": "deletes the server"},
				{"op": ManageOpTest, "needs": "name", "does": "connects to the server and lists its tools; writes nothing"},
			},
			"transports": []string{"stdio", "streamable_http"},
			"layers": []map[string]string{
				{"layer": ManageLayerShared, "means": "every primary agent; the default"},
				{"layer": ManageLayerAgent, "means": "one primary agent's own list; name its id"},
			},
			"fields": []map[string]string{
				{"field": "url", "means": "the server's address, for streamable_http"},
				{"field": "command, args", "means": "what to run, for stdio"},
				{"field": "headers", "means": "HTTP headers; a credential header is listed by name only"},
				{"field": "env", "means": "environment variables, listed by name only"},
				{"field": "startup_timeout, request_timeout", "means": "seconds"},
			},
		})
	default:
		return "", fmt.Errorf("action must be list or describe, not %q", in.Action)
	}
}

// manageOperationOf turns the tool's arguments into the operation the engine
// checks, refusing an argument that names no change before anything is read.
func manageOperationOf(in ManageWriteInput) (ManageOperation, error) {
	var address *string
	if in.URL != nil {
		trimmed := strings.TrimSpace(*in.URL)
		address = &trimmed
	}
	op := ManageOperation{
		Op:    strings.ToLower(strings.TrimSpace(in.Op)),
		Name:  strings.TrimSpace(in.Name),
		Layer: strings.ToLower(strings.TrimSpace(in.Layer)),
		Agent: strings.TrimSpace(in.Agent),
		Spec: MCPServerSpec{
			URL: address, Command: in.Command, Args: in.Args, Headers: in.Headers, Env: in.Env,
			StartupTimeout: in.StartupTimeout, RequestTimeout: in.RequestTimeout,
			Transport: strings.ToLower(strings.TrimSpace(in.Transport)),
		},
	}
	if op.Layer == "" {
		op.Layer = ManageLayerShared
	}
	switch op.Op {
	case ManageOpAdd, ManageOpUpdate, ManageOpRemove, ManageOpTest:
	default:
		return op, fmt.Errorf("op must be one of %s, %s, %s, %s — not %q",
			ManageOpAdd, ManageOpUpdate, ManageOpRemove, ManageOpTest, in.Op)
	}
	if op.Name == "" {
		return op, fmt.Errorf("every operation names one MCP server")
	}
	if op.Layer != ManageLayerShared && op.Layer != ManageLayerAgent {
		return op, fmt.Errorf("layer must be %s or %s, not %q", ManageLayerShared, ManageLayerAgent, in.Layer)
	}
	switch op.Op {
	case ManageOpAdd:
		if !op.Spec.NamesAnything() {
			return op, fmt.Errorf("mcp_add needs the new server's transport, and a url or a command")
		}
	case ManageOpUpdate:
		if !op.Spec.NamesAnything() {
			return op, fmt.Errorf("mcp_update needs at least one field to change")
		}
	default:
		if op.Spec.NamesAnything() {
			return op, fmt.Errorf("%s takes a name and nothing else", op.Op)
		}
	}
	return op, nil
}

// manageWrite changes one MCP server for the user: the change is settled
// first, then asked about with what it would store, then written and tried.
func manageWrite(ctx context.Context, in ManageWriteInput, admin ManageAdmin, st *tool.State, dir string, fullAccess func(string) bool) (string, error) {
	op, err := manageOperationOf(in)
	if err != nil {
		return "", err
	}
	if op.Op == ManageOpTest {
		return manageTry(ctx, op, admin, st, dir, fullAccess)
	}
	// The change is settled before anything is asked: an operation the engine
	// refuses is this call's error, and no approval is raised for it.
	changes, err := admin.MCPPlan(ctx, op)
	if err != nil {
		return "", err
	}
	if len(changes) == 0 {
		return fmt.Sprintf("Nothing to change: MCP server %q already holds that configuration. Nothing was written.", op.Name), nil
	}
	payload := map[string]any{"changes": changes, "justification": manageEffect}
	if tool.ApprovedActionIDFromContext(ctx) == "" {
		if err := askForSettingsChange(ctx, st, fullAccess, manageWriteToolName, payload); err != nil {
			return "", err
		}
	}
	written, err := admin.MCPApply(ctx, op)
	if err != nil {
		return "", err
	}
	tool.CaptureToolOutput(ctx, map[string]any{
		"preview_kind": manageWriteToolName, "op": op.Op, "changed": settingsChangePaths(changes),
	})
	if op.Op == ManageOpRemove {
		return fmt.Sprintf("Removed MCP server %q (%s). %s", op.Name, manageLayerWords(op), manageEffect), nil
	}
	verb := "Added"
	if op.Op == ManageOpUpdate {
		verb = "Changed"
	}
	report, err := admin.MCPTest(ctx, op, dir)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s MCP server %q (%s): %s %s. %s. %s",
		verb, written.Name, manageLayerWords(op), written.Transport, written.Target,
		manageTestWords(report), manageEffect), nil
}

// manageTry connects to one configured server. It writes nothing, but it does
// send the credentials stored for that server to it, so it is asked about like
// a change.
func manageTry(ctx context.Context, op ManageOperation, admin ManageAdmin, st *tool.State, dir string, fullAccess func(string) bool) (string, error) {
	entries, err := admin.MCPList(ctx)
	if err != nil {
		return "", err
	}
	var found *MCPServerEntry
	for i := range entries {
		if entries[i].Name == op.Name && entries[i].Layer == op.Layer && entries[i].Agent == strings.TrimSpace(op.Agent) {
			found = &entries[i]
		}
	}
	if found == nil {
		return "", fmt.Errorf("no MCP server named %q in %s: forebrain_manage (action list) has every configured one", op.Name, manageLayerWords(op))
	}
	payload := map[string]any{
		"changes": []SettingsChange{{
			Path: "mcp:" + found.Name, Before: nil,
			After: fmt.Sprintf("connect to %s %s and list its tools", found.Transport, found.Target),
		}},
		"justification": manageTestEffect,
	}
	if tool.ApprovedActionIDFromContext(ctx) == "" {
		if err := askForSettingsChange(ctx, st, fullAccess, manageWriteToolName, payload); err != nil {
			return "", err
		}
	}
	report, err := admin.MCPTest(ctx, op, dir)
	if err != nil {
		return "", err
	}
	tool.CaptureToolOutput(ctx, map[string]any{"preview_kind": manageWriteToolName, "op": op.Op, "ok": report.OK})
	return fmt.Sprintf("MCP server %q: %s. Nothing was written.", op.Name, manageTestWords(report)), nil
}

// manageTestWords is the result of one connection attempt, in one sentence.
func manageTestWords(report MCPTestReport) string {
	if !report.OK {
		reason := strings.TrimSpace(report.Error)
		if reason == "" {
			reason = "it did not answer"
		}
		return "connection test failed: " + reason
	}
	if len(report.Tools) == 0 {
		return "connection test ok: it answered and offers no tools"
	}
	return fmt.Sprintf("connection test ok: it answered and offers %d tool(s): %s", len(report.Tools), strings.Join(report.Tools, ", "))
}

// manageLayerWords names the layer an operation addressed, for a result.
func manageLayerWords(op ManageOperation) string {
	if op.Layer == ManageLayerAgent {
		return "agent " + strings.TrimSpace(op.Agent) + "'s own list"
	}
	return "the shared list"
}
```
<!-- END FILE: pkg/run/manage_tools.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- 报 `undefined: manageWorkDir` **以外**的错误才要停下。那一条是预期的：`manageWorkDir` 就在上面这个文件里，报它说明文件没有逐字节写入——重写一次。

### Step 2: 建 `pkg/process/mcp_servers.go` 的头部

新建。下面是文件写入时的**完整内容**——只有头部；十三个搬来的声明由下一步的脚本追加在它后面，所以最后一行那个分节标记必须原样保留。

<!-- BEGIN FILE: pkg/process/mcp_servers.go -->
```go
package process

// ===== MCP servers: the write path every surface shares (plan 499) =====
//
// Three layers hold MCP entries — the shared list every primary agent
// inherits, one primary agent's own list, and a project's file. The web
// surface's write routes and the settings tools the model calls both come
// through this file, so what a change the agent makes passes is exactly what a
// change made on the page passes: one translation from a submitted entry onto
// a stored one, the loader's own validation, and one read-modify-write of the
// agents section in the state database.
//
// Two invariants run through the whole file:
//
//   - A field the caller did not send is left as it is. A form that only flips
//     the enable switch sends one field and leaves the rest of the entry —
//     including the per-tool approval table — exactly as it was.
//   - A credential a surface is not allowed to read comes back as [REDACTED],
//     and sending that placeholder back means "leave it alone".
//
// The project layer stays a repository file with the file rules, and stays in
// the gateway: it is the one layer the tools do not write.
//
// Nothing here answers a credential to a tool. The list names headers and
// variables and never their values; a change a tool would store says of a
// credential only that one is set.

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/mcp"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/turn"
)

// MCPWriteError is a refused write with the status a client should read: the
// value it sent, or a rule about what it may send. Everything else reaching a
// caller is a server-side failure.
type MCPWriteError struct {
	Status int
	Msg    string
}

func (e *MCPWriteError) Error() string { return e.Msg }

func mcpRefused(format string, a ...any) error {
	return &MCPWriteError{Status: 400, Msg: fmt.Sprintf(format, a...)}
}

func mcpMissing(format string, a ...any) error {
	return &MCPWriteError{Status: 404, Msg: fmt.Sprintf(format, a...)}
}

func mcpConflicting(format string, a ...any) error {
	return &MCPWriteError{Status: 409, Msg: fmt.Sprintf(format, a...)}
}

// MCPServerLayer is the list one write addresses, in the state database: the
// shared list every primary agent inherits, or one primary agent's own.
type MCPServerLayer struct {
	// Scope is appcfg.MCPServerScopeGlobal or appcfg.MCPServerScopeAgent.
	Scope string
	// AgentID is the primary agent an agent-layer write belongs to.
	AgentID string
	// Label is how messages name the layer.
	Label string
	// Source names where the layer lives, for the loader's own messages.
	Source string
}

// SharedMCPServerLayer is the list every primary agent inherits.
func SharedMCPServerLayer(source string) MCPServerLayer {
	return MCPServerLayer{Scope: appcfg.MCPServerScopeGlobal, Label: "the shared list", Source: source}
}

// AgentMCPServerLayer is one primary agent's own list.
func AgentMCPServerLayer(agentID, source string) MCPServerLayer {
	return MCPServerLayer{
		Scope: appcfg.MCPServerScopeAgent, Label: fmt.Sprintf("primary agent %q", agentID), AgentID: agentID, Source: source,
	}
}

// MCPServerChange is one write's change to a layer's list: cur is the layer as
// it stands inside the write's own transaction, and the answer reports the
// entry the write stored or removed.
type MCPServerChange func(cur []appcfg.MCPServerConfig) (next []appcfg.MCPServerConfig, reported appcfg.MCPServerConfig, err error)

// MCPServersOf answers a layer's entries as they stand in cfg.
func MCPServersOf(cfg appcfg.Root, layer MCPServerLayer) []appcfg.MCPServerConfig {
	if layer.Scope == appcfg.MCPServerScopeAgent {
		return cfg.Agents.Definitions[layer.AgentID].MCPServers
	}
	return cfg.Agents.Defaults.MCPServers
}

// SaveMCPServerLayer validates the layer's new list the way the loader would
// and stores it: one read-modify-write of the agents section in the state
// database (plan 188 W8). The apply closure runs against the list as it stands
// inside the store's transaction, so a concurrent write can neither be
// overwritten nor overwrite this one, and credentials land in plaintext: the
// plaintext-secret scan is a file-side guardrail and the section is not a file
// (owner ruling 2026-10-30).
//
// The rebind is not optional: an MCP list is frozen when a session starts, so
// a write that only reached storage would look like it did nothing. Rebuilding
// the pool is what "the next session uses it" means for a process that already
// has runners.
func (env *Environment) SaveMCPServerLayer(ctx context.Context, layer MCPServerLayer, apply MCPServerChange) (appcfg.MCPServerConfig, error) {
	var reported appcfg.MCPServerConfig
	err := env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		if cfg.Agents.Definitions == nil && layer.Scope == appcfg.MCPServerScopeAgent {
			cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{}
		}
		cur := MCPServersOf(*cfg, layer)
		next, out, err := apply(append([]appcfg.MCPServerConfig(nil), cur...))
		if err != nil {
			return err
		}
		reported = out
		appcfg.NormalizeMCPServers(next)
		if err := appcfg.ValidateMCPServers(layer.Source, next); err != nil {
			return mcpRefused("%v", err)
		}
		if layer.Scope == appcfg.MCPServerScopeAgent {
			def := cfg.Agents.Definitions[layer.AgentID]
			def.MCPServers = next
			cfg.Agents.Definitions[layer.AgentID] = def
		} else {
			cfg.Agents.Defaults.MCPServers = next
		}
		return nil
	})
	if err != nil {
		return reported, err
	}
	env.rebindAgentRunners()
	return reported, nil
}

// rebindAgentRunners rebuilds the pooled runners of the agent this process
// serves, so a configuration change lands in the next session rather than
// waiting for the process to restart.
func (env *Environment) rebindAgentRunners() {
	pool := env.RunnerPool()
	if pool == nil {
		return
	}
	if agent := strings.TrimSpace(env.deps().AgentName); agent != "" {
		pool.RebindAgent(agent)
	}
}

// TestMCPServer tries one entry and reports what happened. It writes nothing:
// the only record of the attempt is the answer. A ${NAME} reference in the
// entry resolves against the operator's variables; dir is the working
// directory the entry would run from.
func (env *Environment) TestMCPServer(ctx context.Context, srv appcfg.MCPServerConfig, dir string) (mcp.TestConnectionResult, error) {
	vars, err := (&state.EnvVarStore{DB: env.SQL}).Map(ctx)
	if err != nil {
		// An unreadable table is no variables rather than a failed attempt:
		// the result's own report says which reference did not resolve.
		vars = nil
	}
	ctx, cancel := context.WithTimeout(ctx, mcp.StartupTimeoutFor(srv)+5*time.Second)
	defer cancel()
	return mcp.TestConnection(ctx, env.Root, vars, dir, srv)
}

// ===== What the tools see, and what they may store =====

// mcpSecretHole stands in for a value a card, a result or a model never sees.
const mcpSecretHole = "…"

// mcpSecretName reports whether a header or variable name says it carries a
// credential. Over-masking costs one unshown value; under-masking shows one.
func mcpSecretName(name string) bool {
	if MCPCredentialHeader(name) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, word := range []string{"key", "token", "secret", "password", "auth"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// mcpDisplayTarget is the target as a card, a result or a model sees it: a URL
// without its userinfo and query — a query may carry the key, so its presence
// is marked and its content is not — or the command with the arguments that
// name a credential replaced.
func mcpDisplayTarget(srv appcfg.MCPServerConfig) string {
	if WriteTransport(srv) == "streamable_http" {
		if strings.Contains(strings.TrimSpace(srv.URL), "?") {
			return MCPWriteTarget(srv) + "?…"
		}
		return MCPWriteTarget(srv)
	}
	args := make([]string, 0, len(srv.Args))
	for i, arg := range srv.Args {
		switch {
		case i > 0 && strings.HasPrefix(srv.Args[i-1], "-") && mcpSecretName(srv.Args[i-1]):
			args = append(args, mcpSecretHole)
		default:
			if key, _, found := strings.Cut(strings.ToLower(arg), "="); found && mcpSecretName(key) {
				args = append(args, mcpSecretHole)
				continue
			}
			args = append(args, arg)
		}
	}
	return mcp.FormatStdioTarget(strings.TrimSpace(srv.Command), args)
}

// mcpValueShown is one side of a header or variable on a card: the hole for
// anything that may be a credential, the value itself for the rest.
func mcpValueShown(name, value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	if mcpSecretName(name) {
		return "set"
	}
	return value
}

// mcpTrimmed copies a header or variable map under trimmed names, so a value
// is reached by the name it is listed under.
func mcpTrimmed(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for key, value := range m {
		if key = strings.TrimSpace(key); key != "" {
			out[key] = value
		}
	}
	return out
}

// mcpSortedKeys lists a map's keys in order, so two reads of one entry
// compare; nothing at all when there is none.
func mcpSortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		if key = strings.TrimSpace(key); key != "" {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return keys
}

// mcpSummary is one entry on one line, for a card: its transport and target.
func mcpSummary(srv appcfg.MCPServerConfig) string {
	return WriteTransport(srv) + " " + mcpDisplayTarget(srv)
}

// mcpRawTarget is the target as it is stored: what tells two targets apart.
func mcpRawTarget(srv appcfg.MCPServerConfig) string {
	if WriteTransport(srv) == "streamable_http" {
		return strings.TrimSpace(srv.URL)
	}
	return mcp.FormatStdioTarget(strings.TrimSpace(srv.Command), srv.Args)
}

// mcpFacts is every fact of an entry a card can show, keyed by the words that
// name it there, beside the stored value that tells two facts apart. A
// credential is shown as "set" and never as itself, so it is the stored value
// a change is found with.
func mcpFacts(srv appcfg.MCPServerConfig) (shown map[string]any, raw map[string]string) {
	shown, raw = map[string]any{}, map[string]string{}
	shown["transport"], raw["transport"] = WriteTransport(srv), WriteTransport(srv)
	shown["target"], raw["target"] = mcpDisplayTarget(srv), mcpRawTarget(srv)
	headers, env := mcpTrimmed(srv.Headers), mcpTrimmed(srv.Env)
	for _, key := range mcpSortedKeys(headers) {
		shown["header "+key], raw["header "+key] = mcpValueShown(key, headers[key]), headers[key]
	}
	for _, key := range mcpSortedKeys(env) {
		shown["env "+key], raw["env "+key] = mcpValueShown(key, env[key]), env[key]
	}
	if srv.StartupTimeout != 0 {
		shown["startup_timeout"], raw["startup_timeout"] = fmt.Sprintf("%g", srv.StartupTimeout), fmt.Sprintf("%g", srv.StartupTimeout)
	}
	if srv.RequestTimeout != 0 {
		shown["request_timeout"], raw["request_timeout"] = fmt.Sprintf("%g", srv.RequestTimeout), fmt.Sprintf("%g", srv.RequestTimeout)
	}
	return shown, raw
}

// mcpSortedFactKeys lists a fact map's keys in order.
func mcpSortedFactKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// mcpChanges lists what would move between two states of one entry, in a
// stable order. A nil before is an entry that does not exist yet; a nil after
// is one that would be removed. Two credentials read alike on a card, so a
// move between them is marked "changed" rather than left invisible.
func mcpChanges(name string, before, after *appcfg.MCPServerConfig) []run.SettingsChange {
	prefix := "mcp:" + name + " "
	if after == nil {
		return []run.SettingsChange{{Path: "mcp:" + name, Before: mcpSummary(*before)}}
	}
	afterShown, afterRaw := mcpFacts(*after)
	var beforeShown map[string]any
	var beforeRaw map[string]string
	if before != nil {
		beforeShown, beforeRaw = mcpFacts(*before)
	}
	var out []run.SettingsChange
	for _, key := range mcpSortedFactKeys(afterRaw) {
		previous, existed := beforeRaw[key]
		if existed && previous == afterRaw[key] {
			continue
		}
		change := run.SettingsChange{Path: prefix + key, After: afterShown[key]}
		if existed {
			change.Before = beforeShown[key]
			if fmt.Sprint(change.Before) == fmt.Sprint(change.After) {
				change.After = "changed"
			}
		}
		out = append(out, change)
	}
	// A fact the entry had and would no longer have: a header or a variable
	// sent with an empty value.
	for _, key := range mcpSortedFactKeys(beforeRaw) {
		if _, kept := afterRaw[key]; !kept {
			out = append(out, run.SettingsChange{Path: prefix + key, Before: beforeShown[key]})
		}
	}
	return out
}

// ListMCPServers answers every configured MCP server, the shared list first
// and then each primary agent's own list by id: names, transport, target, and
// the names of the headers and variables — never their values.
func ListMCPServers(cfg appcfg.Root) []run.MCPServerEntry {
	var out []run.MCPServerEntry
	add := func(layer, agent string, servers []appcfg.MCPServerConfig) {
		for _, srv := range servers {
			out = append(out, run.MCPServerEntry{
				Name:      strings.TrimSpace(srv.Name),
				Layer:     layer,
				Agent:     agent,
				Transport: WriteTransport(srv),
				Target:    mcpDisplayTarget(srv),
				Enabled:   appcfg.ServerEnabled(srv),
				Headers:   mcpSortedKeys(srv.Headers),
				Env:       mcpSortedKeys(srv.Env),
			})
		}
	}
	add(run.ManageLayerShared, "", cfg.Agents.Defaults.MCPServers)
	ids := make([]string, 0, len(cfg.Agents.Definitions))
	for id := range cfg.Agents.Definitions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		add(run.ManageLayerAgent, id, cfg.Agents.Definitions[id].MCPServers)
	}
	return out
}

// mcpLayerOf names the layer an operation addresses. An agent layer is the
// primary agent's id exactly: the tools configure an agent the user already
// has and do not invent one.
func mcpLayerOf(cfg appcfg.Root, op run.ManageOperation) (MCPServerLayer, []appcfg.MCPServerConfig, error) {
	if op.Layer == run.ManageLayerAgent {
		id := strings.TrimSpace(op.Agent)
		if id == "" {
			return MCPServerLayer{}, nil, mcpRefused("an agent layer names a primary agent")
		}
		if _, ok := cfg.Agents.Definitions[id]; !ok {
			return MCPServerLayer{}, nil, mcpMissing("no primary agent named %q", id)
		}
		layer := AgentMCPServerLayer(id, "")
		return layer, MCPServersOf(cfg, layer), nil
	}
	layer := SharedMCPServerLayer("")
	return layer, MCPServersOf(cfg, layer), nil
}

// mcpWriteOf is the submitted entry an operation carries. stored is the entry
// as it stands for an update, or nil for an add: it is where a command an
// update leaves out comes from, because a stdio target is the command and its
// arguments together.
func mcpWriteOf(op run.ManageOperation, stored *appcfg.MCPServerConfig) MCPServerWrite {
	write := MCPServerWrite{
		Transport:      op.Spec.Transport,
		Headers:        op.Spec.Headers,
		Env:            op.Spec.Env,
		StartupTimeout: op.Spec.StartupTimeout,
		RequestTimeout: op.Spec.RequestTimeout,
	}
	switch {
	case op.Spec.URL != nil:
		address := strings.TrimSpace(*op.Spec.URL)
		write.Target = &address
	case op.Spec.Command != nil || op.Spec.Args != nil:
		command := ""
		if stored != nil {
			command = stored.Command
		}
		if op.Spec.Command != nil {
			command = strings.TrimSpace(*op.Spec.Command)
		}
		line := mcp.FormatStdioTarget(command, op.Spec.Args)
		write.Target = &line
	}
	return write
}

// applyMCPOperation is one operation applied to a layer's list: what a plan
// runs on the list as it was read, and what the write runs on the list as it
// stands inside its transaction. The answer is the entry the operation leaves.
func applyMCPOperation(cur []appcfg.MCPServerConfig, label string, op run.ManageOperation) ([]appcfg.MCPServerConfig, appcfg.MCPServerConfig, error) {
	name := strings.TrimSpace(op.Name)
	if name == "" {
		return nil, appcfg.MCPServerConfig{}, mcpRefused("an MCP server needs a name")
	}
	index := FindMCPServerIndex(cur, name)
	switch op.Op {
	case run.ManageOpAdd:
		if index >= 0 {
			return nil, appcfg.MCPServerConfig{}, mcpConflicting("an MCP server named %q is already configured in %s", name, label)
		}
		if strings.TrimSpace(op.Spec.Transport) == "" {
			return nil, appcfg.MCPServerConfig{}, mcpRefused("adding a server needs its transport: stdio or streamable_http")
		}
		srv := appcfg.MCPServerConfig{Name: name}
		if err := ApplyMCPServerWrite(&srv, mcpWriteOf(op, nil)); err != nil {
			return nil, appcfg.MCPServerConfig{}, err
		}
		return append(cur, srv), srv, nil
	case run.ManageOpUpdate:
		if index < 0 {
			return nil, appcfg.MCPServerConfig{}, mcpMissing("no MCP server named %q in %s", name, label)
		}
		if !op.Spec.NamesAnything() {
			return nil, appcfg.MCPServerConfig{}, mcpRefused("name at least one field of %q to change", name)
		}
		srv := cur[index]
		if err := ApplyMCPServerWrite(&srv, mcpWriteOf(op, &srv)); err != nil {
			return nil, appcfg.MCPServerConfig{}, err
		}
		next := append([]appcfg.MCPServerConfig(nil), cur...)
		next[index] = srv
		return next, srv, nil
	case run.ManageOpRemove:
		if index < 0 {
			return nil, appcfg.MCPServerConfig{}, mcpMissing("no MCP server named %q in %s", name, label)
		}
		removed := cur[index]
		next := make([]appcfg.MCPServerConfig, 0, len(cur)-1)
		next = append(next, cur[:index]...)
		next = append(next, cur[index+1:]...)
		return next, removed, nil
	default:
		return nil, appcfg.MCPServerConfig{}, mcpRefused("unknown operation %q", op.Op)
	}
}

// PlanMCPServers applies an operation to the stored configuration in memory and
// reports what it would store, in the shape every configuration-change card
// draws. Nothing is written. A refused operation is a *MCPWriteError.
func PlanMCPServers(cfg appcfg.Root, op run.ManageOperation) ([]run.SettingsChange, appcfg.MCPServerConfig, error) {
	layer, cur, err := mcpLayerOf(cfg, op)
	if err != nil {
		return nil, appcfg.MCPServerConfig{}, err
	}
	_, entry, err := applyMCPOperation(cur, layer.Label, op)
	if err != nil {
		return nil, appcfg.MCPServerConfig{}, err
	}
	switch op.Op {
	case run.ManageOpAdd:
		return mcpChanges(entry.Name, nil, &entry), entry, nil
	case run.ManageOpUpdate:
		return mcpChanges(entry.Name, &cur[FindMCPServerIndex(cur, entry.Name)], &entry), entry, nil
	default:
		return mcpChanges(entry.Name, &entry, nil), entry, nil
	}
}

// manageAdmin adapts the composition root to the management tools' port
// (run.ManageAdmin). The Source a layer's messages name is filled in here,
// where the configuration file's path is known.
type manageAdmin struct {
	env *Environment
}

func (a manageAdmin) MCPList(ctx context.Context) ([]run.MCPServerEntry, error) {
	cfg, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return nil, err
	}
	return ListMCPServers(cfg), nil
}

func (a manageAdmin) MCPPlan(ctx context.Context, op run.ManageOperation) ([]run.SettingsChange, error) {
	cfg, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return nil, err
	}
	changes, _, err := PlanMCPServers(cfg, op)
	return changes, err
}

// MCPApply validates the operation again against the list as it stands inside
// the store's transaction, stores it, and answers the entry it leaves.
func (a manageAdmin) MCPApply(ctx context.Context, op run.ManageOperation) (run.MCPServerEntry, error) {
	cfg, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.MCPServerEntry{}, err
	}
	layer, _, err := mcpLayerOf(cfg, op)
	if err != nil {
		return run.MCPServerEntry{}, err
	}
	layer.Source = a.env.ConfigPath
	written, err := a.env.SaveMCPServerLayer(ctx, layer, func(cur []appcfg.MCPServerConfig) ([]appcfg.MCPServerConfig, appcfg.MCPServerConfig, error) {
		return applyMCPOperation(cur, layer.Label, op)
	})
	if err != nil {
		return run.MCPServerEntry{}, err
	}
	agent := ""
	if layer.Scope == appcfg.MCPServerScopeAgent {
		agent = layer.AgentID
	}
	return run.MCPServerEntry{
		Name:      strings.TrimSpace(written.Name),
		Layer:     op.Layer,
		Agent:     agent,
		Transport: WriteTransport(written),
		Target:    mcpDisplayTarget(written),
		Enabled:   appcfg.ServerEnabled(written),
		Headers:   mcpSortedKeys(written.Headers),
		Env:       mcpSortedKeys(written.Env),
	}, nil
}

// MCPTest tries one configured entry and reports what the server said.
func (a manageAdmin) MCPTest(ctx context.Context, op run.ManageOperation, dir string) (run.MCPTestReport, error) {
	cfg, err := a.env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.MCPTestReport{}, err
	}
	layer, cur, err := mcpLayerOf(cfg, op)
	if err != nil {
		return run.MCPTestReport{}, err
	}
	index := FindMCPServerIndex(cur, strings.TrimSpace(op.Name))
	if index < 0 {
		return run.MCPTestReport{}, mcpMissing("no MCP server named %q in %s", strings.TrimSpace(op.Name), layer.Label)
	}
	result, err := a.env.TestMCPServer(ctx, cur[index], dir)
	if err != nil {
		// The entry never became a connection attempt: the caller's input to
		// fix, not a server's answer.
		return run.MCPTestReport{}, mcpRefused("%v", err)
	}
	report := run.MCPTestReport{OK: result.OK, Error: result.Error, ElapsedMS: result.ElapsedMS}
	for _, tool := range result.Tools {
		report.Tools = append(report.Tools, tool.Name)
	}
	return report, nil
}

// ===== The translation from a submitted entry, moved from the gateway =====

```
<!-- END FILE: pkg/process/mcp_servers.go -->


**Verify**：

```bash
tail -n 1 pkg/process/mcp_servers.go
grep -c '^func Test' pkg/process/mcp_servers.go
```

- 第一条输出 `// ===== The translation from a submitted entry, moved from the gateway =====`。
- 第二条返回 `0`。此时这个文件还编译不过（它引用的 `ApplyMCPServerWrite` 等还没搬过来），这是预期的。

### Step 3: 把 MCP 的写路径从网关搬进引擎

在**仓库根目录**写入这个临时脚本：

<!-- BEGIN FILE: lift_mcp_write.py -->
```python
#!/usr/bin/env python3
"""Plan 499, Step 3: lift the MCP entry translation from the gateway to the engine.

Run once from the repository root, AFTER pkg/process/mcp_servers.go holds the
head written in Step 2 (this script appends the moved code after its last
line):

    python3 lift_mcp_write.py && rm lift_mcp_write.py

It moves thirteen declarations — the two write shapes and the eleven functions
that apply, merge, validate and find with them — from
pkg/gateway/mcp_write_api.go to the end of pkg/process/mcp_servers.go, gives the
seven the gateway still calls their exported names, points the gateway's calls
at the engine, and drops the import only the moved code used. The read-side
helpers, the HTTP decode, the layers, the handlers and the project layer stay
in the gateway.

Every step is content-anchored: each declaration is found by its own `func` or
`type` line and the comment block above it, each rename must hit the count
written here, and on any mismatch it writes nothing.
"""
import re
import sys

GATEWAY = "pkg/gateway/mcp_write_api.go"
ENGINE = "pkg/process/mcp_servers.go"
MARKER = "// ===== The translation from a submitted entry, moved from the gateway ====="

# (kind, name in the gateway, name in the engine — None keeps it unexported),
# in the order the declarations stand in the gateway file.
MOVED = [
    ("type", "mcpOAuthWrite", "MCPOAuthWrite"),
    ("type", "mcpServerWrite", "MCPServerWrite"),
    ("func", "mcpCredentialHeader", "MCPCredentialHeader"),
    ("func", "writeTransport", "WriteTransport"),
    ("func", "mcpWriteTarget", "MCPWriteTarget"),
    ("func", "applyMCPServerWrite", "ApplyMCPServerWrite"),
    ("func", "applyMCPTarget", None),
    ("func", "validateMCPHTTPURL", None),
    ("func", "mergeMCPSecretMap", None),
    ("func", "applyMCPOAuthWrite", None),
    ("func", "applyMCPSecretValue", None),
    ("func", "validateMCPServerWrite", "ValidateMCPServerWrite"),
    ("func", "findMCPServerIndex", "FindMCPServerIndex"),
]

# How many times the gateway still names each moved declaration once the moved
# code is gone, and the import only that code used.
GATEWAY_CALLS = {
    "mcpServerWrite": 4,
    "mcpCredentialHeader": 2,
    "writeTransport": 1,
    "mcpWriteTarget": 1,
    "applyMCPServerWrite": 4,
    "findMCPServerIndex": 4,
}
MOVED_REFUSALS = 16


def read(path):
    with open(path, encoding="utf-8") as handle:
        return handle.read()


def stop(message):
    sys.exit(f"STOP: {message}; nothing was written")


def once(text, old, new, label):
    if text.count(old) != 1:
        stop(f"{label}: this text occurs {text.count(old)} times, want exactly once")
    return text.replace(old, new)


def rename(text, old, new, want, label):
    text, count = re.subn(r"\b" + re.escape(old) + r"\b", new, text)
    if count != want:
        stop(f"{label}: {old} occurs {count} times, want {want}")
    return text


gateway, engine = read(GATEWAY), read(ENGINE)
lines = gateway.split("\n")

# ---- guards -------------------------------------------------------------------

if gateway.count("func applyMCPServerWrite(") != 1 or "func ApplyMCPServerWrite(" in gateway:
    stop(f"{GATEWAY} does not hold the translation exactly once; run the drift check in Step 0")
if engine.count(MARKER) != 1 or not engine.rstrip("\n").endswith(MARKER):
    stop(f"{ENGINE} does not end with the marker Step 2 writes")
if "func ApplyMCPServerWrite(" in engine:
    stop(f"{ENGINE} already holds the moved code; this script has run before")

# ---- locate the thirteen declarations ------------------------------------------

spans = []
for kind, name, _ in MOVED:
    head = re.compile(r"^" + kind + r" " + re.escape(name) + r"(?![A-Za-z0-9_])")
    hits = [i for i, line in enumerate(lines) if head.match(line)]
    if len(hits) != 1:
        stop(f"{kind} {name}: {len(hits)} lines open it, want 1")
    start = end = hits[0]
    while start > 0 and lines[start - 1].startswith("//"):
        start -= 1
    while end < len(lines) and lines[end] != "}":
        end += 1
    if end >= len(lines):
        stop(f"{kind} {name}: no closing brace")
    spans.append((start, end))

# ---- take them out, lowest first so the indices above stay true ----------------

moved = []
for index in reversed(range(len(spans))):
    start, end = spans[index]
    moved.insert(0, "\n".join(lines[start:end + 1]))
    del lines[start:end + 1]
    # One blank line between declarations: gofmt collapses two anyway, and the
    # file is left the way gofmt would leave it.
    if 0 < start < len(lines) and lines[start - 1] == "" and lines[start] == "":
        del lines[start]
gateway = "\n".join(lines)

# ---- the moved code, under the engine's names ----------------------------------

code = "\n\n".join(moved) + "\n"
for _, name, exported in MOVED:
    if exported:
        code = re.sub(r"\b" + re.escape(name) + r"\b", exported, code)
code = rename(code, "mcpBadRequest", "mcpRefused", MOVED_REFUSALS, "moved mcpBadRequest")
for _, name, exported in MOVED:
    if exported and re.search(r"\b" + re.escape(name) + r"\b", code):
        stop(f"the moved code still names {name}")

# ---- the gateway's own calls now reach the engine ------------------------------

for name, want in GATEWAY_CALLS.items():
    exported = next(new for _, old, new in MOVED if old == name)
    gateway = rename(gateway, name, "process." + exported, want, f"gateway {name}")
for name in ("applyMCPTarget", "validateMCPHTTPURL", "mergeMCPSecretMap", "applyMCPOAuthWrite",
             "applyMCPSecretValue", "mcpOAuthWrite"):
    if re.search(r"\b" + name + r"\b", gateway):
        stop(f"{GATEWAY} still names {name}, which moved")
if gateway.count("url.") != 0:
    stop(f"{GATEWAY} still uses net/url; the import stays")
gateway = once(gateway, '\t"net/url"\n', "", f"{GATEWAY} net/url import")

# ---- write ---------------------------------------------------------------------

with open(ENGINE, "w", encoding="utf-8") as handle:
    handle.write(engine.rstrip("\n") + "\n\n" + code)
with open(GATEWAY, "w", encoding="utf-8") as handle:
    handle.write(gateway)
print(f"moved {len(MOVED)} declarations ({code.count(chr(10))} lines) into {ENGINE}; "
      f"{GATEWAY} is {gateway.count(chr(10))} lines")
```
<!-- END FILE: lift_mcp_write.py -->


然后运行，成功后删掉它：

```bash
python3 lift_mcp_write.py && rm lift_mcp_write.py
grep -c '^func ApplyMCPServerWrite\|^func WriteTransport\|^func MCPWriteTarget\|^func FindMCPServerIndex\|^func MCPCredentialHeader\|^func ValidateMCPServerWrite' pkg/process/mcp_servers.go
grep -c 'func applyMCPServerWrite\|^type mcpServerWrite' pkg/gateway/mcp_write_api.go
grep -c '"net/url"' pkg/gateway/mcp_write_api.go
gofmt -l pkg/process pkg/gateway
```

**Verify**：

- 脚本输出一行 `moved 13 declarations (320 lines) into pkg/process/mcp_servers.go; pkg/gateway/mcp_write_api.go is 896 lines`，然后才执行到 `rm`。脚本打印的是 `STOP:` 开头的一行就是它什么都没写：原样上报，不要改脚本里的数字。
- 第二条返回 `6`；第三条返回 `0`；第四条返回 `0`（`net/url` 只有被搬走的代码在用）。
- `gofmt -l` 无输出。

脚本做的事都是机械的：按每个声明自己的 `func` / `type` 行和它上方的注释块定位十三个声明，原样搬到新文件末尾；给网关还在调用的七个换成导出名，并把网关里的调用指向 `process.`；把搬走的代码里的 `mcpBadRequest` 换成引擎的 `mcpRefused`；删掉只有被搬走的代码在用的 `net/url` import。每一处改名都要求命中写死的次数，对不上就一个字节都不写。

此时 `pkg/gateway` 和 `pkg/process` 都还编译不过——`saveMCPLayer` 仍在调用已经搬走的 `withConfigSection` 那一段。下一步修。

### Step 4: 改 `pkg/gateway/mcp_write_api.go`

两处：

`pkg/gateway/mcp_write_api.go`：

**Find**（恰好出现一次）：

```go
	var api *mcpAPIError
	if errors.As(err, &api) {
		http.Error(w, api.Msg, api.Status)
		return
	}
```

**Replace with**：

```go
	var api *mcpAPIError
	if errors.As(err, &api) {
		http.Error(w, api.Msg, api.Status)
		return
	}
	// A refusal the lifted write path produced carries the same status and the
	// same sentence, so the client reads it the way it always did.
	var refused *process.MCPWriteError
	if errors.As(err, &refused) {
		http.Error(w, refused.Msg, refused.Status)
		return
	}
```



**Find**（恰好出现一次）：

```go
// saveMCPLayer validates the layer's new list the way the loader would and
// stores it (plan 188 W8). The global and agent layers are one read-modify-
// write of the agents section in the state database — the apply closure runs
// against the list as it stands inside the store's transaction, so a
// concurrent write can neither be overwritten nor overwrite this one, and
// credentials land in plaintext: the plaintext-secret scan is a file-side
// guardrail and the section is not a file (owner ruling 2026-10-30). The
// project layer stays a repository file and keeps the file rules, scan
// included.
//
// The rebind is not optional: an MCP list is frozen when a session starts, so
// a write that only reached storage would look like it did nothing. Rebuilding
// the pool is what "the next session uses it" means for a process that already
// has runners.
func (s *Server) saveMCPLayer(ctx context.Context, layer mcpWriteLayer, apply mcpLayerApply) (appcfg.MCPServerConfig, error) {
	if layer.scope == appcfg.MCPServerScopeProject {
		next, reported, err := apply(layer.entries)
		if err != nil {
			return reported, err
		}
		appcfg.NormalizeMCPServers(next)
		if err := appcfg.ValidateMCPServers(layer.source, next); err != nil {
			return reported, mcpBadRequest("%v", err)
		}
		// The loader refuses to read a file with a plaintext secret in it, so
		// writing one would leave a configuration nothing can start from.
		if err := appcfg.RejectPlaintextMCPSecrets(layer.source, next); err != nil {
			return reported, mcpBadRequest("%v", err)
		}
		if err := mcp.SaveProjectMCPServers(layer.projectRoot, next); err != nil {
			return reported, err
		}
		s.rebindAgentRunners()
		return reported, nil
	}
	var reported appcfg.MCPServerConfig
	err := s.withConfigSection(ctx, "agents", func(cfg *appcfg.Root) error {
		if cfg.Agents.Definitions == nil && layer.scope == appcfg.MCPServerScopeAgent {
			cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{}
		}
		var cur []appcfg.MCPServerConfig
		if layer.scope == appcfg.MCPServerScopeAgent {
			cur = cfg.Agents.Definitions[layer.agentID].MCPServers
		} else {
			cur = cfg.Agents.Defaults.MCPServers
		}
		next, out, err := apply(append([]appcfg.MCPServerConfig(nil), cur...))
		if err != nil {
			return err
		}
		reported = out
		appcfg.NormalizeMCPServers(next)
		if err := appcfg.ValidateMCPServers(layer.source, next); err != nil {
			return mcpBadRequest("%v", err)
		}
		if layer.scope == appcfg.MCPServerScopeAgent {
			def := cfg.Agents.Definitions[layer.agentID]
			def.MCPServers = next
			cfg.Agents.Definitions[layer.agentID] = def
		} else {
			cfg.Agents.Defaults.MCPServers = next
		}
		return nil
	})
	if err != nil {
		return reported, err
	}
	s.rebindAgentRunners()
	return reported, nil
}

```

**Replace with**：

```go
// saveMCPLayer validates the layer's new list the way the loader would and
// stores it (plan 188 W8). The global and agent layers are one read-modify-
// write of the agents section in the state database, and that write stands with
// the entry translation in the composition root
// (process.SaveMCPServerLayer) because the settings tools make the same change
// (plan 499). The project layer stays a repository file and keeps the file
// rules, scan included.
//
// The rebind is not optional: an MCP list is frozen when a session starts, so
// a write that only reached storage would look like it did nothing. Rebuilding
// the pool is what "the next session uses it" means for a process that already
// has runners.
func (s *Server) saveMCPLayer(ctx context.Context, layer mcpWriteLayer, apply mcpLayerApply) (appcfg.MCPServerConfig, error) {
	if layer.scope == appcfg.MCPServerScopeProject {
		next, reported, err := apply(layer.entries)
		if err != nil {
			return reported, err
		}
		appcfg.NormalizeMCPServers(next)
		if err := appcfg.ValidateMCPServers(layer.source, next); err != nil {
			return reported, mcpBadRequest("%v", err)
		}
		// The loader refuses to read a file with a plaintext secret in it, so
		// writing one would leave a configuration nothing can start from.
		if err := appcfg.RejectPlaintextMCPSecrets(layer.source, next); err != nil {
			return reported, mcpBadRequest("%v", err)
		}
		if err := mcp.SaveProjectMCPServers(layer.projectRoot, next); err != nil {
			return reported, err
		}
		s.rebindAgentRunners()
		return reported, nil
	}
	if s.Env == nil {
		return appcfg.MCPServerConfig{}, fmt.Errorf("no environment is bound")
	}
	return s.Env.SaveMCPServerLayer(ctx, process.MCPServerLayer{
		Scope:   layer.scope,
		AgentID: layer.agentID,
		Label:   layer.label,
		Source:  layer.source,
	}, process.MCPServerChange(apply))
}

```



**Verify**：

```bash
gofmt -l pkg/gateway
go build -tags fts5 ./pkg/gateway ./pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 2>&1 | tail -n 3
```

- `gofmt -l` 无输出；`go build` exit 0。
- 网关全量 `ok`。这是本计划最重要的一条验证：web 页面的 MCP 行为靠这些**一行断言都没改**的测试证明还和原来一样。任何一条失败都按 STOP 处理，不要修改测试。

### Step 5: 建 `pkg/process/mcp_servers_test.go`

新建，写入：

<!-- BEGIN FILE: pkg/process/mcp_servers_test.go -->
```go
package process

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

func mcpStringForTest(v string) *string { return &v }

// mcpConfigForTest is a configuration with one shared server and one agent's
// own: an http server whose header carries a credential, and a stdio server
// whose argument carries one.
func mcpConfigForTest() appcfg.Root {
	return appcfg.Root{Agents: appcfg.AgentsSection{
		Defaults: appcfg.AgentDefaults{MCPServers: []appcfg.MCPServerConfig{{
			Name:      "web-search-prime",
			Transport: "streamable_http",
			URL:       "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
			Headers:   map[string]string{"Authorization": "Bearer sk-live-0123456789", "X-Title": "forebrain"},
		}}},
		Definitions: map[string]appcfg.AgentDefinition{
			"reviewer": {MCPServers: []appcfg.MCPServerConfig{{
				Name:    "notes",
				Command: "npx",
				Args:    []string{"-y", "notes-mcp", "--api-key", "sk-live-0123456789"},
				Env:     map[string]string{"NOTES_TOKEN": "tok-live-0123456789", "NODE_ENV": "production"},
			}}},
			"main": {},
		},
	}}
}

// The list answers names, transport, target and the names of headers and
// variables — never a value, and never a credential an argument carries. The
// shared list comes first, then each agent's own list by id.
func TestListMCPServersNamesHeadersAndNeverTheirValues(t *testing.T) {
	entries := ListMCPServers(mcpConfigForTest())
	require.Len(t, entries, 2)
	require.Equal(t, run.MCPServerEntry{
		Name: "web-search-prime", Layer: run.ManageLayerShared, Transport: "streamable_http",
		Target:  "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
		Enabled: true,
		Headers: []string{"Authorization", "X-Title"},
	}, entries[0])
	require.Equal(t, run.MCPServerEntry{
		Name: "notes", Layer: run.ManageLayerAgent, Agent: "reviewer", Transport: "stdio",
		Target:  "npx -y notes-mcp --api-key …",
		Enabled: true,
		Env:     []string{"NODE_ENV", "NOTES_TOKEN"},
	}, entries[1])
	raw, err := json.Marshal(entries)
	require.NoError(t, err)
	for _, secret := range []string{"sk-live", "tok-live", "Bearer", "forebrain\"", "production"} {
		require.NotContains(t, string(raw), secret)
	}

	// A URL's query may carry the key: its presence is marked, its content is not.
	cfg := mcpConfigForTest()
	cfg.Agents.Defaults.MCPServers[0].URL = "https://example.invalid/mcp?Authorization=sk-live-0123456789"
	require.Equal(t, "https://example.invalid/mcp?…", ListMCPServers(cfg)[0].Target)
}

// An add's plan lists every fact of the new entry in a stable order: a
// credential header or variable as "set", any other value as itself.
func TestPlanMCPServersReportsWhatAnAddWouldStore(t *testing.T) {
	changes, entry, err := PlanMCPServers(appcfg.Root{}, run.ManageOperation{
		Op: run.ManageOpAdd, Name: "web-search-prime", Layer: run.ManageLayerShared,
		Spec: run.MCPServerSpec{
			Transport: "streamable_http",
			URL:       mcpStringForTest(" https://open.bigmodel.cn/api/mcp/web_search_prime/mcp "),
			Headers: map[string]string{
				"Authorization": "Bearer sk-live-0123456789", "X-Title": "forebrain",
			},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp", entry.URL)
	require.Equal(t, []run.SettingsChange{
		{Path: "mcp:web-search-prime header Authorization", Before: nil, After: "set"},
		{Path: "mcp:web-search-prime header X-Title", Before: nil, After: "forebrain"},
		{Path: "mcp:web-search-prime target", Before: nil, After: "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp"},
		{Path: "mcp:web-search-prime transport", Before: nil, After: "streamable_http"},
	}, changes)
	raw, err := json.Marshal(changes)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sk-live")

	// A stdio server is added from a command and its arguments.
	changes, entry, err = PlanMCPServers(appcfg.Root{}, run.ManageOperation{
		Op: run.ManageOpAdd, Name: "notes",
		Spec: run.MCPServerSpec{
			Transport: "stdio", Command: mcpStringForTest("npx"), Args: []string{"-y", "notes-mcp"},
			Env: map[string]string{"NOTES_TOKEN": "tok-live-0123456789"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, "npx", entry.Command)
	require.Equal(t, []string{"-y", "notes-mcp"}, entry.Args)
	require.Equal(t, []run.SettingsChange{
		{Path: "mcp:notes env NOTES_TOKEN", Before: nil, After: "set"},
		{Path: "mcp:notes target", Before: nil, After: "npx -y notes-mcp"},
		{Path: "mcp:notes transport", Before: nil, After: "stdio"},
	}, changes)
}

// An update lists only what would move, from the value it has now to the value
// it would have; a field the update leaves out is not in the list.
func TestPlanMCPServersUpdateListsOnlyWhatMoves(t *testing.T) {
	cfg := mcpConfigForTest()
	changes, entry, err := PlanMCPServers(cfg, run.ManageOperation{
		Op: run.ManageOpUpdate, Name: "web-search-prime",
		Spec: run.MCPServerSpec{URL: mcpStringForTest("https://example.invalid/mcp")},
	})
	require.NoError(t, err)
	require.Equal(t, []run.SettingsChange{{
		Path:   "mcp:web-search-prime target",
		Before: "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
		After:  "https://example.invalid/mcp",
	}}, changes)
	// The header the update did not name survives untouched.
	require.Equal(t, "Bearer sk-live-0123456789", entry.Headers["Authorization"])

	// A credential that is replaced reads alike on both sides — set, or a
	// hidden argument — so the move is marked rather than left invisible, and
	// neither key reaches the card.
	changes, _, err = PlanMCPServers(cfg, run.ManageOperation{
		Op: run.ManageOpUpdate, Name: "web-search-prime",
		Spec: run.MCPServerSpec{Headers: map[string]string{"Authorization": "Bearer sk-new-0123456789"}},
	})
	require.NoError(t, err)
	require.Equal(t, []run.SettingsChange{{
		Path: "mcp:web-search-prime header Authorization", Before: "set", After: "changed",
	}}, changes)

	// A stdio update may send only the arguments: the command comes from the
	// entry as it stands.
	changes, entry, err = PlanMCPServers(cfg, run.ManageOperation{
		Op: run.ManageOpUpdate, Name: "notes", Layer: run.ManageLayerAgent, Agent: "reviewer",
		Spec: run.MCPServerSpec{Args: []string{"-y", "notes-mcp", "--api-key", "sk-new-0123456789"}},
	})
	require.NoError(t, err)
	require.Equal(t, "npx", entry.Command)
	require.Equal(t, []run.SettingsChange{{
		Path:   "mcp:notes target",
		Before: "npx -y notes-mcp --api-key …",
		After:  "changed",
	}}, changes)
	raw, err := json.Marshal(changes)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sk-")

	// A header sent with an empty value is dropped, and the card says so.
	changes, _, err = PlanMCPServers(cfg, run.ManageOperation{
		Op: run.ManageOpUpdate, Name: "web-search-prime",
		Spec: run.MCPServerSpec{Headers: map[string]string{"X-Title": ""}},
	})
	require.NoError(t, err)
	require.Equal(t, []run.SettingsChange{{Path: "mcp:web-search-prime header X-Title", Before: "forebrain"}}, changes)
}

// A removal is one line: the entry as it stands, to nothing.
func TestPlanMCPServersRemoveIsOneLine(t *testing.T) {
	changes, entry, err := PlanMCPServers(mcpConfigForTest(), run.ManageOperation{
		Op: run.ManageOpRemove, Name: "web-search-prime",
	})
	require.NoError(t, err)
	require.Equal(t, "web-search-prime", entry.Name)
	require.Equal(t, []run.SettingsChange{{
		Path: "mcp:web-search-prime", Before: "streamable_http https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
	}}, changes)
}

// Everything an operation may get wrong is refused with the status a client
// reads, and the name it named.
func TestPlanMCPServersRefuses(t *testing.T) {
	cfg := mcpConfigForTest()
	for name, tc := range map[string]struct {
		op     run.ManageOperation
		status int
		words  string
	}{
		"a name that is taken": {
			op: run.ManageOperation{Op: run.ManageOpAdd, Name: "web-search-prime", Spec: run.MCPServerSpec{
				Transport: "streamable_http", URL: mcpStringForTest("https://example.invalid/mcp"),
			}},
			status: 409, words: "already configured",
		},
		"an add with no transport": {
			op:     run.ManageOperation{Op: run.ManageOpAdd, Name: "new-one", Spec: run.MCPServerSpec{URL: mcpStringForTest("https://example.invalid/mcp")}},
			status: 400, words: "needs its transport",
		},
		"an add that names nothing": {
			op:     run.ManageOperation{Op: run.ManageOpAdd, Name: "new-one", Spec: run.MCPServerSpec{Transport: "streamable_http"}},
			status: 400, words: "a URL",
		},
		"an update that names no field": {
			op:     run.ManageOperation{Op: run.ManageOpUpdate, Name: "web-search-prime"},
			status: 400, words: "at least one field",
		},
		"no such server": {
			op:     run.ManageOperation{Op: run.ManageOpUpdate, Name: "never-configured", Spec: run.MCPServerSpec{URL: mcpStringForTest("https://example.invalid")}},
			status: 404, words: "no MCP server named",
		},
		"an unknown agent layer": {
			op: run.ManageOperation{Op: run.ManageOpAdd, Name: "new-one", Layer: run.ManageLayerAgent, Agent: "nobody",
				Spec: run.MCPServerSpec{Transport: "stdio", Command: mcpStringForTest("npx")}},
			status: 404, words: "no primary agent named",
		},
		"a transport the write takes no other way": {
			op: run.ManageOperation{Op: run.ManageOpAdd, Name: "new-one", Spec: run.MCPServerSpec{
				Transport: "sse", URL: mcpStringForTest("https://example.invalid/sse"),
			}},
			status: 400, words: "transport must be stdio or streamable_http",
		},
		"an http server with no URL": {
			op: run.ManageOperation{Op: run.ManageOpAdd, Name: "new-one", Spec: run.MCPServerSpec{
				Transport: "streamable_http", Command: mcpStringForTest("npx"),
			}},
			status: 400, words: "must be an http(s) URL",
		},
		"an empty name": {
			op:     run.ManageOperation{Op: run.ManageOpRemove, Name: "  "},
			status: 400, words: "needs a name",
		},
		"an unknown operation": {
			op:     run.ManageOperation{Op: "mcp_enable", Name: "web-search-prime"},
			status: 400, words: "unknown operation",
		},
	} {
		_, _, err := PlanMCPServers(cfg, tc.op)
		var refused *MCPWriteError
		require.ErrorAs(t, err, &refused, name)
		require.Equal(t, tc.status, refused.Status, name)
		require.Contains(t, refused.Msg, tc.words, name)
	}
}

// The port the tools use is the store: an add lands in the agents section,
// reads back name-only, and lands in the agent's own list when the operation
// says so. A refused operation writes nothing.
func TestManageAdminWritesMCPServersThroughTheStore(t *testing.T) {
	ctx := context.Background()
	admin := manageAdmin{env: settingsAdminForTest(t).env}

	entries, err := admin.MCPList(ctx)
	require.NoError(t, err)
	require.Empty(t, entries)

	// The agent an agent-layer write names must already exist.
	require.NoError(t, admin.env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{"reviewer": {}}
		return nil
	}))

	op := run.ManageOperation{
		Op: run.ManageOpAdd, Name: "web-search-prime", Layer: run.ManageLayerShared,
		Spec: run.MCPServerSpec{
			Transport: "streamable_http",
			URL:       mcpStringForTest("https://open.bigmodel.cn/api/mcp/web_search_prime/mcp"),
			Headers:   map[string]string{"Authorization": "Bearer sk-live-0123456789"},
		},
	}
	changes, err := admin.MCPPlan(ctx, op)
	require.NoError(t, err)
	require.Len(t, changes, 3)
	entries, err = admin.MCPList(ctx)
	require.NoError(t, err)
	require.Empty(t, entries, "planning wrote nothing")

	written, err := admin.MCPApply(ctx, op)
	require.NoError(t, err)
	require.Equal(t, "web-search-prime", written.Name)
	require.Equal(t, run.ManageLayerShared, written.Layer)
	require.Equal(t, []string{"Authorization"}, written.Headers)
	entries, err = admin.MCPList(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp", entries[0].Target)
	raw, err := json.Marshal(written)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sk-live")

	agentOp := run.ManageOperation{
		Op: run.ManageOpAdd, Name: "notes", Layer: run.ManageLayerAgent, Agent: "reviewer",
		Spec: run.MCPServerSpec{Transport: "stdio", Command: mcpStringForTest("npx"), Args: []string{"-y", "notes-mcp"}},
	}
	written, err = admin.MCPApply(ctx, agentOp)
	require.NoError(t, err)
	require.Equal(t, "reviewer", written.Agent)
	cfg, err := admin.env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Len(t, cfg.Agents.Defaults.MCPServers, 1)
	require.Equal(t, "notes", cfg.Agents.Definitions["reviewer"].MCPServers[0].Name)

	// The name is taken now: the same add is refused with the status a client
	// reads, and the refusal stores nothing.
	_, err = admin.MCPApply(ctx, op)
	var refused *MCPWriteError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, 409, refused.Status)
	cfg, err = admin.env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Len(t, cfg.Agents.Defaults.MCPServers, 1, "a refused write stores nothing")

	removed, err := admin.MCPApply(ctx, run.ManageOperation{Op: run.ManageOpRemove, Name: "web-search-prime"})
	require.NoError(t, err)
	require.Equal(t, "web-search-prime", removed.Name)
	entries, err = admin.MCPList(ctx)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	cfg, err = admin.env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Empty(t, cfg.Agents.Defaults.MCPServers)
}

// A test names a configured server and nothing else: one that is not there is
// refused by name.
func TestManageAdminRefusesATestOfAnUnknownServer(t *testing.T) {
	admin := manageAdmin{env: settingsAdminForTest(t).env}
	_, err := admin.MCPTest(context.Background(), run.ManageOperation{Op: run.ManageOpTest, Name: "never-configured"}, t.TempDir())
	var refused *MCPWriteError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, 404, refused.Status)
	require.True(t, strings.HasPrefix(refused.Msg, "no MCP server named"), refused.Msg)
}
```
<!-- END FILE: pkg/process/mcp_servers_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestListMCPServers|TestPlanMCPServers|TestManageAdmin' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 7 条 `--- PASS`，最后一行 `ok`。

### Step 6: 把工具接进会话，并立好边界

`pkg/run/runner.go`——`Deps` 加端口字段，`Load` 里注册工具：

`pkg/run/runner.go`：

**Find**（恰好出现一次）：

```go
	Settings SettingsAdmin
```

**Replace with**：

```go
	Settings SettingsAdmin
	// Manage is the same kind of port onto what the configuration holds as
	// entries rather than settings — MCP servers (plan 499): what is
	// configured, what a change would store, and the validated write.
	Manage ManageAdmin
```



**Find**（恰好出现一次）：

```go
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterSettingsTools(a, r.tools, r.Deps.Settings, r.fullAccessEnabled)
	}
```

**Replace with**：

```go
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterSettingsTools(a, r.tools, r.Deps.Settings, r.fullAccessEnabled)
	}
	// The MCP servers ride the same kind of port and the same gate (plan 499).
	// A stdio server would run from the conversation's own directory.
	if r.ProjectType() != state.ProjectTypeBatch {
		_ = RegisterManageTools(a, r.tools, r.Deps.Manage, manageWorkDir(r.Deps), r.fullAccessEnabled)
	}
```



`pkg/run/permissions.go`——写工具自己负责提问：

`pkg/run/permissions.go`：

**Find**（恰好出现一次）：

```go
	case "forebrain_settings_write":
		// A settings change asks with what the engine computed it would store
		// (settings_tools.go): the change itself, and when it takes effect. A
		// prompt raised here would carry the call's raw arguments instead.
		return true
```

**Replace with**：

```go
	case "forebrain_settings_write":
		// A settings change asks with what the engine computed it would store
		// (settings_tools.go): the change itself, and when it takes effect. A
		// prompt raised here would carry the call's raw arguments instead.
		return true
	case "forebrain_manage_write":
		// An MCP server change asks the same way (manage_tools.go), and its
		// arguments carry credentials in plain sight: the card must be the
		// engine's account of them, never the call's own.
		return true
```



`pkg/run/settings_tools.go`——同意流程目前把工具名写死成设置工具，把它泛化成一个参数（七处）：

`pkg/run/settings_tools.go`：

**Find**（恰好出现一次）：

```go
func askForSettingsChange(ctx context.Context, st *tool.State, fullAccess func(string) bool, payload map[string]any) error {
```

**Replace with**：

```go
func askForSettingsChange(ctx context.Context, st *tool.State, fullAccess func(string) bool, toolName string, payload map[string]any) error {
```



**Find**（恰好出现一次）：

```go
	id, pending, err := hook(ctx, settingsWriteToolName, payload)
```

**Replace with**：

```go
	id, pending, err := hook(ctx, toolName, payload)
```



**Find**（恰好出现一次）：

```go
		tool.CaptureToolRequiresAction(ctx, id, settingsWriteToolName, payload)
```

**Replace with**：

```go
		tool.CaptureToolRequiresAction(ctx, id, toolName, payload)
```



**Find**（恰好出现一次）：

```go
			ActionKind:   settingsWriteToolName,
			ToolName:     settingsWriteToolName,
```

**Replace with**：

```go
			ActionKind:   toolName,
			ToolName:     toolName,
```



**Find**（恰好出现一次）：

```go
			return fmt.Errorf("changing Forebrain Harness's settings needs the user's approval, and this session has no one to ask")
```

**Replace with**：

```go
			return fmt.Errorf("changing Forebrain Harness's configuration needs the user's approval, and this session has no one to ask")
```



**Find**（恰好出现一次）：

```go
		return fmt.Errorf("changing Forebrain Harness's settings needs the user's approval and none was asked; nothing was written")
```

**Replace with**：

```go
		return fmt.Errorf("changing Forebrain Harness's configuration needs the user's approval and none was asked; nothing was written")
```



**Find**（恰好出现一次）：

```go
		if err := askForSettingsChange(ctx, st, fullAccess, payload); err != nil {
```

**Replace with**：

```go
		if err := askForSettingsChange(ctx, st, fullAccess, settingsWriteToolName, payload); err != nil {
```



`pkg/tool/artifacts.go`——写工具只有主代理能用：

`pkg/tool/artifacts.go`：

**Find**（恰好出现一次）：

```go
	case presentFilesToolName, "skill_publish", "forebrain_settings_write":
```

**Replace with**：

```go
	case presentFilesToolName, "skill_publish", "forebrain_settings_write", "forebrain_manage_write":
```



`pkg/safety/engine.go`——读工具在任何预设下都不提问：

`pkg/safety/engine.go`：

**Find**（恰好出现一次）：

```go
	"forebrain_settings": {},
```

**Replace with**：

```go
	"forebrain_settings": {},
	"forebrain_manage":   {},
```



`pkg/process/open.go` 与 `pkg/process/runner_pool.go`——两处都要注入，否则项目会话里读不到服务器：

`pkg/process/open.go`：

**Find**（恰好出现一次）：

```go
	env.deps().Settings = settingsAdmin{env}
```

**Replace with**：

```go
	env.deps().Settings = settingsAdmin{env}
	// The management tools' port (plan 499), over the same environment.
	env.deps().Manage = manageAdmin{env}
```



`pkg/process/runner_pool.go`：

**Find**（恰好出现一次）：

```go
	deps.Settings = baseDeps.Settings
```

**Replace with**：

```go
	deps.Settings = baseDeps.Settings
	deps.Manage = baseDeps.Manage
```



**Verify**：

```bash
gofmt -l pkg/run pkg/tool pkg/safety pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestSettings' 2>&1 | tail -n 3
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
```

- `gofmt -l` 无输出。
- 第二条 `ok`：497 的设置工具测试在 `askForSettingsChange` 多了一个参数之后必须原样通过。
- 第三条 `ok`。红了说明撞上了架构守卫：原样上报是哪一条，不要为了让它过而去改守卫测试。

### Step 7: 建 `pkg/run/manage_tools_test.go`

新建，写入：

<!-- BEGIN FILE: pkg/run/manage_tools_test.go -->
```go
package run

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

func manageStringForTest(v string) *string { return &v }

// manageAdminFake is the port with none of the engine behind it: a list of
// configured servers, a Plan that reads an operation the way the engine would,
// and a count of what was stored and what was tried. The write path's own
// checks are pkg/process's to test (mcp_servers_test.go).
type manageAdminFake struct {
	entries []MCPServerEntry
	// taken is a name the fake refuses to add, as the engine would one that is
	// already configured.
	taken  string
	testOK bool
	// testRefuses makes a connection attempt fail before it starts, as an
	// entry the runtime cannot dial would.
	testRefuses bool
	applied     []ManageOperation
	tried       []ManageOperation
}

func (f *manageAdminFake) MCPList(context.Context) ([]MCPServerEntry, error) {
	return f.entries, nil
}

func (f *manageAdminFake) MCPPlan(_ context.Context, op ManageOperation) ([]SettingsChange, error) {
	if op.Op == ManageOpAdd && op.Name == f.taken {
		return nil, errors.New("an MCP server named \"" + f.taken + "\" is already configured in the shared list")
	}
	prefix := "mcp:" + op.Name
	switch op.Op {
	case ManageOpAdd:
		changes := []SettingsChange{{Path: prefix + " transport", After: op.Spec.Transport}}
		if op.Spec.URL != nil {
			changes = append(changes, SettingsChange{Path: prefix + " target", After: strings.TrimSpace(*op.Spec.URL)})
		}
		for _, name := range []string{"Authorization", "X-Title"} {
			if _, named := op.Spec.Headers[name]; named {
				after := "set"
				if name == "X-Title" {
					after = op.Spec.Headers[name]
				}
				changes = append(changes, SettingsChange{Path: prefix + " header " + name, After: after})
			}
		}
		return changes, nil
	case ManageOpUpdate:
		return []SettingsChange{{Path: prefix + " target", Before: "https://old.invalid/mcp", After: *op.Spec.URL}}, nil
	default:
		return []SettingsChange{{Path: prefix, Before: "streamable_http https://old.invalid/mcp"}}, nil
	}
}

func (f *manageAdminFake) MCPApply(_ context.Context, op ManageOperation) (MCPServerEntry, error) {
	f.applied = append(f.applied, op)
	target := ""
	if op.Spec.URL != nil {
		target = *op.Spec.URL
	}
	return MCPServerEntry{Name: op.Name, Layer: op.Layer, Transport: op.Spec.Transport, Target: target, Enabled: true}, nil
}

func (f *manageAdminFake) MCPTest(_ context.Context, op ManageOperation, _ string) (MCPTestReport, error) {
	f.tried = append(f.tried, op)
	if f.testRefuses {
		return MCPTestReport{}, errors.New("sse transport requires a url")
	}
	if !f.testOK {
		return MCPTestReport{OK: false, Error: "401 invalid token", ElapsedMS: 12}, nil
	}
	return MCPTestReport{OK: true, Tools: []string{"webSearchPrime"}, ElapsedMS: 12}, nil
}

// registerManageToolsForTest registers both tools over the fake port, with
// the hook and the full-access predicate a test chooses.
func registerManageToolsForTest(t *testing.T, admin ManageAdmin, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool, *tool.State) {
	t.Helper()
	st := tool.NewState()
	if hook != nil {
		st.SetActionHook(hook)
	}
	collector := &toolCollector{}
	if err := RegisterManageTools(collector, st, admin, "/project/dir", fullAccess); err != nil {
		t.Fatalf("RegisterManageTools: %v", err)
	}
	read, write := collector.byName(manageToolName), collector.byName(manageWriteToolName)
	if read == nil || write == nil {
		t.Fatalf("the management tools were not registered: %v", toolNamesForPublishTest(collector.tools))
	}
	return read, write, st
}

// The read is the model's map of the MCP servers: what is configured, with no
// value in it, and what a change may name.
func TestManageToolListsAndDescribes(t *testing.T) {
	admin := &manageAdminFake{entries: []MCPServerEntry{{
		Name: "web-search-prime", Layer: ManageLayerShared, Transport: "streamable_http",
		Target: "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp", Enabled: true,
		Headers: []string{"Authorization"},
	}}}
	read, _, _ := registerManageToolsForTest(t, admin, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	var listed struct {
		Servers []MCPServerEntry `json:"mcp_servers"`
	}
	if err := json.Unmarshal([]byte(exec.Result.(string)), &listed); err != nil {
		t.Fatalf("list result is not JSON: %s", exec.Result)
	}
	if len(listed.Servers) != 1 || listed.Servers[0].Name != "web-search-prime" ||
		listed.Servers[0].Target != "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp" {
		t.Fatalf("list = %+v, want the configured server with its target", listed.Servers)
	}

	exec, err = read.Execute(context.Background(), `{"action":"describe"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	for _, wanted := range []string{ManageOpAdd, ManageOpUpdate, ManageOpRemove, ManageOpTest, "streamable_http", "stdio", ManageLayerShared, ManageLayerAgent} {
		if !strings.Contains(exec.Result.(string), wanted) {
			t.Fatalf("describe does not name %s:\n%s", wanted, exec.Result)
		}
	}
	if _, err := read.Execute(context.Background(), `{"action":"get"}`); err == nil {
		t.Fatal("an unknown action must be refused")
	}
}

// The registration is the two tools and their metadata: the read is read-only
// and safe to run beside others, the change is neither.
func TestManageToolsRegisterWithTheirMeta(t *testing.T) {
	_, _, st := registerManageToolsForTest(t, &manageAdminFake{}, nil, nil)

	readMeta, ok := st.ToolMetaByName(manageToolName)
	if !ok || !readMeta.ReadOnly || !readMeta.ConcurrencySafe || readMeta.Category != "session" {
		t.Fatalf("read meta = %+v, want a read-only session tool", readMeta)
	}
	writeMeta, ok := st.ToolMetaByName(manageWriteToolName)
	if !ok || writeMeta.ReadOnly || writeMeta.ConcurrencySafe {
		t.Fatalf("write meta = %+v, want a tool that changes state", writeMeta)
	}
	schema := string(writeMeta.InputSchema)
	for _, field := range []string{`"op"`, `"name"`, `"url"`, `"command"`, `"args"`, `"headers"`, `"env"`} {
		if !strings.Contains(schema, field) {
			t.Fatalf("the change's schema does not offer %s:\n%s", field, schema)
		}
	}
	if strings.Contains(schema, `"additionalProperties":true`) || !strings.Contains(schema, `"additionalProperties":{"type":"string"}`) {
		t.Fatalf("the change's schema is not the closed one the tool needs:\n%s", schema)
	}
}

// The approval is the tool's substance: it lists what would change, computed
// from the stored configuration, and says when the change takes effect.
// Approving it stores exactly that, tries the server once, and the result says
// what the server answered.
func TestManageWriteAsksThenAddsAndTries(t *testing.T) {
	admin := &manageAdminFake{testOK: true}
	hook := &approvalRaisingHook{}
	_, write, _ := registerManageToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"op":"mcp_add","name":"web-search-prime","transport":"streamable_http",` +
		`"url":"https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",` +
		`"headers":{"Authorization":"Bearer sk-live-0123456789","X-Title":"forebrain"}}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if rae.ActionKind != manageWriteToolName || rae.ToolName != manageWriteToolName || rae.ActionID != hook.action {
		t.Fatalf("gate = %+v, want one forebrain_manage_write gate carrying %q", rae, hook.action)
	}
	if hook.kind != manageWriteToolName {
		t.Fatalf("hook kind = %q, want %s", hook.kind, manageWriteToolName)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	want := []SettingsChange{
		{Path: "mcp:web-search-prime transport", After: "streamable_http"},
		{Path: "mcp:web-search-prime target", After: "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp"},
		{Path: "mcp:web-search-prime header Authorization", After: "set"},
		{Path: "mcp:web-search-prime header X-Title", After: "forebrain"},
	}
	if len(changes) != len(want) {
		t.Fatalf("the approval lists %+v, want %d changes", changes, len(want))
	}
	for i := range want {
		if changes[i].Path != want[i].Path || changes[i].After != want[i].After {
			t.Fatalf("change %d = %+v, want %+v", i, changes[i], want[i])
		}
	}
	if got := stringFromTestAny(hook.last["justification"]); got != manageEffect {
		t.Fatalf("the question does not say when the change takes effect: %v", got)
	}
	if len(admin.applied) != 0 || len(admin.tried) != 0 {
		t.Fatalf("asking stored or tried something: %+v %+v", admin.applied, admin.tried)
	}

	// The approved replay is the same call, answered.
	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	out := exec.Result.(string)
	for _, wanted := range []string{
		`Added MCP server "web-search-prime" (the shared list): streamable_http https://open.bigmodel.cn/api/mcp/web_search_prime/mcp`,
		"connection test ok: it answered and offers 1 tool(s): webSearchPrime",
		manageEffect,
	} {
		if !strings.Contains(out, wanted) {
			t.Fatalf("result does not carry %q:\n%s", wanted, out)
		}
	}
	if strings.Contains(out, "sk-live") {
		t.Fatalf("the result carries a credential:\n%s", out)
	}
	if hook.called() != 1 || len(admin.applied) != 1 || len(admin.tried) != 1 {
		t.Fatalf("asked %d times, stored %+v, tried %+v; want one question, one store, one try",
			hook.called(), admin.applied, admin.tried)
	}
	if admin.tried[0].Name != "web-search-prime" {
		t.Fatalf("the server tried is %q, want the one that was added", admin.tried[0].Name)
	}
}

// A credential reaches the approval as set and nothing else, and a failed
// connection is reported as what it is: saved, and not working.
func TestManageWriteReportsAServerThatDidNotAnswer(t *testing.T) {
	admin := &manageAdminFake{}
	_, write, _ := registerManageToolsForTest(t, admin, func(context.Context, string, any) (string, bool, error) {
		return "action-manage", true, nil
	}, nil)
	arguments := `{"op":"mcp_add","name":"web-search-prime","transport":"streamable_http",` +
		`"url":"https://open.bigmodel.cn/api/mcp/web_search_prime/mcp","headers":{"Authorization":"Bearer sk-live-0123456789"}}`

	var rae *tool.RequiresActionError
	if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	payload, _ := json.Marshal(rae.ToolInput)
	if strings.Contains(string(payload), "sk-live") {
		t.Fatalf("the approval carries a credential:\n%s", payload)
	}
	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	out := exec.Result.(string)
	if !strings.Contains(out, "connection test failed: 401 invalid token") || !strings.Contains(out, manageEffect) {
		t.Fatalf("result does not report the failed connection:\n%s", out)
	}
}

// An operation the engine refuses is the call's error, and nobody is asked
// about a change that cannot be stored.
func TestManageWriteRefusesARefusedOperationBeforeAsking(t *testing.T) {
	admin := &manageAdminFake{taken: "web-search-prime"}
	hook := &approvalRaisingHook{}
	_, write, _ := registerManageToolsForTest(t, admin, hook.hook, nil)

	_, err := write.Execute(context.Background(), `{"op":"mcp_add","name":"web-search-prime","transport":"stdio","command":"npx"}`)
	if err == nil || !strings.Contains(err.Error(), "already configured") {
		t.Fatalf("a refused operation must come back as the error, got %v", err)
	}
	if hook.called() != 0 || len(admin.applied) != 0 {
		t.Fatalf("the hook was asked %d times, stored %+v; a refused change is never asked about", hook.called(), admin.applied)
	}
}

// A change nobody approved is not made: no hook at all, a hook that came back
// without a pending action, and a rule that denied the call each end the call
// with nothing written and nothing tried.
func TestManageWriteWritesNothingWithoutAnApproval(t *testing.T) {
	arguments := `{"op":"mcp_remove","name":"web-search-prime"}`

	noHook := &manageAdminFake{}
	_, write, _ := registerManageToolsForTest(t, noHook, nil, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "approval") {
		t.Fatalf("a session with no one to ask must refuse, got %v", err)
	}

	answered := &settingsAnsweredHook{}
	withoutAnswer := &manageAdminFake{}
	_, write, _ = registerManageToolsForTest(t, withoutAnswer, answered.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "none was asked") {
		t.Fatalf("a question that was not answered must refuse, got %v", err)
	}

	denied := &manageAdminFake{}
	_, write, _ = registerManageToolsForTest(t, denied, settingsDenyingHook{}.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "denied by rule") {
		t.Fatalf("a denied call must come back as denied, got %v", err)
	}
	for name, admin := range map[string]*manageAdminFake{"no hook": noHook, "not answered": withoutAnswer, "denied": denied} {
		if len(admin.applied) != 0 || len(admin.tried) != 0 {
			t.Fatalf("%s: stored %+v, tried %+v; want neither", name, admin.applied, admin.tried)
		}
	}
	if answered.asked != 1 {
		t.Fatalf("asked %d times, want one question", answered.asked)
	}
}

// Full access never asks anything: that posture is itself the answer, so the
// change is stored without a question — and a rule that denies it still holds.
func TestManageWriteProceedsUnderFullAccess(t *testing.T) {
	fullAccess := func(string) bool { return true }
	arguments := `{"op":"mcp_remove","name":"web-search-prime"}`

	admin := &manageAdminFake{}
	asked := 0
	proceed := func(context.Context, string, any) (string, bool, error) {
		asked++
		return "", false, nil // what actionHook answers under full access
	}
	_, write, _ := registerManageToolsForTest(t, admin, proceed, fullAccess)
	exec, err := write.Execute(context.Background(), arguments)
	if err != nil {
		t.Fatalf("full access: %v", err)
	}
	if asked != 1 || len(admin.applied) != 1 || !strings.Contains(exec.Result.(string), "Removed MCP server") {
		t.Fatalf("full access: asked %d times, stored %+v, result %q", asked, admin.applied, exec.Result)
	}

	denied := &manageAdminFake{}
	_, write, _ = registerManageToolsForTest(t, denied, settingsDenyingHook{}.hook, fullAccess)
	if _, err := write.Execute(context.Background(), arguments); err == nil {
		t.Fatal("full access must still honour a rule that denies the call")
	}
	if len(denied.applied) != 0 {
		t.Fatalf("a denied call stored something: %+v", denied.applied)
	}
}

// A connection test is asked about like a change — it sends the stored
// credentials to the server — and writes nothing.
func TestManageTryAsksThenConnects(t *testing.T) {
	admin := &manageAdminFake{testOK: true, entries: []MCPServerEntry{{
		Name: "web-search-prime", Layer: ManageLayerShared, Transport: "streamable_http",
		Target: "https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
	}}}
	hook := &approvalRaisingHook{}
	_, write, _ := registerManageToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"op":"mcp_test","name":"web-search-prime"}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	if len(changes) != 1 || changes[0].Path != "mcp:web-search-prime" ||
		changes[0].After != "connect to streamable_http https://open.bigmodel.cn/api/mcp/web_search_prime/mcp and list its tools" {
		t.Fatalf("the approval lists %+v, want the one server it would connect to", changes)
	}
	if got := stringFromTestAny(hook.last["justification"]); got != manageTestEffect {
		t.Fatalf("the question does not say what a try does: %v", got)
	}
	if len(admin.tried) != 0 {
		t.Fatalf("asking tried something: %+v", admin.tried)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	out := exec.Result.(string)
	if !strings.Contains(out, "connection test ok") || !strings.Contains(out, "Nothing was written.") {
		t.Fatalf("result does not report the try:\n%s", out)
	}
	if len(admin.applied) != 0 || len(admin.tried) != 1 {
		t.Fatalf("stored %+v, tried %+v; want one try and no store", admin.applied, admin.tried)
	}

	// An entry the runtime cannot turn into a connection attempt is refused.
	admin = &manageAdminFake{entries: admin.entries, testRefuses: true}
	_, write, _ = registerManageToolsForTest(t, admin, func(context.Context, string, any) (string, bool, error) {
		return "action-manage", true, nil
	}, nil)
	if _, err := write.Execute(tool.WithApprovedActionID(context.Background(), "action-manage"), arguments); err == nil {
		t.Fatal("an entry that cannot be tried must come back as the error")
	}
}

// Arguments that name no change are the call's error, and a test of a server
// that is not configured is refused before anyone is asked.
func TestManageWriteRefusesArgumentsThatNameNoChange(t *testing.T) {
	admin := &manageAdminFake{}
	hook := &approvalRaisingHook{}
	_, write, _ := registerManageToolsForTest(t, admin, hook.hook, nil)
	for name, arguments := range map[string]string{
		"an unknown operation":    `{"op":"mcp_enable","name":"web-search-prime"}`,
		"no name":                 `{"op":"mcp_remove"}`,
		"an add that is empty":    `{"op":"mcp_add","name":"new-one"}`,
		"an update with nothing":  `{"op":"mcp_update","name":"web-search-prime"}`,
		"a removal with fields":   `{"op":"mcp_remove","name":"web-search-prime","url":"https://example.invalid"}`,
		"a layer that is not one": `{"op":"mcp_add","name":"new-one","layer":"project","transport":"stdio","command":"npx"}`,
		"a test of nothing":       `{"op":"mcp_test","name":"never-configured"}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if hook.called() != 0 || len(admin.applied) != 0 {
		t.Fatalf("asked %d times, stored %+v; an argument error is settled before either", hook.called(), admin.applied)
	}
}

// The engine's arguments reach it as the operation it checks: the layer
// defaults to the shared list, and names are trimmed.
func TestManageWriteArgumentsBecomeTheEnginesOperation(t *testing.T) {
	op, err := manageOperationOf(ManageWriteInput{Op: " MCP_ADD ", Name: " web-search-prime ", Transport: "Streamable_HTTP",
		URL: manageStringForTest(" https://example.invalid/mcp ")})
	if err != nil {
		t.Fatalf("manageOperationOf: %v", err)
	}
	if op.Op != ManageOpAdd || op.Name != "web-search-prime" || op.Layer != ManageLayerShared || op.Spec.Transport != "streamable_http" {
		t.Fatalf("operation = %+v", op)
	}
	if *op.Spec.URL != "https://example.invalid/mcp" {
		t.Fatalf("url = %q, want it trimmed", *op.Spec.URL)
	}
}

// A stdio server would run from the conversation's own directory.
func TestManageWorkDirIsTheConversationsDirectory(t *testing.T) {
	if got := manageWorkDir(&Deps{WorkspaceRoot: "/workspace", ProjectRoot: "/project"}); got != "/project" {
		t.Fatalf("work dir = %q, want the project's", got)
	}
	if got := manageWorkDir(&Deps{WorkspaceRoot: " /workspace "}); got != "/workspace" {
		t.Fatalf("work dir = %q, want the workspace's", got)
	}
	if got := manageWorkDir(nil); got != "" {
		t.Fatalf("work dir = %q, want none", got)
	}
}

// An unattended batch conversation is never offered the tool that asks, or the
// read beside it.
func TestManageToolsAreNotRegisteredForABatchConversation(t *testing.T) {
	cfg := &appcfg.Root{
		LLMModels: modelRowsForTest(appcfg.AgentLLMProviderConfig{
			Provider: "openai", Model: "qwen-test", APIKey: "test-key", BaseURL: "http://127.0.0.1:9/v1",
		}),
		Agents: appcfg.AgentsSection{Definitions: map[string]appcfg.AgentDefinition{
			"main": {DefaultModel: "llm-1"},
		}},
	}
	loaded := func(projectType string) map[string]bool {
		deps := &Deps{Home: t.TempDir(), AgentName: "main", ProjectType: projectType, Manage: &manageAdminFake{}}
		r := &Runner{Deps: deps.WithConfig(cfg)}
		if err := r.Load(); err != nil {
			t.Fatalf("Load(%s): %v", projectType, err)
		}
		names := map[string]bool{}
		for _, entry := range r.LoadedTools() {
			if entry != nil {
				names[entry.Name()] = true
			}
		}
		return names
	}
	if coding := loaded(state.ProjectTypeCoding); !coding[manageToolName] || !coding[manageWriteToolName] {
		t.Fatalf("a coding conversation must offer both management tools; it has %v", coding)
	}
	if batch := loaded(state.ProjectTypeBatch); batch[manageToolName] || batch[manageWriteToolName] {
		t.Fatalf("a batch conversation must offer neither management tool; it has %v", batch)
	}
}

// A subagent never sees the change tool and is refused if it calls it anyway.
func TestManageWriteIsWithheldFromSubagents(t *testing.T) {
	_, write, st := registerManageToolsForTest(t, &manageAdminFake{}, nil, nil)

	plain, err := llm.NewTool("read_only_probe", "reads", func(context.Context, *struct{}) (string, error) { return "ok", nil })
	if err != nil {
		t.Fatal(err)
	}
	subCtx := tool.WithSubagentRun(context.Background(), true)
	kept := dropSubagentManagementTools(subCtx, []*llm.Tool{write, plain})
	if len(kept) != 1 || kept[0].Name() != "read_only_probe" {
		t.Fatalf("a subagent's tool set kept %v, want only the ordinary tool", toolNamesForPublishTest(kept))
	}
	if err := st.GuardTool(subCtx, manageWriteToolName); err == nil {
		t.Fatal("GuardTool must refuse a primary-only tool inside a subagent")
	}
}

// The permission middleware leaves the change to the tool's own approval: its
// arguments carry credentials, and the card is the engine's account of them.
func TestManageWriteOwnsItsApprovalProtocol(t *testing.T) {
	if !toolOwnsApprovalProtocol(manageWriteToolName) {
		t.Fatal("forebrain_manage_write must own its approval protocol")
	}
	if toolOwnsApprovalProtocol(manageToolName) {
		t.Fatal("the read asks nothing and must not own an approval protocol")
	}
}
```
<!-- END FILE: pkg/run/manage_tools_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManage' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 14 条 `--- PASS`，最后一行 `ok`。名单里必须包括 `TestManageToolsAreNotRegisteredForABatchConversation` 和 `TestManageWriteIsWithheldFromSubagents`——它们靠上一步的接线才跑得通。

### Step 8: 终端上的确认卡片

`pkg/tui/overlays.go`：

**Find**（恰好出现一次）：

```go
	"forebrain_settings":       fixed("Read Forebrain Harness's settings?"),
```

**Replace with**：

```go
	"forebrain_settings":       fixed("Read Forebrain Harness's settings?"),
	"forebrain_manage":         fixed("Read the MCP server configuration?"),
```



**Find**（恰好出现一次）：

```go
	"forebrain_settings_write": fixed("Change these Forebrain Harness settings?"),
```

**Replace with**：

```go
	"forebrain_settings_write": fixed("Change these Forebrain Harness settings?"),
	"forebrain_manage_write":   fixed("Change these MCP servers?"),
```



接下来三处把 497 那张卡片从“只认设置工具”扩成“认两种变更”，标题和生效时机跟着工具走：

**Find**（恰好出现一次）：

```go
// isSettingsChangeApproval reports the gate a settings change rides: the panel
// then lists what would change, never the tool or its arguments.
func isSettingsChangeApproval(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "forebrain_settings_write")
}
```

**Replace with**：

```go
// isSettingsChangeApproval reports the gate a configuration change rides — a
// settings change, or an MCP server change (plan 499): the panel then lists
// what would change, never the tool or its arguments.
func isSettingsChangeApproval(req turn.ToolApprovalRequest) bool {
	switch strings.ToLower(strings.TrimSpace(approvalToolName(req))) {
	case "forebrain_settings_write", "forebrain_manage_write":
		return true
	default:
		return false
	}
}
```



**Find**（恰好出现一次）：

```go
// approvalSettingsChangeLines is what a settings change would store, one line
```

**Replace with**：

```go
// settingsChangeHeader is the title of the panel a configuration change
// draws: the settings and the MCP servers each name what is changing.
func settingsChangeHeader(req turn.ToolApprovalRequest) string {
	if strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "forebrain_manage_write") {
		return "MCP server change"
	}
	return "Settings change"
}

// settingsChangeEffect is the one fact the reader has to know before answering
// a configuration change: when it takes effect. The engine writes it into the
// payload; an older engine that sent none is answered with the settings'
// sentence, which is what it changed.
func settingsChangeEffect(req turn.ToolApprovalRequest) string {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw != "" {
		var input struct {
			Justification string `json:"justification"`
		}
		if json.Unmarshal([]byte(raw), &input) == nil {
			if sentence := strings.TrimSpace(input.Justification); sentence != "" {
				return sentence
			}
		}
	}
	return "It takes effect on the next turn, not this one."
}

// approvalSettingsChangeLines is what a settings change would store, one line
```



**Find**（恰好出现一次）：

```go
	case isSettingsChangeApproval(o.req):
		writeLine("\x1b[1mSettings change\x1b[0m")
```

**Replace with**：

```go
	case isSettingsChangeApproval(o.req):
		writeLine("\x1b[1m%s\x1b[0m", settingsChangeHeader(o.req))
```



**Find**（恰好出现一次）：

```go
			writeLine("It takes effect on the next turn, not this one.")
```

**Replace with**：

```go
			writeLine("%s", settingsChangeEffect(o.req))
```



`pkg/tui/channels.go`：

**Find**（恰好出现一次）：

```go
			return "You approved the settings change", true
```

**Replace with**：

```go
			return "You approved the configuration change", true
```



**Find**（恰好出现一次）：

```go
			return "You did not approve the settings change", false
```

**Replace with**：

```go
			return "You did not approve the configuration change", false
```



**Find**（恰好出现一次）：

```go
			return "You canceled the settings change", false
```

**Replace with**：

```go
			return "You canceled the configuration change", false
```



`pkg/tui/overlays_test.go`：

**Find**（恰好出现一次）：

```go
// RegisterSkillPublishTool, RegisterSettingsTools, RegisterSubagentTool,
```

**Replace with**：

```go
// RegisterSkillPublishTool, RegisterSettingsTools, RegisterManageTools,
// RegisterSubagentTool,
```



**Find**（恰好出现一次）：

```go
	"forebrain_settings", "forebrain_settings_write",
```

**Replace with**：

```go
	"forebrain_settings", "forebrain_settings_write",
	"forebrain_manage", "forebrain_manage_write",
```



**Find**（恰好出现一次）：

```go
// Every tool the engine registers can park a call on an approval — by
```

**Replace with**：

```go
// An MCP server change rides the configuration-change card: the engine's list
// of changes, a credential header as set, the header naming what changes and
// the payload's own sentence about when it takes effect (plan 499).
func TestManageChangeApprovalSharesTheCard(t *testing.T) {
	req := turn.ToolApprovalRequest{
		ToolName: "forebrain_manage_write", PermissionToolName: "forebrain_manage_write",
		ToolInputJSON: `{"changes":[{"path":"mcp:web-search-prime transport","before":null,"after":"streamable_http"},` +
			`{"path":"mcp:web-search-prime target","before":null,"after":"https://open.bigmodel.cn/api/mcp/web_search_prime/mcp"},` +
			`{"path":"mcp:web-search-prime header Authorization","before":null,"after":"set"}],` +
			`"justification":"It takes effect in a new session, not this one."}`,
	}
	if !isSettingsChangeApproval(req) {
		t.Fatal("the MCP server gate is not recognised as a configuration change")
	}
	want := []string{
		"mcp:web-search-prime transport: (unset) → streamable_http",
		"mcp:web-search-prime target: (unset) → https://open.bigmodel.cn/api/mcp/web_search_prime/mcp",
		"mcp:web-search-prime header Authorization: (unset) → set",
	}
	if got := approvalSettingsChangeLines(req); !slices.Equal(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
	if got := approvalTitle(req); got != "Change these MCP servers?" {
		t.Fatalf("title = %q", got)
	}
	if got := settingsChangeHeader(req); got != "MCP server change" {
		t.Fatalf("header = %q", got)
	}
	if got := settingsChangeEffect(req); got != "It takes effect in a new session, not this one." {
		t.Fatalf("effect = %q", got)
	}
	settings := turn.ToolApprovalRequest{
		ToolName: "forebrain_settings_write", PermissionToolName: "forebrain_settings_write", ToolInputJSON: `{}`,
	}
	if got := settingsChangeEffect(settings); got != "It takes effect on the next turn, not this one." {
		t.Fatalf("an older engine's settings change must keep the settings sentence, got %q", got)
	}
}

// Every tool the engine registers can park a call on an approval — by
```



**Verify**：

```bash
gofmt -l pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestManageChangeApproval|TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- `gofmt -l` 无输出；第二条 2 条 `--- PASS`。
- `TestEveryBuiltInToolHasAnApprovalTitle` 此时会报 4 条错，全是 `approvalGates.ts words no approval` 和 `approvalText.ts words no approval`——那是接下来两步要补的表。这是预期的。

### Step 9: web 上的确认卡片

`frontend/src/lib/approvalGates.ts`：

**Find**（恰好出现一次）：

```ts
  'forebrain_settings_write': () => t('chat.approvalSettingsWriteQuestion'),
```

**Replace with**：

```ts
  'forebrain_settings_write': () => t('chat.approvalSettingsWriteQuestion'),
  // The management tools (plan 499) ride the same card: their payloads carry
  // the engine's list of changes, which the facts below draw.
  'forebrain_manage': () => t('chat.approvalManageQuestion'),
  'forebrain_manage_write': () => t('chat.approvalManageWriteQuestion'),
```



`frontend/src/lib/approvalGates.test.ts`：

**Find**（恰好出现一次）：

```ts
    'forebrain_settings', 'forebrain_settings_write',
```

**Replace with**：

```ts
    'forebrain_settings', 'forebrain_settings_write',
    'forebrain_manage', 'forebrain_manage_write',
```



**Find**（恰好出现一次）：

```ts
  it('shows the protected read\'s path and the engine\'s reason, for any reading tool', () => {
```

**Replace with**：

```ts
  it('words an MCP server change as its own question over the same list of changes', () => {
    expect(approvalFamily('forebrain_manage', {})).toBe('builtin_tool')
    expect(approvalFamily('forebrain_manage_write', {})).toBe('builtin_tool')
    expect(approvalQuestion('builtin_tool', 'forebrain_manage', {})).toBe('要读取 MCP 服务器的配置吗？')
    expect(approvalQuestion('builtin_tool', 'forebrain_manage_write', {})).toBe('要按这些改动修改 MCP 服务器吗？')
    // A credential header is one word — set — and the engine's effect
    // sentence is the new session's, not the next turn's.
    const facts = approvalFacts('builtin_tool', {
      changes: [
        { path: 'mcp:web-search-prime transport', before: null, after: 'streamable_http' },
        { path: 'mcp:web-search-prime header Authorization', before: null, after: 'set' },
      ],
      justification: 'It takes effect in a new session, not this one.',
    })
    expect(facts.facts).toEqual([
      'It takes effect in a new session, not this one.',
      'mcp:web-search-prime transport: （空） → "streamable_http"',
      'mcp:web-search-prime header Authorization: （空） → "set"',
    ])
  })

  it('shows the protected read\'s path and the engine\'s reason, for any reading tool', () => {
```



`frontend/src/locales/index.ts`：

**Find**（恰好出现一次）：

```ts
  'chat.approvalSettingsValueUnset': '（空）',
```

**Replace with**：

```ts
  'chat.approvalSettingsValueUnset': '（空）',
  'chat.approvalManageQuestion': '要读取 MCP 服务器的配置吗？',
  'chat.approvalManageWriteQuestion': '要按这些改动修改 MCP 服务器吗？',
```



**Find**（恰好出现一次）：

```ts
  'chat.approvalSettingsValueUnset': '(empty)',
```

**Replace with**：

```ts
  'chat.approvalSettingsValueUnset': '(empty)',
  'chat.approvalManageQuestion': 'Read the MCP server configuration?',
  'chat.approvalManageWriteQuestion': 'Change these MCP servers?',
```



**Verify**：

```bash
cd frontend && npm run test -- approvalGates && npm run typecheck
```

- 单测全部通过，比 497 落地后多 1 条；类型检查 exit 0。

### Step 10: VS Code 扩展上的提问

`editors/vscode/src/approvalText.ts`：

**Find**（恰好出现一次）：

```ts
  forebrain_settings_write: (_payload, l10n) => l10n.t('Forebrain wants to change its own settings'),
```

**Replace with**：

```ts
  forebrain_settings_write: (_payload, l10n) => l10n.t('Forebrain wants to change its own settings'),
  forebrain_manage: (_payload, l10n) => l10n.t('Forebrain wants to read its MCP server configuration'),
  forebrain_manage_write: (_payload, l10n) => l10n.t('Forebrain wants to change these MCP servers'),
```



`editors/vscode/src/approvalText.test.ts`：

**Find**（恰好出现一次）：

```ts
    'forebrain_settings', 'forebrain_settings_write',
```

**Replace with**：

```ts
    'forebrain_settings', 'forebrain_settings_write',
    'forebrain_manage', 'forebrain_manage_write',
```



`editors/vscode/l10n/bundle.l10n.zh-cn.json`：

**Find**（恰好出现一次）：

```json
  "Forebrain wants to change its own settings": "Forebrain 要修改它自己的设置",
```

**Replace with**：

```json
  "Forebrain wants to change its own settings": "Forebrain 要修改它自己的设置",
  "Forebrain wants to change these MCP servers": "Forebrain 要修改这些 MCP 服务器",
```



**Find**（恰好出现一次）：

```json
  "Forebrain wants to read its own settings": "Forebrain 要读取它自己的设置",
```

**Replace with**：

```json
  "Forebrain wants to read its own settings": "Forebrain 要读取它自己的设置",
  "Forebrain wants to read its MCP server configuration": "Forebrain 要读取 MCP 服务器的配置",
```



**Verify**：

```bash
cd editors/vscode && npm test && npm run typecheck
```

- 两个命令都 exit 0。

### Step 11: 收尾验证

```bash
gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEveryBuiltInToolHasAnApprovalTitle|TestManageChangeApproval|TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
ls lift_mcp_write.py 2>&1
```

- 第一条无输出；第二条 exit 0。
- 第三条恰好 3 条 `--- PASS`。
- 第四、五条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径；最后一条报 `No such file or directory`。

再做一次反证：在 `pkg/run/manage_tools.go` 的 `manageWrite` 里把 `if tool.ApprovedActionIDFromContext(ctx) == "" {` 这一行（`manageWrite` 函数里的那一个）临时改成 `if false {`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManageWriteWritesNothingWithoutAnApproval'
```

应当 `FAIL`（一个无人批准的删除被直接执行了）；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. **owner 的用例**。[495](495-forebrain-guide-skill.md) 修订版落地后，把 `https://docs.bigmodel.cn/cn/coding-plan/mcp/search-mcp-server` 发给会话，带一句“帮我装上”。模型应当先调 `forebrain_manage`，再调 `forebrain_manage_write`；卡片上是 `mcp:web-search-prime transport: (unset) → streamable_http`、`mcp:web-search-prime target: (unset) → https://open.bigmodel.cn/api/mcp/web_search_prime/mcp`、`mcp:web-search-prime header Authorization: (unset) → set`，外加一句“新会话生效”。批准之后结果里写着连接测试的结果；下一个会话里 `/mcp` 能看到 `web-search-prime`。
2. 同一件事选“否”：什么都没写。
3. 只换 key：卡片上是 `mcp:web-search-prime header Authorization: set → changed`，整段对话、卡片和待办动作里都搜不到 key 的明文。
4. 一台连不上的服务器：结果写“已保存，连接测试失败：……”，不谎称成功。
5. `mcp_test` 单独调用：有一张卡片，写明会连一次、什么都不写。
6. 子代理的工具表里没有 `forebrain_manage_write`；批量会话两个都没有。

## Done criteria

全部必须成立。

- [ ] `grep -c '^func ApplyMCPServerWrite' pkg/process/mcp_servers.go` 返回 `1`；对 `pkg/gateway/mcp_write_api.go` 跑 `grep -c 'func applyMCPServerWrite'` 返回 `0`
- [ ] `grep -c '"net/url"' pkg/gateway/mcp_write_api.go` 返回 `0`
- [ ] `wc -l pkg/process/mcp_servers_test.go pkg/run/manage_tools.go pkg/run/manage_tools_test.go lift_mcp_write.py` 依次是 331、408、513、155；`pkg/process/mcp_servers.go` 是头部 591 行加脚本搬来的 320 行再加分隔的一个空行
- [ ] `grep -c '"forebrain_manage_write"' pkg/run/permissions.go` 返回 `1`；对 `pkg/tool/artifacts.go` 同样返回 `1`
- [ ] `grep -c '"forebrain_manage":' pkg/safety/engine.go pkg/tui/overlays.go frontend/src/lib/approvalGates.ts` 三行都是 `1`
- [ ] `grep -c 'askForSettingsChange(ctx, st, fullAccess, settingsWriteToolName, payload)' pkg/run/settings_tools.go` 返回 `1`，`grep -c 'settingsWriteToolName' <(sed -n '/^func askForSettingsChange/,/^}/p' pkg/run/settings_tools.go)` 返回 `0`——同意流程里不再有写死的工具名
- [ ] Step 4 的网关全量 `ok`，且 `git diff --stat pkg/gateway` 只列 `mcp_write_api.go` 一个文件
- [ ] Step 5 的 7 条、Step 7 的 14 条新测试全部 PASS
- [ ] Step 11 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run pkg/gateway pkg/tui pkg/tool pkg/safety` 无输出
- [ ] `go vet` 对六个包 exit 0
- [ ] `TestEveryBuiltInToolHasAnApprovalTitle` PASS
- [ ] 六个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `cd frontend && npm run test -- approvalGates && npm run typecheck` exit 0
- [ ] `cd editors/vscode && npm test && npm run typecheck` exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径，`lift_mcp_write.py` 不在其中
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的第三或第四条返回 `0`：497 没有落地。不要试着把两份计划合起来做。
- 漂移检查显示 in-scope 文件在 `4f3cee6c` 之后有改动，而且“现状”一节的行号或摘录对不上。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 3 的脚本打印 `STOP:`。它报告的计数与脚本里写死的期望值不一致，说明这段代码在计划写就之后变过——这是需要重新计划的信号，不是把数字改成新值的信号。
- Step 4 之后任何一条网关测试失败。**不要修改这些测试**，上报失败的那一条和它的输出。
- Step 6 之后 497 的任何一条 `TestSettings*` 失败。
- `pkg/architecture` 报任何一条。
- web 类型检查报 `src/locales/index.ts` 之外地方的错；VS Code 的测试里有比“名字不在表里”更复杂的失败。
- 你想加 `sse` 或 `websocket`，想写项目层，想加启用或禁用，或者想让连接测试不经确认。这四件事都是本计划明确推迟或否决的。
- 你想让卡片、工具结果或 `list` 带出请求头、环境变量、地址查询串里的值。
- 你想动 `pkg/gateway` 里 MCP 以外的任何东西，或顺手把模型服务、钩子这些也接进来。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **MCP 的写路径现在在 `pkg/process/mcp_servers.go`**。网关的 `mcp_write_api.go` 只剩 HTTP 解码、读取侧的渲染、层解析和处理函数。再改“提交的一条怎么落到存储的一条上”，改引擎那一份，web 和工具同时生效。
- **一张卡片，两种变更**。`isSettingsChangeApproval` 认 `forebrain_settings_write` 和 `forebrain_manage_write`；卡片的行从载荷的 `changes` 来，格式是 `path`、`before`、`after`。第三种要经确认的配置变更照这个样子加：工具自己组 `changes`，在三端的 `builtinQuestions` 里加一句问法，不用再画一张卡。
- **“读起来一样”的变更要标出来**。`mcpChanges` 对比的是存储值，显示的是脱敏值；两边显示相同而存储不同时，新值写 `changed`。去掉这一条，只换 key 的更新会变成“无需修改”。
- **卡片上的行要短**。终端的全屏卡片把过长的值截到 120 个字符，所以一行只放一个事实；别把整条服务器塞进一行。
- **凭据在工具参数里是明文**，和 497 的设置凭据一样——工具调用的参数会随会话记录保存。这是 agent 代填凭据的固有代价；卡片的载荷里没有它，是靠 `mcpValueShown` 和 `mcpDisplayTarget` 那两层。
- **`mcp_test` 和添加后的自动连接会把凭据发给服务器**。写入的那张卡片写明了会连一次；单独的测试有自己的卡片。不要把它挪到读工具里。
- **两套启停机制**没有在这次统一：`/mcp` 用工作区的禁用存储，web 用条目的 `enabled` 字段。
- **明确推迟的后续项**：
  1. 项目层的 MCP 服务器（需要变量机制来放密钥）。
  2. 启用和禁用；`sse` 与 `websocket`。
  3. 模型服务、钩子、语言服务器、主代理、定时任务、技能：沿用 `Deps.Manage` 端口和这张卡片，各加各的 `kind` 与操作。
  4. 确认卡片上给 MCP 的事实配中文标签——与 497 的推迟项是同一件事。

## Implementation Status

（执行者完成后填写：提交哈希、Step 4 网关全量的结果、Step 11 反证的两次结果、六个包加 `pkg/architecture` 的结果、`./...` 全量的结果、web 与 VS Code 两条命令的结果。）
