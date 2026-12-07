import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'

import tip from '@/directives/tip'
import forebrainApi, { GatewayHttpError, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import ModelCapsFields from './ModelCapsFields.vue'
import ModelFormDrawer from './ModelFormDrawer.vue'

/**
 * The add/edit drawer (plan 266). These hold the promises the form makes about
 * the two things a wrong guess would break: the stored API key (sent back only
 * when the person changed it) and the four identity fields (a duplicate names
 * the row that has them, and the drawer offers to open it).
 *
 * The capability lookup and the provider registry are asked over the network, so
 * every case stubs them; the editor is CodeMirror, which cannot lay out in jsdom
 * and is stubbed the way the old page's test did.
 */

vi.mock('@/components/models/ParamsJsonField.vue', () => ({
  default: {
    name: 'ParamsJsonField',
    props: ['modelValue'],
    template: '<textarea class="params-stub" :value="modelValue" />',
  },
}))

// jsdom has no layout, so `Element.prototype.scrollIntoView` does not exist;
// reka's listbox (the provider and model menus) calls it when the highlighted
// item changes, and the missing method surfaces as an unhandled rejection that
// fails the suite's exit code. A browser has it, so the shim is the environment's
// gap and not the component's behaviour.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}

beforeAll(() => setLocale('zh'))
afterEach(() => vi.restoreAllMocks())

const PROVIDERS = [
  {
    id: 'deepseek',
    name: '深度求索',
    loginBacked: false,
    endpoints: [{ name: '标准', baseUrl: 'https://api.deepseek.com', apiPath: '/chat/completions' }],
  },
  {
    // A second built-in provider with two protocols, for the cases that switch
    // providers after the key (plan 434).
    id: 'zhipuai',
    name: '智谱',
    loginBacked: false,
    endpoints: [
      { name: '标准', baseUrl: 'https://open.bigmodel.cn/api/paas/v4', apiPath: '/chat/completions' },
      { name: 'Coding Plan', baseUrl: 'https://open.bigmodel.cn/api/anthropic', apiPath: '/v1/messages' },
    ],
  },
  { id: 'custom', name: '自定义', loginBacked: false, endpoints: [] },
]

const PROTOCOLS = [
  { apiPath: '/chat/completions', name: 'OpenAI Chat Completions' },
  { apiPath: '/responses', name: 'OpenAI Responses' },
  { apiPath: '/v1/messages', name: 'Anthropic Messages' },
]

function row(overrides: Partial<LlmModelRow> = {}): LlmModelRow {
  return {
    id: 'row-1',
    provider: 'deepseek',
    providerName: '深度求索',
    custom: false,
    model: 'deepseek-v4-pro',
    baseUrl: 'https://api.deepseek.com',
    apiPath: '/chat/completions',
    urlVerbatim: false,
    subagentAllowed: false,
    protocol: 'chat_completions',
    endpoint: 'https://api.deepseek.com/chat/completions',
    apiKeySet: true,
    apiKeyLast4: '9876',
    apiKey: 'sk-stored-key-9876',
    loginBacked: false,
    caps: {},
    effortsKnown: false,
    catalogCaps: {},
    isDefault: false,
    createdAt: 0,
    ...overrides,
  }
}

function mountDrawer(props: Record<string, unknown> = {}): VueWrapper {
  return mount(ModelFormDrawer, {
    props: { open: true, mode: 'edit', row: row(), providers: PROVIDERS, protocols: PROTOCOLS, customId: 'custom', ...props },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

/**
 * The capability lookup is debounced 400ms and the form does not save before it
 * answers (owner 2026-12-03: a new row always stores a thinking level, and the
 * answer decides whether it has one at all), so a case that saves waits it out.
 */
async function settleCaps(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 450))
  await flushPromises()
}

describe('ModelFormDrawer', () => {
  beforeAll(() => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
  })

  it('titles itself by what opened it', async () => {
    const editing = mountDrawer()
    await flushPromises()
    expect(editing.find('.forebrain-drawer-head b').text()).toBe('编辑模型')
    editing.unmount()

    const adding = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    expect(adding.find('.forebrain-drawer-head b').text()).toBe('添加模型')
  })

  it('an edit whose key nobody touched sends no api_key at all', async () => {
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer()
    await flushPromises()

    // The box carries the stored key — the eye can really show it — and saving
    // without typing sends the identity and the capabilities, never the key.
    const key = wrapper.find('[data-testid="models-api-key"]')
    expect((key.element as HTMLInputElement).value).toBe('sk-stored-key-9876')
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(update).toHaveBeenCalledTimes(1)
    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect(body).not.toHaveProperty('apiKey')
    expect(body).toMatchObject({ provider: 'deepseek', model: 'deepseek-v4-pro', apiPath: '/chat/completions' })
  })

  it('a typed key replaces the stored one', async () => {
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer()
    await flushPromises()

    await wrapper.find('[data-testid="models-api-key"]').setValue('sk-typed-1111')
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect((update.mock.calls[0][1] as Record<string, unknown>).apiKey).toBe('sk-typed-1111')
  })

  it('reveals a stored key through the eye, and hides it again', async () => {
    const wrapper = mountDrawer()
    await flushPromises()

    const key = () => wrapper.find('[data-testid="models-api-key"]').element as HTMLInputElement
    expect(key().type).toBe('password')

    await wrapper.find('[data-reveal]').trigger('click')
    expect(key().type).toBe('text')
    expect(key().value).toBe('sk-stored-key-9876')
  })

  it('a refused create names the row that already has the four fields', async () => {
    const conflict = new GatewayHttpError(
      409,
      JSON.stringify({ error: '已经有一条相同的配置', existing_id: 'row-existing' }),
    )
    vi.spyOn(forebrainApi, 'createLlmModel').mockRejectedValue(conflict)
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()

    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="deepseek"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-api-key"]').setValue('sk-e2e-new')
    await wrapper.find('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="models-duplicate"]').exists()).toBe(true)
    // 「去编辑那一条」 carries the id the refusal named, not the form's own values.
    await wrapper.find('[data-testid="models-goto-duplicate"]').trigger('click')
    expect(wrapper.emitted('duplicate')?.[0]).toEqual(['row-existing'])
  })

  it('cannot save a custom model that names no protocol', async () => {
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()

    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="custom"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('qwen3-coder')

    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-2').trigger('click')
    // The protocol is what the lookup was waiting for: the row saves once its
    // answer is in, not before.
    await settleCaps()
    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeUndefined()
  })

  it('a custom row cannot save a protocol path that does not start with /', async () => {
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="custom"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('qwen3-coder')

    // A path typed without its leading slash is not a path: save stays held.
    await wrapper.find('[data-testid="models-protocol-input"]').setValue('chat/completions')
    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeDefined()

    await wrapper.find('[data-testid="models-protocol-input"]').setValue('/v1/run')
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const body = (create.mock.calls[0]?.[0] ?? {}) as Record<string, unknown>
    expect(body.apiPath).toBe('/v1/run')
    expect(body.urlVerbatim).toBe(false)
  })

  it('a registered line locks the drawer protocol; a hand-typed address releases it', async () => {
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="deepseek"]').trigger('click')
    await flushPromises()

    // The registry's only line is a registered address: it names the protocol
    // and greys the control, exactly as the page does.
    const trigger = wrapper.find('[data-testid="models-protocol-trigger"]')
    expect(trigger.attributes('disabled')).toBeDefined()
    expect((wrapper.find('.proto__name').element as HTMLElement).textContent).toContain('OpenAI Chat Completions')

    // An address nobody registered hands the choice back.
    await wrapper.find('[data-testid="models-base-url"]').setValue('https://api.example.com/v1')
    await flushPromises()
    expect(wrapper.find('[data-testid="models-protocol-trigger"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('a miss on the Messages line is offered only what that client sends', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      sendableEfforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
    })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="custom"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('vendor-model')
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-1').trigger('click')
    await settleCaps()

    const levels = wrapper.findAll('[data-effort]').map((box) => box.attributes('data-effort'))
    expect(levels).toEqual(['none', 'low', 'medium', 'high', 'xhigh', 'max'])
    wrapper.unmount()
  })

  it('changing the protocol asks again, and a tick the new protocol cannot send goes with it', async () => {
    const caps = vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockImplementation(async (query) =>
      (query as { apiPath?: string }).apiPath === '/v1/messages'
        ? { effortsKnown: false, sendableEfforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'] }
        : { effortsKnown: false, sendableEfforts: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] },
    )
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="custom"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('vendor-model')
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-0').trigger('click')
    await settleCaps()

    await wrapper.find('[data-effort="minimal"]').trigger('click')
    await wrapper.find('[data-effort="low"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['minimal', 'low'])

    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-1').trigger('click')
    await settleCaps()

    expect(caps.mock.calls.some((call) => (call[0] as { apiPath?: string }).apiPath === '/v1/messages')).toBe(true)
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['low'])
    expect(wrapper.findComponent(ModelCapsFields).props('draftEfforts')).toEqual(['low'])
    expect(wrapper.find('[data-effort="minimal"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('a protocol that carries no effort parameter offers nothing to tick', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false, sendableEfforts: null })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="custom"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('vendor-model')
    await wrapper.find('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.find('#model-protocol-0').trigger('click')
    await settleCaps()

    expect(wrapper.findAll('[data-effort]').length).toBe(0)
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual([])
    wrapper.unmount()
  })

  it('a catalog model with a toggle leads its levels with 关闭', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      catalogId: 'zhipuai/glm-5.2',
      efforts: ['none', 'high', 'max'],
      reasoningOff: true,
    })
    const wrapper = mountDrawer()
    await flushPromises()
    await settleCaps()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['none', 'high', 'max'])
    wrapper.unmount()
  })

  it('a subscription row offers only its capabilities for editing', async () => {
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({
        source: 'volcengine',
        sourceName: '火山方舟',
        sourcePlan: 'Coding Plan 个人版',
        sourceState: 'usable',
        model: 'doubao-seed-2.1-pro',
        baseUrl: 'https://ark.cn-beijing.volces.com/api/coding',
        apiPath: '/v1/messages',
      }),
    })
    await flushPromises()

    // The identity is the sign-in's: no provider picker, no address field, and
    // the source card says where the row came from.
    expect(wrapper.find('[data-testid="models-source-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="models-provider-trigger"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Coding Plan 个人版')

    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    const body = update.mock.calls[0][1] as Record<string, unknown>
    // The authorization switch is a permission, not the row's identity, so it
    // travels with the advanced settings the sign-in row does allow (plan 283).
    expect(Object.keys(body).sort()).toEqual(['caps', 'params', 'subagentAllowed'])
    expect(body.subagentAllowed).toBe(false)
  })
})

