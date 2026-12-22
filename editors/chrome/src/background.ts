// The service worker: it keeps the native-messaging link to the local
// forebrain process, and runs one tool call at a time per tab.
//
// The port is what keeps this worker alive; the 30s alarm brings it back if
// Chrome put the worker to sleep, and the 1 minute alarm reaps idle tab groups
// and detaches debuggers nobody is using.
import { setAttention, setLinkState } from './badge';
import * as cdp from './cdp';
import { clearHandover, forgetGroupsAfterRestart, groupsOfSession, reapIdle, touchTab } from './groups';
import { APPROVED_HOST_TOOLS, checkApprovedHost, checkPolicy, hostOf, type BrowserSettings } from './policy';
import {
  ERR,
  HOST_NAME,
  PROTOCOL_VERSION,
  ToolError,
  internalTimeoutMs,
  parseLine,
  toWireError,
  type HelloAckFrame,
  type ProtocolFrame,
  type RequestFrame,
  type ResponseFrame,
} from './protocol';
import { tabQueue } from './queue';
import { RefTable } from './refs';
import { actTools } from './tools_act';
import { readTools, type ToolFn } from './tools_read';
import type { ToolCtx } from './pagecall';

const sw = self as unknown as ServiceWorkerGlobalScope & typeof globalThis;

const SETTINGS_KEY = 'forebrainBrowserSettings';
const DEFAULT_SETTINGS: BrowserSettings = { enabled: true, blockedHosts: [], profileLabel: 'default' };

// ------------------------------------------------------------------- settings

function normalizeSettings(raw: unknown): BrowserSettings {
  const value = (raw ?? {}) as Partial<BrowserSettings>;
  const hosts = Array.isArray(value.blockedHosts)
    ? value.blockedHosts.map((h) => String(h ?? '').trim().toLowerCase()).filter(Boolean)
    : [];
  return {
    enabled: value.enabled !== false,
    blockedHosts: hosts,
    profileLabel: String(value.profileLabel ?? '').trim() || 'default',
  };
}

async function loadSettings(): Promise<BrowserSettings> {
  try {
    const stored = await chrome.storage.local.get(SETTINGS_KEY);
    return normalizeSettings(stored[SETTINGS_KEY]);
  } catch {
    return { ...DEFAULT_SETTINGS };
  }
}

// ---------------------------------------------------------------- ref tables

const tables = new Map<number, RefTable>();

function refTable(tabId: number): RefTable {
  let table = tables.get(tabId);
  if (!table) {
    table = new RefTable();
    tables.set(tabId, table);
  }
  return table;
}

function invalidateRefs(tabId: number): void {
  tables.get(tabId)?.invalidate();
}

// --------------------------------------------------------------------- tools

const refs = { table: refTable };
const TOOLS: Record<string, ToolFn> = { ...readTools(refs), ...actTools(refs) };

/** The tools that name their own tab (or need none): they never go through
 * tabOf, so the very first tab_open of a conversation works. */
const TAB_FREE = new Set(['status', 'tabs', 'tab_open', 'clear_site_data', 'done']);

let linkConnected = false;
let harness: HelloAckFrame['harness'] | null = null;

// ------------------------------------------------------------- the port link

let port: chrome.runtime.Port | null = null;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;
let reconnecting = false;

function scheduleReconnect(delayMs: number): void {
  if (reconnectTimer) return;
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    connect();
  }, delayMs);
}

async function extensionHello(): Promise<ProtocolFrame> {
  const settings = await loadSettings();
  return {
    type: 'hello',
    protocol: PROTOCOL_VERSION,
    extension: {
      version: chrome.runtime.getManifest().version,
      chrome: navigator.userAgent,
      profile: settings.profileLabel || 'default',
      id: chrome.runtime.id,
    },
  };
}

const HOST_PING = setInterval(() => {
  if (!port) connect();
}, 20000);
void HOST_PING;

function connect(): void {
  if (port || reconnecting) return;
  let next: chrome.runtime.Port;
  try {
    next = chrome.runtime.connectNative(HOST_NAME);
  } catch {
    setLinkState(false);
    scheduleReconnect(2000);
    return;
  }
  port = next;
  next.onMessage.addListener((message: unknown) => {
    let frame: ProtocolFrame;
    try {
      frame = typeof message === 'string' ? parseLine(message) : (message as ProtocolFrame);
    } catch {
      return;
    }
    void handleFrame(frame, next);
  });
  next.onDisconnect.addListener(() => {
    if (port === next) port = null;
    linkConnected = false;
    harness = null;
    setLinkState(false);
    scheduleReconnect(1500);
  });
  void extensionHello().then((hello) => {
    try {
      next.postMessage(hello);
    } catch {
      // the port died before the hello went out; onDisconnect reconnects
    }
  });
}

