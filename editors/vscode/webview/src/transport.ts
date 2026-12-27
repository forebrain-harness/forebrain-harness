// The transport the chat webview rides on: every call it makes is one
// postMessage RPC to the extension host, which adds the bearer header no page
// ever sees. Installing this (once, at startup) redirects the shared seams the
// web app already routes through — the axios adapter, the fetch the API
// helpers use, the chat socket opener and the file:line range sender — so the
// composables and components behave identically to a browser tab, byte for
// byte, with only the carrier swapped.
//
// Frame vocabulary mirrors editors/vscode/src/webviewRpc.ts.
import axios, { AxiosError, CanceledError, type AxiosResponse, type InternalAxiosRequestConfig } from 'axios'
import type { InjectionKey } from 'vue'
import {
  setForebrainChatSocketTransport,
  setForebrainFetchTransport,
  setForebrainHttpAdapter,
  type WorkspaceScope,
} from '@/lib/api'
import { setNativeFileRangeSender, type FileLineRef } from '@/lib/fileLineLinks'
import type { OpenExternalResult } from '@/composables/provideSurfaceNavigation'

/** One workspace frame: this window's folders, the directory a conversation
 *  runs in, and the panel settings the host owns. */
export interface WorkspaceFrame {
  folders: string[]
  root?: string
  settings?: {
    followUpQueueMode: 'steer' | 'queue'
    composerEnterBehavior: 'send' | 'newline'
    /** How many settings the extension contributes. */
    settingsCount: number
  }
}

/** One loaded tool image's two addresses — the host's answer, unchanged. */
export interface WorkspaceImage {
  readonly src: string
  readonly fileUri: string
}

interface VsCodeApi {
  postMessage(message: unknown): void
}

declare function acquireVsCodeApi(): VsCodeApi

/** main.ts provides the one transport under this key; surfaces that must call
 *  the host directly (the workbench's trust question, session steering) read
 *  it back. Components that can stay transport-free take props instead. */
export const TRANSPORT_KEY: InjectionKey<WebviewTransport> = Symbol('forebrain.transport')

/** The slice of a cancellation signal the adapter needs; axios hands a
 *  `GenericAbortSignal`, whose optional listeners this covers. */
interface AbortSignalLike {
  readonly aborted: boolean
  addEventListener?(type: 'abort', listener: () => void, options?: { once?: boolean }): void
  removeEventListener?(type: 'abort', listener: () => void): void
}

/** The fields an axios config carries that the adapter has to honour. */
interface Pending {
  resolve: (value: unknown) => void
  reject: (reason: Error) => void
}

/** One socket note the host pushed before the page knew the id it belongs to. */
type SocketNote =
  | { type: 'wsState'; up: boolean; error?: string }
  | { type: 'wsFrame'; frames: string[] }

function rpcGenerationKey(generation: string, rpc: number): string {
  return `${generation}:${rpc}`
}

export class WebviewTransport {
  private readonly pending = new Map<string, Pending>()
  private readonly sockets = new Map<number, HostSocket>()
  /** Notes that raced the ws.open answer: the host id reaches the page before the
   *  socket registers, so its first link state and frames wait here and are
   *  replayed in arrival order — the webview's half of the race
   *  webviewRpc.pendingNotes already covers on the host's side. */
  private readonly pendingNotes = new Map<number, SocketNote[]>()
  private nextId = 0
  /** Loaded tool images by image path and file view: one read per image. */
  private readonly imageLoads = new Map<string, Promise<WorkspaceImage>>()
  private openSessionHandler: ((sessionId: string) => void) | null = null
  private activeSessionHandler: ((sessionId: string) => void) | null = null
  private workspaceHandler: ((frame: WorkspaceFrame) => void) | null = null
  private localeHandler: ((locale: string) => void) | null = null
  private newChatHandler: (() => void) | null = null
  private openSettingsHandler: ((page: 'models' | 'accounts' | 'suggestions' | 'memory') => void) | null = null

  constructor(private readonly host: VsCodeApi, private readonly generation = '0') {}

  /** Registers what the chat app does when the host hands it a session to
   *  open — the Sessions view's pick arriving. */
  onOpenSession(handler: (sessionId: string) => void): void {
    this.openSessionHandler = handler
  }

