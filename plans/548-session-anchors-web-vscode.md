# Plan 548: web 与 VS Code 的会话锚点——刻度轨、悬停预览与历史提问列表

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
> **Drift check (run first)**: 基线是 `dev` `7f189cfd`（规划时点）。评审时 HEAD 已前移到
> `39d89faf`（其间提交只触 out-of-scope 文件；执行前先 `git log --oneline -1` 记录实际
> HEAD）。相对 `7f189cfd`，`frontend/src/locales/index.ts` 已有他人提交的 2 行追加
> （`models.offersEmpty`），**属预期，不得 revert 或覆盖**；若执行时工作区仍有他人未提交
> 改动（如 `pkg/tui/setup.go` 等），同样不得覆盖。只对 in-scope 路径跑：
>
> ```bash
> git diff --stat 7f189cfd -- ai-elements-vue/packages/elements/src/conversation/Conversation.vue \
>   frontend/src/components/chat/sessionAnchors.ts frontend/src/components/chat/SessionAnchors.vue \
>   frontend/src/views/ChatView.vue frontend/src/views/ChatView.test.ts frontend/src/locales/index.ts \
>   editors/vscode/webview/src/components/ThreadView.vue editors/vscode/webview/src/components/ThreadView.test.ts \
>   editors/vscode/webview/src/App.vue editors/vscode/webview/src/App.test.ts
> git status --porcelain -- <同上路径>
> ```
>
> 期望：除 `frontend/src/locales/index.ts` 的上述 2 行他人提交外，`git diff --stat 7f189cfd --
> <路径>` 为空；`git status --porcelain` 对这些路径为空。下面每条内容锚必须命中
> （**行号漂移不算，内容不一致才算 STOP**）：
>
> ```bash
> grep -Fc '    <slot />' ai-elements-vue/packages/elements/src/conversation/Conversation.vue                  # 实测 1
> grep -Fc "  'chat.scrollToLatest': '回到最新'," frontend/src/locales/index.ts                                # 实测 1
> grep -Fc "  'chat.scrollToLatest': 'Back to the latest'," frontend/src/locales/index.ts                     # 实测 1
> grep -Fc 'setTopbar({' frontend/src/views/ChatView.vue                                                       # 实测 1
> grep -Fc 'class="u-wrap"' frontend/src/views/ChatView.vue                                                    # 实测 1
> grep -Fc 'loadOlderMessages,' frontend/src/views/ChatView.vue                                                # 实测 1
> grep -Fc 'olderLoading,' frontend/src/views/ChatView.vue                                                     # 实测 1
> grep -Fc 'olderExhausted,' frontend/src/views/ChatView.vue                                                   # 实测 1
> grep -Fc "<ConversationScrollButton :label=\"t('chat.scrollToLatest')\" />" frontend/src/views/ChatView.vue # 实测 1
> grep -Fc 'class="wv-user"' editors/vscode/webview/src/components/ThreadView.vue                              # 实测 1
> grep -Fc '<Conversation class="wv-thread"' editors/vscode/webview/src/components/ThreadView.vue              # 实测 1
> grep -Fc "    <ConversationScrollButton :label=\"t('chat.scrollToLatest')\" />" editors/vscode/webview/src/components/ThreadView.vue # 实测 1
> grep -Fc "    <ConversationContent class=\"wv-thread-col\">" editors/vscode/webview/src/components/ThreadView.vue # 实测 1
> grep -Fc 'data-testid="header-new-chat"' editors/vscode/webview/src/App.vue                                    # 实测 1
> grep -Fc 'data-testid="header-workbench"' editors/vscode/webview/src/App.vue                                  # 实测 1
> grep -Fc 'const stream = useChatStream({ sideQuestions: true })' editors/vscode/webview/src/App.vue           # 实测 1
> grep -Fc 'sessionId, mode, isStreaming, error, messages, historyLoading, historyError,' editors/vscode/webview/src/App.vue # 实测 1
> grep -Fc 'export interface ChatMessage {' frontend/src/composables/useChatStream.ts                           # 实测 1
> grep -Fc 'loadOlderMessages,' frontend/src/composables/useChatStream.ts                                      # 实测 1
> grep -Fc 'MessageOriginPeer = "peer"' pkg/state/message_parts.go                                             # 实测 1（语义只读锚）
> grep -Fc 'MessageOriginHeartbeat = "heartbeat"' pkg/state/message_parts.go                                   # 实测 1（语义只读锚）
> grep -Fc 'useStickToBottomContext' ai-elements-vue/packages/elements/src/conversation/ConversationScrollButton.vue # 实测 2（只读范例）
> ls frontend/src/components/chat/sessionAnchors.ts frontend/src/components/chat/SessionAnchors.vue \
>   frontend/src/components/chat/sessionAnchors.test.ts frontend/src/components/chat/SessionAnchors.test.ts \
>   frontend/e2e/session-anchors.spec.ts 2>&1 | grep -c 'No such file'                                          # 实测 5（规划时点五个新文件都不存在）
> ```
>
> 注：规划后工作区里出现过并发 agent 留下的同名 **0 字节未跟踪占位文件**
> （`sessionAnchors.test.ts`、`SessionAnchors.test.ts`、`frontend/e2e/session-anchors.spec.ts`），
> 这会让上面 `ls` 的计数变成 2 而不是 5。核对它们确实是 0 字节空文件后，直接在 Step 里写入
> 内容即可（等同于「新文件不存在」），**不算 STOP**；若它们已有非空内容则按 STOP 处理（先弄清
> 是谁的改动）。

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED——`SessionAnchors.vue` 读 `StickToBottom` 的滚动容器与消息 DOM；web 与 VS Code
  共用同一组件，改 `Conversation.vue` 的 slot 转发会同时碰到两端。所有改动只在 UI 层，不触引擎与接口。
- **Depends on**: none（与 `plans/549-session-anchors-tui.md` 无代码依赖，可并行；语义契约两份一致）
- **Category**: direction（feature / UI）
- **Planned at**: commit `7f189cfd`（dev），2026-12-20
- **Owner 已裁决**（2026-12-20，user_interaction）：①锚点＝用户亲自发的每条消息（含排队与中途
  steer；排除 peer / peer_status / process / heartbeat / cron）；②预览＝提问首行 + 该轮助手最终
  答复摘录；③拆成两份计划，本份负责 web+VS Code 共用组件，TUI 在 549。

## Why this matters

长会话里想回到某次提问，现在只能滚轮翻找或在页面里 Ctrl+F 搜文字。参考截图里的两种交互——
ZCode 的左侧刻度轨（每条用户消息一根刻度，悬停出「提问首行 + 答复摘录」预览卡，点击居中跳转）
与 WorkBuddy 的「历史提问」浮层列表（按距离淡出、活动项加粗长刻度、点击/键盘跳转）——正是
forebrain 三端都缺的「会话锚点」导航。web 与 VS Code 的 webview 共用同一套 Vue 组件与
`useChatStream`（VS Code 的 `@` 别名指向 `frontend/src`），所以做一次两端同时得到：常驻刻度轨、
悬停预览卡、顶部入口打开的锚点列表、`Alt+↑/↓` 逐锚跳转，以及「加载更早的提问」把分页历史接进来。

## 设计与语义契约（两端、以及 549 TUI 共用）

### 锚点定义

一条锚点 = 一条**用户亲自发出的消息**，按会话顺序编号（1 起）。判定规则：

1. `msg.role === 'user'`，且 `msg.origin` 不在
   `{ "peer", "peer_status", "process", "heartbeat", "cron" }`（引擎常量见
   `pkg/state/message_parts.go` 的 `MessageOrigin*`；网页端 `ChatMessage.origin` 由
   `useChatStream.ts` 从 transcript 行原样带出）。
2. `msg.content` 去空白非空，或 `msg.attachments?.length > 0`；二者皆无的空消息不是锚点。
3. 排除只画成 notice/card 的行（peer 信、进程退出卡、slash 命令回复、`/btw` 答案）——
   它们本来就不走 `.u-wrap` / `.wv-user` 分支。
4. 中途 steer 与排队发出的用户消息在 transcript 里都是普通 `role: 'user'` 行（`origin` 为空），
   自然成为独立锚点。

### 每条锚点的派生字段

- `title`：`content` 的第一条非空行，空白折叠为单空格，最多 160 字符（超出加 `…`）。只有附件、
  没有文字时 `title` 为空串，UI 用 `chat.anchorsAttachments` 文案兜底。
- `prompt`：`content` 全文折叠空白后最多 400 字符（预览兜底用）。
- `reply`：该锚点之后、**下一条锚点之前**的 assistant 消息里，最后一条非空 `content`
  （`ChatMessage.content` 已单独保留正文；若为空再退回该消息 `blocks` 中 `kind === 'assistant'`
  的文本拼接）。转成纯文本摘录：去掉代码围栏行与语言标签、行内反引号、行首 `#`/`>`/列表符、
  `**`/`*` 强调符，`[text](url)` 取 `text`，空白折叠，最多 300 字符（超出加 `…`）。流式进行中
  还没有答复时 `reply` 为空串。
