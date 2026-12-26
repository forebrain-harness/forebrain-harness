import { describe, expect, it } from 'vitest'

import { acceptSlash, parseMention, parseSlash, skillChipSpans } from './composerTokens'
// The same table the Go engine resolves against, asserted by
// pkg/turn/composer_tokens_test.go (TestComposerTokenTable). Reading that one
// file here is what makes the two surfaces one contract instead of two
// implementations that happen to agree today.
import tokenCases from '../../../pkg/turn/testdata/composer_tokens.json'
// What completing a slash command does to the draft, asserted against
// turn.AcceptSlash by TestSlashAcceptTable.
import slashAcceptCases from '../../../pkg/turn/testdata/composer_slash_accept.json'

type TokenCase = {
  draft: string
  cursor: number
  kind: '@' | '/'
  ok: boolean
  start: number
  query: string
  at_start: boolean
}

const cases = tokenCases as TokenCase[]

describe('composer token table', () => {
  it('is the shared table', () => {
    expect(cases.length).toBeGreaterThanOrEqual(16)
  })

  it('resolves every case the way the engine does', () => {
    for (const tc of cases) {
      if (tc.kind === '/') {
        const got = parseSlash(tc.draft, tc.cursor)
        expect(got, `slash ${JSON.stringify(tc.draft)}@${tc.cursor}`).toEqual(
          tc.ok ? { query: tc.query, start: tc.start, atStart: tc.at_start } : null,
        )
      } else {
        const got = parseMention(tc.draft, tc.cursor)
        expect(got, `mention ${JSON.stringify(tc.draft)}@${tc.cursor}`).toEqual(
          tc.ok ? { query: tc.query, start: tc.start } : null,
        )
      }
    }
  })

  it('does not treat a mid-word @ as a mention', () => {
    expect(parseMention('foo@bar', 7)).toBeNull()
  })
})

type SlashAcceptCase = {
  draft: string
  start: number
  end: number
  name: string
  want: string
  cursor: number
}

describe('slash accept table', () => {
  it('completes every case the way the engine does', () => {
    const accepts = slashAcceptCases as SlashAcceptCase[]
    expect(accepts.length).toBeGreaterThanOrEqual(8)
    for (const tc of accepts) {
      expect(acceptSlash(tc.draft, tc.start, tc.end, tc.name), `accept ${JSON.stringify(tc.draft)}`).toEqual({
        text: tc.want,
        cursor: tc.cursor,
      })
    }
  })
})

describe('skillChipSpans', () => {
  const canonical: Record<string, string> = { improve: 'improve', audit: 'audit' }
  const resolve = (name: string) => canonical[name]

  it('finds leading and mid-sentence skill tokens in text order', () => {
    const text = '/improve 看下 /audit'
    const spans = skillChipSpans(text, resolve)
    expect(spans.map((s) => s.name)).toEqual(['improve', 'audit'])
    expect(spans[0]).toEqual({ start: 0, end: 8, name: 'improve', raw: '/improve' })
    const auditStart = text.indexOf('/audit')
    expect(spans[1]).toEqual({ start: auditStart, end: auditStart + 6, name: 'audit', raw: '/audit' })
  })

  it('skips unknown skills and keeps known ones around them', () => {
    const spans = skillChipSpans('/nope /improve', resolve)
    expect(spans).toHaveLength(1)
    expect(spans[0].name).toBe('improve')
  })

  it('terminates on punctuation and rejects mid-word slashes', () => {
    const text = '请用 /improve，然后 a/b /improve'
    const spans = skillChipSpans(text, resolve)
    expect(spans.map((s) => s.raw)).toEqual(['/improve', '/improve'])
    for (const s of spans) {
      expect(text.slice(s.start, s.end)).toBe(s.raw)
    }
  })

  it('passes lowercased names to resolve and uses its canonical display name', () => {
    const seen: string[] = []
    const spans = skillChipSpans('/Improve x /improve', (name) => {
      seen.push(name)
      return name === 'improve' ? 'Improve' : undefined
    })
    expect(seen).toEqual(['improve', 'improve'])
    expect(spans.map((s) => s.name)).toEqual(['Improve', 'Improve'])
    expect(spans[0].raw).toBe('/Improve')
  })

  it('treats slashes inside a token as token content, never a second sigil', () => {
    expect(skillChipSpans('/improve/improve', resolve)).toEqual([])
    const seen: string[] = []
    skillChipSpans('/improve/improve', (name) => {
      seen.push(name)
      return undefined
    })
    expect(seen).toEqual(['improve/improve'])
  })

  it('finds tokens across newlines and whitespace with exact raw slices', () => {
    const text = '第一行\n/improve\n第二行 /audit'
    const spans = skillChipSpans(text, resolve)
    expect(spans.map((s) => s.name)).toEqual(['improve', 'audit'])
    for (const s of spans) {
      expect(text.slice(s.start, s.end)).toBe(s.raw)
    }
  })

  it('handles non-BMP code points and bare slashes without splitting surrogates', () => {
    const text = '😀 /improve 😀/audit / \u{10400}x /audit'
    const spans = skillChipSpans(text, (name) => {
      if (name === 'improve' || name === 'audit') return name
      return undefined
    })
    expect(spans.map((s) => s.name)).toEqual(['improve', 'audit'])
    for (const s of spans) {
      expect(text.slice(s.start, s.end)).toBe(s.raw)
    }
  })
})
