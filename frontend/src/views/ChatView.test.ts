import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import tip from '@/directives/tip'
import { createRouter, createMemoryHistory } from 'vue-router'
import { defineComponent, nextTick, type Ref } from 'vue'

import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import { forebrainApi, type ProjectRecord } from '@/lib/api'
import { artifactView } from '@/lib/artifacts'
import ArtifactPreview from '@/components/chat/ArtifactPreview.vue'
import { useTopbarContent } from '@/composables/useTopbar'
import { persistLastSessionId } from '@/composables/useLastSession'
import { useWorkbench } from '@/composables/useWorkbench'
import type { ChatMessage, TimelineBlock } from '@/composables/useChatStream'
import type { SideQuestions } from '@/composables/useSideQuestions'

// The stream the component talks to, filled in by the module mock below and
// driven by the test. useChatStream is the only module replaced: the
// conversation's send path and every subagent-view call land on these spies.
const fake = vi.hoisted(() => ({} as Record<string, unknown>))

vi.mock('@/composables/useChatStream', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useChatStream')>()
  const { ref } = await import('vue')
  const f = fake as {
    sessionId: unknown
    sideQuestions: unknown
    messages: unknown
    sessionArtifacts: unknown
    subagents: unknown
    subagentPendingInput: unknown
    subagentReturnedDraft: unknown
    interruptSubagentToSend: unknown
    sendToSubagent: unknown
    recallSubagentInput: unknown
    loadSubagentBudget: unknown
    takeSubagentReturnedDraft: unknown
    autoContinueForView: unknown
    cancelAutoContinue: unknown
    resetForNewChat: unknown
    rebindSessionObserver: unknown
    loadOlderMessages: unknown
    olderLoading: unknown
    olderExhausted: unknown
    send: unknown
    switchMode: unknown
    runtimeStatus: unknown
    isStreaming: unknown
    contextSignals: unknown
    sessionOutputRate: unknown
    heldPeers: unknown
    answerPeerHeld: unknown
    cancel: unknown
    sendPendingSteersAfterInterrupt: unknown
  }
  f.sessionId = ref('s1')
  f.messages = ref([])
  f.sessionArtifacts = ref([])
  f.subagents = ref([])
  f.subagentPendingInput = ref({})
  f.subagentReturnedDraft = ref({})
  f.runtimeStatus = ref({ kind: 'idle', elapsedMs: 0 })
  f.interruptSubagentToSend = vi.fn()
  f.sendToSubagent = vi.fn()
  f.recallSubagentInput = vi.fn()
  f.loadSubagentBudget = vi.fn()
  f.send = vi.fn()
  f.switchMode = vi.fn(async () => {})
  f.isStreaming = ref(false)
  f.contextSignals = ref({ compactVersion: 0, budgetVersion: 0, activeRunId: undefined })
  f.sessionOutputRate = ref<number | null>(null)
  f.heldPeers = ref([])
  f.answerPeerHeld = vi.fn(async () => true)
  f.cancel = vi.fn()
  f.sendPendingSteersAfterInterrupt = vi.fn()
  f.takeSubagentReturnedDraft = vi.fn(() => null)
  f.autoContinueForView = vi.fn(() => null)
  f.cancelAutoContinue = vi.fn()
  f.resetForNewChat = vi.fn()
  f.rebindSessionObserver = vi.fn()
  f.loadOlderMessages = vi.fn(async () => 0)
  f.olderLoading = ref(false)
  f.olderExhausted = ref(false)
  // The conversation's side questions (/btw, plan 542) are the real store, on
  // the same session ref: a case drives them through f.sideQuestions.
  const { useSideQuestions } = await import('@/composables/useSideQuestions')
  f.sideQuestions = useSideQuestions({ sessionId: f.sessionId as Ref<string | null> })
  return {
    ...actual,
    useChatStream: () => ({
      sessionId: f.sessionId,
      mode: ref('agent'),
      modePhase: ref(''),
      plan: ref(null),
      answer: ref(''),
      sideQuestions: f.sideQuestions,
      isStreaming: f.isStreaming,
      error: ref(null),
      messages: f.messages,
      sessionArtifacts: f.sessionArtifacts,
      choose: vi.fn(),
      historyLoading: ref(false),
      historyError: ref(null),
      subagents: f.subagents,
      subagentCallTasks: new Map(),
      subagentNow: ref(0),
      runtimeStatus: f.runtimeStatus,
      mcpStatus: ref(null),
      autoContinue: ref(null),
      subagentAutoContinue: ref({}),
      autoContinueForView: f.autoContinueForView,
      cancelAutoContinue: f.cancelAutoContinue,
      suggestion: ref(null),
      acceptSuggestion: vi.fn(),
      dismissSuggestion: vi.fn(),
      lspRecommendation: ref(null),
      contextSignals: f.contextSignals,
      sessionOutputRate: f.sessionOutputRate,
      pendingActionsVersion: ref(0),
      pendingInputPreview: ref({ pendingSteers: [], rejectedSteers: [], queuedMessages: [] }),
      subagentPendingInput: f.subagentPendingInput,
      subagentReturnedDraft: f.subagentReturnedDraft,
      takeSubagentReturnedDraft: f.takeSubagentReturnedDraft,
      sendToSubagent: f.sendToSubagent,
      recallSubagentInput: f.recallSubagentInput,
      interruptSubagentToSend: f.interruptSubagentToSend,
      loadSubagentContext: vi.fn(),
      loadSubagentBudget: f.loadSubagentBudget,
      returnedDraft: ref(null),
      takeReturnedDraft: vi.fn(() => null),
      takeReturnedNotice: vi.fn(() => null),
      takeReturnedNoticeCode: vi.fn(() => null),
      send: f.send,
      switchMode: f.switchMode,
      editLastQueuedMessage: vi.fn(),
      sendPendingSteersAfterInterrupt: f.sendPendingSteersAfterInterrupt,
      cancel: f.cancel,
      loadMessages: vi.fn(),
      loadOlderMessages: f.loadOlderMessages,
      olderLoading: f.olderLoading,
      olderExhausted: f.olderExhausted,
      switchToSession: vi.fn(),
      resetForNewChat: f.resetForNewChat,
      rebindSessionObserver: f.rebindSessionObserver,
      // The peer facts the page draws (plan 200 §3): the messages waiting for
      // the person and the drawer's view of the machine. A case drives them by
      // writing these refs, the way it writes messages.
      heldPeers: f.heldPeers,
      peerDirectory: ref({ files: [], sameTree: [], other: [], otherTotal: 0 }),
      peerDirectoryPage: ref(1),
      refreshPeerDirectory: vi.fn(async () => {}),
      answerPeerHeld: f.answerPeerHeld,
      formatRuntimeStatusLabel: actual.formatRuntimeStatusLabel,
    }),
  }
})

import ChatView from './ChatView.vue'
import ActivityLine from '@/components/chat/ActivityLine.vue'
import ActivityStep from '@/components/chat/ActivityStep.vue'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

function makeRouter() {
  // The catch-all keeps a link to a page this test does not mount (a batch
  // execution's task page) from warning; nothing here navigates to it.
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
}

// Shared by every describe below: jsdom has no ResizeObserver or matchMedia,
// and the thread and the workbench breakpoint need both.
beforeAll(() => {
  setLocale('en')
  ;(globalThis as unknown as { ResizeObserver: unknown }).ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  ;(window as unknown as { matchMedia: unknown }).matchMedia = (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })
})

async function mountView(extraStubs: Record<string, unknown> = {}, router = makeRouter(), location = '/') {
  router.push(location)
  await router.isReady()
  return mount(ChatView, {
    global: {
      plugins: [router],
      stubs: {
        Conversation: { template: '<div><slot /></div>' },
        ConversationContent: { template: '<div><slot /></div>' },
        ConversationScrollButton: true,
        ConversationEmptyState: true,
        SessionAnchors: true,
        SubagentTab: true,
        ChatWorkbench: true,
        ContextDebugPanel: true,
        SessionHeartbeat: true,
        LspRecommendationCard: true,
        AutoContinueBanner: true,
        PendingInputQueuePopover: true,
        SlashPickerCard: true,
        PlanUpdateCard: true,
        ToolCallCard: true,
        ApprovalCard: true,
        SubagentCallCard: true,
        // The worked line is the activity fold's handle now (owner
        // 2026-11-28): stubbing it would stub away the turn's own header.
        RunErrorBlock: true,
        CompactionCard: true,
        GoalLine: true,
        ...extraStubs,
      },
    },
  })
}

