# Plan 628: 移除设置「记忆」开关页的重置按钮并去掉记忆说明里的版本承诺文案（F38/F47）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读 APPROVE；CR628-01..05 文档级 MINOR 已修)

> **Executor instructions**: 按下面的 Steps 顺序逐步执行，每步只放本步列出的补丁块（块必须在 `## Steps` 的正文里、顺序与 `--list-blocks` 一致），每步末尾的 **Verify** 逐条实跑并确认给出预期输出/计数（红态必须真的红、绿态必须真的绿，`Test Files`/`Tests` 计数与 `FAIL` 计数都要核到）。遇到 `## STOP conditions` 任一条立刻停下、附完整输出上报，不得自行发挥、不得改动 Out of scope 文件、不得改 `plans/README.md` 或本计划文件（状态由 reviewer 维护）。本计划不含 Go 代码、不含 SQL 字面量、不改后端写删路径。

> **Drift check (run first)**:
> ```bash
> git status --porcelain -- frontend/src/components/settings/MemorySwitchesTab.vue frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts
> ```
> 干净 worktree 上该命令应无输出（若派发简报要求留工作区未提交，则只应出现你自己改动的路径）。然后对照 `## Current state` 的逐段摘录核对**内容**（不是行号）：`MemorySwitchesTab.vue` 的模板重置按钮 + `resetting`/`resetMemories()`；`MemorySwitchesTab.test.ts` 的 `it(` 计数应为 **4**（第 4 条是 `keeps 重置记忆 behind its confirmation, always drawn`）；`locales/index.ts` 的 zh/en 两条 `'memories.note'` 都**带**「每次保存或删除都会……留下一个版本」/`leaves a version` 那一句，且 `'memories.reset'`、`'memories.resetConfirm'`、`'memories.resetDone'` 各 zh/en 各 1 条（`grep -c` 各 `2`）；`MemoriesView.test.ts` 的 `it(` 计数应为 **10**、`:75-77` 的 note 断言逐字等于带版本句的 zh 全文。
> - 本计划 `Depends on: plans/621-web-new-note-keep-draft-on-error.md`（已 APPROVE；621 又依赖 612）。基线树已依次回放 612 + 621，但**执行前仍须确认它们已经落到你执行的那棵树上**：判定分工——缺 621（`grep -c 'new-note-error' frontend/src/components/memory/NewNoteDialog.vue` 为 `0`，或 `grep -c "^  it(" frontend/src/views/MemoriesView.test.ts` 不是 `10`）→ 走 `STOP 2`（前置 621 未合入），**不是** `STOP 1`；缺 612（`grep -c 'key="projectId"' frontend/src/components/project/ProjectMemory.vue` 为 `0`）同样走 `STOP 2`。只有「前置在位但本计划要改的代码块摘录仍对不上」（例如 `MemorySwitchesTab.vue` 的重置按钮已经被删、`memories.note` 的版本句已不在、`MemorySwitchesTab.test.ts` 的 `it(` 不是 `4`）才是 `STOP 1`。
> - 「Recall 未引用 Excerpt 单行改多行」修复已随 `d8c3e842` 落到 dev（`pkg/memory/recall.go`、`pkg/tui/recall_panel.go`、`frontend/src/lib/memoryRecall.ts` 及各自测试），与本计划 4 个文件**零交集**；从 `7d193fea` 切出的旧树不含它也不影响本计划的锚点与摘录。**612/621 仍未在 dev**：执行树必须已含 612 与 621（缺则按上方判定走 STOP 2）。
> - `621` 的改动落在 `NewNoteDialog.vue`、`NewNoteDialog.test.ts`、`MemoriesView.vue`、`MemoriesView.test.ts`、`ProjectMemory.vue`、`ProjectMemory.test.ts`；与本计划 4 个文件唯一的重叠是 `MemoriesView.test.ts` —— 621 追加的 3 条用例在本计划 `Current state` 摘录之外（本计划只改该文件 `:75-77` 的 note 断言，不碰 621 新增的用例），这是**预期**。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只删一个前端按钮与其处理函数、两个零引用 locale key、一句不实文案，并同步两条现有断言；不改 API、不改状态库、不改后端写删路径，无迁移与契约变化）
- **Depends on**: `plans/621-web-new-note-keep-draft-on-error.md`（621 依赖 `plans/612-project-memory-route-switch-sync.md`）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树 `/private/tmp/memory-plans-gen/base/for-628` = w1-src + 612 最终 5 块 + 621 最终 18 块，且 Excerpt 修复已随 `d8c3e842` 落地（与这 4 个文件无交集））——注意 621/612 需在执行树里在位，见上方 `Drift check` 与 `STOP 2`

## Owner decisions

以下由 owner 已裁决（逐字引用），执行器**直接照抄**，不要换成别的改法、不要留二选一：

1. **F38（移除设置「记忆」开关页的重置按钮）**：
   > 「从 Web『设置 → 记忆』开关 tab **移除「重置记忆」按钮**（开关页只管开关，重置只在记忆管理页按作用域做）」
   定死契约：
   - `frontend/src/components/settings/MemorySwitchesTab.vue`：模板里的重置按钮（`data-testid="memory-switches-reset"`）整块删除；只喂这个按钮的 `resetting` ref、`resetMemories()` 处理函数、`t('memories.resetConfirm')`/`t('memories.resetDone')` 引用、以及只为它存在的 `notice`/`error` ref 与两条 `<p v-if>` 一并删除；随之不再需要的 import（`ref`、`Button`、`forebrainApi`、`getErrorMessage`、`useI18n`）与注释句一并删除。组件只剩 `<SettingsTabForm :tab="tab" :form="form" />`，与同目录的 `SettingsWebToolsTab.vue` 同型；`defineProps<{ tab: string; form: ReturnType<typeof useSettingsForm> }>()` 签名不变，`SettingsView.vue` 的调用点不动。
   - `frontend/src/components/settings/MemorySwitchesTab.test.ts`：删掉 `beforeEach` 里的 `vi.spyOn(forebrainApi, 'resetMemories')`；把最后一条 `keeps 重置记忆 behind its confirmation, always drawn` 换成断言「本 tab 没有重置按钮、不调用 `resetMemories`、开关仍在」的一条用例（`it(` 计数保持 `4`）；`describe` 顶部注释里「and 重置记忆, which is always there」同步改掉。**既有 3 条开关用例（开关标题/说明、折叠、保存与「已保存，下一轮生效」）一字不改。**
   - `frontend/src/locales/index.ts`：删掉 `'memories.reset'` 与 `'memories.resetConfirm'` 的 zh/en 共 4 行（实跑确认删除后全仓零引用，见 `## Root cause and evidence`）；**保留** `'memories.resetDone'`（`MemoriesView.vue`、`ProjectMemory.vue`、VS Code `MemoriesSettingsPage.vue` 都在用）。`frontend/src/lib/api.ts` 的 `resetMemories(body?)` 不动（其它调用点仍传 `{ scope }`）。
2. **F47（删掉 `memories.note` 不实的版本承诺文案）**：
   > 「删掉 `memories.note` 中『每次保存或删除都会留下一个版本 / leaves a version』的不实承诺文案（中英改，`MemoriesView.test.ts:76` 同步改），不改后端写删」
   定死文案（**逐字**，其余文字一字不动）：
   - zh `'memories.note'`（旧 → 新，只把「但不能删除；每次保存或删除都会在记忆目录里留下一个版本。」改成「但不能删除。」）：
     `本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。`
   - en `'memories.note'`（旧 → 新，只把 `never deleted; every save or delete leaves a version in the memory directory.` 改成 `never deleted.`）：
     `This primary agent's general memory files (belonging to no project): outdated or wrong memories can be viewed, edited and deleted. Core files (MEMORY.md, memory_summary.md) can be edited or cleared, never deleted. The memory switches are in Settings → Memory; project memories live in each project space.`
   - `frontend/src/views/MemoriesView.test.ts` 的 `p.forebrain-list-note` 断言同步改成上面新 zh 全文（不再用 `.toContain` 放宽）。
   - **不改任何后端/文件服务写删代码**（`pkg/memory/files.go`、`pkg/gateway/memories_api.go` 只读，作为「不实」的证据）。

## Why this matters

- **F38**：设置页的「记忆」tab 上今天摆着一个红框「重置记忆」按钮，点下去确认后调 `forebrainApi.resetMemories()`——**不带任何作用域参数**。零参调用走接口默认的 `scope=session`；而设置页不发送 `session_id`，网关在该 scope 下找不到 `?session_id=` 必返回 400（`this session has no project to reset; use {"scope":"all"}`），页面在 tab 的错误行显示原始网关报错。确认框却承诺「确定要删除所有已生成的记忆吗？」，与请求实际语义完全不符；而记忆管理页（`MemoriesView.vue`）与项目记忆页（`ProjectMemory.vue`）各自已有作用域明确的「重置全部」/「重置本项目」并带说明弹窗（会删本主代理/本项目全部记忆文件与巩固状态、不可恢复、另一作用域不受影响）。修后：设置页只剩开关，重置一律在记忆管理页按作用域做。
- **F47**：记忆管理页顶部那句说明承诺「每次保存或删除都会在记忆目录里留下一个版本」，但后端写删根本不写版本（`FileService.Write` 原子 rename 覆盖、`FileService.Delete` 直接 `os.Remove`，没有任何备份/归档）。用户会以为坏改动可以回退而放心编辑，实际一次误删就没了。修后文案只讲真实行为，不再给出不存在的回退承诺。

## Root cause and evidence

**F38（重置按钮的来源、作用域与后果）**

