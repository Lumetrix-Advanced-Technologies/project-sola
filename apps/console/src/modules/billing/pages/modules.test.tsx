import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { BillingRefund, Catalog, CatalogModule, ModuleChange, Quote, Subscription } from '@owletly/sdk/modules/billing'
import { fakeApi, me, renderAt, type Handler } from '../../payments/test/harness'
import { Component as Modules } from './Modules'
import { Component as Billing } from './Billing'
import { goTo } from '../lib/queries'
import type * as Queries from '../lib/queries'

vi.mock('../lib/queries', async (orig) => ({ ...(await orig<typeof Queries>()), goTo: vi.fn() }))

const mod = (code: string, over: Partial<CatalogModule> = {}): CatalogModule => ({
  code,
  name: code,
  suite: 'owlKEEPER',
  kind: 'paid',
  availability: 'available',
  requires: [],
  modules: [code],
  monthly_minor: 100000,
  yearly_minor: 1000000,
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
  modules: [
    mod('base', { name: 'Owletly base', suite: 'Owletly', kind: 'core', monthly_minor: 149000 }),
    mod('checkout', { name: 'owlKEEPER Checkout', monthly_minor: 99000 }),
    mod('closer', { name: 'owlKEEPER Inbox & AI agent', requires: ['checkout'], monthly_minor: 299000 }),
    mod('shield', { name: 'owlERP Shield', suite: 'owlERP', monthly_minor: 199000, current: true, status: 'active' }),
    mod('connect', { name: 'Owletly connect', suite: 'Owletly', monthly_minor: 249000 }),
    mod('edu', { name: 'owlEDU Academy', suite: 'owlEDU', kind: 'free', monthly_minor: 0, yearly_minor: 0 }),
  ],
  bundles: [],
}

const sub = (over: Partial<Subscription> = {}): Subscription => ({
  id: 's1',
  plan: 'modules',
  plan_name: 'Owletly modules',
  status: 'active',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 348000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-12-07T00:00:00Z',
  current_period_end: '2027-01-07T00:00:00Z',
  cancel_at_period_end: false,
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team' },
  banner: { state: 'none' },
  entitlements: { plan: 'modules', status: 'active', modules: ['books', 'shield', 'edu'], limits: { seats: 3 } },
  notifications: [],
  portal_available: false,
  provider_mode: 'simulator',
  items: [
    { code: 'base', status: 'active', unit_amount_minor: 149000, currency: 'BDT', source: 'checkout', added_at: '2026-12-07T00:00:00Z' },
    { code: 'shield', status: 'active', unit_amount_minor: 199000, currency: 'BDT', source: 'checkout', added_at: '2026-12-07T00:00:00Z' },
  ],
  pay_providers: [
    { name: 'bkash', label: 'bKash', label_bn: '', account_label: '', holder: 'lumetrix', holder_entity: 'Lumetrix · Owletly team', default: true, enabled: true, ready: true, usable: true, mode: 'simulator' },
    { name: 'nagad', label: 'Nagad', label_bn: '', account_label: '', holder: 'lumetrix', holder_entity: 'Lumetrix · Owletly team', default: false, enabled: true, ready: true, usable: true, mode: 'simulator' },
  ],
  ...over,
})

function quoteFor(modules: string[], switchOff: string[]): { quote: Quote; preview: ModuleChange } {
  const picked = new Set(modules)
  if (picked.has('closer')) picked.add('checkout')
  const lines = catalog.modules
    .filter((m) => m.kind === 'core' || picked.has(m.code) || (m.kind === 'free' && !switchOff.includes(m.code)))
    .map((m) => ({
      code: m.code,
      name: m.name,
      suite: m.suite,
      kind: m.kind,
      reason: (m.kind === 'core' ? 'core' : m.kind === 'free' ? 'free' : m.code === 'checkout' && !modules.includes('checkout') ? 'required' : 'selected') as Quote['lines'][number]['reason'],
      required_by: m.code === 'checkout' && !modules.includes('checkout') ? 'closer' : undefined,
      list_minor: m.monthly_minor,
      amount_minor: m.monthly_minor,
    }))
  const total = lines.reduce((n, l) => n + l.amount_minor, 0)
  const added = [...picked].filter((c) => c !== 'shield')
  const removed = picked.has('shield') ? [] : ['shield']
  return {
    quote: {
      currency: 'BDT',
      interval: 'month',
      lines,
      switched_off: switchOff,
      list_minor: total,
      bundle_saving_minor: 0,
      pilot_discount_minor: 0,
      price_minor: total,
      entitled_modules: [],
      limits: {},
      catalog_status: 'proposal',
      country: 'BD',
      issuer: 'Lumetrix · Owletly team',
      net_minor: total,
      tax_minor: 0,
      total_minor: total,
      monthly_minor: total,
      tax: { status: 'computed', inclusive: true, rate_bps: 500, label: 'includes VAT 5%', verified_by_adviser: false },
    },
    preview: {
      kind: added.length ? 'upgrade' : switchOff.length || removed.length ? 'immediate' : 'none',
      added,
      removed,
      restored: [],
      switched_off: switchOff,
      switched_on: [],
      remove_at: removed.length ? '2027-01-07T00:00:00Z' : undefined,
      prorated_minor: added.length ? 120000 : 0,
      renewal_minor: total,
    },
  }
}

const OWNER = { roles: ['owner'], permissions: ['*'] }
const ACCOUNTANT = { roles: ['accountant'], permissions: ['*.read', 'books.*'] }

function api(who: { roles: string[]; permissions: string[] }, s: Subscription, extra: Handler[] = []) {
  return fakeApi([
    ...extra,
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: 'BD' }) } : undefined),
    ({ path }) => (path === '/v1/billing/subscription' ? { body: s } : undefined),
    ({ path }) => (path === '/v1/billing/catalog' ? { body: catalog } : undefined),
    ({ path, body }) => {
      if (path !== '/v1/billing/quote') return undefined
      const b = body as { modules: string[]; switch_off: string[] }
      return { body: quoteFor(b.modules, b.switch_off) }
    },
    ({ path }) => (path === '/v1/billing/plans' ? { body: { data: [] } } : undefined),
    ({ path }) => (path === '/v1/billing/invoices' ? { body: { data: [], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/billing/dunning' ? { body: { data: [] } } : undefined),
    ({ path }) => (path === '/v1/billing/refunds' ? { body: { data: [] } } : undefined),
  ])
}

