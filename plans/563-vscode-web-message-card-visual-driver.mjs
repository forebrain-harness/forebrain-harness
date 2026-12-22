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
const projectRoot = '/Users/example/workspace/forebrain-harness'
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

// ---- fixtures --------------------------------------------------------------

const deliveredPath = `${projectRoot}/editors/vscode/webview/src/App.vue`
const artifact = (extra = {}) => ({
  sessionId: 's-1', id: 'art-1', runId: 'r1', origin: 'model', name: 'App.vue',
  title: 'App.vue', kind: 'text', preview: 'text', size: 1280, missing: false,
  changed: false, path: deliveredPath, downloadUrl: '/api/artifact/art-1?disposition=attachment',
  contentUrl: '/api/artifact/art-1?disposition=inline', ...extra,
})
const prose = (id, text) => ({ kind: 'assistant', id, text, open: false })
const thinking = (id, text) => ({ kind: 'thinking', id, text, open: false, startedAt: 0, durationMs: 300 })
const shellTool = (stepId) => ({
  kind: 'tool', id: `to-${stepId}`, step: {
    stepId, toolName: 'shell', status: 'success',
    cardFacts: {
      v: 1, tool: 'shell', status: 'success', action: 'Ran', target: 'ls',
      result: {
        shell: {
          stdout: 'ok', stderr: '', exitCode: 0,
          stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
          retrieveId: 0, spoolOmittedBytes: 0, files: [], notes: [],
        },
      },
    },
  },
})
const turnDiff = (filePath) => ({
  path: filePath, summary: filePath, status: 'updated', added: 2, deleted: 1,
  hunks: [{
    old_start: 1, new_start: 1, lines: [
      { kind: 'del', old_no: 1, text: 'const oldColor = "#FDA29B"' },
      { kind: 'add', new_no: 1, text: 'const nextColor = "var(--forebrain-text)"' },
      { kind: 'ctx', old_no: 2, new_no: 2, text: 'export {}' },
    ],
  }],
})

/** The baseline fixture: one prompt, two assistant fragments of one run, a
 *  peer letter, a turn diff and one delivered file. */
