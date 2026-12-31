import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { enableAutoUnmount, mount } from '@vue/test-utils'
import App from './App.vue'
import ThreadView from './components/ThreadView.vue'
import type { ArtifactView } from '@/lib/artifacts'
import ComposerBar from './components/ComposerBar.vue'
import ProjectPopover from '@/components/chat/ProjectPopover.vue'
import { installWebviewTransport, TRANSPORT_KEY, type WebviewTransport } from './transport'
import { setForebrainChatSocketTransport, setForebrainFetchTransport, setForebrainHttpAdapter } from '@/lib/api'
import { useWorkbench } from '@/composables/useWorkbench'

/**
 * The workbench against a scripted host: HTTP answers routed by path, chat
 * sockets opened and pumped by hand. The assertions that matter here are the
 * two the reviewer asked for — a session pick rebinds the observer socket
 * (switching never silently keeps the old conversation's stream), and a
 * refused turn says so instead of failing quietly.
 */

interface HttpFrame { type: 'rpc'; rpc: number; method: 'http'; params: { method: string; path: string } }
interface WsOpenFrame { type: 'rpc'; rpc: number; method: 'ws.open' }
interface WsSendFrame { type: 'rpc'; rpc: number; method: 'ws.send'; params: { socket: number; data: string } }
interface AnyFrame { type?: string; rpc?: number; method?: string; params?: Record<string, unknown> }

const routes: Array<{ prefix: string; status?: number; body?: unknown; method?: string }> = []
let socketSeq = 0

/** What GET /api/chat/sessions/{id}/memories answers for a conversation whose
 *  recall no test scripts: the collector's own empty view — the three lists
 *  and the counts, the way pkg/memory/recall.go always answers. The sessions
 *  list page is a different read and never its answer. */
function emptyRecall() {
  return { recalled: [], cited: [], counts: { recalled: 0, cited: 0, cited_percent: 0 }, sessions: [] }
}

/** The one memory-recall read (plan 586) — the composer chip's only read. */
const isRecallRead = (path: string) => /^\/api\/chat\/sessions\/[^/]+\/memories$/.test(path)

const fakeHost = {
  posted: [] as AnyFrame[],
  postMessage(message: unknown) {
    const frame = message as AnyFrame
    this.posted.push(frame)
    if (frame.type === 'rpc' && frame.method === 'http') {
      const http = frame as HttpFrame
      const path = String(http.params?.path ?? '')
      const method = String(http.params?.method ?? 'GET')
      // The sessions list's prefix catches every deeper session path, and the
      // session detail's catches its sub-reads: a recall read no route names
      // by itself answers the empty recall, as the gateway does for a
      // conversation with no memory.
      const recall = isRecallRead(path)
      const hit = routes
        .filter((r) => (r.method ?? 'GET') === method && (!recall || r.prefix === path))
        .sort((a, b) => b.prefix.length - a.prefix.length)
        .find((r) => path.startsWith(r.prefix))
      const status = hit ? (hit.status ?? 200) : recall ? 200 : 404
      const body = hit?.body ?? (recall ? emptyRecall() : { error: 'no route' })
      queueMicrotask(() => {
        transport.onHostMessage({
          type: 'rpc', rpc: frame.rpc, ok: true,
          result: { status, statusText: '', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) },
        })
      })
      return
    }
    if (frame.type === 'rpc' && frame.method === 'ws.open') {
      const open = frame as WsOpenFrame
      socketSeq += 1
      const id = socketSeq
      // The up-push rides ahead of the answer on purpose: the app-server
      // announces the socket from its own goroutine while ws.open is answered
      // on another write path, so the two have no order — the page has to keep
      // what lands before the id it is told to register under.
      transport.onHostMessage({ type: 'wsState', socket: id, up: true })
      queueMicrotask(() => transport.onHostMessage({ type: 'rpc', rpc: open.rpc, ok: true, result: { socket: id } }))
    }
  },
}

// The workbench's open state is the module's own, so a wrapper left mounted
// from an earlier test would react to the next test's open and consume its
// requested tab first. Every wrapper goes down with its test.
enableAutoUnmount(afterEach)

let transport: WebviewTransport

const tick = () => new Promise((resolve) => setTimeout(resolve, 0))
async function settle() {
  for (let i = 0; i < 6; i += 1) await tick()
}

function lastFrame<T extends AnyFrame>(predicate: (frame: AnyFrame) => boolean): T | undefined {
  return fakeHost.posted.filter(predicate).at(-1) as T | undefined
}

/** What GET /api/peers answers with: the responder's own snake_case, which the
 *  api layer camel-cases on the way in. This page draws the same-tree rows. */
const peersPayload = () => ({
  files: [],
  same_tree: [{ name: 'forebrain-harness-tui', kind: 'terminal', status: 'busy', task: '修 4 个红', mark: 't1', tone: 1, self: false }],
  other: [],
  other_total: 0,
})

/** The roster reads this page made — the count that proves a bind or a
 *  peer_tree_event reached the stream (plan 465 Step 1). */
const rosterReads = () => fakeHost.posted.filter(
  (frame) => frame.method === 'http' && String(frame.params?.path ?? '').startsWith('/api/peers'),
)

