import { beforeEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import SessionsApp from './SessionsApp.vue'
import { installWebviewTransport, TRANSPORT_KEY, type WebviewTransport } from './transport'

interface AnyFrame { type?: string; rpc?: number; method?: string; params?: Record<string, unknown> }

const routes: Array<{ prefix: string; status?: number; body?: unknown; method?: string }> = []

const fakeHost = {
  posted: [] as AnyFrame[],
  postMessage(message: unknown) {
    const frame = message as AnyFrame
    this.posted.push(frame)
    if (frame.type === 'rpc' && frame.method === 'http') {
      const path = String(frame.params?.path ?? '')
      const method = String(frame.params?.method ?? 'GET')
      const hit = routes
        .filter((route) => (route.method ?? 'GET') === method)
        .sort((a, b) => b.prefix.length - a.prefix.length)
        .find((route) => path.startsWith(route.prefix))
      const status = hit ? (hit.status ?? 200) : 404
      const body = hit?.body ?? { error: 'no route' }
      queueMicrotask(() => {
        transport.onHostMessage({
          type: 'rpc', rpc: frame.rpc, ok: true,
          result: { status, statusText: '', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) },
        })
      })
    }
  },
}

let transport: WebviewTransport

/** The list requests the view made, as the project they were scoped to. */
function askedProjects(): Array<string | null> {
  return fakeHost.posted
    .filter((frame) => String(frame.params?.path ?? '').startsWith('/api/chat/sessions'))
    .map((frame) => {
      const path = String(frame.params?.path ?? '')
      const query = path.includes('?') ? path.slice(path.indexOf('?') + 1) : ''
      return new URLSearchParams(query).get('project_id')
    })
}

async function settle() {
  for (let i = 0; i < 8; i += 1) await new Promise((resolve) => setTimeout(resolve, 25))
}

beforeEach(() => {
  routes.length = 0
  fakeHost.posted.length = 0
  routes.push(
    { prefix: '/api/chat/sessions', body: { records: [{ id: 's-1', title: '评审 391', updateTime: '2026-11-27T11:00:00Z' }], total: 1 } },
    { prefix: '/api/v1/projects', body: { projects: [
      { id: 'p-other', name: 'chatibs_audit_agent', root: '/ws/chatibs' },
      { id: 'p-this', name: 'forebrain-harness', root: '/ws/repo/' },
    ] } },
  )
  ;(globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi = () => fakeHost
  transport = installWebviewTransport()
})

describe('the sessions view of a window', () => {
  it("lists the conversations of the project this window's folder is", async () => {
    const wrapper = mount(SessionsApp, { global: { provide: { [TRANSPORT_KEY as symbol]: transport } } })
    await settle()
    // Nothing is asked before the host says which folder this window has.
    expect(askedProjects()).toHaveLength(0)

    transport.onHostMessage({ type: 'workspace', folders: ['/ws/repo'], root: '/ws/repo' })
    await settle()

    // The window's folder is project p-this (a trailing separator is the same
    // root); the other project's conversations are never asked for.
    expect(askedProjects()).toEqual(['p-this'])
    expect(wrapper.findAll('[data-testid="sessions-row"]')).toHaveLength(1)
  })

  it('a window whose folder is no project yet has no conversations to borrow', async () => {
    const wrapper = mount(SessionsApp, { global: { provide: { [TRANSPORT_KEY as symbol]: transport } } })
    await settle()
    transport.onHostMessage({ type: 'workspace', folders: ['/ws/unrelated'], root: '/ws/unrelated' })
    await settle()

    expect(askedProjects()).toHaveLength(0)
    expect(wrapper.find('[data-testid="sessions-empty"]').exists()).toBe(true)
  })
})
