// Protocol v1 as the extension sees it: the frames it exchanges with the
// native-messaging host relay (which forwards them to the forebrain process),
// the error codes a tool may fail with, and the JSON framing.
//
// The Go side is pkg/browser/protocol.go; the two must be changed together.

export const PROTOCOL_VERSION = 1;

/** The native-messaging host Chrome starts (pkg/browser/protocol.go HostName). */
export const HOST_NAME = 'com.forebrain_harness.browser';

/** The protocol's error codes (pkg/browser/protocol.go Err*). */
export const ERR = {
  NOT_CONNECTED: 'NOT_CONNECTED',
  EXT_NOT_CONNECTED: 'EXT_NOT_CONNECTED',
  EXT_DISABLED: 'EXT_DISABLED',
  PROTECTED_PAGE: 'PROTECTED_PAGE',
  BLOCKED_HOST: 'BLOCKED_HOST',
  HOST_CHANGED: 'HOST_CHANGED',
  TAB_NOT_FOUND: 'TAB_NOT_FOUND',
  ELEMENT_NOT_FOUND: 'ELEMENT_NOT_FOUND',
  STALE_REF: 'STALE_REF',
  TIMEOUT: 'TIMEOUT',
  DEBUGGER_UNAVAILABLE: 'DEBUGGER_UNAVAILABLE',
  EVAL_DISABLED: 'EVAL_DISABLED',
  INVALID_PARAMS: 'INVALID_PARAMS',
  CAPTURE_FAILED: 'CAPTURE_FAILED',
  NO_HISTORY: 'NO_HISTORY',
  JS_DIALOG: 'JS_DIALOG',
  INTERNAL: 'INTERNAL',
} as const;

export type ErrorCode = (typeof ERR)[keyof typeof ERR];

/** A tool failure as it travels on the wire: {code, message, hint}. */
export interface WireError {
  code: string;
  message: string;
  hint?: string;
}

/** ToolError is what every tool throws: the code, the sentence the model reads
 * and, optionally, what to do about it. */
export class ToolError extends Error {
  readonly code: string;
  readonly hint?: string;

  constructor(code: string, message: string, hint?: string) {
    super(message);
    this.name = 'ToolError';
    this.code = code;
    this.hint = hint;
  }

  toWire(): WireError {
    const out: WireError = { code: this.code, message: this.message };
    if (this.hint) out.hint = this.hint;
    return out;
  }
}

/** Any thrown value as a WireError: a ToolError keeps its code, anything else
 * becomes INTERNAL with its message. */
export function toWireError(err: unknown): WireError {
  if (err instanceof ToolError) return err.toWire();
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    const e = err as { code: unknown; message: unknown; hint?: unknown };
    if (typeof e.code === 'string' && typeof e.message === 'string') {
      const out: WireError = { code: e.code, message: e.message };
      if (typeof e.hint === 'string' && e.hint) out.hint = e.hint;
      return out;
    }
  }
  if (err instanceof Error) return { code: ERR.INTERNAL, message: err.message };
  return { code: ERR.INTERNAL, message: String(err) };
}

export interface ExtensionInfo {
  version: string;
  chrome: string;
  profile: string;
  id: string;
}

export interface HarnessInfo {
  version: string;
  pid: number;
  cwd: string;
  surface: string;
}

export interface HelloFrame {
  type: 'hello';
  protocol: number;
  extension: ExtensionInfo;
}

export interface HelloAckFrame {
  type: 'hello_ack';
  protocol: number;
  harness: HarnessInfo;
}

export interface RequestFrame {
  type: 'request';
  id: string;
  session: string;
  sessionTitle?: string;
  tool: string;
  args?: Record<string, unknown>;
  timeoutMs?: number;
  profile?: string;
}

export interface ResponseFrame {
  type: 'response';
  id: string;
  ok: boolean;
  result?: ToolResult;
  error?: WireError;
}

/** What an extension tool answers: the text the model reads and, for a
 * screenshot, the pixels. */
export interface ToolResult {
  text: string;
  image?: { mime: string; data: string };
  [extra: string]: unknown;
}

export type ProtocolFrame = HelloFrame | HelloAckFrame | RequestFrame | ResponseFrame | { type: 'ping' } | { type: 'pong' };

const KNOWN_TYPES = new Set(['hello', 'hello_ack', 'request', 'response', 'ping', 'pong', 'bye', 'host']);

/** parseLine decodes one NDJSON frame from the host relay. An unknown type, a
 * non-object or another protocol version is refused (never acted on). */
export function parseLine(line: string): ProtocolFrame {
  const text = String(line ?? '').trim();
  if (!text) throw new ToolError(ERR.INVALID_PARAMS, 'the frame is empty');
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch (e) {
    throw new ToolError(ERR.INVALID_PARAMS, `the frame is not JSON: ${(e as Error).message}`);
  }
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    throw new ToolError(ERR.INVALID_PARAMS, 'the frame is not a JSON object');
  }
  const type = (value as { type?: unknown }).type;
  if (typeof type !== 'string' || !KNOWN_TYPES.has(type)) {
    throw new ToolError(ERR.INVALID_PARAMS, `unknown frame type ${JSON.stringify(type)}`);
  }
  const protocol = (value as { protocol?: unknown }).protocol;
  if ((type === 'hello' || type === 'hello_ack') && protocol !== PROTOCOL_VERSION) {
    throw new ToolError(ERR.INVALID_PARAMS, `protocol ${JSON.stringify(protocol)} is not ${PROTOCOL_VERSION}`);
  }
  return value as ProtocolFrame;
}

/** stringify encodes one frame for the host relay: compact JSON, no newline
 * (the native-messaging framing adds its own length prefix). */
export function stringify(frame: ProtocolFrame): string {
  return JSON.stringify(frame);
}

/** A request's own deadline: the harness's timeout minus the two seconds the
 * extension keeps for its own bookkeeping, so an answer still arrives in time
 * to be delivered. */
export function internalTimeoutMs(envelopeTimeoutMs: number | undefined, fallbackMs = 15000): number {
  const outer = typeof envelopeTimeoutMs === 'number' && envelopeTimeoutMs > 0 ? envelopeTimeoutMs : fallbackMs;
  return Math.max(1000, outer - 2000);
}
