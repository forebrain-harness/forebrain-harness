# 449：档位只列协议发得出的，目录 toggle 算「关闭」（原型稿先行，网关、Web/VS Code、终端跟上）

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **前置**：446 必须已经 DONE 并落在 dev。446 改过本计划要动的五个文件（`pkg/llm/catalog.go`、`pkg/turn/models.go`、`pkg/gateway/models_api.go`、`pkg/tui/setup.go`、`ModelFormDrawer.vue` 及它们的测试），所以本计划对这五个文件用内容锚点，不用哈希。
>
> **Drift check（开工第一步，在 worktree 里）**：
>
> ```bash
> git rev-parse --short=8 HEAD                                      # 记下来，写进实施记录
> git status --porcelain -- pkg frontend editors/vscode plans/434-vscode-add-model-redesign-prototype.html plans/440-model-catalog-snapshot.cjs plans/440-prototype-model-catalog-echo.test.cjs   # 必须为空
> rg -n 'func \(h Hit\) CatalogHit\(\) bool' pkg/llm/catalog.go       # 恰 1 处（446 已落）
> rg -n 'func UnregisterProviderFactory' pkg/llm/llm.go               # 恰 1 处（446 已落）
> rg -n 'setupFiles' frontend/vite.config.ts                          # 恰 1 处（446 已落）
> # 内容锚点：每一条打印的计数都是 1（`rg -c` 无命中时不打印、退出码 1，同样算不符）
> rg -c 'func effortsFromOptions\(options \[\]ReasoningOption, known bool\)' pkg/llm/catalog.go
> rg -c 'if anthropic.AcceptsEffort\(level\) \{' pkg/turn/models.go
> rg -c 'if anthropic.AcceptsEffort\(level\) \{' pkg/run/subagent.go     # pkg/run 里那份镜像，也是 1 处
> rg -c 'type llmModelCapsBody struct' pkg/gateway/models_api.go
> rg -c '\(\) => \[draft.provider, draft.model, draft.baseUrl, draft.catalogProvider\] as const' frontend/src/components/models/ModelFormDrawer.vue
> rg -c 'const effortOptions = computed<string\[\]>\(\(\) => \{' frontend/src/components/models/ModelFormDrawer.vue
> rg -c 'for i, level := range customThinkingLevels' pkg/tui/setup.go
> rg -c 'const pickableLevels = EFFORT_CHOICES' frontend/src/components/models/ModelCapsFields.vue
> rg -c 'export interface LlmModelCatalogCaps extends LlmModelCaps \{' frontend/src/lib/api.ts
> rg -c 'EFFORT_CHOICES\.forEach\(\(level\) => \{' plans/434-vscode-add-model-redesign-prototype.html
> rg -c 'effortOption \? \[\.\.\.new Set\(effortOption\.values \?\? \[\]\)\] : null' plans/440-model-catalog-snapshot.cjs
> # 446 不碰的文件：哈希前 12 位
> for f in pkg/llm/anthropic/agent_llm.go pkg/llm/opencode/endpoints.go frontend/src/components/models/ModelCapsFields.vue frontend/src/lib/effortLabel.ts plans/434-vscode-add-model-redesign-prototype.html plans/440-model-catalog-snapshot.cjs plans/440-prototype-model-catalog-echo.test.cjs; do printf '%s %s\n' "$(shasum -a 256 "$f" | cut -c1-12)" "$f"; done
> ```
>
> | 基线哈希前 12 位（dev `ae74023e`；447、446 落地后的 `3a24a4f8` 上已复核不变，内容锚点也逐一复核） | 文件 |
> |---|---|
> | `2c27f1435d58` | `pkg/llm/anthropic/agent_llm.go` |
> | `4f4a29b3bec7` | `pkg/llm/opencode/endpoints.go` |
> | `54263b180e7d` | `frontend/src/components/models/ModelCapsFields.vue` |
> | `8f3c97ab5cca` | `frontend/src/lib/effortLabel.ts` |
> | `67a8d19cf51f` | `plans/434-vscode-add-model-redesign-prototype.html` |
> | `96f9bd32f372` | `plans/440-model-catalog-snapshot.cjs` |
> | `794f80fb1352` | `plans/440-prototype-model-catalog-echo.test.cjs` |
>
> 任一条不符即 STOP（有人改过这些文件，先停下对齐）。`pkg/architecture/testdata/graph.json` 不进上表（随任何一个落 dev 的 Go 改动变化，本计划 Step 7 自己重新生成）。`plans/README.md` 与别的 `plans/*.md` 里有其他会话未提交的记录，不要动。再核对 Current state 的承重摘录：内容对不上即 STOP，只有行号漂移不算。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED（改的是运行时判断「哪些档位发得出」的入口与它在 pkg/run 的镜像，以及目录档位的读法；每一项先有红测试）
- **Depends on**: 446（DONE 后才能开工）
- **Category**: fix
- **Planned at**: dev `ae74023e`，2026-12-06
- **Status**: TODO

## Why this matters

owner 在 434 原型稿上看到未命中模型的勾选框里有该协议发不出的档位（「勾选框里为什么会出现发不出的档位？这个明显不合理」），追问后定下两条规则，都落在本计划。四处现状都在真实代码上核对过（dev `ae74023e`，只读）：

| # | 现象 | 证据 |
|---|---|---|
| 1 | 未命中模型的勾选框列全七档，不看协议 | 原型稿 `renderEffortBoxes` 画 `EFFORT_CHOICES`（`plans/434-vscode-add-model-redesign-prototype.html:929-932`）；生产 `pickableLevels = EFFORT_CHOICES`（`ModelCapsFields.vue:592`）；终端档位页用包级变量 `customThinkingLevels`（`pkg/tui/setup.go:1314`） |
| 2 | Messages 线路上「关闭」被当成发不出而剔掉 | `filterSendableEfforts` 对 Anthropic 客户端只留 `anthropic.AcceptsEffort` 认的值（`pkg/turn/models.go:249-258`），`none` 不在 `anthropicEffortLevels` 里（`pkg/llm/anthropic/agent_llm.go:110-116`）；`pkg/run/subagent.go:4886-4904` 的 `sendableEffortLevels` 是同一规则的第二份拷贝（`pkg/run` 不能 import `pkg/turn`，Layer 3 同层零边），`TestSendableEffortLevelsMatchThePickerSetup` 钉着两者相等。钉着旧规则的测试共 21 个，清单见 Step 2 |
| 3 | 目录的 `toggle` 从不变成「关闭」 | `effortsFromOptions` 只读 `effort` 型选项（`pkg/llm/catalog.go:135-156`）；网关只在档位含 `none` 时报 off 开关（`pkg/gateway/models_api.go:361-366`）。`assets/models.json` 889 条里 toggle 与 effort 并存的 31 条（anthropic 9、opencode 11、opencode-go 4、deepseek 3、alibaba 2、zhipuai 1、sarvam 1），anthropic 自家 30 条里 0 条把 `none` 写进 effort 值、11 条写 toggle；把 `none` 写进 effort 值的 47 条全是 OpenAI 线路的厂家 |
| 4 | 表单换协议后不重新问网关 | 能力查询的 watcher 源是 `[draft.provider, draft.model, draft.baseUrl, draft.catalogProvider]`（`ModelFormDrawer.vue:1206-1211`），没有 `draft.apiPath`，而请求带着它（`:1346-1349`）。直接调 `loadCaps()` 的只有换服务商（`:1161`）与回填（`:1256`）两处。添加模型时先出答案再换协议，答案还是旧协议的 |

承重事实（「关闭」是怎么发出去的）：Anthropic 客户端只在档位是 low、medium、high、xhigh、max 之一时写 `output_config.effort`（`pkg/llm/anthropic/agent_llm.go:88-91`、`:283-284`），其余什么都不写，而「不带思考参数」就是这个协议上的关闭。OpenAI 兼容客户端把 `{"reasoning":{"effort":"none"}}` 提成 `reasoning_effort:"none"` 原样发（`pkg/llm/openai/compat_llm.go:794-804`）。所以协议缺的只是「把 `none` 当 effort 值」这一种写法，第 2 行的剔除是把「不是合法 effort 值」错当成了「发不出关闭」。

## Owner 裁决（逐字）

- 2026-12-06：「勾选框里为什么会出现发不出的档位？这个明显不合理」。
- 2026-12-06：「如果已知该协议发得出的档位列表，就不需要用户手选档位了，手选档位的配置项可以隐藏掉，只有无法确认思考强度档位有哪些的情况下，才需要用户手选档位」。问答里选的是「A：未命中仍手选，但只列发得出的档位」：手选框只在「模型本身支持哪些档位无法确认」时出现（目录未命中且无实时来源，即现状），框里只列所选协议发得出的档位；目录或实时来源已给出档位时照旧不出手选框。
- 2026-12-06：「所有厂家的模型的Anthropic Messages协议都无法关闭思考模式吗？」答「不是」并出示上面的证据后，问答里选的是「算：本期一并映射」：目录同时写了 toggle 与 effort 档位的命中模型，档位列表前加「关闭」；只有 toggle 没有档位的维持 444 裁决（整组不显示）。已告知并接受的风险：OpenAI 线路的客户端把 `none` 原样发成 `reasoning_effort:"none"`，deepseek、alibaba、sarvam、zhipuai 那 7 条是否接受没有验证，与目录已写 `none` 的 47 条是同一类风险。
- 沿用（443 到 446）：「目录命中的模型档位完全按目录」；未命中「勾了才进下拉」；「目录未声明 none 时即表示不允许和不支持关闭思考」（toggle 自本计划起算声明）；行的档位「保存时按原样入库」（owner 2026-11-19）；「"关闭"全局显示为关闭」。

