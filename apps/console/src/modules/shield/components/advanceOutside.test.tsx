import { describe, expect, it } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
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

  // BUG-1021: nothing could record that refund, so the advance stayed paid, the card kept "Refund due/overdue" and the
  // overdue alert fired. The card now records a refund made outside Owletly (amount, the provider's reference, why).
  it('records a refund made outside Owletly', async () => {
    const user = userEvent.setup()
    const due = adv({ refund_outside: 'no_online_payment', refund_due_at: '2020-12-05T00:00:00Z', refund_due_reason: 'order cancelled' })
    const { client, calls } = fakeApi([
      ({ method, path }) =>
        method === 'POST' && path === '/v1/shield/advance-payments/a1/record-refund'
          ? { body: { ...due, status: 'refunded', refunded_amount_minor: 6000, refund_due_at: null, refund_outside: undefined } }
          : undefined,
    ])
    renderAt(<AdvanceCard payment={due} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.getByText(/Refund overdue since/)).toHaveTextContent(/from your bKash merchant panel .* then record the refund here/)
    await user.click(screen.getByRole('button', { name: 'Record refund made outside Owletly' }))
    const dialog = await screen.findByRole('dialog', { name: 'Record a refund made outside Owletly' })
    expect(within(dialog).getByText(/৳60 is still held/)).toBeInTheDocument()
    expect(within(dialog).getByText(/record it there too/)).toBeInTheDocument()
    // the provider's reference is required
    await user.click(within(dialog).getByRole('button', { name: 'Record refund of ৳60' }))
    expect(within(dialog).getByText(/Enter the refund’s transaction ID/)).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
    await user.type(within(dialog).getByLabelText(/bKash refund transaction ID/), 'BKRF1021A')
    await user.type(within(dialog).getByLabelText(/Why/), 'order cancelled, refunded from the bKash panel')
    await user.click(within(dialog).getByRole('button', { name: 'Record refund of ৳60' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/v1/shield/advance-payments/a1/record-refund')
    expect(post.body).toEqual({ reference: 'BKRF1021A', reason: 'order cancelled, refunded from the bKash panel' })
    expect(post.headers['idempotency-key']).toBeTruthy()
  })

  it('records instead of refunding once bKash’s refund window closed, and only with the right to refund', () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: { id: 'pa1', refunds: [], disputes: [], webhooks: [] } } : undefined)])
    const late = adv({ payment_attempt_id: 'pa1', refund_outside: 'refund_window_closed' })
    const { unmount } = renderAt(<AdvanceCard payment={late} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Record refund made outside Owletly' })).toBeInTheDocument()
    unmount()
    renderAt(<AdvanceCard payment={late} canRefund={false} />, { path: '/shield/verification', client, roles: ['viewer'] })
    expect(screen.queryByRole('button', { name: 'Record refund made outside Owletly' })).toBeNull()
  })

  // BUG-1021 review: on the earlier wallet connection Nagad has no refund call and bKash refunds only within 60 days, so
  // the card offered "Refund to the customer" for a refund that fails and nothing to record it with
  it('records a refund of an advance the earlier wallet connection cannot refund, and says why', () => {
    const { client } = fakeApi([])
    const wallet = { rail: 'wallet' as const, payment_attempt_id: null, provider_payment_id: 'SIMPAY-1' }
    const { unmount } = renderAt(<AdvanceCard payment={adv({ ...wallet, provider: 'nagad', refund_outside: 'no_refund_api' })} canRefund />, {
      path: '/shield/verification',
      client,
      roles: ['owner'],
    })
    expect(screen.getByText(/Collected by the earlier wallet connection/)).toBeInTheDocument()
    expect(screen.getByText(/Nagad has no refund call on this connection: refund the customer from your Nagad merchant panel/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Record refund made outside Owletly' })).toBeInTheDocument()
    unmount()
    renderAt(<AdvanceCard payment={adv({ ...wallet, refund_outside: 'refund_window_closed' })} canRefund />, {
      path: '/shield/verification',
      client,
      roles: ['owner'],
    })
    expect(screen.getByText(/bKash refunds a payment only within 60 days of it/)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Record refund made outside Owletly' })).toBeInTheDocument()
  })

  it('keeps the refund for an advance paid through a payments attempt', () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: { id: 'pa1', refunds: [], disputes: [], webhooks: [] } } : undefined)])
    renderAt(<AdvanceCard payment={adv({ payment_attempt_id: 'pa1' })} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.getByText(/Collected through Payments/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Refund to the customer' })).toBeInTheDocument()
  })
})
