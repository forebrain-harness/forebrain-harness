# Plan 503: Hooks, through the conversation

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划经 `forebrain_manage_write`（hook_add/hook_remove）新增钩子操作，依赖内置工具，违反「禁止额外新增任何内置工具」。钩子能力由重写后的 [495](495-forebrain-guide-skill.md) 承接：网关在线走现有 `GET/PUT /api/hooks`，离线走 `fbconfig.py set-section --section hooks`（仅 command 钩子，写前把命令原样给用户看）。本计划核实的写路径（`env.UpdateRootSection(ctx,"hooks",…)`、`ValidateHookCommand`、事件＋匹配器＋命令指认一条钩子）仍成立并被 495 复用。不实施。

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
> [501](501-manage-kinds.md) and [502](502-model-services.md).** Every **Find** block
> below is the text as it stands *after all four have landed*. Step 0 refuses to
> start otherwise.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/process/manage_kinds.go pkg/config/hook_schema.go pkg/hook/runtime.go pkg/process/config_db.go`
> The first lines may list the files 499, 501 and 502 created or changed. Anything
> else means an in-scope file changed since this plan was written — compare the
> "Current state" excerpts against the live code before proceeding, and on a
> mismatch treat it as a STOP condition. An edit whose **Find** block does not
> occur exactly once is the same signal.
>
> **Do not widen this plan**: no hook type besides `command`, no `if` condition, no
> `once` / `async` switches, no per-agent or per-project hooks (they do not exist),
> no change to how the web hooks page or the terminal's `/config` panel writes them.

## Status

- **Priority**: P1 — owner 确认首版要覆盖“钩子”
- **Effort**: S
- **Risk**: MEDIUM — 加一个钩子等于“以后每次到了这个事件，自动在这台机器上跑一条命令”。本计划不降低这件事的危险性，它保证的是：命令原样出现在确认卡片上，而且只在用户点头之后才写入
- **Depends on**: [501](501-manage-kinds.md)（以及 497、499、[502](502-model-services.md)）
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版“代操作”一节里钩子的那一半
- **Category**: feature (agent capability)
- **Planned at**: commit `4f3cee6c`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按 497、499、501、502 的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上；主检出零写入）：按 497、499、501、502、本计划五份文档依次回放：前四份回放出它们的文件，再把本计划叠上去——两个新文件和 18 处 Find / Replace 是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 6 个文件与测试所用副本逐字节相同，回放出来的 30 个 Go 文件全部是 `gofmt` 干净的。用 `go test -overlay` 把五份计划的 Go 文件一起叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety` 五个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到；`go vet` 对六个包无输出；7 条新测试（引擎 4 条、工具 3 条）逐条 PASS；499、501、502 的测试在断言未改的前提下 PASS。反证成立，并且顺带验证了分层守卫：去掉询问之前那一道拒绝之后，写入时的第二道守卫仍然拦住了那次移除。测试只写配置段，不运行任何钩子。**没有跑的**：`./...` 全量；`pkg/architecture`（运行时读真实目录，overlay 覆盖不到）；以及 Test plan 一节需要真人的四条

## Why this matters

今天想让 forebrain 在每次工具调用之后自动跑一下格式化、或者在会话开始时自动拉起什么，用户得自己去 web 的钩子页填一行结构化配置。在会话里说“每次用完 Bash 之后跑 `npm test`”，模型只能教他怎么填。

本计划之后，模型调 `forebrain_manage_write`（`op: hook_add`），用户看到一张卡片，上面原样写着要在 `PostToolUse`（限定 `Bash`）上执行的命令；批准之后从下一轮起它自动运行。`hook_remove` 用同一条命令把它撤掉。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 只做 `command` 一种钩子：`hook_add`、`hook_remove` | 钩子有四种（`command`、`prompt`、`agent`、`http`，`pkg/config/hook_schema.go:12-15`）。对话里要加的绝大多数是命令；另外三种各有各的必填字段，值得各自单独设计 |
| 卡片上原样显示命令，不做任何概括 | 钩子无人值守地执行。用户要批准的正是这条命令本身 |
| 写入走 `env.UpdateRootSection(ctx, "hooks", …)`，由加载器自己的校验判定 | 和 web 钩子页同一条路（`pkg/gateway/api_extra.go:6693-6699`）：页面能存的这里都能存，页面拒绝的这里也拒绝 |
| 添加之前先过 `appcfg.ValidateHookCommand` 和事件名检查 | 在询问用户之前就把页面会拒绝的加法拒掉 |
| 事件是操作的 `name`；一条钩子由“事件 + 匹配器 + 命令”指认 | 钩子没有名字。web 的表格用的是行下标，对模型没有意义 |
| 移除时同一个事件上有多条钩子跑同一条命令，就拒绝，不替用户挑 | 它们可能只是超时不同。让模型挑一个是模型的选择，不是用户的 |
| 添加到已有的匹配器组末尾；一个新的匹配器是自己一组 | 和页面上“在一个组里再加一行”一致 |
| 同一条钩子（事件、匹配器、命令、超时都相同）已存在时判为“无需修改” | 不让用户为已经有的东西再点一次确认 |
| 清单里命令原样显示；其它三种钩子只报类型 | 提示词和 URL 里可能带着任何东西 |
| 写入后调 `SyncConfigFromDB` | 和 web 页面写完之后一样；运行中的会话在下一轮边界重建钩子运行时 |
| 别的类别的入参结构配给钩子操作、钩子的入参结构配给别的操作，都在工具层拒绝 | 同 502 的理由：配错的入参会被静默忽略 |

## Current state

### 钩子的数据形状与校验（`pkg/config/hook_schema.go`，都不改）

