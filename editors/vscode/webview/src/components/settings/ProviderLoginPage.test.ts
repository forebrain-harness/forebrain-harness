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

function mountPage(id = 'opencode'): VueWrapper {
  return mount(ProviderLoginPage, {
    props: { subscriptionId: id },
    attachTo: document.body,
    global: { stubs: { teleport: InlineTeleport }, directives: { tip } },
  })
}

describe('ProviderLoginPage', () => {
  it('names the service it signs in to, and draws the flow’s own step 2', async () => {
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
    expect(wrapper.get('[data-testid="models-subscribe-step"]').text()).toBe('第 2 步，共 3 步：登录')
    expect(wrapper.text()).toContain('第 2 步，共 3 步：登录')
  })

  it('falls back to the id when the service name cannot be read', async () => {
    vi.spyOn(forebrainApi, 'subscriptions').mockRejectedValue(new Error('boom'))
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

    expect(wrapper.get('[data-testid="login-title"]').text()).toBe('登录 qodercn')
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