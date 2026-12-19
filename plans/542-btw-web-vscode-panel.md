# Plan 542: web 与 VS Code 的 `/btw`——共用的客户端，composer 上方的面板

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 本计划依赖 `plans/540-btw-side-question-engine.md`
> 的三条 REST 路由——先确认 540 已落地（`grep -c 'side-questions' pkg/gateway/api_routes.go`
> 输出 `3`），再跑 `git diff --stat 69b3e3d5..HEAD -- frontend/src editors/vscode/webview/src`
> 与 `git status --porcelain -- frontend editors/vscode`，并逐条确认下面的内容锚；
> **行号漂移不算，内容不一致才算 STOP**：
>
> ```bash
> grep -c '    if (isStreaming.value && activeRunId) {' frontend/src/composables/useChatStream.ts                       # 实测 1
> grep -c '    const disposition = options?.activeInputDisposition' frontend/src/composables/useChatStream.ts         # 实测 1
> grep -c "slashCommands.value = records.filter((record) => record.category === 'skill')" frontend/src/components/ForebrainPromptTextarea.vue  # 实测 1（只读锚：本计划不改这个过滤器）
> grep -c 'data-testid="plus-goal"' frontend/src/components/chat/ComposerPlusMenu.vue                                           # 实测 1
> grep -c "  'chat.plusGoal': '目标'," frontend/src/locales/index.ts                                                           # 实测 1
> grep -c "  'chat.plusGoal': 'Goal'," frontend/src/locales/index.ts                                                            # 实测 1
> grep -c 'const stream = useChatStream()' editors/vscode/webview/src/App.vue                                                   # 实测 1
> grep -c "vi.mock('@/composables/useChatStream'" frontend/src/views/ChatView.test.ts                                           # 实测 1
> ls frontend/src/composables/useSideQuestions.ts frontend/src/components/chat/BtwPanel.vue 2>&1 | grep -c 'No such file'      # 实测 2（两个新文件都还不存在）
> ```

## Status

- **Priority**: P1
- **Effort**: M
- **Risk**: MED——拦截发生在 `send()` 里，是每一条消息的必经之路；`useChatStream.ts` 有七千多行，
  `ChatView.test.ts` 用手写的返回对象替换了它。
- **Depends on**: plans/540-btw-side-question-engine.md（REST 路由与引擎）。与
  `plans/541-btw-tui-panel.md` 无依赖，可以并行。
- **Category**: direction
- **Planned at**: commit `69b3e3d5`（dev），2026-12-19
- **Dry run（2026-12-19，`git archive 69b3e3d5` 的干净导出树，零工作区写入；三份计划按文档
  顺序 540 → 541 → 542 回放后一起跑）**：
  本计划的四个新文件与二十五处 Find/Replace 已应用并跑过——`frontend`：`vitest run` 215 个文件、
  1932 个用例全过，`vue-tsc --noEmit` exit 0；`editors/vscode/webview`：`vitest run` 13 个文件、
  193 个用例全过，`vue-tsc --noEmit` 空。六个红 Case（见 Test plan）各自让点名的用例失败。
  **没有跑的**：浏览器 e2e（`scripts/acceptance/web_e2e.sh`，见 Done criteria 点名的三个 spec）、
  真实的 VS Code 窗口、VSIX 打包脚本、需要真实模型的手工验证（见 Test plan 末尾）。VS Code
  扩展宿主一侧（`editors/vscode/src`）本计划不改，它的测试没有跑。

## Why this matters

计划 540 让引擎能回答旁路提问，并给了三条 REST 路由；终端在计划 541 里有了自己的面板。web 和
VS Code 现在还差客户端这一半：在 composer 里输入 `/btw 为什么这样做`，这一行会作为一条普通消息
发给模型——对话空闲时变成一轮真正的对话（正是旁路提问要避免的事），**一轮进行中时则被当成
steer（转向指令）插进模型正在进行的对话里**。

web 页面和 VS Code 面板共用同一套前端代码：VS Code 的 webview 把 `@` 指向 `frontend/src`，
用的是同一个 `useChatStream`、同一个 composer。所以这件事只做一次，两端同时得到：

1. `/btw 问题` 在 `send()` 的最前面被接住，永不发给模型；
2. composer 上方的一个面板：问题、"回答中…"、答案；翻看更早的问答、复制、清空；
3. 提问走 REST（一轮进行中 chat socket 的收件箱是忙的），答案落地后面板原地更新；
4. **回答进行中关闭面板就是撤回本页自己的这条提问**（请求被中止，引擎判为取消、不入历史）——
   与 Claude Code 的面板一致；面板只是从记录里收养的提问（别的页面问的）不归它撤回；
5. 页面刷新或 webview 重建后，面板从引擎的记录里恢复已保留的问答；VS Code 的 webview 被隐藏
   再显示时，还在回答的提问继续跟进（请求在扩展宿主里，不受 webview 重建影响）；浏览器刷新
   页面则撤回本页正在等的那条提问；
6. "＋"菜单里一项"旁路提问"，把 `/btw ` 放进 composer——这是 web 上唯一的入口，理由见下。

## Current state

### web 与 VS Code 是同一个客户端

- `frontend/src/composables/useChatStream.ts` 是每个会话状态的所有者。web 的
  `frontend/src/views/ChatView.vue` 与 VS Code 的 `editors/vscode/webview/src/App.vue` 都
  `useChatStream()` 一次，从返回值里解构出 `send`、`sessionId`、`messages`……。
- VS Code webview 的 `vite.config.ts` 里 `'@': resolve(repoRoot, 'frontend/src')`，
  `ComposerBar.vue` 挂的就是 `ForebrainPromptTextarea`；HTTP 与 socket 通过
  `editors/vscode/webview/src/transport.ts` 代理到扩展宿主，宿主那边跑的是
  `forebrain app-server`——它用 `gateway.BuildCoreServer` 装配（计划 540 的
  `core.SetSideQuestions(...)` 就装在那里），所以三条路由在 VS Code 里同样存在，`pkg/appserver`
  不需要改。
- 两边的 `handleSubmit` 都先保证有会话（`ensureSessionForSend`），再调 `send(text, …)`。

### `send()`：拦截必须在这里，而且要在最前面

`useChatStream.ts:6634` 起：

```ts
  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
    // Sending moves the conversation on without the continuation. …
    cancelAutoContinue()
    sendEpoch++
    …
    if (isStreaming.value && activeRunId) {
      const disposition = options?.activeInputDisposition === 'queue' ? 'queue' : 'steer'
      if (!await queueActiveRunInput(activeRunId, userMessage, disposition, options?.attached)) {
        giveBack(submissionOf(userMessage, options))
      }
      return
    }
```

`queueActiveRunInput`（`:5215`）在 steer 时调 `forebrainApi.runInput`，否则
`forebrainApi.runQueuedInput`——一轮进行中，一行文字就这样进了模型的对话。所以旁路提问的拦截
要在 `cancelAutoContinue()` **之前**（旁路提问不让对话前进，不该取消自动续跑），也在任何 socket
打开之前。

`send()` 的返回对象在文件末尾（`:7596` 的 `return { … }`）。

### REST 客户端的约定

`frontend/src/lib/api.ts`：axios 实例的响应拦截器把响应转成 camelCase（`:2784`），所以
`in_flight` 到客户端是 `inFlight`；`processesList` / `processStop` / `processLog`
（`:5495` 起）是最近的一组小客户端函数，本计划照它们的写法。

### 三条已经定下的规则，本计划照办

- **按 `/` 只列 skill**（owner 2026-11-26）：
  `frontend/src/components/ForebrainPromptTextarea.vue:385-388` 把 `/api/slash/commands` 的结果过滤成
  `category === 'skill'`，注释写着 "The web exposes no built-in command"。所以 **不要** 把 `/btw`
  加进 `/` 菜单。web 上内建命令的入口是 "＋"菜单——`/goal` 就在那里
  （`frontend/src/components/chat/ComposerPlusMenu.vue`，`plus-goal`）。
- **子 agent 的 tab 里内建命令一律拒绝**：`ChatView.vue` 的子 agent 提交路径对表里没有的 `/name`
  回一句 `chat.subagentViewCommand`。引擎把 `/btw` 在子 agent 视图里定为隐藏，所以那条路径对
  `/btw` 已经是拒绝的，不需要改。
- **i18n**：`frontend/src/locales/index.ts` 一个文件，`zh` 对象（`'chat.plusGoal': '目标',`
  在 `:2228`）与 `en` 对象（`:4963`）；`en` 的类型跟着 `zh` 的键走，缺一条 `en` 类型检查就失败。

### 测试的三个夹具事实

- `frontend/src/views/ChatView.test.ts:21` 用 `vi.mock('@/composables/useChatStream', …)` 把这个
  composable 换成**手写的返回对象**。`useChatStream` 的返回值多一项，这个对象就得多一项，否则
  `ChatView` 挂载时那一项是 `undefined`——dry run 时 72 个用例全挂在这里。
- markdown 渲染组件 `@repo/elements/message` 的测试惯例是 `vi.mock` 成一个只回显 `content` 的
  `<div class="md">`（`PeerMessageCard.test.ts:10`）。
- VS Code 的 `editors/vscode/webview/src/App.test.ts` 用一个按路径前缀应答的假宿主
  （`routes.push({ prefix, method?, body })`），提交走
  `wrapper.findComponent(ComposerBar).vm.$emit('send', { text })`。

### 构建产物不进仓库

`dist`、`node_modules` 都是 gitignored：webview 的 bundle 由 `scripts/build-vscode-release-ext.sh`
在打包时构建，嵌进二进制的 web UI 由 `make ui` 构建。本计划**不提交任何 dist**。

## Commands you will need