```go
type HookCommand struct {   // :25
	Type, Command, Prompt, URL, If, Shell string
	Timeout float64
	StatusMessage string
	Once, Async, AsyncRewake bool
	Model string
	Headers map[string]string
	AllowedEnvVars []string
}
type HookMatcher struct {   // :42
	Matcher string
	Hooks   []HookCommand
}
type HooksSettings map[string][]HookMatcher   // :47 —— 键是事件名
```

（上面是把字段并排写的缩略，便于看形状；字段的真实顺序和标签以源码为准。）

- `ValidateHookCommand`（`:54`）：类型不在四种之内 → `unsupported hook type: %s`；`Timeout < 0` → `hook timeout must be positive`；`command` 的命令为空 → `command hook requires command`；`Shell` 只能是空、`bash`、`powershell`。
- `ValidateHooksSettings`（`:143`）：事件名不认识 → `unsupported hook event: %s`。
- 事件一共十一个（`HookEventNames`，`:118`）：`PreToolUse`、`PermissionRequest`、`PostToolUse`、`PostToolUseFailure`、`Notification`、`UserPromptSubmit`、`SessionStart`、`PreCompact`、`PostCompact`、`Stop`、`SubagentStop`；`ValidHookEventName`（`:133`）判断一个名字在不在其中。
- 匹配器（`MatchHookMatcher`，`pkg/hook/runtime.go:199`）：空或 `*` 匹配全部；只由字母、数字、下划线、竖线组成的按“工具名或用竖线隔开的几个工具名”匹配（不分大小写）；其它写法当正则。
- 存储：`Root.Hooks`，是状态库 `fb_config` 里 `hooks` 那一段（`pkg/process/config_db.go:41-53` 的 `rootConfigSections`），全局一份，没有按代理或按项目的钩子。

### 502 留下的、本计划接上去的东西

- `pkg/run/manage_kinds.go`：四个类别各在 `kindOps`、`kindWords`、`kindTitle`、`kindSummaries` 里占一行；`kindDescriptions`、`kindFields` 各一块；`KindOperation{…, Skill, Agent, Model}`；`kindOperationOf` 里有两条“别的类别的入参结构”规则和 `case KindModels`；最后一个操作函数是 `modelOperationOf`。
- `pkg/run/manage_tools.go`：`ManageWriteInput` 的 `Op` 枚举到 `model_test`，入参结构有 `Skill`、`Model` 两个字段；`manageOperationOf` 里有一条“MCP 操作不接受别的类别的入参结构”的检查。
- `pkg/process/manage_kinds.go`：`kindAdmins` 登记表里目前只有 `run.KindModels: modelAdmin{}`。
- `pkg/run/manage_kinds_test.go` 的末尾是 `settingsChangesOf`。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestHook' -v` | 4 条，全部 `--- PASS` |
| 工具侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestHooks?' -v` | 3 条，全部 `--- PASS` |
| 之前的测试照旧 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1` | 两行 `ok` |
| 六个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/manage_hooks.go`（新建）
- `pkg/process/manage_hooks_test.go`（新建）
- `pkg/process/manage_kinds.go`（登记表加一个条目）
- `pkg/run/manage_kinds.go`、`pkg/run/manage_tools.go`、`pkg/run/manage_kinds_test.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/config/hook_schema.go`、`pkg/hook/*`：本计划只调用它们导出的函数。
- `prompt`、`agent`、`http` 三种钩子的添加；`if` 条件、`once`、`async`、`shell`、`allowed_env_vars`——web 钩子页和终端 `/config` 面板管这些。
- 定时任务、主代理：各自的计划。
- 三个界面的措辞：卡片还是 501 那一张，本计划不改任何 `.ts` 文件。
- `forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/503-hooks`，从**已经合入 497、499、501、502** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子——照抄即过格式门禁，不要在替换之后再跑 `gofmt -w` 去改别的行。

步骤的次序有讲究：先改工具的表和入参（不依赖引擎），再写引擎的文件（它用到工具那边新加的常量和入参结构）。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/process/manage_kinds.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c 'run.KindHooks' pkg/process/manage_kinds.go
grep -c 'func ValidateHooksSettings(hooks HooksSettings) error' pkg/config/hook_schema.go
grep -c 'func ValidHookEventName(name string) bool' pkg/config/hook_schema.go
grep -c 'func HookEventNames() \[\]string' pkg/config/hook_schema.go
grep -c 'func ValidateHookCommand(h HookCommand) error' pkg/config/hook_schema.go
grep -c 'func MatchHookMatcher(query, matcher string) bool' pkg/hook/runtime.go
ls pkg/process/manage_hooks.go pkg/process/manage_hooks_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1
```

**Verify**：

- 第一条只列出 499、501、502 自己创建或改动的文件。多出任何一个，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 第三条返回 `0`——钩子还没有登记。返回 `1` 就停下上报（这份计划已经落地过，或者被别的计划改过）。
- 第四到第七条每条都返回 `1`：本计划调用的四个函数签名一个字都没变。任何一条不是 `1`，停下上报，不要去改本计划的内联代码来“适配”。
- 第八条两行都是 `No such file or directory`。
- 最后一条两行 `ok`。

### Step 1: 工具的表里加上钩子

新建的操作常量：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
const (
	ManageOpModelAdd        = "model_add"
	ManageOpModelUpdate     = "model_update"
	ManageOpModelRemove     = "model_remove"
	ManageOpModelSetDefault = "model_set_default"
	ManageOpModelTest       = "model_test"
)
```

**Replace with**：

