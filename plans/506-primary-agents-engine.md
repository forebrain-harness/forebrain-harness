# Plan 506: Primary-agent create, edit and delete move into the engine — the web routes call it, the tools will too

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划把主代理 CRUD 从网关下沉 `pkg/process/primary_agents.go`，是为内置工具铺路的引擎重构。owner 硬性要求「完全基于技能、禁止新增内置工具」，且不允许引擎改动；网关现有的 `/api/agents/primary` CRUD 已够用，重写后的 [495](495-forebrain-guide-skill.md) 直接经 API（或离线 `fb_config` agents section）操作主代理定义，无需下沉。本计划核实的现状（CRUD 在 `agents_api.go`、写入走 `UpdateRootSection`、切换已有 `process.SwitchAgent`）仍成立。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan depends on no other plan.** It changes `pkg/gateway/agents_api.go`,
> which no plan in flight touches, and calls only functions the repository has
> today. It lands before or after [497](497-settings-tools.md), [499](499-mcp-server-tools.md),
> [501](501-manage-kinds.md), [502](502-model-services.md), [503](503-hooks.md) and
> [505](505-task-tools.md) equally well.
>
> **Drift check (run first)**:
> `git diff --stat f0e9ae23..HEAD -- pkg/gateway/agents_api.go pkg/gateway/subagents_api.go`
> No output is expected. Output means one of the two files changed since this
> plan was written — run the signature checks in Step 0 and read "Current state"
> against the live code before proceeding; on a mismatch treat it as a STOP
> condition. An edit whose **Find** block does not occur exactly once is the
> same signal.
>
> **Do not widen this plan**: no change to what a write accepts, refuses or
> answers; no change to a test in `pkg/gateway`; no switch, no tools, no
> `.ts` file. The switch and the tools are the next plan.

## Status

- **Priority**: P1 — owner 2026-12-13 裁定：主代理做“列出 + 切换 + 增删改”；创建、修改、删除必须下沉到底层引擎，终端、VS Code 插件和 web 共享
- **Effort**: S
- **Risk**: LOW — 一次纯粹的搬家。行为由网关现成的 15 条测试钉住，一条都不改；新位置另有 6 条测试
- **Depends on**: 无
- **Blocks**: 主代理的工具（列出 + 切换 + 增删改）——那一份计划让三个界面都调这里下沉出来的函数
- **Category**: refactor
- **Planned at**: commit `f0e9ae23`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：用 `go test -overlay` 把本计划的三个文件叠到 `f0e9ae23` 的构建上，主检出零写入）：按组装后的这份文档回放：在 497、499、501、502、503、505 回放出的那棵树上，把 10 处 Find / Replace 和 2 个新文件原样抽出来依次落下去——每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；动到的 3 个文件与测试所用副本逐字节相同。本计划不依赖别的计划，所以**单独**验证过一遍：只把这 3 个文件叠加到 `f0e9ae23` 的构建上，`go vet` 对 `./pkg/gateway`、`./pkg/process` 无输出；`./pkg/gateway` **整包**通过，其中行为网 18 条（改动之前在 `f0e9ae23` 上也是 18 条全绿）；6 条新测试逐条 PASS。叠在那六份计划之上再跑一遍：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety`、`./pkg/state` 六个包全量通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到。`./pkg/architecture` 在 overlay 下读的是真实目录，它的 `ok` 说明不了本计划的文件；能说明问题的是另一件事：`primary_agents.go` 只引用 `pkg/process` 早已引用的两个包（`pkg/config`、`pkg/skill`），没有新的依赖边。反证做过：把 `DeletePrimaryAgent` 里的 `==` 改成 `!=`，引擎自己的测试和网关那条没改过的 `TestPrimaryAgentDeleteGuards` 同时变红，改回去两条都绿。干跑抓到并修掉了计划自身的三处毛病：两处是删掉或替换一整段之后多出来的空行（执行者照抄会过不了格式门禁），一处是一条测试给子代理定义塞了裸模型名 `gpt-5`——加载器本来就拒绝它，错在测试，不在代码。**没有跑的**：`./...` 全量；以及 Test plan 一节需要真人的三条

## Why this matters

今天“创建、修改、删除一个主代理”是网关的三个 HTTP 处理函数：校验、写库、让运行中的进程采纳，都写在 `pkg/gateway/agents_api.go` 里。web 页面能调它们，因为它说的是 HTTP；终端和 VS Code 里的模型不能——工具没有 HTTP 处理函数可调。

本计划之后，写入本身是 `(*process.Environment)` 上的三个方法。网关的三个处理函数缩成“解码 → 调用 → 应答”，三个加起来不到 50 行；下一份计划让 `forebrain_manage_write` 在三个界面上调同样的三个方法。对 web 用户没有任何可见的变化：同样的状态码、同样的话、同样的副作用。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 写入是引擎的三个方法：`CreatePrimaryAgent`、`UpdatePrimaryAgent`、`DeletePrimaryAgent`，各自回答“按写完的配置”建立的解析器 | 处理函数原来就是这么应答的。方法回答同样的东西，处理函数只剩转发 |
| 拒绝带着自己的状态码回来：`*process.PrimaryAgentRefusal{Status, Msg}`；网关加一个 `sectionRefusal` 把它翻成自己的 `configSectionError` | 400、404、409 是写入自己的决定，不是网关的。留在引擎里，工具才能照着同一句话、同一个理由拒绝 |
| 请求的类型 `PrimaryAgentWrite` 搬进引擎，JSON 标签一个字不改 | web 请求体和将来的工具入参是同一个形状，只该定义一次 |
| 网关共享子代理路由还在调的两个帮手（`adoptAgentWrite`、`validateLoadedRootForAgents`）留在网关，各缩成一行，转给引擎的 `AdoptAgentWrite`、`ValidateRootForAgents` | 规则只存在一处。`subagents_api.go` 一行不动 |
| 删掉 `adoptAgentWrite` 上方那两行无主的注释 | 它们是 `derivedWorkspaceRoot` 的文档注释——早先一次搬家留下的。函数走了，注释跟着走，不然它装饰的是别的函数 |
| 行为由网关现成的 15 条测试钉住，一条不改；新位置另有 6 条 | 一条不改的测试才说明“行为没变”。改了测试的搬家证明不了任何事 |

## Current state

### 本计划搬动的（`pkg/gateway/agents_api.go`，`f0e9ae23`）

| 位置 | 是什么 | 去向 |
| --- | --- | --- |
| `:546` `primaryAgentWriteRequest`、`:567` `carriesSubagentBody` | 请求的类型和它的一个判断 | 引擎的 `PrimaryAgentWrite` |
| `:576` `decodePrimaryAgentBody` | 解码请求体 | 留下，参数类型换成引擎的 |
| `:591` `handlePrimaryAgentCreate` | 创建：校验 → `withConfigSection` → 建目录 → 采纳 → 应答 | 缩成转发；正文是 `CreatePrimaryAgent` |
| `:732` `adoptAgentWrite` | 让运行中的进程看到这次写入 | 缩成一行，转给引擎 |
| `:742` `derivedWorkspaceRoot`、`:758` `sameWorkspaceRoot` | 工作区目录的两个帮手 | 引擎 |
| `:765` `writePrimaryAgentsListing` | 写入之后的应答 | 不动 |
| `:784` `validateLoadedRootForAgents` | 用加载器自己的规则校验将要写入的配置 | 缩成一行，转给引擎 |
| `:793` `handlePrimaryAgentUpdate` | 修改 | 缩成转发；正文是 `UpdatePrimaryAgent` |
| `:866` `handlePrimaryAgentDelete` | 删除（文件的最后一个函数） | 缩成转发；正文是 `DeletePrimaryAgent`；`sectionRefusal` 接在它后面 |

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `(env).UpdateRootSection(ctx, section, fn) error` | `pkg/process/config_db.go:568` | 一次“读—改—写”，在 `BEGIN IMMEDIATE` 事务里；`fn` 返回的错误原样回来 |
| `(env).ComposedPersistedConfig(ctx) (appcfg.Root, error)` | `:517` | 写下来的配置：文件里的启动部分加数据库里的各节 |
| `(env).SyncConfigFromDB(ctx) error` | `:857` | 让运行中的进程采纳写下来的配置；`env == nil` 时什么都不做 |
| `s.withConfigSection` | `pkg/gateway/api_extra.go:6150` | 判空之后就是 `UpdateRootSection` |
| `failConfigSection` | `:6178` | `*configSectionError` → 它自己的状态码；`*state.InvalidSectionError` → 400；其它 → 500 |
| `subagents_api.go:1371`、`:1385` | 共享子代理路由 | 还在调 `s.validateLoadedRootForAgents`、`s.adoptAgentWrite` |

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestPrimaryAgent|TestAgentWriteHelpers' -v` | 6 条，全部 `--- PASS` |
| 行为网：网关现成的测试 | Step 0 末尾那一条，去掉末尾的 `\| grep -cE …` | 18 条 `--- PASS`，其中 15 条在 `pkg/gateway/agents_api_test.go` |
| 七个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/gateway` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/gateway ./pkg/run ./pkg/tui ./pkg/state` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/primary_agents.go`（新建）
- `pkg/process/primary_agents_test.go`（新建）
- `pkg/gateway/agents_api.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/gateway/agents_api_test.go` 和网关的任何测试：它们是这一份计划的尺子。
- `pkg/gateway/subagents_api.go`：共享子代理的路由照旧在网关里写，本计划只让它调的两个帮手转一道手。
- 切换主代理：`handlePrimaryAgentSwitch`、`applyPrimaryAgent`、`process.SwitchAgent` 一个都不碰。
- `forebrain_manage` / `forebrain_manage_write` 里主代理的那一类：下一份计划。
- 三个界面的任何 `.ts` 文件、`forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/506-primary-agents-engine`，从 `f0e9ae23` 或更新的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

次序有讲究：先让引擎有这三个方法（Step 1、Step 2），网关才有的调。Step 3 的十个替换按文档里的次序做——每一个的 **Find** 都是前一个做完之后的文本。


### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat f0e9ae23..HEAD -- pkg/gateway/agents_api.go pkg/gateway/subagents_api.go
ls pkg/process/primary_agents.go pkg/process/primary_agents_test.go
wc -l pkg/gateway/agents_api.go
grep -c 'func (s \*Server) handlePrimaryAgentCreate(' pkg/gateway/agents_api.go
grep -c 'func (s \*Server) handlePrimaryAgentUpdate(' pkg/gateway/agents_api.go
grep -c 'func (s \*Server) handlePrimaryAgentDelete(' pkg/gateway/agents_api.go
grep -c 'type primaryAgentWriteRequest struct {' pkg/gateway/agents_api.go
grep -c 'func (s \*Server) adoptAgentWrite(' pkg/gateway/agents_api.go
grep -c 'func (s \*Server) validateLoadedRootForAgents(' pkg/gateway/agents_api.go
grep -c 'func derivedWorkspaceRoot(' pkg/gateway/agents_api.go
grep -c 'func sameWorkspaceRoot(' pkg/gateway/agents_api.go
grep -c 'func (env \*Environment) UpdateRootSection(ctx context.Context, section string' pkg/process/config_db.go
grep -c 'func (env \*Environment) ComposedPersistedConfig(' pkg/process/config_db.go
grep -c 'func (env \*Environment) SyncConfigFromDB(' pkg/process/config_db.go
grep -n 's\.adoptAgentWrite\|s\.validateLoadedRootForAgents' pkg/gateway/subagents_api.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'PrimaryAgent|AgentRoster|AgentAPI' -v 2>&1 | grep -cE '^--- PASS'
```

