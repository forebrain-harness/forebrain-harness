# Plan 622: VS Code 记忆设置页弹窗补 fhs 作用域并去掉硬编码全角逗号（F40/F45）

- **Generated and delivered by**: qkey/deepseek-flash@max
- **Review rounds**: 1
- **Last review conclusion**: APPROVE (第 1 轮冷读 APPROVE；CR622-01/02 focused 复核 CLOSED)

> **Executor instructions**: 按 Step 0 → Step 4 顺序执行，每步先跑该步的 Verify 命令并确认预期结果（红态/绿态/计数）再进下一步。Step 1 只改测试文件、必须先红；Step 2、Step 3 才改生产代码；Step 4 只读核对。任一 STOP 条件触发就立刻停止并把命令原文与输出贴进报告，不要自行发挥、不要「顺手」改别的样式或结构。本计划文件与 `plans/README.md` 由 reviewer 维护，不要改。

> **Drift check (run first)**: 先跑 `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts editors/vscode/webview/src/components/settings/settings.css`（`7d193fea` 的干净 worktree 应为空；Step 1 后只列测试文件，Step 2 起列 `.vue`，Step 3 起三个文件都在）。再对照下面 `Current state` 的逐段摘录核对：① `MemoriesSettingsPage.vue` 模板里 `<div data-testid="memories-editor">` 恰好 1 处且**不带** `class`、三个 `<div class="fh-dialog-acts">` 恰好 3 处且都**不带** `fhs`、`{{ t('memories.updatedAtLabel', …) }}，{{ sizeLabel(row.sizeBytes) }}` 恰好 1 行（模板里就此一处全角逗号）、`class="fhs inline"` 恰好 2 处（New note 与 reset 弹窗正文）、编辑器弹窗 `#title` 槽里 `<span class="mono">{{ editing?.path }}</span>` 恰好 1 处（整文件唯一一处 `mono`）；② `settings.css` 里 `.fhs .mrow-sub,` + `.fhs .mrow-cred {` 两行紧邻且无 `.mrow-meta`，`.fhs .mono {` 恰好 1 处（`:818`）；③ `MemoriesSettingsPage.test.ts` 里 `it(` 恰好 21 个（538 行；614 修订后由 19 增到 21）、`mountPage` 带 `stubs: { teleport: InlineTeleport }`、无 `mountPortalled`。本计划 **Depends on** `plans/614-vscode-memories-settings-state-guards.md`：614 已合入的痕迹（`function resetEditor`、`let userPickedScope`、`data-testid="memories-reset-error"` 各 1 处、测试 21 例）属于预期，不必也不得回退。行号随后续改动只作参考；**只有内容摘录对不上才触发 STOP 1**。

## Status

- **Priority**: P1
- **Effort**: S
- **Risk**: LOW（只改 VS Code webview 一个设置页的模板 class、一行 meta 结构与一个 CSS 规则；无状态、无请求、无存储结构变更，回归面是同一页的 21 个既有用例）
- **Depends on**: `plans/614-vscode-memories-settings-state-guards.md`（Wave 1，改同一组文件；本计划的 Find 锚点与 `Current state` 都是 614 合入**之后**的内容）
- **Category**: bug
- **Planned at**: commit `7d193fea`（dev，2026-12-28；基线树含 614 前置补丁与主树未提交的 Excerpt 修复）

## Owner decisions

1. **F40 的最小修法（定死，不留二选一）**：给 `MemoriesSettingsPage.vue` 里弹窗自带的元素补 **`fhs inline`** 两个类 —— ① 编辑器正文容器 `<div data-testid="memories-editor">` 改成 `<div class="fhs inline" data-testid="memories-editor">`；② 三个 `#footer` 里的 `<div class="fh-dialog-acts">` 全部改成 `<div class="fhs inline fh-dialog-acts">`（编辑器 / New note / reset 三个弹窗各一处）；③ 编辑器弹窗 `#title` 槽的路径 span（`:119`）外面包一层 `<span class="fhs inline">`，即 `<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>`。这跟同级 `AccountSettingsPage.vue` 的既有写法一致（该文件 `:71` 的 `<div class="fhs inline">` 与 `:76` 的 `<div class="fhs inline fh-dialog-acts">`），**`inline` 不能省**：`.fhs` 单独用会把 `display:flex; flex-direction:column; height:100%; background: var(--vscode-editor-background)` 带进弹窗（`settings.css:13-23`），而 `.fhs.inline`（`settings.css:26-31`）才是给弹窗用的框。**③ 为什么包一层而不是把两个类写在同一个 span 上**：`.fhs .mono`（`settings.css:818-821`）是后代选择器，元素不可能自己是自己的祖先 —— `<span class="fhs inline mono">` 里的 `.mono` 匹配不到这条规则（`el.matches('.fhs .mono')` 为 `false`），路径仍落在 `.fhs` 的界面字体上；包一层 `<span class="fhs inline">` 让内层 `.mono` 成为 `.fhs` 的后代，既有的 `.fhs .mono` 规则照常生效，`settings.css` 一个字都不用动。
2. **不改弹窗结构与外观（定死）**：不重排弹窗、不改 `ForebrainModal`、不加圆角/阴影/新 token、不动 `settings.css` 里既有的 `.forebrain-modal*` 规则、不动 `MemoriesSettingsPage.vue` 的弹窗顺序与槽位。本计划只做「补作用域类 + 拆 meta 结构」两件事。
3. **F45 的最小修法（定死）**：文件行 meta 从「一个 span 里写死全角逗号」改成**两个 span 由布局分隔** —— 外层新增 `<span class="mrow-meta">`，里面两个 `<span class="mrow-sub">`（一个只放 `t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) })`，一个只放 `sizeLabel(row.sizeBytes)`），`settings.css` 新增 `.fhs .mrow-meta` 用 `display: flex; gap: 6px` 分隔。**模板里不得再出现任何语言的标点字符**（`，` `,` `、` `；` 这些都不要），也不得用 CSS `content` 塞标点。
4. **测试必须用真实 Teleport 覆盖 F40，并把「真的挂载到弹窗外」这件事本身钉住（定死）**：既有 21 个用例一律靠 `stubs: { teleport: InlineTeleport }` 把弹窗渲染在原处（`MemoriesSettingsPage.test.ts:57`），而 `InlineTeleport`（`frontend/src/test-utils/portal.ts`）就是把子节点原地渲染的桩 —— 这正是缺陷长期看不见的原因。新增一个 `mountPortalled` 挂载助手（**不** stub teleport），用 `document.body.querySelector` 断言弹窗自带元素自己带 `fhs` 与 `inline`，并覆盖三个弹窗的正文、标题与 footer。**同一用例里还必须有一条钉住挂载方式的断言**：`expect(portalled('memories-editor').parentElement?.closest('.fhs'), 'the dialog leaves the page scope').toBeNull()` —— 真实 Teleport 下弹窗祖先链上没有 `.fhs`（为 null），一旦有人把 `stubs: { teleport: InlineTeleport }` 加回 `mountPortalled`，页面根的 `<div class="fhs">` 会替它答话，这条断言立刻红（否则 `classList.contains('fhs')` 一类的断言在 stub 下会假绿）。既有 21 个用例的挂载方式保持不变（不顺手改它们的 stub）。

## Why this matters

VS Code 侧边栏打开「记忆」设置页后，点任意一个弹窗（看/改一个记忆文件、新建笔记、重置全部），由于弹窗被 Teleport 到 `document.body`、跑到了页面唯一那个 `.fhs` 之外，整个 `settings.css` 对它一条都不生效：编辑框退化成浏览器默认的裸 textarea（没有宽度、没有 VS Code 输入框底色），按钮变回系统灰按钮，footer 丢掉 `display:flex; justify-content:flex-end` 左对齐，`field`/`flabel`/`ferr` 的排版一起没了。与此同时，文件行的「更新于 …，1.5 KB」把中文全角逗号写死在模板里，英文界面读出来是 `Updated 2026-01-01 08:00，1.5 KB` 这种半英半中的标点，任何 locale 都改不掉。两处修完，弹窗在真实 VS Code webview 里第一次拥有该页面的控件样式，行 meta 的两个部分由布局分隔、两种语言都干净。

## Root cause and evidence

### F40：弹窗被 Teleport 出页面，`.fhs` 作用域够不到

1. **触发**：在 VS Code 设置面板的「记忆」页点任意一行（`data-testid="memories-open-<path>"`）、`memories-new-note` 或 `memories-reset-all`，任一弹窗打开。
2. **中间函数/结构**：整个设置页只有**一处** `.fhs` 祖先 —— `MemoriesSettingsPage.vue:7` 的 `<div class="fhs" data-testid="memories-settings-page">`，页面自己所有元素都在它里面。三个弹窗都是 `ForebrainModal`（`:117` 编辑器、`:169` New note、`:200` reset）：`ForebrainModal.vue:10` 的 `DialogContent` → `ai-elements-vue/packages/shadcn-vue/components/ui/dialog/DialogContent.vue:25-45` 把它整个包在 `<DialogPortal>` 里 → reka-ui 的 portal 就是 `Teleport to="body"`。于是弹窗的 DOM 节点落在 `document.body` 末尾，与 `.fhs` 盒无祖先关系。（`ForebrainModal.vue:6-8` 的遮罩也是同一个 portal。）
3. **样式表的作用域**：`settings.css` 开头明写「Every rule is nested under `.fhs`」（`:9-11`），实际每条规则的左端都是 `.fhs`：`.fhs .btn`（`:189`）、`.fhs .fh-dialog-acts`（`:235`，`display:flex; gap:6px; justify-content:flex-end; width:100%`）、`.fhs .field`（`:600`）、`.fhs .flabel`（`:607`）、`.fhs .input`（`:623`，`width:100%`）、`.fhs textarea.input`（`:646`）、`.fhs .mono`（`:818-821`，路径的等宽字体）。弹窗里这些选择器一个都匹配不到。
4. **症状**：`memories-editor` 容器与三个 `fh-dialog-acts` 都没有 `.fhs` 祖先 → 编辑 textarea 无宽度/无输入框底色（裸盒）、三个底部按钮行不是 flex 也不右对齐、按钮是浏览器默认外观。同文件里另外两处弹窗正文是**写了** `class="fhs inline"` 的（New note `:170`、reset `:201`），所以这两个弹窗的正文有样式、而 footer 与编辑器正文没有 —— 这正好证明「补 `fhs inline`」是该项目自己的惯例修法（`AccountSettingsPage.vue:76` 连 footer 一起写 `fhs inline fh-dialog-acts`）。
5. **同根因的第五处：编辑器弹窗 `#title` 槽的路径 span**（冷读评审 CR622-01 探针实测）：`:118-120` 的 `<template #title><span class="mono">{{ editing?.path }}</span></template>` 是弹窗自带元素里唯一**没有**被前四处覆盖的那一个 —— 它同样被 Teleport 出页面，`.fhs .mono`（`:818-821`，与 `:119` 的 `class="mono"` 由同一个提交 `a39700d7` 引入）匹配不到，标题里的路径只能继承 `.forebrain-modal-title`（`frontend/src/assets/main.css:2010-2015`）的界面字体。评审用真实 Teleport 探针实测：body 与 footer 都补上了 `fhs inline` 之后，这一次 `document.querySelector('.forebrain-modal-title .mono').closest('.fhs')` 仍为 `NULL`。**并且 `.fhs .mono` 是后代选择器**：把 `fhs` 与 `mono` 写在同一个 span 上，`el.matches('.fhs .mono')` 仍为 `false`（元素不是自己的祖先），所以在 `:119` 外面包一层 `<span class="fhs inline">` 才是让既有 `.fhs .mono` 规则命中的最小修法（不改 `settings.css`）。
6. **为什么既有测试不红**：`MemoriesSettingsPage.test.ts:53-62` 的 `mountPage` 传 `global: { stubs: { teleport: InlineTeleport } }`（`:57`），而 `InlineTeleport`（`frontend/src/test-utils/portal.ts`）的整个目的就是「renders its children in place」；stub 之后弹窗 DOM 仍挂在 `<div class="fhs">` 里面，`closest('.fhs')` 永远非空，缺陷在测试里被完全掩盖。**更深一层（冷读评审 CR622-02）**：如果新增用例不钉住「弹窗真的离开了页面作用域」，那么把 `stubs: { teleport: InlineTeleport }` 加回 `mountPortalled` 之后，页面的 `<div class="fhs">` 仍会让 `classList.contains('fhs')` 通过，测试退化成假绿 —— 因此用例里必须有一条 `closest('.fhs')` 为 `null` 的断言把挂载方式本身钉死。
7. **复现（红态实跑，见评审记录）**：新增用例 `scopes what a portalled dialog paints, inline, because the page scope never reaches it` 用真实 Teleport 挂载后打开编辑器弹窗，在 `expect(node.classList.contains('fhs'), 'the editor body carries .fhs').toBe(true)` 上失败 —— 输出 `AssertionError: the editor body carries .fhs: expected false to be true // Object.is equality`。这是 DOM 类名缺失，不是编译或导入错误。
8. **排除的其它解释**：不是 `settings.css` 没被引入（`MemoriesSettingsPage.vue:238` `import './settings.css'`，页面自己的行/按钮有样式）；不是 `.fhs.inline` 规则不存在（`settings.css:26-31` 就在那里，另两个弹窗正文已经在用）；不是弹窗内元素自己的 class 写错（`fh-dialog-acts`、`field`、`flabel`、`input` 与 `settings.css` 里的选择器逐字一致，缺的只是 `.fhs` 祖先）。