- `attachmentCount = msg.attachments?.length ?? 0`。
- `messageId = msg.id ?? ('row-' + msg.rowId)`；消息没有 id 时用 ordinal 做 key（见组件）。

### 当前锚点（高亮）与导航游标（548 与 549 共用同一条规则）

- **阅读线**：**滚动容器可视区域的纵向中点**。`activeIndex` = 最后一个「用户消息元素顶部 ≤
  阅读线」的锚点；若没有（滚到第一条锚点上方），取第 1 条；无锚点 -1。TUI（549）在 transcript
  绝对行坐标上算 `readingLine = firstRow + bodyHeight/2` 与同一条规则。
- **导航游标 `cursorIndex: number | null`**（默认 `null`）：为 null 时高亮锚点 = `activeIndex`；
  非 null 时高亮 = `cursorIndex`。`highlightedIndex = cursorIndex ?? activeIndex` 是
  `sa-tick--active`、列表打开时的初始 `selectedIndex` 与 `Alt+↑/↓` 的基准。
- 设游标：点击刻度、列表 `Enter`/点击行、`Alt+↑/↓` 成功移动都调用 `jumpTo(next)`，其中
  `cursorIndex = next`，同时记下 `cursorKey = anchors[next].key`。**因此即使滚动被夹在边界、或
  内容不足一屏根本没滚动，被跳到的锚点仍然高亮，`Alt+↑/↓` 也不会钉死在同一个目标上**（549 同样
  用 `vpAnchorCursor` 实现这一语义）。
- 清游标（高亮回到阅读线规则）：
  - 用户手势滚动——滚动容器上的 `wheel` / `touchmove`（passive）与非编辑焦点下的
    `PageUp/PageDown/Home/End/ArrowUp/ArrowDown/Space` keydown；
  - 点「回到最新」按钮——根容器上的捕获 `click` 命中
    `(e.target as Element | null)?.closest?.('.conversation-scroll-button')`（`ConversationScrollButton`
    的按钮类；`isAtBottom` 变真**不**清，否则跳到最后一条锚点被夹到底时会被误清——与 549 的
    `jumpToBottomLocked` 清 `vpAnchorCursor` 是同一条语义）；
  - `messages` 变化导致**被选锚点身份/下标漂移**：`watch(messages)` 在 `nextTick` 后若
    `anchors[cursorIndex]?.key !== cursorKey` 则清游标；**纯追加**（尾部新消息，同一下标上的 key
    不变）保留游标（549 按 `blockID` 同样保留）；
  - `ResizeObserver` 报告尺寸真的变化。
  - 程序化 `scrollTo`（`jumpTo` 自身和平滑滚动期间的 scroll 事件）不清游标。
- `Alt+↑/↓`：`next = highlightedIndex + delta`；越界（`<0` 或 `>= anchors.length`）不动；
  否则 `jumpTo(next)`。

### 视觉与交互规格

所有颜色只用现有 CSS 变量（`--forebrain-surface`、`--forebrain-divider`、`--forebrain-text`、
`--forebrain-text-2`、`--forebrain-muted-text`、`--forebrain-brand-1`、`--forebrain-brand-soft`、
`--forebrain-shadow-pop`），明暗主题自动跟随；不改主题表。动效尊重
`@media (prefers-reduced-motion: reduce)`（无过渡；跳转 `behavior: 'auto'`）。

1. **刻度轨（ZCode 截图 1）**
   - 在 `Conversation` 的 overlay 层内、会话面板左缘 `left: 2px`，宽 22px，纵向居中。
     `pointer-events` 分层写清：`.sa-layer` 根与 `.sa-rail` 轨道容器（刻度的间隙）为
     `pointer-events: none`（不挡正文选中与滚动与下方点击）；**可交互子元素一律
     `pointer-events: auto`**——`.sa-tick`、`.sa-preview`、`.sa-backdrop`、`.sa-list` 及其
     行/按钮（否则列表点不中、backdrop 关不掉）。
   - 锚点数 `< 2` 或面板高度 `< 120px` 时不画轨道；窗口宽度 `< 900px`（含 VS Code 窄侧栏）
     时 CSS 隐藏轨道，入口改由顶部按钮与快捷键承担。
   - 最多显示 `maxTicks = max(5, floor((paneHeight - 64) / 11))` 根刻度；超出时以当前锚点
     为中心取长度 `maxTicks` 的窗口（夹在 `[0, n-maxTicks]`），列表里仍能访问全部锚点。
   - 每根刻度是一个 `<button>`（`data-testid="sa-tick"`）：高 2px（非活动 1px）、宽
     `6 + min(12, ceil(title.length / 4))` px（活动/悬停加长到 20px）；颜色活动/悬停为
     `--forebrain-text`，其余 `--forebrain-muted-text`、透明度 0.55。按钮命中区高 11px、宽 22px，
     刻度线右对齐或左对齐都行，但同一轨道内必须一致；间距 9px。
     `aria-label = t('chat.anchorsTickAria', { n, total, title })`。
2. **悬停/聚焦预览卡（ZCode 截图 1）**
   - 悬停或键盘聚焦某根刻度时显示（`data-testid="sa-preview"`）：吸在刻度右侧 `left: 30px`，
     纵向对齐该刻度并夹在面板内 `[8, paneHeight - cardHeight - 8]`。鼠标离开且失焦即隐藏。
   - 内容：`title`（粗体，最多 2 行）、`reply || prompt`（`--forebrain-text-2`，最多 4 行）、
     元信息行 `t('chat.anchorsMeta', { n, total })`（有附件时追加 `t('chat.anchorsAttachments',
     { count })`）。宽度 280px，圆角 12px，`--forebrain-surface` 底、`--forebrain-divider` 边、
     `--forebrain-shadow-pop` 影、内边距 12px 14px。
3. **锚点列表浮层（WorkBuddy 截图 2）**
   - 顶栏按钮（web `data-testid="session-anchors-toggle"`，VS Code `data-testid="header-anchors"`）
     切换 `listOpen`。浮层 `data-testid="sa-list"` 在会话面板右上角（`top: 8px; right: 8px`），
     宽 `min(380px, calc(100% - 16px))`、最大高 `min(60vh, 520px)`、可滚动；列表外有一层
     覆盖会话面板的透明 backdrop（`pointerdown` 关闭）。
   - 头部一行：左 `t('chat.anchors')`，右 `highlighted+1/total`。若 `canLoadOlder` 为真，头部下方
     有 `data-testid="anchors-load-older"` 按钮（文案 `chat.anchorsLoadOlder`，`loadingOlder`
     时显示 `chat.anchorsOlderLoading` 并禁用，点击 emit `load-older`，**不关闭**列表）。
   - 每行一个 `<button role="option">`（`data-testid="sa-row"`）：单行省略的标题 +
     右侧刻度（CSS 画：`i === highlightedIndex || i === selectedIndex` 时宽 20px 高 2px 用
     `--forebrain-text`，否则宽 8px 高 1.5px 用 `--forebrain-muted-text`）。
     `selectedIndex` 行加粗；行文字透明度
     `opacity = max(0.35, 1 - 0.16 * abs(i - selectedIndex))`（刻度恒为 1）。
   - 打开时 `selectedIndex = highlightedIndex`（有游标取游标，不是阅读线 active），列表容器获得
     焦点并把选中行滚入可见；`↑/↓/Home/End`
     移动选中，`Enter`/`Space` 跳到该锚点并关闭，`Esc` 关闭；鼠标悬停行设为选中，点击跳转并关闭。
   - 聚焦/点击不夺走正在输入的 composer：仅当列表打开或焦点在列表/刻度上时处理这些键；
     全局 `Alt+↑/↓` 在 `input`/`textarea`/`contenteditable` 聚焦时不拦截（不劫持文本编辑），
     非编辑焦点下 `preventDefault()` 并跳到上/下一个锚点（越界不动）。
4. **跳转**
   - 滚动容器取 `useStickToBottomContext().scrollRef`（`SessionAnchors.vue` 挂在
     `Conversation` 的 `#overlay` slot 内，因此拿得到 context）。跳转前 `stopScroll()`；
     目标元素为
     `scrollRef.value.querySelectorAll('[data-session-anchor]')[index]`，把目标用户消息居中：
     `top = target.rect.top - scroll.el.rect.top + scroll.scrollTop - (scroll.clientHeight - target.rect.height)/2`，
     夹到 `[0, scroll.scrollHeight - scroll.clientHeight]`，用
     `scrollTo({ top, behavior: reduced ? 'auto' : 'smooth' })`。
   - 滚动事件（rAF 节流）、`messages` 变化（`nextTick` 后再测）、`ResizeObserver(scrollEl)`
     三处重算当前锚点；`getBoundingClientRect` 全 0（jsdom 未布局）时保持 0，不报错。

## Current state

