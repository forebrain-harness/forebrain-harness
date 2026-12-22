import { describe, expect, it } from 'vitest'
import { createConversationTurnProjector, deliverablesForConversationTurn, type ConversationTurn, type TurnActivity } from './conversationTurns'
import type { ChatMessage, TimelineBlock } from '@/composables/useChatStream'
import type { ArtifactView } from '@/lib/artifacts'

const user = (extra: Partial<ChatMessage> = {}): ChatMessage => ({
  id: 'u1', rowId: 1, role: 'user', content: 'redesign the cards', ...extra,
})
const assistant = (extra: Partial<ChatMessage> = {}): ChatMessage => ({
  id: 'a1', rowId: 2, role: 'assistant', content: '', ...extra,
})
const prose = (text: string): TimelineBlock => ({ kind: 'assistant', id: `as-${text}`, text, open: false })
const thinking = (): TimelineBlock => ({ kind: 'thinking', id: 't1', text: 'think', open: false, startedAt: 0, durationMs: 100 })
const errorBlock = (text = 'boom'): TimelineBlock => ({ kind: 'error', id: 'e1', text })

function turnsOf(entries: ReturnType<ReturnType<typeof createConversationTurnProjector>['project']>): ConversationTurn[] {
  return entries.flatMap((entry) => (entry.kind === 'turn' ? [entry.turn] : []))
}

function foldCount(turn: ConversationTurn): number {
  return turn.segments.filter((segment) => segment.kind === 'fold').length
}

function activitiesOfKind(turn: ConversationTurn, kind: TurnActivity['kind']): TurnActivity[] {
  return turn.activities.filter((activity) => activity.kind === kind)
}