### F45：行 meta 在模板里硬编码中文全角逗号

1. **触发**：任何有记忆文件的行被渲染（任意 locale）。
2. **中间函数**：`MemoriesSettingsPage.vue:90` 一行里拼了三段 —— `t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) })`、字面量 `，`、`sizeLabel(row.sizeBytes)`。`memories.updatedAtLabel` 是 `'更新于 {time}'`（zh，`frontend/src/locales/index.ts:2529`）/ `'Updated {time}'`（en，`:5351`）；`sizeLabel`（`MemoriesSettingsPage.vue:333-336`）读 `memories.sizeB` `'{n} B'` / `memories.sizeKb` `'{n} KB'`（`:2557-2558` / `:5379-5380`）。
3. **症状**：英文界面读出来是 `Updated 2026-01-01 08:00，1.5 KB`（全角逗号是中文字符，且不属于任何一条 locale 文案）；整个 meta 只有一个 `.mrow-sub`，两个语义部分既不能被布局分隔、也不能单独截断。`grep -c '}}，{{' MemoriesSettingsPage.vue` = `1` 就是这处硬编码的直接证据。
4. **复现（红态实跑，见评审记录）**：新增用例 `draws a row's time and size as two parts, with no punctuation of its own, in either language` 先在 `expect(wrapper.find('[data-testid="memories-row"] .mrow-meta').exists(), 'one meta line per row').toBe(true)` 上失败 —— 输出 `AssertionError: one meta line per row: expected false to be true // Object.is equality`（基线没有 `.mrow-meta`，meta 是单 span）。
5. **排除的其它解释**：不是 locale 文案里带逗号（四条相关文案逐字读过，都不含标点）；不是 `formatDateTime`（`frontend/src/lib/time.ts:8-16`）返回带逗号（它输出 `YYYY-MM-DD HH:mm`）。

## Current state

三个文件都在 614 合入后的基线树上实读。行号为基线路号，只作参考。

### `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`（547 行）

页面根是唯一带 `.fhs` 的元素，三个弹窗都是 `ForebrainModal`：

```vue
  <div class="fhs" data-testid="memories-settings-page">
```

行 meta（`:89-91`，全角逗号就是这一行）：

```vue
              <span v-if="row.preview" class="mrow-sub">{{ row.preview }}</span>
              <span class="mrow-sub">{{ t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) }) }}，{{ sizeLabel(row.sizeBytes) }}</span>
            </button>
```

编辑器弹窗的标题槽（`:118-120`，整文件唯一一处 `mono`；`.fhs .mono` 因此匹配不到）、正文容器（`:121`，无 class）与它的 footer（`:136-138`，无 `fhs`）：

```vue
        <template #title>
          <span class="mono">{{ editing?.path }}</span>
        </template>
```

```vue
        <div data-testid="memories-editor">
          <p v-if="editing?.core" class="fhint">{{ t('memories.coreFileHint') }}</p>
```

```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button
              v-if="editing?.core"
```

New note 弹窗：正文**已有** `fhs inline`（`:170`），footer 没有（`:182`）：

```vue
        <div class="fhs inline" data-testid="memories-new-note-dialog">
```

```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button type="button" class="btn" data-testid="new-note-cancel" @click="closeNewNote">{{ t('common.cancel') }}</button>
```

reset 弹窗：正文**已有** `fhs inline`（`:201`），footer 没有（`:206`）：

```vue
        <div class="fhs inline" data-testid="memories-reset-dialog">
```

```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button ref="resetCancelRef" type="button" class="btn" data-testid="memories-reset-cancel" @click="resetOpen = false">
```

`sizeLabel`（`:333-336`）：

```ts
function sizeLabel(bytes: number): string {
  if (bytes < 1024) return t('memories.sizeB', { n: bytes })
  return t('memories.sizeKb', { n: Math.round((bytes / 1024) * 10) / 10 })
}
```

614 合入后的预期状态（只作为前置痕迹核对，本计划不改这些）：脚本里 `let userPickedScope = false`、`function resetEditor(): void {`、`const resetError = ref('')`、`watch(scopeContext, …)` 各 1 处；reset 弹窗正文里有 `<p v-if="resetError" class="ferr" data-testid="memories-reset-error">{{ resetError }}</p>`；测试文件 `it(` 共 21 个。**614 已在 Out of scope 里把本计划负责的四处点名留给 622**（`MemoriesSettingsPage.vue` 的 `:90` meta、`:121` 的 `memories-editor`、三个 `fh-dialog-acts` footer），所以看到它们仍是老样子是正常的、也是本计划的开工前提。

### `editors/vscode/webview/src/components/settings/settings.css`（834 行）

作用域规则（`:9-31`）—— `.fhs` 是整张表的限定祖先，`.fhs.inline` 是给弹窗用的框：

```css
 * Every rule is nested under `.fhs` (forebrain settings): the sheet lands in
 * the same bundle as the conversation, whose own classes (`btn`, `tag`, …) this
 * page must never reach.
 */
.fhs {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--vscode-editor-background, #1e1e1e);
  color: var(--vscode-foreground, #cccccc);
  font-family: var(--vscode-font-family, -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif);
  font-size: 13px;
  line-height: 1.6;
}
/* A dialog's body borrows this sheet's words and buttons without the page's
   frame: no height, no background, no column. */
.fhs.inline {
  display: block;
  height: auto;
  min-height: 0;
  background: transparent;
}
```

弹窗控件依赖的两条（`:189-201`、`:235-240`）：

```css
.fhs .btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 10px;
  background: transparent;
  color: var(--vscode-foreground, #cccccc);
  border: 1px solid var(--vscode-input-border, #3c3c3c);
  border-radius: 2px;
  font-size: 12.5px;
  white-space: nowrap;
}
```

```css
.fhs .fh-dialog-acts {
  display: flex;
  gap: 6px;
  justify-content: flex-end;
  width: 100%;
}
```

本计划 Step 3 的 CSS 锚点（`:309-316`，`.mrow-meta` 尚不存在）：

```css
.fhs .mrow-sub,
.fhs .mrow-cred {
  font-size: 11.5px;
  color: var(--vscode-descriptionForeground, #9d9d9d);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
```

路径等宽字体的规则（`:817-822`，**后代选择器** —— 它要求 `.mono` 元素有一个 `.fhs` 祖先，所以编辑器弹窗 `#title` 槽的 `<span class="mono">` 只有被 `.fhs` 盒子包住才命中，这也是本计划在 `:119` 外包一层 `<span class="fhs inline">` 而不动这条规则的原因）：

```css
/* A path, spelled in the editor's own monospace. */
.fhs .mono {
  font-family: var(--vscode-editor-font-family, ui-monospace, SFMono-Regular, Menlo, monospace);
  font-size: 12px;
}
```

### `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`（538 行，21 个用例；614 修订后由 480 行 19 例增至此处）

挂载助手（`:53-64`）—— 弹窗被 `InlineTeleport` 渲染在原处，这就是缺陷看不见的原因：

```ts
async function mountPage(overrides: Record<string, unknown> = {}): Promise<VueWrapper> {
  const wrapper = mount(MemoriesSettingsPage, {
    props: { projectId: 'p1', hasProjectScope: true, ...overrides },
    attachTo: document.body,
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
```

describe 末尾（`:530-538`，最后一条用例 `empties a core file in the library it was opened from when the target moves before the retry` 的收尾 + describe 的 `})`，Step 1 的第二个 Find 锚点；**不要**锚在 `记忆已重置。` 那条用例上，它在修订后的 21 例文件里已是中间位置）：

```ts
    await wrapper.get('[data-testid="memories-editor-clear"]').trigger('click')
    await flushPromises()
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', 'MEMORY.md', '', 'prj_A')
  })
})
```

测试里用到的既有 helper / 夹具（签名实读，本计划全部沿用、不新增 import）：

- `at = 1760000000`（`:21`）、`file(overrides: Partial<MemoryFileRecord> = {}): MemoryFileRecord`（`:23-33`，默认 `path: 'extensions/ad_hoc/notes/2026-01-01T00-00-00-habit.md'`、`sizeBytes: 24`、`updatedAt: at + 3600`、`preview: 'prefers short answers'`）；
- `library()`（`:36-38`）造 120 行；`pageMock({ rows?, total? } = {})`（`:40-51`）spy `forebrainApi.memoryFilesPage`；
- `mountPage`（`:53-62`）自动 `attachTo: document.body`、`mounted.push(wrapper)`；`afterEach`（`:73-78`）统一 unmount + `document.body.innerHTML = ''` + `vi.restoreAllMocks()`；
- `describe` 的 `beforeAll(() => setLocale('zh'))`（`:67`）；import 里已有 `mount`、`flushPromises`、`type VueWrapper`、`nextTick`、`vi`、`forebrainApi`、`setLocale`、`tip`、`InlineTeleport`。
- 既有断言写法参照：`resets the scope it names, and hands the focus to Cancel first`（`:222-242`，用 `wrapper.get(...)` 找弹窗内元素）、`opens a note in the editor, saves only once it differs, and deletes it`（`:143-172`，`memoryFileRead` 的 mock 返回值形如 `{ path, content, core }`）。

### 项目约定