describe('ChatView session output rate readout', () => {
  afterEach(() => {
    ;(fake as { sessionOutputRate: { value: number | null } }).sessionOutputRate.value = null
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    vi.restoreAllMocks()
  })

  it('draws the rate before the context ring without a tooltip, and nothing when null', async () => {
    ;(fake as { sessionOutputRate: { value: number | null } }).sessionOutputRate.value = 18.4
    ;(fake as { messages: { value: ChatMessage[] } }).messages.value = [
      { id: 'a-rate', role: 'assistant', content: 'answer', tokenBudget: { percentLeft: 60 } },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const rate = wrapper.get('[data-testid="session-rate"]')
    expect(rate.text()).toBe('18.4 tok/s')
    expect(rate.attributes()).not.toHaveProperty('title')
    expect(rate.attributes()).not.toHaveProperty('aria-label')
    const ring = wrapper.get('[data-testid="context-ring"]')
    expect(rate.element.compareDocumentPosition(ring.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    ;(fake as { sessionOutputRate: { value: number | null } }).sessionOutputRate.value = null
    await nextTick()
    expect(wrapper.find('[data-testid="session-rate"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

// The /btw panel (plan 542): above the composer, never in the thread, drawn
// from the conversation's own side-question store.
describe('ChatView side question panel', () => {
  afterEach(() => vi.restoreAllMocks())

  it('draws a side question and its answer above the composer, and closes on request', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'a side answer' }] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue(
      { id: 'o-1', status: 'answered', question: 'why this approach?', response: 'a side answer', kept: true },
    )
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)

    const store = fake.sideQuestions as SideQuestions
    await store.ask('why this approach?')
    await nextTick()
    const panel = wrapper.get('[data-testid="btw-panel"]')
    expect(panel.text()).toContain('/btw why this approach?')
    expect(store.current.value).toMatchObject({ question: 'why this approach?', answer: 'a side answer' })
    // Nothing of it entered the thread.
    expect((fake as { messages: { value: unknown[] } }).messages.value).toHaveLength(0)

    await wrapper.get('[data-testid="btw-close"]').trigger('click')
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatView held peer release (plan 563)', () => {
  const bannerStub = {
    props: ['held'],
    template: '<button data-testid="release-stub" @click="$emit(\'release\', held)">release</button>',
  }
  const held = { msgId: 'held-1', fromName: 'reviewer', preview: 'letter', peerBody: 'letter', cause: '', heldAtMs: 1, mark: 'rv', tone: 1 }

  afterEach(() => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    ;(fake as { heldPeers: { value: unknown[] } }).heldPeers.value = []
    ;(fake as { isStreaming: { value: boolean } }).isStreaming.value = false
    ;(fake as { contextSignals: { value: Record<string, unknown> } }).contextSignals.value = { activeRunId: undefined }
  })

  it('continues an observer-active run even though this tab is not sending', async () => {
    ;(fake as { isStreaming: { value: boolean } }).isStreaming.value = false
    ;(fake as { contextSignals: { value: Record<string, unknown> } }).contextSignals.value = { activeRunId: 'run-observer' }
    ;(fake as { messages: { value: ChatMessage[] } }).messages.value = [
      { id: 'u-active', role: 'user', content: 'current prompt', runId: 'run-observer' },
      { id: 'a-active', role: 'assistant', content: '', runId: 'run-observer', blocks: [] },
    ]
    ;(fake as { heldPeers: { value: unknown[] } }).heldPeers.value = [held]
    const wrapper = await mountView({ PeerHeldBanner: bannerStub })
    await wrapper.get('[data-testid="release-stub"]').trigger('click')
    await nextTick()
    const messages = (fake as { messages: { value: ChatMessage[] } }).messages.value
    const letter = messages[messages.length - 1]
    expect(letter?.runId).toBe('run-observer')
    expect(letter?.beginsConversationTurn).toBe(false)
    wrapper.unmount()
  })

  it('opens an implicit turn for a genuinely idle release', async () => {
    ;(fake as { heldPeers: { value: unknown[] } }).heldPeers.value = [held]
    const wrapper = await mountView({ PeerHeldBanner: bannerStub })
    await wrapper.get('[data-testid="release-stub"]').trigger('click')
    await nextTick()
    const messages = (fake as { messages: { value: ChatMessage[] } }).messages.value
    expect(messages[messages.length - 1]?.beginsConversationTurn).toBe(true)
    wrapper.unmount()
  })
})

describe('ChatView subagent drawer', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    ;(fake as { subagents: { value: unknown } }).subagents.value = []
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    useWorkbench().open.value = false
  })

  const subagentsRef = () => (fake as { subagents: { value: unknown[] } }).subagents
  const messagesRef = () => (fake as { messages: { value: unknown[] } }).messages

  function seedSubagent(over: Record<string, unknown> = {}) {
    subagentsRef().value = [
      {
        agentId: 'task-1',
        agentType: 'general-purpose',
        title: 'read the plan',
        task: 'answer',
        status: 'running',
        blocks: [],
        inputTokens: 0,
        outputTokens: 0,
        updatedSeq: 1,
        ...over,
      },
    ]
  }

  /** A thread holding the subagent_* card the drawer is opened from. */
  function seedCard() {
    messagesRef().value = [
      { id: 'u1', role: 'user', content: 'dispatch it' },
      {
        id: 'a1',
        role: 'assistant',
        content: '',
        blocks: [
          { kind: 'subagent', step: { stepId: 'call-1', toolName: 'subagent_dispatch', summary: 'dispatch' } },
        ],
      },
    ]
  }

  async function openDrawer(wrapper: Awaited<ReturnType<typeof mountView>>, agentId = 'task-1') {
    await wrapper.findComponent({ name: 'SubagentCallCard' }).vm.$emit('open', agentId)
    await nextTick()
    await nextTick()
  }

  const drawer = (wrapper: Awaited<ReturnType<typeof mountView>>) => wrapper.find('[data-testid="subagent-drawer"]')
  const tabs = (wrapper: Awaited<ReturnType<typeof mountView>>) => wrapper.findAllComponents({ name: 'SubagentTab' })

  type TopbarNode = { props?: Record<string, unknown> | null; children?: unknown }

  /** A top-bar button's children, as the render functions build them. */
  function childrenOf(node?: TopbarNode): TopbarNode[] {
    return Array.isArray(node?.children) ? (node.children as TopbarNode[]) : []
  }

  it('opens the subagent beside the conversation, and gives up the column to the workbench', async () => {
    seedSubagent()
    seedCard()
    const workbench = useWorkbench()
    const wrapper = await mountView()
    await nextTick()
    expect(drawer(wrapper).exists()).toBe(false)

    // The workbench holds the column first; opening the subagent takes it.
    workbench.open.value = true
    await nextTick()
    await openDrawer(wrapper)
    expect(drawer(wrapper).exists()).toBe(true)
    expect(tabs(wrapper).length).toBe(1)
    expect(tabs(wrapper)[0].props('record')).toMatchObject({ agentId: 'task-1' })
    expect(workbench.open.value).toBe(false)

    // …and opening the workbench puts the drawer away.
    workbench.open.value = true
    await nextTick()
    expect(drawer(wrapper).exists()).toBe(false)
    wrapper.unmount()
  })

  it('cancels the tab’s own waiting continuation on Escape, keeping the drawer', async () => {
    seedSubagent()
    seedCard()
    ;(fake as { interruptSubagentToSend: { mockResolvedValue: (v: unknown) => void } }).interruptSubagentToSend
      .mockResolvedValue(false)
    ;(fake as { autoContinueForView: { mockImplementation: (fn: (v: string) => unknown) => void } }).autoContinueForView
      .mockImplementation((view: string) => (view === 'task-1' ? { continueAt: '2026-09-30T02:10:05Z', code: 'rate_limit_quota' } : null))
    const wrapper = await mountView()
    await nextTick()
    await openDrawer(wrapper)

    // Esc's order is the terminal's: interrupt to send, else cancel what this
    // subagent waits to continue, else leave. Nothing is taken back any more:
    // a message that left the composer is the subagent's (plan 142).
    await tabs(wrapper)[0].vm.$emit('escape-key')
    await vi.waitFor(() => expect(fake.cancelAutoContinue).toHaveBeenCalledWith('task-1'))
    expect(drawer(wrapper).exists()).toBe(true)
    ;(fake as { autoContinueForView: { mockImplementation: (fn: () => null) => void } }).autoContinueForView
      .mockImplementation(() => null)
    wrapper.unmount()
  })

  it('collapses the drawer on Escape when there is nothing to interrupt or continue', async () => {
    seedSubagent()
    seedCard()
    ;(fake as { interruptSubagentToSend: { mockResolvedValue: (v: unknown) => void } }).interruptSubagentToSend
      .mockResolvedValue(false)
    const wrapper = await mountView()
    await nextTick()
    await openDrawer(wrapper)
    expect(drawer(wrapper).exists()).toBe(true)

    await tabs(wrapper)[0].vm.$emit('escape-key')
    await vi.waitFor(() => expect(drawer(wrapper).exists()).toBe(false))
    // The subagent is still running: a shut drawer is not a stop.
    expect(subagentsRef().value[0]).toMatchObject({ status: 'running' })
    expect(fake.cancelAutoContinue).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('gives a tab its own continuation and cancels it by that agent', async () => {
    seedSubagent()
    seedCard()
    ;(fake as { autoContinueForView: { mockImplementation: (fn: (v: string) => unknown) => void } }).autoContinueForView
      .mockImplementation((view: string) => (view === 'task-1' ? { continueAt: '2026-09-30T02:10:05Z', code: 'rate_limit_quota' } : null))
    const wrapper = await mountView()
    await nextTick()
    await openDrawer(wrapper)

    const tab = tabs(wrapper)[0]
    expect(tab.props('autoContinue')).toMatchObject({ code: 'rate_limit_quota' })
    await tab.vm.$emit('cancel-auto-continue')
    await nextTick()
    expect(fake.cancelAutoContinue).toHaveBeenCalledWith('task-1')
    wrapper.unmount()
  })

  it('sends the conversation’s own messages to the conversation, never to a subagent', async () => {
    seedSubagent()
    seedCard()
    const wrapper = await mountView()
    await nextTick()
    await openDrawer(wrapper)

    await wrapper.find('textarea').setValue('a note for the conversation')
    await wrapper.find('textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    expect(fake.sendToSubagent).not.toHaveBeenCalled()
    expect(fake.send).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('carries the drawer toggle with the running count, and no count on the workbench', async () => {
    seedSubagent()
    seedSubagent2()
    const wrapper = await mountView()
    await nextTick()
    const trailing = () => useTopbarContent().value?.trailing?.() ?? []
    const byTestId = (id: string) => trailing().find((node) => node.props?.['data-testid'] === id)
    const toggle = byTestId('subagent-drawer-toggle')
    expect(toggle).toBeTruthy()
    expect(toggle?.props?.['aria-pressed']).toBe('false')
    // Two dispatched, one still running.
    const counts = childrenOf(toggle).filter((child) => child.props?.class === 'forebrain-chip-count')
    expect(counts.length).toBe(1)
    expect(counts[0].children).toBe('1')
    // The workbench button no longer carries a number of its own.
    expect(childrenOf(byTestId('workbench-toggle')).some((child) => child.props?.class === 'forebrain-chip-count')).toBe(false)
    wrapper.unmount()
  })

  it('draws the real tab: its own composer, its working line and its stop', async () => {
    // Nothing about the tab is stubbed here: the drawer hands the record to
    // SubagentTab as it really is, and that component owns the rest.
    setLocale('en')
    seedSubagent()
    seedCard()
    const slash = vi.spyOn(forebrainApi, 'slashCommands')
      .mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    try {
      const wrapper = await mountView({ SubagentTab: false })
      await nextTick()
      await openDrawer(wrapper)

      // The tab's own composer, not the conversation's: the drawer holds the
      // textarea this subagent's messages are typed in.
      const drawer = wrapper.find('[data-testid="subagent-drawer"]')
      const textarea = drawer.find('textarea')
      expect(textarea.exists()).toBe(true)
      expect((textarea.element as HTMLTextAreaElement).placeholder)
        .toBe('Message this subagent — / for commands, @ to reference files')
      // Running: the terminal's working line sits above that composer, and the
      // tab offers to interrupt it — the first of the terminal's two Ctrl+C.
      const working = drawer.find('[data-testid="subagent-working"]')
      expect(working.exists()).toBe(true)
      expect(working.text()).toContain('Working (')
      expect(drawer.find('[data-testid="subagent-interrupt"]').exists()).toBe(true)
      // The conversation's composer is still there, outside the drawer.
      expect(wrapper.findAll('textarea').length).toBe(2)
    } finally {
      slash.mockRestore()
    }
  })

  it('acts on one Escape once, though the tab and the drawer both hear it', async () => {
    setLocale('en')
    seedSubagent()
    seedCard()
    const slash = vi.spyOn(forebrainApi, 'slashCommands')
      .mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    ;(fake as { interruptSubagentToSend: { mockResolvedValue: (v: unknown) => void } }).interruptSubagentToSend
      .mockResolvedValue(true)
    try {
      const wrapper = await mountView({ SubagentTab: false })
      await nextTick()
      await openDrawer(wrapper)

      // The keydown rises from the tab's own textarea through the tab (which
      // spends it) to the drawer (which must then stand down): one interrupt,
      // and the drawer stays where it is.
      await wrapper.find('[data-testid="subagent-drawer"] textarea').trigger('keydown', { key: 'Escape' })
      await nextTick()
      await nextTick()
      expect(fake.interruptSubagentToSend).toHaveBeenCalledTimes(1)
      expect(fake.interruptSubagentToSend).toHaveBeenCalledWith('task-1')
      expect(drawer(wrapper).exists()).toBe(true)
    } finally {
      slash.mockRestore()
    }
  })

  it('opens the subagent a jump names in the address bar, then spends the parameter', async () => {
    seedSubagent()
    ;(fake as { sessionId: { value: string | null } }).sessionId.value = 's1'
    const router = makeRouter()
    const replace = vi.spyOn(router, 'replace')
    const wrapper = await mountView({}, router, '/?session=s1&agent=task-1')
    await flushPromises()
    expect(drawer(wrapper).exists()).toBe(true)
    expect(tabs(wrapper).length).toBe(1)
    expect(tabs(wrapper)[0].props('record')).toMatchObject({ agentId: 'task-1' })
    expect(replace).toHaveBeenCalled()
    const calls = replace.mock.calls
    const lastQuery = calls[calls.length - 1]?.[0] as { query: Record<string, string> }
    expect(lastQuery.query.agent).toBeUndefined()
    expect(lastQuery.query.session).toBe('s1')
    wrapper.unmount()
  })

  /**
   * A plan document opened from the workbench (plan 085) is a tab in the same
   * drawer the subagents use: 查看全文 takes the column, the document is drawn
   * rendered, and the subagents stay mounted underneath — coming back finds
   * them as they were.
   */
  function seedWorkbenchPlanApi() {
    vi.spyOn(forebrainApi, 'sessionTodos').mockResolvedValue({ items: [] })
    vi.spyOn(forebrainApi, 'actionsList').mockResolvedValue([])
    vi.spyOn(forebrainApi, 'sessionPlans').mockResolvedValue([{
      name: 'add-auth.md',
      path: 'plans/proj/s1/add-auth.md',
      updatedAt: Math.floor(new Date(2026, 0, 5, 9, 7).getTime() / 1000),
      markdown: '# Plan: add auth\n\n- [x] read the middleware\n- [ ] write the guard',
    }])
    vi.spyOn(forebrainApi, 'mcpServersWithStatus').mockResolvedValue({
      servers: [], project: {}, runtimeScope: undefined, runtimeAvailable: false, generation: undefined, pending: false,
    })
    vi.spyOn(forebrainApi, 'sessionCostSummary').mockResolvedValue({
      sessionId: 's1', inputTokens: 0, outputTokens: 0, cacheRead: 0, cacheWritten: 0,
      uncached: 0, requests: 0, cacheHitPercent: 0, outputTokensPerSecond: 0, generationMs: 0,
      toolCalls: 0, byTool: {},
    })
  }

  /** 查看全文 in the workbench's plan row, with the panel really mounted. */
  async function clickPlanViewFull(wrapper: Awaited<ReturnType<typeof mountView>>) {
    useWorkbench().open.value = true
    await nextTick()
    await flushPromises()
    await wrapper.get('[data-testid="bench-plan-body"] .bench-link').trigger('click')
    await nextTick()
    await nextTick()
  }

  it('opens a plan document as a drawer tab, with no composer under it', async () => {
    setLocale('en')
    seedSubagent()
    seedCard()
    seedWorkbenchPlanApi()
    const slash = vi.spyOn(forebrainApi, 'slashCommands')
      .mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    try {
      const wrapper = await mountView({ SubagentTab: false, ChatWorkbench: false })
      await nextTick()
      await openDrawer(wrapper)
      expect(wrapper.find('[data-testid="subagent-drawer"] textarea').exists()).toBe(true)

      await clickPlanViewFull(wrapper)

      // The workbench gives up the column to the drawer, which now holds the plan.
      expect(useWorkbench().open.value).toBe(false)
      expect(drawer(wrapper).exists()).toBe(true)
      const planTab = wrapper.get('[data-testid="plan-tab-plan:add-auth.md"]')
      expect(planTab.text()).toContain('Plan Plan: add auth')
      expect(planTab.get('[role="tab"]').attributes('aria-selected')).toBe('true')

      // The document, rendered: its heading, its meta strip, its progress.
      const doc = wrapper.get('[data-testid="plan-doc"]')
      await vi.waitFor(() => expect(doc.html()).toContain('<h1'), { timeout: 3000 })
      expect(doc.text()).toContain('plans/proj/s1/add-auth.md')
      expect(doc.text()).toContain('09:07')
      expect(doc.text()).toContain('1/2')

      // No composer: nothing under a plan document is typed into. The tab
      // stays mounted — a draft typed into it survives the detour — so what
      // changes is that it is off screen, which is what v-show's own mark
      // says. jsdom caches a detached element's computed style, so the mark is
      // read from the tab rather than from getComputedStyle.
      const subagentTabRoot = () => wrapper.findAllComponents({ name: 'SubagentTab' })[0].attributes('style') ?? ''
      expect(subagentTabRoot()).toContain('display: none')

      // Coming back to the subagent's tab brings its composer with it.
      await wrapper.get('[data-testid="subagent-tab-task-1"] [role="tab"]').trigger('click')
      await flushPromises()
      await nextTick()
      expect(subagentTabRoot()).not.toContain('display: none')
      expect(wrapper.get('[data-testid="plan-doc"]').attributes('style') ?? '').toContain('display: none')
      wrapper.unmount()
    } finally {
      slash.mockRestore()
    }
  })

  it('closes a plan tab without touching the subagent tabs', async () => {
    seedSubagent()
    seedCard()
    seedWorkbenchPlanApi()
    const wrapper = await mountView({ ChatWorkbench: false })
    await nextTick()
    await openDrawer(wrapper)

    await clickPlanViewFull(wrapper)
    expect(wrapper.findAllComponents({ name: 'PlanDoc' })).toHaveLength(1)

    await wrapper.get('[data-testid="plan-tab-close-plan:add-auth.md"]').trigger('click')
    await nextTick()
    // The document is put away and the subagent's tab is where it was.
    expect(wrapper.findAllComponents({ name: 'PlanDoc' })).toHaveLength(0)
    expect(drawer(wrapper).exists()).toBe(true)
    expect(tabs(wrapper).length).toBe(1)
    wrapper.unmount()
  })

  function seedSubagent2() {
    subagentsRef().value = [
      ...subagentsRef().value,
      { agentId: 'task-2', agentType: 'plan-reviewer', task: 'review', status: 'done', blocks: [], inputTokens: 0, outputTokens: 0, updatedSeq: 2 },
    ]
  }
})

/**
 * The run's own line above the composer (plan 078, step 7b): the terminal's
 * order — the state, then the checklist, then the first-token wait — and no
 * line at all while nothing runs.
 */
describe('ChatView composer stop', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    ;(fake as { isStreaming: { value: boolean } }).isStreaming.value = false
  })

  /**
   * The stop button and Esc are two different operations: the button stops the
   * run, while Esc hands the engine the chance to interrupt-and-send first.
   * Sharing one handler would turn the stop button into "carry the queue into
   * this turn" whenever the queue was non-empty — a control that keeps running.
   */
  it('stops the run from the button instead of interrupting to send', async () => {
    const f = fake as {
      isStreaming: { value: boolean }
      cancel: ReturnType<typeof vi.fn>
      sendPendingSteersAfterInterrupt: ReturnType<typeof vi.fn>
    }
    f.isStreaming.value = true
    const wrapper = await mountView()
    const stop = wrapper.find('[aria-label="Stop"]')
    expect(stop.exists()).toBe(true)
    await stop.trigger('click')
    expect(f.cancel).toHaveBeenCalledTimes(1)
    expect(f.sendPendingSteersAfterInterrupt).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('ChatView run status line', () => {
  const runtimeStatus = () => (fake as { runtimeStatus: { value: unknown } }).runtimeStatus

  afterEach(() => {
    runtimeStatus().value = { kind: 'idle', elapsedMs: 0 }
    ;(fake as { sessionId: { value: string | null } }).sessionId.value = 's1'
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  it('reads the state and the checklist, with no first-token wait', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'fix it' },
    ]
    runtimeStatus().value = {
      kind: 'working',
      elapsedMs: 72_000,
      planCompleted: 3,
      planTotal: 5,
      firstTokenMs: 1200,
    }
    const wrapper = await mountView()
    await flushPromises()
    const line = wrapper.find('[data-testid="run-status-line"]')
    expect(line.exists()).toBe(true)
    const text = line.text().replace(/\s+/g, ' ')
    expect(text).toContain('Working (1m 12s • esc to interrupt)')
    expect(text).toContain('3/5')
    expect(text).not.toContain('first token')
    wrapper.unmount()
  })

  it('replaces the whole line with the network retry while one is pending', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'fix it' },
    ]
    runtimeStatus().value = {
      kind: 'working',
      elapsedMs: 72_000,
      planCompleted: 3,
      planTotal: 5,
      retry: { attempt: 2, total: 10, deadline: Date.now() + 8000, status: 0 },
    }
    const wrapper = await mountView()
    await flushPromises()
    const line = wrapper.find('[data-testid="run-status-line"]')
    expect(line.exists()).toBe(true)
    const text = line.text().replace(/\s+/g, ' ')
    // The reason, then the countdown with the attempt — and none of the
    // ordinary working-line segments (no duration, no checklist, no
    // first-token wait, no "Working").
    expect(text).toContain('Network error')
    expect(text).toContain('Retrying in ')
    expect(text).toContain('attempt 2/10')
    expect(text).not.toContain('Working')
    expect(text).not.toContain('3/5')
    expect(text).not.toContain('first token')
    wrapper.unmount()
  })

  it('draws nothing while no run is under way', async () => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'fix it' },
    ]
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="run-status-line"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('draws nothing on the new-conversation page', async () => {
    ;(fake as { sessionId: { value: string | null } }).sessionId.value = null
    runtimeStatus().value = { kind: 'working', elapsedMs: 3_000 }
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.find('[data-testid="chat-greeting"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="run-status-line"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatView conversation bubbles', () => {
  afterEach(() => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  it('shows a turn’s words when its blocks draw nothing', async () => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'submit the plan' },
      { id: 'a1', role: 'assistant', content: 'Request cancelled', blocks: [{ kind: 'gate', id: 'gate:call-a', stepId: 'call-a' }] },
      { id: 'u2', role: 'user', content: 'try again' },
      { id: 'a2', role: 'assistant', content: 'here is the plan', blocks: [
        { kind: 'assistant', text: 'here is the plan', open: false },
        { kind: 'gate', id: 'gate:call-b', stepId: 'call-b' },
      ] },
    ]
    const wrapper = await mountView()
    // The Markdown renderer types its content out rather than painting it at
    // once (see ToolOutput.test.ts), so the words land a tick or more after
    // mount.
    await vi.waitFor(() => {
      expect(wrapper.text()).toContain('Request cancelled')     // only a gate anchor: the turn shows its own text
      expect(wrapper.text()).toContain('here is the plan')
    })
    const text = wrapper.text()
    expect(text.split('here is the plan').length - 1).toBe(1)   // a visible block: drawn once, not duplicated by content
    wrapper.unmount()
  })

  it('labels a thinking block with the model’s thinking time', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'think about it' },
      { id: 'a1', role: 'assistant', content: 'here is the answer', blocks: [
        { kind: 'thinking', text: 'weighing the options', open: false, startedAt: 0, durationMs: 12000 },
        { kind: 'assistant', text: 'here is the answer', open: false },
      ] },
    ]
    const wrapper = await mountView()
    await vi.waitFor(() => {
      expect(wrapper.text()).toContain('Thought for 12s')   // the same label the subagent view shows
    })
    // Folded by default (the prototype's .think): the reasoning is one click
    // away, not poured into the thread.
    expect(wrapper.find('[data-testid="thinking-card"]').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('weighing the options')
    await wrapper.get('[data-testid="thinking-card"] [data-slot="collapsible-trigger"]').trigger('click')
    await vi.waitFor(() => expect(wrapper.text()).toContain('weighing the options'))
    wrapper.unmount()
  })

  it('keeps the bubble to the user’s words: actions and attachments are not inside its chrome', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'u1',
        role: 'user',
        content: '这个 401 是哪一步报的？',
        attachments: [{ path: 'shot.png', name: 'shot.png', mediaType: 'image/png' }],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    // The bubble is `.u` alone. The hover actions sit under it on the page (a
    // hidden 24px strip inside the bubble is what made every user message read
    // looser than the design), and what the message attached sits in it.
    const bubble = wrapper.find('.u-wrap .u')
    expect(bubble.exists()).toBe(true)
    expect(bubble.text()).toContain('这个 401 是哪一步报的？')
    expect(bubble.find('ul.u-atts').exists()).toBe(true)
    expect(bubble.find('[data-testid="message-copy"]').exists()).toBe(false)
    expect(wrapper.find('.u-wrap > .u-acts [data-testid="message-copy"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('draws a tool row from its card alone, with no bubble for the model payload', async () => {
    // The history DTO stopped sending a tool row's model-facing content (plan
    // 171), and the stream never copied it either: the row means its card.
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'm1',
        role: 'assistant',
        content: '',
        blocks: [{ kind: 'tool', step: { stepId: 's1', toolName: 'shell', summary: '', header: 'Ran cat big.txt', status: 'completed' } }],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()
    const card = wrapper.findComponent({ name: 'ToolCallCard' })
    expect(card.exists()).toBe(true)
    expect(card.props('step').header).toBe('Ran cat big.txt')
    // The row carries no words of its own: no markdown bubble for a content
    // string, and none of a bubble's message actions.
    expect(wrapper.findAllComponents({ name: 'MessageResponse' })).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="message-copy"]')).toHaveLength(0)
    wrapper.unmount()
  })

  it('shows the server-computed most recently used model on a new chat', async () => {
    // The new-chat page never decides a model itself: the chip shows whatever
    // /api/chat/model answers — which the server computes as the agent's most
    // recently used model. Here the server names the chain's second entry, so
    // the chip must say deepseek-chat, not the chain's first.
    //
    // "New chat" is stated by the state itself: with no session open the
    // component reads /chat/model (loadSessionModel); with one open it reads
    // that conversation's own row, which is a different question.
    const sessionIdRef = (fake as { sessionId: { value: string | null } }).sessionId
    sessionIdRef.value = null
    const defaultModel = vi.spyOn(forebrainApi, 'chatModelDefault').mockResolvedValue({
      provider: 'deepseek',
      model: 'deepseek-chat',
      effort: '',
      options: [
        { id: 'm-glm', provider: 'zhipuai', model: 'glm-5.3-flash', label: 'GLM 5.3 Flash', efforts: [], supportsImages: true },
        { id: 'm-chat', provider: 'deepseek', model: 'deepseek-chat', label: 'DeepSeek Chat', efforts: [], supportsImages: false },
      ],
    })
    const bySession = vi.spyOn(forebrainApi, 'sessionModel')
    try {
      const wrapper = await mountView()
      await flushPromises()

      const chip = wrapper.find('[data-testid="model-chip"]')
      expect(chip.exists()).toBe(true)
      expect(chip.text()).toContain('deepseek-chat')
      expect(defaultModel).toHaveBeenCalled()
      expect(bySession).not.toHaveBeenCalled()
      wrapper.unmount()
    } finally {
      defaultModel.mockRestore()
      bySession.mockRestore()
      // The cases after this one read an open conversation.
      sessionIdRef.value = 's1'
    }
  })

  it('draws an image refusal under its message and opens the model menu from it', async () => {
    setLocale('en')
    const sessionModel = vi.spyOn(forebrainApi, 'sessionModel').mockResolvedValue({
      provider: 'deepseek',
      model: 'deepseek-v4-pro',
      effort: '',
      options: [
        { id: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', label: 'DeepSeek V4 Pro', efforts: [], supportsImages: false },
        { id: 'm-flash', provider: 'deepseek', model: 'deepseek-v4-flash', label: 'DeepSeek V4 Flash', efforts: [], supportsImages: true },
      ],
    })
    try {
      ;(fake as { messages: { value: unknown[] } }).messages.value = [
        {
          id: 'u1',
          role: 'user',
          content: '这个 401 是哪一步报的？\n[Image #1]',
          attachments: [{ path: 'shot.png', name: 'shot.png', mediaType: 'image/png' }],
        },
        { id: 'n1', role: 'notice', content: '', imageRefusal: { provider: 'deepseek', model: 'deepseek-v4-pro' } },
      ]
      const wrapper = await mountView()
      await flushPromises()

      const notice = wrapper.find('[data-testid="image-refused-notice"]')
      expect(notice.exists()).toBe(true)
      // The model name is bold and outside the sentence, exactly as the
      // design draws the block; the sentence itself is the viewer's language.
      expect(notice.find('b').text()).toBe('deepseek-v4-pro')
      expect(notice.text()).toContain('does not accept images. The message is kept and was not sent.')
      expect(notice.text()).toContain('This conversation has images. Switch to a model that accepts images, then continue.')
      // The message it refused is still in the thread with its picture.
      expect(wrapper.text()).toContain('这个 401 是哪一步报的？')
      expect(wrapper.text()).toContain('shot.png')

      // The way out is the composer's own model menu, opened from here.
      expect(wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').exists()).toBe(false)
      await wrapper.find('[data-testid="image-refused-switch"]').trigger('click')
      await nextTick()
      expect(wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').exists()).toBe(true)
      wrapper.unmount()
    } finally {
      sessionModel.mockRestore()
    }
  })

  // The three image facts are three sentences, and no one of them may stand in
  // for another: the catalog's "cannot take pictures", the provider's "refused
  // this one, the turn went on without it", and the record's "already refused
  // here, this turn was not sent". Each case asserts its own sentence and that
  // the other two are absent, because a card that said the wrong one would
  // describe something that did not happen.
  const imageRefusalSentences = [
    {
      kind: undefined as 'unsupported' | 'rejected' | 'remembered' | undefined,
      want: 'does not accept images. The message is kept and was not sent.',
      others: [
        'rejected an image in this turn. It was sent as a text note',
        'already refused an image here, so this turn was not sent.',
      ],
    },
    {
      kind: 'rejected' as const,
      want: 'rejected an image in this turn. It was sent as a text note, so the answer cannot see it.',
      others: [
        'does not accept images. The message is kept and was not sent.',
        'already refused an image here, so this turn was not sent.',
      ],
    },
    {
      kind: 'remembered' as const,
      want: 'already refused an image here, so this turn was not sent.',
      others: [
        'does not accept images. The message is kept and was not sent.',
        'rejected an image in this turn. It was sent as a text note',
      ],
    },
  ]
  for (const row of imageRefusalSentences) {
    it(`says the ${row.kind ?? 'unsupported'} image notice in its own words`, async () => {
      setLocale('en')
      const sessionModel = vi.spyOn(forebrainApi, 'sessionModel').mockResolvedValue({
        provider: 'acme',
        model: 'vision-model',
        effort: '',
        options: [],
      })
      try {
        ;(fake as { messages: { value: unknown[] } }).messages.value = [
          { id: 'u1', role: 'user', content: 'look\n[Image #1]' },
          {
            id: 'n1',
            role: 'notice',
            content: '',
            imageRefusal: { provider: 'acme', model: 'vision-model', ...(row.kind ? { kind: row.kind } : {}) },
          },
        ]
        const wrapper = await mountView()
        await flushPromises()

        const notice = wrapper.find('[data-testid="image-refused-notice"]')
        expect(notice.exists()).toBe(true)
        expect(notice.attributes('data-image-refusal-kind')).toBe(row.kind ?? 'unsupported')
        expect(notice.text()).toContain(row.want)
        for (const other of row.others) {
          expect(notice.text()).not.toContain(other)
        }
        // Every kind keeps the same way out.
        expect(notice.text()).toContain('Switch to a model that accepts images, then continue.')
        expect(wrapper.find('[data-testid="image-refused-switch"]').exists()).toBe(true)
        wrapper.unmount()
      } finally {
        sessionModel.mockRestore()
      }
    })
  }

  // A background process's exit note is a card of its own (plan 519): the
  // row's content is the model-facing reminder the runtime wrote, never the
  // reader's words, so the thread draws the card the engine read out of it
  // and never the reminder.
  it('draws a background process exit note as its own card, never the model-facing reminder', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'p1',
        role: 'user',
        origin: 'process',
        content: '<system-reminder>\nBackground process 1 exited: job\nexit_code: 137\nexit_signal: 9\nlog: /tmp/job.log\nrecent_output:\nboom\n</system-reminder>',
        processExitBody: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
        processExitFailed: true,
        processExitCode: 137,
        processExitSignal: 9,
      },
      { id: 'a1', role: 'assistant', content: 'checked the log' },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const card = wrapper.find('[data-testid="process-exit-card"]')
    expect(card.exists()).toBe(true)
    expect(card.attributes('data-state')).toBe('danger')
    expect(card.text()).toContain('Background process exited')
    expect(card.text()).toContain('`job`')
    expect(card.text()).toContain('Exit code 137')
    expect(card.text()).toContain('Signal 9')
    // Never the reader's bubble, and never the raw reminder.
    expect(wrapper.find('.u-wrap').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('<system-reminder>')
    wrapper.unmount()
  })

  // The card's colour reads the structured exit facts alone: a clean exit
  // whose body happens to mention a failure stays the quiet card.
  it('colours a clean process exit by its facts, not by the words in its body', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'p2',
        role: 'user',
        origin: 'process',
        content: '<system-reminder>\nBackground process 2 exited: build\n</system-reminder>',
        processExitBody: '`build`\nexited with code 3 — failed tests',
        processExitFailed: false,
        processExitCode: 0,
        processExitSignal: 0,
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const card = wrapper.find('[data-testid="process-exit-card"]')
    expect(card.exists()).toBe(true)
    expect(card.attributes('data-state')).toBe('ok')
    expect(card.text()).toContain('Exited')
    expect(card.text()).toContain('Exit code 0')
    wrapper.unmount()
  })
})

/**
 * A card's open state lives in its own instance (`:default-open`, plan 161):
 * the v-for key must come from the block, not its position, or a record
 * inserted in the middle — the approval landing before the card it gates —
 * hands the open card's instance to a different call.
 */
describe('ChatView timeline block keys', () => {
  afterEach(() => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  it('keeps a card open when an approval record lands before it', async () => {
    const tool = (stepId: string, target: string): TimelineBlock => ({
      kind: 'tool',
      step: {
        stepId, toolName: 'read_file', status: 'completed',
        cardFacts: { v: 1, tool: 'read_file', status: 'completed', action: 'Read', target },
      },
    })
    const message = {
      id: 'm1', role: 'assistant', content: '',
      blocks: [tool('step-a', 'a.txt'), tool('step-b', 'b.txt')],
    }
    ;(fake as { messages: { value: unknown[] } }).messages.value = [message]
    // mountView 默认把 ToolCallCard stub 掉（stubs: { ToolCallCard: true }）——必须显式
    // 关掉这个 stub 才有 .tool-card 可找；un-stub 的写法照抄同文件 `mountView({ SubagentTab: false })`。
    const wrapper = await mountView({ ToolCallCard: false })
    const cardOf = (header: string) => wrapper.findAll('.tool-card')
      .find((card) => card.text().includes(header))!

    // 展开 B。
    await cardOf('b.txt').find('button').trigger('click')
    expect(cardOf('b.txt').attributes('data-state')).toBe('open')

    // 一条审批记录落到 A 前面：A 与 B 的下标都 +1。
    ;(fake as { messages: { value: unknown[] } }).messages.value = [{
      ...message,
      blocks: [
        { kind: 'approval', id: 'act-1', actionId: 'act-1', actionKind: 'shell', status: 'allowed' } as TimelineBlock,
        tool('step-a', 'a.txt'),
        tool('step-b', 'b.txt'),
      ],
    }]
    await nextTick()
    await nextTick()

    expect(cardOf('b.txt').attributes('data-state')).toBe('open')
    expect(cardOf('a.txt').attributes('data-state')).toBe('closed')
    wrapper.unmount()
  })
})

/**
 * The new-conversation page (plan 029): a chat can only be opened into a
 * project, an unknown directory is trusted once before it is used, a created
 * project is announced, and a directory that is gone is refused with its own
 * sentence.
 */
describe('ChatView new conversation picks a project first', () => {
  const sessionIdRef = () => (fake as { sessionId: { value: string | null } }).sessionId
  const messagesRef = () => (fake as { messages: { value: unknown[] } }).messages
  const sendMock = () => (fake as { send: { mock: { calls: unknown[][] }; mockClear: () => void } }).send

  function project(over: Partial<ProjectRecord>): ProjectRecord {
    return {
      id: 'p', name: 'p', icon: '', description: '', instructions: '', root: '/p', projectKey: '',
      memoryScope: 'shared', resourceAccess: true, pinned: false, createdAt: 0, updatedAt: 0, ...over,
    }
  }

  afterEach(() => {
    sessionIdRef().value = 's1'
    messagesRef().value = []
    sendMock().mockClear()
    vi.restoreAllMocks()
  })

  async function openNewChat(projects: ProjectRecord[]) {
    localStorage.clear()
    sessionIdRef().value = null
    messagesRef().value = []
    vi.spyOn(forebrainApi, 'projectsList').mockResolvedValue(projects)
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    const wrapper = await mountView()
    await flushPromises()
    return wrapper
  }

  async function pickProject(wrapper: Awaited<ReturnType<typeof openNewChat>>, name: string) {
    await wrapper.find('[data-testid="project-pill"]').trigger('click')
    await nextTick()
    const option = wrapper.findAll('.pj-opt').find((row) => row.text().includes(name))!
    await option.trigger('click')
    await nextTick()
  }

  async function submit(wrapper: Awaited<ReturnType<typeof openNewChat>>, text: string) {
    await wrapper.find('textarea').setValue(text)
    await wrapper.find('textarea').trigger('keydown', { key: 'Enter' })
    await flushPromises()
  }

  it('asks the picker for only the projects it can open', async () => {
    const wrapper = await openNewChat([])
    // The composer's pill offers a project it can enter, so its read asks for
    // exactly that (owner 2026-11-28). The project table and the chat drawer's
    // filter read the same list without the flag, and keep a project whose
    // directory is gone — its conversations stay readable there.
    expect(vi.mocked(forebrainApi.projectsList)).toHaveBeenCalledWith({ sort: 'updated', requireDir: true })
    wrapper.unmount()
  })

  it('shows the greeting and the starters for a brand-new chat', async () => {
    const wrapper = await openNewChat([])
    expect(wrapper.find('[data-testid="chat-greeting"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-starters"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="project-pill"]').length).toBe(1)
    wrapper.unmount()
  })

  it('offers a batch project\'s task page instead of a composer', async () => {
    const batch = project({ id: 'b1', name: 'ibs', root: '/work/ibs', projectType: 'batch', trustLevel: 'trusted' })
    const wrapper = await openNewChat([batch])
    const push = vi.spyOn((wrapper.vm as unknown as { $router: { push: () => void } }).$router, 'push')
    await pickProject(wrapper, 'ibs')

    // A batch project takes no conversation: the greeting, the composer and the
    // quick starts give way to one line and the way to the task page.
    expect(wrapper.find('[data-testid="chat-batch-gate"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="chat-greeting"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-starters"]').exists()).toBe(false)
    expect(wrapper.find('.chat-composer').isVisible()).toBe(false)
    expect(wrapper.find('[data-testid="chat-batch-gate"]').text()).toContain('No conversation starts here')

    await wrapper.find('[data-testid="chat-batch-new-task"]').trigger('click')
    // The task page itself arrives with the batch segment; the button already
    // points at it, on the dialog that creates a task.
    expect(push).toHaveBeenCalledWith({ path: '/projects/b1/tasks', query: { new: '1' } })
    wrapper.unmount()
  })

  it('refuses to send with no project picked', async () => {
    const create = vi.spyOn(forebrainApi, 'chatSessionCreate')
    const wrapper = await openNewChat([])
    await submit(wrapper, 'hello')
    expect(create).not.toHaveBeenCalled()
    expect(sendMock()).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="project-pill"]').attributes('aria-invalid')).toBe('true')
    wrapper.unmount()
  })

  it('asks about trust once, and sends only after it is given', async () => {
    const alpha = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'unknown' })
    const create = vi.spyOn(forebrainApi, 'chatSessionCreate').mockResolvedValue({ id: 'new-1', title: '' })
    const trust = vi.spyOn(forebrainApi, 'hostTrustSet').mockResolvedValue({ ok: true, level: 'trusted' })
    const wrapper = await openNewChat([alpha])
    await pickProject(wrapper, 'alpha')

    await submit(wrapper, 'hello')
    // The prompt is up and nothing was sent.
    expect(wrapper.find('.trust-path').exists()).toBe(true)
    expect(create).not.toHaveBeenCalled()
    // Cancel keeps the message unsent.
    await wrapper.findAll('.modal-f .btn')[0].trigger('click')
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    expect(sendMock()).not.toHaveBeenCalled()

    await submit(wrapper, 'hello again')
    await wrapper.findAll('.modal-f .btn')[1].trigger('click')
    await flushPromises()
    expect(trust).toHaveBeenCalledWith('/work/alpha', true)
    expect(create).toHaveBeenCalledWith({ projectId: 'a' })
    expect(sendMock()).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('announces the project it created for a new folder', async () => {
    const folder = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'trusted' })
    vi.spyOn(forebrainApi, 'chatSessionCreate').mockResolvedValue({
      id: 'new-1', title: '', created: true, project: folder,
    })
    const wrapper = await openNewChat([folder])
    await pickProject(wrapper, 'alpha')
    await submit(wrapper, 'hello')
    expect(wrapper.find('[data-testid="created-project-line"]').exists()).toBe(true)
    expect(sendMock()).toHaveBeenCalled()
    wrapper.unmount()
  })

  it('reports a directory that is gone with its own sentence', async () => {
    const gone = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'trusted' })
    vi.spyOn(forebrainApi, 'chatSessionCreate').mockRejectedValue(new Error('session_directory_missing'))
    const wrapper = await openNewChat([gone])
    await pickProject(wrapper, 'alpha')
    await submit(wrapper, 'hello')
    expect(sendMock()).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('/work/alpha')
    expect(wrapper.text()).toContain('no longer exists')
    wrapper.unmount()
  })

  // A model picked before the conversation exists shows the effort the model
  // page configured for it (plan 300): the pick is held without an effort, and
  // the row its first message opens is what pins the configured level — so the
  // write must not name one, or the setting would be overridden by a blank.
  it('a model picked on a new chat shows its configured effort and is saved without one', async () => {
    const alpha = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'trusted' })
    vi.spyOn(forebrainApi, 'chatSessionCreate').mockResolvedValue({ id: 'new-1', title: '' })
    vi.spyOn(forebrainApi, 'chatModelDefault').mockResolvedValue({
      modelId: 'm-a',
      provider: 'p',
      model: 'a',
      effort: '',
      options: [
        { id: 'm-a', provider: 'p', model: 'a', label: 'a', efforts: [] },
        { id: 'm-b', provider: 'p', model: 'b', label: 'b', efforts: ['low', 'high'], defaultEffort: 'high' },
      ],
    })
    const save = vi.spyOn(forebrainApi, 'saveSessionModel').mockResolvedValue({
      modelId: 'm-b', provider: 'p', model: 'b', effort: 'high',
    })
    const wrapper = await openNewChat([alpha])
    await pickProject(wrapper, 'alpha')

    // No levels for the model in force: there is nothing to pick, so no chip.
    expect(wrapper.find('[data-testid="effort-chip"]').exists()).toBe(false)

    await wrapper.find('[data-testid="model-chip"]').trigger('click')
    await nextTick()
    await wrapper.find('[data-testid="model-option-b"]').trigger('click')
    await flushPromises()

    // The chip already reads the configured level — the person sees what the
    // conversation will run on, before it exists. (The level's own wording is
    // Chinese, which is what the product calls it.)
    setLocale('zh')
    await nextTick()
    try {
      expect(wrapper.find('[data-testid="effort-chip"]').text()).toContain('高')
    } finally {
      setLocale('en')
    }

    await submit(wrapper, 'hello')
    expect(save).toHaveBeenCalledTimes(1)
    expect(save.mock.calls[0][0]).toBe('new-1')
    expect(save.mock.calls[0][1]).toMatchObject({ modelId: 'm-b', provider: 'p', model: 'b' })
    expect(save.mock.calls[0][1]).not.toHaveProperty('effort')
    wrapper.unmount()
  })

  // A new chat opened from a conversation starts on the model that
  // conversation runs on (owner 2026-12-18): the page names the conversation
  // it left, the server answers its live model marked as inherited, and the
  // first message pins it — effort included — as the new conversation's own
  // row, the same write a picked chip rides.
  it('a new chat opened from a conversation inherits its model and pins it on the first message', async () => {
    const alpha = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'trusted' })
    const options = [
      { id: 'm-a', provider: 'p', model: 'a', label: 'a', efforts: [] },
      { id: 'm-b', provider: 'p', model: 'b', label: 'b', efforts: ['low', 'high'], defaultEffort: 'low' },
    ]
    vi.spyOn(forebrainApi, 'projectsList').mockResolvedValue([alpha])
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    vi.spyOn(forebrainApi, 'chatSessionCreate').mockResolvedValue({ id: 'new-1', title: '' })
    vi.spyOn(forebrainApi, 'sessionModel').mockResolvedValue({
      modelId: 'm-b', provider: 'p', model: 'b', effort: 'high', options,
    })
    const defaultModel = vi.spyOn(forebrainApi, 'chatModelDefault').mockResolvedValue({
      modelId: 'm-b', provider: 'p', model: 'b', effort: 'high', inheritedFrom: 's1', options,
    })
    const save = vi.spyOn(forebrainApi, 'saveSessionModel').mockResolvedValue({
      modelId: 'm-b', provider: 'p', model: 'b', effort: 'high',
    })
    const wrapper = await mountView()
    await flushPromises()

    // Leaving the open conversation for a new chat names it as the source.
    sessionIdRef().value = null
    await flushPromises()
    expect(defaultModel).toHaveBeenCalledWith('s1')
    expect(wrapper.find('[data-testid="model-chip"]').text()).toContain('b')
    // The inherited effort is what the chip shows — the source pinned high,
    // not the level the model page configures (low).
    expect(wrapper.find('[data-testid="effort-chip"]').text()).toContain('high')

    await pickProject(wrapper, 'alpha')
    await submit(wrapper, 'hello')
    expect(save).toHaveBeenCalledTimes(1)
    expect(save.mock.calls[0][0]).toBe('new-1')
    expect(save.mock.calls[0][1]).toEqual({ modelId: 'm-b', provider: 'p', model: 'b', effort: 'high' })
    wrapper.unmount()
  })

  // When the server could not inherit (the source has nothing live), the
  // answer carries no mark and the page holds no draft: the conversation its
  // first message opens stays row-less, and the row-less rule answers — the
  // fallback /new keeps, not a pinned copy of the derived default.
  it('a new chat whose source has nothing live pins no model row', async () => {
    const alpha = project({ id: 'a', name: 'alpha', root: '/work/alpha', trustLevel: 'trusted' })
    const options = [{ id: 'm-a', provider: 'p', model: 'a', label: 'a', efforts: [] }]
    vi.spyOn(forebrainApi, 'projectsList').mockResolvedValue([alpha])
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
    vi.spyOn(forebrainApi, 'chatSessionCreate').mockResolvedValue({ id: 'new-1', title: '' })
    vi.spyOn(forebrainApi, 'sessionModel').mockResolvedValue({
      modelId: 'm-a', provider: 'p', model: 'a', effort: '', options,
    })
    const defaultModel = vi.spyOn(forebrainApi, 'chatModelDefault').mockResolvedValue({
      modelId: 'm-a', provider: 'p', model: 'a', effort: '', options,
    })
    const save = vi.spyOn(forebrainApi, 'saveSessionModel')
    const wrapper = await mountView()
    await flushPromises()

    sessionIdRef().value = null
    await flushPromises()
    expect(defaultModel).toHaveBeenCalledWith('s1')

    await pickProject(wrapper, 'alpha')
    await submit(wrapper, 'hello')
    expect(save).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

/**
 * The conversation's own row in the shell's top bar (plan 016 step 1): the
 * page fills the shared slot with its title, project tag, model, heartbeat
 * and workbench toggle — and a conversation that does not exist yet carries
 * no heartbeat, because there is nothing for it to ask again.
 */
describe('ChatView fills the shell top bar', () => {
  const sessionIdRef = () => (fake as { sessionId: { value: string | null } }).sessionId

  function topbarNodes() {
    const content = useTopbarContent().value
    expect(content).not.toBeNull()
    return [...(content?.leading?.() ?? []), ...(content?.trailing?.() ?? [])]
  }

  function isHeartbeat(node: { type: unknown }): boolean {
    const type = node.type as { name?: string; __name?: string } | string
    return typeof type === 'string'
      ? false
      : Boolean(type?.name === 'SessionHeartbeat' || type?.__name === 'SessionHeartbeat')
  }

  it('carries the title, the workbench toggle and the heartbeat of an open conversation', async () => {
    sessionIdRef().value = 's1'
    const wrapper = await mountView()
    const nodes = topbarNodes()
    expect(nodes.some((node) => node.props?.['data-testid'] === 'chat-session-title')).toBe(true)
    expect(nodes.some((node) => node.props?.['data-testid'] === 'workbench-toggle')).toBe(true)
    // The heartbeat travels with the conversation's row.
    expect(nodes.some(isHeartbeat)).toBe(true)
    wrapper.unmount()
  })

  it('names an untitled conversation the way the engine will', async () => {
    // The server has not written the title yet: the bar already reads what the
    // first message will name it — first line, at most 50 characters (plan 072).
    sessionIdRef().value = 's1'
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: `${'a'.repeat(60)}\nsecond line` },
    ]
    const wrapper = await mountView()
    const title = (useTopbarContent().value?.leading?.() ?? [])
      .find((node) => node.props?.['data-testid'] === 'chat-session-title')
    expect(title?.children).toBe(`${'a'.repeat(50)}...`)
    wrapper.unmount()
  })

  it('carries nothing for a conversation that does not exist yet', async () => {
    // A new chat names nothing and has no third column to open: its top bar
    // starts empty and fills on the first message (plan 072).
    sessionIdRef().value = null
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    const wrapper = await mountView()
    expect(useTopbarContent().value?.leading?.() ?? []).toEqual([])
    expect(topbarNodes()).toEqual([])
    wrapper.unmount()
    sessionIdRef().value = 's1'
  })
})

