# Plan 417: VS Code 面板自闭环的模型管理（单入口 · 模型抽屉 · 订阅登录 · API Key）

> **这份计划吸收了原 418（订阅登录）的全部内容**：`plans/418-vscode-subscription-login.md` 已删除、编号不复用。合并理由：共享件 `ModelFormDrawer` 自带「重新登录 / 打开订阅」两个按钮（`openSubscribe` 事件），列表抽屉既已承载表单，登录就必须同批接线，否则留下一个"点了没反应"的按钮——正是本期要消灭的缺陷类型。
>
> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。完成后更新 `plans/README.md` 里本计划的状态行（若你是评审派出的执行器、评审负责维护索引，则不要改索引）。
>
> **基线**：**以内容锚点为准**（并行会话持续提交，不写会过期的 SHA；`editors/vscode/src/extension.ts` 此刻在工作树里是干净的，执行时若发现第三方改动先与会话对账）。**drift check 用内容锚点，不用 `git diff <sha>`**：
> - 逐条 `grep -n` 核对下面「Current state」里的引文是否仍逐字存在；任何一条对不上才是 STOP。
> - `git status --porcelain` 只用来确认这些 in-scope 文件在本计划执行期间没有被**第三方**改动（本会话自己的改动是预期）。
> - `frontend/src/locales/index.ts`、`editors/vscode/webview/src/components/SessionsPanel.vue`、`frontend/src/components/ForebrainPromptTextarea.vue` 有并行会话的未提交改动：**只做追加、不改邻行**，每次编辑前重跑 `grep`。

## Status

- **Priority**: P0（owner 连报两个用户可见故障，并裁决"面板自闭环 / 对齐 web+TUI / 入口只留一个 / 同型缺陷本期一并修"）
- **Effort**: L（共享件删一个入口 + 面板自持抽屉 + 宿主 openExternal 桥 + 登录接线 + 端口能力位）
- **Risk**: MED（`ModelChip` / `ModelFormDrawer` / `SubscriptionLoginModal` / `RunErrorBlock` / `provideSurfaceNavigation` 全部 web 与面板共用；宿主 `openExternal` 是安全面）
- **Depends on**: none
- **Category**: Bug Fix + Feature（VS Code 面板模型管理）
- **Planned at**: 2026-12-01（以内容锚点为准）

## Rulings this plan obeys（owner，2026-12-01）

1. **面板必须自闭环**：模型管理的一切操作都在面板内完成——不依赖 web 设置页、不依赖 TUI、不依赖 gateway 进程。
2. **UI/UX 对齐 web 与 TUI**：列表、编辑、删除、设为默认、API Key、capabilities、协议、参数、测试连接、订阅登录，与 web「设置 › 模型」页一一对应。
3. **入口只留一个**：模型菜单脚部只留「管理模型」，「添加自定义模型」删除。
4. **同型缺陷本期一并修**：`'logs'` 落错页 → 面板不画；`<a target="_blank">`（图片卡、密钥控制台链接）在 webview 里点不动 → 一律走端口。
5. **刚确认的三项**：日志入口**不画**；授权页**用系统浏览器打开**；表单与列表**两个依次出现的抽屉**。

## Why this matters

面板模型菜单里两处故障 + owner 裁决，根因链（已逐跳核实）：

1. **「管理模型」打开 VS Code 设置页**：`frontend/src/components/chat/ModelChip.vue:261-264` 的 `manage()` 调 `navigation.openSettingsPage('models')`（web 路由语义）→ 面板实现 `editors/vscode/webview/src/App.vue:383-391` **丢掉 tab**、无条件 `transport.openPluginSettings()` → host 执行 `forebrain.openPluginSettings` → VS Code 设置编辑器。面板从来没有模型页。
2. **「添加自定义模型」点了没反应**：确切的失败点未被证明（同 bundle 在 stub host 下抽屉能开），已见到的唯一可疑形状是 `ModelChip.vue:242-253` 的 `openAddCustom()` **先 `await forebrainApi.llmProviders()` 再置 `formOpen`**——该请求一旦悬挂，点击就永远没有下文。本计划不再依赖"在失败环境里复现"，而是**从设计上删掉这一形状**：面板的抽屉**先开、后填数据**，任何网络请求都不得挡住打开动作（§Approach E）。这条重叠入口本身也随裁决删除。
3. **`'logs'`**：`frontend/src/components/chat/RunErrorBlock.vue:76-82` 的 `openLogs()` → `openSettingsPage('logs', …)`，面板里同样落到设置页。owner 裁决：不画。
4. **webview 里的外链**：`ToolCallCard.vue:63-72` 的图片 `<a target="_blank">`、`SubscriptionLoginModal.vue:185` 的密钥控制台链接，在 webview 里都点不动——同一个缺口（没有"交给宿主打开"的通道）。

