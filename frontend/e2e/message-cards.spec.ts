import { execFileSync } from 'node:child_process'
import { expect, test } from '@playwright/test'

import { expectAssistantReply, seedProjectSession, signIn, shot } from './support'

/**
 * The conversation's message cards, proven on the real page: a call's header
 * stays one line however long the command is (the command itself moves into
 * the body), the todo card says 更新待办 in a Chinese interface, and the
 * agent's questions are asked one screen at a time behind tabs.
 *
 * The rows and events are seeded straight into the gateway's state database —
 * the same shapes a real turn persists — because the fake provider answers
 * every prompt with one fixed sentence and never issues a tool call. The page
 * then renders them through the same reload path a real session takes.
 */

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

/** SQL quoting for a raw JSON document stored as the column's text. */
function sqlJson(value: unknown): string {
  return JSON.stringify(value).replace(/'/g, "''")
}

/** A stored assistant row that issued the given calls. */
function assistantRow(session: string, runId: string, calls: { id: string; name: string; args: unknown }[], atSec: number): string {
  const parts = [{
    type: 'tool_calls',
    tool_calls: calls.map((call) => ({
      id: call.id,
      type: 'function',
      function: { name: call.name, arguments: JSON.stringify(call.args) },
    })),
  }]
  return `INSERT INTO fb_messages(session_id, run_id, role, content, parts, created_at)
    VALUES('${session}', '${runId}', 'assistant', '', '${sqlJson(parts)}', ${atSec});`
}

/** A stored assistant row carrying the words the model said. */
function saidRow(session: string, runId: string, text: string, atSec: number): string {
  return `INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
    VALUES('${session}', '${runId}', 'assistant', '${text.replace(/'/g, "''")}', ${atSec});`
}

/**
 * A stored tool row answering one call: the call's card facts — the same
 * `facts_json` document a live step persists (plan 521E) — and the row meta
 * the engine records beside them.
 */
function toolRow(
  session: string,
  runId: string,
  callId: string,
  toolName: string,
  facts: Record<string, unknown>,
  atSec: number,
  input?: Record<string, unknown>,
): string {
  const meta = { tool_name: toolName, status: 'completed', ...(input ? { input } : {}) }
  const parts = [
    { tool_call_id: callId, type: 'tool_result_meta' },
    { type: 'tool_display', facts_json: JSON.stringify(facts), tool_meta_json: JSON.stringify(meta) },
  ]
  return `INSERT INTO fb_messages(session_id, run_id, role, content, parts, tool_step_id, tool_meta_json, created_at)
    VALUES('${session}', '${runId}', 'tool', '${sqlJson({ ok: true })}', '${sqlJson(parts)}', '${callId}',
      '${sqlJson(meta)}', ${atSec});`
}

/** One session event, at a moment given in epoch ms. */
function event(session: string, runId: string, eventId: string, type: string, payload: unknown, atMs: number): string {
  return `INSERT INTO fb_session_events(session_id, run_id, event_id, event_type, payload_json, occurred_at_ms)
    VALUES('${session}', '${runId}', '${eventId}', '${type}', '${sqlJson(payload)}', ${atMs});`
}

/** The tool cards' headers, in the order the transcript drew them. The turn's
 *  fold handle is a collapsible trigger too (owner 2026-11-28), so a card's
 *  header is the one inside a card. */
const headers = (page: import('@playwright/test').Page) =>
  page.locator('.chat-shell main .tool-card [data-slot="collapsible-trigger"]')

/** A settled turn folds its work away (owner 2026-11-28): a case that reads or
 *  clicks a card opens the turn first, the way a reader does. */
async function openTurnFold(page: import('@playwright/test').Page) {
  const handle = page.locator('.chat-shell main [data-testid="activity-fold-handle"]').first()
  if (await handle.count() && await handle.getAttribute('aria-expanded') === 'false') {
    await handle.click()
  }
}

test('a long call keeps a one-line header; the whole command opens from the eye', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-head')
  const now = Math.floor(Date.now() / 1000)
  const command = 'go vet -tags fts5 $(go list ./pkg/... | grep -v third_party) && go test -tags fts5 -count=1 -race ./pkg/tool ./pkg/tui ./pkg/safety ./pkg/gateway'
  const shellFacts = (target: string, stdout: string) => ({
    v: 1, tool: 'shell', status: 'completed', action: 'Ran', target, duration_ms: 1500,
    result: { shell: { stdout, stderr: '', exit_code: 0, stdout_omitted_bytes: 0, stderr_omitted_bytes: 0, omitted_bytes: 0, retrieve_id: 0, spool_omitted_bytes: 0, files: [], notes: [] } },
  })
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-cards-head', '${session}', 'check the tree', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-cards-head', 'user', 'check the tree', ${now - 60});
    ${saidRow(session, 'run-e2e-cards-head', 'the tree is clean', now - 50)}
    ${assistantRow(session, 'run-e2e-cards-head', [
      { id: 'call-long', name: 'shell', args: { command } },
      { id: 'call-short', name: 'shell', args: { command: 'ls' } },
    ], now - 45)}
    ${toolRow(session, 'run-e2e-cards-head', 'call-long', 'shell', shellFacts(command, 'ok\n'), now - 40, { command })}
    ${toolRow(session, 'run-e2e-cards-head', 'call-short', 'shell', shellFacts('ls', 'README.md\n'), now - 39, { command: 'ls' })}
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await openTurnFold(page)
  await expect(headers(page)).toHaveCount(2)

  // The head stays one line however long the command is: the title area of
  // the long call is exactly as tall as the short one's — one line, cut with
  // an ellipsis, never wrapped into a paragraph. (The head row itself may be
  // taller on the long card: the eye that opens the whole command is a 24px
  // square beside the title, as in the prototype's .tt-all.)
  const longTitle = headers(page).nth(0).locator('.ttl')
  const shortTitle = headers(page).nth(1).locator('.ttl')
  await expect(longTitle).toHaveCSS('white-space', 'nowrap')
  expect((await longTitle.boundingBox())?.height).toBeCloseTo((await shortTitle.boundingBox())?.height ?? 0, 1)

  // A Chinese interface words the head in Chinese: the action word is 已运行,
  // the command itself stays as it ran.
  await expect(headers(page).nth(0).locator('.verb')).toHaveText('已运行')
  await expect(headers(page).nth(0).locator('.tgt')).toContainText('go vet')

  // The body is the result only: no command block under any head, and no
  // native tooltip on the cut line — the eye is the way to see the whole.
  await headers(page).nth(0).click()
  await expect(page.locator('.cmd-full')).toHaveCount(0)
  await expect(headers(page).nth(0).locator('span[title]')).toHaveCount(0)
  await expect(page.locator('.tool-card-body').first()).not.toContainText(command)

  // The truncated head carries the eye; it opens the command as a document
  // tab of the drawer, labeled 命令 <first line>, and the tab's page holds
  // the steps of the chain.
  const eye = headers(page).nth(0).locator('[data-testid="tool-show-all"]')
  await expect(eye).toBeVisible()
  await eye.click()
  const drawer = page.locator('[data-testid="subagent-drawer"]')
  await expect(drawer).toBeVisible()
  // (The tab element alone: its close button's testid shares the prefix.)
  const docTab = drawer.locator('.subagent-drawer-tab[data-testid^="doc-tab-"]')
  await expect(docTab).toContainText(`命令 ${command}`)
  await expect(drawer.locator('[data-testid="tool-doc-command"]')).toBeVisible()
  // The chain reads one step per row: the pipe inside $( ), then the &&.
  await expect(drawer.locator('[data-testid="tool-doc-command"] .step')).toHaveCount(3)
  await shot(page, 'message-cards-tool-head')

  // In English the head says what the engine said: Ran, not a translation.
  // (A fresh page rather than a reload: this page's init script puts the
  // interface back into Chinese on every navigation, and the new page — same
  // context, so the same sign-in — reads the locale the storage now holds.)
  await page.evaluate(() => localStorage.setItem('forebrain-locale', 'en'))
  const enPage = await page.context().newPage()
  await enPage.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await expect(headers(enPage).first().locator('.verb')).toHaveText('Ran')
  await enPage.close()
})

