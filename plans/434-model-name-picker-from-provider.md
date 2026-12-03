# Plan 434: 三面（VS Code 模型管理 / Web 模型管理 / TUI `/connect`）的「模型名称」可选可输，候选项实时来自所选服务商官方接口；注册表补齐已核实的国内按量与 Token/Coding Plan 线路

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git diff --stat 3b3e73ca -- <in-scope paths>`
> and `git status --porcelain -- <in-scope paths>`. 写作时工作树里有本功能的
> **半成品前置**（见「Current state › 工作树现状」）：它们属于本计划，不是漂移。
> 除此之外任一 in-scope 文件相对 `3b3e73ca` 另有改动，逐条对照「Current state」
> 的摘录；对不上即 STOP。

## Status

- **Priority**: P0
- **Effort**: L
- **Risk**: MED（新增一条带凭据对外请求的网关路由，沿用既有「测试连接」的信任边界；注册表新增多条 endpoint）
- **Depends on**: none（视觉契约＝原型 `plans/434-vscode-add-model-redesign-prototype.html`，owner 已确认）。
- **Surfaces**: VS Code 面板/页签的模型管理（复用 `ModelFormDrawer.vue`）、Web 设置 › 模型（同一个 `ModelFormDrawer.vue`）、TUI `/connect` 与 **首次运行的 onboarding/setup**（两者共用 `pkg/tui/setup.go` 的同一个 `llmSetup`）——**三面本期一并更新，缺一面即未完成**（owner 2026-12-02：「tui端的onboarding/setup也要纳入本期计划」）。
- **Category**: feature
- **Planned at**: commit `3b3e73ca`, 2026-12-02
- **Amended**: 2026-12-03 by the reviewer, after the first dispatch stopped in Step 1.
  What the stop proved: `platform.minimaxi.com/docs/api-reference/models/openai/list-models`
  now 302-redirects to `platform.minimax.cn/…`, which documents `GET https://api.minimax.cn/v1/models`
  only — no current official page states `https://api.minimaxi.com/v1` (that host still answers 401
  without a key, so it is alive but undocumented). Owner rulings at that point: ① MiniMax's domestic
  pay-as-you-go row becomes `api.minimax.cn`, merged with M Plan into **one** pair of domestic endpoints
  (OpenAI compatible + Anthropic compatible) so no `(BaseURL, APIPath)` repeats, and `api.minimaxi.com`
  gains no new row; ② the Qianfan provider id stays **`qianfan`** and `TestBuiltinProvidersAreUsableWithoutCatalogRows`
  is changed instead of the id (its `Models` table stays empty); ③ the existing assertions that pin an
  old endpoint/id set may be updated item by item (listed in Step 1).
- **Also amended 2026-12-03 while the plan ran**: (a) two corrections the executor's probes forced —
  volcengine already carried all five endpoints (`/api/coding`, `/api/plan`, `/api/coding/v3`,
  `/api/plan/v3`, `/api/v3`) at the baseline, so its two table rows needed no work; and the Done
  criterion's `/api/plan/v3` count of 0 was wrong (that row is pre-existing), so the grep now names
  only the two lines this plan must keep out; (b) owner wording ruling: every endpoint label that
  named the OpenAI protocol now says **「OpenAI Chat Completions」** in both languages
  (`OpenAI 兼容` / `OpenAI compatible` / `(OpenAI)` / `Coding Plan OpenAI 兼容`), on all three
  surfaces, because the labels come from one registry. `Anthropic 兼容` was not renamed.

## Implementation (2026-12-03)

- **Branch**: `exec-434-model-name-picker`, worktree `.worktrees/exec-434-model-name-picker`,
  started from `06fbc1db`. **Merged into `dev` as `2f1d8069`** (owner 2026-12-03); the worktree and
  the branch are deleted. The merge had to preserve another agent's uncommitted work in five files
  the branch also touches (`frontend/src/lib/api.ts`, `pkg/process/llm_models{,_test}.go`,
  `pkg/tui/setup{,_test}.go`): their diff was backed up, re-applied onto the merged content and
  proven identical (same added/removed line set), and the merged tree passes `go vet` on both Go
  packages plus `pnpm typecheck` and the 36 focused frontend tests.
- **Commits**: `254f0b9f` `feat(models): list a provider's own models from its own API for the name
  picker` (16 files, +1672/−21); `623dddd8` `refactor(models): name the OpenAI protocol in endpoint
  labels` (3 files, +9/−9).
- **Verdict**: APPROVE. Reviewer's own re-run in the worktree: `gofmt` clean; `go vet` (config,
  gateway, process) exit 0; `pkg/config` focused + full ok (`TestProviderRegistryTokenPlanEndpoints`
  passed, 9 assertions); `pkg/process -run TestListProviderModels` 7 PASS; `pkg/gateway -run
  TestLLMModelProviderModels` 3 PASS; `pkg/tui -run 'TestSetupPickModel|TestOnboardPickModel|TestOnboard|
  TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList|TestSupportedProvidersMatchMainstreamSet|
  TestSelectLLMProviderUsesSelectorLabels'` 12 PASS; `pnpm exec vitest run` 36 PASS; full frontend
  204 files / 1713 tests; webview 12 files / 140 tests + typecheck; `pkg/architecture` fails the same
  five as the baseline; every changed path in scope; `grep -rn 'OpenAI 兼容\|OpenAI兼容\|OpenAI
  compatible' pkg frontend editors` → 0. Prototype re-checked at 380×900 in a browser capture: the
  protocol control reads `OpenAI Chat Completions` with no clipping.
- **Accepted deviations**: (1) the two expectation lists use the registry order
  `[meituan, tencent, qianfan, stepfun, volcengine, byteplus]`, not the amendment's wording;
  (2) `useSetupTestCatalog` / `installEffortTestCatalog` now also install a `listProviderModels`
  stub answering the catalog's ids, which keeps ~19 pre-existing page tests on their scripted model
  names without a network — the live path is proved by the four `TestSetupPickModel*` cases and the
  onboarding case, which install their own answers; (3) all 22 registry rows are
  「未经真实 Key 验证」: no provider key exists in this environment, every address was re-read from
  its official page instead.
- **Left open for the owner**: volcengine's English halves stay `Coding Plan OpenAI` / `Agent Plan
  OpenAI` (they never spelled 兼容, so nothing was renamed there) while the Chinese halves now read
  `… OpenAI Chat Completions`; spelling the English halves out too is a one-line change.

## Why this matters

添加模型页的模型名称今天只能手输。owner 要求：选了真实服务商后，模型名称必须是
「可输入、也可选择」的组件，候选**必须实时来自该服务商的官方接口**，不能是任何内置或
第三方静态列表（owner 2026-12-02：「如果不能保证总是显示官方最新旗舰模型，就删掉这个功能」；
WorkBuddy 的 `static.workbuddy.cn/.../customModelSettings.json` 被 owner 明确否决：
「这个接口返回的模型列表也不是当前最新的」）。同时服务商清单必须**覆盖国内所有已知主流
大模型厂商与所有官方提供 Token Plan 的厂商**（owner 2026-12-02，并点名「还有千问AI平台」）。

## Owner 裁决（逐字，设计必须遵守）

1. **时机**（owner 2026-12-02 最终裁决，覆盖此前的「点开下拉才拉取」）：「不是点箭头才向该厂商的官方列表接口发请求，
   选了真实服务商且填了 Key 后，api key 输入时加 200ms debounce 和 api key 输入框失去焦点时即发起请求拉取模型列表」。
   未填 Key 时模型名称只是输入框；填了 Key 后变为可选可输（箭头只打开**已经拉到**的列表，从不触发请求）；
   不加任何说明和提示。
   **补充（同日）**：「先填了api key后选择服务商的情况也必须覆盖到，选择服务商下拉框的值改变后，也要判断api key是否有值，
   如果api key有值，也要发起请求拉取模型列表，同理，api key 防抖和失去焦点后，也要判断服务商是否有值，
   只有服务商和api key都有值才发起请求拉取模型列表」→ 触发点是**双向**的：Key 侧（防抖/失焦）看服务商，
   服务商侧（值改变）看 Key；**两者都有值**才发。表单里 Key 字段与服务商下拉**都始终可填**，顺序不限
   （owner 曾短暂要求「先选服务商再填 Key、顺序不能反」，随后撤销并恢复双向触发；**不要给 Key 字段加禁用**）。
2. **失败**：「静默改成手输，不要显示任何错误和说明，对用户透明和无感」。
3. **自定义服务商**：「仅手输，不拉取」。
4. **覆盖**：「服务商必须覆盖国内所有已知的主流的大模型厂商，所有官方提供token plan的大模型厂商」
   ＋「还有千问AI平台」＋「还有阶跃星辰」（并给出官方文档 `https://platform.stepfun.com/docs/zh/step-plan/overview`）
   ＋「按量付费的标准API和Coding plan/Token plan的都要纳入」
   ＋「厂商线路只覆盖已经根据官方文档核实过的，未核实或无法核实的厂商不纳入本期计划」。
   四条合起来的口径：**只登记有官方文档来源的线路**，每家的按量与 Coding/Token Plan 成对登记、两种协议都给；
   没有来源的整家或整条线路不进注册表（见 Step 1「本期不登记」）。
5. **三面一致**：「vscode插件端(模型管理)/web端(模型管理)/tui端(/connect)必须一并更新」——同一套拉取规则（时机、静默失败、仅内置服务商、实时官方列表）在三面同时生效；TUI 的时机按终端形态翻译（见 Step 7）。
6. **onboarding 同在**：「tui端的onboarding/setup也要纳入本期计划」——onboarding 与 `/connect` 是同一个 `llmSetup`，`Onboarding` 标志只改两处文案；但**必须有一条走 onboarding 入口的测试**证明它，且既有 onboarding 测试依赖本地目录模型名的地方要改（见 Step 7 第 5–6 点）。
5. **文案**：两端极简一致；不加任何说明句、提示句、占位说明。
7. **组件形态看结果，不看条件**（owner 2026-12-03）：「如果没有成功拉取到模型列表，模型名称的组件应该保持默认的输入框组件」——
   `selectable` 的判据是 **`providerModels.length > 0`**（本次真的拿到了非空列表），**不是**「服务商与 Key 都有值」；
   拉取失败、候选为空、自定义服务商、订阅行都保持纯输入框，箭头不出现。
