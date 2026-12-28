# Plan 502: Model services and their API keys, through the conversation

- **Generated and delivered by**: qoqo/Qwen4-Max@xhigh
- **Review rounds**: 0
- **Last review conclusion**: none

> **REJECTED（2026-12-27，owner 硬性要求评审）**：本计划经 `forebrain_manage`（kind models）新增模型服务操作，依赖内置工具，违反「禁止额外新增任何内置工具」。模型服务能力由重写后的 [495](495-forebrain-guide-skill.md) 承接：网关在线走现有 `/api/llm-models`（含 test/default），离线给手动路径（`/connect`、web 模型页）——行的身份规范化与 key 校验是引擎逻辑，不做手插。本计划核实的 `UpsertLLMModel`/`LLMModelHeld`/`fb_llm_models` 身份唯一性事实仍成立并被 495 复用。不实施。

> **Executor instructions**: Follow this plan step by step. The complete final text
> of every file you create is inlined below — install it **exactly as written**.
> Every edit to an existing file is given as one **Find** block (text that occurs
> exactly once) and one **Replace with** block. Run every verification command and
> confirm the expected result before moving to the next step. If anything in the
> "STOP conditions" section occurs, stop and report — do not improvise. When done,
> update the status row for this plan in `plans/README.md` — unless a reviewer
> dispatched you and told you they maintain the index.
>
> **This plan sits on top of [497](497-settings-tools.md), [499](499-mcp-server-tools.md)
> and [501](501-manage-kinds.md).** Every **Find** block below is the text as it
> stands *after all three have landed*: 501 is where the management tools gained
> kinds. Step 0 refuses to start when it has not.
>
> **Drift check (run first)**:
> `git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/run/manage_kinds_test.go pkg/process/manage_kinds.go pkg/process/llm_models.go pkg/config/llm_models.go pkg/config/agent_llm.go pkg/state/config_store.go`
> The first lines may list the files 499 and 501 created or changed. Anything else
> means an in-scope file changed since this plan was written — in particular
> `pkg/process/llm_models.go`, which another plan in flight edits. In that case run
> the six signature checks in Step 0 and read "Current state" against the live code
> before proceeding; on a mismatch treat it as a STOP condition. An edit whose
> **Find** block does not occur exactly once is the same signal.
>
> **Do not widen this plan**: no capability fields, no request parameters, no
> custom protocol, no sign-in providers, no change to the web models page's own
> handlers, and no edit to any function this plan calls.

## Status

- **Priority**: P1 — owner 确认首版要覆盖“添加模型服务和 API Key”
- **Effort**: M
- **Risk**: MEDIUM — 两样别处没有的东西：工具的参数里带着明文 key；添加之后真的会向模型服务发一条消息。key 不进卡片、不进结果、不进清单，靠的是本计划自己的三层；网络请求只在用户批准之后发生
- **Depends on**: [501](501-manage-kinds.md)（以及它所依赖的 497、499）
- **Blocks**: [495](495-forebrain-guide-skill.md) 修订版“代操作”一节里模型服务的那一半
- **Category**: feature (agent capability)
- **Planned at**: commit `4f3cee6c`, 2026-12-13
- **Advisor dry run 2026-12-13**（全部在仓库之外：按 497、499、501 的文档回放出它们的文件，再把本计划叠上去，用 `go test -overlay` 叠加到 `4f3cee6c` 的构建上；网络请求在测试里被替换成一个计数器；主检出零写入）：按 497、499、501、本计划四份文档依次回放：前三份回放出它们的文件，再把本计划叠上去——两个新文件和 19 处 Find / Replace 是从**组装后的这份文档**里原样抽出来的，每一处都恰好命中一次，每一处替换文本写出来就通过 `gofmt`；本计划动到的 6 个文件与测试所用副本逐字节相同。用 `go test -overlay` 把四份计划的 Go 文件一起叠加到 `4f3cee6c` 的构建上：`./pkg/process`、`./pkg/run`、`./pkg/gateway`、`./pkg/tool`、`./pkg/safety` 五个包**全量**通过；`./pkg/tui` 全量只挂 `TestEveryBuiltInToolHasAnApprovalTitle`——它在运行时读真实的 TS 措辞表，overlay 覆盖不到；`go vet` 对六个包无输出；9 条新测试（引擎 6 条、工具 3 条）逐条 PASS；499 和 501 的测试在断言未改的前提下 PASS。网络请求在测试里被替换成一个计数器，没有任何测试真的发请求。干跑抓到并修掉了计划自身的四处问题：更新路径里把文本字段当成了指针（照抄即编译失败）；“添加时不给任何字段”没有在工具层被拒绝；一条测试断言了手工搭的环境里观察不到的配置同步（引擎自己的设计，已在计划里写明）；一处追加测试的替换文本少一个空行。**没有跑的**：`./...` 全量；`pkg/architecture`（运行时读真实目录，overlay 覆盖不到）；“写入后下一轮生效”在真实界面上的验证——`SyncConfigFromDB` 对手工搭的环境是空操作；以及 Test plan 一节需要真人的六条

## Why this matters

今天用户想让 forebrain 多用一个模型，只有两条路：去 web 的模型页填表，或者在终端里走一遍 `/connect`。在会话里说“加一个 DeepSeek 的模型服务，key 是这个”，模型只能把步骤复述一遍。

本计划之后，模型会这样做完它：调 `forebrain_manage`（`kind: models`）看现在有哪些，再调 `forebrain_manage_write`（`op: model_add`）。用户看到一张卡片，写着提供方、模型名、地址、协议路径、`api_key` 已设置，以及一句“保存后会向这个模型发一条短消息检查 key”。批准之后模型服务被写入，forebrain 用它发一条消息，结果里写着通没通。从下一轮起它能被选到。

同一个工具还能改（`model_update`，包括换 key）、删（`model_remove`）、设成某个代理的默认（`model_set_default`）、单独检查一次（`model_test`）。

## 设计裁定（执行时不要重开）

| 裁定 | 理由 |
| --- | --- |
| 添加走 `UpsertLLMModel`——命令行配置和 `/connect` 用的同一个函数 | 代理添加的模型，和用户手工添加的模型过同一套校验 |
| 添加之前先查重，同一个端点已有行就拒绝 | `UpsertLLMModel` 按身份认行：已有的会被就地更新。一次“添加”悄悄替换掉一个已有的模型服务，不是用户要的（web 的新建对话框也是这样拒绝的） |
| 按 id 修改走存储层自己的读改写，不走 `UpsertLLMModel` | 同一个原因的反面：改了模型名或地址的更新，在 upsert 眼里是一个新身份，会在旧行旁边再加一行 |
| 登录订阅的提供方不由工具添加、修改或检查 | 这类行的凭据是一次登录，不是一个 key。引擎自己的话是 “add this model by signing in to its subscription”，所以工具指向 `/connect` |
| 只暴露五个字段和一个开关：`provider`、`model`、`base_url`、`api_path`、`api_key`、`subagent_allowed` | web 的模型页还能改能力项、请求参数、自定义协议——那些是页面的活，对话里没有人会报一串能力项 |
| 存储之后检查一次；检查失败不等于保存失败 | `ProbeLLMModel` 发一条最多 16 个 token 的消息（`probeTimeout` 20 秒，`pkg/process/llm_models.go:906`）。它的失败句子是 curated 的，不带 key 也不带 URL（`probeFailure`）。结果写 `check: ok` 或 `check: failed: …`，行已经在库里 |
| `model_test` 自己有一张卡片 | 它拿着存着的 key 去发请求，所以和写入一样要用户点头 |
| 删除之前先问两道守卫 | `LLMModelRefusalFor`：某个代理的默认模型、或某个固定引用（评审、评估器、子代理定义）指着的行不能删。拒绝语就是守卫自己的句子 |
| 写入之后调 `SyncConfigFromDB` | 这是“下一轮生效”的机制本身（`pkg/process/config_db.go:841`）；web 的模型页写完也调它 |
| `model_add` 不带 `name`——行的 id 是入库时生成的；`model_set_default` 用 `agent` 指明哪个代理，留空是 `main` | 和 `SetAgentDefaultModel` 的规则一致：`main` 没有定义会被创建，别的名字必须已经存在 |
| key 不进卡片、不进结果、不进清单 | 卡片会入库，结果会进模型上下文。清单只说 `key_set`；变更只说 `set` / `changed` |
| web 模型页的新建和编辑走网关自己的一套更严的校验并直接写库（`llmModelFromWrite`，`pkg/gateway/models_api.go:1160` 一带），本计划不动它 | 两条路径并存是现状。统一它们是另一份计划的事；这里保证的是“工具这条路和命令行配置同源” |
| 别的类别的入参结构配给模型操作、或模型的入参结构配给别的操作，都在工具层被拒绝 | 501 的分派靠 `op` 的前缀；配错的入参会被静默忽略，调用方却以为它发出去了 |

## Current state

### 本计划调用的函数（都不改）

