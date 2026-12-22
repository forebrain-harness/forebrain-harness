// Bundles the extension's four entries with esbuild, copies public/ into dist/
// and (for `--test`) bundles the unit tests into dist-test/.
//
//   src/background.ts → dist/background.js   (the MV3 service worker, ESM)
//   src/popup.ts      → dist/popup.js        (the toolbar panel, IIFE)
//   src/howto.ts      → dist/howto.js        (the how-to page: its language and status, IIFE)
//   src/page.ts       → dist/page.js         (the injected page helper, IIFE, no imports)
//   src/**\/*.test.ts  → dist-test/           (node:test, ESM)
import { build } from 'esbuild';
import { cp, mkdir, readFile, rm } from 'node:fs/promises';

const testsOnly = process.argv.includes('--test');

// The extension runs in Chrome 120+: no node builtins, no `process`.
const extensionTarget = {
  bundle: true,
  platform: 'browser',
  target: 'chrome120',
  sourcemap: true,
  logLevel: 'info',
};

if (!testsOnly) {
  await rm('dist', { recursive: true, force: true });
  await build({
    ...extensionTarget,
    format: 'esm',
    entryPoints: ['src/background.ts'],
    outfile: 'dist/background.js',
  });
  await build({
    ...extensionTarget,
    format: 'iife',
    entryPoints: ['src/popup.ts'],
    outfile: 'dist/popup.js',
  });
  // Extension pages run under the default MV3 CSP, which forbids inline
  // scripts: the how-to page's language switch is its own bundle.
  await build({
    ...extensionTarget,
    format: 'iife',
    entryPoints: ['src/howto.ts'],
    outfile: 'dist/howto.js',
  });
  // The page helper is injected with chrome.scripting.executeScript({files: ['page.js']}),
  // which evaluates it as a classic script: it must carry no import, no export and no
  // top-level await. The bundle is an IIFE for that reason, and this asserts it.
  await build({
    ...extensionTarget,
    format: 'iife',
    entryPoints: ['src/page.ts'],
    outfile: 'dist/page.js',
  });
  const page = await readFile('dist/page.js', 'utf8');
  if (/(^|[\n;])\s*(import|export)\s/.test(page) || page.includes('require(')) {
    throw new Error('dist/page.js must be self-contained: no import, no export, no require(');
  }
  await mkdir('dist/icons', { recursive: true });
  await cp('public', 'dist', { recursive: true });
}

await rm('dist-test', { recursive: true, force: true });
await build({
  bundle: true,
  platform: 'node',
  target: 'node20',
  format: 'esm',
  sourcemap: true,
  logLevel: 'info',
  entryPoints: ['src/**/*.test.ts'],
  outdir: 'dist-test',
});