## Current state（逐字摘录；执行前逐条 grep 复核）

- `ModelChip.vue:66-73` 菜单脚部两个入口（`model-add-custom` / `model-manage`）；`:80-93` chip 自挂 `ModelFormDrawer`（`v-if="formOpen"`）；`:242-253` `openAddCustom()`；`:261-264` `manage()`。
- `App.vue:383-391`：
  ```ts
  openSettingsPage: () => {
    transport.openPluginSettings()
  },
  ```
- `frontend/src/composables/provideSurfaceNavigation.ts:13-18` 端口只有 `openConversation` / `openSettingsPage`；默认实现（`:35-47`）用 `useRouter` 推 `/settings?tab=`。测试 `provideSurfaceNavigation.test.ts:24-34` 的 `recorder()` 只造两个成员。
- `RunErrorBlock.vue:15-24` 按钮 `v-if="session"`；`:76-82` `openLogs()`。
- `ToolCallCard.vue:63-72`：`<a :href="previewUrl" target="_blank" rel="noopener">`。
- `frontend/src/components/models/SubscriptionLoginModal.vue:594`：`window.open(url.value, '_blank', 'noopener')`（该文件唯一的浏览器依赖；`:185` 另有一个 `<a target="_blank">`）。
- `frontend/src/components/models/ModelFormDrawer.vue`：自带 API Key 字段（`models-api-key`）、capabilities、协议/参数、测试连接、`models-refresh-key`；`:51-52` 与 `:75-76` 两个按钮 `emit('openSubscribe', sourceRow.source || '')`（`:385` 声明）——**面板必须接这个事件**。
- 列表与分页样板：`frontend/src/components/settings/ModelsTab.vue:148-152`（`useServerList(llmModelsPage, { pageSize: 10 })`）；路由是 **`/llm-models`**（`frontend/src/lib/api.ts:4766-4768`），没有 `/api/llm/models`。
- 宿主已有开外链先例：`editors/vscode/src/deliverables.ts:127` `await vscode.env.openExternal(uri);`。
- 面板 RPC 的参数抽取风格：`editors/vscode/src/webviewRpc.ts:378-406`（每个方法先 `typeof params !== 'object'` 校验、再把字段取出来交给 `deps`）。
- app-server 挂的是**整张** gateway REST mux（`pkg/appserver/appserver.go:106-130` → `gateway.NewRestServer("").Handler`），所以 `/api/auth/login/...` 与 `/api/llm-models` 都在面板可达。

## Approach

**A. 共享件只留一个入口**（`ModelChip.vue`）：删 `model-add-custom` 按钮、`openAddCustom()`、菜单内的 `ModelFormDrawer` 挂载与 `formOpen`/`onModelAdded`；`providers`/`protocols`/`customId` 若仍被 `providerNameOf`/`ensureProviderNames` 使用则保留（删前 grep）。`manage()` 不动。web 后果（预期）：添加走 `/settings › 模型` 页自己的「添加」。

**B. 端口加两件事**（`provideSurfaceNavigation.ts`）：

```ts
export interface SurfaceNavigation {
  openConversation: (sessionId: string) => void
  openSettingsPage: (tab: string, query?: Record<string, string>) => void
  /** Whether this surface can show the page that tab names. */
  supportsSettingsPage: (tab: string) => boolean
  /** Opens a page the reader must see outside this surface (an OAuth approval). */
  openExternal: (url: string) => Promise<OpenExternalResult>
}
```