**Verify**：

- 第一条无输出。列出了任何一个文件，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条两行都是 `No such file or directory`。
- 第三条是 `906`。
- 第四到第十一条、第十三到第十五条每条都返回 `1`：本计划替换的八个声明和调用的三个函数签名一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的 **Find** 块来“适配”。
- 第十二条恰好两行：`1371:` 带着 `validateLoadedRootForAgents`，`1385:` 带着 `adoptAgentWrite`。行数可以不同，两处调用必须都在——它们是 Step 3 留下那两个一行帮手的理由。
- 第十六条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 最后一条是 `18`——改动之前这些测试就是绿的。不是 18，先弄清楚为什么再继续。

### Step 1: 引擎的三个方法

新建，写入：

<!-- BEGIN FILE: pkg/process/primary_agents.go -->
```go
package process

// Primary agents: create, edit and delete, in the engine (plan 506).
//
// A primary agent is the tenant: its ID keys the state database rows, the
// workspace directory and the skill state paths. It is one definition in the
// agents section of the state database, and its workspace is derived from its
// id. The write itself was the gateway's until this file. It moved here so
// that every surface that changes an agent definition — the web page's routes,
// and the model through the management tools on the terminal, the editor and
// the web alike — makes the same change through the same checks.
//
// Each write is one read-modify-write of the agents section. The definition is
// validated the way the loader would validate it before it is stored, and the
// running process adopts the write before the answer is returned: a create
// that was not adopted would announce an agent the process cannot use yet.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
)

// PrimaryAgentWrite is what the create or the edit of an agent names.
type PrimaryAgentWrite struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	WorkspaceRoot string `json:"workspace_root"`
	// The unified definition's role decision and the subagent body (P3):
	// Primary absent means a primary agent — every caller before the unified
	// form sent none. The body fields belong to the subagent role alone; a
	// create that names them beside primary:true is refused, and an update
	// judges them by the definition's stored role.
	Primary         *bool    `json:"primary"`
	SystemPrompt    string   `json:"system_prompt"`
	Model           string   `json:"model"`
	ReasoningEffort string   `json:"reasoning_effort"`
	Tools           string   `json:"tools"`
	AllowedTools    []string `json:"allowed_tools"`
	Continuable     *bool    `json:"continuable"`
}

// carriesSubagentBody reports whether the write carries any field of the
// subagent role, which is what a write refuses when the role is the primary's.
func (in *PrimaryAgentWrite) carriesSubagentBody() bool {
	return strings.TrimSpace(in.SystemPrompt) != "" ||
		strings.TrimSpace(in.Model) != "" ||
		strings.TrimSpace(in.ReasoningEffort) != "" ||
		strings.TrimSpace(in.Tools) != "" ||
		len(in.AllowedTools) > 0 ||
		in.Continuable != nil
}

// PrimaryAgentRefusal is a write the engine refused: the status a client
// answers with, and the sentence saying why.
type PrimaryAgentRefusal struct {
	Status int
	Msg    string
}

func (e *PrimaryAgentRefusal) Error() string { return e.Msg }

func primaryAgentRefused(status int, format string, a ...any) error {
	return &PrimaryAgentRefusal{Status: status, Msg: fmt.Sprintf(format, a...)}
}

// errNoEnvironment is a write asked of a runtime that has none.
var errNoEnvironment = errors.New("no environment is bound")

// CreatePrimaryAgent stores one agent definition and answers the resolver over
// the configuration as written. The role is the create's one decision (P3):
// absent or true is a primary agent, and false is an install-wide subagent
// definition, which carries the body it runs on and none of a primary agent's
// workspace. The ID is the tenant key and never moves.
func (env *Environment) CreatePrimaryAgent(ctx context.Context, in PrimaryAgentWrite) (*appcfg.Resolver, error) {
	id := strings.TrimSpace(in.ID)
	if !appcfg.ValidPrimaryAgentID(id) {
		return nil, primaryAgentRefused(http.StatusBadRequest, "invalid agent id")
	}
	// A key naming a built-in subagent type is that type's install-wide default
	// definition, which IsEffectivePrimaryAgent never treats as a primary agent
	// however it is flagged — so creating one here would land a row that is not
	// the agent the caller asked for. The six reserved keys are refused for both
	// roles, by the one rule the shared registry's create uses (P3 ruling #8);
	// the /config panel's creation flow refuses them too (plan 313).
	if appcfg.IsReservedDefinitionID(id) {
		return nil, primaryAgentRefused(http.StatusBadRequest, "%q names a built-in subagent type; choose a different id", id)
	}
	// The role is the create's one decision (P3): absent or true is a primary
	// agent — every caller before the unified form sent none — and false is an
	// install-wide subagent definition, which carries the body it runs on and
	// none of a primary agent's workspace.
	primary := in.Primary == nil || *in.Primary
	if primary && in.carriesSubagentBody() {
		return nil, primaryAgentRefused(http.StatusBadRequest, "a primary agent carries no subagent body; create it as a subagent definition instead")
	}
	if !primary {
		if strings.TrimSpace(in.SystemPrompt) == "" {
			return nil, primaryAgentRefused(http.StatusBadRequest, "agents.definitions.%s: system_prompt required", id)
		}
		if strings.TrimSpace(in.WorkspaceRoot) != "" {
			return nil, primaryAgentRefused(http.StatusBadRequest, "a subagent definition has no workspace root of its own")
		}
	}
	if env == nil {
		return nil, errNoEnvironment
	}
	// The write runs as one agents-section read-modify-write in the state
	// database (plan 188 W6); written carries the section as stored, so the
	// answer can show the agent the request created even though the running
	// process adopts the change on its next turn.
	var written appcfg.Root
	err := env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		if cfg.Agents.Definitions == nil {
			cfg.Agents.Definitions = map[string]appcfg.AgentDefinition{}
		}
		if _, exists := cfg.Agents.Definitions[id]; exists {
			return primaryAgentRefused(http.StatusConflict, "agent id already exists")
		}
		definition := appcfg.AgentDefinition{
			DisplayName: strings.TrimSpace(in.Name),
			Description: strings.TrimSpace(in.Description),
		}
		if primary {
			definition.Primary = true
		} else {
			// The subagent role's body (P3 ruling #16): what the subagent
			// runs on. The model is stored as the row id it names when one
			// resolves, and left for the loader's verdict otherwise — the
			// same treatment every stored reference gets.
			definition.SystemPrompt = strings.TrimSpace(in.SystemPrompt)
			definition.ReasoningEffort = strings.TrimSpace(in.ReasoningEffort)
			definition.Tools = strings.TrimSpace(in.Tools)
			if definition.Tools == appcfg.SubagentToolsPick {
				definition.AllowedTools = in.AllowedTools
			}
			if in.Continuable != nil {
				definition.Continuable = in.Continuable
			}
			definition.Model = resolveAgentModelRef(ctx, env, in.Model)
		}
		cfg.Agents.Definitions[id] = definition
		if err := env.ValidateRootForAgents(ctx, cfg); err != nil {
			return primaryAgentRefused(http.StatusBadRequest, "%v", err)
		}
		// The workspace root is derived from the tenant key (<home>/workspaces/
		// <id>, or <home>/workspace for main); the config schema has no override
		// for it. A caller may pass the root it expects to have that expectation
		// checked against the derived one — a different path is a mismatch, not
		// a relocation, and is refused before anything is written.
		if expected := strings.TrimSpace(in.WorkspaceRoot); expected != "" {
			derived, err := derivedWorkspaceRoot(env.Root, cfg, id)
			if err != nil {
				return primaryAgentRefused(http.StatusBadRequest, "%v", err)
			}
			if !sameWorkspaceRoot(expected, derived) {
				return primaryAgentRefused(http.StatusBadRequest, "workspace_root is derived from the agent id: %s", derived)
			}
		}
		written = *cfg
		return nil
	})
	if err != nil {
		return nil, err
	}
	resolver, err := appcfg.NewResolver(env.Root, &written)
	if err != nil {
		return nil, err
	}
	// The workspace subdirectories (skills, shared roots) are materialised on
	// demand exactly as a switch would.
	for _, sum := range resolver.All() {
		if sum.ID == id {
			_ = appcfg.EnsurePrimaryAgentDirs(sum)
			break
		}
	}
	// The row is persisted; the process still runs on its own snapshot until a
	// reload. Adopt the write before answering, so the agent this answer
	// announces exists for the next call — a create is followed by a switch in
	// the same breath (plan 079), and that switch reads the running config.
	if err := env.AdoptAgentWrite(ctx, id); err != nil {
		return nil, err
	}
	return resolver, nil
}

// UpdatePrimaryAgent edits one agent definition and answers the resolver over
// the configuration as written. The ID is the tenant key and never moves, and
// neither does the role (P3): Primary was the create's decision, so this write
// judges the request by the role the stored definition plays. A primary keeps
// its presentation-only edit; a subagent definition takes its body whole — the
// same shape the shared routes write — and keeps its display name, order and
// role.
func (env *Environment) UpdatePrimaryAgent(ctx context.Context, id string, in PrimaryAgentWrite) (*appcfg.Resolver, error) {
	id = strings.TrimSpace(id)
	if env == nil {
		return nil, errNoEnvironment
	}
	var written appcfg.Root
	err := env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		def, exists := cfg.Agents.Definitions[id]
		if !exists {
			return primaryAgentRefused(http.StatusNotFound, "agent not found")
		}
		if def.Primary {
			if in.carriesSubagentBody() {
				return primaryAgentRefused(http.StatusBadRequest, "a primary agent carries no subagent body; its definition is not a subagent definition")
			}
			def.DisplayName = strings.TrimSpace(in.Name)
			def.Description = strings.TrimSpace(in.Description)
		} else {
			def.Description = strings.TrimSpace(in.Description)
			def.SystemPrompt = strings.TrimSpace(in.SystemPrompt)
			def.ReasoningEffort = strings.TrimSpace(in.ReasoningEffort)
			def.Tools = strings.TrimSpace(in.Tools)
			if def.Tools == appcfg.SubagentToolsPick {
				def.AllowedTools = in.AllowedTools
			} else {
				def.AllowedTools = nil
			}
			def.Continuable = in.Continuable
			def.Model = resolveAgentModelRef(ctx, env, in.Model)
		}
		cfg.Agents.Definitions[id] = def
		if err := env.ValidateRootForAgents(ctx, cfg); err != nil {
			return primaryAgentRefused(http.StatusBadRequest, "%v", err)
		}
		written = *cfg
		return nil
	})
	if err != nil {
		return nil, err
	}
	resolver, err := appcfg.NewResolver(env.Root, &written)
	if err != nil {
		return nil, err
	}
	if err := env.AdoptAgentWrite(ctx, id); err != nil {
		return nil, err
	}
	return resolver, nil
}

// DeletePrimaryAgent removes one agent definition. Deletion leaves the
// directories or history it owns on disk alone. Two are kept: the active
// primary agent, and the default one.
func (env *Environment) DeletePrimaryAgent(ctx context.Context, id string) (*appcfg.Resolver, error) {
	id = strings.TrimSpace(id)
	if env == nil {
		return nil, errNoEnvironment
	}
	active, err := activePrimarySummary(ctx, env)
	if err != nil {
		return nil, err
	}
	var written appcfg.Root
	err = env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		if _, exists := cfg.Agents.Definitions[id]; !exists {
			return primaryAgentRefused(http.StatusNotFound, "agent not found")
		}
		if id == active.ID {
			return primaryAgentRefused(http.StatusConflict, "cannot delete the active primary agent")
		}
		if id == "main" {
			return primaryAgentRefused(http.StatusConflict, "cannot delete the default primary agent")
		}
		delete(cfg.Agents.Definitions, id)
		written = *cfg
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := env.AdoptAgentWrite(ctx, id); err != nil {
		return nil, err
	}
	return appcfg.NewResolver(env.Root, &written)
}

// AdoptAgentWrite makes an agent write visible to the running process. The
// section goes to the state database; the runners keep the snapshot they
// loaded until a reload composes it again, and a create/update/delete that is
// not adopted answers success while the very next call still reports the agent
// as unknown. A failure here is the write's failure: answering success would
// describe configuration the process cannot use.
func (env *Environment) AdoptAgentWrite(ctx context.Context, id string) error {
	if env == nil {
		return nil
	}
	if err := env.SyncConfigFromDB(ctx); err != nil {
		return fmt.Errorf("apply agent %q: %w", id, err)
	}
	return nil
}

// ValidateRootForAgents applies the loader's own validation to the
// about-to-be-written root, so a config the CLI would reject never lands.
//
// A section write hands the validator a root holding that one section, so the
// install-wide model table — one row per model in its own table, not a section
// — is absent from it. A global subagent row that names a model-table row id
// must still resolve (owner 2026-11-19: creating an agent failed with
// "must be provider/model" whenever a row pointed at the table), while a
// reference naming nothing stays refused. The table is therefore borrowed from
// the persisted configuration before validating.
func (env *Environment) ValidateRootForAgents(ctx context.Context, cfg *appcfg.Root) error {
	if cfg != nil && len(cfg.LLMModels) == 0 && env != nil {
		if stored, err := env.ComposedPersistedConfig(ctx); err == nil {
			cfg.LLMModels = stored.LLMModels
		}
	}
	return appcfg.ValidateAgentRoot(cfg)
}

// configAsWritten is the configuration as written — the startup sections from
// the file plus the stored sections from the state database. A home with no
// file yet reads as the empty configuration, the same reading startup gives it.
func configAsWritten(ctx context.Context, env *Environment) (appcfg.Root, error) {
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil && errors.Is(err, fs.ErrNotExist) {
		return appcfg.Root{}, nil
	}
	return cfg, err
}

// activePrimarySummary is the primary agent the install is running as, read
// from the configuration as stored.
func activePrimarySummary(ctx context.Context, env *Environment) (appcfg.Summary, error) {
	cfg, err := configAsWritten(ctx, env)
	if err != nil {
		return appcfg.Summary{}, err
	}
	resolver, err := appcfg.NewResolver(env.Root, &cfg)
	if err != nil {
		return appcfg.Summary{}, err
	}
	return resolver.Active()
}

// resolveAgentModelRef stores a subagent definition's model the way every
// stored reference is stored: the row id it names when one resolves, and the
// reference as given otherwise — the loader's own verdict is what refuses a
// reference naming nothing.
func resolveAgentModelRef(ctx context.Context, env *Environment, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if persisted, err := configAsWritten(ctx, env); err == nil {
		if row, ok := appcfg.ResolveModelRef(&persisted, "main", ref); ok {
			ref = strings.TrimSpace(row.ID)
		}
	}
	return ref
}

// derivedWorkspaceRoot is the workspace root the resolver assigns id under
// cfg — the one place that convention lives.
func derivedWorkspaceRoot(home string, cfg *appcfg.Root, id string) (string, error) {
	resolver, err := appcfg.NewResolver(strings.TrimSpace(home), cfg)
	if err != nil {
		return "", err
	}
	for _, sum := range resolver.All() {
		if sum.ID == id {
			return sum.WorkspaceRoot, nil
		}
	}
	return "", fmt.Errorf("agent %q did not resolve", id)
}

// sameWorkspaceRoot compares two spellings of a workspace root. The derived
// root need not exist yet, so the comparison resolves the deepest existing
// ancestor of each side rather than requiring the whole path.
func sameWorkspaceRoot(a, b string) bool {
	return skill.CanonicalSkillPath(a) == skill.CanonicalSkillPath(b)
}
```
<!-- END FILE: pkg/process/primary_agents.go -->


