import { describe, expect, it, beforeAll, afterAll, vi } from 'vitest'
import { effectScope, nextTick } from 'vue'

import { setLocale, t } from '@/locales'
import { headerLine } from '@/locales/toolHeader'
import { toCamelCase } from '@/lib/case'
import { parseForebrainSessionBoundMessage } from '@/lib/forebrainGatewayRuntime'
import { formatToolDurationMs } from '@/lib/duration'
import { artifactsOfPresentFiles, planArtifactOf } from '@/lib/artifacts'
import { forebrainApi, GatewayHttpError } from '@/lib/api'
import { createConversationTurnProjector } from '@/lib/conversationTurns'
import { lastSessionIdValue, persistLastSessionId } from '@/composables/useLastSession'
import { liveBatchExecution, sessionBindCount } from '@/lib/batchExecution'
import {
  applyAssistantRunEventMetadata,
  applyCompactionUpdate,
  appendGoalLine,
  conversationFromTranscript,
  continuesLiveActivityTurn,
  emptyContextRuntimeSignals,
  emptyPendingInputPreview,
  applyPlanUpdateToMessage,
  answeredAskEntriesFromFacts,
  cardFactsFrom,
  factsHeaderParts,
  cancelPendingToolBlocks,
  computeWorkedDurationMs,
  formatRetryCountdown,
  formatRuntimeStatusLabel,
  formatTransportRetryLine,
  formatWorkedDurationLabel,
  hasVisibleBlocks,
  imageBytesLabel,
  isHiddenRunRow,
  isSubagentDispatchTool,
  placeBeforeGateAnchor,
  previewFieldsFromMeta,
  subagentBlocksFromTranscript,
  subagentCallView,
  workedLineOf,
  workedLineText,
  skillCardTitle,
  thinkingBlockLabel,
  stepHoldsNoCard,
  stepShowsHeadOnly,
  stoppedCardSaysNothing,
  timelineBlockKey,
  toolStepFromPayload,
  toolStepFromRow,
  readableAnswerFrom,
  type CardFacts,
  type ChatMessage,
  type SubagentCall,
  type SubagentToolStep,
  type TimelineBlock,
  useChatStream,
} from './useChatStream'

class FakeChatWebSocket {
  static readonly CONNECTING = 0
  static readonly OPEN = 1
  static readonly CLOSING = 2
  static readonly CLOSED = 3
  static instances: FakeChatWebSocket[] = []

  readyState = FakeChatWebSocket.CONNECTING
  onopen: (() => void) | null = null
  onmessage: ((event: { data: string }) => void) | null = null
  onclose: (() => void) | null = null
  onerror: (() => void) | null = null
  sent: string[] = []

  constructor(readonly url: string) {
    FakeChatWebSocket.instances.push(this)
  }

  send(data: string) {
    this.sent.push(data)
  }

  close() {
    this.readyState = FakeChatWebSocket.CLOSED
    this.onclose?.()
  }

  open() {
    this.readyState = FakeChatWebSocket.OPEN
    this.onopen?.()
  }

  message(payload: unknown) {
    this.onmessage?.({ data: JSON.stringify(payload) })
  }
}

/** A moment today at the given wall clock, so a same-day stamp is asserted
 *  without freezing time: the stamp only grows a date once the day differs. */
function todayAt(hours: number, minutes: number): Date {
  const now = new Date()
  return new Date(now.getFullYear(), now.getMonth(), now.getDate(), hours, minutes, 0)
}

describe('useChatStream helpers', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))
  it('draws one card per compaction and moves it through its lifecycle', () => {
    let blocks: TimelineBlock[] = [{ kind: 'assistant', text: 'working on it', open: true }]
    blocks = applyCompactionUpdate(blocks, { compactionId: 'c1', patch: { status: 'running', percent: 0, tokensBefore: 182400 } })
    // The card closes the text streamed before it, as a tool call does.
    expect(blocks[0]).toMatchObject({ kind: 'assistant', open: false })
    expect(blocks[1]).toMatchObject({ kind: 'compaction', id: 'compaction:c1', compaction: { status: 'running', percent: 0 } })
    blocks = applyCompactionUpdate(blocks, { compactionId: 'c1', patch: { status: 'running', percent: 40, phase: 'summarizing' } })
    // A late, lower report never moves the bar backwards.
    blocks = applyCompactionUpdate(blocks, { compactionId: 'c1', patch: { status: 'running', percent: 12, phase: 'summarizing' } })
    expect(blocks).toHaveLength(2)
    expect(blocks[1]).toMatchObject({ compaction: { percent: 40, phase: 'summarizing', tokensBefore: 182400 } })
    blocks = applyCompactionUpdate(blocks, { compactionId: 'c1', patch: { status: 'done', percent: 100, tokensAfter: 12300, summary: 'checkpoint' } })
    expect(blocks[1]).toMatchObject({ compaction: { status: 'done', percent: 100, tokensBefore: 182400, tokensAfter: 12300, summary: 'checkpoint' } })
  })

  it('places a history compaction row in the turn it belongs to', () => {
    const rows = [
      { role: 'user', content: 'first question' },
      { role: 'assistant', content: 'first answer' },
      { role: 'compaction', content: '', compaction: { status: 'done', compactionId: 'c1', trigger: 'manual', tokensBefore: 900, tokensAfter: 100 } },
      { role: 'user', content: 'second question' },
      { role: 'compaction', content: '', compaction: { status: 'failed', compactionId: 'c2', trigger: 'auto', error: 'provider down' } },
      { role: 'assistant', content: 'second answer' },
    ]
    const conversation = conversationFromTranscript(rows)
    expect(conversation.map((m) => m.role)).toEqual(['user', 'assistant', 'assistant', 'user', 'assistant'])
    // A manual compaction between turns is a card of its own.
    expect(conversation[2].blocks).toEqual([
      { kind: 'compaction', id: 'compaction:c1', compaction: expect.objectContaining({ status: 'done', percent: 100 }) },
    ])
    // A pre-turn one opens the answer to the message it made room for.
    expect(conversation[4].blocks?.[0]).toMatchObject({ kind: 'compaction', compaction: { status: 'failed', error: 'provider down' } })
    expect(conversation[4].blocks?.[1]).toMatchObject({ kind: 'assistant', text: 'second answer' })
  })

  // A response that issued calls is written before its thinking: the calls are
  // flushed as they are dispatched, the thinking when its block closes. Live
  // drew the thinking first, and a reload drew it under the card.
  it('draws a call response’s thinking ahead of its cards, as live did', () => {
    const call = (id: string) => JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id, type: 'function', function: { name: 'read_file', arguments: '{}' } }] }])
    const rows = [
      { role: 'user', content: 'look' },
      { role: 'assistant', content: '', partsJson: call('read-1') },
      { role: 'reasoning', content: 'which file' },
      { role: 'tool', content: 'body', toolStepId: 'read-1' },
      { role: 'reasoning', content: 'it is fine' },
      { role: 'assistant', content: 'all good' },
    ]
    const blocks = conversationFromTranscript(rows)[1].blocks ?? []
    expect(blocks.map((block) => (block.kind === 'tool' ? `tool:${block.step.stepId}` : `${block.kind}:${'text' in block ? block.text : ''}`))).toEqual([
      'thinking:which file',
      'tool:read-1',
      'thinking:it is fine',
      'assistant:all good',
    ])
  })

  // A reasoning row written before the provider's zero-width characters were
  // cleaned holds a thinking block with nothing a reader can see: Kimi K3.1
  // behind the QKey relay streams a whole block as word joiners. The card it
  // drew was empty, so the row draws nothing at all.
  it('draws no thinking block for a row with nothing a reader can see', () => {
    const wordJoiner = String.fromCharCode(0x2060)
    const rows = [
      { role: 'user', content: 'look' },
      { role: 'reasoning', content: wordJoiner },
      { role: 'assistant', content: 'all good' },
    ]
    const blocks = conversationFromTranscript(rows)[1].blocks ?? []
    expect(blocks.map((block) => (block.kind === 'tool' ? `tool:${block.step.stepId}` : `${block.kind}:${'text' in block ? block.text : ''}`))).toEqual([
      'assistant:all good',
    ])
  })

  it('closes each run with its worked row, a run that said nothing included', () => {
    const rows = [
      { role: 'user', content: 'first', runId: 'r1' },
      { role: 'assistant', content: 'answer', runId: 'r1' },
      { role: 'worked', content: '', runId: 'r1', runStartedAt: '2026-10-03T09:00:00Z', runFinishedAt: '2026-10-03T09:00:05Z', workedDurationMs: 5000, firstTokenMs: 1200, planDone: 1, planTotal: 2 },
      // A run that failed before it said anything: its message, then its line.
      { role: 'user', content: 'second', runId: 'r2' },
      { role: 'worked', content: '', runId: 'r2', runStartedAt: '2026-10-03T09:01:00Z', runFinishedAt: '2026-10-03T09:01:02Z', workedDurationMs: 2000 },
      { role: 'user', content: 'third' },
    ]
    const conversation = conversationFromTranscript(rows)
    expect(conversation.map((m) => `${m.role}:${m.content}`)).toEqual(['user:first', 'assistant:answer', 'user:second', 'assistant:', 'user:third'])
    expect(conversation[1]).toMatchObject({ runId: 'r1', workedDurationMs: 5000, firstTokenMs: 1200, workedPlanDone: 1, workedPlanTotal: 2, runFinishedAt: '2026-10-03T09:00:05Z' })
    expect(conversation[3]).toMatchObject({ runId: 'r2', workedDurationMs: 2000 })
    expect(conversation[3].blocks).toBeUndefined()
  })

  it('closes what a round streamed before the goal line that follows it', () => {
    let blocks: TimelineBlock[] = [{ kind: 'assistant', text: 'round one', open: true }]
    blocks = appendGoalLine(blocks, { phase: 'round', round: 2, why: 'two tests fail', checkAgentId: 'check-1' })
    expect(blocks[0]).toMatchObject({ kind: 'assistant', text: 'round one', open: false })
    expect(blocks[1]).toEqual({ kind: 'goal', id: 'goal:round:2', goal: { phase: 'round', round: 2, why: 'two tests fail', checkAgentId: 'check-1' } })
  })

  it('places a history goal row in the turn working toward the goal', () => {
    const rows = [
      { role: 'user', content: '/goal ship' },
      { role: 'goal', content: '', goal: { phase: 'started', objective: 'ship' } },
      { role: 'assistant', content: 'round one' },
      { role: 'goal', content: '', goal: { phase: 'round', round: 2, why: 'two tests fail', checkAgentId: 'check-1' } },
      { role: 'assistant', content: 'round two' },
      { role: 'goal', content: '', goal: { phase: 'completed', status: 'done', rounds: 2, why: 'all pass', durationMs: 8000, checkAgentId: 'check-2' } },
      { role: 'user', content: 'thanks' },
    ]
    const conversation = conversationFromTranscript(rows)
    expect(conversation.map((m) => m.role)).toEqual(['user', 'assistant', 'user'])
    expect(conversation[1].blocks?.map((block) => block.kind === 'goal' ? `goal:${block.goal.phase}` : `${block.kind}:${'text' in block ? block.text : ''}`)).toEqual([
      'goal:started', 'assistant:round one', 'goal:round', 'assistant:round two', 'goal:completed',
    ])
    expect(conversation[1].blocks?.[4]).toMatchObject({ kind: 'goal', goal: { status: 'done', rounds: 2, durationMs: 8000, checkAgentId: 'check-2' } })
  })

  it('names the goal round on the working line', () => {
    const working = { kind: 'working' as const, startedAt: 0, elapsedMs: 5000 }
    expect(formatRuntimeStatusLabel({ ...working, goalRound: 2 }).label).toContain('round 2')
    expect(formatRuntimeStatusLabel({ ...working, goalRound: 2, goalEvaluating: true }).label).toContain('after round 2')
  })

  it('applies token budget metadata for assistant messages', () => {
    const compacted: ChatMessage = {
      id: 'a1',
      role: 'assistant',
      content: 'done',
    }

    const budgeted = applyAssistantRunEventMetadata(compacted, {
      type: 'token_budget_updated',
      payload: {
        model: 'gpt-5',
        token_usage: 4096,
        percent_left: 98,
        context_window: 200000,
        effective_window: 180000,
        auto_compact_threshold: 167000,
      },
    })

    expect(budgeted.tokenBudget).toMatchObject({
      model: 'gpt-5',
      tokenUsage: 4096,
      percentLeft: 98,
      contextWindow: 200000,
      effectiveWindow: 180000,
      autoCompactThreshold: 167000,
    })
  })

  it('applies updated plan payloads to assistant messages', () => {
    const base: ChatMessage = {
      id: 'a1',
      role: 'assistant',
      content: '',
    }

    const direct = applyPlanUpdateToMessage(base, {
      title: 'Updated Plan',
      completed: 1,
      total: 2,
      items: [{ content: 'Write tests', status: 'in_progress' }],
    })

    expect(direct.planUpdates).toEqual([
      {
        title: 'Updated Plan',
        completed: 1,
        total: 2,
        items: [{ content: 'Write tests', status: 'in_progress' }],
      },
    ])

    const fromEvent = applyAssistantRunEventMetadata(base, {
      type: 'plan_updated',
      payload: {
        title: 'Updated Plan',
        completed: 1,
        total: 3,
        items: [{ id: '1', content: 'Ship', status: 'pending' }],
      },
    })

    expect(fromEvent.planUpdates?.[0]).toEqual({
      title: 'Updated Plan',
      completed: 1,
      total: 3,
      items: [{ id: '1', content: 'Ship', status: 'pending' }],
    })

    // The engine's canonical "Updated Plan" is a name, not copy: a Chinese
    // interface shows 更新待办, an unknown engine title shows itself.
    setLocale('zh')
    try {
      const zh = applyAssistantRunEventMetadata(base, {
        type: 'plan_updated',
        payload: {
          title: 'Updated Plan',
          completed: 1,
          total: 2,
          items: [{ content: 'Write tests', status: 'in_progress' }],
        },
      })
      expect(zh.planUpdates?.[0]?.title).toBe('更新待办')

      const named = applyAssistantRunEventMetadata(base, {
        type: 'plan_updated',
        payload: {
          title: 'Migration plan',
          completed: 1,
          total: 2,
          items: [{ content: 'Write tests', status: 'in_progress' }],
        },
      })
      expect(named.planUpdates?.[0]?.title).toBe('Migration plan')
    } finally {
      setLocale('en')
    }
  })

  it('computes worked duration from run event timestamps', () => {
    expect(computeWorkedDurationMs('2026-05-11T10:00:00.000Z', '2026-05-11T10:09:09.000Z')).toBe(549000)
    expect(computeWorkedDurationMs('2026-05-11T10:00:00.000Z', '2026-05-11T09:59:59.000Z')).toBeUndefined()
    expect(computeWorkedDurationMs(undefined, '2026-05-11T10:09:09.000Z')).toBeUndefined()
  })

  it('closes every run with its worked line, however short', () => {
    expect(workedLineText(formatWorkedDurationLabel(549000))).toBe('Worked for 9m 09s')
    expect(workedLineText(formatWorkedDurationLabel(42000))).toBe('Worked for 42s')
    expect(workedLineText(formatWorkedDurationLabel(300))).toBe('Worked for 1s')
    expect(workedLineText(formatWorkedDurationLabel(0))).toBe('Worked for 0s')
    expect(workedLineText(formatWorkedDurationLabel(61999))).toBe('Worked for 1m 01s')
    expect(workedLineText(formatWorkedDurationLabel(3723000))).toBe('Worked for 1h 02m 03s')
    expect(workedLineText(formatWorkedDurationLabel(undefined))).toBe('')
    const finished = todayAt(15, 4)
    expect(workedLineText(formatWorkedDurationLabel(1200, undefined, finished.toISOString()))).toBe('Worked for 1s 15:04')
    // A run that ended another day says which day: a bare clock would read as
    // today's (prototype :3840 "9月18日 23:12").
    const older = new Date(2026, 8, 25, 15, 4, 0)
    expect(workedLineText(formatWorkedDurationLabel(1200, undefined, older.toISOString()))).toBe('Worked for 1s Sep 25 15:04')
  })

  it('carries the checklist progress the engine reported, and drops empty checklists', () => {
    const finished = todayAt(15, 4)
    const withPlan = formatWorkedDurationLabel(72_000, undefined, finished.toISOString(), { done: 3, total: 5 })
    expect(withPlan).toEqual({ label: 'Worked for 1m 12s', plan: { done: 3, total: 5 }, time: '15:04' })
    expect(workedLineText(withPlan)).toBe('Worked for 1m 12s 3/5 15:04')
    // A checklist of zero total is no checklist at all.
    expect(formatWorkedDurationLabel(1000, undefined, undefined, { done: 0, total: 0 }).plan).toBeUndefined()
  })

  it('leaves the first-token wait out of the worked line', () => {
    const finished = todayAt(15, 4)
    expect(workedLineText(formatWorkedDurationLabel(12_000, undefined, finished.toISOString())))
      .toBe('Worked for 12s 15:04')
    // A message that carries the measured wait still draws the line without it.
    const measured = { role: 'assistant', workedDurationMs: 12_000, firstTokenMs: 1200, runFinishedAt: finished.toISOString() } as const
    expect(workedLineText(workedLineOf(measured))).toBe('Worked for 12s 15:04')
  })

  it('leaves the measured first-token wait off the running line', () => {
    expect(formatRuntimeStatusLabel({ kind: 'working', elapsedMs: 3000, firstTokenMs: 1200 }).label)
      .toBe('Working (3s • esc to interrupt)')
  })

  it('counts a retry down one second at a time, then by its highest unit', () => {
    // Ceiled to whole seconds, so the wait never reads shorter than it is.
    expect(formatRetryCountdown(500)).toBe('1s')
    expect(formatRetryCountdown(8000)).toBe('8s')
    expect(formatRetryCountdown(59200)).toBe('1m 00s')
    expect(formatRetryCountdown(65000)).toBe('1m 05s')
    // Five minutes and beyond: only the highest unit, floored.
    expect(formatRetryCountdown(360000)).toBe('6m')
    expect(formatRetryCountdown(9000000)).toBe('2h')
    expect(formatRetryCountdown(93600000)).toBe('1d')
    // A deadline already past reads zero, never negative.
    expect(formatRetryCountdown(-1000)).toBe('0s')
    // The same waits in Chinese.
    setLocale('zh')
    try {
      expect(formatRetryCountdown(8000)).toBe('8 秒')
      expect(formatRetryCountdown(65000)).toBe('1 分 5 秒')
    } finally {
      setLocale('en')
    }
  })

  it('names a retry generically on every attempt', () => {
    const retry = (attempt: number, total: number, status = 0) =>
      ({ attempt, total, deadline: 0, status })
    expect(formatTransportRetryLine(retry(2, 10), t, 0).reason).toBe('Network error')
    expect(formatTransportRetryLine(retry(2, 10), t, 0).label).toBe('Retrying in 0s attempt 2/10')
    // Later attempts, the last included, never show the transport's own
    // sentence (method, URL, socket address).
    expect(formatTransportRetryLine(retry(3, 10), t, 0).reason).toBe('Network error')
    expect(formatTransportRetryLine(retry(10, 10), t, 0).reason).toBe('Network error')
    expect(formatTransportRetryLine(retry(2, 2), t, 0).reason).toBe('Network error')
    // A failure the provider answered with an HTTP status is an API error,
    // not a network one — on every attempt.
    expect(formatTransportRetryLine(retry(2, 10, 503), t, 0).reason).toBe('API error')
    expect(formatTransportRetryLine(retry(3, 10, 503), t, 0).reason).toBe('API error')
    // The countdown is read against the moment passed in.
    expect(formatTransportRetryLine({ attempt: 1, total: 3, deadline: 8000, status: 0 }, t, 0).label)
      .toBe('Retrying in 8s attempt 1/3')
  })

  it('formats active runtime labels with interrupt hints', () => {
    expect(formatRuntimeStatusLabel({ kind: 'working', elapsedMs: 141000 }).label).toBe('Working (2m 21s • esc to interrupt)')
    expect(formatRuntimeStatusLabel({ kind: 'working', elapsedMs: 141000, toolName: 'shell' }).label).toBe('Waiting for background terminal (2m 21s • esc to interrupt)')
    // The checklist is structure the caller draws, never English baked into
    // the sentence.
    expect(formatRuntimeStatusLabel({
      kind: 'working',
      elapsedMs: 141000,
      planCompleted: 1,
      planTotal: 3,
    })).toEqual({ label: 'Working (2m 21s • esc to interrupt)', plan: { done: 1, total: 3 } })
    expect(formatRuntimeStatusLabel({ kind: 'reconnecting', elapsedMs: 67000, attempt: 1, maxAttempts: 5 }).label).toBe('Reconnecting... 1/5 (1m 07s • esc to interrupt)')
    expect(formatRuntimeStatusLabel({ kind: 'idle', elapsedMs: 0 })).toEqual({ label: '' })
  })

  it('bumps context runtime signals on compact and budget events', () => {
    const stream = useChatStream()
    expect(stream.contextSignals.value.compactVersion).toBe(0)
    expect(stream.contextSignals.value.budgetVersion).toBe(0)
  })

  it('resets local session state through the shared session switch path', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValueOnce([
      { id: 'new-user', role: 'user', content: 'fresh question' },
    ])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValueOnce({
      mode: 'agent',
      phase: '',
    })
    try {
      const stream = useChatStream()
      stream.switchToSession('old-session')
      await Promise.resolve()

      stream.messages.value = [
        { id: 'old-user', role: 'user', content: 'old question' },
        { id: 'old-assistant', role: 'assistant', content: 'old answer' },
      ]
      // A send is in flight with no run yet, and a message waits behind it.
      stream.isStreaming.value = true
      const held = stream.send('old queued')
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual(['old queued'])
      stream.contextSignals.value = { compactVersion: 2, budgetVersion: 3, activeRunId: 'old-run' }
      stream.answer.value = 'partial old answer'
      stream.error.value = 'old error'

      stream.switchToSession('new-session')
      expect(stream.sessionId.value).toBe('new-session')
      // It belongs to no conversation now, so it goes back to the composer.
      await held
      expect(stream.takeReturnedDraft()).toEqual({ text: 'old queued', attachments: [], mentionImages: [] })
      expect(stream.messages.value).toEqual([])
      expect(stream.pendingInputPreview.value).toEqual(emptyPendingInputPreview())
      expect(stream.contextSignals.value).toEqual(emptyContextRuntimeSignals())
      expect(stream.answer.value).toBe('')
      expect(stream.error.value).toBeNull()

      await Promise.resolve()
      expect(chatMessagesSpy).toHaveBeenLastCalledWith('new-session', 200)
      expect(sessionModeSpy).toHaveBeenLastCalledWith('new-session')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
    }
  })

  it('takes a conversation off the screen without forgetting it', () => {
    // A new chat is the page itself: the thread and the session id go, but the
    // conversation the browser remembers stays, because the new-chat page
    // preselects its project (plan 029 / plan 072).
    const stream = useChatStream()
    stream.switchToSession('left-behind')
    expect(lastSessionIdValue()).toBe('left-behind')
    stream.messages.value = [{ id: 'u1', role: 'user', content: 'old question' }]
    stream.isStreaming.value = true

    stream.resetForNewChat()

    expect(stream.sessionId.value).toBeNull()
    expect(stream.messages.value).toEqual([])
    expect(stream.isStreaming.value).toBe(false)
    expect(lastSessionIdValue()).toBe('left-behind')
    persistLastSessionId(null)
  })

  it('resets and completes a websocket send when slash switches session', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({
      mode: 'agent',
      phase: '',
    })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'old-session'
      stream.messages.value = [
        { id: 'old-user', role: 'user', content: 'old question' },
        { id: 'old-assistant', role: 'assistant', content: 'old answer' },
      ]
      stream.contextSignals.value = { compactVersion: 4, budgetVersion: 5, activeRunId: 'old-run' }

      const pendingSend = stream.send('/new')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      // Sent while /new runs: it waits behind the command, not beside it.
      const held = stream.send('old queued')
      expect(FakeChatWebSocket.instances).toHaveLength(1)
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual(['old queued'])
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      expect(sent).toMatchObject({
        op: 'start_run',
        session_id: 'old-session',
      })
      expect((sent.message as Record<string, unknown>).content).toBe('/new')

      socket.message({
        op: 'session_bound',
        request_id: sent.request_id,
        session_id: 'new-session',
        message: 'session: switched',
        data: { session_switched: true },
      })
      await pendingSend
      await held
      expect(stream.takeReturnedDraft()).toEqual({ text: 'old queued', attachments: [], mentionImages: [] })

      expect(stream.sessionId.value).toBe('new-session')
      expect(stream.messages.value).toEqual([])
      expect(stream.pendingInputPreview.value).toEqual(emptyPendingInputPreview())
      expect(stream.contextSignals.value).toEqual(emptyContextRuntimeSignals())
      expect(stream.answer.value).toBe('')
      expect(stream.isStreaming.value).toBe(false)
      expect(stream.runtimeStatus.value.kind).toBe('idle')
      expect(chatMessagesSpy).toHaveBeenLastCalledWith('new-session', 200)
      expect(sessionModeSpy).toHaveBeenLastCalledWith('new-session')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('renders a slash reply as a system notice without a run lifecycle', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({
      mode: 'agent',
      phase: '',
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('/status')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>

      socket.message({
        op: 'session_bound',
        request_id: sent.request_id,
        session_id: 'web-slash',
      })
      socket.message({
        op: 'slash_reply',
        request_id: sent.request_id,
        session_id: 'web-slash',
        text: 'Session Status',
      })
      await pendingSend

      expect(stream.messages.value).toHaveLength(2)
      expect(stream.messages.value[0]).toMatchObject({ role: 'user', content: '/status' })
      expect(stream.messages.value[1]).toMatchObject({ role: 'notice', content: 'Session Status' })
      expect(stream.isStreaming.value).toBe(false)
      expect(socket.readyState).toBe(FakeChatWebSocket.CLOSED)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  // A /btw line (plan 542) is a side question: asked beside the conversation
  // over REST, with no run, no user bubble and no change to the conversation.
  it('asks a /btw line beside the conversation instead of sending it as a turn', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk')
    try {
      const stream = useChatStream({ sideQuestions: true })
      stream.sessionId.value = 's-btw'
      // The panel follows the conversation on screen on the next tick.
      await nextTick()
      let release!: (out: Awaited<ReturnType<typeof forebrainApi.sideQuestionAsk>>) => void
      askSpy.mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
      const asking = stream.send('/btw why this approach?')
      expect(FakeChatWebSocket.instances, 'no socket opens for a side question').toHaveLength(0)
      expect(stream.messages.value, 'nothing enters the thread').toHaveLength(0)
      expect(stream.isStreaming.value).toBe(false)
      expect(stream.sideQuestions.state.open).toBe(true)
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why this approach?', pending: true })

      release({ id: 'o-1', status: 'answered', question: 'why this approach?', response: 'a side answer', kept: true })
      await asking
      expect(askSpy).toHaveBeenCalledWith('s-btw', 'why this approach?', expect.any(AbortSignal))
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer', pending: false })
      expect(FakeChatWebSocket.instances).toHaveLength(0)
      expect(stream.messages.value).toHaveLength(0)
    } finally {
      listSpy.mockRestore()
      askSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // The case the command exists for: the conversation's turn is still running,
  // where a sent line would have been steered into the model's conversation.
  it('asks a /btw line mid-turn without steering the running turn', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why that file first?', answer: 'it is the entry point' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-2', status: 'answered', question: 'why that file first?', response: 'it is the entry point', kept: true },
    )
    const steerSpy = vi.spyOn(forebrainApi, 'runInput')
    const queueSpy = vi.spyOn(forebrainApi, 'runQueuedInput')
    try {
      const stream = useChatStream({ sideQuestions: true })
      stream.sessionId.value = 's-btw-run'
      await nextTick()
      const pendingSend = stream.send('fix the login bug')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 's-btw-run' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-btw', session_id: 's-btw-run' })
      expect(stream.isStreaming.value).toBe(true)
      // The turn's own socket and the observer that follows the conversation.
      const sockets = FakeChatWebSocket.instances.length

      await stream.send('/btw why that file first?')
      expect(steerSpy, 'the side question is not steered into the turn').not.toHaveBeenCalled()
      expect(queueSpy, 'nor queued behind it').not.toHaveBeenCalled()
      expect(askSpy).toHaveBeenCalledWith('s-btw-run', 'why that file first?', expect.any(AbortSignal))
      expect(FakeChatWebSocket.instances, 'a side question opens no socket of its own').toHaveLength(sockets)
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why that file first?', answer: 'it is the entry point' })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-btw',
        session_id: 's-btw-run',
        text: 'done',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingSend
      // The thread holds the turn's two rows and none of the side question.
      expect(stream.messages.value).toHaveLength(2)
      expect(stream.messages.value.map((message) => message.content)).not.toContain('it is the entry point')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      listSpy.mockRestore()
      askSpy.mockRestore()
      steerSpy.mockRestore()
      queueSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('uses the submission\'s explicit session when the route is ahead of the ref', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why?', answer: 'new session answer' }] })
    const askSpy = vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-3', status: 'answered', question: 'why?', response: 'new session answer', kept: true },
    )
    try {
      const stream = useChatStream({ sideQuestions: true })
      stream.sessionId.value = 's-old'
      await nextTick()
      await stream.send('/btw why?', { sessionId: 's-new' })
      expect(askSpy).toHaveBeenCalledWith('s-new', 'why?', expect.any(AbortSignal))
      expect(stream.sideQuestions.current.value).toMatchObject({ question: 'why?', answer: 'new session answer' })
      expect(FakeChatWebSocket.instances).toHaveLength(0)
    } finally {
      listSpy.mockRestore()
      askSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('does not read side-question state for consumers without the capability', async () => {
    const listSpy = vi.spyOn(forebrainApi, 'sideQuestions')
    const stream = useChatStream()
    stream.sessionId.value = 's-workshop'
    await nextTick()
    expect(listSpy).not.toHaveBeenCalled()
  })

  // The guard against a stale snapshot is about sends that came after the
  // snapshot was requested. A send that finished before it is already in the
  // history the snapshot reads, so returning to that session must load it.
  it('loads the history of a session the last send went into', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: '/status' },
      { id: 'assistant-1', role: 'assistant', content: 'persisted answer' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'sent-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'sent-session', records: [] })
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('/status', { sessionId: 'sent-session' })
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'sent-session' })
      socket.message({ op: 'slash_reply', request_id: sent.request_id, session_id: 'sent-session', text: 'Session Status' })
      await pendingSend

      // Leave and come back: the switch clears the view, and the snapshot
      // must fill it again.
      stream.switchToSession('other-session')
      stream.sessionId.value = 'sent-session'
      stream.messages.value = []
      await stream.loadMessages('sent-session')

      expect(stream.messages.value.map((message) => message.content)).toContain('persisted answer')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('shows the picker a slash command offers and sends a pick back without a user bubble', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('/model')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-pick' })
      socket.message({
        op: 'slash_reply',
        request_id: sent.request_id,
        session_id: 'web-pick',
        text: '',
        data: { picker: { command: 'model', title: 'Model', hint: 'The model this agent runs on', items: [
          { value: 'openai/gpt-4o', label: 'openai/gpt-4o', current: true },
          { value: 'deepseek/deepseek-chat', label: 'deepseek/deepseek-chat' },
        ] } },
      })
      await pendingSend
      const notice = stream.messages.value[1]!
      expect(notice).toMatchObject({ role: 'notice', picker: { command: 'model', title: 'Model' } })
      expect(notice.picker?.items[0]?.current).toBe(true)

      const socketsBefore = FakeChatWebSocket.instances.length
      const pendingPick = stream.choose(notice.id!, { command: 'model', value: 'deepseek/deepseek-chat' })
      for (const candidate of FakeChatWebSocket.instances.slice(socketsBefore)) candidate.open()
      const pickSocket = FakeChatWebSocket.instances.slice(socketsBefore).find((candidate) =>
        candidate.sent.some((raw) => JSON.parse(raw).op === 'start_run'))!
      const pick = JSON.parse(pickSocket.sent.find((raw) => JSON.parse(raw).op === 'start_run')!) as { request_id?: string; message?: { content?: string; choice?: unknown } }
      expect(pick.message).toMatchObject({ content: '/model', choice: { command: 'model', value: 'deepseek/deepseek-chat' } })
      pickSocket.message({ op: 'slash_reply', request_id: pick.request_id, session_id: 'web-pick', text: 'Switched to deepseek/deepseek-chat.' })
      await pendingPick

      expect(stream.messages.value.map((m) => m.role)).toEqual(['user', 'notice', 'notice'])
      expect(stream.messages.value[1]).toMatchObject({ picked: 'deepseek/deepseek-chat' })
      expect(stream.messages.value[2]).toMatchObject({ role: 'notice', content: 'Switched to deepseek/deepseek-chat.' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('switches the conversation’s mode through the gateway’s switch_mode op', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      expect(stream.mode.value).toBe('agent')
      const pending = stream.switchMode('plan', { sessionId: 's-mode' })
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      expect(sent).toMatchObject({ op: 'switch_mode', session_id: 's-mode', mode: 'plan' })

      socket.message({ op: 'mode_changed', request_id: sent.request_id, session_id: 's-mode', data: { mode: 'plan', phase: 'drafting' } })
      await pending
      expect(stream.mode.value).toBe('plan')
      expect(stream.modePhase.value).toBe('drafting')
      expect(socket.readyState).toBe(FakeChatWebSocket.CLOSED)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('rejects the mode switch when the gateway refuses it, leaving the mode unchanged', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pending = stream.switchMode('plan', { sessionId: 's-mode' })
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'run_error', request_id: sent.request_id, session_id: 's-mode', error: 'mode switch refused' })
      await expect(pending).rejects.toThrow('mode switch refused')
      expect(stream.mode.value).toBe('agent')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('does nothing without a session to switch', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      stream.sessionId.value = ''
      await stream.switchMode('plan')
      expect(FakeChatWebSocket.instances).toHaveLength(0)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('withdraws a message when the user stops the compaction it waits on', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({
      mode: 'agent',
      phase: '',
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('second question that needs room')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-preturn' })
      const compactionEvent = (id: string, sequence: number, type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        data: { id, sequence, type, run_id: '', session_id: 'web-preturn', created_at: `2026-09-24T00:00:0${sequence}.000Z`, payload },
      })
      // The pre-turn compaction runs before any run exists.
      compactionEvent('evt-1', 1, 'context_compacting', { compaction_id: 'c-pre', trigger: 'auto', tokens_before: 1506 })
      compactionEvent('evt-2', 2, 'context_compact_progress', { compaction_id: 'c-pre', percent: 13, phase: 'reading' })

      stream.cancel()

      // The stop goes to the send on its own socket, which stays open to
      // report how the compaction ended.
      expect(JSON.parse(socket.sent[socket.sent.length - 1] ?? '{}')).toMatchObject({ op: 'cancel_command' })
      expect(socket.readyState).toBe(FakeChatWebSocket.OPEN)
      compactionEvent('evt-3', 3, 'context_compact_failed', { compaction_id: 'c-pre', trigger: 'auto', cancelled: true })
      socket.message({ op: 'turn_withdrawn', request_id: sent.request_id, session_id: 'web-preturn' })

      await pendingSend
      expect(stream.takeReturnedDraft()).toEqual({ text: 'second question that needs room', attachments: [], mentionImages: [] })
      // The message never became a turn; the compaction's card says it stopped.
      expect(stream.messages.value.some((message) => message.role === 'user')).toBe(false)
      expect(stream.messages.value).toHaveLength(1)
      expect(stream.messages.value[0].blocks).toEqual([
        expect.objectContaining({ kind: 'compaction', compaction: expect.objectContaining({ status: 'cancelled' }) }),
      ])
      expect(stream.error.value).toBeNull()
      expect(stream.isStreaming.value).toBe(false)
      expect(socket.readyState).toBe(FakeChatWebSocket.CLOSED)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('shows what a message attached, and gives it back whole with the reason when it cannot be sent', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const attached = {
        text: '',
        attachments: [{ fileId: 'file-1', filename: 'report.pdf', mediaType: 'application/pdf' }],
        mentionImages: ['shots/diagram.png'],
      }
      const pendingSend = stream.send('', { attached })
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as { request_id: string; message: Record<string, unknown> }
      expect(sent.message).toMatchObject({ content: '', attachments: ['file-1'], mention_images: ['shots/diagram.png'] })
      // The bubble names each thing, and says what the stored row will say.
      const bubble = stream.messages.value.find((message) => message.role === 'user')
      expect(bubble?.attachments).toEqual([
        { fileId: 'file-1', name: 'report.pdf', mediaType: 'application/pdf' },
        { path: 'shots/diagram.png', name: 'diagram.png' },
      ])
      expect(bubble?.content).toBe('[Attachment report.pdf]\n[Image #1]')

      socket.message({ op: 'turn_withdrawn', request_id: sent.request_id, session_id: 's-attach', error: 'ImageFile: read "shots/diagram.png": no such file or directory' })
      await pendingSend
      expect(stream.takeReturnedDraft()).toEqual(attached)
      expect(stream.takeReturnedNotice()).toBe('ImageFile: read "shots/diagram.png": no such file or directory')
      expect(stream.takeReturnedNoticeCode()).toBeNull()
      expect(stream.messages.value.some((message) => message.role === 'user')).toBe(false)
      expect(stream.isStreaming.value).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('hands a withdrawn message back with the code behind the refusal sentence', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('another turn is busy in here')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as { request_id: string }
      // The session already has one live run, so the runtime refuses to start
      // this one: the message never became a turn and comes back whole, with
      // both the sentence the runtime rendered and the stable code behind it.
      socket.message({
        op: 'turn_withdrawn',
        request_id: sent.request_id,
        session_id: 's-busy',
        error: 'This conversation is already running a turn; send again when it finishes.',
        data: { code: 'session_running' },
      })
      await pendingSend
      expect(stream.takeReturnedDraft()).toEqual({ text: 'another turn is busy in here', attachments: [], mentionImages: [] })
      expect(stream.takeReturnedNotice()).toBe('This conversation is already running a turn; send again when it finishes.')
      expect(stream.takeReturnedNoticeCode()).toBe('session_running')
      expect(stream.messages.value.some((message) => message.role === 'user')).toBe(false)
      expect(stream.isStreaming.value).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, value: originalWebSocket })
    }
  })

  it('keeps a message the model cannot take and draws the refusal under it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const attached = { attachments: [{ fileId: 'file-img', filename: 'shot.png', mediaType: 'image/png' }], mentionImages: [] }
      const pendingSend = stream.send('这个 401 是哪一步报的？', { attached })
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as { request_id: string }
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 's-img' })

      // The session's model is text-only: the gateway stored the message and
      // withheld only the request, so the bubble and its attachment stay and
      // the refusal becomes a notice underneath them.
      socket.message({
        op: 'turn_refused',
        request_id: sent.request_id,
        session_id: 's-img',
        error: 'the session model deepseek/deepseek-v4-pro does not accept image input and this conversation contains images; the message is kept, switch model with /model and continue',
        data: { code: 'image_input_unsupported', provider: 'deepseek', model: 'deepseek-v4-pro' },
      })
      await pendingSend

      const userMessage = stream.messages.value.find((message) => message.role === 'user')
      expect(userMessage).toBeTruthy()
      expect(userMessage?.attachments).toEqual([{ fileId: 'file-img', name: 'shot.png', mediaType: 'image/png' }])
      const notice = stream.messages.value[stream.messages.value.length - 1]!
      expect(notice).toMatchObject({ role: 'notice', imageRefusal: { provider: 'deepseek', model: 'deepseek-v4-pro' } })
      // Nothing went back to the composer: the message is in the thread.
      expect(stream.takeReturnedDraft()).toBeNull()
      expect(stream.isStreaming.value).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('puts the provider-refused image notice before the answer it explains', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('what is on this screen?')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as { request_id: string }
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 's-rejected' })

      const report = (createdAt: string) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          id: 'image-rejected:run-9',
          type: 'image_rejected',
          run_id: 'run-9',
          session_id: 's-rejected',
          created_at: createdAt,
          payload: { code: 'image_rejected_by_provider', provider: 'acme', model: 'vision-model', reason: 'unsupported image' },
        },
      })
      // The provider refused the picture and the request went on without it:
      // the answer below cannot see the image, so the notice is drawn first.
      // A second report of the same refusal is the same notice, not a second one.
      report('2026-06-14T00:00:00.000Z')
      report('2026-06-14T00:00:01.000Z')
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          id: 'delta-1',
          type: 'assistant_delta',
          run_id: 'run-9',
          session_id: 's-rejected',
          created_at: '2026-06-14T00:00:02.000Z',
          payload: { text: 'It is a terminal window.' },
        },
      })
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pendingSend

      const notices = stream.messages.value.filter((message) => message.imageRefusal)
      expect(notices).toHaveLength(1)
      expect(notices[0]).toMatchObject({
        role: 'notice',
        imageRefusal: { provider: 'acme', model: 'vision-model', kind: 'rejected' },
      })
      // The order is what the reader meets: the notice, then the answer.
      const noticeIndex = stream.messages.value.findIndex((message) => message.imageRefusal)
      const answerIndex = stream.messages.value.findIndex((message) => String(message.content ?? '').includes('terminal window'))
      expect(noticeIndex).toBeGreaterThanOrEqual(0)
      expect(answerIndex).toBeGreaterThan(noticeIndex)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('names what a stored message attached', () => {
    const conversation = conversationFromTranscript([
      { role: 'user', content: 'look at these', attachments: [
        { fileId: 'file-1', name: 'report.pdf', mediaType: 'application/pdf' },
        { path: 'shots/diagram.png', name: 'diagram.png', mediaType: 'image/png' },
      ] },
    ])
    expect(conversation[0].attachments).toEqual([
      { fileId: 'file-1', name: 'report.pdf', mediaType: 'application/pdf' },
      { path: 'shots/diagram.png', name: 'diagram.png', mediaType: 'image/png' },
    ])
  })

  it('preserves the current turn when websocket binds the first session', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({
      mode: 'agent',
      phase: '',
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>

      socket.message({
        op: 'session_bound',
        request_id: sent.request_id,
        session_id: 'web-first',
      })
      socket.message({
        op: 'run_started',
        request_id: sent.request_id,
        run_id: 'run-1',
        session_id: 'web-first',
      })
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          id: 'evt-run-1-said',
          sequence: 2,
          type: 'assistant_delta',
          run_id: 'run-1',
          session_id: 'web-first',
          created_at: '2026-06-11T00:00:00.500Z',
          payload: { text: 'hi' },
        },
      })
      // The current gateway writes a durable canonical mirror immediately
      // before the legacy completion carrying the request-stream semantics.
      // Initial live connections must wait for that legacy frame; only a
      // resume_connection terminates from the canonical tail itself.
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          id: 'evt-run-1-completed',
          sequence: 3,
          type: 'turn_completed',
          run_id: 'run-1',
          session_id: 'web-first',
          created_at: '2026-06-11T00:00:01.000Z',
          payload: { text: 'hi' },
        },
      })
      expect(socket.readyState).toBe(FakeChatWebSocket.OPEN)
      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-1',
        session_id: 'web-first',
        text: 'hi',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingSend

      expect(stream.sessionId.value).toBe('web-first')
      expect(stream.messages.value).toHaveLength(2)
      expect(stream.messages.value[0]).toMatchObject({ role: 'user', content: 'hello' })
      expect(stream.messages.value[1]).toMatchObject({ role: 'assistant', content: 'hi' })
      expect(chatMessagesSpy).not.toHaveBeenCalled()
      expect(sessionModeSpy).not.toHaveBeenCalled()
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  // The worked line names the checklist however a run ends, live as on a
  // reload: the request socket's own ending carries the facts.
  for (const ending of ['run_completed', 'run_cancelled', 'run_error'] as const) {
    it(`a live ${ending} closes the turn with its checklist facts`, async () => {
      FakeChatWebSocket.instances = []
      const originalWebSocket = globalThis.WebSocket
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
      const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
      try {
        const stream = useChatStream()
        const pendingSend = stream.send('hello')
        const socket = FakeChatWebSocket.instances[0]
        socket.open()
        const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
        socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-plan' })
        socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-plan', session_id: 'web-plan' })
        socket.message({
          op: 'run_event',
          request_id: sent.request_id,
          data: {
            id: 'evt-plan-said', sequence: 2, type: 'assistant_delta', run_id: 'run-plan', session_id: 'web-plan',
            created_at: '2026-06-11T00:00:00.500Z', payload: { text: 'working' },
          },
        })
        socket.message({
          op: ending,
          request_id: sent.request_id,
          run_id: 'run-plan',
          session_id: 'web-plan',
          text: 'done',
          error: ending === 'run_error' ? 'boom' : undefined,
          finished_at: '2026-06-11T00:00:01.000Z',
          plan_done: 2,
          plan_total: 5,
        })
        await pendingSend.catch(() => {})

        expect(stream.messages.value[1]).toMatchObject({
          role: 'assistant',
          workedPlanDone: 2,
          workedPlanTotal: 5,
        })
      } finally {
        chatMessagesSpy.mockRestore()
        sessionModeSpy.mockRestore()
        Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
      }
    })
  }

  // The gateway fans every run event out to every subscriber, so a send's
  // request socket and the session observer both carry the same push-only
  // fragment. The fragment has no event id to dedup a second copy by — only
  // the send's own socket may draw it, or the observer's copy says it twice.
  it('one send draws its answer once even though both sockets carry the delta', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-once' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-once', session_id: 'web-once' })
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          type: 'assistant_delta',
          run_id: 'run-once',
          session_id: 'web-once',
          payload: { text: 'single answer' },
        },
      })
      await Promise.resolve()
      // The observer is found by what it says, not by where it lands in the
      // list: it is created after this send's socket bound the session.
      let observer: FakeChatWebSocket | undefined
      for (const candidate of FakeChatWebSocket.instances) {
        if (candidate === socket) continue
        candidate.open()
        const frame = JSON.parse(candidate.sent[0] ?? '{}') as Record<string, unknown>
        if (String(frame.op ?? '') === 'bind_session' && frame.session_id === 'web-once') observer = candidate
      }
      expect(observer).toBeTruthy()
      observer!.message({ op: 'session_bound', session_id: 'web-once' })
      // A real fragment carries no event id and no sequence: the same
      // frame the gateway fanned out to this observer, unmatchable to the
      // copy the request socket already drew.
      observer!.message({
        op: 'run_event',
        data: {
          type: 'assistant_delta',
          run_id: 'run-once',
          session_id: 'web-once',
          payload: { text: 'single answer' },
        },
      })
      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-once',
        session_id: 'web-once',
        text: 'single answer',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingSend.catch(() => {})

      const turn = stream.messages.value.find((m) => m.role === 'assistant')
      expect(turn?.content).toBe('single answer')
      expect((turn?.blocks ?? []).filter((b) => b.kind === 'assistant' && b.text?.includes('single answer'))).toHaveLength(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A spawned child streams under its own run id, but the same rule holds:
  // the request socket already drew its words into the subagent's view, so
  // the observer's copy of a fragment must not append them a second time.
  it('a subagent\'s streamed words are drawn once', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-once' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-once', session_id: 'web-once' })
      const spawned = {
        id: 'spawn-once',
        sequence: 2,
        type: 'subagent_spawned',
        run_id: 'child-run',
        session_id: 'web-once',
        created_at: '2026-06-11T00:00:00.500Z',
        payload: {
          agent_id: 'task-1',
          agent_type: 'explore',
          task_id: 'task-1',
          task: 'child work',
          parent_run_id: 'run-once',
          execution_id: 'exec-child',
        },
      }
      const childDelta = {
        type: 'assistant_delta',
        run_id: 'child-run',
        session_id: 'web-once',
        payload: { agent_id: 'task-1', text: 'child says' },
      }
      socket.message({ op: 'run_event', request_id: sent.request_id, data: spawned })
      socket.message({ op: 'run_event', request_id: sent.request_id, data: childDelta })
      await Promise.resolve()
      // The observer is found by what it says, not by where it lands in the
      // list: it is created after this send's socket bound the session.
      let observer: FakeChatWebSocket | undefined
      for (const candidate of FakeChatWebSocket.instances) {
        if (candidate === socket) continue
        candidate.open()
        const frame = JSON.parse(candidate.sent[0] ?? '{}') as Record<string, unknown>
        if (String(frame.op ?? '') === 'bind_session' && frame.session_id === 'web-once') observer = candidate
      }
      expect(observer).toBeTruthy()
      observer!.message({ op: 'session_bound', session_id: 'web-once' })
      observer!.message({ op: 'run_event', data: spawned })
      observer!.message({ op: 'run_event', data: childDelta })
      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-once',
        session_id: 'web-once',
        text: 'parent answer',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingSend.catch(() => {})

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-1')
      expect(entry).toBeTruthy()
      // The words appear exactly once — the observer's copy of the fragment
      // must not grow the same block or open a second one.
      expect((entry?.blocks ?? []).map((b) => (b as { text?: string }).text ?? '').join('\n\n').split('child says').length - 1).toBe(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A session switch mid-stream retires the switcher's stream state without
  // stopping its send, so the old send's end can land while a new send is
  // already streaming. That end must not hand the new run back to the
  // observer: the new send's request socket stays its only deliverer.
  it('a send that starts after a session switch keeps its run its own', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'web-b', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const subagentHistorySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'web-b', records: [] })
    // Sockets are found by what they say, not by where they land in the list:
    // a candidate's first frame exists only once it is open. The send's own
    // socket opens with start_run; an observer with bind_session.
    const socketsByOp = (op: string, sessionId?: string) => FakeChatWebSocket.instances.filter((candidate) => {
      candidate.open()
      const frame = JSON.parse(candidate.sent[0] ?? '{}') as Record<string, unknown>
      return String(frame.op ?? '') === op && (!sessionId || frame.session_id === sessionId)
    })
    try {
      const stream = useChatStream()
      const pendingA = stream.send('hello')
      const socketA = socketsByOp('start_run')[0]
      expect(socketA).toBeTruthy()
      const sentA = JSON.parse(socketA!.sent[0] ?? '{}') as Record<string, unknown>
      socketA!.message({ op: 'session_bound', request_id: sentA.request_id, session_id: 'web-a' })
      socketA!.message({ op: 'run_started', request_id: sentA.request_id, run_id: 'run-a', session_id: 'web-a' })
      socketA!.message({
        op: 'run_event',
        request_id: sentA.request_id,
        data: { type: 'assistant_delta', run_id: 'run-a', session_id: 'web-a', payload: { text: 'first answer' } },
      })

      stream.switchToSession('web-b')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))

      const pendingB = stream.send('second')
      const socketB = socketsByOp('start_run').find((candidate) => candidate !== socketA)
      expect(socketB).toBeTruthy()
      const sentB = JSON.parse(socketB!.sent[0] ?? '{}') as Record<string, unknown>
      socketB!.message({ op: 'session_bound', request_id: sentB.request_id, session_id: 'web-b' })
      socketB!.message({ op: 'run_started', request_id: sentB.request_id, run_id: 'run-b', session_id: 'web-b' })
      socketB!.message({
        op: 'run_event',
        request_id: sentB.request_id,
        data: { type: 'assistant_delta', run_id: 'run-b', session_id: 'web-b', payload: { text: 'second answer' } },
      })

      // The old send ends first, while B is still streaming: its finally must
      // not clear the ownership the new send's run already claimed.
      socketA!.message({
        op: 'run_completed',
        request_id: sentA.request_id,
        run_id: 'run-a',
        session_id: 'web-a',
        text: 'first answer',
        finished_at: '2026-06-11T00:00:01.000Z',
      })
      await pendingA.catch(() => {})

      const observer = socketsByOp('bind_session', 'web-b').find((candidate) => candidate !== socketA && candidate !== socketB)
      expect(observer).toBeTruthy()
      observer!.message({ op: 'session_bound', session_id: 'web-b' })
      observer!.message({
        op: 'run_event',
        data: { type: 'assistant_delta', run_id: 'run-b', session_id: 'web-b', payload: { text: 'second answer' } },
      })

      socketB!.message({
        op: 'run_completed',
        request_id: JSON.parse(socketB!.sent[0] ?? '{}').request_id,
        run_id: 'run-b',
        session_id: 'web-b',
        text: 'second answer',
        finished_at: '2026-06-11T00:00:02.000Z',
      })
      await pendingB.catch(() => {})

      const turn = stream.messages.value.find((m) => m.role === 'assistant' && String(m.content ?? '').includes('second answer'))
      expect(turn?.content).toBe('second answer')
      expect((turn?.blocks ?? []).filter((b) => b.kind === 'assistant' && b.text?.includes('second answer'))).toHaveLength(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      subagentHistorySpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A page that is not sending owns no runs: a second tab watching the same
  // conversation still draws its live answer from the observer alone.
  it('an observer with no send in flight still draws live deltas', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances.find((candidate) => {
        candidate.open()
        return String(JSON.parse(candidate.sent[0] ?? '{}').op ?? '') === 'bind_session'
      })
      expect(observer).toBeTruthy()
      observer!.message({ op: 'session_bound', session_id: 's1' })
      observer!.message({
        op: 'run_event',
        data: { type: 'assistant_delta', run_id: 'run-tab2', session_id: 's1', payload: { text: 'from the other tab' } },
      })

      const turn = stream.messages.value.find((m) => m.role === 'assistant')
      expect(turn?.content).toBeTruthy()
      expect(String(turn?.content ?? '').split('from the other tab').length - 1).toBe(1)
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // Opening a conversation someone else is still running (the task run page,
  // a second tab, a turn the terminal started) attaches to it: the log replays
  // the turn_started of a run this page never sent, and the fragments that
  // follow on the observer are the answer growing. Claiming that replayed run
  // as this page's own send would drop every one of them, freezing the answer
  // at the in-flight snapshot the binding pushed until the run ended.
  it('a page that opens a running conversation draws the fragments that follow it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1',
        nextCursor: 4,
        highWater: 4,
        hasMore: false,
        schemaVersion: 1,
        events: [{
          id: 'evt-turn-started',
          sequence: 4,
          schemaVersion: 1,
          runId: 'run-live',
          sessionId: 's1',
          type: 'turn_started',
          createdAt: '2026-10-27T00:00:00.000Z',
          payload: {},
        }],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      let observer: FakeChatWebSocket | undefined
      for (const candidate of FakeChatWebSocket.instances) {
        candidate.open()
        const frame = JSON.parse(candidate.sent[0] ?? '{}') as Record<string, unknown>
        if (String(frame.op ?? '') === 'bind_session' && frame.session_id === 's1') observer = candidate
      }
      expect(observer).toBeTruthy()
      observer!.message({ op: 'session_bound', session_id: 's1' })
      // The in-flight answer this process holds: pushed whole at the binding.
      observer!.message({
        op: 'stream_partial',
        run_id: 'run-live',
        session_id: 's1',
        data: { agent_id: '', content: 'working', reasoning: '', tool_outputs: null },
      })
      // What the run says next, as the push-only fragment it is.
      observer!.message({
        op: 'run_event',
        data: {
          type: 'assistant_delta',
          run_id: 'run-live',
          session_id: 's1',
          payload: { text: ' slowly' },
        },
      })

      const turn = stream.messages.value.find((message) => message.role === 'assistant')
      expect(turn?.content).toContain('working slowly')
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // The engine pushes the run's first-token wait on its own op, once per run:
  // it rides the running line while the run goes, then the answer's worked line.
  it('shows the first-token wait live, then closes the turn with it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-ft' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-ft', session_id: 'web-ft' })
      socket.message({
        op: 'first_token',
        request_id: sent.request_id,
        run_id: 'run-ft',
        session_id: 'web-ft',
        data: { first_token_ms: 1200 },
      })
      expect(stream.runtimeStatus.value.firstTokenMs).toBe(1200)
      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-ft',
        session_id: 'web-ft',
        text: 'done',
        finished_at: '2026-06-11T00:00:01.000Z',
        data: { elapsed_ms: 12000 },
      })
      await pendingSend.catch(() => {})

      const turn = stream.messages.value[1]
      expect(turn).toMatchObject({ role: 'assistant', workedDurationMs: 12000, firstTokenMs: 1200 })
      expect(workedLineText(workedLineOf(turn)).startsWith('Worked for 12s')).toBe(true)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A first-token wait that names an agent is that subagent execution's own:
  // it lands on the subagent's tally its working line reads, never on the
  // conversation's running status or its answer, and its durable copy rides
  // the execution's worked row, which a reload reads.
  it('files a first-token wait that names an agent under that subagent only', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('find the callers')
      void pendingSend.catch(() => {})
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('subagent_spawned', {
        agent_id: 'task-ft-1',
        agent_type: 'explore',
        task_id: 'task-ft-1',
        title: 'Trace first token',
        task: 'find the wait',
        execution_id: 'exec-ft-1',
      })
      socket.message({
        op: 'first_token',
        request_id: sent.request_id,
        run_id: 'run-1',
        session_id: 's1',
        data: { first_token_ms: 1234, agent_id: 'task-ft-1' },
      })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-ft-1')
      expect(entry?.firstTokenMs).toBe(1234)
      // The conversation's own wait stays untouched: a subagent's execution
      // is not the turn.
      expect(stream.runtimeStatus.value.firstTokenMs).toBeUndefined()

      runEvent('subagent_ended', {
        agent_id: 'task-ft-1',
        agent_type: 'explore',
        task_id: 'task-ft-1',
        status: 'ok',
        execution_id: 'exec-ft-1',
        finished_at_ms: Date.parse('2026-06-14T00:00:05.000Z'),
        first_token_ms: 1234,
      })
      const worked = (stream.subagents.value.find((row) => row.agentId === 'task-ft-1')?.blocks ?? [])
        .find((b) => b.kind === 'worked')
      expect(worked).toMatchObject({ firstTokenMs: 1234 })
      // The ended payload's wait is the durable copy a reload reads on the
      // worked row.
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A run that said nothing still ran: however it ended, its turn stays to
  // carry the worked line that closes it, with no placeholder text.
  for (const ending of ['run_completed', 'run_cancelled', 'run_error'] as const) {
    it(`a live ${ending} with no output keeps its worked line`, async () => {
      FakeChatWebSocket.instances = []
      const originalWebSocket = globalThis.WebSocket
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
      const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
      try {
        const stream = useChatStream()
        const pendingSend = stream.send('hello')
        const socket = FakeChatWebSocket.instances[0]
        socket.open()
        const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
        socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-silent' })
        socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-silent', session_id: 'web-silent', started_at: '2026-06-11T00:00:00.000Z' })
        socket.message({
          op: ending,
          request_id: sent.request_id,
          run_id: 'run-silent',
          session_id: 'web-silent',
          error: ending === 'run_error' ? 'the provider refused the request' : undefined,
          finished_at: '2026-06-11T00:00:01.000Z',
          data: { elapsed_ms: 1200 },
        })
        await pendingSend.catch(() => {})

        const turn = stream.messages.value[1]
        expect(turn).toMatchObject({ role: 'assistant', workedDurationMs: expect.any(Number) })
        // Only the finished run hands its files over (owner 2026-11-23).
        expect(turn?.completedNormally).toBe(ending === 'run_completed')
        expect(String(turn?.content ?? '').trim()).not.toBe('...')
        if (ending === 'run_error') {
          // The failure is the turn's last word, above its worked line — not
          // a page-level alert detached from the run that failed.
          expect(turn?.blocks).toEqual([{ kind: 'error', id: 'error:run-silent', text: 'the provider refused the request' }])
          expect(stream.error.value).toBeNull()
          expect(turn?.content).toBe('')
        }
      } finally {
        chatMessagesSpy.mockRestore()
        sessionModeSpy.mockRestore()
        Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
      }
    })
  }

  it('reloads a failed run with its error inside the turn, not as a fresh alert', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', role: 'user', content: 'hello', runId: 'r-failed' },
      { id: 'worked-r-failed', role: 'worked', content: '', runId: 'r-failed', runStartedAt: '2026-10-03T09:00:00Z', runFinishedAt: '2026-10-03T09:00:02Z', workedDurationMs: 2000 },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's-failed', nextCursor: 2, highWater: 2, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'e1', sequence: 1, schemaVersion: 1, sessionId: 's-failed', runId: 'r-failed', type: 'turn_started', createdAt: '2026-10-03T09:00:00Z', payload: {} },
        { id: 'e2', sequence: 2, schemaVersion: 1, sessionId: 's-failed', runId: 'r-failed', type: 'turn_error', createdAt: '2026-10-03T09:00:02Z', payload: { error: 'the provider refused the request' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's-failed', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's-failed'
      await stream.loadMessages('s-failed')

      expect(stream.messages.value.map((m) => m.role)).toEqual(['user', 'assistant'])
      expect(stream.messages.value[1]).toMatchObject({ runId: 'r-failed', workedDurationMs: expect.any(Number), completedNormally: false })
      expect(stream.messages.value[1]?.blocks).toEqual([{ kind: 'error', id: 'error:r-failed', text: 'the provider refused the request' }])
      expect(stream.error.value).toBeNull()
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('reloads a finished turn as one that delivers its files', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', role: 'user', content: 'hello', runId: 'r-done' },
      { id: 'worked-r-done', role: 'worked', content: '', runId: 'r-done', runStartedAt: '2026-10-03T09:00:00Z', runFinishedAt: '2026-10-03T09:00:02Z', workedDurationMs: 2000 },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's-done', nextCursor: 2, highWater: 2, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'e1', sequence: 1, schemaVersion: 1, sessionId: 's-done', runId: 'r-done', type: 'turn_started', createdAt: '2026-10-03T09:00:00Z', payload: {} },
        { id: 'e2', sequence: 2, schemaVersion: 1, sessionId: 's-done', runId: 'r-done', type: 'turn_completed', createdAt: '2026-10-03T09:00:02Z', payload: { artifacts: [{ id: 'a1', name: 'report.md', relPath: 'report.md', kind: 'markdown' }] } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's-done', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's-done'
      await stream.loadMessages('s-done')

      expect(stream.messages.value[1]).toMatchObject({ runId: 'r-done', completedNormally: true })
      expect(stream.messages.value[1]?.artifacts).toHaveLength(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('reloads a steer the run was handed once, from the transcript', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', role: 'user', content: 'run the tests', runId: 'r-steer' },
      { id: 'a1', role: 'assistant', content: 'checking the build', runId: 'r-steer' },
      { id: 'u2', role: 'user', content: 'also run lint', runId: 'r-steer' },
      { id: 'a2', role: 'assistant', content: 'lint is clean', runId: 'r-steer' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's-steer', nextCursor: 1, highWater: 1, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'e1', sequence: 1, schemaVersion: 1, sessionId: 's-steer', runId: 'r-steer', type: 'input_delivered', createdAt: '2026-10-03T09:00:01Z', payload: { text: 'also run lint' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's-steer', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's-steer'
      await stream.loadMessages('s-steer')

      expect(stream.messages.value.map((m) => m.role)).toEqual(['user', 'assistant', 'user', 'assistant'])
      expect(stream.messages.value.filter((m) => m.role === 'user' && m.content === 'also run lint')).toHaveLength(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps the projected prefix and resumes from its durable cursor after disconnect', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('stream through a reconnect')
      const first = FakeChatWebSocket.instances[0]
      expect(first).toBeTruthy()
      first!.open()

      const runEvent = (socket: FakeChatWebSocket, id: string, sequence: number, runId: string, type: string, payload: Record<string, unknown>) => {
        socket.message({
          op: 'run_event',
          data: {
            id,
            sequence,
            type,
            run_id: runId,
            session_id: 'session-reconnect',
            created_at: `2026-06-14T00:00:0${sequence}.000Z`,
            payload,
          },
        })
      }
      runEvent(first!, 'evt-1', 1, 'run-current', 'turn_started', {})
      runEvent(first!, 'evt-2', 2, 'run-current', 'assistant_delta', { text: 'partial' })
      expect(stream.messages.value[stream.messages.value.length - 1]?.content).toBe('partial')

      first!.close()
      // The retry is found by what it says, not by where it lands in the list:
      // a session observer opens its own socket too, and which of the two is
      // created first is not part of the contract under test.
      let retry: FakeChatWebSocket | undefined
      await vi.waitFor(() => {
        for (const candidate of FakeChatWebSocket.instances) {
          if (candidate === first || candidate.readyState !== FakeChatWebSocket.CONNECTING) continue
          candidate.open()
          if (String(JSON.parse(candidate.sent[0] ?? '{}').op ?? '') === 'resume_connection') {
            retry = candidate
          }
        }
        expect(retry).toBeTruthy()
      }, { timeout: 2500 })
      const resume = JSON.parse(retry!.sent[0] ?? '{}') as Record<string, unknown>
      expect(resume).toMatchObject({
        op: 'resume_connection',
        run_id: 'run-current',
        cursor: 2,
      })
      expect(stream.messages.value[stream.messages.value.length - 1]?.content).toBe('partial')

      // The session tail can contain another run. It must neither overwrite
      // this request's partial answer nor terminate this request socket.
      runEvent(retry!, 'evt-3', 3, 'run-other', 'turn_completed', { text: 'other answer' })
      expect(retry!.readyState).toBe(FakeChatWebSocket.OPEN)
      expect(stream.messages.value[stream.messages.value.length - 1]?.content).toBe('partial')

      runEvent(retry!, 'evt-4', 4, 'run-current', 'assistant_delta', { text: ' response' })
      runEvent(retry!, 'evt-5', 5, 'run-current', 'turn_completed', { text: 'partial response' })
      await pendingSend
      expect(stream.messages.value.find((message) => message.runId === 'run-current')?.content).toBe('partial response')
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('renders progress only from plan_updated run events', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('implement a multi-step change')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>

      socket.message({
        op: 'plan',
        request_id: sent.request_id,
        data: {
          plan_id: 'legacy-plan',
          question: 'implement a multi-step change',
          steps: [{ step_id: 'ignored', description: 'Ignored' }],
        },
      })
      const afterLegacyPlan = stream.messages.value[stream.messages.value.length - 1]
      expect(afterLegacyPlan?.plan).toBeUndefined()
      expect(afterLegacyPlan?.planBlocks).toBeUndefined()
      expect(afterLegacyPlan?.planUpdates).toBeUndefined()

      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          type: 'plan_updated',
          run_id: 'run-1',
          session_id: 's1',
          created_at: '2026-06-14T00:00:00.000Z',
          payload: {
            title: 'Updated Plan',
            items: [{ id: '1', content: 'Inspect code', status: 'in_progress' }],
            completed: 0,
            total: 1,
          },
        },
      })
      const afterPlanUpdated = stream.messages.value[stream.messages.value.length - 1]
      expect(afterPlanUpdated?.planUpdates?.[0].items[0].content).toBe('Inspect code')

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'done',
        data: { elapsed_ms: 61999 },
      })
      await pendingSend
      expect(stream.messages.value[stream.messages.value.length - 1]).toMatchObject({
        role: 'assistant',
        workedDurationMs: 61999,
      })
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('keeps a subagent conversation out of the primary answer and in its own view', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('find the callers')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1',
        agent_type: 'explore',
        task_id: 'task-explore-1',
        title: 'Trace RenderFrame callers',
        task: 'find the callers',
        execution_id: 'exec-1',
      })
      runEvent('reasoning_delta', { agent_id: 'task-explore-1', text: 'weighing where to look' })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'Let me grep first.' })
      runEvent('tool_call_started', {
        step_id: 'call-1',
        tool_name: 'shell',
        card_facts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'rg caller' },
        tool_meta: { tool_name: 'shell', status: 'running', agent_id: 'task-explore-1' },
      })
      runEvent('tool_call_completed', {
        step_id: 'call-1',
        tool_name: 'shell',
        card_facts: {
          v: 1,
          tool: 'shell',
          status: 'completed',
          action: 'Ran',
          target: 'rg caller 3 matches',
          result: { shell: { stdout: 'pkg/run/subagent.go:1', stderr: '', exitCode: 0 } },
        },
        tool_meta: { tool_name: 'shell', status: 'completed', agent_id: 'task-explore-1' },
      })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'Three callers, all in pkg/run.' })
      runEvent('usage_delta', { agent_id: 'task-explore-1', input_tokens: 1200, output_tokens: 300 })
      runEvent('subagent_ended', {
        agent_id: 'task-explore-1',
        agent_type: 'explore',
        task_id: 'task-explore-1',
        status: 'ok',
        execution_id: 'exec-1',
      })
      // The primary agent's own answer, which is the only text the
      // conversation may show.
      runEvent('assistant_delta', { text: 'I checked with a subagent.' })

      const primary = stream.messages.value[stream.messages.value.length - 1]
      expect(primary?.content).toBe('I checked with a subagent.')
      expect(primary?.content).not.toContain('Three callers')
      // The conversation still says a subagent ran — one card of its own
      // (this dispatch had no calling tool), its row opening the agent's view.
      const standalone = (primary?.blocks ?? []).find((b) => b.kind === 'subagent')
      expect(standalone).toMatchObject({ id: 'subagent-exec:exec-1' })
      const standaloneStep = (standalone as Extract<TimelineBlock, { kind: 'subagent' }>)?.step
      expect(standaloneStep?.subagentCall?.tasks[0]).toMatchObject({ title: 'Trace RenderFrame callers' })
      expect(stream.subagentCallTasks.get('subagent-exec:exec-1')?.get(0)).toMatchObject({
        agentId: 'task-explore-1',
        status: 'done',
      })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect(entry).toBeTruthy()
      expect(entry?.status).toBe('done')
      expect(entry?.inputTokens).toBe(1200)
      expect(entry?.outputTokens).toBe(300)
      // Ordered exactly as the subagent produced it: the prompt it was given,
      // its thinking, the text before the call, the call, its conclusion, and
      // the worked line that closes the execution.
      expect(entry?.blocks.map((block) => block.kind)).toEqual([
        'prompt',
        'thinking',
        'assistant',
        'tool',
        'assistant',
        'worked',
      ])
      const [prompt, thinking, preamble, toolBlock, answer] = entry!.blocks
      expect(prompt).toMatchObject({ kind: 'prompt', text: 'find the callers' })
      expect(thinking).toMatchObject({ kind: 'thinking', text: 'weighing where to look' })
      expect(preamble).toMatchObject({ kind: 'assistant', text: 'Let me grep first.' })
      expect(toolBlock).toMatchObject({
        kind: 'tool',
        step: {
          toolName: 'shell',
          status: 'completed',
          cardFacts: {
            v: 1,
            tool: 'shell',
            status: 'completed',
            action: 'Ran',
            target: 'rg caller 3 matches',
            result: { shell: { stdout: 'pkg/run/subagent.go:1' } },
          },
        },
      })
      expect(answer).toMatchObject({ kind: 'assistant', text: 'Three callers, all in pkg/run.' })

      // Repeating exactly the same continue instruction is still another
      // historical prompt, and a non-streaming continuation contributes its
      // own final assistant block instead of being hidden by the old answer.
      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1',
        task: 'find the callers', execution_id: 'exec-2',
      })
      runEvent('subagent_ended', {
        agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1',
        status: 'ok', output: 'No additional callers.', execution_id: 'exec-2',
      })
      const continued = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect(continued?.blocks.filter((block) => block.kind === 'prompt')).toHaveLength(2)
      expect(continued?.blocks[continued.blocks.length - 2]).toMatchObject({ kind: 'assistant', text: 'No additional callers.' })
      // The second execution closes with its own worked line.
      expect(continued?.blocks[continued.blocks.length - 1]?.kind).toBe('worked')

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'I checked with a subagent.',
        data: { elapsed_ms: 1200 },
      })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('closes streamed text when thinking starts, as text closes thinking', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('check the ledger')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('subagent_spawned', {
        agent_id: 'task-r', agent_type: 'explore', task_id: 'task-r',
        task: 'check the ledger', execution_id: 'exec-1',
      })
      runEvent('assistant_delta', { agent_id: 'task-r', text: 'step one.' })
      runEvent('reasoning_delta', { agent_id: 'task-r', text: 'weighing' })
      runEvent('assistant_delta', { agent_id: 'task-r', text: 'step two.' })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-r')
      const blocks = entry?.blocks.filter((block) => block.kind === 'assistant' || block.kind === 'thinking') ?? []
      expect(blocks.map((block) => block.kind)).toEqual(['assistant', 'thinking', 'assistant'])
      // A block of one kind ends when a block of the other starts, in either
      // direction: the text before the thinking is closed, so the text after
      // it is its own block rather than a repeat of the whole answer.
      expect(blocks[0]).toMatchObject({ kind: 'assistant', text: 'step one.', open: false })
      expect(blocks[2]).toMatchObject({ kind: 'assistant', text: 'step two.', open: true })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'checked',
        data: { elapsed_ms: 1000 },
      })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('seals the streamed assistant block on assistant_done and opens a new one after it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('two blocks')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 'web-seal' })
      socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-seal', session_id: 'web-seal' })
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        run_id: 'run-seal',
        session_id: 'web-seal',
        data: { type, run_id: 'run-seal', session_id: 'web-seal', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('assistant_delta', { text: 'first block' })
      runEvent('assistant_done', {})
      runEvent('assistant_delta', { text: 'second block' })

      const turn = stream.messages.value[1]
      const blocks = (turn?.blocks ?? []).filter((block) => block.kind === 'assistant')
      // Without the seal the two deltas merge into one open block; with it the
      // first is closed and the second opens a block of its own.
      expect(blocks).toHaveLength(2)
      expect(blocks[0]).toMatchObject({ kind: 'assistant', text: 'first block', open: false })
      expect(blocks[1]).toMatchObject({ kind: 'assistant', text: 'second block', open: true })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        run_id: 'run-seal',
        session_id: 'web-seal',
        text: 'done',
        data: { elapsed_ms: 1000 },
      })
      await pendingSend.catch(() => {})
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('closes each execution of one subagent with its own worked line', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('review twice')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const at = (seconds: number) => new Date(Date.parse('2026-06-14T00:00:00.000Z') + seconds * 1000).toISOString()
      const runEvent = (type: string, payload: Record<string, unknown>, seconds: number) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: at(seconds), payload },
      })

      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'explore', task_id: 'task-1',
        task: 'first pass', execution_id: 'exec-1',
      }, 1)
      runEvent('subagent_ended', { agent_id: 'task-1', agent_type: 'explore', status: 'ok', execution_id: 'exec-1' }, 61)
      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'explore', task_id: 'task-1',
        task: 'continue', execution_id: 'exec-2',
      }, 300)
      runEvent('subagent_ended', { agent_id: 'task-1', agent_type: 'explore', status: 'ok', execution_id: 'exec-2' }, 330)
      // A redelivered end is one delivery too many, not a second execution.
      runEvent('subagent_ended', { agent_id: 'task-1', agent_type: 'explore', status: 'ok', execution_id: 'exec-2' }, 331)

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-1')
      const worked = entry?.blocks.filter((block) => block.kind === 'worked') ?? []
      expect(worked).toHaveLength(2)
      expect(worked[0]).toMatchObject({ kind: 'worked', id: 'worked:exec-1', durationMs: 60_000 })
      expect(worked[1]).toMatchObject({ kind: 'worked', id: 'worked:exec-2', durationMs: 30_000 })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'reviewed',
        data: { elapsed_ms: 1000 },
      })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('reports the checklist on the working line as structure', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('fix the flow')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      // The conversation's plan: the working line carries its counters.
      runEvent('plan_updated', {
        title: 'Updated Plan',
        completed: 2, total: 5,
        items: [{ id: 'a', content: 'Fix the reducer', status: 'in_progress' }],
      })
      // A shell call starts the working line, the way every run does.
      runEvent('tool_call_started', { tool_name: 'shell' })
      const line = formatRuntimeStatusLabel(stream.runtimeStatus.value)
      expect(line.label).not.toContain('Tasks')
      expect(line.plan).toEqual({ done: 2, total: 5 })

      // A subagent's own plan lands in its own transcript, with the same
      // facts its worked line will close with.
      runEvent('subagent_spawned', {
        agent_id: 'task-2', agent_type: 'explore', task_id: 'task-2',
        task: 'read the source', execution_id: 'exec-9',
      })
      runEvent('plan_updated', {
        agent_id: 'task-2',
        title: 'Updated Plan',
        completed: 1, total: 3,
        items: [{ id: 'b', content: 'Read the source', status: 'in_progress' }],
      })
      const entry = stream.subagents.value.find((row) => row.agentId === 'task-2')
      expect(entry?.plan).toEqual({ done: 1, total: 3 })

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'done',
        data: { elapsed_ms: 1000 },
      })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('keeps a subagent todo list in that subagent view and off the conversation', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('migrate feedback')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1',
        task: 'read the source', execution_id: 'exec-1',
      })
      // The conversation's own plan.
      runEvent('plan_updated', {
        title: 'Updated Plan', completed: 1, total: 2,
        items: [{ id: 'a', content: 'Check the target', status: 'in_progress' }],
      })
      // The subagent's plan, which belongs to its own view.
      runEvent('plan_updated', {
        agent_id: 'task-explore-1',
        title: 'Updated Plan', completed: 0, total: 3,
        items: [{ id: 'b', content: 'Read the source', status: 'in_progress' }],
      })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      const planBlocks = entry?.blocks.filter((block) => block.kind === 'plan') ?? []
      expect(planBlocks).toHaveLength(1)
      expect(planBlocks[0]).toMatchObject({
        kind: 'plan',
        plan: { total: 3 },
      })
      // The subagent's working line facts are its own, from the same payload.
      expect(entry?.plan).toEqual({ done: 0, total: 3 })

      // The conversation keeps only its own, and its progress line is not
      // overwritten by the worker's checklist.
      const primary = stream.messages.value[stream.messages.value.length - 1]
      expect(primary?.planUpdates).toHaveLength(1)
      expect(primary?.planUpdates?.[0]).toMatchObject({ total: 2 })
      expect(stream.runtimeStatus.value.planTotal).toBe(2)

      socket.message({
        op: 'run_completed',
        request_id: sent.request_id,
        text: 'done',
        data: { elapsed_ms: 10 },
      })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  // Thinking is part of the turn that did it, not a turn of its own: the two
  // rows the runtime writes for it are one message whose timeline reads
  // thinking, then the answer - the order the user watched it arrive in.
  it('keeps a reasoning row inside the turn it belongs to', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValueOnce([
      { id: 'reasoning-1', role: 'reasoning', content: 'line 01\nline 02\nline 03' },
      { id: 'assistant-1', role: 'assistant', content: 'done' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      await stream.loadMessages('s1')

      expect(chatMessagesSpy).toHaveBeenCalledWith('s1', 200)
      expect(stream.messages.value).toHaveLength(1)
      expect(stream.messages.value[0]).toMatchObject({ role: 'assistant', content: 'done' })
      expect(stream.messages.value[0]?.blocks).toEqual([
        { kind: 'thinking', text: 'line 01\nline 02\nline 03', open: false, startedAt: 0 },
        { kind: 'assistant', text: 'done', open: false },
      ])
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // Plan 173: the main conversation loads one newest page and pages earlier
  // rows in by keyset — before = the oldest row id on screen — while a
  // subagent worker's session keeps its full read: the contract the worker
  // replay relies on, which nobody may "fix" along with the main view.
  it('pages the main session one page at a time and keeps worker reads full', async () => {
    const spawnEvent = {
      id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'child-1',
      type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z',
      payload: {
        agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect history',
        parentRunId: 'parent-1', executionId: 'exec-1', workerSessionId: 'worker-1',
      },
    }
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string, _limit?: number, before?: number) => {
      if (sessionId === 'worker-1') return [] as never
      if (before === 11) return [{ rowId: 10, id: 'm0', role: 'user', content: 'first' }] as never
      return [
        { rowId: 11, id: 'm1', role: 'user', content: 'second' },
        { rowId: 12, id: 'a1', role: 'assistant', content: 'the answer' },
      ] as never
    })
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 1, highWater: 1, hasMore: false, schemaVersion: 1, events: [spawnEvent],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')
      // The main view asks for one newest page, not the whole transcript;
      // the worker session is a different contract and reads everything.
      expect(chatMessagesSpy).toHaveBeenCalledWith('s1', 200)
      expect(chatMessagesSpy).toHaveBeenCalledWith('worker-1', 0)
      // Two transcript rows, plus the spawn event's own projected card.
      expect(stream.messages.value).toHaveLength(3)

      // Paging backwards rides the keyset cursor and prepends the page.
      const added = await stream.loadOlderMessages()
      expect(added).toBe(1)
      expect(chatMessagesSpy).toHaveBeenLastCalledWith('s1', 200, 11)
      expect(stream.messages.value).toHaveLength(4)
      expect(stream.messages.value[0]).toMatchObject({ role: 'user', content: 'first' })
      expect(stream.olderExhausted.value).toBe(false)

      // An empty page ends the paging for good: no further requests.
      chatMessagesSpy.mockResolvedValue([] as never)
      chatMessagesSpy.mockResolvedValueOnce([] as never)
      await stream.loadOlderMessages()
      expect(stream.olderExhausted.value).toBe(true)
      await stream.loadOlderMessages()
      expect(chatMessagesSpy).toHaveBeenCalledTimes(4)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // A reasoning row carries how long the block was thought, so a reload draws
  // the same "Thought for Ns" the live view showed.
  it("reads a reasoning row's stored duration into the thinking block", async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValueOnce([
      {
        id: 'reasoning-1',
        role: 'reasoning',
        content: 'line 01\nline 02',
        partsJson: JSON.stringify([
          { type: 'text', text: 'line 01\nline 02' },
          { type: 'reasoning_timing', duration_ms: 12000 },
        ]),
      },
      { id: 'assistant-1', role: 'assistant', content: 'done' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      await stream.loadMessages('s1')

      expect(stream.messages.value[0]?.blocks).toEqual([
        { kind: 'thinking', text: 'line 01\nline 02', open: false, startedAt: 0, durationMs: 12000 },
        { kind: 'assistant', text: 'done', open: false },
      ])
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('surfaces history load failures and clears them after retry without blanking projected history', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages')
      .mockRejectedValueOnce(new Error('history offline'))
      .mockResolvedValueOnce([
        { id: 'assistant-restored', role: 'assistant', content: 'restored history' },
      ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'retry-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({
      sessionId: 'retry-session', records: [],
    })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'retry-session'
      stream.messages.value = [
        { id: 'assistant-visible', role: 'assistant', content: 'still visible' },
      ]

      await stream.loadMessages('retry-session')

      expect(stream.historyLoading.value).toBe(false)
      expect(stream.historyError.value).toContain('history offline')
      expect(stream.messages.value).toEqual([
        expect.objectContaining({ id: 'assistant-visible', content: 'still visible' }),
      ])

      await stream.loadMessages('retry-session')

      expect(stream.historyLoading.value).toBe(false)
      expect(stream.historyError.value).toBeNull()
      expect(stream.messages.value).toEqual([
        expect.objectContaining({ id: 'assistant-restored', content: 'restored history' }),
      ])
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('does not silently accept a failed canonical event history as a complete legacy replay', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'assistant-restored', role: 'assistant', content: 'restored history' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents')
      .mockRejectedValueOnce(new Error('canonical history offline'))
      .mockResolvedValueOnce({
        sessionId: 'event-retry-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({
      sessionId: 'event-retry-session', records: [],
    })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'event-retry-session'
      stream.messages.value = [{ id: 'assistant-visible', role: 'assistant', content: 'still visible' }]

      await stream.loadMessages('event-retry-session')

      expect(stream.historyError.value).toContain('canonical history offline')
      expect(stream.messages.value[0]).toMatchObject({ id: 'assistant-visible', content: 'still visible' })

      await stream.loadMessages('event-retry-session')

      expect(stream.historyError.value).toBeNull()
      expect(stream.messages.value[0]).toMatchObject({ id: 'assistant-restored', content: 'restored history' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps existing history visible when the server declares an unknown event schema', async () => {
	const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
	  { id: 'replacement', role: 'assistant', content: 'must not replace current history' },
	] as never)
	const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
	  sessionId: 'future-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 2, events: [],
	} as never)
	const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'future-session', records: [] })
	try {
	  const stream = useChatStream()
	  stream.sessionId.value = 'future-session'
	  stream.messages.value = [{ id: 'visible', role: 'assistant', content: 'keep me' }]

	  await stream.loadMessages('future-session')

	  expect(stream.historyError.value).toContain('Unsupported session event schema 2')
	  expect(stream.messages.value).toEqual([{ id: 'visible', role: 'assistant', content: 'keep me' }])
	} finally {
	  chatMessagesSpy.mockRestore()
	  sessionEventsSpy.mockRestore()
	  legacySpy.mockRestore()
	}
  })

  it('replays a complete subagent transcript onto the assistant turn that dispatched it', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: 'first', runId: '' },
      { id: 'assistant-1', role: 'assistant', content: 'first answer', runId: 'parent-1' },
      { id: 'user-2', role: 'user', content: 'second', runId: '' },
      { id: 'assistant-2', role: 'assistant', content: 'second answer', runId: 'parent-2' },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-1', nextCursor: 8, highWater: 8, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect history', parentRunId: 'parent-1', executionId: 'exec-1' } },
        { id: 'reason-1', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'reasoning_delta', createdAt: '2026-09-06T00:00:02Z', payload: { agentId: 'agent-1', text: 'checking' } },
        { id: 'reason-done-1', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'reasoning_done', createdAt: '2026-09-06T00:00:03Z', payload: { agentId: 'agent-1' } },
        { id: 'tool-1', sequence: 4, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'tool_call_completed', createdAt: '2026-09-06T00:00:04Z', payload: { stepId: 'read-1', toolName: 'read_file', displayBody: 'source body', toolMeta: { agentId: 'agent-1', status: 'completed' } } },
        { id: 'approval-1', sequence: 5, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'approval_requested', createdAt: '2026-09-06T00:00:05Z', payload: { agentId: 'agent-1', actionId: 'action-1', actionKind: 'shell', message: 'run tests' } },
        { id: 'approval-2', sequence: 6, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'approval_resolved', createdAt: '2026-09-06T00:00:06Z', payload: { agentId: 'agent-1', actionId: 'action-1', actionKind: 'shell', decision: 'approved' } },
        { id: 'answer-1', sequence: 7, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'assistant_delta', createdAt: '2026-09-06T00:00:07Z', payload: { agentId: 'agent-1', text: 'all checks passed' } },
        { id: 'ended-1', sequence: 8, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: '2026-09-06T00:00:08Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-1', status: 'ok' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')

      // The run's own turn carries the execution's card — a block of its
      // own, keyed by the execution — and the unrelated turn carries none.
      const first = (stream.messages.value[1].blocks ?? []).find((b) => b.kind === 'subagent')
      expect(first).toMatchObject({ id: 'subagent-exec:exec-1' })
      expect((stream.messages.value[3].blocks ?? []).some((b) => b.kind === 'subagent')).toBe(false)
      expect(stream.subagentCallTasks.get('subagent-exec:exec-1')?.get(0)).toMatchObject({
        agentId: 'agent-1',
        status: 'done',
      })
      const agent = stream.subagents.value.find((record) => record.agentId === 'agent-1')
      expect(agent?.status).toBe('done')
      expect(agent?.blocks.map((block) => block.kind)).toEqual(['prompt', 'thinking', 'tool', 'approval', 'assistant', 'worked'])
      expect(agent?.blocks.some((block) => block.kind === 'approval' && block.status === 'approved')).toBe(true)
      expect(agent?.blocks.find((block) => block.kind === 'thinking')).toMatchObject({
        id: 'reason-1',
        startedAt: Date.parse('2026-09-06T00:00:02Z'),
        durationMs: 1000,
      })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // A letter replays as the letter it was live: the persisted delivery event
  // carries the origin and the identity the engine derived, so a reloaded tab
  // draws the same card — and an old event with no origin still replays as the
  // user's own block, never sniffed into a letter.
  it('replays a delivered peer letter as a letter block and an old delivery as the user’s', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: 'first', runId: '' },
      { id: 'assistant-1', role: 'assistant', content: 'first answer', runId: 'parent-1' },
    ])
    const envelope = '<cross-session-message from="uds:/tmp/a.sock" from-name="builder">please review a.go</cross-session-message>'
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-1', nextCursor: 4, highWater: 4, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect history', parentRunId: 'parent-1', executionId: 'exec-1' } },
        { id: 'letter-1', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_input_delivered', createdAt: '2026-09-06T00:00:02Z', payload: { agentId: 'agent-1', executionId: 'exec-1', text: envelope, origin: 'peer', fromName: 'builder', peerMark: 'bu', peerTone: 2, peerBody: 'please review a.go' } },
        { id: 'user-1', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_input_delivered', createdAt: '2026-09-06T00:00:03Z', payload: { agentId: 'agent-1', executionId: 'exec-1', text: 'keep going' } },
        { id: 'ended-1', sequence: 4, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: '2026-09-06T00:00:04Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-1', status: 'ok' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')

      const agent = stream.subagents.value.find((record) => record.agentId === 'agent-1')
      expect(agent?.blocks.map((block) => block.kind)).toEqual(['prompt', 'letter', 'user', 'worked'])
      expect(agent?.blocks.find((block) => block.kind === 'letter')).toMatchObject({
        id: 'letter-1',
        fromName: 'builder', mark: 'bu', tone: 2, body: 'please review a.go',
        content: envelope, createdAt: Date.parse('2026-09-06T00:00:02Z'),
      })
      expect(agent?.blocks.find((block) => block.kind === 'user')).toMatchObject({ id: 'user-1', text: 'keep going' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })
  // Plan 017: a reloaded subagent's words come from its own worker session's
  // transcript, not from replaying its per-token deltas. The rows the runtime
  // wrote there are the same blocks the event stream carries, so the view is
  // identical whichever source the reload reads.
  describe('a subagent reads its words from its worker transcript', () => {
    const primaryRows = [
      { id: 'user-1', role: 'user', content: 'delegate it' },
      { id: 'assistant-1', role: 'assistant', content: 'done', runId: 'parent-1' },
    ]
    const events = [
      { id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect history', parentRunId: 'parent-1', executionId: 'exec-1', workerSessionId: 'worker-1' } },
      { id: 'reason-1', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'reasoning_delta', createdAt: '2026-09-06T00:00:02Z', payload: { agentId: 'agent-1', text: 'checking' } },
      { id: 'reason-done-1', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'reasoning_done', createdAt: '2026-09-06T00:00:03Z', payload: { agentId: 'agent-1' } },
      { id: 'tool-1', sequence: 4, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'tool_call_completed', createdAt: '2026-09-06T00:00:04Z', payload: { stepId: 'read-1', toolName: 'read_file', displayBody: 'source body', toolMeta: { agentId: 'agent-1', status: 'completed' } } },
      { id: 'answer-1', sequence: 5, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'assistant_delta', createdAt: '2026-09-06T00:00:05Z', payload: { agentId: 'agent-1', text: 'all checks passed' } },
      { id: 'ended-1', sequence: 6, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: '2026-09-06T00:00:06Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-1', status: 'ok' } },
    ]
    // The same execution as the runtime wrote it into its own worker session:
    // the dispatching prompt, one thinking block, one answered tool call, the
    // answer. The prompt is a user row (a message, not a block) and the worked
    // line is the last row, so neither adds a block the worker path draws.
    const workerRows = [
      { id: 'w-user', role: 'user', content: 'inspect history', runId: 'child-1' },
      { id: 'w-reason', role: 'reasoning', content: 'checking', runId: 'child-1' },
      { id: 'w-call', role: 'assistant', content: '', runId: 'child-1', partsJson: JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id: 'read-1', type: 'function', function: { name: 'read_file', arguments: '{}' } }] }]) },
      { id: 'w-tool', role: 'tool', content: 'source body', runId: 'child-1', toolStepId: 'read-1', partsJson: JSON.stringify([{ type: 'tool_display', body: 'source body', tool_meta_json: JSON.stringify({ tool_name: 'read_file', status: 'completed' }) }]) },
      { id: 'w-answer', role: 'assistant', content: 'all checks passed', runId: 'child-1' },
      { id: 'w-worked', role: 'worked', content: '', runId: 'child-1' },
    ]

    const shape = (blocks: TimelineBlock[]): string[] => blocks.map((block) => {
      switch (block.kind) {
        case 'prompt':
        case 'user':
        case 'assistant':
        case 'thinking':
        case 'error':
          return `${block.kind}:${block.text}`
        case 'tool':
          return `${block.kind}:${block.step.stepId}`
        default:
          return block.kind
      }
    })

    const blocksOf = (stream: ReturnType<typeof useChatStream>) =>
      shape(stream.subagents.value.find((record) => record.agentId === 'agent-1')?.blocks ?? [])

    const rawBlocks = (stream: ReturnType<typeof useChatStream>): TimelineBlock[] =>
      stream.subagents.value.find((record) => record.agentId === 'agent-1')?.blocks ?? []

    const reload = async () => {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')
      return stream
    }

    it('rebuilds the words from the worker rows, matching the event replay', async () => {
      const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 'session-1', nextCursor: events.length, highWater: events.length, hasMore: false, schemaVersion: 1, events } as never)
      const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string) => (sessionId === 'worker-1' ? workerRows : primaryRows) as never)
      try {
        const fromWorker = await reload()
        // The worker transcript really is the source: the thinking block carries
        // the reload shape a transcript row rebuilds (startedAt 0), not the live
        // delta shape the event path streams.
        expect(chatMessagesSpy).toHaveBeenCalledWith('worker-1', 0)
        expect(rawBlocks(fromWorker).find((block) => block.kind === 'thinking')).toMatchObject({ startedAt: 0 })
        // Re-run with the worker session out of reach: the same events alone
        // must rebuild the same words, which is what the swap has to preserve.
        chatMessagesSpy.mockImplementation(async () => primaryRows as never)
        const fromEvents = await reload()
        expect(rawBlocks(fromEvents).find((block) => block.kind === 'thinking')).toMatchObject({ startedAt: Date.parse('2026-09-06T00:00:02Z') })
        expect(blocksOf(fromWorker)).toEqual(blocksOf(fromEvents))
        expect(blocksOf(fromWorker)).toEqual([
          'prompt:inspect history',
          'thinking:checking',
          'tool:read-1',
          'assistant:all checks passed',
          'worked',
        ])
      } finally {
        chatMessagesSpy.mockRestore()
        sessionEventsSpy.mockRestore()
        legacySpy.mockRestore()
      }
    })

    it('falls back to the event replay when the worker session is gone', async () => {
      const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 'session-1', nextCursor: events.length, highWater: events.length, hasMore: false, schemaVersion: 1, events } as never)
      const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string) => {
        if (sessionId === 'worker-1') throw new Error('worker session gone')
        return primaryRows as never
      })
      try {
        const stream = await reload()
        expect(blocksOf(stream)).toEqual([
          'prompt:inspect history',
          'thinking:checking',
          'tool:read-1',
          'assistant:all checks passed',
          'worked',
        ])
      } finally {
        chatMessagesSpy.mockRestore()
        sessionEventsSpy.mockRestore()
        legacySpy.mockRestore()
      }
    })

    const replayFrom = async (log: typeof events, rows: Record<string, unknown>[]) => {
      const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 'session-1', nextCursor: log.length, highWater: log.length, hasMore: false, schemaVersion: 1, events: log } as never)
      const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string) => (sessionId === 'worker-1' ? rows : primaryRows) as never)
      try {
        return blocksOf(await reload())
      } finally {
        chatMessagesSpy.mockRestore()
        sessionEventsSpy.mockRestore()
        legacySpy.mockRestore()
      }
    }

    // The durable log keeps no text deltas — they are pushed, never stored —
    // so a reload has the call and the end to walk the rows by. One block per
    // event left the thinking before the call and the answer after it out of
    // the reloaded view.
    it('draws every block when the log holds no text deltas', async () => {
      const durable = events.filter((evt) => !['reasoning_delta', 'reasoning_done', 'assistant_delta'].includes(evt.type))
      expect(await replayFrom(durable, workerRows)).toEqual([
        'prompt:inspect history',
        'thinking:checking',
        'tool:read-1',
        'assistant:all checks passed',
        'worked',
      ])
    })

    // A reload draws the call's card from the worker rows, and the call still
    // lands on its card task: the reloaded card names the subagent's last call
    // the way the live card did.
    it('keeps the card naming the subagent’s last call after a reload', async () => {
      const durable = events.filter((evt) => !['reasoning_delta', 'reasoning_done', 'assistant_delta'].includes(evt.type))
      const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 'session-1', nextCursor: durable.length, highWater: durable.length, hasMore: false, schemaVersion: 1, events: durable } as never)
      const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
      const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string) => (sessionId === 'worker-1' ? workerRows : primaryRows) as never)
      try {
        const stream = await reload()
        const task = stream.subagentCallTasks.get('subagent-exec:exec-1')?.get(0)
        expect(task?.latestTool).toBe('read_file')
        expect(task?.toolCount).toBe(1)
      } finally {
        chatMessagesSpy.mockRestore()
        sessionEventsSpy.mockRestore()
        legacySpy.mockRestore()
      }
    })

    // Every execution of a subagent shares its run id and its worker session.
    // Kept as one body per run, a subagent_continue's words were drawn into
    // the execution before it, ahead of the message that asked for them.
    it('keeps each execution of a continued subagent in its own place', async () => {
      const at = (s: number) => `2026-09-06T00:00:${String(s).padStart(2, '0')}Z`
      const durable = [
        events[0],
        events[3],
        { ...events[5], payload: { ...events[5].payload, executionId: 'exec-1' } },
        { id: 'spawn-2', sequence: 7, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: at(7), payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'keep going', parentRunId: 'parent-1', executionId: 'exec-2', workerSessionId: 'worker-1' } },
        { id: 'tool-2', sequence: 8, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'tool_call_started', createdAt: at(8), payload: { stepId: 'read-2', toolName: 'read_file', toolMeta: { agentId: 'agent-1', status: 'running' } } },
        { id: 'ended-2', sequence: 9, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: at(9), payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-2', status: 'cancelled', error: 'cancelled' } },
      ]
      const rows = [
        ...workerRows.filter((row) => row.role !== 'worked'),
        { id: 'w2-user', role: 'user', content: 'keep going', runId: 'child-1' },
        { id: 'w2-reason', role: 'reasoning', content: 'looking again', runId: 'child-1' },
        { id: 'w2-call', role: 'assistant', content: '', runId: 'child-1', partsJson: JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id: 'read-2', type: 'function', function: { name: 'read_file', arguments: '{}' } }] }]) },
        { id: 'w2-tool', role: 'tool', content: "Error executing tool 'read_file': context canceled", runId: 'child-1', toolStepId: 'read-2', partsJson: JSON.stringify([{ type: 'tool_display', body: 'context canceled', tool_meta_json: JSON.stringify({ tool_name: 'read_file', status: 'failed' }) }]) },
      ]
      expect(await replayFrom(durable as typeof events, rows)).toEqual([
        'prompt:inspect history',
        'thinking:checking',
        'tool:read-1',
        'assistant:all checks passed',
        'worked',
        'prompt:keep going',
        'thinking:looking again',
        'tool:read-2',
        'stopped',
        'worked',
      ])
    })
  })

  // A call stopped while it waited for an approval never gets a completion of
  // its own; the end of its subagent's execution settles its card the way a
  // stopped turn's are, instead of leaving it pending for good.
  it('settles a subagent card left pending when its execution ends', async () => {
    const log = [
      { id: 'spawn', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect', parentRunId: 'parent-1', executionId: 'exec-1' } },
      { id: 'gate', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'tool_call_completed', createdAt: '2026-09-06T00:00:02Z', payload: { stepId: 'shell-1', toolName: 'shell', toolMeta: { agentId: 'agent-1', toolName: 'shell', status: 'awaiting approval' } } },
      { id: 'ended', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: '2026-09-06T00:00:03Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-1', status: 'cancelled', error: 'cancelled' } },
    ]
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 'session-1', nextCursor: log.length, highWater: log.length, hasMore: false, schemaVersion: 1, events: log } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([] as never)
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')
      const card = stream.subagents.value.find((record) => record.agentId === 'agent-1')?.blocks.find((block) => block.kind === 'tool')
      expect(card?.kind === 'tool' ? card.step.status : '').toBe('canceled')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('replays primary run metadata through the same event projection as live updates', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: 'change it' },
      { id: 'assistant-1', role: 'assistant', content: 'changed', runId: 'parent-1' },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-1', nextCursor: 6, highWater: 6, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'start-1', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'turn_started', createdAt: '2026-09-06T00:00:01Z', payload: {} },
        { id: 'plan-1', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'plan_updated', createdAt: '2026-09-06T00:00:02Z', payload: { title: 'Repair plan', completed: 1, total: 2, items: [{ id: 'a', content: 'Persist events', status: 'completed' }] } },
        { id: 'tool-1', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'tool_call_started', createdAt: '2026-09-06T00:00:03Z', payload: { stepId: 'call-1', toolName: 'shell', description: 'run tests' } },
        { id: 'diff-1', sequence: 4, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'turn_diff_updated', createdAt: '2026-09-06T00:00:04Z', payload: { files: [{ path: 'main.go', status: 'modified', added: 2, deleted: 1 }] } },
        { id: 'answer-1', sequence: 5, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'assistant_delta', createdAt: '2026-09-06T00:00:05Z', payload: { text: 'changed' } },
        { id: 'done-1', sequence: 6, schemaVersion: 1, sessionId: 'session-1', runId: 'parent-1', type: 'turn_completed', createdAt: '2026-09-06T00:00:06Z', payload: { text: 'changed', elapsedMs: 5000 } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')

      expect(stream.messages.value[1]).toMatchObject({
        id: 'assistant-1',
        runId: 'parent-1',
        content: 'changed',
        runStartedAt: '2026-09-06T00:00:01Z',
        runFinishedAt: '2026-09-06T00:00:06Z',
        workedDurationMs: 5000,
      })
      expect(stream.messages.value[1]?.planUpdates?.[0]?.title).toBe('Repair plan')
      expect(stream.messages.value[1]?.turnDiffs).toEqual([
        expect.objectContaining({ path: 'main.go', status: 'modified', added: 2, deleted: 1 }),
      ])
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // A session_todo call is drawn by the plan card its run's plan_updated event
  // carries; its transcript row never becomes a raw Todo tool card. A migrated
  // row with no run of its own keeps its card instead of consuming another
  // run's plan update, and only that run's rows yield to its plan card.
  it('replays session_todo rows as their run plan cards and keeps migrated rows', async () => {
    const assistantTodoCall = (rowId: number, callId: string, runId?: string) => ({
      rowId, id: `assistant-${rowId}`, role: 'assistant', content: '',
      ...(runId ? { runId } : {}),
      partsJson: JSON.stringify([{
        type: 'tool_calls',
        tool_calls: [{ id: callId, type: 'function', function: { name: 'session_todo', arguments: '{}' } }],
      }]),
    })
    const sessionTodoRow = (rowId: number, callId: string, runId?: string) => ({
      rowId, id: `tool-${rowId}`, role: 'tool', toolStepId: callId,
      ...(runId ? { runId } : {}),
      partsJson: JSON.stringify([
        { type: 'tool_result_meta', tool_call_id: callId },
        { type: 'tool_display', tool_meta_json: JSON.stringify({ tool_name: 'session_todo', status: 'completed' }) },
      ]),
    })
    const rows = [
      { rowId: 1, id: 'user-old', role: 'user', content: 'old migrated history' },
      assistantTodoCall(2, 'call-old'),
      sessionTodoRow(3, 'call-old'),
      { rowId: 4, id: 'user-new', role: 'user', content: 'new work' },
      assistantTodoCall(5, 'call-new', 'run-1'),
      sessionTodoRow(6, 'call-new', 'run-1'),
    ]
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(rows as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 1, highWater: 1, hasMore: false, schemaVersion: 1,
      events: [{
        id: 'plan-1', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'run-1',
        type: 'plan_updated', createdAt: '2026-12-19T12:00:00Z',
        payload: {
          title: 'Updated Plan', completed: 0, total: 1,
          items: [{ id: '1', content: 'new work', status: 'in_progress' }],
        },
      }],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')

      const oldTurn = stream.messages.value.find((message) => message.id === 'assistant-2')
      const oldTool = (oldTurn?.blocks ?? []).find((block) => block.kind === 'tool')
      expect(oldTool?.kind === 'tool' ? oldTool.step.stepId : '').toBe('call-old')

      const newTurn = stream.messages.value.find((message) => message.id === 'assistant-5')
      expect(newTurn?.planUpdates?.[0]?.items[0]?.content).toBe('new work')
      expect((newTurn?.blocks ?? []).some((block) => block.kind === 'tool')).toBe(false)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // A subagent's worker transcript carries the raw session_todo row its call
  // wrote; live suppressed that card (ToolStepRendersAsPlan) and drew the plan
  // card from its event. Replay keeps that one card and drops the raw one.
  it('drops a subagent worker session_todo row in favour of its plan event', async () => {
    const assistantTodoCall = (rowId: number, callId: string) => ({
      rowId, id: `assistant-${rowId}`, role: 'assistant', content: '', runId: 'child-1',
      partsJson: JSON.stringify([{
        type: 'tool_calls',
        tool_calls: [{ id: callId, type: 'function', function: { name: 'session_todo', arguments: '{}' } }],
      }]),
    })
    const sessionTodoRow = (rowId: number, callId: string) => ({
      rowId, id: `tool-${rowId}`, role: 'tool', toolStepId: callId, runId: 'child-1',
      partsJson: JSON.stringify([
        { type: 'tool_result_meta', tool_call_id: callId },
        { type: 'tool_display', tool_meta_json: JSON.stringify({ tool_name: 'session_todo', status: 'completed' }) },
      ]),
    })
    const workerRows = [
      { rowId: 1, id: 'worker-user', role: 'user', content: 'inspect' },
      assistantTodoCall(2, 'call-worker'),
      sessionTodoRow(3, 'call-worker'),
      { rowId: 4, id: 'worker-answer', role: 'assistant', content: 'answer', runId: 'child-1' },
    ]
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (sessionId: string) => (
      sessionId === 'worker-1' ? workerRows : []
    ) as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 3, highWater: 3, hasMore: false, schemaVersion: 1,
      events: [
        {
          id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'child-1',
          type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z',
          payload: {
            agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'inspect',
            parentRunId: 'parent-1', executionId: 'exec-1', workerSessionId: 'worker-1',
          },
        },
        {
          id: 'plan-sub', sequence: 2, schemaVersion: 1, sessionId: 's1', runId: 'child-1',
          type: 'plan_updated', createdAt: '2026-09-06T00:00:02Z',
          payload: {
            agentId: 'agent-1', title: 'Updated Plan', total: 1, completed: 0,
            items: [{ id: 'T1', content: 'child step', status: 'in_progress' }],
          },
        },
        {
          id: 'end-1', sequence: 3, schemaVersion: 1, sessionId: 's1', runId: 'child-1',
          type: 'subagent_ended', createdAt: '2026-09-06T00:00:03Z',
          payload: {
            agentId: 'agent-1', agentType: 'explore', taskId: 'task-1',
            parentRunId: 'parent-1', executionId: 'exec-1', status: 'ok',
          },
        },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')

      const entry = stream.subagents.value.find((row) => row.agentId === 'agent-1')
      expect(entry?.blocks.some((block) => block.kind === 'plan' && block.plan.items[0]?.content === 'child step')).toBe(true)
      expect(entry?.blocks.some((block) => block.kind === 'tool' && block.step.toolName === 'session_todo')).toBe(false)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // An older transcript page arrives after the event replay already ran; its
  // plan cards are attached then, and its session_todo rows yield to them just
  // as the first page's do.
  it('attaches plan cards to a paged older history turn and drops its raw todo row', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockImplementation(async (_sessionId: string, _limit?: number, before?: number) => {
      if (before === 10) {
        return [
          { rowId: 2, id: 'older-assistant', role: 'assistant', content: 'older answer', runId: 'old-run' },
          {
            rowId: 3, id: 'older-tool', role: 'tool', toolStepId: 'call-old', runId: 'old-run',
            partsJson: JSON.stringify([{
              type: 'tool_display',
              tool_meta_json: JSON.stringify({ tool_name: 'session_todo', status: 'completed' }),
            }]),
          },
        ] as never
      }
      return [{ rowId: 10, id: 'newer-assistant', role: 'assistant', content: 'newer answer', runId: 'new-run' }] as never
    })
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 1, highWater: 1, hasMore: false, schemaVersion: 1,
      events: [{
        id: 'plan-old', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'old-run',
        type: 'plan_updated', createdAt: '2026-09-06T00:00:02Z',
        payload: {
          title: 'Updated Plan', total: 1, completed: 0,
          items: [{ id: '1', content: 'old work', status: 'in_progress' }],
        },
      }],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')
      await stream.loadOlderMessages()

      const older = stream.messages.value.find((message) => message.id === 'older-assistant')
      expect(older?.planUpdates?.[0]?.items[0]?.content).toBe('old work')
      expect((older?.blocks ?? []).some((block) => block.kind === 'tool')).toBe(false)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps subagent cards on a distinct turn when the parent produced no answer', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-old', role: 'user', content: 'old question' },
      { id: 'assistant-old', role: 'assistant', content: 'old answer', runId: 'old-run' },
      { id: 'user-new', role: 'user', content: 'delegate only' },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-1', nextCursor: 3, highWater: 3, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'start-new', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'new-run', type: 'turn_started', createdAt: '2026-09-06T00:01:01Z', payload: {} },
        { id: 'spawn-new', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-new', type: 'subagent_spawned', createdAt: '2026-09-06T00:01:02Z', payload: { agentId: 'agent-new', agentType: 'explore', taskId: 'task-new', task: 'inspect', parentRunId: 'new-run', executionId: 'child-new' } },
        { id: 'done-new', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'new-run', type: 'turn_completed', createdAt: '2026-09-06T00:01:03Z', payload: { text: '' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')

      const oldTurn = stream.messages.value.find((message) => message.id === 'assistant-old')
      expect((oldTurn?.blocks ?? []).some((b) => b.kind === 'subagent')).toBe(false)
      const host = stream.messages.value.find((message) => message.runId === 'new-run')
      expect(host).toMatchObject({ role: 'assistant', content: '' })
      const standalone = (host?.blocks ?? []).find((b) => b.kind === 'subagent')
      expect(standalone).toMatchObject({ id: 'subagent-exec:child-new' })
      expect((standalone as Extract<TimelineBlock, { kind: 'subagent' }>)?.step.subagentCall?.tasks[0])
        .toMatchObject({ title: 'inspect' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('restores one thousand primary messages and three hundred complete subagent views', async () => {
	const primaryMessages = Array.from({ length: 1000 }, (_, index) => ({
	  id: `message-${index}`,
	  role: index % 2 === 0 ? 'user' : 'assistant',
	  content: `message body ${index}`,
	  runId: index === 999 ? 'parent-bulk' : (index % 2 === 1 ? `parent-${index}` : ''),
	}))
	const events = Array.from({ length: 300 }, (_, index) => {
	  const number = index + 1
	  const sequence = index * 3
	  const agentId = `agent-${number}`
	  const childRunId = `child-${number}`
	  return [
		{ id: `spawn-${number}`, sequence: sequence + 1, schemaVersion: 1, sessionId: 'bulk-session', runId: childRunId, type: 'subagent_spawned', payload: { agentId, agentType: 'explore', taskId: `task-${number}`, task: `inspect ${number}`, parentRunId: 'parent-bulk', executionId: childRunId } },
		{ id: `answer-${number}`, sequence: sequence + 2, schemaVersion: 1, sessionId: 'bulk-session', runId: childRunId, type: 'assistant_delta', payload: { agentId, text: `result ${number}` } },
		{ id: `ended-${number}`, sequence: sequence + 3, schemaVersion: 1, sessionId: 'bulk-session', runId: childRunId, type: 'subagent_ended', payload: { agentId, agentType: 'explore', taskId: `task-${number}`, parentRunId: 'parent-bulk', executionId: childRunId, status: 'ok' } },
	  ]
	}).flat()
	const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(primaryMessages as never)
	const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
	  sessionId: 'bulk-session', nextCursor: events.length, highWater: events.length, hasMore: false, schemaVersion: 1, events,
	} as never)
	const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'bulk-session', records: [] })
	try {
	  const stream = useChatStream()
	  stream.sessionId.value = 'bulk-session'
	  await stream.loadMessages('bulk-session')

	  expect(stream.messages.value).toHaveLength(1000)
	  expect(stream.subagents.value).toHaveLength(300)
	  const host = stream.messages.value.find((message) => message.runId === 'parent-bulk')
	  // One card per execution, not two lifecycle lines per subagent.
	  expect((host?.blocks ?? []).filter((b) => b.kind === 'subagent')).toHaveLength(300)
	  expect(stream.subagents.value[0]).toMatchObject({ agentId: 'agent-1', task: 'inspect 1', status: 'done' })
	  expect(stream.subagents.value[0]?.blocks.map((block) => block.kind)).toEqual(['prompt', 'assistant'])
	  expect(stream.subagents.value[299]).toMatchObject({ agentId: 'agent-300', task: 'inspect 300', status: 'done' })
	  const lastBlocks = stream.subagents.value[299]?.blocks ?? []
	  expect(lastBlocks[lastBlocks.length - 1]).toMatchObject({ kind: 'assistant', text: 'result 300' })
	} finally {
	  chatMessagesSpy.mockRestore()
	  sessionEventsSpy.mockRestore()
	  legacySpy.mockRestore()
	}
  })

})

/**
 * Skill message cards. Both entry points a web card can come from — the live
 * WS payload and the persisted tool_meta on reload — must carry the structured
 * skill identity, and the card must label itself from that identity alone,
 * never from argument summaries or activation bodies.
 */
describe('skill message cards', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  const skillMeta = {
    tool_name: 'skill',
    status: 'completed',
    category: 'skill',
    skill_name: 'review-agent',
    skill_path: '/Users/u/.codex/skills/.system/review-agent/SKILL.md',
  }

  it('carries a peer roster and a sent message as their own facts', () => {
    const peers = {
      rows: [],
      peers: [{ name: 'proj-99', kind: 'terminal', status: 'idle', display: 'proj-99', short: '99', own: true, sameTree: true, mark: '99', tone: 2 }],
      note: 'No other agents are reachable right now.',
      send: { message: 'hello', status: 'delivered', to: 'proj-ff', peerStatus: 'busy', mark: 'ff', tone: 3 },
    }
    const cardFacts = { v: 1, tool: 'peer_list', status: 'completed', action: 'Listed agents', result: { peers } }
    const live = toolStepFromPayload({ stepId: 'c1', toolName: 'peer_list', cardFacts }, true, 'fallback')
    expect(live.cardFacts?.result?.peers).toEqual(peers)
    const row = toolStepFromRow({ toolStepId: 'c2', toolMetaJson: JSON.stringify({ tool_name: 'peer_send', status: 'completed' }), cardFacts })
    expect(row.cardFacts?.result?.peers).toEqual(peers)
    // A roster row without a name is not a row; a send with nothing in it is
    // not a send.
    expect(readableAnswerFrom({ rows: [], peers: [{ kind: 'terminal' }] })).toBeUndefined()
    expect(readableAnswerFrom({ rows: [], send: {} })).toBeUndefined()
    expect(readableAnswerFrom({ rows: [], note: '  ' })).toBeUndefined()
  })

  it('carries the answer the engine read on a live completion and on a reloaded row', () => {
    const generic = { rows: [{ depth: 0, label: 'Success', value: 'true' }, { depth: 1, bullet: true, value: 'x' }], text: 'report' }
    const cardFacts = { v: 1, tool: 'SendMessage', status: 'completed', action: 'Called', target: 'SendMessage', result: { generic } }
    const live = toolStepFromPayload({ stepId: 'c1', toolName: 'SendMessage', cardFacts }, true, 'fallback')
    expect(live.cardFacts?.result?.generic).toEqual(generic)
    // A step still running has no answer yet.
    expect(toolStepFromPayload({ stepId: 'c1', toolName: 'SendMessage', cardFacts: { v: 1, tool: 'SendMessage', status: 'running' } }, false, 'fallback').cardFacts?.result?.generic).toBeUndefined()
    const row = toolStepFromRow({ toolStepId: 'c2', toolMetaJson: JSON.stringify({ tool_name: 'TaskStop', status: 'completed' }), cardFacts })
    expect(row.cardFacts?.result?.generic).toEqual(generic)
    // Junk is no answer: nothing in it, or not the engine's shape.
    expect(readableAnswerFrom({ rows: [{ depth: 0 }] })).toBeUndefined()
    expect(readableAnswerFrom('rows')).toBeUndefined()
    expect(readableAnswerFrom(null)).toBeUndefined()
  })

  it('parses the skill identity from a live WS payload', () => {
    const step = toolStepFromPayload(
      {
        stepId: 'skill-explicit-1',
        toolName: 'skill',
        toolMeta: {
          toolName: 'skill',
          status: 'running',
          category: 'skill',
          skillName: 'review-agent',
          skillPath: '/skills/review-agent/SKILL.md',
        },
      },
      false,
      'fallback-id',
    )
    expect(step.category).toBe('skill')
    expect(step.skillName).toBe('review-agent')
    expect(step.skillPath).toBe('/skills/review-agent/SKILL.md')
    expect(step.status).toBe('running')
  })

  it('parses the skill identity from persisted tool meta on reload', () => {
    const path = '/Users/u/.codex/skills/.system/review-agent/SKILL.md'
    const step = toolStepFromRow({
      toolStepId: 'read-skill-9',
      toolMetaJson: JSON.stringify(skillMeta),
      cardFacts: {
        v: 1,
        tool: 'skill',
        status: 'completed',
        action: 'Loaded skill',
        target: 'review-agent',
        result: { skill: { name: 'review-agent', path } },
      },
    })
    expect(step.category).toBe('skill')
    expect(step.skillName).toBe('review-agent')
    expect(step.skillPath).toBe(path)
    expect(step.cardFacts?.result?.skill).toEqual({ name: 'review-agent', path })
  })

  it('carries the raw error on the facts of a failed skill load', () => {
    const rawError = 'open /skills/review-agent/SKILL.md: permission denied'
    const step = toolStepFromPayload(
      {
        stepId: 'skill-explicit-2',
        toolName: 'skill',
        error: rawError,
        cardFacts: {
          v: 1,
          tool: 'skill',
          status: 'failed',
          action: 'Failed to load skill',
          target: 'review-agent',
          errorText: rawError,
          result: { skill: { name: 'review-agent', path: '/skills/review-agent/SKILL.md' } },
        },
        toolMeta: { ...skillMeta, status: 'failed' },
      },
      true,
      'fallback-id',
    )
    expect(step.status).toBe('failed')
    expect(step.error).toBe(rawError)
    expect(step.cardFacts?.errorText).toBe(rawError)
    expect(step.cardFacts?.errorText).toContain('permission denied')
    expect(step.cardFacts?.result?.skill?.path).toBe('/skills/review-agent/SKILL.md')
  })

  it('reloads a failed card with the reason the live one showed, never the envelope', () => {
    const reason = 'run-forebrain has no draft to publish'
    const cardFacts = {
      v: 1,
      tool: 'skill_publish',
      status: 'failed',
      action: 'Failed to publish skill',
      target: 'run-forebrain',
      errorText: reason,
    }
    const live = toolStepFromPayload(
      {
        stepId: 'call-failed-publish',
        toolName: 'skill_publish',
        error: reason,
        cardFacts,
        toolMeta: { tool_name: 'skill_publish', status: 'failed', input: { name: 'run-forebrain', note: 'fix driver' } },
      },
      true,
      'fallback-id',
    )
    // The gateway reads the reason back out of the stored body (plan 425 D2);
    // the page only has to carry it onto the step.
    const rowMeta = { tool_name: 'skill_publish', status: 'failed', input: { name: 'run-forebrain' } }
    const reloaded = toolStepFromRow({
      toolStepId: 'call-failed-publish',
      toolMetaJson: JSON.stringify(rowMeta),
      cardFacts,
      error: reason,
    })
    expect(reloaded.error).toBe(live.error)
    expect(reloaded.error).toBe(reason)
    expect(reloaded.cardFacts?.errorText).toBe(reason)
    expect(reloaded.cardFacts?.errorText).not.toContain('tool skill_publish:')
  })

  it('titles the terminal card from the identity, never from arguments or bodies', () => {
    const step = toolStepFromPayload(
      {
        stepId: 'skill-explicit-3',
        toolName: 'skill',
        input: { explicit: true },
        output: '<skill>\n<name>review-agent</name>\nfollow the checklist',
        toolMeta: { ...skillMeta, status: 'completed' },
        summary: 'review-agent {"explicit":true}',
      },
      true,
      'fallback-id',
    )
    const title = skillCardTitle(step)
    expect(title).toBe('Skill review-agent')
    expect(title).not.toContain('{"explicit":true}')
    expect(title).not.toContain('<skill>')
  })

  it('titles the loading card with the progressive form', () => {
    const step = toolStepFromPayload(
      {
        stepId: 'skill-explicit-4',
        toolName: 'skill',
        toolMeta: { ...skillMeta, status: 'running' },
      },
      false,
      'fallback-id',
    )
    expect(skillCardTitle(step)).toBe('Loading skill review-agent')
  })

  it('leaves ordinary tool cards unnamed by the skill title', () => {
    expect(skillCardTitle({ stepId: 't1', toolName: 'shell',  status: 'completed' })).toBeUndefined()
  })
})

/**
 * The conversation's own timeline. A turn's tool calls and the approvals that
 * gated them used to be nowhere on the web: the live handler dropped every call
 * when no plan was running, and reload turned tool rows into assistant bubbles
 * carrying raw tool JSON. Both are checked here against the same block model the
 * subagent view uses.
 */
/**
 * A settled call's structured result. The engine hands a tool its own JSON back
 * under `output` as a string (pkg/tool/format.go reads that key), so a card
 * that draws files from the envelope — the kept plan's artifact, the files a
 * `present_files` delivered — reads it from the decoded map, never from the
 * wrapper the wire happened to carry.
 */
describe('the structured result of a settled call', () => {
  it('decodes the tool envelope under the output wrapper', () => {
    const envelope = {
      mode: 'agent',
      plan_file: '/w/plans/p/s/plan.md',
      plan_only: true,
      message: 'The user kept this plan as the deliverable.',
      artifact: { id: 'art-1', kind: 'markdown', name: 'plan.md', preview: 'markdown', size: 138 },
    }
    const step = toolStepFromPayload(
      {
        stepId: 'call-1',
        toolName: 'exit_plan_mode',
        // The wire shape the gateway sends: the tool's JSON as a string.
        output: { output: JSON.stringify(envelope) },
        displayBody: 'Kept the plan as the deliverable: /w/plans/p/s/plan.md',
        toolMeta: { tool_name: 'exit_plan_mode', invocation: 'exit_plan_mode', status: 'completed', plan_only: true },
      },
      true,
      'fallback-id',
    )

    expect(step.planOnly).toBe(true)
    const kept = planArtifactOf(step.result, 's1')
    expect(kept?.name).toBe('plan.md')
    expect(kept?.id).toBe('art-1')
  })

  it('hands over a payload that is not a JSON envelope as it is', () => {
    const gate = toolStepFromPayload(
      { stepId: 'call-2', toolName: 'shell', output: { requires_action: { id: 'a1', kind: '' } } },
      true,
      'fallback-id',
    )
    expect(gate.result).toEqual({ requires_action: { id: 'a1', kind: '' } })

    const prose = toolStepFromPayload(
      { stepId: 'call-3', toolName: 'shell', output: { output: 'not json at all' } },
      true,
      'fallback-id',
    )
    expect(prose.result).toEqual({ output: 'not json at all' })
  })

  it('draws a delivered file set from the decoded envelope too', () => {
    const step = toolStepFromPayload(
      {
        stepId: 'call-4',
        toolName: 'present_files',
        output: {
          output: JSON.stringify({
            presented: [{ id: 'a9', name: 'Q3 报告.docx', rel_path: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 1024 }],
          }),
        },
        toolMeta: { tool_name: 'present_files', status: 'completed' },
      },
      true,
      'fallback-id',
    )
    expect(artifactsOfPresentFiles(step.result, 's1').map((row) => row.name)).toEqual(['Q3 报告.docx'])
  })
})

describe('conversation tool and approval timeline', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function withFakeWebSocket(run: () => Promise<void> | void) {
    return async () => {
      const originalWebSocket = globalThis.WebSocket
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
      try {
        await run()
      } finally {
        Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
      }
    }
  }

  function runEvent(socket: FakeChatWebSocket, id: string, sequence: number, runId: string, sessionId: string, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: {
        id,
        sequence,
        type,
        run_id: runId,
        session_id: sessionId,
        created_at: `2026-06-14T00:00:0${sequence}.000Z`,
        payload,
      },
    })
  }

  /**
   * Ends a live turn. The request socket's terminal operation is the legacy
   * run_completed message; the canonical turn_completed event is what the
   * observer folds into the same assistant message.
   */
  function endTurn(socket: FakeChatWebSocket, id: string, sequence: number, runId: string, sessionId: string) {
    runEvent(socket, id, sequence, runId, sessionId, 'turn_completed', { text: 'done' })
    socket.message({ op: 'run_completed', request_id: 'req-probe', run_id: runId, data: { text: 'done' } })
  }

  async function startLiveStream(sessionId: string, runId: string) {
    FakeChatWebSocket.instances = []
    const stream = useChatStream()
    stream.sessionId.value = sessionId
    const pendingSend = stream.send('run the tests')
    const socket = FakeChatWebSocket.instances[0]!
    socket.open()
    // A real socket opens every turn with this, and it is what binds the run to
    // the assistant message the rest of the turn's events land on.
    runEvent(socket, `evt-turn-${runId}`, 0, runId, sessionId, 'turn_started', {})
    return { stream, socket, pendingSend }
  }

  it('shows a tool card from live step events even with no plan running', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-tools', 'run-tools')

    runEvent(socket, 'evt-1', 1, 'run-tools', 'live-tools', 'tool_call_started', {
      toolName: 'shell', stepId: 'call-1',
      card_facts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'ls' },
    })
    runEvent(socket, 'evt-2', 2, 'run-tools', 'live-tools', 'tool_call_completed', {
      toolName: 'shell', stepId: 'call-1',
      card_facts: {
        v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls',
        result: { shell: { stdout: 'a.go\nb.go', stderr: '', exitCode: 0 } },
      },
    })

    const host = stream.messages.value.find((message) => message.runId === 'run-tools')
    expect(host?.blocks).toHaveLength(1)
    expect(host?.blocks?.[0]).toMatchObject({
      kind: 'tool',
      step: {
        stepId: 'call-1', toolName: 'shell', status: 'completed',
        cardFacts: {
          v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls',
          result: { shell: { stdout: 'a.go\nb.go' } },
        },
      },
    })
    endTurn(socket, 'evt-3', 3, 'run-tools', 'live-tools')
    await pendingSend
  }))

  // A present_files call is drawn as its head alone and stays as data for the
  // turn's delivery group, and the group's merge across an approval resume
  // must never depend on the run-end frame alone — the resumed run's frame
  // lists only its own files, and the first run's presented rows would be
  // lost with the block. No gate anchor is created for a present call: it is
  // not a gate.
  it('keeps both runs presented rows as data when a resumed run closes with only its own artifact', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-cross-run', 'run-1')

    const presentedOf = (stepId: string, id: string, name: string, relPath: string, kind: string, preview: string, size: number) => ({
      toolName: 'present_files', stepId,
      card_facts: { v: 1, tool: 'present_files', status: 'completed', action: 'Delivered', target: name },
      output: { output: JSON.stringify({ presented: [{ id, name, rel_path: relPath, kind, preview, size }] }) },
    })
    runEvent(socket, 'evt-1', 1, 'run-1', 'live-cross-run', 'tool_call_completed', presentedOf('call-p1', 'a1', 'report.md', 'deliverables/report.md', 'markdown', 'markdown', 10))
    // The approval resumes the turn as a second run of the same answer.
    runEvent(socket, 'evt-2', 2, 'run-2', 'live-cross-run', 'turn_started', {})
    runEvent(socket, 'evt-3', 3, 'run-2', 'live-cross-run', 'tool_call_completed', presentedOf('call-p2', 'a2', 'chart.png', 'deliverables/chart.png', 'image', 'image', 20))
    // An ordinary tool of the resumed run still draws its card.
    runEvent(socket, 'evt-4', 4, 'run-2', 'live-cross-run', 'tool_call_completed', {
      toolName: 'shell', stepId: 'call-s',
      card_facts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls' },
    })
    runEvent(socket, 'evt-5', 5, 'run-2', 'live-cross-run', 'turn_completed', {
      text: 'done',
      artifacts: [{ id: 'a2', sessionId: 'live-cross-run', name: 'chart.png', kind: 'image', preview: 'image', size: 20 }],
    })
    socket.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-2', data: { text: 'done' } })

    const host = stream.messages.value.find((message) => (message.blocks ?? []).some((block) => block.kind === 'tool'))
    const steps = (host?.blocks ?? []).flatMap((block) => (block.kind === 'tool' ? [block.step] : []))
    const presentBlocks = steps.filter((step) => step.toolName === 'present_files')
    expect(presentBlocks.map((step) => step.stepId)).toEqual(['call-p1', 'call-p2'])
    expect((host?.blocks ?? []).filter((block) => block.kind === 'gate')).toEqual([])
    expect(steps.some((step) => step.toolName === 'shell')).toBe(true)
    // The run-end frame lists only the resumed run's file; the first run's
    // presented row survives in its block for the delivery group to merge.
    expect(host?.artifacts?.map((row) => row.id)).toEqual(['a2'])
    await pendingSend
  }))

  // The history path keeps the same data: a reloaded turn's present calls —
  // the assistant row's call and the orphan tool row a repair left behind —
  // keep their blocks, so the delivery group can merge them. Whether a card
  // is drawn is the timeline's decision (drawnBlocks), not this conversion's.
  it('keeps a present_files call and an orphan tool row as data in history', () => {
    const meta = JSON.stringify({ tool_name: 'present_files', status: 'completed' })
    const toolParts = (callId: string) => JSON.stringify([
      { type: 'tool_result_meta', tool_call_id: callId },
      { type: 'tool_display', body: 'Presented files.', summary: 'presented files', tool_meta_json: meta },
    ])
    const assistantParts = JSON.stringify([
      { type: 'text', text: '' },
      { type: 'tool_calls', tool_calls: [
        { id: 'call-p', type: 'function', function: { name: 'present_files', arguments: '{}' } },
        { id: 'call-o', type: 'function', function: { name: 'present_files', arguments: '{}' } },
      ] },
    ])
    const history = conversationFromTranscript([
      { id: 'u1', rowId: 1, role: 'user', content: 'present the files' },
      { id: 'a1', rowId: 2, role: 'assistant', content: '', partsJson: assistantParts },
      { id: 't1', rowId: 3, role: 'tool', content: 'ok', toolStepId: 'call-p', partsJson: toolParts('call-p') },
      { id: 't2', rowId: 4, role: 'tool', content: 'ok', toolStepId: 'call-o', partsJson: toolParts('call-o') },
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])
    const blocks = history.flatMap((message) => message.blocks ?? []).filter((block) => block.kind === 'tool')
    expect(blocks.map((block) => block.kind === 'tool' ? block.step.toolName : '')).toEqual(['present_files', 'present_files'])
  })

  // A running call streams its output as it happens: the fragments append to
  // the live card's output (the shell body reads their tail), and the
  // completion's own facts replace them (plan 137).
  it('accumulates a running call’s output deltas until its completion lands', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-delta', 'run-delta')

    runEvent(socket, 'evt-1', 1, 'run-delta', 'live-delta', 'tool_call_started', {
      toolName: 'shell', stepId: 'call-d',
      card_facts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'go test' },
    })
    runEvent(socket, 'evt-2', 2, 'run-delta', 'live-delta', 'tool_output_delta', { stepId: 'call-d', text: '=== RUN TestA\n' })
    runEvent(socket, 'evt-3', 3, 'run-delta', 'live-delta', 'tool_output_delta', { stepId: 'call-d', text: '--- PASS: TestA\n' })

    const host = stream.messages.value.find((message) => message.runId === 'run-delta')
    expect(host?.blocks?.[0]).toMatchObject({
      kind: 'tool',
      step: { stepId: 'call-d', output: '=== RUN TestA\n--- PASS: TestA\n' },
    })

    // The completion carries the whole body; the fragments are not kept twice.
    runEvent(socket, 'evt-4', 4, 'run-delta', 'live-delta', 'tool_call_completed', {
      toolName: 'shell', stepId: 'call-d',
      card_facts: {
        v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'go test',
        result: { shell: { stdout: 'ok', stderr: '', files: [], notes: [] } },
      },
    })
    const settled = stream.messages.value.find((message) => message.runId === 'run-delta')?.blocks?.[0]
    expect(settled).toMatchObject({
      kind: 'tool',
      step: {
        status: 'completed',
        output: undefined,
        cardFacts: {
          v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'go test',
          result: { shell: { stdout: 'ok' } },
        },
      },
    })
    endTurn(socket, 'evt-5', 5, 'run-delta', 'live-delta')
    await pendingSend
  }))

  it('draws a steer the run handed its model as its own message between two answers', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-delivered', 'run-delivered')

    runEvent(socket, 'evt-1', 1, 'run-delivered', 'live-delivered', 'assistant_delta', { text: 'checking the build' })
    runEvent(socket, 'evt-2', 2, 'run-delivered', 'live-delivered', 'input_delivered', { text: 'also run lint' })
    runEvent(socket, 'evt-3', 3, 'run-delivered', 'live-delivered', 'assistant_delta', { text: 'lint is clean' })

    expect(stream.messages.value.map((message) => [message.role, message.content])).toEqual([
      ['user', 'run the tests'],
      ['assistant', 'checking the build'],
      ['user', 'also run lint'],
      ['assistant', 'lint is clean'],
    ])
    expect(stream.messages.value.slice(1).map((message) => message.runId)).toEqual(['run-delivered', 'run-delivered', 'run-delivered'])

    endTurn(socket, 'evt-done', 4, 'run-delivered', 'live-delivered')
    await pendingSend
    // The run's end settles the answer it was drawing into, not the closed one.
    expect(stream.messages.value.map((message) => [message.role, message.content])).toEqual([
      ['user', 'run the tests'],
      ['assistant', 'checking the build'],
      ['user', 'also run lint'],
      ['assistant', 'lint is clean'],
    ])
  }))

  // A delivery note handed to a running turn is drawn as its card, and the card
  // needs its rows: the engine read them out of its own summary and sent them
  // with the delivery, so a running page draws what a reload draws instead of an
  // empty card (plan 420).
  it('draws a delivery note with the rows the engine sent', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-note', 'run-note')

    runEvent(socket, 'evt-1', 1, 'run-note', 'live-note', 'input_delivered', {
      text: '<system-reminder>\nPeer message delivery update:\n- to proj-eb: held by the receiving session; it has not seen your message yet.\n</system-reminder>',
      origin: 'peer_status',
      peer_receipts: [{ name: 'proj-eb', status: 'held', mark: 'eb', tone: 3 }],
    })

    const note = stream.messages.value.find((message) => message.origin === 'peer_status')
    expect(note?.peerReceipts).toEqual([{ name: 'proj-eb', status: 'held', mark: 'eb', tone: 3 }])

    endTurn(socket, 'evt-done', 2, 'run-note', 'live-note')
    await pendingSend
  }))

  // A delivery from a build that sent no rows leaves the message without them:
  // the card then draws what it has, and nothing here invents a receipt.
  it('leaves a delivery whose payload carries no rows without receipts', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-note-old', 'run-note-old')

    runEvent(socket, 'evt-1', 1, 'run-note-old', 'live-note-old', 'input_delivered', {
      text: '<system-reminder>\nPeer message delivery update:\n- to proj-eb: held by the receiving session.\n</system-reminder>',
      origin: 'peer_status',
    })

    const note = stream.messages.value.find((message) => message.origin === 'peer_status')
    expect(note?.origin).toBe('peer_status')
    expect(note?.peerReceipts).toBeUndefined()

    endTurn(socket, 'evt-done', 2, 'run-note-old', 'live-note-old')
    await pendingSend
  }))

  // A background process's exit note handed to a running turn (plan 518): the
  // engine read the body and the exit facts out of the note and sent them
  // with the delivery, so a running page draws the same process card a reload
  // draws instead of the model-facing reminder (plan 519).
  it('draws a process exit note delivered to the running turn with its exit facts', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-process', 'run-process')

    runEvent(socket, 'evt-1', 1, 'run-process', 'live-process', 'input_delivered', {
      text: '<system-reminder>\nBackground process 1 exited: job\nexit_code: 137\nexit_signal: 9\nlog: /tmp/job.log\nrecent_output:\nboom\n</system-reminder>',
      origin: 'process',
      process_exit_body: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
      process_exit_failed: true,
      process_exit_code: 137,
      process_exit_signal: 9,
    })

    const note = stream.messages.value.find((message) => message.origin === 'process')
    expect(note).toMatchObject({
      role: 'user',
      origin: 'process',
      processExitBody: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
      processExitFailed: true,
      processExitCode: 137,
      processExitSignal: 9,
    })

    endTurn(socket, 'evt-done', 2, 'run-process', 'live-process')
    await pendingSend
  }))

  it('draws a goal as it runs: its lines, its rounds apart, and its check off the conversation', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-goal', 'run-goal')
    const host = () => stream.messages.value.find((message) => message.runId === 'run-goal')

    runEvent(socket, 'evt-1', 1, 'run-goal', 'live-goal', 'goal_started', { objective: 'make the tests pass', max_rounds: 100 })
    runEvent(socket, 'evt-2', 2, 'run-goal', 'live-goal', 'assistant_delta', { text: 'round one' })
    expect(stream.runtimeStatus.value.goalRound).toBe(1)

    runEvent(socket, 'evt-3', 3, 'run-goal', 'live-goal', 'subagent_spawned', {
      agent_id: 'check-1', agent_type: 'goal-evaluator', task_id: 'check-1', title: 'Goal Evaluator', task: 'Objective: make the tests pass', execution_id: 'exec-1',
    })
    expect(stream.runtimeStatus.value.goalEvaluating).toBe(true)
    runEvent(socket, 'evt-4', 4, 'run-goal', 'live-goal', 'subagent_ended', {
      agent_id: 'check-1', agent_type: 'goal-evaluator', task_id: 'check-1', status: 'ok', execution_id: 'exec-1',
    })
    expect(stream.runtimeStatus.value.goalEvaluating).toBe(false)

    runEvent(socket, 'evt-5', 5, 'run-goal', 'live-goal', 'goal_round_started', { round: 2, why: 'two tests fail', check_agent_id: 'check-1' })
    expect(stream.runtimeStatus.value.goalRound).toBe(2)
    runEvent(socket, 'evt-6', 6, 'run-goal', 'live-goal', 'assistant_delta', { text: 'round two' })
    runEvent(socket, 'evt-7', 7, 'run-goal', 'live-goal', 'goal_completed', {
      objective: 'make the tests pass', status: 'done', rounds: 2, why: 'all pass', duration_ms: 8000, check_agent_id: 'check-2',
    })
    expect(stream.runtimeStatus.value.goalRound).toBeUndefined()

    const blocks = host()?.blocks ?? []
    expect(blocks.map((block) => block.kind === 'goal' ? `goal:${block.goal.phase}` : `${block.kind}:${'text' in block ? block.text : ''}`)).toEqual([
      'goal:started', 'assistant:round one', 'goal:round', 'assistant:round two', 'goal:completed',
    ])
    expect(blocks[2]).toMatchObject({ goal: { round: 2, why: 'two tests fail', checkAgentId: 'check-1' } })
    // The check is the goal's, opened from its lines: no card of its own.
    expect(blocks.some((block) => block.kind === 'subagent')).toBe(false)

    endTurn(socket, 'evt-8', 8, 'run-goal', 'live-goal')
    await pendingSend
  }))

  it('shows a tool call that completes while a plan is running', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-plan-tools', 'run-plan-tools')

    runEvent(socket, 'evt-1', 1, 'run-plan-tools', 'live-plan-tools', 'plan_updated', {
      title: 'Plan', completed: 0, total: 1,
      items: [{ id: 'a', content: 'Look around', status: 'in_progress' }],
    })
    runEvent(socket, 'evt-2', 2, 'run-plan-tools', 'live-plan-tools', 'tool_call_started', {
      toolName: 'shell', stepId: 'call-1',
      card_facts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'ls' },
    })
    runEvent(socket, 'evt-3', 3, 'run-plan-tools', 'live-plan-tools', 'tool_call_completed', {
      toolName: 'shell', stepId: 'call-1',
      card_facts: {
        v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls',
        result: { shell: { stdout: 'a.go\nb.go', stderr: '', exitCode: 0 } },
      },
    })

    // A call is a call: whether a plan happens to be running when it completes
    // cannot decide whether the conversation ever shows the result.
    const host = stream.messages.value.find((message) => message.runId === 'run-plan-tools')
    const toolBlocks = (host?.blocks ?? []).filter((block) => block.kind === 'tool')
    expect(toolBlocks).toHaveLength(1)
    expect(toolBlocks[0]).toMatchObject({
      kind: 'tool',
      step: {
        stepId: 'call-1', toolName: 'shell', status: 'completed',
        cardFacts: {
          v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls',
          result: { shell: { stdout: 'a.go\nb.go' } },
        },
      },
    })
    endTurn(socket, 'evt-4', 4, 'run-plan-tools', 'live-plan-tools')
    await pendingSend
  }))

  it('anchors an exit-gate approval and stamps each printed line above it', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-approval', 'run-approval')

    runEvent(socket, 'evt-1', 1, 'run-approval', 'live-approval', 'approval_requested', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit',
    })
    // The gate's wait draws nothing and its pending record draws nothing
    // either: only the anchor marks where the call sits.
    let host = stream.messages.value.find((message) => message.runId === 'run-approval')
    expect(host?.blocks).toHaveLength(1)
    expect(host?.blocks?.[0]).toMatchObject({ kind: 'gate', stepId: 'call-exit', actionId: 'act-1' })

    runEvent(socket, 'evt-2', 2, 'run-approval', 'live-approval', 'approval_resolved', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'cancelled', toolStepId: 'call-exit',
      confirmation: '✗ You canceled forebrain\'s request to exit plan mode',
    })

    host = stream.messages.value.find((message) => message.runId === 'run-approval')
    expect(host?.blocks?.map((block) => block.kind)).toEqual(['approval', 'gate'])
    expect(host?.blocks?.[0]).toMatchObject({
      kind: 'approval',
      actionId: 'act-1',
      status: 'cancelled',
      confirmation: "✗ You canceled forebrain's request to exit plan mode",
    })
    endTurn(socket, 'evt-3', 3, 'run-approval', 'live-approval')
    await pendingSend
  }))

  it('keeps a shell gate one merged record above the card it held', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-shell-approval', 'run-shell-approval')

    runEvent(socket, 'evt-1', 1, 'run-shell-approval', 'live-shell-approval', 'tool_call_started', { toolName: 'shell', stepId: 'call-1', summary: 'running ls' })
    runEvent(socket, 'evt-2', 2, 'run-shell-approval', 'live-shell-approval', 'approval_requested', {
      actionId: 'act-shell', actionKind: 'shell', toolStepId: 'call-1',
    })
    runEvent(socket, 'evt-3', 3, 'run-shell-approval', 'live-shell-approval', 'approval_resolved', {
      actionId: 'act-shell', actionKind: 'shell', decision: 'approved', toolStepId: 'call-1',
      confirmation: '✔ You approved forebrain to run ls',
    })

    // A gate whose call holds a card is unchanged: one record, merged by its
    // action, directly above the card it held.
    const host = stream.messages.value.find((message) => message.runId === 'run-shell-approval')
    expect(host?.blocks?.filter((block) => block.kind === 'approval')).toHaveLength(1)
    expect(host?.blocks?.map((block) => block.kind)).toEqual(['approval', 'tool'])
    expect(host?.blocks?.[0]).toMatchObject({
      kind: 'approval', actionId: 'act-shell', status: 'approved', confirmation: '✔ You approved forebrain to run ls',
    })
    endTurn(socket, 'evt-4', 4, 'run-shell-approval', 'live-shell-approval')
    await pendingSend
  }))

  it('closes a delivered plan review card silently, with no line', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-delivery', 'run-delivery')

    runEvent(socket, 'evt-1', 1, 'run-delivery', 'live-delivery', 'approval_requested', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit',
    })
    // A delivered review printed no line for the user: its record carries no
    // confirmation, so it draws no record at all — the gate keeps only its
    // anchor.
    runEvent(socket, 'evt-2', 2, 'run-delivery', 'live-delivery', 'approval_resolved', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'denied', toolStepId: 'call-exit',
      reason: 'plan-review:delivered',
    })

    const host = stream.messages.value.find((message) => message.runId === 'run-delivery')
    expect(host?.blocks?.filter((block) => block.kind === 'approval')).toEqual([])
    expect(host?.blocks?.map((block) => block.kind)).toEqual(['gate'])
    endTurn(socket, 'evt-3', 3, 'run-delivery', 'live-delivery')
    await pendingSend
  }))

  it('draws nothing for a delivered gate and its card for a user denial', () => {
    const gateRow = (cardFacts: Record<string, unknown>) => ({
      id: 't1', rowId: 2, role: 'tool', content: '{}', toolStepId: 'call-exit',
      cardFacts: { v: 1, tool: 'exit_plan_mode', ...cardFacts },
    })
    const assistantParts = JSON.stringify([
      { type: 'text', text: '' },
      { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])

    // A delivered review closed the gate: the row's facts name the handoff
    // reason, so the history draws no card at all.
    const delivered = conversationFromTranscript([
      { id: 'a1', rowId: 1, role: 'assistant', content: '', partsJson: assistantParts },
      gateRow({ status: 'denied', reason: 'plan_review_delivered' }),
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])
    expect(delivered.flatMap((message) => (message.blocks ?? []).filter((block) => block.kind === 'tool'))).toEqual([])

    // The user's own denial keeps its card — their words are history.
    const denied = conversationFromTranscript([
      { id: 'a1', rowId: 1, role: 'assistant', content: '', partsJson: assistantParts },
      gateRow({ status: 'denied', action: 'Kept planning', denyFeedback: 'Please split the plan into milestones.' }),
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])
    expect(denied.flatMap((message) => (message.blocks ?? []).filter((block) => block.kind === 'tool'))).toHaveLength(1)
  })

  it('draws nothing for a call a queued message took the turn from', () => {
    const toolRow = (callId: string, toolName: string, extra: Record<string, unknown> = {}) => ({
      id: `t-${callId}`, rowId: 2, role: 'tool', content: '{}', toolStepId: callId,
      cardFacts: { v: 1, tool: toolName, status: 'completed', ...extra },
    })
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'running them' },
      {
        type: 'tool_calls',
        tool_calls: [
          { id: 'call-1', type: 'function', function: { name: 'shell', arguments: '{}' } },
          { id: 'call-2', type: 'function', function: { name: 'read_file', arguments: '{}' } },
        ],
      },
    ])
    const history = conversationFromTranscript([
      { id: 'a1', rowId: 1, role: 'assistant', content: 'running them', partsJson: assistantParts },
      toolRow('call-1', 'shell'),
      toolRow('call-2', 'read_file', { status: 'not_run', reason: 'steer_preempted' }),
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])

    // The call that ran keeps its card; the one a queued message took the turn
    // from never ran, so the timeline draws nothing for it.
    const tools = history.flatMap((message) => (message.blocks ?? []).filter((block) => block.kind === 'tool'))
    expect(tools).toHaveLength(1)
    expect((tools[0] as { step?: { stepId?: string } }).step?.stepId).toBe('call-1')
  })

  it('draws nothing for a skipped exit_plan_mode call, not even its gate anchor', () => {
    const toolRow = (callId: string, toolName: string) => ({
      id: `t-${callId}`, rowId: 2, role: 'tool', content: '{}', toolStepId: callId,
      cardFacts: { v: 1, tool: toolName, status: 'not_run', reason: 'steer_preempted' },
    })
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'running them' },
      {
        type: 'tool_calls',
        tool_calls: [
          { id: 'call-1', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } },
          { id: 'call-2', type: 'function', function: { name: 'shell', arguments: '{}' } },
        ],
      },
    ])
    const history = conversationFromTranscript([
      { id: 'a1', rowId: 1, role: 'assistant', content: 'running them', partsJson: assistantParts },
      toolRow('call-1', 'exit_plan_mode'),
      toolRow('call-2', 'shell'),
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])

    // Neither call ran, so the timeline draws no card for them - and the
    // exit-plan gate never opened either, so it leaves no anchor behind.
    const blocks = history.flatMap((message) => (message.blocks ?? []))
    expect(blocks.filter((block) => block.kind === 'tool')).toHaveLength(0)
    expect(blocks.filter((block) => block.kind === 'gate')).toHaveLength(0)
  })

  it('places a gate record after the records already at its anchor, and only a gate draws nothing', () => {
    const anchor: TimelineBlock = { kind: 'gate', id: 'gate:call-1', stepId: 'call-1', actionId: 'act-1' }
    const firstLine: Extract<TimelineBlock, { kind: 'approval' }> = {
      kind: 'approval', id: 'evt-1', actionId: 'act-1', actionKind: 'exit_plan_mode', status: 'cancelled',
      confirmation: "✗ You canceled forebrain's request to exit plan mode",
    }
    const laterLine: Extract<TimelineBlock, { kind: 'approval' }> = {
      kind: 'approval', id: 'evt-2', actionId: 'act-1', actionKind: 'exit_plan_mode', status: 'approved',
      confirmation: '✔ You approved forebrain to exit plan mode',
    }
    const assistant: TimelineBlock = { kind: 'assistant', text: 'here is the plan', open: false }

    // A record already at the anchor keeps its place and the new one reads
    // after it, still above the anchor: the order the decisions arrived.
    const placed = placeBeforeGateAnchor([assistant, firstLine, anchor], 'call-1', 'act-1', laterLine)
    expect(placed?.map((block) => block.kind)).toEqual(['assistant', 'approval', 'approval', 'gate'])
    expect(placed?.[1]).toMatchObject({ id: 'evt-1' })
    expect(placed?.[2]).toMatchObject({ id: 'evt-2' })

    // A record already on the timeline is updated where it stands, not added
    // twice.
    const updated = placeBeforeGateAnchor(
      [assistant, firstLine, anchor], 'call-1', 'act-1',
      { ...firstLine, confirmation: '✔ You approved forebrain to exit plan mode' },
    )
    expect(updated?.map((block) => block.kind)).toEqual(['assistant', 'approval', 'gate'])
    expect(updated?.[1]).toMatchObject({ id: 'evt-1', confirmation: '✔ You approved forebrain to exit plan mode' })

    // The anchor is found by the action that asked when no call names it.
    const floatingAnchor: TimelineBlock = { kind: 'gate', id: 'gate-action:act-9', stepId: '', actionId: 'act-9' }
    expect(placeBeforeGateAnchor([floatingAnchor], '', 'act-9', firstLine)?.map((block) => block.kind)).toEqual(['approval', 'gate'])

    // No anchor for the gate: nothing to place.
    expect(placeBeforeGateAnchor([assistant], 'call-1', 'act-1', firstLine)).toBeNull()

    // A gate anchor alone draws nothing; anything beside it does.
    expect(hasVisibleBlocks([anchor])).toBe(false)
    expect(hasVisibleBlocks(undefined)).toBe(false)
    expect(hasVisibleBlocks([anchor, assistant])).toBe(true)

    // An approval record with no confirmation line draws nothing either
    // (ApprovalCard prints nothing for it); one with a line does.
    const pending: TimelineBlock = { kind: 'approval', id: 'approval-1', actionId: 'act-1', actionKind: 'shell', status: 'pending' }
    const printed: TimelineBlock = { ...pending, status: 'approved', confirmation: '✔ You approved forebrain to run git status' }
    expect(hasVisibleBlocks([pending])).toBe(false)
    expect(hasVisibleBlocks([anchor, pending])).toBe(false)
    expect(hasVisibleBlocks([printed])).toBe(true)
  })

  it('anchors every exit gate call on reload, drawing only its settled answers', () => {
    const gateRow = (cardFacts: Record<string, unknown>) => ({
      id: 't1', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-exit',
      cardFacts: { v: 1, tool: 'exit_plan_mode', ...cardFacts },
    })
    const issuedCall = (name: string) => JSON.stringify([
      { type: 'text', text: 'here is the plan' },
      { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name, arguments: '{}' } }] },
    ])
    const assistantRow = (partsJson: string) => ({ id: 'a1', rowId: 2, role: 'assistant', content: 'here is the plan', partsJson })
    const kinds = (rows: unknown[]) => conversationFromTranscript(rows as unknown as Parameters<typeof conversationFromTranscript>[0])
      .flatMap((message) => (message.blocks ?? []).map((block) => block.kind))

    // A call with no answer at all — the run stopped on the wait.
    expect(kinds([assistantRow(issuedCall('exit_plan_mode'))])).toEqual(['assistant', 'gate'])
    // A canceled wait: only the anchor; the line the decision printed comes
    // from its event.
    expect(kinds([assistantRow(issuedCall('exit_plan_mode')), gateRow({ status: 'canceled' })]))
      .toEqual(['assistant', 'gate'])
    // A delivered review closed the gate: the handoff row draws nothing.
    expect(kinds([assistantRow(issuedCall('exit_plan_mode')), gateRow({ status: 'denied', reason: 'plan_review_delivered' })]))
      .toEqual(['assistant', 'gate'])
    // A settled answer draws, right after the anchor — but only when it carries
    // the user's own words: a refusal without them is the answer the page
    // already stated in its line, so it holds no card.
    expect(kinds([assistantRow(issuedCall('exit_plan_mode')), gateRow({ status: 'denied', action: 'Kept planning', denyFeedback: 'Please split the plan into milestones.' })]))
      .toEqual(['assistant', 'gate', 'tool'])
    expect(kinds([assistantRow(issuedCall('exit_plan_mode')), gateRow({ status: 'denied' })]))
      .toEqual(['assistant', 'gate'])
    expect(kinds([assistantRow(issuedCall('exit_plan_mode')), gateRow({ status: 'completed' })]))
      .toEqual(['assistant', 'gate', 'tool'])
    // A call that draws its own card is untouched.
    expect(kinds([assistantRow(issuedCall('shell'))])).toEqual(['assistant', 'tool'])
  })

  it('drops a canceled gate row whole and still shows the confirmation line', async () => {
    const gateRow = (status: string) => ({
      id: 't1', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-exit',
      cardFacts: { v: 1, tool: 'exit_plan_mode', status },
    })
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'here is the plan' },
      { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])

    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'plan the work' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts },
      gateRow('canceled'),
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'cancel-gate-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-1', sequence: 1, schemaVersion: 1, runId: 'run-1', sessionId: 'cancel-gate-session', type: 'approval_resolved', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'cancelled', toolStepId: 'call-exit', confirmation: "✗ You canceled forebrain's request to exit plan mode" } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'cancel-gate-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'cancel-gate-session'
      await stream.loadMessages('cancel-gate-session')

      // The walk-away's only record is the confirmation line: no card for a
      // gate that never answered, the line above the anchor that marks where
      // the call sat.
      const turn = stream.messages.value[1]
      expect(turn?.blocks?.map((block) => block.kind)).toEqual(['assistant', 'approval', 'gate'])
      expect(turn?.blocks?.[1]).toMatchObject({
        kind: 'approval',
        status: 'cancelled',
        confirmation: "✗ You canceled forebrain's request to exit plan mode",
      })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps a denied gate row card from history', async () => {
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'here is the plan' },
      { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'plan the work' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts },
      {
        id: 't1', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-exit',
        partsJson: JSON.stringify([
          { type: 'tool_result_meta', tool_call_id: 'call-exit' },
          { type: 'tool_display', body: 'Please split the plan into milestones.', summary: 'kept planning', tool_meta_json: JSON.stringify({ tool_name: 'exit_plan_mode', status: 'denied', deny_feedback: 'Please split the plan into milestones.' }) },
        ]),
      },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'deny-gate-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'deny-gate-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'deny-gate-session'
      await stream.loadMessages('deny-gate-session')

      // The user's denial is a settled answer: the card stays, right after
      // the anchor that marks the call.
      const turn = stream.messages.value[1]
      expect(turn?.blocks?.map((block) => block.kind)).toEqual(['assistant', 'gate', 'tool'])
      expect(turn?.blocks?.[2]).toMatchObject({ kind: 'tool', step: { stepId: 'call-exit', status: 'denied' } })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('words a stopped call once: its card draws only when it has something to say', () => {
    const facts = (extra: Record<string, unknown> = {}) => ({
      v: 1, tool: 'user_interaction', status: 'canceled', action: 'Canceled', ...extra,
    })
    const step = (over: Partial<SubagentToolStep>): SubagentToolStep => ({
      stepId: 'call-1',
      toolName: 'user_interaction',
      status: 'canceled',
      cardFacts: facts(),
      ...over,
    })

    // A canceled ask names no subject: the page's own stop line is the one
    // account of it.
    expect(stoppedCardSaysNothing(step({}))).toBe(true)
    // A card that names its call stays.
    expect(stoppedCardSaysNothing(step({ toolName: 'shell', cardFacts: facts({ tool: 'shell', target: 'sleep 30' }) }))).toBe(false)
    // Only a canceled call is this rule's business.
    expect(stoppedCardSaysNothing(step({ status: 'completed', cardFacts: facts({ status: 'completed' }) }))).toBe(false)
    expect(stoppedCardSaysNothing(step({ status: 'failed', cardFacts: facts({ status: 'failed' }) }))).toBe(false)
    // A payload with no facts to judge by keeps its card.
    expect(stoppedCardSaysNothing(step({ cardFacts: undefined }))).toBe(false)
  })

  it('withholds a wordless exit-gate refusal and keeps one carrying the user words', () => {
    expect(stepHoldsNoCard({ toolName: 'exit_plan_mode', status: 'denied' })).toBe(true)
    expect(stepHoldsNoCard({ toolName: 'exit_plan_mode', status: 'denied', denyFeedback: '   ' })).toBe(true)
    expect(stepHoldsNoCard({ toolName: 'exit_plan_mode', status: 'denied', denyFeedback: 'split the milestones first' })).toBe(false)
    expect(stepHoldsNoCard({ toolName: 'exit_plan_mode', status: 'canceled' })).toBe(true)
    expect(stepHoldsNoCard({ toolName: 'exit_plan_mode', status: 'completed' })).toBe(false)
    expect(stepHoldsNoCard({ toolName: 'shell', status: 'running' })).toBe(false)
    // A delivery is never withheld (owner 2026-12-02): its card paints in every
    // state, as its head alone.
    for (const status of ['running', 'awaiting approval', 'completed', 'failed', 'canceled']) {
      expect(stepHoldsNoCard({ toolName: 'present_files', status }), status).toBe(false)
    }
  })

  it('marks exactly the delivery and memory citation cards as head-only', () => {
    expect(stepShowsHeadOnly({ toolName: 'present_files' })).toBe(true)
    expect(stepShowsHeadOnly({ toolName: ' Present_Files ' })).toBe(true)
    expect(stepShowsHeadOnly({ toolName: 'report_memory_citations' })).toBe(true)
    expect(stepShowsHeadOnly({ toolName: ' Report_Memory_Citations ' })).toBe(true)
    expect(stepShowsHeadOnly({ toolName: 'shell' })).toBe(false)
    expect(stepShowsHeadOnly({ toolName: 'exit_plan_mode' })).toBe(false)
    expect(stepShowsHeadOnly({ toolName: 'memories_read' })).toBe(false)
    expect(stepShowsHeadOnly({ toolName: '' })).toBe(false)
  })

  it('drops the card a stop left with nothing to say, and settles the one that names its call', () => {
    const blocks: TimelineBlock[] = [
      { kind: 'assistant', text: 'asking before continuing', open: false },
      { kind: 'tool', step: { stepId: 'ask-1', toolName: 'user_interaction', status: 'awaiting approval', cardFacts: { v: 1, tool: 'user_interaction', status: 'awaiting approval', action: 'Asking user' } } },
      { kind: 'tool', step: { stepId: 'shell-1', toolName: 'shell', status: 'running', cardFacts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'ls' } } },
    ]
    const after = cancelPendingToolBlocks(blocks)
    expect(after.map((block) => block.kind === 'tool' ? block.step.stepId : block.kind)).toEqual(['assistant', 'shell-1'])
    const shell = after[1]
    expect(shell.kind === 'tool' && shell.step.status).toBe('canceled')
  })

  it('keeps a subagent approval out of the conversation timeline', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-subagent-approval', 'run-subagent-approval')

    runEvent(socket, 'evt-1', 1, 'run-subagent-approval', 'live-subagent-approval', 'subagent_spawned', {
      agentId: 'agent-1', agentType: 'explore', taskId: 'agent-1', task: 'inspect',
    })
    runEvent(socket, 'evt-2', 2, 'run-subagent-approval', 'live-subagent-approval', 'approval_requested', {
      actionId: 'child-act', actionKind: 'shell', agentId: 'agent-1',
    })
    runEvent(socket, 'evt-3', 3, 'run-subagent-approval', 'live-subagent-approval', 'approval_resolved', {
      actionId: 'child-act', actionKind: 'shell', agentId: 'agent-1', decision: 'approved',
      confirmation: '✔ You approved forebrain to run ls',
    })

    expect(stream.subagents.value[0]?.blocks.some((block) => block.kind === 'approval')).toBe(true)
    // The conversation's account of the subagent is the one card of its
    // execution — never its approval, its calls, or its answer.
    const conversationBlocks = stream.messages.value.flatMap((message) => message.blocks ?? [])
    expect(conversationBlocks.filter((block) => block.kind === 'approval')).toEqual([])
    expect(conversationBlocks.filter((block) => block.kind === 'subagent')).toHaveLength(1)
    endTurn(socket, 'evt-4', 4, 'run-subagent-approval', 'live-subagent-approval')
    await pendingSend
  }))

  /**
   * The one assertion that keeps the two fill paths honest. A live turn is built
   * from run events as they arrive; a reloaded one is rebuilt from the rows the
   * runtime wrote for it. They are different inputs to the same conversation, so
   * they have to produce the same timeline - otherwise a refresh shows the user
   * a different conversation from the one they were just watching, which is how
   * the two paths drifted in the first place.
   */
  it('reloads a turn into the same timeline the live stream built', withFakeWebSocket(async () => {
    const timeline = (messages: ReturnType<typeof useChatStream>['messages']['value']) =>
      messages.map((message) => ({
        role: message.role,
        content: message.content,
        blocks: (message.blocks ?? []).map((block) => {
          switch (block.kind) {
            case 'tool':
              return { kind: block.kind, stepId: block.step.stepId, status: block.step.status, output: block.step.output }
            case 'approval':
              return { kind: block.kind, actionId: block.actionId, status: block.status, confirmation: block.confirmation }
            case 'assistant':
            case 'thinking':
              return { kind: block.kind, text: block.text }
            default:
              return { kind: block.kind }
          }
        }),
      }))

    // The live half is driven exactly as the gateway drives it: the legacy
    // operations the request socket still carries, and the canonical events that
    // mirror some of them and stand alone for the rest — the answer among them.
    // Sending both is what proves the mirrored ones are applied once and the
    // rest are applied at all.
    FakeChatWebSocket.instances = []
    const live = useChatStream()
    live.sessionId.value = 'parity-session'
    const pendingSend = live.send('run the tests')
    const socket = FakeChatWebSocket.instances[0]!
    socket.open()
    socket.message({ op: 'run_started', run_id: 'run-parity', session_id: 'parity-session' })
    runEvent(socket, 'evt-0', 0, 'run-parity', 'parity-session', 'turn_started', {})
    runEvent(socket, 'evt-1', 1, 'run-parity', 'parity-session', 'reasoning_delta', { text: 'weighing it up' })
    runEvent(socket, 'evt-2', 2, 'run-parity', 'parity-session', 'assistant_delta', { text: 'let me check' })
    runEvent(socket, 'evt-3', 3, 'run-parity', 'parity-session', 'tool_call_started', { toolName: 'shell', stepId: 'call-1', summary: 'running ls' })
    runEvent(socket, 'evt-4', 4, 'run-parity', 'parity-session', 'tool_call_completed', {
      toolName: 'shell', stepId: 'call-1', summary: 'ran ls', displayBody: 'a.go',
    })
    runEvent(socket, 'evt-5', 5, 'run-parity', 'parity-session', 'assistant_delta', { text: 'now the plan' })
    runEvent(socket, 'evt-6', 6, 'run-parity', 'parity-session', 'tool_call_started', {
      toolName: 'exit_plan_mode', stepId: 'call-exit', summary: 'running exit_plan_mode', toolMeta: { tool_name: 'exit_plan_mode', status: 'awaiting approval' },
    })
    runEvent(socket, 'evt-7', 7, 'run-parity', 'parity-session', 'approval_requested', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit',
    })
    runEvent(socket, 'evt-8', 8, 'run-parity', 'parity-session', 'approval_resolved', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'cancelled', toolStepId: 'call-exit',
      confirmation: '✗ You canceled forebrain\'s request to exit plan mode',
    })
    runEvent(socket, 'evt-9', 9, 'run-parity', 'parity-session', 'turn_cancelled', { message: 'cancelled' })
    socket.message({ op: 'run_cancelled', run_id: 'run-parity', message: 'cancelled' })
    await pendingSend
    // A stopped run closes with its worked line as surely as a finished one.
    expect(live.messages.value[live.messages.value.length - 1]).toMatchObject({ role: 'assistant', workedDurationMs: expect.any(Number) })

    // The same turn as the runtime persisted it: what it thought, what it said,
    // the call it answered, and the call the cancel stopped.
    const rows = [
      { id: 'u1', rowId: 1, role: 'user', content: 'run the tests' },
      { id: 'r1', rowId: 2, role: 'reasoning', content: 'weighing it up' },
      {
        id: 'a1', rowId: 3, role: 'assistant', content: 'let me check', runId: 'run-parity',
        partsJson: JSON.stringify([
          { type: 'text', text: 'let me check' },
          { type: 'tool_calls', tool_calls: [{ id: 'call-1', type: 'function', function: { name: 'shell', arguments: '{"command":"ls"}' } }] },
        ]),
      },
      {
        id: 't1', rowId: 4, role: 'tool', content: '{"stdout":"a.go"}', toolStepId: 'call-1',
        partsJson: JSON.stringify([
          { type: 'tool_result_meta', tool_call_id: 'call-1' },
          { type: 'tool_display', body: 'a.go', summary: 'ran ls', tool_meta_json: JSON.stringify({ tool_name: 'shell', status: 'completed' }) },
        ]),
      },
      {
        id: 'a2', rowId: 5, role: 'assistant', content: 'now the plan', runId: 'run-parity',
        partsJson: JSON.stringify([
          { type: 'text', text: 'now the plan' },
          { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
        ]),
      },
    ]
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(rows as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'parity-session', nextCursor: 2, highWater: 2, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-7', sequence: 7, schemaVersion: 1, runId: 'run-parity', sessionId: 'parity-session', type: 'approval_requested', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit' } },
        { id: 'evt-8', sequence: 8, schemaVersion: 1, runId: 'run-parity', sessionId: 'parity-session', type: 'approval_resolved', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'cancelled', toolStepId: 'call-exit', confirmation: '✗ You canceled forebrain\'s request to exit plan mode' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'parity-session', records: [] })
    try {
      const reloaded = useChatStream()
      reloaded.sessionId.value = 'parity-session'
      await reloaded.loadMessages('parity-session')

      expect(timeline(reloaded.messages.value)).toEqual(timeline(live.messages.value))
      // And it is the timeline both are supposed to have, not two matching
      // empties: what it thought, what it said, the call it ran, what it said
      // next, and the line the gate printed. The gate itself holds no card on
      // either path — its prompt is the whole wait — so the line lands at the
      // exit call's own position, the anchor that marks it, which sits after
      // everything said before the ask.
      expect(timeline(live.messages.value).map((message) => message.role)).toEqual(['user', 'assistant'])
      expect(timeline(live.messages.value)[1]?.blocks.map((block) => block.kind))
        .toEqual(['thinking', 'assistant', 'tool', 'assistant', 'approval', 'gate'])
      expect(timeline(live.messages.value)[1]?.content).toBe('let me check\n\nnow the plan')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  }))

  it('rebuilds the same cards from history as the live stream showed', async () => {
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'let me check' },
      { type: 'tool_calls', tool_calls: [
        { id: 'call-1', type: 'function', function: { name: 'shell', arguments: '{"command":"ls"}' } },
        { id: 'call-2', type: 'function', function: { name: 'shell', arguments: '{"command":"go test ./..."}' } },
      ] },
    ])
    const toolCardFacts = {
      v: 1,
      tool: 'shell',
      status: 'completed',
      action: 'Ran',
      target: 'ls',
      result: { shell: { stdout: 'a.go\nb.go', stderr: '', exitCode: 0 } },
    }
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'plan the work' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'let me check', runId: 'run-1', partsJson: assistantParts },
      { id: 't1', rowId: 3, role: 'tool', content: '{"stdout":"a.go"}', toolStepId: 'call-1', cardFacts: toolCardFacts },
      { id: 'a2', rowId: 4, role: 'assistant', content: '', partsJson: JSON.stringify([
        { type: 'tool_calls', tool_calls: [{ id: 'call-grep', type: 'function', function: { name: 'read_file', arguments: '{"file_path":"docs/plan/do-the-thing.md"}' } }] },
      ]) },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'reload-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'reload-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'reload-session'
      await stream.loadMessages('reload-session')

      // Every row the runtime wrote for this turn is one message: what it said,
      // then the calls it made, in the order it made them. The completed call
      // carries the output the surface showed; the calls the run never answered
      // become canceled cards rather than stray bubbles.
      expect(stream.messages.value.map((message) => message.role)).toEqual(['user', 'assistant'])
      const turn = stream.messages.value[1]
      expect(turn?.blocks?.map((block) => block.kind)).toEqual(['assistant', 'tool', 'tool', 'tool'])
      expect(turn?.blocks?.[0]).toMatchObject({ kind: 'assistant', text: 'let me check' })
      expect(turn?.blocks?.[1]).toMatchObject({
        kind: 'tool',
        step: {
          stepId: 'call-1',
          status: 'completed',
          cardFacts: {
            v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls',
            result: { shell: { stdout: 'a.go\nb.go' } },
          },
        },
      })
      expect(turn?.blocks?.[2]).toMatchObject({
        kind: 'tool',
        step: {
          stepId: 'call-2',
          status: 'canceled',
          cardFacts: { v: 1, tool: 'shell', status: 'canceled', action: 'Canceled', target: 'go test ./...' },
        },
      })
      expect(turn?.blocks?.[3]).toMatchObject({
        kind: 'tool',
        step: { stepId: 'call-grep', status: 'canceled', cardFacts: { v: 1, tool: 'read_file', status: 'canceled' } },
      })
      // The row that only issued a call contributes its card and no prose.
      expect(turn?.content).toBe('let me check')
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('never renders a tool row as a message of its own', async () => {
    const toolParts = JSON.stringify([
      { type: 'tool_result_meta', tool_call_id: 'call-1' },
      { type: 'tool_display', body: 'formatted output', summary: 'ran ls', tool_meta_json: JSON.stringify({ toolName: 'shell', status: 'completed', invocation: 'ls' }) },
    ])
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'a1', rowId: 1, role: 'assistant', content: 'running it', partsJson: JSON.stringify([
        { type: 'tool_calls', tool_calls: [{ id: 'call-1', type: 'function', function: { name: 'shell', arguments: '{"command":"ls"}' } }] },
      ]) },
      { id: 't1', rowId: 2, role: 'tool', content: '{"stdout":"a.go","exit_code":0}', toolStepId: 'call-1', partsJson: toolParts },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'tool-row-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'tool-row-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'tool-row-session'
      await stream.loadMessages('tool-row-session')

      expect(stream.messages.value.map((message) => message.role)).toEqual(['assistant'])
      for (const message of stream.messages.value) {
        expect(message.content).not.toContain('exit_code')
        expect(message.content).not.toContain('stdout')
      }
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps one card per call id when the same call is persisted twice', async () => {
    const duplicatedAssistant = JSON.stringify([
      { type: 'tool_calls', tool_calls: [{ id: 'call-1', type: 'function', function: { name: 'shell', arguments: '{"command":"ls"}' } }] },
    ])
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'a1', rowId: 1, role: 'assistant', content: 'here is the plan', partsJson: duplicatedAssistant },
      { id: 'a2', rowId: 2, role: 'assistant', content: 'here is the plan', partsJson: duplicatedAssistant },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'dup-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'dup-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'dup-session'
      await stream.loadMessages('dup-session')

      const cards = stream.messages.value.flatMap((message) => message.blocks ?? []).filter((block) => block.kind === 'tool')
      expect(cards).toHaveLength(1)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  const emptyPreview = { pendingSteers: [], rejectedSteers: [], queuedMessages: [] }

  it('queues a message sent during a run whole, and sends it whole when the run hands it back', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockResolvedValue({ accepted: true, preview: { ...emptyPreview, queuedMessages: ['look at this'] } })
    const steered = vi.spyOn(forebrainApi, 'runInput').mockResolvedValue({ accepted: true } as never)
    const info = vi.spyOn(forebrainApi, 'fileInfo').mockResolvedValue({ id: 'file-1', originalName: 'spec.pdf', mediaType: 'application/pdf' })
    try {
      const { stream, socket, pendingSend } = await startLiveStream('live-queue', 'run-queue')

      // Plan 004 (decision D7): a message with attachments steers like any
      // other — what it attaches travels in the queue entry and comes back
      // whole, so it no longer waits for the next turn.
      await stream.send('look at this', {
        attached: { attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }], mentionImages: ['shots/a.png'] },
        activeInputDisposition: 'steer',
      })
      expect(steered).toHaveBeenCalledWith('run-queue', { message: 'look at this', attachments: ['file-1'], mentionImages: ['shots/a.png'] })
      expect(queued).not.toHaveBeenCalled()

      // The run ends and hands back what the engine decided follows it: the
      // entries in next run as the following turn, still whole.
      runEvent(socket, 'evt-released', 1, 'run-queue', 'live-queue', 'queued_input_released', {
        next: [{ text: 'look at this', attachments: ['file-1'], mention_images: ['shots/a.png'] }],
        inputs: [],
      })
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual([])
      endTurn(socket, 'evt-done', 2, 'run-queue', 'live-queue')
      await vi.waitFor(() => expect(FakeChatWebSocket.instances).toHaveLength(2))
      const next = FakeChatWebSocket.instances[1]!
      next.open()
      expect(JSON.parse(next.sent[0] ?? '{}')).toMatchObject({
        op: 'start_run',
        message: { content: 'look at this', attachments: ['file-1'], mention_images: ['shots/a.png'] },
      })
      runEvent(next, 'evt-next', 3, 'run-next', 'live-queue', 'turn_started', {})
      endTurn(next, 'evt-next-done', 4, 'run-next', 'live-queue')
      await pendingSend
      expect(stream.takeReturnedDraft()).toBeNull()
    } finally {
      queued.mockRestore()
      steered.mockRestore()
      info.mockRestore()
    }
  }))

  it('gives back what a failed run hands back instead of sending it', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-failed', 'run-failed')
    runEvent(socket, 'evt-released', 1, 'run-failed', 'live-failed', 'queued_input_released', {
      inputs: [{ text: 'after that', attachments: [], mention_images: ['shots/a.png'] }],
    })
    socket.message({ op: 'run_error', request_id: 'req-probe', run_id: 'run-failed', error: 'the provider refused the request' })
    await pendingSend
    expect(FakeChatWebSocket.instances).toHaveLength(1)
    expect(stream.takeReturnedDraft()).toEqual({ text: 'after that', attachments: [], mentionImages: ['shots/a.png'] })
  }))

  // Plan 127: the primary agent's own gate is asked while the response still
  // streams. The requires_action operation must not end the streaming state
  // or set the turn's later events aside, and the approval card hangs on the
  // tool card its tool step names.
  it('keeps streaming through an in-place approval, the card hanging on its tool card', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-inline-approval', 'run-inline-approval')

    runEvent(socket, 'evt-1', 1, 'run-inline-approval', 'live-inline-approval', 'assistant_delta', { text: 'checking' })
    runEvent(socket, 'evt-2', 2, 'run-inline-approval', 'live-inline-approval', 'tool_call_started', { toolName: 'shell', stepId: 'call-1', summary: 'running echo hi' })
    // The gate arrives mid-stream: the legacy op and the canonical event,
    // exactly as the gateway files them.
    socket.message({ op: 'requires_action', request_id: 'req-probe', run_id: 'run-inline-approval', session_id: 'live-inline-approval', data: { action_id: 'act-1', action_kind: 'shell', tool_step_id: 'call-1' } })
    runEvent(socket, 'evt-3', 3, 'run-inline-approval', 'live-inline-approval', 'approval_requested', { actionId: 'act-1', actionKind: 'shell', toolStepId: 'call-1' })
    // Answered where the call is: the stream keeps going, the tool completes.
    runEvent(socket, 'evt-4', 4, 'run-inline-approval', 'live-inline-approval', 'assistant_delta', { text: ' still going' })
    runEvent(socket, 'evt-5', 5, 'run-inline-approval', 'live-inline-approval', 'tool_call_completed', { toolName: 'shell', stepId: 'call-1', summary: 'ran echo hi', displayBody: 'hi' })
    runEvent(socket, 'evt-6', 6, 'run-inline-approval', 'live-inline-approval', 'approval_resolved', { actionId: 'act-1', actionKind: 'shell', toolStepId: 'call-1', decision: 'approved' })

    // Nothing ended the turn: it is still streaming.
    expect(stream.isStreaming.value).toBe(true)

    const host = stream.messages.value.find((message) => message.runId === 'run-inline-approval')
    const drawnText = (host?.blocks ?? []).map((block) => (block as { text?: string }).text ?? '').join('\n')
    expect(drawnText.split('checking').length - 1).toBe(1)
    expect(drawnText.split('still going').length - 1).toBe(1)
    const approval = (host?.blocks ?? []).find((block) => block.kind === 'approval')
    expect(approval).toMatchObject({ actionId: 'act-1', toolStepId: 'call-1', status: 'approved' })
    expect((host?.blocks ?? []).some((block) => block.kind === 'tool' && (block as { step?: { stepId?: string } }).step?.stepId === 'call-1')).toBe(true)
    endTurn(socket, 'evt-7', 7, 'run-inline-approval', 'live-inline-approval')
    await pendingSend
  }))

  it('follows a run resumed after an approval to its end, then sends what it handed back', withFakeWebSocket(async () => {
    const { stream, socket, pendingSend } = await startLiveStream('live-parked', 'run-parked')
    socket.message({ op: 'run_started', request_id: 'req-probe', run_id: 'run-parked', session_id: 'live-parked' })
    socket.message({ op: 'requires_action', request_id: 'req-probe', run_id: 'run-parked', session_id: 'live-parked', data: { action_id: 'act-1' } })

    // After the decision the gateway resumes the run on its own; its account
    // arrives only as events, and every one of them counts.
    runEvent(socket, 'evt-resumed-text', 1, 'run-parked', 'live-parked', 'assistant_delta', { text: 'resumed answer' })
      runEvent(socket, 'evt-released', 2, 'run-parked', 'live-parked', 'queued_input_released', {
        next: [{ text: 'next one', attachments: [], mention_images: [] }],
        inputs: [],
      })
    runEvent(socket, 'evt-completed', 3, 'run-parked', 'live-parked', 'turn_completed', { text: 'resumed answer' })

    const host = stream.messages.value.find((message) => message.runId === 'run-parked')
    expect(host?.blocks?.some((block) => block.kind === 'assistant' && block.text.includes('resumed answer'))).toBe(true)
    await vi.waitFor(() => expect(FakeChatWebSocket.instances).toHaveLength(2))
    const next = FakeChatWebSocket.instances[1]!
    next.open()
    expect(JSON.parse(next.sent[0] ?? '{}')).toMatchObject({ op: 'start_run', message: { content: 'next one' } })
    runEvent(next, 'evt-next', 4, 'run-next', 'live-parked', 'turn_started', {})
    endTurn(next, 'evt-next-done', 5, 'run-next', 'live-parked')
    await pendingSend
  }))

  /** Reads for the conversation a switch lands on: nothing to draw, nothing to ask. */
  function mockEmptySessionFetches(sessionId: string) {
    vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([] as never)
    vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId, nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId, records: [] })
  }

  it('sends what a new conversation\'s first run hands back into that conversation', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockResolvedValue({ accepted: true, preview: { ...emptyPreview, queuedMessages: ['and this'] } })
    const info = vi.spyOn(forebrainApi, 'fileInfo').mockResolvedValue({ id: 'file-1', originalName: 'spec.pdf', mediaType: 'application/pdf' })
    try {
      FakeChatWebSocket.instances = []
      const stream = useChatStream()
      const pendingSend = stream.send('first question')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      socket.message({ op: 'session_bound', request_id: 'req-probe', session_id: 'bound-conversation' })
      runEvent(socket, 'evt-turn', 1, 'run-bound', 'bound-conversation', 'turn_started', {})
      await stream.send('and this', {
        attached: { attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }], mentionImages: [] },
        activeInputDisposition: 'queue',
      })
      expect(queued).toHaveBeenCalledWith('run-bound', { message: 'and this', attachments: ['file-1'], mentionImages: undefined })

      runEvent(socket, 'evt-released', 2, 'run-bound', 'bound-conversation', 'queued_input_released', {
        next: [{ text: 'and this', attachments: ['file-1'], mention_images: [] }],
        inputs: [],
      })
      endTurn(socket, 'evt-done', 3, 'run-bound', 'bound-conversation')

      // The conversation the socket bound while the user stayed in it is the
      // one the follow-up runs in: the entry send had no session of its own.
      await vi.waitFor(() => expect(FakeChatWebSocket.instances).toHaveLength(3))
      const next = FakeChatWebSocket.instances[2]!
      next.open()
      expect(JSON.parse(next.sent[0] ?? '{}')).toMatchObject({
        op: 'start_run',
        session_id: 'bound-conversation',
        message: { content: 'and this', attachments: ['file-1'] },
      })
      runEvent(next, 'evt-next', 4, 'run-next', 'bound-conversation', 'turn_started', {})
      endTurn(next, 'evt-next-done', 5, 'run-next', 'bound-conversation')
      await pendingSend
      expect(stream.takeReturnedDraft()).toBeNull()
    } finally {
      queued.mockRestore()
      info.mockRestore()
    }
  }))

  it('returns what a run hands back to the composer when its conversation was left, instead of sending it into the one on screen', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockResolvedValue({ accepted: true, preview: { ...emptyPreview, queuedMessages: ['look at this'] } })
    const info = vi.spyOn(forebrainApi, 'fileInfo').mockResolvedValue({ id: 'file-1', originalName: 'spec.pdf', mediaType: 'application/pdf' })
    try {
      const { stream, socket, pendingSend } = await startLiveStream('left-queue', 'run-left')
      await stream.send('look at this', {
        attached: { attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }], mentionImages: ['shots/a.png'] },
        activeInputDisposition: 'queue',
      })
      expect(queued).toHaveBeenCalledWith('run-left', { message: 'look at this', attachments: ['file-1'], mentionImages: ['shots/a.png'] })

      // The user opens another conversation before the run ends and hands
      // back what it never took.
      mockEmptySessionFetches('left-elsewhere')
      stream.switchToSession('left-elsewhere')

      runEvent(socket, 'evt-released', 1, 'run-left', 'left-queue', 'queued_input_released', {
        inputs: [{ text: 'look at this', attachments: ['file-1'], mention_images: ['shots/a.png'] }],
      })
      endTurn(socket, 'evt-done', 2, 'run-left', 'left-queue')
      await pendingSend

      // Back to the composer whole, and no second run started anywhere: the
      // messages belong to the conversation that was left, not the one on
      // screen. The hand-back resolves its attachments asynchronously.
      await vi.waitFor(() => expect(stream.takeReturnedDraft()).toEqual({ text: 'look at this', attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }], mentionImages: ['shots/a.png'] }))
      expect(FakeChatWebSocket.instances.filter((s) => s.sent.some((m) => m.includes('"op":"start_run"')))).toHaveLength(1)
    } finally {
      queued.mockRestore()
      info.mockRestore()
      vi.restoreAllMocks()
    }
  }))

  it('keeps a later send\'s stream intact when a send left running in another conversation ends', withFakeWebSocket(async () => {
    try {
      FakeChatWebSocket.instances = []
      const stream = useChatStream()
      stream.sessionId.value = 'race-a'
      const firstSend = stream.send('a question')
      const socketA = FakeChatWebSocket.instances[0]!
      socketA.open()

      // The user opens another conversation and starts a run there while the
      // first send's socket is still out.
      mockEmptySessionFetches('race-b')
      stream.switchToSession('race-b')
      const secondSend = stream.send('b question')
      const socketB = FakeChatWebSocket.instances[2]!
      socketB.open()

      // The left send's socket drops: its cleanup must not end the run on
      // screen — not the working line, not the composer's lock.
      socketA.close()
      await firstSend
      expect(stream.isStreaming.value).toBe(true)
      expect(stream.runtimeStatus.value.kind).toBe('working')

      socketB.message({ op: 'run_started', request_id: 'req-probe', run_id: 'run-b', session_id: 'race-b' })
      expect(stream.contextSignals.value.activeRunId).toBe('run-b')
      const runCancel = vi.spyOn(forebrainApi, 'runCancel').mockResolvedValue({} as never)
      stream.cancel()
      expect(runCancel).toHaveBeenCalledWith('run-b')
      expect(socketB.readyState).toBe(FakeChatWebSocket.OPEN)

      socketB.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-b', data: { text: 'done' } })
      await secondSend
      expect(stream.isStreaming.value).toBe(false)
      runCancel.mockRestore()
    } finally {
      vi.restoreAllMocks()
    }
  }))

  it('keeps a later send\'s stream intact when the send left in another conversation ends by its own terminal op', withFakeWebSocket(async () => {
    try {
      FakeChatWebSocket.instances = []
      const stream = useChatStream()
      stream.sessionId.value = 'race-a'
      const firstSend = stream.send('a question')
      const socketA = FakeChatWebSocket.instances[0]!
      socketA.open()

      // The user opens another conversation and starts a run there while the
      // first send's socket is still out.
      mockEmptySessionFetches('race-b')
      stream.switchToSession('race-b')
      const secondSend = stream.send('b question')
      const socketB = FakeChatWebSocket.instances[2]!
      socketB.open()

      // The left send's run ends the legacy way: its own socket's terminal
      // operation, not a disconnect. It must not unlock the run on screen —
      // that stream belongs to the send holding the controller now.
      socketA.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-a', data: { text: 'a done' } })
      await firstSend
      expect(stream.isStreaming.value).toBe(true)
      expect(stream.runtimeStatus.value.kind).toBe('working')

      // The run on screen can still be stopped, and still ends on its own.
      socketB.message({ op: 'run_started', request_id: 'req-probe', run_id: 'run-b', session_id: 'race-b' })
      expect(stream.contextSignals.value.activeRunId).toBe('run-b')
      const runCancel = vi.spyOn(forebrainApi, 'runCancel').mockResolvedValue({} as never)
      stream.cancel()
      expect(runCancel).toHaveBeenCalledWith('run-b')
      expect(socketB.readyState).toBe(FakeChatWebSocket.OPEN)

      socketB.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-b', data: { text: 'done' } })
      await secondSend
      expect(stream.isStreaming.value).toBe(false)
      runCancel.mockRestore()
    } finally {
      vi.restoreAllMocks()
    }
  }))

  /**
   * Esc while messages wait on the run asks the engine first: only a refusal
   * ("nothing waiting") falls back to stopping the run, which is what Esc means
   * on an empty queue.
   */
  it('Esc interrupts the run before cancelling it', withFakeWebSocket(async () => {
    try {
      FakeChatWebSocket.instances = []
      const stream = useChatStream()
      stream.sessionId.value = 'esc-1'
      const sent = stream.send('a question')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      socket.message({ op: 'run_started', request_id: 'req-probe', run_id: 'run-1', session_id: 'esc-1' })
      expect(stream.contextSignals.value.activeRunId).toBe('run-1')

      const interrupt = vi.spyOn(forebrainApi, 'sessionInterruptSend').mockResolvedValue({ interrupted: true })
      const runCancel = vi.spyOn(forebrainApi, 'runCancel').mockResolvedValue({} as never)

      // A steer waiting: the engine stops the call and the run goes on, so the
      // page must not stop the run underneath it.
      await stream.sendPendingSteersAfterInterrupt()
      expect(interrupt).toHaveBeenCalledWith('esc-1')
      expect(runCancel).not.toHaveBeenCalled()

      // Nothing waiting: the engine refuses and Esc keeps its other meaning.
      interrupt.mockResolvedValue({ interrupted: false })
      await stream.sendPendingSteersAfterInterrupt()
      expect(runCancel).toHaveBeenCalledWith('run-1')

      socket.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-1', data: { text: 'done' } })
      await sent
      expect(stream.isStreaming.value).toBe(false)
      interrupt.mockRestore()
      runCancel.mockRestore()
    } finally {
      vi.restoreAllMocks()
    }
  }))

  /** A send whose conversation is being compacted for it, before its run exists. */
  function startWaitingSend(sessionId: string) {
    FakeChatWebSocket.instances = []
    const stream = useChatStream()
    stream.sessionId.value = sessionId
    const first = stream.send('first question', {
      attached: { attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }], mentionImages: [] },
    })
    const socket = FakeChatWebSocket.instances[0]!
    socket.open()
    const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
    runEvent(socket, 'evt-compacting', 1, '', sessionId, 'context_compacting', { compaction_id: 'c-pre', trigger: 'auto', tokens_before: 1506 })
    return { stream, socket, first, requestId: String(sent.request_id) }
  }

  it('holds a message sent while the send before it waits for its run, then hands it to that run', withFakeWebSocket(async () => {
    const steered = vi.spyOn(forebrainApi, 'runInput').mockResolvedValue({ accepted: true, preview: { ...emptyPreview, pendingSteers: ['also this'] } })
    try {
      const { stream, socket, first, requestId } = startWaitingSend('held-run')

      const held = stream.send('also this', { activeInputDisposition: 'steer' })
      // One send at a time: the second waits behind the first, and shows as queued.
      expect(FakeChatWebSocket.instances).toHaveLength(1)
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual(['also this'])

      socket.message({ op: 'run_started', request_id: requestId, run_id: 'run-held', session_id: 'held-run' })
      await held
      expect(steered).toHaveBeenCalledWith('run-held', { message: 'also this' })
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual([])

      runEvent(socket, 'evt-started', 2, 'run-held', 'held-run', 'turn_started', {})
      endTurn(socket, 'evt-done', 3, 'run-held', 'held-run')
      await first
    } finally {
      steered.mockRestore()
    }
  }))

  it('gives a held message back after the withdrawn send it was waiting behind', withFakeWebSocket(async () => {
    const { stream, socket, first, requestId } = startWaitingSend('held-withdrawn')
    const held = stream.send('and this', { attached: { attachments: [], mentionImages: ['shots/a.png'] } })

    stream.cancel()
    runEvent(socket, 'evt-cancelled', 2, '', 'held-withdrawn', 'context_compact_failed', { compaction_id: 'c-pre', trigger: 'auto', cancelled: true })
    socket.message({ op: 'turn_withdrawn', request_id: requestId, session_id: 'held-withdrawn' })

    // One draft, in the order it was written: the withdrawn message, then the
    // one sent while it waited.
    await first
    await held
    expect(stream.takeReturnedDraft()).toEqual({
      text: 'first question\nand this',
      attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }],
      mentionImages: ['shots/a.png'],
    })
    expect(stream.pendingInputPreview.value.queuedMessages).toEqual([])
  }))

  it('recalls a held message before its run exists', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput')
    try {
      const { stream, socket, first, requestId } = startWaitingSend('held-recall')
      const held = stream.send('never mind', { attached: { attachments: [], mentionImages: ['shots/a.png'] } })

      await expect(stream.editLastQueuedMessage()).resolves.toEqual({ text: 'never mind', attachments: [], mentionImages: ['shots/a.png'] })
      await held
      expect(stream.takeReturnedDraft()).toBeNull()
      expect(queued).not.toHaveBeenCalled()
      expect(stream.pendingInputPreview.value.queuedMessages).toEqual([])

      socket.message({ op: 'run_started', request_id: requestId, run_id: 'run-recall', session_id: 'held-recall' })
      runEvent(socket, 'evt-started', 2, 'run-recall', 'held-recall', 'turn_started', {})
      endTurn(socket, 'evt-done', 3, 'run-recall', 'held-recall')
      await first
    } finally {
      queued.mockRestore()
    }
  }))

  it('gives back a message a run that just ended no longer takes', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockResolvedValue({ accepted: false, preview: emptyPreview })
    try {
      const { stream, socket, pendingSend } = await startLiveStream('live-late', 'run-late')
      await stream.send('too late', { activeInputDisposition: 'queue' })
      expect(stream.takeReturnedDraft()).toEqual({ text: 'too late', attachments: [], mentionImages: [] })
      endTurn(socket, 'evt-done', 1, 'run-late', 'live-late')
      await pendingSend
    } finally {
      queued.mockRestore()
    }
  }))

  it('recalls the newest queued message whole, with its attachments described', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockResolvedValue({
      accepted: true, message: 'look at this', attachments: ['file-1'], mentionImages: ['shots/a.png'], preview: emptyPreview,
    })
    const info = vi.spyOn(forebrainApi, 'fileInfo').mockResolvedValue({ id: 'file-1', originalName: 'spec.pdf', mediaType: 'application/pdf' })
    try {
      const { stream, socket, pendingSend } = await startLiveStream('live-recall', 'run-recall')

      await expect(stream.editLastQueuedMessage()).resolves.toEqual({
        text: 'look at this',
        attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }],
        mentionImages: ['shots/a.png'],
      })
      expect(queued).toHaveBeenCalledWith('run-recall', { action: 'edit_last' })

      endTurn(socket, 'evt-done', 1, 'run-recall', 'live-recall')
      await pendingSend
    } finally {
      queued.mockRestore()
      info.mockRestore()
    }
  }))

  it('recalls nothing, and does not throw, when the run ended before the key', withFakeWebSocket(async () => {
    const queued = vi.spyOn(forebrainApi, 'runQueuedInput').mockRejectedValue(new Error('active run input not available'))
    try {
      const { stream, socket, pendingSend } = await startLiveStream('live-gone', 'run-gone')
      await expect(stream.editLastQueuedMessage()).resolves.toBeNull()
      endTurn(socket, 'evt-done', 1, 'run-gone', 'live-gone')
      await pendingSend
    } finally {
      queued.mockRestore()
    }
  }))

  // Queue semantics characterization (SUBAGENT_CONVERSATION plan 004, step 1).
  // The web entries of Q1–Q12 the browser actually owns are pinned by these
  // tests plus the existing ones named below; the entries the web does not
  // have (the queue itself lives behind the gateway) are not duplicated:
  //
  //   Q1  attachments cannot steer, they queue .... 'queues a message sent during a run whole, and sends it whole when the run hands it back'
  //   Q4  recall asks the run, hands back whole ... 'recalls the newest queued message whole, with its attachments described',
  //                                                'recalls a held message before its run exists'
  //   Q5  a normally-ended run hands back sends ... 'queues a message sent during a run whole, and sends it whole when the run hands it back',
  //                                                'follows a run resumed after an approval to its end, then sends what it handed back',
  //                                                'sends what a new conversation's first run hands back into that conversation'
  //   Q7  a failed run's messages come back ........ 'gives back what a failed run hands back instead of sending it',
  //                                                'returns what a run hands back to the composer when its conversation was left',
  //                                                'gives a held message back after the withdrawn send it was waiting behind'
  it('Q1: steers a text-only message sent during a run', withFakeWebSocket(async () => {
    const steered = vi.spyOn(forebrainApi, 'runInput').mockResolvedValue({ accepted: true, preview: { ...emptyPreview, pendingSteers: ['also this'] } })
    try {
      const { stream, socket, pendingSend } = await startLiveStream('live-steer', 'run-steer')

      await stream.send('also this', { activeInputDisposition: 'steer' })
      expect(steered).toHaveBeenCalledWith('run-steer', { message: 'also this' })
      expect(stream.pendingInputPreview.value.pendingSteers).toEqual(['also this'])

      endTurn(socket, 'evt-done', 1, 'run-steer', 'live-steer')
      await pendingSend
    } finally {
      steered.mockRestore()
    }
  }))

})

describe('a dispatch call the run never answered', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  const issued = (id: string, name: string, args = '{}') => JSON.stringify([
    { type: 'tool_calls', tool_calls: [{ id, type: 'function', function: { name, arguments: args } }] },
  ])

  // A run that stopped under a subagent_* call leaves the call with no row of
  // its own. The execution's card comes from its events; a second, canceled
  // card for the same call is one the terminal does not draw — and with
  // nobody asked (a YOLO conversation) it must not read as a refusal either.
  it('draws no card of its own, while an ordinary call it ran beside still shows canceled', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'Dispatching plan 102:', partsJson: issued('call-run', 'subagent_run') },
      { id: 'a2', rowId: 3, role: 'assistant', content: '', partsJson: issued('call-shell', 'shell', '{"command":"go test ./..."}') },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'dispatch-session', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'dispatch-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'dispatch-session'
      await stream.loadMessages('dispatch-session')

      const turn = stream.messages.value.find((message) => message.role === 'assistant')
      const tools = (turn?.blocks ?? []).filter((block) => block.kind === 'tool')
      expect(tools).toHaveLength(1)
      expect(tools[0]).toMatchObject({
        kind: 'tool',
        step: {
          stepId: 'call-shell',
          status: 'canceled',
          cardFacts: { v: 1, tool: 'shell', status: 'canceled', action: 'Canceled', target: 'go test ./...' },
        },
      })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('names which verbs are dispatches, the same four the terminal does', () => {
    for (const name of ['subagent_fanout', 'subagent_run', 'subagent_send', 'subagent_continue']) {
      expect(isSubagentDispatchTool(name)).toBe(true)
    }
    for (const name of ['shell', 'subagent_status', 'subagent_wait', 'subagent_list', '']) {
      expect(isSubagentDispatchTool(name)).toBe(false)
    }
  })
})

describe('the engine header of a tool card', () => {
  const issued = (id: string, name: string, args: string) => JSON.stringify([
    { type: 'tool_calls', tool_calls: [{ id, type: 'function', function: { name, arguments: args } }] },
  ])

  it('rides a stored tool row and a live payload as facts head parts', () => {
    const row = toolStepFromRow({
      toolStepId: 'c1', partsJson: '[]',
      cardFacts: { v: 1, tool: 'read_file', status: 'completed', action: 'Read', target: 'a.go', suffix: 'lines 1-9', durationMs: 900 },
    })
    expect(factsHeaderParts(row.cardFacts)).toEqual({ action: 'Read', target: 'a.go', suffix: 'lines 1-9', duration: '0.9s' })
    const live = toolStepFromPayload({
      stepId: 's1', toolName: 'shell',
      cardFacts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls' },
    }, true, 'x')
    expect(factsHeaderParts(live.cardFacts)).toEqual({ action: 'Ran', target: 'ls' })
    expect(factsHeaderParts(undefined)).toBeUndefined()
  })

  it('heads a call the run never answered with canceled facts', () => {
    const messages = conversationFromTranscript([
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      {
        id: 'a1', rowId: 2, role: 'assistant', content: '', partsJson: issued('c1', 'shell', '{"command":"go test ./..."}'),
      },
    ] as never)
    const tool = messages.flatMap((m) => m.blocks ?? []).find((b) => b.kind === 'tool')
    expect(tool).toMatchObject({
      kind: 'tool',
      step: {
        stepId: 'c1', status: 'canceled',
        cardFacts: { v: 1, tool: 'shell', status: 'canceled', action: 'Canceled', target: 'go test ./...' },
      },
    })
  })

  it('carries the input and the refusal words a step or a row records', () => {
    // A live started step: the input the engine recorded rides with it — a
    // completed step carries none, and must not wipe it.
    const started = toolStepFromPayload({
      stepId: 's1', toolName: 'shell',
      cardFacts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'ls' },
      input: { command: 'ls -la' },
    }, false, 'x')
    expect(started.cardFacts?.target).toBe('ls')
    expect(started.input).toEqual({ command: 'ls -la' })
    const completed = toolStepFromPayload({ stepId: 's1', toolName: 'shell' }, true, 'x')
    expect({ ...started, ...completed }.input).toEqual({ command: 'ls -la' })

    // A stored row: the input and the refusal words from the tool meta the
    // row kept.
    const meta = JSON.stringify({ tool_name: 'shell', status: 'denied', input: { command: 'rm -rf /' }, deny_feedback: '别删' })
    const row = toolStepFromRow({ toolStepId: 'c9', toolMetaJson: meta })
    expect(row.input).toEqual({ command: 'rm -rf /' })
    expect(row.denyFeedback).toBe('别删')

    // A live refused step reads its refusal words from the tool meta the same way.
    const refused = toolStepFromPayload({
      stepId: 's3', toolName: 'shell', status: 'denied',
      toolMeta: { tool_name: 'shell', status: 'denied', deny_feedback: '别删' },
    }, true, 'x')
    expect(refused.denyFeedback).toBe('别删')
  })
})

describe('shell card and file diff facts', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('rides a live completion payload, whole and untouched', () => {
    const shell = {
      stdout: 'ok  pkg/tool\t0.5s', stderr: 'fail pkg/gateway', exitCode: 1,
      stdoutOmittedBytes: 421888, stderrOmittedBytes: 0, omittedBytes: 0,
      retrieveId: 7, spoolOmittedBytes: 0,
      files: [{ verb: 'Updated', path: 'a.go', added: 2, deleted: 1, unifiedDiff: '@@ -1 +1 @@\n-x\n+y' }],
      notes: ['… 7 more files changed'],
    }
    const cardFacts = { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'go test', result: { shell } }
    const step = toolStepFromPayload({ stepId: 'sh-1', toolName: 'shell', cardFacts }, true, 'x')
    expect(step.cardFacts?.result?.shell).toEqual(shell)
    // The result branch rides the completion only: a started step carries none.
    const running = toolStepFromPayload({
      stepId: 'sh-1', toolName: 'shell',
      cardFacts: { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'go test' },
    }, false, 'x')
    expect(running.cardFacts?.result).toBeUndefined()
  })

  it('rides a stored row a reload reads, shell and file tool alike', () => {
    const shell = {
      stdout: 'M a.go', stderr: '', stdoutOmittedBytes: 0, stderrOmittedBytes: 0,
      omittedBytes: 0, retrieveId: 0, spoolOmittedBytes: 0,
      files: [{ verb: 'Created', path: 'b.go', added: 3, deleted: 0 }], notes: [],
    }
    const shellFacts = { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls', result: { shell } }
    const shellRow = toolStepFromRow({
      toolStepId: 'c-sh', partsJson: '[]',
      toolMetaJson: JSON.stringify({ tool_name: 'shell', status: 'completed' }),
      cardFacts: shellFacts,
    })
    expect(shellRow.cardFacts?.result?.shell).toEqual(shell)

    const diff = { path: 'a.go', added: 1, deleted: 2, unifiedDiff: '@@ -1,2 +1 @@\n-a\n-b\n+c' }
    const edit = toolStepFromRow({
      toolStepId: 'c-edit', partsJson: '[]',
      toolMetaJson: JSON.stringify({ tool_name: 'edit_file', status: 'completed' }),
      cardFacts: { v: 1, tool: 'edit_file', status: 'completed', action: 'Edited', target: 'a.go', result: { file: { path: 'a.go', diff } } },
    })
    expect(edit.cardFacts?.result?.file?.diff).toEqual(diff)
    // A row that carries no facts carries no card data.
    expect(toolStepFromRow({ toolStepId: 'c-old', partsJson: '[]' }).cardFacts).toBeUndefined()
  })
})

describe('card facts on every projection (plan 521B)', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  const shellFacts: CardFacts = {
    v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'make', durationMs: 1500,
    result: {
      shell: {
        stdout: 'hello', stderr: '', exitCode: 0,
        stdoutOmittedBytes: 0, stderrOmittedBytes: 0, omittedBytes: 0,
        retrieveId: 0, spoolOmittedBytes: 0, files: [], notes: [],
      },
    },
  }

  it('rides a live payload into the step, running and settled alike', () => {
    const running = { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'make' }
    const started = toolStepFromPayload({
      stepId: 's1', toolName: 'shell', cardFacts: running,
    }, false, 'x')
    expect(started.cardFacts).toEqual(running)
    expect(started.cardFacts?.result).toBeUndefined()

    const completed = toolStepFromPayload({ stepId: 's1', toolName: 'shell', cardFacts: shellFacts }, true, 'x')
    expect(completed.cardFacts).toEqual(shellFacts)

    // A payload without facts — or carrying a document this build does not
    // read — carries none.
    expect(toolStepFromPayload({ stepId: 's2', toolName: 'shell' }, true, 'x').cardFacts).toBeUndefined()
    expect(toolStepFromPayload({ stepId: 's3', toolName: 'shell', cardFacts: { v: 2, tool: 'shell' } }, true, 'x').cardFacts).toBeUndefined()
    expect(toolStepFromPayload({ stepId: 's4', toolName: 'shell', cardFacts: '{"v":1,"tool":"shell"}' }, true, 'x').cardFacts).toBeUndefined()
    expect(toolStepFromPayload({ stepId: 's5', toolName: 'shell', cardFacts: { v: 1 } }, true, 'x').cardFacts).toBeUndefined()
  })

  it('rides a stored row into the step, and closes the subagent worker projection', () => {
    const row = toolStepFromRow({ toolStepId: 'c-1', partsJson: '[]', cardFacts: shellFacts })
    expect(row.cardFacts).toEqual(shellFacts)
    expect(toolStepFromRow({ toolStepId: 'c-1', partsJson: '[]' }).cardFacts).toBeUndefined()

    const worker = [
      { id: 'w-user', rowId: 1, role: 'user', content: 'run it' },
      { id: 'w-call', rowId: 2, role: 'assistant', content: '', partsJson: JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id: 'c-1', type: 'function', function: { name: 'shell', arguments: '{}' } }] }]) },
      { id: 'w-tool', rowId: 3, role: 'tool', content: '{}', toolStepId: 'c-1', cardFacts: shellFacts },
    ] as unknown as Parameters<typeof subagentBlocksFromTranscript>[0]
    const tool = subagentBlocksFromTranscript(worker).find((block) => block.kind === 'tool')
    expect(tool && tool.kind === 'tool' ? tool.step.cardFacts : undefined).toEqual(shellFacts)
  })

  it('drops the not-run sentinel rows by their facts reason alone', () => {
    // A row drops when its facts reason names the verdict the sentinel once
    // did (plan 521B).
    for (const reason of ['steer_preempted', 'rejection_stopped', 'cancelled_before_start']) {
      expect(isHiddenRunRow({ cardFacts: { v: 1, tool: 'shell', status: 'not_run', reason } })).toBe(true)
    }
    expect(isHiddenRunRow({ cardFacts: { v: 1, tool: 'shell', status: 'not_run', reason: 'other' } })).toBe(false)
    // A row that carries no facts is not dropped: there is no body to read.
    expect(isHiddenRunRow({})).toBe(false)

    const issued = (id: string, toolName: string) => JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id, type: 'function', function: { name: toolName, arguments: '{}' } }] }])
    const historyRows = (cardFacts: CardFacts, toolName = 'shell') => [
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      { id: 'a1', rowId: 2, role: 'assistant', content: '', partsJson: issued('call-s', toolName) },
      { id: 't1', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-s', cardFacts },
    ] as never
    const toolBlocks = (rows: Parameters<typeof conversationFromTranscript>[0]) =>
      conversationFromTranscript(rows).flatMap((message) => message.blocks ?? []).filter((block) => block.kind === 'tool')
    // A delivered plan review closed its gate: the row draws nothing.
    expect(toolBlocks(historyRows({ v: 1, tool: 'exit_plan_mode', status: 'denied', reason: 'plan_review_delivered' }, 'exit_plan_mode'))).toHaveLength(0)
    // A cardless exit-plan answer with no feedback draws nothing either.
    expect(toolBlocks(historyRows({ v: 1, tool: 'exit_plan_mode', status: 'denied' }, 'exit_plan_mode'))).toHaveLength(0)
    // An ordinary settled call still draws its card, facts and all.
    const drawn = toolBlocks(historyRows(shellFacts))
    expect(drawn).toHaveLength(1)
    expect(drawn[0].kind === 'tool' ? drawn[0].step.cardFacts : undefined).toEqual(shellFacts)
  })

  it('reads a settled question’s entries from the facts', () => {
    const entries = answeredAskEntriesFromFacts({
      v: 1, tool: 'user_interaction', status: 'completed',
      result: { ask: {
        questions: [
          { header: 'Mode', question: 'Which mode?' },
          { header: 'Scope', question: 'Which part?' },
        ],
        answers: [
          { header: 'Mode', selections: ['Thorough'] },
          { header: 'Scope', other: 'just the gateway' },
        ],
      } },
    }, '(no answer)')
    expect(entries).toEqual([
      { question: 'Which mode?', answers: ['Thorough'] },
      { question: 'Which part?', answers: ['just the gateway'] },
    ])
    expect(answeredAskEntriesFromFacts({ v: 1, tool: 'shell' })).toEqual([])
  })

  it('is not read from a document the page cannot trust', () => {
    expect(cardFactsFrom({ v: 1, tool: 'shell' })?.tool).toBe('shell')
    expect(cardFactsFrom({ v: 0, tool: 'shell' })).toBeUndefined()
    expect(cardFactsFrom({ v: 1, tool: '   ' })).toBeUndefined()
    expect(cardFactsFrom([{ v: 1, tool: 'shell' }])).toBeUndefined()
  })

  it('rides a live tool call’s facts from its start to its completion', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const stream = useChatStream()
    try {
      stream.sessionId.value = 'live-facts'
      const pendingSend = stream.send('run it')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const runEvent = (id: string, sequence: number, type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        data: { id, sequence, type, run_id: 'run-facts', session_id: 'live-facts', created_at: `2026-06-14T00:00:0${sequence}.000Z`, payload },
      })
      runEvent('evt-0', 0, 'turn_started', {})
      const running = { v: 1, tool: 'shell', status: 'running', action: 'Running', target: 'make' }
      runEvent('evt-1', 1, 'tool_call_started', { toolName: 'shell', stepId: 'call-f', summary: 'running make', cardFacts: running })
      runEvent('evt-2', 2, 'tool_output_delta', { stepId: 'call-f', text: 'compiling\n' })
      const live = stream.messages.value.find((message) => message.runId === 'run-facts')?.blocks?.find((block) => block.kind === 'tool')
      expect(live && live.kind === 'tool' ? live.step.cardFacts : undefined).toEqual(running)
      expect(live && live.kind === 'tool' ? live.step.output : undefined).toBe('compiling\n')

      runEvent('evt-3', 3, 'tool_call_completed', { toolName: 'shell', stepId: 'call-f', summary: 'ran make', displayBody: '**shell**\n\nhello', cardFacts: shellFacts })
      const done = stream.messages.value.find((message) => message.runId === 'run-facts')?.blocks?.find((block) => block.kind === 'tool')
      expect(done && done.kind === 'tool' ? done.step.cardFacts : undefined).toEqual(shellFacts)
      runEvent('evt-4', 4, 'turn_completed', { text: 'done' })
      socket.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-facts', data: { text: 'done' } })
      await pendingSend
    } finally {
      stream.dispose()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

describe('conversation timeline copy', () => {
  it('has both locales for every new visible string', () => {
    for (const locale of ['zh', 'en'] as const) {
      setLocale(locale)
      for (const key of ['chat.toolCanceled'] as const) {
        expect(t(key).length).toBeGreaterThan(0)
        expect(t(key)).not.toBe(key)
      }
    }
    setLocale('en')
  })
})

describe('approval anchoring on the conversation timeline', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  /**
   * A gate belongs directly above the call it gated - the same place the
   * terminal prints the line. Records name the tool step they hold, so the
   * API's own projection rule (host = assistant row for the run) does not
   * decide where they land.
   */
  it('lands a replayed approval directly above the call it gated', async () => {
    const issuedCall = (id: string, name: string) => JSON.stringify([
      { type: 'tool_calls', tool_calls: [{ id, type: 'function', function: { name, arguments: '{}' } }] },
    ])
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'a1', rowId: 1, role: 'assistant', content: '', partsJson: issuedCall('call-exit', 'exit_plan_mode') },
      { id: 'a2', rowId: 2, role: 'assistant', content: '', partsJson: issuedCall('call-shell', 'shell') },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'anchor-session', nextCursor: 4, highWater: 4, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-1', sequence: 1, schemaVersion: 1, runId: 'run-1', sessionId: 'anchor-session', type: 'approval_requested', payload: { actionId: 'act-exit', actionKind: 'exit_plan_mode', toolStepId: 'call-exit' } },
        { id: 'evt-2', sequence: 2, schemaVersion: 1, runId: 'run-1', sessionId: 'anchor-session', type: 'approval_resolved', payload: { actionId: 'act-exit', actionKind: 'exit_plan_mode', decision: 'cancelled', toolStepId: 'call-exit', confirmation: '✗ You canceled forebrain\'s request to exit plan mode' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'anchor-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'anchor-session'
      await stream.loadMessages('anchor-session')

      const turn = stream.messages.value[0]
      expect(turn?.blocks?.map((block) => block.kind)).toEqual(['approval', 'gate', 'tool'])
      expect(turn?.blocks?.[0]).toMatchObject({
        kind: 'approval', actionId: 'act-exit', status: 'cancelled',
        confirmation: '✗ You canceled forebrain\'s request to exit plan mode',
      })
      // The line lands at the exit call's own position, on the anchor that
      // marks it; the shell call issued afterwards reads below both.
      expect(turn?.blocks?.[1]).toMatchObject({ kind: 'gate', stepId: 'call-exit' })
      expect(turn?.blocks?.[2]).toMatchObject({ kind: 'tool', step: { stepId: 'call-shell' } })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps a gate whose call this client cannot place on its run projection', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'floating-session', nextCursor: 1, highWater: 1, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-1', sequence: 1, schemaVersion: 1, runId: 'run-9', sessionId: 'floating-session', type: 'approval_resolved', payload: { actionId: 'act-9', actionKind: 'shell', decision: 'cancelled', toolStepId: 'call-missing', confirmation: '✗ You canceled the request to run ls' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'floating-session', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'floating-session'
      await stream.loadMessages('floating-session')

      const blocks = stream.messages.value.flatMap((message) => message.blocks ?? [])
      expect(blocks).toHaveLength(1)
      expect(blocks[0]).toMatchObject({ kind: 'approval', actionId: 'act-9', status: 'cancelled' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })
})

describe('timeline block key', () => {
  it('follows the block, not its position', () => {
    const tool = (stepId: string): TimelineBlock => ({
      kind: 'tool',
      step: { stepId, toolName: 'read_file',  status: 'done' },
    })
    const a = tool('step-a')
    const b = tool('step-b')
    // 同一个块在插入别的东西之后仍然给同一个 key。
    expect(timelineBlockKey(a, 0)).toBe(timelineBlockKey(a, 3))
    expect(timelineBlockKey(a, 0)).not.toBe(timelineBlockKey(b, 0))
    // 带 id 的块同理。
    const approval: TimelineBlock = { kind: 'approval', id: 'act-1', actionId: 'act-1', actionKind: 'shell', status: 'allowed' }
    expect(timelineBlockKey(approval, 0)).toBe(timelineBlockKey(approval, 5))
    // 两者的 id 都缺时只能退回位置（最后手段）。
    expect(timelineBlockKey({ kind: 'assistant', text: 'x', open: false }, 2)).toBe('assistant-at-2')
  })
})

/**
 * A conversation stopped by a usage limit waits for the runtime to continue it.
 * The wait is live state: the observer's binding says what is pending, events
 * after the binding change it, and the replay that overlaps the history rows
 * changes nothing — it may describe a wait a restarted gateway no longer has.
 */
// The idle composer's next-step ghost (plan 344) is the conversation's own live
// fact, push-only: a prediction sets it, a new turn or leaving the session drops
// it, and a replayed copy on bind says nothing. Accept and dismiss hand the same
// choice the terminal's key presses give to the gateway.
describe('next-step suggestion ghost (push-only)', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: 'ended-run', session_id: 's1', created_at: '2026-11-21T08:00:00Z', payload },
    })
  }

  async function mountStream(events: unknown[] = []) {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: events.length, hasMore: false, schemaVersion: 1, events,
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const stream = useChatStream()
    stream.switchToSession('s1')
    await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
    const observer = FakeChatWebSocket.instances[0]!
    observer.open()
    observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: events.length } })
    const restore = () => {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
    return { stream, observer, restore }
  }

  it('shows a live prediction, ignores its replay, and clears it on a new turn', async () => {
    const { stream, observer, restore } = await mountStream()
    try {
      expect(stream.suggestion.value).toBeNull()
      observerEvent(observer, 'evt-sugg', 6, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.suggestion.value).toBe('run the tests')
      // The same event arriving again draws nothing more.
      observerEvent(observer, 'evt-sugg', 6, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.suggestion.value).toBe('run the tests')
      // A new turn supersedes the idle ghost: a throttled engine that generates
      // nothing this turn must not leave a stale prediction showing.
      observerEvent(observer, 'evt-start', 7, 'turn_started', {})
      expect(stream.suggestion.value).toBeNull()
      // An empty prediction clears the ghost rather than showing a blank one.
      observerEvent(observer, 'evt-sugg-2', 8, 'prompt_suggested', { suggestion: '   ' })
      expect(stream.suggestion.value).toBeNull()
    } finally {
      restore()
    }
  })

  it('never replays a prediction on bind: only a live one sets the ghost', async () => {
    const { stream, observer, restore } = await mountStream([
      { id: 'evt-old', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'old-run', type: 'prompt_suggested', createdAt: '2026-11-21T07:00:00Z', payload: { suggestion: 'stale ghost' } },
    ])
    try {
      expect(stream.suggestion.value).toBeNull()
      observerEvent(observer, 'evt-live', 2, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.suggestion.value).toBe('run the tests')
    } finally {
      restore()
    }
  })

  it('accept and dismiss hand the choice to the gateway and drop the ghost', async () => {
    const { stream, observer, restore } = await mountStream()
    const suggSpy = vi.spyOn(forebrainApi, 'promptSuggestion').mockResolvedValue({ session_id: 's1' })
    try {
      // Nothing showing: neither answer fires a request.
      expect(stream.acceptSuggestion()).toBe(false)
      expect(stream.dismissSuggestion()).toBe(false)
      expect(suggSpy).not.toHaveBeenCalled()

      observerEvent(observer, 'evt-sugg', 6, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.acceptSuggestion()).toBe(true)
      expect(stream.suggestion.value).toBeNull()
      expect(suggSpy).toHaveBeenCalledWith('s1', 'accept')

      observerEvent(observer, 'evt-sugg-2', 7, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.dismissSuggestion()).toBe(true)
      expect(stream.suggestion.value).toBeNull()
      expect(suggSpy).toHaveBeenCalledWith('s1', 'dismiss')
      expect(suggSpy).toHaveBeenCalledTimes(2)
    } finally {
      suggSpy.mockRestore()
      restore()
    }
  })

  it('clears the ghost when the page leaves the session', async () => {
    const { stream, observer, restore } = await mountStream()
    try {
      observerEvent(observer, 'evt-sugg', 6, 'prompt_suggested', { suggestion: 'run the tests' })
      expect(stream.suggestion.value).toBe('run the tests')
      stream.resetForNewChat()
      expect(stream.suggestion.value).toBeNull()
    } finally {
      restore()
    }
  })
})

describe('auto-continue after a usage limit', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: 'stopped-run', session_id: 's1', created_at: '2026-09-29T23:00:00Z', payload },
    })
  }

  it('shows the wait the binding reports, follows live events, and lets the page cancel it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const cancelSpy = vi.spyOn(forebrainApi, 'cancelAutoContinue').mockResolvedValue({ cancelled: true })
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      expect(JSON.parse(observer.sent[0] ?? '{}')).toMatchObject({ op: 'bind_session', session_id: 's1' })

      observer.message({
        op: 'session_bound',
        session_id: 's1',
        data: { cursor: 0, high_water: 5, auto_continue: { continue_at: '2026-09-30T02:10:05Z', code: 'rate_limit_quota', attempt: 1 } },
      })
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T02:10:05Z', attempt: 1 })

      // The replay up to the binding's high water is already accounted for.
      observerEvent(observer, 'evt-replayed-cancel', 4, 'auto_continue_cancelled', { reason: 'user' })
      observerEvent(observer, 'evt-replayed-start', 5, 'auto_continue_started', { prompt: 'old continuation' })
      expect(stream.autoContinue.value).not.toBeNull()
      expect(stream.messages.value).toEqual([])

      // A new turn superseded it, then the runtime armed the next attempt.
      observerEvent(observer, 'evt-superseded', 6, 'auto_continue_cancelled', { reason: 'superseded' })
      expect(stream.autoContinue.value).toBeNull()
      observerEvent(observer, 'evt-scheduled', 7, 'auto_continue_scheduled', { continue_at: '2026-09-30T07:10:05Z', code: 'rate_limit_quota', attempt: 2 })
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T07:10:05Z', attempt: 2 })
      // Events are filed under the stopped run; they must not reopen its turn.
      expect(stream.messages.value).toEqual([])

      expect(stream.cancelAutoContinue()).toBe(true)
      expect(stream.autoContinue.value).toBeNull()
      expect(cancelSpy).toHaveBeenCalledWith('s1')
      expect(stream.cancelAutoContinue()).toBe(false)

      // The wait ran out on another page's watch: the continuation's message
      // appears here too, as the user row a reload will show.
      observerEvent(observer, 'evt-scheduled-2', 8, 'auto_continue_scheduled', { continue_at: '2026-09-30T08:10:05Z', code: 'rate_limit_quota', attempt: 1 })
      observerEvent(observer, 'evt-started', 9, 'auto_continue_started', { attempt: 1, prompt: 'Continue from where you left off.' })
      expect(stream.autoContinue.value).toBeNull()
      expect(stream.messages.value.map((m) => [m.role, m.content])).toEqual([['user', 'Continue from where you left off.']])
      // The same event arriving again draws nothing more.
      observerEvent(observer, 'evt-started', 9, 'auto_continue_started', { attempt: 1, prompt: 'Continue from where you left off.' })
      expect(stream.messages.value).toHaveLength(1)
    } finally {
      for (const spy of spies) spy.mockRestore()
      cancelSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('keeps each agent’s wait in its own view and cancels it by its agent', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const cancelSpy = vi.spyOn(forebrainApi, 'cancelAutoContinue').mockResolvedValue({ cancelled: true })
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()

      // The binding restores the conversation's wait and each subagent's.
      observer.message({
        op: 'session_bound',
        session_id: 's1',
        data: { cursor: 0, high_water: 3, auto_continues: [
          { continue_at: '2026-09-30T02:10:05Z', code: 'rate_limit_quota', attempt: 1 },
          { agent_id: 'task-a', continue_at: '2026-09-30T03:10:05Z', code: 'rate_limit_quota', attempt: 2 },
        ] },
      })
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T02:10:05Z', attempt: 1 })
      expect(stream.autoContinueForView('task-a')).toMatchObject({ continueAt: '2026-09-30T03:10:05Z', attempt: 2 })

      // A live event for another subagent lands in that subagent's own view and
      // leaves the conversation's wait alone.
      observerEvent(observer, 'evt-sub', 4, 'auto_continue_scheduled', { agent_id: 'task-b', continue_at: '2026-09-30T04:10:05Z', code: 'rate_limit_quota', attempt: 1 })
      expect(stream.autoContinueForView('task-b')).toMatchObject({ continueAt: '2026-09-30T04:10:05Z' })
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T02:10:05Z' })

      // Cancelling a subagent names it; the conversation's wait is untouched.
      expect(stream.cancelAutoContinue('task-a')).toBe(true)
      expect(cancelSpy).toHaveBeenCalledWith('s1', 'task-a')
      expect(stream.autoContinueForView('task-a')).toBeNull()
      expect(stream.autoContinue.value).not.toBeNull()
      expect(stream.cancelAutoContinue('task-a')).toBe(false)
    } finally {
      for (const spy of spies) spy.mockRestore()
      cancelSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // The send that hit the limit hears the scheduled event on its own socket,
  // which can beat the observer's binding to the page. The binding's snapshot
  // is older than that event and must not take the notice down again.
  it('keeps a wait the send socket reported before the observer bound', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      const pendingSend = stream.send('summarize the repo')
      const sendSocket = FakeChatWebSocket.instances[0]!
      sendSocket.open()
      sendSocket.message({ op: 'session_bound', request_id: 'r', session_id: 's1' })
      sendSocket.message({ op: 'run_started', request_id: 'r', run_id: 'stopped-run', session_id: 's1' })
      observerEvent(sendSocket, 'evt-scheduled', 12, 'auto_continue_scheduled', { continue_at: '2026-09-30T02:10:05Z', code: 'rate_limit_quota', attempt: 1 })
      sendSocket.message({ op: 'run_error', request_id: 'r', run_id: 'stopped-run', session_id: 's1', error: 'Usage limit reached' })
      await pendingSend
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T02:10:05Z' })

      const observer = FakeChatWebSocket.instances.find((socket) => socket !== sendSocket)!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 11 } })
      expect(stream.autoContinue.value).toMatchObject({ continueAt: '2026-09-30T02:10:05Z' })
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('cancels the wait when the page sends a message', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const cancelSpy = vi.spyOn(forebrainApi, 'cancelAutoContinue').mockResolvedValue({ cancelled: true })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      stream.autoContinue.value = { continueAt: '2026-09-30T02:10:05Z', code: 'rate_limit_quota' }
      void stream.send('actually, do this instead')
      expect(stream.autoContinue.value).toBeNull()
      expect(cancelSpy).toHaveBeenCalledWith('s1')
    } finally {
      cancelSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

/**
 * A heartbeat starts a turn nobody on this page asked for: its prompt reaches
 * every page watching the conversation as that turn's first row, marked as the
 * heartbeat's the way a reload shows it. The replay that overlaps the history
 * rows draws nothing — those rows already hold the prompt as the user row the
 * runtime wrote.
 */
describe('a heartbeat turn in its conversation', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: 'beat-run', session_id: 's1', created_at: '2026-10-03T23:00:00Z', payload },
    })
  }

  it('draws the heartbeat prompt only when the event is new', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      expect(JSON.parse(observer.sent[0] ?? '{}')).toMatchObject({ op: 'bind_session', session_id: 's1' })

      observer.message({
        op: 'session_bound',
        session_id: 's1',
        data: { cursor: 0, high_water: 5 },
      })

      // The replay up to the binding's high water is already in the history
      // rows the page loaded; drawing it again would show the prompt twice.
      observerEvent(observer, 'evt-replayed', 4, 'heartbeat_fired', { prompt: 'anything new?' })
      expect(stream.messages.value).toEqual([])

      // A beat fires while this page watches: its prompt becomes the turn's
      // first row, marked as the heartbeat's.
      observerEvent(observer, 'evt-fired', 6, 'heartbeat_fired', { prompt: 'anything new?' })
      expect(stream.messages.value).toEqual([
        { id: 'heartbeat-evt-fired', role: 'user', content: 'anything new?', origin: 'heartbeat' },
      ])

      // The same event arriving again — the reconnect the observer's identity
      // check exists for — draws nothing more.
      observerEvent(observer, 'evt-fired', 6, 'heartbeat_fired', { prompt: 'anything new?' })
      expect(stream.messages.value).toHaveLength(1)
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('reads the origin back off a stored user row', () => {
    const conversation = conversationFromTranscript([
      { role: 'user', content: 'anything new?', origin: 'heartbeat' },
      { role: 'assistant', content: 'nothing yet' },
      { role: 'user', content: 'thanks' },
    ])
    expect(conversation[0]).toMatchObject({ role: 'user', content: 'anything new?', origin: 'heartbeat' })
    expect(conversation[2].origin).toBeUndefined()
  })
})

/**
 * A background process's exit note (plans 518/519) reaches the conversation on
 * four paths: the reloaded row, a steer delivered to a running turn, a
 * subagent's delivery, and the announcement that wakes an idle conversation.
 * Every path must land on the same card facts, and the announcement must not
 * draw what the history rows (or a replay up to the bind's high water) already
 * hold.
 */
describe('a background process exit is drawn as its own card', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  const noteText = '<system-reminder>\nBackground process 1 exited: job\nexit_code: 137\nexit_signal: 9\nlog: /tmp/job.log\nrecent_output:\nboom\n</system-reminder>'
  const exitBody = '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log'
  const exitPayload = {
    process_exit_body: exitBody,
    process_exit_failed: true,
    process_exit_code: 137,
    process_exit_signal: 9,
  }

  it('copies the four process-exit facts off a stored user row', () => {
    const conversation = conversationFromTranscript([
      {
        id: 'p1', rowId: 1, role: 'user', content: noteText, origin: 'process',
        processExitBody: exitBody, processExitFailed: true, processExitCode: 137, processExitSignal: 9,
      },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'checked the log' },
      {
        id: 'p2', rowId: 3, role: 'user', content: '<system-reminder>\nBackground process 2 exited: ok\n</system-reminder>',
        origin: 'process', processExitBody: '`ok`\nexited with code 0', processExitFailed: false, processExitCode: 0, processExitSignal: 0,
      },
      { id: 'u1', rowId: 4, role: 'user', content: 'hello' },
    ] as unknown as Parameters<typeof conversationFromTranscript>[0])

    expect(conversation[0]).toMatchObject({
      id: 'p1', role: 'user', origin: 'process', content: noteText,
      processExitBody: exitBody, processExitFailed: true, processExitCode: 137, processExitSignal: 9,
    })
    // A clean exit's zeros are facts too: `0` and `false` are copied, not
    // dropped as absent.
    expect(conversation[2]).toMatchObject({
      id: 'p2', origin: 'process', processExitBody: '`ok`\nexited with code 0',
      processExitFailed: false, processExitCode: 0, processExitSignal: 0,
    })
    // A row of another origin carries none of them.
    expect(conversation[3].processExitBody).toBeUndefined()
    expect(conversation[3].processExitFailed).toBeUndefined()
  })

  it('replays a subagent process exit note as a process-exit block, not the user’s block', async () => {
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: 'first', runId: '' },
      { id: 'assistant-1', role: 'assistant', content: 'first answer', runId: 'parent-1' },
    ])
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-1', nextCursor: 4, highWater: 4, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_spawned', createdAt: '2026-09-06T00:00:01Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', task: 'watch the job', parentRunId: 'parent-1', executionId: 'exec-1' } },
        { id: 'note-1', sequence: 2, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_input_delivered', createdAt: '2026-09-06T00:00:02Z', payload: { agentId: 'agent-1', executionId: 'exec-1', text: noteText, origin: 'process', ...exitPayload } },
        { id: 'ended-1', sequence: 3, schemaVersion: 1, sessionId: 'session-1', runId: 'child-1', type: 'subagent_ended', createdAt: '2026-09-06T00:00:03Z', payload: { agentId: 'agent-1', agentType: 'explore', taskId: 'task-1', parentRunId: 'parent-1', executionId: 'exec-1', status: 'ok' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 'session-1', records: [] })
    const stream = useChatStream()
    try {
      stream.sessionId.value = 'session-1'
      await stream.loadMessages('session-1')

      const agent = stream.subagents.value.find((record) => record.agentId === 'agent-1')
      expect(agent?.blocks.map((block) => block.kind)).toEqual(['prompt', 'process-exit', 'worked'])
      expect(agent?.blocks.find((block) => block.kind === 'process-exit')).toMatchObject({
        id: 'note-1',
        body: exitBody,
        failed: true,
        exitCode: 137,
        exitSignal: 9,
      })
    } finally {
      stream.dispose()
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, runId: string, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: runId, session_id: 's1', created_at: '2026-12-16T08:00:00Z', payload },
    })
  }

  async function bindStream(opts: { rows?: unknown[]; events?: unknown[]; highWater?: number } = {}) {
    const rows = opts.rows ?? []
    const events = opts.events ?? []
    const highWater = opts.highWater ?? events.length
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(rows as never),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: events.length, highWater: events.length, hasMore: false, schemaVersion: 1, events,
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const stream = useChatStream()
    stream.switchToSession('s1')
    await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
    const observer = FakeChatWebSocket.instances[0]!
    observer.open()
    observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: events.length, high_water: highWater } })
    const restore = () => {
      // The stream's observer and clocks go with the test: a left-behind
      // observer re-opens on its own clock and lands in a later test's list.
      stream.dispose()
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
    return { stream, observer, restore }
  }

  // The idle conversation is woken by the exit, not reloaded: the card has to
  // appear from the announcement alone, as the first row of the turn it
  // started, and a duplicate delivery must not draw it twice.
  it('draws the card a process exit wakes an idle conversation with, without a reload, once', async () => {
    const { stream, observer, restore } = await bindStream({ highWater: 5 })
    try {
      expect(stream.messages.value).toEqual([])
      observerEvent(observer, 'evt-fired', 6, 'run-wake', 'process_exit_fired', exitPayload)
      expect(stream.messages.value).toHaveLength(1)
      expect(stream.messages.value[0]).toMatchObject({
        id: 'process-exit-evt-fired',
        role: 'user',
        origin: 'process',
        content: exitBody,
        processExitBody: exitBody,
        processExitFailed: true,
        processExitCode: 137,
        processExitSignal: 9,
      })
      // The reconnect's duplicate of the same event draws nothing more.
      observerEvent(observer, 'evt-fired', 6, 'run-wake', 'process_exit_fired', exitPayload)
      expect(stream.messages.value).toHaveLength(1)
    } finally {
      restore()
    }
  })

  // Whichever order the announcement and the turn's start reach the page, the
  // card is the turn's first line and appears exactly once.
  it('draws the same single card whether the announcement arrives before or after turn_started', async () => {
    const before = await bindStream({ highWater: 5 })
    try {
      observerEvent(before.observer, 'evt-fired', 6, 'run-wake', 'process_exit_fired', exitPayload)
      observerEvent(before.observer, 'evt-turn', 7, 'run-wake', 'turn_started', {})
      expect(before.stream.messages.value.map((message) => message.role)).toEqual(['user', 'assistant'])
      expect(before.stream.messages.value[0]).toMatchObject({ origin: 'process', processExitBody: exitBody })
      expect(before.stream.messages.value[1]).toMatchObject({ role: 'assistant', runId: 'run-wake' })
    } finally {
      before.restore()
    }

    const after = await bindStream({ highWater: 5 })
    try {
      observerEvent(after.observer, 'evt-turn', 6, 'run-wake', 'turn_started', {})
      observerEvent(after.observer, 'evt-fired', 7, 'run-wake', 'process_exit_fired', exitPayload)
      expect(after.stream.messages.value.map((message) => message.role)).toEqual(['user', 'assistant'])
      expect(after.stream.messages.value[0]).toMatchObject({ origin: 'process', processExitBody: exitBody })
      expect(after.stream.messages.value[1]).toMatchObject({ role: 'assistant', runId: 'run-wake' })
      expect(after.stream.messages.value.filter((message) => message.origin === 'process')).toHaveLength(1)
    } finally {
      after.restore()
    }
  })

  // The wake turn persists the note as a user row right after its start, and
  // the announcement is durable too: a page that loads those rows and then
  // replays the announcement across its bind draws the card once.
  it('draws a process exit already in the history once, when the announcement replays across the bind', async () => {
    const rows = [
      { id: 'row-p1', rowId: 1, role: 'user', content: noteText, origin: 'process', processExitBody: exitBody, processExitFailed: true, processExitCode: 137, processExitSignal: 9 },
      { id: 'row-a1', rowId: 2, role: 'assistant', content: 'checked the log' },
    ]
    const events = [
      { id: 'evt-fired', sequence: 2, schemaVersion: 1, sessionId: 's1', runId: 'run-wake', type: 'process_exit_fired', createdAt: '2026-12-16T08:00:00Z', payload: exitPayload },
    ]
    const { stream, observer, restore } = await bindStream({ rows, events, highWater: 2 })
    try {
      expect(stream.messages.value.filter((message) => message.origin === 'process')).toHaveLength(1)
      expect(stream.messages.value[0]).toMatchObject({ id: 'row-p1', origin: 'process', processExitBody: exitBody })
      // A replay up to the bind's high water describes a turn the rows hold.
      observerEvent(observer, 'evt-replayed', 2, 'run-wake', 'process_exit_fired', exitPayload)
      expect(stream.messages.value.filter((message) => message.origin === 'process')).toHaveLength(1)
      // Nor does a late duplicate of the same event after the bind.
      observerEvent(observer, 'evt-replayed', 2, 'run-wake', 'process_exit_fired', exitPayload)
      expect(stream.messages.value).toHaveLength(2)
    } finally {
      restore()
    }
  })

  it('draws a subagent’s process exit note as a process-exit block on the live path too', async () => {
    const { stream, observer, restore } = await bindStream({ highWater: 1 })
    try {
      observerEvent(observer, 'evt-spawn', 2, 'child-1', 'subagent_spawned', {
        agent_id: 'agent-1', agent_type: 'explore', task_id: 'task-1', task: 'watch the job', parent_run_id: 'parent-1', execution_id: 'exec-1',
      })
      observerEvent(observer, 'evt-note', 3, 'child-1', 'subagent_input_delivered', {
        agent_id: 'agent-1', execution_id: 'exec-1', text: noteText, origin: 'process', ...exitPayload,
      })
      const agent = stream.subagents.value.find((record) => record.agentId === 'agent-1')
      expect(agent?.blocks.map((block) => block.kind)).toEqual(['prompt', 'process-exit'])
      expect(agent?.blocks.find((block) => block.kind === 'process-exit')).toMatchObject({
        id: 'evt-note', body: exitBody, failed: true, exitCode: 137, exitSignal: 9,
      })
      expect(agent?.blocks.some((block) => block.kind === 'user')).toBe(false)
    } finally {
      restore()
    }
  })
})

/**
 * A language-server recommendation is a live question to the user: the
 * offer shows once, history never reopens it, and a duplicate delivery —
 * the reconnect the observer's identity check exists for — does not reset
 * what is already on screen.
 */
describe('language-server recommendations', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: '', session_id: 's1', created_at: '2026-09-29T23:00:00Z', payload },
    })
  }

  const recommendationPayload = {
    id: 'lsprec-9f1c2a7b',
    server_id: 'gopls',
    display_name: 'gopls',
    languages: ['Go'],
    trigger_extension: '.go',
    mode: 'enable',
    binary_path: '/usr/local/bin/gopls',
    version: 'v0.23.0',
  }

  it('shows the live offer, skips the replay below the binding, and ignores a duplicate', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 5, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({
        op: 'session_bound',
        session_id: 's1',
        data: { cursor: 0, high_water: 5 },
      })

      // The replay up to the binding's high water is history: no offer.
      observerEvent(observer, 'evt-replayed', 4, 'lsp_recommendation', recommendationPayload)
      expect(stream.lspRecommendation.value).toBeNull()

      // The event after the binding is the live offer.
      observerEvent(observer, 'evt-live', 6, 'lsp_recommendation', recommendationPayload)
      expect(stream.lspRecommendation.value).toMatchObject({
        id: 'lsprec-9f1c2a7b', serverId: 'gopls', mode: 'enable', triggerExtension: '.go',
      })

      // The same event id again — a reconnect — changes nothing.
      stream.lspRecommendation.value = null
      observerEvent(observer, 'evt-live', 7, 'lsp_recommendation', recommendationPayload)
      expect(stream.lspRecommendation.value).toBeNull()
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

/**
 * The subagent_* call cards: one card per call, drawn from the engine's own
 * facts and the lifecycle bindings, the same semantics the terminal settled
 * in 013. These tests hold the view model — the pure function every surface
 * of the web reads — and the binding the live event stream maintains.
 */
describe('subagent_* call cards', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  /** One live websocket run feeding run events in wire (snake_case) form. */
  function liveStream() {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const stream = useChatStream()
    const pending = stream.send('dispatch the work')
    const socket = FakeChatWebSocket.instances[0]!
    socket.open()
    const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
    let clock = 0
    const runEvent = (type: string, payload: Record<string, unknown>, at = '2026-10-07T08:00:00.000Z') => {
      clock += 1
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${clock}`, sequence: clock, type, run_id: 'run-1', session_id: 's1', created_at: at, payload },
      })
    }
    const finish = async () => {
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: 'done', data: { elapsed_ms: 10 } })
      await pending
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
    return { stream, runEvent, finish }
  }

  it('formats a task clock exactly as the terminal does', () => {
    // The branches of the engine's FormatCardDuration, one value each: under
    // 100ms there is no time worth reading, so nothing is said. A minute or
    // more reads the way every surface reads an elapsed time — the hours are
    // in the reading, never folded into minutes.
    expect(formatToolDurationMs(0)).toBe('')
    expect(formatToolDurationMs(50)).toBe('')
    expect(formatToolDurationMs(99)).toBe('')
    expect(formatToolDurationMs(4200)).toBe('4.2s')
    expect(formatToolDurationMs(59_000)).toBe('59s')
    expect(formatToolDurationMs(84_3000)).toBe('14m 03s')
    expect(formatToolDurationMs(100)).toBe('0.1s')
    expect(formatToolDurationMs(12_000)).toBe('12s')
    expect(formatToolDurationMs(60_000)).toBe('1m 00s')
    expect(formatToolDurationMs(401_000)).toBe('6m 41s')
    expect(formatToolDurationMs((8 * 3600 + 32 * 60 + 48) * 1000)).toBe('8h 32m 48s')
  })

  it('binds a background send to its dispatching call and clocks it from its own spawn', async () => {
    const { stream, runEvent, finish } = liveStream()
    runEvent('tool_call_started', {
      step_id: 'call-send-1',
      tool_name: 'subagent_send',
      summary: 'send 计划001 Go车道实施',
      tool_meta: {
        tool_name: 'subagent_send', status: 'running', invocation: 'send 计划001 Go车道实施',
        subagent_call: { verb: 'send', tasks: [{ index: 0, title: '计划001 Go车道实施', agent_type: 'general-purpose', status: 'waiting' }] },
      },
    })
    runEvent('subagent_spawned', {
      agent_id: 'subagent-6e5c042d', agent_type: 'general-purpose', task_id: 'subagent-6e5c042d',
      title: '计划001 Go车道实施', task: 'the whole dispatch prompt', execution_id: 'exec-1',
      parent_run_id: 'run-1', parent_tool_call_id: 'call-send-1', task_index: 0,
    }, '2026-10-07T08:00:02.000Z')
    runEvent('tool_call_started', {
      step_id: 'call-inner-1', tool_name: 'shell', summary: 'running gofmt',
      tool_meta: { tool_name: 'shell', status: 'running', agent_id: 'subagent-6e5c042d', invocation: 'shell gofmt -l pkg cmd' },
    }, '2026-10-07T08:00:03.000Z')
    const primaryOf = () => stream.messages.value[stream.messages.value.length - 1]
    const toolBlockOf = () => (primaryOf()?.blocks ?? []).find((b) => b.kind === 'tool' && b.step.stepId === 'call-send-1')
    expect(toolBlockOf()).toBeTruthy()
    const live = stream.subagentCallTasks.get('call-send-1')
    expect(live).toBeTruthy()

    // Before the end arrived, the row is a clock still running: the label is
    // the terminal's working-elapsed form, read at `now`.
    const running = subagentCallView((toolBlockOf() as Extract<TimelineBlock, { kind: 'tool' }>).step, live, Date.parse('2026-10-07T08:00:05.000Z'))
    expect(running.hasLiveClock).toBe(true)
    expect(running.rows[0].clock).toEqual({ kind: 'running', startedAtMs: Date.parse('2026-10-07T08:00:02.000Z'), label: '3s' })

    runEvent('subagent_ended', {
      agent_id: 'subagent-6e5c042d', agent_type: 'general-purpose', task_id: 'subagent-6e5c042d',
      status: 'ok', execution_id: 'exec-1', parent_run_id: 'run-1',
      parent_tool_call_id: 'call-send-1', task_index: 0, finished_at_ms: Date.parse('2026-10-07T08:00:12.000Z'),
    }, '2026-10-07T08:00:12.000Z')
    runEvent('tool_call_completed', {
      step_id: 'call-send-1', tool_name: 'subagent_send', summary: 'send 计划001 Go车道实施',
      duration_seconds: 0.02,
      tool_meta: {
        tool_name: 'subagent_send', status: 'completed', invocation: 'send 计划001 Go车道实施',
        subagent_call: {
          verb: 'send',
          tasks: [{ index: 0, title: '计划001 Go车道实施', agent_type: 'general-purpose', status: 'running', execution_id: 'exec-1', started_at: 1_799_223_202 }],
        },
      },
    })

    const settled = subagentCallView((toolBlockOf() as Extract<TimelineBlock, { kind: 'tool' }>).step, live, Date.parse('2026-10-07T08:00:12.000Z'))
    // The header says what the call did; a single dispatched task carries its
    // elapsed on the row, so the header names no duration of its own.
    expect(settled.headerKey).toBe('subagentCard.send.done')
    expect(settled.headerCount).toMatchObject({ count: 1, type: 'general-purpose', one: true })
    expect(settled.headerDuration).toBeUndefined()
    expect(settled.rows).toHaveLength(1)
    const row = settled.rows[0]
    expect(row.title).toBe('计划001 Go车道实施')
    // The row ends with the subagent's own final elapsed, from its spawn to
    // the finished_at_ms its end carried — not the call's 20ms.
    expect(row.clock).toEqual({ kind: 'final', label: formatToolDurationMs(10_000) })
    expect(row.agentId).toBe('subagent-6e5c042d')
    expect(row.latestTool).toBe('shell gofmt -l pkg cmd')
    // No standalone tool-use tally anywhere on the card.
    expect(row.moreToolUses).toBeUndefined()

    // The old lifecycle cards are gone: the dispatching call's card is the
    // conversation's whole account of the subagent — the timeline holds no
    // extra block for the dispatch, and nothing else of it exists.
    expect((primaryOf()?.blocks ?? []).filter((b) => b.kind === 'subagent')).toHaveLength(0)
    await finish()
  })

  // The fanout row names a subagent's call with the very words its own card
  // head draws (the terminal's fanoutToolLabel rule, owner 2026-11-27). The row
  // used to read the invocation label, which for a process call is the raw
  // argument JSON — "process {…}" beside a head saying "Started background
  // process <cmd>".
  it('names the fanout row with the tool card head, never the raw argument JSON', async () => {
    const { stream, runEvent, finish } = liveStream()
    const command = 'cd /repo/.worktrees/plan-review-420422479 && go test ./pkg/tool'
    const invocation = `process {"action":"start","command":"${command}"}`
    runEvent('tool_call_started', {
      step_id: 'call-run-1',
      tool_name: 'subagent_run',
      tool_meta: {
        tool_name: 'subagent_run', status: 'running',
        subagent_call: { verb: 'run', tasks: [{ index: 0, title: 'Plan review', agent_type: 'general-purpose', status: 'waiting' }] },
      },
    })
    runEvent('subagent_spawned', {
      agent_id: 'subagent-label', agent_type: 'general-purpose', task_id: 'subagent-label',
      title: 'Plan review', task: 'review the plan', execution_id: 'exec-1',
      parent_run_id: 'run-1', parent_tool_call_id: 'call-run-1', task_index: 0,
    }, '2026-10-07T08:00:02.000Z')
    const task = () => stream.subagentCallTasks.get('call-run-1')?.get(0)

    runEvent('tool_call_started', {
      step_id: 'proc-1', tool_name: 'process',
      card_facts: { v: 1, tool: 'process', status: 'running', action: 'Starting background process', target: command },
      input: { action: 'start', command },
      tool_meta: { tool_name: 'process', status: 'running', agent_id: 'subagent-label', invocation },
    }, '2026-10-07T08:00:03.000Z')
    expect(task()?.latestTool).toBe(`Starting background process ${command}`)
    expect(task()?.latestTool).not.toContain('{')
    expect(task()?.toolCount).toBe(1)

    // The completion refines the same row to the settled head, duration and
    // all — the words the call's own card draws from the same facts.
    const completedPayload = {
      step_id: 'proc-1', tool_name: 'process', duration_seconds: 6,
      card_facts: { v: 1, tool: 'process', status: 'completed', action: 'Started background process', target: command, duration_ms: 6000 },
      tool_meta: { tool_name: 'process', status: 'completed', agent_id: 'subagent-label', invocation },
    }
    runEvent('tool_call_completed', completedPayload, '2026-10-07T08:00:09.000Z')
    expect(task()?.latestTool).toBe(`Started background process ${command} 6.0s`)
    expect(task()?.toolCount).toBe(1)
    // The invariant itself: the row is the head of the card the same payload
    // builds, word for word — one wording source, never two.
    const cardStep = toolStepFromPayload(toCamelCase(completedPayload) as Record<string, unknown>, true, 'proc-1')
    expect(task()?.latestTool).toBe(headerLine(factsHeaderParts(cardStep.cardFacts)!, 'en'))
    await finish()
  })

  // The row speaks the reader's language exactly as the head does: the action
  // is worded, the command never translated.
  it('words the fanout row in the reader’s language, as the card head does', async () => {
    setLocale('zh')
    try {
      const { stream, runEvent, finish } = liveStream()
      const command = 'sleep 6; echo review-ok'
      runEvent('tool_call_started', {
        step_id: 'call-run-1', tool_name: 'subagent_run',
        tool_meta: {
          tool_name: 'subagent_run', status: 'running',
          subagent_call: { verb: 'run', tasks: [{ index: 0, title: 'Plan review', agent_type: 'general-purpose', status: 'waiting' }] },
        },
      })
      runEvent('subagent_spawned', {
        agent_id: 'subagent-zh', agent_type: 'general-purpose', task_id: 'subagent-zh',
        title: 'Plan review', task: 'review the plan', execution_id: 'exec-1',
        parent_run_id: 'run-1', parent_tool_call_id: 'call-run-1', task_index: 0,
      }, '2026-10-07T08:00:02.000Z')
      runEvent('tool_call_started', {
        step_id: 'proc-1', tool_name: 'process',
        card_facts: { v: 1, tool: 'process', status: 'running', action: 'Starting background process', target: command },
        input: { action: 'start', command },
        tool_meta: { tool_name: 'process', status: 'running', agent_id: 'subagent-zh', invocation: `process {"action":"start","command":"${command}"}` },
      }, '2026-10-07T08:00:03.000Z')
      expect(stream.subagentCallTasks.get('call-run-1')?.get(0)?.latestTool).toBe(`正在后台启动 ${command}`)
      await finish()
    } finally {
      setLocale('en')
    }
  })

  it('draws each query card as the snapshot its call took', () => {
    const stepOf = (call: SubagentCall, status = 'completed'): SubagentToolStep => ({
      stepId: `call-${call.verb}`, toolName: `subagent_${call.verb}`,  status, subagentCall: call,
    })

    // A status that found its task running, its call already done.
    const statusView = subagentCallView({
      ...stepOf({
        verb: 'status',
        tasks: [{ index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'running', executionId: 'exec-1', startedAt: 1_799_223_000 }],
      }),
      durationSeconds: 0.02,
    }, undefined, (1_799_223_000 + 192) * 1000)
    expect(statusView.headerKey).toBe('subagentCard.status.done')
    expect(statusView.headerCount).toMatchObject({ count: 1, type: 'general-purpose' })
    expect(statusView.headerDuration).toBe('')
    expect(statusView.rows[0]).toMatchObject({ status: 'running', clock: { kind: 'running', startedAtMs: 1_799_223_000_000, label: '3m 12s' } })

    // A wait that timed out says so, and does not claim the agent ended.
    const waitView = subagentCallView(stepOf({
      verb: 'wait',
      tasks: [{ index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'running', timedOut: true, executionId: 'exec-1', startedAt: 1_799_223_000 }],
    }, 'completed'), undefined, 1_799_223_300_000)
    expect(waitView.headerKey).toBe('subagentCard.wait.done')
    expect(waitView.rows[0].timedOut).toBe(true)
    expect(waitView.rows[0].stopRequested).toBe(false)

    // A close that asked a still-running agent to stop.
    const closeView = subagentCallView(stepOf({
      verb: 'close',
      tasks: [{ index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'running', stopRequested: true, executionId: 'exec-1', startedAt: 1_799_223_000 }],
    }))
    expect(closeView.headerKey).toBe('subagentCard.close.done')
    expect(closeView.rows[0].stopRequested).toBe(true)

    // A continue is its own card, timed from this continuation.
    const continueView = subagentCallView(stepOf({
      verb: 'continue',
      tasks: [{ index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'done', executionId: 'exec-2', startedAt: 1_799_223_010, finishedAt: 1_799_223_170 }],
    }))
    expect(continueView.headerKey).toBe('subagentCard.continue.done')
    expect(continueView.rows[0].clock).toEqual({ kind: 'final', label: formatToolDurationMs(160_000) })

    // An empty list is a card that says it listed nothing and shows the
    // shared empty line.
    const emptyListView = subagentCallView(stepOf({ verb: 'list', tasks: [] }))
    expect(emptyListView.headerKey).toBe('subagentCard.list.done')
    expect(emptyListView.headerCount).toMatchObject({ count: 0 })
    expect(emptyListView.rows).toHaveLength(0)
    expect(emptyListView.empty).toBe(true)

    // A list with records names each, with its type as the row's phrase.
    const listView = subagentCallView(stepOf({
      verb: 'list',
      tasks: [
        { index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'done', executionId: 'exec-1', startedAt: 1_799_223_000, finishedAt: 1_799_224_000 },
        { index: 1, key: 'subagent-8c5c', title: '计划002 Web车道实施', agentType: 'general-purpose', status: 'running', executionId: 'exec-2', startedAt: 1_799_223_100 },
      ],
    }))
    expect(listView.rows.map((r) => [r.listType, r.status])).toEqual([
      ['general-purpose', 'done'],
      ['general-purpose', 'running'],
    ])
  })

  it('counts every outcome of a settled fanout, a skipped task included', () => {
    const view = subagentCallView({
      stepId: 'call-fanout-1', toolName: 'subagent_fanout',  status: 'completed',
      durationSeconds: 401,
      subagentCall: {
        verb: 'run',
        tasks: [
          { index: 0, title: '任务16 migrate 导入', agentType: 'general-purpose', status: 'done', executionId: 'e1', startedAt: 1_799_223_000, finishedAt: 1_799_223_401 },
          { index: 1, title: '任务17 扩展目录', agentType: 'general-purpose', status: 'skipped', error: 'skipped: empty prompt' },
        ],
      },
    })
    expect(view.headerKey).toBe('subagentCard.run.done')
    expect(view.headerCount).toMatchObject({ count: 2, type: 'general-purpose', one: false })
    // A multi-task batch carries the wall clock on its header.
    expect(view.headerDuration).toBe('6m 41s')
    expect(view.breakdown).toEqual({ done: 1, failed: 0, cancelled: 0, interrupted: 0, skipped: 1 })
    expect(view.rows[1]).toMatchObject({ status: 'skipped', error: 'skipped: empty prompt' })
    // The skipped row never started, so it carries no clock.
    expect(view.rows[1].clock).toBeUndefined()
  })

  it('counts an interrupted task as its own outcome', () => {
    const view = subagentCallView({
      stepId: 'call-fanout-2', toolName: 'subagent_fanout',  status: 'completed',
      durationSeconds: 300,
      subagentCall: {
        verb: 'run',
        tasks: [
          { index: 0, title: '任务18 灰度脚本', agentType: 'general-purpose', status: 'done', executionId: 'e1', startedAt: 1_799_223_000, finishedAt: 1_799_223_200 },
          { index: 1, title: '任务19 结果核对', agentType: 'general-purpose', status: 'interrupted', error: 'approval continuation was interrupted after execution began', executionId: 'e2', startedAt: 1_799_223_000, finishedAt: 1_799_223_300 },
        ],
      },
    })
    expect(view.breakdown).toEqual({ done: 1, failed: 0, cancelled: 0, interrupted: 1, skipped: 0 })
    // A stop is not a failure: its row marks that it stopped, and the reason
    // is said once, in the agent's own view.
    expect(view.rows[1]).toMatchObject({ status: 'interrupted' })
    expect(view.rows[1].error).toBeUndefined()
  })

  it('keeps an interrupted row settled when a late bind arrives', async () => {
    const { stream, runEvent, finish } = liveStream()
    runEvent('tool_call_started', {
      step_id: 'call-send-2',
      tool_name: 'subagent_send',
      summary: 'send 结果核对',
      tool_meta: {
        tool_name: 'subagent_send', status: 'running', invocation: 'send 结果核对',
        subagent_call: { verb: 'send', tasks: [{ index: 0, title: '结果核对', agent_type: 'general-purpose', status: 'waiting' }] },
      },
    })
    const spawnPayload = {
      agent_id: 'subagent-late', agent_type: 'general-purpose', task_id: 'subagent-late',
      title: '结果核对', execution_id: 'exec-late',
      parent_run_id: 'run-1', parent_tool_call_id: 'call-send-2', task_index: 0,
    }
    runEvent('subagent_spawned', spawnPayload, '2026-10-07T08:00:02.000Z')
    runEvent('subagent_ended', {
      agent_id: 'subagent-late', agent_type: 'general-purpose', task_id: 'subagent-late',
      status: 'interrupted', error: 'approval continuation was interrupted after execution began',
      execution_id: 'exec-late', parent_run_id: 'run-1',
      parent_tool_call_id: 'call-send-2', task_index: 0, finished_at_ms: Date.parse('2026-10-07T08:00:12.000Z'),
    }, '2026-10-07T08:00:12.000Z')
    // The spawn is re-delivered after the end — a replayed transcript hands a
    // run its rows after its subagent events — so the bind lands on a task
    // that already ended.
    runEvent('subagent_spawned', spawnPayload, '2026-10-07T08:00:02.000Z')
    const primaryOf = () => stream.messages.value[stream.messages.value.length - 1]
    const toolBlockOf = () => (primaryOf()?.blocks ?? []).find((b) => b.kind === 'tool' && b.step.stepId === 'call-send-2')
    const live = stream.subagentCallTasks.get('call-send-2')
    const view = subagentCallView((toolBlockOf() as Extract<TimelineBlock, { kind: 'tool' }>).step, live, Date.parse('2026-10-07T08:00:12.000Z'))
    expect(view.rows[0]).toMatchObject({ status: 'interrupted' })
    await finish()
  })

  it('says why a dispatched subagent failed once, on its row', () => {
    const raw = 'tool subagent_run: error, status code: 429, status: 429 Too Many Requests, message: {"error":{}}'
    const described = 'The usage limit has been reached (HTTP 429 Too Many Requests)'
    const view = subagentCallView({
      stepId: 'call-run-137', toolName: 'subagent_run',  status: 'failed', error: raw,
      subagentCall: {
        verb: 'run',
        tasks: [
          { index: 0, title: '执行计划 137 shell 正文', agentType: 'general-purpose', status: 'failed', error: described, executionId: 'e1', startedAt: 1_799_223_000, finishedAt: 1_799_223_754 },
        ],
      },
    })
    // The header still says the call failed.
    expect(view.headerKey).toBe('subagentCard.run.failed')
    // The row says why; the call's raw text is the same failure again.
    expect(view.callError).toBeUndefined()
    expect(view.rows[0]).toMatchObject({ status: 'failed', error: described })

    // With no reason on any row, the call's own failure is the only account.
    const bare = subagentCallView({
      stepId: 'call-run-x', toolName: 'subagent_run',  status: 'failed', error: 'unknown tool "subagent_run"',
      subagentCall: { verb: 'run', tasks: [{ index: 0, title: 'x', agentType: 'general-purpose', status: 'waiting' }] },
    })
    expect(bare.headerKey).toBe('subagentCard.run.failed')
    expect(bare.callError).toBe('unknown tool "subagent_run"')
  })

  it('opens one card for a plan review and binds its reviewer without a dispatch call', async () => {
    const { stream, runEvent, finish } = liveStream()
    const before = stream.messages.value.length
    // Written before reviewer labels were dropped: the label it still carries
    // must not name the reviewer, provider/model does, as in the terminal.
    runEvent('plan_review_started', { action_id: 'act-1', review_id: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash', label: 'GLM' })
    runEvent('subagent_spawned', {
      agent_id: 'plan-review-rev-1', agent_type: 'plan-reviewer', task_id: 'plan-review-rev-1',
      title: 'Plan review', task: 'review the plan', execution_id: 'rev-1',
      parent_run_id: 'run-1', parent_tool_call_id: 'rev-1', task_index: 0,
    })
    runEvent('subagent_ended', {
      agent_id: 'plan-review-rev-1', agent_type: 'plan-reviewer', task_id: 'plan-review-rev-1',
      status: 'ok', execution_id: 'rev-1', parent_tool_call_id: 'rev-1', task_index: 0, finished_at_ms: Date.parse('2026-10-07T08:00:05.000Z'),
    })
    runEvent('plan_reviewed', { action_id: 'act-1', review_id: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash', outcome: 'done', text: 'approved' })

    // One block of its own in the host timeline — no new message, no raw id.
    expect(stream.messages.value).toHaveLength(before)
    const host = stream.messages.value[stream.messages.value.length - 1]
    const blocks = (host?.blocks ?? []).filter((b) => b.kind === 'subagent')
    expect(blocks).toHaveLength(1)
    const block = blocks[0] as Extract<TimelineBlock, { kind: 'subagent' }>
    const live = stream.subagentCallTasks.get(block.stepId)
    expect(live).toBeTruthy()
    const view = subagentCallView(block.step, live, Date.parse('2026-10-07T08:00:06.000Z'))
    expect(view.headerKey).toBe('subagentCard.review.done')
    expect(view.rows[0]).toMatchObject({ title: 'Plan review', agentId: 'plan-review-rev-1' })
    await finish()
  })

  it('exit gate records follow the terminal through a delivered review', async () => {
    const { stream, runEvent, finish } = liveStream()
    runEvent('assistant_delta', { text: 'here is the plan' })
    runEvent('tool_call_started', {
      toolName: 'exit_plan_mode', stepId: 'call-a',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'running', action: 'Running', target: 'exit_plan_mode' },
      toolMeta: { tool_name: 'exit_plan_mode', status: 'running' },
    })
    runEvent('approval_requested', { actionId: 'act-a', actionKind: 'exit_plan_mode', toolStepId: 'call-a' })
    runEvent('approval_resolved', {
      actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'review_requested', toolStepId: 'call-a',
      confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan',
    })
    runEvent('plan_review_started', { actionId: 'act-a', reviewId: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash' })
    runEvent('plan_reviewed', { actionId: 'act-a', reviewId: 'rev-1', outcome: 'done', text: 'tighten step 2' })
    // The delivery closes the first gate with no line of its own — the
    // planner is revising, which is the next answer's business.
    runEvent('approval_resolved', {
      actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'denied', toolStepId: 'call-a',
      reason: 'plan-review:delivered',
    })
    runEvent('assistant_delta', { text: 'revised plan' })
    runEvent('tool_call_started', {
      toolName: 'exit_plan_mode', stepId: 'call-b',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'running', action: 'Running', target: 'exit_plan_mode' },
      toolMeta: { tool_name: 'exit_plan_mode', status: 'running' },
    })
    runEvent('approval_requested', { actionId: 'act-b', actionKind: 'exit_plan_mode', toolStepId: 'call-b' })
    runEvent('approval_resolved', {
      actionId: 'act-b', actionKind: 'exit_plan_mode', decision: 'approved', toolStepId: 'call-b',
      confirmation: '✔ You approved forebrain to exit plan mode',
    })
    runEvent('tool_call_completed', {
      toolName: 'exit_plan_mode', stepId: 'call-b',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'completed', action: 'Kept the plan' },
      toolMeta: { tool_name: 'exit_plan_mode', status: 'completed' },
    })

    const host = stream.messages.value[stream.messages.value.length - 1]
    expect(host?.blocks?.map((block) => block.kind))
      .toEqual(['assistant', 'approval', 'subagent', 'gate', 'assistant', 'approval', 'gate', 'tool'])
    // The line that asked for the review survives the delivery, exactly as
    // the terminal keeps it; the review card sits right after it.
    expect(host?.blocks?.[1]).toMatchObject({ kind: 'approval', confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' })
    expect(host?.blocks?.[2]).toMatchObject({ kind: 'subagent', id: 'plan-review:rev-1' })
    await finish()
  })

  it('a reloaded delivered review reads like the live one', async () => {
    const assistantParts = (text: string, callId: string) => JSON.stringify([
      { type: 'text', text },
      { type: 'tool_calls', tool_calls: [{ id: callId, type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])
    const gateRow = (callId: string, cardFacts: Record<string, unknown>) => ({
      id: `t-${callId}`, rowId: callId === 'call-a' ? 4 : 6, role: 'tool', content: '{}', toolStepId: callId,
      cardFacts: { v: 1, tool: 'exit_plan_mode', ...cardFacts },
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'dispatch the work' },
      { id: 'a1', rowId: 3, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts('here is the plan', 'call-a') },
      gateRow('call-a', { status: 'denied', reason: 'plan_review_delivered' }),
      { id: 'a2', rowId: 5, role: 'assistant', content: 'revised plan', runId: 'run-1', partsJson: assistantParts('revised plan', 'call-b') },
      gateRow('call-b', { status: 'completed', action: 'Kept the plan' }),
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 7, highWater: 7, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-2', sequence: 2, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', toolStepId: 'call-a' } },
        { id: 'evt-3', sequence: 3, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'review_requested', toolStepId: 'call-a', confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' } },
        { id: 'evt-4', sequence: 4, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_review_started', payload: { actionId: 'act-a', reviewId: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash' } },
        { id: 'evt-5', sequence: 5, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_reviewed', payload: { actionId: 'act-a', reviewId: 'rev-1', outcome: 'done', text: 'tighten step 2' } },
        { id: 'evt-6', sequence: 6, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'denied', toolStepId: 'call-a', reason: 'plan-review:delivered' } },
        { id: 'evt-8', sequence: 8, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-b', actionKind: 'exit_plan_mode', toolStepId: 'call-b' } },
        { id: 'evt-9', sequence: 9, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-b', actionKind: 'exit_plan_mode', decision: 'approved', toolStepId: 'call-b', confirmation: '✔ You approved forebrain to exit plan mode' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')

      const turn = stream.messages.value[1]
      expect(turn?.blocks?.map((block) => block.kind))
        .toEqual(['assistant', 'approval', 'subagent', 'gate', 'assistant', 'approval', 'gate', 'tool'])
      expect(turn?.blocks?.[1]).toMatchObject({ kind: 'approval', confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' })
      expect(turn?.blocks?.[2]).toMatchObject({ kind: 'subagent', id: 'plan-review:rev-1' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('two decisions on one gate are two lines, the review between them', async () => {
    const { stream, runEvent, finish } = liveStream()
    runEvent('assistant_delta', { text: 'here is the plan' })
    runEvent('tool_call_started', {
      toolName: 'exit_plan_mode', stepId: 'call-exit', summary: 'running exit_plan_mode',
      toolMeta: { tool_name: 'exit_plan_mode', status: 'running' },
    })
    runEvent('approval_requested', { actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit' })
    runEvent('approval_resolved', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'review_requested', toolStepId: 'call-exit',
      confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan',
    })
    runEvent('plan_review_started', { actionId: 'act-1', reviewId: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash' })
    runEvent('plan_reviewed', { actionId: 'act-1', reviewId: 'rev-1', outcome: 'failed', error: 'no plan to review' })
    // The review failed, so the user decided the gate themselves — a second
    // line on the same gate, after the review that came between.
    runEvent('approval_resolved', {
      actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'approved', toolStepId: 'call-exit',
      confirmation: '✔ You approved forebrain to exit plan mode',
    })
    runEvent('tool_call_completed', {
      toolName: 'exit_plan_mode', stepId: 'call-exit',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'completed', action: 'Kept the plan' },
      toolMeta: { tool_name: 'exit_plan_mode', status: 'completed' },
    })

    const host = stream.messages.value[stream.messages.value.length - 1]
    expect(host?.blocks?.map((block) => block.kind)).toEqual(['assistant', 'approval', 'subagent', 'approval', 'gate', 'tool'])
    const approvals = host?.blocks?.filter((block) => block.kind === 'approval')
    expect(approvals?.[0]).toMatchObject({ confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' })
    expect(approvals?.[1]).toMatchObject({ confirmation: '✔ You approved forebrain to exit plan mode' })
    await finish()
  })

  it('a reloaded review that failed reads like the live one', async () => {
    const assistantParts = JSON.stringify([
      { type: 'text', text: 'here is the plan' },
      { type: 'tool_calls', tool_calls: [{ id: 'call-exit', type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'dispatch the work' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts },
      {
        id: 't1', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-exit',
        toolMetaJson: JSON.stringify({ tool_name: 'exit_plan_mode', status: 'completed' }),
        cardFacts: { v: 1, tool: 'exit_plan_mode', status: 'completed', action: 'Kept the plan' },
      },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 7, highWater: 7, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-2', sequence: 2, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', toolStepId: 'call-exit' } },
        { id: 'evt-3', sequence: 3, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'review_requested', toolStepId: 'call-exit', confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' } },
        { id: 'evt-4', sequence: 4, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_review_started', payload: { actionId: 'act-1', reviewId: 'rev-1', provider: 'zhipuai', model: 'glm-5.3-flash' } },
        { id: 'evt-5', sequence: 5, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_reviewed', payload: { actionId: 'act-1', reviewId: 'rev-1', outcome: 'failed', error: 'no plan to review' } },
        { id: 'evt-6', sequence: 6, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-1', actionKind: 'exit_plan_mode', decision: 'approved', toolStepId: 'call-exit', confirmation: '✔ You approved forebrain to exit plan mode' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')

      const turn = stream.messages.value[1]
      expect(turn?.blocks?.map((block) => block.kind)).toEqual(['assistant', 'approval', 'subagent', 'approval', 'gate', 'tool'])
      const approvals = turn?.blocks?.filter((block) => block.kind === 'approval')
      expect(approvals?.[0]).toMatchObject({ confirmation: '✔ You asked zhipuai/glm-5.3-flash to review the plan' })
      expect(approvals?.[1]).toMatchObject({ confirmation: '✔ You approved forebrain to exit plan mode' })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // A gate the web decided (rather than the TUI) writes no confirmation line
  // for its own review-requested resolution, and its resolve events carry no
  // tool_step_id of their own — gateway only ever names the gated call on
  // the approval_requested event. So a reload's placement of the review card
  // relative to the revised answer and the second gate depends entirely on
  // approval_requested carrying tool_step_id; this is the regression guard
  // for that.
  it('a gate the web decided reloads like the live one once its request names the call', async () => {
    const visible = (blocks: TimelineBlock[] | undefined) =>
      (blocks ?? [])
        .filter((b) => b.kind !== 'gate')
        .map((b) => (b.kind === 'subagent' ? `subagent:${b.id}` : b.kind))

    const { stream, runEvent, finish } = liveStream()
    runEvent('assistant_delta', { text: 'here is the plan' })
    runEvent('tool_call_started', {
      tool_name: 'exit_plan_mode', step_id: 'call-a',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'running', action: 'Running', target: 'exit_plan_mode' },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'running' },
    })
    runEvent('tool_call_completed', {
      tool_name: 'exit_plan_mode', step_id: 'tool:exit_plan_mode', action_id: 'act-a', action_kind: 'exit_plan_mode',
      output: { requires_action: true },
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'awaiting approval', action: 'Awaiting approval', target: 'exit_plan_mode' },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'awaiting approval' },
    })
    runEvent('approval_requested', { action_id: 'act-a', action_kind: 'exit_plan_mode', tool_step_id: 'call-a' })
    runEvent('plan_review_started', { action_id: 'act-a', review_id: 'rev-1', provider: 'zhipuai', model: 'glm-5.3' })
    runEvent('plan_reviewed', { action_id: 'act-a', review_id: 'rev-1', outcome: 'done', text: 'tighten' })
    runEvent('approval_resolved', { action_id: 'act-a', action_kind: 'exit_plan_mode', decision: 'denied', reason: 'plan-review:delivered' })
    runEvent('assistant_delta', { text: 'revised plan' })
    runEvent('tool_call_started', {
      tool_name: 'exit_plan_mode', step_id: 'call-b',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'running', action: 'Running', target: 'exit_plan_mode' },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'running' },
    })
    runEvent('approval_requested', { action_id: 'act-b', action_kind: 'exit_plan_mode', tool_step_id: 'call-b' })
    runEvent('approval_resolved', { action_id: 'act-b', action_kind: 'exit_plan_mode', decision: 'approved' })
    runEvent('tool_call_completed', {
      tool_name: 'exit_plan_mode', step_id: 'call-b',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'completed', action: 'Kept the plan' },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'completed' },
    })

    const live = stream.messages.value[stream.messages.value.length - 1]
    expect(visible(live?.blocks)).toEqual(['assistant', 'subagent:plan-review:rev-1', 'assistant', 'tool'])
    await finish()

    const assistantParts = (text: string, callId: string) => JSON.stringify([
      { type: 'text', text },
      { type: 'tool_calls', tool_calls: [{ id: callId, type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])
    const gateRow = (callId: string, cardFacts: Record<string, unknown>) => ({
      id: `t-${callId}`, rowId: callId === 'call-a' ? 4 : 6, role: 'tool', content: '{}', toolStepId: callId,
      cardFacts: { v: 1, tool: 'exit_plan_mode', ...cardFacts },
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'dispatch the work' },
      { id: 'a1', rowId: 3, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts('here is the plan', 'call-a') },
      gateRow('call-a', { status: 'denied', reason: 'plan_review_delivered' }),
      { id: 'a2', rowId: 5, role: 'assistant', content: 'revised plan', runId: 'run-1', partsJson: assistantParts('revised plan', 'call-b') },
      gateRow('call-b', { status: 'completed', action: 'Kept the plan' }),
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 7, highWater: 7, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-2', sequence: 2, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', toolStepId: 'call-a' } },
        { id: 'evt-3', sequence: 3, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_review_started', payload: { actionId: 'act-a', reviewId: 'rev-1', provider: 'zhipuai', model: 'glm-5.3' } },
        { id: 'evt-4', sequence: 4, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'plan_reviewed', payload: { actionId: 'act-a', reviewId: 'rev-1', outcome: 'done', text: 'tighten' } },
        { id: 'evt-5', sequence: 5, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'denied', reason: 'plan-review:delivered' } },
        { id: 'evt-6', sequence: 6, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-b', actionKind: 'exit_plan_mode', toolStepId: 'call-b' } },
        { id: 'evt-7', sequence: 7, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved', payload: { actionId: 'act-b', actionKind: 'exit_plan_mode', decision: 'approved' } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const reload = useChatStream()
      reload.sessionId.value = 's1'
      await reload.loadMessages('s1')

      const reloaded = reload.messages.value[1]
      expect(visible(reloaded?.blocks)).toEqual(['assistant', 'subagent:plan-review:rev-1', 'assistant', 'tool'])
      expect(visible(reloaded?.blocks)).toEqual(visible(live?.blocks))
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // Contract test for plan 012: the runtime now emits a settled "denied" step
  // where it injects a refused call's denial result (pkg/run/orchestration_llm.go),
  // instead of leaving the gate live with no completion event. This test only
  // pins the web's reading of that event shape — the fix itself lives in the
  // runtime, not here.
  it('a refused gate draws its settled card live where the reload draws it', async () => {
    const { stream, runEvent, finish } = liveStream()
    runEvent('assistant_delta', { text: 'here is the plan' })
    runEvent('tool_call_started', {
      tool_name: 'exit_plan_mode', step_id: 'call-a',
      card_facts: { v: 1, tool: 'exit_plan_mode', status: 'running', action: 'Running', target: 'exit_plan_mode' },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'running', invocation: 'exit_plan_mode' },
    })
    runEvent('approval_requested', { action_id: 'act-a', action_kind: 'exit_plan_mode', tool_step_id: 'call-a' })
    runEvent('approval_resolved', {
      action_id: 'act-a', action_kind: 'exit_plan_mode', decision: 'denied', reason: 'split milestones',
      tool_step_id: 'call-a', confirmation: '✗ You did not approve forebrain to exit plan mode',
    })
    // The runtime's own account of the refusal (plan 012): a completed step,
    // status denied, whose facts carry the user's own words.
    runEvent('tool_call_completed', {
      tool_name: 'exit_plan_mode', step_id: 'call-a',
      card_facts: {
        v: 1, tool: 'exit_plan_mode', status: 'denied', action: 'Kept planning',
        deny_feedback: 'split milestones',
      },
      tool_meta: { tool_name: 'exit_plan_mode', status: 'denied', invocation: 'exit_plan_mode', deny_feedback: 'split milestones' },
    })
    runEvent('assistant_delta', { text: 'ok, splitting' })

    const live = stream.messages.value[stream.messages.value.length - 1]
    await finish()

    const assistantParts = (text: string, callId: string) => JSON.stringify([
      { type: 'text', text },
      { type: 'tool_calls', tool_calls: [{ id: callId, type: 'function', function: { name: 'exit_plan_mode', arguments: '{}' } }] },
    ])
    const refusedFacts = {
      v: 1, tool: 'exit_plan_mode', status: 'denied', action: 'Kept planning', denyFeedback: 'split milestones',
    }
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'u1', rowId: 1, role: 'user', content: 'dispatch the work' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'here is the plan', runId: 'run-1', partsJson: assistantParts('here is the plan', 'call-a') },
      {
        id: 't-call-a', rowId: 3, role: 'tool', content: '{}', toolStepId: 'call-a',
        toolMetaJson: JSON.stringify({ tool_name: 'exit_plan_mode', status: 'denied', invocation: 'exit_plan_mode', deny_feedback: 'split milestones' }),
        cardFacts: refusedFacts,
      },
      { id: 'a2', rowId: 4, role: 'assistant', content: 'ok, splitting', runId: 'run-1' },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 4, highWater: 4, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'evt-2', sequence: 2, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_requested', payload: { actionId: 'act-a', actionKind: 'exit_plan_mode', toolStepId: 'call-a' } },
        {
          id: 'evt-3', sequence: 3, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'approval_resolved',
          payload: {
            actionId: 'act-a', actionKind: 'exit_plan_mode', decision: 'denied', reason: 'split milestones',
            toolStepId: 'call-a', confirmation: '✗ You did not approve forebrain to exit plan mode',
          },
        },
        // The runtime's denied step reaches the log too, camelCase as every
        // other event does. The reload skips it: the transcript's own tool
        // row already carries the card (transcriptBackedEventTypes).
        {
          id: 'evt-4', sequence: 4, schemaVersion: 1, runId: 'run-1', sessionId: 's1', type: 'tool_call_completed',
          payload: {
            toolName: 'exit_plan_mode', stepId: 'call-a',
            cardFacts: refusedFacts,
            toolMeta: { toolName: 'exit_plan_mode', status: 'denied', invocation: 'exit_plan_mode', deny_feedback: 'split milestones' },
          },
        },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const reload = useChatStream()
      reload.sessionId.value = 's1'
      await reload.loadMessages('s1')

      const reloaded = reload.messages.value[1]
      const wantKinds = ['assistant', 'approval', 'gate', 'tool', 'assistant']
      expect(live?.blocks?.map((block) => block.kind)).toEqual(wantKinds)
      expect(reloaded?.blocks?.map((block) => block.kind)).toEqual(wantKinds)

      const pick = (step: SubagentToolStep) => ({
        stepId: step.stepId, status: step.status, toolName: step.toolName, cardFacts: step.cardFacts,
      })
      const liveTool = live?.blocks?.find((block) => block.kind === 'tool')
      const reloadedTool = reloaded?.blocks?.find((block) => block.kind === 'tool')
      if (liveTool?.kind !== 'tool' || reloadedTool?.kind !== 'tool') {
        throw new Error('expected a tool block on both sides')
      }
      const want = {
        stepId: 'call-a', status: 'denied', toolName: 'exit_plan_mode',
        cardFacts: refusedFacts,
      }
      expect(pick(liveTool.step)).toEqual(want)
      expect(pick(reloadedTool.step)).toEqual(want)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('keeps a nested dispatch inside the subagent that made it', async () => {
    const { stream, runEvent, finish } = liveStream()
    // The child, dispatched by the primary agent with no call of its own.
    runEvent('subagent_spawned', {
      agent_id: 'subagent-child', agent_type: 'general-purpose', task_id: 'subagent-child',
      title: '审计计划引用', task: 'audit the plan', execution_id: 'exec-child',
      parent_run_id: 'run-1', parent_tool_call_id: '', task_index: 0,
    })
    // The child dispatches a grandchild through subagent_send.
    runEvent('tool_call_started', {
      step_id: 'call-nested-1', tool_name: 'subagent_send', summary: 'send 查找所有调用点',
      tool_meta: {
        tool_name: 'subagent_send', status: 'running', agent_id: 'subagent-child', invocation: 'send 查找所有调用点',
        subagent_call: { verb: 'send', tasks: [{ index: 0, title: '查找所有调用点', agent_type: 'explore', status: 'waiting' }] },
      },
    })
    runEvent('subagent_spawned', {
      agent_id: 'subagent-grand', agent_type: 'explore', task_id: 'subagent-grand',
      title: '查找所有调用点', task: 'find the callers', execution_id: 'exec-grand',
      parent_run_id: 'exec-child', parent_tool_call_id: 'call-nested-1', task_index: 0,
    })
    runEvent('subagent_ended', {
      agent_id: 'subagent-grand', agent_type: 'explore', task_id: 'subagent-grand',
      status: 'ok', execution_id: 'exec-grand', parent_run_id: 'exec-child',
      parent_tool_call_id: 'call-nested-1', task_index: 0, finished_at_ms: Date.parse('2026-10-07T08:00:09.000Z'),
    })
    runEvent('tool_call_completed', {
      step_id: 'call-nested-1', tool_name: 'subagent_send', summary: 'send 查找所有调用点',
      tool_meta: {
        tool_name: 'subagent_send', status: 'completed', agent_id: 'subagent-child', invocation: 'send 查找所有调用点',
        subagent_call: { verb: 'send', tasks: [{ index: 0, title: '查找所有调用点', agent_type: 'explore', status: 'done' }] },
      },
    })

    const messageCount = stream.messages.value.length
    // The primary timeline gained only the child's own card; the grandchild's
    // dispatch lives in the child's transcript.
    const primary = stream.messages.value[messageCount - 1]
    expect((primary?.blocks ?? []).some((b) => (
      (b.kind === 'tool' && b.step.stepId === 'call-nested-1') ||
      (b.kind === 'subagent' && b.stepId === 'subagent-exec:exec-grand')
    ))).toBe(false)
    const child = stream.subagents.value.find((entry) => entry.agentId === 'subagent-child')
    const nested = (child?.blocks ?? []).find((b) => b.kind === 'tool' && b.step.stepId === 'call-nested-1')
    expect(nested).toBeTruthy()
    const live = stream.subagentCallTasks.get('call-nested-1')
    expect(live?.get(0)).toMatchObject({ agentId: 'subagent-grand', status: 'done' })
    // And a lifecycle whose parent run is the child lands there too, never
    // as an empty new message in the main conversation.
    runEvent('subagent_spawned', {
      agent_id: 'subagent-grand2', agent_type: 'explore', task_id: 'subagent-grand2',
      title: '第二轮查找', task: 'find more', execution_id: 'exec-grand2',
      parent_run_id: 'exec-child', parent_tool_call_id: '', task_index: 0,
    })
    expect(stream.messages.value).toHaveLength(messageCount)
    const childAfter = stream.subagents.value.find((entry) => entry.agentId === 'subagent-child')
    expect((childAfter?.blocks ?? []).some((b) => b.kind === 'subagent' && b.id === 'subagent-exec:exec-grand2')).toBe(true)
    await finish()
  })

  it('settles the query rows that reported an execution when its end replays after them', async () => {
    const record = (status: string) => ({
      agent_id: 'subagent-6e5c', agent_kind: 'typed', agent_type: 'general-purpose',
      task_id: 'subagent-6e5c', title: '计划001 Go车道实施', status,
      started_at: 1_700_000_000, execution_id: 'exec-1', run_id: 'exec-1',
    })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([
      { id: 'user-1', role: 'user', content: 'check it', runId: 'run-1' },
      {
        id: 'assistant-1', role: 'assistant', content: '', runId: 'run-1',
        partsJson: JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id: 'call-status-1', type: 'function', function: { name: 'subagent_status', arguments: JSON.stringify({ agent_id: 'subagent-6e5c' }) } }] }]),
      },
      {
        id: 'tool-1', role: 'tool', content: JSON.stringify(record('running')), toolStepId: 'call-status-1', runId: 'run-1',
        partsJson: JSON.stringify([{ tool_call_id: 'call-status-1', type: 'tool_result_meta' }]),
        subagentCall: { verb: 'status', tasks: [{ index: 0, key: 'subagent-6e5c', title: '计划001 Go车道实施', agentType: 'general-purpose', status: 'running', executionId: 'exec-1', startedAt: 1_700_000_000 }] },
      },
    ] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 3, highWater: 3, hasMore: false, schemaVersion: 1,
      events: [
        { id: 'spawn-1', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'run-1', type: 'subagent_spawned', createdAt: '2023-11-14T22:13:20Z', payload: { agentId: 'subagent-6e5c', agentType: 'general-purpose', taskId: 'subagent-6e5c', title: '计划001 Go车道实施', task: 'the prompt', parentRunId: 'run-1', parentToolCallId: 'call-dispatch-1', taskIndex: 0, executionId: 'exec-1' } },
        { id: 'end-1', sequence: 2, schemaVersion: 1, sessionId: 's1', runId: 'run-1', type: 'subagent_ended', createdAt: '2023-11-14T22:15:20Z', payload: { agentId: 'subagent-6e5c', agentType: 'general-purpose', taskId: 'subagent-6e5c', status: 'ok', parentRunId: 'run-1', parentToolCallId: 'call-dispatch-1', taskIndex: 0, executionId: 'exec-1', finishedAtMs: Date.parse('2023-11-14T22:15:20Z') } },
      ],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    try {
      const stream = useChatStream()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')
      const live = stream.subagentCallTasks.get('call-status-1')
      expect(live?.get(0)).toMatchObject({ status: 'done', finishedAtMs: Date.parse('2023-11-14T22:15:20Z') })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  it('reads a reloaded call card from the row\'s facts, not its stored display body', () => {
    const fanoutArgs = JSON.stringify({
      max_parallel: 2,
      tasks: [
        { title: '任务16 migrate 导入', prompt: 'run the migration', subagent_type: 'explore' },
        { title: '任务17 扩展目录', prompt: 'expand', subagent_type: 'explore' },
      ],
    })
    const rows = [
      { role: 'user', content: 'go' },
      {
        role: 'assistant', content: '',
        partsJson: JSON.stringify([{ type: 'tool_calls', tool_calls: [{ id: 'call-fanout-9', type: 'function', function: { name: 'subagent_fanout', arguments: fanoutArgs } }] }]),
      },
      {
        role: 'tool', content: '{"results":[{"index":0,"ok":true},{"index":1,"ok":true}]}', toolStepId: 'call-fanout-9',
        toolMetaJson: '{"tool_name":"subagent_fanout","status":"completed"}',
        cardFacts: { v: 1, tool: 'subagent_fanout', status: 'completed', action: 'Ran', target: '2 tasks' },
        // The stored display body is the old JSON the card used to print.
        partsJson: JSON.stringify([
          { text: '{"results":[{"index":0,"ok":true},{"index":1,"ok":true}]}', type: 'text' },
          { tool_call_id: 'call-fanout-9', type: 'tool_result_meta' },
          { type: 'tool_display', body: 'output:\n```json\n{"results":[]}\n```', summary: 'run 2 tasks', tool_meta_json: '{"tool_name":"subagent_fanout","status":"completed"}' },
        ]),
        subagentCall: {
          verb: 'run',
          tasks: [
            { index: 0, title: '任务16 migrate 导入', agentType: 'explore', status: 'done' },
            { index: 1, title: '任务17 扩展目录', agentType: 'explore', status: 'done' },
          ],
        } as SubagentCall,
      },
    ] as unknown as Parameters<typeof conversationFromTranscript>[0]
    const conversation = conversationFromTranscript(rows)
    const toolBlock = conversation.flatMap((message) => message.blocks ?? [])
      .find((b) => b.kind === 'tool' && b.step.stepId === 'call-fanout-9') as Extract<TimelineBlock, { kind: 'tool' }> | undefined
    expect(toolBlock).toBeTruthy()
    expect(toolBlock?.step.subagentCall?.tasks.map((task) => [task.title, task.status])).toEqual([
      ['任务16 migrate 导入', 'done'],
      ['任务17 扩展目录', 'done'],
    ])
    // The card reads the row's facts; the old display body never reaches it.
    expect(toolBlock?.step.output).toBeUndefined()
    expect(toolBlock?.step.cardFacts).toEqual({
      v: 1, tool: 'subagent_fanout', status: 'completed', action: 'Ran', target: '2 tasks',
    })
    const view = subagentCallView(toolBlock!.step, undefined, 0)
    expect(view.headerKey).toBe('subagentCard.run.done')
    expect(view.rows.map((r) => r.title)).toEqual(['任务16 migrate 导入', '任务17 扩展目录'])
  })
})

describe('a subagent talked to from its own view', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  /** Swaps in the fake websocket for one test; the returned fn restores it. */
  function installFakeSocket(): () => void {
    const original = globalThis.WebSocket
    FakeChatWebSocket.instances = []
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    return () => Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: original })
  }

  it('a message the user sends a subagent never enters the conversation send path', async () => {
    const restore = installFakeSocket()
    const chatMessages = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionMode = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const input = vi.spyOn(forebrainApi, 'subagentInput').mockResolvedValue({ delivery: 'steered', preview: emptyPendingInputPreview() })
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await Promise.resolve()
      const socketsBefore = FakeChatWebSocket.instances.length
      await stream.sendToSubagent('task-1', { text: 'continue', attachments: [], mentionImages: [] })
      expect(input).toHaveBeenCalledWith('s1', 'task-1', expect.objectContaining({ message: 'continue' }))
      // No new request socket and no turn: the conversation was never involved.
      expect(FakeChatWebSocket.instances.length).toBe(socketsBefore)
      expect(stream.isStreaming.value).toBe(false)
      expect(stream.messages.value).toEqual([])
    } finally {
      input.mockRestore(); sessionMode.mockRestore(); chatMessages.mockRestore(); restore()
    }
  })

  it('draws a user-sent message as the user block, live and via the same projection', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      // A user-driven execution: its prompt is the user's own message.
      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'general-purpose', task_id: 'task-1',
        task: 'continue', execution_id: 'exec-1', origin: 'user',
      })
      // A steer delivered to a running subagent is also the user's message.
      runEvent('subagent_input_delivered', { agent_id: 'task-1', execution_id: 'exec-1', text: 'keep going' })
      // A dispatch-origin execution, for contrast, keeps the prompt block.
      runEvent('subagent_spawned', {
        agent_id: 'task-2', agent_type: 'explore', task_id: 'task-2',
        task: 'find the callers', execution_id: 'exec-2',
      })

      const userEntry = stream.subagents.value.find((row) => row.agentId === 'task-1')
      const userBlocks = (userEntry?.blocks ?? []).filter((block) => block.kind === 'user')
      expect(userBlocks.map((block) => (block as Extract<TimelineBlock, { kind: 'user' }>).text)).toEqual(['continue', 'keep going'])
      const promptEntry = stream.subagents.value.find((row) => row.agentId === 'task-2')
      expect((promptEntry?.blocks ?? []).some((block) => block.kind === 'prompt')).toBe(true)
      expect((promptEntry?.blocks ?? []).some((block) => block.kind === 'user')).toBe(false)

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // A peer message handed to a running subagent is another agent's letter, not
  // the reader's own words: the delivered event's origin routes it to a letter
  // block carrying the identity the engine derived, and the envelope text stays
  // verbatim as the card's fallback. The person's own interjection — marked or
  // unmarked — keeps the user block.
  it('routes a delivered peer letter to a letter block and the person’s words to a user block', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      let seq = 0
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${++seq}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'general-purpose', task_id: 'task-1',
        task: 'probe the network', execution_id: 'exec-1',
      })
      const envelope = '<cross-session-message from="uds:/tmp/a.sock" from-name="builder">please review a.go</cross-session-message>'
      runEvent('subagent_input_delivered', {
        agent_id: 'task-1', execution_id: 'exec-1', text: envelope, origin: 'peer',
        from_name: 'builder', peer_mark: 'bu', peer_tone: 2, peer_body: 'please review a.go',
      })
      // The gateway's camelCase spelling of the same contract reads the same.
      runEvent('subagent_input_delivered', {
        agentId: 'task-1', executionId: 'exec-1', text: envelope, origin: 'peer',
        fromName: 'builder', peerMark: 'bu', peerTone: 2, peerBody: 'please review a.go',
      })
      runEvent('subagent_input_delivered', { agent_id: 'task-1', execution_id: 'exec-1', text: 'my own words', origin: 'user' })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-1')
      const letters = (entry?.blocks ?? []).filter((block) => block.kind === 'letter') as Extract<TimelineBlock, { kind: 'letter' }>[]
      expect(letters).toHaveLength(2)
      for (const letter of letters) {
        expect(letter).toMatchObject({
          fromName: 'builder', mark: 'bu', tone: 2, body: 'please review a.go',
          content: envelope, createdAt: Date.parse('2026-06-14T00:00:00.000Z'),
        })
      }
      const userBlocks = (entry?.blocks ?? []).filter((block) => block.kind === 'user') as Extract<TimelineBlock, { kind: 'user' }>[]
      expect(userBlocks.map((block) => block.text)).toEqual(['my own words'])

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // A peer letter whose envelope the engine could not read — or whose event
  // predates the identity fields — still arrives as a letter: the origin alone
  // routes it, and the card falls back to the text with no sender invented.
  it('keeps a nameless peer delivery a letter with the text as its body', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${type}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'general-purpose', task_id: 'task-1',
        task: 'probe', execution_id: 'exec-1',
      })
      runEvent('subagent_input_delivered', { agent_id: 'task-1', execution_id: 'exec-1', text: 'a plain interjection', origin: 'peer' })

      const entry = stream.subagents.value.find((row) => row.agentId === 'task-1')
      const letters = (entry?.blocks ?? []).filter((block) => block.kind === 'letter') as Extract<TimelineBlock, { kind: 'letter' }>[]
      expect(letters).toHaveLength(1)
      expect(letters[0]).toMatchObject({ content: 'a plain interjection' })
      expect(letters[0].fromName).toBeUndefined()
      expect(letters[0].body).toBeUndefined()
      expect((entry?.blocks ?? []).some((block) => block.kind === 'user')).toBe(false)

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // The terminal's first Ctrl+C in a subagent's view, on the web (owner
  // 2026-11-05): the engine's subagent_paused holds the subagent for the user —
  // its tab keeps the composer and draws where it stopped, its card row says it
  // waits instead of naming the call the pause stopped — and the message that
  // resumes it puts both back to running.
  it('holds a paused subagent for the user and resumes it on their message', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      let seq = 0
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${++seq}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      runEvent('subagent_spawned', {
        agent_id: 'task-1', agent_type: 'general-purpose', task_id: 'task-1',
        task: 'probe the network', title: 'network probe', execution_id: 'exec-1',
      })
      runEvent('tool_call_started', {
        agent_id: 'task-1', step_id: 'shell-1', tool_name: 'shell', tool_meta: { invocation: 'sleep 60' },
      })
      const card = () => stream.subagentCallTasks.get('subagent-exec:exec-1')?.get(0)
      const row = () => {
        const tasks = stream.subagentCallTasks.get('subagent-exec:exec-1')
        const step = { stepId: 'subagent-exec:exec-1', toolName: '', status: 'running', subagentCall: { verb: 'run', tasks: [{ index: 0, title: 'network probe', status: 'waiting' }] } }
        return subagentCallView(step as never, tasks).rows[0]
      }
      expect(row()?.latestTool).toBe('sleep 60')

      runEvent('subagent_paused', { agent_id: 'task-1', execution_id: 'exec-1' })
      const paused = stream.subagents.value.find((entry) => entry.agentId === 'task-1')
      expect(paused?.status).toBe('waiting_input')
      expect(paused?.blocks[paused.blocks.length - 1]?.kind).toBe('paused')
      expect(card()?.paused).toBe(true)
      expect(row()?.paused).toBe(true)
      expect(row()?.status).toBe('running')
      // A redelivered pause draws no second line.
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${seq}`, type: 'subagent_paused', run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload: { agent_id: 'task-1', execution_id: 'exec-1' } },
      })
      expect(stream.subagents.value.find((entry) => entry.agentId === 'task-1')?.blocks.filter((block) => block.kind === 'paused')).toHaveLength(1)

      runEvent('subagent_input_delivered', { agent_id: 'task-1', execution_id: 'exec-1', text: 'only five packets' })
      const resumed = stream.subagents.value.find((entry) => entry.agentId === 'task-1')
      expect(resumed?.status).toBe('running')
      expect(resumed?.blocks[(resumed?.blocks.length ?? 0) - 1]).toMatchObject({ kind: 'user', text: 'only five packets' })
      expect(card()?.paused).toBe(false)
      expect(row()?.paused).toBeUndefined()

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // How a subagent's execution ended is drawn once, where it ended: a stop as
  // the quiet line the card row uses, a failure as its reason. The tab used to
  // say it a second time at its foot, and that copy outlived the message that
  // resumed the subagent — one fact, two accounts, one of them stale.
  it('says a subagent’s ending once, in its transcript', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      let seq = 0
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${++seq}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      const blocksOf = (agentId: string) =>
        (stream.subagents.value.find((entry) => entry.agentId === agentId)?.blocks ?? []).map((block) => block.kind)

      runEvent('subagent_spawned', { agent_id: 'task-stopped', agent_type: 'explore', task_id: 'task-stopped', task: 'probe', execution_id: 'exec-s' })
      runEvent('subagent_ended', { agent_id: 'task-stopped', agent_type: 'explore', task_id: 'task-stopped', execution_id: 'exec-s', status: 'cancelled', error: 'cancelled' })
      expect(blocksOf('task-stopped')).toEqual(['prompt', 'stopped', 'worked'])
      // A redelivered end adds no second line.
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${seq}`, type: 'subagent_ended', run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload: { agent_id: 'task-stopped', agent_type: 'explore', task_id: 'task-stopped', execution_id: 'exec-s', status: 'cancelled', error: 'cancelled' } },
      })
      expect(blocksOf('task-stopped')).toEqual(['prompt', 'stopped', 'worked'])

      runEvent('subagent_spawned', { agent_id: 'task-failed', agent_type: 'explore', task_id: 'task-failed', task: 'probe', execution_id: 'exec-f' })
      runEvent('subagent_ended', { agent_id: 'task-failed', agent_type: 'explore', task_id: 'task-failed', execution_id: 'exec-f', status: 'failed', error: 'provider refused' })
      expect(blocksOf('task-failed')).toEqual(['prompt', 'error', 'worked'])

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // The engine's two endings for an execution the user stopped: `cancelled`
  // when they pressed stop, `interrupted` when its approval wait could not be
  // resumed — and then the payload carries the sentence saying why. The word
  // and the reason come from that payload, once, in the quiet line where the
  // run stopped; never the red account a failure gets.
  it('keeps an interrupted subagent’s word and reason on its quiet line', async () => {
    const restore = installFakeSocket()
    try {
      const reason = 'approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried'
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      let seq = 0
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${++seq}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      const row = () => {
        const tasks = stream.subagentCallTasks.get('subagent-exec:exec-i')
        const step = { stepId: 'subagent-exec:exec-i', toolName: '', status: 'running', subagentCall: { verb: 'run', tasks: [{ index: 0, title: 'probe', status: 'waiting' }] } }
        return subagentCallView(step as never, tasks).rows[0]
      }

      runEvent('subagent_spawned', { agent_id: 'task-aborted', agent_type: 'explore', task_id: 'task-aborted', task: 'probe', execution_id: 'exec-i' })
      runEvent('subagent_ended', { agent_id: 'task-aborted', agent_type: 'explore', task_id: 'task-aborted', execution_id: 'exec-i', status: 'interrupted', error: reason })

      const entry = stream.subagents.value.find((each) => each.agentId === 'task-aborted')
      expect(entry?.status).toBe('interrupted')
      expect(entry?.blocks.find((block) => block.kind === 'stopped')).toMatchObject({
        kind: 'stopped', id: 'stopped:exec-i', status: 'interrupted', reason,
      })
      // The reason lives on the quiet line, not as the row's red error.
      expect(row()?.status).toBe('interrupted')
      expect(row()?.error).toBeUndefined()

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  it('keeps a cancelled subagent’s quiet line a stop, with no reason', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      let seq = 0
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { id: `evt-${++seq}`, type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      const row = () => {
        const tasks = stream.subagentCallTasks.get('subagent-exec:exec-c')
        const step = { stepId: 'subagent-exec:exec-c', toolName: '', status: 'running', subagentCall: { verb: 'run', tasks: [{ index: 0, title: 'probe', status: 'waiting' }] } }
        return subagentCallView(step as never, tasks).rows[0]
      }

      runEvent('subagent_spawned', { agent_id: 'task-stopped', agent_type: 'explore', task_id: 'task-stopped', task: 'probe', execution_id: 'exec-c' })
      runEvent('subagent_ended', { agent_id: 'task-stopped', agent_type: 'explore', task_id: 'task-stopped', execution_id: 'exec-c', status: 'cancelled', error: 'cancelled' })

      const entry = stream.subagents.value.find((each) => each.agentId === 'task-stopped')
      expect(entry?.status).toBe('cancelled')
      const stopped = entry?.blocks.find((block) => block.kind === 'stopped')
      expect(stopped).toMatchObject({ kind: 'stopped', id: 'stopped:exec-c', status: 'cancelled' })
      expect(stopped && 'reason' in stopped ? stopped.reason : undefined).toBeUndefined()
      expect(row()?.status).toBe('cancelled')
      expect(row()?.error).toBeUndefined()

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  // A reload reads the ledger's own ending. Collapsing `interrupted` to `done`
  // made the tab claim the execution finished normally while its quiet stop
  // line sat under that claim.
  it('replays an interrupted record as interrupted, its reason on the quiet line', async () => {
    const reason = 'approval continuation was interrupted after execution began; tool outcome is uncertain and was not retried'
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([] as never)
    const sessionEventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 'session-int', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const legacySpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({
      sessionId: 'session-int',
      records: [{
        agentId: 'task-aborted',
        taskId: 'task-aborted',
        task: 'probe',
        status: 'interrupted',
        error: reason,
        executionId: 'exec-i',
        startedAt: 1_760_000_000,
        finishedAt: 1_760_000_030,
      }],
    } as never)
    try {
      const stream = useChatStream()
      stream.sessionId.value = 'session-int'
      await stream.loadMessages('session-int')
      const entry = stream.subagents.value.find((each) => each.agentId === 'task-aborted')
      expect(entry?.status).toBe('interrupted')
      expect(entry?.blocks.find((block) => block.kind === 'stopped')).toMatchObject({
        kind: 'stopped', id: 'stopped:exec-i', status: 'interrupted', reason,
      })
    } finally {
      chatMessagesSpy.mockRestore()
      sessionEventsSpy.mockRestore()
      legacySpy.mockRestore()
    }
  })

  // An interrupted execution ran for a real duration. Its row settles its clock
  // on that ending the way any other ending does — the tally still counts
  // outcomes, and an interrupted execution is not one — so the row keeps saying
  // how long it ran, exactly as a failed row of the same span does.
  it('settles an interrupted row’s clock on the duration it ran', () => {
    const at = 1_760_000_000
    const stepOf = (ending: string): SubagentToolStep => ({
      stepId: 'call-1',
      toolName: 'subagent_fanout',
      status: 'completed',
      subagentCall: {
        verb: 'run',
        tasks: [{ index: 0, key: 'subagent-1', title: 'probe', status: ending, startedAt: at, finishedAt: at + 90 }],
      },
    })
    const interrupted = subagentCallView(stepOf('interrupted')).rows[0]
    const failed = subagentCallView(stepOf('failed')).rows[0]
    expect(interrupted.clock?.kind).toBe('final')
    expect(interrupted.clock?.label).toBe(failed.clock?.label)
  })

  it('shows a plan-reviewer its own budget from its own event, not the conversation’s', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const pending = stream.send('review the plan')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })
      runEvent('subagent_spawned', {
        agent_id: 'plan-reviewer-1', agent_type: 'plan-reviewer', task_id: 'plan-reviewer-1',
        task: 'review the plan', execution_id: 'exec-r',
        model_provider: 'zhipuai', model: 'glm-5.3-flash',
      })
      runEvent('token_budget_updated', {
        agent_id: 'plan-reviewer-1', percent_left: 35, context_window: 1_000_000, token_usage: 650_000,
      })
      const entry = stream.subagents.value.find((row) => row.agentId === 'plan-reviewer-1')
      expect(entry?.agentType).toBe('plan-reviewer')
      expect(entry?.model).toBe('glm-5.3-flash')
      // The window is the reviewer's own model's, read from the event, never
      // the conversation's default.
      expect(entry?.tokenBudget).toMatchObject({ percentLeft: 35, contextWindow: 1_000_000 })
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  it('a subagent boundary returns every message it never took to the conversation’s composer', async () => {
    const restore = installFakeSocket()
    const input = vi.spyOn(forebrainApi, 'subagentInput').mockResolvedValue({ delivery: 'steered', preview: emptyPendingInputPreview() })
    try {
      const stream = useChatStream()
      const pending = stream.send('kick off')
      const socket = FakeChatWebSocket.instances[0]
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      socket.message({ op: 'session_bound', request_id: sent.request_id, session_id: 's1' })
      // The execution ended with a message the user had sent it: the subagent
      // is idle now and takes nothing, so the page does not send it again and
      // does not keep it in the tab — it goes back to the conversation's own
      // composer, with the code that says why (plan 143).
      socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: {
          type: 'queued_input_released', run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z',
          payload: { agent_id: 'task-1', next: [], inputs: [{ text: 'hold this' }] },
        },
      })
      await vi.waitFor(() => {
        expect(stream.returnedDraft.value).toMatchObject({ text: 'hold this' })
      })
      expect(stream.takeReturnedNoticeCode()).toBe('subagent_ended')
      expect(stream.takeSubagentReturnedDraft('task-1')).toBeNull()
      expect(input).not.toHaveBeenCalled()
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      input.mockRestore(); restore()
    }
  })

  it('a message the subagent ended before it took goes back to the conversation’s composer', async () => {
    const restore = installFakeSocket()
    // The gateway's answer for an idle subagent: 409, its code in the body.
    const input = vi.spyOn(forebrainApi, 'subagentInput')
      .mockRejectedValue(new GatewayHttpError(409, 'the subagent is not running'))
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await Promise.resolve()
      await stream.sendToSubagent('task-1', { text: 'continue', attachments: [], mentionImages: [] })
      // Not left in the tab's own composer: the tab takes no messages now, so
      // the words wait where they can be sent.
      expect(stream.takeSubagentReturnedDraft('task-1')).toBeNull()
      expect(stream.returnedDraft.value).toMatchObject({ text: 'continue' })
      expect(stream.takeReturnedNoticeCode()).toBe('subagent_ended')
    } finally {
      input.mockRestore(); restore()
    }
  })

  it('any other refusal keeps the message in that subagent’s own composer', async () => {
    const restore = installFakeSocket()
    const input = vi.spyOn(forebrainApi, 'subagentInput')
      .mockRejectedValue(new GatewayHttpError(400, "Run this from the main view's composer."))
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await Promise.resolve()
      await stream.sendToSubagent('task-1', { text: '/compact', attachments: [], mentionImages: [] })
      expect(stream.takeSubagentReturnedDraft('task-1')).toMatchObject({ text: '/compact' })
      expect(stream.returnedDraft.value).toBeNull()
    } finally {
      input.mockRestore(); restore()
    }
  })
})

describe('image preview meta', () => {
  it('reads preview_scaled alongside the other preview facts', () => {
    const meta = {
      preview_kind: 'image',
      preview_path: '/ws/state/mcp-results/shot.png',
      preview_mime: 'image/png',
      preview_width: 800,
      preview_height: 600,
      preview_bytes: 1_450_000,
      preview_scaled: true,
    }
    expect(previewFieldsFromMeta(meta)).toEqual({
      previewKind: 'image',
      previewPath: '/ws/state/mcp-results/shot.png',
      previewMIME: 'image/png',
      previewWidth: 800,
      previewHeight: 600,
      previewBytes: 1_450_000,
      previewScaled: true,
    })
  })

  it('reports previewScaled false when the meta never carried it', () => {
    expect(previewFieldsFromMeta({ preview_kind: 'image', preview_path: '/ws/a.png' })).toMatchObject({
      previewKind: 'image',
      previewScaled: false,
    })
  })

  it('returns nothing for a non-image call', () => {
    expect(previewFieldsFromMeta({ preview_kind: 'file' })).toEqual({})
  })

  it('formats byte counts the way the TUI marker does', () => {
    expect(imageBytesLabel(512)).toBe('512 bytes')
    expect(imageBytesLabel(2048)).toBe('2.0 KB')
    expect(imageBytesLabel(1_450_000)).toBe('1.4 MB')
  })
})

describe('thinkingBlockLabel', () => {
  const block = (durationMs?: number) => ({ kind: 'thinking' as const, text: 'thinking', open: false, startedAt: 0, durationMs })

  it('names any positive thinking time, counting a short one as a second', () => {
    setLocale('zh')
    expect(thinkingBlockLabel(block(12000))).toBe('思考了 12s')
    expect(thinkingBlockLabel(block(500))).toBe('思考了 1s')
    setLocale('en')
    expect(thinkingBlockLabel(block(12000))).toBe('Thought for 12s')
    expect(thinkingBlockLabel(block(500))).toBe('Thought for 1s')
  })

  it('falls back to the neutral label when the time is unknown', () => {
    setLocale('zh')
    expect(thinkingBlockLabel(block(0))).toBe('思考过程')
    expect(thinkingBlockLabel(block())).toBe('思考过程')
    setLocale('en')
    expect(thinkingBlockLabel(block(0))).toBe('Thinking')
    expect(thinkingBlockLabel(block())).toBe('Thinking')
  })
})

describe('useChatStream stream_partial', () => {
  function installFakeSocket(): () => void {
    const original = globalThis.WebSocket
    FakeChatWebSocket.instances = []
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    return () => Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: original })
  }

  function textOf(blocks: TimelineBlock[], kind: 'assistant' | 'thinking'): string[] {
    return blocks.filter((b) => b.kind === kind).map((b) => (b as { text: string }).text)
  }

  async function startedTurn(stream: ReturnType<typeof useChatStream>) {
    const pending = stream.send('hello')
    const socket = FakeChatWebSocket.instances[0]!
    socket.open()
    const sent = JSON.parse(socket.sent[0] ?? '{}') as { request_id: string }
    socket.message({ op: 'run_started', request_id: sent.request_id, run_id: 'run-1', session_id: 's1' })
    return { pending, socket, sent }
  }

  it('replaces the in-flight answer a reconnect re-pushes instead of appending it twice', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const { pending, socket, sent } = await startedTurn(stream)
      const delta = (text: string) => socket.message({
        op: 'run_event', request_id: sent.request_id,
        data: { id: `e-${text}`, sequence: 1, type: 'assistant_delta', run_id: 'run-1', session_id: 's1', payload: { text } },
      })
      const partial = (data: Record<string, unknown>) => socket.message({
        op: 'stream_partial', request_id: sent.request_id, run_id: 'run-1', session_id: 's1', data,
      })
      delta('half an ans')
      partial({ content: 'half an answer', reasoning: 'why' })
      let assistant = stream.messages.value.find((m) => m.role === 'assistant')
      // The whole unfinished block replaces what was drawn, never extends it.
      expect(textOf(assistant?.blocks ?? [], 'assistant')).toEqual(['half an answer'])
      expect(textOf(assistant?.blocks ?? [], 'thinking')).toEqual(['why'])

      // Deltas after the reconnect continue the same block rather than opening
      // a second one next to it.
      delta(' and more')
      assistant = stream.messages.value.find((m) => m.role === 'assistant')
      expect(textOf(assistant?.blocks ?? [], 'assistant')).toEqual(['half an answer and more'])

      socket.message({ op: 'run_completed', request_id: sent.request_id, text: 'half an answer and more', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  it('fills a running tool card from the output a reconnect re-pushes', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const { pending, socket, sent } = await startedTurn(stream)
      socket.message({
        op: 'run_event', request_id: sent.request_id,
        data: {
          id: 'e-tool', sequence: 1, type: 'tool_call_started', run_id: 'run-1', session_id: 's1',
          payload: { kind: 'tool_call_started', step_id: 'call-1', tool_name: 'shell', tool_meta: { status: 'running' } },
        },
      })
      socket.message({
        op: 'stream_partial', request_id: sent.request_id, run_id: 'run-1', session_id: 's1',
        data: { tool_outputs: [{ step_id: 'call-1', text: 'partial output\n' }] },
      })
      const assistant = stream.messages.value.find((m) => m.role === 'assistant')
      const card = (assistant?.blocks ?? []).find((b) => b.kind === 'tool' && b.step.stepId === 'call-1') as { step: SubagentToolStep }
      expect(card.step.output).toBe('partial output\n')
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })

  it('writes the in-flight text and tool output a reconnect re-pushes into a subagent view', async () => {
    const restore = installFakeSocket()
    try {
      const stream = useChatStream()
      const { pending, socket, sent } = await startedTurn(stream)
      socket.message({
        op: 'run_event', request_id: sent.request_id,
        data: {
          id: 'e-child-tool', sequence: 1, type: 'tool_call_started', run_id: 'child-run', session_id: 's1',
          payload: { kind: 'tool_call_started', step_id: 'call-2', tool_name: 'shell', tool_meta: { status: 'running', agent_id: 'task-1' } },
        },
      })
      socket.message({
        op: 'stream_partial', request_id: sent.request_id, run_id: 'child-run', session_id: 's1',
        data: { agent_id: 'task-1', content: 'the child answer', reasoning: 'child thinking', tool_outputs: [{ step_id: 'call-2', agent_id: 'task-1', text: 'child output\n' }] },
      })
      const child = stream.subagents.value.find((s) => s.agentId === 'task-1')
      expect(textOf(child?.blocks ?? [], 'assistant')).toEqual(['the child answer'])
      expect(textOf(child?.blocks ?? [], 'thinking')).toEqual(['child thinking'])
      const card = (child?.blocks ?? []).find((b) => b.kind === 'tool' && b.step.stepId === 'call-2') as { step: SubagentToolStep }
      expect(card.step.output).toBe('child output\n')
      socket.message({ op: 'run_completed', request_id: sent.request_id, text: '', data: { elapsed_ms: 1 } })
      await pending
    } finally {
      restore()
    }
  })
})

  it('puts the transport retry on the status line: dead text withdrawn, nothing added to the conversation', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('reasoning_delta', { text: 'half a thought' })
      runEvent('assistant_delta', { text: 'half an an' })
      let primary = stream.messages.value[stream.messages.value.length - 1]
      expect(primary?.blocks?.some((b) => b.kind === 'assistant' && b.open)).toBe(true)

      // The stream died mid-answer. The dead attempt's half answer is
      // withdrawn — the whole request is re-sent, so the half words never
      // happened — while the thinking block that had already finished
      // stays. The retry itself never enters the conversation: the status
      // line above the composer becomes it, its n/total straight from the
      // payload — 1/3 here, proving no surface hard-codes a denominator
      // of 10.
      runEvent('transport_retry', { retry: 1, total: 3, wait_ms: 500, error: 'read tcp 10.0.0.1:1->10.0.0.2:2: i/o timeout' })
      primary = stream.messages.value[stream.messages.value.length - 1]
      const blocks = primary?.blocks ?? []
      expect(blocks.some((b) => b.kind === 'assistant' && b.text === 'half an an')).toBe(false)
      expect(blocks.some((b) => b.kind === 'thinking' && !b.open)).toBe(true)
      expect(blocks.some((b) => b.kind === 'error')).toBe(false)
      expect(stream.runtimeStatus.value.retry).toMatchObject({ attempt: 1, total: 3 })
      expect(typeof stream.runtimeStatus.value.retry?.deadline).toBe('number')
      // The transport's own sentence never reaches the status line.
      expect(stream.runtimeStatus.value.retry).not.toHaveProperty('error')
      expect(formatTransportRetryLine(stream.runtimeStatus.value.retry!, t).reason).toBe('Network error')
      // The composer-level answer buffer went with the dead attempt.
      expect(stream.answer.value).toBe('')

      // The next failure walks the same status, never stacks anything.
      runEvent('transport_retry', { retry: 2, total: 3, wait_ms: 1000, error: 'read tcp: connection reset' })
      expect(stream.runtimeStatus.value.retry?.attempt).toBe(2)
      runEvent('transport_retry', { retry: 3, total: 3, wait_ms: 2000, error: 'Post "https://opencode.ai/inference/go/openai/v1/chat/completions": dial tcp 172.65.90.21:443: i/o timeout' })
      expect(stream.runtimeStatus.value.retry?.attempt).toBe(3)
      expect(formatTransportRetryLine(stream.runtimeStatus.value.retry!, t).reason).toBe('Network error')

      // Recovery: the cleared notice hands the status line back before the
      // re-sent request's first words, which open a NEW block — the dead
      // half answer is gone, never glued onto, never doubled.
      runEvent('transport_retry', { retry: 2, total: 3, cleared: true })
      expect(stream.runtimeStatus.value.retry).toBeUndefined()
      runEvent('assistant_delta', { text: 'and this is the rest' })
      primary = stream.messages.value[stream.messages.value.length - 1]
      const after = primary?.blocks ?? []
      expect(after.some((b) => b.kind === 'error')).toBe(false)
      const answerBlocks = after.filter((b) => b.kind === 'assistant') as Extract<TimelineBlock, { kind: 'assistant' }>[]
      expect(answerBlocks).toHaveLength(1)
      expect(answerBlocks[0]?.open && answerBlocks[0]?.text === 'and this is the rest').toBe(true)
      runEvent('turn_completed', { text: 'and this is the rest' })
      await pendingSend
      const final = stream.messages.value.find((message) => message.runId === 'run-1')
      expect(final?.content).toContain('and this is the rest')
      expect(final?.content).not.toContain('half an an')
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('withdraws only the dead round: earlier rounds of the same turn keep their words', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('assistant_delta', { text: 'first round ' })
      runEvent('tool_call_started', {
        step_id: 'call-1',
        tool_name: 'shell',
        summary: 'running rg',
        tool_meta: { tool_name: 'shell', status: 'running' },
      })
      runEvent('tool_call_completed', {
        step_id: 'call-1',
        tool_name: 'shell',
        summary: 'ran rg 3 matches',
        display_body: 'a/b.go:1',
        tool_meta: { tool_name: 'shell', status: 'completed' },
      })
      runEvent('assistant_delta', { text: 'dead' })
      runEvent('transport_retry', { retry: 1, total: 3, wait_ms: 500, error: 'read tcp: i/o timeout' })

      // The tool boundary closed round one's block, so only the dead round's
      // words leave the composer buffer; the first round keeps its place.
      expect(stream.answer.value).toBe('first round ')
      const primary = stream.messages.value[stream.messages.value.length - 1]
      const spoken = (primary?.blocks ?? []).filter((b) => b.kind === 'assistant') as Extract<TimelineBlock, { kind: 'assistant' }>[]
      expect(spoken.some((b) => b.text === 'first round ')).toBe(true)
      expect(spoken.some((b) => b.text === 'dead')).toBe(false)
      runEvent('turn_completed', { text: 'first round ' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('clears the retry status when the turn ends', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('transport_retry', { retry: 2, total: 2, wait_ms: 0, error: 'read tcp: i/o timeout', exhausted: true })
      expect(stream.runtimeStatus.value.retry).toMatchObject({ attempt: 2, total: 2 })

      // The turn's close takes the status line's retry with it; the turn
      // ends with its own error line and no retry block anywhere.
      runEvent('turn_cancelled', {})
      await pendingSend
      expect(stream.runtimeStatus.value.retry).toBeUndefined()
      const primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'error')).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('a cleared transport_retry withdraws the final dead attempt and frees the status line', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      // The exhaustion shape the engine guarantees: the retried attempt
      // streamed and died, and the catch-up cleared notice is the only
      // announcement that final attempt ever gets.
      runEvent('turn_started', {})
      runEvent('transport_retry', { retry: 1, total: 2, wait_ms: 500, error: 'read tcp: i/o timeout' })
      expect(stream.runtimeStatus.value.retry?.attempt).toBe(1)
      runEvent('assistant_delta', { text: 'final attempt partial' })
      runEvent('transport_retry', { retry: 2, total: 2, cleared: true })

      // The cleared notice ends the retry: the final dead attempt's words
      // are withdrawn, the status line goes back to the run's own state,
      // and nothing was added to the conversation.
      const primary = stream.messages.value[stream.messages.value.length - 1]
      const blocks = primary?.blocks ?? []
      expect(blocks.some((b) => b.kind === 'assistant' && b.text === 'final attempt partial')).toBe(false)
      expect(blocks.some((b) => b.kind === 'error')).toBe(false)
      expect(stream.runtimeStatus.value.retry).toBeUndefined()
      expect(stream.answer.value).toBe('')
      runEvent('turn_error', { error: 'network error, gave up after 2 retries: read tcp: i/o timeout' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('scopes a subagent transport retry to the subagent status line', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', {
      configurable: true,
      writable: true,
      value: FakeChatWebSocket,
    })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('find the callers')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1',
        agent_type: 'explore',
        task_id: 'task-explore-1',
        title: 'Trace callers',
        task: 'find the callers',
        execution_id: 'exec-1',
      })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'dead words' })
      runEvent('transport_retry', { agent_id: 'task-explore-1', retry: 1, total: 10, wait_ms: 500, error: 'read tcp: i/o timeout' })

      // The retry lands on the subagent's own status line with the same
      // facts the conversation's would carry, the dead attempt's words are
      // withdrawn rather than sealed, nothing enters its transcript, and
      // the conversation's own state stays untouched: same semantics, one
      // event.
      const entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect(entry).toBeTruthy()
      expect(entry?.retry).toMatchObject({ attempt: 1, total: 10 })
      expect((entry?.blocks ?? []).some((b) => b.kind === 'assistant' && b.text === 'dead words')).toBe(false)
      expect((entry?.blocks ?? []).some((b) => b.kind === 'error')).toBe(false)
      const primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'error')).toBe(false)
      expect(stream.runtimeStatus.value.retry).toBeUndefined()

      // Recovery inside the subagent view frees its line the same way.
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'live words' })
      const recovered = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect((recovered?.blocks ?? []).some((b) => b.kind === 'assistant' && b.text === 'live words')).toBe(true)
      runEvent('transport_retry', { agent_id: 'task-explore-1', retry: 1, total: 10, cleared: true })
      const cleared = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect(cleared?.retry).toBeUndefined()
      runEvent('subagent_ended', { agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1', status: 'ok', execution_id: 'exec-1' })
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', {
        configurable: true,
        writable: true,
        value: originalWebSocket,
      })
    }
  })

  it('a response_notice incomplete appends the sentence to the streaming answer', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>, id?: string) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload, ...(id ? { id } : {}) },
      })

      runEvent('turn_started', {})
      runEvent('assistant_delta', { text: 'the answer that happened' })
      runEvent('response_notice', { kind: 'incomplete', text: 'Connection lost mid-response. The response above may be incomplete.' }, 'evt-notice-1')

      const primary = stream.messages.value[stream.messages.value.length - 1]
      const errorBlocks = (primary?.blocks ?? []).filter((b) => b.kind === 'error')
      expect(errorBlocks).toHaveLength(1)
      expect(errorBlocks[0]).toMatchObject({ kind: 'error', text: 'Connection lost mid-response. The response above may be incomplete.' })
      // The same event replayed is the same notice, not a second one.
      runEvent('response_notice', { kind: 'incomplete', text: 'Connection lost mid-response. The response above may be incomplete.' }, 'evt-notice-1')
      const again = (stream.messages.value[stream.messages.value.length - 1]?.blocks ?? []).filter((b) => b.kind === 'error')
      expect(again).toHaveLength(1)
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a streaming_fallback response_notice inserts one warning line before the answer', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>, id?: string) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload, ...(id ? { id } : {}) },
      })

      runEvent('turn_started', {})
      runEvent('assistant_delta', { text: 'after fallback' })
      runEvent('response_notice', { kind: 'streaming_fallback', text: 'Streaming response ended before any complete data was received. Retrying without streaming. If this keeps happening, check any proxy or gateway between forebrain and your model provider.' }, 'evt-fallback-1')

      const messages = stream.messages.value
      const noticeIndex = messages.findIndex((m) => m.id === 'response-notice:evt-fallback-1')
      expect(noticeIndex).toBeGreaterThanOrEqual(0)
      expect(messages[noticeIndex]).toMatchObject({ role: 'notice', content: 'Streaming response ended before any complete data was received. Retrying without streaming. If this keeps happening, check any proxy or gateway between forebrain and your model provider.' })
      // The line sits before the answer it explains.
      const assistantIndex = messages.findIndex((m) => (m.blocks ?? []).some((b) => b.kind === 'assistant'))
      expect(noticeIndex).toBeLessThan(assistantIndex)
      // The same id never inserts a second line.
      runEvent('response_notice', { kind: 'streaming_fallback', text: 'Streaming response ended before any complete data was received. Retrying without streaming. If this keeps happening, check any proxy or gateway between forebrain and your model provider.' }, 'evt-fallback-1')
      expect(stream.messages.value.filter((m) => m.id === 'response-notice:evt-fallback-1')).toHaveLength(1)
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a reasoning_unreadable response_notice inserts one explanatory line before the answer', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('explain the catalog rules again')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>, id?: string) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload, ...(id ? { id } : {}) },
      })
      const text = "The earlier turns of this conversation hold the previous model's thinking in encrypted form only, so there is none that glm-5.4 can be given. Some models decide from the conversation's history whether to think — GLM-5.4 does — and may then show no thinking in this conversation. Start a new session or run /compact to restore it."

      runEvent('turn_started', {})
      runEvent('assistant_delta', { text: 'the answer' })
      runEvent('response_notice', { kind: 'reasoning_unreadable', text }, 'evt-unreadable-1')

      const messages = stream.messages.value
      const noticeIndex = messages.findIndex((m) => m.id === 'response-notice:evt-unreadable-1')
      expect(noticeIndex).toBeGreaterThanOrEqual(0)
      expect(messages[noticeIndex]).toMatchObject({ role: 'notice', content: text })
      const assistantIndex = messages.findIndex((m) => (m.blocks ?? []).some((b) => b.kind === 'assistant'))
      expect(noticeIndex).toBeLessThan(assistantIndex)
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a subagent incomplete notice lands in its transcript and a fallback warning stays out of it', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('find the callers')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>, id?: string) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload, ...(id ? { id } : {}) },
      })

      runEvent('turn_started', {})
      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1',
        agent_type: 'explore',
        task_id: 'task-explore-1',
        title: 'Trace callers',
        task: 'find the callers',
        execution_id: 'exec-1',
      })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'part of the answer' })
      runEvent('response_notice', { agent_id: 'task-explore-1', kind: 'incomplete', text: 'Server error mid-response. The response above may be incomplete.' }, 'evt-sub-notice-1')

      let entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect((entry?.blocks ?? []).some((b) => b.kind === 'error' && b.text === 'Server error mid-response. The response above may be incomplete.')).toBe(true)

      // The fallback warning is a main-conversation line: the subagent's
      // transcript never sees it, the conversation does.
      runEvent('response_notice', { agent_id: 'task-explore-1', kind: 'streaming_fallback', text: 'Streaming response ended before any complete data was received. Retrying without streaming. If this keeps happening, check any proxy or gateway between forebrain and your model provider.' }, 'evt-sub-fallback-1')
      entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect((entry?.blocks ?? []).some((b) => b.kind === 'error' && b.text?.includes('Retrying without streaming'))).toBe(false)
      expect(stream.messages.value.some((m) => m.id === 'response-notice:evt-sub-fallback-1')).toBe(true)

      runEvent('subagent_ended', { agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1', status: 'ok', execution_id: 'exec-1' })
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a transport_retry with drop_finished_thinking withdraws the finished thinking blocks too', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('reasoning_delta', { text: 'finished thought' })
      runEvent('reasoning_done', {})
      runEvent('reasoning_delta', { text: 'half-streamed thought' })

      // Without the flag the finished thinking stays: that is a finish, and
      // what completed stays.
      runEvent('transport_retry', { retry: 1, total: 2, wait_ms: 0, error: 'read tcp: i/o timeout' })
      let primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'thinking' && b.text === 'finished thought')).toBe(true)
      expect((primary?.blocks ?? []).some((b) => b.kind === 'thinking' && b.text === 'half-streamed thought')).toBe(false)

      // With the flag the resend takes the finished thinking with it.
      runEvent('reasoning_delta', { text: 'another half thought' })
      runEvent('transport_retry', { retry: 2, total: 2, wait_ms: 0, error: 'read tcp: i/o timeout', drop_finished_thinking: true })
      primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'thinking')).toBe(false)

      runEvent('turn_error', { error: 'network error, gave up after 2 retries: read tcp: i/o timeout' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a transport_retry with drop_attempt_output withdraws sealed answer blocks and resets fullAnswer', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('reasoning_delta', { text: 'dead thought' })
      runEvent('reasoning_done', {})
      runEvent('assistant_delta', { text: 'sealed partial ' })
      runEvent('assistant_done', {})
      runEvent('assistant_delta', { text: 'open partial' })
      expect(stream.answer.value).toBe('sealed partial open partial')

      runEvent('transport_retry', {
        retry: 1, total: 3, wait_ms: 0, error: 'upstream 503',
        drop_finished_thinking: true, drop_attempt_output: true,
      })
      let primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'assistant' || b.kind === 'thinking')).toBe(false)
      expect(stream.answer.value).toBe('')

      runEvent('transport_retry', { retry: 1, total: 3, cleared: true })
      runEvent('assistant_delta', { text: 'fresh answer' })
      runEvent('turn_completed', { text: 'fresh answer' })
      await pendingSend
      primary = stream.messages.value[stream.messages.value.length - 1]
      expect((primary?.blocks ?? []).some((b) => b.kind === 'assistant' && b.text?.includes('partial'))).toBe(false)
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('a subagent transport_retry with drop_attempt_output withdraws its sealed answer blocks', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    try {
      const stream = useChatStream()
      const pendingSend = stream.send('hello')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const sent = JSON.parse(socket.sent[0] ?? '{}') as Record<string, unknown>
      const runEvent = (type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        request_id: sent.request_id,
        data: { type, run_id: 'run-1', session_id: 's1', created_at: '2026-06-14T00:00:00.000Z', payload },
      })

      runEvent('turn_started', {})
      runEvent('subagent_spawned', {
        agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1',
        title: 'Trace callers', task: 'find the callers', execution_id: 'exec-1',
      })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'sub sealed partial ' })
      runEvent('assistant_done', { agent_id: 'task-explore-1' })
      runEvent('assistant_delta', { agent_id: 'task-explore-1', text: 'sub open partial' })
      runEvent('transport_retry', {
        agent_id: 'task-explore-1', retry: 1, total: 3, wait_ms: 0, error: 'upstream 503',
        drop_finished_thinking: true, drop_attempt_output: true,
      })
      const entry = stream.subagents.value.find((row) => row.agentId === 'task-explore-1')
      expect((entry?.blocks ?? []).some((b) => b.kind === 'assistant' || b.kind === 'thinking')).toBe(false)

      runEvent('subagent_ended', { agent_id: 'task-explore-1', agent_type: 'explore', task_id: 'task-explore-1', status: 'ok', execution_id: 'exec-1' })
      runEvent('turn_completed', { text: 'done' })
      await pendingSend
    } finally {
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

// The composable holds live network resources — a send socket, a session
// observer, an in-flight AbortController and two clocks. A view that unmounts
// keeps no keep-alive route, so ending its scope must close all of them.
describe('the stream releases what it holds', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('closes the session observer when its scope ends', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const scope = effectScope()
      const stream = scope.run(() => useChatStream())!
      stream.switchToSession('release-me')
      await vi.waitFor(() => {
        expect(FakeChatWebSocket.instances.length).toBeGreaterThan(0)
      })
      const observer = FakeChatWebSocket.instances[FakeChatWebSocket.instances.length - 1]!
      observer.open()
      await vi.waitFor(() => {
        expect(observer.sent.some((frame) => {
          try { return String((JSON.parse(frame) as Record<string, unknown>).op ?? '') === 'bind_session' } catch { return false }
        })).toBe(true)
      })
      scope.stop()
      expect(FakeChatWebSocket.instances.every((ws) => ws.readyState === FakeChatWebSocket.CLOSED)).toBe(true)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('aborts the send it has in flight and can be released twice', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    try {
      const stream = useChatStream()
      const pending = stream.send('hello').catch(() => { /* the release is the point */ })
      const socket = FakeChatWebSocket.instances[0]
      expect(socket).toBeTruthy()
      socket!.open()
      expect(stream.runtimeStatus.value.kind).toBe('working')
      stream.dispose()
      expect(socket!.readyState).toBe(FakeChatWebSocket.CLOSED)
      stream.dispose()
      await pending
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

// A stored tool row whose facts name a not-run drop reason draws nothing on
// any timeline; every other reason stays a visible row.
describe('isHiddenRunRow', () => {
  const rowWithReason = (reason: string) => ({
    cardFacts: { v: 1, tool: 'shell', status: 'not_run', reason },
  })

  it('drops the steer-preempted row', () => {
    expect(isHiddenRunRow(rowWithReason('steer_preempted'))).toBe(true)
  })

  it('drops the rejection-stopped row', () => {
    expect(isHiddenRunRow(rowWithReason('rejection_stopped'))).toBe(true)
  })

  it('drops the row of a call a cancelled turn never started', () => {
    expect(isHiddenRunRow(rowWithReason('cancelled_before_start'))).toBe(true)
  })

  it('keeps every other row visible', () => {
    expect(isHiddenRunRow(rowWithReason('other'))).toBe(false)
    expect(isHiddenRunRow({})).toBe(false)
  })
})

// A batch execution's state is the engine's own fact, published as it moves.
// The conversation files those frames where the page showing the execution
// reads them, so the page draws the state it was sent instead of asking the
// task on a clock — and a page that opens mid-run is handed the same state by
// the snapshot its socket binds with.
describe('batch execution frames', () => {
  function execution(sessionId: string, id: string, sequence: number, payload: Record<string, unknown>) {
    return {
      op: 'run_event',
      data: {
        id,
        sequence,
        type: 'batch_execution',
        run_id: 'run-batch',
        session_id: sessionId,
        created_at: '2026-10-28T00:00:01.000Z',
        payload: { task_id: 'tsk-1', session_id: sessionId, seq: 1, ...payload },
      },
    }
  }

  it('files the execution state it is sent, live and replayed', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const chatMessagesSpy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const sessionModeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const sessionId = 'web-batch-state'
    try {
      const stream = useChatStream()
      stream.switchToSession(sessionId)
      // Opening a conversation opens its observation socket, which binds the
      // session and replays what the conversation already holds.
      const observer = FakeChatWebSocket.instances[0]
      expect(observer).toBeTruthy()
      observer.open()
      expect(JSON.parse(observer.sent[0] ?? '{}')).toMatchObject({ op: 'bind_session', session_id: sessionId })
      observer.message({ op: 'session_bound', session_id: sessionId, high_water: 8 })
      expect(sessionBindCount(sessionId)).toBe(1)

      // The run started: the execution is running, and the page is told.
      observer.message(execution(sessionId, 'evt-b1', 1, { status: 'running', started_at: 1760000000 }))
      expect(liveBatchExecution(sessionId)).toMatchObject({
        taskId: 'tsk-1',
        sessionId,
        seq: 1,
        status: 'running',
        startedAt: 1760000000,
        finishedAt: 0,
      })

      // Stopped, then continued: the same execution moves again, and the
      // later frame is the state.
      observer.message(execution(sessionId, 'evt-b2', 2, { status: 'stopped', started_at: 1760000000, finished_at: 1760000030 }))
      expect(liveBatchExecution(sessionId)).toMatchObject({ status: 'stopped', finishedAt: 1760000030 })
      observer.message(execution(sessionId, 'evt-b3', 3, { status: 'running', started_at: 1760000040 }))
      expect(liveBatchExecution(sessionId)).toMatchObject({ status: 'running', startedAt: 1760000040, finishedAt: 0 })
      observer.message(execution(sessionId, 'evt-b4', 4, { status: 'completed', started_at: 1760000040, finished_at: 1760000100 }))
      expect(liveBatchExecution(sessionId)).toMatchObject({ status: 'completed', finishedAt: 1760000100 })

      // A replay of the same frame states what is already known; an older one
      // that lands after it must not walk the execution backwards.
      observer.message(execution(sessionId, 'evt-b4', 4, { status: 'completed', started_at: 1760000040, finished_at: 1760000100 }))
      observer.message(execution(sessionId, 'evt-b1', 1, { status: 'running', started_at: 1760000000 }))
      expect(liveBatchExecution(sessionId)).toMatchObject({ status: 'completed' })

      // A failed ending carries why, for the surface that reports it.
      observer.message(execution(sessionId, 'evt-b5', 5, {
        status: 'failed',
        started_at: 1760000040,
        finished_at: 1760000110,
        error_code: 'rate_limit',
        error_text: 'the provider refused the request',
      }))
      expect(liveBatchExecution(sessionId)).toMatchObject({
        status: 'failed',
        errorCode: 'rate_limit',
        errorText: 'the provider refused the request',
      })

      // A reconnect counts again: the page's own catch-up signal.
      observer.message({ op: 'session_bound', session_id: sessionId, high_water: 20 })
      expect(sessionBindCount(sessionId)).toBe(2)
      expect(stream.sessionId.value).toBe(sessionId)
    } finally {
      chatMessagesSpy.mockRestore()
      sessionModeSpy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

// A conversation's observation socket is the only thing carrying its live
// state: a run that moves, an answer still being written. When the line drops,
// the page keeps drawing the last frame it received — so the stream says what
// the line is doing, and re-opens it with a wait that grows, rather than
// knocking every half second at a gateway that is down.
describe('a conversation whose observation socket dropped', () => {
  function observerSpies(sessionId: string) {
    return [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId, nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId, records: [] }),
    ]
  }

  /**
   * The socket this stream is observing through right now: the newest one
   * whose bind names this conversation. The tests' streams share one static
   * list and the ones earlier tests left behind re-open on their own clock, so
   * the conversation — not the position in the list — is what names a socket.
   */
  function activeObserver(): FakeChatWebSocket {
    const mine: FakeChatWebSocket[] = []
    for (const candidate of FakeChatWebSocket.instances) {
      candidate.open()
      const frame = JSON.parse(candidate.sent[0] ?? '{}') as Record<string, unknown>
      if (frame.op === 'bind_session' && frame.session_id === 'web-line-1') mine.push(candidate)
    }
    const newest = mine[mine.length - 1]
    if (!newest) throw new Error('this conversation has no observation socket')
    return newest
  }

  it('says when it is reconnecting, waits longer each failure, and says when it is offline', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = observerSpies('web-line-1')
    try {
      const stream = useChatStream()
      stream.switchToSession('web-line-1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const first = FakeChatWebSocket.instances[0]
      first.open()
      // Nothing has gone wrong yet, before the socket has said anything.
      expect(stream.liveState.value).toBe('live')
      first.message({ op: 'session_bound', session_id: 'web-line-1' })
      expect(stream.liveState.value).toBe('live')

      vi.useFakeTimers()
      // The line drops: the page is told, one re-open is scheduled (never two
      // stacked), and it waits half a second.
      first.close()
      expect(stream.liveState.value).toBe('reconnecting')
      expect(vi.getTimerCount()).toBe(1)
      const created = FakeChatWebSocket.instances.length
      await vi.advanceTimersByTimeAsync(499)
      expect(FakeChatWebSocket.instances.length).toBe(created)
      await vi.advanceTimersByTimeAsync(1)
      expect(FakeChatWebSocket.instances.length).toBeGreaterThan(created)

      // A re-open that closes again without a frame is a second failure: the
      // wait doubles, so a gateway that stays down is knocked half as often.
      activeObserver().close()
      expect(stream.liveState.value).toBe('reconnecting')
      await vi.advanceTimersByTimeAsync(999)
      expect(vi.getTimerCount()).toBe(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(vi.getTimerCount()).toBe(0)

      // Three failures in a row: nothing is reconnecting any more, and the
      // page stops promising that it is. The wait grows again with it.
      activeObserver().close()
      expect(stream.liveState.value).toBe('offline')
      await vi.advanceTimersByTimeAsync(1999)
      expect(vi.getTimerCount()).toBe(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(vi.getTimerCount()).toBe(0)

      // Frames arrive again: the line is live, and the next drop starts over
      // at the shortest wait rather than wherever the backoff had climbed to.
      const recovered = activeObserver()
      recovered.message({ op: 'session_bound', session_id: 'web-line-1' })
      expect(stream.liveState.value).toBe('live')
      recovered.close()
      expect(stream.liveState.value).toBe('reconnecting')
      await vi.advanceTimersByTimeAsync(499)
      expect(vi.getTimerCount()).toBe(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(vi.getTimerCount()).toBe(0)
    } finally {
      vi.useRealTimers()
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  // A socket the page closes itself says nothing about the line: replacing it
  // (a rebind after an answer) must not flash "reconnecting" on every page
  // that draws the conversation.
  it('does not read a rebind as a connection that dropped', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = observerSpies('web-line-2')
    try {
      const stream = useChatStream()
      stream.switchToSession('web-line-2')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]
      observer.open()
      observer.message({ op: 'session_bound', session_id: 'web-line-2' })
      expect(stream.liveState.value).toBe('live')

      vi.useFakeTimers()
      stream.rebindSessionObserver()
      expect(stream.liveState.value).toBe('live')
      // No re-open was scheduled: the rebind's own socket is already there.
      await vi.advanceTimersByTimeAsync(60_000)
      expect(FakeChatWebSocket.instances).toHaveLength(2)
      expect(stream.liveState.value).toBe('live')
    } finally {
      vi.useRealTimers()
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

/**
 * A peer message held for the person is live state of the same kind as a
 * pending continuation (plan 200 §3): the binding's snapshot says what is
 * waiting, the two run-less events change it, and the replay that overlaps the
 * binding changes nothing. The banner and the drawer read the same list.
 */
describe('held peer messages', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function observerEvent(socket: FakeChatWebSocket, id: string, sequence: number, type: string, payload: Record<string, unknown>) {
    socket.message({
      op: 'run_event',
      data: { id, sequence, type, run_id: '', session_id: 's1', created_at: '2026-09-30T23:00:00Z', payload },
    })
  }

  function heldPayload(overrides: Record<string, unknown> = {}) {
    return {
      msg_id: 'm1',
      from_name: 'forebrain-harness-28',
      preview: 'are you still editing open.go?',
      cause: 'mode-mismatch',
      held_at_ms: 1_793_000_000_000,
      peer_mark: '28',
      peer_tone: 1,
      ...overrides,
    }
  }

  it('shows what the binding reports, follows the hold and the settlement, and ignores the replay', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
      vi.spyOn(forebrainApi, 'peersDirectory').mockResolvedValue({
        held: [], files: [], sameTree: [], other: [], otherTotal: 0,
      }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()

      observer.message({
        op: 'session_bound',
        session_id: 's1',
        data: {
          cursor: 0,
          high_water: 5,
          peer_held: [{ msg_id: 'm0', from_name: 'forebrain-harness-a3', preview: 'earlier', cause: 'hold-all', held_at_ms: 1, peer_mark: 'a3', peer_tone: 0 }],
        },
      })
      expect(stream.heldPeers.value).toHaveLength(1)
      expect(stream.heldPeers.value[0]).toMatchObject({ msgId: 'm0', fromName: 'forebrain-harness-a3', mark: 'a3', tone: 0 })

      // The replay up to the binding's high water is already accounted for.
      observerEvent(observer, 'evt-replayed', 4, 'peer_message_held', heldPayload({ msg_id: 'm-replayed' }))
      expect(stream.heldPeers.value.map((row) => row.msgId)).toEqual(['m0'])

      // A new hold joins the list; the settlement of one leaves the other.
      observerEvent(observer, 'evt-held', 6, 'peer_message_held', heldPayload())
      expect(stream.heldPeers.value.map((row) => row.msgId)).toEqual(['m0', 'm1'])
      observerEvent(observer, 'evt-settled', 7, 'peer_message_settled', { msg_id: 'm0', outcome: 'denied' })
      expect(stream.heldPeers.value.map((row) => row.msgId)).toEqual(['m1'])
      expect(stream.heldPeers.value[0]).toMatchObject({ fromName: 'forebrain-harness-28', mark: '28', tone: 1 })

      // A repeated event changes nothing.
      observerEvent(observer, 'evt-held', 6, 'peer_message_held', heldPayload())
      expect(stream.heldPeers.value).toHaveLength(1)
      stream.dispose()
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('draws a delivered peer letter with the sender the engine named', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
      vi.spyOn(forebrainApi, 'peersDirectory').mockResolvedValue({
        held: [], files: [], sameTree: [], other: [], otherTotal: 0,
      }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 0 } })

      observerEvent(observer, 'evt-delivered', 3, 'input_delivered', {
        text: '<cross-session-message from-name="forebrain-harness-28">are you still editing open.go?</cross-session-message>',
        origin: 'peer',
        from_name: 'forebrain-harness-28',
        peer_mark: '28',
        peer_tone: 1,
        // The words inside the envelope, read by the engine: the card draws
        // this, never the markup `text` carries (plan 246 §3.4).
        peer_body: 'are you still editing open.go?',
      })
      const letter = stream.messages.value.find((message) => message.origin === 'peer')
      expect(letter).toMatchObject({
        role: 'user',
        peerFromName: 'forebrain-harness-28',
        peerBody: 'are you still editing open.go?',
        peerMark: '28',
        peerTone: 1,
      })

      // A delivery the engine did not mark as a peer stays the reader's own.
      observerEvent(observer, 'evt-steer', 4, 'input_delivered', { text: 'actually, do this instead' })
      const steer = stream.messages.value.find((message) => message.content === 'actually, do this instead')
      expect(steer?.origin).toBeUndefined()
      expect(steer?.peerFromName).toBeUndefined()
      stream.dispose()
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})


// The same-tree roster is live only where a surface asked for it (plan 466): the
// app-server's webview turns it on, and then every bind reads the directory once
// and every peer_tree_event reads it again. The web chat leaves it off, so its
// requests are unchanged.
describe('useChatStream peer tree live read', () => {
  async function openBoundStream(live: boolean) {
    FakeChatWebSocket.instances = []
    const stream = useChatStream()
    if (live) stream.setPeerTreeLive(true)
    stream.switchToSession('s1')
    await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
    const observer = FakeChatWebSocket.instances[0]!
    observer.open()
    return { stream, observer }
  }

  it('reads the roster on every bind and on every change, and not for another session', async () => {
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const reads = vi.spyOn(forebrainApi, 'peersDirectory').mockResolvedValue({
      held: [], files: [], sameTree: [], other: [], otherTotal: 0,
    })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const { stream, observer } = await openBoundStream(true)

      const beforeBind = reads.mock.calls.length
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 0 } })
      await vi.waitFor(() => expect(reads.mock.calls.length).toBe(beforeBind + 1))

      // A change in the directory this conversation works in: read again.
      observer.message({ op: 'peer_tree_event', session_id: 's1' })
      await vi.waitFor(() => expect(reads.mock.calls.length).toBe(beforeBind + 2))

      // A change reported for a conversation this page is not showing is not
      // its tree: nothing is read.
      observer.message({ op: 'peer_tree_event', session_id: 's-other' })
      await new Promise((resolve) => setTimeout(resolve, 20))
      expect(reads.mock.calls.length).toBe(beforeBind + 2)

      // Switched off — the web chat's setting — and nothing is read at all.
      stream.setPeerTreeLive(false)
      const beforeOff = reads.mock.calls.length
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 0 } })
      observer.message({ op: 'peer_tree_event', session_id: 's1' })
      await new Promise((resolve) => setTimeout(resolve, 20))
      expect(reads.mock.calls.length).toBe(beforeOff)
      stream.dispose()
    } finally {
      for (const spy of spies) spy.mockRestore()
      reads.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('makes no read at all while the live read is off', async () => {
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const reads = vi.spyOn(forebrainApi, 'peersDirectory').mockResolvedValue({
      held: [], files: [], sameTree: [], other: [], otherTotal: 0,
    })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    try {
      const { stream, observer } = await openBoundStream(false)
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 0 } })
      observer.message({ op: 'peer_tree_event', session_id: 's1' })
      await new Promise((resolve) => setTimeout(resolve, 20))
      expect(reads.mock.calls.length).toBe(0)
      stream.dispose()
    } finally {
      for (const spy of spies) spy.mockRestore()
      reads.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

/**
 * One user prompt owns one conversation turn (plan 563): a peer letter, a
 * delivery note and a process exit note are rows of a turn rather than prompt
 * boundaries of their own, so every row that can start or continue a turn has
 * to say which it does — on the reload, on the live delivery, and on the
 * process wake that opens a turn before its assistant host exists.
 */
describe('conversation turn boundaries (plan 563)', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  type Rows = Parameters<typeof conversationFromTranscript>[0]

  const peerRow = (extra: Record<string, unknown>) => ({
    role: 'user', content: 'letter', origin: 'peer', peerFromName: 'reviewer', peerBody: 'letter', ...extra,
  })
  const receiptRow = (extra: Record<string, unknown>) => ({
    role: 'user', content: 'delivery note', origin: 'peer_status', peerReceipts: [{ name: 'x', status: 'delivered', mark: 'x', tone: 0 }], ...extra,
  })
  const processRow = (extra: Record<string, unknown>) => ({
    role: 'user', content: 'note', origin: 'process', processExitBody: '`job` exited', processExitFailed: false, ...extra,
  })

  it('marks a same-run peer letter as a continuation and another run as a new implicit turn on reload', () => {
    const conversation = conversationFromTranscript([
      { id: 'u1', rowId: 1, role: 'user', content: 'redesign the cards' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'checking', runId: 'r1' },
      peerRow({ id: 'p1', rowId: 3, runId: 'r1' }),
      { id: 'a2', rowId: 4, role: 'assistant', content: 'the answer', runId: 'r1' },
      peerRow({ id: 'p2', rowId: 5, runId: 'r2' }),
      { id: 'a3', rowId: 6, role: 'assistant', content: 'woken', runId: 'r2' },
    ] as unknown as Rows)
    expect(conversation.map((message) => [message.id, message.beginsConversationTurn])).toEqual([
      ['u1', undefined],
      ['a1', undefined],
      ['p1', false],
      ['a2', undefined],
      ['p2', true],
      ['a3', undefined],
    ])
  })

  it('keeps a runless legacy row with the open turn, a runless receipt in place, and a runless process note after a closed turn as a new one', () => {
    const conversation = conversationFromTranscript([
      { id: 'u1', rowId: 1, role: 'user', content: 'run the job' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'started', runId: 'r1' },
      peerRow({ id: 'p1', rowId: 3 }),
      receiptRow({ id: 'd1', rowId: 4 }),
      { id: 'w1', rowId: 5, role: 'worked', content: '', runId: 'r1', runFinishedAt: '2026-12-22T08:00:00Z', workedDurationMs: 1200 },
      processRow({ id: 'x1', rowId: 6 }),
      { id: 'a2', rowId: 7, role: 'assistant', content: 'checked the log', runId: 'r2' },
    ] as unknown as Rows)
    expect(conversation.map((message) => [message.id, message.beginsConversationTurn])).toEqual([
      ['u1', undefined],
      ['a1', undefined],
      ['p1', false],
      ['d1', false],
      ['w1', undefined],
      ['x1', true],
      ['a2', undefined],
    ])
  })

  it('keeps a same-run delivery note and a same-run process note on the turn that failed or was cancelled', () => {
    const conversation = conversationFromTranscript([
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'working', runId: 'r1' },
      { id: 'e1', rowId: 3, role: 'assistant', content: '', runId: 'r1', error: 'boom' },
      receiptRow({ id: 'd1', rowId: 4, runId: 'r1' }),
      processRow({ id: 'x1', rowId: 5, runId: 'r1' }),
      // A later run's note is a new implicit turn whatever ended the last one.
      processRow({ id: 'x2', rowId: 6, runId: 'r2' }),
    ] as unknown as Rows)
    expect(conversation.map((message) => [message.id, message.beginsConversationTurn])).toEqual([
      ['u1', undefined],
      ['a1', undefined],
      ['d1', false],
      ['x1', false],
      ['x2', true],
    ])
  })

  it('marks a peer letter delivered into the running turn as a continuation on the live path', async () => {
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    FakeChatWebSocket.instances = []
    const stream = useChatStream()
    try {
      stream.sessionId.value = 'live-boundary'
      const pending = stream.send('run the tests')
      const socket = FakeChatWebSocket.instances[0]!
      socket.open()
      const event = (id: string, sequence: number, runId: string, type: string, payload: Record<string, unknown>) => socket.message({
        op: 'run_event',
        data: { id, sequence, type, run_id: runId, session_id: 'live-boundary', created_at: `2026-06-14T00:00:0${sequence}.000Z`, payload },
      })
      event('evt-turn', 0, 'run-boundary', 'turn_started', {})
      event('evt-1', 1, 'run-boundary', 'assistant_delta', { text: 'checking' })
      event('evt-2', 2, 'run-boundary', 'input_delivered', {
        text: 'peer letter', origin: 'peer', fromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: 'peer letter',
      })
      const letter = stream.messages.value.find((message) => message.origin === 'peer')
      expect(letter?.runId).toBe('run-boundary')
      expect(letter?.beginsConversationTurn).toBe(false)

      // A delivery of another run while this page's own run is the one in
      // hand: it is not this run's work, so it opens a turn of its own.
      event('evt-3', 3, 'run-other', 'input_delivered', {
        text: 'other letter', origin: 'peer', fromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: 'other letter',
      })
      const other = stream.messages.value.find((message) => message.id === 'user-delivered-evt-3')
      expect(other?.beginsConversationTurn).toBe(true)
      expect(other?.runId).toBe('run-other')

      event('evt-done', 4, 'run-boundary', 'turn_completed', { text: 'done' })
      socket.message({ op: 'run_completed', request_id: 'req-probe', run_id: 'run-boundary', data: { text: 'done' } })
      await pending
    } finally {
      stream.dispose()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('distinguishes an empty observer host from prompt, send-owned and visible run context', () => {
    const host: ChatMessage = { id: 'host', role: 'assistant', content: '', runId: 'r2', blocks: [] }
    expect(continuesLiveActivityTurn([host], 'r2')).toBe(false)
    expect(continuesLiveActivityTurn([host], 'r2', true)).toBe(true)
    expect(continuesLiveActivityTurn([
      { id: 'prompt', role: 'user', content: 'before the first token', runId: 'r2' },
      host,
    ], 'r2')).toBe(true)
    expect(continuesLiveActivityTurn([
      { ...host, blocks: [{ kind: 'thinking', text: 'working', open: false, startedAt: 0 }] },
    ], 'r2')).toBe(true)
    expect(continuesLiveActivityTurn([
      { id: 'first-peer', role: 'user', content: '', origin: 'peer', runId: 'r2', beginsConversationTurn: true },
      host,
    ], 'r2')).toBe(true)
  })

  it('opens a new turn for an idle observer peer even after turn_started named its run', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const rows = [
      { id: 'u1', rowId: 1, role: 'user', content: 'run the job' },
      { id: 'a1', rowId: 2, role: 'assistant', content: 'previous answer', runId: 'run-1' },
      { id: 'w1', rowId: 3, role: 'worked', content: '', runId: 'run-1', runFinishedAt: '2026-12-16T07:00:00Z', workedDurationMs: 2000 },
    ]
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(rows as never),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 's1', nextCursor: 0, highWater: 5, hasMore: false, schemaVersion: 1, events: [] } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const stream = useChatStream()
    try {
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 5 } })
      const event = (id: string, sequence: number, type: string, payload: Record<string, unknown>) => observer.message({
        op: 'run_event', data: { id, sequence, type, run_id: 'run-peer', session_id: 's1', created_at: '2026-12-16T08:00:00Z', payload },
      })
      event('evt-idle-start', 6, 'turn_started', {})
      event('evt-idle-peer', 7, 'input_delivered', { text: 'letter', origin: 'peer', fromName: 'reviewer', peerBody: 'letter', peerMark: 'rv', peerTone: 1 })
      expect(stream.messages.value.find(message => message.id === 'user-delivered-evt-idle-peer')?.beginsConversationTurn).toBe(true)

      let entries = createConversationTurnProjector().project(stream.messages.value, { activeRunId: 'run-peer' })
      let keys = entries.map(entry => entry.key)
      expect(new Set(keys).size).toBe(keys.length)
      let turns = entries.flatMap(entry => entry.kind === 'turn' ? [entry.turn] : [])
      expect(turns).toHaveLength(2)
      expect(turns[0].segments.some(segment => segment.kind === 'answer')).toBe(true)
      expect(turns[0].activities).toHaveLength(1)

      event('evt-idle-peer-2', 8, 'input_delivered', { text: 'second letter', origin: 'peer', fromName: 'reviewer', peerBody: 'second letter', peerMark: 'rv', peerTone: 1 })
      expect(stream.messages.value.find(message => message.id === 'user-delivered-evt-idle-peer-2')?.beginsConversationTurn).toBe(false)
      entries = createConversationTurnProjector().project(stream.messages.value, { activeRunId: 'run-peer' })
      keys = entries.map(entry => entry.key)
      expect(new Set(keys).size).toBe(keys.length)
      turns = entries.flatMap(entry => entry.kind === 'turn' ? [entry.turn] : [])
      expect(turns).toHaveLength(2)
    } finally {
      stream.dispose()
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('retains the run on the process exit card that wakes an idle conversation and opens a new turn', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spy = vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([])
    const modeSpy = vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' })
    const eventsSpy = vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
      sessionId: 's1', nextCursor: 0, highWater: 5, hasMore: false, schemaVersion: 1, events: [],
    } as never)
    const subSpy = vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] })
    const stream = useChatStream()
    try {
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 5 } })
      observer.message({
        op: 'run_event',
        data: {
          id: 'evt-fired', sequence: 6, type: 'process_exit_fired', run_id: 'run-wake', session_id: 's1',
          created_at: '2026-12-16T08:00:00Z',
          payload: { process_exit_body: '`job` exited', process_exit_failed: false, process_exit_code: 0 },
        },
      })
      expect(stream.messages.value[0]).toMatchObject({
        origin: 'process', runId: 'run-wake', beginsConversationTurn: true, processExitBody: '`job` exited',
      })
    } finally {
      stream.dispose()
      for (const s of [spy, modeSpy, eventsSpy, subSpy]) s.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })

  it('never retracts a settled answer when a process wake arrives on the observer path', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const rows = [
      { id: 'u1', rowId: 1, role: 'user', content: 'run the job' },
      { id: 'a1', rowId: 2, role: 'assistant', content: '开始运行', runId: 'run-1' },
      { id: 'w1', rowId: 3, role: 'worked', content: '', runId: 'run-1', runFinishedAt: '2026-12-16T07:00:00Z', workedDurationMs: 2000 },
    ]
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue(rows as never),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({ sessionId: 's1', nextCursor: 0, highWater: 5, hasMore: false, schemaVersion: 1, events: [] } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    const stream = useChatStream()
    try {
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 5 } })
      observer.message({
        op: 'run_event',
        data: {
          id: 'evt-fired', sequence: 6, type: 'process_exit_fired', run_id: 'run-wake', session_id: 's1',
          created_at: '2026-12-16T08:00:00Z',
          payload: { process_exit_body: '`job` exited', process_exit_failed: false, process_exit_code: 0 },
        },
      })
      const answers = stream.messages.value.filter((message) => message.role === 'assistant')
      expect(answers.map((message) => message.content)).toEqual(['开始运行'])
      expect(stream.messages.value[stream.messages.value.length - 1]).toMatchObject({ origin: 'process', runId: 'run-wake', beginsConversationTurn: true })
    } finally {
      stream.dispose()
      for (const s of spies) s.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})

describe('session output rate (session_rate_updated)', () => {
  function rateFrame(id: string, sequence: number, payload: Record<string, unknown>) {
    return {
      op: 'run_event',
      data: {
        id, sequence, schema_version: 1, type: 'session_rate_updated',
        run_id: 'run-rate', session_id: 's1', created_at: '2026-12-28T08:00:00Z', payload,
      },
    }
  }

  function stubApis(events: unknown[]) {
    const originalWebSocket = globalThis.WebSocket
    FakeChatWebSocket.instances = []
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: events.length, highWater: events.length, hasMore: false, schemaVersion: 1, events,
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
    ]
    return () => {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  }

  it('tracks live WS frames through the real parser, ignores non-positive rates, and resets on session change', async () => {
    const restore = stubApis([])
    const stream = useChatStream()
    try {
      expect(stream.sessionOutputRate.value).toBeNull()
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 0 } })

      const rowsBeforeRate = stream.messages.value.length
      observer.message(rateFrame('evt-rate-1', 1, { output_tokens_per_second: 18.4 }))
      expect(stream.sessionOutputRate.value).toBe(18.4)
      expect(stream.messages.value).toHaveLength(rowsBeforeRate)
      expect(stream.subagents.value).toHaveLength(0)

      observer.message(rateFrame('evt-rate-2', 2, { output_tokens_per_second: 0 }))
      expect(stream.sessionOutputRate.value).toBe(18.4)
      observer.message(rateFrame('evt-rate-3', 3, { output_tokens_per_second: -2 }))
      expect(stream.sessionOutputRate.value).toBe(18.4)

      stream.resetForNewChat()
      expect(stream.sessionOutputRate.value).toBeNull()

      stream.sessionOutputRate.value = 21.2
      stream.switchToSession('other-session')
      expect(stream.sessionOutputRate.value).toBeNull()
    } finally {
      stream.dispose()
      restore()
    }
  })

  it('restores the last rate from sessionEvents replay (camelCase payload)', async () => {
    const restore = stubApis([
      { id: 'evt-old-rate', sequence: 1, schemaVersion: 1, sessionId: 's1', runId: 'run-rate', type: 'session_rate_updated', createdAt: '2026-12-28T07:00:00Z', payload: { outputTokensPerSecond: 11.1 } },
      { id: 'evt-new-rate', sequence: 2, schemaVersion: 1, sessionId: 's1', runId: 'run-rate', type: 'session_rate_updated', createdAt: '2026-12-28T07:00:01Z', payload: { outputTokensPerSecond: 18.4 } },
    ])
    const stream = useChatStream()
    try {
      stream.sessionId.value = 's1'
      await stream.loadMessages('s1')
      expect(stream.sessionOutputRate.value).toBe(18.4)
      expect(stream.messages.value).toHaveLength(0)
      expect(stream.subagents.value).toHaveLength(0)
    } finally {
      stream.dispose()
      restore()
    }
  })

  it('applies a live rate that arrived during history load after the older replayed rate', async () => {
    const restore = stubApis([])
    let resolveEvents!: (value: unknown) => void
    const pending = new Promise((resolve) => { resolveEvents = resolve })
    vi.spyOn(forebrainApi, 'sessionEvents').mockReturnValueOnce(pending as never)
    const stream = useChatStream()
    try {
      stream.sessionId.value = 's1'
      const load = stream.loadMessages('s1')
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()
      observer.message({ op: 'session_bound', session_id: 's1', data: { cursor: 0, high_water: 5 } })

      observer.message(rateFrame('evt-rate-live', 5, { output_tokens_per_second: 22.0 }))

      resolveEvents({
        sessionId: 's1',
        nextCursor: 5,
        highWater: 5,
        hasMore: false,
        schemaVersion: 1,
        events: [
          { id: 'evt-rate-hist', sequence: 2, schemaVersion: 1, sessionId: 's1', runId: 'run-rate', type: 'session_rate_updated', createdAt: '2026-12-28T07:00:00Z', payload: { outputTokensPerSecond: 10.0 } },
        ],
      })
      await load
      await nextTick()

      expect(stream.sessionOutputRate.value).toBe(22.0)
      expect(stream.messages.value.some((m) => String(m.id).startsWith('assistant-run-events-'))).toBe(false)
      expect(stream.messages.value).toHaveLength(0)
      expect(stream.subagents.value).toHaveLength(0)
    } finally {
      stream.dispose()
      restore()
    }
  })
})

/**
 * The conversation's running background processes are live state of the same
 * kind as a held peer message (plan 654): the binding's snapshot restores them
 * through the real parser — snake_case rows included — every processes_event
 * for this session updates them, and an empty list hides the banner.
 */
describe('background processes banner state', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  function processRow(overrides: Record<string, unknown> = {}) {
    return {
      id: 7,
      pid: 4242,
      command: 'npm run dev',
      work_dir: '/work/app',
      session: 's1',
      log: '/state/process/7.log',
      running: true,
      started_ms: 1_700_000_000_000,
      exit_code: 0,
      exit_signal: 0,
      log_bytes: 2048,
      ...overrides,
    }
  }

  it('restores the bind snapshot, follows live events for this session only, and hides on empty', async () => {
    FakeChatWebSocket.instances = []
    const originalWebSocket = globalThis.WebSocket
    Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: FakeChatWebSocket })
    const spies = [
      vi.spyOn(forebrainApi, 'chatMessages').mockResolvedValue([]),
      vi.spyOn(forebrainApi, 'sessionMode').mockResolvedValue({ mode: 'agent', phase: '' }),
      vi.spyOn(forebrainApi, 'sessionEvents').mockResolvedValue({
        sessionId: 's1', nextCursor: 0, highWater: 0, hasMore: false, schemaVersion: 1, events: [],
      } as never),
      vi.spyOn(forebrainApi, 'sessionSubagentHistory').mockResolvedValue({ sessionId: 's1', records: [] }),
      vi.spyOn(forebrainApi, 'peersDirectory').mockResolvedValue({
        held: [], files: [], sameTree: [], other: [], otherTotal: 0,
      }),
    ]
    try {
      const stream = useChatStream()
      stream.switchToSession('s1')
      await vi.waitFor(() => expect(stream.historyLoading.value).toBe(false))
      const observer = FakeChatWebSocket.instances[0]!
      observer.open()

      // F2: the bind frame carries snake_case rows with no auto-continues at
      // all, and the real parser must project them — a parser that only reads
      // its named fields would drop them and the banner would vanish on every
      // reload.
      const boundFrame = {
        op: 'session_bound',
        session_id: 's1',
        data: { cursor: 0, high_water: 5, processes: [processRow()] },
      }
      const parsed = parseForebrainSessionBoundMessage(boundFrame)
      expect(parsed?.processes).toHaveLength(1)
      expect(parsed?.processes?.[0]).toMatchObject({ id: 7, workDir: '/work/app', startedMs: 1_700_000_000_000, session: 's1' })
      observer.message(boundFrame)
      expect(stream.backgroundProcesses.value).toHaveLength(1)
      expect(stream.backgroundProcesses.value[0]).toMatchObject({ id: 7, command: 'npm run dev', running: true, logBytes: 2048 })

      // A live event for this session replaces the rows.
      observer.message({
        op: 'processes_event',
        session_id: 's1',
        data: { processes: [processRow(), processRow({ id: 8, pid: 4243, command: 'sleep 30' })] },
      })
      expect(stream.backgroundProcesses.value.map((row) => row.id)).toEqual([7, 8])

      // Another conversation's event never touches this page's banner.
      observer.message({ op: 'processes_event', session_id: 'other-session', data: { processes: [] } })
      expect(stream.backgroundProcesses.value).toHaveLength(2)

      // The empty list is what hides the banner after the last exit.
      observer.message({ op: 'processes_event', session_id: 's1', data: { processes: [] } })
      expect(stream.backgroundProcesses.value).toHaveLength(0)

      // A reconnect's bind restores the snapshot again (the reload path).
      observer.message(boundFrame)
      expect(stream.backgroundProcesses.value).toHaveLength(1)

      // Entering another conversation clears the banner before its own bind.
      stream.switchToSession('s2')
      expect(stream.backgroundProcesses.value).toHaveLength(0)
      stream.dispose()
    } finally {
      for (const spy of spies) spy.mockRestore()
      Object.defineProperty(globalThis, 'WebSocket', { configurable: true, writable: true, value: originalWebSocket })
    }
  })
})
