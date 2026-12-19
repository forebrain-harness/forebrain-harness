# Plan 542: web 与 VS Code 的 `/btw`——共用的客户端，composer 上方的面板

- **Generated and delivered by**: zcode-start-plan-global/GLM-5.4@max
- **Review rounds**: 0
- **Last review conclusion**: none

> **Executor instructions**: Follow this plan step by step. Run every
> verification command and confirm the expected result before moving to the
> next step. If anything in the "STOP conditions" section occurs, stop and
> report — do not improvise. When done, update the status row for this plan
> in `plans/README.md` — unless a reviewer dispatched you and told you they
> maintain the index.
>
> **Drift check (run first)**: 本计划依赖 `plans/540-btw-side-question-engine.md`
> 的三条 REST 路由——先确认 540 已落地（`grep -c 'side-questions' pkg/gateway/api_routes.go`
> 输出 `3`），再跑 `git diff --stat d2164956..HEAD -- frontend/src editors/vscode`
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
> grep -c "if (frame.type === 'rpcCancel' || frame.type !== 'rpc') return;" editors/vscode/src/webviewRpc.ts                    # 实测 1（当前会吞掉取消，本计划改掉）
> grep -c 'const RPC_TIMEOUT_MS = 60_000' editors/vscode/src/appServer.ts                                                       # 实测 1
> grep -c '              <ComposerPlusMenu :disabled="composerLocked" @insert=' editors/vscode/webview/src/components/ComposerBar.vue # 实测 1
> ls frontend/src/composables/useSideQuestions.ts frontend/src/composables/useSideQuestions.test.ts frontend/src/components/chat/BtwPanel.vue frontend/src/components/chat/BtwPanel.test.ts 2>&1 | grep -c 'No such file' # 实测 4（两个生产文件、两个测试文件都还不存在）
> ```

## Status

- **Priority**: P1
- **Effort**: L
- **Risk**: MED——拦截发生在 `send()` 里，是每一条消息的必经之路；`useChatStream.ts` 有七千多行，
  `ChatView.test.ts` 用手写的返回对象替换了它。
- **Depends on**: plans/540-btw-side-question-engine.md（REST 路由与引擎）。与
  `plans/541-btw-tui-panel.md` 无依赖，可以并行。
- **Category**: direction
- **Planned at**: commit `d2164956`（dev），2026-12-19（review 1 后重钉基线）
- **Review 1（2026-12-19）修订**：VS Code 的取消必须穿过 webview RPC → 扩展宿主 →
  app-server，宿主 60 秒超时也取消实际 HTTP 请求；`send()` 使用本次 `sendSession`；客户端
  single-flight，POST 失败先读快照再决定失败或收养轮询；kept 答案重读快照，不按文本去重；
  `/btw` 能力只在 ChatView 与 VS Code 开启，Workshop 保持原路径；修正完成判据的 3/4 行计数，
  真实 webview reload 成为强制验收。**终审结果见 Review 3。**
- **Review 2（2026-12-19）修订**：webview RPC 全链增加 generation，避免 reload 后数字 ID 碰撞串响应／
  串取消；kept 协调先释放 waiting 再读快照，保留另一页新在途；DELETE 使旧 GET 失效；浏览器 POST
  改为 665 秒；VS Code App 测试按 POST 筛选；补 Node 测试的 assert、transport 的值 import、真实
  子进程取消夹具与三层 generation 回归。
- **Review 3（2026-12-19，定点实跑 PASS）**：generation 改为 `crypto.randomUUID()`，`refresh` 用
  `ok/stale/error` 三态避免旧确认读覆盖新状态或 DELETE；真实 `vi.resetModules()`、24/24 store、
  API timeout、webview 36/36、transport 25/25、宿主 179 PASS/1 SKIP、三端 typecheck 全过。
  最后一个测试时序问题仅在测试内用 `firstReadStarted` 保证 settle 先读、bare 后读，生产代码不再改。
- **原稿 dry run（2026-12-19，`git archive 69b3e3d5` 的干净导出树，零工作区写入；三份计划按文档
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
| VS Code panel tests  | `pnpm test`（在 `editors/vscode/webview/`） | 全过 |
| VS Code panel types  | `pnpm typecheck`（在 `editors/vscode/webview/`） | exit 0，无输出 |
| VS Code host deps  | `cd editors/vscode && npm install` | exit 0 |
| VS Code host tests  | `npm test`（在 `editors/vscode/`） | 全过 |
| VS Code host types  | `npm run typecheck`（在 `editors/vscode/`） | exit 0，无输出 |
| One file  | `pnpm test -- src/composables/useSideQuestions.test.ts` | 全过 |

## Scope

**In scope**（只改这些文件）：

- `frontend/src/composables/useSideQuestions.ts`（新建）、`useSideQuestions.test.ts`（新建）
- `frontend/src/components/chat/BtwPanel.vue`（新建）、`BtwPanel.test.ts`（新建）
- `frontend/src/lib/api.ts`、`frontend/src/lib/api.test.ts`
- `frontend/src/composables/useChatStream.ts`、`useChatStream.test.ts`
- `frontend/src/components/chat/ComposerPlusMenu.vue`、`ComposerPlusMenu.test.ts`
- `frontend/src/locales/index.ts`
- `frontend/src/views/ChatView.vue`、`ChatView.test.ts`
- `editors/vscode/webview/src/App.vue`、`App.test.ts`
- `editors/vscode/webview/src/transport.ts`、`transport.test.ts`
- `editors/vscode/webview/src/components/ComposerBar.vue`
- `editors/vscode/src/appServer.ts`、`appServer.test.ts`
- `editors/vscode/src/webviewRpc.ts`、`webviewRpc.test.ts`
- `editors/vscode/src/testing/appServerChild.cjs`
- `plans/README.md`（状态行）

**Out of scope**（不要碰，哪怕看起来相关）：

- `frontend/src/components/ForebrainPromptTextarea.vue`——`/` 菜单只列 skill 是 owner 的决定
  （2026-11-26）；给 `/btw` 加入口的位置是 "＋"菜单。
- `pkg/appserver/**`——`$/cancelRequest` 已经存在并有 `TestRPCCancelCancelsInFlightRequest`，
  本计划只把 VS Code 宿主接上它；不改 Go。
- `editors/vscode/src/**` 除 Scope 点名的五个文件——取消链只需要 `AppServerLink`、`WebviewRpc`
  与它们的测试／夹具。
- `frontend/src/views/WorkshopView.vue`——`useChatStream()` 默认不开启旁路提问，共享 `send`
  保持原路径；`ComposerPlusMenu` 的入口也默认关闭。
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
   * Aborting `signal` withdraws the question. The 665s client cap leaves the
   * engine time to return its own 660s deadline instead of cancelling early.
   */
  sideQuestionAsk(sessionId: string, question: string, signal?: AbortSignal) {
    return api
      .post<SideQuestionOutcome>(`/chat/sessions/${encodeURIComponent(sessionId)}/side-questions`, { question }, { signal, timeout: 665_000 })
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

<!-- BEGIN EDIT api-timeout-test frontend/src/lib/api.test.ts -->
**Find**（在 `frontend/src/lib/api.test.ts` 中恰好出现一次）：

```ts
/**
 * Reads made at the same moment are one read. Several pages mount together on
```

**Replace with**：

```ts
describe('side questions', () => {
  const original = axios.defaults.adapter
  afterEach(() => { axios.defaults.adapter = original })

  it('leaves the engine time to return its own 660s deadline', async () => {
    let timeout: number | undefined
    axios.defaults.adapter = async (config) => {
      timeout = config.timeout
      return {
        data: { id: 'o-1', status: 'answered', question: 'why?', response: 'ok', kept: true },
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
      }
    }
    await forebrainApi.sideQuestionAsk('s 1', 'why?')
    expect(timeout).toBe(665_000)
  })
})

/**
 * Reads made at the same moment are one read. Several pages mount together on
```
<!-- END EDIT api-timeout-test -->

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
  /** Engine in-flight/outcome id when known; question text is not an id. */
  id?: string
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
const SIDE_QUESTION_POLL_FAILURE_LIMIT = 5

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
export function useSideQuestions({ sessionId, enabled = true }: { sessionId: Ref<string | null>; enabled?: boolean }) {
  const { t } = useI18n()
  const state = reactive<SideQuestionsState>({ open: false, view: 0, notice: '' })
  /** The exchanges the engine kept, oldest first, as its record last read. */
  const exchanges = ref<SideExchangeRecord[]>([])
  const activeSessionId = ref(String(sessionId.value ?? '').trim())
  /** The question on screen ahead of the kept ones: the one just asked, or one
   *  the engine did not keep. Null once its answer is kept. */
  const live = ref<SideQuestionEntry | null>(null)
  // The question this page asked and is still waiting on, with what withdraws
  // it. Null for a question another page asked, or this one before a reload:
  // that one is only seen through the record.
  let waiting: { sessionId: string; question: string; controller: AbortController } | null = null
  let poll: ReturnType<typeof setInterval> | null = null
  let pollReading = false
  let refreshEpoch = 0
  let refreshFailures = 0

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
    // Only an adopted question needs polling. The interval never overlaps its
    // own reads, and a permanently failing gateway does not create a request
    // every 1.5 seconds forever.
    const foreign = live.value?.pending === true && waiting === null && refreshFailures < SIDE_QUESTION_POLL_FAILURE_LIMIT
    if (foreign && !poll) {
      poll = setInterval(() => {
        if (pollReading) return
        pollReading = true
        void refresh().finally(() => { pollReading = false })
      }, SIDE_QUESTION_POLL_MS)
    }
    if (!foreign) stopPolling()
  }

  function adopt(sessionIdNow: string) {
    return sessionIdNow === activeSessionId.value
  }

  function bind(sessionIdNow: string) {
    if (sessionIdNow === activeSessionId.value) return
    // The old request is not aborted when its conversation leaves the screen;
    // its controller is forgotten so a late response cannot settle the new one.
    waiting = null
    activeSessionId.value = sessionIdNow
    live.value = null
    exchanges.value = []
    state.open = false
    state.view = 0
    state.notice = ''
    refreshEpoch++
    refreshFailures = 0
    stopPolling()
  }

  /** Re-read the record for the panel's explicit target conversation. A stale
   * result is not an error: a newer read or DELETE owns the state now. */
  async function refresh(): Promise<'ok' | 'stale' | 'error'> {
    const sid = activeSessionId.value
    if (!sid) return 'stale'
    const epoch = ++refreshEpoch
    try {
      const snap = await forebrainApi.sideQuestions(sid)
      if (!adopt(sid) || epoch !== refreshEpoch) return 'stale'
      const recovered = refreshFailures > 0
      refreshFailures = 0
      if (recovered) state.notice = ''
      exchanges.value = Array.isArray(snap?.exchanges) ? snap.exchanges : []
      const inFlight = String(snap?.inFlight?.question ?? '').trim()
      if (inFlight && waiting === null) {
        live.value = { id: String(snap.inFlight?.id ?? ''), question: inFlight, answer: '', pending: true, notice: false }
      } else if (!inFlight && live.value?.pending === true && waiting === null) {
        live.value = null
      }
      if (state.view >= entries.value.length) state.view = 0
      syncPolling()
      return 'ok'
    } catch (err) {
      if (adopt(sid) && epoch === refreshEpoch) {
        refreshFailures++
        state.notice = getErrorMessage(err)
        syncPolling()
      }
      return 'error'
    }
  }

  /** Record how the engine settled this page's own request. */
  async function settle(out: SideQuestionOutcome): Promise<void> {
    const sid = activeSessionId.value
    const question = String(out.question ?? '').trim()
    if (out.kept === true) {
      // The engine records before answering. Reloading is the only de-duping:
      // two identical exchanges are separate records, never a text collision.
      const result = await refresh()
      if (!adopt(sid)) return
      if (result === 'stale') return
      // waiting was released before this refresh, so another page's new
      // in-flight row may already have been adopted. Never clear that pending
      // entry just because this page's own answer was kept.
      const adoptedPending = result === 'ok' && live.value?.pending === true
      if (!adoptedPending) live.value = null
      if (result === 'error' && !adoptedPending) {
        // A response arrived but its confirmation read failed: keep the answer
        // visible locally rather than dropping it with the failed refresh.
        live.value = { id: out.id, question, answer: String(out.response ?? ''), pending: false, notice: false }
      }
    } else {
      live.value = {
        id: out.id,
        question,
        answer: String(out.response ?? '') || t('chat.btw.cancelled'),
        pending: false,
        // answered && !kept is a cut-off answer, still markdown and copyable;
        // failed/synthetic/cancelled/busy are notices instead.
        notice: out.status !== 'answered',
      }
    }
    state.view = 0
    state.notice = ''
    if (out.status !== 'cancelled') state.open = true
    syncPolling()
  }

  /**
   * Ask one side question, or — with none — open the panel. targetSessionId is
   * the session this submission addressed (the route may be one tick ahead of
   * useChatStream's ref); the panel binds to it without mutating that owner ref.
   */
  async function ask(question: string, targetSessionId?: string): Promise<boolean> {
    const sid = String(targetSessionId ?? sessionId.value ?? '').trim()
    if (!sid) {
      bind('')
      state.open = true
      state.notice = t('chat.btw.noSession')
      return false
    }
    bind(sid)
    state.notice = ''
    state.open = true
    if (!question) {
      // Bare /btw never clears a pending entry. It reopens it and refreshes the
      // record; usage appears only when there is really nothing to show.
      if (!live.value?.pending) live.value = null
      await refresh()
      if (!adopt(sid)) return true
      if (entries.value.length === 0) state.notice = t('chat.btw.usage')
      state.view = 0
      return true
    }
    // Client-side single-flight protects the controller as well as the engine's
    // busy reply: a second submission never replaces the first one's slot.
    if (waiting || live.value?.pending) {
      state.notice = t('chat.btw.busy')
      state.view = 0
      return true
    }
    state.view = 0
    live.value = { question, answer: '', pending: true, notice: false }
    const controller = new AbortController()
    waiting = { sessionId: sid, question, controller }
    syncPolling()
    try {
      const out = await forebrainApi.sideQuestionAsk(sid, question, controller.signal)
      if (waiting?.controller !== controller) return true
      // Release this request before the confirmation read: refresh may then
      // adopt another page's in-flight question and start polling it.
      waiting = null
      await settle(out)
      syncPolling()
    } catch (err) {
      if (waiting?.controller !== controller) return true
      waiting = null
      if (controller.signal.aborted) {
        live.value = { question, answer: t('chat.btw.cancelled'), pending: false, notice: true }
        syncPolling()
        return true
      }
      // The POST may have been accepted even when its response was lost (or a
      // host proxy timed out). Read before declaring failure: an in-flight row
      // means adopt and keep polling; a kept row means show it with the error.
      const result = await refresh()
      if (!adopt(sid)) return true
      if (result === 'stale') return true
      if (result === 'ok' && live.value?.pending) {
        state.notice = ''
        syncPolling()
        return true
      }
      if (result === 'error' && live.value?.pending) {
        live.value = { question, answer: getErrorMessage(err), pending: false, notice: true }
      }
      state.notice = getErrorMessage(err)
      syncPolling()
    }
    return true
  }

  /** Drop what the conversation kept. A question still being answered is the
   *  engine's to finish and stays on screen. */
  async function clear(): Promise<void> {
    const sid = activeSessionId.value
    if (!sid) return
    // Invalidate every GET that started before the DELETE. A late pre-clear
    // response must not resurrect the exchanges it just read.
    refreshEpoch++
    try {
      await forebrainApi.sideQuestionsClear(sid)
    } catch (err) {
      state.notice = getErrorMessage(err)
      return
    }
    if (!adopt(sid)) return
    exchanges.value = []
    await refresh()
    if (!adopt(sid)) return
    // The DELETE is authoritative even if the confirmation GET failed; any
    // concurrent writer's newer record is what the successful refresh returns.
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

  watch(sessionId, (next) => {
    if (!enabled) return
    bind(String(next ?? '').trim())
    void refresh()
  })

  if (getCurrentScope()) onScopeDispose(() => {
    refreshEpoch++
    stopPolling()
  })

  return { state, entries, current, hasHistory, ask, refresh, clear, close, withdraw, show, copy }
}
```
<!-- END FILE frontend/src/composables/useSideQuestions.ts -->

几个要点，review 时对照：

- `parseSideQuestionLine` 认 `/btw` 与其后的文字（大小写不敏感，保留问题里的空格）；`/btwfoo`
  **不是**这个命令。
- `ask('')`（不带参数的 `/btw`）把没被保留的条目清掉，再读记录：面板显示正在回答的那条，或最后
  一条保留的答案；都没有就是用法。
- `settle` 在 kept outcome 到达时重读快照（引擎先记录、后应答），不按 question/answer 文本去重；
  `answered && !kept` 的 cut-off 仍是 Markdown 答案，不是 notice。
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
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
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
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'first?', answer: 'an answer' }] })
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
    let records = [{ question: 'a?', answer: 'one' }, { question: 'b?', answer: 'two' }]
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockImplementation(async () => {
      records = []
      return { ok: true }
    })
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

  it('shows why a request the engine did not accept failed', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockRejectedValue(new Error('gateway down'))
    const store = useSideQuestions({ sessionId })
    await store.ask('why?')
    expect(store.state.notice).toBe('gateway down')
    expect(store.current.value).toBeNull()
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

  it('does not replace the first pending request or its controller', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'same?', answer: 'first answer' }] })
    let release!: (out: SideQuestionOutcome) => void
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const store = useSideQuestions({ sessionId })
    const first = store.ask('same?')
    await store.ask('second?')
    expect(ask).toHaveBeenCalledTimes(1)
    expect(store.current.value).toMatchObject({ question: 'same?', pending: true })
    expect(store.state.notice).toBe('A side question is already being answered.')
    await store.ask('')
    expect(store.current.value).toMatchObject({ question: 'same?', pending: true })
    release(answered('same?', 'first answer'))
    await first
    expect(store.current.value).toMatchObject({ question: 'same?', answer: 'first answer', pending: false })
  })

  it('asks and displays on the submission\'s explicit session, even when the owner ref lags', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'new session answer' }] })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('why?', 'new session answer'))
    const store = useSideQuestions({ sessionId })
    await store.ask('why?', 's-new')
    expect(ask).toHaveBeenCalledWith('s-new', 'why?', expect.any(AbortSignal))
    expect(store.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
    expect(sessionId.value).toBe('s-1')
    sessionId.value = 's-new'
    await nextTick()
    expect(store.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
  })

  it('adopts a request whose POST response was lost, then shows the answer', async () => {
    let snap: { exchanges: SideExchangeRecord[]; inFlight?: { id: string; question: string } } = {
      exchanges: [], inFlight: { id: 'engine-1', question: 'slow?' },
    }
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => snap)
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockRejectedValue(new Error('response lost'))
    const store = useSideQuestions({ sessionId })
    await store.ask('slow?')
    expect(store.current.value).toMatchObject({ id: 'engine-1', question: 'slow?', pending: true })
    snap = { exchanges: [{ question: 'slow?', answer: 'landed' }] }
    await store.refresh()
    expect(store.current.value).toMatchObject({ question: 'slow?', answer: 'landed', pending: false })
  })

  it('keeps two identical exchanges as two entries', async () => {
    const same = { question: 'why?', answer: 'because' }
    let records = [same]
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockImplementation(async () => {
      records = [same, same]
      return answered('why?', 'because')
    })
    const store = useSideQuestions({ sessionId })
    await store.refresh()
    await store.ask('why?')
    expect(store.entries.value.map((entry) => entry.question)).toEqual(['why?', 'why?'])
    expect(store.entries.value).toHaveLength(2)
  })

  it('treats a cut-off answer as answer text rather than a notice', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue({ id: 'cut', status: 'answered', question: 'long?', response: 'cut **short**', kept: false })
    const store = useSideQuestions({ sessionId })
    await store.ask('long?')
    expect(store.current.value).toMatchObject({ answer: 'cut **short**', notice: false, pending: false })
  })

  it('does not turn /btw into a turn when no conversation exists', async () => {
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    sessionId.value = null
    const store = useSideQuestions({ sessionId })
    expect(await store.ask('why?')).toBe(false)
    expect(store.state.notice).toBe('Open a conversation before asking a side question.')
    expect(ask).not.toHaveBeenCalled()
  })

  it('adopts another page\'s in-flight question that appears during the confirmation read', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({
      exchanges: [{ question: 'own?', answer: 'own answer' }],
      inFlight: { id: 'other', question: 'other page?' },
    })
    const ask = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    await store.ask('own?')
    expect(store.current.value).toMatchObject({ id: 'other', question: 'other page?', pending: true })
    await store.ask('third?')
    expect(ask).toHaveBeenCalledTimes(1)
    expect(store.state.notice).toBe('A side question is already being answered.')
  })

  it('does not resurrect cleared history when a pre-DELETE GET lands late', async () => {
    let finishOld!: (snap: { exchanges: SideExchangeRecord[] }) => void
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => { finishOld = resolve }))
      .mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    const store = useSideQuestions({ sessionId })
    const oldRead = store.refresh()
    await store.clear()
    finishOld({ exchanges: [{ question: 'old?', answer: 'stale' }] })
    await oldRead
    expect(store.hasHistory.value).toBe(false)
    expect(store.current.value).toBeNull()
  })

  it('does not duplicate a kept answer when a newer bare /btw read wins', async () => {
    let finishFirst!: (snap: { exchanges: SideExchangeRecord[] }) => void
    let startFirstRead!: () => void
    const firstReadStarted = new Promise<void>((resolve) => { startFirstRead = resolve })
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => {
        finishFirst = resolve
        startFirstRead()
      }))
      .mockResolvedValueOnce({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('own?')
    // Let the answered POST enter settle() and own the first controlled read.
    // The later bare /btw then owns the newer read that wins refreshEpoch.
    await firstReadStarted
    await store.ask('')
    finishFirst({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    await asking
    expect(store.entries.value).toHaveLength(1)
    expect(store.current.value).toMatchObject({ question: 'own?', answer: 'own answer' })
  })

  it('does not restore a kept answer after a DELETE invalidates its confirmation read', async () => {
    let finishFirst!: (snap: { exchanges: SideExchangeRecord[] }) => void
    vi.spyOn(forebrainApi, 'sideQuestions')
      .mockImplementationOnce(() => new Promise((resolve) => { finishFirst = resolve }))
      .mockResolvedValueOnce({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionsClear').mockResolvedValue({ ok: true })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(answered('own?', 'own answer'))
    const store = useSideQuestions({ sessionId })
    const asking = store.ask('own?')
    await store.clear()
    finishFirst({ exchanges: [{ question: 'own?', answer: 'own answer' }] })
    await asking
    expect(store.hasHistory.value).toBe(false)
    expect(store.current.value).toBeNull()
  })

  it('stops polling after repeated record failures', async () => {
    vi.useFakeTimers()
    try {
      const list = vi.spyOn(forebrainApi, 'sideQuestions')
        .mockResolvedValueOnce({ exchanges: [], inFlight: { id: 'f-1', question: 'slow?' } })
        .mockRejectedValue(new Error('gateway down'))
      const store = useSideQuestions({ sessionId })
      await store.refresh()
      await vi.advanceTimersByTimeAsync(SIDE_QUESTION_POLL_MS * 8)
      expect(list).toHaveBeenCalledTimes(1 + 5)
      expect(store.state.notice).toBe('gateway down')
    } finally {
      vi.useRealTimers()
    }
  })
})
```
<!-- END FILE frontend/src/composables/useSideQuestions.test.ts -->

**Verify**:

```bash
cd frontend && pnpm test -- src/composables/useSideQuestions.test.ts     # 24 passed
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
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'It reuses the **cache**.' }] })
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
    let records = kept(2)
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockImplementation(async () => {
      records = []
      return { ok: true }
    })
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
export function useChatStream(capabilities: { sideQuestions?: boolean } = {}) {
  const sessionId = ref<string | null>(null)
  // Created for every consumer, but only ChatView and the VS Code panel opt
  // into interception. Workshop keeps its skill-send semantics by default.
  const sideQuestions = useSideQuestions({ sessionId, enabled: capabilities.sideQuestions === true })
```
<!-- END EDIT stream-store -->

拦截放在 `send()` 的最前面——在 `cancelAutoContinue()` 和任何 socket 之前：

<!-- BEGIN EDIT stream-send frontend/src/composables/useChatStream.ts -->
**Find**（在 `frontend/src/composables/useChatStream.ts` 中恰好出现一次）：

```ts
  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
    // Sending moves the conversation on without the continuation. The runtime
    // supersedes it when the turn starts anyway; cancelling here also covers a
    // send that never becomes a turn, such as a slash command.
    cancelAutoContinue()
    sendEpoch++
    const sendSession = String(options?.sessionId ?? sessionId.value ?? '').trim()
    if (sendSession) lastSendEpochBySession.set(sendSession, sendEpoch)
```

**Replace with**：

```ts
  async function send(userMessage: string, options?: SendOptions): Promise<void> {
    setError(null)
    const sendSession = String(options?.sessionId ?? sessionId.value ?? '').trim()
    if (capabilities.sideQuestions) {
      // The explicit send target is authoritative: ChatView's route can be one
      // tick ahead of sessionId. A side question returns here even with no
      // session (the store shows why); it must never fall through to a turn.
      const sideQuestion = parseSideQuestionLine(userMessage)
      if (sideQuestion) {
        await sideQuestions.ask(sideQuestion.question, sendSession)
        return
      }
    }
    // Ordinary sends keep the existing continuation/epoch order.
    cancelAutoContinue()
    sendEpoch++
    if (sendSession) lastSendEpochBySession.set(sendSession, sendEpoch)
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
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    try {
      const stream = useChatStream({ sideQuestions: true })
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
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why that file first?', answer: 'it is the entry point' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-2', status: 'answered', question: 'why that file first?', response: 'it is the entry point', kept: true },
    )
    const steerSpy = vi.spyOn(forebrainApi, 'runInput')
    const queueSpy = vi.spyOn(forebrainApi, 'runQueuedInput')
    try {
      const stream = useChatStream({ sideQuestions: true })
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

  it('uses the submission\'s explicit session when the route is ahead of the ref', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'new session answer' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-3', status: 'answered', question: 'why?', response: 'new session answer', kept: true },
    )
    try {
      const stream = useChatStream({ sideQuestions: true })
      stream.sessionId.value = 's-old'
      await nextTick()
      await stream.send('/btw why?', { sessionId: 's-new' })
      expect(askSpy).toHaveBeenCalledWith('s-new', 'why?', expect.any(AbortSignal))
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
      expect(FakeChatWebSocket.instances).toHaveLength(0)
    } finally {
      listSpy.mockRestore()
      askSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('does not read side-question state for consumers without the capability', async () => {
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions')
    const stream = useChatStream()
    stream.sessionId.value = 's-workshop'
    await nextTick()
    expect(listSpy).not.toHaveBeenCalled()
  })

  // The guard against a stale snapshot is about sends that came after the
  // snapshot was requested. A send that finished before it is already in the
  // history the snapshot reads, so returning to that session must load it.
```
<!-- END EDIT stream-test -->

**Verify**:

```bash
cd frontend && pnpm test -- src/composables/useChatStream.test.ts     # 全过（原稿 +2，本修订再 +2）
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
  'chat.btw.busy': '正在回答上一个旁路提问。',
  'chat.btw.noSession': '请先打开对话，再进行旁路提问。',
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
  'chat.btw.busy': 'A side question is already being answered.',
  'chat.btw.noSession': 'Open a conversation before asking a side question.',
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
      <button v-if="sideQuestions && !subagentView" type="button" class="forebrain-plus-opt" role="menuitem" data-testid="plus-btw" @click="insert('/btw ')">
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

<!-- BEGIN EDIT plus-prop frontend/src/components/chat/ComposerPlusMenu.vue -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.vue` 中恰好出现一次）：

```ts
  subagentView?: boolean
}>()
```

**Replace with**：

```ts
  subagentView?: boolean
  /** Only surfaces with a mounted /btw panel offer its command (ChatView and
   * the VS Code composer); Workshop and other consumers keep the default off. */
  sideQuestions?: boolean
}>()
```
<!-- END EDIT plus-prop -->

<!-- BEGIN EDIT plus-test frontend/src/components/chat/ComposerPlusMenu.test.ts -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.test.ts` 中恰好出现一次）：

```ts
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
```

**Replace with**：

```ts
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-btw"]').exists()).toBe(false)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
```
<!-- END EDIT plus-test -->

<!-- BEGIN EDIT plus-test-capability frontend/src/components/chat/ComposerPlusMenu.test.ts -->
**Find**（在 `frontend/src/components/chat/ComposerPlusMenu.test.ts` 中恰好出现一次）：

```ts
  it('leaves the goal out of a subagent tab and asks for its own skills', async () => {
```

**Replace with**：

```ts
  it('offers /btw only when the surface has a side-question panel', async () => {
    const { menu } = mountMenu({ sideQuestions: true })
    await menu.get('[data-testid="composer-plus"]').trigger('click')
    expect(menu.find('[data-testid="plus-btw"]').exists()).toBe(true)
  })

  it('leaves the goal out of a subagent tab and asks for its own skills', async () => {
```
<!-- END EDIT plus-test-capability -->

`/btw` 入口需要 `sideQuestions && !subagentView`：只有真正挂了面板的 ChatView 与 VS Code
开启它；Workshop 默认关闭。子 agent 的"＋"仍然没有这项。

**Verify**:

```bash
cd frontend && pnpm test -- src/components/chat/ComposerPlusMenu.test.ts     # 5 passed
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

<!-- BEGIN EDIT view-menu-capability frontend/src/views/ChatView.vue -->
**Find**（在 `frontend/src/views/ChatView.vue` 中恰好出现一次）：

```vue
                    <ComposerPlusMenu :disabled="composerLocked" @insert="insertPlusCommand" />
```

**Replace with**：

```vue
                    <ComposerPlusMenu :disabled="composerLocked" :side-questions="true" @insert="insertPlusCommand" />
```
<!-- END EDIT view-menu-capability -->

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

<!-- BEGIN EDIT view-stream-capability frontend/src/views/ChatView.vue -->
**Find**（在 `frontend/src/views/ChatView.vue` 中恰好出现一次）：

```vue
} = useChatStream()
```

**Replace with**：

```vue
} = useChatStream({ sideQuestions: true })
```
<!-- END EDIT view-stream-capability -->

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
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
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

<!-- BEGIN EDIT vscode-stream-capability editors/vscode/webview/src/App.vue -->
**Find**（在 `editors/vscode/webview/src/App.vue` 中恰好出现一次）：

```ts
const stream = useChatStream()
```

**Replace with**：

```ts
const stream = useChatStream({ sideQuestions: true })
```
<!-- END EDIT vscode-stream-capability -->

<!-- BEGIN EDIT vscode-composer-prop editors/vscode/webview/src/components/ComposerBar.vue -->
**Find**（在 `editors/vscode/webview/src/components/ComposerBar.vue` 中恰好出现一次）：

```vue
              <ComposerPlusMenu :disabled="composerLocked" @insert="(text: string) => emit('insert-plus', text)" />
```

**Replace with**：

```vue
              <ComposerPlusMenu :disabled="composerLocked" :side-questions="sideQuestions" @insert="(text: string) => emit('insert-plus', text)" />
```
<!-- END EDIT vscode-composer-prop -->

<!-- BEGIN EDIT vscode-composer-type editors/vscode/webview/src/components/ComposerBar.vue -->
**Find**（在 `editors/vscode/webview/src/components/ComposerBar.vue` 中恰好出现一次）：

```ts
  /** A drawer is open beside the thread: the chips read compact. */
  compact?: boolean
```

**Replace with**：

```ts
  /** A drawer is open beside the thread: the chips read compact. */
  compact?: boolean
  /** This composer has the shared /btw panel mounted beside it. */
  sideQuestions?: boolean
```
<!-- END EDIT vscode-composer-type -->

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
      :side-questions="true"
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

    const ask = lastFrame<HttpFrame>((frame) => frame.method === 'http'
      && String(frame.params?.method ?? '').toUpperCase() === 'POST'
      && String(frame.params?.path ?? '').endsWith('/side-questions'))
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

### Step 8: VS Code 宿主——把 webview 取消传到真实 HTTP 请求

只改这一段链，不动 `pkg/appserver`：`transport.ts` 已经发 `rpcCancel`，但当前
`WebviewRpc.onMessage` 把它直接丢掉，`AppServerLink` 的 60 秒 timeout 也只 reject 本地
Promise。先给 link 的请求加可选 `AbortSignal`；timeout 和主动 abort 都向 app-server 发
`$/cancelRequest`，其 request context 随即取消（现有 Go 测试 `TestRPCCancelCancelsInFlightRequest`）。

先给 RPC 加 generation。每次 `installWebviewTransport()` 取一个递增代次，request、rpcCancel
与 response 都带它；数字 rpc 只有在这个代次里唯一。旧页面的请求可以在宿主完成，新页面
不会消费它的响应，也不会取消它的工作。

<!-- BEGIN EDIT transport-pending-generation editors/vscode/webview/src/transport.ts -->
**Find**（在 `editors/vscode/webview/src/transport.ts` 中恰好出现一次）：

```ts
export class WebviewTransport {
  private readonly pending = new Map<number, Pending>()
```

**Replace with**：

```ts
function rpcGenerationKey(generation: string, rpc: number): string {
  return `${generation}:${rpc}`
}

export class WebviewTransport {
  private readonly pending = new Map<string, Pending>()
```
<!-- END EDIT transport-pending-generation -->

<!-- BEGIN EDIT transport-constructor-generation editors/vscode/webview/src/transport.ts -->
**Find**（在 `editors/vscode/webview/src/transport.ts` 中恰好出现一次）：

```ts
  constructor(private readonly host: VsCodeApi) {}
```

**Replace with**：

```ts
  constructor(private readonly host: VsCodeApi, private readonly generation = '0') {}
```
<!-- END EDIT transport-constructor-generation -->

<!-- BEGIN EDIT transport-response-generation editors/vscode/webview/src/transport.ts -->
**Find**（在 `editors/vscode/webview/src/transport.ts` 中恰好出现一次）：

```ts
    if (frame.type !== 'rpc') return
    const { rpc, ok, result, error } = raw as { rpc?: unknown; ok?: unknown; result?: unknown; error?: unknown };
    const pending = this.pending.get(typeof rpc === 'number' ? rpc : -1);
    if (!pending) return
    this.pending.delete(rpc as number)
```

**Replace with**：

```ts
    if (frame.type !== 'rpc') return
    const { rpc, ok, result, error, generation } = raw as { rpc?: unknown; ok?: unknown; result?: unknown; error?: unknown; generation?: unknown };
    const key = rpcGenerationKey(typeof generation === 'string' ? generation : this.generation, typeof rpc === 'number' ? rpc : -1)
    const pending = this.pending.get(key);
    if (!pending) return
    this.pending.delete(key)
```
<!-- END EDIT transport-response-generation -->

<!-- BEGIN EDIT transport-request-generation editors/vscode/webview/src/transport.ts -->
**Find**（在 `editors/vscode/webview/src/transport.ts` 中恰好出现一次）：

```ts
  private request<T = unknown>(method: string, params?: unknown, signal?: AbortSignalLike): Promise<T> {
    const id = ++this.nextId
    const call = new Promise<T>((resolve, reject) => {
      this.pending.set(id, { resolve: resolve as (value: unknown) => void, reject })
      this.host.postMessage({ type: 'rpc', rpc: id, method, params })
    })
    if (!signal) return call
    return new Promise<T>((resolve, reject) => {
      const onAbort = () => {
        // The host unwinds its fetch; the answer still arrives and is ignored.
        this.host.postMessage({ type: 'rpcCancel', rpc: id })
        this.pending.delete(id)
        // The cancellation axios itself throws when a request is aborted.
        reject(new CanceledError())
      }
```

**Replace with**：

```ts
  private request<T = unknown>(method: string, params?: unknown, signal?: AbortSignalLike): Promise<T> {
    const id = ++this.nextId
    const key = rpcGenerationKey(this.generation, id)
    const call = new Promise<T>((resolve, reject) => {
      this.pending.set(key, { resolve: resolve as (value: unknown) => void, reject })
      this.host.postMessage({ type: 'rpc', rpc: id, generation: this.generation, method, params })
    })
    if (!signal) return call
    return new Promise<T>((resolve, reject) => {
      const onAbort = () => {
        // The host unwinds its fetch; the answer still arrives and is ignored.
        this.host.postMessage({ type: 'rpcCancel', rpc: id, generation: this.generation })
        this.pending.delete(key)
        // The cancellation axios itself throws when a request is aborted.
        reject(new CanceledError())
      }
```
<!-- END EDIT transport-request-generation -->

<!-- BEGIN EDIT transport-install-generation editors/vscode/webview/src/transport.ts -->
**Find**（在 `editors/vscode/webview/src/transport.ts` 中恰好出现一次）：

```ts
export function installWebviewTransport(): WebviewTransport {
  const host = acquireVsCodeApi()
  const transport = new WebviewTransport(host)
```

**Replace with**：

```ts
export function installWebviewTransport(): WebviewTransport {
  const host = acquireVsCodeApi()
  // A webview reload resets this module's counters. A random installation id
  // remains unique across those realms and across the host's longer lifetime.
  const transport = new WebviewTransport(host, crypto.randomUUID())
```
<!-- END EDIT transport-install-generation -->

`editors/vscode/src/appServer.ts`：

<!-- BEGIN EDIT appserver-pending-type editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
  readonly timer: NodeJS.Timeout;
};
```

**Replace with**：

```ts
  readonly timer: NodeJS.Timeout;
  readonly abort?: { signal: AbortSignal; onAbort: () => void };
};
```
<!-- END EDIT appserver-pending-type -->

<!-- BEGIN EDIT appserver-queued-type editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
  timer?: NodeJS.Timeout;
};
```

**Replace with**：

```ts
  timer?: NodeJS.Timeout;
  readonly signal?: AbortSignal;
  onAbort?: () => void;
};
```
<!-- END EDIT appserver-queued-type -->

<!-- BEGIN EDIT appserver-request editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
  request<T = unknown>(method: string, params: unknown, timeoutMs = RPC_TIMEOUT_MS): Promise<T> {
    if (this.disposed) return Promise.reject(new AppServerError('the app server is closed'));
    if (!this.ready) {
      return new Promise<T>((resolve, reject) => {
        const entry: Queued = {
          method,
          params,
          timeoutMs,
          resolve: resolve as (value: unknown) => void,
          reject,
        };
        entry.timer = setTimeout(() => {
          const index = this.queue.indexOf(entry);
          if (index >= 0) this.queue.splice(index, 1);
          reject(new AppServerError('the app server did not answer in time'));
        }, timeoutMs);
        this.queue.push(entry);
      });
    }
    return this.send<T>(method, params, timeoutMs);
  }
```

**Replace with**：

```ts
  request<T = unknown>(method: string, params: unknown, timeoutMs = RPC_TIMEOUT_MS, signal?: AbortSignal): Promise<T> {
    if (this.disposed) return Promise.reject(new AppServerError('the app server is closed'));
    if (signal?.aborted) return Promise.reject(new AppServerError('the request was cancelled'));
    if (!this.ready) {
      return new Promise<T>((resolve, reject) => {
        const entry: Queued = { method, params, timeoutMs, resolve: resolve as (value: unknown) => void, reject, signal };
        const detach = () => { if (entry.onAbort && signal) signal.removeEventListener('abort', entry.onAbort); };
        entry.onAbort = () => {
          const index = this.queue.indexOf(entry);
          if (index < 0) return;
          this.queue.splice(index, 1);
          if (entry.timer) clearTimeout(entry.timer);
          detach();
          reject(new AppServerError('the request was cancelled'));
        };
        entry.timer = setTimeout(() => {
          const index = this.queue.indexOf(entry);
          if (index < 0) return;
          this.queue.splice(index, 1);
          detach();
          reject(new AppServerError('the app server did not answer in time'));
        }, timeoutMs);
        if (signal) signal.addEventListener('abort', entry.onAbort, { once: true });
        this.queue.push(entry);
      });
    }
    return this.send<T>(method, params, timeoutMs, signal);
  }
```
<!-- END EDIT appserver-request -->
3. 用下面的 `send` 替换现有实现。`finish` 同时覆盖 timeout 与 abort：先从 pending 删除、
   清 timer/listener，再发取消通知，最后 reject，保证 late response 无害且不会重复取消。

<!-- BEGIN EDIT appserver-send editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
  private send<T>(method: string, params: unknown, timeoutMs: number): Promise<T> {
    const child = this.child;
    if (!child || child.stdin.destroyed) return Promise.reject(new AppServerError('the app server is not running'));
    const id = this.nextId++;
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new AppServerError(`the app server did not answer ${method} in time`));
      }, timeoutMs);
      this.pending.set(id, { resolve: resolve as (value: unknown) => void, reject, timer });
      const body = JSON.stringify({ jsonrpc: '2.0', id, method, params });
      try {
        child.stdin.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
      } catch (err) {
        // Synchronous throw (the async EPIPE path is the stdin 'error' listener).
        this.pending.delete(id);
        clearTimeout(timer);
        reject(err instanceof Error ? err : new AppServerError(String(err)));
      }
    });
  }
```

**Replace with**：

```ts
  private send<T>(method: string, params: unknown, timeoutMs: number, signal?: AbortSignal): Promise<T> {
    const child = this.child;
    if (!child || child.stdin.destroyed) return Promise.reject(new AppServerError('the app server is not running'));
    const id = this.nextId++;
    return new Promise<T>((resolve, reject) => {
      let timer: NodeJS.Timeout;
      const onAbort = () => finish('the request was cancelled');
      const finish = (message: string) => {
        const pending = this.pending.get(id);
        if (!pending) return;
        this.pending.delete(id);
        clearTimeout(timer);
        signal?.removeEventListener('abort', onAbort);
        const body = JSON.stringify({ jsonrpc: '2.0', method: '$/cancelRequest', params: { id } });
        try {
          child.stdin.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
        } catch {
          // The child's exit path rejects pending work; never raise a second error here.
        }
        reject(new AppServerError(message));
      };
      timer = setTimeout(() => finish(`the app server did not answer ${method} in time`), timeoutMs);
      this.pending.set(id, { resolve: resolve as (value: unknown) => void, reject, timer, abort: signal ? { signal, onAbort } : undefined });
      signal?.addEventListener('abort', onAbort, { once: true });
      const body = JSON.stringify({ jsonrpc: '2.0', id, method, params });
      try {
        child.stdin.write(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`);
      } catch (err) {
        this.pending.delete(id);
        clearTimeout(timer);
        signal?.removeEventListener('abort', onAbort);
        reject(err instanceof Error ? err : new AppServerError(String(err)));
      }
    });
  }
