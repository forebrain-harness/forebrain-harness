// The read tools (the model's `browser` tool): they look at the page and never
// change it, so they never ask for approval.
import * as cdp from './cdp';
import { authNotice, snapshotLine, tabLine } from './format';
import { isProtectedUrl } from './policy';
import { ERR, ToolError, type ToolResult } from './protocol';
import {
  authWallOf,
  callPage,
  injectPage,
  noticeFor,
  pageStateLine,
  sleep,
  tabStateLine,
  type Candidate,
  type CandidateResult,
  type SnapshotPage,
  type ToolCtx,
} from './pagecall';
import type { RefTable } from './refs';

export type ToolFn = (args: Record<string, any>, ctx: ToolCtx) => Promise<ToolResult>;

/** snapshot refs are per tab; background.ts owns the tables. */
export interface RefTables {
  table(tabId: number): RefTable;
}

/** status reports the link and the unit switch. */
async function status(_args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const lines = [
    `extension: ${ctx.version}`,
    `host link: ${ctx.linked ? 'connected (the harness answered hello)' : 'not connected yet'}`,
    `enabled: ${ctx.settings.enabled}`,
    `blocked hosts: ${ctx.settings.blockedHosts.length ? ctx.settings.blockedHosts.join(', ') : '(none)'}`,
    `profile label: ${ctx.settings.profileLabel || 'default'}`,
  ];
  return { text: lines.join('\n'), enabled: ctx.settings.enabled, version: ctx.version };
}

/** tabs lists every tab of the profile the extension runs in. */
async function tabs(_args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const all = await chrome.tabs.query({});
  const groups = await chrome.tabGroups.query({}).catch(() => []);
  const groupTitles = new Map<number, string>();
  for (const g of groups) groupTitles.set(g.id, g.title ?? '');
  const lines = all.map((tab) =>
    tabLine({
      id: tab.id ?? 0,
      title: tab.title ?? '',
      url: tab.url ?? tab.pendingUrl ?? '',
      active: tab.active,
      groupTitle: groupTitles.get(tab.groupId) || undefined,
      protected: isProtectedUrl(tab.url ?? '', ctx.version ? chrome.runtime.id : ''),
    }),
  );
  return { text: lines.length ? lines.join('\n') : '(no tabs are open)' };
}

/** tab_info answers where a tab is: the harness asks before it decides what
 * the user is being asked about. */
async function tab_info(_args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const tab = await getTab(ctx.tabId);
  let url = tab.url ?? '';
  let title = tab.title ?? '';
  try {
    const page = await liveUrl(ctx.tabId);
    if (page.url) url = page.url;
    if (page.title) title = page.title;
  } catch {
    // a page we cannot script: Chrome's own record is what there is
  }
  const host = hostOfUrl(url);
  return { text: `${title}\n${url}`, url, title, host };
}

async function liveUrl(tabId: number): Promise<{ url: string; title: string }> {
  const tab = await chrome.tabs.get(tabId);
  return { url: tab.url ?? '', title: tab.title ?? '' };
}

/** snapshot lists the page's interactive elements with the refs every action
 * addresses them by. */
function snapshotWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const filter = args.filter === 'all' ? 'all' : 'interactive';
    const maxChars = positive(args.maxChars, 25000);
    await injectPage(ctx.tabId);
    const result = await callPage<CandidateResult>(ctx.tabId, 'candidates', [filter]);
    const table = refs.table(ctx.tabId);
    // Only what the user can actually see (and, in interactive mode, what can
    // be acted on) gets a ref.
    const visible = result.entries.filter((e) => e.visible && (filter === 'all' || isActionable(e)));
    const keyed = visible.filter((e) => e.key);
    const pairs = table.assign(0, keyed.map((e) => e.key));
    await callPage(ctx.tabId, 'assign', [pairs]).catch(() => undefined);
    const refOf = new Map(pairs.map(([ref, key]) => [key, ref]));

    const lines: string[] = [pageStateLine(result.page)];
    let truncated = result.limited;
    let chars = lines[0].length;
    for (const entry of visible) {
      const ref = entry.key ? refOf.get(entry.key) : '';
      let line: string;
      if (entry.role === 'text') line = `  text ${JSON.stringify(entry.name)}`;
      else if (entry.role === 'iframe' && entry.attrs.crossOrigin) {
        line =
          `iframe (cross-origin ${entry.name}) at (${entry.attrs.x},${entry.attrs.y}) ${entry.attrs.width}x${entry.attrs.height}` +
          ' — inner elements are not in the snapshot; use screenshot + click x,y';
      } else if (ref) line = snapshotLine(ref, entry.role, entry.name, entry.attrs);
      else continue;
      if (chars + line.length + 1 > maxChars) {
        truncated = true;
        break;
      }
      lines.push(line);
      chars += line.length + 1;
    }
    if (lines.length === 1) {
      lines.push('(nothing interactive found — the page may still be loading; try wait_for or screenshot)');
    }
    if (truncated) lines.push('(truncated — use locate or read_text for more)');
    const notice = authNotice(await authWallOf(ctx.tabId));
    return { text: lines.join('\n') + (notice ? `\n\n${notice}` : '') };
  };
}

function isActionable(e: Candidate): boolean {
  if (e.role === 'text' || e.role === 'heading') return false;
  return true;
}

/** locate finds elements by text, role, placeholder or name, and hands back
 * the refs to address them with. */
function locateWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const query = String(args.query ?? '').trim();
    if (!query) throw new ToolError(ERR.INVALID_PARAMS, 'locate needs a query (text, role or placeholder)');
    const limit = positive(args.limit, 30);
    await injectPage(ctx.tabId);
    const result = await callPage<{
      count: number;
      text: string;
      hidden: string[];
      page: SnapshotPage;
    }>(ctx.tabId, 'locate', [query, limit]);
    const table = refs.table(ctx.tabId);
    const rows = result.text ? result.text.split('\n') : [];
    const keys: string[] = [];
    for (const row of rows) {
      const [key] = row.split('|');
      if (key) keys.push(key);
    }
    const pairs = table.assign(0, keys);
    await callPage(ctx.tabId, 'assign', [pairs]).catch(() => undefined);
    const refOf = new Map(pairs.map(([ref, key]) => [key, ref]));
    const lines: string[] = [pageStateLine(result.page)];
    for (const row of rows) {
      const [key, role, name, attrs] = row.split('|');
      const ref = refOf.get(key) ?? key;
      const attrText = (attrs ?? '').trim();
      lines.push(`[${ref}] ${role} ${JSON.stringify(name)}${attrText ? ` ${attrText}` : ''}`);
    }
    if (!rows.length) {
      lines.push(`no element matches ${JSON.stringify(query)}`);
      if (result.hidden.length) lines.push(`hidden matches (reveal them first): ${result.hidden.join(', ')}`);
    } else if (result.count > rows.length) {
      lines.push(`(${result.count} matches; showing ${rows.length})`);
    }
    const notice = await noticeFor(ctx.tabId);
    return { text: lines.join('\n') + notice };
  };
}

/** read_text is the page's visible text. */
async function read_text(args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const maxChars = positive(args.maxChars, 30000);
  await injectPage(ctx.tabId);
  if (args.find) {
    const found = await callPage<{ count: number; text: string; page: SnapshotPage }>(ctx.tabId, 'findText', [
      String(args.find),
      positive(args.context, 200),
      20,
    ]);
    const head = pageStateLine(found.page);
    if (!found.count) return { text: `${head}\n\nthe text ${JSON.stringify(args.find)} does not appear on the page` };
    const notice = await noticeFor(ctx.tabId);
    return { text: `${head}\n\n${found.text}` + notice, count: found.count };
  }
  const read = await callPage<{ page: SnapshotPage; text: string; truncated: boolean; frames: string[] }>(
    ctx.tabId,
    'text',
    [maxChars],
  );
  const lines = [pageStateLine(read.page), '', read.text || '(the page has no text)'];
  if (read.truncated) lines.push(`\n(truncated at ${maxChars} characters — pass find to search the whole page)`);
  if (read.frames.length) {
    lines.push(`\n(cross-origin frames are not included: ${read.frames.join(', ')} — screenshot them instead)`);
  }
  const notice = await noticeFor(ctx.tabId);
  return { text: lines.join('\n') + notice };
}

