import test from 'node:test';
import assert from 'node:assert/strict';
import { delimiter, join } from 'node:path';
import { binaryCandidates, readAppServerConfig, type SettingsSection } from './config';

/**
 * A `forebrain` configuration section holding exactly these values. Reading the
 * retired `binaryPath` key throws: a leftover value there once started a stale
 * binary against a newer database, so the host must never consult it again.
 */
function section(values: Record<string, string>): SettingsSection {
  return {
    get: <T>(key: string, fallback: T): T | undefined => {
      if (key === 'binaryPath') throw new Error('forebrain.binaryPath was deleted: this window runs the vendor binary');
      return key in values ? (values[key] as unknown as T) : fallback;
    },
  };
}

test('the home setting is read, and an unset one is the empty string', () => {
  assert.equal(readAppServerConfig(section({ 'home': '/tmp/fb-home' })).home, '/tmp/fb-home');
  assert.equal(readAppServerConfig(section({})).home, '');
  // VS Code hands back whatever is in settings.json, including stray whitespace.
  assert.equal(readAppServerConfig(section({ 'home': '  /tmp/fb-home  ' })).home, '/tmp/fb-home');
});

test('a leftover binaryPath setting stays inert: the config is only the home', () => {
  // The deleted key still sits in readers' settings.json. Reading it is the
  // bug this pins shut: the section above throws the moment the host asks.
  assert.deepEqual(readAppServerConfig(section({ 'binaryPath': '/opt/old-forebrain', 'home': '/tmp/fb-home' })), { home: '/tmp/fb-home' });
  assert.deepEqual(readAppServerConfig(section({})), { home: '' });
});

test('the vendor copy leads, and PATH stays behind it', () => {
  const candidates = binaryCandidates('/ext', 'darwin', 'arm64', { PATH: ['/usr/local/bin', '/usr/bin'].join(delimiter) });
  assert.deepEqual(candidates, [
    join('/ext', 'vendor', 'aarch64-apple-darwin', 'bin', 'forebrain'),
    join('/usr/local/bin', 'forebrain'),
    join('/usr/bin', 'forebrain'),
  ]);
});

test('Linux looks for the vendor copy first, then PATH', () => {
  const candidates = binaryCandidates('/ext', 'linux', 'x64', { PATH: '/usr/bin' });
  assert.deepEqual(candidates, [join('/ext', 'vendor', 'x86_64-unknown-linux-gnu', 'bin', 'forebrain'), join('/usr/bin', 'forebrain')]);
});

test('Windows looks for forebrain.exe everywhere a candidate is made', () => {
  // The PATH itself is split with the running host's delimiter, so its entries
  // are plain POSIX-looking directories here: what this pins is the file name.
  const candidates = binaryCandidates('C:\\ext', 'win32', 'x64', { PATH: ['/opt/bin', '/usr/bin'].join(delimiter) });
  assert.deepEqual(candidates, [
    join('C:\\ext', 'vendor', 'x86_64-pc-windows-gnu', 'bin', 'forebrain.exe'),
    join('/opt/bin', 'forebrain.exe'),
    join('/usr/bin', 'forebrain.exe'),
  ]);
  assert.ok(candidates.every((candidate) => candidate.endsWith('forebrain.exe')));
});

test('a platform with no vendor copy leaves only PATH', () => {
  assert.deepEqual(binaryCandidates('/ext', 'freebsd', 'x64', { PATH: '' }), []);
  assert.deepEqual(binaryCandidates('/ext', 'freebsd', 'x64', { PATH: '/usr/bin' }), [join('/usr/bin', 'forebrain')]);
});

test('an extension directory is required for the vendor candidate', () => {
  // The host passes '' when VS Code cannot name its own extension directory.
  assert.deepEqual(binaryCandidates('', 'darwin', 'arm64', {}), []);
});