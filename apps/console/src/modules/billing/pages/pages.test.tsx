import { describe, expect, it, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Invoice, Plan, Subscription } from '@owletly/sdk/modules/billing'
import { fakeApi, me, renderAt, type Handler } from '../../payments/test/harness'
import { BillingBanner } from '../components/BillingBanner'
import { Component as Billing } from './Billing'
import { Component as Plans } from './Plans'
import { Component as InvoiceDetail } from './InvoiceDetail'
import { goTo } from '../lib/queries'
import type * as Queries from '../lib/queries'

// provider pages are left by a full navigation: record where the page would go instead
vi.mock('../lib/queries', async (orig) => ({ ...(await orig<typeof Queries>()), goTo: vi.fn() }))

const invoice: Invoice = {
  id: 'inv1',
  subscription_id: 's1',
  number: 'OWL-BD-2026-000004',
  rail: 'bkash',
  kind: 'renewal',
  plan_code: 'growth',
  period_start: '2026-11-20T18:00:00Z',
  period_end: '2026-12-20T18:00:00Z',
  lines: [{ description: 'Owletly suite: Growth (21 Nov 2026 – 21 Dec 2026)', quantity: 1, unit_amount_minor: 499000, amount_minor: 499000 }],
  amount_minor: 499000,
  currency: 'BDT',
  status: 'open',
  issued_at: '2026-11-20T18:00:00Z',
  due_at: '2026-11-20T18:00:00Z',
  legal_issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh' },
  provider: 'bkash',
  payment_attempts: 0,
  pay_url: 'http://core.test/public/v1/billing/pay/tok',
  created_at: '2026-11-20T18:00:00Z',
  updated_at: '2026-11-20T18:00:00Z',
}

const sub = (over: Partial<Subscription> = {}): Subscription => ({
  id: 's1',
  plan: 'growth',
  plan_name: 'Owletly suite: Growth',
  plan_name_bn: 'ওলেটলি স্যুট: গ্রোথ',
  status: 'active',
  rail: 'bkash',
  collection: 'owletly_managed',
  currency: 'BDT',
  amount: { minor: 499000, currency: 'BDT' },
  interval: 'month',
  current_period_start: '2026-11-20T18:00:00Z',
  current_period_end: '2026-12-20T18:00:00Z',
  cancel_at_period_end: false,
  legal_issuer: 'Lumetrix · Owletly team',
  issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh', timezone: 'Asia/Dhaka' },
  next_invoice: { date: '2026-12-20T18:00:00Z', plan: 'growth', amount: { minor: 499000, currency: 'BDT' } },
  banner: { state: 'none' },
  entitlements: { plan: 'growth', status: 'active', modules: ['books', 'stock', 'crm', 'sales', 'closer', 'checkout', 'shield', 'payments'], limits: { seats: 5, ai_conversations: 1000 } },
  notifications: [],
  portal_available: false,
  provider_mode: 'simulator',
  ...over,
})

const pastDue = sub({
  status: 'past_due',
  past_due_since: '2026-11-21T18:00:00Z',
  suspend_at: '2026-12-04T18:00:00Z',
  open_invoice: invoice,
  banner: { state: 'past_due', severity: 'warning', message: 'Your Owletly invoice OWL-BD-2026-000004 is overdue.', invoice_id: 'inv1', pay_url: invoice.pay_url, due_at: invoice.due_at },
})

const plans: Plan[] = [
  { code: 'free', name: 'Owletly free', amount: { minor: 0, currency: 'BDT' }, interval: 'month', trial_days: 0, placeholder: false, current: false, pending: false, entitlements: { plan: 'free', status: 'active', modules: ['books'], limits: { seats: 1 } } },
  { code: 'growth', name: 'Owletly suite: Growth', amount: { minor: 499000, currency: 'BDT' }, interval: 'month', trial_days: 14, placeholder: false, current: true, pending: false, entitlements: { plan: 'growth', status: 'active', modules: ['books', 'shield'], limits: { seats: 5 } } },
  { code: 'scale', name: 'Owletly suite: Scale', amount: { minor: 1499000, currency: 'BDT' }, interval: 'month', trial_days: 0, placeholder: false, current: false, pending: false, entitlements: { plan: 'scale', status: 'active', modules: ['books', 'shield'], limits: { seats: 20 } } },
]