**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process
```

- 两条都无输出、exit 0。此时引擎已经有了这三个方法，网关还没在用。

### Step 2: 引擎侧的测试

新建，写入：

<!-- BEGIN FILE: pkg/process/primary_agents_test.go -->
```go
package process

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

// primaryAgentEnvForTest is an environment whose stored configuration holds
// one primary agent, main, with a model — the fixture the gateway's agent
// tests seed.
func primaryAgentEnvForTest(t *testing.T) *Environment {
	t.Helper()
	home := t.TempDir()
	cfgPath := filepath.Join(home, "forebrain.yaml")
	seed := "agents:\n  definitions:\n    main:\n      primary: true\n      llm_providers:\n      - provider: openai\n        model: gpt-5\n        api_key: ${TEST_KEY}\n        base_url: http://127.0.0.1:9/v1\n"
	require.NoError(t, os.WriteFile(cfgPath, []byte(seed), 0o600))
	cfg, err := appcfg.ParseRootYAML([]byte(seed))
	require.NoError(t, err)
	db, err := state.OpenStateForTest(context.Background(), filepath.Join(home, "state.sqlite"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, name := range RootConfigSections() {
		raw, err := MarshalRootSection(cfg, name)
		require.NoError(t, err)
		if raw == nil {
			continue
		}
		_, err = db.Exec("INSERT INTO fb_config (section, value_json, updated_at_ms) VALUES(?,?,0)", name, string(raw))
		require.NoError(t, err)
	}
	InstallConfigSectionValidator(cfgPath, db)
	t.Cleanup(func() { state.SetSectionValidator(nil) })
	env := (&Environment{Deps: &run.Deps{Home: home}, Root: home, SQL: db}).WithDepsConfig(&cfg)
	env.ConfigPath = cfgPath
	return env
}

// listed says whether a resolver's listing carries an agent id.
func listed(resolver *appcfg.Resolver, id string) bool {
	for _, sum := range resolver.All() {
		if sum.ID == id {
			return true
		}
	}
	return false
}

// refusalStatus is the status a refused write chose, or 0 when it chose none.
func refusalStatus(err error) int {
	var refused *PrimaryAgentRefusal
	if errors.As(err, &refused) {
		return refused.Status
	}
	return 0
}

// A create stores the definition in the agents section, materialises the
// agent's workspace, leaves the seeded file alone, and answers the listing the
// read endpoint serves. The same id twice is a conflict.
func TestPrimaryAgentCreateStoresTheDefinitionAndItsWorkspace(t *testing.T) {
	ctx := context.Background()
	env := primaryAgentEnvForTest(t)
	cfgPath := env.ConfigPath

	resolver, err := env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper", Name: "Helper", Description: "extra hands"})
	require.NoError(t, err)
	require.True(t, listed(resolver, "helper"))
	require.True(t, listed(resolver, "main"))
	active, err := resolver.Active()
	require.NoError(t, err)
	require.Equal(t, "main", active.ID, "a create never moves the active agent")

	stored, err := env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	definition := stored.Agents.Definitions["helper"]
	require.Equal(t, "Helper", definition.DisplayName)
	require.Equal(t, "extra hands", definition.Description)
	require.True(t, definition.Primary)
	require.DirExists(t, filepath.Join(env.Root, "workspaces", "helper", "skills"))
	file, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	require.NotContains(t, string(file), "helper:", "a section write does not touch the file")

	_, err = env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper"})
	require.EqualError(t, err, "agent id already exists")
	require.Equal(t, http.StatusConflict, refusalStatus(err))
}

// Everything a create may get wrong is refused with the status a client
// answers with, before anything is written.
func TestPrimaryAgentCreateRefuses(t *testing.T) {
	ctx := context.Background()
	env := primaryAgentEnvForTest(t)
	require.True(t, appcfg.IsReservedDefinitionID("explore"), "the fixture's example of a built-in type")
	subagent := false
	body := map[string]PrimaryAgentWrite{
		"an id that is not one":     {ID: "Bad ID"},
		"a built-in subagent type":  {ID: "explore"},
		"a primary with a body":     {ID: "helper", SystemPrompt: "You help."},
		"a subagent with no prompt": {ID: "auditor", Primary: &subagent},
		"a subagent with a root":    {ID: "auditor", Primary: &subagent, SystemPrompt: "You audit.", WorkspaceRoot: filepath.Join(env.Root, "elsewhere")},
		"a workspace of its own":    {ID: "helper", WorkspaceRoot: filepath.Join(env.Root, "elsewhere")},
	}
	for name, in := range body {
		_, err := env.CreatePrimaryAgent(ctx, in)
		require.Error(t, err, name)
		require.Equal(t, http.StatusBadRequest, refusalStatus(err), "%s: %v", name, err)
	}
	_, err := env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper", WorkspaceRoot: filepath.Join(env.Root, "elsewhere")})
	require.ErrorContains(t, err, "workspace_root is derived from the agent id:")

	_, err = (*Environment)(nil).CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper"})
	require.EqualError(t, err, "no environment is bound")

	stored, err := env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.NotContains(t, stored.Agents.Definitions, "helper", "a refused create writes nothing")
	require.NoDirExists(t, filepath.Join(env.Root, "workspaces", "helper"))
}

// A subagent definition is created with the body it runs on and no workspace;
// its edit replaces that body; an edit of an agent that is not there is not
// found.
func TestPrimaryAgentSubagentDefinitionTakesItsBody(t *testing.T) {
	ctx := context.Background()
	env := primaryAgentEnvForTest(t)
	subagent := false

	_, err := env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{
		ID: "auditor", Primary: &subagent, SystemPrompt: "You audit repositories.", Model: "openai/gpt-5",
	})
	require.NoError(t, err)
	stored, err := env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	definition := stored.Agents.Definitions["auditor"]
	require.Equal(t, "You audit repositories.", definition.SystemPrompt)
	require.False(t, definition.Primary)
	require.Equal(t, "openai/gpt-5", definition.Model, "a reference naming no row is stored as given")
	require.NoDirExists(t, filepath.Join(env.Root, "workspaces", "auditor"), "a subagent definition owns no workspace")

	resolver, err := env.UpdatePrimaryAgent(ctx, "auditor", PrimaryAgentWrite{SystemPrompt: "You audit one repository area."})
	require.NoError(t, err)
	require.False(t, listed(resolver, "auditor"), "the listing is the primary agents' alone")
	stored, err = env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, "You audit one repository area.", stored.Agents.Definitions["auditor"].SystemPrompt)

	_, err = env.UpdatePrimaryAgent(ctx, "never-created", PrimaryAgentWrite{Name: "x"})
	require.EqualError(t, err, "agent not found")
	require.Equal(t, http.StatusNotFound, refusalStatus(err))
}

