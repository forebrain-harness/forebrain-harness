import { afterAll, describe, expect, it } from 'vitest'

import { setLocale, t } from '@/locales'
import type { SubscriptionAccount, SubscriptionRow } from './api'
import { accountDetail, accountLine, canLogout, isEnvKey, stateLabel, stateText, stateVariant } from './subscriptionState'

/**
 * One judgement, three surfaces (plan 422): the models page, its form and the
 * plugin's settings page read the same `state` and must agree on the word, the
 * colour and whether a sign-out may be offered at all.
 */

function subscription(overrides: Partial<SubscriptionRow> = {}): SubscriptionRow {
  return { id: 'opencode', name: 'OpenCode', flows: ['device_code'], state: 'usable', ...overrides }
}

function account(overrides: Partial<SubscriptionAccount> = {}): SubscriptionAccount {
  return { name: 'wubinwill@gmail.com', detail: 'Pro', ...overrides }
}

describe('subscriptionState', () => {
  afterAll(() => setLocale('en'))

  it('colours a usable login green, an ended one amber and an absent one grey', () => {
    expect(stateVariant('usable')).toBe('success')
    expect(stateVariant('dead')).toBe('warning')
    expect(stateVariant('unreachable')).toBe('warning')
    expect(stateVariant('missing')).toBe('gray')
  })

  it('reads a subscription as signed in or not, in both languages', () => {
    setLocale('zh')
    expect(stateText(t, subscription())).toBe('已登录')
    expect(stateText(t, subscription({ state: 'dead' }))).toBe('未登录')
    setLocale('en')
    expect(stateText(t, subscription())).toBe('Signed in')
    expect(stateText(t, subscription({ state: 'dead' }))).toBe('Not signed in')
  })

  it('names all four states when a page reports rather than offers', () => {
    setLocale('zh')
    expect(stateLabel(t, 'usable')).toBe('已登录')
    expect(stateLabel(t, 'dead')).toBe('登录已失效')
    expect(stateLabel(t, 'unreachable')).toBe('无法确认登录状态')
    expect(stateLabel(t, 'missing')).toBe('未登录')
  })

  it('never offers a sign-out the environment holds', () => {
    expect(canLogout(true, account())).toBe(true)
    expect(canLogout(false, account())).toBe(false)
    expect(canLogout(undefined, account())).toBe(false)
    expect(canLogout(true, account({ envKey: true }))).toBe(false)
    expect(isEnvKey(account({ envKey: true }))).toBe(true)
    expect(isEnvKey(account())).toBe(false)
    expect(isEnvKey(undefined)).toBe(false)
  })

  it('writes the account line with the plan in parentheses, or the variable name', () => {
    setLocale('zh')
    expect(accountLine(t, account())).toBe('wubinwill@gmail.com（Pro）')
    expect(accountLine(t, account({ detail: '' }))).toBe('wubinwill@gmail.com')
    expect(accountLine(t, account({ name: 'OPENCODE_API_KEY', detail: '', envKey: true }))).toBe(
      'OPENCODE_API_KEY（环境变量提供）',
    )
    expect(accountDetail(t, account({ envKey: true }))).toBe('环境变量提供')
  })
})