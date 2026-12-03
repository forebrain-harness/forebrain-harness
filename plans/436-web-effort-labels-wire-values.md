# 436 · Web / VS Code 思考强度档位：显示真实 wire 值、删掉「默认」项与「模型设置」标记、子代理必填

**Status**: DONE
**Baseline**: `dev` `f731411a`（plan 434 已合并 + owner 2026-12-03 提交的 hover-effort 飞出菜单，含 `ModelChip.vue` 飞出、`App.vue` 双参 `pickDraftModel`、`api.ts` `efforts?: string[] | null`）
**Priority**: P0 · **Effort**: L · **Risk**: MED（web 与 VS Code webview 共用 `frontend/src`；十余个组件 + 八个测试文件）
**Depends on**: 无（可与 435 并行；435 的 `TestEffortEnglishLabelMatchesTheWebEnTable` 在本计划 Step 1 落地后转绿；437 复用本计划的 `preselectedEffort`）
**Phase of**: 435 → 436 → 437

## Why

owner 2026-12-02/03 原话：

> 「tui端/vscode端/web端的英文的思考强度档位都显示真实发给llm的值，off必须统一改为none」
> 「tui端和vscode端和web端的英文的思考强度档位必须全小写，off改为none」
> （中文界面）「中文界面保留中文显示名」
> 「删掉 default/默认 这个档位选项」「会话内也删掉「默认」项」「子代理也删掉「跟随」项」
> 「子代理必填：预选并写入具体档位」
> 「选1，但是不要标 「模型设置」标签，对用户透明，用户不需要关心，默认选中默认值即可」
> 「把现有各端的 「模型设置」标签 都删掉，对用户透明，不需要向用户暴露细节」

web 与 VS Code 的 chat webview 共用 `frontend/src`（`editors/vscode/webview/tsconfig.json:6` 与 `vite.config.ts:34` 把 `@` 别名到 `frontend/src`），所以改 web 一处两端同时生效。现状：英文标签是显示名（`Off/xHigh/Minimal/Max`），多处「显示名 + 小字 wire 值」双写；会话 chip、模型菜单飞出、审批卡、模型表单、四个子代理选择器都有「默认 / 跟随」空值项；chip、审批卡、`UsableModelsCard` 用齿轮/标签标「模型行配置的默认档」。

TUI 侧由 [435](435-tui-effort-labels-wire-values.md) 承担；模型表单摊平由 [437](437-model-form-flat-required-effort.md) 承担。

**推翻的旧裁决**（只作背景）：2026-11-07「关闭思考 / 极低 / … / Off / Minimal / …」显示名表；2026-11-17/18/19 config 原型的「Follow the model default」「Off 行不带 wire id」。以更晚 owner 裁决为准。

## 范围内的契约

1. **英文标签 = wire 值全小写**：`none / minimal / low / medium / high / xhigh / max`。**中文界面保留**「关闭思考 / 极低 / 低 / 中 / 高 / 最高 / 极致」。实现：`locales/index.ts` en 块七个 `chat.effort*` 键改为 wire 值，zh 块不动；`effortLevelLabel(id)` 逻辑不变（仍走 i18n）。
2. **预选口径 = 离 `medium` 最近**（三端唯一口径；与 435 的 `turn.PreselectedEffort` 同规则）：模型行配置了默认档且在档位里 → 它；否则按 `EFFORT_LEVELS` 顺序取最近的：`medium` 本身 → `medium` 之后第一个存在的 → `medium` 之前最后一个存在的；`none` 只有在无其他档位时才作兜底；无档位 → `''`（字段隐藏）。实现一处：`preselectedEffort(defaultEffort, efforts)`，437 复用。
3. **删掉所有「默认 / 跟随」空值项**：
   - 会话级：`EffortChip.vue`、`usePendingActions.ts` `planEffortOptions`（审批卡第二屏）。
   - 子代理级（owner：「子代理也删掉跟随项」「子代理必填：预选并写入具体档位」）：`SubagentConfigDrawer.vue`、`GlobalSubagentsGroup.vue`、`GoalEvaluatorModelGroup.vue`、`PlanReviewerModelGroup.vue`。
   - 模型表单的默认档位下拉：由 437 改；本计划**不动** `ModelCapsFields.vue` 的 `EMPTY_CHOICE` 项，只改它的双写（Step 2）。
   - **模型菜单的 hover 飞出档位列表**（owner 2026-12-03 提交进 `f731411a`，不再是「他人未提交」）：`frontend/src/components/chat/ModelChip.vue` `effortPreviewOptions`（`:215-223`）含 `''` 首项——纳入范围，删掉它并把预览光标用 `preselectedEffort`。
   - **VS Code `App.vue` 的 `pickDraftModel` 显示行**（`f731411a:852-857`）：双参版 `draftModel` 现在可带 `effort`（飞出菜单选档位时传），网关对带 effort 的 PUT 直接钉该值；对**未带** effort 的 PUT 派生行配置档位（`pkg/gateway/api_extra.go:2130-2138`）。`:856` 的 `effort: effort ?? option.defaultEffort ?? ''` 是显示状态，chip 改用 `currentId` 后 `''` 与预选值渲染相同——**不改**（owner 2026-12-03 撤回「纳入」的前提仍成立：它不是空 pin 入口）。web `ChatView.vue:1992` 同款，不改。
