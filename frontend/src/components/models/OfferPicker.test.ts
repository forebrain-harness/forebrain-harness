import { mount } from '@vue/test-utils'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import type { SubscriptionOffer } from '@/lib/api'
import { setLocale } from '@/locales'

import OfferPicker from './OfferPicker.vue'
// The component's own stylesheet, read as text: jsdom does not lay out, so the
// rule that lets a narrow pane wrap the facts is what a test can read.
import pickerSource from './OfferPicker.vue?raw'

/**
 * The models a finished sign-in unlocked (plan 266): each row is the model's
 * signature, and its title is the vendor's own name for the model — the wire id
 * a row is written with is not a name a person reads. A listing that names none
 * leaves the id as the only thing there is to show.
 */

beforeAll(() => setLocale('zh'))
afterAll(() => setLocale('en'))

function offer(overrides: Partial<SubscriptionOffer> = {}): SubscriptionOffer {
  return {
    plan: 'coding-plan',
    planName: 'Coding Plan',
    provider: 'qodercn',
    model: 'qmodel_38max',
    baseUrl: 'https://gateway.qoder.com.cn',
    apiPath: '/algo/api/v2/service/pro/sse/agent_chat_generation',
    endpoint: 'gateway.qoder.com.cn',
    contextWindow: 1_000_000,
    modalities: [{ kind: 'image', supported: true }],
    default: true,
    held: false,
    fromStaticList: false,
    needsKey: false,
    ...overrides,
  }
}

function mountPicker(offers: SubscriptionOffer[]) {
  return mount(OfferPicker, { props: { offers, chosen: [0] } })
}

describe('OfferPicker', () => {
  it('titles a model with the name its listing gave it', () => {
    const wrapper = mountPicker([offer({ name: 'Qwen3.8-Max' })])
    const row = wrapper.get('[data-offer="0"]').element.closest('.orow') as HTMLElement

    expect(row.querySelector('.modelsig__model')?.textContent).toBe('Qwen3.8-Max')
    expect(row.textContent).not.toContain('qmodel_38max')
    // What the vendor says about it is still there, next to the name.
    expect(row.textContent).toContain('1M')
  })

  it('shows the wire id only when the listing named the model nothing', () => {
    const wrapper = mountPicker([offer()])
    expect(wrapper.get('.modelsig__model').text()).toBe('qmodel_38max')
  })

  it('names both rows of one batch the same way', () => {
    const wrapper = mountPicker([offer({ name: 'Qwen3.8-Max' }), offer({ model: 'dmodel', name: 'DeepSeek-V4-Pro' })])
    const names = wrapper.findAll('.modelsig__model').map((node) => node.text())
    expect(names).toEqual(['Qwen3.8-Max', 'DeepSeek-V4-Pro'])
  })

  // The facts a listing declared: the window, the output budget, the thinking
  // levels and the input kinds. A capability the listing stated as false is not
  // one of them, and the picker is not a feature matrix.
  it('shows the facts every row declared', () => {
    const wrapper = mountPicker([
      offer({
        model: 'GLM-5.4',
        name: 'GLM-5.4',
        contextWindow: 500000,
        maxOutputTokens: 128000,
        efforts: ['low', 'high', 'max'],
        defaultEffort: 'max',
        modalities: [
          { kind: 'image', supported: true },
          { kind: 'pdf', supported: true },
          { kind: 'video', supported: true },
          { kind: 'audio', supported: false },
        ],
        supportsToolCall: true,
        supportsNativeWebSearch: true,
        supportsMidConversationSystem: true,
        supportsJsonSchemaOutput: false,
      }),
      offer({
        model: 'GLM-5.3',
        name: 'GLM-5.3',
        contextWindow: 500000,
        maxOutputTokens: 128000,
        efforts: ['low', 'high', 'max'],
        defaultEffort: 'max',
        modalities: [{ kind: 'image', supported: true }],
      }),
      offer({
        model: 'GLM-5.3-Flash',
        name: 'GLM-5.3-Flash',
        contextWindow: 1_000_000,
        maxOutputTokens: 128000,
        efforts: ['low', 'high', 'max'],
        defaultEffort: 'max',
        modalities: [
          { kind: 'image', supported: true },
          { kind: 'pdf', supported: true },
          { kind: 'video', supported: true },
          { kind: 'audio', supported: false },
        ],
      }),
    ])

    expect(wrapper.findAll('.orow small').map((node) => node.text())).toEqual([
      '500K out 128K low/high/max 图片 PDF 视频',
      '500K out 128K low/high/max 图片',
      '1M out 128K low/high/max 图片 PDF 视频',
    ])
  })

  // A listing that declares nothing new adds nothing to the row.
  it('leaves the facts of a sparse listing empty', () => {
    const wrapper = mountPicker([
      offer({
        model: 'old-model',
        name: 'old-model',
        contextWindow: undefined,
        maxOutputTokens: undefined,
        efforts: undefined,
        modalities: undefined,
      }),
    ])

    expect(wrapper.get('.orow small').text()).toBe('')
  })

  // The facts are a line of labels, and a narrow pane must wrap them rather
  // than push the row's controls off the edge. jsdom does not lay out, so the
  // rule the sheet hangs on the facts line is what this test reads.
  it('lets the facts wrap in a narrow pane', () => {
    const rule = pickerSource.match(/\.orow small \{([^}]*)\}/)?.[1] ?? ''
    expect(rule).toContain('overflow-wrap: anywhere')
    expect(rule).toContain('min-width: 0')
    expect(rule).not.toContain('nowrap')
  })
})