```go
const (
	ManageOpModelAdd        = "model_add"
	ManageOpModelUpdate     = "model_update"
	ManageOpModelRemove     = "model_remove"
	ManageOpModelSetDefault = "model_set_default"
	ManageOpModelTest       = "model_test"
)

// Hooks (plan 503).
const (
	ManageOpHookAdd    = "hook_add"
	ManageOpHookRemove = "hook_remove"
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
}
```



**Find**（恰好出现一次）：

```go
var kindTitle = map[string]string{
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
	KindModels: "Model service change",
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
}
```



**Find**（恰好出现一次）：

```go
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
}
```

**Replace with**：

```go
var kindSummaries = map[string]string{
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
	KindHooks:  "the hooks that run on their own at lifecycle events: add one that runs a shell command, or remove one",
}
```



入参结构 `HookSpec`，以及操作如何带上它：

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
}
```

**Replace with**：

```go
// HookSpec is what a hook's add or removal names. A hook runs unattended, so
// the command is shown on the card exactly as it will run.
type HookSpec struct {
	Command string   `json:"command" jsonschema_description:"The shell command the hook runs, exactly as in a terminal"`
	Matcher string   `json:"matcher,omitempty" jsonschema_description:"Which calls it is for: a tool name, or names joined with | (Bash|Edit). Empty means every call"`
	Timeout *float64 `json:"timeout,omitempty" jsonschema_description:"Seconds the command may take; leave it out for none"`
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
}
```



参数怎么变成操作——钩子的入参结构只能配给钩子的操作，技能的只能配给技能的：

**Find**（恰好出现一次）：

```go
	if in.Model != nil && kind != KindModels {
		return op, fmt.Errorf("%s is not an operation on a model service and takes no model", op.Op)
	}
```

**Replace with**：

```go
	if in.Model != nil && kind != KindModels {
		return op, fmt.Errorf("%s is not an operation on a model service and takes no model", op.Op)
	}
	if in.Hook != nil && kind != KindHooks {
		return op, fmt.Errorf("%s is not an operation on a hook and takes no hook", op.Op)
	}
	if in.Skill != nil && kind != KindSkills {
		return op, fmt.Errorf("%s is not a skill operation and takes no skill", op.Op)
	}
```



**Find**（恰好出现一次）：

```go
	case KindModels:
		return modelOperationOf(op, in)
```

**Replace with**：

```go
	case KindModels:
		return modelOperationOf(op, in)
	case KindHooks:
		return hookOperationOf(op, in)
```



**Find**（恰好出现一次）：

```go
	}
	return op, nil
}
```

**Replace with**：

```go
	}
	return op, nil
}

// hookOperationOf settles what a hook's operation names: the event is the
// name, and the spec the command — one to add, one to take away.
func hookOperationOf(op KindOperation, in ManageWriteInput) (KindOperation, error) {
	if in.Hook == nil || strings.TrimSpace(in.Hook.Command) == "" {
		return op, fmt.Errorf("%s needs hook.command: the shell command the hook runs", op.Op)
	}
	spec := *in.Hook
	spec.Matcher = strings.TrimSpace(spec.Matcher)
	spec.Command = strings.TrimSpace(spec.Command)
	op.Hook = &spec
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
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test,enum=hook_add,enum=hook_remove" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	// Skill is what a skill install names; Model is what a model service's
	// add or update names. An operation takes the spec of its own kind and
	// refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
```

**Replace with**：

```go
	// Each spec is what one kind's operation names: a skill install, a model service's
	// add or update, a hook's add or removal. An operation takes the spec of its own
	// kind and refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
	Hook  *HookSpec  `json:"hook,omitempty" jsonschema_description:"For hook_add and hook_remove only: the shell command the hook runs, and which calls it is for"`
```



MCP 的操作配上了别的类别的入参结构时照旧被拒绝，现在多一种：

**Find**（恰好出现一次）：

```go
	if in.Model != nil || in.Skill != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no model or skill: those belong to other kinds", in.Op)
	}
```

**Replace with**：

```go
	if in.Skill != nil || in.Model != nil || in.Hook != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no skill, model or hook: those belong to other kinds", in.Op)
	}
```



工具说明里点名各类别的两句：

**Find**（恰好出现一次）：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys"
```

**Replace with**：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys, hooks for the hooks that run on their own at lifecycle events"
```



**Find**（恰好出现一次）：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable) or a model service (model_add, model_update, model_remove, model_set_default, model_test)"
```

**Replace with**：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable), a model service (model_add, model_update, model_remove, model_set_default, model_test) or a hook (hook_add, hook_remove)"
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
```

- `gofmt -l` 无输出；第二条 `ok`（499、501、502 的测试原样通过）。

### Step 3: 引擎侧的回答

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_hooks.go -->
```go
package process

// Hooks: the actions the install runs on its own at lifecycle events, answered
// for the management tools (plan 503).
//
// A hook is one action run for the user at an event — before every tool call,
// after one fails, when a session starts. The set lives in one section of the
// state database and is global to the install: there is no per-agent and no
// per-project hook. The web hooks page writes that section whole; this file
// changes one action in it, and the loader's own validation judges the result
// exactly as it judges the page's write.
//
// Only a command hook can be added here, and nothing about it is summarised: a
// hook runs a shell command on the user's machine with nobody watching, so the
// card shows the command as it is stored and takes effect from the next turn.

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
	hookEffect       = "It runs on its own from the next turn on, in every conversation of this install."
	hookRemoveEffect = "It no longer runs from the next turn on."
)

// hookAdmin answers for the install's hooks.
type hookAdmin struct{}