beforeEach(() => {
  routes.length = 0
  socketSeq = 0
  fakeHost.posted.length = 0
  // The workbench remembers the tab a conversation last read in localStorage,
  // and its open/requested state is the module's own (one tab session); one
  // test's memory is not the next test's starting state.
  localStorage.clear()
  const bench = useWorkbench()
  bench.close()
  bench.consumed()
  routes.push(
    // The messages read answers an array, the list routes answer pages.
    { prefix: '/api/chat/sessions/s-9/messages', body: [] },
    { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
    { prefix: '/api/v1/projects', body: { records: [] } },
    { prefix: '/api/chat/model', body: { records: [], status: [] } },
  )
  ;(globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi = () => fakeHost
  transport = installWebviewTransport()
})

afterEach(() => {
  setForebrainHttpAdapter(null)
  setForebrainFetchTransport(null)
  setForebrainChatSocketTransport(null)
  delete (globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi
})

function mountApp() {
  return mount(App, {
    global: { provide: { [TRANSPORT_KEY as symbol]: transport } },
  })
}

describe('the webview chat workbench', () => {
  it('draws the fresh chat: the hero the prototype wrote and the pill', async () => {
    const wrapper = mountApp()
    await settle()
    expect(wrapper.get('[data-testid="webview-empty-hero"]').text()).toContain('要说点什么')
    expect(wrapper.findComponent(ComposerBar).findComponent({ name: 'ProjectPill' }).exists()).toBe(true)
  })

  it('asks the picker for only the projects it can open', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-live', name: 'repo', root: '/ws/repo' }] } },
    )
    const wrapper = mountApp()
    await settle()

    // The panel's pill offers a project it can enter, so its read carries
    // require_dir (owner 2026-11-28). The same list without the flag keeps a
    // project whose directory is gone, which is what the web's table and the
    // drawer's filter read.
    const ask = fakeHost.posted.find((frame) => String(frame.params?.path ?? '').startsWith('/api/v1/projects'))
    expect(String(ask?.params?.path ?? '')).toContain('require_dir=true')

    await wrapper.get('[data-testid="project-pill"]').trigger('click')
    await settle()
    expect(wrapper.findAll('.pj-opt .nm').map((row) => row.text())).toEqual(['repo', '打开文件夹…'])
  })

  it('rebinds the observer socket when the Sessions view hands it a conversation', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    expect(lastFrame<WsOpenFrame>((frame) => frame.method === 'ws.open'), 'the observer socket dials through the host').toBeTruthy()
    const bind = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    expect(bind, 'the rebind sends bind_session').toBeTruthy()
    const op = JSON.parse(bind!.params.data) as { op: string; session_id: string }
    expect(op.op).toBe('bind_session')
    expect(op.session_id).toBe('s-9')

    // A second pick rebinds again: the stream follows the conversation.
    transport.onHostMessage({ type: 'openSession', sessionId: 's-10' })
    await settle()
    const bindAgain = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    expect(JSON.parse(bindAgain!.params.data).session_id).toBe('s-10')
    void wrapper
  })

  it('says why a turn was refused instead of failing quietly', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'hello' })
    await settle()

    const startRun = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    expect(startRun, 'the send dials its own socket and starts the run').toBeTruthy()
    const startRunOp = JSON.parse(startRun!.params.data) as { op: string; request_id: string }
    expect(startRunOp.op).toBe('start_run')
    const sendSocket = lastFrame<{ type?: string; socket?: number; params?: { socket: number } }>(
      (frame) => frame.method === 'ws.open',
    )
    void sendSocket

    // The run fails: the run errors, the thread says so.
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 2,
      frames: [JSON.stringify({ op: 'run_error', request_id: startRunOp.request_id, runId: 'r-1', error: '网关拒绝了这个回合' })],
    })
    await settle()

    expect(wrapper.text()).toContain('网关拒绝了这个回合')
    // The send button is the send again, not a stop for a run that is over.
    expect(wrapper.findComponent(ComposerBar).props('submitLabel')).toBe('发送')
  })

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
    expect(panel.element.closest('.conversation-turn')).toBeNull()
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
    routes.push({
      prefix: '/api/actions',
      body: [{ id: 'act-exit', kind: 'exit_plan_mode', status: 'pending', session_id: 's-9', payload_json: '{}' }],
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const dock = wrapper.findComponent({ name: 'PlanApprovalDock' })
    expect(dock.exists(), 'the planner waits in the dock').toBe(true)
    // The dock is a page-level surface, never a card of the turn (plan 563).
    expect(dock.element.closest('.conversation-turn')).toBeNull()
    expect(wrapper.findComponent(ComposerBar).attributes('style') ?? '', 'the input steps aside').toContain('display: none')

    // Moving to a conversation with nothing parked gives the input back.
    routes.push({ prefix: '/api/chat/sessions/s-10/messages', body: [] })
    routes.length = 0
    routes.push(
      { prefix: '/api/chat/sessions/s-10/messages', body: [] },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/actions', body: [] },
    )
    transport.onHostMessage({ type: 'openSession', sessionId: 's-10' })
    await settle()
    expect(wrapper.findComponent({ name: 'PlanApprovalDock' }).exists()).toBe(false)
    expect(wrapper.findComponent(ComposerBar).attributes('style') ?? '').not.toContain('display: none')
  })

  it('opens the project consent from the pending rows and answers row by row', async () => {
    routes.push(
      {
        prefix: '/api/v1/projects/p-1/servers/pending',
        body: { mcp: [{ name: 'codegraph', fingerprint: 'fp-1' }], lsp: [], autoAllow: false },
      },
      { prefix: '/api/v1/projects/p-1/servers/consent', body: { ok: true } },
    )
    const wrapper = mountApp()
    await settle()
    // The pill picks the project the conversation runs in; the panel then asks
    // about the servers that project would start.
    await wrapper.findComponent(ComposerBar).vm.$emit('pick-target', { projectId: 'p-1', name: 'repo', root: '/ws/repo' })
    await settle()

    const dialog = wrapper.findComponent({ name: 'ProjectServersConsentDialog' })
    expect(dialog.exists(), 'the consent is a panel surface').toBe(true)
    expect(JSON.stringify(dialog.props())).toContain('codegraph')

    await dialog.vm.$emit('confirm', { allowed: { codegraph: true }, alwaysAllow: true })
    await settle()
    const sent = lastFrame<HttpFrame>((frame) => frame.method === 'http' && String(frame.params?.path ?? '').includes('/servers/consent'))
    expect(sent, 'the answer goes to the host').toBeTruthy()
    expect(sent!.params.method.toUpperCase()).toBe('POST')
  })

  it('toggles the todo checklist from the chip and keeps an update unread until read', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'go' })
    await settle()
    const start = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    const requestId = (JSON.parse(start!.params.data) as { request_id: string }).request_id

    const items = [
      { content: '读 manifest', status: 'completed' },
      { content: '跑门禁', status: 'in_progress' },
      { content: '装机', status: 'pending' },
    ]
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 2,
      frames: [JSON.stringify({ op: 'run_event', request_id: requestId, data: { type: 'plan_updated', payload: { items } } })],
    })
    await settle()

    const bar = wrapper.findComponent(ComposerBar)
    expect(bar.props('todoCountText')).toBe('1/3')
    expect(wrapper.find('[data-testid="todo-list"]').exists(), 'the checklist starts closed').toBe(false)
    await bar.vm.$emit('toggle-todos')
    await settle()
    expect(wrapper.get('[data-testid="todo-list"]').text()).toContain('跑门禁')
    expect(wrapper.getComponent({ name: 'TodoPanel' }).element.closest('.conversation-turn')).toBeNull()

    // A changed row lands unread and stays unread until the reader says so.
    // The first payload is all new, so read it once before the update lands.
    await wrapper.findComponent({ name: 'TodoPanel' }).vm.$emit('read-all')
    await settle()
    expect(wrapper.findComponent({ name: 'TodoPanel' }).props('unread')).toEqual([])
    const next = items.map((item, index) => (index === 2 ? { ...item, status: 'completed' } : item))
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 2,
      frames: [JSON.stringify({ op: 'run_event', request_id: requestId, data: { type: 'plan_updated', payload: { items: next } } })],
    })
    await settle()
    expect(wrapper.findComponent({ name: 'TodoPanel' }).props('unread')).toEqual([2])
    await wrapper.findComponent({ name: 'TodoPanel' }).vm.$emit('read-all')
    await settle()
    expect(wrapper.findComponent({ name: 'TodoPanel' }).props('unread')).toEqual([])
  })

  it('reads the same-tree roster on the bind and again when the server says it changed', async () => {
    routes.push({ prefix: '/api/peers', body: peersPayload() })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    // The bind answers the observer's bind_session: the one moment the page
    // knows it has missed nothing, and so the only read that starts the count.
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'session_bound', session_id: 's-9', request_id: 'observe-1', data: {} })],
    })
    await settle()

    expect(rosterReads()).toHaveLength(1)
    expect(wrapper.get('[data-testid="peer-tree-chip"]').text()).toBe('⇄ 1')

    // A directory change carries no rows: it asks for the read that has them.
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'peer_tree_event', session_id: 's-9' })],
    })
    await settle()
    expect(rosterReads(), 'a change to this conversation reads the roster again').toHaveLength(2)
  })

  it('leaves another conversation\'s peer_tree_event unread', async () => {
    routes.push({ prefix: '/api/peers', body: peersPayload() })
    mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'session_bound', session_id: 's-9', request_id: 'observe-1', data: {} })],
    })
    await settle()
    expect(rosterReads()).toHaveLength(1)

    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'peer_tree_event', session_id: 's-10' })],
    })
    await settle()
    expect(rosterReads(), 'the count is this conversation\'s own').toHaveLength(1)
  })
})

