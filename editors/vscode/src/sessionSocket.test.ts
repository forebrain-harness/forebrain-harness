import test from 'node:test';
import assert from 'node:assert/strict';
import { SessionSocket, TurnRefusedError, isBusyRefusal } from './sessionSocket';

/** The app-server link slice SessionSocket uses. */
class FakeServer {
  readonly sent: { method: string; params: any }[] = [];
  readonly notes: { method: string; params: any }[] = [];
  /** When set, every `ws.send` rejects the way a dropped link does. */
  failSends = false;
  /** When set, `ws.open` rejects the way a dropped link does. */
  failOpens = false;
  private readonly listeners = new Set<(note: { method: string; params: any }) => void>();

  async request(method: string, params?: unknown): Promise<any> {
    this.sent.push({ method, params });
    if (method === 'ws.open') {
      if (this.failOpens) throw new Error('the link is down');
      this.notify('ws.state', { socket: 1, up: true });
      return { socket: 1 };
    }
    if (method === 'ws.send' && this.failSends) throw new Error('the link is down');
    return null;
  }

  subscribe(listener: (note: { method: string; params: any }) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  notify(method: string, params: any): void {
    this.notes.push({ method, params });
    for (const listener of [...this.listeners]) listener({ method, params });
  }

  frame(payload: Record<string, unknown>): void {
    this.notify('ws.frame', { socket: 1, data: JSON.stringify(payload) });
  }

  get sentFrames(): any[] {
    return this.sent.filter((entry) => entry.method === 'ws.send').map((entry) => JSON.parse(entry.params.data));
  }
}

interface Harness {
  socket: SessionSocket;
  server: FakeServer;
  messages: any[];
  links: boolean[];
  logs: string[];
}

function makeHarness(): Harness {
  const server = new FakeServer();
  const messages: any[] = [];
  const links: boolean[] = [];
  const logs: string[] = [];
  const socket = new SessionSocket({
    server,
    log: (line) => logs.push(line),
    listener: (msg) => messages.push(msg),
    onLink: (up) => links.push(up),
  });
  return { socket, server, messages, links, logs };
}

test('open rides ws.open and reports the link up', async () => {
  const { socket, links } = makeHarness();
  await socket.open();
  assert.deepEqual(links, [true]);
  assert.equal(socket.boundSession, undefined);
  await socket.close();
});

test('bind sends the protocol version and resolves on session_bound', async () => {
  const { socket, server } = makeHarness();
  await socket.open();
  const pending = socket.bind('cli-1', 7);
  const sent = server.sentFrames[0];
  assert.equal(sent.op, 'bind_session');
  assert.equal(sent.session_id, 'cli-1');
  assert.equal(sent.cursor, 7);
  assert.equal(sent.protocol_version, '2026-04-18');
  server.frame({ op: 'session_bound', request_id: sent.request_id, session_id: 'cli-1' });
  await pending;
  assert.equal(socket.boundSession, 'cli-1');
  await socket.close();
});

test('start_run resolves with the run id and folds refusals into TurnRefusedError', async () => {
  const { socket, server } = makeHarness();
  await socket.open();

  const started = socket.startRun('cli-1', 'hello');
  const startFrame = server.sentFrames.at(-1);
  assert.equal(startFrame.op, 'start_run');
  server.frame({ op: 'run_started', request_id: startFrame.request_id, run_id: 'run-9' });
  assert.equal(await started, 'run-9');

  const refused = socket.startRun('cli-1', 'again');
  const refuseFrame = server.sentFrames.at(-1);
  server.frame({ op: 'turn_refused', request_id: refuseFrame.request_id, error: 'busy', data: { code: 'session_running' } });
  await assert.rejects(refused, (err: unknown) => err instanceof TurnRefusedError && err.code === 'session_running');
  await socket.close();
});

test('run_event advances the resume cursor and every frame reaches the listener', async () => {
  const { socket, server, messages } = makeHarness();
  await socket.open();
  server.frame({ op: 'run_event', data: { sequence: 12 } });
  server.frame({ op: 'first_token', run_id: 'r' });
  assert.equal(socket.lastSequence, 12);
  assert.deepEqual(messages.map((m) => m.op), ['run_event', 'first_token']);
  await socket.close();
});

test('a bind or start_run whose send fails rejects with that send error, not a timeout', async () => {
  const { socket, server } = makeHarness();
  await socket.open();
  server.failSends = true;
  const startedAt = Date.now();
  await assert.rejects(socket.bind('cli-1', 0), /the link is down/);
  await assert.rejects(socket.startRun('cli-1', 'hello'), /the link is down/);
  assert.ok(Date.now() - startedAt < 1_000, 'rejected immediately, not after the 15s timeout');
  await socket.close();
});

test('a socket that closes without a socket is safe, and close is idempotent', async () => {
  const { socket } = makeHarness();
  await socket.close();
  await socket.close();
  assert.ok(true);
});

test('the four busy refusal codes are recognised, any other code is not', () => {
  for (const code of [
    'session_running',
    'session_awaiting_approval',
    'session_running_elsewhere',
    'session_awaiting_approval_elsewhere',
  ]) {
    assert.equal(isBusyRefusal(code), true, code);
  }
  for (const code of ['', 'session_not_found', 'turn_refused']) {
    assert.equal(isBusyRefusal(code), false, JSON.stringify(code));
  }
});

test('an open() whose ws.open fails rejects and leaves nothing parked for the next open', async () => {
  const { socket, server, links } = makeHarness();
  server.failOpens = true;
  await assert.rejects(socket.open(), /the link is down/);
  await assert.rejects(socket.open(), /the link is down/);
  const parked = (socket as unknown as { opening: unknown[] }).opening;
  assert.equal(parked.length, 0, 'a failed open leaves no waiter behind');
  assert.deepEqual(links, [], 'the link never reported up');
  server.failOpens = false;
  await socket.open();
  assert.deepEqual(links, [true]);
  assert.equal((socket as unknown as { opening: unknown[] }).opening.length, 0);
  await socket.close();
});