| Purpose   | Command                  | Expected on success |
|-----------|--------------------------|---------------------|
| Web deps  | `cd frontend && pnpm install` | exit 0 |
| Web tests | `pnpm test`（在 `frontend/`） | 全过 |
| Web types | `pnpm typecheck`（在 `frontend/`） | exit 0，无输出 |
| VS Code panel deps  | `cd editors/vscode/webview && pnpm install` | exit 0 |
| VS Code panel tests | `pnpm test`（在 `editors/vscode/webview/`） | 全过 |
| VS Code panel types | `pnpm typecheck`（在 `editors/vscode/webview/`） | exit 0，无输出 |
| One file  | `pnpm test -- src/composables/useSideQuestions.test.ts` | 全过 |

## Scope

**In scope**（只改这些文件）：

- `frontend/src/composables/useSideQuestions.ts`（新建）、`useSideQuestions.test.ts`（新建）
- `frontend/src/components/chat/BtwPanel.vue`（新建）、`BtwPanel.test.ts`（新建）
- `frontend/src/lib/api.ts`
- `frontend/src/composables/useChatStream.ts`、`useChatStream.test.ts`
- `frontend/src/components/chat/ComposerPlusMenu.vue`、`ComposerPlusMenu.test.ts`
- `frontend/src/locales/index.ts`
- `frontend/src/views/ChatView.vue`、`ChatView.test.ts`
- `editors/vscode/webview/src/App.vue`、`App.test.ts`
- `plans/README.md`（状态行）

**Out of scope**（不要碰，哪怕看起来相关）：

- `frontend/src/components/ForebrainPromptTextarea.vue`——`/` 菜单只列 skill 是 owner 的决定
  （2026-11-26）；给 `/btw` 加入口的位置是 "＋"菜单。
- `editors/vscode/src/**`（扩展宿主）、`pkg/appserver/**`——宿主只是把 HTTP 与 socket 代理过去，
  三条路由在 app-server 里已经存在。
- `pkg/**` 的任何 Go 代码——引擎、路由、终端面板是计划 540 与 541。
- `frontend/e2e/**`——不新增 spec；本计划点名的三个 spec 只是要跑（见 Done criteria）。
- `pkg/gateway/dist`、`editors/vscode/webview/dist`——构建产物，不提交。
- 新的 ws op：旁路提问走 REST，不走 chat socket。

## Git workflow

- Branch: `feat/542-btw-web-vscode-panel`（从 540 落地之后的分支切出）
- Commit message style: Conventional Commits，例如
  `feat(web): answer /btw in a panel above the composer, on the web and in VS Code`；正文按
  `.gitmessage` 的 `Why:` / `What:` / `Verification:`（只写真的跑过的命令），`git commit -s`。
- Do NOT push or open a PR unless the operator instructed it.

## Steps

### Step 1: API 客户端

`frontend/src/lib/api.ts`：三个类型（放在 `SlashCommandsResponse` 之后）和三个函数（放在
`processLog` 之后）。

<!-- BEGIN EDIT api-types frontend/src/lib/api.ts -->
**Find**（在 `frontend/src/lib/api.ts` 中恰好出现一次）：

```ts
export interface SlashCommandsResponse {
  surface: string
  query: string
  options: { duringRun: boolean; sideConversation: boolean }
  records: SlashCommandRecord[]
}
```

**Replace with**：

```ts
export interface SlashCommandsResponse {
  surface: string
  query: string
  options: { duringRun: boolean; sideConversation: boolean }
  records: SlashCommandRecord[]
}

/** One side question a conversation kept (/btw, plan 540), and its answer as
 *  the person read it — a kept answer that wrote tool calls as text carries the
 *  notice that nothing in it ran. `omitted` says the engine reads that answer
 *  back to the next side question as omitted. */
export interface SideExchangeRecord {
  question: string
  answer: string
  omitted?: boolean
}

/** How the engine settled one side question. `answered` with `kept` carries the
 *  text in `response` and joins the conversation's record; every other status
 *  shows `response` as a sentence standing in for an answer (or nothing, for a
 *  withdrawn question) and keeps nothing. */
export interface SideQuestionOutcome {
  id: string
  status: 'answered' | 'synthetic' | 'failed' | 'cancelled' | 'busy'
  question: string
  response: string
  kept: boolean
  toolText?: boolean
}

/** The conversation's side questions as the engine holds them: the kept
 *  exchanges oldest first, and the question still being answered, if any. */
export interface SideQuestionSnapshot {
  exchanges: SideExchangeRecord[]
  inFlight?: { id: string; question: string }
}
```
<!-- END EDIT api-types -->

<!-- BEGIN EDIT api-client frontend/src/lib/api.ts -->
**Find**（在 `frontend/src/lib/api.ts` 中恰好出现一次）：

```ts
  processLog(id: number, tail = 200) {
    return api
      .get<ProcessLogRecord>(`/v1/processes/${encodeURIComponent(String(id))}/log`, { params: { tail } })
      .then((res) => res.data)
  },
}
```

**Replace with**：