## Current state（摘录，行号为计划时，dev `ae74023e`；446 落地后行号会漂，内容锚点见 Drift check）

### 1. 目录档位的读法：`pkg/llm/catalog.go`

```go
// :120-125
// ReasoningEfforts returns the discrete thinking levels this entry's
// reasoning_options name, in file order, de-duplicated, and restricted to
// levels this build knows how to send. known is false when the entry carries
// no reasoning_options field at all; known with no levels means the model
// reasons with nothing to pick between (a toggle or a token budget).
// :135-156
func effortsFromOptions(options []ReasoningOption, known bool) ([]string, bool) {
	if !known {
		return nil, false
	}
	var out []string
	seen := make(map[string]bool, len(options))
	for _, option := range options {
		if !strings.EqualFold(strings.TrimSpace(option.Type), "effort") {
			continue
		}
		for _, value := range option.Values {
			level := strings.ToLower(strings.TrimSpace(value))
			if level == "" || !reasoningEffortLevels[level] || seen[level] {
				continue
			}
			seen[level] = true
			out = append(out, level)
		}
	}
	return out, true
}
```

`Parse` 把条目的 `reasoning_options` 原样拷进 `Model.ReasoningOptions`（`:284-286`），toggle 型选项在里面，只是没人读。四个运行时读者与网关都经 `Hit.ReasoningEfforts()`（`:131-133`）到这里；`applyModelOverride` 里订阅行的 `ReasoningOff` 分支会再前置一个 `none`（`:936`）。31 条 toggle 加档位的条目里 opencode 11 条、opencode-go 4 条是订阅服务商的模型，这一支对它们是走得通的。

### 2. 协议过滤：`pkg/turn/models.go` 与 `pkg/run/subagent.go`

```go
// pkg/turn/models.go :234-262
func filterSendableEfforts(provider, model, apiPath string, levels []string) []string {
	switch opencode.ClientProtocol(provider, model, apiPath) {
	case opencode.ProtocolGoogle:
		// The generateContent client carries no effort parameter.
		return nil
	case opencode.ProtocolAnthropic:
		out := make([]string, 0, len(levels))
		for _, level := range levels {
			if anthropic.AcceptsEffort(level) {
				out = append(out, level)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	// The OpenAI-compatible and Responses clients pass the parameter through,
	// so they send whatever the level list names.
	return append([]string(nil), levels...)
}
// :270
var effortLevelOrder = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
// pkg/run/subagent.go :4880-4904（镜像，分支与上面逐字相同）
// sendableEffortLevels mirrors turn.SetupReasoningEfforts: order the levels,
// then keep only what the client this row speaks can put on the wire …
func sendableEffortLevels(provider, model, apiPath string, levels []string) []string { … }
```

`opencode.ClientProtocol`（`pkg/llm/opencode/endpoints.go:165-184`）：`opencode`、`opencode-go` 两个订阅服务商按模型名表决定；注册了 factory 的服务商是 Chat Completions；服务商名是 `anthropic` 或 `minimax`、或路径以 `/messages` 结尾是 Anthropic；路径含 `/responses` 是 Responses；其余 Chat Completions。`anthropic.AcceptsEffort` 只认 `anthropicEffortLevels` 那五个值（`pkg/llm/anthropic/agent_llm.go:110-124`）。镜像的读者：子代理派发时的 `dispatchEffortRefused`（`pkg/run/subagent.go:5044-5045`）与 `list_usable_models`（`:596-603`）。

### 3. 网关：`pkg/gateway/models_api.go`

```go
// :197-206
type llmModelCapsBody struct {
	llmModelCaps
	EffortsKnown  bool   `json:"efforts_known"`
	EffortsSource string `json:"efforts_source,omitempty"`
	CatalogID string `json:"catalog_id,omitempty"`
}
// :1064-1068 handleLLMModelCatalogCaps（apiPath 来自 llmModelAPIPathOf）
body := llmModelCapsBody{}
apiPath := llmModelAPIPathOf(write, stored)
body.llmModelCaps, body.CatalogID = llmModelCatalogCaps(provider, model, llmModelCatalogProviderOf(write, stored), apiPath)
// :361-366 llmModelCatalogCaps
if slices.Contains(caps.Efforts, "none") {
	off := true
	caps.ReasoningOff = &off
}
```

`llmModelCatalogCaps` 已经把目录档位经 `llmSendableEfforts`（即 `turn.SetupReasoningEfforts`）按协议裁过，所以命中行的「关闭」在 Messages 线路上被第 2 节的规则剔掉。

### 4. 表单：`frontend/src/components/models`

```ts
// ModelFormDrawer.vue（446 落地后）
const effortOptions = computed<string[]>(() => {
  const named = catalogHit.value || effortsKnown.value ? [...sourceEfforts.value] : [...draft.efforts]
  return (EFFORT_LEVELS as readonly string[]).filter((level) => named.includes(level))
})
// :1206-1211
watch(
  () => [draft.provider, draft.model, draft.baseUrl, draft.catalogProvider] as const,
  () => { void loadCaps() },
)
// :1359-1364 答案落地
const { effortsKnown: known, effortsSource: _source, catalogId: matched, ...caps } = answer
catalogCaps.value = caps
catalogId.value = String(matched ?? '')
sourceEfforts.value = [...(caps.efforts ?? [])]
effortsKnown.value = known
// :874-885 已登记线路：地址命中某条线路时协议选择器置灰，watcher 把 draft.apiPath 写成该线路的路径
// ModelCapsFields.vue:592
const pickableLevels = EFFORT_CHOICES
// :41（页面版）、:212（抽屉版）两个模板都用它：
// <div v-if="!effortsKnown && !catalogHit && reasoningOn" …> <label v-for="level in pickableLevels" …>
```

`api.ts:1427-1437` 的 `LlmModelCatalogCaps` 只有 `effortsKnown`、`effortsSource`、`catalogId`。`ModelCapsFields` 只在 `ModelFormDrawer.vue` 的 `:235`（页面版）与 `:381`（抽屉版）两处挂载。VS Code 设置页直接挂 `ModelFormDrawer`（`editors/vscode/webview/src/components/settings/SettingsPages.vue:7`、`:65`），改抽屉两面都跟上。协议下拉（`ProtocolPicker.vue:186`）按 `PAGE_ORDER = ['/chat/completions', '/v1/messages', '/responses']` 排，`#model-protocol-1` 是 Anthropic Messages。抽屉版的默认档位是 reka 的 `Select`，选项展开后才渲染。

### 5. 终端：`pkg/tui/setup.go`

```go
// :1314
var customThinkingLevels = []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}
// :1329-1371 customThinkingLevels：协议页（:528）在档位页（:538）之前，此时 s.apiPath（:1233）与 s.choice.Provider（保存时写进行，:1399）都已定
items := make([]SelectItem, 0, len(customThinkingLevels))
for i, level := range customThinkingLevels { items = append(items, SelectItem{Label: turn.EffortEnglishLabel(level)}) … }
idxs, ok, err := multiSelectRichTabbed(…)
for _, idx := range idxs { … efforts = append(efforts, customThinkingLevels[idx]) }
```

`s.choice.Custom` 只由 `customChoice()`（`:895-902`）置真，此时行服务商恒为 `custom`；用户手输的「数据服务商」是 `s.catalogProvider`，不是行服务商。

### 6. 原型稿：`plans/434-vscode-add-model-redesign-prototype.html` 与快照脚本

```js
// :791-819
const EFFORT_LEVELS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
const EFFORT_CHOICES = EFFORT_LEVELS;
const effortsListed = () => Boolean(state.catalogModel) || Boolean(selectedProvider()?.efforts?.length);
const sourceEfforts = () => {
  const named = state.catalogModel ? (state.catalogModel[2] ?? [])
    : (selectedProvider()?.efforts?.length ? selectedProvider().efforts : state.ticked);
  return EFFORT_LEVELS.filter((level) => named.includes(level));
};
// :929-932
function renderEffortBoxes() { … EFFORT_CHOICES.forEach((level) => { … }); }
// :853-863 协议：非自定义服务是 <select id="protocol">（openai | anthropic | responses）；
// 自定义服务是 #protocol-input（三条路径或手输，PROTOCOLS :853-857）
const protocolValue = () => (isCustomProvider() ? $('protocol-input').value.trim() : $('protocol').value);
// :965-977 syncProtocol：地址命中已登记线路时直接写 select.value，不发 change 事件
```

