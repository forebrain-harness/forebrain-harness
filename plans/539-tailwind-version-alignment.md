# Plan 539: 两个应用与共享组件统一到 Tailwind v4，用构建产物和视觉验收证明类名真正生效

- **Generated and delivered by**: qoqo/DeepSeek-Flash@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch frontend/package.json
> frontend/pnpm-lock.yaml frontend/pnpm-workspace.yaml frontend/vite.config.ts
> frontend/tailwind.config.js frontend/postcss.config.js
> frontend/src/assets/main.css editors/vscode/webview/package.json
> editors/vscode/webview/vite.config.ts editors/vscode/webview/tailwind.config.js
> editors/vscode/webview/postcss.config.js
> ai-elements-vue/packages/shadcn-vue/package.json
> ai-elements-vue/packages/shadcn-vue/components/ui/dropdown-menu/DropdownMenuContent.vue
> ai-elements-vue/packages/shadcn-vue/components/ui/popover/PopoverContent.vue`
> 成功后，跑 `git diff --stat 1cec849d1a090429140ddbbfad421dbda2182030 --
> frontend editors/vscode/webview ai-elements-vue/packages/elements/src
> ai-elements-vue/packages/shadcn-vue` 与 `git status --porcelain -- <同一路径>`。
> 再确认内容锚（**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -c '"tailwindcss": "\^3.4.15"' frontend/package.json                    # 期望 1
> grep -c '"tailwindcss": "\^3.4.15"' editors/vscode/webview/package.json      # 期望 1
> grep -c '"@tailwindcss/vite": "\^4.3.3"' ai-elements-vue/packages/shadcn-vue/package.json  # 期望 1
> grep -c '"tailwindcss": "catalog:"' ai-elements-vue/packages/shadcn-vue/package.json       # 期望 1
> grep -c 'tailwindcss: \^4.1.17' ai-elements-vue/pnpm-workspace.yaml           # 期望 1
> grep -c 'tailwindcss: \^4.1.17' frontend/pnpm-workspace.yaml                  # 期望 1
> grep -c "'@repo/shadcn-vue': shadcnRoot" frontend/vite.config.ts             # 期望 1
> grep -c "'@repo/shadcn-vue': resolve(repoRoot" editors/vscode/webview/vite.config.ts  # 期望 1
> grep -c '^@tailwind base;' frontend/src/assets/main.css                      # 期望 1
> grep -c '^@tailwind components;' frontend/src/assets/main.css                # 期望 1
> grep -c '^@tailwind utilities;' frontend/src/assets/main.css                 # 期望 1
> grep -c 'tailwindcss: {}' frontend/postcss.config.js                         # 期望 1
> grep -c 'tailwindcss: {}' editors/vscode/webview/postcss.config.js           # 期望 1
> grep -c 'max-h-(--reka-dropdown-menu-content-available-height)' ai-elements-vue/packages/shadcn-vue/components/ui/dropdown-menu/DropdownMenuContent.vue  # 期望 1
> grep -c 'origin-(--reka-popover-content-transform-origin)' ai-elements-vue/packages/shadcn-vue/components/ui/popover/PopoverContent.vue  # 期望 1
> grep -c '"tw-animate-css": "\^1.4.0"' ai-elements-vue/packages/shadcn-vue/package.json  # 期望 1
> grep -c 'data-\[state=open\]:animate-in' ai-elements-vue/packages/shadcn-vue/components/ui/popover/PopoverContent.vue  # 期望 1
> grep -c '^@import "tw-animate-css";' frontend/src/assets/main.css           # 期望 0（当前缺失）
> grep -c '"tw-animate-css"' frontend/package.json                            # 期望 0（当前缺失）
> grep -c '"tw-animate-css"' editors/vscode/webview/package.json              # 期望 0（当前缺失）
> grep -c 'version: 3.4.19' frontend/pnpm-lock.yaml                            # 期望 2
> grep -c 'content:' frontend/tailwind.config.js                               # 期望 1
> grep -c "^import base from '../../../frontend/tailwind.config.js'" editors/vscode/webview/tailwind.config.js  # 期望 1
> grep -c 'shadow-none !outline-none focus:!outline-none' frontend/src/components/ForebrainPromptTextarea.vue  # 期望 1
> rg -n '[a-z-]+-\(--' frontend/src editors/vscode/webview/src ai-elements-vue/packages --glob '*.{vue,ts,css}' | wc -l  # 期望 15
> (rg -n '@apply' frontend/src editors/vscode/webview/src ai-elements-vue/packages --glob '*.{css,vue,ts}' || true) | wc -l  # 期望 0
> ```
>
> 生产源码的旧式前置 `!` 还有一个精确前缀集合计数：对 `frontend/src`、
> `editors/vscode/webview/src`、`ai-elements-vue/packages/elements/src`、
> `shadcn-vue/{components,lib}` 跑 Step 3 的命令，基线是 **27 行**。该正则不匹配
> JavaScript 否定运算；不要用宽松的 `!` 计数代替。

## Status

- **Priority**: P3（全局样式编译器升级，不改产品功能；但共享组件已经写入 v4 语法，继续用
  v3 扫描会让部分工具类没有 CSS）
- **Effort**: M（两个应用的依赖/构建入口、一份共享 CSS、27 行旧 important、13 处 bare
  `rounded`、3 个应用自有 `outline-none` 文件，以及完整浏览器/视觉验证）
- **Risk**: MED（v4 会改变 preflight、工具类命名和部分默认值；风险通过前后构建产物、全量
  e2e、截图和真实 VS Code 验收控制，而不是靠 typecheck）
- **Depends on**: none
- **Category**: tech-debt / dependencies & migration（审计 F28）
- **Planned at**: commit `1cec849d`（dev），2026-12-18。基线完整 SHA 为
  `1cec849d1a090429140ddbbfad421dbda2182030`。下文行号按本次读取位置记录；
  内容锚优先于行号。本计划阶段只读核对，未运行 install/build/test/e2e。

## Why this matters