describe('<Modules> configurator (P2b, P2c)', () => {
  it('adds a module with what it needs, shows the prorated charge, and opens the payment page with the chosen wallet', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, sub(), [
      ({ method, path }) =>
        method === 'POST' && path === '/v1/billing/subscription/modules'
          ? { body: { subscription: sub(), quote: quoteFor(['shield', 'closer'], []).quote, change: quoteFor(['shield', 'closer'], []).preview, next_action: { type: 'redirect', url: 'http://pay.test/inv' } } }
          : undefined,
    ])
    renderAt(<Modules />, { path: '/billing/modules', client, roles: OWNER.roles })
    const inbox = await screen.findByRole('switch', { name: 'owlKEEPER Inbox & AI agent: not selected' })
    await user.click(inbox)
    expect(await screen.findByRole('status')).toHaveTextContent('owlKEEPER Checkout was added too: owlKEEPER Inbox & AI agent needs it.')
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('needed by owlKEEPER Inbox & AI agent')).toBeInTheDocument()
    expect(await within(summary).findByText(/1,200 today, tax included: the difference for the rest of this period/)).toBeInTheDocument()
    await user.click(within(summary).getByRole('radio', { name: 'Nagad' }))
    await user.click(within(summary).getByRole('button', { name: /^Pay .*1,200 now$/ }))
    await waitFor(() => expect(goTo).toHaveBeenCalledWith('http://pay.test/inv'))
    const post = calls.find((c) => c.method === 'POST' && c.path === '/v1/billing/subscription/modules')!
    expect(post.body).toMatchObject({ modules: expect.arrayContaining(['shield', 'checkout', 'closer']), switch_off: [], provider: 'nagad' })
    expect(post.headers['idempotency-key']).toBeTruthy()
  })

  it('removing a module says it keeps working until the period end; owlEDU is free and switches off at once', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, sub())
    renderAt(<Modules />, { path: '/billing/modules', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('switch', { name: 'owlERP Shield: in your selection' }))
    await user.click(screen.getByRole('switch', { name: 'owlEDU Academy: on' }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText(/owlERP Shield keeps working until .*, then ends\. It is not renewed/)).toBeInTheDocument()
    expect(within(summary).getByText(/owlEDU Academy switches off now for everyone/)).toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'Confirm changes' })).toBeEnabled()
  })

  it('nothing to confirm until something changes; the period is fixed until renewal; accountants only look', async () => {
    const { client } = api(ACCOUNTANT, sub())
    renderAt(<Modules />, { path: '/billing/modules', client, roles: ACCOUNTANT.roles })
    const summary = await screen.findByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText('Nothing changes: this is what you have now.')).toBeInTheDocument()
    expect(within(summary).getByRole('button', { name: 'No changes yet' })).toBeDisabled()
    expect(screen.getByRole('switch', { name: 'owlERP Shield: in your selection' })).toBeDisabled()
    expect(screen.getByRole('radio', { name: /Yearly/ })).toBeDisabled()
    expect(screen.getByText(/Only the workspace owner can change the plan/)).toBeInTheDocument()
  })

  it('the alpha plan is managed by Owletly: prices are visible, changes are not', async () => {
    const { client } = api(OWNER, sub({ plan: 'alpha', plan_name: 'Alpha', items: [] }))
    renderAt(<Modules />, { path: '/billing/modules?add=connect', client, roles: OWNER.roles })
    expect(await screen.findByText('Every module is included in the alpha')).toBeInTheDocument()
    expect(screen.getByRole('switch', { name: 'Owletly connect: in your selection' })).toBeDisabled()
  })
})