/** reconnect drops the port and opens a new one, so the hello carries the new
 * profile label. */
function reconnect(): void {
  const current = port;
  port = null;
  reconnecting = true;
  try {
    current?.disconnect();
  } catch {
    // already gone
  }
  setTimeout(() => {
    reconnecting = false;
    connect();
  }, 300);
}

async function handleFrame(frame: ProtocolFrame, from: chrome.runtime.Port): Promise<void> {
  switch (frame.type) {
    case 'hello_ack': {
      harness = frame.harness;
      linkConnected = true;
      setLinkState(true);
      return;
    }
    case 'ping': {
      try {
        from.postMessage({ type: 'pong' });
      } catch {
        // port gone
      }
      return;
    }
    case 'request': {
      const response = await dispatch(frame);
      try {
        from.postMessage(response);
      } catch {
        // the port is gone: the harness fails the call as not connected
      }
      return;
    }
    default:
      return;
  }
}

// ------------------------------------------------------------------ dispatch

async function dispatch(req: RequestFrame): Promise<ResponseFrame> {
  const id = req.id;
  try {
    const tool = String(req.tool ?? '').trim();
    const impl = TOOLS[tool];
    if (!impl) {
      throw new ToolError(ERR.INVALID_PARAMS, `there is no browser tool called ${JSON.stringify(tool)}`);
    }
    const settings = await loadSettings();
    if (!settings.enabled && tool !== 'status') {
      throw new ToolError(
        ERR.EXT_DISABLED,
        'the Forebrain Browser extension is switched off in its popup',
        'turn it on in the toolbar popup, or ask the user to',
      );
    }
    const args = (req.args ?? {}) as Record<string, any>;
    const timeoutMs = internalTimeoutMs(req.timeoutMs);
    const base = {
      session: String(req.session ?? ''),
      sessionTitle: String(req.sessionTitle ?? ''),
      timeoutMs,
      settings,
      linked: linkConnected,
      version: chrome.runtime.getManifest().version,
    };

    if (TAB_FREE.has(tool)) {
      const ctx: ToolCtx = { ...base, tabId: -1 };
      const result = await withDeadline(runTool(tool, impl, args, ctx, ''), timeoutMs, tool);
      return { type: 'response', id, ok: true, result };
    }

    const tabId = await tabOf(args, base.session);
    const tab = await chrome.tabs.get(tabId).catch(() => null);
    if (!tab) {
      throw new ToolError(ERR.TAB_NOT_FOUND, `there is no tab ${tabId}`, 'call browser tabs to see the open tabs');
    }
    const tabUrl = tab.url ?? '';
    checkPolicy(tabUrl, settings, chrome.runtime.id);
    await touchTab(tabId, { session: base.session, sessionTitle: base.sessionTitle, host: hostOf(tabUrl) });
    const ctx: ToolCtx = { ...base, tabId };
    const result = await withDeadline(
      tabQueue.run(tabId, () => runTool(tool, impl, args, ctx, tabUrl)),
      timeoutMs,
      tool,
    );
    return { type: 'response', id, ok: true, result };
  } catch (err) {
    return { type: 'response', id, ok: false, error: toWireError(err) };
  }
}

/** runTool checks the approval's host against the page, then runs the tool. */
async function runTool(
  tool: string,
  impl: ToolFn,
  args: Record<string, any>,
  ctx: ToolCtx,
  tabUrl: string,
): Promise<Record<string, unknown> & { text: string }> {
  if (!ctx.settings.enabled && tool !== 'status') {
    throw new ToolError(ERR.EXT_DISABLED, 'the Forebrain Browser extension is switched off in its popup');
  }
  if (APPROVED_HOST_TOOLS.has(tool)) checkApprovedHost(tool, args, tabUrl);
  const result = await impl(args, ctx);
  if (typeof result?.text !== 'string') {
    return { ...result, text: String(result?.text ?? '') };
  }
  return result as Record<string, unknown> & { text: string };
}