`frontend` 与 VS Code webview 并不是消费共享组件的预编译 CSS，而是把
`ai-elements-vue` 的 `.vue`/`.ts` 源码直接放进自己的 Vite 图，再由本应用的 Tailwind v3
扫描类名。共享组件已经声明 Tailwind v4，并仍含 `max-h-(--reka-…)`、`origin-(--reka-…)`
等 v4 简写；错位发生在**应用编译器生成工具类**这一环，不是 `@apply`（当前为 0）或
构建产物链接。共享组件同时使用 `animate-in`/`fade-in-0`/`zoom-in-95`，共享包也声明了
`tw-animate-css`，但两个应用既没有显式依赖也没有 CSS import，动画规则同样没有来源。
继续把共享库钉回旧语法会持续抵消上游更新；证据支持把两个应用升到共享侧已经使用的 v4，
并用产物断言证明布局与动画规则终于存在。

## Current state

### 版本与同一个生产 workspace

- `frontend/package.json:59`：`"tailwindcss": "^3.4.15"`。
- `editors/vscode/webview/package.json:25`：同一条 `"tailwindcss": "^3.4.15"`。
- `frontend/pnpm-lock.yaml:216-218,414-416`：两个 importer 都实际解析为 `3.4.19`，所以 drift
  中 `version: 3.4.19` 的计数是 **2**。
- `ai-elements-vue/packages/shadcn-vue/package.json:6`：`"@tailwindcss/vite": "^4.3.3"`；
  :19：`"tailwindcss": "catalog:"`。
- `ai-elements-vue/pnpm-workspace.yaml:18-24`：catalog 的 `tailwindcss` 是 `^4.1.17`。
- 实际生产 workspace 是 `frontend/pnpm-workspace.yaml:1-5`：它同时包含 frontend、webview、
  elements、shadcn-vue；其 catalog :39 也是 `^4.1.17`。`frontend/pnpm-lock.yaml:78-80`
  已把该 catalog 解析为 **4.3.3**，shadcn importer :311-355 的 `@tailwindcss/vite` 与
  `tailwindcss` 也都是 **4.3.3**。

另有一处预存证据漂移：`ai-elements-vue/pnpm-lock.yaml:261-265` 的独立 workspace importer
仍写 `@tailwindcss/vite` specifier `^4.1.17`，而对应 package.json 已是 `^4.3.3`；该独立锁
文件把 Tailwind 解为 4.1.17。frontend 生产锁文件没有这处漂移。**本计划不把独立
`ai-elements-vue` 文档站/锁文件重建扩大进来；生产构建只以 frontend workspace 为准。**

### 两边都吃共享源码，错位在类名生成

`frontend/vite.config.ts:10-11,34-42`：

```ts
const elementsRoot = resolve(root, 'ai-elements-vue/packages/elements')
const shadcnRoot = resolve(root, 'ai-elements-vue/packages/shadcn-vue')
// …
'@repo/elements': resolve(elementsRoot, 'src'),
'@repo/shadcn-vue': shadcnRoot,
```

`editors/vscode/webview/vite.config.ts:32-40` 同样把 `@repo/elements` 与
`@repo/shadcn-vue` resolve 到仓库源码；`tsconfig.json` 也指向同一路径。webview 的
`src/main.ts:6` 和 `src/sessions-main.ts:4` 都 `import '@/assets/main.css'`，而 `@` alias
指向 `frontend/src`，所以 chat 与 Sessions 两个 bundle 也复用同一份 CSS。

`frontend/tailwind.config.js:3-9` 显式扫描 elements 与 shadcn-vue 源码；
`editors/vscode/webview/tailwind.config.js:1-17` import 这份 config 后，又加入 webview 和
frontend 源码。两个 `postcss.config.js` 都是 `tailwindcss: {}` + `autoprefixer: {}`；
`frontend/src/assets/main.css:1-3` 是：

```css
@tailwind base;
@tailwind components;
@tailwind utilities;
```

共享侧仍是 v4 类名。`DropdownMenuContent.vue:31` 同一 class 字符串中同时有：

```text
max-h-(--reka-dropdown-menu-content-available-height)
origin-(--reka-dropdown-menu-content-transform-origin)
```

`ContextMenuContent.vue:27` 也有 `max-h-(…)`；`PopoverContent.vue:38` 有
`origin-(--reka-popover-content-transform-origin)` 与 `outline-hidden`。全部生产源码共有
15 行 `xxx-(--var)` 候选，全部在 shadcn-vue；frontend/webview 自有源码为 0。
`ProviderCombobox.vue:78-103` 在产品路径使用上述 PopoverContent，webview 的
`components/settings/ModelRow.vue:26-50` 使用上述 DropdownMenuContent。

动画依赖也有实证缺口：上述两个组件的 class 字符串含 `animate-in`、`fade-in-0`、
`zoom-in-95` 和对应 closed/out 变体；`ai-elements-vue/packages/shadcn-vue/package.json:20`
声明 `tw-animate-css: ^1.4.0`，生产锁文件 :355-357 已解析 1.4.0，但两个应用的
package.json 都没有该依赖，`frontend/tailwind.config.js:73` 的 `plugins` 为空，main.css
也没有 `@import "tw-animate-css"`。上游 `dist/tw-animate.css` 实际定义 `--animate-in` 对应的
`enter`、`--animate-out` 对应的 `exit` 以及 `@keyframes enter`/`@keyframes exit`，所以仅升级
Tailwind 仍不足以生成这些动画。

因此不能得出“构建完全独立、错位不咬人”的结论。本计划也不预先声称某个页面当前已经
破版：第一步必须先构建并检查 CSS 是否缺失；没有运行证据时只报告确定的语言/编译器错位。

### v3→v4 不只是换三条指令

两个应用自有源码的 `@apply` 为 0，故本计划没有 `@apply` 迁移工作。需要处理的是：