1. 入口：`frontend/src/views/SettingsView.vue:34` 在 `activeTab === 'memory'` 时挂 `<MemorySwitchesTab tab="memory" :form="form" />`。
2. 按钮与确认：`frontend/src/components/settings/MemorySwitchesTab.vue:9-18` 在 `<SettingsTabForm>` 的默认插槽里画一个 `data-testid="memory-switches-reset"` 的 danger `Button`，标签 `t('memories.reset')`（zh `重置记忆`），`:disabled="resetting"`，`@click="resetMemories"`；组件顶部注释（`:2-5`）与 script 注释（`:26-32`）都把它写成这个 tab 的唯一职责。组件文件里除此之外没有任何记忆功能代码——开关、模型、检索预算、会话处理全部来自 schema 驱动的 `SettingsTabForm`。
3. 处理函数：`MemorySwitchesTab.vue:50-63` 的 `resetMemories()` 先 `window.confirm(t('memories.resetConfirm'))`（zh `确定要删除所有已生成的记忆吗？此操作不会删除对话历史。`），再 `await forebrainApi.resetMemories()`（`:56`，**无参**）、成功写 `notice.value = t('memories.resetDone')`、失败写 `error.value = getErrorMessage(cause)`——这两个 ref（`:47-48`）与两条 `<p v-if>`（`:19-20`）只被这个函数写/读。
4. 零参调用的实际作用域：`frontend/src/lib/api.ts:4151` `resetMemories(body?: { scope?: 'session' | 'all' | 'global' | 'project'; projectId?: string })`；其余两个生产调用点都显式给作用域——`frontend/src/views/MemoriesView.vue:167` `resetMemories({ scope: 'global' })`、`frontend/src/components/project/ProjectMemory.vue:207` `resetMemories({ scope: 'project', projectId: props.projectId })`。开关页是唯一不点作用域的调用者：零参请求实际走接口默认 `scope=session` 且 `postJson` 不附 `session_id`（`api.ts:2987-2989`），网关在 `pkg/gateway/memories_api.go:127-129,144-149` 取 `session_id` 为空返回 400，页面把原始网关报错显示在 tab 内——按钮既做不成它确认框承诺的「删除全部」，也违反开关页只管开关的分工；确认文案也完全没有管理页那种「删除全部/仅本项目、不可恢复」的说明（对照 `memories.resetGlobalHint` / `memories.resetProjectHint`）。
5. 症状 + 测试固化：开关页按钮的确认文案承诺删除全部记忆，但零参请求服务端必返 400 并把原始网关报错显示在 tab 内；`MemoriesView.test.ts:67` 期望工具栏 `memories-reset-all` 文本 `重置全部`，而 `MemorySwitchesTab.test.ts:88-101` 把「重置按钮永远在、受 confirm 保护」写成契约（`beforeEach:34` 预设 `vi.spyOn(forebrainApi, 'resetMemories')`）。
6. **修法为什么是删除而不是加参数**：owner 裁决「开关页只管开关，重置只在记忆管理页按作用域做」；加作用域参数会让开关页继续承担一份管理页已有的功能（两套确认文案、两套语义），所以整块删除。
7. **locale key 去留的实跑证据**（基线树 `/private/tmp/memory-plans-gen/base/for-628`）：`grep -rn "memories\.reset'\|memories\.resetConfirm\|resetMemories()" frontend/src --include=*.ts --include=*.vue` 共 8 行——`locales/index.ts:2542,2543,5364,5365`（4 条定义）、`MemorySwitchesTab.vue:16,50,51,56`（全部引用）。删除该组件那 4 行后，`'memories.reset'` 与 `'memories.resetConfirm'` 全仓零引用（`frontend/src`、`editors/`、`frontend/e2e` 均无命中；无模板字面量拼接 key，`grep -rn 't(\`memories' frontend/src` 无输出），故删 zh/en 共 4 行；`'memories.resetDone'` 仍被 `MemoriesView.vue:168`、`ProjectMemory.vue:208`、`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue:464` 使用，保留。`en` 的类型是 `Record<keyof typeof zh, string>`（`locales/index.ts:2848`），所以 zh/en 必须成对删，否则 `vue-tsc` 会报多余属性。
8. **同缺陷其余路径核对**：`grep -rn "memory-switches-reset" frontend/src editors/vscode/webview/src`（实跑）只命中 `MemorySwitchesTab.vue:13` 与 `MemorySwitchesTab.test.ts:90`——重置按钮只此一处，无第三个宿主；VS Code 的 `MemoriesSettingsPage.vue` 没有这个按钮（它只有记忆管理页的重置）。`grep -rn "MemorySwitchesTab" frontend/src` 只命中 `SettingsView.vue:34` 与自身两个文件。

**F47（不实文案的位置与后端真实行为）**

1. 触发：用户打开记忆管理页 `frontend/src/views/MemoriesView.vue:65` 渲染 `<ListNote>{{ t('memories.note') }}</ListNote>`；同一个 key 的 zh/en 两条文本里都带版本承诺——`frontend/src/locales/index.ts:2507`（zh，「……不能删除；每次保存或删除都会在记忆目录里留下一个版本。……」）与 `:5329`（en，`...never deleted; every save or delete leaves a version in the memory directory.`）。
2. 后端事实（只读核对）：保存走 `pkg/gateway/memories_api.go:397` → `pkg/memory/files.go:417` `func (s FileService) Write(scope FileScope, rel string, content []byte) error`，其体只做校验后 `return writeMemoryFileAtomic(abs, string(content), mode)`（`:453`）；`writeMemoryFileAtomic`（`:456-477`）把正文写到同目录隐藏临时文件再 `os.Rename(tempPath, path)` 覆盖原文件，`defer os.Remove(tempPath)`——不留旧版本。删除走 `pkg/gateway/memories_api.go:442` → `pkg/memory/files.go:490` `func (s FileService) Delete(scope FileScope, rel string) error`，末行 `return os.Remove(abs)`（`:511`）——不归档、不备份。`grep -c "version" pkg/memory/files.go` 实跑为 `0`（该文件没有任何版本化概念）。
3. 症状：说明文案承诺了一个不存在的功能；用户可能以为改错/删错可以回退。修法按 owner 裁决只删那一句（中英），不改后端写删。
4. **同文案其余副本核对**：`grep -rn "leaves a version\|留下一个版本" <树根>`（排除 `node_modules`、`plans/`、`*/dist/`）只命中 `frontend/src/locales/index.ts:2507`、`:5329` 与 `frontend/src/views/MemoriesView.test.ts:76`（VS Code webview 经 `@` alias 共享同一个 `frontend/src/locales` 模块，但 `editors/vscode/webview/src` 对 `leaves a version`/`留下一个版本`/`memories.note` 均 0 命中，只使用 `resetAll/resetAllTitle/resetAllConfirm/resetHint/resetDone`）；`grep -rn "memories\.note" frontend/src` 只命中 `locales/index.ts` 两条定义、`MemoriesView.vue:65` 与 `MemoriesView.test.ts:76`。所以只需改这两条定义 + 那一条断言。

## Current state

（以下摘录均在基线树 `/private/tmp/memory-plans-gen/base/for-628` 实读，行号为参考锚点；锚点以符号名/逐字文本为准。）

**`frontend/src/components/settings/MemorySwitchesTab.vue`** —— 设置页「记忆」tab，schema 驱动的 `SettingsTabForm` 只在这个组件里多挂了重置按钮与它的 `notice`/`error` 行（整个文件 64 行）：

```vue
<template>
  <!-- Memory (plan 191 §0.16, §4.3): one switch drawn in the group-title type
       with its own explanation, the three groups that follow it only while it is
       on — following the form's value, not the stored one — and 「重置记忆」,
       which is always there. -->
  <div class="grid gap-4">
    <SettingsTabForm :tab="tab" :form="form">
      <div class="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          class="forebrain-btn forebrain-btn--danger h-auto bg-transparent text-xs hover:bg-transparent"
          :disabled="resetting"
          data-testid="memory-switches-reset"
          @click="resetMemories"
        >
          {{ resetting ? t('common.loading') : t('memories.reset') }}
        </Button>
      </div>
      <p v-if="notice" class="text-[12px] text-[var(--forebrain-brand-1)]">{{ notice }}</p>
      <p v-if="error" class="text-[12px] text-[var(--forebrain-danger)]">{{ error }}</p>
    </SettingsTabForm>
  </div>
</template>
```

```vue
<script setup lang="ts">
/**
 * The memory tab. Everything it draws — the switch, the models, the search
 * budgets, the session handling — comes from the schema's `memory` groups (the
 * switch being the one global runtime flag memory has, plan 205 §3.1); the tab
 * adds only the reset action, which wipes the stored memories rather than a
 * setting and so has no row of its own.
 */
import { ref } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import SettingsTabForm from '@/components/settings/form/SettingsTabForm.vue'
import type { useSettingsForm } from '@/components/settings/form/useSettingsForm'
import forebrainApi, { getErrorMessage } from '@/lib/api'
import { useI18n } from '@/locales'

defineProps<{
  tab: string
  form: ReturnType<typeof useSettingsForm>
}>()

const { t } = useI18n()
const resetting = ref(false)
const notice = ref('')
const error = ref('')

async function resetMemories(): Promise<void> {
  if (!window.confirm(t('memories.resetConfirm'))) return
  resetting.value = true
  notice.value = ''
  error.value = ''
  try {
    await forebrainApi.resetMemories()
    notice.value = t('memories.resetDone')
  } catch (cause) {
    error.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}
</script>
```

**同目录兄弟 tab 的目标形态**（`frontend/src/components/settings/SettingsWebToolsTab.vue`，实读）—— 单根、无额外插槽，就是删掉重置块之后 `MemorySwitchesTab.vue` 的样子（`SettingsTabForm.vue` 自己的根节点已带 `class="grid gap-4"`，所以外层 `<div class="grid gap-4">` 也一并去掉不改变布局）：

```vue
<template>
  <SettingsTabForm :tab="tab" :form="form" />
</template>
```

**`frontend/src/components/settings/MemorySwitchesTab.test.ts`** —— 4 条 `it(`：开关的标题类型与说明、三组的折叠跟随表单值、开关保存与「已保存，下一轮生效」、重置按钮（本条要换掉）。helper `mountTab()` 走 `mountSettingsTab({ tab: 'memory', component: MemorySwitchesTab })`，`beforeEach` 里 spy 了 `settings`/`saveSettings`/`resetMemories`：

```ts
/** The memory tab (plan 191 §0.16, §4.3): the one switch drawn in the
 * group-title type with its own explanation, the three groups that follow it
 * only while the switch is on — following the form's value, not the stored
 * one — and 重置记忆, which is always there. */
describe('MemorySwitchesTab', () => {
  beforeEach(() => {
    setLocale('zh')
    vi.spyOn(forebrainApi, 'settings').mockResolvedValue({
      ...
    })
    vi.spyOn(forebrainApi, 'saveSettings').mockResolvedValue({ saved: true, applies: 'next_turn' })
    vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  async function mountTab() {
    const wrapper = await mountSettingsTab({ tab: 'memory', component: MemorySwitchesTab })
    await flushPromises()
    return wrapper
  }
```