4. **删掉「模型设置」标记**（owner：「把现有各端的「模型设置」标签都删掉」）：`EffortChip.vue` 的 `fromSetting` + `effort-setting-tag`、`usePendingActions.ts` 的 `fromSetting`、`PlanApprovalDock.vue` 的齿轮 `etag`、`UsableModelsCard.vue` 行默认档位的 `dtag`「默认」标签（同义：告诉用户这档是模型行配置的）、`GoalEvaluator/PlanReviewer` 的 `hintRowDefault`/`hintRowNone` 提示句（「模型页配置的默认强度：X」「该模型未配置默认强度」——同样是模型设置细节）。对应 locale 键删除（zh+en）：`chat.effortModelSetting`、`chat.usableModelsDefault`、`subagents.{goalEvaluator,planReviewer}.hintRowDefault`、`…hintRowNone`。
5. **删掉双写**：英文下「显示名 + 小字 wire 值」会变成「medium medium」。`ModelCapsFields.vue` 的 `caps__en`、`GoalEvaluator/PlanReviewer` 的 `effortText` 改为只显示 `effortLevelLabel(level)`；中文下也只显示中文名。`EffortChip.vue` / `PlanApprovalDock.vue` 已有的同名守卫随空值项一起删（不再有 `<code>` 列）。
6. **存量空 pin 的显示**（owner：「对用户透明，默认选中默认值即可」）：
   - 会话 `effort === ''`（存量）：chip 的当前值显示 `preselectedEffort(defaultEffort, efforts)` 的标签；选择器打开时该项 `aria-selected`。`chat.effortDefault` 键保留（`effortLevelLabel('')` 仍被 `SubagentRunPill` 等只读处用到），en 值 `'default'`。
   - 用户在列表里选任一档位 → 写入该档位（从「不传」变「显式传」，用户主动操作，可接受；与 TUI 435 的「按 Enter 即写」同口径）。
7. **子代理必填**：四个子代理选择器删掉空值项后，字段**预选并写入**具体档位：
   - 预选来源：`preselectedEffort(模型行.defaultEffort, 模型行.efforts)`。
   - 表单打开（新建/编辑）且模型已选 → 立即把预选值写入表单状态（不是只显示）；保存时总是带具体档位。
   - 模型无档位 → 字段隐藏（`v-if`），不算必填。
   - 模型切换 → 若当前档位不在新模型档位里 → 重新预选。**切到「跟随主代理」（模型为空）→ `reasoningEffort` 清空**（后端 `pkg/config/agents.go` `validateSubagentModel` 拒绝 `{model:'', effort:'high'}`，现状清空逻辑必须保留）。
   - 后端不校验非空，**不改后端**。
   - **可见后果**：存量 `reasoning_effort=''` 的子代理行打开表单即「脏」（预选写入了状态），用户点保存才落库；「放弃」恢复到 `''`。这是 owner「预选并写入」的直接结果，不加隐藏。
8. **运行时/存储不动**：不改 `pkg/*`；不迁移数据。

## 现状摘录（基线 `ce2b25d7`，`git show dev:` 逐行核对）

### 标签来源 `frontend/src/lib/effortLabel.ts`

```ts
const LEVEL_KEYS = { none: 'chat.effortNone', …, max: 'chat.effortMax' } as const
export function effortLevelLabel(id: string): string {
  if (id === '') return t('chat.effortDefault')
  const key = LEVEL_KEYS[id as keyof typeof LEVEL_KEYS]
  return key ? t(key) : id
}
export const EFFORT_LEVELS = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
export const EFFORT_CHOICES: string[] = EFFORT_LEVELS.filter((level) => level !== 'none')
```

`frontend/src/locales/index.ts`：zh `chat.effortModelSetting: '模型设置'`（`:2169`）、`chat.effortNone…Max` `:2170-2177`、`chat.effortDefault: '默认'`（`:2173`）、`chat.usableModelsDefault: '默认'`（`:1849`）；en `chat.effortModelSetting: 'Model setting'`（`:4802`）、`chat.effortNone…Max` `:4803-4810`、`chat.effortDefault: 'Default'`（`:4806`）、`chat.usableModelsDefault: 'default'`（`:4486`）。子代理提示：zh `subagents.goalEvaluator.hintRowDefault`（`:723`）/ `hintRowNone`（`:724`）/ `hintOverridden`（`:725`）、`planReviewer.*`（`:739-741`）；en `:3368-3370`、`:3384-3386`。

### 会话级空值项 + 齿轮

| 组件 | 位置（dev） | 现状 |
|---|---|---|
| `EffortChip.vue` | `optionsList`：`showDefault = props.effort === '' \|\| configured === ''`；`ids = showDefault ? ['', ...known, ...extra] : [...]`；`fromSetting: id !== '' && id === configured`；testid `effort-option-${option.id \|\| 'default'}`；`<code v-if="option.value" class="forebrain-chip-menu-val">`；`<em v-if="option.fromSetting" class="forebrain-chip-menu-tag">` | 空值首项 + 齿轮标签 |
| `usePendingActions.ts` | `planEffortOptions`：`ids = configured === '' ? ['', ...known, ...extra] : [...]`；`fromSetting: id !== '' && id === configured`。`pickedEffort` 三处置值：`:473`、`:483` 置 `''`（进入审批态）；`:504` `String(model.defaultEffort ?? '')`（**无「在列表里」判断**） | 空值首项 + fromSetting |
| `PlanApprovalDock.vue` | `:key="\`${action.id}-effort-${opt.id \|\| 'default'}\`"`；`<code v-if="opt.id && opt.label.toLowerCase() !== opt.id.toLowerCase()" class="ev">`；齿轮 `<span v-if="opt.fromSetting" class="etag" :title="t('chat.effortModelSetting')">` | 空值项 + 齿轮 |
| `UsableModelsCard.vue` | `:22-26` 行默认档位 chip：`:class="{ def: effort === row.defaultEffort }"` + `<span v-if="effort === row.defaultEffort" class="dtag">{{ t('chat.usableModelsDefault') }}</span>` | 「默认」标签 |

### 子代理空值项

