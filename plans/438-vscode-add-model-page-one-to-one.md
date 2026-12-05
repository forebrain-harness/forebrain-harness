# 438 · VS Code 插件「添加模型」页 1:1 还原 434 原型稿（摊平高级配置、修默认思考强度选择器图标、测试连接按钮条件显示）+ 原型稿同步

**Status**: DONE（已合并 dev `a558ae11`）
**Baseline**: `dev` `087acdc5`（plans 435–437 已合并；`plans/434-vscode-add-model-redesign-prototype.html` 已入 git 且干净）
**Priority**: P0 · **Effort**: L · **Risk**: MED（web 与 VS Code 共用 `ModelFormDrawer.vue` 与 5 个子组件；全部改动走 `page` 分支，web 抽屉必须零变化）
**Depends on**: 434（视觉契约＝原型稿）、437（摊平与「思考强度必选」已落地）

## Why

owner 2026-12-04 原话（附截图）：

> 「如截图所示，vscode插件端添加模型的UI有严重问题，非常丑，样式有很多问题，且没有1比1还原html原型稿。plans/434-vscode-add-model-redesign-prototype.html。最新需求：高级配置分组去掉，把高级配置里的配置项打平，这个跟原型稿不一致，是我的要求。其他必须1比1还原原型稿。」
>
> 「原型稿里的默认思考强度选择器右侧的图标样式有bug，实现的时候必须修复」
>
> 「完成实现后，html原型稿必须同步，与最新实现保持一致」
>
> 「还有一个问题：现在测试连接按钮在api key输入框右侧，但是点击测试连接按钮后会报错，模型名称有值时才能测试连接，所以测试连接按钮必须改一下位置，要加一个UX，默认隐藏，只有满足测试连接的条件才显示」

owner 裁决（2026-12-04，AskUserQuestion 已答）：原型稿「高级配置」里没有的 6 个字段——**思考模式、允许关闭思考、支持的思考强度（仅官方数据没列档位时出现）、上下文窗口、最大输出、数据服务商（仅自定义服务商）**——**保留**，按原型稿的字段样式画进插件页，并把原型稿同步补上。

### owner 追加裁决（2026-12-04，实施中，AskUserQuestion 已答）

> 「我说了测试连接按钮的位置不能跟api key输入框下面或者旁边，因为没有输入模型名称的情况下，点击测试连接报错」→ 问「按钮改放哪里？」答：**模型名称字段下方**。

- **测试连接按钮不得放在 API Key 输入框的下方或旁边**；改放**模型名称字段下方**：在 `.mf-field--model` 内，模型名称输入框与其错误段落之后，独立一行（按钮 + 结果），样式沿用 `.mf-test-row`。
- 「默认隐藏、满足条件才显示」的规则不变（`canTest` = `pageProblems()` 全通过）。
- 本裁决**取代**下文这几处原文，其余不变：
  - 「方案 4」第 3 条里 API Key 字段中的 `div.mf-test-row`（`:187`）→ 移到第 4 条的模型名称字段里（`:188`）。
  - 「Step 5」门禁第 4 步的「`models-test` 出现且其 `top` ≥ API Key 输入框的 `bottom`」→ 改为「`models-test` 在 `.mf-field--model` 内，且其 `top` ≥ 模型名称输入框的 `bottom`」。
  - 「Step 7」原型稿同步第 4 条：`.test-row` 从 API Key 字段移到模型名称字段（`#model-error` 之后），`.review-caption` 里关于测试连接按钮的句子同步改写。
  - 「原型稿要还原的事实」里「API Key（下方 `.test-row`…）」一句按本裁决读。

### owner 追加裁决二（2026-12-04，实施中，AskUserQuestion 已答）

> 「上下文窗口和最大输出的输入框是否可以改成滑块？」→ 问「要哪种形态？」答：**「2 + 官方数据/models.json有值时作为默认值，回显到滑块对应位置」**（2＝只用滑块）。

- 插件页的**上下文窗口**与**最大输出**改成**只用滑块**（原生 `<input type="range">`，按档位取值），去掉这两个字段的数字输入框；web 抽屉不变（仍用 `setNumber` 的输入框）。
- **官方数据（catalog / `assets/models.json`）有值时它就是默认值，滑块停在它对应的档位**；没动过就不写覆盖值（`draft[key]` 保持 `undefined`，`capsWrite` 照旧不写）——与今天「空输入框＝跟随官方数据」同义。
- **档位**按 `assets/models.json` 的实际取值定（实测上下文 448–10,000,000、输出 1–2,000,000，共 811 / 770 条）：
  - 上下文窗口：`4096, 8192, 16384, 32768, 65536, 131072, 200000, 262144, 400000, 524288, 1000000, 2000000, 4000000, 10000000`
  - 最大输出：`1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 384000, 524288, 1000000, 2000000`
  - 官方值不在档位上时：滑块停在**最近的一档**，数值文字显示**官方值本身**；一动滑块就写档位值。
- **「跟随官方数据」勾选**：勾着＝没有覆盖值（`draft[key] === undefined`）；取消勾选或拖动滑块＝写当前档位值；重新勾上＝清掉覆盖值。官方数据也没有时：滑块停在最低档，数值文字显示「未设置」。
- 原型稿同步（两个字段换成同形的滑块行 + 勾选）；Step 4 / Step 5 的相关断言按此改；新增 locale 键 `models.pageFollowCatalog`（跟随官方数据 / Follow the model data）与 `models.pageNotSet`（未设置 / Not set）。
- 本裁决**取代**：方案 3 里 `ModelCapsFields` page 行的「上下文窗口 → 最大输出（`div.mf-num > input.mf-control[data-field=…]` + `span.mf-unit`「词元」，placeholder 为目录值）」；Step 4 用例 8 里「「上下文窗口」「最大输出」是 `input[data-field=…]`」；Step 5 门禁第 4 步里与这两个字段相关的部分（若有）。其余不变。

### owner 追加裁决三、四（2026-12-04，实施中）

> 「不要加"官方数据"/"未设置"这种废话说明文案和"跟随官方数据"这个checkbox和"词元"，对用户无价值，数字必须以K或M为单位，参考截图」
>
> 「上下文窗口和最大输出肯定说的是token/词元，已经普及的常识不要加额外的说明或者文案」
>
> 「截图只是让你参考单位，UI组件还是用滑块」
>
> 「滑块的UI最好采用这种样式」（附截图：粗圆角轨道 + 左侧已选段填色 + 细竖条滑块头 + 轨道下方刻度线与 K/M 标签，当前值的标签加粗）

- 两个字段**只有滑块和它的刻度标签**：不写「官方数据」「未设置」「词元」，没有「跟随官方数据」勾选；`models.pageFollowCatalog` / `models.pageNotSet` / `models.pageOfficialValue` 三个键不加（执行器在修订轮 2 里加过，要删掉）。
- 数值一律 K/M：`v >= 1_000_000` → `(v / 1_000_000)` 最多一位小数、去掉 `.0`、加 `M`；否则 `Math.round(v / 1000)` 加 `K`。
- 滑块样式按截图：粗圆角轨道、已选段填色、细竖条滑块头；轨道下方每个档位一条刻度线，主要档位标 K/M 标签，**当前档位的标签加粗**（当前档位没有常驻标签时，在它的刻度上临时画一个加粗标签，与之相撞的常驻标签让位）；没有值可显示时（无官方数据且未设置）不加粗任何标签。
- 档位改成十进制整值（标签干净）：上下文 `4000, 8000, 16000, 32000, 64000, 128000, 200000, 256000, 400000, 512000, 1000000, 2000000, 4000000, 10000000`；输出 `1000, 2000, 4000, 8000, 16000, 32000, 64000, 128000, 256000, 384000, 512000, 1000000, 2000000`。
- 语义不变：官方数据有值且不在档位上时把它插进档位序列，未动过的字段不写覆盖值；无官方数据时最左一档＝不设置（空标签），拖回最左即清掉覆盖值。
- 本裁决**取代**「追加裁决二」里关于勾选框、说明文字、「词元」和二进制档位的部分；其余不变。

### owner 追加裁决五（2026-12-04，小样阶段）

> 「models.json的context数据就是最大值，上下文窗口和最大输出都不能超过这个最大值。如果models.json里没有找不到当前模型的context数据，最大值为1M」

- **上限＝models.json 里该模型的 `limit.context`**；查不到时上限 **1M**。上下文窗口与最大输出两行的**最高一档都是这个上限**，固定档位里超过上限的不出现。
- 固定档位（四倍一档）：`1000, 4000, 16000, 64000, 256000, 1000000, 4000000, 16000000`。该行自己的官方值（上下文＝上限本身；输出＝`limit.output`）不在档位里且低于上限时，插成一档；这一行没有任何官方值时，最左多一档「不设置」（没有标签）。
- 标签：档位少，**每个档位一个 K/M 标签**，当前档位加粗；不再有「主要档位 + 临时标签」那套（裁决四里那一句按此读）。
- 小样：`plans/438-slider-mockup.html`（三组：context 128000 / 262144 / 无；上限、插档、K/M 标签、当前档加粗都已按裁决三/四/五实现，可拖动）。
- 本裁决**取代**裁决三/四里的档位表；其余不变。

### owner 追加裁决六（2026-12-04，小样阶段）

> 「删掉"不设置"档位，不需要这个档位，上下文窗口和最大输出的最低档位不能太小，最低档位必须根据models.json里的context值计算一个合理的值，如果models.json里的没有context，上下文窗口的最低档位根据1M计算一个值，最大输出的最低档位设为16K」

- **删掉「不设置」档位**：一行只有真实档位。没动过的字段不写覆盖值，滑块停在默认档位（该行官方值在档位上就停它，否则停上限）。
- **最低档位按上限算**：上下文窗口＝上限的 1/8，最大输出＝上限的 1/32，向下取整到整档（1K、2K、4K … 16M）。上限查不到时按 1M 算，所以最大输出最低档是 16K、上下文窗口最低档是 64K。上限本身比算出的最低档还小时，这一行只有上限一档。
- 一行的档位＝最低档、固定档位（1K、4K、16K、64K、256K、1M、4M、16M）里介于两者之间的、上限；该行自己的官方值不在档位里且介于两者之间时插一档。
- 小样 `plans/438-slider-mockup.html` 已按此更新。
- 本裁决**取代**裁决五里的「最左一档＝不设置」；其余不变。