快照脚本的元组是 `[输入模态, reasoning, effort 值或 null, 上下文, 输出]`，effort 值只取 `effort` 型选项（`plans/440-model-catalog-snapshot.cjs:74-79`），原型稿读 `state.catalogModel[2]`。协议切换处（`:1219-1232` 的 `chooseProtocol`、`:1489-1496` 的 input 与 change 监听、`:965-977` 的 `syncProtocol`）都不调 `syncEffortFields()`。顶层唯一的初始化调用是 `:1587` 的 `resetForm('empty')`，在上面这些声明之后。

## Approach

- **S1 「协议发得出哪些档位」只有一个出处**：`turn.SendableEfforts(provider, model, apiPath)`，就是 `filterSendableEfforts` 作用于全部七档。OpenAI Chat Completions 与 Responses 七档；Anthropic Messages 六档（`none` 加 low、medium、high、xhigh、max）；Google 线路 nil。`pkg/run` 的镜像 `sendableEffortLevels` 同改（它不能 import `pkg/turn`，靠 `TestSendableEffortLevelsMatchThePickerSetup` 钉住相等）。原型稿镜像同一张表。
- **S2 目录的 toggle 就是关闭开关**：条目同时有 toggle 与 effort 档位时，档位列表 `none` 排第一（31 条）；只有 toggle 的 68 条不变（known、无档位，444 裁决）。订阅行的实时回答经同一读法随之带 `none`。原型稿快照同改。
- **S3 Messages 客户端发得出「关闭」**：两处 Anthropic 分支都留下 `none`（发法是不带 effort 参数），只剔 `minimal`。命中行、未命中行、终端默认档位页、子代理派发都经这两处。
- **S4 未命中模型的勾选框只列发得出的**：网关在 `/catalog-caps` 的回答里带 `sendable_efforts`；勾选框 = 七档 ∩ 发得出，默认档位下拉 = 来源 ∩ 发得出；协议或服务商一变表单重新问；一个勾选不再发得出时随协议去掉。查询失败或未回时按七档画（现状），不阻塞保存；协议不带档位参数时整组不出。
- **S5 终端档位页只列发得出的**：问法、review、保存逻辑不变。

## Files to change

1. `plans/440-model-catalog-snapshot.cjs`、`plans/434-vscode-add-model-redesign-prototype.html`、`plans/440-prototype-model-catalog-echo.test.cjs`
2. `pkg/llm/catalog.go`、`pkg/llm/catalog_test.go`、`pkg/llm/assets_test.go`（只改断言）
3. `pkg/turn/models.go`、`pkg/turn/models_test.go`、`pkg/turn/model_test.go`（只改断言）
4. `pkg/run/subagent.go`、`pkg/run/subagent_test.go`
5. `pkg/llm/anthropic/agent_llm.go`（只改一段注释）
6. `pkg/gateway/models_api.go`、`pkg/gateway/models_api_test.go`、`pkg/gateway/api_extra_test.go`、`pkg/gateway/subagents_api_test.go`（两个 `_test` 都只改断言；`TestSubagentEffortMustBeOneItsModelRowCanSend` 在 `subagents_api_test.go` 里，Step 2 的表把它误记在 `models_api_test.go` 名下，执行者 2026-12-07 实测后在此更正）
7. `frontend/src/lib/api.ts`、`frontend/src/components/models/ModelFormDrawer.vue`、`ModelCapsFields.vue`、`ModelFormDrawer.test.ts`
8. `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`
9. `pkg/tui/setup.go`、`pkg/tui/setup_test.go`、`pkg/tui/config_panel_test.go`（只改断言）
10. `frontend/e2e/settings-models.spec.ts`
11. `pkg/architecture/testdata/graph.json`（Step 7 用 `scripts/package-graph.sh` 重新生成，不手改）
12. 本计划文件（执行后追加 Implementation Status）与 `plans/README.md` 的本计划行

带「只改断言」的四个测试文件只允许改 Step 2、Step 3 表里点名的那些用例的期望值与说旧规则的用例名、注释，别的用例一行不动。不在范围内：网关写路径的校验（`llmModelCapsValid` 仍只按词汇表收，行里的档位按 owner 2026-11-19 原样入库）；`minimal` 在 OpenAI 线路上是否真被某个模型接受（目录与用户的断言，不是协议的事）；只有 toggle 的 68 条；`ModelCapsFields.vue` 里没人用的 `sourceEfforts` prop；布局、文案与本地化键；旧原型稿。

## Tasks

### Step 0：基线

1. 磁盘先看一眼，再建 worktree `.worktrees/449-sendable-levels-toggle-off`（分支同名）。评审当天这台机器的数据卷只剩 1.5 GiB，新 worktree 的依赖安装与 Go 构建缓存跑不起来：

   ```bash
   df -h /System/Volumes/Data | tail -1        # Avail 低于 10Gi 即 STOP 并报告，不要自己清 Docker 或缓存
   export LOG="$HOME/.forebrain/workspace/state/verify/cli-33546976-3e29-4048-842b-6dcc65fe916f/449/exec"
   mkdir -p "$LOG"
   scripts/fetch-libtokenizers.sh && scripts/fetch-pdfium.sh && scripts/fetch-pdfium-fonts.sh
   ```

   新 worktree 里没有 gitignore 的下载物 `third_party/libtokenizers/`、`third_party/pdfium/`。下载脚本要联网；直连不通就带本机代理重试（`https_proxy=http://127.0.0.1:7897`）。仍失败：从主检出只读拷贝那两个目录，并记进实施记录。跑 Drift check。
2. 原型稿基线（要有桌面会话，用本机安装的 Chrome）：

   ```bash
   node plans/440-model-catalog-snapshot.cjs --check          # 通过，不写文件
   node plans/440-prototype-model-catalog-echo.test.cjs > "$LOG/proto-baseline.txt" 2>&1; echo $?
   grep -c ' $' plans/434-vscode-add-model-redesign-prototype.html   # 记下基线值
   ```

   期望 `PASS: 27 checks + 1 load smoke`、退出码 0。
3. Go 与前端基线：

   ```bash
   cd frontend && pnpm build && cd ..                   # 新 worktree 没有前端构建产物；pkg/architecture 的 TestWebBuildLoadsNoExternalAsset 读 pkg/gateway/dist
   export FOREBRAIN_HOME="$(mktemp -d)"
   export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
   go test -tags fts5 ./pkg/architecture -count=1 > "$LOG/arch-baseline.txt" 2>&1; echo $?   # 447 落地后应为 ok；失败就记下用例名
   cd frontend && pnpm install --frozen-lockfile && pnpm typecheck
   pnpm test > "$LOG/frontend-baseline.txt" 2>&1; echo $?     # 446 之后应为 0
   ```

**检查**：Drift check 全过；三条基线已记录。基线里出现别的红灯：记录后继续，但后面任何一步新增失败都是 STOP。

### Step 1：原型稿（先于生产代码，owner 2026-12-06：原型稿先行）

1. 快照脚本 `plans/440-model-catalog-snapshot.cjs:74-79`，`buildSnapshot` 里元组的第三格改成镜像运行时的读法：

   ```js
       const effortOption = (model.reasoning_options ?? []).find((option) => option && option.type === 'effort');
       // A toggle (reasons or does not) is the off switch: where the entry also
       // names levels, 「关闭」 leads them, the way the runtime reads it (plan 449).
       const toggle = (model.reasoning_options ?? []).some((option) => option && option.type === 'toggle');
       const tuple = [
         model.modalities?.input,
         model.reasoning,
         effortOption ? [...new Set([...(toggle ? ['none'] : []), ...(effortOption.values ?? [])])] : null,
         model.limit?.context,
         model.limit?.output ?? null,
       ];
   ```

   重新生成并核对：先把旧快照块留底（`sed -n '/<!-- model-catalog:start -->/,/<!-- model-catalog:end -->/p' plans/434-vscode-add-model-redesign-prototype.html > "$LOG/snapshot-before.txt"`），再 `node plans/440-model-catalog-snapshot.cjs`、`node plans/440-model-catalog-snapshot.cjs --check`。用一段一次性的 node 脚本比对前后快照（留底文件里的 JSON 与新块的 JSON）：恰好 31 条的第三格多了开头的 `none`，其余条目逐字节相同（评审方 2026-12-06 实测如此）。数目不是 31 即 STOP（目录被改过）。
