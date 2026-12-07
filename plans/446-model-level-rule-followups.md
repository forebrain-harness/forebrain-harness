# 446：模型档位规则收尾（运行时与读路径跟上表单、存量「关闭」回显、内置表模型、终端文案、测试隔离、前端偶发）

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步）**：443、444、445 必须都已落 dev。在 worktree 里先跑：
>
> ```bash
> git rev-parse --short=8 HEAD                                      # 记下来，写进实施记录
> git status --porcelain -- pkg frontend editors/vscode/webview/src plans/WEB_REDESIGN_AND_GATEWAY_ACCESS   # 必须为空
> rg -n 'case override.Efforts != nil \|\| override.ReasoningOff != nil' pkg/llm/catalog.go    # 恰 1 处
> rg -n 'sourceEfforts.value.length' frontend/src/components/models/ModelFormDrawer.vue           # 恰 1 处
> rg -n 'vi.dynamicImportSettled' frontend/src/components/chat/SubagentTab.test.ts                # 恰 1 处
> for f in pkg/llm/catalog.go pkg/llm/llm.go pkg/llm/catalog_test.go pkg/config/llm_models.go pkg/config/llm_models_test.go pkg/gateway/models_api.go pkg/gateway/models_api_test.go pkg/tui/setup.go pkg/tui/setup_test.go pkg/turn/models.go pkg/turn/models_test.go pkg/state/config_store.go frontend/src/components/models/ModelFormDrawer.vue frontend/src/components/models/ModelFormDrawer.test.ts frontend/vite.config.ts frontend/src/lib/api.ts editors/vscode/webview/src/components/settings/ModelFormPage.test.ts frontend/e2e/settings-models.spec.ts frontend/src/lib/testdata/config-db-settings-preview.html plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html; do printf '%s %s\n' "$(shasum -a 256 "$f" | cut -c1-12)" "$f"; done
> ```
>
> `git status` 有输出、任一 `rg` 的命中数不对、任一哈希与下表不符即 STOP（哈希不符说明有人改过这些文件，先停下对齐，不要在漂移的代码上套用本计划的摘录）。`plans/README.md` 与 `plans/44*.md` 里有评审方未提交的计划记录，不属于本计划，不要动。再核对 Current state 的承重摘录：内容对不上即 STOP，只有行号漂移不算。
>
> | 基线哈希前 12 位（dev `58433926`；448、447 落地后 dev 为 `4477e41a`，上表文件两次都未触碰，哈希已复核不变） | 文件 |
> |---|---|
> | `adc61c17f662` | `pkg/llm/catalog.go` |
> | `2ee876f1b815` | `pkg/llm/llm.go` |
> | `13d56cdce8e2` | `pkg/llm/catalog_test.go` |
> | `aefa4aaaf2f3` | `pkg/config/llm_models.go` |
> | `446fd005d675` | `pkg/config/llm_models_test.go` |
> | `a977505fca65` | `pkg/gateway/models_api.go` |
> | `ec2256a4ae34` | `pkg/gateway/models_api_test.go` |
> | `268f29e5cbd2` | `pkg/tui/setup.go` |
> | `b0c2ff1f24c0` | `pkg/tui/setup_test.go` |
> | `a11589ac17fc` | `pkg/turn/models.go`（只改注释） |
> | `351f70e0aa3a` | `pkg/turn/models_test.go` |
> | `69cdbc7674a5` | `pkg/state/config_store.go`（只改注释） |
> | `e00bd1f936f3` | `frontend/src/components/models/ModelFormDrawer.vue` |
> | `0f30048e5b3f` | `frontend/src/components/models/ModelFormDrawer.test.ts` |
> | `5cd885a501b0` | `frontend/vite.config.ts` |
> | `4cdcc121f481` | `frontend/src/lib/api.ts` |
> | `1a8106a90a3c` | `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts` |
> | `2fc2757ba044` | `frontend/e2e/settings-models.spec.ts` |
> | `949cb41029de` | `frontend/src/lib/testdata/config-db-settings-preview.html` |
> | `ded1f44bf01f` | `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html` |
>
> `pkg/architecture/testdata/graph.json`（此刻 `e6ae6cb02656`）不进上表：CI 用它核对包的行数与依赖边（`scripts/package-graph.sh`，`.github/workflows/ci.yml:63-66`），任何一个落 dev 的 Go 改动都可能改写它（另一个会话的 447 也在重新生成它），哈希对不上不算漂移，本计划在 Step 10 自己重新生成它。
>
> 唯一的例外处理：另一个会话的 453（「下一步推荐」钉模型）会在 `pkg/config/llm_models.go` 加 `ModelPinPromptSuggestion` 常量、`ModelPin.English()` 一个 case、`ModelPins()` 一条 pin，在 `pkg/gateway/models_api.go` 的 `modelPinLabelZH` 加一个 case，与本计划的改动不重叠。开工时这两个文件的哈希若不符，先 `git diff 58433926..HEAD -- pkg/config/llm_models.go pkg/gateway/models_api.go` 逐行看：差异只有上述几处，就把表里这两个哈希改成当时 dev 的值并继续；有别的差异仍 STOP。

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED（改的是运行时解析档位的唯一入口与请求参数里默认档位的来源；每一项先有红测试）
- **Depends on**: 443、444、445（都已在 dev）
- **Category**: fix
- **Planned at**: dev `58433926`，2026-12-06
- **Status**: TODO

## Why this matters

443 到 445 把「目录命中的模型档位完全按目录」落到了 Web/VS Code 表单和终端表单。运行时、网关读路径、表单的存量行回显还停在旧规则上，调查里又发现两处新缺陷；另有几处早就在的毛病。owner：「既有问题必须本期一并修复」。

八项都在真实代码上复现过。证据在评审方会话的 state 目录 `~/.forebrain/workspace/state/verify/cli-33546976-3e29-4048-842b-6dcc65fe916f/446/`（探针经 vitest 临时目录与 `go test -overlay` 运行，项目零改动）：

| # | 现象 | 复现（修复前） |
|---|---|---|
| 1 | 运行时仍认目录命中行里的旧档位与旧 off 开关 | `probe-1-llm.txt`：`openai/gpt-4o`（无 `reasoning_options`）行存 `[low high]`＋off → `ReasoningEffortsRow` 回 `[none low high]`；带档位的命中行存 off → 目录没列 `none` 也回 `[none low …]` |
| 2 | 网关读路径把命中行的旧档位报给表单，真实编辑时下拉显示旧档位 | `probe-1g-gateway.txt`：行 JSON 与 `/catalog-caps?id=` 都带 `catalog_id` 且 `efforts:[low high]` |
| 3 | 目录命中行的存量默认档位仍随请求发送 | `probe-2-config.txt`：`zhipuai/glm-5`（目录只有 toggle）行 `default_effort=high` → 请求 `effort="high"` |
| A | 存量未命中行编辑后再保存，「关闭」和默认档位 `none` 被清掉（444 回归） | `probe-a.txt`：回填后 `none=false`、选项 `["low","high"]`；原样点保存，请求体 `{"efforts":["low","high"],"defaultEffort":"high"}`，没有 `reasoningOff` |
| B | 内置表模型（火山方舟、BytePlus）被当成「命中但无档位」，无法配置档位 | `probe-b`：`LookupCatalog` 命中且 `CatalogID` 非空；`probe-bg`：`/catalog-caps` 回 `catalog_id:"doubao-seed-2.1-pro"`、`reasoning:false`、无档位 |
| C | 存量未命中行编辑时，勾选框的改动不进下拉（与原型稿「勾了才进下拉」不符） | `probe-c.txt`：已存 `[low high]` 的行勾 `medium` 后选项仍是 `["low","high"]` |
| D | 终端 review 只勾「关闭」时显示 `, none` | `probe-3-tui.txt`：`thinkingLabel(nil,true)=", none"`；445 真机截图 `445-shots/03-review.txt:30` |
| E | 测试向全局 factory 表注册 provider 后不注销，后面的用例按执行顺序才算「订阅行」 | `grep -rnE 'UnregisterProviderFactory\|delete\(providerFactories' pkg cmd` 零命中；`pkg/tui/setup_test.go:4324-4329`、`pkg/turn/models_test.go:1175` |
| F | `pnpm test` 全绿却退出码 1（`EnvironmentTeardownError`） | `…/444/frontend-test.txt`（4 个错误，全部源自 `SubagentConversation.test.ts`）、`frontend-test-2.txt`（1 个，源自 `ThinkingCard.test.ts`）：204 文件/1748 测试全过 |
| G | 原型夹具两份的第 659 行还是 `关闭思考 none` | `frontend/src/lib/testdata/config-db-settings-preview.html:659` 与 `plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/` 同名文件 |

