// The page-changing tools (the model's `browser_act` and `browser_evaluate`):
// they act in the user's signed-in browser through CDP's trusted input, keep
// the conversation's tab group tidy, and hand the browser back to the user when
// a login or a captcha is in the way.
import { setAttention } from './badge';
import * as cdp from './cdp';
import { authNotice, handoverText } from './format';
import {
  adoptTab,
  clearHandover,
  clearHandoversOf,
  createTab,
  describeDownloads,
  finishGroup,
  groupOfTab,
  groupsOfSession,
  markHandover,
  resolveGroup,
  watchNewTabs,
} from './groups';
import * as input from './input';
import { isProtectedUrl } from './policy';
import { ERR, ToolError } from './protocol';
import {
  attachFor,
  authWallOf,
  callPage,
  injectPage,
  noticeFor,
  sleep,
  tabStateLine,
  type SnapshotPage,
  type ToolCtx,
} from './pagecall';
import type { RefTables, ToolFn } from './tools_read';

interface Center {
  x: number;
  y: number;
  w: number;
  h: number;
  ok: boolean;
  hit: string | null;
  label: string;
}

interface FieldInfo {
  kind: string;
  label: string;
  masked?: boolean;
  checked?: boolean;
}

const NAV_KEYWORDS = new Set(['', 'back', 'forward', 'reload']);

/** normalizeUrl turns what the model wrote into a URL Chrome will navigate to. */
export function normalizeUrl(raw: string): string {
  const value = String(raw ?? '').trim();
  if (!value) return '';
  if (/^[a-z][a-z0-9+.-]*:/i.test(value)) return value;
  return `https://${value}`;
}

/** attachQuietly attaches the debugger when it can; false when the page will
 * not let it (a browser page, another extension's page, DevTools). */
async function attachQuietly(tabId: number): Promise<boolean> {
  try {
    await cdp.attach(tabId);
    return true;
  } catch {
    return false;
  }
}

/** waitForLoad waits for a tab Chrome is navigating without the debugger. */
async function waitForLoad(tabId: number, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const tab = await chrome.tabs.get(tabId).catch(() => null);
    if (tab && tab.status === 'complete') return;
    await sleep(200);
  }
}

/** navigateTo sends one tab to a URL: CDP when the debugger attaches (so the
 * background tab loads and settles without stealing focus), Chrome's own
 * tabs.update otherwise. The target URL itself is policy-checked first. */
async function navigateTo(tabId: number, url: string, timeoutMs: number): Promise<string> {
  const target = normalizeUrl(url);
  if (!target) throw new ToolError(ERR.INVALID_PARAMS, 'navigate needs a url');
  if (isProtectedUrl(target, chrome.runtime.id)) {
    throw new ToolError(
      ERR.PROTECTED_PAGE,
      `the extension will not navigate to ${target}`,
      'use a normal http(s) page',
    );
  }
  if (await attachQuietly(tabId)) {
    try {
      await cdp.send(tabId, 'Page.navigate', { url: target });
    } catch {
      await chrome.tabs.update(tabId, { url: target });
    }
    await cdp.settle(tabId, { timeoutMs });
    return tabStateLine(tabId);
  }
  await chrome.tabs.update(tabId, { url: target });
  await waitForLoad(tabId, timeoutMs);
  return tabStateLine(tabId);
}

/** tab_open opens a tab in this conversation's group and navigates it. */
function tabOpenWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const url = normalizeUrl(String(args.url ?? ''));
    if (!url) throw new ToolError(ERR.INVALID_PARAMS, 'tab_open needs a url');
    if (isProtectedUrl(url, chrome.runtime.id)) {
      throw new ToolError(ERR.PROTECTED_PAGE, `the extension will not open ${url}`, 'use a normal http(s) page');
    }
    const group = await resolveGroup({ session: ctx.session, title: String(args.title ?? '') });
    if (!group) throw new ToolError(ERR.INTERNAL, 'the extension could not open a tab group');
    const tab = await createTab(group, { session: ctx.session });
    const tabId = tab.id as number;
    const state = await navigateTo(tabId, url, ctx.timeoutMs);
    const notice = await noticeFor(tabId);
    return {
      text: `Opened tab ${tabId} in the group ${JSON.stringify(group.meta.title)}.\n${state}${notice}`,
      tabId,
    };
  };
}

