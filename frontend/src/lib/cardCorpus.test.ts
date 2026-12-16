import { describe, expect, it } from 'vitest'

// The engine's structured card-facts corpus (pkg/tool TestCardCorpus, plan
// 521A): every family's CardFacts document, the same file the gateway sends
// as card_facts and the page renders from (plan 521E).
import factsCorpus from '../../../pkg/tool/testdata/card_facts_corpus.json'

import { toCamelCase } from '@/lib/case'
import { cardFactsFrom, toolStepFromPayload, toolStepFromRow, type CardFacts } from '@/composables/useChatStream'

describe('the card facts corpus the engine and the web share', () => {
  for (const [name, entryRaw] of Object.entries(factsCorpus as Record<string, Record<string, unknown>>)) {
    it(`projects ${name} through the live payload and the stored row`, () => {
      // The wire shape: the gateway sends snake_case and the page camel-cases
      // every payload deeply — the live event and the history row alike.
      const facts = toCamelCase(entryRaw) as unknown as CardFacts
      const live = toolStepFromPayload(
        toCamelCase({ step_id: `corpus-${name}`, tool_name: entryRaw.tool, card_facts: entryRaw }) as Record<string, unknown>,
        true,
        'corpus-fallback',
      )
      expect(live.stepId).toBe(`corpus-${name}`)
      expect(live.cardFacts, `${name}: the live payload's facts ride the step`).toEqual(facts)
      expect(live.cardFacts?.v).toBe(1)
      expect(live.cardFacts?.tool).toBe(entryRaw.tool)

      const row = toolStepFromRow({ toolStepId: `corpus-${name}`, partsJson: '[]', cardFacts: facts })
      expect(row.cardFacts, `${name}: the stored row's facts ride the step`).toEqual(facts)
    })
  }

  it('reads no facts from a document it cannot trust', () => {
    expect(cardFactsFrom(undefined)).toBeUndefined()
    expect(cardFactsFrom(null)).toBeUndefined()
    expect(cardFactsFrom('{"v":1,"tool":"shell"}'), 'a stringified document is never facts').toBeUndefined()
    expect(cardFactsFrom({ v: 2, tool: 'shell' }), 'an unknown version is no facts').toBeUndefined()
    expect(cardFactsFrom({ v: 1 }), 'facts that name no tool are no facts').toBeUndefined()
    expect(cardFactsFrom({ v: 1, tool: 'shell' })?.tool).toBe('shell')
  })
})