F 的因果链：`vue-stream-markdown@0.3.4` 的 `dist/index.js:13409-13420` 在 `onMounted(bootstrap)` 里对图标组件做 `preloadAsyncComponents`，返回的 promise 没人等；`:25` 的 `image` 组件是 `defineAsyncComponent(() => import("./image-….js"))`，`image-….js:8` 静态 import `zoom-container-….js`。冷缓存下（新 worktree：37 秒的运行里 import 累计 108 秒）这个 import 在测试文件结束、jsdom 拆除之后才回来，vitest 记成未处理错误并以 1 退出。仓库里既有的修法是每个挂了渲染器的测试文件在 `afterAll` 里 `await vi.dynamicImportSettled()`（`SubagentTab.test.ts:22-25`、`ComposerBar.test.ts:33-35`、`ModelChip.test.ts:22-24`），但挂真实 `MessageResponse` 而没有这一句的文件不止两个（另有 `ArtifactPreview.test.ts`、`fileLineLinks.test.ts`，以及任何经 `ActivityStep`→`ToolOutput`、`ThinkingCard`→`ReasoningContent` 渲染的用例），按文件补会一直漏。评审方已在 vitest 4.1.4 上验证：`setupFiles` 模块顶层的 `afterAll` 对每个测试文件各跑一次、在该文件测试之后（`…/446/probe-flake-setup.txt`）。

## Owner 裁决（逐字）

- 2026-12-06：「既有问题必须本期一并修复」。
- 2026-12-06 立项前的问答：内置表模型的档位「A 不算目录命中」；存量默认档位「一并修」；`pkg/architecture` 预存失败「不在本期」；相邻既有项（两份原型夹具第 526 行漂移、三个旧原型稿里的「关闭思考」）「都不修」。
- 2026-12-06 冷读评审后的第二轮（都落在后一个计划 449，本计划只保证不与它们打架）：勾选框里出现发不出的档位，owner 选「未命中仍手选，但只列所选协议发得出的档位」；「所有厂家的模型的 Anthropic Messages 协议都无法关闭思考模式吗」答「不是」之后，owner 裁定目录的 `toggle`「算」声明了可关闭。
- 沿用（444、445）：「目录命中的模型档位完全按目录（命中但无档位则整组字段不显示）」；未命中「勾了才进下拉」；「目录无命中模型，则在支持的思考强度档位选项里加上"关闭"作为第一个档位选项」；「目录未声明 none 时即表示不允许和不支持关闭思考」；存量覆盖值「保存时按新规则重算」；「"关闭思考"全局改成"关闭"」；订阅（login-backed）行的档位照旧读行的（owner 2026-11-10，445 评审裁决重申）。

## Current state（摘录，行号为计划时，dev `58433926`）

### 1. 运行时读者：`pkg/llm/catalog.go`

```go
// :41-43
type Hit struct {
	CatalogID           string `json:"catalog_id,omitempty"`
// :742-746 LookupCatalog 的内置表分支（火山方舟、BytePlus）
if !ok {
	if m, found := builtinModel(provider, apiModel); found {
		hit, ok = hitFromModel(m), true
	}
}
// :916-940 applyModelOverride 的档位分支
switch {
case override.CanReason != nil && !*override.CanReason:
	… // 行说这个模型不推理：无档位，且这是已知
case override.Efforts != nil || override.ReasoningOff != nil:
	levels, _ := effortsFromOptions(hit.ReasoningOptions, hit.ReasoningKnown)
	if override.Efforts != nil && (len(levels) == 0 || LoginBackedProvider(provider)) {
		levels = override.Efforts
	}
	if override.ReasoningOff != nil && *override.ReasoningOff {
		levels = append([]string{"none"}, levels...)
	}
	hit.ReasoningOptions = []ReasoningOption{{Type: "effort", Values: levels}}
	hit.ReasoningKnown = true
}
```

四个读者都经它：`Lookup`（`:688`）、`LookupRow`（`:701`）、`OverlayModelOverride`（`:888`，`pkg/run/config.go:2817`）、`ReasoningEffortsWithOverride`（`:1022`，`pkg/run/subagent.go:4920`）。`hitFromModel`（`:761-763`）给每个命中写 `CatalogID: m.ID`，内置表命中也带（值是不带服务商前缀的模型名）。终端 `effortLevelsFor`（`pkg/tui/setup.go:2609-2621`）在 445 已经是「非订阅行命中后不读 `CapEfforts`/`CapReasoningOff`」，注释写着「the same rule the runtime override follows」，运行时并没有跟上。

### 2. 网关读路径：`pkg/gateway/models_api.go`

```go
// :45
var llmEffortLevels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}
// :357-358、:379 llmModelCatalogCaps
images, reasoning := hit.SupportsImage, hit.CanReason
caps := llmModelCaps{Images: &images, Reasoning: &reasoning}
…
return caps, hit.CatalogID
// :538-546 llmModelRowOf
out.EffortsKnown = len(out.CatalogCaps.Efforts) > 0
if !out.EffortsKnown && row.CapEfforts != nil {
	out.CatalogCaps.Efforts = llmSendableEfforts(row.Provider, row.Model, row.APIPath, row.CapEfforts)
}
// :1081-1090 handleLLMModelCatalogCaps，同形的第二处
body.EffortsKnown = len(body.Efforts) > 0
…
if !body.EffortsKnown && stored != nil && stored.CapEfforts != nil {
	body.Efforts = llmSendableEfforts(provider, model, apiPath, stored.CapEfforts)
}
```

`llmModelCapsValid`（`:1287-1296`）按 `llmEffortLevels` 拒收 `efforts` 里的 `none`，所以库里的档位从不含 `none`，「关闭」只存在 `cap_reasoning_off`，经行 JSON 的 `caps.reasoning_off` 下发。`catalog_id` 的唯一读者是 `ModelFormDrawer.vue:760`（`catalogHit = catalogId !== ''`）；`catalog_caps` 的唯一读者也是它。

### 3. 默认档位：`pkg/config/llm_models.go`

```go
// :384-389 ProviderFromModelRow（ConfiguredLLMs 与 pkg/run/subagent.go:4672 共用的投影）
if effort := strings.TrimSpace(row.Caps.DefaultEffort); effort != "" && ReasoningEffort(out.Params) == "" {
	out.Params = WithReasoningEffort(out.Params, effort)
}
```

`pkg/config` 的生产代码目前不 import 本仓任何包；`pkg/llm` 是 Layer 0、`config` 是 Layer 1（`pkg/architecture/cache_test.go:380-381`），`config` 的 fan-out 预算是 8（`:175`），新增这一条 import 合规。`pkg/config` 的测试已经 import `pkg/llm`（`agent_llm_test.go:11-18` 的 `TestMain` 装载仓库目录）。

### 4. 表单：`frontend/src/components/models/ModelFormDrawer.vue`

```ts
// :798-801 capsWrite
if (!catalogHit.value && !effortsKnown.value && draft.efforts.length) {
  out.efforts = draft.efforts.filter((level) => level !== 'none')
  if (draft.efforts.includes('none')) out.reasoningOff = true
}
// :813-819
const effortOptions = computed<string[]>(() => {
  const named =
    catalogHit.value || effortsKnown.value || sourceEfforts.value.length
      ? [...sourceEfforts.value]
      : [...draft.efforts]
  return (EFFORT_LEVELS as readonly string[]).filter((level) => named.includes(level))
})
// :1248-1249 编辑回填
caps: { ...row.catalogCaps, ...row.caps },
efforts: [...(row.caps.efforts ?? [])],
```

`sourceEfforts` 在 `ModelCapsFields.vue` 里只有 `:352` 的 props 声明，没有别的用处。网关更新是整体替换，请求体里没有 `reasoningOff` 就是把它清空。VS Code 设置页用的是同一个组件（`editors/vscode/webview/src/components/settings/SettingsPages.vue:65`）。

### 5. 终端 review：`pkg/tui/setup.go`

```go
// :808-813 options() 自定义分支
if hit, ok := llm.LookupCatalog(s.catalogLookupProvider(), s.model); ok {
	efforts, off = []string{}, false
	…
}
// :1323-1324 asksThinkingLevels
_, ok := llm.LookupCatalog(s.catalogLookupProvider(), s.model)
return !ok
// :2596-2599 effortLevelsFor
if hit, ok := llm.LookupCatalog(t.CatalogProvider, t.Model); ok {
	catalogLevels, catalogKnown = hit.ReasoningEfforts()
	catalogHit = true
}
// :3217-3226
func thinkingLabel(efforts []string, off bool) string {
	label := strings.Join(efforts, ", ")
	if off {
		label = strings.TrimSpace(label + ", " + turn.EffortEnglishLabel("none"))
	}
	if label == "" {
		return "Not set"
	}
	return label
}
```

### 6. provider factory：`pkg/llm/llm.go:572-592`