// The subagent authorization (plan 283) is the drawer's own switch under the
// model name: it opens on the row's stored answer, a new row opens closed, and
// the answer travels with the save — also for a row a sign-in wrote.
describe('ModelFormDrawer catalog provider', () => {
  beforeAll(() => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
  })

  it('offers the provider field only for a custom model', async () => {
    const builtIn = mountDrawer()
    await flushPromises()
    expect(builtIn.find('[data-testid="models-catalog-provider"]').exists()).toBe(false)
    builtIn.unmount()

    const custom = mountDrawer({
      mode: 'add',
      row: null,
      presetProvider: 'custom',
    })
    await flushPromises()
    expect(custom.find('[data-testid="models-catalog-provider"]').exists()).toBe(true)
    expect(custom.text()).toContain('数据服务商（可选）')
  })

  it('fills the stored provider and sends it back with the row', async () => {
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({
        provider: 'custom',
        custom: true,
        model: 'qwen4-max-preview',
        catalogProvider: 'alibaba',
        catalogId: 'alibaba/qwen4-max-preview',
        catalogCaps: { contextWindow: 1000000 },
      }),
    })
    await flushPromises()

    const field = wrapper.find('[data-testid="models-catalog-provider"]')
    expect((field.element as HTMLInputElement).value).toBe('alibaba')
    // The matched entry and its window, in the terminal's compact spelling.
    const matched = wrapper.find('[data-testid="models-catalog-matched"]')
    expect(matched.exists()).toBe(true)
    expect(matched.text()).toBe('官方数据：alibaba/qwen4-max-preview 1M 窗口')
    expect(wrapper.find('[data-testid="models-catalog-missing"]').exists()).toBe(false)

    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(update).toHaveBeenCalledTimes(1)
    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect(body.catalogProvider).toBe('alibaba')
  })

  it('says so when nothing describes the model name', async () => {
    const wrapper = mountDrawer({
      row: row({ provider: 'custom', custom: true, model: 'nothing-at-all', catalogProvider: '', catalogId: '' }),
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="models-catalog-matched"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="models-catalog-missing"]').text()).toContain('官方数据里没有这个模型')
  })
})

