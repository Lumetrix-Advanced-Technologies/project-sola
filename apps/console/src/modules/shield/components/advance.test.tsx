import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import type { AdvancePayment } from '@owletly/sdk/modules/shield'
import type { AttemptDetail } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { AdvanceCard, advanceRefundsManually, advanceWallet, humanizeCode, refundDueText } from './Panels'

const adv = (over: Partial<AdvancePayment> = {}): AdvancePayment =>
  ({
    id: 'a1',
    verification_id: 'v1',
    order_id: 'o1',
    attempt: 1,
    rail: 'payments',
    provider: 'nagad',
    payment_attempt_id: 'pa1',
    refund_due_at: null,
    refund_due_reason: null,
    amount_minor: 7000,
    currency: 'BDT',
    mode: 'delivery_charge',
    status: 'paid',
    paid_amount_minor: 7000,
    unallocated: false,
    expires_at: '2026-12-03T00:00:00Z',
    paid_at: '2026-12-02T00:00:00Z',
    created_at: '2026-12-02T00:00:00Z',
    updated_at: '2026-12-02T00:00:00Z',
    ...over,
  }) as AdvancePayment

const attempt = {
  id: 'pa1',
  provider: 'nagad',
  status: 'partially_refunded',
  mode: 'simulator',
  refunds: [{ id: 'r1', status: 'pending', origin: 'manual', amount: { minor: 3000, currency: 'BDT' }, reason: 'cancelled', created_at: '2026-12-02T01:00:00Z' }],
  disputes: [],
  webhooks: [],
} as unknown as AttemptDetail

describe('advance fees through payments (ADR-0021 step 4)', () => {
  it('names the wallet, or says the shopper has not chosen one yet', () => {
    expect(advanceWallet(adv())).toBe('Nagad')
    expect(advanceWallet(adv({ provider: '' as never }))).toBe('Wallet not chosen yet')
    expect(advanceRefundsManually(adv())).toBe(true)
    expect(advanceRefundsManually(adv({ provider: 'bkash' }))).toBe(false)
    expect(advanceRefundsManually({ ...adv({ provider: 'bkash' }), refund_mode: 'manual' } as AdvancePayment)).toBe(true)
    expect(refundDueText('order cancelled: out of stock')).toBe('order cancelled: out of stock')
    expect(refundDueText('order_cancelled')).toBe('order cancelled')
    expect(humanizeCode('insufficient_balance')).toBe('Insufficient balance')
  })

  it('shows the payments attempt: provider, status, TEST mode and a manual Nagad refund waiting', async () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: attempt } : undefined)])
    renderAt(<AdvanceCard payment={adv({ refund_due_at: '2026-12-05T00:00:00Z', refund_due_reason: 'order cancelled: out of stock' })} canRefund />, {
      path: '/shield/verification',
      client,
      roles: ['owner'],
    })
    expect(screen.getByText(/Collected through Payments/)).toBeInTheDocument()
    expect(screen.getByText(/Refund due by/)).toHaveTextContent('order cancelled: out of stock')
    expect(screen.getByRole('link', { name: 'Open in Payments' })).toHaveAttribute('href', '/payments/transactions/pa1')
    const refunds = await screen.findByRole('list', { name: 'Refunds of this payment' })
    expect(within(refunds).getByText(/refund it in the Nagad merchant panel/)).toBeInTheDocument()
  })

  it('a legacy wallet advance says so and fetches nothing from payments', () => {
    const { client, calls } = fakeApi([])
    renderAt(<AdvanceCard payment={adv({ rail: 'wallet', provider: 'bkash', payment_attempt_id: null })} canRefund={false} />, { path: '/', client, roles: ['owner'] })
    expect(screen.getByText(/earlier wallet connection/)).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Open in Payments' })).toBeNull()
    expect(calls).toHaveLength(0)
  })
})