### 两端共用同一套客户端

- `editors/vscode/webview/vite.config.ts` 的 alias 把 `@` 指向 `frontend/src`、
  `@repo/elements` 指向 `ai-elements-vue/packages/elements/src`；VS Code `App.vue` 用同一个
  `useChatStream({ sideQuestions: true })`，`ThreadView.vue` 是 web `ChatView` 的线程简化版。
  因此共享组件放在 `frontend/src/components/chat/` 下，两端直接 import。
- 共享的会话滚动元素来自 `@repo/elements/conversation`：`Conversation.vue` 渲染
  `StickToBottom`（`vue-stick-to-bottom`），其内部结构是外层相对定位容器 → 滚动 div
  (`scrollRef`) + `#overlay` slot；当前 `Conversation.vue:37` 只有 `<slot />`，需要把
  `overlay` 具名 slot 透传出去，`ConversationScrollButton` 就是靠 `useStickToBottomContext()`
  拿滚动上下文的现有范例（`ConversationScrollButton.vue:7`）。
- web 线程（`ChatView.vue:49-55`）与 VS Code 线程（`ThreadView.vue:5`）都在 `<Conversation>`
  里渲染消息；用户气泡分别是 web `.u-wrap`（`ChatView.vue:364`）与 VS Code `.wv-user`
  （`ThreadView.vue:160`）。两处都需要挂 `data-session-anchor` 供组件按 DOM 顺序取目标。
- 非 anchor 来源的常量（只读依据）：`pkg/state/message_parts.go:132-148`
  `MessageOriginHeartbeat/MessageOriginCron/MessageOriginPeer/MessageOriginPeerStatus/MessageOriginProcess`。
- web `ChatView.vue:1753-1756` 已从 `useChatStream` 解构 `loadMessages`、`loadOlderMessages`、
  `olderLoading`、`olderExhausted`；`useChatStream.ts:7762-7764` 导出三者，可用于
  「加载更早的提问」。VS Code `App.vue:457` 当前解构没有这三个名字，需要补。
- 顶部入口：web `ChatView.vue:1094` 通过 `setTopbar({ trailing: ... })` 把自己的按钮放进全局顶栏
  （参照 `subagent-drawer-toggle` / `peer-drawer-toggle` 的 `forebrain-chip-btn` 形状）；
  VS Code `App.vue:48-90` 的 `wv-h` 头有 `wv-icon-btn` 图标按钮（`header-new-chat` 等）。
- 文案：`frontend/src/locales/index.ts` 一个文件内两份字典（中文块、英文块）；
  `'chat.scrollToLatest'` 恰好在两块各出现一次（实测 1679 / 4437 行附近），新键插在它后面。
- 测试范例：
  - 纯逻辑/组件：`frontend/src/views/ChatView.test.ts`（mount + mock `useChatStream`）、
    `frontend/src/components/chat/ConversationScrollButton.test.ts`（用真实 `Conversation`
    驱动内部 scroll div，jsdom 里手工 `Object.defineProperty` `scrollHeight/clientHeight`
    并派发 `scroll` 事件——`SessionAnchors.test.ts` 直接照这个模式）。
  - VS Code：`editors/vscode/webview/src/components/ThreadView.test.ts`（`threadOf(...)` 夹具）、
    `editors/vscode/webview/src/App.test.ts`。
  - e2e：`frontend/e2e/rewind.spec.ts` 走真实 gateway + fake provider，
    `frontend/e2e/support.ts` 有 `signIn` / `seedProjectSession` / `expectAssistantReply` / `shot`；
    `FOREBRAIN_E2E_SPEC` 可只跑单个 spec。
  - 命令注意：`pnpm test -- <file>` 不会只跑单文件（仓库既有记录），必须用
    `pnpm exec vitest run <file>`。

## Commands you will need

| Purpose | Command | Expected on success |
|---|---|---|
| Web focused tests | `cd frontend && pnpm exec vitest run src/components/chat/sessionAnchors.test.ts src/components/chat/SessionAnchors.test.ts src/views/ChatView.test.ts` | exit 0，0 failed |
| Web typecheck | `cd frontend && pnpm typecheck` | exit 0，无输出错误 |
| VS Code webview tests | `cd editors/vscode/webview && pnpm exec vitest run src/components/ThreadView.test.ts src/App.test.ts` | exit 0，0 failed |
| VS Code webview typecheck/build | `cd editors/vscode/webview && pnpm typecheck && pnpm build` | exit 0 |
| Web e2e（单 spec） | `FOREBRAIN_E2E_SPEC=e2e/session-anchors.spec.ts scripts/acceptance/web_e2e.sh` | exit 0，spec passed |

注：`frontend/dist` 与 `editors/vscode/webview/dist` 都被 `.gitignore` 忽略，构建产物不进提交。

## 建议执行器工具包

- 改 `SessionAnchors.vue` 前可先读 `frontend/src/components/chat/ConversationScrollButton.test.ts`
  与 `ai-elements-vue/packages/elements/src/conversation/ConversationScrollButton.vue`，照同一套
  StickToBottom 上下文与 reduced-motion 语义写。
- 真实页面验收使用仓库自带的 `scripts/acceptance/web_e2e.sh`（不需要新建 run skill）。
- 视觉/交互自检可参考 `frontend/src/views/ChatView.vue` 与 `ThreadView.vue` 现有
  chip / icon-btn / popover 样式；不要引入新 UI 库或新颜色令牌。

## Scope

**In scope**（只允许改/建这些文件）：

- `ai-elements-vue/packages/elements/src/conversation/Conversation.vue`
- `frontend/src/components/chat/sessionAnchors.ts`（新建）
- `frontend/src/components/chat/sessionAnchors.test.ts`（新建）
- `frontend/src/components/chat/SessionAnchors.vue`（新建）
- `frontend/src/components/chat/SessionAnchors.test.ts`（新建）
- `frontend/src/views/ChatView.vue`
- `frontend/src/views/ChatView.test.ts`
- `frontend/src/locales/index.ts`（仅在 `'chat.scrollToLatest'` 后各插新键；**保留他人未提交改动**）
- `editors/vscode/webview/src/components/ThreadView.vue`
- `editors/vscode/webview/src/components/ThreadView.test.ts`
- `editors/vscode/webview/src/App.vue`
- `editors/vscode/webview/src/App.test.ts`
- `frontend/e2e/session-anchors.spec.ts`（新建）
- `plans/README.md`（仅本计划状态行）

**Out of scope**（即使看起来相关也不要改）：

- 任何 Go 文件、gateway API、`pkg/state`、`useChatStream.ts`（锚点纯前端从已有消息派生，不加接口）。
- TUI：由 `plans/549-session-anchors-tui.md` 负责。
- `frontend/src/components/chat/SessionHeartbeat*`、`PeerDrawer*`、`SubagentDrawer*` 等其它组件。
- 不改 `Conversation` 的现有 px 布局、不重排消息 DOM 结构（只加属性与 overlay slot 转发）。
- 不改 `frontend/src/composables/useChatStream.ts`（分页既有 `loadOlderMessages/olderExhausted/
  olderLoading` 已够用；VS Code 只补解构与传参）。

## Git workflow

- 分支：按仓库惯例 `advisor/548-session-anchors-web`（或派发 worktree 指定的名字）。
- 提交风格：Conventional Commits（例如 `feat(web): add session anchor rail and prompt list`），
  带 `Signed-off-by`（仓库近期提交均带）。不要 push、不要合并用户分支。
- 若被派发到隔离 worktree：在 `.worktrees/<name>` 内工作，不碰主树工作区。

## Steps

### Step 1: 创建纯逻辑模块 `sessionAnchors.ts` 与单测

新建 `frontend/src/components/chat/sessionAnchors.ts`，只 import
`type { ChatMessage } from '@/composables/useChatStream'`，导出：

```ts
export const NON_ANCHOR_ORIGINS = new Set(['peer', 'peer_status', 'process', 'heartbeat', 'cron'])

export interface SessionAnchor {
  ordinal: number        // 1-based
  key: string            // anchorKey(msg, ordinal)
  messageIndex: number
  title: string
  prompt: string
  reply: string
  attachmentCount: number
}

export function isAnchorMessage(msg: ChatMessage): boolean
export function sessionAnchorsOf(messages: ChatMessage[]): SessionAnchor[]
export function anchorKey(msg: ChatMessage, ordinal: number): string
export function collapseWhitespace(text: string): string
export function plainReplySnippet(text: string): string
export function activeAnchorIndex(anchorTops: number[], readingLine: number): number
```

实现要求：

- `isAnchorMessage` 严格按上方「设计与语义契约」的 1–2 条；`origin` 做 `String(...).trim()`。
- `anchorKey`：`msg.id` 非空 → 用它；否则 `typeof msg.rowId === 'number'` → `row-${msg.rowId}`
  （`rowId` 可为 `0`，不能用真值判断）；两者皆无 → `anchor-${ordinal}`（`ChatMessage.id`/`rowId`
  都是可选，见 `useChatStream.ts:79-84`）。
