import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import { setLocale } from '@/locales'
import ProcessExitCard from './ProcessExitCard.vue'

// The card's contract is its header, its state tag and the facts it names —
// all read off the structured fields the engine derived, never the body.
describe('ProcessExitCard', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('draws the title, the body and the exit facts in the danger state', () => {
    const wrapper = mount(ProcessExitCard, {
      props: {
        body: '`job`\nterminated by signal 9\n\nboom\n\nlog: /tmp/job.log',
        failed: true,
        exitCode: 137,
        exitSignal: 9,
      },
    })
    const card = wrapper.get('[data-testid="process-exit-card"]')
    expect(card.attributes('data-state')).toBe('danger')
    expect(card.classes()).toContain('process-exit--danger')
    expect(card.text()).toContain('Background process exited')
    expect(card.text()).toContain('Failed')
    expect(card.text()).toContain('Exit code 137')
    expect(card.text()).toContain('Signal 9')
    expect(wrapper.get('[data-testid="process-exit-body"]').text()).toContain('`job`')
    expect(wrapper.get('[data-testid="process-exit-state"]').classes()).toContain('state--danger')
    wrapper.unmount()
  })

  it('draws a clean exit in the quiet state, naming the zero code it was given', () => {
    const wrapper = mount(ProcessExitCard, {
      props: { body: '`build`\n0 — exited cleanly', failed: false, exitCode: 0, exitSignal: 0 },
    })
    const card = wrapper.get('[data-testid="process-exit-card"]')
    expect(card.attributes('data-state')).toBe('ok')
    expect(card.text()).toContain('Exited')
    expect(card.text()).not.toContain('Failed')
    expect(card.text()).toContain('Exit code 0')
    // A zero signal is no signal: it is not named.
    expect(card.text()).not.toContain('Signal')
    wrapper.unmount()
  })

  // The state and the facts read the structured fields alone: the body's own
  // words never flip the colour, and a non-zero code or a signal is danger
  // even when the failed flag is absent.
  it('never guesses the outcome from the body', () => {
    const quiet = mount(ProcessExitCard, {
      props: { body: '`build`\nterminated by signal 9 — failed tests', failed: false, exitCode: 0 },
    })
    expect(quiet.get('[data-testid="process-exit-card"]').attributes('data-state')).toBe('ok')
    quiet.unmount()

    const codeOnly = mount(ProcessExitCard, {
      props: { body: '`job`\nended', failed: false, exitCode: 3 },
    })
    expect(codeOnly.get('[data-testid="process-exit-card"]').attributes('data-state')).toBe('danger')
    expect(codeOnly.text()).toContain('Exit code 3')
    codeOnly.unmount()

    const signalOnly = mount(ProcessExitCard, {
      props: { body: '`job`\nended', failed: false, exitSignal: 15 },
    })
    expect(signalOnly.get('[data-testid="process-exit-card"]').attributes('data-state')).toBe('danger')
    expect(signalOnly.text()).toContain('Signal 15')
    signalOnly.unmount()
  })

  it('draws the header alone when the body is empty', () => {
    const wrapper = mount(ProcessExitCard, { props: { body: '' } })
    const card = wrapper.get('[data-testid="process-exit-card"]')
    expect(card.text()).toContain('Background process exited')
    expect(wrapper.find('[data-testid="process-exit-body"]').exists()).toBe(false)
    expect(wrapper.find('.panel').exists()).toBe(false)
    wrapper.unmount()
  })

  it('says the same card in the reader’s own language', () => {
    setLocale('zh')
    try {
      const wrapper = mount(ProcessExitCard, { props: { body: '`job`\nterminated by signal 9', failed: true, exitCode: 137, exitSignal: 9 } })
      expect(wrapper.text()).toContain('后台进程退出')
      expect(wrapper.text()).toContain('失败')
      expect(wrapper.text()).toContain('退出码 137')
      expect(wrapper.text()).toContain('信号 9')
      wrapper.unmount()
    } finally {
      setLocale('en')
    }
  })
})
