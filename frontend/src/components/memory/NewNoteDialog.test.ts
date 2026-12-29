import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import NewNoteDialog from './NewNoteDialog.vue'

/**
 * The New note dialog: a title and the note's text, no path input and no core
 * file anywhere in it. Cancel or Escape hands back a closed dialog, and the
 * next open starts from an empty form.
 */
const mounted: VueWrapper[] = []

async function mountDialog(open = true, extra: { creating?: boolean; error?: string } = {}): Promise<VueWrapper> {
  const wrapper = mount(NewNoteDialog, {
    props: { open, ...extra },
    global: { directives: { tip }, stubs: { teleport: InlineTeleport } },
    attachTo: document.body,
  })
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

describe('NewNoteDialog', () => {
  beforeAll(() => setLocale('zh'))

  afterEach(() => {
    while (mounted.length) mounted.pop()?.unmount()
    document.body.innerHTML = ''
    vi.restoreAllMocks()
  })

  it('offers a title and content, and nothing that names a path or a core file', async () => {
    const wrapper = await mountDialog()

    expect(wrapper.get('[data-testid="new-note-title"]').text()).toBe('')
    expect(wrapper.find('input').attributes('type')).toBe('text')
    expect(wrapper.find('[data-testid="new-note-content"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('标题')
    expect(wrapper.text()).toContain('内容')
    // The write path is the page's rule; the dialog never asks for one.
    expect(wrapper.find('input[placeholder*="path" i], input[placeholder*="路径"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('MEMORY.md')
    expect(wrapper.text()).not.toContain('memory_summary.md')
  })

  it('submits the trimmed title and the content once', async () => {
    const wrapper = await mountDialog()

    await wrapper.get('input[type="text"]').setValue('  Deploy freeze  ')
    await wrapper.get('textarea').setValue('Freeze deploys until 1 月 5 日')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')

    expect(wrapper.emitted('submit')).toEqual([[{ title: 'Deploy freeze', content: 'Freeze deploys until 1 月 5 日' }]])
  })

  it('keeps Create off until the form has a title', async () => {
    const wrapper = await mountDialog()

    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeDefined()
    await wrapper.get('input[type="text"]').setValue('   ')
    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeDefined()
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.emitted('submit')).toBeUndefined()
  })

  it('closes without submitting, and the next open starts from an empty form', async () => {
    const wrapper = await mountDialog()

    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('draft')
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')

    expect(wrapper.emitted('submit')).toBeUndefined()
    expect(wrapper.emitted('close')).toHaveLength(1)

    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('opens on an empty form, never with the last note still in it', async () => {
    const wrapper = await mountDialog(false)

    await wrapper.setProps({ open: true })
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('')
  })

  it('keeps the note as typed after Create, so a write that fails still has its draft', async () => {
    const wrapper = await mountDialog()

    await wrapper.get('input[type="text"]').setValue('Deploy freeze')
    await wrapper.get('textarea').setValue('Freeze deploys until 1 月 5 日')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')

    expect(wrapper.emitted('submit')).toHaveLength(1)
    expect((wrapper.get('input[type="text"]').element as HTMLInputElement).value).toBe('Deploy freeze')
    expect((wrapper.get('textarea').element as HTMLTextAreaElement).value).toBe('Freeze deploys until 1 月 5 日')
  })

  it('stops a second submit and a close while the page is still writing the note', async () => {
    const wrapper = await mountDialog()
    await wrapper.get('input[type="text"]').setValue('Deploy freeze')

    await wrapper.setProps({ creating: true })

    expect(wrapper.get('[data-testid="new-note-create"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="new-note-create"]').text()).toBe('加载中…')
    await wrapper.get('[data-testid="new-note-create"]').trigger('click')
    expect(wrapper.emitted('submit')).toBeUndefined()
    // A close would drop the note the page is still writing: Cancel, the X and
    // Escape all reach close() while the write is in the air.
    await wrapper.get('[data-testid="new-note-cancel"]').trigger('click')
    await wrapper.get('.forebrain-modal-close').trigger('click')
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('shows the page error inside the dialog, and nothing while there is none', async () => {
    const wrapper = await mountDialog()
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)

    await wrapper.setProps({ error: 'memory directory is not writable' })

    expect(wrapper.get('[data-testid="new-note-error"]').text()).toBe('memory directory is not writable')

    await wrapper.setProps({ error: '' })
    expect(wrapper.find('[data-testid="new-note-error"]').exists()).toBe(false)
  })
})