8. **协议由线路决定**（owner 2026-12-03）：「选择 Anthropic 协议的接口后，接口协议应该默认选中 Anthropic 协议且置灰禁用，
   现在没有置灰禁用，还能选择」——选中 Anthropic 兼容 endpoint（`APIPathAnthropicMessages`）后，协议框写入 `anthropic`
   并 `disabled`（视觉置灰、无指针、Tab 跳过）；用户手改接口地址后解锁，恢复可选。

## Current state

### 注册表现状（`pkg/config/provider_registry.go`，节选，行号为写作时）

```go
// :125-133
ID: "alibaba", Label: "Qwen Cloud", LabelZH: "通义千问",
    Endpoints: []ProviderEndpoint{
        {Label: "Standard China", LabelZH: "标准版国内", BaseURL: "https://dashscope.aliyuncs.com/compatible-mode/v1", APIPath: APIPathChatCompletions},
        {Label: "Standard Global", LabelZH: "标准版国际", BaseURL: "https://dashscope-intl.aliyuncs.com/compatible-mode/v1", APIPath: APIPathChatCompletions},
        {Label: "Coding Plan China", LabelZH: "编程套餐国内", BaseURL: "https://coding.dashscope.aliyuncs.com/v1", APIPath: APIPathChatCompletions},
        {Label: "Coding Plan Global", LabelZH: "编程套餐国际", BaseURL: "https://coding-intl.dashscope.aliyuncs.com/v1", APIPath: APIPathChatCompletions},
    },
// :145-151 deepseek；:170-180 moonshotai（仅 https://api.moonshot.ai/v1）
// :188-197 zhipuai（6 端点，含 Coding Plan 国内/国际 OpenAI 兼容与 Anthropic）
// :199-205 minimax（仅 Anthropic 兼容 api.minimax.io/anthropic、api.minimaxi.com/anthropic）
// :208-213 meituan；:218-224 tencent（仅 tokenhub.tencentmaas.com/v1、-intl/v1）
// :229-250 volcengine（Coding Plan、Agent Plan，Anthropic）；:253-262 byteplus
```

`ProviderEndpoint` 结构：`Label, LabelZH, BaseURL, APIPath, ChoiceLabel, Hint`（`:35-47`）。
协议常量：`APIPathChatCompletions = "/chat/completions"`、`APIPathResponses = "/responses"`、
`APIPathAnthropicMessages = "/v1/messages"`（`:27-29`）。
`BuiltinProvider.Models []BuiltinModel` 是「目录没有的厂商」的能力数据（`:49-56`），本期**不填**。

### 官方「列出模型」接口的事实（联网核实，2026-12-02）

| 厂商 | 列表接口 | 鉴权 | 响应 |
|---|---|---|---|
| DeepSeek | `GET https://api.deepseek.com/models` | `Authorization: Bearer` | `{"object":"list","data":[{"id":…}]}` |
| 百度千帆 | `GET https://qianfan.baidubce.com/v2/models`（按量与 Token Plan 共用，靠 Key 区分） | `Authorization: Bearer` | `data[].id`（另含 `type`、`context_length`） |
| 阶跃星辰（按量） | `GET https://api.stepfun.com/v1/models` | `Authorization: Bearer` | `{"object":"list","data":[{"id":…,"owned_by":"stepai"}]}` |
| 阶跃星辰 Step Plan | `GET https://api.stepfun.com/step_plan/v1/models`；Anthropic 兼容 base `https://api.stepfun.com/step_plan` | Bearer / `x-api-key` | 同上 |
| MiniMax（按量，OpenAI 兼容） | `GET https://api.minimaxi.com/v1/models` | `Authorization: Bearer` | `data[].id` |
| MiniMax（按量，Anthropic 兼容） | `GET https://api.minimaxi.com/anthropic/v1/models` | `X-Api-Key` | `data[].id` |
| MiniMax M Plan | OpenAI 兼容 base `https://api.minimax.cn/v1`；Anthropic 兼容 base `https://api.minimax.cn/anthropic`（订阅 Key 前缀 `sk-cp-`，与按量不同域名） | Bearer / `x-api-key` | `data[].id` |
| 阿里百炼 按量 | OpenAI 兼容 base `https://dashscope.aliyuncs.com/compatible-mode/v1`；Anthropic 兼容 base `https://dashscope.aliyuncs.com/apps/anthropic` | Bearer / `x-api-key` | OpenAI 形 |
| 阿里百炼 Token Plan | OpenAI 兼容 base `https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1`；Anthropic 兼容 base `…/apps/anthropic`（Key 前缀 `sk-sp-`） | Bearer / `x-api-key` | OpenAI 形 |
| 阿里百炼 Coding Plan | OpenAI 兼容 base `https://coding.dashscope.aliyuncs.com/v1`；Anthropic 兼容 base `https://coding.dashscope.aliyuncs.com/apps/anthropic` | Bearer / `x-api-key` | OpenAI 形 |
| Kimi 开放平台（按量） | OpenAI 兼容 `https://api.moonshot.cn/v1` / `https://api.moonshot.ai/v1` | Bearer | OpenAI 形 |
| Kimi Code（会员） | OpenAI 兼容 `https://api.kimi.com/coding/v1` / `https://api.kimi.ai/coding/v1`；Anthropic 兼容 `https://api.kimi.com/coding` / `https://api.kimi.ai/coding` | Bearer / `x-api-key` | OpenAI 形 |
| 火山方舟 | 按量 `https://ark.cn-beijing.volces.com/api/v3`；Coding Plan `…/api/coding/v3`（Anthropic `…/api/coding`）；两种 Key 互不通用 | Bearer / `x-api-key` | OpenAI 形 |
| 腾讯 TokenHub | 按量 `https://tokenhub.tencentmaas.com/v1`；Token Plan `…/plan/v3`（Anthropic `…/plan/anthropic`，Key 前缀 `sk-tp-`） | Bearer / `x-api-key` | OpenAI 形 |

**规律**：国内厂商的列表接口都是 OpenAI 或 Anthropic 的兼容形态，差异只在 Base URL。
→ 后端只需**按 `apiPath` 分两支**；厂商与线路差异全部由注册表的 Base URL 表达。
Anthropic 兼容线路的列表路径是 `{base}/v1/models`（本仓 Anthropic 客户端自己追加 `/v1/messages`，
`ListProviderModels` 对 Anthropic 分支拼 `{base}/models?limit=1000` 之前**先去掉 base 末尾的 `/v1`**——见 Step 2）。

### 腾讯 Token Plan 地址（腾讯云官方文档，2026-12-02 核实）

- OpenAI 兼容：`https://tokenhub.tencentmaas.com/plan/v3`（完整 `…/plan/v3/chat/completions`）
- Anthropic 兼容：`https://tokenhub.tencentmaas.com/plan/anthropic`（完整 `…/plan/anthropic/v1/messages`）
- Key 形如 `sk-tp-…`；「通用 Token Plan」与「Hy Token Plan」共用同一个 Key，模型列表不同。
  **`GET /plan/v3/models` 是否按套餐过滤未核实**——见 STOP conditions。

### 阿里百炼 Token Plan 地址

- 个人版 Token Plan 使用**业务空间专属域名**（形如 `https://{WorkspaceId}.cn-beijing.maas.aliyuncs.com/compatible-mode/v1`），
  按控制台「业务空间详情页」下发；旧域名 `dashscope.aliyuncs.com/compatible-mode/v1` 仍可用（标准 Key）。
  → 注册表只能登记**标准版**与 **Coding Plan** 两条已知固定域名；Token Plan 专属域名走「自定义」。

### 工作树现状（写作时未提交，属于本计划的前置，执行者不要重做）

- `ModelFormDrawer.vue`：「常用」快捷按钮、各字段说明句、独立「接入点」chip 行已删；`suggestions` prop 已删；
  `pickEndpoint(endpoint: LlmProviderEndpoint)` 已改为按对象；接口地址已改用新组件 `EndpointInput.vue`。
- `frontend/src/components/models/EndpointInput.vue`（新建）：接口地址「可选可输」组件，**是本计划
  模型名称组件的结构范例**（普通 input + 右侧箭头 + `v-if="open"` 绝对定位列表 + `onDocPointerDown`）。
- `frontend/src/components/settings/ModelsTab.vue`：`:suggestions` 与 `getModels` 目录请求已删。
- VS Code `AccountSettingsPage.vue`、`ModelsSettingsPage.vue`：重复分组标题已删；`ProviderCombobox.vue`、
  `ModelCapsFields.vue`、`SubscriptionLoginFlow.vue`：说明句已删。
- `cd frontend && pnpm typecheck` 已绿；**其测试尚未同步**（`ProviderLoginPage.test.ts` 仍断言步骤标题等）。

### TUI `/connect` 现状（`pkg/tui/setup.go`）

- 页序列在 `run()`（`:500-535`）：`setupPageProvider → … → setupPageCredentials → setupPageModel → …`；
  **自定义模型**走 `setupPageCustomModel`，**内置服务商**走 `setupPageModel`。
- `credentials()`（`:1020-1031`）用 `s.cfg.Selector.Secret(label, s.apiKey)` 拿到 Key 并存进 `s.apiKey`——
  即到模型页时 Key 已在手，不需要再问。
- 内置服务商的模型页 `pickModel()`（`:2266-2277`）：

  ```go
  options := catalogModelOptions(s.choice.Provider)   // ← 读本地目录 turn.ListModelCatalog
  model, ok, err := promptModel(s.cfg.Selector, options, firstNonEmpty(s.model, strings.TrimSpace(s.cfg.Defaults.Model)))
  ```

  `catalogModelOptions`（`:2886-2893`）就是 owner 要替换的那条「静态目录」路径。
