// CDP through chrome.debugger: lazy attach, the event buffers the debugging
// tools read, the dialog handling, and settle (a page that stopped loading).
//
// One attached tab can be read from the background while the user looks at
// another one: attach enables focus emulation, so Chrome keeps painting it.
import { ERR, ToolError } from './protocol';

export interface ConsoleEntry {
  at: number;
  level: string;
  text: string;
  url?: string;
  line?: number;
}

export interface NetworkEntry {
  at: number;
  requestId: string;
  url: string;
  method: string;
  type?: string;
  status?: number;
  failed?: boolean;
  errorText?: string;
  finishedAt?: number;
}

export interface DialogInfo {
  at: number;
  type: string;
  message: string;
  defaultPrompt?: string;
}

export interface CdpState {
  attached: boolean;
  console: ConsoleEntry[];
  network: NetworkEntry[];
  inflight: Map<string, { url: string; type: string; at: number }>;
  dialog: DialogInfo | null;
  dialogLog: DialogInfo[];
  lastEventAt: number;
  lastActivityAt: number;
  detachReason?: string;
}

const MAX_BUFFER = 300;
const IDLE_DETACH_MS = 60_000;
const BUFFER_TTL_MS = 10 * 60_000;
const SETTLE_TYPES = new Set(['Document', 'Stylesheet', 'Script', 'XHR', 'Fetch', 'Font']);

const states = new Map<number, CdpState>();

function blankState(): CdpState {
  return {
    attached: false,
    console: [],
    network: [],
    inflight: new Map(),
    dialog: null,
    dialogLog: [],
    lastEventAt: 0,
    lastActivityAt: Date.now(),
  };
}

/** state is the buffers of one tab (created on first use). */
export function state(tabId: number): CdpState {
  let s = states.get(tabId);
  if (!s) {
    s = blankState();
    states.set(tabId, s);
  }
  return s;
}

/** touchTab marks the tab as used now: the idle detach leaves it attached. */
export function touchTab(tabId: number): void {
  state(tabId).lastActivityAt = Date.now();
}

export function isAttached(tabId: number): boolean {
  return state(tabId).attached;
}

function pushCapped<T>(list: T[], item: T): void {
  list.push(item);
  if (list.length > MAX_BUFFER) list.splice(0, list.length - MAX_BUFFER);
}

/** attach attaches the debugger to a tab and turns on the domains the tools
 * read. A page the debugger may not attach to is DEBUGGER_UNAVAILABLE. */
export async function attach(tabId: number): Promise<void> {
  const s = state(tabId);
  if (s.attached) {
    s.lastActivityAt = Date.now();
    return;
  }
  try {
    await chrome.debugger.attach({ tabId }, '1.3');
  } catch (err) {
    const message = (err as Error)?.message ?? String(err);
    throw new ToolError(
      ERR.DEBUGGER_UNAVAILABLE,
      `the debugger cannot attach to tab ${tabId}: ${message}`,
      'the page may be a browser page, another extension page, or already debugged by DevTools',
    );
  }
  try {
    await chrome.debugger.sendCommand({ tabId }, 'Page.enable');
    await chrome.debugger.sendCommand({ tabId }, 'Runtime.enable');
    await chrome.debugger.sendCommand({ tabId }, 'Network.enable');
    await chrome.debugger.sendCommand({ tabId }, 'Log.enable');
    // Background tabs keep painting (and so keep answering screenshots).
    await chrome.debugger.sendCommand({ tabId }, 'Emulation.setFocusEmulationEnabled', { enabled: true });
  } catch (err) {
    await chrome.debugger.detach({ tabId }).catch(() => undefined);
    throw new ToolError(ERR.DEBUGGER_UNAVAILABLE, `the debugger attached to tab ${tabId} but could not enable its domains: ${(err as Error).message}`);
  }
  const fresh = state(tabId);
  fresh.attached = true;
  fresh.detachReason = undefined;
  fresh.lastActivityAt = Date.now();
}

/** detach drops the debugger but keeps the buffers: they stay readable for ten
 * minutes after the tab went idle. */
export async function detach(tabId: number, reason?: string): Promise<void> {
  const s = state(tabId);
  if (!s.attached) return;
  s.attached = false;
  s.detachReason = reason;
  try {
    await chrome.debugger.detach({ tabId });
  } catch {
    // already detached by Chrome (the tab closed, DevTools took it)
  }
}

export function forget(tabId: number): void {
  states.delete(tabId);
}

