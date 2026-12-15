import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, GatewayHttpError, type SubscriptionRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import AccountSettingsPage from './AccountSettingsPage.vue'

/**
 * The subscription accounts (plan 422): one row per service, the state word
 * saying what is wrong, and the row's actions appearing when they are needed.
 * A working login stays quiet until the pointer is on it; a login that ended
 * shows both of its actions at once.
 */

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

function subscription(overrides: Partial<SubscriptionRow> = {}): SubscriptionRow {
  return { id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'usable', ...overrides }
}

function mountPage(): VueWrapper {
  return mount(AccountSettingsPage, {
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

describe('AccountSettingsPage', () => {
  // The page reads subscriptions, so it says so: 「正在读取模型」 belonged to the
  // models page and named the wrong thing entirely (owner 2026-12-02).
  it('says it is reading the accounts while the list is on its way', async () => {
    let answer: (rows: SubscriptionRow[]) => void = () => {}
    vi.spyOn(forebrainApi, 'subscriptions').mockImplementation(() => new Promise((resolve) => { answer = resolve }))

    const wrapper = mountPage()
    await flushPromises()

    const loading = wrapper.get('[data-testid="accounts-loading"]').text()
    expect(loading).toContain('正在读取订阅账号')
    expect(loading).not.toContain('模型')

    answer([subscription({ account: { name: 'wubinwill@gmail.com', detail: 'Pro' } })])
    await flushPromises()
    expect(wrapper.find('[data-testid="accounts-loading"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="accounts-settings"]').text()).toContain('wubinwill@gmail.com')
  })

  it('draws one row per service, a login that ended first and a working one last', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'opencode', name: 'OpenCode', state: 'usable', account: { name: 'wubinwill@gmail.com', detail: 'Pro' } }),
      subscription({ id: 'volcengine', name: '火山方舟', state: 'missing' }),
      subscription({ id: 'qodercn', name: 'Qoder CN', state: 'dead', account: { name: 'li@example.test' } }),
    ])

    const wrapper = mountPage()
    await flushPromises()

    const rows = wrapper.findAll('[data-testid^="acct-row-"]').map((row) => row.attributes('data-testid'))
    expect(rows).toEqual(['acct-row-qodercn', 'acct-row-volcengine', 'acct-row-opencode'])
    expect(wrapper.get('[data-testid="accounts-settings"]').text()).toContain('账号（3）')
    expect(wrapper.get('[data-testid="acct-row-opencode"] .mrow-sub').text()).toBe('wubinwill@gmail.com')
  })

  // A plan that meters requests shows what is left on its row; a service that
  // meters nothing (and one whose meter the vendor refuses) shows the account
  // alone.
  it('shows the plan meter on a row that reports one', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'minimax-mplan', name: 'MiniMax M Plan', state: 'usable', account: { name: 'me@example.test' } }),
    ])
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({
      supported: true,
      signedIn: true,
      windows: [
        { kind: 'interval', remaining_percent: 58, unlimited: false },
        { kind: 'weekly', unlimited: true },
      ],
    })

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.get('[data-testid="acct-usage-minimax-mplan"]').text()).toBe('5h 58% · 周 ∞')
  })

  // The row carries when each window refills: the rolling one shows the time of
  // day when it refills today, the weekly one its date.
  it('shows when each window refills on the row', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'minimax-mplan', name: 'MiniMax M Plan', state: 'usable', account: { name: 'me@example.test' } }),
    ])
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({
      supported: true,
      signedIn: true,
      windows: [
        {
          kind: 'interval',
          remaining_percent: 100,
          unlimited: false,
          resets_at: new Date(2026, 11, 12, 15, 4).toISOString(),
        },
        {
          kind: 'weekly',
          remaining_percent: 0,
          unlimited: false,
          resets_at: new Date(2026, 11, 20, 8, 0).toISOString(),
        },
      ],
    })

    const wrapper = mountPage()
    await flushPromises()

    const meter = wrapper.get('[data-testid="acct-usage-minimax-mplan"]').text()
    expect(meter).toContain('5h 100%')
    expect(meter).toContain('周 0% 2026-12-20')
  })

  // A plan that meters each model on its own shows one share per model and the
  // shared reset date on its row, through the same formatter the web uses.
  it('shows the per-model balances on the row', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'zcode-start-plan', name: '智谱 Start Plan', state: 'usable', account: { name: 'me@example.test' } }),
    ])
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({
      supported: true,
      signedIn: true,
      windows: [],
      models: [
        { model: 'GLM-5.4', name: 'GLM-5.4', remaining_percent: 100 },
        { model: 'GLM-5.2', name: 'GLM-5.2', remaining_percent: 60 },
      ],
    })

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.get('[data-testid="acct-usage-zcode-start-plan"]').text()).toBe('GLM-5.4 100% · GLM-5.2 60%')
  })

  // The meter decorates the account line above it: once that line says the
  // login is gone, the numbers that belonged to it go with it (plan 459).
  it('drops the plan meter once its row is signed out', async () => {
    const rows = [
      subscription({ id: 'minimax-mplan', name: 'MiniMax M Plan', state: 'usable', account: { name: 'me@example.test' } }),
    ]
    vi.spyOn(forebrainApi, 'subscriptions').mockImplementation(async () => rows.map((row) => ({ ...row })))
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({
      supported: true,
      signedIn: true,
      windows: [{ kind: 'interval', remaining_percent: 58, unlimited: false }],
    })
    vi.spyOn(forebrainApi, 'logoutSubscription').mockImplementation(async () => {
      // The sign-out removes the login; the service stays on the list.
      rows[0] = { ...rows[0], state: 'missing', account: undefined }
    })

    const wrapper = mountPage()
    await flushPromises()
    expect(wrapper.find('[data-testid="acct-usage-minimax-mplan"]').exists()).toBe(true)

    await wrapper.get('[data-testid="acct-logout-minimax-mplan"]').trigger('click')
    await wrapper.get('[data-testid="logout-confirm"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="acct-row-minimax-mplan"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="acct-usage-minimax-mplan"]').exists()).toBe(false)
  })

  it('draws no meter when the plan does not report one', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'opencode', name: 'OpenCode', state: 'usable', account: { name: 'me@example.test' } }),
    ])
    vi.spyOn(forebrainApi, 'subscriptionUsage').mockResolvedValue({ supported: false, windows: [] })

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid^="acct-usage-"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="accounts-settings"]').text()).toContain('me@example.test')
  })

  it('keeps a working login’s two actions behind the pointer, and offers both of them', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ account: { name: 'wubinwill@gmail.com', detail: 'Pro' } }),
    ])

    const wrapper = mountPage()
    await flushPromises()

    // jsdom does not compute the stylesheet, so the rule is asserted by the
    // class the sheet hangs it on: `.acct-quiet .acct-acts { opacity: 0 }`.
    expect(wrapper.get('[data-testid="acct-row-opencode"]').classes()).toContain('acct-quiet')
    expect(wrapper.find('[data-testid="acct-switch-opencode"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="acct-logout-opencode"]').exists()).toBe(true)
  })

  it('shows both actions of a login that ended, with no quiet class', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ state: 'dead', account: { name: 'li@example.test' } }),
    ])

    const wrapper = mountPage()
    await flushPromises()

    const row = wrapper.get('[data-testid="acct-row-opencode"]')
    expect(row.classes()).not.toContain('acct-quiet')
    expect(wrapper.find('[data-testid="acct-relogin-opencode"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="acct-logout-opencode"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="acct-state-opencode"]').text()).toBe('登录已失效')
    expect(wrapper.get('[data-testid="acct-hint-opencode"]').text()).toContain('重新登录后恢复')
  })

  it('offers a login that never happened one action: sign in', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ state: 'missing' })])

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid="acct-login-opencode"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="acct-logout-opencode"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="acct-row-opencode"]').text()).toContain('没有保存的账号名')
  })

  it('opens a working login’s models when its row is clicked, and signs in only from the icon', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ account: { name: 'wubinwill@gmail.com', detail: 'Pro' } }),
    ])

    const wrapper = mountPage()
    await flushPromises()

    const main = wrapper.get('[data-testid="acct-continue-opencode"]')
    expect(main.attributes('role')).toBe('button')
    await main.trigger('click')
    expect(wrapper.emitted('pickModels')).toEqual([['opencode']])
    expect(wrapper.emitted('login')).toBeFalsy()

    // 换个账号 still means the sign-in page, not the listing.
    await wrapper.get('[data-testid="acct-switch-opencode"]').trigger('click')
    expect(wrapper.emitted('login')).toEqual([['opencode']])
  })

  it('leaves a row that needs work without a click of its own', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ state: 'dead', account: { name: 'li@example.test' } })])

    const wrapper = mountPage()
    await flushPromises()

    const main = wrapper.get('[data-testid="acct-continue-opencode"]')
    expect(main.attributes('role')).toBeUndefined()
    await main.trigger('click')
    expect(wrapper.emitted('pickModels')).toBeFalsy()
  })

  it('offers nothing at all on a login the environment provides, and names the variable', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ account: { name: 'OPENCODE_API_KEY', envKey: true } }),
    ])

    const wrapper = mountPage()
    await flushPromises()

    const row = wrapper.get('[data-testid="acct-row-opencode"]')
    expect(row.findAll('button')).toHaveLength(0)
    expect(wrapper.get('[data-testid="acct-hint-opencode"]').text()).toContain('OPENCODE_API_KEY')
    // The row says who holds the login and nothing about its state: 「已登录」
    // would only repeat the account line (the same rule the terminal draws).
    expect(wrapper.find('[data-testid="acct-state-opencode"]').exists()).toBe(false)
    expect(row.get('[data-testid="acct-continue-opencode"]').attributes('role')).toBe('button')
  })

  it('signs out only the service whose row asked, after naming it', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'opencode', name: 'OpenCode', account: { name: 'wubinwill@gmail.com', detail: 'Pro' } }),
      subscription({ id: 'chatgpt', name: 'ChatGPT', account: { name: 'wubinwill@gmail.com', detail: 'Plus', sharedPath: '~/.codex/auth.json' } }),
    ])
    const logout = vi.spyOn(forebrainApi, 'logoutSubscription').mockResolvedValue(undefined)

    const wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="acct-logout-chatgpt"]').trigger('click')
    await flushPromises()

    // The confirmation names the service, its account, and the file that signs
    // out with it — nothing is removed before it is confirmed.
    expect(wrapper.get('[data-testid="logout-account"]').text()).toBe('ChatGPT（wubinwill@gmail.com）')
    expect(document.body.textContent).toContain('~/.codex/auth.json')
    expect(logout).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="logout-confirm"]').trigger('click')
    await flushPromises()

    expect(logout).toHaveBeenCalledTimes(1)
    expect(logout).toHaveBeenCalledWith('chatgpt')
  })

  it('reports an external source on that row instead of claiming the sign-out', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'qodercn', name: 'Qoder CN', account: { name: 'li@example.test' } }),
    ])
    vi.spyOn(forebrainApi, 'logoutSubscription').mockRejectedValue(
      new GatewayHttpError(409, JSON.stringify({ externalLogin: true })),
    )

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="acct-logout-qodercn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="logout-confirm"]').trigger('click')
    await flushPromises()

    const notice = wrapper.get('[data-testid="acct-notice-qodercn"]')
    expect(notice.text()).toContain('本机保存的登录已删除，但环境变量或官方客户端仍会让这台机器重新登录。')
  })

  it('sends a row’s login to the page that signs that one service in', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ state: 'dead' })])

    const wrapper = mountPage()
    await flushPromises()

    await wrapper.get('[data-testid="acct-relogin-opencode"]').trigger('click')
    expect(wrapper.emitted('login')?.[0]).toEqual(['opencode'])
  })

  it('goes back to the models page from its title bar', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([])

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="accounts-back"]').trigger('click')

    expect(wrapper.emitted('back')).toBeTruthy()
  })
})