describe('ModelFormDrawer subagent authorization', () => {
  it('opens on the stored answer and saves the change', async () => {
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row({ subagentAllowed: true }))
    const wrapper = mountDrawer({ row: row({ subagentAllowed: true }) })
    await flushPromises()

    expect(wrapper.find('[data-testid="models-subagent-allowed"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('主代理可用它派子代理')
    // The field's own explanatory sentence is gone (owner 2026-12-02: no hints
    // anywhere in this form): the switch and its label are the whole control.
    expect(wrapper.text()).not.toContain('关闭时，只有你亲自选择才会用它')

    await settleCaps()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect(body.subagentAllowed).toBe(true)
  })

  it('starts a new row closed', async () => {
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({ mode: 'create' })
    await flushPromises()

    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-provider="deepseek"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await settleCaps()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    const body = (create.mock.calls[0]?.[0] ?? {}) as Record<string, unknown>
    expect(body.subagentAllowed).toBe(false)
  })
})

// The default thinking level (plan 444): the dropdown offers what the catalog
// lists — 「关闭」 among them only where the catalog names it as a level — and
// a model the catalog does not know offers the levels ticked by hand, 「关闭」
// among them once it is ticked, stored as the off switch. It is a required
// field (owner 2026-12-03): there is no 「默认」 entry, a stored value the list
// no longer holds is replaced by the level nearest `medium`, and a model with
// no level at all shows no field and keeps no level.
describe('ModelFormDrawer default effort', () => {
  it('offers 关闭 only where the catalog lists it as a level', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['none', 'low', 'medium'],
      catalogId: 'deepseek/deepseek-v4-pro',
    })
    const wrapper = mountDrawer({
      row: row({ effortsKnown: true, catalogCaps: { efforts: ['none', 'low', 'medium'] } }),
    })
    await flushPromises()

    const fields = wrapper.findComponent(ModelCapsFields)
    expect(fields.props('options')).toEqual(['none', 'low', 'medium'])
    wrapper.unmount()

    // The off switch alone no longer puts 关闭 in the list: the catalog has to
    // name it as a level.
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium'],
      reasoningOff: true,
      catalogId: 'deepseek/deepseek-v4-pro',
    })
    const off = mountDrawer({
      row: row({ caps: { reasoningOff: true }, effortsKnown: true, catalogCaps: { efforts: ['low', 'medium'], reasoningOff: true } }),
    })
    await flushPromises()
    expect(off.findComponent(ModelCapsFields).props('options')).toEqual(['low', 'medium'])
    off.unmount()
  })

  it('leaves it out where the model cannot turn thinking off', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'high'],
      catalogId: 'deepseek/deepseek-v4-pro',
    })
    const wrapper = mountDrawer({
      row: row({ effortsKnown: true, catalogCaps: { efforts: ['low', 'high'] } }),
    })
    await flushPromises()

    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['low', 'high'])
    wrapper.unmount()
  })

  it('un-ticking 关闭 drops it from the options and saves no off switch', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({ caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' } }),
    })
    await flushPromises()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['none', 'low', 'high'])

    // The person says the model cannot turn thinking off after all: the ticked
    // 关闭 leaves the boxes, and the stored 关闭 is no longer a value the list
    // offers. The field is required, so it opens on the level nearest medium
    // instead of on nothing.
    await wrapper.find('[data-effort="none"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['low', 'high'])

    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect((body.caps as Record<string, unknown>).defaultEffort).toBe('high')
    expect((body.caps as Record<string, unknown>).reasoningOff).toBeUndefined()
    wrapper.unmount()
  })

  it('turning thinking off hides the level boxes and the dropdown', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const wrapper = mountDrawer({ row: row({ caps: { efforts: ['low', 'high'], defaultEffort: 'high' } }) })
    await flushPromises()
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(true)
    expect(wrapper.find('[data-effort]').exists()).toBe(true)

    await wrapper.find('[data-switch="reasoning"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(false)
    expect(wrapper.find('[data-effort]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('a model the catalog does not know saves the ticked levels, 关闭 as the off switch', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({ row: row({ caps: { efforts: ['low'], reasoningOff: true } }) })
    await flushPromises()
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    const caps = (update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps
    expect(caps.reasoningOff).toBe(true)
    expect(caps.efforts).toEqual(['low'])
    wrapper.unmount()
  })

  it('editing a stored row keeps 关闭 ticked, offers it first, and saves it back', async () => {
    // The gateway's real answer for a stored row: the row's own declaration,
    // never a level named none (plan 446 R3 — 关闭 is the off switch).
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false, efforts: ['low', 'high'] })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({ caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' }, catalogCaps: { efforts: ['low', 'high'] } }),
    })
    await flushPromises()
    expect((wrapper.find('[data-effort="none"]').element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['none', 'low', 'high'])
    expect(wrapper.findComponent(ModelCapsFields).props('draftEfforts')).toEqual(['none', 'low', 'high'])

    await settleCaps()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['none', 'low', 'high'])

    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect((update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps).toEqual({
      efforts: ['low', 'high'],
      reasoningOff: true,
      defaultEffort: 'none',
    })
    wrapper.unmount()
  })

  it('ticking a box on a stored row adds the level to the dropdown', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false, efforts: ['low', 'high'] })
    const wrapper = mountDrawer({
      row: row({ caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' }, catalogCaps: { efforts: ['low', 'high'] } }),
    })
    await flushPromises()

    await wrapper.find('[data-effort="medium"]').trigger('click')
    await flushPromises()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['none', 'low', 'medium', 'high'])
    wrapper.unmount()
  })

  it('a row the catalog knows saves neither efforts nor reasoning_off', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium'],
      catalogId: 'deepseek/deepseek-v4-pro',
    })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({
        effortsKnown: true,
        caps: { efforts: ['low'], reasoningOff: true, defaultEffort: 'low' },
        catalogCaps: { efforts: ['low', 'medium'] },
      }),
    })
    await flushPromises()
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    // The update replaces the stored caps whole, so the overrides go when the
    // body leaves them out: the row is back on the catalog's own answer.
    const caps = (update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps
    expect(caps).not.toHaveProperty('efforts')
    expect(caps).not.toHaveProperty('reasoningOff')
    wrapper.unmount()
  })

  it('a protocol switch that makes the stored default illegal preselects the nearest-to-medium level', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockImplementation(async () => ({
      effortsKnown: true,
      // The Messages answer: an answer that names neither none nor the stored
      // default, so the dropdown's list narrows and the stored default has no
      // home.
      efforts: ['low', 'medium'],
      catalogId: 'deepseek/deepseek-v4-pro',
    }))
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({ caps: { defaultEffort: 'none' }, catalogCaps: { efforts: ['none', 'low', 'medium'], reasoningOff: true } }),
    })
    // The capability lookup is debounced, so the answer for this endpoint is
    // what the dropdown ends up holding.
    await settleCaps()
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['low', 'medium'])
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect((body.caps as Record<string, unknown>).defaultEffort).toBe('medium')
    wrapper.unmount()
  })

  it('saves a chosen 关闭 as default_effort none where the catalog lists it', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['none', 'low', 'medium'],
      catalogId: 'deepseek/deepseek-v4-pro',
    })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({ effortsKnown: true, catalogCaps: { efforts: ['none', 'low', 'medium'] } }),
    })
    await flushPromises()
    await settleCaps()

    wrapper.findComponent(ModelCapsFields).vm.$emit('update:defaultEffort', 'none')
    await flushPromises()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    const body = update.mock.calls[0][1] as Record<string, unknown>
    expect((body.caps as Record<string, unknown>).defaultEffort).toBe('none')
    wrapper.unmount()
  })

  it('saving with no stored level preselects the nearest-to-medium level and sends it', async () => {
    /** A new row saved without anyone touching the level: the levels the catalog
     *  lists decide the one the form opens on, and the whole caps block travels
     *  (the gateway replaces it, plan 311 §2.2). */
    async function savedCaps(efforts: string[]): Promise<Record<string, unknown>> {
      vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
        effortsKnown: true,
        efforts,
        catalogId: 'deepseek/glm-5.3',
      })
      const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue(row())
      const wrapper = mountDrawer({ mode: 'add', row: null })
      await flushPromises()
      await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
      await flushPromises()
      await wrapper.find('[data-provider="deepseek"]').trigger('click')
      await flushPromises()
      await wrapper.find('[data-testid="models-model-name"]').setValue('glm-5.3')
      await settleCaps()

      await wrapper.find('[data-testid="models-save"]').trigger('click')
      await flushPromises()
      // One spy serves both cases, so the body is the last call's.
      const body = (create.mock.lastCall?.[0] ?? {}) as Record<string, unknown>
      wrapper.unmount()
      return body as Record<string, unknown>
    }

    const noMedium = await savedCaps(['low', 'high'])
    expect(noMedium).toHaveProperty('caps')
    expect((noMedium.caps as Record<string, unknown>).defaultEffort).toBe('high')

    const withMedium = await savedCaps(['none', 'low', 'medium'])
    expect((withMedium.caps as Record<string, unknown>).defaultEffort).toBe('medium')
  })

  it('hides the level field for a model with no levels, and keeps no level for it', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: true, efforts: [] })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({ effortsKnown: true, caps: { defaultEffort: 'low' }, catalogCaps: { efforts: ['low', 'medium'] } }),
    })
    // The row's own data lists levels, so the field is there before the answer.
    await flushPromises()
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(true)

    // This endpoint's answer lists none: no field, and the stored level goes with
    // it rather than being saved for a model that cannot take one.
    await settleCaps()
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(false)
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const body = update.mock.calls[0][1] as { caps: Record<string, unknown> }
    expect(body.caps).not.toHaveProperty('defaultEffort')
    wrapper.unmount()
  })

  it('shows no level row before there is anything to look up', async () => {
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()

    // No provider and no name: nothing is being asked, so the row is neither a
    // dropdown nor a placeholder, and Save is off for the empty fields.
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('查询中')
    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('holds Save until the catalog settles, and lets go when the lookup fails', async () => {
    let refuse: (cause: Error) => void = () => {}
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockImplementation(
      () => new Promise((_resolve, reject) => {
        refuse = reject
      }),
    )
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await flushPromises()
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-provider="deepseek"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="models-model-name"]').setValue('glm-5.3')
    await flushPromises()

    // The lookup is on — its debounce included — so the row says so and nothing
    // is saved: a new row always stores a level, and this answer says which.
    expect(wrapper.text()).toContain('查询中')
    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeDefined()

    await new Promise((resolve) => setTimeout(resolve, 400))
    await flushPromises()
    expect(wrapper.text()).toContain('查询中')

    // A lookup that fails is an answer too: the boxes stand in for it.
    refuse(new Error('the catalog is unreachable'))
    await flushPromises()
    expect(wrapper.text()).not.toContain('查询中')
    expect(wrapper.find('[data-effort="low"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="models-save"]').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it("a stored row's dropdown follows its boxes, as a new row's does", async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      // The gateway answered from the row's own declaration, already trimmed to
      // what the protocol can send.
      efforts: ['minimal', 'low'],
    })
    const wrapper = mountDrawer({
      row: row({
        provider: 'custom',
        custom: true,
        apiPath: '/chat/completions',
        caps: { efforts: ['minimal', 'low'] },
        effortsKnown: false,
        catalogCaps: { efforts: ['minimal', 'low'] },
      }),
    })
    await flushPromises()

    const fields = wrapper.findComponent(ModelCapsFields)
    expect(fields.props('options')).toEqual(['minimal', 'low'])
    // The checkboxes still replay the row's own declaration.
    expect(fields.props('draftEfforts')).toEqual(['minimal', 'low'])
    wrapper.unmount()
  })
})