```
<!-- END EDIT appserver-send -->

<!-- BEGIN EDIT appserver-flush editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
  private flushQueue(): void {
    const queued = this.queue.splice(0);
    for (const entry of queued) {
      if (entry.timer) clearTimeout(entry.timer);
      this.send(entry.method, entry.params, entry.timeoutMs)
        .then(entry.resolve)
        .catch(entry.reject);
    }
  }
```

**Replace with**：

```ts
  private flushQueue(): void {
    const queued = this.queue.splice(0);
    for (const entry of queued) {
      if (entry.timer) clearTimeout(entry.timer);
      if (entry.onAbort && entry.signal) entry.signal.removeEventListener('abort', entry.onAbort);
      if (entry.signal?.aborted) {
        entry.reject(new AppServerError('the request was cancelled'));
        continue;
      }
      this.send(entry.method, entry.params, entry.timeoutMs, entry.signal)
        .then(entry.resolve)
        .catch(entry.reject);
    }
  }
```
<!-- END EDIT appserver-flush -->

<!-- BEGIN EDIT appserver-frame editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
      this.pending.delete(message.id);
      clearTimeout(pending.timer);
```

**Replace with**：

```ts
      this.pending.delete(message.id);
      clearTimeout(pending.timer);
      if (pending.abort) pending.abort.signal.removeEventListener('abort', pending.abort.onAbort);
