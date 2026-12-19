// The app-server child this window owns: `forebrain app-server` spawned with
// full-pipe stdio and driven by framed JSON-RPC. One process per window, so
// closing the window closes the process (SIGTERM + stdin EOF) and the session
// lives and dies with it.
//
// The link owns the lifecycle the panel reports: connecting while the core
// comes up, ready once it answers a first RPC, unavailable with a neutral
// sentence when the child cannot come back. A child that exits is restarted a
// bounded number of times; every RPC still in flight is rejected, never left
// hanging.
import { spawn } from 'node:child_process';
import type { ChildProcessByStdio } from 'node:child_process';
import type { Readable, Writable } from 'node:stream';
import { stat } from 'node:fs/promises';

/** What the panel says about the backend. No origin, no token, no brand. */
export type AppServerState =
  | { kind: 'connecting' }
  | { kind: 'ready' }
  | { kind: 'unavailable'; reason: 'no-binary' | 'error'; detail: string };

/** A notification the app-server pushed (ws.frame / ws.state / ws.ping). */
export interface AppServerNotification {
  readonly method: string;
  readonly params: any;
}

export type StateListener = (state: AppServerState) => void;
export type NotificationListener = (note: AppServerNotification) => void;

/**
 * Bounds, informed by the Phase 1 process-level measurement (spawn -> first RPC
 * p50 ~40ms, p95 ~61ms, coldest observed 862ms):
 *   START_TIMEOUT_MS  30s  — far above the measured worst case, still finite;
 *   RESTART_MAX       3    — a child that dies three times is a broken install,
 *                             not a slow start, so the panel says so instead;
 *   RPC_TIMEOUT_MS    60s  — unchanged from the webview proxy's own ceiling.
 */
const START_TIMEOUT_MS = 30_000;
const RPC_TIMEOUT_MS = 60_000;
const RESTART_MAX = 3;
const RESTART_BASE_MS = 500;
const RESTART_MAX_MS = 8_000;
/** How long a child must stay ready before its crashes stop counting. */
const STABLE_MS = 1_000;

export class AppServerError extends Error {}

export class AppServerHttpError extends Error {
  constructor(readonly status: number, readonly path: string, body: string) {
    super(`${path} answered ${status}: ${body.slice(0, 200)}`);
  }
}

type Pending = {
  readonly resolve: (value: unknown) => void;
  readonly reject: (err: Error) => void;
  readonly timer: NodeJS.Timeout;
  readonly abort?: { signal: AbortSignal; onAbort: () => void };
};

type Queued = {
  readonly method: string;
  readonly params: unknown;
  readonly timeoutMs: number;
  readonly resolve: (value: unknown) => void;
  readonly reject: (err: Error) => void;
  timer?: NodeJS.Timeout;
  readonly signal?: AbortSignal;
  onAbort?: () => void;
};

/**
 * Finds the binary: the first candidate that is a plain file, in the order
 * `binaryCandidates` handed over (the extension's own vendor copy, then PATH).
 */
export async function findForebrainBinary(candidates: readonly string[]): Promise<string | undefined> {
  for (const candidate of candidates) {
    try {
      const info = await stat(candidate);
      if (info.isFile()) return candidate;
    } catch {
      // try the next one
    }
  }
  return undefined;
}

/**
 * The environment the child inherits, with `FOREBRAIN_HOME` set when the
 * `forebrain.home` setting names a directory. Left unset, the core keeps its own
 * default (`~/.forebrain`) — the same home a locally installed forebrain uses,
 * and a `FOREBRAIN_HOME` already in the reader's shell still means what it means
 * for the CLI.
 */
export function childEnv(home: string, env: NodeJS.ProcessEnv = process.env): NodeJS.ProcessEnv {
  return home === '' ? env : { ...env, FOREBRAIN_HOME: home };
}

/**
 * The host's handle on one app-server process. Requests made before the core is
 * up wait for it; a child death rejects them; a restart flushes them again.
 */
export class AppServerLink {
  private child?: ChildProcessByStdio<Writable, Readable, Readable>;
  private buffer = Buffer.alloc(0);
  private nextId = 1;
  private pending = new Map<number, Pending>();
  private queue: Queued[] = [];
  private state: AppServerState = { kind: 'connecting' };
  private disposed = false;
  private ready = false;
  private restarts = 0;
  private restartTimer?: NodeJS.Timeout;
  // A child that stays up this long earns a fresh restart budget; one that dies
  // sooner is a crash loop, not a slow start.
  private stableTimer?: NodeJS.Timeout;
  private exiting = false;
  private stateListeners = new Set<StateListener>();
  private noteListeners = new Set<NotificationListener>();

  constructor(
    private readonly candidates: readonly string[],
    private readonly log: (line: string) => void,
    private readonly env: NodeJS.ProcessEnv = process.env,
    /** Test seam: the arguments to hand the binary (`['app-server']` in use). */
    private readonly args: readonly string[] = ['app-server'],
  ) {}