`RegisterProviderFactory` 只往 `providerFactories` 里写，`HasProviderFactory` 只读，没有注销函数。`LoginBackedProvider`（`pkg/llm/catalog.go:1036-1042`）靠它判订阅行。`pkg/llm/catalog_test.go:1120-1129` 的用例自己快照并还原整张表，不漏；漏的是 `pkg/tui/setup_test.go:4324-4329` 的 `registerQoderCNLoginBacked`（调用点 `:4524`、`:5446`）和 `pkg/turn/models_test.go:1175` 的 `plug311`。

### 7. 前端测试环境：`frontend/vite.config.ts:19-27`

`test: { environment: 'jsdom', server: { deps: { inline: ['vue-stream-markdown'] } }, exclude: […] }`，没有 `setupFiles`。`src/test-utils/` 现有 `formControls.ts`、`portal.ts`。

### 8. 夹具：两份 `config-db-settings-preview.html` 的 `:659`

`const SS_LAB = {none:'关闭思考 none', minimal:'极低 minimal', …}`。没有测试断言这个字符串（`rg -n SS_LAB` 只命中夹具自身）。两份此刻只差第 526 行（owner：不修）。

## Approach

- **R1 命中即目录**：models.json 描述的模型，非订阅行的档位、off 开关、默认档位完全按目录。运行时四个读者、网关两处读路径、终端三处判定用同一个定义（`llm.Hit.CatalogHit`）。订阅行照旧读行的；目录未命中照旧读行的。自定义行借「数据服务商」指向目录条目的（`catalog_provider`，owner 2026-11-16）也算命中。
- **R2 内置表不是目录**：内置表命中带 `BuiltinTable` 标记，不算命中。网关对它不报 `catalog_id`、不断言 `reasoning`；没有实时来源回答时表单出手选框（「关闭」排第一），手选档位运行时生效。窗口、输出上限、输入模态的回显不变。副作用（已计入）：已存的内置表行如果带手选档位，打开编辑起会出现默认档位下拉，必选规则预选离「中」最近的一档，原样点保存会写下 `default_effort`（此前这种行被当成「命中但无档位」，下拉不出、存量档位也不生效）。
- **R3 存量「关闭」回填**：库里 `reasoning_off` 为真，打开编辑即勾上「关闭」。
- **R4 未命中行的下拉跟勾选框**：新建与编辑同一条规则。行里已存的档位只在打开时喂给勾选框，之后以勾选框为准。下拉暂不按协议裁剪手选档位：按协议只列发得出的档位、目录 `toggle` 算「关闭」是 449 的事，本计划的测试只在 OpenAI 线路上钉这条规则。
- **R5 终端 review**：只勾「关闭」时显示 `none`。
- **R6 factory 用完即注销**。
- **R7 每个前端测试文件结束后等未完成的动态 import 落地**（一处全局钩子，取代按文件补）。
- **R8 夹具文案**：`关闭思考 none` 改 `关闭 none`，两份同改。

## Files to change

1. `pkg/llm/catalog.go`、`pkg/llm/catalog_test.go`
2. `pkg/config/llm_models.go`、`pkg/config/llm_models_test.go`
3. `pkg/gateway/models_api.go`、`pkg/gateway/models_api_test.go`
4. `pkg/tui/setup.go`、`pkg/tui/setup_test.go`
5. `pkg/llm/llm.go`、`pkg/turn/models_test.go`
6. `frontend/src/components/models/ModelFormDrawer.vue`、`frontend/src/components/models/ModelFormDrawer.test.ts`
7. `frontend/src/test-utils/setup.ts`（新建）、`frontend/vite.config.ts`
8. `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`、`frontend/e2e/settings-models.spec.ts`
9. `frontend/src/lib/api.ts`（只改两处 `catalogId` 的注释）
10. `frontend/src/lib/testdata/config-db-settings-preview.html`、`plans/WEB_REDESIGN_AND_GATEWAY_ACCESS/config-db-settings-preview.html`（各只改 `:659`）
11. `pkg/state/config_store.go`、`pkg/turn/models.go`（各只改一段注释，见 Step 2）
12. `pkg/architecture/testdata/graph.json`（Step 10 用 `scripts/package-graph.sh` 重新生成，不手改）
13. 本计划文件（执行后追加 Implementation Status）与 `plans/README.md` 的本计划行

不在范围内：`pkg/architecture` 的测试与守卫（另一会话的 447 在修它的 4 个预存失败，本计划只保证不新增违规）；两份夹具的第 526 行漂移与旧原型稿里的「关闭思考」（owner：都不修）；网关写路径的校验（行里的档位仍按 owner 2026-11-19 原样入库）；`ModelCapsFields.vue`（未用的 `sourceEfforts` prop 不动；勾选框按协议过滤是 449）；布局与文案（不改 CSS、不加本地化键）。

## Tasks

### Step 0：基线

1. 磁盘先看一眼，再从 dev 建 worktree `.worktrees/446-model-level-rule-followups`，分支同名。计划当天这台机器的数据卷只剩 1.5 GiB，新 worktree 的依赖安装与 Go 构建缓存跑不起来。证据目录与第三方库（新 worktree 里没有 `third_party/libtokenizers/` 与 `third_party/pdfium/`，它们是 gitignore 的下载物）：

   ```bash
   df -h /System/Volumes/Data | tail -1        # Avail 低于 10Gi 即 STOP 并报告，不要自己清 Docker 或缓存
   export LOG="$HOME/.forebrain/workspace/state/verify/cli-33546976-3e29-4048-842b-6dcc65fe916f/446/exec"
   mkdir -p "$LOG"
   scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh
   ```

   三个下载脚本要联网；直连不通就带本机代理重试（`https_proxy=http://127.0.0.1:7897`，评审方用它成功过）。仍失败：从主检出只读拷贝 `third_party/libtokenizers/` 与 `third_party/pdfium/` 过来，并在实施记录里写明。缺它们时 `pkg/tui`、`pkg/run` 等 CGO 包编译不过，后面每一步都跑不了。跑 Drift check。
2. Go 基线（输出重定向到日志再 `echo $?`，别让管道吞掉退出码）：

   ```bash
   cd frontend && pnpm build && cd ..                   # 新 worktree 没有前端构建产物；pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 读 pkg/gateway/dist
   export FOREBRAIN_HOME="$(mktemp -d)"
   export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
   go test -tags fts5 ./pkg/architecture -count=1 > "$LOG/arch-baseline.txt" 2>&1; echo $?
   ```

   把失败的用例名记下来。立项时（dev `58433926`）它有 4 个预存失败（`TestPackageShape`、`TestEveryPackageHasDocGo`、`TestPackagesStayUnderThirtyProductionFiles`、`TestTestFilesCorrespondToProductionFiles`），另一会话的 447 已在 `4477e41a` 修掉它们，此刻的基线应为 `ok`；若仍有失败，记下用例名，后面比对用。
3. 前端基线（新 worktree 正是能复现 F 的环境）：

   ```bash
   cd frontend && pnpm install --frozen-lockfile && pnpm typecheck
   for n in 1 2 3; do pnpm test > "$LOG/frontend-baseline-$n.txt" 2>&1; echo "run $n exit=$?"; grep -c 'EnvironmentTeardownError' "$LOG/frontend-baseline-$n.txt"; done
   ```

   三个退出码与 `Errors` 行记进实施记录。复现与否都继续（F 是偶发：2026-12-06 同一代码三遍是 1、1、0）。

**检查**：Drift check 全过；基线结果已记录。Go 七包在 dev 上是绿的（评审方实测 `pkg/run` 48s、`pkg/config`、`pkg/turn`、`pkg/process` 231s 全 `ok`；`pkg/llm`、`pkg/gateway`、`pkg/tui` 见 444/445 的评审记录）。基线里出现别的红灯：记录后继续，但后面任何一步新增失败都是 STOP。

### Step 1：`pkg/llm`：命中的定义与运行时规则

**先写红测试**（`pkg/llm/catalog_test.go`）：