- `sessionAnchorsOf` 单次遍历：遇到 anchor 建条目；随后向后收集答复直到下一个 anchor，
  取最后一条 `role === 'assistant'` 且 `content.trim()` 非空的消息；空则拼接该消息 `blocks`
  中 `kind === 'assistant'` 的 `text`（`TimelineBlock` 的 assistant 分支）；`plainReplySnippet`
  处理后截到 300 字符（超出末尾加 `…`）。`title` 取第一非空行折叠空白截 160；`prompt` 折叠空白截 400。
- **性能（流式每 token 都会重算 `computed`）**：`messages.value` 在每个流式 delta 都被换新数组
  （`useChatStream.ts:5627-5631` `updateMessageById`，增量写入见 :5760/:5803/:6137/:6174），所以
  `computed` 逐 token 重跑。`plainReplySnippet` 的 markdown 净化含 4 个正则，只对新对象跑：模块级
  `const replySnippetCache = new WeakMap<ChatMessage, string>()`，`sessionAnchorsOf` 用
  `cachedReplySnippet(msg)`（命中直接返回；未命中才取文本 → `plainReplySnippet` → 存缓存）。
  流式更新用 `{...message, content, blocks}` 生成**新对象**，因此在流式的那一条 miss、其余历史
  全部命中；`title`/`prompt` 无正则，O(messages) 遍历可接受。不要用内容字符串当 key 建无界 Map。
- `plainReplySnippet` 按契约列出的 markdown 净化规则，纯函数、幂等。不要引入第三方 markdown 依赖。
- `activeAnchorIndex` 返回 `-1`（空数组）或最后一个 `top <= readingLine` 的下标，全大于时返回 0。

新建 `sessionAnchors.test.ts` 覆盖：

1. 普通用户消息、排队消息、steer 消息（`origin` 为空）都成为锚点；`peer`/`peer_status`/
   `process`/`heartbeat`/`cron` 与空内容无附件消息被排除；assistant/notice 不进入。
2. `title` 取首行、折叠空白、截断；只有附件时 title 为空；`attachmentCount` 正确。
3. `reply` 取该轮最后一条 assistant 答复，不会串到下一条锚点之后的答复；流式未答复时为空；
   markdown（围栏、标题、链接、强调、反引号）被净化；300 字截断加 `…`。
4. `activeAnchorIndex`：中点落在两条之间取前一条；滚动到第一条之上取 0；空返回 -1。
5. 前面 prepend 一页更早消息后 ordinal/key 重算且顺序正确。
6. `anchorKey`：有 `id` 用 id；无 id 有 `rowId: 0` 得 `row-0`；两者皆无的两条消息分别为
   `anchor-1`、`anchor-2`（不碰撞）。
7. 流式更新：同一消息对象重复调用结果稳定；把流式 assistant 换成新对象（新 content）后 `reply`
   跟着更新（缓存按对象身份失效）。

**Verify**: `cd frontend && pnpm exec vitest run src/components/chat/sessionAnchors.test.ts` →
exit 0，全部通过。

### Step 2: `Conversation.vue` 透传 `overlay` 具名 slot

把

```vue
<StickToBottom ... role="log">
  <slot />
</StickToBottom>
```

改成

```vue
<StickToBottom ... role="log">
  <slot />
  <template #overlay>
    <slot name="overlay" />
  </template>
</StickToBottom>
```

（`StickToBottom` 的 `overlay` slot 渲染在滚动 div 之外、外层相对定位容器之内，且
`useStickToBottomContext()` 在 overlay 内可用；`frontend/src/components/chat/ConversationScrollButton.test.ts`
与现有页面是回归守卫。）

**Verify**: `cd frontend && pnpm exec vitest run src/components/chat/ConversationScrollButton.test.ts` →
exit 0。

### Step 3: 创建 `SessionAnchors.vue`

新建 `frontend/src/components/chat/SessionAnchors.vue`，`<script setup lang="ts">`，props/emits：

```ts
const props = withDefaults(defineProps<{
  messages: ChatMessage[]
  listOpen?: boolean
  canLoadOlder?: boolean
  loadingOlder?: boolean
}>(), { listOpen: false, canLoadOlder: false, loadingOlder: false })
const emit = defineEmits<{
  (e: 'update:listOpen', value: boolean): void
  (e: 'load-older'): void
}>()
```

从 `useStickToBottomContext()` 取 `scrollRef`、`stopScroll`；`useI18n()` 取 `t`。
按上方「设计与语义契约」的 1–4 条及「当前锚点（高亮）与导航游标」实现：

- `anchors = computed(() => sessionAnchorsOf(props.messages))`；`messageKey` 优先 `anchor.key`，
  否则 index（Vue `:key`）。
- 状态：`activeIndex`（阅读线规则，唯一由滚动位置推导）、`cursorIndex = ref<number | null>(null)`、
  `highlightedIndex = computed(() => cursorIndex.value ?? activeIndex.value)`。刻度
  `sa-tick--active`、列表打开时初始 `selectedIndex` 与 `Alt+↑/↓` 的基准全部用 `highlightedIndex`。
- `jumpTo(index)`：`cursorIndex.value = index`、`cursorKey.value = anchors.value[index]?.key ?? null`；
  `stopScroll()`；滚动/居中计算同契约 4；`scrollTo(...)`。`choose(index)` = `jumpTo(index)` +
  emit `update:listOpen false`。列表点击行、`Enter`/`Space`、刻度点击、`Alt+↑/↓` 成功移动都经
  `jumpTo`。
- 清游标 `clearCursor()`（`cursorIndex.value = null; cursorKey.value = null`）：
  - `onMounted` 在滚动容器上挂 passive `wheel`、`touchmove`；
  - 非编辑焦点下 `keydown` 里 `PageUp/PageDown/Home/End/ArrowUp/ArrowDown/Space`（编辑焦点判定
    见下）；
  - 根容器上的捕获 `click`：`const rootEl = scrollEl.closest('[role="log"]') ?? scrollEl.parentElement`，
    `rootEl.addEventListener('click', onRootClick, true)`，`onRootClick` 里
    `if ((e.target as Element | null)?.closest?.('.conversation-scroll-button')) clearCursor()`
    （「回到最新」按钮的类名，见 `ConversationScrollButton.vue`；不要用 `isAtBottom` 监听，跳到最后
    一条锚点被夹到底时也会到最底）；
  - `watch(() => props.messages, async () => { await nextTick(); updateActive(); if (cursorIndex.value != null && (anchors.value[cursorIndex.value]?.key ?? null) !== cursorKey.value) clearCursor() })`
    ——被选锚点 key/下标变了（prepend 或替换）才清，纯追加保留；
  - `ResizeObserver` 回调里仅当 `clientHeight/clientWidth` 真的变化时。
  全部在 `onUnmounted` 移除。程序化 `scrollTo` 触发的 `scroll` 事件**不**清游标。
- DOM 目标：`scrollRef.value?.querySelectorAll<HTMLElement>('[data-session-anchor]')`，**按下标**
  与 `anchors` 对应（不靠 id 查询，避免 prepend 历史后 key 漂移）。测量/滚动/键盘完全按契约。
- `paneHeight`/`paneWidth` 用 `ResizeObserver` 或每次 `updateActive` 时读 scroll 容器 client 尺寸
  （jsdom 下缺失的 `ResizeObserver` 要像 `ConversationScrollButton.test.ts` 那样兜底，生产代码
  可写 `typeof ResizeObserver !== 'undefined' && ...`）。
- 模板结构（类名/测试钩子固定，样式细节按契约）：
  - `<div class="sa-layer">` 根（`position:absolute; inset:0; pointer-events:none;`）
  - 刻度轨 `<div v-if="anchors.length >= 2 && paneHeight >= 120" class="sa-rail" data-testid="sa-rail">`
    （轨道容器 `pointer-events:none`，刻度按钮 `pointer-events:auto`）内含 `v-for` 的
    `<button class="sa-tick" data-testid="sa-tick" :class="{ 'sa-tick--active': i === highlightedIndex, 'sa-tick--hover': hoverIndex === i }" ...>`
  - 预览卡 `<div v-if="hoverIndex >= 0 && anchors[hoverIndex]" class="sa-preview" data-testid="sa-preview">`
    标题、答复摘录（`reply || prompt`）、meta 行（`pointer-events:auto`）。
  - 列表 backdrop `<div v-if="listOpen" class="sa-backdrop" @pointerdown="emit('update:listOpen', false)" />`
    （`pointer-events:auto`）
  - 列表 `<div v-if="listOpen" ref="listEl" class="sa-list" data-testid="sa-list" role="listbox" :aria-label="t('chat.anchorsListAria')" tabindex="-1" @keydown="onListKeydown">`
    （`pointer-events:auto`）含 header、可选 load-older 按钮、行按钮（`data-testid="sa-row"`，
    `role="option"`，`:aria-selected="i === selectedIndex"`，行内标题与右侧刻度 `span.sa-row-tick`）。
  - 列表 `@keydown`：`ArrowUp/ArrowDown/Home/End` 移动 `selectedIndex` 并
    `rowEl.scrollIntoView({ block: 'nearest' })`；`Enter`/`Space` 调 `choose(selectedIndex)`；
    `Escape` 关闭；全部 `preventDefault()`/`stopPropagation()`。
  - `watch(() => props.listOpen, (open) => { if (open) { selectedIndex.value = highlightedIndex.value; nextTick(() => listEl.value?.focus()) } })`
  - 全局 `keydown`（`onMounted` 注册、`onUnmounted` 移除）：非编辑焦点、非列表打开时处理
    `Alt+ArrowUp/ArrowDown`（`highlightedIndex ± 1`，越界不动，否则 `jumpTo`）；编辑焦点判定
    `target instanceof HTMLElement && (tagName === 'INPUT' || tagName === 'TEXTAREA' || isContentEditable)`。
  - `defineExpose({ jumpTo })`。
