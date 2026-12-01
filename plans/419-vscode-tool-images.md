# Plan 419: 面板里的工具图片要能看、能点（取图桥 + 受控 `file:` 打开）

> **Executor instructions**: 按步执行，每步先跑验证命令并确认预期结果再进下一步。命中「STOP conditions」就停下报告，不要即兴改设计。完成后更新 `plans/README.md` 里本计划的状态行（若你是评审派出的执行器、评审负责维护索引，则不要改索引）。
>
> **前置**：417 已执行（端口有 `openExternal`、宿主有 `openableExternalUrl` 守卫）。本计划只在那两处之上扩展，不重做它们。
>
> **Drift check（先跑，内容锚点；基线会随并行会话前进，以内容为准）**：
> - `grep -n "openableExternalUrl" editors/vscode/src/openExternalUrl.ts`（417 的产物存在）
> - `grep -n "openExternal" editors/vscode/webview/src/transport.ts editors/vscode/src/webviewRpc.ts editors/vscode/src/extension.ts`
> - `grep -n "previewUrl" -A12 frontend/src/components/chat/ToolCallCard.vue` → 与「Current state」一致
> - `grep -n "resolveCustomEditor" -A10 editors/vscode/src/extension.ts` → 仍没有 `webview.options` 设置
> - 基线会随并行会话前进：一律以内容锚点为准；`editors/vscode/src/extension.ts` 此刻在工作树里是干净的，执行时若发现第三方改动，先与该会话对账再动手。
> - 任一条对不上才是 STOP（内容不符，不是行号漂移）。

## Status

- **Priority**: P1（owner 2026-12-01 裁决：本期做完整取图桥；守卫给受控 `file:` 例外；**会话标签页也要显示**；单图上限 **32 MiB**）
- **Effort**: L（取图 RPC + 两个 webview 面 + 宿主临时文件与上限 + 共享卡改动 + 守卫扩展）
- **Risk**: MED-HIGH（宿主把本地文件路径交给 `openExternal`；字节过 RPC 与写盘有资源成本）
- **Depends on**: **417**（端口与守卫）
- **Category**: Feature + Bug Fix（webview 里图片既显示不出也点不开）
- **Planned at**: 2026-12-01（**以内容锚点为准**；并行会话持续提交，不写会过期的 SHA）

## Why this matters

工具调用卡里的图片在面板里**既显示不出来也点不开**：

- 显示：`ToolCallCard.vue` 的 `<img :src="previewUrl">`，`previewUrl` 是相对路径 `/api/workspace/file/raw?…`（`frontend/src/lib/api.ts:4030-4033`）。面板 webview 按该路径取图只会 404——**面板没有任何 `file/raw` 取图通道**（`grep -rn "file/raw" editors/vscode/src editors/vscode/webview/src` 零命中）。
- 打开：`<a :href="previewUrl" target="_blank">`（`ToolCallCard.vue:63-72`）在 webview 里点不动。

web 与 TUI 都能看工具图片，所以这是"面板必须自闭环"的又一处缺口。

## Current state（逐字摘录，执行前复核）

- `frontend/src/components/chat/ToolCallCard.vue:63-72`：`<a :href="previewUrl" v-tip:top="t('chat.toolImageOpen')" target="_blank" rel="noopener" class="tool-media">` + 内部 `<img :src="previewUrl" … />`。
- `frontend/src/lib/api.ts:4030-4033`：`workspaceFileRawUrl(scope, path)` → `/api/workspace/file/raw?path=…&…`。
- `frontend/src/components/chat/ToolCallCard.test.ts:59-60`：断言 `a.href === img.src` 与 `target === "_blank"`（属性保留）。
- 面板 webview 面**三处**：
  - `editors/vscode/src/extension.ts:340-341` 实例化两个 `ChatPanel`（`index` / `sessions`）；
  - `editors/vscode/src/panel.ts:31`：`view.webview.options = { enableScripts: true, localResourceRoots: [this.distRoot()] }`；
  - `editors/vscode/src/extension.ts:353-361` 的 `resolveCustomEditor`（会话标签页）：**完全没设 `webview.options`**（同一行却用 `renderWebviewHtml(…, distRoot(), 'index')`，其中会 `asWebviewUri`）。
