import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'
import ModelFormDrawer from '@/components/models/ModelFormDrawer.vue'

/**
 * The model form as the panel draws it (plan 422, R1): a page — the title bar
 * with its way back and its widen-into-a-tab action, the fields (capability
 * rows flat among them, owner 2026-12-03), and the two buttons at the foot. The
 * form itself is the web's, so this file only holds what the page frame adds;
 * the drawer's own behaviour is pinned by `ModelFormDrawer.test.ts`, which is
 * unchanged.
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
    { id: 'custom', name: '自定义', loginBacked: false, endpoints: [] },
  ],
  protocols: [{ apiPath: '/chat/completions', name: 'OpenAI Chat Completions' }],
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

    // The panel's page is the web's form (owner 2026-12-03: no 高级配置 group),
    // so the capability rows are simply part of it.
    expect(wrapper.text()).toContain('上下文窗口')
    expect(wrapper.text()).toContain('最大输出')
    expect(wrapper.find('[data-testid="models-advanced-toggle"]').exists()).toBe(false)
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
})