```
<!-- END EDIT appserver-frame -->

<!-- BEGIN EDIT appserver-fail-pending editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
    for (const pending of [...this.pending.values()]) {
      clearTimeout(pending.timer);
      pending.reject(err);
```

**Replace with**：

```ts
    for (const pending of [...this.pending.values()]) {
      clearTimeout(pending.timer);
      if (pending.abort) pending.abort.signal.removeEventListener('abort', pending.abort.onAbort);
      pending.reject(err);
```
<!-- END EDIT appserver-fail-pending -->

<!-- BEGIN EDIT appserver-fail-queue editors/vscode/src/appServer.ts -->
**Find**（在 `editors/vscode/src/appServer.ts` 中恰好出现一次）：

```ts
    for (const entry of this.queue.splice(0)) {
      if (entry.timer) clearTimeout(entry.timer);
      entry.reject(err);
```

**Replace with**：

```ts
    for (const entry of this.queue.splice(0)) {
      if (entry.timer) clearTimeout(entry.timer);
      if (entry.onAbort && entry.signal) entry.signal.removeEventListener('abort', entry.onAbort);
      entry.reject(err);
```
<!-- END EDIT appserver-fail-queue -->

queued timeout 只拒绝本地，不发取消（尚未到 server）；ready 后的 timeout 与主动 abort 都发。

