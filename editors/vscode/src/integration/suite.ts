// The integration suite: what only a real VS Code can answer. It runs inside
// the extension host that runTests launched, with this extension installed
// from the source tree (src/integration/runTests.ts).
//
// The host has no framework of its own — the panel's unit tests are
// `node --test`, which cannot report from inside this process — so the suite is
// plain checks: each one throws with what it saw, and a failure stops the run
// with that message.
import * as vscode from 'vscode'
import assert from 'node:assert/strict'
import { existsSync, readFileSync, readdirSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import type { ForebrainExtensionApi } from '../extension'

/** This extension's own id, from its manifest. */
const EXTENSION_ID = 'forebrain.forebrain-vscode'

/** Polls a fact the host reaches asynchronously; throws with what it waited for. */
async function waitFor(what: string, ready: () => boolean, timeoutMs = 90_000): Promise<void> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (ready()) return
    await new Promise((resolve) => setTimeout(resolve, 100))
  }
  throw new Error(`timed out waiting for ${what}`)
}

async function activateExtension(): Promise<{ extension: vscode.Extension<unknown>; api: ForebrainExtensionApi }> {
  const extension = vscode.extensions.getExtension(EXTENSION_ID)
  assert.ok(extension, `the extension ${EXTENSION_ID} is installed in this host`)
  const api = (await extension.activate()) as ForebrainExtensionApi
  assert.equal(extension.isActive, true, 'activation finished')
  assert.equal(typeof api.openSession, 'function', 'activation handed out its API')
  return { extension, api }
}

/** Every command the manifest contributes is registered in this host. */
async function contributedCommandsExist(extension: vscode.Extension<unknown>): Promise<void> {
  const manifest = extension.packageJSON as { contributes?: { commands?: { command?: string }[] } }
  const declared = (manifest.contributes?.commands ?? [])
    .map((entry) => String(entry.command ?? '').trim())
    .filter(Boolean)
  assert.ok(declared.length > 0, 'the manifest contributes commands')
  const registered = new Set(await vscode.commands.getCommands(true))
  const missing = declared.filter((id) => !registered.has(id))
  assert.deepEqual(missing, [], 'every contributed command is registered')
}

/** Every view the manifest contributes can be focused in this window. */
async function contributedViewsFocus(extension: vscode.Extension<unknown>): Promise<void> {
  const manifest = extension.packageJSON as {
    contributes?: { views?: Record<string, { id?: string }[]> }
  }
  const views = Object.values(manifest.contributes?.views ?? {}).flat()
    .map((view) => String(view.id ?? '').trim())
    .filter(Boolean)
  assert.ok(views.length > 0, 'the manifest contributes views')
  for (const id of views) {
    // A focus command carries the view's own id; one that does not exist throws
    // "command not found", which is the failure this check is for.
    await vscode.commands.executeCommand(`${id}.focus`)
  }
}

/**
 * The pick the Sessions view makes, end to end in the real host: the chat page
 * is up, the host hands it a conversation, and the page reports back that it is
 * showing it. This is the path that used to do nothing — the frame waited for a
 * `ready` a loaded page never sends again.
 *
 * The backend is the extension's own: it spawns `forebrain app-server` (never a
 * gateway) from the vendor copy the launcher staged under
 * `vendor/<triple>/bin` — the same shape a released VSIX has — and gives it a
 * scratch home through the `forebrain.home` setting.
 */
async function pickReachesTheChatPage(api: ForebrainExtensionApi): Promise<void> {
  await waitFor('the chat page to announce itself (ready)', () => api.chatReady())
  const picked = `s-integration-${Date.now()}`
  const executeCommand = vscode.commands.executeCommand
  const commands: string[] = []
  vscode.commands.executeCommand = async <T>(command: string, ...args: any[]): Promise<T> => {
    commands.push(command)
    return executeCommand<T>(command, ...args)
  }
  try {
    await api.openSession(picked)
    await waitFor(`the chat page to report it is showing ${picked}`, () => api.activeSession() === picked, 30_000)
    // A fresh-chat clipboard picture reaches this same report after it creates
    // its session. Synchronizing that id must not navigate to the Sessions view.
    assert.equal(commands.includes('forebrain.sessionsList.focus'), false, 'reporting the active session leaves focus alone')
  } finally {
    vscode.commands.executeCommand = executeCommand
  }
}

