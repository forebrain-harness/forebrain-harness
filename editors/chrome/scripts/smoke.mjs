// Checks the built extension in dist/ before it ships: the manifest is legal
// and pins the right key, the bundles carry nothing a browser cannot run, and
// the injected page helper is self-contained.
//
//   node scripts/smoke.mjs      (after `node build.mjs`)
import { readFile, stat } from 'node:fs/promises';
import { join } from 'node:path';

// The public key plans 547/550 pin: the extension id is its sha256, so the
// native-messaging host's allowed_origins only lets this extension in.
const PINNED_KEY =
  'MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA5AjAl/M5u57gyK3yF8ePZe4EKlhMkz/L+XCcip5T4Mw18J3I04gk6h6wbZC+ruIpM4eiXjtLn/rBkQBnK14aY141pHhk7hMMP6+NZuNKlm+nZmJ6yz2gvxOUGhkne6PY5FevJ6/vGfR/OyKEGg0DBJ2njZhsvURXKbNRExiXanh/YRub6axiQ0Mi5Hkc9gVFb4chBZI1RD4CmKhYAIpjeTrLgpu5A76fDl+jO8BhJHGtkwLo/0UeFlEB1ZTgl7xHSZLGz/M72uTilxg6+LmnYBU8fT7lbYYlrUlHDIBk/aO8xYv2D0HA4VSPDGYl/OD5Za5rcTd6DEIxFGHdWcZK7QIDAQAB';
// "offdaengnilonmdlhojbjjcbnkgigaji": the id this key names.
const PINNED_ID = 'offdaengnilonmdlhojbjjcbnkgigaji';

const PERMISSIONS = [
  'alarms',
  'debugger',
  'downloads',
  'nativeMessaging',
  'notifications',
  'scripting',
  'storage',
  'tabGroups',
  'tabs',
];

const failures = [];

function check(condition, message) {
  if (!condition) failures.push(message);
}

async function read(path) {
  return readFile(path, 'utf8');
}

async function exists(path) {
  try {
    await stat(path);
    return true;
  } catch {
    return false;
  }
}

const dist = 'dist';

// ------------------------------------------------------------------ manifest
const manifestText = await read(join(dist, 'manifest.json'));
const manifest = JSON.parse(manifestText);
check(manifest.manifest_version === 3, 'manifest: manifest_version must be 3');
check(manifest.name === 'Forebrain Browser', `manifest: name is ${manifest.name}`);
check(manifest.version === '0.1.0', `manifest: version is ${manifest.version}`);
check(manifest.minimum_chrome_version === '120', 'manifest: minimum_chrome_version must be "120"');
check(manifest.background?.service_worker === 'background.js', 'manifest: background.service_worker must be background.js');
check(manifest.background?.type === 'module', 'manifest: background.type must be module');
check(manifest.action?.default_popup === 'popup.html', 'manifest: action.default_popup must be popup.html');
check(manifest.key === PINNED_KEY, 'manifest: key is not the pinned public key');

const permissions = [...(manifest.permissions ?? [])].sort();
check(
  permissions.length === 9,
  `manifest: permissions must be exactly 9 entries, got ${permissions.length}`,
);
check(
  JSON.stringify(permissions) === JSON.stringify(PERMISSIONS),
  `manifest: permissions are ${JSON.stringify(permissions)}`,
);
check(
  JSON.stringify(manifest.host_permissions) === JSON.stringify(['<all_urls>']),
  'manifest: host_permissions must be <all_urls>',
);
for (const size of ['16', '32', '48', '128']) {
  check(await exists(join(dist, 'icons', `icon${size}.png`)), `dist/icons/icon${size}.png is missing`);
}

// The id the key names (sha256 of the DER, first 16 bytes, 0-9a-f → a-p).
const { createHash } = await import('node:crypto');
const sum = createHash('sha256').update(Buffer.from(PINNED_KEY, 'base64')).digest();
let id = '';
for (const byte of sum.subarray(0, 16)) {
  id += String.fromCharCode(97 + (byte >> 4)) + String.fromCharCode(97 + (byte & 0xf));
}
check(id === PINNED_ID, `manifest: the pinned key names ${id}, not ${PINNED_ID}`);

// ------------------------------------------------------------------- bundles
const background = await read(join(dist, 'background.js'));
check(!/\bprocess\./.test(background), 'dist/background.js mentions process. (a service worker has none)');
check(!/require\(/.test(background), 'dist/background.js calls require(');

const page = await read(join(dist, 'page.js'));
check(!/(^|[\n;])\s*(import|export)\s/.test(page), 'dist/page.js has an import/export: executeScript files cannot');
check(!/require\(/.test(page), 'dist/page.js calls require(');
check(page.includes('__fb'), 'dist/page.js does not install window.__fb');

const popup = await read(join(dist, 'popup.js'));
check(!/\bprocess\./.test(popup), 'dist/popup.js mentions process.');
check(await exists(join(dist, 'popup.html')), 'dist/popup.html is missing');
check(await exists(join(dist, 'howto.html')), 'dist/howto.html is missing');
check(await exists(join(dist, 'howto.js')), 'dist/howto.js is missing');

// The how-to page picks one language and shows a live status: no inline
// script (the MV3 CSP forbids it) and one bundle beside it.
const howto = await read(join(dist, 'howto.html'));
check(/<script src="howto\.js"><\/script>/.test(howto), 'dist/howto.html must load howto.js');
check(!/<script(?![^>]*\bsrc=)[^>]*>/.test(howto), 'dist/howto.html must carry no inline script (MV3 CSP)');
check(howto.includes('data-lang="zh"') && howto.includes('data-lang="en"'), 'dist/howto.html must carry both languages');
const howtoJs = await read(join(dist, 'howto.js'));
check(
  howtoJs.includes('navigator.language') && howtoJs.includes('dataset.locale'),
  'dist/howto.js does not pick the page language from navigator.language',
);
check(!/\bprocess\./.test(howtoJs), 'dist/howto.js mentions process.');

if (failures.length) {
  console.error(`smoke: ${failures.length} problem(s)`);
  for (const failure of failures) console.error(`  - ${failure}`);
  process.exit(1);
}
console.log('smoke: dist/ is a valid Forebrain Browser extension');