| 函数 | 位置 | 用途 |
| --- | --- | --- |
| `UpsertLLMModel(ctx, db, in LLMModelInput) (string, error)` | `pkg/process/llm_models.go:598` | 按身份插入或更新，返回行的 id。校验顺序：提供方 → 模型名 → 非登录提供方必须有 `base_url` → 查已持有的行 → 非登录提供方必须有 key |
| `LLMModelHeld(ctx, db, provider, model, baseURL, apiPath) (state.LLMModel, bool, error)` | `:560` | 这个安装是否已经持有同一端点的行。内部先做身份规范化 |
| `DeleteLLMModel(ctx, db, cfg, id) error` | `:888` | 删一行；先过 `LLMModelRefusalFor` 的两道守卫 |
| `LLMModelRefusalFor(cfg, id) *LLMModelRefusal` | `:860` | 会拒绝这次删除的引用；没有则返回 nil。`Error()` 是给每个界面读的那一句 |
| `SetAgentDefaultModel(ctx, db, agentName, modelID) error` | `:786` | 写 `agents.definitions.<agent>.default_model`；行必须存在，`main` 之外的代理必须已定义 |
| `ProbeLLMModel(ctx, in LLMModelInput) error` | `:925` | 发一条短消息；登录提供方直接报错 `sign-in models are checked by signing in` |
| `appcfg.NormalizeLLMModelIdentity(provider, model, baseURL, apiPath)` | `pkg/config/llm_models.go:61` | 提供方转小写，模型名去空白，地址去尾部斜杠，路径补前导斜杠；空路径补成协议的默认路径 |
| `appcfg.CredentialsBackedProvider(provider)` | `pkg/config/agent_llm.go:334` | 这个提供方是不是靠登录（`chatgpt`、`opencode` 等） |
| `appcfg.ModelDefaultAgents(root, id)`、`appcfg.ModelPins(root, id)` | `:155`、`:219` | 哪些代理以它为默认；哪些设置固定引用它 |
| `state.LLMModelStore` 的 `List`、`Get`、`FindByIdentity`、`Create`、`Update` | `pkg/state/config_store.go:634-729` | 行的类型是 `state.LLMModel`（`:425`）；找不到的行报 `state.ErrLLMModelNotFound`（`:547`） |
| `(env).SyncConfigFromDB(ctx)` | `pkg/process/config_db.go:841` | 重新读配置、指纹变了才应用。**对手工搭的环境是空操作**——它只在真实界面使用的环境里合成（`:844-849` 的注释） |

### 两条容易踩的规则

- **存储层在每次写入时也会规范化这一行**（`NormalizeLLMModelIdentity(&m)`，`pkg/state/config_store.go:560`，`Create` 和 `Update` 都调它）。所以一次更新之后，行里的路径永远是规范化过的那个——一条早年存下、路径为空的行，会在第一次被更新时得到默认路径。卡片上会把它列为一次变更，因为它的确是一次变更。
- **`Create` 和 `Update` 自己也拒绝身份撞车**（`state.ErrLLMModelExists`）。本计划在询问用户之前先用更明白的话拒绝一次；存储层那一道是兜底。

### 501 留下的、本计划接上去的东西

- `pkg/run/manage_kinds.go`：`kindOps`、`kindWords`、`kindTitle`、`kindSummaries` 四张表；`kindDescriptions`、`kindFields`；`KindOperation{Op, Kind, Name, Skill}`；`kindOperationOf`。
- `pkg/run/manage_tools.go`：`ManageWriteInput{Op, Name, Layer, Agent, …, Skill}`；`manageKindsRead`、`manageKindsWrite` 两句常量。
- `pkg/process/manage_kinds.go`：`kindAdmin` 接口（`list`、`plan`、`apply`）和登记表 `kindAdmins`，501 落地后它是空的。
- `pkg/run/manage_kinds_test.go` 的末尾是 `TestSkillListClipsALongDescription`；本计划的测试追加在它后面。

## Commands you will need

全部在隔离 worktree 里跑，测试一律用一次性 home。先从主检出复制 `third_party/`。

| 用途 | 命令 | 成功时 |
| --- | --- | --- |
| 引擎侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestModel' -v` | 6 条，全部 `--- PASS` |
| 工具侧的新测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestModel' -v` | 3 条，全部 `--- PASS` |
| 之前的测试照旧 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1 -run 'TestManage|TestLSP|TestSkillToggle|TestSkillInstall|TestSkillList|TestKind|TestSettings'` | `ok` |
| 六个包全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/tool ./pkg/safety -count=1` | 全部 `ok` |
| 架构守卫 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1` | `ok` |
| 格式 | `gofmt -l pkg/process pkg/run` | 无输出 |
| vet | `CGO_ENABLED=1 go vet -tags fts5 ./pkg/process ./pkg/run ./pkg/gateway ./pkg/tui` | exit 0 |
| 全量 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./... -count=1` | 全部 `ok` |
| 范围 | `git status --porcelain` | 只列 Scope 里的路径 |

## Scope

**In scope**（只允许改这些）：

- `pkg/process/manage_models.go`（新建）
- `pkg/process/manage_models_test.go`（新建）
- `pkg/process/manage_kinds.go`（登记表加一个条目）
- `pkg/run/manage_kinds.go`、`pkg/run/manage_tools.go`、`pkg/run/manage_kinds_test.go`
- `plans/README.md`（状态行）

**Out of scope**（看着相关也不要动）：

- `pkg/process/llm_models.go`、`pkg/config/llm_models.go`、`pkg/state/config_store.go`：本计划只调用它们导出的函数。另一份在写的计划会改这些文件，两边不要交叉。
- 能力项、请求参数、自定义协议、目录提供方：web 模型页的 `llmModelFromWrite` 管这些。
- web 模型页的处理函数；`list_usable_models` 工具（它列的是子代理可用的模型，是另一回事）。
- 钩子、定时任务、主代理：各自的计划。
- 三个界面的措辞：卡片还是 501 那一张，本计划不改任何 `.ts` 文件。
- `forebrain-guide` 技能文本。

## Git workflow

- 在派发者的隔离 worktree 里工作，通常是 `.worktrees/502-model-services`，从**已经合入 497、499、501** 的提交创建。
- 第一次改动之前先记下 `BASE="$(git rev-parse HEAD)"`。
- 用 Conventional Commits 提交并带 `git commit -s`；不 push、不合并、不碰别的分支。
- 不要 `git stash`，也不要回滚：主检出里有其他 agent 未提交的工作。

## Steps

新文件都给出了**完整最终文本**，在两个 `<!-- BEGIN FILE -->` / `<!-- END FILE -->` 标记之间，逐字节照抄，末尾保留一个换行。改现有文件一律用 **Find** / **Replace with**：先确认 **Find** 里的文本在文件里恰好出现一次，再整段替换。不要润色，不要“顺手修正”。每个 **Replace with** 都写成了 `gofmt` 的样子。

步骤的次序有讲究：先改工具的两张表和入参（不依赖引擎），再写引擎的文件（它用到工具那边新加的常量和入参结构）。

### Step 0: 漂移检查与改动前的基线

```bash
git diff --stat 4f3cee6c..HEAD -- pkg/run/manage_kinds.go pkg/run/manage_tools.go pkg/process/manage_kinds.go
ls third_party/libtokenizers third_party/pdfium third_party/silk
grep -c 'var kindAdmins = map\[string\]kindAdmin{}' pkg/process/manage_kinds.go
grep -c 'func UpsertLLMModel(ctx context.Context, db \*sql.DB, in LLMModelInput) (string, error)' pkg/process/llm_models.go
grep -c 'func LLMModelHeld(ctx context.Context, db \*sql.DB, provider, model, baseURL, apiPath string) (state.LLMModel, bool, error)' pkg/process/llm_models.go
grep -c 'func DeleteLLMModel(ctx context.Context, db \*sql.DB, cfg \*appcfg.Root, id string) error' pkg/process/llm_models.go
grep -c 'func SetAgentDefaultModel(ctx context.Context, db \*sql.DB, agentName, modelID string) error' pkg/process/llm_models.go
grep -c 'func ProbeLLMModel(ctx context.Context, in LLMModelInput) error' pkg/process/llm_models.go
grep -c 'func LLMModelRefusalFor(cfg \*appcfg.Root, id string) \*LLMModelRefusal' pkg/process/llm_models.go
ls pkg/process/manage_models.go pkg/process/manage_models_test.go
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run ./pkg/process -count=1
```

**Verify**：

- 第一条只列出 499、501 自己创建或改动的文件。多出任何一个，按“现状”一节逐行比对；对不上的按 STOP 处理。
- 第二条列出三个目录。缺任何一个，从主检出复制 `third_party/` 进来。
- 第三条返回 `1`——501 已经落地，登记表还是空的。返回 `0` 就停下上报。
- 第四到第九条每条都返回 `1`：本计划调用的六个函数签名一个字都没变。`pkg/process/llm_models.go` 正被另一份计划修改，所以这六条是真正的门：任何一条不是 `1`，停下上报，不要去改本计划的内联代码来“适配”。
- 第十条两行都是 `No such file or directory`。
- 最后一条两行 `ok`。

### Step 1: 工具的表里加上模型服务

新建的操作常量：

`pkg/run/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
	ManageOpSkillInstall = "skill_install"
	ManageOpSkillEnable  = "skill_enable"
	ManageOpSkillDisable = "skill_disable"
)
```

**Replace with**：

```go
	ManageOpSkillInstall = "skill_install"
	ManageOpSkillEnable  = "skill_enable"
	ManageOpSkillDisable = "skill_disable"
)

// Model services (plan 502).
const (
	ManageOpModelAdd        = "model_add"
	ManageOpModelUpdate     = "model_update"
	ManageOpModelRemove     = "model_remove"
	ManageOpModelSetDefault = "model_set_default"
	ManageOpModelTest       = "model_test"
)
```



每个操作属于哪一类：

**Find**（恰好出现一次）：

```go
	ManageOpLSPEnable:    KindLSP,
	ManageOpLSPDisable:   KindLSP,
	ManageOpLSPRestart:   KindLSP,
	ManageOpSkillInstall: KindSkills,
	ManageOpSkillEnable:  KindSkills,
	ManageOpSkillDisable: KindSkills,
}
```

**Replace with**：

