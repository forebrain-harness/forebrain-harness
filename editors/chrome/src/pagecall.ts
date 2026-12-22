// Injecting the page helper and calling into it: every tool that touches the
// page goes through here.
import * as cdp from './cdp';
import { authNotice, statusLine, type AuthWall, type PageState } from './format';
import { ERR, ToolError } from './protocol';
import type { BrowserSettings } from './policy';

/** What one tool call knows about itself. */
export interface ToolCtx {
  tabId: number;
  session: string;
  sessionTitle: string;
  timeoutMs: number;
  settings: BrowserSettings;
  /** Whether the native port is connected and a harness said hello. */
  linked: boolean;
  version: string;
}

export interface Candidate {
  key: string;
  role: string;
  name: string;
  attrs: Record<string, string | number | boolean | undefined>;
  rect: { left: number; top: number; width: number; height: number };
  visible: boolean;
  inViewport: boolean;
}

export interface CandidateResult {
  page: SnapshotPage;
  entries: Candidate[];
  limited: boolean;
}

export interface SnapshotPage {
  url: string;
  title: string;
  vw: number;
  vh: number;
  sy: number;
  sh: number;
}

/** injectPage puts page.js into every frame of the tab. It is idempotent: the
 * helper installs itself once per document. */
export async function injectPage(tabId: number): Promise<void> {
  try {
    await chrome.scripting.executeScript({ target: { tabId, allFrames: true }, files: ['page.js'] });
  } catch (err) {
    const message = (err as Error)?.message ?? String(err);
    if (/cannot be scripted|Cannot access|permission|chrome:\/\//i.test(message)) {
      throw new ToolError(
        ERR.PROTECTED_PAGE,
        `the extension may not script tab ${tabId}: ${message}`,
        'use a normal http(s) page instead',
      );
    }
    throw new ToolError(ERR.INTERNAL, `injecting the page helper into tab ${tabId} failed: ${message}`);
  }
}

/** callPage runs one page-helper function in one frame (the main frame by
 * default) and returns its answer. */
export async function callPage<T>(tabId: number, fn: string, args: unknown[] = [], frameId = 0): Promise<T> {
  const results = await chrome.scripting.executeScript({
    target: { tabId, frameIds: [frameId] },
    func: (name: string, a: unknown[]) => {
      const fb = (window as unknown as { __fb?: Record<string, (...xs: unknown[]) => unknown> }).__fb;
      if (!fb) throw new Error('the page helper is not installed in this frame');
      return fb[name](...a);
    },
    args: [fn, args],
  });
  const first = results?.[0] as { result?: T; error?: unknown } | undefined;
  if (!first) throw new ToolError(ERR.INTERNAL, `the page helper did not answer ${fn}`);
  if (first.error) {
    const message = (first.error as { message?: string })?.message ?? String(first.error);
    throw new ToolError(ERR.INTERNAL, `the page reported: ${message}`);
  }
  return first.result as T;
}

/** The helper's own view of the page, as the state line prints it. */
export function pageStateLine(page: SnapshotPage): string {
  const state: PageState = {
    url: page.url,
    title: page.title,
    viewportWidth: page.vw,
    viewportHeight: page.vh,
    scrollY: page.sy,
    scrollHeight: page.sh,
  };
  return statusLine(state);
}

/** tabStateLine is the state line for a tab: the helper's view when the page
 * can be scripted, Chrome's own tab record otherwise. */
export async function tabStateLine(tabId: number): Promise<string> {
  try {
    await injectPage(tabId);
    const page = await callPage<SnapshotPage>(tabId, 'metrics');
    return pageStateLine(page);
  } catch {
    const tab = await chrome.tabs.get(tabId).catch(() => null);
    if (!tab) return `URL: (tab ${tabId} is gone)`;
    return statusLine({
      url: tab.url ?? '',
      title: tab.title ?? '',
      viewportWidth: 0,
      viewportHeight: 0,
      scrollY: 0,
      scrollHeight: 0,
    });
  }
}

/** authWallOf asks the page whether it shows a login wall. */
export async function authWallOf(tabId: number): Promise<AuthWall | null> {
  try {
    await injectPage(tabId);
    const wall = await callPage<AuthWall | null>(tabId, 'authWall');
    if (!wall) return null;
    return wall as AuthWall;
  } catch {
    return null;
  }
}

/** noticeFor is the NEEDS_HUMAN paragraph for a tab, or ''. */
export async function noticeFor(tabId: number): Promise<string> {
  const wall = await authWallOf(tabId);
  const text = authNotice(wall);
  return text ? `\n\n${text}` : '';
}

/** attachFor makes sure the debugger is attached before a CDP call. */
export async function attachFor(tabId: number): Promise<void> {
  await cdp.attach(tabId);
}

export function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