| 项目 | 实测现状 | 迁移决定 |
|---|---|---|
| CSS 入口 | 3 条 `@tailwind` | 改为 `@import "tailwindcss"`；以 `@config` 保留现有 theme，以 `@custom-variant dark` 保留 dark class 行为，以 `@source` 显式覆盖 frontend 与共享源码 |
| PostCSS | 两个应用各一份 `tailwindcss` + `autoprefixer` config | 改用共享侧已有的 `@tailwindcss/vite`，删除两份 PostCSS config 与不再直接需要的依赖 |
| 动画 | 共享声明 `tw-animate-css ^1.4.0`，应用依赖和 CSS import 均为 0 | 两个应用显式加入同版本依赖，并在 `@import "tailwindcss"` 后立即 `@import "tw-animate-css"`；产物和 CSSOM 同时检查 `animate-in` 与 `enter/exit` |
| 旧 important | 生产范围共 **27 行**（应用 22，含 main.css 一条注释；共享 5） | v4 仍兼容旧位置但已标记 deprecated；统一为官方后置形式。只在 class 字符串和对应注释中把 `!h-7`、`focus:!ring-0` 等改为 `h-7!`、`focus:ring-0!`；禁止全仓跑升级 codemod |
| preflight | `main.css:322-334` 现有 base 只有 html/body；v4 默认边框改 `currentColor`、placeholder 改当前色 50%、按钮不再默认 pointer | 保留 v3 可见行为：gray-200 边框、gray-400 placeholder、未禁用按钮 pointer；不写 dialog 规则（源码无 `<dialog>`），不覆盖已有 utility/token |
| bare `rounded` | 应用 4 行/3 文件；共享 9 行/9 文件 | 改为 `rounded-sm`，保留 v3 的 0.25rem 视觉含义；不改已经是 `rounded-md/lg` 的类 |
| 应用 `outline-none` | `AskTabs.vue:13`、`PlanApprovalDock.vue:68`、`ForebrainPromptTextarea.vue:866` | 这些应用自有旧写法改为 `outline-hidden`；带 variant/important 的一并改，如 `focus:outline-hidden!` |
| 共享 `outline-none` | 多个新 shadcn 组件按 v4 语义使用 | 保留，不按 v3 反向改写；共享库不是一张可以用同一 codemod 处理的纯 v3 源码表 |
| 其它改名候选 | 应用自有 `shadow-sm`、`rounded-sm`、`blur-sm` 均为 0，bare `ring` 无实际 class 命中 | 不制造额外 diff；若 drift 后出现真实 class 命中，STOP 重新盘点 |
| v4 删除项 | deprecated utility、CSS `theme()`、`corePlugins`/`safelist`/`separator`、实际 HTML `hidden` 属性均为 0 | 不为不存在的情况加兼容代码；出现命中时先补迁移表 |

`frontend/tailwind.config.js:10-73` 的字体、HSL CSS variable 映射、radius 和
`boxShadow.xs` 都必须保留；删除 v3 的 `content`，把 `darkMode: 'class'` 迁成等价的
`@custom-variant dark (&:where(.dark, .dark *))`，而不是让 v4 回退到系统 prefers-color-scheme。
`main.css:48-77` 的 shadcn token 桥以及 :128 后的 webview dark tokens 是视觉契约，不能借升级
改色。Tailwind 官方 v4 浏览器底线是 Safari 16.4 / Chrome 111 / Firefox 128；若产品仍需支持
更早浏览器，本计划必须 STOP，不能静默缩窄支持范围。

### 已有验收面

`frontend/e2e/visual.spec.ts:11-19,77-87` 对 `/`、`/projects`、`/subagents`、
`/permissions`、`/tools`、`/memories`、`/settings` 在 dark/light rail 下截图；
`flat-pages.spec.ts:11-34` 还覆盖 `/rules`、`/skills`、`/workshop`。
`settings-models.spec.ts:54-140` 已实际打开 provider combobox 和 protocol select 并截图。
`radius.spec.ts:74-150` 扫全部主页面、settings tabs、project tabs 与已知 dialog。
`scripts/acceptance/web_e2e.sh:283-309` 支持任务 scoped specs，但这次是全局编译器变更，
done criteria 明确选择**全量浏览器 suite**，不是只跑四个视觉 spec。

## Approach

1. **升级 v3 侧，不把共享侧钉回 v3。** 两个应用都声明 `tailwindcss: "catalog:"`、
   `@tailwindcss/vite: ^4.3.3` 和 `tw-animate-css: ^1.4.0`，复用 frontend catalog/锁文件；
   Tailwind 生产版本统一落在 4.3.3，动画包统一落在 1.4.0。共享 package.json、catalog 和
   独立 ai-elements lock 不改。
2. **使用 Vite plugin，去掉第二条 PostCSS Tailwind 路径。** 两个 `vite.config.ts` 都
   `import tailwindcss from '@tailwindcss/vite'` 并加入 `plugins`；删除两个
   `postcss.config.js`、两个应用的 `autoprefixer`/`postcss` 直接依赖以及 webview 的旧
   `tailwind.config.js`。frontend config 只保留 theme/plugins；dark class 由 main.css 的
   `@custom-variant` 承担。
3. **共享 main.css 用相对自身的稳定路径。** 顶部目标形状为：

   ```css
   @import "tailwindcss";
   @import "tw-animate-css";
   @custom-variant dark (&:where(.dark, .dark *));
   @config "../../tailwind.config.js";
   @source "../";
   @source "../../../ai-elements-vue/packages/elements/src";
   @source "../../../ai-elements-vue/packages/shadcn-vue/components";
   @source "../../../ai-elements-vue/packages/shadcn-vue/lib";
   ```

   `@config`/`@source` 相对 `frontend/src/assets/main.css`。Vite 自动扫描各应用自己的 root；
   `@source "../"` 保证 webview 构建也扫到复用的 frontend 源码，另外三条保证两个构建都扫到
   共享源码。不得靠放宽文件系统权限或复制一份 webview CSS 来解决。

   在现有 `@layer base`（main.css:322-334）中加入官方 v3 兼容规则，保持 bare `border`、
   placeholder 和按钮的当前视觉，而不是逐个组件改设计：

   ```css
   *,
   ::before,
   ::after,
   ::backdrop,
   ::file-selector-button {
     border-color: var(--color-gray-200, currentColor);
   }
   input::placeholder,
   textarea::placeholder {
     color: var(--color-gray-400);
   }
   button:not(:disabled),
   [role="button"]:not(:disabled) {
     cursor: pointer;
   }
   ```

4. **只迁移证据列出的旧类名。** 前置 important 的位置、bare `rounded`、应用自有
   `outline-none` 逐项修改；不对共享库做全量 Tailwind upgrade codemod，避免把已经是 v4 的
   `rounded-sm`、`outline-none` 等再次改写。
5. **先红后绿。** 改前从两个应用构建 CSS，证明目标 Reka custom property 与 animate/keyframes
   不在产物；改后同样命令必须出现。`settings-models.spec.ts` 增加浏览器 CSSOM/computed-style
   断言，直接找包含 `--reka-popover-content-transform-origin` 的 `transform-origin` 规则、
   `animate-in` 的 `enter` 动画以及 `@keyframes enter`/`@keyframes exit`，而不是只断言弹层
   “能打开”。