- `TestModelOverrideEffortsAndReasoningOff`（`:654-663`）改名 `TestModelOverrideCatalogHitKeepsTheCatalogsLevels`。命中 `anthropic/claude-sonnet-5`（目录 `[low high]`）行 `{Efforts: []string{"medium"}, ReasoningOff: &off}`：期望从 `[none low high]` 改成 `[low high]`，known 为真。
- 新增 `TestModelOverrideCatalogOffSwitchIsTheCatalogs`（单独一个测试：`installCatalogForOverrideTest` 会清空上一次的覆盖值，`:581`，对照不能塞进上一个测试）：目录条目照 `:676-679` 的 `custom/qwen4-max-preview`（`[none low high xhigh]`），行 `ReasoningOff` 为假，期望是目录的 `[none low high xhigh]`（行的「否」压不过目录的 `none`，与 445 终端评审裁决同一条）。这一条修复前就是绿的，不是红测试：`applyModelOverride` 的第二个分支只在 `ReasoningOff` 为真时前置 `none`，行里的「否」从来不把目录的 `none` 滤掉（执行者 2026-12-06 实测修复前 PASS）。它钉的是本步改完之后不能变的既有行为。
- `TestModelOverrideGapFillerLevelsStillFillIn`（`:693-714`）改名 `TestModelOverrideLevelsFillInOnlyWhereTheCatalogIsSilent`：`custom/brand-new-model`（未命中）照旧期望行的 `[low xhigh]`、known 为真；`acme/toggle-reasoner`（命中、`reasoning_options: []`）期望改成 `nil`、known 为真；内联目录里再加一条 `"acme/quiet-model": {"id":"acme/quiet-model","limit":{"context":1000,"output":100},"reasoning":true}`（命中、没有 `reasoning_options` 字段），行 `{Efforts: []string{"low","high"}}`，期望 `nil`、known 为假（运行时对命中行不再读行的档位，目录自己也没说，表单会给这种模型出手选框）。表格加一列 `wantKnown`。注意别拿 `overrideTestCatalog` 的 `openai/gpt-4o`（`:586`）当「没有 `reasoning_options`」的例子：它有，值是 `[low medium high]`。
- 新增 `TestBuiltinTableModelIsNotACatalogHit`：`installCatalogForOverrideTest(t, overrideTestCatalog)`；`SetBuiltinModels("acme", []Model{{ID: "plan-model", ContextWindow: 1000, DefaultMaxTokens: 100}})` 加 `t.Cleanup(func() { SetBuiltinModels("acme", nil) })`。断言：`LookupCatalog("acme", "plan-model")` 命中、`hit.BuiltinTable` 为真、`hit.CatalogHit()` 为假、`hit.CatalogID == "plan-model"`；对照 `LookupCatalog("openai", "gpt-4o")` 的 `CatalogHit()` 为真、`BuiltinTable` 为假；装 `SetModelOverrides(map[string]ModelOverride{"row-plan": {Efforts: []string{"low", "high"}}}, map[string]string{"row-plan": "acme/plan-model"})` 后 `ReasoningEffortsRow("row-plan", "acme", "plan-model")` 回 `[low high]`、known 为真。

跑 `go test -tags fts5 ./pkg/llm -run 'TestModelOverride|TestBuiltinTable' -count=1`：改期望的两条此时编译不过（`BuiltinTable`、`CatalogHit` 还不存在）。为了让「红」是行为上的红，第一步先只加字段与方法、不改 `LookupCatalog` 与 `applyModelOverride`，跑一次：两条改期望的用例（`TestModelOverrideCatalogHitKeepsTheCatalogsLevels`、`TestModelOverrideLevelsFillInOnlyWhereTheCatalogIsSilent`）与 `TestBuiltinTableModelIsNotACatalogHit` 的 `CatalogHit()` 断言红（回的还是行的档位、`[none …]`，内置表命中没有标记）；`TestModelOverrideCatalogOffSwitchIsTheCatalogs` 此时是绿的（见上）。红的原因不是这句就 STOP。

**再改代码**（`pkg/llm/catalog.go`）：

1. `Hit` 在 `ReasoningKnown` 之后加字段，并加方法：

   ```go
   // BuiltinTable marks an answer that came from the built-in model table
   // (SetBuiltinModels: volcengine, byteplus), not from models.json. The table
   // is capability data for providers the file has no rows for; it is not the
   // catalog, and nothing serializes it.
   BuiltinTable bool `json:"-"`
   ```

   ```go
   // CatalogHit reports that models.json describes this model. Its thinking
   // levels are then the catalog's alone, whatever a configured row stored
   // (owner 2026-12-05); a model only the built-in table knows, or no entry at
   // all, takes its levels from the row.
   func (h Hit) CatalogHit() bool { return h.CatalogID != "" && !h.BuiltinTable }
   ```

2. `LookupCatalog` 的内置表分支：`hit, ok = hitFromModel(m), true` 之后加 `hit.BuiltinTable = true`。
3. `applyModelOverride`：在 `switch {` 之前（`:916`）加

   ```go
   // A model models.json describes offers its levels alone, whatever the row
   // stored (owner 2026-12-05). The row's own levels and off switch answer a
   // login-backed provider and a model the catalog does not describe; on a
   // catalog hit they used to come back as a level the form no longer shows,
   // or a 「关闭」 the catalog never declared.
   if hit.CatalogHit() && !LoginBackedProvider(provider) {
       override.Efforts, override.ReasoningOff = nil, nil
   }
   ```

   第二个分支里的注释（`:924-931`）改成只说剩下的两种情况：订阅行（owner 2026-11-10）与目录未命中的行（owner 2026-12-05），并写明命中的行到不了这个分支。三处还写着旧规则的注释同改：`ModelOverride.Efforts`（`:791-794`）「replaces the levels a model offers when non-nil」补上「当目录没有描述这个模型，或服务商是订阅行时」；`ReasoningEffortsRow`（`:1002-1004`）「its own levels win over the catalog's」改成「行的档位只回答目录未命中的模型和订阅行，命中时是目录的」；`ReasoningEffortsWithOverride`（`:1013-1021`）里「the row's own levels only fill a gap the catalog leaves」改成「目录未命中才读行的」。其余代码不动（`len(levels) == 0 || LoginBackedProvider(provider)` 留着无害）。

**检查**：

```bash
gofmt -l pkg/llm                                   # 空
go test -tags fts5 ./pkg/llm -count=1 > "$LOG/step1-llm.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/turn -run 'TestModelReasoningEfforts|TestSetupReasoningEfforts|TestRegister' -count=1
```

`pkg/llm` 全包必须 `ok`。只有钉着被退役规则本身的断言可以改期望（上面点名的那两条）；`pkg/llm` 里若有用 `reflect.DeepEqual` 拿 `Hit{…}` 字面量比对内置表命中的用例因新字段变红，给字面量补 `BuiltinTable: true`（这是新字段的正当期望）。出现其他类型的红灯即 STOP。

### Step 2：`pkg/config`：命中行的默认档位

**先写红测试**（`pkg/config/llm_models_test.go`，放在 `TestConfiguredLLMsAppliesTheRowsOwnCaps` 之后）：`TestProviderFromModelRowDropsADefaultTheCatalogDoesNotOffer`。用 `llm.Parse` 装一个小目录并 `llm.SetGlobalCatalogForTest`，`t.Cleanup` 里照 `agent_llm_test.go:11-18` 的 `TestMain` 把仓库目录装回去：

```go
// zhipuai/toggle-model: reasoning_options [{"type":"toggle"}]
// zhipuai/level-model: reasoning_options [{"type":"effort","values":["low","high","max"]}]
// openai/plain-model: 没有 reasoning_options
```

| 用例 | 行 | 期望请求里的 effort |
|---|---|---|
| 命中但目录没有离散档位 | `zhipuai/toggle-model`，`DefaultEffort:"high"` | `""` |
| 命中但目录没说推理 | `openai/plain-model`，`DefaultEffort:"medium"` | `""` |
| 命中且目录列了这一档 | `zhipuai/level-model`，`DefaultEffort:"Max"` | `"max"` |
| 命中但目录没列这一档 | `zhipuai/level-model`，`DefaultEffort:"medium"` | `""` |
| 未命中 | `acme/vendor-model`，`DefaultEffort:"high"` | `"high"` |
| 内置表 | `SetBuiltinModels("acme", []llm.Model{{ID: "plan-model"}})`（`t.Cleanup` 置空）下 `acme/plan-model` | `"high"` |
| 命中、目录列了这一档，但行里把「支持思考模式」关了 | `zhipuai/level-model`，`Reasoning: &no`，`DefaultEffort:"high"` | `""` |

每一行都断言 `ProviderFromModelRow(row).Params` 经 `ReasoningEffort` 的值，前五行此时红（回的是行里的档位）。最后一行是同族缺陷：运行时对 `CanReason` 为假的行不给任何档位（`applyModelOverride` 第一个分支，`:918-920`），请求里却还带着行里的默认档位。

**再改代码**（`pkg/config/llm_models.go`）：import 加 `"slices"` 与 `"github.com/forebrain-harness/forebrain-harness/pkg/llm"`，标准库一组、本仓一组（`pkg/architecture` 的 `TestImportsAreGroupedStdlibFirst`、`TestNoDuplicateImportsWithinAFile` 盯着分组）；`:384-389` 改成

```go
// The row's own default effort wins only when the params do not already
// name one: an explicit reasoning.effort is a concrete choice for this
// entry, and a row-level default is what fills its absence. A model
// models.json describes offers the levels the catalog lists alone (owner
// 2026-12-05): a stored default the catalog does not list for it is left
// over from a hand-ticked list that rule retired, and is not sent.
if effort := strings.TrimSpace(row.Caps.DefaultEffort); effort != "" && ReasoningEffort(out.Params) == "" &&
	rowDefaultEffortApplies(provider, model, row, effort) {
	out.Params = WithReasoningEffort(out.Params, effort)
}
```

