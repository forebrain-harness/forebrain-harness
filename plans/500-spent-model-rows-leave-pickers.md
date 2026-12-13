# [500] 额度归零的模型行从选择列表消失（不删行，额度回来即恢复）

> 归属：[498](498-zcode-prefix-and-quota-models.md) §9 遗留项的立项。owner 2026-12-13：「旧模型行额度归零也要消失，立项做掉」。
> 状态：IN PROGRESS（2026-12-13 tech lead 起草，待执行）

## 1. 要做什么

498 让 Start Plan 的**提供列表**（登录/添加模型时的 `Offers`）只含有额度的模型，但**已经落库的旧模型行**（`fb_llm_models` 里 `source = zcode-start-plan` 的行）在额度归零后仍留在 `/model` 等选择列表里。本计划让这类行在「其订阅报告该模型无可用额度」时从**三端一切供用户选择的模型列表**里消失，额度恢复时自动回来。

**机制裁定（tech lead，已核实代码结构）**：不删行，不迁库。在「库行 → 运行时视图」的投影处给行打一个只存在于内存的 `NoQuota` 标记，由唯一的选择列表源 `turn.ModelChoices` 一处生效。理由：

- 删除行会丢掉用户在行上改过的能力项，且周期性桶（Start Plan 的桶可以是每日重置的，本机的恰好是一次性桶）归零后行无法自己回来；
- 删除必须过 `process.DeleteLLMModel` 的引用守卫（被 agent 默认模型/子代理定义钉住的行不能删，plan 345），而组合配置的代码拿不到各 surface 的生效配置；打标记不删行，钉住的引用始终可解析，没有这个风险；
- 选择列表只有 **一个源**：`turn.ModelChoices(cfg, agentName)`（`pkg/turn/models.go:859`）——TUI 的 `/model`（`pkg/turn/executor.go` 的 `execModel`，注释「/model on every surface」）、选中校验 `chooseModel`、思考档位 `chooseReasoningEffort`、计划评审选择器 `PlanReviewModelOptions`（`approval.go:1330`）、网关 `/api/llm-models/choices`（`models_api.go:831`，注释「the one list every model picker reads」）与会话模型选项 `sessionModelOptions`（`api_extra.go:1933`）全部读它；web 与 VS Code 的选择器读的是这两个网关端点。在一处过滤即三端一致。

**明确不属于「选择列表」、保持不变**：管理列表 `GET /api/models`（web/VS Code 的「设置 › 模型」页仍看得到、改得了、删得了这行）；默认模型解析（`EffectiveDefaultLLMFor`，被钉住的默认不受影响）；会话当前正在用的模型（行仍在，请求会得到 496 的可读 402 文案，用户随后在选择器里换一个）。

## 2. 事实（tech lead 已核实）

