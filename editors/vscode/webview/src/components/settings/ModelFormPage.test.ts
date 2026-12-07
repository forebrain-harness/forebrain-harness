import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import ModelFormDrawer from '@/components/models/ModelFormDrawer.vue'

/**
 * The model form as the panel draws it (plan 422, R1; redrawn 1:1 with the
 * prototype by plan 438): a page — the title bar with its way back and its
 * widen-into-a-tab action, the fields in the editor's own controls (capability
 * rows flat among them, owner 2026-12-03), and the two buttons at the foot. The
 * form itself is the web's, so this file holds what the page adds and what the
 * page answers with; the drawer's own behaviour is pinned by
 * `ModelFormDrawer.test.ts`, which is unchanged.
 */

// jsdom has no layout: reka's listbox calls this when its highlight moves.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}
if (!Element.prototype.hasPointerCapture) Element.prototype.hasPointerCapture = () => false
if (!Element.prototype.releasePointerCapture) Element.prototype.releasePointerCapture = () => {}

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

const PROVIDERS = {
  providers: [
    {
      id: 'deepseek',
      name: '深度求索',
      loginBacked: false,
      endpoints: [{ name: '标准', baseUrl: 'https://api.deepseek.com', apiPath: '/chat/completions' }],
    },
    {
      // Its first line is a registered line, so choosing it locks the
      // protocol (the prototype's own rule).
      id: 'minimax',
      name: 'MiniMax',
      loginBacked: false,
      endpoints: [
        { name: '国际站', baseUrl: 'https://api.minimax.io/anthropic', apiPath: '/v1/messages' },
        { name: '国内（OpenAI）', baseUrl: 'https://api.minimax.cn/v1', apiPath: '/chat/completions' },
      ],
    },
    { id: 'custom', name: '自定义', loginBacked: false, endpoints: [] },
  ],
  // The gateway's own order (`pkg/gateway/models_api.go`).
  protocols: [
    { apiPath: '/chat/completions', name: 'OpenAI Chat Completions' },
    { apiPath: '/responses', name: 'OpenAI Responses' },
    { apiPath: '/v1/messages', name: 'Anthropic Messages' },
  ],
  customId: 'custom',
}

const row: LlmModelRow = {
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
  loginBacked: false,
  caps: {},
  effortsKnown: false,
  catalogCaps: {},
  isDefault: false,
  createdAt: 0,
}

function mountPage(overrides: Record<string, unknown> = {}): VueWrapper {
  return mount(ModelFormDrawer, {
    props: {
      variant: 'settings-page',
      open: true,
      mode: 'add',
      row: null,
      providers: PROVIDERS.providers,
      protocols: PROVIDERS.protocols,
      customId: 'custom',
      ...overrides,
    },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

/** Opens the page's provider popover and clicks one entry. */
async function pickProvider(wrapper: VueWrapper, id: string): Promise<void> {
  await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
  await flushPromises()
  await wrapper.get(`[data-provider="${id}"]`).trigger('click')
  await flushPromises()
}

/** Lets the 400ms capability lookup ask and answer. */
async function settleCatalog(): Promise<void> {
  await new Promise((resolve) => setTimeout(resolve, 450))
  await flushPromises()
}

const alerts = (wrapper: VueWrapper): string[] => wrapper.findAll('[role="alert"]').map((node) => node.text())

/** The field one slider row lives in, so a row's own scale is read from it. */
function sliderRow(wrapper: VueWrapper, field: string): Element {
  const row = wrapper.get(`input[data-field="${field}"]`).element.closest('.mf-field')
  if (!row) throw new Error(`no .mf-field around ${field}`)
  return row
}
const contextRow = (wrapper: VueWrapper): Element => sliderRow(wrapper, 'contextWindow')
const outputRow = (wrapper: VueWrapper): Element => sliderRow(wrapper, 'maxOutput')

/** A complete form whose catalog answers the two numbers the sliders read. */
async function mountSliderPage(caps: { contextWindow: number; maxOutput?: number }) {
  vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
  vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
    effortsKnown: true,
    efforts: ['low', 'medium', 'high'],
    catalogId: 'deepseek/deepseek-v4-pro',
    ...caps,
  })
  const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })
  const wrapper = mountPage()
  await flushPromises()
  await pickProvider(wrapper, 'deepseek')
  await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
  await settleCatalog()
  return { wrapper, create }
}