test('the compact activity-line block: steps touch, the answer sits outside it', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-compact')
  const now = Math.floor(Date.now() / 1000)
  const shellFacts = (target: string) => ({
    v: 1, tool: 'shell', status: 'completed', action: 'Ran', target, duration_ms: 1500,
    result: { shell: { stdout: 'ok\n', stderr: '', exit_code: 0, stdout_omitted_bytes: 0, stderr_omitted_bytes: 0, omitted_bytes: 0, retrieve_id: 0, spool_omitted_bytes: 0, files: [], notes: [] } },
  })
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-cards-compact', '${session}', 'check the tree', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-cards-compact', 'user', 'check the tree', ${now - 60});
    ${assistantRow(session, 'run-e2e-cards-compact', [
      { id: 'call-one', name: 'shell', args: { command: 'ls' } },
      { id: 'call-two', name: 'shell', args: { command: 'pwd' } },
    ], now - 50)}
    ${toolRow(session, 'run-e2e-cards-compact', 'call-one', 'shell', shellFacts('ls'), now - 45, { command: 'ls' })}
    ${toolRow(session, 'run-e2e-cards-compact', 'call-two', 'shell', shellFacts('pwd'), now - 44, { command: 'pwd' })}
    ${saidRow(session, 'run-e2e-cards-compact', 'the tree is clean', now - 40)}
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await openTurnFold(page)

  const main = page.locator('.chat-shell main')
  const fold = main.locator('[data-testid="activity-fold"]').first()
  const answer = main.locator('.turn-answer').first()

  // The turn's work sits on one surface (--forebrain-bg-alt in the light
  // theme), bleeding 12px past the column on both sides; the answer returns to
  // the page surface, 12px under the block (owner 2026-12-22).
  await expect(fold).toHaveCSS('background-color', 'rgb(247, 248, 250)')
  await expect(answer).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)')
  const foldBox = (await fold.boundingBox())!
  const ansBox = (await answer.boundingBox())!
  expect(Math.abs(ansBox.x - foldBox.x - 12)).toBeLessThanOrEqual(1)
  expect(Math.abs((foldBox.x + foldBox.width) - (ansBox.x + ansBox.width + 12))).toBeLessThanOrEqual(1)
  expect(Math.abs(ansBox.y - (foldBox.y + foldBox.height) - 12)).toBeLessThanOrEqual(1)

  // No blank rows between steps: a gapless rail, 14px nodes, 22px rows.
  const railGap = await main.locator('.activity-line').first().evaluate((el) => getComputedStyle(el).rowGap)
  expect(railGap).toBe('0px')
  await expect(main.locator('.tool-status--node').first()).toHaveCSS('width', '14px')
  const headBox = (await headers(page).first().boundingBox())!
  expect(headBox.height).toBeLessThanOrEqual(24)

  await shot(page, 'message-cards-compact-block')
})