  /** Registers what a Sessions view does when the chat's open session moves. */
  onActiveSession(handler: (sessionId: string) => void): void {
    this.activeSessionHandler = handler
  }

  /** Registers what the app does when this window's folder layout arrives. */
  onWorkspace(handler: (frame: WorkspaceFrame) => void): void {
    this.workspaceHandler = handler
  }

  /** Registers what the app does when the host opens a settings tab on it
   *  (plan 422): the page the tab was opened on. */
  onOpenSettings(handler: (page: 'models' | 'accounts' | 'suggestions' | 'memory') => void): void {
    this.openSettingsHandler = handler
  }

  /** Registers what the app does when the host asks for a fresh chat. */
  onNewChat(handler: () => void): void {
    this.newChatHandler = handler
  }

  /** Registers the language override; empty means follow VS Code's own. */
  onLocale(handler: (locale: string) => void): void {
    this.localeHandler = handler
  }

  /** Opens a folder in this window; the host refuses when folders are already open. */
  openWorkspaceFolder(root: string): void {
    void this.request('openWorkspaceFolder', { root })
  }

  /** The one inbound gate: RPC answers, socket frames, theme pushes, session
   *  steering and the window's workspace layout. */
  onHostMessage(raw: unknown): void {
    if (typeof raw !== 'object' || raw === null) return
    const frame = raw as { type?: unknown };
    if (frame.type === 'theme') {
      this.applyTheme(raw as { dark?: unknown });
      return
    }
    if (frame.type === 'openSession') {
      const sessionId = String((raw as { sessionId?: unknown }).sessionId ?? '').trim();
      if (sessionId) this.openSessionHandler?.(sessionId);
      return
    }
    if (frame.type === 'activeSession') {
      const sessionId = String((raw as { sessionId?: unknown }).sessionId ?? '').trim();
      if (sessionId) this.activeSessionHandler?.(sessionId);
      return
    }
    if (frame.type === 'workspace') {
      const { folders, root, settings } = raw as { folders?: unknown; root?: unknown; settings?: unknown }
      const parsedSettings = (typeof settings === 'object' && settings !== null ? settings : {}) as Record<string, unknown>
      this.workspaceHandler?.({
        folders: Array.isArray(folders) ? folders.map((folder) => String(folder)) : [],
        root: typeof root === 'string' ? root : undefined,
        settings: {
          followUpQueueMode: parsedSettings.followUpQueueMode === 'queue' ? 'queue' : 'steer',
          composerEnterBehavior: parsedSettings.composerEnterBehavior === 'newline' ? 'newline' : 'send',
          // The settings tree's 「扩展设置（N）」: the host's own count of what
          // it contributes, never a number written down here.
          settingsCount: Number.isFinite(Number(parsedSettings.settingsCount))
            ? Number(parsedSettings.settingsCount)
            : 0,
        },
      })
      return
    }
    if (frame.type === 'openSettings') {
      const asked = (raw as { page?: unknown }).page
      this.openSettingsHandler?.(asked === 'accounts' || asked === 'suggestions' || asked === 'memory' ? asked : 'models')
      return
    }
    if (frame.type === 'newChat') {
      this.newChatHandler?.()
      return
    }
    if (frame.type === 'locale') {
      this.localeHandler?.(String((raw as { locale?: unknown }).locale ?? ''))
      return
    }
    if (frame.type === 'wsFrame') {
      const { socket, frames } = raw as { socket?: unknown; frames?: unknown };
      if (typeof socket !== 'number') return
      const target = this.sockets.get(socket);
      if (target) {
        this.applyFrames(target, Array.isArray(frames) ? frames.map((data) => String(data)) : [])
        return
      }
      this.hold(socket, { type: 'wsFrame', frames: Array.isArray(frames) ? frames.map((data) => String(data)) : [] })
      return
    }
    if (frame.type === 'wsState') {
      const { socket, up, error } = raw as { socket?: unknown; up?: unknown; error?: unknown };
      if (typeof socket !== 'number') return
      const target = this.sockets.get(socket);
      if (target) {
        this.applyState(target, up === true, typeof error === 'string' ? error : undefined)
        return
      }
      this.hold(socket, { type: 'wsState', up: up === true, error: typeof error === 'string' ? error : undefined })
      return
    }
    if (frame.type !== 'rpc') return
    const { rpc, ok, result, error, generation } = raw as { rpc?: unknown; ok?: unknown; result?: unknown; error?: unknown; generation?: unknown };
    const key = rpcGenerationKey(typeof generation === 'string' ? generation : this.generation, typeof rpc === 'number' ? rpc : -1)
    const pending = this.pending.get(key);
    if (!pending) return
    this.pending.delete(key)
    if (ok === true) pending.resolve(result)
    else pending.reject(new Error(typeof error === 'string' ? error : 'the host refused the request'))
  }

