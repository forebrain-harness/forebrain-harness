import { afterAll, describe, expect, it, vi } from 'vitest'
import { computed } from 'vue'
import { mount } from '@vue/test-utils'
import ConversationTurn from './ConversationTurn.vue'
import { createConversationTurnProjector, type ConversationTurn as ConversationTurnModel } from '@/lib/conversationTurns'
import { PendingActionsKey } from '@/composables/providePendingActions'
import { usePendingActions } from '@/composables/usePendingActions'
import { setLocale } from '@/locales'
import type { ChatMessage, TimelineBlock } from '@/composables/useChatStream'
import type { ArtifactView } from '@/lib/artifacts'

const prose = (text: string): TimelineBlock => ({ kind: 'assistant', id: `as-${text}`, text, open: false })
const thinking = (): TimelineBlock => ({ kind: 'thinking', id: 't1', text: 'think', open: false, startedAt: 0, durationMs: 100 })
const toolBlock = (stepId: string): TimelineBlock => ({
  kind: 'tool', id: `to-${stepId}`, step: {
    stepId, toolName: 'shell', status: 'completed',
    cardFacts: { v: 1, tool: 'shell', status: 'completed', action: 'Ran', target: 'ls' },
  },
})
// The memory citation step (plan 583): a visible tool card between the
// thinking and the answer, its rows the entries the call recorded.
const citationBlock = (stepId: string): TimelineBlock => ({
  kind: 'tool', id: `to-${stepId}`, step: {
    stepId, toolName: 'report_memory_citations', status: 'completed',
    cardFacts: {
      v: 1, tool: 'report_memory_citations', status: 'completed', action: 'Used memory', target: 'MEMORY.md +1',
      result: {
        memoryCitations: {
          recorded: 2,
          citations: [
            { path: 'MEMORY.md', lineStart: 10, lineEnd: 12, note: 'root cause' },
            { path: 'memory_summary.md', lineStart: 14, lineEnd: 14, note: '' },
          ],
        },
      },
    },
  },
})

const artifact = (extra: Partial<ArtifactView> = {}): ArtifactView => ({
  sessionId: 's-1', id: 'art-1', runId: 'r1', origin: 'model', name: 'App.vue', title: 'App.vue',
  kind: 'text', preview: 'text', size: 10, missing: false, changed: false,
  displayPath: 'src/App.vue', downloadUrl: '/api/artifact/art-1?attachment', contentUrl: '/api/artifact/art-1?inline',
  ...extra,
})

function turnsOf(messages: ChatMessage[], options: Parameters<ReturnType<typeof createConversationTurnProjector>['project']>[1] = {}): ConversationTurnModel[] {
  const entries = createConversationTurnProjector().project(messages, options)
  return entries.flatMap((entry) => (entry.kind === 'turn' ? [entry.turn] : []))
}

const mounted: { unmount: () => void }[] = []
afterAll(async () => {
  // Keep the Markdown owners alive until Shiki's lazy imports finish, then
  // dispose them together; per-case disposal races the shared highlighter.
  await vi.dynamicImportSettled()
  for (const wrapper of mounted) wrapper.unmount()
})

function mountTurn(turn: ConversationTurnModel, extra: Record<string, unknown> = {}, provide: Record<symbol, unknown> = {}) {
  const wrapper = mount(ConversationTurn, {
    props: {
      turn,
      live: turn.live,
      sessionId: 's-1',
      scope: {},
      projectType: 'coding',
      deliverables: [],
      subagentCallTasks: new Map(),
      now: 0,
      activeAgentId: '',
      canSwitchModel: true,
      ...extra,
    },
    global: { provide },
  })
  mounted.push(wrapper)
  return wrapper
}

const inFold = (wrapper: ReturnType<typeof mountTurn>, selector: string) =>
  wrapper.findAll(`${selector}`).some((node) => Boolean(node.element.closest('.activity-fold .activity-line')))