describe('the model form drawn as a settings page', () => {
  it('draws a page, not a drawer: its own title bar with a way back', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.get('[data-testid="models-form-title"]').text()).toBe('添加模型')
    expect(wrapper.find('[data-testid="models-form-back"]').exists()).toBe(true)
    // A drawer would have drawn its own head; the page has none of that.
    expect(wrapper.find('.forebrain-drawer').exists()).toBe(false)

    await wrapper.get('[data-testid="models-form-back"]').trigger('click')
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('offers the widen-into-a-tab action when the panel can open one', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const onOpenTab = vi.fn()

    const wrapper = mountPage({ onOpenTab })
    await flushPromises()
    await wrapper.get('[data-testid="models-form-open-tab"]').trigger('click')

    expect(onOpenTab).toHaveBeenCalledTimes(1)
  })

  it('writes the model name field and leaves the field descriptions out', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid="models-model-name"]').exists()).toBe(true)
    // A settings page's fields are labelled; the sentences explaining them are
    // the web's, and the panel's page leaves them out (owner 2026-12-01).
    expect(wrapper.text()).not.toContain('原样作为请求里的 model 参数发送。')
  })

  it('shows every capability row flat, with no disclosure to open', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()

    // The panel's page is the web's form (owner 2026-12-03: the capability
    // rows are simply part of it), so there is nothing left to expand: the
    // rows are `mf-field`s in the form's own column and no control inside them
    // owns an expanded state.
    expect(wrapper.text()).toContain('上下文窗口')
    expect(wrapper.text()).toContain('最大输出')
    const caps = wrapper.get('.caps')
    expect(caps.findAll('.mf-field').length).toBeGreaterThan(0)
    expect(caps.find('button[aria-expanded]').exists()).toBe(false)
  })

  it('saves through the one write the drawer uses, and hands the page back', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-provider="deepseek"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="models-api-key"]').setValue('sk-panel')
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    // The capability lookup is debounced 400ms and Save waits for its answer.
    await new Promise((resolve) => setTimeout(resolve, 450))
    await flushPromises()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create.mock.calls[0][0]).toMatchObject({ provider: 'deepseek', model: 'deepseek-v4-pro', apiKey: 'sk-panel' })
    expect(wrapper.emitted('saved')).toBeTruthy()
    wrapper.unmount()
  })

  it('editing a stored row keeps 关闭 ticked, offers it first, and saves it back', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    // The gateway's real answer for a stored row: the row's own declaration,
    // never a level named none (plan 446 R3 — 关闭 is the off switch).
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false, efforts: ['low', 'high'] })
    const update = vi.spyOn(forebrainApi, 'updateLlmModel').mockResolvedValue({ ...row, id: 'row-1' })

    const wrapper = mountPage({
      mode: 'edit',
      row: {
        ...row,
        caps: { efforts: ['low', 'high'], reasoningOff: true, defaultEffort: 'none' },
        catalogCaps: { efforts: ['low', 'high'] },
      },
    })
    await flushPromises()
    expect((wrapper.get('[data-effort="none"]').element as HTMLInputElement).checked).toBe(true)

    // The capability lookup is debounced 400ms and Save waits for its answer.
    await new Promise((resolve) => setTimeout(resolve, 450))
    await flushPromises()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect((update.mock.calls[0][1] as { caps: Record<string, unknown> }).caps).toEqual({
      efforts: ['low', 'high'],
      reasoningOff: true,
      defaultEffort: 'none',
    })
    wrapper.unmount()
  })

  it('opens the sign-in of the subscription that wrote a row, from its own card', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const signedIn: LlmModelRow = {
      ...row,
      id: 'row-sub',
      provider: 'volcengine',
      source: 'volcengine',
      sourceName: '火山方舟',
      sourceState: 'usable',
      sourceCanLogout: false,
      loginBacked: true,
      apiKeySet: false,
    }

    const wrapper = mountPage({ mode: 'edit', row: signedIn })
    await flushPromises()

    await wrapper.get('[data-testid="models-relogin"]').trigger('click')
    expect(wrapper.emitted('openSubscribe')?.[0]).toEqual(['volcengine'])
  })

  it('cancels back to the list without writing anything', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue(row)

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-cancel"]').trigger('click')

    expect(create).not.toHaveBeenCalled()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('answers an empty form itself, and sends nothing to the gateway', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toEqual(
      expect.arrayContaining(['请选择服务商。', '请填写模型名称。', '请填写接口地址。']),
    )
    expect(wrapper.get('[data-testid="models-provider-trigger"]').attributes('aria-invalid')).toBe('true')
    expect(wrapper.get('[data-testid="models-model-name"]').attributes('aria-invalid')).toBe('true')
    expect(wrapper.get('[data-testid="models-base-url"]').attributes('aria-invalid')).toBe('true')
  })

  it('refuses request parameters that parse but are not an object', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-params"]').setValue('[1]')
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('请求参数不是有效的 JSON，请检查括号和引号。')
    expect(wrapper.get('[data-testid="models-params"]').attributes('aria-invalid')).toBe('true')
  })

  it('locks the protocol for any registered line, and releases it for an address nobody registered', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'minimax')

    const locked = wrapper.get('[data-testid="models-protocol-select"]')
    expect(locked.attributes('disabled')).toBeDefined()
    expect((locked.element as HTMLSelectElement).value).toBe('/v1/messages')

    // An address nobody registered hands the choice back and keeps the value.
    await wrapper.get('[data-testid="models-base-url"]').setValue('https://api.minimax.example/v1')
    await flushPromises()
    const released = wrapper.get('[data-testid="models-protocol-select"]')
    expect(released.attributes('disabled')).toBeUndefined()
    expect((released.element as HTMLSelectElement).value).toBe('/v1/messages')

    // Typing another registered line back re-locks the field, on that line's
    // protocol.
    await wrapper.get('[data-testid="models-base-url"]').setValue('https://api.minimax.cn/v1')
    await flushPromises()
    const openai = wrapper.get('[data-testid="models-protocol-select"]')
    expect(openai.attributes('disabled')).toBeDefined()
    expect((openai.element as HTMLSelectElement).value).toBe('/chat/completions')

    // The line the row started on locks again through its chip.
    await wrapper.get('[data-testid="models-endpoint-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-endpoint="国际站"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="models-protocol-select"]').attributes('disabled')).toBeDefined()
    expect((wrapper.get('[data-testid="models-protocol-select"]').element as HTMLSelectElement).value).toBe('/v1/messages')

    // Picking an OpenAI line from the registry does the same.
    await pickProvider(wrapper, 'deepseek')
    const deepseek = wrapper.get('[data-testid="models-protocol-select"]')
    expect(deepseek.attributes('disabled')).toBeDefined()
    expect((deepseek.element as HTMLSelectElement).value).toBe('/chat/completions')
  })

  it('a miss on the Messages line is offered only what that client sends', async () => {
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      sendableEfforts: ['none', 'low', 'medium', 'high', 'xhigh', 'max'],
    })
    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-model-name"]').setValue('vendor-model')
    await wrapper.get('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.get('#model-protocol-1').trigger('click')
    await settleCatalog()

    const levels = wrapper.findAll('[data-effort]').map((box) => box.attributes('data-effort'))
    expect(levels).toEqual(['none', 'low', 'medium', 'high', 'xhigh', 'max'])
    // The page's default-effort control is a native select: with nothing
    // ticked yet it does not appear at all.
    expect(wrapper.find('select[data-field="defaultEffort"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('offers the test connection only once the gateway would accept it', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const test = vi.spyOn(forebrainApi, 'testLlmModel').mockResolvedValue({ ok: true })

    const wrapper = mountPage()
    await flushPromises()
    expect(wrapper.find('[data-testid="models-test"]').exists()).toBe(false)

    await pickProvider(wrapper, 'deepseek')
    expect(wrapper.find('[data-testid="models-test"]').exists()).toBe(false)

    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await flushPromises()
    expect(wrapper.find('[data-testid="models-test"]').exists()).toBe(true)
    // The button belongs to the model name, not to the key (owner 2026-12-05):
    // it must not sit beside or under the API Key field.
    expect(wrapper.get('[data-testid="models-test"]').element.closest('.mf-field--model')).not.toBeNull()
    const keyField = wrapper.get('[data-testid="models-api-key"]').element.closest('.mf-field')
    expect(keyField?.querySelector('[data-testid="models-test"]')).toBeNull()

    await wrapper.get('[data-testid="models-model-name"]').setValue('')
    await flushPromises()
    expect(wrapper.find('[data-testid="models-test"]').exists()).toBe(false)
    expect(test).not.toHaveBeenCalled()
  })

  it('asks the provider for its model ids once the key settles, and shows the arrow', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const list = vi
      .spyOn(forebrainApi, 'listLlmProviderModels')
      .mockResolvedValue({ models: ['deepseek-v4-pro', 'deepseek-chat'] })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-api-key"]').setValue('sk-panel')
    // The key field's own debounce is 200ms.
    await new Promise((resolve) => setTimeout(resolve, 250))
    await flushPromises()

    expect(list).toHaveBeenCalledTimes(1)
    expect(list.mock.calls[0][0]).toMatchObject({ provider: 'deepseek', apiKey: 'sk-panel' })
    expect(wrapper.find('[data-testid="models-model-toggle"]').exists()).toBe(true)
  })

  it('says what the test answered, with the reason when it refused', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const test = vi.spyOn(forebrainApi, 'testLlmModel').mockResolvedValue({ ok: true })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await flushPromises()

    await wrapper.get('[data-testid="models-test"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="models-test-result"]').text()).toBe('连接成功。')

    test.mockResolvedValue({ ok: false, error: 'the API key was refused' })
    await wrapper.get('[data-testid="models-test"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="models-test-result"]').text()).toBe(
      '连接失败，请检查连接配置。（the API key was refused）',
    )
  })

  it('asks before dropping what was typed', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await flushPromises()

    await wrapper.get('[data-testid="models-form-back"]').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('close')).toBeFalsy()
    expect(wrapper.find('[role="alertdialog"]').exists()).toBe(true)

    await wrapper.get('.mf-dialog-actions .mfp-btn--secondary').trigger('click')
    await flushPromises()
    expect(wrapper.find('[role="alertdialog"]').exists()).toBe(false)
    expect(wrapper.emitted('close')).toBeFalsy()

    await wrapper.get('[data-testid="models-form-back"]').trigger('click')
    await flushPromises()
    await wrapper.get('.mf-dialog-actions .mfp-btn--primary').trigger('click')
    await flushPromises()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('draws the capability rows in the prototype’s own controls', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium', 'high'],
      contextWindow: 128000,
      maxOutput: 16384,
    })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()

    expect(wrapper.get('[data-testid="models-subagent-allowed"]').attributes('type')).toBe('checkbox')
    expect(wrapper.get('[data-switch="reasoning"]').attributes('type')).toBe('checkbox')
    // The two permission rows are the prototype's switches; the four capability
    // boxes are checkboxes still, and the old 「允许关闭思考」 row is gone.
    expect(wrapper.findAll('[role="switch"]')).toHaveLength(2)
    expect(wrapper.find('[data-switch="reasoningOff"]').exists()).toBe(false)
    expect(wrapper.findAll('.mf-caps input[type="checkbox"]')).toHaveLength(4)

    // 「默认思考强度」 is a native select inside the page's own `.mf-select`,
    // with the page's chevron beside it — never the browser's own arrow, which
    // is what the owner's screenshot showed growing out of the control.
    const effort = wrapper.get('select[data-field="defaultEffort"]').element as HTMLSelectElement
    expect(effort.parentElement?.classList.contains('mf-select')).toBe(true)
    expect(effort.parentElement?.querySelector('svg.mf-chevron')).toBeTruthy()
    const levels = [...effort.options].map((option) => option.value)
    expect(levels).toEqual(['low', 'medium', 'high'])
    expect(levels).not.toContain('')

    expect(wrapper.get('[data-testid="models-params"]').element.tagName).toBe('TEXTAREA')
    // The two numbers are sliders: a rail, a thumb, and one tick with its K/M
    // label per stop. Nothing else lives in those rows.
    expect(wrapper.get('input[data-field="contextWindow"]').attributes('type')).toBe('range')
    expect(wrapper.get('input[data-field="maxOutput"]').attributes('type')).toBe('range')
    expect(wrapper.find('.mf-rail').exists()).toBe(true)
    expect(wrapper.find('.mf-thumb').exists()).toBe(true)
    expect(wrapper.findAll('.mf-tick').length).toBeGreaterThan(0)
    expect(wrapper.find('[data-testid="models-catalog-missing"]').exists()).toBe(true)
  })

  it('rests both sliders on the catalog’s own stop, and stores nothing for it', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium', 'high'],
      catalogId: 'deepseek/deepseek-v4-pro',
      contextWindow: 128000,
      maxOutput: 32768,
    })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await settleCatalog()

    // 上下文窗口 offers 16K / 64K / 128K and rests on the ceiling;
    // 最大输出 offers 4K / 16K / 33K / 64K / 128K and rests on its own 33K.
    const context = wrapper.get('input[data-field="contextWindow"]').element as HTMLInputElement
    expect(context.type).toBe('range')
    expect(context.max).toBe('2')
    expect(context.value).toBe('2')
    expect(contextRow(wrapper).querySelector('.mf-tick-label--current')?.textContent).toBe('128K')
    expect(outputRow(wrapper).querySelector('.mf-tick-label--current')?.textContent).toBe('33K')
    expect(contextRow(wrapper).querySelector('input[type="checkbox"]')).toBeNull()
    expect(outputRow(wrapper).querySelector('input[type="checkbox"]')).toBeNull()

    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    // An untouched row stores nothing, so the drawer writes no override.
    expect(create.mock.calls[0][0].caps ?? {}).not.toHaveProperty('contextWindow')
  })

  it('moving the context slider to the 64K stop stores it', async () => {
    const { wrapper, create } = await mountSliderPage({ contextWindow: 128000, maxOutput: 32768 })

    await wrapper.get('input[data-field="contextWindow"]').setValue(1)
    await flushPromises()

    expect(contextRow(wrapper).querySelector('.mf-tick-label--current')?.textContent).toBe('64K')

    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(create.mock.calls[0][0].caps).toMatchObject({ contextWindow: 64000 })
  })

  it('moving it back to the ceiling stores the catalog’s own value, which is no override', async () => {
    const { wrapper, create } = await mountSliderPage({ contextWindow: 128000, maxOutput: 32768 })

    await wrapper.get('input[data-field="contextWindow"]').setValue(1)
    await flushPromises()
    await wrapper.get('input[data-field="contextWindow"]').setValue(2)
    await flushPromises()

    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(create.mock.calls[0][0].caps ?? {}).not.toHaveProperty('contextWindow')
  })

  it('falls back to a 1M ceiling when no source answers', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockRejectedValue(new Error('no source lists this model'))
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await settleCatalog()

    // 上下文窗口 offers 64K / 256K / 1M and 最大输出 16K / 64K / 256K / 1M.
    const context = wrapper.get('input[data-field="contextWindow"]').element as HTMLInputElement
    const output = wrapper.get('input[data-field="maxOutput"]').element as HTMLInputElement
    expect(context.max).toBe('2')
    expect(context.value).toBe('2')
    expect(output.max).toBe('3')
    expect(output.value).toBe('3')

    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    const saved = create.mock.calls[0][0].caps ?? {}
    expect(saved).not.toHaveProperty('contextWindow')
    expect(saved).not.toHaveProperty('maxOutput')

    await wrapper.get('input[data-field="contextWindow"]').setValue(0)
    await flushPromises()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(create.mock.calls[1][0].caps).toMatchObject({ contextWindow: 64000 })
  })

  it('never offers a stop above the model’s own context window', async () => {
    const { wrapper } = await mountSliderPage({ contextWindow: 128000, maxOutput: 32768 })

    // A K/M label read back as the token count it stands for.
    const tokens = (text: string | null | undefined): number => {
      const match = /^([\d.]+)([KM])$/.exec(text ?? '')
      return match ? Number(match[1]) * (match[2] === 'M' ? 1000000 : 1000) : Number.NaN
    }
    for (const row of [contextRow(wrapper), outputRow(wrapper)]) {
      const stops = [...row.querySelectorAll('.mf-tick-label')].map((node) => tokens(node.textContent))
      expect(Math.max(...stops)).toBeLessThanOrEqual(128000)
    }
    // The ceiling is the model's own context window, so the last stop is it.
    expect(tokens(contextRow(wrapper).querySelector('.mf-tick-label--end')?.textContent)).toBe(128000)
  })

  it('draws one label when two neighbours round to the same K', async () => {
    const { wrapper } = await mountSliderPage({ contextWindow: 128000, maxOutput: 16384 })

    // 16384 sits next to the fixed 16000 stop and both read 16K: the row's own
    // value keeps the label, the fixed one steps aside.
    const labels = [...outputRow(wrapper).querySelectorAll('.mf-tick-label')].map((node) => node.textContent)
    expect(labels.filter((text) => text === '16K')).toHaveLength(1)
  })

  it('an output the catalog states above its window keeps its own ceiling', async () => {
    const { wrapper } = await mountSliderPage({ contextWindow: 4000, maxOutput: 50000 })

    // The output row's ceiling is its own 50K, past the 4K window: its last
    // stop reads 50K and the thumb rests there untouched.
    const output = wrapper.get('input[data-field="maxOutput"]').element as HTMLInputElement
    expect(outputRow(wrapper).querySelector('.mf-tick-label--end')?.textContent).toBe('50K')
    expect(output.value).toBe(output.max)
    expect(outputRow(wrapper).querySelector('.mf-tick-label--current')?.textContent).toBe('50K')
  })

  it('an output the catalog does not state stops at the window, capped at 1M', async () => {
    const { wrapper } = await mountSliderPage({ contextWindow: 16384 })

    // No stated output: the row answers with the window itself and rests on it.
    expect(outputRow(wrapper).querySelector('.mf-tick-label--current')?.textContent).toBe('16K')
  })

  it('opens the provider list as the page’s own popover, with 自定义 last', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="models-provider-search"]').exists()).toBe(true)
    const listed = () => wrapper.findAll('[data-provider]').map((node) => node.attributes('data-provider'))
    expect(listed()).toEqual(['deepseek', 'minimax', 'custom'])
    // One flat list: no group headings.
    expect(wrapper.text()).not.toContain('内置服务商')

    await wrapper.get('[data-testid="models-provider-search"]').setValue('mini')
    await flushPromises()
    expect(listed()).toEqual(['minimax'])

    await wrapper.get('[data-provider="minimax"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="models-provider-search"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-provider-trigger"]').text()).toContain('MiniMax')
  })

  it('offers the endpoint arrow for a provider with a single line', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()
    expect(wrapper.find('[data-testid="models-endpoint-toggle"]').exists()).toBe(false)

    await pickProvider(wrapper, 'deepseek')
    expect(wrapper.find('[data-testid="models-endpoint-toggle"]').exists()).toBe(true)
  })

  it('asks a custom provider for its protocol, and stops asking once it has one', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-base-url"]').setValue('https://api.example.com/v1')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('请选择或输入接口协议。')
    expect(wrapper.get('[data-testid="models-protocol-input"]').attributes('aria-invalid')).toBe('true')

    await wrapper.get('[data-testid="models-protocol-input"]').setValue('/chat/completions')
    await flushPromises()
    expect(alerts(wrapper)).not.toContain('请选择或输入接口协议。')
  })

  it('refuses a typed protocol path that does not start with /', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-base-url"]').setValue('https://api.example.com/v1')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()
    await wrapper.get('[data-testid="models-protocol-input"]').setValue('chat/completions')
    // Changing the protocol asks the gateway again (plan 449): the page holds
    // Save while that lookup is in flight, so the answer comes first.
    await settleCatalog()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('接口协议必须是以 / 开头的路径。')
    expect(wrapper.get('[data-testid="models-protocol-input"]').attributes('aria-invalid')).toBe('true')
  })

  it('「自定义协议」 clears the protocol error, and saves verbatim with the stored completions path', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-base-url"]').setValue('https://api.example.com/v1')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()

    // A save without a protocol is refused here; choosing 「自定义协议」 must
    // clear that message, not leave it standing until the next validation.
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('请选择或输入接口协议。')
    expect(wrapper.get('[data-testid="models-protocol-input"]').attributes('aria-invalid')).toBe('true')

    await wrapper.get('[data-testid="models-protocol-trigger"]').trigger('click')
    await wrapper.get('#model-protocol-3').trigger('click')
    await flushPromises()
    expect(alerts(wrapper)).not.toContain('请选择或输入接口协议。')
    expect(wrapper.find('[data-testid="models-protocol-input"]').attributes('aria-invalid')).toBeUndefined()

    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()
    expect(create.mock.calls[0][0]).toMatchObject({ apiPath: '/chat/completions', urlVerbatim: true })
  })

  it('turning thinking off hides the level boxes, the dropdown and the lookup row', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    // The lookup never answers, so the row keeps saying 查询中 while it is in
    // flight — the third row the switch has to take down with it.
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockImplementation(() => new Promise(() => {}))
    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()

    expect(wrapper.text()).toContain('查询中')
    expect(wrapper.find('[data-effort]').exists()).toBe(true)

    await wrapper.get('[data-switch="reasoning"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).not.toContain('查询中')
    expect(wrapper.find('select[data-field="defaultEffort"]').exists()).toBe(false)
    expect(wrapper.find('[data-effort]').exists()).toBe(false)
  })

  it('a catalog hit the catalog answers with no levels shows no level fields', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    // The catalog names this model but lists no levels for it: the whole level
    // group stays hidden, like a hit that declares levels — not like a miss.
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: false,
      catalogId: 'openai/gpt-4o',
    })
    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('gpt-4o')
    await settleCatalog()

    expect(wrapper.find('[data-effort]').exists()).toBe(false)
    expect(wrapper.find('select[data-field="defaultEffort"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('查询中')
  })

  it('a catalog hit with levels keeps the catalog list in the dropdown', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    // The catalog knows this model and lists its levels: the page's dropdown
    // carries them, and no ticked boxes stand in for a list that exists.
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({
      effortsKnown: true,
      efforts: ['low', 'medium', 'high'],
      catalogId: 'zhipuai/glm-5',
    })
    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()

    const effort = wrapper.get('select[data-field="defaultEffort"]').element as HTMLSelectElement
    expect([...effort.options].map((option) => option.value)).toEqual(['low', 'medium', 'high'])
    expect(wrapper.find('[data-effort]').exists()).toBe(false)
  })

  it('asks for an endpoint the client can call', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'llmModelCatalogCaps').mockResolvedValue({ effortsKnown: false })
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')
    await wrapper.get('[data-testid="models-model-name"]').setValue('glm-5')
    await settleCatalog()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('请填写接口地址。')
    expect(wrapper.get('[data-testid="models-base-url"]').attributes('aria-invalid')).toBe('true')

    await wrapper.get('[data-testid="models-base-url"]').setValue('ftp://x')
    await settleCatalog()
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await flushPromises()

    expect(create).not.toHaveBeenCalled()
    expect(alerts(wrapper)).toContain('接口地址必须是 http(s) 地址。')
    expect(wrapper.get('[data-testid="models-base-url"]').attributes('aria-invalid')).toBe('true')
  })

  it('keeps Enter and Tab inside the provider popover', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue({ ...row, id: 'row-new' })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="models-provider-search"]').setValue('mini')
    await flushPromises()

    const search = wrapper.get('[data-testid="models-provider-search"]').element as HTMLInputElement
    const enter = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    search.dispatchEvent(enter)
    await flushPromises()

    // Enter picks the highlighted entry and never reaches the form's submit.
    expect(enter.defaultPrevented).toBe(true)
    expect(wrapper.find('[data-testid="models-provider-search"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-provider-trigger"]').text()).toContain('MiniMax')
    expect(create).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    const reopened = wrapper.get('[data-testid="models-provider-search"]').element as HTMLInputElement
    const tab = new KeyboardEvent('keydown', { key: 'Tab', bubbles: true, cancelable: true })
    reopened.dispatchEvent(tab)
    await flushPromises()

    // Tab closes the list and keeps its own default: it is the only way out.
    expect(tab.defaultPrevented).toBe(false)
    expect(wrapper.find('[data-testid="models-provider-search"]').exists()).toBe(false)
  })

  it('a custom provider draws the protocol as the combobox input, still labelled', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'custom')

    expect(wrapper.find('[data-testid="models-protocol-select"]').exists()).toBe(false)
    expect(document.getElementById('mf-protocol')).toBe(wrapper.get('[data-testid="models-protocol-input"]').element)
    // The label comes from the field's own label element.
    expect(wrapper.get('[data-testid="models-protocol-input"]').attributes('aria-label')).toBeUndefined()
  })

  it('points every label at the control itself', async () => {
    vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
    vi.spyOn(forebrainApi, 'listLlmProviderModels').mockResolvedValue({ models: ['deepseek-v4-pro'] })

    const wrapper = mountPage()
    await flushPromises()
    await pickProvider(wrapper, 'deepseek')
    await wrapper.get('[data-testid="models-api-key"]').setValue('sk-panel')
    await new Promise((resolve) => setTimeout(resolve, 250))
    await flushPromises()

    expect(document.getElementById('mf-base-url')).toBe(wrapper.get('[data-testid="models-base-url"]').element)
    expect(document.getElementById('mf-protocol')).toBe(wrapper.get('[data-testid="models-protocol-select"]').element)
    expect(document.getElementById('mf-model-name')).toBe(wrapper.get('[data-testid="models-model-name"]').element)

    // The name comes from the label, so a second copy on the input would only
    // override it in the accessibility tree.
    expect(wrapper.get('[data-testid="models-base-url"]').attributes('aria-label')).toBeUndefined()
    expect(wrapper.get('[data-testid="models-model-name"]').attributes('aria-label')).toBeUndefined()
    expect(wrapper.get('[data-testid="models-endpoint-toggle"]').attributes('aria-label')).toBe('选择接口地址')
    expect(wrapper.get('[data-testid="models-model-toggle"]').attributes('aria-label')).toBe('选择模型名称')

    const trigger = wrapper.get('[data-testid="models-provider-trigger"]')
    expect(trigger.attributes('aria-labelledby')).toBe('mf-provider-label mf-provider-trigger')
    expect(document.getElementById('mf-provider-label')).toBeTruthy()
    expect(document.getElementById('mf-provider-trigger')).toBe(trigger.element)
  })
})
