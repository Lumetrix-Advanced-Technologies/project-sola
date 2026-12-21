import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Catalog, Subscription, TokenStatement, TokenUsage, TokensView } from '@owletly/sdk/modules/billing'
import { fakeApi, me, renderAt, type Handler } from '../../payments/test/harness'
import { TokenBanner } from '../components/TokenBanner'
import { Component as Tokens } from './Tokens'
import { Component as Products } from './Products'
import { goTo } from '../lib/queries'
import type * as Queries from '../lib/queries'
import { downloadCsv } from '../../books/lib/csv'
import type * as Csv from '../../books/lib/csv'

vi.mock('../lib/queries', async (orig) => ({ ...(await orig<typeof Queries>()), goTo: vi.fn() }))
vi.mock('../../books/lib/csv', async (orig) => ({ ...(await orig<typeof Csv>()), downloadCsv: vi.fn() }))

const view = (over: Partial<TokensView> = {}): TokensView => ({
  mode: 'shadow',
  balance: { mode: 'shadow', available: 12000, left: 12000, held: 0, debt: 0, allowance: 16500, low_at: 3300, low: false, empty: false },
  currency: 'BDT',
  catalog_status: 'approved',
  tiers: [
    { product: 'keeper', product_name: 'owlKEEPER', tier: 'keeper', tier_name: 'Keeper', kind: 'plan', quantity: 1, source: 'alpha', started_at: '2026-12-01T00:00:00Z', tokens_per_period: 16500 },
  ],
  buckets: [
    { id: 'b1', source: 'plan', product: 'keeper', tier: 'keeper', tokens_granted: 16500, tokens_left: 9000, value_minor: 0, value_left_minor: 0, expires_at: '2027-01-01T00:00:00Z', state: 'open', created_at: '2026-12-01T00:00:00Z' },
    { id: 'b2', source: 'grant', grant_kind: 'alpha', reason: 'Alpha month', tokens_granted: 3000, tokens_left: 3000, value_minor: 0, value_left_minor: 0, expires_at: '2027-03-01T00:00:00Z', state: 'open', created_at: '2026-12-01T00:00:00Z' },
    { id: 'b3', source: 'free_start', product: 'keeper', tokens_granted: 1500, tokens_left: 0, value_minor: 0, value_left_minor: 0, expires_at: '2027-03-01T00:00:00Z', state: 'open', created_at: '2026-12-01T00:00:00Z' },
  ],
  last_30_days: [],
  packs: [
    { code: 'pack_1k', tokens: 1000, price_minor: 10000, per_1000_minor: 10000, expiry_days: 365 },
    { code: 'pack_10k', tokens: 10000, price_minor: 90000, per_1000_minor: 9000, expiry_days: 365 },
    { code: 'pack_100k', tokens: 100000, price_minor: 800000, per_1000_minor: 8000, expiry_days: 365 },
  ],
  consumption_order: ['free_start', 'grant', 'plan', 'pack'],
  pack_expiry_days: 365,
  free_start_expiry_days: 90,
  plan_rollover: { enabled: true, cap_months: 1 },
  pack_refund_business_days: 3,
  notes: ['Action tokens pay only for Owletly’s own services.', 'Taking orders never uses tokens.'],
  ...over,
})

const catalog: Catalog = {
  currency: 'BDT',
  country: 'BD',
  status: 'proposal',
  annual_months: 10,
  tax_inclusive: true,
  tax_label: 'includes VAT 5%',
  issuer: 'Lumetrix · Owletly team',
  modules: [],
  bundles: [],
  pricing_status: 'approved',
  actions: [
    { code: 'ai_chat', name: 'AI chat', tokens: 15, reserve: false, availability: 'available', at_zero: 'the AI stops; quick replies answer and the thread goes to a person', price_minor: 150 },
    { code: 'shield_full_check', name: 'Full Shield check', tokens: 10, reserve: false, availability: 'available', at_zero: 'the basic check runs instead', price_minor: 100 },
  ],
  never_metered: ['taking, confirming and shipping orders', 'the basic fraud check'],
  products: [
    {
      code: 'keeper',
      name: 'owlKEEPER',
      summary: 'Sell in chat.',
      availability: 'available',
      tiers: [
        { code: 'keeper_free', kind: 'free', name: 'Free start', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, free_start_tokens: 1500, equivalent: '100 AI chats, once', seats: 1, entitlements: [], features: ['order_page'] },
        { code: 'keeper_payg', kind: 'payg', name: 'Pay as you go', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, seats: 2, entitlements: [], features: ['order_page'] },
        { code: 'keeper', kind: 'plan', name: 'Keeper', recommended: true, monthly_minor: 129000, yearly_minor: 1290000, tokens_per_period: 16500, seats: 3, entitlements: [], features: ['order_page', 'full_shield'] },
        { code: 'keeper_pro', kind: 'plan', name: 'Keeper Pro', monthly_minor: 299000, yearly_minor: 2990000, tokens_per_period: 51000, seats: 5, entitlements: [], features: ['order_page', 'full_shield', 'whatsapp_cloud_api'] },
      ],
    },
    {
      code: 'erp',
      name: 'owlERP',
      availability: 'available',
      tiers: [
        { code: 'erp_free', kind: 'free', name: 'Free start', monthly_minor: 0, yearly_minor: 0, tokens_per_period: 0, seats: 1, entitlements: [], features: [] },
        { code: 'erp', kind: 'plan', name: 'ERP', monthly_minor: 99000, yearly_minor: 990000, tokens_per_period: 2000, seats: 3, entitlements: [], features: [] },
      ],
    },
    { code: 'pos', name: 'owlERP POS', summary: 'Point of sale.', availability: 'coming_soon', tiers: [{ code: 'pos_outlet', kind: 'add_on', name: 'POS outlet', per: 'outlet', monthly_minor: 69000, yearly_minor: 690000, tokens_per_period: 0, seats: 0, entitlements: [], features: [] }] },
  ],
  tier_bundles: [{ code: 'biz', name: 'Owletly Business', tiers: ['keeper', 'erp'], monthly_minor: 210000, list_minor: 228000, saving_minor: 18000 }],
  current_tiers: ['keeper_free', 'erp_free'],
}