describe('ConversationTurn (plan 563)', () => {
  // The memory citation card in its turn (plan 583): the visible step between
  // thinking and answer draws the same head and rows the terminal draws, and
  // keeps its own block — never coalesced into a hidden step.
  it('draws the memory citation card with its rows between thinking and answer', async () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'fix it' },
      {
        id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'fixed', completedNormally: true,
        blocks: [thinking(), citationBlock('cite-1'), prose('fixed')],
      },
    ])[0]
    const wrapper = mountTurn(turn)

    const fold = wrapper.get('[data-testid="activity-fold"]')
    await fold.get('[data-testid="activity-fold-handle"]').trigger('click')
    // The card itself is collapsed inside the turn: open it to read the rows.
    await wrapper.get('.tool-card').find('button').trigger('click')
    await vi.waitFor(() => {
      const text = fold.text()
      expect(text).toContain('Used memory')
      expect(text).toContain('MEMORY.md +1')
      expect(text).toContain('lines 10-12 — root cause')
      expect(text).toContain('memory_summary.md')
      // The thinking block keeps its own row before the citation card — the
      // visible step separates thinking, never coalesces it.
      expect(text).toContain('Thought for')
      expect(wrapper.text()).toContain('fixed')
    }, { timeout: 2000 })
    for (const banned of ['report_memory_citations', 'entries', 'line_start', 'line_end', 'rollout_ids', 'recorded']) {
      expect(fold.text()).not.toContain(banned)
    }
  })

  it('draws one fold for one prompt with every activity card inside and only the answer and deliveries outside', async () => {
    setLocale('en')
    const messages: ChatMessage[] = [
      { id: 'u1', rowId: 1, role: 'user', content: 'redesign the cards' },
      {
        id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '中间汇报', blocks: [thinking(), toolBlock('c1'), prose('中间汇报')],
      },
      { id: 'p1', rowId: 3, role: 'user', origin: 'peer', runId: 'r1', beginsConversationTurn: false, content: '', peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
      { id: 'd1', rowId: 4, role: 'user', origin: 'peer_status', runId: 'r1', beginsConversationTurn: false, content: 'note', peerReceipts: [{ name: 'reviewer', status: 'delivered', mark: 'rv', tone: 1 }] },
      { id: 'x1', rowId: 5, role: 'user', origin: 'process', runId: 'r1', beginsConversationTurn: false, content: 'exit', processExitBody: '`job` exited', processExitFailed: false },
      { id: 'n1', rowId: 6, role: 'notice', content: 'switched to plan' },
      { id: 'n2', rowId: 7, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision', kind: 'rejected' } },
      {
        id: 'a2', rowId: 8, role: 'assistant', runId: 'r1', content: '最终答复', completedNormally: true,
        workedDurationMs: 12000, runFinishedAt: '2026-12-22T08:00:00Z', blocks: [prose('最终答复')],
      },
    ]
    const turn = turnsOf(messages)[0]
    const wrapper = mountTurn(turn, { deliverables: [artifact()] })

    expect(wrapper.findAll('[data-testid="activity-fold"]')).toHaveLength(1)
    for (const selector of [
      '[data-testid^="peer-message-"]',
      '[data-testid="peer-delivery-card"]',
      '[data-testid="process-exit-card"]',
      '[data-testid="image-refused-notice"]',
      '[data-testid="thread-notice"]',
    ]) {
      expect(wrapper.find(selector).exists(), selector).toBe(true)
      expect(inFold(wrapper, selector), `${selector} inside the fold`).toBe(true)
    }
    // Only the settled answer and the delivery group are outside the fold.
    const answers = wrapper.findAll('.turn-answer')
    expect(answers).toHaveLength(1)
    await vi.waitFor(() => expect(answers[0].text()).toContain('最终答复'), { timeout: 2000 })
    expect(answers[0].element.closest('.activity-fold')).toBeNull()
    expect(wrapper.find('[data-testid="artifact-list"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="artifact-list"]').element.closest('.activity-fold')).toBeNull()
    // A settled turn folds away; the reader's click opens it.
    expect(wrapper.get('[data-testid="activity-fold"]').classes()).not.toContain('is-open')
    await wrapper.get('[data-testid="activity-fold-handle"]').trigger('click')
    expect(wrapper.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
  })

  it('leaves a plain prompt→answer with no fold and no worked line', async () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'hello', completedNormally: true, workedDurationMs: 12000, blocks: [prose('hello')] },
    ])[0]
    const wrapper = mountTurn(turn)
    expect(wrapper.findAll('[data-testid="activity-fold"]')).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    await vi.waitFor(() => expect(wrapper.get('.turn-answer').text()).toContain('hello'), { timeout: 2000 })
  })

  it('promotes no answer while the turn is live, and opens the fold as running', () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '', blocks: [thinking(), prose('中间汇报')] },
    ], { isStreaming: true })[0]
    const wrapper = mountTurn(turn)
    expect(wrapper.findAll('.turn-answer')).toHaveLength(0)
    const fold = wrapper.get('[data-testid="activity-fold"]')
    expect(fold.classes()).toContain('is-open')
    expect(fold.attributes('data-state')).toBe('running')
    expect(inFold(wrapper, '.al-say')).toBe(true)
  })

  it('opens the fold for a pending gate on a tool call and for an unanswered picker', () => {
    setLocale('en')
    const store = usePendingActions({
      sessionId: computed(() => 's-1'),
      version: computed(() => 0),
      contextUsedPercent: computed(() => 0),
    })
    vi.spyOn(store, 'pendingForStep').mockReturnValue({ id: 'act-1' } as never)
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      {
        id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '', completedNormally: true,
        blocks: [
          { kind: 'approval', id: 'ap0', actionId: 'act-1', toolStepId: 'c1', actionKind: 'approve_action', status: 'pending' },
          toolBlock('c1'),
        ],
      },
    ])[0]
    const gated = mountTurn(turn, {}, { [PendingActionsKey as symbol]: store })
    expect(gated.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('awaiting')
    expect(gated.get('[data-testid="activity-fold"]').classes()).toContain('is-open')

    const pickerTurn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: 'pick one', picker: { command: 'agent', title: 'pick', items: [{ value: 'a', label: 'A' }] } },
    ])[0]
    const picker = mountTurn(pickerTurn)
    expect(picker.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('awaiting')
    expect(picker.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
  })

  it('opens the fold as an error for an image refusal it cannot get past, and follows the run for one it could', () => {
    setLocale('en')
    const refused = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision' } },
    ])[0]
    const unsupported = mountTurn(refused)
    expect(unsupported.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('error')
    expect(unsupported.get('[data-testid="activity-fold"]').classes()).toContain('is-open')

    const remembered = mountTurn(turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision', kind: 'remembered' } },
    ])[0])
    expect(remembered.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('error')
    expect(remembered.get('[data-testid="activity-fold"]').classes()).toContain('is-open')

    // A rejected image let the turn go on; once the run settled, the fold
    // closes like any other settled turn's.
    const rejected = mountTurn(turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision', kind: 'rejected' }, runId: 'r1', beginsConversationTurn: false },
      { id: 'a1', rowId: 3, role: 'assistant', runId: 'r1', content: 'answered', completedNormally: true, blocks: [prose('answered')] },
    ])[0])
    expect(rejected.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('done')
    expect(rejected.get('[data-testid="activity-fold"]').classes()).not.toContain('is-open')
  })

  it('keeps a cancelled run’s placeholder and a failure’s prose on the activity line, never as an answer', () => {
    setLocale('en')
    const cancelledTurn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', completedNormally: false, content: '已取消' },
    ])[0]
    const cancelled = mountTurn(cancelledTurn)
    expect(cancelled.findAll('.turn-answer')).toHaveLength(0)
    expect(inFold(cancelled, '[data-testid="turn-lifecycle-notice"]')).toBe(true)
    expect(cancelled.get('[data-testid="turn-lifecycle-notice"]').text()).toBe('已取消')
    expect(cancelled.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('error')
    expect(cancelled.get('[data-testid="activity-fold"]').classes()).toContain('is-open')

    const failedTurn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '', completedNormally: false, blocks: [prose('中间汇报'), { kind: 'error', id: 'e1', text: 'boom' }] },
    ])[0]
    const failed = mountTurn(failedTurn)
    expect(failed.findAll('.turn-answer')).toHaveLength(0)
    expect(inFold(failed, '.al-say')).toBe(true)
    expect(inFold(failed, '[data-testid="run-error"]')).toBe(true)
    expect(failed.get('[data-testid="activity-fold"]').attributes('data-state')).toBe('error')
    expect(failed.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
  })

  it('offers the model switch only where the surface can open the menu', async () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: '', imageRefusal: { provider: 'acme', model: 'vision' } },
    ])[0]
    const web = mountTurn(turn, { canSwitchModel: true })
    await web.get('[data-testid="image-refused-switch"]').trigger('click')
    expect(web.emitted('switch-model')).toHaveLength(1)

    // The VS Code panel has no model menu to open: no dead button.
    const panel = mountTurn(turn, { canSwitchModel: false })
    expect(panel.find('[data-testid="image-refused-switch"]').exists()).toBe(false)
  })

  it('labels the delivery group by what it holds', () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'done', completedNormally: true, blocks: [prose('done')] },
    ])[0]
    const files = mountTurn(turn, { deliverables: [artifact()] })
    expect(files.get('[data-testid="artifact-list"]').text()).toContain('Ready for you')
    const plan = mountTurn(turn, { deliverables: [artifact({ origin: 'plan', name: 'plan.md' })] })
    expect(plan.get('[data-testid="artifact-list"]').text()).toContain('Plan file')
  })

  it('forwards choose, open-agent, open-doc and open-deliverable to the parent', async () => {
    setLocale('en')
    const turn = turnsOf([
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'n1', rowId: 2, role: 'notice', content: 'pick one', picker: { command: 'agent', title: 'pick', items: [{ value: 'a', label: 'A' }] } },
    ])[0]
    const wrapper = mountTurn(turn, { deliverables: [artifact()] })
    await wrapper.get('[data-testid="artifact-preview"]').trigger('click')
    expect(wrapper.emitted('open-deliverable')).toHaveLength(1)
  })
})
