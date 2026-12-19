import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, mount } from '@vue/test-utils'
import { ref } from 'vue'

import tip from '@/directives/tip'
import { setLocale } from '@/locales'
import { forebrainApi, type SideExchangeRecord, type SideQuestionOutcome } from '@/lib/api'
import { useSideQuestions } from '@/composables/useSideQuestions'
import BtwPanel from './BtwPanel.vue'

// The markdown renderer the answer is handed to pulls in the design system,
// which a component test has no reason to load: the panel's own contract is
// what it passes on.
vi.mock('@repo/elements/message', () => ({
  MessageResponse: {
    name: 'MessageResponse',
    props: { content: { type: String, default: '' } },
    template: '<div class="md">{{ content }}</div>',
  },
}))

// The app registers `tip` once (main.ts); mounting here does the same.
config.global.directives = { tip }

const answered = (question: string, response: string, extra: Partial<SideQuestionOutcome> = {}): SideQuestionOutcome =>
  ({ id: 'o-1', status: 'answered', question, response, kept: true, ...extra })

function mounted() {
  const store = useSideQuestions({ sessionId: ref('s-1') })
  const wrapper = mount(BtwPanel, { props: { store } })
  return { store, wrapper }
}

const kept = (n: number): SideExchangeRecord[] =>
  Array.from({ length: n }, (_, i) => ({ question: `question ${String.fromCharCode('a'.charCodeAt(0) + i)}`, answer: `answer ${String.fromCharCode('a'.charCodeAt(0) + i)}` }))

describe('BtwPanel', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))
  afterEach(() => vi.restoreAllMocks())

  it('draws nothing while it is closed', () => {
    const { wrapper } = mounted()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows the question, says it is answering, then shows the answer', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [{ question: 'why this approach?', answer: 'It reuses the **cache**.' }] })
    let release!: (out: SideQuestionOutcome) => void
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockReturnValueOnce(new Promise((resolve) => { release = resolve }))
    const { store, wrapper } = mounted()

    const asking = store.ask('why this approach?')
    await wrapper.vm.$nextTick()
    const panel = wrapper.get('[data-testid="btw-panel"]')
    expect(panel.attributes('role')).toBe('region')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw why this approach?')
    expect(wrapper.get('[data-testid="btw-pending"]').text()).toContain('Answering…')
    // Nothing to copy or clear yet: the answer has not come and nothing is kept.
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(false)

    release(answered('why this approach?', 'It reuses the **cache**.'))
    await asking
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="btw-pending"]').exists()).toBe(false)
    expect(panel.get('.md').text()).toBe('It reuses the **cache**.')
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('lists five earlier questions above the one on screen and counts the rest', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: kept(7) })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()

    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question g')
    const listed = wrapper.findAll('[data-testid="btw-earlier-list"] li').map((row) => row.text())
    expect(listed.slice(0, 5)).toEqual(['/btw question f', '/btw question e', '/btw question d', '/btw question c', '/btw question b'])
    expect(wrapper.get('[data-testid="btw-earlier-more"]').text()).toBe('(+1 earlier)')
    // One question on screen, six older ones: the way back is not offered yet.
    expect(wrapper.find('[data-testid="btw-earlier"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="btw-later"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('moves to an earlier question and back, copy puts the answer on the clipboard, clear empties the record', async () => {
    let records = kept(2)
    vi.spyOn(forebrainApi, 'sideQuestions').mockImplementation(async () => ({ exchanges: records }))
    const clear = vi.spyOn(forebrainApi, 'sideQuestionsClear').mockImplementation(async () => {
      records = []
      return { ok: true }
    })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()

    await wrapper.get('[data-testid="btw-earlier"]').trigger('click')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question a')
    expect(wrapper.get('[data-testid="btw-newer"]').text()).toBe('(+1 newer)')
    expect(wrapper.find('[data-testid="btw-later"]').exists()).toBe(true)
    await wrapper.get('[data-testid="btw-later"]').trigger('click')
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw question b')

    const writeText = vi.fn().mockResolvedValue(undefined)
    const had = Object.prototype.hasOwnProperty.call(navigator, 'clipboard')
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    try {
      await wrapper.get('[data-testid="btw-copy"]').trigger('click')
      await Promise.resolve()
    } finally {
      if (!had) delete (navigator as { clipboard?: unknown }).clipboard
    }
    expect(writeText).toHaveBeenCalledWith('answer b')
    expect(wrapper.get('[data-testid="btw-notice-line"]').text()).toBe('Copied to clipboard')

    await wrapper.get('[data-testid="btw-clear"]').trigger('click')
    await Promise.resolve()
    await wrapper.vm.$nextTick()
    expect(clear).toHaveBeenCalledWith('s-1')
    expect(wrapper.find('[data-testid="btw-question"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="btw-empty"]').text()).toBe('Side questions cleared')
    expect(wrapper.find('[data-testid="btw-clear"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('draws a sentence standing in for an answer as words, and says the usage with nothing to show', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: [] })
    vi.spyOn(forebrainApi, 'sideQuestionAsk').mockResolvedValue({ id: 'o-9', status: 'failed', question: 'read the file?', response: '(API error: provider down)', kept: false })
    const { store, wrapper } = mounted()
    await store.ask('read the file?')
    await wrapper.vm.$nextTick()
    expect(wrapper.get('[data-testid="btw-question"]').text()).toBe('/btw read the file?')
    expect(wrapper.get('[data-testid="btw-notice"]').text()).toBe('(API error: provider down)')
    expect(wrapper.find('.md').exists()).toBe(false)
    expect(wrapper.find('[data-testid="btw-copy"]').exists()).toBe(false)

    store.close()
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)

    await store.ask('')
    await wrapper.vm.$nextTick()
    // The failed question was not kept, so a bare /btw has nothing to reopen.
    expect(wrapper.get('[data-testid="btw-empty"]').text()).toBe('Usage: /btw <your question>')
    wrapper.unmount()
  })

  it('closes on its close button', async () => {
    vi.spyOn(forebrainApi, 'sideQuestions').mockResolvedValue({ exchanges: kept(1) })
    const { store, wrapper } = mounted()
    await store.ask('')
    await wrapper.vm.$nextTick()
    await wrapper.get('[data-testid="btw-close"]').trigger('click')
    expect(store.state.open).toBe(false)
    expect(wrapper.find('[data-testid="btw-panel"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
