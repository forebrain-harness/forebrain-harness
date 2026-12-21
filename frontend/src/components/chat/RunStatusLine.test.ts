import { beforeAll, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import { setLocale } from '@/locales'
import PlanProgressSegments from './PlanProgressSegments.vue'
import RunStatusLine from './RunStatusLine.vue'

/**
 * The line above a running composer reads in the terminal's order — the state,
 * its checklist, then whatever else the run measured — and joins its segments
 * with the same grey dot the terminal uses.
 */
describe('RunStatusLine', () => {
  beforeAll(() => setLocale('en'))

  it('draws the state and the checklist in that order', () => {
    const wrapper = mount(RunStatusLine, {
      props: {
        label: 'Working (1m 12s • esc to interrupt)',
        plan: { done: 3, total: 5 },
      },
    })
    const segments = wrapper.findAll('.run-status-seg').map((seg) => seg.text())
    expect(segments[0]).toBe('Working (1m 12s • esc to interrupt)')
    expect(segments[1]).toContain('3/5')
    // No separator dot joins the segments (owner ruling): the flex gap does it.
    expect(wrapper.text()).not.toContain('·')
    expect(wrapper.attributes('role')).toBe('status')
  })

  it('draws the state alone when the run has no checklist', () => {
    const wrapper = mount(RunStatusLine, { props: { label: 'Working (3s • esc to interrupt)' } })
    expect(wrapper.text()).not.toContain('·')
    expect(wrapper.findComponent(PlanProgressSegments).exists()).toBe(false)
    expect(wrapper.get('[role="status"]').text()).toBe('Working (3s • esc to interrupt)')
  })
})