```ts
  processLog(id: number, tail = 200) {
    return api
      .get<ProcessLogRecord>(`/v1/processes/${encodeURIComponent(String(id))}/log`, { params: { tail } })
      .then((res) => res.data)
  },

  /**
   * Ask one side question beside the conversation (/btw, plans 540 and 542).
   * The answer is the engine's outcome — the text, a refusal while another
   * question of the conversation is being answered, or a sentence standing in
   * for an answer. It rides REST rather than the chat socket: a question is
   * asked while a turn may still be running, when that socket's inbox is busy.
   * Aborting `signal` withdraws the question.
   */
  sideQuestionAsk(sessionId: string, question: string, signal?: AbortSignal) {
    return api
      .post<SideQuestionOutcome>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`, { question }, { signal })
      .then((res) => res.data)
  },

  /** The conversation's side questions: the kept exchanges, oldest first, and
   *  the one still being answered — what a page that opens, or reopens, starts
   *  its panel from. */
  sideQuestions(sessionId: string) {
    return api
      .get<SideQuestionSnapshot>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`)
      .then((res) => res.data)
  },

  /** Drop the conversation's kept side questions. A question still being
   *  answered is the engine's to finish and is left alone. */
  sideQuestionsClear(sessionId: string) {
    return api
      .delete<{ ok: boolean }>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`)
      .then((res) => res.data)
  },
}
```
<!-- END EDIT api-client -->

**Verify**:

```bash
cd frontend && pnpm typecheck      # exit 0，无输出
```

### Step 2: store

`frontend/src/composables/useSideQuestions.ts` 是一个会话的旁路提问在客户端的全部状态与规则。
`useChatStream` 创建它，`BtwPanel` 画它。

<!-- BEGIN FILE frontend/src/composables/useSideQuestions.ts -->
```ts
import { computed, getCurrentScope, onScopeDispose, reactive, ref, watch, type Ref } from 'vue'
import { forebrainApi, getErrorMessage, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { useI18n } from '@/locales'

/**
 * One conversation's side questions (/btw, plans 540 and 542): asked beside the
 * conversation and answered from its context without entering it. The engine
 * keeps the exchanges and answers the question through plan 540's routes; this
 * store is what the web page and the VS Code panel both draw their panel from,
 * so the two show the same thing.
 *
 * Nothing here becomes a turn. A `/btw` line is taken out of the composer
 * before it is sent, while the conversation is idle or mid-turn alike — a line
 * that reached the model mid-turn would be a steer, which is the one thing a
 * side question is not.
 *
 * Closing the panel while this page's own question is still being answered
 * withdraws it, the way Claude Code's panel does; a question only adopted
 * from the record keeps running.
 */
export type SideQuestionEntry = {
  question: string
  /** The kept answer, or — on a notice — the sentence standing in for one. */
  answer: string
  /** The engine is still answering it. */
  pending: boolean
  /** A notice about the answer rather than an answer: why the request failed,
   *  that the model asked for a tool, that the question was withdrawn. */
  notice: boolean
}

/** What the panel draws: whether it is open and which entry is on screen. */
export type SideQuestionsState = {
  open: boolean
  /** The entry on screen, as an index into entries (newest first). */
  view: number
  /** One line under the content: the usage, a copy's or a clear's outcome. */
  notice: string
}

export type SideQuestions = ReturnType<typeof useSideQuestions>

/** How often the record is re-read while a question another page asked — or
 *  this one, before a reload — is still being answered: its answer lands in
 *  the engine, not in a request of this page's own. */
export const SIDE_QUESTION_POLL_MS = 1500

/**
 * The side-question line of a composer submission: "/btw" then the question,
 * case-insensitively, with the question's inner spacing kept. A bare "/btw"
 * asks for the panel. Null for anything else — including "/btwfoo", which is
 * not this command (the gateway answers an unknown name its own way).
 */
export function parseSideQuestionLine(text: string): { question: string } | null {
  const line = String(text ?? '').trim()
  if (!/^\/btw(?:\s|$)/i.test(line)) return null
  return { question: line.slice(4).trim() }
}

/**
 * The conversation's side questions. sessionId is the conversation on screen:
 * when it changes the panel becomes the next conversation's, and a question
 * the last one left waiting is not withdrawn — the engine keeps answering it,
 * and its record holds the answer when that conversation is opened again.
 */
export function useSideQuestions({ sessionId }: { sessionId: Ref<string | null> }) {
  const { t } = useI18n()
  const state = reactive<SideQuestionsState>({ open: false, view: 0, notice: '' })
  /** The exchanges the engine kept, oldest first, as its record last read. */
  const exchanges = ref<SideExchangeRecord[]>([])
  /** The question on screen ahead of the kept ones: the one just asked, or one
   *  the engine did not keep. Null once its answer is kept. */
  const live = ref<SideQuestionEntry | null>(null)
  // The question this page asked and is still waiting on, with what withdraws
  // it. Null for a question another page asked, or this one before a reload:
  // that one is only seen through the record.
  let waiting: { sessionId: string; question: string; controller: AbortController } | null = null
  let poll: ReturnType<typeof setInterval> | null = null

  /** Everything the panel can show, newest first. */
  const entries = computed<SideQuestionEntry[]>(() => [
    ...(live.value ? [live.value] : []),
    ...[...exchanges.value].reverse().map((ex) => ({ question: ex.question, answer: ex.answer, pending: false, notice: false })),
  ])
  const current = computed<SideQuestionEntry | null>(() => entries.value[state.view] ?? null)
  const hasHistory = computed(() => exchanges.value.length > 0)

  function stopPolling() {
    if (poll) {
      clearInterval(poll)
      poll = null
    }
  }

  function syncPolling() {
    // A question this page is waiting on lands through its own request; one
    // only the record knows about is re-read until it settles.
    const foreign = live.value?.pending === true && waiting === null
    if (foreign && !poll) poll = setInterval(() => { void refresh() }, SIDE_QUESTION_POLL_MS)
    if (!foreign) stopPolling()
  }

  function adopt(sessionIdNow: string) {
    return sessionIdNow === String(sessionId.value ?? '').trim()
  }

  /** Re-read the engine's record for the conversation on screen. */
  async function refresh(): Promise<void> {
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) return
    try {
      const snap = await forebrainApi.sideQuestions(sid)
      if (!adopt(sid)) return
      exchanges.value = Array.isArray(snap?.exchanges) ? snap.exchanges : []
      const inFlight = String(snap?.inFlight?.question ?? '').trim()
      if (inFlight && waiting?.question !== inFlight) {
        // The question left to finish on its own — by this page before a
        // reload, or by another one.
        live.value = { question: inFlight, answer: '', pending: true, notice: false }
      } else if (!inFlight && live.value?.pending === true && waiting === null) {
        // It landed between two reads: a kept answer is in the record; one not
        // kept left nothing anywhere, so there is nothing to show for it.
        live.value = null
      }
    } catch {
      // The record stays as it was; the next read catches up.
    }
    if (state.view >= entries.value.length) state.view = 0
    syncPolling()
  }

  /** Record how the engine settled the question this page asked. */
  function settle(out: SideQuestionOutcome) {
    const question = String(out.question ?? '').trim()
    if (out.kept === true) {
      const kept: SideExchangeRecord = { question, answer: String(out.response ?? ''), omitted: out.toolText === true }
      const list = exchanges.value
      // The engine records a kept answer before it answers the request, and a
      // read in between may already have brought it: it is in the list once.
      const last = list[list.length - 1]
      exchanges.value = last && last.question === kept.question && last.answer === kept.answer
        ? [...list.slice(0, -1), kept]
        : [...list, kept]
      live.value = null
    } else {
      live.value = {
        question,
        answer: String(out.response ?? '') || t('chat.btw.cancelled'),
        pending: false,
        notice: true,
      }
    }
    state.view = 0
    state.notice = ''
    // A withdrawn question reopens nothing: its own panel closing is what
    // withdrew it.
    if (out.status !== 'cancelled') state.open = true
    syncPolling()
  }

  /**
   * Ask one side question, or — with none — open the panel on what the
   * conversation already holds. The panel opens at once; the answer replaces
   * the spinner when it lands. False when no conversation is open.
   */
  async function ask(question: string): Promise<boolean> {
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) return false
    state.notice = ''
    if (!question) {
      // A question that was not kept was shown when it landed; reopened, the
      // panel shows what the conversation holds — the question in flight or
      // the last kept answer.
      live.value = null
      await refresh()
      if (entries.value.length === 0) state.notice = t('chat.btw.usage')
      state.view = 0
      state.open = true
      return true
    }
    state.open = true
    state.view = 0
    live.value = { question, answer: '', pending: true, notice: false }
    const controller = new AbortController()
    waiting = { sessionId: sid, question, controller }
    syncPolling()
    try {
      const out = await forebrainApi.sideQuestionAsk(sid, question, controller.signal)
      // The question was withdrawn, or the conversation changed under the
      // request — its answer is in that conversation's record, not on this
      // screen.
      if (waiting?.controller !== controller) return true
      waiting = null
      settle(out)
    } catch (err) {
      if (waiting?.controller !== controller) return true
      waiting = null
      live.value = {
        question,
        answer: controller.signal.aborted ? t('chat.btw.cancelled') : getErrorMessage(err),
        pending: false,
        notice: true,
      }
      syncPolling()
    }
    return true
  }

  /** Drop what the conversation kept. A question still being answered is the
   *  engine's to finish and stays on screen. */
  async function clear(): Promise<void> {
    const sid = String(sessionId.value ?? '').trim()
    if (!sid) return
    try {
      await forebrainApi.sideQuestionsClear(sid)
    } catch (err) {
      state.notice = getErrorMessage(err)
      return
    }
    if (!adopt(sid)) return
    exchanges.value = []
    state.notice = t('chat.btw.cleared')
    if (state.view >= entries.value.length) state.view = 0
  }

  /** Closing the panel is taking the question back: a question this page
   *  asked and is still waiting on is withdrawn, and the engine settles it as
   *  cancelled. A question the panel only adopted — another page's, or this
   *  one's before a reload — is not this panel's to withdraw. */
  function withdraw() {
    const current = waiting
    if (!current || live.value?.pending !== true) return
    waiting = null
    current.controller.abort()
    live.value = { question: current.question, answer: t('chat.btw.cancelled'), pending: false, notice: true }
  }

  function close() {
    state.open = false
    withdraw()
  }

  /** Move by delta entries: positive is an earlier question, negative a later one. */
  function show(delta: number) {
    const n = entries.value.length
    if (n === 0) {
      state.view = 0
      return
    }
    state.view = Math.min(Math.max(state.view + delta, 0), n - 1)
    state.notice = ''
  }

  /** Put the answer on screen on the clipboard. */
  async function copy(): Promise<void> {
    const answer = current.value?.answer ?? ''
    if (!answer) return
    try {
      await navigator.clipboard.writeText(answer)
      state.notice = t('chat.btw.copied')
    } catch {
      // A clipboard the page may not write is not an error the reader can act
      // on: the text stays selectable in place.
    }
  }

  watch(sessionId, () => {
    waiting = null
    live.value = null
    exchanges.value = []
    state.open = false
    state.view = 0
    state.notice = ''
    stopPolling()
    void refresh()
  })

  if (getCurrentScope()) onScopeDispose(stopPolling)

  return { state, entries, current, hasHistory, ask, refresh, clear, close, withdraw, show, copy }
}
```
<!-- END FILE frontend/src/composables/useSideQuestions.ts -->

几个要点，review 时对照：

- `parseSideQuestionLine` 认 `/btw` 与其后的文字（大小写不敏感，保留问题里的空格）；`/btwfoo`
  **不是**这个命令。
- `ask('')`（不带参数的 `/btw`）把没被保留的条目清掉，再读记录：面板显示正在回答的那条，或最后
  一条保留的答案；都没有就是用法。
- `settle` 里去重的依据是"引擎先记录、后应答"（计划 540 的 board 在锁下追加之后才返回 outcome）。
- **轮询**：本页自己问的问题经它自己的请求回来；别处问的（本页刷新之前、另一个页面）只能从记录
  里看到，所以有一条在途且不是本页在等的时候，每 `SIDE_QUESTION_POLL_MS` 重读一次记录，落地即停。
- 切换会话：面板变成下一个会话的；上一个会话留着的那条问题**不**被撤回，它的答案在引擎的记录
  里，回到那个会话时读出来。
- **关闭 = 撤回**：`close()` 调 `withdraw()`——本页自己问的、还在等的那条请求被 `AbortController`
  中止；gateway 的 handler 把 HTTP 请求的 ctx 交给引擎的端口（计划 540），所以请求一断引擎就
  把这条判为取消。收养的提问没有 controller，关闭只是关闭。`settle` 对取消的 outcome 不重开面板。

<!-- BEGIN FILE frontend/src/composables/useSideQuestions.test.ts -->
```ts
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, ref } from 'vue'

