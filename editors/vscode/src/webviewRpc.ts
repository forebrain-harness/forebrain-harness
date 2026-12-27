// The RPC surface the native chat webview talks to. Every REST call and every
// chat socket it needs is carried here to this window's app-server child over
// stdio; nothing sensitive crosses in either direction beyond the call itself.
// Event reduction stays in the webview on the parsers it already shares with
// the web app — this file only carries bytes, batches them, and answers the few
// questions a webview cannot answer for itself (trust, file ranges, which
// conversation it is on).
//
// Frame vocabulary, webview → host:
//   {type:'rpc', rpc:<id>, method, params}      one whitelisted call
//   {type:'rpcCancel', rpc:<id>}                abandon a call still in flight
// Host → webview:
//   {type:'rpc', rpc:<id>, ok, result?, error?} the answer to one call
//   {type:'wsFrame', socket:<id>, frames:[…]}   chat frames, batched per turn
//   {type:'wsState', socket:<id>, up, error?}   link transitions of one socket
import { openableDeliverables, fileRangeRequestOf } from './deliverableGate';

/** The slice of the app-server link this dispatcher uses. */
export interface AppServerClient {
  request<T = unknown>(method: string, params?: unknown, timeoutMs?: number, signal?: AbortSignal): Promise<T>;
  subscribe(listener: (note: { method: string; params: any }) => void): () => void;
}

/**
 * One open-in-the-browser request's outcome: `opened` false says why, and the
 * panel shows one short sentence for any of them. Same fields as the webview's
 * `OpenExternalResult` (frontend/src/composables/provideSurfaceNavigation.ts) —
 * the two trees cannot import each other, so the shape is written twice.
 */
export type OpenExternalResult = { opened: boolean; reason?: 'empty' | 'scheme' | 'length' | 'failed' };

/** The settings pages the panel draws: the models list, its subscription
 *  accounts, and the memory library (plan 588). A tab opened on any of them is
 *  the same page (plan 422); anything else is the list. */
export type SettingsTabPage = 'models' | 'accounts' | 'memory';

/** The file view a tool image is read through — at most one of the two, the
 *  same scope every other workspace read of a step carries. */
export interface WorkspaceImageScope {
  readonly sessionId?: string;
  readonly projectId?: string;
}

/**
 * One loaded tool image's two addresses: `src` for `<img>` (a webview URI for
 * the host's own copy of the bytes) and `fileUri` for the OS opener. Both are
 * empty when the image could not be loaded. The webview writes the same two
 * fields on its side of the channel, because the two trees cannot import each
 * other.
 */
export interface WorkspaceImageAnswer {
  readonly src: string;
  readonly fileUri: string;
}

/** The strings the webview sends with a trust question; the host's modal shows them verbatim. */
export interface TrustStrings {
  readonly title: string;
  readonly body: string;
  readonly confirm: string;
  readonly once: string;
  readonly cancel: string;
}