```ts
  it('keeps 重置记忆 behind its confirmation, always drawn', async () => {
    const wrapper = await mountTab()
    const reset = wrapper.find('[data-testid="memory-switches-reset"]')
    expect(reset.exists()).toBe(true)

    vi.spyOn(window, 'confirm').mockReturnValue(false)
    await reset.trigger('click')
    expect(forebrainApi.resetMemories).not.toHaveBeenCalled()

    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await reset.trigger('click')
    await flushPromises()
    expect(forebrainApi.resetMemories).toHaveBeenCalled()
  })
})
```

**`frontend/src/locales/index.ts`** —— `zh` 在 `:7` 起、`en: Record<keyof typeof zh, string>` 在 `:2848` 起，key 按字母/主题集中排列；目标 4 条（实读逐字，前后相邻行用于锚定）：

```ts
  'memories.note': '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除；每次保存或删除都会在记忆目录里留下一个版本。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
```

```ts
  'memories.reset': '重置记忆',
  'memories.resetConfirm': '确定要删除所有已生成的记忆吗？此操作不会删除对话历史。',
  'memories.resetDone': '记忆已重置。',
```

```ts
  'memories.note': 'This primary agent\'s general memory files (belonging to no project): outdated or wrong memories can be viewed, edited and deleted. Core files (MEMORY.md, memory_summary.md) can be edited or cleared, never deleted; every save or delete leaves a version in the memory directory. The memory switches are in Settings → Memory; project memories live in each project space.',
```

```ts
  'memories.reset': 'Reset memories',
  'memories.resetConfirm': 'Delete all generated memories? Conversation history will not be deleted.',
  'memories.resetDone': 'Memories reset.',
```

**`frontend/src/views/MemoriesView.test.ts`** —— 10 条 `it(`（含 621 新增的 3 条）。第 1 条 `opens on a search toolbar, the table, the pager and the note — no title row` 逐字断言 note 全文（`:75-77`）：

```ts
    expect(wrapper.find('p.forebrain-list-note').text()).toBe(
      '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除；每次保存或删除都会在记忆目录里留下一个版本。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
    )
```

**参照的既有测试模式**：`MemorySwitchesTab.test.ts` 用 `mountSettingsTab({ tab, component })`（`./form/settingsTestHost.ts`：真 `useSettingsForm()` + `onMounted(() => form.load())`，`setTimeout 0` 后 `flushPromises` 落数据）；`MemoriesView.test.ts` 用 `mount(MemoriesView, { global: { directives: { tip }, stubs: { teleport: InlineTeleport } } })` + `beforeAll(() => setLocale('zh'))`。两者都只 mock `forebrainApi.*`，不断言样式类。

**项目约定**：前端纯 TS/vue-tsc（`frontend/tsconfig.json` 开 `noUnusedLocals`/`noUnusedParameters`/`strict`，所以删按钮后遗留的未用 import/ref 会直接红）；Conventional Commits + DCO；文案规则（不说教、不暴露内部字段/工具名/JSON、**禁用中点 `·`**）；无 Go 改动，因此无 `gofmt` 环节。

## Commands you will need

执行器在自己的 worktree 根目录（设为 `$WT`，如 `.worktrees/plan-628`）下跑；前端命令先 `cd frontend`。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`、无需 `pkg/gateway/dist`、无需 `FOREBRAIN_HOME`。

worktree 的 `node_modules` 是 gitignored，缺件时准备一次（与 plan 610/614/621 同型）；`$MAIN_CHECKOUT` 为主检出路径（派发方告知，命令里不要写死 `/Users/...`）：

```bash
cd "$WT"
ln -sfn "$MAIN_CHECKOUT/frontend/node_modules" frontend/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/elements/node_modules" ai-elements-vue/packages/elements/node_modules
ln -sfn "$MAIN_CHECKOUT/ai-elements-vue/packages/shadcn-vue/node_modules" ai-elements-vue/packages/shadcn-vue/node_modules
ls -d frontend/node_modules/vitest ai-elements-vue/packages/shadcn-vue/node_modules/reka-ui
```

若 `vue-tsc` 报 `../ai-elements-vue/**` 的 `Cannot find module 'reka-ui' / '@vueuse/core' / 'shiki'` 之类错，那是缺上面 `ai-elements-vue/packages/*/node_modules` 软链的环境错（补齐后应 exit 0 无输出）。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- frontend/src/components/settings/MemorySwitchesTab.vue frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts` | 开始为空；Step 1 后只列两个 test 文件；Step 2 起再加 `MemorySwitchesTab.vue`；Step 3 起 4 个文件全列 |
| 两文件测试（green；红态用 Step 1 的日志） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts > /tmp/plan628-test.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | 红态（Step 1 Verify 写到 `/tmp/plan628-red.log`，标签为 `exit=`）：`exit=1`、`Test Files  2 failed (2)`、`Tests  2 failed \| 12 passed (14)`、`grep -c 'FAIL' /tmp/plan628-red.log` 为 `2`；Step 2 起本行命令写 `/tmp/plan628-test.log`（标签 `vitest-exit=`）：Step 2 中间态 `MemorySwitchesTab` 4 条全绿而 `MemoriesView` 仍 1 红；Step 3 起绿态 `vitest-exit=0`、`Test Files  2 passed (2)`、`Tests  14 passed (14)`、`grep -c 'FAIL'` 为 `0`、`grep -c 'no tests to run'` 为 `0` |
| 设置页相邻回归（`src/components/settings` 整目录） | `cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings > /tmp/plan628-reg.log 2>&1; rc=$?; echo "vitest-exit=$rc"` | `vitest-exit=0`、`Test Files  21 passed (21)`、`Tests  128 passed (128)`、`grep -c 'FAIL'` 为 `0`、`grep -c 'no tests to run'` 为 `0` |
| 类型检查 | `cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan628-tsc.log 2>&1; echo "tsc-exit=$?"; test ! -s /tmp/plan628-tsc.log && echo "tsc-log-empty"` | `tsc-exit=0` 且打印 `tsc-log-empty`（`pnpm typecheck` 就是同一条 `vue-tsc --noEmit`；带 `--incremental false` 免得改写树里被跟踪的 `tsconfig.tsbuildinfo`） |
| 改动范围 | `git diff --name-only -- frontend/src/components/settings/MemorySwitchesTab.vue frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts` | 恰好这 4 个路径（数行用 `grep -c ''`，不是 `wc -l`） |

说明（避免假绿）：

- 测试一律用**重定向 + `$?`**（或 `set -o pipefail` 后再管），不要只写 `... | tee`：管道会吞掉 vitest 的退出码，`| tee` 后 `echo $?` 恒为 0。
- `NO_COLOR=1` 让日志不带 ANSI 转义，`grep -F "Test Files"` / `grep -c 'FAIL'` 才能按字面匹配。
- 本计划没有用例名正则过滤，一律整文件跑，判据看 `Test Files`/`Tests` 计数与 `FAIL` 计数。**作者 dry-run 在 `/tmp` 隔离树里跑时**额外加 `--config vitest.scratch.mts`（scratch 树专属配置，真 worktree 里不存在，**执行器不要加**）。
- 没有 `pnpm test -- <file>`（不过滤单文件）；没有 `/Users/...` 硬编码；没有 `git stash`。
- **macOS 的 BSD `wc` 会左补空格**，所以本计划一律不用 `wc -l`/`wc -c` 做等值判据：判「文件为空」用 `test ! -s <file>`，判「行数等于 N」用 `grep -c '' <file>`。

## Scope

**In scope**（只许修改这 4 个文件，硬边界，不得增删）：

- `frontend/src/components/settings/MemorySwitchesTab.vue`：删重置按钮块、`resetting`/`notice`/`error` ref、`resetMemories()`、只为它们存在的 import 与注释句；组件收敛为单个 `<SettingsTabForm :tab="tab" :form="form" />`（`defineProps` 签名不变）。
- `frontend/src/components/settings/MemorySwitchesTab.test.ts`：`beforeEach` 去掉 `resetMemories` spy；最后一条重置用例换成「没有重置按钮 / 不调 `resetMemories` / 开关仍在」的断言；`describe` 顶部注释同步（`it(` 计数保持 `4`，既有 3 条开关用例一字不改）。
- `frontend/src/locales/index.ts`：zh/en 两条 `'memories.note'` 删掉版本承诺那一句（逐字见 `## Owner decisions`）；删掉 `'memories.reset'` 与 `'memories.resetConfirm'` 的 zh/en 共 4 行；保留 `'memories.resetDone'`。
- `frontend/src/views/MemoriesView.test.ts`：`:75-77` 的 `p.forebrain-list-note` 断言换成新 zh 全文（`it(` 计数保持 `10`，不动 621 新增的 3 条用例）。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（reviewer 维护状态）。
- 兄弟计划负责的文件：`plans/612-project-memory-route-switch-sync.md`、`plans/621-web-new-note-keep-draft-on-error.md` 已改的 `NewNoteDialog.vue`/`NewNoteDialog.test.ts`/`MemoriesView.vue`/`ProjectMemory.vue`/`ProjectMemory.test.ts`；`plans/626-memory-doc-and-dead-wrappers-cleanup.md` 的文档/死包装清理；`plans/610-memories-reset-and-file-write-api.md` 的 `lib/api.ts` 与网关端点。**`MemoriesView.vue` 不在本计划清单内**——本计划只改它的测试断言，不改 `.vue`。
- `frontend/src/lib/api.ts`：`resetMemories(body?)` 保持原样（删除零参调用点后仍有 `MemoriesView.vue`/`ProjectMemory.vue` 两个传 `{ scope }` 的调用者，不成为零调用；`body?` 可选参数此后无人用零参形式，属可留的向后兼容签名，不在本计划范围）。
- `frontend/src/views/SettingsView.vue`、`frontend/src/components/settings/form/SettingsTabForm.vue`（它 `:47-49` 的注释里还提到「the memory reset button」，属文案级遗留，不在本计划 In scope，留给 626 或后续）、`frontend/src/components/settings/form/SettingsGroup.vue`、`SettingsWebToolsTab.vue` 等其它设置 tab。
- `frontend/src/views/MemoriesView.vue`、`frontend/src/components/project/ProjectMemory.vue`：管理页的重置入口与提示文案不动。
- `editors/vscode/webview/**`（VS Code 侧没有这个开关页按钮；它经 `@` alias（`editors/vscode/webview/vite.config.ts:37-40`）共享同一个 `frontend/src/locales` 模块，但 webview 侧没有任何代码引用 `memories.reset`/`memories.resetConfirm`/`memories.note`（只用 `resetAll/resetAllTitle/resetAllConfirm/resetHint/resetDone`），因此无需改动）。
- 后端：`pkg/memory/files.go`、`pkg/gateway/memories_api.go` 一律不改（F47 按裁决只改文案，不给写删加版本化）。
- 主检出里未提交的「Recall 未引用 Excerpt」修复相关文件。
- 任何「顺手」清理：其它零引用 locale key、其它 tab 的注释、`SettingsTabForm` 的 `<slot />` 注释、`common.loading` 的其它使用者。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- **固定一条逻辑提交（不要拆两条）**：`git commit -s -m "fix(memory): drop the reset button from the memory switches tab and the version promise in the note"`。
  提交必须通过 `scripts/check-commit-message.sh`（Conventional Commits，header ≤ 72）；用 `git commit -s`（DCO）并带 footer `Executed-by: qkey/deepseek-flash@max`（面向用户展示的模型显示名，不要写内部 model id）。
