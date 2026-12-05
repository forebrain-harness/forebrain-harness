import { execFileSync } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'

import { seedSessionInRoot, shot, signIn } from './support'

/**
 * The peer fact a page can be shown (plan 200 §3), proven on the real gateway
 * at the real width: a letter from another agent — a user row whose origin is
 * `peer`, drawn left-aligned and unframed with the sender's identity block and
 * the body the envelope carried — never as a bubble of the reader's own.
 *
 * A message held for the person — the banner above the composer and what
 * releasing it does — is no longer a page's to show. The gateway stopped
 * registering as a peer (46022f7c), so no other process can send a
 * conversation of this gateway a message to hold; the case that drove it with
 * a real second process (`peer-fake.mjs`) went with the capability.
 */

// The letter reads best at the harness's own width.
test.use({ viewport: { width: 1440, height: 900 } })

/** The gateway's state database, by name under E2E_HOME. */
function stateDb(): string {
  const home = process.env.E2E_HOME
  if (!home) throw new Error('E2E_HOME must point at the gateway FOREBRAIN_HOME')
  const found = execFileSync('find', [home, '-name', 'forebrain.state.sqlite'], { encoding: 'utf8' })
    .split('\n').map((line) => line.trim()).filter(Boolean)
  if (!found[0]) throw new Error('no state database found under E2E_HOME')
  return found[0]
}

/** One sqlite3 statement batch against the gateway's own state database. */
function sqlite(sql: string): void {
  execFileSync('sqlite3', ['-cmd', '.timeout 5000', stateDb(), sql], { stdio: ['ignore', 'pipe', 'pipe'] })
}

/** SQL quoting for a string stored in a text column. */
function sqlText(value: string): string {
  return value.replace(/'/g, "''")
}

/** The envelope a peer message arrives in, with the attributes in wire order
 *  and the body on its own line — the exact shape `peer.Build` renders. */
const FROM_NAME = 'forebrain-harness-28'
const BODY = 'are you still editing open.go? which parts should I leave alone?'
const ENVELOPE =
  `<cross-session-message from="uds:/tmp/forebrain-e2e.sock" from-name="${FROM_NAME}" from-mode="prompting">\n${BODY}\n</cross-session-message>`

/** A user row another session wrote: meta, origin `peer`, and the envelope as
 *  its content — the shape `turn.PersistUserTurn` writes for a peer prompt. */
function seedPeerMessage(session: string): void {
  const now = Math.floor(Date.now() / 1000)
  const parts = JSON.stringify([{ type: 'is_meta' }, { type: 'origin', kind: 'peer' }])
  sqlite(`INSERT INTO fb_messages(session_id, run_id, role, content, parts, created_at)
    VALUES('${session}', '', 'user', '${sqlText(ENVELOPE)}', '${sqlText(parts)}', ${now});`)
}

/** A project of its own and a conversation in it, rooted there. */
async function seedPeerSession(page: import('@playwright/test').Page, name: string): Promise<string> {
  const parent = process.env.E2E_PROJECT_PARENT
  if (!parent) throw new Error('E2E_PROJECT_PARENT must point outside the forebrain home')
  const root = join(parent, 'e2e-peer', `${name}-${Date.now().toString(36)}`)
  mkdirSync(root, { recursive: true })
  return seedSessionInRoot(page, root, name)
}

test('a letter from another agent is drawn as a letter, not the reader\'s own bubble', async ({ page }) => {
  await signIn(page)
  const session = await seedPeerSession(page, 'e2e-peer-letter')
  seedPeerMessage(session)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const letter = page.locator('[data-testid="peer-message-28"]')
  await expect(letter).toBeVisible()
  await expect(letter).toContainText(FROM_NAME)
  await expect(letter).toContainText(BODY)
  // The envelope itself never reaches the reader: the body is what the gateway
  // took out of it.
  await expect(letter).not.toContainText('<cross-session-message')
  await shot(page, 'peer-letter')
})