| 组件 | 位置（dev） | 现状 |
|---|---|---|
| `SubagentConfigDrawer.vue` | `<SelectItem :value="EMPTY_CHOICE">{{ canPickEffort ? t('subagents.effortFollowModel') : t('subagents.followPrimary') }}</SelectItem>` + `v-for effortChoices`；`effortChoices` 读 `selectedModel.efforts`（原序）；`onModelChange` 切模型时 `if (form.reasoningEffort !== '' && !efforts.includes(...)) form.reasoningEffort = ''`；回填 `record.reasoningEffort`；`builtinBody()/customBody()` 写 `{model, reasoningEffort}` | 空值首项 |
| `GlobalSubagentsGroup.vue` | `<option value="">{{ t('subagents.shared.typeEffortFollow') }}</option>`；`effortsFor(entry)`；`onTypeModel` 切模型时清空；`onTypeEffort` 写值；`types` 经 `load()→apply()`（`seed` 在此算出）、`choices` 经 `ensureChoices()` | 空值首项 |
| `GoalEvaluatorModelGroup.vue` | `draftEffort`/`rowDefault`/`effectiveEffort = draftEffort \|\| rowDefault`；`effortText = \`${effortLevelLabel(level)} ${level}\``；`hint` 三分支（`effortNeedsModel` / `hintRowDefault`·`hintRowNone` / `hintOverridden`）；`effortOptions` 首项 `{ value: '', label: t('…effortFollowRow') }`，`:136` 无模型时只有 `followPrimary`，`:143-147` 过期当前值追加；`onEffortChange` `next === rowDefault ? '' : next`；`resetEffort` 写 `''`；`discard()` → `props.form.cancelGroup(group)` 把 draft 重置为 saved | 空值首项 + 双写 + 提示句 |
| `PlanReviewerModelGroup.vue` | 逐行镜像（+6 行） | 同上 |

`frontend/src/views/SubagentsView.vue:107-109`、`:376` 只显示（`v-if="row.reasoningEffort"` 否则「跟随主代理」）——**保留**（只读列表，存量空值仍显示「跟随主代理」）。`GlobalSubagentsGroup.vue:86-93` 表格列：空**模型**显示「跟随主代理」（`:88`），空 effort **什么都不显示**（`:92` `v-if`）——不动。

### 双写

`ModelCapsFields.vue` 两处 `{{ effortLevelLabel(level) }}<span class="caps__en">{{ level }}</span>`（「支持的思考强度」勾选行与「思考强度」下拉项）。`GoalEvaluator/PlanReviewer` `effortText`。

### 工作树注意

基线 `f731411a` 已包含 hover-effort 飞出（`ModelChip.vue` 飞出菜单、`App.vue` 双参 `pickDraftModel`、`ComposerBar.vue` 的 `hover-effort` prop、`api.ts` `efforts?: string[] | null`）。主树干净。**本计划改 `ModelChip.vue` 的 `effortPreviewOptions`**；不改 `App.vue`/`ComposerBar.vue`/`ChatView.vue`（理由见契约 3）。

## 改动文件（且仅这些）

- `frontend/src/locales/index.ts` — en 七键改 wire 值；删 `chat.effortModelSetting`、`chat.usableModelsDefault`、`subagents.{goalEvaluator,planReviewer}.hintRowDefault`、`…hintRowNone`（zh+en）
- `frontend/src/lib/effortLabel.ts` — 注释；新增 `preselectedEffort`
- `frontend/src/components/chat/EffortChip.vue`
- `frontend/src/composables/usePendingActions.ts` — `planEffortOptions`、`PlanEffortOption`、`pickedEffort` 三处置值
- `frontend/src/components/chat/PlanApprovalDock.vue`
- `frontend/src/components/chat/UsableModelsCard.vue` — 删 `dtag`
- `frontend/src/components/chat/ModelChip.vue` — 仅 `effortPreviewOptions`（删 `''` 项）与 `:95`/`:101` 的 `'default'` key/testid 分支
- `frontend/src/components/models/ModelCapsFields.vue` — 仅删 `caps__en` 双写
- `frontend/src/components/subagents/SubagentConfigDrawer.vue`
- `frontend/src/components/settings/GlobalSubagentsGroup.vue`
- `frontend/src/components/settings/GoalEvaluatorModelGroup.vue`
- `frontend/src/components/settings/PlanReviewerModelGroup.vue`
- 测试：`frontend/src/lib/effortLabel.test.ts`、`components/chat/ComposerBar.test.ts`（EffortChip）、`components/chat/PlanApprovalDock.test.ts`、`components/chat/SubagentRunPill.test.ts`、`components/chat/UsableModelsCard.test.ts`、`components/settings/__tests__/GoalEvaluatorModelSelect.spec.ts`、`components/settings/GoalEvaluatorModelGroup.test.ts`、`components/settings/PlanReviewerModelGroup.test.ts`、`components/subagents/SubagentConfigDrawer.test.ts`、`components/settings/GlobalSubagentsGroup.test.ts`、`components/chat/ModelChip.test.ts`（`:280-307` 飞出用例断言 `'model-effort-option-default'` 首位 → 改为无 default 项、预选 `aria-selected`）

**范围外**：`pkg/**`（435）；`ModelFormDrawer.vue`、`ModelCapsFields.vue` 的 `EMPTY_CHOICE` 项与摊平（437）；`ComposerBar.vue`、`editors/vscode/webview/src/App.vue`、`views/ChatView.vue:1992`（显示状态，不是 pin；见契约 3）；`editors/vscode/**` 其余（webview 通过 `@` 别名自动生效；`editors/vscode/src` 宿主扩展不涉及）；`views/SubagentsView.vue`（只读）。

## 执行环境

