import assert from 'node:assert/strict';
import { test } from 'node:test';

import { authNotice, handoverText, snapshotLine, statusLine, tabLine } from './format';

test('TestSnapshotLineFormat', () => {
  assert.equal(snapshotLine('e12', 'button', 'Sign in', { type: 'submit' }), '[e12] button "Sign in" type=submit');
  // No attributes, no name: still one readable line.
  assert.equal(snapshotLine('e1', 'link', 'More information...'), '[e1] link "More information..."');
  assert.equal(snapshotLine('e2', 'checkbox', '', {}), '[e2] checkbox');
  // Falsy and empty attributes are dropped; booleans read as true.
  assert.equal(
    snapshotLine('e3', 'checkbox', 'Remember me', { checked: true, disabled: false, value: '', tabindex: 0 }),
    '[e3] checkbox "Remember me" checked=true tabindex=0',
  );
});

test('TestTabAndStatusLines', () => {
  assert.equal(
    tabLine({ id: 42, title: 'Example Domain', url: 'https://example.com/', active: true, groupTitle: 'A task' }),
    '• tabId 42: "Example Domain" (https://example.com/) [group: A task] [active]',
  );
  assert.equal(
    tabLine({ id: 7, title: '', url: 'chrome://extensions', protected: true }),
    '• tabId 7: "" (chrome://extensions) [protected]',
  );
  assert.equal(
    statusLine({
      url: 'https://example.com/',
      title: 'Example Domain',
      viewportWidth: 1280,
      viewportHeight: 720,
      scrollY: 0,
      scrollHeight: 3000,
    }),
    'URL: https://example.com/\nTitle: Example Domain\nViewport 1280x720, scrollY 0 of 3000',
  );
});

test('TestAuthNotice', () => {
  assert.equal(authNotice(null), '');
  const wall = authNotice({ kind: 'login', signal: 'strong', detail: 'password field' });
  assert.match(wall, /^NEEDS_HUMAN: /);
  assert.match(wall, /handover/);
  assert.match(wall, /Never type passwords/);
  const captcha = authNotice({ kind: 'captcha', signal: 'strong' });
  assert.match(captcha, /a captcha/);
  const weak = authNotice({ kind: 'login', signal: 'weak' });
  assert.equal(weak.startsWith('NEEDS_HUMAN'), false);
});

test('TestHandoverText', () => {
  const text = handoverText({
    tabId: 9,
    url: 'https://github.com/login',
    kind: 'login',
    reason: 'sign in to github.com',
    waitedSeconds: 0,
  });
  assert.match(text, /Handed tab 9 \(https:\/\/github\.com\/login\)/);
  assert.match(text, /sign in to github\.com/);
  assert.match(text, /NEEDS_HUMAN/);
  assert.match(text, /browser snapshot again/);
  const waited = handoverText({
    tabId: 9,
    url: 'https://github.com/',
    kind: 'login',
    waitedSeconds: 12,
    resolved: 'wall-gone',
  });
  assert.match(waited, /Waited 12s: the login wall is gone/);
});
