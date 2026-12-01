import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, GatewayHttpError, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import ModelManagerDrawer from './ModelManagerDrawer.vue'

/**
 * The panel's model drawer (plan 417): the install's models table with its four
 * actions, the form behind the second drawer, and the subscription sign-in the
 * form's own buttons open. Each case holds one thing the panel owed the web's
 * models page — and the first holds the rule the whole plan rests on: opening
 * never waits on a request.
 */

// jsdom has no layout: reka's listbox calls this when its highlight moves, and
// the missing method surfaces as an unhandled rejection that fails the run.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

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
    loginBacked: false,
    caps: {},
    effortsKnown: false,
    catalogCaps: {},
    isDefault: false,
    createdAt: 0,
    ...overrides,
  }
}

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

function page(rows: LlmModelRow[], overrides: { total?: number } = {}) {
  return { rows, total: overrides.total ?? rows.length, page: 1, pageSize: 10, defaultModelId: '' }
}

/** The form is a dynamic import: its chunk resolves outside the microtask
 *  queue a `flushPromises` drains, so a case that opens it waits for it the way
 *  a person waits — until it is there. */
async function settle(): Promise<void> {
  await vi.dynamicImportSettled()
  await flushPromises()
}

function mountDrawer(): VueWrapper {
  return mount(ModelManagerDrawer, {
    props: { open: true },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

/** Every case needs the two requests opening the drawer makes. */
function quietRegistry(): void {
  vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue(PROVIDERS)
  vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([])
}

describe('ModelManagerDrawer', () => {
  it('opens before the models answer, and fills the list when it lands', async () => {
    quietRegistry()
    let answer: (value: ReturnType<typeof page>) => void = () => {}
    vi.spyOn(forebrainApi, 'llmModelsPage').mockImplementation(
      () => new Promise((resolve) => { answer = resolve }),
    )

    const wrapper = mountDrawer()
    await flushPromises()

    // The drawer and its own answer to the reader are here with the request
    // still in flight: that is the whole rule — a click never waits on a socket.
    expect(wrapper.find('[data-testid="model-manager"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="models-loading"]').text()).toContain('加载中')

    answer(page([row()]))
    await flushPromises()

    expect(wrapper.find('[data-testid="models-loading"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-cell-model"]').text()).toContain('deepseek-v4-pro')
  })

  it('makes a row the default through the panel’s own write, then rereads the page', async () => {
    quietRegistry()
    const rows = [row(), row({ id: 'row-2', model: 'deepseek-v4-flash' })]
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page(rows))
    const setDefault = vi.spyOn(forebrainApi, 'setDefaultLlmModel').mockResolvedValue({ agentId: 'agent', defaultModelId: 'row-2' })

    const wrapper = mountDrawer()
    await flushPromises()

    await wrapper.get('[data-testid="models-default-row-2"]').trigger('click')
    await flushPromises()

    expect(setDefault).toHaveBeenCalledWith('row-2')
    expect(forebrainApi.llmModelsPage).toHaveBeenCalledTimes(2)
  })

  it('asks before deleting, and deletes only once confirmed', async () => {
    quietRegistry()
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    const wrapper = mountDrawer()
    await flushPromises()

    await wrapper.get('[data-testid="models-remove-row-1"]').trigger('click')
    expect(remove).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(remove).toHaveBeenCalledWith('row-1')
  })

  it('refuses a row that names its owners at the click, with no false confirm', async () => {
    quietRegistry()
    const owned = row({ defaultFor: ['coder'], pinnedBy: [{ kind: 'plan_review' }] })
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([owned]))
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    const wrapper = mountDrawer()
    await flushPromises()

    await wrapper.get('[data-testid="models-remove-row-1"]').trigger('click')
    await flushPromises()

    // 「删除这个模型？」 never appears, and nothing was sent: the row already
    // said who holds it, so the click can answer on its own.
    expect(wrapper.find('[data-testid="confirm-ok"]').exists()).toBe(false)
    const owners = wrapper.findAll('[data-testid="models-refused-agent"]').map((badge) => badge.text())
    expect(owners).toContain('coder')
    expect(owners).toContain('计划评审')
    expect(remove).not.toHaveBeenCalled()
  })

  it('names every owner when a pinned row cannot be deleted', async () => {
    quietRegistry()
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))
    vi.spyOn(forebrainApi, 'deleteLlmModel').mockRejectedValue(
      new GatewayHttpError(
        409,
        JSON.stringify({ error: 'still in use', default_for: ['coder'], pinned_by: [{ kind: 'plan_review', label: '' }] }),
      ),
    )

    const wrapper = mountDrawer()
    await flushPromises()

    await wrapper.get('[data-testid="models-remove-row-1"]').trigger('click')
    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    const owners = wrapper.findAll('[data-testid="models-refused-agent"]').map((badge) => badge.text())
    expect(owners).toContain('coder')
    expect(owners.join(' ')).not.toBe('coder')
  })

  it('hands the list over to the form for an add, and back with the new row written', async () => {
    quietRegistry()
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([]))
    const create = vi.spyOn(forebrainApi, 'createLlmModel').mockResolvedValue(row({ id: 'row-new' }))

    const wrapper = mountDrawer()
    await settle()

    await wrapper.get('[data-testid="models-add"]').trigger('click')
    await settle()

    // Two drawers, one at a time: the list is gone while the form is up.
    expect(wrapper.find('[data-testid="model-manager"]').exists()).toBe(false)
    const form = wrapper.find('[data-testid="models-api-key"]')
    expect(form.exists(), 'the form carries the API key field').toBe(true)

    await wrapper.get('[data-testid="models-provider-trigger"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-provider="deepseek"]').trigger('click')
    await settle()
    await wrapper.get('[data-testid="models-api-key"]').setValue('sk-panel-key')
    await wrapper.get('[data-testid="models-model-name"]').setValue('deepseek-v4-pro')
    await wrapper.get('[data-testid="models-save"]').trigger('click')
    await settle()

    const body = create.mock.calls[0][0] as Record<string, unknown>
    expect(body).toMatchObject({ provider: 'deepseek', model: 'deepseek-v4-pro', apiKey: 'sk-panel-key' })
    // Saved: the list is back, and it was reread.
    expect(wrapper.find('[data-testid="model-manager"]').exists()).toBe(true)
    expect(forebrainApi.llmModelsPage).toHaveBeenCalledTimes(2)
  })

  it('opens the subscription sign-in from the form’s own relogin button', async () => {
    quietRegistry()
    const signedIn = row({
      id: 'row-sub',
      provider: 'volcengine',
      source: 'volcengine',
      sourceName: '火山方舟',
      sourceState: 'usable',
      sourceCanLogout: false,
      loginBacked: true,
      apiKeySet: false,
    })
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([signedIn]))

    const wrapper = mountDrawer()
    await settle()

    await wrapper.get('[data-testid="models-edit-row-sub"]').trigger('click')
    await settle()

    await wrapper.get('[data-testid="models-relogin"]').trigger('click')
    await settle()

    const login = wrapper.findComponent({ name: 'SubscriptionLoginModal' })
    expect(login.exists(), 'the sign-in modal is the web’s own, opened on this subscription').toBe(true)
    expect(login.props('open')).toBe(true)
    expect(login.props('initialId')).toBe('volcengine')
  })
})