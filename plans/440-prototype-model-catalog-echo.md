# 440：434 原型按 models.json 命中模型回显能力，关闭并入思考强度

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步）**：计划写作时仓库 HEAD 为 `fa55dd651253c7e5c5ef1e9820e500d413a0bf76`，当前已前进到其后代（评审时为 `8e914be9`）；HEAD 是其任意后代即可，判据是下面两个文件哈希。工作树里的目标原型已有本会话前置改动，属于本计划基线，不要重做。先跑：
>
> ```bash
> sha256sum plans/434-vscode-add-model-redesign-prototype.html assets/models.json
> ```
>
> 预期分别为：
>
> ```text
> ce7c3603d95ce77facf0fcebb060f3a3e2f94f40bb80d14482ec1a0c450f4944  plans/434-vscode-add-model-redesign-prototype.html
> cd15a68da4b1d4d09e43b0b24e08c56ed680c8c7cd533f588094b3c2eec82c6c  assets/models.json
> ```
>
> 任一哈希不同即 STOP。`assets/models.json` 是本计划的只读数据源，禁止修改。`plans/README.md` 是共享索引，执行时只用 `edit_file` 更新本计划 440 行，不要整文件重写，不要碰 441 等其他行。

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: LOW-MED
- **Depends on**: 434、438 的原型视觉契约；本计划只改原型与计划目录内的生成/验收脚本，不改生产表单。
- **Category**: feature
- **Planned at**: commit `fa55dd651253c7e5c5ef1e9820e500d413a0bf76`，2026-12-05
- **Status**: DONE（2026-12-05 execute＋评审 APPROVE，1 轮修订；原提交 `548ef3a8`＋`a517c23f`，rebase 到 dev 后连同计划 442 于 2026-12-05 ff-only 落 dev `2ef8ef68`，未 push；详见文末 Implementation Status）
- **评审**: 独立 plan 子代理冷读通过；外部 deepseek-v4.1-flash 五轮评审，最后一轮 Verdict 为 approve、无未决问题。前四轮的有效发现已核实并折入（默认值污染、levels 误命中、生产匹配规则、退化目录值、可复跑验收、caption 文案、生成脚本 bootstrap、状态复位、短名称排序、零值口径、缺失输出回退及其封顶、`catalogKey` 语义、手选默认保持、`wasHidden` 读取时机、五元组校验、HEAD 漂移措辞）；第五轮两条改进（`wasHidden` 只对 miss 生效、`grep -q` 静默通过的措辞）也已采纳。owner 已裁决范围、图片来源、匹配规则、输出缺失回退、回退封顶与后续计划时机，见下。

## Why this matters

434 原型目前的能力值来自服务商级的静态演示数据，模型名称变化不会更新这些字段；「允许关闭思考」又是一个独立开关，与「支持的思考强度」分成两个概念。

owner 本轮要求：

1. 「支持的输入」「支持思考模式」「支持的思考强度」「上下文窗口」「最大输出」必须回显 `models.json` 里命中模型的对应字段值。
2. 删除独立的「允许关闭思考」配置项，把「关闭」作为「支持的思考强度」的第一档。
3. `reasoning_options` 的 `values` 含 `none` 才表示允许关闭思考；目录未声明 `none` 时不能额外注入。
4. 该选项显示文案为「关闭」，不是「关闭思考」。
5. 目录未声明 `none` 时，即表示不允许也不支持关闭思考。
6. 目录无命中模型时，在支持的思考强度档位选项里加「关闭」作为第一项。
7. 「已选智谱」预设改用 `glm-5.3`，保留有目录档位时可查看「支持的思考强度」下拉的演示效果。
8. 「支持思考模式」为 false 时，「支持的思考强度」配置项必须隐藏；不支持思考时配置强度档位没有意义。
9. 命中模型缺少 `limit.output` 时，最大输出回退到服务商演示值，再没有则回退 1M；回退值封顶到命中模型的 context。显式 `0` 仍按 `0K` 回显，目录显式 output 大于 context 时按原值回显。

目标是把原型改成可验证的模型级回显，同时保持单文件、离线、无构建工具、无外部请求。

## Owner 裁决（逐字）

1. 「支持的输入、支持思考模式、支持的思考强度、上下文窗口和最大输出都必须回显models.json里的命中模型的对应字段值」
2. 「删掉 『允许关闭思考』这个单独的配置项，作为第一个思考强度档位选项加进 『支持的思考强度』」
3. 「models.json里的命中模型的『reasoning_options』……里的『values』数组里有『none』，即表示允许关闭思考」
4. 「『关闭思考』选项改为『关闭』」
5. 「目录未声明 none 时即表示不允许和不支持关闭思考」
6. 「目录无命中模型，则在支持的思考强度档位选项里加上『关闭』作为第一个档位选项」
7. owner 选择：「已选智谱」预设改用 `glm-5.3`。
8. 「如果『支持思考模式』为false，则『支持的思考强度』配置项必须隐藏，因为如果不支持思考模式，配置思考强度档位就无任何意义」
9. owner 选择：命中模型缺少 `limit.output` 时，最大输出回退服务商演示值，再没有则回退 1M；回退值封顶到 context。

### owner 对评审问题的裁决（2026-12-05）

- **实施范围：只改原型。** 生产 Web/VS Code 表单与聊天档位文案暂不改，另立后续计划。
- **图片来源：`modalities.input`。** 原型按输入模态列表回显，不采用生产代码的 `attachment` 图片语义；这是 owner 明确选择的有意差异。
- **匹配规则：镜像生产。** 完整 key 优先，再按短名称回退；只有自定义模型继续做名称精确和包含关系回退。
- **后续生产计划：本轮后再立。** 不在 440 执行期间增加生产同步计划，先完成并确认原型。

### 对五轮外部评审的回应