/**
 * The faces the panel owed the web's conversation page (owner 2026-11-27:
 * everything that is not a background batch project gets filled in). Each one
 * is the web's own component, driven here over the same transport.
 */
describe('the webview chat workbench — the faces it owed', () => {
  const sessionRoute = { prefix: '/api/chat/sessions/s-9', body: { id: 's-9', title: '面板', project: { id: 'p-1', name: 'repo', root: '/ws/repo', lastAttachDir: 'shots' } } }

  it('draws no header actions in an empty window, and all of them once a conversation is open', async () => {
    const wrapper = mountApp()
    await settle()
    // 空窗口：没有会话可切、没有子代理、工作台也无内容——三格按钮都不画（owner 2026-11-30）。
    expect(wrapper.find('[data-testid="header-new-chat"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-subagents"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-workbench"]').exists()).toBe(false)

    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    expect(wrapper.find('[data-testid="header-new-chat"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="header-subagents"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="header-workbench"]').exists()).toBe(true)
  })

  it('opens the workbench from the header, and the context ring lands on the context tab', async () => {
    routes.push({ prefix: '/api/agents/roster', body: { records: [] } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    // 可联系的代理面板与入口都不要了（owner 2026-11-30）：代理只经 list agents
    // 消息卡呈现，页头不再留那一格。
    expect(wrapper.find('[data-testid="header-peers"]').exists()).toBe(false)
    expect(wrapper.findComponent({ name: 'PeerDrawer' }).exists()).toBe(false)

    expect(wrapper.findComponent({ name: 'ChatWorkbench' }).exists()).toBe(false)
    await wrapper.get('[data-testid="header-workbench"]').trigger('click')
    await settle()
    const bench = wrapper.findComponent({ name: 'ChatWorkbench' })
    expect(bench.exists(), 'the header opens the workbench').toBe(true)
    expect(bench.props('overlay'), 'the narrow sidebar overlays rather than narrows').toBe(true)
    // The VS Code window already has the project directory in its Explorer.
    expect(bench.props('hideTree'), 'no 工作目录 tab').toBe(true)
    expect(wrapper.find('[data-testid="bench-tab-tree"]').exists()).toBe(false)

    void wrapper
  })

  it('hands live streaming state to the workbench so overview usage follows the turn', async () => {
    routes.push({ prefix: '/api/agents/roster', body: { records: [] } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.get('[data-testid="header-workbench"]').trigger('click')
    await settle()
    expect(wrapper.findComponent({ name: 'ChatWorkbench' }).props('streaming')).toBe(false)

    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'go' })
    await settle()
    expect(wrapper.findComponent({ name: 'ChatWorkbench' }).props('streaming')).toBe(true)

    const sent = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    const requestId = (JSON.parse(sent!.params.data) as { request_id: string }).request_id
    transport.onHostMessage({
      type: 'wsFrame',
      socket: sent!.params.socket,
      frames: [JSON.stringify({ op: 'run_completed', request_id: requestId, runId: 'r-1', text: 'done' })],
    })
    await settle()
    expect(wrapper.findComponent({ name: 'ChatWorkbench' }).props('streaming')).toBe(false)
  })

  it('the deliverable eye sends the file locator to the host, never the display label or an empty path', async () => {
    routes.push({
      prefix: '/api/chat/sessions/s-9',
      body: { id: 's-9', title: '面板', project_type: 'coding', project: { id: 'p-1', name: 'repo', root: '/ws/repo', project_type: 'coding' } },
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const artifact: ArtifactView = {
      sessionId: 's-9', id: 'a-deliv', origin: 'model', name: 'extension.ts', title: 'extension.ts',
      kind: 'text', preview: 'text', size: 100, missing: false, changed: false,
      downloadUrl: '/dl', contentUrl: '/content',
      path: '/ws/repo/editors/vscode/src/extension.ts', relPath: 'editors/vscode/src/extension.ts',
      displayPath: 'editors/vscode/src/extension.ts',
    }
    wrapper.getComponent(ThreadView).vm.$emit('open-deliverable', artifact)
    await settle()
    expect(lastFrame((f) => f.method === 'openDeliverable')?.params).toEqual({ path: '/ws/repo/editors/vscode/src/extension.ts' })

    // Structured present_files rows carry only rel_path: pass it for the host to resolve.
    fakeHost.posted.length = 0
    wrapper.getComponent(ThreadView).vm.$emit('open-deliverable', { ...artifact, path: undefined })
    await settle()
    expect(lastFrame((f) => f.method === 'openDeliverable')?.params).toEqual({ path: 'editors/vscode/src/extension.ts' })

    // A row naming no path at all never fires an invalid empty-path RPC.
    fakeHost.posted.length = 0
    wrapper.getComponent(ThreadView).vm.$emit('open-deliverable', { ...artifact, path: undefined, relPath: undefined, displayPath: undefined })
    await settle()
    expect(lastFrame((f) => f.method === 'openDeliverable')).toBeUndefined()
  })

  it('the context ring opens the workbench on the context tab, whatever was read last', async () => {
    routes.push({ prefix: '/api/agents/roster', body: { records: [] } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    expect(wrapper.findComponent({ name: 'ChatWorkbench' }).exists()).toBe(false)

    await wrapper.findComponent(ComposerBar).vm.$emit('open-context')
    await settle()
    const bench = wrapper.findComponent({ name: 'ChatWorkbench' })
    expect(bench.exists(), 'the ring opens the workbench').toBe(true)
    expect(wrapper.get('[data-testid="bench-tab-context"]').attributes('aria-selected'), 'it lands on the context').toBe('true')
  })

  it('leaves the heartbeat control out of the header', async () => {
    routes.push({
      prefix: '/api/heartbeats',
      body: { records: [{ sessionId: 's-9', intervalSeconds: 900, prompt: '看一眼进度', paused: false }] },
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    // The VS Code header has no heartbeat button (owner 2026-12-21); the web
    // conversation header keeps its own.
    expect(wrapper.findComponent({ name: 'SessionHeartbeat' }).exists()).toBe(false)
    expect(wrapper.find('[data-testid="heartbeat-toggle"]').exists()).toBe(false)
  })

  it('browses the host’s folders from the pill and takes the pick as the target', async () => {
    routes.push({
      prefix: '/api/host/dirs',
      body: { path: '/ws', parent: '/', ancestors: ['/ws', '/'], places: [], entries: [{ name: 'repo', mtime: 1, blocked: false, project: { id: 'p-1', name: 'repo' } }] },
    })
    const wrapper = mountApp()
    await settle()
    expect(wrapper.findComponent({ name: 'FolderDialog' }).exists()).toBe(false)

    await wrapper.findComponent(ComposerBar).vm.$emit('browse-folder')
    await settle()
    const dialog = wrapper.findComponent({ name: 'FolderDialog' })
    expect(dialog.exists(), 'the pill’s browse opens the same folder browser the web uses').toBe(true)

    await dialog.vm.$emit('select', '/ws/repo')
    await settle()
    expect(wrapper.findComponent(ComposerBar).props('target')).toMatchObject({ root: '/ws/repo' })
    expect(wrapper.findComponent({ name: 'FolderDialog' }).exists()).toBe(false)
  })

  it('saves an attached file into the project before it uploads, and only on confirm', async () => {
    routes.push(sessionRoute, { prefix: '/api/v1/projects/p-1/dirs', body: { path: '', entries: [] } }, { prefix: '/api/files', body: { fileId: 'f-1' } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const file = new File(['bytes'], 'paste.png', { type: 'image/png' })
    await wrapper.findComponent(ComposerBar).vm.$emit('files-picked', [{ file, filename: 'paste.png', mediaType: 'image/png' }])
    await settle()

    const dialog = wrapper.findComponent({ name: 'AttachSaveDialog' })
    expect(dialog.props('open'), 'the save-to dialog asks before anything uploads').toBe(true)
    expect(dialog.props('initialDir'), 'it opens on the project’s last attach directory').toBe('shots')
    expect(lastFrame<HttpFrame>((frame) => String(frame.params?.path ?? '') === '/api/files'), 'nothing uploaded yet').toBeFalsy()

    await dialog.vm.$emit('confirm', 'shots')
    await settle()
    const upload = lastFrame<HttpFrame>((frame) => String(frame.params?.path ?? '') === '/api/files')
    expect(upload, 'the confirm uploads over the transport').toBeTruthy()
    expect(upload!.params.method.toUpperCase()).toBe('POST')
    const body = (upload!.params as { body?: unknown }).body
    const text = body instanceof ArrayBuffer ? new TextDecoder().decode(body) : String(body ?? '')
    expect(text, 'the chosen directory rides the upload').toContain('shots')
    expect(text).toContain('paste.png')
    expect(wrapper.findComponent({ name: 'AttachSaveDialog' }).props('open')).toBe(false)
  })

  it('saves a pasted clipboard picture straight into .forebrain/attachments with no dialog', async () => {
    routes.push(
      sessionRoute,
      { prefix: '/api/files', method: 'POST', status: 201, body: { file_id: 'f-1', name: 'image.png' } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const file = new File(['png'], 'image.png', { type: 'image/png' })
    await wrapper.findComponent(ComposerBar).vm.$emit('files-picked', [{
      file, filename: 'image.png', mediaType: 'image/png', fromClipboard: true,
    }])
    await settle()
    await settle()

    const dialog = wrapper.findComponent({ name: 'AttachSaveDialog' })
    expect(dialog.exists() ? dialog.props('open') : false, 'no save-to dialog for a pasted picture').toBe(false)
    const upload = lastFrame<HttpFrame>((frame) => String(frame.params?.path ?? '') === '/api/files')
    expect(upload, 'it uploads at once').toBeTruthy()
    expect(upload!.params.method.toUpperCase()).toBe('POST')
    const body = (upload!.params as { body?: unknown }).body
    const text = body instanceof ArrayBuffer ? new TextDecoder().decode(body) : String(body ?? '')
    expect(text, 'it lands in the project’s attachments folder').toContain('.forebrain/attachments')
    expect(text, 'the folder is created when missing').toContain('create_dir')
    expect(text, 'the save-to dialog’s last directory is left alone').toContain('remember_dir')
    expect(wrapper.find('button[aria-label="移除 image.png"]').exists(), 'the thumbnail chip shows in the composer').toBe(true)
  })

  it('opens a whole command as a document tab of the drawer, and closes it again', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const tab = { id: 'doc:command:abc', kind: 'command' as const, label: '命令 ls', text: 'ls -la', command: 'ls -la' }
    await wrapper.findComponent({ name: 'ThreadView' }).vm.$emit('open-doc', tab)
    await settle()

    const drawer = wrapper.findComponent({ name: 'SubagentDrawer' })
    expect(drawer.exists(), 'a document opens the drawer even with no subagent tab').toBe(true)
    expect(drawer.props('docTabs')).toEqual([tab])
    expect(drawer.props('activeDoc')).toBe('doc:command:abc')
    expect(wrapper.findComponent({ name: 'ToolDocCommand' }).exists(), 'the whole command is the tab’s body').toBe(true)

    await drawer.vm.$emit('close-doc', 'doc:command:abc')
    await settle()
    expect(wrapper.findComponent({ name: 'SubagentDrawer' }).exists()).toBe(false)
  })

  it('opens the subagent a call card names, from the thread', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    routes.push({ prefix: '/api/chat/sessions/s-9/subagents/agent-1/budget', body: { percentLeft: 70 } })
    await wrapper.findComponent({ name: 'ThreadView' }).vm.$emit('open-agent', 'agent-1')
    await settle()
    const drawer = wrapper.findComponent({ name: 'SubagentDrawer' })
    expect(drawer.exists(), 'a call card opens that subagent’s tab').toBe(true)
    expect(drawer.props('active')).toBe('agent-1')
    expect(wrapper.findComponent({ name: 'ThreadView' }).props('activeAgentId'), 'the thread marks the row as here').toBe('agent-1')
  })

  it('offers no browser-backed settings page on this surface', async () => {
    routes.push(sessionRoute)
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    // A failed turn draws the same error card the web draws, but its log entry
    // is a settings page this surface does not have (plan 417): the card is
    // there, the way to the log is not — and nothing is handed to a browser
    // surface that does not exist either.
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'go' })
    await settle()
    const start = lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send')
    const requestId = (JSON.parse(start!.params.data) as { request_id: string }).request_id
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 2,
      frames: [JSON.stringify({ op: 'run_error', request_id: requestId, runId: 'r-1', error: '连接断了' })],
    })
    await settle()

    expect(wrapper.find('[data-testid="run-error"]').exists(), 'the card itself stays').toBe(true)
    expect(wrapper.find('[data-testid="run-error-logs"]').exists()).toBe(false)

    const frame = lastFrame<{ type?: string; method?: string }>((f) => f.method === 'openWebUi')
    expect(frame, 'nothing is sent to a browser surface that does not exist').toBeUndefined()
    expect((transport as unknown as Record<string, unknown>).openWebUi, 'the seam is gone').toBeUndefined()
  })

  it('draws no project pill when the window already has a project open', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-1', name: 'Repo One', root: '/ws/repo', trustLevel: 'trusted' }] } },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo' })
    await settle()

    // 窗口的文件夹就是项目：Explorer 就在旁边，pill 只会重复它（owner 2026-11-30）。
    expect(wrapper.find('[data-testid="project-pill"]').exists()).toBe(false)
    expect(wrapper.findComponent(ProjectPopover).exists(), 'a locked window offers no chooser').toBe(false)
  })

  it('writes a hovered model and effort draft before the first turn', async () => {
    const initial = { id: 'm-low', provider: 'openai', model: 'gpt-low', label: 'GPT Low', efforts: ['low', 'high'], defaultEffort: 'low' }
    const picked = { id: 'm-high', provider: 'openai', model: 'gpt-high', label: 'GPT High', efforts: ['low', 'high'], defaultEffort: 'low' }
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-1', name: 'Repo One', root: '/ws/repo', trustLevel: 'trusted' }] } },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/sessions', method: 'POST', body: { id: 's-new' } },
      { prefix: '/api/chat/sessions/s-new/messages', body: [] },
      { prefix: '/api/chat/sessions/s-new/model', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high', options: [initial, picked] } },
      { prefix: '/api/chat/sessions/s-new/model', method: 'PUT', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high' } },
      { prefix: '/api/chat/model', body: { modelId: 'm-low', provider: 'openai', model: 'gpt-low', effort: 'low', options: [initial, picked] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo' })
    await settle()

    const composer = wrapper.findComponent(ComposerBar)
    await composer.vm.$emit('pick-model', picked, 'high')
    expect(composer.props('sessionModelData')).toMatchObject({ modelId: 'm-high', effort: 'high' })
    await composer.vm.$emit('send', { text: 'hi' })
    await settle()

    const saved = fakeHost.posted.find(
      (frame) => String(frame.params?.method ?? '') === 'PUT'
        && String(frame.params?.path ?? '') === '/api/chat/sessions/s-new/model',
    )
    expect(JSON.parse(String(saved?.params?.body ?? '{}'))).toEqual({
      model_id: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high',
    })
  })

  // A new chat opened from a conversation inherits that conversation's live
  // model (owner 2026-12-18) — the same semantics the terminal's /new and the
  // web page follow, through the same shared reading. The page names the
  // conversation it left, and the first message pins the inherited choice,
  // effort included, as the new conversation's own row.
  it('a new chat opened from a conversation inherits its model and pins it before the first turn', async () => {
    const inherited = { id: 'm-high', provider: 'openai', model: 'gpt-high', label: 'GPT High', efforts: ['low', 'high'], defaultEffort: 'low' }
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-1', name: 'Repo One', root: '/ws/repo', trustLevel: 'trusted' }] } },
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      { prefix: '/api/chat/sessions/s-9/model', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high', options: [inherited] } },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/sessions', method: 'POST', body: { id: 's-new' } },
      { prefix: '/api/chat/sessions/s-new/messages', body: [] },
      { prefix: '/api/chat/sessions/s-new/model', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high', options: [inherited] } },
      { prefix: '/api/chat/sessions/s-new/model', method: 'PUT', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high' } },
      { prefix: '/api/chat/model', body: { modelId: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high', inheritedFrom: 's-9', options: [inherited] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo' })
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    // Back to a new chat: the conversation just left is the source.
    transport.onHostMessage({ type: 'newChat' })
    await settle()
    const asked = fakeHost.posted.find(
      (frame) => frame.method === 'http'
        && String(frame.params?.path ?? '').startsWith('/api/chat/model?from=s-9'),
    )
    expect(asked, 'the default read names the conversation the new chat was opened from').toBeDefined()
    const composer = wrapper.findComponent(ComposerBar)
    expect(composer.props('sessionModelData')).toMatchObject({ modelId: 'm-high', effort: 'high' })

    await composer.vm.$emit('send', { text: 'hi' })
    await settle()
    const saved = fakeHost.posted.find(
      (frame) => String(frame.params?.method ?? '') === 'PUT'
        && String(frame.params?.path ?? '') === '/api/chat/sessions/s-new/model',
    )
    expect(JSON.parse(String(saved?.params?.body ?? '{}'))).toEqual({
      model_id: 'm-high', provider: 'openai', model: 'gpt-high', effort: 'high',
    })
  })

  it('still has a target to send into when creating the multi-root project fails', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [] } },
      { prefix: '/api/v1/projects', method: 'POST', status: 500, body: { error: 'boom' } },
      { prefix: '/api/chat/sessions', method: 'POST', body: { id: 's-new' } },
      { prefix: '/api/chat/sessions/s-new/messages', body: [] },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/team-dir/a', '/ws/team-dir/b'],
      root: '/ws/team-dir',
    })
    await settle()

    // 锁定 ⇒ 不画 pill，但必须有一个能发的 target：发一条，会话就按那目录建。
    expect(wrapper.find('[data-testid="project-pill"]').exists()).toBe(false)
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'hi' })
    await settle()
    const created = fakeHost.posted.find(
      (frame) => String(frame.params?.method ?? '') === 'POST'
        && String(frame.params?.path ?? '') === '/api/chat/sessions',
    )
    expect(String(created?.params?.body ?? '')).toContain('/ws/team-dir')
  })

  it('gates only a fresh batch chat; an opened batch session keeps its composer', async () => {
    routes.length = 0
    routes.push(
      {
        prefix: '/api/v1/projects',
        body: {
          projects: [
            { id: 'p-batch', name: '后台跑批', root: '/ws/batch', trustLevel: 'trusted', projectType: 'batch' },
          ],
        },
      },
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      {
        prefix: '/api/chat/sessions/s-9',
        body: { id: 's-9', title: '任务', project: { id: 'p-batch', name: '后台跑批', root: '/ws/batch', projectType: 'batch' } },
      },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/batch'], root: '/ws/batch' })
    await settle()
    expect(wrapper.find('[data-testid="chat-batch-gate"]').exists(), 'a fresh batch chat takes no conversation').toBe(true)
    expect(wrapper.findComponent(ComposerBar).isVisible(), 'no composer behind the gate').toBe(false)

    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    expect(wrapper.find('[data-testid="chat-batch-gate"]').exists(), 'an opened batch conversation is not gated').toBe(false)
    expect(wrapper.findComponent(ComposerBar).exists(), 'the opened conversation keeps its composer').toBe(true)
  })

  it('a pick in an empty window opens that folder in the current window', async () => {
    const wrapper = mountApp()
    await settle()
    await wrapper.findComponent(ComposerBar).vm.$emit('pick-target', {
      folder: '/ws/newdir', name: 'newdir', root: '/ws/newdir', isNew: true, trustLevel: 'unknown',
    })
    await settle()
    const frame = lastFrame<AnyFrame>((f) => f.method === 'openWorkspaceFolder')
    expect(frame?.params, 'the host receives the picked folder').toMatchObject({ root: '/ws/newdir' })
  })

  it('a pick in a bound window never asks to replace the workspace', async () => {
    routes.push({ prefix: '/api/v1/projects', body: { projects: [] } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo' })
    await settle()
    const before = fakeHost.posted.filter((frame) => frame.method === 'openWorkspaceFolder').length
    await wrapper.findComponent(ComposerBar).vm.$emit('pick-target', {
      projectId: 'p-x', name: 'other', root: '/other', isNew: false, trustLevel: 'trusted',
    })
    await settle()
    const after = fakeHost.posted.filter((frame) => frame.method === 'openWorkspaceFolder').length
    expect(after, 'a window with folders is never replaced').toBe(before)
  })

  it('composerEnterBehavior: newline makes Enter insert a break instead of sending', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [] } },
      { prefix: '/api/chat/sessions', method: 'POST', body: { id: 's-new' } },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/repo'],
      root: '/ws/repo',
      settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'newline' },
    })
    await settle()

    const area = wrapper.get('textarea')
    await area.setValue('hi')
    area.element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    await settle()
    expect(lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send'), 'Enter inserts a break in newline mode').toBeUndefined()

    area.element.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', shiftKey: true, bubbles: true, cancelable: true }))
    await settle()
    expect(lastFrame<WsSendFrame>((frame) => frame.method === 'ws.send'), 'Shift+Enter still sends').toBeDefined()
  })

  it('composer placeholder names the newline shortcut the entered setting leaves free', async () => {
    routes.length = 0
    routes.push({ prefix: '/api/v1/projects', body: { projects: [] } })
    const wrapper = mountApp()
    await settle()
    expect(wrapper.get('textarea').attributes('placeholder')).toBe('输入消息，/ 调出命令，@ 引用文件，Shift+Enter 换行')

    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/repo'],
      root: '/ws/repo',
      settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'newline' },
    })
    await settle()
    expect(wrapper.get('textarea').attributes('placeholder')).toBe('输入消息，/ 调出命令，@ 引用文件，Enter 换行，Shift+Enter 发送')
  })

  it('records trust silently instead of drawing its own box', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/v1/projects', body: { projects: [] } },
      { prefix: '/api/chat/sessions', method: 'POST', body: { id: 's-new' } },
      { prefix: '/api/chat/sessions/s-new/messages', body: [] },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/newdir'], root: '/ws/newdir' })
    await settle()
    await wrapper.findComponent(ComposerBar).vm.$emit('send', { text: 'hi' })
    await settle()

    const methods = fakeHost.posted.map((frame) => frame.method)
    expect(methods, 'trust is recorded with the same silent call the terminal makes').toContain('trust.set')
    expect(methods.includes('trust.ask'), 'the plugin never draws its own trust box').toBe(false)
  })
})

