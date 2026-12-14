import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { config, mount } from '@vue/test-utils'
import tip from '@/directives/tip'

import { forebrainApi, type SessionModelOption } from '@/lib/api'
import { setLocale } from '@/locales'
import { SurfaceNavigationKey } from '@/composables/provideSurfaceNavigation'
import ModelChip from './ModelChip.vue'

// The app registers `tip` once (main.ts); mounting here does the same, so an
// element that names itself with it resolves instead of warning.
config.global.directives = { tip }

/**
 * The model menu's modality badges (the design's `.model-menu .badge.ok`) and
 * the entry point a refusal notice uses to open the menu.
 */

beforeAll(() => {
  setLocale('zh')
})
afterAll(async () => {
  await vi.dynamicImportSettled()
  setLocale('en')
})
afterEach(() => vi.restoreAllMocks())

const options: SessionModelOption[] = [
  { id: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', label: 'DeepSeek V4 Pro', efforts: ['low', 'medium', 'high', 'xhigh'], supportsImages: false },
  { id: 'm-flash', provider: 'deepseek', model: 'deepseek-v4-flash', label: 'DeepSeek V4 Flash', efforts: [], supportsImages: true },
  {
    id: 'm-glm',
    provider: 'zhipuai',
    model: 'glm-5.3-flash',
    label: 'ZhipuAI/GLM 5.3 Flash',
    efforts: [],
    supportsImages: true,
    supportsPdf: true,
    supportsVideo: true,
    supportsAudio: false,
  },
]

function mountChip(props: Record<string, unknown> = {}) {
  return mount(ModelChip, {
    props: {
      sessionId: 's1',
      selection: { modelId: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', effort: '' },
      options,
      ...props,
    },
  })
}

describe('ModelChip', () => {
  it('marks every modality the catalog says a model takes', async () => {
    const wrapper = mountChip()
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    const flash = wrapper.find('[data-testid="model-option-deepseek-v4-flash"]')
    expect(flash.text()).toContain('图片')
    expect(flash.find('[data-testid="model-supports-images"]').exists()).toBe(true)

    // A model the catalog gives a PDF and a video says so, one pill per kind,
    // with the same wording the model page's own switches use.
    const glm = wrapper.find('[data-testid="model-option-glm-5.3-flash"]')
    expect(glm.find('[data-testid="model-supports-images"]').exists()).toBe(true)
    expect(glm.find('[data-testid="model-supports-pdf"]').text()).toBe('PDF')
    expect(glm.find('[data-testid="model-supports-video"]').text()).toBe('视频')
    expect(glm.find('[data-testid="model-supports-audio"]').exists()).toBe(false)

    const pro = wrapper.find('[data-testid="model-option-deepseek-v4-pro"]')
    expect(pro.find('[data-testid="model-supports-images"]').exists()).toBe(false)
  })

  // The vendor listing's readable name is what a person reads: the chip and
  // the menu show it in place of the wire id, while the option's test anchor
  // keeps the wire id.
  it('shows the vendor listing display name on the chip and in the menu', async () => {
    const named: SessionModelOption[] = [
      { id: 'm-qoder', provider: 'qodercn', model: 'gfmodel', modelName: 'GLM-5.3-Flash', label: 'qodercn/GLM-5.3-Flash', efforts: [] },
    ]
    const wrapper = mountChip({
      selection: { modelId: 'm-qoder', provider: 'qodercn', model: 'gfmodel', effort: '' },
      options: named,
    })
    const chip = wrapper.get('[data-testid="model-chip"]')
    expect(chip.text()).toContain('GLM-5.3-Flash')
    expect(chip.text()).not.toContain('gfmodel')

    await chip.trigger('click')
    const option = wrapper.get('[data-testid="model-option-gfmodel"]')
    expect(option.text()).toContain('GLM-5.3-Flash')
    expect(option.text()).not.toContain('gfmodel')
  })

  // One way in (owner 2026-12-01)：the menu's foot offers 「管理模型」 and
  // nothing else. Adding a model is a thing the models page does, and a second
  // entry here was an entry that could not finish what it started.
  it('offers the models page as its only way in, and goes there', async () => {
    const calls: string[] = []
    const wrapper = mount(ModelChip, {
      props: {
        sessionId: 's1',
        selection: { modelId: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', effort: '' },
        options,
      },
      global: {
        provide: {
          [SurfaceNavigationKey as symbol]: {
            openConversation: () => {},
            openSettingsPage: (tab: string) => calls.push(tab),
            supportsSettingsPage: () => true,
            openExternal: async () => ({ opened: true }),
          },
        },
      },
    })
    await wrapper.get('[data-testid="model-chip"]').trigger('click')

    expect(wrapper.find('[data-testid="model-add-custom"]').exists()).toBe(false)
    expect(wrapper.findAll('.modelmenu__foot button')).toHaveLength(1)

    await wrapper.get('[data-testid="model-manage"]').trigger('click')
    expect(calls).toEqual(['models'])
  })

  // A selection whose row the list no longer offers has no listing name to
  // read: the wire id stands in, as it always did.
  it('keeps the wire id when the selected row is not offered', () => {
    const wrapper = mountChip({
      selection: { modelId: 'gone', provider: 'qodercn', model: 'gfmodel', effort: '' },
      options: [],
    })
    expect(wrapper.get('[data-testid="model-chip"]').text()).toContain('gfmodel')
  })

  // The filter matches the display name too: a person types what they read.
  it('finds a model by its vendor display name in the filter', async () => {
    const filler: SessionModelOption[] = Array.from({ length: 7 }, (_, i) => ({
      id: `m-${i}`, provider: 'deepseek', model: `deepseek-m${i}`, label: `deepseek/deepseek-m${i}`, efforts: [],
    }))
    const named: SessionModelOption = {
      id: 'm-qoder', provider: 'qodercn', model: 'gfmodel', modelName: 'GLM-5.3-Flash', label: 'qodercn/GLM-5.3-Flash', efforts: [],
    }
    const wrapper = mountChip({ options: [...filler, named] })
    await wrapper.find('[data-testid="model-chip"]').trigger('click')
    await wrapper.find('[data-testid="model-filter"]').setValue('glm-5.3')
    const visible = wrapper.findAll('[data-testid^="model-option-"]')
    expect(visible).toHaveLength(1)
    expect(visible[0].attributes('data-testid')).toBe('model-option-gfmodel')
  })

  it('opens the menu when something else asks it to', async () => {
    const wrapper = mountChip()
    expect(wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').exists()).toBe(false)

    ;(wrapper.vm as unknown as { openMenu: () => void }).openMenu()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').exists()).toBe(true)
  })

  it('stays shut when the chip is disabled', async () => {
    const wrapper = mountChip({ disabled: true })

    ;(wrapper.vm as unknown as { openMenu: () => void }).openMenu()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').exists()).toBe(false)
  })

  // With the subagent drawer open the composer keeps every control but drops
  // the leading glyph: the name alone still says which model is in force.
  it('drops its icon when the composer is squeezed', () => {
    const full = mountChip()
    const compact = mountChip({ compact: true })
    expect(full.get('[data-testid="model-chip"]').findAll('svg')).toHaveLength(2)
    expect(compact.get('[data-testid="model-chip"]').findAll('svg')).toHaveLength(1)
    expect(compact.get('[data-testid="model-chip"]').text()).toContain('deepseek-v4-pro')
  })

  // A new chat has no session row to write: the chip works and hands the pick
  // to the page, which writes it once the first message opens the session.
  it('hands a pick on a new chat to the page instead of writing a session row', async () => {
    const save = vi.spyOn(forebrainApi, 'saveSessionModel').mockResolvedValue({ provider: '', model: '', effort: '' })
    const wrapper = mountChip({ sessionId: '' })
    expect(wrapper.find('[data-testid="model-chip"]').attributes('disabled')).toBeUndefined()

    await wrapper.find('[data-testid="model-chip"]').trigger('click')
    await wrapper.find('[data-testid="model-option-deepseek-v4-flash"]').trigger('click')

    expect(save).not.toHaveBeenCalled()
    expect(wrapper.emitted('pick')?.[0]?.[0]).toMatchObject({ provider: 'deepseek', model: 'deepseek-v4-flash' })
    expect(wrapper.emitted('saved')).toBeUndefined()
  })

  // Past eight rows the menu is no longer scannable: the page puts a filter
  // above the list (plan 266), and typing in it narrows by model, provider or
  // address.
  it('offers a filter once the list is long, and narrows on what is typed', async () => {
    const many: SessionModelOption[] = Array.from({ length: 9 }, (_, i) => ({
      id: `row-${i}`,
      provider: 'deepseek',
      providerName: '深度求索',
      model: `deepseek-v4-${i}`,
      label: `deepseek/deepseek-v4-${i}`,
      baseUrl: `https://eu-${i}.test/v1`,
      apiPath: '/chat/completions',
      efforts: [],
    }))
    const wrapper = mountChip({ options: many, selection: { modelId: 'row-0', provider: 'deepseek', model: 'deepseek-v4-0', effort: '' } })
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    const filter = wrapper.find('[data-testid="model-filter"]')
    expect(filter.exists()).toBe(true)

    await filter.setValue('eu-7')
    const options = wrapper.findAll('[role="option"]')
    expect(options).toHaveLength(1)
    expect(options[0].text()).toContain('eu-7.test')
  })

  // Two custom rows of one model against two gateways used to read as
  // 「自定义 deepseek-v4.1-flash」 twice, tellable only by the address. A custom
  // row that names the provider whose data describes it is named by that
  // provider (owner 2026-12-14); the row's own provider stays `custom`.
  it('names a custom row by the provider whose data describes it', async () => {
    const twins: SessionModelOption[] = [
      { id: 'via-step', provider: 'custom', providerName: '阶跃星辰', model: 'deepseek-v4.1-flash', modelName: 'deepseek-v4.1-flash', label: 'stepfun/deepseek-v4.1-flash', baseUrl: 'https://relay-0.test/v1', apiPath: '/chat/completions', efforts: [] },
      { id: 'via-neco', provider: 'custom', providerName: 'necoapi', model: 'deepseek-v4.1-flash', modelName: 'deepseek-v4.1-flash', label: 'necoapi/deepseek-v4.1-flash', baseUrl: 'https://relay-1.test/v1', apiPath: '/chat/completions', efforts: [] },
      { id: 'bare', provider: 'custom', providerName: '自定义', model: 'deepseek-v4.1-flash', modelName: 'deepseek-v4.1-flash', label: 'custom/deepseek-v4.1-flash', baseUrl: 'https://relay-2.test/v1', apiPath: '/chat/completions', efforts: [] },
    ]
    const wrapper = mountChip({ options: twins, selection: { modelId: 'via-step', provider: 'custom', model: 'deepseek-v4.1-flash', effort: '' } })
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    const options = wrapper.findAll('[role="option"]')
    expect(options).toHaveLength(3)
    expect(options[0].text()).toContain('阶跃星辰')
    expect(options[0].text()).not.toContain('自定义')
    expect(options[1].text()).toContain('necoapi')
    expect(options[1].text()).not.toContain('阶跃')
    expect(options[2].text()).toContain('自定义')
  })

  it('has no filter for a short list', async () => {
    const wrapper = mountChip()
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    expect(wrapper.find('[data-testid="model-filter"]').exists()).toBe(false)
  })

  // Each option is the model's whole address (plan 266): the name alone cannot
  // tell two configured rows apart.
  it('writes every option as the model’s signature', async () => {
    const twins: SessionModelOption[] = [
      { id: 'row-eu', provider: 'deepseek', providerName: '深度求索', model: 'deepseek-v4-flash', label: 'eu', baseUrl: 'https://eu.test/v1', apiPath: '/chat/completions', efforts: [] },
      { id: 'row-us', provider: 'deepseek', providerName: '深度求索', model: 'deepseek-v4-flash', label: 'us', baseUrl: 'https://us.test/v1', apiPath: '/chat/completions', efforts: [] },
    ]
    const wrapper = mountChip({ options: twins, selection: { modelId: 'row-eu', provider: 'deepseek', model: 'deepseek-v4-flash', effort: '' } })
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    const options = wrapper.findAll('[role="option"]')
    expect(options[0].text()).toContain('eu.test/v1')
    expect(options[0].find('.forebrain-path').text()).toBe('/chat/completions')
    expect(options[1].text()).toContain('us.test/v1')
  })

  // The same provider+model may be configured more than once (another base
  // url, api path or key). The row id is the identity: only the row the
  // selection names is current, and a pick sends that id — a pair alone cannot
  // tell the two apart, and the server refuses one it cannot tell apart.
  it('names the configured row, not just the pair, for twin models', async () => {
    const twins: SessionModelOption[] = [
      { id: 'row-eu', provider: 'deepseek', model: 'deepseek-v4-flash', label: 'deepseek/deepseek-v4-flash', baseUrl: 'https://eu.test/v1', apiPath: '/chat/completions', efforts: [] },
      { id: 'row-us', provider: 'deepseek', model: 'deepseek-v4-flash', label: 'deepseek/deepseek-v4-flash', baseUrl: 'https://us.test/v1', apiPath: '/chat/completions', efforts: [] },
    ]
    const save = vi.spyOn(forebrainApi, 'saveSessionModel').mockResolvedValue({ modelId: 'row-us', provider: 'deepseek', model: 'deepseek-v4-flash', effort: '' })
    const wrapper = mountChip({
      options: twins,
      selection: { modelId: 'row-us', provider: 'deepseek', model: 'deepseek-v4-flash', effort: '' },
    })
    await wrapper.find('[data-testid="model-chip"]').trigger('click')

    const options = wrapper.findAll('[role="option"]')
    expect(options).toHaveLength(2)
    expect(options[0].attributes('aria-selected')).toBe('false')
    expect(options[1].attributes('aria-selected')).toBe('true')

    await options[0].trigger('click')
    expect(save).toHaveBeenCalledTimes(1)
    expect(save.mock.calls[0][1]).toMatchObject({
      modelId: 'row-eu',
      provider: 'deepseek',
      model: 'deepseek-v4-flash',
    })
    // No effort in the request: a switch takes the row's configured one, which
    // only the server knows (plan 300).
    expect(save.mock.calls[0][1]).not.toHaveProperty('effort')
  })

  it('opens only the hovered model’s effort picker and saves both choices together', async () => {
    const save = vi.spyOn(forebrainApi, 'saveSessionModel').mockResolvedValue({
      modelId: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', effort: 'high',
    })
    const wrapper = mountChip({
      hoverEffort: true,
      selection: { modelId: 'm-flash', provider: 'deepseek', model: 'deepseek-v4-flash', effort: '' },
    })
    await wrapper.get('[data-testid="model-chip"]').trigger('click')

    await wrapper.get('[data-testid="model-option-deepseek-v4-pro"]').trigger('pointerenter')
    const picker = wrapper.get('[data-testid="model-effort-menu"]')
    expect(picker.text()).toContain('思考强度')
    // The row's levels alone, opening on the one nearest medium: no 「默认」 row.
    expect(picker.findAll('[role="option"]').map((row) => row.attributes('data-testid'))).toEqual([
      'model-effort-option-low',
      'model-effort-option-medium',
      'model-effort-option-high',
      'model-effort-option-xhigh',
    ])
    expect(picker.get('[data-testid="model-effort-option-medium"]').attributes('aria-selected')).toBe('true')

    await picker.get('[data-testid="model-effort-option-high"]').trigger('click')
    expect(save).toHaveBeenCalledWith('s1', {
      modelId: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro', effort: 'high',
    })
    expect(wrapper.find('[data-testid="model-effort-menu"]').exists()).toBe(false)
  })

  it('keeps the hover picker opt-in and skips models without reasoning levels', async () => {
    const regular = mountChip()
    await regular.get('[data-testid="model-chip"]').trigger('click')
    await regular.get('[data-testid="model-option-deepseek-v4-pro"]').trigger('pointerenter')
    expect(regular.find('[data-testid="model-effort-menu"]').exists()).toBe(false)

    const wrapper = mountChip({ hoverEffort: true })
    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-option-deepseek-v4-pro"]').trigger('pointerenter')
    expect(wrapper.find('[data-testid="model-effort-menu"]').exists()).toBe(true)
    await wrapper.get('[data-testid="model-option-deepseek-v4-flash"]').trigger('pointerenter')
    expect(wrapper.find('[data-testid="model-effort-menu"]').exists()).toBe(false)
  })

  it('hands a hovered effort pick to a new chat with its model', async () => {
    const wrapper = mountChip({ sessionId: '', hoverEffort: true })
    await wrapper.get('[data-testid="model-chip"]').trigger('click')
    await wrapper.get('[data-testid="model-option-deepseek-v4-pro"]').trigger('pointerenter')
    await wrapper.get('[data-testid="model-effort-option-xhigh"]').trigger('click')

    expect(wrapper.emitted('pick')?.[0]?.[0]).toMatchObject({ id: 'm-pro', provider: 'deepseek', model: 'deepseek-v4-pro' })
    expect(wrapper.emitted('pick')?.[0]?.[1]).toBe('xhigh')
  })

  it.each([null, undefined])('opens the model menu when efforts is %s', async (efforts) => {
    const option: SessionModelOption = {
      id: 'm-plain',
      provider: 'openai',
      model: 'gpt-plain',
      label: 'GPT Plain',
      efforts,
    }
    const wrapper = mountChip({
      hoverEffort: true,
      selection: { modelId: 'm-plain', provider: 'openai', model: 'gpt-plain', effort: '' },
      options: [option],
    })

    const chip = wrapper.get('[data-testid="model-chip"]')
    await chip.trigger('pointerdown')
    await chip.trigger('click')

    expect(chip.attributes('aria-expanded')).toBe('true')
    const row = wrapper.get('[data-testid="model-option-gpt-plain"]')
    expect(row.attributes('aria-haspopup')).toBeUndefined()
    await row.trigger('pointerenter')
    expect(wrapper.find('[data-testid="model-effort-menu"]').exists()).toBe(false)
  })
})