- 采纳：默认值污染、`levels` 误命中、生产匹配规则、可复跑验收、生成脚本 bootstrap、状态复位、零值口径、脚本检查方式、`catalogKey` 取目录 id 而非查找 key、手选默认档位保持、`wasHidden` 必须在任何 hidden 赋值之前读取且只对 miss 生效、五元组 `context/output` 类型校验、静态检查顺序、HEAD 漂移措辞与静默命令的预期表述。
- 按 owner 裁决不采纳：本轮同步生产表单/聊天文案，以及图片改用 `attachment`；这两项与 owner 明确选择的“只改原型、`modalities.input`”相反。
- 缺失 output 的回退规则按 owner 选择落地：先服务商值、再 1M，并封顶到 context；目录显式值不封顶。
- 用例 Q 已纠正为 `moonshotai/kimi-k2.5`，与生产 `LookupModel` 的排序结果一致。
- 后续生产同步计划已按 owner 选择推迟到本轮之后，不在 440 中夹带。

## Current state

### 原型现状

文件：`plans/434-vscode-add-model-redesign-prototype.html`

- 服务商数据在 `providers` 数组里带服务商级 `efforts`、`reasoningOff`、`contextWindow`、`maxOutput`。
- 模型名称输入与选择只更新 `#model-name`，没有模型级能力回显。
- 思考强度当前逻辑：

```js
const EFFORT_LEVELS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'];
const EFFORT_LABELS = { none: '关闭思考', minimal: '极低', low: '低', medium: '中', high: '高', xhigh: '最高', max: '极致' };
const EFFORT_CHOICES = EFFORT_LEVELS.filter((level) => level !== 'none');
const effortsKnown = () => Boolean(selectedProvider()?.efforts?.length) || state.ticked.length > 0;
const sourceEfforts = () => (selectedProvider()?.efforts?.length ? selectedProvider().efforts : state.ticked);
const effortOptions = () => {
  const named = sourceEfforts();
  const off = $('reasoning').checked && ($('reasoning-off').checked || named.includes('none'));
  const levels = named.filter((level) => level !== 'none');
  if (off) levels.push('none');
  return EFFORT_LEVELS.filter((level) => levels.includes(level));
};
```

- 独立开关 markup：

```html
<div class="field" id="reasoning-off-field">
  <label class="switch-row"><span>允许关闭思考</span><input class="switch" type="checkbox" id="reasoning-off" role="switch"></label>
</div>
```

- 滑块上限与官方值来自服务商：

```js
const max = provider?.contextWindow ?? DEFAULT_MAX;
const official = key === 'contextWindow' ? provider?.contextWindow : provider?.maxOutput;
```

- `resetForm()` 会写 `$('reasoning-off').checked`；`change` 监听已经处理 `reasoning`，并联动 `syncReasoningOffField()` 与 `syncEffortFields()`。
- `levels` 场景当前使用自定义服务商 + `glm-5`，并写 `state.ticked = ['low', 'medium', 'high']`。这个名称会命中目录，不能继续作为“目录未命中”的手动档位演示。
- `catalog-matched` 与 `catalog-missing` 两个提示元素目前恒隐藏。

### models.json 现状

文件：`assets/models.json`，当前 889 个模型，文件大小 1,156,980 字节。每条模型的关键字段：

```json
{
  "modalities": { "input": ["text", "image", "video"] },
  "reasoning": true,
  "reasoning_options": [
    { "type": "effort", "values": ["none", "low", "high", "xhigh"] }
  ],
  "limit": { "context": 1000000, "output": 262144 }
}
```

只抽取本原型需要的五个字段并数组化后，完整 889 条目录约 68 KB，适合内嵌到单文件原型。不要内嵌描述、权重、URL 等无关字段。

实测退化数据（JSON 显式 0 与 null/缺失分开统计）：

- `limit.context == 0`：16 条。
- `limit.output == 0`：43 条。
- `limit.output` 为 null 或缺失：16 条（其中 11 条 context 小于 1M）；五元组保留为 `null`，读取时回退服务商演示值，再没有则回退 1M，并封顶到命中模型的 context，不归零。
- `limit.output` 为显式 0：43 条，按 `0K` 回显。
- context/output 至少一个为显式 0 或 output 缺失：59 条。
- `limit.output > limit.context`：3 条，例如 `canopylabs/orpheus-v1-english` 的 4000/50000。

### 生产匹配规则（本原型镜像）

依据 `pkg/llm/catalog.go:523-543`、`:722-750`：

1. `JoinProviderModel(provider, model)`：provider 非空时返回 `provider + "/" + model`，即使 model 自身含 `/` 也直接拼接；provider 为空时返回 model。
2. `LookupCatalog(provider, model)` 先对拼接后的 key 调 `LookupModel`：
   - 完整 key 精确匹配，大小写不敏感。
   - 未命中时取 key 最后一段作为短名称，在所有目录 id 的末段中匹配，取排序后第一个。
3. 仍未命中且 provider 是 `custom` 时：
   - 再以 model 本身调 `LookupModel`（完整 key 或短名称）。
   - 最后调 `LookupContaining(model)`，取排序后第一个包含该字符串的 id。
4. 自定义行填写「数据服务商」时，生产 `LookupCatalogFor` 会把该值作为 provider 调 `LookupCatalog`，因此这一路没有 custom-only 的包含回退。

原型保留两个 owner 已确认的目录前缀映射：`qianfan -> baidu`、`byteplus -> bytedance-seed`。`volcengine` 在当前 `models.json` 中没有同名前缀，精确匹配未命中时沿用既有服务商演示值，不伪造目录数据。

### 生产暂不同步的差异

owner 已选择只改原型，因此以下差异是本计划接受并记录的，不是遗漏：

- 生产 `ModelCapsFields.vue` 仍有独立「允许关闭思考」开关。
- 生产模型表单与聊天档位仍显示「关闭思考」。
- 生产在 `reasoning=false` 时未隐藏全部强度字段。
- 生产图片能力读 `attachment`，原型按 owner 裁决读 `modalities.input`。
- 生产滑块把 output 上限压到 context，且没有 0 档；原型按本计划保留目录原值。

438 的“原型与最新生产实现保持一致”在本轮原型迭代上由 owner 的新裁决取代；生产实现留待后续计划，不得在本期顺手修改。

## Approach