const OWNER = { roles: ['owner'], permissions: ['*'] }
const ACCOUNTANT = { roles: ['accountant'], permissions: ['*.read', 'books.*'] }
const AGENT = { roles: ['agent'], permissions: ['*.read'] }

function api(who: { roles: string[]; permissions: string[] }, s: Subscription, extra: Handler[] = []) {
  return fakeApi([
    ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...who, pack: s.rail === 'bkash' ? 'BD' : 'INTL' }) } : undefined),
    ({ path }) => (path === '/v1/billing/subscription' ? { body: s } : undefined),
    ({ path }) => (path === '/v1/billing/plans' ? { body: { data: plans } } : undefined),
    ({ path }) => (path === '/v1/billing/invoices' ? { body: { data: [invoice], next_cursor: null } } : undefined),
    ({ path }) => (path === '/v1/billing/invoices/inv1' ? { body: invoice } : undefined),
    ({ path }) => (path === '/v1/billing/dunning' ? { body: { data: [] } } : undefined),
    ...extra,
  ])
}

describe('<BillingBanner>', () => {
  it('warns an owner about an overdue invoice on every page, with the public pay link', async () => {
    const { client } = api(OWNER, pastDue)
    renderAt(<BillingBanner />, { path: '/sales', client, roles: OWNER.roles })
    expect(await screen.findByText('Your Owletly invoice OWL-BD-2026-000004 is overdue.')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Pay now' })).toHaveAttribute('href', invoice.pay_url)
    expect(screen.getByRole('link', { name: 'Plan & billing' })).toHaveAttribute('href', '/billing')
  })

  it('can be hidden for the session; a final notice cannot', async () => {
    const user = userEvent.setup()
    const { client } = api(OWNER, pastDue)
    const { unmount } = renderAt(<BillingBanner />, { path: '/', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Hide this notice for now' }))
    expect(screen.queryByText(/is overdue/)).toBeNull()
    unmount()
    const grace = { ...pastDue, status: 'grace' as const, banner: { ...pastDue.banner, state: 'grace' as const, severity: 'critical' as const, message: 'Final notice.' } }
    renderAt(<BillingBanner />, { path: '/', client: api(OWNER, grace).client, roles: OWNER.roles })
    expect(await screen.findByText('Final notice.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Hide this notice for now' })).toBeNull()
  })

  it('stays out of the billing pages and away from roles that cannot see billing', async () => {
    const a = api(OWNER, pastDue)
    renderAt(<BillingBanner />, { path: '/billing', client: a.client, roles: OWNER.roles })
    const b = api(AGENT, pastDue)
    renderAt(<BillingBanner />, { path: '/sales', client: b.client, roles: AGENT.roles })
    await waitFor(() => expect(b.calls.some((c) => c.path === '/v1/identity/me')).toBe(true))
    expect(screen.queryByText(/is overdue/)).toBeNull()
    expect(b.calls.some((c) => c.path === '/v1/billing/subscription')).toBe(false)
  })
})

describe('Plan & billing page', () => {
  it('shows the plan with its Bengali name, the legal issuer line, the period and entitlements', async () => {
    const { client } = api(OWNER, sub())
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    expect(await screen.findByRole('heading', { name: /Owletly suite: Growth/ })).toBeInTheDocument()
    expect(screen.getByText('ওলেটলি স্যুট: গ্রোথ')).toHaveAttribute('lang', 'bn')
    expect(screen.getByText('Billed by Lumetrix · Owletly team')).toBeInTheDocument()
    expect(screen.getByRole('meter', { name: 'Billing period used' })).toBeInTheDocument()
    expect(screen.getByText('Team seats')).toBeInTheDocument()
    expect(screen.getAllByText('Unlimited').length).toBeGreaterThan(0)
    expect(screen.getByText('Paid by bKash')).toBeInTheDocument()
    expect(await screen.findByText('OWL-BD-2026-000004')).toBeInTheDocument()
  })

  it('an overdue workspace sees the reminder track and pays through bKash (owner)', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, pastDue, [
      ({ path, method }) => (path === '/v1/billing/invoices/inv1/pay' && method === 'POST' ? { body: { invoice, next_action: { type: 'none' } } } : undefined),
    ])
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    const track = await screen.findByRole('list', { name: 'Payment reminders' })
    expect(within(track).getByText('Overdue').closest('li')).toHaveAttribute('aria-current', 'step')
    await user.click(screen.getAllByRole('button', { name: 'Pay with bKash' })[0]!)
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/v1/billing/invoices/inv1/pay')).toBe(true))
  })

  it('reads the return result once and cleans the URL', async () => {
    const { client, calls } = api(OWNER, sub())
    renderAt(<Billing />, { path: '/billing?result=paid&invoice=inv1', client, roles: OWNER.roles })
    expect(await screen.findByText('Payment received')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'View the invoice' })).toHaveAttribute('href', '/billing/invoices/inv1')
    await waitFor(() => expect(calls.filter((c) => c.path === '/v1/billing/subscription').length).toBeGreaterThan(0))
  })

  it('an accountant can read billing but not change the plan', async () => {
    const { client } = api(ACCOUNTANT, sub())
    renderAt(<Billing />, { path: '/billing', client, roles: ACCOUNTANT.roles })
    expect(await screen.findByRole('heading', { name: /Owletly suite: Growth/ })).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole('button', { name: 'Cancel at period end' })).toBeDisabled())
  })

  it('cancel at period end asks first and says when the plan ends', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, sub(), [
      ({ path, method }) =>
        path === '/v1/billing/subscription/cancel' && method === 'POST' ? { body: { subscription: sub({ cancel_at_period_end: true }), next_action: { type: 'none' }, scheduled: false } } : undefined,
    ])
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Cancel at period end' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Your plan stays active until 21 Dec 2026/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Cancel at period end' }))
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/billing/subscription/cancel')).toBe(true))
    expect(await screen.findByRole('button', { name: 'Keep my plan' })).toBeInTheDocument()
  })
})

