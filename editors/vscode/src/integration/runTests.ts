// Launches a real VS Code with this extension installed and runs the
// integration suite inside its extension host. Run with `npm run
// test:integration`; the suite itself is src/integration/suite.ts.
//
// The Code to drive is the one on this machine when it is where macOS keeps
// it, so the run costs no download and tests the editor the reader actually
// uses; FOREBRAIN_VSCODE_PATH overrides it, and with neither the harness
// downloads the version in FOREBRAIN_VSCODE_VERSION (default: stable).
import { runTests } from '@vscode/test-electron'
import { existsSync } from 'node:fs'
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

const MAC_APP = '/Applications/Visual Studio Code.app/Contents/MacOS/Code'

function localCode(): string | undefined {
  const override = process.env.FOREBRAIN_VSCODE_PATH?.trim()
  if (override) return override
  return existsSync(MAC_APP) ? MAC_APP : undefined
}

async function main(): Promise<void> {
  // editors/vscode: the extension's own root, whose package.json is the manifest.
  const root = resolve(__dirname, '..', '..')
  const executable = localCode()
  // A window with a folder open: the views contribute into a workspace, and one
  // with none is a different layout the panel does not serve.
  const workspace = await mkdtemp(join(tmpdir(), 'forebrain-ext-'))
  // The editor's own user and extension directories, short and outside the
  // repository: its IPC socket path has a hard length limit, and the source
  // tree's path is longer than that on its own.
  const userData = await mkdtemp(join(tmpdir(), 'fb-vsc-'))
  // The backend the extension spawns for itself — `forebrain app-server`, never
  // a gateway — and the state home it works in. The binary is this checkout's
  // own build, and the home is scratch, so a run never touches the reader's
  // conversations.
  const binary = resolve(root, '..', '..', 'build', 'bin', 'forebrain')
  const home = await mkdtemp(join(tmpdir(), 'fb-home-'))
  if (existsSync(binary)) {
    await mkdir(join(userData, 'User'), { recursive: true })
    await writeFile(join(userData, 'User', 'settings.json'), JSON.stringify({ 'forebrain.binaryPath': binary }, null, 2))
  }
  process.env.FOREBRAIN_HOME = home
  try {
    await runTests({
      ...(executable ? { vscodeExecutablePath: executable } : { version: process.env.FOREBRAIN_VSCODE_VERSION ?? 'stable' }),
      extensionDevelopmentPath: root,
      extensionTestsPath: resolve(__dirname, 'suite.js'),
      launchArgs: [
        workspace,
        `--user-data-dir=${userData}`,
        `--extensions-dir=${join(userData, 'extensions')}`,
        // The reader's own extensions are not this suite's business, and a slow
        // one would only add noise to the window it drives.
        '--disable-extensions',
        '--disable-gpu',
        '--skip-welcome',
        '--skip-release-notes',
      ],
    })
  } finally {
    await rm(workspace, { recursive: true, force: true })
    await rm(userData, { recursive: true, force: true })
    await rm(home, { recursive: true, force: true })
  }
}

main().catch((error: unknown) => {
  console.error(error)
  process.exit(1)
})