- 默认实现：`supportsSettingsPage: () => true`、`openExternal(url) { window.open(url, '_blank', 'noopener'); return Promise.resolve({ opened: true }) }`（`window.open` 与今天逐字相同）。
- 面板实现（`App.vue`）：`supportsSettingsPage: (tab) => tab === 'models'`、`openExternal: (url) => transport.openExternal(url)`。
- 顺手更新 `provideSurfaceNavigation.test.ts` 的 `recorder()`（补两个成员，否则第三个用例挂 `RunErrorBlock` 会 `undefined is not a function`）。

**C. 同型缺陷接线**：

- `RunErrorBlock.vue:15` 按钮条件 → `v-if="session && navigation.supportsSettingsPage('logs')"`（面板不画，web 照旧）。
- `SubscriptionLoginModal.vue`：`:594` → `navigation.openExternal(url.value)`；`:185` 的控制台链接 → `@click.prevent="navigation.openExternal(keyConsoleURL)"`。该文件**没有**测试断言过 `window.open`（已 grep），所以它的测试无需改动。
- 工具图片卡（`ToolCallCard.vue:63-72` 的 `<a target="_blank">`）**不在本计划**：它的 `previewUrl` 是相对路径 `/api/workspace/file/raw?…`（`frontend/src/lib/api.ts:4030-4033`），面板里连 `<img>` 都加载不出来，且要动 `file:` 守卫——见同批 `plans/419-vscode-tool-images.md`（依赖本计划的端口与守卫）。`ToolCallCard.test.ts:59-60` 断言 `href`/`target`，419 会保留属性、只加点击处理。

**D. 宿主安全面 `openExternal`**：

- 新增纯函数 `editors/vscode/src/openExternalUrl.ts`（**不 import vscode**，供 `node --test` 钉）：
  ```ts
  export function openableExternalUrl(raw: unknown): { url: string } | { reason: 'empty' | 'scheme' | 'length' }
  ```
  规则：必须是可被 `new URL()` 解析的**绝对 `https:`** URL（大小写不敏感）、长度 ≤ 2048。`http:` / `file:` / `javascript:` / `data:` / 相对路径 → `scheme`；非字符串/空 → `empty`。
- **返回类型全链只有一种**（唯一权威定义，别处不要再写第二版）：

  ```ts
  /** 一次打开请求的结果：`opened` 为假时 `reason` 说明为什么（界面据此提示）。 */
  export type OpenExternalResult = { opened: boolean; reason?: 'empty' | 'scheme' | 'length' | 'failed' }
  ```

  **这个类型声明两次，字段逐字相同**（宿主 `editors/vscode/tsconfig.json` 只 `include: ["src/**/*.ts"]`、无 `paths`，**不能** import `frontend/src`）：
  - 前端侧：`frontend/src/composables/provideSurfaceNavigation.ts` 导出 `OpenExternalResult`；
  - 宿主侧：`editors/vscode/src/webviewRpc.ts` 导出同名同字段的类型，`extension.ts` 从它 import。
  两处字段一旦不一致就是编译期各自能过、运行期静默，评审时请对照这一行。

  1. 端口（`provideSurfaceNavigation.ts`）：`openExternal: (url: string) => Promise<OpenExternalResult>`；默认实现 `window.open(...)` 后返回 `{ opened: true }`。
  2. `transport.ts`：`openExternal(url: string): Promise<OpenExternalResult> { return this.request<OpenExternalResult>('openExternal', { url }) }`（**不要** `void`）。
  3. `webviewRpc.ts`：照兄弟方法的形状**先抽字段**再交 deps（**不要**把 `params` 整个传下去——那会让守卫判 `empty`，症状就是"点了没反应"）：
     ```ts
     private openExternal(params: unknown): Promise<OpenExternalResult> {
       if (typeof params !== 'object' || params === null) throw new Error('openExternal: params required');
       const url = String((params as { url?: unknown }).url ?? '');
       return this.deps.openExternal(url);
     }
     ```
     deps 接口：`openExternal: (url: string) => Promise<OpenExternalResult>`；`webviewRpc.test.ts` 的 stub 补一项。
  4. `extension.ts`：过守卫 → `{ opened: true }` / `{ opened: false, reason }`；`vscode.env.openExternal` 抛错 → `{ opened: false, reason: 'failed' }`（**不抛异常**，但要 `log(...)`）。