// hookWords names a hook on a card: the command, and its timeout when it has
// one.
func hookWords(hook appcfg.HookCommand) string {
	words := "run \"" + strings.TrimSpace(hook.Command) + "\""
	if hook.Timeout > 0 {
		words += fmt.Sprintf(" (timeout %gs)", hook.Timeout)
	}
	return words
}

// hookPath is the card's name for a matcher group: the event, and the calls it
// is limited to when it is not limited to none.
func hookPath(event, matcher string) string {
	if matcher == "" || matcher == "*" {
		return "hook:" + event
	}
	return "hook:" + event + "/" + matcher
}

// hookGroup is the matcher group an operation names, as it stands in settings.
func hookGroup(settings appcfg.HooksSettings, event, matcher string) (appcfg.HookMatcher, int, bool) {
	for index, group := range settings[event] {
		if strings.TrimSpace(group.Matcher) == matcher {
			return group, index, true
		}
	}
	return appcfg.HookMatcher{}, 0, false
}

// hookNamed is the one command hook an operation names: an add's as it would
// be stored, a removal's by the command it runs.
func hookNamed(op run.KindOperation) (appcfg.HookCommand, error) {
	if op.Hook == nil {
		return appcfg.HookCommand{}, errors.New("the operation names no hook")
	}
	hook := appcfg.HookCommand{Type: appcfg.HookTypeCommand, Command: strings.TrimSpace(op.Hook.Command)}
	if op.Hook.Timeout != nil {
		hook.Timeout = *op.Hook.Timeout
	}
	// The schema's own rule, so an add the page would refuse is refused here
	// too, before anyone is asked.
	if err := appcfg.ValidateHookCommand(hook); err != nil {
		return appcfg.HookCommand{}, err
	}
	return hook, nil
}

// hookRuns reports whether a stored hook is the command hook an operation
// names: a removal matches on the command alone, whatever its timeout.
func hookRuns(stored, named appcfg.HookCommand) bool {
	return stored.Type == named.Type && strings.TrimSpace(stored.Command) == named.Command
}

func (hookAdmin) list(ctx context.Context, env *Environment) (map[string]any, error) {
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil {
		return nil, err
	}
	hooks := make([]map[string]any, 0)
	for _, event := range appcfg.HookEventNames() {
		for _, group := range cfg.Hooks[event] {
			for _, hook := range group.Hooks {
				entry := map[string]any{
					"event": event, "matcher": strings.TrimSpace(group.Matcher), "type": hook.Type,
					"timeout_seconds": hook.Timeout, "once": hook.Once, "async": hook.Async,
				}
				// A command is shown as it is stored, as on the card. A prompt
				// or a URL may hold anything, so only the type is said.
				if hook.Type == appcfg.HookTypeCommand {
					entry["command"] = hook.Command
				}
				hooks = append(hooks, entry)
			}
		}
	}
	return map[string]any{"hooks": hooks}, nil
}

func (a hookAdmin) plan(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	event := strings.TrimSpace(op.Name)
	if !appcfg.ValidHookEventName(event) {
		return run.KindPlan{}, fmt.Errorf("no hook event named %q: the events are %s", event, strings.Join(appcfg.HookEventNames(), ", "))
	}
	named, err := hookNamed(op)
	if err != nil {
		return run.KindPlan{}, err
	}
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.KindPlan{}, err
	}
	matcher := strings.TrimSpace(op.Hook.Matcher)
	group, _, _ := hookGroup(cfg.Hooks, event, matcher)
	path := hookPath(event, matcher)
	switch op.Op {
	case run.ManageOpHookAdd:
		for _, stored := range group.Hooks {
			if hookRuns(stored, named) && stored.Timeout == named.Timeout {
				return run.KindPlan{Changes: []run.SettingsChange{{
					Path: path, Before: hookWords(stored), After: hookWords(stored), Unchanged: true,
				}}, Effect: hookEffect}, nil
			}
		}
		return run.KindPlan{Changes: []run.SettingsChange{{Path: path, After: "add " + hookWords(named)}}, Effect: hookEffect}, nil
	case run.ManageOpHookRemove:
		var found []appcfg.HookCommand
		for _, stored := range group.Hooks {
			if hookRuns(stored, named) {
				found = append(found, stored)
			}
		}
		if len(found) == 0 {
			return run.KindPlan{}, fmt.Errorf("no hook on %s runs %q", path, named.Command)
		}
		if len(found) > 1 {
			// Two hooks on one event may run one command with different
			// timeouts; a removal that picked one of them by itself would be
			// the model's pick, not the user's.
			return run.KindPlan{}, fmt.Errorf("%d hooks on %s run %q, so the removal does not say which; remove them on the hooks page, where each is its own row",
				len(found), path, named.Command)
		}
		return run.KindPlan{Changes: []run.SettingsChange{{Path: path, Before: hookWords(found[0])}}, Effect: hookRemoveEffect}, nil
	default:
		return run.KindPlan{}, fmt.Errorf("no operation %q for hooks", op.Op)
	}
}

