import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { readdirSync, readFileSync } from 'fs'
import { dirname, join } from 'path'
import { fileURLToPath } from 'url'

import { openForebrainChatSocket, setForebrainChatSocketTransport, setForebrainFetchTransport, setForebrainHttpAdapter } from '@/lib/api'
import { forebrainApi } from '@/lib/api'
import { onGatewayUnauthorized } from '@/lib/gatewaySession'
import { sendFileRangeToHost } from '@/lib/fileLineLinks'
import { bindHostChannel, HostSocket, installWebviewTransport, WebviewTransport } from './transport'

/**
 * The transport's contract, proven against the shared seams it installs: an
 * axios round trip, a fetch write, a socket's frames, a file range, the theme
 * class — and the invariant that no bearer header or auth material ever
 * appears in webview source, because the host adds the only one.
 */

interface FakeHost {
  postMessage(message: unknown): void
  posted: unknown[]
}

const here = dirname(fileURLToPath(import.meta.url))

let fakeHost: FakeHost
let deliver: (raw: unknown) => void
let transport: WebviewTransport

beforeEach(() => {
  const posted: unknown[] = []
  const postMessage = vi.fn((message: unknown) => {
    posted.push(message)
  })
  fakeHost = { postMessage, posted }
  ;(globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi = () => fakeHost
  transport = installWebviewTransport()
  deliver = bindHostChannel(transport)
})

afterEach(() => {
  setForebrainHttpAdapter(null)
  setForebrainFetchTransport(null)
  setForebrainChatSocketTransport(null)
  delete (globalThis as { acquireVsCodeApi?: unknown }).acquireVsCodeApi
  document.documentElement.classList.remove('dark')
})

/** The single rpc frame posted so far. */
function lastRpc(): { rpc: number; method: string; params: Record<string, unknown> } {
  const frames = fakeHost.posted.filter((m) => (m as { type?: string }).type === 'rpc') as {
    rpc: number
    method: string
    params: Record<string, unknown>
  }[]
  expect(frames.length).toBeGreaterThan(0)
  return frames[frames.length - 1]
}

/** One macrotask: every microtask the axios interceptor chain still owes has
 *  run by the time this resolves, so a frame the call produced is on the wire. */
const tick = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 0))

describe('the axios adapter', () => {
  it('round-trips a read: path joined, answer parsed and camel-cased', async () => {
    const pending = forebrainApi.primaryAgents()
    await tick()
    const frame = lastRpc()
    expect(frame.method).toBe('http')
    expect(frame.params.method).toBe('GET')
    expect(frame.params.path).toBe('/api/agents/primary')
    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: JSON.stringify({ active_id: 'review' }) } })
    await expect(pending).resolves.toEqual({ activeId: 'review' })
  })

  it('serialises params the axios adapters do', async () => {
    const pending = forebrainApi.sessionEvents('s-1', { cursor: 5, limit: 10 })
    await tick()
    const frame = lastRpc()
    expect(String(frame.params.path)).toContain('/api/chat/sessions/s-1/events?')
    expect(String(frame.params.path)).toContain('cursor=5')
    expect(String(frame.params.path)).toContain('limit=10')
    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: '{}' } })
    await pending
  })

  it('rejects a 401 with the response attached, so the session watch fires', async () => {
    const unauthorized = vi.fn()
    onGatewayUnauthorized(unauthorized)
    const pending = forebrainApi.primaryAgents()
    await tick()
    const frame = lastRpc()
    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { status: 401, statusText: 'Unauthorized', headers: {}, body: '' } })
    await expect(pending).rejects.toMatchObject({ response: { status: 401 } })
    expect(unauthorized).toHaveBeenCalledTimes(1)
  })

  it('rejects a 500 through the settle the adapter owns', async () => {
    const pending = forebrainApi.primaryAgents()
    await tick()
    const frame = lastRpc()
    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { status: 500, statusText: 'Internal Server Error', headers: {}, body: 'boom' } })
    await expect(pending).rejects.toThrow(/Internal Server Error/)
  })

  it('surfaces a host refusal without an answer body', async () => {
    const pending = forebrainApi.primaryAgents()
    await tick()
    const frame = lastRpc()
    deliver({ type: 'rpc', rpc: frame.rpc, ok: false, error: '连接已断开' })
    await expect(pending).rejects.toThrow('连接已断开')
  })
})