- 若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- frontend/src/components/settings/MemorySwitchesTab.vue frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts
grep -c 'data-testid="memory-switches-reset"' frontend/src/components/settings/MemorySwitchesTab.vue
grep -c 'resetMemories' frontend/src/components/settings/MemorySwitchesTab.vue
grep -c 'memory-switches-reset' frontend/src/components/settings/MemorySwitchesTab.test.ts
grep -c '^  it(' frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/views/MemoriesView.test.ts
grep -c '留下一个版本' frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts
grep -c 'leaves a version' frontend/src/locales/index.ts
grep -c "'memories.reset': " frontend/src/locales/index.ts
grep -c "'memories.resetConfirm': " frontend/src/locales/index.ts
grep -c "'memories.resetDone': " frontend/src/locales/index.ts
grep -rn "memories\.reset'\|memories\.resetConfirm\|resetMemories()" frontend/src --include=*.ts --include=*.vue
grep -c 'new-note-error' frontend/src/components/memory/NewNoteDialog.vue
grep -c 'key="projectId"' frontend/src/components/project/ProjectMemory.vue
grep -rn 'memory-switches-reset' frontend/src editors/vscode/webview/src
```

在基线树上实跑得到的期望输出（逐条核对，任一不符 → `STOP 1`，621/612 缺失那两条 → `STOP 2`）：

| 命令 | 期望 |
|---|---|
| `git status --porcelain -- <4 路径>` | 无输出（干净 worktree；若派发简报要求留未提交则只列你自己的改动） |
| `grep -c 'data-testid="memory-switches-reset"' MemorySwitchesTab.vue` | `1` |
| `grep -c 'resetMemories' MemorySwitchesTab.vue` | `3`（`@click="resetMemories"`、`async function resetMemories(): Promise<void> {`、`await forebrainApi.resetMemories()`） |
| `grep -c '^  it(' MemorySwitchesTab.test.ts MemoriesView.test.ts` | `4` / `10` |
| `grep -c 'memory-switches-reset' MemorySwitchesTab.test.ts` | `1` |
| `grep -c '留下一个版本' locales/index.ts MemoriesView.test.ts` | `1` / `1` |
| `grep -c 'leaves a version' locales/index.ts` | `1` |
| `grep -c "'memories.reset': " locales/index.ts` | `2`（zh + en） |
| `grep -c "'memories.resetConfirm': " locales/index.ts` | `2` |
| `grep -c "'memories.resetDone': " locales/index.ts` | `2` |
| `grep -rn "memories\.reset'\|memories\.resetConfirm\|resetMemories()" frontend/src …` | 恰好 8 行：`locales/index.ts:2542,2543,5364,5365`、`MemorySwitchesTab.vue:16,50,51,56`（行号为基线参考） |
| `grep -c 'new-note-error' NewNoteDialog.vue` | `1`（621 已在位；为 `0` → `STOP 2`） |
| `grep -c 'key="projectId"' ProjectMemory.vue` | `1`（612 已在位；为 `0` → `STOP 2`） |
| `grep -rn 'memory-switches-reset' frontend/src editors/vscode/webview/src` | 恰好 2 行：`MemorySwitchesTab.vue:13`、`MemorySwitchesTab.test.ts:90`（重置按钮只有这一处宿主） |

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

只放测试的 4 个 EDIT 块（块 1–4）。改完跑 Verify，必须看到 2 条用例红、12 条旧用例绿。**本步结束后累计补丁块数 = 4 = `K_red`**（主控/评审用 `python3 /tmp/memory-plans-gen/replay.py --plan plans/628-memory-switches-reset-removal-and-note-copy.md --tree <副本> --upto-block 4` 机械验证到此为止是红）。

块 1：`MemorySwitchesTab.test.ts` 的 `describe` 顶部注释 —— 去掉「and 重置记忆, which is always there」，改成「重置归记忆管理页」。

<!-- EDIT frontend/src/components/settings/MemorySwitchesTab.test.ts -->
Find:
```ts
/** The memory tab (plan 191 §0.16, §4.3): the one switch drawn in the
 * group-title type with its own explanation, the three groups that follow it
 * only while the switch is on — following the form's value, not the stored
 * one — and 重置记忆, which is always there. */
```
Replace:
```ts
/** The memory tab (plan 191 §0.16, §4.3): the one switch drawn in the
 * group-title type with its own explanation, and the three groups that follow
 * it only while the switch is on — following the form's value, not the stored
 * one. Resetting belongs to the memories page, never this tab. */
```

块 2：`MemorySwitchesTab.test.ts` 的 `beforeEach` 去掉 `resetMemories` spy（新用例自己在用例内 spy 它并断言未被调用，其余 3 条开关用例不需要它）。

<!-- EDIT frontend/src/components/settings/MemorySwitchesTab.test.ts -->
Find:
```ts
    vi.spyOn(forebrainApi, 'saveSettings').mockResolvedValue({ saved: true, applies: 'next_turn' })
    vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true })
  })
```
Replace:
```ts
    vi.spyOn(forebrainApi, 'saveSettings').mockResolvedValue({ saved: true, applies: 'next_turn' })
  })
```

块 3：`MemorySwitchesTab.test.ts` 最后一条重置用例整条换成「这个 tab 不画重置按钮」的回归断言（含：没有 `data-testid="memory-switches-reset"`、按钮文本里没有 `重置记忆`、`forebrainApi.resetMemories` 一次都没被调、开关本身仍在所以不是一个空页面）。这是本计划「F38 开关页没有重置」的缺陷回归测试。

<!-- EDIT frontend/src/components/settings/MemorySwitchesTab.test.ts -->
Find:
```ts
  it('keeps 重置记忆 behind its confirmation, always drawn', async () => {
    const wrapper = await mountTab()
    const reset = wrapper.find('[data-testid="memory-switches-reset"]')
    expect(reset.exists()).toBe(true)

    vi.spyOn(window, 'confirm').mockReturnValue(false)
    await reset.trigger('click')
    expect(forebrainApi.resetMemories).not.toHaveBeenCalled()

    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await reset.trigger('click')
    await flushPromises()
    expect(forebrainApi.resetMemories).toHaveBeenCalled()
  })
})
```
Replace:
```ts
  it('draws no 重置记忆 button: the memory page owns resetting', async () => {
    const reset = vi.spyOn(forebrainApi, 'resetMemories').mockResolvedValue({ ok: true })
    const wrapper = await mountTab()

    expect(wrapper.find('[data-testid="memory-switches-reset"]').exists()).toBe(false)
    expect(wrapper.findAll('button').map((button) => button.text())).not.toContain('重置记忆')
    expect(reset).not.toHaveBeenCalled()
    // The switch itself is still drawn, so the absence above is not an empty page.
    expect(wrapper.find('[data-group="ms"] [data-switch="features.memories"]').exists()).toBe(true)
  })
})
```

块 4：`MemoriesView.test.ts` 的 note 断言同步成 owner 定死的新 zh 全文（去掉「；每次保存或删除都会在记忆目录里留下一个版本。」）。

<!-- EDIT frontend/src/views/MemoriesView.test.ts -->
Find:
```ts
    expect(wrapper.find('p.forebrain-list-note').text()).toBe(
      '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除；每次保存或删除都会在记忆目录里留下一个版本。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
    )
```
Replace:
```ts
    expect(wrapper.find('p.forebrain-list-note').text()).toBe(
      '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
    )
```

**Verify**（此时生产代码未改，必须是**测试断言失败**，不是编译错、不是 `no tests to run`）：

```bash
cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts > /tmp/plan628-red.log 2>&1; echo "exit=$?"
grep -E "Test Files|Tests " /tmp/plan628-red.log
grep -c 'FAIL' /tmp/plan628-red.log
```

预期：`exit=1`、`Test Files  2 failed (2)`、`Tests  2 failed | 12 passed (14)`、`FAIL` 计数 `2`，失败两条正是：

- `MemorySwitchesTab > draws no 重置记忆 button: the memory page owns resetting` —— `AssertionError: expected true to be false // Object.is equality`（`[data-testid="memory-switches-reset"]` 此刻仍在）；
- `MemoriesView > opens on a search toolbar, the table, the pager and the note — no title row` —— note 文本的 `.toBe` 不相等（实际串仍带「；每次保存或删除都会在记忆目录里留下一个版本。」）。

同一日志里 12 条既有/新用例绿（`MemorySwitchesTab` 3 条开关用例 + `MemoriesView` 9 条）。

### Step 2: `MemorySwitchesTab.vue` —— 删掉重置按钮块、`resetting`/`notice`/`error`、`resetMemories()` 与只为它们存在的 import（块 5–6）

块 5：模板 —— 删掉 `<div class="flex flex-wrap …">…</div>` 里的整个重置 `Button`、两条 `notice`/`error` 的 `<p v-if>`、外层 `<div class="grid gap-4">` 与 `<SettingsTabForm>` 的默认插槽，组件收敛成单个 `<SettingsTabForm :tab="tab" :form="form" />`（与 `SettingsWebToolsTab.vue` 同型；`SettingsTabForm.vue` 自己的根已带 `class="grid gap-4"`），并把顶部注释里的「and 「重置记忆」, which is always there」改掉。

