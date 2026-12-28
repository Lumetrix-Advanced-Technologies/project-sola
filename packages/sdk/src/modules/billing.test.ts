import { describe, expect, it, vi } from 'vitest'
import { createClient } from '../client'
import { BILLING_CARD_CONTINGENCY_FLAG, aiChatsFor, billing, billingKeys, cardOffered, confirmationLink, conversationLabel, currentModules, currentTiers, isModular, packRefundable, tierOfItem, tokenState, usablePayProviders } from './billing'
import type { CardContingency, PayProvider, Plan, TokenLedgerRow } from './billing'
import { HOLDER_ACCOUNTS, RAIL_ACCOUNTS, isRevenueHolder, ops, type RevenueParams, type TaxSummaryParams } from './ops'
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
      name, label: name, label_bn: name, account_label: name, holder_entity: 'Lumetrix · Owletly team',
      default: def, enabled: usable, ready: true, usable, mode: 'simulator',
    })
    expect(usablePayProviders({ pay_providers: [p('nagad', true), p('bkash', true, true)] }).map((x) => x.name)).toEqual(['bkash', 'nagad'])
    expect(usablePayProviders({ pay_providers: [p('bkash', false, true), p('nagad', true)] }).map((x) => x.name)).toEqual(['nagad'])
    expect(usablePayProviders({})).toEqual([])
  })
})