- `editors/vscode/src/extension.ts:262-264`：`rpcDepsFor(post)` 只收 `post`，**拿不到 `webview`**，因此 deps 里无法调 `asWebviewUri`。调用点：两个 `ChatPanel` 的 `wireView`、会话标签页、以及 `sessions` 视图。
- 二进制过 RPC 的既有接缝在**宿主这一跳的后端**：`pkg/appserver/appserver.go:264-307` 的 `dispatchHTTPRPC` —— 请求参数含 `binary` / `bodyBase64`，`req.Binary` 时 `out["body"] = base64.StdEncoding.EncodeToString(resp.Body)`（`:296-307`）。webview 侧的 `webviewRpc.ts` 只是适配器，**不是**本计划的接缝。
- 417 守卫：`editors/vscode/src/openExternalUrl.ts` 的 `openableExternalUrl(raw)` 只放行绝对 `https:`。

## Approach

**A. 一条取图 RPC，返回两样东西**

`loadWorkspaceImage(path, scope)` → `{ src: string; fileUri: string; reason?: string }`：

- `src`：`webview.asWebviewUri(临时文件)` 的结果，放进 `<img :src>` 用；
- `fileUri`：`临时文件的 file: URI`，**点击时交给 `openExternal`**（评审指出：`asWebviewUri` 出来的是 `https://file+.vscode-resource…` 或 `vscode-webview://`，直接丢给守卫必定被拒或打不开——所以两样都要返回）。

宿主侧（`extension.ts` 的 deps）：

1. 取字节只走既有通道：对 app-server 的 `http` RPC 发 `GET /api/workspace/file/raw?…`，**带 `binary: true`**（应答按 base64 回），不自己拼文件系统路径读盘（作用域判断留在后端一处）。
2. 上限 **32 MiB**：`Content-Length` 或拿到字节后超过即不写盘，返回 `{src:'', fileUri:'', reason:'too-large'}`。
3. 写进 `context.globalStorageUri/images/`：文件名 = 内容 sha256 前 16 位 + 原扩展名（重复取图不重复写）；`writtenImages: Set<string>` 记账。
4. 目录有界：写入后按 mtime 裁剪到 **≤ 256 个文件且 ≤ 512 MiB**（超出删最旧），并把被删的从 `writtenImages` 移出。
5. 取字节/写盘失败 → `{src:'', fileUri:'', reason:'failed'}`，不抛。

**B. `rpcDepsFor` 扩签名 + 两个调用点（`wireView` 服务两个 `ChatPanel`、`resolveCustomEditor` 服务会话标签页）都设 `localResourceRoots`**

> **先测量再动手**：会话标签页（`resolveCustomEditor`）今天**没有** `webview.options`，而它同一行用 `renderWebviewHtml(panel.webview, …)`（内部就 `asWebviewUri(distRoot())`）。若这台 VS Code 对越界资源抛/拦，**那个标签页现在连 JS 都加载不了**——那是比"图片不显示"更严重的既有缺陷。任务 2 的第一步就是打开一个会话标签页、看页面是否正常渲染并把结论写进报告；若不正常，把该面的 `webview.options` 补齐属于本计划（owner 已裁决"两处都要显示"，这是它的前置），不算扩范围。

- `rpcDepsFor(post, webview)`：`webview` 用于 `asWebviewUri`；**两个调用点**（`wireView`（`extension.ts:308`，一个点服务两个 `ChatPanel`）与会话标签页 `resolveCustomEditor`（`:354`））同步传入自己的 `webview`。
- `ChatPanel` 的 options 改成 `localResourceRoots: [distRoot(), imagesRoot]`（`imagesRoot` 由 `extension.ts` 构造时传入；`imagesRoot` = `globalStorageUri/images`）。
- 会话标签页（`resolveCustomEditor`）：补 `panel.webview.options = { enableScripts: true, localResourceRoots: [distRoot(), imagesRoot] }`（现在完全没有该项；它今天是否还能正常渲染，由任务 2 的第一步实测决定）。