describe('conversation turn projector (plan 563)', () => {
  it('keeps a successful plain prompt→answer as one turn with no fold and only the answer outside', () => {
    const projector = createConversationTurnProjector()
    const entries = projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', content: '最终答复', completedNormally: true, blocks: [prose('最终答复')] }),
    ])
    expect(entries.map((entry) => entry.kind)).toEqual(['prompt', 'turn'])
    const [turn] = turnsOf(entries)
    expect(foldCount(turn)).toBe(0)
    expect(turn.segments.map((segment) => segment.kind)).toEqual(['answer'])
    expect(turn.live).toBe(false)
    expect(turn.answerOwner?.id).toBe('a1')
  })

  it('folds every activity of one prompt into one turn: thinking, intermediate prose, peer letter, diff, answer outside', () => {
    const projector = createConversationTurnProjector()
    const turn = turnsOf(projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', content: '中间汇报', blocks: [thinking(), prose('中间汇报')] }),
      { id: 'p1', rowId: 3, role: 'user', origin: 'peer', content: '', peerFromName: 'reviewer', peerBody: '评审意见', runId: 'r1', beginsConversationTurn: false },
      assistant({
        id: 'a2', rowId: 4, runId: 'r1', content: '最终答复', completedNormally: true, workedDurationMs: 12000,
        blocks: [prose('最终答复')],
        turnDiffs: [{ path: '/repo/a.vue', status: 'updated', added: 2, deleted: 1 }],
      }),
    ]))[0]
    expect(foldCount(turn)).toBe(1)
    const answers = turn.segments.filter((segment) => segment.kind === 'answer')
    expect(answers).toHaveLength(1)
    expect(answers[0].kind === 'answer' && answers[0].block.kind === 'block' && answers[0].block.block.kind === 'assistant'
      && (answers[0].block.block.kind === 'assistant' ? answers[0].block.block.text : '')).toBe('最终答复')
    const fold = turn.segments.find((segment) => segment.kind === 'fold')
    const items = fold?.kind === 'fold' ? fold.runs.flatMap((run) => run.items) : []
    expect(items.some((item) => item.kind === 'peer')).toBe(true)
    expect(items.some((item) => item.kind === 'turn-diff')).toBe(true)
    // The fold names the second assistant prose as its answer — the surface
    // skips `fold.answer` while drawing the runs — so only the intermediate
    // prose is drawn on the line.
    const foldAnswer = fold?.kind === 'fold' ? fold.answer : null
    expect(foldAnswer?.kind === 'block' && foldAnswer.block.kind === 'assistant' && foldAnswer.block.text === '最终答复').toBe(true)
    expect(items.some((item) => item.kind === 'block' && item.block.kind === 'assistant' && item.block.text === '中间汇报')).toBe(true)
  })

  it('keeps a same-run peer letter and two assistant messages in one turn', () => {
    const projector = createConversationTurnProjector()
    const entries = projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', blocks: [prose('中间')] }),
      { id: 'p1', rowId: 3, role: 'user', origin: 'peer', content: '', peerBody: 'note', runId: 'r1', beginsConversationTurn: false },
      assistant({ id: 'a2', rowId: 4, runId: 'r1', content: '最终答复', completedNormally: true, blocks: [prose('最终答复')] }),
    ])
    expect(turnsOf(entries)).toHaveLength(1)
    expect(foldCount(turnsOf(entries)[0])).toBe(1)
  })

  it('opens a new implicit turn when a process wake arrives after a settled answer, without retracting that answer', () => {
    const projector = createConversationTurnProjector()
    const entries = projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', content: 'job started', completedNormally: true, runFinishedAt: '2026-12-22T08:00:00Z', blocks: [prose('job started')] }),
      { id: 'x1', rowId: 3, role: 'user', origin: 'process', content: 'note', processExitBody: '`job` exited', runId: 'r2', beginsConversationTurn: true },
      assistant({ id: 'a2', rowId: 4, runId: 'r2', content: 'checked', completedNormally: true, blocks: [prose('checked')] }),
    ])
    expect(entries.map((entry) => entry.kind)).toEqual(['prompt', 'turn', 'turn'])
    const [first, second] = turnsOf(entries)
    expect(first.segments.some((segment) => segment.kind === 'answer')).toBe(true)
    expect(foldCount(first)).toBe(0)
    expect(foldCount(second)).toBe(1)
    expect(activitiesOfKind(second, 'process-exit')).toHaveLength(1)
    expect(second.segments.some((segment) => segment.kind === 'answer')).toBe(true)
  })

  it('marks the latest turn live from the observer’s active run without isStreaming, and never an older one', () => {
    const projector = createConversationTurnProjector()
    const messages: ChatMessage[] = [
      user(),
      assistant({ id: 'a1', runId: 'r1', blocks: [prose('older')] }),
      user({ id: 'u2', rowId: 3, content: 'second prompt' }),
      assistant({ id: 'a2', rowId: 4, runId: 'r2', blocks: [prose('working')] }),
    ]
    const entries = projector.project(messages, { activeRunId: 'r2' })
    const turns = turnsOf(entries)
    expect(turns[0].live).toBe(false)
    expect(turns[1].live).toBe(true)
    // The older, unfinished turns are not perpetually live.
    expect(turnsOf(projector.project(messages, {})).map((turn) => turn.live)).toEqual([false, false])
    // A finished run is settled even while named as active.
    const settled = messages.map((message, index) => index === 3 ? { ...message, runFinishedAt: '2026-12-22T09:00:00Z' } : message)
    expect(turnsOf(projector.project(settled, { activeRunId: 'r2' })).map((turn) => turn.live)).toEqual([false, false])
  })

  it('promotes no answer while a turn is live, in failure, or after a cancellation', () => {
    const projector = createConversationTurnProjector()
    const streaming = turnsOf(projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', blocks: [thinking(), prose('中间汇报')] }),
    ], { isStreaming: true }))[0]
    expect(streaming.live).toBe(true)
    expect(streaming.segments.some((segment) => segment.kind === 'answer')).toBe(false)
    expect(foldCount(streaming)).toBe(1)

    const failed = turnsOf(projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', completedNormally: false, blocks: [prose('中间汇报'), errorBlock()] }),
    ]))[0]
    expect(failed.failed).toBe(true)
    expect(failed.segments.some((segment) => segment.kind === 'answer')).toBe(false)
    const failedItems = failed.segments.find((segment) => segment.kind === 'fold')
    expect(failedItems?.kind === 'fold' && failedItems.runs.flatMap((run) => run.items)
      .some((item) => item.kind === 'block' && item.block.kind === 'assistant' && item.block.text === '中间汇报')).toBe(true)

    // A cancelled run with no prose keeps its localized placeholder as a quiet
    // lifecycle notice activity, never as answer text.
    const cancelled = turnsOf(projector.project([
      user(),
      assistant({ id: 'a1', runId: 'r1', completedNormally: false, content: '已取消' }),
    ]))[0]
    expect(cancelled.segments.some((segment) => segment.kind === 'answer')).toBe(false)
    expect(foldCount(cancelled)).toBe(1)
    const notice = activitiesOfKind(cancelled, 'notice')[0]
    expect(notice && notice.kind === 'notice' ? notice.text : '').toBe('已取消')
  })

  it('adds the latest plan update and the turn diff as typed activities in message order', () => {
    const projector = createConversationTurnProjector()
    const turn = turnsOf(projector.project([
      user(),
      assistant({
        id: 'a1', runId: 'r1', completedNormally: true,
        blocks: [thinking(), prose('answer')],
        planUpdates: [
          { title: 'old', items: [] },
          { title: 'now', items: [] },
        ],
        planBlocks: [{ plan: { question: 'q', steps: [] } as never }],
        turnDiffs: [{ path: '/repo/a.vue', status: 'updated', added: 1, deleted: 0 }],
      }),
    ]))[0]
    expect(turn.activities.map((activity) => activity.kind)).toEqual([
      'execution-plan', 'plan-update', 'block', 'block', 'turn-diff',
    ])
    const update = turn.activities.find((activity): activity is Extract<TurnActivity, { kind: 'plan-update' }> => activity.kind === 'plan-update')
    expect(update?.plan.title).toBe('now')
  })

  it('puts planPendingForTurn on the one turn owning the last assistant message', () => {
    const projector = createConversationTurnProjector()
    const messages: ChatMessage[] = [
      user(),
      assistant({ id: 'a1', rowId: 2, runId: 'r1', content: 'first', blocks: [prose('first')] }),
      user({ id: 'u2', rowId: 3, content: 'second prompt' }),
      assistant({ id: 'a2', rowId: 4, runId: 'r2', content: 'second', blocks: [prose('second')] }),
    ]
    const turns = turnsOf(projector.project(messages, { planPending: true }))
    expect(turns.map((turn) => turn.planPendingForTurn)).toEqual([false, true])
    // Explicitly false on every historical turn without a pending gate.
    expect(turnsOf(projector.project(messages)).map((turn) => turn.planPendingForTurn)).toEqual([false, false])
  })

  it('keeps turn keys stable when an earlier page is prepended, for run turns and legacy prompt turns alike', () => {
    const projector = createConversationTurnProjector()
    const later: ChatMessage[] = [
      user({ id: 'u2', rowId: 10, content: 'second' }),
      assistant({ id: 'a2', rowId: 11, runId: 'r2', content: 'two', completedNormally: true, blocks: [prose('two')] }),
      user({ id: 'u3', rowId: 12, content: 'legacy prompt' }),
      assistant({ id: 'a3', rowId: 13, content: 'legacy answer', completedNormally: true, blocks: [prose('legacy answer')] }),
    ]
    const keysBefore = turnsOf(projector.project(later)).map((turn) => turn.key)
    const earlier: ChatMessage[] = [
      user({ id: 'u1', rowId: 1, content: 'first' }),
      assistant({ id: 'a1', rowId: 2, runId: 'r1', content: 'one', completedNormally: true, blocks: [prose('one')] }),
    ]
    const keysAfter = turnsOf(projector.project([...earlier, ...later])).map((turn) => turn.key)
    expect(keysAfter.slice(1)).toEqual(keysBefore)
  })

  it('keeps a legacy runless turn keyed by its prompt row and id across prepends', () => {
    const projector = createConversationTurnProjector()
    const base: ChatMessage[] = [
      user({ id: 'u1', rowId: 7, content: 'hello' }),
      assistant({ id: 'a1', rowId: 8, content: 'hi', blocks: [prose('hi')] }),
    ]
    const before = turnsOf(projector.project(base))[0].key
    const after = turnsOf(projector.project([
      user({ id: 'u0', rowId: 1, content: 'earlier' }),
      assistant({ id: 'a0', rowId: 2, content: 'earlier answer', blocks: [prose('earlier answer')] }),
      ...base,
    ]))[1].key
    expect(before).toBe(after)
    expect(before).toBe('turn-prompt-row:7')
  })

  it('reuses every unchanged turn object across a streaming delta', () => {
    const projector = createConversationTurnProjector()
    const settled: ChatMessage[] = []
    for (let i = 0; i < 300; i++) {
      settled.push(user({ id: `u${i}`, rowId: i * 3 + 1, content: `prompt ${i}` }))
      settled.push(assistant({ id: `a${i}`, runId: `r${i}`, completedNormally: true, blocks: [prose(`answer ${i}`)] }))
    }
    const liveHead = user({ id: 'live-u', rowId: 9001, content: 'live prompt' })
    const liveAssistant = assistant({ id: 'live-a', runId: 'live-run', blocks: [thinking(), prose('streaming…')] })
    const initial = projector.project([...settled, liveHead, liveAssistant], { isStreaming: true })
    const initialTurns = turnsOf(initial)
    expect(initialTurns).toHaveLength(301)
    let currentAssistant = liveAssistant
    for (let delta = 0; delta < 60; delta++) {
      currentAssistant = { ...currentAssistant, blocks: [{ ...thinking() }, prose(`streaming… ${delta}`)] }
      const entries = projector.project([...settled, liveHead, currentAssistant], { isStreaming: true })
      const turns = turnsOf(entries)
      for (let i = 0; i < 300; i++) {
        expect(turns[i], `settled turn ${i} after delta ${delta}`).toBe(initialTurns[i])
      }
      expect(turns[300]).not.toBe(initialTurns[300])
    }
  })

  it('prunes turns that are no longer present from its cache', () => {
    const projector = createConversationTurnProjector()
    const messages: ChatMessage[] = [
      user(),
      assistant({ id: 'a1', runId: 'r1', content: 'one', completedNormally: true, blocks: [prose('one')] }),
    ]
    const first = turnsOf(projector.project(messages))[0]
    expect(turnsOf(projector.project([]))).toHaveLength(0)
    // A turn re-projected after the cache was pruned is rebuilt, not reused.
    expect(turnsOf(projector.project(messages))[0]).not.toBe(first)
  })
})