```go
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



句子里、卡片上、一句话简介里怎么称呼这一类：

**Find**（恰好出现一次）：

```go
	KindMCP:    "MCP server",
	KindLSP:    "language server",
	KindSkills: "skill",
}
```

**Replace with**：

```go
	KindMCP:    "MCP server",
	KindLSP:    "language server",
	KindSkills: "skill",
	KindModels: "model service",
}
```



**Find**（恰好出现一次）：

```go
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
}
```

**Replace with**：

```go
	KindMCP:    "MCP server change",
	KindLSP:    "Language server change",
	KindSkills: "Skill change",
	KindModels: "Model service change",
}
```



**Find**（恰好出现一次）：

```go
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
}
```

**Replace with**：

```go
	KindLSP:    "the language servers of this project: turn one on, off, or restart it",
	KindSkills: "the installed skills: install one, turn it on or off",
	KindModels: "the model services and their keys: add one, change it, remove it, make it an agent's default, or check that its key works",
}
```



入参结构 `ModelSpec`，以及操作如何带上它：

**Find**（恰好出现一次）：

```go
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
```

**Replace with**：

```go
// ModelSpec is what a model service's add or update names. On an update a
// field left out keeps its stored value. The key travels in this one argument
// and in nothing the tool shows: a card says of it only that it is set.
type ModelSpec struct {
	Provider        string  `json:"provider,omitempty" jsonschema_description:"The provider's name, lower-case: openai, anthropic, deepseek, … Required when adding"`
	Model           string  `json:"model,omitempty" jsonschema_description:"The model's name as the provider spells it. Required when adding"`
	BaseURL         string  `json:"base_url,omitempty" jsonschema_description:"The endpoint, starting with http or https. Required when adding a provider that takes an API key"`
	APIPath         *string `json:"api_path,omitempty" jsonschema_description:"The API protocol's path; leave it out for the provider's default"`
	APIKey          *string `json:"api_key,omitempty" jsonschema_description:"The key exactly as the user gave it. Required when adding a provider that takes an API key; on an update, leave it out to keep the stored one"`
	SubagentAllowed *bool   `json:"subagent_allowed,omitempty" jsonschema_description:"Whether the agent may pick this model for a subagent on its own. Off when adding; leave it out on an update to keep it"`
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
}
```



`describe` 对这一类回答什么：

**Find**（恰好出现一次）：

```go
		{"op": ManageOpSkillDisable, "needs": "name", "does": "turns an installed skill off; it stays installed"},
	},
}
```

**Replace with**：

```go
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



**Find**（恰好出现一次）：

```go
		{"field": "name", "means": "with skill_install, optional: one skill of a package that holds several"},
	},
}
```

**Replace with**：

```go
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



参数怎么变成操作——模型服务的添加和技能安装一样不需要名字；别的类别的入参结构配给非模型操作会被拒绝：

**Find**（恰好出现一次）：

```go
// checks, refusing an argument that names no change before anything is read.
// A skill install is the one operation that needs no name: a source may hold
// several skills, and it takes them all.
```

**Replace with**：

```go
// checks, refusing an argument that names no change before anything is read.
// A skill install and a model service's add need no name: a source may hold
// several skills, and a model row's id is minted when it is stored.
```



**Find**（恰好出现一次）：

```go
	if op.Name == "" && !(kind == KindSkills && op.Op == ManageOpSkillInstall) {
		return op, fmt.Errorf("%s needs the name of one %s", op.Op, kindWords[kind])
	}
```

**Replace with**：

```go
	if op.Name == "" && !(kind == KindSkills && op.Op == ManageOpSkillInstall) && !(kind == KindModels && op.Op == ManageOpModelAdd) {
		return op, fmt.Errorf("%s needs the name of one %s", op.Op, kindWords[kind])
	}
	// The spec of a kind that is not the operation's own is refused here, before
	// the engine sees it: paired with another kind, it would be ignored.
	if in.Model != nil && kind != KindModels {
		return op, fmt.Errorf("%s is not an operation on a model service and takes no model", op.Op)
	}
```



**Find**（恰好出现一次）：

```go
	default:
		return op, nil
	}
}
```

**Replace with**：

```go
	case KindModels:
		return modelOperationOf(op, in)
	default:
		return op, nil
	}
}

// modelOperationOf settles what a model service's operation names. An add
// takes its fields and no name; every other operation takes a name, and an
// update the fields it changes.
func modelOperationOf(op KindOperation, in ManageWriteInput) (KindOperation, error) {
	op.Agent = strings.TrimSpace(in.Agent)
	switch op.Op {
	case ManageOpModelAdd:
		if op.Name != "" {
			return op, fmt.Errorf("model_add takes no name: a model service is known by its provider, model and endpoint")
		}
		if in.Model == nil {
			return op, fmt.Errorf("model_add needs the model service's provider, model, base URL and API key")
		}
	case ManageOpModelUpdate:
		if in.Model == nil {
			return op, fmt.Errorf("model_update needs at least one field of the model service")
		}
	default:
		if in.Model != nil {
			return op, fmt.Errorf("%s takes a name and nothing else", op.Op)
		}
	}
	if in.Model != nil {
		spec := *in.Model
		op.Model = &spec
	}
	return op, nil
}
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go build -tags fts5 ./pkg/run
```

- 两条都无输出、exit 0。这个包此时还不引用任何新的包。

### Step 2: 工具的入参

`pkg/run/manage_tools.go`：

**Find**（恰好出现一次）：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```

**Replace with**：

```go
	Op    string `json:"op" jsonschema:"enum=mcp_add,enum=mcp_update,enum=mcp_remove,enum=mcp_test,enum=lsp_enable,enum=lsp_disable,enum=lsp_restart,enum=skill_install,enum=skill_enable,enum=skill_disable,enum=model_add,enum=model_update,enum=model_remove,enum=model_set_default,enum=model_test" jsonschema_description:"mcp_add: a new server. mcp_update: change the fields you send of a configured one; a field left out keeps its value. mcp_remove: delete one. mcp_test: connect to one and list its tools; writes nothing. The other operations belong to other kinds: forebrain_manage (action describe) lists them per kind."`
```



**Find**（恰好出现一次）：

```go
	// Skill is the one spec this build's other kinds take: what a skill
	// install names. An operation that takes no spec refuses one.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
```

**Replace with**：

```go
	// Skill is what a skill install names; Model is what a model service's
	// add or update names. An operation takes the spec of its own kind and
	// refuses any other.
	Skill *SkillSpec `json:"skill,omitempty" jsonschema_description:"For skill_install only: where the skill comes from, and for whom"`
	Model *ModelSpec `json:"model,omitempty" jsonschema_description:"For model_add and model_update only: the model service's provider, model, endpoint, key and switches"`
```



`agent` 这个字段原先只用于 MCP 的层，现在多一个用途：

**Find**（恰好出现一次）：

```go
	Agent string `json:"agent,omitempty" jsonschema_description:"With layer agent: the primary agent's id exactly"`
```

**Replace with**：

```go
	Agent string `json:"agent,omitempty" jsonschema_description:"With layer agent: the primary agent's id exactly. With model_set_default: the agent whose default model changes; leave it out for main"`
```



MCP 的操作配上了别的类别的入参结构时，在到达 499 的 MCP 路径之前就拒绝——那条路径永远不会读它：

**Find**（恰好出现一次）：

```go
	if op.Layer == "" {
		op.Layer = ManageLayerShared
	}
	switch op.Op {
```

**Replace with**：

```go
	if op.Layer == "" {
		op.Layer = ManageLayerShared
	}
	// A spec of another kind paired with an MCP operation is refused here:
	// the MCP path would never read it, and a caller would think it was sent.
	if in.Model != nil || in.Skill != nil {
		return op, fmt.Errorf("op %q changes an MCP server and takes no model or skill: those belong to other kinds", in.Op)
	}
	switch op.Op {
```



工具说明里点名各类别的两句：

**Find**（恰好出现一次）：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills"
```

**Replace with**：

```go
	manageKindsRead  = "mcp for MCP servers (name, layer, transport, target, and the names of their headers and variables, never the values), lsp for the language servers of this project, skills for the installed skills, models for the model services and their keys"
```



**Find**（恰好出现一次）：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart) or a skill (skill_install, skill_enable, skill_disable)"
```

**Replace with**：

```go
	manageKindsWrite = "an MCP server (mcp_add, mcp_update, mcp_remove, mcp_test), a language server (lsp_enable, lsp_disable, lsp_restart), a skill (skill_install, skill_enable, skill_disable) or a model service (model_add, model_update, model_remove, model_set_default, model_test)"
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1
```

- `gofmt -l` 无输出；第二条 `ok`（501 和 499 的测试原样通过）。

### Step 3: 引擎侧的回答

新建，写入：

