# Plan 551: TUI `/connect` 补齐上下文窗口与最大输出配置（对齐 VS Code 添加模型表单）

- **Generated and delivered by**: minimax-mcode-cn/DeepSeek-Flash@max
- **Review rounds**: 3
- **Last review conclusion**: **Verdict: approve** — all six findings from the two prior rounds are now closed, and the three cases the revision adds verify numerically against the ported algorithm.

> **Executor instructions**: Follow this plan step by step. Run every verification
> command and confirm the expected result before moving to the next step. If
> anything in the "STOP conditions" section occurs, stop and report — do not
> improvise. When done, update the status row for this plan in `plans/README.md`
> — unless a reviewer dispatched you and told you they maintain the index.

## Status

TODO（P1 / M / MED；基线 `dev` `02403dacda75aa5a6d137f1911012a8691f8eb25`，工作树对 in-scope 文件干净）

**漂移检查（任何一步之前）**：

```bash
BASE=02403dacda75aa5a6d137f1911012a8691f8eb25
git diff --stat "$BASE" -- pkg/tui/setup.go pkg/tui/setup_test.go pkg/process/setup.go pkg/process/setup_test.go pkg/process/llm_models.go pkg/process/llm_models_test.go
```

期望：空（in-scope 六个文件与基线内容一致；行号可能因本计划未触的其它提交漂移，内容不一致才是 STOP）。`plans/README.md` 的 551 索引行已由规划轮追加，工作区里 `pkg/tool/*`、其它 `plans/*` 的并行会话 WIP 不在范围内，不得回滚、提交或顺手修改；执行期间唯一允许的 `plans/` 写入是收尾更新 551 行的 Status（若评审方维护索引则跳过）。**owner 已确认（2026-12-20）**：①标签相同时旧 override 清回官方值；②API key/custom 流固定必问两页、无跳过；③订阅流保持现状不增加两页；④旧 override 吸附到官方档（`storedSnap == official`）时，**官方值与旧值取最大值**：旧值 > 官方值 → 保留旧值（keepStored）；官方值 >= 旧值 → clear 回官方默认（例：旧 120000 vs 官方 131072 → 131072；旧 150000 vs 官方 131072 → 保留 150000；旧 1000000 vs 官方 1048576 → 1048576）。

## Why

owner 需求（2026-12-20）：**TUI `/connect` 的配置模型步骤缺少「上下文窗口」和「最大输出」两页，必须对齐 VS Code 插件模型管理「添加模型」表单里这两项的 UI/UX 与语义。**

VS Code 侧事实来源（当前 HEAD 已读）：

- `frontend/src/components/models/ModelCapsFields.vue:406-548`：两项都是**固定档位滑块**，没有数字输入、没有「默认/未设置」档、没有单位说明；标签是 K/M 取整后的值。
- `frontend/src/components/models/ModelFormDrawer.vue:787-808`：保存只发送**与 catalog 默认不同的 override**；未动/停在官方值不产生 override。
- `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts:527-653` 钉死了这些例子——catalog `contextWindow=128000, maxOutput=32768` 时，上下文窗口档位是 `16K/64K/128K`（停在 `128K`），最大输出档位是 `4K/16K/33K/64K/128K`（停在 `33K`）；无 catalog 来源时回退 1M 天花板，上下文窗口 `64K/256K/1M`、最大输出 `16K/64K/256K/1M`；输出声明的 ceiling 高于 context 时保留自己的 ceiling（`context=4000, maxOutput=50000` → 最后一档 `50K`）；`context=16384` 未声明输出时最大输出停在 `16K`；两个相邻档位 K/M 取整相同时只显示一个标签，官方值保留标签；档位永不超过模型自己的 context ceiling。

TUI 的 `/connect` 走 `PromptMainLLMSetup`（`pkg/tui/setup.go`），当前 keyed/custom 流程的页面序列是「默认思考强度 → 支持输入 → 测试连接 → 子代理 → 检查」，没有这两项；保存通路 `process.Options → process.Execute → UpsertLLMModel` 也没有从 setup 写用户 override 的字段。订阅登录流不进入 VS Code 添加模型表单（gateway 在 `pkg/gateway/models_api.go:1249-1252` 拒绝创建 credentials-backed provider，订阅行由 listing 写入能力），因此本次**只为 API key 与自定义模型流增加两页**，订阅流保持现状（listing 自带 window/output），并加测试防回归。

## Current state

### TUI 流程与保存

- `pkg/tui/setup.go:388-404` 的页面常量止于 `setupPageInputs / setupPageConnection / setupPageOffers / setupPageAccount / setupPageSubagents / setupPageReview`。
- `flowPages()`（`:646-666`）与 `withKeyedModelPages()`（`:685-690`）：

```go
func (s *llmSetup) withKeyedModelPages(pages ...int) []int {
	if s.offersEffortPage() {
		pages = append(pages, setupPageEffort)
	}
	return append(pages, setupPageInputs, setupPageConnection, setupPageSubagents, setupPageReview)
}
```

- `run()`（`:541-632`）按 `s.page` 分派；`pageAfterEffort()`（`:715-722`）决定无档位时 endpoint 变更后回到哪一页，当前只认 `Inputs/Connection/Subagents`。
- `llmSetup`（`:443-517`）用 `effortAnswered/effortIdentity`、`inputsAnswered/inputsIdentity` 的模式记录“这个回答属于当前 provider/model/endpoint”，模型或 endpoint 一变就不继承旧回答。
- `options()`（`:785-854`）的 custom 与 API-key 分支目前只写 `CapDefaultEffort`、`CapEfforts/CapReasoningOff`（custom）与四个输入开关，不写 token limits。
- `reviewFacts()`（`:3612-3662`）custom/API-key 分支列出 Provider/Model/Endpoint/Default reasoning effort/Supported inputs/Subagents，没有 token limits 两行。
- 现成格式化 `formatTokensCompact`（`pkg/tui/run.go:5727`）**不能复用**：它输出小写 `k`、截断且用 2 位小数（`32768 → 32k`），与 VS Code 的 `32768 → 33K` 不一致。
- `pkg/tui/setup.go` 已导入 `math`、`llm`；`Select`/`SelectRich` 等现有接口无需扩展。

### VS Code 档位算法（必须逐条移植语义）

`ModelCapsFields.vue:418-491`：

