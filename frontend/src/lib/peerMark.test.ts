import { afterAll, describe, expect, it } from 'vitest'

import { peerKindLabel } from './peerMark'
import { setLocale, t } from '@/locales'

/**
 * The engine's kinds as the drawer names them (plan 464 added the VS Code one):
 * a card that printed the protocol string would be the only place in the
 * interface speaking English to a Chinese reader, and an unknown kind still
 * reads as itself rather than as an empty label.
 */
describe('peerKindLabel', () => {
  afterAll(() => setLocale('en'))

  it('names a VS Code conversation in both languages', () => {
    setLocale('zh')
    expect(peerKindLabel('vscode conversation', t)).toBe('VS Code 会话')
    setLocale('en')
    expect(peerKindLabel('vscode conversation', t)).toBe('VS Code session')
  })

  it('keeps the four older kinds', () => {
    setLocale('zh')
    expect(peerKindLabel('terminal', t)).toBe('终端')
    expect(peerKindLabel('gateway conversation', t)).toBe('网页会话')
    expect(peerKindLabel('subagent in another process', t)).toBe('子代理')
    expect(peerKindLabel('agent session', t)).toBe('代理会话')
    setLocale('en')
    expect(peerKindLabel('terminal', t)).toBe('Terminal')
    expect(peerKindLabel('gateway conversation', t)).toBe('Web session')
    expect(peerKindLabel('subagent in another process', t)).toBe('Subagent')
    expect(peerKindLabel('agent session', t)).toBe('Agent session')
  })

  it('draws a kind the table does not name as itself', () => {
    setLocale('zh')
    expect(peerKindLabel('shell session', t)).toBe('shell session')
    expect(peerKindLabel('', t)).toBe('')
  })
})