- 前端/VS Code webview 单测是 `vitest` + `@vue/test-utils`；**不要**写 `pnpm test -- <file>`（仓库 `pnpm test` 不过滤单文件），一律 `cd editors/vscode/webview && pnpm exec vitest run <相对 webview 的路径>`。
- 代码风格：2 空格缩进、无分号、单引号、`.vue` 模板按现有多行写法；注释写「为什么」，不写「做了什么」。
- 界面文案：不出现中点 `·`、不暴露内部字段/工具名/JSON、不在模板写死任何语言的标点（本计划的 F45 就是这条）。
- 颜色只能用 `--vscode-*` token（既有用例 `colors through VS Code tokens only…` 会静态扫 `.vue` 里的裸 hex 与 `fb-` 类）；改样式不改 token。
- 提交：Conventional Commits + `git commit -s` + footer `Executed-by:`；永不 push。
- 跨平台：纯 Vue 模板与 CSS，Windows/macOS/Linux 行为一致。

## Commands you will need

执行器在自己的 worktree 根目录下跑；前端命令先 `cd editors/vscode/webview`。本计划不碰 Go 代码，无需 `PKG_CONFIG_PATH`/`CGO_ENABLED`，无需 `pkg/gateway/dist`。

| Purpose | Command | Expected on success |
|---|---|---|
| 漂移检查 | `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts editors/vscode/webview/src/components/settings/settings.css` | 开工时为空；Step 1 后只列 test 文件；Step 2 起列 test 与 `.vue`；Step 3 起三个都在 |
| 焦点测试（整文件，红/绿） | `cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan622-test.log 2>&1; echo "vitest-exit=$?"` | 红态（Step 1 后）：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  2 failed \| 21 passed (23)`；绿态（Step 3 后）：`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  23 passed (23)` |
| 单条用例过滤 | 见下方 fenced 块（`-t '<用例名子串>'`） | Step 2 后：`Tests  1 passed \| 22 skipped (23)`（F40 用例绿，F45 用例仍红） |
| 相邻回归 | `cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan622-reg.log 2>&1; echo "reg-exit=$?"` | `reg-exit=0`、`Test Files  2 passed (2)`、`Tests  54 passed (54)` |
| 全 webview 回归 | `cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run > /tmp/plan622-all.log 2>&1; echo "all-exit=$?"` | `all-exit=0`、`Test Files  14 passed (14)`、`Tests  245 passed (245)` |
| 类型检查 | `cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false; echo "tsc-exit=$?"` | `tsc-exit=0`，无输出（`pnpm typecheck` 是同一个 `vue-tsc --noEmit`） |
| 改动范围 | `git diff --name-only -- editors/vscode/webview/src/components/settings/` | 只有 In scope 的三个文件 |

```bash
# 单条用例过滤（-t 只按用例名子串匹配；NO_COLOR=1 落文本日志再判计数）
cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts \
  -t 'portalled dialog' > /tmp/plan622-f40.log 2>&1; echo "vitest-exit=$?"
grep -E "Test Files|Tests " /tmp/plan622-f40.log

# 整文件 + 计数（重定向 + $? 而不是管道；管道会吞掉 vitest 的退出码）
cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts \
  > /tmp/plan622-test.log 2>&1; rc=$?; echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-test.log
grep -c 'FAIL' /tmp/plan622-test.log || true
```

（**不要**用 `| tee` 抓日志：管道会吞掉 vitest 的退出码；`NO_COLOR=1` 让日志不含 ANSI 转义，后面的 `grep -c`/`grep -qF` 才能按字面匹配；`-t` 只能按用例名子串匹配，不要拿它当计数器。）

## Scope

**In scope**（只许改这三个文件）：

- `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue`：模板五处 class/结构 —— 编辑器弹窗 `#title` 槽的 `<span class="mono">` 外面包一层 `<span class="fhs inline">`（`:119`）；`<div data-testid="memories-editor">` 加 `class="fhs inline"`；三个 `<div class="fh-dialog-acts">` 各加 `fhs inline`；行 meta 拆成 `<span class="mrow-meta">` + 两个 `<span class="mrow-sub">` 并删掉模板里的 `，`。脚本、其它模板行、弹窗顺序与槽位原样不动。
- `editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`：新增 5 个模块级 helper（`mountPortalled` / `portalled` / `footerOf` / `expectScoped` / `pressPortalled`）与 2 个用例（`it(` 由 21 变 23）—— 其中 F40 用例里有三组断言：真实挂载方式的钉子（`closest('.fhs')` 为 `null`）、编辑器正文/标题/footer 与另外两个弹窗正文/footer 的 `fhs inline`、标题路径命中 `.fhs .mono`；不加 import、不改既有 21 个用例（含它们的 `InlineTeleport` stub）。
- `editors/vscode/webview/src/components/settings/settings.css`：只新增 `.fhs .mrow-meta` 一条规则（放在 `.fhs .mrow-sub, .fhs .mrow-cred {` 之前）；其它规则与文件头注释不动。

**Out of scope**（不要碰，哪怕看起来相关）：

- `plans/README.md` 与本计划文件（reviewer 维护）。
- `frontend/src/components/common/ForebrainModal.vue` 与 `ai-elements-vue/packages/shadcn-vue/components/ui/dialog/*`（共享弹窗壳与 portal 行为，不改；本计划只在调用方补作用域类）。
- `frontend/src/test-utils/portal.ts` 的 `InlineTeleport`（共享测试桩，不改；新增用例靠不 stub teleport 来绕开它）。
- `editors/vscode/webview/src/components/settings/AccountSettingsPage.vue`、`ModelRow.vue`、`AccountRow.vue`、`ModelsSettingsPage.vue`、`SettingsWorkbench.vue`、`SettingsPages.vue`、`editors/vscode/webview/src/App.vue`（只读回归；兄弟计划各自负责自己的文件）。
- `frontend/src/locales/index.ts` 与任何文案键：本计划不改文案（`memories.updatedAtLabel` / `sizeB` / `sizeKb` 逐字不动），标点问题靠拆 span 解决。
- `frontend/src/components/memory/MemoryFilesPanel.vue` 及 web 端记忆页（另一个界面，不在本计划；web 端 meta 只有时间、没有逗号）。
- 任何「顺手统一弹窗圆角/间距」「给 `.fh-dialog-acts` 加新布局」「把 21 个既有用例都改成真实 Teleport」「给 `.mrow-meta` 加响应式换行」的扩展。

## Git workflow

- 在派发简报给的工作树（形如 `.worktrees/<name>`）内工作，不要自己创建 worktree、不要 push、不要 merge 到用户分支。
- 一个逻辑提交即可：`git commit -s -m "fix(vscode): keep the memories dialogs and row meta inside the settings sheet"`，正文一句话写根因（弹窗 Teleport 到 body 后 `.fhs` 作用域够不到；行 meta 的逗号写死在模板里）；footer 带 `Executed-by: <你的 UI footer 模型显示名>@<effort>`，必须能通过 `scripts/check-commit-message.sh` 与 `Executed-by` 格式规则。
- 若派发简报要求留工作区不提交，按简报执行。

## Steps

### Step 0: 核实基线与漂移检查（不改代码）

```bash
git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts editors/vscode/webview/src/components/settings/settings.css
T=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue
TT=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
CSS=editors/vscode/webview/src/components/settings/settings.css
grep -cF '<div data-testid="memories-editor">' "$T"
grep -cF '<span class="mono">{{ editing?.path }}</span>' "$T"
grep -cF 'class="fh-dialog-acts"' "$T"
grep -cF 'class="fhs inline"' "$T"
grep -cF 'class="fhs inline fh-dialog-acts"' "$T"
grep -cF '}}，{{' "$T"
grep -cF 'mrow-meta' "$T"
grep -cF 'mrow-meta' "$CSS"
grep -cF '.fhs .mono {' "$CSS"
grep -cF 'mountPortalled' "$TT"
grep -c '^  it(' "$TT"
grep -cF 'function resetEditor' "$T"
grep -cF 'let userPickedScope' "$T"
grep -cF 'memories-reset-error' "$T"
grep -cF 'stubs: { teleport: InlineTeleport }' "$TT"
```

期望（基线实跑，逐条一致）：

- 第一条 `git status`：**无输出**（或只出现你正在工作的这三个文件）。
- `<div data-testid="memories-editor">` = `1`（**不带** class）；
- `<span class="mono">{{ editing?.path }}</span>` = `1`（编辑器弹窗 `#title` 槽，整文件唯一一处 `mono`，当前**没有** `.fhs` 祖先）；
- `class="fh-dialog-acts"` = `3`（无一处带 `fhs`）；
- `class="fhs inline"` = `2`（New note 正文 + reset 正文）；
- `class="fhs inline fh-dialog-acts"` = `0`；
- `}}，{{` = `1`（模板里就此一处全角逗号 meta）；
- `mrow-meta` 在 `.vue` 与 `settings.css` 各 = `0`；
- `.fhs .mono {` 在 `settings.css` = `1`（`:818`，本计划不动它，它要求 `.mono` 有 `.fhs` 祖先）；
- `mountPortalled` 在测试文件 = `0`；
- 测试文件 `^  it(` = `21`（修订后 21 例；若这里数到 19，说明基线树是 614 修订前的旧树，按 STOP 2 停下报告）；
- 614 前置痕迹：`function resetEditor` = `1`、`let userPickedScope` = `1`、`memories-reset-error` = `1`、`stubs: { teleport: InlineTeleport }` = `1`。

任一计数/内容不符（尤其 614 的四个前置符号缺一个，或 `<div data-testid="memories-editor">` 已经带了 class）→ **STOP 1**（若是 614 痕迹缺失 → **STOP 2**）。

### Step 1: 新增回归测试（此步不改生产代码，必须先红）

两个测试 EDIT 块：块 1 在 `mountPage` 之后、`const wait` 之前插 5 个模块级 helper；块 2 在 describe 末尾（最后一条用例 `empties a core file in the library it was opened from when the target moves before the retry` 之后、describe 的 `})` 之前）追加 2 个用例。本步结束后**累计补丁块数 = 2**（`replay.py --upto-block 2` 到达红态，`K_red = 2`）。

块 1 —— 挂载/查找助手（`mountPortalled` **不** stub teleport，弹窗因此真实落到 `document.body`）：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts -->
Find:
```ts
const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
```
Replace:
```ts
/**
 * The same page with the real Teleport in place: a dialog's body is portalled
 * into the document, away from the page's own `.fhs`, which is the only way to
 * see whether the dialog's markup carries the scope itself.
 */
function mountPortalled(overrides: Record<string, unknown> = {}): VueWrapper {
  const wrapper = mount(MemoriesSettingsPage, {
    props: { projectId: 'p1', hasProjectScope: true, ...overrides },
    attachTo: document.body,
    global: { directives: { tip } },
  })
  mounted.push(wrapper)
  return wrapper
}

/** An element a dialog painted into the document, wherever it landed. */
function portalled(testid: string): Element {
  const found = document.body.querySelector(`[data-testid="${testid}"]`)
  expect(found, `no [data-testid="${testid}"] in the document`).not.toBeNull()
  return found as Element
}

/** The footer row one of a dialog's buttons sits in. */
function footerOf(testid: string): Element {
  const row = portalled(testid).closest('.fh-dialog-acts')
  expect(row, `no footer row around [data-testid="${testid}"]`).not.toBeNull()
  return row as Element
}

/** The settings sheet's rules all hang off `.fhs`, and a dialog's own frame is
 *  the inline one: the page's height and background belong to the page. */
function expectScoped(node: Element, what: string): void {
  expect(node.classList.contains('fhs'), `${what} carries .fhs`).toBe(true)
  expect(node.classList.contains('inline'), `${what} carries the inline frame`).toBe(true)
}

/** Press a button that lives in the document, outside the mounted wrapper. */
async function pressPortalled(testid: string): Promise<void> {
  const button = document.body.querySelector(`[data-testid="${testid}"]`) as HTMLElement | null
  expect(button, `no [data-testid="${testid}"] to press`).not.toBeNull()
  button!.click()
  await flushPromises()
}

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
```

