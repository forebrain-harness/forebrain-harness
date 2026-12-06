# 444：生产模型表单按原型稿 1:1 还原（Web 设置›模型抽屉 + VS Code 设置页）

> **执行者须知**：按步骤执行，每一步跑完验证命令并确认预期结果后再进入下一步。遇到「STOP 条件」里任意一条就停下报告，不要自行发挥。
>
> **Drift check（开工第一步）**：前置计划 443 必须已落 dev。先跑：
>
> ```bash
> git rev-parse --short=8 HEAD                                   # 记下来，写进实施记录
> git status --porcelain -- frontend/src/components/models frontend/src/lib/effortLabel.ts frontend/src/locales/index.ts editors/vscode/webview/src/components/settings plans/422-layout-gate.cjs plans/434-vscode-add-model-redesign-prototype.html
> rg -n 'supports_image' pkg/llm/catalog.go                      # 有命中
> rg -n "chat.effortNone': '关闭'" frontend/src/locales/index.ts  # 有命中
> ```
>
> 前两条任一不符、后两条任一无命中即 STOP。再核对 Current state 的承重摘录（行号以开工时为准，内容对不上即 STOP）。

## Status

- **Priority**: P0
- **Effort**: L
- **Risk**: MED（Web 抽屉与 VS Code 设置页共用组件，抽屉外观不能变；协议与档位的保存语义变化）
- **Depends on**: 443（原型稿合同、`supports_image`、「关闭」文案）
- **Category**: feature
- **Planned at**: 443 落地后的 dev，2026-12-05
- **Status**: TODO

## Why this matters

原型稿 `plans/434-vscode-add-model-redesign-prototype.html` 是合同（owner：「根据html原型稿修改生产表单，必须1比1还原原型稿」；计划 438 的约定）。生产表单与它有七处行为差异：

1. 独立的「允许关闭思考」开关还在；档位里「关闭」靠它注入。
2. 关掉思考模式后档位字段不隐藏。
3. 目录有档位的模型，行覆盖值仍能改档位；目录命中但无档位的模型仍显示手选框。
4. 协议只对 Anthropic 线路置灰；下拉带「选择接口协议」占位行。
5. 自定义服务商的协议只能选，不能手输路径。
6. 「主代理可用它派子代理」「思考模式」在 VS Code 页是复选框，文案是「思考模式」。
7. 滑块把输出上限压到上下文窗口以下，缺失的输出上限直接停在 1M。

owner 裁决（2026-12-05，逐字）：

- 范围：「连终端 /connect 一起改」（终端在 445）；本计划改 VS Code 设置页与 Web 抽屉。Web 抽屉沿用抽屉现有控件外观，行为规则与页面一致。
- 「「自定义协议」保持生产表单的现状，不改」。
- 图片来源：「生产改成 modalities.input」（443 已落）。
- 存量覆盖值：「保存时按新规则重算」。
- 未命中时「关闭」：「勾了才进下拉」。

## Current state（摘录，行号为计划时）

### `frontend/src/components/models/ModelFormDrawer.vue`

```ts
// :800-811
const effortOptions = computed<string[]>(() => {
  const named = effortsKnown.value || sourceEfforts.value.length ? [...sourceEfforts.value] : [...draft.efforts]
  const off = draft.caps.reasoningOff ?? catalogCaps.value.reasoningOff ?? named.includes('none')
  const levels = named.filter((level) => level !== 'none')
  if (off) levels.push('none')
  return (EFFORT_LEVELS as readonly string[]).filter((level) => levels.includes(level))
})
// :779-791
const capsWrite = computed<LlmModelCaps>(() => {
  const out: LlmModelCaps = {}
  const catalog = catalogCaps.value
  const caps = draft.caps
  for (const key of ['images', 'pdf', 'video', 'audio', 'reasoning', 'reasoningOff'] as const) {
    if (caps[key] !== undefined && caps[key] !== catalog[key]) out[key] = caps[key]
  }
  if (draft.efforts.length) out.efforts = [...draft.efforts]
  if (caps.defaultEffort) out.defaultEffort = caps.defaultEffort
  /* contextWindow / maxOutput 的差异两行不变 */
  return out
})
// :863
const protocolLocked = ref(false)
```

