import test from 'node:test';
import assert from 'node:assert/strict';
import { trustBranchOf, WebviewRpc, type WebviewRpcDeps } from './webviewRpc';

/** The app-server link the dispatcher talks to, driven by hand. */
class FakeServer {
  readonly requests: { method: string; params: any; timeoutMs?: number; signal?: AbortSignal }[] = [];
  readonly notes: { method: string; params: any }[] = [];
  private readonly listeners = new Set<(note: { method: string; params: any }) => void>();
  private readonly sockets = new Map<number, boolean>();
  private nextSocket = 1;
  httpBody = '{"ok":true}';

  async request(method: string, params?: unknown, timeoutMs?: number, signal?: AbortSignal): Promise<any> {
    this.requests.push({ method, params, timeoutMs, signal });
    switch (method) {
      case 'http':
        return { status: 200, statusText: 'OK', headers: { 'content-type': 'application/json' }, body: this.httpBody };
      case 'ws.open': {
        const socket = this.nextSocket++;
        this.sockets.set(socket, true);
        this.notify('ws.state', { socket, up: true });
        return { socket };
      }
      case 'ws.pong':
        return null;
      case 'ws.send':
      case 'ws.close':
        return null;
      default:
        throw new Error(`unexpected method ${method}`);
    }
  }

  subscribe(listener: (note: { method: string; params: any }) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  notify(method: string, params: any): void {
    this.notes.push({ method, params });
    for (const listener of this.listeners) listener({ method, params });
  }

  pushFrame(socket: number, data: string): void {
    this.notify('ws.frame', { socket, data });
  }

  lastRequest(method: string): { method: string; params: any; timeoutMs?: number; signal?: AbortSignal } | undefined {
    return [...this.requests].reverse().find((entry) => entry.method === method);
  }
}

interface Harness {
  rpc: WebviewRpc;
  posted: unknown[];
  logs: string[];
  server: FakeServer;
  openedFolders: string[];
  openedUrls: string[];
  openedTabs: string[];
  imageLoads: { path: string; scope: unknown }[];
}

function makeHarness(overrides: Partial<WebviewRpcDeps> = {}, server = new FakeServer()): Harness {
  const posted: unknown[] = [];
  const logs: string[] = [];
  const openedFolders: string[] = [];
  const openedUrls: string[] = [];
  const imageLoads: { path: string; scope: unknown }[] = [];
  const openedTabs: string[] = [];
  const deps: WebviewRpcDeps = {
    post: (message) => posted.push(message),
    server: () => server,
    log: (line) => logs.push(line),
    workspaceRoots: () => ['/ws/repo'],
    workspaceTrusted: () => true,
    trustSet: async () => {},
    showWarningModal: async () => undefined,
    bindSession: async () => {},
    openChatSession: async () => {},
    reportActiveSession: async () => {},
    openDeliverable: async () => {},
    openPlanDoc: async () => {},
    openFileRange: async () => {},
    openWorkspaceFolder: async (root) => { openedFolders.push(root) },
    openExternal: async (url) => {
      openedUrls.push(url);
      // The host's guard, from the test's side: an empty string is what the
      // extraction above leaves where the webview named no address.
      return url ? { opened: true } : { opened: false, reason: 'empty' as const };
    },
    openSettingsTab: async (page) => { openedTabs.push(page) },
    loadWorkspaceImage: async (path, scope) => {
      imageLoads.push({ path, scope });
      return { src: `https://file+.vscode-resource.vscode-cdn.net/images/${path.split('/').pop()}`, fileUri: `file:///storage/images/${path.split('/').pop()}` };
    },
    ...overrides,
  };
  return { rpc: new WebviewRpc(deps), posted, logs, server, openedFolders, openedUrls, openedTabs, imageLoads };
}

function replies(posted: unknown[]): { rpc: number; ok: boolean; result?: any; error?: string }[] {
  return posted.filter((m) => (m as { type?: string }).type === 'rpc') as any[];
}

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
  const { rpc, posted, server } = makeHarness();
  await rpc.handleRpc(1, 'http', { method: 'GET', path: '/api/chat/sessions/s1/events?cursor=0' });

  const sent = server.lastRequest('http');
  assert.equal(sent?.params.method, 'GET');
  assert.equal(sent?.params.path, '/api/chat/sessions/s1/events?cursor=0');
  assert.equal(sent?.params.binary, false);

  const reply = replies(posted)[0];
  assert.equal(reply.ok, true);
  assert.equal(reply.result.status, 200);
  assert.equal(reply.result.body, '{"ok":true}');
});

test('a binary http body is base64 on the wire and an ArrayBuffer back', async () => {
  const { rpc, posted, server } = makeHarness();
  server.httpBody = Buffer.from([9, 8, 7]).toString('base64');
  const upload = new TextEncoder().encode('PK zip').buffer;

  await rpc.handleRpc(2, 'http', { method: 'POST', path: '/api/files', body: upload, binary: true });

  const sent = server.lastRequest('http');
  assert.equal(sent?.params.bodyBase64, true);
  assert.equal(Buffer.from(sent?.params.body ?? '', 'base64').toString(), 'PK zip');
  const reply = replies(posted)[0];
  assert.ok(reply.result.body instanceof ArrayBuffer);
  assert.deepEqual([...new Uint8Array(reply.result.body)], [9, 8, 7]);
});

