import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, h, nextTick } from 'vue'
import { PromptInputProvider, usePromptInput, type PromptInputContext } from '@repo/elements/prompt-input'

import tip from '@/directives/tip'
import { forebrainApi, type SlashCommandRecord } from '@/lib/api'
import { setLocale } from '@/locales'
import ForebrainPromptTextarea from './ForebrainPromptTextarea.vue'
import sfcSource from './ForebrainPromptTextarea.vue?raw'

/**
 * A message the composer is given back — withdrawn before its turn began, or
 * recalled from the queue — comes back whole: its text, the files it uploaded,
 * the images the @ picker attached, and any picked file that never uploaded.
 * Everything it holds besides text is shown, and can be taken off again.
 */
describe('ForebrainPromptTextarea', () => {
  beforeAll(() => {
    setLocale('en')
    URL.createObjectURL = vi.fn(() => 'blob:composer')
    URL.revokeObjectURL = vi.fn()
  })
  afterAll(() => setLocale('en'))

  function mountComposer(props: Record<string, unknown> = {}) {
    let context!: PromptInputContext
    const Probe = defineComponent({
      setup() {
        context = usePromptInput()
        return () => null
      },
    })
    const wrapper = mount(PromptInputProvider, {
      props: { maxFiles: 5, accept: 'image/*,application/pdf' },
      slots: { default: () => [h(ForebrainPromptTextarea, props), h(Probe)] },
      global: { directives: { tip } },
    })
    const composer = wrapper.findComponent(ForebrainPromptTextarea)
    return { wrapper, composer, context: () => context }
  }

  it('takes a message back ahead of the draft, with everything it attached', async () => {
    const { composer, context } = mountComposer()
    const picked = new File(['x'], 'later.png', { type: 'image/png' })
    context().setTextInput('typed since')
    context().addFiles([picked])
    const unsent = new File(['y'], 'unsent.pdf', { type: 'application/pdf' })

    composer.vm.restoreSubmission({
      text: 'look at these',
      attachments: [{ fileId: 'file-1', filename: 'spec.pdf', mediaType: 'application/pdf' }],
      mentionImages: ['shots/diagram.png'],
    }, [unsent])
    await nextTick()

    expect((composer.find('textarea').element as HTMLTextAreaElement).value).toBe('look at these\ntyped since')
    // The file that never uploaded is picked again, ahead of the one picked since.
    expect(context().files.value.map((file) => file.file)).toEqual([unsent, picked])
    // Everything the message carries besides text sits in one row: the files
    // still to upload, the uploads it came back with, and its @ images.
    const chips = composer.findAll('li')
    expect(chips.map((chip) => chip.text().replace(/^Remove/, ''))).toEqual(['unsent.pdf', 'later.png', 'spec.pdf', 'diagram.png'])
    expect(chips[3].attributes('title')).toBeUndefined()
    expect(composer.vm.hasAttached()).toBe(true)
  })

  it('attaches an image picked from the workspace', async () => {
    const accept = vi.spyOn(forebrainApi, 'mentionAccept').mockResolvedValue({ draft: 'see ', cursor: 4, imagePath: 'shots/diagram.png', keepOpen: false })
    try {
      const { composer, context } = mountComposer()
      context().setTextInput('see ')
      await nextTick()
      await composer.vm.insertWorkspacePath('shots/diagram.png')
      await nextTick()
      expect(composer.findAll('li').map((chip) => chip.text())).toEqual(['diagram.png'])
      expect(composer.vm.takeAttached().mentionImages).toEqual(['shots/diagram.png'])
    } finally {
      accept.mockRestore()
    }
  })

  it('lets each attached item be taken off, and hands the rest over once', async () => {
    const { composer } = mountComposer()
    composer.vm.restoreSubmission({
      text: '',
      attachments: [{ fileId: 'file-1', filename: '', mediaType: '' }],
      mentionImages: ['a.png', 'b.png'],
    })
    await nextTick()
    // An upload the gateway could not describe is still shown, by a generic name.
    expect(composer.findAll('li').map((chip) => chip.text())).toEqual(['Attachment', 'a.png', 'b.png'])

    await composer.find('button[aria-label="Remove a.png"]').trigger('click')
    expect(composer.findAll('li').map((chip) => chip.text())).toEqual(['Attachment', 'b.png'])

    expect(composer.vm.takeAttached()).toEqual({
      attachments: [{ fileId: 'file-1', filename: '', mediaType: '' }],
      mentionImages: ['b.png'],
    })
    await nextTick()
    expect(composer.vm.hasAttached()).toBe(false)
    expect(composer.findAll('li')).toHaveLength(0)
  })

  it('previews a picked picture from its thumbnail in the shared dialog', async () => {
    const { wrapper, composer, context } = mountComposer()
    context().addFiles([new File(['x'], 'shot.png', { type: 'image/png' })])
    await nextTick()

    const thumb = composer.get('button[aria-label="Preview shot.png"]')
    expect(thumb.get('img').attributes('src')).toBe('blob:composer')
    await thumb.trigger('click')
    await flushPromises()
    const dialog = document.querySelector('[data-testid="attachment-preview-dialog"]')
    expect(dialog).not.toBeNull()
    expect(dialog?.querySelector('img')?.getAttribute('src')).toBe('blob:composer')
    wrapper.unmount()
  })

  it('draws a plain image glyph, not a broken picture, when a picked picture cannot load', async () => {
    const { wrapper, composer, context } = mountComposer()
    context().addFiles([new File(['x'], 'shot.png', { type: 'image/png' })])
    await nextTick()
    await composer.get('img').trigger('error')
    expect(composer.find('button[aria-label="Preview shot.png"]').exists()).toBe(false)
    expect(composer.find('li').text()).toBe('shot.png')
    wrapper.unmount()
  })

  it('draws an uploaded picture from its bytes and previews it from the thumbnail', async () => {
    const preview = vi.spyOn(forebrainApi, 'filePreviewUrl').mockResolvedValue('blob:uploaded')
    try {
      const { wrapper, composer } = mountComposer()
      composer.vm.restoreSubmission({
        text: '',
        attachments: [{ fileId: 'file-1', filename: 'shot.png', mediaType: 'image/png' }],
        mentionImages: [],
      })
      await nextTick()
      await flushPromises()
      const thumb = composer.get('button[aria-label="Preview shot.png"]')
      expect(thumb.get('img').attributes('src')).toBe('blob:uploaded')
      await thumb.trigger('click')
      await flushPromises()
      const dialog = document.querySelector('[data-testid="attachment-preview-dialog"]')
      expect(dialog?.querySelector('img')?.getAttribute('src')).toBe('blob:uploaded')
      expect(preview).toHaveBeenCalledWith('file-1')
      wrapper.unmount()
    } finally {
      preview.mockRestore()
    }
  })

  it('keeps the plain glyph when an uploaded picture cannot be read', async () => {
    const preview = vi.spyOn(forebrainApi, 'filePreviewUrl').mockRejectedValue(new Error('gone'))
    try {
      const { wrapper, composer } = mountComposer()
      composer.vm.restoreSubmission({
        text: '',
        attachments: [{ fileId: 'file-1', filename: 'shot.png', mediaType: 'image/png' }],
        mentionImages: [],
      })
      await nextTick()
      await flushPromises()
      expect(composer.find('button[aria-label="Preview shot.png"]').exists()).toBe(false)
      expect(composer.find('li').text()).toBe('shot.png')
      wrapper.unmount()
    } finally {
      preview.mockRestore()
    }
  })

  it('folds a row that outgrows the composer into +N and expands it into wrapped rows', async () => {
    const callbacks: Array<() => void> = []
    class FakeResizeObserver {
      constructor(cb: () => void) { callbacks.push(cb) }
      observe() {}
      unobserve() {}
      disconnect() {}
    }
    const globals = globalThis as unknown as { ResizeObserver?: unknown }
    const original = globals.ResizeObserver
    globals.ResizeObserver = FakeResizeObserver
    try {
      const { composer } = mountComposer()
      composer.vm.restoreSubmission({
        text: '',
        attachments: [],
        mentionImages: ['a.png', 'b.png', 'c.png', 'd.png'],
      })
      await flushPromises()
      await nextTick()

      const list = composer.get('[data-testid="attachments-row"]').element as HTMLElement
      Object.defineProperty(list, 'clientWidth', { configurable: true, value: 300 })
      const probe = composer.get('.att-probe').element
      probe.querySelectorAll('.att-chip').forEach((chip) => {
        chip.getBoundingClientRect = () => ({ width: 110 } as DOMRect)
      })
      const moreProbe = probe.querySelector('.composer-att-fold') as HTMLElement
      moreProbe.getBoundingClientRect = () => ({ width: 40 } as DOMRect)
      callbacks.forEach((cb) => cb())
      await nextTick()

      const expand = composer.get('[data-testid="attachments-expand"]')
      expect(expand.text()).toBe('+2')
      expect(composer.findAll('li')).toHaveLength(3)

      await expand.trigger('click')
      await nextTick()
      expect(composer.find('[data-testid="attachments-collapse"]').exists()).toBe(true)
      expect(composer.findAll('li')).toHaveLength(5)

      await composer.get('[data-testid="attachments-collapse"]').trigger('click')
      await nextTick()
      expect(composer.get('[data-testid="attachments-expand"]').text()).toBe('+2')

      Object.defineProperty(list, 'clientWidth', { configurable: true, value: 1200 })
      callbacks.forEach((cb) => cb())
      await nextTick()
      expect(composer.find('[data-testid="attachments-expand"]').exists()).toBe(false)
      expect(composer.find('[data-testid="attachments-collapse"]').exists()).toBe(false)
      expect(composer.findAll('li')).toHaveLength(4)
    } finally {
      if (original === undefined) delete globals.ResizeObserver
      else globals.ResizeObserver = original
    }
  })

  // Pressing "/" opens the skill picker: the web offers no built-in command,
  // so a "/" at the start of the message lists skills and nothing else.
  it('lists only skills at the start of the message, and keeps the highlight in view', async () => {
    const record = (name: string, category: string): SlashCommandRecord => ({
      canonicalName: name,
      name,
      description: `${name} does its thing`,
      category,
      argumentHint: '',
      actionKind: 'local',
      allowedModes: [],
      supportsInlineArgs: false,
      availableDuringRun: true,
      availableInSideConversation: true,
      visibility: 'public',
    } as SlashCommandRecord)
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [record('model', 'model'), record('mcp', 'tools'), record('model-tuning', 'skill'), record('audit', 'skill')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    const scrolled = vi.fn()
    const scrollIntoView = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrolled
    try {
      const { composer } = mountComposer()
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '/m'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(2, 2)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(2))
      expect(list).toHaveBeenLastCalledWith('webchat', 'm', expect.anything())
      expect(composer.find('.forebrain-menu-head').exists()).toBe(false)
      expect(composer.findAll('[role="menuitem"]').map((item) => item.find('.forebrain-menu-name').text())).toEqual([
        '/model-tuning',
        '/audit',
      ])

      await textarea.trigger('keydown', { key: 'ArrowDown' })
      await nextTick()
      const items = composer.findAll('[role="menuitem"]')
      expect(items.map((item) => item.attributes('data-highlighted'))).toEqual([undefined, 'true'])
      expect(scrolled).toHaveBeenCalledWith({ block: 'nearest' })
      expect(scrolled.mock.contexts[scrolled.mock.contexts.length - 1]).toBe(items[1].element)
    } finally {
      list.mockRestore()
      Element.prototype.scrollIntoView = scrollIntoView
    }
  })
  // A skill is drawn as its signature, not as a paragraph: the identifier, what
  // it takes held at the row's edge, and one line of what it does. No title bar
  // above the list — the menu opens straight into it like the model and effort
  // pickers do; the row Enter would take is the one marked, so the keyboard and
  // the pointer share a single state.
  it('draws a skill as its signature and marks the row Enter would insert', async () => {
    const audit = {
      canonicalName: 'audit', name: 'audit', description: 'Audit a project', category: 'skill',
      argumentHint: '[request]', actionKind: 'local', allowedModes: [], supportsInlineArgs: true,
      availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
    } as SlashCommandRecord
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [audit],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { composer } = mountComposer()
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '/'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(1, 1)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(1))

      const row = composer.find('[role="menuitem"]')
      expect(row.find('.forebrain-menu-name').text()).toBe('/audit')
      expect(row.find('.forebrain-menu-tag').text()).toBe('[request]')
      expect(row.find('.forebrain-menu-desc').text()).toBe('Audit a project')
      expect(row.classes()).toContain('forebrain-menu-row--on')

      await textarea.trigger('keydown', { key: 'Enter' })
      await nextTick()
      expect(composer.find('.forebrain-menu').exists()).toBe(false)
    } finally {
      list.mockRestore()
    }
  })
  // Typing, and Escape with no run to interrupt, are how the reader stops a
  // continuation waiting on a usage limit; a message restored into the
  // composer is not the reader typing and must not stop it.
  it('reports the reader typing and an idle Escape', async () => {
    const { composer } = mountComposer()
    composer.vm.restoreSubmission({ text: 'restored', attachments: [], mentionImages: [] }, [])
    await nextTick()
    expect(composer.emitted('typed')).toBeUndefined()

    const textarea = composer.find('textarea')
    await textarea.setValue('a')
    expect(composer.emitted('typed')).toHaveLength(1)

    await textarea.trigger('keydown', { key: 'Escape' })
    expect(composer.emitted('escape')).toHaveLength(1)
    expect(composer.emitted('interrupt-run')).toBeUndefined()
  })

  it('recalls the newest queued message on Shift+← whenever the queue shows one', async () => {
    const shown = mountComposer({ queueVisible: true })
    await shown.composer.find('textarea').trigger('keydown', { key: 'ArrowLeft', shiftKey: true })
    expect(shown.composer.emitted('edit-last-queued')).toHaveLength(1)

    const empty = mountComposer()
    await empty.composer.find('textarea').trigger('keydown', { key: 'ArrowLeft', shiftKey: true })
    expect(empty.composer.emitted('edit-last-queued')).toBeUndefined()
  })

  // A "/" that is not the start of the message lists only skills, and an accept
  // replaces just the token — the rest of the message survives.
  it('lists only skills mid-message and replaces just the token', async () => {
    const record = (name: string, category: string, supportsInlineArgs: boolean): SlashCommandRecord => ({
      canonicalName: name, name, description: `${name} does its thing`, category,
      argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs,
      availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
    } as SlashCommandRecord)
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [record('plan', 'mode', true), record('model-tuning', 'skill', true)],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { composer, context } = mountComposer()
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '看下 /m'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(5, 5)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(1))
      // The built-in command is filtered out; only the skill remains.
      expect(composer.findAll('[role="menuitem"]').map((item) => item.find('.forebrain-menu-name').text())).toEqual([
        '/model-tuning',
      ])
      await textarea.trigger('keydown', { key: 'Enter' })
      await nextTick()
      expect(context().textInput.value).toBe('看下 /model-tuning ')
    } finally {
      list.mockRestore()
    }
  })

  // After a command is chosen or typed, its argument hint — the variants a
  // skill such as /audit takes — shows dimmed after it, as in the terminal,
  // and goes as soon as an argument follows.
  it('shows a chosen or typed command\'s argument hint until an argument is typed', async () => {
    const audit = {
      canonicalName: 'audit', name: 'audit', description: 'audit a project', category: 'skill',
      argumentHint: '[quick|deep|branch]', actionKind: 'local', allowedModes: [], supportsInlineArgs: true,
      availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
    } as SlashCommandRecord
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [audit],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { composer, context } = mountComposer()
      const textarea = composer.find('textarea')
      const area = textarea.element as HTMLTextAreaElement
      const hint = () => composer.find('[data-testid="composer-argument-hint"]')

      // Chosen from the menu.
      area.value = '/au'
      area.setSelectionRange(3, 3)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(1))
      await textarea.trigger('keydown', { key: 'Enter' })
      await nextTick()
      expect(context().textInput.value).toBe('/audit ')
      await vi.waitFor(() => expect(hint().exists()).toBe(true))
      expect(hint().text()).toContain('[quick|deep|branch]')

      // An argument hides it.
      context().textInput.value = '/audit quick'
      await nextTick()
      expect(hint().exists()).toBe(false)

      // Typed by hand, the command is looked up and its hint shown.
      context().textInput.value = ''
      await nextTick()
      context().textInput.value = '/audit '
      await vi.waitFor(() => expect(hint().exists()).toBe(true))
      expect(list).toHaveBeenLastCalledWith('webchat', 'audit', expect.anything())
    } finally {
      list.mockRestore()
    }
  })

  // A command typed in front of a message already in the composer completes in
  // place: the message stays, as the command's arguments.
  it('keeps the message a leading command was typed in front of', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [{
        canonicalName: 'plan', name: 'plan', description: 'plan does its thing', category: 'skill',
        argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs: false,
        availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
      } as SlashCommandRecord],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { composer, context } = mountComposer()
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '/pl commit 1527'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(3, 3)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(1))
      expect(list).toHaveBeenLastCalledWith('webchat', 'pl', expect.anything())
      await textarea.trigger('keydown', { key: 'Tab' })
      await nextTick()
      expect(context().textInput.value).toBe('/plan commit 1527')
    } finally {
      list.mockRestore()
    }
  })

  // A subagent's tab lists the commands that view may run, so the composer
  // says which view it belongs to on every "/" request.
  it('asks for a subagent view’s commands when it belongs to a subagent tab', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [{
        canonicalName: 'compact', name: 'compact', description: 'compact does its thing', category: 'skill',
        argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs: false,
        availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
      } as SlashCommandRecord],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { composer } = mountComposer({ subagentView: true })
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '/'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(1, 1)
      await textarea.trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[role="menuitem"]')).toHaveLength(1))
      expect(list).toHaveBeenLastCalledWith('webchat', '', expect.objectContaining({ subagentView: true }))
    } finally {
      list.mockRestore()
    }
  })

  function chipSkillRecord(name: string): SlashCommandRecord {
    return {
      canonicalName: name, name, description: `${name} skill`, category: 'skill',
      argumentHint: '', actionKind: 'local', allowedModes: [], supportsInlineArgs: true,
      availableDuringRun: true, availableInSideConversation: true, visibility: 'public',
    } as SlashCommandRecord
  }

  it('renders a chip for every selected skill without rewriting the submitted text', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [chipSkillRecord('improve'), chipSkillRecord('audit')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { wrapper, composer, context } = mountComposer()
      const original = '先 /improve 再看 /audit ，结尾'
      context().setTextInput(original)
      await vi.waitFor(() => expect(composer.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(2))

      const chips = composer.findAll('[data-testid="composer-skill-chip"]')
      expect(chips[0].text()).toContain('improve')
      expect(chips[1].text()).toContain('audit')
      expect(chips[0].find('svg').exists()).toBe(false)
      expect(chips[1].find('svg').exists()).toBe(false)
      expect(chips[0].get('.composer-skill-chip-name').text()).toBe('improve')
      expect(chips[1].get('.composer-skill-chip-name').text()).toBe('audit')
      for (const chip of chips) {
        const style = getComputedStyle(chip.element as HTMLElement)
        expect(style.overflow).not.toBe('hidden')
        expect(style.textOverflow).not.toBe('ellipsis')
      }
      const textarea = composer.find('textarea')
      expect((textarea.element as HTMLTextAreaElement).value).toBe(original)
      expect(context().textInput.value).toBe(original)
      expect(textarea.classes()).toContain('composer-mirroring')
      const mirror = composer.get('[data-testid="composer-skill-mirror"]')
      expect(mirror.attributes('aria-hidden')).toBe('true')
      expect(mirror.classes()).toContain('composer-skill-mirror')
      wrapper.unmount()
    } finally {
      list.mockRestore()
    }
  })

  function scopedCssBlock(): string {
    const match = /<style scoped>([\s\S]*?)<\/style>/.exec(sfcSource)
    expect(match, '<style scoped> block exists').not.toBeNull()
    return match![1]
  }

  function cssRuleBody(selector: string): string {
    const css = scopedCssBlock()
    const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const match = new RegExp(`(?:^|\\n)\\s*${escaped}\\s*\\{([^}]*)\\}`).exec(css)
    expect(match, `CSS rule for ${selector} exists`).not.toBeNull()
    return match![1]
  }

  it('never ellipsizes or clips full skill names from 1 to 180 characters', async () => {
    const longName = 's' + 'killname'.repeat(22)
    expect(longName.length).toBeGreaterThan(100)
    const names = ['a', 'i', 'audit', 'improve', 'architecture-optimization', longName]
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: names.map(chipSkillRecord),
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { wrapper, composer, context } = mountComposer()
      const original = '用 /a，再 /i 看 /audit /improve /architecture-optimization /' + longName + ' 结束'
      context().setTextInput(original)
      await nextTick()
      const textarea = composer.find('textarea')
      const area = textarea.element as HTMLTextAreaElement
      area.setSelectionRange(0, 0)
      await textarea.trigger('input')
      await vi.waitFor(() => {
        expect(composer.find('[data-testid="composer-skill-mirror"]').exists()).toBe(true)
        expect(composer.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(names.length)
      })

      const chips = composer.findAll('[data-testid="composer-skill-chip"]')
      chips.forEach((chip, index) => {
        const name = names[index]
        expect(chip.attributes('data-skill')).toBe(name)
        expect(chip.find('svg').exists()).toBe(false)
        expect(chip.get('.composer-skill-raw').text()).toBe(`/${name}`)

        const chipEl = chip.element as HTMLElement
        const style = getComputedStyle(chipEl)
        expect(style.overflow).not.toBe('hidden')
        expect(style.textOverflow).not.toBe('ellipsis')

        const label = chip.get('.composer-skill-chip-name')
        expect(label.text()).toBe(name)
        expect(label.element.textContent).toBe(name)
        expect(label.element.textContent!.length).toBe(name.length)
      })
      expect(chips[5].get('.composer-skill-chip-name').element.textContent!.length).toBe(longName.length)

      // Vitest jsdom does not inject SFC <style scoped> sheets by default, so
      // assert the exact stylesheet rules deterministically from raw source.
      const tokenCss = cssRuleBody('.composer-skill-token')
      expect(tokenCss).toContain('position: relative')
      expect(tokenCss).toContain('white-space: inherit')
      expect(tokenCss).not.toContain('white-space: pre')
      expect(tokenCss).not.toContain('display: inline-block')

      const chipCss = cssRuleBody('.composer-skill-chip')
      expect(chipCss).toContain('width: max-content')
      expect(chipCss).toContain('max-width: none')
      expect(chipCss).not.toMatch(/overflow\s*:\s*hidden/)
      expect(chipCss).not.toContain('text-overflow')
      expect(chipCss).toContain('left: 0')
      expect(chipCss).toContain('top: 0.14em')
      expect(chipCss).toContain('transform: none')
      expect(chipCss).not.toContain('translate(')
      expect(chipCss).not.toContain('left: 50%')
      expect(chipCss).toContain('height: 1.3em')
      expect(chipCss).toContain('font-size: 0.88em')
      expect(chipCss).toContain('padding: 0 0.16em')
      expect(chipCss).toContain('display: flex')
      expect(chipCss).toContain('align-items: center')
      expect(chipCss).toContain('justify-content: center')
      expect(chipCss).toContain('var(--forebrain-brand-1)')
      expect(chipCss).toContain('var(--forebrain-brand-soft)')
      expect(chipCss).toContain('var(--forebrain-brand-border)')
      expect(chipCss).not.toMatch(/#[0-9a-fA-F]{3,8}\b/)

      const nameCss = cssRuleBody('.composer-skill-chip-name')
      expect(nameCss).not.toMatch(/text-overflow\s*:\s*ellipsis/)
      expect(nameCss).not.toContain('text-overflow')
      expect(nameCss).not.toMatch(/overflow\s*:\s*hidden/)
      expect(nameCss).toContain('white-space: nowrap')
      expect(nameCss).toContain('font-size: 1em')

      expect(scopedCssBlock()).not.toMatch(/\.composer-skill-chip\s+svg/)
      expect(scopedCssBlock()).toContain('.composer-skill-raw { visibility: hidden; }')
      expect(sfcSource).not.toContain('Sparkles')

      expect(area.value).toBe(original)
      expect(context().textInput.value).toBe(original)
      expect(textarea.classes()).toContain('composer-mirroring')
      wrapper.unmount()
    } finally {
      list.mockRestore()
    }
  })

  it('falls back to full raw text, never a clipped pill, when a pill would exceed the mirror inner width', async () => {
    const longName = 'l' + 'ongname'.repeat(20)
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [chipSkillRecord('a'), chipSkillRecord(longName)],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)

    const resizeInstances: Array<{ cb: ResizeObserverCallback; elements: Element[] }> = []
    class FakeResizeObserver {
      private entry: { cb: ResizeObserverCallback; elements: Element[] }
      constructor(cb: ResizeObserverCallback) {
        this.entry = { cb, elements: [] }
        resizeInstances.push(this.entry)
      }
      observe(el: Element) { this.entry.elements.push(el) }
      unobserve(el: Element) {
        this.entry.elements = this.entry.elements.filter((item) => item !== el)
      }
      disconnect() { this.entry.elements = [] }
    }
    const globals = globalThis as unknown as { ResizeObserver?: unknown }
    const originalResizeObserver = globals.ResizeObserver
    globals.ResizeObserver = FakeResizeObserver

    let mirrorRight = 200
    const rect = (left: number, right: number): DOMRect => ({
      left, right, width: right - left, top: 0, bottom: 20, height: 20, x: left, y: 0,
      toJSON: () => ({}),
    })
    const rectSpy = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      if (this.getAttribute('data-testid') === 'composer-skill-mirror') {
        return rect(0, mirrorRight)
      }
      if (this.classList.contains('composer-skill-chip')) {
        const width = this.textContent === 'a' ? 120 : 600
        return rect(40, 40 + width)
      }
      return rect(0, 0)
    })

    try {
      const { wrapper, composer, context } = mountComposer()
      const original = '看 /a 和 /' + longName + ' 结束'
      context().setTextInput(original)
      await nextTick()
      const area = composer.find('textarea').element as HTMLTextAreaElement
      area.setSelectionRange(0, 0)
      await composer.find('textarea').trigger('input')

      // Inner width 200: 'a' pill (40..160) fits, long pill (40..640) would clip.
      await vi.waitFor(() => {
        const mirror = composer.find('[data-testid="composer-skill-mirror"]')
        expect(mirror.exists()).toBe(true)
        expect(composer.findAll('[data-testid="composer-skill-chip"]').map((chip) => chip.attributes('data-skill'))).toEqual(['a'])
        expect(mirror.findAll('.composer-skill-text').map((el) => el.text())).toContain(`/${longName}`)
      })

      const mirror = composer.get('[data-testid="composer-skill-mirror"]')
      expect(mirror.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(1)
      const rawSpan = mirror.findAll('.composer-skill-text').find((el) => el.text() === `/${longName}`)!
      expect(rawSpan.element.textContent).toBe(`/${longName}`)
      expect(rawSpan.element.textContent!.length).toBe(longName.length + 1)
      expect(mirror.text()).not.toContain('…')
      expect(area.value).toBe(original)
      expect(context().textInput.value).toBe(original)

      // After settle, no further re-renders flip chips (no update loop).
      const settledHtml = composer.html()
      await new Promise((resolve) => setTimeout(resolve, 50))
      expect(composer.html()).toBe(settledHtml)

      // Growing the composer width brings the long-name chip back once it fits.
      mirrorRight = 800
      for (const entry of resizeInstances) entry.cb([] as ResizeObserverEntry[], {} as ResizeObserver)
      await vi.waitFor(() => {
        expect(composer.findAll('[data-testid="composer-skill-chip"]').map((chip) => chip.attributes('data-skill'))).toEqual(['a', longName])
      })
      expect(area.value).toBe(original)
      wrapper.unmount()
    } finally {
      rectSpy.mockRestore()
      if (originalResizeObserver === undefined) delete globals.ResizeObserver
      else globals.ResizeObserver = originalResizeObserver
      list.mockRestore()
    }
  })

  it('keeps the token being edited raw and still chips the accepted skills', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [chipSkillRecord('improve'), chipSkillRecord('audit')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { wrapper, composer } = mountComposer()
      const textarea = composer.find('textarea')
      const area = textarea.element as HTMLTextAreaElement
      const text = '先 /improve 再看 /audit'
      area.value = text
      area.setSelectionRange(text.length, text.length)
      await textarea.trigger('input')
      await vi.waitFor(() => {
        expect(composer.findAll('[role="menuitem"]').length).toBeGreaterThan(0)
        expect(composer.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(1)
      })

      const chips = composer.findAll('[data-testid="composer-skill-chip"]')
      expect(chips[0].attributes('data-skill')).toBe('improve')
      const skillNames = chips.map((chip) => chip.attributes('data-skill'))
      expect(skillNames).not.toContain('audit')
      const mirror = composer.get('[data-testid="composer-skill-mirror"]')
      expect(mirror.text()).toContain('/audit')
      expect(area.value).toBe(text)
      wrapper.unmount()
    } finally {
      list.mockRestore()
    }
  })

  it('hides the mirror while composing, disabled, or with unknown skills', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [chipSkillRecord('improve'), chipSkillRecord('audit')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const disabledMount = mountComposer({ disabled: true })
      disabledMount.context().setTextInput('看 /improve 结束')
      await flushPromises()
      await nextTick()
      expect(disabledMount.composer.find('[data-testid="composer-skill-mirror"]').exists()).toBe(false)
      disabledMount.wrapper.unmount()

      const { wrapper, composer, context } = mountComposer()
      context().setTextInput('看 /improve 结束')
      await vi.waitFor(() => expect(composer.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(1))
      const textarea = composer.find('textarea')
      await textarea.trigger('compositionstart')
      expect(composer.find('[data-testid="composer-skill-mirror"]').exists()).toBe(false)
      await textarea.trigger('compositionend')
      await vi.waitFor(() => expect(composer.find('[data-testid="composer-skill-mirror"]').exists()).toBe(true))

      context().setTextInput('/unknown')
      await flushPromises()
      await nextTick()
      expect(composer.find('[data-testid="composer-skill-mirror"]').exists()).toBe(false)
      wrapper.unmount()
    } finally {
      list.mockRestore()
    }
  })

  it('chips a skill followed by punctuation and rejects mid-word slashes', async () => {
    const list = vi.spyOn(forebrainApi, 'slashCommands').mockResolvedValue({
      records: [chipSkillRecord('improve'), chipSkillRecord('audit')],
    } as Awaited<ReturnType<typeof forebrainApi.slashCommands>>)
    try {
      const { wrapper, composer, context } = mountComposer()
      context().setTextInput('用 /improve，再试 a/b 和 /audit')
      await nextTick()
      const area = composer.find('textarea').element as HTMLTextAreaElement
      area.setSelectionRange(0, 0)
      await composer.find('textarea').trigger('input')
      await vi.waitFor(() => expect(composer.findAll('[data-testid="composer-skill-chip"]')).toHaveLength(2))
      const skills = composer.findAll('[data-testid="composer-skill-chip"]').map((chip) => chip.attributes('data-skill'))
      expect(skills).toEqual(['improve', 'audit'])
      wrapper.unmount()
    } finally {
      list.mockRestore()
    }
  })

  // A mid-word "@" (foo@bar) is not a mention: neither picker opens.
  it('ignores a mid-word @', async () => {
    const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
    try {
      const { composer } = mountComposer()
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = 'foo@bar'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(7, 7)
      await textarea.trigger('input')
      await nextTick()
      expect(composer.findAll('[role="menu"]')).toHaveLength(0)
      expect(search).not.toHaveBeenCalled()
    } finally {
      search.mockRestore()
    }
  })

  // 提交/撤回把草稿清空时走的是宿主对 ref 的直接写（submitForm 的 clearInput），没有 input 事件：
  // 选择器必须跟着草稿一起走，否则 @ 菜单留在空输入框上。
  // 断言用「有界 settle 循环」而不是 vi.waitFor：这条路径上 jsdom 会抛一个 select 事件，
  // 它也会触发 syncMentionState，于是没修好的代码在 waitFor 下也能等到菜单消失（空转）。
  it('closes the @ picker when the host clears the draft for a submission', async () => {
    const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
    try {
      const { composer, context } = mountComposer()
      const textarea = composer.find('textarea')
      const draft = '@vscode/test-electron'
      ;(textarea.element as HTMLTextAreaElement).value = draft
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(draft.length, draft.length)
      await textarea.trigger('input')
      await nextTick()
      expect(composer.findAll('[role="menu"]').length).toBeGreaterThan(0)

      context().setTextInput('')          // 就是 clearInput() 做的那一次写入
      for (let i = 0; i < 8 && composer.findAll('[role="menu"]').length > 0; i++) await nextTick()
      expect(composer.findAll('[role="menu"]')).toHaveLength(0)
    } finally {
      search.mockRestore()
    }
  })

  // 草稿里有 @token、菜单停在 root 层（Bots/Files 两行）时按 Enter：菜单不持这个键，
  // 消息必须一次就发出去（修复前这一下被 openSubmenu 吞掉，只能点发送按钮或先 Esc）。
  it('sends on the first Enter while the @ menu sits at its root level', async () => {
    const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
    try {
      const { wrapper, composer } = mountComposer()
      const textarea = composer.find('textarea')
      const draft = '@vscode/test-electron'
      ;(textarea.element as HTMLTextAreaElement).value = draft
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(draft.length, draft.length)
      await textarea.trigger('input')
      await nextTick()
      expect(composer.findAll('[role="menu"]').length).toBeGreaterThan(0)

      await textarea.trigger('keydown', { key: 'Enter' })
      await vi.waitFor(() => expect(wrapper.emitted('submit')).toHaveLength(1))
      for (let i = 0; i < 8 && composer.findAll('[role="menu"]').length > 0; i++) await nextTick()
      expect(composer.findAll('[role="menu"]')).toHaveLength(0)
    } finally {
      search.mockRestore()
    }
  })

  // The @ picker resolves against the conversation's file view, so its scope
  // rides every candidate request: the composer is told which project or
  // session it belongs to and passes it straight through.
  // root 层的 Enter 已还给发送（owner 2026-12-01），进子菜单用 →。
  it('resolves the @ picker against the conversation scope', async () => {
    const search = vi.spyOn(forebrainApi, 'mentionSearch').mockResolvedValue({ query: '', records: [] })
    try {
      const { composer } = mountComposer({ scope: { sessionId: 's1' } })
      const textarea = composer.find('textarea')
      ;(textarea.element as HTMLTextAreaElement).value = '@'
      ;(textarea.element as HTMLTextAreaElement).setSelectionRange(1, 1)
      await textarea.trigger('input')
      await textarea.trigger('keydown', { key: 'ArrowDown' })
      await textarea.trigger('keydown', { key: 'ArrowRight' })
      await vi.waitFor(() => expect(search).toHaveBeenCalled())
      expect(search).toHaveBeenLastCalledWith('', { sessionId: 's1' })
    } finally {
      search.mockRestore()
    }
  })

  // The idle composer's next-step ghost (plan 344): with an empty draft and a
  // prediction showing, Tab / Right / End takes it into the draft without sending,
  // Enter sends it directly, and a non-empty draft or a run in flight ignores it.
  describe('next-step suggestion ghost', () => {
    it('shows the prediction as the placeholder only while idle and empty', async () => {
      const { composer, context } = mountComposer({ suggestion: 'run the tests', placeholder: 'Type a message' })
      await nextTick()
      expect(composer.find('textarea').attributes('placeholder')).toBe('run the tests')
      context().setTextInput('x')
      await nextTick()
      expect(composer.find('textarea').attributes('placeholder')).toBe('Type a message')
    })

    it('hides the prediction while a run is in flight', async () => {
      const { composer } = mountComposer({ suggestion: 'run the tests', placeholder: 'Type a message', duringRun: true })
      await nextTick()
      expect(composer.find('textarea').attributes('placeholder')).toBe('Type a message')
    })

    it.each(['Tab', 'ArrowRight', 'End'])('takes the ghost into the draft on %s without sending', async (key) => {
      const { wrapper, composer, context } = mountComposer({ suggestion: 'run the tests' })
      await composer.find('textarea').trigger('keydown', { key })
      await nextTick()
      expect(context().textInput.value).toBe('run the tests')
      expect(composer.emitted('suggestion-accepted')).toHaveLength(1)
      expect(wrapper.emitted('submit')).toBeUndefined()
    })

    it('sends the ghost directly on Enter with an empty draft', async () => {
      const { wrapper, composer } = mountComposer({ suggestion: 'run the tests' })
      await composer.find('textarea').trigger('keydown', { key: 'Enter' })
      await vi.waitFor(() => expect(wrapper.emitted('submit')).toHaveLength(1))
      expect(wrapper.emitted('submit')![0][0]).toMatchObject({ text: 'run the tests' })
    })

    it('leaves a non-empty draft alone: Enter sends the draft, Tab does not accept', async () => {
      const { wrapper, composer, context } = mountComposer({ suggestion: 'run the tests' })
      context().setTextInput('my own message')
      await nextTick()
      await composer.find('textarea').trigger('keydown', { key: 'Tab' })
      await nextTick()
      expect(context().textInput.value).toBe('my own message')
      expect(composer.emitted('suggestion-accepted')).toBeUndefined()
      await composer.find('textarea').trigger('keydown', { key: 'Enter' })
      await vi.waitFor(() => expect(wrapper.emitted('submit')).toHaveLength(1))
      expect(wrapper.emitted('submit')![0][0]).toMatchObject({ text: 'my own message' })
    })

    it('does not accept the ghost during a run', async () => {
      const { composer, context } = mountComposer({ suggestion: 'run the tests', duringRun: true })
      await composer.find('textarea').trigger('keydown', { key: 'ArrowRight' })
      await nextTick()
      expect(context().textInput.value).toBe('')
      expect(composer.emitted('suggestion-accepted')).toBeUndefined()
    })
  })
})
