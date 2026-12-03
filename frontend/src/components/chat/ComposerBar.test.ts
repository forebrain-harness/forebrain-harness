import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import tip from '@/directives/tip'
import { h, ref } from 'vue'

import { PromptInputProvider } from '@repo/elements/prompt-input'
import { forebrainApi } from '@/lib/api'
import { setLocale } from '@/locales'
import { usePendingActions } from '@/composables/usePendingActions'
import { PendingActionsKey } from '@/composables/providePendingActions'
import ComposerPlusMenu from './ComposerPlusMenu.vue'
import ModeChip from './ModeChip.vue'
import EffortChip from './EffortChip.vue'
import ContextRing from './ContextRing.vue'
import McpNotice from './McpNotice.vue'
import ApprovalCard from './ApprovalCard.vue'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

/**
 * The composer's new bottom bar, one test per rule the plan sets: the "+"
 * menu inserts the goal command and the session's skills, the mode chip is
 * disabled while a run is going, the context ring turns at 80%, the effort
 * chip offers only the levels the catalog reports, and the MCP notice keeps
 * the raw error behind "查看详情".
 */

beforeAll(() => {
  setLocale('zh')
})
afterAll(async () => {
  await vi.dynamicImportSettled()
  setLocale('en')
})
afterEach(() => vi.restoreAllMocks())

describe('ComposerPlusMenu', () => {
  // The attachments entry goes through the composer's own provider, exactly
  // as it sits in the page's footer.
  function mountMenu() {
    return mount(PromptInputProvider, {
      slots: { default: () => h(ComposerPlusMenu) },
      props: { onSubmit: () => {} },
    })
  }

  it('inserts /goal and a picked skill as commands', async () => {
    vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      surface: 'webchat',
      query: '',
      options: { duringRun: false, sideConversation: false },
      records: [
        { canonicalName: 'goal', name: 'goal', description: '目标', category: 'command', argumentHint: '', actionKind: '', allowedModes: [], supportsInlineArgs: true, availableDuringRun: true, availableInSideConversation: true, visibility: '' },
        { canonicalName: 'improve', name: 'improve', description: '审查计划', category: 'skill', argumentHint: '', actionKind: '', allowedModes: [], supportsInlineArgs: true, availableDuringRun: true, availableInSideConversation: true, visibility: '' },
      ],
    } as never)
    const wrapper = mountMenu()
    await flushPromises()

    const menu = wrapper.findComponent(ComposerPlusMenu)
    await menu.find('[data-testid="composer-plus"]').trigger('click')
    await menu.find('[data-testid="plus-goal"]').trigger('click')
    await menu.find('[data-testid="composer-plus"]').trigger('click')
    await menu.find('[data-testid="plus-skill-improve"]').trigger('click')

    expect(menu.emitted('insert')).toEqual([['/goal '], ['/improve ']])
    wrapper.unmount()
  })
})

describe('ModeChip', () => {
  it('is disabled while a run is going and selects through the page', async () => {
    const wrapper = mount(ModeChip, { props: { mode: 'agent', disabled: true } })
    expect(wrapper.find('[data-testid="mode-chip"]').attributes('disabled')).toBeDefined()

    await wrapper.setProps({ disabled: false })
    await wrapper.find('[data-testid="mode-chip"]').trigger('click')
    await wrapper.find('[data-testid="mode-option-plan"]').trigger('click')
    expect(wrapper.emitted('select')).toEqual([['plan']])
    wrapper.unmount()
  })
})

describe('ContextRing', () => {
  it('stays quiet below 80 and names its percentage at or above it', () => {
    const calm = mount(ContextRing, { props: { percent: 79 } })
    expect(calm.find('.forebrain-ctx-ring-pc').exists()).toBe(false)
    calm.unmount()

    const warn = mount(ContextRing, { props: { percent: 86 } })
    expect(warn.find('.forebrain-ctx-ring-pc').text()).toBe('86%')
    warn.unmount()
  })
})