### owner 追加裁决七（2026-12-04，小样阶段）

> 「滑块再宽一点」

- 滑块轨道和它下面的刻度尺**比其它字段那一列每边宽 8px**（窄屏下离页面边缘 6px），滑块头的行程留白从 8px 收到 4px。小样 `plans/438-slider-mockup.html` 已按此更新。

### owner 追加裁决八（2026-12-04，小样阶段）

> 「再宽一点，还是不容易点中」

- 轨道与刻度尺再加宽：**离页面边缘 4px**（窄屏 14px 内边距下即每边比字段列宽 10px）。
- **整条轨道都是点按区**：按下即跳到最近的档位，按住拖动跟随（`touch-action: none`、`setPointerCapture`）；隐藏的原生 `range` 只留键盘与无障碍语义（`pointer-events: none`），不需要瞄准滑块头。
- 小样 `plans/438-slider-mockup.html` 已按此更新，并用真实鼠标事件验过（点轨道任意位置即跳到最近档位）。

### owner 追加裁决九（2026-12-04，小样阶段）

> 「我说的"加宽"不是指轨道和刻度尺，是指滑块头。整条轨道都是点按区继续保留」
>
> 「轨道和刻度尺和页面边缘保持适当边距，与表单其他配置项保持一致，左右对齐」

- **加宽的是滑块头**：竖条 12px × 22px（radius 3px），行程留白 7px。
- **轨道与刻度尺回到与其它字段同一列**（不加负边距），左右与其它控件对齐。
- 整条轨道仍是点按区（裁决八保留）。
- 小样 `plans/438-slider-mockup.html` 已按此更新；六条轨道都用真实鼠标按压验过（按在 1/3 处跳到最近档位，按在 90% 处跳到最高档）。
- 本裁决**取代**裁决七、八里关于轨道 / 刻度尺加宽的部分；其余不变。

### owner 追加裁决十（2026-12-04，小样阶段）

> 「滑块头再细长一些」

- 滑块头改成 **6px × 28px**（radius 3px），行程留白 4px；轨道与刻度尺的对齐、整条轨道点按、档位与上限规则都不变。
- 小样 `plans/438-slider-mockup.html` 已按此更新，六条轨道重新用真实鼠标按压验过。

### 根因（已核实，不是猜测）

插件的添加/编辑模型页就是 web 的 `ModelFormDrawer.vue`（`variant="settings-page"`），页内用的是 web 的 shadcn/reka 控件与 `--forebrain-*` 令牌；原型稿用的是 VS Code 原生设置页版式（原生 `<select>`、原生 checkbox、绝对定位 popover、30px 控件、12px/600 标签、`--vscode-*` 令牌）。DOM 与样式两处都不同，所以不是 1:1。

- `editors/vscode/webview/src/components/settings/SettingsPages.vue:6-22`：`<div class="fhs"><ModelFormDrawer variant="settings-page" …>`。
- `editors/vscode/webview/src/main.ts:6` `import '@/assets/main.css'`——webview 里加载了 web 的全局样式，所以 web 主题在插件里生效。
- `frontend/src/components/models/ModelFormDrawer.vue:78-211`：字段全部是 `ProviderCombobox`（reka `Popover` + `Command`，portal 到 body）、`EndpointInput`、`ProtocolPicker`（自绘下拉）、`ModelNameInput`、`SwitchComponent`、`ModelCapsFields`（`Select` + CodeMirror `ParamsJsonField`）。
- `frontend/src/components/models/ModelFormPage.vue`：页壳只有标题栏/页脚，`mfp-head` 34px（原型 40px），图标是 lucide 的 `ArrowLeft`/`PanelTop`（原型是两条内联 SVG 路径）。

### 「测试连接」报错的根因（已读后端）

`POST /api/llm-models/test` → `handleLLMModelTest`（`pkg/gateway/models_api.go:899`）先过 `llmModelFromWrite`（`:1138-1235`）再过 `process.ProbeLLMModel`（`pkg/process/llm_models.go:907`）。后端硬性前置：模型名（`请填写模型名`，`:1174`）、接口地址非空且 `llmBaseURLLooksHTTP`（`:1177-1181`、`:1324`，scheme 必须是 http/https 且 host 非空）、自定义服务商必须选协议（`请选择接口协议`，`:1195`）、请求参数必须是 JSON 对象（`ParseLLMRequestParamsJSON`，`pkg/config/agent_llm.go:273`；`:1223`）、provider 非空（`provider is required`）。前端 `test()`（`ModelFormDrawer.vue:989-1009`）不校验就发，所以空模型名时按钮一点就报错。API Key **不是**硬前置：编辑行无 key 时后端用行内 key（`:925-928`），新增行无 key 会得到 `the API key was refused` 这类测试结论——所以按钮的出现条件不包含 Key。

### 「默认思考强度」右侧图标的根因（成因未确认，按构造消除）

原型稿里「接口协议」用 `.protocol-select` 包住 `<select>` 并 `appearance: none` + 自绘 `.protocol-chevron`（`:149-153`、`:276-283`）；「默认思考强度」是裸 `<select class="control">`（`:329`），`appearance` 保持 `auto`，右侧箭头由浏览器自绘。owner 截图里它是一个比控件更高、越出右边框、带自己底色的方块；截图来自哪个渲染器 owner 没有说明，**成因未确认**：本机 Chrome 159.0.8154.58（headless 与 headed、1x 与 2x）里箭头都画在控件内，复现不出分离方块。修法按构造消除：`appearance: none` + 自绘 chevron 绝对定位在控件内（与协议选择器同一套），浏览器不再绘制任何原生箭头，owner 截图里的形态不可能再出现。**验收判据**：真机 Chrome 下「默认思考强度」与「接口协议」两个选择器的右侧图标是同一个自绘 chevron（`getComputedStyle(select).appearance === 'none'` 且同包内有一个 `svg`），不再依赖原生箭头。

## 原型稿要还原的事实（逐行读过，941 行）

版式常量（`plans/434-vscode-add-model-redesign-prototype.html:89-190`）：

| 元素 | 原型稿 |
|---|---|
| 页头 | 高 40px，`padding: 0 10px 0 7px`，gap 7px，下边框 `--line`；标题 13px/600；图标钮 26×26、radius 3px、muted，悬停 `--hover` 底 + `--fg` 字 |
| 表单容器 | `width: min(100%, 640px); margin: 0 auto; padding: 18px 20px 24px`；`@media (max-width: 540px)` 时 `padding: 14px 14px 20px`（窄屏只换内边距） |
| 字段 | `.field` 纵向 flex、gap 5px、`padding: 12px 0`；`.field + .field` 上边框 `--line`；`.field.model-field` 无上边框 |
| 标签 | 12px / 600 |
| 控件 | 高 30px、`padding: 4px 8px`、1px `--input-border`、radius 2px、底 `--input`、字 12.5px；等宽字段 `12px var(--mono)` |
| popover | 绝对定位 `top: calc(100% + 4px)`、宽 100%、1px `--input-border`、radius 3px、底 `--input`、阴影；搜索框高 28px、左内边距 28px、放大镜图标 13px；列表 `max-height: 238px`、`padding: 4px`；选项 `min-height: 32px`、`padding: 6px 8px`；选中底 `--selected`；对勾 13px 只在选中项可见 |
| 焦点 | `:focus-visible` `outline: 1px solid var(--focus); outline-offset: -1px` |
| 按钮 | `min-height: 28px`、`padding: 3px 11px`、radius 2px、12px；次要＝透明底 + 1px `--input-border`；主要＝`--button` 底 + `--button-fg` 字；禁用 `opacity: .55` |
| 页脚 | `min-height: 48px`、`padding: 9px 20px`（≤540px 时 `9px 14px`）、上边框、按钮 `min-width: 62px`，取消在左保存在右 |
| 错误文案 | 11.5px、`--error` |

字段与顺序（原型稿 `:242-337`）：服务商 → 接口地址 → 接口协议 → API Key（下方 `.test-row`：测试连接按钮 + 结果）→ 模型名称（`.model-field`，无上边框）→ 高级配置折叠（支持的输入 / 主代理可用它派子代理 / 默认思考强度 / 请求参数）。

交互（原型稿 `:365-938`）：服务商 popover 带搜索、方向键、Enter、Esc、Tab、点外关闭，无分组标题，「自定义」是列表最后一项，空结果文案「没有匹配的服务商，可选择「自定义」。」；接口地址箭头在该服务商有 ≥1 条线路时出现（web 现在是 >1），列表不按输入过滤；选中 Anthropic 兼容线路即把协议锁成 Anthropic 并置灰，手改地址解锁；模型名称箭头只在真拉到非空列表时出现；Key 输入 200ms 防抖、失焦立即拉列表；保存/测试前校验并显示内联错误（请选择服务商。/ 请填写模型名称。/ 请求参数不是有效的 JSON，请检查括号和引号。）；有未保存更改时点返回或取消弹「放弃未保存的更改？」。

## 现状摘录（基线 `087acdc5`）

`frontend/src/components/models/ModelFormDrawer.vue`（模板 `:2-9`、`:78-211`、`:244-257`）：

```html
<component :is="shell" :open="isPage ? undefined : open" :title="shellTitle" :on-open-tab="onOpenTab" @close="emit('close')">
  <div :class="{ 'mf-page': isPage }">
    <template v-if="sourceRow"> …订阅行只读视图… </template>
    <template v-else> …web 字段（ProviderCombobox / EndpointInput / ProtocolPicker / keyrow / ModelNameInput / 目录服务商 / SwitchComponent / ModelCapsFields）… </template>
  </div>
  …dup / saveError 两条错误块…
  <template #footer> 取消 / 保存（web 的 Button） </template>
</component>
```

```ts
const isPage = computed(() => props.variant === 'settings-page')
const shell = computed(() => (isPage.value ? ModelFormPage : ForebrainDrawer))
```

`editors/vscode/webview/src/components/settings/settings.css:75-126` 也定义 `.fhs .page-head`（34px）、`.fhs .page-title`、`.fhs .iconbtn`、`.fhs .page-body`、`.fhs .btn`（26px）；`frontend/src/assets/main.css` 与各组件里有 44 处 `.btn`、3 处 `.field`、2 处 `.mono`。**所以本页所有类名必须带前缀**（`mf-` / `mfp-`），不能照抄原型稿的通用类名。