块 2 —— 两个用例（F40 真实 Teleport 作用域；F45 中英文两段式 meta）。`Find` 锚在**修订后 21 用例测试文件 describe 块的末尾**（最后一条用例 `empties a core file in the library it was opened from when the target moves before the retry` 的收尾三行 + 该用例的 `})` + describe 的 `})`），不在文件中间插入：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts -->
Find:
```ts
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', 'MEMORY.md', '', 'prj_A')
  })
})
```
Replace:
```ts
    expect(write).toHaveBeenCalledTimes(2)
    expect(write).toHaveBeenLastCalledWith('project', 'MEMORY.md', '', 'prj_A')
  })

  it('scopes what a portalled dialog paints, inline, because the page scope never reaches it', async () => {
    const core = file({ path: 'MEMORY.md', core: true, preview: '' })
    pageMock({ rows: [core], total: 1 })
    vi.spyOn(forebrainApi, 'memoryFileRead').mockResolvedValue({ path: 'MEMORY.md', content: '# MEMORY\n', core: true })
    const wrapper = mountPortalled()
    await flushPromises()

    // The editor: the title that names the path, the body that draws the
    // textarea and the footer row that draws the buttons are all portalled out
    // of the page, so each one carries the scope itself. Without it the
    // textarea is a bare box, the title loses its monospace, the buttons are
    // the browser's own and the footer row loses its flex right alignment.
    await wrapper.get('[data-testid="memories-open-MEMORY.md"]').trigger('click')
    await flushPromises()
    // This is what makes the rest of the case mean anything: the dialog really
    // is in the document, away from the page's own `.fhs`. Put the Teleport
    // stub back and the page root would answer the scopes below for a dialog
    // that paints unstyled in the app.
    expect(portalled('memories-editor').parentElement?.closest('.fhs'), 'the dialog leaves the page scope').toBeNull()
    expectScoped(portalled('memories-editor'), 'the editor body')
    expectScoped(footerOf('memories-editor-clear'), 'the editor footer')
    // The title slot's path is painted by the same sheet, and the sheet's
    // monospace rule hangs off a `.fhs` ancestor: the span has to sit inside
    // the scope, not merely be named `mono`.
    const titlePath = document.querySelector('.forebrain-modal-title .mono')
    expect(titlePath, 'the editor title names the path').not.toBeNull()
    expect(titlePath?.closest('.fhs'), 'the dialog title sits inside the page scope').not.toBeNull()
    expect(titlePath?.matches('.fhs .mono'), 'the title path keeps the sheet monospace').toBe(true)
    await pressPortalled('memories-editor-cancel')

    // The New note dialog is the same shell.
    await wrapper.get('[data-testid="memories-new-note"]').trigger('click')
    await flushPromises()
    expectScoped(portalled('memories-new-note-dialog'), 'the new note body')
    expectScoped(footerOf('new-note-cancel'), 'the new note footer')
    await pressPortalled('new-note-cancel')

    // And so is the reset dialog.
    await wrapper.get('[data-testid="memories-reset-all"]').trigger('click')
    await flushPromises()
    expectScoped(portalled('memories-reset-dialog'), 'the reset body')
    expectScoped(footerOf('memories-reset-cancel'), 'the reset footer')
    await pressPortalled('memories-reset-cancel')
  })

  it("draws a row's time and size as two parts, with no punctuation of its own, in either language", async () => {
    pageMock({ rows: [file()], total: 1 })
    const wrapper = await mountPage()
    const meta = () => wrapper.get('[data-testid="memories-row"] .mrow-meta')
    const parts = () => meta().findAll('.mrow-sub').map((part) => part.text())

    setLocale('zh')
    await nextTick()
    expect(wrapper.find('[data-testid="memories-row"] .mrow-meta').exists(), 'one meta line per row').toBe(true)
    expect(parts()).toHaveLength(2)
    expect(parts()[0]).toMatch(/^更新于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(parts()[1]).toBe('24 B')
    // The gap between the two is the layout's: no language's punctuation is
    // written into the template, so the English page never reads a 「，」.
    expect(meta().text()).not.toMatch(/[，,、；;]/)

    try {
      setLocale('en')
      await nextTick()
      expect(parts()).toHaveLength(2)
      expect(parts()[0]).toMatch(/^Updated \d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
      expect(parts()[1]).toBe('24 B')
      expect(meta().text()).not.toMatch(/[，,、；;]/)
    } finally {
      setLocale('zh')
    }
  })
})
```

**Verify（必须先红）**:

```bash
set -o pipefail
cd editors/vscode/webview
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan622-red.log 2>&1
rc=$?
echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-red.log
grep -c 'FAIL' /tmp/plan622-red.log || true
if [ "$rc" -ne 1 ]; then echo "STOP: 红态要求 vitest 退出码 1，实得 $rc"; exit 1; fi
if ! grep -qF 'Tests  2 failed | 21 passed (23)' /tmp/plan622-red.log; then echo "STOP: 红态汇总行不是 Tests  2 failed | 21 passed (23)"; exit 1; fi
if ! grep -qF 'the editor body carries .fhs: expected false to be true' /tmp/plan622-red.log; then echo "STOP: 红态里没有 F40 的失败断言原文"; exit 1; fi
if ! grep -qF 'one meta line per row: expected false to be true' /tmp/plan622-red.log; then echo "STOP: 红态里没有 F45 的失败断言原文"; exit 1; fi
echo "RED-OK"
```

期望：末行 `RED-OK`、整段退出码 `0`；`vitest-exit=1`；`Test Files  1 failed (1)`；`Tests  2 failed | 21 passed (23)`；`grep -c 'FAIL'` 为 `2`。两条失败断言原文：

- `scopes what a portalled dialog paints, inline, because the page scope never reaches it` → `AssertionError: the editor body carries .fhs: expected false to be true // Object.is equality`；
- `draws a row's time and size as two parts, with no punctuation of its own, in either language` → `AssertionError: one meta line per row: expected false to be true // Object.is equality`。

都不是编译/导入错误、不是 `no tests to run`（`21 passed` 就是既有 21 例照常跑完的证据）。红态不符 → **STOP 5**。

### Step 2: 给三个弹窗的正文、标题与 footer 补 `fhs inline`（生产修复，4 块）

本步只改 `MemoriesSettingsPage.vue` 的模板 class（块 3 同时给编辑器弹窗 `#title` 槽的路径 span 包一层 `<span class="fhs inline">`，内层 `mono` 原样保留），不改结构、不改样式表。本步结束后**累计补丁块数 = 6**（此时 F40 用例应转绿，F45 用例仍红）。

块 3 —— 编辑器弹窗的标题路径与正文容器（两行紧邻，`:119` 与 `:121` 之间是 `</template>`；标题这一处必须和正文一起落在本步，否则 F40 用例的标题断言要等到 Step 3 才转绿，中间的 `Tests  1 failed | 22 passed (23)` 就变成两条红线）：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
          <span class="mono">{{ editing?.path }}</span>
        </template>
        <div data-testid="memories-editor">
```
Replace:
```vue
          <span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>
        </template>
        <div class="fhs inline" data-testid="memories-editor">
```

块 4 —— 编辑器弹窗 footer：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button
              v-if="editing?.core"
```
Replace:
```vue
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button
              v-if="editing?.core"
```

块 5 —— New note 弹窗 footer：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button type="button" class="btn" data-testid="new-note-cancel" @click="closeNewNote">{{ t('common.cancel') }}</button>
```
Replace:
```vue
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button type="button" class="btn" data-testid="new-note-cancel" @click="closeNewNote">{{ t('common.cancel') }}</button>
```

块 6 —— reset 弹窗 footer：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
        <template #footer>
          <div class="fh-dialog-acts">
            <button ref="resetCancelRef" type="button" class="btn" data-testid="memories-reset-cancel" @click="resetOpen = false">
```
Replace:
```vue
        <template #footer>
          <div class="fhs inline fh-dialog-acts">
            <button ref="resetCancelRef" type="button" class="btn" data-testid="memories-reset-cancel" @click="resetOpen = false">
```

**Verify（F40 用例转绿；F45 用例此时仍红）**:

```bash
set -o pipefail
cd editors/vscode/webview
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts -t 'portalled dialog' \
  > /tmp/plan622-s2-f40.log 2>&1
rc=$?
echo "f40-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-s2-f40.log
if [ "$rc" -ne 0 ]; then echo "STOP: F40 用例未转绿，退出码 $rc"; exit 1; fi
if ! grep -qF 'Tests  1 passed | 22 skipped (23)' /tmp/plan622-s2-f40.log; then echo "STOP: F40 过滤运行不是 1 passed | 22 skipped (23)"; exit 1; fi
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan622-s2.log 2>&1
rc=$?
echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-s2.log
if [ "$rc" -ne 1 ]; then echo "STOP: 本步后应为 1 条仍红（F45），实得退出码 $rc"; exit 1; fi
if ! grep -qF 'Tests  1 failed | 22 passed (23)' /tmp/plan622-s2.log; then echo "STOP: 本步后汇总行不是 Tests  1 failed | 22 passed (23)"; exit 1; fi
if ! grep -qF 'one meta line per row' /tmp/plan622-s2.log; then echo "STOP: 剩下的红线不是 F45 的 meta 断言"; exit 1; fi
echo "STEP2-OK"
```

期望：末行 `STEP2-OK`、整段退出码 `0`；`f40-exit=0` 且 `Tests  1 passed | 22 skipped (23)`；整文件 `vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  1 failed | 22 passed (23)`，剩下那一条红线正是 `one meta line per row`（说明 F40 的四处修复到位、F45 还没修）。不符 → **STOP 5**。

### Step 3: 行 meta 拆成两个 span 并由布局分隔（生产修复，2 块）

块 7 改 `MemoriesSettingsPage.vue` 的 meta 行（删掉模板里的 `，`，拆成外层 `mrow-meta` + 两个 `mrow-sub`），块 8 在 `settings.css` 新增 `.fhs .mrow-meta`。本步结束后**累计补丁块数 = 8**（`K_total = 8`）。

块 7 —— 行 meta：

<!-- EDIT editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue -->
Find:
```vue
              <span class="mrow-sub">{{ t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) }) }}，{{ sizeLabel(row.sizeBytes) }}</span>
```
Replace:
```vue
              <span class="mrow-meta">
                <span class="mrow-sub">{{ t('memories.updatedAtLabel', { time: formatDateTime(row.updatedAt) }) }}</span>
                <span class="mrow-sub">{{ sizeLabel(row.sizeBytes) }}</span>
              </span>
```

块 8 —— `settings.css` 的分隔规则（插在 `.fhs .mrow-sub, .fhs .mrow-cred {` 之前，紧邻它所样式化的元素规则）：

<!-- EDIT editors/vscode/webview/src/components/settings/settings.css -->
Find:
```css
.fhs .mrow-sub,
.fhs .mrow-cred {
```
Replace:
```css
/* A row's updated time and size are two spans side by side, spaced by this gap:
   the punctuation between them belongs to neither language's wording, so the
   template writes none. */
.fhs .mrow-meta {
  display: flex;
  align-items: baseline;
  gap: 6px;
  min-width: 0;
}
.fhs .mrow-sub,
.fhs .mrow-cred {
```

**Verify（绿 + 回归 + 类型检查）**:

```bash
set -o pipefail
cd editors/vscode/webview
NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan622-test.log 2>&1
rc=$?
echo "vitest-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-test.log
grep -c 'FAIL' /tmp/plan622-test.log || true
if [ "$rc" -ne 0 ]; then echo "STOP: 绿态 vitest 退出码不是 0，实得 $rc"; exit 1; fi
if ! grep -qF 'Test Files  1 passed (1)' /tmp/plan622-test.log; then echo "STOP: Test Files 行不是 1 passed (1)"; exit 1; fi
if ! grep -qF 'Tests  23 passed (23)' /tmp/plan622-test.log; then echo "STOP: 绿态汇总行不是 Tests  23 passed (23)"; exit 1; fi
if grep -qF 'FAIL' /tmp/plan622-test.log; then echo "STOP: 绿态日志出现 FAIL"; exit 1; fi
NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan622-reg.log 2>&1
rc=$?
echo "reg-exit=$rc"
grep -E "Test Files|Tests " /tmp/plan622-reg.log
if [ "$rc" -ne 0 ]; then echo "STOP: 回归 vitest 退出码不是 0，实得 $rc"; exit 1; fi
if ! grep -qF 'Tests  54 passed (54)' /tmp/plan622-reg.log; then echo "STOP: 回归汇总行不是 Tests  54 passed (54)"; exit 1; fi
if grep -qF 'FAIL' /tmp/plan622-reg.log; then echo "STOP: 回归日志出现 FAIL"; exit 1; fi
pnpm exec vue-tsc --noEmit --incremental false
rc=$?
echo "tsc-exit=$rc"
if [ "$rc" -ne 0 ]; then echo "STOP: vue-tsc 退出码不是 0（附其输出）"; exit 1; fi
echo "GREEN-OK"
```

期望：末行 `GREEN-OK`、整段退出码 `0`；`vitest-exit=0`、`Test Files  1 passed (1)`、`Tests  23 passed (23)`（21 旧 + 2 新）、`grep -c 'FAIL'` 为 `0`；`reg-exit=0`、`Test Files  2 passed (2)`、`Tests  54 passed (54)`、`FAIL` 为 `0`；`tsc-exit=0` 且无输出。

### Step 4: 收尾核对（只读命令，不改文件）

```bash
set -o pipefail
git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts editors/vscode/webview/src/components/settings/settings.css
git diff --stat -- editors/vscode/webview/src/components/settings/
T=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue
TT=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts
CSS=editors/vscode/webview/src/components/settings/settings.css
[ "$(grep -cF '<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>' "$T")" = "1" ] || { echo "STOP: 编辑器弹窗 #title 的路径 span 没有包上 fhs inline"; exit 1; }
[ "$(grep -cF '<span class="mono">' "$T")" = "1" ] || { echo "STOP: mono span 不是恰好 1 处"; exit 1; }
[ "$(grep -cF 'class="fhs inline mono"' "$T")" = "0" ] || { echo "STOP: fhs 和 mono 写在了同一个元素上，.fhs .mono 匹配不到"; exit 1; }
[ "$(grep -cF 'class="fhs inline" data-testid="memories-editor"' "$T")" = "1" ] || { echo "STOP: memories-editor 未带 fhs inline"; exit 1; }
[ "$(grep -cF 'class="fhs inline fh-dialog-acts"' "$T")" = "3" ] || { echo "STOP: fh-dialog-acts 带 fhs inline 的不是 3 处"; exit 1; }
[ "$(grep -cF 'class="fh-dialog-acts"' "$T")" = "0" ] || { echo "STOP: 还有裸 fh-dialog-acts"; exit 1; }
[ "$(grep -cF 'class="fhs inline"' "$T")" = "4" ] || { echo "STOP: fhs inline 单独成串的不是 4 处（2 旧正文 + 编辑器正文 + 标题槽）"; exit 1; }
[ "$(grep -cF 'fhs inline' "$T")" = "7" ] || { echo "STOP: fhs inline 总计不是 7（2 旧正文 + 1 编辑器正文 + 3 footer + 1 标题槽）"; exit 1; }
[ "$(grep -cF '，{{ sizeLabel(row.sizeBytes) }}' "$T")" = "0" ] || { echo "STOP: 模板里仍有全角逗号 meta"; exit 1; }
[ "$(grep -cF '}}，{{' "$T")" = "0" ] || { echo "STOP: 模板里仍有写死的中文标点"; exit 1; }
[ "$(grep -cF '，' "$T")" = "0" ] || { echo "STOP: MemoriesSettingsPage.vue 里还有全角逗号"; exit 1; }
[ "$(grep -cF 'class="mrow-meta"' "$T")" = "1" ] || { echo "STOP: mrow-meta 不是 1 处"; exit 1; }
[ "$(grep -cF '.fhs .mrow-meta {' "$CSS")" = "1" ] || { echo "STOP: settings.css 缺 .fhs .mrow-meta 规则"; exit 1; }
[ "$(grep -cF '.fhs .mono {' "$CSS")" = "1" ] || { echo "STOP: settings.css 的 .fhs .mono 规则被改动"; exit 1; }
[ "$(grep -cF 'mountPortalled' "$TT")" = "2" ] || { echo "STOP: mountPortalled 助手+调用不是 2 处"; exit 1; }
[ "$(grep -cF "the dialog leaves the page scope" "$TT")" = "1" ] || { echo "STOP: 测试里缺钉住真实 Teleport 挂载方式的断言"; exit 1; }
[ "$(grep -cF "matches('.fhs .mono')" "$TT")" = "1" ] || { echo "STOP: 测试里缺标题路径命中 .fhs .mono 的断言"; exit 1; }
[ "$(grep -c '^  it(' "$TT")" = "23" ] || { echo "STOP: 测试用例数不是 23"; exit 1; }
[ "$(grep -cF 'stubs: { teleport: InlineTeleport }' "$TT")" = "1" ] || { echo "STOP: 既有 mountPage 的 InlineTeleport stub 被改动"; exit 1; }
echo "STEP4-OK"
```

期望：末行 `STEP4-OK`、整段退出码 `0`；`git status` 只列这三个文件（或已提交的干净状态）；`git diff --stat` 只有这三个路径。任何额外文件出现 → **STOP 3**。

## Test plan

新增 2 个用例，都挂在既有的 `describe('MemoriesSettingsPage', …)` 里（`editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts`，`it(` 由 21 变 23），沿用既有夹具 `file()` / `pageMock()` / `mounted` / `afterEach`；参照的现有测试模式是 `resets the scope it names, and hands the focus to Cancel first`（`:222-242`，弹窗内断言）与 `opens a note in the editor, saves only once it differs, and deletes it`（`:143-172`，`memoryFileRead` 的 mock 返回值 `{ path, content, core }`）。

1. `scopes what a portalled dialog paints, inline, because the page scope never reaches it` —— **F40 缺陷回归 + 三弹窗覆盖 + 挂载方式钉子**。用 `mountPortalled()`（**不** stub teleport，与既有 `mountPage` 的唯一差别就在这）挂页，真实 Teleport 把弹窗放进 `document.body`：① 点 `memories-open-MEMORY.md` 打开编辑器弹窗 —— 先钉住挂载方式：`expect(portalled('memories-editor').parentElement?.closest('.fhs'), 'the dialog leaves the page scope').toBeNull()`（真实 Teleport 下弹窗祖先链上没有 `.fhs`；一旦有人把 `stubs: { teleport: InlineTeleport }` 加进 `mountPortalled`，页面根的 `<div class="fhs">` 会替它答话，这条立刻红，下面的 `fhs` 断言就不会再假绿）；再断言 `[data-testid="memories-editor"]` 自己带 `fhs` 与 `inline`，`memories-editor-clear` 按钮所在的 `.fh-dialog-acts` 行也带 `fhs` 与 `inline`；再断言标题槽的路径（`document.querySelector('.forebrain-modal-title .mono')`）存在、`closest('.fhs')` 非 `null`、且 `matches('.fhs .mono')` 为 `true`（后者是「路径真的命中 settings.css:818 的等宽规则」的机器判据：`fhs` 与 `mono` 写在同一个元素上时它是 `false`）；最后 `pressPortalled('memories-editor-cancel')` 关掉；② 点 `memories-new-note`，断言 `memories-new-note-dialog` 与 `new-note-cancel` 的 footer 行同样带两个类，关掉；③ 点 `memories-reset-all`，断言 `memories-reset-dialog` 与 `memories-reset-cancel` 的 footer 行同样带两个类，关掉。**红态**：第一处 `expectScoped` 断言就红（`the editor body carries .fhs: expected false to be true`）—— 挂载方式那一条在红态是通过的（Teleport 本来就真的把弹窗送出去了），红的是作用域断言，正是要证的那件事。**边界**：`inline` 类名被一并钉住，防止有人只加 `fhs` 把页面级 `display:flex; height:100%; background` 带进弹窗；三个弹窗逐一覆盖，防止只修编辑器那一处；标题路径命中的是 `matches('.fhs .mono')` 而不是「有没有 `mono` 这个类名」，防止把 `fhs inline mono` 写在同一个元素上蒙混过关。失败路径：`portalled` / `footerOf` / `pressPortalled` 找不到元素时给出带 testid 的显式断言信息，而不是 `undefined` 上的 TypeError。
2. `draws a row's time and size as two parts, with no punctuation of its own, in either language` —— **F45 缺陷回归 + 双 locale**。用既有 `mountPage()`（stub 版，够用：meta 在页面里）挂页，`pageMock({ rows: [file()], total: 1 })`（`file()` 默认 `sizeBytes: 24`、`updatedAt: at + 3600`）：① zh locale 下断言 `[data-testid="memories-row"] .mrow-meta` 存在、其内 `.mrow-sub` 恰好 2 个、第一个文本匹配 `^更新于 \d{4}-\d{2}-\d{2} \d{2}:\d{2}$`（不写死时区相关的时间），第二个文本恰为 `24 B`，并且**整条 meta 的文本**（`meta().text()`，含两个 span 之间的文本节点）不含 `，` `,` `、` `；` 这四类标点；② `setLocale('en')` 后同一组断言换成 `^Updated …`，两部分与「无标点」再判一遍，`finally` 里恢复 `setLocale('zh')`（避免把 en 泄漏给后面的用例）。**红态**：`one meta line per row: expected false to be true`（基线没有 `.mrow-meta`）。**边界**：标点由整条 meta 文本的正则 `[，,、；;]` 兜住 —— 既挡住把全角逗号换成半角逗号蒙混过关，也挡住「拆了两个 span 但中间仍留一个写死的逗号文本节点」（mutation 实测见评审记录）；`try/finally` 保证 locale 不外泄。**正常路径**：`Updated`/`更新于` 文案本身未被改动（改文案会立刻在这里红）。

回归（只读，不修）：`editors/vscode/webview/src/App.test.ts`（49 例，VS Code 宿主整体）、`src/components/settings/SettingsWorkbench.test.ts`（5 例，另一处宿主）、以及全 webview 套件（14 个文件 245 例，含 `AccountSettingsPage.test.ts`、`ModelsSettingsPage.test.ts` 等共用 `settings.css` 的页面）必须全绿；`vue-tsc --noEmit --incremental false` 通过。未覆及的路径：真实 VS Code webview 里的实际渲染像素（`closest('.fhs')`/类名只能证明样式选择器能命中，不能证明像素）；`settings.css` 里 `.fhs.inline` 与 `.fhs .fh-dialog-acts` 的先后顺序（两条同权重，靠源码顺序后者胜出，靠 `AccountSettingsPage.vue:76` 的既有效果作先例，无 CSS 断言）。