`protocolLocked` 的四处赋值：`:1021`（`onPageBaseUrl`，置假）、`:1097`（`pickEndpoint` 末尾，`endpoint.apiPath === '/v1/messages'`）、`:1124`（`resetForProvider` 末尾，`first?.apiPath === '/v1/messages'`）、`:1212`（打开行的 watcher，置假）。

校验：`pageProblems` `:890-899` 的 `protocol: isCustom.value && !draft.verbatim && !draft.apiPath.trim()`；`pageValidate` `:942` 文案 `t('models.pageProtocolRequired')`；抽屉 `saveBlocked` `:832-843` 同一条件。

`loadCaps` `:1338-1345` 在目录答案更新时删除与旧目录相等的 `draft.caps.reasoningOff`。

### `frontend/src/components/models/ModelCapsFields.vue`

页面分支 `:21-55` 是三个 `label.mf-check > input[type=checkbox]`（`models-subagent-allowed`、`data-switch="reasoning"`、`data-switch="reasoningOff"`）；抽屉分支 `:216-238` 是两个 `SwitchComponent` 行（`models.capsReasoning`、`models.capsReasoningOff`）。档位框 `:59` / `:242` `v-if="!effortsKnown"`，`pickableLevels = EFFORT_CHOICES`（`:600`）；默认档位 `:78` / `:263` `v-if="options.length"`；查询中 `:93` / `:281` `v-else-if="effortsLoading"`。没有任何一行看 `draft.reasoning`。

滑块：

```ts
// :460-470
function stopsFor(key: SliderKey): number[] {
  const max = props.catalog.contextWindow ?? DEFAULT_MAX
  const official = officialFor(key)
  const min = niceFloor(max / (key === 'contextWindow' ? 8 : 32))
  if (min >= max) return [max]
  let stops = [min, ...LADDER.filter((value) => value > min && value < max), max]
  if (official !== undefined && official > min && official < max && !stops.includes(official)) {
    stops = [...stops, official].sort((a, b) => a - b)
  }
  return stops
}
```

`toggleEffort` `:615-620` 按 `EFFORT_CHOICES` 排序。

### `frontend/src/components/models/ProtocolPicker.vue`

页面是原生 `<select>`（`:5-20`）：`<option v-if="!selectValue" value="" disabled>{{ t('models.protocolPlaceholder') }}</option>`，其后 `pageOptions`（三种协议、「当前路径」、自定义服务商的「自定义协议」`@verbatim`）。抽屉是 `button.proto__head` 触发的列表（`:22-65`），不接收 `disabled`。`pick` `:187-192`。

### 其余

- `frontend/src/lib/effortLabel.ts:36` `EFFORT_CHOICES` 不含 `none`（443 未改它）。
- 本地化：`models.capsReasoning` `:2545` `'思考模式'` / `:5223` `'Thinking mode'`；`models.capsReasoningOff` `:2546` / `:5224`；`models.pageProtocolRequired` `:2566` `'请选择接口协议。'` / `:5242`；`models.protocolPlaceholder` `:2514`（抽屉未选服务商时触发钮仍用，保留）。
- 网关：`llmModelFromWrite` 的更新是整体替换（`pkg/gateway/models_api.go:1220-1223`：`caps` 里缺的字段即清空）；`llmModelCapsValid` `:1288-1308` 只接受六个档位词，`efforts` 里出现 `none` 会被 400 拒绝。
- 运行时 `applyModelOverride`（`pkg/llm/catalog.go:885-933`）：`ReasoningOff` 为真时把 `none` 前置，为假不删除目录的 `none`；`Efforts` 覆盖只在目录无档位时生效。
- 布局门禁 `plans/422-layout-gate.cjs` 表单段：`:621-622`（协议 `select` 的 `appearance` 与箭头）、`:625` `capsFields === 8`、`:643` `'mf-protocol': 'SELECT'`、`:677-690`（Anthropic 线路锁定、手输 `https://api.minimax.cn/v1` 解锁）、`:752` `checkboxRows >= 4`。运行方式见计划 438 的 Step 5（先 `cd editors/vscode/webview && npm run build`，再 `GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node plans/422-layout-gate.cjs`，第二遍 `GATE_HEADED=1 GATE_SHOT_DIR=…`）。
- Web e2e：`frontend/e2e/settings-models.spec.ts:124,155` 点 `[data-testid="models-protocol-trigger"]`（抽屉）；跑法 `scripts/acceptance/web_e2e.sh`。