### 1. 内嵌完整模型能力快照

在目标 HTML 的主脚本之前增加一个不可执行的 JSON 数据块：

```html
<!-- model-catalog:start -->
<script type="application/json" id="model-catalog">{ ... }</script>
<!-- model-catalog:end -->
```

每条数据使用紧凑元组；`output` 保留 `null`，用来区分“目录未回答”与“目录显式声明 0”：

```text
[inputModalities, reasoning, effortValuesOrNull, context, outputOrNull]
```

示例：

```json
"alibaba/qwen4-max": [["text", "image", "video", "pdf"], true, ["none", "low", "high", "xhigh"], 1000000, 262144]
```

约束：

- 包含当前 `assets/models.json` 全部 889 个模型，不只包含演示模型。
- `effortValuesOrNull` 为 `null` 表示没有 `type: "effort"` 的 `reasoning_options`；有 effort 类型时取其 `values` 去重。
- 图片以及 PDF/视频/音频全部按 `modalities.input`，不加入 `attachment`。
- 数据块前加注释，记录源文件 SHA-256 `cd15a68d...c6c`；生成日期只在源 SHA 变化时更新，源数据不变时重复生成必须字节幂等。
- 不改 CSP，不新增 `fetch`，不读取运行时外部文件，保持 `file://` 直接打开可用。
- 增加可复跑的生成脚本 `plans/440-model-catalog-snapshot.cjs`：写入模式在 marker 完全不存在时，于主 `<script>` 之前创建 marker 与空数据块；marker 只出现一半或出现多组时非零退出，不写文件。已有 marker 时只替换两块 marker 之间的数据，不重写 HTML 其他部分。
- 保留 `qianfan -> baidu`、`byteplus -> bytedance-seed` 映射作为目录前缀意图；当前 889 条数据里这两个短名称没有跨前缀冲突，所以 N/O 验证的是回显结果，不能单独证明映射分支被执行。未来若出现短名称冲突，映射分支才有可见差异。

### 2. 增加统一的命中模型状态与匹配

在主脚本内增加：

- `state.catalogKey`：当前命中的**目录 id**（如 `baidu/ernie-4.5-21b-a3b`、`opencode-go/glm-5.3`），不是查找时拼出的 key（如 `qianfan/ernie-4.5-21b-a3b`、`glm-5.3`）；未命中为 `''`。与生产 `LookupModel` 返回的 `Model.ID` 同义。
- `state.catalogModel`：当前命中的元组；未命中为 `null`。
- `state.catalogScope`：所选服务商与数据服务商组成的重置边界。
- `state.lastEffortSignature`：上一次 `catalogKey + '|' + levels.join(',')` 签名，用于防止隐藏下拉的占位值污染预选。
- `#model-name-wrap.dataset.catalogKey`：当前命中的目录 id，未命中为 `''`，仅作验收/调试可观测属性，不新增可见 UI。
- `catalogProviderForSelected()`：应用上表前缀映射，并对用户输入的数据服务商执行 `trim()` 与去首尾 `/`，与生产保存时的归一化一致。
- `catalogLookupKey()`：按生产 `JoinProviderModel` 规则拼接。
- `lookupCatalogModel(key, allowFallback, rawModel)`：完整 key → 短名称；仅 custom 且数据服务商为空时继续 rawModel 精确/短名称 → 包含回退。
- 排序键只计算一次并缓存，不能每次输入都排序 889 个 key。
- `syncCatalogModel()`：
  - 模型名、数据服务商或所选服务商变化时重新命中。
  - 命中 key 变化、hit→miss，或服务商/数据服务商范围变化时，重置 `state.stored`、`state.ticked` 与四个输入勾选。
  - miss→miss 且范围未变时保留用户手选的输入与档位，不在每次按键时清空。
  - 命中时把目录值写入五项字段；未命中且需要重置时回到既有服务商演示值并清零 inputs。
  - 目录值只在 `reset` 为真时写入。模型名只改了空白或大小写、数据服务商仍解析到同一目录 id 时 `reset` 为假，用户对「支持的输入」与「支持思考模式」的手动修改必须保留（执行评审修订，用例 T）。
  - 调用 `syncEffortFields()`、`syncSliders()`、`syncTestRow()`。
  - 不调用 `markDirty()`：调用它的模型名 input 已负责标脏；resetForm 的场景各自管理 dirty。

调用点：

- `#model-name` 的 `input` 事件。
- `chooseModel(id)`。
- `#catalog-provider` 的 `input` 事件。
- `chooseProvider(id)`。
- `resetForm(scenario)` 的场景值全部写完后。

### 3. 五项字段映射

| 原型字段 | models.json 来源 | 未命中时 |
|---|---|---|
| 支持的输入 | `modalities.input` 中的 `image`、`pdf`、`video`、`audio` | 重置时全部不勾选；miss→miss 保留手选 |
| 支持思考模式 | `reasoning` | 既有默认 `true` |
| 支持的思考强度 | `reasoning_options` 中 `type: "effort"` 的 `values` | 既有服务商 `efforts` 或手选 `state.ticked`，并无条件补第一项「关闭」 |
| 上下文窗口 | `limit.context` | 既有服务商 `contextWindow`，再回退 1M |
| 最大输出 | `limit.output`；字段缺失/null 时视为目录未回答 | 既有服务商 `maxOutput`，再没有则回退 1M；回退值封顶到命中模型的 context |

实现要点：

