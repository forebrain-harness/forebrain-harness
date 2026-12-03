# 437 · 添加模型表单摊平（删「高级配置」分组）+ 默认思考档位必选

**Status**: DONE
**Baseline**: `dev` `f731411a`（plan 434 已合并 + owner 2026-12-03 的 `submit`；相对 `ce2b25d7` 本计划触及的文件只有行号漂移——`pkg/tui/setup.go` `customThinkingLevels` 从 `:1168` 移到 `:1173`，内容一致；所有「行号为 dev」的引用以函数名定位为准）
**Priority**: P0 · **Effort**: M · **Risk**: LOW-MED（web 与 VS Code 模型管理共用 `ModelFormDrawer.vue`；TUI `/connect` 的「必选」已由 435 的页面语义覆盖）
**Depends on**: 436（复用其 `preselectedEffort`；本计划**不改函数体**。若并行执行，先合并 436 再 rebase 本计划）
**Phase of**: 435 → 436 → 437

## Why

owner 2026-12-03 原话：

> 「默认思考档位改成必选，添加模型时的所有配置项都摊平，不设分组，删掉"高级配置"」
> 「无档位时不显示该字段，不算必选」
> 「未配置默认就不传思考档位」（存量；新表单里该字段必选，所以新保存的行总有档位）

现状：`ModelFormDrawer.vue` 把能力/档位/窗口/参数收在 `ModelCapsFields.vue` 的「高级配置」折叠分组里（`advancedOpen`，默认收起）；「思考强度」下拉有「默认」项（`EMPTY_CHOICE` → `chat.effortDefault`），保存时 `''` 被省略（`capsWrite` `if (caps.defaultEffort) out.defaultEffort = …`）。VS Code 的 `ModelFormPage` 复用同一组件（`SettingsPages.vue:65` 异步 import），所以一处改动两面生效。

TUI 侧由 [435](435-tui-effort-labels-wire-values.md) 覆盖（`/connect` 档位页删空项后对有档位模型是必答页、无档位跳页、Esc = 回上一页）；web/VS Code 的其余选择器由 [436](436-web-effort-labels-wire-values.md) 覆盖（含 `preselectedEffort` 的实现与测试）。

## 范围内的契约

1. **摊平**：删掉「高级配置」分组头（`caps__head`：标题「高级配置」+「已改 N 项」+ 展开/收起按钮）与 `advancedOpen` 状态；`ModelCapsFields` 的所有行平铺显示，位置不变（紧跟「允许子代理使用」开关之后）。`models.advanced` / `models.advancedChanged` / `models.expand` / `models.collapse` 四个 locale 键删除（zh+en）。
2. **「思考强度」必选**（有档位的模型）：下拉删掉「默认」项；`effortOptions` 非空而 `draft.caps.defaultEffort` 为空或不在选项里 → 预选 `preselectedEffort(catalogCaps.defaultEffort, effortOptions)`（436 的实现，口径「离 `medium` 最近」），并**写入** `draft.caps.defaultEffort`。保存时 `caps.defaultEffort` 总是非空。
3. **无档位模型**：`effortOptions` 为空**且目录已回答**（`catalogSettled`）→ 「思考强度」整行隐藏（`v-if`），不算必选，`saveBlocked` 不看它；且若 `draft.caps.defaultEffort` 有值而 `effortOptions` 变空（目录晚到答案是「无档位」）→ **清空**该值（避免给无档位模型保存一个 `default_effort`）。**目录查询期间**（`effortsLoading` 为真）该行显示占位文案（`models.capsEffortLoading`，现有值 zh `'查询中…'` / en `'Looking up…'`，小字 muted），与禁用的保存按钮一起说明为什么不能保存（owner 2026-12-03：「保留『读取中』占位行」「含防抖：沿用 effortsLoading，只改措辞」）。**窗口事实**：基线 `loadCaps()` 在入口就置 `effortsLoading = true`（`ModelFormDrawer.vue:839`，条件是 provider 与 model 都已填），`finally` 清（`:885`）——所以占位覆盖「填完 provider+model → 400ms 防抖 → 请求回」整段；防抖内显示「查询中」是准确的（确实在查）。**不新增 ref**。**不用** `!catalogSettled` 做条件：它初始为 false、身份 watcher 只在 provider+model 都填后才触发，一个 untouched 的「添加模型」表单会永远显示「查询中」。未填完表单时不显示占位——`loadCaps` 入口把 `effortsLoading` 置 false；那段时间保存按钮由 `!draft.provider`/`!draft.model` 拦住。「支持的思考强度」勾选行（`v-if="!effortsKnown"`）保持现状（允许一个都不勾）。
4. **必选的强制点**：`saveBlocked` 增加**一条**——`!catalogSettled.value` → 阻止（目录答案未到前不能保存，否则会写入没有 `default_effort` 的新行）。`catalogSettled` 是**新** ref：`loadCaps()` 的成功路径、`catch` 路径、以及 8s 兜底三处置 true。**不能**用现有的 `catalogChecked`：它只在成功路径置 true，`catch`（目录查询失败是受支持路径——注释「without it the checkboxes are offered」）不置，会让保存永久禁用；axios `timeout: 600000`（`api.ts:2573`）又会让挂起的请求把保存灰 10 分钟。`catalogChecked` 保留给「目录无此模型」提示。「档位被清空 → 阻止」这条**不加**：删掉「默认」项后用户无法清空预选值，该状态不可达（owner：不为不可达状态写防御代码）。**不要**加 `required` 属性或红字提示。
5. **编辑存量行**（`CapDefaultEffort=''`）：抽屉打开 → 预选并写入 draft → 用户点保存才落库；不点保存不写。与 436 的子代理行为一致。
6. **TUI `/connect`**：不在本计划。435 已把档位页改为「有档位才进页」，且 `run()` 循环里 Esc = 回退一页，所以有档位模型的 `/connect` **必然**写入具体档位——owner「必选」在 TUI 就这样落地，与 web 一致。