**C. 端口加一个可选能力**（`provideSurfaceNavigation.ts`）

```ts
/** Loads a workspace image for <img src> and for opening it; absent when the surface can't. */
loadWorkspaceImage?: (path: string, scope: WorkspaceScope) => Promise<{ src: string; fileUri: string }>
```

- 面板实现：`transport.loadWorkspaceImage(...)`；web 不提供 → 组件走原 `previewUrl`（行为逐字不变）。

**D. `ToolCallCard` 只改"怎么显示、怎么点"**

- **取图时机（owner 已选：保持默认收起、展开才取）**：`props.open` 在面板里恒为 `undefined`（`ThreadView.vue:96`/`ChatView.vue:270` 只传 `:default-open="false"`，没有 `:open`），所以**不要**拿 `props.open` 当开关。`ToolCallCard` 自己维护 `expanded`：初始 `props.open ?? openedByDefault.value`（`:436-438`，与卡片真正的打开条件一致——将来某个 caller 传 `:default-open="true"` 时卡片开着却不取图就错了），**监听自己的 `update:open`**（`:8` 已在往上传这个事件）把它更新，**并跟随受控 `open` 的后续变化**：`watch(() => props.open, (v) => { if (v != null) expanded.value = v })`（`SubagentConversation.vue:34-36` 是受控用法：父级改折叠态时 reka-ui 不补发 `update:open`，不跟就会滞留）；`watch([() => props.step.previewPath, expanded])`——`expanded === true` 才取图，路径变了重取。无端口时不取（走原 `previewUrl`）。**不改** `ThreadView`/`ChatView`/`SubagentConversation` 的调用点。
- **显示（一个状态机；本节只讲 `<img>` 画不画，文案统一在下面「渲染」段）**：面板侧用 `imageStatus: 'idle' | 'loading' | 'ready' | 'unavailable'`（初值 `idle`；展开后置 `loading`；`loadWorkspaceImage` 成功且 `src` 非空 → `ready`；`src === ''` 或抛错 → `unavailable`）。
  - `idle`（未展开）与无端口（web）→ 与今天逐字相同：`v-else-if="previewUrl"` + `<img :src="previewUrl">`。
  - `loading` → **不画 `<img>`**。
  - `ready` → `<img :src="resolvedSrc">`（**不用** `resolvedPreview || previewUrl` 这种回退：回退到相对路径就是一片破图）。
  - `unavailable` → **不画 `<img>`**。
- **点击**：**不要**静态写 `@click.prevent`（那会把 web 端 `target="_blank"` 的"新标签打开"一并掐死）。`ToolCallCard` 里先注入端口：`const navigation = useSurfaceNavigation()`（该组件目前**没有**注入它，这是本计划新增的一行）；然后 `@click="onImageClick"`：
  组件里**新增四个局部 ref**（该组件现在没有任何 notice/error ref；名字就按这四个，测试按它们写）：
  ```ts
  const imageStatus = ref<'idle' | 'loading' | 'ready' | 'unavailable'>('idle')
  const resolvedSrc = ref('')          // loadWorkspaceImage 返回的 src
  const resolvedFileUri = ref('')      // 同一个返回里的 fileUri，点击用
  const imageNotice = ref<'' | 'open-failed'>('')

  function onImageClick(event: MouseEvent) {
    const loader = navigation.loadWorkspaceImage
    if (!loader) return            // web：不 prevent，交给浏览器按 target=_blank 打开
    event.preventDefault()
    if (!resolvedFileUri) return   // 取图失败/过大：已画"这张图不可用"，点击无动作
    void navigation.openExternal(resolvedFileUri).then((r) => {
      if (!r.opened) imageNotice.value = 'open-failed'
    })
  }
  ```
  渲染（媒体块内、`<a>` 之后一行；`role="status"`，`data-testid="tool-image-notice"`）——**每行文案只有一个触发源，别写重复分支**：
  - `imageStatus === 'loading'` → `t('chat.toolImageLoading')`；
  - `imageStatus === 'unavailable'` → `t('chat.toolImageUnavailable')`，**且不画 `<img>`**（与「显示」段是同一条规则，只有这一处实现）；
  - `imageNotice === 'open-failed'` → `t('chat.toolImageOpenFailed')`（`imageNotice` 只在 `onImageClick` 里被置成这个值；owner 已选：打开失败要留一行提示）；
  - 其余（`idle`/`ready` 且没打开失败）→ 不渲染这一行。
  `:href`/`target` 保留，`ToolCallCard.test.ts:59-60` 仍绿；**另加一条**「无端口时点击既不 `preventDefault` 也不调 `openExternal`」（这是行为回归，属性断言抓不到）。