test('the todo card says 更新待办 in a Chinese interface', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-todo')
  const now = Math.floor(Date.now() / 1000)
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-cards-todo', '${session}', 'read the README', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-cards-todo', 'user', 'read the README', ${now - 60});
    ${assistantRow(session, 'run-e2e-cards-todo', [
      { id: 'call-todo', name: 'session_todo', args: { action: 'update' } },
    ], now - 50)}
    ${toolRow(session, 'run-e2e-cards-todo', 'call-todo', 'session_todo', { v: 1, tool: 'session_todo', status: 'completed', action: 'Updating todo' }, now - 45)}
    ${event(session, 'run-e2e-cards-todo', 'e2e-cards-plan-updated', 'plan_updated', {
      title: 'Updated Plan',
      completed: 0,
      total: 1,
      items: [{ id: '1', content: '读 README', status: 'in_progress' }],
    }, (now - 44) * 1000)}
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const main = page.locator('.chat-shell main')
  // The engine names the card "Updated Plan"; a Chinese interface says 更新待办.
  await expect(main).toContainText('更新待办')
  await expect(main).toContainText('读 README')
  expect(await main.innerText()).not.toContain('Updated Plan')
  await shot(page, 'message-cards-todo')
})

test('the agent’s questions come one screen at a time, behind tabs', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-ask')
  const now = Math.floor(Date.now() / 1000)
  const actionId = 'act-e2e-cards-ask'
  // Two questions, the second one multi-select — the shape the terminal's
  // overlay draws tabs, arrows and a Submit chip for.
  sqlite(`
    INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
      VALUES('${actionId}', '${session}', 'user_interaction', 'pending', '${sqlJson({
        questions: [
          {
            id: '交付方式',
            header: '交付方式',
            prompt: '这次改动怎么交付？',
            options: [
              { id: 'design', label: '设计方案并开发实施', description: '先写设计再动手' },
              { id: 'direct', label: '直接改' },
            ],
            allow_multiple: false,
            allow_other: true,
          },
          {
            id: '修改范围',
            header: '修改范围',
            prompt: '要动哪些范围？',
            options: [
              { id: 'tui', label: 'TUI' },
              { id: 'web', label: 'Web' },
            ],
            allow_multiple: true,
            allow_other: false,
          },
        ],
      })}', ${now - 60}, ${now - 60});
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const card = page.locator('[data-testid="pending-question"]')
  await expect(card).toBeVisible()

  // One chip per question, all unanswered, plus the Submit chip and the arrows
  // — the terminal's bar, drawn over one question at a time.
  const tab = (i: number) => card.locator(`[data-testid="ask-tab-${i}"]`)
  await expect(tab(0)).toContainText('☐ 交付方式')
  await expect(tab(0)).toHaveAttribute('data-answered', 'false')
  await expect(tab(1)).toContainText('☐ 修改范围')
  await expect(card.locator('[data-testid="ask-tab-submit"]')).toBeVisible()
  // Only the first question is on screen: the second one is behind its chip.
  await expect(card).toContainText('这次改动怎么交付？')
  expect(await card.innerText()).not.toContain('要动哪些范围？')
  await shot(page, 'message-cards-ask-tabs')

  // Answering the first question ticks its chip and moves on, the way the
  // overlay's Enter does.
  await card.locator('[data-testid="ask-option"]').first().click()
  await expect(tab(0)).toHaveAttribute('data-answered', 'true')
  await expect(card).toContainText('要动哪些范围？')

  // The multi-select question only toggles, so the answers are reviewed before
  // they are sent — what was picked, then the one decision that sends it.
  await card.locator('[data-testid="ask-option"]').first().click()
  await card.locator('[data-testid="ask-tab-submit"]').click()
  await expect(card.locator('[data-testid="ask-review"]')).toBeVisible()
  await expect(card.locator('[data-testid="ask-review"]')).toContainText('设计方案并开发实施')
  await expect(card.locator('[data-testid="ask-review"]')).toContainText('TUI')

  const answer = page.waitForRequest((req) => req.url().includes(`/api/actions/${actionId}/answer`) && req.method() === 'POST')
  await card.locator('[data-testid="ask-submit"]').click()
  // The payload is the protocol every surface already spoke: one entry per
  // question, its id and the options picked.
  expect((await (await answer).postDataJSON())?.answers).toEqual([
    { question_id: '交付方式', option_ids: ['design'] },
    { question_id: '修改范围', option_ids: ['tui'] },
  ])
  await expect(page.locator('[data-testid="pending-question"]')).toHaveCount(0, { timeout: 30_000 })
  await shot(page, 'message-cards-ask-answered')
})

// A header has no length cap (the tool's schema declares none), and the tab
// chip is the only place the card shows one. The chip may shrink below its own
// content and break a header with no space in it, so a long one wraps inside
// the tab row instead of running past the card's edge.
test('a header too long for the tab row wraps inside its chip', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-ask-long-header')
  const now = Math.floor(Date.now() / 1000)
  const actionId = 'act-e2e-cards-ask-long-header'
  // No spaces anywhere: the worst case for wrapping, and the one that used to
  // spill out of the card.
  const header = 'AVeryLongHeaderWithoutAnySpacesToBreakAtAll'.repeat(3)
  sqlite(`
    INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
      VALUES('${actionId}', '${session}', 'user_interaction', 'pending', '${sqlJson({
        questions: [
          {
            id: header,
            header,
            prompt: '唯一的提问',
            options: [{ id: 'a', label: 'A' }, { id: 'b', label: 'B' }],
            allow_multiple: false,
            allow_other: true,
          },
        ],
      })}', ${now - 60}, ${now - 60});
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const card = page.locator('[data-testid="pending-question"]')
  await expect(card).toBeVisible()

  const chip = card.locator('[data-testid="ask-tab-0"]')
  await expect(chip).toContainText(header)

  const nav = card.locator('[data-testid="ask-tabs-nav"]')
  const chipBox = await chip.boundingBox()
  const navBox = await nav.boundingBox()
  if (!chipBox || !navBox) throw new Error('the tab row must be laid out')

  // Inside the row it sits in, wrapping onto more than the one line a chip
  // takes at 22px — and with nothing clipped inside the chip either.
  expect(chipBox.x + chipBox.width).toBeLessThanOrEqual(navBox.x + navBox.width + 1)
  expect(chipBox.height).toBeGreaterThan(30)
  expect(await chip.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  await shot(page, 'message-cards-ask-long-header')
})