  /** One correlated call. */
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
      if (signal.aborted) return onAbort()
      signal.addEventListener?.('abort', onAbort, { once: true })
      call.then(
        (value) => {
          signal.removeEventListener?.('abort', onAbort)
          resolve(value)
        },
        (reason: Error) => {
          signal.removeEventListener?.('abort', onAbort)
          reject(reason)
        },
      )
    })
  }

  /** The axios adapter: one request in, an axios answer out — settle included,
   *  which the built-in adapters own and a custom one must reproduce. */
  async httpRequest(config: InternalAxiosRequestConfig): Promise<AxiosResponse> {
    const headers = headerMap(config.headers)
    const body = await encodeBody(config.data, headers)
    const binary = config.responseType === 'arraybuffer' || config.responseType === 'blob'
    let reply: Reply
    try {
      reply = await this.request<Reply>(
        'http',
        {
          method: String(config.method ?? 'get').toUpperCase(),
          path: joinPath(config.baseURL, config.url, config.params),
          headers,
          body,
          binary,
        },
        config.signal as AbortSignalLike | undefined,
      )
    } catch (err) {
      if (axios.isCancel(err)) throw err
      // A refusal without an answer body: surface it the way the built-in
      // adapters surface a network failure, so getErrorMessage reads it.
      throw new AxiosError(err instanceof Error ? err.message : String(err), AxiosError.ERR_BAD_OPTION, config)
    }
    const response: AxiosResponse = {
      data: reply.body,
      status: reply.status,
      statusText: reply.statusText,
      headers: reply.headers,
      config,
    }
    if (!config.validateStatus || config.validateStatus(response.status)) return response
    // Same shape the built-in adapters reject with: the 401 watch upstream
    // reads `error.response.status`.
    throw new AxiosError(
      response.statusText || `Request failed with status code ${response.status}`,
      response.status === 401 ? AxiosError.ERR_BAD_RESPONSE : AxiosError.ERR_BAD_REQUEST,
      config,
      {},
      response,
    )
  }

  /** The fetch the API helpers ride on. The answer is always rebuilt from
   *  bytes, so a caller reading `blob()` or `arrayBuffer()` sees the file and
   *  a caller reading `text()` sees the same words a browser fetch returned. */
  async fetchShim(input: RequestInfo | URL, init?: RequestInit): Promise<Response> {
    const path = toPath(input)
    const headers: Record<string, string> = headerMap(init?.headers)
    let body: string | ArrayBuffer | undefined
    if (init?.body instanceof FormData) {
      const multipart = await encodeMultipart(init.body)
      body = multipart.body
      headers['content-type'] = multipart.contentType
    } else if (init && isArrayBuffer(init.body)) {
      body = init.body as ArrayBuffer
    } else if (init && ArrayBuffer.isView(init.body)) {
      body = (init.body as Uint8Array).slice().buffer as ArrayBuffer
    } else if (typeof init?.body === 'string') {
      body = init.body
    }
    let reply: Reply
    try {
      reply = await this.request<Reply>('http', {
        method: init?.method ?? 'GET',
        path,
        headers,
        body,
        binary: true,
      }, init?.signal ?? undefined)
    } catch (err) {
      if (axios.isCancel(err)) throw new DOMException('The operation was aborted.', 'AbortError')
      throw err
    }
    const bytes = isArrayBuffer(reply.body)
      ? (reply.body as ArrayBuffer)
      : new TextEncoder().encode(String(reply.body)).buffer as ArrayBuffer
    return new Response(bytes.byteLength > 0 ? bytes : undefined, {
      status: reply.status,
      statusText: reply.statusText,
      headers: reply.headers,
    })
  }

  /** One chat WebSocket backed by the host's pump. The host answers `ws.open`
   *  with the id its frames and send/close calls carry. */
  openSocket(): HostSocket {
    const socket = new HostSocket((method, params) => {
      void this.request(method, params)
    })
    void this.request<{ socket: number }>('ws.open').then(
      (answer) => {
        // hostId first: the replay below can fire onopen synchronously, and the
        // page sends its bind_session from inside that handler. Replaying is
        // safe because every caller attaches onopen/onmessage synchronously
        // after this returns, while the registration runs in the answer's
        // microtask — always later than those assignments.
        socket.hostId = answer.socket
        this.sockets.set(answer.socket, socket)
        this.replay(answer.socket, socket)
      },
      (err: Error) => socket.fail(err),
    )
    return socket
  }

  /** Keeps one note for an id no socket has registered yet. */
  private hold(socket: number, note: SocketNote): void {
    const held = this.pendingNotes.get(socket) ?? []
    held.push(note)
    this.pendingNotes.set(socket, held)
  }

  /** Hands a registering socket what raced its answer, in arrival order. */
  private replay(socket: number, target: HostSocket): void {
    const held = this.pendingNotes.get(socket) ?? []
    this.pendingNotes.delete(socket)
    for (const note of held) {
      if (note.type === 'wsState') this.applyState(target, note.up, note.error)
      else this.applyFrames(target, note.frames)
    }
  }

  /** The one link-state path: the live push and the replay share it. */
  private applyState(target: HostSocket, up: boolean, error?: string): void {
    if (up) target.markOpen()
    else target.markClosed(error)
  }

  /** The one frame path: the live push and the replay share it. */
  private applyFrames(target: HostSocket, frames: string[]): void {
    for (const data of frames) target.pump(data)
  }

  /** Prose file:line links ride the same RPC to the host's opener. */
  openFileRange(ref: FileLineRef): void {
    void this.request('openFileRange', { path: ref.path, startLine: ref.from, endLine: ref.to })
  }

  /**
   * The trust question before a first send into a directory nobody has judged:
   * the host runs the three branches (inside the workspace writes the record
   * outright; outside it a native modal with these words; an untrusted
   * workspace refuses). The strings are this app's locale's — the host has no
   * locale of its own. A refusal answers false and nothing is sent.
   */
  askTrust(root: string, strings: { title: string; body: string; confirm: string; once: string; cancel: string }): Promise<boolean> {
    return this.request<boolean>('trust.ask', { root, strings })
  }

  /** The Sessions view picked a conversation: the host opens it in the chat
   *  view (and reveals that view). Fire and forget — the chat app learns of
   *  it through the host's own push. */
  openChatSession(sessionId: string): void {
    void this.request('openSession', { sessionId })
  }

  /** The chat app reports which conversation is on screen, so the Sessions
   *  view can mark it. Fire and forget. */
  reportActiveSession(sessionId: string): void {
    void this.request('reportActiveSession', { sessionId })
  }

  /** The deliverable eye: the host resolves the path (project-relative ones
   *  against the session's project root) and opens changed text/code — markdown
   *  included — as an SCM diff in the editor area, like TUI's deliverable open. */
  openDeliverable(path: string): void {
    void this.request('openDeliverable', { path })
  }

  /** The plan card's eye: the plan .md opens in the editor area. Fire and
   *  forget. */
  openPlanDoc(path: string): void {
    void this.request('openPlanDoc', { path })
  }

  /** Records a directory as trusted without asking anything on screen. */
  trustRecord(root: string): void {
    void this.request('trust.set', { root })
  }

  /** Opens one of the panel's settings pages in an editor tab (plan 422): the
   *  wide form of the same page, where the sidebar has no room for a rail. */
  openSettingsTab(page: 'models' | 'accounts' | 'suggestions' | 'memory'): Promise<void> {
    return this.request<void>('openSettingsTab', { page })
  }

  /** Opens the plugin's own settings in VS Code. */
  openPluginSettings(): void {
    this.host.postMessage({ type: 'command', id: 'forebrain.openPluginSettings' })
  }

  /** Hands one address to the host's browser opener. The answer says whether
   *  it opened, so a refused one can be said on screen. */
  openExternal(url: string): Promise<OpenExternalResult> {
    return this.request<OpenExternalResult>('openExternal', { url })
  }

  /**
   * One tool image's two addresses from the host: `src` for `<img>`, `fileUri`
   * for the OS opener. A card asks again every time it is opened again, and the
   * bytes cross the channel once per image and file view — the promise is
   * remembered by that pair rather than the read repeated. A load that produced
   * nothing is not remembered, so opening the card again once the file exists
   * gets a real attempt.
   */
  loadWorkspaceImage(path: string, scope: WorkspaceScope): Promise<WorkspaceImage> {
    const key = `${scope?.sessionId ?? ''}\u0000${scope?.projectId ?? ''}\u0000${path}`
    const memo = this.imageLoads.get(key)
    if (memo) return memo
    const load = this.request<WorkspaceImage>('loadWorkspaceImage', { path, scope })
      .then((answer) => ({ src: String(answer?.src ?? ''), fileUri: String(answer?.fileUri ?? '') }))
      .catch((): WorkspaceImage => ({ src: '', fileUri: '' }))
      .then((answer) => {
        if (!answer.src) this.imageLoads.delete(key)
        return answer
      })
    this.imageLoads.set(key, load)
    return load
  }

  /** The host pushes the editor theme; dark is the one class the web app's
   *  stylesheet answers to (main.css `html.dark`, the frozen prototype's family). */
  private applyTheme(frame: { dark?: unknown }): void {
    document.documentElement.classList.toggle('dark', frame.dark === true)
  }
}