- `sourceEfforts()` 命中目录时只读目录 effort 值；没有 effort 类型就返回空数组，不能偷偷回退到服务商档位。
- `stopsFor()` 的 `official` 优先读命中元组的 context/output。context 行上限用目录 context。output 行上限分两种：目录显式给出 output（含 0）时用 `max(目录 context, 目录 output)`，不能把目录 output 压到 context 以下；目录未回答 output 时用目录 context，回退值不得超过 context。
- 有效 output 的规则：目录值非 null 时原样使用（包括显式 0 和大于 context 的值）；目录值缺失/null 时回退所选服务商 `maxOutput`，再没有则回退 1M，然后 `min(回退值, 目录 context)` 封顶。当前目录里 16 条 context=0 的模型都带显式 `output: 0`，不会走到这条回退，所以不为「context 为 0 的回退」单写分支；`min` 本身已得到正确结果。
- 目录 `official` 为显式 0 时仍把 0 加入档位并默认选中，不能显示成 floor；context 与 output 都为 0 时该行只有 `[0]`，显示 `0K`。
- `syncSlider()` 给 range 容器增加 `data-value`，写入当前选中档位的真实 token 值，供验收与后续调试；视觉仍沿用现有 K/M 刻度。
- 目录命中后，`state.ticked` 同步为目录 effort 值；`none` 是否出现完全由目录 `values` 决定。
- 用户切换模型/服务商或目录数据服务商导致 hit→miss 时清空 ticked；miss→miss 保留用户手选。
- `effortsKnown()` 在目录命中时恒为 true：目录没有 effort 类型或 `values` 为空时，强度字段隐藏，不能退回手选框。
- 目录未命中时，`effortOptions()` 无条件把 `none` 放在第一项；没有服务商 efforts 时显示手选框，第一项为「关闭」，有服务商 efforts 时直接显示下拉框。
- `catalog-matched` 与 `catalog-missing` 两个现有提示保持恒隐藏，不新增命中提示或说明文案。
- 既有 `preset` 场景的模型名从 `glm-5` 改为 `glm-5.3`，`state.modelActive` 的 `indexOf` 也同步改；`loading` 场景与 placeholder「例如 glm-5」保持原样。
- `syncCatalogModel()` 只重排目录值或回退值，不覆盖用户在 miss 状态下手选的 `state.ticked` 与 inputs；用户继续输入模型名时，未命中状态下的手选值保留。

### 4. 删除独立「允许关闭思考」，把「关闭」并入第一档

- 删除 `#reasoning-off-field` 整段 markup。
- 删除 `syncReasoningOffField()` 及所有 `$('reasoning-off')` 引用。
- 删除 `providers` 中已无消费者的 `reasoningOff` 属性；未命中目录时统一由回退逻辑补「关闭」，不需要把旧布尔值迁移到各服务商数组。
- `EFFORT_LABELS.none` 改为 `关闭`。
- `EFFORT_CHOICES` 改为完整 `EFFORT_LEVELS`，让手动勾选场景可以选择第一档「关闭」。
- `sourceEfforts()` 返回的结果按 `EFFORT_LEVELS` 排序。
- 目录命中时，`effortOptions()` 只过滤/排序目录值，不额外注入 `none`：目录 `values` 含 `none` 时，「关闭」自动成为第一项；不含 `none` 时不显示「关闭」。
- 目录未命中时，`effortOptions()` 无条件把 `none` 放在第一项，再追加服务商 efforts 或手选值。
- `syncEffortFields()` 用 `catalogKey + '|' + levels.join(',')` 与 `state.lastEffortSignature` 比较。`kept` 的取舍分三种：
  1. 命中模型的目录 id 变化时把 `kept` 视为空，按「离 medium 最近」重新预选；
  2. **上一次渲染**下拉不可见、且当前是目录未命中（`catalogKey === ''`）时，也把 `kept` 视为空，防止 resetForm 早期隐藏占位下拉里的 `none` 污染后续场景。这条只针对 miss：命中模型的下拉因关闭「支持思考模式」而隐藏、再重新显示时，`kept` 照常保留，用户选过的默认档位不会因开关一次而丢失。注意现有函数在读取 `kept` 之前就已写入新的 `dropdown.hidden`（当前 HTML 的 `syncEffortFields()` 先赋 `dropdown.hidden = ...`，之后才 `const kept = select.value`），所以必须在函数开头、任何 hidden 赋值之前先取 `const dropdownWasHidden = $('default-effort-field').hidden;`，再判断这个旧值；读新值会让 H2 的默认档位变回「关闭」。
  3. 其余情况（同一 miss 内手选勾掉或补上一档）沿用原规则：`kept` 仍在新的 levels 里就保留用户已选的默认档位，不在每次勾选时跳回「离 medium 最近」。
- `preselectedEffort()` 保持现有「离 medium 最近」规则；只有 `none` 一个选项时选 `none`。
- 没有档位的空 miss 手选框不默认勾选「关闭」；`levels` 场景 ticked 含 `none/low/medium/high` 时下拉第一项为「关闭」、默认选中「中」。
- 「支持思考模式」为 false 时隐藏「支持的思考强度」及其全部子控件，包括手选框、默认档位下拉和加载占位，一个都不能显示；重新开启后恢复。
- `syncEffortFields()` 先计算 `supported = $('reasoning').checked`，并将 `efforts-field`、`default-effort-field`、`effort-loading-field` 三者的 hidden 都纳入 `!supported || ...`。
- `syncEffortFields()` 的下拉框隐藏条件补 `!effortsKnown()`，避免目录未命中且手选为空时同时出现手选框和只含「关闭」的下拉框。
- `reasoning` 的 change 事件改为调用 `syncEffortFields()`。
- `resetForm()` 删除对 `reasoning-off` 的写入，并在 `Object.assign(state, ...)` 中显式重置 `catalogKey: ''`、`catalogModel: null`、`catalogScope: ''`、`lastEffortSignature: ''`；随后最早一次的 `syncEffortFields()` 不会读到上一轮签名。
- `levels` 演示场景改用全目录不存在的 `prototype-manual-levels`，并把 `state.ticked` 设为 `['none', 'low', 'medium', 'high']`。
- 原型说明文案按 Step 5 的明确替换文本修改，不保留「允许关闭思考」或「关闭思考」。

### 5. 不改生产代码

本计划只改原型 HTML、计划目录内的生成/验收脚本与计划索引。`frontend/src/components/models/ModelFormDrawer.vue`、`ModelCapsFields.vue`、Go 目录代码均不在范围内。生产差异按 owner 裁决记录延后，不借本计划重构。

## Files to change