```ts
const LADDER = [1000, 4000, 16000, 64000, 256000, 1000000, 4000000, 16000000]
const NICE = [1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000, 256000, 512000, 1000000, 2000000, 4000000, 8000000, 16000000]
const DEFAULT_MAX = 1000000

function effectiveOutput() {
  const stated = props.catalog.maxOutput
  if (stated !== undefined) return stated
  return Math.min(DEFAULT_MAX, props.catalog.contextWindow ?? DEFAULT_MAX)
}
function tokenLabel(value) {
  if (value >= 1000000) {
    const millions = Math.round((value / 1000000) * 10) / 10
    return `${Number.isInteger(millions) ? millions : millions.toFixed(1)}M`
  }
  return `${Math.round(value / 1000)}K`
}
function stopsFor(key) {
  const context = props.catalog.contextWindow ?? DEFAULT_MAX
  const max = key === 'contextWindow' ? context : Math.max(context, effectiveOutput())
  const official = officialFor(key)
  const min = niceFloor(max / (key === 'contextWindow' ? 8 : 32))
  if (min >= max) return [max]
  let stops = [min, ...LADDER.filter(v => v > min && v < max), max]
  if (official !== undefined && official > min && official < max && !stops.includes(official)) {
    stops = [...stops, official].sort((a, b) => a - b)
  }
  return stops
}
```

- `officialFor('contextWindow') = catalog.contextWindow`；`officialFor('maxOutput') = effectiveOutput()`。
- `stopIndex` 用**绝对距离最近**档（距离相等取较小下标）。
- `drawsLabel`：相邻档位 `tokenLabel` 相同则固定档位隐藏，官方值所在档保留标签（例：`maxOutput=16384` 与固定 `16000` 都叫 `16K`，只留官方 `16384` 的 `16K`）。
- 输入 `catalog` 由 gateway `llmModelCatalogCaps`（`pkg/gateway/models_api.go:418-455`）给出：`LookupCatalogFor(provider, model, JoinProviderModel(catalogProvider, model))`，仅 `hit.ContextWindow > 0` / `hit.DefaultMaxTokens > 0` 才算声明；无声明返回 `undefined`。TUI 必须用同一个 lookup，不能只查 `LookupCatalog` 或读已存 row 的 cap 当默认。
- **真实目录里的三个边界（已核实）**：
  1. `assets/models.json` 的 `google/veo-3.1-generate-preview`（`context=1024, output=1`）按原 `stopsFor` 得到 `[1000,1024]`，两档标签都是 `1K`，official 1 不在 stops → `drawsLabel` 把两档都隐藏，**可见档位为空**；按 TUI Select 语义会无选项可交。
  2. 20+ 条模型声明了低于档位地板的 output（如 `google/gemini-2.0-flash` `context=1048576, output=8192`，地板 32000）：`restIndex` 落在地板 `32K`，但 untouched 的 effective output 仍是 catalog 的 `8192`。TUI Select 无法区分“从未移动”，若直接按 floor 选中并写 override，会把实际输出预算从 8192 静默抬到 32000（`pkg/llm/output_limit.go` 原样使用 row 值，不裁剪）。
  3. 固定档位里也会有一组同标签都不含 official 的情况（如 `bytedance-seed/seed-2.1-pro` `context=1024000, output=256000` 的两档 `1000000/1024000` 都读 `1M`）；前端的 `drawsLabel` 把两档标签都隐藏（滑块仍可拖到），select 若照抄会丢掉 ceiling 这一档。

### process 层持久化

- `pkg/process/llm_models.go:486-550` 的 `LLMModelInput` 已有 `CapContextWindow *int64`、`CapMaxOutput *int64`，但语义是 `nil` 保留旧值：`UpsertLLMModel` 更新分支（`:639-646`）只在非 nil 时覆盖，**无法把旧 override 清回 catalog 默认**。`state.LLMModelStore.Update` 已能把指针 nil 写成 SQL NULL（`pkg/state/config_store.go:815,827`）。
- `pkg/process/setup.go:14-63` 的 `Options` 没有 token limit 字段；`Execute`（`:145-233`）把 Options 映射为 `LLMModelInput`。

## Approach

### 1. TUI 用「固定档位选择页」对齐 VS Code 滑块

终端没有可对齐的横向 range 控件；最贴近且符合现有 `/connect` 页面的做法是两页固定档位选择器（与 `Default reasoning effort` 页同一 `SetupSelector.Select` 契约，**不要用数字输入，不新增选择器方法**）：

- 页面标题：`Context window\nChoose the context window for <model>.` 与 `Max output\nChoose the max output for <model>.`（`<model>` 用 `s.modelDisplayLabel()`，与 effort 页一致；英文沿用 VS Code 标签）。
- 选项：按升序排列的**可见档位**标签（`capTokenLabel` 取整结果，如 `4K/16K/33K/64K/128K`）；**没有 Default/Unset 项、没有额外说明行**。
- 默认光标：流程已答值（同一 identity）→ 已存 row 的 override（吸附到最近可见档）→ 官方 resting 档。

纯函数直接移植 VS Code 语义（放在 `pkg/tui/setup.go`，`cap...` 前缀避免与现有 `formatTokensCompact` 混淆）：