<!-- BEGIN FILE: pkg/process/manage_models.go -->
```go
package process

// Model services: the rows of the install's model table, answered for the
// management tools (plan 502).
//
// The table is the one place a provider or an endpoint is configured. The
// command-line setup and /connect write it through UpsertLLMModel,
// DeleteLLMModel and SetAgentDefaultModel, and those are what this file calls:
// a model the agent adds passes exactly what a model added by hand passes. An
// update by id is the store's own read-modify-write instead, because the
// upsert finds a row by its identity — provider, model, endpoint — and an edit
// that changes any of those would add a second row beside the first.
//
// A key never leaves this file. A change says of one only that it is set, and
// a list says whether one is stored.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
)

// The sentences an answer to the approval turns on, and a result repeats.
const (
	modelStoredEffect = "It can be chosen from the next turn on; this conversation keeps its model. After saving, Forebrain sends one short message to the model to check that the key works."
	modelRemoveEffect = "It is gone from the model lists from the next turn on; this conversation keeps the model it is using."
	modelTestEffect   = "Forebrain sends one short message to the model, with the key stored for it, to check that the key works. Nothing is written."
)

// modelAdmin answers for the model table. probe is the one check a stored
// model gets; a test replaces it, and nothing else does.
type modelAdmin struct {
	probe func(ctx context.Context, in LLMModelInput) error
}

func (a modelAdmin) check(ctx context.Context, in LLMModelInput) error {
	if a.probe != nil {
		return a.probe(ctx, in)
	}
	return ProbeLLMModel(ctx, in)
}

func (env *Environment) modelStore() (*state.LLMModelStore, error) {
	if env == nil || env.SQL == nil {
		return nil, errors.New("no state database")
	}
	return &state.LLMModelStore{DB: env.SQL}, nil
}

// modelRow is the row an operation names, or the sentence that says none does.
func modelRow(ctx context.Context, env *Environment, id string) (state.LLMModel, error) {
	store, err := env.modelStore()
	if err != nil {
		return state.LLMModel{}, err
	}
	row, err := store.Get(ctx, strings.TrimSpace(id))
	if err != nil {
		if errors.Is(err, state.ErrLLMModelNotFound) {
			return state.LLMModel{}, fmt.Errorf("no model service named %q: forebrain_manage (action list, kind models) has every one", id)
		}
		return state.LLMModel{}, err
	}
	return row, nil
}

// modelEntry is a row as the model reads it: never the key.
func modelEntry(cfg *appcfg.Root, row state.LLMModel) map[string]any {
	defaultFor := appcfg.ModelDefaultAgents(cfg, row.ID)
	if defaultFor == nil {
		defaultFor = []string{}
	}
	return map[string]any{
		"id": row.ID, "provider": row.Provider, "model": row.Model,
		"base_url": row.BaseURL, "api_path": row.APIPath,
		"key_set":          row.APIKey != "",
		"from_sign_in":     appcfg.CredentialsBackedProvider(row.Provider),
		"subagent_allowed": row.SubagentAllowed,
		"default_for":      defaultFor,
	}
}

// modelWords names a row on a card: its provider and model.
func modelWords(provider, model string) string {
	return provider + "/" + model
}

// modelBaseURLLooksHTTP is the models page's own rule: an endpoint the runtime
// can dial.
func modelBaseURLLooksHTTP(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return (scheme == "http" || scheme == "https") && strings.TrimSpace(parsed.Host) != ""
}

// modelProbeInput is what checks a stored row: the row itself, key included.
// It goes to the check and nowhere else.
func modelProbeInput(row state.LLMModel) LLMModelInput {
	key, params := row.APIKey, row.ParamsJSON
	return LLMModelInput{
		Provider: row.Provider, Model: row.Model, BaseURL: row.BaseURL, APIPath: row.APIPath,
		APIKey: &key, ParamsJSON: &params, URLVerbatim: row.URLVerbatim,
	}
}

// checkWords is the outcome of one check. A check's failure sentence names
// neither a credential nor a URL (probeFailure), so it can be repeated as it
// is; a check that never became a request says so.
func (a modelAdmin) checkWords(ctx context.Context, row state.LLMModel) string {
	if err := a.check(ctx, modelProbeInput(row)); err != nil {
		return "failed: " + err.Error()
	}
	return "ok"
}

func (a modelAdmin) list(ctx context.Context, env *Environment) (map[string]any, error) {
	store, err := env.modelStore()
	if err != nil {
		return nil, err
	}
	rows, err := store.List(ctx)
	if err != nil {
		return nil, err
	}
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil {
		return nil, err
	}
	models := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		models = append(models, modelEntry(&cfg, row))
	}
	return map[string]any{"models": models}, nil
}

func (a modelAdmin) plan(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	switch op.Op {
	case run.ManageOpModelAdd:
		in, err := modelAddInput(op)
		if err != nil {
			return run.KindPlan{}, err
		}
		if _, err := env.modelStore(); err != nil {
			return run.KindPlan{}, err
		}
		// The upsert would update a row that is already there; an add that
		// quietly replaced a model service is not what the user asked for.
		if _, found, err := LLMModelHeld(ctx, env.SQL, in.Provider, in.Model, in.BaseURL, in.APIPath); err != nil {
			return run.KindPlan{}, err
		} else if found {
			return run.KindPlan{}, errors.New("that provider, model and endpoint are already configured: change that model service with model_update")
		}
		return run.KindPlan{Changes: modelAddChanges(*in), Effect: modelStoredEffect}, nil
	case run.ManageOpModelUpdate:
		before, after, keyChanged, err := modelUpdatedRow(ctx, env, op)
		if err != nil {
			return run.KindPlan{}, err
		}
		changes := modelUpdateChanges(before, after, keyChanged)
		if len(changes) == 0 {
			changes = []run.SettingsChange{{Path: "model:" + before.ID, Before: before.ID, After: before.ID, Unchanged: true}}
		}
		return run.KindPlan{Changes: changes, Effect: modelStoredEffect}, nil
	case run.ManageOpModelRemove:
		row, err := modelRow(ctx, env, op.Name)
		if err != nil {
			return run.KindPlan{}, err
		}
		cfg, err := env.ComposedPersistedConfig(ctx)
		if err != nil {
			return run.KindPlan{}, err
		}
		// The two guards a delete has, asked before anyone is asked: a row an
		// agent's default or a pinned setting names is not removed.
		if refusal := LLMModelRefusalFor(&cfg, row.ID); refusal != nil {
			return run.KindPlan{}, fmt.Errorf("model service %q cannot be removed: %s", row.ID, refusal.Error())
		}
		return run.KindPlan{Changes: []run.SettingsChange{{
			Path: "model:" + row.ID, Before: modelWords(row.Provider, row.Model) + " at " + row.BaseURL,
		}}, Effect: modelRemoveEffect}, nil
	case run.ManageOpModelSetDefault:
		return a.planSetDefault(ctx, env, op)
	case run.ManageOpModelTest:
		row, err := modelRow(ctx, env, op.Name)
		if err != nil {
			return run.KindPlan{}, err
		}
		if appcfg.CredentialsBackedProvider(row.Provider) {
			return run.KindPlan{}, errors.New("a model that came from a sign-in is checked by signing in, not with a key")
		}
		return run.KindPlan{Changes: []run.SettingsChange{{
			Path:  "model:" + row.ID,
			After: "send one short message to " + modelWords(row.Provider, row.Model) + " at " + row.BaseURL + " to check that the key works",
		}}, Effect: modelTestEffect}, nil
	default:
		return run.KindPlan{}, fmt.Errorf("no operation %q for model services", op.Op)
	}
}

// modelAddInput is what an add names, settled: everything an add must name is
// there, and an add that cannot be made says why before anyone is asked.
func modelAddInput(op run.KindOperation) (*LLMModelInput, error) {
	spec := op.Model
	if spec == nil {
		return nil, errors.New("model_add needs the model service's provider, model, base URL and API key")
	}
	apiPath := ""
	if spec.APIPath != nil {
		apiPath = *spec.APIPath
	}
	provider, model, baseURL, apiPath := appcfg.NormalizeLLMModelIdentity(spec.Provider, spec.Model, spec.BaseURL, apiPath)
	if provider == "" {
		return nil, errors.New("adding a model service needs its provider")
	}
	if model == "" {
		return nil, errors.New("adding a model service needs the model's name")
	}
	if appcfg.CredentialsBackedProvider(provider) {
		return nil, fmt.Errorf("%s models come from a subscription: add one by signing in with /connect", provider)
	}
	if baseURL == "" {
		return nil, errors.New("adding a model service needs its base URL")
	}
	if !modelBaseURLLooksHTTP(baseURL) {
		return nil, fmt.Errorf("the base URL must be an http(s) URL, not %q", baseURL)
	}
	key := ""
	if spec.APIKey != nil {
		key = strings.TrimSpace(*spec.APIKey)
	}
	if key == "" {
		return nil, errors.New("adding a model service needs its API key")
	}
	return &LLMModelInput{
		Provider: provider, Model: model, BaseURL: baseURL, APIPath: apiPath,
		APIKey: &key, SubagentAllowed: spec.SubagentAllowed,
	}, nil
}

// modelAddChanges lists every fact of the row an add would store. The row has
// no id until it is stored, so its identity names it; the key is "set".
func modelAddChanges(in LLMModelInput) []run.SettingsChange {
	prefix := "model:" + modelWords(in.Provider, in.Model) + " "
	subagents := false
	if in.SubagentAllowed != nil {
		subagents = *in.SubagentAllowed
	}
	return []run.SettingsChange{
		{Path: prefix + "provider", After: in.Provider},
		{Path: prefix + "model", After: in.Model},
		{Path: prefix + "base_url", After: in.BaseURL},
		{Path: prefix + "api_path", After: in.APIPath},
		{Path: prefix + "api_key", After: "set"},
		{Path: prefix + "subagent_allowed", After: subagents},
	}
}

// modelUpdatedRow is the row an update would leave, beside the one it starts
// from. A field the update leaves out keeps its stored value; an edit that
// would land on another row's identity says so instead.
func modelUpdatedRow(ctx context.Context, env *Environment, op run.KindOperation) (before, after state.LLMModel, keyChanged bool, err error) {
	spec := op.Model
	if spec == nil {
		return before, after, false, errors.New("model_update needs at least one field of the model service")
	}
	before, err = modelRow(ctx, env, op.Name)
	if err != nil {
		return before, after, false, err
	}
	if appcfg.CredentialsBackedProvider(before.Provider) {
		return before, after, false, fmt.Errorf("model service %q came from a sign-in: change it on the models page, or sign in again", before.ID)
	}
	after = before
	// The identity's text fields are a plain string: empty means "left as it
	// is", which no endpoint or model name ever is.
	if spec.Model != "" {
		after.Model = spec.Model
	}
	if spec.BaseURL != "" {
		after.BaseURL = spec.BaseURL
	}
	if spec.APIPath != nil {
		after.APIPath = *spec.APIPath
	}
	if spec.SubagentAllowed != nil {
		after.SubagentAllowed = *spec.SubagentAllowed
	}
	provider, model, baseURL, apiPath := appcfg.NormalizeLLMModelIdentity(after.Provider, after.Model, after.BaseURL, after.APIPath)
	if model == "" {
		return before, after, false, errors.New("the model service needs the model's name")
	}
	if baseURL == "" {
		return before, after, false, errors.New("the model service needs its base URL")
	}
	if !modelBaseURLLooksHTTP(baseURL) {
		return before, after, false, fmt.Errorf("the base URL must be an http(s) URL, not %q", baseURL)
	}
	// The store normalizes a row on every write, path included, so the row an
	// update leaves is the normalized one — the same row the store would hold.
	after.Provider, after.Model, after.BaseURL, after.APIPath = provider, model, baseURL, apiPath
	if spec.APIKey != nil {
		key := strings.TrimSpace(*spec.APIKey)
		if key == "" {
			return before, after, false, errors.New("an empty key would leave the model service without one; to remove the service use model_remove")
		}
		if key != before.APIKey {
			after.APIKey, keyChanged = key, true
		}
	}
	if after.APIKey == "" {
		return before, after, false, errors.New("the model service has no API key: model_update needs one")
	}
	if after.Provider != before.Provider || after.Model != before.Model || after.BaseURL != before.BaseURL || after.APIPath != before.APIPath {
		store, err := env.modelStore()
		if err != nil {
			return before, after, false, err
		}
		if other, found, err := store.FindByIdentity(ctx, provider, model, baseURL, apiPath); err != nil {
			return before, after, false, err
		} else if found && other.ID != before.ID {
			return before, after, false, fmt.Errorf("that provider, model and endpoint are already configured as model service %q", other.ID)
		}
	}
	return before, after, keyChanged, nil
}

// modelUpdateChanges lists only what an update would move. Two keys read alike
// on a card, so a replaced one is marked rather than left invisible.
func modelUpdateChanges(before, after state.LLMModel, keyChanged bool) []run.SettingsChange {
	prefix := "model:" + before.ID + " "
	var out []run.SettingsChange
	if before.Model != after.Model {
		out = append(out, run.SettingsChange{Path: prefix + "model", Before: before.Model, After: after.Model})
	}
	if before.BaseURL != after.BaseURL {
		out = append(out, run.SettingsChange{Path: prefix + "base_url", Before: before.BaseURL, After: after.BaseURL})
	}
	if before.APIPath != after.APIPath {
		out = append(out, run.SettingsChange{Path: prefix + "api_path", Before: before.APIPath, After: after.APIPath})
	}
	if keyChanged {
		out = append(out, run.SettingsChange{Path: prefix + "api_key", Before: "set", After: "changed"})
	}
	if before.SubagentAllowed != after.SubagentAllowed {
		out = append(out, run.SettingsChange{Path: prefix + "subagent_allowed", Before: before.SubagentAllowed, After: after.SubagentAllowed})
	}
	return out
}

// modelDefaultIs is the row an agent's new conversations start on; "" when
// the agent has none of its own.
func modelDefaultIs(cfg *appcfg.Root, agent string) string {
	return strings.TrimSpace(cfg.Agents.Definitions[agent].DefaultModel)
}

func (a modelAdmin) planSetDefault(ctx context.Context, env *Environment, op run.KindOperation) (run.KindPlan, error) {
	row, err := modelRow(ctx, env, op.Name)
	if err != nil {
		return run.KindPlan{}, err
	}
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.KindPlan{}, err
	}
	agent := agentNameOrMain(op.Agent)
	// main is created when it is named; any other agent must already be one,
	// because a definition minted from a misspelled id would be a new agent.
	if _, defined := cfg.Agents.Definitions[agent]; !defined && agent != "main" {
		return run.KindPlan{}, fmt.Errorf("no primary agent named %q", agent)
	}
	path := "model default for " + agent
	if current := modelDefaultIs(&cfg, agent); current == row.ID {
		return run.KindPlan{Changes: []run.SettingsChange{{Path: path, Before: row.ID, After: row.ID, Unchanged: true}}, Effect: "It already is."}, nil
	}
	var before any
	if current := modelDefaultIs(&cfg, agent); current != "" {
		before = current
	}
	return run.KindPlan{
		Changes: []run.SettingsChange{{Path: path, Before: before, After: row.ID + " (" + modelWords(row.Provider, row.Model) + ")"}},
		Effect:  "It is the default model of " + agent + "'s new conversations; conversations already open keep theirs.",
	}, nil
}

func (a modelAdmin) apply(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	switch op.Op {
	case run.ManageOpModelAdd:
		return a.applyAdd(ctx, env, op)
	case run.ManageOpModelUpdate:
		return a.applyUpdate(ctx, env, op)
	case run.ManageOpModelRemove:
		if _, err := a.plan(ctx, env, op); err != nil {
			return run.KindOutcome{}, err
		}
		cfg, err := env.ComposedPersistedConfig(ctx)
		if err != nil {
			return run.KindOutcome{}, err
		}
		if err := DeleteLLMModel(ctx, env.SQL, &cfg, op.Name); err != nil {
			return run.KindOutcome{}, err
		}
		if err := env.SyncConfigFromDB(ctx); err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: modelRemoveEffect, Entry: map[string]any{"removed": strings.TrimSpace(op.Name)}}, nil
	case run.ManageOpModelSetDefault:
		plan, err := a.planSetDefault(ctx, env, op)
		if err != nil {
			return run.KindOutcome{}, err
		}
		if err := SetAgentDefaultModel(ctx, env.SQL, op.Agent, strings.TrimSpace(op.Name)); err != nil {
			return run.KindOutcome{}, err
		}
		if err := env.SyncConfigFromDB(ctx); err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: plan.Effect, Entry: map[string]any{"agent": agentNameOrMain(op.Agent), "default_model": strings.TrimSpace(op.Name)}}, nil
	case run.ManageOpModelTest:
		row, err := modelRow(ctx, env, op.Name)
		if err != nil {
			return run.KindOutcome{}, err
		}
		if err := a.check(ctx, modelProbeInput(row)); err != nil {
			return run.KindOutcome{}, err
		}
		return run.KindOutcome{Effect: modelTestEffect, Entry: map[string]any{"id": row.ID, "check": "ok"}}, nil
	default:
		return run.KindOutcome{}, fmt.Errorf("no operation %q for model services", op.Op)
	}
}

// applyAdd stores the add through the setup's own function and adopts it, so
// the next turn of every surface sees the row; then the row is checked once.
func (a modelAdmin) applyAdd(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	in, err := modelAddInput(op)
	if err != nil {
		return run.KindOutcome{}, err
	}
	id, err := UpsertLLMModel(ctx, env.SQL, *in)
	if err != nil {
		return run.KindOutcome{}, err
	}
	return a.stored(ctx, env, id, modelStoredEffect)
}

// applyUpdate writes the row an update would leave. An update that would move
// nothing writes nothing and says so.
func (a modelAdmin) applyUpdate(ctx context.Context, env *Environment, op run.KindOperation) (run.KindOutcome, error) {
	before, after, keyChanged, err := modelUpdatedRow(ctx, env, op)
	if err != nil {
		return run.KindOutcome{}, err
	}
	if len(modelUpdateChanges(before, after, keyChanged)) > 0 {
		store, err := env.modelStore()
		if err != nil {
			return run.KindOutcome{}, err
		}
		stored, err := store.Update(ctx, after)
		if err != nil {
			return run.KindOutcome{}, err
		}
		after = stored
		if err := env.SyncConfigFromDB(ctx); err != nil {
			return run.KindOutcome{}, err
		}
	}
	return run.KindOutcome{Effect: modelStoredEffect, Entry: map[string]any{"id": after.ID, "check": a.checkWords(ctx, after)}}, nil
}

// stored is the outcome of a row that was just written: what now stands, with
// the key as whether one is set, and how its one check went.
func (a modelAdmin) stored(ctx context.Context, env *Environment, id, effect string) (run.KindOutcome, error) {
	if err := env.SyncConfigFromDB(ctx); err != nil {
		return run.KindOutcome{}, err
	}
	cfg, err := env.ComposedPersistedConfig(ctx)
	if err != nil {
		return run.KindOutcome{}, err
	}
	row, err := modelRow(ctx, env, id)
	if err != nil {
		return run.KindOutcome{}, err
	}
	entry := modelEntry(&cfg, row)
	entry["check"] = a.checkWords(ctx, row)
	return run.KindOutcome{Effect: effect, Entry: entry}, nil
}
```
<!-- END FILE: pkg/process/manage_models.go -->


