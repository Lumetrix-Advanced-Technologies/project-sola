import { describe, expect, it } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AttemptDetail, PaymentRefund } from '@owletly/sdk/modules/payments'
import { fakeApi, renderAt } from '../../../test/harness'
import { RefundDialog } from './RefundDialog'

const money = (minor: number) => ({ minor, currency: 'BDT' })

const attempt = (over: Record<string, unknown> = {}): AttemptDetail =>
  ({
    id: 'a1',
    provider: 'bkash',
    status: 'captured',
    mode: 'simulator',
    amount: money(10000),
    amount_refundable: money(10000),
    refund_mode: 'api',
    refunds: [],
    disputes: [],
    webhooks: [],
    ...over,
  }) as unknown as AttemptDetail

const refund = (over: Partial<PaymentRefund>): PaymentRefund =>
  ({ id: 'r1', attempt_id: 'a1', seq: 1, amount: money(10000), status: 'pending', origin: 'owletly', reason: '', created_at: '', updated_at: '', ...over }) as PaymentRefund

async function refundAll(a: AttemptDetail, answer: PaymentRefund) {
  const user = userEvent.setup()
  const { client } = fakeApi([({ path, method }) => (method === 'POST' && path === '/v1/payments/attempts/a1/refund' ? { body: answer } : undefined)])
  renderAt(<RefundDialog attempt={a} open onClose={() => {}} />, { path: '/payments/transactions/a1', client, roles: ['owner'] })
  await user.click(await screen.findByRole('button', { name: 'Refund ৳100' }))
}

describe('RefundDialog: what the toast says of the answer', () => {
  // BUG-1002: a bKash refund whose answer was lost comes back as a pending MANUAL refund. bKash may already have made
  // it: the toast must say to look in the panel first — not "bKash is processing it", nor to make the refund there
  it('a refund handed back after its answer was lost says to look before refunding', async () => {
    await refundAll(attempt(), refund({ origin: 'manual' }))
    expect(await screen.findByText('Refund of ৳100 waiting for you')).toBeInTheDocument()
    expect(screen.getByText(/lost its answer, so it may already be made\. Look for it in your bKash merchant panel before refunding/)).toBeInTheDocument()
    expect(screen.queryByText(/is processing it/)).toBeNull()
  })

  it('a manual refund on a provider without a refund API says to make it in the panel', async () => {
    await refundAll(attempt({ provider: 'nagad', refund_mode: 'manual' }), refund({ origin: 'manual' }))
    expect(await screen.findByText('Refund of ৳100 recorded')).toBeInTheDocument()
    expect(screen.getByText('Refund it in your Nagad merchant panel, then confirm it below.')).toBeInTheDocument()
    expect(screen.queryByText(/lost its answer/)).toBeNull()
  })

  it('a refund the provider is still processing says so', async () => {
    await refundAll(attempt(), refund({}))
    expect(await screen.findByText('Refund of ৳100 requested')).toBeInTheDocument()
    expect(screen.getByText(/bKash is processing it/)).toBeInTheDocument()
  })
})
