import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { config, flushPromises, mount } from '@vue/test-utils'
import { enableAutoUnmount } from '@vue/test-utils'
import { nextTick } from 'vue'

import tip from '@/directives/tip'
import { forebrainApi, type MemoryRecall } from '@/lib/api'
import { setLocale } from '@/locales'
import MemoryRecallChip from './MemoryRecallChip.vue'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

/**
 * The composer footer's memories chip (plan 586). It draws only when this
 * conversation actually recalled memory, reads the gateway's own recall view
 * whenever the conversation, a finished run or the popover opening calls for
 * it, and never offers a way to change memory.
 */
describe('MemoryRecallChip', () => {
  beforeEach(() => setLocale('en'))
  afterEach(() => {
    vi.restoreAllMocks()
    setLocale('en')
  })
  // The focus assertions read `document.activeElement`, which jsdom keeps only
  // for elements the document holds — so these mounts attach.
  enableAutoUnmount(afterEach)

  const recall = (counts: Partial<MemoryRecall['counts']> = {}): MemoryRecall => ({
    recalled: [
      {
        id: 'r1',
        scope: 'project',
        path: 'memory_summary.md',
        kind: 'summary',
        source: 'injected',
        firstSeen: { at: '2026-12-27T09:41:00Z', sessionId: 's1', agent: 'main' },
        tokens: 742,
        excerpt: '- Every inbound webhook handler checks the dedupe table.',
      },
    ],
    cited: [],
    counts: { recalled: 6, cited: 3, citedPercent: 50, ...counts },
    sessions: [{ id: 's1', role: 'main' }],
  })

  function chip(props: Record<string, unknown> = {}) {
    return mount(MemoryRecallChip, {
      attachTo: document.body,
      props: { sessionId: 's1', running: false, ...props },
    })
  }

  it('draws nothing until memory was recalled, and shows the collector’s reading when it was', async () => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall({ recalled: 0, cited: 0, citedPercent: 0 }))
    const empty = chip()
    await flushPromises()
    expect(empty.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)
    expect(empty.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
    empty.unmount()

    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = chip()
    await flushPromises()
    expect(read).toHaveBeenCalledWith('s1')
    const button = wrapper.get('[data-testid="memory-recall-chip"]')
    expect(button.text()).toContain('memories')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('3/6')
    expect(button.attributes('aria-haspopup')).toBe('dialog')
    expect(button.attributes('aria-expanded')).toBe('false')
    expect(button.attributes('aria-controls')).toBe('memory-recall-dialog')
    expect(button.attributes('aria-label')).toBe('Memory recall, 3 cited of 6 recalled')
    // The popover is anchored to the chip's own relative wrapper.
    expect((button.element.parentElement as HTMLElement).className).toContain('relative')
  })

  it('reads nothing without a conversation, and stays quiet when the read fails', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const none = chip({ sessionId: null })
    await flushPromises()
    expect(read).not.toHaveBeenCalled()
    expect(none.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)
    none.unmount()

    read.mockRejectedValue(new Error('HTTP 503'))
    const failed = chip()
    await flushPromises()
    // No error surface: the read-only entry just has no chip to open.
    expect(failed.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)
    expect(failed.text()).not.toContain('HTTP 503')
  })

  it('toggles the popover from the chip, and closes it on Escape with the focus back on the chip', async () => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = chip()
    await flushPromises()
    const button = wrapper.get('[data-testid="memory-recall-chip"]')

    await button.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    expect(button.attributes('aria-expanded')).toBe('true')
    // The dialog takes the focus it just opened, on its close button.
    expect(document.activeElement).toBe(wrapper.get('[data-testid="memory-recall-close"]').element)

    await button.trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
    expect(document.activeElement).toBe(button.element)

    // A second click closes it again.
    await button.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    await button.trigger('click')
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)

    // The X closes it and hands the focus back.
    await button.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-close"]').trigger('click')
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
    expect(document.activeElement).toBe(button.element)
  })

  it('closes on a click outside its own wrapper', async () => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = chip()
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)

    document.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true }))
    await nextTick()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
  })

  it('reads again when a run finishes and whenever the popover opens', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = chip()
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ running: true })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(1)
    await wrapper.setProps({ running: false })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(2)

    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(3)
  })

  it('reads when the run’s first output lands, so memory the engine injected shows from the first turn', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories')
      .mockResolvedValueOnce(recall({ recalled: 0, cited: 0, citedPercent: 0 }))
      .mockResolvedValue(recall())
    // A new conversation, its first turn already going: the opening read found
    // nothing, because the engine freezes the memory instruction inside the
    // model call that is still waiting for its first output.
    const wrapper = chip({ running: true, outputStarted: false })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)

    // The first output is the first moment what was brought in automatically
    // is on disk: the chip reads and shows it while the run is still going.
    await wrapper.setProps({ outputStarted: true })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('3/6')

    // Once the chip shows, a later run's first output asks for nothing more —
    // the injected set is frozen for the conversation — and the run's finish
    // still reads.
    await wrapper.setProps({ outputStarted: false, running: false })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(3)
    await wrapper.setProps({ running: true, outputStarted: true })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(3)
  })

  it('asks again at the run’s first output when the opening read failed', async () => {
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories')
      .mockRejectedValueOnce(new Error('HTTP 503'))
      .mockResolvedValue(recall())
    const wrapper = chip({ running: true })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)

    await wrapper.setProps({ outputStarted: true })
    await flushPromises()
    expect(read).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('3/6')
  })

  it('takes the chip and the popover away when the recall empties', async () => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())
    const wrapper = chip()
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)

    // A later read that recalls nothing leaves nothing behind.
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall({ recalled: 0, cited: 0, citedPercent: 0 }))
    await wrapper.setProps({ running: true })
    await wrapper.setProps({ running: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-chip"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
  })

  it('hands its management link picks to the surface that owns them', async () => {
    vi.spyOn(forebrainApi, 'chatSessionMemories').mockResolvedValue(recall())

    const web = chip({ surface: 'web', projectId: 'p1' })
    await flushPromises()
    await web.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(web.find('[data-testid="memory-recall-project"]').exists()).toBe(true)
    await web.get('[data-testid="memory-recall-project"]').trigger('click')
    await web.get('[data-testid="memory-recall-global"]').trigger('click')
    expect(web.emitted('project-memory')).toHaveLength(1)
    expect(web.emitted('global-memory')).toHaveLength(1)
    web.unmount()

    const code = chip({ surface: 'vscode' })
    await flushPromises()
    await code.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    await code.get('[data-testid="memory-recall-manage"]').trigger('click')
    expect(code.emitted('manage-memory')).toHaveLength(1)
    expect(code.emitted('project-memory')).toBeUndefined()
  })

  it('keeps the open entry when a refresh inserts an entry ahead of it', async () => {
    type Entry = MemoryRecall['recalled'][number]
    const entry = (id: string, scope: Entry['scope'], path: string, excerpt: string): Entry => ({
      id,
      scope,
      path,
      kind: 'note',
      source: 'read',
      firstSeen: { at: '2026-12-27T09:49:00Z', sessionId: 's1', agent: 'main' },
      tokens: 12,
      excerpt,
    })
    const withEntries = (entries: Entry[]): MemoryRecall => ({
      recalled: entries,
      cited: [],
      counts: { recalled: entries.length, cited: 0, citedPercent: 0 },
      sessions: [{ id: 's1', role: 'main' }],
    })
    const a = entry('r1', 'project', 'notes/a.md', 'a excerpt')
    const b = entry('r2', 'project', 'notes/b.md', 'b excerpt')
    const first = withEntries([a, b])
    // 'global' < 'project': the new global entry sorts ahead of both, and the
    // collector renumbers its positional ids after it.
    const shifted = withEntries([
      entry('r1', 'global', 'notes/g.md', 'g excerpt'),
      { ...a, id: 'r2' },
      { ...b, id: 'r3' },
    ])
    const dropped = withEntries([{ ...a, id: 'r1' }])

    let answerNext: ((value: MemoryRecall) => void) | null = null
    vi.spyOn(forebrainApi, 'chatSessionMemories')
      .mockResolvedValueOnce(first)
      .mockImplementationOnce(() => new Promise<MemoryRecall>((resolve) => { answerNext = resolve }))
      .mockImplementationOnce(() => new Promise<MemoryRecall>((resolve) => { answerNext = resolve }))
    const wrapper = chip()
    await flushPromises()

    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-entry"][data-entry-id="r2"]').trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')

    answerNext!(shifted)
    await flushPromises()
    // The old r2 is notes/a.md now; the detail still shows the file that was open.
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')
    expect(wrapper.get('[data-testid="memory-recall-excerpt"]').text()).toContain('b excerpt')

    // Reopening reads again; a reading that no longer recalls the file goes
    // back to the list instead.
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-entry"][data-entry-id="r3"]').trigger('click')
    expect(wrapper.get('[data-testid="memory-recall-path"]').text()).toBe('notes/b.md')
    answerNext!(dropped)
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-detail"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="memory-recall-entry"]')).toHaveLength(1)
  })

  it('closes the popover and drops the old reading when the conversation changes', async () => {
    const first = recall()
    const second = recall({ recalled: 4, cited: 0, citedPercent: 0 })
    const read = vi.spyOn(forebrainApi, 'chatSessionMemories').mockImplementation(
      async (sessionId: string) => (sessionId === 's2' ? second : first),
    )
    const wrapper = chip({ sessionId: 's1' })
    await flushPromises()
    await wrapper.get('[data-testid="memory-recall-chip"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('3/6')

    await wrapper.setProps({ sessionId: 's2' })
    // The old conversation's popover is gone before the new read lands.
    expect(wrapper.find('[data-testid="memory-recall-popover"]').exists()).toBe(false)
    await flushPromises()
    expect(read).toHaveBeenLastCalledWith('s2')
    expect(wrapper.get('[data-testid="memory-recall-count"]').text()).toBe('0/4')
  })
})