- 样式写 `<style scoped>`：使用上方令牌；`@media (max-width: 899px) { .sa-rail { display: none; } }`；
  隐藏/显示动效在 `prefers-reduced-motion: reduce` 下清零；不要用全局标签选择器。
- 性能：`updateActive` 用 rAF 合并（同一帧多次滚动只测一次）；`mounted` 后才挂监听；
  `watch(() => props.messages, ...)` 只重算派生锚点与位置，不重建组件。

**Verify**: `cd frontend && pnpm typecheck` → exit 0（此时尚无组件测试也可先过类型）。

### Step 4: `SessionAnchors.test.ts` 组件测试

新建 `frontend/src/components/chat/SessionAnchors.test.ts`，照
`ConversationScrollButton.test.ts` 的模式用真实 `Conversation` + `SessionAnchors` 挂载，
在 jsdom 里手工给 scroll 容器/消息元素 `Object.defineProperty` `getBoundingClientRect`、
`clientHeight`、`scrollHeight`、`scrollTo`（mock spy 记录调用），派发 `scroll` 事件。覆盖：

1. 两个以上锚点才显示刻度轨；刻度数量/窗口上限（40 个锚点、高度 300 时只画 `maxTicks` 根且
   以 highlighted 为中心）；`aria-label` 文案正确。
2. 滚动事件把中点之前的最后一条锚点设为 active（`sa-tick--active` 正确）；`cursorIndex` 为
   null 时高亮随阅读线走。
3. 悬停刻度显示预览卡（标题 + `reply` 摘录 + meta）；mouseleave 隐藏；键盘 focus/blur 同样生效；
   `reply` 为空时显示 `prompt`。
4. 点击刻度调用 `stopScroll` 并用居中 top 调 `scrollTo`（reduced-motion 桩返回 true 时
   `behavior === 'auto'`，否则 `'smooth'`）。
5. `Alt+ArrowDown/Up` 在非编辑焦点下跳相邻锚点；在 `<textarea>` 目标上不拦截、不调用 `scrollTo`。
6. 列表：`listOpen` 打开后选中 highlighted 行、行勾选/刻度类名/淡出 opacity；`ArrowDown` 移动
   选中、`Enter` 跳转并 emit `update:listOpen false`；`Escape` 关闭；点行跳转；backdrop 点击关闭。
7. `canLoadOlder` 显示 `anchors-load-older`，点击 emit `load-older` 且保持打开；
   `loadingOlder` 时按钮禁用并显示 loading 文案。
8. 消息变化（append 一条用户消息）后锚点数增加、位置重算；prepend 更早消息后仍按 DOM 顺序对应。
9. **导航游标（防「跳了但不高亮/卡住」）**：
   - 内容不足一屏（`scrollHeight <= clientHeight`，`scrollTo` 桩不改变滚动位置）：点击第 3 根
     刻度后第 3 根仍是 `sa-tick--active`；`Alt+ArrowUp` 使第 2 根成为 active 并调用 `scrollTo`
     （不卡在第 3 根）；再向上到第 1 根后继续 `Alt+ArrowUp` 不再调用 `scrollTo`。
   - 程序化滚动（派发 `scroll` 事件但无 wheel/touch/keydown）不清 `cursorIndex`。
   - 在滚动容器上派发 `wheel` / `touchmove`、或非编辑焦点 `keydown` PageDown、或 ResizeObserver
     回调报告尺寸变化、或点击根容器内的 `.conversation-scroll-button`（「回到最新」按钮）→
     游标清空，高亮回到阅读线 active。
   - `messages` 变化：**append** 新消息（被选锚点在同一下标的 `anchor.key` 不变）→ 游标保留、
     高亮仍在被选锚点上；**prepend** 更早消息（同一下标的 key 变了）或整批替换 → 游标清空。
   - 列表打开时 `selectedIndex` 取 highlighted（有游标时是游标，不是阅读线 active）。

**Verify**: `cd frontend && pnpm exec vitest run src/components/chat/SessionAnchors.test.ts` →
exit 0，全部通过。

### Step 5: 接入 web（`ChatView.vue`、locale、`ChatView.test.ts`）

1. `frontend/src/locales/index.ts` 在中英文两块 `'chat.scrollToLatest'` 行后分别插入，键值逐字：

   ```ts
   'chat.anchors': '会话锚点',
   'chat.anchorsListAria': '会话锚点列表',
   'chat.anchorsTickAria': '第 {n} 条提问，共 {total} 条：{title}',
   'chat.anchorsMeta': '第 {n} 条，共 {total} 条',
   'chat.anchorsAttachments': '{count} 个附件',
   'chat.anchorsLoadOlder': '加载更早的提问',
   'chat.anchorsOlderLoading': '正在加载更早的提问…',
   ```

   英文块对应：

   ```ts
   'chat.anchors': 'Session anchors',
   'chat.anchorsListAria': 'Session anchor list',
   'chat.anchorsTickAria': 'Prompt {n} of {total}: {title}',
   'chat.anchorsMeta': 'Prompt {n} of {total}',
   'chat.anchorsAttachments': '{count} attachments',
   'chat.anchorsLoadOlder': 'Load earlier prompts',
   'chat.anchorsOlderLoading': 'Loading earlier prompts…',
   ```

   只插这 7 行，保留文件里其它未提交改动。

2. `frontend/src/views/ChatView.vue`：
   - import `SessionAnchors`、`isAnchorMessage` / `sessionAnchorsOf`（来自
     `@/components/chat/sessionAnchors`），从 `lucide-vue-next` 补 import `ListTree`。
   - 解构已有 `loadOlderMessages/olderLoading/olderExhausted`（已在 1753-1756）。
   - `const anchorsOpen = ref(false)`；`const anchorCount = computed(() => sessionAnchorsOf(messages.value).length)`；
     `const sessionAnchorsRef = ref<InstanceType<typeof SessionAnchors> | null>(null)`。
   - `.u-wrap` 元素（line 364）加
     `:data-session-anchor="isAnchorMessage(msg) ? '' : undefined"`。
   - 在 `<Conversation>` 内 `<ConversationScrollButton ... />` 之后加：

     ```vue
     <template #overlay>
       <SessionAnchors
         ref="sessionAnchorsRef"
         v-model:list-open="anchorsOpen"
         :messages="messages"
         :can-load-older="!!sessionId && !olderExhausted"
         :loading-older="olderLoading"
         @load-older="loadOlderMessages"
       />
     </template>
     ```

   - `setTopbar({ trailing: ... })` 的数组里、heartbeat 项之前加入按钮（与
     `subagent-drawer-toggle` 同形状）：仅在 `sessionId && !isFreshChat && !batchReadonly && anchorCount > 0`
     时渲染；`data-testid="session-anchors-toggle"`、`aria-haspopup="listbox"`、
     `:aria-expanded` 绑 `anchorsOpen`、`onClick: () => { anchorsOpen.value = !anchorsOpen.value }`；
     内容 `ListTree` 图标 + `t('chat.anchors')` + `forebrain-chip-count`（`anchorCount`）。

3. `ChatView.test.ts` 增加用例（参照 `ChatView fills the shell top bar` 那组与现有 mock 消息）：
   有锚点时顶栏出现 `session-anchors-toggle`，点击切换 `anchorsOpen`（`aria-expanded` 翻转）；
   无锚点或新对话不出现；`.u-wrap` 上 `data-session-anchor` 只标在普通用户消息上
   （带 `origin: 'heartbeat'` 的用户消息不标）。如果该测试文件的夹具替换了子组件（像
   `ConversationScrollButton: true` 那样），把 `SessionAnchors` 也按同方式处理，避免把
   StickToBottom 的布局假设带进 ChatView 测试。

**Verify**: `cd frontend && pnpm exec vitest run src/components/chat/sessionAnchors.test.ts src/components/chat/SessionAnchors.test.ts src/views/ChatView.test.ts && pnpm typecheck` →
exit 0。

