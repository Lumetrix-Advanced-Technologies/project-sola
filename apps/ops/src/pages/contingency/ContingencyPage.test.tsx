import { describe, expect, it, vi } from 'vitest'
import { MemoryRouter, Route, Routes } from 'react-router'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createClient } from '@owletly/sdk'
import { OwletlyProvider } from '@owletly/sdk/react'
import type { ContingencyPanel, ContingencySwitch } from '@owletly/sdk/modules/ops'
import { ToastProvider } from '@owletly/ui'
import { ContingencyPage } from './ContingencyPage'

const TID = '01a21b99-f650-7e9f-bb2e-963f84cd79f2'
const WARNING = 'Counsel gate (D-586): Bangladeshi workspaces paying their Owletly subscription by Visa / Mastercard through Stripe on Lumetrix’s account is not cleared by counsel.'

const sw = (key: string, kind: ContingencySwitch['kind'], def: boolean, provider?: ContingencySwitch['provider']): ContingencySwitch => ({
  key,
  module: key.split('.')[0]!,
  side: key.startsWith('payments.') ? 'shopper' : 'subscription',
  provider,
  kind,
  purpose: `${key} purpose`,
  registered: true,
  default: def,
  global: null,
  global_effective: def,
  tenant: null,
  tenant_effective: def,
  overrides: [],
})

function panel(blocked = false): ContingencyPanel {
  return {
    generated_at: '2026-12-03T02:00:00Z',
    engaged: { shopper: false, subscription: false, killed_global: [], shopper_tenants: 0, subscription_tenants: 0 },
    switches: [
      sw('payments.provider.bkash.enabled', 'kill', true, 'bkash'),
      sw('payments.provider.nagad.enabled', 'kill', true, 'nagad'),
      sw('payments.bd_card_contingency', 'contingency', false, 'sslcommerz'),
      sw('payments.provider.sslcommerz.enabled', 'kill', true, 'sslcommerz'),
      sw('payments.provider.stripe.enabled', 'kill', true, 'stripe'),
      sw('payments.live_mode', 'live_mode', false),
      sw('billing.provider.bkash.enabled', 'kill', true, 'bkash'),
      sw('billing.provider.nagad.enabled', 'kill', true, 'nagad'),
      sw('billing.bd_card_contingency', 'contingency', false, 'stripe'),
      sw('billing.live_mode', 'live_mode', false),
      sw('billing.suspend_on_nonpayment', 'dunning', true),
    ],
    counsel: { available: true, live: blocked, counsel_cleared: false, blocked, setting: 'billing.bd_card_contingency_counsel_cleared', warning: WARNING },
    billing: { issuer: 'Lumetrix · Owletly team', currency: 'USD', holder: 'lumetrix', mode: 'simulator', card_rail_workspaces: 0, platform_credentials: { bkash: true, nagad: true, stripe: true } },
    tenant: {
      tenant_id: TID,
      name: 'Dhaka Threads Ltd.',
      country: 'BD',
      bangladesh: true,
      subscription: {
        plan: 'growth',
        status: 'active',
        rail: 'bkash',
        collection: 'owletly_managed',
        currency: 'BDT',
        amount: { minor: 499000, currency: 'BDT' },
        interval: 'month',
        cancel_at_period_end: false,
        legal_issuer: 'Lumetrix · Owletly team',
      },
      on_card_rail: false,
      payment_providers: [
        { name: 'bkash', available: true, enabled: true, ready: true, default: true, mode: 'simulator', methods: ['bkash'] },
        { name: 'sslcommerz', available: false, enabled: false, ready: true, default: false, mode: 'simulator', methods: ['card'], reason: 'contingency_off' },
      ],
    } as ContingencyPanel['tenant'],
    runbook: 'kb/runbooks/payments.md#33-operator-procedure-bkash-or-nagad-rejects-owletly',
  }
}