2. 原型稿脚本（`plans/434-vscode-add-model-redesign-prototype.html`）：
   1. `protocolValue`（`:863`）之后加协议到档位的表与函数：

      ```js
        // What the client that sends this row's requests can put on the wire, decided
        // the way the runtime decides it (by the request path): the Messages client
        // carries 「关闭」 (sent as no effort parameter at all) and 低 to 致致, never
        // 「极低」; the two OpenAI clients carry every level.
        const SENDABLE_BY_PROTOCOL = {
          openai: EFFORT_LEVELS,
          responses: EFFORT_LEVELS,
          anthropic: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
        };
        function protocolSendable() {
          if (!isCustomProvider()) return SENDABLE_BY_PROTOCOL[$('protocol').value];
          const path = protocolValue().trim().replace(/\/+$/, '');
          return path.endsWith('/messages') ? SENDABLE_BY_PROTOCOL.anthropic : EFFORT_LEVELS;
        }
      ```

      自定义服务的「自定义协议」选项把协议名写进输入框，不以 `/messages` 结尾，落到 OpenAI 一档，与运行时一致（直接请求接口地址的行走 Chat Completions 客户端）。
   2. `sourceEfforts()`（`:806-811`）末行改成同时按协议裁剪（命中行经网关裁剪，未命中行经勾选框，原型稿两面都走这里）：

      ```js
          const sendable = protocolSendable();
          return EFFORT_LEVELS.filter((level) => named.includes(level) && sendable.includes(level));
      ```

      上方注释补一句：来源给的档位也只留这条协议发得出的。
   3. `syncEffortFields()`（`:894`）函数体最前面（读 `dropdownWasHidden` 之前）加：

      ```js
          // A level the protocol cannot send is not this model's answer: a tick that
          // stopped being sendable when the protocol changed goes with the protocol.
          const sendable = protocolSendable();
          if (state.ticked.some((level) => !sendable.includes(level))) {
            state.ticked = state.ticked.filter((level) => sendable.includes(level));
          }
      ```

   4. `renderEffortBoxes()`（`:932`）：`EFFORT_CHOICES.forEach` 改成 `protocolSendable().forEach`；勾选回调里重排 `state.ticked` 仍用 `EFFORT_CHOICES`（它只是顺序表）。
   5. 协议变化时重算，四处都要：`chooseProtocol`（`:1219-1232`）设完输入框的值之后、`closeProtocols(true)` 之前加 `syncEffortFields();`；`:1489` 的 input 监听里 `if (event.target.id === 'protocol-input') clearProtocolError();` 改成 `{ clearProtocolError(); syncEffortFields(); }`；`:1494` 的 change 监听里 `if (event.target.id === 'protocol') clearProtocolError();` 同样加 `syncEffortFields();`；`syncProtocol()`（`:965-977`）非自定义分支的末尾（写完 `select.value` 之后）加 `syncEffortFields();`，因为地址命中已登记线路时它直接写 `select.value`、不发 `change` 事件（漏了这一处，切到智谱的 Anthropic 线路后下拉还是 OpenAI 线路的档位，评审方探针 X5 复现过）。
3. 验收脚本 `plans/440-prototype-model-catalog-echo.test.cjs`，在最后一条 `W` 之后、`assert.deepEqual(errors, …)` 之前加五条（写法照 `W`，`row`、`readState`、`expectRow`、`log`、`frame` 都是现成的）：

   ```js
       await check('X1 a miss on the Messages line is offered only what that client sends: 关闭 then 低 to 致致, no 极低', async () => {
       await check('X2 a tick the protocol cannot send goes with the protocol', async () => {
       await check('X3 a catalog model with a toggle leads its levels with 关闭', async () => {
       await check('X4 a catalog hit is trimmed by its line too', async () => {
       await check('X5 a registered line that changes the protocol narrows the boxes with it', async () => {
   ```

   - X1：`row('custom', 'prototype-manual-levels')`，`page.locator('#protocol-input').fill('/v1/messages')`，`frame()` 后 `hidden.efforts` 为假，`boxes.map((box) => box.level)` 是 `['none', 'low', 'medium', 'high', 'xhigh', 'max']`，`boxes[0].label` 是 `关闭`，没有 `极低`；再 `fill('/chat/completions')`，七档回来。
   - X2：仍在自定义服务、`/chat/completions`、同一个未命中模型名：点 `minimal` 与 `low` 两个框，`options` 是 `['minimal', 'low']`；`fill('/v1/messages')` 后 `[data-effort="minimal"]` 不存在，`low` 仍勾选，`options` 是 `['low']`。
   - X3：`row('zhipuai', 'glm-5.2')`（目录 `zhipuai/glm-5.2` 是 toggle 加 `[high max]`）：`hidden.efforts` 为真、`hidden.default` 为假，`options` 是 `['none', 'high', 'max']`，首项文案 `关闭`，`selected` 是 `high`（离「中」最近的一档，437 的规则）。
   - X4：`row('custom', 'gpt-5', 'openai')`（第三个参数是数据服务商；目录 `openai/gpt-5` 是 `[minimal low medium high]`，没有 toggle）：`fill('/v1/messages')` 后 `hidden.efforts` 为真（命中不出手选框）、`options` 是 `['low', 'medium', 'high']`（`minimal` 被线路剔掉，没有 toggle 所以没有 `none`）；`fill('/chat/completions')` 后 `options` 是 `['minimal', 'low', 'medium', 'high']`。
   - X5：`row('zhipuai', 'prototype-manual-levels')`，把 `#base-url` 改成智谱的已登记 Anthropic 线路 `https://open.bigmodel.cn/api/anthropic`（`fill` 后 `frame()`）：`#protocol` 的值是 `anthropic` 且 `disabled`，`options` 是 `['low', 'medium', 'high']`；再改回 `https://open.bigmodel.cn/api/paas/v4`，`options` 是 `['minimal', 'low', 'medium', 'high']`。（计划初稿写的是「勾选框是 X1 的六档」，不对：原型稿里智谱这个服务商条目自带 provider 级 `efforts`，未命中模型的勾选框不出、下拉才是答案面，被线路裁掉的是下拉里的 `minimal`；执行者 2026-12-07 按实测更正，检查标题保持原文。）

**检查**：

```bash
node plans/440-model-catalog-snapshot.cjs --check          # 通过
node plans/440-prototype-model-catalog-echo.test.cjs > "$LOG/step1-proto.txt" 2>&1; echo $?
grep -c ' $' plans/434-vscode-add-model-redesign-prototype.html   # 不高于基线值
```

`PASS: 32 checks + 1 load smoke`、退出码 0，浏览器控制台与网络请求都是空数组（脚本自己断言）。评审方把 Step 1 的改动套在临时副本上按本节文字跑过，32 条全过。既有用例若有红的：只能是被 31 条快照改动波及、且断言的是「toggle 模型没有关闭」的用例，把期望加上开头的 `none`，用例名记进实施记录；别的原因即 STOP。

### Step 2：Go：目录的 toggle、两处 Messages 线路的「关闭」

**先写红测试**：

- `pkg/llm/catalog_test.go` 新增 `TestReasoningEffortsToggleIsTheOffSwitch`（放在 `TestReasoningEffortsMergesEffortsInOrder` 之后）：

  ```go
  func TestReasoningEffortsToggleIsTheOffSwitch(t *testing.T) {
  	installCatalogForOverrideTest(t, `{
  		"acme/switchable": {"id":"acme/switchable","reasoning":true,
  			"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high"]}]},
  		"acme/toggle-only": {"id":"acme/toggle-only","reasoning":true,
  			"reasoning_options":[{"type":"toggle"}]},
  		"acme/levels-only": {"id":"acme/levels-only","reasoning":true,
  			"reasoning_options":[{"type":"effort","values":["low","high"]}]}
  	}`)
  	levels, known := ReasoningEfforts("acme", "switchable")
  	if !known || !reflect.DeepEqual(levels, []string{"none", "low", "high"}) {
  		t.Fatalf("toggle + levels: levels = %v known=%v; want [none low high]", levels, known)
  	}
  	// A toggle with nothing to switch between is still "known, no levels" (plan 444).
  	if levels, known := ReasoningEfforts("acme", "toggle-only"); !known || len(levels) != 0 {
  		t.Fatalf("toggle only: levels = %v known=%v; want no levels, known", levels, known)
  	}
  	if levels, known := ReasoningEfforts("acme", "levels-only"); !known || !reflect.DeepEqual(levels, []string{"low", "high"}) {
  		t.Fatalf("levels only: levels = %v known=%v; want [low high]", levels, known)
  	}
  }
  ```

- `pkg/turn/models_test.go` 新增：

  ```go
  // SendableEfforts is what a form may offer to tick for a model no source
  // describes (owner 2026-12-06): every level the client that sends this row's
  // requests can put on the wire, in the one picker order.
  func TestSendableEfforts(t *testing.T) {
  	require.Equal(t, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
  		SendableEfforts("custom", "vendor-model", "/chat/completions"))
  	require.Equal(t, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"},
  		SendableEfforts("custom", "vendor-model", "/responses"))
  	require.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"},
  		SendableEfforts("custom", "vendor-model", "/v1/messages"))
  	require.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"},
  		SendableEfforts("minimax", "MiniMax-M3", ""))
  	require.Nil(t, SendableEfforts("opencode-go", "gemini-4-argon-contributor", ""))
  }
  ```

- 下表是本步改代码后会红的全部既有用例（评审方 2026-12-06 用 `go test -overlay` 套上本步与 Step 3 的改动实测，21 个；除 gateway 的 `TestLLMModelsAPICatalogCaps` 归 Step 3 外都在本步）。表里的用法：断言的是「toggle 不算关闭」或「Messages 线路没有 none」这条被替换的规则，所以只改期望值，并把说旧规则的用例名、注释改掉；别的用例一行不动。