把它登记进 501 留下的那张表：

`pkg/process/manage_kinds.go`：

**Find**（恰好出现一次）：

```go
// kindAdmins is the registry: one entry per kind this build manages from the
// composition root.
var kindAdmins = map[string]kindAdmin{}
```

**Replace with**：

```go
// kindAdmins is the registry: one entry per kind this build manages from the
// composition root.
var kindAdmins = map[string]kindAdmin{
	run.KindModels: modelAdmin{},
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

<!-- BEGIN FILE: pkg/process/manage_models_test.go -->
```go
package process

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	appcfg "github.com/forebrain-harness/forebrain-harness/pkg/config"
	"github.com/forebrain-harness/forebrain-harness/pkg/run"
	"github.com/forebrain-harness/forebrain-harness/pkg/state"
	"github.com/stretchr/testify/require"
)

const (
	modelKeyForTest  = "sk-live-0123456789abcdef"
	modelBaseForTest = "https://api.example.invalid/v1"
)

func modelKeyPtrForTest(v string) *string { return &v }

// modelFixture is the model kind over a store in a temporary home, with a
// check that answers as the test decides and counts what it was asked.
type modelFixture struct {
	env      *Environment
	checks   int
	checkErr error
	seen     []LLMModelInput
}

func newModelFixture(t *testing.T) *modelFixture {
	return &modelFixture{env: settingsAdminForTest(t).env}
}

func (f *modelFixture) admin() modelAdmin {
	return modelAdmin{probe: func(_ context.Context, in LLMModelInput) error {
		f.checks++
		f.seen = append(f.seen, in)
		return f.checkErr
	}}
}

// add stores one model service the way a real add would, and answers its id.
func (f *modelFixture) add(t *testing.T, provider, model, baseURL string) string {
	t.Helper()
	id, err := UpsertLLMModel(context.Background(), f.env.SQL, LLMModelInput{
		Provider: provider, Model: model, BaseURL: baseURL, APIKey: modelKeyPtrForTest(modelKeyForTest),
	})
	require.NoError(t, err)
	return id
}

func modelAddForTest(provider, model, baseURL, key string) run.KindOperation {
	return run.KindOperation{Op: run.ManageOpModelAdd, Kind: run.KindModels, Model: &run.ModelSpec{
		Provider: provider, Model: model, BaseURL: baseURL, APIKey: modelKeyPtrForTest(key),
	}}
}