```bash
git worktree add .worktrees/exec-436-web-effort-wire -b exec-436-web-effort-wire dev
cd .worktrees/exec-436-web-effort-wire
```

## 步骤

### Step 1 · 标签表：en 改 wire 值，删「模型设置」键，加预选函数

`frontend/src/locales/index.ts` en 块：

```ts
  'chat.effortNone': 'none',
  'chat.effortMinimal': 'minimal',
  'chat.effortMax': 'max',
  'chat.effortDefault': 'default',
  'chat.effortLow': 'low',
  'chat.effortMedium': 'medium',
  'chat.effortHigh': 'high',
  'chat.effortXhigh': 'xhigh',
```

zh 块七键**不动**。删除（zh+en 两块，en 类型是 `Record<keyof typeof zh, string>`）：`chat.effortModelSetting`、`chat.usableModelsDefault`、`subagents.goalEvaluator.hintRowDefault`、`subagents.goalEvaluator.hintRowNone`、`subagents.goalEvaluator.hintOverridden`、`subagents.planReviewer.hintRowDefault`、`subagents.planReviewer.hintRowNone`、`subagents.planReviewer.hintOverridden`；新增 `subagents.{goalEvaluator,planReviewer}.hintScope`（zh+en）。

`effortLabel.ts`：头注释改为

```ts
/**
 * A reasoning effort's label: the English UI writes the wire id itself, lower-cased
 * (none / minimal / low / medium / high / xhigh / max — the value the request
 * carries, owner 2026-12-02); the Chinese UI keeps its own names; '' reads
 * 'default' and a level a source adds later is shown as it is named.
 * This is the one place the wording lives …（保留原列举）
 */
```

新增：

```ts
/**
 * The level a picker opens on when nothing pins one — the one rule for every
 * surface (owner 2026-12-03: 「默认选中默认值即可」): the level the model row
 * configures when the row offers it; else the level nearest `medium` in
 * EFFORT_LEVELS order (medium, then the next higher, then the nearest lower);
 * `none` only when it is the sole level; '' when the row has none, and a model
 * with no level shows no effort field at all. The terminal's
 * turn.PreselectedEffort is this rule in Go; the two tables of cases match.
 */
export function preselectedEffort(defaultEffort: string | undefined, efforts: readonly string[]): string {
  const configured = String(defaultEffort ?? '')
  if (configured && efforts.includes(configured)) return configured
  const order = EFFORT_LEVELS as readonly string[]
  const known = order.filter((level) => level !== 'none' && efforts.includes(level))
  if (!known.length) return efforts.includes('none') ? 'none' : (efforts[0] ?? '')
  const at = order.indexOf('medium')
  const higher = known.find((level) => order.indexOf(level) >= at)
  if (higher) return higher
  return [...known].reverse().find((level) => order.indexOf(level) < at) ?? known[0]
}
```

注释写明：「九 cases shared with the Go table in `turn.PreselectedEffort`; Go additionally folds case and takes an `off` flag.」`efforts[0] ?? ''` 兜底让「仅未知档位」的模型（`['ultra']`）与 Go 的 `ordered[0]` 一致。

`effortLabel.test.ts`：`:17-25` → `['none','minimal','low','medium','high','xhigh','max']`；`:29` → `'default'`；`:33-42` zh 不变；新增 `describe('preselectedEffort')` **九例**（与 435 Go 表的九个共享用例同输入输出）：`('high',[low,medium,high])→high`、`(undefined,[low,medium,high])→medium`、`(undefined,[low,high])→high`、`(undefined,[xhigh,max])→xhigh`、`(undefined,[minimal,low])→low`、`(undefined,[])→''`、`(undefined,['none'])→none`、`('none',[low])→low`、`(undefined,['none','low','high'])→high`（none 不抢位）。

**Check 1**：`cd frontend && corepack pnpm vitest run src/lib/effortLabel.test.ts` → 全过。`grep -rn "effortModelSetting\|usableModelsDefault\|hintRowDefault\|hintRowNone" frontend/src` → 只剩 Step 3-5 要改的引用（列出来）。

### Step 2 · 删双写 + 删 `UsableModelsCard` 的「默认」标签

- `ModelCapsFields.vue` 两处 `{{ effortLevelLabel(level) }}<span class="caps__en">{{ level }}</span>` → `{{ effortLevelLabel(level) }}`；删 `.caps__en` 样式块。
- `GoalEvaluatorModelGroup.vue` `effortText` 删除，三处 `label: effortText(level)` → `effortLevelLabel(level)`；`PlanReviewerModelGroup.vue` 同。
- `UsableModelsCard.vue:26`：删 `<span v-if="effort === row.defaultEffort" class="dtag">{{ t('chat.usableModelsDefault') }}</span>`；`:class="{ def: … }"` 的高亮**保留**（视觉强调不是文字标签，owner 删的是「标签」）；删 `.dtag` 样式。

**Check 2**：`corepack pnpm vitest run src/components/models src/components/settings/__tests__/GoalEvaluatorModelSelect.spec.ts src/components/chat/UsableModelsCard.test.ts` → 预期红：`GoalEvaluatorModelSelect.spec.ts`（`'低 low'` 等）、`UsableModelsCard.test.ts:47-48`（`'medium默认'`）。改：spec 的选项文案改为纯标签（`['低','中','高']`——此时「跟随模型设置」项还在，Step 5 删）；`UsableModelsCard.test.ts:47` → `['low','medium','high']`，`:48` 的 `.dtag` 断言删。绿后进下一步。

### Step 3 · `EffortChip.vue`：删空值项、删齿轮、存量空 pin 透明

`optionsList` 重写：