// An edit of a primary agent changes its presentation only: its role stays,
// and a subagent body beside a primary is refused.
func TestPrimaryAgentUpdateChangesOnlyThePresentation(t *testing.T) {
	ctx := context.Background()
	env := primaryAgentEnvForTest(t)
	_, err := env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper", Name: "Helper"})
	require.NoError(t, err)

	resolver, err := env.UpdatePrimaryAgent(ctx, "helper", PrimaryAgentWrite{Name: "Renamed", Description: "new desc"})
	require.NoError(t, err)
	require.True(t, listed(resolver, "helper"))
	stored, err := env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	definition := stored.Agents.Definitions["helper"]
	require.Equal(t, "Renamed", definition.DisplayName)
	require.Equal(t, "new desc", definition.Description)
	require.True(t, definition.Primary, "a created tenant stays a tenant")

	_, err = env.UpdatePrimaryAgent(ctx, "helper", PrimaryAgentWrite{SystemPrompt: "You help."})
	require.EqualError(t, err, "a primary agent carries no subagent body; its definition is not a subagent definition")
	require.Equal(t, http.StatusBadRequest, refusalStatus(err))
}

// A removal keeps the active agent and the default one, and removes the rest.
func TestPrimaryAgentDeleteKeepsTheActiveAndTheDefault(t *testing.T) {
	ctx := context.Background()
	env := primaryAgentEnvForTest(t)
	_, err := env.CreatePrimaryAgent(ctx, PrimaryAgentWrite{ID: "helper"})
	require.NoError(t, err)

	_, err = env.DeletePrimaryAgent(ctx, "main")
	require.EqualError(t, err, "cannot delete the active primary agent")
	require.Equal(t, http.StatusConflict, refusalStatus(err))

	resolver, err := env.DeletePrimaryAgent(ctx, "helper")
	require.NoError(t, err)
	require.False(t, listed(resolver, "helper"))
	require.True(t, listed(resolver, "main"))
	stored, err := env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.NotContains(t, stored.Agents.Definitions, "helper")

	_, err = env.DeletePrimaryAgent(ctx, "helper")
	require.EqualError(t, err, "agent not found")
	require.Equal(t, http.StatusNotFound, refusalStatus(err))
}