/** send runs one CDP command. While a JS dialog is open the page is frozen:
 * every command but answering the dialog fails with JS_DIALOG. */
export async function send<T = unknown>(tabId: number, method: string, params?: Record<string, unknown>): Promise<T> {
  const s = state(tabId);
  s.lastActivityAt = Date.now();
  if (s.dialog && method !== 'Page.handleJavaScriptDialog') {
    throw new ToolError(
      ERR.JS_DIALOG,
      `the page is blocked by a JavaScript ${s.dialog.type}: ${JSON.stringify(s.dialog.message)}`,
      'answer it with browser_act dialog (accept or dismiss), then retry',
    );
  }
  try {
    const result = await chrome.debugger.sendCommand({ tabId }, method, params);
    return result as T;
  } catch (err) {
    const message = (err as Error)?.message ?? String(err);
    if (/No dialog is showing|dialog/i.test(message)) {
      throw new ToolError(ERR.JS_DIALOG, `the page answered: ${message}`, 'call browser_act dialog to see whether a dialog is open');
    }
    if (/Detached|not attached|No tab with given id/i.test(message)) {
      state(tabId).attached = false;
      throw new ToolError(ERR.DEBUGGER_UNAVAILABLE, `the debugger is not attached to tab ${tabId}: ${message}`, 'retry the call; the extension re-attaches on demand');
    }
    throw new ToolError(ERR.INTERNAL, `${method} failed: ${message}`);
  }
}

/** Page metrics as the page reports them (CSS pixels). */
export interface PageMetrics {
  width: number;
  height: number;
  contentWidth: number;
  contentHeight: number;
  scrollX: number;
  scrollY: number;
}

export async function metrics(tabId: number): Promise<PageMetrics> {
  const m = await send<{
    cssLayoutViewport?: { clientWidth: number; clientHeight: number; pageX: number; pageY: number };
    cssContentSize?: { width: number; height: number };
  }>(tabId, 'Page.getLayoutMetrics');
  return {
    width: m.cssLayoutViewport?.clientWidth ?? 0,
    height: m.cssLayoutViewport?.clientHeight ?? 0,
    contentWidth: m.cssContentSize?.width ?? 0,
    contentHeight: m.cssContentSize?.height ?? 0,
    scrollX: m.cssLayoutViewport?.pageX ?? 0,
    scrollY: m.cssLayoutViewport?.pageY ?? 0,
  };
}

/** settle waits for the page to stop loading: no Document/Stylesheet/Script/
 * XHR/Fetch/Font request in flight and no new event for quietMs. An
 * about:blank that a tab_open was navigated away from is reloaded once. */
export async function settle(
  tabId: number,
  opts: { timeoutMs?: number; minMs?: number; quietMs?: number } = {},
): Promise<void> {
  const timeoutMs = opts.timeoutMs ?? 10000;
  const minMs = opts.minMs ?? 250;
  const quietMs = opts.quietMs ?? 600;
  const started = Date.now();
  let reloadedBlank = false;
  while (Date.now() - started < timeoutMs) {
    const s = state(tabId);
    const busy = [...s.inflight.values()].some((r) => SETTLE_TYPES.has(r.type));
    const quiet = Date.now() - s.lastEventAt >= quietMs;
    const longEnough = Date.now() - started >= minMs;
    if (!busy && quiet && longEnough) return;
    if (!reloadedBlank && Date.now() - started >= Math.max(minMs, 600)) {
      reloadedBlank = true;
      try {
        const page = await pageInfo(tabId);
        if (!page.url || page.url === 'about:blank') {
          await send(tabId, 'Page.reload');
          continue;
        }
      } catch {
        // an attached tab whose page cannot be read: fall through to the wait
      }
    }
    await sleep(150);
  }
}

export interface PageInfo {
  url: string;
  title: string;
}