并加

```go
// rowDefaultEffortApplies reports whether a row's stored default effort is a
// level its model offers. The catalog decides for a model it describes; a row
// it does not describe, a sign-in-backed provider's row and a model only the
// built-in model table knows keep the user's assertion (owner 2026-11-19). A row
// that turned thinking off offers no level at all, whatever the catalog lists:
// the runtime sends none for it.
func rowDefaultEffortApplies(provider, model string, row LLMModelConfig, effort string) bool {
	if row.Caps.Reasoning != nil && !*row.Caps.Reasoning {
		return false
	}
	hit, ok := llm.LookupCatalogFor(provider, model, llm.JoinProviderModel(row.CatalogProvider, model))
	if !ok || !hit.CatalogHit() || llm.LoginBackedProvider(provider) {
		return true
	}
	levels, known := hit.ReasoningEfforts()
	return known && slices.Contains(levels, strings.ToLower(strings.TrimSpace(effort)))
}
```

`provider`、`model` 用函数开头 `NormalizeLLMModelIdentity` 归一后的值（`:366-367`）。`agents.subagent_models` 里每个子代理自己写的 `reasoning_effort`（`ownModelChoice`，`:289-291`）是明确选择，不动。

`pkg/config` 的生产代码从此 import `pkg/llm`。`pkg/state/config_store.go:506-513` 的注释写着相反的前提（「pkg/config's production files do not import pkg/llm and must not start to (the package graph pins that)」），把这一句改成事实：`ModelOverrideFromCaps` 留在 pkg/state，是因为它同时要读 pkg/config 的行与 pkg/llm 的覆盖类型；pkg/config 的生产代码自本计划起 import pkg/llm（Layer 1 依赖 Layer 0，`packageLayer` 允许）。`pkg/turn/models.go:196-201`（`ModelReasoningEffortsRow` 的注释「the row's own levels win over the catalog's」）同样改成「行的档位只回答目录未命中的模型和订阅行」。两处都只改注释，没有测试钉着旧句子（`TestGraphFixture` 只校验夹具形状）。

**检查**：

```bash
gofmt -l pkg/config pkg/state pkg/turn               # 空
go test -tags fts5 ./pkg/config -count=1 > "$LOG/step2-config.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/architecture -run 'TestLayerCeiling|TestFanOutOnlyShrinks|TestLowerLayersDoNotImportSurfaces|TestImportsAreGroupedStdlibFirst|TestNoDuplicateImportsWithinAFile|TestGraphFixture' -count=1
go test -tags fts5 ./pkg/turn ./pkg/run -count=1 > "$LOG/step2-turn-run.txt" 2>&1; echo $?
```

三条都 `ok`（`TestConfiguredLLMsAppliesTheRowsOwnCaps` 用的 `zhipuai/glm-5.3` 目录列了 `high`，期望不变）。`pkg/run` 与 `pkg/turn` 是 `ProviderFromModelRow` 与 `ReasoningEffortsRow` 的调用方，评审方带着 Step 1、Step 2 的改动用 `go test -overlay` 跑过这两包，全绿。

### Step 3：`pkg/gateway`：读路径

**先写红测试**（`pkg/gateway/models_api_test.go`）：

1. `TestLLMModelCapsReportOnlyWhatTheClientCanSend` 的子测「a toggle-only model is unknown, and the person may pick the levels」（`:587-604`）改名「a toggle-only model is unknown; the row's levels are stored but a catalog hit reports the catalog's answer」。PUT 仍断言 200；之后断言改成：`llmModelCapsOf(t, row["catalog_caps"]).Efforts` 为空、`row["efforts_known"]` 为假、`llmModelCapsOf(t, row["caps"]).Efforts` 等于 `["high","low"]`（按 owner 2026-11-19 原样入库）。此刻第一、二条红（回的是 `[low high]`）。
2. 同一测试里加子测「a catalog hit's stored levels do not reach the form」：对上面这一行 `GET /api/llm-models/catalog-caps?id=<id>&provider=openai&model=gateway-toggle-model&base_url=https://api.openai.com/v1`，断言 `body.Efforts` 为空、`body.CatalogID == "openai/gateway-toggle-model"`、`body.EffortsKnown` 为假。
3. 新增 `TestLLMModelCapsBuiltinTableIsNotTheCatalog`：`useGatewayCatalog(t, "{}")` 或沿用默认目录；`llm.SetBuiltinModels("volcengine", []llm.Model{{ID: "doubao-seed-2.1-pro", Provider: "volcengine", ContextWindow: 256000, DefaultMaxTokens: 256000}})` 加 `t.Cleanup` 置空。断言：
   - `GET /api/llm-models/catalog-caps?provider=volcengine&model=doubao-seed-2.1-pro&base_url=https://ark.cn-beijing.volces.com/api/v3&api_path=/chat/completions`：`CatalogID` 为空、`Reasoning` 为 nil、`*ContextWindow == 256000`、`EffortsKnown` 为假。
   - 建行 `{"provider":"volcengine","model":"doubao-seed-2.1-pro","base_url":"https://ark.cn-beijing.volces.com/api/v3","api_key":"sk-ark","caps":{"efforts":["low","high"],"reasoning_off":true}}`（用 `createModel`）后：行 JSON 的 `catalog_id` 为空、`catalog_caps.efforts == ["low","high"]`；`catalog-caps?id=<id>` 的 `Efforts == ["low","high"]`、`CatalogID` 为空。

   此刻红：`catalog_id` 回 `doubao-seed-2.1-pro`、`reasoning` 回 false。
4. 另有一条既有测试钉着即将退役的行为，随本步一起改：`TestLLMModelsAPICatalogCaps`（`:455-481`）用内置表夹具断言 `require.True(t, *body.Reasoning)`（`:475`）。改代码后它不是普通红灯，是 nil 解引用 panic（整包 `FAIL`）。把它改成 `require.Nil(t, body.Reasoning, "the built-in table says nothing about reasoning")`；其余断言（窗口、输出、图片、`Efforts`、`EffortsKnown`、`EffortsSource`）不变：档位仍由实时来源 `models.dev` 回答。

**再改代码**（`pkg/gateway/models_api.go`）：

1. `llmModelCatalogCaps`（`:357-358`、`:379`）：

   ```go
   images, reasoning := hit.SupportsImage, hit.CanReason
   caps := llmModelCaps{Images: &images}
   // The built-in model table is not the catalog (llm.Hit.CatalogHit): it
   // knows windows and modalities and says nothing about reasoning, so the
   // form's own default stands, as it does for a name nothing describes.
   catalogID := ""
   if hit.CatalogHit() {
       caps.Reasoning = &reasoning
       catalogID = hit.CatalogID
   }
   …
   return caps, catalogID
   ```

   函数注释末句改成「The second result names the models.json entry the answer came from, "" for a model the file does not describe and for one only the built-in model table knows.」
2. `llmModelRowOf`（`:544`）：条件改成 `if !out.EffortsKnown && out.CatalogID == "" && row.CapEfforts != nil {`，上方注释补一句：目录命中的行不属于这种行，它的档位只认目录，行里存的既不上报也不发送（owner 2026-12-05）。
3. `handleLLMModelCatalogCaps`（`:1088`）：`if !body.EffortsKnown && body.CatalogID == "" && stored != nil && stored.CapEfforts != nil {`。
4. 注释：`llmModelRow.EffortsKnown`（`:119-123`）改成「EffortsKnown reports that a source listed this model's thinking levels. A row's own caps are stored as asked (owner 2026-11-19); on a model models.json describes they are neither reported here nor read at runtime (owner 2026-12-05).」；`llmModelCapsBody.CatalogID`（`:203-205`）括号里补「and for a model only the built-in model table knows」；`handleLLMModelCatalogCaps` 里「A row no source lists but which declares its own levels answers from that declaration」（`:1085-1087`）开头补「A model the catalog does not describe, which」。

**检查**：

```bash
gofmt -l pkg/gateway
go test -tags fts5 ./pkg/gateway -run 'TestLLMModelCaps|TestLLMModelsAPI' -count=1 > "$LOG/step3-gateway.txt" 2>&1; echo $?
```

`:1142` 的「a row no source lists answers from its own declaration」用的是未命中模型，期望不变。`pkg/gateway` 三包联跑偶发一次 `unlinkat: directory not empty` 是登记在案的 macOS 临时目录清理偶发，单包重跑转绿不算失败。

### Step 4：`pkg/tui`：三处判定与 review 文案

**先写红测试**（`pkg/tui/setup_test.go`）：