// Review 2 (S4): with an issuer not registered for VAT (no BIN yet) the server's quote carries no tax (tax.inclusive
// false, no code) and the summary said "No tax", while the header, "What changes when" and the phone total bar said
// "tax included".
describe('<Modules> when no tax is charged', () => {
  it('never says "tax included": the summary, the change copy and the phone bar all say no tax is charged', async () => {
    const user = userEvent.setup()
    const untaxed: Handler[] = [
      ({ path }) => (path === '/v1/billing/catalog' ? { body: { ...catalog, tax_inclusive: false, tax_label: undefined } } : undefined),
      ({ path, body }) => {
        if (path !== '/v1/billing/quote') return undefined
        const b = body as { modules: string[]; switch_off: string[] }
        const r = quoteFor(b.modules, b.switch_off)
        return { body: { ...r, quote: { ...r.quote, tax: { status: 'not_registered', inclusive: false, rate_bps: 0, verified_by_adviser: false } } } }
      },
    ]
    const { client } = api(OWNER, sub(), untaxed)
    renderAt(<Modules />, { path: '/billing/modules', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('switch', { name: 'Owletly connect: not selected' }))
    const summary = screen.getByRole('complementary', { name: 'Your selection' })
    expect(await within(summary).findByText(/1,200 today, no tax charged: the difference for the rest of this period/)).toBeInTheDocument()
    expect(within(summary).getByText('No tax')).toBeInTheDocument()
    expect(screen.getByText('No tax is charged on these prices.')).toBeInTheDocument()
    expect(screen.getByText('A month, no tax charged')).toBeInTheDocument()
    expect(document.body.textContent).not.toMatch(/tax included|Prices include tax/i)
  })
})

describe('<Billing> with modules and refunds', () => {
  it('lists the modules with what ends when, and money owed back from a duplicate payment', async () => {
    const refund: BillingRefund = {
      id: 'r1',
      reason: 'duplicate_subscription',
      provider: 'stripe',
      payment_ref: 'pi_1',
      amount_minor: 3900,
      currency: 'USD',
      status: 'pending',
      created_at: '2026-12-07T00:00:00Z',
      updated_at: '2026-12-07T00:00:00Z',
    }
    const s = sub({
      items: [
        { code: 'base', status: 'active', unit_amount_minor: 149000, currency: 'BDT', source: 'checkout', added_at: '' },
        { code: 'shield', status: 'removing', unit_amount_minor: 199000, currency: 'BDT', source: 'checkout', added_at: '', remove_at: '2027-01-07T00:00:00Z' },
      ],
      switched_off: ['edu'],
    })
    const { client } = api(OWNER, s, [({ path }) => (path === '/v1/billing/refunds' ? { body: { data: [refund] } } : undefined)])
    renderAt(<Billing />, { path: '/billing?result=duplicate', client, roles: OWNER.roles })
    expect(await screen.findByText('You already had a subscription')).toBeInTheDocument()
    const list = await screen.findByRole('list', { name: 'Modules in your plan' })
    expect(await within(list).findByText('owlERP Shield')).toBeInTheDocument()
    expect(within(list).getByText(/^Ends /)).toBeInTheDocument()
    expect(within(list).getByText('Switched off (free)')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Change modules/ })).toHaveAttribute('href', '/billing/modules')
    expect(await screen.findByText('Second subscription paid by mistake')).toBeInTheDocument()
    expect(screen.getByText('Being refunded')).toBeInTheDocument()
  })
})