- 调用方（返回 `opened === false` 时）显示一行短提示：新文案 `models.openRefused`（中英各一条），不区分 reason 的措辞（细节只进日志）。**落点**：`SubscriptionLoginModal` 已有 `loginError`（`:308`，渲染在 `:105` 的 `data-testid="models-login-error"`）可复用；密钥控制台链接那一处复用 `provisionError`（`:320` / `:188`），或就地新增一个局部 ref + 一行 `<p class="bad">`——二选一，写进执行报告。
- `webviewRpc.test.ts` 与 `transport.test.ts` 断言：deps 收到的是**字符串**；返回值原样穿过；`{}`/`{url:1}` → `opened:false, reason:'empty'`。
- 集成套件**不加**这一跳的断言：`vscode.env.openExternal` 会真的拉起用户浏览器，无人值守跑测试不该开窗。守卫用纯函数测试钉；拉浏览器这一跳由 owner 真机点一次确认（§Verification 末条）。

**E. 面板模型抽屉**（新 `editors/vscode/webview/src/components/ModelManagerDrawer.vue`，挂在 `App.vue`，壳用 `ForebrainDrawer`）：

- **先开、后填**：打开抽屉只做本地状态；`llmModelsPage` / `llmProviders` / `subscriptions` 的失败或悬挂只影响各自区块（列表显示"加载失败/加载中"、表单的 provider 下拉为空），**永不挡住打开**。
- 工具栏：搜索 / 添加 / 刷新 / 订阅登录（`data-testid="models-login"`）；`ModelsTable`（编辑·删除·设为默认）；`TablePager`（**pageSize 10，与 web 一致**）。
- **两个依次出现的抽屉**（owner 已选）：点「添加/编辑」→ 关列表抽屉、开 `ModelFormDrawer`；保存/取消 → 回列表并刷新。**不嵌套模态**。
- `ModelFormDrawer` 的 `@open-subscribe="(id) => openLogin(id)"` 必须接线（`:51-52`/`:75-76` 两个按钮都发这个事件）。
- 删除走 `ConfirmDialog`；**被 pin 住的分支照 `ModelsTab.vue:270-288` 逐字实现**：捕获 `GatewayHttpError` 且 `status === 409` 时，取 `cause.payload.defaultFor`（默认到该行的代理/设置名）与 `cause.payload.pinnedBy`（按 id pin 的引用），后者过 `modelPinLabels(t, …)` 转成人话，用 `ForebrainModal` + `models.deleteRefused*` 文案显示；其余错误走行内错误。
- 「订阅登录」→ `SubscriptionLoginModal`（`initialId` 来自编辑行的 `source`）；`@saved`/`@changed` → 刷新列表。
- 自闭环：抽屉里每个动作只经面板自身 RPC；不出现指向 web 页面/gateway 的入口或文案。

## Files to change

- `frontend/src/components/chat/ModelChip.vue`（删重叠入口与其状态/抽屉）+ 新增/追加 `frontend/src/components/chat/ModelChip.test.ts`
- `frontend/src/composables/provideSurfaceNavigation.ts`（两成员）+ `.test.ts`（`recorder()` 补成员、新用例）
- `frontend/src/components/chat/RunErrorBlock.vue`（能力位条件）
- `frontend/src/components/models/SubscriptionLoginModal.vue`（两处外链走端口；其测试从不断言 `window.open`，无需改动）
- `frontend/src/locales/index.ts`（删 `models.addCustom` 两条；**新增 `models.openRefused` 两条**（中英各一，§D 的拒绝提示）；抽屉其它新文案按需。**只追加**，编辑前重跑 grep）
- 新增 `editors/vscode/src/openExternalUrl.ts` + `.test.ts`
- `editors/vscode/src/webviewRpc.ts` + `.test.ts`、`editors/vscode/src/extension.ts`
- `editors/vscode/webview/src/transport.ts` + `.test.ts`
- `editors/vscode/webview/src/App.vue`（端口两成员、抽屉挂载与开关）
- 新增 `editors/vscode/webview/src/components/ModelManagerDrawer.vue` + `.test.ts`
- 不动：`ModelsTable` / `ModelFormDrawer` / `ModelsTab.vue`（表单里那两个 `openSubscribe` 按钮保留，由面板接线）