<!-- EDIT frontend/src/components/settings/MemorySwitchesTab.vue -->
Find:
```vue
<template>
  <!-- Memory (plan 191 §0.16, §4.3): one switch drawn in the group-title type
       with its own explanation, the three groups that follow it only while it is
       on — following the form's value, not the stored one — and 「重置记忆」,
       which is always there. -->
  <div class="grid gap-4">
    <SettingsTabForm :tab="tab" :form="form">
      <div class="flex flex-wrap items-center gap-2">
        <Button
          type="button"
          class="forebrain-btn forebrain-btn--danger h-auto bg-transparent text-xs hover:bg-transparent"
          :disabled="resetting"
          data-testid="memory-switches-reset"
          @click="resetMemories"
        >
          {{ resetting ? t('common.loading') : t('memories.reset') }}
        </Button>
      </div>
      <p v-if="notice" class="text-[12px] text-[var(--forebrain-brand-1)]">{{ notice }}</p>
      <p v-if="error" class="text-[12px] text-[var(--forebrain-danger)]">{{ error }}</p>
    </SettingsTabForm>
  </div>
</template>
```
Replace:
```vue
<template>
  <!-- Memory (plan 191 §0.16, §4.3): one switch drawn in the group-title type
       with its own explanation, and the three groups that follow it only while
       it is on — following the form's value, not the stored one. Resetting is
       the memories page's, not this tab's. -->
  <SettingsTabForm :tab="tab" :form="form" />
</template>
```

块 6：script —— 删掉 `resetting`/`notice`/`error` ref、`resetMemories()`、五个只为重置存在的 import（`ref`、`Button`、`forebrainApi`/`getErrorMessage`、`useI18n`）与「the tab adds only the reset action」那句注释；`defineProps` 签名保持原样（`SettingsView.vue:34` 的调用点不动）。

<!-- EDIT frontend/src/components/settings/MemorySwitchesTab.vue -->
Find:
```vue
<script setup lang="ts">
/**
 * The memory tab. Everything it draws — the switch, the models, the search
 * budgets, the session handling — comes from the schema's `memory` groups (the
 * switch being the one global runtime flag memory has, plan 205 §3.1); the tab
 * adds only the reset action, which wipes the stored memories rather than a
 * setting and so has no row of its own.
 */
import { ref } from 'vue'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import SettingsTabForm from '@/components/settings/form/SettingsTabForm.vue'
import type { useSettingsForm } from '@/components/settings/form/useSettingsForm'
import forebrainApi, { getErrorMessage } from '@/lib/api'
import { useI18n } from '@/locales'

defineProps<{
  tab: string
  form: ReturnType<typeof useSettingsForm>
}>()

const { t } = useI18n()
const resetting = ref(false)
const notice = ref('')
const error = ref('')

async function resetMemories(): Promise<void> {
  if (!window.confirm(t('memories.resetConfirm'))) return
  resetting.value = true
  notice.value = ''
  error.value = ''
  try {
    await forebrainApi.resetMemories()
    notice.value = t('memories.resetDone')
  } catch (cause) {
    error.value = getErrorMessage(cause)
  } finally {
    resetting.value = false
  }
}
</script>
```
Replace:
```vue
<script setup lang="ts">
/**
 * The memory tab. Everything it draws — the switch, the models, the search
 * budgets, the session handling — comes from the schema's `memory` groups (the
 * switch being the one global runtime flag memory has, plan 205 §3.1). The
 * reset action lives on the memories page, never here.
 */
import SettingsTabForm from '@/components/settings/form/SettingsTabForm.vue'
import type { useSettingsForm } from '@/components/settings/form/useSettingsForm'

defineProps<{
  tab: string
  form: ReturnType<typeof useSettingsForm>
}>()
</script>
```

**Verify**（`MemorySwitchesTab` 这一步应转绿，`MemoriesView` 仍红 —— 因为 locale 还没改）：

```bash
cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemorySwitchesTab.test.ts > /tmp/plan628-sw.log 2>&1; echo "exit=$?"
grep -F "Tests  4 passed (4)" /tmp/plan628-sw.log
cd frontend && NO_COLOR=1 pnpm exec vitest run src/views/MemoriesView.test.ts > /tmp/plan628-mv.log 2>&1; echo "exit=$?"
grep -E "Test Files|Tests " /tmp/plan628-mv.log
```

预期：第一条 `exit=0` 且打印 `Tests  4 passed (4)`（3 条开关用例 + 1 条新回归）；第二条 `exit=1`、`Test Files  1 failed (1)`、`Tests  1 failed | 9 passed (10)`（只有 note 断言那条红 —— 这是刻意的中间态）。同时 `grep -c 'resetMemories\|resetting\|resetConfirm\|notice\|Button\|forebrainApi\|useI18n' frontend/src/components/settings/MemorySwitchesTab.vue` 应为 `0`（若不为 0 说明删漏，回查块 5/6）。

### Step 3: `locales/index.ts` —— 删版本承诺句（F47，块 7 与块 9）+ 删零引用的 `memories.reset`/`memories.resetConfirm`（F38，块 8 与块 10）（块 7–10）

块 7：zh `memories.note` 去掉「；每次保存或删除都会在记忆目录里留下一个版本。」（句读改为「但不能删除。记忆功能的开关……」）。

<!-- EDIT frontend/src/locales/index.ts -->
Find:
```ts
  'memories.note': '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除；每次保存或删除都会在记忆目录里留下一个版本。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
```
Replace:
```ts
  'memories.note': '本主代理的通用记忆文件（不属于任何项目），可以查看、编辑、删除过时或错误的记忆。核心文件（MEMORY.md、memory_summary.md）可以编辑、清空内容，但不能删除。记忆功能的开关在“设置 → 记忆”，项目记忆在各项目空间。',
```

块 8：zh 删掉 `'memories.reset'` 与 `'memories.resetConfirm'`（`'memories.resetDone'` 保留 —— 管理页与 VS Code 侧还在用）。必须与块 10 同时回放，`en: Record<keyof typeof zh, string>` 才不报多余属性。

<!-- EDIT frontend/src/locales/index.ts -->
Find:
```ts
  'memories.reset': '重置记忆',
  'memories.resetConfirm': '确定要删除所有已生成的记忆吗？此操作不会删除对话历史。',
  'memories.resetDone': '记忆已重置。',
```
Replace:
```ts
  'memories.resetDone': '记忆已重置。',
```

块 9：en `memories.note` 去掉 `; every save or delete leaves a version in the memory directory`（改为 `never deleted. The memory switches…`）。

<!-- EDIT frontend/src/locales/index.ts -->
Find:
```ts
  'memories.note': 'This primary agent\'s general memory files (belonging to no project): outdated or wrong memories can be viewed, edited and deleted. Core files (MEMORY.md, memory_summary.md) can be edited or cleared, never deleted; every save or delete leaves a version in the memory directory. The memory switches are in Settings → Memory; project memories live in each project space.',
```
Replace:
```ts
  'memories.note': 'This primary agent\'s general memory files (belonging to no project): outdated or wrong memories can be viewed, edited and deleted. Core files (MEMORY.md, memory_summary.md) can be edited or cleared, never deleted. The memory switches are in Settings → Memory; project memories live in each project space.',
```

块 10：en 删掉 `'memories.reset'` 与 `'memories.resetConfirm'`（保留 `'memories.resetDone'`）。

<!-- EDIT frontend/src/locales/index.ts -->
Find:
```ts
  'memories.reset': 'Reset memories',
  'memories.resetConfirm': 'Delete all generated memories? Conversation history will not be deleted.',
  'memories.resetDone': 'Memories reset.',
```
Replace:
```ts
  'memories.resetDone': 'Memories reset.',
```

**Verify**（全绿）：

```bash
cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts > /tmp/plan628-test.log 2>&1; echo "exit=$?"
grep -E "Test Files|Tests " /tmp/plan628-test.log
grep -c 'FAIL' /tmp/plan628-test.log; grep -c 'no tests to run' /tmp/plan628-test.log
cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings > /tmp/plan628-reg.log 2>&1; echo "exit=$?"
grep -E "Test Files|Tests " /tmp/plan628-reg.log
grep -c 'FAIL' /tmp/plan628-reg.log
cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan628-tsc.log 2>&1; echo "tsc-exit=$?"; test ! -s /tmp/plan628-tsc.log && echo "tsc-log-empty"
```

预期：第一条 `exit=0`、`Test Files  2 passed (2)`、`Tests  14 passed (14)`、`FAIL` 计数 `0`、`no tests to run` 计数 `0`；第二条（`src/components/settings` 整目录回归）`exit=0`、`FAIL` 计数 `0`（文件/用例数以实跑为准，见 `## 评审记录`）；类型检查 `tsc-exit=0` 且打印 `tsc-log-empty`。

## Test plan

本计划改动的测试（无新增测试函数，`it(` 计数不变）：

**`frontend/src/components/settings/MemorySwitchesTab.test.ts`（4 条不变）** —— 沿用既有 `mountSettingsTab` + `setLocale('zh')` + 只 mock `forebrainApi.*` 的模式：

1. `draws no 重置记忆 button: the memory page owns resetting`（替换原第 4 条 `keeps 重置记忆 behind its confirmation, always drawn`）：**F38 缺陷回归**。断言三件事——(a) `wrapper.find('[data-testid="memory-switches-reset"]').exists()` 为 `false`（基线上是 `true`，即红态失败点）；(b) `wrapper.findAll('button').map(b => b.text())` 不含 `'重置记忆'`（locale 里 `memories.reset` 若被换到别处渲染也会红）；(c) `vi.spyOn(forebrainApi, 'resetMemories')` 一次都没被调（组件不再有任何重置入口）；末尾正向断言 `[data-group="ms"] [data-switch="features.memories"]` 仍存在，证明不是挂载失败导致的「什么都不存在」。
2. 既有 3 条一字不改保持全绿：`draws the switch in the group-title type with the prototype's explanation`、`shows the three groups while the switch is on and folds them the moment it goes off`、`saves the switch off through the settings interface and says when it applies`（后者钉住 `SettingsTabForm` 的保存与 `已保存，下一轮生效`，证明删重置块没有伤到开关页）。

**`frontend/src/views/MemoriesView.test.ts`（10 条不变）** —— 沿用既有 `mountPage()` + `beforeAll(() => setLocale('zh'))` + `memoryFilesPage`/`memoryFileRead` spy：

3. `opens on a search toolbar, the table, the pager and the note — no title row`（仅改 `:75-77` 的期望串）：**F47 缺陷回归**。`p.forebrain-list-note` 文本逐字等于新 zh 全文（去掉版本承诺句）；基线上旧文案带那一句 → 红态失败点。