```ts
const optionsList = computed(() => {
  // The order a picker offers levels in is the project's own (EFFORT_LEVELS,
  // `none` first); a level a source adds later keeps the server's place after them.
  const known: string[] = EFFORT_LEVELS.filter((level) => props.efforts.includes(level))
  const extra = props.efforts.filter((level) => !(EFFORT_LEVELS as readonly string[]).includes(level))
  return [...known, ...extra].map((id) => ({ id, label: effortLevelLabel(id) }))
})

// The level the chip shows as current: the one the conversation pins, else —
// a conversation that pins nothing (a legacy empty pin) — the one rule every
// surface shares. The empty level is no longer a row and nothing marks which
// level the row configures (owner 2026-12-03).
const currentId = computed(() => props.effort || preselectedEffort(props.defaultEffort, optionsList.value.map((o) => o.id)))
const currentLabel = computed(() => (currentId.value ? effortLevelLabel(currentId.value) : ''))
```

模板：`:23` `option.id === effort` → `=== currentId`；`:25` `:aria-selected` 同；`:26` testid `effort-option-${option.id}`；`:29` `<Check v-if="option.id === currentId">`；删 `:31` `<code …option.value>` 与 `:32` `<em …fromSetting>`；`:14` `{{ currentLabel }}` 不变。`props` 注释重写。删 `.forebrain-chip-menu-val` / `.forebrain-chip-menu-tag` 样式（grep 无其他引用）。

`choose(next)`：**改为一律写**——`if (next === props.effort) return`（与 TUI 435 的「按 Enter 即写」同口径：点预选行 = 从 `''` 钉成该档位）。

**`ModelChip.vue`**（`:215-223`）：`effortPreviewOptions` 改为
```ts
const effortPreviewOptions = computed(() => {
  const option = effortPreview.value
  if (!option) return []
  const efforts = effortsOf(option)
  const known = EFFORT_LEVELS.filter((level) => efforts.includes(level))
  const extra = efforts.filter((level) => !(EFFORT_LEVELS as readonly string[]).includes(level))
  return [...known, ...extra]
})
```
`:95` `:key="effort"`、`:101` testid `model-effort-option-${effort}`（删 `|| 'default'`）。预览光标 `previewEffort`（`:205-209`）：`isCurrent(option) ? props.selection?.effort ?? '' : option.defaultEffort ?? ''` → 两者都过 `preselectedEffort`：`isCurrent(option) ? (props.selection?.effort || preselectedEffort(option.defaultEffort, effortsOf(option))) : preselectedEffort(option.defaultEffort, effortsOf(option))`。`choose(effortPreview, '')`（`:341-347`）的空值路径随 `''` 项消失不可达，删。

**Check 3**：`corepack pnpm vitest run src/components/chat/ComposerBar.test.ts src/components/chat/ModelChip.test.ts` → 预期红并逐一改：`ModelChip.test.ts:280-307`（`:293-299` 含 `'model-effort-option-default'` 首位 → 删该断言、首位改为 `'model-effort-option-low'` 或预选档；`:300` `aria-selected` 落在预选档）。其余 ComposerBar 用例：
- `:111-115` `offers the model's levels when the model is configured with one`：ids 不变；`:116-118` 断言 `effort-setting-tag` 长度 1 → 删。
- `:128-132` `offers 「默认」 when the model configures no level` → 改名 `shows the nearest-to-medium level as current when nothing configures one`：ids `['effort-option-low','effort-option-high']`、`aria-selected` 在 `high`、chip 文案 `高`。
- `:140-143` `keeps showing a stored empty level as 「默认」` → 改名 `shows the row's default for a stored empty level, unmarked`：`defaultEffort='high'`、effort `''` → chip 文案 `高`、无 `effort-setting-tag`。
- `:150-155` `leads with 关闭思考` 不变。
- 新增 `never lists a default row`：`effort=''`、`defaultEffort=''`、efforts `['low']` → 列表只有 `effort-option-low`。
- 新增 `picking the preselected level pins it`：`effort=''`、efforts `['low','high']` → 点 `high` → emit `('select','high')`。
全绿。

### Step 4 · 审批卡：删空值项、删齿轮、初始档位用预选

`usePendingActions.ts`：
- `planEffortOptions`：删 `''` 与 `fromSetting`；`PlanEffortOption` 删 `fromSetting`。头注释改为「…The empty level is no longer a row and nothing marks the row's own default (owner 2026-12-03).」
- `pickedEffort` **只改 `:504`**：`String(model.defaultEffort ?? '')` → `preselectedEffort(model.defaultEffort, model.efforts ?? [])`。`:473`/`:483` 是 `clearPickedEffort`/`backToModels`（同时 `pickedModel = null`），是「回模型列表」的清空，**不动**。

`PlanApprovalDock.vue`：`:key` → `` `${action.id}-effort-${opt.id}` ``；`:91` `opt.id === pickedEffort` 不变；删 `<code …ev>`；删齿轮 `etag` 整段；`Settings` import 若无其他引用则删；`.ev`/`.etag` 样式删。

**Check 4**：`corepack pnpm vitest run src/components/chat/PlanApprovalDock.test.ts` → 预期红并逐一改：`:387` `['关闭思考','低','中','高']` 不变（无「默认」首项时 fixture 若 `defaultEffort=''` 则列表不变）；`:390` `.ev` ids 断言删；`:394-420` 齿轮用例 → 改为「opens on the nearest-to-medium level and shows no setting mark」；`:424-441` `offers 默认 for a row with no configured effort` → 改名 `opens on the nearest-to-medium level when none is configured`：`['低','高']`、`高` 为 `is-on`；`:675` en `['Low','High']` → `['low','high']`；`:676` `'Model setting'` 断言删。全绿。

### Step 5 · 子代理四个选择器：删空值项、必填预选

