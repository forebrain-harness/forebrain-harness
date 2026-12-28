import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { config, mount } from '@vue/test-utils'

import { setLocale } from '@/locales'
import SessionRateReadout from './SessionRateReadout.vue'

const tipSpy = vi.fn()
config.global.directives = {
  ...config.global.directives,
  tip: { mounted: tipSpy, updated: tipSpy },
}

describe('SessionRateReadout', () => {
  beforeAll(() => {
    setLocale('zh')
  })
  afterAll(() => {
    setLocale('en')
  })
  beforeEach(() => {
    tipSpy.mockClear()
  })

  it('renders only the rate value as a non-interactive span with no tooltip or hint', () => {
    const wrapper = mount(SessionRateReadout, { props: { rate: 18.4 } })
    const rate = wrapper.get('[data-testid="session-rate"]')
    expect(rate.text()).toBe('18.4 tok/s')
    expect(rate.element.tagName).toBe('SPAN')
    expect(rate.attributes('role')).toBeUndefined()
    expect(rate.attributes('tabindex')).toBeUndefined()
    expect(rate.attributes()).not.toHaveProperty('title')
    expect(rate.attributes()).not.toHaveProperty('aria-label')
    expect(tipSpy).not.toHaveBeenCalled()
    expect(wrapper.find('[role="tooltip"]').exists()).toBe(false)
    expect(rate.text()).not.toContain('·')
    expect(/[一-鿿]/.test(rate.text())).toBe(false)
  })

  it('renders nothing without a positive finite reading', () => {
    for (const rate of [null, undefined, 0, -1, NaN]) {
      const wrapper = mount(SessionRateReadout, { props: { rate } })
      expect(wrapper.find('[data-testid="session-rate"]').exists()).toBe(false)
      expect(wrapper.text()).toBe('')
    }
  })

  it('renders the same plain value in English with no tooltip', async () => {
    setLocale('en')
    try {
      const wrapper = mount(SessionRateReadout, { props: { rate: 18.4 } })
      const rate = wrapper.get('[data-testid="session-rate"]')
      expect(rate.text()).toBe('18.4 tok/s')
      expect(rate.attributes()).not.toHaveProperty('title')
      expect(rate.attributes()).not.toHaveProperty('aria-label')
      await rate.trigger('mouseenter')
      expect(tipSpy).not.toHaveBeenCalled()
      expect(wrapper.find('[role="tooltip"]').exists()).toBe(false)
    } finally {
      setLocale('zh')
    }
  })
})