func (a hookAdmin) apply(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	plan, err := a.plan(ctx, env, op)
	if err != nil {
		return run.KindOutcome{}, err
	}
	named, err := hookNamed(op)
	if err != nil {
		return run.KindOutcome{}, err
	}
	if plan.Changes[0].Unchanged {
		return run.KindOutcome{Effect: plan.Effect, Entry: map[string]any{"event": op.Name, "command": named.Command}}, nil
	}
	event, matcher := strings.TrimSpace(op.Name), strings.TrimSpace(op.Hook.Matcher)
	err = env.UpdateRootSection(ctx, "hooks", func(cfg *appcfg.Root) error {
		if cfg.Hooks == nil {
			cfg.Hooks = appcfg.HooksSettings{}
		}
		group, index, found := hookGroup(cfg.Hooks, event, matcher)
		switch op.Op {
		case run.ManageOpHookAdd:
			group.Matcher = matcher
			group.Hooks = append(append([]appcfg.HookCommand(nil), group.Hooks...), named)
			if found {
				cfg.Hooks[event][index] = group
			} else {
				cfg.Hooks[event] = append(cfg.Hooks[event], group)
			}
		default:
			kept := make([]appcfg.HookCommand, 0, len(group.Hooks))
			removed := 0
			for _, stored := range group.Hooks {
				if hookRuns(stored, named) {
					removed++
					continue
				}
				kept = append(kept, stored)
			}
			if removed != 1 {
				return fmt.Errorf("the hook is no longer there to remove: %d on %s run %q", removed, hookPath(event, matcher), named.Command)
			}
			if len(kept) == 0 {
				cfg.Hooks[event] = append(cfg.Hooks[event][:index:index], cfg.Hooks[event][index+1:]...)
				if len(cfg.Hooks[event]) == 0 {
					delete(cfg.Hooks, event)
				}
			} else {
				group.Hooks = kept
				cfg.Hooks[event][index] = group
			}
		}
		return nil
	})
	if err != nil {
		return run.KindOutcome{}, err
	}
	// The section is read again at the turn boundary of every surface; this
	// is the web page's own adoption after its write.
	if err := env.SyncConfigFromDB(ctx); err != nil {
		return run.KindOutcome{}, err
	}
	entry := map[string]any{"event": event, "matcher": matcher, "command": named.Command}
	if op.Op == run.ManageOpHookRemove {
		entry["removed"] = true
	}
	return run.KindOutcome{Effect: plan.Effect, Entry: entry}, nil
}
```
<!-- END FILE: pkg/process/manage_hooks.go -->


把它登记进引擎的表：

`pkg/process/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
}
```

**Replace with**：

```go
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
	run.KindHooks:  hookAdmin{},
}
```



**Verify**：

```bash
gofmt -l pkg/process
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/process
```

- 两条都无输出、exit 0。

### Step 4: 引擎侧的测试

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_hooks_test.go -->
```go
package process

import (
	"context"
	"encoding/json"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/stretchr/testify/require"
)

func hookSecondsForTest(seconds float64) *float64 { return &seconds }

// hookFixture is the hook kind over a store in a temporary home.
type hookFixture struct {
	env *Environment
}

func hookAddForTest(event, matcher, command string, timeout *float64) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpHookAdd, Kind: run.KindHooks, Name: event,
		Hook: &run.HookSpec{Matcher: matcher, Command: command, Timeout: timeout}}
}

func hookRemoveForTest(event, matcher, command string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpHookRemove, Kind: run.KindHooks, Name: event,
		Hook: &run.HookSpec{Matcher: matcher, Command: command}}
}

// add stores a hook the way an approved add would.
func (f *hookFixture) add(t *testing.T, op run.KindOperation) run.KindOutcome {
	t.Helper()
	outcome, err := hookAdmin{}.apply(context.Background(), f.env, op)
	require.NoError(t, err)
	return outcome
}

func (f *hookFixture) plan(t *testing.T, op run.KindOperation) run.KindPlan {
	t.Helper()
	plan, err := hookAdmin{}.plan(context.Background(), f.env, op)
	require.NoError(t, err)
	return plan
}

func (f *hookFixture) refused(t *testing.T, op run.KindOperation, words string) {
	t.Helper()
	_, err := hookAdmin{}.plan(context.Background(), f.env, op)
	require.ErrorContains(t, err, words)
}

func (f *hookFixture) stored(t *testing.T) appcfg.HooksSettings {
	t.Helper()
	cfg, err := f.env.ComposedPersistedConfig(context.Background())
	require.NoError(t, err)
	return cfg.Hooks
}

// The list is every hook in the events' own order, a command shown as it is
// stored — and anything that is not a command known only by its type, because
// a prompt or a URL may hold a token.
func TestHookAdminListsCommandsAndOnlyTypes(t *testing.T) {
	f := &hookFixture{env: settingsAdminForTest(t).env}
	require.NoError(t, f.env.UpdateRootSection(context.Background(), "hooks", func(cfg *appcfg.Root) error {
		cfg.Hooks = appcfg.HooksSettings{
			"Stop": {{Hooks: []appcfg.HookCommand{{Type: appcfg.HookTypeHTTP, URL: "https://hooks.example.invalid/x?token=secret-token-123"}}}},
			"PreToolUse": {
				{Hooks: []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: "make lint"}}},
				{Matcher: "Bash", Hooks: []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: "npm test", Timeout: 30, Async: true}}},
			},
		}
		return nil
	}))

	entries, err := hookAdmin{}.list(context.Background(), f.env)
	require.NoError(t, err)
	hooks := entries["hooks"].([]map[string]any)
	require.Len(t, hooks, 3)
	require.Equal(t, "PreToolUse", hooks[0]["event"], "the events come in the schema's own order")
	require.Equal(t, map[string]any{
		"event": "PreToolUse", "matcher": "", "type": "command", "command": "make lint", "timeout_seconds": float64(0), "once": false, "async": false,
	}, hooks[0])
	require.Equal(t, "Bash", hooks[1]["matcher"])
	require.Equal(t, "npm test", hooks[1]["command"])
	require.Equal(t, "Stop", hooks[2]["event"])
	_, hasCommand := hooks[2]["command"]
	require.False(t, hasCommand, "an http hook is known by its type only")
	raw, err := json.Marshal(entries)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "secret-token-123")
}