import { setLocale } from '@/locales'
import { forebrainApi, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { parseSideQuestionLine, SIDE_QUESTION_POLL_MS, useSideQuestions } from './useSideQuestions'

const answered = (question: string, response: string, extra: Partial<SideQuestionOutcome> = {}): SideQuestionOutcome =>
  ({ id: 'o-1', status: 'answered', question, response, kept: true, ...extra })

describe('parseSideQuestionLine', () => {
  it('takes "/btw" and the question after it, keeping the question\'s spacing', () => {
    expect(parseSideQuestionLine('/btw why this approach?')).toEqual({ question: 'why this approach?' })
    expect(parseSideQuestionLine('  /BTW  why  this?  ')).toEqual({ question: 'why  this?' })
    expect(parseSideQuestionLine('/btw')).toEqual({ question: '' })
    expect(parseSideQuestionLine('/btw   ')).toEqual({ question: '' })
  })

  it('is not this command for anything else', () => {
    expect(parseSideQuestionLine('/btwfoo')).toBeNull()
    expect(parseSideQuestionLine('/btw-tool why')).toBeNull()
    expect(parseSideQuestionLine('and /btw why')).toBeNull()
    expect(parseSideQuestionLine('why')).toBeNull()
    expect(parseSideQuestionLine('')).toBeNull()
  })
})

describe('useSideQuestions', () => {
  const sessionId = ref<string | null>('s-1')

  beforeEach(() => {
    setLocale('en')
    sessionId.value = 's-1'
  })
  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('asks beside the conversation: the panel opens at once, the answer replaces the spinner', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    expect(store.state.open).toBe(false)

    let release!: (out: SideQuestionOutcome) => void
    ask.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const asking = store.ask('why this approach?')
    expect(store.state.open).toBe(true)
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: '', pending: true })

    release(answered('why this approach?', 'a side answer'))
    await asking
    expect(ask).toHaveBeenCalledWith('s-1', 'why this approach?', expect.any(AbortSignal))
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer', pending: false, notice: false })
    expect(store.hasHistory.value).toBe(true)
  })

  it('keeps only answers', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk')
      .mockResolvedValueOnce(answered('first?', 'an answer'))
      .mockResolvedValueOnce({ id: 'o-2', status: 'failed', question: 'second?', response: '(API error: provider down)', kept: false })
      .mockResolvedValueOnce({ id: 'o-3', status: 'cancelled', question: 'third?', response: '', kept: false })
      .mockResolvedValueOnce({ id: 'o-4', status: 'busy', question: 'fourth?', response: 'A side question is already being answered.', kept: false })
    const store = useSideQuestions({ sessionId })

    await store.ask('first?')
    expect(store.entries.value).toHaveLength(1)
    // A failed question is shown with its sentence and not kept.
    await store.ask('second?')
    expect(store.current.value).toMatchObject({ question: 'second?', answer: '(API error: provider down)', notice: true })
    expect(store.hasHistory.value).toBe(true)
    expect(store.entries.value).toHaveLength(2)
    // A withdrawn one says so.
    await store.ask('third?')
    expect(store.current.value).toMatchObject({ question: 'third?', answer: 'The side question was cancelled.', notice: true })
    // The engine's refusal of a second question in flight is a notice too.
    await store.ask('fourth?')
    expect(store.current.value).toMatchObject({ question: 'fourth?', answer: 'A side question is already being answered.', notice: true })
    expect(store.entries.value).toHaveLength(2)
  })

  it('moves between the questions and never out of them', async () => {
    const exchanges: SideExchangeRecord[] = [
      { question: 'first?', answer: 'one' },
      { question: 'second?', answer: 'two' },
    ]
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    // Newest first.
    expect(store.entries.value.map((entry) => entry.question)).toEqual(['second?', 'first?'])
    expect(store.current.value?.question).toBe('second?')
    store.show(1)
    expect(store.state.view).toBe(1)
    expect(store.current.value?.question).toBe('first?')
    store.show(1)
    expect(store.state.view).toBe(1)
    store.show(-1)
    store.show(-1)
    expect(store.state.view).toBe(0)
  })

  it('adopts a question left to finish on its own, and re-reads the record until it lands', async () => {
    vi.useFakeTimers()
    try {
      const snap = { exchanges: [] as SideExchangeRecord[], inFlight: { id: 'f-1', question: 'the slow one' } as { id: string; question: string } | undefined }
      vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: [...snap.exchanges], inFlight: snap.inFlight ? { ...snap.inFlight } : undefined }))
      const store = useSideQuestions({ sessionId })
      await store.refresh()
      expect(store.current.value).toMatchObject({ question: 'the slow one', pending: true })

      // The engine settles it between two reads: the record now holds it and
      // no longer lists it in flight.
      snap.exchanges = [{ question: 'the slow one', answer: 'finally' }]
      snap.inFlight = undefined
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS + 1)
      expect(store.current.value).toMatchObject({ question: 'the slow one', answer: 'finally', pending: false })

      // Once nothing is in flight the record is not read again.
      const reads = vi.mocked(forebrainApi.sideQuestions).mock.calls.length
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS * 3)
      expect(forebrainApi.sideQuestions).toHaveBeenCalledTimes(reads)
    } finally {
      vi.useRealTimers()
    }
  })

  it('reopens the last question on a bare /btw, and says the usage with nothing to show', async () => {
    const list = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    await store.ask('')
    expect(store.state.open).toBe(true)
    expect(store.state.notice).toBe('Usage: /btw <your question>')
    expect(store.current.value).toBeNull()
    expect(ask).not.toHaveBeenCalled()

    list.mockResolvedValue({ exchanges: [{ question: 'earlier?', answer: 'kept' }] })
    await store.ask('')
    expect(store.current.value).toMatchObject({ question: 'earlier?', answer: 'kept' })
    expect(store.state.notice).toBe('')
    expect(ask).not.toHaveBeenCalled()
  })

  it('drops the kept questions through the engine and leaves a question in flight alone', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'a?', answer: 'one' }, { question: 'b?', answer: 'two' }] })
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    expect(store.hasHistory.value).toBe(true)
    await store.clear()
    expect(clear).toHaveBeenCalledWith('s-1')
    expect(store.hasHistory.value).toBe(false)
    expect(store.state.notice).toBe('Side questions cleared')
    await store.clear()
    expect(store.state.notice).toBe('Side questions cleared')
  })

  it('shows why a request the engine did not answer failed', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockRejectedValue(new Error('gateway down'))
    const store = useSideQuestions({ sessionId })
    await store.ask('why?')
    expect(store.current.value).toMatchObject({ question: 'why?', answer: 'gateway down', notice: true })
    expect(store.hasHistory.value).toBe(false)
  })

  it('becomes the next conversation\'s when the conversation on screen changes', async () => {
    const list = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    let release!: (out: SideQuestionOutcome) => void
    ask.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const asking = store.ask('asked in the first?')
    sessionId.value = 's-2'
    await nextTick()
    // The panel of the conversation that left is gone; the question is not
    // withdrawn, and its answer is not drawn over the next conversation.
    expect(store.state.open).toBe(false)
    expect(store.entries.value).toHaveLength(0)
    release(answered('asked in the first?', 'late answer'))
    await asking
    expect(store.state.open).toBe(false)
    expect(store.entries.value).toHaveLength(0)
    expect(list).toHaveBeenLastCalledWith('s-2')
  })

  it('takes the question back when the panel closes while it is still being answered', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const signals: AbortSignal[] = []
    // The request honours its signal the way axios does.
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockImplementation((_sid, _question, signal) => {
      signals.push(signal as AbortSignal)
      return new Promise((_, reject) => {
        signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
      })
    })
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('why this approach?')
    expect(store.state.open).toBe(true)
    store.close()
    expect(store.state.open).toBe(false)
    expect(signals[0]?.aborted, 'the request is withdrawn').toBe(true)
    await asking
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'The side question was cancelled.', notice: true })
    expect(store.hasHistory.value).toBe(false)
    expect(store.state.open, 'a withdrawn question reopens nothing').toBe(false)

    // An adopted question — another page's — is not this panel's to withdraw.
    const list = vi.spyOn(forebrainApi, 'sideQuestions')
    list.mockResolvedValue({ exchanges: [], inFlight: { id: 'f-1', question: 'asked elsewhere?' } })
    await store.refresh()
    expect(store.current.value).toMatchObject({ question: 'asked elsewhere?', pending: true })
    store.close()
    expect(store.current.value).toMatchObject({ question: 'asked elsewhere?', pending: true })
  })

  it('asks nothing with no conversation open', async () => {
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    sessionId.value = null
    const store = useSideQuestions({ sessionId })
    expect(await store.ask('why?')).toBe(false)
    expect(ask).not.toHaveBeenCalled()
  })

  it('puts the answer on the clipboard when the page allows it', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'the answer' }] })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    const writeText = vi.fn().mockResolvedValue(undefined)
    const had = Object.prototype.hasOwnProperty.call(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    try {
      await store.copy()
    } finally {
      if (!had) delete (navigator as { clipboard?: unknown }).clipboard
    }
    expect(writeText).toHaveBeenCalledWith('the answer')
    expect(store.state.notice).toBe('Copied to clipboard')
  })
})
```
<!-- END FILE frontend/src/composables/useSideQuestions.test.ts -->

**Verify**:

```bash
cd frontend && pnpm test -- src/composables/useSideQuestions.test.ts     # 13 passed
```

### Step 3: 面板组件

<!-- BEGIN FILE frontend/src/components/chat/BtwPanel.vue -->
```vue
<script setup lang="ts">
/**
 * The /btw panel (plan 542): a side question asked beside the conversation and
 * the answer the engine gave, above the composer — the same place the terminal
 * draws it, for the same reason: it belongs to the conversation without being
 * part of it, so it never enters the thread. The web page and the VS Code
 * panel mount the same component on the same store (useSideQuestions).
 *
 * The panel only draws; asking, clearing and moving between questions are the
 * store's, so a test drives the one and reads the other.
 */
import { computed } from 'vue'
import { Copy, Lightbulb, Trash2, X } from 'lucide-vue-next'
import { Button } from '@repo/shadcn-vue/components/ui/button'
import { MessageResponse } from '@repo/elements/message'
import { useI18n } from '@/locales'
import type { SideQuestions } from '@/composables/useSideQuestions'

/** How many earlier questions are listed above the one on screen. */
const BTW_EARLIER = 5

const props = defineProps<{ store: SideQuestions }>()
const { t } = useI18n()

const state = computed(() => props.store.state)
const entries = computed(() => props.store.entries.value)
const current = computed(() => props.store.current.value)
/** The earlier questions above the one on screen, newest first, then how
 *  many more are not listed. */
const earlier = computed(() => entries.value.slice(state.value.view + 1, state.value.view + 1 + BTW_EARLIER))
const earlierCount = computed(() => Math.max(0, entries.value.length - (state.value.view + 1) - BTW_EARLIER))
const canCopy = computed(() => !!current.value && !!current.value.answer && !current.value.pending && !current.value.notice)
</script>