// A catalog hit is a model the catalog knows — its answer matched an entry, or
// the opened row carries the id it matched when saved. A hit's levels are the
// catalog's business: the dropdown offers the catalog's own list (a hit that
// names no levels names none, and then the whole level group is hidden),
// whatever the row stored, and nothing about levels travels with the save
// (plan 444 R2). Only a model the catalog does not know offers the ticked
// boxes.
describe('ModelFormDrawer catalog hits', () => {
  it('a hit the catalog answers with no levels shows no level fields', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      catalogId: 'openai/gpt-4o',
    })
    const wrapper = mountDrawer({
      row: row({ provider: 'custom', custom: true, model: 'gpt-4o', catalogId: 'openai/gpt-4o' }),
    })
    await flushPromises()
    await settleCaps()

    expect(wrapper.find('[data-effort]').exists()).toBe(false)
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('查询中')
    wrapper.unmount()
  })

  it('a legacy row on such a hit saves neither levels nor a default', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      catalogId: 'openai/gpt-4o',
    })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({
        provider: 'custom',
        custom: true,
        model: 'gpt-4o',
        catalogId: 'openai/gpt-4o',
        caps: { efforts: ['low', 'high'], defaultEffort: 'high' },
      }),
    })
    await flushPromises()
    await settleCaps()
    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    // The update replaces the stored caps whole, so leaving the stored level
    // overrides out is what takes the row back to the catalog.
    const caps = (update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps
    expect(caps).not.toHaveProperty('efforts')
    expect(caps).not.toHaveProperty('reasoningOff')
    expect(caps).not.toHaveProperty('defaultEffort')
    wrapper.unmount()
  })

  it('a hit with levels keeps the catalog list and the stored default', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium', 'high'],
      catalogId: 'zhipuai/glm-5',
    })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue(row())
    const wrapper = mountDrawer({
      row: row({
        provider: 'custom',
        custom: true,
        model: 'glm-5',
        catalogId: 'zhipuai/glm-5',
        // The row stores the catalog answer it was saved against, efforts
        // included — that is what keeps the stored default standing through
        // the window before the lookup answers.
        catalogCaps: { efforts: ['low', 'medium', 'high'] },
        caps: { defaultEffort: 'high' },
      }),
    })
    await flushPromises()
    await settleCaps()

    // The catalog knows this model and lists its levels: the dropdown carries
    // them, and the stored default stays — a hit is not a wipe.
    expect(wrapper.findComponent(ModelCapsFields).props('options')).toEqual(['low', 'medium', 'high'])
    expect(wrapper.find('[data-field="defaultEffort"]').exists()).toBe(true)
    expect(wrapper.find('[data-effort]').exists()).toBe(false)

    await wrapper.find('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const caps = (update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps
    expect(caps.defaultEffort).toBe('high')
    expect(caps).not.toHaveProperty('efforts')
    expect(caps).not.toHaveProperty('reasoningOff')
    wrapper.unmount()
  })
})