`plans/422-layout-gate.cjs:520-563` 的表单断言已经过期（437 删了折叠）：本机实跑（scratch 副本加 `channel: "chrome"`，`GATE_NO_SHOTS=1`）在第一条就红——

```
AssertionError [ERR_ASSERTION]: 高级配置 stays closed until asked
+ undefined  - 'false'
```

## 工作树现状（不得触碰）

基线时 `git status --short` 有 9 个外来 ` M`：`assets/models.json`、`pkg/config/provider_registry{,_test}.go`、`pkg/process/llm_models.go`、`pkg/process/setup{,_test}.go`、`pkg/tui/chat_session_test.go`、`pkg/tui/setup{,_test}.go`。这是另一个 agent 的未提交 WIP（MiniMax 线路去重、`CapPDF/CapVideo/CapAudio`、TUI setup），与本计划 in-scope 路径零交集。**不改、不 stash、不 revert、不提交**；它们若让某条命令失败，报告即可。本计划开始后 `git status --short` 另有 ` M plans/README.md` 与 `?? plans/438-vscode-add-model-page-one-to-one.md`——这两个是本计划自己的。Step 0 记下那 9 个文件 diff 的 sha1，Done criteria 用它证明没被碰过。

## 范围

**In scope（只这些路径可改）**

- `frontend/src/components/models/modelFormPage.css`（新建）
- `frontend/src/components/models/ModelFormPage.vue`
- `frontend/src/components/models/ModelFormDrawer.vue`
- `frontend/src/components/models/{ProviderCombobox,ProtocolPicker,EndpointInput,ModelNameInput,ModelCapsFields}.vue`
- `frontend/src/locales/index.ts`（只新增 `models.page*` 键，zh + en）
- `editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`
- `plans/422-layout-gate.cjs`
- `plans/434-vscode-add-model-redesign-prototype.html`
- `plans/438-vscode-add-model-page-one-to-one.md`（本文件）、`plans/README.md`（索引行）

**Out of scope（明确不动）**

- web 抽屉的版式与行为（`variant="drawer"` 的 DOM、样式、`test()` 的发包时机、Switch、CodeMirror 参数框一律保持原样）；`frontend/src/components/models/ModelFormDrawer.test.ts` 一个字不改且必须全绿。
- 订阅行只读视图（`sourceRow` 分支）、模型列表页、账号页、登录页；`plans/422-vscode-models-settings-prototype.html`。
- `pkg/**`、`assets/**`、TUI、网关。`editors/vscode/**`（宿主 TS）不动。

## 方案

### 命名与令牌

- 页壳沿用 `mfp-*`（`mfp`/`mfp-head`/`mfp-title`/`mfp-iconbtn`/`mfp-body`/`mfp-foot`/`mfp-btn`/`mfp-btn--primary`/`mfp-btn--secondary`）；表单字段一律 `mf-*`（`mf-field`/`mf-field--model`/`mf-connection`/`mf-label`/`mf-error`/`mf-control`/`mf-mono`/`mf-icon`/`mf-pop`/`mf-list`/`mf-opt`/`mf-empty`/`mf-check`/`mf-caps`/`mf-params`/`mf-num`/`mf-unit`/`mf-note`/`mf-select`/`mf-chevron`/`mf-secret`/`mf-eye`/`mf-test-row`/`mf-test-result`/`mf-spin`/`mf-dialog`…）。唯一不带前缀的是根 `.mfp` 与既有 `.mf-page`。除 `ModelFormPage.vue` 自己的 `mfp-*`（本计划要并入样式表）和 `ModelFormDrawer.vue` 的 `.mf-page` 外，全仓（`frontend/src`、`editors/vscode/webview/src`、`ai-elements-vue`）grep 无 `mf-*`/`mfp-*` 类名。
- 原型稿变量 → VS Code 令牌（带 Dark+ 兜底，Light+ 由宿主给值）：

| 原型 | 令牌 |
|---|---|
| `--bg` | `--vscode-editor-background, #1e1e1e` |
| `--fg` | `--vscode-foreground, #cccccc` |
| `--muted` | `--vscode-descriptionForeground, #9d9d9d` |
| `--line` | `--vscode-panel-border, #2b2b2b` |
| `--hover` | `--vscode-list-hoverBackground, #2a2d2e` |
| `--selected` | `--vscode-list-activeSelectionBackground, #37373d` |
| `--input` | `--vscode-input-background, #313131` |
| `--input-border` | `--vscode-input-border, #3c3c3c` |
| `--focus` | `--vscode-focusBorder, #007fd4` |
| `--button` / `--button-hover` / `--button-fg` | `--vscode-button-background, #0e639c` / `--vscode-button-hoverBackground, #1177bb` / `--vscode-button-foreground, #ffffff` |
| `--ok` | `--vscode-testing-iconPassed, #89d185` |
| `--error` | `--vscode-errorForeground, #f48771` |
| placeholder | `--vscode-input-placeholderForeground, #9d9d9d` |
| `--shadow` | `0 3px 12px var(--vscode-widget-shadow, rgba(0,0,0,.48))` |
| `--ui` / `--mono` | `--vscode-font-family, -apple-system, …` / `--vscode-editor-font-family, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace` |

### 1. `modelFormPage.css`（新建，页面的唯一样式来源）

把原型稿 `:89-190` 的规则逐条移植，每条选择器嵌在 `.mfp` 下、类名换成上表前缀；`ModelFormPage.vue` 的 scoped `<style>` 整块删除（内容并入本文件）；`ModelFormDrawer.vue` 里只服务旧页面分支的 scoped 规则 `.mf-page`、`.mf-page .models-field`、`.mf-page .models-field__label`、`.mf-page .models-field__hint/__ok/__bad`（`:1031-1050`）删除（页面分支不再产出 `.models-field`，成了死代码），`.mf-page .src`（`:1051-1054`）**保留**（订阅行卡片在页内仍用 web 样式）。必须包含：

- `.mfp .mf-page`：`width: min(100%, 640px); margin: 0 auto; padding: 18px 20px 24px`，`@media (max-width: 540px)` 时 `padding: 14px 14px 20px`。
- `.mfp .mf-field + .mf-field { border-top: 1px solid … }`、`.mfp .mf-field--model { border-top: 0 }`、`.mfp .mf-connection .mf-field + .mf-field { border-top: 0 }`。
- `.mfp .caps > .mf-field:first-child { border-top: 1px solid … }`：**兄弟选择器按 DOM 树匹配，`display: contents` 不会让 `.caps` 里的首行与上一个字段成为兄弟**（真 Chrome 实测：`.caps` 首行 `border-top: 0px`，外部相邻行 `1px`），所以「模型名称 / 数据服务商」与「支持的输入」之间这条线必须显式给。`.caps` 本身没有样式，不需要 `display: contents`。
- `.mfp .mf-page [aria-invalid="true"] { border-color: <error> }`（原型 `:104`），**必须写在下面的覆写清单之后**：两者都是 0-3-0，靠顺序取胜；写成 `.mfp [aria-invalid="true"]`（0-2-0）会被覆写表的 `.mfp .mf-page .endpoint__input` / `.mname__input` 压住，真 Chrome 实测这两个输入框拿到的仍是 `rgb(60,60,60)`，红框只对页面自己的 `.mf-control` 生效。
- 协议与默认思考强度共用的 `.mf-select`（`position: relative`）+ `.mf-select .mf-control { appearance: none; -webkit-appearance: none; padding-right: 30px }` + `.mf-chevron`（绝对定位 `right: 9px`、`top: 50%`、`translateY(-50%)`、13px、muted、`pointer-events: none`）+ `.mf-control:disabled`（muted 字、`--line` 边框、`--input` 底、`cursor: default`）+ `.mf-chevron--off { opacity: .5 }`。**「默认思考强度」必须用这一套**（图标 bug 的修复）。
- 原生 checkbox：`.mf-check`（12px、gap 7px、`cursor: pointer`）、`input { accent-color: var(--button) }`；`.mf-caps`（flex-wrap、gap `9px 18px`，行内居中）。
- `.mf-num`（`position: relative`）、`.mf-num .mf-control { padding-right: 44px }`、`.mf-unit`（绝对定位右 9px、muted、11.5px）。
- `.mf-test-row`（flex、gap 9px）、`.mf-test-result`（11.5px、muted、`--ok` / `--error` 两态）、`.mf-spin`。
- `.mf-dialog-backdrop`（`position: fixed; inset: 0; z-index: 30; display: grid; place-items: center; padding: 20px; background: rgb(0 0 0 / 28%)`）、`.mf-dialog`（`width: min(100%, 340px)`、`padding: 18px`、1px `--input-border`、radius 4px、底 `--bg`、阴影）、`.mf-dialog-actions`。
- 两条错误块在页内的皮肤：`.mfp .forebrain-err-block`（1px `--vscode-inputValidation-errorBorder, #be1100`、底 `--vscode-inputValidation-errorBackground, #5a1d1d`、字 `--vscode-errorForeground`、radius 2px、12px、`margin: 0 20px 12px`）。
- `@media (prefers-reduced-motion: reduce)` 关掉 `.mf-spin` 动画。

**复用子组件的覆写清单**（`EndpointInput` / `ModelNameInput` 的 DOM 与原型等价，行为复用；它们的 scoped 规则编译成 `.x[data-v-hash]`＝0-2-0，这里用 `.mfp .mf-page .x`＝0-3-0 稳压，不依赖打包顺序；输入框上还挂着 `forebrain-field h-[32px] font-mono text-[12px]`，字族/字号/高度一并覆盖）：

