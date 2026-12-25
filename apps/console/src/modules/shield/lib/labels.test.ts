import { describe, expect, it } from 'vitest'
import type { AdvanceRefundOutside } from '@owletly/sdk/modules/shield'
import { ADVANCE_MODE, refundOutsideText } from './labels'

describe('advance modes', () => {
  // BUG-0522: the SDK lacked 'prepayment', and the drawer's fallback called a prepaid order's advance a teammate's amount
  it('names a prepayment as the whole amount due, and every mode in words', () => {
    expect(ADVANCE_MODE.prepayment).toBe('the whole amount due (prepaid order)')
    expect(ADVANCE_MODE.manual).toBe('an amount set by a teammate')
    expect(Object.keys(ADVANCE_MODE).sort()).toEqual(['delivery_charge', 'manual', 'percent', 'prepayment'])
    for (const text of Object.values(ADVANCE_MODE)) expect(text.trim()).not.toBe('')
  })
})

describe('refund outside Owletly', () => {
  const reasons: AdvanceRefundOutside[] = ['no_online_payment', 'refund_window_closed', 'wallet_rest', 'no_refund_api', 'refund_outcome_unknown']

  it('names the wallet and ends in recording the refund, for every reason', () => {
    for (const reason of reasons) {
      const text = refundOutsideText(reason, 'bKash')
      expect(text).toContain('bKash merchant panel')
      expect(text).toMatch(/record/i)
    }
  })

  // BUG-1092: the earlier wallet connection sent the refund and lost bKash's answer, so bKash may already have made it;
  // the default wording ("refund the customer from your bKash merchant panel") would have instructed a second refund
  it('a lost refund answer says to look in the panel first, never to refund outright', () => {
    const text = refundOutsideText('refund_outcome_unknown', 'bKash')
    expect(text).toMatch(/bKash may already have refunded the customer\. Look in your bKash merchant panel first/)
    expect(text).not.toMatch(/refund the customer from/)
    expect(refundOutsideText('no_refund_api', 'Nagad')).toMatch(/refund the customer from your Nagad merchant panel/)
  })
})

// Beta D6 (srs-2.1): the device signal has plain words in both languages, never "fraud" or "fake" about a person.
describe('the device-reuse reason', () => {
  it('is named and explained without accusing the customer', async () => {
    const { REASON, reasonLabel } = await import('./labels')
    expect(REASON.DEVICE_REUSE.label).toBe('One device, many numbers')
    expect(REASON.DEVICE_REUSE.bn).not.toBe('')
    expect(REASON.DEVICE_REUSE.explain).not.toMatch(/fraud|fake/i)
    expect(reasonLabel('DEVICE_REUSE')).toBe('One device, many numbers')
  })
})