// ---------------------------------------------------------------- screenshots

interface ShotPayload {
  data?: string;
  error?: { message?: string };
}

/** screenshot returns the pixels as a JPEG whose width is in CSS pixels, so a
 * click's x,y can be read straight off it. */
async function screenshot(args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const fullPage = !!args.fullPage;
  const maxWidth = positive(args.maxWidth, 1280);
  const quality = clamp(positive(args.quality, 75), 10, 100);
  await cdp.attach(ctx.tabId);
  const m = await cdp.metrics(ctx.tabId);
  let cssW = fullPage ? m.contentWidth || m.width : m.width;
  let cssH = fullPage ? m.contentHeight || m.height : m.height;
  if (!cssW || !cssH) {
    const page = await callPage<SnapshotPage>(ctx.tabId, 'metrics').catch(() => null);
    cssW = cssW || page?.vw || 0;
    cssH = cssH || (fullPage ? page?.sh : page?.vh) || 0;
  }
  if (!cssW || !cssH) {
    throw new ToolError(ERR.CAPTURE_FAILED, 'the page has no layout yet, so there is nothing to capture', 'call wait_for or retry');
  }
  const params: Record<string, unknown> = { format: 'jpeg', quality, fromSurface: true };
  if (fullPage) {
    params.captureBeyondViewport = true;
    params.clip = { x: 0, y: 0, width: cssW, height: cssH, scale: 1 };
  }
  const shot = await captureWithFallback(ctx.tabId, params);
  if (!shot.data) {
    throw new ToolError(ERR.CAPTURE_FAILED, shot.error?.message ?? 'the screenshot came back empty', 'retry; a hidden or minimized window may need the tab in front');
  }
  const targetCssWidth = Math.min(cssW, maxWidth);
  const scale = targetCssWidth / cssW;
  let data = shot.data;
  let outW = Math.round(cssW);
  let outH = Math.round(cssH);
  try {
    const resized = await resizeJpeg(shot.data, scale, quality);
    if (resized) {
      data = resized.data;
      outW = resized.cssWidth;
      outH = resized.cssHeight;
    }
  } catch {
    // the untouched capture is still a usable screenshot
  }
  return {
    text: `Screenshot ${outW}x${outH} in CSS pixels — x,y on this image can be passed to click directly.`,
    image: { mime: 'image/jpeg', data },
  };
}

/** captureWithFallback takes the screenshot from the background; when a tab
 * that is not in front refuses to paint, it brings the tab forward for the
 * capture and puts the user's own tab back afterwards. */
async function captureWithFallback(tabId: number, params: Record<string, unknown>): Promise<ShotPayload> {
  const pending = cdp.send<ShotPayload>(tabId, 'Page.captureScreenshot', params);
  const timed = await Promise.race([
    pending.then((r) => r).catch((err) => ({ error: { message: (err as Error).message } })),
    sleep(3000).then(() => null),
  ]);
  if (timed) return timed;
  // Not in the background: bring it forward, shoot, put the user's tab back.
  const tab = await chrome.tabs.get(tabId).catch(() => null);
  const [previous] = tab
    ? await chrome.tabs.query({ windowId: tab.windowId, active: true }).catch(() => [])
    : [];
  try {
    if (tab && !tab.active) await chrome.tabs.update(tabId, { active: true }).catch(() => undefined);
    return await cdp.send<ShotPayload>(tabId, 'Page.captureScreenshot', params);
  } finally {
    if (previous?.id && previous.id !== tabId) {
      await chrome.tabs.update(previous.id, { active: true }).catch(() => undefined);
    }
  }
}

/** resizeJpeg scales the capture with an OffscreenCanvas (available in the
 * service worker) and reports the CSS pixel size of what it produced. */
