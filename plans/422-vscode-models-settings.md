# Plan 422: VS Code 插件的模型管理按设置页版式重排（窄屏 · 订阅账号按服务商 · 编辑器页签）

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。完成后更新 `plans/README.md` 里本计划的状态行（若你是评审派出的执行器、评审负责维护索引，则不要改索引）。
>
> **基线**: dev `6a60e71b`。工作树里已有一批**本计划的 prerequisite、不属于本计划范围**的未提交改动（三面「被引用即拒」与 web 端凭据格/来源卡/弹窗的图标化，owner 2026-12-01 逐条裁决，见下「已落地的前置」）。执行前先 `git status` 核对：这些文件应处于已修改状态；若已被提交，记下 commit，照常继续。
>
> **契约 = 原型** `plans/422-vscode-models-settings-prototype.html`，owner 2026-12-01 确认（「原型已确认」），**sha256 `85ddc54723e225d78259e9ccca0016a7ac683950f5f4055558b7ef1334a0effd`**。drift check 用哈希：`shasum -a 256 plans/422-vscode-models-settings-prototype.html` 对不上即 STOP（owner 改了原型而没通知）。实现以原型的**版式、层级、文案、动作时机**为准，像素不是契约（面板令牌换成真 `--vscode-*` 后颜色会略异，允许）。

## Status

- **Priority**: P0（owner 连续多轮按截图逐条裁决，三面已对齐两条流程，剩下的就是面板本身）
- **Effort**: L（面板重排成设置页版式 + 订阅账号页 + 登录页 + 编辑器页签承载）
- **Risk**: MED（`App.vue` 的面板表面改动大；编辑器页签是新的承载面，复用现成的 `CustomReadonlyEditorProvider` 形状；不动宿主安全面、不动网关）
- **Depends on**: none（前置改动已在工作树）
- **Category**: Feature（VS Code 面板模型管理）
- **Planned at**: 2026-12-01
- **Status**: **APPROVED 并已落 dev**（2026-12-01：rebase 到 `8d51b0ea` 后 ff-only 合入 → dev `12e1cf6e`；worktree `.worktrees/exec-422-vscode-models-settings` 与同名分支已清理。合并态门禁见文末）

## Rulings this plan obeys（owner，2026-12-01）

1. **承载**：窄屏在侧栏 webview 里整页替换对话（设置页版式）；宽屏点标题栏右上角「在编辑器页签打开」得到编辑器页签版（左分类树 + 右设置行）。两者都要，同一套组件。
2. **原生设置里不放假设置、不加只作跳转的说明项。** 模型页是 webview 里按原生设置版式画的，入口只有模型菜单「管理模型」与命令面板 `Forebrain：管理模型`。
3. **文案**：禁止圆点 `·` 作分隔符（协议用 chip，套餐/detail 用括号，账号名用空格）；字段说明、复选框副标、页底总结、解释性段落一律删；**后果与错误类文案保留**。模型行凭据格只写账号名，不写「账号登录」。
4. **动作是图标不是按钮**：行尾只画有事可做的；所有图标按钮同一块悬停底色、同一变亮方式，危险按钮只是亮的颜色是红；**不把某个主动作图标画亮**；登录着的行动作悬停/聚焦才露，失效与未登录的行动作常显；环境变量提供的登录没有动作。存在的动作不能靠悬停才发现。
5. **订阅账号按服务商各管各的**（与 web 一致）：一家一行，与模型行同形；失效 → 未登录 → 正常排序；退出只影响这一家，确认框点名账号（共享凭据文件时写出路径）；409 外部来源如实提示不宣称已退出；登录页只处理点开的那一家。
6. **删除**：被引用的行点删除直接弹「不能删除」并列出引用者，不先问（前置改动已落地面板抽屉，本计划把它搬到新页）。
7. **分类树**：只有「模型管理」「扩展设置」两项，平级同缩进；「模型管理」右侧不带计数；「订阅账号」不是分类树项，从模型页的「订阅登录」进。在页签里进的账号页/登录页仍画在页签里，返回回页签。
8. **刷新保留**（模型在服务端，别处会改）。
9. **状态词本身说清问题**：徽标只有「已登录」（绿）「登录已失效」（琥珀字）「未登录」（中性灰）；颜色只留给要动的图标。