/**
 * The conversation's anchors (plan 548): the top bar's way into the prompt
 * list appears with the first prompt the person sent, and every prompt they
 * sent carries the marker the anchor rail jumps by — never a message the
 * runtime sent on their behalf.
 */
describe('ChatView session anchors', () => {
  const sessionIdRef = () => (fake as { sessionId: { value: string | null } }).sessionId
  const messagesRef = () => (fake as { messages: { value: ChatMessage[] } }).messages
  const trailing = () => useTopbarContent().value?.trailing?.() ?? []
  const toggle = () => trailing().find((node) => node.props?.['data-testid'] === 'session-anchors-toggle')

  afterEach(() => {
    sessionIdRef().value = 's1'
    messagesRef().value = []
    vi.clearAllMocks()
  })

  it('shows the anchors toggle when the conversation has prompts, and toggles it on click', async () => {
    messagesRef().value = [
      { id: 'u1', role: 'user', content: '第一条提问' },
      { id: 'a1', role: 'assistant', content: '' },
      { id: 'u2', role: 'user', content: '第二条提问' },
    ]
    const wrapper = await mountView()
    await nextTick()

    const first = toggle()
    expect(first, 'a conversation with prompts offers the anchor list').toBeTruthy()
    expect(first?.props?.['aria-haspopup']).toBe('listbox')
    expect(first?.props?.['aria-expanded']).toBe('false')
    const kids = Array.isArray(first?.children) ? (first?.children as Array<{ props?: Record<string, unknown>; children?: unknown }>) : []
    expect(kids.some((child) => child.props?.class === 'forebrain-chip-count' && child.children === '2')).toBe(true)

    ;(first?.props as { onClick?: () => void }).onClick?.()
    await nextTick()
    expect(toggle()?.props?.['aria-expanded']).toBe('true')
    ;(toggle()?.props as { onClick?: () => void }).onClick?.()
    await nextTick()
    expect(toggle()?.props?.['aria-expanded']).toBe('false')
    wrapper.unmount()
  })

  it('shows no anchors toggle without prompts, and none on the new-chat page', async () => {
    messagesRef().value = [{ id: 'a1', role: 'assistant', content: '' }]
    let wrapper = await mountView()
    await nextTick()
    expect(toggle()).toBeUndefined()
    wrapper.unmount()

    sessionIdRef().value = null
    messagesRef().value = []
    wrapper = await mountView()
    await nextTick()
    expect(toggle()).toBeUndefined()
    wrapper.unmount()
  })

  it('marks only the prompts the person sent with data-session-anchor', async () => {
    messagesRef().value = [
      { id: 'u1', role: 'user', content: '我自己的提问' },
      { id: 'h1', role: 'user', content: '心跳发来的话', origin: 'heartbeat' },
      { id: 'p1', role: 'user', content: '另一个代理的信', origin: 'peer' },
      { id: 'a1', role: 'assistant', content: '' },
    ]
    const wrapper = await mountView()
    await nextTick()

    const wraps = wrapper.findAll('.u-wrap')
    // The heartbeat's words are drawn in the thread too, but they are not a
    // prompt the person sent: only the one marker exists.
    expect(wraps.length).toBeGreaterThanOrEqual(2)
    expect(wraps[0].attributes('data-session-anchor')).toBeDefined()
    const heartbeatWrap = wraps.find((wrap) => wrap.text().includes('心跳发来的话'))
    expect(heartbeatWrap?.attributes('data-session-anchor')).toBeUndefined()
    expect(wrapper.findAll('.u-wrap[data-session-anchor]')).toHaveLength(1)
    wrapper.unmount()
  })
})