## Verification

命令的 cwd 都写清楚（评审纠过）：

- 纯函数：`cd editors/vscode && npm test` —— `openExternalUrl.test.ts`：`https://a.b/c` 通过；`http://`、`file:///etc/passwd`、`javascript:alert(1)`、`data:text/html,x`、`''`、2100 字符 → 各自 reason。
- 宿主 RPC：`cd editors/vscode && npm run typecheck && npm test` —— `webviewRpc.test.ts` 新增：`{url:'https://a.b'}` 交到 deps 的是**字符串**；`{}`/`{url:1}` 交到 deps 的是空串，而 deps 实现返回 `{opened:false, reason:'empty'}`（守卫拒）。
- webview：`cd editors/vscode/webview && ./node_modules/.bin/vitest run`
  - `transport.test.ts`：`openExternal('https://a.b')` 发出 `{method:'openExternal', params:{url:'https://a.b'}}`。
  - `ModelManagerDrawer.test.ts`：
    - 打开即渲染（哪怕 `/api/llm-models` 悬挂：先出现抽屉与"加载中"，再等数据）——钉住"先开、后填"。
    - 列表行 → 「设为默认」发 POST；「删除」先确认后 DELETE。
    - 「添加」→ 列表抽屉关闭、表单抽屉出现；在 `models-api-key` 里输入并保存 → 发 POST（**交互级，不靠截图**）。
    - 表单里点 `models-open-subscribe` → 登录弹层出现（`openSubscribe` 已接线）。
  - `App.test.ts`：「管理模型」→ `[data-testid="model-manager"]` 出现且无 `openPluginSettings` 帧；带 `session` 的失败卡**不画** `run-error-logs`。
  - **先红后绿**：先加 `App.test.ts` 两条与 `ModelManagerDrawer.test.ts` 的第一条，跑一次应红。
- 前端：`cd frontend && pnpm test && pnpm typecheck` —— `ModelChip.test.ts`（脚部只有 `model-manage`、点击发 `openSettingsPage('models')`）、`provideSurfaceNavigation.test.ts`（默认 `supportsSettingsPage` 为 true、默认 `openExternal` 仍 `window.open`）。`SubscriptionLoginModal.test.ts` 无需改动：它从不断言 `window.open`（已 grep）。
- 构建：`cd frontend && corepack pnpm --filter @forebrain/vscode-webview build`；`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit`。
- 真机截图（stub host，`/tmp/wv-417`）：列表态、表单态（含 `models-api-key` 可输入）、删除确认、登录弹层三步。路由表用**真名**：`/api/llm-models`、`/api/llm-providers`、`/api/config`、`/api/chat/model`、`/api/slash/commands`、`/api/permissions/approval-default`、`/api/chat/sessions`、`/api/v1/projects`、`/api/auth/login/*`、`/api/subscriptions`。
- 扩展侧：`cd editors/vscode && npm run typecheck && npm test && npm run test:integration`（集成套件不新增外链断言——会真开浏览器）。
- **owner 真机确认（人工，必须）**：①面板点「订阅登录」→ 系统浏览器打开授权页，设备码与回调两条分支各走一次，成功后列表出现解锁的模型；②面板里添加一条模型、编辑一条、以及对一条被 pin 住的模型试删一次（应看到拒绝弹层并列出 pin 的来源）。

## Tasks（有序，每步带验证）