// An add is settled before anyone is asked: the card carries the command as
// it will run, and an add the page would refuse is refused here first.
func TestHookAddIsSettledBeforeItIsAskedAbout(t *testing.T) {
	f := &hookFixture{env: settingsAdminForTest(t).env}

	plan := f.plan(t, hookAddForTest("PreToolUse", "Bash", " npm test ", hookSecondsForTest(60)))
	require.Equal(t, []run.SettingsChange{{Path: "hook:PreToolUse/Bash", After: `add run "npm test" (timeout 60s)`}}, plan.Changes)
	require.Equal(t, hookEffect, plan.Effect)
	plan = f.plan(t, hookAddForTest("SessionStart", "", "echo started", nil))
	require.Equal(t, []run.SettingsChange{{Path: "hook:SessionStart", After: `add run "echo started"`}}, plan.Changes)
	require.Empty(t, f.stored(t), "planning stored nothing")

	for _, tc := range []struct {
		op    run.KindOperation
		words string
	}{
		{hookAddForTest("BeforeEachTurn", "", "x", nil), `no hook event named "BeforeEachTurn": the events are PreToolUse,`},
		{hookAddForTest("PreToolUse", "", "  ", nil), "command hook requires command"},
		{hookAddForTest("PreToolUse", "", "x", hookSecondsForTest(-1)), "hook timeout must be positive"},
		{run.KindOperation{Op: run.ManageOpHookAdd, Kind: run.KindHooks, Name: "Stop"}, "the operation names no hook"},
	} {
		f.refused(t, tc.op, tc.words)
	}

	// The same hook again is no change at all; the same command with another
	// timeout is another hook.
	f.add(t, hookAddForTest("PreToolUse", "Bash", "npm test", hookSecondsForTest(60)))
	plan = f.plan(t, hookAddForTest("PreToolUse", " Bash ", "npm test", hookSecondsForTest(60)))
	require.True(t, plan.Changes[0].Unchanged, "%+v", plan.Changes)
	plan = f.plan(t, hookAddForTest("PreToolUse", "Bash", "npm test", hookSecondsForTest(90)))
	require.Equal(t, []run.SettingsChange{{Path: "hook:PreToolUse/Bash", After: `add run "npm test" (timeout 90s)`}}, plan.Changes)
}

// An approved add is stored in the section, appended to the group it names and
// in the order it was approved; a matcher of its own is a group of its own.
func TestHookApplyAddAppendsToItsGroup(t *testing.T) {
	f := &hookFixture{env: settingsAdminForTest(t).env}

	outcome := f.add(t, hookAddForTest("PreToolUse", "Bash", "npm test", nil))
	require.Equal(t, map[string]any{"event": "PreToolUse", "matcher": "Bash", "command": "npm test"}, outcome.Entry)
	require.Equal(t, hookEffect, outcome.Effect)
	f.add(t, hookAddForTest("PreToolUse", "Bash", "make lint", nil))
	f.add(t, hookAddForTest("PreToolUse", "", "echo every tool", nil))

	groups := f.stored(t)["PreToolUse"]
	require.Len(t, groups, 2)
	require.Equal(t, "Bash", groups[0].Matcher)
	require.Equal(t, []appcfg.HookCommand{
		{Type: appcfg.HookTypeCommand, Command: "npm test"},
		{Type: appcfg.HookTypeCommand, Command: "make lint"},
	}, groups[0].Hooks)
	require.Equal(t, "", groups[1].Matcher)
	require.Equal(t, []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: "echo every tool"}}, groups[1].Hooks)
}

// A removal names one hook by the command it runs. Two that run one command
// are not the model's to pick between, and the group goes when its last hook
// does.
func TestHookRemoveNamesOneHookAndRefusesToPick(t *testing.T) {
	f := &hookFixture{env: settingsAdminForTest(t).env}
	f.add(t, hookAddForTest("PreToolUse", "Bash", "npm test", hookSecondsForTest(30)))
	f.add(t, hookAddForTest("PreToolUse", "Bash", "make lint", nil))
	f.add(t, hookAddForTest("Stop", "", "notify-done", nil))

	f.refused(t, hookRemoveForTest("PreToolUse", "Bash", "pytest"), `no hook on hook:PreToolUse/Bash runs "pytest"`)
	plan := f.plan(t, hookRemoveForTest("PreToolUse", " Bash ", "npm test"))
	require.Equal(t, []run.SettingsChange{{Path: "hook:PreToolUse/Bash", Before: `run "npm test" (timeout 30s)`}}, plan.Changes)
	require.Equal(t, hookRemoveEffect, plan.Effect)

	outcome, err := hookAdmin{}.apply(context.Background(), f.env, hookRemoveForTest("PreToolUse", "Bash", "npm test"))
	require.NoError(t, err)
	require.Equal(t, true, outcome.Entry["removed"])
	require.Equal(t, hookRemoveEffect, outcome.Effect)
	groups := f.stored(t)["PreToolUse"]
	require.Len(t, groups, 1, "the group keeps its other hook")
	require.Equal(t, []appcfg.HookCommand{{Type: appcfg.HookTypeCommand, Command: "make lint"}}, groups[0].Hooks)

	// Removing the last hook of a group removes the group, and the last group
	// of an event removes the event.
	_, err = hookAdmin{}.apply(context.Background(), f.env, hookRemoveForTest("PreToolUse", "Bash", "make lint"))
	require.NoError(t, err)
	stored := f.stored(t)
	require.NotContains(t, stored, "PreToolUse")
	require.Contains(t, stored, "Stop")

	// Two hooks that run one command are not told apart by the model.
	f.add(t, hookAddForTest("Stop", "", "notify-done", hookSecondsForTest(5)))
	_, err = hookAdmin{}.apply(context.Background(), f.env, hookRemoveForTest("Stop", "", "notify-done"))
	require.ErrorContains(t, err, "2 hooks on hook:Stop run \"notify-done\", so the removal does not say which")
	f.refused(t, hookRemoveForTest("Stop", "", "notify-done"), "does not say which")
}
```
<!-- END FILE: pkg/process/manage_hooks_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestHook' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 4 条 `--- PASS`，最后一行 `ok`。

### Step 5: 工具侧的测试

追加在 `pkg/run/manage_kinds_test.go` 的末尾（接在 `settingsChangesOf` 后面）：

`pkg/run/manage_kinds_test.go`：

**Find**（恰好出现一次）：

```go
	return changes
}
```

**Replace with**：

```go
	return changes
}