| 选择器（都嵌在 `.mfp .mf-page` 下） | 原型值 |
|---|---|
| `.endpoint__input`、`.mname__input` | `height: 30px; padding: 4px 8px; border: 1px solid <input-border>; border-radius: 2px; background: <input>; color: <fg>; font: 12px <mono>; box-shadow: none; outline: none`；`.mname__input--arrow` 与 `.endpoint__input`（有箭头时）`padding-right: 30px` |
| `.endpoint__input--open`、`.mname__input--open` | `border-color: <focus>; box-shadow: none` |
| `.endpoint__toggle`、`.mname__toggle` | `top: 1px; right: 1px; width: 28px; height: 28px; border-radius: 2px; background: transparent; color: <muted>`；悬停 / `[aria-expanded=true]` → `background: <hover>; color: <fg>`；内层 `svg` 13px、`stroke-width: 1.7` |
| `.endpoint__pop`、`.mname__pop` | `top: calc(100% + 4px); left: 0; right: 0; max-height: 210px; overflow-y: auto; padding: 4px; border: 1px solid <input-border>; border-radius: 3px; background: <input>; box-shadow: <shadow>; z-index: 10` |
| `.endpoint__opt` | `min-height: 32px; padding: 6px 8px; border-radius: 2px; flex-direction: column; align-items: flex-start; gap: 2px; background: transparent`；悬停 / `:focus-visible` → `<hover>`；`.endpoint__opt--on` → `<selected>`；`outline: none`；**内层对勾 `svg { display: none }`**（原型线路项没有对勾） |
| `.endpoint__name` / `.endpoint__url` | 13px `<fg>` / `10.5px <mono>` `<muted>`（`.endpoint__opt--on` 时 `<fg>`） |
| `.mname__opt` | `min-height: 32px; padding: 6px 8px; gap: 7px; border-radius: 2px; font: 11.5px <mono>; background: transparent`；悬停 / `:focus-visible` → `<hover>`；`.mname__opt--on` → `<selected>`；`outline: none`；内层对勾 13px |
| `.mname__id` | `flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap` |

### 2. `ModelFormPage.vue`（页壳 1:1）

- 根 `.mfp` 加 `position: relative`；头高 40px、`padding: 0 10px 0 7px`、gap 7px；图标换成原型的内联 SVG：返回 `<path d="m10 3-5 5 5 5M5 8h8"/>`，在页签打开 `<rect x="2" y="3" width="12" height="10" rx="1"/><path d="M2 6h12M7 6v7"/>`（`viewBox="0 0 16 16"`，15px，`stroke-width: 1.7`）。`data-testid` 三个保持不变。
- 新增可选 prop `inert?: boolean`，绑到 `.mfp-body` 与 `.mfp-foot`（放弃更改对话框打开时用）。
- 页脚 slot 不变（按钮由 drawer 给）。

### 3. 五个子组件的 `page` 分支（web 分支零改动）

- `EndpointInput.vue`：新增 `page?: boolean`（`page` 时**只**把箭头按钮的 `aria-label` 换成 `models.pageEndpointPick`；**输入框不再带 `aria-label`**，可访问名交给 `label[for]`——`aria-label` 在名字计算里优先于关联的 `<label>`，两处都挂「选择…」会把标签名压掉；原型 `:266-267` 也是只有按钮带；**不加根类**——覆写清单走 `.mfp .mf-page .endpoint__*`，加类就是死代码）、`invalid?: boolean`、`describedBy?: string`、`id?: string`（`aria-invalid` / `aria-describedby` / `id` 都绑在真正的 `input.endpoint__input` 上：外部传属性只会落到根 `div.endpoint`，`label[for]` 会指空）。**行为不变**。页面调用必须带 `:placeholder="'https://api.example.com/v1'"`（`EndpointInput.vue:84` 的 `placeholder` 是必填 prop）。
- `ModelNameInput.vue`：新增 `page?: boolean`（不加根类）、`invalid?: boolean`、`describedBy?: string`、`id?: string`（三者都绑在真正的 `input.mname__input` 上）→ `page` 为真时 `watch(() => props.options.length)` 归零就 `open.value = false`（原型 `invalidateProviderModels` 关列表；web 的 spinner 行为与 `ModelNameInput.test.ts:45-60` 不动）；列表打开时输入框的 Enter 要 `preventDefault()`（外壳是真 `<form>`，否则选模型时回车会连带隐式提交）；箭头**按钮**的 `aria-label` 用 `models.pageModelPick`；`page` 时输入框不设 `aria-label`（名字交给 `label[for]`，原型 `:302-303` 同形）。**`aria-invalid` / `aria-describedby` 必须绑在真正的 `input.mname__input` 上**（外部传属性会落到根 `div.mname` 上，实测 `input[data-testid="models-model-name"]` 取不到；`.mfp .mf-page [aria-invalid="true"]` 的红框也就打在无边框的 div 上）。
- `ProviderCombobox.vue`：新增 `page?: boolean`、`invalid?: boolean`、`describedBy?: string` → 走原生 DOM 分支（`v-if="page"` / `v-else` 现有 reka 分支）：`div.mf-provider > button.mf-control.mf-trigger[role=combobox][data-testid=models-provider-trigger]`（`id="mf-provider-trigger"`、`aria-labelledby="mf-provider-label mf-provider-trigger"`——原型 `:246` 就是这么给可访问名的；`:aria-invalid` / `:aria-describedby` 绑在这个 button 上，不是根 div；名称 span + chevron SVG `m4 6 4 4 4-4`）+ `div.mf-pop`（`.mf-search-wrap`：放大镜 SVG + `input.mf-control.mf-search[data-testid=models-provider-search]`；`ul.mf-list[role=listbox]`：`li > button.mf-opt[role=option][data-provider]` 名称 + 对勾 SVG `m3 8 3 3 7-7`；无匹配时 `.mf-empty`）。列表＝非 `loginBacked` 的内置服务商 + 「自定义」垫底；按 `name + ' ' + id` 不区分大小写过滤；`active` 索引 + 方向键循环、Enter 选中、Esc 关闭并把焦点还给触发钮、Tab 关闭、document `pointerdown` 在外部时关闭；打开后 `nextTick` 聚焦搜索框。**逐键的默认行为**（原型 `:804-825`）：搜索框的 ArrowDown / ArrowUp / Enter / Escape 要 `event.preventDefault()`（否则 Enter 会提交整个表单），**Tab 只关列表、不阻止默认**（原型 `:818-819` 没有 `preventDefault`，照字面全阻止会把 Tab 吃掉、焦点出不去）；触发钮的 ArrowDown / Enter / Space 阻止默认并打开，Escape 只关闭。**不做**原型里「选完服务商把焦点跳到模型名称」那一步（那是模型名称还在 API Key 上方时的遗留，owner 已把模型名称移到 API Key 下方；原型同步时一并删掉）。
- `ProtocolPicker.vue`：新增 `page?: boolean`、`disabled?: boolean`、`invalid?: boolean`、`describedBy?: string`、`id?: string` → 原生 `<select class="mf-control" data-testid="models-protocol-select">` 包在 `div.mf-select` 里 + chevron SVG（`disabled` 时加 `mf-chevron--off`；`id` / `:aria-invalid` / `:aria-describedby` 绑在 select 上，不是根 div）。**绑定值用 `computed selectValue = verbatim ? VERBATIM : modelValue`**（`VERBATIM` 见 `:85`；现有 `pick()` 在 verbatim 分支只 emit `update:verbatim`、不改 `modelValue`，直接绑 `modelValue` 会让「自定义协议」选完显示回旧协议）。**页分支用自己的 `PAGE_ORDER = ['/chat/completions', '/v1/messages', '/responses']` 排序，不吃 `props.protocols` 的顺序**（网关给的是 chat / responses / messages，`pkg/gateway/models_api.go:1118-1122`；web 分支的 `ORDER`（`:101`）不动）。再是「当前路径」（`storedPath` 不在这三种里时），最后是「自定义协议」（仅 `allowVerbatim`）；`selectValue` 为空时多一个禁用的占位项「选择接口协议」。`@change` 走现有 `pick()`。web 分支的 `data-testid="models-protocol-trigger"`、`data-protocol` 不动。
- `ModelCapsFields.vue`：新增 `page?: boolean`、`subagentAllowed?: boolean`、`paramsError?: string`，新增 emit `update:subagentAllowed` → `v-if="page"` 走原型行（`mf-field` **直接放在 `.caps` 下，不套 `.caps__rows`，也不画 `.caps__json`**），`v-else` 现有结构原样。page 行顺序与形态：**支持的输入**（4 个原生 checkbox，`data-cap`）→ **主代理可用它派子代理**（checkbox，`data-testid="models-subagent-allowed"`）→ **思考模式**（checkbox，`data-switch="reasoning"`，勾选值 `draft.reasoning !== false`）→ **允许关闭思考**（checkbox，`data-switch="reasoningOff"`，勾选值 `draft.reasoningOff === true`）→ **支持的思考强度**（`v-if="!effortsKnown"`，`data-effort`，`effortLevelLabel`）→ **默认思考强度**（标签 `t('models.pageDefaultEffort')`；`v-if="options.length"`：`div.mf-select > select.mf-control[data-field=defaultEffort]` + chevron，选项文案 `effortLevelLabel(level)`、顺序即 `options` 的顺序；`v-else-if="effortsLoading"` 显示「查询中…」占位行）→ **上下文窗口** → **最大输出**（`div.mf-num > input.mf-control[data-field=…]` + `span.mf-unit`「词元」，placeholder 为目录值）→ **请求参数**（`textarea.mf-control.mf-mono.mf-params[data-testid=models-params]`，placeholder `{"temperature":0.2}`，`paramsError` 非空时 `aria-invalid` + `p.mf-error[role=alert]`）。`setFlag`/`toggleEffort`/`setNumber` 复用现有函数；**没有「默认」选项**（437 已定必选）。**功能损失（1:1 的直接后果，owner 已知悉口径）**：页面按原型稿用 textarea，没有 web 的「格式化」按钮与「已格式化 / JSON 格式有误」提示（`ModelCapsFields.vue:127-148`）；web 抽屉保留。

### 4. `ModelFormDrawer.vue`（页面分支与页面状态）

模板：外壳包一层 `<component :is="isPage ? 'form' : 'div'" :class="{ 'mf-page': isPage }" :novalidate="isPage ? '' : undefined" @submit.prevent="save" @input="onPageInput" @change="onPageChange">`（`novalidate` 只在 form 上出现，web 的 `div` 不带任何新属性）；`<template v-if="sourceRow">` 不变；新增 `<template v-else-if="isPage">` 页面字段；`<template v-else>` 现有 web 字段原样。页面字段（全部 `mf-*`，标签 `label.mf-label[for]` + 控件 `id`；服务商用 `label[id]` + 触发钮 `aria-labelledby`，见第 1 条）：

