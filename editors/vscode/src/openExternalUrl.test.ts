import test from 'node:test';
import assert from 'node:assert/strict';
import { openableExternalUrl } from './openExternalUrl';

/**
 * The host's one door to the system browser. A webview can ask for anything to
 * be opened; only an absolute https address is handed to `vscode.env.openExternal`,
 * so a `file:` or `javascript:` address never becomes a window.
 */

test('an absolute https address opens', () => {
  assert.deepEqual(openableExternalUrl('https://a.b/c'), { url: 'https://a.b/c' });
  assert.deepEqual(openableExternalUrl('HTTPS://open.example.com/device?code=AB12'), {
    url: 'HTTPS://open.example.com/device?code=AB12',
  });
});

test('the scheme is what decides, not the host or path', () => {
  for (const raw of ['http://localhost:8787/callback', 'file:///etc/passwd', 'javascript:alert(1)', 'data:text/html,x', '/api/workspace/file/raw?path=a.png', 'a.b/c']) {
    assert.deepEqual(openableExternalUrl(raw), { reason: 'scheme' }, raw);
  }
});

test('nothing to open is empty, not a scheme', () => {
  for (const raw of ['', '   ', undefined, null, 42, {}]) {
    assert.deepEqual(openableExternalUrl(raw), { reason: 'empty' }, String(raw));
  }
});

test('an address longer than a browser bar opens nothing', () => {
  const long = `https://a.b/${'x'.repeat(2100)}`;
  assert.deepEqual(openableExternalUrl(long), { reason: 'length' });
  // 2048 exactly still opens: the limit is the last length that does.
  const edge = `https://a.b/${'x'.repeat(2048 - 'https://a.b/'.length)}`;
  assert.equal(edge.length, 2048);
  assert.deepEqual(openableExternalUrl(edge), { url: edge });
});