6. **视觉验收是硬门。** 本计划不是重新设计，不得顺便改配色、圆角、阴影或布局。前后截图要
   人工对照；若需要任何超出“恢复缺失规则/保持旧类名含义”的视觉调整，STOP，先按 owner 的
   `frontend-design` 硬流程产出产品级单文件 HTML 并取得确认。未做 web 与真实 VS Code 视觉
   确认不得标记 DONE。

## Files to change

| 文件 | 改动 |
|---|---|
| `frontend/package.json`、`editors/vscode/webview/package.json` | Tailwind 改 `catalog:`；devDependencies 新增 `@tailwindcss/vite ^4.3.3` 与 `tw-animate-css ^1.4.0`；移除直接 `autoprefixer`/`postcss` |
| `frontend/pnpm-lock.yaml` | 只在 frontend workspace 执行 install，收敛三个 importer 的 Tailwind/Vite plugin 版本 |
| `frontend/vite.config.ts`、`editors/vscode/webview/vite.config.ts` | 注册 `@tailwindcss/vite`，保留现有 Vue aliases 与 build outputs |
| `frontend/src/assets/main.css` | Tailwind import 后立即引入 `tw-animate-css`；改 v4 config/source 与 dark custom variant；加入三条 v3 preflight 兼容规则；把 `:where(.forebrain-table) th { text-align: left }` 等被 v4 layered utility 覆盖的默认规则移入 `@layer base`（否则 unlayered 规则压过 `.text-center`）；同步更新 :1716 附近旧 important 示例注释；tokens 不动 |
| `frontend/tailwind.config.js` | 删除 `content` 与已迁往 CSS 的 `darkMode`，保留 theme/plugins |
| `frontend/postcss.config.js`、`editors/vscode/webview/postcss.config.js` | 删除，避免旧 PostCSS Tailwind 路径继续生效 |
| `editors/vscode/webview/tailwind.config.js` | 删除；自动 root + main.css 的显式 `@source` 取代继承/覆盖 content |
| `frontend/e2e/settings-models.spec.ts` | 在已有 provider combobox case 增加 CSSOM `transform-origin`、gray-200 边框、按钮 cursor 断言与既有截图复核 |
| `frontend/e2e/file-editor.spec.ts` | tw-animate-css 使 `DialogContent` 打开动画首次真正生效；点击 ProseMirror 前确定性等待 open 动画 finish（Web Animations API），不弱化断言、不关闭动画（修订于 2026-12-19，原计划遗漏该测试面） |
| `editors/vscode/webview/src/components/ComposerBar.vue`；`frontend/src/views/{ChatView,SkillsView,SubagentsView,ToolsView}.vue`；`frontend/src/components/{chat/ComposerPlusMenu,common/TablePager,ForebrainPromptTextarea,mcp/McpServerDrawer,mcp/McpServersTable,project/ProjectSkills,settings/AppearanceTab,settings/form/SettingsField,settings/SettingsSharedSkillsTab,subagents/SubagentConfigDrawer,workshop/EvalsTab}.vue`；`frontend/src/gallery/ComponentGallery.vue` | 只改证据命中的前置 important；不动模板逻辑 |
| `frontend/src/components/{ForebrainPromptTextarea,chat/AskTabs,chat/PlanApprovalDock}.vue` | 应用旧 `outline-none` 改 `outline-hidden`，variant/important 同步；ForebrainPromptTextarea 另改 bare `rounded` |
| `frontend/src/views/ProjectsView.vue`、`frontend/src/components/settings/LspTab.vue` | bare `rounded` 改 `rounded-sm` |
| `ai-elements-vue/packages/elements/src/tool/ToolHeader.vue`；`shadcn-vue/components/ui/{button-group/ButtonGroupSeparator,context-menu/ContextMenuItem,dropdown-menu/DropdownMenuItem,menubar/MenubarItem}.vue` | 共享生产源码的 5 行前置 important 改后置；其它 v4 类名不动 |
| `ai-elements-vue/packages/elements/src/{commit/CommitFile,file-tree/FileTreeFolder,file-tree/FileTreeFile,queue/QueueItemImage,queue/QueueItemAction,queue/QueueItemFile,prompt-input/PromptInputAttachment}.vue`；`ai-elements-vue/packages/shadcn-vue/components/ui/tags-input/{TagsInputItemText,TagsInputItemDelete}.vue` | 9 处 bare `rounded` 改 `rounded-sm` |

**不改**：`ai-elements-vue/package.json`、`ai-elements-vue/pnpm-lock.yaml`、
`ai-elements-vue/pnpm-workspace.yaml`、`ai-elements-vue/apps/**`、`frontend/pnpm-workspace.yaml`、
共享组件的 v4 简写、`pkg/gateway/dist` 的默认输出、任何产品文案/配色/token/布局、Go 源码。
构建与 e2e 临时产物一律放 `mktemp -d` 或 acceptance script 的 scratch WORK，不提交。

## Verification

```bash
# 依赖与两个应用各自的门禁；每个子 shell 都从仓库根执行
( cd frontend && pnpm install && pnpm typecheck && pnpm test && pnpm build )
( cd editors/vscode/webview && pnpm typecheck && pnpm test && pnpm build )

# 本次计划明确要求全量浏览器 suite（全局样式编译器触及所有页面）
rm -rf /tmp/forebrain-539-full-e2e
FOREBRAIN_E2E_WORK=/tmp/forebrain-539-full-e2e scripts/acceptance/web_e2e.sh
# 期望结尾：web e2e: PASS；截图：/tmp/forebrain-539-full-e2e/shots

# 版本、旧语法与锁文件
( cd frontend && pnpm --filter forebrain-frontend --filter @forebrain/vscode-webview \
  --filter @repo/shadcn-vue list tailwindcss @tailwindcss/vite tw-animate-css --depth=0 )
# 期望三个 importer 的 Tailwind/Vite plugin 均为 4.3.3、tw-animate-css 均为 1.4.0
rg -n 'version: 3\.4\.19|tailwindcss@3\.' frontend/pnpm-lock.yaml   # 必须空
rg -n '^@tailwind (base|components|utilities);' frontend/src editors/vscode/webview/src  # 必须空
```