0. **留痕诊断（不阻塞）**：真机面板开 Webview Developer Tools，点一次「添加自定义模型」，记录有无 `[data-slot=sheet-content]`、其 rect、`pageerror`、`/api/llm-providers` 往返耗时。结论写进执行报告；**不因它改设计**（该入口本期删除；新的抽屉按 §Approach E 不依赖任何 await）。
1. 写 `openExternalUrl.ts` 先测后实现（红→绿）。
2. `webviewRpc.ts` + deps + `extension.ts` 接线；`webviewRpc.test.ts` 补参数抽取用例。验证：`cd editors/vscode && npm run typecheck && npm test` 全绿。
3. `transport.ts` 加 `openExternal` + 测试。
4. 端口加两成员（默认实现照旧）+ 修 `recorder()` + 新用例；`SubscriptionLoginModal` 两处外链改走端口；`RunErrorBlock` 加能力位条件。（工具图片卡不在本计划，见 419。）验证：`cd frontend && pnpm test` 全绿（`window.open` 行为不变）。
5. 先加 `App.test.ts` 两条用例（红）；面板 `App.vue` 端口实现接 `transport.openExternal`，`'models'` 分支开抽屉，`supportsSettingsPage` 答 `models`。验证：日志用例转绿。
6a. 先落一个**只有壳**的 `ModelManagerDrawer.vue`（`ForebrainDrawer` + `data-testid="model-manager"` + 空态），并把 `App.vue` 的 `'models'` 分支指向它。验证：`vue-tsc --noEmit`；`App.test.ts` 的 A 用例转绿（此时抽屉里还没有内容）。
6b. 填内容（先开后填；工具栏；列表/分页 10；两个依次出现的抽屉；`openSubscribe` 接线；删除确认含 409 分支；登录弹层）。验证：抽屉用例逐条绿。
7. 删 `ModelChip` 的重叠入口（先加"只有一个入口"用例到红，再删）+ 删 `models.addCustom` 两条文案（grep 零引用）。验证：`cd frontend && pnpm test` 全绿。
8. 构建 `dist` + 探针截图四张；核对无横向溢出（逐行 `scrollWidth <= clientWidth`）。
9. 门禁全绿；`plans/README.md` 状态行更新；把 owner 人工验收结果写进执行报告。

## Done criteria

- 面板与 web 的模型菜单脚部**都只有一个入口**（「管理模型」）；`models.addCustom` 零引用；面板点它打开的是面板自己的抽屉（无 `openPluginSettings` 帧）。
- 抽屉：搜索、添加（含 API Key 字段）、编辑、删除（确认 + 被 pin 拒绝同款提示）、设为默认、刷新、分页（10/页）——全部经面板自身 RPC，**自闭环**；打开动作**不依赖任何网络请求先返回**。
- 订阅登录：工具列入入口 + 表单的 `openSubscribe` 两个按钮都通向登录弹层；授权页经系统浏览器打开；设备码与粘回调两条分支可用；登录成功后列表刷新。
- 外链：**密钥控制台链接**与订阅授权页在面板里也能开（走 `openExternal`，失败有提示）；宿主守卫只放行绝对 `https:`（纯函数测试钉住）。工具图片卡见 419。
- 面板失败卡不再出现「查看日志」；web 端照旧。
- web 端 `pnpm test` / `pnpm typecheck` 全绿（共享件改动未破坏 web）。

## STOP conditions

- 「Current state」任一引文与工作树不符（内容不符，不是行号漂移）→ STOP 并报告。
- 删 `ModelChip` 时发现 `formOpen`/`providers` 被别处引用 → 只删必需的，其余保留并在报告列出。
- 复用 `ModelsTable` / `ModelFormDrawer` 需要改它们本身 → STOP，报告最小扩展点（本计划不动这两个文件）。
- 面板里 `ForebrainDrawer` 打开后焦点/Esc 被 composer 拿走（依次两个抽屉仍冲突）→ STOP，报告实测现象。
- 任何一步让 `frontend` 的 `pnpm test` 变红 → STOP（端口默认实现被改了语义）。

## Maintenance

- 端口从此有四件事：`openConversation` / `openSettingsPage` / `supportsSettingsPage` / `openExternal`。**卡片里任何"打开本 surface 之外的东西"都走 `openExternal`，且必须过宿主守卫**；不要再写 `window.open` 或 `<a target="_blank">`。
- 守卫的 `https:`-only 是安全边界：以后若需要 `http://localhost`（本机回调）要单独裁决并配测试。
- 面板新增任何 settings tab 都要两处一起答（能力位 + `openSettingsPage` 分流）；**永远不再让任何 tab 落到 `openPluginSettings`** 兜底。
- 与 TUI/web 的对齐点：模型行事实与动作（选/设默认/编辑/删除/API Key/登录/登出）一一对应；面板不新增 web/TUI 都没有的概念。
- 已知未修（留痕）：`pkg/appserver` 仍复用 `pkg/gateway` 的处理器（包级耦合，不在本期范围）；面板若日后需要运行日志页，再为 `'logs'` 加能力位与页面。`OpenInItemLink.vue`（`target="_blank"`）虽被 `open-in-chat/providers/items/*` 逐个引用，但**整个 open-in-chat 家族在 `frontend/src` 与 `editors/vscode/webview/src` 零引用**（已 grep），故不纳入本期。
## Implementation Status