describe('the fetch shim', () => {
  it('carries a JSON write and rebuilds a Response the caller reads as text', async () => {
    const pending = forebrainApi.createLlmModel({ name: 'gpt', providerId: 'p1' } as never)
    await tick()
    const frame = lastRpc()
    expect(frame.params.method).toBe('POST')
    expect(frame.params.path).toBe('/api/llm-models')
    expect(frame.params.body).toBe(JSON.stringify({ name: 'gpt', provider_id: 'p1' }))
    const body = JSON.stringify({ id: 'm1', provider_id: 'p1' })
    deliver({
      type: 'rpc',
      rpc: frame.rpc,
      ok: true,
      result: { status: 200, statusText: 'OK', headers: { 'content-type': 'application/json' }, body: new TextEncoder().encode(body).buffer },
    })
    await expect(pending).resolves.toEqual({ id: 'm1', providerId: 'p1' })
  })

  it('rebuilds a Response that keeps refusal status readable as data', async () => {
    const pending = forebrainApi.createLlmModel({ name: 'gpt', providerId: 'p1' } as never)
    const frame = lastRpc()
    const body = JSON.stringify({ error: { message: 'duplicate' } })
    deliver({
      type: 'rpc',
      rpc: frame.rpc,
      ok: true,
      result: { status: 400, statusText: 'Bad Request', headers: {}, body: new TextEncoder().encode(body).buffer },
    })
    await expect(pending).rejects.toMatchObject({ status: 400 })
  })

  it('turns an abort into the AbortError a fetch caller expects and cancels the host work', async () => {
    const controller = new AbortController()
    const pending = transport.fetchShim('/api/chat/sessions/s/events', { signal: controller.signal })
    controller.abort()
    await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
    const cancels = fakeHost.posted.filter((m) => (m as { type?: string }).type === 'rpcCancel')
    expect(cancels.length).toBeGreaterThan(0)
  })
})

describe('the attachment upload', () => {
  it('encodes FormData as the multipart body the app server parses', async () => {
    const pending = forebrainApi.filesUpload(new File(['hello world'], 'a.txt', { type: 'text/plain' }), 's-1')
    await tick()
    const frame = lastRpc()
    const contentType = (frame.params.headers as Record<string, string>)['content-type']
    expect(contentType).toMatch(/^multipart\/form-data; boundary=/)
    const bytes = new TextDecoder().decode(frame.params.body as ArrayBuffer)
    expect(bytes).toContain('Content-Disposition: form-data; name="file"; filename="a.txt"')
    expect(bytes).toContain('Content-Type: text/plain')
    expect(bytes).toContain('hello world')
    expect(bytes).toContain('name="session_id"')
    expect(bytes).toContain('s-1')
    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { status: 200, statusText: 'OK', headers: {}, body: new TextEncoder().encode('{"file_id":"f1"}').buffer } })
    await expect(pending).resolves.toEqual({ fileId: 'f1' })
  })
})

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
  it('carries frames in order and keys sends by the host-assigned id', async () => {
    const ws = openForebrainChatSocket()
    expect(ws).toBeInstanceOf(HostSocket)
    const events: string[] = []
    ws.onmessage = (event) => events.push(event.data)
    const opened = vi.fn()
    ws.onopen = opened

    const openCall = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.open') as { rpc: number }
    deliver({ type: 'rpc', rpc: openCall.rpc, ok: true, result: { socket: 7 } })
    // The socket registers under its host id in a microtask after the answer.
    await tick()
    deliver({ type: 'wsState', socket: 7, up: true })
    expect(opened).toHaveBeenCalledTimes(1)

    deliver({ type: 'wsFrame', socket: 7, frames: ['{"op":"a"}', '{"op":"b"}'] })
    expect(events).toEqual(['{"op":"a"}', '{"op":"b"}'])

    ws.send('{"op":"start_run"}')
    const sent = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.send') as { params: { socket: number; data: string } }
    expect(sent.params).toEqual({ socket: 7, data: '{"op":"start_run"}' })

    deliver({ type: 'wsState', socket: 7, up: false })
    expect(ws.readyState).toBe(HostSocket.CLOSED)
    expect(() => ws.send('x')).toThrow(/not open/)
  })

  it('holds the link state and the frames that arrive before the ws.open answer', async () => {
    const ws = openForebrainChatSocket()
    const opened = vi.fn()
    const events: string[] = []
    ws.onopen = opened
    ws.onmessage = (event) => events.push(event.data)
    const openCall = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.open') as { rpc: number }
    // The app-server announces the socket before the host can post its answer.
    deliver({ type: 'wsState', socket: 7, up: true })
    deliver({ type: 'wsFrame', socket: 7, frames: ['{"op":"connected"}'] })
    deliver({ type: 'rpc', rpc: openCall.rpc, ok: true, result: { socket: 7 } })
    await tick()
    expect(opened).toHaveBeenCalledTimes(1)
    expect(events).toEqual(['{"op":"connected"}'])
    ws.send('{"op":"bind_session"}')
    const sent = fakeHost.posted.find((m) => (m as { method?: string }).method === 'ws.send') as { params: { socket: number } }
    expect(sent.params.socket).toBe(7)
  })
})

