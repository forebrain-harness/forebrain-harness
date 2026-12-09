# Plan 465: VS Code webview 底栏的 ⇄ N 与同目录代理面板

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you
> maintain the index.
>
> **Drift check (run first)**: `git ls-files --error-unmatch
> editors/vscode/webview/src/components/ComposerBar.vue editors/vscode/webview/src/App.vue
> frontend/src/composables/useChatStream.ts frontend/src/components/chat/PeerRosterCard.vue
> frontend/src/composables/providePeerDirectory.ts` 成功后，跑
> `git diff --stat 34a1c7c6 -- <这五个文件>` 与 `git status --porcelain -- <这五个文件>`。相对基线的差异必须
> 恰是 plan 466 已落入的那几处（`useChatStream.ts` 的 `setPeerTreeLive` 与 `peer_tree_event` 处理），此外任一文件有
> 未提交改动，或与下文「Current state」摘录不一致即 STOP（行号漂移不算，内容不一致才算）。
>
> **Visual contract**: `plans/465-vscode-peer-tree-chip-prototype.html`（owner 确认稿）。实施 1:1 还原；
> 偏差按 owner 2026-10-11 的规则必须修。

## Status

- **Priority**: P0（owner 2026-12-08：「web端和vscode插件端必须对齐tui端，新增同目录树里其它在线代理数点击的完整UI和UX」→
  「web端不做。只做vscode插件端和tui端」）
- **Effort**: M
- **Risk**: MED（共享组件 `useChatStream` 多一个默认关闭的「同目录名单实时」开关；web 端 ChatView 不挂、不开）
- **Depends on**: plan 464（VS Code 的 app-server 注册为 peer；`/api/peers` 的 `same_tree` 按会话根目录读）——没有它 N 恒为 0；
  plan 466（名单变更即推 `peer_tree_event`，`setPeerTreeLive(on)` 开关）——没有它 chip 没有数据来源。排在 463 之后执行。
- **Category**: feature（VS Code webview）
- **Planned at**: commit `34a1c7c6`，2026-12-08，工作树干净。下文行号均指该提交。

## Why this matters

TUI 的 footer 有 `⇄ N`（plan 199 §3.5），463 让它可点。VS Code 插件的聊天面是它自己的 Vue webview
（`editors/vscode/webview/`，经别名复用 `frontend/src` 的组件），composer 底栏目前没有任何同目录代理的计数。
owner 的要求是三端里做了的两端（TUI、VS Code）一致：底栏 `⇄ N`，点开即见名单，名单的画法照 `peer_list`
（list agents）工具消息卡。

owner 2026-12-07 常设规则：三端新增界面元素不写说明性句子，只放数据与必要的短标签；不新增图标、边框、底色、
分组标题；字号/颜色沿用所在位置已有样式。本计划新增的可见元素只有一个 chip（`⇄ 4`，TUI 同一字形）和它向上
弹出的面板：头是引擎卡头的三个词，行是 `PeerRosterCard` 的原样行。

## Current state

**webview 的底栏**

- `editors/vscode/webview/src/components/ComposerBar.vue:71-122`：`<PromptInputFooter class="wv-composer-footer !px-2 !pb-2 flex-wrap">`，
  左簇 `ComposerPlusMenu`、`ModeChip`、`ApprovalPresetPicker`、待办 chip；右簇
  （`:94-121`）依次 `ContextRing`、`ModelChip`、`EffortChip`、`PromptInputSubmit`（class `wv-send`）。
  窄屏（`:363-378`）两簇各占一行、右簇 `margin-left: auto`。
- webview 底栏把每个 chip 降一档：`.wv-composer :deep(.forebrain-chip-btn) { height: 26px; padding: 0 8px; gap: 5px;
  font-size: 11.5px }`（`ComposerBar.vue:337-342`，owner 2026-11-29），发送键同样 26px（`:352-356`）。**新 chip 不写自己的
  尺寸**，继承这一档（原型已按 26px / 11.5px 画）。
- 同目录代理的数据已经在树里：`App.vue:411` `const stream = useChatStream()`，`:421` 解出 `heldPeers, answerPeerHeld,
  peerDirectory`，`:940` `providePeerDirectory(peerDirectory)`。`providePeerDirectory.ts:15-42`：
  `injectPeerDirectory()` 在没有 provider 时回 `null`。webview 里**没有** `peerCrowd`/`PeerDrawer`。