// The card's footer prints Esc; this is Esc, on the real page, through the real
// gateway: the key sends the engine the `cancel` decision the terminal's overlay
// returns (POST /api/actions/:id/approve with decision cancel), so a question
// nobody will answer stops parking the run. The footer also prints ←/→ — those
// are the same session's card, so the arrows are proven here too.
test('Esc on a question card cancels the question the way the footer says it does', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-ask-esc')
  const now = Math.floor(Date.now() / 1000)
  const actionId = 'act-e2e-cards-ask-esc'
  // Two questions, so the arrows have somewhere to go before the Esc.
  sqlite(`
    INSERT INTO fb_actions(id, session_id, kind, status, payload_json, created_at, updated_at)
      VALUES('${actionId}', '${session}', 'user_interaction', 'pending', '${sqlJson({
        questions: [
          {
            id: '交付方式',
            header: '交付方式',
            prompt: '这次改动怎么交付？',
            options: [{ id: 'design', label: '设计方案并开发实施' }, { id: 'direct', label: '直接改' }],
            allow_multiple: false,
            allow_other: true,
          },
          {
            id: '修改范围',
            header: '修改范围',
            prompt: '要动哪些范围？',
            options: [{ id: 'tui', label: 'TUI' }, { id: 'web', label: 'Web' }],
            allow_multiple: false,
            allow_other: true,
          },
        ],
      })}', ${now - 60}, ${now - 60});
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const card = page.locator('[data-testid="ask-card"]')
  await expect(card).toBeVisible()
  await expect(card).toContainText('这次改动怎么交付？')

  // ←/→ move a question, as the footer's "点标签或 ←/→ 切题" promises.
  await card.press('ArrowRight')
  await expect(card).toContainText('要动哪些范围？')
  await card.press('ArrowLeft')
  await expect(card).toContainText('这次改动怎么交付？')

  // Esc cancels the question: the decision the engine understands, not a
  // dismissed card the run would keep waiting on.
  const cancelled = page.waitForRequest((req) =>
    req.url().includes(`/api/actions/${actionId}/approve`) && req.method() === 'POST')
  await card.press('Escape')
  expect((await (await cancelled).postDataJSON())?.decision).toBe('cancel')
  await expect(page.locator('[data-testid="pending-question"]')).toHaveCount(0, { timeout: 30_000 })
  await shot(page, 'message-cards-ask-escaped')
})

test('an answered question card keeps the question and the answer, and its head says only that the user was asked', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-ask-done')
  const now = Math.floor(Date.now() / 1000)
  // What the engine's ask facts carry for a finished question card: the
  // question in its own words, then the answer — never the question's header,
  // which is only a lookup key.
  const askFacts = {
    v: 1, tool: 'user_interaction', status: 'completed', action: 'Asked user',
    result: {
      ask: {
        questions: [
          { header: '交付方式', question: '这次改动怎么交付？' },
          { header: '修改范围', question: '要动哪些范围？' },
        ],
        answers: [
          { header: '交付方式', selections: ['设计方案并开发实施'] },
          { header: '修改范围', selections: ['TUI'] },
        ],
      },
    },
  }
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-cards-ask-done', '${session}', 'ask me', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-cards-ask-done', 'user', 'ask me', ${now - 60});
    ${assistantRow(session, 'run-e2e-cards-ask-done', [
      { id: 'call-ask', name: 'user_interaction', args: { questions: [] } },
    ], now - 50)}
    ${toolRow(session, 'run-e2e-cards-ask-done', 'call-ask', 'user_interaction', askFacts, now - 45)}
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await openTurnFold(page)
  await expect(headers(page)).toHaveCount(1)
  // The head carries the verb alone, in the interface's own language — the
  // questions are the body's business.
  await expect(headers(page).first()).toContainText(/询问用户/)
  expect(await headers(page).first().innerText()).not.toContain('交付方式')

  // A settled question card is drawn open: the answer is the point of the
  // card, so it is not hidden behind a click (prototype :3113).
  const main = page.locator('.chat-shell main')
  await expect(page.locator('[data-testid="ask-done"]')).toBeVisible()
  await expect(main).toContainText('这次改动怎么交付？')
  await expect(main).toContainText('→ 设计方案并开发实施')
  await expect(main).toContainText('要动哪些范围？')
  await expect(main).toContainText('→ TUI')
  // A header is a lookup key, not display copy.
  const text = await main.innerText()
  expect(text).not.toContain('交付方式')
  expect(text).not.toContain('修改范围')
  await shot(page, 'message-cards-ask-decided')
})

// A shell card's body is the result only (plan 137): the streams as rows,
// stderr red, the exit on the head, the truncation footer with the eye that
// opens the whole output in the drawer — and an edit's card opens with the
// unified diff rows. The rows are seeded in the engine's own card format
// (formatShellStep / turnDiffSection), so the gateway reads the same facts
// back a live card would carry.
test('a tool with no card of its own lists its answer, never the JSON it arrived in', async ({ page }) => {
  test.info().setTimeout(180_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  // Replay: the card facts each call leaves behind (plan 521E) — a roster, a
  // sent message, a tool this build has no card for, and a web search's
  // results — and never the JSON the model saw.
  const session = await seedProjectSession(page, 'message-cards-answers')
  const now = Math.floor(Date.now() / 1000)
  const rosterFacts = {
    v: 1, tool: 'peer_list', status: 'completed', action: 'Listed agents',
    result: {
      peers: {
        rows: [],
        peers: [{
          name: 'proj-99', kind: 'terminal', status: 'idle', cwd: '/work/proj',
          same_tree: true, active_ago: '20m', display: 'proj-99', mark: '99', tone: 1,
        }],
      },
    },
  }
  const peerSendFacts = {
    v: 1, tool: 'peer_send', status: 'completed', action: 'Sent a message to', target: 'proj-ff',
    result: {
      peers: {
        rows: [],
        send: {
          message: '还在改 open.go 第 146 行附近的 Close()\n大约 10 分钟',
          status: 'delivered', to: 'proj-ff', peer_status: 'busy', mark: 'ff', tone: 2,
        },
      },
    },
  }
  const sendFacts = {
    v: 1, tool: 'SendMessage', status: 'completed', action: 'Called', target: 'SendMessage',
    result: {
      generic: {
        rows: [
          { depth: 0, label: 'Success', value: 'true' },
          { depth: 0, label: 'Message', value: 'Resuming agent aacb0c9' },
        ],
      },
    },
  }
  const searchFacts = {
    v: 1, tool: 'web_search', status: 'completed', action: 'Searched', target: 'kimi caching',
    result: {
      web: {
        query: 'kimi caching',
        parsed: true,
        results: [{
          title: 'Context Caching 正式公测',
          url: 'https://platform.kimi.com/blog/posts/context-caching',
          snippet: 'Kimi caches a prefix.',
        }],
      },
    },
  }
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-answers', '${session}', 'who is around', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-answers', 'user', 'who is around', ${now - 60});
    ${assistantRow(session, 'run-e2e-answers', [
      { id: 'call-roster', name: 'peer_list', args: {} },
      { id: 'call-peer-send', name: 'peer_send', args: { to: 'proj-ff', message: '还在改 open.go 第 146 行附近的 Close()\n大约 10 分钟' } },
      { id: 'call-send', name: 'SendMessage', args: { to: 'aacb0c9' } },
      { id: 'call-search', name: 'web_search', args: { query: 'kimi caching' } },
    ], now - 50)}
    ${toolRow(session, 'run-e2e-answers', 'call-roster', 'peer_list', rosterFacts, now - 45)}
    ${toolRow(session, 'run-e2e-answers', 'call-peer-send', 'peer_send', peerSendFacts, now - 44, { to: 'proj-ff', message: '还在改 open.go 第 146 行附近的 Close()\n大约 10 分钟' })}
    ${toolRow(session, 'run-e2e-answers', 'call-send', 'SendMessage', sendFacts, now - 43)}
    ${toolRow(session, 'run-e2e-answers', 'call-search', 'web_search', searchFacts, now - 42)}
  `)
  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await openTurnFold(page)
  await expect(headers(page)).toHaveCount(4)
  for (let i = 0; i < 4; i += 1) await headers(page).nth(i).click()
  const main = page.locator('.chat-shell main')

  // peer_list is the machine's roster: an identity block, the agent's name,
  // its status in the reader's words, and where it works — never its JSON.
  const rosterCard = main.locator('[data-testid="peer-roster"]')
  await expect(rosterCard).toHaveCount(1)
  const rosterRow = rosterCard.locator('[data-testid="peer-roster-row"]')
  await expect(rosterRow).toHaveCount(1)
  await expect(rosterRow).toContainText('proj-99')
  await expect(rosterRow).toContainText('空闲')
  await expect(rosterRow).toContainText('终端 同目录 20 分钟前')
  await expect(rosterRow.locator('[data-testid="peer-mark"]')).toHaveText('99')

  // peer_send is the message that left, and what a busy recipient does with
  // it, on the recipient's own block.
  const sentCard = main.locator('[data-testid="peer-send"]')
  await expect(sentCard).toHaveCount(1)
  await expect(sentCard).toContainText('还在改 open.go 第 146 行附近的 Close()')
  await expect(sentCard).toContainText('大约 10 分钟')
  await expect(sentCard.locator('[data-testid="peer-send-foot"]')).toContainText('proj-ff')
  await expect(sentCard.locator('[data-testid="peer-send-foot"]')).toContainText('对方正忙，会在下一步读到')

  // Everything else keeps the generic reading: a migrated answer's fields, a
  // search's links.
  const answers = main.locator('[data-testid="tool-answer"]')
  await expect(answers).toHaveCount(2)
  // A migrated row's answer says one sentence to a person; its ids stay out of
  // the card.
  await expect(answers.nth(0)).toContainText('Resuming agent aacb0c9')
  await expect(answers.nth(0)).not.toContainText('aacb0c98b12b26520')
  // The head of a tool this build has no words for reads as a sentence in the
  // reader's language, with the tool's own name kept as its object.
  const migratedHead = page.locator('.tool-card').filter({ hasText: 'SendMessage' }).first()
  await expect(migratedHead.locator('[data-slot="collapsible-trigger"]')).toContainText(/已调用\s*SendMessage/)
  await expect(answers.nth(1).locator('a', { hasText: 'Context Caching 正式公测' })).toHaveAttribute('href', 'https://platform.kimi.com/blog/posts/context-caching')
  const replayed = await main.innerText()
  for (const leak of ['output:', '{"', '"self"', '"success"', 'Links: [', '"peer_status"']) expect(replayed).not.toContain(leak)
  // The last card has finished opening before the picture is taken.
  await expect(answers.nth(1).locator('a', { hasText: 'Context Caching 正式公测' })).toBeVisible()
  await page.waitForTimeout(400)
  await shot(page, 'message-cards-answers-replayed')

  // Live: the model calls a tool with no card of its own; the card lists its
  // answer as it lands and again after a reload.
  const live = await seedProjectSession(page, 'message-cards-answers-live')
  await page.goto(`/?session=${live}`, { waitUntil: 'networkidle' })
  await page.fill('textarea', `[[e2e:tool-call]]${JSON.stringify({ name: 'peer_list', arguments: {} })}\n\n谁在线？`)
  await page.press('textarea', 'Enter')
  const allow = main.locator('[data-testid="pending-decision-accept"]')
  await allow.or(main.locator('[data-testid="peer-roster"]')).or(page.getByText(process.env.E2E_REPLY_OK ?? 'E2E_REPLY_OK')).first().waitFor({ timeout: 60_000 })
  if (await allow.isVisible()) await allow.click()
  await expectAssistantReply(page)
  await openTurnFold(page)
  // Live and replayed, the card is the roster — an isolated machine may have
  // nobody to list, and its empty state is the roster's own sentence.
  const liveCard = page.locator('.tool-card').filter({ hasText: /列出|Listed agents|peer_list/ }).first()
  if (!(await liveCard.locator('[data-testid="peer-roster"]').isVisible())) await liveCard.locator('[data-slot="collapsible-trigger"]').click()
  await expect(liveCard.locator('[data-testid="peer-roster"]')).toBeVisible()
  expect(await liveCard.innerText()).not.toContain('output:')
  expect(await liveCard.innerText()).not.toContain('{"')
  await shot(page, 'message-cards-answers-live')
  await page.reload({ waitUntil: 'networkidle' })
  await openTurnFold(page)
  const reloaded = page.locator('.tool-card').filter({ hasText: /列出|Listed agents|peer_list/ }).first()
  if (!(await reloaded.locator('[data-testid="peer-roster"]').isVisible())) await reloaded.locator('[data-slot="collapsible-trigger"]').click()
  await expect(reloaded.locator('[data-testid="peer-roster"]')).toBeVisible()
  expect(await reloaded.innerText()).not.toContain('{"')
  await shot(page, 'message-cards-answers-live-reloaded')
})