/** tab_activate brings a tab to the front (the handover's own gesture too). */
function tabActivateWith(_refs: RefTables): ToolFn {
  return async (_args, ctx) => {
    const tabId = ctx.tabId;
    const tab = await chrome.tabs.get(tabId);
    await chrome.tabs.update(tabId, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true }).catch(() => undefined);
    return { text: `Activated tab ${tabId} (${tab.url ?? ''}).\n${await tabStateLine(tabId)}` };
  };
}

/** tab_close closes a tab of this conversation's own group. */
function tabCloseWith(_refs: RefTables): ToolFn {
  return async (_args, ctx) => {
    const tabId = ctx.tabId;
    const owner = await groupOfTab(tabId);
    if (!owner || owner.meta.session !== ctx.session) {
      throw new ToolError(
        ERR.INVALID_PARAMS,
        `tab ${tabId} is not in this conversation's tab group, so the extension will not close it`,
        'call browser tabs to see the tab ids; only tabs this conversation opened (or adopted) may be closed',
      );
    }
    await chrome.tabs.remove(tabId);
    await clearHandover(tabId);
    return { text: `Closed tab ${tabId}.`, closed: 1 };
  };
}

/** tab_adopt moves one of the user's tabs into this conversation's group. */
function tabAdoptWith(_refs: RefTables): ToolFn {
  return async (_args, ctx) => {
    const group = await resolveGroup({ session: ctx.session });
    if (!group) throw new ToolError(ERR.INTERNAL, 'the extension could not open a tab group');
    try {
      const tab = await adoptTab(ctx.tabId, group, { session: ctx.session });
      return { text: `Adopted tab ${tab.id} into the group ${JSON.stringify(group.meta.title)}.\n${await tabStateLine(ctx.tabId)}` };
    } catch (err) {
      throw new ToolError(ERR.INVALID_PARAMS, (err as Error).message);
    }
  };
}

/** navigate sends the tab to a URL, or back / forward / reload. */
function navigateWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const raw = String(args.url ?? '').trim();
    const keyword = raw.toLowerCase();
    if (!NAV_KEYWORDS.has(keyword)) {
      const state = await navigateTo(ctx.tabId, raw, ctx.timeoutMs);
      const notice = await noticeFor(ctx.tabId);
      return { text: `Navigated → ${normalizeUrl(raw)}\n${state}${notice}` };
    }
    if (keyword === '') throw new ToolError(ERR.INVALID_PARAMS, 'navigate needs a url (or back, forward, reload)');
    if (!(await attachQuietly(ctx.tabId))) {
      throw new ToolError(
        ERR.DEBUGGER_UNAVAILABLE,
        `the debugger cannot attach to tab ${ctx.tabId}, so ${keyword} cannot be driven`,
        'navigate to a url instead',
      );
    }
    if (keyword === 'reload') {
      await cdp.send(ctx.tabId, 'Page.reload');
    } else {
      const history = await cdp.send<{ currentIndex: number; entries: Array<{ id: number; url: string }> }>(
        ctx.tabId,
        'Page.getNavigationHistory',
      );
      const index = keyword === 'back' ? history.currentIndex - 1 : history.currentIndex + 1;
      if (index < 0 || index >= history.entries.length) {
        throw new ToolError(ERR.NO_HISTORY, `there is no ${keyword} history entry to go to`, 'navigate to a url instead');
      }
      await cdp.send(ctx.tabId, 'Page.navigateToHistoryEntry', { entryId: history.entries[index].id });
    }
    await cdp.settle(ctx.tabId, { timeoutMs: ctx.timeoutMs });
    const notice = await noticeFor(ctx.tabId);
    return { text: `${keyword === 'reload' ? 'Reloaded' : keyword === 'back' ? 'Went back' : 'Went forward'}.\n${await tabStateLine(ctx.tabId)}${notice}` };
  };
}

/** click clicks an element (by ref) or a point (x,y from a screenshot) with
 * trusted input. */
function clickWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    let x = typeof args.x === 'number' ? args.x : NaN;
    let y = typeof args.y === 'number' ? args.y : NaN;
    let label = '';
    let domClicked = false;
    if (args.ref) {
      refs.table(tabId).resolve(String(args.ref));
      await attachFor(tabId);
      await injectPage(tabId);
      let center = await callPage<Center>(tabId, 'center', [String(args.ref)]);
      if (!center.ok) {
        center = await callPage<Center>(tabId, 'reveal', [String(args.ref)]);
      }
      if (!center.ok) {
        if (args.force) {
          await callPage(tabId, 'jsClick', [String(args.ref)]);
          domClicked = true;
          label = center.label;
        } else {
          throw new ToolError(
            ERR.ELEMENT_NOT_FOUND,
            `the element ${center.label} is covered by ${center.hit ?? 'something else'}`,
            'pass force: true to click it through the DOM, or take a new snapshot and pick another element',
          );
        }
      } else {
        x = center.x;
        y = center.y;
        label = center.label;
      }
    } else if (!Number.isFinite(x) || !Number.isFinite(y)) {
      throw new ToolError(ERR.INVALID_PARAMS, 'click needs a ref from a snapshot, or both x and y');
    } else {
      label = `(${x}, ${y})`;
    }
    const before = await chrome.tabs.get(tabId).catch(() => null);
    if (!domClicked) {
      await attachFor(tabId);
      await input.clickAt(tabId, x, y, {
        button: String(args.button ?? 'left'),
        clickCount: args.double ? 2 : 1,
      });
    }
    const adopted = await watchNewTabs(tabId, ctx.session, { windowMs: 700 });
    const tab = await chrome.tabs.get(tabId).catch(() => null);
    const downloads = tab?.url ? await describeDownloads(tab.url) : [];
    const after = await chrome.tabs.get(tabId).catch(() => null);
    const lines = [`Clicked ${label}${domClicked ? ' (through the DOM: force)' : ''}.`];
    // A link that took the tab somewhere says so: the model has to know the
    // page it was reading is gone.
    if (after?.url && before?.url && after.url !== before.url) lines.push(`Navigated → ${after.url}`);
    if (adopted.length) lines.push(`The click opened tab(s) ${adopted.join(', ')} — they are in this conversation's group.`);
    if (downloads.length) lines.push(`A download started: ${downloads.join(', ')}.`);
    lines.push(await tabStateLine(tabId));
    const notice = await noticeFor(tabId);
    return { text: lines.join('\n') + notice };
  };
}

/** hover moves the pointer over the element. */
function hoverWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    let x = typeof args.x === 'number' ? args.x : NaN;
    let y = typeof args.y === 'number' ? args.y : NaN;
    let label = `(${x}, ${y})`;
    if (args.ref) {
      refs.table(tabId).resolve(String(args.ref));
      await attachFor(tabId);
      await injectPage(tabId);
      const center = await callPage<Center>(tabId, 'center', [String(args.ref)]);
      x = center.x;
      y = center.y;
      label = center.label;
    } else if (!Number.isFinite(x) || !Number.isFinite(y)) {
      throw new ToolError(ERR.INVALID_PARAMS, 'hover needs a ref from a snapshot, or both x and y');
    }
    await attachFor(tabId);
    await input.moveTo(tabId, x, y);
    return { text: `Moved the pointer to ${label}.\n${await tabStateLine(tabId)}` };
  };
}

/** focusField clicks the field for real (so the page sees a real focus) and
 * returns where it is. */
async function focusField(tabId: number, ref: string): Promise<FieldInfo> {
  await attachFor(tabId);
  await injectPage(tabId);
  const center = await callPage<Center>(tabId, 'center', [ref]);
  if (!center.ok) {
    throw new ToolError(
      ERR.ELEMENT_NOT_FOUND,
      `the field ${center.label} is covered by ${center.hit ?? 'something else'}`,
      'take a new snapshot; scroll it into view or use fill_form on a field that is reachable',
    );
  }
  await input.clickAt(tabId, center.x, center.y, { button: 'left', clickCount: 1 });
  return callPage<FieldInfo>(tabId, 'fieldInfo', [ref]);
}