- `useChatStream.ts:3063-3067`：`peerDirectory = ref<PeerDirectoryView>({ files: [], sameTree: [], other: [], otherTotal: 0 })`，
  `PEER_DIRECTORY_PAGE_SIZE = 20`；`:3931-3958` `refreshPeerDirectory(page)`：无 `sessionId` 即清空；否则
  `forebrainApi.peersDirectory(sid, page, 20)` 写回四个数组与 `heldPeers`，失败吞掉；`:7341-7346` 全部导出。
  调用时机只有三个（抽屉开、翻页、`peer_message_held` 事件 `:3916`），**没有轮询**；`applySessionReset`
  （`:4292-4294`）清空。**466 之后**：`setPeerTreeLive(true)` 打开的那一面在 bind 后读一次，并在服务端推来
  `peer_tree_event`（名单的指纹变了才有）时再读；web 端不开。`dispose` 在 `:3573` 经 `onScopeDispose` 挂上（`stopRuntimeTimer` 与 `subagentClockTimer` 在此清）。
- `frontend/src/lib/api.ts:5309-5313` `peersDirectory(sessionId, page, pageSize)` → `GET /peers`（webview 经 `http` RPC
  转到 app-server 的 REST，`webviewRpc.ts:301-351`，白名单放行 `/api/…`）；`:1952-1961` `PeerAgentRow { name; kind?;
  status?; task?; cwd?; mark; tone; self }`，`:139` 响应统一 `toCamelCase`。

**peer_list 卡的行（面板要照它画）**

- `frontend/src/components/chat/PeerRosterCard.vue:7-34`：`<div class="peer-roster" data-testid="peer-roster">`，
  每行 `data-testid="peer-roster-row"`：`PeerMark`（`mark`/`tone` 来自引擎）+ `.nm` + `.st`（状态点与
  `peerStatusLabel`）+ `.l2`（task）+ `.l3`（`placeOf`：`peerKindLabel(kind)`、`sameTree` 时
  `t('chat.peerSameTree')`、idle 且有 `activeAgo` 时追加）。props `answer: ReadableAnswer`（`:46`），
  `rows` 必填（`useChatStream.ts:833-835`）。空名册画 `chat.peerRosterEmpty`。
- 卡头词来自引擎：`headerActionWord('Listed agents', lang)` → `'已列出代理'`
  （`ai-elements-vue/packages/elements/src/tool/headerWords.ts:135-137`，`frontend/src/locales/toolHeader.ts:7` 再导出）。
- 既有可复用的文案：`chat.peerCrowdAria`（`frontend/src/locales/index.ts:1800` zh「这个目录还有 {count} 个代理，查看」/
  `:4503` en「{count} more agents in this directory, view」）。
- chip 与浮层的既有样式：`.forebrain-chip-btn`（`frontend/src/assets/main.css:810-860`，含 `:focus-visible` 的品牌色焦点环）、
  `.forebrain-chip-menu`（`:893-905`：`position:absolute; bottom: calc(100% + 8px); padding: 6px; …`）。
  `EffortChip.vue:3-16` 的 chip 写法（`aria-haspopup`、`aria-expanded`、`v-tip:top`、`data-testid`）与
  `:90-95` 的「文档 pointerdown 关闭」是要照抄的两个先例。

**测试与命令**

- webview：vitest + `@vue/test-utils`（`editors/vscode/webview/src/components/ComposerBar.test.ts:1-43`：
  `baseProps()`、`bar(overrides)`；默认**不** provide `PeerDirectoryKey`）；`App.test.ts` 用 `fakeHost.postMessage`
  按路径前缀应答 `http` 帧。测试启动即 `setLocale('zh')`（`webview/src/test-setup.ts:8`）。
- frontend：vitest，`*.test.ts` 与源码同目录；`frontend/src/composables/useChatStream.test.ts` 已覆盖 `refreshPeerDirectory`。
- 命令（`editors/vscode/README.md:190-192`）：`cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck|test|build`；
  frontend 自身 `cd frontend && pnpm typecheck && pnpm vitest run <文件>`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| frontend 类型 | `cd frontend && pnpm typecheck` | 无错误 |