`frontend` 默认 build 会写 `pkg/gateway/dist`，webview 默认写自身 `dist`；这些是项目既有
验证路径。前后 A/B 证据则必须使用 Step 1/4 的显式临时 `--outDir`，不能用旧 dist 猜测。

## Steps

### Step 1 — 改前构建两个产物，复现 v4 类名没有进入 CSS，并保存视觉基线

先建一个临时根，显式输出到临时目录：

```bash
rm -rf /tmp/forebrain-539-before
mkdir -p /tmp/forebrain-539-before
( cd frontend && pnpm build --outDir /tmp/forebrain-539-before/frontend --emptyOutDir )
( cd editors/vscode/webview && pnpm build --outDir /tmp/forebrain-539-before/webview --emptyOutDir )
rg -n --glob '*.css' -- '--reka-dropdown-menu-content-available-height|--reka-popover-content-transform-origin' \
  /tmp/forebrain-539-before/frontend
rg -n --glob '*.css' -- '--reka-dropdown-menu-content-available-height|--reka-popover-content-transform-origin' \
  /tmp/forebrain-539-before/webview
rg -n --glob '*.css' 'animate-in|@keyframes enter|@keyframes exit' /tmp/forebrain-539-before/frontend
rg -n --glob '*.css' 'animate-in|@keyframes enter|@keyframes exit' /tmp/forebrain-539-before/webview
```

**Verify（红）**：四条 `rg` 都应各自为空、退出码 1；若已经产出这些规则，说明 finding
已被修复或构建路径不同，STOP。再运行任务 scoped 基线：

```bash
rm -rf /tmp/forebrain-539-before/e2e
FOREBRAIN_E2E_WORK=/tmp/forebrain-539-before/e2e \
FOREBRAIN_E2E_SPEC="e2e/visual.spec.ts e2e/flat-pages.spec.ts e2e/settings-models.spec.ts e2e/radius.spec.ts" \
  scripts/acceptance/web_e2e.sh
```

期望 `web e2e: PASS`，截图在 `/tmp/forebrain-539-before/e2e/shots`。若基线本身失败，先报告，
不把预存失败算到迁移上。

### Step 2 — 对齐依赖、Vite plugin 与 v4 CSS source

按 `Files to change` 修改两个 package.json、两个 Vite config、main.css 和 frontend
`tailwind.config.js`，删除两个 PostCSS config 与 webview 旧 Tailwind config。保留所有现有
aliases、两个 webview entry、`outDir` 和 theme tokens；把 dark class 行为迁到
`@custom-variant`，并把 Approach 中三条 preflight 兼容规则放进现有 `@layer base`。

然后在 frontend workspace 执行一次 `pnpm install`，只让 `frontend/pnpm-lock.yaml` 承担生产
锁文件更新；不要进入 `ai-elements-vue` 再跑一次 install。

**Verify**：

```bash
( cd frontend && pnpm --filter forebrain-frontend --filter @forebrain/vscode-webview \
  --filter @repo/shadcn-vue list tailwindcss @tailwindcss/vite tw-animate-css --depth=0 )
```

期望三个 importer 都显示 Tailwind/Vite plugin 4.3.3 与 tw-animate-css 1.4.0。出现 3.x、
4.1.17、动画包缺失或同一 importer 两个大版本时 STOP，不通过手改锁文件伪造一致。

### Step 3 — 只迁移已盘点的旧类名

前置 important 的查找命令如下，基线应为 27 行，完成后应为空：

```bash
rg -n --pcre2 '!(?:h|w|min-h|min-w|max-h|max-w|p|px|py|pt|pb|pl|pr|m|mx|my|mt|mb|ml|mr|border|bg|text|font|leading|tracking|rounded|shadow|outline|ring|flex|grid|block|inline|hidden|items|justify|content|self|gap|space|opacity|z)-' \
  frontend/src editors/vscode/webview/src ai-elements-vue/packages/elements/src \
  ai-elements-vue/packages/shadcn-vue/components ai-elements-vue/packages/shadcn-vue/lib \
  --glob '*.{vue,ts,css}'
```

逐条把 important 移到 utility 末尾，例如：

- `!h-[34px]` → `h-[34px]!`；`!px-2 !pb-2` → `px-2! pb-2!`；
- `focus:!ring-0` → `focus:ring-0!`；
- `data-[variant=destructive]:*:[svg]:!text-destructive-foreground` →
  `data-[variant=destructive]:*:[svg]:text-destructive-foreground!`。

把 `Files to change` 列出的应用/共享 bare `rounded` 改成 `rounded-sm`。只在这三个应用文件
迁移旧 outline 语义：

- `AskTabs.vue` 与 `PlanApprovalDock.vue`：`outline-none` → `outline-hidden`；
- `ForebrainPromptTextarea.vue`：`!outline-none` → `outline-hidden!`，
  `focus:!outline-none` → `focus:outline-hidden!`，`focus-visible:!outline-none` →
  `focus-visible:outline-hidden!`；两个 `ring-0` 只改 important 位置。

共享库的 `outline-none` 保留。main.css 注释里的 `` `!h-[26px]` `` 改为 `` `h-[26px]!` ``，
使代码与注释一致。

**Verify**：上述 `rg` 必须空；另用精确 token 搜索确认 `Files to change` 中不再有 bare
`rounded`，且 `AskTabs`/`PlanApprovalDock`/`ForebrainPromptTextarea` 不再有旧 outline 写法。
不得出现对 JavaScript `!condition`、CSS `!important` 或共享 v4 `outline-none` 的批量误改。

### Step 4 — 改后重建并加浏览器 CSSOM 回归断言

用另一个临时目录重复 Step 1 的两个 build：

```bash
rm -rf /tmp/forebrain-539-after
mkdir -p /tmp/forebrain-539-after
( cd frontend && pnpm build --outDir /tmp/forebrain-539-after/frontend --emptyOutDir )
( cd editors/vscode/webview && pnpm build --outDir /tmp/forebrain-539-after/webview --emptyOutDir )
rg -n --glob '*.css' -- '--reka-dropdown-menu-content-available-height|--reka-popover-content-transform-origin' \
  /tmp/forebrain-539-after/frontend
rg -n --glob '*.css' -- '--reka-dropdown-menu-content-available-height|--reka-popover-content-transform-origin' \
  /tmp/forebrain-539-after/webview
for root in /tmp/forebrain-539-after/frontend /tmp/forebrain-539-after/webview; do
  rg -q --glob '*.css' 'animate-in' "$root" &&
  rg -q --glob '*.css' '@keyframes enter' "$root" &&
  rg -q --glob '*.css' '@keyframes exit' "$root" || exit 1
done
```