1. `TestCustomModelReviewNamesTheOffSwitchAlone`：照 `:2067` 的 `TestCustomModelLevelsPageLeadsWithNoneAndSavesTheOffSwitch` 写，只把 `multiSelects` 改成 `[][]int{{0}}`。断言 `selector.reviewFacts[0]` 里 `Supported thinking levels` 为 `"none"`、`opts.CapReasoningOff` 为真、`opts.CapEfforts` 为空切片。此刻红（回 `", none"`）。
2. `TestEffortLevelsForBuiltinTableModelReadsTheRow`：照 `TestConnectDefaultEffortOffSplit`（`:5087` 起）里 `seedEffortRow` 与 `apiKeyEffortSetup` 的写法。`llm.SetBuiltinModels("volcengine", []llm.Model{{ID: "doubao-seed-2.1-pro"}})` 加 `t.Cleanup` 置空；种一行 `Provider:"volcengine", Model:"doubao-seed-2.1-pro"`、`CapEfforts` 为 `[low high]`。断言 `setup.effortLevelsFor(target, row, true)` 的 `Levels` 为 `[low high]`；对照：同一行数据换成一个目录命中但无档位的模型（`openai/quiet-model`，夹具已有）时 `empty()` 为真。此刻第一段红。
3. 共享夹具补 `id`（随本步一起改，否则下面第 1 项改完就红）：`useSetupTestCatalog`（`:270-290`）的六个条目都没写 `"id"`，而 `hitFromModel` 给命中的 `CatalogID` 就是 `m.ID`，为空。Step 1 之后 `CatalogHit()` 对它们为假，`TestCustomModelKnownLevelsSkipTheQuestion`（`:1919`）会把命中模型又问一遍档位页。给六个条目各补 `"id": "<条目键>"`（`anthropic/claude-sonnet-4-6`、`anthropic/claude-haiku-lite`、`alibaba/qwen3.5-plus`、`google/gemini-3.1-pro-preview`、`minimax/MiniMax-M2.7`、`openai/gpt-5.5`），并在夹具注释里写明规则：条目不带 `id` 不算命中，Web 表单一直如此（`catalog_id` 为空即未命中），出厂目录 889 条都带 `id`。其他用例若因自己夹具的条目缺 `id` 转红，同样补 `id`，用例名记进实施记录。

**再改代码**（`pkg/tui/setup.go`）：

1. 三处判定改用同一个定义：`:808` 改 `if hit, ok := llm.LookupCatalog(s.catalogLookupProvider(), s.model); ok && hit.CatalogHit() {`；`:1323-1324` 改 `hit, ok := …` 与 `return !ok || !hit.CatalogHit()`；`:2598` 改 `catalogHit = hit.CatalogHit()`。`effortLevelsFor` 上方注释里「the same rule the runtime override follows」保留（Step 1 之后它是真的）。
2. `thinkingLabel`：

   ```go
   // thinkingLabel is the levels a custom model was told to support, as the review
   // lists them. The off switch is named apart from them because it is not one of
   // them: a model that can turn thinking off says so after the levels, and
   // alone when there are none.
   func thinkingLabel(efforts []string, off bool) string {
       parts := append([]string(nil), efforts...)
       if off {
           parts = append(parts, turn.EffortEnglishLabel("none"))
       }
       if len(parts) == 0 {
           return "Not set"
       }
       return strings.Join(parts, ", ")
   }
   ```

**检查**：

```bash
gofmt -l pkg/tui
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
go test -tags fts5 ./pkg/tui -run 'TestCustomModel|TestConnectDefaultEffort|TestConfigureEffortPage|TestEffortLevels|TestInputsPage|TestOnboard' -count=1 > "$LOG/step4-tui-focus.txt" 2>&1; echo $?
```

聚焦全过。`:1853` 的 `"medium, high"`、`:1896-1897` 的 `"Not set"` 期望不变。

### Step 5：`ModelFormDrawer.vue`：回填与下拉

**先写红测试**：

- `frontend/src/components/models/ModelFormDrawer.test.ts`
  1. 新增「editing a stored row keeps 关闭 ticked, offers it first, and saves it back」：`llmModelCatalogCaps` 答 `{ effortsKnown: false, efforts: ['low', 'high'] }`（网关对已存行的真实答案）；行 `row({ caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' }, catalogCaps: { efforts: ['low', 'high'] } })`。挂上并 `flushPromises()` 后断言 `[data-effort="none"]` 已勾选、`ModelCapsFields` 的 `options` 为 `['none', 'low', 'high']`、`draftEfforts` 同；`settleCaps()` 后再断言一次 `options`；点 `models-save`，断言请求体 `caps` 为 `{ efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' }`。此刻红：没勾、选项是 `["low","high"]`、请求体是 `{"efforts":["low","high"],"defaultEffort":"high"}`。
  2. 新增「ticking a box on a stored row adds the level to the dropdown」：同上的行（不点保存），点 `[data-effort="medium"]` 后 `options` 为 `['none', 'low', 'medium', 'high']`（行里 `reasoningOff` 为真，「关闭」已排在第一项）。此刻红（选项不变）。
  3. 既有用例的夹具改成网关能存的真实形状（`efforts` 里从不带 `none`）：`:449-473`「un-ticking 关闭…」的行改 `caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' }`，断言不变；`:489-502`「a model the catalog does not know saves…」的行改 `caps: { efforts: ['low'], reasoningOff: true }`，断言不变。
  4. `:680-704`「a row no source lists offers the levels it declares, trimmed」改名「a stored row's dropdown follows its boxes, as a new row's does」。这一行原本在 Anthropic Messages 线路上（`apiPath: '/v1/messages'`，存量 `['minimal','low']`），而本计划不按协议裁剪下拉（那是 449），所以把行改到 OpenAI 线路：`apiPath: '/chat/completions'`，mock 答案与 `catalogCaps` 的 `efforts` 都是 `['minimal', 'low']`，`options` 的期望从 `['low']` 改成 `['minimal', 'low']`，`draftEfforts` 不变。不要在 Messages 线路上钉「极低」进下拉：那是 311 明确不要的状态。
- `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`：加一条页面外观的同款用例（照上面第 1 条，用 `mountPage`，只断言 `[data-effort="none"]` 已勾选与保存体）。此刻红。

**再改代码**（`frontend/src/components/models/ModelFormDrawer.vue`）：

1. `:1249` 回填：

   ```ts
   // 「关闭」 is stored as the off switch, never as a level (the gateway refuses
   // none inside efforts), so the stored switch ticks the first box.
   efforts: [...(row.caps.reasoningOff ? ['none'] : []), ...(row.caps.efforts ?? [])],
   ```

2. `:813-819` 去掉 `|| sourceEfforts.value.length`，注释照实改写：

   ```ts
   /** The dropdown's own options: the levels this model can be given. A model the
    *  catalog knows, or one a source lists levels for, offers that list as it
    *  stands — a hit that names no levels names none — whatever the row stored; a
    *  model nothing lists offers the levels ticked by hand, 「关闭」 among them once
    *  it is ticked (owner 2026-12-05). The row's stored declaration only seeds the
    *  boxes when the drawer opens; after that the boxes are the answer. */
   const effortOptions = computed<string[]>(() => {
     const named = catalogHit.value || effortsKnown.value ? [...sourceEfforts.value] : [...draft.efforts]
     return (EFFORT_LEVELS as readonly string[]).filter((level) => named.includes(level))
   })
   ```

3. `frontend/src/lib/api.ts` 两处 `catalogId` 的注释（`:1436`、`:1470`）各补半句：内置表模型与未命中一样为空。

**检查**：

```bash
cd frontend && pnpm typecheck
pnpm test -- src/components/models/ModelFormDrawer.test.ts > "$LOG/step5-drawer.txt" 2>&1; echo $?
pnpm --filter @forebrain/vscode-webview test > "$LOG/step5-webview.txt" 2>&1; echo $?    # 在 frontend/ 下跑
```

三条新用例先红后绿，改夹具与改期望的四条绿；两面全绿。

### Step 6：factory 用完即注销

**先写红测试**（`pkg/llm/catalog_test.go`）：`TestUnregisterProviderFactory`，照 `:1121-1129` 快照并还原整张表；断言：注册 `plug-tmp` 后 `HasProviderFactory`、`LoginBackedProvider` 为真；`UnregisterProviderFactory("PLUG-TMP")` 后两者为假；再注销一次、注销没注册过的名字都不 panic。此刻编译不过（函数不存在），即红。

**再改代码**：

1. `pkg/llm/llm.go`，`RegisterProviderFactory` 之后加：

   ```go
   // UnregisterProviderFactory removes a provider's registered factory. A test
   // that installs one restores the registry with it, so a provider is
   // login-backed only for the test that says so; an unknown provider is a no-op.
   func UnregisterProviderFactory(provider string) {
       p := strings.ToLower(strings.TrimSpace(provider))
       providerFactoriesMu.Lock()
       delete(providerFactories, p)
       providerFactoriesMu.Unlock()
   }
   ```