describe('ChatView opens on the new-conversation page', () => {
  const sessionIdRef = () => (fake as { sessionId: { value: string | null } }).sessionId
  const resetSpy = () => (fake as { resetForNewChat: ReturnType<typeof vi.fn> }).resetForNewChat

  beforeEach(() => resetSpy().mockClear())

  afterEach(() => {
    persistLastSessionId(null)
    sessionIdRef().value = 's1'
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  it('stays on the new chat at the root path instead of reopening the last conversation', async () => {
    // The browser remembers a conversation from an earlier visit; the home
    // page is the new-conversation page now, so nothing navigates away from it
    // (plan 072).
    persistLastSessionId('s-last')
    sessionIdRef().value = null
    const router = makeRouter()
    const replace = vi.spyOn(router, 'replace')
    const wrapper = await mountView({}, router)
    await flushPromises()
    expect(replace).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="chat-greeting"]').exists()).toBe(true)
    // Nothing was open, so nothing is cleared.
    expect(resetSpy()).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('closes the workbench when the address bar loses its conversation', async () => {
    const workbench = useWorkbench()
    sessionIdRef().value = 's1'
    const router = makeRouter()
    const wrapper = await mountView({}, router, '/?session=s1')
    await flushPromises()
    const hasToggle = () => (useTopbarContent().value?.trailing?.() ?? [])
      .some((node) => node.props?.['data-testid'] === 'workbench-toggle')
    // The third column is open on a conversation…
    workbench.open.value = true
    expect(hasToggle()).toBe(true)
    // …and asking for a new chat leaves it behind with the conversation.
    await router.replace({ query: { session: undefined } })
    await flushPromises()
    expect(workbench.open.value).toBe(false)
    // The thread goes with it: the new-chat page is the page itself, so the
    // conversation that was on screen must not stay there (plan 072).
    expect(resetSpy()).toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('ChatView rewind to a message (plan 033)', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.clearAllMocks()
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  function seedThread() {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'rewind to me please', rowId: 11 },
      { id: 'a1', role: 'assistant', content: 'answered' },
    ]
  }

  it('offers the rewind and copy actions on a user message', async () => {
    seedThread()
    const wrapper = await mountView()
    await nextTick()
    const rewind = wrapper.find('[data-testid="message-rewind"]')
    expect(rewind.exists()).toBe(true)
    expect(wrapper.find('[data-testid="message-copy"]').exists()).toBe(true)
    expect((rewind.element as HTMLButtonElement).disabled).toBe(false)
    wrapper.unmount()
  })

  it('opens the dialog, restores, and leaves the undo line', async () => {
    seedThread()
    vi.spyOn(forebrainApi, 'rewindPreview').mockResolvedValue({
      anchorMessageId: 11,
      anchorText: 'rewind to me please',
      files: [{ path: 'pkg/a.go', added: 2, removed: 1, changedAfter: false, created: false }],
    })
    vi.spyOn(forebrainApi, 'rewind').mockResolvedValue({ anchorText: 'rewind to me please', mode: 'both', restored: ['pkg/a.go'] })
    const wrapper = await mountView()
    await nextTick()
    await wrapper.find('[data-testid="message-rewind"]').trigger('click')
    await flushPromises()
    // The dialog shows the message and the three modes.
    expect(wrapper.text()).toContain('Code and conversation')
    expect(wrapper.text()).toContain('Conversation only')
    expect(wrapper.text()).toContain('Code only')
    expect(wrapper.find('.rw-files').exists()).toBe(true)

    await wrapper.find('[data-testid="rewind-restore"]').trigger('click')
    await flushPromises()
    await nextTick()
    expect(forebrainApi.rewind).toHaveBeenCalledWith('s1', expect.objectContaining({ messageId: 11, mode: 'both' }))
    expect(wrapper.find('[data-testid="rewind-undo-line"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('hides the file list in conversation-only mode', async () => {
    seedThread()
    vi.spyOn(forebrainApi, 'rewindPreview').mockResolvedValue({
      anchorMessageId: 11,
      anchorText: 'rewind to me please',
      files: [{ path: 'pkg/a.go', added: 1, removed: 0, changedAfter: true, created: false }],
    })
    const wrapper = await mountView()
    await nextTick()
    await wrapper.find('[data-testid="message-rewind"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.rw-files').exists()).toBe(true)
    const chatOnly = wrapper.findAll('.rw-modes .rc').find((b) => b.text().includes('Conversation only'))
    await chatOnly!.trigger('click')
    await nextTick()
    expect(wrapper.find('.rw-files').exists()).toBe(false)
    wrapper.unmount()
  })
})

// The workbench's 变更文件 tab follows the savepoint gate (plan 565): batch
// conversations and sessions whose project cannot rewind files hide it, an
// office conversation with a live root keeps it.
describe('ChatView workbench changes tab follows the savepoint gate', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.clearAllMocks()
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    useWorkbench().open.value = false
  })

  // The recording stub declares exactly the prop this test reads, so the
  // binding ChatView passes is what the assertion sees.
  const benchSpy = defineComponent({
    props: { hideChanges: { type: Boolean, default: false } },
    template: '<aside data-testid="bench-spy" />',
  })

  async function mountWithSession(sessionType: string | undefined, savepointSupported: boolean | undefined) {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'rewind to me please', rowId: 11 },
      { id: 'a1', role: 'assistant', content: 'answered' },
    ]
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1',
      title: 't',
      projectType: sessionType,
      savepointSupported,
      project: { id: 'p1', name: 'p', root: '/work/proj' },
    } as never)
    const wrapper = await mountView({ ChatWorkbench: benchSpy })
    await flushPromises()
    // The mount's own route watch closes the column for a bare address; the
    // person's click (and this test) open it afterwards.
    useWorkbench().open.value = true
    await flushPromises()
    await nextTick()
    return wrapper
  }

  it('hides the tab for an office session whose scope cannot rewind files', async () => {
    const wrapper = await mountWithSession('office', false)
    const bench = wrapper.find('[data-testid="bench-spy"]')
    expect(bench.exists()).toBe(true)
    expect(wrapper.findComponent(benchSpy)!.props('hideChanges')).toBe(true)
    wrapper.unmount()
  })

  it('keeps the tab for an office session that can rewind files', async () => {
    const wrapper = await mountWithSession('office', true)
    expect(wrapper.find('[data-testid="bench-spy"]').exists()).toBe(true)
    expect(wrapper.findComponent(benchSpy)!.props('hideChanges')).toBe(false)
    wrapper.unmount()
  })

  it('hides the tab for a batch session', async () => {
    const wrapper = await mountWithSession('batch', true)
    expect(wrapper.find('[data-testid="bench-spy"]').exists()).toBe(true)
    expect(wrapper.findComponent(benchSpy)!.props('hideChanges')).toBe(true)
    wrapper.unmount()
  })
})

