import assert from 'node:assert/strict';
import { test } from 'node:test';

import { ERR, ToolError } from './protocol';
import {
  DEFAULT_SETTINGS,
  approvedHostTarget,
  checkApprovedHost,
  checkPolicy,
  hostOf,
  isProtectedUrl,
  matchesBlockedHost,
} from './policy';

const EXT_ID = 'offdaengnilonmdlhojbjjcbnkgigaji';

test('TestProtectedURLs', () => {
  // Browser furniture, local files and the Web Store are refused.
  for (const url of [
    'chrome://extensions',
    'chrome://newtab/',
    'chrome-extension://abcdefghijklmnopabcdefghijklmnop/popup.html',
    'devtools://devtools/bundled/inspector.html',
    'about:version',
    'edge://settings',
    'file:///etc/passwd',
    'view-source:https://example.com/',
    'https://chromewebstore.google.com/detail/forebrain',
    'https://chrome.google.com/webstore/category/extensions',
  ]) {
    assert.equal(isProtectedUrl(url, EXT_ID), true, `${url} must be protected`);
  }
  // about:blank is allowed (a fresh tab), and so is our own extension page.
  assert.equal(isProtectedUrl('about:blank', EXT_ID), false);
  assert.equal(isProtectedUrl('', EXT_ID), false);
  assert.equal(isProtectedUrl(`chrome-extension://${EXT_ID}/howto.html`, EXT_ID), false);
  assert.equal(isProtectedUrl('https://example.com/page', EXT_ID), false);
  assert.equal(isProtectedUrl('http://localhost:8080/form', EXT_ID), false);
});

test('TestBlockedHosts', () => {
  // *.bank.com matches the subdomains, not the apex.
  assert.equal(matchesBlockedHost('*.bank.com', 'login.bank.com'), true);
  assert.equal(matchesBlockedHost('*.bank.com', 'a.b.bank.com'), true);
  assert.equal(matchesBlockedHost('*.bank.com', 'bank.com'), false);
  assert.equal(matchesBlockedHost('mail.example.com', 'mail.example.com'), true);
  assert.equal(matchesBlockedHost('mail.example.com', 'example.com'), false);
  assert.equal(matchesBlockedHost('', 'example.com'), false);

  const settings = { ...DEFAULT_SETTINGS, blockedHosts: ['*.bank.com'] };
  assert.throws(() => checkPolicy('https://login.bank.com/', settings, EXT_ID), (err: unknown) => {
    assert.ok(err instanceof ToolError);
    assert.equal(err.code, ERR.BLOCKED_HOST);
    return true;
  });
  // The apex is not on the list: the policy lets it through.
  checkPolicy('https://bank.com/', settings, EXT_ID);
  // The unit switch is the first gate of all.
  assert.throws(() => checkPolicy('https://example.com/', { ...settings, enabled: false }, EXT_ID), (err: unknown) => {
    assert.ok(err instanceof ToolError);
    assert.equal(err.code, ERR.EXT_DISABLED);
    return true;
  });
  // A protected URL is refused with its own code, whatever the block list says.
  assert.throws(() => checkPolicy('chrome://extensions', settings, EXT_ID), (err: unknown) => {
    assert.ok(err instanceof ToolError);
    assert.equal(err.code, ERR.PROTECTED_PAGE);
    return true;
  });
});

test('TestApprovedHostReloadUsesCurrentTab', () => {
  // navigate{reload} compares the host the conversation's tab is on now.
  assert.equal(approvedHostTarget('navigate', { url: 'reload' }, 'https://github.com/login'), 'github.com');
  assert.equal(approvedHostTarget('navigate', { url: 'back' }, 'https://github.com/login'), 'github.com');
  assert.equal(approvedHostTarget('navigate', { url: 'forward' }, 'https://example.com/'), 'example.com');
  // The tab moved: the approval was for another site.
  assert.throws(
    () => checkApprovedHost('navigate', { url: 'reload', approvedHost: 'example.com' }, 'https://github.com/login'),
    (err: unknown) => {
      assert.ok(err instanceof ToolError);
      assert.equal(err.code, ERR.HOST_CHANGED);
      return true;
    },
  );
  // Same site: it runs.
  checkApprovedHost('navigate', { url: 'reload', approvedHost: 'github.com' }, 'https://github.com/login');
  // No approvedHost (about:blank, or the harness did not gate the call): nothing to compare.
  checkApprovedHost('navigate', { url: 'reload' }, 'https://github.com/login');
  checkApprovedHost('click', { ref: 'e1', approvedHost: '' }, 'about:blank');
});

test('TestApprovedHostClearSiteData', () => {
  assert.equal(approvedHostTarget('clear_site_data', { domain: 'example.com' }, ''), 'example.com');
  checkApprovedHost('clear_site_data', { domain: 'example.com', approvedHost: 'example.com' }, 'https://other.test/');
  assert.throws(
    () => checkApprovedHost('clear_site_data', { domain: 'example.com', approvedHost: 'other.test' }, ''),
    ToolError,
  );
});

test('TestApprovedHostNavigateUsesTargetURL', () => {
  // navigate{absolute url} and tab_open compare the URL's own host, not the tab's.
  assert.equal(approvedHostTarget('navigate', { url: 'https://example.com/x' }, 'https://github.com/'), 'example.com');
  assert.equal(approvedHostTarget('tab_open', { url: 'https://example.com/' }, ''), 'example.com');
  checkApprovedHost('navigate', { url: 'https://example.com/x', approvedHost: 'example.com' }, 'https://other.test/');
  assert.throws(
    () => checkApprovedHost('tab_open', { url: 'https://example.com/', approvedHost: 'github.com' }, ''),
    (err: unknown) => {
      assert.ok(err instanceof ToolError);
      assert.equal(err.code, ERR.HOST_CHANGED);
      return true;
    },
  );
  // A host compare ignores the port, the scheme and the trailing slash.
  assert.equal(hostOf('https://Example.COM:8443/path?q=1'), 'example.com');
  assert.equal(hostOf('example.com/x'), 'example.com');
  assert.equal(hostOf('about:blank'), '');
  // Other page actions compare the tab's host.
  assert.equal(approvedHostTarget('click', { ref: 'e1' }, 'https://github.com/login'), 'github.com');
});