| 包 · 用例 | 现期望 → 改后 |
|---|---|
| llm `assets_test.go` `TestModelAssetCoversUpstream`（`:141`、`:143`） | `anthropic/claude-sonnet-5` → `[none low medium high xhigh max]`；`alibaba/qwen3.8-max` → `[none low medium xhigh]` |
| llm `catalog_test.go` `TestParseCarriesKindAndReasoningOptions`（`:175-176`） | `[minimal low]` → `[none minimal low]`（夹具里 effort 在前、toggle 在后，顺序不影响） |
| llm `catalog_test.go` `TestReasoningEffortsMergesEffortsInOrder`（`:223-224`） | → `[none low medium xhigh]` |
| llm `catalog_test.go` `TestCatalogSupplementFillsAbsentReasoningOptions`（`:300-301`） | → `[none low high max]` |
| turn `models_test.go` `TestAnthropicProtocolModelsOfferOnlySendableLevels`（`:853-900`） | 三条 Anthropic 线路的期望各加开头的 `"none"`；注释「none/minimal are outside the client's set」改成「minimal is outside the client's set, so it is never offered; none is sent as no effort parameter at all (owner 2026-12-06)」；末尾目录只剩 `[none, minimal]` 的那段，`require.Empty` 改 `require.Equal(t, []string{"none"}, …)`，注释改成「a row whose every level but none the client drops yields the off switch alone」 |
| turn `models_test.go` `TestSetupReasoningEfforts`（`:1142-1172`） | Anthropic、minimax、custom `/v1/messages`、custom `/messages/`、`opencode` claude 五行各加开头的 `"none"`；注释补「none 除外：它的发法是不带 effort 参数」 |
| turn `models_test.go` `TestModelReasoningEffortsFromTheCatalog`（`:843` 起） | 两行（qwen3.8-max 一类）各加开头的 `"none"` |
| turn `models_test.go` `TestModelChoicesReasoningEffortsForOpenCode`（`:572`） | qwen3.8-max → `[none low medium xhigh]` |
| turn `model_test.go` `TestChooseModelUsesTheModelsOwnEffortLevels`（`:648`） | qwen3.8-max → `[none low medium xhigh]` |
| run `subagent_test.go` `TestSendableEffortLevelsMatchThePickerSetup`（`:8983-8987`） | 五行 want（anthropic、minimax、custom 两行、opencode claude）各加开头的 `"none"` |
| run `subagent_test.go`（`:9743-9749`、`:10269-10272`） | 两处「protocol must refuse none on anthropic」的探测档位从 `none` 换成 `minimal`：协议仍拒它，保住「协议检查总是跑」的用例意图 |
| gateway `api_extra_test.go` `TestChatSessionModelEndpoints`（`:6560`） | deepseek-v4-pro → `[none low high max]` |
| gateway `api_extra_test.go` `TestSessionModelOptionsCarryOpenCodeEfforts`（`:6919`） | → `[none low medium xhigh]` |
| gateway `models_api_test.go` `TestLLMModelCapsOffDefault` 的子测试「the dropdown's levels…」（`:1129-1130`） | `Efforts` → `[none low medium]`；`require.Nil(ReasoningOff)` → `require.NotNil` 加 `require.True` |
| gateway `models_api_test.go` `TestSubagentEffortMustBeOneItsModelRowCanSend`（`:893-907`） | `none` 那条从 400 改断言 200 且库里是 `none`；紧随其后那条「空档位」的 POST 把子代理名从 `alpha` 换成 `beta`，否则撞上刚建成功的同名行回 409 |
| tui `setup_test.go`（`:4581-4597`）「a custom model on Messages is offered only what that client sends」 | `[low medium]` → `[none low medium]`，注释改成「the Messages client sends neither minimal nor a level outside its set; none it sends as no effort parameter at all」 |
| tui `setup_test.go`（`:4600-4608`）「an anthropic model that can turn thinking off still gets no off switch」 | 改名「… gets the off switch」，`[low high]` → `[none low high]`，错误文案「want no off switch」改「want the off switch first」 |
| tui `setup_test.go` `TestConfigureEffortPageOpensOnTheNearestToMedium`（`:4772`） | → `[none low high]` |
| tui `setup_test.go` `TestConnectDefaultEffortAllGroups` 的子测试「off switch: …」（`:4980`、`:4999`） | 子测试名去掉「cannot send it」，→ `[none low high]` |
| tui `config_panel_test.go` `TestConfigPanelEffortPickerDropsOffOnTheMessagesProtocol`（`:4617`） | 改名 `…KeepsOffOnTheMessagesProtocol`，→ `[none low medium high xhigh]` |

先只加 `SendableEfforts` 函数、不改两个 Anthropic 分支与 `effortsFromOptions`，跑 `go test -tags fts5 ./pkg/llm ./pkg/turn -run 'TestReasoningEffortsToggle|TestSendableEfforts' -count=1`：两条新用例红（回的还是不带 `none` 的列表）。再改代码。改完代码后上表的用例按表变红，逐条核对红的原因与表一致后才改期望；红的原因对不上，或上表之外的用例红了，就 STOP。

**再改代码**：

1. `pkg/llm/catalog.go`：

   ```go
   // effortsFromOptions lists the discrete levels an entry's reasoning_options
   // name, in file order, de-duplicated, and restricted to levels this build
   // knows how to send. A toggle (reasons or does not) beside levels is the off
   // switch: it puts "none" first, the way a vendor that names none in its
   // values declares the same thing (owner 2026-12-06). A toggle with nothing to
   // switch between adds no level: the entry stays "known, no levels".
   func effortsFromOptions(options []ReasoningOption, known bool) ([]string, bool) {
   	if !known {
   		return nil, false
   	}
   	var out []string
   	seen := make(map[string]bool, len(options))
   	toggle := false
   	for _, option := range options {
   		switch strings.ToLower(strings.TrimSpace(option.Type)) {
   		case "toggle":
   			toggle = true
   		case "effort":
   			for _, value := range option.Values {
   				level := strings.ToLower(strings.TrimSpace(value))
   				if level == "" || !reasoningEffortLevels[level] || seen[level] {
   					continue
   				}
   				seen[level] = true
   				out = append(out, level)
   			}
   		}
   	}
   	if toggle && len(out) > 0 && !seen["none"] {
   		out = append([]string{"none"}, out...)
   	}
   	return out, true
   }
   ```

   `Model.ReasoningEfforts` 的注释（`:120-125`）末句改成「known with no levels means the model reasons with nothing to pick between (a toggle or a token budget alone); a toggle beside levels is the off switch and puts none first」。`applyModelOverride` 的 `ReasoningOff` 分支（`:936`）条件加上 `&& !slices.Contains(levels, "none")`：订阅行的命中现在自带 `none`，不再前置第二个。
2. `pkg/turn/models.go`，`filterSendableEfforts` 的 Anthropic 分支：

   ```go
   	case opencode.ProtocolAnthropic:
   		// The Messages client writes output_config.effort and nothing else, so a
   		// level outside the API's set would be dropped from the request. 「关闭」 is
   		// the exception: it is sent as no effort parameter at all, which is thinking
   		// off on this protocol as on every other (owner 2026-12-06).
   		out := make([]string, 0, len(levels))
   		for _, level := range levels {
   			if level == "none" || anthropic.AcceptsEffort(level) {
   				out = append(out, level)
   			}
   		}
   ```

   `SetupReasoningEfforts` 之后加：

   ```go
   // SendableEfforts is every thinking level the client that sends this row's
   // requests can put on the wire, in effortLevelOrder: the list a form offers to
   // tick for a model no source describes (owner 2026-12-06: the boxes list what
   // the protocol can send, nothing else). It is filterSendableEfforts asked
   // about all the levels at once; a protocol that carries no effort parameter
   // answers nil.
   func SendableEfforts(provider, model, apiPath string) []string {
   	return filterSendableEfforts(provider, model, apiPath, effortLevelOrder)
   }
   ```

3. `pkg/run/subagent.go`，`sendableEffortLevels`（`:4886-4904`）的 Anthropic 分支做同一处改动（`level == "none" || anthropic.AcceptsEffort(level)`），函数注释（`:4881-4885`）末句改成「Anthropic's Messages client drops the levels AcceptsEffort rejects, none excepted: it is sent as no effort parameter at all」。不改这一处，Step 2 的 `./pkg/run` 必红；只改测试不改它，运行时会出现「子代理的 `reasoning_effort: none` 存得进、每次派发被 `dispatchEffortRefused` 拒」。
4. `pkg/llm/anthropic/agent_llm.go:88-91` 的 `if` 上方加一行注释：`// "none" is not one of the five on purpose: it sends no effort at all, which is thinking off (owner 2026-12-06).` 只改注释。

**检查**：

```bash
gofmt -l pkg/llm pkg/turn pkg/run                        # 空
go test -tags fts5 ./pkg/llm ./pkg/turn -count=1 > "$LOG/step2-llm-turn.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/run ./pkg/config ./pkg/gateway ./pkg/tui ./pkg/process -count=1 > "$LOG/step2-callers.txt" 2>&1; echo $?   # pkg/tui 整包约 230 秒
```

七包都 `ok`（评审方带着本步与 Step 3 的改动实测全绿，`pkg/config`、`pkg/process`、`pkg/llm` 的子包没有用例受影响）。

### Step 3：网关把「协议发得出哪些档位」交给表单

**先写红测试**（`pkg/gateway/models_api_test.go`，新增 `TestLLMModelCatalogCapsNamesWhatTheProtocolCanSend`）：

