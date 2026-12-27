import { describe, expect, it } from 'vitest'

import { MEMORY_NOTE_DIR, memoryNotePath, nextFreeNotePath } from './memoryNotePath'

/**
 * The path a New note entry writes (`extensions/ad_hoc/notes/<stamp>-<slug>.md`),
 * shared with plan 587's Go test vectors: the slug is `noteSlugProblem`'s, the
 * stamp is `StampNoteFilename`'s — UTC, no colon, no dot.
 */
const at = new Date('2026-01-02T03:04:05Z')

describe('memoryNotePath', () => {
  it("builds the library's note path out of the title", () => {
    const free = () => false
    expect(memoryNotePath('Deploy freeze', at, free)).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze.md`)
    expect(memoryNotePath('Queue & drain!', at, free)).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-queue-drain.md`)
    expect(memoryNotePath('A/B', at, free)).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-a-b.md`)
  })

  it('falls back to `note` when the title leaves no slug, and never stamps a colon or dot', () => {
    const path = memoryNotePath('部署冻结', at, () => false) as string
    expect(path).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-note.md`)
    expect(path.slice(MEMORY_NOTE_DIR.length + 1)).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-[a-z0-9-]+\.md$/)
  })

  it('cuts a long title to the 80-byte slug, without a trailing hyphen', () => {
    const long = 'a'.repeat(100)
    const path = memoryNotePath(long, at, () => false) as string
    const name = path.slice(MEMORY_NOTE_DIR.length + 1, -3)
    const slug = name.slice('2026-01-02T03-04-05-'.length)
    expect(slug.length).toBe(80)
    expect(slug).not.toMatch(/-$/)
    expect(slug).toBe('a'.repeat(80))
  })

  it('cuts a title whose 80th byte is a hyphen to one that does not end in one', () => {
    // 40 words of `ab ` fill 120 characters; the 80th byte lands on a hyphen.
    const path = memoryNotePath('ab '.repeat(40), at, () => false) as string
    const slug = path.slice(MEMORY_NOTE_DIR.length + 1 + '2026-01-02T03-04-05-'.length, -3)
    expect(slug.length).toBeLessThanOrEqual(80)
    expect(slug).not.toMatch(/-$/)
  })

  it('walks -2, -3 past a collision, keeping the slug within the byte limit', () => {
    const taken = new Set([`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze.md`, `${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze-2.md`])
    const path = memoryNotePath('Deploy freeze', at, (candidate) => taken.has(candidate)) as string
    expect(path).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze-3.md`)
  })

  it('shrinks the slug before the suffix so the slug part stays within 80 bytes', () => {
    const base = 'a'.repeat(80)
    const taken = new Set([`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-${base}.md`])
    const path = memoryNotePath('a'.repeat(100), at, (candidate) => taken.has(candidate)) as string
    // `-2` costs two bytes, so the slug gives two back: 78 + 2 is exactly 80.
    expect(path).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-${'a'.repeat(78)}-2.md`)
  })

  it('awaits a read-backed check, so the pages never pass a constant answer', async () => {
    const taken = new Set([`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze.md`])
    const path = await nextFreeNotePath('Deploy freeze', at, async (candidate) => taken.has(candidate))
    expect(path).toBe(`${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze-2.md`)
    expect(await nextFreeNotePath('Deploy freeze', at, async () => false)).toBe(
      `${MEMORY_NOTE_DIR}/2026-01-02T03-04-05-deploy-freeze.md`,
    )
  })
})