## Approach

规则（原型稿即合同）：

- R1 删除「允许关闭思考」控件；「关闭」是「支持的思考强度」可勾选的第一档。
- R2 目录命中：档位完全按目录（目录列了 `none` 才有「关闭」；命中但无档位则整组字段不显示）。目录未命中：档位是手选的，勾了「关闭」它才排进默认档位下拉第一项。
- R3 「支持思考模式」关掉时，档位框、默认档位下拉、查询中都隐藏。
- R4 接口地址等于所选服务商的任一已登记线路时，协议即该线路的协议且控件禁用；其他地址启用且值不变。页面下拉没有占位行，初始显示第一项。
- R5 自定义服务商的协议是可选可输的组合框：列表三项显示协议名加路径，第四项「自定义协议」（分隔线后，行为与现状一致：选中即原样请求、保存 `urlVerbatim: true` 且 `apiPath` 写 `/chat/completions`）；手输以 `/` 开头的路径，保存为 `apiPath`、`urlVerbatim: false`，请求地址即接口地址拼上它（网关对这类路径的保存校验由 443 放宽；运行时的 OpenAI 兼容客户端会把请求路径改写成它）。
- R6 页面滑块：上下文行上限是目录 `context_window`；输出行上限是 `max(context, 输出上限)`，目录没给输出上限时取 `min(1M, context)` 并停在该档。网关不下发 0（当作无数据），所以不写 0 档逻辑。
- R8 保存：目录命中时不发 `efforts` 与 `reasoning_off`（更新是整体替换，存量覆盖值随之为空，回到目录）；未命中时发勾选档位（不含 `none`），勾了「关闭」才发 `reasoning_off: true`。

## Files to change

1. `frontend/src/lib/effortLabel.ts`
2. `frontend/src/locales/index.ts`
3. `frontend/src/components/models/ModelFormDrawer.vue`
4. `frontend/src/components/models/ModelCapsFields.vue`
5. `frontend/src/components/models/ProtocolPicker.vue`
6. `frontend/src/components/models/modelFormPage.css`
7. 测试：`frontend/src/components/models/ModelFormDrawer.test.ts`、`ProtocolPicker.test.ts`、`frontend/src/lib/effortLabel.test.ts`、`editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`、`frontend/e2e/settings-models.spec.ts`、`plans/422-layout-gate.cjs`
8. 本计划文件（执行后追加 Implementation Status）与 `plans/README.md` 的本计划行

不在范围内：终端 `/connect`（445）、网关与 Go 代码、Web 抽屉的滑块（抽屉用数字输入框）、英文以外的其他语言。

## Tasks

### Step 1：`EFFORT_CHOICES` 与本地化

1. `effortLabel.ts:34-36`：

```ts
/** The levels a person may pick by hand, in the picker's order: `none` (「关闭」)
 *  first — it is the first level of 「支持的思考强度」, not a switch of its own. */
export const EFFORT_CHOICES: string[] = [...EFFORT_LEVELS]
```