/** type types text into a field, then reads the value back. */
function typeWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    const ref = String(args.ref ?? '').trim();
    if (!ref) throw new ToolError(ERR.INVALID_PARAMS, 'type needs the ref of the field to type into');
    refs.table(tabId).resolve(ref);
    const info = await focusField(tabId, ref);
    if (info.kind === 'select' || info.kind === 'toggle' || info.kind === 'file') {
      throw new ToolError(
        ERR.INVALID_PARAMS,
        `the element ${JSON.stringify(info.label)} is a ${info.kind}, not a text field`,
        info.kind === 'file' ? 'use upload' : info.kind === 'select' ? 'use fill_form' : 'use click',
      );
    }
    if (args.clear) await input.pressKeys(tabId, 'cmd+a Backspace');
    await input.insertText(tabId, String(args.text ?? ''));
    if (args.submit) await input.pressKeys(tabId, 'Enter');
    const lines: string[] = [];
    if (info.masked) {
      lines.push(`Typed ${String(args.text ?? '').length} characters into ${JSON.stringify(info.label)} (masked field: the value is not shown).`);
    } else {
      const value = await callPage<string | boolean>(tabId, 'valueOf', [ref]);
      lines.push(`Typed into ${JSON.stringify(info.label)} — value=${JSON.stringify(value)}.`);
    }
    lines.push(await tabStateLine(tabId));
    const notice = await noticeFor(tabId);
    return { text: lines.join('\n') + notice };
  };
}

/** fill_form fills several fields, checking each one after it blurs. */
function fillFormWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    const fields = Array.isArray(args.fields) ? (args.fields as Array<{ ref: string; value: string }>) : [];
    if (!fields.length) throw new ToolError(ERR.INVALID_PARAMS, 'fill_form needs at least one field');
    const lines: string[] = [];
    for (const field of fields) {
      const ref = String(field.ref ?? '').trim();
      const want = String(field.value ?? '');
      try {
        refs.table(tabId).resolve(ref);
        const info = await focusField(tabId, ref);
        if (info.kind === 'select') {
          const out = await callPage<string>(tabId, 'selectOption', [ref, want]);
          lines.push(`✓ ${ref} ${JSON.stringify(info.label)} ${out}`);
          continue;
        }
        if (info.kind === 'toggle') {
          const before = await callPage<boolean>(tabId, 'valueOf', [ref]);
          const target = /^(true|1|yes|on|checked)$/i.test(want);
          if (before !== target) await callPage(tabId, 'jsClick', [ref]);
          const after = await callPage<boolean>(tabId, 'valueOf', [ref]);
          lines.push(`${after === target ? '✓' : '✗'} ${ref} ${JSON.stringify(info.label)} ${after ? 'checked' : 'unchecked'}`);
          continue;
        }
        if (info.kind === 'file' || info.kind === 'other') {
          lines.push(`✗ ${ref} ${JSON.stringify(info.label)} is a ${info.kind}: ${info.kind === 'file' ? 'use upload' : 'cannot be filled'}`);
          continue;
        }
        if (!info.masked) await input.pressKeys(tabId, 'cmd+a Backspace');
        await input.insertText(tabId, want);
        await callPage(tabId, 'blurActive', []);
        if (info.masked) {
          lines.push(`✓ ${ref} ${JSON.stringify(info.label)} (masked field: value not shown)`);
        } else {
          const got = String(await callPage<string | boolean>(tabId, 'valueOf', [ref]) ?? '');
          const ok = got.trim() === want.trim();
          lines.push(`${ok ? '✓' : '✗'} ${ref} ${JSON.stringify(info.label)} value=${JSON.stringify(got)}${ok ? '' : ` (wanted ${JSON.stringify(want)})`}`);
        }
      } catch (err) {
        lines.push(`✗ ${ref} ${(err as Error).message}`);
      }
    }
    lines.push(await tabStateLine(tabId));
    const notice = await noticeFor(tabId);
    return { text: lines.join('\n') + notice };
  };
}

/** press_key sends key combos through CDP. */
function pressKeyWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const keys = String(args.keys ?? '').trim();
    if (!keys) throw new ToolError(ERR.INVALID_PARAMS, 'press_key needs keys, e.g. "Enter" or "cmd+a Backspace"');
    await attachFor(ctx.tabId);
    try {
      await input.pressKeys(ctx.tabId, keys);
    } catch (err) {
      throw new ToolError(ERR.INVALID_PARAMS, (err as Error).message);
    }
    return { text: `Pressed ${keys}.\n${await tabStateLine(ctx.tabId)}` };
  };
}