### Step 6: 接入 VS Code webview（`ThreadView.vue`、`App.vue` 与测试）

1. `ThreadView.vue`：
   - props 增加 `listOpen?: boolean`、`canLoadOlder?: boolean`、`loadingOlder?: boolean`；
     emits 增加 `(e: 'update:listOpen', value: boolean): void` 与 `(e: 'load-older'): void`。
   - import `SessionAnchors`、`isAnchorMessage`。
   - `.wv-user`（line 160）加 `:data-session-anchor="isAnchorMessage(msg) ? '' : undefined"`。
   - `<Conversation>` 内 `<ConversationScrollButton>` 之后加 `#overlay` slot 挂 `SessionAnchors`
     （传 `:messages="messages"`、`:list-open="listOpen"`、`:can-load-older="canLoadOlder"`、
     `:loading-older="loadingOlder"`，转发 `@update:list-open` 与 `@load-older`）。
   - scoped CSS 增加：
     `@media (min-width: 900px) { .wv-thread-col { padding-left: 34px; } }`，给宽面板时左侧轨道留位
     （`<900px` 轨道由 `SessionAnchors.vue` 的媒体查询隐藏，沿用原 padding）。

2. `App.vue`：
   - 从 `stream` 解构补 `loadOlderMessages, olderLoading, olderExhausted`（line 457 那组）。
   - import `SessionAnchors` 不需要（由 ThreadView 渲染）；import `ListTree`（lucide）与
     `sessionAnchorsOf`；`const anchorsOpen = ref(false)`、
     `const anchorCount = computed(() => sessionAnchorsOf(messages.value).length)`。
   - 在 `wv-h` 头 `<template v-if="!isFreshChat">` 内（`header-new-chat` 按钮之前）加：

     ```vue
     <button
       v-if="anchorCount > 0"
       type="button"
       class="wv-icon-btn"
       :aria-label="t('chat.anchors')"
       :title="t('chat.anchors')"
       :aria-expanded="String(anchorsOpen)"
       aria-haspopup="listbox"
       data-testid="header-anchors"
       @click="anchorsOpen = !anchorsOpen"
     ><ListTree class="size-3.5" aria-hidden="true" /></button>
     ```

   - `ThreadView` 标签补 `:list-open="anchorsOpen" @update:list-open="anchorsOpen = $event"`、
     `:can-load-older="!!sessionId && !olderExhausted"`、`:loading-older="olderLoading"`、
     `@load-older="loadOlderMessages"`。

3. 测试：
   - `ThreadView.test.ts`：普通用户消息带 `data-session-anchor`，`origin: 'heartbeat'` /
     `peer` 的消息不带；`SessionAnchors` 收到的 props 正确（可 stub 成透传组件断言）。
   - `App.test.ts`：**该文件不 mock `useChatStream`**——它用 `fakeHost` + `routes` 驱动真实的
     `useChatStream` 与 axios 层（`routes` 按 `prefix` 长度降序匹配 `path.startsWith`，见
     beforeEach :105-112）。照既有会话用例写一条接线用例（`mountApp()` → `settle()` →
     `transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })` → `settle()`）：

     ```ts
     routes.length = 0
     routes.push(
       // 长前缀吃下「更早一页」的请求：joinPath 按对象键序拼出 ?limit=200&before=5。
       { prefix: '/api/chat/sessions/s-9/messages?limit=200&before=',
         body: [{ row_id: 1, role: 'user', content: '更早的提问' }] },
       // 初始页：wire 形是 row_id，axios 拦截器 camelCases 成 rowId。
       { prefix: '/api/chat/sessions/s-9/messages',
         body: [{ row_id: 5, role: 'user', content: '第一条提问' },
                { row_id: 6, role: 'assistant', content: '第一条答复' }] },
       // loadMessages 先读会话事件流与旧版子代理历史；缺 events 路由会被前缀
       // '/api/chat/sessions/s-9' 误答成会话对象，page.schemaVersion 为 undefined，
       // isSupportedForebrainRunEventSchema(NaN) 抛错 → messages 为空、入口不出现。
       { prefix: '/api/chat/sessions/s-9/events',
         body: { schema_version: 1, events: [], high_water: 0, next_cursor: 0, has_more: false } },
       { prefix: '/api/chat/sessions/s-9/subagent-history',
         body: { session_id: 's-9', records: [] } },
       { prefix: '/api/chat/sessions/s-9',
         body: { id: 's-9', title: '面板', project: { id: 'p-1', name: 'repo', root: '/ws/repo' } } },
       { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
       { prefix: '/api/v1/projects', body: { records: [] } },
       { prefix: '/api/chat/model', body: { records: [], status: [] } },
     )
     const wrapper = mountApp()
     await settle()
     transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
     await settle()
     expect(wrapper.find('[data-testid="header-anchors"]').exists()).toBe(true)
     await wrapper.get('[data-testid="header-anchors"]').trigger('click')
     await settle()
     expect(wrapper.findAll('[data-testid="sa-row"]')).toHaveLength(1)
     await wrapper.get('[data-testid="anchors-load-older"]').trigger('click')
     await settle()
     const older = fakeHost.posted.filter((f) =>
       String(f.params?.method ?? '') === 'GET'
       && String(f.params?.path ?? '') === '/api/chat/sessions/s-9/messages?limit=200&before=5')
     expect(older, 'load-older asks for the page above row 5').toHaveLength(1)
     expect(wrapper.findAll('[data-testid="sa-row"]')).toHaveLength(2)
     expect(wrapper.find('[data-testid="sa-list"]').exists(), 'load-older 不关列表').toBe(true)
     ```

     `row_id: 5` 让 `oldestLoadedRowId = 5`——`loadOlderMessages` 在 `oldestLoadedRowId <= 0`
     时直接返回 0 不发请求，所以初始页必须带 `row_id`。同文件再断言无锚点时不出现入口：
     默认路由 `body: []` 下 `openSession` 后 `[data-testid="header-anchors"]` 不存在；
     新对话（未 openSession）也不存在（与 `header-new-chat` 同组断言）。

**Verify**: `cd editors/vscode/webview && pnpm exec vitest run src/components/ThreadView.test.ts src/App.test.ts && pnpm typecheck && pnpm build` →
exit 0。

### Step 7: 真页面 e2e

新建 `frontend/e2e/session-anchors.spec.ts`，照 `rewind.spec.ts` 的骨架（`signIn`、
`seedProjectSession(page, 'chat-anchors')`、`page.goto('/?session=...')`）写一条用例。
**夹具必须让会话内容明显超出一屏**（每轮提问都带长尾巴，如 `'锚点填充 '.repeat(90)`），
否则 `scrollTo` 会被夹在边界、阅读线与跳转的断言都不成立：