const usage: TokenUsage = {
  from: '2026-11-12T18:00:00Z',
  to: '2026-12-12T18:00:00Z',
  timezone: 'Asia/Dhaka',
  days: [
    { date: '2026-12-10', action: 'ai_chat', count: 10, tokens: 150, would_refuse: 0 },
    { date: '2026-12-11', action: 'shield_full_check', count: 4, tokens: 40, would_refuse: 2 },
  ],
  totals: [
    { action: 'ai_chat', name: 'AI chat', count: 10, tokens: 150, would_refuse: 0 },
    { action: 'shield_full_check', name: 'Full Shield check', count: 4, tokens: 40, would_refuse: 2 },
  ],
}

const statement: TokenStatement = {
  from: '2026-11-12T00:00:00Z',
  to: '2026-12-13T00:00:00Z',
  balance: view().balance,
  rows: [
    { id: 'l1', at: '2026-12-11T05:00:00Z', kind: 'consume', action: 'ai_chat', action_id: 'w9', tokens: -15, value_minor: 0, actor: 'system', source: 'plan' },
    { id: 'l2', at: '2026-12-01T00:00:00Z', kind: 'grant', tokens: 16500, value_minor: 0, actor: 'system', source: 'plan' },
  ],
}

const sub = {
  id: 's1',
  plan: 'alpha',
  plan_name: 'Alpha',
  status: 'active',
  rail: 'bkash',
  currency: 'BDT',
  amount: { minor: 0, currency: 'BDT' },
  interval: 'month',
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team' },
  pay_providers: [
    { name: 'bkash', label: 'bKash', default: true, usable: true },
    { name: 'nagad', label: 'Nagad', default: false, usable: true },
  ],
} as unknown as Subscription

const OWNER = { roles: ['owner'], permissions: ['*'] }
const ACCOUNTANT = { roles: ['accountant'], permissions: ['*.read', 'billing.read'] }
const AGENT = { roles: ['agent'], permissions: ['*.read'] }

function api(who: { roles: string[]; permissions: string[] }, v: TokensView = view(), extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/billing/tokens' ? { body: v } : undefined),
    ({ path }) => (path === '/v1/billing/tokens/usage' ? { body: usage } : undefined),
    ({ path }) => (path === '/v1/billing/tokens/statement' ? { body: statement } : undefined),
    ({ path }) => (path === '/v1/billing/catalog' ? { body: catalog } : undefined),
    ({ path }) => (path === '/v1/billing/subscription' ? { body: sub } : undefined),
  ])
}