## 现状摘录（基线 `ce2b25d7`，`git show dev:` 逐行核对；行号为 dev）

### `ModelFormDrawer.vue`

```ts
// :408
const advancedOpen = ref(false)
// :419-420
const effortsKnown = ref(false)
const effortsLoading = ref(false)
// :535
const catalogChecked = ref(false)
// :571-582
const effortOptions = computed<string[]>(() => {
    const named = effortsKnown.value || sourceEfforts.value.length ? [...sourceEfforts.value] : [...draft.efforts]
    const off = draft.caps.reasoningOff ?? catalogCaps.value.reasoningOff ?? named.includes('none')
    const levels = named.filter((level) => level !== 'none')
    if (off) levels.push('none')
    return (EFFORT_LEVELS as readonly string[]).filter((level) => levels.includes(level))
})
// :588-595 — 「不在选项里就清空」
watch(effortOptions, (levels) => {
    const stored = String(draft.caps.defaultEffort ?? '')
    if (stored && !levels.includes(stored)) setDefaultEffort('')
}, { immediate: true })
// :599-606
const saveBlocked = computed(() => {
    if (sourceRow.value) return false
    if (!draft.provider) return true
    if (isCustom.value && !draft.verbatim && !draft.apiPath) return true
    return !draft.model.trim()
})
// :550-562 capsWrite
if (caps.defaultEffort) out.defaultEffort = caps.defaultEffort
// :840-888 loadCaps: 400ms debounce → llmModelCatalogCaps → catalogCaps/effortsKnown/catalogChecked
```

模板 `:197-211`：`<ModelCapsFields v-model:open="advancedOpen" … :options="effortOptions" … :changed-count="changedCount" @update:default-effort="setDefaultEffort" />`；`:678/:795/:813` 三处 `advancedOpen.value = false`。

### `ModelCapsFields.vue`