`editors/vscode/src/webviewRpc.ts`（超时或 abort 后 `handleRpc` 可以 post error；webview 已从
pending 删除，不会把它当成功）：

<!-- BEGIN EDIT webview-client-signature editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
  request<T = unknown>(method: string, params?: unknown): Promise<T>;
```

**Replace with**：

```ts
  request<T = unknown>(method: string, params?: unknown, timeoutMs?: number, signal?: AbortSignal): Promise<T>;
```
<!-- END EDIT webview-client-signature -->

<!-- BEGIN EDIT webview-cancel-map editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
  private readonly sockets = new Map<number, BufferedSocket>();
```

**Replace with**：

```ts
  private readonly sockets = new Map<number, BufferedSocket>();
  private readonly cancels = new Map<string, AbortController>();
```
<!-- END EDIT webview-cancel-map -->

<!-- BEGIN EDIT webview-generation-key editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
export class WebviewRpc {
```

**Replace with**：

```ts
function webviewRpcKey(generation: string, rpc: number): string {
  return `${generation}:${rpc}`
}

export class WebviewRpc {
```
<!-- END EDIT webview-generation-key -->

<!-- BEGIN EDIT webview-cancel-message editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
    const frame = raw as { type?: unknown; rpc?: unknown; method?: unknown; params?: unknown };
    if (frame.type === 'rpcCancel' || frame.type !== 'rpc') return;
    if (typeof frame.rpc !== 'number' || typeof frame.method !== 'string') return;
    void this.handleRpc(frame.rpc, frame.method, frame.params);
```

**Replace with**：

```ts
    const frame = raw as { type?: unknown; rpc?: unknown; method?: unknown; params?: unknown; generation?: unknown };
    const generation = typeof frame.generation === 'string' ? frame.generation : '0';
    if (frame.type === 'rpcCancel') {
      if (typeof frame.rpc === 'number') {
        const key = webviewRpcKey(generation, frame.rpc);
        this.cancels.get(key)?.abort();
        this.cancels.delete(key);
      }
      return;
    }
    if (frame.type !== 'rpc') return;
    if (typeof frame.rpc !== 'number' || typeof frame.method !== 'string') return;
    void this.handleRpc(frame.rpc, frame.method, frame.params, generation);
```
<!-- END EDIT webview-cancel-message -->

<!-- BEGIN EDIT webview-handle editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
  async handleRpc(rpc: number, method: string, params: unknown): Promise<void> {
    try {
      const result = await this.call(method, params);
      this.deps.post({ type: 'rpc', rpc, ok: true, result });
    } catch (err) {
      this.deps.post({ type: 'rpc', rpc, ok: false, error: err instanceof Error ? err.message : String(err) });
    }
  }