describe('Plan picker', () => {
  it('a paying bKash workspace schedules the change for the next cycle', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, sub(), [
      ({ path, method }) =>
        path === '/v1/billing/subscription/change-plan' && method === 'POST'
          ? { body: { subscription: sub({ pending_plan: 'scale' }), next_action: { type: 'none' }, scheduled: true } }
          : undefined,
    ])
    renderAt(<Plans />, { path: '/billing/plans', client, roles: OWNER.roles })
    expect(await screen.findByText('Your current plan.')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Choose Owletly suite: Scale' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/changes to Owletly suite: Scale on 21 Dec 2026. Nothing is charged now/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Switch on 21 Dec 2026' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/billing/subscription/change-plan')?.body).toEqual({ plan_code: 'scale' }))
    expect(calls.find((c) => c.path === '/v1/billing/subscription/change-plan')?.headers['idempotency-key']).toBeTruthy()
  })

  it('non-owners see prices but cannot choose', async () => {
    const { client } = api(ACCOUNTANT, sub())
    renderAt(<Plans />, { path: '/billing/plans', client, roles: ACCOUNTANT.roles })
    await waitFor(() => expect(screen.getByRole('button', { name: 'Choose Owletly suite: Scale' })).toBeDisabled())
    expect(screen.getByText('৳14,990')).toBeInTheDocument()
  })
})

describe('Invoice', () => {
  it('reads as a document with the issuer, lines, total and a pay action', async () => {
    const { client } = api(OWNER, sub())
    renderAt(<InvoiceDetail />, { path: '/billing/invoices/inv1', route: '/billing/invoices/:invoiceId', client, roles: OWNER.roles })
    const doc = await screen.findByRole('article', { name: 'Invoice OWL-BD-2026-000004' })
    expect(within(doc).getByText('Billed by Lumetrix · Owletly team')).toBeInTheDocument()
    expect(within(doc).getByText('Dhaka Threads Ltd.')).toBeInTheDocument()
    expect(within(doc).getByText('৳4,990.00')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Pay with bKash' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Copy pay link' })).toBeInTheDocument()
  })
})