| frontend 聚焦 | `cd frontend && pnpm vitest run src/components/chat/PeerTreeChip.test.ts src/composables/useChatStream.test.ts` | pass |
| webview 类型 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview typecheck` | 无错误 |
| webview 测试 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview test` | pass |
| webview 构建 | `cd frontend && corepack pnpm --filter @forebrain/vscode-webview build` | `editors/vscode/webview/dist` 更新（构建产物是否入库以 `git status` 为准，见 Scope） |
| frontend 整体 | `cd frontend && pnpm test` | pass（共享组件改动的回归） |
| 真机 | VS Code（在**仓库根**跑 `bash scripts/build-vscode-forebrain-ext.sh` 的开发 VSIX，或扩展开发宿主；`forebrain.binaryPath` 指向 `build/bin/forebrain`，`forebrain.home` 指向 scratch 目录） | Step 5 的五项观察 |

## Scope

**In scope**
- 新建 `frontend/src/components/chat/PeerTreeChip.vue` 与 `PeerTreeChip.test.ts`
- `editors/vscode/webview/src/components/ComposerBar.vue`（右簇放一个组件）、`ComposerBar.test.ts`
- `editors/vscode/webview/src/App.vue`（一行：打开实时开关）、`App.test.ts`
- `frontend/src/composables/useChatStream.ts`、`useChatStream.test.ts`：**不改**（466 已加 `setPeerTreeLive` 与事件处理；本计划只核对）

**Out of scope**
- web 端 `frontend/src/views/ChatView.vue`、`WorkshopView.vue`（owner：「web端不做」）：不挂 chip、不开实时开关；
  顶栏既有的同目录代理叠放入口与 `PeerDrawer` 原样不动。
- i18n 新键：本计划一个都不加（aria 用 `chat.peerCrowdAria`，头用引擎卡头词，行用 `PeerRosterCard` 自己的措辞）。
- 引擎与 REST（464）、TUI（463）。
- 面板行的交互（点行打开某个代理、发消息）：面板是只读名单。

## Git workflow

- 在 `.worktrees/465-vscode-peer-tree-chip` 隔离 worktree 里做（**从 plan 463 的提交建**；或由 operator 先把
  467 → 464 → 466 → 463 合进 dev 再从 dev HEAD 建）。
- 一个提交：`feat(vscode): the composer footer's ⇄ count opens the same-tree agents`，DCO `git commit -s`。
- **不要** merge 进 dev、不要 push。若 operator 禁止提交，保留未提交改动并说明。
- `editors/vscode/webview/dist` 若被 `git ls-files` 跟踪，构建产物随提交；若未跟踪（`.gitignore`），不要加进来。

## Steps

### Step 1: 核对 466 留下的两个口子，webview 打开实时

466 已经在 `frontend/src/composables/useChatStream.ts` 里加了 `setPeerTreeLive(on: boolean)`：打开后 bind 完读一次
`refreshPeerDirectory()`，收到 `peer_tree_event`（`sessionId` 匹配）再读一次；关闭时两者都不做。本步不写轮询、不写定时器。

1. 核对：`grep -n "setPeerTreeLive\|peer_tree_event" frontend/src/composables/useChatStream.ts frontend/src/lib/forebrainGatewayRuntime.ts`
   两处都有；`grep -n "setInterval" frontend/src/composables/useChatStream.ts | grep -i peer` 无输出。
2. `editors/vscode/webview/src/App.vue:411` 之后：`stream.setPeerTreeLive(true)`（web 的 `ChatView.vue` 不加）。
3. 用例（`editors/vscode/webview/src/App.test.ts`，沿用 `fakeHost` 按路径应答 `/api/peers`）：页面 bind 到会话后
   `/api/peers` 被请求一次；宿主推一条 `{op: "peer_tree_event", session_id: "<当前会话>"}`（线上字段是 snake_case，
   `server.go:926`）→ 再请求一次；`session_id` 不匹配的事件不请求。`frontend/src/composables/useChatStream.test.ts` 的对应用例由 466 提供，本步只确认不动即绿。

验证：`cd frontend && corepack pnpm --filter @forebrain/vscode-webview test` → pass（含新增两条）。

### Step 2: `PeerTreeChip`——chip 加面板，行照 peer_list 卡

新建 `frontend/src/components/chat/PeerTreeChip.vue`（原型 `plans/465-vscode-peer-tree-chip-prototype.html` ②③④ 帧）：