```vue
<!-- 分组头 -->
<div class="caps__head">
  <b>{{ t('models.advanced') }}</b>
  <span class="caps__changed">{{ changedCount ? t('models.advancedChanged', { n: changedCount }) : '' }}</span>
  <Button … data-testid="models-advanced-toggle" @click="emit('update:open', !open)">{{ open ? t('models.collapse') : t('models.expand') }}</Button>
</div>
<div v-if="open" class="caps__rows">
  … 输入 / 推理开关 / 允许关闭 / 支持的思考强度(!effortsKnown) / 思考强度 / 上下文窗口 / 最大输出 …
</div>
<div class="caps__json">…请求参数…</div>
```
「思考强度」行：`<Select :model-value="toChoice(defaultEffort)" @update:model-value="(next) => emit('update:defaultEffort', fromChoice(next))">`、`<SelectValue :placeholder="effortsLoading ? t('models.capsEffortLoading') : ''" />`、`<SelectItem :value="EMPTY_CHOICE">{{ t('chat.effortDefault') }}</SelectItem>` + `v-for level in options`。props `open: boolean`、`changedCount: number`、`effortsLoading?: boolean`；emits `update:open`、`update:defaultEffort`。**注**：现状 placeholder 在 `SelectValue` 里，只在下拉打开时可见——不是行级占位；本计划把它改成行级占位（见契约 3）。

### VS Code webview 测试

`editors/vscode/webview/src/components/settings/ModelFormPage.test.ts:121-135` `keeps 高级配置 behind its disclosure…` 断言 `models-advanced-toggle` 的 `aria-expanded` 从 `false` 变 `true`。

### locale 键

zh `:2511-2514`、en `:5137-5140`（四个 advanced 键）；`models.capsEffortLoading` zh `查询中…` / en（`:2524`/`:5150`）；`models.capsEffort` zh `思考强度` / en `Thinking level`（`:2523`/`:5149`）**保留**。

### `ModelFormDrawer.test.ts` 现有「默认」用例（dev 行号）

`:376` `withdrawing 允许关闭思考 removes it and resets a stored 关闭思考`：目录 efforts `['none','low','high']`、`reasoningOff:true`、存量 `defaultEffort:'none'`；关掉后 `none` 被删 → 现状清空 `''`，改后预选 `high`（最近 medium：medium 不在 → 之后第一个 high）。`:443-467` `saving 默认 omits default_effort and still sends the whole caps block`。

## 改动文件（且仅这些）

- `frontend/src/components/models/ModelCapsFields.vue` — 删分组头、`open` prop/emit、`changedCount` prop、`.caps__head*` 样式；「思考强度」行三态（有档位→下拉 `v-if="options.length"`；目录查询期间含防抖→占位行 `v-else-if="effortsLoading"`；否则不渲染）；删 `EMPTY_CHOICE` 项与 `SelectValue` 的 placeholder；`toChoice/fromChoice` 改直绑；**保留** `effortsLoading` prop
- `frontend/src/components/models/ModelFormDrawer.vue` — 删 `advancedOpen` 及三处赋值、`:changed-count`/`v-model:open`；`effortOptions` watcher 改为预选/清空；新增 `catalogSettled` ref（三处置 true）；`saveBlocked` 加一条 `!catalogSettled.value`
- `frontend/src/locales/index.ts` — 删 `models.advanced` / `models.advancedChanged` / `models.expand` / `models.collapse`（zh+en）；`models.capsEffortLoading` 保留
- 测试：`frontend/src/components/models/ModelFormDrawer.test.ts`、`editors/vscode/webview/src/components/settings/ModelFormPage.test.ts`、`editors/vscode/webview/src/components/settings/ModelsSettingsPage.test.ts`（若有 advanced 引用）

**范围外**：`pkg/**`（435）；`EffortChip` / 子代理 / 审批卡 / `effortLabel.ts`（436——`preselectedEffort` 只复用）；`ModelFormDrawer.vue` 的字段顺序、`ModelNameInput`、`EndpointInput`（434 刚定）；TUI。

## 执行环境

```bash
git worktree add .worktrees/exec-437-model-form-flat -b exec-437-model-form-flat dev
cd .worktrees/exec-437-model-form-flat
```

若 436 已合并进 `dev`：直接从 `dev` 开。若 436 未合并：**从 436 的分支开**（`git worktree add … -b exec-437-model-form-flat exec-436-web-effort-wire`），否则 `preselectedEffort` 不存在。报告里写明基于哪个 SHA。

## 步骤

### Step 1 · 删「高级配置」分组

