import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, GatewayHttpError, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import ModelsSettingsPage from './ModelsSettingsPage.vue'

/**
 * The panel's models page (plan 422): one row per model, the row's own menu,
 * the refusal that answers at the click, and the four states the list can be
 * in. It replaces the old drawer, so it also carries plan 417's rules: opening
 * never waits on a request, and a row that names its owners cannot be deleted.
 */

// jsdom has no layout: reka's menu calls this when its highlight moves, and the
// missing method surfaces as an unhandled rejection that fails the run.
if (!Element.prototype.scrollIntoView) Element.prototype.scrollIntoView = () => {}
if (!Element.prototype.hasPointerCapture) Element.prototype.hasPointerCapture = () => false
if (!Element.prototype.releasePointerCapture) Element.prototype.releasePointerCapture = () => {}

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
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

function page(rows: LlmModelRow[], overrides: { total?: number } = {}) {
  return { rows, total: overrides.total ?? rows.length, page: 1, pageSize: 200, defaultModelId: '' }
}

function mountPage(): VueWrapper {
  return mount(ModelsSettingsPage, {
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

/** Opens one row's ⋯ menu; the menu is portalled, so it is the document that
 *  holds it once it is open. */
async function openMenu(wrapper: VueWrapper, id: string): Promise<void> {
  await wrapper.get(`[data-testid="models-more-${id}"]`).trigger('click')
  await flushPromises()
}

describe('ModelsSettingsPage', () => {
  it('opens before the models answer, and fills the list when it lands', async () => {
    let answer: (value: ReturnType<typeof page>) => void = () => {}
    vi.spyOn(forebrainApi, 'llmModelsPage').mockImplementation(
      () => new Promise((resolve) => { answer = resolve }),
    )

    const wrapper = mountPage()
    await flushPromises()

    // The page is here with the request still in flight, and says it is reading.
    expect(wrapper.find('[data-testid="models-settings"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="models-loading"]').text()).toContain('正在读取模型')

    answer(page([row(), row({ id: 'row-2', model: 'glm-4.6' })]))
    await flushPromises()

    expect(wrapper.find('[data-testid="models-loading"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid^="models-row-"]')).toHaveLength(2)
    expect(wrapper.get('[data-testid="models-settings"]').text()).toContain('深度求索')
  })

  it('offers three actions on a row and two on the default row', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row(), row({ id: 'row-2', isDefault: true })]))

    const wrapper = mountPage()
    await flushPromises()

    await openMenu(wrapper, 'row-1')
    expect(document.querySelector('[data-testid="models-set-default-row-1"]')).not.toBeNull()
    expect(document.querySelector('[data-testid="models-menu-edit-row-1"]')).not.toBeNull()
    expect(document.querySelector('[data-testid="models-remove-row-1"]')).not.toBeNull()
  })

  it('offers no 「设为默认」 on the row that already is the default', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row({ isDefault: true })]))

    const wrapper = mountPage()
    await flushPromises()

    await openMenu(wrapper, 'row-1')
    expect(document.querySelector('[data-testid="models-set-default-row-1"]')).toBeNull()
    expect(document.querySelector('[data-testid="models-menu-edit-row-1"]')).not.toBeNull()
    expect(document.querySelector('[data-testid="models-remove-row-1"]')).not.toBeNull()
  })

  it('makes a row the default through the panel’s own write, then rereads the page', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))
    const setDefault = vi.spyOn(forebrainApi, 'setDefaultLlmModel').mockResolvedValue({ agentId: 'agent', defaultModelId: 'row-1' })

    const wrapper = mountPage()
    await flushPromises()
    await openMenu(wrapper, 'row-1')

    ;(document.querySelector('[data-testid="models-set-default-row-1"]') as HTMLElement).click()
    await flushPromises()

    expect(setDefault).toHaveBeenCalledWith('row-1')
    expect(forebrainApi.llmModelsPage).toHaveBeenCalledTimes(2)
  })

  it('refuses a row that names its owners at the click, with no false confirm', async () => {
    const owned = row({ defaultFor: ['coder'], pinnedBy: [{ kind: 'plan_review' }] })
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([owned]))
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    const wrapper = mountPage()
    await flushPromises()
    await openMenu(wrapper, 'row-1')
    ;(document.querySelector('[data-testid="models-remove-row-1"]') as HTMLElement).click()
    await flushPromises()

    // 「删除这个模型？」 never appears, and nothing was sent: the row already
    // said who holds it, so the click answers on its own.
    expect(wrapper.find('[data-testid="confirm-ok"]').exists()).toBe(false)
    const owners = [...document.querySelectorAll('[data-testid="models-refused-agent"]')].map((badge) => badge.textContent?.trim())
    expect(owners).toEqual(['coder', '计划评审'])
    expect(remove).not.toHaveBeenCalled()
  })

  it('asks before deleting a row nothing holds, and deletes only once confirmed', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    const wrapper = mountPage()
    await flushPromises()
    await openMenu(wrapper, 'row-1')
    ;(document.querySelector('[data-testid="models-remove-row-1"]') as HTMLElement).click()
    await flushPromises()

    // The confirmation names the row's own consequence before anything is sent.
    expect(document.body.textContent).toContain('删除这个模型？')
    expect(remove).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(remove).toHaveBeenCalledWith('row-1')
    expect(forebrainApi.llmModelsPage).toHaveBeenCalledTimes(2)
  })

  it('names every owner when the server knows one the row did not', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))
    vi.spyOn(forebrainApi, 'deleteLlmModel').mockRejectedValue(
      new GatewayHttpError(409, JSON.stringify({ error: 'still in use', default_for: ['coder'], pinned_by: [{ kind: 'goal_evaluator' }] })),
    )

    const wrapper = mountPage()
    await flushPromises()
    await openMenu(wrapper, 'row-1')
    ;(document.querySelector('[data-testid="models-remove-row-1"]') as HTMLElement).click()
    await flushPromises()
    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    const owners = [...document.querySelectorAll('[data-testid="models-refused-agent"]')].map((badge) => badge.textContent?.trim())
    expect(owners).toEqual(['coder', '目标评估'])
  })

  it('sends the search box to the server as the list’s q', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-search"]').setValue('glm')
    // The search waits for the typing to pause before it asks.
    await new Promise((resolve) => setTimeout(resolve, 250))
    await flushPromises()

    expect(vi.mocked(forebrainApi.llmModelsPage).mock.lastCall?.[0]).toMatchObject({ q: 'glm', page: 1 })
  })

  // Reaching the end of the list is this page's way of turning a page: the
  // next one is appended to the rows already read (owner 2026-12-02).
  it('loads the next page when the list is scrolled to its end', async () => {
    const asked: number[] = []
    vi.spyOn(forebrainApi, 'llmModelsPage').mockImplementation(async (query) => {
      asked.push(query.page)
      const rows = query.page === 1
        ? Array.from({ length: 20 }, (_, i) => row({ id: `row-${i}`, model: `model-${i}` }))
        : Array.from({ length: 5 }, (_, i) => row({ id: `row-${20 + i}`, model: `model-${20 + i}` }))
      return { rows, total: 25, page: query.page, pageSize: query.pageSize, defaultModelId: 'row-0' }
    })

    const wrapper = mountPage()
    // jsdom has no layout, so the scroller's geometry is stated: a panel that
    // shows the first page with room left to scroll.
    const body = wrapper.get('.page-body').element as HTMLElement
    const geometry = (values: Partial<{ scrollHeight: number; clientHeight: number; scrollTop: number }>): void => {
      for (const [key, value] of Object.entries(values)) {
        Object.defineProperty(body, key, { value, configurable: true })
      }
    }
    geometry({ scrollHeight: 1000, clientHeight: 300, scrollTop: 0 })

    await flushPromises()
    expect(wrapper.findAll('[data-testid^="models-row-"]')).toHaveLength(20)
    // Twenty rows a page, and the group header carries the table's own total.
    expect(vi.mocked(forebrainApi.llmModelsPage).mock.lastCall?.[0]).toMatchObject({ pageSize: 20 })
    expect(wrapper.get('[data-testid="models-settings"]').text()).toContain('（25）')
    expect(asked).toEqual([1])

    geometry({ scrollTop: 700 })
    await wrapper.get('.page-body').trigger('scroll')
    await flushPromises()

    expect(asked).toEqual([1, 2])
    expect(wrapper.findAll('[data-testid^="models-row-"]')).toHaveLength(25)
    expect(wrapper.find('[data-testid="models-loading-more"]').exists()).toBe(false)

    // Nothing is left: another scroll asks for nothing.
    await wrapper.get('.page-body').trigger('scroll')
    await flushPromises()
    expect(asked).toEqual([1, 2])
  })

  it('says the list is empty, and offers the two ways to fill it', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([]))

    const wrapper = mountPage()
    await flushPromises()

    const empty = wrapper.get('[data-testid="models-empty"]')
    expect(empty.text()).toContain('还没有模型')
    expect(empty.text()).toContain('添加模型')
    expect(empty.text()).toContain('订阅登录')
  })

  it('says the read failed, and offers a retry that asks again', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockRejectedValue(new Error('boom'))

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.get('[data-testid="models-error"]').text()).toContain('读取失败')
    await wrapper.get('[data-testid="models-retry"]').trigger('click')
    await flushPromises()

    expect(forebrainApi.llmModelsPage).toHaveBeenCalledTimes(2)
  })

  it('says no model matches the search, and offers to clear it', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([]))

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="models-search"]').setValue('glm')
    await new Promise((resolve) => setTimeout(resolve, 250))
    await flushPromises()

    const noMatch = wrapper.get('[data-testid="models-no-match"]')
    expect(noMatch.text()).toContain('没有匹配「glm」的模型。')
    await noMatch.get('[data-testid="models-clear-search"]').trigger('click')
    await flushPromises()

    expect((wrapper.get('[data-testid="models-search"]').element as HTMLInputElement).value).toBe('')
  })

  it('writes a sign-in’s account name, and 未登录 when that sign-in ended', async () => {
    const signedIn = row({
      id: 'row-sub',
      loginBacked: true,
      apiKeySet: false,
      source: 'opencode',
      sourceState: 'usable',
      sourceAccount: { name: 'wubinwill@gmail.com', detail: 'Pro' },
    })
    const ended = row({ id: 'row-dead', loginBacked: true, apiKeySet: false, source: 'qodercn', sourceState: 'dead' })
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([signedIn, ended]))

    const wrapper = mountPage()
    await flushPromises()

    const rowText = wrapper.get('[data-testid="models-row-row-sub"]').text()
    expect(rowText).toContain('wubinwill@gmail.com')
    // The credential cell writes the account and nothing else: no word about
    // where the login came from (owner 2026-12-01).
    expect(rowText).not.toMatch(/账\s*号\s*登\s*录/)
    expect(wrapper.get('[data-testid="models-row-row-dead"]').text()).toContain('未登录')
  })

  it('masks a stored key to its last four characters, and says when there is none', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(
      page([row({ id: 'row-key' }), row({ id: 'row-nokey', apiKeySet: false })]),
    )

    const wrapper = mountPage()
    await flushPromises()

    const masked = wrapper.get('[data-testid="models-row-row-key"]').text()
    expect(masked).toContain('••••••••••••9876')
    expect(masked).not.toContain('9876-api')
    expect(wrapper.get('[data-testid="models-row-row-nokey"]').text()).toContain('未设置 Key')
  })

  it('leaves the protocol off a row altogether, whatever the row speaks', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(
      page([
        row({ id: 'row-path', apiPath: '/v1/messages', endpoint: 'https://opencode.ai/inference/go/v1/messages' }),
        row({ id: 'row-verbatim', urlVerbatim: true, apiPath: '' }),
        row({ id: 'row-native', loginBacked: true, apiPath: '' }),
        row({ id: 'row-rerouted', apiPath: '/responses' }),
      ]),
    )

    const wrapper = mountPage()
    await flushPromises()

    // Owner 2026-12-02: the provider line names the provider and nothing else.
    // No chip for any protocol — the path, 自定义协议 and 原生协议 all restated
    // what the address line below already says.
    const providerOf = (id: string) => wrapper.get(`[data-testid="models-row-${id}"] .mrow-sub`).text()
    expect(providerOf('row-path')).toBe('深度求索')
    expect(providerOf('row-verbatim')).toBe('深度求索')
    expect(providerOf('row-native')).toBe('深度求索')
    expect(providerOf('row-rerouted')).toBe('深度求索')
    // The address still carries where the request goes.
    expect(wrapper.get('[data-testid="models-row-row-path"] .mrow-addr').text()).toContain('/v1/messages')
  })

  it('hands a row click to the page that edits it, and 添加模型 to the form', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page([row()]))

    const wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="models-edit-row-1"]').trigger('click')
    expect(wrapper.emitted('edit')?.[0]?.[0]).toMatchObject({ id: 'row-1' })

    await wrapper.get('[data-testid="models-add"]').trigger('click')
    expect(wrapper.emitted('add')).toBeTruthy()

    await wrapper.get('[data-testid="models-login"]').trigger('click')
    expect(wrapper.emitted('subscribe')?.[0]).toEqual([''])
  })
})