import { afterAll, describe, expect, it } from 'vitest'

import { setLocale, t } from '@/locales'
import type { SubscriptionAccount } from './api'
import { accountDetail, accountLine, canLogout, holdsLogin, isEnvKey, stateVariant, stateWord } from './subscriptionState'

/**
 * One judgement, four surfaces (plan 422): the web's models page, its sign-in
 * modal, the plugin's settings pages and the terminal's /connect read the same
 * `state` and must agree on the word, the colour and whether a sign-out may be
 * offered at all.
 */

function account(overrides: Partial<SubscriptionAccount> = {}): SubscriptionAccount {
  return { name: 'wubinwill@gmail.com', detail: 'Pro', ...overrides }
}

describe('subscriptionState', () => {
  afterAll(() => setLocale('en'))

  it('holds a login the vendor did not refuse, including one it could not be asked about', () => {
    expect(holdsLogin('usable')).toBe(true)
    // The credential stands; only the catalogue could not be read. The terminal
    // has always carried on with it, and the other surfaces do too.
    expect(holdsLogin('unreachable')).toBe(true)
    expect(holdsLogin('dead')).toBe(false)
    expect(holdsLogin('missing')).toBe(false)
    expect(holdsLogin('')).toBe(false)
  })

  it('colours a login that stands green, an ended one amber and an absent one grey', () => {
    expect(stateVariant('usable')).toBe('success')
    expect(stateVariant('unreachable')).toBe('success')
    expect(stateVariant('dead')).toBe('warning')
    expect(stateVariant('missing')).toBe('gray')
  })

  it('says one word, and only for a login that needs work', () => {
    setLocale('zh')
    expect(stateWord(t, 'usable')).toBe('')
    expect(stateWord(t, 'unreachable')).toBe('')
    expect(stateWord(t, 'dead')).toBe('登录已失效')
    expect(stateWord(t, 'missing')).toBe('未登录')
    // '' is a surface that never asked (the models list reads stored rows only),
    // so it says nothing rather than calling a stored login missing.
    expect(stateWord(t, '')).toBe('')
    setLocale('en')
    expect(stateWord(t, 'dead')).toBe('Sign-in expired')
    expect(stateWord(t, 'missing')).toBe('Not signed in')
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

  it('writes the plan end beside the plan, in the reader\'s own calendar', () => {
    setLocale('zh')
    const withEnd = account({
      detail: 'ZCODE WEEKEND BUILD',
      planExpiresAt: new Date(2026, 11, 14, 9, 0).toISOString(),
    })
    expect(accountLine(t, withEnd)).toBe('wubinwill@gmail.com（ZCODE WEEKEND BUILD · 12月14日 09:00）')
    // A plan with no published end says nothing about one.
    expect(accountLine(t, account({ detail: 'ZCODE WEEKEND BUILD' }))).toBe(
      'wubinwill@gmail.com（ZCODE WEEKEND BUILD）',
    )
    // An end this build cannot read shows nothing at all.
    expect(
      accountLine(t, account({ detail: 'Pro', planExpiresAt: 'not a moment' })),
    ).toBe('wubinwill@gmail.com（Pro）')
    expect(accountLine(t, account({ detail: 'Pro', planExpiresAt: '1970-01-01T00:00:00Z' }))).toBe(
      'wubinwill@gmail.com（Pro）',
    )
  })

  it('speaks the plan end in English when the reader reads English', () => {
    setLocale('en')
    const withEnd = account({
      detail: 'ZCODE WEEKEND BUILD',
      planExpiresAt: new Date(2026, 11, 14, 9, 0).toISOString(),
    })
    const line = accountLine(t, withEnd)
    expect(line.startsWith('wubinwill@gmail.com（ZCODE WEEKEND BUILD · ')).toBe(true)
    expect(line).not.toContain('12月')
    expect(line.endsWith('）')).toBe(true)
  })
})