`ModelCapsFields.vue`：
- 删 `caps__head` 整块；`<div v-if="open" class="caps__rows">` → `<div class="caps__rows">`。
- props 删 `open: boolean`、`changedCount: number`；**保留** `effortsLoading?: boolean`（占位行要用）；emits 删 `'update:open'`。`changedCount` 的计算在父组件——grep `changedCount` 在 `ModelFormDrawer.vue`，删除该 computed（若它还服务别处则保留并在报告里说明）。
- 样式删 `.caps__head`、`.caps__changed`、`.caps__head :deep(.forebrain-btn)`。
- 组件头注释「The model form's advanced section (plan 266)」→ 「The model form's capability rows (plan 266; flattened, no group, owner 2026-12-03)」。
- `Button` import 若仅用于分组头则删。

`ModelFormDrawer.vue`：
- 删 `:408` `advancedOpen`、`:678/:795/:813` 三处赋值；模板 `:197-211` 删 `v-model:open="advancedOpen"`、`:changed-count="changedCount"`（`:efforts-loading` 保留）。

`locales/index.ts`：删四个键（zh `:2511-2514`；en `:5137-5140`）。`models.capsEffortLoading`（zh `:2524` / en `:5150`）**保留**。

**Check 1**：
```bash
cd frontend && corepack pnpm typecheck
grep -rn "advancedOpen\|models-advanced\|models.advanced\|changedCount\|caps__head" frontend/src editors/vscode/webview/src
```
预期：typecheck exit 0；grep 只剩 `ModelFormPage.test.ts:121-135`（Step 3 改）。`corepack pnpm vitest run src/components/models/ModelFormDrawer.test.ts` → 测试里的 `openAdvanced(wrapper)` helper（grep 该文件）删掉、改为直接断言；若有 `models-advanced-toggle` 引用的用例，改为直接断言「上下文窗口」可见（无需点击）。

### Step 2 · 「思考强度」必选 + 预选/清空

`ModelFormDrawer.vue` `:588-595` watcher 改为：

```ts
// The level is a required field (owner 2026-12-03): a stored level the row no
// longer offers, or none at all, opens on the one rule every surface shares —
// and that is what the form saves. A model whose source answers with no level
// shows no field and keeps no level (the stored one is dropped, so it is not
// saved for a model that cannot take it).
watch(effortOptions, (levels) => {
  const stored = String(draft.caps.defaultEffort ?? '')
  if (!levels.length) {
    if (stored) setDefaultEffort('')
    return
  }
  if (stored && levels.includes(stored)) return
  setDefaultEffort(preselectedEffort(catalogCaps.value.defaultEffort, levels))
}, { immediate: true })
```

`preselectedEffort` 从 `@/lib/effortLabel` import（436 提供；**不改其函数体**）。

`const catalogSettled = ref(false)`（放在 `catalogChecked` 旁）。`loadCaps()`：成功路径 `catalogChecked.value = true` 之后加 `catalogSettled.value = true`；`catch` 块加 `catalogSettled.value = true`；请求用 `Promise.race([forebrainApi.llmModelCatalogCaps(...), timeout(8000)])` 包一层，超时按 `catch` 处理（`catalogSettled=true`、`sourceEfforts=[]`、`effortsKnown=false`）。`saveBlocked`（`:599-606`）加：
```ts
    // The catalog's answer decides the level field (owner 2026-12-03: a new row
    // always saves one): nothing is saved before it settles — answered, failed
    // or timed out. A failure falls back to the boxes, which is a supported path.
    if (!catalogSettled.value) return true
```
`sourceRow.value`（订阅行）分支在最前，不受影响（订阅行只改 caps，档位由 Provision 写）。编辑态恢复时 `catalogChecked=true`（`:794`）处同置 `catalogSettled=true`。

