import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

import tip from '@/directives/tip'
import { forebrainApi, type SubscriptionRow } from '@/lib/api'
import { setLocale } from '@/locales'
import { InlineTeleport } from '@/test-utils/portal'

import ProviderLoginPage from './ProviderLoginPage.vue'

/**
 * One service's sign-in page (plan 422): the title names the service, the flow
 * inside is the web's own, and 取消 goes back to the accounts page.
 */

beforeAll(() => setLocale('zh'))
afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

function subscription(overrides: Partial<SubscriptionRow> = {}): SubscriptionRow {
  return { id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'dead', ...overrides }
}

function mountPage(id = 'opencode', extra: Record<string, unknown> = {}): VueWrapper {
  return mount(ProviderLoginPage, {
    props: { subscriptionId: id, ...extra },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

describe('ProviderLoginPage', () => {
  it('names the service it signs in to and starts signing it in, with no picker step', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription()])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({ provider: 'opencode', loginId: 'login-1', status: 'pending' })
    vi.spyOn(forebrainApi, 'providerLoginStatus').mockResolvedValue({
      status: 'pending',
      url: 'https://opencode.example.com/device',
      userCode: 'ABCD-1234',
      error: '',
      baseUrl: '',
    })

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.get('[data-testid="login-title"]').text()).toBe('登录 OpenCode')
    // The page was opened for OpenCode, so 选择订阅 is not part of it: two steps,
    // and the first is the sign-in itself.
    expect(wrapper.get('[data-testid="models-subscribe-step"]').text()).toBe('第 1 步，共 2 步：登录')
    expect(wrapper.find('[data-testid="models-sub-state-opencode"]').exists()).toBe(false)
  })

  it('says the subscription list could not be read instead of showing an empty one', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockRejectedValue(new Error('boom'))
    const started = vi.spyOn(forebrainApi, 'startProviderLogin')

    const wrapper = mountPage('qodercn')
    await flushPromises()

    // The page falls back to the id for its title…
    expect(wrapper.get('[data-testid="login-title"]').text()).toBe('登录 qodercn')
    // …and the failed read is said, with the retry beside it, rather than the
    // empty picker the page never had. No sign-in is started on a guess.
    expect(wrapper.get('[data-testid="models-login-read-error"]').text()).toBe('读取订阅账号失败')
    expect(wrapper.get('[data-testid="models-login-read-retry"]').text()).toBe('重试')
    expect(wrapper.find('[data-testid="models-login-unavailable"]').exists()).toBe(false)
    expect(started).not.toHaveBeenCalled()
  })

  it('says a service cannot sign in here, with no picker to fall back on', async () => {
    // A row can name a source this install no longer registers: the page says
    // so rather than offering the list it does not draw.
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription()])
    const started = vi.spyOn(forebrainApi, 'startProviderLogin')

    const wrapper = mountPage('opencode-go')
    await flushPromises()

    expect(wrapper.get('[data-testid="models-login-unavailable"]').text()).toContain('opencode-go 不能在这里登录')
    expect(wrapper.find('[data-testid="models-sub-state-opencode"]').exists()).toBe(false)
    expect(started).not.toHaveBeenCalled()
  })

  it('reads the list again on 重试, and signs the service in once it answers', async () => {
    const read = vi.spyOn(forebrainApi, 'subscriptions')
    read.mockRejectedValueOnce(new Error('boom'))
    read.mockResolvedValue([subscription({ id: 'qodercn', name: 'Qoder CN' })])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({ provider: 'qodercn', loginId: 'login-1', status: 'pending' })
    vi.spyOn(forebrainApi, 'providerLoginStatus').mockResolvedValue({
      status: 'pending',
      url: '',
      userCode: '',
      error: '',
      baseUrl: '',
    })

    const wrapper = mountPage('qodercn')
    await flushPromises()
    await wrapper.get('[data-testid="models-login-read-retry"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="models-login-read-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-subscribe-step"]').text()).toBe('第 1 步，共 2 步：登录')
    expect(wrapper.find('[data-testid="models-login-open"]').exists()).toBe(true)
  })

  it('opens the models a working login unlocked when the row asked to continue', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ state: 'usable', account: { name: 'wubinwill@gmail.com', detail: 'Pro' }, canLogout: true }),
    ])
    const started = vi.spyOn(forebrainApi, 'startProviderLogin')
    vi.spyOn(forebrainApi, 'subscriptionOffers').mockResolvedValue([])

    const wrapper = mountPage('opencode', { mode: 'continue' })
    await flushPromises()

    // 继续用这个账号 means exactly that: the listing, not another authorization.
    expect(wrapper.get('[data-testid="models-subscribe-step"]').text()).toBe('第 2 步，共 2 步：选择模型')
    expect(wrapper.find('[data-testid="models-login-account"]').exists()).toBe(true)
    expect(started).not.toHaveBeenCalled()
  })

  it('carries no 重新登录 button: the sign-in page offers what the terminal offers', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription({ state: 'dead' })])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({ provider: 'opencode', loginId: 'login-1', status: 'pending' })
    vi.spyOn(forebrainApi, 'providerLoginStatus').mockResolvedValue({
      status: 'pending',
      url: '',
      userCode: '',
      error: '',
      baseUrl: '',
    })

    const wrapper = mountPage()
    await flushPromises()

    expect(wrapper.find('[data-testid="models-login-retry"]').exists()).toBe(false)
    // What is left on the page is the way out, and the flow's own waiting line.
    expect(wrapper.find('[data-testid="models-login-account"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="models-subscribe-step"]').text()).toBe('第 1 步，共 2 步：登录')
  })

  it('leaves the page after a confirmed sign-out, since it has no list to sit on', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([
      subscription({ id: 'qodercn', name: 'Qoder CN', state: 'usable', account: { name: 'li@example.test' }, canLogout: true }),
    ])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({
      provider: 'qodercn',
      loginId: 'login-1',
      status: 'complete',
      account: { name: 'li@example.test' },
      canLogout: true,
    })
    vi.spyOn(forebrainApi, 'subscriptionOffers').mockResolvedValue([])
    const logout = vi.spyOn(forebrainApi, 'logoutSubscription').mockResolvedValue(undefined)

    const wrapper = mountPage('qodercn')
    await flushPromises()
    await wrapper.get('[data-testid="models-logout"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()

    expect(logout).toHaveBeenCalledWith('qodercn')
    expect(wrapper.emitted('back')).toBeTruthy()
  })

  it('goes back to the accounts page from 取消', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockResolvedValue([subscription()])
    vi.spyOn(forebrainApi, 'startProviderLogin').mockResolvedValue({ provider: 'opencode', loginId: 'login-1', status: 'pending' })
    vi.spyOn(forebrainApi, 'providerLoginStatus').mockResolvedValue({
      status: 'pending',
      url: '',
      userCode: '',
      error: '',
      baseUrl: '',
    })

    const wrapper = mountPage()
    await flushPromises()
    await wrapper.get('[data-testid="login-cancel"]').trigger('click')

    expect(wrapper.emitted('back')).toBeTruthy()
  })
})