- 常量 `capLadder`、`capNice`、`capDefaultMax = 1_000_000`。
- `capTokenLabel(int64) string`：精确复刻 JS `tokenLabel`（`>=1M` 先 `*10` 再 round 再 `/10`，整数省 `.0`；`<1M` 为 `round(v/1000)K`；`448 → 0K` 也按原样保留）。Go 正数用 `math.Round`，与 JS `Math.round` 对正数一致。
- `capEffectiveOutput(catalog) int64`：声明了 maxOutput 就用它，否则 `min(1_000_000, contextWindow ?? 1_000_000)`。
- `capOfficialValue(kind, catalog) int64`：**显式定死**——context 有声明取声明，否则 `1_000_000`；output 取 `capEffectiveOutput`。它就是“不写 override 时的有效默认值”的比较基准。
- `capNiceFloor(value) int64`、`capBaseStopsFor(kind, catalog) []int64`：与前端 `stopsFor` 完全同式（含 `min >= max -> [max]`）。
- **TUI 对 `stopsFor` 的适配（保证 Select 是全函数且不丢 ceiling / 语义不骗人）**：
  1. 在 base stops 之后，若 `official` 不在其中（前端 `official > min` 条件会漏掉低于地板的官方值），**把 `official` 插入并按升序排序**。于是每个模型都至少有一档且 official 永远在列表里；`gemini-2.0-flash` 得到 `[8192,32000,64000,256000,1000000,1048576]`，默认停在 `8K`（真实默认），用户主动选 `32K` 才写 32000 override，不会把低于地板的官方值静默抬到 floor。
  2. `capVisibleStops(kind, catalog)` 返回 `[]capStop{Label, Value}`。按 `capTokenLabel` 把升序 stops 分组（同标签必连续）：**每组只保留一个成员——组内包含 official 就保留 official；否则保留组内最高档（最后一个，即 ceiling/floor 侧的端点）**。这保证标签唯一、可见档永不为空（official 必然可见）、且重复标签不会把 ceiling 从 select 里丢掉。例：`context=1024, maxOutput=1` → stops `[1,1000,1024]`，可见 `0K:1`（official）+ `1K:1024`；`context=1048576, maxOutput=8192` → 可见 `8K:8192`（official）+ `32K/64K/256K/1M:1048576`（`1000000` 与 `1048576` 同为 `1M`，留 ceiling）；`context=1024000, maxOutput=256000` → 可见 `32K/64K/256K/1M:1024000`；`context=128000, maxOutput=16384` → 同标签组含 official，留 `16K:16384`，固定 `16000` 让位。**这与前端 `drawsLabel` 对“同标签组不含 official 时两档都不画标签”不同，是 TUI select 的必要适配**：滑块不画标签仍可拖到该档，select 没有不可见选项。
- `capRestIndex(visible)`：official 在可见档中的下标（official 必在可见档）；`capStopIndex(visible, value)`：在**同一份可见档列表**上取精确/最近档（距离相等取较小下标）。**默认光标、选择映射、`restIndex/stopIndex` 全部只在最终传给 `Select` 的可见列表上取下标**，不得混用全档下标。
- `capVisibleStops` 的标签→value 映射必须唯一；`Select` 返回的标签查不到时**返回 error（`unknown context window %q` / `unknown max output %q`），不得兜底选第 0 项**（与 `promptDefaultEffort` 的 `unknown reasoning effort` 一致；fakeSelector 顺序脚本错位会立刻暴露）。

### 2. 页面位置、身份与默认光标

- 新增常量 `setupPageContextWindow`、`setupPageMaxOutput`，只进入 `withKeyedModelPages()`，顺序固定为：

  `… → Default reasoning effort（若有）→ Context window → Max output → Supported inputs → Test connection? → Subagents → Review`

  （form 里 context/max 紧跟 default effort；TUI 保留 effort → inputs 的既有顺序，只把两页插在 effort 之后）。`pageAfterEffort()` 的首个后续页改为 `setupPageContextWindow`（其次 `setupPageMaxOutput`，再 `Inputs/Connection/Subagents`）。
- 订阅流的 `withEffortPage()` 不加这两页，`options()` 订阅分支保持不动。
- `llmSetup` 增加两套答案状态（每页一个 `capPageAnswer`）：`stop int64`（页面光标/最后选择的可见档）、`value int64`（答案代表的有效值，供 review/保存判断）、`mode`（`clear` / `override` / `keepStored`）、`answered bool`、`identity string`。identity 用 `target.key() + "\x00" + target.CatalogProvider`（改 provider/model/baseURL/apiPath/catalog provider 都让旧回答失效；`setChoice` 整体重建结构自然清空）。
- 每页先读 `storedRow()`（出错照 `promptDefaultEffort` `return false, err`），获取已存 override（`row.CapContextWindow` / `row.CapMaxOutput`），但**默认能力值只来自 catalog lookup**。默认光标优先级：
  1. 本流程已答且 identity 相同 → 光标回到上一条答案的 `stop`；
  2. 否则 row 有非 nil override → 光标落在 `capStopIndex(visible, *row.CapX)`（最近可见档），记住 `storedSnap` 与该原始值；
  3. 否则 → official index（官方 resting 档）。
- **保留已存 override（accepting the default must not silently rewrite it）**：一次选择最终按下列顺序归类（`clear → value = official`，`override → value = 所选档值`，`keepStored → value = row 原始 stored 值`）：
  1. 本流程已答且所选 `stop` 与上一条答案的 `stop` 相同 → 沿用上一条答案的 mode/value（重复 Enter 不改变语义）；
  2. **所选档 == official**：
     - 若 row 有非 nil override、`storedSnap == official` 且 **stored 原始值 > official** → `keepStored`（`value` = 原始 stored 值，官方值与旧值取最大值，owner 2026-12-20 裁决）；
     - 否则 → `clear`（`value` = official；旧 row 的 override 等于或小于官方值、与 official 同标签如 1000000 vs 1048576 都显示 `1M`、或吸附到官方档但标签不同如 120000 吸附 131072 显示 `131K` 且官方值更大时，都清回官方默认）；
  3. row 有非 nil override、原始 stored 值 != official、所选档 == `storedSnap`、所选档 != official、且 `capTokenLabel(stored) != capTokenLabel(所选档)` → `keepStored`，`value` 记**原始 stored 值**（不依赖本页此前是否答过：先选走再回到 storedSnap 也恢复保留原值）；options 两个字段都不设，`LLMModelInput` 的 nil-preserve 契约原样保留旧 row 值。例：output 50000 吸附到非官方档 64K 显示（标签 `50K` vs `64K` 不同），接受后保留 50000；若 stored 与所选档显示成同一标签则不得走 keepStored；
  4. 其它情况 → `override`，`value` = 所选档的精确 token 数。
- **与 VS Code 的有意差异（如实记载）**：(a) 当 catalog 未声明该项（`contextWindow` 或 `maxOutput` 都可能）时，VS Code 只有“从未触碰”才不写 override，触碰后再回到 rest 会写显式 override；TUI 的 Select 没有“触碰历史”，停在默认档一律不写 override（合理取舍，不会钉死默认值）。catalog 已声明时两者一致（回到官方值都不写 override）。(b) 前端滑块会把同标签且不含 official 的固定档位只藏标签、仍可拖动；TUI 保留该组最高档作为唯一可见选项，确保 ceiling 可达。(c) 吸附到官方档的旧 override（如 1000000 vs 1048576 都显示 `1M`，或 120000 吸附 131072 显示 `131K`）选择该官方档时按 owner 裁决取官方值与旧值的最大值：官方值较大则 clear 回官方值（避免清不掉），旧值较大则保留旧 override；若旧值大于官方值但取整标签相同（如 1010000 vs 1000000 都显示 `1M`），按 owner ④ 的“取最大值”优先于 ① 的同标签规则，保留旧值；VS Code 滑块在同样选择下会写 stops[i] 并与 catalog 比较而不发送 override（即 clear），TUI 这里按 owner 裁决有意保留更大的旧值。

