import { mount } from '@vue/test-utils'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import { setLocale } from '@/locales'

import ProtocolPicker from './ProtocolPicker.vue'

/**
 * 「接口协议」 (plan 266; combobox for a custom provider, plan 444). A built-in
 * provider's drawer field is a listbox whose trigger repeats the protocol's
 * name only; a custom provider's field is the prototype's combobox — the three
 * protocols and 「自定义协议」 as choices, a path of the reader's own typed
 * instead, a stored odd path kept visible in the input itself. The page's
 * native `<select>` has no placeholder: the draft opens on the first protocol.
 */

const PROTOCOLS = [
  { apiPath: '/chat/completions', name: 'OpenAI Chat Completions' },
  { apiPath: '/responses', name: 'OpenAI Responses' },
  { apiPath: '/v1/messages', name: 'Anthropic Messages' },
]

beforeAll(() => setLocale('zh'))
afterAll(() => setLocale('en'))

describe('ProtocolPicker', () => {
  it('shows the protocol name on the trigger and the path only in the list', async () => {
    const wrapper = mount(ProtocolPicker, { props: { modelValue: '/v1/messages', protocols: PROTOCOLS } })
    const trigger = wrapper.find('[data-testid="models-protocol-trigger"]')

    expect(trigger.text()).toContain('Anthropic Messages')
    expect(trigger.text()).not.toContain('/v1/messages')

    await trigger.trigger('click')
    const options = wrapper.findAll('[data-protocol]')
    expect(options).toHaveLength(3)
    expect(options[0].text()).toContain('Anthropic Messages')
    expect(options[0].text()).toContain('/v1/messages')
  })

  it('keeps a stored path none of the three names as its own choice', async () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/v2/chat', protocols: PROTOCOLS, storedPath: '/v2/chat' },
    })
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')

    const all = wrapper.findAll('[data-protocol]')
    const extra = all[all.length - 1]
    expect(extra?.attributes('data-protocol')).toBe('/v2/chat')
    expect(extra?.text()).toContain('当前路径')
    expect(wrapper.find('[data-testid="models-protocol-trigger"]').text()).toContain('当前路径')
  })

  it('a custom provider gets the combobox: three protocols, then 自定义协议 behind a divider', async () => {
    const builtin = mount(ProtocolPicker, { props: { modelValue: '', protocols: PROTOCOLS } })
    expect(builtin.find('[data-testid="models-protocol-input"]').exists()).toBe(false)

    const custom = mount(ProtocolPicker, { props: { modelValue: '', protocols: PROTOCOLS, allowVerbatim: true } })
    await custom.find('[data-testid="models-protocol-trigger"]').trigger('click')
    const options = custom.findAll('[role="option"]')
    // The page's own order: Chat Completions, Messages, Responses, then the
    // fourth choice.
    expect(options).toHaveLength(4)
    expect(options[0].text()).toContain('OpenAI Chat Completions')
    expect(options[1].text()).toContain('Anthropic Messages')
    expect(options[2].text()).toContain('OpenAI Responses')
    expect(options[3].text()).toContain('自定义协议')
    expect(options[3].text()).toContain('直接请求接口地址，不拼接路径')
    expect(custom.find('.proto__divider').exists()).toBe(true)
  })

  it('choosing 自定义协议 raises the verbatim flag instead of storing a path', async () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, allowVerbatim: true },
    })
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-3').trigger('click')

    expect(wrapper.emitted('update:verbatim')?.[0]).toEqual([true])
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
  })

  it('choosing a protocol stores its path and clears the flag', async () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, allowVerbatim: true, verbatim: true },
    })
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    // The list opens on where the value already is: verbatim sits on the fourth.
    expect(wrapper.find('#model-protocol-3').classes()).toContain('proto__opt--on')
    await wrapper.find('#model-protocol-1').trigger('click')

    expect(wrapper.emitted('update:verbatim')?.[0]).toEqual([false])
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['/v1/messages'])
  })

  it('typing stores the path as it is and clears verbatim', async () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, allowVerbatim: true, verbatim: true },
    })
    await wrapper.find('[data-testid="models-protocol-input"]').setValue('/v2/run')

    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['/v2/run'])
    expect(wrapper.emitted('update:verbatim')?.[0]).toEqual([false])
  })

  it('「自定义协议」 shows its name in the input, in the UI font', () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, allowVerbatim: true, verbatim: true },
    })
    const input = wrapper.find('[data-testid="models-protocol-input"]')
    expect((input.element as HTMLInputElement).value).toBe('自定义协议')
    expect(input.classes()).toContain('proto__combo-input--verbatim')
  })

  it('a stored path none of the three names stays in the input, so nothing drops it', () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/v2/chat', protocols: PROTOCOLS, storedPath: '/v2/chat', allowVerbatim: true },
    })
    expect((wrapper.find('[data-testid="models-protocol-input"]').element as HTMLInputElement).value).toBe('/v2/chat')
  })

  it('the page select has no placeholder and shows the draft on the first protocol', () => {
    const wrapper = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, page: true },
    })
    const select = wrapper.find('[data-testid="models-protocol-select"]')
    expect((select.element as HTMLSelectElement).value).toBe('/chat/completions')
    expect(select.find('option[value=""]').exists()).toBe(false)
    expect(select.findAll('option')).toHaveLength(3)
  })

  it('passes disabled through to the select and to the drawer trigger', () => {
    const page = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, page: true, disabled: true },
    })
    expect(page.get('[data-testid="models-protocol-select"]').attributes('disabled')).toBeDefined()

    const drawer = mount(ProtocolPicker, {
      props: { modelValue: '/chat/completions', protocols: PROTOCOLS, disabled: true },
    })
    expect(drawer.get('[data-testid="models-protocol-trigger"]').attributes('disabled')).toBeDefined()
  })
})