2. `locales/index.ts`：`models.capsReasoning` 中文「支持思考模式」、英文 `Supports thinking`；删除 `models.capsReasoningOff` 两个语言；`models.pageProtocolRequired` 中文「请选择或输入接口协议。」、英文 `Choose or enter an API protocol.`；新增 `models.pageProtocolPath` 中文「接口协议必须是以 / 开头的路径。」、英文 `The protocol path must start with /.`。`models.protocolPlaceholder` 与 `models.customProtocol`、`models.customProtocolDesc` 保留。

### Step 2：`ModelFormDrawer.vue` 逻辑

1. `effortOptions`（`:800-811`）整段替换：

```ts
/** The dropdown's own options: the levels this model can be given, as the
 *  catalog lists them (「关闭」 only where it is declared), or — for a model the
 *  catalog does not know — the levels ticked by hand, 「关闭」 among them once
 *  it is ticked (owner 2026-12-05). */
const effortOptions = computed<string[]>(() => {
  const named = effortsKnown.value || sourceEfforts.value.length ? [...sourceEfforts.value] : [...draft.efforts]
  return (EFFORT_LEVELS as readonly string[]).filter((level) => named.includes(level))
})
```

2. `capsWrite`（`:779-791`）：

```ts
  for (const key of ['images', 'pdf', 'video', 'audio', 'reasoning'] as const) {
    if (caps[key] !== undefined && caps[key] !== catalog[key]) out[key] = caps[key]
  }
  // A model the catalog knows keeps the catalog's levels, and an update
  // replaces the stored caps whole; the boxes answer only for one it does not
  // know, and a ticked 「关闭」 is stored as the off switch, never as a level.
  if (!effortsKnown.value && draft.efforts.length) {
    out.efforts = draft.efforts.filter((level) => level !== 'none')
    if (draft.efforts.includes('none')) out.reasoningOff = true
  }
```

其余行不变。

3. 协议锁定改成按地址推导，替换 `:863` 的 `ref`：

```ts
/** The address decides the protocol: a registered line speaks one protocol, so
 *  the control is greyed out while the address is one of the provider's lines
 *  and takes that line's protocol; any other address releases it and keeps
 *  what the row had (owner 2026-12-05). */
const registeredLine = computed(() => endpoints.value.find((endpoint) => endpoint.baseUrl === draft.baseUrl.trim()) ?? null)
const protocolLocked = computed(() => registeredLine.value !== null)
watch(
  () => [draft.provider, draft.baseUrl] as const,
  () => {
    if (restoringDraft) return
    const line = registeredLine.value
    if (!line) return
    draft.apiPath = line.apiPath
    draft.verbatim = false
  },
)
```

删除 `:1021`、`:1097`、`:1124` 三处赋值及其注释；`:1212` 处改为：恢复存量行结束后，若 `protocolLocked.value` 为真，把 `registeredLine.value.apiPath` 写进 `draft.apiPath`、`draft.verbatim = false`（不标脏）。`pickEndpoint` 与 `resetForProvider` 里写地址与协议的语句保留。新行打开、尚未选服务商时，把 `protocols.value[0]?.apiPath ?? ''` 写进 `draft.apiPath`（与页面下拉显示的第一项一致；选自定义时 `resetForProvider` 会把它清空）。

4. `pageProblems`（`:890-899`）：

```ts
    protocol: isCustom.value && !draft.verbatim && !draft.apiPath.trim(),
    protocolPath: isCustom.value && !draft.verbatim && Boolean(draft.apiPath.trim()) && !draft.apiPath.trim().startsWith('/'),
```

`pageHasProblem` 加 `|| problems.protocolPath`；`pageValidate` `:942` 改为 `problems.protocol ? t('models.pageProtocolRequired') : problems.protocolPath ? t('models.pageProtocolPath') : ''`。抽屉 `saveBlocked` 在协议必选判断后加 `if (isCustom.value && !draft.verbatim && !draft.apiPath.trim().startsWith('/')) return true`。抽屉沿用它对「未选协议」的现状：只拦保存、不显示内联提示；这条路径提示只在页面上出现。