- 资源：**传输层按 `path+scope` 记忆一次**（`Map` 存 Promise），同一张图重复展开不再过 RPC。

**E. 守卫的受控 `file:` 例外**（`openExternalUrl.ts`）

```ts
export function openableExternalUrl(raw: unknown, allowedFiles: ReadonlySet<string>): { url: string } | { reason: 'empty' | 'scheme' | 'length' }
```

- 绝对 `https:` → 放行（无条件）。
- `file:` → 必须能被 `fileURLToPath(url)` 还原成**普通文件系统路径**，去掉符号链接/归一化后**命中 `allowedFiles`**（宿主本进程写出并仍在目录里的文件）→ 放行；否则 `scheme`。
- 其他（`http:` / `javascript:` / `data:` / 相对路径）→ `scheme`。
- 用例必须含：带空格路径（`~/Library/Application Support/…`）、`%20` 编码形式、Windows 盘符形态（`file:///C:/…`，用 `path.win32` 分支或直接喂一个已编码 URL 断言 decode 后比较正确）、集合外 `file:`、`https:`、各类非法 scheme。
- `writtenImages` 是唯一来源：**不要**放宽成"任意 `file:` 或任意临时目录"。

**F. 自闭环**：取图与打开都只经面板 RPC（app-server 的 raw 路由 + 宿主临时文件）；不依赖 web 页面、不依赖 gateway 进程。

## Files to change

- `editors/vscode/src/openExternalUrl.ts` + `.test.ts`（受控 `file:` 例外 + 编码/盘符用例）
- `editors/vscode/src/webviewRpc.ts` + `.test.ts`（`loadWorkspaceImage` case + deps；`openExternal` 传 `allowedFiles`）
- `editors/vscode/src/extension.ts`（`rpcDepsFor(post, webview)`、`loadWorkspaceImage` 实现、`imagesRoot`、`writtenImages`、目录裁剪、会话标签页 `webview.options`）
- `editors/vscode/src/panel.ts`（`localResourceRoots` 加 `imagesRoot`）
- `editors/vscode/webview/src/transport.ts` + `.test.ts`（`loadWorkspaceImage` + `path+scope` 记忆）
- `frontend/src/composables/provideSurfaceNavigation.ts`（可选 `loadWorkspaceImage`）+ `.test.ts`
- `editors/vscode/webview/src/App.vue`（端口实现接 `transport.loadWorkspaceImage`）
- `frontend/src/components/chat/ToolCallCard.vue` + `.test.ts`（显示 + 点击；属性保留）
- `frontend/src/locales/index.ts`（新增 **三条**：`chat.toolImageLoading`、`chat.toolImageUnavailable`、`chat.toolImageOpenFailed`，中英各一条，共 6 行，**只追加**；该文件有并行会话改动，编辑前重跑 grep）
- 不动：`frontend/src/lib/api.ts` 的 `workspaceFileRawUrl`（web 仍用它）