1. `plans/440-prototype-model-catalog-echo.md`：本计划，执行后追加 Implementation Status。
2. `plans/434-vscode-add-model-redesign-prototype.html`：唯一产品代码改动。
3. `plans/440-model-catalog-snapshot.cjs`：新增，读取 `assets/models.json` 并更新 HTML 数据块。
4. `plans/440-prototype-model-catalog-echo.test.cjs`：新增，可复跑的 Playwright + 本机 Chrome 验收。
5. `plans/README.md`：只更新 440 索引行状态。

只读数据源：`assets/models.json`。

## Tasks

### Step 1：基线与数据源复核

运行：

```bash
git rev-parse HEAD
sha256sum plans/434-vscode-add-model-redesign-prototype.html assets/models.json
jq 'length' assets/models.json
```

预期：

- HEAD 为 `fa55dd651253c7e5c5ef1e9820e500d413a0bf76` 或其后代，且目标文件哈希与计划一致。
- `jq` 输出 `889`。

若 HEAD 前进但目标文件内容哈希一致，可以继续；若目标文件或 `models.json` 哈希不同，STOP。

### Step 2：实现可复跑的目录生成脚本

新增 `plans/440-model-catalog-snapshot.cjs`：

- 用 Node 内置 `fs` 读取仓库根 `assets/models.json` 与目标 HTML。
- 按 Approach 第 1 节生成 889 条五元组；`output` 缺失/null 时保留 `null`，显式 0 保留 0。
- 校验每条元组长度 5、输入模态词表、effort 词表、JSON 不含 `</script>`；并校验第 4 位 `context` 是非负整数、第 5 位 `output` 是 `null` 或非负整数。
- 注释中的生成日期只在源 SHA 变化时更新；源 SHA 不变时不得改日期，保证字节幂等。
- 写入模式在两组 marker 都不存在时，于主 `<script>` 之前创建 marker 与空数据块，再填入 889 条数据。
- marker 只出现一半或出现多组时非零退出，不写文件。
- `--check` 模式在 marker/数据块不存在时明确失败，不写文件。
- 写入前记录源 SHA-256，写入后重新解析数据块并深比较。

运行：

```bash
node plans/440-model-catalog-snapshot.cjs --check   # 预期非零：基线尚无数据块
node plans/440-model-catalog-snapshot.cjs           # 创建数据块并写入
node plans/440-model-catalog-snapshot.cjs --check   # 预期退出 0，输出 889 models
```

预期：第一条明确报告缺少 marker；第二条创建完整数据块；第三条通过。重复运行写入模式必须保持 HTML 字节不变（幂等）。生成器的五元组校验在写入与 `--check` 两条路径上都执行，校验失败时不写文件并非零退出。

### Step 3：内嵌目录并增加匹配状态

1. 运行 Step 2 生成脚本插入 `script#model-catalog` 数据块。
2. 主脚本解析该数据块。
3. 增加 `state.catalogKey`、`state.catalogModel`、`state.catalogScope`、`state.lastEffortSignature`、前缀映射、生产同构匹配与 `syncCatalogModel()`。
4. 所有调用点按 Approach 第 2 节接好。
5. 页面加载冒烟并入 Step 7 验收脚本的第一项：断言 `document.querySelector('#model-catalog').textContent` 能解析出 889 条且控制台 0 错误；不要求此时五项回显已经完成。Step 3 不另起 Chrome 进程。

检查：`rg -n 'model-catalog|catalogLookupKey|lookupCatalogModel|syncCatalogModel'` 均有命中；页面源码无外部目录请求。

### Step 4：接入五项回显

1. 支持的输入按 `modalities.input` 勾选。
2. 支持思考模式按 `reasoning` 切换。
3. `sourceEfforts()` 命中目录时只读目录 effort 值。
4. `stopsFor()` 优先读目录 context/output，保留显式 0 与 output>context；output 缺失/null 时按服务商值、再按 1M 回退，并封顶到 context。
5. `syncSlider()` 写 `data-value`。
6. 模型名、数据服务商、服务商、场景重置均触发 `syncCatalogModel()`。
7. 命中/未命中切换按 Approach 第 2 节重置或保留手选值。

检查：静态脚本语法通过；五个字段都不再直接使用服务商级静态值冒充命中模型值。

### Step 5：删除独立关闭思考配置并修正文案

1. 删除 `#reasoning-off-field`。
2. 删除 `syncReasoningOffField()`、所有 `reasoning-off` 引用与 provider `reasoningOff` 属性。
3. `EFFORT_LABELS.none` 改为 `关闭`。
4. `EFFORT_CHOICES` 包含 `none` 且为第一项。
5. 目录命中时 `effortOptions()` 不注入 `none`，只按目录值排序；目录含 `none` 时第一项为「关闭」。目录未命中时把 `none` 放第一项。
6. 用 `lastEffortSignature` 消除隐藏下拉占位值对预选的污染。
7. `reasoning=false` 时隐藏思考强度手选框、默认档位与加载占位。
8. 更新 `levels` 与 `preset` 场景：preset 的模型名和 `state.modelActive` 的 `indexOf` 两处都改为 `glm-5.3`；loading 场景与 placeholder 不改。

说明文案的明确替换：

- 第一条能力说明改为：「能力字段与连接字段同列，没有需要展开的分组；支持思考模式、支持的思考强度、上下文窗口、最大输出与数据服务商按同一套字段样式补在这里。」
- 默认强度说明改为：「默认思考强度是必选：没有『默认』这一项，选项就是该模型真有的档位。目录声明『关闭』时它在最前，否则不提供；目录未命中时把『关闭』作为回退第一项。它的箭头与接口协议是同一个自绘图标，浏览器不再画自己的箭头。」
- 滑块说明改为：「上下文窗口与最大输出是滑块：粗圆角轨道、已选段填色、竖条滑块头，轨道下每个档位一条刻度和一个 K/M 标签，当前档位的标签加粗。档位固定，整条轨道都是点按区，点哪里滑块头就跳到最近的档位，按住拖动跟随，也可以用方向键。上下文窗口上限取命中模型的 limit.context；最大输出行取该模型的 limit.output，目录缺少输出上限时回退演示服务商值，再没有时按 1M 算，回退值不超过上下文窗口。目录显式值为 0 时按 0 回显。查不到模型时沿用演示服务商值。没有说明文案、没有勾选框、没有『词元』。」