5. 页面模板里 `ProtocolPicker`（`:131-143`）加 `@update:model-value="pageErrors.protocol = ''"`（手输时清提示，与接口地址一致）。

6. `loadCaps`：删除 `:1338-1345` 删除 `reasoningOff` 的那段及其注释（表单不再编辑这个值，`draft.caps.reasoningOff` 的存量值不参与显示与保存）。

### Step 3：`ModelCapsFields.vue`

1. 脚本：`const reasoningOn = computed(() => props.draft.reasoning !== false)`。
2. 页面分支：主代理行与思考模式行（`:21-43`）改成两行开关，删除「允许关闭思考」行（`:45-55`）：

```html
    <div class="mf-field">
      <label class="mf-switch-row">
        <span>{{ t('models.subagentAllowed') }}</span>
        <input class="mf-switch" type="checkbox" role="switch" :checked="subagentAllowed" data-testid="models-subagent-allowed"
          @change="emit('update:subagentAllowed', ($event.target as HTMLInputElement).checked)" />
      </label>
    </div>
    <div class="mf-field">
      <label class="mf-switch-row">
        <span>{{ t('models.capsReasoning') }}</span>
        <input class="mf-switch" type="checkbox" role="switch" :checked="draft.reasoning !== false" data-switch="reasoning"
          @change="setFlag('reasoning', ($event.target as HTMLInputElement).checked)" />
      </label>
    </div>
```

3. 两套分支的条件：档位框 `v-if="!effortsKnown && reasoningOn"`；默认档位 `v-if="options.length && reasoningOn"`；查询中 `v-else-if="effortsLoading && reasoningOn"`。抽屉分支删除 `models.capsReasoningOff` 那一行（`:228-238`）。
4. 页面滑块：

```ts
/** The output limit the row answers with: the catalog's own when it states
 *  one, else 1M and never past the context window. The gateway sends no 0. */
function effectiveOutput(): number {
  const stated = props.catalog.maxOutput
  if (stated !== undefined) return stated
  return Math.min(DEFAULT_MAX, props.catalog.contextWindow ?? DEFAULT_MAX)
}
function officialFor(key: SliderKey): number | undefined {
  return key === 'contextWindow' ? props.catalog.contextWindow : effectiveOutput()
}
function stopsFor(key: SliderKey): number[] {
  const context = props.catalog.contextWindow ?? DEFAULT_MAX
  // The context window is the ceiling of its own row; an output the catalog
  // states above it keeps what it declared.
  const max = key === 'contextWindow' ? context : Math.max(context, effectiveOutput())
  const official = officialFor(key)
  const min = niceFloor(max / (key === 'contextWindow' ? 8 : 32))
  /* 其余与现状一致 */
```

### Step 4：`ProtocolPicker.vue`

1. 页面 `<select>`：删除占位 `<option>`；`:value="selectValue"`（未选服务商时草稿已写第一项，见 Step 2，显示与草稿一致）。`pageOptions`、`selectValue`、`onSelect` 不变。
2. 抽屉触发钮 `button.proto__head` 加 `:disabled="disabled"`。
3. 新增组合框分支，条件 `allowVerbatim`（两种外观都走它），放在最前：