### 3. 保存语义：clear / override / keepStored

`llmSetup.options()` 的 custom 与 API-key 分支：

- 取得当前 identity 的已答 `capPageAnswer`（没有答过则两个字段都不动，保持非交互调用者“nil 保留旧值”的契约）。
- `mode == clear` → 设置对应 clear 标志，把该列清回 catalog 默认；
- `mode == override` → 设置 `CapContextWindow` / `CapMaxOutput` 指针为所选 token 数；
- `mode == keepStored` 或未答 → 两个字段都不设（保留 row 旧值）。

持久化改动最小且不破坏既有调用者：

- `process.Options` 增加 `CapContextWindow *int64`、`CapMaxOutput *int64`、`ClearCapContextWindow bool`、`ClearCapMaxOutput bool`（nil + false = 保持旧行为）；注释写明非 nil 与 clear 同时出现时非 nil 优先。
- `LLMModelInput` 增加 `ClearCapContextWindow bool`、`ClearCapMaxOutput bool`；`UpsertLLMModel` 更新分支：`CapContextWindow != nil` 照旧覆盖，否则 `ClearCapContextWindow` 为真时把 `row.CapContextWindow = nil`（max output 同理）。创建分支忽略 clear（新行本来就是 nil）。
- `process.Execute` 把 Options 原样映射到 `LLMModelInput`（值复制一份指针，否则透传 clear）。
- 所有 options 构造层测试（非 nil 优先于 clear、新行带 clear 仍为 nil、未答既不清也不覆盖）都要有断言。

### 4. Review 与日志

- `reviewFacts()` 的 custom 与 API-key 分支各加两行 `{Label: "Context window", Value: capTokenLabel(value)}`、`{Label: "Max output", Value: capTokenLabel(value)}`，放在 capability/effort 行附近；订阅流保持 listing 的 `Model data` 行不动。value 取当前 identity 已答答案的 `value`（`clear/override` 用保存值，`keepStored` 用旧 row 原始值）；未答（仅单测直接调用）按 `capOfficialValue` 展示。
- 页面选择记日志 `llmsetup.context_window.selected` / `llmsetup.max_output.selected`（model/endpoint/value/mode），沿用 `logPromptChoice` 风格。

### 不变量

- 不改 `frontend/`、`editors/vscode/`、`pkg/gateway/`、`pkg/state/`、`pkg/llm/`、`pkg/subscription/`、`pkg/config/`；不新增 schema 迁移。
- `formatTokensCompact` 及订阅流/其它页面行为不变。
- 现有非交互 `process.Execute` 调用者（不填新字段）保持“nil 保留旧值”。
- API key 与自定义流永远经过两页；订阅流永远不经过；Esc 回退不写任何值；可见 options 永不为空、标签唯一、未知标签报错。

## Files to change

| 文件 | 改动 |
| --- | --- |
| `pkg/process/llm_models.go` | `LLMModelInput` 增加两个 clear 布尔；`UpsertLLMModel` 更新分支支持清回 nil（并更新 Cap 字段注释） |
| `pkg/process/setup.go` | `Options` 增加两个值与两个 clear 字段；`Execute` 原样映射到 `LLMModelInput` |
| `pkg/process/llm_models_test.go` | clear/保留/优先级持久化测试 |
| `pkg/process/setup_test.go` | `TestExecuteModelTokenLimits`：新行写入、更新替换、clear 清除、未命名保留、value+clear 优先级 |
| `pkg/tui/setup.go` | 新页面常量/分派/`withKeyedModelPages`/`pageAfterEffort`；cap 纯函数（含 official 补档与可见档保证）；catalog defaults；两页 prompt；capPageAnswer 状态；`options()` clear/override/keepStored；`reviewFacts()` 两行；日志 |
| `pkg/tui/setup_test.go` | 新纯函数/页面/端到端测试；更新受页面插入影响的现有脚本、页面序列与回退期望 |

## Commands you will need

**注意**：`go test -run` 是 RE2，单引号里直接写 `|`；不要写 `\|`（那会匹配字面量竖线导致 `[no tests to run]` 的假绿）。聚焦命令必须带 `-v` 并确认输出里实际出现目标测试名/`--- PASS`，出现 `[no tests to run]` 视为失败。

```bash
BASE=02403dacda75aa5a6d137f1911012a8691f8eb25
git diff --stat "$BASE" -- pkg/tui/setup.go pkg/tui/setup_test.go pkg/process/setup.go pkg/process/setup_test.go pkg/process/llm_models.go pkg/process/llm_models_test.go
gofmt -l pkg/tui/setup.go pkg/tui/setup_test.go pkg/process/setup.go pkg/process/setup_test.go pkg/process/llm_models.go pkg/process/llm_models_test.go

# process 聚焦（必须看到 TestExecuteModelTokenLimits 等 --- PASS）
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/process -run 'TestExecuteModel(TokenLimits|DefaultEffort|Inputs)|TestUpsertLLMModel' -count=1

# TUI 聚焦（必须看到 TestTUI... / TestOnboard... 等 --- PASS）
CGO_ENABLED=1 go test -tags fts5 -v ./pkg/tui -run 'Test(TUI|Cap|KeyedFlows|APIKeyFlow|APIKeyTest|CustomModelFlow|Onboard|SelectLLMProvider|SetupPickModel|PromptMainLLMSetup|InputsAnswer|ConnectDefaultEffort|SubagentPageDefaults|ConfigureEffortPage|ConfigureReviewEndpointChanged)' -count=1

# 全量门禁（Step 4 以 TUI 全量为准，避免聚焦正则漏测）
CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/process -count=1
CGO_ENABLED=1 go test -tags fts5 ./pkg/architecture -count=1
CGO_ENABLED=1 go vet -tags fts5 ./pkg/tui ./pkg/process
```