`ModelCapsFields.vue` 「思考强度」行（三态）：
- `<div v-if="options.length" class="caps__row">`——下拉（永远有值）。
- `<div v-else-if="effortsLoading" class="caps__row"><div class="caps__label"><b>{{ t('models.capsEffort') }}</b></div><div class="caps__ctl"><span class="caps__hint">{{ t('models.capsEffortLoading') }}</span></div></div>`——占位行，用现有 `effortsLoading` prop（覆盖防抖 400ms + 请求在飞；owner：「含防抖，沿用 effortsLoading」）。组件注释写「shown from the moment the catalog lookup starts (provider and model both set, debounce included) until it settles」。
- 目录已回答且无档位 → 不渲染。
- 删 `<SelectItem :value="EMPTY_CHOICE">` 与 `<SelectValue :placeholder="…">`（下拉态永远有值）。
- `:model-value="toChoice(defaultEffort)"` → `:model-value="defaultEffort"`；`@update:model-value="(next) => emit('update:defaultEffort', fromChoice(next))"` → `(next) => emit('update:defaultEffort', String(next))`。`EMPTY_CHOICE`/`toChoice`/`fromChoice` import 若无其他引用则删。

**Check 2**：`corepack pnpm vitest run src/components/models/ModelFormDrawer.test.ts` → 预期红并逐一改：
- `:333` `offers 关闭思考 where the model has the switch on` → options `['none','low','medium']` 不变；若断言选项数含「默认」项 → 减一。
- `:376` `withdrawing 允许关闭思考 removes it and resets a stored 关闭思考` → 改名 `…swaps a stored 关闭思考 for the nearest-to-medium level`：关掉后 `defaultEffort === 'high'`（`['low','high']`，medium 不在 → 之后第一个）。
- `:396` `a protocol switch that makes the stored default illegal resets it` → 断言预选值。
- `:420` `saves 关闭思考 as default_effort none` 不变。
- `:443-467` `saving 默认 omits default_effort and still sends the whole caps block` → **改为** `saving with no stored level preselects the nearest-to-medium level and sends it`：新建、目录 efforts `['low','high']` → `caps.defaultEffort === 'high'`；再加一例 efforts `['none','low','medium']` → `'medium'`。
- `:469` `a row no source lists offers the levels it declares, trimmed` 不变。
- 新增 `hides the level field for a model with no levels`：目录答 `effortsKnown:true, efforts:[]` → `data-field="defaultEffort"` 不存在；若 draft 原有 `defaultEffort` → 被清空。
- 新增 `blocks saving until the catalog settles, and unblocks on a failed lookup`：填完 provider+model（`llmModelCatalogCaps` 用一个未决 Promise mock）→ `flushPromises()` 后即 `models-save` disabled **且「思考强度」行显示 `查询中…`**（不等 450ms——`effortsLoading` 在防抖前已置 true）；让 Promise reject → `flushPromises()` 后 `catalogSettled=true`、`models-save` 可用、`effortsKnown=false`（勾选框出现）、占位行消失。
- 新增 `shows no loading row before a lookup is pending`：刚打开、未填 provider/model → 「思考强度」行**不渲染**（不是占位、不是下拉），`models-save` 因 `!draft.provider` 禁用。
- **编辑态用例点保存前必须等目录回答落地**：`loadCaps` 是 400ms 防抖 + 请求，`:409` 用例已有 `:421` 的 450ms 等待；`:376`、`:433`、`:456` 等**没有**——改后 `save()` 会被 `catalogSettled=false` 直接返回、`update` 零调用。所有编辑态用例统一加 `await new Promise((r) => setTimeout(r, 450)); await flushPromises()`（照 `:421` 写法）。
全绿。

### Step 3 · VS Code webview 测试

`editors/vscode/webview/src/components/settings/ModelFormPage.test.ts:121-135` → 改名 `shows every capability row flat, no disclosure`：mount 后直接 `expect(wrapper.text()).toContain('上下文窗口')`、`expect(wrapper.find('[data-testid="models-advanced-toggle"]').exists()).toBe(false)`。`ModelsSettingsPage.test.ts` grep `advanced` 无则不动。

**Check 3**：
```bash
cd editors/vscode/webview && npx vue-tsc --noEmit && npx vitest run
```
预期：exit 0；全绿（先在 worktree 基线上跑一次记基线，相对基线无新增红）。

### Step 4 · 全量前端门禁

```bash
cd frontend && corepack pnpm typecheck && corepack pnpm test
```
预期：exit 0；全绿。

## 测试计划

