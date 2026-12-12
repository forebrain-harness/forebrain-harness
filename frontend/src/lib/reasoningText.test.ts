import { describe, expect, it } from 'vitest'

import { cleanReasoningText } from './reasoningText'

/** The characters no reader sees, named by their code points. */
const softHyphen = '\u00ad'
const mongolianSeparator = '\u180e'
const zeroWidthSpace = '\u200b'
const wordJoiner = '\u2060'
const byteOrderMark = '\ufeff'
const zeroWidthJoiner = '\u200d'
const zeroWidthNoJoiner = '\u200c'
const leftToRightMark = '\u200e'
const rightToLeftMark = '\u200f'
const functionApply = '\u2061'

describe('cleanReasoningText', () => {
  it('drops the characters no reader sees', () => {
    expect(cleanReasoningText(wordJoiner)).toBe('')
    expect(cleanReasoningText(wordJoiner + wordJoiner)).toBe('')
    expect(cleanReasoningText(zeroWidthSpace)).toBe('')
    expect(cleanReasoningText(byteOrderMark)).toBe('')
    expect(cleanReasoningText(softHyphen)).toBe('')
    expect(cleanReasoningText(mongolianSeparator)).toBe('')
  })

  it('keeps the text around them', () => {
    expect(cleanReasoningText(`I${wordJoiner} think`)).toBe('I think')
    expect(cleanReasoningText('Let me')).toBe('Let me')
    expect(cleanReasoningText('')).toBe('')
  })

  it('keeps the space between two streamed chunks', () => {
    expect(cleanReasoningText(`Let${wordJoiner} me`)).toBe('Let me')
    expect(cleanReasoningText(' ')).toBe(' ')
  })

  it('keeps the characters that carry a meaning of their own', () => {
    // The zero-width joiner and non-joiner, the directional marks and the
    // invisible operators hold emoji and scripts together.
    for (const r of [zeroWidthJoiner, zeroWidthNoJoiner, leftToRightMark, rightToLeftMark, functionApply]) {
      expect(cleanReasoningText(`a${r}b`)).toBe(`a${r}b`)
    }
    const family = '\uD83D\uDC68\u200D\uD83D\uDC69\u200D\uD83D\uDC67'
    expect(cleanReasoningText(family)).toBe(family)
  })

  it('leaves a thinking block with nothing visible empty', () => {
    expect(cleanReasoningText(wordJoiner).trim()).toBe('')
  })
})
