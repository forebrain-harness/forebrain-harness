// Bundles the extension host entry and the tests with esbuild. `--test` builds
// only the tests (the `pretest` hook); the default run builds dist/extension.js
// and the tests.
import { build } from 'esbuild';
import { rm } from 'node:fs/promises';

const shared = {
  bundle: true,
  platform: 'node',
  target: 'node20',
  format: 'cjs',
  sourcemap: true,
  logLevel: 'info',
};

const testsOnly = process.argv.includes('--test');

if (!testsOnly) {
  await rm('dist', { recursive: true, force: true });
  // `vscode` only exists inside the extension host, so it stays external.
  await build({
    ...shared,
    entryPoints: ['src/extension.ts'],
    outfile: 'dist/extension.js',
    external: ['vscode'],
  });
}

await rm('dist-test', { recursive: true, force: true });
await build({
  ...shared,
  entryPoints: ['src/**/*.test.ts'],
  outdir: 'dist-test',
  external: ['vscode'],
});

// The integration suite runs inside a real VS Code extension host, so it is
// bundled with `vscode` external like the extension itself; its launcher runs
// in plain node and keeps its own dependencies external.
await build({
  ...shared,
  entryPoints: ['src/integration/suite.ts'],
  outfile: 'dist-test/integration/suite.js',
  external: ['vscode'],
});
await build({
  ...shared,
  entryPoints: ['src/integration/runTests.ts'],
  outfile: 'dist-test/integration/runTests.js',
  external: ['vscode', '@vscode/test-electron'],
});