1. 服务商：`label.mf-label` 带 `id="mf-provider-label"`、**不带 `for`**（可访问名由触发钮的 `aria-labelledby="mf-provider-label mf-provider-trigger"` 给，原型 `:246` 同形）；`ProviderCombobox page v-model="draft.provider" :open="providerOpen" :invalid="Boolean(pageErrors.provider)" :described-by="pageErrors.provider ? 'mf-provider-error' : undefined" @update:open="providerOpen = $event" @update:model-value="onPageProvider"` + `p.mf-error[role=alert]`（`pageErrors.provider`，`id="mf-provider-error"`）。
2. `div.mf-connection`：接口地址（`label.mf-label[for=mf-base-url]` + `EndpointInput page id="mf-base-url" v-model="draft.baseUrl" :endpoints="endpoints" :placeholder="'https://api.example.com/v1'" :invalid="Boolean(pageErrors.baseUrl)" :described-by="pageErrors.baseUrl ? 'mf-base-url-error' : undefined"`——**≥1 条就出箭头**，不再用 `> 1`；`@update:model-value="onPageBaseUrl"`、`@pick="pickEndpoint"`）+ `p.mf-error[role=alert]`（`pageErrors.baseUrl`，`id="mf-base-url-error"`）；接口协议（`label.mf-label[for=mf-protocol]` + `ProtocolPicker page id="mf-protocol" v-model="draft.apiPath" :verbatim="draft.verbatim" :allow-verbatim="isCustom" :stored-path="storedPath" :protocols="protocols" :disabled="protocolLocked" :invalid="Boolean(pageErrors.protocol)" :described-by="pageErrors.protocol ? 'mf-protocol-error' : undefined" @update:verbatim="draft.verbatim = $event"`）+ `p.mf-error[role=alert]`（`pageErrors.protocol`，`id="mf-protocol-error"`）。**每条 `p.mf-error` 都要带 `role="alert"`**（原型三条 `.field-error` 都带，`:259`、`:308`、`:334`；Step 4 与门禁按 `role=alert` 断言）。**`label[for]` 必须指向真正的控件**：`id` 由子组件的 `id?` prop 转发到 `input` / `select`，父组件直接传 `id` 只会落到根 `div`，标签就指空了（和上一轮的 `aria-invalid` 同一个坑）。
3. API Key：`div.mf-secret > input.mf-control.mf-mono[data-testid=models-api-key]`（**`v-model="draft.apiKey"`**，`:type="reveal ? 'text' : 'password'"`，`@input="onAPIKeyInput"`、`@blur="onAPIKeyBlur"`——`onAPIKeyInput` 只做防抖、不读事件值，值必须靠 `v-model` 写入）+ `button.mf-eye`（原型眼睛 SVG `M1.5 8s2.3-4 6.5-4 6.5 4 6.5 4-2.3 4-6.5 4S1.5 8 1.5 8Z` + `<circle cx="8" cy="8" r="2"/>`，`aria-pressed`、`aria-label` 用 `models.pageKeyShow` / `models.pageKeyHide`）；下面 `div.mf-test-row`（**`v-if="canTest"`**）：`button.mfp-btn.mfp-btn--secondary[data-testid=models-test]`（测试中显示 `.mf-spin` + 「正在测试」）+ `p.mf-test-result[data-testid=models-test-result][role=status]`。
4. 模型名称（`mf-field--model`）：`label.mf-label[for=mf-model-name]` + `ModelNameInput page id="mf-model-name" v-model="draft.model" :options="providerModels" :selectable="modelSelectable" :loading="providerModelsLoading" :placeholder="…" :invalid="Boolean(pageErrors.model)" :described-by="pageErrors.model ? 'mf-model-error' : undefined" @update:model-value="onPageModelName"` + `p.mf-error[role=alert]`（`pageErrors.model`，`id="mf-model-error"`）；placeholder＝`providerModels.length ? t('models.pageModelNameExample', { id: providerModels[0] }) : t('models.pageModelNamePlaceholder')`。
5. 数据服务商（`v-if="isCustom"`）：原生 `input.mf-control.mf-mono[data-testid=models-catalog-provider]`（`v-model="draft.catalogProvider"`）+ 两态提示都保留：`p.mf-note.mf-note--ok[data-testid=models-catalog-matched]`（`catalogMatched`）与 `p.mf-note[data-testid=models-catalog-missing]`（`catalogChecked` 且无匹配时 `models.catalogNoMatch`）。
6. `ModelCapsFields page`（`:subagent-allowed="draft.subagentAllowed"`、`@update:subagent-allowed="draft.subagentAllowed = $event"`、`@update:draft="setCaps"`、`@update:draft-efforts="draft.efforts = $event"`、`@update:default-effort="setDefaultEffort"`、`@update:params="draft.params = $event"`、`:params-error="pageErrors.params"`——其余 props 与 web 调用相同）。
7. 表单末尾一个视觉隐藏的 `<button type="submit" class="mf-submit-proxy" tabindex="-1" aria-hidden="true">`（`position: absolute; width: 1px; height: 1px; opacity: 0; pointer-events: none`）：页脚保存钮在表单外且是 `type="button"`，没有它文本框里回车不会隐式提交（原型是 `type="submit" form="model-form"`）。

页脚（`#footer`）：`isPage` 时两个 `button.mfp-btn`（`data-testid="models-cancel"` → `requestClose`；`data-testid="models-save"` → `save`，`:disabled="pageSaveDisabled"`，文案 `saving ? t('models.pageSaving') : t('common.save')`）；`v-else` 现有两个 web `Button` 原样。外壳 `@close` 改成 `requestClose`；外壳的 `:inert="isPage ? discardOpen : undefined"`（web 的 `ForebrainDrawer` 不接这个 prop）。

放弃更改对话框（`v-if="discardOpen"`，在 `</component>` 之后）：`div.mf-dialog-backdrop > div.mf-dialog[role=alertdialog][aria-modal=true]`：标题「放弃未保存的更改？」、正文「返回模型列表后，本次填写的内容不会保留。」、按钮「继续编辑」（关闭并把焦点还给触发处）/「放弃更改」（`emit('close')`）；打开时聚焦「继续编辑」，Esc 关闭，Tab 在两钮间循环；外壳 `:inert="discardOpen"`。**不复用 `ConfirmDialog`**（已评估：它走 `ForebrainModal` 的 web 版式，原型稿的 340px 对话框是 VS Code 设置页的样式）。

脚本新增（页面专用）：

```ts
const pageDirty = ref(false)
const pageErrors = reactive({ provider: '', model: '', baseUrl: '', protocol: '', params: '' })
const discardOpen = ref(false)
const protocolLocked = ref(false)

/** 后端会直接拒绝的那些（handleLLMModelTest + llmModelFromWrite + ProbeLLMModel），一处判定、两处使用。 */
function pageProblems(): { provider: boolean; model: boolean; baseUrl: '' | 'empty' | 'invalid'; protocol: boolean; params: boolean } {
  const base = draft.baseUrl.trim()
  return {
    provider: !draft.provider,
    model: !draft.model.trim(),
    baseUrl: !base ? 'empty' : isHTTPBaseURL(base) ? '' : 'invalid',
    protocol: isCustom.value && !draft.verbatim && !draft.apiPath.trim(),
    params: Boolean(draft.params.trim()) && !isJSONObject(draft.params),
  }
}
function pageHasProblem(p: ReturnType<typeof pageProblems>): boolean {
  return p.provider || p.model || p.baseUrl !== '' || p.protocol || p.params
}
/** 测试连接的前置条件 = 同一套 pageProblems（订阅行没有测试连接）。 */
const canTest = computed(() => !sourceRow.value && !pageHasProblem(pageProblems()))
/** 目录查询在飞（437 的必选档位）：此时保存钮禁用。空表单不在此列——原型稿的保存钮可点，点了出内联错误。 */
const catalogPending = computed(() => !sourceRow.value && Boolean(draft.provider) && Boolean(draft.model.trim()) && !catalogSettled.value)
const pageSaveDisabled = computed(() => saving.value || catalogPending.value)
```

- `isHTTPBaseURL`：镜像 `llmBaseURLLooksHTTP`（`new URL(v)` 成功、`protocol` 是 `http:`/`https:`、`host` 非空）。`isJSONObject`：`JSON.parse` 成功，且结果是非 null、非数组的对象**或 `null` 本身**（`ParseLLMRequestParamsJSON("null")` 返回 nil 无错，前端不能比后端更严）。
- `pageValidate()`（**`async`**）：把 `pageProblems()` 逐项写成 `pageErrors`（`provider` → `models.pageProviderRequired`；`model` → `models.pageModelRequired`；`baseUrl` `empty` → `models.pageBaseUrlRequired`、`invalid` → `models.pageBaseUrlInvalid`；`protocol` → `models.pageProtocolRequired`；`params` → `models.pageParamsInvalid`），**与 `canTest` 同一套判据**——不这样，自定义服务商不选协议或地址不是 http(s) 时点保存会吃后端 400 红条，正是 owner 抱怨的「点了就报错」同类。有错的控件通过第 1/2/4 条的 `:invalid` / `:described-by` 把 `aria-invalid="true"` 与 `aria-describedby` 写到**真正的控件**上（参数 textarea 在 `ModelCapsFields` 里按 `paramsError` 绑 `aria-invalid`），否则样式表的红框不生效；**写完 `pageErrors` 必须 `await nextTick()` 再查 `[aria-invalid=true]`**（同步查时 Vue 还没把 `:invalid` 渲染成属性，第一次点保存一定查不到——正是它要消灭的「死步骤」；`ModelFormDrawer.vue:422-429` 的 `refusalRef` watcher 是同一形状），然后聚焦并 `scrollIntoView({ block: 'nearest' })` 第一个 `[aria-invalid=true]`，返回 `!pageHasProblem(p)`。`save()` 里 `if (!(await pageValidate()) || catalogPending.value) return`。文案沿用原型稿（「请求参数不是有效的 JSON，请检查括号和引号。」），对「是 JSON 但不是对象」的输入也用它——读作「不是有效的请求参数 JSON」。协议与接口地址两条是实现才有的状态（原型稿的协议下拉永远有值、地址由服务商填好），原型同步时给「自定义服务」场景补上同样的未选/未填状态与这两句提示。
- `save()` 开头：`if (saving.value) return`；`isPage && !sourceRow` 时 `if (!(await pageValidate()) || catalogPending.value) return`；否则（web）`if (saveBlocked.value) return`（web 不变；订阅行页面只改能力，不做身份校验）。
- `requestClose()`：`isPage && pageDirty` → 打开对话框；否则 `emit('close')`。
- 脏标记：`onPageInput`/`onPageChange`（委托，只在 `isPage` 生效；目标在 `.mf-search` 内不算）置 `pageDirty = true`，并清掉对应字段的错误（地址输入清 `baseUrl`、模型名输入清 `model`、参数输入清 `params`、**协议 `select` 的 change 清 `protocol`**）；`onPageProvider`（清 `provider` 错误）、`onPageBaseUrl`、`onPageModelName`（清 `model` 错误）、`EndpointInput @pick` 四个事件里显式 `markDirty()`。打开/换行/换模式时（既有 watcher）重置 `pageDirty`、五个错误、`discardOpen`、`protocolLocked`。
- 协议锁定（原型裁决 8，只在页面分支生效）：`resetForProvider()` 末尾 `protocolLocked.value = first?.apiPath === '/v1/messages'`（该函数里的局部变量叫 `first`，`ModelFormDrawer.vue:692-702`；没有线路＝false），`pickEndpoint(endpoint)` 末尾 `protocolLocked.value = endpoint.apiPath === '/v1/messages'`；`onPageBaseUrl` 里 `protocolLocked.value = false`（手改地址解锁）。顺序依赖：`EndpointInput.pick()` 先 emit `update:modelValue` 再 emit `pick`（`EndpointInput.vue:110-114`），所以「解锁」先跑、`pickEndpoint` 的「锁上」后跑，点 Anthropic 线路后是锁住。编辑已有行打开时不锁。
- 测试结果文案：`ok` → `models.pageTestOk`；否则 `models.pageTestFailed` +（有原因时 `（${原因}）`）。
- 顶部 `import './modelFormPage.css'`。