/** pageInfo is the document's own URL and title, as the page reports them. */
export async function pageInfo(tabId: number): Promise<PageInfo> {
  const result = await send<{ result: { value?: { url: string; title: string } } }>(tabId, 'Runtime.evaluate', {
    expression: '({ url: location.href, title: document.title })',
    returnByValue: true,
  });
  const value = result?.result?.value;
  return { url: value?.url ?? '', title: value?.title ?? '' };
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/** onEvent routes chrome.debugger's events into the tab's buffers. */
export function onEvent(source: chrome.debugger.Debuggee, method: string, params?: object): void {
  const tabId = source.tabId;
  if (tabId == null) return;
  const s = state(tabId);
  s.lastEventAt = Date.now();
  const p = (params ?? {}) as Record<string, any>;
  switch (method) {
    case 'Network.requestWillBeSent': {
      const request = p.request ?? {};
      const entry: NetworkEntry = {
        at: Date.now(),
        requestId: p.requestId,
        url: request.url ?? '',
        method: request.method ?? 'GET',
        type: p.type,
      };
      pushCapped(s.network, entry);
      if (p.type) s.inflight.set(p.requestId, { url: entry.url, type: p.type, at: entry.at });
      break;
    }
    case 'Network.responseReceived': {
      const entry = s.network.find((e) => e.requestId === p.requestId);
      if (entry) {
        entry.status = p.response?.status;
        entry.type = p.type ?? entry.type;
      }
      break;
    }
    case 'Network.loadingFinished': {
      const entry = s.network.find((e) => e.requestId === p.requestId);
      if (entry) entry.finishedAt = Date.now();
      s.inflight.delete(p.requestId);
      break;
    }
    case 'Network.loadingFailed': {
      const entry = s.network.find((e) => e.requestId === p.requestId);
      if (entry) {
        entry.failed = true;
        entry.errorText = p.errorText;
      }
      s.inflight.delete(p.requestId);
      break;
    }
    case 'Runtime.consoleAPICalled': {
      pushCapped(s.console, {
        at: Date.now(),
        level: p.type ?? 'log',
        text: (p.args ?? [])
          .map((a: any) => (a.value !== undefined ? String(a.value) : a.description ?? a.type ?? ''))
          .join(' '),
      });
      break;
    }
    case 'Runtime.exceptionThrown': {
      const d = p.exceptionDetails ?? {};
      const description = d.exception?.description ?? d.text ?? 'exception';
      pushCapped(s.console, {
        at: Date.now(),
        level: 'error',
        text: String(description).split('\n')[0],
        url: d.url,
        line: d.lineNumber,
      });
      break;
    }
    case 'Log.entryAdded': {
      const e = p.entry ?? {};
      pushCapped(s.console, {
        at: Date.now(),
        level: e.level ?? 'info',
        text: String(e.text ?? ''),
        url: e.url,
        line: e.lineNumber,
      });
      break;
    }
    case 'Page.javascriptDialogOpening': {
      const dialog: DialogInfo = {
        at: Date.now(),
        type: String(p.type ?? 'alert'),
        message: String(p.message ?? ''),
        defaultPrompt: p.defaultPrompt,
      };
      pushCapped(s.dialogLog, dialog);
      if (dialog.type === 'alert' || dialog.type === 'beforeunload') {
        // An alert only blocks the page: accept it and record that we did.
        void chrome.debugger
          .sendCommand({ tabId }, 'Page.handleJavaScriptDialog', { accept: true })
          .catch(() => undefined);
        return;
      }
      s.dialog = dialog;
      break;
    }
    case 'Page.javascriptDialogClosed': {
      s.dialog = null;
      break;
    }
    default:
      break;
  }
}

/** onDetach records that Chrome dropped the debugger (the tab closed, the
 * user opened DevTools on it). The buffers stay readable. */
export function onDetach(source: chrome.debugger.Debuggee, reason: string): void {
  const tabId = source.tabId;
  if (tabId == null) return;
  const s = state(tabId);
  s.attached = false;
  s.detachReason = reason;
  s.dialog = null;
}

/** installListeners wires the debugger's events once, when the worker starts. */
export function installListeners(): void {
  chrome.debugger.onEvent.addListener(onEvent);
  chrome.debugger.onDetach.addListener(onDetach);
}

/** reapIdleTabs detaches debuggers that have been idle for a minute and drops
 * buffers older than ten: an attached debugger shows Chrome's "started
 * debugging this browser" banner, so it is not kept longer than needed. */
export async function reapIdleTabs(): Promise<void> {
  const now = Date.now();
  for (const [tabId, s] of states) {
    if (s.attached && now - s.lastActivityAt > IDLE_DETACH_MS) {
      await detach(tabId, 'idle');
    }
    if (!s.attached && now - Math.max(s.lastActivityAt, s.lastEventAt) > BUFFER_TTL_MS) {
      states.delete(tabId);
    }
  }
}

/** clearBuffers drops one tab's buffers (a navigation starts them over). */
export function clearBuffers(tabId: number): void {
  const s = state(tabId);
  s.console = [];
  s.network = [];
  s.inflight.clear();
  s.dialog = null;
}
