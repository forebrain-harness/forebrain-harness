import { createRequire } from 'node:module'
import { spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const require = createRequire(path.join(root, 'frontend/package.json'))
const { chromium } = require('@playwright/test')
const out = process.env.PLAN563_OUT || '/tmp/forebrain-plan563'
const port = Number(process.env.PLAN563_PORT || 4174)
await mkdir(out, { recursive: true })

const server = spawn(path.join(root, 'frontend/node_modules/.bin/vite'), [
  '--host', '127.0.0.1', '--port', String(port), '--strictPort',
], { cwd: path.join(root, 'editors/vscode/webview'), stdio: ['ignore', 'pipe', 'pipe'] })
let serverLog = ''
let serverFailure = null
let readyUrl = ''
function inspectServerOutput() {
  const plain = serverLog.replace(/\x1b\[[0-9;]*m/g, '')
  const match = plain.match(/Local:\s+(http:\/\/127\.0\.0\.1:\d+\/)/)
  if (match) readyUrl = match[1]
}
server.stdout.on('data', chunk => { serverLog += String(chunk); inspectServerOutput() })
server.stderr.on('data', chunk => { serverLog += String(chunk); inspectServerOutput() })
server.once('error', error => { serverFailure = `spawn error: ${error.message}` })
server.once('exit', (code, signal) => { serverFailure = `Vite exited code=${code} signal=${signal}` })

async function waitForServer() {
  for (let i = 0; i < 100; i++) {
    if (serverFailure) throw new Error(`${serverFailure}\n${serverLog}`)
    // HTTP 200 alone is not readiness: an occupied port may belong to a stale
    // server. Only the URL printed by THIS spawned Vite child proves ownership.
    if (readyUrl) {
      try {
        const response = await fetch(readyUrl)
        if (response.ok) return
      } catch {}
    }
    await new Promise(resolve => setTimeout(resolve, 100))
  }
  throw new Error(`Vite did not start\n${serverLog}`)
}

let browser
try {
  await waitForServer()
  browser = await chromium.launch({ channel: 'chrome', headless: true })
  const page = await browser.newPage({ viewport: { width: 460, height: 1180 }, deviceScaleFactor: 1 })
  const runtimeErrors = []
  page.on('pageerror', error => runtimeErrors.push(error.message))
  await page.addInitScript(() => {
    window.acquireVsCodeApi = () => ({ postMessage() {}, getState() { return {} }, setState() {} })
  })
  await page.goto(`http://127.0.0.1:${port}/`, { waitUntil: 'networkidle' })
  await page.evaluate(async () => {
    const vue = await import('/node_modules/.vite/deps/vue.js')
    const { default: ThreadView } = await import('/src/components/ThreadView.vue')
    document.documentElement.classList.add('dark')
    document.body.innerHTML = '<div id="fixture" class="wv-app"><div id="thread"></div></div>'
    const projectRoot = '/Users/example/workspace/forebrain-harness'
    const deliveredPath = `${projectRoot}/editors/vscode/webview/src/App.vue`
    const artifact = {
      sessionId: 's-1', id: 'art-1', runId: 'r1', origin: 'model', name: 'App.vue',
      title: 'App.vue', kind: 'text', preview: 'text', size: 1280, missing: false,
      changed: false, path: deliveredPath, downloadUrl: '/api/artifact/art-1?disposition=attachment',
      contentUrl: '/api/artifact/art-1?disposition=inline',
    }
    const messages = [
      { id: 'u1', rowId: 10, role: 'user', content: '请重新设计消息卡', attachments: [] },
      { id: 'a1', rowId: 11, role: 'assistant', runId: 'r1', content: '中间汇报', blocks: [
        { kind: 'thinking', id: 't1', text: '先检查层级。', open: false, startedAt: 0, durationMs: 300 },
        { kind: 'assistant', id: 'as1', text: '中间汇报', open: false },
      ] },
      { id: 'p1', rowId: 12, role: 'user', runId: 'r1', origin: 'peer', beginsConversationTurn: false,
        content: '', peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
      { id: 'a2', rowId: 13, role: 'assistant', runId: 'r1', content: '最终答复', completedNormally: true,
        workedDurationMs: 12000, runFinishedAt: Date.now(), artifacts: [artifact], blocks: [
          { kind: 'thinking', id: 't2', text: '再检查最终答复。', open: false, startedAt: 0, durationMs: 400 },
          { kind: 'assistant', id: 'as2', text: '最终答复', open: false },
        ], turnDiffs: [{ path: deliveredPath, summary: deliveredPath, status: 'updated', added: 2, deleted: 1,
          hunks: [{ old_start: 1, new_start: 1, lines: [
            { kind: 'del', old_no: 1, text: 'const oldColor = "#FDA29B"' },
            { kind: 'add', new_no: 1, text: 'const nextColor = "var(--forebrain-text)"' },
            { kind: 'ctx', old_no: 2, new_no: 2, text: 'export {}' },
          ] }] }] },
    ]
    const app = vue.createApp({ render: () => vue.h(ThreadView, {
      messages, sessionId: 's-1', isStreaming: false, activeRunId: '', error: null,
      historyLoading: false, historyError: null, scope: {}, projectRoot, projectType: 'coding',
      sessionArtifacts: [artifact], subagentCallTasks: new Map(), now: Date.now(),
    }) })
    app.directive('tip', { mounted() {} })
    app.mount('#thread')
    await new Promise(resolve => setTimeout(resolve, 1200))
  })

  const failures = []
  const check = (condition, message) => { if (!condition) failures.push(message) }
  const structure = await page.evaluate(() => {
    const folds = [...document.querySelectorAll('[data-testid="activity-fold"]')]
    const answers = [...document.querySelectorAll('.turn-answer')]
    const peer = document.querySelector('[data-testid^="peer-message-"]')
    const diff = document.querySelector('[data-testid="diff-view"]')
    const artifact = document.querySelector('[data-testid="artifact-card"]')
    const inside = element => Boolean(element?.closest('.activity-line')?.closest('.activity-fold'))
    const art = document.querySelector('.art')
    const actions = document.querySelector('.art .a')
    const diffBody = document.querySelector('.fc-b')
    const rgb = diffBody ? getComputedStyle(diffBody).backgroundColor.match(/[\d.]+/g)?.map(Number).slice(0, 3) : null
    return {
      foldCount: folds.length,
      answerTexts: answers.map(node => node.textContent),
      peerInside: inside(peer), diffInside: inside(diff),
      answerOutside: answers.length === 1 && !inside(answers[0]),
      artifactOutside: artifact && !inside(artifact),
      artifactLabel: artifact?.querySelector('.m b')?.textContent || '',
      actionRatio: art && actions ? actions.getBoundingClientRect().width / art.getBoundingClientRect().width : 1,
      diffRGB: rgb,
      closedWithoutInert: folds.filter(fold => !fold.classList.contains('is-open') && !fold.querySelector('.fold-b')?.hasAttribute('inert')).length,
    }
  })
  check(structure.foldCount === 1, `expected one fold for one prompt, got ${structure.foldCount}`)
  check(structure.answerTexts.length === 1 && structure.answerTexts[0]?.includes('最终答复'),
    `expected only the final answer outside, got ${JSON.stringify(structure.answerTexts)}`)
  check(structure.peerInside, 'peer letter is outside the activity fold')
  check(structure.diffInside, 'turn diff is outside the activity fold')
  check(structure.answerOutside, 'final answer is not the sole outside answer')
  check(structure.artifactOutside, 'deliverable must remain outside the activity fold')
  check(structure.artifactLabel === 'editors/vscode/webview/src/App.vue' && !structure.artifactLabel.includes('/Users/'),
    `in-project artifact path was not relativized: ${structure.artifactLabel}`)
  check(structure.actionRatio < 0.8, `artifact actions still wrap to a full-width row (${structure.actionRatio})`)
  check(structure.diffRGB && structure.diffRGB.reduce((a, b) => a + b, 0) / 3 < 100,
    `dark diff surface is still light: ${JSON.stringify(structure.diffRGB)}`)
  check(structure.closedWithoutInert === 0, `${structure.closedWithoutInert} closed folds contain focusable content without inert`)
  check(runtimeErrors.length === 0, `runtime errors: ${runtimeErrors.join(' | ')}`)

  await page.screenshot({ path: path.join(out, 'thread-closed-dark.png'), fullPage: true })
  for (const handle of await page.locator('[data-testid="activity-fold-handle"]').all()) await handle.click()
  await page.waitForTimeout(250)
  await page.screenshot({ path: path.join(out, 'thread-open-dark.png'), fullPage: true })
  const report = { structure, runtimeErrors, failures, screenshots: out }
  await writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2))
  console.log(JSON.stringify(report, null, 2))
  if (failures.length) process.exitCode = 1
} finally {
  if (browser) await browser.close()
  server.kill('SIGTERM')
}