2. `pkg/tui/setup_test.go:4324-4329` 的 `registerQoderCNLoginBacked` 末尾加 `t.Cleanup(func() { llm.UnregisterProviderFactory("qodercn") })`，相关注释里「不做清理」的说法删掉。
3. `pkg/turn/models_test.go:1175` 注册 `plug311` 的下一行加 `t.Cleanup(func() { llm.UnregisterProviderFactory("plug311") })`。

**检查**：

```bash
gofmt -l pkg/llm pkg/tui pkg/turn
go test -tags fts5 ./pkg/llm -run 'TestRegisterProviderFactory|TestUnregisterProviderFactory' -count=1
go test -tags fts5 ./pkg/turn -count=1
go test -tags fts5 ./pkg/tui -count=1 > "$LOG/step6-tui.txt" 2>&1; echo $?
```

`pkg/tui` 整包约 230 秒。若清理后有 `qodercn` 用例转红，说明它此前靠别的用例泄漏的注册才算订阅行：给这个用例显式调用 `registerQoderCNLoginBacked(t)`（自带清理），断言不改，并在实施记录里列出用例名。其他红灯即 STOP。

### Step 7：前端测试环境

1. 新建 `frontend/src/test-utils/setup.ts`：

   ```ts
   import { afterAll, vi } from 'vitest'

   // The Markdown renderer preloads its node components through dynamic imports
   // its mounted hook does not await (vue-stream-markdown's bootstrap). A test
   // file that mounts it can end before those imports resolve, and the import
   // then lands in a torn-down jsdom: vitest reports it as an unhandled
   // EnvironmentTeardownError and exits 1 with every test green. One hook per
   // test file waits for whatever is still in flight (plan 446).
   afterAll(() => vi.dynamicImportSettled())
   ```

2. `frontend/vite.config.ts` 的 `test` 块里，`environment` 之后加一行并带注释指向该文件：

   ```ts
   // src/test-utils/setup.ts: every test file waits out the dynamic imports it
   // left in flight before its environment is torn down.
   setupFiles: ['./src/test-utils/setup.ts'],
   ```

既有三处按文件写的 `afterAll(… vi.dynamicImportSettled() …)` 不动（它们还负责把语言复位）。

**检查**：

```bash
cd frontend && pnpm typecheck
for n in 1 2 3 4 5 6 7 8; do pnpm test > "$LOG/step7-frontend-$n.txt" 2>&1; echo "run $n exit=$?"; grep -cE 'EnvironmentTeardownError|^ +Errors ' "$LOG/step7-frontend-$n.txt"; done
```

八遍退出码都是 0，`EnvironmentTeardownError` 与 `Errors` 汇总行都是 0 次命中。为什么是八遍：F 是偶发（评审方三遍里中两遍），三遍全绿有约两成的概率是碰巧，八遍把这个概率压到 4% 以下。钩子机制本身评审方已在 vitest 4.1.4 上验证过（`setupFiles` 模块顶层的 `afterAll` 对每个测试文件各跑一次、在该文件测试之后，`…/446/probe-flake-setup.txt`），执行者不必重做。某一遍有 `Errors` 即 STOP 并把日志路径报上来（那是没被钩子等到的 import，或某个用例留了一个永不落地的 import）。

### Step 8：夹具文案

两份 `config-db-settings-preview.html` 的 `:659`：`none:'关闭思考 none'` 改 `none:'关闭 none'`，其余不动。

**检查**：`cd frontend && pnpm test -- src/lib/settingsSchema.test.ts` 绿；`diff` 两份文件仍只差第 526 行。

### Step 9：端到端（真网关、真浏览器）

`frontend/e2e/settings-models.spec.ts` 加一条用例，写法照本文件既有用例（`seedModel` `:45`、`rowOf` `:40`、打开编辑抽屉与 `:210-243` 相同）：

```ts
test('a catalog hit keeps the catalog’s levels whatever the row stores; a model nothing describes keeps its own, 关闭 first', …)
```

1. 种命中行 `{ provider: 'zhipuai', model: 'glm-5', base_url: 'https://open.bigmodel.cn/api/paas/v4', api_key: 'sk-e2e', caps: { efforts: ['low', 'high'], reasoning_off: true, default_effort: 'high' } }`（仓库目录里 `zhipuai/glm-5` 只有 toggle。用例开头先 `GET /api/llm-models/catalog-caps?provider=zhipuai&model=glm-5&base_url=https://open.bigmodel.cn/api/paas/v4`，`expect` 它的 `catalog_id` 非空、没有 `efforts`：断言不过说明目录变了，按 STOP 条件处理，不要改用例去迁就）。
2. 种未命中行 `{ provider: 'custom', model: 'e2e-vendor-model', base_url: 'https://llm.example.com', api_path: '/chat/completions', api_key: 'sk-e2e', caps: { efforts: ['low', 'high'], reasoning_off: true, default_effort: 'none' } }`。
3. `GET /api/llm-models/choices`（每行的形状是 `llmModelChoice`，`pkg/gateway/models_api.go:226-244`：`efforts` 是 `choice.ReasoningEfforts`，`default_effort` 是经 `ProviderFromModelRow` 投影后的请求参数里的档位）：命中行的 `efforts` 为空（null 或缺失）、`default_effort` 为空字符串；未命中行的 `efforts` 是 `['none', 'low', 'high']`（`reasoning_off` 为真，`none` 排第一）、`default_effort` 是 `none`。
4. 打开模型页，编辑未命中行：`[data-effort="none"]` 已勾选；不改任何东西点保存，再 `GET /api/llm-models`，这一行的 `caps.reasoning_off` 仍为真、`caps.default_effort` 仍是 `none`。

**检查**：

```bash
FOREBRAIN_E2E_SPEC=e2e/settings-models.spec.ts scripts/acceptance/web_e2e.sh > "$LOG/step9-e2e.txt" 2>&1; echo $?
```

`web e2e: PASS`，用例数比 444 记录的 7 多 1；跑完 8761 到 8763 端口没有残留监听。

### Step 10：整体验证

```bash
gofmt -l pkg/llm pkg/config pkg/gateway pkg/tui pkg/turn pkg/state         # 空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm ./pkg/config ./pkg/gateway ./pkg/tui ./pkg/turn ./pkg/state
go test -tags fts5 ./pkg/llm ./pkg/config ./pkg/turn ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/process -count=1 > "$LOG/go-final.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/architecture -count=1 > "$LOG/arch-final.txt" 2>&1; echo $?
scripts/package-graph.sh && git status --porcelain -- pkg/architecture/testdata/graph.json   # 第二条应列出 graph.json：包行数与 config→llm 这条新边
cd frontend && pnpm typecheck
cd ../editors/vscode/webview && npm run build
cd ../../.. && pnpm --filter @forebrain/vscode-webview typecheck && pnpm --filter @forebrain/vscode-webview test
GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node plans/422-layout-gate.cjs > "$LOG/gate.txt" 2>&1; echo $?
```

- Go 七包退出码 0。
- `pkg/architecture/testdata/graph.json` 被 `scripts/package-graph.sh` 改写是预期的（`pkg/config` 的 `fan_out` 从 0 变 1，几个包的 `loc` 变了）；它随本计划一起提交，不重新生成 CI 的「Verify package graph」会红。重新生成后它不再有未提交的改动。
- `pkg/architecture`：把失败用例名与 Step 0 的清单比对，不得多出一个，也不得出现指向本计划改动文件的新违规。
- 布局门禁的检查数与 444 记录的 204 相同，退出码 0（本计划不改布局）。
- 终端真机：按 `.forebrain/skills/run-forebrain` 在 tmux 里起隔离 home 的 TUI，走 `/connect` → Custom provider → 「Enter a request path」输 `/v1/run` → 模型名 `gpt-4o-vendor` → 档位页只勾 `none` → review。`capture-pane -p` 存会话 state 目录，`Supported thinking levels` 一行必须是 `none`。

### Step 11：收尾

- 在本计划末尾追加 `## Implementation Status`（含每个 Step 的结果、基线三遍与修后八遍的退出码、补过 `id` 的夹具与用例名、偏差）；`plans/README.md` 本计划行改为 DONE。提交按 Conventional Commits（`pkg/architecture/testdata/graph.json` 一起提交），不 push，不合并。

## Verification

- 每个缺陷都有一条先红后绿的测试，红的原因与 Current state 写的一致（见各 Step）。
- Go 七包 `gofmt`、`vet`、`test` 全过；`pkg/architecture` 不新增违规；`pkg/architecture/testdata/graph.json` 与代码一致。
- frontend：typecheck 过；新 worktree 里 `pnpm test` 八遍退出码 0、无 `Errors` 行。webview：build、typecheck、test 过。布局门禁一遍 204 checks。
- Web e2e 新用例在真网关、真浏览器里过：命中行只认目录的档位与默认档位，未命中行保留自己的（`none` 在首位），编辑抽屉回填「关闭」且原样保存不丢。
- 终端真机截图：review 的 `Supported thinking levels: none`。