async function withDeadline<T>(work: Promise<T>, timeoutMs: number, tool: string): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_resolve, reject) => {
    timer = setTimeout(() => {
      reject(
        new ToolError(
          ERR.TIMEOUT,
          `${tool} did not finish within ${timeoutMs}ms`,
          'take a snapshot to see where the page is, or retry with a smaller scope',
        ),
      );
    }, timeoutMs);
  });
  try {
    return await Promise.race([work, timeout]);
  } finally {
    if (timer) clearTimeout(timer);
  }
}

/** tabOf is the tab a call is about: the tabId it named, or the active tab of
 * this conversation's own group. */
async function tabOf(args: Record<string, any>, session: string): Promise<number> {
  if (typeof args.tabId === 'number' && Number.isFinite(args.tabId)) {
    const tab = await chrome.tabs.get(args.tabId).catch(() => null);
    if (!tab) {
      throw new ToolError(ERR.TAB_NOT_FOUND, `there is no tab ${args.tabId}`, 'call browser tabs to see the open tabs');
    }
    return args.tabId;
  }
  const groups = session ? await groupsOfSession(session) : [];
  for (const group of groups) {
    const tabs = await chrome.tabs.query({ groupId: group.groupId }).catch(() => []);
    const active = tabs.find((t) => t.active) ?? tabs[tabs.length - 1];
    if (active?.id != null) return active.id;
  }
  throw new ToolError(
    ERR.TAB_NOT_FOUND,
    'this conversation has no tab open',
    'call browser_act tab_open with a url first',
  );
}

// --------------------------------------------------------------- lifecycle

chrome.runtime.onInstalled.addListener((details) => {
  if (details.reason === 'install') {
    void chrome.tabs.create({ url: chrome.runtime.getURL('howto.html') }).catch(() => undefined);
  }
  ensureAlarms();
  connect();
});

chrome.runtime.onStartup.addListener(() => {
  void forgetGroupsAfterRestart().catch(() => undefined);
  ensureAlarms();
  connect();
});

function ensureAlarms(): void {
  chrome.alarms.create('forebrain-keepalive', { periodInMinutes: 0.5 });
  chrome.alarms.create('forebrain-reaper', { periodInMinutes: 1 });
}

chrome.alarms.onAlarm.addListener((alarm) => {
  if (alarm.name === 'forebrain-keepalive') {
    if (!port) connect();
    return;
  }
  if (alarm.name === 'forebrain-reaper') {
    void reapIdle().catch(() => undefined);
    void cdp.reapIdleTabs().catch(() => undefined);
  }
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  if (sender.id !== chrome.runtime.id) return false;
  const type = (message as { type?: string })?.type;
  if (type === 'forebrain-browser-status') {
    void (async () => {
      const settings = await loadSettings();
      sendResponse({
        linked: linkConnected,
        harness,
        version: chrome.runtime.getManifest().version,
        settings,
      });
    })();
    return true;
  }
  if (type === 'forebrain-browser-reconnect') {
    reconnect();
    sendResponse({ ok: true });
    return false;
  }
  if (type === 'forebrain-browser-open-howto') {
    void openHowto();
    sendResponse({ ok: true });
    return false;
  }
  return false;
});

async function openHowto(): Promise<void> {
  const url = chrome.runtime.getURL('howto.html');
  const [existing] = await chrome.tabs.query({ url }).catch(() => []);
  if (existing?.id) {
    await chrome.tabs.update(existing.id, { active: true }).catch(() => undefined);
    if (existing.windowId != null) await chrome.windows.update(existing.windowId, { focused: true }).catch(() => undefined);
    return;
  }
  await chrome.tabs.create({ url }).catch(() => undefined);
}

// ------------------------------------------------------------ page lifecycle

chrome.tabs.onUpdated.addListener((tabId, changeInfo) => {
  if (changeInfo.url || changeInfo.status === 'loading') {
    invalidateRefs(tabId);
  }
});

chrome.tabs.onRemoved.addListener((tabId) => {
  tables.delete(tabId);
  cdp.forget(tabId);
  void clearHandover(tabId).catch(() => undefined);
});

// ------------------------------------------------------------------- start

cdp.installListeners();
setAttention(false);
setLinkState(false);
ensureAlarms();
connect();

// Keep the worker's own type alive for the bundler: `sw` is the widened self.
void sw;