/**
 * Saving an attachment into the project (plan 030): a file added to the
 * composer — picked, dropped or pasted — pops the "save to" dialog at once,
 * the upload runs on confirm into the directory the user chose, and a confirm
 * leaves the file in the composer's attachment strip. The upload no longer
 * waits for the send.
 */
describe('ChatView saves attachments into the project', () => {
  beforeAll(() => {
    // The composer's own add path calls URL.createObjectURL on each attached
    // file; jsdom's shim cannot take a File made in a test.
    ;(URL as unknown as { createObjectURL: () => string }).createObjectURL = () => 'blob:mock'
    ;(URL as unknown as { revokeObjectURL: () => void }).revokeObjectURL = () => {}
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  async function pasteImage(wrapper: Awaited<ReturnType<typeof mountView>>, file: File) {
    await wrapper.find('textarea').trigger('paste', {
      clipboardData: { items: [{ kind: 'file', getAsFile: () => file }] },
    })
    await flushPromises()
  }

  it('pops the dialog on paste and uploads into the chosen directory on confirm', async () => {
    const upload = vi.spyOn(forebrainApi, 'filesUpload').mockResolvedValue({ fileId: 'f1' })
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1', title: '', project: { id: 'p1', name: 'demo', root: '/p', lastAttachDir: 'docs' },
    })
    vi.spyOn(forebrainApi, 'projectDirs').mockResolvedValue({ path: '', entries: [] })

    const wrapper = await mountView({ teleport: InlineTeleport })
    await flushPromises()
    const file = new File(['x'], 'shot.png', { type: 'image/png' })
    await pasteImage(wrapper, file)

    // The dialog is up, nothing has uploaded yet.
    const confirm = wrapper.find('[data-testid="attach-confirm"]')
    expect(confirm.exists()).toBe(true)
    expect(upload).not.toHaveBeenCalled()

    await confirm.trigger('click')
    await flushPromises()
    // The upload ran into the project's last attach directory, and the file is
    // now in the composer's strip.
    expect(upload).toHaveBeenCalledWith(file, 's1', 'docs')
    expect(wrapper.text()).toContain('shot.png')
    expect(wrapper.find('[data-testid="attach-confirm"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('drops the file when the dialog is cancelled', async () => {
    const upload = vi.spyOn(forebrainApi, 'filesUpload').mockResolvedValue({ fileId: 'f1' })
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1', title: '', project: { id: 'p1', name: 'demo', root: '/p', lastAttachDir: '' },
    })
    vi.spyOn(forebrainApi, 'projectDirs').mockResolvedValue({ path: '', entries: [] })

    const wrapper = await mountView({ teleport: InlineTeleport })
    await flushPromises()
    await pasteImage(wrapper, new File(['x'], 'shot.png', { type: 'image/png' }))
    await wrapper.find('[data-testid="attach-cancel"]').trigger('click')
    await flushPromises()

    expect(upload).not.toHaveBeenCalled()
    expect(wrapper.text()).not.toContain('shot.png')
    wrapper.unmount()
  })
})

/**
 * The composer's mode switch: Agent or Plan rides the gateway's switch_mode op
 * for the open conversation, never a slash command. The web input box sends
 * only skills and the few built-ins with no panel of their own, so the chip is
 * the way to change mode — and a refused switch surfaces as the composer's
 * own notice rather than a sent message.
 */
describe('ChatView mode switch', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  async function choosePlan(wrapper: Awaited<ReturnType<typeof mountView>>) {
    await wrapper.find('[data-testid="composer-plus"]').trigger('click')
    await wrapper.find('[data-testid="plus-plan-switch"]').trigger('click')
    await flushPromises()
  }

  it('switches the open conversation through the gateway op, not a send', async () => {
    const wrapper = await mountView()
    await choosePlan(wrapper)
    expect(fake.switchMode).toHaveBeenCalledWith('plan', { sessionId: 's1' })
    expect(fake.send).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('shows a refused switch as the composer’s own notice', async () => {
    ;(fake.switchMode as ReturnType<typeof vi.fn>).mockRejectedValueOnce(new Error('mode switch refused'))
    const wrapper = await mountView()
    await choosePlan(wrapper)
    expect(wrapper.text()).toContain('mode switch refused')
    expect(fake.send).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

/**
 * What the timeline draws of a turn: its cards, its thinking and its answers,
 * with the gates wherever they sit and the run's checklist at the line it opens.
 */
describe('ChatView timeline', () => {
  afterEach(() => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    localStorage.clear()
  })

  function seedRun() {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'look at the directory' },
      {
        id: 'a1',
        role: 'assistant',
        content: '',
        blocks: [
          { kind: 'thinking', text: 'weighing the options', open: false, startedAt: 0, durationMs: 12000 },
          { kind: 'tool', step: { stepId: 'call-1', toolName: 'shell', summary: 'ran ls' } },
          { kind: 'assistant', text: 'the listing is empty', open: false },
          {
            kind: 'approval', id: 'ap-1', actionId: 'act-1', actionKind: 'shell',
            status: 'approved', confirmation: 'Allowed',
          },
        ],
      },
    ]
  }

  /**
   * The gate cards the timeline drew: the live card at the end of the thread
   * (which carries no block) is a different thing, and stays out of the count.
   */
  function decidedGates(wrapper: Awaited<ReturnType<typeof mountView>>) {
    return wrapper.findAllComponents({ name: 'ApprovalCard' }).filter((card) => Boolean(card.props('block')))
  }

  it('draws the run’s cards, its thinking and its answers', async () => {
    setLocale('en')
    seedRun()
    const wrapper = await mountView()
    await vi.waitFor(() => {
      expect(wrapper.findAllComponents({ name: 'ToolCallCard' }).length).toBe(1)
      expect(wrapper.text()).toContain('the listing is empty')
    })
    expect(decidedGates(wrapper).length).toBe(1)
    // The thinking card is drawn (its caption is), folded: the run's reasoning
    // is behind it, not sprayed into the answer.
    expect(wrapper.text()).toContain('Thought for 12s')
    expect(wrapper.text()).not.toContain('weighing the options')
    await flushPromises()
    wrapper.unmount()
  })

  it('draws the run’s checklist (owner 2026-10-20)', async () => {
    setLocale('en')
    // A turn that produced a checklist, in both shapes the timeline carries:
    // the update card the engine pushes and the plan block a plan-mode run leaves.
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'read the directory' },
      {
        id: 'a1',
        role: 'assistant',
        content: '',
        blocks: [{ kind: 'assistant', text: 'the listing is empty', open: false }],
        planUpdates: [{
          title: 'Updated Plan',
          completed: 1,
          total: 2,
          items: [
            { id: 't1', content: 'read the directory', status: 'completed' },
            { id: 't2', content: 'summarise it', status: 'pending' },
          ],
        }],
        planBlocks: [{ plan: { planId: 'p1', question: 'how should I read it?', steps: [{ stepId: 's1', description: 'list then read' }] } }],
      },
    ]

    const drawn = await mountView()
    await vi.waitFor(() => expect(drawn.text()).toContain('the listing is empty'))
    expect(drawn.findAllComponents({ name: 'PlanUpdateCard' }).length).toBe(1)
    expect(drawn.find('[data-plan-block]').exists()).toBe(true)
    await flushPromises()
    drawn.unmount()
  })
})