## 已落地的前置（工作树未提交，本计划不改）

- 三面「被引用即拒」：`frontend/src/lib/modelPins.ts`（`refusedOwners`）、`frontend/src/components/settings/ModelsTab.vue`、`editors/vscode/webview/src/components/ModelManagerDrawer.vue`、`pkg/process/llm_models.go`（`LLMModelRefusalFor`）、`pkg/tui/run.go` + `chat_slash.go`、各测试；`models.deleteMessage` 中英已删后半句。
- web 端与原型对齐：`ModelsTable.vue` 凭据格只写账号名（括号 detail）、`ModelFormDrawer.vue` 来源卡图标化（`RowAction` + `.src-logout` 平时灰）、`SubscriptionLoginModal.vue` 账号行括号 + 第 3 步图标化，及测试。
- 门禁当时全绿：frontend `vue-tsc` 净 / 449 tests；webview `vue-tsc` 净 / 7 tests；宿主 148 tests；`pkg/tui` `pkg/process` 定向 ok。

## Why this matters

面板现在（plan 417 落地）是一张五列宽表塞进 900px 抽屉，侧栏只有约 380px：模型名、地址被切掉（owner 截图）。订阅账号没有自己的页面，账号动作藏在表单来源卡的文字按钮里，与 web 的账号条不同形。原型把这些收成 VS Code 设置页的版式：一行一个模型、永不横向滚动、动作在行尾、订阅账号一家一行、宽屏加分类树。本计划把原型落进面板。

## Current state（逐字摘录；执行前逐条 grep 复核）

- `editors/vscode/webview/src/App.vue:299`：`<ModelManagerDrawer :open="modelManagerOpen" @close="modelManagerOpen = false" />`；`:369` `const modelManagerOpen = ref(false)`；`:392-396` 端口 `openSettingsPage: (tab) => { if (tab === 'models') modelManagerOpen.value = true }`、`supportsSettingsPage: (tab) => tab === 'models'`。
- `editors/vscode/webview/src/components/ModelManagerDrawer.vue:5`：`<ForebrainDrawer :open="open && !formOpen" :title="t('models.manage')" :width="900" …>`；`:1-4` 的注释自己承认 900 是因为五列宽表。
- `editors/vscode/src/extension.ts:492-515`：`ConversationDocument` + `conversationEditor: vscode.CustomReadonlyEditorProvider`（`resolveCustomEditor` 里 `panel.webview.options = { enableScripts: true, localResourceRoots: [distRoot(), imagesRoot()] }`、`renderWebviewHtml(panel.webview, distRoot(), 'index')`、`pushThemeTo/pushWorkspaceTo/pushLocaleTo`、`onDidReceiveMessage → rpc.onMessage`、`onDidDispose → rpc.dispose()`）；`:592` `registerCustomEditorProvider(CONVERSATION_VIEW_TYPE, …)`。
- `editors/vscode/package.json` `contributes.customEditors` 只有一项 `forebrain.conversation`（selector `forebrain-chat:*`）。
- `editors/vscode/src/panelHtml.ts:73` `renderWebviewHtml(webview, distRoot, entry: 'index' | 'sessions')`。
- `frontend/src/composables/provideSurfaceNavigation.ts` 端口：`openConversation` / `openSettingsPage(tab, query?)` / `supportsSettingsPage(tab)` / `openExternal(url)`。
- `editors/vscode/src/panelHtml.ts:16` `PANEL_COMMANDS = new Set(['forebrain.openPluginSettings'])`（webview 可请宿主执行的命令白名单）。
- `editors/vscode/src/l10n.test.ts`：宿主源码里每个 `l10n.t('…')` 必须有 zh-cn 翻译；`package.nls.json` 与 `package.nls.zh-cn.json` 键集相同。**新命令的 title 必须两边都加。**
- 原型里的页面清单（场景按钮）：入口模型菜单 / 模型列表 / 行操作 / 添加模型 / 高级配置 / 订阅账号 / 按服务商登录 / 加载·空·出错 / 宽屏编辑器页签 / 原生设置边界。