**Verify（绿）**：前两条命令各自都必须在对应应用的 CSS 中命中两个 custom property；for
循环还必须对两个应用分别找到 `animate-in`、`@keyframes enter`、`@keyframes exit`，静默
退出 0。若只命中一个应用或动画规则缺失，先检查 `@source` 与 tw-animate-css import，不得
复制 CSS 或恢复 v3。

在 `frontend/e2e/settings-models.spec.ts` 已有的 provider combobox 打开路径中，对
`[data-slot="popover-content"]` 遍历同源 `document.styleSheets` 的 `CSSStyleRule`，断言至少
一条规则的 `style.transformOrigin` 包含 `--reka-popover-content-transform-origin`。同一 case
还要断言：open popover 的 computed `animationName` 为 `enter`；同源 stylesheet 中同时存在
`@keyframes enter` 与 `@keyframes exit`；bare-border popover 的 computed `borderTopColor`
仍为 v3 gray-200 的 `rgb(229, 231, 235)`，provider trigger 的 computed `cursor` 仍为
`pointer`。断言要等待 popover 可见后执行；不要用固定 sleep 代替 Playwright 的 visible
等待。

**Verify**：

```bash
rm -rf /tmp/forebrain-539-after/cssom-e2e
FOREBRAIN_E2E_WORK=/tmp/forebrain-539-after/cssom-e2e \
FOREBRAIN_E2E_SPEC=e2e/settings-models.spec.ts scripts/acceptance/web_e2e.sh
```

期望 `web e2e: PASS`，新增 CSSOM 断言真实运行。

### Step 5 — 跑两个应用的 typecheck/test/build 与全量浏览器 suite

严格执行 `## Verification` 中 frontend 与 webview 的独立 `pnpm typecheck/test/build`，然后
不带 `FOREBRAIN_E2E_SPEC` 跑全量脚本：

```bash
rm -rf /tmp/forebrain-539-after/full-e2e
FOREBRAIN_E2E_WORK=/tmp/forebrain-539-after/full-e2e scripts/acceptance/web_e2e.sh
```

截图固定保存到 `/tmp/forebrain-539-after/full-e2e/shots`。

**Verify**：六个应用命令全过；全量脚本结尾 `web e2e: PASS`；不能用 scoped run 替代。

### Step 6 — 做 web 与真实 VS Code 的视觉确认，未确认不收口

先把 Step 1 的 `/tmp/forebrain-539-before/e2e/shots` 与 Step 5 的
`/tmp/forebrain-539-after/full-e2e/shots` 按同名文件并排复核，并检查：

- `/component-gallery.html`：Input、两个 Select、Textarea、Checkbox、RadioGroup、Switch、表格
  与分页；Select 在窄窗口底部仍限高、可滚动、选项不越出 viewport。
- `/settings?tab=models`：添加/编辑 drawer 的 provider combobox、protocol select、长选项、
  保存/取消按钮；`/settings?tab=appearance`：navy/teal/graphite 与 dark/light rail。
- `/`：composer footer padding、加号菜单、附件删除按钮、Ask/Approval 的 focus outline；
  `flat-pages`/`radius` 覆盖的其余主页面、settings/project tabs 和 dialogs 不得出现新边框、
  圆角、阴影或排版漂移。

真实 VS Code 不得使用个人当前窗口。先按 README:181-197 构建，并跑仓库已有的隔离
integration runner。`runTests.ts:143-171` 会写 scratch home 设置，使用独立
`--user-data-dir`、`--extensions-dir`、`--disable-extensions`，并把 peer/socket 放进 scratch；
它结束时清理自己 stage 的 vendor：

```bash
export PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
make build
( cd frontend && pnpm --filter @forebrain/vscode-webview build --emptyOutDir )
test -f editors/vscode/webview/dist/index.html
test -f editors/vscode/webview/dist/sessions.html
rg -q --glob '*.css' 'animate-in' editors/vscode/webview/dist
rg -q --glob '*.css' '@keyframes enter' editors/vscode/webview/dist
rg -q --glob '*.css' '@keyframes exit' editors/vscode/webview/dist
( cd editors/vscode && npm install && npm run compile && npm run typecheck && npm test )
( cd editors/vscode && npm run test:integration )
```

期望 integration PASS，且 webview `index`/`sessions` 两个新 bundle 都含动画规则。
`--emptyOutDir` 和全新的 user-data 共同排除旧 webview/缓存。若机器没有可用的本机 Code，
runner 会按 `FOREBRAIN_VSCODE_VERSION` 下载 stable；也可把 `FOREBRAIN_VSCODE_PATH` 指向
**可执行文件**后重跑，不得指向一个已经打开的窗口。

再启动一个供人工检查的全新隔离窗口。这个块从仓库根执行；`PATH` 只允许刚构建的
`build/bin` 与系统目录，且 integration 已清掉 stage vendor，所以扩展不会捡个人安装或旧二进制：

```bash
REPO="$PWD"
VSCODE_BIN="${FOREBRAIN_VSCODE_PATH:-$(command -v code)}"
test -n "$VSCODE_BIN" && test -x "$VSCODE_BIN" || { echo "set FOREBRAIN_VSCODE_PATH to the Code executable"; exit 1; }
test -x "$REPO/build/bin/forebrain"
test ! -e "$REPO/editors/vscode/vendor" || { echo "unexpected staged vendor; rerun test:integration cleanup"; exit 1; }
rm -rf /tmp/forebrain-539-vscode
mkdir -p /tmp/forebrain-539-vscode/{home,workspace,user-data/User,extensions,shots,peers,socks}
printf '%s\n' '{"forebrain.home":"/tmp/forebrain-539-vscode/home"}' \
  > /tmp/forebrain-539-vscode/user-data/User/settings.json
PATH="$REPO/build/bin:/usr/bin:/bin" \
FOREBRAIN_HOME=/tmp/forebrain-539-vscode/home \
FOREBRAIN_PEERS_DIR=/tmp/forebrain-539-vscode/peers \
FOREBRAIN_PEER_SOCKET_DIR=/tmp/forebrain-539-vscode/socks \
  "$VSCODE_BIN" --new-window /tmp/forebrain-539-vscode/workspace \
  --user-data-dir=/tmp/forebrain-539-vscode/user-data \
  --extensions-dir=/tmp/forebrain-539-vscode/extensions \
  --extensionDevelopmentPath="$REPO/editors/vscode" \
  --disable-extensions --disable-gpu --skip-welcome --skip-release-notes
```