// kindPortFake is the composition root's part of the port for one kind, with
// none of the engine behind it: it records what it was asked and returns what
// a test chose.
type kindPortFake struct {
	manageAdminFake
	kind    string
	plan    KindPlan
	planErr error
	outcome KindOutcome
	planned []KindOperation
	applied []KindOperation
}

func (f *kindPortFake) ListKind(_ context.Context, kind string) (map[string]any, error) {
	if kind != f.kind {
		return nil, errors.New("the fake knows no kind named " + kind)
	}
	return map[string]any{f.kind: []map[string]any{{"event": "PreToolUse", "command": "npm test"}}}, nil
}

func (f *kindPortFake) PlanKind(_ context.Context, op KindOperation) (KindPlan, error) {
	f.planned = append(f.planned, op)
	return f.plan, f.planErr
}

func (f *kindPortFake) ApplyKind(_ context.Context, op KindOperation) (KindOutcome, error) {
	f.applied = append(f.applied, op)
	return f.outcome, nil
}

// registerKindPortToolsForTest registers both tools over one kind's port fake,
// with the hook and the full-access predicate a test chooses.
func registerKindPortToolsForTest(t *testing.T, admin ManageAdmin, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool) {
	t.Helper()
	st := tool.NewState()
	if hook != nil {
		st.SetActionHook(hook)
	}
	collector := &toolCollector{}
	if err := RegisterManageTools(collector, st, admin, nil, nil, "/project/dir", fullAccess); err != nil {
		t.Fatalf("RegisterManageTools: %v", err)
	}
	return collector.byName(manageToolName), collector.byName(manageWriteToolName)
}