期望：`git diff --stat` 空（基线检查）；`gofmt -l` 空；聚焦命令 `ok` 且 `-v` 输出里实际出现新测试名（`TestTUI...` / `TestExecuteModelTokenLimits` 等）和 `--- PASS`（无 `[no tests to run]`）；**Step 4 收尾必须跑完整 `./pkg/tui`（约 4 分钟）全绿**，不能只靠聚焦正则；process/architecture 全量 `ok`；vet exit 0 静默。

## Steps

### Step 1 — process 层支持“写 override / 清回默认”

1. `pkg/process/llm_models.go`：
   - `LLMModelInput` 增加 `ClearCapContextWindow bool`、`ClearCapMaxOutput bool`；注释写清与 `*int64` 的优先级（非 nil 值优先；clear 仅在对应值 nil 时生效）以及 `nil + false` 保持旧值。
   - `UpsertLLMModel` 更新分支把现有 `if in.CapContextWindow != nil { … }` 扩成 `else if in.ClearCapContextWindow { row.CapContextWindow = nil }`，max output 同理。
2. `pkg/process/setup.go`：`Options` 增加同名字段（值两个指针 + clear 两个 bool），`Execute` 在构建 `LLMModelInput` 处复制：非 nil 值复制一份指针，否则 clear 为真则置对应 clear；create 路径无需额外处理。
3. Step 1 验证：新增 process 测试（见 Test plan）后运行 process 聚焦命令，期望全 PASS。

### Step 2 — 在 `pkg/tui/setup.go` 实现并测试纯档位函数

1. 按 Approach 添加 `capTokenLabel`、`capEffectiveOutput`、`capOfficialValue`、`capNiceFloor`、`capBaseStopsFor`、`capStopsFor`（base + 强制补 official）、`capVisibleStops`（返回带 value 的唯一可见档，永不为空）、`capRestIndex`/`capStopIndex`（只在可见档列表上取下标）。标签→value 查表唯一，选错报错。
2. 写表驱动测试钉死（来自 VS Code 测试的 exact 例子 + 真实边界）：
   - `context=128000, maxOutput=32768`：context 可见标签 `16K/64K/128K`，rest=128000；output 可见标签 `4K/16K/33K/64K/128K`，rest=32768。
   - 无 catalog：context 标签 `64K/256K/1M`，rest=1M；output 标签 `16K/64K/256K/1M`，rest=1M。
   - `context=4000, maxOutput=50000`：output 最后/rest 标签 `50K`。
   - `context=16384` 无 maxOutput：output rest 标签 `16K`。
   - `context=128000, maxOutput=16384`：output 可见标签只有一个 `16K`，且 value 是 `16384` 不是 `16000`。
   - 小值 `context=448`：单档 `[448]`，`capTokenLabel(448)=="0K"`。
   - **同标签双档边界** `context=1024, maxOutput=1`：stops `[1,1000,1024]`，可见档 `0K:1`（official）+ `1K:1024`，rest=1；`context=16384` 无 maxOutput：output 可见 `1K/4K/16K:16384`。
   - **低于地板的 official** `context=1048576, maxOutput=8192`：stops `[8192,32000,64000,256000,1000000,1048576]`，可见档 `8K:8192`（rest）+ `32K/64K/256K/1M:1048576`；选 `32K` 才是 override。
   - **重复标签不等于丢 ceiling** `context=1024000, maxOutput=256000`：可见档 `32K/64K/256K/1M:1024000`，最后/天花板可取。
   - nearest tie 取小下标；`capStopIndex` 用可见档计算；标签→value 映射唯一。
3. Step 2 验证：运行 TUI 聚焦测试的 cap 子集，期望全 PASS。

### Step 3 — 接入两页、答案、保存与 review

1. `pkg/tui/setup.go`：
   - 页面常量、`run()` 分派、`withKeyedModelPages` 插入两页、`pageAfterEffort` 更新；订阅流 `withEffortPage` 不加。
   - `llmSetup` 加两套 `capPageAnswer`（`stop/value/mode/answered/identity`）；identity 含 catalog provider；`setChoice` 既有整体重建保持有效。
   - 新增 `catalogTokenCaps(target)`（唯一 `LookupCatalogFor` 入口）与 `promptContextWindow` / `promptMaxOutput`：读 `storedRow()`（出错返回 err）、算可见档、按“已答 stop > stored override 最近可见档 > official”选默认标签、调用 `s.cfg.Selector.Select(title, labels, defaultLabel)`；用 chosen label 查唯一 map（查不到返回 error），按 Approach 第 2 节规则归档 `clear/override/keepStored`，写日志。Esc/取消返回 `false, nil`，不写答案、不覆盖旧值。`Select` 的 options 永不为空。
   - `options()` 两个 keyed 分支使用当前 identity 答案：`clear` → `ClearCap...=true`；`override` → `Cap...=&value`；`keepStored`/未答 → 两字段都不设。订阅分支不变。
   - `reviewFacts()` custom/API-key 分支加两行事实（`keepStored` 展示旧 row 原始值；未答展示 `capOfficialValue`）；订阅不变。
2. Step 3 验证：此时既有页面序列/脚本测试尚未更新，`go test ./pkg/tui` 会按预期失败（已知红灯留到 Step 4）；本步只跑 `gofmt -l pkg/tui/setup.go` 和 `CGO_ENABLED=1 go build -tags fts5 ./pkg/tui`，确认编译与格式通过后进入 Step 4。

### Step 4 — 新测试与既有测试更新