export interface WebviewRpcDeps {
  /** postMessage to the webview this dispatcher serves. */
  readonly post: (message: unknown) => void;
  /** This window's app-server, read on demand: the child may still be starting. */
  readonly server: () => AppServerClient;
  readonly log: (line: string) => void;
  /** The trust boundary, from the same pure gate delivered files answer to. */
  readonly workspaceRoots: () => readonly string[];
  readonly workspaceTrusted: () => boolean;
  /** Writes the trust record the terminal writes: `POST /api/host/trust`. */
  readonly trustSet: (root: string, trusted: boolean) => Promise<void>;
  /** The native modal; resolves with the picked item, or undefined on dismissal. */
  readonly showWarningModal: (
    message: string,
    detail: string,
    confirmLabel: string,
    cancelLabel: string,
  ) => Promise<string | undefined>;
  /** The session the webview just bound: what the relay's request log used to sniff. */
  readonly bindSession: (sessionId: string) => Promise<void>;
  /** Opens one conversation in the chat view and reveals it — the Sessions
   *  view's pick. */
  readonly openChatSession: (sessionId: string) => Promise<void>;
  /** Records which conversation the chat view is on, so the Sessions view can
   *  mark the row. */
  readonly reportActiveSession: (sessionId: string) => Promise<void>;
  /** Opens one delivered file by its kind — code in its diff and editor,
   *  non-code to the OS. */
  readonly openDeliverable: (path: string) => Promise<void>;
  /** Opens the plan document in the editor area. */
  readonly openPlanDoc: (path: string) => Promise<void>;
  /** Opens a workspace file at a line range — `Deliverables.openRange`, unchanged. */
  readonly openFileRange: (request: unknown) => Promise<void>;
  /** Opens one folder in this window (forceReuseWindow); host guards an empty workspace. */
  readonly openWorkspaceFolder: (root: string) => Promise<void>;
  /** Hands one address to the system browser; the host decides whether it may. */
  readonly openExternal: (url: string) => Promise<OpenExternalResult>;
  /** Opens the settings page this panel draws in an editor tab (plan 422): the
   *  wide form of the same page, where the sidebar has no room. */
  readonly openSettingsTab: (page: SettingsTabPage) => Promise<void>;
  /** Loads one tool image for `<img src>` and for opening it: the host reads
   *  the bytes over its own link, writes them beside its storage and answers
   *  the two addresses it made. An empty `src` is an image the panel cannot
   *  show (too large, refused, gone) — never an exception. */
  readonly loadWorkspaceImage: (path: string, scope: WorkspaceImageScope) => Promise<WorkspaceImageAnswer>;
}

interface BufferedSocket {
  /** The app-server's id for this socket; frames are routed by it. */
  readonly serverId: number;
  /** Frames that arrived since the last flush: one postMessage carries them all, in order. */
  batch: string[];
  flushScheduled: boolean;
  up: boolean;
}

/** Which of the three trust branches a picked folder lands in. The order is
 *  the verdict's safety: an untrusted workspace refuses before any boundary is
 *  even read, and the boundary is the same one delivered files go through —
 *  a real path-separator boundary, so `/a/proj` never matches `/a/project`. */
export type TrustBranch = 'restricted' | 'inside' | 'outside';

export function trustBranchOf(
  root: string,
  workspaceRoots: readonly string[],
  workspaceTrusted: boolean,
): TrustBranch {
  if (!workspaceTrusted) return 'restricted';
  const inside = openableDeliverables([{ path: root, title: '' }], workspaceRoots).length > 0;
  return inside ? 'inside' : 'outside';
}

/** Response headers the webview may see: the ones a page reads, nothing that
 *  could carry credentials or hop-by-hop noise. */
const RESPONSE_HEADER_ALLOWLIST = new Set(['content-type', 'content-length', 'content-disposition']);

/** Request headers a webview may set; a credential header is never one of them. */
function clientHeaders(headers: unknown): Record<string, string> {
  const result: Record<string, string> = {};
  if (typeof headers !== 'object' || headers === null) return result;
  for (const [name, value] of Object.entries(headers as Record<string, unknown>)) {
    const lower = name.toLowerCase();
    if (lower !== 'authorization' && lower !== 'cookie' && typeof value === 'string') {
      result[name] = value;
    }
  }
  return result;
}

function webviewRpcKey(generation: string, rpc: number): string {
  return `${generation}:${rpc}`
}

export class WebviewRpc {
  private readonly sockets = new Map<number, BufferedSocket>();
  private readonly cancels = new Map<string, AbortController>();
  private socketCounter = 0;
  private unsubscribe: (() => void) | undefined;
  /** Notes that raced the ws.open answer: the server ids the socket before the
   *  RPC layer learns the id, so its first frames are held until it registers. */
  private readonly pendingNotes = new Map<number, { method: string; params: any }[]>();
  /** ws.open calls this dispatcher has sent and not yet had answered — the only
   *  window in which the server can name a socket id it has not learned yet. */
  private opensInFlight = 0;