// The read lists hooks with their commands, and describes what a change to
// one may name — the events among them.
func TestHooksAreListedAndDescribed(t *testing.T) {
	read, _ := registerKindPortToolsForTest(t, &kindPortFake{kind: KindHooks}, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"hooks"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	hooks := kindListedForTest(t, exec.Result.(string), "hooks")
	if len(hooks) != 1 || hooks[0]["command"] != "npm test" {
		t.Fatalf("hooks = %v", hooks)
	}
	exec, err = read.Execute(context.Background(), `{"action":"describe","kind":"hooks"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	for _, wanted := range []string{`"kind":"hooks"`, ManageOpHookAdd, ManageOpHookRemove, "hook.command", "PreToolUse", "SessionStart"} {
		if !strings.Contains(exec.Result.(string), wanted) {
			t.Fatalf("describe does not carry %s:\n%s", wanted, exec.Result)
		}
	}
}

// A hook's add is asked about on the engine's own line — the command as it
// will run — and stored through the port once it is approved. The event is
// the name and the spec is trimmed on the way.
func TestHookAddAsksOnTheCommandThenStores(t *testing.T) {
	const effect = "It runs on its own from the next turn on."
	admin := &kindPortFake{kind: KindHooks,
		plan:    KindPlan{Changes: []SettingsChange{{Path: "hook:PreToolUse/Bash", After: `add run "npm test"`}}, Effect: effect},
		outcome: KindOutcome{Effect: effect, Entry: map[string]any{"event": "PreToolUse", "command": "npm test"}}}
	hook := &approvalRaisingHook{}
	_, write := registerKindPortToolsForTest(t, admin, hook.hook, nil)
	arguments := `{"op":"hook_add","name":" PreToolUse ","hook":{"matcher":" Bash ","command":" npm test ","timeout":60}}`

	var rae *tool.RequiresActionError
	if _, err := write.Execute(context.Background(), arguments); !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if len(admin.planned) != 1 || len(admin.applied) != 0 {
		t.Fatalf("planned %+v, applied %+v; asking must plan and not apply", admin.planned, admin.applied)
	}
	planned := admin.planned[0]
	if planned.Op != ManageOpHookAdd || planned.Kind != KindHooks || planned.Name != "PreToolUse" ||
		planned.Hook == nil || planned.Hook.Matcher != "Bash" || planned.Hook.Command != "npm test" || *planned.Hook.Timeout != 60 {
		t.Fatalf("the engine was asked to plan %+v", planned)
	}
	if stringFromTestAny(hook.last["title"]) != "Hook change" || stringFromTestAny(hook.last["justification"]) != effect ||
		len(settingsChangesOf(hook.last["changes"])) != 1 {
		t.Fatalf("the question must carry the engine's line, the kind's title and its sentence: %v", hook.last)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || hook.called() != 1 || !strings.Contains(exec.Result.(string), `"event":"PreToolUse"`) {
		t.Fatalf("applied %+v, asked %d times, result %s; want one apply, one question, the engine's entry", admin.applied, hook.called(), exec.Result)
	}
}

// A hook operation without a command names nothing; and a spec of another
// kind, or a hook's spec on another kind's operation, is refused before the
// engine is consulted.
func TestHookOperationsRefuseWhatTheyCannotName(t *testing.T) {
	asked := 0
	counting := func(context.Context, string, any) (string, bool, error) { asked++; return "a", true, nil }
	admin := &kindPortFake{kind: KindHooks}
	_, write := registerKindPortToolsForTest(t, admin, counting, nil)
	for name, arguments := range map[string]string{
		"no spec":                `{"op":"hook_add","name":"PreToolUse"}`,
		"no command":             `{"op":"hook_add","name":"PreToolUse","hook":{"matcher":"Bash"}}`,
		"no event":               `{"op":"hook_remove","hook":{"command":"npm test"}}`,
		"an MCP op with a hook":  `{"op":"mcp_remove","name":"web","hook":{"command":"npm test"}}`,
		"a model op with a hook": `{"op":"model_update","name":"llm-1","model":{"model":"gpt"},"hook":{"command":"npm test"}}`,
		"a hook op with a model": `{"op":"hook_add","name":"PreToolUse","hook":{"command":"npm test"},"model":{"model":"gpt"}}`,
		"a hook op with a skill": `{"op":"hook_remove","name":"PreToolUse","hook":{"command":"npm test"},"skill":{"source":"a/b"}}`,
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
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestHooks?' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- `gofmt -l` 无输出；第二条 3 条 `--- PASS`，最后一行 `ok`。

### Step 6: 收尾验证

```bash
gofmt -l pkg/process pkg/run
CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety ./pkg/architecture -count=1
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1
git status --porcelain
```

- 第一条无输出；第二条 exit 0。
- 第三、四条全部 `ok`。
- `git status --porcelain` 只列 Scope 里的路径。

再做一次反证：在 `pkg/process/manage_hooks.go` 的 `plan` 里把 `if len(found) > 1 {` 这一行（**整个文件里只有这一处**）临时改成 `if len(found) > 2 {`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestHookRemoveNamesOneHookAndRefusesToPick'
```

应当 `FAIL`：`plan` 里那一道拒绝被去掉之后，写入时的第二道守卫仍然拦住了这次移除、什么都没写，测试报 `Error "the hook is no longer there to remove: 2 on hook:Stop …" does not contain …`；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. 在一个 Node 项目里说“每次 Bash 跑完之后执行一下 `npm test`，超时 60 秒”。模型先调 `forebrain_manage`（`kind: hooks`），再调 `forebrain_manage_write`（`op: hook_add`，`name: PostToolUse`）。卡片上是 `hook:PostToolUse/Bash: (unset) → add run "npm test" (timeout 60s)` 和“从下一轮起自动运行”。批准之后，下一轮里一次 Bash 调用结束后测试真的跑了。
2. 说“把刚才那个钩子去掉”：卡片上写着要撤掉的那条命令；批准之后不再运行。
3. 一个不认识的事件名、一条空命令、一个负的超时：都在出卡片之前被拒绝，拒绝的理由是页面会给出的那一句。
4. web 钩子页里能看到这个钩子，和在页面上添的一模一样。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/manage_hooks.go pkg/process/manage_hooks_test.go` 依次是 228、182（逐字节照抄所以是精确值）
- [ ] `grep -c 'run.KindHooks:  hookAdmin{}' pkg/process/manage_kinds.go` 返回 `1`
- [ ] `grep -c 'enum=hook_add' pkg/run/manage_tools.go` 返回 `1`；`grep -c 'Hook  \*HookSpec' pkg/run/manage_tools.go` 返回 `1`
- [ ] Step 4 的 4 条、Step 5 的 3 条新测试全部 PASS
- [ ] Step 6 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run` 无输出
- [ ] `go vet` 对四个包 exit 0
- [ ] 六个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的四条签名检查里任何一条不是 `1`。这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查列出了 Scope 和签名检查所列文件之外的改动。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 2 之后 499、501、502 的任何一条测试失败。**不要修改它们的断言**。
- `pkg/architecture` 报任何一条。
- `pkg/process` 的钩子测试发起了一次真实的 shell 执行。测试只写配置段，不运行任何钩子；如果有一条测试跑了命令，是测试写错了。
- 你想加 `prompt`、`agent`、`http` 钩子，或 `if`、`once`、`async`；想让卡片把命令概括掉；想让一条钩子不经确认就写入。
- 你想去改 `pkg/config/hook_schema.go`、`pkg/hook/*` 或 web 钩子页的处理函数。本计划只调用它们。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **钩子没有名字**。指认一条钩子靠“事件 + 匹配器 + 命令”；`hookGroup` 和 `hookRuns` 是这两层。想在对话里改一条钩子的超时，现在是“撤掉再加”。
- **两条钩子跑同一条命令时，移除被拒绝**。这是有意的：让模型替用户挑一个是替用户做了一个他没做的决定。web 钩子页按行下标编辑，没有这个问题。
- **校验只有一处**。`hookNamed` 调的是 schema 自己的 `ValidateHookCommand`；写入时加载器还会再判一次。不要在这里复制规则。
- **清单一律不显示提示词和 URL**。这两种钩子可能带着任何东西；要显示它们之前先想清楚这一点。
- **明确推迟的后续项**：
  1. 另外三种钩子类型，以及 `if`、`once`、`async`。
  2. 直接修改一条已有钩子的某个字段。
  3. 终端卡片上给这些行配中文标签——与 497 的推迟项是同一件事。

## Implementation Status

（执行者完成后填写：提交哈希、Step 6 反证的两次结果、六个包加 `pkg/architecture` 的结果、`./...` 全量的结果。）