async function resizeJpeg(
  base64: string,
  scale: number,
  quality: number,
): Promise<{ data: string; cssWidth: number; cssHeight: number } | null> {
  const binary = atob(base64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
  const blob = new Blob([bytes], { type: 'image/jpeg' });
  const bitmap = await createImageBitmap(blob);
  const width = Math.max(1, Math.round(bitmap.width * scale));
  const height = Math.max(1, Math.round(bitmap.height * scale));
  const canvas = new OffscreenCanvas(width, height);
  const gfx = canvas.getContext('2d');
  if (!gfx) return null;
  gfx.drawImage(bitmap, 0, 0, width, height);
  bitmap.close();
  const out = await canvas.convertToBlob({ type: 'image/jpeg', quality: quality / 100 });
  const buffer = await out.arrayBuffer();
  return {
    data: toBase64(new Uint8Array(buffer)),
    cssWidth: Math.round(width / scale),
    cssHeight: Math.round(height / scale),
  };
}

function toBase64(bytes: Uint8Array): string {
  let binary = '';
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

// ------------------------------------------------------------------- wait_for

/** wait_for polls until the text, selector or URL shows up (or goes away). */
async function wait_for(args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const timeoutMs = positive(args.timeoutMs, 15000);
  const gone = !!args.gone;
  const text = String(args.text ?? '');
  const selector = String(args.selector ?? '');
  const urlContains = String(args.urlContains ?? '');
  if (!text && !selector && !urlContains) {
    throw new ToolError(ERR.INVALID_PARAMS, 'wait_for needs text, selector or urlContains');
  }
  const deadline = Date.now() + timeoutMs;
  let lastError = '';
  while (Date.now() < deadline) {
    try {
      if (urlContains) {
        const tab = await chrome.tabs.get(ctx.tabId);
        const url = tab.url ?? '';
        if (gone ? !url.includes(urlContains) : url.includes(urlContains)) {
          return { text: `URL ${gone ? 'left' : 'reached'} ${JSON.stringify(urlContains)}.\n${await tabStateLine(ctx.tabId)}` };
        }
      }
      if (text || selector) {
        await injectPage(ctx.tabId);
        const res = await callPage<{ found: boolean }>(ctx.tabId, 'check', [{ text, selector, gone }]);
        if (res.found) {
          const what = selector ? `selector ${JSON.stringify(selector)}` : `text ${JSON.stringify(text)}`;
          return { text: `${what} ${gone ? 'is gone' : 'is there'}.\n${await tabStateLine(ctx.tabId)}` };
        }
      }
    } catch (err) {
      lastError = (err as Error).message;
    }
    await sleep(250);
  }
  const what = [text && `text ${JSON.stringify(text)}`, selector && `selector ${JSON.stringify(selector)}`, urlContains && `url containing ${JSON.stringify(urlContains)}`]
    .filter(Boolean)
    .join(' / ');
  throw new ToolError(
    ERR.TIMEOUT,
    `waited ${timeoutMs}ms and ${what} ${gone ? 'is still there' : 'did not appear'}${lastError ? ` (last error: ${lastError})` : ''}\n${await tabStateLine(ctx.tabId)}`,
    'take a snapshot to see what the page shows now',
  );
}

// ------------------------------------------------------------------ debugging

/** console_logs reads the console buffer cdp.ts keeps while attached. */
async function console_logs(args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const s = cdp.state(ctx.tabId);
  const limit = positive(args.limit, 50);
  let re: RegExp | null = null;
  if (args.regex) {
    try {
      re = new RegExp(String(args.regex), 'i');
    } catch (err) {
      throw new ToolError(ERR.INVALID_PARAMS, `regex ${JSON.stringify(args.regex)} is not valid: ${(err as Error).message}`);
    }
  }
  const errorsOnly = !!args.errorsOnly;
  const entries = s.console.filter((e) => {
    if (errorsOnly && !/error|assert|exception/i.test(e.level)) return false;
    if (re && !re.test(e.text)) return false;
    return true;
  });
  const shown = entries.slice(-limit);
  const head = [
    `console (${entries.length} of ${s.console.length} buffered, showing ${shown.length}; attached=${s.attached})`,
    await tabStateLine(ctx.tabId),
  ].join('\n');
  if (!shown.length) return { text: `${head}\n\n(no console messages match — the buffer fills while the debugger is attached)` };
  const lines = shown.map((e) => `[${e.level}] ${e.text}${e.url ? ` (${e.url}${e.line != null ? `:${e.line}` : ''})` : ''}`);
  return { text: `${head}\n\n${lines.join('\n')}` };
}

/** network_log reads the request buffer cdp.ts keeps while attached. */
async function network_log(args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const s = cdp.state(ctx.tabId);
  const limit = positive(args.limit, 50);
  const urlContains = String(args.urlContains ?? '').toLowerCase();
  const failedOnly = !!args.failedOnly;
  const entries = s.network.filter((e) => {
    if (urlContains && !e.url.toLowerCase().includes(urlContains)) return false;
    if (failedOnly && !(e.failed || (e.status ?? 0) >= 400)) return false;
    return true;
  });
  const shown = entries.slice(-limit);
  const head = [
    `network (${entries.length} of ${s.network.length} buffered, showing ${shown.length}, ${s.inflight.size} in flight; attached=${s.attached})`,
    await tabStateLine(ctx.tabId),
  ].join('\n');
  if (!shown.length) return { text: `${head}\n\n(no requests match — the buffer fills while the debugger is attached)` };
  const lines = shown.map((e) => {
    const status = e.failed ? `FAILED ${e.errorText ?? ''}`.trim() : String(e.status ?? '…');
    return `${status} ${e.method} ${e.url}${e.type ? ` (${e.type})` : ''}`;
  });
  return { text: `${head}\n\n${lines.join('\n')}` };
}

/** page_health is the debugging summary: what is loading, what broke, whether
 * a dialog is open, whether the debugger is attached, whether a login wall is
 * showing. */
async function page_health(_args: Record<string, any>, ctx: ToolCtx): Promise<ToolResult> {
  const s = cdp.state(ctx.tabId);
  const errors = s.console.filter((e) => /error|assert|exception/i.test(e.level)).length;
  const failed = s.network.filter((e) => e.failed || (e.status ?? 0) >= 400).length;
  const wall = await authWallOf(ctx.tabId);
  const lines = [
    await tabStateLine(ctx.tabId),
    `debugger: ${s.attached ? 'attached' : `not attached${s.detachReason ? ` (${s.detachReason})` : ''}`}`,
    `console: ${s.console.length} messages, ${errors} errors`,
    `network: ${s.network.length} requests, ${failed} failed, ${s.inflight.size} in flight`,
    `js dialog: ${s.dialog ? `${s.dialog.type}: ${JSON.stringify(s.dialog.message)}` : 'none'}${s.dialogLog.length ? ` (${s.dialogLog.length} shown so far)` : ''}`,
    `login wall: ${wall ? `${wall.kind} (${wall.signal})` : 'none detected'}`,
  ];
  const notice = authNotice(wall);
  return { text: lines.join('\n') + (notice ? `\n\n${notice}` : '') };
}

// --------------------------------------------------------------------- shared

async function getTab(tabId: number): Promise<chrome.tabs.Tab> {
  try {
    return await chrome.tabs.get(tabId);
  } catch {
    throw new ToolError(ERR.TAB_NOT_FOUND, `there is no tab ${tabId}`, 'call browser tabs to see the open tabs');
  }
}

function positive(value: unknown, fallback: number): number {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? Math.floor(n) : fallback;
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value));
}

function hostOfUrl(raw: string): string {
  try {
    const withScheme = /^[a-z][a-z0-9+.-]*:/i.test(raw) ? raw : `https://${raw}`;
    return new URL(withScheme).hostname.toLowerCase();
  } catch {
    return '';
  }
}

/** READ_TOOLS is the read catalog, by the tool name on the wire. */
export function readTools(refs: RefTables): Record<string, ToolFn> {
  return {
    status,
    tabs,
    tab_info,
    snapshot: snapshotWith(refs),
    locate: locateWith(refs),
    read_text,
    screenshot,
    wait_for,
    console_logs,
    network_log,
    page_health,
  };
}