## Approach

**A. 面板表面改成「页」而不是「抽屉」**（`App.vue` + 新 `components/settings/`）

- 新目录 `editors/vscode/webview/src/components/settings/`，页面用 VS Code 令牌（`var(--vscode-*)`，不引 forebrain `main.css` 的品牌色；这一页的版式权威是 VS Code 自己的设置页）：
  - `ModelsSettingsPage.vue`：标题栏（返回 / 「模型管理」 / 右上「在编辑器页签打开」图标）、搜索框、动作行（添加模型 · 订阅登录 · 刷新图标）、分组头 `模型（N）`、模型行列表、三态（加载「正在读取模型」/ 空「还没有模型」+ 两个按钮 / 出错「读取失败」+ 重试 / 搜索无匹配「没有匹配「q」的模型」+ 清空）。
  - `ModelRow.vue`：**一行四段**：名字 + 徽标（默认 / 被引用）；`服务商` + 协议 chip（等宽、`urlVerbatim` → 「自定义协议」，`!apiPath && loginBacked` → 「原生协议」）；地址（等宽单行省略、`title` 全文）；凭据（账号名等宽 / `••••`+末四位 / 「未设置 Key」琥珀徽标 / 「未登录」）。行是 `<button>`（点行=编辑），行尾 `⋯` 出菜单（设为默认 / 编辑 / 删除；默认行不画「设为默认」）。
  - `AccountSettingsPage.vue`：标题栏（返回；窄屏时右上「在编辑器页签打开」）、分组头 `账号（N）`、`AccountRow.vue`（名字 + 状态徽标；账号名 + 括号 detail；失效行一句「重新登录后恢复」；环境变量行「由环境变量 `NAME` 提供，这里不能退出」；行尾图标：usable → 换个账号 / 退出（`opacity:0`，`:hover`、`:focus-within` 露出）；dead → 重新登录 / 退出（常显）；missing → 登录；env → 无）。排序 dead → missing → usable（名字序）。
  - `ProviderLoginPage.vue`：标题「登录 X」、`第 2 步，共 3 步：登录`、设备码框、`在浏览器中打开` / `复制代码`、等待态；**第 3 步（勾选模型）与 web 一致，复用 `SubscriptionLoginModal` 的第 3 步内容**（见 D）。
  - 图标按钮统一一个基类（原型 `.iconbtn`：26px、静止 `--vscode-descriptionForeground`、hover/focus-visible 同一块 `list.hoverBackground` 底色 + `foreground`；`.danger` 变体 hover 时 `errorForeground`）。
- **不新造数据层**：列表仍走 `forebrainApi.llmModelsPage`（pageSize 与 web 一致 10；原型是客户端过滤，但面板行数少，**沿用 `useServerList` 的服务端分页**，搜索框绑定 `q`）；订阅走 `forebrainApi.subscriptions`；账号状态用 `SubscriptionRow.state`（`usable|dead|missing|unreachable`）+ `account.envKey`，判定与 `SubscriptionLoginModal.vue` 的 `canLogout`/`envKey` 同一套（`stateVariant`/`stateText` 那段搬进 `frontend/src/lib/subscriptionState.ts` 共用，**不要再写第二份**）。
- `App.vue`：`modelManagerOpen` 改成 `settingsPage: ref<'models' | 'accounts' | null>` + `loginFor: ref<string|null>`；`openSettingsPage('models')` → `settingsPage='models'`；`<ModelManagerDrawer>` 删除（它的 417 测试随之改到新页面上）。页面**整页替换对话区**（`v-if` 在线程/composer 之外一层），返回回到对话。**先开、后填**（417 的规矩不变）：页面切换是本地状态，请求只影响各自区块。

**B. 行菜单与对话框**

