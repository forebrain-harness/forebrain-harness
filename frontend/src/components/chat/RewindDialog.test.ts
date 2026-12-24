import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import RewindDialog from './RewindDialog.vue'
import { setLocale } from '@/locales'

setLocale('zh')

describe('RewindDialog', () => {
  it('offers the conversation alone when the project cannot rewind files', async () => {
    const wrapper = mount(RewindDialog, {
      props: {
        message: 'rewind target',
        preview: { anchorMessageId: 1, anchorText: 'x', files: [] },
        savepointSupported: false,
      },
      global: { stubs: { teleport: true } },
    })
    const modeButtons = wrapper.findAll('[data-rwmode]')
    expect(modeButtons.length).toBe(1)
    expect(modeButtons[0].attributes('data-rwmode')).toBe('chat')
    await wrapper.find('[data-testid="rewind-restore"]').trigger('click')
    expect(wrapper.emitted('restore')?.[0][0]).toEqual({ mode: 'chat', keepPaths: [] })
  })

  it('lists the gaps a file restore cannot cover, only for the file modes', async () => {
    const wrapper = mount(RewindDialog, {
      props: {
        message: 'rewind target',
        preview: {
          anchorMessageId: 1,
          anchorText: 'x',
          files: [],
          gaps: [{ path: '/repo/big.bin', reason: 'large_or_unreadable' }],
        },
      },
      global: { stubs: { teleport: true } },
    })
    const gaps = wrapper.find('[data-testid="rewind-gaps"]')
    expect(gaps.exists()).toBe(true)
    expect(gaps.text()).toContain('/repo/big.bin')
    // Switching to the conversation mode hides the gaps block with the file
    // half's own notes.
    await wrapper.find('[data-rwmode="chat"]').trigger('click')
    expect(wrapper.find('[data-testid="rewind-gaps"]').exists()).toBe(false)
  })
})
