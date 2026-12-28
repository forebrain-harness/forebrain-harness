# Plan 501: The management tools grow kinds — language servers and skills, and the frame the other kinds plug into

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划扩展 `forebrain_manage` 内置工具（kinds 框架＋LSP＋skills），违反「禁止额外新增任何内置工具」。LSP 与 skills 管理由重写后的 [495](495-forebrain-guide-skill.md) 承接：LSP 走现有 `/api/v1/lsp` 与 `forebrain lsp enable/install` CLI＋项目 `lsp_servers.yaml`＋consent；skills 走 `/api/skills`（install/toggle）或文件系统 `disabled.json`。本计划核实的开关存储（skills `disabled.json` 整份集合、LSP `enabled.json`）仍成立并被 495 复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan sits on top of [497](497-settings-tools.md) and [499](499-mcp-server-tools.md).**
> Every **Find** block below is the text as it stands *after both have landed*:
> 499 introduces the two management tools and their port, 497 the card they ride.
> Step 0 refuses to start when either has not.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/run/runner.go pkg/run/manage_tools.go pkg/run/manage_tools_test.go pkg/process/mcp_servers.go pkg/process/open.go pkg/tool/search.go pkg/lsp/control.go pkg/lsp/resolve.go pkg/event/lsp.go pkg/skill/service.go pkg/skill/state.go pkg/skill/install_source.go pkg/tui/chat_session.go pkg/tui/chat_slash.go pkg/tui/overlays.go pkg/tui/overlays_test.go frontend/src/lib/approvalGates.test.ts frontend/src/locales/index.ts editors/vscode/src/approvalText.ts editors/vscode/l10n/bundle.l10n.zh-cn.json`
> The first lines may list the two files 497 and 499 created; anything else means
> an in-scope file changed since this plan was written — compare the "Current
> state" excerpts against the live code before proceeding, and on a mismatch treat
> it as a STOP condition. An edit whose **Find** block does not occur exactly once
> is the same signal.
>
> **Do not widen this plan**: no new kind beyond the two named in the title, no
> language-server install, no workspace-scope skill install, no change to how MCP
> servers are listed or changed beyond what the steps say.

## Status

- **Priority**: P1 — owner 确认首版要覆盖七类实体；这是其余各类的承重框架
- **Effort**: M
- **Risk**: LOW — 不改任何已经在跑的引擎行为。它给 499 刚引入的两个工具加上“类别”，并把两张卡片的标题改成不带类别的说法；新增的引擎文件只有一张空的登记表
- **Depends on**: [497](497-settings-tools.md)、[499](499-mcp-server-tools.md)
- **Blocks**: 模型服务、钩子、定时任务、主代理各自的计划——每一份往本计划的表里加一个类别；[495](495-forebrain-guide-skill.md) 修订版的“代操作”一节点名了这两个工具
- **Category**: feature (agent capability)
- **Planned at**: commit `4f3cee6c`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按 497、499 的文档回放出它们的文件，再把本计划叠在上面，用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上；web 和 VS Code 在 `/tmp` 下的副本里跑；主检出零写入）：按 497、499、本计划三份文档依次回放：前两份回放出它们的文件，再把本计划叠上去——四个新文件和 39 处 Find / Replace 是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；得到的 13 个文件与测试所用副本逐字节相同。用 `go test -overlay` 把三份计划的 Go 文件一起叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tui`、`./pkg/tool`、`./pkg/safety` 六个包**全量**通过；`go vet` 对六个包无输出；12 条新测试（运行器 11 条、引擎 1 条）逐条 PASS；499 的 14 条 MCP 测试在断言未改的前提下 PASS。web 在 `/tmp` 下的前端副本里跑 `approvalGates.test.ts`，22 条通过；VS Code 扩展在同类副本里 `node --test`，172 条通过、1 条跳过、1 条失败——失败的那一条读的是副本里没有的 `npm/bin/forebrain.js`，与本计划无关。干跑抓到并修掉了计划自身的几处问题，都是照抄即编译失败的那一类（一个没闭合的标签反引号、三处不符合 `gofmt` 对齐的替换文本、把一张表当函数调用）。测试本身还带回两条事实，已写进计划：技能服务会把 `/tmp/skills` 这样的本地路径读成 GitHub 的 `owner/repo`，所以卡片如实写它将去的地址；技能清单会带上机器上跨工具共享的技能，测试按名字找而不假设清单长度。**没有跑的**：`./...` 全量；`pkg/architecture`（运行时读真实目录，overlay 覆盖不到）；完整的 `vue-tsc` 类型检查；以及 Test plan 一节需要真人的六条——其中第一条还要等 [495](495-forebrain-guide-skill.md) 修订版落地

## Why this matters

499 给了模型两个工具，但它们只会一件事：MCP 服务器。owner 确认首版还要覆盖模型服务与 API Key、钩子、语言服务器、主代理、定时任务、技能。如果每一类都照 499 的样子再写一遍端口、入参、同意流程和三端措辞，会有七套几乎相同的代码，而且每加一类都要再动三个界面。

本计划把这件事一次做对：两个工具不变，增加“类别”。读取按 `kind` 回答，写入按 `op` 的类别前缀分派；除 MCP 之外的每一类都回答同样的三个问题——现在有什么、这次操作会做什么、用户批准之后做——并落在同一张确认卡片上。之后每一类只是在一张表里登记、在一个文件里回答这三个问题。

本计划同时交付头两类，它们恰好属于“当前这个会话”而不是整个安装：

- **语言服务器**：开关是按项目生效的。`lsp_enable`、`lsp_disable`、`lsp_restart`。
- **技能**：`skill_install`、`skill_enable`、`skill_disable`。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 两个工具不变，增加类别；`op` 带类别前缀 | 模型只需要记住一对工具。前缀让分派不依赖任何调用方写的表，也绝不会把一类操作的入参配给另一类 |
| 语言服务器和技能由运行器直接回答，不经过引擎端口 | 语言服务器的开关存在每个代理名下，但启停的是**这个项目**的实例（`(*lsp.Manager).SetEnabled`，`pkg/lsp/control.go:362`）；技能服务带着这个会话的项目根和刷新钩子（`Runner.Load` 里的 `svc`）。两者都是运行器已经持有的东西：`Deps.CodeIntelControl` 和那个 `svc` |
| 其余各类走端口：`ManageAdmin` 内嵌 `KindAdmin`，引擎里每类一个 `kindAdmin`，登记在 `kindAdmins` | 引擎里的一张表。后续计划各加一个条目，工具这边只加枚举值和一个入参结构 |
| `KindAdmin` 只有三问：`ListKind`、`PlanKind`、`ApplyKind` | 和设置工具、MCP 工具同一个次序：先算出变更，再问，再做。`PlanKind` 除了卡片的行，还要回答“何时生效”那一句——每一类不一样 |
| 卡片复用；标题由载荷的 `title` 给出 | 三个界面已经会画这张卡。标题不再从工具名推断：同一个工具现在改的是语言服务器、技能，之后还有别的 |
| `list` 必须给 `kind`；`describe` 不给 `kind` 时回答 MCP 的操作并列出其它类别 | 一份不带类别的清单会把所有技能的描述都倒进模型上下文。清单是用来找名字的 |
| MCP 的读取和写入路径一行逻辑都没变，只多了两个参数和一个 `title` | 499 的 14 条测试在签名变化之后原样通过 |
| 技能清单不列被更高层遮蔽的副本，描述截到 160 个字符 | 遮蔽的副本开关了对模型毫无影响；全文一次读取就能拿到 |
| 技能安装只支持 `shared` 和 `project` 两个范围；安装前只做本地检查，不联网 | `git clone` 只在用户批准之后发生。卡片上写明来源（`owner/repo` 写成它实际会去的 GitHub 地址）和范围 |
| 技能服务自己的规则：本地路径也会被读成 `owner/repo` | `inferSourceKind`（`pkg/skill/install_source.go:15`）先看有没有协议和主机，再把去掉首尾斜杠后恰好两段的当成 `owner/repo`。工具不另立规则，只把结果如实写到卡片上 |
| 语言服务器只做开关和重启，不做安装 | `lsp.Install` 在主机上以用户的完整环境运行包管理器（`pkg/lsp/detect.go:178`），注释写明只应由明确的用户操作触发。推迟 |
| 重启一台关着的服务器被拒绝 | 没有实例可重启，而打开它是一件用户没有要求的变更 |
| 工具入参里的枚举只是给模型的提示 | 探针实测（见“现状”）：不合法的枚举值不会被工具层拦下，每一步都自己校验 |

## Current state

### 499 留下的、本计划要接上去的东西

- `pkg/run/manage_tools.go`：`ManageAdmin`（MCP 的四个方法）、`ManageReadInput{Action}`、`ManageWriteInput{Op, Name, Layer, Agent, …MCP 字段}`、`manageRead`、`manageWrite`、`manageOperationOf`、`RegisterManageTools(a, st, admin, dir, fullAccess)`。
- `pkg/run/runner.go`：`Load` 里 `svc := skill.NewServiceForWorkspace(r.Home, r.workspaceRoot())`、`svc.ProjectRoot = r.launchProjectRoot()`，以及紧随其后的 `_ = RegisterManageTools(a, r.tools, r.Deps.Manage, manageWorkDir(r.Deps), r.fullAccessEnabled)`。
- `pkg/tui/overlays.go`：`settingsChangeHeader` 把 `forebrain_manage_write` 一律写成 `MCP server change`；`settingsChangeEffect` 读载荷的 `justification`。
- `pkg/process/mcp_servers.go`：`manageAdmin{env}`，实现了 `ManageAdmin` 的四个方法。
- 三端的措辞：读取是“MCP 服务器的配置”，写入是“这些 MCP 服务器”。

### 语言服务器：开关在哪里、怎么生效

- 运行器持有的是 `/lsp` 面板用的同一个控制接口：`tool.CodeIntelControl`（`pkg/tool/search.go:941`）——`Snapshot() event.LSPSnapshot`（`:942`）、`SetEnabled(serverID, enabled)`（`:945`）、`Restart(serverID)`（`:946`）、`Install`（`:948`）。`*lsp.Manager` 实现它。
- `SetEnabled`（`pkg/lsp/control.go:362`）只校验 id 在这个项目合并后的服务器集合里（不在则报 `unknown language server %q`），写入每个代理名下的 `enabled.json`（`lsp.SaveEnabled`，`pkg/lsp/resolve.go:574`），关掉时停掉这个项目里的实例。
- 一行状态是 `event.LSPServerStatus`（`pkg/event/lsp.go:24`）：`ID`、`DisplayName`、`Languages`、`Enabled`、`State`；状态常量在 `:12-21`（`not_installed`、`available`、`blocked`、`stopped`、`starting`、`indexing`、`ready`、`failed`）。整个快照是 `event.LSPSnapshot`（`:54`），`Servers` 字段。
- 终端面板做完之后说的两句话（`pkg/tui/chat_session.go:3751, 3753`）就是“何时生效”的依据：开——`Enabled. Diagnostics start with the next edit; the lsp tool appears in new sessions.`；关——`Disabled. Its instances in this project have stopped.`

### 技能：服务、开关、来源