**既有对照模式**：`MemorySwitchesTab.test.ts` 的 `saves the switch off …` 是 `mountSettingsTab` 真表单 + `forebrainApi.saveSettings` spy 的写法样板；`MemoriesView.test.ts` 的 `offers the row actions as icon buttons only, never a text button` 是 `p.forebrain-list-note` 类 DOM 断言样板。新增用例不依赖任何 fixture 之外的状态。

**回归范围**：两文件全量（14 条）+ `src/components/settings` 整目录（设置在其它 tab 共用 `SettingsTabForm`，删除插槽/外层 div 不能影响它们）+ `pnpm exec vue-tsc --noEmit --incremental false`（`noUnusedLocals` 会抓删除后遗留的 import/ref）。不改 Go 代码，不需要 Go 包回归。

## Done criteria

- [ ] `git diff --name-only -- frontend/src/components/settings/MemorySwitchesTab.vue frontend/src/components/settings/MemorySwitchesTab.test.ts frontend/src/locales/index.ts frontend/src/views/MemoriesView.test.ts` 恰好 4 个路径（`… | grep -c ''` 为 `4`；不要用 `wc -l`，macOS BSD `wc` 会左补空格）；`git status --porcelain -- <同 4 路径>` 只列这 4 个（或提交后为空）。
- [ ] 测试门：`cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts > /tmp/plan628-test.log 2>&1; echo "exit=$?"` → `exit=0`，`grep -qF "Test Files  2 passed (2)"` 且 `grep -qF "Tests  14 passed (14)"`，`grep -c 'FAIL' /tmp/plan628-test.log` 为 `0`，`grep -c 'no tests to run' /tmp/plan628-test.log` 为 `0`。
- [ ] 设置目录回归门：`cd frontend && NO_COLOR=1 pnpm exec vitest run src/components/settings > /tmp/plan628-reg.log 2>&1; echo "exit=$?"` → `exit=0`，`grep -qF "Test Files  21 passed (21)"` 且 `grep -qF "Tests  128 passed (128)"`，`grep -c 'FAIL' /tmp/plan628-reg.log` 为 `0`，`grep -c 'no tests to run' /tmp/plan628-reg.log` 为 `0`。
- [ ] 类型检查门：`cd frontend && pnpm exec vue-tsc --noEmit --incremental false > /tmp/plan628-tsc.log 2>&1; echo "exit=$?"; test ! -s /tmp/plan628-tsc.log && echo "tsc-log-empty"` → `exit=0` 且打印 `tsc-log-empty`。
- [ ] 重置按钮与处理逻辑清零：`grep -c 'memory-switches-reset\|resetMemories\|resetting\|resetConfirm\|memories\.reset' frontend/src/components/settings/MemorySwitchesTab.vue` 为 `0`；`grep -c 'Button\|forebrainApi\|useI18n\|notice' frontend/src/components/settings/MemorySwitchesTab.vue` 为 `0`；`grep -c 'SettingsTabForm :tab="tab" :form="form" />' frontend/src/components/settings/MemorySwitchesTab.vue` 为 `1`；`grep -c '' frontend/src/components/settings/MemorySwitchesTab.vue` 为 `23`（整文件 23 行）。
- [ ] 测试文件形状：`grep -c '^  it(' frontend/src/components/settings/MemorySwitchesTab.test.ts` 为 `4`；`grep -c '^  it(' frontend/src/views/MemoriesView.test.ts` 为 `10`；`grep -c 'memory-switches-reset' frontend/src/components/settings/MemorySwitchesTab.test.ts` 为 `1`；`grep -c "vi.spyOn(forebrainApi, 'resetMemories')" frontend/src/components/settings/MemorySwitchesTab.test.ts` 为 `1`；`grep -c '重置记忆' frontend/src/components/settings/MemorySwitchesTab.test.ts` 为 `2`（describe 注释不再提它 → 只剩新用例标题与 `not.toContain('重置记忆')`）。
- [ ] 版本承诺文案清零：`grep -c '留下一个版本' frontend/src/locales/index.ts` 为 `0`；`grep -c 'leaves a version' frontend/src/locales/index.ts` 为 `0`；`grep -c '留下一个版本' frontend/src/views/MemoriesView.test.ts` 为 `0`；`grep -c "'memories.note': " frontend/src/locales/index.ts` 为 `2`；`grep -c '但不能删除。记忆功能的开关' frontend/src/locales/index.ts` 为 `1`；`grep -c 'never deleted. The memory switches' frontend/src/locales/index.ts` 为 `1`。
- [ ] 零引用 locale key 删除：`grep -c "'memories.reset': " frontend/src/locales/index.ts` 为 `0`；`grep -c "'memories.resetConfirm': " frontend/src/locales/index.ts` 为 `0`；`grep -c "'memories.resetDone': " frontend/src/locales/index.ts` 为 `2`（zh + en 都保留）；`grep -rn "memories\.reset'\|memories\.resetConfirm" frontend/src editors/vscode/webview/src | grep -c ''` 为 `0`。
- [ ] 零参调用点清零、API 未越界：`grep -rn "forebrainApi.resetMemories()" frontend/src --include=*.ts --include=*.vue | grep -c ''` 为 `0`；`git diff --name-only -- frontend/src/lib/api.ts frontend/src/views/MemoriesView.vue frontend/src/views/SettingsView.vue frontend/src/components/project editors/vscode pkg` 无输出。
- [ ] 提交完成（未要求留工作区时）：`git log -1 --format=%B` 含 `Executed-by: qkey/deepseek-flash@max` footer，且 `scripts/check-commit-message.sh` 通过。

## STOP conditions

1. Step 0 的锚点或 `## Current state` 摘录对不上（内容漂移，不是行号移动）：`data-testid="memory-switches-reset"` 计数不是 `1`、`MemorySwitchesTab.vue` 的 `resetMemories` 不是 `3`、`MemorySwitchesTab.test.ts` 的 `it(` 不是 `4` 或 `MemorySwitchesTab.test.ts` 里 `memory-switches-reset` 不是 `1`、`MemoriesView.test.ts` 的 `it(` 不是 `10`、`留下一个版本`/`leaves a version` 在 `locales/index.ts` 不是 `1`、`'memories.reset'`/`'memories.resetConfirm'`/`'memories.resetDone'` 任一定义计数不是 `2`、或 `grep -rn "memories\.reset'\|memories\.resetConfirm\|resetMemories()" frontend/src` 不是那 8 行。
2. 前置计划契约符号缺失（缺 621 或 612）：`grep -c 'new-note-error' frontend/src/components/memory/NewNoteDialog.vue` 为 `0`、`grep -c '^  it(' frontend/src/views/MemoriesView.test.ts` 不是 `10`、或 `grep -c 'key="projectId"' frontend/src/components/project/ProjectMemory.vue` 为 `0` —— 说明 621/612 尚未落到你执行的那棵树，停下上报主控，**不要**自行补做 621/612 的改动。
3. 要完成契约必须改 Out of scope 文件：例如删除 `memories.reset` 后 `vue-tsc` 报某处仍在引用它（说明有本计划未覆盖的引用点）、必须改 `frontend/src/lib/api.ts`（如把 `body?` 改成必填）、必须改 `MemoriesView.vue`/`SettingsView.vue`/`SettingsTabForm.vue`/`editors/vscode/webview/**`、或必须改 `pkg/memory/files.go` 才「让文案成真」——停下并上报主控申请扩 scope，不要自行新增清单外文件。
4. 某个 EDIT 块的 `Find` 文本在目标文件里不是恰好 1 处（0 处或多处），或回放后 `## Done criteria` 的 grep 计数系统性不一致（例如 `memories.note` 定义不是 `2`、`memories.resetDone` 不是 `2`）—— 停下附 `git diff` 上报，别自行改 `Find`。
5. 同一 Verify 修一次后第二次仍失败；或 Step 1 的红态不是 2 条断言失败（出现编译错/导入错、`no tests to run`、失败条数不符、或失败落点不是 `draws no 重置记忆 button…` 与 `opens on a search toolbar…` 这两条），或红态里 12 条既有用例出现失败（说明夹具/环境问题而非本缺陷）。
6. 绿态失败点落在本计划 4 个文件之外（例如 `src/components/settings` 的其它 tab 测试、`MemoriesView` 的 621 用例、`ProjectMemory.test.ts` 或别的 peer 文件）：原样上报，不修、不回退、不绕过。
7. 类型检查在真 worktree（`node_modules` 齐备）里不是 exit 0 无输出：若错误落在 `../ai-elements-vue/**` 的 `Cannot find module 'reka-ui' / '@vueuse/core' / 'shiki'`，那是缺 `ai-elements-vue/packages/*/node_modules` 软链的环境问题，按 `## Commands you will need` 补齐后重跑，补齐仍错再停；若错误落在本次 4 个文件上，停下附完整日志上报。
8. 发现本计划的契约在实现时自相矛盾（例如要求保留重置按钮、要求新增 i18n key、要求删 `memories.resetDone`、要求给 `resetMemories` 补参数或给后端加版本化），停下上报，不要自行选择一种改法。

## Maintenance notes

- **非功能权衡**：
  - 延迟：无新增网络/磁盘请求；`MemorySwitchesTab.vue` 少一个 danger `Button` 与两个 `ref`，渲染更轻；前端包体只减少。
  - 资源：删除的只是组件内三个 `ref` 与一个异步处理函数，无定时器/订阅/监听，无泄漏面；无性能风险。
  - 健壮性/并发：删除的是唯一能在设置页发起的记忆删除请求（且不点作用域），所以不存在新的重入/超时/取消路径；管理页（`MemoriesView.vue`、`ProjectMemory.vue`）的重置路径（带 `confirmReset` 弹窗、作用域参数、`notice`/`pageError` 分流）一字未改。
  - 跨平台：纯前端组件与 locale 字面量，无平台分支；Windows/macOS/Linux 行为一致。文案遵守 owner 规则——不用中点 `·`、不说教、不暴露内部字段/工具名/JSON；删掉的句子是「承诺一个不存在的机制」，新文只讲真实能力。
  - 数据/迁移：无状态库结构、无 API 契约变化；`lib/api.ts` 的 `resetMemories(body?)` 签名保持向后兼容（删掉的只是唯一一处零参调用）。
