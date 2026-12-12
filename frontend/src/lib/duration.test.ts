import { describe, expect, it } from 'vitest'
import { formatElapsedMs, formatElapsedSeconds, formatToolDurationMs } from '@/lib/duration'

describe('formatElapsedSeconds', () => {
  it('reads an elapsed time the one way every surface reads it', () => {
    expect(formatElapsedSeconds(42)).toBe('42s')
    expect(formatElapsedSeconds(90)).toBe('1m 30s')
    expect(formatElapsedSeconds(543)).toBe('9m 03s')
    expect(formatElapsedSeconds(3600)).toBe('1h 00m 00s')
    expect(formatElapsedSeconds(8 * 3600 + 32 * 60 + 48)).toBe('8h 32m 48s')
  })

  it('never reads a negative or a fractional duration', () => {
    expect(formatElapsedSeconds(-5)).toBe('0s')
    expect(formatElapsedSeconds(9.9)).toBe('9s')
  })
})

describe('formatElapsedMs', () => {
  it('counts whole seconds, the way the terminal counts them', () => {
    expect(formatElapsedMs(0)).toBe('0s')
    expect(formatElapsedMs(1500)).toBe('1s')
    expect(formatElapsedMs(84_300)).toBe('1m 24s')
    expect(formatElapsedMs((8 * 3600 + 32 * 60 + 48) * 1000)).toBe('8h 32m 48s')
  })
})

describe('formatToolDurationMs', () => {
  it('spells the engine\'s card duration, under a minute with its own precision', () => {
    expect(formatToolDurationMs(0)).toBe('')
    expect(formatToolDurationMs(99)).toBe('')
    expect(formatToolDurationMs(100)).toBe('0.1s')
    expect(formatToolDurationMs(1300)).toBe('1.3s')
    expect(formatToolDurationMs(59_000)).toBe('59s')
    expect(formatToolDurationMs(60_000)).toBe('1m 00s')
    expect(formatToolDurationMs((8 * 3600 + 32 * 60 + 48) * 1000)).toBe('8h 32m 48s')
  })
})
