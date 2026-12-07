# 453 下一步推荐的模型与思考强度可配置（＋ turnEnded 生成失败日志）

Status: DONE（2026-12-06 execute ＋评审 APPROVE；worktree `.worktrees/exec-453-prompt-suggestion-model`／分支同名，基点 `272fb9fa`；提交 `b49f8e45` rebase 到 dev `685989a8` 后 **ff-only 落 dev `69bb1449`（未 push）**；记录见文末 Implementation Status）｜ P1 ｜ M ｜ MED ｜ 依赖：无（与 446 / 449 / 450 / 451 / 452 / 454 / 455 无功能重叠；与 ab 的 446/449 只共享两个 Go 文件里的三个枚举位点，见 §2）

## 1. 背景与 owner 指令

**前一轮（已落地，已随 dev `eb068bea` 提交进 HEAD）**：截图报障「composer 里没有下一步推荐」。取证结论＝turn 结束后生成推荐的请求落到了 agent 配置默认模型（`step-5-preview` / opencode），实测一直 HTTP 429，而 `turnEnded` 把错误静默吞掉，于是从不发 `prompt_suggested` 事件、composer 永远没有 ghost。修复＝`pkg/run/compaction.go` 新增 `conversationModelSelection` 并在 `conversationSummarizer` 里调用（turn 之外的会话请求按会话自己存的模型路由），回归测试 `TestConversationSummaryRunsOnTheSessionsOwnModel`。**这两处改动现在在 HEAD 里，本计划不得改动或回滚它们。**

**owner 2026-12-06 两条指令**：

1. 「生成 下一步推荐 的 model 和 thinking level 必须可以在 tui端的/config面板、web端的设置页、vscode插件端forebrain settings页里配置」
2. 「turnEnded 对生成失败必须加一行日志」

**owner 裁决**：

- 2026-12-06（AskUserQuestion）**落点＝Agents**：`agents.prompt_suggestion.{model, reasoning_effort}`，与 `agents.plan_reviewer` / `agents.goal_evaluator` 同形状（`SubagentConfig`）、同校验、同页。TUI 在 `/config › Agents` 页新增一组；Web 在「设置 › 子代理」页；VS Code settings 页新增一个 rail 项。
- 2026-12-06（AskUserQuestion）**思考强度必须先选模型**：沿用现有规则；**空模型＝跟随会话自己的模型和它自己的档位**（今天的行为，完全向后兼容）。
- 2026-12-06（AskUserQuestion，评审后追加）**换模型的成本**：钉到与会话不同的模型后，推荐请求不再命中会话的缓存前缀，每轮按那个模型重计整段历史 —— **接受这个代价，不在任何 UI 上提示**，只写在本计划与代码注释里。
- 2026-12-06（AskUserQuestion，评审后追加）**被钉住的模型行被删时拒绝删除**：与 plan_reviewer / goal_evaluator 一致，把 `agents.prompt_suggestion` 加进 `ModelPins`；加载期校验保持不变。

## 2. 基线、执行位置、漂移检查