- 行菜单用项目已有的 `DropdownMenu`（shadcn-vue，`@repo/shadcn-vue/components/ui/dropdown-menu`；表单组件一律 shadcn 原生，项目规矩），三项用 `DropdownMenuItem`，删除项 `variant="destructive"`-等价（shadcn-vue 的 `destructive` prop）。
- 删除：**沿用 417 的 `askRemove`（前置改动已含「被引用即拒」）**，搬到新页面：`refusedOwners(t,row.defaultFor,row.pinnedBy)` 命中 → `ForebrainModal`「不能删除」+ 引用者徽标 + 「知道了」；否则 `ConfirmDialog`「删除这个模型？」（文案已是前置改后的半句）。
- 退出登录：`ConfirmDialog`，标题「退出登录？」，正文前一行等宽 `服务商（账号）`，正文 `models.logoutMessage` + 共享路径句（`models.logoutShared`，同 `ModelFormDrawer.vue` 的 `logoutMessage` 拼法）；409 `externalLogin` → 该行 `.acct-notice` 显示 `models.logoutExternal`（与 web 一致，不宣称已退出）。

**C. 编辑器页签承载（宽屏）**

- `package.json`：`contributes.customEditors` 追加 `{ viewType: "forebrain.settings", displayName: "%editor.settings%", selector: [{ filenamePattern: "forebrain-settings:*" }], defaultEditable: false }`；`contributes.commands` 追加 `{ command: "forebrain.manageModels", title: "%command.manageModels%", icon: "$(gear)" }`；`package.nls.json` / `.zh-cn.json` 各加 `editor.settings`、`command.manageModels`。
- `extension.ts`：复刻 `conversationEditor` 的形状做 `settingsEditor`（同一个 `renderWebviewHtml(…, 'index')`，同一套 push/rpc），document uri `forebrain-settings:<page>`（`models` | `accounts`）；打开后 `postMessage({ type: 'openSettings', page })`；命令 `forebrain.manageModels` 执行 `vscode.openWith` 到 `forebrain-settings:models`。**不新增 RPC 方法、不新增 `PANEL_COMMANDS`**（面板里的「在编辑器页签打开」走已有 `openExternal`？不——它是宿主命令。做法：`webviewRpc` 加一个方法 `openSettingsTab(page)`，deps 调 `vscode.commands.executeCommand('forebrain.manageModels')`；守卫：`page ∈ {models, accounts}`，否则 `models`。）
- webview 侧：`App.vue` 收到 `openSettings` 帧（或页面在 `index` 入口被以页签方式打开时）渲染 `SettingsWorkbench.vue`：左分类树（`Forebrain` 分组头；`模型管理`（当前项，无计数）；`扩展设置（9）`→ 宿主 `forebrain.openPluginSettings`），右 `ModelsSettingsPage`（窄屏版去掉标题栏，宽屏版加分类树）；账号页/登录页在页签里时仍带分类树（当前项仍是「模型管理」），返回回页签内的上一页（原型 `S.inTab` 的语义）。
- 窄屏标题栏的「在编辑器页签打开」图标 → `transport.openSettingsTab('models')`。

**D. 登录流程**

- 「登录 / 重新登录 / 换个账号登录」→ 面板里 `ProviderLoginPage` 画第 2 步（复用 `SubscriptionLoginModal` 内部：把它拆成 `SubscriptionLoginFlow.vue`（无 modal 壳，props `initialId`，emit `close/saved/changed`），`SubscriptionLoginModal` 变成它的薄壳——**web 不改行为**，`SubscriptionLoginModal.test.ts` 必须原样全绿）。面板的 `ProviderLoginPage` = 第 2 步由 `SubscriptionLoginFlow` 渲染，外面套面板的页标题栏（返回 / 「登录 X」）。第 3 步、设备码轮询、`openExternal`、粘贴回调全在 `SubscriptionLoginFlow` 里，面板不重写。

**E. 模型表单**

- 添加/编辑仍用 `ModelFormDrawer`（shadcn 表单，前置改动已把来源卡图标化）。在面板里它以 `ForebrainDrawer` 形式盖在设置页上（417 现状），**不改成页**：表单字段多，抽屉滚动比页面切换稳。窄屏下 `ForebrainDrawer` 的 `max-width: 100%` 已保证不溢出。

## Files to change