```vue
<template>
  <div v-if="count > 0" ref="rootRef" class="relative" @keydown.esc="close(true)">
    <!-- The footer's ⇄ N, the same glyph and count the terminal draws; the tip
         and the accessible name are the crowd button's own sentence. -->
    <button
      ref="chipRef"
      type="button"
      class="forebrain-chip-btn peer-tree-chip"
      v-tip:top="t('chat.peerCrowdAria', { count })"
      :aria-label="t('chat.peerCrowdAria', { count })"
      aria-haspopup="dialog"
      :aria-expanded="open"
      data-testid="peer-tree-chip"
      @click="open = !open"
    >
      <span>⇄ {{ count }}</span>
    </button>
    <div
      v-if="open"
      class="forebrain-chip-menu right-0 w-[360px] max-w-[calc(100vw-5rem)] peer-tree-menu"
      role="dialog"
      :aria-label="head"
      data-testid="peer-tree-panel"
    >
      <div class="peer-tree-head">{{ head }}</div>
      <PeerRosterCard :answer="roster" />
    </div>
  </div>
</template>
```

script 要点：
- `const directory = injectPeerDirectory()`；`const peers = computed(() => directory?.value.sameTree ?? [])`；
  `const count = computed(() => peers.value.length)`。
- `const head = computed(() => headerActionWord('Listed agents', locale()))`（`locale`/`headerActionWord` 从
  `@/locales` 与 `@/locales/toolHeader` 取；按 `useI18n` 现有的语言取法）。
- `const roster = computed<ReadableAnswer>(() => ({ rows: [], peers: peers.value.map((row) => ({
    name: row.name, kind: row.kind, status: row.status, task: row.task, sameTree: true, mark: row.mark, tone: row.tone,
  })) }))`——`mark`/`tone` 是网关已派生好的身份块，组件不自己推。
- 关闭：`close(refocus: boolean)`；`watch(count, (n) => { if (n === 0) close(false) })`（chip 随之消失）；
  文档 `pointerdown` 落在根外即关（照 `EffortChip.vue:90-95`）；Esc 关并把焦点还给 chip。
- 样式（scoped，只两条，不加别的）：

```css
.peer-tree-menu { padding: 0; }           /* 行用 PeerRosterCard 自己的 9px 11px */
.peer-tree-head { padding: 9px 11px 0; font-size: 12px; color: var(--forebrain-text-2); }
.peer-tree-chip { font-variant-numeric: tabular-nums; }
```

`max-w-[calc(100vw-5rem)]`：chip 左边是发送键，右缘离视口右边约 60px，既有浮层的 `100vw-2rem` 会让 360 宽的
面板左侧出屏（原型 ④ 帧就是按这个上限画的）。60px 是按 8+26+8 加容器内边距估的——Step 5 真机时量一次 chip 右缘到
视口右边的距离，把实测值写在类名旁；落在 32–80px 之外就改这个上限并同步原型。

行与行之间的虚线是 `PeerRosterCard` 既有的分隔规则（`.peer-roster-row + .peer-roster-row { border-top: 1px dashed … }`），
沿用，不是新增边框。

用例（`PeerTreeChip.test.ts`，`setLocale('zh')`，provide 一个 `ref<PeerDirectoryView>`）：
- 三行 → chip 文本 `⇄ 3`，`aria-label`「这个目录还有 3 个代理，查看」，`aria-expanded="false"`，面板不存在。
- 点击 → `peer-tree-panel` 出现，`role="dialog"`，头「已列出代理」，`peer-roster-row` ×3；首行含名字、
  「工作中」（`busy`）、「终端」（kind `terminal`）、「同目录」；`waiting` 行的状态点带 `st--wait`。
- `setLocale('en')` → 头「Listed agents」、aria「3 more agents in this directory, view」。
- 面板开着时把 `sameTree` 改空 → chip 与面板都没了；改回 → chip 回来、面板是关的。
- Esc 关闭且 `document.activeElement` 是 chip；根外 `pointerdown` 关闭；再点 chip 关闭。
- `sameTree` 为空 → 组件什么都不画；没有 provider → 什么都不画。

验证：`cd frontend && pnpm vitest run src/components/chat/PeerTreeChip.test.ts` → pass；`pnpm typecheck` → 无错误。

### Step 3: 放进 webview 的底栏

1. `editors/vscode/webview/src/components/ComposerBar.vue:113-121`：在 `</EffortChip>`（或其 `v-if` 为假的空位）与
   `<PromptInputSubmit>` 之间放 `<PeerTreeChip />`；`import PeerTreeChip from '@/components/chat/PeerTreeChip.vue'`。
   不加 props（组件自己注入 `PeerDirectoryKey`），不改 emits。