**`SubagentConfigDrawer.vue`**：
- 删 `<SelectItem :value="EMPTY_CHOICE">…`。
- **模型映射补 `defaultEffort`**（dev `:588-597` 的 `modelChoices` 映射不含它，而 `SessionModelOption` 类型有 `defaultEffort?: string`——`api.ts:1872`；不补则 `preselectedEffort(model.defaultEffort, …)` 永远拿到 `undefined`，typecheck 不报）：映射加 `defaultEffort: choice.defaultEffort,`。
- `onModelChange`（切模型清空）**保留并前移**：
  ```ts
  function onModelChange(choice: unknown): void {
    form.model = fromChoice(choice)
    const model = modelChoices.value.find((option) => rowValue(option) === form.model) ?? null
    const efforts = model?.efforts ?? []
    // 「跟随主代理」 clears the level with it (the store refuses a level
    // without a model); a model with levels preselects the one rule every
    // surface shares, and that is what the form saves (owner 2026-12-03).
    if (!model) { form.reasoningEffort = ''; return }
    if (!efforts.includes(form.reasoningEffort)) form.reasoningEffort = preselectedEffort(model.defaultEffort, efforts)
  }
  ```
- **预选只有一个真实站点**：`load()` 里 `applyDetail` 回填之后（dev `:598-601`，`if (loadedRecord) {…}` 之后）加 `preselectEffort()`；`:572` 的新建重置处**不加**（此时 `form.model===''`、`modelChoices` 未到，预选是无操作）。`readonly.value` 为真时跳过。抽屉没有第三条回填路径（`watch(props.open)→load()` 是唯一入口；`modelChoices` 的合成行 `efforts:[]` → 预选 `''` 无副作用）。`preselectEffort` 定义为：
  ```ts
  function preselectEffort(): void {
    if (readonly.value) return
    const model = selectedModel.value
    const efforts = model?.efforts ?? []
    if (!model || !efforts.length) return
    if (!efforts.includes(form.reasoningEffort)) form.reasoningEffort = preselectedEffort(model.defaultEffort, efforts)
  }
  ```
- 模板：effort 字段外层 `v-if="canPickEffort && effortChoices.length"`（grep 该字段容器 div）；无档位隐藏。`effortTip`（未选模型时提示）不变。
- `effortChoices` 保持（当前值不在列表则前插——预选后不会发生，逻辑无害保留）。

**`GlobalSubagentsGroup.vue`**：
- 删 `<option value="">…`。
- `onTypeModel`：`typeSaved.value[type] = false`（dev `:249`）保留在早返回**之前**；然后 `if (!next) { entry.reasoningEffort = ''; return }` + `entry.reasoningEffort = preselectedEffort(selected?.defaultEffort, efforts)`。
- 预选时序：`types` 经 `load()→apply()`（`seed` 在此算出，`:208-214`）、`choices` 经 `ensureChoices()`——两者都是 `ref`，`apply()` 重赋值触发 watch；就地写 `entry.reasoningEffort` 不重触发（无 `deep`）。实现：
  ```ts
  watch([choices, types], () => {
    for (const entry of types.value) {
      if (!entry.model || entry.reasoningEffort) continue
      const efforts = effortsFor(entry)
      if (efforts.length) entry.reasoningEffort = preselectedEffort(choices.value.find((c) => c.id === entry.model)?.defaultEffort, efforts)
    }
  }, { immediate: true })
  ```
  `watch` 加入 `vue` import（dev `:148`）。`seed` 不动 → 该行变脏 → 「保存」可点（契约 7 的可见后果）。
- 字段 `v-if="effortsFor(entry).length"`；`:disabled="!entry.model"` 保留。

**`GoalEvaluatorModelGroup.vue`** / **`PlanReviewerModelGroup.vue`**（镜像，+6）：
- `effortOptions` 首项 `{ value: '', …effortFollowRow }` 删；`:136` 无模型分支改为整块 `v-if="selected"`（模板），不再有禁用下拉；`:143-147` 过期当前值追加保留（`current = draftEffort`）。
- **不用 watcher 监听 `draftEffort`**（`discard()` → `cancelGroup` 把 draft 重置为 `''` → watcher 再预选 → 永远脏 → 托盘永不收起）。改为 `watch(() => selected.value?.id, …, { immediate: true })`——**盯 id 不盯对象身份**（`choices.value` 被 `useModelChoices` 重赋值时同一模型行会换对象，盯身份会在「放弃」后重新预选、托盘重开）：
  ```ts
  watch(() => selected.value?.id, () => preselectEffort(), { immediate: true })
  function preselectEffort(): void {
    const row = selected.value
    const efforts = row?.efforts ?? []
    const current = String(props.form.draft.value[EFFORT_PATH] ?? '')
    if (efforts.length && !efforts.includes(current)) props.form.setValue(EFFORT_PATH, preselectedEffort(row?.defaultEffort, efforts))
  }
  ```
  **`immediate: true` 已覆盖表单打开时**（存量 `''` 行打开即脏，契约 7）；**不加** `onMounted`（重复）。用户「放弃」后 `cancelGroup` 恢复 `''` 且 `selected` 的 id 没变 → 不再预选。
- `onEffortChange`：`next === rowDefault.value ? '' : next` → `props.form.setValue(EFFORT_PATH, next)`。
- `resetEffort`：`setValue(EFFORT_PATH, '')` → `setValue(EFFORT_PATH, preselectedEffort(selected.value?.defaultEffort, selected.value?.efforts ?? []))`；按钮文案 `…effortReset`「恢复为模型默认」语义仍对。
- `hint` 三分支改为两分支：`!row → effortNeedsModel`；`else → hintScope`（新键，zh「仅影响目标评估子代理」/ en「Affects only the goal evaluator subagent」；planReviewer 同款，不带 effort 对比）。删除 `hintOverridden`（换 `hintScope` 后无引用）、`hintRowDefault`、`hintRowNone` 三键。`selected && !efforts.length` 时字段隐藏，hint 仍显示 `hintScope`（无害）。
- `effortText` 已在 Step 2 删。