describe('<Billing> with bought plans (D-1130: the v2 prices are on sale)', () => {
  it('lists the plans and extra seats the workspace pays for, leads to the plan picker and names a pack refund', async () => {
    const refund: BillingRefund = {
      id: 'r2',
      invoice_id: 'inv5',
      reason: 'pack_unused',
      provider: 'bkash',
      payment_ref: 'TRX9',
      amount_minor: 90000,
      currency: 'BDT',
      status: 'pending',
      created_at: '2026-12-11T00:00:00Z',
      updated_at: '2026-12-11T00:00:00Z',
    }
    const tiers: Catalog = {
      ...catalog,
      pricing_status: 'approved',
      products: [
        {
          code: 'keeper',
          name: 'owlKEEPER',
          availability: 'available',
          tiers: [{ code: 'keeper', kind: 'plan', name: 'Keeper', monthly_minor: 129000, yearly_minor: 1290000, tokens_per_period: 16500, seats: 3, entitlements: [], features: [] }],
        },
      ],
    }
    const s = sub({
      amount: { minor: 167000, currency: 'BDT' },
      items: [
        { code: 'tier_keeper', status: 'active', unit_amount_minor: 129000, currency: 'BDT', source: 'checkout', added_at: '2026-12-07T00:00:00Z' },
        { code: 'tier_extra_seat', status: 'active', unit_amount_minor: 38000, currency: 'BDT', source: 'checkout', added_at: '2026-12-07T00:00:00Z', quantity: 2 },
      ],
      switched_off: [],
    })
    const { client } = api(OWNER, s, [
      ({ path }) => (path === '/v1/billing/catalog' ? { body: tiers } : undefined),
      ({ path }) => (path === '/v1/billing/refunds' ? { body: { data: [refund] } } : undefined),
    ])
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    const list = await screen.findByRole('list', { name: 'Plans you pay for' })
    expect(await within(list).findByText('owlKEEPER · Keeper')).toBeInTheDocument()
    expect(within(list).getByText('Extra seats × 2')).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Your plans' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Change plans/ })).toHaveAttribute('href', '/billing/products')
    expect(screen.queryByRole('link', { name: /Change modules/ })).toBeNull()
    expect(await screen.findByText('Unused token pack, refunded on your request')).toBeInTheDocument()
  })

  it('a workspace without modules or plans is led to the plans, not the old module list', async () => {
    const s = sub({ plan: 'trial', plan_name: 'Free trial', status: 'trialing', amount: { minor: 0, currency: 'BDT' }, items: [] })
    const { client } = api(OWNER, s)
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    expect(await screen.findByRole('link', { name: /Choose plans/ })).toHaveAttribute('href', '/billing/products')
  })
})