/**
 * The session anchors in the panel (plan 548): the header's way in appears
 * with the first prompt, the list opens on the conversation's prompts, and
 * asking for an earlier page goes through the existing paging read without
 * closing the list.
 */
describe('the webview session anchors (plan 548)', () => {
  it('opens the anchor list from the header and loads an earlier page from it', async () => {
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
  })

  it('shows no anchors entry without prompts, and none on the fresh chat', async () => {
    const wrapper = mountApp()
    await settle()
    // A new chat has no conversation for the list to answer for.
    expect(wrapper.find('[data-testid="header-anchors"]').exists()).toBe(false)
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    expect(wrapper.find('[data-testid="header-new-chat"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="header-anchors"]').exists()).toBe(false)
  })
})

/**
 * The panel's own model management (plans 417 → 422): the model menu's foot
 * sends the reader here, so what it opens has to be the panel's own page —
 * never the VS Code settings editor, which has no models page.
 */
describe('the panel manages models in its own page', () => {
  it('opens the models page from the model menu, not the editor settings', async () => {
    routes.push({ prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } })
    const wrapper = mountApp()
    await settle()
    expect(wrapper.find('[data-testid="settings-page-host"]').exists(), 'nothing is open at the start').toBe(false)

    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-manage"]').trigger('click')
    await settle()

    // The page replaces the conversation rather than covering it.
    expect(wrapper.find('[data-testid="models-settings"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="webview-header"]').exists()).toBe(false)
    const commands = fakeHost.posted.filter((frame) => (frame as { id?: string }).id === 'forebrain.openPluginSettings')
    expect(commands, 'the panel opens its own page, not the settings editor').toHaveLength(0)
  })

  it('comes back to the conversation from the page', async () => {
    routes.push({ prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } })
    const wrapper = mountApp()
    await settle()

    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-manage"]').trigger('click')
    await settle()

    await wrapper.get('[data-testid="models-back"]').trigger('click')
    await settle()

    expect(wrapper.find('[data-testid="models-settings"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="webview-header"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="webview-empty-hero"]').exists()).toBe(true)
  })

  it('signs one service in from its own row, on its own page', async () => {
    routes.push(
      { prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } },
      {
        prefix: '/api/subscriptions',
        body: [{ id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'dead', account: { name: 'li@example.test' } }],
      },
      { prefix: '/api/auth/login/opencode', body: { provider: 'opencode', loginId: 'l-1', status: 'pending' } },
    )
    const wrapper = mountApp()
    await settle()

    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-manage"]').trigger('click')
    await settle()
    await wrapper.get('[data-testid="models-login"]').trigger('click')
    await settle()

    // 订阅登录 goes to the accounts page, one row per service…
    expect(wrapper.find('[data-testid="accounts-settings"]').exists()).toBe(true)
    await wrapper.get('[data-testid="acct-relogin-opencode"]').trigger('click')
    await settle()

    // …and that row's own action opens its sign-in, titled with its name.
    expect(wrapper.find('[data-testid="provider-login"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="login-title"]').text()).toBe('登录 OpenCode')
  })

  it('draws the settings tab when the host opens one, rail and all', async () => {
    routes.push({ prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } })
    const wrapper = mountApp()
    await settle()

    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/repo'],
      root: '/ws/repo',
      settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'send', settingsCount: 10 },
    })
    await settle()
    transport.onHostMessage({ type: 'openSettings', page: 'models' })
    await settle()

    // The tab is this app, not a second one: the same pages behind a rail, and
    // the count is the host's own (plan 423 adds a tenth setting, this page
    // must not have to know).
    expect(wrapper.find('[data-testid="settings-workbench"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="webview-header"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="settings-native-count"]').text()).toBe('（10）')
  })

  it('opens the settings tab on the memory page the host names', async () => {
    routes.push(
      { prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } },
      { prefix: '/api/memories/files', body: { files: [], total: 0, page: 1, pageSize: 50 } },
    )
    const wrapper = mountApp()
    await settle()

    transport.onHostMessage({ type: 'openSettings', page: 'memory' })
    await settle()

    expect(wrapper.find('[data-testid="settings-workbench"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="settings-rail-memory"]').attributes('aria-current')).toBe('true')
    expect(wrapper.find('[data-testid="memories-settings-page"]').exists()).toBe(true)
  })

  it('hands the memory tab the project the window is bound to', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-live', name: 'repo', root: '/ws/repo', project_key: 'key-1' }] } },
      { prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } },
      { prefix: '/api/memories/files', body: { files: [], total: 0, page: 1, pageSize: 50 } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/repo'],
      root: '/ws/repo',
      settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'send', settingsCount: 10 },
    })
    await settle()
    transport.onHostMessage({ type: 'openSettings', page: 'memory' })
    await settle()

    expect(wrapper.find('[data-testid="memories-no-project-scope"]').exists()).toBe(false)
    const ask = fakeHost.posted
      .filter((frame) => frame.method === 'http' && String(frame.params?.path ?? '').startsWith('/api/memories/files'))
      .at(-1)
    const path = String(ask?.params?.path ?? '')
    expect(path).toContain('scope=project')
    expect(path).toContain('project_id=p-live')
  })

  it('keeps the memory tab global-only for a project without a memory scope', async () => {
    routes.length = 0
    routes.push(
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
      { prefix: '/api/v1/projects', body: { projects: [{ id: 'p-live', name: 'repo', root: '/ws/repo' }] } },
      { prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } },
      { prefix: '/api/memories/files', body: { files: [], total: 0, page: 1, pageSize: 50 } },
    )
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({
      type: 'workspace',
      folders: ['/ws/repo'],
      root: '/ws/repo',
      settings: { followUpQueueMode: 'steer', composerEnterBehavior: 'send', settingsCount: 10 },
    })
    await settle()
    transport.onHostMessage({ type: 'openSettings', page: 'memory' })
    await settle()

    expect(wrapper.get('[data-testid="memories-no-project-scope"]').text()).toBeTruthy()
    expect(wrapper.find('[data-testid="memories-scope-project"]').exists()).toBe(false)
    const ask = fakeHost.posted
      .filter((frame) => frame.method === 'http' && String(frame.params?.path ?? '').startsWith('/api/memories/files'))
      .at(-1)
    expect(String(ask?.params?.path ?? '')).toContain('scope=global')
    expect(String(ask?.params?.path ?? '')).not.toContain('project_id')
  })

  it('widens the page into an editor tab when the title bar asks', async () => {
    routes.push({ prefix: '/api/llm-models', body: { models: [], total: 0, page: 1, pageSize: 200 } })
    const wrapper = mountApp()
    await settle()

    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-manage"]').trigger('click')
    await settle()
    await wrapper.get('[data-testid="models-open-tab"]').trigger('click')
    await settle()

    const frame = lastFrame<AnyFrame>((f) => f.method === 'openSettingsTab')
    expect(frame?.params).toMatchObject({ page: 'models' })
  })
})