## Done criteria

- [ ] `git status --porcelain -- editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts editors/vscode/webview/src/components/settings/settings.css` 只出现这三个路径（或提交后为空），且 `git diff --name-only -- editors/vscode/webview/src/components/settings/` 只有这三个路径（`git status --porcelain -- frontend/src/components/common/ForebrainModal.vue frontend/src/test-utils/portal.ts frontend/src/locales/index.ts editors/vscode/webview/src/App.vue editors/vscode/webview/src/components/settings/AccountSettingsPage.vue` 为空）。
- [ ] grep 实跑计数（在 worktree 根执行，逐条核对；括号里是起草时在绿态树上实测的值）：
  - `grep -cF '<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>' editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue` = `1`；`grep -cF '<span class="mono">' …MemoriesSettingsPage.vue` = `1`（路径 span 仍在，只是被 `.fhs inline` 包住）；`grep -cF 'class="fhs inline mono"' …MemoriesSettingsPage.vue` = `0`（两个类不能写在同一个元素上，`.fhs .mono` 是后代选择器）
  - `grep -cF 'class="fhs inline" data-testid="memories-editor"' editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue` = `1`
  - `grep -cF 'class="fhs inline fh-dialog-acts"' …MemoriesSettingsPage.vue` = `3`；`grep -cF 'class="fh-dialog-acts"' …MemoriesSettingsPage.vue` = `0`；`grep -cF 'fhs inline' …MemoriesSettingsPage.vue` = `7`（New note 正文、reset 正文、编辑器正文、编辑器标题槽各 1 处 + 三个 footer 各 1 处）；`grep -cF 'class="fhs inline"' …MemoriesSettingsPage.vue` = `4`（上面那四处；footer 写的是 `class="fhs inline fh-dialog-acts"`）
  - `grep -cF '}}，{{' …MemoriesSettingsPage.vue` = `0`；`grep -cF '，{{ sizeLabel(row.sizeBytes) }}' …MemoriesSettingsPage.vue` = `0`；`grep -cF '，' …MemoriesSettingsPage.vue` = `0`（改完这个文件里一个全角逗号都不该有）
  - `grep -cF 'class="mrow-meta"' …MemoriesSettingsPage.vue` = `1`；`grep -cF '<span class="mrow-sub">' …MemoriesSettingsPage.vue` = `2`（meta 的两个部分；preview 那个 span 带 `v-if`，不匹配这个字面串）
  - `grep -cF '.fhs .mrow-meta {' editors/vscode/webview/src/components/settings/settings.css` = `1`；`grep -cF '.fhs .mono {' editors/vscode/webview/src/components/settings/settings.css` = `1`（既有规则，未改动）
  - `grep -c '^  it(' editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` = `23`；`grep -cF 'mountPortalled' …MemoriesSettingsPage.test.ts` = `2`（助手定义 1 处 + 用例里调用 1 处）；`grep -cF 'the dialog leaves the page scope' …MemoriesSettingsPage.test.ts` = `1`（钉住真实 Teleport 挂载方式）；`grep -cF "matches('.fhs .mono')" …MemoriesSettingsPage.test.ts` = `1`（钉住标题路径命中 `.fhs .mono`）
- [ ] 焦点测试（自包含单段 bash：自己跑 `NO_COLOR=1` 落本次日志、判 vitest 退出码与文本计数、不依赖任何其它步骤的日志）：
  ```bash
  cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/components/settings/MemoriesSettingsPage.test.ts > /tmp/plan622-done-test.log 2>&1 && grep -qF 'Test Files  1 passed (1)' /tmp/plan622-done-test.log && grep -qF 'Tests  23 passed (23)' /tmp/plan622-done-test.log && ! grep -qF 'FAIL' /tmp/plan622-done-test.log
  ```
  整段退出码 `0`（`&&` 链首条即 vitest 自身，失败会短路）。
- [ ] 相邻回归（同样自包含）：
  ```bash
  cd editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run src/App.test.ts src/components/settings/SettingsWorkbench.test.ts > /tmp/plan622-done-reg.log 2>&1 && grep -qF 'Test Files  2 passed (2)' /tmp/plan622-done-reg.log && grep -qF 'Tests  54 passed (54)' /tmp/plan622-done-reg.log && ! grep -qF 'FAIL' /tmp/plan622-done-reg.log
  ```
  整段退出码 `0`。
- [ ] `cd editors/vscode/webview && pnpm exec vue-tsc --noEmit --incremental false` exit 0 且无输出。
- [ ] 既有用例的挂载方式未被改动：`grep -cF 'stubs: { teleport: InlineTeleport }' editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts` = `1`，且 `grep -cF 'function mountPage(' …MemoriesSettingsPage.test.ts` = `1`。

（注：Done criteria 里的计数与 Step 4 脚本是同一组数，起草时在绿态回放树上实跑核对过（见评审记录）；若实跑对不上，先跑 Step 4 拿 `STEP4-OK` 当准，两者仍对不上按 STOP 7 停下来报告。）

## STOP conditions

1. Step 0 的任一锚点/计数与 `Current state` 摘录不符（内容漂移，而非仅行号移动），或 `git status` 显示这三个目标文件已有别人未提交的改动（尤其 `<div data-testid="memories-editor">` / `fh-dialog-acts` 已经带 `fhs`、模板里已经没有 `}}，{{` 那种「622 已被别人做过一半」的状态）。
2. 前置计划 614 的痕迹缺失：`MemoriesSettingsPage.vue` 里 `function resetEditor` / `let userPickedScope` / `memories-reset-error` 任一计不到，或测试文件 `it(` 不是 21（21 是 614 修订后合并到 614 的那版测试文件的用例数）—— 说明 614 没合入（或基线树是 614 修订前的旧树）就轮到本计划，先报告。
3. 需要修改 Out of scope 文件才能让测试通过（例如为了让弹窗拿到样式而改 `ForebrainModal.vue`、改 `frontend/src/test-utils/portal.ts` 的 `InlineTeleport`、改 locale 文案，或动 `settings.css` 里 `.fhs` 以外的既有规则）。
4. 需要在 `settings.css` 里改变既有作用域约定（例如把 `.fhs` 打头的规则改成全局规则、或新增 `.forebrain-modal*` 规则）才能修好 —— 那是弹窗外壳重构，超出本计划契约，停下来报告。
5. 同一 Verify 修复一次后第二次仍失败，或红态失败不是 `Test plan` / Step 1 列出的断言原文（`the editor body carries .fhs: expected false to be true`、`one meta line per row: expected false to be true`），或红态是编译/导入错误、`no tests to run`（附两次完整输出与 `/tmp/plan622-*.log`）。
6. 回归失败点落在非本计划改动的文件或既有用例上（如 `App.test.ts`、`SettingsWorkbench.test.ts`、`AccountSettingsPage.test.ts`、全 webview 套件里的其它文件）——原样上报，不修、不回退、不绕过。
7. 发现 Done criteria 与 Step 4 的 grep 计数互相矛盾且按注释里的「以 Step 4 为准」仍对不上（说明块内容与文字描述不一致）→ 停下来报告，不要改计划文件。

## Maintenance notes

- **渲染与延迟**：纯模板 class 与一条 CSS 规则，无请求、无 watch、无状态；对首帧与行渲染没有新增计算。`.mrow-meta` 是一条 O(1) 的布局规则，行数（一页 50 行）不受影响。
- **资源/存储**：无写入、无存储结构变更，无回滚数据需求。
- **健壮性**：F40 修的是「样式够不到」，不改弹窗的开关、焦点（reset 弹窗仍把焦点交给 Cancel，614 的 `resetCancelRef` 逻辑一字未动）、Esc 行为或请求；`fhs inline` 只影响外观。弹窗里新增的两个类对 `document.body` 上的其它节点无副作用（选择器全部以 `.fhs` 起头，作用域被显式加宽到弹窗自身，而不是把 `.fhs` 变成全局前缀）。标题槽多出来的 `<span class="fhs inline">` 只是一个 `display:block` 的盒子（`.fhs.inline`，`settings.css:26-31`），落在 `.forebrain-modal-title` 的标题文字里，与 `.forebrain-modal-head` 里既有的 `class="fhs inline"` 正文容器同一种写法。
- **CSS 权重**：`.fhs.inline`（`settings.css:26`）与 `.fhs .fh-dialog-acts`（`:235`）同权重，后者在源码里更靠后所以 `display:flex` 胜出 —— 这与 `AccountSettingsPage.vue:76` 的既有用法完全一致。若将来有人把 `.fhs.inline` 移到 `.fh-dialog-acts` 之后，footer 会变成 `display:block`；届时需要显式权重而不是调换规则位置（本计划不改顺序，只记录风险）。
- **`.fhs .mono` 是后代选择器（本计划不动它）**：`settings.css:818-821` 只会打到「有 `.fhs` 祖先的 `.mono` 元素」—— 把 `fhs inline` 与 `mono` 写在同一个 span 上，`el.matches('.fhs .mono')` 仍为 `false`，路径还是界面字体（`.fhs` 自己就设了 `font-family`）。所以 `:119` 是**包一层** `<span class="fhs inline">`、内层 `<span class="mono">` 原样保留；F40 用例里的 `matches('.fhs .mono')` 断言把这条契约钉死，mutation 见评审记录 m9/m10。若将来要改成 `.fhs.mono` 这类同元素写法，那是一次新的约定，需要同时改 `settings.css` 的规则选择器，不属本计划。
- **跨平台**：纯 Vue 模板与 CSS，无路径/平台分支；Windows/macOS/Linux 行为一致。
- **reviewer 必查点**：① 三个 footer 都要改（只改编辑器那处会让 New note / reset 的左对齐继续存在）；② `inline` 不能省，且不能在 `.vue` 里写任何新的裸 hex（既有 `colors through VS Code tokens only…` 用例会红）；③ 新增用例必须走真实 Teleport（`mountPortalled` 里没有 `stubs`），并且**必须有 `closest('.fhs')` 为 `null` 的那条断言**把挂载方式钉住，否则把 `InlineTeleport` stub 加回去测试照样绿、F40 的回归价值归零；④ 模板里不得再出现任何写死的标点；⑤ 既有 21 个用例的 `InlineTeleport` stub 不许被「顺手」删掉（它们靠原地渲染来 `wrapper.get` 弹窗内元素）；⑥ 新用例必须追加在 describe 末尾（21 例之后的 `empties a core file…` 用例之后），不能插到 `记忆已重置。` 那条用例后面的中间位置；⑦ 标题路径必须是「`.fhs` 包着 `.mono`」（`closest('.fhs')` 非 `null` 且 `matches('.fhs .mono')` 为 `true`），不是把 `fhs inline mono` 写在一个元素上。
- **刻意延后**：web 端 `MemoryFilesPanel.vue` 的弹窗与 meta（不同界面、不同样式表，不在本计划）；把弹窗里 `.fhint`/`.ferr`/`.field` 的间距与 VS Code 原生设置页做像素级对齐（需要真机截图比对，属外观重构）；`.mrow-meta` 在极窄侧栏下的换行策略（当前用 `gap: 6px` + `.mrow-sub` 的截断）。
- **回滚**：单个提交回退即可；无数据、无存储、无接口变更。

## 评审记录

### 起草 dry-run 自验（作者实跑）