- **reviewer 必查点**：
  1. `MemorySwitchesTab.vue` 是否真的只剩 `<SettingsTabForm :tab="tab" :form="form" />` 且 `defineProps` 签名不变（`SettingsView.vue:34` 的 `tab="memory" :form="form"` 调用点没动）；外层 `<div class="grid gap-4">` 去掉是安全的，因为 `SettingsTabForm.vue` 的根节点本身就带 `class="grid gap-4"`。
  2. 删掉 `notice`/`error` 两个 ref 与两条 `<p v-if>` 是否「超出了 owner 裁决」——它们**只**被 `resetMemories()` 写（`:19-20` 读），`MemorySwitchesTab.vue` 里没有任何别的代码路径碰它们；开关保存的「已保存，下一轮生效」与拒绝原因由 `SettingsTabForm` 自己的 `savedGroup`/`refusals` 承担（`SettingsTabForm.vue:98-100` 的 `saving`/`savedGroup`/`refusals` 与 `:122` 的 `save()`），与这两个 ref 无关，所以删除它们是移除重置动作的直接后果，不是顺手清理。既有 3 条开关用例（含保存与 `已保存，下一轮生效`）全绿即为证据。
  3. `memories.reset` 与 `memories.resetConfirm` 为什么可以删：删除前 `grep -rn "memories\.reset'\|memories\.resetConfirm\|resetMemories()" frontend/src --include=*.ts --include=*.vue` 共 8 行，4 行在 `locales/index.ts` 定义、4 行全在 `MemorySwitchesTab.vue`；`grep -rn 't(\`memories' frontend/src` 无输出（没有动态拼 key）；`grep -rn "memories\.reset'\|memories\.resetConfirm" frontend/src editors/vscode/webview/src` 在修后为 `0`。`memories.resetDone` 必须保留（`MemoriesView.vue:168`、`ProjectMemory.vue:208`、`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue:464`）。`en: Record<keyof typeof zh, string>` 决定了 zh/en 必须成对删（块 8 与块 10 缺一会让 `vue-tsc` 报多余属性）。
  4. F47 只改文案不改后端：`pkg/memory/files.go` 的 `Write`（`:417`，原子 rename 覆盖）与 `Delete`（`:490`，`os.Remove`）零改动，`grep -c "version" pkg/memory/files.go` 仍为 `0`——版本承诺句删掉后文案与实现一致；不要有人后续再把句子加回来（除非后端真的开始归档版本）。
  5. `SettingsTabForm.vue:47-49` 的注释还写着「the memory reset button」，属 Out of scope 的文案级遗留（该文件是兄弟计划/后续清理范围，本计划不动），不是漏改：`grep -c 'memory reset' frontend/src/components/settings/form/SettingsTabForm.vue` 修后仍为 `1` 是**预期**。
- **刻意延后**：
  - `frontend/src/lib/api.ts` 的 `resetMemories(body?)` 签名的可选性（零参调用点已删，可考虑收紧为必填 `body`）留给后续 API 清理；本计划 In scope 不含 `lib/api.ts`。
  - `SettingsTabForm.vue` 的 `<slot />` 是否还有别的使用者（它仍被需要），以及注释里「the memory reset button」的措辞清理，留给 626（文档与死包装清理）或后续。
  - 记忆文件的版本化/回收站是产品级新能力，不在本计划范围（本计划只让文案不再承诺它）。
  - VS Code webview 的 `MemoriesSettingsPage` 若也有同型不实文案，属 614/622 范围（实查它不共享这份 locale、无 `memories.note` 版本句，本计划不碰）。
- **回滚方式**：单 commit（或两条），`git revert <sha>` 即回滚；无数据/迁移/契约变更，回滚后 `MemorySwitchesTab.vue` 恢复重置按钮、locale 恢复两条 key 与版本句、两条测试断言恢复旧期望，无副作用（回滚不会影响 612/621 的改动）。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树与起草树**：基线 `/private/tmp/memory-plans-gen/base/for-628`（= w1-src + 612 最终 5 块 + 621 最终 18 块）；两棵隔离起草树 `/private/tmp/for-628-fe`（红态 `--upto-block 4` 与 Step 2 中间态 `--upto-block 6`）与 `/private/tmp/for-628-green`（全量 10 块），都由 `python3 /tmp/memory-plans-gen/mktree.py <dir> --from-tree /private/tmp/memory-plans-gen/base/for-628 --fe` 建立。主检出只读，未在 `frontend/` 里跑过任何测试或 `vue-tsc`。起草树上的基线跑测（未回放任何块）：`cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts` → `Test Files 2 passed (2)`、`Tests 14 passed (14)`（4 + 10）。
- **回放与 `--list-blocks`**：`python3 /tmp/memory-plans-gen/replay.py --plan <计划绝对路径> --tree /private/tmp/for-628-fe --list-blocks` → **10 块**、`K_red=4`、`K_total=10`；块序 = 4 个测试块（1 注释、2 `beforeEach` 去 `resetMemories` spy、3 换第 4 条用例 —— 均在 `MemorySwitchesTab.test.ts`；4 `MemoriesView.test.ts` 的 note 断言）+ 2 个 `MemorySwitchesTab.vue` 生产块（5 模板、6 script）+ 4 个 `locales/index.ts` 块（7 zh note、8 zh 删 2 个 key、9 en note、10 en 删 2 个 key）。全量回放 `/private/tmp/for-628-green` 一次通过：`OK 628-memory-switches-reset-removal-and-note-copy.md: edits=10 new_files=0 files=frontend/src/components/settings/MemorySwitchesTab.test.ts,frontend/src/components/settings/MemorySwitchesTab.vue,frontend/src/locales/index.ts,frontend/src/views/MemoriesView.test.ts`（每块 `Find` 恰好 1 处）。
- **红态（`--upto-block 4`，`/private/tmp/for-628-fe`）**：`cd frontend && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/settings/MemorySwitchesTab.test.ts src/views/MemoriesView.test.ts > /tmp/plan628-red.log 2>&1; echo "exit=$?"` → `exit=1`、`Test Files 2 failed (2)`、`Tests 2 failed | 12 passed (14)`、`grep -c 'FAIL' /tmp/plan628-red.log` = `2`，两条失败原文：
  - `FAIL src/components/settings/MemorySwitchesTab.test.ts > MemorySwitchesTab > draws no 重置记忆 button: the memory page owns resetting`：`AssertionError: expected true to be false // Object.is equality`（`❯ src/components/settings/MemorySwitchesTab.test.ts:91:76`，即 `[data-testid="memory-switches-reset"]` 此刻仍在）；
  - `FAIL src/views/MemoriesView.test.ts > MemoriesView > opens on a search toolbar, the table, the pager and the note — no title row`：`AssertionError: expected '本主代理的通用记忆文件…' to be '本主代理的通用记忆文件…' // Object.is equality`（`❯ src/views/MemoriesView.test.ts:75:58`；`Expected` 为新 zh 全文、`Received` 仍是带「；每次保存或删除都会在记忆目录里留下一个版本。」的旧 zh 全文）。
  不是编译错误、不是 `no tests to run`（同一日志里 12 条用例 PASS：`MemorySwitchesTab` 3 条开关用例 + `MemoriesView` 9 条）。
- **Step 2 中间态（`--upto-block 6`，重建成的新 `/private/tmp/for-628-fe`）**：`MemorySwitchesTab.test.ts` → `exit=0`、`Test Files 1 passed (1)`、`Tests 4 passed (4)`；`MemoriesView.test.ts` → `exit=1`、`Test Files 1 failed (1)`、`Tests 1 failed | 9 passed (10)`（只剩 note 断言那条，符合 Step 2 Verify 的预期中间态）；`grep -c 'resetMemories\|resetting\|resetConfirm\|notice\|Button\|forebrainApi\|useI18n' frontend/src/components/settings/MemorySwitchesTab.vue` = `0`。
- **绿态（全量 10 块，`/private/tmp/for-628-green`）**：两文件 `exit=0`、`Test Files 2 passed (2)`、`Tests 14 passed (14)`（`MemorySwitchesTab` 4、`MemoriesView` 10）、`FAIL` 计数 `0`、`no tests to run` 计数 `0`；相邻回归 `src/components/settings` 整目录 → `exit=0`、`Test Files 21 passed (21)`、`Tests 128 passed (128)`、`FAIL` 计数 `0`。`## Done criteria` 的 grep 计数在这棵回放副本上逐条实跑到与计划一致的值：`MemorySwitchesTab.vue` 的 `memory-switches-reset|resetMemories|resetting|resetConfirm|memories.reset` = `0`、`Button|forebrainApi|useI18n|notice` = `0`、`SettingsTabForm :tab="tab" :form="form" />` = `1`、`grep -c ''`（行数）= `23`、`error` = `0`；`MemorySwitchesTab.test.ts` 的 `^  it(` = `4`、`memory-switches-reset` = `1`、`vi.spyOn(forebrainApi, 'resetMemories')` = `1`、`重置记忆` = `2`；`MemoriesView.test.ts` 的 `^  it(` = `10`、`留下一个版本` = `0`；`locales/index.ts` 的 `留下一个版本` = `0`、`leaves a version` = `0`、`'memories.note': ` = `2`、`但不能删除。记忆功能的开关` = `1`、`never deleted. The memory switches` = `1`、`'memories.reset': ` = `0`、`'memories.resetConfirm': ` = `0`、`'memories.resetDone': ` = `2`；`grep -rn "memories\.reset'\|memories\.resetConfirm" frontend/src editors/vscode/webview/src | grep -c ''` = `0`；`grep -rn "forebrainApi.resetMemories()" frontend/src --include=*.ts --include=*.vue | grep -c ''` = `0`。
- **类型检查**：scratch 树里直接跑 `cd frontend && pnpm exec vue-tsc --noEmit --incremental false` 得到 `tsc-exit=2`、日志 `381` 行——与 621 同型的环境错（`mktree.py --fe` 的 scratch 树里 `ai-elements-vue` 是从 git 索引拷出来的真实目录、缺 `packages/*/node_modules`，所以报 `TS2307 Cannot find module '@vueuse/core' / 'shiki' / 'reka-ui'` 及带出的 `TS7006`），**没有一条落在本次 4 个文件上**（`grep -E "MemorySwitchesTab|MemoriesView|locales/index" /tmp/plan628-tsc.log` 无命中）。改用只在 scratch 树里存在的临时 `frontend/tsconfig.scratch.json`（`extends ./tsconfig.json`，只把 `@repo/elements`、`@repo/shadcn-vue` 的 `paths` 指回主检出已装依赖的 `ai-elements-vue` 路径）跑 `cd frontend && pnpm exec vue-tsc --noEmit --incremental false -p tsconfig.scratch.json` → **`tsc-exit=0`、日志 0 行**（在 10 块回放副本上实跑）。这份临时 tsconfig 只留在作者草稿树，未进仓库、未进任何计划块；执行器在真 worktree（`node_modules` 齐备，见 `## Commands you will need`）里跑 `pnpm exec vue-tsc --noEmit --incremental false` 应当 exit 0 无输出。
- **反证（mutation，在 `/private/tmp/for-628-green` 上做，每次改完复跑后从 `/tmp/m628-*.bak` 恢复）**：
  1. 把重置按钮加回 `MemorySwitchesTab.vue` 模板（`<div class="grid gap-4">` 包住 `SettingsTabForm` 与 `<button type="button" data-testid="memory-switches-reset">重置记忆</button>`）→ `MemorySwitchesTab.test.ts` `Tests 1 failed | 3 passed (4)`，失败恰是 `draws no 重置记忆 button: the memory page owns resetting`，`AssertionError: expected true to be false // Object.is equality`（`exists()` 断言真的钉住按钮）。
  2. 同一按钮去掉 `data-testid="memory-switches-reset"` 只留文字 `重置记忆` → 仍 `Tests 1 failed | 3 passed (4)`，同一条用例失败，`AssertionError: expected [ '', '当前模型', '当前模型', '重置记忆' ] to not include '重置记忆'`（`❯ MemorySwitchesTab.test.ts:92:74`）——证明 `findAll('button')` 那条文字断言独立于 testid 也在守。
  3. 把 zh `memories.note` 的「但不能删除。」改回「但不能删除；每次保存或删除都会在记忆目录里留下一个版本。」→ `MemoriesView.test.ts` `Tests 1 failed | 9 passed (10)`，失败恰是 `opens on a search toolbar, the table, the pager and the note — no title row`。
  4. 只把 zh 的 `'memories.reset': '重置记忆',` 加回（en 不加）→ `vue-tsc --noEmit --incremental false -p tsconfig.scratch.json` `tsc-exit=2`：`src/locales/index.ts(2847,7): error TS2741: Property '"memories.reset"' is missing in type '{ … }' but required in type 'Record<…>'` —— 证明 zh/en 必须成对删（块 8 与块 10 缺一即红），`en: Record<keyof typeof zh, string>` 是硬约束。
  恢复后复跑：两文件 `Test Files 2 passed (2)`、`Tests 14 passed (14)`；`vue-tsc -p tsconfig.scratch.json` `tsc-exit=0`、日志 0 行。
