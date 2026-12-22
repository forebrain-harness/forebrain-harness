import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import ActivityFold from './ActivityFold.vue'
import { setLocale } from '@/locales'

const line = { label: 'Worked for 12s' }
const handle = '[data-testid="activity-fold-handle"]'
const root = '[data-testid="activity-fold"]'

function fold(props: Record<string, unknown> = {}) {
  return mount(ActivityFold, {
    props: { line, ...props },
    slots: { default: '<div class="inner-card">card</div>' },
  })
}

describe('ActivityFold', () => {
  it('a settled turn is folded, and its work stays mounted', () => {
    setLocale('en')
    const wrapper = fold()
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    expect(wrapper.get(handle).attributes('aria-expanded')).toBe('false')
    // Closing retracts the line; it does not throw the turn's work away.
    expect(wrapper.find('.inner-card').exists()).toBe(true)
    wrapper.unmount()
  })

  it('opens and closes on the handle, telling the reader which it is', async () => {
    setLocale('en')
    const wrapper = fold()
    await wrapper.get(handle).trigger('click')
    expect(wrapper.get(root).classes()).toContain('is-open')
    expect(wrapper.get(handle).attributes('aria-expanded')).toBe('true')
    await wrapper.get(handle).trigger('click')
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    wrapper.unmount()
  })

  it('the handle is the run’s own worked line', () => {
    setLocale('en')
    const wrapper = fold()
    const text = wrapper.get(handle).text()
    expect(text).toContain('Worked for 12s')
    // The failure is a node inside the fold, never copy on the handle
    // (owner 2026-11-28).
    expect(text).not.toContain('failed')
    expect(wrapper.get(handle).attributes('aria-label')).toBe('Worked for 12s')
    wrapper.unmount()
  })

  it('says the state when the run has no worked line yet', () => {
    setLocale('en')
    const wrapper = fold({ line: { label: '' }, state: 'running' })
    expect(wrapper.get(handle).text()).toContain('Running')
    wrapper.unmount()
  })

  it('speaks the surface’s own language', () => {
    setLocale('zh')
    const wrapper = fold({ line: { label: '已工作 12s' } })
    expect(wrapper.get(handle).text()).toContain('已工作 12s')
    wrapper.unmount()
    setLocale('en')
  })

  it('opens while the turn runs and folds it away when it finishes', async () => {
    setLocale('en')
    const wrapper = fold({ state: 'running' })
    expect(wrapper.get(root).classes()).toContain('is-open')
    await wrapper.setProps({ state: 'done' })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    wrapper.unmount()
  })

  it('leaves a fold the reader opened by hand alone when the run finishes', async () => {
    setLocale('en')
    const wrapper = fold({ state: 'running' })
    await wrapper.get(handle).trigger('click') // reader closes it
    await wrapper.get(handle).trigger('click') // and opens it by hand
    expect(wrapper.get(root).classes()).toContain('is-open')
    await wrapper.setProps({ state: 'done' })
    expect(wrapper.get(root).classes()).toContain('is-open')
    wrapper.unmount()
  })

  it('opens for a gate the reader must answer, and stays open while it waits', async () => {
    setLocale('en')
    const wrapper = fold({ state: 'done', line: { label: '' } })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    // The decision is never behind a closed fold.
    await wrapper.setProps({ state: 'awaiting' })
    expect(wrapper.get(root).classes()).toContain('is-open')
    expect(wrapper.get(handle).text()).toContain('Awaiting approval')
    // Settling after the decision folds the work away again.
    await wrapper.setProps({ state: 'done' })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    wrapper.unmount()
  })

  it('keeps the closed content inert and hidden from assistive navigation, and lifts both while open', async () => {
    setLocale('en')
    const wrapper = fold()
    expect(wrapper.get('.fold-b').attributes('inert')).toBeDefined()
    expect(wrapper.get('.fold-b').attributes('aria-hidden')).toBe('true')
    await wrapper.get(handle).trigger('click')
    expect(wrapper.get('.fold-b').attributes('inert')).toBeUndefined()
    expect(wrapper.get('.fold-b').attributes('aria-hidden')).toBeUndefined()
    wrapper.unmount()
  })

  it('opens on a failed turn as an error state, and folds away once it settles', async () => {
    setLocale('en')
    const wrapper = fold({ state: 'done', line: { label: '' } })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    await wrapper.setProps({ state: 'error' })
    expect(wrapper.get(root).classes()).toContain('is-open')
    expect(wrapper.get(handle).text()).toContain('Failed')
    await wrapper.setProps({ state: 'done' })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    wrapper.unmount()
  })

  it('opens again when a new run starts on the same turn', async () => {
    setLocale('en')
    const wrapper = fold({ state: 'done' })
    expect(wrapper.get(root).classes()).not.toContain('is-open')
    await wrapper.setProps({ state: 'running' })
    expect(wrapper.get(root).classes()).toContain('is-open')
    wrapper.unmount()
  })
})