- **基线树**：`/private/tmp/memory-plans-gen/base/for-622`（含 614 全量块回放，**614 第 1 轮修订后**：`MemoriesSettingsPage.test.ts` 为 538 行 21 例；`.vue` 与 `settings.css` 的生产块未变）。验证树用 `python3 /tmp/memory-plans-gen/mktree.py /tmp/plan622-<name> --from-tree /private/tmp/memory-plans-gen/base/for-622 --vsc --fe` 建（`--fe` 是为了建根 `node_modules` 链接农场，否则 scratch 树里 `vue-router` 解析不到，测试会在 import 阶段就失败）；机械回放在干净副本 `/private/tmp/plan622-red`（`--upto-block 2`）、`/private/tmp/plan622-mid`（`--upto-block 6`）与 `/private/tmp/plan622-green`（全量 8 块）上做。全部测试都在这些 `/tmp` 树里跑，主检出只读。
- **基线对齐修订（614 第 1 轮修订之后重做本计划的 dry-run）**：614 把测试文件从 480 行 19 例改为 538 行 21 例，本计划原来的块 2 `Find`（锚在 `记忆已重置。` 那条用例的收尾 + describe 的 `})`）在新文件里匹配 **0 次**（那条用例不再是 describe 末尾，`  })\n})` 已不在它后面），`check_plan.py` 从块 1 起即失败。块 1 的 `Find`（`const wait = (ms: number) => …`）在新文件里仍精确 1 次，未改。块 2 的 `Find` 改为锚在**修订后 describe 块末尾**（最后一条用例 `empties a core file…` 的末两行 + `  })` + describe 的 `})`，新文件里精确 1 次），`Replace` 正文（两个新用例）一字未动；计划全文的计数（19→21、21→23、红/绿/回归/全量套件数字）随之同步，见下。生产块（`.vue` 5 块、`settings.css` 1 块）逐条复核仍精确 1 次匹配，未改。
- **回放（绿态全量）**：`python3 /tmp/memory-plans-gen/replay.py --plan /Users/doudou/workspace/unionj-cloud/forebrain-harness/plans/622-vscode-memories-settings-dialog-style.md --tree /private/tmp/plan622-green` → `OK 622-vscode-memories-settings-dialog-style.md: edits=8 new_files=0 files=editors/vscode/webview/src/components/settings/MemoriesSettingsPage.test.ts,editors/vscode/webview/src/components/settings/MemoriesSettingsPage.vue,editors/vscode/webview/src/components/settings/settings.css`；`replay.py --list-blocks` 输出 8 个块（2 个 test EDIT → 4 个 `.vue` EDIT → 1 个 `.vue` EDIT + 1 个 `settings.css` EDIT），块 1/块 2 各自在修订后 21 例文件里精确 1 次（`--upto-block 2` 与全量回放都报 `OK`）。绿态树里 `diff -u` 基线 `.vue` 只有块 3–7 那 5 处改动（meta 一处 + `memories-editor` 一处 + 三个 footer）；**CR622-01 清理后是 6 处**（多出编辑器弹窗 `#title` 槽那处，仍是块 3 内的一行替换，块总数不变）。
- **红态（`--upto-block 2`，只打两个测试块）**：`cd /private/tmp/plan622-red/editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/settings/MemoriesSettingsPage.test.ts`（`--config vitest.scratch.mts` 只存在于 scratch 树；worktree 里用仓库自己的配置，命令写 `pnpm exec vitest run src/...`）→ `vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  2 failed | 21 passed (23)`、`grep -c 'FAIL'` = `2`；失败用例名与失败断言原文：
  - `MemoriesSettingsPage > scopes what a portalled dialog paints, inline, because the page scope never reaches it` → `AssertionError: the editor body carries .fhs: expected false to be true // Object.is equality`；
  - `MemoriesSettingsPage > draws a row's time and size as two parts, with no punctuation of its own, in either language` → `AssertionError: one meta line per row: expected false to be true // Object.is equality`。
  - 21 个既有用例照常通过（`21 passed`）—— 证明不是编译/导入错误、不是 `no tests to run`。
- **中间态（`--upto-block 6`，Step 2 之后）**：`-t 'portalled dialog'` → `f40-exit=0`、`Tests  1 passed | 22 skipped (23)`（F40 转绿）；整文件 → `vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  1 failed | 22 passed (23)`、`grep -c 'FAIL'` = `1`，剩下那条红线是 `AssertionError: one meta line per row: expected false to be true`（F45 未修）。
- **绿态（全量 8 块）**：`cd /private/tmp/plan622-green/editors/vscode/webview && NO_COLOR=1 pnpm exec vitest run --config vitest.scratch.mts src/components/settings/MemoriesSettingsPage.test.ts` → `rc=0`、`Test Files  1 passed (1)`、`Tests  23 passed (23)`、`grep -c 'FAIL'` = `0`；相邻只读回归 `src/App.test.ts src/components/settings/SettingsWorkbench.test.ts` → `rc=0`、`Test Files  2 passed (2)`、`Tests  54 passed (54)`；全 webview 套件（不带文件参数）→ `rc=0`、`Test Files  14 passed (14)`、`Tests  245 passed (245)`（含共用 `settings.css` 的 `AccountSettingsPage.test.ts`、`ModelsSettingsPage.test.ts` 等；614 修订让这套件从 243 长到 245）。
- **绿态 grep 实测**（对应 Done criteria / Step 4 的每条计数；**下列是 CR622-01/02 清理之前那一轮的数字** —— 清理后 `class="fhs inline"` 变 `4`、`fhs inline` 变 `7`，并多了标题槽那三条，以本节下一小节与 `Step 4` 脚本为准）：`class="fhs inline" data-testid="memories-editor"` = `1`；`class="fhs inline fh-dialog-acts"` = `3`；`class="fh-dialog-acts"` = `0`；`class="fhs inline"` = `3`；`fhs inline`（全部出现）= `6`；`}}，{{` = `0`；`，{{ sizeLabel(row.sizeBytes) }}` = `0`；`，`（整文件）= `0`；`class="mrow-meta"` = `1`；`<span class="mrow-sub">` = `2`；`.fhs .mrow-meta {`（css）= `1`；测试文件 `^  it(` = `23`；`mountPortalled` = `2`；`stubs: { teleport: InlineTeleport }` = `1`；`function mountPage(` = `1`。
- **类型检查**（在修订后的基线上重跑，数字与修订前一致）：scratch 树里 `pnpm exec vue-tsc --noEmit --incremental false` 因软链的 `ai-elements-vue` / `frontend` 源码在 scratch 树里找不到包内依赖（`reka-ui`、`@vueuse/core` 等）报 **285 条** 与本次改动无关的环境错误（272 条落在 `ai-elements-vue/**`，13 条落在 `frontend/src/**` 既有文件），exit 2；**没有任何一条落在** `MemoriesSettingsPage.vue` / `MemoriesSettingsPage.test.ts` 上。做基线对照：在一棵**没打任何补丁**的 scratch 树（`/private/tmp/plan622-base`）与绿态树（8 块全量）各跑一次，两份输出**逐行完全相同**（`diff` 无输出、都是 291 行、都 `grep -c 'error TS'` = 285、`grep -c 'MemoriesSettingsPage'` = 0）。再用只在 scratch 树的临时 tsconfig（`tsconfig.scratch-check.json`：只把 `@repo/elements`、`@repo/shadcn-vue` 指回已安装依赖的主检出 `ai-elements-vue`，其余不变）跑 `pnpm exec vue-tsc --noEmit --incremental false -p tsconfig.scratch-check.json` → **exit 0、0 条 error**；同一配置下往测试文件里塞 `const __tscProbe: number = "oops"` 能报出 `error TS2322`/`TS6133`（修订后落在测试文件第 644 行，证明该配置确实在检查本计划的文件），随后已还原。因此执行器必须在真正 worktree（完整 `node_modules`）里跑 `pnpm exec vue-tsc --noEmit --incremental false` 并看到 exit 0 无输出。
- **反证（mutation，8 处，都在绿态副本上做，每次改完复跑整文件 `MemoriesSettingsPage.test.ts` 后恢复原文件、`diff -q` 确认还原）**。**在修订后的 21 例基线上重跑的是 m1 / m3 / m5 / m7 四处**（覆盖「正文容器」「只留 fhs 不留 inline」「最后一个 footer」「拆了 span 但留写死标点」四种机制，复跑时整文件跑，结论为 `Tests  1 failed | 22 passed (23)`，其余 22 例照常绿 → 改坏的那一处只由对应断言拦住）；m2 / m4 / m6 / m8 的失败断言原文沿用上一次在 19 例基线树上的实测（生产块与测试块内容未变，m6 与 F45 红态同形）：
  - m1（重跑）：删掉 `<div class="fhs inline" data-testid="memories-editor">` 的 `class` → `Tests  1 failed | 22 passed (23)`，`AssertionError: the editor body carries .fhs: expected false to be true`；
  - m2：只去掉编辑器 footer 的 `fhs inline`（`class="fh-dialog-acts"`）→ `the editor footer carries .fhs: expected false to be true`；
  - m3（重跑）：编辑器 footer 留 `fhs` 去掉 `inline`（`class="fhs fh-dialog-acts"`）→ `Tests  1 failed | 22 passed (23)`，`AssertionError: the editor footer carries the inline frame: expected false to be true`（证明 `inline` 被钉住）；
  - m4：New note footer 去掉 `fhs inline` → `the new note footer carries .fhs: expected false to be true`；
  - m5（重跑）：reset footer 去掉 `fhs inline` → `Tests  1 failed | 22 passed (23)`，`AssertionError: the reset footer carries .fhs: expected false to be true`（四个 footer/正文位置各自独立承重，不会互相遮盖）；
  - m6：行 meta 改回硬编码逗号的单 span → `AssertionError: one meta line per row: expected false to be true`；
  - m7（重跑）：**拆了两个 span 但中间仍留一个写死的全角逗号**（`…</span>，\n<span…`）→ 初版测试曾漏过它（`Tests  1 passed`），因此把断言从「拼接各 span 文本」改成「整条 meta 的 `text()`」；重跑：`Tests  1 failed | 22 passed (23)`，`AssertionError: expected '更新于 2025-10-09 17:53， 24 B' not to match /[，,、；;]/`；
  - m8：有 `mrow-meta` 容器但两个部分仍挤在一个 span 里（空格分隔）→ `AssertionError: expected [ '更新于 2025-10-09 17:53 24 B' ] to have a length of 2 but got 1`。