/**
 * The project's undecided MCP and language-server entries (plan 113): the
 * conversation that would load them asks once, on one panel, and the whole
 * answer is recorded at once — closing the panel is the same decline.
 */
describe('ChatView project servers consent', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  function seedProjectSessionApi() {
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1',
      title: 'Proj chat',
      project: { id: 'p1', name: 'proj', root: '/tmp/proj' },
    })
  }

  const pendingRows = {
    mcp: [{ name: 'caveman', detail: 'npx -y caveman-shrink', fingerprint: 'fp-caveman' }],
    lsp: [{ name: 'gopls', detail: 'gopls serve', fingerprint: 'fp-gopls' }],
    autoAllow: false,
  }

  const rebind = () => (fake as { rebindSessionObserver: { mock: { calls: unknown[][] } } }).rebindSessionObserver.mock.calls

  it('asks about both kinds on one panel and records the whole answer', async () => {
    setLocale('zh')
    seedProjectSessionApi()
    const pending = vi.spyOn(forebrainApi, 'projectServersPending').mockResolvedValue(pendingRows)
    const consent = vi.spyOn(forebrainApi, 'projectServersConsent').mockResolvedValue({ ok: true })
    const wrapper = await mountView({ Teleport: InlineTeleport })
    await flushPromises()

    const dialog = wrapper.find('[data-testid="project-servers-consent"]')
    expect(dialog.exists()).toBe(true)
    expect(dialog.text()).toContain('2 个服务要在本项目运行')
    expect(dialog.text()).toContain('MCP')
    expect(dialog.text()).toContain('语言服务器')

    // The language server left unchecked is declined with the same answer.
    await wrapper.find('[data-testid="project-servers-check-gopls"]').trigger('click')
    await wrapper.find('[data-testid="project-servers-confirm"]').trigger('click')
    await flushPromises()

    expect(consent).toHaveBeenCalledWith('p1', {
      mcp: [{ name: 'caveman', fingerprint: 'fp-caveman', allow: true }],
      lsp: [{ name: 'gopls', fingerprint: 'fp-gopls', allow: false }],
      alwaysAllow: false,
    })
    // The re-read decides whether anything is still asking, and the
    // conversation is bound again so the allowed entry is up in this one.
    // (A session-info refresh re-asks too, so the count is a floor, not an
    // exact number.)
    expect(pending.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(rebind().length).toBe(1)
    wrapper.unmount()
  })

  it('records closing the dialog as declining every listed entry', async () => {
    setLocale('zh')
    seedProjectSessionApi()
    vi.spyOn(forebrainApi, 'projectServersPending').mockResolvedValue(pendingRows)
    const consent = vi.spyOn(forebrainApi, 'projectServersConsent').mockResolvedValue({ ok: true })
    const wrapper = await mountView({ Teleport: InlineTeleport })
    await flushPromises()

    expect(wrapper.find('[data-testid="project-servers-consent"]').exists()).toBe(true)
    await wrapper.find('.forebrain-modal-close').trigger('click')
    await flushPromises()

    expect(consent).toHaveBeenCalledWith('p1', {
      mcp: [{ name: 'caveman', fingerprint: 'fp-caveman', allow: false }],
      lsp: [{ name: 'gopls', fingerprint: 'fp-gopls', allow: false }],
      alwaysAllow: false,
    })
    wrapper.unmount()
  })

  it('stays closed when the project has nothing to ask about', async () => {
    setLocale('zh')
    seedProjectSessionApi()
    vi.spyOn(forebrainApi, 'projectServersPending').mockResolvedValue({ mcp: [], lsp: [], autoAllow: false })
    const wrapper = await mountView({ Teleport: InlineTeleport })
    await flushPromises()

    expect(wrapper.find('[data-testid="project-servers-consent"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ChatView activity line', () => {
  afterEach(() => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
  })

  /**
   * One turn — a thought, its words, two calls, a compaction — folds its work
   * behind one handle and ends on its answer (owner 2026-11-28; plan 563).
   * Inside the fold the blocks hang on one activity line, each on a node: the
   * brain for the thought, the call's own state for each call. The turn's last
   * words are the answer, drawn in the reader's own column rather than on the
   * line. The lifecycle card (a compaction) is a step of that same line now,
   * with no node of its own.
   */
  it('hangs one turn’s blocks on one line, one node each', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'go' },
      {
        id: 'a1', role: 'assistant', content: '',
        blocks: [
          { kind: 'thinking', text: 'weighing the options', open: false, startedAt: 0, durationMs: 12000 },
          { kind: 'assistant', text: 'here is the answer', open: false },
          { kind: 'tool', step: { stepId: 'c1', toolName: 'shell', summary: 'ran ls', header: 'Ran ls', status: 'completed' } },
          { kind: 'tool', step: { stepId: 'c2', toolName: 'read_file', summary: 'read a.go', header: 'Read a.go lines 1-9', status: 'failed', error: 'boom' } },
          { kind: 'compaction', id: 'compaction:k1', compaction: {} },
        ],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    // One line for the turn; the compaction card hangs on it too (plan 563).
    const lines = wrapper.findAllComponents(ActivityLine)
    expect(lines).toHaveLength(1)
    // The answer left the line: a thought, two calls and the compaction remain.
    const steps = wrapper.findAllComponents(ActivityStep)
    expect(steps).toHaveLength(4)
    // The nodes: the brain and each call's state — the failed one drawn as the
    // cross, the done one as the tick.
    const statusNodes = wrapper.findAll('.tool-status.tool-status--node')
    expect(statusNodes).toHaveLength(2)
    expect(statusNodes[0]!.classes()).toContain('tool-status--done')
    expect(statusNodes[1]!.classes()).toContain('tool-status--error')
    expect(wrapper.find('.activity-node--think').exists()).toBe(true)
    expect(wrapper.find('.activity-node--say').exists()).toBe(false)
    // The answer is the turn's own column, outside the fold.
    const answer = wrapper.get('.turn-answer')
    expect(answer.text()).toContain('here is the answer')
    expect(wrapper.find('[data-testid="activity-fold"] .turn-answer').exists()).toBe(false)
    // The handle says the fold's state alone: no step tally, and the failure
    // is a node inside, not copy on the handle (owner 2026-11-28).
    const handle = wrapper.get('[data-testid="activity-fold-handle"]')
    expect(handle.text()).toContain('Done')
    expect(handle.text()).not.toContain('steps')
    expect(handle.text()).not.toContain('failed')
    wrapper.unmount()
  })

  /**
   * The fold opens the turn instead of closing it: the run's worked line is
   * the handle, and the turn no longer draws a second one at its tail.
   */
  it('opens the turn with the worked line and draws no closing one', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'go' },
      {
        id: 'a1', role: 'assistant', content: '', workedDurationMs: 12_000,
        blocks: [
          { kind: 'tool', step: { stepId: 'c1', toolName: 'shell', summary: 'ran ls', header: 'Ran ls', status: 'completed' } },
          { kind: 'assistant', text: 'done', open: false },
        ],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(1)
    expect(wrapper.get('[data-testid="activity-fold-handle"]').text()).toContain('Worked for 12s')
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    // A settled turn is folded: the reader meets the answer first.
    expect(folds[0]!.classes()).not.toContain('is-open')
    await wrapper.get('[data-testid="activity-fold-handle"]').trigger('click')
    expect(wrapper.get('[data-testid="activity-fold"]').classes()).toContain('is-open')
    wrapper.unmount()
  })

  /**
   * A turn waiting on a decision is open, so nothing inside it sits behind the
   * fold head (owner 2026-11-28). The plan approval waits at the input's place
   * rather than on a tool card, so it is the conversation's own pending plan
   * approval that makes the planner's turn — the last assistant message —
   * awaiting: the reviewer it dispatched stays reachable while it runs.
   */
  it('keeps the planner’s turn open while its plan approval waits', async () => {
    setLocale('en')
    const turn = (id: string, answer: string) => ({
      id, role: 'assistant', content: '',
      blocks: [
        { kind: 'tool', step: { stepId: `c-${id}`, toolName: 'shell', summary: 'ran ls', header: 'Ran ls', status: 'completed' } },
        { kind: 'assistant', text: answer, open: false },
      ],
    })
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', role: 'user', content: 'go' },
      turn('a1', 'read the layout'),
      { id: 'u2', role: 'user', content: 'plan it' },
      turn('a2', 'here is the plan'),
    ]
    const list = vi.spyOn(forebrainApi, 'actionsList').mockResolvedValue([
      { id: 'act-plan', kind: 'exit_plan_mode', status: 'pending', payloadJson: '{}', createdAt: 0, updatedAt: 0 },
    ])
    const request = vi.spyOn(forebrainApi, 'sessionApprovalRequest').mockRejectedValue(new Error('the dock is stubbed here'))
    const wrapper = await mountView({ PlanApprovalDock: true })
    await flushPromises()

    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(2)
    // The planner's turn — the last assistant message — waits on the reader.
    expect(folds[1]!.attributes('data-state')).toBe('awaiting')
    expect(folds[1]!.classes()).toContain('is-open')
    // The earlier turn settled before the plan was ever asked about.
    expect(folds[0]!.attributes('data-state')).toBe('done')
    expect(folds[0]!.classes()).not.toContain('is-open')
    wrapper.unmount()
    list.mockRestore()
    request.mockRestore()
  })

  // Plan 563: one real user prompt owns one conversation turn. A same-run peer
  // letter, two assistant fragments and the turn diff fold into one turn; only
  // the settled last answer and the delivery group stay outside.
  it('folds a same-run peer letter, two answers and the turn diff into one turn', async () => {
    setLocale('en')
    const written = artifactView('s1', {
      id: 'art-1', runId: 'r1', origin: 'model', name: 'App.vue', title: 'App.vue', kind: 'text', preview: 'text', size: 10,
      path: '/repo/editors/vscode/webview/src/App.vue',
    })
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', rowId: 1, role: 'user', content: 'redesign the cards' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: '中间汇报', blocks: [
        { kind: 'thinking', text: '先检查', open: false, startedAt: 0, durationMs: 100 },
        { kind: 'assistant', text: '中间汇报', open: false },
      ] },
      { id: 'p1', rowId: 3, role: 'user', origin: 'peer', runId: 'r1', beginsConversationTurn: false, content: '', peerFromName: 'reviewer', peerMark: 'rv', peerTone: 1, peerBody: '评审意见' },
      { id: 'a2', rowId: 4, role: 'assistant', runId: 'r1', content: '最终答复', completedNormally: true,
        workedDurationMs: 12000, runFinishedAt: '2026-12-22T08:00:00Z', artifacts: written ? [written] : [],
        blocks: [{ kind: 'assistant', text: '最终答复', open: false }] },
    ]
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.findAll('[data-testid="activity-fold"]')).toHaveLength(1)
    const answers = wrapper.findAll('.turn-answer')
    expect(answers).toHaveLength(1)
    await vi.waitFor(() => expect(answers[0]!.text()).toContain('最终答复'))
    expect(answers[0]!.element.closest('.activity-fold')).toBeNull()
    const fold = wrapper.get('[data-testid="activity-fold"]')
    expect(fold.find('[data-testid^="peer-message-"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="artifact-list"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="activity-fold"] [data-testid="artifact-list"]').exists()).toBe(false)
    expect(fold.attributes('data-state')).toBe('done')
    // Let the Markdown renderer's bootstrap settle before the view unmounts,
    // the way the shared test setup waits at the end of a file (plan 446).
    await vi.dynamicImportSettled()
    wrapper.unmount()
  })

  it('keeps a process wake after a settled answer as a new turn without retracting the answer', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', rowId: 1, role: 'user', content: 'run the job' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'job started', completedNormally: true,
        runFinishedAt: '2026-12-22T07:00:00Z', blocks: [{ kind: 'assistant', text: 'job started', open: false }] },
      { id: 'x1', rowId: 3, role: 'user', origin: 'process', runId: 'r2', beginsConversationTurn: true, content: 'note',
        processExitBody: '`job` exited', processExitFailed: false },
      { id: 'a2', rowId: 4, role: 'assistant', runId: 'r2', content: '', blocks: [
        { kind: 'thinking', text: 'checking', open: false, startedAt: 0, durationMs: 10 },
        { kind: 'assistant', text: 'checking the log', open: false },
      ] },
    ]
    ;(fake as { contextSignals: { value: unknown } }).contextSignals.value = { compactVersion: 0, budgetVersion: 0, activeRunId: 'r2' }
    const wrapper = await mountView()
    await flushPromises()
    const turns = wrapper.findAll('.conversation-turn')
    expect(turns).toHaveLength(2)
    const answers = wrapper.findAll('.turn-answer')
    expect(answers).toHaveLength(1)
    await vi.waitFor(() => expect(answers[0]!.text()).toContain('job started'))
    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(1)
    expect(folds[0]!.attributes('data-state')).toBe('running')
    expect(folds[0]!.find('[data-testid="process-exit-card"]').exists()).toBe(true)
    ;(fake as { contextSignals: { value: unknown } }).contextSignals.value = { compactVersion: 0, budgetVersion: 0, activeRunId: undefined }
    // Let the Markdown renderer's bootstrap settle before the view unmounts,
    // the way the shared test setup waits at the end of a file (plan 446).
    await vi.dynamicImportSettled()
    wrapper.unmount()
  })

  it('keeps a cancelled run’s placeholder and a failed turn’s prose on the activity line', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', completedNormally: false, content: '已取消' },
      { id: 'u2', rowId: 3, role: 'user', content: 'go again' },
      { id: 'a2', rowId: 4, role: 'assistant', runId: 'r2', completedNormally: false, content: '',
        blocks: [{ kind: 'assistant', text: '中间汇报', open: false }, { kind: 'error', id: 'e1', text: 'boom' }] },
    ]
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.findAll('.turn-answer')).toHaveLength(0)
    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(2)
    expect(folds.every((fold) => fold.attributes('data-state') === 'error')).toBe(true)
    expect(folds.every((fold) => fold.classes().includes('is-open'))).toBe(true)
    expect(folds[0]!.find('[data-testid="turn-lifecycle-notice"]').text()).toBe('已取消')
    expect(folds[1]!.find('.al-say').exists()).toBe(true)
    expect(folds[1]!.find('run-error-block-stub').exists()).toBe(true)
    // Let the Markdown renderer's bootstrap settle before the view unmounts,
    // the way the shared test setup waits at the end of a file (plan 446).
    await vi.dynamicImportSettled()
    wrapper.unmount()
  })

  it('leaves a plain prompt→answer with no fold and no worked line', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', rowId: 1, role: 'user', content: 'hi' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'hello', completedNormally: true, workedDurationMs: 12000,
        blocks: [{ kind: 'assistant', text: 'hello', open: false }] },
    ]
    const wrapper = await mountView()
    await flushPromises()
    expect(wrapper.findAll('[data-testid="activity-fold"]')).toHaveLength(0)
    expect(wrapper.findAll('[data-testid="run-worked-line"]')).toHaveLength(0)
    const answer = wrapper.get('.turn-answer')
    await vi.waitFor(() => expect(answer.text()).toContain('hello'))
    // Let the Markdown renderer's bootstrap settle before the view unmounts,
    // the way the shared test setup waits at the end of a file (plan 446).
    await vi.dynamicImportSettled()
    wrapper.unmount()
  })

  // The page-level surfaces are not transcript cards (plan 563): the plan dock
  // and the /btw panel stay where they were, drawn once each, neither
  // duplicated into the turn nor hidden.
  it('keeps PlanApprovalDock and BtwPanel beside the turn, never inside it', async () => {
    setLocale('en')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      { id: 'u1', rowId: 1, role: 'user', content: 'go' },
      { id: 'a1', rowId: 2, role: 'assistant', runId: 'r1', content: 'done', completedNormally: true,
        blocks: [{ kind: 'assistant', text: 'done', open: false }] },
    ]
    const list = vi.spyOn(forebrainApi, 'actionsList').mockResolvedValue([
      { id: 'act-plan', kind: 'exit_plan_mode', status: 'pending', payloadJson: '{}', createdAt: 0, updatedAt: 0 },
    ])
    const request = vi.spyOn(forebrainApi, 'sessionApprovalRequest').mockRejectedValue(new Error('the dock is stubbed here'))
    const wrapper = await mountView({ PlanApprovalDock: true, BtwPanel: true })
    await flushPromises()
    expect(wrapper.findAll('plan-approval-dock-stub')).toHaveLength(1)
    expect(wrapper.findAll('btw-panel-stub')).toHaveLength(1)
    expect(wrapper.get('plan-approval-dock-stub').element.closest('.conversation-turn')).toBeNull()
    expect(wrapper.get('btw-panel-stub').element.closest('.conversation-turn')).toBeNull()
    // The planner's pending gate makes that turn wait; the panels themselves
    // are never transcript cards.
    const folds = wrapper.findAll('[data-testid="activity-fold"]')
    expect(folds).toHaveLength(1)
    expect(folds[0]!.attributes('data-state')).toBe('awaiting')
    // Let the Markdown renderer's bootstrap settle before the view unmounts,
    // the way the shared test setup waits at the end of a file (plan 446).
    await vi.dynamicImportSettled()
    wrapper.unmount()
    list.mockRestore()
    request.mockRestore()
  })
})