- `Runner.Load` 为这个会话构造 `skill.Service`（`skill.NewServiceForWorkspace`，`pkg/skill/service.go:156`），并设上 `ProjectRoot`。`Discover()`（`:166`）返回 `[]skill.Entry`——`Name`、`Description`、`Path`、`Origin`、`Enabled`、`ShadowedBy`、`Shadows`（`pkg/skill/state.go:11`）。
- 开关是一份文件存着**整个**启用集合：`SetEnabledPaths(paths)`（`pkg/skill/service.go:555`）把所有被发现、但不在 `paths` 里的技能写成禁用（`setEnabledPathsForEntries`，`pkg/skill/state.go:105`；文件是 `<state root>/state/skills/disabled.json`，`:44`）。所以“切一个”要自己把整份集合重写一遍——终端就是这么做的（`applySkillToggle`，`pkg/tui/chat_slash.go:1974`）。
- `Install(ctx, InstallRequest{SourceRef, Skill, Name, Ref, DestScope})`（`:353`）接受两类来源：带协议和主机的 URL（当作 git 仓库）和 `owner/repo`（拼成 `https://github.com/…`）；范围常量是 `ScopeGlobal`、`ScopeWorkspace`、`ScopeProject`（`:18-20`）。它会跑 `git clone`。
- 技能集合的变更要等下一个会话才对模型生效（`pkg/run/skills.go:90` 一带的注释）：目录冻结在会话前缀里。

### 工具 schema 的两条实测结论（2026-12-13，`go test -overlay` 加在 `pkg/llm` 上）

| 入参写法 | 生成的 schema | 结论 |
| --- | --- | --- |
| 嵌套的 `*struct`、`[]struct` | 闭合的对象，`omitempty` 的字段不在 `required` 里 | **可用**：每个类别一个入参结构 |
| `jsonschema:"enum=a,enum=b"` | 枚举写进 schema，但传 `c` 照样到达处理函数 | 枚举只是提示，处理函数必须自己校验 |

### 架构守卫

与 497 同样的三条，结论不变：`pkg/run/manage_kinds.go` 只引用 `pkg/run` 已经在引用的包（`event`、`skill`、`tool`；标准库不计入扇出——`TestFanOutOnlyShrinks` 只数 `github.com/forebrain-harness/forebrain-harness/pkg/` 下的 import）；`Runner` 不加字段、不加导出方法；两个新测试文件各对应一个同名的生产文件。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`；前端与 VS Code 扩展各装一次依赖。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 497 与 499 已落地 | `grep -c 'func RegisterManageTools' pkg/run/manage_tools.go` 和 `grep -c 'func isSettingsChangeApproval' pkg/tui/overlays.go` | 都是 `1` |
| 类别的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManageReadLists|TestLSP|TestSkillToggle|TestSkillInstall|TestSkillList|TestKind' -v` | 11 条，全部 `--- PASS` |
| 引擎侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestKindPort' -v` | 1 条 PASS |
| MCP 工具的测试照旧 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManageTool|TestManageWrite|TestManageTry|TestManageWorkDir'` | `ok` |
| 卡片 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestManageChangeApproval|TestKindChangeApproval|TestSettingsChangeApproval' -v` | 3 条 PASS |
| 六个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run pkg/tui` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/tui` | exit 0 |
| web | `cd frontend && npm run test -- approvalGates && npm run typecheck` | 通过，exit 0 |
| VS Code 扩展 | `cd editors/vscode && npm test && npm run typecheck` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/run/manage_kinds.go`（新建）
- `pkg/run/manage_kinds_test.go`（新建）
- `pkg/process/manage_kinds.go`（新建）
- `pkg/process/manage_kinds_test.go`（新建）
- `pkg/run/manage_tools.go`、`pkg/run/manage_tools_test.go`、`pkg/run/runner.go`
- `pkg/tui/overlays.go`、`pkg/tui/overlays_test.go`
- `frontend/src/lib/approvalGates.test.ts`、`frontend/src/locales/index.ts`
- `editors/vscode/src/approvalText.ts`、`editors/vscode/l10n/bundle.l10n.zh-cn.json`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- 模型服务、钩子、定时任务、主代理：各自的计划往 `kindAdmins`、`kindOps`、`kindWords` 这些表里各加一行。本计划不预留它们的枚举值之外的东西。
- 语言服务器的安装（`lsp_install`）与推荐；技能的 `workspace` 范围、更新（`PullUpdate`）和发布。
- `pkg/skill`、`pkg/lsp` 里的任何代码：本计划只调用它们导出的方法。
- MCP 服务器的读取与写入逻辑（只多传两个参数、多带一个标题）；`forebrain_settings` 两个工具。
- `forebrain-guide` 技能文本：[495](495-forebrain-guide-skill.md) 修订版的表格已经列了这两个工具。
- 文档站、`README.md`、`FOREBRAIN.md`、`CHANGELOG.md`。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/501-manage-kinds`，从**已经合入 497 和 499** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/tool/search.go pkg/lsp/control.go pkg/lsp/resolve.go pkg/event/lsp.go pkg/skill/service.go pkg/skill/state.go pkg/skill/install_source.go pkg/tui/chat_session.go pkg/tui/chat_slash.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c 'func RegisterManageTools' pkg/run/manage_tools.go
grep -c 'func isSettingsChangeApproval' pkg/tui/overlays.go
ls pkg/run/manage_kinds.go pkg/process/manage_kinds.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process ./pkg/tui -count=1
```

**Verify**：

- 第一条输出为空。不为空就按“现状”一节逐行比对，对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 第三、四条都返回 `1`——497 和 499 已经落地。任何一条返回 `0` 就停下上报：这份计划的 **Find** 块是对着它们之后的文本写的。
- 第五条两行都是 `No such file or directory`。
- 最后一条三行 `ok`。

### Step 1: 建 `pkg/run/manage_kinds.go`

新建，写入。这是其余各类的家：端口 `KindAdmin`、操作的形状、通往确认卡片的那一条路，以及语言服务器和技能各自对三问的回答。

<!-- BEGIN FILE: pkg/run/manage_kinds.go -->
```go
package run

// The kinds the management tools change besides MCP servers (plan 501): the
// port, the operation shapes, and the one path every kind takes to the card.
//
// MCP servers keep the four port methods of manage_tools.go, because a server
// is the one entry a change reaches out to. Every other kind answers the same
// three questions and nothing more: what is there now, what would this do, and
// — once the user has approved — do it. Each lands on the same
// configuration-change card, with lines the engine computed: the model never
// describes a change for the user to approve.
//
// Two kinds belong to the conversation rather than to the install, so the
// runner answers them itself and they never reach the composition root: the
// language servers, whose switch takes effect in one project, and the skills,
// whose service knows this conversation's roots.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// The kinds, as the read tool's kind argument spells them.
const (
	KindMCP    = "mcp"
	KindModels = "models"
	KindHooks  = "hooks"
	KindLSP    = "lsp"
	KindAgents = "agents"
	KindTasks  = "tasks"
	KindSkills = "skills"
)

// The operations of the kinds this file answers. Each names its kind, so an
// operation is routed by its prefix and is never paired with another kind's
// fields.
const (
	ManageOpLSPEnable    = "lsp_enable"
	ManageOpLSPDisable   = "lsp_disable"
	ManageOpLSPRestart   = "lsp_restart"
	ManageOpSkillInstall = "skill_install"
	ManageOpSkillEnable  = "skill_enable"
	ManageOpSkillDisable = "skill_disable"
)

// kindOps is the kind each operation belongs to.
var kindOps = map[string]string{
	ManageOpLSPEnable:    KindLSP,
	ManageOpLSPDisable:   KindLSP,
	ManageOpLSPRestart:   KindLSP,
	ManageOpSkillInstall: KindSkills,
	ManageOpSkillEnable:  KindSkills,
	ManageOpSkillDisable: KindSkills,
}

// kindWords and kindTitle name a kind the way a sentence or a card does. MCP
// servers are here too: their card takes its title from the same table.
var kindWords = map[string]string{
	KindMCP:    "MCP server",
	KindLSP:    "language server",
	KindSkills: "skill",
}

var kindTitle = map[string]string{
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
}

// kindSummaries is one line per kind beyond MCP servers, for the reader who
// has not asked for one yet.
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
}

// KindAdmin is the part of the management port beyond MCP servers.
type KindAdmin interface {
	// ListKind answers one kind's entries as the model reads them.
	ListKind(ctx context.Context, kind string) (map[string]any, error)
	// PlanKind applies an operation in memory and reports what it would do.
	// Nothing is written or performed. A refused operation is an error.
	PlanKind(ctx context.Context, op KindOperation) (KindPlan, error)
	// ApplyKind validates the operation again against what is stored now,
	// then stores or performs it.
	ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error)
}

// KindPlan is what an operation would do: the card's lines, and the one fact
// the reader has to know before answering — when it takes effect.
type KindPlan struct {
	Changes []SettingsChange
	Effect  string
}

// KindOutcome is what a stored change answers: the sentence about when it
// takes effect, which the result repeats, and what now stands.
type KindOutcome struct {
	Effect string         `json:"effect"`
	Entry  map[string]any `json:"entry,omitempty"`
}

// SkillSpec is what a skill install names.
type SkillSpec struct {
	// Source is where the skill comes from, as skill_install documents it.
	Source string `json:"source" jsonschema_description:"Where the skill comes from: an owner/repo pair on GitHub, or a git URL"`
	// Scope says who may use it; empty is shared.
	Scope string `json:"scope,omitempty" jsonschema:"enum=shared,enum=project" jsonschema_description:"shared: every conversation of this install, the default. project: this project's own skills"`
}

// KindOperation is one change to one entry of a kind other than MCP servers.
// The spec of at most one kind is set — the operation's own.
type KindOperation struct {
	Op   string
	Kind string
	// Name is the entry's name, or id, as the list shows it. A skill install
	// may leave it empty, which takes every skill the source holds.
	Name  string
	Skill *SkillSpec
}

// kindDescriptions is what the read tool answers for each kind's describe,
// as the model reads it.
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
}

// kindFields is what each kind's spec holds, for the describe answer.
var kindFields = map[string][]map[string]string{
	KindSkills: {
		{"field": "skill.source", "means": "an owner/repo pair on GitHub, or a git URL"},
		{"field": "skill.scope", "means": "shared, the default, or project"},
		{"field": "name", "means": "with skill_install, optional: one skill of a package that holds several"},
	},
}

// The sentences an answer to the approval turns on, and a result repeats.
const (
	lspEnableEffect  = "It starts with the next edit in this project; the lsp tool appears in new sessions."
	lspDisableEffect = "Its instances in this project stop now."
	lspRestartEffect = "It restarts in this project now. Nothing is stored."
	skillEffect      = "It takes effect in a new session, not this one."
)