describe('the file range and the theme', () => {
  it('sends prose file:line links to the host over the rpc', () => {
    sendFileRangeToHost({ path: 'pkg/a.go', from: 3, to: 7 })
    const frame = lastRpc()
    expect(frame.method).toBe('openFileRange')
    expect(frame.params).toEqual({ path: 'pkg/a.go', startLine: 3, endLine: 7 })
  })

  it('toggles the dark class the main.css family answers to', () => {
    deliver({ type: 'theme', dark: true })
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    deliver({ type: 'theme', dark: false })
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })

  it('the install wires the inbound window channel, not just the test handle', () => {
    // The host posts to the webview; the app receives it as a window message.
    // Pumping onHostMessage by hand (the deliver handle) would pass even if the
    // install never listened — so this drives the real channel the host uses.
    document.documentElement.classList.remove('dark')
    window.dispatchEvent(new MessageEvent('message', { data: { type: 'theme', dark: true } }))
    expect(document.documentElement.classList.contains('dark')).toBe(true)
    window.dispatchEvent(new MessageEvent('message', { data: { type: 'theme', dark: false } }))
    expect(document.documentElement.classList.contains('dark')).toBe(false)
  })
})

/** Every production source under src/, subdirectories included: the invariant
 *  must keep biting as Steps 4–9 add components and composables below. */
function collectSources(dir: string): string[] {
  const sources: string[] = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory()) sources.push(...collectSources(full))
    else if (entry.isFile() && /\.(ts|vue)$/.test(entry.name) && !entry.name.includes('.test.')) {
      sources.push(readFileSync(full, 'utf-8'))
    }
  }
  return sources
}