- 新增 `editors/vscode/webview/src/components/settings/`：`ModelsSettingsPage.vue`、`ModelRow.vue`、`AccountSettingsPage.vue`、`AccountRow.vue`、`ProviderLoginPage.vue`、`SettingsWorkbench.vue`、`iconBtn.css`（或并入各组件）、`*.test.ts`（每页至少一份）。
- 改 `editors/vscode/webview/src/App.vue`（页面状态机、页签帧、挂载）+ `App.test.ts`。
- 删 `editors/vscode/webview/src/components/ModelManagerDrawer.vue` + `.test.ts`（它的用例迁到 `ModelsSettingsPage.test.ts`，保留 417 的全部断言语义：先开后填、设为默认、删除确认/拒绝、添加交接、`openSubscribe` 接线）。
- 改 `editors/vscode/webview/src/transport.ts`（`openSettingsTab`）+ `.test.ts`；`editors/vscode/src/webviewRpc.ts`（方法 + 守卫）+ `.test.ts`；`editors/vscode/src/extension.ts`（settingsEditor、命令、deps）。
- 改 `editors/vscode/package.json`、`package.nls.json`、`package.nls.zh-cn.json`；`editors/vscode/src/manifest.test.ts`（若有 customEditors 断言，追加一项）。
- 改 `frontend/src/components/models/SubscriptionLoginModal.vue` → 抽出 `SubscriptionLoginFlow.vue`（**纯重构，行为不变**）。
- 新增 `frontend/src/lib/subscriptionState.ts`（`stateVariant/stateText/canLogout/isEnv`）+ `.test.ts`；`SubscriptionLoginModal.vue`/`ModelFormDrawer.vue` 改为 import 它（删各自的本地副本）。
- 新增 `frontend/src/locales/index.ts` 键（**只追加**，中英各一，编辑前 grep）：`models.accountsTitle`「订阅账号」/「Subscription accounts」、`models.accountDeadHint`「重新登录后恢复」、`models.accountEnvHint`「由环境变量 {name} 提供，这里不能退出」、`models.openInTab`（aria）「在编辑器页签打开」、`models.rowActions`（aria）「{name} 的操作」、`models.step2Title`「第 2 步，共 3 步：登录」（已有 `subscribeStep2`，复用，不加）。**先 grep 现有键，能复用就不加。**
- 不动：网关、`ModelsTable.vue`、`ModelsTab.vue`、`ModelFormDrawer.vue`（前置已改）、TUI、`pkg/*`。

## Verification（命令与预期）

- 原型哈希：`shasum -a 256 plans/422-vscode-models-settings-prototype.html` → `85ddc547…0effd`。
- webview 单测：`cd editors/vscode/webview && ./node_modules/.bin/vitest run`，新增/迁移用例：
  - `ModelsSettingsPage.test.ts`：①打开即渲染、请求悬挂时「正在读取模型」、落地后行数正确（先开后填）；②行尾菜单三项，默认行两项；③设为默认发 `setDefaultLlmModel` 后重读；④被引用行点删除 → 「不能删除」+ 徽标、`deleteLlmModel` 未调用；⑤未引用行 → 确认 → 删除；⑥搜索 `q` 传给 `llmModelsPage`；⑦空态/出错态/无匹配各一条；⑧凭据格：账号名无「账号登录」字样、`••••` 末四位、未设置 Key 徽标、未登录徽标；⑨协议 chip 文案三种。
  - `AccountSettingsPage.test.ts`：①一家一行、排序 dead→missing→usable；②usable 行动作 `opacity` 由 CSS 控制（jsdom 不算样式，断言 class `acct-quiet` 与两个按钮存在）；③dead 行两个动作常显（无 `acct-quiet`）；④missing 行只有登录；⑤env 行无动作且文案含变量名；⑥退出 → 确认框含服务商名 → `logoutSubscription(id)` 只对该 id；⑦409 `externalLogin` → 行内 notice 文案；⑧登录 → `ProviderLoginPage` 标题含服务商名。
  - `App.test.ts`：「管理模型」→ 设置页出现（`data-testid="models-settings"`）且**不**发 `openPluginSettings`；返回回到线程；`openSettings` 帧 → 页签版（`data-testid="settings-workbench"`）。