```ts
test('the session anchor rail previews, jumps and lists a long conversation', async ({ page }) => {
  test.info().setTimeout(180_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)
  const session = await seedProjectSession(page, 'chat-anchors')
  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await page.waitForSelector('textarea')

  // 4 条长提问：每条正文折成十余行，整段会话必然超出一屏（跳转有可滚空间）。
  const prompts = [1, 2, 3, 4].map((i) => `第${i}条 锚点 提问 ` + '锚点填充 '.repeat(90))
  for (let i = 0; i < prompts.length; i += 1) {
    await page.fill('textarea', prompts[i])
    await page.press('textarea', 'Enter')
    // expectAssistantReply 只看 body 文本有无 E2E_REPLY_OK，第二轮起会被第一轮的答复直接
    // 满足；每轮必须等「第 n 条 assistant + 第 n 条 worked line」都落地再发下一条。
    await page.waitForFunction(
      (n) =>
        document.querySelectorAll('[role=log] .is-assistant').length >= n
        && document.querySelectorAll('[data-testid="run-worked-line"]').length >= n,
      i + 1,
      { timeout: 60_000 },
    )
  }

  await expect(page.locator('.u-wrap[data-session-anchor]')).toHaveCount(4)
  await expect(page.locator('[data-testid="sa-rail"]')).toBeVisible()
  const ticks = page.locator('[data-testid="sa-tick"]')
  await expect(ticks).toHaveCount(4)
  const toggle = page.locator('[data-testid="session-anchors-toggle"]')
  await expect(toggle).toBeVisible()
  await expect(toggle).toContainText('会话锚点')

  // 悬停第一根刻度：预览卡含首条提问首行 + 该轮答复摘录。
  await ticks.first().hover()
  const preview = page.locator('[data-testid="sa-preview"]')
  await expect(preview).toBeVisible()
  await expect(preview).toContainText('第1条 锚点 提问')
  if (process.env.E2E_REAL_LLM === '1') {
    await expect(preview).not.toHaveText('')
  } else {
    await expect(preview).toContainText('E2E_REPLY_OK')
  }

  // 可视区以 .sa-layer 的 boundingBox 为准（inset:0 铺满 Conversation 面板）。
  // 点第三根刻度：第三条提问滚到面板中部（上下各有一整轮长内容，能真正居中），
  // 第三根刻度成为 current（导航游标）。
  await ticks.nth(2).click()
  await expect(ticks.nth(2)).toHaveClass(/sa-tick--active/)
  await expect.poll(async () => {
    const box = await page.locator('.u-wrap[data-session-anchor]').nth(2).boundingBox()
    const layer = await page.locator('.sa-layer').boundingBox()
    if (!box || !layer) return 9999
    return Math.abs((box.y + box.height / 2) - (layer.y + layer.height / 2))
  }, { timeout: 10_000 }).toBeLessThan(80)

  // 焦点在刻度 button 上（非编辑焦点）：Alt+↓/↑ 以游标为基准逐锚步进，到头不再移动。
  await page.keyboard.press('Alt+ArrowDown')
  await expect(ticks.nth(3)).toHaveClass(/sa-tick--active/)
  await page.keyboard.press('Alt+ArrowDown')
  await expect(ticks.nth(3)).toHaveClass(/sa-tick--active/)
  await page.keyboard.press('Alt+ArrowUp')
  await expect(ticks.nth(2)).toHaveClass(/sa-tick--active/)

  // 列表：打开时选中游标所在行（第 3 条），Esc 关闭；重开后 Home+Enter 跳第一条并关闭。
  await toggle.click()
  const list = page.locator('[data-testid="sa-list"]')
  await expect(list).toBeVisible()
  const rows = page.locator('[data-testid="sa-row"]')
  await expect(rows).toHaveCount(4)
  await expect(rows.nth(2)).toHaveAttribute('aria-selected', 'true')
  await expect(list).toContainText('3/4')
  await page.keyboard.press('Escape')
  await expect(list).toHaveCount(0)

  await toggle.click()
  await expect(rows).toHaveCount(4)
  await page.keyboard.press('Home')
  await expect(rows.nth(0)).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('Enter')
  await expect(list).toHaveCount(0)
  await expect(ticks.first()).toHaveClass(/sa-tick--active/)
  // 第一条锚点跳到顶（滚动被夹到 0）：第一条提问完整落在可视区内。
  await expect.poll(async () => {
    const box = await page.locator('.u-wrap[data-session-anchor]').first().boundingBox()
    const layer = await page.locator('.sa-layer').boundingBox()
    if (!box || !layer) return false
    return box.y >= layer.y && box.y + box.height <= layer.y + layer.height
  }, { timeout: 10_000 }).toBe(true)
  await shot(page, 'p548-session-anchors')
})
```

**Verify**: `FOREBRAIN_E2E_SPEC=e2e/session-anchors.spec.ts scripts/acceptance/web_e2e.sh` →
exit 0，spec 通过（本机没有 Chrome 时按脚本注释改用 `E2E_BROWSER_CHANNEL=chromium`，并在报告里写明）。

## Test plan

- 纯逻辑：`sessionAnchors.test.ts` 覆盖过滤、标题/摘录派生、markdown 净化、截断、active 选择、
  历史 prepend。结构范例：同目录的纯函数测试（`frontend/src/lib/*.test.ts`），不 mount 组件。
- 组件：`SessionAnchors.test.ts` 按 `ConversationScrollButton.test.ts` 的真实 `Conversation`
  + jsdom 几何桩；覆盖 rail/预览/列表/跳转/键盘/load-older/导航游标全部交互（Step 4 的 9 组）。
- 两端接线：`ChatView.test.ts`、`ThreadView.test.ts`、`App.test.ts`。
- 真页面：`frontend/e2e/session-anchors.spec.ts` 通过 `scripts/acceptance/web_e2e.sh` 的单 spec 入口。
- 回归：`ConversationScrollButton.test.ts` 仍通过（slot 转发没有破坏 StickToBottom）。
- 所有改动仅前端 TS/Vue/e2e；不跑 Go 测试（除非派发要求全量门禁）。

## Done criteria

全部成立才算完成：

- [ ] Step 1–7 每条 `Verify` 命令 exit 0，输出全部测试通过。
- [ ] `cd frontend && pnpm typecheck` exit 0；`cd editors/vscode/webview && pnpm typecheck && pnpm build` exit 0。
- [ ] `grep -c "data-testid=\"sa-tick\"" frontend/src/components/chat/SessionAnchors.vue` ≥ 1；
      `grep -c "data-session-anchor" frontend/src/views/ChatView.vue` = 1；
      `grep -c "data-session-anchor" editors/vscode/webview/src/components/ThreadView.vue` = 1；
      `grep -c "session-anchors-toggle" frontend/src/views/ChatView.vue` = 1；
      `grep -c "header-anchors" editors/vscode/webview/src/App.vue` = 1。
- [ ] `grep -c "chat.anchors" frontend/src/locales/index.ts` ≥ 14（中英各 7 个键）。
- [ ] `git status --porcelain` 只含 Scope 列出的文件（`plans/README.md` 为索引行）；
      `frontend/src/composables/useChatStream.ts` 无改动。
- [ ] 新 e2e spec 在 `FOREBRAIN_E2E_SPEC=e2e/session-anchors.spec.ts scripts/acceptance/web_e2e.sh`
      下通过（环境缺浏览器则记录为环境阻塞，不伪造通过）。
- [ ] `plans/README.md` 的 548 行更新为 DONE/IN PROGRESS 实际状态。

## STOP conditions

- 任一内容锚与本节记录不符（例如他人改了 `ChatView.vue` 的结构、`Conversation.vue` 已有
  overlay slot、`useChatStream` 的 `loadOlderMessages` 被改名）。
- 工作区出现对 in-scope 文件的他人未提交改动且与计划冲突：停下询问，不要覆盖。
- `StickToBottom` 的 overlay slot 在真实浏览器里不接收 `useStickToBottomContext`（组件 mount
  报 provider 缺失）——停下来报告，不要改用全局 DOM 查询绕过 context。
- 发现必须改 `useChatStream.ts` 或 gateway 才能让锚点覆盖已加载历史之外的消息：停，先报告。
- e2e 因本机环境（Chrome/sqlite3/端口）失败时，区分环境失败与实现失败；实现失败连续两次
  修不好就停，不要删断言迁就。
- 任何一步 Verify 失败两次（排除可复现环境因素）仍不通过。

## Maintenance notes

- **锚点语义只有一处实现**：`sessionAnchors.ts`。TUI（549）按同一份契约在 Go 里实现自己的
  版本；以后若加新 origin（`pkg/state/message_parts.go`），两处 `NON_ANCHOR_ORIGINS` 要同步。
- **不新增接口**：锚点从已加载消息派生，所以「加载更早的提问」只在用户点击时调用已有
  `loadOlderMessages`，一次一页；未加载更早历史前轨道不包含更早的锚点，这是有意取舍。
  若以后要打开会话就自动加载全部历史，应在 `useChatStream` 做有上限的加载，而不是在这里循环。
- **DOM 约定**：`data-session-anchor` 只挂在 anchor 用户气泡上，组件按
  `querySelectorAll` 顺序与派生锚点一一对应——将来若给消息加包装元素或调整渲染分支，
  必须保持「每个 anchor 恰好一个标记、顺序一致」。
- **评审重点**：`SessionAnchors.vue` 的 scroll 监听清理（unmount 后不写 ref、不报 rAF）、
  列表键盘事件不与全局 `Alt+↑/↓` 双重触发、preview 定位夹取、reduced-motion 分支、
  VS Code 窄侧栏（<900px）隐藏轨道但顶栏按钮仍可用、`ChatView.vue` 的 topbar 工厂闭包能
  响应 `anchorsOpen/anchorCount` 变化。
- **明确推迟**：锚点搜索/过滤、在列表中显示时间戳、侧边缩略时间轴（把锚点按真实位置画在
  scrollbar 上）；以及 TUI 端（549）。

## Review notes