<template>
  <section
    v-if="state.open"
    class="btw-panel mb-2 rounded-lg border px-3 py-2 text-[13px]"
    role="region"
    :aria-label="t('chat.btw.title')"
    data-testid="btw-panel"
  >
    <header class="flex items-center gap-2">
      <Lightbulb class="size-4 shrink-0" aria-hidden="true" />
      <b class="shrink-0">{{ t('chat.btw.title') }}</b>
      <span v-if="state.view > 0" class="btw-panel-dim" data-testid="btw-newer">(+{{ state.view }} {{ t('chat.btw.newer') }})</span>
      <span class="min-w-0 flex-1" />
      <Button
        v-if="entries.length > 1"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        :title="t('chat.btw.earlier')"
        :aria-label="t('chat.btw.earlier')"
        data-testid="btw-earlier"
        @click="store.show(1)"
      >
        ←
      </Button>
      <Button
        v-if="state.view > 0"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        :title="t('chat.btw.later')"
        :aria-label="t('chat.btw.later')"
        data-testid="btw-later"
        @click="store.show(-1)"
      >
        →
      </Button>
      <Button
        v-if="canCopy"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('chat.btw.copy')"
        :aria-label="t('chat.btw.copy')"
        data-testid="btw-copy"
        @click="store.copy()"
      >
        <Copy class="size-3.5" aria-hidden="true" />
      </Button>
      <Button
        v-if="store.hasHistory.value"
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('chat.btw.clear')"
        :aria-label="t('chat.btw.clear')"
        data-testid="btw-clear"
        @click="store.clear()"
      >
        <Trash2 class="size-3.5" aria-hidden="true" />
      </Button>
      <Button
        type="button"
        class="forebrain-btn forebrain-btn-ghost h-7 shrink-0 px-2 text-[12px]"
        v-tip:top="t('common.close')"
        :aria-label="t('common.close')"
        data-testid="btw-close"
        @click="store.close()"
      >
        <X class="size-3.5" aria-hidden="true" />
      </Button>
    </header>
    <ul v-if="earlier.length" class="btw-panel-dim mt-1 space-y-0.5" data-testid="btw-earlier-list">
      <li v-for="(entry, i) in earlier" :key="state.view + 1 + i">/btw {{ entry.question }}</li>
      <li v-if="earlierCount > 0" data-testid="btw-earlier-more">(+{{ earlierCount }} {{ t('chat.btw.earlierMore') }})</li>
    </ul>
    <div v-if="current" class="btw-panel-question mt-1 font-medium" data-testid="btw-question">/btw {{ current.question }}</div>
    <div class="btw-panel-body mt-1">
      <div v-if="!current" class="btw-panel-dim" data-testid="btw-empty">{{ state.notice || t('chat.btw.empty') }}</div>
      <div v-else-if="current.pending" class="flex items-center gap-2" role="status" data-testid="btw-pending">
        <span class="btw-spinner" aria-hidden="true" />
        <span>{{ t('chat.btw.answering') }}</span>
      </div>
      <div v-else-if="current.notice" class="whitespace-pre-wrap" data-testid="btw-notice">{{ current.answer }}</div>
      <MessageResponse v-else :content="current.answer" />
    </div>
    <div v-if="current && state.notice" class="btw-panel-dim mt-1" data-testid="btw-notice-line">{{ state.notice }}</div>
  </section>
</template>

<style scoped>
.btw-panel {
  border-color: var(--forebrain-divider);
  background: var(--forebrain-surface);
  color: var(--forebrain-text-2);
}

.btw-panel-dim {
  color: var(--forebrain-muted-text);
  font-size: 12px;
}

.btw-panel-body {
  max-height: 40vh;
  overflow-y: auto;
}

.btw-spinner {
  width: 12px;
  height: 12px;
  border-radius: 9999px;
  border: 2px solid var(--forebrain-divider-strong);
  border-top-color: var(--forebrain-brand-1);
  animation: btw-spin 0.8s linear infinite;
}

@keyframes btw-spin {
  to { transform: rotate(360deg); }
}

@media (prefers-reduced-motion: reduce) {
  .btw-spinner { animation: none; }
}
</style>
```
<!-- END FILE frontend/src/components/chat/BtwPanel.vue -->

`<script setup>` 里不能有 `export`（dry run 时 `export const BTW_EARLIER` 让 SFC 编译失败）。
答案交给 `MessageResponse`（和 compaction 卡片同一个 markdown 渲染器）；一句"替代答案的说明"
（失败、取消、busy）按原样显示，不给复制。

<!-- BEGIN FILE frontend/src/components/chat/BtwPanel.test.ts -->
```ts
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, mount } from '@vue/test-utils'
import { ref } from 'vue'