```html
  <div v-if="allowVerbatim" ref="rootRef" class="proto__combo" :class="{ 'proto__combo--page': page }">
    <input
      :id="id"
      class="proto__combo-input"
      :class="{ 'proto__combo-input--page': page, 'proto__combo-input--verbatim': verbatim }"
      type="text"
      role="combobox"
      aria-autocomplete="none"
      :aria-expanded="open"
      aria-controls="model-protocols"
      :aria-activedescendant="open ? `model-protocol-${active}` : undefined"
      :aria-invalid="invalid ? 'true' : undefined"
      :aria-describedby="describedBy"
      :placeholder="'/chat/completions'"
      autocomplete="off"
      spellcheck="false"
      data-testid="models-protocol-input"
      :value="verbatim ? t('models.customProtocol') : modelValue"
      @input="onType"
      @focus="verbatim && ($event.target as HTMLInputElement).select()"
      @keydown.down.prevent="onArrow(1)"
      @keydown.up.prevent="onArrow(-1)"
      @keydown.enter.prevent="open && choose(active)"
      @keydown.escape.prevent="close(true)"
      @keydown.tab="close(false)"
    />
    <button type="button" class="proto__combo-toggle" aria-haspopup="listbox" :aria-expanded="open" aria-controls="model-protocols"
      :aria-label="t('models.protocol')" data-testid="models-protocol-trigger" @click="open ? close(true) : openList()">
      <ChevronDown class="size-3.5" aria-hidden="true" />
    </button>
    <div v-if="open" id="model-protocols" class="proto__combo-pop" :class="{ 'proto__combo-pop--page': page }" role="listbox">
      <template v-for="(option, index) in choices" :key="option.key">
        <div v-if="option.divide" class="proto__divider" />
        <div class="proto__opt" :class="{ 'proto__opt--on': index === active }" :id="`model-protocol-${index}`" role="option"
          :aria-selected="index === active" @click="choose(index)" @mousedown.prevent>
          <span class="proto__opt-body">
            <span class="proto__name">{{ option.name }}</span>
            <span class="proto__path" :class="{ 'proto__path--ui': option.verbatim }">{{ option.detail }}</span>
          </span>
        </div>
      </template>
    </div>
  </div>
```

   脚本：`choices` 为三种协议（`PAGE_ORDER` 顺序，`detail` 为路径）加第四项 `{ key: 'verbatim', name: t('models.customProtocol'), detail: t('models.customProtocolDesc'), verbatim: true, divide: true }`；`openList()` 把 `active` 设为当前值所在项（`verbatim` 为真取第四项，找不到为 0）并 `open = true`；`onArrow(step)` 未打开则 `openList()`，否则 `(active + step + choices.length) % choices.length`；`choose(index)`：第四项 `emit('update:verbatim', true)`（不发 `modelValue`），其余 `emit('update:verbatim', false)` 加 `emit('update:modelValue', path)`，然后 `close(true)`；`onType(event)`：`verbatim` 为真先 `emit('update:verbatim', false)`，再 `emit('update:modelValue', 输入框的值)`；`close(restoreFocus)` 关列表并在需要时把焦点放回输入框；沿用现有的文档 `pointerdown` 外点关闭（`rootRef`）。
4. 样式：抽屉下 `.proto__combo-input` 复用 `.proto__head` 的尺寸与配色、右侧留出箭钮位置；`.proto__combo-pop` 复用 `.proto__pop`。页面下（`--page` 修饰）照 `modelFormPage.css:597-694` 里接口地址组合框的页面覆盖：输入框 30px 高、圆角 2px、`--input` 底色、右侧 30px 内边距；箭钮 28px；浮层与 `.mf-pop`/`.mf-opt` 同尺寸同令牌；`proto__combo-input--verbatim` 用界面字体，其余用等宽。380px 宽度下与接口地址组合框左右边缘对齐。

### Step 5：`modelFormPage.css`

追加（令牌名与文件 `:19-41` 一致）：

```css
.mf-switch-row { display: flex; align-items: center; justify-content: space-between; gap: 12px; min-height: 30px; font-size: 12px; cursor: pointer; }
.mf-switch { position: relative; flex: none; width: 30px; height: 16px; margin: 0; appearance: none; -webkit-appearance: none; border: 1px solid var(--input-border); border-radius: 9px; background: transparent; cursor: pointer; transition: background-color .12s ease, border-color .12s ease; }
.mf-switch::before { content: ""; position: absolute; top: 2px; left: 2px; width: 10px; height: 10px; border-radius: 50%; background: var(--muted); transition: transform .12s ease, background-color .12s ease; }
.mf-switch-row:hover .mf-switch { border-color: var(--fg); }
.mf-switch:checked, .mf-switch-row:hover .mf-switch:checked { border-color: var(--button); background: var(--button); }
.mf-switch-row:hover .mf-switch:checked { border-color: var(--button-hover); background: var(--button-hover); }
.mf-switch:checked::before { background: var(--button-fg); transform: translateX(14px); }
.mf-switch:focus-visible { outline: 1px solid var(--focus); outline-offset: 2px; }
```