interface Reply {
  status: number
  statusText: string
  headers: Record<string, string>
  body: string | ArrayBuffer
}

/** A WebSocket stand-in with the surface the composables touch. */
export class HostSocket {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3

  readyState = HostSocket.CONNECTING
  /** The socket id the host assigned; sends and closes are keyed by it. */
  hostId: number | null = null
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onerror: ((event: unknown) => void) | null = null
  onclose: (() => void) | null = null

  constructor(private readonly send_: (method: string, params: unknown) => void) {}

  /** One chat frame, in arrival order. */
  pump(data: string): void {
    this.onmessage?.({ data })
  }

  markOpen(): void {
    this.readyState = HostSocket.OPEN
    this.onopen?.()
  }

  markClosed(_error?: string): void {
    this.readyState = HostSocket.CLOSED
    this.onclose?.()
  }

  fail(err: Error): void {
    this.readyState = HostSocket.CLOSED
    this.onerror?.(err)
    this.onclose?.()
  }

  send(data: string): void {
    if (this.readyState !== HostSocket.OPEN || this.hostId === null) throw new Error('the socket is not open')
    this.send_('ws.send', { socket: this.hostId, data })
  }

  close(): void {
    if (this.readyState === HostSocket.CLOSED) return
    this.readyState = HostSocket.CLOSED
    if (this.hostId !== null) this.send_('ws.close', { socket: this.hostId })
    this.onclose?.()
  }
}