test('a shell card shows only its output, and a truncated one opens the whole of it', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-shell')
  const now = Math.floor(Date.now() / 1000)
  const command = 'go vet -tags fts5 ./pkg/gateway/... && go test -tags fts5 ./pkg/gateway/... -run Session'
  // What the engine's card facts carry for a failed, truncated shell run: the
  // two streams, what the middle omitted, the exit and the retrieval id.
  const shellFacts = {
    v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: command, duration_ms: 1204,
    result: {
      shell: {
        stdout: 'ok  github.com/forebrain-harness/forebrain-harness/pkg/gateway\t1.204s\n',
        stderr: 'pkg/gateway/ws.go:81:15: too many arguments in call to ControlPlaneTokenFromRequest\n',
        exit_code: 1,
        stdout_omitted_bytes: 421888,
        stderr_omitted_bytes: 0,
        omitted_bytes: 0,
        retrieve_id: 31,
        spool_omitted_bytes: 0,
        files: [],
        notes: [],
      },
    },
  }
  const editFacts = {
    v: 1, tool: 'edit_file', status: 'completed', action: 'Edited', target: 'frontend/src/lib/api.ts', duration_ms: 40,
    result: {
      file: {
        path: 'frontend/src/lib/api.ts',
        diff: {
          path: 'frontend/src/lib/api.ts',
          added: 1,
          deleted: 1,
          unified_diff: [
            '--- frontend/src/lib/api.ts:before',
            '+++ frontend/src/lib/api.ts:after',
            '@@ -39,2 +39,2 @@',
            ' export async function request(path: string, init: RequestInit = {}) {',
            '-  const headers: Record<string, string> = {}',
            '+  const headers: Record<string, string> = {}',
            '',
          ].join('\n'),
        },
      },
    },
  }
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('run-e2e-cards-shell', '${session}', 'check the gateway', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', 'run-e2e-cards-shell', 'user', 'check the gateway', ${now - 60});
    ${assistantRow(session, 'run-e2e-cards-shell', [
      { id: 'call-shell', name: 'shell', args: { command } },
      { id: 'call-edit', name: 'edit_file', args: { path: 'frontend/src/lib/api.ts' } },
    ], now - 50)}
    ${toolRow(session, 'run-e2e-cards-shell', 'call-shell', 'shell', shellFacts, now - 45, { command })}
    ${toolRow(session, 'run-e2e-cards-shell', 'call-edit', 'edit_file', editFacts, now - 44)}
  `)

  // The whole output lives behind the spool: the drawer's page reads it from
  // the tool-output route, answered here with a fixed text.
  const fullText = ['ok  pkg/gateway	0.012s', '--- FAIL: TestSession', Array.from({ length: 40 }, (_, i) => `log line ${i + 1}`).join('\n')].join('\n')
  await page.route(/\/api\/chat\/sessions\/.+\/tool-output\/31$/, async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ command, text: fullText, spool_omitted_bytes: 0 }),
    })
  })

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  await openTurnFold(page)
  await expect(headers(page)).toHaveCount(2)
  const shellCard = page.locator('.tool-card').nth(0)
  await headers(page).nth(0).click()
  const body = shellCard.locator('.tool-card-body')
  await expect(body).toBeVisible()

  // The body is the result only: none of the Markdown the card once rendered.
  const bodyText = await body.innerText()
  expect(bodyText).not.toContain('**shell**')
  expect(bodyText).not.toContain('input:')
  expect(bodyText).not.toContain('output:')
  expect(bodyText).not.toContain('stdout:')
  expect(bodyText).not.toContain('stderr:')
  expect(bodyText).not.toContain('sandbox_backend')
  expect(bodyText).not.toContain('"command"')

  // stdout is grey mono, the stderr row red (prototype .ol.err).
  await expect(body.locator('.ol').filter({ hasText: 'too many arguments' })).toHaveCSS('color', 'rgb(180, 35, 24)')

  // The output panel scrolls inside itself at the prototype's 360px bound.
  await expect(body.locator('.out-scroll')).toHaveCSS('max-height', '360px')

  // The non-zero exit rides the head, and the footer names what the middle
  // omitted with the eye beside it.
  await expect(headers(page).nth(0)).toContainText('退出码 1')
  await expect(body.locator('[data-testid="shell-foot"]')).toContainText('中间 412 KB 已省略')
  const eye = body.locator('[data-testid="shell-open-output"]')
  await expect(eye).toBeVisible()
  await eye.click()

  // The whole output opens as a document tab of the drawer.
  const drawer = page.locator('[data-testid="subagent-drawer"]')
  await expect(drawer).toBeVisible()
  await expect(drawer.locator('.subagent-drawer-tab[data-testid^="doc-tab-"]')).toContainText('输出 go vet')
  const doc = drawer.locator('[data-testid="tool-doc-output"]')
  await expect(doc).toBeVisible()
  await expect(doc.locator('pre')).toContainText('log line 40')
  await shot(page, 'message-cards-shell-body')

  // The edit's card opens with the unified diff rows, the added one
  // announced for screen readers.
  await headers(page).nth(1).click()
  const editBody2 = page.locator('.tool-card').nth(1).locator('.tool-card-body')
  await expect(editBody2.locator('[data-testid="diff-block"]')).toBeVisible()
  await expect(editBody2.locator('.dr.add')).toHaveCount(1)
  await expect(editBody2.locator('.dr.del')).toHaveCount(1)
  // The rows announce themselves for screen readers: 新增 / 删除.
  await expect(editBody2.locator('.sr-only').filter({ hasText: '新增' })).toHaveCount(1)
  await expect(editBody2.locator('.sr-only').filter({ hasText: '删除' })).toHaveCount(1)
  await shot(page, 'message-cards-edit-diff')
})

/**
 * Plan 563: one real user prompt owns one conversation turn on the real page.
 * A same-run peer letter and two assistant rows of one run fold into one turn;
 * only the settled last answer stays in the reader's column.
 */
test('one prompt owns one fold: a same-run peer letter and two answers land in one turn', async ({ page }) => {
  test.info().setTimeout(120_000)
  await page.addInitScript(() => localStorage.setItem('forebrain-locale', 'zh'))
  await signIn(page)

  const session = await seedProjectSession(page, 'message-cards-turn')
  const now = Math.floor(Date.now() / 1000)
  const runId = 'run-e2e-turn'
  const envelope = `<cross-session-message from="uds:/tmp/forebrain-e2e.sock" from-name="reviewer-9" from-mode="prompting">\n评审意见\n</cross-session-message>`
  const peerParts = JSON.stringify([{ type: 'is_meta' }, { type: 'origin', kind: 'peer' }])
  sqlite(`
    INSERT INTO fb_runs (id, session_id, input_text, status, created_at, updated_at)
      VALUES ('${runId}', '${session}', 'redesign the cards', 'done', ${now - 60}, ${now - 60});
    INSERT INTO fb_messages(session_id, run_id, role, content, created_at)
      VALUES('${session}', '${runId}', 'user', 'redesign the cards', ${now - 60});
    ${saidRow(session, runId, '中间汇报', now - 50)}
    INSERT INTO fb_messages(session_id, run_id, role, content, parts, created_at)
      VALUES('${session}', '${runId}', 'user', '${sqlText(envelope)}', '${sqlText(peerParts)}', ${now - 40});
    ${saidRow(session, runId, '最终答复', now - 30)}
  `)

  await page.goto(`/?session=${session}`, { waitUntil: 'networkidle' })
  const fold = page.locator('.chat-shell main [data-testid="activity-fold"]')
  await expect(fold).toHaveCount(1)
  // The peer letter is a descendant of the fold's activity line.
  await expect(fold.locator('.activity-line [data-testid^="peer-message-"]')).toHaveCount(1)
  // Only the settled final answer is outside the fold.
  const answers = page.locator('.chat-shell main .turn-answer')
  await expect(answers).toHaveCount(1)
  await expect(answers.first()).toContainText('最终答复')
  await expect(page.locator('.chat-shell main [data-testid="activity-fold"] .turn-answer')).toHaveCount(0)
  await shot(page, 'message-cards-turn-containment')
})