- 投影链：`state.LLMModel` 行 →（`pkg/process/config_db.go` `composeSectionsFrom`，`out.LLMModels, err = llmModelsFromRows(models)`）→ `appcfg.LLMModelConfig`（`pkg/config/llm_models.go:19`）→ `appcfg.ConfiguredLLMs(root)` → `ProviderFromModelRow` → `AgentLLMProviderConfig`（`pkg/config/agents.go:220`，已有多个只存在于运行时的字段，如 `SubagentAllowed bool \`yaml:"-" json:"-"\``）→ `turn.ModelChoices`。
- 活的组合入口只有一个：`composeSectionsFrom`（`composeConfigFrom`、网关的 `ComposedPersistedConfig` 都经它；网关每个请求都重新组合，`llmModelScope → persistedConfig`）。`pkg/process/llm_models.go:163` 的 `root.LLMModels, err = llmModelsFromRows(rows)` 是**迁移期**检查用的临时视图，不是运行时视图，本计划不动它——执行器开工时列出 `llmModelsFromRows` 的全部调用方确认这一点。
- 组合函数只拿到 `(cfgPath, db)`，没有 `Environment`；home 是配置路径所在目录（`<home>/forebrain.yaml`）。
- **`pkg/subscription` 已经 import `pkg/process`**（`registry.go` 的 `ProvisionRows` 调 `process.UpsertLLMModel`），所以 `process` 不能反向 import 它。现成的倒置先例：`process.InstallConfigSectionValidator(cfgPath, db)`（`config_db.go:424`）这种「process 声明安装函数、上层安装」的包级模式。插件的挂载在 `cmd/forebrain/plugins_local_gen.go`（blank import）。
- 订阅注册表：`subscription.Register(sub)`、`subscription.ByID(id)`（`registry.go:255/294`），`Subscription.ID() string`；没有遍历函数。`fb_llm_models` 行带 `Source`（写入者＝订阅 id，Start Plan 为 `zcode-start-plan`）与 `SourcePlan`（`start-plan`）。`pkg/subscription` 已 import `pkg/state`（volcengine 读 `state.LLMModelStore`）。
- 配置指纹：`configSnapshotFingerprint(composed)` → `llmModelsFingerprintWireFrom` 逐字段枚举 `LLMModelConfig`；`SyncConfigFromDB` 只在指纹变化时采纳新配置（`applyComposedConfigLocked`）。
- 快照：498 之后凭据记录的 `start_plan.models[]` 记着每个桶的显示名、capability、可用量；`startPlanSnapshotCovers(snapshot, modelID)`（`startplan.go`）是「有额度」判定。快照只在余额读取**成功**时由 `cacheStartPlanSnapshot` 写入；`!balance.HasPlan` 时它不写——所以计划过期后旧快照会一直留着。
- 「Unavailable」一词在基线里已有 10 个文件用于别的含义，新字段不得用这个名字。

## 3. 范围

**基线**：dev `71c032cb`。worktree `.worktrees/500-spent-model-rows-leave-pickers`。

**只允许改**：

| 文件 | 改动 |
|---|---|
| `pkg/config/llm_models.go`（＋ `llm_models_test.go`） | `LLMModelConfig.NoQuota bool`；`ProviderFromModelRow` 带出 |
| `pkg/config/agents.go` | `AgentLLMProviderConfig.NoQuota bool \`yaml:"-" json:"-"\``（`CloneAgentLLMProviderConfig` 是整结构拷贝，自动带上） |
| `pkg/turn/models.go`（＋ `models_test.go`，必要时 `executor_test.go`） | `ModelChoices` 跳过 `NoQuota` 的条目 |
| `pkg/process/config_db.go`（＋ `config_db_test.go`）、新建 `pkg/process/model_row_backer.go`（＋测试） | 安装函数 `InstallModelRowBacker`；`composeSectionsFrom` 打标；指纹线加该字段 |
| `pkg/subscription/row_backing.go`（新建，＋测试）、`registry.go` | `RowBacker` 可选接口、`RowsWithoutQuota` 分发器、`init` 安装、注册表遍历 |
| `plugins/subscriptions/zcode/startplan.go`、`auth.go`（＋ `startplan_test.go`） | `RowsBacked` 实现；快照 `NoPlan`；`Offers`/`Account` 认它 |

**明确不动**：`pkg/gateway/**`、`frontend/**`、`editors/**`、`pkg/state/**`（不加列、不迁移）、`pkg/tui/**`、任何删除行的代码、Coding Plan（`zcode`）的任何行为、496/498 已落地的传输与请求体映射。

## 4. 漂移检查（基线与开工 HEAD 两端计数都须等于下表；不等即 STOP）

命令形如 `git show 71c032cb:<path> | grep -c -F -- '<锚>'` 与 `grep -c -F -- '<锚>' <path>`。