/** Installs the transport over the webview's own message channel. Call once,
 *  before the first request — everything the app does afterwards goes through
 *  it. The install announces itself with a `ready` frame, so a host holding a
 *  pick made while this app loaded can steer it the moment it listens. */
export function installWebviewTransport(): WebviewTransport {
  const host = acquireVsCodeApi()
  // A webview reload resets this module's counters. A random installation id
  // remains unique across those realms and across the host's longer lifetime.
  const transport = new WebviewTransport(host, crypto.randomUUID())
  setForebrainHttpAdapter((config) => transport.httpRequest(config))
  setForebrainFetchTransport((input, init) => transport.fetchShim(input, init))
  // The composables type the opener as WebSocket; HostSocket carries the
  // surface they touch (send/close/readyState/handlers), which is the contract.
  setForebrainChatSocketTransport(() => transport.openSocket() as unknown as WebSocket)
  setNativeFileRangeSender((ref) => transport.openFileRange(ref))
  // The inbound half of the channel: the host's RPC answers, socket frames,
  // theme pushes and session picks arrive as window messages. Without this
  // listener every request would hang and the theme would never apply — the
  // tests pump onHostMessage by hand, so only a real mount proves it is wired.
  window.addEventListener('message', (event: MessageEvent) => transport.onHostMessage(event.data))
  host.postMessage({ type: 'ready' })
  return transport
}

/** Reads back what the transport installed — the tests' handle, and how a
 *  caller pumps host frames into the app without touching the channel itself. */
export function bindHostChannel(transport: WebviewTransport): (raw: unknown) => void {
  return (raw: unknown) => transport.onHostMessage(raw)
}