2. `editors/vscode/webview/src/App.vue:411` 之后：`stream.setPeerTreeLive(true)`（Step 1 已做；此处只是确认它在 `useChatStream()` 之后）。
3. 用例：
   - `ComposerBar.test.ts`：`bar()` 默认无 provider → `find('[data-testid="peer-tree-chip"]').exists()` 为 false；
     用 `global.provide: { [PeerDirectoryKey as symbol]: ref({ ...sameTree 三行 }) }` 挂载 → chip 存在，文本 `⇄ 3`，
     且在 DOM 顺序上位于 effort chip 之后、发送键之前；点击后面板出现在同一棵树里。
   - `App.test.ts`：见 Step 1 第 3 条。

验证：webview `typecheck`、`test`、`build` 三条命令；`cd frontend && pnpm test` → pass。

### Step 4: 与原型对账

打开 `plans/465-vscode-peer-tree-chip-prototype.html` 与真机里的面板并排核对（owner 2026-10-11：实施须 1:1 还原设计稿）。
尺寸按 webview 底栏那一档量，不是 web 的 30px：

- chip：26px 高、11.5px、无图标无箭头、数字等宽（继承 `.wv-composer :deep(.forebrain-chip-btn)`，自己不带尺寸）；
- 面板：右缘对齐 chip、向上 8px、宽 360（窄侧栏按 `calc(100vw - 5rem)` 收）、圆角 10、`--forebrain-shadow-pop`、无内边距；
- 头：12px 次级色、无底色无边框；
- 行：与 `peer_list` 卡逐项一致（身份块 20px、名字 600/13.5px、状态点 7px、任务 13px 省略号、地点 12px 等宽、行间虚线）。

任何偏差先修再继续。

### Step 5: 真机

VS Code（README「Development」的路径：开发 VSIX 或扩展开发宿主；`forebrain.binaryPath` 指向含 464 的
`build/bin/forebrain`；`forebrain.home` 指向 scratch 目录），在同一仓库根另起一个隔离 `FOREBRAIN_HOME` 的 TUI
（`run-forebrain` 技能）并各发一轮：

1. VS Code 底栏 effort 右侧出现 `⇄ 1`；TUI footer 也从无到 `⇄ 1`（464 的注册生效）。
2. 点击 `⇄ 1` → 面板向上弹出，头「已列出代理」，一行是 TUI（kind「终端」、状态、任务、「同目录」）。
3. 再开一个 TUI：约半秒内 chip 变 `⇄ 2`（466 的 `peer_tree_event`），面板开着时行就地变两行；关掉它 → 变回 `⇄ 1`。
4. 关掉 TUI：chip 消失、面板随之关闭；再开 TUI → chip 回来。
5. 窄侧栏（约 360）：chip 随右簇换行，面板左缘不出屏。VS Code 语言切到英文：头「Listed agents」。

用 `capture`（screen/region）留两张截图路径进报告（chip 收起、面板展开）。做不了真机的步骤写 BLOCKED 并说明卡在哪。

## Test plan

- 新：Step 1 的 `App.test.ts` 两条、Step 2 的 `PeerTreeChip.test.ts` 六条、Step 3 的 `ComposerBar.test.ts` 两条。
  `useChatStream.test.ts`（466 的用例）不动即绿。
- 既有：`PeerRosterCard.test.ts` 三条不动即绿（组件没改）；`ChatView.test.ts` 里与 `refreshPeerDirectory` 相关的用例
  不动即绿（web 不开实时开关）。
- 真机：Step 5 的五项观察与两张截图。

## Done criteria

- [ ] `cd frontend && pnpm typecheck && pnpm test` 通过；webview `typecheck`/`test`/`build` 三条通过
- [ ] `grep -rn "setPeerTreeLive(true)" frontend/src editors/vscode/webview/src --include=*.vue --include=*.ts | grep -v test` 恰 1 处，在 `editors/vscode/webview/src/App.vue`
- [ ] `grep -n "PeerTreeChip" frontend/src/views/*.vue` 无输出（web 端没挂）
- [ ] `git diff 34a1c7c6 -- frontend/src/locales/index.ts frontend/src/composables/useChatStream.ts` 只有 464/466 留下的改动（本计划没碰）
- [ ] `PeerTreeChip.vue` 的 `<style>` 里只有 Scope 列出的三条规则；模板里没有说明性句子
- [ ] 真机五项观察完成并有截图路径，或报告写明 BLOCKED
- [ ] `git status --porcelain` 只有 Scope 内的文件（构建产物按「是否被跟踪」处理）
- [ ] `plans/README.md` 本计划状态行已更新

## STOP conditions