- `promptModel(selector, options, defaultValue)`（`:2897-2960`）：有选项时 `selector.Select("Model\n…", labels, defaultOption)`，
  labels 末尾追加 `manualModelInput = "Enter a model ID…"`；选它或无选项时走 `selector.Input("Model ID", …)`。
  **这个函数已经具备「可选可输」的形态**，只需把 options 换成实时列表。
- 自定义模型 `customModel()`（`:1111-1123`）纯 `Input`——owner 裁决 3「自定义仅手输」，**不动**。
- 既有测试替身：`probeLLMModel` 是包级 `var`（`:299` 附近 `var probeLLMModel = process.ProbeLLMModel`），
  `setup_test.go:1720-1727` 与 `:4026-4030` 用 `probeLLMModel = func(...)...; t.Cleanup(restore)` 替身——
  **列表拉取照这个范式做替身**。选择器替身是 `fakeSelector{selects: []string{…}, inputs: []string{…}}`。
- `modelsDiscoveryTimeout = 10 * time.Second`（`:303`）已用于账号模型拉取；本期复用同一常量。
- 分层：`pkg/tui` 在 Layer 5，可直接 import `pkg/process`（已有）；拉取函数放 `pkg/process`（Step 2）即可被三面共用。
- **onboarding 与 `/connect` 是同一条流程**：`RunOnboarding`（`:42-73`）→ `Wizard.run`（`:84-113`）→ 在主模型未配置时
  `newLLMSetup(PromptConfig{…, Onboarding: true})` → `w.configureMainLLM(setup)`。`Onboarding` 标志在 `setup.go` 里只有两处分支：
  `pickProvider()` 的首页标题（`:971-973`，"Welcome to Forebrain Harness…"）和 `review()` 的保存按钮文案（`:2576-2578`，
  "Save and continue"）。**模型页 `pickModel()` 没有分支**，所以 Step 7 的改动对 onboarding 自动生效。
- **既有 onboarding 测试依赖本地目录的模型名**：`pkg/tui/chat_session_test.go:29986` `TestOnboardConfiguresLLMWhenMissing`
  用 `wizardSelector{selects: ["OpenAI", "gpt-5.5", "High", subagentsYes], inputs: ["sk-live-secret", …]}`——
  `"gpt-5.5"` 来自 `useSetupTestCatalog(t)` 装载的本地目录。Step 7 之后 `pickModel()` 不再读目录，替身未设时模型页
  变成 `Input`，这条测试的 `selects`/`inputs` 序列会错位而红。**这是本期必须处理的回归点**，见 Step 7 第 5–6 点。

### Web 模型管理现状

- `frontend/src/components/settings/ModelsTab.vue:61-74` 挂 `<ModelFormDrawer>`，与 VS Code 共用同一组件；
  `openAdd()`（`:189`）打开空表单。**没有第二套表单**，所以 Step 5/6 的改动对 Web 自动生效。
- 需要单独验收的只有：Web 抽屉里的 `blur` 行为（抽屉内焦点切换是否触发 `@blur`）、以及 Web 走的是
  `forebrainApi`（axios → gateway），与 VS Code 走 webview RPC 的传输不同但终点同一网关路由。

### 网关与进程层相关代码

- `pkg/gateway/api_extra.go:431-441` 模型路由块；`api.Post("/llm-models/test", s.handleLLMModelTest)` 在 `:436`。
- `pkg/gateway/models_api.go:883-935` `handleLLMModelTest`：解 body → `body.ID` 非空时读已存行并在
  body 未带 Key 时用行内 Key（**Key 不出进程**）→ `s.llmModelFromWrite` 规范化 → `process.ProbeLLMModel`。
  失败是 `{"ok":false,"error":…}` 的 200。
- `pkg/process/llm_models.go:857-904` `ProbeLLMModel(ctx, LLMModelInput)`：规范化身份、拒绝登录型服务商、
  `probeTimeout = 20s`；`probeFailure`（`:906-`）把失败压成**不含 Key、URL、响应体**的短句。
- `pkg/process/llm_models.go:486-` `LLMModelInput { Provider; Model; BaseURL; APIPath; APIKey *string; ParamsJSON *string; …; URLVerbatim bool }`。
- `pkg/llm/modelinfo/modelinfo.go:200-260`：现有唯一一处向服务商要模型列表的代码（火山编码套餐
  `GET <ArkCodingBaseURL>/v3/models`），只作请求形态参考。
- `pkg/config/provider_registry_test.go:116-127` 断言 `zhipuai` 的 Coding Plan 端点数 = 2——本期只给智谱补按量 Anthropic 端点（Label 不含 `Coding Plan`），不破坏该断言。

### 约定

- 表单下拉一律用本目录既有的「`v-if` 绝对定位列表 + `onDocPointerDown`」写法（`EndpointInput.vue`、
  `ProtocolPicker.vue`），不引入 Combobox。