func (f *modelFixture) plan(t *testing.T, op run.KindOperation) run.KindPlan {
	t.Helper()
	plan, err := f.admin().plan(context.Background(), f.env, op)
	require.NoError(t, err)
	return plan
}

func (f *modelFixture) refused(t *testing.T, op run.KindOperation, words string) {
	t.Helper()
	_, err := f.admin().plan(context.Background(), f.env, op)
	require.ErrorContains(t, err, words)
}

func (f *modelFixture) apply(t *testing.T, op run.KindOperation) run.KindOutcome {
	t.Helper()
	outcome, err := f.admin().apply(context.Background(), f.env, op)
	require.NoError(t, err)
	return outcome
}

func (f *modelFixture) row(t *testing.T, id string) state.LLMModel {
	t.Helper()
	row, err := (&state.LLMModelStore{DB: f.env.SQL}).Get(context.Background(), id)
	require.NoError(t, err)
	return row
}

// The list is the model table as the model reads it — provider, model,
// endpoint, whether a key is stored, which agents default to it — and never
// the key.
func TestModelAdminListsRowsAndNeverAKey(t *testing.T) {
	ctx := context.Background()
	f := newModelFixture(t)
	id := f.add(t, "OpenAI", "gpt", modelBaseForTest)
	f.add(t, "anthropic", "claude", "https://api.anthropic.invalid")
	require.NoError(t, SetAgentDefaultModel(ctx, f.env.SQL, "", id))

	entries, err := f.admin().list(ctx, f.env)
	require.NoError(t, err)
	models := entries["models"].([]map[string]any)
	require.Len(t, models, 2)
	var first map[string]any
	for _, model := range models {
		if model["id"] == id {
			first = model
		} else {
			require.Equal(t, "/v1/messages", model["api_path"], "the path is the protocol's default")
		}
	}
	require.Equal(t, map[string]any{
		"id": id, "provider": "openai", "model": "gpt", "base_url": modelBaseForTest, "api_path": "/chat/completions",
		"key_set": true, "from_sign_in": false, "subagent_allowed": false, "default_for": []string{"main"},
	}, first)
	raw, err := json.Marshal(entries)
	require.NoError(t, err)
	require.NotContains(t, string(raw), modelKeyForTest)
	require.Equal(t, 0, f.checks, "a list checks nothing")
}

// An add is settled before anyone is asked: the card lists every fact of the
// row with the key as "set", and an add that cannot be made says why.
func TestModelAddIsSettledBeforeItIsAskedAbout(t *testing.T) {
	f := newModelFixture(t)
	plan := f.plan(t, modelAddForTest(" OpenAI ", " gpt ", modelBaseForTest+"/", modelKeyForTest))
	require.Equal(t, []run.SettingsChange{
		{Path: "model:openai/gpt provider", After: "openai"},
		{Path: "model:openai/gpt model", After: "gpt"},
		{Path: "model:openai/gpt base_url", After: modelBaseForTest},
		{Path: "model:openai/gpt api_path", After: "/chat/completions"},
		{Path: "model:openai/gpt api_key", After: "set"},
		{Path: "model:openai/gpt subagent_allowed", After: false},
	}, plan.Changes)
	require.Equal(t, modelStoredEffect, plan.Effect)
	raw, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NotContains(t, string(raw), modelKeyForTest)

	for _, tc := range map[string]struct {
		op    run.KindOperation
		words string
	}{
		"no spec":                        {run.KindOperation{Op: run.ManageOpModelAdd, Kind: run.KindModels}, "needs the model service's provider"},
		"no provider":                    {modelAddForTest("", "gpt", modelBaseForTest, modelKeyForTest), "needs its provider"},
		"no model":                       {modelAddForTest("openai", "  ", modelBaseForTest, modelKeyForTest), "needs the model's name"},
		"no base URL":                    {modelAddForTest("openai", "gpt", "", modelKeyForTest), "needs its base URL"},
		"a base URL that is not a URL":   {modelAddForTest("openai", "gpt", "api.example.invalid/v1", modelKeyForTest), "must be an http(s) URL"},
		"no key":                         {modelAddForTest("openai", "gpt", modelBaseForTest, "  "), "needs its API key"},
		"a provider that is signed into": {modelAddForTest("chatgpt", "gpt-5", "", modelKeyForTest), "come from a subscription"},
	} {
		f.refused(t, tc.op, tc.words)
	}
	// The upsert would update a row that is already there; an add says so.
	f.add(t, "openai", "gpt", modelBaseForTest)
	f.refused(t, modelAddForTest("openai", "gpt", modelBaseForTest, "another-key"),
		"already configured: change that model service with model_update")
	require.Equal(t, 0, f.checks, "a refused add checks nothing")
}

// An approved add is stored through the setup's own function, adopted so the
// next turn sees it, and checked exactly once. A failed check is reported as
// what it is — stored, and not working — never as a failure to store.
func TestModelApplyAddStoresAndChecksOnce(t *testing.T) {
	ctx := context.Background()
	f := newModelFixture(t)
	outcome := f.apply(t, modelAddForTest("openai", "gpt", modelBaseForTest, modelKeyForTest))
	id, _ := outcome.Entry["id"].(string)
	require.NotEmpty(t, id, "the id is the one the store minted")
	require.Equal(t, modelKeyForTest, f.row(t, id).APIKey)
	require.Equal(t, "ok", outcome.Entry["check"])
	require.Equal(t, modelStoredEffect, outcome.Effect)
	require.Equal(t, 1, f.checks)
	require.Equal(t, modelKeyForTest, *f.seen[0].APIKey, "the check gets the key that was stored")
	raw, err := json.Marshal(outcome)
	require.NoError(t, err)
	require.NotContains(t, string(raw), modelKeyForTest)
	// The adoption itself — SyncConfigFromDB — is a no-op in a hand-built
	// environment (it composes only where the production surfaces do), so it
	// is not observable here; the gateway's own model tests cover that path.

	f.checkErr = errors.New("the API key was refused")
	outcome = f.apply(t, modelAddForTest("anthropic", "claude", "https://api.anthropic.invalid", modelKeyForTest))
	require.Equal(t, "failed: the API key was refused", outcome.Entry["check"])
	stored, _ := outcome.Entry["id"].(string)
	require.NotEmpty(t, f.row(t, stored).APIKey, "a failed check does not undo the store")
	_ = ctx
}

// An update lists only what would move. A replaced key reads alike on both
// sides, so it is marked; and an edit that would land on another row is
// refused rather than added beside it.
func TestModelUpdateListsOnlyWhatMoves(t *testing.T) {
	f := newModelFixture(t)
	id := f.add(t, "openai", "gpt", modelBaseForTest)
	other := f.add(t, "openai", "gpt-4o", modelBaseForTest)
	update := func(spec run.ModelSpec) run.KindOperation {
		return run.KindOperation{Op: run.ManageOpModelUpdate, Kind: run.KindModels, Name: id, Model: &spec}
	}

	plan := f.plan(t, update(run.ModelSpec{APIKey: modelKeyPtrForTest(modelKeyForTest)}))
	require.True(t, plan.Changes[0].Unchanged, "the same key moves nothing: %+v", plan.Changes)

	plan = f.plan(t, update(run.ModelSpec{APIKey: modelKeyPtrForTest(" sk-new-0123456789 ")}))
	require.Equal(t, []run.SettingsChange{{Path: "model:" + id + " api_key", Before: "set", After: "changed"}}, plan.Changes)
	raw, err := json.Marshal(plan)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sk-")

	plan = f.plan(t, update(run.ModelSpec{Model: "gpt-5", BaseURL: "https://new.example.invalid/v1"}))
	require.Equal(t, []run.SettingsChange{
		{Path: "model:" + id + " model", Before: "gpt", After: "gpt-5"},
		{Path: "model:" + id + " base_url", Before: modelBaseForTest, After: "https://new.example.invalid/v1"},
	}, plan.Changes)

	outcome := f.apply(t, update(run.ModelSpec{Model: "gpt-5", APIKey: modelKeyPtrForTest("sk-new-0123456789")}))
	row := f.row(t, id)
	require.Equal(t, "gpt-5", row.Model)
	require.Equal(t, "sk-new-0123456789", row.APIKey)
	require.Equal(t, "ok", outcome.Entry["check"])
	require.Equal(t, 1, f.checks)

	f.refused(t, update(run.ModelSpec{Model: "gpt-4o"}), "already configured as model service \""+other+"\"")
	f.refused(t, update(run.ModelSpec{APIKey: modelKeyPtrForTest("  ")}), "an empty key would leave the model service without one")
	f.refused(t, run.KindOperation{Op: run.ManageOpModelUpdate, Kind: run.KindModels, Name: id}, "needs at least one field")
	f.refused(t, run.KindOperation{Op: run.ManageOpModelUpdate, Kind: run.KindModels, Name: "llm-never", Model: &run.ModelSpec{Model: "x"}},
		"no model service named \"llm-never\"")

	// A row that came from a sign-in is changed by signing in again.
	_, err = (&state.LLMModelStore{DB: f.env.SQL}).Create(context.Background(), state.LLMModel{
		ID: "llm-chatgpt", Provider: "chatgpt", Model: "gpt-5",
	})
	require.NoError(t, err)
	f.refused(t, run.KindOperation{Op: run.ManageOpModelUpdate, Kind: run.KindModels, Name: "llm-chatgpt", Model: &run.ModelSpec{Model: "gpt-6"}},
		"came from a sign-in")
}