- `setPeerTreeLive` 或 `peer_tree_event` 的处理不在 `useChatStream.ts`/`forebrainGatewayRuntime.ts` 里（466 未落地或被改走样）：STOP，不要在本计划里重做。
- `ComposerBar.vue` 的右簇顺序被改过（`EffortChip` 不再紧挨 `PromptInputSubmit`）：记录现象并 STOP。
- `PeerRosterCard` 的 props 或 `ReadableAnswer` 的形状变了。
- 真机里 `/api/peers` 的 `same_tree` 恒为空而 464 已并入：那是 464 的 STOP 条件（会话根目录解析不到），不要在这里改
  `sessionDisplayRoot`。
- 某步验证在合理修正后仍失败两次。

## Maintenance notes

- 评审重点：(1) 实时开关只在 webview 打开，没有定时器；(2) chip 与面板同源（`peerDirectory.sameTree`），计数归零时
  两者一起消失；(3) 焦点：Esc 回 chip；(4) `max-w-[calc(100vw-5rem)]` 的理由写在模板旁；(5) 没有新增 i18n 键、没有新增
  图标/边框/底色。
- 名单来自 `GET /api/peers` 的 `same_tree`（464 改为按会话根目录读、不靠注册），webview 经 `http` RPC 走 app-server 的
  REST；何时再读由 466 决定（bind 一次 + `peer_tree_event`）。响应里的 `files`/`held`/`other` 本计划不用，但 `held`
  会照旧喂 `heldPeers`（放行横幅）。
- 延后：面板行可点（打开某代理的视图/发消息）；web 端对齐（owner 明确「web端不做」）；TUI 面板的键盘入口（463）。

## Implementation Status

- **Verdict**: **APPROVE**（实现与全部可自动化的 done criteria 在我自己的运行里通过）；**Step 4 的真机对账一半与 Step 5 的真机五项
  按计划写 BLOCKED**：要点进一个真 VS Code 的 webview 里点击，执行者与评审都没有这个能力（`capture` 只能截像素，不能操作）。
- **Worktree / branch**: `.worktrees/465-vscode-footer-peer-tree-chip` / `465-vscode-footer-peer-tree-chip`，一个提交 `8f14da44`
  （DCO），从 `73e61bc2`（已含 467、464、466、463）起，未 push。
- **执行者**: `alibaba/deepseek-v4.1-flash-1017`。
- **我亲跑的门**: `cd frontend && pnpm typecheck` 无错误；`pnpm vitest run src/components/chat/PeerTreeChip.test.ts
  src/composables/useChatStream.test.ts` 2 文件 **225 tests** pass；webview `typecheck` 无错误、`test` 13 文件 **182 tests** pass、
  `build` ✓ 7.4s；`setPeerTreeLive(true)` 在 webview 外 0 处（`App.vue:428` 一处，非测试）；`PeerTreeChip` 在
  `frontend/src/views/*.vue` 0 处；`PeerTreeChip.vue` 的 `<style>` 恰 3 条规则；本提交对 `locales/index.ts` 与
  `useChatStream.ts` 零改动；`git status --porcelain` 空。
- **接受的偏离**: ① **与原型差 2px**：`.forebrain-chip-menu` 自带 `display:grid; gap:2px`，原型 `.menu` 没有 gap，于是
  头与首行之间比原型多 2px。修它要加第四条样式规则、与本计划的 done criteria（只三条）冲突；执行者按可枚举的那条执行并上报，
  我接受这 2px 并记录——owner 若认为视觉契约不容忍，就加一条 `.peer-tree-menu { gap: 0 }` 并同步原型。② 环境：把
  `ai-elements-vue/packages/*/node_modules` 用 `cp -a` 复制（不是 symlink）——symlink 会让组件与测试解析到两个 Vue 实例、
  未改动的测试也全红；这是本机跑前端的正确做法，写在这里给下一次用。③ 构建产物 `editors/vscode/webview/dist` 被 gitignore，
  未入库（符合计划）。
- **未达成 / 未验证**: Step 4 的「与真机面板并排核对」与 Step 5 的五项观察（chip `⇄ 1` 出现、点开面板一行是 TUI、再开一个 TUI
  半秒内变 `⇄ 2` 且行就地变两行、关掉 TUI chip 消失面板自关、窄侧栏换行 + 英文头 `Listed agents`）与两张截图。
  另有计划里「真机量一次 chip 右缘到视口右边的距离」未做，模板注释里的「about 60px」仍是估的。
- **后续**: 这两项与 464 的互通五项观察一样，需要人开一个真 VS Code 窗口去做；步骤见各自的 Step 5。