  /** Starts the child and resolves once the core has answered its first RPC. */
  async start(): Promise<void> {
    const binary = await findForebrainBinary(this.candidates);
    if (!binary) {
      const detail = "No forebrain binary: the extension's vendor copy is missing (reinstall the extension) and forebrain is not on PATH.";
      this.setState({ kind: 'unavailable', reason: 'no-binary', detail });
      throw new AppServerError(detail);
    }
    await this.spawn(binary);
  }

  /** The panel state the link is in right now. */
  get currentState(): AppServerState {
    return this.state;
  }

  get isReady(): boolean {
    return this.ready;
  }

  /** The child's pid, for lifecycle assertions; undefined when none runs. */
  get pid(): number | undefined {
    return this.child?.pid ?? undefined
  }

  onState(listener: StateListener): () => void {
    this.stateListeners.add(listener);
    listener(this.state);
    return () => this.stateListeners.delete(listener);
  }

  subscribe(listener: NotificationListener): () => void {
    this.noteListeners.add(listener);
    return () => this.noteListeners.delete(listener);
  }

  /**
   * One JSON-RPC request. While the core is still coming up it queues; if the
   * child dies first it rejects, and the caller surfaces the link state.
   */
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

  /** Ends the process for good: SIGTERM, then stdin EOF, then SIGKILL if needed. */
  async dispose(): Promise<void> {
    if (this.disposed) return;
    this.disposed = true;
    if (this.restartTimer) clearTimeout(this.restartTimer);
    if (this.stableTimer) clearTimeout(this.stableTimer);
    this.failAll(new AppServerError('the app server is closed'));
    const child = this.child;
    this.child = undefined;
    if (!child || child.exitCode !== null) return;
    await stopChild(child, this.log);
  }

  // --- internals ---------------------------------------------------------

  private setState(state: AppServerState): void {
    this.state = state;
    for (const listener of this.stateListeners) listener(state);
  }

  private note(method: string, params: unknown): void {
    for (const listener of this.noteListeners) listener({ method, params });
  }

  private async spawn(binary: string): Promise<void> {
    this.setState({ kind: 'connecting' });
    const child = spawn(binary, [...this.args], { stdio: ['pipe', 'pipe', 'pipe'], env: this.env }) as ChildProcessByStdio<Writable, Readable, Readable>;
    this.child = child;
    this.exiting = false;
    child.stdout.on('data', (chunk: Buffer) => this.onStdout(chunk));
    child.stderr?.on('data', (chunk: Buffer) => this.onStderr(chunk));
    child.on('error', (err) => this.onExit(err));
    child.on('exit', (code, signal) => this.onExit(null, code, signal));
    // A write that lands on a child that just died surfaces as an async EPIPE on
    // stdin, not a synchronous throw. Without this listener Node raises it as an
    // uncaught 'error' event and takes the whole extension host down; the `exit`
    // handler above is what rejects the in-flight RPCs (with the exit code).
    child.stdin.on('error', () => { /* handled: the exit event settles in-flight RPCs */ });

    // The first RPC doubles as the readiness probe: any JSON-RPC answer proves
    // the core is assembled, whatever the API said.
    try {
      await this.sendProbe();
      if (this.disposed) return;
      this.ready = true;
      this.stableTimer = setTimeout(() => {
        this.stableTimer = undefined;
        this.restarts = 0;
      }, STABLE_MS);
      this.setState({ kind: 'ready' });
      this.flushQueue();
    } catch (err) {
      if (this.disposed || this.exiting) return;
      this.scheduleRestart(err instanceof Error ? err : new AppServerError(String(err)));
    }
  }