- **新增**：`ModelFormDrawer.test.ts` 四例（preselect nearest-to-medium ×2、hide + clear for no levels、block until catalog settles + unblocks on failure、`withdrawing` 改名例）。
- **改**：Step 1-3 列出的全部；`openAdvanced` helper 删除。
- **回归**：frontend typecheck + vitest；webview typecheck + vitest。
- **失败路径**：`loadCaps()` 晚到（400ms 防抖 + 网络）→ `saveBlocked` 拦到 `catalogChecked` 为真；晚到答案为空列表 → 存量 `defaultEffort` 被清空、字段隐藏；`reasoningOff` 关掉导致 `none` 被删 → 预选最近 medium。

## Done 判据

1. `git diff --name-only <base>` 只含「改动文件」节列出的路径。
2. `grep -rn "advancedOpen\|models-advanced\|models.advanced\|changedCount\|caps__head" frontend/src/components/models editors/vscode/webview/src` → 0 命中；`grep -c capsEffortLoading frontend/src/components/models/ModelCapsFields.vue` ≥ 1（占位行在用）。
3. `grep -n "EMPTY_CHOICE" frontend/src/components/models/ModelCapsFields.vue` → 0 命中。
4. `grep -n "'models.advanced'\|'models.expand'\|'models.collapse'\|'models.advancedChanged'" frontend/src/locales/index.ts` → 0 命中；`'models.capsEffortLoading'` 仍在（zh+en 各 1）。
5. Step 4 全绿。
6. 真机：web → 设置 › 模型 › 添加模型：无「高级配置」折叠、所有行平铺；填服务商+Key 后等目录回答，「思考强度」已预选（有 medium 的模型显示 `medium`/`中`）；目录未答前「保存」禁用；刚打开的空表单不显示「思考强度」行；填完 provider+model 起（含 400ms 防抖）该行显示「查询中…」且「保存」禁用；无档位模型在目录回答后不显示该行；目录查询失败（断网模拟）后「保存」仍可用、勾选框出现、占位行消失；保存请求体 `caps.default_effort` 非空（DevTools Network 截图）。VS Code 侧同形（扩展设置页截图）。截图三张附报告。

## STOP 条件

- 基线 drift：`git show <base>:frontend/src/components/models/ModelCapsFields.vue | grep -c "caps__head"` ≠ 1，或 `preselectedEffort` 在基线分支的 `effortLabel.ts` 里不存在 → STOP（基线选错，按「执行环境」节基于 436 分支重开）。
- `changedCount` 还服务抽屉之外的「已改 N 项」提示（如表格行角标）→ 保留它，只删分组头；报告里说明。
- `ModelFormDrawer.vue` 的字段顺序因 434 的 `ModelNameInput`/`EndpointInput` 改动与摘录不符 → 以基线现状为准，只删分组、不重排字段；报告里列差异。
- `loadCaps()` 的身份 watcher（`:751-757`）对自定义行同样触发（`provider=customId` 非空），所以 `catalogSettled` 对所有新建行都会置 true；若执行时发现某条路径（如 `provider` 与 `model` 都未填就点保存）让 `loadCaps` 从未触发、`catalogSettled` 永远 false → 在 `saveBlocked` 的 `!draft.provider` / `!draft.model` 判断**之后**再加 `!catalogSettled.value`（那两条已先把空表单拦住），报告里说明。
- 任何需要改 `pkg/**` 或 TUI → STOP。

## 维护说明