  constructor(private readonly deps: WebviewRpcDeps) {
    this.unsubscribe = deps.server().subscribe((note) => this.onServerNote(note));
  }

  /** One message from the webview. Never throws: a bad frame is logged, not fatal. */
  onMessage(raw: unknown): void {
    if (typeof raw !== 'object' || raw === null) return;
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
  }

  /** Dispatches one whitelisted call; anything else answers with an error. */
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
    switch (method) {
      case 'http':
        return this.httpRequest(params, signal);
      case 'ws.open':
        return this.openSocket();
      case 'ws.send':
        return this.socketSend(params);
      case 'ws.close':
        return this.closeSocket(params);
      case 'bind':
        return this.bind(params);
      case 'openSession':
        return this.openChatSession(params);
      case 'reportActiveSession':
        return this.reportActiveSession(params);
      case 'openDeliverable':
        return this.deliverable(params);
      case 'openPlanDoc':
        return this.planDoc(params);
      case 'trust.ask':
        return this.askTrust(params);
      case 'trust.set':
        return this.trustRecord(params);
      case 'openFileRange':
        return this.fileRange(params);
      case 'openWorkspaceFolder':
        return this.openWorkspaceFolder(params);
      case 'openExternal':
        return this.openExternal(params);
      case 'openSettingsTab':
        return this.openSettingsTab(params);
      case 'loadWorkspaceImage':
        return this.loadWorkspaceImage(params);
      default:
        throw new Error(`unknown rpc method: ${method}`);
    }
  }

  /** Frames the app-server pushes for one of this dispatcher's sockets. An id
   *  this dispatcher does not know belongs to somebody else — the host's own
   *  SessionSocket on the same channel, or one of its sockets already closed —
   *  unless one of its own ws.open calls is still in flight. That count, not a
   *  guess from the id, is the only ownership test. */
  private onServerNote(note: { method: string; params: any }): void {
    const params = (typeof note.params === 'object' && note.params !== null ? note.params : {}) as Record<string, unknown>;
    const serverId = Number(params.socket);
    if (!Number.isFinite(serverId)) return;
    const unknown = this.localIdOf(serverId) < 0;
    if (unknown && this.opensInFlight === 0) return;
    // A ping is answered at once rather than queued: the window is milliseconds
    // and a control frame in the replay would only delay the renewal.
    if (unknown && note.method !== 'ws.ping') {
      const held = this.pendingNotes.get(serverId) ?? [];
      held.push({ method: note.method, params });
      this.pendingNotes.set(serverId, held);
      return;
    }
    this.routeServerNote(note.method, params);
  }

  private routeServerNote(method: string, params: Record<string, unknown>): void {
    switch (method) {
      case 'ws.frame': {
        const local = this.localIdOf(Number(params.socket));
        if (local < 0) return;
        const buffered = this.sockets.get(local);
        if (buffered) this.queueFrame(local, buffered, String(params.data ?? ''));
        return;
      }
      case 'ws.state': {
        const local = this.localIdOf(Number(params.socket));
        if (local < 0) return;
        const buffered = this.sockets.get(local);
        if (!buffered) return;
        if (params.up === true) {
          buffered.up = true;
          this.deps.post({ type: 'wsState', socket: local, up: true });
          return;
        }
        buffered.up = false;
        this.flush(local, buffered);
        this.deps.post({
          type: 'wsState',
          socket: local,
          up: false,
          error: typeof params.error === 'string' ? params.error : undefined,
        });
        return;
      }
      case 'ws.ping': {
        // Answer the ping so the app-server renews its 75s read deadline; the
        // browser would have answered on the wire for us.
        const serverId = Number(params.socket);
        void this.deps.server().request('ws.pong', { socket: serverId }).catch(() => undefined);
        return;
      }
      default:
        return;
    }
  }

  private localIdOf(serverId: number): number {
    for (const [local, buffered] of this.sockets) if (buffered.serverId === serverId) return local;
    return -1;
  }

  /**
   * The REST proxy. Every webview call lives under `/api/` — the axios instance's
   * baseURL is `/api` and the fetch helpers write it literally — so the prefix
   * check bounds what crosses the boundary; a binary body travels base64 because
   * JSON-RPC has no bytes of its own.
   */
  private async httpRequest(params: unknown, signal?: AbortSignal): Promise<unknown> {
    if (typeof params !== 'object' || params === null) throw new Error('http: params required');
    const request = params as {
      method?: unknown;
      path?: unknown;
      headers?: unknown;
      body?: unknown;
      binary?: unknown;
    };
    const verb = typeof request.method === 'string' ? request.method.toUpperCase() : '';
    const path = typeof request.path === 'string' ? request.path : '';
    if (!['GET', 'POST', 'PUT', 'DELETE', 'HEAD', 'PATCH'].includes(verb) || !path.startsWith('/api/')) {
      throw new Error(`http: ${verb} ${path.split('?')[0]} is not an API path (expected /api/…)`);
    }
    let body: string | undefined;
    let bodyBase64 = false;
    if (request.body instanceof ArrayBuffer) {
      body = Buffer.from(request.body).toString('base64');
      bodyBase64 = true;
    } else if (typeof request.body === 'string') {
      body = request.body;
    }
    const timeoutMs = verb === 'POST' && /^\/api\/chat\/sessions\/[^/]+\/side-questions$/.test(path.split('?')[0]) ? 660_000 : undefined;
    const reply = await this.deps.server().request<{
      status: number;
      statusText: string;
      headers: Record<string, string>;
      body: string;
    }>('http', {
      method: verb,
      path,
      headers: clientHeaders(request.headers),
      body,
      binary: request.binary === true,
      bodyBase64,
    }, timeoutMs, signal);
    const headers: Record<string, string> = {};
    for (const name of RESPONSE_HEADER_ALLOWLIST) {
      const value = reply.headers[name];
      if (value) headers[name] = value;
    }
    this.deps.log(`webview rpc: ${verb} ${path.split('?')[0]} -> ${reply.status}`);
    if (request.binary === true) {
      return {
        status: reply.status,
        statusText: reply.statusText,
        headers,
        body: base64ToArrayBuffer(String(reply.body ?? '')),
      };
    }
    return { status: reply.status, statusText: reply.statusText, headers, body: String(reply.body ?? '') };
  }

  /** One chat socket carried by the app-server channel. */
  private async openSocket(): Promise<{ socket: number }> {
    const local = ++this.socketCounter;
    this.opensInFlight += 1;
    try {
      const answer = await this.deps.server().request<{ socket: number }>('ws.open', undefined);
      const buffered: BufferedSocket = { serverId: answer.socket, batch: [], flushScheduled: false, up: false };
      this.sockets.set(local, buffered);
      const held = this.pendingNotes.get(answer.socket) ?? [];
      this.pendingNotes.delete(answer.socket);
      for (const note of held) this.routeServerNote(note.method, note.params as Record<string, unknown>);
      return { socket: local };
    } finally {
      this.opensInFlight -= 1;
      // Nothing that raced the last answer can still be claimed: an id left in
      // the table here belongs to somebody else, and keeping it is the leak.
      if (this.opensInFlight === 0) this.pendingNotes.clear();
    }
  }

  private async socketSend(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('ws.send: params required');
    const request = params as { socket?: unknown; data?: unknown };
    if (typeof request.data !== 'string') throw new Error('ws.send: string data required');
    const buffered = this.sockets.get(typeof request.socket === 'number' ? request.socket : -1);
    if (!buffered) return;
    await this.deps.server().request('ws.send', { socket: buffered.serverId, data: request.data });
  }

  private async closeSocket(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) return;
    const request = params as { socket?: unknown };
    const id = typeof request.socket === 'number' ? request.socket : -1;
    const buffered = this.sockets.get(id);
    if (!buffered) return;
    this.sockets.delete(id);
    this.flush(id, buffered);
    await this.deps.server().request('ws.close', { socket: buffered.serverId }).catch(() => undefined);
  }

  /**
   * Coalesces the frames a burst produced into one postMessage, in arrival
   * order. The first frame of a turn schedules the flush; everything the same
   * turn delivers joins it. A 5k-event replay therefore crosses the boundary
   * as one message, and nothing is reordered or dropped on the way.
   */
  private queueFrame(id: number, buffered: BufferedSocket, data: string): void {
    buffered.batch.push(data);
    if (buffered.flushScheduled) return;
    buffered.flushScheduled = true;
    setImmediate(() => this.flush(id, buffered));
  }

  private flush(id: number, buffered: BufferedSocket): void {
    buffered.flushScheduled = false;
    if (buffered.batch.length === 0) return;
    const frames = buffered.batch;
    buffered.batch = [];
    this.deps.post({ type: 'wsFrame', socket: id, frames });
  }

  /** The webview bound a conversation: the host follows it there, the way it
   *  used to follow the relay's request log. */
  private bind(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('bind: params required');
    const sessionId = String((params as { sessionId?: unknown }).sessionId ?? '').trim();
    if (!sessionId) throw new Error('bind: a session id is required');
    return this.deps.bindSession(sessionId);
  }

  /** The Sessions view picked a conversation: open it in the chat view. An
   *  empty id opens the chat view on its fresh-chat page (the "new chat"
   *  button), with nothing to steer. */
  private openChatSession(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('openSession: params required');
    const sessionId = String((params as { sessionId?: unknown }).sessionId ?? '').trim();
    return this.deps.openChatSession(sessionId);
  }

  /** The chat view reports the conversation on screen. */
  private reportActiveSession(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('reportActiveSession: params required');
    const sessionId = String((params as { sessionId?: unknown }).sessionId ?? '').trim();
    if (!sessionId) throw new Error('reportActiveSession: a session id is required');
    return this.deps.reportActiveSession(sessionId);
  }

  /** The deliverable eye: open one delivered path by its kind. */
  private deliverable(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('openDeliverable: params required');
    const path = String((params as { path?: unknown }).path ?? '').trim();
    if (!path) throw new Error('openDeliverable: a path is required');
    return this.deps.openDeliverable(path);
  }

  /** The plan card's eye: the plan document opens in the editor area. */
  private planDoc(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('openPlanDoc: params required');
    const path = String((params as { path?: unknown }).path ?? '').trim();
    if (!path) throw new Error('openPlanDoc: a path is required');
    return this.deps.openPlanDoc(path);
  }

  /**
   * The trust question, in three branches. Branch one writes the record the
   * terminal writes and resolves even when that write fails — the prompt is an
   * added gate, not the mechanism. Branch two asks in a native modal with the
   * strings the webview carries (they are its locale's words). Branch three
   * refuses without asking. A dismissal answers no, never yes.
   */
  private async askTrust(params: unknown): Promise<boolean> {
    if (typeof params !== 'object' || params === null) throw new Error('trust.ask: params required');
    const request = params as { root?: unknown; strings?: unknown };
    const root = typeof request.root === 'string' ? request.root : '';
    const strings = this.trustStringsOf(request.strings);
    const branch = trustBranchOf(root, this.deps.workspaceRoots(), this.deps.workspaceTrusted());
    this.deps.log(`webview rpc: trust ${branch} ${root}`);
    if (branch === 'restricted') return false;
    if (branch === 'outside') {
      const answer = await this.deps.showWarningModal(
        `${strings.title}\n${strings.body}`,
        `${root}\n${strings.once}`,
        strings.confirm,
        strings.cancel,
      );
      if (answer !== strings.confirm) return false;
    }
    try {
      await this.deps.trustSet(root, true);
    } catch (err) {
      // A failure to record the decision still lets the send proceed: the
      // prompt is an added gate, not the mechanism (the web's confirmTrust
      // catches the same way).
      this.deps.log(`webview rpc: trust record failed, letting the send proceed: ${err instanceof Error ? err.message : String(err)}`);
    }
    return true;
  }

  /** The webview asks for an address to be opened outside itself (an OAuth
   *  approval page, a key console). The address is taken out of the params and
   *  handed on as a string: the host's guard is the one that judges it. */
  private openExternal(params: unknown): Promise<OpenExternalResult> {
    if (typeof params !== 'object' || params === null) throw new Error('openExternal: params required');
    const raw = (params as { url?: unknown }).url;
    const url = typeof raw === 'string' ? raw : '';
    return this.deps.openExternal(url);
  }

  /** The panel's 「在编辑器页签打开」 (plan 422): a settings page in the editor
   *  area, where the sidebar's 340–440px widens to a rail plus rows. The page
   *  is the only thing this call takes, and a page this build does not know is
   *  the list — never an error a reader has to read. */
  private openSettingsTab(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('openSettingsTab: params required');
    const page = (params as { page?: unknown }).page;
    return this.deps.openSettingsTab(page === 'accounts' || page === 'memory' ? page : 'models');
  }

  /** One tool image: the path and the file view it is read through, out of the
   *  params and handed on as strings. The host owns the read, the write and the
   *  answer — this dispatcher only shapes them. */
  private loadWorkspaceImage(params: unknown): Promise<WorkspaceImageAnswer> {
    if (typeof params !== 'object' || params === null) throw new Error('loadWorkspaceImage: params required');
    const request = params as { path?: unknown; scope?: unknown };
    const path = typeof request.path === 'string' ? request.path.trim() : '';
    if (!path) throw new Error('loadWorkspaceImage: a path is required');
    const raw = (typeof request.scope === 'object' && request.scope !== null ? request.scope : {}) as Record<string, unknown>;
    return this.deps.loadWorkspaceImage(path, {
      sessionId: typeof raw.sessionId === 'string' ? raw.sessionId : undefined,
      projectId: typeof raw.projectId === 'string' ? raw.projectId : undefined,
    });
  }

  private async openWorkspaceFolder(params: unknown): Promise<void> {
    if (typeof params !== 'object' || params === null) throw new Error('openWorkspaceFolder: params required');
    const root = String((params as { root?: unknown }).root ?? '').trim();
    if (!root) throw new Error('openWorkspaceFolder: a root is required');
    await this.deps.openWorkspaceFolder(root);
  }

  /** Records a trust decision silently: the plugin never draws its own box. */
  private async trustRecord(params: unknown): Promise<boolean> {
    if (typeof params !== 'object' || params === null) throw new Error('trust.set: params required');
    const root = String((params as { root?: unknown }).root ?? '').trim();
    if (!root) throw new Error('trust.set: a root is required');
    await this.deps.trustSet(root, true);
    return true;
  }

  private trustStringsOf(value: unknown): TrustStrings {
    const strings = (typeof value === 'object' && value !== null ? value : {}) as Record<string, unknown>;
    const str = (key: string) => (typeof strings[key] === 'string' ? (strings[key] as string) : '');
    return { title: str('title'), body: str('body'), confirm: str('confirm'), once: str('once'), cancel: str('cancel') };
  }

  /** The same shape check the panel's iframe path runs, then the same opener. */
  private async fileRange(params: unknown): Promise<null> {
    const request = fileRangeRequestOf(params);
    if (!request) throw new Error('openFileRange: not a file range request');
    await this.deps.openFileRange(request);
    return null;
  }

  /** The webview went away: drop its sockets so nothing pumps into the void. */
  dispose(): void {
    for (const [id, buffered] of [...this.sockets]) {
      this.sockets.delete(id);
      this.flush(id, buffered);
      void this.deps.server().request('ws.close', { socket: buffered.serverId }).catch(() => undefined);
    }
    this.unsubscribe?.();
    this.unsubscribe = undefined;
  }
}

function base64ToArrayBuffer(encoded: string): ArrayBuffer {
  const binary = Buffer.from(encoded, 'base64');
  return binary.buffer.slice(binary.byteOffset, binary.byteOffset + binary.byteLength) as ArrayBuffer;
}