  private sendProbe(): Promise<void> {
    return new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => reject(new AppServerError(`the app server did not answer within ${START_TIMEOUT_MS / 1000}s`)), START_TIMEOUT_MS);
      this.send<void>('http', { method: 'GET', path: '/api/v1/projects' }, START_TIMEOUT_MS)
        .then(() => { clearTimeout(timer); resolve(); })
        .catch((err) => { clearTimeout(timer); reject(err instanceof Error ? err : new AppServerError(String(err))); });
    });
  }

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

  private failAll(err: Error): void {
    for (const pending of [...this.pending.values()]) {
      clearTimeout(pending.timer);
      if (pending.abort) pending.abort.signal.removeEventListener('abort', pending.abort.onAbort);
      pending.reject(err);
    }
    this.pending.clear();
    for (const entry of this.queue.splice(0)) {
      if (entry.timer) clearTimeout(entry.timer);
      if (entry.onAbort && entry.signal) entry.signal.removeEventListener('abort', entry.onAbort);
      entry.reject(err);
    }
  }

  private onStdout(chunk: Buffer): void {
    this.buffer = Buffer.concat([this.buffer, chunk]);
    for (;;) {
      const headerEnd = this.buffer.indexOf('\r\n\r\n');
      if (headerEnd < 0) return;
      const header = this.buffer.subarray(0, headerEnd).toString('utf8');
      const match = /Content-Length:\s*(\d+)/i.exec(header);
      if (!match) {
        this.buffer = Buffer.alloc(0);
        return;
      }
      const length = Number.parseInt(match[1], 10);
      const bodyStart = headerEnd + 4;
      if (this.buffer.length < bodyStart + length) return;
      const raw = this.buffer.subarray(bodyStart, bodyStart + length).toString('utf8');
      this.buffer = this.buffer.subarray(bodyStart + length);
      this.onFrame(raw);
    }
  }

  private onFrame(raw: string): void {
    let message: any;
    try {
      message = JSON.parse(raw);
    } catch {
      return; // a partial or non-JSON frame ends the read on the server side
    }
    if (message && typeof message.id === 'number' && (message.result !== undefined || message.error !== undefined)) {
      const pending = this.pending.get(message.id);
      if (!pending) return;
      this.pending.delete(message.id);
      clearTimeout(pending.timer);
      if (pending.abort) pending.abort.signal.removeEventListener('abort', pending.abort.onAbort);
      if (message.error) pending.reject(new AppServerError(String(message.error.message ?? message.error)));
      else pending.resolve(message.result);
      return;
    }
    if (message && typeof message.method === 'string') {
      this.note(message.method, message.params);
    }
  }

  private onStderr(chunk: Buffer): void {
    for (const line of chunk.toString('utf8').split(/\r?\n/)) {
      if (line.trim()) this.log(`app server: ${line}`);
    }
  }

  private onExit(err: Error | null, code?: number | null, signal?: string | null): void {
    if (this.exiting || this.disposed) return;
    this.exiting = true;
    if (this.stableTimer) {
      clearTimeout(this.stableTimer);
      this.stableTimer = undefined;
    }
    const detail = err?.message
      ?? (signal ? `the app server exited (${signal})` : `the app server exited (code ${code ?? 'null'})`);
    this.ready = false;
    this.failAll(new AppServerError(detail));
    if (this.disposed) return;
    this.scheduleRestart(new AppServerError(detail));
  }

  private scheduleRestart(reason: Error): void {
    if (this.disposed || this.restarts >= RESTART_MAX) {
      this.setState({
        kind: 'unavailable',
        reason: 'error',
        detail: `${reason.message}. The app server was restarted ${this.restarts} times without staying up.`,
      });
      return;
    }
    const delay = Math.min(RESTART_BASE_MS * 2 ** this.restarts, RESTART_MAX_MS);
    this.restarts += 1;
    this.log(`app server: restarting in ${delay} ms (attempt ${this.restarts}/${RESTART_MAX})`);
    this.restartTimer = setTimeout(() => {
      this.restartTimer = undefined;
      if (this.disposed) return;
      void this.start();
    }, delay);
  }
}

/** Stops a child the way the window close does: SIGTERM, stdin EOF, then kill. */
async function stopChild(
  child: ChildProcessByStdio<Writable, Readable, Readable>,
  log: (line: string) => void,
): Promise<void> {
  await new Promise<void>((resolve) => {
    const kill = setTimeout(() => {
      try { child.kill('SIGKILL'); } catch { /* already gone */ }
      resolve();
    }, 5_000);
    child.once('exit', () => {
      clearTimeout(kill);
      resolve();
    });
    try { child.stdin.end(); } catch { /* stdin may already be gone */ }
    try { child.kill('SIGTERM'); } catch { /* already gone */ }
  });
  log('app server: stopped');
}

/** The REST shape approvals/deliverables/commands speak. */
export interface HttpBackend {
  getJson<T>(path: string): Promise<T>;
  postJson<T>(path: string, body: unknown): Promise<T>;
}

/**
 * Adapts the app-server `http` RPC to the small REST surface those modules use.
 * There is no bearer header: the parent/child pipe is local trust.
 */
export function httpBackend(link: AppServerLink): HttpBackend {
  return {
    async getJson<T>(path: string): Promise<T> {
      return callJson<T>(link, 'GET', path);
    },
    async postJson<T>(path: string, body: unknown): Promise<T> {
      return callJson<T>(link, 'POST', path, body);
    },
  };
}

async function callJson<T>(link: AppServerLink, verb: 'GET' | 'POST', path: string, body?: unknown): Promise<T> {
  const reply = await link.request<{ status: number; headers: Record<string, string>; body: string }>('http', {
    method: verb,
    path,
    headers: body === undefined ? {} : { 'content-type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const text = String(reply.body ?? '');
  if (reply.status < 200 || reply.status >= 300) throw new AppServerHttpError(reply.status, path, text);
  if (text === '') return undefined as T;
  try {
    return JSON.parse(text) as T;
  } catch {
    return text as unknown as T;
  }
}