## Verification

- 纯函数：`cd editors/vscode && npm test` —— 守卫覆盖 §E 列出的全部用例（含空格路径与盘符）。
- 宿主 RPC：`cd editors/vscode && npm run typecheck && npm test` —— `webviewRpc.test.ts`：`loadWorkspaceImage` 抽出 `path`/`scope`；缺 `path` 抛；`openExternal` 把 `allowedFiles` 交给守卫。
- webview：`cd editors/vscode/webview && ./node_modules/.bin/vitest run` —— `transport.test.ts`：`loadWorkspaceImage` 发出 `{method:'loadWorkspaceImage'}`、返回 `{src, fileUri}`、同一 `path+scope` 只发一次。
- 前端：`cd frontend && pnpm test` —— `ToolCallCard.test.ts` 原两条（`href`/`target`）仍绿；新增四条用例**必须先展开卡片**（媒体块在 `ToolContent` 里，卡片默认收起时既不渲染 `<img>` 也不触发 watch：mount 后 `await card.get('[data-slot="collapsible-trigger"]').trigger('click')` 或直接 `vm.$emit('update:open', true)`）：展开后 `img.src` 用解析出的 `src`、点击调 `openExternal(fileUri)`；**无端口时点击既不 `preventDefault` 也不调 `openExternal`**（属性断言抓不到的行为回归）；展开后、`loadWorkspaceImage` 尚未 resolve 时 `tool-image-notice` 显示的是 **loading** 文案（不是 unavailable），resolve 且 `src` 非空后变成 `<img>`；`openExternal` 返回 `{opened:false}` 时出现打开失败文案。
- 构建：`cd frontend && corepack pnpm --filter @forebrain/vscode-webview build`；`cd editors/vscode/webview && ./node_modules/.bin/vue-tsc --noEmit`。
- **真机验收（必须人工，两处都要看）**：让一轮跑出工具图片（读一个 png / 生成一张图），分别在①侧栏面板、②会话标签页里确认：图片显示出来、点击用系统程序打开；再取一张 > 32 MiB 的图确认显示占位而不是卡死。

## Tasks（有序）

1. 守卫加受控 `file:` 例外（先写测试到红、再实现到绿，含空格/盘符用例）。验证：`cd editors/vscode && npm test` 该文件全绿。
2. **先实测会话标签页**（打开一个会话标签：页面是否正常渲染？`grep`/截图记录）→ 再改 `rpcDepsFor(post, webview)` 签名 + 两个调用点同步 + `ChatPanel`/会话标签页的 `localResourceRoots`（标签页若今天本就渲染不出，这一条同时把它修好，并在报告里写明实测现象）。验证：`npm run typecheck`；`npm test`（`panelHtml.test.ts` 若断言 options 需同步）。
3. `webviewRpc.ts` 加 `loadWorkspaceImage` case + deps；`extension.ts` 实现（`binary:true` 取字节 → 32 MiB 上限 → 写 `images/` 哈希命名 → 目录裁剪 → `{src, fileUri}`）。验证：`npm run typecheck && npm test`。
4. `transport.ts` 加 `loadWorkspaceImage` + `path+scope` 记忆 + 测试。验证：webview `vitest run` 绿。
5. 端口加可选 `loadWorkspaceImage`；`App.vue` 接上。验证：`cd frontend && pnpm test` 全绿（默认分支不变）。
6. `ToolCallCard` 显示 + 点击；先红后绿两条新用例（**用例里先展开卡片**，见 §Verification）。验证：`cd frontend && pnpm test` 全绿。
7. 构建 `dist`，stub host 探针（路由表加 `/api/workspace/file/raw` 返回一张小 png 的 base64）截图：卡片里图片可见；点一次确认走 `openExternal(fileUri)`。
8. 门禁全绿；`plans/README.md` 状态行更新；真机验收结果写进执行报告。

## Done criteria

