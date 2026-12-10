import test from 'node:test';
import assert from 'node:assert/strict';
import { openableExternalUrl } from './openExternalUrl';

/**
 * The host's one door to the system browser. A webview can ask for anything to
 * be opened; an absolute https address is handed to `vscode.env.openExternal`
 * unconditionally, and a `file:` address only when it names a file this host
 * wrote for the panel to look at (the images under its own storage). Every
 * other scheme, and any other file, never becomes a window.
 */

/** The host's own images: the only files a `file:` address may name. */
const OWN_IMAGES = new Set<string>(['/Users/me/Library/Application Support/Code/User/globalStorage/forebrain.forebrain/images/abcd1234ef567890.png']);

// A `file:` address is decoded by the path style it names, not by the host
// running this check: this macOS address names a POSIX path on Windows too, so
// the expectation is the same on every operating system. The two host styles
// are spelled out so one run pins all three operating systems: the default call
// is this host's rules, and `MAC_POSIX`/`WINDOWS_HOST` are the other two.
const MAC_POSIX: { windows: false } = { windows: false };
const WINDOWS_HOST: { windows: true } = { windows: true };

test('an absolute https address opens', () => {
  assert.deepEqual(openableExternalUrl('https://a.b/c', OWN_IMAGES), { url: 'https://a.b/c' });
  assert.deepEqual(openableExternalUrl('HTTPS://open.example.com/device?code=AB12', OWN_IMAGES), {
    url: 'HTTPS://open.example.com/device?code=AB12',
  });
});

test('the scheme is what decides, not the host or path', () => {
  for (const raw of ['http://localhost:8787/callback', 'javascript:alert(1)', 'data:text/html,x', '/api/workspace/file/raw?path=a.png', 'a.b/c']) {
    assert.deepEqual(openableExternalUrl(raw, OWN_IMAGES), { reason: 'scheme' }, raw);
  }
});

test('nothing to open is empty, not a scheme', () => {
  for (const raw of ['', '   ', undefined, null, 42, {}]) {
    assert.deepEqual(openableExternalUrl(raw, OWN_IMAGES), { reason: 'empty' }, String(raw));
  }
});

test('an address longer than a browser bar opens nothing', () => {
  const long = `https://a.b/${'x'.repeat(2100)}`;
  assert.deepEqual(openableExternalUrl(long, OWN_IMAGES), { reason: 'length' });
  // 2048 exactly still opens: the limit is the last length that does.
  const edge = `https://a.b/${'x'.repeat(2048 - 'https://a.b/'.length)}`;
  assert.equal(edge.length, 2048);
  assert.deepEqual(openableExternalUrl(edge, OWN_IMAGES), { url: edge });
});

test('a file this host wrote opens, by the URI the host itself handed out', () => {
  const own = 'file:///Users/me/Library/Application%20Support/Code/User/globalStorage/forebrain.forebrain/images/abcd1234ef567890.png';
  assert.deepEqual(openableExternalUrl(own, OWN_IMAGES, MAC_POSIX), { url: own });
  // The same address with the spaces spelled out: the decoded path is what the
  // set holds, so the encoding a webview happens to send does not decide.
  const spelled = 'file:///Users/me/Library/Application Support/Code/User/globalStorage/forebrain.forebrain/images/abcd1234ef567890.png';
  assert.deepEqual(openableExternalUrl(spelled, OWN_IMAGES, MAC_POSIX), { url: spelled });
});

test('a file this host did not write is refused', () => {
  for (const raw of [
    'file:///etc/passwd',
    'file:///Users/me/Library/Application Support/Code/User/globalStorage/forebrain.forebrain/images/other.png',
    // A sibling whose name merely starts with a written one is a different file.
    'file:///Users/me/Library/Application%20Support/Code/User/globalStorage/forebrain.forebrain/images/abcd1234ef567890.png.png',
    // Path traversal out of the images directory decodes to somewhere else.
    'file:///Users/me/Library/Application%20Support/Code/User/globalStorage/forebrain.forebrain/images/../secrets.json',
  ]) {
    assert.deepEqual(openableExternalUrl(raw, OWN_IMAGES, MAC_POSIX), { reason: 'scheme' }, raw);
  }
  // Nothing written yet: even the file: form of an address is refused.
  assert.deepEqual(openableExternalUrl('file:///etc/passwd', new Set<string>(), MAC_POSIX), { reason: 'scheme' });
});

test('a Windows drive address decodes to the path the host recorded', () => {
  const written = new Set<string>(['C:\\Users\\me\\AppData\\Roaming\\Code\\User\\globalStorage\\forebrain.forebrain\\images\\abcd1234ef567890.png']);
  const drive = 'file:///C:/Users/me/AppData/Roaming/Code/User/globalStorage/forebrain.forebrain/images/abcd1234ef567890.png';
  // A drive-letter URL is Windows on every host, so all three operating systems
  // decide it the same way: the default call (this host's rules) and a Windows
  // host's rules both let the recorded file through.
  assert.deepEqual(openableExternalUrl(drive, written), { url: drive });
  assert.deepEqual(openableExternalUrl(drive, written, WINDOWS_HOST), { url: drive });
  // The encoded spelling of the same file agrees, on either host style.
  const spelled = 'file:///C:/Users/me/AppData/Roaming/Code/User/globalStorage/forebrain.forebrain/images/abcd%201234.png';
  const spelledPath = new Set(['C:/Users/me/AppData/Roaming/Code/User/globalStorage/forebrain.forebrain/images/abcd 1234.png']);
  assert.deepEqual(openableExternalUrl(spelled, spelledPath), { url: spelled });
  assert.deepEqual(openableExternalUrl(spelled, spelledPath, WINDOWS_HOST), { url: spelled });
  // A different drive is a different file.
  assert.deepEqual(openableExternalUrl('file:///D:/Users/me/shot.png', written), { reason: 'scheme' });
  assert.deepEqual(openableExternalUrl('file:///D:/Users/me/shot.png', written, WINDOWS_HOST), { reason: 'scheme' });
});

test('a file address no path can be read out of is refused, not thrown on', () => {
  for (const raw of ['file:', 'file://', 'file://remote-host/share/a.png']) {
    assert.deepEqual(openableExternalUrl(raw, OWN_IMAGES), { reason: 'scheme' }, raw);
  }
});