**Check 5**：
```bash
cd frontend && corepack pnpm vitest run src/components/subagents src/components/settings
```
预期红并逐一改：
- `GoalEvaluatorModelSelect.spec.ts:195-201` → `['低','中','高']`，默认选中 `中`（最近 medium）或行默认；`:205-218` 同；`:221-227` 「stores "" for the row's own default」→ 「stores the row's default」；`:379-384` `['跟随模型设置']` → 该用例改为「a model with no levels hides the field」。
- `GoalEvaluatorModelGroup.test.ts:89-103` `['','low','high']` → `['low','high']`、`['none','high']`；`:96` 「mount 后托盘收起」→ 存量 `''` 行打开即脏 → `toContain('gc__tray--open')`；`:140` 「saves the row default as an empty level」→ 「saves the row default as its own level」。
- `PlanReviewerModelGroup.test.ts:158`、`:177-186` 同上。
- `SubagentConfigDrawer.test.ts:127-142` `['高','跟随主代理（…）','跟随主代理']` → effort 下拉在无模型时**不渲染**，改为断言 `data-testid="subagent-effort"` 不存在 + 模型下拉仍在；`:309-327` 「writes an empty effort tier」→ 改为「writes the preselected level for a model with no stored one」；**新增** `clears the level when the model is cleared`：切到跟随主代理 → `reasoningEffort: ''`（B2 回归）。
- `GlobalSubagentsGroup.test.ts`：**新增** `preselects the nearest-to-medium level for an entry with no level and saves it`、`clears the level when the type follows the primary agent`。
全绿。

### Step 6 · 全量前端门禁

```bash
cd frontend && corepack pnpm typecheck && corepack pnpm test
cd editors/vscode/webview && npx vue-tsc --noEmit && npx vitest run
```
预期：typecheck exit 0；frontend vitest 全绿；webview 侧 dev 上唯一涉及 effort 的用例是 `editors/vscode/webview/src/components/ComposerBar.test.ts:100` `shows the model chip once the session data lands`（只断 `ModelChip`/`EffortChip` 的存在与 `disabled`，不断文案），不受影响（dev 上 `App.test.ts` 不含 `effort` 字样）；相对 `dev` 基线无新增红（先在 worktree 的 `dev` 上跑一次 webview vitest 记基线）。

## 测试计划

- **新增**：`effortLabel.test.ts` `preselectedEffort` 九例（与 435 Go 表共享）；`ComposerBar.test.ts` 两例（`never lists a default row`、`picking the preselected level pins it`）；`SubagentConfigDrawer.test.ts` `clears the level when the model is cleared`；`GlobalSubagentsGroup.test.ts` 两例。
- **改**：Step 1-5 列出的全部。
- **回归**：`pnpm typecheck` + `pnpm test`（frontend）+ webview typecheck/test。
- **失败路径**：`defaultEffort` 指向不在 `efforts` 里的档位 → 预选落到最近 medium；`efforts` 为空 → 字段隐藏；存量 `reasoningEffort=''` 的子代理行打开表单 → 预选写入表单状态，保存才落库，「放弃」恢复 `''`；切模型到「跟随主代理」→ effort 清空。

## Done 判据

1. `git diff --name-only dev` 只含「改动文件」节列出的路径。
2. `grep -rn "effortModelSetting\|usableModelsDefault\|effort-setting-tag\|fromSetting\|hintRowDefault\|hintRowNone\|hintOverridden\|effortFollowModel\|effortFollowRow\|typeEffortFollow\|caps__en\|effortText\b\|class=\"dtag\"" frontend/src --include=*.vue --include=*.ts` → 0 命中（含 locales）。
3. `grep -n "'Off'\|'xHigh'\|'Minimal'\|'Low'\|'Medium'\|'High'\|'Max'" frontend/src/locales/index.ts` → 0 命中。
4. Step 6 全部命令结果如预期。
5. 435 的 `TestEffortEnglishLabelMatchesTheWebEnTable` 在本计划 Step 1 落地后转绿——验证方式：在本计划的 worktree 里 `git checkout exec-435-tui-effort-wire -- pkg/turn/models.go pkg/turn/model_test.go` 后跑 `CGO_ENABLED=1 go test -tags fts5 -count=1 ./pkg/turn -run '^TestEffortEnglishLabelMatchesTheWebEnTable$'`（435 分支不存在则记「待归并后集成验证」，不要伪造结果）。
6. 真机：`make build`（已含 `make ui`）后浏览器开 web → 聊天框 chip 列表无「默认」、无「模型设置」标签、en 下档位全小写、zh 下中文名；子代理抽屉思考强度无「跟随」项且新建即预选；VS Code 扩展侧 chip 同 web。截图三张（en chip 列表、zh chip 列表、子代理抽屉）附报告。

## STOP 条件

- 基线 drift：`git show f731411a:frontend/src/lib/effortLabel.ts | grep -c "chat.effortNone"` ≠ 1，或 `git show f731411a:frontend/src/components/chat/ModelChip.vue | grep -c "\['', ...levels\]"` ≠ 1（飞出菜单的 `''` 项形态变了）→ STOP。
- 子代理「必填」需要后端校验（例如存量行保存时后端拒绝）→ STOP（越界到 Go）。
- `locales/index.ts` 删键导致 `editors/vscode/src`（宿主扩展）或 `frontend/e2e/**` 引用红 → 列出引用点；若在 `editors/vscode/src` → STOP。
- Step 5 四个子代理组件之外的「跟随」文案被测试钉住且语义不同（如 `followLabel` 是模型下拉的）→ 不要改它，报告里说明。
- `usePendingActions.ts:504` 所在函数拿不到 `model.efforts`（只有 `defaultEffort`）→ 看 `PlanReviewModelOption` 类型（含 `efforts`），若该处确实只有 `defaultEffort` 则传 `preselectedEffort(model.defaultEffort, model.efforts ?? [])` 会退化为行默认或 `''`；此时改为把 `planEffortOptions(model)` 的 id 列表传进去，仍不新增字段 → 若两者都不可行 STOP 报告。