// Plan 173: reaching the top of the thread pages the conversation's earlier
// rows in under the reader's viewport — the rows being read stay on screen,
// anchored by the height the new page added.
describe('ChatView loads older rows at the top of the thread', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    ;(fake as { olderLoading: { value: boolean } }).olderLoading.value = false
    ;(fake as { olderExhausted: { value: boolean } }).olderExhausted.value = false
    useWorkbench().open.value = false
  })

  it('pages older rows in and anchors the viewport on the added height', async () => {
    const messages = (fake as { messages: { value: { id: string; role: string; content: string }[] } }).messages
    messages.value = [
      { id: 'm2', role: 'user', content: 'second question' },
      { id: 'a2', role: 'assistant', content: 'the second answer' },
    ]
    const loadOlder = (fake as { loadOlderMessages: ReturnType<typeof vi.fn> }).loadOlderMessages
    const wrapper = await mountView()
    await flushPromises()

    const thread = wrapper.find('[aria-label="Conversation transcript"]')
    expect(thread.exists()).toBe(true)
    // jsdom reports 0 for both, so the scroll heights are simulated: the
    // thread holds 1000px before the page lands and 1200px after it.
    const el = thread.element as HTMLElement
    let height = 1000
    Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => height })
    el.scrollTop = 0
    loadOlder.mockImplementationOnce(async () => {
      messages.value = [{ id: 'm1', role: 'user', content: 'the earliest question' }, ...messages.value]
      // The page lands: the thread grew by the new rows' height.
      height = 1200
      return 1
    })

    await thread.trigger('scroll')
    await flushPromises()

    expect(loadOlder).toHaveBeenCalledTimes(1)
    expect(messages.value).toHaveLength(3)
    expect(messages.value[0]).toMatchObject({ id: 'm1', content: 'the earliest question' })
    // The anchor: scrollTop moves down by exactly the height the page added.
    expect(el.scrollTop).toBe(200)
    wrapper.unmount()
  })

  it('does not page again while a page is already loading', async () => {
    const messages = (fake as { messages: { value: unknown[] } }).messages
    messages.value = [{ id: 'm2', role: 'user', content: 'second question' }]
    const loadOlder = (fake as { loadOlderMessages: ReturnType<typeof vi.fn> }).loadOlderMessages
    const wrapper = await mountView()
    await flushPromises()

    const thread = wrapper.find('[aria-label="Conversation transcript"]')
    const el = thread.element as HTMLElement
    let height = 1000
    Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => height })
    el.scrollTop = 0
    ;(fake as { olderLoading: { value: boolean } }).olderLoading.value = true

    await thread.trigger('scroll')
    await flushPromises()

    expect(loadOlder).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

/**
 * The turn's one delivery group (plan 153 A7, owner 2026-10-27): a turn whose
 * `present_files` card named files closes with those files under its last
 * words — once, and off the activity line. The card itself draws none of them;
 * that is the card's own test.
 */
describe('ChatView delivers a turn once', () => {
  afterEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    ;(fake as { messages: { value: unknown[] } }).messages.value = []
    ;(fake as { sessionArtifacts: { value: unknown[] } }).sessionArtifacts.value = []
  })

  /** A presented pair, as the card's structured output carries it. */
  const PRESENTED = {
    presented: [
      { id: 'a1', name: 'Q3 报告.docx', relPath: 'Q3 报告.docx', title: 'Q3 报告', kind: 'document', preview: 'docx', size: 253952 },
      { id: 'a2', name: '毛利.xlsx', relPath: '毛利.xlsx', title: '毛利', kind: 'spreadsheet', preview: 'sheet', size: 80896 },
    ],
  }

  function presentFilesCard() {
    return {
      stepId: 'call-1',
      toolName: 'present_files',
      cardFacts: { v: 1, tool: 'present_files', status: 'completed', action: 'Delivered', target: 'Q3 报告.docx +1' },
      status: 'completed',
      result: PRESENTED,
    }
  }

  it('draws the presented files once, after the turn’s last words and off the line', async () => {
    setLocale('zh')
    // The same two ids also ride the run's end frame: one delivery, not two.
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'm1',
        role: 'assistant',
        content: '',
        runId: 'run-1',
        blocks: [
          { kind: 'tool', step: presentFilesCard() },
          { kind: 'assistant', text: '材料都做好了。', open: false },
        ],
        artifacts: [
          { id: 'a1', sessionId: 's1', name: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
          { id: 'a2', sessionId: 's1', name: '毛利.xlsx', kind: 'spreadsheet', preview: 'sheet', size: 80896 },
        ],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const groups = wrapper.findAll('[data-testid="artifact-list"]')
    expect(groups).toHaveLength(1)
    expect(groups[0].get('.artifacts-h b').text()).toBe('已为你准备好')
    // Two files, each once — the card's rows and the frame's are the same two.
    expect(groups[0].findAll('[data-testid="artifact-card"]')).toHaveLength(2)
    // Not a step of the activity line: the group sits outside the blocks.
    expect(wrapper.get('[data-testid="artifact-list"]').element.closest('.msg-blocks')).toBeNull()
    // And it comes after the turn's last words.
    const html = wrapper.html()
    expect(html.indexOf('材料都做好了')).toBeLessThan(html.indexOf('artifact-list'))
    setLocale('en')
    wrapper.unmount()
  })

  it('opens html and image deliverables on the host native opener and falls back to drawer on failure', async () => {
    setLocale('zh')
    const htmlRow = artifactView('s1', { id: 'ah', name: 'page.html', kind: 'html', preview: 'html' })
    const pngRow = artifactView('s1', { id: 'ap', name: 'shot.png', kind: 'image', preview: 'image' })
    const codeRow = artifactView('s1', { id: 'ac', name: 'main.ts', kind: 'text', preview: 'text' })
    ;(fake as { messages: { value: unknown[] } }).messages.value = [{
      id: 'm1', role: 'assistant', content: 'done', runId: 'run-1',
      artifacts: [htmlRow, pngRow, codeRow].filter(Boolean),
    }]
    const spy = vi.spyOn(forebrainApi, 'openSessionArtifactOnHost').mockResolvedValue()
    const previewVisible = (id: string) =>
      wrapperRef!.findAllComponents(ArtifactPreview).some((c) => (c.props('artifact') as { id?: string } | undefined)?.id === id && c.isVisible())
    let wrapperRef: Awaited<ReturnType<typeof mountView>> | undefined
    try {
      const wrapper = await mountView()
      wrapperRef = wrapper
      await flushPromises()
      const eyes = wrapper.get('[data-testid="artifact-list"]').findAll('[data-testid="artifact-preview"]')
      expect(eyes).toHaveLength(3)

      // HTML → host native open, no drawer preview tab visible.
      await eyes[0].trigger('click')
      await flushPromises()
      expect(spy).toHaveBeenLastCalledWith('s1', 'ah')
      expect(previewVisible('ah')).toBe(false)

      // PNG → host native open, no drawer preview tab visible.
      await eyes[1].trigger('click')
      await flushPromises()
      expect(spy).toHaveBeenLastCalledWith('s1', 'ap')
      expect(previewVisible('ap')).toBe(false)

      // Host launch refused (headless server) → falls back to the drawer preview tab.
      spy.mockRejectedValueOnce(new Error('no desktop'))
      await eyes[0].trigger('click')
      await flushPromises()
      expect(previewVisible('ah')).toBe(true)

      // Code deliverable opens in-page preview without host OS launch.
      await eyes[2].trigger('click')
      await flushPromises()
      expect(spy).toHaveBeenCalledTimes(3)
      expect(previewVisible('ac')).toBe(true)
      wrapper.unmount()
    } finally {
      spy.mockRestore()
      setLocale('en')
    }
  })

  it('draws no group for a failed or cancelled turn, even from the artifact list', async () => {
    // The turn presented its files and the engine registered them, then the
    // request failed or the user stopped it (owner 2026-11-23): no half of the
    // group — the card's rows, the end frame's, the session artifact list's —
    // is a delivery. The finished turn beside them still delivers.
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'm-failed',
        role: 'assistant',
        content: '',
        runId: 'run-failed',
        completedNormally: false,
        blocks: [
          { kind: 'tool', step: presentFilesCard() },
          { kind: 'error', id: 'error:run-failed', text: 'Allocated quota exceeded (HTTP 429 Too Many Requests)' },
        ],
        artifacts: [
          { id: 'a1', sessionId: 's1', name: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
        ],
      },
      {
        id: 'm-cancelled',
        role: 'assistant',
        content: '',
        runId: 'run-cancelled',
        completedNormally: false,
        blocks: [{ kind: 'tool', step: presentFilesCard() }],
      },
      {
        id: 'm-done',
        role: 'assistant',
        content: '',
        runId: 'run-done',
        completedNormally: true,
        blocks: [
          { kind: 'tool', step: presentFilesCard() },
          { kind: 'assistant', text: '材料都做好了。', open: false },
        ],
      },
    ]
    listArtifacts([
      { id: 'a1', sessionId: 's1', runId: 'run-failed', origin: 'model', name: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
      { id: 'a2', sessionId: 's1', runId: 'run-cancelled', origin: 'fallback', name: '毛利.xlsx', kind: 'spreadsheet', preview: 'sheet', size: 80896 },
    ])
    const wrapper = await mountView()
    await flushPromises()

    const groups = wrapper.findAll('[data-testid="artifact-list"]')
    expect(groups).toHaveLength(1)
    expect(groups[0].findAll('[data-testid="artifact-card"]')).toHaveLength(2)
    wrapper.unmount()
  })

  it('closes a kept-plan turn with the plan file, named as a plan', async () => {
    setLocale('zh')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'm1',
        role: 'assistant',
        content: '',
        blocks: [
          {
            kind: 'tool',
            step: {
              stepId: 'call-2',
              toolName: 'exit_plan_mode',
              summary: 'kept the plan',
              header: '已保留计划',
              status: 'completed',
              planOnly: true,
              result: {
                planOnly: true,
                planFile: 'plans/年度审计计划.md',
                artifact: { id: 'p1', name: '年度审计计划.md', kind: 'markdown', preview: 'markdown', size: 9216 },
              },
            },
          },
          { kind: 'assistant', text: '计划写好了。', open: false },
        ],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    const group = wrapper.get('[data-testid="artifact-list"]')
    expect(group.get('.artifacts-h b').text()).toBe('计划文件')
    expect(group.findAll('[data-testid="artifact-card"]')).toHaveLength(1)
    expect(group.text()).toContain('年度审计计划.md')
    setLocale('en')
    wrapper.unmount()
  })

  it('draws no group for a turn that delivered nothing', async () => {
    ;(fake as { messages: { value: unknown[] } }).messages.value = [
      {
        id: 'm1',
        role: 'assistant',
        content: '',
        blocks: [{ kind: 'assistant', text: '就是一个回答。', open: false }],
      },
    ]
    const wrapper = await mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="artifact-list"]').exists()).toBe(false)
    wrapper.unmount()
  })

  /**
   * A reloaded keep-only turn, exactly as the replay builds it: the stored
   * tool row keeps `plan_only` (so the card still says 已保留计划) but never the
   * call's envelope, and the run's end frame is gone. What is left to name the
   * group by is the conversation's artifact list, which is where the plan
   * file's row comes from.
   */
  function replayedKeepOnlyTurn() {
    return {
      id: 'm1',
      role: 'assistant',
      content: '',
      runId: 'run-1',
      blocks: [
        {
          kind: 'tool',
          step: {
            stepId: 'call-2',
            toolName: 'exit_plan_mode',
            summary: 'kept the plan',
            header: '已保留计划',
            status: 'completed',
            planOnly: true,
          },
        },
        { kind: 'assistant', text: '计划写好了。', open: false },
      ],
    }
  }

  /** One row of the conversation's artifact list, as the gateway answers it. */
  function listedPlan() {
    return {
      id: 'p1',
      sessionId: 's1',
      runId: 'run-1',
      origin: 'plan',
      name: 'plan.md',
      kind: 'markdown',
      preview: 'markdown',
      size: 9216,
    }
  }

  /** What the composable does with the artifact list's rows: normalize them. */
  function listArtifacts(rows: unknown[]) {
    ;(fake as { sessionArtifacts: { value: unknown[] } }).sessionArtifacts.value =
      rows.flatMap((row) => artifactView('s1', row) ?? [])
  }

  it('names a reloaded keep-only turn by the plan row its artifact list holds', async () => {
    setLocale('zh')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [replayedKeepOnlyTurn()]
    listArtifacts([listedPlan()])
    // The card itself, not this file's default stub: 已保留计划 outliving the
    // reload is half of what the regression is about.
    const wrapper = await mountView({ ToolCallCard: false })
    await flushPromises()

    const group = wrapper.get('[data-testid="artifact-list"]')
    expect(group.get('.artifacts-h b').text()).toBe('计划文件')
    expect(group.findAll('[data-testid="artifact-card"]')).toHaveLength(1)
    expect(group.text()).toContain('plan.md')
    // The card's own account of the kept plan outlives the reload too.
    expect(wrapper.get('[data-testid="tool-kept-plan"]').text()).toContain('已保留计划')
    setLocale('en')
    wrapper.unmount()
  })

  it('leaves a reloaded turn that delivered files named as delivered files', async () => {
    setLocale('zh')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [replayedKeepOnlyTurn()]
    listArtifacts([
      listedPlan(),
      { id: 'a1', sessionId: 's1', runId: 'run-1', origin: 'model', name: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
    ])
    const wrapper = await mountView()
    await flushPromises()

    // A plan among other files is not "the plan only": the group names files.
    expect(wrapper.get('.artifacts-h b').text()).toBe('已为你准备好')
    expect(wrapper.findAll('[data-testid="artifact-card"]')).toHaveLength(2)
    setLocale('en')
    wrapper.unmount()
  })

  it('names a reloaded turn of presented files as delivered files', async () => {
    setLocale('zh')
    ;(fake as { messages: { value: unknown[] } }).messages.value = [replayedKeepOnlyTurn()]
    listArtifacts([
      { id: 'a1', sessionId: 's1', runId: 'run-1', origin: 'model', name: 'Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
    ])
    const wrapper = await mountView()
    await flushPromises()

    expect(wrapper.get('.artifacts-h b').text()).toBe('已为你准备好')
    setLocale('en')
    wrapper.unmount()
  })

  // The session's project root, so the rows' display paths can be relativized
  // against it (the page reads it from the session's own facts).
  function mockSessionProject(root?: string) {
    const spy = vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1',
      title: '季度汇报',
      project: root ? { id: 'p1', name: 'proj', root } : null,
    })
    return () => spy.mockRestore()
  }

  /**
   * A turn that presents a file, with the turn's own diff for it (owner
   * 2026-11-19; card head owner 2026-12-02): the present_files card is drawn
   * as its head alone — the verb in the reader's words and the first file's
   * name, no body — and the group's one row is the file's path under the
   * project root, carrying the turn's counts. The model's semantic title is
   * not the row's label.
   */
  it('draws the present card as its head alone and labels the delivered row by path with counts', async () => {
    setLocale('zh')
    const restore = mockSessionProject('/work/proj')
    try {
      ;(fake as { messages: { value: unknown[] } }).messages.value = [
        {
          id: 'm1',
          role: 'assistant',
          content: '',
          runId: 'run-1',
          blocks: [
            {
              kind: 'tool',
              step: {
                stepId: 'call-1',
                toolName: 'present_files',
                status: 'completed',
                cardFacts: { v: 1, tool: 'present_files', status: 'completed', action: 'Delivered', target: 'Q3 报告.docx +1' },
                result: {
                  presented: [
                    { id: 'a1', name: 'Q3 报告.docx', relPath: 'deliverables/Q3 报告.docx', title: 'Q3 报告的语义化标题', kind: 'document', preview: 'docx', size: 253952 },
                    { id: 'a2', name: '毛利.xlsx', relPath: 'deliverables/毛利.xlsx', kind: 'spreadsheet', preview: 'sheet', size: 80896 },
                  ],
                },
              },
            },
            { kind: 'assistant', text: '材料都做好了。', open: false },
          ],
          artifacts: [
            { id: 'a1', sessionId: 's1', name: 'Q3 报告.docx', relPath: 'deliverables/Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
            { id: 'a2', sessionId: 's1', name: '毛利.xlsx', relPath: 'deliverables/毛利.xlsx', kind: 'spreadsheet', preview: 'sheet', size: 80896 },
          ],
          turnDiffs: [
            { path: '/work/proj/deliverables/Q3 报告.docx', status: 'added', added: 2 },
          ],
        },
      ]
      const wrapper = await mountView({ ToolCallCard: false })
      await flushPromises()

      // The present_files card is on the page as its head alone: the delivery
      // in the reader's words, the first file named, nothing under it.
      const head = wrapper.get('.tool-head')
      expect(head.text()).toContain('已交付')
      expect(head.text()).toContain('Q3 报告.docx +1')
      expect(wrapper.find('.tool-card-body').exists()).toBe(false)
      expect(wrapper.find('.tool-head-chev').exists()).toBe(false)

      const group = wrapper.get('[data-testid="artifact-list"]')
      const rows = group.findAll('[data-testid="artifact-card"]')
      expect(rows).toHaveLength(2)
      const labels = rows.map((row) => row.get('.m b').text())
      expect(labels[0]).toBe('deliverables/Q3 报告.docx')
      expect(labels[1]).toBe('deliverables/毛利.xlsx')
      // The semantic title is not the row's label.
      expect(labels.join('\n')).not.toContain('语义化标题')
      // The counted row shows the turn's net pair; the uncounted one shows none.
      expect(rows[0].get('[data-testid="artifact-added"]').text()).toBe('+2')
      expect(rows[0].get('[data-testid="artifact-deleted"]').text()).toBe('-0')
      expect(rows[1].find('[data-testid="artifact-added"]').exists()).toBe(false)
      setLocale('en')
      wrapper.unmount()
    } finally {
      restore()
    }
  })

  /**
   * A reloaded turn whose frame is gone: the present block keeps no
   * structured rows, so the conversation's artifact list is the only source
   * of the files — the REST rows carry the path facts — and the turn's diffs
   * arrive as `turn_diff_updated` facts on the message.
   */
  it('labels a REST-only turn by path and counts it from its diffs', async () => {
    setLocale('zh')
    const restore = mockSessionProject('/work/proj')
    try {
      ;(fake as { messages: { value: unknown[] } }).messages.value = [
        {
          id: 'm1',
          role: 'assistant',
          content: '',
          runId: 'run-1',
          blocks: [
            { kind: 'tool', step: { stepId: 'call-1', toolName: 'present_files', status: 'completed', cardFacts: { v: 1, tool: 'present_files', status: 'completed', action: 'Delivered', target: 'Q3 报告.docx' } } },
            { kind: 'assistant', text: '材料都做好了。', open: false },
          ],
          turnDiffs: [
            { path: '/work/proj/deliverables/Q3 报告.docx', status: 'modified', added: 5, deleted: 3 },
          ],
        },
      ]
      listArtifacts([
        { id: 'a1', sessionId: 's1', runId: 'run-1', origin: 'model', name: 'Q3 报告.docx', path: '/work/proj/deliverables/Q3 报告.docx', relPath: 'deliverables/Q3 报告.docx', kind: 'document', preview: 'docx', size: 253952 },
      ])
      const wrapper = await mountView({ ToolCallCard: false })
      await flushPromises()

      // The reloaded turn's card is drawn too, as its head alone.
      expect(wrapper.get('.tool-head').text()).toContain('已交付')
      expect(wrapper.find('.tool-card-body').exists()).toBe(false)
      const rows = wrapper.findAll('[data-testid="artifact-card"]')
      expect(rows).toHaveLength(1)
      expect(rows[0].get('.m b').text()).toBe('deliverables/Q3 报告.docx')
      expect(rows[0].get('[data-testid="artifact-added"]').text()).toBe('+5')
      expect(rows[0].get('[data-testid="artifact-deleted"]').text()).toBe('-3')
      setLocale('en')
      wrapper.unmount()
    } finally {
      restore()
    }
  })

  /**
   * A turn an approval resumed presents one file per run: the group is the
   * union of both runs' presented rows, deduped, and each row carries the
   * turn's accumulated counts for its own path.
   */
  it('groups both runs of a resumed turn, each row with its own counts', async () => {
    setLocale('zh')
    const restore = mockSessionProject('/work/proj')
    try {
      const presentedIn = (stepId: string, id: string, name: string, relPath: string) => ({
        kind: 'tool',
        step: {
          stepId,
          toolName: 'present_files',
          status: 'completed',
          cardFacts: { v: 1, tool: 'present_files', status: 'completed', action: 'Delivered', target: name },
          result: { presented: [{ id, name, relPath, kind: 'document', preview: 'docx', size: 12 }] },
        },
      })
      ;(fake as { messages: { value: unknown[] } }).messages.value = [
        {
          id: 'm1',
          role: 'assistant',
          content: '',
          runId: 'run-2',
          blocks: [
            presentedIn('call-1', 'a1', 'Q3 报告.docx', 'deliverables/Q3 报告.docx'),
            presentedIn('call-2', 'a2', '毛利.xlsx', 'deliverables/毛利.xlsx'),
            { kind: 'assistant', text: '都做好了。', open: false },
          ],
          turnDiffs: [
            { path: '/work/proj/deliverables/Q3 报告.docx', status: 'modified', added: 2, deleted: 1 },
            { path: '/work/proj/deliverables/毛利.xlsx', status: 'modified', added: 4, deleted: 0 },
          ],
        },
      ]
      const wrapper = await mountView({ ToolCallCard: false })
      await flushPromises()

      // Both runs' cards are drawn, each as its head alone.
      const heads = wrapper.findAll('.tool-head')
      expect(heads.map((head) => head.get('.verb').text())).toEqual(['已交付', '已交付'])
      expect(heads.map((head) => head.get('.tgt').text())).toEqual(['Q3 报告.docx', '毛利.xlsx'])
      expect(wrapper.find('.tool-card-body').exists()).toBe(false)
      const rows = wrapper.findAll('[data-testid="artifact-card"]')
      expect(rows).toHaveLength(2)
      expect(rows[0].get('.m b').text()).toBe('deliverables/Q3 报告.docx')
      expect(rows[0].get('[data-testid="artifact-added"]').text()).toBe('+2')
      expect(rows[1].get('.m b').text()).toBe('deliverables/毛利.xlsx')
      expect(rows[1].get('[data-testid="artifact-added"]').text()).toBe('+4')
      setLocale('en')
      wrapper.unmount()
    } finally {
      restore()
    }
  })
})