- **Verdict**: APPROVE（tech lead 亲跑全部门禁与 done criteria，未复用执行器自报）
- **Worktree**: `.worktrees/vscode-model-manager`，分支 `vscode-model-manager`，基于 `6e0acf41`，一个提交 `bbc39acb`（未 push，**合并由 owner 决定**）
- **Tasks**: 1–9 全部 done；Task 0（旧入口的真机诊断）**skipped** —— 驱动 webview 的 Developer Tools 需要交互式面板，集成套件只起真机编辑器、不碰 webview DOM；该入口本期删除，被诊断的形状已不存在。
- **我自己跑过的验证**（都在 worktree 内）：
  - `editors/vscode`：`npm run typecheck` 通过；`npm test` → 141 pass / 1 skip / 0 fail
  - `editors/vscode/webview`：`vue-tsc --noEmit` exit 0；`vitest run` → 8 files / 89 passed
  - `frontend`：`pnpm test` → 200 files / 1673 passed；`pnpm typecheck` 通过
  - `editors/vscode`：`npm run test:integration` → exit 0（`activation, commands, views and the session pick are live in a real VS Code`；临时链接主树的 `build/bin/forebrain`，跑完已删，工作树干净）
  - 内容判据：`model-add-custom` 只在「断言其不存在」的用例里出现 1 次；`models.addCustom` 全仓 0 引用；`models.openRefused` 中英各 1 条；`transport.openExternal` / `webviewRpc` 的 `openExternal` 全链返回 `OpenExternalResult`
- **Scope**：19 个文件，全部在计划 in-scope 内，**唯一例外** `editors/vscode/webview/src/test-setup.ts`（计划的测试注入口需要新增两个必填端口成员，否则 `ThreadView.test.ts` 报 `supportsSettingsPage is not a function`）——与计划给 `recorder()` 的理由同源，执行器已在报告里点明，判为可接受的有据偏离。
- **Deviation 与理由**：①`{url:1}` 用严格 string 判断而非 `String()`（与计划验证期望的 `''` 一致，执行器注明）；②密钥控制台拒绝用局部 `consoleRefused` + 一行 `<p class="bad">`，而非复用 `provisionError`（后者属"计划写入失败"，会读成另一件事）——计划允许二选一；③抽屉宽度取 900 而非 `ForebrainDrawer` 的 560（560 下 models 表的 endpoint 列只剩 56px，实测 1 字符/行；900 下 213px 且无内滚动，`max-width:100%` 保证窄面板不溢出），理由写在组件注释里；④`App.test.ts` 里原来点 `run-error-logs` 的用例改为「卡在、入口不在」（按钮已按裁决移除）。
- **未做 / 留给后续**：`transport.openPluginSettings()` 现在无调用方（`forebrain.openPluginSettings` 命令仍在 manifest 里）——是否删桥是后续小计划；owner 真机人工验收（订阅登录两分支、添加/编辑/删被 pin 行）仍未进行。
- **合并与清理（owner 2026-12-01 指令「合并回主树dev分支，清理worktree和同名分支」）**：`git merge --ff-only vscode-model-manager` → dev `6e0acf41` → **`bbc39acb`**（19 文件 +900/−67，未 push）；worktree `.worktrees/vscode-model-manager` 与分支 `vscode-model-manager` 已删除。合并后在新 dev 上复跑门禁：extension `tsc` + `npm test` 141 pass/1 skip、webview `vue-tsc` 0 + `vitest` 89 passed、frontend `pnpm test` 1673 passed + `typecheck` 通过；`dist`（webview + extension）已重建。
- **依赖影响**：419 建立在本次的端口与守卫之上，现在 dev 已含它们，419 的 worktree 可直接从 `bbc39acb` 起建（仍未派发，等 owner 指令）。
