import { describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { IntegrationsView, OpsPaymentProviderOverride, TenantDetail } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { PaymentProvidersCard } from './PaymentProvidersCard'

// BUG-0481: the ops tenant page shows the operator override of the tenant's payment providers and sets / clears it
// through payments' actions, with a reason, offering only what the country pack allows.

const TID = '01a21b99-f650-7e9f-bb2e-963f84cd79f2'

const tenant = {
  id: TID,
  slug: 'dhaka-threads',
  name: 'Dhaka Threads Ltd.',
  status: 'active',
  country: 'BD',
  currency: 'BDT',
  timezone: 'Asia/Dhaka',
  locale: 'bn-BD',
  plan: 'growth',
  created_at: '2026-11-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  modules: { payments: true },
  module_states: [],
  kill_switches: [],
} as unknown as TenantDetail

const NONE: OpsPaymentProviderOverride = { allowed: ['bkash', 'sslcommerz'], active: false, providers: [], withheld: [] }
const WITHHELD: OpsPaymentProviderOverride = {
  allowed: ['bkash'],
  active: true,
  providers: [],
  withheld: ['bkash'],
  reason: 'Your bKash merchant account is under review by bKash',
  set_by: 'user:01a2 (Rahim Ops)',
  set_at: '2026-12-18T09:00:00Z',
}

function fakeApi(ov: OpsPaymentProviderOverride, readOnly = false) {
  const calls: { method: string; path: string; body: unknown }[] = []
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ method, path: url.pathname + url.search, body })
    if (url.pathname === '/ops/v1/me')
      return json(200, { user_id: 'u1', name: 'Ops', email: 'ops@owletly.local', read_only: readOnly, permissions: readOnly ? ['ops.tenant.read'] : ['ops.action.run', 'ops.tenant.read'] })
    if (url.pathname === '/ops/v1/integrations') {
      const withheld = ov.active && ov.withheld.includes('bkash')
      const view: IntegrationsView = {
        mode: 'simulator',
        tenant_id: TID,
        modules: [],
        payment_providers: [
          {
            name: 'bkash',
            available: !withheld,
            enabled: true,
            ready: true,
            default: !withheld,
            mode: 'simulator',
            methods: ['bkash'],
            reason: withheld ? 'operator_override' : undefined,
            credentials_configured: false,
            credentials: [],
          },
        ],
        payment_provider_override: ov,
      } as unknown as IntegrationsView
      return json(200, view)
    }
    if (url.pathname.startsWith('/ops/v1/modules/payments/actions/') && method === 'POST')
      return json(200, { action: url.pathname.split('/').pop(), module_id: 'payments', ok: true, tenant_id: TID, dangerous: false, duration_ms: 9, result: ov })
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderCard(ov: OpsPaymentProviderOverride, readOnly = false) {
  const api = fakeApi(ov, readOnly)
  render(
    <MemoryRouter>
      <OwletlyProvider client={api.client}>
        <ToastProvider>
          <PaymentProvidersCard t={tenant} />
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
  return api
}

describe('<PaymentProvidersCard> operator override (BUG-0481)', () => {
  it('shows an override in force: what it withholds, why, who and when', async () => {
    renderCard(WITHHELD)
    const section = await screen.findByRole('region', { name: 'Operator override' })
    expect(within(section).getByText('In force')).toBeInTheDocument()
    expect(within(section).getByText(/Keeps no online provider \(cash on delivery only\); withholds bKash\./)).toBeInTheDocument()
    expect(within(section).getByText('Your bKash merchant account is under review by bKash')).toBeInTheDocument()
    expect(within(section).getByText(/by user:01a2 \(Rahim Ops\)/)).toBeInTheDocument()
    expect(screen.getByText('Withheld by an operator override')).toBeInTheDocument()
    expect(screen.getByText('Offered (withheld)')).toBeInTheDocument()
  })

  it('sets an override with only the pack’s providers and a reason', async () => {
    const user = userEvent.setup()
    const api = renderCard(NONE)
    const section = await screen.findByRole('region', { name: 'Operator override' })
    expect(within(section).getByText(/None: the country pack decides \(bKash and SSLCommerz\)/)).toBeInTheDocument()
    await waitFor(() => expect(within(section).getByRole('button', { name: 'Override' })).toBeEnabled())
    await user.click(within(section).getByRole('button', { name: 'Override' }))
    const dialog = await screen.findByRole('dialog')
    // only what the pack allows is offered (never Stripe for a Bangladeshi workspace)
    expect(within(dialog).getAllByRole('checkbox').map((c) => c.closest('label')?.textContent)).toEqual(['bKash', 'SSLCommerz'])
    await user.click(within(dialog).getByRole('checkbox', { name: 'SSLCommerz' }))
    expect(within(dialog).getByText(/Withholds SSLCommerz\./)).toBeInTheDocument()
    // no reason: refused in the dialog, nothing sent
    await user.click(within(dialog).getByRole('button', { name: 'Override' }))
    expect(await within(dialog).findByText(/Give a reason/)).toBeInTheDocument()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
    await user.type(within(dialog).getByLabelText(/^Reason/), 'Not part of the card pilot')
    await user.click(within(dialog).getByRole('button', { name: 'Override' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST')).toBe(true))
    const post = api.calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/ops/v1/modules/payments/actions/payments.set_provider_override')
    expect(post.body).toEqual({ input: { providers: ['bkash'], reason: 'Not part of the card pilot' }, tenant_id: TID, reason: 'Not part of the card pilot' })
  })

  it('clears an override with a reason', async () => {
    const user = userEvent.setup()
    const api = renderCard(WITHHELD)
    const section = await screen.findByRole('region', { name: 'Operator override' })
    await waitFor(() => expect(within(section).getByRole('button', { name: 'Clear' })).toBeEnabled())
    await user.click(within(section).getByRole('button', { name: 'Clear' }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText(/^Reason/), 'bKash review closed')
    await user.click(within(dialog).getByRole('button', { name: 'Clear override' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST')).toBe(true))
    const post = api.calls.find((c) => c.method === 'POST')!
    expect(post.path).toBe('/ops/v1/modules/payments/actions/payments.clear_provider_override')
    expect(post.body).toEqual({ input: { reason: 'bKash review closed' }, tenant_id: TID, reason: 'bKash review closed' })
  })

  it('is read-only for read-only operators', async () => {
    const api = renderCard(WITHHELD, true)
    const section = await screen.findByRole('region', { name: 'Operator override' })
    await waitFor(() => expect(api.calls.some((c) => c.path === '/ops/v1/me')).toBe(true))
    await waitFor(() => expect(within(section).getByRole('button', { name: 'Change' })).toBeDisabled())
    expect(within(section).getByRole('button', { name: 'Clear' })).toBeDisabled()
  })
})