## 维护说明

- `App.vue:856` / `ChatView.vue:1992` 的 `effort: effort ?? option.defaultEffort ?? ''` 是显示状态，chip 改用 `currentId` 后无需改；若要顺手归一，口径是 `effort ?? preselectedEffort(option.defaultEffort, option.efforts ?? [])`，但不是本计划的要求。
- `ComposerBar.vue:102-104` 的 `hover-effort` + `@pick="(option, effort?) => emit('pick-model', option, effort)"` 不动：飞出菜单删 `''` 项后，`effort` 参数永远是具体档位或 `undefined`（点模型行本身）。
- `preselectedEffort` 是三端唯一预选口径的 TS 实现；437 的模型表单直接复用，**不改函数体**。
- `chat.effortDefault` 键保留（`effortLevelLabel('')` 仍被 `SubagentRunPill` 等只读处用到），en 值 `'default'`。
- `views/SubagentsView.vue` 的只读列表对存量空值仍显示「跟随主代理」——owner 裁决只针对选择器；若 owner 要求列表也透明化，另立计划。
- 子代理存量行（`reasoning_effort=''`）在运行时继续继承模型行默认（`pkg/run/subagent.go` 不动）；「必填」只对之后保存的行生效。
- 旧 note `extensions/ad_hoc/notes/2026-11-17T03-31-19-model-effort-pickers-match-311-prototype.md`、`2026-11-19T10-15-13-primary-model-and-thinking-level.md`、`2026-11-19T10-18-21-effort-off-row-no-wire-id.md` 已被本裁决覆盖；执行器不改 memory。

## Implementation Status

**Verdict**: APPROVE（tech lead 在执行器 worktree 内独立重跑全部 Done 判据）
**Worktree**: `.worktrees/exec-436-web-effort-wire`，分支 `exec-436-web-effort-wire`
**Executor**: alibaba/deepseek-v4.1-flash-1017
**Commits**: `050a3035` on `f731411a`（23 files）

### 评审者亲跑（worktree 内）
- Done 1 scope：`git diff --name-only f731411a..HEAD` = 23 个清单内文件；`git status` 无非构建产物。
- Done 2 grep（十二个模式）：0 命中。Done 3：`'Off'|'xHigh'|'Minimal'|'Low'|'Medium'|'High'|'Max'` 0 命中；en 八键为 wire 值（`none/minimal/max/default/low/medium/high/xhigh`），zh 七键保留中文。
- `corepack pnpm typecheck` exit 0；`corepack pnpm test` → **204 files / 1732 tests 全绿**（基线 1718 + 新增 14）。
- webview `npx vue-tsc --noEmit` exit 0；`npx vitest run` → **12 files / 143 tests 全绿**（与基线一致）。
- Done 5 跨计划金测：在本 worktree `git checkout exec-435-tui-effort-wire -- pkg/turn/models.go pkg/turn/model_test.go` 后 `go test ./pkg/turn -run '^TestEffortEnglishLabelMatchesTheWebEnTable$'` → **ok**；复原后 `pkg/` 不在 diff。
- Done 6 真机截图：执行器环境无浏览器/扩展宿主，按计划跳过；由 owner 在主树合并后补做。

### 偏差（执行器申报，评审核定）
- Step 2 与 Step 5 对 `GoalEvaluator/PlanReviewer` 合并执行：Step 1 删 `hint*` 键后旧 `effortText` + 三分支提示无法编译，直接改到最终形态；两次 Check 各跑一遍记录红→绿。
- **`v-if` 条件**：计划写 `v-if="selected"`，执行器改为 `!selected || showEffort`（`showEffort = efforts.length > 0`）——契约 7「模型无档位 → 字段隐藏」要求整行隐藏而非只隐藏控件；**执行器对，计划写得不准**。
- `showReset`：`draftEffort !== ''` → `draftEffort !== preselected`——预选后 draft 永远是具体档位，旧判据会让「恢复为模型默认」常显；必要连带。
- 按 Done 2 额外删 4 个无消费者 locale 键（`effortFollowRow`、`typeEffortFollow`、`effortFollowModel`，zh+en）；grep 证实 0 消费者。
- `ComposerBar.test.ts`「无设置标签」改用结构断言（行内无 `code`/`em`、无 `.forebrain-chip-menu-tag`）而非已删 testid。
- `PlanReviewerModelGroup.test.ts`「恢复为模型默认」用例改为以存储 `low` 为起点（存储 `''` 的行按契约 7 打开即脏，原前提不成立）。
- **未删的死样式**（清单外，执行器正确未碰）：`frontend/src/assets/main.css` 的 `.forebrain-chip-menu-val`/`.forebrain-chip-menu-tag`（2 处）；两个 settings 组件的 `.gc__select--unset`/`.pr__select--unset`。无行为影响；**登记为 follow-up**，不阻塞。

### 未做
- 真机截图三张（Done 6）。

**Merged**: `dev` `050a3035`（owner 2026-12-03「合并回主树dev分支，再删除worktree和同名分支」；ff 合并，rebase 后提交 `050a3035`（未变））；worktree 与同名分支已删除。合并态验证见 README 索引条目。