/** scroll either brings an element to the middle or wheels the viewport. */
function scrollWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    const info = await (async () => {
      await attachFor(tabId);
      await injectPage(tabId);
      if (args.ref) {
        refs.table(tabId).resolve(String(args.ref));
        return callPage<{ scrollY: number; scrollHeight: number; viewportHeight: number }>(tabId, 'scrollRef', [String(args.ref)]);
      }
      const steps = Math.max(1, Number(args.amount) > 0 ? Math.floor(Number(args.amount)) : 5);
      const pixels = steps * 100;
      const direction = String(args.direction ?? 'down').toLowerCase();
      const [dx, dy] = direction === 'up' ? [0, -pixels] : direction === 'left' ? [-pixels, 0] : direction === 'right' ? [pixels, 0] : [0, pixels];
      const page = await callPage<SnapshotPage>(tabId, 'metrics');
      await input.wheel(tabId, Math.round(page.vw / 2), Math.round(page.vh / 2), dx, dy);
      await sleep(150);
      return callPage<{ scrollY: number; scrollHeight: number; viewportHeight: number }>(tabId, 'scrollInfo');
    })();
    return {
      text: `scrollY ${info.scrollY} of ${info.scrollHeight} (viewport ${info.viewportHeight}).\n${await tabStateLine(tabId)}`,
    };
  };
}

/** upload attaches files to a file input. */
function uploadWith(refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    const ref = String(args.ref ?? '').trim();
    const paths = Array.isArray(args.paths) ? (args.paths as string[]).map(String) : [];
    if (!ref || !paths.length) throw new ToolError(ERR.INVALID_PARAMS, 'upload needs the ref of a file input and the paths to attach');
    refs.table(tabId).resolve(ref);
    await attachFor(tabId);
    await injectPage(tabId);
    const selector = await callPage<string>(tabId, 'selector', [ref]);
    const doc = await cdp.send<{ root: { nodeId: number } }>(tabId, 'DOM.getDocument', { depth: 1 });
    const found = await cdp.send<{ nodeId: number }>(tabId, 'DOM.querySelector', {
      nodeId: doc.root.nodeId,
      selector,
    });
    if (!found.nodeId) {
      throw new ToolError(ERR.ELEMENT_NOT_FOUND, `the file input ${ref} is no longer on the page`, 'take a new snapshot');
    }
    const node = await cdp.send<{ node: { backendNodeId: number } }>(tabId, 'DOM.describeNode', { nodeId: found.nodeId });
    await cdp.send(tabId, 'DOM.setFileInputFiles', { files: paths, backendNodeId: node.node.backendNodeId });
    return { text: `Attached ${paths.length} file(s) to ${ref}.\n${await tabStateLine(tabId)}` };
  };
}

/** dialog answers the page's JS confirm/prompt. */
function dialogWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const s = cdp.state(ctx.tabId);
    if (!s.dialog) return { text: 'No JS dialog is open.' };
    const dialog = s.dialog;
    const accept = args.accept !== false;
    await cdp.send(ctx.tabId, 'Page.handleJavaScriptDialog', {
      accept,
      promptText: typeof args.text === 'string' ? args.text : undefined,
    });
    s.dialog = null;
    return {
      text: `${accept ? 'Accepted' : 'Dismissed'} the ${dialog.type}: ${JSON.stringify(dialog.message)}.\n${await tabStateLine(ctx.tabId)}`,
    };
  };
}

/** handover brings the tab in front of the user for a login, a captcha or a
 * payment, marks the badge and waits (up to 170s) for them to finish. */
function handoverWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const tabId = ctx.tabId;
    const tab = await chrome.tabs.get(tabId);
    const kind = String(args.kind ?? 'login');
    const reason = String(args.reason ?? '').trim();
    const waitSec = Math.min(170, Math.max(0, Number(args.waitSec) > 0 ? Math.floor(Number(args.waitSec)) : 0));
    const urlBefore = tab.url ?? '';
    await chrome.tabs.update(tabId, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true }).catch(() => undefined);
    await markHandover(tabId, ctx.session);
    setAttention(true);
    try {
      await chrome.notifications.create(`forebrain-handover-${tabId}`, {
        type: 'basic',
        iconUrl: chrome.runtime.getURL('icons/icon128.png'),
        title: 'Forebrain Browser',
        message: reason || 'The agent needs you to sign in or verify in the browser tab that just came to the front.',
        priority: 2,
      });
    } catch {
      // notifications are best-effort
    }
    let resolved: 'wall-gone' | 'url-changed' | 'still-blocked' | undefined;
    const started = Date.now();
    if (waitSec > 0) {
      const deadline = started + waitSec * 1000;
      while (Date.now() < deadline) {
        await sleep(1000);
        const now = await chrome.tabs.get(tabId).catch(() => null);
        if (!now) {
          resolved = 'url-changed';
          break;
        }
        if ((now.url ?? '') !== urlBefore) {
          resolved = 'url-changed';
          break;
        }
        const wall = await authWallOf(tabId);
        if (!wall) {
          resolved = 'wall-gone';
          break;
        }
      }
      if (!resolved) resolved = 'still-blocked';
    }
    if (resolved === 'wall-gone' || resolved === 'url-changed') {
      setAttention(false);
      await clearHandover(tabId);
    }
    const current = await chrome.tabs.get(tabId).catch(() => null);
    const waited = Math.round((Date.now() - started) / 1000);
    return {
      text: handoverText({
        tabId,
        url: current?.url ?? urlBefore,
        kind,
        reason: reason || undefined,
        waitedSeconds: waitSec > 0 ? waited : 0,
        resolved,
      }),
    };
  };
}

/** done closes the conversation's tab group (or keeps it for the user). */
function doneWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const keep = !!args.keep;
    const groups = await groupsOfSession(ctx.session);
    if (!groups.length) {
      await clearHandoversOf(ctx.session);
      setAttention(false);
      return { text: 'This conversation has no tab group open.', closed: 0 };
    }
    let closed = 0;
    let kept = 0;
    const titles: string[] = [];
    for (const { groupId } of groups) {
      try {
        const result = await finishGroup(groupId, { keep, session: ctx.session });
        closed += result.closed;
        kept += result.kept;
        titles.push(result.title);
      } catch (err) {
        titles.push(`(${(err as Error).message})`);
      }
    }
    await clearHandoversOf(ctx.session);
    setAttention(false);
    const text = keep
      ? `Kept ${kept} tab(s) for the user in ${titles.join(', ')} (collapsed, marked ✓).`
      : `Closed ${closed} tab(s) in ${groups.length} group(s): ${titles.join(', ')}.`;
    return { text, closed, kept };
  };
}

/** Public suffixes clear_site_data refuses: logging a whole registry out is
 * never what the model meant. */
const PUBLIC_SUFFIXES = new Set([
  'com', 'net', 'org', 'gov', 'edu', 'io', 'co', 'cn', 'uk', 'de', 'jp', 'fr', 'ru', 'au', 'us', 'ca',
  'co.uk', 'com.cn', 'net.cn', 'org.cn', 'gov.cn', 'co.jp', 'com.au', 'com.br', 'co.kr', 'com.hk',
  'github.io', 'appspot.com', 'vercel.app', 'netlify.app', 'pages.dev', 'workers.dev',
]);

function assertSiteDomain(domain: string): string {
  const d = domain.trim().toLowerCase().replace(/^\.+/, '');
  if (!d || !/^[a-z0-9.-]+$/.test(d) || !d.includes('.')) {
    throw new ToolError(ERR.INVALID_PARAMS, `clear_site_data needs a site domain like example.com (got ${JSON.stringify(domain)})`);
  }
  if (PUBLIC_SUFFIXES.has(d)) {
    throw new ToolError(
      ERR.INVALID_PARAMS,
      `refusing to clear cookies for the public suffix ${JSON.stringify(d)}`,
      'name the site itself, e.g. example.com',
    );
  }
  return d;
}