- 摊平后 `ModelCapsFields.vue` 的名字（"Caps"）仍准确：它就是能力行；不再有「advanced」概念。组件头的 plan 266 引用保留。
- 「最近 medium」预选口径只在 `preselectedEffort`（436）一处；owner 若改为「第一档/最后一档」，改 436 的函数体 + 其九例测试 + 435 的 `PreselectedEffort` 同步。
- 存量 `CapDefaultEffort=''` 的模型行只在用户打开抽屉并保存时才写入；运行时不动（435 维护说明同条）。
- `catalogSettled` 与 `catalogChecked` 是两个事实：前者「目录回答过（成功/失败/超时）」门控保存，后者「目录认识这个模型」门控提示。目录查询期间（含 400ms 防抖）「思考强度」行显示 `models.capsEffortLoading`（`'查询中…'`/`'Looking up…'`）占位（owner 2026-12-03：「保留『读取中』占位行」「含防抖：沿用 effortsLoading」）；未填完表单时无占位、保存由空字段拦住。既有问题（不在本计划）：编辑态目录查询失败时 watcher 清掉存量默认档（`effortsKnown=false`、`sourceEfforts=[]` → 回落 `draft.efforts`）——dev `:588-595` 已如此。
- TUI `/connect` 档位页对有档位模型是必答页（435 契约 5）——与 web 表单一致，没有「TUI 可跳过」的例外。
- `plans/434-vscode-add-model-redesign-prototype.html` 原型仍画着「高级配置」分组；本计划不改原型（它是 434 的视觉契约，已执行完毕）。若 owner 要原型同步，另立。

## Implementation Status

**Verdict**: APPROVE（tech lead 在执行器 worktree 内独立重跑全部 Done 判据）
**Worktree**: `.worktrees/exec-437-model-form-flat`，分支 `exec-437-model-form-flat`（**基于 436 分支 `exec-436-web-effort-wire` @ `050a3035` 开**，非 dev）
**Executor**: alibaba/deepseek-v4.1-flash-1017
**Commits**: `5a3412b1` on `050a3035`（5 files）
**合并序提醒**: 437 在 436 之上，合并时 436 先（或 437 的分支已含 436，直接 ff 合 437 即同时带入 436）。

### 评审者亲跑（worktree 内）
- Done 1 scope：`git diff --name-only 050a3035..HEAD` = 5 个清单内文件。
- Done 2 grep：唯一命中是 `ModelFormPage.test.ts:132` 的负断言 `expect(…models-advanced-toggle…).exists()).toBe(false)`——**计划 Step 3 自己要求的**，判据 2 与 Step 3 互相矛盾，执行器申报后按 Step 3 执行，正确；`capsEffortLoading` 在 `ModelCapsFields.vue` 1 处（占位行在用）。
- Done 3：`EMPTY_CHOICE` 0。Done 4：四个 advanced 键 0；`capsEffortLoading` zh+en 各 1。
- `corepack pnpm typecheck` exit 0；`corepack pnpm test` → **204 files / 1735 tests 全绿**（436 基线 1732 + 3 新例）。
- webview `vue-tsc --noEmit` exit 0；`vitest run` → **12 / 143 全绿**（与基线一致）。
- `saveBlocked` 顺序核实：`sourceRow` → `!provider` → 自定义协议 → `!model` → `!catalogSettled`（空字段先拦）。
- Done 6 真机截图：执行器无浏览器会话，按计划跳过。

### 偏差（执行器申报，评审核定为对契约的更准确实现）
- **`catalogSettled` per-identity 重置 + `capsSeq` 守卫**（计划只写「三处置 true」）：不重置则改模型名后 400ms 防抖内点保存会写入**上一个模型**的预选档位（契约 3 明文要防的）；`finally` 仅在 `seq === capsSeq` 时 settle，同时防过期请求把新身份标为已 settle、以及「协议切换不 re-ask」路径让保存永久禁用（新增 custom-protocol 测试钉住）。**执行器对，计划原文有缺陷。**
- 计划的「编辑态恢复时 `catalogChecked=true` 处同置 `catalogSettled=true`」未加：同一 watcher 里 `void loadCaps()` 会同 tick 覆盖，是死赋值。
- 测试侧额外：6 个既有保存用例加 `settleCaps()` 等待；webview `saves through the one write…` 需 mock `llmModelCatalogCaps`（原未 mock、依赖活请求）。
- 两处注释同步（`ModelCapsFields` 头、drawer 头行「advanced section」措辞），无行为变化。
- 既有问题（计划已列为范围外）：编辑态目录查询**失败**时 watcher 清掉存量默认档。

### 未做
- 真机截图三张（Done 6）。

**Merged**: `dev` `5910c2ca`（owner 2026-12-03「合并回主树dev分支，再删除worktree和同名分支」；ff 合并，rebase 后提交 `5a3412b1`→`5910c2ca`）；worktree 与同名分支已删除。合并态验证见 README 索引条目。