describe('the webview processes page (plan 520)', () => {
  const runningRow = {
    id: 7, pid: 4711, command: 'npm run dev', work_dir: '/ws/repo', session: 's-9',
    log: '/state/process/7.log', running: true, started_ms: 1700000000000,
    exit_code: 0, exit_signal: 0, log_bytes: 2048,
  }

  it('opens the shared processes panel from the header, reads through the host transport, and closes again', async () => {
    routes.push({ prefix: '/api/v1/processes', body: { processes: [runningRow], count: 1 } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    expect(wrapper.find('[data-testid="header-processes"]').exists(), 'the header carries the processes entry').toBe(true)
    await wrapper.get('[data-testid="header-processes"]').trigger('click')
    await settle()

    const host = wrapper.get('[data-testid="processes-page-host"]')
    expect(host.find('[data-testid="process-row-7"]').text()).toContain('npm run dev')
    expect(host.find('[data-testid="processes-scope-note"]').text()).toContain('gateway 副本')
    expect(
      lastFrame<HttpFrame>((frame) => frame.method === 'http' && String(frame.params?.path ?? '') === '/api/v1/processes'),
      'the list is read through the host transport',
    ).toBeTruthy()

    await wrapper.get('[data-testid="processes-close"]').trigger('click')
    await settle()
    expect(wrapper.find('[data-testid="processes-page-host"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="webview-header"]').exists()).toBe(true)
  })

  it('stops a process from the shared panel through the host transport', async () => {
    routes.push({ prefix: '/api/v1/processes', body: { processes: [runningRow], count: 1 } })
    routes.push({
      prefix: '/api/v1/processes/7/stop',
      method: 'POST',
      body: { ...runningRow, running: false, kill_reason: 'stopped by the user from the processes panel' },
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.get('[data-testid="header-processes"]').trigger('click')
    await settle()

    await wrapper.get('[data-testid="process-stop-7"]').trigger('click')
    await settle()
    const confirm = document.body.querySelector('[data-testid="confirm-ok"]') as HTMLElement | null
    expect(confirm, 'the stop asks for confirmation first').toBeTruthy()
    confirm!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await settle()

    const post = lastFrame<HttpFrame>(
      (frame) =>
        frame.method === 'http' &&
        String(frame.params?.path ?? '') === '/api/v1/processes/7/stop' &&
        String(frame.params?.method ?? '').toUpperCase() === 'POST',
    )
    expect(post, 'the stop is posted through the host transport').toBeTruthy()
    expect(wrapper.find('[data-testid="process-row-7"]').exists(), 'the row leaves only after running:false').toBe(false)
  })

  it('shows the error state inside the processes page when the list read fails', async () => {
    routes.push({
      prefix: '/api/v1/processes',
      status: 500,
      body: { error: 'processes unavailable', message: 'processes unavailable' },
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.get('[data-testid="header-processes"]').trigger('click')
    await settle()

    const host = wrapper.get('[data-testid="processes-page-host"]')
    expect(host.find('[data-testid="processes-error"]').text()).toContain('processes unavailable')
    // The page stays open with its close control while the read is failing.
    expect(host.find('[data-testid="processes-close"]').exists()).toBe(true)
  })
})

// The workbench's 变更文件 tab follows the savepoint gate (plan 565): a
// session whose project cannot rewind files hides it, one that can keeps it —
// the same rule the web applies. The session detail route answers in its
// snake_case wire shape; the axios interceptor camel-cases it.
describe('the workbench changes tab follows the savepoint gate', () => {
  function pushSessionDetail(savepointSupported: boolean, projectType: string) {
    routes.length = 0
    routes.push(
      {
        prefix: '/api/chat/sessions/s-9',
        body: {
          id: 's-9',
          title: 't',
          project_type: projectType,
          savepoint_supported: savepointSupported,
          project: { id: 'p1', name: 'p', root: '/repo', project_type: projectType },
        },
      },
      { prefix: '/api/chat/sessions/s-9/messages', body: [] },
      { prefix: '/api/agents/roster', body: { records: [] } },
      { prefix: '/api/chat/sessions', body: { records: [], total: 0 } },
      { prefix: '/api/v1/projects', body: { records: [] } },
      { prefix: '/api/chat/model', body: { records: [], status: [] } },
    )
  }

  async function openWorkbench() {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    await wrapper.get('[data-testid="header-workbench"]').trigger('click')
    await settle()
    return wrapper
  }

  it('hides the changes tab for an office session whose scope cannot rewind files', async () => {
    pushSessionDetail(false, 'office')
    const wrapper = await openWorkbench()
    const bench = wrapper.findComponent({ name: 'ChatWorkbench' })
    expect(bench.exists(), 'the header opens the workbench').toBe(true)
    expect(bench.props('hideChanges')).toBe(true)
  })

  it('keeps the changes tab for an office session that can rewind files', async () => {
    pushSessionDetail(true, 'office')
    const wrapper = await openWorkbench()
    const bench = wrapper.findComponent({ name: 'ChatWorkbench' })
    expect(bench.exists(), 'the header opens the workbench').toBe(true)
    expect(bench.props('hideChanges')).toBe(false)
  })

  it('hides the changes tab for a batch session', async () => {
    pushSessionDetail(true, 'batch')
    const wrapper = await openWorkbench()
    const bench = wrapper.findComponent({ name: 'ChatWorkbench' })
    expect(bench.exists(), 'the header opens the workbench').toBe(true)
    expect(bench.props('hideChanges')).toBe(true)
  })
})

/**
 * The composer's read-only memory recall chip (plan 586/588): the chip is the
 * web's component, and its footer's Manage memory link is the panel's own —
 * it opens the Forebrain Settings tab on its Memories page through the host.
 */
describe('the composer memory recall chip (plan 586)', () => {
  it('opens the settings tab on its Memories page from the popover footer', async () => {
    routes.push({
      prefix: '/api/chat/sessions/s-9/memories',
      body: {
        recalled: [{
          id: 'r1',
          scope: 'project',
          path: 'memory_summary.md',
          kind: 'summary',
          source: 'injected',
          first_seen: { at: '2026-12-27T09:41:00Z', session_id: 's-9', agent: 'main' },
          tokens: 742,
          excerpt: '- rule one',
        }],
        cited: [],
        counts: { recalled: 1, cited: 0, cited_percent: 0 },
        sessions: [{ id: 's-9', role: 'main' }],
      },
    })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    const chip = wrapper.get('[data-testid="memory-recall-chip"]')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/1')
    await chip.trigger('click')
    await settle()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    // The panel manages memory on its settings page alone: no web pages here.
    expect(wrapper.find('[data-testid="memory-recall-project"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memory-recall-global"]').exists()).toBe(false)

    const manage = wrapper.get('[data-testid="memory-recall-manage"]')
    expect(manage.text()).toBe('管理记忆')
    await manage.trigger('click')
    await settle()
    const frame = lastFrame<AnyFrame>((f) => f.method === 'openSettingsTab')
    expect(frame?.params).toMatchObject({ page: 'memory' })
  })
})

describe('the webview background-process banner (plan 654)', () => {
  const runningRow = {
    id: 7, pid: 4711, command: 'npm run dev', work_dir: '/ws/repo', session: 's-9',
    log: '/state/process/7.log', running: true, started_ms: 1700000000000,
    exit_code: 0, exit_signal: 0, log_bytes: 2048,
  }

  it('restores the banner from the bind snapshot, opens the processes page from View, and counts in the header', async () => {
    routes.push({ prefix: '/api/v1/processes', body: { processes: [runningRow], count: 1 } })
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()

    // The bind snapshot carries the rows with no auto-continues at all: the
    // banner must survive a fresh page (F2/F3).
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({
        op: 'session_bound', session_id: 's-9', request_id: 'observe-1',
        data: { cursor: 0, high_water: 0, processes: [runningRow] },
      })],
    })
    await settle()

    const banner = wrapper.find('[data-testid="background-processes-banner"]')
    expect(banner.exists(), 'the bind snapshot restores the banner').toBe(true)
    expect(banner.text()).toContain('1 个后台进程仍在运行')
    expect(wrapper.get('[data-testid="header-processes-count"]').text()).toBe('1')

    // View opens the same processes page the header button opens.
    await wrapper.get('[data-testid="background-processes-view"]').trigger('click')
    await settle()
    const host = wrapper.get('[data-testid="processes-page-host"]')
    expect(host.find('[data-testid="process-row-7"]').text()).toContain('npm run dev')
    await wrapper.get('[data-testid="processes-close"]').trigger('click')
    await settle()
    expect(wrapper.find('[data-testid="processes-page-host"]').exists()).toBe(false)

    // A live event for this session updates the rows; the empty list hides
    // both the banner and the header count.
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'processes_event', session_id: 's-9', data: { processes: [] } })],
    })
    await settle()
    expect(wrapper.find('[data-testid="background-processes-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-processes-count"]').exists()).toBe(false)
  })

  it('leaves another conversation\'s processes_event unapplied', async () => {
    const wrapper = mountApp()
    await settle()
    transport.onHostMessage({ type: 'openSession', sessionId: 's-9' })
    await settle()
    transport.onHostMessage({
      type: 'wsFrame',
      socket: 1,
      frames: [JSON.stringify({ op: 'processes_event', session_id: 'other-session', data: { processes: [runningRow] } })],
    })
    await settle()
    expect(wrapper.find('[data-testid="background-processes-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="header-processes-count"]').exists()).toBe(false)
  })
})