describe('EffortChip', () => {
  async function openMenu(props: { effort: string; efforts: string[]; defaultEffort?: string }) {
    const wrapper = mount(EffortChip, { props })
    await wrapper.find('[data-testid="effort-chip"]').trigger('click')
    return wrapper
  }
  const ids = (wrapper: Awaited<ReturnType<typeof openMenu>>) =>
    wrapper.findAll('.forebrain-chip-menu-opt').map((option) => option.attributes('data-testid'))

  // The menu is the levels the catalog offers, in the project's own order, and
// nothing more: no 「默认」 row and no mark saying which level the model page
// configured (owner 2026-12-03).
  it('offers the model’s levels when the model is configured with one', async () => {
    const wrapper = await openMenu({ effort: 'high', efforts: ['high', 'low'], defaultEffort: 'high' })

    expect(ids(wrapper)).toEqual(['effort-option-low', 'effort-option-high'])
    expect(wrapper.find('[data-testid="effort-option-default"]').exists()).toBe(false)
    // A row is the label alone: no wire id beside it and no setting mark.
    expect(wrapper.findAll('.forebrain-chip-menu-opt code, .forebrain-chip-menu-opt em')).toHaveLength(0)
    expect(wrapper.find('[data-testid="effort-option-high"]').attributes('aria-selected')).toBe('true')

    await wrapper.find('[data-testid="effort-option-low"]').trigger('click')
    expect(wrapper.emitted('select')).toEqual([['low']])
    wrapper.unmount()
  })

  // A conversation that pins nothing opens on the level it would run on — the
  // nearest to medium when the model configures none of its own.
  it('shows the nearest-to-medium level as current when nothing configures one', async () => {
    const wrapper = await openMenu({ effort: '', efforts: ['low', 'high'], defaultEffort: '' })

    expect(ids(wrapper)).toEqual(['effort-option-low', 'effort-option-high'])
    expect(wrapper.find('[data-testid="effort-option-high"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-testid="effort-chip"]').text()).toContain('高')
    wrapper.unmount()
  })

  // The same for a stored empty level once the model page configured one: the
  // chip reads that level, and nothing marks it as the row's setting.
  it('shows the row’s default for a stored empty level, unmarked', async () => {
    const wrapper = await openMenu({ effort: '', efforts: ['low', 'high'], defaultEffort: 'high' })

    expect(wrapper.find('[data-testid="effort-option-high"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-testid="effort-chip"]').text()).toContain('高')
    expect(wrapper.findAll('.forebrain-chip-menu-tag')).toHaveLength(0)
    wrapper.unmount()
  })

  it('never lists a default row', async () => {
    const wrapper = await openMenu({ effort: '', efforts: ['low'], defaultEffort: '' })

    expect(ids(wrapper)).toEqual(['effort-option-low'])
    expect(wrapper.find('[data-testid="effort-option-default"]').exists()).toBe(false)
    wrapper.unmount()
  })

  // Picking the level the chip already shows is a real choice: it pins what was
  // only the level in force.
  it('picking the preselected level pins it', async () => {
    const wrapper = await openMenu({ effort: '', efforts: ['low', 'high'], defaultEffort: '' })

    await wrapper.find('[data-testid="effort-option-high"]').trigger('click')
    expect(wrapper.emitted('select')).toEqual([['high']])
    wrapper.unmount()
  })

  // A model that allows turning thinking off puts 「关闭思考」 first: the catalog
  // already lists none first, and the menu keeps the project's order.
  it('leads with 关闭思考 for a model that may switch thinking off', async () => {
    const wrapper = await openMenu({ effort: 'low', efforts: ['low', 'none'], defaultEffort: 'low' })

    const options = wrapper.findAll('.forebrain-chip-menu-opt')
    expect(options[0].attributes('data-testid')).toBe('effort-option-none')
    expect(options[0].text()).toContain('关闭思考')
    wrapper.unmount()
  })
})

describe('McpNotice', () => {
  it('announces the failed servers once and keeps their words behind the toggle', async () => {
    const wrapper = mount(McpNotice, { props: { failures: [
      { name: 'playwright', error: 'startup timed out after 30s' },
      { name: 'github', error: 'handshake refused' },
    ] } })

    const notice = wrapper.find('[data-testid="mcp-notice"]')
    expect(notice.text()).toContain('playwright、github')
    expect(notice.text()).toContain('修好后新开对话即可。')
    expect(wrapper.find('[data-testid="mcp-notice-detail"]').isVisible()).toBe(false)

    await wrapper.find('[data-testid="mcp-notice-toggle"]').trigger('click')
    const details = wrapper.findAll('[data-testid="mcp-notice-detail"]')
    expect(details).toHaveLength(2)
    expect(details[0].text()).toContain('startup timed out after 30s')

    await wrapper.find('[data-testid="mcp-notice-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="mcp-notice-detail"]').isVisible()).toBe(false)
    wrapper.unmount()
  })

  it('draws nothing when every server started', () => {
    const wrapper = mount(McpNotice, { props: { failures: [] } })
    expect(wrapper.find('[data-testid="mcp-notice"]').exists()).toBe(false)
    wrapper.unmount()
  })
})

describe('ApprovalCard hosting the pending set', () => {
  it('answers a parked approval from the thread, with the panel\'s own control', async () => {
    vi.spyOn(forebrainApi, 'actionsList')
      .mockResolvedValueOnce([{
        id: 'a1', kind: 'shell', status: 'pending',
        payloadJson: JSON.stringify({ command: 'go test ./...', justification: 'run the tests' }),
        createdAt: 1, updatedAt: 1,
        permissionSuggestion: { permissionToolName: 'Bash', availableDecisions: ['accept', 'cancel'] },
      }])
      .mockResolvedValue([])
    const approve = vi.spyOn(forebrainApi, 'actionsApprove').mockResolvedValue({} as never)
    // The card reads the page's one store, provided the way the page provides
    // it (plan 138) — the tail frame is its fallback surface.
    const store = usePendingActions({ sessionId: ref('s1'), version: ref(0), contextUsedPercent: ref(null) })
    const wrapper = mount(ApprovalCard, { global: { provide: { [PendingActionsKey]: store } } })
    await flushPromises()

    const card = wrapper.find('[data-testid="pending-approval"]')
    expect(card.exists()).toBe(true)
    expect(card.text()).toContain('要运行这条命令吗？')
    await card.find('[data-testid="pending-decision-accept"]').trigger('click')
    await flushPromises()

    expect(approve).toHaveBeenCalledWith('a1', { reason: 'web:accept', decision: 'accept' })
    expect(wrapper.find('[data-testid="pending-approval"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
