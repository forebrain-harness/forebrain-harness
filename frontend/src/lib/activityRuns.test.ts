import { describe, expect, it } from 'vitest'

import { blockOnActivityLine, foldTurnSegments, groupActivityRuns } from './activityRuns'

describe('groupActivityRuns', () => {
  it('groups consecutive on-line blocks into one run', () => {
    const blocks = [
      { kind: 'thinking' },
      { kind: 'assistant' },
      { kind: 'tool' },
      { kind: 'tool' },
    ]
    expect(groupActivityRuns(blocks, blockOnActivityLine)).toEqual([
      { line: true, items: blocks },
    ])
  })

  it('breaks the line at a block that is not part of it, keeping the order', () => {
    const blocks = [
      { kind: 'assistant' },
      { kind: 'tool' },
      { kind: 'compaction' },
      { kind: 'tool' },
      { kind: 'error' },
      { kind: 'thinking' },
    ]
    expect(groupActivityRuns(blocks, blockOnActivityLine)).toEqual([
      { line: true, items: [{ kind: 'assistant' }, { kind: 'tool' }] },
      { line: false, item: { kind: 'compaction' } },
      { line: true, items: [{ kind: 'tool' }] },
      { line: false, item: { kind: 'error' } },
      { line: true, items: [{ kind: 'thinking' }] },
    ])
  })

  it('carries an empty list through', () => {
    expect(groupActivityRuns([], blockOnActivityLine)).toEqual([])
  })
})

describe('foldTurnSegments', () => {
  const fold = (blocks: { kind: string }[], rules?: Parameters<typeof foldTurnSegments>[1]) =>
    foldTurnSegments(groupActivityRuns(blocks, blockOnActivityLine), rules)

  it('folds a whole turn behind one header and lifts the last answer out', () => {
    const said = { kind: 'assistant', text: '先扫一遍' }
    const answer = { kind: 'assistant', text: '删完了' }
    const blocks = [
      { kind: 'thinking' },
      { kind: 'tool' },
      said,
      { kind: 'tool' },
      { kind: 'plan' },
      answer,
    ]
    const segments = fold(blocks)
    expect(segments).toHaveLength(2)
    expect(segments[0]).toMatchObject({ kind: 'fold', steps: 4, answer })
    expect(segments[1]).toEqual({ kind: 'answer', block: answer })
    // The runs stay whole: the answer is named, not removed, so every block
    // keeps the index its persisted fold state was written under.
    const first = segments[0] as Extract<ReturnType<typeof foldTurnSegments>[number], { kind: 'fold' }>
    expect(first.runs[0]).toEqual({ line: true, items: blocks })
  })

  it('draws no fold for a turn that only spoke', () => {
    const answer = { kind: 'assistant', text: '两者差别在权重' }
    expect(fold([answer])).toEqual([{ kind: 'answer', block: answer }])
  })

  it('draws a fold with no answer when the turn ended on work', () => {
    const segments = fold([{ kind: 'thinking' }, { kind: 'tool' }])
    expect(segments).toHaveLength(1)
    expect(segments[0]).toMatchObject({ kind: 'fold', steps: 2, answer: null })
  })

  it('leaves the lifecycle cards where they were, breaking the fold', () => {
    const blocks = [
      { kind: 'tool' },
      { kind: 'compaction' },
      { kind: 'tool' },
      { kind: 'assistant' },
    ]
    const segments = fold(blocks)
    expect(segments.map((s) => s.kind)).toEqual(['fold', 'card', 'fold', 'answer'])
    expect(segments[1]).toEqual({ kind: 'card', run: { line: false, item: { kind: 'compaction' } } })
  })

  it('carries an empty turn through', () => {
    expect(fold([])).toEqual([])
  })

  it('takes the answer rule the surface gives it', () => {
    const letter = { kind: 'letter' }
    const blocks = [letter, { kind: 'tool' }]
    // A subagent's transcript hangs its letters on the line too, so it groups
    // with its own predicate before folding.
    const runs = groupActivityRuns(blocks, (b) => b.kind === 'letter' || blockOnActivityLine(b))
    const segments = foldTurnSegments(runs, { isAnswer: (b) => b.kind === 'letter' })
    expect(segments[0]).toMatchObject({ kind: 'fold', steps: 1, answer: letter })
    expect(segments[1]).toEqual({ kind: 'answer', block: letter })
  })
})

describe('blockOnActivityLine', () => {
  it('hangs the cards of the turn itself on the line and nothing else', () => {
    for (const kind of ['assistant', 'thinking', 'tool', 'subagent', 'plan', 'approval']) {
      expect(blockOnActivityLine({ kind })).toBe(true)
    }
    for (const kind of ['user', 'compaction', 'goal', 'error', 'gate', 'worked', 'prompt']) {
      expect(blockOnActivityLine({ kind })).toBe(false)
    }
  })
})