describe('revenue levels: accounts, rails and the one holder (ADR-0028)', () => {
  it('maps every settlement account to Lumetrix and every rail to its accounts', () => {
    expect(HOLDER_ACCOUNTS.lumetrix).toEqual(['bkash', 'nagad', 'stripe'])
    expect(RAIL_ACCOUNTS.bkash).toEqual(['bkash', 'nagad'])
    expect(RAIL_ACCOUNTS.stripe).toEqual(['stripe'])
    expect(isRevenueHolder('lumetrix')).toBe(true)
    expect(isRevenueHolder('acme')).toBe(false) // the holder D-1675 removed, or any other id: servers answer such a ?holder with 400
    expect(isRevenueHolder('bkash')).toBe(false) // a pre-2026-12-02 server's account id
  })

  it('types the legacy ?holder=<account id> filter the same way on the revenue and the tax-summary queries', () => {
    // the server reads any of the three settlement accounts as the account filter (contracts.HolderOfAccount), so
    // both query types accept Nagad too; a typo in either would fail this file's typecheck
    const legacy: Array<[RevenueParams['holder'], TaxSummaryParams['holder']]> = [
      ['bkash', 'bkash'],
      ['nagad', 'nagad'],
      ['stripe', 'stripe'],
      ['lumetrix', 'lumetrix'],
    ]
    expect(legacy.every(([r, t]) => r === t)).toBe(true)
    expect(legacy.map(([r]) => r).filter((h) => h !== 'lumetrix')).toEqual(HOLDER_ACCOUNTS.lumetrix)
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
      issuer: 'Lumetrix · Owletly team', holder: 'lumetrix', ready: true, mode: 'simulator', notice: 'n', notice_bn: 'n',
    }
    expect(cardOffered({ card_contingency: cc })).toBe(true)
    expect(cardOffered({ card_contingency: { ...cc, ready: false, reason: 'credentials_missing' } })).toBe(false)
    expect(cardOffered({ card_contingency: { ...cc, offered: false, active: true, reason: 'contingency_off' } })).toBe(false)
    expect(cardOffered({})).toBe(false) // dormant: the field is absent
    const plan = { code: 'growth', card: { provider: 'stripe', amount: { minor: 3900, currency: 'USD' }, interval: 'month', placeholder: true,
      tax_inclusive: false, issuer: 'Lumetrix · Owletly team', tax_review_required: true } } as unknown as Plan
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

describe('per-module billing (2026-12-07: B-10, NEW-7, P2-05, P2-09)', () => {
  it('chooses modules, quotes and reads the catalogue', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.setModules(c, { modules: ['closer', 'shield'], switch_off: ['edu'], provider: 'nagad' })
    await billing.quote(c, { modules: ['closer'], interval: 'year' })
    await billing.getCatalog(c)
    await billing.listRefunds(c).catch(() => undefined)
    const [set, quote, cat, refunds] = m.calls
    expect(set!.url).toBe('https://api.test/v1/billing/subscription/modules')
    expect(set!.init.method).toBe('POST')
    expect(bodyOf(set!)).toEqual({ modules: ['closer', 'shield'], switch_off: ['edu'], provider: 'nagad' })
    expect((set!.init.headers as Record<string, string>)['Idempotency-Key']).toBeTruthy()
    expect(quote!.url).toBe('https://api.test/v1/billing/quote')
    expect(bodyOf(quote!)).toEqual({ modules: ['closer'], interval: 'year' })
    expect(cat!.url).toBe('https://api.test/v1/billing/catalog')
    expect(refunds!.url).toBe('https://api.test/v1/billing/refunds')
  })

  it('quotes and buys modules by card and reads the usage (2026-12-11)', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.quote(c, { modules: ['shield'], provider: 'stripe' })
    await billing.setModules(c, { modules: ['shield'], provider: 'stripe' })
    await billing.getUsage(c)
    const [quote, set, usage] = m.calls
    expect(bodyOf(quote!)).toEqual({ modules: ['shield'], provider: 'stripe' })
    expect(bodyOf(set!)).toEqual({ modules: ['shield'], provider: 'stripe' })
    expect(usage!.url).toBe('https://api.test/v1/billing/usage')
    expect(usage!.init.method ?? 'GET').toBe('GET')
    expect(billingKeys.usage()).toEqual(['billing', 'usage'])
  })

  it('reads the public pricing page without credentials', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.publicCatalog(c, { country: 'AU' })
    await billing.publicQuote(c, { modules: ['shield'], country: 'BD' })
    const [cat, quote] = m.calls
    expect(cat!.url).toBe('https://api.test/public/v1/billing/catalog?country=AU')
    expect((cat!.init.headers as Record<string, string>).Authorization).toBeUndefined()
    expect(quote!.url).toBe('https://api.test/public/v1/billing/quote')
    expect(bodyOf(quote!)).toEqual({ modules: ['shield'], country: 'BD' })
    expect((quote!.init.headers as Record<string, string>).Authorization).toBeUndefined()
  })

  it('reads the public catalogue with a simple request (no preflight), which is what its "*" answer covers', async () => {
    // owletly-core answers GET /public/v1/billing/catalog with "Access-Control-Allow-Origin: *" (httpx.AnyOrigin) but
    // has no OPTIONS route for it: a header outside the Fetch safelist would make the browser preflight, and an origin
    // not in OWLETLY_CORS_ORIGINS would then be refused (billing.md §3.11.6)
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.publicCatalog(c, { country: 'AU', currency: 'AUD' })
    const [cat] = m.calls
    expect(cat!.init.method ?? 'GET').toBe('GET')
    expect(Object.keys(cat!.init.headers as Record<string, string>).map((k) => k.toLowerCase())).toEqual(['accept'])
  })

  it('reads the modules of a subscription', () => {
    const items = [
      { code: 'base', status: 'active', unit_amount_minor: 149000, currency: 'BDT', source: 'checkout', added_at: '' },
      { code: 'shield', status: 'removing', unit_amount_minor: 199000, currency: 'BDT', source: 'checkout', added_at: '', remove_at: '' },
      { code: 'connect', status: 'scheduled', unit_amount_minor: 249000, currency: 'BDT', source: 'migration', added_at: '' },
    ] as const
    expect(currentModules({ items: [...items] })).toEqual(['base', 'shield'])
    expect(isModular({ plan: 'modules' })).toBe(true)
    expect(isModular({ plan: 'growth' })).toBe(false)
  })
})

describe('billing: a customer conversation is an auto-reply or an AI chat (founders, 2026-12-12)', () => {
  it('labels each conversation by what it is billed as, never by a per-reply price', () => {
    expect(conversationLabel('auto_reply')).toBe('Auto-reply')
    expect(conversationLabel('ai_chat')).toBe('AI chat')
    expect(conversationLabel('sms')).toBeUndefined()
    expect(conversationLabel(undefined)).toBeUndefined()
    // an upgraded conversation: both rows say it is an AI chat; the difference's row is marked
    const rows: TokenLedgerRow[] = [
      { id: '1', at: '2026-12-12T10:00:00Z', kind: 'settle', action: 'auto_reply', action_id: 'msg:x', tokens: -3, value_minor: 0, actor: 'system', billed: 'ai_chat' },
      { id: '2', at: '2026-12-12T10:05:00Z', kind: 'settle', action: 'ai_chat', action_id: 'msg:x', tokens: -12, value_minor: 0, actor: 'system', billed: 'ai_chat', upgrade: true, reason: 'upgrade from auto_reply' },
    ]
    expect(rows.map((r) => conversationLabel(r.billed))).toEqual(['AI chat', 'AI chat'])
    expect(-rows.reduce((n, r) => n + r.tokens, 0)).toBe(15)
  })
})

