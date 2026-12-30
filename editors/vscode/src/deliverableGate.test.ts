import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import {
  clampLineRange,
  deliverableOpenKind,
  deliverableRepoMatch,
  fileRangeRequestOf,
  looksBinaryBuffer,
  browserOpenArgv,
  bundleIDFromLSHandlersJSON,
  openableDeliverables,
  resolveDeliverableOpenPath,
  resolveWorkspaceFile,
  shouldAnnounceDelivery,
} from './deliverableGate';

// The paths the gate is handed are whatever the host reports, on whichever
// operating system it runs, so both spellings are spelled out here and neither
// is derived from `path` of the running machine: a POSIX path is POSIX on
// Windows too, and a drive path is Windows on macOS and Linux.
const ROOT = '/ws/repo';
const OTHER = '/ws/other';
const WROOT = 'C:/ws/repo';
const WOTHER = 'D:/ws/other';

function delivered(...paths: string[]): { path: string; title: string }[] {
  return paths.map((p) => ({ path: p, title: path.posix.basename(p) }));
}

test('a file inside a workspace folder may be opened', () => {
  for (const root of [ROOT, WROOT]) {
    const files = delivered(`${root}/out/report.md`, `${root}/a.png`);
    assert.deepEqual(openableDeliverables(files, [root]), files, root);
    assert.deepEqual(openableDeliverables([{ path: root, title: 'root' }], [root]), [{ path: root, title: 'root' }], root);
    assert.deepEqual(openableDeliverables(files, [root === ROOT ? OTHER : WOTHER, root]), files, 'any of the folders counts');
  }
});

test('a path that climbs out of the folder with .. may not be opened', () => {
  for (const root of [ROOT, WROOT]) {
    const files = delivered(`${root}/../etc/passwd`, `${root}/out/../../secret.txt`);
    assert.deepEqual(openableDeliverables(files, [root]), [], root);
  }
  // A drive path on another drive is outside, however it is spelled.
  assert.deepEqual(openableDeliverables(delivered('D:/ws/repo/a.png', 'C:\\ws\\repo2\\a.png'), [WROOT]), []);
});

test('a relative path may not be opened', () => {
  assert.deepEqual(openableDeliverables(delivered('out/report.md', './out/a.png'), [ROOT]), []);
});

test('with no workspace folder nothing may be opened', () => {
  assert.deepEqual(openableDeliverables(delivered(`${ROOT}/out/report.md`), []), []);
  assert.deepEqual(openableDeliverables([], [ROOT]), []);
});

test('a coding conversation opens a delivered file outside the workspace; a relative path still never opens', () => {
  for (const root of [ROOT, WROOT]) {
    const outside = root === ROOT ? '/Users/me/config/application-local.yml' : 'D:/config/application-local.yml';
    assert.deepEqual(openableDeliverables(delivered(outside), [root], true), delivered(outside), root);
    assert.deepEqual(openableDeliverables(delivered(outside), [], true), delivered(outside), `${root}: no folder at all`);
    assert.deepEqual(openableDeliverables(delivered('out/report.md', './out/a.png'), [root], true), [], root);
  }
});

test('browserOpenArgv names the default browser on macOS and the OS launcher elsewhere', () => {
  assert.deepEqual(browserOpenArgv('/tmp/a page.html', 'darwin', 'com.google.Chrome'), {
    name: 'open', args: ['-b', 'com.google.Chrome', '/tmp/a page.html'],
  });
  assert.deepEqual(browserOpenArgv('C:\\a.html', 'windows', ''), {
    name: 'rundll32', args: ['url.dll,FileProtocolHandler', 'C:\\a.html'],
  });
  assert.deepEqual(browserOpenArgv('/tmp/a.html', 'linux', ''), { name: 'xdg-open', args: ['/tmp/a.html'] });
});

test('browserOpenArgv keeps Windows metacharacters in one argument without cmd.exe', () => {
  const filePath = 'C:\\out\\report&calc%1.html';
  assert.deepEqual(browserOpenArgv(filePath, 'windows', ''), {
    name: 'rundll32', args: ['url.dll,FileProtocolHandler', filePath],
  });
});

