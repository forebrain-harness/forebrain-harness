import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import ComposerBar from './ComposerBar.vue'
import ModelChip from '@/components/chat/ModelChip.vue'
import ProjectPill from '@/components/chat/ProjectPill.vue'
import { PeerDirectoryKey } from '@/composables/providePeerDirectory'
import { forebrainApi, setForebrainHttpAdapter } from '@/lib/api'
import { setLocale } from '@/locales'
import { emptyPendingInputPreview, type PeerDirectoryView, type RuntimeStatus } from '@/composables/useChatStream'
import type { MemoryRecall, PeerAgentRow, ProjectRecord, SessionModelResponse } from '@/lib/api'
import type { ProjectTarget } from '@/lib/projectTarget'

const project = {
  id: 'p1', name: 'forebrain-harness', root: '/ws/repo', active: true,
} as unknown as ProjectRecord
const target: ProjectTarget = { projectId: 'p1', name: 'forebrain-harness', root: '/ws/repo', isNew: false, trustLevel: 'trusted' }

const baseProps = () => ({
  sessionId: null as string | null,
  mode: 'agent',
  isStreaming: false,
  composerLocked: false,
  placeholder: '输入消息，/ 调出命令，@ 引用文件',
  submitLabel: '发送',
  submitStatus: 'ready' as 'ready' | 'streaming',
  sessionModelData: null as SessionModelResponse | null,
  sessionEfforts: [] as string[],
  sessionDefaultEffort: '',
  scope: {},
  suggestion: null as string | null,
  queueVisible: false,
  pendingInputPreview: emptyPendingInputPreview(),
  availableBots: [],
  botsFetchDone: true,
  contextUsedPercent: null as number | null,
  sessionOutputRate: null as number | null,
  composerNotice: null as { title: string; detail: string; detailCode?: string } | null,
  freshChat: true,
  projects: [project],
  target: null as ProjectTarget | null,
  pillInvalid: false,
  runtimeStatus: { kind: 'idle', elapsedMs: 0 } as RuntimeStatus,
})

function bar(
  overrides: Partial<ReturnType<typeof baseProps>> = {},
  provide: Record<symbol, unknown> = {},
) {
  return mount(ComposerBar, { props: { ...baseProps(), ...overrides }, global: { provide } })
}