function fakeApi(opts: { blocked?: boolean; refuseKey?: string; perms?: string[] } = {}) {
  const calls: { method: string; path: string; body: unknown }[] = []
  // the workspace overrides written so far: the panel is read again after every write, as the server would answer
  const written = new Map<string, boolean>()
  const current = (): ContingencyPanel => {
    const p = panel(opts.blocked)
    p.switches = p.switches.map((x) => (written.has(x.key) ? { ...x, tenant: written.get(x.key)!, tenant_effective: written.get(x.key)! } : x))
    return p
  }
  const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { 'content-type': 'application/json' } })
  const fetchFn = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(typeof input === 'string' ? input : input instanceof URL ? input.href : input.url, 'http://ops.test')
    const method = init?.method ?? 'GET'
    const body = init?.body ? JSON.parse(String(init.body)) : undefined
    calls.push({ method, path: url.pathname + url.search, body })
    if (url.pathname === '/ops/v1/me')
      return json(200, { user_id: 'u1', name: 'Ops', email: 'ops@owletly.local', read_only: false, permissions: opts.perms ?? ['ops.flag.read', 'ops.flag.write', 'ops.settings.write', 'ops.audit.read'] })
    if (url.pathname === '/ops/v1/tenants')
      return json(200, { data: [{ id: TID, slug: 'dhaka-threads', name: 'Dhaka Threads Ltd.', status: 'active', country: 'BD' }], next_cursor: null })
    if (url.pathname === '/ops/v1/payments/contingency') return json(200, current())
    if (url.pathname === '/ops/v1/audit') return json(200, { data: [], next_cursor: null })
    if (url.pathname === '/ops/v1/flags' && method === 'PUT') {
      const b = body as { key: string; value: boolean }
      if (b.key === opts.refuseKey) return json(422, { type: 'about:blank', title: 'Unprocessable', status: 422, code: 'counsel_not_cleared', detail: WARNING })
      written.set(b.key, b.value)
      return json(200, { key: b.key, module: b.key.split('.')[0], description: '', default: false, global: null, tenant: b.value, effective: b.value })
    }
    if (url.pathname.startsWith('/ops/v1/flags/') && method === 'DELETE') return json(200, { key: decodeURIComponent(url.pathname.split('/').pop()!), effective: true })
    return json(404, { type: 'about:blank', title: 'Not Found', status: 404, code: 'route_not_found' })
  })
  return { calls, client: createClient({ baseUrl: 'http://ops.test', fetch: fetchFn as unknown as typeof fetch, retries: 0 }) }
}

function renderPage(api: ReturnType<typeof fakeApi>, path = `/payments/contingency?tenant=${TID}`) {
  render(
    <MemoryRouter initialEntries={[path]}>
      <OwletlyProvider client={api.client}>
        <ToastProvider>
          <Routes>
            <Route path="/payments/contingency" element={<ContingencyPage />} />
          </Routes>
        </ToastProvider>
      </OwletlyProvider>
    </MemoryRouter>,
  )
}

const flagWrites = (api: ReturnType<typeof fakeApi>) => api.calls.filter((c) => c.path === '/ops/v1/flags' && c.method === 'PUT').map((c) => c.body as { key: string; value: boolean; tenant_id: string; reason: string })

