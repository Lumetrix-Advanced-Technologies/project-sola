import { describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { ActionView, TenantBilling, TenantDetail } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { BillingPanel } from './BillingPanel'

const TID = '01a21b99-f650-7e9f-bb2e-963f84cd79f2'
const INV = '01a23aaa-0000-7000-8000-000000000001'

const tenant = {
  id: TID,
  slug: 'dhaka-threads',
  name: 'Dhaka Threads Ltd.',
  status: 'suspended',
  country: 'BD',
  currency: 'BDT',
  timezone: 'Asia/Dhaka',
  locale: 'bn-BD',
  plan: 'growth',
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  modules: { billing: true, payments: true },
  module_states: [],
  kill_switches: [],
} as unknown as TenantDetail

const billing: TenantBilling = {
  tenant_id: TID,
  subscription: {
    plan: 'growth',
    status: 'suspended',
    rail: 'bkash',
    collection: 'owletly_managed',
    currency: 'BDT',
    amount: { minor: 499000, currency: 'BDT' },
    interval: 'month',
    current_period_end: '2026-12-20T18:00:00Z',
    cancel_at_period_end: false,
    past_due_since: '2026-11-21T18:00:00Z',
    legal_issuer: 'Lumetrix · Owletly team',
  },
  entitlements: { plan: 'growth', status: 'suspended', modules: ['books', 'checkout', 'shield'], limits: { seats: 5 } },
  in_good_standing: false,
}

const action = (key: string, title: string, dangerous = false): ActionView => ({
  key,
  title,
  description: `${title} (manifest description)`,
  dangerous,
  scope: 'tenant',
  runnable: true,
  last_run: null,
  input_schema: { type: 'object', properties: {} },
})

function fakeApi(served: TenantBilling = billing) {
  const calls: { method: string; path: string; body: unknown }[] = []
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ method, path: url.pathname + url.search, body })
    if (url.pathname === '/ops/v1/me') return json(200, { user_id: 'u1', name: 'Ops', email: 'ops@owletly.local', read_only: false, permissions: ['ops.action.run', 'ops.tenant.read'] })
    if (url.pathname === `/ops/v1/tenants/${TID}/billing`) return json(200, served)
    if (url.pathname === '/ops/v1/modules/billing/actions' && method === 'GET')
      return json(200, {
        data: [
          action('billing.set_plan', 'Set plan'),
          action('billing.extend_trial', 'Extend trial'),
          action('billing.mark_invoice_paid', 'Mark invoice paid', true),
          action('billing.reactivate_tenant', 'Reactivate workspace'),
          action('billing.sync_from_stripe', 'Sync from Stripe'),
        ],
      })
    if (url.pathname === '/ops/v1/modules/billing/events')
      return json(200, {
        data: [
          {
            id: 'e1',
            type: 'billing.invoice.issued',
            tenant_id: TID,
            source: 'billing',
            subject: INV,
            version: 1,
            correlation_id: '',
            causation_id: '',
            data: { invoice_id: INV, number: 'OWL-BD-2026-000042', kind: 'renewal', plan: 'growth', rail: 'bkash', status: 'open', currency: 'BDT', amount_minor: 499000, period_start: '2026-11-20T18:00:00Z', period_end: '2026-12-20T18:00:00Z', due_at: '2026-11-20T18:00:00Z' },
            occurred_at: '2026-11-20T18:00:00Z',
            created_at: '2026-11-20T18:00:00Z',
            attempts: 0,
          },
        ],
        next_cursor: null,
      })
    if (url.pathname.startsWith('/ops/v1/modules/billing/actions/') && method === 'POST')
      return json(200, { action: url.pathname.split('/').pop(), module_id: 'billing', ok: true, tenant_id: TID, dangerous: true, duration_ms: 12, result: {} })
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderPanel(served?: TenantBilling) {
  const api = fakeApi(served)
  render(
    <MemoryRouter>
      <OwletlyProvider client={api.client}>
        <ToastProvider>
          <BillingPanel t={tenant} />
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

describe('<BillingPanel>', () => {
  it('shows plan, status, rail, legal issuer, MRR and the invoices', async () => {
    renderPanel()
    expect(await screen.findByText('Suspended')).toBeInTheDocument()
    expect(screen.getByText('bKash')).toBeInTheDocument()
    expect(screen.getByText('Lumetrix · Owletly team')).toBeInTheDocument()
    // suspended subscriptions add nothing to MRR
    expect(screen.getByText('adds nothing to MRR')).toBeInTheDocument()
    expect(await screen.findByText('OWL-BD-2026-000042')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Lift billing suspension' })).toBeEnabled()
    // not a trial, not the Stripe rail
    expect(screen.queryByRole('button', { name: 'Extend trial' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Sync from Stripe' })).toBeNull()
  })

  it('marks an invoice paid through the action runner, with typed confirmation and a reason', async () => {
    const user = userEvent.setup()
    const api = renderPanel()
    const row = (await screen.findByText('OWL-BD-2026-000042')).closest('tr')!
    await user.click(within(row).getByRole('button', { name: 'Mark paid' }))
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Mark invoice paid' })
    expect(confirm).toBeDisabled() // until the invoice number is typed
    await user.type(within(dialog).getByLabelText(/Payment reference/), 'TRX9K2M4QP')
    await user.type(within(dialog).getByLabelText(/^Reason/), 'Paid by bKash to the team account, checked in the portal')
    const typed = within(dialog).getAllByRole('textbox').at(-1)!
    await user.type(typed, 'OWL-BD-2026-000042')
    expect(confirm).toBeEnabled()
    await user.click(confirm)
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST')).toBe(true))
    const post = api.calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/ops/v1/modules/billing/actions/billing.mark_invoice_paid')
    expect(post.body).toEqual({
      input: { invoice_id: INV, reference: 'TRX9K2M4QP' },
      tenant_id: TID,
      confirm: true,
      reason: 'Paid by bKash to the team account, checked in the portal',
    })
  })

  it('lifts a billing suspension with billing’s own action (not a tenant status change)', async () => {
    const user = userEvent.setup()
    const api = renderPanel()
    await user.click(await screen.findByRole('button', { name: 'Lift billing suspension' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText(/Days before billing may suspend again/), '10')
    await user.click(within(dialog).getByRole('button', { name: 'Lift suspension' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST')).toBe(true))
    const post = api.calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/ops/v1/modules/billing/actions/billing.reactivate_tenant')
    expect(post.body).toMatchObject({ input: { days: 10 }, tenant_id: TID })
    expect((post.body as { confirm?: boolean }).confirm).toBeUndefined()
  })
})

describe('<BillingPanel> with an unadopted card checkout (BUG-0991)', () => {
  const active: TenantBilling = {
    ...billing,
    subscription: { ...billing.subscription, status: 'trialing', past_due_since: undefined, trial_end: '2026-12-24T18:00:00Z' },
    in_good_standing: true,
    invoices: [],
  }

  it('offers Sync from Stripe on the wallet rail when billing says a card checkout waits to be adopted', async () => {
    const user = userEvent.setup()
    const api = renderPanel({ ...active, subscription: { ...active.subscription, checkout_pending: true } })
    expect(await screen.findByText('bKash')).toBeInTheDocument()
    expect(screen.getByText('Opened, not adopted yet')).toBeInTheDocument()
    await user.click(await screen.findByRole('button', { name: 'Sync from Stripe' }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/a card checkout it opened has not been adopted/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Sync from Stripe' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST')).toBe(true))
    const post = api.calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/ops/v1/modules/billing/actions/billing.sync_from_stripe')
    expect(post.body).toMatchObject({ tenant_id: TID })
  })

  it('keeps it hidden on the wallet rail without a pending checkout', async () => {
    renderPanel(active)
    expect(await screen.findByRole('button', { name: 'Extend trial' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sync from Stripe' })).toBeNull()
    expect(screen.queryByText('Opened, not adopted yet')).toBeNull()
  })
})

describe('<BillingPanel> with the invoices billing serves (BUG-0453)', () => {
  const OLD = '01a23aaa-0000-7000-8000-000000000002'
  const row = (id: string, number: string, status: string, start: string, end: string, paid?: string) => ({
    id,
    number,
    kind: 'renewal',
    plan: 'growth',
    rail: 'bkash',
    status,
    currency: 'BDT',
    amount_minor: 499000,
    amount_due_minor: 499000,
    account: 'bkash',
    period_start: start,
    period_end: end,
    due_at: start,
    paid_at: paid,
    issued_at: start,
    updated_at: paid ?? start,
  })
  const withInvoices: TenantBilling = {
    ...billing,
    invoices: [
      row(INV, 'OWL-BD-2026-000042', 'open', '2026-11-20T18:00:00Z', '2026-12-20T18:00:00Z'),
      // months old: beyond what billing's event log keeps
      row(OLD, 'OWL-BD-2026-000007', 'paid', '2026-07-20T18:00:00Z', '2026-08-20T18:00:00Z', '2026-07-21T09:00:00Z'),
    ],
    invoices_more: true,
  }

  it('lists billing’s invoices, old ones included, without reading the invoice events', async () => {
    const api = renderPanel(withInvoices)
    expect(await screen.findByText('OWL-BD-2026-000007')).toBeInTheDocument()
    expect(screen.getByText('OWL-BD-2026-000042')).toBeInTheDocument()
    expect(screen.getByText('The latest 2 from billing; older ones are in billing’s records.')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path.startsWith('/ops/v1/modules/billing/events'))).toBe(false)
    // only the open one can be marked paid, with the id billing gave
    const paidRow = screen.getByText('OWL-BD-2026-000007').closest('tr')!
    expect(within(paidRow).queryByRole('button', { name: 'Mark paid' })).toBeNull()
    const openRow = screen.getByText('OWL-BD-2026-000042').closest('tr')!
    expect(within(openRow).getByRole('button', { name: 'Mark paid' })).toBeEnabled()
  })

  it('an empty list from billing says so (no event fallback)', async () => {
    const api = renderPanel({ ...billing, invoices: [] })
    expect(await screen.findByText('No invoices yet.')).toBeInTheDocument()
    expect(screen.getByText('From billing.')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path.startsWith('/ops/v1/modules/billing/events'))).toBe(false)
  })

  it('without billing’s list (null) it folds the invoice events as before', async () => {
    const api = renderPanel({ ...billing, invoices: null })
    expect(await screen.findByText('OWL-BD-2026-000042')).toBeInTheDocument()
    expect(screen.getByText('Folded from billing’s invoice events; the event log keeps about 7 days.')).toBeInTheDocument()
    expect(api.calls.some((c) => c.path.startsWith('/ops/v1/modules/billing/events'))).toBe(true)
  })
})