- 侧栏面板与会话标签页**两处**工具图片都能显示（宿主临时文件 + `asWebviewUri`），点击能用系统程序打开；过大/取图失败时不画破图，画「这张图不可用」一行，且点击无动作。
- 实测：**仅** `writtenImages` 里的文件可被 `file:` 打开；集合外、其他 scheme 一律拒绝（纯函数测试钉住，含带空格路径与 Windows 盘符）。
- 单图 > 32 MiB 不取、不写盘，卡里显示占位而不是卡死；同一张图重复挂载不过 RPC。
- web 端行为逐字不变：无端口时 `src`/`href`/`target` 与今天相同（`ToolCallCard.test.ts:59-60` 仍绿），且点击**不** `preventDefault`、**不**调 `openExternal`（`target=_blank` 照旧把图开进新标签）。
- 三行文案各按时机出现：取图期间 `chat.toolImageLoading`（不画破图）、过大/失败 `chat.toolImageUnavailable`、打开失败 `chat.toolImageOpenFailed`（都挂在 `data-testid="tool-image-notice"` 上）。
- 取图字节来源只有一条：app-server 的 `/api/workspace/file/raw`（带 `binary:true`，base64 回）。
- 自闭环：不依赖 web 页面、不依赖 gateway 进程。

## STOP conditions

- `asWebviewUri` + `localResourceRoots` 在这台 VS Code 上加载不了 `globalStorageUri` 下的文件 → STOP，报告实测报错；**不要**改用 `data:` 内联大图。
- 取字节必须另造 HTTP 通道（`appserver.dispatchHTTPRPC` 的 `binary`/`bodyBase64` 接缝不可用）→ STOP，报告。
- `rpcDepsFor` 签名改动牵连超过那**两个**调用点（`wireView` 与会话标签页）→ STOP，报告全部调用点再定。
- `ToolCallCard` 改动让 web 的 `pnpm test` 变红 → STOP（默认分支被改了语义）。

## Maintenance

- 宿主只允许打开**自己写出来的**文件（`writtenImages`）；这条集合与目录裁剪是安全/资源边界，不要放宽成"任意 `file:`"。
- 面板"打开外部东西"的出口只有两个：`openExternal`（https + 受控 file）与既有 `openDeliverable`（按类型开文件/diff）；不要新增第三条。
- 取图通道只有一条：`loadWorkspaceImage`（`binary:true` + `asWebviewUri`）。`<img src="/api/…">` 在 webview 里永远 404，永远别写回这种形式。
- `OpenInItemLink.vue`（`target="_blank"`）被 `open-in-chat/providers/items/*` 引用，但**整个 open-in-chat 家族在 `frontend/src` 与 `editors/vscode/webview/src` 零引用**（已 grep），故不纳入本期。

## 执行记录（2026-12-01，advisor 派发 + 评审）

- **Verdict**: APPROVE（tech lead 亲跑全部门禁与 done criteria，未复用执行器自报）
- **Worktree**: `.worktrees/plan-419-vscode-tool-images`，分支 `plan-419-vscode-tool-images`，基于 `bbc39acb`，一个提交 `27afd5d5`（14 文件 +752/−29，未 push，**合并由 owner 决定**）
- **Tasks**: 1–8 全部 done。Task 2 的「先实测会话标签页」与 Task 7 的「真机 stub host 截图」只做到可做到的半边：本环境无 VS Code 宿主，标签页改前是否渲染无法测量；探针改用浏览器里渲染真组件 + 桩端口截图。
- **我自己跑过的验证**（都在 worktree 内）：
  - `editors/vscode`：`npm run typecheck` 通过；`npm test` → 148 pass / 1 skip / 0 fail（skip 是 `FOREBRAIN_E2E_BINARY` 门控的既有用例）；`npm run compile` 通过（`node:path`/`node:crypto`/`node:url` 打包无碍）
  - `editors/vscode/webview`：`vitest run` → 8 files / 92 passed；`vue-tsc --noEmit` exit 0
  - `frontend`：`pnpm test` → 200 files / 1680 passed；`pnpm typecheck` 通过；`corepack pnpm --filter @forebrain/vscode-webview build` 通过（`dist` 为 gitignore，构建后工作树干净）
  - 内容判据：`ToolCallCard.test.ts:59-61`（`href === img.src`、`target=_blank`）原样未改且绿；守卫用例含带空格路径、`%20`、Windows 盘符、集合外 `file:`、`../` 逃逸、`file://remote-host`；基线 `bbc39acb` 上 `loadWorkspaceImage` 零命中（取图桥确实是新增）
  - 视觉：执行器探针截图（`~/.forebrain/workspace/state/capture/1796093563336138000.png`）四个状态与设计一致——ready 画宿主地址、loading 不画 `<img>`、unavailable 一行文案无破图、web 无端口仍用相对 raw URL 且 `href/target` 不变；读数 `openExternal → file:///Users/…/images/ab12cd34ef567890.png`、`defaultPrevented → true`