/**
 * A batch execution read on the conversation page (plan 153 B6): the thread is
 * the same one every conversation draws, and what differs is what is missing —
 * the composer, the queue, the mode switch — plus the read-only bar that takes
 * the input's place and the way to the task page an old link needs.
 */
describe('ChatView in a batch execution', () => {
  const sessionIdRef = () => (fake as { sessionId: { value: string | null } }).sessionId
  const messagesRef = () => (fake as { messages: { value: unknown[] } }).messages

  afterEach(() => {
    sessionIdRef().value = 's1'
    messagesRef().value = []
    vi.restoreAllMocks()
  })

  function seedThread() {
    messagesRef().value = [
      { id: 'u1', role: 'user', content: '审核三季度底稿。' },
      { id: 'a1', role: 'assistant', content: '', blocks: [{ kind: 'assistant', text: '开始逐份核对。', open: false }] },
    ]
  }

  /** A batch execution's own session facts, as the gateway answers them. */
  function batchSession() {
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1',
      title: '审核三季度底稿 #2',
      projectType: 'batch',
      project: { id: 'p1', name: '投行底稿审核', root: '/tmp/ibs', projectType: 'batch' },
    })
    vi.spyOn(forebrainApi, 'projectsList').mockResolvedValue([])
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({ surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [] })
  }

  it('takes no input: the read-only bar replaces the composer, and the task page is named', async () => {
    seedThread()
    batchSession()
    const wrapper = await mountView()
    await flushPromises()

    // The input, its queue and the quick starts are gone whole.
    expect(wrapper.find('[data-testid="batch-readonly-bar"]').exists()).toBe(true)
    expect(wrapper.find('textarea').exists()).toBe(false)
    expect(wrapper.find('[data-testid="chat-starters"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="batch-readonly-bar"]').text()).toContain('Read-only execution')
    // An old link has no task id in the conversation's facts, so it leads to
    // the project's task page, where the task is found.
    expect(wrapper.get('[data-testid="batch-open-task-page"]').attributes('href')).toBe('/projects/p1/tasks')
    // The thread itself is untouched: the user's words and the answer are read.
    expect(wrapper.text()).toContain('审核三季度底稿。')
    wrapper.unmount()
  })

  it('names the run in the top bar and offers only the acts its state allows', async () => {
    seedThread()
    batchSession()
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [
        { path: '/', component: { template: '<div />' } },
        { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
      ],
    })
    await router.push('/')
    await router.isReady()
    const wrapper = mount(ChatView, {
      props: {
        taskRun: { projectId: 'p1', taskId: 'tsk-1', title: '审核三季度底稿', seq: 2, status: 'stopped' },
      },
      global: {
        plugins: [router],
        stubs: {
          Conversation: { template: '<div><slot /></div>' },
          ConversationContent: { template: '<div><slot /></div>' },
          ConversationScrollButton: true,
          SubagentTab: true,
          ChatWorkbench: true,
          ContextDebugPanel: true,
          SessionHeartbeat: true,
          LspRecommendationCard: true,
          AutoContinueBanner: true,
          PendingInputQueuePopover: true,
          SlashPickerCard: true,
          PlanUpdateCard: true,
          ToolCallCard: true,
          ApprovalCard: true,
          SubagentCallCard: true,
          RunWorkedLine: true,
          RunErrorBlock: true,
          CompactionCard: true,
          GoalLine: true,
        },
      },
    })
    await flushPromises()

    // The bar offers continue and run-again for a stopped run — never stop.
    expect(wrapper.find('[data-testid="batch-run-continue"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="batch-run-rerun"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="batch-run-stop"]').exists()).toBe(false)
    // The bar's own emission is the page's decision, not the view's.
    await wrapper.get('[data-testid="batch-run-continue"]').trigger('click')
    expect(wrapper.emitted('batch-continue')).toHaveLength(1)

    const bar = useTopbarContent().value
    const rendered = mount({ props: {}, render: () => bar!.leading!() }, { global: { plugins: [router], directives: { tip } } })
    expect(rendered.text()).toContain('审核三季度底稿')
    expect(rendered.text()).toContain('Run 2')
    expect(rendered.text()).toContain('Stopped')
    wrapper.unmount()
  })
})

/**
 * The composer footer's read-only memories chip (plan 586): the chip is drawn
 * from this conversation's own recall view, and its footer links leave for the
 * pages that manage memory — the project's memory page and /memories.
 */
describe('ChatView memory recall chip', () => {
  afterEach(() => vi.restoreAllMocks())

  const recall = () => ({
    recalled: [
      {
        id: 'r1',
        scope: 'project' as const,
        path: 'memory_summary.md',
        kind: 'summary' as const,
        source: 'injected' as const,
        firstSeen: { at: '2026-12-27T09:41:00Z', sessionId: 's1', agent: 'main' as const },
        tokens: 742,
        excerpt: '- Every inbound webhook handler checks the dedupe table.',
      },
      {
        id: 'r2',
        scope: 'global' as const,
        path: 'global/memory_summary.md',
        kind: 'note' as const,
        source: 'read' as const,
        firstSeen: { at: '2026-12-27T09:49:00Z', sessionId: 's1', agent: 'main' as const },
        tokens: 64,
        excerpt: '- Keep status notes concise.',
      },
    ],
    cited: [],
    counts: { recalled: 2, cited: 0, citedPercent: 0 },
    sessions: [{ id: 's1', role: 'main' as const }],
  })

  it('draws the memories chip in the composer footer and routes its links to the memory pages', async () => {
    vi.spyOn(forebrainApi, 'chatSession').mockResolvedValue({
      id: 's1',
      title: 't',
      project: { id: 'p1', name: 'p', root: '/work/proj' },
    } as never)
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    vi.spyOn(forebrainApi, 'projectsList').mockResolvedValue([])
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      surface: 'webchat', query: '', options: { duringRun: false, sideConversation: false }, records: [],
    })

    const router = makeRouter()
    const wrapper = await mountView({}, router)
    await flushPromises()

    expect(read).toHaveBeenCalledWith('s1')
    const chip = wrapper.get('[data-testid="memory-recall-chip"]')
    expect(chip.text()).toContain('memories')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/2')

    await chip.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="memory-recall-project"]').text()).toBe('Project memory')

    await wrapper.get('[data-testid="memory-recall-project"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/projects/p1/memory')

    await wrapper.get('[data-testid="memory-recall-global"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/memories')
    wrapper.unmount()
  })
})