import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import { forebrainApi, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { useSideQuestions } from '@/composables/useSideQuestions'
import BtwPanel from './BtwPanel.vue'

// The markdown renderer the answer is handed to pulls in the design system,
// which a component test has no reason to load: the panel's own contract is
// what it passes on.
vi.mock('@repo/elements/message', () => ({
  MessageResponse: {
    name: 'MessageResponse',
    props: { content: { type: String, default: '' } },
    template: '<div class="md">{{ content }}</div>',
  },
}))

// The app registers `tip` once (main.ts); mounting here does the same.
config.global.directives = { tip }

const answered = (question: string, response: string, extra: Partial<SideQuestionOutcome> = {}): SideQuestionOutcome =>
  ({ id: 'o-1', status: 'answered', question, response, kept: true, ...extra })

function mounted() {
  const store = useSideQuestions({ sessionId: ref('s-1') })
  const wrapper = mount(BtwPanel, { props: { store } })
  return { store, wrapper }
}

const kept = (n: number): SideExchangeRecord[] =>
  Array.from({ length: n }, (_, i) => ({ question: `question ${String.fromCharCode('a'.charCodeAt(0) + i)}`, answer: `answer ${String.fromCharCode('a'.charCodeAt(0) + i)}` }))

describe('BtwPanel', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))
  afterEach(() => vi.restoreAllMocks())

  it('draws nothing while it is closed', () => {
    const { wrapper } = mounted()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the question, says it is answering, then shows the answer', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    let release!: (out: SideQuestionOutcome) => void
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const { store, wrapper } = mounted()

    const asking = store.ask('why this approach?')
    await wrapper.vm.$nextTick()
    const panel = wrapper.get('[data-testid="btw-panel"]')
    expect(panel.attributes('role')).toBe('region')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw why this approach?')
    expect(wrapper.get('[data-testid="btw-pending"]').text()).toContain('Answering…')
    // Nothing to copy or clear yet: the answer has not come and nothing is kept.
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(false)

    release(answered('why this approach?', 'It reuses the **cache**.'))
    await asking
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="btw-pending"]').exists()).toBe(false)
    expect(panel.get('.md').text()).toBe('It reuses the **cache**.')
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('lists five earlier questions above the one on screen and counts the rest', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: kept(7) })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()

    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question g')
    const listed = wrapper.findAll('[data-testid="btw-earlier-list"] li').map((row) => row.text())
    expect(listed.slice(0, 5)).toEqual(['/btw question f', '/btw question e', '/btw question d', '/btw question c', '/btw question b'])
    expect(wrapper.get('[data-testid="btw-earlier-more"]').text()).toBe('(+1 earlier)')
    // One question on screen, six older ones: the way back is not offered yet.
    expect(wrapper.find('[data-testid="btw-earlier"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="btw-later"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('moves to an earlier question and back, copy puts the answer on the clipboard, clear empties the record', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: kept(2) })
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()

    await wrapper.get('[data-testid="btw-earlier"]').trigger('click')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question a')
    expect(wrapper.get('[data-testid="btw-newer"]').text()).toBe('(+1 newer)')
    expect(wrapper.find('[data-testid="btw-later"]').exists()).toBe(true)
    await wrapper.get('[data-testid="btw-later"]').trigger('click')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question b')

    const writeText = vi.fn().mockResolvedValue(undefined)
    const had = Object.prototype.hasOwnProperty.call(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    try {
      await wrapper.get('[data-testid="btw-copy"]').trigger('click')
      await Promise.resolve()
    } finally {
      if (!had) delete (navigator as { clipboard?: unknown }).clipboard
    }
    expect(writeText).toHaveBeenCalledWith('answer b')
    expect(wrapper.get('[data-testid="btw-notice-line"]').text()).toBe('Copied to clipboard')

    await wrapper.get('[data-testid="btw-clear"]').trigger('click')
    await Promise.resolve()
    await wrapper.vm.$nextTick()
    expect(clear).toHaveBeenCalledWith('s-1')
    expect(wrapper.find('[data-testid="btw-question"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="btw-empty"]').text()).toBe('Side questions cleared')
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('draws a sentence standing in for an answer as words, and says the usage with nothing to show', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue({ id: 'o-9', status: 'failed', question: 'read the file?', response: '(API error: provider down)', kept: false })
    const { store, wrapper } = mounted()
    await store.ask('read the file?')
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw read the file?')
    expect(wrapper.get('[data-testid="btw-notice"]').text()).toBe('(API error: provider down)')
    expect(wrapper.find('.md').exists()).toBe(false)
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(false)

    store.close()
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)

    await store.ask('')
    await wrapper.vm.$nextTick()
    // The failed question was not kept, so a bare /btw has nothing to reopen.
    expect(wrapper.get('[data-testid="btw-empty"]').text()).toBe('Usage: /btw <your question>')
    wrapper.unmount()
  })

  it('closes on its close button', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: kept(1) })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()
    await wrapper.get('[data-testid="btw-close"]').trigger('click')
    expect(store.state.open).toBe(false)
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
```
<!-- END FILE frontend/src/components/chat/BtwPanel.test.ts -->

**Verify**:

```bash
cd frontend && pnpm test -- src/components/chat/BtwPanel.test.ts     # 6 passed
pnpm typecheck                                                       # exit 0，无输出
```

### Step 4: 接进 `useChatStream`

<!-- BEGIN EDIT stream-import frontend/src/composables/useChatStream.ts -->
**Find**（在 `frontend/src/composables/useChatStream.ts` 中恰好出现一次）：

```ts
import { persistLastSessionId } from '@/composables/useLastSession'
```

**Replace with**：

```ts
import { persistLastSessionId } from '@/composables/useLastSession'
import { parseSideQuestionLine, useSideQuestions } from '@/composables/useSideQuestions'
```
<!-- END EDIT stream-import -->

<!-- BEGIN EDIT stream-store frontend/src/composables/useChatStream.ts -->
**Find**（在 `frontend/src/composables/useChatStream.ts` 中恰好出现一次）：

```ts
export function useChatStream() {
  const sessionId = ref<string | null>(null)
```

**Replace with**：

```ts
export function useChatStream() {
  const sessionId = ref<string | null>(null)
  // The conversation's side questions (/btw, plan 542): asked beside the
  // conversation from its composer, never sent to the model.
  const sideQuestions = useSideQuestions({ sessionId })
```
<!-- END EDIT stream-store -->

拦截放在 `send()` 的最前面——在 `cancelAutoContinue()` 和任何 socket 之前：

<!-- BEGIN EDIT stream-send frontend/src/composables/useChatStream.ts -->
**Find**（在 `frontend/src/composables/useChatStream.ts` 中恰好出现一次）：

```ts
  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
```

**Replace with**：

```ts
  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
    // A side question (/btw, plan 542) never becomes a turn: it is answered
    // beside the conversation, idle or mid-turn alike, and nothing of it
    // reaches the model — mid-turn, a sent line would be a steer. It is taken
    // here, before the continuation is cancelled and before any socket opens.
    const sideQuestion = parseSideQuestionLine(userMessage)
    if (sideQuestion && await sideQuestions.ask(sideQuestion.question)) return
```
<!-- END EDIT stream-send -->

<!-- BEGIN EDIT stream-return frontend/src/composables/useChatStream.ts -->
**Find**（在 `frontend/src/composables/useChatStream.ts` 中恰好出现一次）：

```ts
  return {
    sessionId,
    mode,
    modePhase,
    plan,
    answer,
    isStreaming,
```

**Replace with**：

```ts
  return {
    sessionId,
    mode,
    modePhase,
    plan,
    answer,
    sideQuestions,
    isStreaming,
```
<!-- END EDIT stream-return -->

两个测试，放在 "renders a slash reply as a system notice without a run lifecycle" 之后：

<!-- BEGIN EDIT stream-test-import frontend/src/composables/useChatStream.test.ts -->
**Find**（在 `frontend/src/composables/useChatStream.test.ts` 中恰好出现一次）：

```ts
import { effectScope } from 'vue'
```

**Replace with**：

```ts
import { effectScope, nextTick } from 'vue'
```
<!-- END EDIT stream-test-import -->

<!-- BEGIN EDIT stream-test frontend/src/composables/useChatStream.test.ts -->
**Find**（在 `frontend/src/composables/useChatStream.test.ts` 中恰好出现一次）：

```ts
  // The guard against a stale snapshot is about sends that came after the
  // snapshot was requested. A send that finished before it is already in the
  // history the snapshot reads, so returning to that session must load it.
```

**Replace with**：

```ts
  // A /btw line (plan 542) is a side question: asked beside the conversation
  // over REST, with no run, no user bubble and no change to the conversation.
  it('asks a /btw line beside the conversation instead of sending it as a turn', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's-btw'
      // The panel follows the conversation on screen on the next tick.
      await nextTick()
      let release!: (out: Awaited<ReturnType<typeof forebrainApi.sideQuestionAsk>>) => void
      askSpy.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
      const asking = stream.send('/btw why this approach?')
      expect(FakeChatWebSocket.instances, 'no socket opens for a side question').toHaveLength(0)
      expect(stream.messages.value, 'nothing enters the thread').toHaveLength(0)
      expect(stream.isStreaming.value).toBe(false)
      expect(stream.sideQuestions.state.open).toBe(true)
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why this approach?', pending: true })

      release({ id: 'o-1', status: 'answered', question: 'why this approach?', response: 'a side answer', kept: true })
      await asking
      expect(askSpy).toHaveBeenCalledWith('s-btw', 'why this approach?', expect.any(AbortSignal))
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer', pending: false })
      expect(FakeChatWebSocket.instances).toHaveLength(0)
      expect(stream.messages.value).toHaveLength(0)
    } finally {
      listSpy.mockRestore()
      askSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // The case the command exists for: the conversation's turn is still running,
  // where a sent line would have been steered into the model's conversation.
  it('asks a /btw line mid-turn without steering the running turn', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-2', status: 'answered', question: 'why that file first?', response: 'it is the entry point', kept: true },
    )
    const steerSpy = vi.spyOn(forebrainApi, 'runInput')
    const queueSpy = vi.spyOn(forebrainApi, 'runQueuedInput')
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's-btw-run'
      await nextTick()
      const pendingSend = stream.send('fix the login bug')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 's-btw-run' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-btw', session_id: 's-btw-run' })
      expect(stream.isStreaming.value).toBe(true)
      // The turn's own socket and the observer that follows the conversation.
      const sockets = FakeChatWebSocket.instances.length

      await stream.send('/btw why that file first?')
      expect(steerSpy, 'the side question is not steered into the turn').not.toHaveBeenCalled()
      expect(queueSpy, 'nor queued behind it').not.toHaveBeenCalled()
      expect(askSpy).toHaveBeenCalledWith('s-btw-run', 'why that file first?', expect.any(AbortSignal))
      expect(FakeChatWebSocket.instances, 'a side question opens no socket of its own').toHaveLength(sockets)
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why that file first?', answer: 'it is the entry point' })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-btw',
        session_id: 's-btw-run',
        text: 'done',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingSend
      // The thread holds the turn's two rows and none of the side question.
      expect(stream.messages.value).toHaveLength(2)
      expect(stream.messages.value.map((message) => message.content)).not.toContain('it is the entry point')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      listSpy.mockRestore()
      askSpy.mockRestore()
      steerSpy.mockRestore()
      queueSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // The guard against a stale snapshot is about sends that came after the
  // snapshot was requested. A send that finished before it is already in the
  // history the snapshot reads, so returning to that session must load it.
```
<!-- END EDIT stream-test -->

**Verify**:

```bash
cd frontend && pnpm test -- src/composables/useChatStream.test.ts     # 234 passed
pnpm typecheck                                                        # exit 0，无输出
```

### Step 5: 文案与"＋"菜单

<!-- BEGIN EDIT locale-zh frontend/src/locales/index.ts -->
**Find**（在 `frontend/src/locales/index.ts` 中恰好出现一次）：

```ts
  'chat.plusGoal': '目标',
```

**Replace with**：

```ts
  'chat.plusGoal': '目标',
  'chat.plusBtw': '旁路提问',
  'chat.btw.title': '旁路提问',
  'chat.btw.answering': '回答中…',
  'chat.btw.usage': '用法：/btw <你的问题>',
  'chat.btw.empty': '还没有旁路提问。',
  'chat.btw.cancelled': '旁路提问已取消。',
  'chat.btw.cleared': '旁路提问已清空',
  'chat.btw.copied': '已复制到剪贴板',
  'chat.btw.newer': '条较新',
  'chat.btw.earlier': '较早的提问',
  'chat.btw.later': '较晚的提问',
  'chat.btw.earlierMore': '条更早',
  'chat.btw.copy': '复制回答',
  'chat.btw.clear': '清空旁路提问',
```
<!-- END EDIT locale-zh -->

<!-- BEGIN EDIT locale-en frontend/src/locales/index.ts -->
**Find**（在 `frontend/src/locales/index.ts` 中恰好出现一次）：

```ts
  'chat.plusGoal': 'Goal',
```

**Replace with**：

```ts
  'chat.plusGoal': 'Goal',
  'chat.plusBtw': 'Side question',
  'chat.btw.title': 'Side question',
  'chat.btw.answering': 'Answering…',
  'chat.btw.usage': 'Usage: /btw <your question>',
  'chat.btw.empty': 'No side questions yet.',
  'chat.btw.cancelled': 'The side question was cancelled.',
  'chat.btw.cleared': 'Side questions cleared',
  'chat.btw.copied': 'Copied to clipboard',
  'chat.btw.newer': 'newer',
  'chat.btw.earlier': 'Earlier question',
  'chat.btw.later': 'Later question',
  'chat.btw.earlierMore': 'earlier',
  'chat.btw.copy': 'Copy the answer',
  'chat.btw.clear': 'Clear the side questions',
```
<!-- END EDIT locale-en -->

<!-- BEGIN EDIT plus-option frontend/src/components/chat/ComposerPlusMenu.vue -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.vue` 中恰好出现一次）：

```vue
      <button v-if="!subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-goal" @click="insert('/goal ')">
        <Target class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusGoal') }}</b>
      </button>
```

**Replace with**：

```vue
      <button v-if="!subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-goal" @click="insert('/goal ')">
        <Target class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusGoal') }}</b>
      </button>
      <!-- A side question (/btw, plan 542): asked beside the conversation
           without interrupting it. The composer's "/" lists skills only
           (owner, 2026-11-26), so this is where the command is offered. -->
      <button v-if="!subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-btw" @click="insert('/btw ')">
        <Lightbulb class="size-3.5 shrink-0" aria-hidden="true" />
        <b>{{ t('chat.plusBtw') }}</b>
      </button>
```
<!-- END EDIT plus-option -->

<!-- BEGIN EDIT plus-import frontend/src/components/chat/ComposerPlusMenu.vue -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.vue` 中恰好出现一次）：

```vue
import { AtSign, Info, Paperclip, Plus, Slash, Sparkles, Target } from 'lucide-vue-next'
```

**Replace with**：

```vue
import { AtSign, Info, Lightbulb, Paperclip, Plus, Slash, Sparkles, Target } from 'lucide-vue-next'
```
<!-- END EDIT plus-import -->

<!-- BEGIN EDIT plus-test frontend/src/components/chat/ComposerPlusMenu.test.ts -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.test.ts` 中恰好出现一次）：

```ts
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
```

**Replace with**：

```ts
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-btw"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
```
<!-- END EDIT plus-test -->

`/btw` 这一项和 `/goal` 一样带 `v-if="!subagentView"`：旁路提问属于整个对话，不在子 agent 的
"＋"里。

**Verify**:

```bash
cd frontend && pnpm test -- src/components/chat/ComposerPlusMenu.test.ts     # 4 passed
pnpm typecheck                                                                # exit 0，无输出
```

### Step 6: web 页面挂载

<!-- BEGIN EDIT view-import frontend/src/views/ChatView.vue -->
**Find**（在 `frontend/src/views/ChatView.vue` 中恰好出现一次）：

```vue
import AutoContinueBanner from '@/components/chat/AutoContinueBanner.vue'
```

**Replace with**：

```vue
import AutoContinueBanner from '@/components/chat/AutoContinueBanner.vue'
import BtwPanel from '@/components/chat/BtwPanel.vue'
```
<!-- END EDIT view-import -->

<!-- BEGIN EDIT view-destructure frontend/src/views/ChatView.vue -->
**Find**（在 `frontend/src/views/ChatView.vue` 中恰好出现一次）：

```vue
  send,
  switchMode,
  choose,
  editLastQueuedMessage,
  cancel,
  sendPendingSteersAfterInterrupt,
  loadMessages,
  loadOlderMessages,
  olderLoading,
  olderExhausted,
  switchToSession,
  resetForNewChat,
  rebindSessionObserver,
} = useChatStream()
```

**Replace with**：

```vue
  send,
  switchMode,
  choose,
  editLastQueuedMessage,
  cancel,
  sendPendingSteersAfterInterrupt,
  loadMessages,
  loadOlderMessages,
  olderLoading,
  olderExhausted,
  switchToSession,
  resetForNewChat,
  rebindSessionObserver,
  sideQuestions,
} = useChatStream()
```
<!-- END EDIT view-destructure -->

<!-- BEGIN EDIT view-mount frontend/src/views/ChatView.vue -->
**Find**（在 `frontend/src/views/ChatView.vue` 中恰好出现一次）：

```vue
            <AutoContinueBanner :state="autoContinueForView('')" @cancel="cancelAutoContinue('')" />
```

**Replace with**：

```vue
            <AutoContinueBanner :state="autoContinueForView('')" @cancel="cancelAutoContinue('')" />
            <!-- A side question (/btw, plan 542) and its answer: above the
                 composer, never in the thread, the way the terminal draws it. -->
            <BtwPanel :store="sideQuestions" />
```
<!-- END EDIT view-mount -->

`ChatView.test.ts` 的 mock 要跟着多一项，否则那 72 个用例全挂（见 Current state）：

<!-- BEGIN EDIT view-test-vue-import frontend/src/views/ChatView.test.ts -->
**Find**（在 `frontend/src/views/ChatView.test.ts` 中恰好出现一次）：

```ts
import { nextTick } from 'vue'
```

**Replace with**：

```ts
import { nextTick, type Ref } from 'vue'
```
<!-- END EDIT view-test-vue-import -->

<!-- BEGIN EDIT view-test-type-import frontend/src/views/ChatView.test.ts -->
**Find**（在 `frontend/src/views/ChatView.test.ts` 中恰好出现一次）：

```ts
import type { TimelineBlock } from '@/composables/useChatStream'
```

**Replace with**：

```ts
import type { TimelineBlock } from '@/composables/useChatStream'
import type { SideQuestions } from '@/composables/useSideQuestions'
```
<!-- END EDIT view-test-type-import -->

<!-- BEGIN EDIT view-test-mock-type frontend/src/views/ChatView.test.ts -->
**Find**（在 `frontend/src/views/ChatView.test.ts` 中恰好出现一次）：

```ts
  const f = fake as {
    sessionId: unknown
```

**Replace with**：

```ts
  const f = fake as {
    sessionId: unknown
    sideQuestions: unknown
```
<!-- END EDIT view-test-mock-type -->

<!-- BEGIN EDIT view-test-mock frontend/src/views/ChatView.test.ts -->
**Find**（在 `frontend/src/views/ChatView.test.ts` 中恰好出现一次）：

```ts
  f.olderLoading = ref(false)
  f.olderExhausted = ref(false)
  return {
    ...actual,
    useChatStream: () => ({
      sessionId: f.sessionId,
      mode: ref('agent'),
      modePhase: ref(''),
      plan: ref(null),
      answer: ref(''),
```

**Replace with**：

```ts
  f.olderLoading = ref(false)
  f.olderExhausted = ref(false)
  // The conversation's side questions (/btw, plan 542) are the real store, on
  // the same session ref: a case drives them through f.sideQuestions.
  const { useSideQuestions } = await import('@/composables/useSideQuestions')
  f.sideQuestions = useSideQuestions({ sessionId: f.sessionId as Ref<string | null> })
  return {
    ...actual,
    useChatStream: () => ({
      sessionId: f.sessionId,
      mode: ref('agent'),
      modePhase: ref(''),
      plan: ref(null),
      answer: ref(''),
      sideQuestions: f.sideQuestions,
```
<!-- END EDIT view-test-mock -->

<!-- BEGIN EDIT view-test frontend/src/views/ChatView.test.ts -->
**Find**（在 `frontend/src/views/ChatView.test.ts` 中恰好出现一次）：

```ts
describe('ChatView subagent drawer', () => {
```

**Replace with**：

```ts
// The /btw panel (plan 542): above the composer, never in the thread, drawn
// from the conversation's own side-question store.
describe('ChatView side question panel', () => {
  afterEach(() => vi.restoreAllMocks())

  it('draws a side question and its answer above the composer, and closes on request', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-1', status: 'answered', question: 'why this approach?', response: 'a side answer', kept: true },
    )
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)

    const store = fake.sideQuestions as SideQuestions
    await store.ask('why this approach?')
    await nextTick()
    const panel = wrapper.get('[data-testid="btw-panel"]')
    expect(panel.text()).toContain('/btw why this approach?')
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer' })
    // Nothing of it entered the thread.
    expect((fake as { messages: { value: unknown[] } }).messages.value).toHaveLength(0)

    await wrapper.get('[data-testid="btw-close"]').trigger('click')
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatView subagent drawer', () => {
```
<!-- END EDIT view-test -->

**Verify**:

```bash
cd frontend && pnpm test -- src/views/ChatView.test.ts     # 73 passed
pnpm typecheck                                             # exit 0，无输出
```

### Step 7: VS Code 面板挂载

<!-- BEGIN EDIT vscode-import editors/vscode/webview/src/App.vue -->
**Find**（在 `editors/vscode/webview/src/App.vue` 中恰好出现一次）：

```vue
import PlanApprovalDock from '@/components/chat/PlanApprovalDock.vue'
```

**Replace with**：

```vue
import PlanApprovalDock from '@/components/chat/PlanApprovalDock.vue'
import BtwPanel from '@/components/chat/BtwPanel.vue'
```
<!-- END EDIT vscode-import -->

<!-- BEGIN EDIT vscode-destructure editors/vscode/webview/src/App.vue -->
**Find**（在 `editors/vscode/webview/src/App.vue` 中恰好出现一次）：

```vue
  runtimeStatus, send, cancel, switchMode, switchToSession, resetForNewChat,
  subagents, subagentCallTasks, subagentNow, subagentPendingInput,
```

**Replace with**：

```vue
  runtimeStatus, send, cancel, switchMode, switchToSession, resetForNewChat,
  sideQuestions,
  subagents, subagentCallTasks, subagentNow, subagentPendingInput,
```
<!-- END EDIT vscode-destructure -->

<!-- BEGIN EDIT vscode-mount editors/vscode/webview/src/App.vue -->
**Find**（在 `editors/vscode/webview/src/App.vue` 中恰好出现一次）：

```vue
    <ComposerBar
      v-show="!exitPlanPending && !batchGate"
      ref="composerRef"
```

**Replace with**：

```vue
    <!-- A side question (/btw, plan 542) and its answer: above the composer,
         never in the thread — the panel the web page mounts too. -->
    <BtwPanel :store="sideQuestions" />
    <ComposerBar
      v-show="!exitPlanPending && !batchGate"
      ref="composerRef"
```
<!-- END EDIT vscode-mount -->

<!-- BEGIN EDIT vscode-test editors/vscode/webview/src/App.test.ts -->
**Find**（在 `editors/vscode/webview/src/App.test.ts` 中恰好出现一次）：

```ts
  it('parks the plan approval where the input is, and gives the input back after', async () => {
```

**Replace with**：

```ts
  it('asks a /btw line beside the conversation: no run starts, and the panel above the composer shows the answer', async () => {
    // What the side-questions routes answer (plan 540's shape, snake_case on
    // the wire): the ask settles at once, the record holds what was kept.
    routes.push(
      { prefix: '/api/chat/sessions/s-9/side-questions', method: 'POST', body: { id: 'o-1', status: 'answered', question: '为什么这样做？', response: 'a side answer', kept: true } },
      { prefix: '/api/chat/sessions/s-9/side-questions', body: { exchanges: [{ question: '为什么这样做？', answer: 'a side answer' }] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: '/btw 为什么这样做？' })
    await settle()

    const ask = lastFrame<HttpFrame>((frame) => frame.method === 'http' && String(frame.params?.path ?? '').endsWith('/side-questions'))
    expect(ask, 'the question goes to the side-questions route').toBeTruthy()
    expect(ask!.params.method.toUpperCase()).toBe('POST')
    const startRuns = fakeHost.posted.filter(
      (frame) => frame.method === 'ws.send' && String((frame as WsSendFrame).params.data).includes('start_run'),
    )
    expect(startRuns, 'a side question starts no run').toHaveLength(0)
    const panel = wrapper.get('[data-testid="btw-panel"]')
    expect(panel.text()).toContain('/btw 为什么这样做？')
    expect(panel.text()).toContain('a side answer')

    // Closing is only closing: a bare /btw reads the kept answer back.
    await wrapper.get('[data-testid="btw-close"]').trigger('click')
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: '/btw' })
    await settle()
    expect(wrapper.get('[data-testid="btw-panel"]').text()).toContain('a side answer')
  })

  it('parks the plan approval where the input is, and gives the input back after', async () => {
```
<!-- END EDIT vscode-test -->

**Verify**:

```bash
cd editors/vscode/webview && pnpm test      # 193 passed
pnpm typecheck                              # exit 0，无输出
```

### Step 8: 整体门禁

```bash
cd frontend && pnpm typecheck && pnpm test          # 类型检查空；1932 passed
cd ../editors/vscode/webview && pnpm typecheck && pnpm test   # 类型检查空；193 passed
```

House rule：只跑 diff 能触及的 e2e spec。本计划动了 `ChatView.vue` 与 "＋"菜单，所以跑这三个：

```bash
FOREBRAIN_E2E_SPEC="e2e/chat-composer.spec.ts e2e/subagent-drawer.spec.ts e2e/skill-workshop.spec.ts" scripts/acceptance/web_e2e.sh
```

`subagent-drawer.spec.ts:309` 断言子 agent 抽屉的"＋"里没有 `plus-goal`——`plus-btw` 也带同一个
`v-if`，所以同样是 0。

## Test plan

- 新增测试：
  - `useSideQuestions.test.ts`（13 个）：行解析（含 `/btwfoo` 不算）；提问后面板立刻打开、答案取代
    转圈；只保留答案，失败 / 取消 / busy 各显示自己的句子；翻看与边界；收养在途的问题并轮询到它
    落地、落地后停止轮询；不带参数的 `/btw`；清空；请求本身失败；切换会话后面板换主人、不撤回
    上一条；**面板关闭时中止本页自己的请求、收养的提问不中止**；没有会话时什么都不问；复制。
  - `BtwPanel.test.ts`（6 个）：关着时不画；问题 → 回答中 → 答案，以及复制/清空按钮何时出现；
    5 条更早的问答与计数；翻看、复制、清空；说明按原样显示、不带参数的 `/btw` 显示用法；关闭。
  - `useChatStream.test.ts`（+2）：`/btw` 不开 socket、不进 thread；**一轮进行中**问 `/btw` 既不
    steer 也不排队，那一轮的 socket 不受影响，thread 里没有旁路回答。
  - `ChatView.test.ts`（+1）：面板在 composer 上方出现、答案可读、thread 里没有、可关闭。
  - `App.test.ts`（+1，VS Code）：`/btw` 走 `side-questions` 的 POST、没有 `start_run`、面板
    显示答案；关掉后不带参数的 `/btw` 从记录里读回答案。
  - `ComposerPlusMenu.test.ts`：既有的两个用例多断言一项 `plus-btw`。
- 结构上照抄的既有测试：`AutoContinueBanner.test.ts`（横幅类组件）、
  `PeerMessageCard.test.ts`（`vi.mock('@repo/elements/message')`）、`useChatStream.test.ts` 里
  "renders a slash reply as a system notice…" 与 "a send that starts after a session switch…" 的
  socket 夹具、`App.test.ts` 的 "says why a turn was refused…"。
- 红 Case（dry run 时各自验过，执行时不必重做）：去掉 `send()` 里的拦截 → 两个 `/btw` 的 stream
  用例失败（"no socket opens for a side question: got 1"）；把正则放宽成 `^/btw` →
  "is not this command for anything else" 失败；去掉 `App.vue` 的 `<BtwPanel>` → VS Code 用例
  "Unable to get [data-testid="btw-panel"]"；去掉 `ask('')` 里清空 `live` 的那一行 →
  BtwPanel 的用法用例失败；让通知条目也能复制 → 同一个用例在 `btw-copy` 上失败；让 `close()`
  不再调用 `withdraw()` → "takes the question back when the panel closes…" 失败。
- 验证：`frontend` 的 `pnpm typecheck && pnpm test`；`editors/vscode/webview` 的
  `pnpm typecheck && pnpm test`；点名三个 e2e spec。
- **手工验证（需要真实模型与运行中的 gateway，dry run 没做）**：
  1. web 上起一个会跑一会儿的任务，agent 干活时在 composer 输入 `/btw 你为什么先改这个文件`。
     预期：不打断那一轮；composer 上方出现面板，"回答中…"变成答案；thread 里没有这段问答。
  2. 紧接着再问一句带指代的（`/btw 那第二种呢`），回答接得上。
  3. **答案到来前点关闭**——这条提问被撤回（之后不会再出现）；刷新页面，`/btw`（不带参数）能
     读回之前保留的问答。
  4. "＋" → "旁路提问"，composer 里出现 `/btw `。
  5. 在 VS Code 的面板里重复 1–4；提问之后立刻切到别的编辑器标签再切回来（webview 被重建），
     还在回答的提问继续，答案出现在恢复后的面板里；`/btw` 仍能读回记录。
  6. 中文界面下文案是中文。

## Done criteria

ALL must hold:

- [ ] `cd frontend && pnpm typecheck` exit 0；`pnpm test` 全过（215 个文件、1932 个用例）
- [ ] `cd editors/vscode/webview && pnpm typecheck` exit 0；`pnpm test` 全过（13 个文件、193 个用例）
- [ ] `grep -c 'parseSideQuestionLine(userMessage)' frontend/src/composables/useChatStream.ts` 输出 `1`
- [ ] `grep -c 'sideQuestions' frontend/src/composables/useChatStream.ts` 不少于 `4`
- [ ] `grep -c 'side-questions' frontend/src/lib/api.ts` 输出 `3`
- [ ] `grep -c '<BtwPanel :store="sideQuestions" />' frontend/src/views/ChatView.vue editors/vscode/webview/src/App.vue` 每个文件都是 `1`
- [ ] `grep -c "records.filter((record) => record.category === 'skill')" frontend/src/components/ForebrainPromptTextarea.vue` 输出 `1`（`/` 菜单的规则没被改动）
- [ ] `FOREBRAIN_E2E_SPEC="e2e/chat-composer.spec.ts e2e/subagent-drawer.spec.ts e2e/skill-workshop.spec.ts" scripts/acceptance/web_e2e.sh` exit 0
- [ ] `git status --porcelain` 列出的文件都在 Scope 的 In scope 列表里，没有 `dist`
- [ ] `plans/README.md` 状态行已更新

## STOP conditions

遇到下面任何一种，停下来报告，不要自己想办法：

- Drift check 的前提不成立：计划 540 还没落地（`side-questions` 的路由不到三条），或任何一条内容
  锚对不上，或两个新文件已经存在。
- 你发现自己要改 `ForebrainPromptTextarea.vue` 的 `/` 菜单过滤器，或者要给 chat socket 加一个
  op——前者是 owner 的决定，后者是计划 540 明确不走的路。
- `ChatView.test.ts` 的 mock 需要改动的内容超出本计划给出的那几行（说明 `useChatStream` 的返回
  值在漂移检查之后又变了）。
- 任何一步的 Verify 失败两次（第一次可以按计划原文重做一遍；第二次还失败就停）。
- e2e 的三个 spec 里有失败：先确认它在基线上是否同样失败，再报告；不要改 spec。

## Maintenance notes

- **拦截点是 `send()` 的第一件事。** 以后在 `send()` 里加"发送前的处理"时，旁路提问的拦截要留在
  最前面——任何一步先执行（取消自动续跑、开 socket、排进队列）都会让一条 `/btw` 变成别的东西。
- **轮询是拉模型的补丁。** 引擎落地一条旁路回答时没有推送（WS 的 run-event 总线是按 run 组织
  的，旁路提问不是 run）。如果以后给旁路回答加了事件，`useSideQuestions` 的轮询
  （`SIDE_QUESTION_POLL_MS`）可以换成订阅；在那之前，只有"有一条在途且不是本页在等"时才轮询，
  开销可以忽略。
- **撤回靠的是 HTTP 请求的 ctx。** gateway 的 handler 把 `r.Context()` 交给引擎的端口，所以
  "关掉面板 → 中止请求 → 引擎判为取消"不需要第四条路由。这也意味着任何让请求断掉的事都会撤回
  提问：浏览器刷新页面、网络断开。VS Code 里请求在扩展宿主里，webview 重建不影响它。
- **`close()` 不只是关。** 以后给面板加别的关闭路径（点面板外面、Esc），都要走 `store.close()`，
  否则本页的提问会一直在后台等到答案。
- **`ChatView.test.ts` 的 mock 是手写的返回对象**：`useChatStream` 的返回值每加一项，它都要跟着
  加，否则整个文件的用例一起挂。
- **`<script setup>` 里不能有 `export`**；组件想导出常量就放到 composable 或单独的 `.ts`。
- **评审时盯这几处**：`parseSideQuestionLine` 的正则（`/btwfoo` 不是命令）；`send()` 里拦截的
  位置；`settle` 的去重与"取消不重开"；`ask('')` 清空 `live` 的那一行；`withdraw()` 只中止本页
  自己的请求；`canCopy` 不含通知条目；"＋"菜单那一项的 `v-if="!subagentView"`；`en` 与 `zh`
  的键一一对应。
- **明确推迟的**：
  - **`/btw` 的浏览器 e2e spec**：需要一个可控的模型应答；等 e2e 夹具有了统一的假模型再补。
  - **在面板里把这条问答带进一个分支继续**（Claude Code 的 `f`）：同计划 540、541，需要三端共用的
    引擎原语。
  - **VS Code 扩展宿主一侧的 `/btw`**（例如 `chatParticipant.ts` 的 slash 命令）：那个文件现在只是
    一个回显的占位。
  - **忙碌提示**（Claude Code 忙 30 秒后提示 `/btw`）：等三端面板都落地后再定。
