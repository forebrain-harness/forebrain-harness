import { mount } from '@vue/test-utils'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import { setLocale } from '@/locales'

import ModelNameInput from './ModelNameInput.vue'

/**
 * 「模型名称」 (plan 434): the id a person types, with the provider's own live
 * list one arrow away. The component asks nothing itself — the caller fetches
 * and hands the ids in — so these hold the two promises that make the three
 * surfaces one behaviour: the arrow exists only when a list actually arrived,
 * and opening it never triggers a request.
 */

beforeAll(() => setLocale('zh'))
afterAll(() => setLocale('en'))

const IDS = ['glm-5.3', 'glm-5.3-flash']

function mountInput(props: Record<string, unknown> = {}) {
  return mount(ModelNameInput, {
    props: { modelValue: 'glm-5.3', options: IDS, selectable: true, loading: false, placeholder: '模型名称', ...props },
    attachTo: document.body,
  })
}

describe('ModelNameInput', () => {
  it('shows no arrow without a list, and keeps the field typable', async () => {
    const wrapper = mountInput({ options: [], selectable: false })
    expect(wrapper.find('[data-testid="models-model-toggle"]').exists()).toBe(false)

    // ↓ is the arrow's own key: with nothing to offer it does nothing.
    const input = wrapper.find('[data-testid="models-model-name"]')
    await input.trigger('keydown', { key: 'ArrowDown' })
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)

    // Typing still writes the value, arrow or not.
    await input.setValue('qwen4-max')
    const writes = wrapper.emitted('update:modelValue') ?? []
    expect(writes[writes.length - 1]).toEqual(['qwen4-max'])
    wrapper.unmount()
  })

  it('draws nothing for an empty list, and a spinner while a request is in flight', async () => {
    const empty = mountInput({ options: [], selectable: false })
    expect(empty.find('[role="listbox"]').exists()).toBe(false)
    empty.unmount()

    // A request in flight after the ids were cleared: the list holds the
    // spinner and nothing else.
    const loading = mountInput({ options: [], selectable: true, loading: true })
    await loading.find('[data-testid="models-model-toggle"]').trigger('click')
    const list = loading.find('[role="listbox"]')
    expect(list.exists()).toBe(true)
    expect(list.find('.mname__spin').exists()).toBe(true)
    // Nothing is said about it: the spinner is the whole of the loading state.
    expect(list.text()).toBe('')
    loading.unmount()
  })

  it('opening the arrow only toggles the list and emits nothing', async () => {
    const wrapper = mountInput()
    const toggle = wrapper.find('[data-testid="models-model-toggle"]')
    expect(toggle.attributes('aria-expanded')).toBe('false')

    await toggle.trigger('click')
    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[role="listbox"]').exists()).toBe(true)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()

    await toggle.trigger('click')
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })

  it('lists every id verbatim and marks the stored one', async () => {
    const wrapper = mountInput()
    await wrapper.find('[data-testid="models-model-toggle"]').trigger('click')

    const options = wrapper.findAll('[data-model]')
    expect(options.map((option) => option.attributes('data-model'))).toEqual(IDS)
    expect(options[0].attributes('role')).toBe('option')
    expect(options[0].text()).toBe('glm-5.3')
    expect(options[0].attributes('aria-selected')).toBe('true')
    expect(options[1].attributes('aria-selected')).toBe('false')
    // The check mark belongs to the stored value only.
    expect(options[0].find('svg').exists()).toBe(true)
    expect(options[1].find('svg').exists()).toBe(false)
    wrapper.unmount()
  })

  it('writes the picked id, closes, and closes again on Escape or a click outside', async () => {
    const wrapper = mountInput()
    const toggle = wrapper.find('[data-testid="models-model-toggle"]')

    await toggle.trigger('click')
    await wrapper.find('[data-model="glm-5.3-flash"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['glm-5.3-flash'])
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)

    // Escape closes and returns the cursor to the field.
    await toggle.trigger('click')
    await wrapper.find('[data-testid="models-model-name"]').trigger('keydown', { key: 'Escape' })
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)

    // A press anywhere else closes it too.
    await toggle.trigger('click')
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    wrapper.unmount()
  })
})