test('bundleIDFromLSHandlersJSON picks https then http handler and falls back to Safari', () => {
  const raw = JSON.stringify({ LSHandlers: [
    { LSHandlerURLScheme: 'http', LSHandlerRoleAll: 'org.mozilla.firefox' },
    { LSHandlerURLScheme: 'https', LSHandlerRoleAll: 'com.google.Chrome' },
  ] });
  assert.equal(bundleIDFromLSHandlersJSON(raw), 'com.google.Chrome');
  assert.equal(bundleIDFromLSHandlersJSON(JSON.stringify({ LSHandlers: [{ LSHandlerURLScheme: 'http', LSHandlerRoleAll: 'org.mozilla.firefox' }] })), 'org.mozilla.firefox');
  assert.equal(bundleIDFromLSHandlersJSON('not json'), 'com.apple.Safari');
});

test('code and text read in the editor', () => {
  for (const p of ['a.ts', 'src/extension.ts', 'package.json', 'notes.txt', 'Makefile', 'LICENSE', 'data.csv', 'script.go']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'editor', p);
  }
});

test('images go to the OS system viewer like TUI', () => {
  for (const p of ['shot.png', 'photo.JPG', 'anim.gif', 'pic.webp', 'icon.ico', 'logo.bmp', 'photo.jpeg', 'img.avif']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'external', p);
  }
});

test('markdown opens as editor text for diff review, matching TUI deliverable open', () => {
  for (const p of ['README.md', 'plan.markdown', 'doc.mdx']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'editor', p);
  }
});

test('a deliverable row relative path resolves under the session project root or workspace roots', () => {
  const present = new Set([`${ROOT}/src/extension.ts`, `${OTHER}/notes.md`]);
  const exists = (candidate: string) => present.has(candidate);
  assert.equal(
    resolveDeliverableOpenPath('src/extension.ts', [ROOT, OTHER], exists),
    `${ROOT}/src/extension.ts`,
  );
  assert.equal(
    resolveDeliverableOpenPath('notes.md', [ROOT, OTHER], exists),
    `${OTHER}/notes.md`,
  );
  // Project root comes first when both bases hold the relative path.
  present.add(`${OTHER}/src/extension.ts`);
  assert.equal(
    resolveDeliverableOpenPath('src/extension.ts', [ROOT, OTHER], exists),
    `${ROOT}/src/extension.ts`,
  );
  assert.equal(resolveDeliverableOpenPath('../secret.txt', [ROOT], exists), null, 'climbing out of base');
  assert.equal(resolveDeliverableOpenPath('src/missing.ts', [ROOT], exists), null, 'missing file');
  assert.equal(resolveDeliverableOpenPath('', [ROOT], exists), null, 'empty path');
  assert.equal(resolveDeliverableOpenPath('src\0x', [ROOT], exists), null, 'NUL byte');
  assert.equal(resolveDeliverableOpenPath('src/extension.ts', ['', `  `], exists), null, 'blank bases skipped');

  // Absolute path: resolved to itself, and only when it exists on disk.
  assert.equal(resolveDeliverableOpenPath(`${ROOT}/src/../src/extension.ts`, [], exists), `${ROOT}/src/extension.ts`);
  assert.equal(resolveDeliverableOpenPath(`${OTHER}/notes.md`, [ROOT], exists), `${OTHER}/notes.md`, 'absolute path outside bases still resolves');
  assert.equal(resolveDeliverableOpenPath('/absent/file.ts', [ROOT], exists), null);
});

test('resolveDeliverableOpenPath handles Windows relative paths under a drive root', () => {
  const candidate = 'C:\\ws\\repo\\src\\a.ts';
  const exists = (p: string) => p === candidate;
  assert.equal(resolveDeliverableOpenPath('src/a.ts', [WROOT], exists), candidate);
  assert.equal(resolveDeliverableOpenPath('..\\other\\a.ts', [WROOT], exists), null);
});