### Step 6：单元测试

既有断言按新规则改，行为变化处补用例（删除的语义不补测试）：

- `effortLabel.test.ts`：`EFFORT_CHOICES` 含 `none` 且排第一。
- `ModelFormDrawer.test.ts`（抽屉）：
  - `:361` 改为「目录列了 none 才有『关闭』」：目录 `efforts: ['none','low','medium']` 得 `['none','low','medium']`；另加一条目录 `efforts: ['low','medium']`、`reasoningOff: true` 仍得 `['low','medium']`。
  - `:389` 改为「取消勾选『关闭』」：目录未命中、勾了 `none/low/high` 且存量默认 `none`，点 `[data-effort="none"]` 后选项变 `['low','high']`，保存体 `defaultEffort 'high'`、`reasoningOff` 不为真。
  - 新增：关掉 `data-switch="reasoning"` 后抽屉里没有 `[data-effort]` 与默认档位 `Select`。
  - 新增：未命中时勾 `none` 与 `low`，保存体 `caps.reasoningOff === true`、`caps.efforts` 为 `['low']`。
  - 新增：目录命中的行即使存量带 `efforts`，保存体 `caps` 里没有 `efforts` 与 `reasoning_off`。
  - 新增：选一条 OpenAI 已登记线路后 `models-protocol-trigger` 带 `disabled`，手输其他地址后去掉。
  - 新增：自定义行手输 `chat/completions` 时保存被拦；`/v1/run` 可保存且保存体 `apiPath` 为 `/v1/run`、`urlVerbatim` 为假。
- `ProtocolPicker.test.ts`：
  - 原三条「自定义协议」「当前路径」用例改到组合框上：第四项在分隔线后、选中只发 `update:verbatim(true)`；手输发路径并清 `verbatim`；`verbatim` 为真时输入框显示「自定义协议」。
  - 新增页面用例：空值时 `select` 没有占位 `option`、显示第一项；`disabled` 透传。
- `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`：
  - `:288` 扩展：选一条 OpenAI 已登记线路同样 `disabled` 且值为 `/chat/completions`；手输非登记地址解锁；手输回登记地址重新锁定并把协议写成该线路的。
  - `:404-431`：两个 `[role="switch"]`（主代理、支持思考模式）加一行四个复选框；删除 `:421` 对 `data-switch="reasoningOff"` 的断言；默认档位 `select` 的断言不变。
  - `:595-615`：提示改「请选择或输入接口协议。」，在 `models-protocol-input` 上 `setValue('/chat/completions')`；加一条 `setValue('chat/completions')` 得「接口协议必须是以 / 开头的路径。」。
  - `:691` `#mf-protocol` 在非自定义下仍是 `select`；加一条自定义下它是 `input`。
  - 新增：关掉支持思考模式后档位框、默认档位、查询中都不可见；选「自定义协议」后保存体 `urlVerbatim` 为真、`apiPath` 为 `/chat/completions`。
  - 滑块新增：目录 `context 4000 / output 50000` 时输出行最右档 `50K`；目录 `context 16384`、无输出时输出行停在 `16K`。
- `frontend/e2e/settings-models.spec.ts`：`:124,155` 点的是抽屉触发钮；自定义行改成组合框后触发钮仍带 `data-testid="models-protocol-trigger"`，按实跑结果修断言。

### Step 7：布局门禁

