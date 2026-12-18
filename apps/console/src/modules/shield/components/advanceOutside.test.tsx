import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import type { AdvancePayment } from '@owletly/sdk/modules/shield'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { AdvanceCard } from './Panels'

const adv = (over: Partial<AdvancePayment> = {}): AdvancePayment =>
  ({
    id: 'a1',
    verification_id: 'v1',
    order_id: 'o1',
    attempt: 1,
    rail: 'payments',
    provider: 'bkash',
    payment_attempt_id: null,
    refund_due_at: null,
    refund_due_reason: null,
    amount_minor: 6000,
    currency: 'BDT',
    mode: 'delivery_charge',
    status: 'paid',
    paid_amount_minor: 6000,
    trx_id: 'SEEDTRX1A2B3C4D5E6F',
    unallocated: false,
    expires_at: '2026-12-03T00:00:00Z',
    paid_at: '2026-12-02T00:00:00Z',
    created_at: '2026-12-02T00:00:00Z',
    updated_at: '2026-12-02T00:00:00Z',
    ...over,
  }) as AdvancePayment

// BUG-0523: the demo seed's paid advances have no payments attempt (no provider knows them), and shield answers a
// refund with 422 refund_outside_owletly. The card says where to refund instead of offering a refund that fails.
describe('advance paid without a payments attempt', () => {
  it('sends the merchant to the wallet merchant panel and offers no refund', () => {
    const { client } = fakeApi([])
    renderAt(<AdvanceCard payment={adv()} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.getByText(/Recorded without an online payment in Owletly: refund the customer from your bKash merchant panel/)).toBeInTheDocument()
    expect(screen.queryByText(/Collected through Payments/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
  })

  it('keeps the refund for an advance paid through a payments attempt', () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: { id: 'pa1', refunds: [], disputes: [], webhooks: [] } } : undefined)])
    renderAt(<AdvanceCard payment={adv({ payment_attempt_id: 'pa1' })} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.getByText(/Collected through Payments/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Refund to the customer' })).toBeInTheDocument()
  })
})
