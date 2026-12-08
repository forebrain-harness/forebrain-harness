// Launches a real VS Code with this extension installed and runs the
// integration suite inside its extension host. Run with `npm run
// test:integration`; the suite itself is src/integration/suite.ts.
//
// The Code to drive is the one on this machine when it is where macOS keeps
// it, so the run costs no download and tests the editor the reader actually
// uses; FOREBRAIN_VSCODE_PATH overrides it, and with neither the harness
// downloads the version in FOREBRAIN_VSCODE_VERSION (default: stable).
import { runTests } from '@vscode/test-electron'
import { chmodSync, cpSync, existsSync } from 'node:fs'
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'

const MAC_APP = '/Applications/Visual Studio Code.app/Contents/MacOS/Code'

function localCode(): string | undefined {
  const override = process.env.FOREBRAIN_VSCODE_PATH?.trim()
  if (override) return override
  return existsSync(MAC_APP) ? MAC_APP : undefined
}

/** The vendor triple the extension looks for, from the platform it runs on. */
function hostTriple(): string | undefined {
  const triples: Record<string, string> = {
    'darwin-arm64': 'aarch64-apple-darwin',
    'darwin-x64': 'x86_64-apple-darwin',
    'linux-x64': 'x86_64-unknown-linux-gnu',
    'linux-arm64': 'aarch64-unknown-linux-gnu',
    'win32-x64': 'x86_64-pc-windows-gnu',
  }
  return triples[`${process.platform}-${process.arch}`]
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
  // a gateway — and the home it works in. The binary is this checkout's own
  // build, staged where a released VSIX keeps it (vendor/<triple>/bin, with its
  // assets beside it) so the run takes the product's path, not a setting only a
  // test writes. The home is scratch, and reaches the core through the
  // `forebrain.home` setting, so a run never touches the reader's conversations
  // and the setting itself is under test.
  const built = resolve(root, '..', '..', 'build', 'bin')
  const triple = hostTriple()
  const staged = triple ? join(root, 'vendor', triple, 'bin') : ''
  const home = await mkdtemp(join(tmpdir(), 'fb-home-'))
  // The rendezvous directories the window's app-server registers in. They are
  // scratch too: a run must never leave its records beside the reader's own
  // terminals (plan 464).
  const peersDir = await mkdtemp(join(tmpdir(), 'fb-peers-'))
  const socksDir = await mkdtemp(join(tmpdir(), 'fb-socks-'))
  let stagedBinary = false
  try {
    if (triple && existsSync(join(built, process.platform === 'win32' ? 'forebrain.exe' : 'forebrain'))) {
      await rm(join(root, 'vendor'), { recursive: true, force: true })
      await mkdir(staged, { recursive: true })
      cpSync(built, staged, { recursive: true })
      chmodSync(join(staged, process.platform === 'win32' ? 'forebrain.exe' : 'forebrain'), 0o755)
      stagedBinary = true
    }
    await mkdir(join(userData, 'User'), { recursive: true })
    await writeFile(join(userData, 'User', 'settings.json'), JSON.stringify({ 'forebrain.home': home }, null, 2))
    await runTests({
      ...(executable ? { vscodeExecutablePath: executable } : { version: process.env.FOREBRAIN_VSCODE_VERSION ?? 'stable' }),
      extensionDevelopmentPath: root,
      extensionTestsPath: resolve(__dirname, 'suite.js'),
      // The app-server inherits this environment, so these two are what keep its
      // peer record — and the socket it registers — inside the run.
      extensionTestsEnv: {
        ...process.env,
        FOREBRAIN_PEERS_DIR: peersDir,
        FOREBRAIN_PEER_SOCKET_DIR: socksDir,
      },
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
    await rm(peersDir, { recursive: true, force: true })
    await rm(socksDir, { recursive: true, force: true })
    if (stagedBinary) await rm(resolve(root, 'vendor'), { recursive: true, force: true })
  }
}

main().catch((error: unknown) => {
  console.error(error)
  process.exit(1)
})