// kindOperationOf turns the tool's arguments into the operation the engine
// checks, refusing an argument that names no change before anything is read.
// A skill install is the one operation that needs no name: a source may hold
// several skills, and it takes them all.
func kindOperationOf(in ManageWriteInput, kind string) (KindOperation, error) {
	op := KindOperation{
		Op:   strings.ToLower(strings.TrimSpace(in.Op)),
		Kind: kind,
		Name: strings.TrimSpace(in.Name),
	}
	if op.Name == "" && !(kind == KindSkills && op.Op == ManageOpSkillInstall) {
		return op, fmt.Errorf("%s needs the name of one %s", op.Op, kindWords[kind])
	}
	switch kind {
	case KindSkills:
		if in.Skill != nil && op.Op != ManageOpSkillInstall {
			return op, fmt.Errorf("%s takes a name and nothing else", op.Op)
		}
		if op.Op != ManageOpSkillInstall {
			return op, nil
		}
		if in.Skill == nil || strings.TrimSpace(in.Skill.Source) == "" {
			return op, fmt.Errorf("skill_install needs skill.source: where the skill comes from")
		}
		spec := *in.Skill
		spec.Source = strings.TrimSpace(spec.Source)
		spec.Scope = strings.ToLower(strings.TrimSpace(spec.Scope))
		if spec.Scope != "" && spec.Scope != "shared" && spec.Scope != "project" {
			return op, fmt.Errorf("skill.scope must be shared or project, not %q", in.Skill.Scope)
		}
		op.Skill = &spec
		return op, nil
	default:
		return op, nil
	}
}

// kindAdmins is the KindAdmin the tools use: the kinds the composition root
// answers, beside the two the conversation itself owns.
type kindAdmins struct {
	env   KindAdmin
	lsp   lspKindAdmin
	skill skillKindAdmin
}

func (k kindAdmins) admin(kind string) KindAdmin {
	switch kind {
	case KindLSP:
		return k.lsp
	case KindSkills:
		return k.skill
	default:
		return k.env
	}
}

func (k kindAdmins) ListKind(ctx context.Context, kind string) (map[string]any, error) {
	return k.admin(kind).ListKind(ctx, kind)
}

func (k kindAdmins) PlanKind(ctx context.Context, op KindOperation) (KindPlan, error) {
	return k.admin(op.Kind).PlanKind(ctx, op)
}

func (k kindAdmins) ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error) {
	return k.admin(op.Kind).ApplyKind(ctx, op)
}

// manageKindWrite changes one entry of a kind other than MCP servers: the
// change is settled first, then asked about on the configuration-change card,
// then made. The order is the settings tools': a change nobody can ask about
// is refused, not made.
func manageKindWrite(ctx context.Context, in ManageWriteInput, kind string, kinds KindAdmin, st *tool.State, fullAccess func(string) bool) (string, error) {
	op, err := kindOperationOf(in, kind)
	if err != nil {
		return "", err
	}
	plan, err := kinds.PlanKind(ctx, op)
	if err != nil {
		return "", err
	}
	changes := make([]SettingsChange, 0, len(plan.Changes))
	for _, change := range plan.Changes {
		if !change.Unchanged {
			changes = append(changes, change)
		}
	}
	if len(changes) == 0 {
		return fmt.Sprintf("Nothing to change: %s %q already holds that configuration. Nothing was written.",
			kindWords[kind], op.Name), nil
	}
	payload := map[string]any{
		"changes":       changes,
		"justification": plan.Effect,
		"title":         kindTitle[kind],
	}
	if tool.ApprovedActionIDFromContext(ctx) == "" {
		if err := askForSettingsChange(ctx, st, fullAccess, manageWriteToolName, payload); err != nil {
			return "", err
		}
	}
	outcome, err := kinds.ApplyKind(ctx, op)
	if err != nil {
		return "", err
	}
	tool.CaptureToolOutput(ctx, map[string]any{
		"preview_kind": manageWriteToolName, "op": op.Op, "changed": settingsChangePaths(changes),
	})
	return settingsJSON(map[string]any{"saved": true, "effect": outcome.Effect, "entry": outcome.Entry})
}

// manageKindList answers one kind's entries.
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

// manageKindDescribe answers what a change to one kind may name.
func manageKindDescribe(kind string) (map[string]any, error) {
	operations, known := kindDescriptions[kind]
	if !known {
		return nil, fmt.Errorf("no kind named %q: %s", kind, kindNames())
	}
	return map[string]any{"kind": kind, "operations": operations, "fields": kindFields[kind]}, nil
}

// kindNames lists the kinds the read tool answers for, MCP servers first.
func kindNames() string {
	names := []string{KindMCP}
	for name := range kindWords {
		if name != KindMCP {
			names = append(names, name)
		}
	}
	sort.Strings(names[1:])
	return strings.Join(names, ", ")
}

// ===== Language servers: the conversation's own project =====

// lspKindAdmin answers for the language servers of the conversation's project
// through the control the /lsp panel uses. The switch itself is stored per
// agent; what it starts and stops is this project's instances.
type lspKindAdmin struct {
	ctl tool.CodeIntelControl
}

func (l lspKindAdmin) unavailable() error {
	if l.ctl == nil {
		return errors.New("language servers are unavailable in this conversation: it has no language-server runtime")
	}
	return nil
}

// server is the one status row a name names.
func (l lspKindAdmin) server(name string) (event.LSPServerStatus, error) {
	for _, server := range l.ctl.Snapshot().Servers {
		if server.ID == name {
			return server, nil
		}
	}
	return event.LSPServerStatus{}, fmt.Errorf("no language server named %q in this project: forebrain_manage (action list, kind lsp) has every one", name)
}

func (l lspKindAdmin) entry(server event.LSPServerStatus) map[string]any {
	return map[string]any{
		"id": server.ID, "name": server.DisplayName, "languages": server.Languages,
		"enabled": server.Enabled, "state": string(server.State),
	}
}

func (l lspKindAdmin) ListKind(context.Context, string) (map[string]any, error) {
	if err := l.unavailable(); err != nil {
		return nil, err
	}
	snapshot := l.ctl.Snapshot()
	servers := make([]map[string]any, 0, len(snapshot.Servers))
	for _, server := range snapshot.Servers {
		servers = append(servers, l.entry(server))
	}
	return map[string]any{"language_servers": servers}, nil
}

func (l lspKindAdmin) PlanKind(_ context.Context, op KindOperation) (KindPlan, error) {
	if err := l.unavailable(); err != nil {
		return KindPlan{}, err
	}
	server, err := l.server(op.Name)
	if err != nil {
		return KindPlan{}, err
	}
	switch op.Op {
	case ManageOpLSPEnable, ManageOpLSPDisable:
		want := op.Op == ManageOpLSPEnable
		return KindPlan{
			Changes: []SettingsChange{{
				Path: "lsp:" + server.ID + " enabled", Before: server.Enabled, After: want, Unchanged: server.Enabled == want,
			}},
			Effect: lspEnableEffect,
		}, nil
	case ManageOpLSPRestart:
		// An off server has nothing to restart, and starting one is a change
		// the user did not ask for.
		if !server.Enabled {
			return KindPlan{}, fmt.Errorf("language server %q is off; turn it on first", server.ID)
		}
		return KindPlan{
			Changes: []SettingsChange{{Path: "lsp:" + server.ID, After: "restart in this project now"}},
			Effect:  lspRestartEffect,
		}, nil
	default:
		return KindPlan{}, fmt.Errorf("no operation %q for language servers", op.Op)
	}
}

// ApplyKind validates the operation again against the snapshot as it stands
// now, then flips the switch or restarts.
func (l lspKindAdmin) ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error) {
	plan, err := l.PlanKind(ctx, op)
	if err != nil {
		return KindOutcome{}, err
	}
	var applied error
	switch op.Op {
	case ManageOpLSPEnable:
		applied = l.ctl.SetEnabled(op.Name, true)
	case ManageOpLSPDisable:
		applied = l.ctl.SetEnabled(op.Name, false)
	default:
		applied = l.ctl.Restart(op.Name)
	}
	if applied != nil {
		return KindOutcome{}, applied
	}
	effect := plan.Effect
	if op.Op == ManageOpLSPDisable {
		effect = lspDisableEffect
	}
	server, err := l.server(op.Name)
	if err != nil {
		return KindOutcome{Effect: effect}, nil
	}
	return KindOutcome{Effect: effect, Entry: l.entry(server)}, nil
}

// ===== Skills: installed, on and off =====

// skillKindAdmin answers for the skills through the service the runner built
// for this conversation: it knows this conversation's roots, and it refreshes
// the process-wide skill table after a write.
type skillKindAdmin struct {
	svc *skill.Service
}

func (s skillKindAdmin) unavailable() error {
	if s.svc == nil {
		return errors.New("skills are unavailable in this conversation: it has no skill service")
	}
	return nil
}