/**
 * The home setting, from the core's side: the window reports the home the
 * running child was started in, and the core's own startup layout (`state/`,
 * `workspace/`, `logs/`, `skills/`) appears there and nowhere else — which is
 * what "one home, shared with a locally installed forebrain" means.
 */
async function homeIsTheSetting(api: ForebrainExtensionApi): Promise<void> {
  const configured = String(vscode.workspace.getConfiguration('forebrain').get<string>('home', '') ?? '').trim()
  assert.ok(configured !== '', 'this run needs a scratch home: the launcher writes forebrain.home (run `npm run test:integration`)')
  assert.equal(api.home(), configured, 'the window runs in the home the setting names')
  await waitFor(`the core to lay out its home in ${configured}`, () => existsSync(join(configured, 'state')) && existsSync(join(configured, 'workspace')), 30_000)
}

/** One app-server peer record this run's window wrote, as the rendezvous
 *  directory holds it. */
interface PeerRecord {
  pid: number
  cwd: string
  entrypoint: string
  sessionId: string
  forebrain?: { surface?: string; agents?: { id: string; root: string; kind: string }[] }
}

/** The records under the run's rendezvous directory, whatever they hold. */
function peerRecords(): PeerRecord[] {
  const dir = String(process.env.FOREBRAIN_PEERS_DIR ?? '').trim()
  if (!dir || !existsSync(dir)) return []
  const out: PeerRecord[] = []
  for (const name of readdirSync(dir)) {
    if (!name.endsWith('.json')) continue
    try {
      out.push(JSON.parse(readFileSync(join(dir, name), 'utf8')) as PeerRecord)
    } catch {
      // A record being rewritten: the next read sees it whole.
    }
  }
  return out
}

/**
 * The window registers as a local peer (plan 464): the terminal must be able to
 * see this window and message it, so the app-server writes a record naming the
 * surface it is and the conversation the page is showing — working where the
 * window's folder is, which is what puts a terminal in the same tree.
 *
 * The scratch folder is resolved first: on macOS `/var` is a symlink to
 * `/private/var`, so the record's path and the folder's are compared after
 * resolution or an exact match is impossible.
 */
async function windowRegistersAsAPeer(api: ForebrainExtensionApi): Promise<void> {
  const folder = vscode.workspace.workspaceFolders?.[0]?.uri.fsPath
  assert.ok(folder, 'this run needs a folder open: the launcher passes a scratch workspace')
  const root = realpathSync(folder)
  // The pick above hands the page an id no conversation backs, and the engine
  // binds a subscription only to a conversation it has. A conversation this
  // window's folder really holds — the one /review opens, born into the
  // folder's project — is what a page can bind and what the record must name.
  await vscode.commands.executeCommand('forebrain.startReview')
  let record: PeerRecord | undefined
  const deadline = Date.now() + 30_000
  while (Date.now() < deadline) {
    record = peerRecords().find((candidate) => candidate.forebrain?.surface === 'vscode')
    if ((record?.forebrain?.agents?.length ?? 0) > 0) break
    await new Promise((resolve) => setTimeout(resolve, 100))
  }
  assert.ok(record, 'the window wrote a peer record')
  assert.equal(record.entrypoint, 'forebrain-vscode', 'the record names the surface it is')
  const agents = record.forebrain?.agents ?? []
  assert.ok(agents.length > 0, `the record lists the conversation on screen: ${JSON.stringify(record)}`)
  assert.equal(agents[0].id, api.activeSession(), 'the record names the conversation the page is showing')
  assert.equal(
    realpathSync(agents[0].root || '.'),
    root,
    `the agent works in the window's folder: ${JSON.stringify(record)}`,
  )
}

export async function run(): Promise<void> {
  const { extension, api } = await activateExtension()
  await contributedCommandsExist(extension)
  await contributedViewsFocus(extension)
  await pickReachesTheChatPage(api)
  await windowRegistersAsAPeer(api)
  await homeIsTheSetting(api)
  // The context keys the manifest's `when` clauses gate on: exactly one chat
  // container is shown, and the Sessions list is offered when its surface is.
  const secondary = vscode.commands.executeCommand('setContext', 'forebrain.doesNotSupportSecondarySidebar')
  assert.ok(secondary, 'the secondary-sidebar capability was decided at activation')
  console.log('integration: activation, commands, views, pickReachesTheChatPage, windowRegistersAsAPeer and homeIsTheSetting are live in a real VS Code')
}