- 前端：`cd frontend && pnpm typecheck && pnpm test`（`SubscriptionLoginModal.test.ts` 18 条原样绿；`subscriptionState.test.ts` 新增）。
- 宿主：`cd editors/vscode && npm run typecheck && npm test`（`l10n.test.ts` 绿；`webviewRpc.test.ts` 新增 `openSettingsTab` 守卫用例；`manifest.test.ts` 若有 customEditors 断言则追加）。
- 构建：`cd editors/vscode/webview && npm run build`；`cd editors/vscode && npm run test:integration`。
- 布局门禁（构建产物上，headless Chromium，CSP 允许）：侧栏宽度 340 / 380 / 440 × 明暗两主题，逐页 `scrollWidth <= clientWidth`；账号行静止时登录行动作 `opacity === '0'`、`focus-within` 后 `'1'`；失效行两个动作 `'1'`；页面文本不含 `·`；表单区 `.fhint` 计数与原型一致（0）。
- **owner 真机（人工，必须）**：① 侧栏 380px：列表/账号/登录/表单四页各截一张；② 页签：点标题栏图标 → 编辑器页签打开、分类树两项、账号页与登录页留在页签里、返回回页签；③ 真实订阅登录走一次（设备码 → 浏览器 → 回来），对一家已登录的退出一次，别家不受影响；④ 对被引用的模型点删除看到「不能删除」。

## Tasks（有序，每步带验证）

0. **前置核对**：`git status --porcelain` 列出「已落地的前置」那批文件均为 ` M`；原型哈希对上；`cd frontend && pnpm typecheck && pnpm vitest run src/components/models src/components/settings/ModelsTab.test.ts`、`cd editors/vscode/webview && npm run typecheck && npx vitest run src/components/ModelManagerDrawer.test.ts`、`cd editors/vscode && npm test` 三组绿。任何一组红 → STOP（前置没落全）。
1. **抽共用判定**：新建 `frontend/src/lib/subscriptionState.ts`（`stateVariant/stateText/canLogout/isEnvKey`）+ `.test.ts`；`SubscriptionLoginModal.vue`、`ModelFormDrawer.vue` 删本地副本改 import。验证：`pnpm typecheck` 净、models 目录测试全绿、`grep -n "function stateVariant" frontend/src/components/models/*.vue` 零命中。
2. **抽登录流程**：`SubscriptionLoginFlow.vue`（无壳）+ `SubscriptionLoginModal.vue` 改薄壳。验证：`SubscriptionLoginModal.test.ts` 18 条**不改一行**全绿；`pnpm typecheck` 净。
3. **宿主**：`webviewRpc.ts` 加 `openSettingsTab`（守卫 `{models,accounts}`，默认 `models`）+ 测试；`package.json` 加 customEditor + 命令，两份 nls 各加两键；`extension.ts` 加 `settingsEditor` 与命令、deps。验证：`npm run typecheck && npm test` 绿（含 `l10n.test.ts`、`manifest.test.ts`）。
4. **webview transport**：`transport.ts` 加 `openSettingsTab(page)` + 测试（发 `{method:'openSettingsTab', params:{page}}`）。
5. **模型列表页（壳 → 内容）**：先写 `ModelsSettingsPage.test.ts` 第①条与 `App.test.ts`「管理模型 → 设置页」两条，跑一次应红；落 `ModelsSettingsPage.vue` + `ModelRow.vue`（列表、搜索、三态、动作行），`App.vue` 状态机接上，删 `ModelManagerDrawer.vue`。验证：新用例转绿，417 迁移的断言逐条绿；`vue-tsc --noEmit` 净。
6. **行菜单与删除**：`DropdownMenu` 三项；`askRemove`/`confirmRemove`/409 搬入。验证：删除三条用例绿。
7. **账号页**：`AccountSettingsPage.vue` + `AccountRow.vue` + 测试（Step 5 的 ①–⑤、⑦）；退出确认与 409。验证：账号页用例绿。
8. **登录页**：`ProviderLoginPage.vue`（套 `SubscriptionLoginFlow` 第 2 步起）；`App.vue` 的 `loginFor` 状态与返回链。验证：账号页 ⑧ 绿；真机前置的 stub host 下手动走一次设备码。
9. **页签版**：`SettingsWorkbench.vue`（分类树 + 宽/窄两形态）；`App.vue` 收 `openSettings` 帧；标题栏图标接 `transport.openSettingsTab`。验证：`App.test.ts` 页签用例绿；`npm run build` 成功。
10. **布局门禁**：headless Chromium 在构建产物上跑「Verification › 布局门禁」全部断言并出四张截图到 `plans/422-shot-*.png`。任何溢出 → 修 CSS 不改结构。
11. **全量门禁**：`cd editors/vscode && npm run typecheck && npm test && npm run test:integration`；`cd frontend && pnpm typecheck && pnpm test`；`cd editors/vscode/webview && npm run typecheck && npm test`。
12. 更新 `plans/README.md` 本计划行（Status → DONE，写实测数字）；`present_files` 交所有改动文件与截图。