/** clear_site_data logs the user out of one site: its cookies and its storage. */
function clearSiteDataWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const domain = assertSiteDomain(String(args.domain ?? ''));
    const tabId = await pickAnyTab(ctx);
    await attachFor(tabId);
    const cookies = await cdp.send<{ cookies: Array<{ name: string; domain: string; path: string }> }>(
      tabId,
      'Network.getAllCookies',
    );
    const doomed = (cookies.cookies ?? []).filter((c) => c.domain.replace(/^\./, '').toLowerCase() === domain || c.domain.replace(/^\./, '').toLowerCase().endsWith(`.${domain}`));
    for (const cookie of doomed) {
      await cdp.send(tabId, 'Network.deleteCookies', {
        name: cookie.name,
        domain: cookie.domain,
        path: cookie.path,
      }).catch(() => undefined);
    }
    const origins = [`https://${domain}`, `http://${domain}`];
    for (const origin of origins) {
      await cdp.send(tabId, 'Storage.clearDataForOrigin', { origin, storageTypes: 'all' }).catch(() => undefined);
    }
    return {
      text: `Cleared ${doomed.length} cookie(s) and the storage of ${domain} (https + http).`,
      cookies: doomed.length,
    };
  };
}

async function pickAnyTab(ctx: ToolCtx): Promise<number> {
  if (ctx.tabId > 0) {
    const ok = await chrome.tabs.get(ctx.tabId).catch(() => null);
    if (ok) return ctx.tabId;
  }
  const groups = await groupsOfSession(ctx.session);
  for (const group of groups) {
    const tabs = await chrome.tabs.query({ groupId: group.groupId }).catch(() => []);
    if (tabs[0]?.id) return tabs[0].id;
  }
  const [active] = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
  if (active?.id) return active.id;
  const [any] = await chrome.tabs.query({});
  if (any?.id) return any.id;
  throw new ToolError(ERR.TAB_NOT_FOUND, 'there is no tab to drive the network domain from', 'open a tab first');
}

/** evaluate runs one JavaScript expression in the page. The approval for it is
 * always asked on the harness side; the extension checks the host and the
 * evaluate switch. */
function evaluateWith(_refs: RefTables): ToolFn {
  return async (args, ctx) => {
    const expression = String(args.expression ?? '').trim();
    if (!expression) throw new ToolError(ERR.INVALID_PARAMS, 'evaluate needs an expression');
    const maxChars = Math.min(60000, Math.max(1, Number(args.maxChars) > 0 ? Math.floor(Number(args.maxChars)) : 20000));
    const offset = Math.max(0, Number(args.offset) > 0 ? Math.floor(Number(args.offset)) : 0);
    await attachFor(ctx.tabId);
    const result = await cdp.send<{
      result?: { value?: unknown; description?: string; type?: string };
      exceptionDetails?: { exception?: { description?: string }; text?: string };
    }>(ctx.tabId, 'Runtime.evaluate', {
      expression,
      returnByValue: true,
      awaitPromise: true,
      userGesture: true,
    });
    if (result.exceptionDetails) {
      const detail = result.exceptionDetails.exception?.description ?? result.exceptionDetails.text ?? 'exception';
      throw new ToolError(ERR.INTERNAL, `the expression threw: ${String(detail).split('\n')[0]}`);
    }
    const raw = result.result?.value;
    let text: string;
    if (typeof raw === 'string') text = raw;
    else if (raw === undefined) text = String(result.result?.description ?? 'undefined');
    else text = JSON.stringify(raw, null, 2) ?? String(raw);
    const total = text.length;
    let pageText = text.slice(offset, offset + maxChars);
    if (offset + maxChars < total) {
      pageText += `\n… (${total - offset - maxChars} more characters; continue with offset=${offset + maxChars})`;
    }
    const notice = authWallOf(ctx.tabId).then(authNotice);
    return { text: `${pageText}\n\n${await tabStateLine(ctx.tabId)}${await notice}` };
  };
}

/** ACT_TOOLS is the page-changing catalog, by the tool name on the wire. */
export function actTools(refs: RefTables): Record<string, ToolFn> {
  return {
    tab_open: tabOpenWith(refs),
    tab_activate: tabActivateWith(refs),
    tab_close: tabCloseWith(refs),
    tab_adopt: tabAdoptWith(refs),
    navigate: navigateWith(refs),
    click: clickWith(refs),
    hover: hoverWith(refs),
    type: typeWith(refs),
    fill_form: fillFormWith(refs),
    press_key: pressKeyWith(refs),
    scroll: scrollWith(refs),
    upload: uploadWith(refs),
    dialog: dialogWith(refs),
    handover: handoverWith(refs),
    done: doneWith(refs),
    clear_site_data: clearSiteDataWith(refs),
    evaluate: evaluateWith(refs),
  };
}