### 5. locale（`frontend/src/locales/index.ts`，zh + en 各加一遍）

`models.pageProviderRequired` 请选择服务商。/ Choose a provider.；`models.pageModelRequired` 请填写模型名称。/ Enter the model name.；`models.pageBaseUrlRequired` 请填写接口地址。/ Enter the endpoint URL.；`models.pageBaseUrlInvalid` 接口地址必须是 http(s) 地址。/ The endpoint URL must be an http(s) URL.；`models.pageProtocolRequired` 请选择接口协议。/ Choose an API protocol.；`models.pageParamsInvalid` 请求参数不是有效的 JSON，请检查括号和引号。/ The request parameters are not valid JSON. Check the brackets and quotes.；`models.pageTestOk` 连接成功。/ Connection succeeded.；`models.pageTestFailed` 连接失败，请检查连接配置。/ Connection failed. Check the connection settings.；`models.pageTesting` 正在测试 / Testing…；`models.pageSaving` 保存中 / Saving…；`models.pageDefaultEffort` 默认思考强度 / Default thinking level；`models.pageProviderEmpty` 没有匹配的服务商，可选择「自定义」。/ No provider matches. Choose “Custom”.；`models.pageApiKeyPlaceholder` 输入服务商提供的密钥 / Enter the key the provider gave you；`models.pageModelNamePlaceholder` 例如 glm-5 / e.g. glm-5；`models.pageModelNameExample` 例如 {id} / e.g. {id}；`models.pageDiscardTitle` 放弃未保存的更改？/ Discard unsaved changes?；`models.pageDiscardMessage` 返回模型列表后，本次填写的内容不会保留。/ Going back to the model list drops what was typed here.；`models.pageKeepEditing` 继续编辑 / Keep editing；`models.pageDiscard` 放弃更改 / Discard changes；`models.pageKeyShow` 显示 API Key / Show API key；`models.pageKeyHide` 隐藏 API Key / Hide API key；`models.pageEndpointPick` 选择接口地址 / Choose an endpoint URL；`models.pageModelPick` 选择模型名称 / Choose a model name。**禁用 em dash**（antislop R-02）。与既有 `models.capsEffort` / `models.apiKeyPlaceholder` / `models.testFailed` / `models.providerEmpty` 并存是**有意为之**（web 抽屉文案冻结，页面要 1:1 原型稿）。

## Steps（每步做完跑该步的检查；任何一步的检查不过就停）

### Step 0 · 基线与漂移检查

```bash
git rev-parse --short HEAD                                   # 期望 087acdc5
git status --short -- frontend/src/components/models frontend/src/locales/index.ts \
  editors/vscode/webview/src plans/422-layout-gate.cjs plans/434-vscode-add-model-redesign-prototype.html   # 期望空
git diff -- assets/models.json pkg/config/provider_registry.go pkg/config/provider_registry_test.go \
  pkg/process/llm_models.go pkg/process/setup.go pkg/process/setup_test.go \
  pkg/tui/chat_session_test.go pkg/tui/setup.go pkg/tui/setup_test.go | shasum -a 1     # 记下这个值，Done criteria #2 用
grep -c "models-advanced-toggle" frontend/src/components/models/*.vue   # 期望 0（ModelFormPage.test.ts 里有 1 处负断言，属正常）
grep -n "const isPage\|const shell" frontend/src/components/models/ModelFormDrawer.vue
cd frontend && corepack pnpm vitest run src/components/models 2>&1 | tail -4      # 期望 8 files / 79 tests 全绿（ModelFormDrawer.test.ts 34 条）
cd ../editors/vscode/webview && npm run typecheck && npm run test 2>&1 | tail -4   # 期望 12 files / 143 tests 全绿
```

开始编辑前声明：`antislop active: during (global preference).`（`~/.config/antislop/settings.json` = `{"mode":"during"}`）。漂移（内容对不上，不是行号动）→ STOP。基线是全绿，所以此后任何一条红都是本轮引入的。

### Step 1 · 样式表与页壳

写 `modelFormPage.css`（含上面的覆写清单）；改 `ModelFormPage.vue`（40px 头、内联 SVG 图标、`inert` prop、删 scoped style）。检查：`cd frontend && corepack pnpm typecheck` exit 0；`git diff --stat` 只含这两个文件。

### Step 2 · 五个子组件的 `page` 分支

按「方案 3」逐个改。检查：`corepack pnpm typecheck` exit 0；`corepack pnpm vitest run src/components/models` 仍 79 全绿（web 分支零变化）。

### Step 3 · drawer 页面分支 + locale

按「方案 4」「方案 5」改 `ModelFormDrawer.vue` 与 `locales/index.ts`。检查：typecheck exit 0；`corepack pnpm vitest run src/components/models` 仍 79 全绿；`git diff -- frontend/src/components/models/ModelFormDrawer.vue | grep -n "^-" | grep -v "^---\|models-field\|mf-page\|advanced" ` 里没有删掉 web 分支的字段（`.models-field` / `.mf-page` 的旧规则删除是预期的）。

### Step 4 · 插件页测试（`editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`）

现有 7 条保留，但「摊平」那条里的 `models-advanced-toggle` 负断言换成「无 `高级配置` 字样 + 能力行是 `mf-field` 形态」（Done criteria #1 要求这个 testid 全仓 0 命中）。新增：

1. 空表单点保存：不出 `createLlmModel`，出现「请选择服务商。」「请填写模型名称。」「请填写接口地址。」三条 `role=alert`，且 `models-provider-trigger`、`models-model-name`、`models-base-url` 三个控件都带 `aria-invalid="true"`。
2. 参数填 `[1]`（合法 JSON、不是对象）再点保存：出现「请求参数不是有效的 JSON，请检查括号和引号。」，不出请求。
3. 协议锁定：providers 含一个首条线路 `apiPath: '/v1/messages'` 的服务商；选它后 `models-protocol-select` 的 `disabled` 为真、值为 `/v1/messages`；在 `models-base-url` 里输入后 `disabled` 变假；再从线路列表里点一条 Anthropic 线路后重新为真。
4. 测试连接按钮：空表单不存在；选服务商 + 填模型名后出现；模型名清空后消失；模型名为空时 `testLlmModel` 未被调用。
5. Key 输入链路：填 `models-api-key` 后（等 200ms 防抖）`listLlmProviderModels` 被调用一次，且参数带 `apiKey`；模型名候选箭头出现。
6. 测试连接文案：`testLlmModel` 答 `{ok:true}` → 「连接成功。」；答 `{ok:false,error:'the API key was refused'}` → 「连接失败，请检查连接配置。（the API key was refused）」。
7. 放弃更改：填了模型名后点返回 → 不 emit `close`，对话框出现；点「继续编辑」→ 对话框关闭、仍不 emit；再点返回 → 点「放弃更改」→ emit `close`。
8. 摊平与控件形态：「主代理可用它派子代理」「思考模式」「允许关闭思考」是 `input[type=checkbox]`；「默认思考强度」是 `select[data-field=defaultEffort]`，没有值为空的选项，父元素有 `.mf-select` 且含 `svg.mf-chevron`；「请求参数」是 `textarea`；「上下文窗口」「最大输出」是 `input[data-field=…]`；`models-catalog-missing` 在目录无匹配时出现。
9. 服务商 popover：点触发钮出现 `models-provider-search` 与 `[data-provider]` 列表（内置在前、「自定义」最后、无「内置服务商」分组标题文字）；输入过滤；点选项后 popover 关闭且 `draft.provider` 生效。
10. 接口地址箭头：服务商有 1 条线路时 `models-endpoint-toggle` 存在。
11. 自定义服务商不选协议点保存：出现「请选择接口协议。」，协议 `select` 带 `aria-invalid="true"`，不出 `createLlmModel`；选了协议后这句消失。
12. 自定义服务商地址为空点保存：出现「请填写接口地址。」；填 `ftp://x` 再点：出现「接口地址必须是 http(s) 地址。」；`models-base-url` 带 `aria-invalid="true"`。
13. 服务商搜索框里按 Enter：选中高亮项、popover 关闭、**不**触发 `createLlmModel`（`preventDefault` 生效）；搜索框里按 Tab：popover 关闭，且该 `keydown` 事件的 `defaultPrevented` 为 `false`（jsdom 断言不了焦点迁移，断言默认行为没被吃掉）。
14. 标签接线：`label[for="mf-base-url"]`、`label[for="mf-protocol"]`、`label[for="mf-model-name"]` 的 `htmlFor` 分别指向 `input[data-testid="models-base-url"]`、`select[data-testid="models-protocol-select"]`、`input[data-testid="models-model-name"]`（不是根 div）；这两个输入框**没有** `aria-label`（名字来自标签），两个箭头按钮的 `aria-label` 是「选择接口地址」「选择模型名称」；服务商触发钮的 `aria-labelledby` 是 `mf-provider-label mf-provider-trigger` 且这两个 id 都存在。

