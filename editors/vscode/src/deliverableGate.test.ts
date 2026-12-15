import test from 'node:test';
import assert from 'node:assert/strict';
import path from 'node:path';
import { clampLineRange, deliverableOpenKind, fileRangeRequestOf, openableDeliverables, resolveWorkspaceFile, shouldAnnounceDelivery } from './deliverableGate';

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

test('code and text read in the editor', () => {
  for (const p of ['a.ts', 'src/extension.ts', 'package.json', 'notes.txt', 'Makefile', 'LICENSE', 'data.csv', 'script.go']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'editor', p);
  }
});

test('images use VS Code’s own image preview', () => {
  for (const p of ['shot.png', 'photo.JPG', 'anim.gif', 'pic.webp', 'icon.ico', 'logo.bmp', 'photo.jpeg', 'img.avif']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'image', p);
  }
});

test('markdown uses the built-in preview', () => {
  for (const p of ['README.md', 'plan.markdown', 'doc.mdx']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'markdown', p);
  }
});

test('PDF, Office, media, archives, HTML and SVG go to the OS default app', () => {
  for (const p of ['report.pdf', 'sheet.xlsx', 'deck.pptx', 'letter.docx', 'page.html', 'drawing.svg', 'clip.mp4', 'song.mp3', 'bundle.zip', 'archive.tar.gz']) {
    assert.equal(deliverableOpenKind(`${ROOT}/${p}`), 'external', p);
  }
});

test('the extension match ignores case and a missing extension reads as text', () => {
  assert.equal(deliverableOpenKind(`${ROOT}/REPORT.PDF`), 'external');
  assert.equal(deliverableOpenKind(`${ROOT}/PHOTO.PNG`), 'image');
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