- **测试片段三问自检**：
  1. helper 签名实读：`mountSettingsTab({ tab, component, models? })`（`frontend/src/components/settings/form/settingsTestHost.ts`）用真 `useSettingsForm()` + `onMounted(() => void form.load())` 建宿主，`setTimeout 0` 后 `nextTick`；`MemorySwitchesTab.test.ts` 的 `mountTab()` 再 `await flushPromises()`。既有 `beforeEach` 已 `vi.spyOn(forebrainApi, 'settings')`/`saveSettings` mock 了 `load` 与保存，所以 `[data-group="ms"]` 等分组会真的渲染出来（新用例末尾的正向断言靠的就是它）；`forebrainApi.resetMemories` 的签名实读为 `resetMemories(body?: { scope?: …; projectId?: string })`（`frontend/src/lib/api.ts:4151`），`mockResolvedValue({ ok: true })` 与原来 `beforeEach` 的写法一致，`vi.spyOn` 在 `afterEach` 的 `vi.restoreAllMocks()` 里会被还原。
  2. 触发前置：新用例走真实挂载路径（`mountSettingsTab` → `useSettingsForm().load()` → `SettingsTabForm` 渲染 schema 组），不绕开组件；断言全在渲染出的 DOM（`wrapper.find('[data-testid="memory-switches-reset"]')`、`wrapper.findAll('button').map(b => b.text())`、`[data-group="ms"] [data-switch="features.memories"]`）与 spy 调用次数上，不断言样式类、不断言内部实现；`MemoriesView.test.ts` 那条只改期望串，不改挂载与前置 spy（`memoryFilesPage`/`memoryFileRead` 都由既有 `beforeEach` 给），note 文本来自真 `t('memories.note')`。
  3. mount/stub 默认值不顶掉被测对象：`MemorySwitchesTab.test.ts` 只 mock `forebrainApi.settings`/`saveSettings`（既有）与新用例自己的 `resetMemories` spy，`MemorySwitchesTab` 本身是真组件（宿主里以 `UnderTest` 渲染，不 stub），`setLocale('zh')` 沿用既有 `beforeEach`；`MemoriesView.test.ts` 沿用 `mount(MemoriesView, { global: { directives: { tip }, stubs: { teleport: InlineTeleport } } })` 与 `beforeAll(() => setLocale('zh'))`——`InlineTeleport` 只换 Teleport 的渲染位置、不影响 `p.forebrain-list-note` 的文本。
- **未跑/无法在此环境跑**：真实浏览器/真机端到端（“设置 → 记忆 tab 上看不到重置按钮”由组件树断言 + 按钮文字断言覆盖，未起 Vite 服务截图）；全仓 `pnpm test` 与 `frontend/src/views` 整目录回归（只跑了本计划两文件 + `src/components/settings` 整目录 21 文件 / 128 用例）；`git status --porcelain` / `git diff --name-only`（`mktree.py` 建的 scratch 树没有 `.git`，这些门留给执行器在 worktree 实跑）；真实 worktree 完整 `node_modules` 下的 `vue-tsc`（scratch 树 381 条环境错 0 条落在 4 个文件，临时 tsconfig exit 0 / 0 条）；`scripts/check-commit-message.sh`（未提交，留给执行器）；Windows 真机（纯前端组件与字面量，无平台分支）。

（后续冷读评审记录由 reviewer/advisor 追加）

### 第 1 轮独立冷读评审（VERDICT: APPROVE）

- **独立评审员（未参与起草）**：`VERDICT: APPROVE`，无 BLOCKER/MAJOR。实跑：10 块（块 1–4 测试、5–6 `MemorySwitchesTab.vue`、7–10 `locales/index.ts`）目标 ⊆ 4 In scope；红 `--upto-block 4` exit=1 `Test Files 2 failed (2)`、`Tests 2 failed | 12 passed (14)`（`MemorySwitchesTab > draws no 重置记忆 button… expected true to be false`；`MemoriesView > opens on a search toolbar…` note 不等）；中间态 `--upto-block 6`：`MemorySwitchesTab` 4 passed、`MemoriesView` 1 failed | 9 passed；绿全量 10 块 `Tests 14 passed (14)`、FAIL=0；相邻回归 `src/components/settings` `21 files / 128 passed`（另加 `SettingsView.test.ts` 6 passed）；scratch `vue-tsc` 381 条环境错 0 条落 4 文件、临时 tsconfig exit 0/0 行；zh/en key 集合 2785/2785 相等；Done grep 全中。
- **mutation 3 组**：加回带 testid 重置按钮 → `1 failed | 3 passed (4)`；去 testid 只留文字 `重置记忆` → 同红（`to not include '重置记忆'`）；恢复 zh 旧版本文案 → `MemoriesView` `1 failed | 9 passed (10)`。
- **残留核对**：`memories.reset'`/`resetConfirm` 在 `frontend/src` 与 `editors/vscode/webview/src` 均 0；`memories.resetDone` 保留（MemoriesView/ProjectMemory/VS Code 三处使用）；`forebrainApi.resetMemories()` 零参调用为 0；`pkg/memory/files.go` 无 version 概念（Write 原子 rename 覆盖、Delete 直接 os.Remove），F47「不实文案」成立；后端未触碰。
- **评审新增 MINOR（CR628-01..05，文档级，已全部修净）**：① CR628-01 F38 的"数据丢失"证据更正为真实链路：零参 `scope=session` + 无 `session_id` → 网关 400 并把原始报错显示在 tab 内；确认框承诺"全部"与请求不符（Why this matters / Root cause #4/#5 同步改）；② CR628-02 Commands 表红/绿态日志分清（红态读 Step 1 的 `/tmp/plan628-red.log` 标签 `exit=`，绿态读 `/tmp/plan628-test.log` 标签 `vitest-exit=`）；③ CR628-03 Git workflow 删二选一，固定一条逻辑提交；④ CR628-04 VS Code webview 实为经 `@` alias 共享同一 `frontend/src/locales`（但无待删 key 引用）→ 两处理由改写；⑤ CR628-05 Drift/Planned at 更新：Excerpt 修复已随 `d8c3e842` 落 dev，612/621 仍未在 dev（缺则 STOP 2）。
- **评审轮次**：full round = 1（首次冷读直接 APPROVE），无需闭环轮；5 条文档级 MINOR 已随收口编辑修净（不改任何回放块、不改红/绿数字）。未跑项：真 worktree 完整 node_modules 的 `vue-tsc`（临时 tsconfig exit 0 等价验证）、起网关实跑零参 POST 400（源码链核实）、Playwright e2e（读码确认只比 group 标题/row 名，不含 memory 场景）。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。三文件 `vitest` 58 passed、`src/components/settings` 整目录 21 文件 128 passed、`vue-tsc` exit 0 且日志 0 字节；grep 门全中（开关页 23 行、重置相关符号 0、`Button|forebrainApi|useI18n|notice` 0、`<SettingsTabForm … />` 1；测试 4/10、`memory-switches-reset` 1、`vi.spyOn(...,'resetMemories')` 1、「重置记忆」2；locale 两条版本承诺 0、`memories.reset` / `resetConfirm` 键 0 且引用 0、`resetDone` 保留 2）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-628-switches-reset-copy`，提交 `e75c8632`（`fix(memory): drop the reset button from the memory switches tab and the version promise in the note`）。
- **收口**：ff-only 落 dev `e75c8632`（未 push）；worktree/分支已删。
- **判据裁决**：`grep -rn "forebrainApi.resetMemories()"` 得 1（`api.test.ts:916`，610 已合入的「零参被客户端拒绝」用例）而非 0；reviewer 用 `git grep` 对比基线与 HEAD 的生产路径确认删除前唯一生产调用点是 `MemorySwitchesTab.vue`、删除后生产调用点为 0 → 判据实质成立。