- **Round 1（独立冷读，subagent `plan`，2026-12-20）**：判 **REVISE**，12 条发现（F1–F12，两份
  计划合并评审）。548 的发现与处理：
  - **F8（HIGH）** 跳转夹取/内容不足一屏时滚动到不了阅读线另一侧，被点的锚点不高亮、`Alt+↑/↓`
    钉死在同一条，e2e 的 3 条短提问夹具也可能不超一屏 → 契约加「当前锚点（高亮）与导航游标」
    （`cursorIndex`：高亮 = 游标 ?? 阅读线；`jumpTo` 设游标；清零点 = wheel/touchmove/导航键/
    messages 变化/ResizeObserver 真实尺寸变化；程序化滚动不清）；Step 3 状态与模板改用
    `highlightedIndex`；Step 4 新增第 9 组游标测试；Step 7 e2e 改用 4 条长提问（`'锚点填充 '
    .repeat(90)`）保证超出一屏，逐轮用 `waitForFunction` 等第 n 条答复落地，`Alt+↓/↑` 钉在
    游标上（点第 3 根刻度 → `Alt+↓` → 越界不动 → `Alt+↑`），列表断言 `aria-selected` 取
    高亮项。与 549 的 `vpAnchorCursor` 是同一规则的两份实现。**closure 复审（Round 1
    closure）** 指出两处与 549 不一致：①原稿「`messages` 任何变化都清游标」而 549 追加时保留 →
    改为身份规则（记 `cursorKey`，append 保留、prepend/替换清）；②原稿程序化滚动一律不清，而
    549 的 `jumpToBottomLocked` 清 → 548 加根容器捕获 `click` 命中
    `.conversation-scroll-button` 清游标（不用 `isAtBottom`，避免跳到最后一条被夹到底时误清）；
    契约、Step 3、Step 4 第 9 组同步。
  - **F9（MED）** 流式每 token `messages.value` 换新数组导致 `computed` 重跑，摘录净化 4 个正则
    全量重算 → `sessionAnchorsOf` 用模块级 `WeakMap<ChatMessage, string>` 缓存摘录
    （`cachedReplySnippet`），流式只对新的那条 miss；`title`/`prompt` 无正则、线性遍历可接受；
    Step 1 新增第 7 组测试（对象身份不变命中缓存、换成新对象后更新）。
  - **F10（LOW）** `msg.id ?? 'row-' + msg.rowId ?? 'anchor-' + ordinal` 的 `??` 是死代码且
    `rowId` 可为 0 → 抽出 `anchorKey(msg, ordinal)`（`id` → `row-${rowId}`（含 0）→
    `anchor-${ordinal}`），Step 1 加第 6 组测试。
  - **F11（LOW）** Step 6.3 让人「按现有 mock `useChatStream` 的方式补导出」，但
    `App.test.ts` 没有该 mock（它用 `fakeHost` + `routes` 驱动真实 composable）→ Step 6.3 改写
    为可粘贴的用例：push 带 `?limit=200&before=` 长前缀与 `row_id: 5` 初始页的两条 route，
    click `header-anchors` → `anchors-load-older`，断言发出
    `GET /api/chat/sessions/s-9/messages?limit=200&before=5`、列表不关闭、行数 1→2；并补
    无锚点/新对话不出现入口的断言。说明 `oldestLoadedRowId <= 0` 时不发请求的原因。
    **closure 复审** 指出原配方缺 `/api/chat/sessions/s-9/events`（`loadMessages` 先读会话事件流，
    缺路由会被前缀 `/api/chat/sessions/s-9` 误答成会话对象、`schemaVersion` 为 undefined 使加载
    抛错、`messages` 为空、入口不出现）与 `/api/chat/sessions/s-9/subagent-history` → 两条 route
    已补进配方（长前缀优先，`schema_version: 1` 空事件页 + `{ session_id, records: [] }`）。
  - **F12（LOW）** §1 的 `pointer-events` 一句与模板（backdrop/list/rows 都在 `.sa-layer` 内）
    矛盾 → 改为分层写清：`.sa-layer` 根与 `.sa-rail` 容器 `none`，`.sa-tick`/`.sa-preview`/
    `.sa-backdrop`/`.sa-list` 及行/按钮一律 `auto`。
  - F1–F7 是 549 的发现（见 549 的 Review notes）；其中 F2/F3 的共用规则已同步到 548 契约与
    Step 1/3/4。
  - 评审 CHECKS：548 全部 drift grep（含 `ls … | grep -c 'No such file'` = 5）PASS；in-scope
    路径除他人提交的 `frontend/src/locales/index.ts` +2 行（`models.offersEmpty`）外干净；
    `StickToBottom` 的 `overlay` slot / context、`useChatStream` 导出、`locales` 类型、e2e
    帮助函数与 `web_e2e.sh` 的 `FOREBRAIN_E2E_SPEC` 均核实。e2e/单测/typecheck 未跑（只读评审）。
  - **Round 1 closure（同一评审）**：F9/F10/F12 与共用 F1–F7 全部 **CLOSED**；F8、F11 仍
    OPEN——①游标清零规则与 549 不一致（548 任何 messages 变化都清，549 追加保留；548 程序化滚动
    一律不清，549 `jumpToBottomLocked` 清）；②App.test 配方缺会话事件流与旧版子代理历史路由，
    `loadMessages` 会因 `schemaVersion` 为 undefined 抛错 → 已按身份规则对齐（`cursorKey`，
    append 保留 / prepend·替换清）、加「点 `.conversation-scroll-button` 清游标」并同步 Step 3/
    Step 4 第 9 组，配方补 `/events` 与 `/subagent-history` 两条 route。
  - **Round 1 聚焦 closure（同一评审，F8/F11）**：判 **APPROVE**，F8、F11 均 **CLOSED**；
    复核 route 前缀长度排序、`schema_version: 1` 通过 schema 校验、548↔549 游标规则文字逐条一致、
    围栏配平；仍属只读评审（单测/typecheck/e2e 未跑：待执行器按各步 Verify 跑）。
  - 评审同时观察到：工作区里已有并发 agent 留下的三个 0 字节未跟踪占位文件
    （`sessionAnchors.test.ts`、`SessionAnchors.test.ts`、`e2e/session-anchors.spec.ts`），
    使 drift check 的新文件计数由 5 变 2——已在 drift check 下注明判据（0 字节占位不算 STOP）。

## Implementation Status

- **2026-12-20 `execute`（advisor 派发单一 executor 进隔离 worktree；tech lead 评审）→ APPROVE，0 修订轮；已按 owner 常设规则 ff-only 合入 dev `c492ce95`，worktree/分支已删，未 push**
- Worktree `.worktrees/exec-548-session-anchors-web`（分支同名，基线 `545076c0`），commit `c492ce95 feat(web): add session anchor rail, preview and prompt list (plan 548)`，12 文件 +2271/−5，全部在 Scope 内（`plans/README.md` 由 reviewer 维护，未由执行器改动）。
- Reviewer 亲跑（worktree 与合并后主树各复跑）：`pnpm exec vitest run src/components/chat/sessionAnchors.test.ts src/views/ChatView.test.ts src/components/chat/ConversationScrollButton.test.ts` → 3 files / 111 passed；`pnpm typecheck` exit 0；VS Code webview `vitest run src/components/ThreadView.test.ts src/App.test.ts` → 60 passed、`pnpm typecheck` exit 0、`pnpm build` exit 0；`FOREBRAIN_E2E_SPEC=e2e/session-anchors.spec.ts scripts/acceptance/web_e2e.sh` → 1 passed / `web e2e: PASS`（默认 chrome channel）；done-criteria greps 全符合（`sa-tick` 1、`data-session-anchor` ChatView 1 / ThreadView 1、`session-anchors-toggle` 1、`header-anchors` 1、`chat.anchors` 14），`useChatStream.ts` 无改动、`git status --porcelain` 净。
- 已采受的 documented deviations（按 merit 裁决，均在 in-scope 文件内）：
  1. macOS 本机 APFS 大小写不敏感（`sessionAnchors.test.ts` 与 `SessionAnchors.test.ts` 同一 inode，无法共存）→ 纯逻辑与组件两套测试合并于 `frontend/src/components/chat/sessionAnchors.test.ts`（33 tests）；本机计划两条 vitest 路径都解析到该文件，大小写敏感 FS 上文件的规范名是 `sessionAnchors.test.ts`。
  2. `vue-stick-to-bottom` 不是 `frontend` 的直接依赖（pnpm strict，TS2307）→ `Conversation.vue` 增加 `<script>` 再导出 `useStickToBottomContext`，`SessionAnchors.vue` 从 `@repo/elements/conversation/Conversation.vue` 导入；仍经 overlay slot 取真实 context 的 `scrollRef`，无全局 DOM 绕过（vitest 真实 Conversation、webview vite build、e2e 均验证）。
  3. `App.vue` 模板 `:aria-expanded="anchorsOpen ? 'true' : 'false'"`（计划写 `String(anchorsOpen)`，vue-tsc 的 `Booleanish` 不接受 string）。
  4. `ChatView.test.ts` 新夹具的 assistant 行 `content: ''`（渲染 assistant markdown 后立即 unmount 会触发既有 Shiki dispose 竞态，测试通过但 vitest 以 unhandled error 退出；断言仍覆盖用户提问标记与顶栏入口，未弱化）。
  5. 环境：worktree 内 `pnpm install --frozen-lockfile --offline`（workspace 级，同时填充 webview node_modules）；webview 脚本 pre-run 打印 `ERR_PNPM_CATALOG_ENTRY_NOT_FOUND_FOR_SPEC` 警告但 vue-tsc/vite 照常执行且 exit 0。
- 合并态主树复跑（2026-12-20，与 549 同批）：`go clean -cache` 后 `gofmt -l pkg/tui` 空、`go vet -tags fts5 ./pkg/tui` exit 0、`go test -tags fts5 ./pkg/tui -count=1` ok 231.482s、`go test -tags fts5 ./pkg/architecture -count=1` ok 2.367s；前端 111+60 tests、typecheck、webview build、e2e 全绿。