// The two helpers the gateway's shared subagent routes still call answer
// through the engine, and a runtime with no environment adopts nothing, as it
// did not before. Neither touches a secret: the fixture's key is a reference.
func TestAgentWriteHelpersAnswerWithoutAnEnvironment(t *testing.T) {
	ctx := context.Background()
	require.NoError(t, (*Environment)(nil).AdoptAgentWrite(ctx, "helper"))
	cfg := appcfg.Root{}
	require.Equal(t, appcfg.ValidateAgentRoot(&cfg), (*Environment)(nil).ValidateRootForAgents(ctx, &cfg))
}
```
<!-- END FILE: pkg/process/primary_agents_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestPrimaryAgent|TestAgentWriteHelpers' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 6 条 `--- PASS`，最后一行 `ok`。

### Step 3: 网关的三个处理函数转给引擎

十个替换，按这里的次序做。每一个的 **Find** 都是前一个做完之后的文本。

请求的类型和它的判断搬走了（上面那一节的小标题留着）：

`pkg/gateway/agents_api.go`：

**Find**（恰好出现一次）：

```go
type primaryAgentWriteRequest struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	WorkspaceRoot string `json:"workspace_root"`
	// The unified definition's role decision and the subagent body (P3):
	// Primary absent means a primary agent — every caller before the unified
	// form sent none. The body fields belong to the subagent role alone; a
	// create that names them beside primary:true is refused, and an update
	// judges them by the definition's stored role.
	Primary         *bool    `json:"primary"`
	SystemPrompt    string   `json:"system_prompt"`
	Model           string   `json:"model"`
	ReasoningEffort string   `json:"reasoning_effort"`
	Tools           string   `json:"tools"`
	AllowedTools    []string `json:"allowed_tools"`
	Continuable     *bool    `json:"continuable"`
}