- **测试片段三问自检**：① helper 签名实读（修订后的 21 例文件上复核：`mountPage` 仍在 `:53-62`、`stubs: { teleport: InlineTeleport }` 在 `:57`、`wait` 在 `:64`、`describe` 在 `:66`、`beforeAll(() => setLocale('zh'))` 在 `:67`、`afterEach` 在 `:73-78`、`at` 在 `:21`、`file()` 在 `:23-33`、`library()` 在 `:36-38`、`pageMock` 在 `:40-51`，均与 `Current state` 一致）：`mount(MemoriesSettingsPage, { props, attachTo: document.body, global: { directives: { tip } } })` 与既有 `mountPage`（`:53-62`）逐字同形，只是不含 `stubs: { teleport: InlineTeleport }`；`file()` 默认 `sizeBytes: 24` → `sizeLabel(24)` = `t('memories.sizeB', { n: 24 })` = `24 B`（`frontend/src/locales/index.ts:2557`）；`setLocale` 是导出函数、`currentLocale` 是 `ref`（`:5684`、`:5693`），locale 切换响应式，`await nextTick()` 后模板重渲染（测试文件早已 import `nextTick` 与 `setLocale`）；`expect(value, message)` 的第二参是 vitest 支持的失败信息；`wrapper.get(...).text()` 返回元素 `textContent`（含 span 之间的文本节点）。② 触发前置：F40 用真实 Teleport 复刻「弹窗挂到 `document.body`」，再逐一打开三个弹窗（编辑器走 `memories-open-MEMORY.md`、New note 走 `memories-new-note`、reset 走 `memories-reset-all`），关窗按钮从 body 里点（`pressPortalled`）；F45 用 `pageMock({ rows: [file()], total: 1 })` 造一行，再 `setLocale('en')` 复刻英文界面。③ mock 不顶掉被测对象：`pageMock` 只替换 `forebrainApi.memoryFilesPage`，`memoryFileRead` 的 spy 只提供编辑器正文（沿用既有 `beforeEach` 的 reject 默认值 + 本用例的 resolve 覆盖）；`mountPortalled` 不做任何 stub，`tip` 指令沿用既有挂载写法；`afterEach` 的 `document.body.innerHTML = ''` 会清掉 portal 出来的节点，不会污染下一个用例。
- **未跑/无法在此环境跑**：真实 VS Code webview 里的实际渲染像素（`closest('.fhs')`/类名只能证明样式选择器能命中，不能证明最终像素；本机无 VS Code 集成宿主自动化）；全仓 `pnpm test`（只跑本计划文件、两个相邻回归文件与整个 webview 套件 245 例）；`frontend` 侧测试（本计划不改 `frontend/src`）；Windows/macOS/Linux 真机（纯模板 + CSS，无平台分支）。

### 冷读评审与 CR622-01/02 清理

- **第 1 轮冷读结论：APPROVE**（独立冷读评审）。要点：`--upto-block 2` 红态 `Tests  2 failed | 21 passed (23)`、全量 8 块绿 `23 passed (23)`、相邻回归 `54 passed (54)`、全 webview `245 passed (245)`、8 处 mutation 各自只由对应断言拦住、真实 Teleport 探针（`mountPortalled` 下弹窗 `closest('.fhs')` 为 `null`）。同轮提 2 条 MINOR，都按同一根因清理（本次小修订）：
  - **CR622-01（同根因第五条路径）**：编辑器弹窗 `#title` 槽的 `<span class="mono">`（`:119`）仍跑出 `.fhs` 之外 —— 真实 Teleport 下 `closest('.fhs')` 为 `NULL`（同一次探针里 body 已补 `fhs inline`、footer 已补 `fhs inline fh-dialog-acts`），`settings.css:818` 的 `.fhs .mono` 匹配不到，标题路径仍是界面字体。
  - **CR622-02（真实 Teleport 契约未被测试钉住）**：块 1 的 `mountPortalled` 与 F40 唯一承重断言 `classList.contains('fhs')` 之间没有因果 —— 把 `stubs: { teleport: InlineTeleport }` 加回去，页面根的 `<div class="fhs">` 仍让断言通过，测试假绿。

- **CR622-01 修法与实测**（并入块 3，Step 2 仍 4 块、`K_total` 仍 8）：`:119` 由 `<span class="mono">` 改为 `<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>`。**没有**把两个类写在同一个 span 上：`.fhs .mono`（`settings.css:817-822`）是后代选择器，元素不是自己的祖先，`class="fhs inline mono"` 的 `matches('.fhs .mono')` 为 `false`（m10 实测），路径仍落在 `.fhs` 的界面字体上；包一层 `.fhs inline` 让内层 `.mono` 命中既有等宽规则，`settings.css` 一条既有规则都不用动（`.mono` 与这条规则由同一提交 `a39700d7` 引入，等宽是原意）。F40 用例里据此新增三行断言：`expect(titlePath, 'the editor title names the path').not.toBeNull()`、`expect(titlePath?.closest('.fhs'), 'the dialog title sits inside the page scope').not.toBeNull()`、`expect(titlePath?.matches('.fhs .mono'), 'the title path keeps the sheet monospace').toBe(true)`（`titlePath = document.querySelector('.forebrain-modal-title .mono')`）；第三条是「路径真的命中 `settings.css:818`」的机器判据，不是「类名里有没有 `mono`」。计数同步（绿态树实跑）：`class="fhs inline"` `3` → `4`、`fhs inline`（全部出现）`6` → `7`，新增 `<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>` = `1`、`<span class="mono">` = `1`、`class="fhs inline mono"` = `0`、`settings.css` 的 `.fhs .mono {` = `1`（未改动）；`class="fhs inline" data-testid="memories-editor"` 仍 `1`、`class="fhs inline fh-dialog-acts"` 仍 `3`、`class="fh-dialog-acts"` 仍 `0`、`it(` 仍 `23`（不新增测试函数）。

- **CR622-02 修法与实测**：F40 打开编辑器弹窗后的第一条断言改为 `expect(portalled('memories-editor').parentElement?.closest('.fhs'), 'the dialog leaves the page scope').toBeNull()`，放在 `expectScoped(...)` **之前** —— 红态下它通过、后面那条作用域断言仍按原样失败，红态失败原文因此不变；stub 加回去时它先红（m11）。

- **小修订后的重跑**（新树：`mktree.py /tmp/plan622-{red,mid,green} --from-tree /private/tmp/memory-plans-gen/base/for-622 --vsc --fe`）：
  - `replay.py --list-blocks` → 8 块，顺序不变（2 个 test EDIT 在前，`K_red = 2`；`K_total = 8`）；`--upto-block 2`、`--upto-block 6` 与全量都报 `OK`（`edits=8 new_files=0`）。
  - 红态（`--upto-block 2`）：`vitest-exit=1`、`Test Files  1 failed (1)`、`Tests  2 failed | 21 passed (23)`、`grep -c 'FAIL'` = `2`；失败原文 `the editor body carries .fhs: expected false to be true`、`one meta line per row: expected false to be true` —— 与 Step 1 Verify 的判据逐字一致（挂载方式那条在红态通过，符合预期）。
  - 中间态（`--upto-block 6`）：`-t 'portalled dialog'` → `1 passed | 22 skipped (23)`；整文件 → `1 failed | 22 passed (23)`，唯一红线是 `one meta line per row`（标题断言已随块 3 转绿 —— 这也是标题修复必须落在 Step 2、不能挪到 Step 3 的原因）。
  - 绿态（全量 8 块）：`Tests  23 passed (23)`、`grep -c 'FAIL'` = `0`；相邻回归 `Test Files  2 passed (2)` / `Tests  54 passed (54)`；全 webview `Test Files  14 passed (14)` / `Tests  245 passed (245)`。
  - Step 4 的验收脚本（`git` 两行去掉）在绿态树上原样跑出 `STEP4-OK`、exit `0`。
  - 类型检查：scratch 树里 `pnpm exec vue-tsc` 仍报与改动无关的软链依赖错误，沿用上一轮办法 —— 在 scratch 树放临时 `tsconfig.scratch-check.json`（只把 `@repo/elements` / `@repo/shadcn-vue` 指回主检出已装依赖的那份）跑 `./node_modules/.bin/vue-tsc --noEmit --incremental false -p tsconfig.scratch-check.json` → **exit 0、无输出**；同一配置往测试文件尾部塞 `const __tscProbe: number = "oops"` 立刻报 `error TS2322` + `TS6133`（第 657 行），随后已还原 —— 证明该配置确实在检查本计划的文件。
  - 新增 mutation（绿态副本，改完复跑整文件后还原、`diff -q` 确认字节一致）：
    - m9：去掉标题槽外层的 `fhs inline`（回到 `<span class="mono">`）→ `Tests  1 failed | 22 passed (23)`、`AssertionError: the dialog title sits inside the page scope: expected null not to be null`；
    - m10：把标题槽写成一个元素 `<span class="fhs inline mono">` → `Tests  1 failed | 22 passed (23)`、`AssertionError: the title path keeps the sheet monospace: expected false to be true`（同时把「`.fhs .mono` 是后代选择器、同元素不命中」钉进测试）；
    - m11（CR622-02 反证）：在 `mountPortalled` 里加回 `stubs: { teleport: InlineTeleport }` → `Tests  1 failed | 22 passed (23)`、`AssertionError: the dialog leaves the page scope: expected <div class="fhs" …> to be null` —— 「真实 Teleport」现在被测试钉住，stub 加回去立刻红。

- **与派单指令的一处偏差（如实记录，供 focused 复核）**：CR622-01 的指令写法是 `class="fhs inline mono"`（同一个 span 上两个类），本次按其「必须带 `fhs inline`」的要求但改成包一层，依据是 m10 实测：同元素写法的 `matches('.fhs .mono')` 为 `false`，评审指出的「标题路径仍是界面字体」并没有被修掉。若要回到同元素写法，需要同时改 `settings.css:818` 的选择器（例如加 `.fhs.mono`），那是本计划 Scope 之外的新约定。

- **未跑**：真实 VS Code webview 的渲染像素（`matches`/类名只证明选择器命中，不证像素）；`frontend` 侧测试（本计划不改 `frontend/src`）；Windows/macOS/Linux 真机。

（后续 reviewer/advisor 记录在此追加）
- **CR622-01 / CR622-02 focused 闭环（同一评审员）**：`VERDICT: APPROVE`，两条均 `CLOSED`。实跑：嵌套 `<span class="fhs inline"><span class="mono">{{ editing?.path }}</span></span>`（块 3 同块、仍 8 块 K_red=2）；F40 用例加标题三断言（`matches('.fhs .mono')` 为 true——单元素 `fhs inline mono` 写法 m10 实测 `expected false to be true` 红，证明包一层是必要形状）与 `closest('.fhs') toBeNull` 挂载断言（m11 加回 teleport stub 红 `the dialog leaves the page scope`）；m9 去外层 `fhs inline` 红 `the dialog title sits inside the page scope: expected null not to be null`；红 `--upto-block 2` `Tests 2 failed | 21 passed (23)`、中间态 `1 failed | 22 passed (23)`、绿 8 块 `23 passed (23)`、回归 `54 passed`、全 webview `245 passed`、Step 4 脚本 `STEP4-OK`；Done 21 条 grep 在绿态树逐条实测相符（`class="fhs inline"`=4、`fhs inline`=7、`<span class="mono">`=1、`class="fhs inline mono"`=0 等）；Scope 3 文件 diff 无越界。未跑项：scratch 树无 `.git` 的 `git status/diff` 两行（真实 worktree 可跑）、scratch `vue-tsc` 环境错（0 条涉本计划文件；临时 tsconfig 方案上轮已验 exit 0）、真实 VS Code 像素。

## 执行记录（2026-12-29）

- **评审**：**APPROVE**（0 修订轮）。焦点 23 PASS、相邻 54 PASS、`vue-tsc` 无输出；20 条 grep 门全中（标题槽 `fhs inline` 包住 `.mono` 1 且 `class="fhs inline mono"` 0、`fhs inline` 7 / `class="fhs inline"` 4、三个 footer 改 `fhs inline fh-dialog-acts` 且旧类 0、文件内全角逗号 0、`mrow-meta` 1 + `mrow-sub` 2、CSS 新规则 1 且既有 `.fhs .mono {` 1、`it(` 23、`mountPortalled` 2、既有 `stubs: { teleport: InlineTeleport }` 1）。
- **执行者**：`qkey/DeepSeek-Flash@max`，worktree `.worktrees/exec-622-vscode-settings-dialog`，提交 `2303c8b3`（`fix(vscode): keep the memories dialogs and row meta inside the settings sheet`）。
- **收口**：ff-only 落 dev `2303c8b3`（未 push）；worktree/分支已删。
