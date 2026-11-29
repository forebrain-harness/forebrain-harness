import { describe, expect, it } from 'vitest'
import { baseName, targetFromFolder } from './projectTarget'

describe('projectTarget path handling', () => {
  it('names a posix folder by its last segment', () => {
    expect(baseName('/ws/repo')).toBe('repo')
    expect(targetFromFolder('/ws/repo').name).toBe('repo')
  })

  it('names a windows folder by its last segment when only backslashes are used', () => {
    expect(baseName('C:\\work\\repo\\')).toBe('repo')
    expect(targetFromFolder('C:\\work\\repo').name).toBe('repo')
  })

  it('splits a mixed-separator path by the forward slash, not the backslash', () => {
    expect(baseName('C:/work\\repo')).toBe('work\\repo')
  })
})