## Done criteria

- [ ] 目录命中的非订阅行：运行时四个读者只认目录的档位与 off 开关；网关行 JSON 与 `/catalog-caps` 不再报行里的档位；默认档位不在目录档位里就不进请求参数，行里关了「支持思考模式」的也不进。订阅行与未命中行照旧读行的。
- [ ] 内置表模型不算目录命中：`/catalog-caps` 与行 JSON 不报 `catalog_id`、不断言 `reasoning`；已存的手选档位在表单下拉与运行时都生效；终端三处判定与运行时用 `Hit.CatalogHit`。
- [ ] Web 抽屉与 VS Code 设置页：编辑库里 `reasoning_off` 为真的存量行，「关闭」已勾选、排下拉第一项，原样保存后库里不变。
- [ ] 未命中行的默认档位下拉跟勾选框，编辑与新建一致。
- [ ] 终端 review 只勾「关闭」时显示 `none`。
- [ ] `llm.UnregisterProviderFactory` 存在；`qodercn`、`plug311` 两处注册有用完即注销；`pkg/tui`、`pkg/turn` 整包绿。
- [ ] frontend 有 `setupFiles` 钩子；新 worktree 里 `pnpm test` 八遍退出码 0、无 `Errors` 行。
- [ ] 两份夹具的 `:659` 是 `关闭 none`，其余不变。
- [ ] `scripts/package-graph.sh` 跑完后 `git status --porcelain -- pkg/architecture/testdata/graph.json` 为空（已随代码提交）。
- [ ] 只改 Files to change 列出的文件；`pkg/architecture` 失败集相对开工基线不新增。

## STOP conditions

- 数据卷可用低于 10 GiB；Drift check 不符。
- 任一新测试在修复前不红，或红的原因不是本计划写的那一个。
- 需要改 Files to change 之外的文件，或需要为通过测试去改网关写路径的校验、`ModelCapsFields.vue`、布局与文案。
- `pkg/llm`、`pkg/config`、`pkg/gateway`、`pkg/tui`、`pkg/turn`、`pkg/run`、`pkg/process` 出现本计划没有点名的红灯；`pkg/architecture` 出现指向本计划改动文件的新违规。
- Step 7 之后任一遍 `pnpm test` 仍有 `Errors` 行；Step 9 里 `zhipuai/glm-5` 在仓库目录里不再是「命中且无档位」。
- Step 3 里 `TestLLMModelsAPICatalogCaps` 之外的网关红灯；Step 4 之后 `pkg/tui` 里转红的用例不是「夹具条目缺 `id`」那一类。
- `pkg/architecture` 的失败集相对开工基线变化（447 已落，不应再变）：这不是错误，但要以当时的 dev 重新跑一次 Drift check 后再继续，锚点对不上的文件停下报告。

## Maintenance notes

- 「目录命中」只有一个定义：`llm.Hit.CatalogHit`（目录条目带 `id`，且不是内置表）。以后任何面要问「这个模型的档位谁说了算」，用它，不要再拿 `LookupCatalog` 的 `ok` 或 `catalog_id` 是否为空各写一遍。测试夹具里的目录条目要算命中，就必须带 `"id"`。
- 内置表模型从此在表单里按未命中处理：「支持思考模式」默认开（内置表不断言），档位靠手选或实时来源。给内置表补推理数据（`installBuiltinModelTables` 目前只映射窗口、输出上限、输入模态）是另一件事。
- 未命中行的下拉跟勾选框，暂不按协议裁剪手选档位（新建行一直如此，444 的既有行为）；网关上报给列表读者的行内声明仍按协议裁剪。按协议只列发得出的档位、目录 `toggle` 算「关闭」，由紧随其后的 449 收口。
- `pkg/config` 从此 import `pkg/llm`（Layer 1 依赖 Layer 0，图里是一条新边，所以 `graph.json` 必须随代码重新生成）。`ProviderFromModelRow` 里读全局目录，目录没装载时（`LookupCatalogFor` 未命中）默认档位照旧行的断言处理。
- `sourceEfforts` 在 `ModelCapsFields.vue` 里是没人用的 prop，本次不清理。
- 评审时要盯：Step 1 里被改期望的测试是否只改了钉着退役规则的那几条；Step 6 之后 `pkg/tui` 有没有用例靠显式注册才转绿（那说明它此前依赖泄漏）；Step 7 的八遍是否都在新 worktree 里跑。
- 没做、已报给 owner：`pkg/architecture` 的预存失败（另一会话在修）；两份夹具第 526 行的漂移；`plans/311-connect-prototype.html`、`WEB_REDESIGN_AND_GATEWAY_ACCESS/llm-models-preview.html`、`plan-handoff-preview.html` 里的「关闭思考」。

## Implementation Status

- **结论**：APPROVE（评审主会话 2026-12-07）。一轮修订：执行者按 STOP 条件停过一次，原因是计划文本的一处错误，不是代码问题（见偏差 1）。
- **执行者**：zhipuai/glm-5.3-flash（effort max），worktree `.worktrees/446-model-level-rule-followups`，分支 `446-model-level-rule-followups`，起点 `eb068bea`（dev 当时的 HEAD），提交 `fc25d111`（22 文件，+660／−109，含重新生成的 `pkg/architecture/testdata/graph.json`）。owner 2026-12-07 授权合并：评审方在主检出 `git merge --no-ff` 落 dev（合并提交 `6309b4ca`，与 dev `8a1dcf5f` 零冲突），合并后重跑 `scripts/package-graph.sh` 单独提交 `3a24a4f8`（dev 上 450 的两个提交改了 `pkg/state`、`pkg/run` 的行数）；在合并后的树上亲跑 gofmt 空、`pkg/architecture` ok、Go 七包 ok（证据 `…/446/review/merged-dev-go.txt`）；worktree `.worktrees/446-model-level-rule-followups` 与同名分支已删除。未 push。
- **每一步**：Step 0 到 Step 10 全部完成，检查全部通过；Step 11 的计划文件与 README 改动由评审方完成。
- **评审方亲跑（在 worktree 里）**：`gofmt` 空、`go vet` 六包过；`go test -tags fts5 -count=1` 七包全 `ok`（llm 170s、config 3.8s、turn 5.3s、run 47.7s、gateway 13.7s、tui 234s、process 239s）；`pkg/architecture` `ok`；`scripts/package-graph.sh` 之后 `git status --porcelain -- pkg/architecture/testdata/graph.json` 为空；frontend typecheck 0，`pnpm test` 204 文件／1753 测试全过、退出码 0、无 `Errors` 行；webview 12 文件／172 测试全过；`FOREBRAIN_E2E_SPEC=e2e/settings-models.spec.ts scripts/acceptance/web_e2e.sh` 8 passed、`web e2e: PASS`，8761 到 8763 无残留监听；布局门禁 204 checks passed、退出码 0。证据：`~/.forebrain/workspace/state/verify/cli-33546976-3e29-4048-842b-6dcc65fe916f/446/review/`。执行者侧证据在同目录的 `exec/` 与 `446-shots/terminal-review.txt`（第 30 行 `Supported thinking levels:  none`）。
- **红测试**：Step 1 三条、Step 2 四条子测、Step 3 三条、Step 4 两条、Step 5 四条、Step 6 编译失败，都按计划写的原因先红后绿；`pnpm test` 修后八遍退出码 0、无 `Errors`（基线三遍这一次全绿，偶发 F 没有复现）。
- **偏差**：
  1. 计划文本错误（已改正）：`TestModelOverrideCatalogOffSwitchIsTheCatalogs` 修复前就是绿的。`applyModelOverride` 只在 `ReasoningOff` 为真时前置 `none`，行里的「否」从不把目录的 `none` 滤掉，计划里「此刻红（回 `[low high xhigh]`）」不成立。评审裁定它是钉住既有行为的对照测试，保留不改；计划已按实改写。
  2. 新 worktree 里 `pkg/architecture` 的 `TestWebBuildLoadsNoExternalAsset` 要先有 `pkg/gateway/dist`：Step 0 先 `cd frontend && pnpm build`。两个计划的 Step 0 已补上这一行。
  3. 三个第三方下载脚本直连不通，带本机代理 `http://127.0.0.1:7897` 成功。
  4. e2e 新用例开发中修了两次用例自身的脚本问题（`/api/llm-models` 的回答是 `{models:[…]}` 且分页，取行时带 `page_size=100`），产品代码零改动。
  5. webview 默认 reporter 计 171 条、JSON reporter 计 172 条，是 vitest 的显示口径，全部通过、退出码 0。
  6. 执行者为终端真机在 worktree 里建了未跟踪的 `.claude/skills/run-forebrain/`（driver 的落点约定），没有进提交；合并不受影响。
- **没做**：无。Done criteria 逐条成立。