describe('billing: action tokens (ADR-0027, 2026-12-11)', () => {
  it('calls the token endpoints and buys a pack with the payer\'s choice', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.getTokens(c)
    await billing.getTokenUsage(c, { from: '2026-12-01', to: '2026-12-11' })
    await billing.getTokenStatement(c, { limit: 50 })
    await billing.buyTokenPack(c, 'pack_5k', { provider: 'nagad' })
    await billing.buyTokenPack(c, 'pack_1k')
    await billing.quote(c, { modules: [], tiers: ['keeper', 'erp'] })
    const [view, usage, statement, buy, buyDefault, quote] = m.calls
    expect(view!.url).toBe('https://api.test/v1/billing/tokens')
    expect(usage!.url).toBe('https://api.test/v1/billing/tokens/usage?from=2026-12-01&to=2026-12-11')
    expect(statement!.url).toBe('https://api.test/v1/billing/tokens/statement?limit=50')
    expect(buy!.url).toBe('https://api.test/v1/billing/tokens/packs/pack_5k/checkout')
    expect(buy!.init.method).toBe('POST')
    expect(bodyOf(buy!)).toEqual({ provider: 'nagad' })
    expect(bodyOf(buyDefault!)).toBeUndefined()
    expect(bodyOf(quote!)).toEqual({ modules: [], tiers: ['keeper', 'erp'] })
    expect(billingKeys.tokens()).toEqual(['billing', 'tokens'])
  })

  it('buys product tiers and refunds an untouched pack (founders\' answers, 2026-12-11)', async () => {
    const m = mockFetch({})
    const c = createClient({ baseUrl: 'https://api.test', getToken: () => 'jwt', fetch: m.fetch })
    await billing.setModules(c, { modules: [], tiers: ['keeper', 'connect_payg'], extra_seats: 2 })
    await billing.requestPackRefund(c, 'b-1', 'bought by mistake')
    await billing.requestPackRefund(c, 'b/2')
    const [buy, refund, bare] = m.calls
    expect(buy!.url).toBe('https://api.test/v1/billing/subscription/modules')
    expect(bodyOf(buy!)).toEqual({ modules: [], tiers: ['keeper', 'connect_payg'], extra_seats: 2 })
    expect(refund!.url).toBe('https://api.test/v1/billing/tokens/buckets/b-1/refund')
    expect(refund!.init.method).toBe('POST')
    expect(bodyOf(refund!)).toEqual({ reason: 'bought by mistake' })
    expect(bare!.url).toBe('https://api.test/v1/billing/tokens/buckets/b%2F2/refund')
    expect(bodyOf(bare!)).toBeUndefined()
  })

  it('reads tier items and refundable packs', () => {
    expect(tierOfItem('tier_keeper_pro')).toBe('keeper_pro')
    expect(tierOfItem('closer')).toBeUndefined()
    const items = [
      { code: 'tier_keeper', status: 'active' as const, unit_amount_minor: 129_000, currency: 'BDT' as const, source: 'checkout' as const, added_at: '' },
      { code: 'tier_extra_seat', status: 'removing' as const, unit_amount_minor: 38_000, currency: 'BDT' as const, source: 'checkout' as const, added_at: '', quantity: 2 },
      { code: 'tier_erp', status: 'scheduled' as const, unit_amount_minor: 99_000, currency: 'BDT' as const, source: 'checkout' as const, added_at: '' },
    ]
    expect(currentTiers({ items })).toEqual(['keeper', 'extra_seat'])
    const now = new Date('2026-12-14T00:00:00Z')
    expect(packRefundable({ source: 'pack', state: 'open', refundable_until: '2026-12-15T18:00:00Z' }, now)).toBe(true)
    expect(packRefundable({ source: 'pack', state: 'open', refundable_until: '2026-12-13T18:00:00Z' }, now)).toBe(false)
    expect(packRefundable({ source: 'pack', state: 'refunded', refundable_until: '2026-12-15T18:00:00Z' }, now)).toBe(false)
    expect(packRefundable({ source: 'plan', state: 'open' }, now)).toBe(false)
  })

  it('reads a balance as AI chats and a state', () => {
    expect(aiChatsFor(1_500)).toBe(100)
    expect(aiChatsFor(-5)).toBe(0)
    expect(tokenState({ low: true, empty: true })).toBe('empty')
    expect(tokenState({ low: true, empty: false })).toBe('low')
    expect(tokenState({ low: false, empty: false })).toBe('ok')
  })
})
