import { afterAll, beforeAll, describe, expect, it } from 'vitest'

import { setLocale } from '@/locales'
import { EFFORT_CHOICES, effortLevelLabel, preselectedEffort } from './effortLabel'

/**
 * Every surface that writes a reasoning effort names it the same way: the
 * English UI writes the wire value the request carries, the Chinese UI keeps
 * its own names, and a level a source adds later is shown as it is named —
 * never blank, never a raw id the reader cannot read.
 */
describe('effortLevelLabel', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('writes the seven wire values', () => {
    expect(['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'].map(effortLevelLabel)).toEqual([
      'none',
      'minimal',
      'low',
      'medium',
      'high',
      'xhigh',
      'max',
    ])
  })

  it('names the explicit default and passes an unknown level through', () => {
    expect(effortLevelLabel('')).toBe('default')
    expect(effortLevelLabel('ultra')).toBe('ultra')
  })

  it('speaks the reader’s language', () => {
    setLocale('zh')
    expect(['none', 'minimal', 'low', 'xhigh', 'max', ''].map(effortLevelLabel)).toEqual([
      '关闭思考',
      '极低',
      '低',
      '最高',
      '极致',
      '默认',
    ])
    setLocale('en')
  })

  it('offers the six pickable levels, `none` being a capability', () => {
    expect(EFFORT_CHOICES).toEqual(['minimal', 'low', 'medium', 'high', 'xhigh', 'max'])
  })
})

/**
 * The level a picker opens on: the row's configured one when it offers it, else
 * the one nearest `medium`. The nine cases are the Go table in
 * turn.PreselectedEffort's shared set, so both halves of the app answer alike.
 */
describe('preselectedEffort', () => {
  it('takes the level the model row configures', () => {
    expect(preselectedEffort('high', ['low', 'medium', 'high'])).toBe('high')
  })

  it('takes medium when the row configures none', () => {
    expect(preselectedEffort(undefined, ['low', 'medium', 'high'])).toBe('medium')
  })

  it('takes the next level above medium when medium is not offered', () => {
    expect(preselectedEffort(undefined, ['low', 'high'])).toBe('high')
  })

  it('walks up past medium to the nearest higher level', () => {
    expect(preselectedEffort(undefined, ['xhigh', 'max'])).toBe('xhigh')
  })

  it('takes the last level below medium when nothing higher exists', () => {
    expect(preselectedEffort(undefined, ['minimal', 'low'])).toBe('low')
  })

  it('answers empty when the row offers no level', () => {
    expect(preselectedEffort(undefined, [])).toBe('')
  })

  it('falls back to none only when it is the sole level', () => {
    expect(preselectedEffort(undefined, ['none'])).toBe('none')
  })

  it('ignores a configured level the row does not offer', () => {
    expect(preselectedEffort('none', ['low'])).toBe('low')
  })

  it('never lets none outrank a real level', () => {
    expect(preselectedEffort(undefined, ['none', 'low', 'high'])).toBe('high')
  })
})