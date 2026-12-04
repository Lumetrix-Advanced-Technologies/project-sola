import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { BILLING_CARD_CONTINGENCY_FLAG, billing, cardOffered, confirmationLink, usablePayProviders } from './billing'
import type { CardContingency, PayProvider, Plan } from './billing'
import { HOLDER_ACCOUNTS, isRevenueHolder, ops } from './ops'
import type { ContingencyPanel } from './ops'

type Call = { url: string; init: RequestInit }

function mockFetch(body: unknown) {
  const calls: Call[] = []
  const fn = vi.fn(async (url: RequestInfo | URL, init?: RequestInit) => {
    calls.push({ url: String(url), init: init ?? {} })
    return new Response(JSON.stringify(body), { status: 200, headers: { 'content-type': 'application/json' } })
  })
  return { fetch: fn as unknown as typeof fetch, calls }
}

const bodyOf = (c: Call) => (c.init.body ? JSON.parse(String(c.init.body)) : undefined)

describe('billing: the payer chooses bKash or Nagad (2026-12-02)', () => {
  it('sends the provider choice only when one is made', async () => {
    const m = mockFetch({ invoice: {}, next_action: { type: 'redirect', url: 'https://pay.test' } })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.payInvoice(c, 'inv-1', { provider: 'nagad' })
    await billing.payInvoice(c, 'inv-1')
    await billing.checkout(c, 'closer', { provider: 'bkash' })
    await billing.checkout(c, 'closer')
    await billing.changePlan(c, 'growth', { provider: 'nagad' })
    await billing.checkoutWithTaxProfile(c, 'growth', { legal_name: 'Dhaka Threads' }, { provider: 'nagad' })
    const [pay, payDefault, buy, buyDefault, change, buyTax] = m.calls
    expect(pay!.url).toBe('https://api.test/v1/billing/invoices/inv-1/pay')
    expect(bodyOf(pay!)).toEqual({ provider: 'nagad' })
    expect(bodyOf(payDefault!)).toBeUndefined()
    expect(bodyOf(buy!)).toEqual({ plan_code: 'closer', provider: 'bkash' })
    expect(bodyOf(buyDefault!)).toEqual({ plan_code: 'closer' })
    expect(bodyOf(change!)).toEqual({ plan_code: 'growth', provider: 'nagad' })
    expect(bodyOf(buyTax!)).toEqual({ plan_code: 'growth', tax_profile: { legal_name: 'Dhaka Threads' }, provider: 'nagad' })
    // the provider never leaks into the request options (headers)
    expect((pay!.init.headers as Record<string, string>).provider).toBeUndefined()
  })

  it('shows a pay button per usable provider, default first', () => {
    const p = (name: PayProvider['name'], usable: boolean, def = false): PayProvider => ({
      name, label: name, label_bn: name, account_label: name, holder: 'patihash', holder_entity: 'patiHash · OWLETLY team',
      default: def, enabled: usable, ready: true, usable, mode: 'simulator',
    })
    expect(usablePayProviders({ pay_providers: [p('nagad', true), p('bkash', true, true)] }).map((x) => x.name)).toEqual(['bkash', 'nagad'])
    expect(usablePayProviders({ pay_providers: [p('bkash', false, true), p('nagad', true)] }).map((x) => x.name)).toEqual(['nagad'])
    expect(usablePayProviders({})).toEqual([])
  })
})

describe('revenue levels: accounts and holders', () => {
  it('maps every settlement account to one holder', () => {
    expect(HOLDER_ACCOUNTS.patihash).toEqual(['bkash', 'nagad'])
    expect(HOLDER_ACCOUNTS.lumetrix).toEqual(['stripe'])
    expect(isRevenueHolder('patihash')).toBe(true)
    expect(isRevenueHolder('bkash')).toBe(false) // a pre-2026-12-02 server's account id
  })
})

describe('the Bangladesh card contingency, subscription side (dormant; 2026-12-03)', () => {
  it('names the operator switch', () => {
    expect(BILLING_CARD_CONTINGENCY_FLAG).toBe('billing.bd_card_contingency')
  })

  it('buys a plan by card with provider stripe', async () => {
    const m = mockFetch({ subscription: {}, next_action: { type: 'redirect', url: 'https://checkout.stripe.test' }, scheduled: false })
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.checkoutByCard(c, 'growth')
    await billing.checkout(c, 'growth', { provider: 'stripe' })
    const [byCard, viaCheckout] = m.calls
    expect(byCard!.url).toBe('https://api.test/v1/billing/subscription/checkout')
    expect(bodyOf(byCard!)).toEqual({ plan_code: 'growth', provider: 'stripe' })
    expect(bodyOf(viaCheckout!)).toEqual(bodyOf(byCard!))
  })

  it('offers the card only while the server says so', () => {
    const cc: CardContingency = {
      offered: true, active: false, provider: 'stripe', label: 'Card (Visa / Mastercard)', label_bn: 'কার্ড', currency: 'USD',
      issuer: 'Lumetrix · OWLETLY team', holder: 'lumetrix', ready: true, mode: 'simulator', notice: 'n', notice_bn: 'n',
    }
    expect(cardOffered({ card_contingency: cc })).toBe(true)
    expect(cardOffered({ card_contingency: { ...cc, ready: false, reason: 'credentials_missing' } })).toBe(false)
    expect(cardOffered({ card_contingency: { ...cc, offered: false, active: true, reason: 'contingency_off' } })).toBe(false)
    expect(cardOffered({})).toBe(false) // dormant: the field is absent
    const plan = { code: 'growth', card: { provider: 'stripe', amount: { minor: 3900, currency: 'USD' }, interval: 'month', placeholder: true,
      tax_inclusive: false, issuer: 'Lumetrix · OWLETLY team', tax_review_required: true } } as unknown as Plan
    expect(plan.card?.amount.currency).toBe('USD')
  })

  it('reads the ops contingency panel, for one workspace with an audit reason', async () => {
    const panel = { switches: [], engaged: { shopper: false, subscription: false, killed_global: [] }, counsel: { available: true }, billing: null }
    const m = mockFetch(panel)
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    const got: ContingencyPanel = await ops.paymentsContingency(c, { tenant_id: 't-1', reason: 'INC-0042' })
    await ops.paymentsContingency(c)
    expect(m.calls[0]!.url).toBe('https://api.test/ops/v1/payments/contingency?tenant_id=t-1&reason=INC-0042')
    expect(m.calls[1]!.url).toBe('https://api.test/ops/v1/payments/contingency')
    expect(got.counsel.available).toBe(true)
  })
})

describe('renewals waiting for 3-D Secure (BUG-0567; 2026-12-03)', () => {
  const link = 'https://invoice.stripe.com/i/acct_x/test_1'
  it('offers the confirmation page only while the open invoice waits for it', () => {
    expect(confirmationLink({ status: 'open', action_required: true, action_url: link })).toBe(link)
    expect(confirmationLink({ status: 'paid', action_required: true, action_url: link })).toBeUndefined()
    expect(confirmationLink({ status: 'open', action_required: false })).toBeUndefined()
    expect(confirmationLink({ status: 'open' })).toBeUndefined()
  })
})