- `provider=custom&model=vendor-model`，`api_path=/v1/messages`：`body.SendableEfforts` 是 `["none","low","medium","high","xhigh","max"]`；`api_path=/chat/completions`：七档。
- `provider=minimax&model=MiniMax-M3`（按服务商名走 Anthropic 客户端）：六档。
- `provider=opencode-go&model=gemini-unknown&base_url=…`：`SendableEfforts` 为 nil，JSON 里是 `null`（字段在场，不是缺失：`json.Unmarshal` 进 `map[string]any` 后键存在、值为 nil）。
- 命中行：`useGatewayCatalog(t, `{"acme/switchable": {"id":"acme/switchable","reasoning":true,"reasoning_options":[{"type":"toggle"},{"type":"effort","values":["low","high"]}]}}`)`（写法照本文件既有的 `useGatewayCatalog` 用例），`GET /api/llm-models/catalog-caps?provider=acme&model=switchable&base_url=https://llm.example.com`：`body.Efforts` 是 `["none","low","high"]`、`*body.ReasoningOff` 为真。同一条目换 `api_path=/v1/messages`：`Efforts` 不变（这三个值 Messages 线路都发得出）。

既有用例 `TestLLMModelsAPICatalogCaps`（`:486`）用 `require.JSONEq` 比整个回答，改代码后它因为多出 `sendable_efforts` 而红：把期望改成 `{"efforts_known":false,"sendable_efforts":["none","minimal","low","medium","high","xhigh","max"]}`（deepseek 走 OpenAI 线路）。

跑 `go test -tags fts5 ./pkg/gateway -run 'TestLLMModelCatalogCapsNames' -count=1`：编译不过（字段不存在），即红。

**再改代码**（`pkg/gateway/models_api.go`）：

1. `llmModelCapsBody` 加字段：

   ```go
   	// SendableEfforts is every level the client that sends this row's requests can
   	// put on the wire (turn.SendableEfforts): what the form's boxes may offer for
   	// a model no source describes (owner 2026-12-06). Nil means the protocol
   	// carries no effort parameter.
   	SendableEfforts []string `json:"sendable_efforts"`
   ```

2. `handleLLMModelCatalogCaps`，`apiPath := llmModelAPIPathOf(write, stored)` 的下一行加 `body.SendableEfforts = turn.SendableEfforts(provider, model, apiPath)`。
3. `llmModelCatalogCaps` 里 `:361-366` 的注释改成「The catalog's off switch is its own level list naming "none": that is the capability, reported apart from the levels it appears in (plan 311). A toggle beside the levels puts none there (plan 449).」。

**检查**：

```bash
gofmt -l pkg/gateway                                     # 空
go test -tags fts5 ./pkg/gateway -count=1 > "$LOG/step3-gateway.txt" 2>&1; echo $?
```

整包 `ok`（三包联跑偶发的 `unlinkat: directory not empty` 是登记在案的 macOS 临时目录清理偶发，单包重跑转绿不算失败）。

### Step 4：Web 抽屉与 VS Code 设置页

**先写红测试**：

- `frontend/src/components/models/ModelFormDrawer.test.ts`
  1. 「a miss on the Messages line is offered only what that client sends」：`llmModelCatalogCaps` 答 `{ effortsKnown: false, sendableEfforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] }`；`mountDrawer({ mode: 'add', row: null })`，选自定义服务商、填模型名、选协议（照 `:197-215` 那条「cannot save a custom model that names no protocol」的写法），`settleCaps()` 后 `wrapper.findAll('[data-effort]')` 的 `data-effort` 是那六档，没有 `minimal`。
  2. 「changing the protocol asks again, and a tick the new protocol cannot send goes with it」：`mockImplementation(async (query) => query.apiPath === '/v1/messages' ? { effortsKnown: false, sendableEfforts: 六档 } : { effortsKnown: false, sendableEfforts: 七档 })`。自定义服务，协议先选 Chat Completions（点 `models-protocol-trigger` 后点 `#model-protocol-0`；下拉按 `ProtocolPicker.vue:186` 的 `PAGE_ORDER` 排，`#model-protocol-1` 才是 Anthropic Messages，`#model-protocol-2` 是 Responses），点 `minimal` 与 `low`，`options` 是 `['minimal', 'low']`；再点 `#model-protocol-1`，`settleCaps()`：mock 收到过 `apiPath: '/v1/messages'` 的调用，`draftEfforts` 是 `['low']`，`options` 是 `['low']`，DOM 里没有 `[data-effort="minimal"]`。
  3. 「a protocol that carries no effort parameter offers nothing to tick」：答 `{ effortsKnown: false, sendableEfforts: null }`，自定义服务：没有 `[data-effort]`，下拉也不出（`options` 为空）。
  4. 「a catalog model with a toggle leads its levels with 关闭」：答 `{ effortsKnown: true, catalogId: 'zhipuai/glm-5.2', efforts: ['none', 'high', 'max'], reasoningOff: true }`，`options` 是 `['none', 'high', 'max']`。这一条修复前就是绿的（它的红在网关侧，Step 2、Step 3），作用是钉住前端把 `none` 排在下拉第一项，不算本步的红测试。
  5. 既有用例 `:531`「a protocol switch that makes the stored default illegal…」只把 mock 答案上方的注释「none is not sendable」改成「an answer that names neither none nor the stored default」，断言不动。
- `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`：加一条同款第 1 条（`mountPage`，断言 boxes 六档与没有 `minimal`；页面版是原生 select，未命中且未勾选时 `select[data-field="defaultEffort"]` 不出现，顺带断言）。

此刻红：第 1、2、3 条（boxes 是七档、换协议不再问、`draftEfforts` 仍带 `minimal`、`null` 被当成七档）。VS Code 那条红。

**再改代码**：

1. `frontend/src/lib/api.ts`，`LlmModelCatalogCaps` 加：

   ```ts
     /** Every level the client that sends this row's requests can put on the wire
      *  (turn.SendableEfforts): what the boxes may offer for a model no source
      *  describes. Null when the protocol carries no effort parameter; absent
      *  only from an answer that predates it, which the form reads as "every level". */
     sendableEfforts?: string[] | null
   ```

2. `ModelFormDrawer.vue`：
   1. `sourceEfforts` 之后加状态：

      ```ts
      /** Every level the protocol can send, from the last capability answer; all
       *  seven until one arrives, so the boxes are never hidden behind a lookup. */
      const sendableEfforts = ref<string[]>([...EFFORT_LEVELS])
      ```

   2. 协议或服务商一换，上一个答案就不作数（服务商名本身也能决定客户端，`anthropic`、`minimax`）：

      ```ts
      watch(
        () => [draft.provider, draft.apiPath] as const,
        () => { sendableEfforts.value = [...EFFORT_LEVELS] },
      )
      ```

      不放进 `loadCaps()`：它每敲一个字都会被调，Messages 线路上勾选框会七档六档来回闪。
   3. 能力查询的 watcher 源（`:1207`）加上协议：`() => [draft.provider, draft.model, draft.baseUrl, draft.catalogProvider, draft.apiPath] as const`，注释补一句：协议决定哪些档位发得出，答案只对问过的那个协议成立（owner 2026-12-06）。
   4. 答案落地（`:1359`）：解构里多拿一个 `sendableEfforts: sendable`，三态分开：`undefined` 不动作（还没回过的旧网关，按七档），`null` 落成 `[]`，数组就拷贝：

      ```ts
      if (sendable !== undefined) sendableEfforts.value = sendable === null ? [] : [...sendable]
      ```

      `catch` 分支里 `sendableEfforts.value = [...EFFORT_LEVELS]`。
   5. 加一条 watcher：

      ```ts
      // A level the protocol cannot send is not this model's answer: a tick that
      // stopped being sendable when the protocol changed goes with the protocol.
      watch(sendableEfforts, (sendable) => {
        if (draft.efforts.some((level) => !sendable.includes(level))) {
          draft.efforts = draft.efforts.filter((level) => sendable.includes(level))
        }
      })
      ```

   6. `effortOptions` 末行：`.filter((level) => named.includes(level) && sendableEfforts.value.includes(level))`；注释补一句「按协议裁剪」。
   7. 两处 `<ModelCapsFields …>`（页面版 `:235`、抽屉版 `:381`）各加 `:sendable-levels="sendableEfforts"`。
3. `ModelCapsFields.vue`：
   1. props 加必填项：

      ```ts
        /** Every level the protocol can send (the caller's last capability answer):
         *  the boxes offer these alone, 「关闭」 among them. */
        sendableLevels: string[]
      ```

   2. `:592` 改成 `const pickableLevels = computed(() => EFFORT_CHOICES.filter((level) => props.sendableLevels.includes(level)))`，注释改成「The levels a person may tick: what the protocol can send, in the picker's order, 「关闭」 first when it is among them (owner 2026-12-06).」
   3. 两个模板的勾选框容器（`:41`、`:212`）条件各补 `&& pickableLevels.length`（不带档位参数的线路上整组不出，不留一个空标题）。

**检查**：