describe('the webview composer', () => {
  // The composer mounts the conversation's memory-recall chip as well, and
  // these cases script no recall for the session they mount: the read fails,
  // which is the one answer that draws no chip. The chip's own cases below
  // drive the answer they assert on.
  beforeEach(() => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockRejectedValue(new Error('unavailable'))
  })

  afterEach(() => {
    setForebrainHttpAdapter(null)
    vi.restoreAllMocks()
  })

  it('draws the bar from the first frame: pill, plus, view mode, model, send', () => {
    const wrapper = bar()
    expect(wrapper.findComponent(ProjectPill).exists()).toBe(true)
    // The send button is icon-only: its job is spoken by the aria-label.
    expect(wrapper.find('button[aria-label="发送"]').exists()).toBe(true)
    // Plan mode and Full Access moved into the "+" sheet; the bar's left
    // cluster is the "+" alone.
    expect(wrapper.find('[data-testid="composer-plus"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="mode-chip"]').exists()).toBe(false)
  })

  it('draws the session output rate before the context ring without a tooltip, and nothing when unset', async () => {
    const wrapper = bar({ sessionOutputRate: 18.4, contextUsedPercent: 40 })
    await nextTick()
    const rate = wrapper.get('[data-testid="session-rate"]')
    expect(rate.text()).toBe('18.4 tok/s')
    expect(rate.attributes('title')).toBeUndefined()
    expect(rate.attributes('aria-label')).toBeUndefined()
    const ring = wrapper.get('[data-testid="context-ring"]')
    expect(rate.element.compareDocumentPosition(ring.element) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await rate.trigger('mouseenter')
    await nextTick()
    expect(wrapper.find('[role="tooltip"]').exists()).toBe(false)
    wrapper.unmount()

    expect(bar().find('[data-testid="session-rate"]').exists()).toBe(false)
    expect(bar({ sessionOutputRate: undefined }).find('[data-testid="session-rate"]').exists()).toBe(false)
  })

  it('keeps only the two approval presets, no read-only sandbox tier', async () => {
    setForebrainHttpAdapter(async (config) => {
      return { data: JSON.stringify({ current: 'workspace_write' }), status: 200, statusText: '', headers: {}, config } as never
    })
    try {
      const wrapper = bar({ sessionId: 's-1' })
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      // Owner ruling: the plugin mirrors TUI/web — exactly Workspace write and
      // Full Access; the three-mode sandbox select (read-only tier) is gone.
      expect(wrapper.find('[data-testid="sandbox-mode-select"]').exists()).toBe(false)
      await wrapper.get('[data-testid="composer-plus"]').trigger('click')
      const switches = wrapper.findAll('.forebrain-plus-pop [role="switch"]')
      switch (switches.length) {
        case 2:
          break
        default:
          throw new Error(`expected two switches, saw ${switches.length}`)
      }
      expect(switches.map((s) => s.attributes('data-testid'))).toEqual(['plus-plan-switch', 'plus-full-switch'])
      expect(switches.map((s) => s.attributes('aria-label'))).toEqual(['计划模式', '完全访问'])
      expect(wrapper.text()).not.toContain('只读')
    } finally {
      setForebrainHttpAdapter(null)
    }
  })

  it('carries the placeholder the prototype writes', () => {
    const wrapper = bar()
    expect(String(wrapper.find('textarea').attributes('placeholder'))).toContain('输入消息')
  })

  it('starts a turn on submit and stops a running one on the same button', async () => {
    const wrapper = bar({ submitLabel: '停止', submitStatus: 'streaming', isStreaming: true })
    const submit = wrapper.findComponent({ name: 'PromptInputSubmit' })
    expect(submit.exists()).toBe(true)
    await submit.vm.$emit('stop')
    expect(wrapper.emitted('stop')).toHaveLength(1)
  })

  it('renders shared skill chips from slash commands without rewriting the textarea text', async () => {
    setForebrainHttpAdapter(async (config) => {
      const url = String(config.url ?? '')
      const body = url.includes('/slash/commands')
        ? {
            records: [{
              canonicalName: 'improve', name: 'improve', description: 'improve skill', category: 'skill',
              argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs: true,
              availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
            }],
          }
        : {}
      return { data: JSON.stringify(body), status: 200, statusText: '', headers: {}, config } as never
    })
    try {
      const wrapper = bar()
      const textarea = wrapper.get('textarea')
      const area = textarea.element as HTMLTextAreaElement
      area.value = '先 /improve'
      area.setSelectionRange(area.value.length, area.value.length)
      await textarea.trigger('input')
      // Wait for the picker request to cache the skill record, then move the
      // caret off the token so the accepted skill draws as a chip.
      await vi.waitFor(() => expect(wrapper.findAll('[role="menuitem"]').length).toBeGreaterThan(0))
      area.setSelectionRange(0, 0)
      await textarea.trigger('select')
      await vi.waitFor(() => {
        const chips = wrapper.findAll('[data-testid="composer-skill-chip"]')
        expect(chips).toHaveLength(1)
        expect(chips[0].text()).toContain('improve')
      })
      expect(area.value).toBe('先 /improve')
      expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('先 /improve')
      wrapper.unmount()
    } finally {
      setForebrainHttpAdapter(null)
    }
  })

  it('hands a mode pick from the + sheet to the parent', async () => {
    const wrapper = bar()
    await wrapper.get('[data-testid="composer-plus"]').trigger('click')
    await wrapper.get('[data-testid="plus-plan-switch"]').trigger('click')
    expect(wrapper.emitted('select-mode')?.[0]).toEqual(['plan'])
  })

  it('switches the approval preset from the + sheet and holds a new chat pick as a draft', async () => {
    const calls: Array<{ url: string; method: string }> = []
    setForebrainHttpAdapter(async (config) => {
      const url = String(config.url ?? '')
      const method = String(config.method ?? 'get').toLowerCase()
      calls.push({ url, method })
      const body = url.includes('/permissions/session-preset') && method === 'post'
        ? { ok: true }
        : { current: 'workspace_write' }
      return { data: JSON.stringify(body), status: 200, statusText: '', headers: {}, config } as never
    })
    try {
      const session = bar({ sessionId: 's-1' })
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      await session.get('[data-testid="composer-plus"]').trigger('click')
      await session.get('[data-testid="plus-full-switch"]').trigger('click')
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      expect(session.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('true')
      expect(calls.some((call) => call.method === 'post' && call.url.includes('/permissions/session-preset'))).toBe(true)
      session.unmount()

      const draft = bar({ sessionId: null })
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      await draft.get('[data-testid="composer-plus"]').trigger('click')
      await draft.get('[data-testid="plus-full-switch"]').trigger('click')
      expect((draft.vm as unknown as { takeDraftPreset: () => string | null }).takeDraftPreset()).toBe('full_access')
      draft.unmount()
    } finally {
      setForebrainHttpAdapter(null)
    }
  })

  it('shows plan tint and the Full Access dot on the + when both are on', async () => {
    setForebrainHttpAdapter(async (config) => {
      return { data: JSON.stringify({ current: 'full_access' }), status: 200, statusText: '', headers: {}, config } as never
    })
    try {
      const wrapper = bar({ mode: 'plan', sessionId: 's-1' })
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      const plus = wrapper.get('[data-testid="composer-plus"]')
      expect(plus.classes()).toContain('forebrain-plus-btn--plan')
      expect(plus.attributes('aria-label')).toBe('添加，计划模式，完全访问')
      expect(wrapper.find('[data-testid="plus-full-access-dot"]').exists()).toBe(true)
    } finally {
      setForebrainHttpAdapter(null)
    }
  })

  it('shows the model chip once the session data lands', () => {
    const wrapper = bar({
      sessionId: 's-1',
      sessionModelData: {
        modelId: 'm1', provider: 'openai', model: 'gpt-x', effort: 'high', options: [
          { id: 'm1', provider: 'openai', model: 'gpt-x', defaultEffort: 'high', efforts: ['low', 'high'] },
        ],
      } as unknown as SessionModelResponse,
      sessionEfforts: ['low', 'high'],
      freshChat: false,
    })
    const chip = wrapper.findComponent(ModelChip)
    expect(chip.exists()).toBe(true)
    expect(chip.props('disabled')).toBe(false)
    expect(wrapper.findComponent({ name: 'EffortChip' }).exists()).toBe(true)
  })

  it('enables model-row effort previews and forwards a new-chat effort pick', async () => {
    const wrapper = bar()
    const chip = wrapper.findComponent(ModelChip)
    expect(chip.props('hoverEffort')).toBe(true)

    const option = { id: 'm1', provider: 'openai', model: 'gpt-x', label: 'GPT X', efforts: ['low', 'high'] }
    await chip.vm.$emit('pick', option, 'high')
    expect(wrapper.emitted('pick-model')?.[0]).toEqual([option, 'high'])
  })

  it('opens the model menu when a model has no reasoning levels', async () => {
    const wrapper = bar({
      sessionId: 's-1',
      sessionModelData: {
        modelId: 'm-plain', provider: 'openai', model: 'gpt-plain', effort: '', options: [
          { id: 'm-plain', provider: 'openai', model: 'gpt-plain', label: 'GPT Plain', efforts: null },
        ],
      },
      freshChat: false,
    })
    const chip = wrapper.get('[data-testid="model-chip"]')
    await chip.trigger('click')

    expect(wrapper.find('[data-testid="model-chip"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-option-gpt-plain"]').exists()).toBe(true)
  })

  it("says what a refused send or upload has to say, in the web's words", () => {
    const wrapper = bar({ composerNotice: { title: '消息没有发送', detail: '网关没有应答' } })
    expect(wrapper.get('[data-testid="composer-notice"]').text()).toContain('消息没有发送')
    expect(wrapper.get('[data-testid="composer-notice"]').text()).toContain('网关没有应答')
  })

  it('picks a project through the pill and marks it when a send was refused for want of one', async () => {
    const wrapper = bar({ pillInvalid: true, target: null })
    const pill = wrapper.findComponent(ProjectPill)
    expect(pill.props('invalid')).toBe(true)
    await pill.vm.$emit('select', target)
    expect(wrapper.emitted('pick-target')?.[0]).toEqual([target])
  })

  it('shows the queued messages the run holds, above the input', () => {
    const wrapper = bar({
      isStreaming: true,
      queueVisible: true,
      pendingInputPreview: emptyPendingInputPreview(),
    })
    expect(wrapper.findComponent({ name: 'PendingInputQueuePopover' }).exists()).toBe(true)
  })

  it('draws no ⇄ count where the page publishes no peer directory', () => {
    expect(bar().find('[data-testid="peer-tree-chip"]').exists()).toBe(false)
  })

  it('puts the ⇄ count between the effort chip and the send key, opening the roster in place', async () => {
    const agent = (name: string): PeerAgentRow => ({
      name, kind: 'terminal', status: 'busy', task: '修 4 个红', mark: name.slice(-2), tone: 1, self: false,
    })
    const directory = ref<PeerDirectoryView>({
      files: [],
      sameTree: [agent('forebrain-harness-ab'), agent('forebrain-harness-5f'), agent('forebrain-harness-dd')],
      other: [],
      otherTotal: 0,
    })
    const wrapper = bar({}, { [PeerDirectoryKey as symbol]: directory })

    const chip = wrapper.get('[data-testid="peer-tree-chip"]')
    expect(chip.text()).toBe('⇄ 3')

    // The terminal's footer order: the count closes the right cluster, right
    // after the effort chip and before the key that sends.
    const buttons = Array.from((wrapper.element as HTMLElement).querySelectorAll('button'))
    const at = (id: string) => buttons.findIndex(
      (b) => b.getAttribute('data-testid') === id || b.getAttribute('aria-label') === id,
    )
    expect(at('effort-chip')).toBeGreaterThan(-1)
    expect(at('effort-chip')).toBeLessThan(at('peer-tree-chip'))
    expect(at('peer-tree-chip')).toBeLessThan(at('发送'))

    // The panel is drawn in the same tree, over the bar it opens from.
    await chip.trigger('click')
    const rows = wrapper.findAll('[data-testid="peer-roster-row"]')
    expect(rows).toHaveLength(3)
    expect(wrapper.get('[data-testid="peer-tree-panel"]').get('.peer-tree-head').text()).toBe('已列出代理')
  })

  it('leaves the first-token wait off the run line', () => {
    const wrapper = bar({
      runtimeStatus: { kind: 'working', elapsedMs: 5000, firstTokenMs: 700 } as RuntimeStatus,
      isStreaming: true,
    })
    const line = wrapper.get('[data-testid="run-status-line"]')
    expect(line.text()).toContain('工作中')
    expect(line.text()).not.toContain('首 token')
  })

  it('hands a pasted screenshot to the save-to flow instead of keeping it in the composer', async () => {
    URL.createObjectURL = vi.fn(() => 'blob:paste')
    URL.revokeObjectURL = vi.fn()
    const wrapper = bar()
    const shot = new File(['png'], 'shot.png', { type: 'image/png' })
    const paste = new Event('paste', { bubbles: true, cancelable: true })
    Object.defineProperty(paste, 'clipboardData', {
      value: { items: [{ kind: 'file', getAsFile: () => shot }] },
    })
    wrapper.get('textarea').element.dispatchEvent(paste)
    await nextTick()

    const picked = wrapper.emitted('files-picked')
    expect(picked, 'the panel uploads it through its save-to dialog').toBeTruthy()
    expect(picked![0][0]).toMatchObject([{ file: shot, filename: 'shot.png', mediaType: 'image/png', fromClipboard: true }])
    expect(wrapper.find('button[aria-label="移除 shot.png"]').exists(), 'it is not left waiting in the composer').toBe(false)
  })
})

/**
 * The composer's read-only memory recall chip (plan 586): the panel is the
 * web's component, so the words, the groups and the honest fallback are the
 * shared ones; what is the panel's own is the footer's Manage memory link,
 * which leaves for the settings tab's Memories page (plan 588).
 */
describe('the webview composer memory recall chip (plan 586)', () => {
  afterEach(() => {
    setLocale('zh')
    vi.restoreAllMocks()
  })

  const recall = (): MemoryRecall => ({
    recalled: [
      {
        id: 'r1',
        scope: 'project',
        path: 'notes/2026-11-04T08-12-09-replay-safe-webhooks.md',
        kind: 'note',
        source: 'read',
        firstSeen: { at: '2026-12-27T09:49:00Z', sessionId: 's-1', agent: 'main' },
        tokens: 184,
        excerpt: '把 dedupe 行和账本行写在同一个事务里。',
      },
    ],
    cited: [],
    counts: { recalled: 1, cited: 0, citedPercent: 0 },
    sessions: [{ id: 's-1', role: 'main' }],
  })

  it('draws the chip between the effort chip and the send key, only when memory was recalled', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = bar({ sessionId: 's-1' })
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(true))
    expect(read).toHaveBeenCalledWith('s-1')

    const chip = wrapper.get('[data-testid="memory-recall-chip"]')
    expect(chip.attributes('aria-haspopup')).toBe('dialog')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/1')

    const buttons = Array.from((wrapper.element as HTMLElement).querySelectorAll('button'))
    const at = (id: string) => buttons.findIndex(
      (b) => b.getAttribute('data-testid') === id || b.getAttribute('aria-label') === id,
    )
    expect(at('effort-chip')).toBeGreaterThan(-1)
    expect(at('memory-recall-chip')).toBeGreaterThan(at('effort-chip'))
    expect(at('memory-recall-chip')).toBeLessThan(at('发送'))
    wrapper.unmount()

    // A conversation with no recall draws no chip at all.
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue({ ...recall(), counts: { recalled: 0, cited: 0, citedPercent: 0 } })
    const quiet = bar({ sessionId: 's-2' })
    await vi.waitFor(() => expect(quiet.find('[data-testid="memory-recall-chip"]').exists()).toBe(false))
    quiet.unmount()
  })

  it('shows the chip from the run’s first output, where the engine’s own injection is on disk', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories')
      .mockResolvedValueOnce({ ...recall(), counts: { recalled: 0, cited: 0, citedPercent: 0 } })
      .mockResolvedValue(recall())
    // A new conversation's first turn, waiting for the model: nothing on disk yet.
    const wrapper = bar({
      sessionId: 's-1', isStreaming: true,
      runtimeStatus: { kind: 'working', elapsedMs: 300 } as RuntimeStatus,
    })
    await vi.waitFor(() => expect(read).toHaveBeenCalledTimes(1))
    expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)

    // The first token lands mid-run: the status line's own wait is the signal,
    // and the chip reads again and shows what was brought in automatically.
    await wrapper.setProps({ runtimeStatus: { kind: 'working', elapsedMs: 900, firstTokenMs: 700 } as RuntimeStatus })
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(true))
    expect(read).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/1')
    wrapper.unmount()
  })

  it('opens the recall view in place and hands Manage memory to the panel', async () => {
    setLocale('en')
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = bar({ sessionId: 's-1' })
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(true))

    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true))

    // The sidebar has one management destination, not the web's two pages.
    expect(wrapper.get('[data-testid="memory-recall-head"]').text().trim()).toBe('Memory recall')
    expect(wrapper.find('[data-testid="memory-recall-project"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memory-recall-global"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('This session')
    expect(wrapper.text()).not.toContain('Read only')
    expect(wrapper.text()).not.toMatch(/partial/i)

    await wrapper.get('[data-testid="memory-recall-entry"]').trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-not-cited"]').text()).toBe(
      'Not cited in this session. It may be unused — or simply not reported.',
    )
    await wrapper.get('[data-testid="memory-recall-back"]').trigger('click')

    const manage = wrapper.get('[data-testid="memory-recall-manage"]')
    expect(manage.text()).toBe('Manage memory')
    await manage.trigger('click')
    expect(wrapper.emitted('manage-memory')).toHaveLength(1)
    wrapper.unmount()
  })

  it('orders cited entries before uncited ones inside each recall group', async () => {
    setLocale('en')
    const entry = (id: string, path: string, source: MemoryRecall['recalled'][number]['source']): MemoryRecall['recalled'][number] => ({
      id,
      scope: 'project',
      path,
      kind: 'note',
      source,
      firstSeen: { at: '2026-12-28T12:00:00Z', sessionId: 's-sort', agent: 'main' },
      tokens: 10,
      excerpt: `excerpt ${id}`,
    })
    const cite = (id: string): MemoryRecall['cited'][number] => ({
      recalledId: id,
      path: `${id}.md`,
      lineStart: 1,
      lineEnd: 1,
      note: `used ${id}`,
      at: '2026-12-28T12:01:00Z',
      sessionId: 's-sort',
      agent: 'main',
      available: false,
    })
    const data: MemoryRecall = {
      recalled: [
        entry('i-u', 'injected-uncited.md', 'injected'),
        entry('i-c', 'injected-cited.md', 'injected'),
        entry('l-u', 'looked-uncited.md', 'read'),
        entry('l-c', 'looked-cited.md', 'search'),
      ],
      cited: [cite('i-c'), cite('l-c')],
      counts: { recalled: 4, cited: 2, citedPercent: 50 },
      sessions: [{ id: 's-sort', role: 'main' }],
    }
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(data)
    const wrapper = bar({ sessionId: 's-sort' })
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(true))

    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true))

    const ids = wrapper.findAll('[data-testid="memory-recall-entry"]').map((row) => row.attributes('data-entry-id'))
    expect(ids).toEqual(['i-c', 'i-u', 'l-c', 'l-u'])

    await wrapper.findAll('[data-testid="memory-recall-entry"]')[0]!.trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('injected-cited.md')
    wrapper.unmount()
  })
})

describe('the webview composer background-process banner (plan 654)', () => {
  beforeEach(() => {
    setLocale('zh')
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockRejectedValue(new Error('unavailable'))
  })

  afterEach(() => {
    setForebrainHttpAdapter(null)
    vi.restoreAllMocks()
  })

  const runningRow = {
    id: 7, pid: 4711, command: 'npm run dev', workDir: '/ws/repo', session: 's-9',
    log: '/state/process/7.log', running: true, startedMs: 1700000000000,
    exitCode: 0, exitSignal: 0, logBytes: 2048,
  }

  it('draws the banner from the prop and emits view-processes on View', async () => {
    const wrapper = bar({ backgroundProcesses: [runningRow] } as never)
    const banner = wrapper.find('[data-testid="background-processes-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('1 个后台进程仍在运行')
    await wrapper.get('[data-testid="background-processes-view"]').trigger('click')
    expect(wrapper.emitted('view-processes')).toHaveLength(1)
    wrapper.unmount()
  })

  it('draws no banner when no process is running', () => {
    const wrapper = bar()
    expect(wrapper.find('[data-testid="background-processes-banner"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