const baselineMessages = [
  { id: 'u1', rowId: 10, role: 'user', content: '请重新设计消息卡', attachments: [] },
  { id: 'a1', rowId: 11, role: 'assistant', runId: 'r1', content: '中间汇报', blocks: [
    thinking('t1', '先检查层级。'),
    prose('as1', '中间汇报'),
  ] },
  { id: 'p1', rowId: 12, role: 'user', runId: 'r1', origin: 'peer', beginsConversationTurn: false,
    content: '', peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
  { id: 'a2', rowId: 13, role: 'assistant', runId: 'r1', content: '最终答复', completedNormally: true,
    workedDurationMs: 12000, runFinishedAt: Date.now(), artifacts: [artifact()], blocks: [
      thinking('t2', '再检查最终答复。'),
      prose('as2', '最终答复'),
    ], turnDiffs: [turnDiff(deliveredPath)] },
]

// ---- in-page helpers -------------------------------------------------------

async function mountThread(page, { messages, props = {} }) {
  return page.evaluate(async ({ messages, props }) => {
    const vue = await import('/node_modules/.vite/deps/vue.js')
    const { default: ThreadView } = await import('/src/components/ThreadView.vue')
    if (window.__app) window.__app.unmount()
    document.body.innerHTML = '<div id="fixture" class="wv-app"><div id="thread"></div></div>'
    // A ref holds the messages so a scenario can prepend a page in place and
    // watch the same component instances keep their state.
    const list = vue.ref(messages)
    window.__messages = list
    let reactiveProps = { ...props }
    delete reactiveProps.sessionArtifacts
    if (props.sessionArtifacts) {
      const artifacts = vue.ref(props.sessionArtifacts)
      window.__artifacts = artifacts
    }
    const app = vue.createApp({ render: () => vue.h(ThreadView, {
      messages: list.value,
      ...(props.sessionArtifacts ? { sessionArtifacts: window.__artifacts.value } : {}),
      sessionId: 's-1',
      isStreaming: false,
      activeRunId: '',
      planPending: false,
      error: null,
      historyLoading: false,
      historyError: null,
      scope: {},
      projectRoot: '/Users/example/workspace/forebrain-harness',
      projectType: 'coding',
      sessionArtifacts: window.__artifacts ? window.__artifacts.value : [],
      subagentCallTasks: new Map(),
      now: Date.now(),
      onOpenDeliverable: (a) => window.__events.push(['open-deliverable', a?.name ?? '']),
      onOpenAgent: (id) => window.__events.push(['open-agent', id]),
      onOpenDoc: (tab) => window.__events.push(['open-doc', tab?.id ?? '']),
      onChoose: (_message, value) => window.__events.push(['choose', value]),
      ...reactiveProps,
    }) })
    app.directive('tip', { mounted() {} })
    app.mount('#thread')
    window.__app = app
    await new Promise(resolve => setTimeout(resolve, 900))
  }, { messages, props })
}

async function structureOf(page) {
  return page.evaluate(() => {
    const folds = [...document.querySelectorAll('[data-testid="activity-fold"]')]
    const answers = [...document.querySelectorAll('.turn-answer')]
    const inside = element => Boolean(element?.closest('.activity-line')?.closest('.activity-fold'))
    const inClosedFold = element => {
      const fold = element?.closest('[data-testid="activity-fold"]')
      return Boolean(fold && !fold.classList.contains('is-open'))
    }
    return {
      turnCount: document.querySelectorAll('.conversation-turn').length,
      foldCount: folds.length,
      foldStates: folds.map(fold => fold.getAttribute('data-state')),
      openFolds: folds.filter(fold => fold.classList.contains('is-open')).length,
      foldedAnswers: answers.filter(inside).length,
      outsideAnswers: answers.filter(a => !inside(a)).map(a => a.textContent),
      peerInside: inside(document.querySelector('[data-testid^="peer-message-"]')),
      peerCount: document.querySelectorAll('[data-testid^="peer-message-"]').length,
      deliveryInside: inside(document.querySelector('[data-testid="peer-delivery-card"]')),
      processInside: inside(document.querySelector('[data-testid="process-exit-card"]')),
      processCount: document.querySelectorAll('[data-testid="process-exit-card"]').length,
      diffInside: inside(document.querySelector('[data-testid="diff-view"]')),
      errorInside: inside(document.querySelector('[data-testid="run-error"]')),
      refusalInside: inside(document.querySelector('[data-testid="image-refused-notice"]')),
      noticeInside: inside(document.querySelector('[data-testid="thread-notice"]')),
      lifecycleNotice: [...document.querySelectorAll('[data-testid="turn-lifecycle-notice"]')].map(n => n.textContent),
      artifactOutside: (() => {
        const list = document.querySelector('[data-testid="artifact-list"]')
        return Boolean(list) && !inside(list)
      })(),
      artifactRows: document.querySelectorAll('[data-testid="artifact-card"]').length,
      artifactMore: Boolean(document.querySelector('[data-testid="artifact-list-more"]')),
      artifactLabels: [...document.querySelectorAll('[data-testid="artifact-card"] .m b')].map(n => n.textContent),
      actionRatios: [...document.querySelectorAll('.art')].map(art => {
        const actions = art.querySelector('.a')
        return actions ? actions.getBoundingClientRect().width / art.getBoundingClientRect().width : 1
      }),
      diffRGB: (() => {
        const body = document.querySelector('.fc-b')
        return body ? getComputedStyle(body).backgroundColor.match(/[\d.]+/g)?.map(Number).slice(0, 3) : null
      })(),
      diffPath: document.querySelector('.fc-p')?.textContent ?? '',
      diffSummary: document.querySelector('.diff-summary')?.textContent ?? '',
      diffSummaryTransform: (() => {
        const node = document.querySelector('.diff-summary')
        return node ? getComputedStyle(node).textTransform : ''
      })(),
      closedWithoutInert: folds.filter(fold => !fold.classList.contains('is-open')
        && !fold.querySelector('.fold-b')?.hasAttribute('inert')).length,
      openWithInert: folds.filter(fold => fold.classList.contains('is-open')
        && fold.querySelector('.fold-b')?.hasAttribute('inert')).length,
      hiddenInClosedFold: [...document.querySelectorAll('button, [href], input, select, textarea, [tabindex]')]
        .filter(node => inClosedFold(node)).length,
      overflowX: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      foldHandles: [...document.querySelectorAll('[data-testid="activity-fold-handle"]')].map(n => n.textContent),
      answerCount: answers.length,
      turnAnswerInOpenFold: answers.some(a => Boolean(a.closest('[data-testid="activity-fold"].is-open'))),
      pickerInside: inside(document.querySelector('[class*="picker"], [data-testid*="picker"]')),
      scrollButtonBackground: (() => {
        const button = document.querySelector('.conversation-scroll-button')
        return button ? getComputedStyle(button).backgroundColor : ''
      })(),
      pageBackground: getComputedStyle(document.body).backgroundColor,
      planDock: document.querySelectorAll('[data-testid="plan-approval-dock"]').length,
    }
  })
}

// ---- check bookkeeping -----------------------------------------------------

const failures = []
const evidence = {}
function check(scenario, condition, message) {
  if (!condition) failures.push(`${scenario}: ${message}`)
}

let browser
try {
  await waitForServer()
  browser = await chromium.launch({ channel: 'chrome', headless: true })
  const baseUrl = `http://127.0.0.1:${port}/`

  async function scenario(name, options, run) {
    const { viewport = { width: 460, height: 1180 }, theme = 'dark' } = options
    const page = await browser.newPage({ viewport, deviceScaleFactor: 1 })
    const runtimeErrors = []
    page.on('pageerror', error => runtimeErrors.push(error.message))
    await page.addInitScript(() => {
      window.acquireVsCodeApi = () => ({ postMessage() {}, getState() { return {} }, setState() {} })
      window.__events = []
    })
    await page.goto(baseUrl, { waitUntil: 'networkidle' })
    try {
      if (theme === 'dark') await page.evaluate(() => document.documentElement.classList.add('dark'))
      await run(page)
      check(name, runtimeErrors.length === 0, `runtime errors: ${runtimeErrors.join(' | ')}`)
    } catch (error) {
      failures.push(`${name}: scenario threw: ${error.message}`)
    } finally {
      await page.screenshot({ path: path.join(out, `${name}.png`), fullPage: true })
      await page.close()
    }
  }

  // 1 ── the baseline gate, unchanged from the plan's recorded red output.
  await scenario('baseline-closed-dark', { viewport: { width: 460, height: 1180 } }, async (page) => {
    await mountThread(page, { messages: baselineMessages, props: { sessionArtifacts: [artifact()] } })
    const s = await structureOf(page)
    evidence['baseline-closed-dark'] = s
    check('baseline', s.foldCount === 1, `expected one fold for one prompt, got ${s.foldCount}`)
    check('baseline', s.outsideAnswers.length === 1 && s.outsideAnswers[0]?.includes('最终答复'),
      `expected only the final answer outside, got ${JSON.stringify(s.outsideAnswers)}`)
    check('baseline', s.peerInside, 'peer letter is outside the activity fold')
    check('baseline', s.diffInside, 'turn diff is outside the activity fold')
    check('baseline', s.foldedAnswers === 0, 'final answer is not the sole outside answer')
    check('baseline', s.artifactOutside, 'deliverable must remain outside the activity fold')
    check('baseline', s.artifactLabels[0] === 'editors/vscode/webview/src/App.vue' && !s.artifactLabels.some(l => l.includes('/Users/')),
      `in-project artifact path was not relativized: ${JSON.stringify(s.artifactLabels)}`)
    check('baseline', s.actionRatios.every(r => r < 0.8), `artifact actions still wrap to a full-width row (${JSON.stringify(s.actionRatios)})`)
    check('baseline', s.diffRGB && s.diffRGB.reduce((a, b) => a + b, 0) / 3 < 100, `dark diff surface is still light: ${JSON.stringify(s.diffRGB)}`)
    check('baseline', s.closedWithoutInert === 0, `${s.closedWithoutInert} closed folds contain focusable content without inert`)
    check('baseline', s.diffPath === 'editors/vscode/webview/src/App.vue', `diff path was not relativized: ${s.diffPath}`)
    check('baseline', ['Changes this turn', '本轮变更'].includes(s.diffSummary) && s.diffSummaryTransform === 'none',
      `diff heading is not the sentence-case turn heading: ${JSON.stringify(s.diffSummary)} / ${s.diffSummaryTransform}`)
    check('baseline', s.overflowX <= 0, `horizontal overflow: ${s.overflowX}px`)
    // Click the fold open, then the deliverable preview.
    await page.locator('[data-testid="activity-fold-handle"]').first().click()
    await page.waitForTimeout(250)
    const opened = await structureOf(page)
    evidence['baseline-open-dark'] = opened
    check('baseline', opened.openFolds === 1, 'fold did not open on click')
    check('baseline', opened.openWithInert === 0, 'an open fold is still inert')
    check('baseline', opened.hiddenInClosedFold === 0, 'open fold content is inert')
    await page.locator('[data-testid="artifact-preview"]').first().click()
    const events = await page.evaluate(() => window.__events)
    check('baseline', events.some(e => e[0] === 'open-deliverable'), 'artifact preview event was not emitted')
  })

  // 2 ── the same messages produced by the real conversationFromTranscript:
  // one run's assistant rows split by a same-run peer and process note.
  const fsPath = (rel) => `/@fs${path.join(root, rel)}`
  await scenario('transcript-same-run-peer-process', {}, async (page) => {
    await page.evaluate(async ({ projectRoot, chatStream }) => {
      const vue = await import('/node_modules/.vite/deps/vue.js')
      const { conversationFromTranscript } = await import(chatStream)
      const { default: ThreadView } = await import('/src/components/ThreadView.vue')
      if (window.__app) window.__app.unmount()
      document.body.innerHTML = '<div id="fixture" class="wv-app"><div id="thread"></div></div>'
      const messages = conversationFromTranscript([
        { id: 'u1', rowId: 1, role: 'user', content: 'redesign the cards' },
        { id: 'a1', rowId: 2, role: 'assistant', content: '中间汇报', runId: 'r1' },
        { id: 'p1', rowId: 3, role: 'user', content: '评审意见', origin: 'peer', peerFromName: 'reviewer', peerBody: '评审意见', runId: 'r1' },
        { id: 'x1', rowId: 4, role: 'user', content: 'note', origin: 'process', processExitBody: '`job` exited', processExitFailed: false, runId: 'r1' },
        { id: 'd1', rowId: 5, role: 'user', content: 'delivery note', origin: 'peer_status', peerReceipts: [{ name: 'reviewer', status: 'delivered', mark: 'rv', tone: 1 }], runId: 'r1' },
        { id: 'a2', rowId: 6, role: 'assistant', content: '最终答复', runId: 'r1' },
      ])
      const app = vue.createApp({ render: () => vue.h(ThreadView, {
        messages, sessionId: 's-1', isStreaming: false, activeRunId: '', planPending: false, error: null,
        historyLoading: false, historyError: null, scope: {}, projectRoot, projectType: 'coding',
        sessionArtifacts: [], subagentCallTasks: new Map(), now: Date.now(),
        onOpenDeliverable: (a) => window.__events.push(['open-deliverable', a?.name ?? '']),
      }) })
      app.directive('tip', { mounted() {} })
      app.mount('#thread')
      window.__app = app
      await new Promise(resolve => setTimeout(resolve, 900))
      window.__transcript = messages.map(m => [m.id, m.beginsConversationTurn, m.runId])
    }, { projectRoot, chatStream: fsPath('frontend/src/composables/useChatStream.ts') })
    const s = await structureOf(page)
    evidence['transcript-same-run-peer-process'] = { ...s, transcript: await page.evaluate(() => window.__transcript) }
    check('same-run', s.foldCount === 1, `same-run peer/process rows split the turn: ${s.foldCount} folds`)
    check('same-run', s.peerCount === 1 && s.peerInside, 'peer letter missing or outside the fold')
    check('same-run', s.processCount === 1 && s.processInside, 'process exit missing or outside the fold')
    check('same-run', s.deliveryInside, 'delivery note is outside the fold')
    check('same-run', s.outsideAnswers.length === 1 && s.outsideAnswers[0].includes('最终答复'), 'only the final answer may stay outside')
    const transcript = await page.evaluate(() => window.__transcript)
    check('same-run', transcript.find(r => r[0] === 'p1')?.[1] === false, 'the transcript did not mark the same-run peer row as a continuation')
    check('same-run', transcript.find(r => r[0] === 'a2')?.[1] === undefined, 'an assistant row must not carry the boundary field')
  })

  // 3 ── a process wake after a settled answer: a new implicit turn, the
  // previous answer never retracted, the new turn live and open.
  await scenario('process-wake-after-settled-answer', {}, async (page) => {
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'run the job' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'job started', completedNormally: true,
          runFinishedAt: '2026-12-22T07:00:00Z', workedDurationMs: 900, blocks: [prose('as1', 'job started')] },
        { id: 'x1', rowId: 3, role: 'user', origin: 'process', content: 'note', runId: 'r2', beginsConversationTurn: true,
          processExitBody: '`job` exited', processExitFailed: false },
        { id: 'a2', rowId: 4, role: 'assistant', runId: 'r2', content: '', blocks: [thinking('t2', 'checking the log'), prose('as2', 'checking the log')] },
      ],
      props: { activeRunId: 'r2' },
    })
    const s = await structureOf(page)
    evidence['process-wake-after-settled-answer'] = s
    check('process-wake', s.turnCount === 2, `expected two turns, got ${s.turnCount}`)
    check('process-wake', s.foldStates.length === 1 && s.foldStates[0] === 'running', `fold states: ${JSON.stringify(s.foldStates)}`)
    check('process-wake', s.openFolds === 1, 'only the live turn is open')
    check('process-wake', s.outsideAnswers.length === 1 && s.outsideAnswers[0].includes('job started'),
      `the settled answer was retracted or the live turn promoted one: ${JSON.stringify(s.outsideAnswers)}`)
    check('process-wake', s.processCount === 1 && s.processInside, 'the process note is not inside the woken turn')
  })

  // 4 ── an observer's live run (no local isStreaming): live from activeRunId.
  await scenario('observer-live-run', {}, async (page) => {
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'first' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'first answer', completedNormally: true, blocks: [prose('as1', 'first answer')] },
        { id: 'u2', rowId: 3, role: 'user', content: 'second' },
        { id: 'a2', rowId: 4, role: 'assistant', runId: 'r2', content: '', blocks: [thinking('t2', 'working'), prose('as2', 'working')] },
      ],
      props: { activeRunId: 'r2' },
    })
    const s = await structureOf(page)
    evidence['observer-live-run'] = s
    check('observer-live', s.turnCount === 2, `expected two turns, got ${s.turnCount}`)
    check('observer-live', s.foldStates.length === 1 && s.foldStates[0] === 'running' && s.openFolds === 1, `observer run is not live: ${JSON.stringify(s.foldStates)}`)
    check('observer-live', s.outsideAnswers.length === 1 && s.outsideAnswers[0].includes('first answer'), 'the live turn promoted an answer')
  })

  // 5 ── several assistant messages under one prompt (auto-continue run).
  await scenario('auto-continue-new-run', {}, async (page) => {
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'keep going' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'first part', completedNormally: true, blocks: [thinking('t1', 'first'), prose('as1', 'first part')] },
        { id: 'a2', rowId: 3, role: 'assistant', runId: 'r2', content: 'final part', completedNormally: true, blocks: [thinking('t2', 'second'), prose('as2', 'final part')] },
      ],
    })
    const s = await structureOf(page)
    evidence['auto-continue-new-run'] = s
    check('auto-continue', s.foldCount === 1, `a new run under one prompt split into ${s.foldCount} folds`)
    check('auto-continue', s.outsideAnswers.length === 1 && s.outsideAnswers[0].includes('final part'), `wrong outside answers: ${JSON.stringify(s.outsideAnswers)}`)
  })

  // 6 ── an unanswered picker keeps its fold open as awaiting.
  await scenario('unanswered-picker', {}, async (page) => {
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'switch' },
        { id: 'n1', rowId: 2, role: 'notice', content: 'choose one', picker: { command: 'agent', title: 'pick', items: [{ value: 'a', label: 'A' }, { value: 'b', label: 'B' }] } },
      ],
    })
    const s = await structureOf(page)
    evidence['unanswered-picker'] = s
    check('picker', s.foldStates[0] === 'awaiting', `picker fold state: ${s.foldStates[0]}`)
    check('picker', s.openFolds === 1, 'picker fold is closed')
    check('picker', s.noticeInside, 'picker is outside the fold')
    // Choosing still reaches the parent.
    const chooseButton = page.locator('.activity-fold button', { hasText: 'A' }).first()
    if (await chooseButton.count()) {
      await chooseButton.click()
      const events = await page.evaluate(() => window.__events)
      check('picker', events.some(e => e[0] === 'choose' && e[1] === 'a'), `choose event not emitted: ${JSON.stringify(events)}`)
    }
  })

  // 7 ── an anchored tool gate opens its fold and stays awaiting.
  await scenario('anchored-approval', {}, async (page) => {
    await page.evaluate(async ({ apiModule, pendingModule, actionsModule }) => {
      const vue = await import('/node_modules/.vite/deps/vue.js')
      const { default: ThreadView } = await import('/src/components/ThreadView.vue')
      const { setForebrainFetchTransport } = await import(apiModule)
      const { usePendingActions } = await import(actionsModule)
      const { PendingActionsKey } = await import(pendingModule)
      setForebrainFetchTransport(async (input) => {
        const url = String(input)
        if (url.includes('/api/actions')) {
          return new Response(JSON.stringify([
            { id: 'act-1', kind: 'approve_action', status: 'pending', tool_step_id: 'c1', payload_json: JSON.stringify({ command: 'rm -rf /tmp/x' }) },
          ]), { status: 200, headers: { 'content-type': 'application/json' } })
        }
        return new Response(JSON.stringify({ ok: true }), { status: 200 })
      })
      const store = usePendingActions({
        sessionId: vue.computed(() => 's-1'),
        version: vue.computed(() => 1),
        contextUsedPercent: vue.computed(() => 40),
      })
      await store.load()
      if (window.__app) window.__app.unmount()
      document.body.innerHTML = '<div id="fixture" class="wv-app"><div id="thread"></div></div>'
      const messages = [
        { id: 'u1', rowId: 1, role: 'user', content: 'clean up' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'working',
          blocks: [
            { kind: 'approval', id: 'ap0', actionId: 'act-1', toolStepId: 'c1', actionKind: 'approve_action', status: 'pending' },
            { kind: 'tool', id: 'to-c1', step: { stepId: 'c1', toolName: 'shell', status: 'awaiting_approval',
              cardFacts: { v: 1, tool: 'shell', status: 'awaiting approval', action: 'Running', target: 'rm -rf /tmp/x' } } },
          ] },
      ]
      const app = vue.createApp({ render: () => vue.h(ThreadView, {
        messages, sessionId: 's-1', isStreaming: false, activeRunId: 'r1', planPending: false, error: null,
        historyLoading: false, historyError: null, scope: {}, projectRoot: '', projectType: 'coding',
        sessionArtifacts: [], subagentCallTasks: new Map(), now: Date.now(),
      }) })
      app.provide(PendingActionsKey, store)
      app.directive('tip', { mounted() {} })
      app.mount('#thread')
      window.__app = app
      await new Promise(resolve => setTimeout(resolve, 900))
    }, {
      apiModule: fsPath('frontend/src/lib/api.ts'),
      pendingModule: fsPath('frontend/src/composables/providePendingActions.ts'),
      actionsModule: fsPath('frontend/src/composables/usePendingActions.ts'),
    })
    const s = await structureOf(page)
    evidence['anchored-approval'] = s
    check('anchored-approval', s.foldStates[0] === 'awaiting', `anchored gate fold state: ${s.foldStates[0]}`)
    check('anchored-approval', s.openFolds === 1, 'the awaiting fold is closed')
  })

  // 8 ── the three image-refusal kinds: unsupported and remembered error-open,
  // rejected follows the run and folds away once settled.
  for (const kind of ['unsupported', 'remembered', 'rejected']) {
    await scenario(`image-refusal-${kind}`, {}, async (page) => {
      await mountThread(page, {
        messages: [
          { id: 'u1', rowId: 1, role: 'user', content: 'look\n[Image #1]' },
          { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision-model', ...(kind === 'unsupported' ? {} : { kind }) }, runId: 'r1', beginsConversationTurn: false },
          { id: 'a1', rowId: 3, role: 'assistant', runId: 'r1', content: 'answered', completedNormally: true, blocks: [prose('as1', 'answered')] },
        ],
      })
      const s = await structureOf(page)
      evidence[`image-refusal-${kind}`] = s
      check(`refusal-${kind}`, s.refusalInside, 'refusal notice is outside the fold')
      const expected = kind === 'rejected' ? 'done' : 'error'
      check(`refusal-${kind}`, s.foldStates[0] === expected, `fold state ${s.foldStates[0]} != ${expected}`)
      check(`refusal-${kind}`, kind === 'rejected' ? s.openFolds === 0 : s.openFolds === 1,
        `open folds ${s.openFolds} for ${kind}`)
      if (kind === 'rejected') {
        // Open the fold and the model switch is offered where it can open.
        await page.locator('[data-testid="activity-fold-handle"]').first().click()
        await page.waitForTimeout(200)
        check(`refusal-${kind}`, await page.locator('[data-testid="image-refused-switch"]').count() === 0,
          'the VS Code panel exposed a model switch button it cannot open')
      }
    })
  }

  // 9 ── a failed turn opens as error and promotes no answer.
  await scenario('error-turn', {}, async (page) => {
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'go' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '', completedNormally: false,
          runFinishedAt: '2026-12-22T07:00:00Z', blocks: [prose('as1', '中间汇报'), { kind: 'error', id: 'e1', text: '网关断了' }] },
      ],
    })
    const s = await structureOf(page)
    evidence['error-turn'] = s
    check('error', s.foldStates[0] === 'error' && s.openFolds === 1, `error fold: ${JSON.stringify(s.foldStates)} open=${s.openFolds}`)
    check('error', s.answerCount === 0, 'a failed turn promoted an answer')
    check('error', s.errorInside, 'error card is outside the fold')
  })

  // 10 ── four delivered files: three rows plus the existing unfold control.
  await scenario('four-deliverables', {}, async (page) => {
    const files = [
      artifact({ id: 'art-1', name: 'a.ts', path: `${projectRoot}/src/a.ts` }),
      artifact({ id: 'art-2', name: 'b.ts', path: `${projectRoot}/src/b.ts` }),
      artifact({ id: 'art-3', name: 'c.ts', path: `${projectRoot}/src/c.ts` }),
      artifact({ id: 'art-4', name: 'd.ts', path: `${projectRoot}/src/d.ts` }),
    ]
    const messages = baselineMessages.map(m => (m.id === 'a2' ? { ...m, artifacts: [] } : m))
    await mountThread(page, { messages, props: { sessionArtifacts: files } })
    const s = await structureOf(page)
    evidence['four-deliverables'] = s
    check('four-files', s.artifactRows === 3, `expected three rows shown, got ${s.artifactRows}`)
    check('four-files', s.artifactMore, 'the unfold control is missing')
    check('four-files', s.artifactOutside, 'the delivery group is inside the fold')
    await page.locator('[data-testid="artifact-list-more"]').click()
    await page.waitForTimeout(150)
    check('four-files', await page.locator('[data-testid="artifact-card"]').count() === 4, 'unfolding did not show the fourth file')
  })

  // 11 ── delivered-file glyphs follow the filename suffix and kind.
  await scenario('deliverable-file-type-icons', {}, async (page) => {
    const specs = [
      ['App.vue', 'text'], ['config.json', 'text'], ['README.md', 'markdown'],
      ['notes.txt', 'text'], ['report.docx', 'document'], ['sheet.xlsx', 'spreadsheet'],
      ['deck.pptx', 'presentation'], ['manual.pdf', 'pdf'], ['photo.png', 'image'], ['bundle.zip', 'archive'],
    ]
    const files = specs.map(([name, kind], index) => artifact({
      id: `art-icon-${index}`, name, kind, path: `${projectRoot}/deliverables/${name}`,
    }))
    const messages = baselineMessages.map(m => (m.id === 'a2' ? { ...m, artifacts: files, turnDiffs: [] } : m))
    await mountThread(page, { messages })
    await page.locator('[data-testid="artifact-list-more"]').click()
    await page.waitForTimeout(150)
    const glyphs = await page.locator('.art-file-icon svg').evaluateAll(nodes => nodes.map(node => node.getAttribute('class') || ''))
    evidence['deliverable-file-type-icons'] = { glyphs }
    check('file-type-icons', glyphs.length === 10, `expected ten delivered rows, got ${glyphs.length}`)
    check('file-type-icons', new Set(glyphs).size >= 8, `file glyphs are still too uniform: ${JSON.stringify(glyphs)}`)
    for (const marker of ['file-code2', 'file-json2', 'book-open-text', 'file-text', 'file-type2', 'file-spreadsheet', 'presentation', 'book-text', 'file-image', 'file-archive']) {
      check('file-type-icons', glyphs.some(glyph => glyph.includes(marker)), `missing ${marker} glyph: ${JSON.stringify(glyphs)}`)
    }
  })

  // 12 ── long paths, a long diff and a long list keep their geometry.
  await scenario('long-paths', { viewport: { width: 320, height: 1180 } }, async (page) => {
    const deep = `${projectRoot}/editors/vscode/webview/src/components/very/deeply/nested/directory/structure/with/a/long/name/App.vue`
    await mountThread(page, {
      messages: [
        { id: 'u1', rowId: 1, role: 'user', content: 'long' },
        { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'done', completedNormally: true, workedDurationMs: 3000,
          runFinishedAt: Date.now(), artifacts: [artifact({ path: deep, name: 'App.vue' }), artifact({ id: 'art-2', path: '/opt/external/somewhere/else/report.pdf', name: 'report.pdf', kind: 'pdf' })],
          blocks: [prose('as1', 'done')], turnDiffs: [turnDiff(deep)] },
      ],
    })
    const s = await structureOf(page)
    evidence['long-paths'] = s
    check('long-paths', s.overflowX <= 0, `horizontal overflow at 320px: ${s.overflowX}px`)
    check('long-paths', s.artifactLabels[0] === 'editors/vscode/webview/src/components/very/deeply/nested/directory/structure/with/a/long/name/App.vue',
      `in-project deep path not relative: ${s.artifactLabels[0]}`)
    check('long-paths', s.artifactLabels[1] === '/opt/external/somewhere/else/report.pdf', `external path must stay absolute: ${s.artifactLabels[1]}`)
    check('long-paths', s.actionRatios.every(r => r < 0.8), `actions wrapped at 320px: ${JSON.stringify(s.actionRatios)}`)
  })

  // 12 ── the viewport matrix: dark and light at 320/360/460, no overflow.
  for (const theme of ['dark', 'light']) {
    for (const width of [320, 360, 460]) {
      await scenario(`matrix-${theme}-${width}`, { viewport: { width, height: 1100 }, theme }, async (page) => {
        await mountThread(page, { messages: baselineMessages, props: { sessionArtifacts: [artifact()] } })
        const s = await structureOf(page)
        evidence[`matrix-${theme}-${width}`] = { overflowX: s.overflowX, foldCount: s.foldCount }
        check(`matrix-${theme}-${width}`, s.overflowX <= 0, `horizontal overflow at ${width}px: ${s.overflowX}px`)
        check(`matrix-${theme}-${width}`, s.foldCount === 1, `fold count ${s.foldCount}`)
        if (theme === 'dark') {
          check(`matrix-${theme}-${width}`, s.diffRGB && s.diffRGB.reduce((a, b) => a + b, 0) / 3 < 100, `dark diff surface: ${JSON.stringify(s.diffRGB)}`)
        } else {
          check(`matrix-${theme}-${width}`, s.diffRGB && s.diffRGB.reduce((a, b) => a + b, 0) / 3 > 200, `light diff surface: ${JSON.stringify(s.diffRGB)}`)
        }
      })
    }
  }

  // 13 ── pagination prepend keeps the fold and the delivery list state.
  await scenario('pagination-prepend', {}, async (page) => {
    const later = [
      { id: 'u2', rowId: 10, role: 'user', content: 'second' },
      { id: 'a2', rowId: 11, role: 'assistant', runId: 'r2', content: 'two', completedNormally: true,
        workedDurationMs: 2000, runFinishedAt: Date.now(), blocks: [thinking('t2', 'x'), prose('as2', 'two')],
        artifacts: [artifact({ id: 'art-a', runId: 'r2', path: `${projectRoot}/a.ts`, name: 'a.ts' }),
          artifact({ id: 'art-b', runId: 'r2', path: `${projectRoot}/b.ts`, name: 'b.ts' }),
          artifact({ id: 'art-c', runId: 'r2', path: `${projectRoot}/c.ts`, name: 'c.ts' }),
          artifact({ id: 'art-d', runId: 'r2', path: `${projectRoot}/d.ts`, name: 'd.ts' })] },
    ]
    await mountThread(page, { messages: later, props: { sessionArtifacts: later[1].artifacts } })
    await page.locator('[data-testid="activity-fold-handle"]').first().click()
    await page.locator('[data-testid="artifact-list-more"]').click()
    await page.waitForTimeout(200)
    const before = await page.evaluate(() => ({
      open: document.querySelector('[data-testid="activity-fold"]')?.classList.contains('is-open'),
      rows: document.querySelectorAll('[data-testid="artifact-card"]').length,
    }))
    // Prepend an earlier page in place: the same app, the same components.
    const earlier = [
      { id: 'u1', rowId: 1, role: 'user', content: 'first' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'one', completedNormally: true, blocks: [prose('as1', 'one')] },
    ]
    const prepended = [...earlier, ...later]
    await page.evaluate((next) => { window.__messages.value = next }, prepended)
    await page.waitForTimeout(400)
    const after = await page.evaluate(() => {
      const folds = [...document.querySelectorAll('[data-testid="activity-fold"]')]
      return {
        turns: document.querySelectorAll('.conversation-turn').length,
        folds: folds.length,
        open: folds.some(f => f.classList.contains('is-open')),
        rows: document.querySelectorAll('[data-testid="artifact-card"]').length,
      }
    })
    evidence['pagination-prepend'] = { before, after }
    check('prepend', before.open === true && before.rows === 4, `pre-state: ${JSON.stringify(before)}`)
    check('prepend', after.turns === 2 && after.folds === 1, `expected two turns one fold after prepend, got ${JSON.stringify(after)}`)
    // The reader's opened fold and unfolded list survive the prepended page:
    // the turn keys did not drift, so nothing remounted.
    check('prepend', after.open === true, 'the open fold closed on prepend')
    check('prepend', after.rows === 4, `the unfolded delivery list collapsed on prepend: ${after.rows} rows`)
    const stable = await page.evaluate(async ({ prepended, turnsModule }) => {
      const { createConversationTurnProjector } = await import(turnsModule)
      const projector = createConversationTurnProjector()
      const keysOf = (messages) => projector.project(messages).flatMap(e => (e.kind === 'turn' ? [e.key] : []))
      const alone = keysOf(prepended.slice(2))
      const both = keysOf(prepended)
      return { alone, both }
    }, { prepended, turnsModule: fsPath('frontend/src/lib/conversationTurns.ts') })
    check('prepend', stable.both.length === 2 && stable.alone[0] === stable.both[1], `turn keys drifted on prepend: ${JSON.stringify(stable)}`)
  })

  // 14 ── tab order: closed-fold controls are skipped.
  await scenario('closed-fold-focus', {}, async (page) => {
    await mountThread(page, {
      messages: baselineMessages,
      props: { sessionArtifacts: [artifact()] },
    })
    const hidden = await structureOf(page)
    const inertClosed = await page.evaluate(() => [...document.querySelectorAll('.activity-fold:not(.is-open) .fold-b')].every(b => b.hasAttribute('inert')))
    check('focus', inertClosed, 'a closed fold content is not inert')
    // Walk the tab order and prove nothing inside a closed fold takes focus.
    await page.evaluate(() => document.body.focus())
    let focusedInsideClosed = false
    for (let i = 0; i < 25; i++) {
      await page.keyboard.press('Tab')
      const inside = await page.evaluate(() => {
        const active = document.activeElement
        const body = active?.closest?.('.fold-b')
        const fold = body?.closest('[data-testid="activity-fold"]')
        return Boolean(fold && !fold.classList.contains('is-open'))
      })
      if (inside) focusedInsideClosed = true
    }
    check('focus', !focusedInsideClosed, 'tab focus entered a closed fold')
    // Open the fold and the controls are tabbable again.
    await page.locator('[data-testid="activity-fold-handle"]').first().click()
    await page.waitForTimeout(250)
    const openInert = await page.evaluate(() => [...document.querySelectorAll('.activity-fold.is-open .fold-b')].every(b => !b.hasAttribute('inert')))
    check('focus', openInert, 'an open fold content is inert')
  })

  // 15 ── the projector cache with 300 settled turns and one live turn.
  await scenario('turn-cache-300', { viewport: { width: 460, height: 900 } }, async (page) => {
    const measured = await page.evaluate(async ({ turnsModule }) => {
      const { createConversationTurnProjector } = await import(turnsModule)
      const projector = createConversationTurnProjector()
      const settled = []
      for (let i = 0; i < 300; i++) {
        settled.push({ id: `u${i}`, rowId: i * 3 + 1, role: 'user', content: `prompt ${i}` })
        settled.push({
          id: `a${i}`, role: 'assistant', runId: `r${i}`, content: `answer ${i}`, completedNormally: true,
          blocks: [{ kind: 'assistant', id: `as${i}`, text: `answer ${i}`, open: false }],
        })
      }
      const liveHead = { id: 'live-u', rowId: 9001, role: 'user', content: 'live prompt' }
      let live = { id: 'live-a', runId: 'live-run', role: 'assistant', content: '', blocks: [{ kind: 'thinking', id: 't', text: 'x', open: false, startedAt: 0, durationMs: 1 }, { kind: 'assistant', id: 'as', text: 'streaming', open: false }] }
      const turnsOf = (entries) => entries.flatMap(e => (e.kind === 'turn' ? [e.turn] : []))
      const initial = turnsOf(projector.project([...settled, liveHead, live], { isStreaming: true }))
      const start = performance.now()
      let rebuilt = 0
      let sameSettled = 0
      for (let delta = 0; delta < 60; delta++) {
        live = { ...live, blocks: [{ kind: 'thinking', id: 't', text: 'x', open: false, startedAt: 0, durationMs: 1 }, { kind: 'assistant', id: 'as', text: `streaming ${delta}`, open: false }] }
        const turns = turnsOf(projector.project([...settled, liveHead, live], { isStreaming: true }))
        for (let i = 0; i < 300; i++) if (turns[i] === initial[i]) sameSettled++
        if (turns[300] !== initial[300]) rebuilt++
      }
      const elapsed = performance.now() - start
      return { turns: initial.length, sameSettled, expectedSame: 300 * 60, rebuilt, elapsedMs: elapsed }
    }, { turnsModule: fsPath('frontend/src/lib/conversationTurns.ts') })
    evidence['turn-cache-300'] = measured
    check('cache', measured.turns === 301, `expected 301 turns, got ${measured.turns}`)
    check('cache', measured.sameSettled === measured.expectedSame, `settled turn references were rebuilt: ${measured.sameSettled}/${measured.expectedSame}`)
    check('cache', measured.rebuilt === 60, `the live turn should rebuild on every delta: ${measured.rebuilt}/60`)
    // Then render the 300-turn transcript and stream 60 deltas into its live
    // turn: the settled folds keep their DOM nodes and no delta is a long task.
    const rendered = await page.evaluate(async () => {
      const vue = await import('/node_modules/.vite/deps/vue.js')
      const { default: ThreadView } = await import('/src/components/ThreadView.vue')
      const settled = []
      for (let i = 0; i < 300; i++) {
        settled.push({ id: `u${i}`, rowId: i * 3 + 1, role: 'user', content: `prompt ${i}` })
        settled.push({
          id: `a${i}`, role: 'assistant', runId: `r${i}`, content: `answer ${i}`, completedNormally: true,
          blocks: [
            { kind: 'thinking', id: `t${i}`, text: 'think', open: false, startedAt: 0, durationMs: 2 },
            { kind: 'assistant', id: `as${i}`, text: `answer ${i}`, open: false },
          ],
        })
      }
      const liveHead = { id: 'live-u', rowId: 9001, role: 'user', content: 'live prompt' }
      const makeLive = (n) => ({
        id: 'live-a', role: 'assistant', runId: 'live-run', content: '',
        blocks: [
          { kind: 'thinking', id: 't', text: 'x', open: false, startedAt: 0, durationMs: 1 },
          { kind: 'assistant', id: 'as', text: `streaming ${n}`, open: false },
        ],
      })
      const list = vue.ref([...settled, liveHead, makeLive(0)])
      document.body.innerHTML = '<div id="fixture" class="wv-app"><div id="thread"></div></div>'
      const app = vue.createApp({ render: () => vue.h(ThreadView, {
        messages: list.value, sessionId: 's-1', isStreaming: true, activeRunId: 'live-run', planPending: false, error: null,
        historyLoading: false, historyError: null, scope: {}, projectRoot: '', projectType: 'coding',
        sessionArtifacts: [], subagentCallTasks: new Map(), now: Date.now(),
      }) })
      app.directive('tip', { mounted() {} })
      const t0 = performance.now()
      app.mount('#thread')
      await new Promise(resolve => setTimeout(resolve, 400))
      const mountMs = performance.now() - t0
      const folds = [...document.querySelectorAll('[data-testid="activity-fold"]')]
      const firstSettledFold = folds[0]
      const lastSettledFold = folds[300]
      const longTasks = []
      let observer
      try {
        observer = new PerformanceObserver(list => { for (const entry of list.getEntries()) longTasks.push(Math.round(entry.duration)) })
        observer.observe({ entryTypes: ['longtask'] })
      } catch {}
      const d0 = performance.now()
      for (let delta = 1; delta <= 60; delta++) {
        list.value = [...settled, liveHead, makeLive(delta)]
        await new Promise(resolve => requestAnimationFrame(() => resolve()))
      }
      await new Promise(resolve => setTimeout(resolve, 100))
      const deltaMs = performance.now() - d0
      const foldsAfter = [...document.querySelectorAll('[data-testid="activity-fold"]')]
      if (observer) observer.disconnect()
      window.__app = app
      return {
        folds: folds.length,
        answered: document.querySelectorAll('.turn-answer').length,
        mountMs: Math.round(mountMs),
        deltaMs: Math.round(deltaMs),
        longTasks,
        sameNodes: firstSettledFold === foldsAfter[0] && lastSettledFold === foldsAfter[300],
        liveText: foldsAfter[300]?.textContent.includes('streaming 60'),
      }
    })
    evidence['turn-cache-300-render'] = rendered
    check('cache', rendered.folds === 301, `expected 301 folds rendered, got ${rendered.folds}`)
    check('cache', rendered.sameNodes, 'a settled fold was remounted during the live deltas')
    check('cache', rendered.longTasks.every(d => d < 100), `delta long tasks over 100ms: ${JSON.stringify(rendered.longTasks)}`)
    check('cache', rendered.liveText, 'the live fold did not receive the last delta')
  })

  // 16 ── the shared Web turn (ConversationTurn) at 760px with its model switch.
  await scenario('web-turn-760', { viewport: { width: 760, height: 1000 } }, async (page) => {
    await page.evaluate(async ({ turnComponent, turnsModule }) => {
      const vue = await import('/node_modules/.vite/deps/vue.js')
      const { default: ConversationTurn } = await import(turnComponent)
      const { createConversationTurnProjector } = await import(turnsModule)
      if (window.__app) window.__app.unmount()
      document.body.innerHTML = '<div id="fixture" class="wv-app" style="max-width:760px;padding:0 24px;box-sizing:border-box"><div id="thread"></div></div>'
      const messages = [
        { id: 'u1', rowId: 1, role: 'user', content: 'look\n[Image #1]' },
        { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision-model' }, runId: 'r1', beginsConversationTurn: false },
      ]
      const turn = createConversationTurnProjector().project(messages, {}).find(e => e.kind === 'turn').turn
      const app = vue.createApp({ render: () => vue.h(ConversationTurn, {
        turn, live: turn.live, sessionId: 's-1', scope: {}, projectRoot: '/Users/example/workspace/forebrain-harness', projectType: 'coding',
        deliverables: [], subagentCallTasks: new Map(), now: Date.now(), activeAgentId: '', canSwitchModel: true,
        onSwitchModel: () => window.__events.push(['switch-model']),
      }) })
      app.directive('tip', { mounted() {} })
      app.mount('#thread')
      window.__app = app
      await new Promise(resolve => setTimeout(resolve, 700))
    }, { turnComponent: fsPath('frontend/src/components/chat/ConversationTurn.vue'), turnsModule: fsPath('frontend/src/lib/conversationTurns.ts') })
    const s = await structureOf(page)
    evidence['web-turn-760'] = s
    check('web-turn', s.foldStates[0] === 'error' && s.openFolds === 1, `web refusal fold: ${JSON.stringify(s.foldStates)}`)
    check('web-turn', s.overflowX <= 0, `web turn overflows at 760px: ${s.overflowX}`)
    const switchButton = page.locator('[data-testid="image-refused-switch"]')
    check('web-turn', await switchButton.count() === 1, 'the web turn exposes no model switch')
    await switchButton.click()
    const events = await page.evaluate(() => window.__events)
    check('web-turn', events.some(e => e[0] === 'switch-model'), `switch-model not emitted: ${JSON.stringify(events)}`)
  })

  // 17 ── the scroll button keeps the page surface in the dark theme.
  await scenario('scroll-button-dark', { viewport: { width: 460, height: 500 } }, async (page) => {
    await page.evaluate(async () => {
      const vue = await import('/node_modules/.vite/deps/vue.js')
      const { default: ThreadView } = await import('/src/components/ThreadView.vue')
      if (window.__app) window.__app.unmount()
      document.body.innerHTML = '<div id="fixture" class="wv-app" style="height:100vh;display:flex;flex-direction:column"><div id="thread" style="flex:1;min-height:0;display:flex;flex-direction:column;overflow:hidden"></div></div>'
      const messages = []
      for (let i = 0; i < 12; i++) {
        messages.push({ id: `u${i}`, rowId: i * 2 + 1, role: 'user', content: `prompt ${i}` })
        messages.push({ id: `a${i}`, role: 'assistant', runId: `r${i}`, content: `answer ${i}`, completedNormally: true, blocks: [{ kind: 'assistant', id: `as${i}`, text: `answer ${i}`, open: false }] })
      }
      const app = vue.createApp({ render: () => vue.h(ThreadView, {
        messages, sessionId: 's-1', isStreaming: false, activeRunId: '', planPending: false, error: null,
        historyLoading: false, historyError: null, scope: {}, projectRoot: '', projectType: 'coding',
        sessionArtifacts: [], subagentCallTasks: new Map(), now: Date.now(),
      }) })
      app.directive('tip', { mounted() {} })
      app.mount('#thread')
      window.__app = app
      await new Promise(resolve => setTimeout(resolve, 600))
    })
    // Scroll away from the bottom so the button appears, then read its surface.
    await page.mouse.move(200, 200)
    await page.mouse.wheel(0, -2000)
    await page.waitForTimeout(600)
    const s = await structureOf(page)
    evidence['scroll-button-dark'] = { background: s.scrollButtonBackground, page: s.pageBackground }
    check('scroll-button', s.scrollButtonBackground !== '', 'the scroll button did not appear')
    check('scroll-button', s.scrollButtonBackground === s.pageBackground,
      `the scroll button is not on the page surface: ${s.scrollButtonBackground} vs ${s.pageBackground}`)
  })

  const report = { failures, evidence, screenshots: out }
  await writeFile(path.join(out, 'report.json'), JSON.stringify(report, null, 2))
  console.log(JSON.stringify({ failures, evidence: Object.keys(evidence), screenshots: out }, null, 2))
  if (failures.length) process.exitCode = 1
} finally {
  if (browser) await browser.close()
  server.kill('SIGTERM')
}