检查：

```bash
rg -n 'reasoning-off|reasoningOff|允许关闭思考|关闭思考' plans/434-vscode-add-model-redesign-prototype.html
```

预期：0 命中。

### Step 6：静态验证

```bash
git diff --check -- plans/434-vscode-add-model-redesign-prototype.html
node --check plans/440-model-catalog-snapshot.cjs
# 未跟踪脚本没有 git diff；用 grep 检查行尾空白，必须无输出。
! grep -nE '[[:blank:]]+$' plans/440-model-catalog-snapshot.cjs
test "$(grep -c '^<script>$' plans/434-vscode-add-model-redesign-prototype.html)" -eq 1
sed -n '/^<script>$/,/^<\/script>$/p' plans/434-vscode-add-model-redesign-prototype.html | sed '1d;$d' | node --check
node plans/440-model-catalog-snapshot.cjs --check
grep -q "connect-src 'none'" plans/434-vscode-add-model-redesign-prototype.html
```

注意：`git diff --no-index --check /dev/null <未跟踪文件>` 即使内容干净也返回 1，不能直接当成功门禁；上例用 grep 检查行尾空白。预期：全部命令符合各自退出码；倒数第二条输出 `889 models`，最后一条 `grep -q` 静默通过（零网络 CSP 静态断言）。

### Step 7：增加可复跑的本机 Chrome 验收脚本

新增 `plans/440-prototype-model-catalog-echo.test.cjs`，复用 `plans/391-vscode-chat-workbench-prototype.test.cjs` 的依赖解析、断言与结果输出惯例，但不复用它的启动方式：

- 通过 `createRequire(path.join(root, 'frontend/package.json'))('@playwright/test')` 取 `chromium`。
- `chromium.launch({ channel: 'chrome', headless: false })` 启动本机安装的 Chrome，不用 Playwright 自带 headless 浏览器代替真机验收。
- 直接 `page.goto('file://' + htmlPath)`，不启动 HTTP 服务；391 的 HTTP server + bundled Chromium 路径不照搬。
- 第一项断言 HTML 含 `connect-src 'none'`，并解析 `#model-catalog` 得到 889 条；再监听 `request`，任何 `http(s)` 请求都失败。
- 用 `page.evaluate` 读取 DOM 状态与 `data-value`，用真实 `click`/键盘操作切换场景和开关。
- 失败时非零退出并打印实际值；`finally` 关闭 browser。
- headed 本机 Chrome 需要交互式桌面会话，因此该脚本是 reviewer 的本机验收命令，不是 CI 安全门禁；CI 只能跑静态生成校验与脚本语法检查。
- 截图默认不写仓库；设置 `PROTOTYPE_SHOTS_DIR` 时才写到指定会话目录。

运行：

```bash
node plans/440-prototype-model-catalog-echo.test.cjs
```

脚本创建后补跑：

```bash
node --check plans/440-prototype-model-catalog-echo.test.cjs
! grep -nE '[[:blank:]]+$' plans/440-prototype-model-catalog-echo.test.cjs
node plans/440-prototype-model-catalog-echo.test.cjs
```

预期：前两条通过；验收脚本输出 1 项加载冒烟（`889 models`、零网络、控制台 0 错误）加 A-T（含 H1/H2、P/P2、R/R2）共 24 项用例 PASS，最后输出 `PASS: 24 checks + 1 load smoke`。脚本必须可由 reviewer 在原仓库直接复跑，不依赖会话 state 目录里的临时文件。

### Step 8：本机 Chrome 真机验证矩阵