1. 在 `pkg/tui/setup_test.go` 新增 focused 测试（见 Test plan）。
2. 更新受两页插入影响的既有测试：
   - 精确页面序列：`TestKeyedFlowsAskTheInputsThenTheConnectionTest`、`TestAPIKeyFlowAsksTheInputsBeforeTheConnectionTest`、`TestOnboardEscGoesBackAPage`（`7597` 的整串页面断言与 `7602` 的 `selectDefaults[3]` 下标都要改），补 `Context window → Max output` 并按新回退链更新 `backAt`/默认档断言。
   - `TestConfigureEffortPageSkipsWhenTheModelWithNoLevels`（`5348`）：两处 `pageAfterEffort(...) == setupPageInputs` 改为 `setupPageContextWindow`。
   - 脚本化选择：`grep -n 'subagentsNo\|subagentsYes\|backAt\|selects:' pkg/tui/setup_test.go`，凡是 **API key / custom** 流程且在后续页面还 script 了答案（常见为 `subagentsNo/Yes`）的，按新顺序插入两页答案：有 effort 页的插在 effort 答案后，无 effort 页的（如 `toggle-model` 那组）插在模型答案后；优先使用该 fixture 的默认标签，避免无意钉 override。已知 fixture rest 标签：`useSetupTestCatalog` 的 `openai/gpt-5.5` → `272K/128K`，`anthropic/claude-sonnet-4-6` → `200K/64K`；`installEffortTestCatalog`（无 limit）与未知 custom 模型 → `1M/1M`。脚本耗尽即自动接受默认的 `Select` 行为保持不变，不要给 cap 页换 `SelectRich`。订阅流脚本不动。
   - 必须逐一检查并更新的 keyed/custom 测试（不要只靠 grep 碰运气）：`TestConnectDefaultEffortAllGroups`（`:5582/:5641/:5686`）、`TestConnectDefaultEffortUsesSelectedIdentity`（`:5907/:5928/:5992/:6012`）、`TestConnectDefaultEffortProbeAndSession`（`:6292`）、`TestSubagentPageDefaultsToTheStoredSwitch`（`:3667`）、`TestAPIKeyTestConnectionFailureSavesNothing`、`TestInputsAnswerIsSavedOnTheRow`、`TestSetupPickModelFallsBackToTypingWhenTheProviderListsNothing`、`TestPromptMainLLMSetupPersistsReasoningEffort`、`TestPromptMainLLMSetupEffortPageEscAnswersNothing`（及其它从 effort 页 Esc/回退后进入新页的测试；`fakeSelector` 脚本耗尽会接受默认，`wizardSelector` 不会，逐一确认）。
   - 页面回退/重问测试：`TestConnectDefaultEffortNavigation`、`TestConfigureEffortPageSkippedLeaksNoStaleAnswer`、`TestConfigureReviewEndpointChangedReasksTheLevelForAModelWithLevels`（endpoint 重问后同样经过两页）等，更新期望页面字符串/次数与脚本答案。
   - `wizardSelector.Select` 在脚本耗尽时返回 `false`，所以 onboarding/选择器流程必须补齐两页脚本答案：明确检查并更新 `TestOnboardPickModelListsTheProvidersModels`（`selects: {"OpenAI","gpt-5.5-mini",subagentsNo}`）、`TestOnboardConfiguresLLMWhenMissing`、`TestSelectLLMProviderUsesSelectorLabels`（`{"Anthropic","claude-sonnet-4-6","high",subagentsNo}`）以及 `TestOnboardEscGoesBackAPage`。
3. Step 4 验证：先跑 TUI 聚焦命令并确认输出出现新测试 `--- PASS`；再跑完整 `CGO_ENABLED=1 go test -tags fts5 ./pkg/tui -count=1`（约 4 分钟）必须全绿；`gofmt -l` 为空。
4. （若本机可运行交互 TUI）用隔离 home 走一次 `/connect` 的 API key/custom 流程，确认真实渲染的两页标题、档位标签、默认光标与 Review 两行正确且 Esc 可回退，记录终端输出/截图路径；无法在本环境运行则在回报中如实注明，不阻塞自动化门禁。

### Step 5 — 全量门禁与索引

1. 运行 process 全量、architecture、vet（见 Commands）；若 Step 4 之后没有再改 `pkg/tui` 代码，复用 Step 4 已通过的 TUI 全量结果，否则重跑 `./pkg/tui` 全量（约 4 分钟）。
2. 检查 `git diff --stat` 仅包含 Files to change 的六个源码/测试文件（`plans/README.md` 的 551 索引行是唯一允许的 plans 改动，不计入这六个文件；其它 plans/tool WIP 在开工前已存在，不算本计划改动）；若有越界源码文件在本步之前停下上报。
3. `plans/README.md` 已由规划轮在表尾新增 551 行：收尾只按执行/评审结果更新该行 Status（若评审方维护索引则跳过），不要重复新增行，不要动并行会话的 548/549/547/550 行。

## Test plan

### `pkg/process/llm_models_test.go`

- 新增 `TestUpsertLLMModelClearsStoredTokenLimits`：seed 同时带 window/output；只清 window → window=nil、output 保留；再清 output → 都为 nil；带 value + clear 同时出现时 value 生效；clear 在新建行上不产生值或错误。
- 现有 `TestUpsertLLMModelWritesAndKeepsTheListingsCapabilities` 保持通过（nil 仍保留）。

### `pkg/process/setup_test.go`

- 新增 `TestExecuteModelTokenLimits`：
  - 新行写入 `CapContextWindow=128000`、`CapMaxOutput=32768`，读回 DB row 两列有值；新行即使带 clear 字段也仍为 nil/正常写入。
  - 已有行用新值替换两列。
  - `ClearCapContextWindow` 只清 window、保留 output；`ClearCapMaxOutput` 清 output。
  - Options 同时给值和 clear 时非 nil 值优先（写值，不清）。
  - 都不命名时旧值保留（与现有 nil 语义一致）。

### `pkg/tui/setup_test.go`