describe('the language override', () => {
  it('hands the override to its listener; empty means follow VS Code', () => {
    const seen: string[] = []
    transport.onLocale((locale) => seen.push(locale))
    deliver({ type: 'locale', locale: 'zh-cn' })
    deliver({ type: 'locale', locale: '' })
    expect(seen).toEqual(['zh-cn', ''])
  })

  it('asks the host to open a folder in this window', () => {
    transport.openWorkspaceFolder('/ws/newdir')
    expect(fakeHost.posted.at(-1)).toMatchObject({ type: 'rpc', method: 'openWorkspaceFolder', params: { root: '/ws/newdir' } })
  })

  // A page the reader has to see outside the panel leaves through the host,
  // which is the only side that owns a browser and owns the address guard.
  it('hands an address to the host’s opener and returns its answer untouched', async () => {
    const call = transport.openExternal('https://a.b/c')
    const frame = lastRpc()
    expect(frame).toMatchObject({ method: 'openExternal', params: { url: 'https://a.b/c' } })

    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { opened: false, reason: 'scheme' } })
    await expect(call).resolves.toEqual({ opened: false, reason: 'scheme' })
  })

  // The settings page's own title bar widens it: the same page in an editor
  // tab, asked for by name so the tab opens on the page the reader was on.
  it('asks the host for a settings page in an editor tab', async () => {
    const call = transport.openSettingsTab('accounts')
    const frame = lastRpc()
    expect(frame).toMatchObject({ method: 'openSettingsTab', params: { page: 'accounts' } })

    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: null })
    await expect(call).resolves.toBeNull()
  })

  // A settings tab is this same app in the editor area: the host names the page
  // it was opened on, and anything it does not name is the models list.
  it('hands the settings tab’s page to its listener', () => {
    const seen: string[] = []
    transport.onOpenSettings((page) => seen.push(page))
    deliver({ type: 'openSettings', page: 'accounts' })
    deliver({ type: 'openSettings', page: 'models' })
    deliver({ type: 'openSettings', page: 'memory' })
    deliver({ type: 'openSettings', page: 'nonsense' })
    expect(seen).toEqual(['accounts', 'models', 'memory', 'models'])
  })

  // The tree's 「扩展设置（N）」 is the host's own count of what it contributes.
  it('carries the settings count the host reports, and reads a missing one as none', () => {
    const seen: { count?: number }[] = []
    transport.onWorkspace((frame) => seen.push({ count: frame.settings?.settingsCount }))
    deliver({ type: 'workspace', folders: [], settings: { settingsCount: 10 } })
    deliver({ type: 'workspace', folders: [] })
    expect(seen).toEqual([{ count: 10 }, { count: 0 }])
  })

  // A tool image is read by the host — it owns the bytes and the file it writes
  // them to — and the page only names the image and the view it belongs to.
  it('loads a tool image through the host and answers its two addresses', async () => {
    const call = transport.loadWorkspaceImage('/proj/shot.png', { sessionId: 's1' })
    const frame = lastRpc()
    expect(frame).toMatchObject({
      method: 'loadWorkspaceImage',
      params: { path: '/proj/shot.png', scope: { sessionId: 's1' } },
    })

    deliver({
      type: 'rpc',
      rpc: frame.rpc,
      ok: true,
      result: { src: 'https://file+.vscode-resource.vscode-cdn.net/images/ab.png', fileUri: 'file:///storage/images/ab.png' },
    })
    await expect(call).resolves.toEqual({
      src: 'https://file+.vscode-resource.vscode-cdn.net/images/ab.png',
      fileUri: 'file:///storage/images/ab.png',
    })
  })

  it('asks the host once for one image and view, however often a card opens', async () => {
    const first = transport.loadWorkspaceImage('/proj/shot.png', { sessionId: 's1' })
    const frame = lastRpc()
    const before = fakeHost.posted.length
    const second = transport.loadWorkspaceImage('/proj/shot.png', { sessionId: 's1' })
    expect(fakeHost.posted.length).toBe(before)

    deliver({ type: 'rpc', rpc: frame.rpc, ok: true, result: { src: 'https://x/ab.png', fileUri: 'file:///ab.png' } })
    await expect(Promise.all([first, second])).resolves.toEqual([
      { src: 'https://x/ab.png', fileUri: 'file:///ab.png' },
      { src: 'https://x/ab.png', fileUri: 'file:///ab.png' },
    ])
    // A different view of the same path is a different read.
    void transport.loadWorkspaceImage('/proj/shot.png', { sessionId: 's2' })
    expect(lastRpc().params.scope).toEqual({ sessionId: 's2' })
  })

  it('answers an image the host could not load with no addresses at all', async () => {
    const call = transport.loadWorkspaceImage('/proj/gone.png', { sessionId: 's1' })
    const frame = lastRpc()
    deliver({ type: 'rpc', rpc: frame.rpc, ok: false, error: 'the host could not read it' })
    await expect(call).resolves.toEqual({ src: '', fileUri: '' })

    // Not remembered: opening the card again asks again, in case it is there now.
    void transport.loadWorkspaceImage('/proj/gone.png', { sessionId: 's1' })
    expect(lastRpc().method).toBe('loadWorkspaceImage')
  })
})

describe('the token invariant', () => {
  it('no webview source sets auth material — the host adds the only bearer header', () => {
    for (const source of collectSources(here)) {
      // Code shapes only: a quoted header name or a literal `Bearer ` prefix.
      expect(source).not.toMatch(/['"]authorization['"]|['"]cookie['"]|Bearer\s/)
    }
  })
})