| 文件 :: 锚 | 期望 |
|---|---|
| `pkg/config/llm_models.go` :: `type LLMModelConfig struct` | 1 |
| `pkg/config/llm_models.go` :: `func ProviderFromModelRow(` | 1 |
| `pkg/config/agents.go` :: `type AgentLLMProviderConfig struct` | 1 |
| `pkg/config/agents.go` :: ``SubagentAllowed bool `yaml`` | 1 |
| `pkg/turn/models.go` :: `func ModelChoices(` | 1 |
| `pkg/turn/models.go` :: `for _, configured := range appcfg.ConfiguredLLMs(cfg) {` | 1 |
| `pkg/turn/executor.go` :: `choices := ModelChoices(settings.Config, settings.AgentName)` | 3 |
| `pkg/turn/approval.go` :: `entries := ModelChoices(cfg, agentName)` | 1 |
| `pkg/gateway/models_api.go` :: `choices := turn.ModelChoices(scope.cfg, scope.agentID)` | 1 |
| `pkg/gateway/api_extra.go` :: `choices := turn.ModelChoices(cfg, agentName)` | 1 |
| `pkg/process/config_db.go` :: `func composeSectionsFrom(` | 1 |
| `pkg/process/config_db.go` :: `out.LLMModels, err = llmModelsFromRows(models)` | 1 |
| `pkg/process/config_db.go` :: `func InstallConfigSectionValidator(` | 1 |
| `pkg/process/config_db.go` :: `type llmModelsFingerprintWire struct` | 1 |
| `pkg/process/llm_models.go` :: `root.LLMModels, err = llmModelsFromRows(rows)` | 1 |
| `pkg/subscription/registry.go` :: `func Register(sub Subscription) {` | 1 |
| `pkg/subscription/registry.go` :: `func ByID(id string) (Subscription, bool) {` | 1 |
| `plugins/subscriptions/zcode/startplan.go` :: `func startPlanSnapshotCovers(` | 1 |
| `plugins/subscriptions/zcode/startplan.go` :: `func startPlanQuotedModels(` | 1 |
| `plugins/subscriptions/zcode/startplan.go` :: `func cacheStartPlanSnapshot(` | 1 |
| `plugins/subscriptions/zcode/startplan.go` :: `func (startPlanSubscription) Offers(` | 1 |
| `plugins/subscriptions/zcode/startplan.go` :: `func (startPlanSubscription) Account(` | 1 |
| `plugins/subscriptions/zcode/auth.go` :: `Models []zcodeStartPlanModel` | 1 |
| `pkg/subscription/row_backing.go`、`pkg/process/model_row_backer.go` 存在 | 否 |
| `git grep -c NoQuota 71c032cb -- pkg plugins` 命中的文件数 | 0 |

## 5. 构建与测试命令（worktree 根目录）

```bash
mkdir -p third_party && for d in libtokenizers pdfium; do ln -s /Users/doudou/workspace/unionj-cloud/forebrain-harness/third_party/$d third_party/$d; done
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
CGO_ENABLED=1 go test -tags fts5 ./pkg/config/ ./pkg/turn/ ./pkg/process/ ./pkg/subscription/ ./plugins/subscriptions/zcode/ -count=1   # 期望全 ok
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture/ -count=1                                                                        # 分层与扇出守卫
gofmt -l cmd pkg third_party plugins                                                                                                  # 期望无输出
CGO_ENABLED=1 go vet -tags fts5 ./...                                                                                                 # 期望无输出
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 -p 4 ./... -count=1                                                   # 收尾前跑一次，期望全 ok
```

全量测试需要 `pkg/gateway/dist`（architecture 守卫）：worktree 里没有就先 `cd frontend && pnpm install && pnpm build`。本计划不改前端，不需要跑 `pnpm typecheck/test`。不要 `git stash`；按路径暂存，不要 `git add -A`。

## 6. 步骤

### 步骤 1 — 运行时视图上的标记（`pkg/config`）

- `LLMModelConfig` 增 `NoQuota bool`，注释写明：写入这行的订阅报告该模型已无可用额度（plan 500）；只影响选择列表，不影响解析、执行与持久化。
- `AgentLLMProviderConfig` 增 `NoQuota bool \`yaml:"-" json:"-"\``，与 `SubagentAllowed` 同款注释风格（runtime-only，`ConfiguredLLMs` 从行投影）。
- `ProviderFromModelRow` 把它带出。
- 测试（`llm_models_test.go`，沿用 `TestConfiguredLLMs*` 的写法）：一行 `NoQuota=true` 经 `ConfiguredLLMs` 后条目带该标记；yaml 往返不出现该字段。

### 步骤 2 — 选择列表源过滤（`pkg/turn`）

`ModelChoices` 在遍历 `appcfg.ConfiguredLLMs(cfg)` 时跳过 `configured.NoQuota` 的条目。其它一律不动：排序、默认项解析、`ModelChoice` 形状都不变。`EffectiveDefaultLLMFor` **不**跳过（见 §1）。

测试（`models_test.go`）：三行其中一行 `NoQuota` → `ModelChoices` 只回两行且顺序不变；全 `NoQuota` → 空切片；`PlanReviewModelOptions` 同样不含该行；`execModel` 在「其它行都在」时列表不含它、在「只剩它」时回既有的「This agent has no models configured.」；`chooseModel`/`chooseReasoningEffort` 对它的行 id 回既有的「That model is no longer configured for this agent.」。

### 步骤 3 — process 侧：安装函数与打标（`pkg/process`）

- 新文件 `model_row_backer.go`，照 `InstallConfigSectionValidator` 的包级安装模式：

```go
// ModelRowBacker names the configured model rows the install's subscriptions
// will not stand behind right now — the account has no quota left for them —
// keyed by row id. nil means nothing is known.
type ModelRowBacker func(ctx context.Context, home string, db *sql.DB, rows []state.LLMModel) map[string]bool

// InstallModelRowBacker installs the backer pkg/subscription provides: that
// package imports this one to provision rows, so the composition root cannot
// import it back. The zero install names nothing.
func InstallModelRowBacker(backer ModelRowBacker)
```

  （带读写锁的包级变量与读取函数，命名随本文件既有风格。）
- `composeSectionsFrom`：在 `out.LLMModels, err = llmModelsFromRows(models)` 之后，用**已经读到的** `models` 行调用背书函数（不增加第二次查库），`home` 取 `filepath.Dir(cfgPath)`，把命中的行 `NoQuota = true`。没有安装背书函数 → 原样。背书函数出错/返回 nil → 原样（未知即不隐藏）。
- `llmModelsFingerprintWire` 增 `NoQuota bool`，使「额度归零/恢复」这种只改标记的变化也会让 `SyncConfigFromDB` 采纳新配置。
- 测试（`config_db_test.go` 或新文件的测试）：安装一个假背书函数（测试结束恢复原状），经 `composeConfigFrom` 组合后，命中的行在 `ConfiguredLLMs` 里带 `NoQuota`；再改假背书函数的答案，`SyncConfigFromDB` 必须采纳（指纹变化）；未安装时与基线行为一致。

### 步骤 4 — subscription 侧：可选接口与分发（`pkg/subscription`）

新文件 `row_backing.go`：

```go
// RowBacker is a subscription that can vouch for the model rows it wrote:
// whether the account may still spend on each of them, as the subscription's
// last read saw it.
type RowBacker interface {
	// RowsBacked answers, for rows whose Source is this subscription's id,
	// whether each still has quota. known is false when the subscription
	// cannot say — it has not read the account, or the read failed — and
	// then nothing it wrote is hidden.
	RowsBacked(ctx context.Context, env Env, rows []state.LLMModel) (backed map[string]bool, known bool)
}

// RowsWithoutQuota is the backer the composition root installs: every row
// whose subscription says the account has no quota left for it.
func RowsWithoutQuota(ctx context.Context, home string, db *sql.DB, rows []state.LLMModel) map[string]bool

func init() { process.InstallModelRowBacker(RowsWithoutQuota) }
```

- `registry.go` 增一个遍历函数（如 `Each(func(Subscription) bool)` 或返回快照切片的 `All()`），`RowsWithoutQuota` 按 `row.Source` 分组后 `ByID` 查订阅；不是 `RowBacker`、`known == false`、或出错 → 该订阅的行全部视为有额度。
- 测试：注册一个唯一的测试订阅（实现 `RowBacker`）——命中/不命中、`known=false`、非 `RowBacker` 订阅、`Source` 为空的行四种情形；`db == nil` 时返回 nil。

### 步骤 5 — Start Plan 订阅实现背书（`plugins/subscriptions/zcode`）

- `zcodeStartPlanSnapshot` 增 `NoPlan bool \`json:"no_plan,omitempty"\``：最近一次成功读取发现账号没有有效的 Start Plan。
- `cacheStartPlanSnapshot`：`!balance.HasPlan` 时，若现存快照不是 `NoPlan`，写入 `{NoPlan: true, SeenAt: now}`（不带名称、到期、模型）；`HasPlan` 分支不变。
- 新方法 `(startPlanSubscription) RowsBacked(ctx, env, rows)`：
  - `loadCredentials` 失败、无凭据、或 `creds.StartPlan == nil`，或快照既非 `NoPlan` 又没有 `models`（498 之前的旧记录）→ `(nil, false)`；
  - `NoPlan` → 每一行 `false`，`known = true`；
  - 否则 `backed[id] = startPlanSnapshotCovers(snapshot, row.Model)`，`known = true`。
- `Offers`：`NoPlan` → 空列表、nil error（账号已无该计划）；`startPlanQuotedModels` 同步这条规则（未知仍回全量）。
- `Account`：`NoPlan` 时不带计划名与到期时间（账号行不再把已过期的计划当作现行计划显示）。
- 测试（`startplan_test.go`）：`RowsBacked` 表驱动（上述四类）；`NoPlan` 快照的写入与幂等；`Offers`/`Account` 在 `NoPlan` 下的答案；旧凭据记录（无 `no_plan`/`models`）读回后仍为「未知」。

### 步骤 6 — 选择列表的新鲜度（必须核实并写进 NOTES）

标记在每次组合时重算：网关每个请求重新组合；TUI 的 `/model` 读的是 `ModelSettings(ctx.SessionID)` 给的 `Config`。执行器要查清这份 `Config` 的来源——若它不是在 `/model` 被调用时（或每次轮次边界 `SyncConfigFromDB` 之后）重新组合的，就要在 `ModelSettings` 的实现处补一次同步，保证「额度刷新把某行判为归零之后，用户紧接着打开 `/model`」看到的是新列表。把结论、改动（如有）与证据写进 NOTES；对应测试：背书答案翻转后 `SyncConfigFromDB` → `ModelChoices` 结果随之变化。

### 步骤 7 — 三端验收（不需要活凭据，不碰厂商）

验收不依赖真实额度：背书只读**存储里的快照**。在一份全新的隔离 home 里造出确定状态：

1. 模型行（照 `model_seed.sh` 的写法落 `fb_llm_models`）：`zcode-start-plan` 的 `GLM-5.4` 与 `GLM-5.3-Flash` 两行（`source = zcode-start-plan`、`source_plan = start-plan`、`base_url = https://zcode.z.ai/api/v1/zcode-plan/anthropic`、`api_path = /v1/messages`），加一行无关模型（假 provider 的 `deepseek/deepseek-chat`、key `sk-local-fake`）作为对照。
2. 凭据记录（照 `loadCredentials` 的读取优先级，用产品自己的存储函数或等价的 SQL/文件写）：`jwt` 填一个明显是占位的字符串，`start_plan` 快照里 `models = [{GLM-5.4, model:glm-5.4, available: 100}, {GLM-5.3-Flash, model:glm-5.3-flash, available: 0}]`。
3. **TUI**：用 `.forebrain/skills/.versions/run-forebrain/v2/driver.sh` 的做法（读 SKILL.md；自备 `FOREBRAIN_RUN_WORK`/`SESSION`/`PORT`；上一轮执行者是在自己的 tmux 会话里逐字复刻启动的，也可）跑本 worktree 的二进制，`/model` 后 `$D screen`：有 `zcode-start-plan/GLM-5.4` 与对照行，**没有** `GLM-5.3-Flash`。
4. **网关（web 与 VS Code 的数据源）**：`GET /api/llm-models/choices` 的 JSON 里没有 `GLM-5.3-Flash`、有 `GLM-5.4` 与对照行；`GET /api/models`（管理列表）里 `GLM-5.3-Flash` **仍在**。
5. **web 画面**：用浏览器打开该隔离实例，截图模型选择器（有条件的执行器用 `capture` 工具；至少给出 choices 端点的 JSON 作为证据），不含 `GLM-5.3-Flash`。
6. **翻转**：把快照改成 `GLM-5.3-Flash available: 500` → choices 端点与 `/model` 重新出现该行；再改成 `no_plan: true` → 两行 Start Plan 模型都消失、对照行仍在。
7. 全程不提交任何推理请求；凭据记录里的 `jwt` 是占位串，厂商探测会失败——这是预期的，不影响本验收。证据（命令与输出片段）写进报告 NOTES。

## 7. 完成判据

- [ ] §4 漂移检查全部相等。
- [ ] §5 的五条命令全部达到期望结果（`pkg/architecture` 通过；全量 `-p 4` 全 ok，已知两个负载型 flake 单跑绿即记入 NOTES）。
- [ ] `git diff --name-only 71c032cb` ⊆ §3 表里的文件（含对应 `_test.go`）。
- [ ] `git diff 71c032cb -- pkg/gateway pkg/state pkg/tui frontend editors` 为空。
- [ ] `git grep -n Unavailable 71c032cb..HEAD -- pkg/config pkg/turn pkg/process pkg/subscription` 没有因为本计划新增命中（新字段叫 `NoQuota`）。
- [ ] `TestStartPlanPromptSectionsMatchZCode420` 与 496/498 的其余用例原样通过。
- [ ] 步骤 7 的七项都有证据：归零的行在 TUI `/model`、choices 端点、web 画面三处都不出现；管理列表仍有；对照行全程不受影响；翻转后行为符合预期。
- [ ] 提交带 `-s`（DCO）；建议按步骤 1–2、3–4、5 拆成两三条提交。

## 8. STOP 条件

- 漂移检查任一不等；或必须改 §3 之外的文件才能完成（包括发现必须迁库、必须改网关或前端才能让某一端生效）。
- `pkg/architecture` 因本计划失败且无法在范围内修复。
- 步骤 6 发现 `/model` 的 `Config` 来自一条无法在轮次边界之外刷新的路径，且补同步会违反「首帧路径不做重活」之类的既有约束：停下报告，不要自行扩大改动。
- 同一检查连续两次同因失败：停下复盘。

## 9. 维护说明

- 真相只有一处：订阅凭据记录里的快照（最近一次**成功**的余额读取）。隐藏的时效＝额度的刷新节奏（`Usage`/`Probe`/`Start`）。没读过、读失败、或 498 之前的旧记录 → 一律不隐藏（未知即不隐藏）。
- 行没有被删：用户在行上改过的能力项都还在；额度回来（或周期性桶重置后下一次成功读取）行自动回到列表。
- 被判无额度的行若恰是某 agent 的 `default_model`，默认解析不变——空选择仍会落到它并得到 496 的可读 402 文案；是否让默认解析也跳过无额度的行，留作单独裁决。
- 新订阅要让「归零即消失」生效，只需实现 `RowBacker`；不实现则其行永不被隐藏。
- 评审重点：`composeSectionsFrom` 没有增加第二次查库；未安装背书函数时组合结果与基线逐字节一致；指纹线包含新字段；`ModelChoices` 之外的任何解析路径都没有读这个标记；`NoPlan` 快照不会抹掉账号行需要的其它信息。

## Implementation Status

**APPROVE，已快进合入 dev（2026-12-13）**：`ac43f030 feat(turn): spent model rows leave the pickers`、`b073febd feat(process): mark rows the subscriptions no longer stand behind`、`3e4e2214 feat(zcode): vouch for the Start Plan rows from the last read`、`f0e9ae23 refactor(subscription): drop the registry walk nothing calls`（均带 DCO）。执行者 `zhipuai/glm-5.3-flash`（max），worktree `.worktrees/500-spent-model-rows-leave-pickers`，一轮返修。

- **落地**：`appcfg.LLMModelConfig.NoQuota` / `AgentLLMProviderConfig.NoQuota`（`yaml:"-" json:"-"`，只存在于运行时视图）；`turn.ModelChoices` 跳过带标记的行（TUI `/model`、选中校验、思考档位、计划评审选择器、网关 choices 与会话模型选项全部随之生效）；`process.InstallModelRowBacker` 安装槽，`composeSectionsFrom` 用**已读到的**模型行打标（不增加查库，home 取配置路径所在目录），标记进配置指纹；`pkg/subscription` 的 `RowBacker` 可选接口与 `RowsWithoutQuota` 分发器（`init` 安装；未知即不隐藏）；Start Plan 实现 `RowsBacked`，快照新增 `NoPlan`（计划过期时写入，`Offers` 为空、账号行不再把过期计划当作现行计划）。
- **评审复核（tech lead 本机重跑）**：全量 `-p 4` 43 包全 ok（`EXIT=0`，返修前）、`pkg/architecture` 通过、gofmt/vet 干净；逐行读过全部源码 hunk；返修后 `pkg/subscription`、`pkg/architecture`、`pkg/config`、`pkg/turn` 重跑 ok。返修项＝删除没有生产调用方的 `registry.Each`（我的计划措辞含糊所致），`registry.go` 回到与基线字节一致。
- **三端证据**（执行者的隔离 home，合成快照＋占位 jwt，零推理请求）：TUI `/model` 在状态 A（GLM-5.4 有额度、GLM-5.3-Flash 为 0）只列对照行与 `GLM-5.4`；翻到 B（Flash 恢复）后三行都在；翻到 C（`no_plan`）后只剩对照行。网关 `/api/llm-models/choices` 三态同样，且 B 态**不重启**即恢复；管理列表 `GET /api/llm-models` 三态都含 Flash。web 设置页截图三行都在（管理列表不变量）；web 选择器下拉在无头模式下点不开，以 choices 端点 JSON 为证。
- **tech lead 未能独立复跑的一步**：我想在自己的临时副本上重跑三态端点检查，但没查清隔离网关端口的配置方式（配置在库的 `gateway` 段，不在 yaml 桩文件里），期间一次启动落到了默认端口 6060，随即停掉——没有完成，不再尝试。运行时证据因此以执行者产物＋单测链路（`TestSyncConfigFromDBAdoptsAFlippedMark` 等）为准。
- **新鲜度（步骤 6 结论）**：网关每个请求重新组合；TUI `/model` 读 runner 的实时配置指针，轮次边界 `syncConfigAtBoundary` 与 `/connect` 完成时重组——符合计划接受的规则，未改 `pkg/tui`。即「额度刷新判为归零」之后，TUI 要到下一个轮次边界才会从 `/model` 里消失；归零的那一轮本身会先得到 496 的可读 402 文案。
- **偏差与订正**：①计划把管理列表写成 `GET /api/models`，实际是 `GET /api/llm-models`（前者是模型目录）；②`TestStartPlanThePlanSelection` 的一行断言随 `NoPlan` 行为更新；③process 的测试落在 `config_db_test.go`（架构守卫限制测试文件名最多两个下划线）。
- **遗留**：被判无额度的行若恰是 agent 的 `default_model`，默认解析不变（空选择仍落到它并得到 402）——是否让默认解析也跳过，留待单独裁决；web 选择器下拉的开屏截图缺（无头模式限制）。