- 纯函数表测试（Step 2 全部 cases；额外覆盖 min>=max、official 低于地板、同标签双档保留 ceiling、nearest tie 取小下标、可见档去重后 value 不乱、标签映射唯一）。
- `TestTUIKeyedFlowAsksContextWindowThenMaxOutput`：API key 全流程页面顺序含两页且位于 effort 与 inputs 之间；默认选项列表/默认光标符合 `context=128000, output=32768` 例子；选择 `64K` 后 options 带 `CapContextWindow=64000`、max 页按默认归档（clear 或按 fixture 的预期）；review facts 显示两行。
- 另设 `TestTUICapsUnansweredOptionsLeaveStoredRowAlone`：直接调 `llmSetup.options()`、不跑两页，断言 `CapContextWindow/CapMaxOutput` 为 nil 且两个 clear 为 false（不覆盖旧值）。
- `TestTUICustomFlowUsesCatalogProviderForTokenCaps`：custom `catalogProvider=alibaba` + catalog lookup 命中 `alibaba/<model>`；验证使用 `LookupCatalogFor` 同 gateway；selector 选官方值 → clear（经 Execute 后 row 两列 nil），选非官方档 → row 存 override。
- `TestTUIContextWindowAndMaxOutputClearOldOverride`：seed 行已有 `CapContextWindow=64000, CapMaxOutput=32768`，catalog `128000/32768`；重跑 keyed 流程，两页默认光标分别开在 `64K` / `33K`；都选回官方值后 `process.Execute`，读回 row 两列为 nil（旧 override 被清）；再跑一次选 `64K`/`16K`，读回 row 为 `64000`/`16000`。
- `TestTUICapsKeepStoredOverrideNotInStops`：row 存 output=50000（catalog context=128000，无 maxOutput；可见档 `4K/16K/64K/128K`），页面默认光标吸附 `64K`（标签 `50K` vs `64K` 不同），直接接受默认 → options 不写任何字段，`process.Execute` 后 row 仍为 50000（不被吸附值 64000 覆盖）；在页面上先改选 `16K` 再选回 `64K`（storedSnap）后确认，最终仍为 keepStored 50000；review 展示 `50K`。
- `TestTUICapsLabelCollisionClearsStoredOverride`：row 存 `CapContextWindow=1000000`、catalog context=1048576 无 maxOutput（context 可见档 `128K/256K/1M:1048576`，storedSnap 是 official 1048576，与 1000000 都显示 `1M`，官方值更大）；直接接受默认 → 走 clear（`ClearCapContextWindow=true`，`process.Execute` 后 row 列为 nil），review 展示 `1M`。
- `TestTUICapsSnapOfficialTakesMaxOfStoredAndOfficial`：row override 吸附到官方档时按官方值与旧值取最大值——(a) `CapContextWindow=120000`、catalog context=131072（可见 `16K/64K/131K`）→ 若选官方 `131K` 则 clear 回 131072（官方值大）；(b) `CapContextWindow=150000`、catalog context=131072（storedSnap 同为 `131K` 官方档，旧值大）→ 选 `131K` 走 keepStored 保留 150000（options 不写字段、Execute 后 row 仍为 150000，review 展示 `150K`）；(c) `CapMaxOutput=5000`、catalog output=8192（storedSnap 为 `8K` 官方档，官方值大）→ clear 回 catalog 8192；(d) 窄带：stored=1010000、catalog official=1000000（同标签 `1M`，旧值大）→ keepStored 保留 1010000（owner ④ 优先于 ①）。
- 运行期消费断言（防止写错列/投影不生效）：在 override 写入后，把 `row.ConfigRow()` 经 `appcfg.ProviderFromModelRow` 断言 `MaxOutputTokens == override`，并用 `llm.OutputTokenCap(row.Provider, row.Model, rowVal)` 断言 override 生效；context 则通过 `state.ModelOverrideFromCaps` + `llm.SetModelOverrides` 安装后断言 `llm.LookupRow(row.ID, row.Provider, row.Model)` 的 `ContextWindow == override`（cleared 时回到 catalog 值）。**测试必须 `t.Cleanup(func(){ llm.SetModelOverrides(nil, nil) })`**，避免全局 override 泄漏影响同包其它 LookupRow 测试（先例见 `pkg/llm/catalog_test.go:461`）。
- `TestTUIContextWindowDefaultsWithoutCatalog`：stub catalog lookup 未命中（或空 catalog）；两页选项分别为 `64K/256K/1M` 与 `16K/64K/256K/1M`；直接接受默认→两个 clear 标志（或 row 两列 nil），无 override 落库。
- `TestTUIMaxOutputCeilingAboveContextWindow`、`TestTUIDuplicateTokenLabelsKeepOfficialValue`、`TestTUIOfficialOutputBelowFloorIsSelectable`、`TestTUITokenLabelDuplicateKeepsCeiling`：用 `4000/50000`、`128000/16384`、`1048576/8192`、`1024/1` 与 `1024000/256000` 例子验证可见选项、默认档与选中映射；低于地板例子确认默认 `8K` 接受走 clear（不会把 8192 变成 32000 override），重复标签例子确认 ceiling 仍可选。
- `TestTUICapsIdentityResetsOnModelOrEndpointChange`：对同一 setup 先答 cap 值，改 model 或 endpoint（或 catalog provider）后回到页面，默认光标回到新目标官方 rest，不继承旧答案。
- `TestTUISubscriptionFlowSkipsTokenCaps`：订阅 flowPages 不含 `setupPageContextWindow/setupPageMaxOutput`，现有订阅脚本与 `Model data` review 行不变。
- `TestTUICapsUnknownLabelErrors`：把错位脚本值（如 `subagentsNo`）喂给 Context window 页，断言返回 error（不是兜底第 0 项）。
- 更新所有既有 API-key/custom full-flow 脚本与精确页面序列断言（见 Step 4）。

## Done criteria

- API key 与自定义模型 `/connect` 流程固定出现 `Context window`、`Max output` 两页，顺序在 default effort 之后、supported inputs 之前；订阅流不出现。
- 两页的档位、标签、取整、默认 resting 档、去重规则、ceiling 规则与 `ModelCapsFields.vue` 一致，且 TUI 对“低于地板 official 可选中 / 同标签保留 ceiling / 可见档不可能为空”的适配由表测试钉死；文档列出的所有例子通过。
- 选中官方 resting 档不写 override 并清除旧 override；选中其它档写显式 `CapContextWindow` / `CapMaxOutput`；旧 row 的非档位 override 在选择 storedSnap 且标签不同时保留（keepStored）不被吸附值改写；旧 override 吸附到官方档时按 owner 裁决取官方值与旧值的最大值（旧值大保留、官方值大 clear）；读回 state DB row 并断言运行期投影/查询实际消费该值。
- 可见 options 永不为空、标签唯一；未知标签返回 error；`storedRow()` 错误向上返回。
- `reviewFacts()` 在 keyed/custom review 中列出两行选中值；订阅 review 不变。
- 六个 in-scope 文件之外无生产改动；`gofmt -l` 空；process 全量、TUI 全量、architecture、vet 全绿。

## STOP conditions