## Done criteria

- `grep -rn "ModelManagerDrawer" editors/vscode/webview/src` 零命中（旧抽屉连同测试删除）。
- `grep -rn "·" editors/vscode/webview/src/components/settings frontend/src/components/models` 零命中（Key 掩码 `•` 除外）。
- `grep -rn "账号登录" editors/vscode/webview/src/components/settings` 零命中。
- `grep -n "forebrain.settings" editors/vscode/package.json` 命中 1；`package.nls*.json` 各含 `editor.settings`、`command.manageModels`。
- 布局门禁：340/380/440 × 明暗 × 四页溢出 0；账号行动作 opacity 三条断言通过。
- 三组门禁全绿（宿主 / webview / frontend），`test:integration` 绿。
- 原型哈希仍为 `85ddc547…0effd`（实现期间没动原型；若 owner 改了原型，按新哈希重跑本计划的对齐步骤，不即兴）。

## STOP conditions

- Step 0 任一组红，或前置文件不在工作树（说明 owner 另有安排）。
- 原型哈希不符。
- 需要改网关、`ModelsTable.vue`、TUI 或 `pkg/*` 才能完成任一步。
- `SubscriptionLoginModal.test.ts` 在 Step 2 后有红（说明抽流程改了 web 行为）。
- 布局门禁在某宽度下只能靠改结构（而非 CSS）才能消除溢出。
- 发现 `webviewRpc`/`PANEL_COMMANDS` 需要放开新的宿主命令白名单（除 `forebrain.manageModels`、`forebrain.openPluginSettings`）。

## Maintenance notes

- 这一页的令牌权威是 VS Code 主题：**不要**引 `frontend/src/assets/main.css` 的品牌色到 `components/settings/`；与 forebrain web 的视觉对齐只在文案与动作时机，不在颜色。
- 账号行的「悬停才露」只对 `usable` 行；新增状态（如 `unreachable`）归入「需要处理」那一组（动作常显），不要让它落进 quiet 组。
- 第 3 步永远由 `SubscriptionLoginFlow` 画；面板若要改第 3 步，改的是 web 共用件，两边一起变。
- 旧稿 `plans/417-vscode-model-manager-drawer.md` 是本计划的前身：它的「两个依次出现的抽屉」在列表层面被本计划取代（列表变页面），表单层面仍是抽屉。

## 执行与评审记录（2026-12-01）

