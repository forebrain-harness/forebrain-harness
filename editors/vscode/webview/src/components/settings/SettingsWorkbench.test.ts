import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type SubscriptionRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import SettingsWorkbench from './SettingsWorkbench.vue'

/**
 * The settings tab (plan 422): a rail of categories — the models page, the
 * extension's own settings and the next-step suggestion (plan 453) — and the
 * sidebar's pages on the right. The count beside 「扩展设置」 is the host's,
 * never a number written here.
 */

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

function subscription(overrides: Partial<SubscriptionRow> = {}): SubscriptionRow {
  return { id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'usable', account: { name: 'wubinwill@gmail.com' }, ...overrides }
}

function mountTab(overrides: Record<string, unknown> = {}): VueWrapper {
  return mount(SettingsWorkbench, {
    props: { page: 'models', settingsCount: 10, ...overrides },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

describe('SettingsWorkbench', () => {
  it('draws four rail entries, both flush, and counts only the extension’s settings', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 200, defaultModelId: '' })

    const wrapper = mountTab()
    await flushPromises()

    const items = wrapper.findAll('.rail-item')
    expect(items).toHaveLength(4)
    expect(items[0].text()).toBe('模型管理')
    expect(items[0].attributes('aria-current')).toBe('true')
    // 订阅账号 is not a branch of this tree, and the models entry carries no
    // count: only the extension's own settings do (owner 2026-12-01).
    expect(items[1].text()).toContain('扩展设置')
    // The memories entry sits between the extension's settings and the
    // suggestion, whose entry stays last (plan 588; plan 453).
    expect(items[2].text()).toBe('记忆管理')
    expect(items[2].attributes('aria-current')).toBeUndefined()
    expect(items[3].text()).toBe('下一步推荐')
    expect(wrapper.get('[data-testid="settings-native-count"]').text()).toBe('（10）')
  })

  it("marks the memories entry active and opens the memories page from the rail", async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 200, defaultModelId: '' })
    vi.spyOn(forebrainApi, 'memoryFilesPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 50 })

    const wrapper = mountTab({ page: 'memory', projectId: 'p1', hasProjectScope: true })
    await flushPromises()

    expect(wrapper.find('[data-testid="memories-settings-page"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="settings-rail-memory"]').attributes('aria-current')).toBe('true')
    expect(wrapper.get('[data-testid="settings-rail-models"]').attributes('aria-current')).toBeUndefined()
    // The project scope is the tab's own: the page lists it, not the global.
    expect(vi.mocked(forebrainApi.memoryFilesPage).mock.calls[0][0]).toMatchObject({ scope: 'project', projectId: 'p1' })

    // The models entry is the way back, and the mark follows it.
    await wrapper.get('[data-testid="settings-rail-models"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="memories-settings-page"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="settings-rail-models"]').attributes('aria-current')).toBe('true')
    expect(wrapper.get('[data-testid="settings-rail-memory"]').attributes('aria-current')).toBeUndefined()
  })

  it('opens the next-step suggestion page from the rail', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 200, defaultModelId: '' })
    vi.spyOn(forebrainApi, 'settings').mockResolvedValue({
      values: { 'agents.prompt_suggestion.model': '', 'agents.prompt_suggestion.reasoning_effort': '' },
      secrets: {},
      meta: { approvalPresetsVisible: true, claudeCodeAvailable: false, builtinHandoffPrompt: 'builtin prompt' },
    })
    vi.spyOn(forebrainApi, 'llmModelChoices').mockResolvedValue([])

    const wrapper = mountTab()
    await flushPromises()
    await wrapper.get('[data-testid="settings-rail-suggestions"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="suggestion-settings-page"]').exists()).toBe(true)
    const items = wrapper.findAll('.rail-item')
    expect(items[3].attributes('aria-current')).toBe('true')
  })

  it('sends 「扩展设置」 to the editor’s own settings page', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 200, defaultModelId: '' })
    const onOpenNative = vi.fn()

    const wrapper = mountTab({ onOpenNative })
    await flushPromises()
    await wrapper.get('[data-testid="settings-rail-native"]').trigger('click')

    expect(onOpenNative).toHaveBeenCalledTimes(1)
  })

  it('draws the accounts page in the tab, and a sign-in stays in the tab', async () => {
    vi.spyOn(forebrainApi, 'llmModelsPage').mockResolvedValue({ rows: [], total: 0, page: 1, pageSize: 200, defaultModelId: '' })
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ state: 'dead' })])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({ provider: 'opencode', loginId: 'l-1', status: 'pending' })
    vi.spyOn(forebrainApi, 'providerLoginStatus').mockResolvedValue({
      status: 'pending',
      url: '',
      userCode: '',
      error: '',
      baseUrl: '',
    })

    const wrapper = mountTab({ page: 'accounts' })
    await flushPromises()

    // The tab still shows its rail while the accounts are up.
    expect(wrapper.find('.rail').exists()).toBe(true)
    expect(wrapper.find('[data-testid="accounts-settings-tab"]').exists()).toBe(true)

    await wrapper.get('[data-testid="acct-relogin-opencode"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="provider-login"]').exists()).toBe(true)
    // …and the rail is still the tab's own: 模型管理 goes back to the list.
    await wrapper.get('[data-testid="settings-rail-models"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="provider-login"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="models-settings-tab"]').exists()).toBe(true)
  })
})