- **Scope**：14 个文件，全部在计划 in-scope 内，无越界改动；`frontend/src/lib/api.ts` 的 `workspaceFileRawUrl` 未动。
- **Deviation 与理由**：①守卫改在 417 放的位置调用（`extension.ts` 的 `openExternal` dep 里 `openableExternalUrl(url, writtenImages)`），没有把 `allowedFiles` 塞进 `WebviewRpcDeps`——计划 §Files 把「openExternal 把 allowedFiles 交给守卫」记在 `webviewRpc.test.ts`，实际断言落在 `openExternalUrl.test.ts`；这样 417 的接缝与其三条用例原样不动，且**安全边界留在真正持有打开动作的宿主层**，webview 面向的分发器拿不到名单。判为有据且更严的偏离。②传输层记忆的 Promise 在答案没有 `src` 时删除条目（文件后来才出现时再开卡会真重试一次），「一张图一次 RPC」对成功取到的图成立。③提示行复用既有 `.tool-media-meta` 样式，未新增 class。
- **未做 / 留给后续**：**STOP 条件 1（`asWebviewUri` + `localResourceRoots` 能否加载 `globalStorageUri` 下的文件）在本环境无法测量**——无 VS Code 宿主、无 `~/.vscode-test` 缓存、集成套件不含取图用例；这一条是 owner 真机验收的第一项，改前标签页是否能渲染同样待真机确认（`resolveCustomEditor` 此前完全没设 `webview.options`，`enableScripts` 也没开，补齐属于本计划已获授权的范围）。真机验收（两处可见、点击用系统程序打开、> 32 MiB 占位）NOT RUN。
- **已知限制（非本期引入）**：`/api/workspace/file/raw` 自身有 6 MiB 上限（`2 × llm.DefaultMaxImageBytes`，超出 413），与 web 同一行为；因此 6–32 MiB 的图在**两个面都**显示「这张图片不可用」，宿主的 32 MiB 上限只是兜底。要放宽得先动 raw 路由的共享契约。
- **合并与清理（owner 2026-12-01 指令「合并回主树dev分支，清理worktree和同名分支」）**：`git merge --ff-only plan-419-vscode-tool-images` → dev `bbc39acb` → **`27afd5d5`**（14 文件 +752/−29，未 push）；worktree `.worktrees/plan-419-vscode-tool-images` 与分支 `plan-419-vscode-tool-images` 已删除。合并后在新 dev 上复跑门禁：extension `tsc` + `npm test` 148 pass/1 skip、`npm run compile` ✓；webview `vue-tsc` 0 + `vitest` 92 passed、`pnpm --filter @forebrain/vscode-webview build` ✓；frontend `pnpm test` 1680 passed + `typecheck` ✓；`dist`（webview + extension）已重建。真机验收仍待 owner 打开 VS Code（面板侧栏 + 会话标签页）确认，第一项是 STOP 条件 1 的实测。