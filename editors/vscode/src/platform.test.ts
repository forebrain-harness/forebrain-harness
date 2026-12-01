import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { VENDOR_TRIPLES, binaryName, vendorTriple } from './platform';

const root = join(__dirname, '..');

test('every shipped platform maps to the vendor triple its package uses', () => {
  assert.equal(vendorTriple('darwin', 'arm64'), 'aarch64-apple-darwin');
  assert.equal(vendorTriple('darwin', 'x64'), 'x86_64-apple-darwin');
  assert.equal(vendorTriple('linux', 'x64'), 'x86_64-unknown-linux-gnu');
  assert.equal(vendorTriple('linux', 'arm64'), 'aarch64-unknown-linux-gnu');
  assert.equal(vendorTriple('win32', 'x64'), 'x86_64-pc-windows-gnu');
});

test('a platform with no vendor copy has no triple', () => {
  assert.equal(vendorTriple('freebsd', 'x64'), undefined);
  // The one arch the matrix does not ship for Linux.
  assert.equal(vendorTriple('win32', 'arm64'), undefined);
  // The one arch the matrix does not ship for Windows.
  assert.equal(vendorTriple('linux', 'ia32'), undefined);
});

test('the binary is named forebrain, with .exe on Windows', () => {
  assert.equal(binaryName('darwin'), 'forebrain');
  assert.equal(binaryName('linux'), 'forebrain');
  assert.equal(binaryName('win32'), 'forebrain.exe');
});

test('the triple table matches the launcher it was copied from', () => {
  // npm/bin/forebrain.js picks the platform package with the same table; a
  // triple added on one side alone would ship a vendor directory no host looks
  // for. Read the launcher rather than trusting the copy.
  const launcher = readFileSync(join(root, '..', '..', 'npm', 'bin', 'forebrain.js'), 'utf8');
  const triples = [...launcher.matchAll(/triple:\s*"([^"]+)"/g)].map((m) => m[1]);
  assert.deepEqual(triples.slice().sort(), Object.values(VENDOR_TRIPLES).slice().sort());
  const platforms = [...launcher.matchAll(/^ {2}"([a-z0-9]+-[a-z0-9]+)": \{/gm)].map((m) => m[1]);
  assert.deepEqual(platforms.sort(), Object.keys(VENDOR_TRIPLES).sort());
});