检查：`cd editors/vscode/webview && npm run typecheck && npm run test 2>&1 | tail -8` 全绿。

### Step 5 · 布局门禁（`plans/422-layout-gate.cjs`）

- `chromium.launch({ headless: !process.env.GATE_HEADED, channel: process.env.GATE_CHANNEL || undefined })`；**全部 `page.screenshot` 调用（现 8 处：`:286,371,433,455,518,558,563,586`）的路径**改成 `path.join(process.env.GATE_SHOT_DIR || __dirname, …)`；表单段重写时删掉 `422-shot-advanced-*` 那一张（折叠已不存在）。
- `noOverflow` 的滚动容器列表加 `.mfp-body`。
- fixtures：`PROVIDERS.providers` 加一个首条线路是 `/v1/messages` 的服务商（`minimax`）和一个有两条线路的服务商；`protocols` 改成网关真实顺序（`/chat/completions`、`/responses`、`/v1/messages`，`pkg/gateway/models_api.go:1118-1122`）；host 脚本 `answers(path)` 把三条具体路径放在通用 `/api/llm-models` **之前**（现在它们都落进列表分支，`:151`）：`/api/llm-models/provider-models` → `{ models: ['glm-5', 'glm-5.3'] }`、`/api/llm-models/test` → `{ ok: true }`、`/api/llm-models/catalog-caps` → `{ effortsKnown: true, efforts: ['low','medium','high'], contextWindow: 128000, maxOutput: 16384 }`。
- 表单段整体重写（删掉「高级配置」两条），按下面的顺序驱动并断言（每步 `waitForSelector` / `waitForFunction` 到位再量）：

  1. `models-add` 打开表单：页头高 40px；`.mf-page` 在 340/380/440 下 `paddingTop`/`paddingLeft` 都是 `14px`（计算值是 `14px 14px 20px`，别拿 `padding` 简写去比 `14px`）；标签 12px/600；控件高 30px、radius 2px、底色＝`input-background`；协议 `select` 的 `appearance` 为 `none` 且同包内有 `svg`；无 `models-test`；无 `models-advanced-toggle`；页脚两钮 `min-width: 62px`、保存底色＝`button-background`、取消透明底 + 1px `input-border`；三个 `label[for]` 的 `document.getElementById(for)` 是 `input` / `select` 本体（不是根 div）。
  2. 点保存：出现三条 `role=alert`（服务商、模型名称、接口地址）；被标 `aria-invalid` 的控件（服务商触发钮、模型名输入框、接口地址输入框）边框色＝`errorForeground`；仍在表单页。
  3. 选 `minimax`：协议 `select` `disabled` 且值为 `/v1/messages`；`models-endpoint-toggle` 存在；在 `models-base-url` 输入后协议恢复可用。
  4. 填 Key（等 `provider-models` 回答）→ `models-model-toggle` 出现；填模型名（等 `catalog-caps` 回答）→「默认思考强度」`select` 存在、3 个选项、无空值选项、`appearance: none` 且同包内有 `svg`；`models-test` 出现且其 `top` ≥ API Key 输入框的 `bottom`；保存钮可用；DOM 里同时存在四条能力行与参数 `textarea`（**判 DOM 存在且无 `hidden`，不判同屏可见**——340×900 视口放不下）；`.caps` 里第一个 `.mf-field`（「支持的输入」）的 `borderTopWidth` 是 `1px`（兄弟选择器按 DOM 树匹配，不会自动带上）。
  5. 改模型名（变脏）→ 点返回：出现 `role=alertdialog`；点「继续编辑」→ 消失；再点返回 → 点「放弃更改」→ 回到列表。
  6. 页签：发 `openSettings` 帧 → `settings-workbench` → `models-add` 打开表单 → `.mf-page` 的 `paddingTop`/`paddingLeft` 都是 `20px`、`width` 640px。
  7. 收尾：无横向溢出、无 `·`、无 page error、无资源 4xx。

检查（两遍都要过，且**每次运行都带 `GATE_NO_SHOTS=1` 或 `GATE_SHOT_DIR`**，否则截图会落进 `plans/` 变成未跟踪文件）：

```bash
cd editors/vscode/webview && npm run build
cd ../../.. && GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node plans/422-layout-gate.cjs | tail -3
GATE_CHANNEL=chrome GATE_HEADED=1 GATE_SHOT_DIR="$TMPDIR/438-shots" node plans/422-layout-gate.cjs | tail -3
```

第二遍是 owner 要求的「本机安装的 Chrome 真机」：headed、真实鼠标键盘事件。截图逐张看过再继续（表单页与原型稿并排比对）。

### Step 6 · 插件总门禁

```bash
./scripts/verify-vscode-ext.sh        # 期望末行 vscode ext verified
```

### Step 7 · 原型稿同步（`plans/434-vscode-add-model-redesign-prototype.html`）

**动手前先加载 `html-prototype` 与 `html` 两个 skill**（owner 常设：出/改 HTML 原型必须用 antislop + frontend-design + html-prototype + html）。改动：

1. 删 `#advanced-toggle` 按钮与 `#advanced-details` 包裹（能力字段直接成为 `form.form-content` 的子元素）；删 `.disclosure`、`.disclosure:hover`、`.disclosure .icon`、`.disclosure[aria-expanded="true"] .chevron` 四条 CSS；删 `state.advanced`、`toggleAdvanced()`、`resetForm` 里两行 advanced 复位、`validate()` 里的 `if (!state.advanced) toggleAdvanced()`、**`:901` 的 `$('advanced-toggle').addEventListener('click', toggleAdvanced)`**（悬空引用）；`:212` 的评审说明「先完成模型配置，再展开连接和高级设置。」改成不说高级设置的句子。
2. 「默认思考强度」：包进 `<div class="protocol-select">` + `<svg class="icon protocol-chevron">`；删 `<option value="">默认</option>`；选项按实现的 `effortOptions` 顺序（`EFFORT_LEVELS` 序：`none` 在**首位**，再 `minimal`/`low`/`medium`/`high`/`xhigh`/`max` 里该模型有的），文案用中文档位名（关闭思考 / 极低 / 低 / 中 / 高 / 最高 / 极致）；演示数据给每个服务商加 `efforts` 与 `reasoningOff`；无档位的服务商整行隐藏；勾选「支持的思考强度」后下拉出现；再加一个「查询中…」占位态（演示里用一个场景按钮切）。
3. 补 6 个字段，**位置按实现的顺序**：支持的输入 → 主代理可用它派子代理 → 思考模式 → 允许关闭思考 → 支持的思考强度（仅无档位来源时显示）→ 默认思考强度 → 上下文窗口 → 最大输出 → 请求参数；数据服务商（可选）放在模型名称之后、仅「自定义」。思考模式 / 允许关闭思考用 `.check-row` 原生 checkbox；上下文窗口 / 最大输出用 `.control` + 右侧「词元」+ 目录值 placeholder。
4. 测试连接：`.test-row` 在不满足条件时 `hidden`（服务商已选、模型名非空、接口地址是 http(s)、自定义已选协议、参数是 JSON 对象——与实现同一条规则）；失败文案改成「连接失败，请检查连接配置。（the API key was refused）」。
5. 删 `chooseProvider` 末尾的 `$('model-name').focus()`；模型名 placeholder 改成实现的规则（拉到列表后 `例如 <第一个 id>`，否则 `例如 glm-5`，不再用服务商静态 `models[0]`）；`validate()` 的参数判定改成「JSON 对象（或 `null`）」。
6. 「自定义服务」场景不再默认选中 OpenAI Chat Completions：协议下拉出现禁用的占位项「选择接口协议」，`validate()` 加协议与接口地址判定（未选协议 → 「请选择接口协议。」；地址为空 → 「请填写接口地址。」；不是 http(s) → 「接口地址必须是 http(s) 地址。」；都带 `aria-invalid`），与实现一致。
7. 重写 `.review-caption`：摊平、必选档位（无「默认」）、测试连接按钮的出现条件、补的字段、图标修复。

检查：

```bash
awk '/<script>/{f=1;next}/<\/script>/{f=0}f' plans/434-vscode-add-model-redesign-prototype.html | node --check   # 无输出
grep -c "—" plans/434-vscode-add-model-redesign-prototype.html        # 0
grep -c "advanced-toggle\|advanced-details\|state.advanced\|高级设置\|高级配置" plans/434-vscode-add-model-redesign-prototype.html   # 0
```

再用 Step 5 的截图法把原型稿（隐藏评审外框、380px、深色）与门禁的表单截图并排比对，逐字段核对。

### Step 8 · 装进本机 VS Code（真机）

主树里另一个 agent 的 WIP（`pkg/config/provider_registry.go` 改了 MiniMax 线路、`pkg/process/llm_models.go` 加了三种输入能力、`assets/models.json` 重生成）不能进到装机的二进制里，所以在干净 worktree 里构建。主树已检出 `dev`，所以要 `--detach`：

```bash
git worktree add --detach .worktrees/build-438 dev
git -C .worktrees/build-438 rev-parse --short HEAD            # 期望 087acdc5
# 把本计划改动的文件（in-scope 列表，含新建的 modelFormPage.css）拷进 worktree
cd .worktrees/build-438 && npm/scripts/build-platform-packages.sh    # 末尾必须打印 installed: forebrain.forebrain-vscode@<版本>
code --list-extensions --show-versions | grep -x "forebrain.forebrain-vscode@$(node -p "require('./editors/vscode/package.json').version")"
```

worktree 里 cgo 三方库（pdfium / libtokenizers）缺失时按项目记忆里的 `skills/fresh-worktree-cgo-libs/SKILL.md` 接线（它在记忆目录 `/Users/doudou/.forebrain/workspace/memories/projects/-Users-doudou-workspace-unionj-cloud-forebrain-harness/skills/fresh-worktree-cgo-libs/SKILL.md`，不在仓库里）。脚本自己会 `make ui`（含 `pnpm install`）与跑 `verify-vscode-ext.sh`。脚本以「装好刚构建的平台 VSIX」收尾（owner 常设规则），装不上就 exit 1——不要把「只构建了」当成功。装完提示 owner 重载窗口；**编辑器里的最终观感由 owner 看**（我无法在 VS Code 里点击），并说明这一点。

