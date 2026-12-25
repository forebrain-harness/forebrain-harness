// The host's own chat socket to this window's app-server: the extension host as
// one more client of the chat protocol, beside the webview's connection inside
// the panel.
//
// It only ever observes and (for a command that sends a selection) starts a
// turn. Approval decisions go over REST through httpBackend, because the
// receipt of an `approve_action` op goes back only to the socket that sent it.
//
// The socket is carried by the app-server JSON-RPC channel: ws.open/send/close,
// frames arriving as notifications. One `SessionSocket` instance is one "link"
// period; when the child restarts the link state it tracks simply reports down
// and a fresh instance is built by the host wiring.
import type { AppServerLink } from './appServer';

export const WS_PROTOCOL_VERSION = '2026-04-18';

const REQUEST_TIMEOUT_MS = 15_000;

export interface ServerMessage {
  op: string;
  [k: string]: unknown;
}

export type Listener = (msg: ServerMessage) => void;

export interface SessionSocketOptions {
  /** The app-server link this window owns. */
  readonly server: Pick<AppServerLink, 'request' | 'subscribe'>;
  readonly log: (line: string) => void;
  /** Every parsed frame, before this class looks at it. */
  readonly listener: Listener;
  /** Link transitions for the status bar: true once the socket is open, false when it closes. */
  readonly onLink?: (up: boolean) => void;
}

/** A `start_run` the app-server refused, with the code it refused with when it gave one. */
export class TurnRefusedError extends Error {
  constructor(
    message: string,
    readonly code: string,
  ) {
    super(message);
  }
}

/** The engine's four "this session is busy on another surface" refusal codes. */
const BUSY_CODES = new Set([
  'session_running',
  'session_awaiting_approval',
  'session_running_elsewhere',
  'session_awaiting_approval_elsewhere',
]);

/** True when a refusal code means another surface is running this conversation. */
export function isBusyRefusal(code: string): boolean {
  return BUSY_CODES.has(code);
}

interface Waiter<T> {
  readonly resolve: (value: T) => void;
  readonly reject: (err: Error) => void;
  readonly timer: NodeJS.Timeout;
}

function asObject(value: unknown): Record<string, unknown> {
  return typeof value === 'object' && value !== null ? (value as Record<string, unknown>) : {};
}

function str(value: unknown): string {
  return typeof value === 'string' ? value : '';
}

export class SessionSocket {
  private socketId?: number;
  private ready = false;
  private closed = false;
  private session?: string;
  private sequence = 0;
  private requestCounter = 0;
  private readonly opening: { resolve: () => void; reject: (err: Error) => void }[] = [];
  private readonly binds = new Map<string, Waiter<void>>();
  private readonly runs = new Map<string, Waiter<string>>();
  private unsubscribe?: () => void;

  constructor(private readonly options: SessionSocketOptions) {}

  /** The session this socket is bound to (set as soon as `bind` is called, not when it is acknowledged). */
  get boundSession(): string | undefined {
    return this.session;
  }

  /** Highest `data.sequence` seen on a `run_event`: what a rebind resumes from. */
  get lastSequence(): number {
    return this.sequence;
  }

  /** Resolves once the socket is open. Rejects if called after `close()`. */
  async open(): Promise<void> {
    if (this.closed) throw new Error('the session socket is closed');
    if (this.ready) return;
    const answer = await this.options.server.request<{ socket: number }>('ws.open', undefined);
    if (this.closed) throw new Error('the session socket is closed');
    this.socketId = answer.socket;
    this.unsubscribe = this.options.server.subscribe((note) => {
      if (note.method === 'ws.frame') {
        const params = asObject(note.params);
        if (params.socket === this.socketId) this.receive(str(params.data));
      } else if (note.method === 'ws.state') {
        const params = asObject(note.params);
        if (params.socket !== this.socketId) return;
        if (params.up === true) this.markUp();
        else this.markDown();
      }
    });
    // Parked only once ws.open has answered: a failed request throws out of
    // open() and must leave neither a waiter for a later markUp to resolve nor
    // a promise nobody settles.
    const opened = new Promise<void>((resolve, reject) => this.opening.push({ resolve, reject }));
    this.markUp();
    return opened;
  }

  /**
   * Binds to a session (re-binding another one is allowed) and resolves on
   * `session_bound` — not on the end of the history replay, which the server
   * sends after it.
   */
  bind(sessionId: string, cursor = 0): Promise<void> {
    if (this.closed) return Promise.reject(new Error('the session socket is closed'));
    if (!this.ready) return Promise.reject(new Error('the app server link is not up'));
    this.session = sessionId;
    const requestId = this.nextRequestId();
    const bound = this.expect(this.binds, requestId);
    void this.send({ op: 'bind_session', protocol_version: WS_PROTOCOL_VERSION, request_id: requestId, session_id: sessionId, cursor })
      .catch((err: unknown) => this.fail(this.binds, requestId, err instanceof Error ? err : new Error(String(err))));
    return bound;
  }