- 网关处理函数放 `models_api.go`，业务逻辑放 `pkg/process/llm_models.go`，与 `ProbeLLMModel` 并列。
- 对外请求的错误必须脱敏（沿用 `probeFailure` 原则）。
- i18n 中英同改；本期**不新增文案**。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Go 格式 | `gofmt -l cmd pkg third_party plugins` | 无输出 |
| Go 编译+vet | `export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"; CGO_ENABLED=1 go vet -tags fts5 ./pkg/config/... ./pkg/gateway/... ./pkg/process/...` | exit 0 |
| 注册表测试 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/config/ -run 'TestProviderRegistry|TestBuiltinProvider|TestDefaultBaseURL' -count=1` | ok |
| 进程层聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/process/ -run 'TestListProviderModels' -count=1 -v` | ok，新用例全过 |
| TUI 聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui/ -run 'TestSetupPickModel' -count=1 -v` | ok，新用例全过 |
| TUI onboarding | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui/ -run 'TestOnboard' -count=1 -v` | ok（含 1 条新增） |
| 网关聚焦 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/gateway/ -run 'TestLLMModelProviderModels' -count=1 -v` | ok，新用例全过 |
| 分层门禁 | `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture/ -count=1` | 与 Step 0 基线失败集合一致 |
| 前端类型 | `cd frontend && pnpm typecheck` | exit 0 |
| 前端聚焦 | `cd frontend && pnpm exec vitest run src/components/models/ModelFormDrawer.test.ts src/components/models/ModelNameInput.test.ts` | 全过（`pnpm test -- <paths>` **不过滤**，2026-12-03 实测会跑全量 203 个文件） |
| 前端全量 | `cd frontend && pnpm test` | 相对基线无新增红项 |
| Webview | `cd editors/vscode/webview && npm run typecheck && npm run test` | 相对基线无新增红项 |
| 插件总门禁 | `./scripts/verify-vscode-ext.sh` | 绿 |

## Scope

**In scope**：

- `pkg/config/provider_registry.go`（补 endpoint；见 Step 1 表）
- `pkg/config/provider_registry_test.go`（新增断言）
- `pkg/gateway/api_extra.go`（加一行路由）
- `pkg/gateway/models_api.go`（新增 `handleLLMModelProviderModels`、`llmProviderModelsWrite`）
- `pkg/gateway/models_api_test.go`
- `pkg/process/llm_models.go`（新增 `ListProviderModels`）
- `pkg/process/llm_models_test.go`
- `frontend/src/lib/api.ts`（新增 `listLlmProviderModels`）
- `frontend/src/components/models/ModelNameInput.vue`（新建）
- `frontend/src/components/models/ModelNameInput.test.ts`（新建）
- `frontend/src/components/models/ModelFormDrawer.vue`
- `frontend/src/components/models/ModelFormDrawer.test.ts`
- `pkg/tui/setup.go`（`pickModel` 改读实时列表；新增 `listProviderModels` 包级 var 作测试替身；自定义页不动）
- `pkg/tui/setup_test.go`（新增用例）
- `pkg/tui/chat_session_test.go`（**只改** `TestOnboardConfiguresLLMWhenMissing` 及其同族 onboarding 用例里对模型页的驱动方式，
  外加 Step 1 第 4、5 点列出的 `TestSupportedProvidersMatchMainstreamSet` 与 `TestSelectLLMProviderUsesSelectorLabels`；其他不动）
- `plans/434-vscode-add-model-redesign-prototype.html`（模型名称改成同形态，候选项为演示数据）
- `plans/README.md`（本计划状态行）

**Out of scope**：

- `editors/vscode/webview/**` 页面组件（复用 `ModelFormDrawer.vue`，一处生效两端）。
- `pkg/tui/setup.go` 的 `customModel()`、`promptModel()` 的签名、页序列与文案（TUI 文案有 golden 测试，本期不改）；
  `pkg/tui/render.go`、`pkg/tui/commands.go`。
- `frontend/src/components/settings/ModelsTab.vue`、`pkg/llm/modelinfo/**`、`assets/models.json`、
  `scripts/update-models-asset.sh`（本期不把拉取结果写回任何目录）。
- `BuiltinProvider.Models` 能力表（新厂商的窗口/输出上限留给目录与运行时回答）。
- 工作树里其他 agent 的未提交改动（`App.vue`、`ComposerBar.vue`、`ModelChip.vue`、
  `editors/vscode/webview/src/App.test.ts` 等）。
- 任何文案新增；`docs/` 与文档站；TUI `/connect`。

## Git workflow

- worktree `.worktrees/exec-434-model-name-picker`，分支 `exec-434-model-name-picker`（由派发创建）。
- 不 push、不合并进 dev；完成后留提交在分支上，报告给出提交范围。
- Conventional Commits，例：`feat(models): list a provider's models from its own API for the name picker`。

## Steps

### Step 0: 记录基线

在 worktree 跑「Commands」表全部命令，把结果原样记进报告（哪条绿、哪条红、红项用例名）。
前端全量与 webview 预期有既有红项（工作树前置改动尚未更新测试）——2026-12-03 实测：前端全量**恰 1 条**红，
`ModelFormDrawer > subagent authorization > opens on the stored answer and saves the change`，
断言的是前置提交删掉的那句说明文案；webview 全绿；`./scripts/verify-vscode-ext.sh` 绿。
`pkg/architecture` 预期有既有红项（实测 5 条：包数 36>35、`pkg/appserver` 缺 doc.go、`pkg/gateway` 生产文件 36、
若干测试文件无对应生产文件、`TestWebBuildLoadsNoExternalAsset`——最后一条只因新 worktree 里还没有
`pkg/gateway/dist`，构建过 webview 后即转绿，属环境不属代码）。
后续只在**新增用例**上要求绿，且不得让基线绿项变红；那 1 条前端红必须在 Step 8 转绿（测试文件在 In scope）。

**Verify**: 报告列出每条命令的 exit code 与失败用例名。

### Step 1: 注册表补齐国内厂商与 Token Plan 线路

**登记规则（owner 2026-12-02 两条裁决：「按量付费的标准API和Coding plan/Token plan的都要纳入」＋
「厂商线路只覆盖已经根据官方文档核实过的，未核实或无法核实的厂商不纳入本期计划」）**：
每家厂商的**按量付费标准 API** 与 **Coding Plan / Token Plan 专属地址**成对登记；厂商对同一条线路
同时提供 OpenAI 兼容与 Anthropic 兼容时，**两种协议各登记一个 endpoint**。只加 endpoint，不删不改
现有条目（现有 id、顺序、Label 都被 TUI `/connect` 与测试依赖）。`APIPath` 决定列表接口走哪一支。
**表里每一行都必须有一个本会话读到的官方文档页面作来源**（「来源」列）；没有来源的线路不进表，
记在下面的「本期不登记」里。执行者按「来源」列逐条复核页面仍可达、地址未变；页面已改或地址不同 → STOP。

| Provider ID | Label / LabelZH | BaseURL | APIPath | 来源（2026-12-02 已读） |
|---|---|---|---|---|
| `alibaba`（现有，:125） | `Anthropic China` / `Anthropic 兼容国内` | `https://dashscope.aliyuncs.com/apps/anthropic` | `APIPathAnthropicMessages` | help.aliyun.com/zh/model-studio/base-url「按量付费 › Dashscope 域名 › 华北2（北京）」 |
| `alibaba` | `Anthropic Global` / `Anthropic 兼容国际` | `https://dashscope-intl.aliyuncs.com/apps/anthropic` | `APIPathAnthropicMessages` | 同页「新加坡」行 |
| `alibaba` | `Coding Plan (Anthropic)` / `编程套餐（Anthropic 兼容）` | `https://coding.dashscope.aliyuncs.com/apps/anthropic` | `APIPathAnthropicMessages` | 同页「Coding Plan › 华北2（北京）」 |
| `alibaba` | `Token Plan` / `Token Plan` | `https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1` | `APIPathChatCompletions` | 同页「Token Plan › 华北2（北京） › OpenAI 兼容」；Key 前缀 `sk-sp-`（token-plan-faq） |
| `alibaba` | `Token Plan (Anthropic)` / `Token Plan（Anthropic 兼容）` | `https://token-plan.cn-beijing.maas.aliyuncs.com/apps/anthropic` | `APIPathAnthropicMessages` | 同页「Token Plan › Anthropic 兼容」 |
| `moonshotai`（现有，:170） | `China` / `国内` | `https://api.moonshot.cn/v1` | `APIPathChatCompletions` | kimi.com/code/docs「Platform Comparison › Kimi Platform › China」 |
| `moonshotai` | `Kimi Code China` / `Kimi Code 国内` | `https://api.kimi.com/coding/v1` | `APIPathChatCompletions` | 同页「Service Endpoint › OpenAI Compatible › China」 |
| `moonshotai` | `Kimi Code China (Anthropic)` / `Kimi Code 国内（Anthropic 兼容）` | `https://api.kimi.com/coding` | `APIPathAnthropicMessages` | 同页「Anthropic Compatible › China」 |
| `moonshotai` | `Kimi Code Global` / `Kimi Code 国际` | `https://api.kimi.ai/coding/v1` | `APIPathChatCompletions` | 同页「Overseas」 |
| `moonshotai` | `Kimi Code Global (Anthropic)` / `Kimi Code 国际（Anthropic 兼容）` | `https://api.kimi.ai/coding` | `APIPathAnthropicMessages` | 同页「Overseas」 |
| `minimax`（现有，:199） | `CN (OpenAI)` / `国内（OpenAI 兼容）` | `https://api.minimax.cn/v1` | `APIPathChatCompletions` | `platform.minimax.cn/docs/api-reference/models/openai/list-models`（`platform.minimaxi.com/…` 302 到此页；2026-12-03 复核：该页只写 `api.minimax.cn`）；按量与 M Plan 同一地址，Key 分别以 `sk-` 与 `sk-cp-` 开头 |
| `minimax` | `CN (Anthropic)` / `国内（Anthropic 兼容）` | `https://api.minimax.cn/anthropic` | `APIPathAnthropicMessages` | `platform.minimax.cn/docs/m-plan/other-tools`「Anthropic 兼容协议」；同页 OpenAI 兼容为 `https://api.minimax.cn/v1` |
| `minimax` | `Global (OpenAI)` / `国际站（OpenAI 兼容）` | `https://api.minimax.io/v1` | `APIPathChatCompletions` | `platform.minimax.io/docs/api-reference/models/openai/list-models` |
| `tencent`（现有，:218） | `Token Plan` / `Token Plan` | `https://tokenhub.tencentmaas.com/plan/v3` | `APIPathChatCompletions` | cloud.tencent.com/document/product/1823/130119「获取 Base URL › OpenAI 兼容」；Key 前缀 `sk-tp-` |
| `tencent` | `Token Plan (Anthropic)` / `Token Plan（Anthropic 兼容）` | `https://tokenhub.tencentmaas.com/plan/anthropic` | `APIPathAnthropicMessages` | 同页「Anthropic 兼容」 |
| `volcengine`（现有，:229） | `Coding Plan (OpenAI)` / `Coding Plan（OpenAI 兼容）` | `https://ark.cn-beijing.volces.com/api/coding/v3` | `APIPathChatCompletions` | docs.volcengine.com/docs/ark/coding-plan-enterprise-ai-other-tools「专属 Base URL › OpenAI 接口协议」；个人版同值 |
| `volcengine` | `Pay-as-you-go` / `按量付费` | `https://ark.cn-beijing.volces.com/api/v3` | `APIPathChatCompletions` | 同页「请勿使用 …/api/v3，接入会产生额外费用」反面证实它是按量入口；本仓 `pkg/llm/modelinfo/modelinfo.go:200` `ArkCodingBaseURL` 注释同指 |
| `qianfan`（**新 provider**） | `Pay-as-you-go` / `按量付费` | `https://qianfan.baidubce.com/v2` | `APIPathChatCompletions` | cloud.baidu.com/doc/qianfan-api/s/Amwbl43sp「请求结构 Host: qianfan.baidubce.com」 |
| `stepfun`（**新 provider**） | `Pay-as-you-go` / `按量付费` | `https://api.stepfun.com/v1` | `APIPathChatCompletions` | platform.stepfun.com/docs/zh/api-reference/models/list「GET https://api.stepfun.com/v1/models」 |
| `stepfun` | `Step Plan` / `Step Plan` | `https://api.stepfun.com/step_plan/v1` | `APIPathChatCompletions` | platform.stepfun.com/docs/zh/step-plan/overview「接入与使用 › Chat Completions API」 |
| `stepfun` | `Step Plan (Anthropic)` / `Step Plan（Anthropic 兼容）` | `https://api.stepfun.com/step_plan` | `APIPathAnthropicMessages` | 同页「Messages API」；step-plan/integrations/reasoning-api 同值 |

**本期不登记（未核实或无法核实，owner 裁决排除）**：

- **智谱按量付费的 Anthropic 兼容**：读到的唯一来源（zcode.z.ai 配置页）把 `open.bigmodel.cn/api/anthropic` 标为 **Coding Plan**
  地址，且 ZCode 文档明说「Anthropic 接口不适用于资源包 / 余额场景」；官方未给出按量 Key 可用的 Anthropic 地址。
  现有注册表的 Coding Plan Anthropic 端点（国内/国际）保留不动。
- 火山方舟 **Agent Plan 的 OpenAI 兼容**地址（`/api/plan/v3`）：方舟文档目录有 Agent Plan「其他工具」页，但本会话未读到其正文地址；
  现有 Agent Plan Anthropic 端点保留不动。
- **BytePlus ModelArk 的 OpenAI 兼容**地址（`ark.ap-southeast.bytepluses.com/api/coding/v3`）：按国内 Coding Plan 类推，未核实；
  现有 BytePlus Anthropic 端点保留不动。
- **百度千帆的 Anthropic 兼容** base（`qianfan.baidubce.com/anthropic`）：千帆 `/v2/models` 返回的 `endpoints` 字段含
  `/anthropic/v1/messages`，说明模型支持该协议，但未读到官方页面给出 base 地址，属推断。
- 阿里百炼按量付费的**业务空间专属域名**（`{WorkspaceId}.cn-beijing.maas.aliyuncs.com`）：按账号下发，无固定值；
  Dashscope 共享域名（已登记）仍可用于标准 Key。
- 阶跃星辰历史 **Coding Plan**：官方页面明示「已停止新购」。
- 千帆 **Token Plan**：与按量共用 `qianfan.baidubce.com/v2`，靠 Key 区分，无需另登记（来源：qianfan-api 列表页只给这一个 Host）。
- 腾讯 TokenHub **按量** 的 Anthropic 兼容：官方页面只给 OpenAI 兼容 `/v1`；按量 OpenAI 兼容已在现有注册表。
- **MiniMax 的旧域名 `api.minimaxi.com`**：实测两个路径都活着（无 Key 回 401），但当前没有任何官方页面写它
  （`platform.minimaxi.com` 只 302 到 `platform.minimax.cn`）。本期不新增该域名的行；现有
  `api.minimaxi.com/anthropic` 端点保留不动（owner 2026-12-03）。
- 天翼云、京东云、七牛云、小米 MiMo、华为云、讯飞星火、商汤、联通云/移动云：本会话未核实到官方接入页，**整家不登记**；
  用户走「自定义」手输。

新 provider 行照 `deepseek` 的形状（`:145-151`）：
`ID: "qianfan", Label: "Qianfan", LabelZH: "百度千帆", APIKeyLabel: "Qianfan API key"`，放在 `tencent` 之后、
`volcengine` 之前；`ID: "stepfun", Label: "StepFun", LabelZH: "阶跃星辰", APIKeyLabel: "Step API key"`，放在
`qianfan` 之后。每个新 endpoint 的 `Hint` 留空（TUI 的 choice 行自己派生 host）。

**`qianfan` 这个 id 的两处连带（owner 2026-12-03 裁决：id 保留 `qianfan`，改测试）**：
目录里只有 `baidu/…` 与 `stepfun/…` 前缀，没有 `qianfan`，所以
`pkg/config/provider_registry_test.go` 的 `TestBuiltinProvidersAreUsableWithoutCatalogRows`
（`:136-159`，要求每个非登录型内置厂商「目录有前缀」或「`BuiltinProvider.Models` 非空」）
会因 `qianfan` 变红。改它：在循环里的豁免集合加 `"qianfan"`，注释写清日期与理由
（**千帆按量/Token Plan 的窗口与输出上限本期没有目录行，模型名由服务商的实时列表给出（plan 434）；
用户可在模型行的「Model provider」里指向 `baidu` 取到千帆的目录数据**）。不要改 id、不要填 `Models` 表。

** STOP 前置核实（必须先做，见 STOP conditions）**：用一把真实 Key 各打一次下列列表接口，确认 200 且
`data[].id` 形态。拿不到 Key 的行**照表登记**，但在报告里标「未经真实 Key 验证」；任何一条返回形态
与「官方列表接口的事实」不同 → STOP。

```
GET https://dashscope.aliyuncs.com/apps/anthropic/v1/models                          (x-api-key)
GET https://dashscope-intl.aliyuncs.com/apps/anthropic/v1/models                    (x-api-key)
GET https://coding.dashscope.aliyuncs.com/apps/anthropic/v1/models                  (x-api-key)
GET https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/models
GET https://token-plan.cn-beijing.maas.aliyuncs.com/apps/anthropic/v1/models        (x-api-key)
GET https://api.moonshot.cn/v1/models
GET https://api.kimi.com/coding/v1/models
GET https://api.kimi.com/coding/v1/models                                          (x-api-key)
GET https://api.kimi.ai/coding/v1/models
GET https://api.kimi.ai/coding/v1/models                                           (x-api-key)
GET https://api.minimax.io/v1/models
GET https://api.minimax.cn/v1/models
GET https://api.minimax.cn/anthropic/v1/models                                     (x-api-key)
GET https://tokenhub.tencentmaas.com/plan/v3/models
GET https://tokenhub.tencentmaas.com/plan/anthropic/v1/models                      (x-api-key)
GET https://ark.cn-beijing.volces.com/api/coding/v3/models
GET https://ark.cn-beijing.volces.com/api/v3/models
GET https://qianfan.baidubce.com/v2/models
GET https://api.stepfun.com/v1/models
GET https://api.stepfun.com/step_plan/v1/models
GET https://api.stepfun.com/step_plan/v1/models                                    (x-api-key)
```

`provider_registry_test.go` 新增 `TestProviderRegistryTokenPlanEndpoints`：断言
① `alibaba` 含 `apps/anthropic` 国内与 `token-plan.cn-beijing.maas.aliyuncs.com` 两种协议；
② `moonshotai` 含 `api.moonshot.cn/v1` 与 `api.kimi.com/coding/v1`；③ `minimax` 含 `api.minimax.cn/v1` 与
`api.minimax.cn/anthropic`；④ `tencent` 含 `/plan/v3` 与 `/plan/anthropic`；⑤ `volcengine` 含
`/api/coding/v3` 与 `/api/v3` 两条 OpenAI 兼容；⑥ `BuiltinProviderByID("qianfan")` 存在、
端点数 = 1、`DefaultBaseURL() == "https://qianfan.baidubce.com/v2"`；⑦ `BuiltinProviderByID("stepfun")` 存在、
端点数 = 3、`DefaultBaseURL() == "https://api.stepfun.com/v1"`；⑧ 现有 `zhipuai` Coding Plan 端点数仍 = 2
（既有断言不动）；⑨ 全表无重复 `(BaseURL, APIPath)`。

**既有断言随本期更新（owner 2026-12-03 授权：逐条按内容更新，只改集合不改语义）**——
它们都在 In scope 里，且都会因本期新增端点/厂商变红，逐条改法：

1. `pkg/config/provider_registry_test.go` `TestBuiltinProviderNewProviderEndpoints`（`:89-113`）
   把 `tencent` 的期望从 2 端点改成 4（原两条 `tokenhub…/v1`、`tokenhub-intl…/v1` 在前，
   新增 `Token Plan` 两条按 Step 1 表的顺序在后）。`meituan` 那格不动。
2. `pkg/config/provider_registry_test.go` `TestBuiltinProvidersAreUsableWithoutCatalogRows`：按上一节的
   `qianfan` 豁免改。
3. `pkg/tui/setup_test.go` `TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList`（`:2387-2432`）：
   「多出的端点只许是 `zhipuai`」这句扩成本期获得新端点的厂商集合
   （`zhipuai`、`alibaba`、`moonshotai`、`minimax`、`tencent`、`volcengine`），
   `wantNew` 从 `[meituan, tencent, volcengine, byteplus]` 扩成
   `[meituan, tencent, volcengine, byteplus, qianfan, stepfun]`（注册表顺序）。
4. `pkg/tui/chat_session_test.go` `TestSupportedProvidersMatchMainstreamSet`（`:14750`）：
   `want` 从 14 条扩到 16 条，在 `byteplus` 之后按注册表顺序加 `qianfan`、`stepfun`。
5. `pkg/tui/chat_session_test.go` `TestSelectLLMProviderUsesSelectorLabels`（`:30102`）与
   `TestOnboardEscGoesBackAPage` 都走到内置服务商的模型页并用目录名驱动选择：照 `probeLLMModel`
   的替身范式设 `listProviderModels` 返回它 `selects` 里那个模型名，**不改它们的 `selects` 序列**。

**Verify**: `gofmt -l pkg/config` 无输出；`go test ./pkg/config/ -run 'TestProviderRegistry|TestBuiltinProvider|TestDefaultBaseURL'` ok；
`go test ./pkg/tui/ -run 'TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList|TestSupportedProvidersMatchMainstreamSet|TestSelectLLMProviderUsesSelectorLabels' -count=1` ok；
`grep -cE 'qianfan|stepfun' pkg/config/provider_registry.go` ≥ 6。

### Step 2: 进程层 — 列出服务商模型

`pkg/process/llm_models.go`，在 `ProbeLLMModel` 之后新增：

```go
// listProviderModelsTimeout bounds one call to a provider's model list.
const listProviderModelsTimeout = 10 * time.Second

// ListProviderModels asks the provider a configured row points at which
// models the key may use, live. It is what the models form's name picker
// offers: the provider's own list, in the provider's order, ids verbatim.
// Nothing here merges in a catalog or a built-in table, so a model the
// provider has retired is not offered and one it just shipped is.
//
// The list is never paged: every domestic provider answers one page of
// text models (tens of ids), and a 4 MiB body cap bounds a runaway answer.
func ListProviderModels(ctx context.Context, in LLMModelInput) ([]string, error)
```

实现要点：
- `provider, _, baseURL, apiPath := appcfg.NormalizeLLMModelIdentity(in.Provider, in.Model, in.BaseURL, in.APIPath)`；
  `baseURL == ""` → `errors.New("base URL is required")`；Key 去空白后为空 → `errors.New("an API key is required")`；
  `appcfg.CredentialsBackedProvider(provider)` → `errors.New("sign-in models are listed by signing in")`。
- `base := strings.TrimRight(baseURL, "/")`，按 `apiPath` 二选一：
  - `config.APIPathAnthropicMessages`：**Anthropic 的列表路径是 `/v1/models`**（官方与各兼容厂商一致；
    MiniMax 文档写 `GET /anthropic/v1/models`），而本仓注册表里 Anthropic 兼容 base 多数**不带** `/v1`
    （`https://api.minimax.cn/anthropic`、`https://api.stepfun.com/step_plan`、`…/apps/anthropic`），少数**带**
    （无）。统一规则：`listURL := strings.TrimSuffix(base, "/v1") + "/v1/models?limit=1000"`，
    头 `x-api-key: <key>`、`anthropic-version: 2023-06-01`。
  - 其他（`/chat/completions`、`/responses`）：`GET base+"/models"`，头 `Authorization: Bearer <key>`。
- `&http.Client{Timeout: listProviderModelsTimeout}`；响应体 `io.LimitReader(resp.Body, 4<<20)`；
  解到 `struct { Data []struct{ ID string `json:"id"` } `json:"data"` }`。
- 非 2xx → 脱敏句（401/403 `"the API key was refused"`；404 `"the endpoint was not found"`；
  其他 `fmt.Errorf("the request failed: HTTP %d", status)`）。网络/超时错误走与 `probeFailure`
  同形的 `listFailure`（可把 `probeFailure` 的 switch 抽成共用小函数，但**不改 `probeFailure` 的输出**）。
- 返回按响应顺序的 id，跳过空串，**去重保序**；不排序、不过滤。

`pkg/process/llm_models_test.go` 新增（`httptest.NewServer`）：
`TestListProviderModelsOpenAICompat`（三项含空 id 与重复 → 恰两项、顺序正确、收到 Bearer、无 x-api-key）、
`TestListProviderModelsAnthropic`（base 不带 `/v1` → 请求 `/v1/models?limit=1000`、x-api-key、anthropic-version；
再以 base 带 `/v1` 跑一次，断言路径**不**变成 `/v1/v1/models`）、
`TestListProviderModelsRefusesWithoutKeyOrURL`、`TestListProviderModelsRefusesSignInProvider`、
`TestListProviderModelsSanitizesFailures`（401/404/500 与响应体含 `secret` → 错误串不含 secret、服务器地址、Key）、
`TestListProviderModelsTimeout`（handler 阻塞至 ctx.Done，100ms 超时 → 错误且不含 URL）、
`TestListProviderModelsCapsBody`（handler 写 5 MiB → 返回错误而非 panic）。

**Verify**: `gofmt -l pkg/process` 无输出；`go test ./pkg/process/ -run 'TestListProviderModels' -count=1 -v` → 7 PASS。

### Step 3: 网关路由

`pkg/gateway/models_api.go`，紧挨 `handleLLMModelTest` 新增 `handleLLMModelProviderModels`：
- `POST`；`decodeLLMModelBody` 到新的 `llmProviderModelsWrite`（`provider`、`base_url`、`api_path`、`api_key`、`url_verbatim`，json tag 与 `llmModelWrite` 一致）。
- **不接受 `id`**：只服务未保存的表单。
- 组 `process.LLMModelInput{Provider, BaseURL, APIPath, APIKey: &key, URLVerbatim}`，**`Model` 留空**。
- 调 `process.ListProviderModels`；出错 → `writeJSON(w, {"models": []})`（**不把错误串返回前端**，owner 裁决失败静默；
  `slog.Debug` 一行，不含 Key）；成功 → `{"models": ids}`。

`api_extra.go:436` 后加：`api.Post("/llm-models/provider-models", s.handleLLMModelProviderModels)`。

`models_api_test.go` 新增：`TestLLMModelProviderModelsForwardsAndReturnsList`、
`TestLLMModelProviderModelsAnswersEmptyOnFailure`（401 → 200 且 `models: []`，响应体不含 `refused`、服务地址）、
`TestLLMModelProviderModelsRefusesGet`。

**Verify**: `gofmt -l pkg/gateway` 无输出；`go test ./pkg/gateway/ -run 'TestLLMModelProviderModels' -count=1 -v` → 3 PASS；
`go vet` exit 0。

### Step 4: 前端客户端方法

`frontend/src/lib/api.ts`，放在 `testLlmModel` 之后：

```ts
/** Which models the provider a not-yet-saved row points at lets the key use,
 *  asked live. An empty list is also what a refused key or an unreachable
 *  endpoint answers: the form then falls back to typing the name. */