```bash
cd frontend && pnpm typecheck
pnpm test -- src/components/models/ModelFormDrawer.test.ts > "$LOG/step4-drawer.txt" 2>&1; echo $?
pnpm --filter @forebrain/vscode-webview test > "$LOG/step4-webview.txt" 2>&1; echo $?    # 在 frontend/ 下跑
GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node ../plans/422-layout-gate.cjs > "$LOG/step4-gate.txt" 2>&1; echo $?
```

typecheck 过（既有 mock 没写 `sendableEfforts`，所以它是可选字段）；抽屉与 webview 两面全绿（评审方把 watcher 加上 `draft.apiPath` 后在临时 vitest root 里跑过既有 42 条用例，全绿，没有对 `llmModelCatalogCaps` 调用计数的断言）；布局门禁的检查数与 446 记录的相同、退出码 0（本计划不改布局）。

### Step 5：终端档位页只列发得出的

**先写红测试**（`pkg/tui/setup_test.go`）：新增 `TestCustomModelLevelsPageListsOnlyWhatTheProtocolCanSend`，照 `:2067` 的 `TestCustomModelLevelsPageLeadsWithNoneAndSavesTheOffSwitch`，把 `protocol` 换成 `"Anthropic Messages"`、`multiSelects` 换成 `[][]int{{0}}`：断言 `selector.multiOptions[0]` 是 `[]string{"none", "low", "medium", "high", "xhigh", "max"}`，`opts.CapReasoningOff` 为真，`opts.CapEfforts` 为空。此刻红（页面列了七档）。Step 2 表里属于 `pkg/tui` 的用例已在 Step 2 改过期望，这里不再动。

**再改代码**（`pkg/tui/setup.go`）：

1. 删掉包级变量 `customThinkingLevels`（`:1314` 与注释）。
2. `customThinkingLevels()`：`items := …` 之前加 `levels := turn.SendableEfforts(strings.TrimSpace(s.choice.Provider), s.model, s.apiPath)`（行保存时写的就是这三个值，`:1399`；自定义流程里行服务商恒为 `custom`）；两处 `customThinkingLevels` 换成 `levels`。函数注释补一句：只列这条协议发得出的档位，Messages 线路从不列 `minimal`（owner 2026-12-06）。
3. `asksThinkingLevels` 不加「发得出的档位为空就不问」的分支：自定义流程的行服务商恒为 `custom`，运行时不会把它判成不带档位参数的 Google 线路。

**检查**：

```bash
gofmt -l pkg/tui
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui
go test -tags fts5 ./pkg/tui -run 'TestCustomModel|TestConnectDefaultEffort|TestConfigureEffortPage|TestEffortLevels|TestInputsPage|TestOnboard' -count=1 > "$LOG/step5-tui-focus.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/tui -count=1 > "$LOG/step5-tui.txt" 2>&1; echo $?     # 整包约 230 秒
```

聚焦与整包都 `ok`。

### Step 6：端到端（真网关、真浏览器）

`frontend/e2e/settings-models.spec.ts` 加一条用例（`seedModel`、`rowOf`、`openModels`、`[data-testid^="models-edit-"]` 都是现成的）：

```ts
test('the boxes list what the protocol can send, and a catalog toggle leads with 关闭', async ({ page }) => {
```

1. 种未命中行 `{ provider: 'custom', model: 'e2e-messages-model', base_url: 'https://llm.example.com', api_path: '/v1/messages', api_key: 'sk-e2e' }`。`GET /api/llm-models/catalog-caps?provider=custom&model=e2e-messages-model&api_path=/v1/messages`：`sendable_efforts` 是六档、没有 `catalog_id`。
2. 打开模型页，点这一行的编辑：`[data-effort="minimal"]` 数量是 0，`[data-effort="none"]` 可见，`[data-effort]` 共 6 个。
3. `GET /api/llm-providers` 取 alibaba 的 `endpoints`（每项带 `base_url`、`api_path`），找 `base_url` 为 `https://dashscope.aliyuncs.com/apps/anthropic` 的那条（登记名「Anthropic 兼容国内」，`pkg/config/provider_registry.go:135`）；`GET /api/llm-models/catalog-caps?provider=alibaba&model=qwen3.8-flash&base_url=<那条的 base_url>&api_path=<那条的 api_path>`：`efforts[0]` 是 `none`、`reasoning_off` 为真、`sendable_efforts` 不含 `minimal`（目录 `alibaba/qwen3.8-flash` 是 toggle 加 `[low medium xhigh]`；目录变了按 STOP 条件处理）。
4. 点「添加模型」，选服务商 alibaba，把 `models-base-url` 改成那条 Anthropic 线路的地址（已登记线路会锁定协议并把 `api_path` 写成该线路的路径，`ModelFormDrawer.test.ts:240` 那条用例钉着这个行为；内置服务商的地址框可以改，既有 e2e 对 deepseek 这么做过），填模型名 `qwen3.8-flash`，等默认档位下拉出现。抽屉版的下拉是 reka 的 `Select`，选项展开后才渲染，触发器显示的是选中值（这里是「中」）：点开 `[data-field="defaultEffort"]`，`[role="option"]` 共 4 个、第一个的文案是 `关闭`。不保存，关掉抽屉。

**检查**：

```bash
FOREBRAIN_E2E_SPEC=e2e/settings-models.spec.ts scripts/acceptance/web_e2e.sh > "$LOG/step6-e2e.txt" 2>&1; echo $?
```

`web e2e: PASS`，用例数比 446 记录的多 1；跑完 8761 到 8763 端口没有残留监听。

### Step 7：整体验证

```bash
gofmt -l pkg/llm pkg/turn pkg/run pkg/gateway pkg/tui     # 空
CGO_ENABLED=1 go vet -tags fts5 ./pkg/llm ./pkg/turn ./pkg/run ./pkg/gateway ./pkg/tui
go test -tags fts5 ./pkg/llm ./pkg/turn ./pkg/config ./pkg/run ./pkg/gateway ./pkg/tui ./pkg/process -count=1 > "$LOG/go-final.txt" 2>&1; echo $?
go test -tags fts5 ./pkg/architecture -count=1 > "$LOG/arch-final.txt" 2>&1; echo $?
scripts/package-graph.sh && git status --porcelain -- pkg/architecture/testdata/graph.json   # 第二条若列出 graph.json，它随本计划提交
node plans/440-model-catalog-snapshot.cjs --check
node plans/440-prototype-model-catalog-echo.test.cjs > "$LOG/proto-final.txt" 2>&1; echo $?
cd frontend && pnpm typecheck
cd ../editors/vscode/webview && npm run build
cd ../../.. && pnpm --filter @forebrain/vscode-webview typecheck && pnpm --filter @forebrain/vscode-webview test
```

- Go 七包退出码 0；`pkg/architecture` 相对 Step 0 不新增失败，也不出现指向本计划改动文件的新违规。`graph.json` 被改写是预期的（几个包的行数变了），随代码提交。
- 原型稿快照核对通过、验收 `PASS: 32 checks + 1 load smoke`。
- 终端真机：按 `.forebrain/skills/run-forebrain` 在 tmux 里起隔离 home 的 TUI，走 `/connect` → Custom provider → 地址 `https://api.example.com/v1` → 协议选 `Anthropic Messages` → 模型名 `gpt-4o-vendor` → 档位页。`capture-pane -p` 存会话 state 目录，档位页六项、第一项 `none`、没有 `minimal`；只勾 `none`，review 的 `Supported thinking levels` 一行是 `none`。

### Step 8：收尾

- 在本计划末尾追加 `## Implementation Status`（每个 Step 的结果、Step 2 表里逐条改过期望的用例名、31 条快照改动的核对输出路径、偏差）；`plans/README.md` 本计划行改为 DONE。提交按 Conventional Commits（`pkg/architecture/testdata/graph.json` 一起提交），不 push，不合并。

## Verification

- 每条规则都有一条先红后绿的测试，红的原因与 Why 的表一致（见各 Step；Step 4 第 4 条例外，它钉的是网关已经给出的答案）。
- Go 七包 `gofmt`、`vet`、`test` 全过；`pkg/architecture` 不新增违规；`graph.json` 与代码一致。评审方 2026-12-06 用 `go test -overlay` 套上本计划的 Go 改动与 Step 2、Step 3 的期望改动跑过这七包，全绿。
- 原型稿：快照 `--check` 通过，恰好 31 条多了开头的 `none`；验收 32 checks 在本机 Chrome 里过（评审方在临时副本上跑过）。
- frontend：typecheck 过；抽屉与 VS Code 设置页的新用例绿，布局门禁检查数不变。webview：build、typecheck、test 过。
- Web e2e：未命中行在 Messages 线路上的勾选框六档；目录 toggle 模型在 Anthropic 线路上下拉首项是关闭。
- 终端真机截图：档位页六项、`none` 在首，review `Supported thinking levels: none`。

## Done criteria

