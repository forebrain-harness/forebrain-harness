// The extension's policy layer, as pure functions: which URLs it refuses to
// touch at all, which hosts the user blocked, whether the unit is switched on,
// and whether the page is still the host the user approved.
import { ERR, ToolError } from './protocol';

/** The settings the popup writes and the policy reads. */
export interface BrowserSettings {
  enabled: boolean;
  blockedHosts: string[];
  profileLabel?: string;
}

export const DEFAULT_SETTINGS: BrowserSettings = { enabled: true, blockedHosts: [], profileLabel: 'default' };

/** The Chrome Web Store pages, which no extension may script. */
const WEB_STORE_HOSTS = new Set(['chromewebstore.google.com', 'chrome.google.com']);

/** Schemes the extension never touches: browser furniture, other extensions'
 * pages, local files and browser-generated documents. */
const PROTECTED_SCHEMES = ['chrome:', 'devtools:', 'edge:', 'file:', 'view-source:', 'chrome-search:'];

/** hostOf is the host a rule and an approval are compared against: lower
 * case, no scheme, no port, no userinfo. A bare host is taken as https. An
 * unparseable or host-less URL yields ''. */
export function hostOf(raw: string): string {
  const value = String(raw ?? '').trim();
  if (!value) return '';
  const withScheme = /^[a-z][a-z0-9+.-]*:/i.test(value) ? value : `https://${value}`;
  try {
    return new URL(withScheme).hostname.toLowerCase();
  } catch {
    return '';
  }
}

/** isProtectedUrl reports a URL the extension refuses to act on: browser
 * pages, other extensions, local files, the Web Store — everything except
 * about:blank, which is where a fresh tab starts. */
export function isProtectedUrl(url: string, extensionId: string): boolean {
  const value = String(url ?? '').trim();
  if (!value) return false; // a tab that has not navigated yet
  if (/^about:blank([?#]|$)/i.test(value)) return false;
  const lower = value.toLowerCase();
  if (lower.startsWith('chrome-extension:')) {
    // Our own pages (the how-to) are ours to read; other extensions' are not.
    const host = hostOf(value);
    return !extensionId || host !== extensionId.toLowerCase();
  }
  if (lower.startsWith('about:')) return true;
  for (const scheme of PROTECTED_SCHEMES) {
    if (lower.startsWith(scheme)) return true;
  }
  const host = hostOf(value);
  return WEB_STORE_HOSTS.has(host);
}

/** matchesBlockedHost matches one block-list entry against a host: `*.bank.com`
 * matches the subdomains of bank.com but not bank.com itself, a bare host
 * matches exactly. */
export function matchesBlockedHost(pattern: string, host: string): boolean {
  const p = String(pattern ?? '').trim().toLowerCase();
  const h = String(host ?? '').trim().toLowerCase();
  if (!p || !h) return false;
  if (p.startsWith('*.')) {
    const suffix = p.slice(2);
    return h.endsWith(`.${suffix}`) && h !== suffix;
  }
  return h === p;
}

/** blockedHostFor returns the block-list entry that blocks host, or ''. */
export function blockedHostFor(blockedHosts: string[], host: string): string {
  for (const pattern of blockedHosts ?? []) {
    if (matchesBlockedHost(pattern, host)) return pattern;
  }
  return '';
}

/** checkPolicy is the gate every tool passes before it touches a page: the
 * unit switch, protected URLs, then the user's block list. It throws a
 * ToolError the model reads. */
export function checkPolicy(url: string, settings: BrowserSettings, extensionId: string): void {
  if (!settings.enabled) {
    throw new ToolError(
      ERR.EXT_DISABLED,
      'the Forebrain Browser extension is switched off in its popup',
      'turn it on in the toolbar popup, or ask the user to',
    );
  }
  if (isProtectedUrl(url, extensionId)) {
    throw new ToolError(
      ERR.PROTECTED_PAGE,
      `the page ${url || '(blank)'} is a browser or extension page the extension does not touch`,
      'use a normal http(s) page instead',
    );
  }
  const host = hostOf(url);
  const pattern = blockedHostFor(settings.blockedHosts, host);
  if (pattern) {
    throw new ToolError(
      ERR.BLOCKED_HOST,
      `${host} is on the extension's block list (${pattern}); the user turned it off for the agent`,
      'ask the user; they can remove the entry in the extension popup',
    );
  }
}

/** The actions that change the page and are therefore gated on an approval the
 * harness resolved: the extension checks the page is still on the host the
 * user approved. */
export const APPROVED_HOST_TOOLS = new Set([
  'tab_open',
  'navigate',
  'tab_adopt',
  'click',
  'hover',
  'type',
  'fill_form',
  'press_key',
  'scroll',
  'upload',
  'dialog',
  'clear_site_data',
  'evaluate',
]);

/** approvedHostTarget is the host an approval for this call is about (plan
 * 550's rules ①–④):
 *   ① tab_open / navigate{absolute http(s) url}: the host of the URL itself;
 *   ③ clear_site_data: the host of https://<domain>;
 *   ② everything else, and navigate{back|forward|reload}: the tab's own host.
 * An empty result means "nothing to compare". */
export function approvedHostTarget(tool: string, args: Record<string, unknown>, tabUrl: string): string {
  const url = typeof args?.url === 'string' ? args.url.trim() : '';
  if (tool === 'tab_open' || tool === 'navigate') {
    if (/^https?:\/\//i.test(url)) return hostOf(url);
  }
  if (tool === 'clear_site_data') {
    const domain = typeof args?.domain === 'string' ? args.domain.trim() : '';
    return domain ? hostOf(`https://${domain}`) : '';
  }
  return hostOf(tabUrl);
}

/** checkApprovedHost refuses a call whose page has moved to another host than
 * the one the user approved: the model retries, and the retry asks again. */
export function checkApprovedHost(tool: string, args: Record<string, unknown>, tabUrl: string): void {
  const approved = typeof args?.approvedHost === 'string' ? args.approvedHost.trim().toLowerCase() : '';
  if (!approved) return; // ④ about:blank / no gate: nothing to compare
  const target = approvedHostTarget(tool, args, tabUrl);
  if (!target) return;
  if (target !== approved) {
    throw new ToolError(
      ERR.HOST_CHANGED,
      `the page is on ${target} but the user approved ${approved}`,
      'call browser snapshot again and retry so the new site is approved',
    );
  }
}
