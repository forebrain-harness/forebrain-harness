# Plan 407: VS Code 插件的 UI 文案补齐 i18n——Todo 面与连接态/失败态跟随语言设置

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告。完成后更新 `plans/README.md` 里本计划的状态行（评审派出且评审维护索引时不要改）。
>
> **Drift check（先跑）**：
> ```
> git diff --stat b9554901 -- editors/vscode/webview/src editors/vscode/src/panel.ts editors/vscode/src/panelHtml.ts editors/vscode/src/panelHtml.test.ts editors/vscode/l10n frontend/src/locales/index.ts
> git status --porcelain -- <同上路径>
> ```
> 必须为空，**例外只在并行会话正在改的文件上**：`frontend/src/locales/index.ts`（复核时正被改 `prompt.slash*` 一组键）与 `editors/vscode/webview/src/components/ComposerBar.vue`（另一会话在调 composer 提交按钮尺寸，改的是 `:112-117` 与文件底部 scoped 样式，不动 `:86-89`）。遇到时不要还原、不要 `git checkout`；只核对本计划依赖的锚点仍在——`locales/index.ts` 的 `'chat.todos'` zh（:1909）/en（:4508）两行、`export type I18nKey`（:5218）、`export function t(`（:5266）；`ComposerBar.vue` 的 `:86-89`（待办 chip 两行）与 `:170`（`const { t } = useI18n()`）；`TodoPanel.vue` 模板里的四条中文字面量。这些内容不符才是 STOP，行号漂移不是。另：`frontend/src/components/ForebrainPromptTextarea.vue` 与 `frontend/src/assets/main.css` 正由并行会话改动，**不在本计划范围**，不要碰。

## Status

- **Priority**: P2
- **Effort**: S
- **Risk**: LOW
- **Depends on**: none
- **Category**: dx / ui（i18n）
- **Planned at**: commit `b9554901`，2026-11-30

## Why this matters

插件的 webview 与宿主都支持语言：webview 由 `forebrain.localeOverride`（留空跟随 VS Code）驱动 `setLocale`（`webview/src/main.ts:15,19-22`），宿主由 `vscode.l10n` 驱动。但有两块文案是写死的：

1. **Todo 面**（chip + 面板）与 **batch gate** 写死中文，且 `TodoPanel.vue` 根本没引入 `t`。设了英文或 `localeOverride=en` 的用户，面板里唯一还显示中文的就是这块。
2. **连接态文档**（`panelHtml.ts`，app server 起不来/启动中时显示的页面）写死英文，且没有进 `l10n/bundle.l10n.zh-cn.json`。中文用户在最早看到的两个面上只见英文。

本计划把这两块接到既有 i18n 机制上，不新增机制。

## Current state

- `editors/vscode/webview/src/components/TodoPanel.vue`（未 import `t`）：
  - `aria-label="待办"`、`<span class="wv-todo-title">待办</span>`、`全部已读`、`aria-label="收起待办"`、`:title="unread.includes(index) ? '标为已读' : undefined"`
- `editors/vscode/webview/src/components/ComposerBar.vue:86-89`（已 `const { t } = useI18n()`，:170）：
  ```vue
  :aria-label="todoUnread ? `待办，${todoUnread} 项未读` : '待办'"
  待办<span class="wv-todo-chip-n">{{ todoCountText }}</span>
  ```
- `editors/vscode/webview/src/App.vue:56`（已 `import { t } from '@/locales'`，:381）：`<p>后台跑批项目：这里不能发起对话。</p>`
- `frontend/src/locales/index.ts`：`zh`(:7-) 与 `en` 两份字典，`export type I18nKey = keyof typeof zh`（:5218），`t(key, params?)`（:5266）。已有 `'chat.todos': '待办'`（:1909）与 `'chat.todos': 'Todos'`（:4508）可复用。
- `editors/vscode/src/panelHtml.ts:130-136`：
  ```ts
  function copy(state: PanelState): Copy {
    if (state.kind === 'connecting') return { headline: 'Starting Forebrain…', buttons: [] };
    if (state.kind === 'ready') return { headline: '', buttons: [] };
    return { headline: 'Forebrain could not start.', buttons: [] };
  }
  ```
  `missingBuildHtml()`（:81-84）写死 `'The webview build is missing. Run it once:'`。