// carriesSubagentBody reports whether the request carries any field of the
// subagent role, which is what a write refuses when the role is the primary's.
func (req *primaryAgentWriteRequest) carriesSubagentBody() bool {
	return strings.TrimSpace(req.SystemPrompt) != "" ||
		strings.TrimSpace(req.Model) != "" ||
		strings.TrimSpace(req.ReasoningEffort) != "" ||
		strings.TrimSpace(req.Tools) != "" ||
		len(req.AllowedTools) > 0 ||
		req.Continuable != nil
}

```

**Replace with**：什么也不留——把 Find 那一整段删掉。



解码进引擎的形状：

**Find**（恰好出现一次）：

```go
func decodePrimaryAgentBody(w http.ResponseWriter, r *http.Request, req *primaryAgentWriteRequest) bool {
```

**Replace with**：

```go
func decodePrimaryAgentBody(w http.ResponseWriter, r *http.Request, req *process.PrimaryAgentWrite) bool {
```



创建。**Find** 的末尾多带了两行注释——`derivedWorkspaceRoot` 的文档注释，原本孤零零地落在下一个函数上方；函数去了引擎，它们跟着走：

**Find**（恰好出现一次）：

```go
func (s *Server) handlePrimaryAgentCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req primaryAgentWriteRequest
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	id := strings.TrimSpace(req.ID)
	if !config.ValidPrimaryAgentID(id) {
		http.Error(w, "invalid agent id", http.StatusBadRequest)
		return
	}
	// A key naming a built-in subagent type is that type's install-wide default
	// definition, which IsEffectivePrimaryAgent never treats as a primary agent
	// however it is flagged — so creating one here would land a row that is not
	// the agent the caller asked for. The six reserved keys are refused for both
	// roles, by the one rule the shared registry's create uses (P3 ruling #8);
	// the /config panel's creation flow refuses them too (plan 313).
	if config.IsReservedDefinitionID(id) {
		http.Error(w, fmt.Sprintf("%q names a built-in subagent type; choose a different id", id), http.StatusBadRequest)
		return
	}
	// The role is the create's one decision (P3): absent or true is a primary
	// agent — every caller before the unified form sent none — and false is an
	// install-wide subagent definition, which carries the body it runs on and
	// none of a primary agent's workspace.
	primary := req.Primary == nil || *req.Primary
	if primary && req.carriesSubagentBody() {
		http.Error(w, "a primary agent carries no subagent body; create it as a subagent definition instead", http.StatusBadRequest)
		return
	}
	if !primary {
		if strings.TrimSpace(req.SystemPrompt) == "" {
			http.Error(w, fmt.Sprintf("agents.definitions.%s: system_prompt required", id), http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.WorkspaceRoot) != "" {
			http.Error(w, "a subagent definition has no workspace root of its own", http.StatusBadRequest)
			return
		}
	}
	// The write runs as one agents-section read-modify-write in the state
	// database (plan 188 W6); written carries the section as stored, so the
	// answer can show the agent the request created even though the running
	// process adopts the change on its next turn.
	var written config.Root
	err := s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		if cfg.Agents.Definitions == nil {
			cfg.Agents.Definitions = map[string]config.AgentDefinition{}
		}
		if _, exists := cfg.Agents.Definitions[id]; exists {
			return configConflict("agent id already exists")
		}
		definition := config.AgentDefinition{
			DisplayName: strings.TrimSpace(req.Name),
			Description: strings.TrimSpace(req.Description),
		}
		if primary {
			definition.Primary = true
		} else {
			// The subagent role's body (P3 ruling #16): what the subagent
			// runs on. The model is stored as the row id it names when one
			// resolves, and left for the loader's verdict otherwise — the
			// same treatment every stored reference gets.
			definition.SystemPrompt = strings.TrimSpace(req.SystemPrompt)
			definition.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
			definition.Tools = strings.TrimSpace(req.Tools)
			if definition.Tools == config.SubagentToolsPick {
				definition.AllowedTools = req.AllowedTools
			}
			if req.Continuable != nil {
				definition.Continuable = req.Continuable
			}
			if ref := strings.TrimSpace(req.Model); ref != "" {
				if persisted, err := s.persistedConfig(r.Context()); err == nil {
					if row, ok := config.ResolveModelRef(&persisted, "main", ref); ok {
						ref = strings.TrimSpace(row.ID)
					}
				}
				definition.Model = ref
			}
		}
		cfg.Agents.Definitions[id] = definition
		if err := s.validateLoadedRootForAgents(r.Context(), cfg); err != nil {
			return configBadRequest("%v", err)
		}
		// The workspace root is derived from the tenant key (<home>/workspaces/
		// <id>, or <home>/workspace for main); the config schema has no override
		// for it. A caller may pass the root it expects to have that expectation
		// checked against the derived one — a different path is a mismatch, not
		// a relocation, and is refused before anything is written.
		if expected := strings.TrimSpace(req.WorkspaceRoot); expected != "" {
			derived, err := derivedWorkspaceRoot(s.Home, cfg, id)
			if err != nil {
				return configBadRequest("%v", err)
			}
			if !sameWorkspaceRoot(expected, derived) {
				return configBadRequest("workspace_root is derived from the agent id: %s", derived)
			}
		}
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The workspace subdirectories (skills, shared roots) are materialised on
	// demand exactly as a switch would.
	for _, sum := range resolver.All() {
		if sum.ID == id {
			_ = config.EnsurePrimaryAgentDirs(sum)
			break
		}
	}
	// The row is persisted; the process still runs on its own snapshot until a
	// reload. Adopt the write before answering, so the agent this response
	// announces exists for the next call — a create is followed by a switch in
	// the same breath (plan 079), and that switch reads the running config.
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writePrimaryAgentsListing(w, resolver)
}

// derivedWorkspaceRoot is the workspace root the resolver assigns id under
// cfg — the one place that convention lives.
```

**Replace with**：

```go
func (s *Server) handlePrimaryAgentCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	var req process.PrimaryAgentWrite
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	// The write is the engine's (plan 506): the same checks and the same
	// section write serve the terminal, the editor and the web alike.
	resolver, err := s.Env.CreatePrimaryAgent(r.Context(), req)
	if err != nil {
		failConfigSection(w, sectionRefusal(err))
		return
	}
	writePrimaryAgentsListing(w, resolver)
}

```



共享子代理路由还在调的两个帮手留下，各缩成一行：

**Find**（恰好出现一次）：

```go
// adoptAgentWrite makes a primary-agent write visible to the running process.
// The section goes to the state database; the runners keep the snapshot they
// loaded until a reload composes it again, and a create/update/delete that is
// not adopted answers 200 while the very next call still reports the agent as
// unknown. A failure here is the request's failure: answering success would
// describe configuration the process cannot use.
func (s *Server) adoptAgentWrite(ctx context.Context, id string) error {
	if s == nil || s.Env == nil {
		return nil
	}
	if err := s.Env.SyncConfigFromDB(ctx); err != nil {
		return fmt.Errorf("apply agent %q: %w", id, err)
	}
	return nil
}
```

**Replace with**：

```go
// adoptAgentWrite makes an agent write visible to the running process. The
// rule is the engine's (plan 506); the shared subagent routes come through
// here too.
func (s *Server) adoptAgentWrite(ctx context.Context, id string) error {
	if s == nil || s.Env == nil {
		return nil
	}
	return s.Env.AdoptAgentWrite(ctx, id)
}
```



**Find**（恰好出现一次）：

```go
func derivedWorkspaceRoot(home string, cfg *config.Root, id string) (string, error) {
	resolver, err := config.NewResolver(strings.TrimSpace(home), cfg)
	if err != nil {
		return "", err
	}
	for _, sum := range resolver.All() {
		if sum.ID == id {
			return sum.WorkspaceRoot, nil
		}
	}
	return "", fmt.Errorf("agent %q did not resolve", id)
}

// sameWorkspaceRoot compares two spellings of a workspace root. The derived
// root need not exist yet, so the comparison resolves the deepest existing
// ancestor of each side rather than requiring the whole path.
func sameWorkspaceRoot(a, b string) bool {
	return skill.CanonicalSkillPath(a) == skill.CanonicalSkillPath(b)
}

```

**Replace with**：什么也不留——把 Find 那一整段删掉。



**Find**（恰好出现一次）：

```go
// validateLoadedRootForAgents applies the loader's own validation to the
// about-to-be-written root, so a config the CLI would reject never lands.
//
// A section write hands the validator a root holding that one section, so the
// install-wide model table — one row per model in its own table, not a section
// — is absent from it. A global subagent row that names a model-table row id
// must still resolve (owner 2026-11-19: creating an agent failed with
// "must be provider/model" whenever a row pointed at the table), while a
// reference naming nothing stays refused. The table is therefore borrowed from
// the persisted configuration before validating.
func (s *Server) validateLoadedRootForAgents(ctx context.Context, cfg *config.Root) error {
	if cfg != nil && len(cfg.LLMModels) == 0 && s != nil && s.Env != nil {
		if stored, err := s.Env.ComposedPersistedConfig(ctx); err == nil {
			cfg.LLMModels = stored.LLMModels
		}
	}
	return config.ValidateAgentRoot(cfg)
}
```

**Replace with**：

```go
// validateLoadedRootForAgents is the engine's validation of an
// about-to-be-written root (plan 506); the shared subagent routes come
// through here too.
func (s *Server) validateLoadedRootForAgents(ctx context.Context, cfg *config.Root) error {
	return s.Env.ValidateRootForAgents(ctx, cfg)
}
```



修改：

**Find**（恰好出现一次）：

```go
func (s *Server) handlePrimaryAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	var req primaryAgentWriteRequest
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	var written config.Root
	err := s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		def, exists := cfg.Agents.Definitions[id]
		if !exists {
			return &configSectionError{status: http.StatusNotFound, msg: "agent not found"}
		}
		// The ID is the tenant key and never moves, and neither does the role
		// (P3): Primary was the create's decision, so this write judges the
		// request by the role the stored definition plays. A primary keeps
		// today's presentation-only edit; a subagent definition takes its
		// body whole — the same shape the shared routes write — and keeps its
		// display name, order and role.
		if def.Primary {
			if req.carriesSubagentBody() {
				return configBadRequest("a primary agent carries no subagent body; its definition is not a subagent definition")
			}
			def.DisplayName = strings.TrimSpace(req.Name)
			def.Description = strings.TrimSpace(req.Description)
		} else {
			def.Description = strings.TrimSpace(req.Description)
			def.SystemPrompt = strings.TrimSpace(req.SystemPrompt)
			def.ReasoningEffort = strings.TrimSpace(req.ReasoningEffort)
			def.Tools = strings.TrimSpace(req.Tools)
			if def.Tools == config.SubagentToolsPick {
				def.AllowedTools = req.AllowedTools
			} else {
				def.AllowedTools = nil
			}
			def.Continuable = req.Continuable
			if ref := strings.TrimSpace(req.Model); ref != "" {
				if persisted, err := s.persistedConfig(r.Context()); err == nil {
					if row, ok := config.ResolveModelRef(&persisted, "main", ref); ok {
						ref = strings.TrimSpace(row.ID)
					}
				}
				def.Model = ref
			} else {
				def.Model = ""
			}
		}
		cfg.Agents.Definitions[id] = def
		if err := s.validateLoadedRootForAgents(r.Context(), cfg); err != nil {
			return configBadRequest("%v", err)
		}
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writePrimaryAgentsListing(w, resolver)
}
```

**Replace with**：

```go
func (s *Server) handlePrimaryAgentUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	var req process.PrimaryAgentWrite
	if !decodePrimaryAgentBody(w, r, &req) {
		return
	}
	resolver, err := s.Env.UpdatePrimaryAgent(r.Context(), id, req)
	if err != nil {
		failConfigSection(w, sectionRefusal(err))
		return
	}
	writePrimaryAgentsListing(w, resolver)
}
```



删除（文件的最后一个函数）。引擎的拒绝带着自己的状态码回来，翻译它的函数接在后面：

**Find**（恰好出现一次）：

```go
func (s *Server) handlePrimaryAgentDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	active, err := s.activePrimarySummary()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var written config.Root
	err = s.withConfigSection(r.Context(), "agents", func(cfg *config.Root) error {
		if _, exists := cfg.Agents.Definitions[id]; !exists {
			return &configSectionError{status: http.StatusNotFound, msg: "agent not found"}
		}
		if id == active.ID {
			return configConflict("cannot delete the active primary agent")
		}
		if id == "main" {
			return configConflict("cannot delete the default primary agent")
		}
		delete(cfg.Agents.Definitions, id)
		written = *cfg
		return nil
	})
	if err != nil {
		failConfigSection(w, err)
		return
	}
	if err := s.adoptAgentWrite(r.Context(), id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resolver, err := config.NewResolver(s.Home, &written)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeAgentsJSON(w, primaryAgentsResponse{ActiveID: active.ID, Records: slashedPrimaryAgents(resolver.All())})
}
```

**Replace with**：

```go
func (s *Server) handlePrimaryAgentDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "method", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimSpace(ParamsFromContext(r.Context()).ByName("id"))
	resolver, err := s.Env.DeletePrimaryAgent(r.Context(), id)
	if err != nil {
		failConfigSection(w, sectionRefusal(err))
		return
	}
	writePrimaryAgentsListing(w, resolver)
}

