import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type LlmModelRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import ModelsTab from './ModelsTab.vue'

/**
 * The models page's delete (plan 422): a row that already names its owners is
 * refused at the click, with no 「删除这个模型？」 first, because asking a
 * question whose answer is on the row is what the owner called out. A row
 * nobody holds still asks, and only then writes.
 */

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

function page(rows: LlmModelRow[]) {
  return { rows, total: rows.length, page: 1, pageSize: 10, defaultModelId: '' }
}

/** The page reads the model registry on mount; a models page needs neither to
 *  draw its rows, so both answer empty. */
function quietRegistry(): void {
  vi.spyOn(forebrainApi, 'llmProviders').mockResolvedValue({
    providers: [],
    protocols: [],
    customId: 'custom',
  })
  vi.spyOn(forebrainApi, 'getModels').mockResolvedValue({ records: [] } as never)
}

async function mountTab(rows: LlmModelRow[]): Promise<VueWrapper> {
  quietRegistry()
  vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue(page(rows))
  const wrapper = mount(ModelsTab, {
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
  await flushPromises()
  return wrapper
}

describe('ModelsTab delete', () => {
  it('asks nobody-holds-it rows first, and writes only once confirmed', async () => {
    const rows = [row()]
    const wrapper = await mountTab(rows)
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    await wrapper.get('[data-testid="models-remove-row-1"]').trigger('click')
    expect(remove).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(remove).toHaveBeenCalledWith('row-1')
  })

  it('refuses a row that names its owners at the click, with no false confirm', async () => {
    const rows = [row({ defaultFor: ['coder'], pinnedBy: [{ kind: 'plan_review' }] })]
    const wrapper = await mountTab(rows)
    const remove = vi.spyOn(forebrainApi, 'deleteLlmModel').mockResolvedValue(undefined as never)

    await wrapper.get('[data-testid="models-remove-row-1"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="confirm-ok"]').exists()).toBe(false)
    const owners = wrapper.findAll('[data-testid="models-refused-agent"]').map((badge) => badge.text())
    expect(owners).toContain('coder')
    expect(owners).toContain('计划评审')
    expect(remove).not.toHaveBeenCalled()
  })
})