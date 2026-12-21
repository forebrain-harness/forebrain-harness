// The pure text formatters: every line the model reads is built here from a
// plain value, so the wording can be pinned by a test without a browser.

/** One line of a snapshot: `[e12] button "Sign in" type=submit`. */
export function snapshotLine(
  ref: string,
  role: string,
  name: string,
  attrs?: Record<string, string | number | boolean | undefined | null>,
): string {
  let line = `[${ref}] ${role || 'generic'}`;
  const label = String(name ?? '').trim();
  if (label) line += ` ${JSON.stringify(label)}`;
  for (const [key, value] of Object.entries(attrs ?? {})) {
    if (value === undefined || value === null || value === '' || value === false) continue;
    line += ` ${key}=${value === true ? 'true' : value}`;
  }
  return line;
}

/** One line of the tabs list. */
export interface TabSummary {
  id: number;
  title: string;
  url: string;
  active?: boolean;
  groupTitle?: string;
  protected?: boolean;
}

export function tabLine(tab: TabSummary): string {
  let line = `• tabId ${tab.id}: ${JSON.stringify(tab.title || '')} (${tab.url || 'about:blank'})`;
  if (tab.groupTitle) line += ` [group: ${tab.groupTitle}]`;
  if (tab.active) line += ' [active]';
  if (tab.protected) line += ' [protected]';
  return line;
}

/** The page's own state, as every action reports it. */
export interface PageState {
  url: string;
  title: string;
  viewportWidth: number;
  viewportHeight: number;
  scrollY: number;
  scrollHeight: number;
}

export function statusLine(st: PageState): string {
  const y = Math.round(st.scrollY || 0);
  const h = Math.round(st.scrollHeight || 0);
  return [
    `URL: ${st.url || 'about:blank'}`,
    `Title: ${st.title || ''}`,
    `Viewport ${Math.round(st.viewportWidth)}x${Math.round(st.viewportHeight)}, scrollY ${y} of ${h}`,
  ].join('\n');
}

/** What the page helper saw of a login wall. `strong` is a real wall (a
 * visible password field next to a captcha frame, a sign-in button or a
 * one-time-code field); `weak` is only a sign-in link. */
export interface AuthWall {
  kind: 'login' | 'register' | 'captcha' | 'verify';
  signal: 'strong' | 'weak';
  detail?: string;
}

const AUTH_KIND_WORDS: Record<AuthWall['kind'], string> = {
  login: 'a sign-in form',
  register: 'a sign-up form',
  captcha: 'a captcha',
  verify: 'a verification-code step',
};

/** authNotice is the NEEDS_HUMAN paragraph a read result carries when the page
 * is behind a login wall or a captcha. */
export function authNotice(wall: AuthWall | null | undefined): string {
  if (!wall) return '';
  if (wall.signal === 'weak') {
    return `(the page shows a sign-in link; it is not a login wall yet — try reading the page first)`;
  }
  return (
    `NEEDS_HUMAN: the page shows ${AUTH_KIND_WORDS[wall.kind] ?? 'a login wall'}` +
    `${wall.detail ? ` (${wall.detail})` : ''}. ` +
    'Stop automating this step: call browser_act handover (kind: ' +
    `${wall.kind}) so the user signs in in this browser, then tell them what you need. ` +
    'Never type passwords or verification codes.'
  );
}

/** What a handover reports back. */
export interface HandoverOutcome {
  tabId: number;
  url: string;
  kind: string;
  reason?: string;
  waitedSeconds: number;
  /** What the wait saw, when it waited. */
  resolved?: 'wall-gone' | 'url-changed' | 'still-blocked';
}

export function handoverText(out: HandoverOutcome): string {
  const lines: string[] = [];
  lines.push(`Handed tab ${out.tabId} (${out.url || 'about:blank'}) to the user and brought it to the front.`);
  if (out.reason) lines.push(`They are being asked to: ${out.reason}.`);
  lines.push(
    `NEEDS_HUMAN: the user has to act in the browser now (${out.kind || 'login'}); the toolbar badge reads 登录. ` +
      'Do not automate this step. When they say they are done, call browser snapshot again to see where the page is.',
  );
  if (out.waitedSeconds > 0) {
    if (out.resolved === 'wall-gone') lines.push(`Waited ${out.waitedSeconds}s: the login wall is gone — take a snapshot.`);
    else if (out.resolved === 'url-changed') lines.push(`Waited ${out.waitedSeconds}s: the page navigated away — take a snapshot.`);
    else lines.push(`Waited ${out.waitedSeconds}s: the page still asks to sign in; the user may need more time.`);
  }
  return lines.join('\n');
}