function headerMap(headers: unknown): Record<string, string> {
  const result: Record<string, string> = {}
  if (typeof headers === 'object' && headers !== null) {
    for (const [name, value] of Object.entries(headers as Record<string, unknown>)) {
      if (typeof value === 'string') result[name] = value
      else if (typeof value === 'number') result[name] = String(value)
    }
  }
  return result
}

function joinPath(baseURL: unknown, url: unknown, params: unknown): string {
  let path = `${typeof baseURL === 'string' ? baseURL : ''}${typeof url === 'string' ? url : ''}`
  // buildURL: same order axios's own adapters append with. The params arrive
  // either as a plain object (api.ts's own literals) or as the URLSearchParams
  // listParams builds — the latter carries the query inside itself, so
  // Object.entries (which sees none of it) would silently drop it.
  if (params && !path.includes('?')) {
    if (typeof URLSearchParams !== 'undefined' && params instanceof URLSearchParams) {
      const encoded = params.toString()
      if (encoded) path += `?${encoded}`
      return path
    }
    if (typeof params === 'object') {
      const query = new URLSearchParams()
      for (const [key, value] of Object.entries(params as Record<string, unknown>)) {
        if (value !== undefined && value !== null) query.append(key, String(value))
      }
      const encoded = query.toString()
      if (encoded) path += `?${encoded}`
    }
  }
  return path
}

function toPath(input: RequestInfo | URL): string {
  const text = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url
  if (text.startsWith('/')) return text
  try {
    const url = new URL(text)
    return `${url.pathname}${url.search}`
  } catch {
    return text
  }
}

async function encodeBody(data: unknown, headers: Record<string, string>): Promise<string | ArrayBuffer | undefined> {
  if (data === undefined || data === null) return undefined
  if (typeof data === 'string') return data
  if (isArrayBuffer(data)) return data as ArrayBuffer
  if (ArrayBuffer.isView(data)) return (data as Uint8Array).slice().buffer as ArrayBuffer
  if (data instanceof FormData) {
    const multipart = await encodeMultipart(data)
    headers['content-type'] = multipart.contentType
    return multipart.body
  }
  // transformRequest has run by now, so anything else here is unexpected;
  // keep the browser's contract and let the app server refuse a bad body.
  return String(data)
}

/** Realm-safe ArrayBuffer check: the webview's tests (and some embedders) hand
 *  buffers over from another JS realm, where `instanceof` lies. */
function isArrayBuffer(value: unknown): boolean {
  return Object.prototype.toString.call(value) === '[object ArrayBuffer]'
}

/** The multipart body a browser builds for `FormData`, byte for byte — the
 *  composer's attachment upload posts the very shape `filesUpload` posts today. */
export async function encodeMultipart(form: FormData): Promise<{ body: ArrayBuffer; contentType: string }> {
  const boundary = `----forebrain-webview-${crypto.randomUUID()}`
  const chunks: Uint8Array[] = []
  const encoder = new TextEncoder()
  for (const [name, value] of form.entries()) {
    if (typeof value === 'string') {
      chunks.push(encoder.encode(
        `--${boundary}\r\nContent-Disposition: form-data; name="${escapeName(name)}"\r\n\r\n${value}\r\n`,
      ))
      continue
    }
    chunks.push(encoder.encode(
      `--${boundary}\r\nContent-Disposition: form-data; name="${escapeName(name)}"; filename="${escapeName(value.name)}"\r\n` +
        `Content-Type: ${value.type || 'application/octet-stream'}\r\n\r\n`,
    ))
    chunks.push(new Uint8Array(await value.arrayBuffer()))
    chunks.push(encoder.encode('\r\n'))
  }
  chunks.push(encoder.encode(`--${boundary}--\r\n`))
  const total = chunks.reduce((sum, chunk) => sum + chunk.byteLength, 0)
  const body = new Uint8Array(total)
  let offset = 0
  for (const chunk of chunks) {
    body.set(chunk, offset)
    offset += chunk.byteLength
  }
  return { body: body.buffer.slice(body.byteOffset, body.byteOffset + body.byteLength) as ArrayBuffer, contentType: `multipart/form-data; boundary=${boundary}` }
}

function escapeName(name: string): string {
  return name.split('"').join('%22')
}