  private async call(method: string, params: unknown): Promise<unknown> {
```

**Replace with**：

```ts
  async handleRpc(rpc: number, method: string, params: unknown, generation = '0'): Promise<void> {
    const key = webviewRpcKey(generation, rpc);
    const controller = new AbortController();
    this.cancels.set(key, controller);
    try {
      const result = await this.call(method, params, controller.signal);
      this.deps.post({ type: 'rpc', rpc, generation, ok: true, result });
    } catch (err) {
      this.deps.post({ type: 'rpc', rpc, generation, ok: false, error: err instanceof Error ? err.message : String(err) });
    } finally {
      if (this.cancels.get(key) === controller) this.cancels.delete(key);
    }
  }

  private async call(method: string, params: unknown, signal?: AbortSignal): Promise<unknown> {
```
<!-- END EDIT webview-handle -->

<!-- BEGIN EDIT webview-call editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
      case 'http':
        return this.httpRequest(params);
```

**Replace with**：

```ts
      case 'http':
        return this.httpRequest(params, signal);
```
<!-- END EDIT webview-call -->

<!-- BEGIN EDIT webview-http-signature editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
  private async httpRequest(params: unknown): Promise<unknown> {
```

**Replace with**：

```ts
  private async httpRequest(params: unknown, signal?: AbortSignal): Promise<unknown> {
```
<!-- END EDIT webview-http-signature -->

<!-- BEGIN EDIT webview-http-timeout editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
    const reply = await this.deps.server().request<{
```

**Replace with**：

```ts
    const timeoutMs = verb === 'POST' && /^\/api\/chat\/sessions\/[^/]+\/side-questions$/.test(path.split('?')[0]) ? 660_000 : undefined;
    const reply = await this.deps.server().request<{
```
<!-- END EDIT webview-http-timeout -->

<!-- BEGIN EDIT webview-http-args editors/vscode/src/webviewRpc.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.ts` 中恰好出现一次）：

```ts
      bodyBase64,
    });
```

**Replace with**：

```ts
      bodyBase64,
    }, timeoutMs, signal);
```
<!-- END EDIT webview-http-args -->

<!-- BEGIN EDIT webview-fake-requests editors/vscode/src/webviewRpc.test.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.test.ts` 中恰好出现一次）：

```ts
  readonly requests: { method: string; params: any }[] = [];
```

**Replace with**：

```ts
  readonly requests: { method: string; params: any; timeoutMs?: number; signal?: AbortSignal }[] = [];
```
<!-- END EDIT webview-fake-requests -->

<!-- BEGIN EDIT webview-fake-signature editors/vscode/src/webviewRpc.test.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.test.ts` 中恰好出现一次）：

```ts
  async request(method: string, params?: unknown): Promise<any> {
    this.requests.push({ method, params });
```

**Replace with**：

```ts
  async request(method: string, params?: unknown, timeoutMs?: number, signal?: AbortSignal): Promise<any> {
    this.requests.push({ method, params, timeoutMs, signal });
```
<!-- END EDIT webview-fake-signature -->

<!-- BEGIN EDIT webview-fake-last editors/vscode/src/webviewRpc.test.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.test.ts` 中恰好出现一次）：

```ts
  lastRequest(method: string): { method: string; params: any } | undefined {
```

**Replace with**：

```ts
  lastRequest(method: string): { method: string; params: any; timeoutMs?: number; signal?: AbortSignal } | undefined {
```
<!-- END EDIT webview-fake-last -->

<!-- BEGIN EDIT transport-import-value editors/vscode/webview/src/transport.test.ts -->
**Find**（在 `editors/vscode/webview/src/transport.test.ts` 中恰好出现一次）：

```ts
import { bindHostChannel, HostSocket, installWebviewTransport, type WebviewTransport } from './transport'
```

**Replace with**：

```ts
import { bindHostChannel, HostSocket, installWebviewTransport, WebviewTransport } from './transport'
```
<!-- END EDIT transport-import-value -->

<!-- BEGIN EDIT transport-generation-test editors/vscode/webview/src/transport.test.ts -->
**Find**（在 `editors/vscode/webview/src/transport.test.ts` 中恰好出现一次）：

```ts
describe('the chat socket', () => {
```

**Replace with**：

```ts
describe('RPC generations', () => {
  it('stays unique across a real module reset and keeps old responses out of the new page', async () => {
    const oldTransport = installWebviewTransport()
    vi.resetModules()
    const { installWebviewTransport: installAgain } = await import('./transport')
    const newTransport = installAgain()
    const oldRequest = oldTransport.fetchShim('/api/old')
    const newRequest = newTransport.fetchShim('/api/new')
    const oldDeliver = bindHostChannel(oldTransport)
    const newDeliver = bindHostChannel(newTransport)
    const frames = fakeHost.posted.filter((m) => (m as { type?: string }).type === 'rpc') as { rpc: number; generation: string }[]
    expect(frames.map((frame) => frame.rpc)).toEqual([1, 1])
    expect(frames[0].generation).not.toBe(frames[1].generation)

    let newSettled = false
    void newRequest.finally(() => { newSettled = true })
    newDeliver({ type: 'rpc', rpc: 1, generation: frames[0].generation, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: 'old' } })
    await tick()
    expect(newSettled).toBe(false)
    oldDeliver({ type: 'rpc', rpc: 1, generation: frames[0].generation, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: 'old' } })
    await expect((await oldRequest).text()).resolves.toBe('old')
    newDeliver({ type: 'rpc', rpc: 1, generation: frames[1].generation, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: 'new' } })
    await expect((await newRequest).text()).resolves.toBe('new')
  })
})

describe('the chat socket', () => {
```
<!-- END EDIT transport-generation-test -->

<!-- BEGIN EDIT webview-generation-test editors/vscode/src/webviewRpc.test.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.test.ts` 中恰好出现一次）：

```ts
test('an http call crosses as the app-server RPC and keeps the same reply shape', async () => {
```

**Replace with**：

```ts
function pendingHttp(server: FakeServer) {
  const signals: AbortSignal[] = [];
  const timeouts: (number | undefined)[] = [];
  const releases: ((value: unknown) => void)[] = [];
  server.request = (method, _params, timeout, signal) => {
    if (method !== 'http') throw new Error(`unexpected method ${method}`);
    timeouts.push(timeout);
    signals.push(signal as AbortSignal);
    return new Promise((resolve, reject) => {
      releases.push(resolve);
      signal?.addEventListener('abort', () => reject(new Error('cancelled')), { once: true });
    });
  };
  return { signals, timeouts, releases };
}

const httpAnswer = (body: string) => ({ status: 200, statusText: 'OK', headers: {}, body });

test('rpcCancel is scoped to its generation, not the reused numeric id', async () => {
  const server = new FakeServer();
  const { signals, releases } = pendingHttp(server);
  const { rpc } = makeHarness({}, server);
  const oldCall = rpc.handleRpc(1, 'http', { method: 'POST', path: '/api/old' }, '1');
  const newCall = rpc.handleRpc(1, 'http', { method: 'POST', path: '/api/new' }, '2');
  await new Promise<void>((resolve) => setImmediate(resolve));
  rpc.onMessage({ type: 'rpcCancel', rpc: 1, generation: '2' });
  assert.equal(signals[0].aborted, false);
  assert.equal(signals[1].aborted, true);
  releases[0](httpAnswer('old'));
  releases[1](httpAnswer('new'));
  await Promise.all([oldCall, newCall]);
});

test('an old request finally cannot unregister the newer controller with the same key', async () => {
  const server = new FakeServer();
  const { signals, releases } = pendingHttp(server);
  const { rpc } = makeHarness({}, server);
  const oldCall = rpc.handleRpc(1, 'http', { method: 'POST', path: '/api/old' }, '2');
  const newCall = rpc.handleRpc(1, 'http', { method: 'POST', path: '/api/new' }, '2');
  await new Promise<void>((resolve) => setImmediate(resolve));
  releases[0](httpAnswer('old'));
  await oldCall;
  rpc.onMessage({ type: 'rpcCancel', rpc: 1, generation: '2' });
  assert.equal(signals[0].aborted, false);
  assert.equal(signals[1].aborted, true);
  releases[1](httpAnswer('new'));
  await newCall;
});

test('an http call crosses as the app-server RPC and keeps the same reply shape', async () => {
```
<!-- END EDIT webview-generation-test -->

<!-- BEGIN EDIT webview-cancel-timeout-test editors/vscode/src/webviewRpc.test.ts -->
**Find**（在 `editors/vscode/src/webviewRpc.test.ts` 中恰好出现一次）：

```ts
test('an http call crosses as the app-server RPC and keeps the same reply shape', async () => {
```

**Replace with**：

```ts
test('rpcCancel aborts HTTP work and only side questions use the 660s timeout', async () => {
  const server = new FakeServer();
  const { signals, timeouts, releases } = pendingHttp(server);
  const { rpc } = makeHarness({}, server);
  const side = rpc.handleRpc(1, 'http', { method: 'POST', path: '/api/chat/sessions/s1/side-questions' });
  await new Promise<void>((resolve) => setImmediate(resolve));
  rpc.onMessage({ type: 'rpcCancel', rpc: 1 });
  assert.equal(signals[0].aborted, true);
  assert.equal(timeouts[0], 660_000);
  releases[0](httpAnswer('cancelled'));
  await side;
  const ordinary = rpc.handleRpc(2, 'http', { method: 'GET', path: '/api/v1/projects' });
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(timeouts[1], undefined);
  releases[1](httpAnswer('ok'));
  await ordinary;
});

test('an http call crosses as the app-server RPC and keeps the same reply shape', async () => {
```
<!-- END EDIT webview-cancel-timeout-test -->

<!-- BEGIN EDIT appserver-child-cancel editors/vscode/src/testing/appServerChild.cjs -->
**Find**（在 `editors/vscode/src/testing/appServerChild.cjs` 中恰好出现一次）：

```js
function handle(message) {
  if (typeof message.id !== 'number') return;
  switch (message.method) {
    case 'http':
      if (mode === 'hangup' && answered) process.exit(4);
```

**Replace with**：

```js
function handle(message) {
  if (message.method === '$/cancelRequest') {
    const id = Number(message.params?.id);
    process.stderr.write(`cancel-request:${id}\n`);
    frame({ jsonrpc: '2.0', id, error: { code: -32800, message: 'cancelled' } });
    return;
  }
  if (typeof message.id !== 'number') return;
  switch (message.method) {
    case 'http':
      if (mode === 'hangup' && answered) process.exit(4);
      if (mode === 'hang' && answered) return;
```
<!-- END EDIT appserver-child-cancel -->

`editors/vscode/src/appServer.test.ts` 新增两项真实子进程测试：

<!-- BEGIN EDIT appserver-cancel-test editors/vscode/src/appServer.test.ts -->
**Find**（在 `editors/vscode/src/appServer.test.ts` 中恰好出现一次）：

```ts
test('findForebrainBinary takes the first candidate that is a plain file', async () => {
```

**Replace with**：

```ts
async function assertChildCancellation(kind: 'abort' | 'timeout') {
  const { server, logs } = link('hang');
  await server.start();
  let pending: Promise<unknown>;
  if (kind === 'abort') {
    const controller = new AbortController();
    pending = server.request('http', { method: 'POST', path: '/api/chat/sessions/s1/side-questions' }, 15_000, controller.signal);
    await new Promise((resolve) => setTimeout(resolve, 10));
    controller.abort();
  } else {
    pending = server.request('http', { method: 'POST', path: '/api/chat/sessions/s1/side-questions' }, 20);
  }
  const outcome = await pending.catch((err) => err);
  assert.ok(outcome instanceof Error, `${kind} must reject locally`);
  await waitFor(() => logs.some((line) => line.includes('cancel-request:')));
  await server.dispose();
}

test('abort sends $/cancelRequest to the actual app-server child', async () => {
  await assertChildCancellation('abort');
});

test('timeout sends $/cancelRequest instead of only rejecting locally', async () => {
  await assertChildCancellation('timeout');
});

test('findForebrainBinary takes the first candidate that is a plain file', async () => {
```
<!-- END EDIT appserver-cancel-test -->

`editors/vscode/src/webviewRpc.test.ts` 的 `FakeServer` 记录 `timeoutMs` 与 signal，新增：

- `rpcCancel` 使 HTTP signal 真正 aborted，post 中没有 `ok:true`；
- side-question POST 的 timeout 是 `660_000`，普通 HTTP 仍是 `undefined`。

**Verify**：

```bash
export FOREBRAIN_HOME="$(mktemp -d)" CGO_ENABLED=1 PKG_CONFIG_PATH="$PWD/third_party/pdfium/$(go env GOOS)_$(go env GOARCH)"
(cd editors/vscode && npm run typecheck && npm test)
go test -tags fts5 -count=1 ./pkg/appserver -run '^TestRPCCancelCancelsInFlightRequest$' -v
```

预期宿主 typecheck／全部 node:test 通过；Go 的取消用例 `--- PASS`。

### Step 9: 整体门禁

```bash
(cd frontend && pnpm typecheck && pnpm test)                    # 类型检查空；全部 vitest 通过
(cd editors/vscode/webview && pnpm typecheck && pnpm test)      # 类型检查空；全过
(cd editors/vscode && npm run typecheck && npm test)             # 宿主：类型检查空；全部 node:test 通过
```

House rule：只跑 diff 能触及的 e2e spec。本计划动了 `ChatView.vue` 与 "＋"菜单，所以跑这三个：

```bash
FOREBRAIN_E2E_SPEC="e2e/chat-composer.spec.ts e2e/subagent-drawer.spec.ts e2e/skill-workshop.spec.ts" scripts/acceptance/web_e2e.sh
```

`subagent-drawer.spec.ts:309` 断言子 agent 抽屉的"＋"里没有 `plus-goal`——`plus-btw` 也含
`!subagentView`，所以同样是 0；Workshop 没有传 `sideQuestions`，入口保持关闭。

## Test plan

- 新增测试：
  - `useSideQuestions.test.ts`（24 个）：行解析（含 `/btwfoo` 不算）；提问后面板立刻打开、答案取代
    转圈；只保留答案，失败 / 取消 / busy 各显示自己的句子；翻看与边界；收养在途的问题并轮询到它
    落地、落地后停止轮询、连续 GET 失败 5 次也停止；不带参数的 `/btw`；清空；POST 失败先读快照、
    已接受则收养；显式目标会话；重叠提问不覆盖 controller；同文问答不去重；cut-off 仍算答案；
    另一页在途不被 kept 抹掉；DELETE 前的 GET 不复活历史；stale 确认读不复制答案也不恢复已删答案；
    **面板关闭时中止本页自己的请求、收养的提问不中止**；没有会话时绝不落入 turn；复制。
  - `BtwPanel.test.ts`（6 个）：关着时不画；问题 → 回答中 → 答案，以及复制/清空按钮何时出现；
    5 条更早的问答与计数；翻看、复制、清空；说明按原样显示、不带参数的 `/btw` 显示用法；关闭。
  - `useChatStream.test.ts`（+4）：`/btw` 不开 socket、不进 thread；**一轮进行中**问 `/btw` 既不
    steer 也不排队，那一轮的 socket 不受影响，thread 里没有旁路回答；`options.sessionId` 优先于滞后 ref；
    未开启能力的 Workshop 不读 side-question 状态。
  - `ChatView.test.ts`（+1）：面板在 composer 上方出现、答案可读、thread 里没有、可关闭。
  - `App.test.ts`（+1，VS Code）：`/btw` 走 `side-questions` 的 POST、没有 `start_run`、面板
    显示答案；关掉后不带参数的 `/btw` 从记录里读回答案。
  - `ComposerPlusMenu.test.ts`（+1）：默认／Workshop 形状不显示 `plus-btw`，只有显式开启才显示。
  - `appServer.test.ts`（+2）：真实子进程分别确认主动 abort 与 timeout 都收到 `$/cancelRequest`。
  - `webviewRpc.test.ts`（+3）：`rpcCancel` 真正 abort HTTP signal；generation 隔离与旧 finally 不删新 controller；旁路 POST 用 660 秒、普通请求仍用默认。
  - `transport.test.ts`（+1）：真实 `vi.resetModules()` 后 generation 仍唯一，旧响应不解决新页面请求。
  - `api.test.ts`（+1）：浏览器 POST 665 秒，给引擎 660 秒 deadline 留返回余量。
- 结构上照抄的既有测试：`AutoContinueBanner.test.ts`（横幅类组件）、
  `PeerMessageCard.test.ts`（`vi.mock('@repo/elements/message')`）、`useChatStream.test.ts` 里
  "renders a slash reply as a system notice…" 与 "a send that starts after a session switch…" 的
  socket 夹具、`App.test.ts` 的 "says why a turn was refused…"。
- 红 Case（原稿已验过的不再重复；**review 1 新增的关键变异执行时必须实际做**）：去掉 `send()` 里的拦截 → 两个 `/btw` 的 stream
  用例失败（"no socket opens for a side question: got 1"）；把正则放宽成 `^/btw` →
  "is not this command for anything else" 失败；去掉 single-flight 守卫 → "does not replace the first
  pending request or its controller" 失败；把 `sendSession` 改回只读 ref → 显式目标会话用例失败；
  让 `WebviewRpc.onMessage` 再次忽略 `rpcCancel` → 新增宿主用例失败；让 `close()` 不再调用
  `withdraw()` → "takes the question back when the panel closes…" 失败。
- 验证：`frontend` 的 `pnpm typecheck && pnpm test`；`editors/vscode/webview` 的
  `pnpm typecheck && pnpm test`；`editors/vscode` 的 `npm run typecheck && npm test`；点名三个 e2e spec。
- **手工验证（需要真实模型与运行中的 gateway，dry run 没做）**：
  1. web 上起一个会跑一会儿的任务，agent 干活时在 composer 输入 `/btw 你为什么先改这个文件`。
     预期：不打断那一轮；composer 上方出现面板，"回答中…"变成答案；thread 里没有这段问答。
  2. 紧接着再问一句带指代的（`/btw 那第二种呢`），回答接得上。
  3. **答案到来前点关闭**——这条提问被撤回（之后不会再出现）；刷新页面，`/btw`（不带参数）能
     读回之前保留的问答。
  4. "＋" → "旁路提问"，composer 里出现 `/btw `。
  5. 在 VS Code 的面板里重复 1–4。提问仍在 POST 中执行 `Developer: Reload Webviews`（**不是切
     编辑器标签**：三处 webview 都有 `retainContextWhenHidden: true`）；新页面先显示 `in_flight`
     的在途问题，随后显示答案。再发一条并在回答前关闭面板：app-server 的对应 HTTP request context
     被取消，`/btw` 不会读回这条已撤回问答。
  6. Workshop 的"＋"没有"旁路提问"；手输 `/btw …` 仍按 Workshop 原有 skill 请求发送，不经过旁路 store。
  7. 中文界面下文案是中文。

## Done criteria

ALL must hold:

- [ ] `cd frontend && pnpm typecheck` exit 0；`pnpm test` 全过
- [ ] `cd editors/vscode/webview && pnpm typecheck` exit 0；`pnpm test` 全过
- [ ] `cd editors/vscode && npm run typecheck` exit 0；`npm test` 全过，含主动 abort 与 timeout 两个真实取消用例
- [ ] `grep -c 'parseSideQuestionLine(userMessage)' frontend/src/composables/useChatStream.ts` 输出 `1`
- [ ] `grep -c 'const sideQuestions = useSideQuestions' frontend/src/composables/useChatStream.ts` 输出 `1`
- [ ] `grep -c 'sideQuestions.ask(sideQuestion.question, sendSession)' frontend/src/composables/useChatStream.ts` 输出 `1`
- [ ] `grep -c '^    sideQuestions,$' frontend/src/composables/useChatStream.ts` 输出 `1`
- [ ] `grep -c 'sideQuestions && !subagentView' frontend/src/components/chat/ComposerPlusMenu.vue` 输出 `1`
- [ ] `grep -c '\$/cancelRequest' editors/vscode/src/appServer.ts` 输出 `1`
- [ ] `grep -c 'side-questions' frontend/src/lib/api.ts` 输出 `3`
- [ ] `grep -c '<BtwPanel :store="sideQuestions" />' frontend/src/views/ChatView.vue editors/vscode/webview/src/App.vue` 每个文件都是 `1`
- [ ] `grep -c "records.filter((record) => record.category === 'skill')" frontend/src/components/ForebrainPromptTextarea.vue` 输出 `1`（`/` 菜单的规则没被改动）
- [ ] `FOREBRAIN_E2E_SPEC="e2e/chat-composer.spec.ts e2e/subagent-drawer.spec.ts e2e/skill-workshop.spec.ts" scripts/acceptance/web_e2e.sh` exit 0
- [ ] 上述手工 1–7 已执行并记录；真实 VS Code `Developer: Reload Webviews` 与关闭撤回都通过
- [ ] `git status --porcelain` 列出的文件都在 Scope 的 In scope 列表里，没有 `dist`
- [ ] `plans/README.md` 状态行已更新

## STOP conditions

遇到下面任何一种，停下来报告，不要自己想办法：

- Drift check 的前提不成立：计划 540 还没落地（`side-questions` 的路由不到三条），或任何一条内容
  锚对不上，或两个新生产文件、两个新测试文件已经存在。
- 你发现自己要改 `ForebrainPromptTextarea.vue` 的 `/` 菜单过滤器，或者要给 chat socket 加一个
  op——前者是 owner 的决定，后者是计划 540 明确不走的路。
- `ChatView.test.ts` 的 mock 需要改动的内容超出本计划给出的那几行（说明 `useChatStream` 的返回
  值在漂移检查之后又变了）。
- 需要把 `rpcCancel` 只做成 webview 本地 reject、或把宿主 timeout 只做成 Promise reject——这不会
  取消引擎请求，属于设计未实现，不是可接受的替代。
- 任何一步的 Verify 失败两次（第一次可以按计划原文重做一遍；第二次还失败就停）。
- e2e 的三个 spec 里有失败：先确认它在基线上是否同样失败，再报告；不要改 spec。

## Maintenance notes

- **拦截点是 `send()` 的第一件事。** 以后在 `send()` 里加"发送前的处理"时，旁路提问的拦截要留在
  最前面——任何一步先执行（取消自动续跑、开 socket、排进队列）都会让一条 `/btw` 变成别的东西。
- **轮询是拉模型的补丁。** 引擎落地一条旁路回答时没有推送（WS 的 run-event 总线是按 run 组织
  的，旁路提问不是 run）。如果以后给旁路回答加了事件，`useSideQuestions` 的轮询
  （`SIDE_QUESTION_POLL_MS`）可以换成订阅；在那之前，只有"有一条在途且不是本页在等"时才轮询，
  开销可以忽略。轮询自身不重叠，连续 GET 失败 5 次会停下并显示错误；手动 `/btw` 可以重新读。
- **会话归属来自提交，不来自滞后 ref。** `send()` 先把 `options.sessionId ?? sessionId.value`
  算成 `sendSession`，store 用 `activeSessionId` 绑定它；owner ref 后来追上时 `bind` 是 no-op，
  不会清掉刚发的请求。
- **客户端 single-flight 是 controller 的保护，不只是 UX。** 有 waiting 或 pending 时第二条只显示
  busy，不能覆盖第一条。POST 失败先 GET：仍在途就收养轮询，已保留就显示记录，确实未接受才显示失败。
- **撤回靠的是 HTTP 请求的 ctx。** gateway 的 handler 把 `r.Context()` 交给引擎的端口，所以
  "关掉面板 → 中止请求 → 引擎判为取消"不需要第四条路由。这也意味着任何让请求断掉的事都会撤回
  提问：浏览器刷新页面、网络断开。VS Code 必须经 `rpcCancel` → 宿主 AbortSignal →
  app-server `$/cancelRequest` 走到同一个 ctx；webview 重建不 abort，继续由新页面轮询。
- **`close()` 不只是关。** 以后给面板加别的关闭路径（点面板外面、Esc），都要走 `store.close()`，
  否则本页的提问会一直在后台等到答案。
- **`ChatView.test.ts` 的 mock 是手写的返回对象**：`useChatStream` 的返回值每加一项，它都要跟着
  加，否则整个文件的用例一起挂。
- **`<script setup>` 里不能有 `export`**；组件想导出常量就放到 composable 或单独的 `.ts`。
- **评审时盯这几处**：`parseSideQuestionLine` 的正则（`/btwfoo` 不是命令）；`send()` 里拦截与
  `sendSession`；single-flight；kept 时重读快照；`ask('')` 不清 pending；`withdraw()` 只中止本页
  自己的请求；`canCopy` 不含通知条目；`sideQuestions && !subagentView`；`en` 与 `zh`
  的键一一对应。
- **明确推迟的**：
  - **`/btw` 的浏览器 e2e spec**：需要一个可控的模型应答；等 e2e 夹具有了统一的假模型再补。
  - **在面板里把这条问答带进一个分支继续**（Claude Code 的 `f`）：同计划 540、541，需要三端共用的
    引擎原语。
  - **VS Code 扩展宿主一侧的 `/btw`**（例如 `chatParticipant.ts` 的 slash 命令）：那个文件现在只是
    一个回显的占位。
  - **忙碌提示**（Claude Code 忙 30 秒后提示 `/btw`）：等三端面板都落地后再定。

## Implementation Status

- **Verdict**：**APPROVE**（2026-12-19；评审方在 worktree 复跑全部可执行的 done 判据（含三端
  typecheck／全量测试与点名三个 e2e spec）、机械比对全部 23 个计划块与 worktree 逐字节一致
  （0 残差）、抽查新测试的断言；零修订轮）。
- **Worktree**：`.worktrees/exec-542-btw-web-vscode`，分支 `exec-542-btw-web-vscode`，基线 `ea410e95`
  （= 540 落地后的 dev；540 前提 `side-questions` 路由 3 条、内容锚全 1、4 个新文件不存在、
  64 个 EDIT Find 按计划顺序各恰好一次），提交 `c1d3488a`（23 文件 +1676/−55，DCO `Signed-off-by`）；
  541 先 ff 进 dev 后 rebase 为 `feac88c3`（23 个 blob 与 `c1d3488a` 逐一相同），**未 push**。
  执行器：会话默认模型（GLM-5.4）；与 541 并行派发。
- **合并（2026-12-19，按 owner 常设规则主动收口）**：主检出 `git merge --ff-only exec-542-btw-web-vscode`
  进 `dev`（`910898de..feac88c3`）；删两个 worktree 后复跑主检出门禁：frontend `vue-tsc` 空 +
  六个 btw 相关测试文件 385 用例全过、webview `vue-tsc` 空 + 13 文件 194 用例全过、宿主 `tsc` 空 +
  180 用例 179 pass／1 skip／0 fail；Go 侧 `go build/vet` exit 0、`gofmt` 空、architecture／turn ok、
  `./pkg/tui ./pkg/run ./pkg/process ./pkg/gateway -run 'Btw|SideQuestion'` ok；worktree 与分支已删，
  **未 push**。
- **范围**：Scope In-scope 列表中的 23 个文件（4 新建 + 19 修改），无其他；lockfile、`dist`、
  `node_modules`、`ForebrainPromptTextarea.vue`、`pkg/**` 均未动；worktree `git status --porcelain` 空。
- **偏差（已判合理）**：
  - **步骤顺序**：Step 2 的 Verify 在 Step 5 之前过不了——store 的文案键在 Step 5 的 `locale-zh`／
    `locale-en` 块里，`tIn` 对缺失的键返回原键（8/24 失败 + 8 条 TS2345）；计划的 dry run 是全部应用后
    一起跑的。执行器在 Step 2 之后先应用 Step 5 的这两个逐字块，Step 5 其余五块仍在 Step 5 应用；
    最终树与计划顺序逐字节相同（评审方机械比对确认），计划文本未改。
  - **工具**：为避免 ~3300 行的转写错误，所有 FILE/EDIT 块由 `/tmp` 下的一次性脚本逐字提取（Find
    不恰好一次即中止），worktree 内无残留。
  - **命令语义**：本仓库 `pnpm test -- <file>` 的 `--` 被 pnpm 透传、实际跑整套（计划"Commands"表的
    "One file" 行不成立）；执行器照跑并另用 `pnpm exec vitest run <file>` 取定点计数。webview 的
    `verify-deps-before-run` catalog 警告（`No catalog entry '@vue/test-utils'`）为既有噪音。
- **没跑的——交给 owner**：Test plan 的手工验证 1–7（真实模型 + 运行中的 gateway：web 面板出现／
  追问接得上／答案到来前关闭即撤回／刷新后 `/btw` 读回／"＋"菜单／VS Code `Developer: Reload Webviews`
  与关闭撤回／Workshop 无入口／中文文案）。
- **遗留清理**：e2e 的两份 scratch（`/tmp/forebrain-web-e2e-542*`，各 272 MiB）已删；机器上两个
  `fake_provider.py reply 8798/8799` 进程属于另一会话的 harness，未触碰。

### 评审方复跑的 done 判据（worktree 内，HEAD `c1d3488a`）

- 机械比对：4 个 `BEGIN FILE` 块与 worktree 逐字节一致；19 个只含 EDIT 的文件在基线 blob 上按
  计划顺序应用后与 worktree 整文件相等（含 `useChatStream.ts` 4 处、`appServer.ts` 8 处、
  `webviewRpc.ts` 9 处）。
- `cd frontend && pnpm typecheck` exit 0；`pnpm test` → 215 文件 / 1947 用例全过
  （`useSideQuestions.test.ts` 24、`BtwPanel.test.ts` 6）。
- `cd editors/vscode/webview && pnpm typecheck` exit 0；`pnpm test` → 13 文件 / 194 用例全过。
- `cd editors/vscode && npm run typecheck` exit 0；`npm test` → 180 用例：179 pass／1 skip／0 fail，
  含 "abort sends $/cancelRequest to the actual app-server child" 与
  "timeout sends $/cancelRequest instead of only rejecting locally"。
- `FOREBRAIN_E2E_SPEC="e2e/chat-composer.spec.ts e2e/subagent-drawer.spec.ts e2e/skill-workshop.spec.ts"
  scripts/acceptance/web_e2e.sh` → `web e2e: PASS`，exit 0：13 passed／1 skipped（real-LLM 用例在假模型
  模式跳过）／0 failed。
- grep：`parseSideQuestionLine(userMessage)`=1、`const sideQuestions = useSideQuestions`=1、
  `sideQuestions.ask(sideQuestion.question, sendSession)`=1、`^    sideQuestions,$`=1、
  `sideQuestions && !subagentView`=1、`\$/cancelRequest`（appServer.ts）=1、`side-questions`（api.ts）=3、
  `<BtwPanel :store="sideQuestions" />` 在 ChatView.vue 与 App.vue 各 1、`/` 菜单的 skill 过滤器仍为 1。
- 评审重点核对：`send()` 里拦截（:6645）在 `cancelAutoContinue()`（:6652）与任何 socket 之前，用
  `sendSession`；`parseSideQuestionLine` 的正则 `/^\/btw(?:\s|$)/i` 不认 `/btwfoo`；single-flight；
  `withdraw()` 只中止本页自己的请求；测试断言落在行为上（ask 调用次数、state 形状、AbortSignal
  aborted、`FakeChatWebSocket.instances` 为 0）。执行器实做了 Test plan 要求的六项红 Case 变异
  （去拦截／放宽正则／去 single-flight／`sendSession` 只读 ref／再忽略 `rpcCancel`／`close()` 不
  `withdraw()`），各自让点名用例失败后还原为计划原文。