  /**
   * Sends `start_run` and resolves with the run id on `run_started`; rejects on
   * `turn_withdrawn` / `turn_refused` / `run_error` for that request, or after
   * 15 s.
   */
  startRun(sessionId: string, content: string): Promise<string> {
    if (this.closed) return Promise.reject(new Error('the session socket is closed'));
    if (!this.ready) return Promise.reject(new Error('the app server link is not up; send from the panel instead'));
    const requestId = this.nextRequestId();
    const started = this.expect(this.runs, requestId);
    void this.send({
      op: 'start_run',
      protocol_version: WS_PROTOCOL_VERSION,
      request_id: requestId,
      session_id: sessionId,
      message: { content, role: 'user' },
    }).catch((err: unknown) => this.fail(this.runs, requestId, err instanceof Error ? err : new Error(String(err))));
    return started;
  }

  /** Stops for good: no reopen, and no further `open()`. Idempotent. */
  async close(): Promise<void> {
    if (this.closed) return;
    this.closed = true;
    this.ready = false;
    const closing = new Error('the session socket is closed');
    this.abandon(closing);
    this.rejectOpening(closing);
    this.unsubscribe?.();
    this.unsubscribe = undefined;
    const id = this.socketId;
    this.socketId = undefined;
    if (id !== undefined) {
      try {
        await this.options.server.request('ws.close', { socket: id });
      } catch {
        // The link may already be gone; closing locally is still complete.
      }
    }
  }

  private markUp(): void {
    this.ready = true;
    this.options.onLink?.(true);
    for (const waiter of this.opening.splice(0)) waiter.resolve();
    // A fresh socket knows no session: nothing to resume yet. The host re-binds
    // explicitly when it has a conversation to follow.
  }

  private markDown(): void {
    this.ready = false;
    this.options.onLink?.(false);
    this.abandon(new Error('the app server link closed'));
  }

  private receive(raw: string): void {
    let parsed: unknown;
    try {
      parsed = JSON.parse(raw);
    } catch {
      this.options.log('session socket: dropped a frame that is not JSON');
      return;
    }
    if (typeof parsed !== 'object' || parsed === null) {
      this.options.log('session socket: dropped a frame that is not an object');
      return;
    }
    const message = parsed as ServerMessage;
    // The listener first: the reducer is the only reader that sees every frame.
    this.options.listener(message);
    const data = asObject(message.data);
    switch (message.op) {
      case 'connected':
        this.markUp();
        return;
      case 'run_event': {
        const sequence = data.sequence;
        if (typeof sequence === 'number' && sequence > this.sequence) this.sequence = sequence;
        return;
      }
      case 'session_bound':
        this.settle(this.binds, str(message.request_id));
        return;
      case 'run_started':
        this.succeed(this.runs, str(message.request_id), str(message.run_id));
        return;
      case 'turn_withdrawn':
      case 'turn_refused':
      case 'run_error': {
        const error = str(message.error) || `the app server refused the turn (${message.op})`;
        this.fail(this.runs, str(message.request_id), new TurnRefusedError(error, str(data.code)));
        return;
      }
      case 'run_warning':
        // The history snapshot this bind asked for is not available; waiting
        // for its replay would be waiting for frames that never come.
        if (str(message.message) === 'session_event_snapshot_unavailable') {
          this.rejectAll(this.binds, new Error('the session history snapshot is unavailable'));
        }
        return;
      default:
        return;
    }
  }

  private async send(frame: Record<string, unknown>): Promise<void> {
    const id = this.socketId;
    if (id === undefined) throw new Error('the app server link is not up');
    await this.options.server.request('ws.send', { socket: id, data: JSON.stringify(frame) });
  }

  private nextRequestId(): string {
    this.requestCounter += 1;
    return `fs-${this.requestCounter}`;
  }

  private expect<T>(waiters: Map<string, Waiter<T>>, requestId: string): Promise<T> {
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        waiters.delete(requestId);
        reject(new Error('the app server did not answer in time'));
      }, REQUEST_TIMEOUT_MS);
      waiters.set(requestId, { resolve, reject, timer });
    });
  }

  private settle<T>(waiters: Map<string, Waiter<T>>, requestId: string): void {
    this.take(waiters, requestId)?.resolve(undefined as T);
  }

  private succeed<T>(waiters: Map<string, Waiter<T>>, requestId: string, value: T): void {
    this.take(waiters, requestId)?.resolve(value);
  }

  private fail<T>(waiters: Map<string, Waiter<T>>, requestId: string, err: Error): void {
    this.take(waiters, requestId)?.reject(err);
  }

  private take<T>(waiters: Map<string, Waiter<T>>, requestId: string): Waiter<T> | undefined {
    const waiter = waiters.get(requestId);
    if (!waiter) return undefined;
    waiters.delete(requestId);
    clearTimeout(waiter.timer);
    return waiter;
  }

  /** Rejects every outstanding request of every kind. */
  private abandon(err: Error): void {
    this.rejectAll(this.binds, err);
    this.rejectAll(this.runs, err);
  }

  private rejectAll<T>(waiters: Map<string, Waiter<T>>, err: Error): void {
    for (const requestId of [...waiters.keys()]) this.fail(waiters, requestId, err);
  }

  private rejectOpening(err: Error): void {
    for (const waiter of this.opening.splice(0)) waiter.reject(err);
  }
}
