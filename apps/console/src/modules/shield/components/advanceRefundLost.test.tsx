import { describe, expect, it } from 'vitest'
import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AdvancePayment } from '@owletly/sdk/modules/shield'
import type { AttemptDetail } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../payments/test/harness'
import { AdvanceCard } from './Panels'

// BUG-1002: a bKash refund whose answer was lost is handed to the merchant as a pending manual refund. bKash may
// already have made it, so the Shield card and the refund's toast say to look in the bKash panel first — never to
// make the refund there outright (a second refund), nor "Refund sent".

const adv = (over: Partial<AdvancePayment> = {}): AdvancePayment =>
  ({
    id: 'a1',
    verification_id: 'v1',
    order_id: 'o1',
    attempt: 1,
    rail: 'payments',
    provider: 'bkash',
    payment_attempt_id: 'pa1',
    refund_due_at: '2099-12-05T00:00:00Z',
    refund_due_reason: 'order cancelled: out of stock',
    amount_minor: 12000,
    currency: 'BDT',
    mode: 'delivery_charge',
    status: 'paid',
    paid_amount_minor: 12000,
    unallocated: false,
    expires_at: '2026-12-03T00:00:00Z',
    paid_at: '2026-12-02T00:00:00Z',
    created_at: '2026-12-02T00:00:00Z',
    updated_at: '2026-12-02T00:00:00Z',
    refund_mode: 'api',
    ...over,
  }) as AdvancePayment

const waiting = { id: 'r1', status: 'pending', origin: 'manual', amount: { minor: 12000, currency: 'BDT' }, reason: 'cancelled', created_at: '2026-12-02T01:00:00Z' }
const attempt = (over: Record<string, unknown> = {}) =>
  ({ id: 'pa1', provider: 'bkash', status: 'captured', mode: 'simulator', refund_mode: 'api', refunds: [waiting], disputes: [], webhooks: [], ...over }) as unknown as AttemptDetail

describe('a refund whose answer was lost (BUG-1002)', () => {
  it('the card says to look in the bKash panel before refunding', async () => {
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: attempt() } : undefined)])
    renderAt(<AdvanceCard payment={adv()} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    const refunds = await screen.findByRole('list', { name: 'Refunds of this payment' })
    expect(within(refunds).getByText(/lost its answer, so it may already be made\. Look for it in the bKash merchant panel before refunding/)).toBeInTheDocument()
    expect(within(refunds).queryByText(/refund it in the bKash merchant panel/)).toBeNull()
  })

  it('a provider without a refund API (Nagad) still says to refund it in its panel', async () => {
    const nagad = attempt({ provider: 'nagad', refund_mode: 'manual' })
    const { client } = fakeApi([({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: nagad } : undefined)])
    renderAt(<AdvanceCard payment={adv({ provider: 'nagad', refund_mode: 'manual' } as Partial<AdvancePayment>)} canRefund />, {
      path: '/shield/verification',
      client,
      roles: ['owner'],
    })
    const refunds = await screen.findByRole('list', { name: 'Refunds of this payment' })
    expect(within(refunds).getByText(/refund it in the Nagad merchant panel, then confirm it in Payments/)).toBeInTheDocument()
    expect(within(refunds).queryByText(/lost its answer/)).toBeNull()
  })

  it('the refund toast says it waits for the merchant, not that it was sent', async () => {
    const user = userEvent.setup()
    const { client } = fakeApi([
      ({ path }) => (path === '/v1/payments/attempts/pa1' ? { body: attempt({ refunds: [] }) } : undefined),
      // shield's answer when payments handed the refund over: the advance still held, the waiting manual refund named
      ({ path, method }) =>
        method === 'POST' && path === '/v1/shield/advance-payments/a1/refund' ? { body: { ...adv(), refund_mode: 'manual', manual_refund_id: 'r1' } } : undefined,
    ])
    renderAt(<AdvanceCard payment={adv()} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    await user.click(screen.getByRole('button', { name: 'Refund to the customer' }))
    const dialog = await screen.findByRole('dialog', { name: 'Refund the advance' })
    await user.type(within(dialog).getByRole('textbox', { name: /Why/ }), 'out of stock')
    await user.click(within(dialog).getByRole('button', { name: 'Refund ৳120' }))
    expect(await screen.findByText('Refund waiting for you')).toBeInTheDocument()
    expect(screen.getByText(/lost its answer, so it may already be made\. Look for it in your bKash merchant panel before refunding/)).toBeInTheDocument()
    expect(screen.queryByText('Refund sent')).toBeNull()
  })
})

// BUG-1092: on the earlier wallet connection shield itself sent the bKash refund and lost the answer. It never sends
// it again (refund_outside: refund_outcome_unknown) and the card says to look in the bKash panel first, then record
// what is found or made there. The default refund_outside wording ("refund the customer from your bKash merchant
// panel") would have instructed exactly the second refund the server refuses.
describe('a wallet-rail refund whose answer was lost (BUG-1092)', () => {
  const lost = () =>
    adv({ rail: 'wallet', payment_attempt_id: null, refund_mode: undefined, refund_outside: 'refund_outcome_unknown', trx_id: 'BKTRX1092' } as Partial<AdvancePayment>)

  it('offers to record, not to refund, and says to look in the bKash panel first', async () => {
    const user = userEvent.setup()
    const { client, calls } = fakeApi([])
    renderAt(<AdvanceCard payment={lost()} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    expect(screen.queryByRole('button', { name: 'Refund to the customer' })).toBeNull()
    expect(screen.getByText(/bKash may already have refunded the customer\. Look in your bKash merchant panel first; record the refund you find or make there\./)).toBeInTheDocument()
    expect(screen.queryByText(/Owletly has no payment to refund/)).toBeNull()
    // the refund clock's line too: look first, not "Refund it from your bKash merchant panel"
    const due = screen.getByText(/Refund due by/)
    expect(due).toHaveTextContent(/bKash may already have refunded it: look in your bKash merchant panel first, then record the refund you find there/)
    expect(due).not.toHaveTextContent(/Refund it from your bKash merchant panel/)
    await user.click(screen.getByRole('button', { name: 'Record refund made outside Owletly' }))
    const dialog = await screen.findByRole('dialog', { name: 'Record a refund made outside Owletly' })
    expect(within(dialog).getByText(/lost its answer, so bKash may already have refunded the customer: look in your bKash merchant panel first/)).toBeInTheDocument()
    expect(within(dialog).queryByText(/refund the customer from your bKash merchant panel to the same account first/)).toBeNull()
    expect(calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('an overdue one still never says to refund it now outright', () => {
    const { client } = fakeApi([])
    const overdue = adv({ ...lost(), refund_due_at: '2020-12-05T00:00:00Z' } as Partial<AdvancePayment>)
    renderAt(<AdvanceCard payment={overdue} canRefund />, { path: '/shield/verification', client, roles: ['owner'] })
    const line = screen.getByText(/Refund overdue since/)
    expect(line).toHaveTextContent(/look in your bKash merchant panel first, then record the refund you find there, or make it there now and record it here/)
    expect(line).not.toHaveTextContent(/Refund it now from your/)
  })
})
