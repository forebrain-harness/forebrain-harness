import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import ComposerBar from './ComposerBar.vue'
import ModeChip from '@/components/chat/ModeChip.vue'
import ModelChip from '@/components/chat/ModelChip.vue'
import ProjectPill from '@/components/chat/ProjectPill.vue'
import { PeerDirectoryKey } from '@/composables/providePeerDirectory'
import { setForebrainHttpAdapter } from '@/lib/api'
import { emptyPendingInputPreview, type PeerDirectoryView, type RuntimeStatus } from '@/composables/useChatStream'
import type { PeerAgentRow, ProjectRecord, SessionModelResponse } from '@/lib/api'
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
  afterEach(() => vi.restoreAllMocks())

  it('draws the bar from the first frame: pill, plus, mode, preset, view mode, model, send', () => {
    const wrapper = bar()
    expect(wrapper.findComponent(ProjectPill).exists()).toBe(true)
    // The send button is icon-only: its job is spoken by the aria-label.
    expect(wrapper.find('button[aria-label="发送"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Agent')
  })

  it('keeps only the two approval presets, no read-only sandbox tier', async () => {
    setForebrainHttpAdapter(async (config) => {
      return { data: JSON.stringify({ preset: 'workspace_write' }), status: 200, statusText: '', headers: {}, config } as never
    })
    try {
      const wrapper = bar({ sessionId: 's-1' })
      for (let i = 0; i < 5; i += 1) await new Promise((resolve) => setTimeout(resolve, 10))
      // Owner ruling: the plugin mirrors TUI/web — exactly Workspace write and
      // Full Access; the three-mode sandbox select (read-only tier) is gone.
      expect(wrapper.find('[data-testid="sandbox-mode-select"]').exists()).toBe(false)
      const picker = wrapper.findComponent({ name: 'ApprovalPresetPicker' })
      expect(picker.exists()).toBe(true)
      await picker.get('[data-testid="approval-picker"]').trigger('click')
      expect(picker.findAll('[data-testid^="approval-option-"]').map((o) => o.attributes('data-testid'))).toEqual([
        'approval-option-workspace_write',
        'approval-option-full_access',
      ])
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

  it('hands a mode pick to the parent', async () => {
    const wrapper = bar()
    await wrapper.findComponent(ModeChip).vm.$emit('select', 'plan')
    expect(wrapper.emitted('select-mode')?.[0]).toEqual(['plan'])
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
})