- `editors/vscode/src/panel.ts:38-42`：`renderPanelHtml(this.state)` 与 `renderWebviewHtml(view.webview, this.distRoot(), this.entry)`；`panel.ts` 已 `import * as vscode`。
- `editors/vscode/src/l10n.test.ts:38-52`：**强制** `src/*.ts`（非测试）里每个 `vscode.l10n.t('字面量')` 都必须出现在 `l10n/bundle.l10n.zh-cn.json`，否则测试红。
- 基线（2026-11-30）：`cd editors/vscode && npm test` 94 例全绿；`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` 与 `vitest run` 全绿。

## Commands you will need

| 用途 | 命令 | 预期 |
|---|---|---|
| webview 类型检查 | `cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` | exit 0 |
| webview 测试 | `cd editors/vscode/webview && ./node_modules/.bin/vitest run` | 全 pass（基线 74） |
| 宿主测试（含 l10n 门禁） | `cd editors/vscode && npm test` | 全 pass（基线 94，1 skip 正常） |
| 残留中文检查 | 见 Step 4 | 目标文件 0 命中 |

## Scope

**In scope**：
- `frontend/src/locales/index.ts`（加键）
- `editors/vscode/webview/src/components/TodoPanel.vue`
- `editors/vscode/webview/src/components/ComposerBar.vue`
- `editors/vscode/webview/src/App.vue`
- `editors/vscode/src/panelHtml.ts`、`editors/vscode/src/panelHtml.test.ts`
- `editors/vscode/src/panel.ts`
- `editors/vscode/l10n/bundle.l10n.zh-cn.json`

**Out of scope**：
- `frontend/src/components/ForebrainPromptTextarea.vue`、`frontend/src/assets/main.css`（并行会话在改）。
- 其它语言的翻译（本计划只补 zh/en；`l10n` 只要求 zh-cn）。
- 任何非文案的行为改动。

## Git workflow

- 分支：`advisor/407-vscode-i18n-copy`（或仓库惯例）。按步提交，消息风格见 `git log`（形如 `feat(vscode): …`）。
- 不 push、不开 PR。隔离工作区派发时分支在 `.worktrees/<short-kebab-name>`。

## Steps

### Step 1: 补 webview 文案键

在 `frontend/src/locales/index.ts` 的 `zh` 与 `en` 两处各加 5 个键（放在 `'chat.todos'` 附近，保持同类聚集）：

| 键 | zh | en |
|---|---|---|
| `chat.todoMarkRead` | 标为已读 | Mark as read |
| `chat.todoMarkAllRead` | 全部已读 | Mark all as read |
| `chat.todoCollapse` | 收起待办 | Collapse todos |
| `chat.todoChipUnread` | 待办，{unread} 项未读 | Todos, {unread} unread |
| `chat.batchGateBody` | 后台跑批项目：这里不能发起对话。 | Background batch project: no chat here. |

**Verify**：`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` → exit 0。

### Step 2: Todo 面与 batch gate 改用 `t`

- `TodoPanel.vue`：`import { t } from '@/locales'`；`aria-label` 与标题用 `t('chat.todos')`；`全部已读` → `t('chat.todoMarkAllRead')`；`aria-label="收起待办"` → `:aria-label="t('chat.todoCollapse')"`；`:title` → `t('chat.todoMarkRead')`。
- `ComposerBar.vue`：`:aria-label="todoUnread ? t('chat.todoChipUnread', { unread: todoUnread }) : t('chat.todos')"`； chip 文本 `{{ t('chat.todos') }}`。
- `App.vue`：`<p>{{ t('chat.batchGateBody') }}</p>`。

**Verify**：`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit && ./node_modules/.bin/vitest run` → 全绿。

### Step 3: 连接态文档本地化

- `panelHtml.ts`：新增 `export interface PanelCopy { starting: string; unavailable: string; missingBuildTitle: string }`；`renderPanelHtml(state, nonce, copy?: PanelCopy)` 与 `missingBuildHtml(copy?: PanelCopy)` 接受它，**默认值沿用现在的英文**（保持既有测试与未传参的调用不变）。`copy(state)` 与 `missingBuildHtml` 改用 `copy` 的字段。
- `panel.ts`：传入 `vscode.l10n.t(...)`：
  ```ts
  const copy = {
    starting: vscode.l10n.t('Starting Forebrain…'),
    unavailable: vscode.l10n.t('Forebrain could not start.'),
    missingBuildTitle: vscode.l10n.t('The webview build is missing. Run it once:'),
  };
  ```
  `renderPanelHtml(this.state, undefined, copy)`；`renderWebviewHtml` 也加一个可选 `copy` 参数并把它透传给 `missingBuildHtml`（`panel.ts` 调用处一并传）。