// A removal asks the two guards first: a row an agent's default names is not
// removed, and the refusal is the guard's own sentence.
func TestModelRemoveAsksTheGuardsFirst(t *testing.T) {
	ctx := context.Background()
	f := newModelFixture(t)
	free := f.add(t, "openai", "gpt-4o", modelBaseForTest)
	held := f.add(t, "openai", "gpt", modelBaseForTest)
	require.NoError(t, SetAgentDefaultModel(ctx, f.env.SQL, "", held))
	remove := func(id string) run.KindOperation {
		return run.KindOperation{Op: run.ManageOpModelRemove, Kind: run.KindModels, Name: id}
	}

	f.refused(t, remove(held), "cannot be removed: it is the default model of main; choose another default first")
	_, err := f.admin().apply(ctx, f.env, remove(held))
	require.ErrorContains(t, err, "cannot be removed")

	plan := f.plan(t, remove(free))
	require.Equal(t, []run.SettingsChange{{Path: "model:" + free, Before: "openai/gpt-4o at " + modelBaseForTest}}, plan.Changes)
	require.Equal(t, modelRemoveEffect, plan.Effect)
	outcome := f.apply(t, remove(free))
	require.Equal(t, free, outcome.Entry["removed"])
	_, err = (&state.LLMModelStore{DB: f.env.SQL}).Get(ctx, free)
	require.ErrorIs(t, err, state.ErrLLMModelNotFound)
	f.refused(t, remove(free), "no model service named")
}

// Setting a default and checking a key each say what they do: one line for the
// card, and a sentence about which conversations it reaches.
func TestModelSetDefaultAndTestSayWhatTheyDo(t *testing.T) {
	ctx := context.Background()
	f := newModelFixture(t)
	id := f.add(t, "openai", "gpt", modelBaseForTest)
	set := run.KindOperation{Op: run.ManageOpModelSetDefault, Kind: run.KindModels, Name: id}

	plan := f.plan(t, set)
	require.Equal(t, []run.SettingsChange{{Path: "model default for main", Before: nil, After: id + " (openai/gpt)"}}, plan.Changes)
	require.Equal(t, "It is the default model of main's new conversations; conversations already open keep theirs.", plan.Effect)
	outcome := f.apply(t, set)
	require.Equal(t, map[string]any{"agent": "main", "default_model": id}, outcome.Entry)
	cfg, err := f.env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, id, cfg.Agents.Definitions["main"].DefaultModel)
	require.Equal(t, 0, f.checks, "setting a default checks nothing")
	require.True(t, f.plan(t, set).Changes[0].Unchanged, "a default that is already set moves nothing")

	f.refused(t, run.KindOperation{Op: run.ManageOpModelSetDefault, Kind: run.KindModels, Name: id, Agent: "nobody"},
		"no primary agent named \"nobody\"")
	require.NoError(t, f.env.UpdateRootSection(ctx, "agents", func(cfg *appcfg.Root) error {
		cfg.Agents.Definitions["reviewer"] = appcfg.AgentDefinition{}
		return nil
	}))
	outcome = f.apply(t, run.KindOperation{Op: run.ManageOpModelSetDefault, Kind: run.KindModels, Name: id, Agent: "reviewer"})
	require.Equal(t, "reviewer", outcome.Entry["agent"])
	cfg, err = f.env.ComposedPersistedConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, id, cfg.Agents.Definitions["reviewer"].DefaultModel)
	require.Equal(t, id, cfg.Agents.Definitions["main"].DefaultModel, "one agent's default does not touch another's")

	test := run.KindOperation{Op: run.ManageOpModelTest, Kind: run.KindModels, Name: id}
	plan = f.plan(t, test)
	require.Equal(t, []run.SettingsChange{{
		Path: "model:" + id, After: "send one short message to openai/gpt at " + modelBaseForTest + " to check that the key works",
	}}, plan.Changes)
	require.Equal(t, modelTestEffect, plan.Effect)
	outcome = f.apply(t, test)
	require.Equal(t, "ok", outcome.Entry["check"])
	require.Equal(t, 1, f.checks)

	f.checkErr = errors.New("the API key was refused")
	_, err = f.admin().apply(ctx, f.env, test)
	require.EqualError(t, err, "the API key was refused")
	require.True(t, strings.HasPrefix(modelWords("openai", "gpt"), "openai/"))
}
```
<!-- END FILE: pkg/process/manage_models_test.go -->


**Verify**：

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestModel' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
```

- 6 条 `--- PASS`，最后一行 `ok`。测试里的网络检查是一个计数器：没有任何测试会真的发请求。

### Step 5: 工具侧的测试

追加在 `pkg/run/manage_kinds_test.go` 的末尾（接在 `TestSkillListClipsALongDescription` 后面）：

`pkg/run/manage_kinds_test.go`：

**Find**（恰好出现一次）：

```go
	if len(description) != skillDescriptionLimit+1 || description[len(description)-1] != '…' {
		t.Fatalf("description is %d runes, want %d and an ellipsis", len(description), skillDescriptionLimit+1)
	}
}
```

**Replace with**：

```go
	if len(description) != skillDescriptionLimit+1 || description[len(description)-1] != '…' {
		t.Fatalf("description is %d runes, want %d and an ellipsis", len(description), skillDescriptionLimit+1)
	}
}

// modelsAdminFake is the composition root's part of the port with none of the
// engine behind it: it answers the model kind by recording what it was asked
// and returning what a test chose.
type modelsAdminFake struct {
	manageAdminFake
	plan    KindPlan
	planErr error
	outcome KindOutcome
	planned []KindOperation
	applied []KindOperation
}

func (f *modelsAdminFake) ListKind(_ context.Context, kind string) (map[string]any, error) {
	if kind != KindModels {
		return nil, errors.New("the fake knows no kind named " + kind)
	}
	return map[string]any{"models": []map[string]any{{
		"id": "llm-1", "provider": "openai", "model": "gpt", "key_set": true,
	}}}, nil
}

func (f *modelsAdminFake) PlanKind(_ context.Context, op KindOperation) (KindPlan, error) {
	f.planned = append(f.planned, op)
	return f.plan, f.planErr
}

func (f *modelsAdminFake) ApplyKind(_ context.Context, op KindOperation) (KindOutcome, error) {
	f.applied = append(f.applied, op)
	return f.outcome, nil
}

// registerModelsToolsForTest registers both tools over the model kind's fake,
// with the hook and the full-access predicate a test chooses.
func registerModelsToolsForTest(t *testing.T, admin ManageAdmin, hook func(ctx context.Context, kind string, payload any) (string, bool, error), fullAccess func(string) bool) (*llm.Tool, *llm.Tool) {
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

// The read lists model services with no key in it, and describes what a change
// to one may name.
func TestModelServicesAreListedAndDescribed(t *testing.T) {
	read, _ := registerModelsToolsForTest(t, &modelsAdminFake{}, nil, nil)

	exec, err := read.Execute(context.Background(), `{"action":"list","kind":"models"}`)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	models := kindListedForTest(t, exec.Result.(string), "models")
	if len(models) != 1 || models[0]["id"] != "llm-1" || models[0]["key_set"] != true {
		t.Fatalf("models = %v", models)
	}
	exec, err = read.Execute(context.Background(), `{"action":"describe","kind":"models"}`)
	if err != nil {
		t.Fatalf("describe: %v", err)
	}
	for _, wanted := range []string{`"kind":"models"`, ManageOpModelAdd, ManageOpModelSetDefault, "model.api_key"} {
		if !strings.Contains(exec.Result.(string), wanted) {
			t.Fatalf("describe does not carry %s:\n%s", wanted, exec.Result)
		}
	}
	if strings.Contains(exec.Result.(string), "skill.source") {
		t.Fatalf("describe must not carry another kind's fields:\n%s", exec.Result)
	}
}

// A model service's add is asked about on the engine's own lines and stored
// through the port only once it is approved. The key rides in the tool's
// argument and in nothing the user is shown.
func TestModelAddAsksThenStoresThroughThePort(t *testing.T) {
	const effect = "It can be chosen from the next turn on."
	admin := &modelsAdminFake{
		plan:    KindPlan{Changes: []SettingsChange{{Path: "model:openai/gpt api_key", After: "set"}}, Effect: effect},
		outcome: KindOutcome{Effect: effect, Entry: map[string]any{"id": "llm-2", "check": "ok"}},
	}
	hook := &approvalRaisingHook{}
	_, write := registerModelsToolsForTest(t, admin, hook.hook, nil)
	const key = "sk-live-0123456789abcdef"
	arguments := `{"op":"model_add","model":{"provider":"openai","model":"gpt","base_url":"https://api.example.invalid/v1","api_key":"` + key + `"}}`

	_, err := write.Execute(context.Background(), arguments)
	var rae *tool.RequiresActionError
	if !errors.As(err, &rae) || rae == nil {
		t.Fatalf("err = %v, want the approval gate", err)
	}
	if len(admin.planned) != 1 || len(admin.applied) != 0 {
		t.Fatalf("planned %+v, applied %+v; asking must plan and not apply", admin.planned, admin.applied)
	}
	planned := admin.planned[0]
	if planned.Op != ManageOpModelAdd || planned.Kind != KindModels || planned.Name != "" ||
		planned.Model == nil || *planned.Model.APIKey != key {
		t.Fatalf("the engine was asked to plan %+v", planned)
	}
	payload, _ := json.Marshal(hook.last)
	if stringFromTestAny(hook.last["title"]) != "Model service change" || stringFromTestAny(hook.last["justification"]) != effect ||
		len(settingsChangesOf(hook.last["changes"])) != 1 {
		t.Fatalf("the question must carry the engine's lines, the kind's title and its sentence:\n%s", payload)
	}
	if strings.Contains(string(payload), key) {
		t.Fatalf("the question carries a key:\n%s", payload)
	}

	exec, err := write.Execute(tool.WithApprovedActionID(context.Background(), rae.ActionID), arguments)
	if err != nil {
		t.Fatalf("approved replay: %v", err)
	}
	if len(admin.applied) != 1 || hook.called() != 1 || !strings.Contains(exec.Result.(string), `"check":"ok"`) {
		t.Fatalf("applied %+v, asked %d times, result %s; want one apply, one question, the engine's entry", admin.applied, hook.called(), exec.Result)
	}
}

// A refused operation is the call's error, an unchanged one asks nothing, and
// arguments that name no change are refused before the engine is consulted.
func TestModelOperationsRefuseBeforeAsking(t *testing.T) {
	hook := &approvalRaisingHook{}
	refused := &modelsAdminFake{planErr: errors.New("that endpoint is already configured")}
	_, write := registerModelsToolsForTest(t, refused, hook.hook, nil)
	if _, err := write.Execute(context.Background(), `{"op":"model_add","model":{"provider":"openai","model":"gpt","base_url":"https://api.example.invalid/v1","api_key":"k"}}`); err == nil ||
		!strings.Contains(err.Error(), "already configured") {
		t.Fatalf("a refused add must come back as the engine's refusal, got %v", err)
	}
	unchanged := &modelsAdminFake{plan: KindPlan{Changes: []SettingsChange{{Path: "model:llm-1", Before: "llm-1", After: "llm-1", Unchanged: true}}}}
	_, write = registerModelsToolsForTest(t, unchanged, hook.hook, nil)
	exec, err := write.Execute(context.Background(), `{"op":"model_update","name":"llm-1","model":{"model":"gpt"}}`)
	if err != nil || !strings.Contains(exec.Result.(string), "Nothing to change") || len(unchanged.applied) != 0 {
		t.Fatalf("an update that moves nothing must ask and write nothing, got %v %s", err, exec.Result)
	}

	asked := 0
	counting := func(context.Context, string, any) (string, bool, error) { asked++; return "a", true, nil }
	settled := &modelsAdminFake{}
	_, write = registerModelsToolsForTest(t, settled, counting, nil)
	for name, arguments := range map[string]string{
		"an add with a name":      `{"op":"model_add","name":"llm-9","model":{"provider":"openai","model":"gpt","base_url":"https://x.invalid","api_key":"k"}}`,
		"an add with no spec":     `{"op":"model_add"}`,
		"an update with no field": `{"op":"model_update","name":"llm-1"}`,
		"an update with no name":  `{"op":"model_update","model":{"model":"gpt"}}`,
		"a removal with a spec":   `{"op":"model_remove","name":"llm-1","model":{"model":"gpt"}}`,
		"a test with no name":     `{"op":"model_test"}`,
		"a default with no name":  `{"op":"model_set_default"}`,
		"a skill op with a model": `{"op":"skill_enable","name":"alpha","model":{"model":"gpt"}}`,
		"an MCP op with a model":  `{"op":"mcp_remove","name":"web","model":{"model":"gpt"}}`,
	} {
		if _, err := write.Execute(context.Background(), arguments); err == nil {
			t.Fatalf("%s: the call must be refused", name)
		}
	}
	if asked != 0 || len(settled.planned) != 0 {
		t.Fatalf("asked %d times, planned %+v; an argument error is settled first", asked, settled.planned)
	}

	// A default names its agent; an update carries exactly the fields it sends.
	_, write = registerModelsToolsForTest(t, settled, hook.hook, nil)
	if _, err := write.Execute(context.Background(), `{"op":"model_set_default","name":"llm-1","agent":" reviewer "}`); err != nil {
		t.Fatalf("set default: %v", err)
	}
	if _, err := write.Execute(context.Background(), `{"op":"model_update","name":" llm-1 ","model":{"api_key":"sk-new"}}`); err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(settled.planned) != 2 {
		t.Fatalf("planned %+v, want two operations", settled.planned)
	}
	set, update := settled.planned[0], settled.planned[1]
	if set.Agent != "reviewer" || set.Model != nil || update.Name != "llm-1" || update.Model == nil ||
		update.Model.APIKey == nil || *update.Model.APIKey != "sk-new" || update.Model.Provider != "" {
		t.Fatalf("the engine was asked to plan %+v", settled.planned)
	}
}

// settingsChangesOf reads the changes a question carries.
func settingsChangesOf(value any) []SettingsChange {
	changes, _ := value.([]SettingsChange)
	return changes
}
```