describe('Bangladesh: bKash or Nagad (founders, 2026-12-02)', () => {
  const wallets: Subscription['pay_providers'] = [
    { name: 'bkash', label: 'bKash', label_bn: 'বিকাশ', account_label: 'bKash merchant account', holder: 'lumetrix', holder_entity: 'Lumetrix · Owletly team', default: true, enabled: true, ready: true, usable: true, mode: 'simulator' },
    { name: 'nagad', label: 'Nagad', label_bn: 'নগদ', account_label: 'Nagad merchant account', holder: 'lumetrix', holder_entity: 'Lumetrix · Owletly team', default: false, enabled: true, ready: true, usable: true, mode: 'simulator' },
  ]

  it('the owner pays an overdue invoice with Nagad: the chosen provider is sent', async () => {
    const user = userEvent.setup()
    const { client, calls } = api(OWNER, { ...pastDue, pay_providers: wallets }, [
      ({ path, method }) => (path === '/v1/billing/invoices/inv1/pay' && method === 'POST' ? { body: { invoice, next_action: { type: 'none' } } } : undefined),
    ])
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    expect((await screen.findAllByRole('button', { name: 'Pay with bKash' })).length).toBeGreaterThan(0)
    expect(screen.getByText('Paid by bKash or Nagad')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Pay with Nagad' })[0]!)
    await waitFor(() => expect(calls.find((c) => c.method === 'POST' && c.path === '/v1/billing/invoices/inv1/pay')?.body).toEqual({ provider: 'nagad' }))
  })

  it('a trial workspace picks the wallet before buying a plan', async () => {
    const user = userEvent.setup()
    const trial = sub({ status: 'trialing', trial_end: '2026-12-10T00:00:00Z', pay_providers: wallets })
    const { client, calls } = api(OWNER, trial, [
      ({ path, method }) => (path === '/v1/billing/subscription/checkout' && method === 'POST' ? { body: { subscription: trial, next_action: { type: 'none' }, scheduled: false } } : undefined),
    ])
    renderAt(<Plans />, { path: '/billing/plans', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Choose Owletly suite: Scale' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('radio', { name: 'Nagad' }))
    await user.click(within(dialog).getByRole('button', { name: 'Pay ৳14,990 with Nagad' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/billing/subscription/checkout')?.body).toEqual({ plan_code: 'scale', provider: 'nagad' }))
  })

  it('a tax invoice shows its title, the issuer BIN, VAT per line and the pay choice', async () => {
    const taxed: Invoice = {
      ...invoice,
      id: 'inv2',
      legal_issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh', country: 'BD', registration_id: '000123456-0101' },
      lines: [{ ...invoice.lines[0]!, tax_code: 'VAT15', tax_rate_bps: 1500, net_minor: 433913, tax_minor: 65087, gross_minor: 499000 }],
      net_minor: 433913,
      tax_minor: 65087,
      tax_status: 'computed',
      tax: {
        status: 'computed',
        regime: 'BD_VAT',
        country: 'BD',
        tax_name: 'VAT',
        title: 'Tax Invoice',
        form: 'Mushak-6.3',
        tax_invoice: true,
        code: 'VAT15',
        rate_bps: 1500,
        inclusive: true,
        decision_required: true,
        issuer: { name: 'Lumetrix · Owletly team', id_label: 'BIN', id: '000123456-0101' },
        buyer: { name: 'Dhaka Threads Ltd.', business_status: 'business', id_label: 'BIN' },
        buyer_details_required: false,
        buyer_details_missing: ['tax_id'],
        verified_by_adviser: false,
      },
    }
    const { client } = api(OWNER, sub({ pay_providers: wallets }), [({ path }) => (path === '/v1/billing/invoices/inv2' ? { body: taxed } : undefined)])
    renderAt(<InvoiceDetail />, { path: '/billing/invoices/inv2', route: '/billing/invoices/:invoiceId', client, roles: OWNER.roles })
    const doc = await screen.findByRole('article', { name: 'Tax Invoice OWL-BD-2026-000004' })
    expect(within(doc).getByRole('heading', { name: 'Tax Invoice' })).toBeInTheDocument()
    expect(within(doc).getByText('Mushak-6.3')).toBeInTheDocument()
    expect(within(doc).getByText('000123456-0101')).toBeInTheDocument()
    expect(within(doc).getByText('VAT 15%')).toBeInTheDocument()
    expect(within(doc).getAllByText('৳650.87').length).toBeGreaterThan(0)
    expect(within(doc).getByText(/not yet confirmed by a tax adviser/)).toBeInTheDocument()
    expect(within(doc).getByText(/This tax invoice needs|Not on record/)).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Pay with Nagad' })).toBeEnabled()
  })

  // ADR-0028 (D-1675): the seller printed on the document is Lumetrix — its legal name, registered address, the BIN the
  // regime requires, its ABN and billing email — and a Bangladesh invoice prints the collection agent's legal line once
  // recorded; its credit note names the same seller.
  it('prints the seller as Lumetrix with its legal name, address, BIN, ABN, email and the collection agent line', async () => {
    const seller = {
      name: 'Lumetrix · Owletly team',
      legal_name: 'Lumetrix Pty Ltd',
      address: 'Level 1, 1 Example St, Sydney NSW 2000',
      country: 'BD',
      id_label: 'BIN',
      id: '000123456-0101',
      abn: '12345678901',
      email: 'billing@example.test',
    }
    const agent = { name: 'Test Collections Ltd', address: 'House 1, Road 1, Dhaka 1212', country: 'BD', id_label: 'BIN', id: '123456789' }
    const taxed: Invoice = {
      ...invoice,
      id: 'inv3',
      status: 'paid',
      paid_at: '2026-11-21T06:00:00Z',
      legal_issuer: { name: 'Lumetrix · Owletly team', address: 'Dhaka, Bangladesh', country: 'BD', registration_id: '000123456-0101' },
      lines: [{ ...invoice.lines[0]!, tax_code: 'VAT15', tax_rate_bps: 1500, net_minor: 433913, tax_minor: 65087, gross_minor: 499000 }],
      net_minor: 433913,
      tax_minor: 65087,
      tax_status: 'computed',
      tax: {
        status: 'computed',
        regime: 'BD_VAT',
        country: 'BD',
        tax_name: 'VAT',
        title: 'Tax Invoice',
        form: 'Mushak-6.3',
        tax_invoice: true,
        code: 'VAT15',
        rate_bps: 1500,
        inclusive: true,
        decision_required: true,
        issuer: seller,
        collection_agent: agent,
        buyer: { name: 'Dhaka Threads Ltd.', business_status: 'business', id_label: 'BIN', id: '000987654-0101' },
        buyer_details_required: false,
        verified_by_adviser: true,
      },
      credit_notes: [
        {
          id: 'cn1',
          invoice_id: 'inv3',
          number: 'OWL-BD-CN-2026-000001',
          rail: 'bkash',
          account: 'bkash',
          currency: 'BDT',
          amount_minor: 100000,
          net_minor: 86957,
          tax_minor: 13043,
          reason: 'goodwill',
          reference: 'ref-1',
          refunded_at: '2026-11-25T06:00:00Z',
          tax: {
            form: 'Mushak-6.7',
            regime: 'BD_VAT',
            code: 'VAT15',
            rate_bps: 1500,
            original_number: 'OWL-BD-2026-000004',
            original_issued_at: '2026-11-20T18:00:00Z',
            tax_effect_minor: -13043,
            nature: 'refund',
            recipient_needed: false,
            recipient: { name: 'Dhaka Threads Ltd.' },
            issuer: seller,
            collection_agent: agent,
            off_platform: false,
          },
          created_at: '2026-11-25T06:00:00Z',
        },
      ],
    }
    const { client } = api(OWNER, sub({ pay_providers: wallets }), [({ path }) => (path === '/v1/billing/invoices/inv3' ? { body: taxed } : undefined)])
    renderAt(<InvoiceDetail />, { path: '/billing/invoices/inv3', route: '/billing/invoices/:invoiceId', client, roles: OWNER.roles })
    const doc = await screen.findByRole('article', { name: 'Tax Invoice OWL-BD-2026-000004' })
    expect(within(doc).getByText('Billed by Lumetrix · Owletly team')).toBeInTheDocument()
    expect(within(doc).getByText('Lumetrix Pty Ltd')).toBeInTheDocument()
    // the snapshot's registered address (setting issuer.address_lines) wins over the profile's line of the legal issuer
    expect(within(doc).getByText('Level 1, 1 Example St, Sydney NSW 2000')).toBeInTheDocument()
    expect(within(doc).queryByText('Dhaka, Bangladesh')).toBeNull()
    expect(within(doc).getByText('000123456-0101')).toBeInTheDocument() // the BIN stays the registration
    expect(within(doc).getByText('12345678901')).toBeInTheDocument() // the ABN as a second seller line
    expect(within(doc).getByText('billing@example.test')).toBeInTheDocument()
    // the agent's legal line: once under the seller (with its address) and once on the credit note
    expect(within(doc).getAllByText(/Collected on behalf of the seller by Test Collections Ltd, BIN 123456789/)).toHaveLength(2)
    expect(within(doc).getByText('House 1, Road 1, Dhaka 1212')).toBeInTheDocument()
    // the Mushak-6.7 names the same seller and agent
    const cn = within(doc).getByText('OWL-BD-CN-2026-000001').closest('li')!
    expect(within(cn).getByText('Issued by Lumetrix Pty Ltd, BIN 000123456-0101')).toBeInTheDocument()
    expect(within(cn).getByText(/Collected on behalf of the seller by Test Collections Ltd/)).toBeInTheDocument()
  })
})

describe('Bangladesh card contingency: paying Owletly by card (D-586)', () => {
  const card: NonNullable<Subscription['card_contingency']> = {
    offered: true,
    active: false,
    provider: 'stripe',
    label: 'Card (Visa / Mastercard)',
    label_bn: 'কার্ড (ভিসা / মাস্টারকার্ড)',
    currency: 'USD',
    issuer: 'Lumetrix · Owletly team',
    holder: 'lumetrix',
    ready: true,
    mode: 'simulator',
    notice: 'You can also pay Owletly by card (Visa / Mastercard) on Stripe’s secure page.',
    notice_bn: 'আপনি চাইলে Stripe-এর নিরাপদ পেজে কার্ডেও ওলেটলির মূল্য পরিশোধ করতে পারেন।',
  }
  const usd = (minor: number) => ({ provider: 'stripe' as const, amount: { minor, currency: 'USD' }, interval: 'month' as const, placeholder: false, tax_inclusive: false, issuer: 'Lumetrix · Owletly team' })
  const cardPlans: Plan[] = plans.map((p) => (p.amount.minor > 0 ? { ...p, card: usd(p.code === 'growth' ? 2900 : 7900) } : p))

  function cardApi(s: Subscription, planList: Plan[], extra: Handler[] = []) {
    return fakeApi([
      ({ path }) => (path === '/v1/identity/me' ? { body: me({ ...OWNER, pack: 'BD' }) } : undefined),
      ({ path }) => (path === '/v1/billing/subscription' ? { body: s } : undefined),
      ({ path }) => (path === '/v1/billing/plans' ? { body: { data: planList } } : undefined),
      ({ path }) => (path === '/v1/billing/invoices' ? { body: { data: [invoice], next_cursor: null } } : undefined),
      ({ path }) => (path === '/v1/billing/dunning' ? { body: { data: [] } } : undefined),
      ...extra,
    ])
  }
  const redirect = { subscription: pastDue, next_action: { type: 'redirect', url: 'http://localhost:5175/pay/sim/tok' }, scheduled: false }

  it('stays out of sight while the card is not offered', async () => {
    const { client } = cardApi(sub(), plans)
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    expect(await screen.findByText(/^Paid by bKash/)).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Pay by card' })).toBeNull()
  })

  it('says who bills and in which currency, in English and Bengali, before the owner leaves for Stripe', async () => {
    const user = userEvent.setup()
    const { client, calls } = cardApi({ ...pastDue, card_contingency: card }, cardPlans, [
      ({ path, method }) => (path === '/v1/billing/subscription/checkout' && method === 'POST' ? { body: redirect } : undefined),
    ])
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    const section = (await screen.findByRole('heading', { name: 'Pay by card' })).closest('section')!
    expect(within(section).getByText('Lumetrix · Owletly team')).toBeInTheDocument() // B-01: one public issuer on both rails
    expect(within(section).getByText('USD')).toBeInTheDocument()
    expect(within(section).getByText('কার্ড (ভিসা / মাস্টারকার্ড)')).toHaveAttribute('lang', 'bn')
    expect(within(section).getByText(card.notice_bn)).toHaveAttribute('lang', 'bn')
    expect(screen.getByRole('link', { name: 'Or pay by card (Visa / Mastercard)' })).toHaveAttribute('href', '#card-pay')

    // the plan's card price arrives with the plans query
    await user.click(await within(section).findByRole('button', { name: 'Pay by card instead, US$29 a month' }))
    const dialog = await screen.findByRole('dialog', { name: 'Pay Owletly suite: Growth by card?' })
    expect(within(dialog).getByText(/Invoice OWL-BD-2026-000004 is replaced by the card subscription/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to Stripe' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/billing/subscription/checkout')?.body).toEqual({ plan_code: 'growth', provider: 'stripe' }))
    await waitFor(() => expect(goTo).toHaveBeenCalledWith('http://localhost:5175/pay/sim/tok'))
  })

  it('asks for the business details first when card invoices need them', async () => {
    const user = userEvent.setup()
    const review = cardPlans.map((p) => (p.card ? { ...p, card: { ...p.card, tax_review_required: true } } : p))
    const { client, calls } = cardApi({ ...sub(), card_contingency: card }, review)
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    await user.click(await screen.findByRole('button', { name: 'Pay Owletly suite: Growth by card, US$29 a month' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Add your business details first/)).toBeInTheDocument()
    expect(within(dialog).getByText(/the card is first charged on/)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Continue to Stripe' })).toBeDisabled()
    expect(calls.some((c) => c.path === '/v1/billing/subscription/checkout')).toBe(false)
  })

  it('Plans: shows the card price next to the wallet price and lets the owner choose the card', async () => {
    const user = userEvent.setup()
    const trial = sub({ status: 'trialing', trial_end: '2026-12-10T00:00:00Z', card_contingency: card })
    const { client, calls } = cardApi(trial, cardPlans, [
      ({ path, method }) => (path === '/v1/billing/subscription/checkout' && method === 'POST' ? { body: redirect } : undefined),
    ])
    renderAt(<Plans />, { path: '/billing/plans', client, roles: OWNER.roles })
    expect(await screen.findByText('US$79 a month')).toBeInTheDocument()
    expect(screen.getByText(/You can also pay by card in USD, billed by Lumetrix · Owletly team/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Choose Owletly suite: Scale' }))
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('radio', { name: /Card \(Visa \/ Mastercard\)/ }))
    expect(within(dialog).getByText(/Your trial keeps its remaining days/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Continue to Stripe' }))
    await waitFor(() => expect(calls.find((c) => c.path === '/v1/billing/subscription/checkout')?.body).toEqual({ plan_code: 'scale', provider: 'stripe' }))
  })

  it('a workspace already on the card rail sees how it pays and how to return to the wallets', async () => {
    const onCard = sub({ rail: 'stripe', collection: 'provider_managed', currency: 'USD', amount: { minor: 2900, currency: 'USD' }, legal_issuer: 'Lumetrix · Owletly team', card_contingency: { ...card, offered: false, active: true, reason: 'contingency_off', notice: 'Your Owletly subscription is paid by card (Visa / Mastercard) through Stripe.' } })
    const { client } = cardApi(onCard, plans)
    renderAt(<Billing />, { path: '/billing', client, roles: OWNER.roles })
    const section = (await screen.findByRole('heading', { name: 'Paid by card' })).closest('section')!
    expect(within(section).getByText('Lumetrix · Owletly team')).toBeInTheDocument()
    expect(within(section).queryByRole('button', { name: /Pay .* by card/ })).toBeNull()
  })
})