test('a path outside /api/ is refused before anything is sent', async () => {
  const { rpc, posted, server } = makeHarness();
  await rpc.handleRpc(3, 'http', { method: 'GET', path: '/health' });
  assert.deepEqual(server.requests, []);
  assert.match(replies(posted)[0].error ?? '', /not an API path/);
});

test('the chat socket rides ws.open/ws.send/ws.close and answers a ping', async () => {
  const { rpc, posted, server } = makeHarness();
  await rpc.handleRpc(4, 'ws.open', undefined);
  const opened = server.lastRequest('ws.open');
  assert.ok(opened);
  const states = posted.filter((m) => (m as { type?: string }).type === 'wsState');
  assert.equal((states[0] as { up: boolean }).up, true);

  server.pushFrame(1, '{"op":"connected"}');
  await new Promise((resolve) => setImmediate(resolve));
  const frames = posted.filter((m) => (m as { type?: string }).type === 'wsFrame');
  assert.deepEqual((frames[0] as { frames: string[] }).frames, ['{"op":"connected"}']);

  await rpc.handleRpc(5, 'ws.send', { socket: 1, data: '{"op":"ping"}' });
  assert.equal(server.lastRequest('ws.send')?.params.socket, 1);
  assert.equal(server.lastRequest('ws.send')?.params.data, '{"op":"ping"}');

  server.notify('ws.ping', { socket: 1 });
  // The pong is fire-and-forget; give the microtask queue a turn.
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(server.lastRequest('ws.pong')?.params.socket, 1);

  // The server reports the link going down before the webview closes it.
  server.notify('ws.state', { socket: 1, up: false, error: 'closed' });
  const down = posted.filter((m) => (m as { type?: string }).type === 'wsState').at(-1) as { up: boolean; error?: string };
  assert.equal(down.up, false);
  assert.equal(down.error, 'closed');

  await rpc.handleRpc(6, 'ws.close', { socket: 1 });
  assert.equal(server.lastRequest('ws.close')?.params.socket, 1);
});

test('dispose closes every socket the webview left open', async () => {
  const { rpc, server } = makeHarness();
  await rpc.handleRpc(7, 'ws.open', undefined);
  rpc.dispose();
  assert.equal(server.lastRequest('ws.close')?.params.socket, 1);
});

test('trust asks nothing inside the workspace, refuses when untrusted, and can fail softly outside', async () => {
  assert.equal(trustBranchOf('/ws/repo/a', ['/ws/repo'], true), 'inside');
  assert.equal(trustBranchOf('/ws/repo', ['/ws/repo'], false), 'restricted');

  const { rpc, posted } = makeHarness({
    workspaceRoots: () => ['/ws/repo'],
    workspaceTrusted: () => true,
    showWarningModal: async () => 'Yes',
  });
  await rpc.handleRpc(8, 'trust.ask', { root: '/elsewhere/proj', strings: { title: 't', body: 'b', confirm: 'Yes', once: 'o', cancel: 'No' } });
  assert.equal(replies(posted)[0].result, true);
});

test('openWorkspaceFolder names the folder for the host to reuse this window', async () => {
  const { rpc, openedFolders } = makeHarness();
  await rpc.handleRpc(10, 'openWorkspaceFolder', { root: '/ws/new' });
  assert.deepEqual(openedFolders, ['/ws/new']);
});

test('openWorkspaceFolder without a root is refused before reaching the host', async () => {
  const { rpc, posted, openedFolders } = makeHarness();
  await rpc.handleRpc(11, 'openWorkspaceFolder', {});
  assert.deepEqual(openedFolders, []);
  assert.match(replies(posted)[0].error ?? '', /a root is required/);
});

test('openExternal hands the host the address as a string, and its answer back', async () => {
  const { rpc, posted, openedUrls } = makeHarness();
  await rpc.handleRpc(12, 'openExternal', { url: 'https://a.b' });
  assert.deepEqual(openedUrls, ['https://a.b']);
  assert.deepEqual(replies(posted)[0].result, { opened: true });
});

test('openExternal without an address reaches the host as empty, which it refuses', async () => {
  const { rpc, posted, openedUrls } = makeHarness();
  await rpc.handleRpc(13, 'openExternal', {});
  await rpc.handleRpc(14, 'openExternal', { url: 1 });
  // Not the params object itself, and not whatever a non-string would print as:
  // the guard reads a string, so anything else arrives empty.
  assert.deepEqual(openedUrls, ['', '']);
  assert.deepEqual(replies(posted)[0].result, { opened: false, reason: 'empty' });
});

test('openExternal without params at all is an error, not an empty address', async () => {
  const { rpc, posted, openedUrls } = makeHarness();
  await rpc.handleRpc(15, 'openExternal', null);
  assert.deepEqual(openedUrls, []);
  assert.match(replies(posted)[0].error ?? '', /params required/);
});