- [ ] `turn.SendableEfforts` 存在；`pkg/turn` 与 `pkg/run` 的两处 Anthropic 分支都留下 `none`、只剔 `minimal`；Chat Completions 与 Responses 七档；Google 线路 nil。
- [ ] 目录 toggle 与 effort 并存的 31 条命中模型，档位列表 `none` 排第一；仅 toggle 的条目仍是「known、无档位」。
- [ ] `/api/llm-models/catalog-caps` 带 `sendable_efforts`；Web 抽屉与 VS Code 设置页的勾选框只列它里面的档位，下拉同样按它裁剪；换协议会重新查询，发不出的勾选随协议去掉；`null` 的线路整组不出。
- [ ] 终端自定义模型的档位页只列该协议发得出的档位；默认档位页在 Messages 线路上把 `none` 列在首项。
- [ ] 原型稿与生产三面行为一致（含已登记线路改协议这一路），验收 32 checks 过。
- [ ] `scripts/package-graph.sh` 跑完后 `git status --porcelain -- pkg/architecture/testdata/graph.json` 为空（已随代码提交）。
- [ ] 只改 Files to change 列出的文件；`pkg/architecture` 失败集相对开工基线不新增。

## STOP conditions

- 数据卷可用低于 10 GiB；Drift check 不符；446 尚未落 dev。
- Step 2 表与 Step 3 点名的用例之外，任一新测试或既有用例在修复前后红得不是本计划写的那一个原因。
- 需要改 Files to change 之外的文件，或需要为通过测试去改网关写路径的校验、布局与文案。
- Step 1 里快照改动的条目数不是 31；Step 6 里 `alibaba/qwen3.8-flash` 在仓库目录里不再是「toggle 加档位」。
- `pkg/architecture` 的预存失败集相对 Step 0 变化：不是错误，但要以当时的 dev 重新跑一次 Drift check 后再继续，锚点对不上的文件停下报告。

## Maintenance notes

- 「这条协议发得出哪些档位」有两个出处，必须同改：`turn.SendableEfforts`（全部七档）与 `turn.SetupReasoningEfforts`（给定一组档位）在一处，`pkg/run/subagent.go` 的 `sendableEffortLevels` 是它的镜像（`pkg/run` 不能 import `pkg/turn`，Layer 3 同层零边），`TestSendableEffortLevelsMatchThePickerSetup` 钉着两者相等。表单的勾选框、网关的回答、终端的档位页都读它；再有一个面要问同样的问题，调它，不要在 TS 里再抄一张按路径判断的表。原型稿里那张 `SENDABLE_BY_PROTOCOL` 是镜像，改运行时规则时同改，并在验收脚本里钉一条。
- 目录的 toggle 自此等于「可关闭」。OpenAI 线路的客户端会把选中的 `none` 原样发成 `reasoning_effort:"none"`；deepseek、alibaba、sarvam、zhipuai 那 7 条 toggle 加档位的条目是否接受这个值没有验证过（owner 已知并接受），用户在 `/model` 里给这些模型选「关闭」若被服务商拒绝，表现是该次请求报错，改回任何一档即可。
- 仅 toggle 的 68 条目录条目不变：表单不出档位组，运行时不带思考参数，用的是厂家的默认行为（444 裁决）。给它们补一个「开、关」两态的配置是另一件事。
- 未命中行里已存的、这条协议发不出的档位（例如 Messages 线路上的 `minimal`）在编辑时不再出现在勾选框里，但仍在行里，直到用户重新勾选保存；读路径、运行时与子代理派发都按协议裁剪，它不会被发出去。
- 能力查询失败或超时时，表单按七档画勾选框（不阻塞保存）：此时用户可能勾到发不出的档位，网关照存，运行时裁掉。这是降级，不是常态。
- 评审时要盯：Step 2 表与 Step 3 点名的用例是否只改了期望值与说旧规则的用例名、注释；`pkg/run` 的镜像有没有同改（漏了它测试会红，只改测试不改镜像会把红灯压掉）；Step 4 的重置 watcher 与答案落地谁先谁后（重置只跟协议与服务商走，答案落地覆盖它）；Step 1 的五条新验收用例是否都在本机 Chrome 里跑过。
- 没做、已报给 owner：写路径不按协议拒收档位（owner 2026-11-19 原样入库）；`minimal` 在 OpenAI 线路上对具体模型是否有效。

## Implementation Status

- **结论**：APPROVE（评审主会话 2026-12-07），0 轮修订。
- **执行者**：zhipuai/glm-5.3-flash（effort max），worktree `.worktrees/449-sendable-levels-toggle-off`，分支 `449-sendable-levels-toggle-off`，起点 `3a24a4f8`（446 合并后的 dev），八个提交 `1e5a9e50`（原型稿）、`ac27a251`（llm）、`f4109bd1`（run）、`4c340d97`（gateway）、`490f8bcc`（web）、`4e1fe58f`（tui）、`deb37d5b`（e2e）、`c553853f`（graph.json），26 文件 +613／−107，工作树干净。owner 2026-12-07 授权合并并清理：评审方在主检出 `git merge --no-ff` 落 dev（合并提交 `18ba4f69`，与 dev `6df64094` 的唯一冲突是 `pkg/architecture/testdata/graph.json`，按合并后的树用 `scripts/package-graph.sh` 重新生成后随合并提交；其余五个共同文件自动合并）；在合并后的树上亲跑 gofmt 空、vet 过、`pkg/architecture` ok、Go 七包 ok、frontend typecheck 0、`pnpm test` 205 文件／1764 测试全过、webview 13 文件／175 测试全过（证据 `…/449/review/merged-dev.txt`）；worktree `.worktrees/449-sendable-levels-toggle-off` 与同名分支已删除。未 push。
- **每一步**：Step 0 到 Step 7 全部完成，检查全部通过；Step 8 的计划文件与 README 改动由评审方完成。
- **评审方亲跑（在 worktree 里）**：`gofmt` 空、`go vet` 五包过；`go test -tags fts5 -count=1` 七包全 `ok`（首轮并行跑 `pkg/run` 撞了一次登记在案的 TempDir 清理竞态偶发 `TestRosterStopReachesEveryExecutionOfTheSubagent`：`testing.go:1464: TempDir RemoveAll cleanup: unlinkat … directory not empty`，与本计划改动无关，单包重跑 `ok` 47.3s；llm 191.7s、config 1.8s、turn 4.1s、gateway 10.5s、tui 229.5s、process 242.6s）；`pkg/architecture` `ok`；`scripts/package-graph.sh` 之后 graph.json 无未提交改动；frontend typecheck 0，`pnpm test` 204 文件／1757 测试全过、退出码 0、无 `Errors`；webview 12 文件／173 测试全过；快照 `--check` 通过（889 models），原型稿验收 `PASS: 32 checks + 1 load smoke`、退出码 0、行尾空白 0；`FOREBRAIN_E2E_SPEC=e2e/settings-models.spec.ts scripts/acceptance/web_e2e.sh` 9 passed、`web e2e: PASS`，8761 到 8763 无残留监听；布局门禁 204 checks passed。证据：`~/.forebrain/workspace/state/verify/cli-33546976-3e29-4048-842b-6dcc65fe916f/449/review/`。
- **执行者侧证据**：同目录 `exec/`（28 个文件）：快照前后比对恰好 31 条多出开头的 `none`（`snapshot-before.txt`／`snapshot-after.txt`）；Step 2 的 21 条红灯逐条核对红因后改期望；终端真机 `$LOG/tui-levels-page.txt` 档位页六项 `none low medium high xhigh max`、无 `minimal`，`$LOG/tui-review.txt` 第 30 行 `Supported thinking levels:  none`。
- **偏差（都已核对，均成立）**：
  1. X5 断言的是下拉而不是勾选框：原型稿里智谱的服务商条目自带 provider 级 `efforts`，未命中模型的勾选框不出、下拉才是答案面。计划已按实更正。
  2. 既有 webview 用例「refuses a typed protocol path that does not start with /」在保存前加 `settleCatalog()`：能力查询的 watcher 加上 `draft.apiPath` 之后，输入协议路径会触发一次新查询，页面版「查询未回按住保存」的既有门会拦下立即保存。行为是计划要求的，用例按计划意图补了等待，产品代码没动。
  3. e2e 第 4 步关抽屉用 Escape：reka 下拉展开时外部点击被拦，Escape 先收起下拉并关掉抽屉，未保存，与「不保存，关掉抽屉」等价。
  4. `pkg/gateway/subagents_api_test.go` 不在计划的 Files to change 里：`TestSubagentEffortMustBeOneItsModelRowCanSend` 实际在这个文件，计划表把它误记在 `models_api_test.go` 名下。改动恰为表里 prescribed 的两条（`none` 的 POST 从 400 改断言 200 且库里是 `none`；紧随的空档位 POST 改名 `beta`），Files to change 已更正。
  5. 终端真机：`.forebrain/skills/.versions/run-forebrain/v2/driver.sh` 的 `REPO` 推算少一层目录（按 `.claude/skills/run-forebrain` 的布局写的），`$D build` 在 worktree 布局下报错；执行者没改 driver，按它的 build 步骤手工构建进 `$FOREBRAIN_RUN_WORK`。这是 run-forebrain 技能 v2 的缺陷，已报 owner；临时目录 `$TMPDIR/forebrain-run-449` 未进提交。
  6. Step 2 表里的行号因 446 落地已漂（`pkg/tui` 两条在 `TestConnectDefaultEffortDefaultSelection` 内、gateway 那条在 `subagents_api_test.go:893` 附近），执行者全部按内容锚定，无内容不符。
- **没做**：无。Done criteria 逐条成立。