按计划 438 Step 5 的两遍跑法更新并运行 `plans/422-layout-gate.cjs` 表单段：`capsFields === 8` 按夹具（目录给了档位）重数为 7（输入、主代理、支持思考模式、默认档位、上下文、最大输出、请求参数）；`checkboxRows >= 4` 改为 `>= 1`；`:621-622` 与 `:643` 对协议 `select` 的断言保留（夹具服务商非自定义）；`:677-690` 的锁定断言按新规则仍成立，实跑确认；加一条「主代理与支持思考模式两行是 `[role="switch"]`」。两遍都带 `GATE_NO_SHOTS=1` 或 `GATE_SHOT_DIR`。

### Step 8：验证

```bash
cd frontend && pnpm typecheck && pnpm test && cd ..
cd editors/vscode/webview && npm run build && pnpm typecheck && pnpm test && cd ../../..
GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node plans/422-layout-gate.cjs | tail -3
GATE_CHANNEL=chrome GATE_HEADED=1 GATE_SHOT_DIR="$TMPDIR/444-shots" node plans/422-layout-gate.cjs | tail -3
scripts/acceptance/web_e2e.sh frontend/e2e/settings-models.spec.ts     # 按脚本自己的用法传参
git status --short                                                   # 没有 plans/ 下的截图残留
```

目检 `$TMPDIR/444-shots`：页面 340/380/440 与页签宽度下，两个开关、协议下拉、档位行与原型稿并排一致；深浅主题各看一遍。

### Step 9：收尾

- 在本计划末尾追加 `## Implementation Status`；`plans/README.md` 本计划行改为 DONE。提交与合并按派发时的约定，不要 push。

## Verification

- `frontend` 与 webview 的 typecheck、单测全绿；改动的既有断言与新增用例都对新规则承重。
- 布局门禁两遍通过，headed 本机 Chrome 的截图逐张目检。
- Web e2e 的模型设置用例通过。

## Done criteria

- [ ] 两种外观都没有「允许关闭思考」控件；「关闭」是档位框第一项，目录未命中时勾了才进默认档位下拉第一项。
- [ ] 目录命中的模型档位完全按目录；命中但无档位时整组字段不显示。
- [ ] 支持思考模式关掉后，档位框、默认档位下拉、查询中都隐藏；两面的开关文案是「支持思考模式」。
- [ ] 页面上主代理与支持思考模式是开关；VS Code 页 380px 下与原型稿并排一致。
- [ ] 接口地址是已登记线路时协议禁用并取该线路协议；其他地址启用且值不变；页面下拉无占位行，初始显示第一项。
- [ ] 自定义服务商的协议可选可输：三种协议（名称加路径）、「自定义协议」第四项行为不变、手输以 `/` 开头的路径并按「接口地址 + 路径」保存。
- [ ] 保存体：目录命中不发 `efforts`/`reasoning_off`；未命中发勾选档位（不含 `none`），勾了「关闭」才发 `reasoning_off: true`。
- [ ] 页面滑块按 R6；门禁、单测、typecheck、Web e2e 全过。
- [ ] 只改 Files to change 列出的文件。

## STOP conditions

- 443 未落 dev，或 Drift check 不符。
- 需要改网关、Go 代码、终端、`EndpointInput.vue` 或抽屉的滑块才能完成。
- `pnpm test` 或 webview 测试出现与本计划无关的红灯：记录清单后继续；新增失败即 STOP。
- 布局门禁在 headed 本机 Chrome 下因环境起不来（命令与报错原文停下报告）。

## Maintenance notes

- 原型稿是合同：再有改动先改 `plans/434-vscode-add-model-redesign-prototype.html`，再同步到这里与 445。
- 网关更新是整体替换，所以「不发」就是「清空存量覆盖值」；终端的保存路径是「nil 保留」，445 另行处理。
- 网关把目录的 0 当作无数据，页面滑块没有 0 档；原型稿对显式 0 按 `0K` 回显，是已知差异。
- 存量行若地址是已登记线路而协议与线路不一致，打开时以线路为准改写草稿（不标脏），保存后才落库。