test('deliverableRepoMatch picks the deepest realpathed repo and separates SCM diff from untracked', () => {
  const realpath = (p: string) => p.replace(/^\/private\/var\//, '/var/');
  const repos = [
    { rootPath: '/private/var/repo', scmChangedPaths: ['/private/var/repo/src/a.ts'], untrackedPaths: ['/private/var/repo/new.ts'] },
    { rootPath: '/private/var/repo/nested', scmChangedPaths: [], untrackedPaths: [] },
  ];
  assert.deepEqual(
    deliverableRepoMatch('/var/repo/src/a.ts', repos, realpath),
    { rootPath: '/var/repo', scmChanged: true, untracked: false },
  );
  assert.deepEqual(
    deliverableRepoMatch('/var/repo/new.ts', repos, realpath),
    { rootPath: '/var/repo', scmChanged: false, untracked: true },
  );
  assert.deepEqual(
    deliverableRepoMatch('/var/repo/clean.ts', repos, realpath),
    { rootPath: '/var/repo', scmChanged: false, untracked: false },
  );
  // The nested repo contains the file but does not list it as changed: the
  // nested repo is authoritative rather than the outer one's list.
  assert.deepEqual(
    deliverableRepoMatch('/var/repo/nested/b.ts', repos, realpath),
    { rootPath: '/var/repo/nested', scmChanged: false, untracked: false },
  );
  // Untracked paths appearing in both lists never count as SCM diff.
  assert.deepEqual(
    deliverableRepoMatch('/var/repo/new.ts', [{ rootPath: '/var/repo', scmChangedPaths: ['/var/repo/new.ts'], untrackedPaths: ['/var/repo/new.ts'] }], (p) => p),
    { rootPath: '/var/repo', scmChanged: false, untracked: true },
  );
  assert.deepEqual(
    deliverableRepoMatch('/elsewhere/file.ts', repos, realpath),
    { rootPath: null, scmChanged: false, untracked: false },
  );
});

test('looksBinaryBuffer flags NUL bytes and admits text', () => {
  assert.equal(looksBinaryBuffer(Uint8Array.from([0])), true);
  assert.equal(looksBinaryBuffer(Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0])), true);
  assert.equal(looksBinaryBuffer(new TextEncoder().encode('{"version":3}\n')), false);
  assert.equal(looksBinaryBuffer(new Uint8Array(0)), false);
});

test('HTML, PDF, Office, media and archives go to the OS default app/browser', () => {
  for (const p of ['report.pdf', 'sheet.xlsx', 'deck.pptx', 'letter.docx', 'page.html', 'page.htm', 'clip.mp4', 'song.mp3', 'bundle.zip', 'archive.tar.gz']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'external', p);
  }
});

test('SVG is text the editor area opens', () => {
  for (const p of ['drawing.svg']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'editor', p);
  }
});

test('the extension match ignores case and a missing extension reads as text', () => {
  assert.equal(deliverableOpenKind(`${ROOT}/REPORT.PDF`), 'external');
  assert.equal(deliverableOpenKind(`${ROOT}/PHOTO.PNG`), 'external');
  assert.equal(deliverableOpenKind(`${ROOT}/README`), 'editor');
});

test('a relative link path resolves under the first folder that holds it', () => {
  for (const root of [ROOT, WROOT]) {
    const other = root === ROOT ? OTHER : WOTHER;
    const posix = root === ROOT;
    const join = (base: string, rest: string) => (posix ? path.posix.join(base, rest) : path.win32.join(base, rest));
    const present = new Set([join(other, 'pkg/a.go'), join(root, 'pkg/b.go')]);
    const exists = (p: string) => present.has(p);
    assert.equal(resolveWorkspaceFile('pkg/a.go', [root, other], exists), join(other, 'pkg/a.go'), root);
    assert.equal(resolveWorkspaceFile('pkg/b.go', [root, other], exists), join(root, 'pkg/b.go'), root);
    // Folder order decides: the first hit wins, not the last.
    present.add(join(root, 'pkg/a.go'));
    assert.equal(resolveWorkspaceFile('pkg/a.go', [root, other], exists), join(root, 'pkg/a.go'), root);
    assert.equal(resolveWorkspaceFile('pkg/missing.go', [root, other], exists), null, root);
  }
});