// sectionRefusal carries an engine refusal onto the wire with the status it
// chose: the agent writes live in the engine (plan 506) and say how their own
// refusals read.
func sectionRefusal(err error) error {
	var refused *process.PrimaryAgentRefusal
	if errors.As(err, &refused) {
		return &configSectionError{status: refused.Status, msg: refused.Msg}
	}
	return err
}
```



最后是 `import`：`fmt` 和 `pkg/skill` 在这个文件里再没有别的用处，`errors` 是新来的：

**Find**（恰好出现一次）：

```go
import (
	"context"
	"encoding/json"
	"fmt"
	"io"
```

**Replace with**：

```go
import (
	"context"
	"encoding/json"
	"errors"
	"io"
```



**Find**（恰好出现一次）：

```go
	"github.com/forebrain-harness/forebrain-harness/pkg/skill"
```

**Replace with**：什么也不留——把 Find 那一整段删掉。



**Verify**：

```bash
gofmt -l pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/gateway
wc -l pkg/gateway/agents_api.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'PrimaryAgent|AgentRoster|AgentAPI' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 前两条无输出、exit 0。
- 第三条是 `649`（逐字节照抄所以是精确值）。
- 最后一条是 18 条 `--- PASS` 加一行 `ok`。**其中任何一条失败都按 STOP 处理**：那是引擎的回答和原来处理函数的回答不一样了，要修的是引擎文件，不是测试。

### Step 4: 收尾验证

```bash
gofmt -l pkg/process pkg/gateway
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/gateway ./pkg/run ./pkg/tui ./pkg/state
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/state ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做一次反证，证明那 15 条测试真的在量这次搬家。在 `pkg/process/primary_agents.go` 的 `DeletePrimaryAgent` 里找到这一行（**以 `if id == active.ID {` 开头，整个文件里只有这一处**），把 `==` 临时改成 `!=`，跑：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestPrimaryAgentDeleteKeepsTheActiveAndTheDefault'
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway -count=1 -run 'TestPrimaryAgentDeleteGuards'
```

两条都应当 `FAIL`——引擎自己的测试和网关那条没改过的测试同时发现“活跃的代理可以被删了”；改回去之后两条都 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实安装上看一眼（本计划干跑没有覆盖）：

1. web 的代理面板里新建一个主代理：列表里出现它，`<home>/workspaces/<id>/skills` 存在，`forebrain.yaml` 没有被改。
2. 切换到它，再切回 `main`；然后删除它：列表里消失，它拥有的目录和历史还在。
3. 删除当前活跃的代理、删除 `main`、把 id 取成 `explore`：页面上是和以前同一句拒绝。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/primary_agents.go pkg/process/primary_agents_test.go pkg/gateway/agents_api.go` 依次是 385、217、649（逐字节照抄所以是精确值）
- [ ] `grep -c 'type primaryAgentWriteRequest' pkg/gateway/agents_api.go` 返回 `0`
- [ ] `grep -c 'func derivedWorkspaceRoot(\|func sameWorkspaceRoot(' pkg/gateway/agents_api.go` 返回 `0`
- [ ] `grep -c 'func sectionRefusal(' pkg/gateway/agents_api.go` 返回 `1`
- [ ] Step 0 第十二条的那两处调用还在 `pkg/gateway/subagents_api.go` 里，文件本身没有被改
- [ ] Step 2 的 6 条新测试全部 PASS
- [ ] 网关那 15 条测试一条没有改，全部 PASS
- [ ] Step 4 的反证做过：改坏后两条都红，恢复后两条都绿
- [ ] `gofmt -l pkg/process pkg/gateway` 无输出
- [ ] `go vet` 对五个包 exit 0
- [ ] 七个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- 漂移检查列出了 `pkg/gateway/agents_api.go` 或 `pkg/gateway/subagents_api.go`。
- Step 0 的十一个签名检查里任何一条不是 `1`，或者改动之前网关那 18 条测试不是全绿。这是需要重新计划的信号，不是改 **Find** 块来适配的信号。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 3 之后网关 15 条测试里任何一条失败。**不要修改它们**。
- `pkg/architecture` 报任何一条。
- 你想改一条拒绝语、一个状态码、创建时建哪些目录，或者想在应答里多带点什么。那不是搬家，是行为变化，要另立计划。
- 你想顺手把切换主代理、共享子代理的路由也搬下去，或者现在就写主代理的工具。前者不在裁定里，后者是下一份计划。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **三个方法是改一个代理定义的唯一入口**。新的界面调它们，不要照着它们的检查再写一遍。要改一条规则，改 `pkg/process/primary_agents.go`，三个界面一起变。
- **两种拒绝，两条路**。写入自己的决定是 `*process.PrimaryAgentRefusal`，带着状态码；加载器自己的否决照旧是 `*state.InvalidSectionError`，从 `UpdateRootSection` 里出来。网关的 `failConfigSection` 两种都认，工具照它自己的方式回答。
- **共享子代理的路由还在网关**（`subagents_api.go` 的 `writeSharedSubagents`），它们经 `adoptAgentWrite`、`validateLoadedRootForAgents` 两个一行帮手用引擎的规则。哪天它们也下沉，删掉这两个帮手即可，引擎那边不用动。
- **采纳是写入的一部分**。`AdoptAgentWrite` 失败就是写入失败——别把它改成“尽力而为”：一次没被采纳的创建会回答成功，而下一次调用仍然说这个代理不存在。
- **明确推迟的后续项**：
  1. 主代理的工具：`forebrain_manage`（`kind: agents`）列出，`forebrain_manage_write` 创建、修改、删除；切换要单独设计——运行中的一轮里换掉运行器不是一句话的事。
  2. 切换本身下沉到引擎。

## Implementation Status

（执行者完成后填写：提交哈希、Step 4 反证的两次结果、七个包加 `pkg/architecture` 的结果、`./...` 全量的结果。）