若 `command -v code` 为空，按 `runTests.ts:15-20` 的示例把 `FOREBRAIN_VSCODE_PATH` 设为本机
Code 可执行文件后重跑；不要复用个人 user-data/extensions。确认 `settings.json` 中的 home 是
上述 scratch，扩展加载的是 `$REPO/editors/vscode` 与刚重建的 webview dist。

在这个新窗口中逐项检查并只截取该隔离窗口（macOS 可用 `screencapture -x -w <路径>` 选择
窗口，不拍整个桌面）：

- chat sidebar：composer padding、加号菜单、附件删除、Ask/Approval focus；open/close 一个工具或
  弹层以确认 `animate-in`/`animate-out` 不是静止缺失。保存
  `/tmp/forebrain-539-vscode/shots/chat-light.png` 与 `chat-dark.png`。
- Sessions view：确认第二个 bundle 正常加载，保存
  `/tmp/forebrain-539-vscode/shots/sessions-light.png`。
- 模型设置中打开 `ModelRow` 的 ⋯ menu：确认 max-height、transform-origin、enter/exit 动画、
  destructive 色；保存 `/tmp/forebrain-539-vscode/shots/models-menu-light.png`。
- light/dark 各检查一次，并把 sidebar 缩到约 340px；保存
  `/tmp/forebrain-539-vscode/shots/models-menu-dark-340.png`，确认无横向溢出。

关闭隔离窗口即按 README:45 结束它自己的 app-server；不得改连个人 app-server。保留 shots
供 review。若前后截图只有缺失 v4/动画规则恢复和本计划明确的兼容类名修正，记录截图路径并
交给 owner 视觉确认；若还需调整视觉设计，STOP 并走 `frontend-design` HTML 设计稿硬流程。

**Verify**：integration PASS；隔离启动参数与 scratch settings 如上；五张指定截图均存在且
人工检查通过，owner 确认后才进入 Done。jsdom、typecheck 或 DOM 中“class 存在”不能替代
这一项。

## Test plan

| 层 | 测试/页面 | 通过判据 |
|---|---|---|
| 改前复现 | frontend + webview 临时 CSS build | 两个产物都没有目标 Reka custom property；证明 v3 扫描确实漏掉 v4 候选 |
| 改后产物 | 同命令、同两个入口 | 两个产物都包含 max-height 所需变量、popover transform-origin、`animate-in`、`@keyframes enter` 与 `@keyframes exit`；不是只有 JS bundle 含字符串 |
| 浏览器 CSSOM/computed style | `frontend/e2e/settings-models.spec.ts` provider combobox | 同源 stylesheet 中存在 transform-origin 规则与 enter/exit keyframes；open popover 的 animationName 为 enter；边框仍为 gray-200，trigger 仍为 pointer |
| 静态回归 | 27 行 important、13 处 bare `rounded`、3 个应用 outline 文件、v3 directives | 旧写法精确 grep 为空；共享 v4 `outline-none` 未被误改；无 JS/CSS `!important` 损伤 |
| frontend 单测/类型/构建 | `( cd frontend && pnpm typecheck && pnpm test && pnpm build )` | 三条均 exit 0 |
| webview 单测/类型/构建 | `( cd editors/vscode/webview && pnpm typecheck && pnpm test && pnpm build )` | 三条均 exit 0；chat 与 Sessions 两个 entry 都产出 |
| 全量浏览器 | `scripts/acceptance/web_e2e.sh` | 全套 PASS，包含 visual、flat-pages、settings-models、radius；不能缩小为本计划 scoped specs |
| web 截图/人工 | gallery、settings/models、appearance、chat、其余 flat/radius 页面 | 前后同名截图已对照；Select/Popover 限高与定位、focus、圆角/阴影/排版无未批准变化；owner 已确认 |
| VS Code 真机 | integration runner + 隔离新窗口；chat、Sessions、模型 ⋯ menu；light/dark、约 340px | integration PASS；scratch home、独立 user-data/extensions、固定 build/bin PATH 与新 webview dist 均有证据；`/tmp/forebrain-539-vscode/shots` 五张截图已确认；不能用个人窗口或 jsdom 替代 |

## Done criteria

- [ ] 两个应用的 `tailwindcss` 都是 `catalog:`，并有 `@tailwindcss/vite ^4.3.3` 与
  `tw-animate-css ^1.4.0`；生产 workspace 三个 importer 的 Tailwind/Vite plugin 都解析为
  4.3.3、tw-animate-css 都为 1.4.0，锁文件不再含 3.4.19。
- [ ] 两个 Vite config 都启用 plugin；旧 PostCSS configs 与 webview 旧 Tailwind config 已删除；
  frontend theme 与 CSS tokens 未改，dark class 已由 `@custom-variant` 保留。
- [ ] main.css 在 Tailwind import 后立即引入 tw-animate-css，并使用 v4 config/source 与
  gray-200 边框、gray-400 placeholder、按钮 pointer 的 v3 preflight 兼容层；两个构建都覆盖
  frontend 与共享源码，且各自生成 `animate-in`、`@keyframes enter`、`@keyframes exit`；三条 v3
  `@tailwind` 指令、27 行前置 important 和清单内 bare `rounded` 全部消失。
- [ ] 改前 CSS 缺失与改后 CSS 命中的命令/输出均保留；frontend 与 webview 两个产物都证明
  Reka max-height/transform-origin 规则存在，新增 CSSOM e2e 也通过。