test('an absolute link path still must land inside a workspace folder', () => {
  const exists = () => true;
  for (const root of [ROOT, WROOT]) {
    const posix = root === ROOT;
    const join = (base: string, rest: string) => (posix ? path.posix.join(base, rest) : path.win32.join(base, rest));
    const outside = posix ? '/etc/passwd' : 'C:/Windows/System32/drivers/etc/hosts';
    assert.equal(resolveWorkspaceFile(join(root, 'pkg/a.go'), [root], exists), join(root, 'pkg/a.go'), root);
    assert.equal(resolveWorkspaceFile(outside, [root], exists), null, root);
    assert.equal(resolveWorkspaceFile(join(root, '../secret.go'), [root], exists), null, root);
    assert.equal(resolveWorkspaceFile('pkg/../../secret.go', [root], exists), null, root);
    assert.equal(resolveWorkspaceFile('', [root], exists), null, root);
    assert.equal(resolveWorkspaceFile('pkg/a.go', [], exists), null, root);
  }
  // A drive path resolves as Windows does even when the host running the
  // check is not Windows, and a POSIX path as POSIX does on every host.
  assert.equal(resolveWorkspaceFile('D:/ws/repo/pkg/a.go', [WROOT], exists), null, 'another drive is outside');
  assert.equal(resolveWorkspaceFile('C:\\ws\\repo\\pkg\\a.go', [WROOT], exists), 'C:\\ws\\repo\\pkg\\a.go', 'backslash spelling');
  assert.equal(resolveWorkspaceFile('/etc/passwd', [WROOT], exists), null, 'a POSIX absolute path is not a drive path');
});

test('a range request is admitted only in shape', () => {
  assert.deepEqual(fileRangeRequestOf({ type: 'openFileRange', path: 'a.go', startLine: 3, endLine: 7 }), {
    path: 'a.go',
    startLine: 3,
    endLine: 7,
  });
  for (const bad of [
    null,
    'a.go:3',
    {},
    { path: '', startLine: 1, endLine: 1 },
    { path: 'a\0.go', startLine: 1, endLine: 1 },
    { path: 3, startLine: 1, endLine: 1 },
    { path: 'a.go', startLine: 0, endLine: 1 },
    { path: 'a.go', startLine: 1.5, endLine: 2 },
    { path: 'a.go', startLine: 5, endLine: 3 },
    { path: 'a.go', startLine: 1, endLine: '2' },
    { path: 'a.go', startLine: 1 },
  ]) {
    assert.equal(fileRangeRequestOf(bad), null, JSON.stringify(bad));
  }
});

test('a range clamps to the document, start first, end never before it', () => {
  assert.deepEqual(clampLineRange(3, 7, 100), { startLine: 3, endLine: 7 });
  assert.deepEqual(clampLineRange(10, 20, 5), { startLine: 5, endLine: 5 });
  assert.deepEqual(clampLineRange(2, 99, 5), { startLine: 2, endLine: 5 });
  assert.deepEqual(clampLineRange(0, 0, 5), { startLine: 1, endLine: 1 });
  assert.deepEqual(clampLineRange(1, 1, 0), { startLine: 1, endLine: 1 });
});

test('a delivery is announced once per run id, and never for the object already held', () => {
  assert.equal(shouldAnnounceDelivery(null, null, ''), false, 'no delivery');
  assert.equal(shouldAnnounceDelivery({ runId: 'r1' }, null, ''), false, 'no delivery');
  const same = { runId: 'r1' };
  assert.equal(shouldAnnounceDelivery(same, same, ''), false, 'the same object is a replay');
  assert.equal(shouldAnnounceDelivery({ runId: 'r1' }, { runId: 'r1' }, 'r1'), false, 'already announced');
  assert.equal(shouldAnnounceDelivery(null, { runId: 'r1' }, ''), true, 'a first delivery');
  assert.equal(shouldAnnounceDelivery({ runId: 'r1' }, { runId: 'r2' }, 'r1'), true, 'a later run');
});