describe('<ContingencyPage>', () => {
  it('shows who pays whom: shoppers pay the business owner’s own account, business owners pay Owletly', async () => {
    renderPage(fakeApi())
    expect(await screen.findByText(/Dormant\. bKash and Nagad are the Bangladesh rails/)).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Shoppers pay business owners' })).toBeInTheDocument()
    expect(screen.getByRole('heading', { name: 'Business owners pay Owletly' })).toBeInTheDocument()
    expect(screen.getByText('Into: Business owner’s own account')).toBeInTheDocument()
    expect(screen.getByText(/Owletly never receives, holds or forwards this money/)).toBeInTheDocument()
    expect(screen.getByText('Card through SSLCommerz')).toBeInTheDocument()
    expect(screen.getByText('Card through Stripe')).toBeInTheDocument()
    // the readiness of the workspace's own SSLCommerz store, the counsel warning
    expect(screen.getByText(/Dhaka Threads Ltd\.: not offered \(contingency dormant here\)/)).toBeInTheDocument()
    expect(screen.getAllByText(WARNING).length).toBeGreaterThan(0)
  })

  it('runs "a wallet rejected Owletly" for one workspace: kills first, then both card contingencies, with reason and typed scope', async () => {
    const user = userEvent.setup()
    const api = fakeApi()
    renderPage(api)
    await user.click(await screen.findByRole('button', { name: 'A wallet rejected Owletly' }))
    const dialog = await screen.findByRole('dialog', { name: 'A wallet rejected Owletly' })
    expect(within(dialog).getByRole('checkbox', { name: /bKash rejected Owletly/ })).toBeChecked()
    // the workspace's name ends in a full stop: no "Ltd.." anywhere
    expect(within(dialog).queryAllByText(/Ltd\.\./)).toHaveLength(0)
    expect(within(dialog).getByText(/for Dhaka Threads Ltd\. Each step is an audited flag write\./)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Review the switches' }))

    const apply = within(dialog).getByRole('button', { name: 'Apply 4 switches' })
    expect(apply).toBeDisabled()
    await user.type(within(dialog).getByLabelText(/Reason/), 'bKash declined Owletly (INC-0012)')
    await user.type(within(dialog).getByLabelText(/to confirm the scope/), 'global')
    expect(apply).toBeDisabled()
    await user.clear(within(dialog).getByLabelText(/to confirm the scope/))
    await user.type(within(dialog).getByLabelText(/to confirm the scope/), 'dhaka-threads')
    await user.click(apply)

    await waitFor(() => expect(flagWrites(api)).toHaveLength(4))
    expect(flagWrites(api).map((w) => [w.key, w.value])).toEqual([
      ['payments.provider.bkash.enabled', false],
      ['billing.provider.bkash.enabled', false],
      ['payments.bd_card_contingency', true],
      ['billing.bd_card_contingency', true],
    ])
    expect(flagWrites(api).every((w) => w.tenant_id === TID && w.reason === 'bKash declined Owletly (INC-0012)')).toBe(true)
    expect(await within(dialog).findByRole('button', { name: 'Done' })).toBeEnabled()
    // the panel was read again, but the review keeps showing what was sent, not the new state as "already set"
    await waitFor(() => expect(api.calls.filter((c) => c.path.startsWith('/ops/v1/payments/contingency')).length).toBeGreaterThan(1))
    expect(within(dialog).getAllByText('Done')).toHaveLength(5)
    expect(within(dialog).queryByText('Already set')).toBeNull()
    // the page names what now holds for the workspace, the killed wallet first
    await user.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(await screen.findByText(/Dhaka Threads Ltd\.: bKash is switched off on both sides; shoppers may pay by card here; the card is offered for its Owletly subscription\./)).toBeInTheDocument()
  })

  it('stops at the first refusal and says which switches were not sent', async () => {
    const user = userEvent.setup()
    const api = fakeApi({ refuseKey: 'payments.bd_card_contingency' })
    renderPage(api)
    await user.click(await screen.findByRole('button', { name: 'A wallet rejected Owletly' }))
    const dialog = await screen.findByRole('dialog', { name: 'A wallet rejected Owletly' })
    await user.click(within(dialog).getByRole('button', { name: 'Review the switches' }))
    await user.type(within(dialog).getByLabelText(/Reason/), 'bKash declined Owletly')
    await user.type(within(dialog).getByLabelText(/to confirm the scope/), 'dhaka-threads')
    await user.click(within(dialog).getByRole('button', { name: 'Apply 4 switches' }))

    expect(await within(dialog).findByText('Not sent')).toBeInTheDocument()
    expect(within(dialog).getByText('Refused')).toBeInTheDocument()
    expect(flagWrites(api).map((w) => w.key)).toEqual(['payments.provider.bkash.enabled', 'billing.provider.bkash.enabled', 'payments.bd_card_contingency'])
    expect(within(dialog).getByRole('button', { name: 'Close and review' })).toBeEnabled()
  })

  it('never offers to engage the card for subscriptions while the counsel gate refuses it', async () => {
    const user = userEvent.setup()
    const api = fakeApi({ blocked: true })
    renderPage(api)
    await user.click(await screen.findByRole('button', { name: 'Change Card through Stripe (billing.bd_card_contingency)' }))
    const dialog = await screen.findByRole('dialog', { name: /Card through Stripe/ })
    expect(within(dialog).getByText('Refused in live mode: counsel has not cleared this')).toBeInTheDocument()
    await user.type(within(dialog).getByLabelText(/Reason/), 'bKash declined Owletly')
    await user.type(within(dialog).getByLabelText(/to confirm the scope/), 'dhaka-threads')
    expect(within(dialog).getByRole('button', { name: 'Set on' })).toBeDisabled()
    expect(flagWrites(api)).toHaveLength(0)
  })

  it('keeps every switch read-only for an operator without ops.flag.write', async () => {
    renderPage(fakeApi({ perms: ['ops.flag.read'] }), '/payments/contingency')
    expect(await screen.findByRole('button', { name: 'A wallet rejected Owletly' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Change bKash (payments.provider.bkash.enabled)' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Record counsel’s clearance' })).toBeDisabled()
  })
})