**Verify**：

```bash
gofmt -l pkg/run
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/run -count=1 -run 'TestModel' -v 2>&1 | grep -E '^(--- |ok|FAIL)'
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

再做一次反证：在 `pkg/process/manage_models.go` 的 `plan` 里把 `} else if found {` 这一行（**整个文件里只有这一处**）临时改成 `} else if found && false {`，跑

```bash
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1 -run 'TestModelAddIsSettledBeforeItIsAskedAbout'
```

应当 `FAIL`，报 `An error is expected but got nil`（一个端点已经被配置了，添加却没有拒绝）；改回去之后 `ok`。把两次结果记进 Implementation Status。

## Test plan

自动化之外，这些需要一个人在真实会话里看（本计划干跑没有覆盖）：

1. 说“加一个 DeepSeek 的模型服务，模型 deepseek-chat，地址 `https://api.deepseek.com/v1`，key 是 sk-…”。模型先调 `forebrain_manage`（`kind: models`），再调 `forebrain_manage_write`（`op: model_add`）。卡片上是 `model:deepseek/deepseek-chat provider: (unset) → deepseek`、`… base_url`、`… api_path: (unset) → /chat/completions`、`… api_key: (unset) → set`，以及“下一轮起可选、保存后会发一条短消息”那一句。批准之后结果里 `check` 是 `ok`，整段对话、卡片和待办动作里都搜不到 key 的明文；下一轮 `/model` 的清单里有它。
2. 故意给一个错的 key：结果里 `check` 是 `failed: the API key was refused`，行仍然在清单里。
3. 同一个端点再添加一次：被拒绝，并提示用 `model_update`。
4. 说“把刚才那个模型服务的 key 换成 sk-…”：卡片上是 `model:<id> api_key: set → changed`。
5. 删一个正被某代理当默认的模型服务：被拒绝，拒绝语是“它是 main 的默认模型；先选另一个默认”。
6. 一个来自登录订阅的模型服务：添加被拒绝并指向 `/connect`。

## Done criteria

全部必须成立。

- [ ] `wc -l pkg/process/manage_models.go pkg/process/manage_models_test.go` 依次是 495、307（逐字节照抄所以是精确值）
- [ ] `grep -c 'run.KindModels: modelAdmin{}' pkg/process/manage_kinds.go` 返回 `1`
- [ ] `grep -c 'enum=model_add' pkg/run/manage_tools.go` 返回 `1`；`grep -c 'Model \*ModelSpec' pkg/run/manage_tools.go pkg/run/manage_kinds.go` 两行都是 `1`
- [ ] `grep -c 'sk-live' pkg/process/manage_models.go` 返回 `0`（测试文件里才有这个假 key）
- [ ] Step 4 的 6 条、Step 5 的 3 条新测试全部 PASS；`TestModelApplyAddStoresAndChecksOnce` 里没有任何网络访问
- [ ] Step 6 的反证做过：改坏后红，恢复后绿
- [ ] `gofmt -l pkg/process pkg/run` 无输出
- [ ] `go vet` 对四个包 exit 0
- [ ] 六个包加 `pkg/architecture` 的全量测试 exit 0；`./...` 全量 exit 0
- [ ] `git status --porcelain` 只列 Scope 里的路径
- [ ] `plans/README.md` 的状态行已更新

## STOP conditions

以下任何一条出现，停下并上报，不要自行绕过：

- Step 0 的第三条返回 `0`：501 没有落地。
- Step 0 的六个签名检查里任何一条不是 `1`。本计划调用的引擎函数变了；这是需要重新计划的信号，不是改内联代码来适配的信号。
- 漂移检查列出了 Scope 之外的文件的改动，而且不是 `pkg/process/llm_models.go`、`pkg/config/llm_models.go`、`pkg/state/config_store.go`、`pkg/config/agent_llm.go` 这四个——它们的门是上面的签名检查。
- 某个 **Find** 块在文件里出现的次数不是恰好一次。用 `grep -n -F` 确认后原样上报。
- Step 2 之后 499 或 501 的任何一条测试失败。**不要修改它们的断言**。
- `pkg/architecture` 报任何一条。
- 测试在 `pkg/process` 里发起了真实的网络访问。`modelAdmin` 的 `probe` 字段就是为了让测试替换它；如果某个测试没用上它，是测试写错了，不是让你去容忍网络访问。
- 你想加上能力项、请求参数或自定义协议；想让工具添加或修改登录订阅的模型；想让卡片、结果或清单带出 key 的值、甚至它的末四位；想让 `model_test` 不经确认。
- 你想去改 `UpsertLLMModel`、`DeleteLLMModel`、`SetAgentDefaultModel`、`ProbeLLMModel` 或 web 模型页的处理函数。本计划只调用它们。
- 某一步的验证在合理修正一次之后第二次仍然失败。

## Maintenance notes

给落地之后拥有这块代码的人：

- **加一类里的一种操作，比加一类小得多**：`kindOps` 加一行、`kindDescriptions` 加一句、工具入参的 `Op` 枚举加一个值、`manageKindsWrite` 那句常量改一下、引擎的 `plan`/`apply` 各加一个分支。
- **“添加”和“修改”走两条路不是重复**。`UpsertLLMModel` 按身份认行，适合添加；`modelUpdatedRow` 按 id 认行，适合修改。哪天存储层提供一个按 id 的 upsert，这两条可以合成一条。
- **key 的三层**：`modelEntry` 只说 `key_set`；`modelAddChanges` 写 `set`；`modelUpdateChanges` 写 `changed`。`modelProbeInput` 把 key 交给检查函数，不交给别的任何东西。检查失败的句子可以原样重复，因为 `probeFailure` 已经保证它不带 key 也不带 URL——如果哪天有人往 `ProbeLLMModel` 的错误里加了原始信息，这一层就漏了。
- **同步配置在测试里看不到**。`SyncConfigFromDB` 对手工搭的环境是空操作，所以“下一轮生效”只能靠真实界面验证；web 模型页的同一条路径有网关自己的测试。
- **明确推迟的后续项**：
  1. 能力项、请求参数、自定义协议——留给 web 模型页。
  2. 统一 web 模型页的处理函数和本计划走的引擎函数：现在两条路径各有各的校验。
  3. 清单里带上“额度归零”的标记——另一份在写的计划正在加它。

## Implementation Status

（执行者完成后填写：提交哈希、Step 6 反证的两次结果、六个包加 `pkg/architecture` 的结果、`./...` 全量的结果。）