- 漂移检查发现 in-scope 文件内容与基线不一致（先确认是否并行会话改动，协调后再执行；不得覆盖）。
- 任何实现需要修改 `pkg/gateway`、`pkg/state`、`pkg/llm`、`frontend/`、`editors/vscode/` 或新增 schema 迁移。
- 无法保证可见档非空且标签唯一，或无法在不丢语义的前提下映射标签→value（停下核对算法，不要兜底或自行发明选项）。
- 聚焦命令输出 `[no tests to run]` 或没有实际命中新测试（视为失败，修命令或补测试，不要当成通过）。
- 全量 `pkg/tui` / `pkg/process` 出现与改动无关的失败（先确认基线是否同样失败并如实上报，不修范围外文件）。

## Maintenance notes

- 这两页的算法是 `frontend/src/components/models/ModelCapsFields.vue` 的 Go 语言镜像（常量 `LADDER/NICE/DEFAULT_MAX`、`effectiveOutput/tokenLabel/niceFloor/stopsFor/drawsLabel`）；以后 VS Code 滑块语义变化必须同步修改 `pkg/tui/setup.go` 的 `cap...` 纯函数与表测试。
- TUI 相比滑块的有意适配（已写入 Approach）：把低于地板的 official 值也放进可选档；同标签固定档位保留组内最高档（组内含 official 则留 official）以免丢 ceiling；Select 无“未触碰”状态，停在默认档即不写 override。不要把它们误改回滑块的无标签/触摸语义。
- `keepStored` 模式有两条来源：①所选非官方档 == storedSnap、原始 stored 值 != official、且 `capTokenLabel(stored) != capTokenLabel(所选档)`（例 output 50000 显示 `50K`、吸附档 64K 显示 `64K`）；②所选官方档且 storedSnap == official、原始 stored 值 > official（owner 2026-12-20「官方值与旧值取最大值」裁决）。其余选官方档且官方值 >= 旧值时走 clear；不要简化成“非 official 一律写 override”，也不要无条件 keepStored。
- 不要复用或改动 `formatTokensCompact`：它服务其它 TUI 展示，大小写/小数规则与 VS Code 表单标签不同。
- 订阅行仍由 listing 能力驱动；如果将来 owner 要求登录模型也能在 `/connect` 中改 token limits，应走单独计划（需要处理 listing 与 override 的优先级展示），不要在本计划上扩写。
- `process.Options`/`LLMModelInput` 新增的 clear 标志只用于把行从 override 清回 catalog 默认；nil + false 保留旧值的契约不变，非交互调用者不受影响。

## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑复核）
- **Worktree / branch**: `.worktrees/exec-551-tui-connect-token-limits` / `exec-551-tui-connect-token-limits`
- **Base commit**: `545076c05df3ea2db7ef470162305d93d617e9ef`（执行起点）；合并前 rebase 到 `2c2fa381`（dev，含 548/549 文档提交）
- **Executor commit**: `5245034f` — `feat(connect): ask context window and max output in the TUI model setup`（原 worktree commit `77a13ad3`，rebase 后）
- **Merge**: 已按 owner 指令 ff-only 合入 dev：`2c2fa381..5245034f`（未 push）；worktree 与分支 `exec-551-tui-connect-token-limits` 已删除；rebase 后复跑 focused process/tui ok
- **Tasks**:
  - Step 1 process clear/override contract — done
  - Step 2 cap pure functions + table tests — done
  - Step 3 pages wired into keyed/custom flows, answers/save/review/log — done
  - Step 4 new tests + existing flow/test updates — done；Step 4.4 交互 TUI 实跑 **未做**（执行环境为非交互自动化；自动化测试已覆盖两页选项、默认光标、回退、Review 与持久化）
  - Step 5 全量门禁 + scope check — done
- **Deviations**:
  - 新 worktree 为构建/测试复用了主 worktree 的 gitignored 原生依赖：`third_party/libtokenizers`、`third_party/pdfium` 建符号链接；`pkg/gateway/dist` 复制 `assets/ favicon.svg index.html` 供 architecture 的 `TestWebBuildLoadsNoExternalAsset` 使用（均未提交；worktree `git status --porcelain` 为空）。
  - 运行 `go test` 时工具自动改写的 `go.work.sum` 已还原，不在提交内。
  - `TestSetupPickModelListsTheProvidersModels` / `TestSetupPickModelFallsBackToTypingWhenTheProviderListsNothing` 的测试环境模型无 catalog limit 且无 effort 档位，因此两页脚本答案按 `1M/1M` 更新，去掉了原先误位的 `low`/`medium`；`TestOnboardEscGoesBackAPage` 的新回退链落点为 Max output 页，断言 Max output 再访默认档为先前所选 `128K`、二次选择 `64K` 落到 `entry.MaxOutputTokens`，effort 断言改为已选 `high`。
  - TUI 对 `stopsFor` 的两处适配（below-floor official 单列一档；同标签组含 official 留 official 否则留最高档）已按计划落地并由表测试钉死；`capTokenLabel` 独立实现，未复用 `formatTokensCompact`。
- **Verification run by tech lead (in worktree)**:
  - Drift/scope: `git diff --name-only 545076c0..HEAD` = 恰 6 个 in-scope 文件；worktree 工作区干净；diff 已全文审阅（含新增测试断言）。
  - `gofmt -l` 六个文件：输出空。
  - Focused process: `CGO_ENABLED=1 go test -tags fts5 -v ./pkg/process -run 'TestExecuteModel(TokenLimits|DefaultEffort|Inputs)|TestUpsertLLMModel' -count=1` → ok（`TestExecuteModelTokenLimits` 等全部 PASS）。
  - Focused TUI: `CGO_ENABLED=1 go test -tags fts5 -v ./pkg/tui -run 'Test(TUI|Cap|KeyedFlows|APIKeyFlow|APIKeyTest|CustomModelFlow|Onboard|SelectLLMProvider|SetupPickModel|PromptMainLLMSetup|InputsAnswer|ConnectDefaultEffort|SubagentPageDefaults|ConfigureEffortPage|ConfigureReviewEndpointChanged)' -count=1` → `65` 个 `--- PASS`，无 FAIL/无 `[no tests to run]`。
  - Full `./pkg/process`: ok 62.678s。
  - Full `./pkg/tui`: ok 233.657s。
  - `./pkg/architecture`: ok 2.293s。
  - `go vet -tags fts5 ./pkg/tui ./pkg/process`: exit 0 静默。
- **Owner follow-up**: 可选真机交互 TUI 走查。