test('loadWorkspaceImage hands the host the image path and the view it is read through', async () => {
  const { rpc, posted, imageLoads } = makeHarness();
  await rpc.handleRpc(16, 'loadWorkspaceImage', { path: ' /proj/shot.png ', scope: { sessionId: 's1' } });

  assert.deepEqual(imageLoads, [{ path: '/proj/shot.png', scope: { sessionId: 's1', projectId: undefined } }]);
  // The answer is the host's two addresses, unchanged: this side makes neither.
  assert.deepEqual(replies(posted)[0].result, {
    src: 'https://file+.vscode-resource.vscode-cdn.net/images/shot.png',
    fileUri: 'file:///storage/images/shot.png',
  });
});

test('loadWorkspaceImage carries a project view, and no view at all as undefined', async () => {
  const { rpc, imageLoads } = makeHarness();
  await rpc.handleRpc(17, 'loadWorkspaceImage', { path: '/proj/shot.png', scope: { projectId: 'p1' } });
  await rpc.handleRpc(18, 'loadWorkspaceImage', { path: '/proj/shot.png', scope: 'nonsense' });

  assert.deepEqual(imageLoads, [
    { path: '/proj/shot.png', scope: { sessionId: undefined, projectId: 'p1' } },
    { path: '/proj/shot.png', scope: { sessionId: undefined, projectId: undefined } },
  ]);
});

test('openSettingsTab opens the named page, and an unknown one is the models list', async () => {
  const { rpc, openedTabs } = makeHarness();
  await rpc.handleRpc(30, 'openSettingsTab', { page: 'accounts' });
  await rpc.handleRpc(31, 'openSettingsTab', { page: 'models' });
  await rpc.handleRpc(32, 'openSettingsTab', { page: 'memory' });
  await rpc.handleRpc(33, 'openSettingsTab', { page: 'nonsense' });
  await rpc.handleRpc(34, 'openSettingsTab', {});

  assert.deepEqual(openedTabs, ['accounts', 'models', 'memory', 'models', 'models']);
});

test('openSettingsTab without params at all is an error, not a page', async () => {
  const { rpc, posted, openedTabs } = makeHarness();
  await rpc.handleRpc(34, 'openSettingsTab', null);

  assert.deepEqual(openedTabs, []);
  assert.match(replies(posted)[0].error ?? '', /params required/);
});

test('loadWorkspaceImage without a path is an error, not a read of the workspace root', async () => {
  const { rpc, posted, imageLoads } = makeHarness();
  await rpc.handleRpc(19, 'loadWorkspaceImage', {});
  await rpc.handleRpc(20, 'loadWorkspaceImage', { path: '   ' });
  await rpc.handleRpc(21, 'loadWorkspaceImage', null);

  assert.deepEqual(imageLoads, []);
  assert.match(replies(posted)[0].error ?? '', /a path is required/);
  assert.match(replies(posted)[1].error ?? '', /a path is required/);
  assert.match(replies(posted)[2].error ?? '', /params required/);
});

test('keeps nothing for a socket this dispatcher never opened', async () => {
  const { rpc, server, posted } = makeHarness();
  server.notify('ws.frame', { socket: 99, data: '{"op":"run_event"}' });
  server.notify('ws.state', { socket: 99, up: false, error: 'closed' });
  server.notify('ws.ping', { socket: 99 });
  await new Promise((resolve) => setImmediate(resolve));
  // The table's growth is the leak itself: no public surface observes it.
  assert.equal((rpc as unknown as { pendingNotes: Map<number, unknown[]> }).pendingNotes.size, 0);
  assert.equal(server.requests.filter((entry) => entry.method === 'ws.pong').length, 0);
  assert.equal(posted.length, 0);
});

test('drops the close notice of a socket this dispatcher already closed', async () => {
  const { rpc, server } = makeHarness();
  await rpc.handleRpc(1, 'ws.open', undefined);
  await rpc.handleRpc(2, 'ws.close', { socket: 1 });
  server.notify('ws.state', { socket: 1, up: false, error: 'closed' });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal((rpc as unknown as { pendingNotes: Map<number, unknown[]> }).pendingNotes.size, 0);
});

test('holds a stranger’s frames only while one of its own opens is in flight', async () => {
  const { rpc, server } = makeHarness();
  const notes = (rpc as unknown as { pendingNotes: Map<number, unknown[]> }).pendingNotes;
  const first = rpc.handleRpc(20, 'ws.open', undefined);
  const second = rpc.handleRpc(21, 'ws.open', undefined);
  server.pushFrame(99, '{"op":"run_event"}');
  assert.equal(notes.has(99), true);
  await Promise.all([first, second]);
  // Both answers claimed their own ids; nothing is left for a socket nobody here opened.
  assert.equal(notes.size, 0);
});

test('an unknown method answers with an error', async () => {
  const { rpc, posted } = makeHarness();
  await rpc.handleRpc(9, 'deleteEverything', {});
  assert.match(replies(posted)[0].error ?? '', /unknown rpc method/);
});