### Step 9 · 交付闸门与报告

跑 antislop Delivery Gate（四块逐条 PASS/FAIL，证据用 Step 5/6/7 的命令输出与截图），把 FAIL 修掉再交付。报告写：改了什么、验证证据、owner 需要做的（重载 VS Code 看插件页；原型稿与实现的一致性确认）、已知限制。

## 验证命令与预期（汇总）

| 命令 | 预期 |
|---|---|
| `cd frontend && corepack pnpm typecheck` | exit 0 |
| `cd frontend && corepack pnpm vitest run src/components/models` | 8 files / 79 tests 全绿 |
| `cd editors/vscode/webview && npm run typecheck && npm run test && npm run build` | 全绿、构建成功 |
| `GATE_CHANNEL=chrome GATE_NO_SHOTS=1 node plans/422-layout-gate.cjs` | 末行 `N checks passed`，无 AssertionError |
| `GATE_CHANNEL=chrome GATE_HEADED=1 GATE_SHOT_DIR=… node plans/422-layout-gate.cjs` | 同上（真机 Chrome） |
| `./scripts/verify-vscode-ext.sh` | `vscode ext verified` |
| `awk … | node --check`（原型稿脚本） | 无输出 |
| `code --list-extensions --show-versions \| grep forebrain.forebrain-vscode@<版本>` | 命中 |

## Done criteria（机器可判）

1. `grep -rn "models-advanced-toggle\|高级配置\|高级设置" frontend/src/components/models editors/vscode/webview/src plans/422-layout-gate.cjs plans/434-vscode-add-model-redesign-prototype.html` → 0 命中。
2. `git diff --name-only` + `git status --short` 的新增/修改文件 ⊆ in-scope 列表 ∪ 那 9 个外来 WIP 文件；那 9 个文件的 `git diff -- <9 文件> | shasum -a 1` 与 Step 0 记下的值相同。
3. `frontend/src/components/models/ModelFormDrawer.test.ts` 零改动（`git diff --stat -- <它>` 为空）且 `src/components/models` 79 tests 全绿。
4. 门禁两遍都 `N checks passed`；webview typecheck/test/build 绿；`verify-vscode-ext.sh` 绿。
5. 原型稿：无 `advanced-toggle`/`advanced-details`/`state.advanced`；「默认思考强度」在 `.protocol-select` 内且无「默认」选项；测试连接按钮在空场景 `hidden`；脚本 `node --check` 通过；无 em dash。
6. `code --list-extensions --show-versions` 列出刚构建的 `forebrain.forebrain-vscode@<版本>`。
7. antislop Delivery Gate 无 FAIL。

## STOP 条件

- Step 0 漂移：基线不是 `087acdc5`，或 in-scope 路径已有未提交改动且内容与上面摘录不一致。
- web 抽屉测试出现任何红（`page` 分支漏进 web）→ 停，先修隔离。
- 某个原型稿元素因复用子组件的 DOM 无法做到 1:1 → 停并报告（不要私自改原型稿的设计）。
- 外来 WIP 让 `verify-vscode-ext.sh`/构建失败 → 报告，不碰那 9 个文件。
- worktree 构建失败（环境原因）→ 报告；不要改回主树构建（那会把别人的 WIP 装进 owner 的编辑器）。
- 门禁在真机 Chrome 下出现与 headless 不同的渲染 → 停下，附截图问 owner。

## 维护说明

- 页面的全部观感只在 `frontend/src/components/models/modelFormPage.css` 一处；原型稿再改时先改这里。类名带 `mf-`/`mfp-` 前缀是因为 `settings.css` 与 web 全局样式里有同名通用类。
- `page` prop 只由 `ModelFormDrawer.vue` 的 `isPage` 分支传；web 抽屉不得传。
- `canTest` 与 `pageValidate` 镜像后端 `handleLLMModelTest` / `llmModelFromWrite` / `ProbeLLMModel` 的拒绝条件（同一套 `isJSONObject`）；后端规则变了要同步这里。
- `plans/422-layout-gate.cjs` 的表单段是这一页的回归网；页面再变时同步它（它已因 437 过期一次）。运行它必须带 `GATE_NO_SHOTS=1` 或 `GATE_SHOT_DIR`。
- owner 要求「实现后原型稿必须与最新实现一致」：以后改这一页，必须同时改 `plans/434-vscode-add-model-redesign-prototype.html`。
- `models.page*` 与既有 `models.capsEffort` / `models.apiKeyPlaceholder` / `models.testFailed` / `models.providerEmpty` 并存是有意的（web 文案冻结）；不要合并。
- 订阅行只读视图（`sourceRow`）仍是 web 样式，本期未动；owner 若要求一致，另立。
- 页面按原型稿用 textarea，没有 web 的「格式化」按钮与「已格式化 / JSON 格式有误」提示（`ModelCapsFields.vue:127-148`）——1:1 的直接后果，web 抽屉保留；owner 若要在插件页保留，另立。
- 已知限制：编辑器页签左侧 rail 的「模型管理」（`SettingsPages.vue:195-199` `openModels()`）直接 `closeForm()`，绕过放弃更改对话框——原型稿没有这条路径，本期不改；owner 若要一并拦，另立。

## Implementation Status

**Verdict**: APPROVE（评审者在 worktree 内独立复核，2026-12-05）

**Worktree / branch**: `.worktrees/exec-438-add-model-page`（分支 `exec-438-add-model-page`，基线 `087acdc5`）→ 已 ff 合并进 `dev`（`a558ae11`），worktree 与分支已删除；未 push

**Executor commits**

- `e555e970` feat(models): draw the plugin's add-model page 1:1 with the prototype
- `a9f5017e` docs(plans): sync the 434 prototype with the shipped add-model page
- `fe9ce1a6` fix(models): move the test connection under the model name（owner 追加裁决）
- `a558ae11` feat(models): draw the two token limits as the confirmed sliders（owner 追加裁决三–十，小样 `plans/438-slider-mockup.html`）

**评审者独立复核（在 worktree 里亲跑）**

| 判据 | 结果 |
|---|---|
| Done #1 `models-advanced-toggle` / `高级配置` / `高级设置` 零命中 | 0 命中 |
| Done #2 范围与外来 WIP | 12 个文件全部在 in-scope 列表内；worktree 干净；9 个外来 WIP 文件的 diff 哈希仍是 `da39a3ee…`（worktree 里为空 diff） |
| Done #3 web 抽屉测试 | `ModelFormDrawer.test.ts` 零改动；`src/components/models` 8 files / 79 tests 全绿；`pnpm typecheck` exit 0 |
| Done #4 门禁与插件门禁 | 布局门禁 headless 与真机 Chrome（headed）各 **198 checks passed**；webview typecheck exit 0、12 files / **163** tests 全绿、build 成功；`scripts/verify-vscode-ext.sh` → `vscode ext verified` |
| Done #5 原型稿 | 脚本 `node --check` 无输出；em dash 0；advanced 残留 0 |
| Done #6 装机 | `code --list-extensions` 列出 `forebrain.forebrain-vscode@0.2.2`（执行器另核了已装扩展的 bundle 里带滑块类名与档位表） |
| Done #7 antislop 闸门 | 执行器自报无 FAIL；评审者未逐条重跑 |
| 滑块专项 | `pageFollowCatalog` / `pageNotSet` / `pageOfficialValue` / `mf-unit` / `mf-num` 零命中；截图与 `plans/438-slider-mockup.html` 第一组逐项一致（16K/64K/128K 停 128K、4K/16K/33K/64K/128K 停 33K、细长滑块头、轨道与其它字段对齐、无单位/说明/勾选框）；门禁用真实鼠标按压断言跳到最近档位 |

**偏差（已记录，均在页面分支或计划自相矛盾处）**

- `.fhs button`（0-1-1）压过页面的 0-1-0 按钮规则：`.mfp-btn*` / `.mfp-iconbtn` 提到 0-2-0。
- Step 5 的「页签下 padding 20px」与 `padding: 18px 20px 24px` 矛盾：按 18px / 20px 断言。
- Step 4 / Step 5 的「无 `高级配置` 字样 / 无 `models-advanced-toggle`」与 Done #1 的零命中冲突：改为结构断言。
- 选服务商时清掉已不成立的地址 / 协议错误；接口地址右侧留白只在有箭头时保留。
- Step 8 在执行器自己的 worktree 里构建（等价于计划里的干净 worktree），未建 `.worktrees/build-438`。
- 测试连接按钮按 owner 裁决放在模型名称字段下方（不在 API Key 下方或旁边），仍默认隐藏、满足条件才出现。
- 上下文窗口 / 最大输出按裁决三–十做成滑块：档位＝[最低档, 固定档位里介于两者之间的, 上限]，最低档＝上限的 1/8（窗口）与 1/32（输出）向下取整，上限＝models.json 的 context（查不到按 1M）；官方值不在档位上时插一档；没有「不设置」档位。
- 最大输出停在自己的官方值那一档（33K），上下文窗口的官方值就是上限。
- 没有「不设置」档位的后果：无官方数据的行一旦拖动就总有覆盖值（拖回最高档＝写 1M）；有官方数据时拖回官方那一档等于目录值，`capsWrite` 不写。
- K/M 按十进制：262144 显示 262K、65536 显示 66K、131072 显示 131K（owner 已知悉，未要求改）。

**合并（owner 2026-12-05「合并回主树dev分支」）**

- `dev` ff 到 `a558ae11`（4 个提交，12 个文件 +3275/−280）；合并后在主树重跑：frontend typecheck exit 0 + 8 files / 79 tests、webview typecheck exit 0 + 12 files / 163 tests + build、布局门禁 headless 198 checks passed、原型稿三项检查、Done #1 零命中。主树那 9 个外来 WIP 文件与分支零交集，未被碰。
- worktree `.worktrees/exec-438-add-model-page` 与分支 `exec-438-add-model-page` 已删除；未 push。
- 本计划文件、`plans/README.md` 索引行与 `plans/438-slider-mockup.html` 随本次合并提交到 dev。

**待 owner**

- 编辑器里的最终观感：重载 VS Code 窗口后目视确认（已装的是 `a558ae11` 构建的插件）。
- K/M 是否改二进制口径（262144 → 256K、65536 → 64K、131072 → 128K）。
