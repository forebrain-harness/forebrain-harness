import { describe, expect, it } from 'vitest'

import type { SubscriptionUsage } from './api'
import { formatSubscriptionUsage } from './subscriptionUsage'

/** A plan's meter, as the wire spells it. */
function usage(windows: SubscriptionUsage['windows']): SubscriptionUsage {
  return { supported: true, signedIn: true, model: '', windows }
}

describe('the plan meter', () => {
  it('shows the rolling window and the weekly one as figures', () => {
    const line = formatSubscriptionUsage(
      usage([
        { kind: 'interval', remaining_percent: 58, unlimited: false },
        { kind: 'weekly', remaining_percent: 12, unlimited: false },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 58% · 周 12%')
  })

  it('says unlimited with the infinity sign, not with a percentage', () => {
    const line = formatSubscriptionUsage(
      usage([{ kind: 'interval', unlimited: true }]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h ∞')
  })

  it('leaves out a window that published no share, and no separator with it', () => {
    const line = formatSubscriptionUsage(
      usage([
        { kind: 'interval', unlimited: false },
        { kind: 'weekly', remaining_percent: 12, unlimited: false },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('周 12%')
  })

  it('leaves out a window kind it cannot word, rather than calling it the rolling one', () => {
    const line = formatSubscriptionUsage(
      usage([
        { kind: 'monthly', remaining_percent: 40, unlimited: false },
        { kind: 'interval', remaining_percent: 58, unlimited: false },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 58%')
  })

  it('shows nothing at all when no window has anything to say', () => {
    expect(formatSubscriptionUsage(usage([]), 'zh', new Date(2026, 11, 12, 10, 0))).toBe('')
    expect(formatSubscriptionUsage(undefined, 'zh', new Date(2026, 11, 12, 10, 0))).toBe('')
  })

  it('shows the time of day when the rolling window refills today', () => {
    const line = formatSubscriptionUsage(
      usage([
        {
          kind: 'interval',
          remaining_percent: 100,
          unlimited: false,
          resets_at: new Date(2026, 11, 12, 15, 4).toISOString(),
        },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 100% 15:04')
  })

  it('shows the date and the time when the rolling window refills later', () => {
    const line = formatSubscriptionUsage(
      usage([
        {
          kind: 'interval',
          remaining_percent: 100,
          unlimited: false,
          resets_at: new Date(2026, 11, 20, 15, 4).toISOString(),
        },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 100% 2026-12-20 15:04')
  })

  it('shows the date alone when the weekly window refills', () => {
    const line = formatSubscriptionUsage(
      usage([
        {
          kind: 'weekly',
          remaining_percent: 0,
          unlimited: false,
          resets_at: new Date(2026, 11, 20, 8, 0).toISOString(),
        },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('周 0% 2026-12-20')
  })

  it('shows no reset when the vendor published none', () => {
    const line = formatSubscriptionUsage(
      usage([{ kind: 'interval', remaining_percent: 58, unlimited: false }]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 58%')
  })

  it('shows no reset when the published moment cannot be read', () => {
    const line = formatSubscriptionUsage(
      usage([
        { kind: 'interval', remaining_percent: 58, unlimited: false, resets_at: 'not a moment' },
        { kind: 'weekly', remaining_percent: 12, unlimited: false, resets_at: '1970-01-01T00:00:00Z' },
      ]),
      'zh',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 58% · 周 12%')
  })

  it('speaks English with the English window label', () => {
    const line = formatSubscriptionUsage(
      usage([
        { kind: 'interval', remaining_percent: 58, unlimited: false },
        { kind: 'weekly', remaining_percent: 12, unlimited: false },
      ]),
      'en',
      new Date(2026, 11, 12, 10, 0),
    )
    expect(line).toBe('5h 58% · wk 12%')
  })
})
