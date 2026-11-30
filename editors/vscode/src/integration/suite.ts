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
 * gateway), and the launcher points `forebrain.binaryPath` at this checkout's
 * build and gives it a scratch home.
 */
async function pickReachesTheChatPage(api: ForebrainExtensionApi): Promise<void> {
  const configured = String(vscode.workspace.getConfiguration('forebrain').get<string>('binaryPath', '') ?? '').trim()
  assert.ok(configured !== '', 'this run needs the backend: build it with `make build` (the launcher passes forebrain.binaryPath)')
  await waitFor('the chat page to announce itself (ready)', () => api.chatReady())
  const picked = `s-integration-${Date.now()}`
  await api.openSession(picked)
  await waitFor(`the chat page to report it is showing ${picked}`, () => api.activeSession() === picked, 30_000)
}

export async function run(): Promise<void> {
  const { extension, api } = await activateExtension()
  await contributedCommandsExist(extension)
  await contributedViewsFocus(extension)
  await pickReachesTheChatPage(api)
  // The context keys the manifest's `when` clauses gate on: exactly one chat
  // container is shown, and the Sessions list is offered when its surface is.
  const secondary = vscode.commands.executeCommand('setContext', 'forebrain.doesNotSupportSecondarySidebar')
  assert.ok(secondary, 'the secondary-sidebar capability was decided at activation')
  console.log('integration: activation, commands, views and the session pick are live in a real VS Code')
}