// The source card names who the row's sign-in is signed in as, and its
// sign-out is a confirmation that hands the removal to the page that owns the
// rows — the drawer stays open on whatever the fresh row says.
describe('ModelFormDrawer account and sign-out', () => {
  it('names the account under the source card head', async () => {
    const wrapper = mountDrawer({
      row: row({
        source: 'chatgpt',
        sourceName: 'ChatGPT',
        sourceState: 'usable',
        sourceAccount: { name: 'dev@example.test', detail: 'plus' },
        sourceCanLogout: true,
        loginBacked: true,
        apiKeySet: false,
        baseUrl: 'https://chatgpt.com/backend-api/codex',
        apiPath: '/responses',
      }),
    })
    await flushPromises()

    // The account line is the name with the plan in parentheses: no 「当前账号」
    // label and no dot separator (owner 2026-12-01).
    const account = wrapper.get('[data-testid="models-source-account"]').text()
    expect(account).toBe('dev@example.test（plus）')
    expect(wrapper.find('[data-testid="models-source-logout"]').exists()).toBe(true)
    // The actions are icons, not text buttons: each names itself.
    const actions = wrapper.findAll('[data-testid="models-source-card"] .forebrain-row-action')
    expect(actions.map((a) => a.attributes('aria-label'))).toEqual(['重新登录', '退出登录'])
  })

  it('hides the account line and the sign-out when the row carries neither', async () => {
    const wrapper = mountDrawer({
      row: row({
        source: 'chatgpt',
        sourceName: 'ChatGPT',
        sourceState: 'missing',
        loginBacked: true,
        apiKeySet: false,
        baseUrl: 'https://chatgpt.com/backend-api/codex',
        apiPath: '/responses',
      }),
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="models-source-account"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="models-source-logout"]').exists()).toBe(false)
  })

  it('signs out through the confirmation and hands the refresh to the page', async () => {
    const logout = vi.spyOn(forebrainApi, 'logoutSubscription').mockResolvedValue(undefined)
    const wrapper = mountDrawer({
      row: row({
        source: 'chatgpt',
        sourceName: 'ChatGPT',
        sourceState: 'usable',
        sourceAccount: { name: 'dev@example.test' },
        sourceCanLogout: true,
        loginBacked: true,
        apiKeySet: false,
        baseUrl: 'https://chatgpt.com/backend-api/codex',
        apiPath: '/responses',
      }),
    })
    await flushPromises()
    await wrapper.find('[data-testid="models-source-logout"]').trigger('click')
    await flushPromises()

    // The confirmation says what a sign-out costs before anything is removed.
    expect(logout).not.toHaveBeenCalled()
    const message = wrapper.find('.forebrain-confirm-message').text()
    expect(message).toContain('将删除本机保存的登录凭据')
    expect(message).toContain('已添加的模型会保留，但在重新登录前无法调用')

    await wrapper.find('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(logout).toHaveBeenCalledWith('chatgpt')
    expect(wrapper.emitted('changed')).toBeTruthy()
    // The drawer itself stays open: the fresh row is the page's to hand back.
    expect(wrapper.find('[data-testid="models-source-card"]').exists()).toBe(true)
  })

  it('names the shared credential file in the sign-out confirmation', async () => {
    vi.spyOn(forebrainApi, 'logoutSubscription').mockResolvedValue(undefined)
    const wrapper = mountDrawer({
      row: row({
        source: 'chatgpt',
        sourceName: 'ChatGPT',
        sourceState: 'usable',
        sourceAccount: { name: 'dev@example.test', sharedPath: '/Users/dev/.codex/auth.json' },
        sourceCanLogout: true,
        loginBacked: true,
        apiKeySet: false,
        baseUrl: 'https://chatgpt.com/backend-api/codex',
        apiPath: '/responses',
      }),
    })
    await flushPromises()
    await wrapper.find('[data-testid="models-source-logout"]').trigger('click')
    await flushPromises()

    const message = wrapper.find('.forebrain-confirm-message').text()
    expect(message).toContain('/Users/dev/.codex/auth.json')
    expect(message).toContain('这份凭据与 Codex CLI 共用')
  })
})

/**
 * 「模型名称」 的候选项 (plan 434). The list is the provider's own, asked live, and
 * the owner's rule is a timing rule: 200ms after the last keystroke in the key
 * field, at once when that field loses focus, and at once when the provider is
 * chosen after the key was typed. A failure is invisible — the plain input
 * simply stays — and a list that belongs to a provider the form has left is
 * never shown.
 *
 * Timers are faked here because the debounce is the contract; `advanceTimers`
 * flushes the microtasks the component's awaits create, which is what
 * `flushPromises` would do on real timers.
 */
describe('ModelFormDrawer model name picker', () => {
  const ids = ['glm-5.3', 'glm-5.3-flash']

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  async function advance(ms: number): Promise<void> {
    await vi.advanceTimersByTimeAsync(ms)
  }

  async function chooseProvider(wrapper: VueWrapper, id: string): Promise<void> {
    await wrapper.find('[data-testid="models-provider-trigger"]').trigger('click')
    await advance(0)
    await wrapper.find(`[data-provider="${id}"]`).trigger('click')
    await advance(0)
  }

  function keyField(wrapper: VueWrapper) {
    return wrapper.find('[data-testid="models-api-key"]')
  }

  function arrow(wrapper: VueWrapper) {
    return wrapper.find('[data-testid="models-model-toggle"]')
  }

  it('asks for the list 200ms after the key is typed, and offers what came back', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')
    expect(list).not.toHaveBeenCalled()

    await keyField(wrapper).setValue('sk-abc')
    await advance(199)
    expect(list).not.toHaveBeenCalled()
    await advance(1)
    expect(list).toHaveBeenCalledTimes(1)
    expect(list.mock.calls[0][0]).toEqual({
      provider: 'deepseek',
      baseUrl: 'https://api.deepseek.com',
      apiPath: '/chat/completions',
      apiKey: 'sk-abc',
      urlVerbatim: false,
    })

    // The arrow exists only now, and picking an id writes it into the field.
    expect(arrow(wrapper).exists()).toBe(true)
    await arrow(wrapper).trigger('click')
    await wrapper.find('[data-model="glm-5.3-flash"]').trigger('click')
    expect((wrapper.find('[data-testid="models-model-name"]').element as HTMLInputElement).value).toBe('glm-5.3-flash')
    wrapper.unmount()
  })

  it('asks at once when the key field loses focus, and not again after it', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')

    await keyField(wrapper).setValue('sk-abc')
    await keyField(wrapper).trigger('blur')
    await advance(0)
    expect(list).toHaveBeenCalledTimes(1)
    await advance(200)
    expect(list).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('debounces a fast typist into one request carrying the last key', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')

    for (const partial of ['sk-a', 'sk-ab', 'sk-abc']) {
      await keyField(wrapper).setValue(partial)
      await advance(80)
    }
    expect(list).not.toHaveBeenCalled()
    await advance(120)
    expect(list).toHaveBeenCalledTimes(1)
    expect((list.mock.calls[0][0] as { apiKey: string }).apiKey).toBe('sk-abc')
    wrapper.unmount()
  })

  it('never asks without a key, and never asks the custom entry', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const noKey = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(noKey, 'deepseek')
    await advance(1000)
    expect(list).not.toHaveBeenCalled()
    expect(arrow(noKey).exists()).toBe(false)
    noKey.unmount()

    const custom = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(custom, 'custom')
    await keyField(custom).setValue('sk-abc')
    await advance(1000)
    expect(list).not.toHaveBeenCalled()
    expect(arrow(custom).exists()).toBe(false)
    custom.unmount()
  })

  it('asks at once when the provider is chosen after the key', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)

    await keyField(wrapper).setValue('sk-abc')
    await advance(1000)
    expect(list).not.toHaveBeenCalled()

    await chooseProvider(wrapper, 'zhipuai')
    expect(list).toHaveBeenCalledTimes(1)
    expect(list.mock.calls[0][0]).toMatchObject({
      provider: 'zhipuai',
      baseUrl: 'https://open.bigmodel.cn/api/paas/v4',
      apiPath: '/chat/completions',
      apiKey: 'sk-abc',
    })
    wrapper.unmount()
  })

  it('says nothing when the provider refuses, leaving the plain input', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockRejectedValue(new Error('the API key was refused'))
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')
    await keyField(wrapper).setValue('sk-abc')
    await keyField(wrapper).trigger('blur')
    await advance(0)
    expect(list).toHaveBeenCalledTimes(1)

    expect(arrow(wrapper).exists()).toBe(false)
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('refused')
    expect(wrapper.find('[data-testid="models-save-error"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('does not ask when the provider changes but the key is empty, and asks once it is filled', async () => {
    const list = vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ids })
    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')
    await chooseProvider(wrapper, 'zhipuai')
    await advance(1000)
    expect(list).not.toHaveBeenCalled()

    await keyField(wrapper).setValue('sk-abc')
    await advance(200)
    expect(list).toHaveBeenCalledTimes(1)
    expect((list.mock.calls[0][0] as { provider: string }).provider).toBe('zhipuai')
    wrapper.unmount()
  })

  it('a request that lands after the provider changed does not resurrect the old list', async () => {
    let answerFirst: (value: { models: string[] }) => void = () => {}
    const first = new Promise<{ models: string[] }>((resolve) => {
      answerFirst = resolve
    })
    const list = vi
      .spyOn(forebrainApi, 'listLlmProviderModels')
      .mockImplementationOnce(() => first)
      .mockImplementationOnce(() => new Promise(() => {}))

    const wrapper = mountDrawer({ mode: 'add', row: null })
    await advance(0)
    await chooseProvider(wrapper, 'deepseek')
    await keyField(wrapper).setValue('sk-abc')
    await advance(200)
    expect(list).toHaveBeenCalledTimes(1)

    // The provider changes while the first answer is still in flight: the list
    // belongs to the provider that is gone, so it must not appear.
    await chooseProvider(wrapper, 'zhipuai')
    expect(list).toHaveBeenCalledTimes(2)
    answerFirst({ models: ids })
    await advance(0)
    expect(arrow(wrapper).exists()).toBe(false)
    expect(wrapper.find('[role="listbox"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
