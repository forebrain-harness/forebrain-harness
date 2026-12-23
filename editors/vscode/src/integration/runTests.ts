// Launches a real VS Code with this extension installed and runs the
// integration suite inside its extension host. Run with `npm run
// test:integration`; the suite itself is src/integration/suite.ts.
//
// The Code to drive is the one on this machine when it is where macOS keeps
// it, so the run costs no download and tests the editor the reader actually
// uses; FOREBRAIN_VSCODE_PATH overrides it, and with neither the harness
// downloads the version in FOREBRAIN_VSCODE_VERSION (default: stable).
import { runTests } from '@vscode/test-electron'
import { execFileSync } from 'node:child_process'
import { chmodSync, cpSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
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

/** The name the core gives its state database, under `<home>/state`. */
const STATE_DATABASE = join('state', 'forebrain.state.sqlite')

/**
 * The state schema this source's core writes — kept in step with
 * `pkg/state/schema_migrations.go`'s `stateSchemaVersion`. The launcher seeds
 * exactly this version and checks it again after the run, so the binary under
 * test is pinned: an older one (stamped above the baseline) refuses the home
 * and fails the whole run (the failure readers hit when a stale binary was
 * configured), a binary carrying a later schema would migrate it off this
 * version and fail the same way (plan 513).
 */
const STATE_SCHEMA_VERSION = 2

/**
 * Opens node:sqlite, or fails naming the node it needs instead of a bare
 * module-not-found (it is built into node 22.5 and newer).
 */
async function openStateDatabase(path: string): Promise<import('node:sqlite').DatabaseSync> {
  try {
    const { DatabaseSync } = await import('node:sqlite')
    return new DatabaseSync(path)
  } catch (err) {
    throw new Error(`reading the state database needs node >= 22.5 (node:sqlite): ${err instanceof Error ? err.message : String(err)}`)
  }
}

/**
 * Seeds the scratch home with a real state database at this source's schema:
 * the statements of `pkg/state/schema.sql`, then the version pragma. Without
 * it the suite runs on an empty home, where a stale staged binary passes
 * quietly — the false positive this seed makes impossible.
 */
async function seedStateDatabase(root: string, home: string): Promise<void> {
  const schema = readFileSync(resolve(root, '..', '..', 'pkg', 'state', 'schema.sql'), 'utf8')
  await mkdir(join(home, 'state'), { recursive: true })
  const db = await openStateDatabase(join(home, STATE_DATABASE))
  try {
    db.exec(schema)
    db.exec(`PRAGMA user_version = ${STATE_SCHEMA_VERSION}`)
  } finally {
    db.close()
  }
}

/** The home must come out of the run still at the seeded schema. */
async function assertHomeSchemaStillSeeded(home: string): Promise<void> {
  const db = await openStateDatabase(join(home, STATE_DATABASE))
  try {
    const row = db.prepare('PRAGMA user_version').get() as { user_version?: unknown }
    const version = Number(row.user_version)
    assert(version === STATE_SCHEMA_VERSION, `the seeded home left the run at schema v${version}, want v${STATE_SCHEMA_VERSION}`)
  } finally {
    db.close()
  }
}

function assert(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message)
}

async function main(): Promise<void> {
  // editors/vscode: the extension's own root, whose package.json is the manifest.
  const root = resolve(__dirname, '..', '..')
  const executable = localCode()
  // A window with a folder open: the views contribute into a workspace, and one
  // with none is a different layout the panel does not serve.
  const workspace = await mkdtemp(join(tmpdir(), 'forebrain-ext-'))
  // A git repository with committed baseline files: the built-in git extension
  // discovers it at window start, so deliverable SCM diffs run on real git state.
  execFileSync('git', ['-c', 'init.defaultBranch=main', 'init', '-q', workspace])
  execFileSync('git', ['-C', workspace, 'config', 'user.email', 'integration@forebrain.test'])
  execFileSync('git', ['-C', workspace, 'config', 'user.name', 'Forebrain Integration'])
  writeFileSync(join(workspace, 'review-target.ts'), 'export const value = 1\n')
  writeFileSync(join(workspace, 'clean-target.ts'), 'export const clean = true\n')
  writeFileSync(join(workspace, 'notes.md'), '# before\n')
  execFileSync('git', ['-C', workspace, 'add', '.'])
  execFileSync('git', ['-C', workspace, '-c', 'commit.gpgsign=false', 'commit', '-q', '-m', 'baseline'])
  // The editor's own user and extension directories, short and outside the
  // repository: its IPC socket path has a hard length limit, and the source
  // tree's path is longer than that on its own.
  const userData = await mkdtemp(join(tmpdir(), 'fb-vsc-'))
  // The backend the extension spawns for itself — `forebrain app-server`, never
  // a gateway — and the home it works in. The binary is staged where a released
  // VSIX keeps it (vendor/<triple>/bin, with its assets beside it) so the run
  // takes the product's path, never the leftover `forebrain.binaryPath` these
  // settings deliberately carry. Sources, first that exists wins: this
  // checkout's own build, else the release platform package under npm/dist —
  // the same vendor directory a VSIX ships. Whichever is staged faces the
  // seeded v0 home, so a stale binary fails the run loudly instead of passing
  // quietly on an empty home (plan 513).
  const built = resolve(root, '..', '..', 'build', 'bin')
  const platformPackage = resolve(root, '..', '..', 'npm', 'dist', '@forebrain-harness', `forebrain-${process.platform}-${process.arch}`)
  const triple = hostTriple()
  const staged = triple ? join(root, 'vendor', triple, 'bin') : ''
  const home = await mkdtemp(join(tmpdir(), 'fb-home-'))
  await seedStateDatabase(root, home)
  // The rendezvous directories the window's app-server registers in. They are
  // scratch too: a run must never leave its records beside the reader's own
  // terminals (plan 464).
  const peersDir = await mkdtemp(join(tmpdir(), 'fb-peers-'))
  const socksDir = await mkdtemp(join(tmpdir(), 'fb-socks-'))
  let stagedBinary = false
  try {
    const binaryName = process.platform === 'win32' ? 'forebrain.exe' : 'forebrain'
    if (triple && existsSync(join(built, binaryName))) {
      await rm(join(root, 'vendor'), { recursive: true, force: true })
      await mkdir(staged, { recursive: true })
      cpSync(built, staged, { recursive: true })
      chmodSync(join(staged, binaryName), 0o755)
      stagedBinary = true
    } else if (triple && existsSync(join(platformPackage, 'vendor', triple, 'bin', binaryName))) {
      await rm(join(root, 'vendor'), { recursive: true, force: true })
      await mkdir(join(root, 'vendor', triple), { recursive: true })
      cpSync(join(platformPackage, 'vendor', triple), join(root, 'vendor', triple), { recursive: true })
      chmodSync(join(staged, binaryName), 0o755)
      stagedBinary = true
    }
    await mkdir(join(userData, 'User'), { recursive: true })
    // Two settings. The scratch home, and — on purpose — the leftover
    // `forebrain.binaryPath` a reader still carries after the setting was
    // deleted: process.execPath (this node) is a real file no implementation
    // may run as the app server, so a host that reads the deleted key fails
    // this whole run and the deletion stays pinned (plan 513).
    await writeFile(join(userData, 'User', 'settings.json'), JSON.stringify({ 'forebrain.home': home, 'forebrain.binaryPath': process.execPath }, null, 2))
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
    // Only on a green suite: the seeded home came through a whole window of
    // app-server work still at the schema it was seeded with.
    await assertHomeSchemaStillSeeded(home)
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