describe('Action tokens page', () => {
  it('shows the balance, what it buys, the meter, the mode and where the tokens come from', async () => {
    const { client } = api(OWNER)
    renderAt(<Tokens />, { path: '/billing/tokens', client, roles: OWNER.roles })
    expect(await screen.findByText('12,000')).toBeInTheDocument()
    expect(screen.getByText('Enough for about 800 AI chats.')).toBeInTheDocument()
    expect(screen.getByText('Healthy')).toBeInTheDocument()
    expect(screen.getByText('Counting only')).toBeInTheDocument()
    // the founders approved the prices (D-1130): nothing is marked as proposed
    expect(screen.queryByText(/Proposed prices|Prices under review/)).toBeNull()
    expect(screen.getByRole('meter', { name: /allowance/ })).toHaveAttribute('aria-valuenow', '12000')
    const sources = screen.getByRole('list', { name: 'Token sources' })
    expect(within(sources).getByText('Keeper plan')).toBeInTheDocument()
    expect(within(sources).getByText('From Owletly (alpha testing)')).toBeInTheDocument()
    // an emptied bucket is not listed
    expect(within(sources).queryByText(/Welcome tokens/)).toBeNull()
    expect(screen.getByText(/Welcome tokens, then tokens from Owletly/)).toBeInTheDocument()
  })

  // Review 3 (S3): "Plans add tokens every month and cost less per token" was false for owlERP (Tk 990 for 2,000 tokens,
  // five times the smallest pack's rate); only the plans that beat every pack are named.
  it('says only the plans that beat every pack cost less per token', async () => {
    const { client } = api(OWNER)
    renderAt(<Tokens />, { path: '/billing/tokens', client, roles: OWNER.roles })
    expect(await screen.findByText(/Keeper and Keeper Pro cost less per token than any pack\./)).toBeInTheDocument()
    expect(screen.queryByText(/Plans add tokens every month and cost less per token/)).toBeNull()
    expect(screen.queryByText(/ERP cost/)).toBeNull()
    expect(screen.getByText(/Bigger packs cost less per token\./)).toBeInTheDocument()
  })

  it('makes no per-token claim when no plan beats every pack, nor for packs that do not get cheaper', async () => {
    const dear: Catalog = {
      ...catalog,
      products: catalog.products!.map((p) => ({ ...p, tiers: p.tiers.map((t) => (t.kind === 'plan' ? { ...t, monthly_minor: t.tokens_per_period * 10 } : t)) })),
    }
    const flat = view({ packs: view().packs.map((p) => ({ ...p, price_minor: p.tokens * 10, per_1000_minor: 10000 })) })
    const { client } = api(OWNER, flat, [({ path }) => (path === '/v1/billing/catalog' ? { body: dear } : undefined)])
    renderAt(<Tokens />, { path: '/billing/tokens', client, roles: OWNER.roles })
    expect(await screen.findByText(/Plans add tokens every month\./)).toBeInTheDocument()
    await screen.findByRole('list', { name: 'Token packs' })
    expect(screen.queryByText(/less per token/)).toBeNull()
  })

  it('explains what pauses at zero and what never uses tokens, by mode', async () => {
    const { client } = api(OWNER)
    renderAt(<Tokens />, { path: '/billing/tokens', client, roles: OWNER.roles })
    const pauses = await screen.findByRole('list', { name: 'What pauses at zero' })
    expect(within(pauses).getByText('The AI stops; quick replies answer and the thread goes to a person.')).toBeInTheDocument()
    expect(screen.getByText(/Right now nothing pauses: Owletly only counts/)).toBeInTheDocument()
    const never = screen.getByRole('list', { name: 'Never uses tokens' })
    expect(within(never).getByText('Taking, confirming and shipping orders')).toBeInTheDocument()
  })

  it('lets the owner buy a pack with Nagad: the pack checkout, then the wallet page', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/tokens/packs/pack_10k/checkout'
          ? { body: { pack: view().packs[1], invoice: { id: 'inv9' }, next_action: { type: 'redirect', url: 'https://pay.test/nagad/inv9' } } }
          : undefined,
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const packs = await screen.findByRole('list', { name: 'Token packs' })
    expect(within(packs).getByText('Best value')).toBeInTheDocument()
    await user.click(within(packs).getByRole('button', { name: 'Buy 10,000 tokens with Nagad' }))
    await waitFor(() => expect(goTo).toHaveBeenCalledWith('https://pay.test/nagad/inv9'))
    const call = a.calls.find((c) => c.path === '/v1/billing/tokens/packs/pack_10k/checkout')!
    expect(call.body).toEqual({ provider: 'nagad' })
    expect(call.headers['idempotency-key']).toBeTruthy()
    expect(screen.getByText(/not money: not transferable between workspaces and not redeemable for cash/)).toBeInTheDocument()
    expect(screen.getByText(/Billed by Lumetrix · Owletly team/)).toBeInTheDocument()
  })

  it('an accountant reads everything but cannot buy', async () => {
    const a = api(ACCOUNTANT)
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: ACCOUNTANT.roles })
    const packs = await screen.findByRole('list', { name: 'Token packs' })
    expect(within(packs).getByRole('button', { name: 'Buy 1,000 tokens with bKash' })).toBeDisabled()
    expect(a.calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('shows use by action (with what would have paused) and downloads the statement', async () => {
    const user = userEvent.setup()
    const a = api(OWNER)
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    await user.click(await screen.findByRole('tab', { name: /By action/ }))
    const table = screen.getByRole('table', { name: 'Tokens used per action' })
    expect(within(table).getByRole('columnheader', { name: 'Would have paused' })).toBeInTheDocument()
    expect(within(table).getByRole('rowheader', { name: 'AI chat' })).toBeInTheDocument()
    const statementTable = await screen.findByRole('table', { name: 'Token statement' })
    expect(within(statementTable).getByText('Used · AI chat')).toBeInTheDocument()
    expect(within(statementTable).getByText('+16,500')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Download CSV' }))
    expect(downloadCsv).toHaveBeenCalledTimes(1)
    const [name, rows] = vi.mocked(downloadCsv).mock.calls[0]!
    expect(name).toMatch(/^owletly-tokens_\d{4}-\d{2}-\d{2}_\d{4}-\d{2}-\d{2}\.csv$/)
    expect(rows[1]).toEqual(['2026-12-11 11:00', 'Used', 'AI chat', '', -15, 'Plan tokens', '', 'w9'])
    // the period changes what is asked for
    await user.selectOptions(screen.getByRole('combobox', { name: 'Period' }), '7')
    await waitFor(() => expect(a.calls.filter((c) => c.path.startsWith('/v1/billing/tokens/usage')).length).toBe(2))
    const last = a.calls.filter((c) => c.path.startsWith('/v1/billing/tokens/usage')).at(-1)!
    const q = new URL(last.path, 'http://x').searchParams
    expect((Date.parse(q.get('to')!) - Date.parse(q.get('from')!)) / 86400000).toBe(7)
  })

  // D-1131 / D-1132 / D-1133: rolled-over plan tokens, packs valid 365 days, an untouched pack refundable within 3 business days
  it('shows carried-over plan tokens, how long each kind lasts and the pack refund rule', async () => {
    const v = view({
      buckets: [
        ...view().buckets,
        { id: 'r1', source: 'plan', product: 'keeper', tier: 'keeper', rollover: true, tokens_granted: 9000, tokens_left: 4000, value_minor: 0, value_left_minor: 0, expires_at: '2027-01-31T18:00:00Z', state: 'open', created_at: '2027-01-01T00:00:00Z' },
      ],
    })
    const { client } = api(OWNER, v)
    renderAt(<Tokens />, { path: '/billing/tokens', client, roles: OWNER.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    const row = within(sources).getByText('Keeper plan, carried over').closest('li')!
    expect(within(row).getByText('Spent first')).toBeInTheDocument()
    expect(within(row).getByText(/Unused last month, carried over once: ends/)).toBeInTheDocument()
    const rules = screen.getByLabelText('How long tokens last')
    expect(within(rules).getByText(/Arrive every month with your plan\. Unused plan tokens carry over once into the next month, up to one month’s allowance/)).toBeInTheDocument()
    expect(within(rules).getByText(/Last 365 days from the day you buy them\. A pack you have not used at all is refunded in full if you ask within 3 business days of buying it \(Sunday to Thursday/)).toBeInTheDocument()
    // next to the packs on sale, too
    expect(screen.getByText('Changed your mind?')).toBeInTheDocument()
    // the catalogue's window in the small print, too (N-03: it said "in its first business days")
    expect(screen.getByText(/Apart from an untouched pack in its first 3 business days, unused tokens are not refunded except where the law requires\./)).toBeInTheDocument()
    expect(screen.getByText(/Test mode: the payment page is a simulation/)).toBeInTheDocument()
  })

  it('lets the owner ask for the refund of an untouched pack within its window', async () => {
    const user = userEvent.setup()
    const until = new Date(Date.now() + 2 * 86400_000).toISOString()
    const pack = { id: 'p9', source: 'pack', pack: 'pack_10k', tokens_granted: 10000, tokens_left: 10000, value_minor: 85714, value_left_minor: 85714, currency: 'BDT', expires_at: '2027-12-10T04:00:00Z', refundable_until: until, invoice_id: 'inv5', state: 'open', created_at: '2026-12-10T04:00:00Z' } as const
    const a = api(OWNER, view({ buckets: [...view().buckets, pack] }), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/tokens/buckets/p9/refund'
          ? {
              body: {
                refund: { id: 'rf1', invoice_id: 'inv5', reason: 'pack_unused', provider: 'bkash', payment_ref: 'TRX1', amount_minor: 90000, currency: 'BDT', status: 'pending', created_at: '', updated_at: '' },
                bucket: { ...pack, tokens_left: 0, state: 'refunded' },
                deadline: until,
              },
            }
          : undefined,
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    const row = within(sources).getByText('10,000-token pack').closest('li')!
    expect(within(row).getByText(/^Valid until/)).toBeInTheDocument()
    expect(within(row).getByText(/Untouched: you can ask for a full refund until the end of/)).toBeInTheDocument()
    await user.click(within(row).getByRole('button', { name: 'Ask for a refund of the 10,000-token pack' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Its 10,000 tokens leave your balance now, and the ৳900 you paid goes back to the bKash, Nagad or card account that paid/)).toBeInTheDocument()
    await user.type(within(dialog).getByRole('textbox', { name: /Why/ }), 'Bought the wrong pack')
    await user.click(within(dialog).getByRole('button', { name: 'Refund the pack' }))
    expect(await screen.findByText('Refund on its way')).toBeInTheDocument()
    const call = a.calls.find((c) => c.path === '/v1/billing/tokens/buckets/p9/refund')!
    expect(call.method).toBe('POST')
    expect(call.body).toEqual({ reason: 'Bought the wrong pack' })
    expect(call.headers['idempotency-key']).toBeTruthy()
  })

  it('a refused pack refund says why and keeps the dialog open; past its window no refund is offered', async () => {
    const user = userEvent.setup()
    const pack = { id: 'p9', source: 'pack', pack: 'pack_1k', tokens_granted: 1000, tokens_left: 1000, value_minor: 9524, value_left_minor: 9524, expires_at: '2027-12-10T04:00:00Z', refundable_until: new Date(Date.now() + 86400_000).toISOString(), state: 'open', created_at: '' } as const
    const old = { ...pack, id: 'p8', refundable_until: new Date(Date.now() - 86400_000).toISOString() }
    const a = api(OWNER, view({ buckets: [pack, old] }), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/tokens/buckets/p9/refund'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'refund_window_passed' } }
          : undefined,
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    expect(within(sources).getAllByRole('button', { name: /Ask for a refund/ })).toHaveLength(1)
    await user.click(within(sources).getByRole('button', { name: /Ask for a refund/ }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Refund the pack' }))
    expect(await within(dialog).findByText('The 3 business days to ask for a refund of this pack have passed.')).toBeInTheDocument()
  })

  // BUG-1055: the refusal said "The 3 business days" whatever the catalogue's window; the page says the catalogue's
  it.each([
    [5, 'The 5 business days to ask for a refund of this pack have passed.'],
    [1, 'The 1 business day to ask for a refund of this pack has passed.'],
  ])('a refusal after a %i-business-day window names that window', async (days, text) => {
    const user = userEvent.setup()
    const pack = { id: 'p9', source: 'pack', pack: 'pack_1k', tokens_granted: 1000, tokens_left: 1000, value_minor: 9524, value_left_minor: 9524, expires_at: '2027-12-10T04:00:00Z', refundable_until: new Date(Date.now() + 86400_000).toISOString(), state: 'open', created_at: '' } as const
    const a = api(OWNER, view({ buckets: [pack], pack_refund_business_days: days }), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/tokens/buckets/p9/refund'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'refund_window_passed', deadline: '2026-12-15T18:00:00Z' } }
          : undefined,
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    await user.click(within(sources).getByRole('button', { name: /Ask for a refund/ }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Refund the pack' }))
    expect(await within(dialog).findByText(text)).toBeInTheDocument()
    expect(within(dialog).queryByText(/The 3 business days/)).toBeNull()
  })

  // BUG-1055: the refusal carries the window it applied (business_days, since 2026-12-19): it wins over a view loaded
  // before the catalogue changed
  it('a refusal names the window the server applied, over the view’s', async () => {
    const user = userEvent.setup()
    const pack = { id: 'p9', source: 'pack', pack: 'pack_1k', tokens_granted: 1000, tokens_left: 1000, value_minor: 9524, value_left_minor: 9524, expires_at: '2027-12-10T04:00:00Z', refundable_until: new Date(Date.now() + 86400_000).toISOString(), state: 'open', created_at: '' } as const
    const a = api(OWNER, view({ buckets: [pack], pack_refund_business_days: 3 }), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/tokens/buckets/p9/refund'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'refund_window_passed', deadline: '2026-12-15T18:00:00Z', business_days: 5 } }
          : undefined,
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    await user.click(within(sources).getByRole('button', { name: /Ask for a refund/ }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: 'Refund the pack' }))
    expect(await within(dialog).findByText('The 5 business days to ask for a refund of this pack have passed.')).toBeInTheDocument()
  })

  it('an accountant sees the refund window but cannot ask', async () => {
    const pack = { id: 'p9', source: 'pack', pack: 'pack_1k', tokens_granted: 1000, tokens_left: 1000, value_minor: 9524, value_left_minor: 9524, expires_at: '2027-12-10T04:00:00Z', refundable_until: new Date(Date.now() + 86400_000).toISOString(), state: 'open', created_at: '' } as const
    const a = api(ACCOUNTANT, view({ buckets: [pack] }))
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: ACCOUNTANT.roles })
    const sources = await screen.findByRole('list', { name: 'Token sources' })
    expect(within(sources).getByRole('button', { name: /Ask for a refund/ })).toBeDisabled()
  })

  it('reads rolled-over and refunded-on-request statement rows in words, without decision codes', async () => {
    const st: TokenStatement = {
      ...statement,
      rows: [
        { id: 'l3', at: '2026-12-31T18:00:00Z', kind: 'adjust', action: 'rollover', action_id: 'b7', tokens: -9000, value_minor: 0, actor: 'system', source: 'plan', reason: 'rolled over into the following period' },
        { id: 'l4', at: '2026-12-31T18:00:00Z', kind: 'grant', tokens: 9000, value_minor: 0, actor: 'system', source: 'plan', reason: 'rolled over from the plan period ending 2026-12-31 (D-1131)' },
        { id: 'l5', at: '2026-12-11T05:00:00Z', kind: 'refund', action_id: 'request:inv5', tokens: -10000, value_minor: -85714, actor: 'owner', source: 'pack', reason: 'untouched pack refunded on request (OWL-BD-2026-000009)' },
      ],
    }
    const a = api(OWNER, view(), [({ path }) => (path === '/v1/billing/tokens/statement' ? { body: st } : undefined)])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const table = await screen.findByRole('table', { name: 'Token statement' })
    expect(within(table).getByText('Carried over to the next month · Plan tokens')).toBeInTheDocument()
    expect(within(table).getByText('rolled over from the plan period ending 2026-12-31')).toBeInTheDocument()
    expect(within(table).getByText('Refunded on your request · Token pack')).toBeInTheDocument()
    expect(within(table).queryByText(/D-1131/)).toBeNull()
  })

  // The founders' fixes of 2026-12-12: an auto-reply (rules and templates) is 3 tokens per customer conversation, an AI
  // chat 15; a conversation is charged at the highest type used, never both; the history labels each conversation.
  it('explains auto-reply and AI chat per customer conversation and labels each conversation in the statement', async () => {
    const user = userEvent.setup()
    const withAuto: Catalog = {
      ...catalog,
      actions: [
        { ...catalog.actions![0]!, supersedes: 'auto_reply' },
        { code: 'auto_reply', name: 'Auto-reply', tokens: 3, reserve: false, availability: 'available', at_zero: 'a new conversation gets a short holding reply', price_minor: 30 },
        ...catalog.actions!.slice(1),
      ],
    }
    const st: TokenStatement = {
      ...statement,
      rows: [
        { id: 'u2', at: '2026-12-12T04:05:00Z', kind: 'consume', action: 'ai_chat', action_id: 'msg:x', tokens: -12, value_minor: 0, actor: 'system', source: 'plan', billed: 'ai_chat', upgrade: true, reason: 'upgrade from auto_reply' },
        { id: 'u1', at: '2026-12-12T04:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:x', tokens: -3, value_minor: 0, actor: 'system', source: 'plan', billed: 'ai_chat' },
        { id: 'a1', at: '2026-12-12T03:00:00Z', kind: 'consume', action: 'auto_reply', action_id: 'msg:y', tokens: -3, value_minor: 0, actor: 'system', source: 'plan', billed: 'auto_reply' },
      ],
    }
    const use: TokenUsage = {
      ...usage,
      days: [{ date: '2026-12-12', action: 'ai_chat', count: 1, tokens: 15, would_refuse: 0 }, { date: '2026-12-12', action: 'auto_reply', count: 1, tokens: 3, would_refuse: 0 }],
      totals: [
        { action: 'ai_chat', name: 'AI chat', count: 1, tokens: 15, would_refuse: 0 },
        { action: 'auto_reply', name: 'Auto-reply', count: 1, tokens: 3, would_refuse: 0 },
      ],
    }
    const a = api(OWNER, view(), [
      ({ path }) => (path === '/v1/billing/catalog' ? { body: withAuto } : undefined),
      ({ path }) => (path === '/v1/billing/tokens/statement' ? { body: st } : undefined),
      ({ path }) => (path === '/v1/billing/tokens/usage' ? { body: use } : undefined),
    ])
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    expect(await screen.findByText('Enough for about 800 AI chats or 4,000 auto-reply conversations.')).toBeInTheDocument()
    const how = screen.getByRole('region', { name: 'How customer conversations are charged' })
    expect(within(how).getByText(/A customer conversation is one customer, up to 24 hours or 20 replies\. It is charged once, at the highest type used in it, never both/)).toBeInTheDocument()
    const prices = within(how).getByRole('list', { name: 'Customer conversation prices' })
    expect(within(prices).getByText('Auto-reply')).toBeInTheDocument()
    expect(within(prices).getByText(/^3 tokens · ৳\s?0\.30 per customer conversation$/)).toBeInTheDocument()
    expect(within(prices).getByText(/^15 tokens · ৳\s?1\.50 per customer conversation$/)).toBeInTheDocument()
    expect(within(prices).getByText('Answered by rules and templates only, no AI model.')).toBeInTheDocument()
    // never a per-reply price on the page
    expect(document.body.textContent).not.toMatch(/per (AI )?reply/i)

    const table = await screen.findByRole('table', { name: 'Token statement' })
    const upgrade = within(table).getByText('Used · Upgrade to AI chat').closest('tr')!
    expect(within(upgrade).getByText('AI chat')).toHaveAttribute('title', expect.stringMatching(/^Customer conversation charged as an AI chat\./))
    expect(within(table).getByText('Began as an auto-reply, then the AI replied: only the difference is charged, never both.')).toBeInTheDocument()
    expect(within(table).queryByText(/upgrade from auto_reply/)).toBeNull()
    // each conversation row carries its label: x (upgraded) is an AI chat on both rows, y an auto-reply
    const labels = within(table).getAllByText(/^(AI chat|Auto-reply)$/).map((e) => e.textContent?.replace('Conversation charged as ', ''))
    expect(labels).toEqual(['AI chat', 'AI chat', 'Auto-reply'])
    // N-05: the upgraded conversation's first row says so, so its text and its "AI chat" badge agree
    const first = within(table).getByText('Used · Auto-reply, then upgraded to AI chat').closest('tr')!
    expect(within(first).getByText('AI chat')).toHaveAttribute('title', expect.stringMatching(/^Customer conversation charged as an AI chat\./))
    expect(within(table).getAllByText('Used · Auto-reply')).toHaveLength(1)

    await user.click(screen.getByRole('tab', { name: /By action/ }))
    expect(screen.getByText(/A customer conversation counts once, under what it was charged as/)).toBeInTheDocument()
    expect(within(screen.getByRole('table', { name: 'Tokens used per action' })).getByRole('rowheader', { name: 'Auto-reply' })).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Download CSV' }))
    const [, csv] = vi.mocked(downloadCsv).mock.calls.at(-1)!
    expect(csv[0]).toContain('Conversation billed as')
    expect(csv.slice(1).map((r) => r[3])).toEqual(['AI chat', 'AI chat', 'Auto-reply'])
  })

  it('a role without billing sees why, and no token is read', async () => {
    const a = api(AGENT)
    renderAt(<Tokens />, { path: '/billing/tokens', client: a.client, roles: AGENT.roles })
    expect(await screen.findByText('Billing is for the owner, admins and accountants')).toBeInTheDocument()
    expect(a.calls.some((c) => c.path.startsWith('/v1/billing/tokens'))).toBe(false)
  })
})

const PRICE: Record<string, number> = { keeper: 129000, keeper_pro: 299000, erp: 99000 }
const SEAT = 19000

/** A tier quote like billing answers it: the paid tiers and extra seats, tokens and seats of the selection. */
function quoteHandler(status: 'approved' | 'proposal' = 'approved'): Handler {
  return ({ method, path, body }) => {
    if (method !== 'POST' || path !== '/v1/billing/quote') return undefined
    const { tiers, extra_seats: seats = 0, interval = 'month' } = body as { tiers: string[]; extra_seats?: number; interval?: string }
    const months = interval === 'year' ? 10 : 1
    const lines = [
      ...tiers.filter((t) => PRICE[t]).map((t) => ({ code: t, name: `owlKEEPER · ${t === 'keeper' ? 'Keeper' : t === 'keeper_pro' ? 'Keeper Pro' : 'ERP'}`, suite: 'keeper', kind: 'plan', reason: 'selected', list_minor: PRICE[t]! * months, amount_minor: PRICE[t]! * months })),
      ...(seats > 0 ? [{ code: 'extra_seat', name: 'Extra seat', suite: 'seats', kind: 'add_on', reason: 'selected', list_minor: SEAT * seats * months, amount_minor: SEAT * seats * months }] : []),
    ]
    const price = lines.reduce((n, l) => n + l.amount_minor, 0)
    const tokens = tiers.includes('keeper_pro') ? 51000 : tiers.includes('keeper') ? 16500 : 0
    const planSeats = tiers.includes('keeper_pro') ? 5 : tiers.includes('keeper') || tiers.includes('erp') ? 3 : 1
    return {
      body: {
        quote: {
          currency: 'BDT',
          interval,
          lines,
          list_minor: price,
          bundle_saving_minor: 0,
          pilot_discount_minor: 0,
          price_minor: price,
          net_minor: 0,
          tax_minor: 0,
          total_minor: price,
          monthly_minor: price / months,
          tax: { status: 'computed', inclusive: true, code: 'VAT5', name: 'VAT', rate_bps: 500, label: 'includes VAT 5%', verified_by_adviser: false },
          tiers: { tiers, products: {}, tokens_per_period: tokens, free_start_tokens: 1500, seats: planSeats + seats, features: [], modules: [], purchasable: status === 'approved', status },
        },
        preview: { kind: 'none', added: tiers, removed: [], restored: [], switched_off: [], switched_on: [], prorated_minor: 0, renewal_minor: price },
      },
    }
  }
}

const quotes = (a: { calls: { path: string; body: unknown }[] }) =>
  a.calls.filter((c) => c.path === '/v1/billing/quote').map((c) => c.body as { tiers: string[]; extra_seats?: number; interval?: string })

const trial = { ...sub, plan: 'trial', plan_name: 'Free trial', status: 'trialing', provider_mode: 'simulator', current_period_end: '2027-01-01T00:00:00Z' } as unknown as Subscription

const keeperBought = {
  ...sub,
  plan: 'modules',
  plan_name: 'Modules',
  status: 'active',
  amount: { minor: 129000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-12-01T00:00:00Z',
  current_period_end: '2027-01-01T00:00:00Z',
  cancel_at_period_end: false,
  provider_mode: 'simulator',
  items: [{ code: 'tier_keeper', status: 'active', unit_amount_minor: 129000, currency: 'BDT', source: 'checkout', added_at: '2026-12-01T00:00:00Z' }],
} as unknown as Subscription

const withSub = (s: Subscription): Handler => ({ path }) => (path === '/v1/billing/subscription' ? { body: s } : undefined)
const withCatalog = (c: Catalog): Handler => ({ path }) => (path === '/v1/billing/catalog' ? { body: c } : undefined)

describe('Plans page (products and tiers)', () => {
  it('shows each product’s Free start, Pay as you go and plans, marks the current tiers and quotes a pick', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [quoteHandler()])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    const keeper = await screen.findByRole('radiogroup', { name: 'owlKEEPER' })
    expect(within(keeper).getAllByRole('radio')).toHaveLength(4)
    expect(within(keeper).getByRole('radio', { name: 'Free start: Free' })).toBeChecked()
    expect(within(keeper).getAllByText('Current')).toHaveLength(1)
    expect(within(keeper).getByText('No monthly fee')).toBeInTheDocument()
    expect(within(keeper).getByText('Popular')).toBeInTheDocument()
    // coming soon: listed, not picked
    expect(screen.queryByRole('radiogroup', { name: 'owlERP POS' })).toBeNull()
    expect(screen.getByText('owlERP POS')).toBeInTheDocument()
    expect(await screen.findByText(/Free start and Pay as you go: no monthly fee/)).toBeInTheDocument()
    // approved prices: no proposal mark anywhere
    expect(screen.queryByText(/Proposed|Prices under review|Not on sale/)).toBeNull()

    await user.click(within(keeper).getByRole('radio', { name: /^Keeper: / }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('owlKEEPER · Keeper')).toBeInTheDocument()
    expect(within(summary).getByText('16,500')).toBeInTheDocument()
    // plan tokens roll over once (D-1131), said where the tokens are
    expect(within(summary).getByText(/Unused plan tokens carry over once into the next month, up to one month’s allowance/)).toBeInTheDocument()
    const asked = quotes(a).at(-1)!
    expect(asked.tiers).toEqual(['erp_free', 'keeper'])
    expect(asked.interval).toBe('month')

    // a bundle puts its plans into the selection
    await user.click(screen.getByRole('button', { name: 'Pick these plans' }))
    await waitFor(() => expect(quotes(a).at(-1)!.tiers).toEqual(['erp', 'keeper']))
    await user.click(screen.getByRole('button', { name: 'Back to my current plans' }))
    expect(within(keeper).getByRole('radio', { name: 'Free start: Free' })).toBeChecked()
  })

  it('the alpha compares plans but never buys: Owletly’s team manages it and nothing is charged', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [quoteHandler()])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    expect(await screen.findByText('Every plan is included in the alpha')).toBeInTheDocument()
    expect(screen.getByText(/manages this workspace’s plan during the alpha, so nothing is charged/)).toBeInTheDocument()
    await user.click(within(await screen.findByRole('radiogroup', { name: 'owlKEEPER' })).getByRole('radio', { name: /^Keeper: / }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('owlKEEPER · Keeper')).toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'Managed by Owletly in the alpha' })).toBeDisabled()
    expect(a.calls.some((c) => c.path === '/v1/billing/subscription/modules')).toBe(false)
  })

  it('a trial buys Keeper with extra seats and pays with Nagad: the purchase, then the wallet page', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [
      withSub(trial),
      quoteHandler(),
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/subscription/modules'
          ? { body: { subscription: trial, quote: {}, change: { kind: 'purchase', added: [], removed: [], restored: [], switched_off: [], switched_on: [], prorated_minor: 0, renewal_minor: 167000 }, next_action: { type: 'redirect', url: 'https://pay.test/nagad/inv7' } } }
          : undefined,
    ])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    await user.click(within(await screen.findByRole('radiogroup', { name: 'owlKEEPER' })).getByRole('radio', { name: /^Keeper: / }))
    // one extra seat's price is known before any is picked (Tk 190, D-1134)
    expect(await screen.findByText(/Each extra seat is ৳190 a month\./)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'One seat more' }))
    await user.click(screen.getByRole('button', { name: 'One seat more' }))
    await waitFor(() => expect(quotes(a).at(-1)).toMatchObject({ tiers: ['erp_free', 'keeper'], extra_seats: 2 }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('Extra seats × 2')).toBeInTheDocument()
    expect(screen.getByText(/Your plans include 3 seats: the highest plan’s, not added up across products\./)).toBeInTheDocument()
    expect(within(summary).getByText('You pay ৳1,670 now with bKash or Nagad.')).toBeInTheDocument()
    expect(within(summary).getByText(/Test mode: the payment page is a simulation/)).toBeInTheDocument()
    await user.click(within(summary).getByRole('radio', { name: 'Nagad' }))
    await user.click(within(summary).getByRole('button', { name: 'Pay ৳1,670 and start' }))
    await waitFor(() => expect(goTo).toHaveBeenCalledWith('https://pay.test/nagad/inv7'))
    const call = a.calls.find((c) => c.path === '/v1/billing/subscription/modules')!
    expect(call.body).toEqual({ modules: [], tiers: ['erp_free', 'keeper'], extra_seats: 2, interval: 'month', provider: 'nagad' })
    expect(call.headers['idempotency-key']).toBeTruthy()
  })

  it('bought plans: a dearer pick upgrades now, a cheaper one waits for the renewal; the period stays as paid', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [
      withSub(keeperBought),
      withCatalog({ ...catalog, current_tiers: ['keeper', 'erp_free'] }),
      quoteHandler(),
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/subscription/modules'
          ? {
              body: {
                subscription: keeperBought,
                quote: {},
                change: { kind: 'scheduled', added: ['tier_keeper_payg'], removed: ['tier_keeper'], restored: [], switched_off: [], switched_on: [], prorated_minor: 0, renewal_minor: 0, starts_at: '2027-01-01T00:00:00Z' },
                next_action: { type: 'none' },
              },
            }
          : undefined,
    ])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    const keeper = await screen.findByRole('radiogroup', { name: 'owlKEEPER' })
    expect(within(keeper).getByRole('radio', { name: /^Keeper: / })).toBeChecked()
    expect(screen.getByRole('radio', { name: /Yearly/ })).toBeDisabled()
    expect(screen.getByText('Monthly or yearly changes when your period renews.')).toBeInTheDocument()
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByRole('button', { name: 'No changes yet' })).toBeDisabled()

    await user.click(within(keeper).getByRole('radio', { name: /^Keeper Pro: / }))
    expect(await within(summary).findByRole('button', { name: 'Upgrade and pay the difference' })).toBeEnabled()
    expect(within(summary).getByText(/You pay the difference for the rest of this period now, worked out by the day\./)).toBeInTheDocument()

    await user.click(within(keeper).getByRole('radio', { name: /^Pay as you go: / }))
    const later = await within(summary).findByRole('button', { name: 'Switch at the next renewal' })
    expect(within(summary).getByText(/Your current plans keep running until/)).toBeInTheDocument()
    await waitFor(() => expect(later).toBeEnabled())
    await user.click(later)
    await waitFor(() => expect(a.calls.some((c) => c.path === '/v1/billing/subscription/modules')).toBe(true))
    const call = a.calls.find((c) => c.path === '/v1/billing/subscription/modules')!
    // the interval is not sent while bought plans run (422 interval_change_at_renewal), nor a wallet when nothing is paid
    expect(call.body).toEqual({ modules: [], tiers: ['erp_free', 'keeper_payg'], extra_seats: 0 })
    expect(await screen.findByText('Change scheduled')).toBeInTheDocument()
  })

  it('says why a purchase was refused, in words', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [
      withSub(trial),
      quoteHandler(),
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/subscription/modules'
          ? { status: 422, body: { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'tiers_by_card_not_offered' } }
          : undefined,
    ])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    await user.click(within(await screen.findByRole('radiogroup', { name: 'owlKEEPER' })).getByRole('radio', { name: /^Keeper: / }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    await user.click(await within(summary).findByRole('button', { name: 'Pay ৳1,290 and start' }))
    expect(await within(summary).findByText('Plans are paid with bKash or Nagad in Bangladesh. Pick one of them.')).toBeInTheDocument()
  })

  it('an unapproved price edit stops the sale: quoted, marked under review, not sold', async () => {
    const user = userEvent.setup()
    const a = api(OWNER, view(), [withSub(trial), withCatalog({ ...catalog, pricing_status: 'proposal' }), quoteHandler('proposal')])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: OWNER.roles })
    expect(await screen.findAllByText('Prices under review')).not.toHaveLength(0)
    await user.click(within(await screen.findByRole('radiogroup', { name: 'owlKEEPER' })).getByRole('radio', { name: /^Keeper: / }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('owlKEEPER · Keeper')).toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'Not on sale right now' })).toBeDisabled()
  })

  it('an accountant compares plans but cannot buy', async () => {
    const user = userEvent.setup()
    const a = api(ACCOUNTANT, view(), [withSub(trial), quoteHandler()])
    renderAt(<Products />, { path: '/billing/products', client: a.client, roles: ACCOUNTANT.roles })
    expect(await screen.findByText(/Only the workspace owner can change the plan or pay/)).toBeInTheDocument()
    await user.click(within(await screen.findByRole('radiogroup', { name: 'owlKEEPER' })).getByRole('radio', { name: /^Keeper: / }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByRole('button', { name: 'Pay ৳1,290 and start' })).toBeDisabled()
  })
})

