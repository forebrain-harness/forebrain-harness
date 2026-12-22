import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import { h, nextTick } from 'vue'
import { PromptInputProvider } from '@repo/elements/prompt-input'

import tip from '@/directives/tip'
import { forebrainApi, type SlashCommandRecord } from '@/lib/api'
import { hideTip, useTooltipState } from '@/composables/useTooltip'
import { setLocale } from '@/locales'
import ComposerPlusMenu from './ComposerPlusMenu.vue'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

function skillRecord(name: string): SlashCommandRecord {
  return {
    canonicalName: name, name, description: `${name} does its thing`, category: 'skill',
    argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs: false,
    availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
  } as SlashCommandRecord
}

/**
 * The "+" opens the same sheet in the conversation and in a subagent's tab:
 * attachments and the skills that view may run. The goal belongs to the whole
 * conversation, so a subagent's tab does not offer it. In a conversation the
 * sheet leads with the Plan mode and Full Access switches, and the "+" itself
 * carries those two states.
 */
describe('ComposerPlusMenu', () => {
  beforeAll(() => setLocale('en'))
  afterEach(() => {
    vi.restoreAllMocks()
    setLocale('en')
    hideTip()
  })

  interface ApprovalConfig {
    visible?: boolean
    fixed?: boolean
    current?: string | null
    defaultPreset?: string | null
    read?: () => Promise<{ current: string | null }>
  }

  function mountMenu(props: Record<string, unknown> = {}, approval: ApprovalConfig = {}) {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [skillRecord('plan-writing')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    const switchRead = vi.spyOn(forebrainApi, 'approvalPresetSwitch').mockResolvedValue({
      visible: approval.visible ?? true,
      fixed: approval.fixed ?? false,
    })
    const read = approval.read ?? (() => Promise.resolve({
      current: props.sessionId ? (approval.current ?? 'workspace_write') : (approval.defaultPreset ?? 'workspace_write'),
    }))
    if (props.sessionId) {
      vi.spyOn(forebrainApi, 'sessionPresetCurrent').mockImplementation(read)
    } else {
      vi.spyOn(forebrainApi, 'approvalDefault').mockImplementation(read)
    }
    const wrapper = mount(PromptInputProvider, {
      props: { maxFiles: 5, accept: 'image/*,application/pdf' },
      slots: { default: () => h(ComposerPlusMenu, props) },
      global: { directives: { tip } },
    })
    return { wrapper, menu: wrapper.findComponent(ComposerPlusMenu), list, switchRead }
  }

  it('offers the goal, the attachment and the skills to the conversation', async () => {
    const { menu, list } = mountMenu()
    await menu.get('[data-testid="composer-plus"]').trigger('click')
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-btw"]').exists()).toBe(false)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-skill-plan-writing"]').exists()).toBe(true)
    expect(list).toHaveBeenCalledWith('webchat', '', {})
  })

  it('offers /btw only when the surface has a side-question panel', async () => {
    const { menu } = mountMenu({ sideQuestions: true })
    await menu.get('[data-testid="composer-plus"]').trigger('click')
    expect(menu.find('[data-testid="plus-btw"]').exists()).toBe(true)
  })

  it('leaves the goal out of a subagent tab and asks for its own skills', async () => {
    const { menu, list, switchRead } = mountMenu({ subagentView: true })
    await menu.get('[data-testid="composer-plus"]').trigger('click')
    expect(menu.find('[data-testid="plus-goal"]').exists()).toBe(false)
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(true)
    expect(menu.find('[data-testid="plus-skill-plan-writing"]').exists()).toBe(true)
    // A subagent has no conversation-level mode or approval switch.
    expect(menu.find('[data-testid="plus-plan-switch"]').exists()).toBe(false)
    expect(menu.find('[data-testid="plus-full-switch"]').exists()).toBe(false)
    expect(switchRead).not.toHaveBeenCalled()
    expect(list).toHaveBeenCalledWith('webchat', '', { subagentView: true })
  })

  it('inserts the picked skill’s command and closes the sheet', async () => {
    const { menu } = mountMenu({ subagentView: true })
    await menu.get('[data-testid="composer-plus"]').trigger('click')
    await menu.get('[data-testid="plus-skill-plan-writing"]').trigger('click')
    expect(menu.emitted('insert')).toEqual([['/plan-writing ']])
    expect(menu.find('[data-testid="plus-attach"]').exists()).toBe(false)
  })

  // The sheet opens above the "+" that opened it — its containing block is the
  // button's own wrapper — not above the whole composer, and its width is set
  // for it (a menu, not the composer's width).
  it('anchors the sheet to the plus button and sizes it itself', async () => {
    const { menu } = mountMenu()
    const button = menu.get('[data-testid="composer-plus"]')
    const wrapper = button.element.parentElement as HTMLElement
    expect(wrapper.classList.contains('relative')).toBe(true)
    await button.trigger('click')
    const sheet = menu.get('.forebrain-plus-pop').element as HTMLElement
    expect(wrapper.contains(sheet)).toBe(true)
    expect(sheet.style.width).toBe('440px')
  })

  describe('the two switches', () => {
    it('leads the sheet with plan mode and full access, and toggles them in place', async () => {
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      const sheet = menu.get('.forebrain-plus-pop')
      const switches = sheet.findAll('[role="switch"]')
      expect(switches).toHaveLength(2)
      expect(switches[0].attributes('data-testid')).toBe('plus-plan-switch')
      expect(switches[1].attributes('data-testid')).toBe('plus-full-switch')
      expect(switches[0].attributes('aria-label')).toBe('Plan mode')
      expect(switches[1].attributes('aria-label')).toBe('Full Access')
      expect(sheet.text()).toContain('Plan mode')
      expect(sheet.text()).toContain('Full Access')
      expect(switches[0].attributes('aria-checked')).toBe('false')
      expect(switches[1].attributes('aria-checked')).toBe('false')

      await switches[0].trigger('click')
      expect(menu.emitted('select-mode')).toEqual([['plan']])
      // The sheet stays open: the switch is an in-place toggle.
      expect(menu.find('.forebrain-plus-pop').exists()).toBe(true)
    })

    it('lets the row label toggle the switch too, once per click', async () => {
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      await menu.get('[data-testid="plus-plan-row"] b').trigger('click')
      expect(menu.emitted('select-mode')).toEqual([['plan']])
      await menu.get('[data-testid="plus-plan-switch"]').trigger('click')
      expect(menu.emitted('select-mode')).toEqual([['plan'], ['plan']])
    })

    it('shows plan mode on the + as a brand tint and asks for agent when flipped back', async () => {
      const { menu } = mountMenu({ mode: 'plan', sessionId: 's1' })
      await flushPromises()
      const plus = menu.get('[data-testid="composer-plus"]')
      expect(plus.classes()).toContain('forebrain-plus-btn--plan')
      expect(plus.attributes('aria-label')).toBe('Add, Plan mode')
      await plus.trigger('click')
      expect(menu.get('[data-testid="plus-plan-switch"]').attributes('aria-checked')).toBe('true')
      await menu.get('[data-testid="plus-plan-switch"]').trigger('click')
      expect(menu.emitted('select-mode')).toEqual([['agent']])
    })

    it('disables the plan switch while a run is going but leaves full access toggleable', async () => {
      const session = vi.spyOn(forebrainApi, 'sessionPreset').mockResolvedValue({ ok: true })
      const { menu } = mountMenu({ mode: 'plan', modeDisabled: true, sessionId: 's1' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      const plan = menu.get('[data-testid="plus-plan-switch"]')
      expect(plan.attributes('disabled')).toBeDefined()
      await plan.trigger('click')
      await menu.get('[data-testid="plus-plan-row"] b').trigger('click')
      expect(menu.emitted('select-mode')).toBeUndefined()
      const full = menu.get('[data-testid="plus-full-switch"]')
      expect(full.attributes('disabled')).toBeUndefined()
      await full.trigger('click')
      await flushPromises()
      expect(session).toHaveBeenCalledWith('s1', 'full_access')
    })

    it('switches the approval preset in place and keeps the sheet open', async () => {
      let releaseWrite!: (value: { ok: boolean }) => void
      const session = vi.spyOn(forebrainApi, 'sessionPreset')
      session.mockImplementationOnce(() => new Promise((resolve) => { releaseWrite = resolve }))
      session.mockResolvedValue({ ok: true })
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, { current: 'workspace_write' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      const full = menu.get('[data-testid="plus-full-switch"]')
      expect(full.attributes('aria-checked')).toBe('false')

      await full.trigger('click')
      expect(session).toHaveBeenCalledWith('s1', 'full_access')
      // Switching pins the switch while the write is in flight.
      expect(full.attributes('disabled')).toBeDefined()
      releaseWrite({ ok: true })
      await flushPromises()
      expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('true')
      expect(menu.find('.forebrain-plus-pop').exists()).toBe(true)
      expect(menu.get('[data-testid="composer-plus"]').attributes('aria-label')).toBe('Add, Full Access')
      expect(menu.find('[data-testid="plus-full-access-dot"]').exists()).toBe(true)

      await menu.get('[data-testid="plus-full-switch"]').trigger('click')
      await flushPromises()
      expect(session).toHaveBeenLastCalledWith('s1', 'workspace_write')
      expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('false')
    })

    it('keeps the switch at its old state and shows the failure under the switches', async () => {
      vi.spyOn(forebrainApi, 'sessionPreset').mockRejectedValue(new Error('HTTP 503'))
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, { current: 'workspace_write' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      await menu.get('[data-testid="plus-full-switch"]').trigger('click')
      await flushPromises()
      expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('false')
      const alert = menu.get('[data-testid="approval-picker-error"]')
      expect(alert.attributes('role')).toBe('alert')
      expect(alert.text()).toBe('HTTP 503')
      // Closing the sheet clears the failure; the next open starts clean.
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      expect(menu.find('[data-testid="approval-picker-error"]').exists()).toBe(false)
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      expect(menu.find('[data-testid="approval-picker-error"]').exists()).toBe(false)
    })

    it('disables the + while the composer locks it', async () => {
      const { menu } = mountMenu({ mode: 'agent', disabled: true, sessionId: 's1' })
      expect(menu.get('[data-testid="composer-plus"]').attributes('disabled')).toBeDefined()
    })
  })

  describe('the approval switch', () => {
    it('is fixed at full access and disabled when there is no sandbox', async () => {
      const session = vi.spyOn(forebrainApi, 'sessionPreset').mockResolvedValue({ ok: true })
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, { visible: false, current: 'full_access' })
      await flushPromises()
      const plus = menu.get('[data-testid="composer-plus"]')
      expect(plus.attributes('aria-label')).toBe('Add, Full Access')
      expect(menu.find('[data-testid="plus-full-access-dot"]').exists()).toBe(true)
      await plus.trigger('click')
      const full = menu.get('[data-testid="plus-full-switch"]')
      expect(full.attributes('aria-checked')).toBe('true')
      expect(full.attributes('disabled')).toBeDefined()
      await full.trigger('click')
      await menu.get('[data-testid="plus-full-row"] b').trigger('click')
      expect(session).not.toHaveBeenCalled()
      // And no hint of a sandbox, in the words the plan keeps off the screen.
      expect(menu.text()).not.toContain('YOLO')
      expect(menu.text()).not.toContain('Sandbox unavailable')
    })

    it('is fixed at full access and disabled on a --yolo gateway', async () => {
      const session = vi.spyOn(forebrainApi, 'sessionPreset').mockResolvedValue({ ok: true })
      for (const sessionId of ['s1', null]) {
        const { wrapper, menu } = mountMenu({ mode: 'agent', sessionId }, { visible: true, fixed: true, current: 'full_access' })
        await flushPromises()
        await menu.get('[data-testid="composer-plus"]').trigger('click')
        const full = menu.get('[data-testid="plus-full-switch"]')
        expect(full.attributes('aria-checked')).toBe('true')
        expect(full.attributes('disabled')).toBeDefined()
        await full.trigger('click')
        expect((menu.vm as unknown as { takeDraft: () => string | null }).takeDraft()).toBeNull()
        wrapper.unmount()
      }
      expect(session).not.toHaveBeenCalled()
    })

    // A new chat has no conversation, and the switch still works: it shows the
    // agent's default, and a pick is held until the page hands it to the
    // conversation the first message opens.
    it('is usable on a new chat and holds a pick as a draft the page takes once', async () => {
      const session = vi.spyOn(forebrainApi, 'sessionPreset').mockResolvedValue({ ok: true })
      const { menu } = mountMenu({ mode: 'agent', sessionId: null }, { defaultPreset: 'workspace_write' })
      await flushPromises()
      await menu.get('[data-testid="composer-plus"]').trigger('click')
      const full = menu.get('[data-testid="plus-full-switch"]')
      expect(full.attributes('aria-checked')).toBe('false')
      expect(full.attributes('disabled')).toBeUndefined()
      await full.trigger('click')
      expect(session).not.toHaveBeenCalled()
      expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('true')
      const exposed = menu.vm as unknown as { takeDraft: () => string | null }
      expect(exposed.takeDraft()).toBe('full_access')
      expect(exposed.takeDraft()).toBeNull()
    })

    it('has no draft when nothing was picked', async () => {
      const { menu } = mountMenu({ mode: 'agent', sessionId: null }, { defaultPreset: 'workspace_write' })
      await flushPromises()
      expect((menu.vm as unknown as { takeDraft: () => string | null }).takeDraft()).toBeNull()
    })

    // The switch states a concrete preset at every moment, including the two
    // when the server has not spoken: the read is still in flight, or it
    // failed. It echoes the concrete preset the conversation would start under
    // — never a third word that is not on the menu (owner 2026-11-26).
    describe('before the state is read', () => {
      it('echoes the concrete default preset while the read is in flight', async () => {
        const { wrapper, menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, {
          read: () => new Promise<{ current: string | null }>(() => {}),
        })
        await menu.get('[data-testid="composer-plus"]').trigger('click')
        expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('false')
        expect(menu.text()).not.toContain('Follow default')
        wrapper.unmount()
      })

      it('keeps the concrete preset when the read fails, and says why', async () => {
        const { wrapper, menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, {
          read: () => Promise.reject(new Error('HTTP 503')),
        })
        await flushPromises()
        await menu.get('[data-testid="composer-plus"]').trigger('click')
        expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-checked')).toBe('false')
        expect(menu.get('[data-testid="approval-picker-error"]').text()).toBe('HTTP 503')
        expect(menu.text()).not.toContain('Follow default')
        wrapper.unmount()
      })
    })
  })

  describe('the + button state', () => {
    it('names both states in Chinese, tints the + for plan mode and shows the Full Access dot', async () => {
      setLocale('zh')
      const { menu } = mountMenu({ mode: 'plan', sessionId: 's1' }, { current: 'full_access' })
      await flushPromises()
      const plus = menu.get('[data-testid="composer-plus"]')
      expect(plus.attributes('aria-label')).toBe('添加，计划模式，完全访问')
      expect(plus.classes()).toContain('forebrain-plus-btn--plan')
      expect(menu.find('[data-testid="plus-full-access-dot"]').exists()).toBe(true)
      await plus.trigger('click')
      expect(menu.get('[data-testid="plus-plan-switch"]').attributes('aria-label')).toBe('计划模式')
      expect(menu.get('[data-testid="plus-full-switch"]').attributes('aria-label')).toBe('完全访问')
    })

    it('leaves the + undecorated in the default state', async () => {
      const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' }, { current: 'workspace_write' })
      await flushPromises()
      const plus = menu.get('[data-testid="composer-plus"]')
      expect(plus.attributes('aria-label')).toBe('Add')
      expect(plus.classes()).not.toContain('forebrain-plus-btn--plan')
      expect(menu.find('[data-testid="plus-full-access-dot"]').exists()).toBe(false)
    })

    it('shows the state-aware tip at once on hover, with no native title, and hides it while the sheet is open', async () => {
      const { menu } = mountMenu({ mode: 'plan', sessionId: 's1' }, { current: 'full_access' })
      await flushPromises()
      const plus = menu.get('[data-testid="composer-plus"]')
      expect(plus.attributes('title')).toBeUndefined()
      expect(plus.attributes('aria-label')).toBe('Add, Plan mode, Full Access')
      await plus.trigger('mouseenter')
      expect(useTooltipState().text).toBe('Add, Plan mode, Full Access')
      await plus.trigger('mouseleave')
      expect(useTooltipState().text).toBe('')
      await plus.trigger('click')
      await plus.trigger('mouseenter')
      expect(useTooltipState().text).toBe('')
    })
  })

  it('closes the sheet on Escape and hands focus back to the +', async () => {
    const { menu } = mountMenu({ mode: 'agent', sessionId: 's1' })
    await flushPromises()
    const plus = menu.get('[data-testid="composer-plus"]')
    await plus.trigger('click')
    expect(menu.find('.forebrain-plus-pop').exists()).toBe(true)
    const focus = vi.spyOn(plus.element as HTMLElement, 'focus')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(menu.find('.forebrain-plus-pop').exists()).toBe(false)
    expect(focus).toHaveBeenCalled()
  })
})
