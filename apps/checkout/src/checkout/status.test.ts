import { describe, expect, it } from 'vitest'
import { advanceNotice } from './status'
import { STATUS_COPY } from './statusCopy'

// BUG-0563: between shield's advance decision and its request job the status answers pay_advance without a link; the
// page called that "expired" although it only had to wait for the link
describe('the advance fee on the status page', () => {
  it('waits for the link instead of calling it expired', () => {
    expect(advanceNotice({ type: 'pay_advance' })).toBe('preparing')
    expect(advanceNotice({ type: 'pay_advance', payment_url: 'https://pay.example.test/o/tok' })).toBe('pay')
    expect(advanceNotice({ type: 'advance_expired' })).toBe('expired')
    expect(advanceNotice({ type: 'none' })).toBeNull()
    expect(advanceNotice({ type: 'pay_online', payment_url: 'https://pay.example.test/x' })).toBeNull()
    expect(advanceNotice(undefined)).toBeNull()
  })
  it('has the waiting and expired words in English and Bengali', () => {
    for (const lang of ['en', 'bn'] as const) {
      const t = STATUS_COPY[lang]
      expect(t.payPreparing).toBeTruthy()
      expect(t.payPreparing).not.toBe(t.payExpired)
      expect(t.payExpiredTitle).toBeTruthy()
    }
  })
})