describe('<TokenBanner>', () => {
  it('tells an owner the balance is low, with a top-up link, on every page but billing', async () => {
    const low = view({ balance: { ...view().balance, available: 1200, low: true } })
    const a = api(OWNER, low)
    renderAt(<TokenBanner />, { path: '/sales', client: a.client, roles: OWNER.roles })
    expect(await screen.findByText('1,200 tokens left (about 80 AI chats).')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Top up' })).toHaveAttribute('href', '/billing/tokens#packs')
    expect(screen.getByRole('button', { name: 'Hide this notice for today' })).toBeInTheDocument()
  })

  it('a used-up balance under enforce cannot be hidden; nothing while tokens are not counted', async () => {
    const empty = view({ mode: 'enforce', balance: { ...view().balance, available: 0, low: true, empty: true } })
    const a = api(OWNER, empty)
    const { unmount } = renderAt(<TokenBanner />, { path: '/', client: a.client, roles: OWNER.roles })
    expect(await screen.findByRole('alert')).toHaveTextContent(/You are out of action tokens/)
    expect(screen.queryByRole('button', { name: /Hide/ })).toBeNull()
    unmount()
    const off = api(OWNER, view({ mode: 'off', balance: { ...view().balance, available: 0, empty: true } }))
    renderAt(<TokenBanner />, { path: '/', client: off.client, roles: OWNER.roles })
    await waitFor(() => expect(off.calls.some((c) => c.path === '/v1/billing/tokens')).toBe(true))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('stays off the billing pages and away from roles without billing', async () => {
    const low = view({ balance: { ...view().balance, available: 100, low: true } })
    const a = api(OWNER, low)
    renderAt(<TokenBanner />, { path: '/billing/tokens', client: a.client, roles: OWNER.roles })
    const b = api(AGENT, low)
    renderAt(<TokenBanner />, { path: '/sales', client: b.client, roles: AGENT.roles })
    await waitFor(() => expect(b.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    expect(screen.queryByText(/running low/)).toBeNull()
    expect(b.calls.some((c) => c.path === '/v1/billing/tokens')).toBe(false)
  })
})