- **基线**：dev `eb068bea`（前一轮 bugfix 已随它提交进 HEAD，见 §1；plan 447 已落：`pkg/architecture` 的两个硬编码上限已删，`TestFileNamesHaveAtMostTwoUnderscores` 与 `TestTestFilesCorrespondToProductionFiles` 仍在）。dev 若在执行前又前进（446 → 449 正在派发），按 §2 的内容锚点做漂移检查，不按行号。
- **执行位置**：按仓库既有约定，从 dev 当前 HEAD 起一个独立 worktree `.worktrees/exec-453-prompt-suggestion-model`（建在主工作树的 `.worktrees/` 下），改动留在 worktree 里**不提交**（常设规则 no-git-commits），由 owner 决定合并。bugfix 已在 HEAD，worktree 自然带得上；本计划只新增 `pkg/run/suggestion.go`，与 5f 在主树改的 `pkg/run` 文件不重叠，**不要**在同一棵树里同时改 `pkg/run`。新 worktree 缺 gitignored 的 `third_party/libtokenizers`、`third_party/pdfium`、`pkg/gateway/dist` 时，从主检出复制（`make` 的 fetch 脚本在本机要走 `http://127.0.0.1:7897` 代理），否则 cgo 链接与 `pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 会红。
- **并行 agent 协调**（已通过 peer_send 同步）：
  - `forebrain-harness-5f` 会改 `pkg/run/compaction.go`、`llm_middleware.go`、`orchestration_llm.go`、`streaming_tools.go`（它明确不改 `conversationSummarizer` / `conversationModelSelection`）——本计划不碰这些文件。
  - `forebrain-harness-ab` 的 446/449 会改 `pkg/llm/*`、`pkg/config/llm_models.go`、`pkg/tui/setup.go`、`pkg/gateway/models_api.go`、`pkg/turn/models.go`、`pkg/state/config_store.go`、前端模型表单与 `frontend/e2e/settings-models.spec.ts`、两份 `config-db-settings-preview.html`。**与本计划只有三处共享位点**：`pkg/config/llm_models.go` 的 ModelPin 常量组 / `ModelPin.English()` / `ModelPins()` 的 add 段，`pkg/gateway/models_api.go` 的 `modelPinLabelZH`，`frontend/src/lib/modelPins.ts` 的 `modelPinLabel`。**ab 已确认 446/449 都不改这几处**（446 只动 `llm_models.go` 的 import 与 `ProviderFromModelRow`、`models_api.go` 的 catalog-caps 相关函数），并给了顺序：446 → 449 先落，453 的这三处排在它们之后（446 的 drift check 对这两个文件用整文件哈希；若 453 抢先落，446 的执行者会 `git diff` 确认只有 ModelPin 改动后刷新哈希）。执行 Step 2 与 Step 5 之前仍**先看这几个位点当前形状**（A17–A20），与 §3 摘录不符就 `peer_send` 问 ab，不要硬改。`pkg/architecture/testdata/graph.json` 三个计划都会改写（446/449 各自**无条件**用 `scripts/package-graph.sh` 重新生成），本计划同样无条件重新生成（§5 / Step 8）。

**漂移检查（Step 0 逐条跑，计数不符即 STOP；只认内容，不认行号）**：

| # | 锚点 | 期望 |
|---|---|---|
| A1 | `grep -c 'if err != nil \|\| sugg == "" {' pkg/turn/suggestion.go` | 1 |
| A2 | `grep -c 'func ValidatePlanReviewerModel' pkg/config/agents.go` | 1 |
| A3 | `grep -c 'PlanReviewer SubagentConfig' pkg/config/agents.go` | 1 |
| A4 | `grep -c 'ValidatePlanReviewerModel(r.Agents.PlanReviewer' pkg/config/load.go` | 1 |
| A5 | `grep -c '"agents.plan_reviewer.reasoning_effort"' pkg/process/config_defaults_test.go` | 1 |
| A6 | `grep -c 'func (r \*Runner) conversationModelSelection' pkg/run/compaction.go` | 1（前一轮 bugfix，必须在） |
| A7 | `grep -c 'func TestConversationSummaryRunsOnTheSessionsOwnModel' pkg/run/compaction_test.go` | 1（同上） |
| A8 | `grep -c 'run.CompactionService(s.conversationRunner(sessionID), s.sessStore()).SuggestNextStep' pkg/tui/notify.go` | 1 |
| A9 | `grep -c 'run.CompactionService(s.runnerFor(ctx, sessionID), s.Sessions).SuggestNextStep' pkg/gateway/run_control.go` | 1 |
| A10 | `grep -c 'Path: "subagent_models", Label: "Built-in subagents"' pkg/tui/config_panel_schema.go` | 1 |
| A11 | `grep -c 'path: "agents.plan_reviewer.model"' pkg/gateway/api_extra.go` | 1 |
| A12 | `grep -c 'case planReviewerModelPath:' pkg/gateway/api_extra.go` | 1 |
| A13 | `grep -c "id: 'plan-reviewer-model'" frontend/src/components/settings/PlanReviewerModelGroup.vue` | 1 |
| A14 | `grep -c '<PlanReviewerModelGroup v-if="props.form" bare :form="props.form" />' frontend/src/components/settings/GlobalSubagentsGroup.vue` | 1 |
| A15 | `grep -c "export type SettingsPage = 'models' \| 'accounts';" editors/vscode/src/settingsSurface.ts` | 1（宿主**不改**，见 §4.3） |
| A16 | `ls pkg/run/*.go \| grep -v _test.go \| wc -l` | 33（仅记录；447 已删每包生产文件上限，新文件不再受限） |
| A17 | `grep -c 'ModelPinGoalEvaluator = "goal_evaluator"' pkg/config/llm_models.go` | 1 |
| A18 | `grep -c 'if strings.TrimSpace(root.Agents.GoalEvaluator.Model) == id' pkg/config/llm_models.go` | 1 |
| A19 | `grep -c 'case config.ModelPinGoalEvaluator:' pkg/gateway/models_api.go` | 1 |
| A20 | `grep -c "case 'goal_evaluator':" frontend/src/lib/modelPins.ts` | 1 |

## 3. 现状取证（执行者必读，均为当前工作树实读）

**推荐链路**（`pkg/turn/suggestion.go`）：

```go
// turnEnded 的 goroutine 里
sugg, err := g.cfg.Generate(ctx, sid, runID)
if err != nil || sugg == "" {
    return
}
```

两个 surface 的 `Generate`（`pkg/tui/notify.go` `promptSuggestionConfig`、`pkg/gateway/run_control.go` `promptSuggestionConfig`）都只是 `run.CompactionService(runner, store).SuggestNextStep(ctx, sessionID)`；全仓只有这两个调用点。`pkg/assembly/suggestion.go` `SuggestNextStep` 只调 `s.ConversationSummary(sessionID)`（即 `pkg/run/compaction.go` 的 `conversationSummarizer`），请求走 `r.summaryLLM` 链。

**`r.summaryLLM` 链的模型路由顺序**（`pkg/run/runner.go` `loadLocked`，内→外）：`NewLLMForAgentConfig` → `wrapSessionModelLLM`（按 ctx 里的 session model selection）→ `wrapTypedSubagentProviderLLM` → `wrapSubagentModelOverrideLLM`（按 ctx 里的 `SubagentModelOverride`）→ 若干 prompt 包装 → `withImageHeal` → `wrapNetworkRetryLLM`。`subagentModelOverrideLLM.Execute`（`pkg/run/subagent.go`）只读 `SubagentModelOverrideFromContext(ctx)`，**没有 query-source 之类的额外门禁**，且在 `wrapSessionModelLLM` 的**外层**（配置行因此胜过会话行）；建不出 client 时**返回错误、绝不回落**。所以把 override 挂到 ctx 上就能让推荐请求按配置走，且天然「失败不静默替换」。

**现成的「辅助调用按配置模型＋档位」零件**：

- `SubagentModelOverride{ModelID, Provider, Model, Effort, Entry *appcfg.AgentLLMProviderConfig, Version int64, Caps *llm.ModelOverride, AuthorizedAsCurrent bool}`（`pkg/run/subagent.go`）＋ `WithSubagentModelOverride(ctx, override)`（`valid()` 只要求 `Model` 非空）。
- `appcfg.ResolveModelRef(root *Root, agentName, ref string) (AgentLLMProviderConfig, bool)`（`pkg/config/llm_models.go`）：先按行 id，再按 legacy `provider/model`；都找不到返回 `false`。**`agentName` 不再收窄搜索**——注释原文「agentName no longer narrows the search — one install-wide table serves every agent (plan 315)」，`resolvedAgentProviders`（`pkg/run/config.go`）就是 `appcfg.ConfiguredLLMs(cfg)`。所以加载期用 `"main"`、运行期用 `r.activeAgentNameForModel()` 是**等价**的。
- `validateSubagentModel(where, levelNeedsModel string, entry SubagentConfig, refResolves func(string) bool) error`（`pkg/config/agents.go`）＋ `ValidatePlanReviewerModel` 的包装；加载期挂钩在 `pkg/config/load.go`（用 `ResolveModelRef(r, "main", ref)` 判悬空）。**它的真实判定顺序**：`model` 为空且有档位 → 报错；`subagentModelShape(model)`（任何两半非空的 `a/b`）→ **直接放行，根本不查 `refResolves`**；其余（行 id 形状）才查 `refResolves`，查不到报 `must be provider/model`。所以加载期只拒**悬空的行 id**；悬空的 legacy 标签要靠运行时兜（§4.2）。加载期**不校验档位发不发得出**（只查「有档位必有模型」）。
- **删模型行的守卫 `ModelPins`**（`pkg/config/llm_models.go`）：注释明说它收录「加载器要求引用必须能解析的设置」，逐条 add `root.Agents.SubagentModels[*]`、`PlanReviewer.Model`、`GoalEvaluator.Model`、非 primary 定义的 `Model`/`Subagents[*].Model`，按 `English()` 排序。`pkg/process/llm_models.go` `DeleteLLMModel` 靠它拒绝删除（注释：「deleting the row would leave the composed configuration invalid and fail every later turn」）。标签有三处映射：`ModelPin.English()`（终端与 API 英文句）、`pkg/gateway/models_api.go` `modelPinLabelZH`（API 中文句）、`frontend/src/lib/modelPins.ts` `modelPinLabel`（页面，键 `models.pinPlanReview` / `models.pinGoalEvaluator` / `models.pinSubagent`）。**英文标签是用户可见文案**：它会出现在终端与 API 英文分支的删除拒绝句子里（`pkg/process/llm_models.go` 用 `pin.English()` 拼句，`pkg/gateway/models_api_test.go` 的 `TestLLMModelsAPIDeleteRefusesARowThatIsBoth` 断言整句）。`ModelPins()` 的结果按 `English()` 升序排。既有守卫测试：`pkg/config/llm_models_test.go` 的 `TestModelPinsNamesTheSettingsThatMustResolve`、`TestModelPinEnglish`、`TestDanglingReferencesTheLoaderRefusesAreExactlyThePinnedOnes`（钉「加载器会拒的悬空引用集合 == ModelPins 集合」）、`pkg/gateway/models_api_test.go` 的 `TestLLMModelsAPIDeleteRefusesAPinnedRow` / `TestLLMModelsAPIListNamesTheSettingsThatPinARow`、`pkg/process/llm_models_test.go` 的 `TestDeleteLLMModelRefusesAPinnedRow`、`frontend/src/lib/modelPins.test.ts`。
- 网关写入期归一化 `normalizeSystemModelPath(cfg, path)`（`pkg/gateway/api_extra.go`，按 path 分派到 `cfg.Agents.GoalEvaluator` / `cfg.Agents.PlanReviewer`，把 legacy 标签解析成行 id、悬空引用直接拒）；settings 白名单 `settingsFieldList` 里 plan_reviewer / goal_evaluator 各两条 `settingsText`。完整写入用例范本：`TestSettingsPatchNormalizesPlanReviewerModelToRowID`（`pkg/gateway/api_extra_test.go`）。
- 默认值登记：`pkg/process/config_defaults_test.go` 的 `zeroIsTheDefault`（`agents.plan_reviewer.*` 恰 7 条，理由写在值里）；`defaultStoredRoot()` 里没有它们的条目。
- TUI：`configFieldModel`（`configModelFlavorGlobal`，`ModelEmpty`/`ModelEmptyDesc`/`ModelEmptyValue`）＋ `configFieldEffort`（`Requires: "model"`）；兄弟推导 `configSiblingModelRef` / `configDropSiblingEffort` 用「父路径 + `model` / `reasoning_effort`」，对 `prompt_suggestion.model` / `prompt_suggestion.reasoning_effort` 这种点路径天然成立。
- Web：`frontend/src/components/settings/PlanReviewerModelGroup.vue`（手写组，`useModelChoices` + `useSettingsForm` 的 `groupDirty`/`setValue`/`saveGroup`/`cancelGroup`，换模型即清档位，无模型时用**共享** locale 键 `subagents.effortNeedsModel`）。它**不在** `SettingsSubagentsTab.vue` 里，而是以 `bare` 方式挂在 `frontend/src/components/settings/GlobalSubagentsGroup.vue`（`<section data-group="builtin-subagents">` 内，紧挨 `GoalEvaluatorModelGroup`）；`SettingsSubagentsTab.vue` 只挂 `SettingsTabForm` 与 `GlobalSubagentsGroup`。**`bare` 不画 `<h3>` 标题**（`PlanReviewerModelGroup.vue` 的 `<h3>` 只在非 bare 时渲染），所以这一行只能靠行标签区分。`SETTINGS_FORMS` **刻意不收** model+effort 组，所以**不改** `settingsSchema.ts`、**不改**两份原型 HTML 夹具。
- VS Code：settings 页 webview `editors/vscode/webview/src/components/settings/SettingsWorkbench.vue`（rail 两项：模型管理 / 扩展设置）＋ `SettingsPages.vue`（`initialPage` / `page` / `show` / emit 的 `page` 都是 `'models' | 'accounts'`）。webview 通过 `transport.ts` 的 `setForebrainHttpAdapter` / `setForebrainFetchTransport` 复用 web 的 `@/lib/api`，宿主 `editors/vscode/src/webviewRpc.ts` 的 `http` RPC 只校验动词与 `/api/` 前缀（评审方已验到底：`GET/PATCH /api/settings`、`GET /api/llm-models/choices` 转发到 `pkg/appserver` → `pkg/gateway`）；别名 `@ → frontend/src`（`webview/vite.config.ts`、`tsconfig.json`）。**宿主只会在打开 tab 时 post `'models' | 'accounts'`**（`settingsSurface.ts` `settingsPageOf` 未知 path 回落 `models`；`transport.openSettingsTab` 只有 `App.vue` 一个调用点且只传 `'models'`），页与页之间的切换发生在 webview 内部 —— 所以本计划**不需要改宿主**（§4.3）。

**两条必须写进计划的代价/语义**：

- **缓存前缀**：`pkg/assembly/suggestion.go` 的注释说推荐是「the conversation's next request — the same cached prefix its own turns carry」。钉到**另一行模型**后，那个 provider 没有这段前缀缓存，每轮推荐都要按它重计整段历史（评审方实跑确认机制本身成立）。owner 裁决：接受，不做 UI 提示。
- **日志属性惯例**：新增的这一行跟 `pkg/turn/submit.go` 的 `slog.String("session", …)` / `slog.String("run", …)`。包内两种键并存（`batch.go` / `deliverables.go` 里有 `"run_id"`），**只管新增的这一行，不要去「修正」别的文件**。

## 4. 设计

### 4.1 配置（`pkg/config`）＋ 删行守卫

`AgentsSection` 新增一个与 plan_reviewer / goal_evaluator 同形状的全局行：

```go
// PromptSuggestion is the model and thinking level the idle composer's
// next-step suggestion runs on (plan 453): one global row, system-dispatched,
// configured like the two rows above. Empty follows the conversation's own
// model and its own level.
PromptSuggestion SubagentConfig `yaml:"prompt_suggestion,omitempty" json:"prompt_suggestion,omitempty"`
```

校验：`ValidatePromptSuggestionModel(entry SubagentConfig, refResolves func(string) bool) error`（`validateSubagentModel("agents.prompt_suggestion", "agents.prompt_suggestion: thinking level requires a model.", entry, refResolves)`），在 `pkg/config/load.go` 紧跟 `ValidatePlanReviewerModel` 之后挂钩（同样用 `ResolveModelRef(r, "main", ref)`）。**加载期只拒悬空的行 id**；legacy `provider/model` 形状一律放行，由 §4.2 的运行时解析兜住 —— 与两个兄弟设置今天完全一致，不改这个规则。

**删行守卫（owner 裁决）**：`pkg/config/llm_models.go` 加常量 `ModelPinPromptSuggestion = "prompt_suggestion"`、`ModelPin.English()` 一个 case返回 `"next-step suggestion"`、`ModelPins()` 里一条 `if strings.TrimSpace(root.Agents.PromptSuggestion.Model) == id { add(ModelPinPromptSuggestion, "") }`；`pkg/gateway/models_api.go` `modelPinLabelZH` 加 `case config.ModelPinPromptSuggestion: return "下一步推荐"`；`frontend/src/lib/modelPins.ts` `modelPinLabel` 加 `case 'prompt_suggestion': return t('models.pinPromptSuggestion')`，locale 加 `models.pinPromptSuggestion`（zh「下一步推荐」/ en「next-step suggestion」）。**没有这一条，用户删掉被钉住的行会让整份配置下次启动拒绝加载。**

默认值：`pkg/process/config_defaults_test.go` 的 `zeroIsTheDefault` 加 7 条 `agents.prompt_suggestion.{model, reasoning_effort, description, system_prompt, tools, continuable, enabled}`，理由照抄 plan_reviewer 那组的写法。`pkg/process/config_db.go` **不用改**（反射按 Root 的 yaml tag 解析段内字段）。

### 4.2 引擎接线（`pkg/run`，新文件）

新文件 `pkg/run/suggestion.go`（**不碰 `compaction.go`**），ctx 放第一位：

```go
// SuggestNextStep predicts one session's next user message on the model and
// thinking level agents.prompt_suggestion names. An empty row follows the
// conversation's own model. A row the install no longer carries is an error
// (the suggestion is simply absent, and turnEnded logs it) — never a silent
// swap to another model, the way a plan reviewer's pin is honoured.
//
// A pinned row cannot reuse the conversation's cached prefix: every suggestion
// re-bills the whole history on that model. Following the conversation keeps
// the prefix. (Owner 2026-12-06: accepted, and deliberately not surfaced in any UI.)
func SuggestNextStep(ctx context.Context, r *Runner, sessions *state.SessionStore, sessionID string) (string, error) {
	if r == nil {
		return "", nil
	}
	ctx, err := withPromptSuggestionModel(r, ctx)
	if err != nil {
		return "", err
	}
	return CompactionService(r, sessions).SuggestNextStep(ctx, sessionID)
}

func withPromptSuggestionModel(r *Runner, ctx context.Context) (context.Context, error) {
	cfg := r.Config()
	if cfg == nil {
		return ctx, nil
	}
	row := cfg.Agents.PromptSuggestion
	ref := strings.TrimSpace(row.Model)
	if ref == "" {
		return ctx, nil
	}
	// The model table is install-wide (plan 315): the agent name narrows
	// nothing, so this is the same view the loader's "main" check and the
	// client builder (ConfiguredModelClientWithEffort) read.
	entry, ok := appcfg.ResolveModelRef(cfg, r.activeAgentNameForModel(), ref)
	if !ok {
		return ctx, fmt.Errorf("next-step suggestion model %q is not configured", ref)
	}
	return WithSubagentModelOverride(ctx, SubagentModelOverride{
		ModelID:  strings.TrimSpace(entry.ID),
		Provider: strings.TrimSpace(entry.Provider),
		Model:    strings.TrimSpace(entry.Model),
		Effort:   strings.TrimSpace(row.ReasoningEffort),
	}), nil
}
```

- **`Entry` / `Version` / `Caps` 故意留 nil**：按行 id 从 runner 当前的配置快照解析，与任何读 `r.Config()` 的路径一致。代价：本次配置采纳之后才新增的模型行，要到下一次采纳才可用；client 缓存 key 含 effort（换档位会换 client）。
- **档位按该行协议的方式发**（Anthropic 线只发 `output_config.effort`、generateContent 线不发；`pkg/turn/models.go` `filterSendableEfforts` 是「发得出哪些档位」的唯一出处），加载期不校验发不发得出；发不出的档位由协议层丢弃或报错，落到 §4.4 第一条。

两个 surface 的 `Generate` 改成调 `run.SuggestNextStep(ctx, runner, sessions, sessionID)`（TUI：`s.conversationRunner(sessionID)` / `s.sessStore()`；gateway：`s.runnerFor(ctx, sessionID)` / `s.Sessions`）。

**为什么不选别的接法**：override 挂在 ctx 上、沿用 `r.summaryLLM` 链，是现成且唯一「同链换模型、失败不回落」的机制（plan_reviewer 走的就是它）；`conversationSummarizer` 是压缩与推荐共用的，不能把推荐专用覆盖塞进去；`pkg/turn` 不能 import `pkg/run`（层级）。

**档位怎么进请求体**：`WithReasoningEffort`（`pkg/config/agent_llm.go`）写嵌套 `reasoning.effort` → `subagentOverrideClient` → `ConfiguredModelClientWithEffort` 把它叠到解析出的行 `Params` → `modelClientFromEntry` 建 client → `openAIChatCompletionRequestMerged`（`pkg/llm/openai/compat_llm.go`）合并 paramsJSON 后**无条件**调 `hoistReasoningEffort`，把 `reasoning.effort` 提升成**扁平** `reasoning_effort` 并删掉嵌套键（与模型名无关）。所以 OpenAI-compat 线路的 body 里是扁平 `reasoning_effort`（评审方实跑确认）。

### 4.3 三端呈现

- **TUI**（`pkg/tui/config_panel_schema.go`，`agents` 段新增一组 `Group: "Next-step suggestion"`，放在 `Built-in subagents` 之后）：

```go
{
    Path: "prompt_suggestion.model", Label: "Suggestion model", Kind: configFieldModel, Group: "Next-step suggestion",
    ModelFlavor: configModelFlavorGlobal, ModelEmpty: "Follow conversation",
    ModelEmptyDesc: "No pin; the suggestion runs on the conversation's own model.",
    Hint: "The model that predicts the next message shown as ghost text in the idle composer.",
},
{Path: "prompt_suggestion.reasoning_effort", Label: "Suggestion thinking level", Kind: configFieldEffort, Group: "Next-step suggestion", Requires: "model"},
```

  不改 `features` 段的开关与文案（`TestConfigPanelPrototypeCopy` 的表不列新字段）。**按 owner 裁决不写任何成本提示。**

- **Web**：新组件 `frontend/src/components/settings/PromptSuggestionModelGroup.vue`（照 `PlanReviewerModelGroup.vue` 复制），**以 `bare` 方式挂在 `GlobalSubagentsGroup.vue` 里、紧挨 `PlanReviewerModelGroup` 那一行**：`<PromptSuggestionModelGroup v-if="props.form" bare :form="props.form" />`（`SettingsSubagentsTab.vue` **不改**）。复制时必须把**全部 DOM 钩子与样式前缀换掉**，否则与真 plan-reviewer 组冲突：`data-group="plan-reviewer-model"` → `data-group="prompt-suggestion-model"`；`data-plan-reviewer-hint|reset|effort|saved|discard|save` → `data-prompt-suggestion-*`；CSS 前缀 `.pr` / `.pr__*` → `.ps` / `.ps__*`。**`bare` 不画标题，所以行标签必须自带主语**：`subagents.promptSuggestion.modelLabel` = 「下一步推荐 · 使用的模型」/ "Next-step suggestion · model"；`effortLabel` = 「下一步推荐 · 思考强度」/ "Next-step suggestion · thinking level"（今天页面上已有两行同名「使用的模型」，不加主语分不清）。路径 `agents.prompt_suggestion.model` / `agents.prompt_suggestion.reasoning_effort`，group id `prompt-suggestion-model`，titleKey `subagents.promptSuggestion.title`（bare 下不渲染，只作 group 身份）；无模型时的提示复用**共享**键 `subagents.effortNeedsModel`。locale 键 `subagents.promptSuggestion.{title,modelLabel,effortLabel,effortReset,hintScope,discard,save,saved}` 加到 `frontend/src/locales/index.ts` 的 zh 与 en（**两边都必须加**，否则 `vue-tsc` 红）。**不改** `settingsSchema.ts`、两份原型 HTML、`settings-models.spec.ts`。

- **VS Code（只改 webview，宿主不动）**：settings 页新增第三个 rail 项「下一步推荐」＋一页 `SuggestionSettingsPage.vue`，页内 `const form = useSettingsForm()` 并 `onMounted(() => { void form.load() })`（webview 里没有 `SettingsView.vue` 替它 load），渲染 `<PromptSuggestionModelGroup :form="form" />`。放宽联合类型的地方只有两个 webview 组件：
  - `SettingsWorkbench.vue`：props.page 与 `current` 的类型加 `'suggestions'`；rail **末尾追加**第三个 button（`data-testid="settings-rail-suggestions"`，`:aria-current="current === 'suggestions' ? 'true' : undefined"`，`@click="openSuggestions"`；**必须追加在最后**，`SettingsWorkbench.test.ts` 断言 `items[0]` 是模型管理、`items[1]` 含扩展设置）；`openSuggestions()` 调 `pages.value?.openSuggestions(); current.value = 'suggestions'`；顶部「rail has exactly two entries」的注释要改成三项。
  - `SettingsPages.vue`：`initialPage`、emit 的 `page`、`const page = ref<…>`、`function show(next: …)` 四处类型加 `'suggestions'`；模板加 `<SuggestionSettingsPage v-else-if="page === 'suggestions'" />`，位置在 `AccountSettingsPage` 那条**之后**、`ModelsSettingsPage` 兜底**之前**（绝不能插到 `ProviderLoginPage` 之上）；`defineExpose({ openModels, openSuggestions })`，`openSuggestions()` 里 `loginFor.value = null; closeForm(); show('suggestions')`。
  - `App.vue`（`settingsTabPage`）、`transport.ts`（`openSettingsHandler` / `onOpenSettings` / `openSettings` 帧映射 / `openSettingsTab`）、宿主 `settingsSurface.ts` 与 `webviewRpc.ts` **一律不改**：宿主只会 post `'models' | 'accounts'`，rail 的页切换发生在 webview 内部；把 prop 放宽到比实参更宽是类型兼容的。rail 文案用新 locale 键 `models.promptSuggestionTitle`（zh「下一步推荐」/ en「Next-step suggestion」）。

### 4.4 失败语义与代价（写进代码注释与计划，不改行为）

- 配置行被删 / 建不出 client / 档位该行发不出去 → `Generate` 返回错误 → `turnEnded` 记一行 WARN（Step 1）→ 推荐缺席。**不回落会话模型**（与 plan_reviewer 的「用户特意选的模型，不静默替换」一致）。
- `Generate` 返回 `("", nil)`（模型主动沉默、过滤器拒收）→ 不记日志（正常沉默）。
- **WARN 不节流**：每次生成失败一行（owner 指令「必须加一行日志」）；配置坏了会每轮一行 —— 这是有意的，静默正是这次 bug 的根因。仓库里有「每进程只警一次」的先例（`pkg/config/llm_models.go` `warnDanglingModelRefOnce`），本计划**不采用**。
- **缓存前缀**（owner 裁决）：钉到不同模型后每轮按该模型重计整段历史；接受，**不做任何 UI 提示**，只在 §4.2 的函数注释与本节留档。空模型（默认）仍复用会话前缀。

## 5. 范围

**改**：`pkg/turn/suggestion.go`＋`pkg/turn/suggestion_test.go`；`pkg/config/agents.go`＋`pkg/config/agents_test.go`＋`pkg/config/load.go`；`pkg/config/llm_models.go`＋`pkg/config/llm_models_test.go`（**只** ModelPin 常量 / `English()` / `ModelPins()` 三处）；`pkg/process/config_defaults_test.go`；`pkg/process/llm_models_test.go`（pin 拒绝用例补一条）；**新** `pkg/run/suggestion.go`＋`pkg/run/suggestion_test.go`；`pkg/tui/notify.go`；`pkg/tui/config_panel_schema.go`（＋`pkg/tui/config_panel_test.go` 加一条）；`pkg/gateway/run_control.go`；`pkg/gateway/api_extra.go`＋`pkg/gateway/api_extra_test.go`；`pkg/gateway/models_api.go`＋`pkg/gateway/models_api_test.go`（**只** `modelPinLabelZH` 一个 case ＋ pin 用例）；**新** `frontend/src/components/settings/PromptSuggestionModelGroup.vue`＋`.test.ts`；`frontend/src/components/settings/GlobalSubagentsGroup.vue`；`frontend/src/lib/modelPins.ts`＋`frontend/src/lib/modelPins.test.ts`；`frontend/src/locales/index.ts`；**新** `editors/vscode/webview/src/components/settings/SuggestionSettingsPage.vue`（＋同目录 `.test.ts`）；`editors/vscode/webview/src/components/settings/{SettingsWorkbench,SettingsPages}.vue` 及其测试；`pkg/architecture/testdata/graph.json`（Step 8 用 `scripts/package-graph.sh` 重新生成，不手改）。

**不改**：`pkg/run/compaction.go` / `compaction_test.go`（保持前一轮 bugfix 原样）、`pkg/assembly/*`、`pkg/turn` 其余部分、`features.prompt_suggestions` 开关本身与其文案、`frontend/src/lib/settingsSchema.ts`、`frontend/src/components/settings/SettingsSubagentsTab.vue`、两份 `config-db-settings-preview.html`、`frontend/e2e/settings-models.spec.ts`、模型表单/档位语义（446/449 的范围）、VS Code 宿主（`editors/vscode/src/*`）与 webview 的 `App.vue` / `transport.ts`、任何提交或 push。

**必须仍绿的既有测试（不得删断言）**：`frontend/src/components/settings/SettingsSubagentsTab.test.ts`（`[data-group="goal-evaluator-model"] h3` 不存在、`[data-group="builtin-subagents"] h3` 文本）、`GlobalSubagentsGroup.test.ts`、`frontend/src/lib/settingsSchema.test.ts`、e2e `settings-goal-evaluator-model.spec.ts` / `settings-tabs.spec.ts` / `settings-prototype-parity.spec.ts`、`editors/vscode/src/settingsSurface.test.ts`（宿主往返仍只覆盖 `['models','accounts']`）、`pkg/tui` 的 4 条 config schema 守卫、`pkg/config/llm_models_test.go` 三条 pin 守卫、`pkg/process/llm_models_test.go` 与 `pkg/gateway/models_api_test.go` 的删行拒绝用例。

## 6. 步骤

每步结束跑该步的门禁；命令前缀统一：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
```

### Step 0 — 漂移检查与基线门禁

跑 §2 的 A1–A20；再跑基线（只为知道哪些红是既有的）：

```bash
gofmt -l cmd pkg third_party plugins        # 期望空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/turn ./pkg/config ./pkg/process ./pkg/run ./pkg/tui ./pkg/gateway
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/config ./pkg/process ./pkg/run -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1   # 447 已修掉 4 个既有红，期望全绿；但 pkg/gateway/dist 不存在时 TestWebBuildLoadsNoExternalAsset 会红——dist 缺失就记进基线红名单
```

记录基线红名单。任一锚点不符 → STOP。

**环境注记**：本机数据卷吃紧（ab 于 2026-12-06 清到可用约 15 GiB）。一轮 Go 七包测试会让 go-build 缓存再涨约 4 GiB，加 worktree 与 e2e 约 5–6 GiB，三个会话同时跑可能再写满 —— **Step 0 先 `df -h /System/Volumes/Data`，可用低于 10 GiB 先别开工**。链接测试二进制时报 `ld: write() failed, errno=28` 是磁盘满，先腾空间再重跑，不要当成代码失败。

### Step 1 — `turnEnded` 生成失败日志（owner 指令 2）

`pkg/turn/suggestion.go`：把 `if err != nil || sugg == "" { return }` 拆成

```go
		sugg, err := g.cfg.Generate(ctx, sid, runID)
		if err != nil {
			slog.WarnContext(ctx, "prompt suggestion failed", "session", sid, "run", runID, "err", err)
			return
		}
		if sugg == "" {
			return
		}
```

加 `log/slog` import。属性键用 `"session"` / `"run"`（`pkg/turn` 的惯例，见 §3）。**只加这一行日志**，不改其它任何分支。

`pkg/turn/suggestion_test.go` 新增 `TestSuggestionFailureIsLogged`，三个要点缺一不可：

1. `h := newSuggHarness(t, []Surface{SurfaceTUI}, true)`；替换 `h.generate` 时**必须先 `h.calls <- sid` 再返回错误**（`waitCall` 靠这个 channel 知道 goroutine 起跑了；只返回错误会让 `waitCall` 2 秒超时）：
   ```go
   h.generate = func(_ context.Context, sid, _ string) (string, error) {
       h.calls <- sid
       return "", errors.New("boom")
   }
   ```
2. 捕获日志用**带缓冲 channel 的 handler**（`slog.New(slog.HandlerFunc(...))` 或一个实现 `slog.Handler` 的小类型），`slog.SetDefault(...)` 并 `t.Cleanup` 还原；断言用有界等待 `select { case rec := <-ch: … case <-time.After(2*time.Second): t.Fatal("no warning logged") }` —— 不能立刻读 slice（`Generate` 与 `slog.WarnContext` 在同一 goroutine 里先后执行，`waitCall` 返回时 WARN 可能还没落）。
3. 断言恰好一条 WARN、消息 `prompt suggestion failed`、`err` 属性含 `boom`；并且 50ms 内 `h.events` 里没有 `prompt_suggested`。

门禁：`CGO_ENABLED=1 go test -tags fts5 ./pkg/turn -count=1`（期望 ok）。

### Step 2 — 配置字段、校验、默认登记、删行守卫、TUI 字段（一次到位，不留红窗口）

1. `pkg/config/agents.go`：`AgentsSection` 加 `PromptSuggestion SubagentConfig`（注释见 §4.1）；在 `ValidatePlanReviewerModel` 旁加 `ValidatePromptSuggestionModel`。
2. `pkg/config/load.go`：在 `ValidatePlanReviewerModel(r.Agents.PlanReviewer, …)` 之后加同样的挂钩（`ResolveModelRef(r, "main", ref)`）。
3. `pkg/config/llm_models.go`：ModelPin 常量、`English()` case（返回 `"next-step suggestion"`，全小写连字符，与 `"plan review"` / `"goal evaluator"` 同风格）、`ModelPins()` 里一条 add（§4.1）。**先看 A17/A18 的当前形状**，与 §3 不符先问 ab。
4. `pkg/process/config_defaults_test.go`：`zeroIsTheDefault` 加 7 条。
5. `pkg/tui/config_panel_schema.go`：§4.3 的两个字段（**必须与第 1 步同一个 commit/同一步落地**，否则 `TestConfigPanelSchemaFieldsMatchTheirSection` 会红着跨步）。
6. 测试：
   - `pkg/config/agents_test.go`：`TestValidatePromptSuggestionModel`（照 `TestValidatePlanReviewerModel` 的表：空行 ok、有模型可解析 ok、**悬空的行 id**（如 `"llm-gone"`）报错且消息含 `agents.prompt_suggestion`、只有档位没模型报错），并照 `FinishLoad` 那个 plan_reviewer 用例加一条「有档位无模型」→ 错误含 `agents.prompt_suggestion: thinking level requires a model`。**不要**用 legacy `provider/model` 形状的悬空引用做加载期拒绝用例（`subagentModelShape` 会直接放行）。
   - `pkg/config/llm_models_test.go`：三条 pin 守卫各补 `prompt_suggestion` 一条（`TestModelPinsNamesTheSettingsThatMustResolve`、`TestModelPinEnglish`、`TestDanglingReferencesTheLoaderRefusesAreExactlyThePinnedOnes` —— 最后这条钉「加载器会拒的集合 == pin 集合」，少了 pin 它会红，评审方实跑确认）。**排序位置**：`ModelPins()` 按 `English()` 升序排，所以 `"next-step suggestion"` 落在 **`"goal evaluator"` 与 `"plan review"` 之间**（goal evaluator < next-step suggestion < plan review）；断言里别把它写成紧挨 plan_review 的位置。
   - `pkg/tui/config_panel_test.go`：`TestConfigPanelPromptSuggestionPair`（`agents` 段里有 `prompt_suggestion.model`：`Kind == configFieldModel`、`ModelEmptyValue == ""`、`Group == "Next-step suggestion"`；`prompt_suggestion.reasoning_effort`：`Kind == configFieldEffort`、`Requires == "model"`）。

门禁：`CGO_ENABLED=1 go test -tags fts5 ./pkg/config ./pkg/process -count=1` 与 `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -run TestConfigPanel -count=1`（**两个都必须 ok**；`TestStoredConfigDefaultsCoverEveryField`、`TestRootConfigSectionsMatchRootFields`、4 条 config schema 守卫必须绿）。

### Step 3 — `pkg/run/suggestion.go` ＋ 测试

按 §4.2 写 `SuggestNextStep`（ctx 第一位）/ `withPromptSuggestionModel`（含缓存前缀那段函数注释）。

`pkg/run/suggestion_test.go`：夹具照 `pkg/run/compaction_test.go` 里 `TestConversationSummaryRunsOnTheSessionsOwnModel` 的写法（两个 `httptest` server 各答一份 chat-completion JSON、`modelRowsForTest` 造 `llm-1`/`llm-2`、`Runner{Deps: (&Deps{Home: home, AgentName: "main", SessionStore: sessions}).WithConfig(cfg), FileResolver: PathResolver{}}` + `r.Load()`、会话存一行 model selection），三个用例：

- `TestSuggestNextStepRunsOnTheConfiguredRow`：会话行＝`llm-1`、agent 默认＝`llm-1`、`cfg.Agents.PromptSuggestion = SubagentConfig{Model: "llm-2", ReasoningEffort: "low"}` → 断言请求**只**落到 `llm-2` 的 server（`llm-1` 计数为 0），且每个请求体反序列化成 map 后**扁平 `reasoning_effort` == "low"**（失败时把原始 body 一起打出来）。
- `TestSuggestNextStepFollowsTheConversationWhenUnset`：`PromptSuggestion` 全空、**会话行＝`llm-2`、agent 默认＝`llm-1`**（与 `TestConversationSummaryRunsOnTheSessionsOwnModel` 完全相同的夹具，这样它才真的依赖前一轮 bugfix：回滚 `conversationModelSelection` 后请求会落到 `llm-1` 而变红）→ 断言 `llm-2` 有请求、`llm-1` 为 0、无错误。
- `TestSuggestNextStepRefusesADanglingRow`：`PromptSuggestion.Model = "llm-gone"` → 返回错误、两个 server 零请求。

门禁：`CGO_ENABLED=1 go test -tags fts5 ./pkg/run -run 'TestSuggestNextStep|TestConversationSummary' -count=1`（期望 ok），再 `CGO_ENABLED=1 go vet -tags fts5 ./pkg/run`。

### Step 4 — 两个 surface 的 `Generate` 改接

`pkg/tui/notify.go` `promptSuggestionConfig`：`return run.SuggestNextStep(ctx, s.conversationRunner(sessionID), s.sessStore(), sessionID)`。
`pkg/gateway/run_control.go` `promptSuggestionConfig`：`return run.SuggestNextStep(ctx, s.runnerFor(ctx, sessionID), s.Sessions, sessionID)`。

门禁：`CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/gateway`；`CGO_ENABLED=1 go build -tags fts5 ./...`。

### Step 5 — 网关：settings 白名单、写入归一化、pin 中文标签

`pkg/gateway/api_extra.go`：

1. 常量 `promptSuggestionModelPath = "agents.prompt_suggestion.model"`；`normalizeSystemModelPath` 加 `case promptSuggestionModelPath: row = &cfg.Agents.PromptSuggestion`。
2. `settingsFieldList` 在 plan_reviewer 两条之后加：

```go
	// The idle composer's next-step suggestion runs on its own model and
	// thinking level (plan 453): one global row, system-dispatched, configured
	// beside the two rows above.
	{path: promptSuggestionModelPath, section: "agents", kind: settingsText},
	{path: "agents.prompt_suggestion.reasoning_effort", section: "agents", kind: settingsText},
```

3. `pkg/gateway/models_api.go` `modelPinLabelZH` 加 `case config.ModelPinPromptSuggestion: return "下一步推荐"`（**先看 A19 的当前形状**，与 §3 不符先问 ab）。
4. 测试：
   - `pkg/gateway/api_extra_test.go` 新增写入用例，**照 `TestSettingsPatchNormalizesPlanReviewerModelToRowID`** 覆盖四件事：写行 id 通过并落库；写 legacy `provider/model` 被归一化成行 id；写不存在的模型被拒并带「这个设置项要选一个已配置的模型」；写 `...tools` 这类未注册路径被拒并带「没有这个配置项」。`TestSettingsPathsCoverConfiguration` 必须绿。
   - `pkg/gateway/models_api_test.go` 的 `TestLLMModelsAPIDeleteRefusesAPinnedRow` / `TestLLMModelsAPIListNamesTheSettingsThatPinARow` 与 `pkg/process/llm_models_test.go` 的 `TestDeleteLLMModelRefusesAPinnedRow` 各补一条 `prompt_suggestion` 的 pin。**这三个用例不是表驱动**（各是「钉一行、断一次、断言一个形状」的直写用例）：照它们的形状另写一条平行用例，或自行改成表驱动再加一行；不要按「加一行」的字面去改一个不存在的表。

门禁：`CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway ./pkg/process -count=1`（期望 ok）。

### Step 6 — Web：组件、挂载、文案、pin 标签、测试

1. 新 `frontend/src/components/settings/PromptSuggestionModelGroup.vue`：照 `PlanReviewerModelGroup.vue` 复制后改 `MODEL_PATH`/`EFFORT_PATH`/`group.id`/`titleKey` 与标题文案，**并按 §4.3 换掉全部 `data-plan-reviewer-*` / `data-group` / `.pr` 钩子与样式前缀**；保留「换模型清档位」「只有模型行自己列出的档位才提供」「没模型时等待并说明（共享键 `subagents.effortNeedsModel`）」三条行为。
2. 新 `PromptSuggestionModelGroup.test.ts`：照 `PlanReviewerModelGroup.test.ts` 的 `Host` + `vi.mocked(forebrainApi.settings/saveSettings/llmModelChoices)` 写法，至少覆盖：画两行并预选档位写进 draft；选模型写行 id 并预选其档位；`saveSettings` 恰好带两条 `agents.prompt_suggestion.*`；失败保留 draft 并显示网关原话。
3. `frontend/src/components/settings/GlobalSubagentsGroup.vue`：在 `<PlanReviewerModelGroup v-if="props.form" bare :form="props.form" />` 那一行旁加 `<PromptSuggestionModelGroup v-if="props.form" bare :form="props.form" />` 并 import。`SettingsSubagentsTab.vue` 不动。
4. `frontend/src/lib/modelPins.ts`：`modelPinLabel` 加 `case 'prompt_suggestion': return t('models.pinPromptSuggestion')`；`frontend/src/lib/modelPins.test.ts` 补一条。
5. `frontend/src/locales/index.ts`：zh 与 en 各加 8 个 `subagents.promptSuggestion.*` 键（**行标签带主语**，见 §4.3）+ `models.promptSuggestionTitle` + `models.pinPromptSuggestion`。
6. 跑 §5「必须仍绿」里的既有 web 单测（`pnpm test` 覆盖组件、`settingsSchema.test.ts`、`modelPins.test.ts`；e2e 需 `FOREBRAIN_E2E_SPEC=… scripts/acceptance/web_e2e.sh`，本步只要求列出、不要求跑）。

门禁：`cd frontend && pnpm typecheck && pnpm test`（期望 0 错、全绿）。

### Step 7 — VS Code settings 页（只改 webview）

1. 新 `editors/vscode/webview/src/components/settings/SuggestionSettingsPage.vue`：`const form = useSettingsForm()`；`onMounted(() => { void form.load() })`；模板里 `<PromptSuggestionModelGroup :form="form" />`（`@/components/settings/PromptSuggestionModelGroup.vue`），带一个 `data-testid="suggestion-settings-page"` 根节点。
2. `SettingsPages.vue`：`initialPage`、emit 的 `page`、`const page = ref<…>`、`function show(next: …)` 四处类型加 `'suggestions'`；模板加 `<SuggestionSettingsPage v-else-if="page === 'suggestions'" />`，位置在 `AccountSettingsPage` 那条之后、`ModelsSettingsPage` 兜底之前；`defineExpose({ openModels, openSuggestions })`，`openSuggestions()` 里 `loginFor.value = null; closeForm(); show('suggestions')`。
3. `SettingsWorkbench.vue`：props.page 与 `current` 的类型加 `'suggestions'`；rail **末尾**追加第三个 button（见 §4.3）；`openSuggestions()`；把顶部「the rail has exactly two entries」的注释改成三项。
4. 测试：`SettingsWorkbench.test.ts` 的 rail 条数断言 2→3（`items[0]` 模型管理、`items[1]` 扩展设置保持不变，新项在 `items[2]`）；新 `SuggestionSettingsPage.test.ts`（mock `forebrainApi.settings` / `llmModelChoices`，断言页面 load 后画出模型行）；`App.test.ts` 期望不变（宿主仍只 post `'models' | 'accounts'`）。

门禁：

```bash
cd editors/vscode/webview && npm run typecheck && npm test && npm run build   # vue-tsc --noEmit；vitest run；vite build
cd editors/vscode && npm run typecheck && npm test                            # 宿主：tsc --noEmit；node --test dist-test（pretest 会先 build）
```

（宿主这一步只是证明没被改坏。）

### Step 8 — 全量门禁

```bash
gofmt -l cmd pkg third_party plugins                      # 空
CGO_ENABLED=1 go vet -tags fts5 ./...
FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/turn ./pkg/config ./pkg/process ./pkg/run ./pkg/tui ./pkg/gateway -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1   # 与 Step 0 的红名单比较：无新增失败名
cd frontend && pnpm typecheck && pnpm test
cd editors/vscode/webview && npm run typecheck && npm test && npm run build
cd editors/vscode && npm run typecheck && npm test
```

**无条件重新生成包图**（CI 有一步「Verify package graph」：`.github/workflows/ci.yml` 里 `scripts/package-graph.sh` 之后 `git diff --exit-code -- pkg/architecture/testdata/graph.json`；不自己重新生成，提交后 CI 会红。446/449 也是各自无条件重新生成）：

```bash
scripts/package-graph.sh && git status --porcelain -- pkg/architecture/testdata/graph.json   # 该文件出现在改动集合里是预期的
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1                                 # 仍无新增失败名
```

## 7. 测试计划（新增）

| 层 | 用例 | 钉住什么 |
|---|---|---|
| `pkg/turn` | `TestSuggestionFailureIsLogged` | 生成失败恰好一行 WARN（含 session/run/err），不发事件 |
| `pkg/config` | `TestValidatePromptSuggestionModel` ＋ `FinishLoad` 一条 | 档位必须有模型；悬空**行 id** 加载期即拒 |
| `pkg/config` | 三条 pin 守卫各补一条 | 新引用既是加载期会拒的，也是 pin 住的 |
| `pkg/process` / `pkg/gateway` | 删行拒绝 + 列表 `pinned_by` 各补一条 | 删掉被「下一步推荐」钉住的行被拒 |
| `pkg/process` | `TestStoredConfigDefaultsCoverEveryField`（既有） | 7 个新叶子都有登记理由 |
| `pkg/run` | `TestSuggestNextStepRunsOnTheConfiguredRow` / `…FollowsTheConversationWhenUnset` / `…RefusesADanglingRow` | 配置行优先于会话行；扁平 `reasoning_effort` 真的进了请求体；空配置不变（真依赖 bugfix）；悬空引用失败且零请求 |
| `pkg/tui` | `TestConfigPanelPromptSuggestionPair` ＋ 既有 4 条 schema 守卫 | 两个字段可达、成对、标签不重复 |
| `pkg/gateway` | 写入用例（照 plan_reviewer 那条）＋ `TestSettingsPathsCoverConfiguration` | 白名单可写、legacy 归一化、悬空被拒、未注册路径被拒 |
| frontend | `PromptSuggestionModelGroup.test.ts`（≥4 it）＋ `modelPins.test.ts` 一条 | 两行、预选、换模型清档位、保存只带两条路径、失败保留 draft；新 pin 有中文/英文标签 |
| webview | `SuggestionSettingsPage.test.ts` ＋ `SettingsWorkbench.test.ts` 更新 | 新页能 load 并画出模型行；rail 三项且前两项顺序不变 |

**回归面**：推荐状态机（`pkg/turn/suggestion_test.go` 全量）、`pkg/run` 全量（尤其 `TestConversationSummary*`）、`pkg/tui` 的 config panel 全量、§5「必须仍绿」清单。

## 8. Done 判据（机器可查）

1. `grep -c 'slog.WarnContext(ctx, "prompt suggestion failed"' pkg/turn/suggestion.go` == 1；`grep -c '"session", sid' pkg/turn/suggestion.go` == 1。
2. `grep -c 'PromptSuggestion SubagentConfig' pkg/config/agents.go` == 1；`grep -c 'ValidatePromptSuggestionModel' pkg/config/load.go` == 1；`grep -c '"agents.prompt_suggestion.reasoning_effort"' pkg/process/config_defaults_test.go` == 1。
3. `grep -c 'ModelPinPromptSuggestion' pkg/config/llm_models.go` ≥ 3（常量、`English()` case、`ModelPins()` 的 add）；`grep -c 'case config.ModelPinPromptSuggestion:' pkg/gateway/models_api.go` == 1；`grep -c "case 'prompt_suggestion':" frontend/src/lib/modelPins.ts` == 1；`grep -c "'models.pinPromptSuggestion'" frontend/src/locales/index.ts` == 2。
4. `test -f pkg/run/suggestion.go && test -f pkg/run/suggestion_test.go`；`grep -c 'func SuggestNextStep' pkg/run/suggestion.go` == 1；`grep -c 'func TestSuggestNextStep' pkg/run/suggestion_test.go` ≥ 3。
5. `grep -c 'run.SuggestNextStep(' pkg/tui/notify.go` == 1 且 `grep -c 'run.SuggestNextStep(' pkg/gateway/run_control.go` == 1；两处都不再出现 `CompactionService(...).SuggestNextStep`。
6. `grep -c 'Path: "prompt_suggestion.model"' pkg/tui/config_panel_schema.go` == 1；`grep -c 'Path: "prompt_suggestion.reasoning_effort"' pkg/tui/config_panel_schema.go` == 1。
7. `grep -c 'promptSuggestionModelPath' pkg/gateway/api_extra.go` ≥ 3（常量、normalize case、settingsFieldList）。
8. `test -f frontend/src/components/settings/PromptSuggestionModelGroup.vue`；`grep -c 'PromptSuggestionModelGroup' frontend/src/components/settings/GlobalSubagentsGroup.vue` ≥ 2；`grep -c 'PromptSuggestionModelGroup' frontend/src/components/settings/SettingsSubagentsTab.vue` == 0；`grep -c 'data-plan-reviewer' frontend/src/components/settings/PromptSuggestionModelGroup.vue` == 0；`grep -c "subagents.promptSuggestion.title" frontend/src/locales/index.ts` == 2；`grep -c "agents.prompt_suggestion" frontend/src/lib/settingsSchema.ts` == 0。
9. `test -f editors/vscode/webview/src/components/settings/SuggestionSettingsPage.vue`；`grep -c "'suggestions'" editors/vscode/webview/src/components/settings/SettingsPages.vue` ≥ 5；`grep -c "'suggestions'" editors/vscode/webview/src/components/settings/SettingsWorkbench.vue` ≥ 3；`grep -c "'suggestions'" editors/vscode/src/settingsSurface.ts editors/vscode/src/webviewRpc.ts editors/vscode/webview/src/transport.ts editors/vscode/webview/src/App.vue` 合计 == 0。
10. Step 8 全量门禁绿（`pkg/architecture` 无新增失败名）。
11. `git status --porcelain` 的改动集合 ⊆ §5「改」清单（含 `pkg/architecture/testdata/graph.json`）；`pkg/run/compaction.go`、`pkg/run/compaction_test.go` **不在**改动集合里（前一轮 bugfix 已在 HEAD，本计划不碰）；没有新 commit、没有 push。

## 9. STOP 条件

- §2 任一锚点计数不符，或 `pkg/run/compaction.go` 里的 `conversationModelSelection` 不在（有人回滚了前一轮 bugfix）。
- `pkg/run` 在执行期间因 5f 的并发改动而编译失败，或 `pkg/run/suggestion.go` 依赖的符号（`SubagentModelOverride` / `WithSubagentModelOverride` / `appcfg.ResolveModelRef` / `activeAgentNameForModel`）形状变了 → 停下来 `peer_send` 问 5f，不要自行改它的文件。
- A17–A19 的位点（ModelPin 常量组 / `English()` / `ModelPins()` 的 add 段 / `modelPinLabelZH` / `frontend/src/lib/modelPins.ts`）与 §3 摘录不一致 —— 多半是 ab 的 446/449 已经改了它们 → 先 `peer_send` 问 ab 并按新形状适配，不要回滚它的改动。
- `pkg/config` 的 `AgentsSection` / `validateSubagentModel` / `pkg/gateway` 的 `normalizeSystemModelPath` / `settingsFieldList` 与 §3 摘录不一致。
- `frontend/src/components/settings/GlobalSubagentsGroup.vue` 里已经没有 `PlanReviewerModelGroup` 那一行，或 `PlanReviewerModelGroup.vue` 的 `data-plan-reviewer-*` 钩子与 §4.3 描述不一致。
- Step 3 的档位断言取不到扁平 `reasoning_effort` → 报告实际 body，不要放宽成「只断言落到 llm-2」。
- 任何一步的门禁出现 Step 0 红名单之外的新失败。
- CI 的 Verify package graph 步骤（`scripts/package-graph.sh` + `git diff --exit-code -- pkg/architecture/testdata/graph.json`）与 §3 / Step 8 的描述不符（脚本改名或路径变了）→ 报告，不要跳过这一步。

## 10. 维护与协调

- **评审者必须盯**：①`withPromptSuggestionModel` 只在 `ref != ""` 时注入，且悬空引用返回错误而不是回落；②override 走 `r.summaryLLM`（不是另建 client），因此 prompt 前缀/工具/网络重试/图片 heal 都还在；③TUI 两字段的 `Group`/`Requires`/`ModelEmptyValue`；④Web 组件以 `bare` 挂在 `GlobalSubagentsGroup.vue`、DOM 钩子与 `.pr` 样式全部换名、行标签带「下一步推荐」主语、没有进 `SETTINGS_FORMS`、没动两份原型 HTML；⑤VS Code 只改 webview 两个组件，rail 新项追加在末尾，`SettingsPages` 的分支在 `AccountSettingsPage` 之后，宿主文件零改动；⑥`ModelPinPromptSuggestion` 三处（config / gateway / frontend）都在，否则删行会留下让配置拒绝加载的悬空引用。
- **owner 已裁决、本期不做**：换模型失去缓存前缀的 UI 提示（接受代价、只留档在代码注释与本计划）；删行守卫不做「允许删除 + 静默退化」。
- **后续可能的近邻需求（本期不做）**：`/compact` 的摘要模型单独配置（同一个 `conversationSummarizer`，现在跟随会话模型）；推荐请求的成本/耗时指标；生成失败日志的节流（`warnDanglingModelRefOnce` 那类）；档位只列「协议发得出的」（449 落地后若 `choices` 的字段形状变化，本计划的 Web/VS Code 组件按新形状对齐即可，Go 侧不受影响）。
- 本计划立计划时源码零改动；经四轮评审全部折入：零上下文冷读（2 BLOCKER + 7 MUST + 8 SHOULD）；owner 指定模型三轮实跑复现——首轮（4 MUST + 5 SHOULD，含 `ModelPins` 漏接线的自 enforcing 证明）、次轮（3 SHOULD + 1 MINOR）、第三轮（2 MUST：graph.json 必须无条件重新生成否则 CI 红；基线已前进到 `eb068bea` 且 bugfix 已入 HEAD）。

## 11. Implementation Status

（执行者填写：每步结果、门禁实跑输出、与计划的偏差、遗留项）

实际记录见文末 **Implementation Status**（评审方 2026-12-06 填写）。

## Implementation Status

**Verdict: APPROVE**（2026-12-06；tech lead 在 worktree 内亲跑全部判据与门禁，不采信执行者自报）。

- **执行者**：`custom/minimax-m3.1-flash`（thinking max），一个 executor subagent。
- **Worktree**：`/Users/doudou/workspace/unionj-cloud/forebrain-harness/.worktrees/exec-453-prompt-suggestion-model`，分支 `exec-453-prompt-suggestion-model`，基点 `272fb9fa`；执行阶段 0 个提交（按 §2 的 no-git-commits 工作流），owner 指令合并后：提交 `b49f8e45`（含 DCO sign-off）→ rebase 到 dev `685989a8` → `69bb1449` → 主树 `--ff-only` 落 dev。worktree 与分支保留未删。
- **改动集合**：31 个文件（25 改 ＋ 6 新），与 §5「改」清单逐一对应，无越界；`pkg/run/compaction.go`、`pkg/run/compaction_test.go` 不在其中。

### 步骤状态（Step 0–8 全部 done）

| Step | 状态 | 评审方亲跑的结果 |
|---|---|---|
| 0 漂移＋基线 | done | 派发前在主树亲跑 A1–A20 全部相符（各 1，A16=33）；基线全绿 |
| 1 `turnEnded` 失败日志 | done | `go test -tags fts5 ./pkg/turn` `ok 4.522s` |
| 2 配置字段／校验／默认登记／pin／TUI 字段 | done | `./pkg/config` `ok 1.529s`、`./pkg/process` `ok 232.430s`、`./pkg/tui` `ok 231.043s` |
| 3 `pkg/run/suggestion.go` | done | `./pkg/run` `ok 46.991s`（定点 5 用例全 PASS） |
| 4 两端 `Generate` 改接 | done | `go vet -tags fts5 ./...` clean |
| 5 网关白名单／归一化／pin 标签 | done | `./pkg/gateway` `ok 11.699s` |
| 6 Web 组件／挂载／文案／pin 标签 | done | `pnpm typecheck` 0 错；`pnpm test` 205 文件／1758 用例全绿 |
| 7 VS Code webview | done | webview `vue-tsc` 0 错、`vitest` 13 文件／173 用例、`vite build` 成功；宿主 `tsc` 0 错、174 用例（173 过／1 skip／0 失败） |
| 8 全量门禁＋包图 | done | `gofmt -l cmd pkg third_party plugins` 空；`go vet -tags fts5 ./...` clean；六包 ok；`./pkg/architecture` `ok 2.289s`；`scripts/package-graph.sh` 重跑前后 graph.json 的 diff 摘要一致（幂等） |

### §8 Done 判据（评审方亲跑）

1–9 逐条符合：①1／1；②1／1／1；③3／1／1／2；④文件在、1／3；⑤1／1，两处 `CompactionService(...).SuggestNextStep` 残留 0／0；⑥1／1；⑦3；⑧组件在、2／0／0／2／0；⑨页面在、6／4、宿主＋`App.vue`＋`transport.ts` 合计 0；⑩Step 8 全绿；⑪改动集合 ⊆ §5，`git log 272fb9fa..HEAD` = 0。

### 偏差与说明

1. 执行者报告写「32 files」，实际 31（25 改＋6 新）——计数口径差异，无越界。
2. `graph.json` 的无条件重新生成顺带吸收了 dev 基点 `272fb9fa` 上已有的 `pkg/state` LOC 漂移（24279→24292，与 453 无关）：CI 的 Verify package graph 在该基点本就会红，本计划把它一并修掉（其余为本计划自己的 config +27／gateway +13／run +100／tui +12／turn +8）。
3. e2e（`settings-goal-evaluator-model.spec.ts`／`settings-tabs.spec.ts`／`settings-prototype-parity.spec.ts`）按 Step 6 只列不跑；两份原型 HTML、`settingsSchema.ts`、`SettingsSubagentsTab.vue`、`settings-models.spec.ts` 均未改动。
4. worktree 缺 gitignored 依赖（`third_party/*`、`pkg/gateway/dist`、各 `node_modules` 含 `ai-elements-vue`），执行者从主检出复制；不在改动集合里。
5. 测试夹具里推荐请求会发两次 HTTP（`stream:true` 一次＋非流式重试一次，因为假 server 回非 SSE body）；用例对每个 body 都断言扁平 `reasoning_effort`。

### 已合并到 dev（2026-12-06，owner 指令「合并回主树dev分支」）

- 提交 `b49f8e45`（31 文件，+1521/−39，DCO sign-off）rebase 到 dev `685989a8`：唯一冲突是 `pkg/architecture/testdata/graph.json`（两边都重新生成过）——取 dev 版本后，在 rebase 后的树上重跑 `scripts/package-graph.sh` 重新生成并 amend；`pkg/config/llm_models.go`、`pkg/gateway/models_api.go`、两份 pin 测试与 `frontend/src/locales/index.ts` 自动合并（446 未碰本计划的三个位点）。rebase 后分支 = `69bb1449`，主树 `git merge --ff-only` 落 dev：**dev = `69bb1449`**（未 push）。
- 落 dev 后在主树亲跑门禁：`gofmt -l` 空；`go vet -tags fts5 ./...` clean；`pkg/architecture` `ok 2.217s`；`scripts/package-graph.sh` 重跑后 graph.json 零改动；六包 `ok`（turn 5.178s／config 2.967s／process 233.735s／run 49.421s／tui 230.516s／gateway 11.043s）；frontend typecheck 0 错＋205 文件／1760 用例；webview typecheck 0 错＋13 文件／174 用例＋build；宿主 typecheck 0 错＋173 过／1 skip／0 失败。
- worktree `.worktrees/exec-453-prompt-suggestion-model` 与分支 `exec-453-prompt-suggestion-model` 已按 owner 指令清理（删前核实分支 tip `69bb1449` 是 dev 的祖先、0 个未入 dev 的提交、worktree 干净；`git worktree remove` ＋ `git branch -d`，回收约 1.0 GB）。本计划与 `plans/README.md` 的改动仍留在主树未提交（与其它会话的 `plans/*.md` 一样）。

### 未做

- 真机验收（TUI `/config`、Web 设置页、VS Code settings 页各看一眼新控件）**未做**：计划未要求，评审以单测＋组件测试＋门禁为证。
- 未 push（owner 未要求）。
