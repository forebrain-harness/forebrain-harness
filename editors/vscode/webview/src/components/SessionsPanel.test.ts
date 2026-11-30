import { afterEach, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import type { InternalAxiosRequestConfig, AxiosResponse } from 'axios'
import { setForebrainHttpAdapter } from '@/lib/api'
import SessionsPanel from './SessionsPanel.vue'

/** Dispatches axios traffic by path prefix, the way the host RPC routes it.
 *  A route may queue its answers: each entry carries its own body and status,
 *  the first hit taking the first entry and so on, staying on the last one.
 *  The params ride in `config.params` as the URLSearchParams listParams built,
 *  so the log records them through their string form. */
function stubHttp(routes: Array<{ prefix: string; queue?: Array<{ status?: number; body: unknown }> }>) {
  const paramLog: Array<Record<string, unknown>> = []
  const cursors = new Map<object, number>()
  setForebrainHttpAdapter(async (config: InternalAxiosRequestConfig) => {
    const url = `${String(config.baseURL ?? '')}${String(config.url ?? '')}`
    const raw = config.params
    const search = raw instanceof URLSearchParams ? raw : new URLSearchParams()
    paramLog.push({ __url: url, q: search.get('q'), page: search.get('page'), projectId: search.get('project_id') })
    const route = routes.find((r) => url.startsWith(r.prefix))
    let body: unknown = { error: 'no route' }
    let status = route ? 200 : 404
    if (route && route.queue) {
      const taken = cursors.get(route) ?? 0
      cursors.set(route, taken + 1)
      const entry = route.queue[Math.min(taken, route.queue.length - 1)]
      body = entry.body
      status = entry.status ?? 200
    }
    const answer = {
      data: JSON.stringify(body),
      status,
      statusText: '',
      headers: {},
      config,
    } as AxiosResponse
    if (status >= 400) return Promise.reject({ response: answer, config, message: `HTTP ${status}` })
    return Promise.resolve(answer)
  })
  return paramLog
}

const listBody = {
  records: [
    { id: 's-1', title: '评审 391', createTime: '2026-11-27T10:00:00Z', updateTime: '2026-11-27T11:00:00Z', source: '', projectName: 'forebrain-harness' },
    { id: 's-2', title: null, createTime: '2026-11-27T09:00:00Z', updateTime: '2026-11-27T09:30:00Z', source: '', projectName: '' },
  ],
  total: 2,
}

/** The chain from adapter answer to drawn DOM crosses several microtasks and
 *  Vue's own render tick; give it real time. */
async function flush() {
  for (let i = 0; i < 6; i += 1) await new Promise((resolve) => setTimeout(resolve, 25))
}

afterEach(() => setForebrainHttpAdapter(null))

describe('the sessions view', () => {
  // The scoping rule lives in the server's SQL (conversationsWhere keeps only
  // ''/workshop sources and non-batch projects), so the plugin sends no source
  // field and the view does no filtering of its own. This pins that boundary:
  // whatever the endpoint returns is what is drawn — no dead client filter.
  it('renders exactly what the conversations endpoint returns (no client-side source filter)', async () => {
    const body = {
      records: [
        { id: 's-cron', title: '定时任务', updateTime: '2026-11-27T10:00:00Z', source: 'cron', projectName: 'p' },
        { id: 's-ok', title: '评审', updateTime: '2026-11-27T11:00:00Z', source: '', projectName: 'p' },
      ],
      total: 2,
    }
    stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: 'p-1', scopeReady: true } })
    await flush()
    expect(wrapper.findAll('[data-testid="sessions-row"]')).toHaveLength(2)
    expect(wrapper.text()).toContain('定时任务')
  })

  it('lists the shared session store: title, project, time, and the row the chat has open', async () => {
    stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { activeSessionId: 's-1', projectId: 'p-1', scopeReady: true } })
    await flush()
    const rows = wrapper.findAll('[data-testid="sessions-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('评审 391')
    expect(rows[0].classes()).toContain('wv-sess-row--on')
    expect(rows[1].text()).toContain('未命名对话')
    expect(wrapper.text()).toContain('forebrain-harness')
    // The moment is a date and a time, not a clock alone: two conversations a
    // day apart read as two different moments in this list (owner 2026-11-30).
    expect(rows[0].get('.wv-sess-time').text()).toMatch(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/)
  })

  it("asks for this window's project only, never every project's conversations", async () => {
    const paramLog = stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: 'p-1', scopeReady: true } })
    await flush()
    const asked = paramLog.filter((params) => String(params.__url).startsWith('/api/chat/sessions'))
    expect(asked).toHaveLength(1)
    expect(asked[0].projectId).toBe('p-1')
    expect(wrapper.findAll('[data-testid="sessions-row"]')).toHaveLength(2)
  })

  it('asks nothing before the host has named the window folder, and lists nothing then', async () => {
    const paramLog = stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: '', scopeReady: false } })
    await flush()
    expect(paramLog.filter((params) => String(params.__url).startsWith('/api/chat/sessions'))).toHaveLength(0)
    expect(wrapper.find('[data-testid="sessions-loading"]').exists()).toBe(true)
  })

  it('a folder that is not a project yet lists no conversations of its own', async () => {
    const paramLog = stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: '', scopeReady: true } })
    await flush()
    expect(paramLog.filter((params) => String(params.__url).startsWith('/api/chat/sessions'))).toHaveLength(0)
    expect(wrapper.get('[data-testid="sessions-empty"]').text()).toContain('暂无会话')
  })

  it('opens the picked conversation and offers the new chat', async () => {
    stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { activeSessionId: '', projectId: 'p-1', scopeReady: true } })
    await flush()
    await wrapper.findAll('[data-testid="sessions-row"]')[1].trigger('click')
    expect(wrapper.emitted('open')?.[0]).toEqual(['s-2'])
    await wrapper.get('[data-testid="sessions-new-chat"]').trigger('click')
    expect(wrapper.emitted('create')).toHaveLength(1)
  })

  it('says the load failed and gets back in through retry', async () => {
    const paramLog = stubHttp([{ prefix: '/api/chat/sessions', queue: [{ status: 500, body: { error: '连接已断开' } }, { body: listBody }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: 'p-1', scopeReady: true } })
    await flush()
    expect(wrapper.get('[data-testid="sessions-error"]').text()).toContain('会话加载失败')
    // The way back in: the retry, hitting the same list again.
    await wrapper.get('[data-testid="sessions-retry"]').trigger('click')
    await flush()
    await flush()
    expect(wrapper.find('[data-testid="sessions-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="sessions-row"]')).toHaveLength(2)
    expect(paramLog.some((params) => String(params.__url).startsWith('/api/chat/sessions'))).toBe(true)
    expect(paramLog).toHaveLength(2)
  })

  it('searches server-side and says when nothing matches', async () => {
    const paramLog = stubHttp([{ prefix: '/api/chat/sessions', queue: [{ body: listBody }, { body: { records: [], total: 0 } }] }])
    const wrapper = mount(SessionsPanel, { props: { projectId: 'p-1', scopeReady: true } })
    await flush()
    const input = wrapper.get('[data-testid="sessions-search"]')
    await input.setValue('391')
    // The debounce settles before the request goes out.
    await new Promise((resolve) => setTimeout(resolve, 400))
    expect(wrapper.get('[data-testid="sessions-empty"]').text()).toContain('没有匹配的会话')
    expect(paramLog.some((params) => params.q === '391')).toBe(true)
  })

  it('pages on load-more when the server says there is more', async () => {
    const paramLog = stubHttp([
      {
        prefix: '/api/chat/sessions',
        queue: [
          { body: { records: [listBody.records[0]], total: 2 } },
          { body: { records: [listBody.records[1]], total: 2 } },
        ],
      },
    ])
    const wrapper = mount(SessionsPanel, { props: { projectId: 'p-1', scopeReady: true } })
    await flush()
    expect(wrapper.find('[data-testid="sessions-load-more"]').exists()).toBe(true)
    await wrapper.get('[data-testid="sessions-load-more"]').trigger('click')
    await flush()
    expect(wrapper.findAll('[data-testid="sessions-row"]')).toHaveLength(2)
    expect(paramLog.some((params) => params.page === '2')).toBe(true)
  })
})