describe('deliverablesForConversationTurn (plan 563)', () => {
  const root = '/repo'
  const artifact = (extra: Partial<ArtifactView>): ArtifactView => ({
    sessionId: 's1', id: 'art-1', runId: 'r1', origin: 'model', name: 'a.vue', title: 'a.vue',
    kind: 'text', preview: 'text', size: 10, missing: false, changed: false,
    downloadUrl: '/api/artifact/art-1?disposition=attachment', contentUrl: '/api/artifact/art-1?disposition=inline',
    ...extra,
  })

  it('collects the turn’s runs and decorates paths and counts against the real root', () => {
    const messages: ChatMessage[] = [
      {
        id: 'a1', role: 'assistant', content: '', runId: 'r1', completedNormally: true,
        artifacts: [artifact({ id: 'art-1', runId: 'r1', name: 'App.vue', path: '/repo/editors/App.vue' })],
        turnDiffs: [{ path: '/repo/editors/App.vue', status: 'updated', added: 5, deleted: 1 }],
      },
    ]
    const rows = deliverablesForConversationTurn(messages, {
      sessionId: 's1', projectRoot: root, projectType: 'coding',
      artifactsByRun: new Map([['r1', [artifact({ id: 'art-1', runId: 'r1', name: 'App.vue', path: '/repo/editors/App.vue' })]]]),
    })
    expect(rows.map((row) => row.displayPath)).toEqual(['editors/App.vue'])
    expect(rows[0].added).toBe(5)
    expect(rows[0].deleted).toBe(1)
  })

  it('contributes no delivery or counts from a failed run while an earlier successful run stays delivered', () => {
    const messages: ChatMessage[] = [
      {
        id: 'a1', role: 'assistant', content: '', runId: 'r1', completedNormally: true,
        artifacts: [artifact({ id: 'art-1', runId: 'r1', name: 'one.ts', path: '/repo/one.ts' })],
        turnDiffs: [{ path: '/repo/one.ts', status: 'updated', added: 3, deleted: 0 }],
      },
      {
        id: 'a2', role: 'assistant', content: '', runId: 'r2', completedNormally: false,
        artifacts: [artifact({ id: 'art-2', runId: 'r2', name: 'two.ts', path: '/repo/two.ts' })],
        turnDiffs: [{ path: '/repo/two.ts', status: 'updated', added: 9, deleted: 9 }],
      },
    ]
    const rows = deliverablesForConversationTurn(messages, {
      sessionId: 's1', projectRoot: root, projectType: 'coding',
      artifactsByRun: new Map([
        ['r1', [artifact({ id: 'art-1', runId: 'r1', name: 'one.ts', path: '/repo/one.ts' })]],
        ['r2', [artifact({ id: 'art-2', runId: 'r2', name: 'two.ts', path: '/repo/two.ts' })]],
      ]),
    })
    expect(rows.map((row) => row.displayPath)).toEqual(['one.ts'])
    expect(rows[0].added).toBe(3)
    expect(rows.some((row) => row.displayPath === 'two.ts')).toBe(false)
  })

  it('keeps each run’s artifact rows to its own run id', () => {
    const messages: ChatMessage[] = [
      { id: 'a1', role: 'assistant', content: '', runId: 'r1', completedNormally: true, artifacts: [] },
    ]
    const rows = deliverablesForConversationTurn(messages, {
      sessionId: 's1', projectRoot: root, projectType: 'coding',
      artifactsByRun: new Map([
        ['r1', [artifact({ id: 'art-1', runId: 'r1', name: 'one.ts', path: '/repo/one.ts' })]],
        ['r9', [artifact({ id: 'art-9', runId: 'r9', name: 'other.ts', path: '/repo/other.ts' })]],
      ]),
    })
    expect(rows.map((row) => row.displayPath)).toEqual(['one.ts'])
  })
})