- `l10n/bundle.l10n.zh-cn.json`：加三条：`"Starting Forebrain…": "正在启动 Forebrain…"`、`"Forebrain could not start.": "Forebrain 无法启动。"`、`"The webview build is missing. Run it once:": "缺少 webview 构建产物。请先执行一次："`。

**Verify**：`cd editors/vscode && npm run typecheck && npm test` → 全绿（`l10n.test.ts` 会强制这三条在 bundle 里）。

### Step 4: 残留检查

**Verify**：
```
perl -CSD -ne 'print "$ARGV:$.:$_" if /\p{Han}/' editors/vscode/webview/src/components/TodoPanel.vue
```
→ 0 命中（注释里若保留中文可接受，但模板/属性里不得有）。再跑
```
grep -n "待办\|后台跑批" editors/vscode/webview/src/components/ComposerBar.vue editors/vscode/webview/src/App.vue
```
→ 0 命中。

## Test plan

- 不新增单元测试也能过，但**必须**补一条断言把 i18n 钉住，避免回退：
  - 在 `editors/vscode/webview/src/components/TodoPanel.test.ts` 加一条。该文件没有 locale 辅助函数，直接 `mount(TodoPanel, { props: base })`；语言用 `@/locales` 的 `setLocale` 在 **mount 之前**设好，再在 `finally`/`afterEach` 里 `setLocale('zh')` 还原（`setLocale` 会写 `document.documentElement.lang` 与 `localStorage`，不还原会漏给同文件后续用例）：
    ```ts
    import { setLocale } from '@/locales'
    it('speaks English when the reader is English', () => {
      setLocale('en')
      const wrapper = mount(TodoPanel, { props: { ...base, unread: [2] } })
      expect(wrapper.text()).toContain('Todos')
      expect(wrapper.get('[data-testid="todo-read-all"]').text()).toBe('Mark all as read')
      expect(wrapper.get('[data-testid="todo-close"]').attributes('aria-label')).toBe('Collapse todos')
      expect(wrapper.text()).not.toMatch(/[\u4e00-\u9fa5]/)
      setLocale('zh')
    })
    ```
  - 注意 `t`（`frontend/src/locales/index.ts:5266`）读的是模块级 `currentLocale`，不是响应式注入：mount 后再切语言**不会**重渲染，所以必须先 `setLocale` 再 mount（这与 `ComposerBar.vue` 用 `useI18n()` 的响应式路径不同，两种写法本仓库都有先例）。
  - 结构样板：该文件既有的 `todo()`/`base` 与 `data-testid`（`todo-read-all`/`todo-close`/`todo-count`）。
- 验证：`cd editors/vscode/webview && ./node_modules/.bin/vitest run` → 全 pass，含新用例。

## Done criteria

- [ ] `cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit` exit 0
- [ ] `cd editors/vscode/webview && ./node_modules/.bin/vitest run` 全 pass（含 TodoPanel 英文渲染新用例）
- [ ] `cd editors/vscode && npm test` 全 pass（含 `l10n.test.ts`）
- [ ] Step 4 两条残留检查 0 命中
- [ ] `git status --porcelain` 只出现 in-scope 文件
- [ ] `plans/README.md` 本计划状态行更新

## STOP conditions

- 基线命令在改动前就不绿。
- 加键后 `vue-tsc` 报 `I18nKey` 缺键（说明只加了一边字典）→ 补齐 zh/en 两边。
- `l10n.test.ts` 报缺翻译 → 补 `l10n/bundle.l10n.zh-cn.json`。
- 需要改 `frontend/src/components/ForebrainPromptTextarea.vue` 或 `frontend/src/assets/main.css`。
- 某步验证失败两次后仍不绿。

## Maintenance notes

- 以后给插件加 webview 文案，一律走 `frontend/src/locales/index.ts` 的 `t`；加宿主文案，一律 `vscode.l10n.t` 并同步 `l10n/bundle.l10n.zh-cn.json`（`l10n.test.ts` 会拦）。
- 评审重点：`renderPanelHtml` 的默认值是否仍是英文（否则现有测试与未传参调用会变性）；`panel.ts` 是否真的把 `copy` 传到了 `renderWebviewHtml` 的 `missingBuildHtml` 路径。
- 明确推迟：插件内其它语言（日/韩等）；`panelHtml` 里 `missingBuildHtml` 的 `<pre>` 命令文本是否本地化（命令本身不译）。