listLlmProviderModels(body: { provider: string; baseUrl: string; apiPath: string; apiKey: string; urlVerbatim?: boolean }) {
  return sendJSON<{ models: string[] }>('POST', '/llm-models/provider-models', toSnakeCase(body))
},
```

**Verify**: `cd frontend && pnpm typecheck` exit 0。

### Step 5: `ModelNameInput.vue`

新建 `frontend/src/components/models/ModelNameInput.vue`，**结构照 `EndpointInput.vue`**：
- Props：`modelValue: string`、`options: string[]`、`selectable: boolean`、`loading: boolean`、`placeholder: string`。
- Emits：只有 `update:modelValue`。**组件不发请求、不知道请求**：列表由父组件拉好后经 `options` 传入。
- `<input class="forebrain-field h-[32px] font-mono text-[12px]" data-testid="models-model-name">` 始终可输；
  `selectable` 时留出箭头位并画 `<button data-testid="models-model-toggle" aria-haspopup="listbox" :aria-expanded="open">`（`ChevronDown`）。
- `open` 时 `role="listbox"`，每项 `role="option"`、`:aria-selected`、选中项右侧 `Check`、`data-model`。
- `loading` 时列表内画 `Loader2`（`aria-hidden`），**不加文字**；`options` 为空且非 loading 时**不画列表**。
- 行为：点箭头 → 只切换 `open`（**不 emit、不拉取**）；选一项 → 写 modelValue、关闭、焦点回输入框；↓ 同点箭头；
  Esc 关；Tab 关；点外关。**不按输入值过滤**列表。
- 样式复用 `EndpointInput.vue` 的数值与 `--forebrain-*` 变量，scoped。

**Verify**: `cd frontend && pnpm typecheck` exit 0。

### Step 6: 接进表单

`frontend/src/components/models/ModelFormDrawer.vue`：
1. 状态（放 `providerOpen` 旁）：
   ```ts
   const providerModels = ref<string[]>([])
   const providerModelsLoading = ref(false)
   const providerModelsKey = ref('')
   let providerModelsSeq = 0
   /** Debounce timer for the key field: a request goes out 200ms after the last keystroke,
    *  or at once when the field loses focus — whichever comes first (owner 2026-12-02). */
   let apiKeyDebounce: ReturnType<typeof setTimeout> | null = null
   /** A real provider and a key are both needed before there is anything to ask: the
    *  custom entry has no list, a signed-in row's models come from the sign-in. */
   const canListProviderModels = computed(() =>
     !isCustom.value && !sourceRow.value && Boolean(draft.provider) && Boolean(draft.apiKey.trim()))
   /** The arrow appears only once a non-empty list actually arrived (owner 2026-12-03):
    *  a refused key or an empty answer leaves the plain input, with no arrow to open. */
   const modelSelectable = computed(() => providerModels.value.length > 0)
   ```
2. `async function loadProviderModels()`：**第一行守卫 `if (!canListProviderModels.value) return`**（三个触发点都靠它，
   任何一侧缺值都不会发）；缓存键 `${provider}|${baseUrl}|${apiPath}|${apiKey}` 命中则返回；
   `seq = ++providerModelsSeq`；loading=true、`providerModels=[]`；
   `await forebrainApi.listLlmProviderModels({…, apiPath: draft.verbatim ? '/chat/completions' : draft.apiPath, apiKey: draft.apiKey.trim(), urlVerbatim: draft.verbatim })`；
   `seq` 守卫下写 `providerModels` 与缓存键；`catch {}` **静默**（owner 裁决）；`finally` 同 `seq` 下 loading=false。
   **不要**以 `providerModelsLoading` 为由拒绝新请求：失焦时若防抖请求还在飞，`seq` 守卫已保证旧响应不覆盖。
3. **触发点（双向，必须逐字实现）**——两侧任一变化都只做同一件事：`void loadProviderModels()`，由它内部的
   `canListProviderModels` 守卫决定发不发（owner：「只有服务商和api key都有值才发起请求」）：
   - **Key 侧**：API Key 输入框 `@input` → 清掉上一个 `apiKeyDebounce`，`apiKeyDebounce = setTimeout(() => void loadProviderModels(), 200)`；
     API Key 输入框 `@blur` → 清掉 `apiKeyDebounce`（防抖期内失焦不重复发），立即 `void loadProviderModels()`。
     服务商未选时这两处照常触发，守卫拦下，**不发**；等服务商选中时由服务商侧补发。
   - **服务商侧**：`watch(() => draft.provider)` → 清掉 `apiKeyDebounce`，立即 `void loadProviderModels()`。
     这就是「先填了 Key 再选服务商」的路径：选中那一刻 Key 已有值，立刻拉；若 Key 为空，守卫拦下，等 Key 填入时补发。
   - 自定义服务商与订阅行：`canListProviderModels` 恒 false，两侧都不发。**Key 字段始终可填，不加禁用。**
4. `watch([() => draft.provider, () => draft.baseUrl, () => draft.apiPath])`（**不含 apiKey**：apiKey 的变化由 Key 侧触发点处理）
   → `providerModelsSeq++`、清空 `providerModels` 与 `providerModelsKey`。`draft.model` **不清空**。
   `onUnmounted` 清 `apiKeyDebounce`。注意第 3 点的服务商 `watch` 与这条失效 `watch` 都监听 `draft.provider`：
   Vue 按声明顺序执行，**先声明失效 `watch`（清空），再声明拉取 `watch`（请求）**，否则新请求的结果会被清空。
5. 模板：API Key 的 `<input>` 加 `@input` 与 `@blur` 两个监听（现有 `v-model="draft.apiKey"` 不动，**不加 `:disabled`**）；
   服务商下拉（`ProviderCombobox`）的 `v-model="draft.provider"` 不动——拉取由第 3 点的 `watch` 接，不加事件；
   模型名称的 `<Input>` 换成
   `<ModelNameInput v-model="draft.model" :options="providerModels" :selectable="modelSelectable" :loading="providerModelsLoading" :placeholder="t('models.modelNamePlaceholder')" />`
   （**无 `@open`**）。
6. `saveBlocked` 不变。

**Verify**: `cd frontend && pnpm typecheck` exit 0。

### Step 7: TUI `/connect` — 内置服务商的模型页改读实时列表

`pkg/tui/setup.go`：

1. 包级替身变量，放在 `var probeLLMModel = process.ProbeLLMModel` 旁：

   ```go
   // listProviderModels asks the provider which models the key may use, live.
   // It is a variable for the same reason probeLLMModel is: a test answers
   // without a network.
   var listProviderModels = process.ListProviderModels
   ```

2. `catalogModelOptions` **不动**（订阅登录的 `pickOffers` 仍可能用它；本期只改内置服务商的 API-key 路径）。
   新增：

   ```go
   // providerModelOptions asks the provider itself which models the typed key
   // may use — the same list the web and VS Code name pickers offer (plan 434).
   // A provider that answers nothing, or refuses, yields no options and the
   // page falls back to typing a model ID; nothing is printed about it.
   func (s *llmSetup) providerModelOptions() []modelOption {
       key := strings.TrimSpace(s.apiKey)
       if key == "" || s.choice.Custom || s.choice.Subscription != "" {
           return nil
       }
       ctx, cancel := context.WithTimeout(s.ctx(), modelsDiscoveryTimeout)
       defer cancel()
       ids, err := listProviderModels(ctx, process.LLMModelInput{
           Provider:    s.choice.Provider,
           BaseURL:     firstNonEmpty(managedProviderCurrentBaseURL(s.cfg, s.choice), s.choice.DefaultBaseURL),
           APIPath:     s.apiPath,
           APIKey:      &key,
           URLVerbatim: s.urlVerbatim,
       })
       if err != nil {
           return nil
       }
       options := make([]modelOption, 0, len(ids))
       for _, id := range ids {
           options = append(options, modelOption{Label: id, Value: id})
       }
       return options
   }
   ```

   要点：① **`s.apiPath` 在内置路径上通常是空的**（2026-12-03 核实）：`providerChoice` 没有 `APIPath` 字段
  （只有 `SupportsAPIPath bool`），`setChoice()`（`:741-753`）只在「该服务商就是已配置的服务商」时把
  `cfg.CurrentAPIPath` 拿回来；新连一个服务商时 `s.apiPath == ""`，而 `NormalizeLLMModelIdentity`
  会把它填成该厂商的**默认协议**（`minimax`/`anthropic` → `/v1/messages`，其余 → `/chat/completions`），
  于是选了 Anthropic 兼容 endpoint（如 `…/apps/anthropic`）却按 `{base}/models` + Bearer 去问，必然 404。
  所以：`apiPath := s.apiPath`；为空时**按 `s.baseURL` 在注册表里查选中的那条 endpoint**
  （`BuiltinProviderByID(s.choice.Provider)` 的 `Endpoints` 里找 `BaseURL == s.baseURL`，取它的 `APIPath`），
  查不到再用 `s.apiPath` 原值交给 `ListProviderModels`。不要新增 `providerChoice.APIPath` 字段（会牵动
  `pkg/tui` 的其它 golden），也不要用默认协议硬填。② `BaseURL` 取法照 `customBaseURL`/`effortTargetFor`
  的既有口径（`:753`）。③ **失败返回 nil，不打印**（owner 裁决 2）。

3. `pickModel()` 的第一行改成：

   ```go
   options := s.providerModelOptions()
   ```

   `promptModel` 不变：有选项 → `Select` + 末尾「Enter a model ID…」；无选项 → 直接 `Input`。
   这正是 owner 裁决 1 的终端形态：**Key 页一过（终端没有「输入防抖」，整页提交即失焦）就拉取**，
   用户到模型页时列表已在；拉取失败则模型页是纯输入框，无任何提示。
   终端的页序固定是「先选服务商、再填 Key」，「先填 Key 后选服务商」在 TUI 不存在；
   `providerModelOptions` 内部同样要求 provider 与 key 都有值（`key == "" || s.choice.Custom || s.choice.Subscription != ""` → nil），
   与 Web/VS Code 的 `canListProviderModels` 是同一条规则。

4. 不改 `flowPages()`、不改页文案（`pkg/tui` 有 golden）。
5. **onboarding 入口显式覆盖**：onboarding 走同一个 `pickModel()`，不需要改代码，但**必须有一条从 `Wizard.run` 进去的测试**
   证明实时列表在 onboarding 里同样生效（见下方 `TestOnboardPickModelListsTheProvidersModels`）。没有这条测试，
   「onboarding 自动生效」只是推断。
6. **既有 onboarding 测试的回归**：`TestOnboardConfiguresLLMWhenMissing`（`chat_session_test.go:29986`）当前选 `"gpt-5.5"`
   ——本地目录里的名字。改法：在该测试开头设 `listProviderModels` 替身返回 `["gpt-5.5"]`（照 `probeLLMModel` 的
   `t.Cleanup(restore)` 范式），`selects`/`inputs` 序列保持不变。**不要**改成把 `"gpt-5.5"` 换成 `inputs` 里的手输——
   那会把「onboarding 可选」这条行为悄悄降级成「onboarding 只能手输」。同族用例（`TestOnboardEscGoesBackAPage`、
   `TestOnboardReturnsErrCancelledWhenStepCancelled`、`TestOnboardShowsConfiguredLLMAsDone`）逐条检查：走到模型页的同样设替身，
   走不到的不动。

`pkg/tui/setup_test.go` 新增（照 `:1720-1727` 的替身范式；选择器用 `fakeSelector`）：
- `TestSetupPickModelListsTheProvidersModels`：替身返回 `["glm-5.3","glm-5.3-flash"]` → `selects` 里出现这两项，
  选第二项 → 保存的 `Model == "glm-5.3-flash"`，且替身收到的 `APIKey`/`Provider`/`BaseURL` 正确。
- `TestSetupPickModelFallsBackToTypingWhenTheProviderListsNothing`：替身返回 `(nil, errors.New("refused"))` →
  模型页只有 `Input`，`selects` 为空；**输出里不含 `refused`**（`Output` 用 `bytes.Buffer` 断言）。
- `TestSetupPickModelNeverAsksACustomProvider`：选「Custom model」→ 替身**未被调用**。
- `TestSetupPickModelDoesNotAskWithoutAKey`：`s.apiKey` 为空 → 替身未被调用，模型页为 `Input`。

`pkg/tui/chat_session_test.go` 新增（照 `TestOnboardConfiguresLLMWhenMissing` 的 `Wizard{rt, out, selector: &wizardSelector{…}}` 范式，
**从 `w.run(ctx)` 进**）：
- `TestOnboardPickModelListsTheProvidersModels`：替身返回 `["gpt-5.5", "gpt-5.5-mini"]`，`selects` 选 `"gpt-5.5-mini"`
  → 保存的行 `Model == "gpt-5.5-mini"`，且替身收到 `Provider == "openai"`、`APIKey` 为 Key 页输入的那个；
  `stripANSI(out)` 含 `Model:  openai/gpt-5.5-mini`。

**Verify**: `gofmt -l pkg/tui` 无输出；
`FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui/ -run 'TestSetupPickModel' -count=1 -v` → 4 PASS；
`… -run 'TestOnboard' -count=1 -v` → 既有 4 条 + 新增 1 条全 PASS；
既有 `TestSetup*` 不变（`-run 'TestSetup'` 相对 Step 0 基线无新增红项）。

### Step 8: 前端测试

- 新建 `ModelNameInput.test.ts`（照 `ProtocolPicker.test.ts`）：`selectable=false` 不画箭头；点箭头只切换列表、
  **不 emit 任何事件**；两项列表 `role="option"` 齐全；空且非 loading 不渲染列表；选一项写值并关闭；Esc/点外关闭。
- `ModelFormDrawer.test.ts` 新增（用 `vi.useFakeTimers()` 控制防抖）：
  - `asks for the list 200ms after the key is typed`：选服务商、`setValue('sk-abc')` → 199ms 时**未**调用，
    推进到 200ms → 调一次且参数含 provider/baseUrl/apiPath/apiKey；箭头出现；选第二项 → `draft.model`。
  - `asks at once when the key field blurs`：`setValue` 后立即 `trigger('blur')` → 调一次；再推进 200ms → **仍只一次**。
  - `debounces a fast typist`：连续三次 `setValue` 间隔 80ms → 只调一次，参数是最后一个 Key。
  - `never asks without a key or for a custom provider`：Key 为空 / 自定义服务商 → 任何触发都不调用、无箭头。
  - `asks at once when the provider is chosen after the key`（**先填 Key 再选服务商**）：选「自定义」之外的服务商前先 `setValue('sk-abc')`
    → 未调用；再选 `zhipuai` → **立即**调用一次（不等 200ms），参数 `provider == 'zhipuai'`。
  - `does not ask when the provider changes but the key is empty`：Key 为空时切服务商 → 不调用；随后填 Key → 防抖后调用一次。
  - `a provider change while a request is in flight does not resurrect the old list`：第一次请求挂起，切服务商 → 列表为空；
    第一次的响应到达 → 列表**仍为空**（`seq` 守卫 + 失效 watch 先于拉取 watch）。

**Verify**: `cd frontend && pnpm exec vitest run src/components/models/ModelFormDrawer.test.ts src/components/models/ModelNameInput.test.ts` → 全过，新增 14 例。

### Step 9: 原型同步

`plans/434-vscode-add-model-redesign-prototype.html`：「模型名称」改成 Step 5 同形态（`selectable` ⇔ **本次真的拉到非空列表**；
拉取前、失败后、候选为空时都是纯输入框，箭头只开已拉到的列表）；API Key 输入框接上 **200ms 防抖 + 失焦立即**、
服务商下拉接上 **值改变立即**（双向，两者都有值才拉）的触发点，候选项用演示数据按服务商给 2–3 个 id
（模拟「已拉到」）。选中 Anthropic 兼容线路后协议框写入 `anthropic` 并置灰禁用（owner 裁决 8）。
原型不接真实接口（页面底部已声明），不新增文案。

**Verify**: **本机安装的 Google Chrome 真机**（`/Applications/Google Chrome.app/Contents/MacOS/Google Chrome`，
可见窗口 + `--remote-debugging-port`，用 CDP 发真实鼠标/键盘事件；owner 2026-12-03：「必须用本机安装的chrome做真机实测」，
headless 不算）：未填 Key 无箭头；选智谱、在 Key 框连续输入后
**不点任何东西**，约 200ms 后箭头出现并可点开演示候选，选择后写入；再点开仍显示全部；在 Key 框输入后立刻 Tab 失焦
→ 列表立刻可用；**先在 Key 框输入、再选服务商** → 选中那一刻列表立刻可用（不等 200ms）；Key 为空时切服务商 → 无箭头；
Key 以 `fail-` 开头（演示失败）→ 箭头始终不出现、模型名称保持输入框、不画空列表；
选中 Anthropic 兼容线路 → 协议框显示 `Anthropic Messages`、`disabled`、置灰、点击与 Tab 都进不去，改地址后解锁；
380/440/760 × 明暗无横向溢出；console 无 error。

### Step 10: 全量门禁

按「Commands」表逐条跑；与 Step 0 对照：**不得新增红项**，新增用例全绿。

## Test plan

- 后端：`pkg/config` 1 例（9 断言）；`pkg/process` 7 例；`pkg/gateway` 3 例。
- 前端：组件 5 例 + 表单 9 例（防抖 200ms、失焦立即、连打只发一次、无 Key/自定义不发、失败静默、旧响应不覆盖、
  先填 Key 后选服务商立即拉、切服务商但 Key 空不发、在飞请求被切服务商作废）。
- TUI：4 例（实时列表可选、失败回落纯输入且无输出、自定义不拉、无 Key 不拉）+ onboarding 入口 1 例；既有 4 条 onboarding 用例在设替身后保持绿。
- 三面一致性：同一组 `listProviderModels` 输入（provider/base/apiPath/key）在 web 表单与 TUI 的 `LLMModelInput` 字段一致；网关路由对两路传输（axios / webview RPC）同一处理函数。
- 回归：既有 `ModelFormDrawer.test.ts` 对 `models-model-name` 的断言不变；既有 `zhipuai` 端点计数不变。

## Done criteria

- [ ] `gofmt -l cmd pkg third_party plugins` 无输出；`go vet`（带 `PKG_CONFIG_PATH`）exit 0。
- [ ] `go test ./pkg/config/ -run TestProviderRegistryTokenPlanEndpoints` PASS（9 断言）；`./pkg/process/ -run TestListProviderModels` 7 PASS；`./pkg/gateway/ -run TestLLMModelProviderModels` 3 PASS。
- [ ] `grep -n 'llm-models/provider-models' pkg/gateway/api_extra.go frontend/src/lib/api.ts` 两处各 1。
- [ ] `grep -rn 'suggestions' frontend/src/components/models/ModelFormDrawer.vue frontend/src/components/settings/ModelsTab.vue` 无输出。
- [ ] `cd frontend && pnpm typecheck` exit 0；`pnpm exec vitest run src/components/models/ModelFormDrawer.test.ts src/components/models/ModelNameInput.test.ts` 全过（含基线那 1 条转绿）且新增 14 例。
- [ ] Step 1 那五处既有断言已按内容更新并绿：`go test ./pkg/config/ -run 'TestProviderRegistry|TestBuiltinProvider|TestDefaultBaseURL' -count=1` ok（含 `qianfan` 豁免）与 `go test ./pkg/tui/ -run 'TestProviderGroupsGeneratedFromTheRegistryKeepTheOldList|TestSupportedProvidersMatchMainstreamSet|TestSelectLLMProviderUsesSelectorLabels' -count=1` ok。
- [ ] `grep -c '@open' frontend/src/components/models/ModelFormDrawer.vue` = 0（箭头不再触发请求）；`grep -cE 'setTimeout\(.*loadProviderModels.*200\)|@blur|watch\(\(\) => draft\.provider' frontend/src/components/models/ModelFormDrawer.vue` ≥ 3（Key 防抖、Key 失焦、服务商变化三个触发点都在）；`grep -c 'apiKeyEditable' frontend/src/components/models/ModelFormDrawer.vue` = 0（Key 字段不禁用，顺序不限）。
- [ ] `FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 go test -tags fts5 ./pkg/tui/ -run 'TestSetupPickModel|TestOnboardPickModel' -count=1` → 5 PASS；
- [ ] `… -run 'TestOnboard' -count=1` 相对 Step 0 基线无红项（既有 4 条 onboarding 用例在设替身后仍绿）；`grep -n 'catalogModelOptions(s.choice.Provider)' pkg/tui/setup.go` **无输出**（内置路径不再读静态目录）；`grep -c 'listProviderModels' pkg/tui/setup.go` ≥ 3。
- [ ] `grep -c 'models-model-name' frontend/src/components/models/ModelNameInput.vue` = 1，`ModelFormDrawer.vue` 内 = 0。
- [ ] `grep -cE 'qianfan|stepfun|/plan/v3|/plan/anthropic|api\.moonshot\.cn/v1|api\.kimi\.(com|ai)/coding|token-plan\.cn-beijing|api\.minimax\.cn|/api/coding/v3|apps/anthropic' pkg/config/provider_registry.go` ≥ 18。
- [ ] `grep -cE 'bytepluses\.com/api/coding/v3|qianfan\.baidubce\.com/anthropic' pkg/config/provider_registry.go` = 0（本期不登记的两条线路未被顺手加进去）；`/api/plan/v3`（火山 Agent Plan OpenAI 兼容）在基线里就有，不在此列的清除范围内。
- [ ] 前端全量、webview、`scripts/verify-vscode-ext.sh`：相对 Step 0 基线无新增红项。
- [ ] `pkg/architecture` 失败集合与 Step 0 基线逐行一致。
- [ ] 改动文件全部在 In scope 内（`git status --porcelain`）。
- [ ] `plans/README.md` 本计划状态行更新。

## STOP conditions

- 执行者复核「来源」列时，任一官方页面不可达、地址与表中不同，或某行找不到对应的官方页面 → 停下报告；
  **不要**按类推或二手资料补地址（owner：「未核实或无法核实的厂商不纳入本期计划」）。
  **2026-12-03 已了结的一处**：MiniMax 国内按量那行原写 `api.minimaxi.com/v1`，其来源页已 302 到
  `platform.minimax.cn/…` 且只写 `api.minimax.cn`；owner 裁决后的表已改成 `api.minimax.cn` 一对端点，
  **这一行不要再停下**。
- Step 1 的真实 Key 核实中，任一列表接口返回形态与「官方列表接口的事实」不同（`data` 外另有包装、`id` 改名、
  鉴权头不同、Anthropic 列表路径不是 `/v1/models`）→ 停下，把实际结构贴进报告，等 owner 裁决；
  **不要**在前端加兜底目录。
- 腾讯 `GET /plan/v3/models` 实测**不按套餐过滤**或**不返回列表**（仅 404/403）→ 停下报告；
  该行从表里移除并记录，不要猜测其他路径。
- 任一 Token/Coding Plan 线路实测 `/models` 返回 403/404（套餐不开放列表接口）→ 该线路**仍保留在注册表**
  （对话可用），但在报告里列出；`ListProviderModels` 不需要为它特殊处理（失败静默回落手输）。
- `run.NewLLMFromYAML` 或既有客户端已有可复用的「列模型」能力且签名与本文假设不同 → 停下报告，不另造第二套。
- TUI 内置服务商路径上 `s.apiPath` 在到模型页时为空、且 `s.choice` 没有可对应到当前端点的 `APIPath`（即第 7 步要点 ① 的「打印确认」显示两者都空）→ 停下报告，不要用默认协议硬填。
- Web 抽屉里 `@blur` 在「Key 框 → 点箭头」的焦点切换中导致列表被关闭再打开（抖动）→ 停下报告，由 owner 裁决是否改成 `@focusout` + 相关目标判断。
- 服务商侧 `watch(() => draft.provider)` 与失效 `watch` 的声明顺序在 Vue 版本下不能保证「先清空后拉取」（例如测试里出现拉取结果被清空）→ 停下报告，
  改法是把两者合并进同一个 `watch` 回调（先清空再 `void loadProviderModels()`），不要用 `nextTick` 猜时序。
- 既有 onboarding 用例里有走到模型页、但设替身后仍无法不改 `selects` 序列而变绿的（例如它选的模型名在替身列表里必须排在不同位置）→ 停下报告该用例名与原因，不要为了变绿改成手输。
- Step 0 之外任何基线绿项变红且两次修复无效。
- 需要 touches Out of scope 文件才能完成。

## Maintenance notes

- **信任边界**：新路由与 `/llm-models/test` 同级——都拿用户填的 `base_url` 与 Key 对外发请求。本仓现状没有对该出站做
  私网/SSRF 拦截（`ProbeLLMModel` 同样没有）；本期不改变这一现状。若将来要加，两处应一起加。
- **缓存**只在组件内存（按 provider|base|path|key 失效），不落盘、不进目录。
- **覆盖边界**：天翼云、京东云、七牛云、小米 MiMo、华为云、讯飞、商汤、联通云/移动云的 Token Plan 使用
  **按账号下发的专属域名**或未公开固定域名，本期不登记；用户走「自定义」手输地址（owner 裁决 3：仅手输）。
  阿里百炼按量付费的业务空间专属域名（`{WorkspaceId}.cn-beijing.maas.aliyuncs.com`）同理。
  若 owner 要求这些厂商也能下拉，需另立计划逐家核实域名。
- **Key 与线路必须配套**：火山方舟三种线路三种 Key、百炼三种 Key 前缀不同（`sk-` / `sk-sp-` / Coding Plan Key）、
  腾讯 Token Plan `sk-tp-`、MiniMax M Plan `sk-cp-`。注册表只登记地址，不校验 Key 前缀——拉取列表失败时
  按 owner 裁决静默回落手输，用户自己换线路重试。
- **扩展点**：新协议（如 Gemini）加列表只需在 `ListProviderModels` 的 `apiPath` 分叉加一支；新厂商只加注册表行。
- **TUI 时机翻译**：终端没有逐键防抖，`Secret` 页整体提交后才到模型页，所以 TUI 在进入模型页时拉取一次；若将来 TUI 增加「改 Key 后回到模型页」，`pickModel` 每次进页都会重新拉取（无缓存），这是有意的——终端页切换成本低。
- **`catalogModelOptions` 保留**：订阅登录的 `pickOffers` 仍读本地目录（订阅的模型由登录解锁，不走 Key），不要顺手删。
- **onboarding 与 `/connect` 的同步关系**：两者共用 `pickModel()`，将来任何一面的模型页改动都要同时跑 `-run 'TestSetupPickModel|TestOnboard'`；
  `Onboarding` 标志只许改文案，不要再加行为分支，否则这条「一处生效两面」的关系会断。
- **评审重点**：① 错误脱敏覆盖所有分支（含 `json.Unmarshal` 失败）；② 前端 `catch {}` 真正吞掉所有错误且不改状态；
  ③ 竞态：快速改 Key 连点两次箭头，旧响应不得覆盖新响应（`seq` 守卫）；④ 注册表新行不改变现有行顺序与 id。
- **延后**：把拉取到的模型 id 写回本地目录供思考强度查询（owner 明确不要）；TUI `/connect` 的同名选择器；
  新厂商的 `BuiltinModel` 能力表。