- **执行器**：`general-purpose` subagent，隔离 worktree `.worktrees/exec-422-vscode-models-settings`，分支同名，从 `dbdd80c0` 起步（该提交 = dev `6a60e71b` + 本计划前置 + 计划与原型文件），12 个提交 `7269052c..6ae1e207`。
- **评审裁决（派发时书面下达，与上文冲突处以此为准）**
  - **R1 模型表单是「页」，不是抽屉**：原型场景「添加模型 / 高级配置」与计划自己的 Verification（表单是四页之一）都要整页，owner 本轮原话「vscode插件必须1比1还原原型稿」也指向页。落地＝`ModelFormDrawer` 保留唯一一份字段/校验/测试连接/catalog 逻辑，加 `variant="settings-page"`，由新 `frontend/src/components/models/ModelFormPage.vue` 套页壳（标题栏 + 页脚取消/保存），页内隐藏字段说明。web 抽屉行为与 `ModelFormDrawer.test.ts` 原样不变。
  - **R2「扩展设置（N）」不硬编码 9**：宿主读自身 `package.json` 的 `contributes.configuration.properties` 数量（`src/settingsSurface.ts`），随既有 workspace 帧的 `settings.settingsCount` 下发；plan 423 的 `forebrain.home` 合入后自动变 10。
  - **R3** 布局门禁留成可重跑脚本 `plans/422-layout-gate.cjs`（playwright 驱动构建产物，`GATE_NO_SHOTS=1` 只断言）。
  - **R4** 保真口径：版式、层级、文案、动作时机照原型逐场景对；像素不追（真 `--vscode-*` 令牌会有色差）。
- **评审自查（评审者在 worktree 内重跑，不采信执行器报告）**：frontend `pnpm typecheck` 净 + 203 文件 / 1692 测试；webview typecheck 净 + 12 文件 / 130 测试 + `npm run build` 成功；宿主 typecheck 净 + 154 测试（153 过 / 1 既有 skip）；`npm run test:integration` 绿（真 VS Code）；`plans/422-layout-gate.cjs` **78 条断言全过**（340/380/440 × 明暗 × 列表/账号/登录/表单/页签：溢出 0、登录行动作 opacity 0→1、`.fhint` 计数 0、无圆点）。Done criteria 逐条命中（`ModelManagerDrawer` 0 命中、`·` 0 命中、「账号登录」0 命中、`forebrain.settings` 与两份 nls 键齐、原型哈希 `85ddc547…0effd` 未变）。
- **接受的偏差（执行器声明，评审认可）**
  - 表单字段顺序沿用 web（服务商 → 接口地址 → 接口协议 → API Key → 模型名称），原型是 服务商 → 模型名称 → 接口地址 → 接口协议 → API Key：重排要动共用表单模板、会牵连 web，代价大于收益。
  - 「主代理可用它派子代理」留在表单顶层（原型放在「高级配置」内）；「高级配置」折叠行沿用 web 的共用 disclosure，收起时显示 `展开`，有改动才出 `已改 N 项`。
  - 模型列表一页取 200 条、不带分页器（原型无分页器；417 的 `TablePager` 随重排取消），服务端搜索仍走 `useServerList` 的 `q`。
- **owner 真机待办（计划原样）**：① 侧栏 380px 列表/账号/登录/表单四页截图；② 页签往返（图标 → 页签、分类树两项、账号页与登录页留在页签里、返回回页签）；③ 真实设备码登录一次、对一家已登录的退出一次；④ 对被引用的模型点删除看到「不能删除」。
- **合入提示**：与 plan 423 的唯一交集是 `editors/vscode/package.json` 与两份 `package.nls*.json`（本分支加 `customEditors`/`commands`/`editor.settings`/`command.manageModels`；423 加 `forebrain.home` 与 `config.binaryPath` 文案，未重排键序）。建议先合 422 再合 423，`settingsCount` 自动变 10。
- **已落 dev（2026-12-01）**：分支先 rebase 到 `8d51b0ea`（评审记录），再在主树 ff-only 合入 → dev `12e1cf6e`；随后 423 也 rebase 到该提交并 ff 合入（dev `95629be9`），两条改动同处一条 dev、`extension.ts` 无冲突。**合并态门禁（在 dev 上重跑，不是分支上的数字）**：宿主 169 测试（168 过 / 1 既有 skip）、webview 12 文件 / 130 测试 + `npm run build`、frontend 203 文件 / 1692 测试、`plans/422-layout-gate.cjs` 78 条断言全过、`scripts/verify-vscode-ext.sh` 绿、`npm run test:integration` 绿（输出「… the session pick and the home setting are live in a real VS Code」）。分类树的「扩展设置（10）」在合并态由宿主真实设置项数得出，没有硬编码。