- [ ] frontend/webview 各自 typecheck、test、build 全过，全量 `web_e2e.sh` PASS。
- [ ] `Test plan` 的 web 与真实 VS Code 视觉项均已检查并获 owner 确认；integration runner
  PASS，隔离窗口使用 scratch home、独立 user-data/extensions 和新 webview dist，
  `/tmp/forebrain-539-vscode/shots` 五张截图齐全；没有用个人窗口或自动化 DOM 断言冒充
  视觉验收，没有未批准的设计变化。
- [ ] 未修改独立 `ai-elements-vue/pnpm-lock.yaml`、apps/www、Go 源码或共享 package.json；
  临时 build/e2e 产物未提交，`git status` 只有本计划列出的文件及按约定更新的状态行。

## STOP conditions

- 任一 drift 锚不符，或 Step 1 已经生成目标 v4 规则（说明现状/路径与计划不同）。
- 出现非零 `@apply`、v4 deprecated utility、CSS `theme()`、不支持 config、实际 HTML `hidden`
  属性、新的直接 Tailwind v3/v4 importer，或应用自有 `shadow-sm`/`rounded-sm`/`blur-sm`/bare
  `ring` 真实 class，当前迁移表不再完整。
- 三个生产 importer 无法落到同一 4.3.3；解决它需要手改 lock、升级共享侧或重建独立
  `ai-elements-vue` workspace。
- 产品需要支持 Safari 16.4 / Chrome 111 / Firefox 128 之前的浏览器；v4 官方不支持这些目标。
- `@source` 仍漏类、tw-animate-css import 后仍缺 `animate-in` 或 enter/exit keyframes，或需要
  复制 main.css、修改 Vite fs 权限、改 Go embed 输出才能通过。
- 必须运行全库 upgrade codemod，或需要改写共享库已经正确的 v4 `outline-none` 等类名。
- 基线 e2e/integration 失败、同一迁移失败合理修正两次仍失败，或失败触及本计划外文件。
- 无法证明隔离窗口加载了新 webview，或需要复用个人 user-data/extensions/app-server 才能完成
  验收；stage vendor 未清理时不得通过删用户文件强行继续。
- 出现超出缺失规则恢复的视觉差异；此时先走 owner 的 `frontend-design` HTML 设计稿与确认
  流程，不得以“升级必然如此”直接接受。

## Maintenance

- 后续升级 ai-elements-vue 时，只需保持 frontend catalog 与共享 `@tailwindcss/vite` 在同一
  v4 可解析版本；禁止重新引入某一应用的 v3 PostCSS Tailwind 路径。
- 新共享源码目录必须加入 main.css 的 `@source`；新应用自己的 root 由 Vite 扫描，复用 frontend
  源码的边界不要靠本机绝对路径。升级或拆分 CSS 入口时必须保留紧随 Tailwind import 的
  `@import "tw-animate-css"`，并用 `animate-in` 与 enter/exit 产物断言防止再次漏掉。
- 新 class 应使用 v4 语法（important 在末尾）；review 共享库升级时要区分“上游已经正确的 v4
  类名”和“本仓应用遗留的 v3 类名”，不要对三棵源码树做无差别替换。
- 独立 `ai-elements-vue/pnpm-lock.yaml` 的预存 manifest/specifier 漂移应另开上游维护任务；
  本计划有意不重建它，后续 reviewer 不应把该锁文件误当生产 frontend 构建证据。
- 任何后续视觉调整仍需遵守 owner 的设计稿先行与截图确认规则，Tailwind 版本对齐不是豁免。

## Implementation Status

**VERDICT: APPROVE**（advisor 只派发与复核，2026-12-19；多轮：补 e2e 动画等待、table 默认进 `@layer base`、恢复 v3 行高/变体 cascade 等）。**已 rebase 后 ff-only 合入 dev `b96f0fee`，worktree 与同名分支已删除，未 push**。

- **Worktree/分支**: `.worktrees/exec-539-tailwind-v4`，分支 `exec-539-tailwind-v4`；已删除。
- **Commits**: `a07daa5a` feat(ui): compile both apps with Tailwind v4 + `4efde552` fix(e2e): settle dialog animation before editor click; layer table default + `b96f0fee` fix(ui): keep Tailwind v3 computed typography and variant-utility wins under v4（最终 47 文件，+233/−660）。
- **评审证据**: frontend install/typecheck/test（213 文件 1910 通过）/build rc=0；webview typecheck/test（13 文件 192 通过）/build rc=0（index.html+sessions.html）；全量 `web_e2e.sh` PASS：**225 passed / 1 skipped（既有 real-LLM）/ 0 failed**（13.4m，`/tmp/forebrain-539-full-e2e/shots`），含 logs.spec（537 回归已由 `69b3e3d5` 修复）。版本/语法 grep 全符合：三 importer 均 tailwindcss 4.3.3 / @tailwindcss/vite 4.3.3 / tw-animate-css 1.4.0，lock 无 v3，`@tailwind` 指令/leading-important/@apply/app outline-none 空。确定性 A/B computed-style：12 状态/3562 元素 box/layout diff 0；剩余仅序列化等价或已确认项（颜色空间、shadow 零槽、outline transparent↔none、rounded-full 表记、SelectValue display 修正）。截图 17 对中 3 对完全相同，13 对仅 4–116 像素亚像素抗锯齿（通道差 ≤14），1 对为 v3 泄漏的 focus ring 在 v4 按 `outline-hidden` 正确消除。
- **偏差（已修订计划）**: `frontend/e2e/file-editor.spec.ts` 等待 modal open 动画结束再点击（tw-animate-css 首次生效）；`main.css` 将 `:where(.forebrain-table) th` 移入 `@layer base` 并新增 v3 行高 `@theme` 长度与三条 v3 晚期 utility 兼容规则；`ForebrainPromptTextarea.vue` 去掉与 `text-base/md:text-sm` 冲突的 `leading-normal`。未做：5 个交互式 VS Code 截图（隔离窗口首屏截图与 integration PASS 有证据；人工视觉确认按 owner 要求不再停）。`make build` 的 install-dictionary rpath 失败为既有问题，按 web_e2e 方式（CGO_LDFLAGS unset）完成构建。**2026-12-19 既有问题清理**：Makefile rpath 已由 `e3e8d299` 修复并跑通 `make build`；`subagent-drawer.spec.ts` 动画等待由 `f80d6101` 修复（scoped spec 5 passed）；`ai-elements-vue/pnpm-lock.yaml` 漂移由 `5fa4bb7e` 重新生成同步。