// entries are the skills this conversation can load, each once: a copy a
// higher layer hides is left out, because turning it on or off would change
// nothing the model reads.
func (s skillKindAdmin) entries() ([]skill.Entry, error) {
	if err := s.unavailable(); err != nil {
		return nil, err
	}
	all, err := s.svc.Discover()
	if err != nil {
		return nil, err
	}
	entries := make([]skill.Entry, 0, len(all))
	for _, entry := range all {
		if len(entry.ShadowedBy) == 0 {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

// entry is the one skill a name names.
func (s skillKindAdmin) entry(name string) (skill.Entry, error) {
	entries, err := s.entries()
	if err != nil {
		return skill.Entry{}, err
	}
	for _, entry := range entries {
		if entry.Name == name {
			return entry, nil
		}
	}
	return skill.Entry{}, fmt.Errorf("no skill named %q is installed: forebrain_manage (action list, kind skills) has every one", name)
}

// skillDescriptionLimit keeps a list of skills short: the whole text is one
// read of the skill away, and a list is for finding the name.
const skillDescriptionLimit = 160

func skillEntryJSON(entry skill.Entry) map[string]any {
	description := []rune(strings.TrimSpace(entry.Description))
	if len(description) > skillDescriptionLimit {
		description = append(description[:skillDescriptionLimit:skillDescriptionLimit], '…')
	}
	return map[string]any{
		"name": entry.Name, "enabled": entry.Enabled, "origin": string(entry.Origin),
		"description": string(description),
	}
}

func (s skillKindAdmin) ListKind(context.Context, string) (map[string]any, error) {
	entries, err := s.entries()
	if err != nil {
		return nil, err
	}
	skills := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		skills = append(skills, skillEntryJSON(entry))
	}
	return map[string]any{"skills": skills}, nil
}

// skillSourceRecognised is the service's own rule, asked before anything is:
// a git URL, or an owner/repo pair. Nothing is fetched here.
func skillSourceRecognised(source string) bool {
	if u, err := url.Parse(source); err == nil && strings.TrimSpace(u.Scheme) != "" && strings.TrimSpace(u.Host) != "" {
		return true
	}
	parts := strings.Split(strings.Trim(source, "/"), "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != ""
}

// skillSourceWords names a source on a card the way it is reached: an
// owner/repo pair is a GitHub repository.
func skillSourceWords(source string) string {
	if u, err := url.Parse(source); err == nil && strings.TrimSpace(u.Scheme) != "" && strings.TrimSpace(u.Host) != "" {
		return source
	}
	return "https://github.com/" + strings.Trim(source, "/")
}

func (s skillKindAdmin) PlanKind(_ context.Context, op KindOperation) (KindPlan, error) {
	switch op.Op {
	case ManageOpSkillEnable, ManageOpSkillDisable:
		entry, err := s.entry(op.Name)
		if err != nil {
			return KindPlan{}, err
		}
		want := op.Op == ManageOpSkillEnable
		return KindPlan{
			Changes: []SettingsChange{{
				Path: "skill:" + entry.Name + " enabled", Before: entry.Enabled, After: want, Unchanged: entry.Enabled == want,
			}},
			Effect: skillEffect,
		}, nil
	case ManageOpSkillInstall:
		return s.planInstall(op)
	default:
		return KindPlan{}, fmt.Errorf("no operation %q for skills", op.Op)
	}
}

func (s skillKindAdmin) planInstall(op KindOperation) (KindPlan, error) {
	if err := s.unavailable(); err != nil {
		return KindPlan{}, err
	}
	spec := op.Skill
	if spec == nil {
		return KindPlan{}, errors.New("skill_install needs skill.source: where the skill comes from")
	}
	if !skillSourceRecognised(spec.Source) {
		return KindPlan{}, fmt.Errorf("the source must be a git URL or an owner/repo pair, not %q", spec.Source)
	}
	words := "for every conversation of this install"
	if spec.Scope == "project" {
		// The service refuses a project it does not have; saying so here keeps
		// a question from being asked about a change that cannot be made.
		if strings.TrimSpace(s.svc.ProjectRoot) == "" {
			return KindPlan{}, errors.New("this conversation has no project, so a skill cannot be installed for one: use scope shared")
		}
		words = "for this project only"
	}
	what := "every skill it holds"
	if op.Name != "" {
		what = "its skill " + op.Name
	}
	return KindPlan{
		Changes: []SettingsChange{{
			Path: "skill", After: "install " + what + " from " + skillSourceWords(spec.Source) + " (" + words + ")",
		}},
		Effect: skillEffect,
	}, nil
}

// ApplyKind validates the operation again against the skills as they stand
// now, then rewrites the enabled set or installs.
func (s skillKindAdmin) ApplyKind(ctx context.Context, op KindOperation) (KindOutcome, error) {
	plan, err := s.PlanKind(ctx, op)
	if err != nil {
		return KindOutcome{}, err
	}
	if op.Op == ManageOpSkillInstall {
		return s.applyInstall(ctx, op, plan.Effect)
	}
	entry, err := s.entry(op.Name)
	if err != nil {
		return KindOutcome{}, err
	}
	entries, err := s.entries()
	if err != nil {
		return KindOutcome{}, err
	}
	// The switch is one file holding the whole enabled set, so a toggle on
	// one skill writes the set again with that one moved — the way the
	// terminal's picker does it.
	want := op.Op == ManageOpSkillEnable
	paths := make([]string, 0, len(entries))
	for _, other := range entries {
		keep := other.Enabled
		if other.Path == entry.Path {
			keep = want
		}
		if keep {
			paths = append(paths, other.Path)
		}
	}
	if err := s.svc.SetEnabledPaths(paths); err != nil {
		return KindOutcome{}, err
	}
	entry.Enabled = want
	return KindOutcome{Effect: plan.Effect, Entry: skillEntryJSON(entry)}, nil
}

func (s skillKindAdmin) applyInstall(ctx context.Context, op KindOperation, effect string) (KindOutcome, error) {
	scope := skill.ScopeGlobal
	if op.Skill.Scope == "project" {
		scope = skill.ScopeProject
	}
	installed, err := s.svc.Install(ctx, skill.InstallRequest{
		SourceRef: op.Skill.Source, Skill: op.Name, DestScope: scope,
	})
	if err != nil {
		return KindOutcome{}, err
	}
	names := make([]string, 0, len(installed.Installed))
	for _, one := range installed.Installed {
		names = append(names, one.Name)
	}
	if len(names) == 0 && installed.Name != "" {
		names = append(names, installed.Name)
	}
	sort.Strings(names)
	return KindOutcome{Effect: effect, Entry: map[string]any{
		"installed": names, "source": installed.Source, "scope": string(installed.DestScope),
	}}, nil
}
```
<!-- END FILE: pkg/run/manage_kinds.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- exit 0。这个文件只引用 `pkg/run` 已经在引用的包。

### Step 2: 建 `pkg/process/manage_kinds.go`

新建，写入。这是引擎侧的登记表：本计划登记的类别是空的（语言服务器和技能由运行器回答），后面四份计划各加一个条目。

<!-- BEGIN FILE: pkg/process/manage_kinds.go -->
```go
package process

// The kinds the management tools change besides MCP servers (plan 501). The
// port's three questions are answered per kind by a kindAdmin registered in
// kindAdmins; a kind this build has no admin for is refused by name. A plan
// that adds a kind registers one entry.
//
// The two kinds that belong to the conversation rather than to the install —
// the language servers of its project, and the skills its service knows —
// never reach this file: the runner answers them itself
// (pkg/run/manage_kinds.go).

import (
	"context"
	"fmt"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
)

// kindAdmin is one kind's three answers: what is there, what an operation
// would do, and — once approved — doing it.
type kindAdmin interface {
	list(ctx context.Context, env *Environment) (map[string]any, error)
	plan(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error)
	apply(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error)
}

// kindAdmins is the registry: one entry per kind this build manages from the
// composition root.
var kindAdmins = map[string]kindAdmin{}

// kindAdminFor is the admin a kind's operations go to.
func kindAdminFor(kind string) (kindAdmin, error) {
	if admin, ok := kindAdmins[kind]; ok {
		return admin, nil
	}
	return nil, fmt.Errorf("no kind named %q is managed from here", kind)
}

func (a manageAdmin) ListKind(ctx context.Context, kind string) (map[string]any, error) {
	admin, err := kindAdminFor(kind)
	if err != nil {
		return nil, err
	}
	return admin.list(ctx, a.env)
}

func (a manageAdmin) PlanKind(ctx context.Context, op run.KindOperation) (run.KindPlan, error) {
	admin, err := kindAdminFor(op.Kind)
	if err != nil {
		return run.KindPlan{}, err
	}
	return admin.plan(ctx, a.env, op)
}

func (a manageAdmin) ApplyKind(ctx context.Context, op run.KindOperation) (run.KindOutcome, error) {
	admin, err := kindAdminFor(op.Kind)
	if err != nil {
		return run.KindOutcome{}, err
	}
	return admin.apply(ctx, a.env, op)
}
```
<!-- END FILE: pkg/process/manage_kinds.go -->


同一步再建它的测试：

<!-- BEGIN FILE: pkg/process/manage_kinds_test.go -->
```go
package process

import (
	"context"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

// A kind this build manages from the composition root has an entry in the
// registry; one it does not is refused by name rather than answered with
// nothing. The kinds that belong to the conversation are the standing example:
// they are never registered here, whatever later kinds are.
func TestKindPortRefusesAKindTheConversationOwns(t *testing.T) {
	admin := manageAdmin{env: settingsAdminForTest(t).env}
	op := run.KindOperation{Op: "lsp_enable", Kind: run.KindLSP}

	_, err := admin.ListKind(context.Background(), run.KindLSP)
	require.ErrorContains(t, err, "no kind named \"lsp\" is managed from here")
	_, err = admin.PlanKind(context.Background(), op)
	require.ErrorContains(t, err, "no kind named \"lsp\" is managed from here")
	_, err = admin.ApplyKind(context.Background(), op)
	require.ErrorContains(t, err, "no kind named \"lsp\" is managed from here")

	for _, kind := range []string{run.KindLSP, run.KindSkills} {
		if _, managed := kindAdmins[kind]; managed {
			t.Fatalf("kind %s belongs to the conversation and must not be registered here", kind)
		}
	}
	// A kind is taken as the tool spells it: lower-case, trimmed.
	if _, err := admin.ListKind(context.Background(), strings.ToUpper(run.KindLSP)); err == nil {
		t.Fatal("an unregistered kind must be refused however it is spelled")
	}
}
```
<!-- END FILE: pkg/process/manage_kinds_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestKindPort' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 1 条 `--- PASS`，最后一行 `ok`。

### Step 3: 让两个工具带上类别

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
	MCPTest(ctx context.Context, op ManageOperation, dir string) (MCPTestReport, error)
}
```

**Replace with**：

```go
	MCPTest(ctx context.Context, op ManageOperation, dir string) (MCPTestReport, error)
	// Every other kind answers through three methods of its own (plan 501,
	// manage_kinds.go).
	KindAdmin
}
```



工具的说明是缓存前缀的一部分，所以是编译期常量；点名各类别的两句各自是一个常量，后面的计划各改一行：

**Find**（恰好出现一次）：

```go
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

```

**Replace with**：

```go
// manageToolDescription and manageWriteToolDescription are compile-time
// constants for the same reason the skill tools' are: this text is part of the
// cached prefix.
const manageToolDescription = "Read what Forebrain Harness itself has configured. " +
	"action list, with kind: that kind's entries — " + manageKindsRead + ". " +
	"action describe, with a kind: the operations and fields a change to it may name; without one, the MCP server operations and the other kinds there are. " +
	"Call it before changing anything, and when the user sends documentation for something to set up."

const manageWriteToolDescription = "Change what Forebrain Harness itself has configured, for the user: " + manageKindsWrite + ". " +
	"Raises an approval that shows every change for the user to answer in place; nothing is written if they refuse. " +
	"An added or changed MCP server is connected to once afterwards, and the result says whether it answered. " +
	"Each result says when the change takes effect: a new session for most, now for a restart. " +
	"The names and fields come from forebrain_manage."

// manageKindsRead and manageKindsWrite are the sentences that name what the
// tools manage. A change that adds a kind extends both.
const (
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills"
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart) or a skill (skill_install, skill_enable, skill_disable)"
)

```



**Find**（恰好出现一次）：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
```

**Replace with**：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
```



读取多一个 `kind`；写入的 `op` 多六个取值，`name` 的说法不再只指服务器，并多一个技能安装专用的入参结构：

**Find**（恰好出现一次）：

```go
	Action string `json:"action" jsonschema:"enum=list,enum=describe" jsonschema_description:"list: the MCP servers that are configured. describe: what a change may name — operations, layers, transports, fields."`
```

**Replace with**：

```go
	Action string `json:"action" jsonschema:"enum=list,enum=describe" jsonschema_description:"list: the MCP servers that are configured. describe: what a change may name — operations, layers, transports, fields."`
	Kind   string `json:"kind,omitempty" jsonschema:"enum=mcp,enum=models,enum=hooks,enum=lsp,enum=agents,enum=tasks,enum=skills" jsonschema_description:"Which entries. Required for list. For describe, a kind other than mcp answers that kind's operations and fields."`
```



**Find**（恰好出现一次）：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	Name  string `json:"name" jsonschema_description:"The server's name as forebrain_manage (action list) shows it; for mcp_add, the name to give it"`
```

**Replace with**：

```go
	Name  string `json:"name" jsonschema_description:"The entry's name as forebrain_manage (action list) shows it; for an add, the name to give it"`
```



**Find**（恰好出现一次）：

```go
	RequestTimeout *float64          `json:"request_timeout,omitempty" jsonschema_description:"Seconds one tool call against the server may take"`
```

**Replace with**：

```go
	RequestTimeout *float64          `json:"request_timeout,omitempty" jsonschema_description:"Seconds one tool call against the server may take"`
	// Skill is the one spec this build's other kinds take: what a skill
	// install names. An operation that takes no spec refuses one.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
```



`manageRead` 按 `kind` 分派，并在不带 `kind` 的说明里列出其它类别：

**Find**（恰好出现一次）：

```go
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
```

**Replace with**：

```go
func manageRead(ctx context.Context, in ManageReadInput, admin ManageAdmin, kinds KindAdmin) (string, error) {
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	switch strings.ToLower(strings.TrimSpace(in.Action)) {
	case "list":
		if kind == "" {
			return "", fmt.Errorf("list needs a kind: %s", kindNames())
		}
		if kind == KindMCP {
			entries, err := admin.MCPList(ctx)
			if err != nil {
				return "", err
			}
			return settingsJSON(map[string]any{"mcp_servers": entries})
		}
		return manageKindList(ctx, kind, kinds)
	case "describe":
		if kind != "" && kind != KindMCP {
			described, err := manageKindDescribe(kind)
			if err != nil {
				return "", err
			}
			return settingsJSON(described)
		}
		return settingsJSON(map[string]any{
```



**Find**（恰好出现一次）：

```go
				{"field": "startup_timeout, request_timeout", "means": "seconds"},
			},
		})
```

**Replace with**：

```go
				{"field": "startup_timeout, request_timeout", "means": "seconds"},
			},
			"other_kinds": kindSummaries,
		})
```



`manageWrite` 先看 `op` 属于哪一类；不属于任何一类的才交给 499 的 MCP 路径：

**Find**（恰好出现一次）：

```go
func manageWrite(ctx context.Context, in ManageWriteInput, admin ManageAdmin, st *tool.State, dir string, fullAccess func(string) bool) (string, error) {
	op, err := manageOperationOf(in)
```

**Replace with**：

```go
func manageWrite(ctx context.Context, in ManageWriteInput, admin ManageAdmin, kinds KindAdmin, st *tool.State, dir string, fullAccess func(string) bool) (string, error) {
	// An operation of another kind takes its own path, on the same card.
	if kind, ok := kindOps[strings.ToLower(strings.TrimSpace(in.Op))]; ok {
		return manageKindWrite(ctx, in, kind, kinds, st, fullAccess)
	}
	op, err := manageOperationOf(in)
```



**Find**（恰好出现一次）：

```go
		return op, fmt.Errorf("op must be one of %s, %s, %s, %s — not %q",
			ManageOpAdd, ManageOpUpdate, ManageOpRemove, ManageOpTest, in.Op)
```

**Replace with**：

```go
		return op, fmt.Errorf("op must be one of %s, %s, %s, %s, or an operation of another kind (%s) — not %q",
			ManageOpAdd, ManageOpUpdate, ManageOpRemove, ManageOpTest, kindNames(), in.Op)
```



MCP 的两张卡片从此也从同一张表取标题：

**Find**（恰好出现一次）：

```go
	payload := map[string]any{"changes": changes, "justification": manageEffect}
```

**Replace with**：

```go
	payload := map[string]any{"changes": changes, "justification": manageEffect, "title": kindTitle[KindMCP]}
```



**Find**（恰好出现一次）：

```go
		"justification": manageTestEffect,
	}
```

**Replace with**：

```go
		"justification": manageTestEffect,
		"title":         kindTitle[KindMCP],
	}
```



注册函数多接两个参数——这个会话的语言服务器控制和技能服务——并把它们和端口一起交给读写两个处理函数：

**Find**（恰好出现一次）：

```go
func RegisterManageTools(a tool.ToolAdder, st *tool.State, admin ManageAdmin, dir string, fullAccess func(string) bool) error {
```

**Replace with**：

```go
func RegisterManageTools(a tool.ToolAdder, st *tool.State, admin ManageAdmin, lsp tool.CodeIntelControl, skills *skill.Service, dir string, fullAccess func(string) bool) error {
```



**Find**（恰好出现一次）：

```go
	if admin == nil {
		return nil
	}
	read, err := llm.NewTool(manageToolName, manageToolDescription, func(ctx context.Context, in ManageReadInput) (string, error) {
```

**Replace with**：

```go
	if admin == nil {
		return nil
	}
	// The kinds the conversation itself owns are answered beside the
	// port's: its language servers and its skills (manage_kinds.go).
	kinds := kindAdmins{env: admin, lsp: lspKindAdmin{ctl: lsp}, skill: skillKindAdmin{svc: skills}}
	read, err := llm.NewTool(manageToolName, manageToolDescription, func(ctx context.Context, in ManageReadInput) (string, error) {
```



**Find**（恰好出现一次）：

```go
		return manageRead(ctx, in, admin)
```

**Replace with**：

```go
		return manageRead(ctx, in, admin, kinds)
```



**Find**（恰好出现一次）：

```go
		return manageWrite(ctx, in, admin, st, dir, fullAccess)
```

**Replace with**：

```go
		return manageWrite(ctx, in, admin, kinds, st, dir, fullAccess)
```



此时这个包还编译不过：`Runner.Load` 仍在用旧的参数调用注册函数。下一步修。

### Step 4: 接进会话

`pkg/run/runner.go`：

**Find**（恰好出现一次）：

```go
	// The MCP servers ride the same kind of port and the same gate (plan 499).
	// A stdio server would run from the conversation's own directory.
```

**Replace with**：

```go
	// The MCP servers ride the same kind of port and the same gate (plan 499);
	// a stdio server would run from the conversation's own directory. The
	// language servers and the skills are the conversation's own (plan 501).
```



**Find**（恰好出现一次）：

```go
		_ = RegisterManageTools(a, r.tools, r.Deps.Manage, manageWorkDir(r.Deps), r.fullAccessEnabled)
```

**Replace with**：

```go
		_ = RegisterManageTools(a, r.tools, r.Deps.Manage, r.Deps.CodeIntelControl, svc, manageWorkDir(r.Deps), r.fullAccessEnabled)
```



**Verify**：

```bash
gofmt -l pkg/run pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run ./pkg/process
```

- `gofmt -l` 无输出；`go build` exit 0。

### Step 5: 改 499 的测试，并加上类别的测试

499 的测试替身需要回答新增的三个端口方法，两处调用需要带上 `kind` 和新参数：

`pkg/run/manage_tools_test.go`：

**Find**（恰好出现一次）：

```go
	exec, err := read.Execute(context.Background(), `{"action":"list"}`)
```

**Replace with**：

```go
	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"mcp"}`)
```



**Find**（恰好出现一次）：

```go
	exec, err = read.Execute(context.Background(), `{"action":"describe"}`)
```

**Replace with**：

```go
	exec, err = read.Execute(context.Background(), `{"action":"describe","kind":"mcp"}`)
```



**Find**（恰好出现一次）：

```go
// registerManageToolsForTest registers both tools over the fake port, with
```

**Replace with**：

```go
// The kinds beyond MCP servers are answered elsewhere; the fake refuses them
// by name, so a test that reaches them through the port by mistake says so.
func (f *manageAdminFake) ListKind(_ context.Context, kind string) (map[string]any, error) {
	return nil, errors.New("the fake knows no kind named " + kind)
}

func (f *manageAdminFake) PlanKind(_ context.Context, op KindOperation) (KindPlan, error) {
	return KindPlan{}, errors.New("the fake cannot plan " + op.Op)
}

func (f *manageAdminFake) ApplyKind(_ context.Context, op KindOperation) (KindOutcome, error) {
	return KindOutcome{}, errors.New("the fake cannot apply " + op.Op)
}

// registerManageToolsForTest registers both tools over the fake port, with
```



**Find**（恰好出现一次）：

```go
	if err := RegisterManageTools(collector, st, admin, "/project/dir", fullAccess); err != nil {
```

**Replace with**：

```go
	if err := RegisterManageTools(collector, st, admin, nil, nil, "/project/dir", fullAccess); err != nil {
```



再新建类别的测试：

<!-- BEGIN FILE: pkg/run/manage_kinds_test.go -->
```go
package run

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forebrain-harness/forebrain-harness/pkg/event"
	"github.com/forebrain-harness/forebrain-harness/pkg/llm"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// lspControlFake is the /lsp panel's control with none of the runtime behind
// it: the servers it reports, the switches that were flipped, and what was
// asked of it.
type lspControlFake struct {
	servers  []event.LSPServerStatus
	enabled  map[string]bool
	restarts []string
}

var _ tool.CodeIntelControl = (*lspControlFake)(nil)

func (f *lspControlFake) Snapshot() event.LSPSnapshot {
	servers := append([]event.LSPServerStatus(nil), f.servers...)
	for i := range servers {
		servers[i].Enabled = f.enabled[servers[i].ID]
	}
	return event.LSPSnapshot{Servers: servers}
}

func (f *lspControlFake) Subscribe(func(event.LSPSnapshot)) func() { return func() {} }

func (f *lspControlFake) SetEnabled(serverID string, enabled bool) error {
	f.enabled[serverID] = enabled
	return nil
}

func (f *lspControlFake) Restart(serverID string) error {
	f.restarts = append(f.restarts, serverID)
	return nil
}

func (f *lspControlFake) Install(context.Context, string, func(string)) error {
	return errors.New("install is not part of this test")
}

func (f *lspControlFake) SetRecommendationListener(func(context.Context, event.LSPRecommendation)) {}
func (f *lspControlFake) DecideRecommendation(string, event.LSPRecommendationChoice) error {
	return nil
}
func (f *lspControlFake) ResetRecommendations() error { return nil }

func lspControlForTest() *lspControlFake {
	return &lspControlFake{
		servers: []event.LSPServerStatus{
			{ID: "gopls", DisplayName: "Go language server", Languages: []string{"go"}},
			{ID: "pyright", DisplayName: "Python", Languages: []string{"python"}, State: event.LSPStateNotInstalled},
		},
		enabled: map[string]bool{"gopls": true},
	}
}

// skillServiceForTest is a skill service over a temporary home that holds two
// shared skills, both on.
func skillServiceForTest(t *testing.T) *skill.Service {
	t.Helper()
	home := t.TempDir()
	for name, description := range map[string]string{"alpha": "The alpha skill, for a test.", "beta": "The beta skill."} {
		dir := filepath.Join(home, "skills", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: \"" + description + "\"\n---\n\n# " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return skill.NewServiceForWorkspace(home, filepath.Join(home, "workspace"))
}

func skillEnabledForTest(t *testing.T, svc *skill.Service, name string) bool {
	t.Helper()
	entries, err := svc.Discover()
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	for _, entry := range entries {
		if entry.Name == name && len(entry.ShadowedBy) == 0 {
			return entry.Enabled
		}
	}
	t.Fatalf("skill %q is not installed", name)
	return false
}

// registerKindToolsForTest registers both tools over the two kinds the
// conversation owns, with the hook and the full-access predicate a test chooses.
func registerKindToolsForTest(t *testing.T, ctl tool.CodeIntelControl, svc *skill.Service, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool, *tool.State) {
	t.Helper()
	st := tool.NewState()
	if hook != nil {
		st.SetActionHook(hook)
	}
	collector := &toolCollector{}
	if err := RegisterManageTools(collector, st, &manageAdminFake{}, ctl, svc, "/project/dir", fullAccess); err != nil {
		t.Fatalf("RegisterManageTools: %v", err)
	}
	return collector.byName(manageToolName), collector.byName(manageWriteToolName), st
}

func kindListedForTest(t *testing.T, body string, key string) []map[string]any {
	t.Helper()
	var listed map[string][]map[string]any
	if err := json.Unmarshal([]byte(body), &listed); err != nil {
		t.Fatalf("result is not JSON: %s", body)
	}
	return listed[key]
}

// The read lists a kind's entries the way the model needs them, and describes
// what a change to it may name. A kind this build does not manage, and no
// kind at all, are refused by name.
func TestManageReadListsLanguageServersAndSkills(t *testing.T) {
	read, _, _ := registerKindToolsForTest(t, lspControlForTest(), skillServiceForTest(t), nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"lsp"}`)
	if err != nil {
		t.Fatalf("list lsp: %v", err)
	}
	servers := kindListedForTest(t, exec.Result.(string), "language_servers")
	if len(servers) != 2 || servers[0]["id"] != "gopls" || servers[0]["enabled"] != true || servers[0]["state"] != "" ||
		servers[1]["id"] != "pyright" || servers[1]["enabled"] != false || servers[1]["state"] != "not_installed" ||
		servers[1]["languages"].([]any)[0] != "python" {
		t.Fatalf("language servers = %v", servers)
	}

	exec, err = read.Execute(context.Background(), `{"action":"list","kind":"skills"}`)
	if err != nil {
		t.Fatalf("list skills: %v", err)
	}
	var listed struct {
		Skills []map[string]any `json:"skills"`
	}
	if err := json.Unmarshal([]byte(exec.Result.(string)), &listed); err != nil {
		t.Fatalf("skills result is not JSON: %s", exec.Result)
	}
	seen := map[string]bool{}
	for _, entry := range listed.Skills {
		seen[entry["name"].(string)] = entry["enabled"] == true && entry["origin"] == "shared"
	}
	if !seen["alpha"] || !seen["beta"] {
		t.Fatalf("skills = %s, want alpha and beta on and shared", exec.Result)
	}

	for kind, args := range map[string]string{
		"lsp":    `{"action":"describe","kind":"lsp"}`,
		"skills": `{"action":"describe","kind":"skills"}`,
	} {
		exec, err = read.Execute(context.Background(), args)
		if err != nil {
			t.Fatalf("describe %s: %v", kind, err)
		}
		body := exec.Result.(string)
		if !strings.Contains(body, `"kind":"`+kind+`"`) {
			t.Fatalf("describe %s does not name the kind:\n%s", kind, body)
		}
	}
	exec, err = read.Execute(context.Background(), `{"action":"describe","kind":"skills"}`)
	if err != nil || !strings.Contains(exec.Result.(string), "skill.source") {
		t.Fatalf("describe skills does not name its fields: %v %s", err, exec.Result)
	}

	exec, err = read.Execute(context.Background(), `{"action":"describe"}`)
	if err != nil || !strings.Contains(exec.Result.(string), "lsp") || !strings.Contains(exec.Result.(string), "skills") {
		t.Fatalf("describe without a kind does not name the other kinds: %v %s", err, exec.Result)
	}
	for name, tc := range map[string]struct{ args, words string }{
		"no kind":        {`{"action":"list"}`, "list needs a kind"},
		"another kind":   {`{"action":"list","kind":"models"}`, "no kind named"},
		"mcp is a kind":  {`{"action":"describe","kind":"tasks"}`, "no kind named"},
		"no such action": {`{"action":"toggle"}`, "action must be list or describe"},
	} {
		if _, err := read.Execute(context.Background(), tc.args); err == nil || !strings.Contains(err.Error(), tc.words) {
			t.Fatalf("%s: the read must be refused with %q, got %v", name, tc.words, err)
		}
	}
}

// The approval is the tool's substance for every kind: it carries the engine's
// line for the change, the sentence about when it takes effect, and a title
// that names the kind. Approving it flips exactly that switch.
func TestLSPEnableAsksThenFlipsTheSwitch(t *testing.T) {
	ctl := &lspControlFake{
		servers: []event.LSPServerStatus{{ID: "pyright", DisplayName: "Python", Languages: []string{"python"}}},
		enabled: map[string]bool{},
	}
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, ctl, nil, hook.hook, nil)
	arguments := `{"op":"lsp_enable","name":"pyright"}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if rae.ActionKind != manageWriteToolName || rae.ToolName != manageWriteToolName || hook.kind != manageWriteToolName {
		t.Fatalf("gate = %+v, hook kind %q, want one forebrain_manage_write gate", rae, hook.kind)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	if len(changes) != 1 || changes[0].Path != "lsp:pyright enabled" || changes[0].Before != false || changes[0].After != true {
		t.Fatalf("the approval lists %+v, want pyright moving from off to on", changes)
	}
	if got := stringFromTestAny(hook.last["justification"]); got != lspEnableEffect {
		t.Fatalf("the question does not say when the change takes effect: %v", got)
	}
	if got := stringFromTestAny(hook.last["title"]); got != "Language server change" {
		t.Fatalf("the question's title = %q, want the kind's", got)
	}
	if ctl.enabled["pyright"] {
		t.Fatal("asking flipped the switch")
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	var result struct {
		Saved  bool           `json:"saved"`
		Effect string         `json:"effect"`
		Entry  map[string]any `json:"entry"`
	}
	if err := json.Unmarshal([]byte(exec.Result.(string)), &result); err != nil {
		t.Fatalf("result is not JSON: %s", exec.Result)
	}
	if !result.Saved || result.Effect != lspEnableEffect || result.Entry["enabled"] != true || result.Entry["id"] != "pyright" {
		t.Fatalf("result = %s, want the switch on and the sentence about when it applies", exec.Result)
	}
	if hook.called() != 1 || !ctl.enabled["pyright"] {
		t.Fatalf("asked %d times, pyright on = %v; want one question and the switch flipped", hook.called(), ctl.enabled["pyright"])
	}
}

// Turning a server off and restarting one are each asked about with their own
// sentence: one stops instances now, the other stores nothing.
func TestLSPDisableAndRestartSayWhatTheyDo(t *testing.T) {
	ctl := lspControlForTest()
	var last map[string]any
	asking := func(_ context.Context, _ string, payload any) (string, bool, error) {
		last, _ = payload.(map[string]any)
		return "action-lsp", true, nil
	}
	_, write, _ := registerKindToolsForTest(t, ctl, nil, asking, nil)
	askAndAnswer := func(arguments string) string {
		var rae *tool.RequiresActionError
		if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
			t.Fatalf("%s: err = %v, want the approval gate", arguments, err)
		}
		exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
		if err != nil {
			t.Fatalf("approved replay of %s: %v", arguments, err)
		}
		return exec.Result.(string)
	}
	result := askAndAnswer(`{"op":"lsp_disable","name":"gopls"}`)
	if changes, _ := last["changes"].([]SettingsChange); len(changes) != 1 || changes[0].Before != true || changes[0].After != false {
		t.Fatalf("the approval lists %+v, want gopls moving from on to off", last["changes"])
	}
	if !strings.Contains(result, lspDisableEffect) || ctl.enabled["gopls"] {
		t.Fatalf("disable result = %s, gopls on = %v", result, ctl.enabled["gopls"])
	}

	ctl = lspControlForTest()
	_, write, _ = registerKindToolsForTest(t, ctl, nil, asking, nil)
	result = askAndAnswer(`{"op":"lsp_restart","name":"gopls"}`)
	changes, _ := last["changes"].([]SettingsChange)
	if len(changes) != 1 || changes[0].Path != "lsp:gopls" || changes[0].After != "restart in this project now" ||
		stringFromTestAny(last["justification"]) != lspRestartEffect {
		t.Fatalf("the approval = %v, want one line that says what restarts and that nothing is stored", last)
	}
	if len(ctl.restarts) != 1 || ctl.restarts[0] != "gopls" || !ctl.enabled["gopls"] {
		t.Fatalf("restarts = %v, gopls on = %v; want one restart and the switch untouched", ctl.restarts, ctl.enabled["gopls"])
	}
	if !strings.Contains(result, "Nothing is stored") {
		t.Fatalf("restart result does not say that nothing was stored:\n%s", result)
	}
}

// A change that would change nothing asks nothing, and an operation that
// cannot be made is refused before anyone is asked.
func TestLSPChangeAsksNothingWhenThereIsNothingToAsk(t *testing.T) {
	ctl := lspControlForTest()
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, ctl, nil, hook.hook, nil)

	exec, err := write.Execute(context.Background(), `{"op":"lsp_enable","name":"gopls"}`)
	if err != nil || !strings.Contains(exec.Result.(string), `Nothing to change: language server "gopls" already holds that configuration`) {
		t.Fatalf("enabling a server that is on must change nothing, got %v %s", err, exec.Result)
	}
	for name, arguments := range map[string]string{
		"an unknown server":       `{"op":"lsp_enable","name":"rust-analyzer"}`,
		"a restart of an off one": `{"op":"lsp_restart","name":"pyright"}`,
		"no name":                 `{"op":"lsp_disable"}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if _, err := write.Execute(context.Background(), `{"op":"lsp_restart","name":"pyright"}`); err == nil || !strings.Contains(err.Error(), "is off; turn it on first") {
		t.Fatalf("restarting an off server must say why not, got %v", err)
	}
	if hook.called() != 0 || len(ctl.restarts) != 0 || !ctl.enabled["gopls"] || ctl.enabled["pyright"] {
		t.Fatalf("asked %d times, restarts %v, switches %v; want nothing asked, nothing done", hook.called(), ctl.restarts, ctl.enabled)
	}
}

// A conversation with no language-server runtime has no language servers to
// change: the read and the write both say so, and nothing is asked.
func TestLSPKindIsUnavailableWithoutARuntime(t *testing.T) {
	hook := &approvalRaisingHook{}
	read, write, _ := registerKindToolsForTest(t, nil, nil, hook.hook, nil)

	if _, err := read.Execute(context.Background(), `{"action":"list","kind":"lsp"}`); err == nil || !strings.Contains(err.Error(), "unavailable in this conversation") {
		t.Fatalf("the read must say the kind is unavailable, got %v", err)
	}
	if _, err := write.Execute(context.Background(), `{"op":"lsp_enable","name":"gopls"}`); err == nil || !strings.Contains(err.Error(), "unavailable in this conversation") {
		t.Fatalf("the write must say the kind is unavailable, got %v", err)
	}
	if hook.called() != 0 {
		t.Fatalf("the hook was asked %d times; want none", hook.called())
	}
}

// Turning one skill on or off asks first, then writes the whole enabled set
// again with that one skill moved — and leaves every other skill as it was.
func TestSkillToggleAsksThenRewritesTheEnabledSet(t *testing.T) {
	svc := skillServiceForTest(t)
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, nil, svc, hook.hook, nil)
	arguments := `{"op":"skill_disable","name":"alpha"}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	if len(changes) != 1 || changes[0].Path != "skill:alpha enabled" || changes[0].Before != true || changes[0].After != false {
		t.Fatalf("the approval lists %+v, want alpha moving from on to off", changes)
	}
	if stringFromTestAny(hook.last["justification"]) != skillEffect || stringFromTestAny(hook.last["title"]) != "Skill change" {
		t.Fatalf("the question does not carry the skill's sentence and title: %v", hook.last)
	}
	if !skillEnabledForTest(t, svc, "alpha") {
		t.Fatal("asking turned the skill off")
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if !strings.Contains(exec.Result.(string), skillEffect) || !strings.Contains(exec.Result.(string), `"enabled":false`) {
		t.Fatalf("result does not report the skill off and when it applies:\n%s", exec.Result)
	}
	if skillEnabledForTest(t, svc, "alpha") || !skillEnabledForTest(t, svc, "beta") {
		t.Fatal("after the approved toggle alpha must be off and beta still on")
	}
	if hook.called() != 1 {
		t.Fatalf("the hook was asked %d times; the replay must not ask again", hook.called())
	}

	// And back on, the same way.
	_, err = write.Execute(context.Background(), `{"op":"skill_enable","name":"alpha"}`)
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if _, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), `{"op":"skill_enable","name":"alpha"}`); err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if !skillEnabledForTest(t, svc, "alpha") || !skillEnabledForTest(t, svc, "beta") {
		t.Fatal("after the second approved toggle alpha and beta must both be on")
	}
}

// A skill that is already in the asked-for state asks nothing; one that is
// not installed is refused by name.
func TestSkillToggleAsksNothingWhenThereIsNothingToAsk(t *testing.T) {
	svc := skillServiceForTest(t)
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, nil, svc, hook.hook, nil)

	exec, err := write.Execute(context.Background(), `{"op":"skill_enable","name":"beta"}`)
	if err != nil || !strings.Contains(exec.Result.(string), `Nothing to change: skill "beta" already holds that configuration`) {
		t.Fatalf("enabling a skill that is on must change nothing, got %v %s", err, exec.Result)
	}
	if _, err := write.Execute(context.Background(), `{"op":"skill_disable","name":"never-installed"}`); err == nil ||
		!strings.Contains(err.Error(), "no skill named \"never-installed\" is installed") {
		t.Fatalf("a skill that is not installed must be refused by name, got %v", err)
	}
	if hook.called() != 0 || !skillEnabledForTest(t, svc, "alpha") || !skillEnabledForTest(t, svc, "beta") {
		t.Fatalf("asked %d times; want nothing asked and both skills still on", hook.called())
	}
}

// An install is settled before it is asked about: the card names the source
// as it is reached and who may use the skill, nothing is fetched until the
// user approves, and a source or a scope that cannot be used is refused.
func TestSkillInstallIsPlannedBeforeItIsAskedAbout(t *testing.T) {
	svc := skillServiceForTest(t)
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, nil, svc, hook.hook, nil)

	_, err := write.Execute(context.Background(), `{"op":"skill_install","skill":{"source":"owner/repo"}}`)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	changes, _ := hook.last["changes"].([]SettingsChange)
	want := "install every skill it holds from https://github.com/owner/repo (for every conversation of this install)"
	if len(changes) != 1 || changes[0].Path != "skill" || changes[0].After != want || changes[0].Before != nil {
		t.Fatalf("the approval lists %+v, want one line naming the source", changes)
	}
	if stringFromTestAny(hook.last["justification"]) != skillEffect || stringFromTestAny(hook.last["title"]) != "Skill change" {
		t.Fatalf("the question does not carry the skill's sentence and title: %v", hook.last)
	}

	// A project scope needs a project, and then the card says so.
	if _, err := write.Execute(context.Background(), `{"op":"skill_install","skill":{"source":"owner/repo","scope":"project"}}`); err == nil ||
		!strings.Contains(err.Error(), "this conversation has no project") {
		t.Fatalf("a project install without a project must be refused before anything is asked, got %v", err)
	}
	svc.ProjectRoot = t.TempDir()
	if _, err := write.Execute(context.Background(), `{"op":"skill_install","name":"one","skill":{"source":"https://git.example.invalid/x/y.git","scope":"project"}}`); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if changes, _ := hook.last["changes"].([]SettingsChange); len(changes) != 1 || changes[0].After !=
		"install its skill one from https://git.example.invalid/x/y.git (for this project only)" {
		t.Fatalf("the approval lists %+v, want the one skill from the git URL for this project", changes)
	}
	if hook.called() != 2 {
		t.Fatalf("the hook was asked %d times, want 2: one per install that can be made", hook.called())
	}
}

// Arguments that name no change are the call's error, settled before anything
// is read or anyone is asked.
func TestKindOperationRefusesWhatItCannotName(t *testing.T) {
	svc := skillServiceForTest(t)
	hook := &approvalRaisingHook{}
	_, write, _ := registerKindToolsForTest(t, lspControlForTest(), svc, hook.hook, nil)
	for name, arguments := range map[string]string{
		"a toggle with no name":        `{"op":"skill_enable"}`,
		"a toggle with a spec":         `{"op":"skill_disable","name":"alpha","skill":{"source":"owner/repo"}}`,
		"an install with no source":    `{"op":"skill_install","skill":{"scope":"shared"}}`,
		"an install with no spec":      `{"op":"skill_install","name":"one"}`,
		"an install with a bad scope":  `{"op":"skill_install","skill":{"source":"owner/repo","scope":"team"}}`,
		"an install from nothing":      `{"op":"skill_install","skill":{"source":"just-a-word"}}`,
		"an install of three parts":    `{"op":"skill_install","skill":{"source":"a/b/c"}}`,
		"an operation of no kind":      `{"op":"lsp_install","name":"gopls"}`,
		"an operation of another kind": `{"op":"model_add","name":"x"}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if hook.called() != 0 || !skillEnabledForTest(t, svc, "alpha") {
		t.Fatalf("asked %d times; an argument error is settled before anyone is asked", hook.called())
	}
}

// A change nobody approved is not made, and full access — which asks nothing —
// makes it without a question.
func TestKindWriteWritesNothingWithoutAnApprovalAndProceedsUnderFullAccess(t *testing.T) {
	arguments := `{"op":"lsp_disable","name":"gopls"}`

	ctl := lspControlForTest()
	_, write, _ := registerKindToolsForTest(t, ctl, nil, nil, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "approval") {
		t.Fatalf("a session with no one to ask must refuse, got %v", err)
	}
	answered := &settingsAnsweredHook{}
	ctl = lspControlForTest()
	_, write, _ = registerKindToolsForTest(t, ctl, nil, answered.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil || !strings.Contains(err.Error(), "none was asked") {
		t.Fatalf("a question that was not answered must refuse, got %v", err)
	}
	ctl = lspControlForTest()
	_, write, _ = registerKindToolsForTest(t, ctl, nil, settingsDenyingHook{}.hook, nil)
	if _, err := write.Execute(context.Background(), arguments); err == nil {
		t.Fatal("a denied call must come back as denied")
	}
	if !ctl.enabled["gopls"] || answered.asked != 1 {
		t.Fatalf("gopls on = %v, asked %d times; want the switch untouched and one question", ctl.enabled["gopls"], answered.asked)
	}

	fullAccess := func(string) bool { return true }
	asked := 0
	proceed := func(context.Context, string, any) (string, bool, error) {
		asked++
		return "", false, nil // what actionHook answers under full access
	}
	ctl = lspControlForTest()
	_, write, _ = registerKindToolsForTest(t, ctl, nil, proceed, fullAccess)
	if _, err := write.Execute(context.Background(), arguments); err != nil {
		t.Fatalf("full access: %v", err)
	}
	if asked != 1 || ctl.enabled["gopls"] {
		t.Fatalf("full access: asked %d times, gopls on = %v; want the change made without a question", asked, ctl.enabled["gopls"])
	}
}

// The list keeps a skill's description short: a list is for finding the name.
func TestSkillListClipsALongDescription(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "skills", "wordy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("描写", 200)
	body := "---\nname: wordy\ndescription: \"" + long + "\"\n---\n\n# wordy\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := (skillKindAdmin{svc: skill.NewServiceForWorkspace(home, filepath.Join(home, "workspace"))}).ListKind(context.Background(), KindSkills)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	shown, _ := entries["skills"].([]map[string]any)
	var wordy map[string]any
	for _, entry := range shown {
		if entry["name"] == "wordy" {
			wordy = entry
		}
	}
	if wordy == nil {
		t.Fatalf("the skill that was written is not listed: %v", entries["skills"])
	}
	description := []rune(wordy["description"].(string))
	if len(description) != skillDescriptionLimit+1 || description[len(description)-1] != '…' {
		t.Fatalf("description is %d runes, want %d and an ellipsis", len(description), skillDescriptionLimit+1)
	}
}
```
<!-- END FILE: pkg/run/manage_kinds_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManageReadLists|TestLSP|TestSkillToggle|TestSkillInstall|TestSkillList|TestKind' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestManageTool|TestManageWrite|TestManageTry|TestManageWorkDir'
```

- 第一条 11 条 `--- PASS`，最后一行 `ok`。
- 第二条 `ok`：499 的 14 条 MCP 测试一行断言未改。

### Step 6: 终端上的措辞

标题不再只说 MCP——这个工具现在改的是好几样东西：

`pkg/tui/overlays.go`：

**Find**（恰好出现一次）：

```go
	"forebrain_manage":         fixed("Read the MCP server configuration?"),
```

**Replace with**：

```go
	"forebrain_manage":         fixed("Read this configuration?"),
```



**Find**（恰好出现一次）：

```go
	"forebrain_manage_write":   fixed("Change these MCP servers?"),
```

**Replace with**：

```go
	"forebrain_manage_write":   fixed("Make these configuration changes?"),
```



面板的标题改为读载荷里的 `title`；没有标题的载荷（设置工具，或更早的引擎）各得各的默认值：

**Find**（恰好出现一次）：

```go
// settingsChangeHeader is the title of the panel a configuration change
// draws: the settings and the MCP servers each name what is changing.
func settingsChangeHeader(req turn.ToolApprovalRequest) string {
	if strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "forebrain_manage_write") {
		return "MCP server change"
	}
	return "Settings change"
}
```

**Replace with**：

```go
// settingsChangeHeader is the title of the panel a configuration change
// draws. A management change names what is changing in its payload; a settings
// change and an older engine that sent no title get the generic one.
func settingsChangeHeader(req turn.ToolApprovalRequest) string {
	if title := approvalTitleField(req, "title"); title != "" {
		return title
	}
	if isManageChange(req) {
		return "Configuration change"
	}
	return "Settings change"
}

// isManageChange reports the gate an MCP server or another managed entry's
// change rides.
func isManageChange(req turn.ToolApprovalRequest) bool {
	return strings.EqualFold(strings.TrimSpace(approvalToolName(req)), "forebrain_manage_write")
}

// approvalTitleField is one string field of the payload a tool sent with its
// question, or "" when it sent none.
func approvalTitleField(req turn.ToolApprovalRequest, key string) string {
	raw := strings.TrimSpace(req.ToolInputJSON)
	if raw == "" {
		return ""
	}
	var input map[string]any
	if json.Unmarshal([]byte(raw), &input) != nil {
		return ""
	}
	if value, ok := input[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}
```



499 的卡片测试补上标题，并把写入的问法换成新的：

`pkg/tui/overlays_test.go`：

**Find**（恰好出现一次）：

```go
		ToolInputJSON: `{"changes":[{"path":"mcp:web-search-prime transport","before":null,"after":"streamable_http"},` +
```

**Replace with**：

```go
		ToolInputJSON: `{"title":"MCP server change","changes":[{"path":"mcp:web-search-prime transport","before":null,"after":"streamable_http"},` +
```



**Find**（恰好出现一次）：

```go
	if got := approvalTitle(req); got != "Change these MCP servers?" {
```

**Replace with**：

```go
	if got := approvalTitle(req); got != "Make these configuration changes?" {
```



再加一条：其它类别的变更从载荷里取标题和“何时生效”那一句。

**Find**（恰好出现一次）：

```go
// Every tool the engine registers can park a call on an approval — by
```

**Replace with**：

```go
// A change to another managed entry names what is changing in its payload:
// the title is the engine's, and a payload that carries none gets the generic
// one (plan 501).
func TestKindChangeApprovalTakesItsTitleFromThePayload(t *testing.T) {
	named := turn.ToolApprovalRequest{
		ToolName: "forebrain_manage_write", PermissionToolName: "forebrain_manage_write",
		ToolInputJSON: `{"title":"Language server change","changes":[{"path":"lsp:gopls enabled","before":false,"after":true}],` +
			`"justification":"It starts with the next edit in this project; the lsp tool appears in new sessions."}`,
	}
	if !isSettingsChangeApproval(named) {
		t.Fatal("a language server change is not recognised as a configuration change")
	}
	if got := settingsChangeHeader(named); got != "Language server change" {
		t.Fatalf("header = %q, want the payload's title", got)
	}
	if want := []string{"lsp:gopls enabled: false → true"}; !slices.Equal(approvalSettingsChangeLines(named), want) {
		t.Fatalf("lines = %q, want %q", approvalSettingsChangeLines(named), want)
	}
	if got := settingsChangeEffect(named); got != "It starts with the next edit in this project; the lsp tool appears in new sessions." {
		t.Fatalf("effect = %q, want the payload's sentence", got)
	}
	plain := turn.ToolApprovalRequest{
		ToolName: "forebrain_manage_write", PermissionToolName: "forebrain_manage_write", ToolInputJSON: `{"changes":[]}`,
	}
	if got := settingsChangeHeader(plain); got != "Configuration change" {
		t.Fatalf("a payload with no title must get the generic header, got %q", got)
	}
}

// Every tool the engine registers can park a call on an approval — by
```



**Verify**：

```bash
gofmt -l pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestManageChangeApproval|TestKindChangeApproval|TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- `gofmt -l` 无输出；第二条 3 条 `--- PASS`。

### Step 7: web 上的问法

`frontend/src/locales/index.ts`：

**Find**（恰好出现一次）：

```ts
  'chat.approvalManageQuestion': '要读取 MCP 服务器的配置吗？',
```

**Replace with**：

```ts
  'chat.approvalManageQuestion': '要读取这部分配置吗？',
```



**Find**（恰好出现一次）：

```ts
  'chat.approvalManageWriteQuestion': '要按这些改动修改 MCP 服务器吗？',
```

**Replace with**：

```ts
  'chat.approvalManageWriteQuestion': '要按这些改动修改配置吗？',
```



**Find**（恰好出现一次）：

```ts
  'chat.approvalManageQuestion': 'Read the MCP server configuration?',
```

**Replace with**：

```ts
  'chat.approvalManageQuestion': 'Read this configuration?',
```



**Find**（恰好出现一次）：

```ts
  'chat.approvalManageWriteQuestion': 'Change these MCP servers?',
```

**Replace with**：

```ts
  'chat.approvalManageWriteQuestion': 'Change the configuration as listed?',
```



`frontend/src/lib/approvalGates.test.ts`：

**Find**（恰好出现一次）：

```ts
    expect(approvalQuestion('builtin_tool', 'forebrain_manage', {})).toBe('要读取 MCP 服务器的配置吗？')
```

**Replace with**：

```ts
    expect(approvalQuestion('builtin_tool', 'forebrain_manage', {})).toBe('要读取这部分配置吗？')
```



**Find**（恰好出现一次）：

```ts
    expect(approvalQuestion('builtin_tool', 'forebrain_manage_write', {})).toBe('要按这些改动修改 MCP 服务器吗？')
```

**Replace with**：

```ts
    expect(approvalQuestion('builtin_tool', 'forebrain_manage_write', {})).toBe('要按这些改动修改配置吗？')
```



**Verify**：

```bash
cd frontend && npm run test -- approvalGates && npm run typecheck
```

- 全部通过，条数与 499 落地后相同；类型检查 exit 0。

### Step 8: VS Code 扩展上的问法

`editors/vscode/src/approvalText.ts`：

**Find**（恰好出现一次）：

```ts
  forebrain_manage: (_payload, l10n) => l10n.t('Forebrain wants to read its MCP server configuration'),
```

**Replace with**：

```ts
  forebrain_manage: (_payload, l10n) => l10n.t('Forebrain wants to read its configuration'),
```



**Find**（恰好出现一次）：

```ts
  forebrain_manage_write: (_payload, l10n) => l10n.t('Forebrain wants to change these MCP servers'),
```

**Replace with**：

```ts
  forebrain_manage_write: (_payload, l10n) => l10n.t('Forebrain wants to change its configuration'),
```



`editors/vscode/l10n/bundle.l10n.zh-cn.json`：

**Find**（恰好出现一次）：

```json
  "Forebrain wants to change these MCP servers": "Forebrain 要修改这些 MCP 服务器",
```

**Replace with**：

```json
  "Forebrain wants to change its configuration": "Forebrain 要修改配置",
```



**Find**（恰好出现一次）：

```json
  "Forebrain wants to read its MCP server configuration": "Forebrain 要读取 MCP 服务器的配置",
```

**Replace with**：

```json
  "Forebrain wants to read its configuration": "Forebrain 要读取配置",
```



**Verify**：

```bash
cd editors/vscode && npm test && npm run typecheck
```

- 两个命令都 exit 0。

### Step 9: 收尾验证

```bash
gofmt -l pkg/process pkg/run pkg/tui
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1 -run 'TestEveryBuiltInToolHasAnApprovalTitle|TestManageChangeApproval|TestKindChangeApproval|TestSettingsChangeApproval' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三条恰好 4 条 `--- PASS`。
- 第四、五条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做一次反证：在 `pkg/run/manage_kinds.go` 的 `manageKindWrite` 里把 `if tool.ApprovedActionIDFromContext(ctx) == "" {` 这一行（**`manageKindWrite` 函数里的那一个**）临时改成 `if false {`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestKindWriteWritesNothingWithoutAnApproval'
```

应当 `FAIL`，失败信息是 `a session with no one to ask must refuse`；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. 在一个有 Go 代码的项目里说“把 Python 的语言服务器打开”。模型先调 `forebrain_manage`（`kind: lsp`），再调 `forebrain_manage_write`；卡片上是 `lsp:pyright enabled: false → true` 和一句“下次编辑时启动，新会话里才有 lsp 工具”。批准之后下一次编辑开始有诊断。
2. 对一台开着的服务器说“重启一下 gopls”：卡片写明“现在就在这个项目里重启，不保存任何东西”，没有开关那一行。
3. 对一台关着的服务器说“重启”：被拒绝，并提示先打开；没有卡片。
4. 说“把 pdf 这个技能关掉”：卡片上是 `skill:pdf enabled: true → false`；批准之后本会话里它仍然可用，新会话里才消失——工具结果里写着这一句。
5. 说“从 owner/repo 装一个技能”：卡片上写明它会从 `https://github.com/owner/repo` 取、装给谁；批准之前没有任何网络访问。
6. `list` 不带 `kind`：被拒绝并列出可用的类别。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/run/manage_kinds.go pkg/process/manage_kinds.go pkg/process/manage_kinds_test.go pkg/run/manage_kinds_test.go` 依次是 623、62、36、547（逐字节照抄所以是精确值）
- [ ] `grep -c '^	KindAdmin$' pkg/run/manage_tools.go` 返回 `1`
- [ ] `grep -c 'kindTitle\[KindMCP\]' pkg/run/manage_tools.go` 返回 `2`
- [ ] `grep -c 'Change these MCP servers\|MCP server configuration' pkg/tui/overlays.go frontend/src/locales/index.ts editors/vscode/src/approvalText.ts editors/vscode/l10n/bundle.l10n.zh-cn.json` 四行都是 `0`
- [ ] `grep -c 'lsp_enable' pkg/run/manage_tools.go` 返回 `1`，`grep -c 'skill_install' pkg/run/manage_tools.go` 返回 `1`
- [ ] Step 5 的 11 条、Step 2 的 1 条新测试全部 PASS；499 的 14 条 MCP 测试在断言未改的前提下 PASS
- [ ] Step 9 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run pkg/tui` 无输出
- [ ] `go vet` 对六个包 exit 0
- [ ] `TestEveryBuiltInToolHasAnApprovalTitle` PASS
- [ ] 六个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `cd frontend && npm run test -- approvalGates && npm run typecheck` exit 0
- [ ] `cd editors/vscode && npm test && npm run typecheck` exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的第三或第四条返回 `0`：497 或 499 没有落地。不要试着把几份计划合起来做。
- 漂移检查的第一条不为空，而且列出的不是 497、499 自己创建的文件。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 5 之后 499 的任何一条 MCP 测试失败。**不要修改它们的断言**，上报失败的那一条和它的输出。
- `pkg/architecture` 报任何一条。`pkg/run/manage_kinds.go` 只允许引用 `pkg/run` 已经在引用的包；要加新的 import 就是在改架构，上报而不是硬加。
- 技能的测试读到了你机器上真实存在的技能。这是预期的——技能服务会看到跨工具共享的那一层——所以测试按名字找自己写下的那一个，不断言清单的长度。如果因此有测试失败，上报，不要去改技能服务的发现规则。
- 你想加 `lsp_install`、技能的 `workspace` 范围或技能更新；想在安装之前联网探测一个来源是否可用；想让某一类绕过确认卡片。这几件事都是本计划明确推迟或否决的。
- 你想动 `pkg/skill` 或 `pkg/lsp` 里的代码。本计划只调用它们导出的方法。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **加一类的固定动作**（后面四份计划各走一遍）：`pkg/run/manage_kinds.go` 里 `kindOps` 加操作、`kindWords`/`kindTitle`/`kindSummaries` 各加一行、`kindDescriptions`/`kindFields` 加说明、`KindOperation` 加一个入参结构字段；`pkg/run/manage_tools.go` 里 `Op` 的枚举加取值、入参结构加一个字段、`manageKindsRead`/`manageKindsWrite` 各改一句；`pkg/process` 里一个新的 `kindAdmin` 登记进 `kindAdmins`。三个界面不用动。
- **两类属于会话，四类属于安装**。`kindAdmins.admin` 是分界：语言服务器和技能走运行器自己的两个小实现，其余走端口。把一个属于会话的类别搬到引擎，会让它在项目会话里操作错对象。
- **卡片的标题在载荷里**。`title` 是工具从 `kindTitle` 取的；终端的 `settingsChangeHeader` 读它，读不到就按工具名给默认值。新增一类忘了加 `kindTitle`，卡片会写成 `Configuration change`——不致命，但读的人不知道在改什么。
- **“何时生效”每一类都不一样**，由 `PlanKind` 回答：语言服务器是“这个项目、下次编辑”，技能是“新会话”。不要在工具里写一句通用的。
- **技能的开关是整份集合**。切一个技能要把所有被发现且已启用的路径原样再写一遍。将来如果技能服务提供单个开关的方法，这里的循环可以换掉。
- **技能清单会带上跨工具那一层**（`~/.agents/skills` 等）。这是技能服务的发现规则，不是本计划的。
- **明确推迟的后续项**：
  1. 语言服务器的安装（需要在主机上跑包管理器）。
  2. 技能的 `workspace` 范围、`PullUpdate`。
  3. 终端卡片上给这些行配中文标签——与 497 的推迟项是同一件事。

## Implementation Status

（执行者完成后填写：提交哈希、Step 9 反证的两次结果、六个包加 `pkg/architecture` 的结果、`./...` 全量的结果、web 与 VS Code 两条命令的结果。）
