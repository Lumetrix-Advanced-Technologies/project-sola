import { describe, expect, it } from 'vitest'
import { cleanup, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AdvancePayment } from '@owletly/sdk/modules/shield'
import type { AttemptDetail } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { AdvanceCard, advanceHeld, advanceRefundsManually, advanceWallet, humanizeCode, refundDueText, refundOverdue, refundOwed, refundedNow } from './Panels'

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
    // BUG-1052: the SDK types the payments rail's '' and the card providers, so these compile without casts
    expect(advanceWallet(adv({ provider: '' }))).toBe('Wallet not chosen yet')
    expect(advanceWallet(adv({ provider: 'bkash' }))).toBe('bKash')
    expect(advanceWallet(adv({ provider: 'sslcommerz' }))).toBe('Card (SSLCommerz)')
    expect(advanceWallet(adv({ provider: 'stripe' }))).toBe('Card (Stripe)')
    expect(advanceWallet(adv({ provider: 'newpay' }))).toBe('newpay')
    expect(advanceWallet(adv({ provider: 'constructor' }))).toBe('constructor')
    expect(advanceRefundsManually(adv())).toBe(true)
    expect(advanceRefundsManually(adv({ provider: 'bkash' }))).toBe(false)
    expect(advanceRefundsManually({ ...adv({ provider: 'bkash' }), refund_mode: 'manual' } as AdvancePayment)).toBe(true)
    expect(refundDueText('order cancelled: out of stock')).toBe('order cancelled: out of stock')
    expect(refundDueText('order_cancelled')).toBe('order cancelled')
    expect(humanizeCode('insufficient_balance')).toBe('Insufficient balance')
  })

  it('shows the payments attempt: provider, status, TEST mode and a manual Nagad refund waiting', async () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: attempt } : undefined)])
    renderAt(<AdvanceCard payment={adv({ refund_due_at: '2099-12-05T00:00:00Z', refund_due_reason: 'order cancelled: out of stock' })} canRefund />, {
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

  // BUG-0503: a deadline that passed with the money still held is not a passive "due by" line
  it('says when a refund is overdue', () => {
    const now = Date.parse('2026-12-06T00:00:00Z')
    expect(refundOverdue(adv({ refund_due_at: '2026-12-05T00:00:00Z' }), now)).toBe(true)
    expect(refundOverdue(adv({ refund_due_at: '2026-12-07T00:00:00Z' }), now)).toBe(false)
    expect(refundOverdue(adv(), now)).toBe(false)
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: attempt } : undefined)])
    renderAt(<AdvanceCard payment={adv({ refund_due_at: '2020-12-05T00:00:00Z', refund_due_reason: 'order cancelled: out of stock' })} canRefund />, {
      path: '/shield/verification',
      client,
      roles: ['owner'],
    })
    expect(screen.getByText(/Refund overdue since/)).toHaveTextContent(/Refund it now/)
    expect(screen.queryByText(/Refund due by/)).toBeNull()
  })

  // BUG-0503 review: a legacy wallet refund left refund_due_at on an advance refunded in full; the money held decides
  it('says nothing is owed once the advance is refunded in full, whatever refund_due_at says', () => {
    const now = Date.parse('2026-12-06T00:00:00Z')
    const due = { refund_due_at: '2026-12-05T00:00:00Z', refund_due_reason: 'order cancelled' }
    const full = adv({ ...due, rail: 'wallet', provider: 'bkash', payment_attempt_id: null, status: 'refunded', refunded_amount_minor: 7000 })
    expect(advanceHeld(full)).toBe(0)
    expect(refundOwed(full)).toBe(false)
    expect(refundOverdue(full, now)).toBe(false)
    // refunded before refunded_amount_minor existed: the whole amount
    expect(advanceHeld(adv({ status: 'refunded', refunded_amount_minor: null }))).toBe(0)
    // a partial refund keeps the rest owed
    const part = adv({ ...due, status: 'refunded', refunded_amount_minor: 2000 })
    expect(advanceHeld(part)).toBe(5000)
    expect(refundOverdue(part, now)).toBe(true)
    const { client } = fakeApi([])
    renderAt(<AdvanceCard payment={full} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.queryByText(/Refund overdue/)).toBeNull()
    expect(screen.queryByText(/Refund due by/)).toBeNull()
  })

  // BUG-1015: a partly refunded payments-rail advance is 'refunded' with money held; the card said "Refund it now" but
  // offered the refund only for 'paid'
  it('offers to refund what is still held of a partly refunded advance, and says so in the dialog', async () => {
    const user = userEvent.setup()
    const bkashAttempt = { ...attempt, provider: 'bkash', refunds: [{ ...attempt.refunds[0]!, status: 'succeeded', origin: 'api', amount: { minor: 3200, currency: 'BDT' } }] }
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: bkashAttempt } : undefined)])
    const part = adv({
      provider: 'bkash',
      status: 'refunded',
      amount_minor: 12000,
      paid_amount_minor: 12000,
      refunded_amount_minor: 3200,
      refunded_at: '2026-12-03T00:00:00Z',
      refund_due_at: '2020-12-05T00:00:00Z',
      refund_due_reason: 'order cancelled: out of stock',
    })
    renderAt(<AdvanceCard payment={part} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.getByText(/Refund overdue since/)).toHaveTextContent(/Refund it now: the money goes back/)
    await user.click(screen.getByRole('button', { name: 'Refund to the customer' }))
    const dialog = await screen.findByRole('dialog', { name: 'Refund the advance' })
    expect(within(dialog).getByText(/The customer paid ৳120 by bKash; ৳32 was refunded, ৳88 is still held\./)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Refund ৳88' })).toBeInTheDocument()
  })

  // BUG-1015: shield answers the advance re-read, whose refunded_amount_minor is the running total (৳32 earlier + ৳88
  // now): the toast names this refund, ৳88, not ৳120 — nor, while it is pending, the earlier ৳32
  it('the refund toast names this refund of a partly refunded advance, settled or pending', async () => {
    const part = {
      provider: 'bkash',
      status: 'refunded',
      amount_minor: 12000,
      paid_amount_minor: 12000,
      refunded_amount_minor: 3200,
      refund_due_at: '2099-12-05T00:00:00Z',
      refund_due_reason: 'order cancelled',
    } as const
    for (const [answer, toast] of [
      [{ refunded_amount_minor: 12000, refund_due_at: null, refund_due_reason: null }, "৳88 back to the customer's bKash."],
      [{}, "৳88 on its way back to the customer's bKash."],
    ] as const) {
      const user = userEvent.setup()
      const bodies: unknown[] = []
      const { client } = fakeApi([
        ({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: { ...attempt, provider: 'bkash', refund_mode: 'api', refunds: [] } } : undefined),
        ({ path, method, body }) => {
          if (method !== 'POST' || path !== '/v1/shield/advance-payments/a1/refund') return undefined
          bodies.push(body)
          return { body: { ...adv(part), refund_mode: 'api', ...answer } }
        },
      ])
      renderAt(<AdvanceCard payment={adv(part)} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
      await user.click(screen.getByRole('button', { name: 'Refund to the customer' }))
      const dialog = await screen.findByRole('dialog', { name: 'Refund the advance' })
      await user.type(within(dialog).getByRole('textbox', { name: /Why/ }), 'out of stock')
      await user.click(within(dialog).getByRole('button', { name: 'Refund ৳88' }))
      expect(await screen.findByText('Refund sent')).toBeInTheDocument()
      expect(screen.getByText(toast)).toBeInTheDocument()
      expect(screen.queryByText(/৳120 back|৳32 (on its way )?back/)).toBeNull()
      expect(bodies).toEqual([{ reason: 'out of stock' }])
      cleanup()
    }
  })

  it('works out what one refund gave back from the money held before and after (BUG-1015)', () => {
    const paid = { status: 'paid', paid_amount_minor: 12000, refunded_amount_minor: null } as const
    const part = { status: 'refunded', paid_amount_minor: 12000, refunded_amount_minor: 3200 } as const
    // the rest of a partly refunded advance: the running total went 3200 → 12000
    expect(refundedNow(part, { ...part, refunded_amount_minor: 12000 }, 8800)).toEqual({ minor: 8800, settled: true })
    // a first refund in part, and the whole advance
    expect(refundedNow(paid, { ...part, refunded_amount_minor: 5000 }, 5000)).toEqual({ minor: 5000, settled: true })
    expect(refundedNow(paid, { ...paid, status: 'refunded', refunded_amount_minor: 12000 }, 12000)).toEqual({ minor: 12000, settled: true })
    // the wallet refunded less than asked: its figure
    expect(refundedNow(paid, { ...part, refunded_amount_minor: 4000 }, 5000)).toEqual({ minor: 4000, settled: true })
    // pending at the provider: nothing taken off yet, the amount asked
    expect(refundedNow(part, part, 8800)).toEqual({ minor: 8800, settled: false })
    expect(refundedNow(paid, paid, 12000)).toEqual({ minor: 12000, settled: false })
    // the card's copy missed an earlier refund that settled meanwhile: never more than was asked
    expect(refundedNow(paid, { ...part, refunded_amount_minor: 9000 }, 6000)).toEqual({ minor: 6000, settled: true })
  })

  it('offers no refund once nothing is held, nor for a legacy wallet advance refunded in part (BUG-1015)', () => {
    const due = { refund_due_at: '2020-12-05T00:00:00Z', refund_due_reason: 'order cancelled' }
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: { ...attempt, refunds: [] } } : undefined)])
    renderAt(<AdvanceCard payment={adv({ ...due, provider: 'bkash', status: 'refunded', refunded_amount_minor: 7000 })} canRefund />, { path: '/', client, roles: ['owner'] })
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
    cleanup()
    // the wallet rail refunds a 'paid' advance only: the rest is refunded from the merchant panel, and the card says so
    const wallet = adv({ ...due, rail: 'wallet', provider: 'bkash', payment_attempt_id: null, status: 'refunded', paid_amount_minor: 7000, refunded_amount_minor: 2000 })
    renderAt(<AdvanceCard payment={wallet} canRefund />, { path: '/', client: fakeApi([]).client, roles: ['owner'] })
    expect(screen.getByText(/Refund overdue since/)).toHaveTextContent(/Refund it now from your bKash merchant panel to the customer’s same account \(Owletly cannot refund it\)/)
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
  })

  it('a legacy wallet advance says so and fetches nothing from payments', () => {
    const { client, calls } = fakeApi([])
    renderAt(<AdvanceCard payment={adv({ rail: 'wallet', provider: 'bkash', payment_attempt_id: null })} canRefund={false} />, { path: '/', client, roles: ['owner'] })
    expect(screen.getByText(/earlier wallet connection/)).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Open in Payments' })).toBeNull()
    expect(calls).toHaveLength(0)
  })
})