| 用例 | 操作 | 预期 |
|---|---|---|
| A | 智谱 + `glm-5.3` | 输入全不选；支持思考=true；强度选项 `low/high/max`，不含「关闭」，默认选中 `high`（高）；context=1000000；output=131072 |
| A2 | 通义千问 + `qwen4-max` | 图片、视频、PDF 勾选，音频不选；支持思考=true；强度选项 `none/low/high/xhigh`，第一项文案「关闭」，默认选中 `high`（高）；context=1000000；output=262144 |
| B | 智谱 + `glm-5` | 输入全不选；支持思考=true；目录未声明 effort 档位，强度字段隐藏且不显示「关闭」；context=202752；output=131072 |
| C | DeepSeek + `deepseek-chat` | 输入全不选；支持思考=false；强度手选框、默认档位、加载占位全部隐藏；context=1000000；output=384000 |
| D | Kimi + `kimi-k2.5` | 图片、视频勾选，PDF、音频不选；支持思考=true；context=262144；output=262144 |
| E | 通义千问 + `qwen3-vl-plus` | 图片、视频勾选；支持思考=true；context=262144；output=32768 |
| F | 自定义 + 数据服务商 `zhipuai` + `glm-5.3` | 与 A 相同，包括默认选中 `high` |
| G | 自定义 + 数据服务商为空 + `glm-5.3` | `#model-name-wrap.dataset.catalogKey` 为 `opencode-go/glm-5.3`，五项与 A 相同，包括默认选中 `high` |
| H1 | 自定义 + 空模型名或全目录未命中名称 | 目录未命中，手选框第一项为「关闭」且默认不勾选；不存在独立「允许关闭思考」开关 |
| H2 | 手动档位场景 | 模型名 `prototype-manual-levels` 全目录未命中；下拉第一项为「关闭」，默认选中「中」；不存在独立「允许关闭思考」开关 |
| I | 在 qwen4-max 场景把默认档位改成「最高」，再切换支持思考 false/true | false 时手选框、默认档位、加载占位三者全部 hidden；true 时恢复，默认档位仍是「最高」，目录含 `none` 时「关闭」仍为第一项 |
| J | 380px 与 760px、浅色与深色 | 脚本断言无横向溢出、控制台 0 错误；无文字重叠由 reviewer 目检截图 |
| K | 自定义 + 全 key `canopylabs/orpheus-v1-english` | context `data-value=4000`；output `data-value=50000`，不被 context 压低 |
| L | 自定义 + 全 key `openai/gpt-image-1` | context 与 output `data-value=0`，不显示 floor 冒充 |
| M | 自定义 + 全 key `alibaba/qwen-image-2.1` | context `data-value=8192`；output `data-value=0`，不显示 floor 冒充 |
| N | 千帆 + `ernie-4.5-21b-a3b` | 命中 `baidu/ernie-4.5-21b-a3b`；输入全不选、支持思考=false、context=131072、output=8000 |
| O | BytePlus + `seed-1-6` | 命中 `bytedance-seed/seed-1-6`；图片/视频勾选，PDF/音频不选、支持思考=true、context=256000、output=64000 |
| P | 自定义 + 数据服务商 `alibaba` + `qwen4-max` 命中，再把模型名改成未命中名称，手选档位与输入后继续输入 | hit→miss 清空旧目录档位与 inputs；自定义无演示 efforts，显示手选框；miss→miss 保留手选；不残留上一个模型的目录值 |
| P2 | 自定义 + 数据服务商输入 `/zhipuai/` + `glm-5.3` | 数据服务商 trim 并去首尾 `/` 后命中 `zhipuai/glm-5.3`，与 A 相同 |
| Q | 智谱 + `kimi-k2.5` | 镜像生产短名称规则；完整 key 未命中后，末段相同的 `moonshotai/` 与 `opencode/` 按排序取第一，命中 `moonshotai/kimi-k2.5`，不是 miss |
| R | 自定义 + 全 key `aleph-alpha/kolibri-1` | 目录命中但 output 缺失/null；context=1048576；自定义无演示值，output 回退 1M 且不超过 context，`output data-value=1000000`，不显示 `0K` |
| R2 | 自定义 + 全 key `allenai/olmocr-2-7b` | 目录命中但 output 缺失/null，context=16384；output 回退值封顶到 context，`data-value=16384`，不是 1M |
| S | H2 手动档位场景中把默认档位改成「低」，再勾选「最高」 | 勾选集合变为 `none/low/medium/high/xhigh` 且保留；新档位仍在列表时默认档位保持「低」，不跳回「离 medium 最近」的「中」 |
| T | 通义千问 + `qwen4-max`，取消勾选图片后在模型名末尾加空格；再关掉支持思考模式并把模型名改成大写 `QWEN4-MAX`；最后改成 `qwen3-vl-plus` | 前两步仍是同一命中：图片保持不勾选，支持思考模式保持关闭且强度字段隐藏；改成另一模型后整行重来：支持思考模式恢复为 true，图片与视频按 `qwen3-vl-plus` 的目录值勾选 |

每个用例输出实际 DOM 状态与 `data-value`，全部 PASS 后才算完成。验证结束后确认没有遗留 Chrome 进程。

### Step 9：收尾

- 更新 `plans/README.md` 的 440 行为 DONE，并写明验证结果；只改这一行。
- 在 `plans/440-prototype-model-catalog-echo.md` 末尾追加 `## Implementation Status`。
- `git status --short` 确认本执行只改 Files to change 中的五个路径；不要提交，不要 push。

## Verification

- 数据源哈希与 889 条目录深比较。
- 生成脚本 `--check` 与主脚本 `node --check`。
- 可复跑验收脚本 1 项加载冒烟加 A-T（含 H1/H2、P/P2、R/R2）共 24 项全部 PASS。
- 零网络请求断言、380/760px、浅/深主题无溢出，控制台无错误。
- 生产文件零改动。

## Done criteria

- [x] 目标 HTML 内嵌目录与当前 `assets/models.json` 生成的 889 条紧凑快照完全一致。
- [x] 五项字段在命中时只取命中模型值，未命中时干净回退，不残留上一个模型的值。
- [x] 匹配规则镜像生产：完整 key → 短名称；custom-only 名称精确/包含回退；排序稳定。
- [x] `qianfan -> baidu`、`byteplus -> bytedance-seed` 映射生效。
- [x] 独立「允许关闭思考」配置及所有死引用清零。
- [x] 目录命中时，「关闭」只在 `values` 含 `none` 时出现且为第一项；目录未命中时，「关闭」作为回退第一项。
- [x] 支持思考模式关闭时强度手选框、默认档位与加载占位全部隐藏，开启后恢复。
- [x] `levels` 场景使用真实未命中名称，隐藏下拉占位值不污染预选。
- [x] 退化目录值按规则回显：显式 0 显示 `0K`；目录显式 output 大于 context 时按原值；output 缺失/null 时回退服务商值、再回退 1M，并封顶到 context（用例 L/M/K/R/R2）。
- [x] 手选档位时，已选默认档位仍在列表内就保持不变，不跳回「离 medium 最近」；`wasHidden` 在任何 hidden 赋值之前读取，且只对目录未命中生效（用例 H2、I、S）。
- [x] 生成脚本与验收脚本已入 plans/，reviewer 可直接复跑；验收脚本的语法与行尾空白检查在脚本创建之后执行。
- [x] 验收 1 项加载冒烟加 A-T（含 H1/H2、P/P2、R/R2）共 24 项全部通过，控制台 0 错误、零外部网络请求。
- [x] 同一命中内再次同步（模型名只改空白或大小写）不覆盖用户对输入与支持思考模式的手动修改；换成另一模型才整行重来（用例 T）。
- [x] 只改 Files to change 中的五个路径，生产文件零改动。

## STOP conditions

- 目标 HTML 或 `assets/models.json` 哈希与计划不符。
- `models.json` 结构变化导致无法生成五元组，或条目数不是 889。
- 需要修改生产 Vue/Go 代码、CSP、构建流程或新增外部依赖才能完成。
- 需要运行时网络请求或外部文件才能让原型工作。
- 本机 Chrome 验收不可用，或任一用例失败且无法在原型范围内定位。
- 发现目标文件出现本会话之外的新改动，无法判断归属。
- `plans/README.md` 的 440 行被其他会话改动，无法安全定点更新。

