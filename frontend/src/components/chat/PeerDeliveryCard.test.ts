import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'

import { setLocale } from '@/locales'
import PeerDeliveryCard from './PeerDeliveryCard.vue'

// A delivery note's rows, drawn as one line each (plan 200 §3). The states are
// the protocol's, the words are ours, and a state the engine explained further
// says what the engine said (plan 420).
describe('PeerDeliveryCard', () => {
  beforeAll(() => setLocale('en'))
  afterAll(() => setLocale('en'))

  it('names each recipient with its state and the sentence that state carries', () => {
    const wrapper = mount(PeerDeliveryCard, {
      props: {
        receipts: [
          { name: 'builder', status: 'held', mark: 'b1', tone: 1 },
          { name: 'docs-site', status: 'refused', reason: 'unknown agent', mark: 'd2', tone: 2 },
        ],
      },
    })
    expect(wrapper.find('[data-testid="peer-receipt-held"]').text()).toContain('builder')
    expect(wrapper.find('[data-testid="peer-receipt-held"]').text()).toContain('Waiting for release')
    expect(wrapper.find('[data-testid="peer-receipt-held"]').text()).toContain('The other side has not seen it yet')
    expect(wrapper.find('[data-testid="peer-receipt-refused"]').text()).toContain('unknown agent')
    wrapper.unmount()
  })

  // Expired is two cases in one: the note this build wrote says only that the
  // message expired, while a state the protocol reported and this build does not
  // name arrives as an expired row carrying the engine's own sentence. The
  // engine's words are the reader's only account of what happened, so they are
  // what the card shows.
  it('shows the engine’s own sentence for an expired row that carries one', () => {
    const wrapper = mount(PeerDeliveryCard, {
      props: { receipts: [{ name: 'builder', status: 'expired', reason: 'quarantined by the relay', mark: 'b1', tone: 1 }] },
    })
    const row = wrapper.find('[data-testid="peer-receipt-expired"]')
    expect(row.text()).toContain('quarantined by the relay')
    expect(row.text()).not.toContain('Expired with no answer')
    wrapper.unmount()
  })

  it('falls back to the generic sentence for an expired row with no reason', () => {
    const wrapper = mount(PeerDeliveryCard, {
      props: { receipts: [{ name: 'builder', status: 'expired', mark: 'b1', tone: 1 }] },
    })
    expect(wrapper.find('[data-testid="peer-receipt-expired"]').text()).toContain('Expired with no answer')
    wrapper.unmount()
  })
})