## Maintenance notes

- 内嵌目录是当前 `models.json` 的快照；源文件更新后运行 `node plans/440-model-catalog-snapshot.cjs` 重新生成，并更新数据块注释里的 SHA-256。
- provider 前缀映射只有两项；新增服务商时先核对其 `models.json` 前缀，不能凭名称猜。
- `none` 的显示文案固定为「关闭」；不要再拆成独立开关，也不要无条件注入到目录值。
- 目录 context 显式为 0 有 16 条；output 显式为 0 有 43 条，按 `0K` 回显；另有 16 条 null/缺失，读取时回退服务商演示值、再回退 1M，并封顶到 context。另有 3 条 output 大于 context，按目录原值回显。
- 生成日期只在源 SHA 变化时更新，保证同一数据源重复生成字节幂等。
- 「已选智谱」预设固定用 `glm-5.3`；目录没有 effort 档位的模型仍按规则隐藏强度字段。
- 68 KB 目录只在页面加载时解析一次，排序键缓存一次；模型输入只做哈希表查找，不新增网络、定时器或后台任务。
- 生产表单与聊天档位仍保留旧「允许关闭思考 / 关闭思考」语义，这是 owner 明确接受的本轮原型单独迭代；owner 已决定本轮后再立生产同步计划，不能在本期夹带。
- headed 本机 Chrome 验收需要交互式桌面会话，不是 CI 安全门禁；CI 只跑生成器 `--check`、两个脚本的 `node --check` 与零网络静态断言。

## Implementation Status

**Verdict**: APPROVE（执行评审，1 轮修订后通过）
**Executor**: `custom/minimax-m4`（reasoning max），独立执行子代理
**Worktree**: `.worktrees/440-prototype-model-catalog-echo`，分支 `440-prototype-model-catalog-echo`，基点 `aadc0a81`（dev 上的本计划基线提交）。2026-12-05 按 owner 指令 rebase 到 dev 后 ff-only 落 dev `2ef8ef68`（两个提交变为 `e4120096`、`69d0054e`，其后是计划 442 的原型提交），未 push；worktree 与同名分支暂保留。
**Commits**: `548ef3a8` feat(plans): 434 prototype echoes models.json capabilities；`a517c23f` fix(plans): keep hand edits when a sync resolves to the same entry

### 任务完成情况

| Step | 状态 | 结果 |
|---|---|---|
| 1 基线与数据源复核 | 完成 | HEAD 为 `fa55dd65` 的后代，两个哈希与计划一致，目录 889 条 |
| 2 目录生成脚本 | 完成 | `plans/440-model-catalog-snapshot.cjs`：首跑建块、`--check`、五元组校验、字节幂等 |
| 3 内嵌目录与匹配状态 | 完成 | 数据块 889 条；匹配镜像生产；加载冒烟并入验收脚本 |
| 4 五项回显 | 完成 | 命中取目录值；显式 0、output 大于 context、缺失 output 的回退与封顶 |
| 5 删除独立开关并修正文案 | 完成 | 旧文案 0 命中；三段说明文案按计划逐字替换；preset 与 levels 场景更新 |
| 6 静态验证 | 完成 | 评审方复跑全过 |
| 7 验收脚本 | 完成 | `plans/440-prototype-model-catalog-echo.test.cjs`，本机 headed Chrome |
| 8 真机矩阵 | 完成 | A-T 共 24 项加加载冒烟全过 |
| 9 收尾 | 由评审方完成 | README 440 行与本节由评审方更新；执行者按交接前言在其分支提交 |

### 评审方亲自复跑的结果

- 范围：`git diff --stat aadc0a81..HEAD` 只有原型 HTML、生成脚本、验收脚本三个文件，全部在 `plans/`；`git status --porcelain` 为空；`assets/models.json` 哈希不变；生产文件零改动。
- 内嵌目录：评审方自写比对脚本逐条对照 `assets/models.json`，889/889 一致，无多余键；生成器 `--check` 输出 `889 models`，重复写入前后文件哈希相同。
- 静态门禁：`git diff --check`、两个脚本与主脚本的 `node --check`、行尾空白、死引用 grep、CSP `connect-src 'none'` 全部通过。
- 验收脚本：`PASS: 24 checks + 1 load smoke`，加载冒烟为 889 models、0 网络请求、0 控制台错误。
- 评审方独立探针 9 组：大小写目录 id、命中之间切换、尾随空格、内置服务商未命中的回退、数据服务商下的短名称回退与无包含回退、包含回退、Space 键开关、四个演示场景、旧文案清零，全部通过。
- 目检截图：380 浅色与 760 深色无重叠无溢出；手选档位场景里「支持的思考强度」勾选框与「默认思考强度」下拉同屏，版式正常。

### 偏差与判断

1. 执行者在其 worktree 分支上提交了两个 commit（计划 Step 9 原文写「不要提交」）。按交接前言「在 worktree 自己的分支上提交」执行，未 push、未碰其他分支，接受。
2. 目录未命中且已有手选档位时，「支持的思考强度」勾选框与「默认思考强度」下拉同时显示。原先一旦勾选就隐藏勾选框，无法再勾第二档，用例 S 也无法执行。该偏差有据、服务于计划意图，接受。
3. 评审修订（第 1 轮）：`syncCatalogModel()` 原先每次同步都写入目录的输入、支持思考模式与 ticked，命中不变时的一次按键（尾随空格、大小写变化）会丢掉用户的手动修改。已改为只在整行重来（`reset`）时写入，并新增用例 T。计划 Approach 第 2 节已补一句说明。
4. worktree 没有 `frontend/node_modules`，执行者把 `@playwright/test@1.64.0` 装在被 git 忽略的 `.tmp/pw` 并软链到 `frontend/node_modules/@playwright`，未进入提交；主 checkout 可直接复跑验收脚本。

### 未做与遗留

- 生产表单与聊天档位未同步，按 owner 裁决本轮后另立计划。
- headed 本机 Chrome 验收需要桌面会话，不是 CI 门禁。
